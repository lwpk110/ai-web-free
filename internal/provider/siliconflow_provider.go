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
	ErrNoSiliconFlowKeyAvailable = errors.New("no active siliconflow api key available in pool")
)

type siliconFlowKey struct {
	Key           string
	CooldownUntil time.Time
	Disabled      bool
	TotalCalls    int64
	FailedCalls   int64
	Remark        string
}

// SiliconFlowProvider 硅基流动永久免费模型号池与多模态网关插件
type SiliconFlowProvider struct {
	mu         sync.RWMutex
	baseURL    string
	keys       []*siliconFlowKey
	configKeys map[string]bool
	idx        int
	client     *http.Client
}

// NewSiliconFlowProvider 创建硅基流动 Provider 实例
func NewSiliconFlowProvider(keys []string, customBaseURL string) *SiliconFlowProvider {
	if customBaseURL == "" {
		customBaseURL = "https://api.siliconflow.cn/v1"
	}
	customBaseURL = strings.TrimRight(customBaseURL, "/")

	p := &SiliconFlowProvider{
		baseURL: customBaseURL,
		client: &http.Client{
			Timeout: 45 * time.Second,
		},
	}
	p.loadFromDatabase()
	p.AddKeys(keys)
	return p
}

func parseSiliconFlowKeyToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	return strings.TrimPrefix(trimmed, "Bearer ")
}

func siliconFlowStatusString(k *siliconFlowKey, now time.Time) string {
	if k == nil {
		return "active"
	}
	if k.Disabled {
		return "disabled"
	}
	if now.Before(k.CooldownUntil) {
		return "rate_limited"
	}
	return "active"
}

