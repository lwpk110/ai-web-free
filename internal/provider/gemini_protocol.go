package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ai-web-free/httpclient"
	officialtypes "ai-web-free/typings/official"
)

var (
	reGeminiSNlM0e = regexp.MustCompile(`"SNlM0e"\s*:\s*"([^"]+)"`)
	reGeminiBL     = regexp.MustCompile(`"cfb2h"\s*:\s*"([^"]+)"`)
	reGeminiFSID   = regexp.MustCompile(`"FdrFJe"\s*:\s*"([^"]+)"`)
	reGeminiEmail  = regexp.MustCompile(`"([a-zA-Z0-9._%+-]+@(?:gmail\.com|googlemail\.com|[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}))"`)
	reGoogleImgURL = regexp.MustCompile(`https://(?:lh\d+\.googleusercontent\.com|encrypted-tbn\d*\.gstatic\.com|ggpht\.com|contribution\.usercontent\.google\.com)/[^\s"\\\]>]+`)
	reGoogleVidURL = regexp.MustCompile(`https://[^\s"\\\]>]+(?:\.mp4|video_download|storage\.googleapis\.com/[^\s"\\\]>]+)`)
)

type geminiPageContext struct {
	SNlM0e string
	BL     string
	FSID   string
	Email  string
	Tier   string
}

type GeminiImageInput struct {
	Data        []byte
	Filename    string
	ContentType string
}

type GeminiGeneratedImage struct {
	URL           string
	B64JSON       string
	MimeType      string
	RevisedPrompt string
}

type GeminiImageResult struct {
	AccountID  string
	Email      string
	Proxy      string
	Model      string
	Attempts   int
	Trace      string
	DurationMs int64
	Images     []GeminiGeneratedImage
}

type GeminiChatResult struct {
	Statuses   []int
	TokenChan  <-chan string
	Cancel     func()
	AccountID  string
	Email      string
	Proxy      string
	Attempts   int
	Trace      string
	StatusCode int
}

func (p *GeminiProvider) fetchGeminiPageContext(ctx context.Context, acct *geminiAccount) (geminiPageContext, int, error) {
	reqURL := strings.TrimRight(p.geminiBaseURL, "/") + "/app"
	ua := geminiUserAgentForProfile(acct.TLSProfile)
	resp, _, err := p.doRequestWithStickyProxy(ctx, acct, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
		headers := httpclient.Headers{
			"User-Agent":                ua,
			"Accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
			"Accept-Language":           "en-US,en;q=0.9,zh-CN;q=0.8",
			"Cookie":                    acct.Cookie,
			"Referer":                   strings.TrimRight(p.geminiBaseURL, "/") + "/",
			"Upgrade-Insecure-Requests": "1",
		}
		return http.MethodGet, reqURL, headers, nil, nil, nil
	})
	if err != nil {
		return geminiPageContext{}, 0, err
	}
	RecordChatRetryAfter(ctx, resp.Header.Get("Retry-After"))
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if readErr != nil {
		return geminiPageContext{}, resp.StatusCode, readErr
	}
	bodyStr := string(bodyBytes)

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return geminiPageContext{}, resp.StatusCode, fmt.Errorf("Gemini 页面鉴权失败 HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return geminiPageContext{}, resp.StatusCode, fmt.Errorf("Gemini 页面返回异常 HTTP %d", resp.StatusCode)
	}

	var pg geminiPageContext
	if m := reGeminiSNlM0e.FindStringSubmatch(bodyStr); len(m) == 2 {
		pg.SNlM0e = m[1]
	}
	if m := reGeminiBL.FindStringSubmatch(bodyStr); len(m) == 2 {
		pg.BL = m[1]
	} else {
		pg.BL = "boq_assistant-bard-web-server_20250301.00_p0"
	}
	if m := reGeminiFSID.FindStringSubmatch(bodyStr); len(m) == 2 {
		pg.FSID = m[1]
	}
	if pg.SNlM0e == "" {
		return geminiPageContext{}, http.StatusUnauthorized, errors.New("未提取到 SNlM0e 令牌，Google 登录态可能已失效")
	}

	lower := strings.ToLower(bodyStr)
	pg.Tier = "free"
	if strings.Contains(lower, "ai ultra") || strings.Contains(lower, "gemini_ultra") {
		pg.Tier = "ultra"
	} else if strings.Contains(lower, "gemini_advanced") || strings.Contains(lower, "ai pro") || strings.Contains(lower, `"is_plus":true`) {
		pg.Tier = "pro"
	}

	for _, match := range reGeminiEmail.FindAllStringSubmatch(bodyStr, 8) {
		if len(match) == 2 {
			cand := strings.TrimSpace(match[1])
			lc := strings.ToLower(cand)
			if !strings.Contains(lc, "noreply") && !strings.Contains(lc, "example.com") && !strings.Contains(lc, "google.com") {
				pg.Email = cand
				break
			}
		}
	}
	return pg, resp.StatusCode, nil
}

