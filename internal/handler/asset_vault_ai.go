package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	chatgptrequestconverter "ai-web-free/conversion/requests/chatgpt"
	"ai-web-free/httpclient/bogdanfinn"
	"ai-web-free/internal/accounts"
	"ai-web-free/internal/chatgpt"
	"ai-web-free/internal/db"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/storage"
	officialtypes "ai-web-free/typings/official"

	"github.com/PuerkitoBio/goquery"
	"github.com/chromedp/chromedp"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	maxExtractHTMLBytes    = 2 << 20 // 2 MB
	maxReverseImageBytes   = 20 << 20
	defaultBrowserTimeout  = 22 * time.Second
	defaultExtractHTTPTime = 20 * time.Second
)

var (
	reThinkingBlock = regexp.MustCompile(`(?is)<(?:thinking|think|thought)>(.*?)</(?:thinking|think|thought)>`)
	reJSONFence     = regexp.MustCompile("(?s)```(?:json)?\\s*(\\{.*?\\})\\s*```")
	reVarBracket    = regexp.MustCompile(`\[([^\[\]\n]{1,28})\]`)
	reVarCurly      = regexp.MustCompile(`\{\{([^\{\}\n]{1,28})\}\}`)
	reURLOnly       = regexp.MustCompile(`(?i)^https?://\S+$`)
)

// AssetAIModelInfo 描述可用于资产解析或多模态看图反推的网关模型能力。
type AssetAIModelInfo struct {
	ID                string `json:"id"`
	Provider          string `json:"provider"`
	Label             string `json:"label"`
	SupportsVision    bool   `json:"supports_vision"`
	SupportsReasoning bool   `json:"supports_reasoning"`
	Available         bool   `json:"available"`
	Recommended       bool   `json:"recommended,omitempty"`
}

// AssetPromptVariable 描述提取或识别出的 [变量] 槽位。
type AssetPromptVariable struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	DefaultValue string `json:"default_value"`
}

// AssetAIDraft 表示由 AI 解析或 URL 提取生成的可编辑资产草稿。
type AssetAIDraft struct {
	Type           string                 `json:"type"`
	SubType        string                 `json:"sub_type,omitempty"`
	Title          string                 `json:"title"`
	Description    string                 `json:"description,omitempty"`
	Content        string                 `json:"content,omitempty"`
	ContentZH      string                 `json:"content_zh,omitempty"`
	NegativePrompt string                 `json:"negative_prompt,omitempty"`
	Tags           []string               `json:"tags,omitempty"`
	Variables      []AssetPromptVariable  `json:"variables,omitempty"`
	Meta           map[string]interface{} `json:"meta,omitempty"`
}

