package handler

import (
	"net/http"
	"slices"
	"sort"
	"strings"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/gatewaykeys"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/toolcall"
	officialtypes "ai-web-free/typings/official"
	"ai-web-free/util"

	"github.com/gin-gonic/gin"
)

type chatCapabilities struct {
	Images        bool `json:"images"`
	Tools         bool `json:"tools"`
	ContextTokens int  `json:"context_tokens,omitempty"`
}

type chatModel struct {
	ID           string           `json:"id"`
	DisplayName  string           `json:"display_name"`
	Provider     string           `json:"provider"`
	Kind         string           `json:"kind,omitempty"`
	Alias        bool             `json:"alias,omitempty"`
	Capabilities chatCapabilities `json:"capabilities"`
	Availability string           `json:"availability"`
	Reason       string           `json:"reason"`
	// 别名的实际目标和筛选结果只用于服务端执行，不能从分组目录反推出目标或账号。
	actual   string
	eligible map[string]bool
}

type chatCatalog struct {
	cfg        *config.Config
	reg        *provider.Registry
	group      *gatewaykeys.Group
	external   bool
	candidates []accounts.ChatCandidate
	workspace  string
	byModel    map[string][]accounts.ChatCandidate
}

func chatWorkspace(c *gin.Context) string {
	for _, h := range []string{"ChatGPT-Account-ID", "Team-Account-ID", "X-ChatGPT-Account-ID"} {
		if v := strings.TrimSpace(c.GetHeader(h)); v != "" {
			return v
		}
	}
	_, team, _ := strings.Cut(c.GetHeader("Authorization"), ",")
	return strings.TrimSpace(team)
}

// 目录与执行都从本次请求的分组和内存快照开始，不用聚合缓存判定授权。
func newChatCatalog(c *gin.Context, pool *accounts.Pool, cfg *config.Config, reg *provider.Registry) *chatCatalog {
	group, store := gatewayGroup(c)
	cat := &chatCatalog{cfg: cfg, reg: reg, group: group, external: !isPoolAuthorization(c, cfg), workspace: chatWorkspace(c)}
	if cat.external {
		return cat
	}
	add := func(types []accounts.AccountType, match func(*accounts.Account) bool) {
		cat.candidates = append(cat.candidates, pool.ChatCandidates(types, func(a *accounts.Account) bool {
			return (match == nil || match(a)) && (cat.workspace == "" || a.TeamUserID == cat.workspace || (a.TeamUserID == "" && a.ChatGPTAccountID == cat.workspace))
		})...)
	}
	if group == nil {
		add([]accounts.AccountType{accounts.TypeFree, accounts.TypeNoAuth}, nil)
	} else {
		add(group.Types(), group.Match())
		if store != nil {
			if fb := store.Fallback(group); fb != nil {
				add(fb.Types(), fb.Match())
			}
		}
	}
	// 同一次请求的目录和执行复用索引，避免每个候选重复扫描所有账号的模型数组。
	cat.byModel = make(map[string][]accounts.ChatCandidate)
	for _, a := range cat.candidates {
		for _, id := range a.Models {
			cat.byModel[id] = append(cat.byModel[id], a)
		}
	}
	return cat
}

var chatBaseModels = []string{"auto"}

var chatImageBaseModels = []string{
	"gpt-image-2.5",
	"gpt-image-2.5-sunburst",
	"gpt-image-2.5-flare",
	"gpt-image-2.6",
	"gpt-image-1",
	"dall-e-3",
}

func (cat *chatCatalog) ids() []string {
	var ids []string
	if len(cat.candidates) > 0 || cat.external || cat.group != nil {
		ids = slices.Clone(chatBaseModels)
	}
	for _, a := range cat.candidates {
		ids = append(ids, a.Models...)
	}
	if cat.group != nil {
		ids = append(ids, cat.group.ModelAllowlist...)
		var aliases []string
		for name := range cat.group.ModelAliases {
			aliases = append(aliases, name)
		}
		sort.Strings(aliases)
		ids = append(ids, aliases...)
	} else if !cat.external && cat.workspace == "" && cat.reg != nil {
		for _, id := range []string{"grok", "gemini"} {
			p, ok := cat.reg.Get(id)
			if !ok || p == nil || p.Stats().Active <= 0 {
				continue
			}
			if id == "grok" {
				ids = append(ids, "grok")
			}
			ids = append(ids, p.Descriptor().FeaturedModels...)
		}
	}
	return ids
}

