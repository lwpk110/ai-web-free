package handler

import (
	"errors"
	"net/http"
	"strings"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/authresolver"
	"ai-web-free/internal/chatgpt"
	"ai-web-free/internal/config"
	"ai-web-free/internal/provider"
	officialtypes "ai-web-free/typings/official"

	"github.com/gin-gonic/gin"
)

type ModelsHandler struct {
	accountPool *accounts.Pool
	cfg         *config.Config
	registry    *provider.Registry
}

func NewModelsHandler(pool *accounts.Pool, cfg *config.Config) *ModelsHandler {
	return &ModelsHandler{accountPool: pool, cfg: cfg}
}

// SetRegistry 注入多供应商插件注册中心，以便 /v1/models 聚合已启用插件模型目录。
func (h *ModelsHandler) SetRegistry(reg *provider.Registry) {
	h.registry = reg
}

func buildOpenAIModelsResponse(slugs []string) (officialtypes.ModelsResponse, []string) {
	result := officialtypes.ModelsResponse{Object: "list", Data: make([]officialtypes.Model, 0, len(slugs))}
	seen := make(map[string]bool, len(slugs))
	upstream := make([]string, 0, len(slugs))
	for _, raw := range slugs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		upstream = append(upstream, id)
		result.Data = append(result.Data, officialtypes.Model{
			ID: id, Object: "model", OwnedBy: "openai",
			// 网页接口未提供创建时间，使用 0 表示未知。
			Created: 0,
		})
	}
	return result, upstream
}

// ListChatCatalog 返回主对话工作台使用的实时模型能力目录（聚合号池与已启用插件状态）。
func (h *ModelsHandler) ListChatCatalog(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": newChatCatalog(c, h.accountPool, h.cfg, h.registry).list()})
}

// ListModels 将 ChatGPT 网页模型 slug 映射为 OpenAI 模型 ID。
func (h *ModelsHandler) ListModels(c *gin.Context) {
	if c.Query("chat_catalog") == "1" {
		h.ListChatCatalog(c)
		return
	}
	if cached, ok := gatewayModelsResponse(c, h.accountPool); ok {
		c.JSON(http.StatusOK, cached)
		return
	}
	account, status, err := h.resolveAccount(c)
	if err != nil {
		if provModels := h.mergeRegisteredProviderModels(nil); len(provModels) > 0 {
			result, _ := buildOpenAIModelsResponse(provModels)
			c.JSON(http.StatusOK, filterModelsForGateway(c, result))
			return
		}
		respondError(c, status, err)
		return
	}

	useCache := c.Query("use_cache") == "true" || c.Query("use_cache") == "1"

	// 工作区覆盖仅作用于本次请求，不修改池内共享账号。
	requestAccount := *account
	hasTeamOverride := false
	if parts := strings.SplitN(c.GetHeader("Authorization"), ",", 2); len(parts) == 2 {
		requestAccount.TeamUserID = strings.TrimSpace(parts[1])
		hasTeamOverride = true
	}
	for _, header := range []string{"ChatGPT-Account-ID", "Team-Account-ID", "X-ChatGPT-Account-ID"} {
		if value := strings.TrimSpace(c.GetHeader(header)); value != "" {
			requestAccount.TeamUserID = value
			hasTeamOverride = true
			break
		}
	}

	if useCache && !account.IsTemporary && !hasTeamOverride && h.accountPool != nil {
		if cached, _ := h.accountPool.CachedModels(); len(cached) > 0 {
			result, _ := buildOpenAIModelsResponse(h.mergeRegisteredProviderModels(cached))
			c.JSON(http.StatusOK, filterModelsForGateway(c, result))
			return
		}
	}

	models, status, err := chatgpt.ListModels(account.Client, &requestAccount)
	if err != nil {
		if status == http.StatusUnauthorized {
			h.accountPool.ReportFailure(account)
		}
		if provModels := h.mergeRegisteredProviderModels(nil); len(provModels) > 0 {
			result, _ := buildOpenAIModelsResponse(provModels)
			c.JSON(http.StatusOK, filterModelsForGateway(c, result))
			return
		}
		respondError(c, status, err)
		return
	}

	rawSlugs := make([]string, 0, len(models))
	for _, model := range models {
		rawSlugs = append(rawSlugs, model.Slug)
	}
	// 仅将 ChatGPT 自身上游模型记入 ChatGPT 账号/供应商缓存，避免混入其他插件模型
	_, chatgptSlugs := buildOpenAIModelsResponse(rawSlugs)
	result, _ := buildOpenAIModelsResponse(h.mergeRegisteredProviderModels(rawSlugs))
	if h.accountPool != nil && !account.IsTemporary && !hasTeamOverride && len(chatgptSlugs) > 0 {
		h.accountPool.RecordAccountModels(account.ID, chatgptSlugs)
	}
	c.JSON(http.StatusOK, filterModelsForGateway(c, result))
}

func (h *ModelsHandler) mergeRegisteredProviderModels(base []string) []string {
	out := make([]string, 0, len(base)+20)
	out = append(out, base...)
	if h.registry == nil {
		return out
	}
	for _, desc := range h.registry.ListDescriptors() {
		if desc.Status != "enabled" {
			continue
		}
		p, ok := h.registry.Get(desc.ID)
		if !ok || p == nil {
			continue
		}
		cat, ok := p.(provider.ModelCatalogProvider)
		if !ok {
			continue
		}
		if p.Stats().Active <= 0 {
			continue
		}
		out = append(out, cat.CachedModels()...)
	}
	return out
}

func (h *ModelsHandler) resolveAccount(c *gin.Context) (*accounts.Account, int, error) {
	if acct, st, err, ok := acquireForGateway(c, h.accountPool, true, "", nil); ok {
		return acct, st, err
	}
	resolver := authresolver.AccessTokenResolver{CustomerKey: h.cfg.Authorization}
	token, _, err := resolver.ResolveAccessToken(c)
	if err != nil {
		return nil, http.StatusUnauthorized, err
	}
	if strings.HasPrefix(token, "eyJ") {
		if !h.cfg.EnableExternalToken {
			return nil, http.StatusUnauthorized, errors.New("external access token disabled (set ENABLE_EXTERNAL_TOKEN=true)")
		}
		proxyURL := h.cfg.ProxyURL
		if proxyURL == "" {
			proxyURL = h.cfg.HTTPProxy
		}
		return h.accountPool.GetOrCreateTempAccount(token, c.GetHeader("User-Agent"), proxyURL), http.StatusOK, nil
	}
	if token != "" {
		return resolveAccount(c, h.accountPool, h.cfg, true)
	}
	// /backend-api/models 需要登录态，匿名 UUID 不参与模型查询。
	for _, kind := range []accounts.AccountType{accounts.TypeFree, accounts.TypePUID} {
		if account, err := h.accountPool.Acquire(kind); err == nil {
			return account, http.StatusOK, nil
		}
	}
	return nil, http.StatusUnauthorized, ErrNoAvailable
}
