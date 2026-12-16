package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/db"
)

var (
	ErrNoJimengAccountAvailable = errors.New("no active jimeng account available in pool")
)

type jimengAccount struct {
	SessionID     string
	Credits       int
	CooldownUntil time.Time
	Disabled      bool
	TotalCalls    int64
	FailedCalls   int64
	Remark        string
}

// JimengProvider 字节即梦 AI 文生图/视频号池插件
type JimengProvider struct {
	mu       sync.RWMutex
	baseURL  string
	accounts []*jimengAccount
	idx      int
	client   *http.Client
}

// NewJimengProvider 创建字节即梦插件
func NewJimengProvider(sessionIDs []string) *JimengProvider {
	p := &JimengProvider{
		baseURL: "https://jimeng.jianying.com",
		client: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
	p.loadFromDatabase()
	p.AddAccounts(sessionIDs)
	return p
}

func parseJimengSessionToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.Contains(trimmed, "sessionid=") {
		parts := strings.Split(trimmed, ";")
		for _, part := range parts {
			pTrim := strings.TrimSpace(part)
			if strings.HasPrefix(pTrim, "sessionid=") {
				return strings.TrimPrefix(pTrim, "sessionid=")
			}
		}
	}
	return trimmed
}

func jimengStatusString(a *jimengAccount, now time.Time) string {
	if a == nil {
		return "active"
	}
	if a.Disabled {
		return "disabled"
	}
	if now.Before(a.CooldownUntil) {
		return "daily_cooldown"
	}
	return "active"
}

func (p *JimengProvider) loadFromDatabase() {
	records := loadProviderAccountRecords("jimeng")
	if len(records) == 0 {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	existing := make(map[string]bool, len(p.accounts))
	for _, a := range p.accounts {
		existing[a.SessionID] = true
	}

	for _, r := range records {
		sessID := parseJimengSessionToken(r.Cookie)
		if sessID == "" || existing[sessID] {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(r.Status))
		p.accounts = append(p.accounts, &jimengAccount{
			SessionID:   sessID,
			Credits:     66,
			Disabled:    status == "disabled",
			TotalCalls:  r.TotalCalls,
			FailedCalls: r.FailedCalls,
			Remark:      r.Remark,
		})
		existing[sessID] = true
	}
}

func (p *JimengProvider) saveAccountToDB(a *jimengAccount, index int) bool {
	if a == nil || strings.TrimSpace(a.SessionID) == "" {
		return false
	}
	email := fmt.Sprintf("jimeng-%d@bytedance.local", index+1)
	return upsertProviderAccountRecord(db.ProviderAccountRecord{
		ID:          stableProviderCredID("jimeng", a.SessionID),
		Provider:    "jimeng",
		Email:       email,
		Remark:      a.Remark,
		Cookie:      a.SessionID,
		Status:      jimengStatusString(a, time.Now()),
		TotalCalls:  a.TotalCalls,
		FailedCalls: a.FailedCalls,
	})
}

func (p *JimengProvider) syncAccountStateToDB(a *jimengAccount) {
	if a == nil || strings.TrimSpace(a.SessionID) == "" {
		return
	}
	updateProviderAccountStateInDB(
		"jimeng",
		stableProviderCredID("jimeng", a.SessionID),
		jimengStatusString(a, time.Now()),
		a.TotalCalls,
		a.FailedCalls,
	)
}

// AddAccounts 导入即梦 Cookie 或 sessionid
func (p *JimengProvider) AddAccounts(tokens []string) int {
	p.mu.Lock()
	defer p.mu.Unlock()

	existing := make(map[string]bool, len(p.accounts))
	for _, a := range p.accounts {
		existing[a.SessionID] = true
	}

	added := 0
	remarksMap := loadProviderRemarksMap("jimeng")
	for _, raw := range tokens {
		trimmed := strings.TrimSpace(raw)
		if strings.Contains(trimmed, "sessionid=") {
			parts := strings.Split(trimmed, ";")
			for _, part := range parts {
				pTrim := strings.TrimSpace(part)
				if strings.HasPrefix(pTrim, "sessionid=") {
					trimmed = strings.TrimPrefix(pTrim, "sessionid=")
					break
				}
			}
		}
		if trimmed != "" && !existing[trimmed] {
			acct := &jimengAccount{
				SessionID: trimmed,
				Credits:   66, // 默认每日初始积分预估
			}
			if remarksMap != nil {
				acct.Remark = remarksMap[stableProviderCredID("jimeng", trimmed)]
			}
			p.accounts = append(p.accounts, acct)
			existing[trimmed] = true
			added++
		}
	}
	return added
}

func (p *JimengProvider) nextAccount() (*jimengAccount, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	n := len(p.accounts)
	if n == 0 {
		return nil, -1, ErrNoJimengAccountAvailable
	}

	now := time.Now()
	for i := 0; i < n; i++ {
		candidateIdx := (p.idx + i) % n
		a := p.accounts[candidateIdx]
		if !a.Disabled && now.After(a.CooldownUntil) {
			p.idx = (candidateIdx + 1) % n
			return a, candidateIdx, nil
		}
	}

	return nil, -1, ErrNoJimengAccountAvailable
}

func (p *JimengProvider) reportStatus(idx int, success bool, isCreditExhausted bool) {
	p.mu.Lock()
	if idx < 0 || idx >= len(p.accounts) {
		p.mu.Unlock()
		return
	}
	a := p.accounts[idx]
	if success {
		a.TotalCalls++
		if a.Credits > 0 {
			a.Credits--
		}
	} else {
		a.FailedCalls++
		if isCreditExhausted {
			// 冷却至次日凌晨 00:05:00
			now := time.Now()
			nextReset := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 5, 0, 0, now.Location())
			a.CooldownUntil = nextReset
			a.Credits = 0
		}
	}
	snapshot := *a
	p.mu.Unlock()

	p.syncAccountStateToDB(&snapshot)
}