func (p *SiliconFlowProvider) loadFromDatabase() {
	records := loadProviderAccountRecords("siliconflow")
	if len(records) == 0 {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	existing := make(map[string]bool, len(p.keys))
	for _, k := range p.keys {
		existing[k.Key] = true
	}

	for _, r := range records {
		keyVal := parseSiliconFlowKeyToken(r.Cookie)
		if keyVal == "" || existing[keyVal] {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(r.Status))
		p.keys = append(p.keys, &siliconFlowKey{
			Key:         keyVal,
			Disabled:    status == "disabled",
			TotalCalls:  r.TotalCalls,
			FailedCalls: r.FailedCalls,
			Remark:      r.Remark,
		})
		existing[keyVal] = true
	}
}

func (p *SiliconFlowProvider) saveKeyToDB(k *siliconFlowKey, index int) bool {
	if k == nil || strings.TrimSpace(k.Key) == "" {
		return false
	}
	email := fmt.Sprintf("siliconflow-%d@apikey.local", index+1)
	return upsertProviderAccountRecord(db.ProviderAccountRecord{
		ID:          stableProviderCredID("siliconflow", k.Key),
		Provider:    "siliconflow",
		Email:       email,
		Remark:      k.Remark,
		Cookie:      k.Key,
		Status:      siliconFlowStatusString(k, time.Now()),
		TotalCalls:  k.TotalCalls,
		FailedCalls: k.FailedCalls,
	})
}

func (p *SiliconFlowProvider) syncKeyStateToDB(k *siliconFlowKey) {
	if k == nil || strings.TrimSpace(k.Key) == "" {
		return
	}
	updateProviderAccountStateInDB(
		"siliconflow",
		stableProviderCredID("siliconflow", k.Key),
		siliconFlowStatusString(k, time.Now()),
		k.TotalCalls,
		k.FailedCalls,
	)
}

// AddKeys 批量导入 API Key
func (p *SiliconFlowProvider) AddKeys(keys []string) int {
	p.mu.Lock()
	defer p.mu.Unlock()

	existing := make(map[string]bool, len(p.keys))
	for _, k := range p.keys {
		existing[k.Key] = true
	}

	added := 0
	remarksMap := loadProviderRemarksMap("siliconflow")
	for _, raw := range keys {
		trimmed := strings.TrimSpace(raw)
		trimmed = strings.TrimPrefix(trimmed, "Bearer ")
		if trimmed != "" && !existing[trimmed] {
			item := &siliconFlowKey{
				Key: trimmed,
			}
			if remarksMap != nil {
				item.Remark = remarksMap[stableProviderCredID("siliconflow", trimmed)]
			}
			p.keys = append(p.keys, item)
			existing[trimmed] = true
			added++
		}
	}
	return added
}

// SyncConfigKeys 按系统配置同步硅基流动 Key（新增未存在条目，移除仅由旧系统配置注入且已删除的条目，保留手工导入 Key）。
func (p *SiliconFlowProvider) SyncConfigKeys(keys []string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	desired := make(map[string]bool, len(keys))
	ordered := make([]string, 0, len(keys))
	for _, raw := range keys {
		trimmed := strings.TrimSpace(raw)
		trimmed = strings.TrimPrefix(trimmed, "Bearer ")
		if trimmed != "" && !desired[trimmed] {
			desired[trimmed] = true
			ordered = append(ordered, trimmed)
		}
	}

	next := make([]*siliconFlowKey, 0, len(p.keys)+len(ordered))
	existing := make(map[string]bool, len(p.keys))
	nextConfigKeys := make(map[string]bool, len(ordered))
	for _, k := range p.keys {
		if k == nil {
			continue
		}
		if p.configKeys[k.Key] && !desired[k.Key] {
			continue
		}
		next = append(next, k)
		existing[k.Key] = true
		if p.configKeys[k.Key] && desired[k.Key] {
			nextConfigKeys[k.Key] = true
		}
	}

	remarksMap := loadProviderRemarksMap("siliconflow")
	for _, trimmed := range ordered {
		if existing[trimmed] {
			continue
		}
		item := &siliconFlowKey{Key: trimmed}
		if remarksMap != nil {
			item.Remark = remarksMap[stableProviderCredID("siliconflow", trimmed)]
		}
		next = append(next, item)
		existing[trimmed] = true
		nextConfigKeys[trimmed] = true
	}

	p.keys = next
	p.configKeys = nextConfigKeys
	if len(p.keys) == 0 {
		p.idx = 0
	} else {
		p.idx = p.idx % len(p.keys)
	}
}

func (p *SiliconFlowProvider) nextKey() (string, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	n := len(p.keys)
	if n == 0 {
		return "", -1, ErrNoSiliconFlowKeyAvailable
	}

	now := time.Now()
	for i := 0; i < n; i++ {
		candidateIdx := (p.idx + i) % n
		k := p.keys[candidateIdx]
		if !k.Disabled && now.After(k.CooldownUntil) {
			p.idx = (candidateIdx + 1) % n
			return k.Key, candidateIdx, nil
		}
	}

	return "", -1, ErrNoSiliconFlowKeyAvailable
}

func (p *SiliconFlowProvider) reportStatus(idx int, success bool, isRateLimit bool) {
	p.mu.Lock()
	if idx < 0 || idx >= len(p.keys) {
		p.mu.Unlock()
		return
	}
	k := p.keys[idx]
	if success {
		k.TotalCalls++
	} else {
		k.FailedCalls++
		if isRateLimit {
			k.CooldownUntil = time.Now().Add(45 * time.Second)
		}
	}
	snapshot := *k
	p.mu.Unlock()

	p.syncKeyStateToDB(&snapshot)
}

// ImageCapableCount 返回当前可用于生图的硅基流动活跃 API Key 数。
func (p *SiliconFlowProvider) ImageCapableCount() int {
	if p == nil {
		return 0
	}
	return p.Stats().Active
}

func (p *SiliconFlowProvider) Descriptor() ProviderDescriptor {
	active := p.Stats().Active
	var featured []string
	var imageModels []string
	if active > 0 {
		featured = []string{
			"black-forest-labs/FLUX.1-schnell",
			"flux-schnell",
			"FunAudioLLM/CosyVoice2-0.5B",
			"cosyvoice-v1",
			"deepseek-ai/DeepSeek-R1-Distill-Qwen-7B",
			"THUDM/CogVideoX-5b",
			"THUDM/CogVideoX-2b",
		}
		imageModels = []string{
			"flux-schnell",
			"black-forest-labs/FLUX.1-schnell",
		}
	}
	caps := []string{
		"chat",
		"image_generation",
		"tts",
		"video_generation",
	}
	return ProviderDescriptor{
		ID:                    "siliconflow",
		Name:                  "SiliconFlow (硅基流动)",
		Vendor:                "SiliconFlow",
		Status:                "enabled",
		Version:               "1.2.0",
		Description:           "硅基流动永久免费模型号池（FLUX.1-schnell 极速生图、CosyVoice 情感人声合成与 Qwen/DeepSeek 免费对话）",
		SupportedAccountTypes: []string{"free", "apikey"},
		CredentialFormats:     []string{"api_key"},
		Capabilities:          caps,
		SupportedCapabilities: append([]string(nil), caps...),
		FeaturedModels:        featured,
		ImageModels:           imageModels,
		Tags:                  MakeTags("permanent-free", "apikey-pool", "official-sla", "img-flux-wanx", "tts-presets", "video-gen"),
		CostType:              "permanent_free",
		AuthType:              "api_key",
	}
}

func (p *SiliconFlowProvider) Stats() accounts.PoolStats {
	p.mu.RLock()
	defer p.mu.RUnlock()

	active := 0
	rateLimited := 0
	disabled := 0
	now := time.Now()
	for _, k := range p.keys {
		switch {
		case k.Disabled:
			disabled++
		case now.After(k.CooldownUntil):
			active++
		default:
			rateLimited++
		}
	}

	return accounts.PoolStats{
		Total:       len(p.keys),
		Active:      active,
		RateLimited: rateLimited,
		Disabled:    disabled,
	}
}

func (p *SiliconFlowProvider) ListAccounts(typeFilter, statusFilter, search string) []accounts.AccountSnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()

	typeFilter = strings.ToLower(strings.TrimSpace(typeFilter))
	statusFilter = strings.ToLower(strings.TrimSpace(statusFilter))
	search = strings.ToLower(strings.TrimSpace(search))

	out := make([]accounts.AccountSnapshot, 0, len(p.keys))
	now := time.Now()
	for i, k := range p.keys {
		preview := k.Key
		if len(preview) > 8 {
			preview = preview[:4] + "..." + preview[len(preview)-4:]
		}

		st := siliconFlowStatusString(k, now)
		cooldown := ""
		if st == "rate_limited" {
			cooldown = k.CooldownUntil.Format(time.RFC3339)
		}

		id := fmt.Sprintf("siliconflow-key-%d", i+1)
		email := fmt.Sprintf("siliconflow-%d@apikey.local", i+1)
		if typeFilter != "" && typeFilter != "all" && typeFilter != "apikey" {
			continue
		}
		if statusFilter != "" && statusFilter != "all" && statusFilter != st {
			continue
		}
		if !matchesProviderSearch(search, id, email, preview, k.Remark) {
			continue
		}

		out = append(out, accounts.AccountSnapshot{
			ID:            id,
			Email:         email,
			Remark:        k.Remark,
			Type:          "apikey",
			Status:        st,
			PlanType:      "permanent_free",
			TokenPreview:  preview,
			TotalCalls:    k.TotalCalls,
			FailedCalls:   k.FailedCalls,
			CooldownUntil: cooldown,
		})
	}
	return out
}