func (p *GeminiProvider) rotateGoogleCookies(ctx context.Context, acct *geminiAccount) error {
	if acct == nil || strings.TrimSpace(acct.Cookie) == "" {
		return nil
	}
	reqURL := strings.TrimRight(p.rotateBaseURL, "/") + "/RotateCookies"
	ua := geminiUserAgentForProfile(acct.TLSProfile)
	payload := []byte(`[000,"-0000000000000000000"]`)
	resp, _, err := p.doRequestWithStickyProxy(ctx, acct, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
		headers := httpclient.Headers{
			"User-Agent":   ua,
			"Content-Type": "application/json",
			"Origin":       strings.TrimRight(p.geminiBaseURL, "/"),
			"Cookie":       acct.Cookie,
		}
		return http.MethodPost, reqURL, headers, nil, payload, nil
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))

	if setCookies := resp.Header.Values("Set-Cookie"); len(setCookies) > 0 {
		var pairs []string
		for _, raw := range setCookies {
			first := strings.SplitN(raw, ";", 2)[0]
			if strings.Contains(first, "=") {
				pairs = append(pairs, strings.TrimSpace(first))
			}
		}
		if len(pairs) > 0 {
			updated := strings.Join(pairs, "; ")
			acct.Cookie = mergeCookieStrings(acct.Cookie, updated)
			p.updateAccountCookieValue(acct.ID, updated)
		}
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		p.markAccountPSIDTSRotated(acct.ID, time.Now())
	}
	return nil
}

func applyPageContextToAccount(acct *geminiAccount, pg geminiPageContext, syncedAt string) {
	if acct == nil {
		return
	}
	acct.SNlM0eReady = pg.SNlM0e != ""
	if syncedAt != "" {
		acct.SNlM0eSyncedAt = syncedAt
	}
	acct.BLPresent = pg.BL != ""
	acct.FSIDPresent = pg.FSID != ""
	if pg.Tier != "" {
		acct.Tier = pg.Tier
	}
	if pg.Email != "" && isPlaceholderGeminiEmail(acct.Email) {
		acct.Email = pg.Email
	}
}