// ExtractURLCandidateImage 表示网页中发现的候选媒体图片。
type ExtractURLCandidateImage struct {
	URL    string `json:"url"`
	Alt    string `json:"alt,omitempty"`
	Source string `json:"source,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

func (h *AssetVaultHandler) httpClientWithSSRFCheck() *http.Client {
	if h.fetchClient != nil {
		return h.fetchClient
	}
	transport := &http.Transport{}
	if h.runtime != nil && h.runtime.ProxyPool != nil {
		if proxyStr := strings.TrimSpace(h.runtime.ProxyPool.Allocate()); proxyStr != "" {
			if pu, err := url.Parse(proxyStr); err == nil {
				transport.Proxy = http.ProxyURL(pu)
			}
		}
	} else if h.cfg != nil && strings.TrimSpace(h.cfg.ProxyURL) != "" {
		if pu, err := url.Parse(strings.TrimSpace(h.cfg.ProxyURL)); err == nil {
			transport.Proxy = http.ProxyURL(pu)
		}
	}
	return &http.Client{
		Timeout:   defaultExtractHTTPTime,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return errors.New("stopped after 6 redirects")
			}
			_, err := provider.ValidatePublicMediaURL(req.URL.String(), h.allowPrivateFetch)
			return err
		},
	}
}

func classifyAssetModelCapabilities(providerID, modelID string) (supportsVision bool, supportsReasoning bool, priority int) {
	m := strings.ToLower(strings.TrimSpace(modelID))
	switch providerID {
	case "gemini":
		supportsVision = true
		supportsReasoning = strings.Contains(m, "2.5") || strings.Contains(m, "3-") || strings.Contains(m, "thinking") || strings.Contains(m, "pro")
		switch {
		case strings.Contains(m, "3-pro") || strings.Contains(m, "2.5-pro"):
			priority = 100
		case strings.Contains(m, "3-flash") || strings.Contains(m, "2.5-flash"):
			priority = 88
		default:
			priority = 80
		}
	case "chatgpt":
		isOSeries := strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4")
		isGPT5 := strings.Contains(m, "gpt-5")
		isThinking := strings.Contains(m, "thinking") || strings.Contains(m, "reason") || isOSeries || isGPT5
		isVision := isGPT5 || isOSeries || strings.Contains(m, "gpt-4o") || strings.Contains(m, "gpt-4.1") || strings.Contains(m, "gpt-4-vision") || m == "auto"
		supportsVision = isVision
		supportsReasoning = isThinking
		switch {
		case isGPT5 && strings.Contains(m, "thinking"):
			priority = 98
		case isGPT5 || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4-mini"):
			priority = 94
		case strings.Contains(m, "gpt-4o"):
			priority = 84
		case strings.Contains(m, "gpt-4.1"):
			priority = 82
		default:
			priority = 70
		}
	case "dashscope":
		supportsVision = strings.Contains(m, "-vl") || strings.Contains(m, "qvq")
		supportsReasoning = strings.Contains(m, "qvq") || strings.Contains(m, "qwq") || strings.Contains(m, "max") || strings.Contains(m, "thinking")
		if supportsVision && supportsReasoning {
			priority = 86
		} else if supportsVision {
			priority = 76
		} else {
			priority = 55
		}
	case "siliconflow":
		supportsVision = strings.Contains(m, "-vl") || strings.Contains(m, "vl-") || strings.Contains(m, "vision")
		supportsReasoning = strings.Contains(m, "r1") || strings.Contains(m, "qwq") || strings.Contains(m, "thinking")
		if supportsVision && supportsReasoning {
			priority = 84
		} else if supportsVision {
			priority = 74
		} else {
			priority = 52
		}
	case "grok":
		supportsVision = strings.Contains(m, "grok-3") || strings.Contains(m, "grok-4") || strings.Contains(m, "vision")
		supportsReasoning = strings.Contains(m, "thinking") || strings.Contains(m, "grok-3") || strings.Contains(m, "grok-4")
		priority = 65
	}
	return supportsVision, supportsReasoning, priority
}

func (h *AssetVaultHandler) discoverAIModels() []AssetAIModelInfo {
	type ranked struct {
		info     AssetAIModelInfo
		priority int
	}
	var list []ranked
	seen := make(map[string]bool)

	addModel := func(providerID, modelID, label string, available bool) {
		id := strings.TrimSpace(modelID)
		if id == "" || strings.EqualFold(id, "auto") || !looksLikeTextModel(id) {
			return
		}
		key := providerID + ":" + strings.ToLower(id)
		if seen[key] {
			return
		}
		seen[key] = true
		vis, reas, prio := classifyAssetModelCapabilities(providerID, id)
		if label == "" {
			label = id
		}
		list = append(list, ranked{
			info: AssetAIModelInfo{
				ID:                id,
				Provider:          providerID,
				Label:             label,
				SupportsVision:    vis,
				SupportsReasoning: reas,
				Available:         available,
			},
			priority: prio,
		})
	}

	// 1. Gemini
	gemAvail, _ := dramaProviderActive(h.accountPool, h.registry, "gemini")
	if gemAvail && h.registry != nil {
		if p, ok := h.registry.Get("gemini"); ok {
			if cat, ok := p.(provider.ModelCatalogProvider); ok {
				for _, m := range cat.CachedModels() {
					addModel("gemini", m, m+" (Gemini)", true)
				}
			}
		}
		for _, m := range []string{"gemini-2.5-pro", "gemini-3-pro", "gemini-2.5-flash", "gemini-3-flash"} {
			addModel("gemini", m, m+" (Gemini)", true)
		}
	}

	// 2. ChatGPT
	cgptAvail, _ := dramaProviderActive(h.accountPool, h.registry, "chatgpt")
	if cgptAvail && h.accountPool != nil {
		cached := h.accountPool.CollectModels([]accounts.AccountType{accounts.TypeFree, accounts.TypePUID}, func(a *accounts.Account) bool {
			return AccountSatisfies(a, accounts.CapChat.Name)
		})
		for _, m := range cached {
			addModel("chatgpt", m, m+" (ChatGPT)", true)
		}
		if len(cached) == 0 {
			for _, m := range []string{"gpt-5", "o3", "o4-mini", "gpt-4o"} {
				addModel("chatgpt", m, m+" (ChatGPT)", true)
			}
		}
	}

	// 3. DashScope
	dsAvail, _ := dramaProviderActive(h.accountPool, h.registry, "dashscope")
	if dsAvail {
		for _, m := range []string{"qwen-vl-max", "qwen-vl-plus", "qwen-plus", "qwq-32b"} {
			addModel("dashscope", m, m+" (DashScope)", true)
		}
	}

	// 4. SiliconFlow
	sfAvail, _ := dramaProviderActive(h.accountPool, h.registry, "siliconflow")
	if sfAvail {
		for _, m := range []string{"Qwen/Qwen2.5-VL-72B-Instruct", "Pro/Qwen/Qwen2.5-VL-7B-Instruct", "deepseek-ai/DeepSeek-R1-Distill-Qwen-7B"} {
			addModel("siliconflow", m, m+" (SiliconFlow)", true)
		}
	}

	// 5. Grok
	grokAvail, _ := dramaProviderActive(h.accountPool, h.registry, "grok")
	if grokAvail && h.registry != nil {
		if p, ok := h.registry.Get("grok"); ok {
			if cat, ok := p.(provider.ModelCatalogProvider); ok {
				for _, m := range cat.CachedModels() {
					addModel("grok", m, m+" (Grok)", true)
				}
			}
		}
	}

	sort.SliceStable(list, func(i, j int) bool {
		if list[i].info.Available != list[j].info.Available {
			return list[i].info.Available
		}
		vi := boolToInt(list[i].info.SupportsVision)*2 + boolToInt(list[i].info.SupportsReasoning)
		vj := boolToInt(list[j].info.SupportsVision)*2 + boolToInt(list[j].info.SupportsReasoning)
		if vi != vj {
			return vi > vj
		}
		if list[i].priority != list[j].priority {
			return list[i].priority > list[j].priority
		}
		return list[i].info.ID < list[j].info.ID
	})

	out := make([]AssetAIModelInfo, 0, len(list))
	markedRecommended := false
	for _, item := range list {
		if !markedRecommended && item.info.Available && item.info.SupportsVision {
			item.info.Recommended = true
			markedRecommended = true
		}
		out = append(out, item.info)
	}
	return out
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// ListAIModels GET /admin/api/v1/assets/ai-models & GET /v1/assets/ai-models
func (h *AssetVaultHandler) ListAIModels(c *gin.Context) {
	models := h.discoverAIModels()
	defaultVision := ""
	defaultText := ""
	for _, m := range models {
		if !m.Available {
			continue
		}
		if defaultVision == "" && m.SupportsVision {
			defaultVision = m.ID
		}
		if defaultText == "" {
			defaultText = m.ID
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"models":               models,
		"default_vision_model": defaultVision,
		"default_text_model":   defaultText,
	})
}

func (h *AssetVaultHandler) executeAssetTextAI(ctx context.Context, requestedModel, systemPrompt, userPrompt string) (string, string, error) {
	if h.textAIExec != nil {
		return h.textAIExec(ctx, requestedModel, systemPrompt, userPrompt)
	}
	model := strings.TrimSpace(requestedModel)
	if model == "" || strings.EqualFold(model, "auto") {
		models := h.discoverAIModels()
		if len(models) > 0 {
			model = models[0].ID
		} else {
			model = "auto"
		}
	}
	if h.runtime == nil && h.accountPool == nil && h.registry == nil {
		return "", "", errors.New("ai pool unavailable")
	}
	execFn := NewPoolChatExecutor(h.runtime, h.accountPool, h.cfg, h.registry)
	out, err := execFn(ctx, systemPrompt, userPrompt, false, model)
	if err != nil {
		return "", model, err
	}
	return out, model, nil
}

func (h *AssetVaultHandler) executeAssetVisionAI(
	ctx context.Context,
	requestedModel, systemPrompt, userPrompt string,
	imgBytes []byte,
	mimeType, filename string,
) (output string, reasoning string, usedProvider string, usedModel string, err error) {
	if h.visionAIExec != nil {
		return h.visionAIExec(ctx, requestedModel, systemPrompt, userPrompt, imgBytes, mimeType, filename)
	}
	if len(imgBytes) == 0 {
		return "", "", "", "", errors.New("empty image bytes")
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(imgBytes)
	}
	if filename == "" {
		filename = "image.png"
	}
	dataURL := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(imgBytes)
	combinedPrompt := strings.TrimSpace(systemPrompt) + "\n\n" + strings.TrimSpace(userPrompt)

	runChatGPT := func(model string) (string, string, error) {
		if h.runtime == nil || h.accountPool == nil || h.cfg == nil {
			return "", "", errors.New("chatgpt pool unavailable")
		}
		apiReq := officialtypes.APIRequest{
			Model:  firstNonEmptyString(model, "gpt-4o"),
			Stream: false,
			Messages: []officialtypes.APIMessage{
				{
					Role:    "system",
					Content: officialtypes.MessageContent{TextValue: systemPrompt},
				},
				{
					Role: "user",
					Content: officialtypes.MessageContent{
						Parts: []officialtypes.MessageContentPart{
							{Type: "text", Text: userPrompt},
							{Type: "image_url", ImageURL: &officialtypes.ImageURLDetail{URL: dataURL}},
						},
					},
				},
			},
		}
		res, callErr := h.runtime.RunWithFailover(nil, h.accountPool, h.cfg, FailoverOptions{
			Capability: accounts.CapChat.Name,
			Model:      apiReq.Model,
		}, func(acct *accounts.Account, client *bogdanfinn.TlsClient) AttemptOutcome {
			if !AccountSatisfies(acct, accounts.CapChat.Name) {
				return AttemptOutcome{StatusCode: http.StatusForbidden, Err: errAccountCapDenied}
			}
			translated := chatgptrequestconverter.ConvertAPIRequest(apiReq, acct, acct.Proxy, client)
			state := chatgpt.NewChatClientState()
			resp, wsConn, turnStile, status, cErr := conversationClientOrder(&client, acct, translated, acct.Proxy, false, state, h.accountPool)
			return AttemptOutcome{
				Response:   resp,
				WSConn:     wsConn,
				TurnStile:  turnStile,
				Payload:    chatAttemptBundle{client: client, translated: translated, clientState: state},
				StatusCode: status,
				Err:        cErr,
			}
		})
		if callErr != nil {
			return "", "", callErr
		}
		if res.Outcome.Response == nil {
			return "", "", errors.New("empty chatgpt response")
		}
		defer res.Outcome.Response.Body.Close()
		if res.Outcome.Response.StatusCode != http.StatusOK {
			if res.Outcome.WSConn != nil {
				_ = res.Outcome.WSConn.Close()
			}
			return "", "", FailoverStatusError(res, res.Outcome.Response.StatusCode)
		}
		bundle, _ := res.Outcome.Payload.(chatAttemptBundle)
		detailed := chatgpt.HandlerDetailedWithOptions(
			nil,
			res.Outcome.Response,
			bundle.client,
			res.Account,
			uuid.NewString(),
			bundle.translated,
			false,
			apiReq.Model,
			chatgpt.HandlerDetailedOptions{
				Websocket:      res.Outcome.WSConn,
				ClientState:    bundle.clientState,
				ProxyURL:       res.Account.Proxy,
				SuppressOutput: true,
			},
		)
		if strings.TrimSpace(detailed.Text) == "" {
			return "", "", errors.New("empty chatgpt vision output")
		}
		return detailed.Text, detailed.ThinkingText, nil
	}

	tryCandidate := func(prov, mdl string) (string, string, error) {
		switch prov {
		case "gemini":
			if h.registry == nil {
				return "", "", errors.New("registry unavailable")
			}
			p, ok := h.registry.Get("gemini")
			if !ok {
				return "", "", errors.New("gemini provider not found")
			}
			gem, ok := p.(*provider.GeminiProvider)
			if !ok {
				return "", "", errors.New("invalid gemini provider")
			}
			return gem.AnalyzeImages(ctx, mdl, combinedPrompt, []provider.GeminiImageInput{{
				Data:        imgBytes,
				ContentType: mimeType,
				Filename:    filename,
			}})
		case "chatgpt":
			return runChatGPT(mdl)
		case "dashscope":
			if h.registry == nil {
				return "", "", errors.New("registry unavailable")
			}
			p, ok := h.registry.Get("dashscope")
			if !ok {
				return "", "", errors.New("dashscope provider not found")
			}
			ds, ok := p.(*provider.DashScopeProvider)
			if !ok {
				return "", "", errors.New("invalid dashscope provider")
			}
			return ds.ChatCompletionVision(ctx, systemPrompt, userPrompt, mdl, dataURL)
		case "siliconflow":
			if h.registry == nil {
				return "", "", errors.New("registry unavailable")
			}
			p, ok := h.registry.Get("siliconflow")
			if !ok {
				return "", "", errors.New("siliconflow provider not found")
			}
			sf, ok := p.(*provider.SiliconFlowProvider)
			if !ok {
				return "", "", errors.New("invalid siliconflow provider")
			}
			return sf.ChatCompletionVision(ctx, systemPrompt, userPrompt, mdl, dataURL)
		default:
			return "", "", fmt.Errorf("provider %s does not support asset vision reverse prompt", prov)
		}
	}

	type attemptTarget struct {
		provider string
		model    string
	}
	var targets []attemptTarget
	reqModel := strings.TrimSpace(requestedModel)
	if reqModel != "" && !strings.EqualFold(reqModel, "auto") {
		prov := dramaLLMProviderForModel(reqModel)
		targets = append(targets, attemptTarget{provider: prov, model: reqModel})
	} else {
		for _, m := range h.discoverAIModels() {
			if m.Available && m.SupportsVision {
				targets = append(targets, attemptTarget{provider: m.Provider, model: m.ID})
			}
		}
	}
	if len(targets) == 0 {
		return "", "", "", "", errors.New("当前号池无可用的多模态视觉模型，请先启用 Gemini、ChatGPT、百炼 Qwen-VL 或硅基流动 VL 账号")
	}

	var errs []string
	for _, t := range targets {
		txt, reas, callErr := tryCandidate(t.provider, t.model)
		if callErr == nil && strings.TrimSpace(txt) != "" {
			return txt, reas, t.provider, t.model, nil
		}
		if callErr != nil {
			errs = append(errs, fmt.Sprintf("%s/%s: %s", t.provider, t.model, callErr.Error()))
		}
	}
	return "", "", "", "", errors.New(strings.Join(errs, "; "))
}

// ─── 智能文本解析 (POST /admin/api/v1/assets/ai-parse) ────────────────────────

type aiParseAssetRequest struct {
	RawText   string   `json:"raw_text"`
	RawHTML   string   `json:"raw_html"`
	SourceURL string   `json:"source_url"`
	Images    []string `json:"images"`
	Model     string   `json:"model"`
	HintType  string   `json:"hint_type"`
}

func extractJSONObjectFromText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if m := reJSONFence.FindStringSubmatch(trimmed); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start >= 0 && end > start {
		return trimmed[start : end+1]
	}
	return trimmed
}

func stripThinkingAndExtract(raw string) (cleaned string, thinking string) {
	matches := reThinkingBlock.FindAllStringSubmatch(raw, -1)
	if len(matches) > 0 {
		var parts []string
		for _, m := range matches {
			if len(m) > 1 && strings.TrimSpace(m[1]) != "" {
				parts = append(parts, strings.TrimSpace(m[1]))
			}
		}
		thinking = strings.Join(parts, "\n\n")
		cleaned = strings.TrimSpace(reThinkingBlock.ReplaceAllString(raw, ""))
		return cleaned, thinking
	}
	return strings.TrimSpace(raw), ""
}

func extractVariablesFromPromptText(text string) []AssetPromptVariable {
	seen := make(map[string]bool)
	var out []AssetPromptVariable
	for _, re := range []*regexp.Regexp{reVarBracket, reVarCurly} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if len(m) < 2 {
				continue
			}
			key := strings.TrimSpace(m[1])
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, AssetPromptVariable{
				Key:          key,
				Label:        key,
				DefaultValue: key,
			})
		}
	}
	return out
}

func heuristicParseAssetText(rawText, titleHint, sourceURL, hintType string) AssetAIDraft {
	clean := strings.TrimSpace(rawText)
	lines := strings.Split(strings.ReplaceAll(clean, "\r\n", "\n"), "\n")
	firstLine := ""
	for _, ln := range lines {
		if t := strings.TrimSpace(ln); t != "" {
			firstLine = t
			break
		}
	}

	draftType := normalizeAssetType(hintType)
	if strings.TrimSpace(hintType) == "" {
		lower := strings.ToLower(clean)
		switch {
		case strings.Contains(lower, "角色设定") || strings.Contains(lower, "外貌特征") || strings.Contains(lower, "性格") || strings.Contains(lower, "appearance:") || strings.Contains(lower, "personality:"):
			draftType = "character"
		case strings.Contains(lower, "场景设定") || strings.Contains(lower, "视觉锚点") || strings.Contains(lower, "光照变体") || strings.Contains(lower, "lighting_variant"):
			draftType = "scene"
		case strings.Contains(lower, "叙事道具") || strings.Contains(lower, "道具设定") || strings.Contains(lower, "状态变体") || strings.Contains(lower, "尺度参照"):
			draftType = "prop"
		case strings.Contains(lower, "分镜") || strings.Contains(lower, "worldview") || strings.Contains(lower, "## ") && len(clean) > 400:
			draftType = "text"
		default:
			draftType = "prompt"
		}
	}

	subType := "general"
	lower := strings.ToLower(clean)
	switch draftType {
	case "prompt":
		switch {
		case strings.Contains(lower, "camera") || strings.Contains(lower, "运镜") || strings.Contains(lower, "veo") || strings.Contains(lower, "sora") || strings.Contains(lower, "fps"):
			subType = "video"
		case strings.Contains(lower, "system prompt") || strings.Contains(lower, "you are") || strings.Contains(lower, "你是"):
			subType = "chat_system"
		default:
			subType = "image"
		}
	case "character":
		subType = "role_card"
	case "scene":
		subType = "location"
	case "prop":
		subType = "narrative_prop"
	case "text":
		subType = "note"
	}

	// 尝试拆分 Negative prompt
	posContent := clean
	negPrompt := ""
	for i, ln := range lines {
		low := strings.ToLower(strings.TrimSpace(ln))
		if strings.HasPrefix(low, "negative prompt:") || strings.HasPrefix(low, "negative:") || strings.HasPrefix(low, "负向提示词:") || strings.HasPrefix(low, "负向提示词：") {
			posContent = strings.TrimSpace(strings.Join(lines[:i], "\n"))
			val := ln
			if idx := strings.IndexAny(val, ":："); idx >= 0 {
				val = val[idx+1:]
			}
			negPrompt = strings.TrimSpace(strings.Join(append([]string{strings.TrimSpace(val)}, lines[i+1:]...), "\n"))
			break
		}
	}

	title := strings.TrimSpace(titleHint)
	if title == "" {
		title = strings.TrimLeft(firstLine, "#*- ")
		if runes := []rune(title); len(runes) > 36 {
			title = string(runes[:36]) + "…"
		}
		if title == "" && sourceURL != "" {
			if u, err := url.Parse(sourceURL); err == nil {
				title = u.Hostname()
			}
		}
		if title == "" {
			title = "智能识别资产"
		}
	}

	contentEN := posContent
	contentZH := ""
	if containsHanzi(posContent) && !containsSignificantASCIIWords(posContent) {
		contentZH = posContent
	}

	return AssetAIDraft{
		Type:           draftType,
		SubType:        subType,
		Title:          title,
		Content:        contentEN,
		ContentZH:      contentZH,
		NegativePrompt: negPrompt,
		Variables:      extractVariablesFromPromptText(posContent),
		Meta:           map[string]interface{}{},
	}
}

func containsHanzi(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func containsSignificantASCIIWords(s string) bool {
	words := 0
	for _, tok := range strings.Fields(s) {
		asciiLetters := 0
		for _, r := range tok {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				asciiLetters++
			}
		}
		if asciiLetters >= 3 {
			words++
		}
	}
	return words >= 4
}

func (h *AssetVaultHandler) parseTextWithAIOrFallback(ctx context.Context, model, rawText, titleHint, sourceURL, hintType string) (draft AssetAIDraft, usedModel string, usedFallback bool, warning string) {
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		trimmed = titleHint
	}
	sysPrompt := `你是 AI 创意资产库结构化解析专家。请将用户输入（提示词、网页正文、角色设定、场景设定、道具设定或脚本文案）解析为一个严格合法的 JSON 对象，不要包含任何多余解释。
JSON 字段规范：
{
  "type": "prompt | character | scene | prop | text | image | video | audio | file",
  "sub_type": "如果是 prompt: image|video|chat_system|drama|general；如果是 character: persona|role_card；如果是 scene: location|interior|exterior；如果是 prop: narrative_prop|costume|artifact；如果是 text: script|worldview|outline|note",
  "title": "简明准确的中文标题（不超过28字）",
  "description": "一句话简介",
  "content": "主正文（如果是生图/视频提示词，优先放英文提示词；若为角色/场景/道具设定则放核心描述）",
  "content_zh": "如果是 prompt，提供自然准确的中文提示词对照",
  "negative_prompt": "负向提示词（若无则空字符串）",
  "tags": ["标签1", "标签2"],
  "variables": [{"key": "变量名", "label": "显示名", "default_value": "默认值"}],
  "meta": {
    "model": "推荐模型(如有)",
    "size": "画幅/尺寸(如有)",
    "aspect_ratio": "比例(如有)",
    "camera_style": "运镜(如有)",
    "appearance": "角色外貌(如是character)",
    "personality": "角色性格(如是character)",
    "voice_preference": "角色声线(如是character)",
    "fixed_prompt": "角色生图固定外貌词(如是character)",
    "visual_anchors": "场景视觉锚点关键词(如是scene)",
    "lighting_variant": "场景光照变体(如是scene)",
    "state_variants": "道具状态变体(如是prop)",
    "scale_ref": "道具尺度参照(如是prop)"
  }
}`
	var userBuilder strings.Builder
	if sourceURL != "" {
		userBuilder.WriteString("来源 URL: " + sourceURL + "\n")
	}
	if titleHint != "" {
		userBuilder.WriteString("标题线索: " + titleHint + "\n")
	}
	if hintType != "" {
		userBuilder.WriteString("建议类型: " + hintType + "\n")
	}
	userBuilder.WriteString("原始内容:\n")
	if runes := []rune(trimmed); len(runes) > 6000 {
		userBuilder.WriteString(string(runes[:6000]))
	} else {
		userBuilder.WriteString(trimmed)
	}

	out, actualModel, err := h.executeAssetTextAI(ctx, model, sysPrompt, userBuilder.String())
	if err != nil {
		return heuristicParseAssetText(trimmed, titleHint, sourceURL, hintType), "", true, "号池模型暂不可用，已使用本地启发式规则完成解析: " + err.Error()
	}

	cleaned, _ := stripThinkingAndExtract(out)
	jsonStr := extractJSONObjectFromText(cleaned)
	var parsed AssetAIDraft
	if jErr := json.Unmarshal([]byte(jsonStr), &parsed); jErr != nil || strings.TrimSpace(parsed.Title) == "" && strings.TrimSpace(parsed.Content) == "" {
		return heuristicParseAssetText(trimmed, titleHint, sourceURL, hintType), actualModel, true, "AI 返回格式未能解析为 JSON，已自动降级为本地规则解析"
	}
	parsed.Type = normalizeAssetType(firstNonEmptyString(parsed.Type, hintType))
	if parsed.Content == "" && parsed.ContentZH != "" {
		parsed.Content = parsed.ContentZH
	}
	if len(parsed.Variables) == 0 && parsed.Type == "prompt" {
		parsed.Variables = extractVariablesFromPromptText(parsed.Content)
	}
	parsed.Tags = normalizeGalleryTags(parsed.Tags)
	if parsed.Meta == nil {
		parsed.Meta = map[string]interface{}{}
	}
	return parsed, actualModel, false, ""
}

// AIParseAsset POST /admin/api/v1/assets/ai-parse & POST /v1/assets/ai-parse
func (h *AssetVaultHandler) AIParseAsset(c *gin.Context) {
	var req aiParseAssetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}
	rawText := strings.TrimSpace(req.RawText)
	var candidateImages []ExtractURLCandidateImage
	seenImgs := make(map[string]bool)
	for _, img := range req.Images {
		u := strings.TrimSpace(img)
		if u != "" && !seenImgs[u] {
			seenImgs[u] = true
			candidateImages = append(candidateImages, ExtractURLCandidateImage{URL: u, Source: "clipboard"})
		}
	}
	titleHint := ""
	if strings.TrimSpace(req.RawHTML) != "" {
		if doc, err := goquery.NewDocumentFromReader(strings.NewReader(req.RawHTML)); err == nil {
			titleHint = strings.TrimSpace(doc.Find("title").First().Text())
			doc.Find("img").Each(func(_ int, s *goquery.Selection) {
				src := strings.TrimSpace(firstNonEmptyString(s.AttrOr("src", ""), s.AttrOr("data-src", "")))
				if src == "" || seenImgs[src] || strings.HasPrefix(strings.ToLower(src), "data:image/svg") {
					return
				}
				seenImgs[src] = true
				candidateImages = append(candidateImages, ExtractURLCandidateImage{
					URL:    src,
					Alt:    strings.TrimSpace(s.AttrOr("alt", "")),
					Source: "clipboard_html",
				})
			})
			if rawText == "" {
				doc.Find("script,style,noscript").Remove()
				rawText = collapseWhitespace(doc.Text())
			}
		}
	}
	if rawText == "" && len(candidateImages) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "raw_text, raw_html or images is required"})
		return
	}

	draft, usedModel, usedFallback, warning := h.parseTextWithAIOrFallback(
		c.Request.Context(),
		req.Model,
		rawText,
		titleHint,
		req.SourceURL,
		req.HintType,
	)
	c.JSON(http.StatusOK, gin.H{
		"draft":            draft,
		"candidate_images": candidateImages,
		"used_model":       usedModel,
		"used_fallback":    usedFallback,
		"warning":          warning,
	})
}

// ─── 分层智能 URL 抓取 (POST /admin/api/v1/assets/extract-url) ──────────────────

type extractURLRequest struct {
	URL                string `json:"url" binding:"required"`
	UseBrowserFallback bool   `json:"use_browser_fallback"`
	AIParse            *bool  `json:"ai_parse"`
	Model              string `json:"model"`
}

func collapseWhitespace(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		t := strings.Join(strings.Fields(ln), " ")
		if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

func isDirectMediaContentType(mimeType, urlPath string) (isMedia bool, assetType string) {
	lowerMime := strings.ToLower(strings.TrimSpace(mimeType))
	lowerExt := strings.ToLower(filepath.Ext(strings.TrimSpace(urlPath)))
	switch {
	case strings.HasPrefix(lowerMime, "image/") || lowerExt == ".png" || lowerExt == ".jpg" || lowerExt == ".jpeg" || lowerExt == ".webp" || lowerExt == ".gif":
		return true, "image"
	case strings.HasPrefix(lowerMime, "video/") || lowerExt == ".mp4" || lowerExt == ".webm" || lowerExt == ".mov" || lowerExt == ".m4v":
		return true, "video"
	case strings.HasPrefix(lowerMime, "audio/") || lowerExt == ".mp3" || lowerExt == ".wav" || lowerExt == ".ogg" || lowerExt == ".m4a" || lowerExt == ".flac":
		return true, "audio"
	case lowerMime == "application/pdf" || strings.HasPrefix(lowerMime, "application/zip") || strings.HasPrefix(lowerMime, "application/octet-stream") || lowerExt == ".pdf":
		return true, "file"
	case strings.HasPrefix(lowerMime, "text/plain") || strings.HasPrefix(lowerMime, "text/markdown") || strings.HasPrefix(lowerMime, "application/json") || lowerExt == ".md" || lowerExt == ".txt":
		return true, "text"
	default:
		return false, ""
	}
}

func looksLikelyJunkImage(rawURL string, w, h int) bool {
	if (w > 0 && w < 96) || (h > 0 && h < 96) {
		return true
	}
	lower := strings.ToLower(rawURL)
	if strings.HasPrefix(lower, "data:image/svg") || strings.HasSuffix(lower, ".svg") || strings.HasSuffix(lower, ".ico") {
		return true
	}
	for _, noise := range []string{"favicon", "sprite", "pixel", "1x1", "spacer", "badge", "tracking", "analytics"} {
		if strings.Contains(lower, noise) {
			return true
		}
	}
	return false
}

func resolveURLRef(base *url.URL, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, "data:image/svg") {
		return ""
	}
	if strings.HasPrefix(trimmed, "data:") {
		return trimmed
	}
	ref, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	return base.ResolveReference(ref).String()
}

func extractHTMLMetadataAndImages(baseURL *url.URL, htmlBody string) (title, desc, text string, imgs []ExtractURLCandidateImage) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(htmlBody))
	if err != nil {
		return "", "", "", nil
	}

	ogTitle := strings.TrimSpace(doc.Find(`meta[property="og:title"]`).AttrOr("content", ""))
	twTitle := strings.TrimSpace(doc.Find(`meta[name="twitter:title"]`).AttrOr("content", ""))
	docTitle := strings.TrimSpace(doc.Find("title").First().Text())
	title = firstNonEmptyString(ogTitle, twTitle, docTitle)

	ogDesc := strings.TrimSpace(doc.Find(`meta[property="og:description"]`).AttrOr("content", ""))
	twDesc := strings.TrimSpace(doc.Find(`meta[name="twitter:description"]`).AttrOr("content", ""))
	metaDesc := strings.TrimSpace(doc.Find(`meta[name="description"]`).AttrOr("content", ""))
	desc = firstNonEmptyString(ogDesc, twDesc, metaDesc)

	seen := make(map[string]bool)
	addCandidate := func(raw, alt, srcTag string, w, h int) {
		resolved := resolveURLRef(baseURL, raw)
		if resolved == "" || seen[resolved] || looksLikelyJunkImage(resolved, w, h) {
			return
		}
		seen[resolved] = true
		imgs = append(imgs, ExtractURLCandidateImage{
			URL:    resolved,
			Alt:    strings.TrimSpace(alt),
			Source: srcTag,
			Width:  w,
			Height: h,
		})
	}

	doc.Find(`meta[property="og:image"], meta[property="og:image:url"], meta[name="twitter:image"]`).Each(func(_ int, s *goquery.Selection) {
		addCandidate(s.AttrOr("content", ""), title, "meta:og_image", 0, 0)
	})

	// JSON-LD 提取补充文本与图片
	var jsonLDSnippets []string
	doc.Find(`script[type="application/ld+json"]`).Each(func(_ int, s *goquery.Selection) {
		raw := strings.TrimSpace(s.Text())
		if raw == "" {
			return
		}
		var obj map[string]interface{}
		if json.Unmarshal([]byte(raw), &obj) == nil {
			if t, ok := obj["headline"].(string); ok && title == "" {
				title = strings.TrimSpace(t)
			}
			if d, ok := obj["description"].(string); ok && strings.TrimSpace(d) != "" {
				jsonLDSnippets = append(jsonLDSnippets, strings.TrimSpace(d))
			}
			if im, ok := obj["image"].(string); ok {
				addCandidate(im, title, "json_ld", 0, 0)
			} else if imList, ok := obj["image"].([]interface{}); ok {
				for _, item := range imList {
					if str, ok := item.(string); ok {
						addCandidate(str, title, "json_ld", 0, 0)
					}
				}
			}
		}
	})

	doc.Find("img").Each(func(_ int, s *goquery.Selection) {
		w, _ := strconv.Atoi(strings.TrimSpace(s.AttrOr("width", "0")))
		h, _ := strconv.Atoi(strings.TrimSpace(s.AttrOr("height", "0")))
		src := firstNonEmptyString(s.AttrOr("data-src", ""), s.AttrOr("data-original", ""), s.AttrOr("src", ""))
		if src == "" {
			if srcset := strings.TrimSpace(s.AttrOr("srcset", "")); srcset != "" {
				parts := strings.Split(srcset, ",")
				if len(parts) > 0 {
					fields := strings.Fields(strings.TrimSpace(parts[len(parts)-1]))
					if len(fields) > 0 {
						src = fields[0]
					}
				}
			}
		}
		addCandidate(src, s.AttrOr("alt", ""), "html_img", w, h)
	})

	// 清理无关节点并抽取正文
	doc.Find("script,style,noscript,svg,nav,footer,iframe").Remove()
	mainSel := doc.Find("article,main,[role='main']").First()
	var bodyText string
	if mainSel.Length() > 0 {
		bodyText = collapseWhitespace(mainSel.Text())
	}
	if len([]rune(bodyText)) < 60 {
		bodyText = collapseWhitespace(doc.Find("body").Text())
	}
	if bodyText == "" && len(jsonLDSnippets) > 0 {
		bodyText = strings.Join(jsonLDSnippets, "\n")
	}
	if desc != "" && !strings.Contains(bodyText, desc) {
		if bodyText != "" {
			bodyText = desc + "\n\n" + bodyText
		} else {
			bodyText = desc
		}
	}
	if len(imgs) > 24 {
		imgs = imgs[:24]
	}
	return title, desc, bodyText, imgs
}

func looksLikeSPAPlaceholder(rawHTML, extractedText string) bool {
	if len([]rune(strings.TrimSpace(extractedText))) >= 140 {
		return false
	}
	low := strings.ToLower(rawHTML)
	return strings.Contains(low, `id="root"`) ||
		strings.Contains(low, `id="app"`) ||
		strings.Contains(low, `id="__next"`) ||
		strings.Contains(low, "enable javascript") ||
		strings.Contains(low, "please enable javascript")
}

func (h *AssetVaultHandler) runLocalChromeSPAFetch(ctx context.Context, targetURL string) (renderedHTML, pageTitle, finalURL string, imageURLs []string, err error) {
	if h.browserFetchFn != nil {
		return h.browserFetchFn(ctx, targetURL)
	}
	execPath, err := provider.ResolveChromeExecutable()
	if err != nil {
		return "", "", "", nil, err
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(execPath),
		chromedp.Headless,
		chromedp.NoSandbox,
		chromedp.DisableGPU,
		chromedp.Flag("disable-dev-shm-usage", true),
	)
	if h.runtime != nil && h.runtime.ProxyPool != nil {
		if p := strings.TrimSpace(h.runtime.ProxyPool.Allocate()); p != "" {
			opts = append(opts, chromedp.ProxyServer(p))
		}
	} else if h.cfg != nil && strings.TrimSpace(h.cfg.ProxyURL) != "" {
		opts = append(opts, chromedp.ProxyServer(strings.TrimSpace(h.cfg.ProxyURL)))
	}

	bCtx, cancel := context.WithTimeout(ctx, defaultBrowserTimeout)
	defer cancel()
	allocCtx, allocCancel := chromedp.NewExecAllocator(bCtx, opts...)
	defer allocCancel()
	tabCtx, tabCancel := chromedp.NewContext(allocCtx)
	defer tabCancel()

	var evalRes struct {
		Title    string   `json:"title"`
		FinalURL string   `json:"final_url"`
		Text     string   `json:"text"`
		Images   []string `json:"images"`
		HTML     string   `json:"html"`
	}
	if _, err := chromedp.Run(tabCtx, chromedp.Navigate(targetURL)); err != nil {
		return "", "", "", nil, err
	}
	_, _ = chromedp.Run(tabCtx, chromedp.WaitReady("body"))
	select {
	case <-tabCtx.Done():
		return "", "", "", nil, tabCtx.Err()
	case <-time.After(1500 * time.Millisecond):
	}
	rawJSON, err := chromedp.Run(tabCtx, chromedp.Evaluate[string](`JSON.stringify((() => {
		const imgs = Array.from(document.images || [])
			.filter(img => (img.naturalWidth === 0 || img.naturalWidth >= 140) && (img.currentSrc || img.src))
			.map(img => img.currentSrc || img.src);
		return {
			title: document.title || '',
			final_url: window.location.href || '',
			text: document.body ? document.body.innerText || '' : '',
			images: Array.from(new Set(imgs)).slice(0, 24),
			html: document.documentElement ? document.documentElement.outerHTML.slice(0, 500000) : ''
		};
	})())`))
	if err != nil {
		return "", "", "", nil, err
	}
	if uErr := json.Unmarshal([]byte(rawJSON), &evalRes); uErr != nil {
		return "", "", "", nil, uErr
	}
	return evalRes.HTML, evalRes.Title, evalRes.FinalURL, evalRes.Images, nil
}

// ExtractURLAsset POST /admin/api/v1/assets/extract-url & POST /v1/assets/extract-url
func (h *AssetVaultHandler) ExtractURLAsset(c *gin.Context) {
	var req extractURLRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}
	parsedURL, err := provider.ValidatePublicMediaURL(req.URL, h.allowPrivateFetch)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx := c.Request.Context()
	client := h.httpClientWithSSRFCheck()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	httpReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	httpReq.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/*,video/*,audio/*,*/*;q=0.8")

	resp, err := client.Do(httpReq)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "请求目标 URL 失败: " + err.Error()})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.JSON(http.StatusBadGateway, gin.H{"error": fmt.Sprintf("目标站点返回 HTTP %d", resp.StatusCode)})
		return
	}

	finalURL := parsedURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL
	}

	mimeType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if idx := strings.Index(mimeType, ";"); idx > 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}

	aiParseEnabled := req.AIParse == nil || *req.AIParse
	var warnings []string

	// Layer 1: 媒体/文档直链快速识别
	if isDirect, directType := isDirectMediaContentType(mimeType, finalURL.Path); isDirect {
		baseName := filepath.Base(finalURL.Path)
		if baseName == "" || baseName == "/" || baseName == "." {
			baseName = finalURL.Hostname()
		}
		var candidateImgs []ExtractURLCandidateImage
		if directType == "image" {
			candidateImgs = append(candidateImgs, ExtractURLCandidateImage{
				URL:    finalURL.String(),
				Alt:    baseName,
				Source: "direct_media",
			})
		}
		rawSnippet := ""
		if directType == "text" {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
			rawSnippet = strings.TrimSpace(string(data))
		}
		draft := AssetAIDraft{
			Type:    directType,
			SubType: "reference",
			Title:   baseName,
			Content: rawSnippet,
			Meta:    map[string]interface{}{"mime_type": mimeType, "source_url": finalURL.String()},
		}
		if directType == "text" && rawSnippet != "" && aiParseEnabled {
			parsedDraft, usedModel, usedFallback, w := h.parseTextWithAIOrFallback(ctx, req.Model, rawSnippet, baseName, finalURL.String(), "")
			draft = parsedDraft
			if w != "" {
				warnings = append(warnings, w)
			}
			c.JSON(http.StatusOK, gin.H{
				"url":              req.URL,
				"final_url":        finalURL.String(),
				"layer":            "direct_media",
				"browser_used":     false,
				"mime_type":        mimeType,
				"title":            draft.Title,
				"raw_text":         rawSnippet,
				"candidate_images": candidateImgs,
				"draft":            draft,
				"used_model":       usedModel,
				"used_fallback":    usedFallback,
				"warnings":         warnings,
			})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"url":              req.URL,
			"final_url":        finalURL.String(),
			"layer":            "direct_media",
			"browser_used":     false,
			"mime_type":        mimeType,
			"title":            baseName,
			"raw_text":         rawSnippet,
			"candidate_images": candidateImgs,
			"draft":            draft,
			"warnings":         warnings,
		})
		return
	}

	// Layer 2: 网页静态 HTML 解析
	htmlBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxExtractHTMLBytes))
	if readErr != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "读取网页响应失败: " + readErr.Error()})
		return
	}
	htmlBody := string(htmlBytes)
	pageTitle, pageDesc, extractedText, candidateImgs := extractHTMLMetadataAndImages(finalURL, htmlBody)
	layer := "static_html"
	browserUsed := false

	// Layer 3: 可选本地 Chrome SPA 动态渲染兜底
	if req.UseBrowserFallback || looksLikeSPAPlaceholder(htmlBody, extractedText) {
		rHTML, rTitle, rFinal, rImgs, bErr := h.runLocalChromeSPAFetch(ctx, finalURL.String())
		if bErr == nil {
			browserUsed = true
			layer = "browser_spa"
			if strings.TrimSpace(rFinal) != "" {
				if u, pErr := url.Parse(rFinal); pErr == nil {
					finalURL = u
				}
			}
			if rHTML != "" {
				bTitle, bDesc, bText, bImgs := extractHTMLMetadataAndImages(finalURL, rHTML)
				pageTitle = firstNonEmptyString(bTitle, rTitle, pageTitle)
				pageDesc = firstNonEmptyString(bDesc, pageDesc)
				if len([]rune(bText)) > len([]rune(extractedText)) {
					extractedText = bText
				}
				seen := make(map[string]bool)
				merged := make([]ExtractURLCandidateImage, 0, len(bImgs)+len(rImgs)+len(candidateImgs))
				for _, im := range bImgs {
					if !seen[im.URL] {
						seen[im.URL] = true
						merged = append(merged, im)
					}
				}
				for _, u := range rImgs {
					res := resolveURLRef(finalURL, u)
					if res != "" && !seen[res] && !looksLikelyJunkImage(res, 0, 0) {
						seen[res] = true
						merged = append(merged, ExtractURLCandidateImage{URL: res, Source: "browser_spa"})
					}
				}
				for _, im := range candidateImgs {
					if !seen[im.URL] {
						seen[im.URL] = true
						merged = append(merged, im)
					}
				}
				candidateImgs = merged
			}
		} else {
			warnings = append(warnings, "动态 SPA 渲染兜底未启用（已保留静态 HTML 提取结果）: "+bErr.Error())
		}
	}

	var draft AssetAIDraft
	var usedModel string
	var usedFallback bool
	if aiParseEnabled {
		var w string
		draft, usedModel, usedFallback, w = h.parseTextWithAIOrFallback(
			ctx,
			req.Model,
			firstNonEmptyString(extractedText, pageDesc, pageTitle),
			pageTitle,
			finalURL.String(),
			"",
		)
		if w != "" {
			warnings = append(warnings, w)
		}
	} else {
		draft = heuristicParseAssetText(firstNonEmptyString(extractedText, pageDesc, pageTitle), pageTitle, finalURL.String(), "")
	}

	c.JSON(http.StatusOK, gin.H{
		"url":              req.URL,
		"final_url":        finalURL.String(),
		"layer":            layer,
		"browser_used":     browserUsed,
		"mime_type":        mimeType,
		"title":            pageTitle,
		"description":      pageDesc,
		"raw_text":         extractedText,
		"candidate_images": candidateImgs,
		"draft":            draft,
		"used_model":       usedModel,
		"used_fallback":    usedFallback,
		"warnings":         warnings,
	})
}

// ─── 高级多模态推理看图反推提示词 (POST /admin/api/v1/assets/reverse-prompt) ───

type reversePromptRequest struct {
	ImageDataURL string `json:"image_data_url"`
	B64JSON      string `json:"b64_json"`
	ImageURL     string `json:"image_url"`
	AssetID      string `json:"asset_id"`
	Model        string `json:"model"`
	Focus        string `json:"focus"`
	ExtraHint    string `json:"extra_hint"`
}

type reversePromptResult struct {
	Reasoning        string                `json:"reasoning,omitempty"`
	Title            string                `json:"title"`
	PromptEN         string                `json:"prompt_en"`
	PromptZH         string                `json:"prompt_zh"`
	NegativePrompt   string                `json:"negative_prompt,omitempty"`
	Tags             []string              `json:"tags,omitempty"`
	Variables        []AssetPromptVariable `json:"variables,omitempty"`
	RecommendedModel string                `json:"recommended_model,omitempty"`
	RecommendedSize  string                `json:"recommended_size,omitempty"`
	StyleNotes       string                `json:"style_notes,omitempty"`
	UsedModel        string                `json:"used_model,omitempty"`
	UsedProvider     string                `json:"used_provider,omitempty"`
}

func (h *AssetVaultHandler) resolveImageBytesByAssetID(ctx context.Context, assetID string) ([]byte, string, string, error) {
	var asset db.UserAsset
	if h.db == nil {
		h.mu.RLock()
		a, ok := h.memAssets[assetID]
		h.mu.RUnlock()
		if !ok {
			return nil, "", "", errors.New("asset not found")
		}
		asset = a
	} else {
		if err := h.db.First(&asset, "id = ?", assetID).Error; err != nil {
			return nil, "", "", errors.New("asset not found")
		}
	}
	if len(asset.BlobData) > 0 {
		mt := firstNonEmptyString(asset.MimeType, http.DetectContentType(asset.BlobData))
		return asset.BlobData, mt, asset.ID + ".png", nil
	}
	if asset.FilePath != "" && h.storageEngine != nil {
		if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
			if data, err := mse.Read(ctx, asset.FilePath); err == nil && len(data) > 0 {
				mt := firstNonEmptyString(asset.MimeType, http.DetectContentType(data))
				return data, mt, filepath.Base(asset.FilePath), nil
			}
		}
	}
	if strings.HasPrefix(asset.URL, "/storage/") {
		if data, mt, _, ok := LoadLocalImageAsset(asset.URL, h.storageEngine, h.db); ok && len(data) > 0 {
			return data, mt, asset.ID + ".png", nil
		}
	}
	if strings.HasPrefix(strings.ToLower(asset.URL), "http://") || strings.HasPrefix(strings.ToLower(asset.URL), "https://") {
		data, mt, _, err := h.downloadRemoteURLBytes(ctx, asset.URL)
		return data, mt, asset.ID + ".png", err
	}
	return nil, "", "", errors.New("asset has no readable image bytes")
}

// ReversePromptAsset POST /admin/api/v1/assets/reverse-prompt & POST /v1/assets/reverse-prompt
func (h *AssetVaultHandler) ReversePromptAsset(c *gin.Context) {
	var req reversePromptRequest
	var imgBytes []byte
	var mimeType string
	filename := "image.png"

	ct := strings.ToLower(c.ContentType())
	if strings.Contains(ct, "multipart/form-data") {
		req.Model = c.PostForm("model")
		req.Focus = c.PostForm("focus")
		req.ExtraHint = c.PostForm("extra_hint")
		req.AssetID = c.PostForm("asset_id")
		req.ImageURL = c.PostForm("image_url")
		if fh, err := c.FormFile("file"); err == nil && fh != nil {
			if fh.Size > maxReverseImageBytes {
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "image exceeds 20MB limit"})
				return
			}
			f, oErr := fh.Open()
			if oErr != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "open image file: " + oErr.Error()})
				return
			}
			defer f.Close()
			data, rErr := io.ReadAll(io.LimitReader(f, maxReverseImageBytes+1))
			if rErr != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "read image file: " + rErr.Error()})
				return
			}
			imgBytes = data
			filename = fh.Filename
			mimeType = fh.Header.Get("Content-Type")
		}
	} else {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
			return
		}
	}

	ctx := c.Request.Context()
	if len(imgBytes) == 0 && (req.B64JSON != "" || req.ImageDataURL != "") {
		imgBytes, mimeType = decodeBase64OrDataURL(req.B64JSON, req.ImageDataURL, "")
	}
	if len(imgBytes) == 0 && strings.TrimSpace(req.AssetID) != "" {
		b, mt, fn, rErr := h.resolveImageBytesByAssetID(ctx, strings.TrimSpace(req.AssetID))
		if rErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": rErr.Error()})
			return
		}
		imgBytes, mimeType, filename = b, mt, fn
	}
	if len(imgBytes) == 0 && strings.TrimSpace(req.ImageURL) != "" {
		b, mt, _, dErr := h.downloadRemoteURLBytes(ctx, strings.TrimSpace(req.ImageURL))
		if dErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": dErr.Error()})
			return
		}
		imgBytes, mimeType = b, mt
	}
	if len(imgBytes) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提供待分析图片（file / image_data_url / b64_json / asset_id / image_url）"})
		return
	}
	if mimeType == "" || mimeType == "application/octet-stream" {
		mimeType = http.DetectContentType(imgBytes)
	}

	focus := firstNonEmptyString(strings.TrimSpace(req.Focus), "image_generation")
	sysPrompt := `你是顶级视觉艺术总监与 AIGC 提示词工程专家。请对输入图片进行深度视觉拆解推理。
请先在 <thinking>...</thinking> 标签内完整输出你的分步思考过程（包括：主体特征、构图景别、光影与色温、材质细节、镜头焦段与艺术风格判断、以及可抽离的 [变量] 槽位设计）。
随后输出一个严格合法的 JSON 对象（不要额外废话），格式如下：
{
  "title": "简明中文标题（如：赛博雨夜霓虹机甲少女）",
  "prompt_en": "高质量可直接用于生图/视频模型的高密度英文提示词（支持 [变量名] 槽位）",
  "prompt_zh": "对应的自然流畅中文提示词",
  "negative_prompt": "建议负向提示词",
  "tags": ["风格", "主题", "光影"],
  "variables": [{"key": "主体", "label": "主体描述", "default_value": "..."}],
  "recommended_model": "建议生图/视频模型（如 flux-schnell / gpt-image-1 / gemini-2.5-flash-image）",
  "recommended_size": "建议画幅（如 1024x1024 / 1024x1536 / 16:9）",
  "style_notes": "摄影/艺术风格与复现要点总结"
}`
	userPrompt := fmt.Sprintf("目标应用场景: %s", focus)
	if strings.TrimSpace(req.ExtraHint) != "" {
		userPrompt += "\n用户补充要求: " + strings.TrimSpace(req.ExtraHint)
	}

	rawOut, nativeReasoning, usedProvider, usedModel, err := h.executeAssetVisionAI(ctx, req.Model, sysPrompt, userPrompt, imgBytes, mimeType, filename)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "多模态看图反推失败: " + err.Error()})
		return
	}

	cleanedText, tagThinking := stripThinkingAndExtract(rawOut)
	combinedReasoning := strings.TrimSpace(nativeReasoning)
	if tagThinking != "" {
		if combinedReasoning != "" && !strings.Contains(combinedReasoning, tagThinking) {
			combinedReasoning += "\n\n" + tagThinking
		} else if combinedReasoning == "" {
			combinedReasoning = tagThinking
		}
	}

	var parsed reversePromptResult
	jsonStr := extractJSONObjectFromText(cleanedText)
	if jErr := json.Unmarshal([]byte(jsonStr), &parsed); jErr != nil || (strings.TrimSpace(parsed.PromptEN) == "" && strings.TrimSpace(parsed.PromptZH) == "") {
		// 容错回退：模型直接输出了自然语言文本而非 JSON
		parsed.PromptEN = strings.TrimSpace(cleanedText)
		parsed.Title = "AI 视觉反推提示词"
	}
	if parsed.Title == "" {
		parsed.Title = "AI 视觉反推提示词"
	}
	if parsed.PromptEN == "" && parsed.PromptZH != "" {
		parsed.PromptEN = parsed.PromptZH
	}
	if len(parsed.Variables) == 0 {
		parsed.Variables = extractVariablesFromPromptText(parsed.PromptEN)
	}
	parsed.Tags = normalizeGalleryTags(parsed.Tags)
	parsed.Reasoning = combinedReasoning
	parsed.UsedModel = usedModel
	parsed.UsedProvider = usedProvider

	c.JSON(http.StatusOK, parsed)
}