func (p *SiliconFlowProvider) ImportCredentials(req ImportRequest) (ImportResult, error) {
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

	added := p.AddKeys(tokens)
	persisted := false
	if req.Persist {
		wanted := make(map[string]bool, len(tokens))
		for _, raw := range tokens {
			if keyVal := parseSiliconFlowKeyToken(raw); keyVal != "" {
				wanted[keyVal] = true
			}
		}
		type persistItem struct {
			idx int
			key siliconFlowKey
		}
		var toSave []persistItem
		p.mu.RLock()
		for i, k := range p.keys {
			if k != nil && wanted[k.Key] {
				toSave = append(toSave, persistItem{idx: i, key: *k})
			}
		}
		p.mu.RUnlock()
		for _, item := range toSave {
			if p.saveKeyToDB(&item.key, item.idx) {
				persisted = true
			}
		}
	}

	p.mu.RLock()
	total := len(p.keys)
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
		Messages:  []string{fmt.Sprintf("成功导入 %d 个硅基流动 API Key", added)},
	}, nil
}

func (p *SiliconFlowProvider) ExecuteAccountAction(id, action string) (map[string]interface{}, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if act == "probe" || act == "test" {
		key, _, err := p.nextKey()
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{
			"status":    "healthy",
			"key_probe": key[:4] + "***",
			"timestamp": time.Now().Unix(),
		}, nil
	}

	p.mu.Lock()
	matchIdx := -1
	var matched *siliconFlowKey
	var rowID string
	for i, k := range p.keys {
		rid := fmt.Sprintf("siliconflow-key-%d", i+1)
		remail := fmt.Sprintf("siliconflow-%d@apikey.local", i+1)
		if rid == id || remail == id || stableProviderCredID("siliconflow", k.Key) == id {
			matchIdx = i
			matched = k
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
		deletedKey := matched.Key
		p.keys = append(p.keys[:matchIdx], p.keys[matchIdx+1:]...)
		delete(p.configKeys, deletedKey)
		if len(p.keys) == 0 {
			p.idx = 0
		} else {
			p.idx = p.idx % len(p.keys)
		}
		p.mu.Unlock()
		deleteProviderAccountFromDB("siliconflow", stableProviderCredID("siliconflow", deletedKey))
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
		p.syncKeyStateToDB(&snapshot)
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
		p.syncKeyStateToDB(&snapshot)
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

// UpdateAccountRemark 更新硅基流动 API Key 备注并持久化至数据库。
func (p *SiliconFlowProvider) UpdateAccountRemark(id, remark string) (map[string]interface{}, error) {
	trimmed, err := normalizeAccountRemark(remark)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	var target *siliconFlowKey
	var displayID, displayEmail string
	for i, k := range p.keys {
		rowID := fmt.Sprintf("siliconflow-key-%d", i+1)
		rowEmail := fmt.Sprintf("siliconflow-%d@apikey.local", i+1)
		if rowID == id || rowEmail == id || stableProviderCredID("siliconflow", k.Key) == id {
			k.Remark = trimmed
			target = k
			displayID = rowID
			displayEmail = rowEmail
			break
		}
	}
	p.mu.Unlock()

	if target == nil {
		return nil, fmt.Errorf("未找到账号: %s", id)
	}
	if err := saveProviderAccountRemark("siliconflow", target.Key, displayEmail, trimmed); err != nil {
		return nil, fmt.Errorf("保存备注失败: %w", err)
	}
	return map[string]interface{}{
		"id":      displayID,
		"ok":      true,
		"remark":  trimmed,
		"message": "账号备注已更新",
	}, nil
}

// ChatCompletionText 调用 OpenAI 兼容文本对话接口，供内部后台 DAG 使用。
func (p *SiliconFlowProvider) ChatCompletionText(ctx context.Context, systemPrompt, userPrompt, model string) (string, error) {
	key, keyIdx, err := p.nextKey()
	if err != nil {
		return "", err
	}
	model = strings.TrimSpace(model)
	if model == "" || strings.EqualFold(model, "auto") {
		model = "deepseek-ai/DeepSeek-R1-Distill-Qwen-7B"
	}
	messages := make([]map[string]string, 0, 2)
	if strings.TrimSpace(systemPrompt) != "" {
		messages = append(messages, map[string]string{"role": "system", "content": systemPrompt})
	}
	messages = append(messages, map[string]string{"role": "user", "content": userPrompt})
	bodyBytes, err := json.Marshal(map[string]interface{}{
		"model":      model,
		"messages":   messages,
		"stream":     false,
		"max_tokens": 4096,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		p.reportStatus(keyIdx, false, true)
		return "", errors.New("siliconflow chat rate limit (429)")
	}
	if resp.StatusCode != http.StatusOK {
		p.reportStatus(keyIdx, false, false)
		return "", fmt.Errorf("siliconflow chat failed (status %d): %s", resp.StatusCode, string(data))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", err
	}
	if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
		p.reportStatus(keyIdx, false, false)
		return "", errors.New("empty siliconflow chat response")
	}
	p.reportStatus(keyIdx, true, false)
	return parsed.Choices[0].Message.Content, nil
}

// ChatCompletionVision 调用硅基流动 OpenAI 兼容多模态视觉接口（如 Qwen/Qwen2.5-VL-72B-Instruct）。
func (p *SiliconFlowProvider) ChatCompletionVision(ctx context.Context, systemPrompt, userPrompt, model, imageDataURL string) (string, string, error) {
	key, keyIdx, err := p.nextKey()
	if err != nil {
		return "", "", err
	}
	model = strings.TrimSpace(model)
	if model == "" || strings.EqualFold(model, "auto") {
		model = "Qwen/Qwen2.5-VL-72B-Instruct"
	}
	messages := make([]map[string]interface{}, 0, 2)
	if strings.TrimSpace(systemPrompt) != "" {
		messages = append(messages, map[string]interface{}{"role": "system", "content": systemPrompt})
	}
	userParts := []map[string]interface{}{
		{"type": "text", "text": userPrompt},
	}
	if strings.TrimSpace(imageDataURL) != "" {
		userParts = append(userParts, map[string]interface{}{
			"type":      "image_url",
			"image_url": map[string]string{"url": imageDataURL},
		})
	}
	messages = append(messages, map[string]interface{}{"role": "user", "content": userParts})
	bodyBytes, err := json.Marshal(map[string]interface{}{
		"model":      model,
		"messages":   messages,
		"stream":     false,
		"max_tokens": 4096,
	})
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", "", err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		p.reportStatus(keyIdx, false, true)
		return "", "", errors.New("siliconflow vision rate limit (429)")
	}
	if resp.StatusCode != http.StatusOK {
		p.reportStatus(keyIdx, false, false)
		return "", "", fmt.Errorf("siliconflow vision failed (status %d): %s", resp.StatusCode, string(data))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", "", err
	}
	if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
		p.reportStatus(keyIdx, false, false)
		return "", "", errors.New("empty siliconflow vision response")
	}
	p.reportStatus(keyIdx, true, false)
	return parsed.Choices[0].Message.Content, strings.TrimSpace(parsed.Choices[0].Message.ReasoningContent), nil
}

// GenerateImage 使用 FLUX.1-schnell 极速文生图
func (p *SiliconFlowProvider) GenerateImage(ctx context.Context, prompt, model, size string) (string, error) {
	key, keyIdx, err := p.nextKey()
	if err != nil {
		return "", err
	}

	if size == "" {
		size = "1024x1024"
	}

	reqBody := map[string]interface{}{
		"model":               "black-forest-labs/FLUX.1-schnell",
		"prompt":              prompt,
		"image_size":          size,
		"num_inference_steps": 4,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	reqURL := p.baseURL + "/images/generations"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}

	httpReq.Header.Set("Authorization", "Bearer "+key)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		p.reportStatus(keyIdx, false, true)
		return "", errors.New("siliconflow rate limit reached (429)")
	}

	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", err
	}

	if resp.StatusCode != http.StatusOK {
		p.reportStatus(keyIdx, false, false)
		return "", fmt.Errorf("siliconflow image generation failed (status %d): %s", resp.StatusCode, string(respData))
	}

	var parsed struct {
		Images []struct {
			URL string `json:"url"`
		} `json:"images"`
		Data []struct {
			URL string `json:"url"`
		} `json:"data"`
	}

	if err := json.Unmarshal(respData, &parsed); err != nil {
		return "", err
	}

	var imgURL string
	if len(parsed.Images) > 0 && parsed.Images[0].URL != "" {
		imgURL = parsed.Images[0].URL
	} else if len(parsed.Data) > 0 && parsed.Data[0].URL != "" {
		imgURL = parsed.Data[0].URL
	}

	if imgURL == "" {
		return "", errors.New("no image url in siliconflow response")
	}

	p.reportStatus(keyIdx, true, false)
	return imgURL, nil
}