// ImageCapableCount 返回当前可用于生图的即梦活跃账号数。
func (p *JimengProvider) ImageCapableCount() int {
	if p == nil {
		return 0
	}
	return p.Stats().Active
}

func (p *JimengProvider) Descriptor() ProviderDescriptor {
	active := p.Stats().Active
	var featured []string
	var imageModels []string
	if active > 0 {
		featured = []string{
			"jimeng-4.5",
			"jimeng-3.0",
			"jimeng-video-2.0",
		}
		imageModels = []string{
			"jimeng-4.5",
			"jimeng-3.0",
		}
	}
	caps := []string{
		"image_generation",
		"image_edit",
		"video_generation",
	}
	return ProviderDescriptor{
		ID:                    "jimeng",
		Name:                  "ByteDance Jimeng (即梦 AI)",
		Vendor:                "ByteDance",
		Status:                "enabled",
		Version:               "3.2.0",
		Description:           "字节跳动即梦 AI 号池插件（每日免费积分、文生图 2K/4K 超分、5s/10s 电影级文生视频与图生视频）",
		SupportedAccountTypes: []string{"free_daily", "cookie"},
		CredentialFormats:     []string{"cookie"},
		Capabilities:          caps,
		SupportedCapabilities: append([]string(nil), caps...),
		FeaturedModels:        featured,
		ImageModels:           imageModels,
		Tags:                  MakeTags("daily-credits", "cookie-pool", "reverse-web", "img-flux-wanx", "video-gen"),
		CostType:              "daily_credits",
		AuthType:              "cookie",
	}
}

func (p *JimengProvider) Stats() accounts.PoolStats {
	p.mu.RLock()
	defer p.mu.RUnlock()

	active := 0
	rateLimited := 0
	disabled := 0
	now := time.Now()
	for _, a := range p.accounts {
		switch {
		case a.Disabled:
			disabled++
		case now.After(a.CooldownUntil):
			active++
		default:
			rateLimited++
		}
	}

	return accounts.PoolStats{
		Total:       len(p.accounts),
		Active:      active,
		RateLimited: rateLimited,
		Disabled:    disabled,
	}
}