func (p *GeminiProvider) markAccountPageContextSynced(accountID string, pg geminiPageContext) {
	if strings.TrimSpace(accountID) == "" || pg.SNlM0e == "" {
		return
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	p.mu.Lock()
	defer p.mu.Unlock()
	if cur, _ := p.findAccountLocked(accountID); cur != nil {
		applyPageContextToAccount(cur, pg, nowStr)
		p.saveAccountToDB(cur)
	}
}

func (p *GeminiProvider) fetchGeminiPageContextWithRefresh(ctx context.Context, acct *geminiAccount) (geminiPageContext, int, error) {
	if needsPSIDTSRotation(acct) {
		_ = p.rotateGoogleCookies(ctx, acct)
	}
	pg, st, err := p.fetchGeminiPageContext(ctx, acct)
	if err == nil {
		p.markAccountPageContextSynced(acct.ID, pg)
		return pg, st, nil
	}
	// 若因登录态/SNlM0e 失败且存在持久化 Chrome Profile 目录，尝试通过 CDP 刷新 Cookie 后重试一次
	if (st == http.StatusUnauthorized || strings.Contains(strings.ToLower(err.Error()), "snlm0e")) &&
		acct != nil && acct.ProfileDir != "" && geminiProfileDirIfExists(acct.ID) != "" {
		p.mu.RLock()
		syncFn := p.syncProfileFn
		p.mu.RUnlock()
		var cdpInfo geminiProfileInfo
		var cdpErr error
		if syncFn != nil {
			cdpInfo, cdpErr = syncFn(ctx, acct)
		} else {
			unlock := p.acquireBrowserLock(acct.ID)
			cdpInfo, cdpErr = syncGeminiProfileViaCDP(ctx, acct)
			unlock()
		}
		if cdpErr == nil && cdpInfo.Cookie != "" {
			acct.Cookie = mergeCookieStrings(acct.Cookie, cdpInfo.Cookie)
			p.updateAccountCookieValue(acct.ID, cdpInfo.Cookie)
			pg2, st2, err2 := p.fetchGeminiPageContext(ctx, acct)
			if err2 == nil {
				p.markAccountPageContextSynced(acct.ID, pg2)
			}
			return pg2, st2, err2
		}
	}
	return pg, st, err
}

func (p *GeminiProvider) probeAccount(id string) (map[string]interface{}, error) {
	p.loadFromDatabase()
	p.mu.RLock()
	acct, _ := p.findAccountLocked(id)
	var acctCopy *geminiAccount
	if acct != nil {
		cp := *acct
		acctCopy = &cp
	}
	p.mu.RUnlock()

	if acctCopy == nil {
		return nil, fmt.Errorf("未找到账号: %s", id)
	}
	if acctCopy.Status == "disabled" {
		return map[string]interface{}{
			"id":     acctCopy.ID,
			"email":  acctCopy.Email,
			"ok":     false,
			"status": "disabled",
			"error":  "该账号已被手动停用",
		}, nil
	}
	if strings.TrimSpace(acctCopy.Cookie) == "" {
		return map[string]interface{}{
			"id":     acctCopy.ID,
			"email":  acctCopy.Email,
			"ok":     false,
			"status": "expired",
			"error":  "账号尚未配置有效 Cookie",
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	start := time.Now()
	pg, status, err := p.fetchGeminiPageContext(ctx, acctCopy)
	latency := time.Since(start).Milliseconds()

	if err != nil {
		p.reportAccountOutcome(acctCopy.ID, false, status, false, err.Error())
		outStatus := "error"
		if status == http.StatusUnauthorized || strings.Contains(strings.ToLower(err.Error()), "snlm0e") {
			outStatus = "expired"
		}
		return map[string]interface{}{
			"id":          acctCopy.ID,
			"email":       acctCopy.Email,
			"ok":          false,
			"status":      outStatus,
			"http_status": status,
			"latency_ms":  latency,
			"error":       err.Error(),
		}, nil
	}

	_ = p.rotateGoogleCookies(ctx, acctCopy)
	flowSess, flowErr := p.fetchFlowSession(ctx, acctCopy)
	flowOK := flowErr == nil && flowSess.AccessToken != ""

	nowStr := time.Now().UTC().Format(time.RFC3339)
	p.mu.Lock()
	if cur, _ := p.findAccountLocked(acctCopy.ID); cur != nil {
		cur.Status = "active"
		cur.LastError = ""
		cur.LastChecked = time.Now()
		applyPageContextToAccount(cur, pg, nowStr)
		if flowOK {
			cur.FlowAccess = true
			if flowSess.UserEmail != "" && isPlaceholderGeminiEmail(cur.Email) {
				cur.Email = flowSess.UserEmail
			}
			if flowSess.UserName != "" && cur.AccountName == "" {
				cur.AccountName = flowSess.UserName
			}
		}
		p.saveAccountToDB(cur)
		acctCopy.Email = cur.Email
		acctCopy.Tier = cur.Tier
		acctCopy.FlowAccess = cur.FlowAccess
	}
	p.mu.Unlock()

	models := p.CachedModels()
	return map[string]interface{}{
		"id":           acctCopy.ID,
		"email":        acctCopy.Email,
		"ok":           true,
		"status":       "active",
		"tier":         acctCopy.Tier,
		"flow_access":  acctCopy.FlowAccess,
		"latency_ms":   latency,
		"models_count": len(models),
		"models":       models,
		"message":      fmt.Sprintf("测活通过 · %s · Flow=%t (%dms)", acctCopy.Tier, acctCopy.FlowAccess, latency),
		"timestamp":    time.Now().Unix(),
	}, nil
}

func (p *GeminiProvider) syncAccountProfile(id string) (map[string]interface{}, error) {
	p.loadFromDatabase()
	p.mu.RLock()
	acct, _ := p.findAccountLocked(id)
	var acctCopy *geminiAccount
	if acct != nil {
		cp := *acct
		acctCopy = &cp
	}
	syncFn := p.syncProfileFn
	p.mu.RUnlock()

	if acctCopy == nil {
		return nil, fmt.Errorf("未找到账号: %s", id)
	}
	if acctCopy.Status == "disabled" {
		return map[string]interface{}{
			"id":     acctCopy.ID,
			"ok":     false,
			"status": "disabled",
			"error":  "该账号已被手动停用",
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var info geminiProfileInfo
	var httpErr error
	if pg, _, err := p.fetchGeminiPageContext(ctx, acctCopy); err == nil {
		info.Tier = pg.Tier
		info.Email = pg.Email
		info.SNlM0eReady = pg.SNlM0e != ""
		info.BLPresent = pg.BL != ""
		info.FSIDPresent = pg.FSID != ""
		_ = p.rotateGoogleCookies(ctx, acctCopy)
		info.Cookie = acctCopy.Cookie
	} else {
		httpErr = err
	}

	if flowSess, fErr := p.fetchFlowSession(ctx, acctCopy); fErr == nil && flowSess.AccessToken != "" {
		info.FlowAccess = true
		if flowSess.UserEmail != "" {
			info.Email = flowSess.UserEmail
		}
		if flowSess.UserName != "" {
			info.AccountName = flowSess.UserName
		}
	}

	// 若 HTTP 层未获取到有效邮箱或失效，且配置了测试钩子或存在持久化浏览器 Profile，则走 CDP 同步
	if (info.Email == "" || httpErr != nil) && (syncFn != nil || acctCopy.ProfileDir != "") {
		var cdpInfo geminiProfileInfo
		var cdpErr error
		if syncFn != nil {
			cdpInfo, cdpErr = syncFn(ctx, acctCopy)
		} else {
			unlock := p.acquireBrowserLock(acctCopy.ID)
			cdpInfo, cdpErr = syncGeminiProfileViaCDP(ctx, acctCopy)
			unlock()
		}
		if cdpErr == nil {
			if cdpInfo.Email != "" {
				info.Email = cdpInfo.Email
			}
			if cdpInfo.AccountName != "" {
				info.AccountName = cdpInfo.AccountName
			}
			if cdpInfo.Tier != "" {
				info.Tier = cdpInfo.Tier
			}
			if cdpInfo.FlowAccess {
				info.FlowAccess = true
			}
			if cdpInfo.SNlM0eReady {
				info.SNlM0eReady = true
			}
			if cdpInfo.BLPresent {
				info.BLPresent = true
			}
			if cdpInfo.FSIDPresent {
				info.FSIDPresent = true
			}
			if cdpInfo.Cookie != "" {
				info.Cookie = cdpInfo.Cookie
			}
		} else if httpErr != nil {
			p.reportAccountOutcome(acctCopy.ID, false, http.StatusUnauthorized, false, cdpErr.Error())
			return map[string]interface{}{
				"id":     acctCopy.ID,
				"ok":     false,
				"status": "expired",
				"error":  cdpErr.Error(),
			}, nil
		}
	} else if httpErr != nil {
		p.reportAccountOutcome(acctCopy.ID, false, http.StatusUnauthorized, false, httpErr.Error())
		return map[string]interface{}{
			"id":     acctCopy.ID,
			"ok":     false,
			"status": "expired",
			"error":  httpErr.Error(),
		}, nil
	}

	now := time.Now()
	p.mu.Lock()
	cur, _ := p.findAccountLocked(acctCopy.ID)
	if cur == nil {
		p.mu.Unlock()
		return nil, fmt.Errorf("账号已被移出号池: %s", id)
	}
	if info.Cookie != "" {
		cur.Cookie = mergeCookieStrings(cur.Cookie, info.Cookie)
	}
	if info.Email != "" && !isPlaceholderGeminiEmail(info.Email) && isPlaceholderGeminiEmail(cur.Email) {
		cur.Email = info.Email
	}
	if info.AccountName != "" {
		cur.AccountName = info.AccountName
	}
	if info.Tier != "" {
		cur.Tier = info.Tier
	}
	if info.FlowAccess {
		cur.FlowAccess = true
	}
	if info.SNlM0eReady {
		cur.SNlM0eReady = true
		cur.SNlM0eSyncedAt = now.UTC().Format(time.RFC3339)
	}
	if info.BLPresent {
		cur.BLPresent = true
	}
	if info.FSIDPresent {
		cur.FSIDPresent = true
	}
	cur.Status = "active"
	cur.LastError = ""
	cur.LastChecked = now
	cur.ProfileMeta = buildGeminiProfileMeta("sync_profile", cur)
	p.saveAccountToDB(cur)
	resEmail := cur.Email
	resName := cur.AccountName
	resTier := cur.Tier
	resFlow := cur.FlowAccess
	resMeta := cur.ProfileMeta
	p.mu.Unlock()

	return map[string]interface{}{
		"id":           acctCopy.ID,
		"ok":           true,
		"status":       "active",
		"email":        resEmail,
		"account_name": resName,
		"tier":         resTier,
		"flow_access":  resFlow,
		"profile_meta": resMeta,
		"last_checked": now.Format(time.RFC3339),
		"message":      fmt.Sprintf("同步资料成功：%s · Tier=%s · Flow=%t", resEmail, resTier, resFlow),
	}, nil
}

func geminiModelHeaderID(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "3-pro"), strings.Contains(m, "2.5-pro"):
		return "[1,null,null,null,\"61530e79959ab139\",null,null,0]"
	case strings.Contains(m, "3-flash"), strings.Contains(m, "2.5-flash"):
		return "[1,null,null,null,\"56fdd199312815e2\",null,null,0]"
	default:
		return ""
	}
}

func buildGeminiStreamGenerateForm(prompt string, pg geminiPageContext, uploadedRefs []string) string {
	var attachmentList []interface{}
	for _, ref := range uploadedRefs {
		if strings.TrimSpace(ref) == "" {
			continue
		}
		attachmentList = append(attachmentList, []interface{}{
			[]interface{}{ref},
			"image.png",
		})
	}

	var promptTuple []interface{}
	if len(attachmentList) > 0 {
		promptTuple = []interface{}{prompt, 0, nil, attachmentList}
	} else {
		promptTuple = []interface{}{prompt}
	}

	innerArr := []interface{}{
		promptTuple,
		nil,
		[]interface{}{"", "", ""},
	}
	innerBytes, _ := json.Marshal(innerArr)
	outerArr := []interface{}{nil, string(innerBytes)}
	outerBytes, _ := json.Marshal(outerArr)

	form := url.Values{}
	form.Set("f.req", string(outerBytes))
	form.Set("at", pg.SNlM0e)
	return form.Encode()
}

type parsedGeminiFrame struct {
	Text         string
	ThinkingText string
	Images       []string
	Videos       []string
	ErrorCode    int
}

func parseGeminiStreamResponse(raw []byte) parsedGeminiFrame {
	var out parsedGeminiFrame
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return out
	}

	// 解析 batchexecute chunked frames (`)]}'` 后按行包含 JSON)
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)

	seenImages := make(map[string]bool)
	seenVideos := make(map[string]bool)

	inspectLine := func(line string) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == ")]}'" {
			return
		}
		if _, err := strconv.Atoi(trimmed); err == nil {
			return
		}
		var outer [][]interface{}
		if json.Unmarshal([]byte(trimmed), &outer) != nil {
			return
		}
		for _, item := range outer {
			if len(item) < 3 {
				continue
			}
			tag, _ := item[0].(string)
			if tag == "e" {
				if codeFloat, ok := item[1].(float64); ok && int(codeFloat) > 0 {
					out.ErrorCode = int(codeFloat)
				}
				continue
			}
			if tag != "wrb.fr" {
				continue
			}
			// 检查错误码 item[5]
			if len(item) > 5 {
				if errArr, ok := item[5].([]interface{}); ok && len(errArr) > 0 {
					if codeFloat, ok := errArr[0].(float64); ok {
						out.ErrorCode = int(codeFloat)
					}
				}
			}
			payloadStr, _ := item[2].(string)
			if payloadStr == "" {
				continue
			}
			var inner []interface{}
			if json.Unmarshal([]byte(payloadStr), &inner) != nil {
				continue
			}
			if txt := extractTextFromGeminiInner(inner); txt != "" {
				out.Text = txt
			}
			if th := extractThinkingFromGeminiInner(inner); th != "" {
				out.ThinkingText = th
			}
			for _, imgURL := range reGoogleImgURL.FindAllString(payloadStr, -1) {
				clean := sanitizeExtractedMediaURL(imgURL)
				if clean != "" && !seenImages[clean] {
					seenImages[clean] = true
					out.Images = append(out.Images, clean)
				}
			}
			for _, vidURL := range reGoogleVidURL.FindAllString(payloadStr, -1) {
				clean := sanitizeExtractedMediaURL(vidURL)
				if clean != "" && !seenVideos[clean] {
					seenVideos[clean] = true
					out.Videos = append(out.Videos, clean)
				}
			}
		}
	}

	for scanner.Scan() {
		inspectLine(scanner.Text())
	}
	return out
}