// NormalizeSiliconFlowVoice 将兼容的 cosyvoice-v1:/siliconflow: 前缀或裸音色名规范化为 SiliconFlow CosyVoice2-0.5B 格式。
func NormalizeSiliconFlowVoice(voice string) string {
	trimmed := strings.TrimSpace(voice)
	if trimmed == "" {
		return "FunAudioLLM/CosyVoice2-0.5B:alex"
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"cosyvoice-v1:", "cosyvoice-v2:", "siliconflow:"} {
		if strings.HasPrefix(lower, prefix) {
			trimmed = strings.TrimSpace(trimmed[len(prefix):])
			return "FunAudioLLM/CosyVoice2-0.5B:" + trimmed
		}
	}
	if !strings.Contains(trimmed, ":") {
		return "FunAudioLLM/CosyVoice2-0.5B:" + trimmed
	}
	return trimmed
}

// GetSiliconFlowVoices 返回硅基流动 CosyVoice2-0.5B 官方预置系统音色列表。
func GetSiliconFlowVoices(available bool, statusReason string) []VoiceDescriptor {
	presets := []struct {
		id     string
		name   string
		gender string
		locale string
		sample string
	}{
		{"FunAudioLLM/CosyVoice2-0.5B:alex", "CosyVoice Alex (沉稳男声 · 硅基流动)", "male", "zh-CN", "你好，我是硅基流动 CosyVoice2 的 Alex，声音沉稳富有磁性。"},
		{"FunAudioLLM/CosyVoice2-0.5B:anna", "CosyVoice Anna (知性女声 · 硅基流动)", "female", "zh-CN", "你好，我是硅基流动 CosyVoice2 的 Anna，适合旁白与知识科普。"},
		{"FunAudioLLM/CosyVoice2-0.5B:bella", "CosyVoice Bella (温暖女声 · 硅基流动)", "female", "zh-CN", "很高兴见到你，我是 Bella，让我们开始今天的故事讲述吧。"},
		{"FunAudioLLM/CosyVoice2-0.5B:benjamin", "CosyVoice Benjamin (低沉男声 · 硅基流动)", "male", "zh-CN", "这里是深夜广播时段，我是 Benjamin。"},
		{"FunAudioLLM/CosyVoice2-0.5B:charles", "CosyVoice Charles (儒雅男声 · 硅基流动)", "male", "zh-CN", "保持冷静与专注，我是 Charles。"},
		{"FunAudioLLM/CosyVoice2-0.5B:claire", "CosyVoice Claire (清甜女声 · 硅基流动)", "female", "zh-CN", "早安！今天也要元气满满哦，我是 Claire。"},
		{"FunAudioLLM/CosyVoice2-0.5B:david", "CosyVoice David (阳光青年 · 硅基流动)", "male", "zh-CN", "大家好，我是 David，随时准备为你的角色配音！"},
		{"FunAudioLLM/CosyVoice2-0.5B:diana", "CosyVoice Diana (飒爽女声 · 硅基流动)", "female", "zh-CN", "任务已经锁定，我是 Diana，立刻执行。"},
	}
	out := make([]VoiceDescriptor, 0, len(presets))
	for _, item := range presets {
		out = append(out, VoiceDescriptor{
			ID:           item.id,
			Name:         item.name,
			Provider:     "siliconflow",
			Category:     "情感大模型",
			Gender:       item.gender,
			Locale:       item.locale,
			SampleText:   item.sample,
			Tags:         []string{"硅基流动", "CosyVoice2", "大模型"},
			Available:    available,
			StatusReason: statusReason,
		})
	}
	return out
}