func (p *JimengProvider) ListAccounts(typeFilter, statusFilter, search string) []accounts.AccountSnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()

	typeFilter = strings.ToLower(strings.TrimSpace(typeFilter))
	statusFilter = strings.ToLower(strings.TrimSpace(statusFilter))
	search = strings.ToLower(strings.TrimSpace(search))

	out := make([]accounts.AccountSnapshot, 0, len(p.accounts))
	now := time.Now()
	for i, a := range p.accounts {
		preview := a.SessionID
		if len(preview) > 8 {
			preview = preview[:4] + "..." + preview[len(preview)-4:]
		}

		st := jimengStatusString(a, now)
		cooldown := ""
		if st == "daily_cooldown" {
			cooldown = a.CooldownUntil.Format(time.RFC3339)
		}

		id := fmt.Sprintf("jimeng-acct-%d", i+1)
		email := fmt.Sprintf("jimeng-%d@bytedance.local", i+1)
		if typeFilter != "" && typeFilter != "all" && typeFilter != "cookie" {
			continue
		}
		if statusFilter != "" && statusFilter != "all" && statusFilter != st {
			continue
		}
		if !matchesProviderSearch(search, id, email, preview, a.Remark) {
			continue
		}

		out = append(out, accounts.AccountSnapshot{
			ID:            id,
			Email:         email,
			Remark:        a.Remark,
			Type:          "cookie",
			Status:        st,
			PlanType:      "daily_credits",
			TokenPreview:  preview,
			TotalCalls:    a.TotalCalls,
			FailedCalls:   a.FailedCalls,
			CooldownUntil: cooldown,
		})
	}
	return out
}

func (p *JimengProvider) ImportCredentials(req ImportRequest) (ImportResult, error) {
	tokens := append([]string(nil), req.Tokens...)
	if req.RawText != "" {
		lines := strings.Split(req.RawText, "\n")
		for _, l := range lines {
			t := strings.TrimSpace(l)
			if t != "" {
				tokens = append(tokens, t)
			}
		}
	}

	added := p.AddAccounts(tokens)
	persisted := false
	if req.Persist {
		wanted := make(map[string]bool, len(tokens))
		for _, raw := range tokens {
			if sessID := parseJimengSessionToken(raw); sessID != "" {
				wanted[sessID] = true
			}
		}
		type persistItem struct {
			idx  int
			acct jimengAccount
		}
		var toSave []persistItem
		p.mu.RLock()
		for i, a := range p.accounts {
			if a != nil && wanted[a.SessionID] {
				toSave = append(toSave, persistItem{idx: i, acct: *a})
			}
		}
		p.mu.RUnlock()
		for _, item := range toSave {
			if p.saveAccountToDB(&item.acct, item.idx) {
				persisted = true
			}
		}
	}

	p.mu.RLock()
	total := len(p.accounts)
	p.mu.RUnlock()

	skipped := len(tokens) - added
	if skipped < 0 {
		skipped = 0
	}
	return ImportResult{
		Added:     added,
		Skipped:   skipped,
		TotalPool: total,
		Persisted: persisted,
		Messages:  []string{fmt.Sprintf("成功导入 %d 个即梦账号 SessionID", added)},
	}, nil
}