func (cat *chatCatalog) list() []chatModel {
	ids := cat.ids()
	seen := make(map[string]bool)
	emitted := make(map[string]bool)
	out := make([]chatModel, 0, len(ids)+len(chatImageBaseModels))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		m := cat.lookup(id, false, false)
		if m.Reason == "model_not_allowed" || m.Reason == "wrong_modality" {
			continue
		}
		emitted[m.ID] = true
		out = append(out, m)
	}
	for _, img := range cat.imageModels() {
		if img.ID == "" || emitted[img.ID] {
			continue
		}
		emitted[img.ID] = true
		out = append(out, img)
	}
	return out
}

func (cat *chatCatalog) chatGPTImageAvailability() (string, string) {
	if cat.external {
		return "unknown", "permission_unknown"
	}
	hasCooling, needLogin := false, false
	for _, a := range cat.candidates {
		if !a.Login {
			needLogin = true
			continue
		}
		if a.Cooling || a.ImageCooling {
			hasCooling = true
			continue
		}
		return "available", ""
	}
	if hasCooling {
		return "unavailable", "cooldown"
	}
	if needLogin {
		return "unavailable", "login_required"
	}
	return "unavailable", "no_account"
}

func (cat *chatCatalog) imageModels() []chatModel {
	out := make([]chatModel, 0, len(chatImageBaseModels)+10)
	seen := make(map[string]bool)
	appendUnique := func(ids []string, providerID, availability, reason string, checkGroup bool) {
		for _, raw := range ids {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] {
				continue
			}
			alias := false
			if checkGroup && cat.group != nil {
				target, err := cat.group.ResolveModel(id)
				if err != nil {
					continue
				}
				alias = target != id
			}
			seen[id] = true
			out = append(out, chatModel{
				ID:           id,
				DisplayName:  id,
				Provider:     providerID,
				Kind:         "image",
				Alias:        alias,
				Availability: availability,
				Reason:       reason,
			})
		}
	}

	// 1. ChatGPT 生图模型：与对话目录共用本次请求的分组/工作区/号池快照。
	chatgptIDs := slices.Clone(chatImageBaseModels)
	if cat.reg != nil {
		if p, ok := cat.reg.Get("chatgpt"); ok && p != nil {
			chatgptIDs = append(chatgptIDs, p.Descriptor().ImageModels...)
		}
	}
	if cat.group != nil {
		for _, id := range cat.group.ModelAllowlist {
			if looksLikeImageModel(id) {
				chatgptIDs = append(chatgptIDs, id)
			}
		}
		var aliases []string
		for name, target := range cat.group.ModelAliases {
			if looksLikeImageModel(name) || looksLikeImageModel(target) {
				aliases = append(aliases, name)
			}
		}
		sort.Strings(aliases)
		chatgptIDs = append(chatgptIDs, aliases...)
	}
	cgAvail, cgReason := cat.chatGPTImageAvailability()
	appendUnique(chatgptIDs, "chatgpt", cgAvail, cgReason, true)

	// 分组、外部令牌或指定工作区仅作用于 ChatGPT 通道，不跨渠道暴露其他供应商。
	if cat.group != nil || cat.external || cat.workspace != "" || cat.reg == nil {
		return out
	}

	// 2. 其他已启用生图渠道，按渠道自身内存账号与额度状态判定。
	for _, providerID := range []string{"gemini", "grok", "dashscope", "siliconflow", "jimeng"} {
		p, ok := cat.reg.Get(providerID)
		if !ok || p == nil {
			continue
		}
		desc := p.Descriptor()
		if desc.Status != "enabled" {
			continue
		}
		var modelIDs []string
		if len(desc.ImageModels) > 0 {
			modelIDs = append(modelIDs, desc.ImageModels...)
		} else {
			for _, id := range desc.FeaturedModels {
				if looksLikeImageModel(id) {
					modelIDs = append(modelIDs, id)
				}
			}
			if len(modelIDs) == 0 {
				modelIDs = dramaModelsForProvider(providerID, desc.FeaturedModels, nil, "image_generation")
			}
		}
		if len(modelIDs) == 0 {
			continue
		}
		for _, id := range modelIDs {
			avail, reason := providerImageAvailability(p, id)
			appendUnique([]string{id}, providerID, avail, reason, false)
		}
	}
	return out
}