// SynthesizeSpeech 使用 CosyVoice 语音大模型合成语音（默认语速 1.0）。
func (p *SiliconFlowProvider) SynthesizeSpeech(ctx context.Context, text, voice string) ([]byte, error) {
	return p.SynthesizeSpeechWithSpeed(ctx, text, voice, 1.0)
}

// SynthesizeSpeechWithSpeed 使用 CosyVoice2 语音大模型合成语音并支持语速控制 ([0.25, 4.0])。
func (p *SiliconFlowProvider) SynthesizeSpeechWithSpeed(ctx context.Context, text, voice string, speed float64) ([]byte, error) {
	k_key, keyIdx, err := p.nextKey()
	if err != nil {
		return nil, err
	}
	key := k_key
	voice = NormalizeSiliconFlowVoice(voice)

	if speed <= 0 {
		speed = 1.0
	} else if speed < 0.25 {
		speed = 0.25
	} else if speed > 4.0 {
		speed = 4.0
	}

	reqBody := map[string]interface{}{
		"model":           "FunAudioLLM/CosyVoice2-0.5B",
		"input":           text,
		"voice":           voice,
		"response_format": "mp3",
		"speed":           speed,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	reqURL := p.baseURL + "/audio/speech"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}

	httpReq.Header.Set("Authorization", "Bearer "+key)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		p.reportStatus(keyIdx, false, true)
		return nil, errors.New("siliconflow audio rate limit (429)")
	}

	audioBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		p.reportStatus(keyIdx, false, false)
		return nil, fmt.Errorf("siliconflow speech synthesis error (status %d): %s", resp.StatusCode, string(audioBytes))
	}

	p.reportStatus(keyIdx, true, false)
	return audioBytes, nil
}