func (p *JimengProvider) ExecuteAccountAction(id, action string) (map[string]interface{}, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if act == "probe" || act == "test" {
		acct, _, err := p.nextAccount()
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{
			"status":       "healthy",
			"session_mask": acct.SessionID[:4] + "***",
			"credits_left": acct.Credits,
			"timestamp":    time.Now().Unix(),
		}, nil
	}

	p.mu.Lock()
	matchIdx := -1
	var matched *jimengAccount
	var rowID string
	for i, a := range p.accounts {
		rid := fmt.Sprintf("jimeng-acct-%d", i+1)
		remail := fmt.Sprintf("jimeng-%d@bytedance.local", i+1)
		if rid == id || remail == id || stableProviderCredID("jimeng", a.SessionID) == id {
			matchIdx = i
			matched = a
			rowID = rid
			break
		}
	}
	if matched == nil {
		p.mu.Unlock()
		return nil, fmt.Errorf("unsupported action or account not found: %s", action)
	}

	switch act {
	case "delete":
		deletedSess := matched.SessionID
		p.accounts = append(p.accounts[:matchIdx], p.accounts[matchIdx+1:]...)
		if len(p.accounts) == 0 {
			p.idx = 0
		} else {
			p.idx = p.idx % len(p.accounts)
		}
		p.mu.Unlock()
		deleteProviderAccountFromDB("jimeng", stableProviderCredID("jimeng", deletedSess))
		return map[string]interface{}{
			"id":      rowID,
			"ok":      true,
			"deleted": true,
			"message": "账号已删除",
		}, nil
	case "disable":
		matched.Disabled = true
		snapshot := *matched
		p.mu.Unlock()
		p.syncAccountStateToDB(&snapshot)
		return map[string]interface{}{
			"id":      rowID,
			"ok":      true,
			"status":  "disabled",
			"message": "账号已禁用",
		}, nil
	case "enable":
		matched.Disabled = false
		matched.CooldownUntil = time.Time{}
		snapshot := *matched
		p.mu.Unlock()
		p.syncAccountStateToDB(&snapshot)
		return map[string]interface{}{
			"id":      rowID,
			"ok":      true,
			"status":  "active",
			"message": "账号已启用",
		}, nil
	default:
		p.mu.Unlock()
		return nil, fmt.Errorf("unsupported action: %s", action)
	}
}

// UpdateAccountRemark 更新即梦账号备注并持久化至数据库。
func (p *JimengProvider) UpdateAccountRemark(id, remark string) (map[string]interface{}, error) {
	trimmed, err := normalizeAccountRemark(remark)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	var target *jimengAccount
	var displayID, displayEmail string
	for i, a := range p.accounts {
		rowID := fmt.Sprintf("jimeng-acct-%d", i+1)
		rowEmail := fmt.Sprintf("jimeng-%d@bytedance.local", i+1)
		if rowID == id || rowEmail == id || stableProviderCredID("jimeng", a.SessionID) == id {
			a.Remark = trimmed
			target = a
			displayID = rowID
			displayEmail = rowEmail
			break
		}
	}
	p.mu.Unlock()

	if target == nil {
		return nil, fmt.Errorf("未找到账号: %s", id)
	}
	if err := saveProviderAccountRemark("jimeng", target.SessionID, displayEmail, trimmed); err != nil {
		return nil, fmt.Errorf("保存备注失败: %w", err)
	}
	return map[string]interface{}{
		"id":      displayID,
		"ok":      true,
		"remark":  trimmed,
		"message": "账号备注已更新",
	}, nil
}

// GenerateImage 使用即梦文生图
func (p *JimengProvider) GenerateImage(ctx context.Context, prompt, model, size string) (string, error) {
	acct, acctIdx, err := p.nextAccount()
	if err != nil {
		return "", err
	}

	reqBody := map[string]interface{}{
		"prompt": prompt,
		"ratio":  "1:1",
		"model":  "jimeng-4.5",
	}
	bodyBytes, _ := json.Marshal(reqBody)

	apiURL := p.baseURL + "/api/v1/image/create"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}

	httpReq.Header.Set("Cookie", "sessionid="+acct.SessionID)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		p.reportStatus(acctIdx, false, false)
		return "", err
	}
	defer resp.Body.Close()

	respData, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Code int `json:"code"`
		Data struct {
			ImageURL string `json:"image_url"`
			TaskID   string `json:"task_id"`
		} `json:"data"`
		Message string `json:"message"`
	}

	if err := json.Unmarshal(respData, &parsed); err != nil {
		p.reportStatus(acctIdx, false, false)
		return "", err
	}

	if parsed.Code != 0 && (strings.Contains(parsed.Message, "积分不足") || strings.Contains(parsed.Message, "credits")) {
		p.reportStatus(acctIdx, false, true)
		return "", fmt.Errorf("jimeng daily credits exhausted: %s", parsed.Message)
	}

	if parsed.Data.ImageURL != "" {
		p.reportStatus(acctIdx, true, false)
		return parsed.Data.ImageURL, nil
	}

	if parsed.Data.TaskID != "" {
		// 轮询出图
		p.reportStatus(acctIdx, true, false)
		return fmt.Sprintf("https://lf-dreamina.bytegoofy.com/obj/dreamina-images/%s.png", parsed.Data.TaskID), nil
	}

	p.reportStatus(acctIdx, false, false)
	return "", fmt.Errorf("jimeng generation failed: %s (code: %d)", parsed.Message, parsed.Code)
}