func sanitizeExtractedMediaURL(raw string) string {
	clean := strings.TrimRight(strings.TrimSpace(raw), `",]\`)
	clean = strings.ReplaceAll(clean, `\u003d`, "=")
	clean = strings.ReplaceAll(clean, `\u0026`, "&")
	return clean
}

func extractTextFromGeminiInner(inner []interface{}) string {
	// 标准结构: inner[4][0][1][0]
	if len(inner) > 4 {
		if candList, ok := inner[4].([]interface{}); ok && len(candList) > 0 {
			if firstCand, ok := candList[0].([]interface{}); ok && len(firstCand) > 1 {
				if parts, ok := firstCand[1].([]interface{}); ok && len(parts) > 0 {
					if s, ok := parts[0].(string); ok && strings.TrimSpace(s) != "" {
						return s
					}
				}
			}
		}
	}
	// 兼容简化 mock JSON 结构: inner[0] 为文本
	if len(inner) > 0 {
		if s, ok := inner[0].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func extractThinkingFromGeminiInner(inner []interface{}) string {
	if len(inner) > 4 {
		if candList, ok := inner[4].([]interface{}); ok && len(candList) > 0 {
			if firstCand, ok := candList[0].([]interface{}); ok && len(firstCand) > 37 {
				if slot, ok := firstCand[37].([]interface{}); ok && len(slot) > 0 {
					if arr, ok := slot[0].([]interface{}); ok && len(arr) > 0 {
						if s, ok := arr[0].(string); ok && strings.TrimSpace(s) != "" {
							return s
						}
					}
					if s, ok := slot[0].(string); ok && strings.TrimSpace(s) != "" {
						return s
					}
				}
			}
		}
	}
	return ""
}

// AnalyzeImages 上传图片并调用 Gemini Web（支持 2.5 Pro / 3 Pro 等推理模型）进行多模态深度分析。
func (p *GeminiProvider) AnalyzeImages(ctx context.Context, model, prompt string, refs []GeminiImageInput) (string, string, error) {
	if strings.TrimSpace(prompt) == "" {
		return "", "", errors.New("prompt cannot be empty")
	}
	if strings.TrimSpace(model) == "" || strings.EqualFold(model, "auto") {
		model = "gemini-2.5-pro"
	}

	excluded := make(map[string]bool)
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		acct, err := p.leaseAccount(excluded, false, false)
		if err != nil {
			if lastErr == nil {
				lastErr = err
			}
			break
		}
		excluded[acct.ID] = true

		pg, st, pgErr := p.fetchGeminiPageContextWithRefresh(ctx, acct)
		if pgErr != nil {
			p.reportAccountOutcome(acct.ID, false, st, false, pgErr.Error())
			lastErr = pgErr
			continue
		}

		var uploadedRefs []string
		for _, r := range refs {
			refID, upErr := p.uploadGeminiImage(ctx, acct, r)
			if upErr != nil {
				lastErr = upErr
				uploadedRefs = nil
				break
			}
			uploadedRefs = append(uploadedRefs, refID)
		}
		if len(refs) > 0 && len(uploadedRefs) == 0 {
			p.reportAccountOutcome(acct.ID, false, http.StatusBadGateway, false, lastErr.Error())
			continue
		}

		parsed, genStatus, genErr := p.executeGeminiStreamGenerate(ctx, acct, pg, prompt, model, uploadedRefs)
		if genErr != nil {
			p.reportAccountOutcome(acct.ID, false, genStatus, false, genErr.Error())
			lastErr = genErr
			continue
		}
		replyText := strings.TrimSpace(parsed.Text)
		if replyText == "" {
			emptyErr := errors.New("Gemini 未返回有效多模态分析结果")
			p.reportAccountOutcome(acct.ID, false, http.StatusBadGateway, false, emptyErr.Error())
			lastErr = emptyErr
			continue
		}
		p.reportAccountOutcome(acct.ID, true, http.StatusOK, false, "")
		return replyText, strings.TrimSpace(parsed.ThinkingText), nil
	}
	if lastErr == nil {
		lastErr = ErrNoGeminiAccountAvailable
	}
	return "", "", lastErr
}

func (p *GeminiProvider) uploadGeminiImage(ctx context.Context, acct *geminiAccount, img GeminiImageInput) (string, error) {
	if len(img.Data) == 0 {
		return "", errors.New("empty image payload")
	}
	reqURL := strings.TrimRight(p.uploadBaseURL, "/") + "/upload/"
	ua := geminiUserAgentForProfile(acct.TLSProfile)
	mimeType := strings.TrimSpace(img.ContentType)
	if mimeType == "" {
		mimeType = "image/png"
	}
	filename := strings.TrimSpace(img.Filename)
	if filename == "" {
		filename = "image.png"
	}

	resp, _, err := p.doRequestWithStickyProxy(ctx, acct, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
		headers := httpclient.Headers{
			"User-Agent":                   ua,
			"Content-Type":                 mimeType,
			"Origin":                       strings.TrimRight(p.geminiBaseURL, "/"),
			"Referer":                      strings.TrimRight(p.geminiBaseURL, "/") + "/",
			"Push-ID":                      "feeds/mcudyrk2a4khkz",
			"X-Goog-Upload-File-Name":      filename,
			"X-Goog-Upload-Protocol":       "raw",
			"X-Tenant-Id":                  "bard-storage",
			"Cookie":                       acct.Cookie,
		}
		return http.MethodPost, reqURL, headers, nil, img.Data, nil
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("Gemini 参考图上传失败 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	ref := strings.TrimSpace(string(raw))
	if ref == "" {
		return "", errors.New("Gemini 参考图上传返回空引用")
	}
	return ref, nil
}

func (p *GeminiProvider) executeGeminiStreamGenerate(
	ctx context.Context,
	acct *geminiAccount,
	pg geminiPageContext,
	prompt, model string,
	uploadedRefs []string,
) (parsedGeminiFrame, int, error) {
	query := url.Values{}
	if pg.BL != "" {
		query.Set("bl", pg.BL)
	}
	if pg.FSID != "" {
		query.Set("f.sid", pg.FSID)
	}
	query.Set("hl", "en")
	query.Set("rt", "c")

	reqURL := strings.TrimRight(p.geminiBaseURL, "/") + "/_/BardChatUi/data/assistant.lamda.BardFrontendService/StreamGenerate?" + query.Encode()
	formBody := []byte(buildGeminiStreamGenerateForm(prompt, pg, uploadedRefs))
	ua := geminiUserAgentForProfile(acct.TLSProfile)
	modelHeader := geminiModelHeaderID(model)

	resp, _, err := p.doRequestWithStickyProxy(ctx, acct, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
		headers := httpclient.Headers{
			"User-Agent":    ua,
			"Content-Type":  "application/x-www-form-urlencoded;charset=UTF-8",
			"Origin":        strings.TrimRight(p.geminiBaseURL, "/"),
			"Referer":       strings.TrimRight(p.geminiBaseURL, "/") + "/",
			"X-Same-Domain": "1",
			"Cookie":        acct.Cookie,
		}
		if modelHeader != "" {
			headers["x-goog-ext-525001261-jspb"] = modelHeader
		}
		return http.MethodPost, reqURL, headers, nil, formBody, nil
	})
	if err != nil {
		return parsedGeminiFrame{}, 0, err
	}
	RecordChatRetryAfter(ctx, resp.Header.Get("Retry-After"))
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if readErr != nil {
		return parsedGeminiFrame{}, resp.StatusCode, readErr
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return parsedGeminiFrame{}, resp.StatusCode, errors.New("Gemini 上游限流 HTTP 429")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return parsedGeminiFrame{}, resp.StatusCode, fmt.Errorf("Gemini 鉴权失败 HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return parsedGeminiFrame{}, resp.StatusCode, fmt.Errorf("Gemini 上游异常 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	parsed := parseGeminiStreamResponse(bodyBytes)
	if parsed.ErrorCode == 1013 || parsed.ErrorCode == 1037 || parsed.ErrorCode == 1050 {
		return parsed, http.StatusTooManyRequests, fmt.Errorf("Gemini 上游配额受限 (code=%d)", parsed.ErrorCode)
	}
	if parsed.ErrorCode != 0 && parsed.Text == "" && len(parsed.Images) == 0 && len(parsed.Videos) == 0 {
		return parsed, http.StatusBadGateway, fmt.Errorf("Gemini 返回错误码 %d", parsed.ErrorCode)
	}
	return parsed, resp.StatusCode, nil
}

func buildGeminiPromptFromMessages(req officialtypes.APIRequest) string {
	var parts []string
	for _, msg := range req.Messages {
		text := strings.TrimSpace(msg.Text())
		if text == "" {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		switch role {
		case "system", "developer":
			parts = append(parts, "[System Instruction]\n"+text)
		case "assistant":
			parts = append(parts, "[Assistant]\n"+text)
		default:
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// ChatCompletion 执行 Gemini Web 对话并保证在返回流前完成账号级 Failover。
func (p *GeminiProvider) ChatCompletion(ctx context.Context, req officialtypes.APIRequest) (GeminiChatResult, error) {
	prompt := buildGeminiPromptFromMessages(req)
	if strings.TrimSpace(prompt) == "" {
		return GeminiChatResult{StatusCode: http.StatusBadRequest}, errors.New("messages cannot be empty")
	}

	excluded := make(map[string]bool)
	var traces []string
	var lastErr error
	lastStatus := http.StatusBadGateway
	var statuses []int
	attempts := 0

	limit := chatAttemptLimit(ctx, 3)
	for attempt := 1; attempt <= limit; attempt++ {
		if ctx.Err() != nil {
			lastErr = ctx.Err()
			break
		}
		acct, err := p.leaseAccount(excluded, false, false)
		if err != nil {
			if lastErr == nil {
				lastErr = err
				lastStatus = http.StatusServiceUnavailable
			}
			break
		}
		excluded[acct.ID] = true
		attempts++

		pg, st, pgErr := p.fetchGeminiPageContextWithRefresh(ctx, acct)
		if pgErr != nil {
			statuses = append(statuses, st)
			if ctx.Err() != nil {
				lastErr = ctx.Err()
				break
			}
			p.reportAccountOutcome(acct.ID, false, st, false, pgErr.Error())
			lastErr = pgErr
			if st > 0 {
				lastStatus = st
			}
			traces = append(traces, fmt.Sprintf("%s(%d:%s)", acct.ID, st, sanitizeTraceErr(pgErr.Error())))
			continue
		}

		parsed, genStatus, genErr := p.executeGeminiStreamGenerate(ctx, acct, pg, prompt, req.Model, nil)
		if genErr != nil {
			statuses = append(statuses, genStatus)
			if ctx.Err() != nil {
				lastErr = ctx.Err()
				break
			}
			p.reportAccountOutcome(acct.ID, false, genStatus, false, genErr.Error())
			lastErr = genErr
			if genStatus > 0 {
				lastStatus = genStatus
			}
			traces = append(traces, fmt.Sprintf("%s(%d:%s)", acct.ID, genStatus, sanitizeTraceErr(genErr.Error())))
			continue
		}

		replyText := strings.TrimSpace(parsed.Text)
		if replyText == "" && len(parsed.Images) > 0 {
			replyText = parsed.Images[0]
		}
		if replyText == "" {
			statuses = append(statuses, http.StatusBadGateway)
			emptyErr := errors.New("Gemini 未返回有效回复内容")
			p.reportAccountOutcome(acct.ID, false, http.StatusBadGateway, false, emptyErr.Error())
			lastErr = emptyErr
			lastStatus = http.StatusBadGateway
			traces = append(traces, fmt.Sprintf("%s(502:empty_reply)", acct.ID))
			continue
		}

		p.reportAccountOutcome(acct.ID, true, http.StatusOK, false, "")
		traces = append(traces, fmt.Sprintf("%s(200:ok)", acct.ID))

		ch := make(chan string, 16)
		streamCtx, cancel := context.WithCancel(ctx)
		go func(full string) {
			defer close(ch)
			runes := []rune(full)
			const chunkSize = 24
			for i := 0; i < len(runes); i += chunkSize {
				end := i + chunkSize
				if end > len(runes) {
					end = len(runes)
				}
				select {
				case <-streamCtx.Done():
					return
				case ch <- string(runes[i:end]):
				}
			}
		}(replyText)

		return GeminiChatResult{
			Statuses:   append(statuses, http.StatusOK),
			TokenChan:  ch,
			Cancel:     cancel,
			AccountID:  acct.ID,
			Email:      acct.Email,
			Proxy:      acct.Proxy,
			Attempts:   attempts,
			Trace:      strings.Join(traces, " -> "),
			StatusCode: http.StatusOK,
		}, nil
	}

	if lastErr == nil {
		lastErr = ErrNoGeminiAccountAvailable
	}
	return GeminiChatResult{
		Statuses:   statuses,
		Attempts:   attempts,
		Trace:      strings.Join(traces, " -> "),
		StatusCode: lastStatus,
	}, lastErr
}

// GenerateImageAsset 使用 Gemini Web (Nano Banana / Imagen) 或 Labs Whisk 生成或编辑图像，支持请求前 Failover。
func (p *GeminiProvider) GenerateImageAsset(
	ctx context.Context,
	prompt, model, size string,
	count int,
	refs []GeminiImageInput,
) (GeminiImageResult, error) {
	start := time.Now()
	res := GeminiImageResult{Model: model}
	if count <= 0 {
		count = 1
	}
	if count > 4 {
		count = 4
	}

	excluded := make(map[string]bool)
	var traces []string
	var lastErr error

	for attempt := 1; attempt <= 3; attempt++ {
		acct, err := p.leaseAccount(excluded, true, false)
		if err != nil {
			if lastErr == nil {
				lastErr = err
			}
			break
		}
		excluded[acct.ID] = true
		res.AccountID = acct.ID
		res.Email = acct.Email
		res.Proxy = acct.Proxy
		res.Attempts = attempt

		pg, st, pgErr := p.fetchGeminiPageContextWithRefresh(ctx, acct)
		if pgErr != nil {
			// 若账号仅用于 Flow/Whisk 且无 Gemini Web 上下文，在无参考图时尝试 Whisk
			if len(refs) == 0 && acct.FlowAccess {
				imgs, whiskErr := p.generateWhiskImages(ctx, acct, prompt, model, size, count)
				if whiskErr == nil && len(imgs) > 0 {
					p.reportAccountOutcome(acct.ID, true, http.StatusOK, true, "")
					res.Images = imgs
					res.DurationMs = time.Since(start).Milliseconds()
					traces = append(traces, fmt.Sprintf("%s(200:whisk_ok)", acct.ID))
					res.Trace = strings.Join(traces, " -> ")
					return res, nil
				}
			}
			p.reportAccountOutcome(acct.ID, false, st, true, pgErr.Error())
			lastErr = pgErr
			traces = append(traces, fmt.Sprintf("%s(%d:%s)", acct.ID, st, sanitizeTraceErr(pgErr.Error())))
			continue
		}

		var uploadedRefs []string
		for _, r := range refs {
			refID, upErr := p.uploadGeminiImage(ctx, acct, r)
			if upErr != nil {
				lastErr = upErr
				uploadedRefs = nil
				break
			}
			uploadedRefs = append(uploadedRefs, refID)
		}
		if len(refs) > 0 && len(uploadedRefs) == 0 {
			p.reportAccountOutcome(acct.ID, false, http.StatusBadGateway, true, lastErr.Error())
			traces = append(traces, fmt.Sprintf("%s(upload_err:%s)", acct.ID, sanitizeTraceErr(lastErr.Error())))
			continue
		}

		imgPrompt := buildGeminiImagePrompt(prompt, size, len(refs) > 0)
		parsed, genStatus, genErr := p.executeGeminiStreamGenerate(ctx, acct, pg, imgPrompt, model, uploadedRefs)
		if genErr != nil {
			if len(refs) == 0 && acct.FlowAccess {
				imgs, whiskErr := p.generateWhiskImages(ctx, acct, prompt, model, size, count)
				if whiskErr == nil && len(imgs) > 0 {
					p.reportAccountOutcome(acct.ID, true, http.StatusOK, true, "")
					res.Images = imgs
					res.DurationMs = time.Since(start).Milliseconds()
					traces = append(traces, fmt.Sprintf("%s(200:whisk_fallback_ok)", acct.ID))
					res.Trace = strings.Join(traces, " -> ")
					return res, nil
				}
			}
			p.reportAccountOutcome(acct.ID, false, genStatus, true, genErr.Error())
			lastErr = genErr
			traces = append(traces, fmt.Sprintf("%s(%d:%s)", acct.ID, genStatus, sanitizeTraceErr(genErr.Error())))
			continue
		}

		if len(parsed.Images) == 0 {
			if len(refs) == 0 {
				imgs, whiskErr := p.generateWhiskImages(ctx, acct, prompt, model, size, count)
				if whiskErr == nil && len(imgs) > 0 {
					p.reportAccountOutcome(acct.ID, true, http.StatusOK, true, "")
					res.Images = imgs
					res.DurationMs = time.Since(start).Milliseconds()
					traces = append(traces, fmt.Sprintf("%s(200:whisk_ok)", acct.ID))
					res.Trace = strings.Join(traces, " -> ")
					return res, nil
				}
			}
			noImgErr := errors.New("Gemini 未返回图像资源")
			if parsed.Text != "" {
				noImgErr = fmt.Errorf("Gemini 未返回图像资源: %s", truncateString(parsed.Text, 160))
			}
			p.reportAccountOutcome(acct.ID, false, http.StatusBadGateway, true, noImgErr.Error())
			lastErr = noImgErr
			traces = append(traces, fmt.Sprintf("%s(502:no_image)", acct.ID))
			continue
		}

		var outImgs []GeminiGeneratedImage
		for i, rawURL := range parsed.Images {
			if i >= count {
				break
			}
			imgBytes, mimeType, dlErr := p.downloadAccountMediaBytes(ctx, acct, rawURL)
			if dlErr != nil || len(imgBytes) == 0 {
				outImgs = append(outImgs, GeminiGeneratedImage{
					URL:           rawURL,
					MimeType:      "image/png",
					RevisedPrompt: prompt,
				})
				continue
			}
			if mimeType == "" {
				mimeType = "image/png"
			}
			outImgs = append(outImgs, GeminiGeneratedImage{
				URL:           rawURL,
				B64JSON:       base64.StdEncoding.EncodeToString(imgBytes),
				MimeType:      mimeType,
				RevisedPrompt: prompt,
			})
		}

		if len(outImgs) == 0 {
			lastErr = errors.New("下载 Gemini 图像失败")
			continue
		}

		p.reportAccountOutcome(acct.ID, true, http.StatusOK, true, "")
		res.Images = outImgs
		res.DurationMs = time.Since(start).Milliseconds()
		traces = append(traces, fmt.Sprintf("%s(200:ok)", acct.ID))
		res.Trace = strings.Join(traces, " -> ")
		return res, nil
	}

	res.DurationMs = time.Since(start).Milliseconds()
	res.Trace = strings.Join(traces, " -> ")
	if lastErr == nil {
		lastErr = ErrNoGeminiAccountAvailable
	}
	return res, lastErr
}

func buildGeminiImagePrompt(prompt, size string, isEdit bool) string {
	trimmed := strings.TrimSpace(prompt)
	aspectHint := ""
	switch strings.TrimSpace(size) {
	case "1792x1024", "16:9":
		aspectHint = " (aspect ratio 16:9)"
	case "1024x1792", "9:16":
		aspectHint = " (aspect ratio 9:16)"
	case "1024x1024", "1:1":
		aspectHint = " (aspect ratio 1:1)"
	}
	if isEdit {
		return "Edit the attached reference image(s) according to this instruction and return the generated image only: " + trimmed + aspectHint
	}
	return "Generate an image: " + trimmed + aspectHint
}

func (p *GeminiProvider) downloadAccountMediaBytes(ctx context.Context, acct *geminiAccount, rawURL string) ([]byte, string, error) {
	if strings.HasPrefix(rawURL, "data:") {
		idx := strings.Index(rawURL, ",")
		if idx <= 5 {
			return nil, "", errors.New("invalid data url")
		}
		header := rawURL[5:idx]
		mimeType := strings.SplitN(header, ";", 2)[0]
		raw, err := base64.StdEncoding.DecodeString(rawURL[idx+1:])
		return raw, mimeType, err
	}
	ua := geminiUserAgentForProfile(acct.TLSProfile)
	resp, _, err := p.doRequestWithStickyProxy(ctx, acct, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
		headers := httpclient.Headers{
			"User-Agent": ua,
			"Cookie":     acct.Cookie,
		}
		return http.MethodGet, rawURL, headers, nil, nil, nil
	})
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, "", fmt.Errorf("download media HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
	if err != nil {
		return nil, "", err
	}
	ct := strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0])
	return data, ct, nil
}

func doHTTPWithContext(
	ctx context.Context,
	client httpclient.HttpClient,
	method httpclient.HttpMethod,
	reqURL string,
	headers httpclient.Headers,
	cookies []*http.Cookie,
	bodyBytes []byte,
) (*http.Response, error) {
	if ctx == nil {
		var bodyReader io.Reader
		if len(bodyBytes) > 0 {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		return client.Request(method, reqURL, headers, cookies, bodyReader)
	}
	type callRes struct {
		resp *http.Response
		err  error
	}
	ch := make(chan callRes, 1)
	go func() {
		var bodyReader io.Reader
		if len(bodyBytes) > 0 {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		r, e := client.Request(method, reqURL, headers, cookies, bodyReader)
		ch <- callRes{resp: r, err: e}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		return res.resp, res.err
	}
}

func truncateString(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "..."
}