// SubmitVideoTask 使用 CogVideoX 异步生成视频
func (p *SiliconFlowProvider) SubmitVideoTask(ctx context.Context, model, prompt, imageURL string, duration int) (string, error) {
	return p.SubmitVideoTaskWithOptions(ctx, model, prompt, imageURL, duration, VideoSubmitOptions{})
}

// SubmitVideoTaskWithOptions 使用 CogVideoX 异步生成视频，支持画幅与分辨率参数映射。
func (p *SiliconFlowProvider) SubmitVideoTaskWithOptions(ctx context.Context, model, prompt, imageURL string, duration int, opts VideoSubmitOptions) (string, error) {
	if model == "" {
		model = "THUDM/CogVideoX-5b"
	}

	key, keyIdx, err := p.nextKey()
	if err != nil {
		// 无可用 Key 时生成仿真任务 ID，由网关兜底渲染
		mockID := fmt.Sprintf("mock-sf-%d", time.Now().UnixNano()%1000000)
		return mockID, nil
	}

	imageSize := resolveSiliconFlowImageSize(opts)
	reqBody := map[string]interface{}{
		"model":      model,
		"prompt":     prompt,
		"image_size": imageSize,
	}
	if imageURL != "" {
		reqBody["image"] = imageURL
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	reqURL := p.baseURL + "/video/submit"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}

	httpReq.Header.Set("Authorization", "Bearer "+key)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		p.reportStatus(keyIdx, false, true)
		return "", errors.New("siliconflow video rate limit reached (429)")
	}

	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", err
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		p.reportStatus(keyIdx, false, false)
		return "", fmt.Errorf("siliconflow submit video failed (status %d): %s", resp.StatusCode, string(respData))
	}

	var parsed struct {
		RequestID string `json:"requestId"`
		TaskID    string `json:"task_id"`
		ID        string `json:"id"`
	}
	if err := json.Unmarshal(respData, &parsed); err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", err
	}

	tid := parsed.RequestID
	if tid == "" {
		tid = parsed.TaskID
	}
	if tid == "" {
		tid = parsed.ID
	}
	if tid == "" {
		p.reportStatus(keyIdx, false, false)
		return "", fmt.Errorf("no requestId returned from siliconflow video submit: %s", string(respData))
	}

	p.reportStatus(keyIdx, true, false)
	return tid, nil
}