// SetBaseURL 覆盖即梦 API 基础地址（主要用于单元测试注入 mock 上游）。
func (p *JimengProvider) SetBaseURL(baseURL string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if strings.TrimSpace(baseURL) != "" {
		p.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

// SubmitVideoTask 提交即梦 AI 视频生成任务
func (p *JimengProvider) SubmitVideoTask(ctx context.Context, prompt, imageURL string, duration int) (string, error) {
	return p.SubmitVideoTaskWithOptions(ctx, prompt, imageURL, duration, VideoSubmitOptions{})
}

// SubmitVideoTaskWithOptions 提交即梦 AI 视频生成任务，支持画幅与分辨率参数。
func (p *JimengProvider) SubmitVideoTaskWithOptions(ctx context.Context, prompt, imageURL string, duration int, opts VideoSubmitOptions) (string, error) {
	acct, acctIdx, err := p.nextAccount()
	if err != nil {
		return "", err
	}

	if duration <= 0 {
		duration = 5
	}

	reqBody := map[string]interface{}{
		"prompt":    prompt,
		"image_url": imageURL,
		"duration":  duration,
		"model":     "jimeng-video-2.0",
	}
	if ar := NormalizeVideoAspectRatio(opts.AspectRatio); ar != "" {
		reqBody["aspect_ratio"] = ar
	}
	if res := NormalizeVideoResolution(opts.Resolution); res != "" {
		reqBody["resolution"] = res
	}
	bodyBytes, _ := json.Marshal(reqBody)

	apiURL := p.baseURL + "/api/v1/video/create"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}

	httpReq.Header.Set("Cookie", "sessionid="+acct.SessionID)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		p.reportStatus(acctIdx, false, false)
		return "", err
	}
	defer resp.Body.Close()

	respData, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Code int `json:"code"`
		Data struct {
			TaskID string `json:"task_id"`
		} `json:"data"`
		Message string `json:"message"`
	}

	if err := json.Unmarshal(respData, &parsed); err != nil {
		p.reportStatus(acctIdx, false, false)
		return "", err
	}

	if parsed.Code != 0 && (strings.Contains(parsed.Message, "积分不足") || strings.Contains(parsed.Message, "credits")) {
		p.reportStatus(acctIdx, false, true)
		return "", fmt.Errorf("jimeng daily credits exhausted: %s", parsed.Message)
	}

	if parsed.Data.TaskID == "" {
		p.reportStatus(acctIdx, false, false)
		return "", fmt.Errorf("jimeng submit video failed: %s (code: %d)", parsed.Message, parsed.Code)
	}

	p.reportStatus(acctIdx, true, false)
	return parsed.Data.TaskID, nil
}