func providerImageAvailability(p provider.ProviderPlugin, model string) (string, string) {
	switch prov := p.(type) {
	case *provider.GrokProvider:
		return prov.ImageModelState(model)
	case *provider.GeminiProvider:
		return prov.ImageModelState(model)
	default:
		st := p.Stats()
		if st.Active > 0 {
			return "available", ""
		}
		if st.RateLimited > 0 {
			return "unavailable", "cooldown"
		}
		return "unavailable", "no_account"
	}
}

func (m chatModel) unavailable(reason string) chatModel {
	m.Availability, m.Reason = "unavailable", reason
	return m
}

func (cat *chatCatalog) resolve(id string, login bool) chatModel {
	return cat.lookup(id, login, true)
}

func (cat *chatCatalog) lookup(id string, login, forExecution bool) chatModel {
	id = strings.TrimSpace(id)
	if id == "" {
		id = "auto"
	}
	m := chatModel{ID: id, DisplayName: id, actual: id, Availability: "available"}
	if cat.cfg != nil {
		m.Capabilities.ContextTokens = cat.cfg.ChatContextTokens
	}
	if cat.group != nil {
		target, err := cat.group.ResolveModel(id)
		if err != nil {
			return m.unavailable("model_not_allowed")
		}
		m.actual = target
		m.Alias = target != id
	}
	model := strings.ToLower(m.actual)
	switch {
	case isGrokModelWithRegistry(cat.reg, model):
		m.Provider = "grok"
	case strings.HasPrefix(model, "gemini"):
		m.Provider = "gemini"
	case strings.HasPrefix(model, "qwen"):
		m.Provider = "dashscope"
	case strings.HasPrefix(model, "deepseek"):
		m.Provider = "deepseek"
	case strings.HasPrefix(model, "claude"):
		m.Provider = "claude"
	default:
		m.Provider = "chatgpt"
	}
	if m.Provider != "chatgpt" {
		// 分组只定义 ChatGPT 账号范围，插件没有该分组的授权映射。
		if cat.group != nil || cat.external || cat.workspace != "" {
			return m.unavailable("model_not_allowed")
		}
		if m.Provider != "grok" && m.Provider != "gemini" {
			return m.unavailable("unsupported_channel")
		}
		if m.Provider == "gemini" && !isGeminiChatModel(model) || model == "grok-2-image" || strings.HasPrefix(model, "grok-imagine-image") {
			return m.unavailable("wrong_modality")
		}
		if cat.reg == nil {
			return m.unavailable("unsupported_channel")
		}
		p, ok := cat.reg.Get(m.Provider)
		if !ok {
			return m.unavailable("unsupported_channel")
		}
		var reason string
		switch p := p.(type) {
		case *provider.GrokProvider:
			m.actual, reason = p.ChatModelState(m.actual)
			m.Alias = m.actual != id
		case *provider.GeminiProvider:
			reason = p.ChatModelState(m.actual)
		default:
			return m.unavailable("unsupported_channel")
		}
		if reason != "" {
			return m.unavailable(reason)
		}
		return m
	}
	if model != "auto" && !looksLikeTextModel(model) {
		return m.unavailable("wrong_modality")
	}
	if id == "auto" && !m.Alias {
		m.DisplayName = "自动（ChatGPT）"
	}
	if cat.external {
		m.Capabilities.Images = true
		m.Capabilities.Tools = cat.cfg != nil && cat.cfg.ToolCallingEnabled
		m.Availability, m.Reason = "unknown", "permission_unknown"
		return m
	}
	if forExecution {
		m.eligible = make(map[string]bool)
	}
	candidates, known := cat.byModel[m.actual]
	if !known {
		candidates = cat.candidates
	}
	cooling, needLogin, available := false, false, false
	for _, a := range candidates {
		if login && !a.Login {
			needLogin = true
			continue
		}
		if a.Cooling {
			cooling = true
			continue
		}
		available = true
		if forExecution {
			m.eligible[a.ID] = true
		}
		m.Capabilities.Images = m.Capabilities.Images || a.Login
		if !forExecution && a.Login {
			break
		}
	}
	m.Capabilities.Tools = m.Capabilities.Images && cat.cfg != nil && cat.cfg.ToolCallingEnabled
	if !available {
		if cooling {
			return m.unavailable("cooldown")
		}
		if needLogin {
			return m.unavailable("login_required")
		}
		return m.unavailable("no_account")
	}
	// 目录缺项不能证明无权调用，允许显式指定及旧客户端继续使用自定义模型。
	if !known && model != "auto" {
		m.Availability, m.Reason = "unknown", "permission_unknown"
	}
	return m
}