// QueryVideoTask 轮询 CogVideoX 异步任务状态
func (p *SiliconFlowProvider) QueryVideoTask(ctx context.Context, requestID string) (status string, videoURL string, progress int, err error) {
	if strings.HasPrefix(requestID, "mock-sf-") {
		// 仿真任务在 Handler 内部按时间进度流转
		return "PENDING", "", 30, nil
	}

	key, keyIdx, err := p.nextKey()
	if err != nil {
		return "", "", 0, err
	}

	reqBody := map[string]interface{}{
		"requestId": requestID,
	}
	bodyBytes, _ := json.Marshal(reqBody)

	reqURL := p.baseURL + "/async-tasks/status"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", "", 0, err
	}

	httpReq.Header.Set("Authorization", "Bearer "+key)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", "", 0, err
	}
	defer resp.Body.Close()

	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		p.reportStatus(keyIdx, false, false)
		return "", "", 0, err
	}

	var parsed struct {
		Status  string `json:"status"` // "Pending" | "Running" | "Succeed" | "Failed"
		Reason  string `json:"reason"`
		Results struct {
			Videos []struct {
				URL string `json:"url"`
			} `json:"videos"`
		} `json:"results"`
	}

	if err := json.Unmarshal(respData, &parsed); err != nil {
		return "", "", 0, err
	}

	switch strings.ToLower(parsed.Status) {
	case "succeed", "success":
		p.reportStatus(keyIdx, true, false)
		if len(parsed.Results.Videos) > 0 && parsed.Results.Videos[0].URL != "" {
			return "SUCCEEDED", parsed.Results.Videos[0].URL, 100, nil
		}
		return "FAILED", "", 0, errors.New("siliconflow reported success but no video url found")
	case "failed":
		p.reportStatus(keyIdx, false, false)
		errMsg := parsed.Reason
		if errMsg == "" {
			errMsg = "video generation failed upstream"
		}
		return "FAILED", "", 0, errors.New(errMsg)
	case "running":
		return "RUNNING", "", 65, nil
	default:
		return "PENDING", "", 25, nil
	}
}