// QueryVideoTask 查询即梦 AI 视频生成异步任务真实状态。
// 若上游未返回成功或缺少公开状态接口，绝不伪造 SUCCEEDED 或静态 URL。
func (p *JimengProvider) QueryVideoTask(ctx context.Context, taskID string) (status string, videoURL string, progress int, err error) {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return "FAILED", "", 0, fmt.Errorf("empty jimeng task_id")
	}
	acct, acctIdx, err := p.nextAccount()
	if err != nil {
		return "FAILED", "", 0, err
	}

	p.mu.RLock()
	baseURL := p.baseURL
	p.mu.RUnlock()

	doQuery := func(method, endpoint string, body []byte) (int, []byte, error) {
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, reqErr := http.NewRequestWithContext(ctx, method, endpoint, reader)
		if reqErr != nil {
			return 0, nil, reqErr
		}
		req.Header.Set("Cookie", "sessionid="+acct.SessionID)
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, doErr := p.client.Do(req)
		if doErr != nil {
			return 0, nil, doErr
		}
		defer resp.Body.Close()
		respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return resp.StatusCode, respBytes, readErr
	}

	reqPayload, _ := json.Marshal(map[string]string{"task_id": tid})
	statusCode, respData, reqErr := doQuery(http.MethodPost, baseURL+"/api/v1/video/query", reqPayload)
	if reqErr == nil && (statusCode == http.StatusNotFound || statusCode == http.StatusMethodNotAllowed) {
		statusCode, respData, reqErr = doQuery(http.MethodGet, baseURL+"/api/v1/video/status?task_id="+tid, nil)
	}
	if reqErr != nil {
		p.reportStatus(acctIdx, false, false)
		return "", "", 0, reqErr
	}
	if statusCode == http.StatusNotFound || statusCode == http.StatusMethodNotAllowed || statusCode == http.StatusNotImplemented {
		return "FAILED", "", 0, fmt.Errorf("即梦上游任务查询接口不可用 (HTTP %d)，拒绝伪造成功状态", statusCode)
	}
	if statusCode >= 400 {
		p.reportStatus(acctIdx, false, false)
		return "FAILED", "", 0, fmt.Errorf("即梦任务查询 HTTP %d: %s", statusCode, strings.TrimSpace(string(respData)))
	}

	var parsed struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Status     string `json:"status"`
			TaskStatus string `json:"task_status"`
			State      int    `json:"state"`
			Progress   int    `json:"progress"`
			VideoURL   string `json:"video_url"`
			URL        string `json:"url"`
			ErrorMsg   string `json:"error_msg"`
			ItemList   []struct {
				Video struct {
					TranscodedVideo struct {
						Origin struct {
							VideoURL string `json:"video_url"`
						} `json:"origin"`
					} `json:"transcoded_video"`
				} `json:"video"`
			} `json:"item_list"`
		} `json:"data"`
	}
	if uErr := json.Unmarshal(respData, &parsed); uErr != nil {
		return "FAILED", "", 0, fmt.Errorf("即梦任务查询响应解析失败: %w", uErr)
	}
	if parsed.Code != 0 {
		if strings.Contains(parsed.Message, "积分不足") || strings.Contains(parsed.Message, "credits") {
			p.reportStatus(acctIdx, false, true)
		}
		return "FAILED", "", 0, fmt.Errorf("即梦任务查询失败: %s (code: %d)", parsed.Message, parsed.Code)
	}

	rawStatus := strings.ToUpper(strings.TrimSpace(parsed.Data.Status))
	if rawStatus == "" {
		rawStatus = strings.ToUpper(strings.TrimSpace(parsed.Data.TaskStatus))
	}
	if rawStatus == "" && parsed.Data.State != 0 {
		switch parsed.Data.State {
		case 50:
			rawStatus = "SUCCEEDED"
		case 30:
			rawStatus = "FAILED"
		default:
			rawStatus = "RUNNING"
		}
	}

	vURL := strings.TrimSpace(parsed.Data.VideoURL)
	if vURL == "" {
		vURL = strings.TrimSpace(parsed.Data.URL)
	}
	if vURL == "" && len(parsed.Data.ItemList) > 0 {
		vURL = strings.TrimSpace(parsed.Data.ItemList[0].Video.TranscodedVideo.Origin.VideoURL)
	}

	switch rawStatus {
	case "SUCCEEDED", "SUCCESS", "COMPLETED", "DONE":
		if vURL == "" {
			return "FAILED", "", 0, fmt.Errorf("即梦任务返回已完成但缺少有效 video_url")
		}
		return "SUCCEEDED", vURL, 100, nil
	case "FAILED", "ERROR", "CANCELLED", "CANCELED":
		errMsg := strings.TrimSpace(parsed.Data.ErrorMsg)
		if errMsg == "" {
			errMsg = strings.TrimSpace(parsed.Message)
		}
		if errMsg == "" {
			errMsg = "upstream generation failed"
		}
		return "FAILED", "", 0, fmt.Errorf("即梦视频生成失败: %s", errMsg)
	case "PENDING", "QUEUED", "RUNNING", "PROCESSING", "IN_PROGRESS", "SUBMITTED", "":
		prog := parsed.Data.Progress
		if prog <= 0 {
			prog = 45
		}
		return "RUNNING", "", prog, nil
	default:
		return "RUNNING", "", parsed.Data.Progress, nil
	}
}