func (m chatModel) validate(req officialtypes.APIRequest, input int) string {
	if m.Availability == "unavailable" {
		return m.Reason
	}
	if original_requestHasFiles(req) && !m.Capabilities.Images {
		return "images_unsupported"
	}
	tools := len(req.Tools) > 0 && !req.ToolChoice.IsForcedNone()
	if tools && !m.Capabilities.Tools {
		return "tools_unsupported"
	}
	if limit := m.Capabilities.ContextTokens; limit > 0 {
		if tools {
			input += util.CountToken(toolcall.BuildInstructions(req.Tools, req.ToolChoice))
		}
		reserve := req.MaxCompletionTokens
		if reserve == nil {
			reserve = req.MaxTokens
		}
		if input > limit || reserve != nil && *reserve > limit-input {
			return "context_exceeded"
		}
	}
	return ""
}

func chatReason(code string) (int, string) {
	switch code {
	case "model_not_allowed":
		return http.StatusForbidden, "当前授权范围不允许使用该模型，请选择目录内的模型或联系管理员。"
	case "wrong_modality", "unsupported_channel", "unsupported_model":
		return http.StatusBadRequest, "主对话暂不支持该模型，请选择已接入的对话模型。"
	case "cooldown", "model_cooldown", "rate_limited":
		return http.StatusTooManyRequests, "该模型当前限流，请稍后重试或手动选择其他模型。"
	case "login_required":
		return http.StatusForbidden, "所选模型当前无法处理附件或工具，请移除附件、工具或更换可用模型。"
	case "images_unsupported":
		return http.StatusBadRequest, "当前对话渠道不支持图片或附件，请移除附件或选择支持图片的模型。"
	case "tools_unsupported":
		return http.StatusBadRequest, "当前对话渠道不支持工具，请关闭工具或选择支持工具的模型。"
	case "context_exceeded":
		return http.StatusBadRequest, "超出上下文预算，请缩短历史消息或减少预留输出。"
	case "permission_unknown":
		return http.StatusBadRequest, "自动路由无法确认模型权限，请手动选择模型或检查授权范围。"
	case "no_account":
		return http.StatusServiceUnavailable, "当前没有可用候选，请稍后重试或手动选择其他模型。"
	case "first_token_timeout":
		return http.StatusGatewayTimeout, "等待首个响应超时，请稍后重试。"
	case "canceled":
		return 499, "请求已取消。"
	default:
		return http.StatusBadGateway, "上游响应失败或中断，请检查已有内容后决定是否重试。"
	}
}
