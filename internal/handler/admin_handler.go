package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/chatgpt"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/opslog"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
	"ai-web-free/internal/storage"
	"ai-web-free/middlewares"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type AdminHandler struct {
	registry              *provider.Registry
	proxyPool             *proxy.Pool
	cfg                   *config.Config
	runtime               *GatewayRuntime
	videoHandler          *VideoHandler
	assetVault            *AssetVaultHandler
	dramaHandler          *DramaHandler
	startedAt             time.Time
	bulkTaskMu            sync.Mutex
	currentBulkTask       *BulkActionTask
	bulkCancelCh          chan struct{}
	clashMu               sync.RWMutex
	lastClashSync         *proxy.ClashSyncResult
	modelsProbeMu         sync.Mutex
	lastModelsProbeFailAt time.Time
	lastModelsProbeErr    string
	mihomoLauncher        *proxy.MihomoLauncher
}

func NewAdminHandler(reg *provider.Registry, proxyPool *proxy.Pool, cfg *config.Config) *AdminHandler {
	selectionFile := ""
	runtimeDir := ""
	if cfg != nil && cfg.DataRoot != "" {
		selectionFile = filepath.Join(cfg.DataRoot, "data", "mihomo-selection")
		runtimeDir = filepath.Join(cfg.DataRoot, "data", "mihomo-runtime")
	}
	return &AdminHandler{
		registry:       reg,
		proxyPool:      proxyPool,
		cfg:            cfg,
		startedAt:      time.Now(),
		mihomoLauncher: proxy.NewMihomoLauncher().WithSelectionFile(selectionFile).WithRuntimeDir(runtimeDir),
	}
}

type museVideoResolverTarget interface {
	SetStorageEngine(storage.StorageEngine)
	SetVideoTaskLookup(func() []provider.MuseVideoTaskHint)
	SetVaultAssetReader(provider.MuseVaultAssetReader)
}

func (h *AdminHandler) syncMuseVideoResolver() {
	if h == nil || h.registry == nil {
		return
	}
	p, ok := h.registry.Get("meta_muse")
	if !ok || p == nil {
		return
	}
	target, ok := p.(museVideoResolverTarget)
	if !ok || target == nil {
		return
	}
	if h.runtime != nil && h.runtime.StorageEngine != nil {
		target.SetStorageEngine(h.runtime.StorageEngine)
	} else if h.videoHandler != nil && h.videoHandler.storageEngine != nil {
		target.SetStorageEngine(h.videoHandler.storageEngine)
	}
	if h.videoHandler != nil {
		target.SetVideoTaskLookup(h.videoHandler.LookupMuseVideoHints)
	}
	if h.assetVault != nil {
		target.SetVaultAssetReader(h.assetVault.ReadAssetPayloadForMuse)
	}
}

// SetRuntime 注入运维句柄所需的号池、队列与审计运行态。
func (h *AdminHandler) SetRuntime(rt *GatewayRuntime) {
	h.runtime = rt
	h.syncMuseVideoResolver()
}

// SetVideoHandler 注入视频处理器，以便 Muse Chat 确认成片后自动登记到视频库。
func (h *AdminHandler) SetVideoHandler(vh *VideoHandler) {
	h.videoHandler = vh
	h.syncMuseVideoResolver()
}

// SetAssetVaultHandler 注入资产库处理器，以便 Muse 跨账号按需懒同步读取资产。
func (h *AdminHandler) SetAssetVaultHandler(av *AssetVaultHandler) {
	h.assetVault = av
	h.syncMuseVideoResolver()
}

// SetDramaHandler 注入短剧处理器，以便 Muse Chat 确认成片后可选直接回写分镜视频节点。
func (h *AdminHandler) SetDramaHandler(dh *DramaHandler) {
	h.dramaHandler = dh
}

func (h *AdminHandler) accountPool() *accounts.Pool {
	if h.runtime != nil {
		return h.runtime.AccountPool
	}
	return nil
}

func (h *AdminHandler) auditLog() *audit.RingBuffer {
	if h.runtime != nil {
		return h.runtime.AuditLog
	}
	return nil
}

func (h *AdminHandler) opsLog() *opslog.Buffer {
	if h.runtime != nil && h.runtime.OpsLog != nil {
		return h.runtime.OpsLog
	}
	return opslog.Global()
}

func (h *AdminHandler) kamiWorker() *provider.KamiRenewWorker {
	if h.runtime != nil && h.runtime.KamiWorker != nil {
		return h.runtime.KamiWorker
	}
	if h.registry != nil {
		if p, ok := h.registry.Get("chatgpt"); ok {
			if cg, ok := p.(*provider.ChatGPTProvider); ok {
				return cg.KamiWorker()
			}
		}
	}
	return nil
}

func (h *AdminHandler) providerAsChatGPT(providerID string) *provider.ChatGPTProvider {
	if h.registry == nil {
		return nil
	}
	if p, ok := h.registry.Get(providerID); ok {
		if cg, ok := p.(*provider.ChatGPTProvider); ok {
			return cg
		}
	}
	return nil
}

func (h *AdminHandler) chatgptProvider() *provider.ChatGPTProvider {
	return h.providerAsChatGPT("chatgpt")
}

func (h *AdminHandler) boundProxyCounts() map[string]int {
	totals, _ := h.boundProxyCountsAcrossProviders()
	return totals
}

// buildProxySummary 汇总代理节点分布：active/cooling/disabled 为调度口径（保持既有契约），
// healthy/unchecked/failed 为测活健康口径（仅统计已启用且未熔断的节点），避免把未检测或测活失败的节点混算为「在线可用」。
func buildProxySummary(nodes []proxy.NodeStatus) gin.H {
	active := 0
	cooling := 0
	disabled := 0
	healthy := 0
	unchecked := 0
	failed := 0
	for _, n := range nodes {
		switch n.Status {
		case "cooling":
			cooling++
		case "disabled":
			disabled++
		default:
			active++
		}
		switch n.DisplayState() {
		case "healthy":
			healthy++
		case "unchecked":
			unchecked++
		case "failed":
			failed++
		}
	}
	return gin.H{
		"total":     len(nodes),
		"active":    active,
		"cooling":   cooling,
		"disabled":  disabled,
		"healthy":   healthy,
		"unchecked": unchecked,
		"failed":    failed,
	}
}

// Overview 返回网关全局总览、代理池健康摘要、卡密队列状态及供应商插件统计。
func (h *AdminHandler) Overview(c *gin.Context) {
	descriptors := h.registry.ListEnrichedDescriptors()
	providerSummaries := make([]gin.H, 0, len(descriptors))
	for _, desc := range descriptors {
		var stats interface{}
		if desc.Stats != nil {
			stats = *desc.Stats
		} else if p, ok := h.registry.Get(desc.ID); ok && p != nil {
			stats = p.Stats()
		}
		providerSummaries = append(providerSummaries, gin.H{
			"descriptor": desc,
			"stats":      stats,
		})
	}

	var proxies []string
	var proxyNodes []proxy.NodeStatus
	if h.proxyPool != nil {
		proxies = h.proxyPool.List()
		proxyNodes = h.proxyPool.Snapshots(h.boundProxyCounts())
	} else {
		proxies = []string{}
		proxyNodes = []proxy.NodeStatus{}
	}

	kamiStats := provider.KamiWorkerStats{}
	if kw := h.kamiWorker(); kw != nil {
		kamiStats = kw.Stats()
	}
	var activeLoginTask *provider.KamiLoginTask
	var activeProbeTask *provider.ProbeTask
	if cg := h.chatgptProvider(); cg != nil {
		activeLoginTask = cg.ActiveKamiLoginTask()
		activeProbeTask = cg.ActiveProbeTask()
	}
	_, auditSummary := h.auditLog().Query("all", "", 1)
	serverStatus := h.BuildServerStatus()

	c.JSON(http.StatusOK, gin.H{
		"service":                "ai-web-free",
		"version":                "2.6.0",
		"uptime_seconds":         int64(time.Since(h.startedAt).Seconds()),
		"started_at":             h.startedAt.Format(time.RFC3339),
		"auth_enabled":           h.cfg != nil && h.cfg.Authorization != "",
		"admin_auth_required":    h.cfg != nil && h.cfg.AdminToken != "",
		"external_token_enabled": h.cfg != nil && h.cfg.EnableExternalToken,
		"stream_mode":            h.cfg != nil && h.cfg.StreamMode,
		"proxies_count":          len(proxies),
		"proxies":                proxies,
		"proxies_summary":        buildProxySummary(proxyNodes),
		"kami_worker":            kamiStats,
		"login_task":             activeLoginTask,
		"probe_task":             activeProbeTask,
		"bulk_task":              h.ActiveBulkActionTask(),
		"audit_summary":          auditSummary,
		"server_health":          serverStatus.Summary,
		"providers":              providerSummaries,
	})
}

// ListProviders 返回所有已注册供应商插件（附带实时账号池统计与能力可用状态）
func (h *AdminHandler) ListProviders(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"providers": h.registry.ListEnrichedDescriptors(),
	})
}

// ListChannels 返回号池数据库持久化记录的多模态渠道清单: GET /admin/api/v1/providers/channels
func (h *AdminHandler) ListChannels(c *gin.Context) {
	gormDB := db.GetDB()
	if gormDB == nil {
		c.JSON(http.StatusOK, gin.H{"channels": []interface{}{}, "total": 0})
		return
	}
	var channels []db.ProviderChannelRecord
	_ = gormDB.Order("created_at asc").Find(&channels).Error
	c.JSON(http.StatusOK, gin.H{
		"channels": channels,
		"total":    len(channels),
	})
}

// ProviderStats 返回指定供应商号池统计
func (h *AdminHandler) ProviderStats(c *gin.Context) {
	providerID := c.Param("provider")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"provider":   providerID,
		"descriptor": provider.EnrichDescriptor(p),
		"stats":      p.Stats(),
	})
}

// ListAccounts 返回指定供应商的账号池快照列表
func (h *AdminHandler) ListAccounts(c *gin.Context) {
	providerID := c.Param("provider")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	typeFilter := c.Query("type")
	statusFilter := c.Query("status")
	search := c.Query("q")

	var bulkTask *BulkActionTask
	if bt := h.ActiveBulkActionTask(); bt != nil && (bt.Provider == "" || strings.EqualFold(bt.Provider, providerID)) {
		bulkTask = bt
	}

	list := p.ListAccounts(typeFilter, statusFilter, search)
	resp := gin.H{
		"provider":  providerID,
		"stats":     p.Stats(),
		"accounts":  list,
		"bulk_task": bulkTask,
	}
	if cg := h.providerAsChatGPT(providerID); cg != nil {
		resp["login_task"] = cg.ActiveKamiLoginTask()
		resp["probe_task"] = cg.ActiveProbeTask()
		if kw := cg.KamiWorker(); kw != nil {
			resp["kami_worker"] = kw.Stats()
		} else if kw := h.kamiWorker(); kw != nil {
			resp["kami_worker"] = kw.Stats()
		}
	} else if runner, ok := p.(interface {
		ActiveKamiLoginTask() *provider.KamiLoginTask
	}); ok {
		resp["login_task"] = runner.ActiveKamiLoginTask()
	}
	c.JSON(http.StatusOK, resp)
}

// BulkUpdateAccountProxy applies fixed or region-distributed proxy bindings to a selected account set.
func (h *AdminHandler) BulkUpdateAccountProxy(c *gin.Context) {
	providerID := strings.ToLower(strings.TrimSpace(c.Param("provider")))
	providerPlugin, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	var body struct {
		AccountIDs []string `json:"account_ids"`
		ProxyURL   string   `json:"proxy_url"`
		Mode       string   `json:"mode"`       // "fixed" (default) | "distribute" | "random_multiport"
		Regions    []string `json:"regions"`    // distribute / random_multiport 模式按地区过滤
		ProxyURLs  []string `json:"proxy_urls"` // distribute / random_multiport 模式按指定候选列表过滤
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}
	ids := make([]string, 0, len(body.AccountIDs))
	seen := make(map[string]struct{}, len(body.AccountIDs))
	for _, id := range body.AccountIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 || len(ids) > 500 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请选择 1 到 500 个账号"}})
		return
	}

	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	switch mode {
	case "":
		mode = "fixed"
	case "random":
		mode = "random_multiport"
	}

	// 构造每个账号的目标代理映射
	type assignedTarget struct {
		URL      string
		NodeName string
		Region   string
	}
	targetByAccount := make(map[string]assignedTarget, len(ids))

	if mode == "distribute" {
		candidates := h.pickDistributedProxyCandidates(body.Regions, body.ProxyURLs)
		if len(candidates) == 0 {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"message": "所选地区或条件下没有可用的健康代理节点，请检查地区筛选或先解除熔断"}})
			return
		}
		for i, id := range ids {
			cand := candidates[i%len(candidates)]
			targetByAccount[id] = assignedTarget{
				URL:      cand.URL,
				NodeName: cand.NodeName,
				Region:   cand.Region,
			}
		}
	} else if mode == "random_multiport" {
		candidates := h.pickRandomMultiportCandidates(body.Regions, body.ProxyURLs)
		if len(candidates) == 0 && ResolveMultiportEnabled(db.GetDB(), h.cfg, h.activeProfileName()) {
			h.syncActivePoolFromDB(h.activeProfileName())
			candidates = h.pickRandomMultiportCandidates(body.Regions, body.ProxyURLs)
		}
		if len(candidates) == 0 {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"message": "当前没有可用的 Mihomo 多端代理节点，请先启用多端代理、同步节点或调整地区筛选"}})
			return
		}
		assigned := assignRandomMultiportNodes(ids, candidates)
		for _, id := range ids {
			cand := assigned[id]
			targetByAccount[id] = assignedTarget{
				URL:      cand.URL,
				NodeName: cand.NodeName,
				Region:   cand.Region,
			}
		}
	} else {
		proxyURL := strings.TrimSpace(body.ProxyURL)
		if proxyURL == "" && h.proxyPool != nil && len(h.proxyPool.List()) > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "当前代理池已有节点，请选择一个健康代理用于账号登录"}})
			return
		}
		var chosenMeta assignedTarget
		chosenMeta.URL = proxyURL
		if proxyURL != "" {
			if h.proxyPool == nil || !h.proxyPool.Contains(proxyURL) {
				if ResolveMultiportEnabled(db.GetDB(), h.cfg, h.activeProfileName()) {
					h.syncActivePoolFromDB(h.activeProfileName())
				}
			}
			if h.proxyPool == nil || !h.proxyPool.Contains(proxyURL) {
				c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "所选代理不在当前代理池中，请刷新代理列表"}})
				return
			}
			if !h.proxyPool.IsUsableForAdmin(proxyURL) {
				c.JSON(http.StatusConflict, gin.H{"error": gin.H{"message": "所选代理当前处于熔断冷却中，请先解除熔断或选择健康节点"}})
				return
			}
			if snap, ok := h.proxyPool.SnapshotOf(proxyURL, 0, nil); ok {
				chosenMeta.NodeName = snap.NodeName
				chosenMeta.Region = snap.Region
			}
		}
		for _, id := range ids {
			targetByAccount[id] = chosenMeta
		}
	}

	type bulkProxyUpdater interface {
		BulkUpdateAccountProxy(accountIDs []string, proxyURL string) (int, error)
	}

	type accountProxyResult struct {
		ID       string `json:"id"`
		Email    string `json:"email"`
		ProxyURL string `json:"proxy_url,omitempty"`
		NodeName string `json:"node_name,omitempty"`
		Region   string `json:"region,omitempty"`
		OK       bool   `json:"ok"`
		Error    string `json:"error,omitempty"`
	}

	if updater, ok := providerPlugin.(bulkProxyUpdater); ok {
		results := make([]accountProxyResult, 0, len(ids))
		updated := 0
		if mode == "fixed" {
			target := targetByAccount[ids[0]]
			upCount, err := updater.BulkUpdateAccountProxy(ids, target.URL)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "更新代理失败: " + err.Error()}})
				return
			}
			updated = upCount
			for _, id := range ids {
				results = append(results, accountProxyResult{
					ID:       id,
					ProxyURL: target.URL,
					NodeName: target.NodeName,
					Region:   target.Region,
					OK:       true,
				})
			}
		} else {
			for _, id := range ids {
				target := targetByAccount[id]
				upCount, err := updater.BulkUpdateAccountProxy([]string{id}, target.URL)
				if err != nil {
					results = append(results, accountProxyResult{ID: id, ProxyURL: target.URL, Error: err.Error()})
					continue
				}
				updated += upCount
				results = append(results, accountProxyResult{
					ID:       id,
					ProxyURL: target.URL,
					NodeName: target.NodeName,
					Region:   target.Region,
					OK:       upCount > 0,
				})
			}
		}
		usedProxies := make(map[string]struct{})
		for _, r := range results {
			if r.OK && r.ProxyURL != "" {
				usedProxies[r.ProxyURL] = struct{}{}
			}
		}
		c.JSON(http.StatusOK, gin.H{
			"provider": providerID,
			"mode":     mode,
			"result": gin.H{
				"total":               len(ids),
				"updated":             updated,
				"failed":              len(ids) - updated,
				"unique_proxies_used": len(usedProxies),
				"results":             results,
			},
			"stats": providerPlugin.Stats(),
		})
		return
	}

	if providerID != "chatgpt" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": fmt.Sprintf("供应商 %s 暂不支持代理绑定", providerID)}})
		return
	}

	pool := h.accountPool()
	if pool == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"message": "号池运行时未初始化"}})
		return
	}

	curProfile := h.activeProfileName()
	results := make([]accountProxyResult, 0, len(ids))
	updated := 0
	for _, id := range ids {
		target := targetByAccount[id]
		acct := pool.GetByID(id)
		if acct == nil {
			results = append(results, accountProxyResult{ID: id, Error: "账号不存在"})
			continue
		}
		result := accountProxyResult{
			ID:       acct.ID,
			Email:    acct.Email,
			ProxyURL: target.URL,
			NodeName: target.NodeName,
			Region:   target.Region,
		}
		if err := pool.RebindAccountProxy(acct, target.URL); err != nil {
			result.Error = "重建账号客户端失败: " + err.Error()
			log.Printf("[account-proxy] failed account=%s error=%v", acct.Email, err)
			if auditLog := h.auditLog(); auditLog != nil {
				auditLog.RecordEvent("/admin/api/v1/providers/"+providerID+"/accounts/bulk-proxy", acct.Email, "", "account_proxy_update_failed", result.Error)
			}
		} else {
			result.OK = true
			updated++
			_ = accounts.SaveAccountToDB(db.GetDB(), acct)
			stickyKey := accountStickyKey(acct)
			_ = db.SaveAccountProfileProxyWithMeta(db.GetDB(), curProfile, stickyKey, target.URL, target.NodeName)
			log.Printf("[account-proxy] updated account=%s profile=%s proxy_bound=%t mode=%s", acct.Email, curProfile, target.URL != "", mode)
			if auditLog := h.auditLog(); auditLog != nil {
				note := "account_proxy_set_direct"
				if target.URL != "" {
					note = "account_proxy_set_bound"
				}
				auditLog.RecordEvent("/admin/api/v1/providers/"+providerID+"/accounts/bulk-proxy", acct.Email, target.URL, note, target.NodeName)
			}
		}
		results = append(results, result)
	}
	usedProxies := make(map[string]struct{})
	for _, r := range results {
		if r.OK && r.ProxyURL != "" {
			usedProxies[r.ProxyURL] = struct{}{}
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"provider": providerID,
		"mode":     mode,
		"result": gin.H{
			"total":               len(ids),
			"updated":             updated,
			"failed":              len(ids) - updated,
			"unique_proxies_used": len(usedProxies),
			"results":             results,
		},
		"stats": providerPlugin.Stats(),
	})
}

// BulkAccountAction 对选中的账号集合批量执行运维操作（如 delete / disable / enable / probe / standby 等）
func (h *AdminHandler) BulkAccountAction(c *gin.Context) {
	providerID := strings.ToLower(strings.TrimSpace(c.Param("provider")))
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}

	var body struct {
		AccountIDs []string `json:"account_ids"`
		Action     string   `json:"action"`
		Headless   *bool    `json:"headless"`
		Async      *bool    `json:"async"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}

	action := strings.ToLower(strings.TrimSpace(body.Action))
	if action == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "缺少 action 参数"}})
		return
	}

	ids := make([]string, 0, len(body.AccountIDs))
	seen := make(map[string]struct{}, len(body.AccountIDs))
	for _, rawID := range body.AccountIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}

	if len(ids) == 0 || len(ids) > 1000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请选择 1 到 1000 个账号"}})
		return
	}

	headless := false
	if body.Headless != nil {
		headless = *body.Headless
	}

	// 支持异步后台任务模式（async: true），避免页面等待卡死或离开页面丢失状态
	isAsync := false
	if body.Async != nil && *body.Async {
		isAsync = true
	}

	if isAsync {
		h.bulkTaskMu.Lock()
		if h.currentBulkTask != nil && h.currentBulkTask.Status == "running" {
			cp := cloneBulkActionTask(h.currentBulkTask)
			h.bulkTaskMu.Unlock()
			c.JSON(http.StatusConflict, gin.H{
				"error": gin.H{
					"message": "当前已有批量操作任务正在后台运行，请等待完成后再提交新任务",
					"task":    cp,
				},
			})
			return
		}

		nowStr := time.Now().Format(time.RFC3339)
		taskID := uuid.NewString()
		cancelCh := make(chan struct{})
		h.bulkCancelCh = cancelCh

		task := &BulkActionTask{
			ID:               taskID,
			Provider:         providerID,
			Action:           action,
			ActionLabel:      bulkActionLabel(action),
			Status:           "running",
			Total:            len(ids),
			QueuedAccountIDs: append([]string(nil), ids...),
			Results:          make([]BulkActionTaskItemResult, 0, len(ids)),
			CreatedAt:        nowStr,
			UpdatedAt:        nowStr,
		}
		h.currentBulkTask = task
		taskSnapshot := cloneBulkActionTask(task)
		h.bulkTaskMu.Unlock()

		go h.executeBulkActionAsync(task, providerID, action, ids, headless, p, cancelCh)

		c.JSON(http.StatusOK, gin.H{
			"provider": providerID,
			"action":   action,
			"task":     taskSnapshot,
			"stats":    p.Stats(),
		})
		return
	}

	type actionWithOpts interface {
		ExecuteAccountActionWithOpts(id, action string, headless bool) (map[string]interface{}, error)
	}

	type bulkItemResult struct {
		ID      string `json:"id"`
		OK      bool   `json:"ok"`
		Error   string `json:"error,omitempty"`
		Message string `json:"message,omitempty"`
	}

	results := make([]bulkItemResult, 0, len(ids))
	successCount := 0

	for _, id := range ids {
		var res map[string]interface{}
		var err error
		if runner, ok := p.(actionWithOpts); ok {
			res, err = runner.ExecuteAccountActionWithOpts(id, action, headless)
		} else {
			res, err = p.ExecuteAccountAction(id, action)
		}

		item := bulkItemResult{ID: id}
		if err != nil {
			item.OK = false
			item.Error = err.Error()
		} else {
			item.OK = true
			successCount++
			if msg, ok := res["message"].(string); ok && msg != "" {
				item.Message = msg
			}
		}
		results = append(results, item)
	}

	if auditLog := h.auditLog(); auditLog != nil {
		auditLog.RecordEvent(
			"/admin/api/v1/providers/"+providerID+"/accounts/bulk-action",
			"",
			"",
			fmt.Sprintf("bulk_%s", action),
			fmt.Sprintf("total=%d success=%d failed=%d", len(ids), successCount, len(ids)-successCount),
		)
	}

	syncTask := &BulkActionTask{
		ID:          uuid.NewString(),
		Provider:    providerID,
		Action:      action,
		ActionLabel: bulkActionLabel(action),
		Status:      "completed",
		Total:       len(ids),
		Completed:   len(ids),
		Success:     successCount,
		Failed:      len(ids) - successCount,
		Results:     make([]BulkActionTaskItemResult, 0, len(results)),
		CreatedAt:   time.Now().Format(time.RFC3339),
		UpdatedAt:   time.Now().Format(time.RFC3339),
	}
	for _, r := range results {
		syncTask.Results = append(syncTask.Results, BulkActionTaskItemResult{
			ID:      r.ID,
			OK:      r.OK,
			Error:   r.Error,
			Message: r.Message,
		})
	}
	h.bulkTaskMu.Lock()
	h.currentBulkTask = syncTask
	saveBulkTaskToDB(syncTask)
	h.bulkTaskMu.Unlock()

	c.JSON(http.StatusOK, gin.H{
		"provider": providerID,
		"action":   action,
		"task":     syncTask,
		"result": gin.H{
			"total":   len(ids),
			"success": successCount,
			"failed":  len(ids) - successCount,
			"results": results,
		},
		"stats": p.Stats(),
	})
}

// CleanBannedAccounts 一键彻底清理指定供应商下所有封禁账号及其关联持久化数据：
// POST /admin/api/v1/providers/:provider/accounts/clean-banned
func (h *AdminHandler) CleanBannedAccounts(c *gin.Context) {
	providerID := strings.ToLower(strings.TrimSpace(c.Param("provider")))
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商: " + providerID}})
		return
	}
	if p.Descriptor().Status != "enabled" {
		c.JSON(http.StatusNotImplemented, gin.H{"error": gin.H{"message": provider.ErrProviderNotImplemented.Error()}})
		return
	}

	var body struct {
		Confirm           bool  `json:"confirm"`
		ClearRestrictions *bool `json:"clear_restrictions"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "无效的请求参数"}})
		return
	}
	if !body.Confirm {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "清理封号数据属于不可逆操作，请传入 confirm: true 确认执行"}})
		return
	}
	clearRestrictions := true
	if body.ClearRestrictions != nil {
		clearRestrictions = *body.ClearRestrictions
	}

	var res provider.BannedDataPurgeResult
	if cleaner, ok := p.(provider.BannedDataCleaner); ok {
		var err error
		res, err = cleaner.PurgeBannedAccounts(clearRestrictions)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"message": "清理封号数据失败: " + err.Error()}})
			return
		}
	} else {
		res.Provider = providerID
		var idents []string
		for _, snap := range p.ListAccounts("", "banned", "") {
			idents = append(idents, snap.ID, snap.Email, snap.ChatGPTAccountID)
			if _, err := p.ExecuteAccountAction(snap.ID, "delete"); err == nil {
				res.RemovedMemory++
			}
		}
		dbRes, err := db.PurgeBannedPoolData(db.GetDB(), providerID, idents, clearRestrictions)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"message": "清理封号数据失败: " + err.Error()}})
			return
		}
		res.PoolRecordsDeleted = dbRes.PoolRecordsDeleted
		res.RestrictionsDeleted = dbRes.RestrictionsDeleted
		res.ProfileProxiesDeleted = dbRes.ProfileProxiesDeleted
		res.RuntimeStatesDeleted = dbRes.RuntimeStatesDeleted
	}

	summary := fmt.Sprintf(
		"已清理 %s 封禁账号：内存移除 %d 个，数据库账号 %d 条，代理绑定 %d 条，运行态 %d 条，黑名单记录 %d 条",
		providerID, res.RemovedMemory, res.PoolRecordsDeleted, res.ProfileProxiesDeleted, res.RuntimeStatesDeleted, res.RestrictionsDeleted,
	)
	if auditLog := h.auditLog(); auditLog != nil {
		auditLog.RecordEvent(
			"/admin/api/v1/providers/"+providerID+"/accounts/clean-banned",
			"",
			"",
			"clean_banned",
			summary,
		)
	}

	c.JSON(http.StatusOK, gin.H{
		"ok":       true,
		"provider": providerID,
		"result":   res,
		"summary":  summary,
		"stats":    p.Stats(),
	})
}

// ImportAccounts 批量导入账号凭据
func (h *AdminHandler) ImportAccounts(c *gin.Context) {
	providerID := c.Param("provider")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	var req provider.ImportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}
	res, err := p.ImportCredentials(req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}, "result": res})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"provider": providerID,
		"result":   res,
		"stats":    p.Stats(),
	})
}

// AccountLoginHelper 按显式管理请求返回单个账号的手动登录辅助凭据（邮箱、密码、实时 6 位 TOTP 码）。
func (h *AdminHandler) AccountLoginHelper(c *gin.Context) {
	providerID := strings.ToLower(strings.TrimSpace(c.Param("provider")))
	accountID := strings.TrimSpace(c.Param("id"))
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	type loginHelperProvider interface {
		GetLoginHelper(id string) (map[string]interface{}, error)
	}
	helperProvider, ok := p.(loginHelperProvider)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": fmt.Sprintf("供应商 %s 暂不支持登录辅助凭据读取", providerID)}})
		return
	}
	res, err := helperProvider.GetLoginHelper(accountID)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "不存在") {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	res["provider"] = providerID
	if al := h.auditLog(); al != nil {
		email, _ := res["email"].(string)
		al.RecordEvent("/admin/api/v1/providers/"+providerID+"/accounts/"+accountID+"/login-helper", email, "", "login_helper_accessed", "")
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, res)
}

// AccountAction 对单个账号执行操作（probe / refresh / login / relogin / enable / disable / delete）
func (h *AdminHandler) AccountAction(c *gin.Context) {
	providerID := c.Param("provider")
	accountID := c.Param("id")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	var body struct {
		Action      string `json:"action"`
		Headless    *bool  `json:"headless"`
		UseProxy    *bool  `json:"use_proxy"`
		SkipProxy   bool   `json:"skip_proxy"`
		UserDataDir string `json:"user_data_dir"`
		Cookie      string `json:"cookie"`
		Password    string `json:"password"`
		Remark      string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Action == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "缺少 action 参数"}})
		return
	}
	headless := false
	if body.Headless != nil {
		headless = *body.Headless
	}
	var useProxy *bool
	if body.UseProxy != nil {
		useProxy = body.UseProxy
	} else if body.SkipProxy {
		v := false
		useProxy = &v
	}
	type actionWithLoginOpts interface {
		ExecuteAccountActionWithLoginOpts(id, action string, headless bool, useProxy *bool, userDataDir string) (map[string]interface{}, error)
	}
	type actionWithOpts interface {
		ExecuteAccountActionWithOpts(id, action string, headless bool) (map[string]interface{}, error)
	}
	type cookieUpdater interface {
		UpdateAccountCookie(id, cookie string) (map[string]interface{}, error)
	}
	type passwordUpdater interface {
		UpdateAccountPassword(id, password string) (map[string]interface{}, error)
	}
	var result map[string]interface{}
	var err error
	if body.Action == "update_cookie" {
		if updater, ok := p.(cookieUpdater); ok {
			result, err = updater.UpdateAccountCookie(accountID, body.Cookie)
		} else {
			err = fmt.Errorf("供应商 %s 不支持在线编辑 Cookie", providerID)
		}
	} else if body.Action == "update_password" {
		if updater, ok := p.(passwordUpdater); ok {
			result, err = updater.UpdateAccountPassword(accountID, body.Password)
		} else {
			err = fmt.Errorf("供应商 %s 不支持在线修改登录密码", providerID)
		}
	} else if body.Action == "update_remark" {
		if updater, ok := p.(provider.RemarkUpdater); ok {
			result, err = updater.UpdateAccountRemark(accountID, body.Remark)
		} else {
			err = fmt.Errorf("供应商 %s 不支持编辑账号备注", providerID)
		}
	} else if runner, ok := p.(actionWithLoginOpts); ok {
		result, err = runner.ExecuteAccountActionWithLoginOpts(accountID, body.Action, headless, useProxy, body.UserDataDir)
	} else if runner, ok := p.(actionWithOpts); ok {
		result, err = runner.ExecuteAccountActionWithOpts(accountID, body.Action, headless)
	} else {
		result, err = p.ExecuteAccountAction(accountID, body.Action)
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"provider": providerID,
		"result":   result,
		"stats":    p.Stats(),
	})
}

// LoginKamiAccounts 批量对池内待激活/过期的卡密账号执行浏览器登录提取 Token
func (h *AdminHandler) LoginKamiAccounts(c *gin.Context) {
	providerID := c.Param("provider")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	type kamiLoginTaskRunner interface {
		StartKamiLoginBatch(ids []string, headless bool) (provider.KamiLoginTask, error)
		StartKamiPendingLogin(force, headless bool) (provider.KamiLoginTask, error)
		KamiLoginTaskSnapshot(id string) (provider.KamiLoginTask, bool)
	}
	runner, ok := p.(kamiLoginTaskRunner)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "该供应商插件不支持卡密浏览器登录"}})
		return
	}
	var body struct {
		Headless    *bool    `json:"headless"`
		Force       bool     `json:"force"`
		AccountIDs  []string `json:"account_ids"`
		UseProxy    *bool    `json:"use_proxy"`
		SkipProxy   bool     `json:"skip_proxy"`
		UserDataDir string   `json:"user_data_dir"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}
	headless := false
	if body.Headless != nil {
		headless = *body.Headless
	}
	var useProxy *bool
	if body.UseProxy != nil {
		useProxy = body.UseProxy
	} else if body.SkipProxy {
		v := false
		useProxy = &v
	}
	type grokOptsLoginRunner interface {
		StartKamiLoginBatchWithOptions(ids []string, opts provider.GrokLoginTaskOptions) (provider.KamiLoginTask, error)
		StartKamiPendingLoginWithOptions(force bool, opts provider.GrokLoginTaskOptions) (provider.KamiLoginTask, error)
	}
	var task provider.KamiLoginTask
	var err error
	if optsRunner, ok := p.(grokOptsLoginRunner); ok {
		taskOpts := provider.GrokLoginTaskOptions{
			Headless:    headless,
			UseProxy:    useProxy,
			UserDataDir: body.UserDataDir,
		}
		if len(body.AccountIDs) > 0 {
			task, err = optsRunner.StartKamiLoginBatchWithOptions(body.AccountIDs, taskOpts)
		} else {
			task, err = optsRunner.StartKamiPendingLoginWithOptions(body.Force, taskOpts)
		}
	} else if len(body.AccountIDs) > 0 {
		task, err = runner.StartKamiLoginBatch(body.AccountIDs, headless)
	} else {
		task, err = runner.StartKamiPendingLogin(body.Force, headless)
	}
	if err != nil {
		log.Printf("[kami-login] batch failed provider=%s error=%v", providerID, err)
		if auditLog := h.auditLog(); auditLog != nil {
			auditLog.RecordEvent("/admin/api/v1/providers/"+providerID+"/accounts/kami-login", "", "", "kami_login_batch_failed", err.Error())
		}
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "已有批量登录任务") {
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"provider": providerID, "task": task})
}

// KamiLoginTask 返回一个异步卡密批量登录任务的增量状态。
func (h *AdminHandler) KamiLoginTask(c *gin.Context) {
	providerID := c.Param("provider")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	taskRunner, ok := p.(interface {
		KamiLoginTaskSnapshot(id string) (provider.KamiLoginTask, bool)
	})
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "该供应商插件不支持异步卡密登录任务"}})
		return
	}
	task, ok := taskRunner.KamiLoginTaskSnapshot(c.Param("taskID"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "登录任务不存在或已过期"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"provider": providerID, "task": task})
}

func probeAllProviderAccounts(p provider.ProviderPlugin) (probed, passed, failed int, results []map[string]interface{}) {
	if runner, ok := p.(interface {
		StartOrRunProbeAll(bool) (provider.ProbeTask, error)
	}); ok {
		if task, err := runner.StartOrRunProbeAll(false); err == nil {
			return task.Probed, task.Passed, task.Failed, task.Results
		}
	}

	snapshots := p.ListAccounts("", "", "")

	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	var mu sync.Mutex

	for _, snap := range snapshots {
		status := strings.ToLower(strings.TrimSpace(snap.Status))
		acctType := strings.ToLower(strings.TrimSpace(snap.Type))
		if status == "disabled" || acctType == "noauth" || acctType == "no_auth" {
			continue
		}
		if snap.ActiveAction == "login" || snap.ActiveAction == "renew" {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			res, err := p.ExecuteAccountAction(id, "probe")
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed++
				results = append(results, map[string]interface{}{"id": id, "ok": false, "error": err.Error()})
				return
			}
			if okFlag, _ := res["ok"].(bool); okFlag {
				passed++
			} else {
				failed++
			}
			results = append(results, res)
		}(snap.ID)
	}
	wg.Wait()
	return len(results), passed, failed, results
}

// CancelKamiLogin 从正在运行的重登或自动续期等待队列中取消尚未开始执行的账号。
func (h *AdminHandler) CancelKamiLogin(c *gin.Context) {
	providerID := c.Param("provider")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	cg := h.providerAsChatGPT(providerID)
	var body struct {
		TaskID     string   `json:"task_id"`
		AccountID  string   `json:"account_id"`
		AccountIDs []string `json:"account_ids"`
		CancelAll  bool     `json:"cancel_all"`
		Queue      string   `json:"queue"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}

	queueKind := strings.ToLower(strings.TrimSpace(body.Queue))
	accountID := strings.TrimSpace(body.AccountID)
	targetIDs := make([]string, 0, len(body.AccountIDs)+1)
	if accountID != "" {
		targetIDs = append(targetIDs, accountID)
	}
	for _, id := range body.AccountIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			targetIDs = append(targetIDs, trimmed)
		}
	}
	if cg == nil {
		if queueKind == "renew" || queueKind == "worker" {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "该供应商插件不支持自动续期队列取消"}})
			return
		}
		runner, ok := p.(interface {
			CancelKamiLogin(taskID, accountID string, cancelAll bool) (*provider.KamiLoginTask, int, error)
			CancelKamiLoginBatch(taskID string, accountIDs []string) (*provider.KamiLoginTask, int, error)
		})
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "该供应商插件不支持队列取消"}})
			return
		}
		var task *provider.KamiLoginTask
		var count int
		var err error
		if !body.CancelAll && len(targetIDs) > 0 && (len(body.AccountIDs) > 0 || len(targetIDs) > 1) {
			task, count, err = runner.CancelKamiLoginBatch(body.TaskID, targetIDs)
		} else {
			task, count, err = runner.CancelKamiLogin(body.TaskID, accountID, body.CancelAll)
		}
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
			return
		}
		if al := h.auditLog(); al != nil && count > 0 {
			al.RecordEvent("/admin/api/v1/providers/"+providerID+"/accounts/kami-login/cancel", accountID, "", "kami_login_cancelled", fmt.Sprintf("已取消 %d 个登录排队", count))
		}
		c.JSON(http.StatusOK, gin.H{
			"provider":  providerID,
			"cancelled": count,
			"task":      task,
			"stats":     p.Stats(),
		})
		return
	}

	kw := cg.KamiWorker()

	cancelRenewQueue := func() (int, bool) {
		if kw == nil {
			return 0, false
		}
		if body.CancelAll {
			n := kw.CancelAllQueued()
			return n, n > 0
		}
		if len(targetIDs) > 0 {
			n := kw.CancelQueuedBatch(targetIDs)
			return n, n > 0
		}
		return 0, false
	}

	if queueKind == "renew" || queueKind == "worker" {
		if cancelled, ok := cancelRenewQueue(); ok {
			if al := h.auditLog(); al != nil {
				al.RecordEvent("/admin/api/v1/providers/"+providerID+"/accounts/kami-login/cancel", accountID, "", "kami_renew_cancelled", fmt.Sprintf("已取消 %d 个自动续期排队", cancelled))
			}
			c.JSON(http.StatusOK, gin.H{
				"provider":  providerID,
				"cancelled": cancelled,
				"task":      cg.ActiveKamiLoginTask(),
				"stats":     p.Stats(),
			})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "当前自动续期队列中没有可取消的排队账号"}})
		return
	}

	if !body.CancelAll && len(body.AccountIDs) > 0 {
		var totalCancelled int
		var latestTask *provider.KamiLoginTask
		var lastErr error
		if queueKind != "renew" {
			if task, count, err := cg.CancelKamiLoginBatch(body.TaskID, targetIDs); err == nil {
				totalCancelled += count
				latestTask = task
			} else {
				lastErr = err
			}
		}
		if queueKind != "login" {
			if cancelled, ok := cancelRenewQueue(); ok {
				totalCancelled += cancelled
				if al := h.auditLog(); al != nil {
					al.RecordEvent("/admin/api/v1/providers/"+providerID+"/accounts/kami-login/cancel", "", "", "kami_renew_cancelled", fmt.Sprintf("已批量取消 %d 个自动续期排队", cancelled))
				}
			}
		}
		if totalCancelled > 0 {
			if latestTask == nil {
				latestTask = cg.ActiveKamiLoginTask()
			}
			c.JSON(http.StatusOK, gin.H{
				"provider":  providerID,
				"cancelled": totalCancelled,
				"task":      latestTask,
				"stats":     p.Stats(),
			})
			return
		}
		msg := "所选账号中没有处于等待队列中的账号"
		if lastErr != nil {
			msg = lastErr.Error()
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": msg}})
		return
	}

	task, count, err := cg.CancelKamiLogin(body.TaskID, accountID, body.CancelAll)
	if err != nil && queueKind != "login" && (!body.CancelAll || strings.TrimSpace(body.TaskID) == "") {
		if cancelled, ok := cancelRenewQueue(); ok {
			if al := h.auditLog(); al != nil {
				al.RecordEvent("/admin/api/v1/providers/"+providerID+"/accounts/kami-login/cancel", accountID, "", "kami_renew_cancelled", fmt.Sprintf("已取消 %d 个自动续期排队", cancelled))
			}
			c.JSON(http.StatusOK, gin.H{
				"provider":  providerID,
				"cancelled": cancelled,
				"task":      cg.ActiveKamiLoginTask(),
				"stats":     p.Stats(),
			})
			return
		}
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"provider":  providerID,
		"cancelled": count,
		"task":      task,
		"stats":     p.Stats(),
	})
}

const signupAdminPath = "/signup"

// signupProvider 解析渠道插件并按可选接口断言「人工在环引导式注册」能力。
func (h *AdminHandler) signupProvider(c *gin.Context) (string, provider.SignupProvider, bool) {
	providerID := strings.ToLower(strings.TrimSpace(c.Param("provider")))
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return "", nil, false
	}
	runner, ok := p.(provider.SignupProvider)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": provider.ErrSignupNotSupported.Error()}})
		return "", nil, false
	}
	return providerID, runner, true
}

// signupSettleAuditor 在注册任务进入终态后写一条审计事件（异步收尾发生在供应商协程里）。
// 审计只记录邮箱与结果，不出现密码或 Cookie。
func (h *AdminHandler) signupSettleAuditor(providerID string) func(provider.SignupTask) {
	return func(task provider.SignupTask) {
		al := h.auditLog()
		if al == nil {
			return
		}
		note := "signup_failed"
		switch task.Status {
		case provider.SignupStatusCompleted:
			note = "signup_completed"
		case provider.SignupStatusCancelled:
			note = "signup_cancelled"
		}
		al.RecordEvent("/admin/api/v1/providers/"+providerID+signupAdminPath, task.Email, "", note, task.Error)
	}
}

// StartSignup 发起一次人工在环的引导式注册：程序打开官方注册页并预填邮箱，
// 人机验证与邮箱验证由操作者本人在可见浏览器中完成；同一渠道一次只允许一个会话，仅限有头模式。
func (h *AdminHandler) StartSignup(c *gin.Context) {
	providerID, runner, ok := h.signupProvider(c)
	if !ok {
		return
	}
	var body struct {
		Email     string `json:"email"`
		Password  string `json:"password"`
		Headless  *bool  `json:"headless"`
		UseProxy  *bool  `json:"use_proxy"`
		SkipProxy bool   `json:"skip_proxy"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}
	if body.Headless != nil && *body.Headless {
		// 只允许有头模式：显式拒绝任何 headless 参数，而不是悄悄忽略。
		if al := h.auditLog(); al != nil {
			al.RecordEvent("/admin/api/v1/providers/"+providerID+signupAdminPath, strings.TrimSpace(body.Email), "", "signup_start_rejected", provider.ErrSignupHeadless.Error())
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": provider.ErrSignupHeadless.Error()}})
		return
	}
	var useProxy *bool
	if body.UseProxy != nil {
		useProxy = body.UseProxy
	} else if body.SkipProxy {
		direct := false
		useProxy = &direct
	}

	auditPath := "/admin/api/v1/providers/" + providerID + signupAdminPath
	task, err := runner.StartSignup(provider.SignupOptions{
		Email:     body.Email,
		Password:  body.Password,
		UseProxy:  useProxy,
		OnSettled: h.signupSettleAuditor(providerID),
	})
	if err != nil {
		status := http.StatusBadRequest
		response := gin.H{"error": gin.H{"message": err.Error()}}
		var busy *provider.SignupBusyError
		if errors.As(err, &busy) {
			// 已有会话在进行：返回该任务，便于界面直接接续进度。
			status = http.StatusConflict
			response["task"] = busy.Task
		}
		if al := h.auditLog(); al != nil {
			al.RecordEvent(auditPath, strings.TrimSpace(body.Email), "", "signup_start_failed", err.Error())
		}
		c.JSON(status, response)
		return
	}
	if al := h.auditLog(); al != nil {
		al.RecordEvent(auditPath, task.Email, "", "signup_started", "")
	}
	c.JSON(http.StatusAccepted, gin.H{"provider": providerID, "task": task})
}

// SignupTask 返回一个引导式注册任务的脱敏状态快照（不含密码与 Cookie）。
func (h *AdminHandler) SignupTask(c *gin.Context) {
	providerID, runner, ok := h.signupProvider(c)
	if !ok {
		return
	}
	task, found := runner.SignupTaskSnapshot(strings.TrimSpace(c.Param("taskID")))
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": provider.ErrSignupTaskNotFound.Error()}})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"provider": providerID, "task": task})
}

// CancelSignup 中止进行中的引导式注册：浏览器会话收到取消后关闭浏览器，且不写入任何账号。
func (h *AdminHandler) CancelSignup(c *gin.Context) {
	providerID, runner, ok := h.signupProvider(c)
	if !ok {
		return
	}
	var body struct {
		TaskID string `json:"task_id"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}
	task, err := runner.CancelSignup(body.TaskID)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, provider.ErrSignupTaskNotFound) {
			status = http.StatusNotFound
		} else if errors.Is(err, provider.ErrSignupAlreadySettled) {
			status = http.StatusConflict
		}
		if al := h.auditLog(); al != nil {
			al.RecordEvent("/admin/api/v1/providers/"+providerID+signupAdminPath+"/cancel", strings.TrimSpace(body.TaskID), "", "signup_cancel_failed", err.Error())
		}
		c.JSON(status, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	if al := h.auditLog(); al != nil {
		al.RecordEvent("/admin/api/v1/providers/"+providerID+signupAdminPath+"/cancel", task.Email, "", "signup_cancel_requested", "")
	}
	c.JSON(http.StatusOK, gin.H{"provider": providerID, "task": task})
}

// DismissTask 标记已完成的可观察战报（重登或全池测活）为已关闭。
func (h *AdminHandler) DismissTask(c *gin.Context) {
	providerID := c.Param("provider")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	cg := h.providerAsChatGPT(providerID)
	var body struct {
		Kind   string `json:"kind"`
		TaskID string `json:"task_id"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}
	dismissed := false
	kind := strings.ToLower(strings.TrimSpace(body.Kind))
	if cg == nil {
		if kind == "bulk" || kind == "batch" {
			c.JSON(http.StatusOK, gin.H{"ok": true, "dismissed": h.DismissBulkActionTask(body.TaskID)})
			return
		}
		if kind != "login" && kind != "" {
			c.JSON(http.StatusOK, gin.H{"ok": true, "dismissed": false})
			return
		}
		if runner, ok := p.(interface {
			DismissKamiLoginTask(taskID string) bool
		}); ok {
			dismissed = runner.DismissKamiLoginTask(body.TaskID)
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "dismissed": dismissed})
		return
	}
	switch kind {
	case "login":
		dismissed = cg.DismissKamiLoginTask(body.TaskID)
	case "probe":
		dismissed = cg.DismissProbeTask(body.TaskID)
	case "bulk", "batch":
		dismissed = h.DismissBulkActionTask(body.TaskID)
	default:
		if cg.DismissKamiLoginTask(body.TaskID) {
			dismissed = true
		}
		if cg.DismissProbeTask(body.TaskID) {
			dismissed = true
		}
		if h.DismissBulkActionTask(body.TaskID) {
			dismissed = true
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "dismissed": dismissed})
}

// RebalancePool 按热池/待命池策略立即补位、收缩与轮换。
func (h *AdminHandler) RebalancePool(c *gin.Context) {
	providerID := c.Param("provider")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	runner, ok := p.(interface {
		Rebalance() []accounts.RebalanceResult
	})
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "供应商 " + providerID + " 不支持热池调谐"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"provider": providerID,
		"results":  runner.Rebalance(),
		"stats":    p.Stats(),
	})
}

// ProbeAllAccounts 批量并发测活当前供应商的所有非免登账号（支持 ?async=true 后台异步追踪进度）
func (h *AdminHandler) ProbeAllAccounts(c *gin.Context) {
	providerID := c.Param("provider")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}

	async := c.Query("async") == "true" || c.Query("async") == "1"
	if runner, ok := p.(interface {
		StartOrRunProbeAll(bool) (provider.ProbeTask, error)
	}); ok {
		task, err := runner.StartOrRunProbeAll(async)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
			return
		}
		status := http.StatusOK
		if async {
			status = http.StatusAccepted
		}
		c.JSON(status, gin.H{
			"provider": providerID,
			"task":     task,
			"probed":   task.Probed,
			"passed":   task.Passed,
			"failed":   task.Failed,
			"results":  task.Results,
			"stats":    p.Stats(),
		})
		return
	}

	probed, passed, failed, results := probeAllProviderAccounts(p)

	c.JSON(http.StatusOK, gin.H{
		"provider": providerID,
		"probed":   probed,
		"passed":   passed,
		"failed":   failed,
		"results":  results,
		"stats":    p.Stats(),
	})
}

func accountStickyKey(acct *accounts.Account) string {
	if acct == nil {
		return ""
	}
	if k := strings.ToLower(strings.TrimSpace(acct.Email)); k != "" {
		return k
	}
	if k := strings.ToLower(strings.TrimSpace(acct.ChatGPTAccountID)); k != "" {
		return k
	}
	return strings.TrimSpace(acct.ID)
}

func (h *AdminHandler) activeProfileName() string {
	if h.proxyPool != nil {
		return h.proxyPool.ActiveProfile()
	}
	if h.cfg != nil && h.cfg.AppProfile != "" {
		return config.NormalizeProfile(h.cfg.AppProfile)
	}
	return "home"
}

func (h *AdminHandler) envProfileName() string {
	if h.cfg != nil && h.cfg.AppProfile != "" {
		return config.NormalizeProfile(h.cfg.AppProfile)
	}
	return "home"
}

func (h *AdminHandler) reloadActiveProfileIntoPool(profile string) int {
	normProfile := db.NormalizeProfileName(profile)
	database := db.GetDB()
	h.syncActivePoolFromDB(normProfile)

	migrated := 0
	pool := h.accountPool()
	if pool != nil && h.proxyPool != nil {
		savedBindings := db.LoadAccountProfileProxies(database, normProfile)
		newBindings := make(map[string]string)
		for _, acct := range pool.AllPersistentAccounts() {
			key := accountStickyKey(acct)
			var targetProxy string
			if saved, ok := savedBindings[key]; ok && h.proxyPool.Contains(saved) && h.proxyPool.IsHealthy(saved) {
				targetProxy = saved
			} else {
				targetProxy = h.proxyPool.Allocate()
				if key != "" && targetProxy != "" {
					newBindings[key] = targetProxy
				}
			}
			if acct.Proxy != targetProxy {
				if err := pool.RebindAccountProxy(acct, targetProxy); err == nil {
					migrated++
				}
			}
		}
		if len(newBindings) > 0 {
			_ = db.SaveAccountProfileProxiesBatch(database, normProfile, newBindings)
		}
	}
	if h.proxyPool != nil && h.proxyPool.Count() > 0 {
		// 同步校准其他支持代理的渠道（Grok / Gemini / MetaMuse），避免切换 Profile 后残留旧环境代理
		migrated += h.reconcileProxiesAcrossProviders(
			func(u string) bool { return !h.proxyPool.Contains(u) || !h.proxyPool.IsHealthy(u) },
			func(excl map[string]bool) string { return h.proxyPool.AllocateHealthy(excl) },
			"",
		)
	}
	return migrated
}

func (h *AdminHandler) buildClashConfigSummary() gin.H {
	subConfigured := false
	subMasked := ""
	targetProfile := "vps"
	listenHost := "127.0.0.1"
	startPort := 20001
	maxPorts := 40
	excludeRegex := proxy.DefaultClashExcludeRegex
	priorityRegions := proxy.DefaultClashPriorityRegions
	rawConfigPath := ""
	dataRoot := ""
	mihomoAPI := "http://127.0.0.1:9090"
	mihomoSecretConfigured := false
	syncIntervalHours := 12

	if h.cfg != nil {
		dataRoot = h.cfg.DataRoot
		if raw := strings.TrimSpace(h.cfg.ClashSubURL); raw != "" {
			subConfigured = true
			if len(raw) > 24 {
				subMasked = raw[:16] + "..." + raw[len(raw)-6:]
			} else {
				subMasked = "***"
			}
		}
		if h.cfg.ClashSubProfile != "" {
			targetProfile = h.cfg.ClashSubProfile
		}
		if h.cfg.ClashMultiportHost != "" {
			listenHost = h.cfg.ClashMultiportHost
		}
		if h.cfg.ClashMultiportStart > 0 {
			startPort = h.cfg.ClashMultiportStart
		}
		if h.cfg.ClashMultiportMax > 0 {
			maxPorts = h.cfg.ClashMultiportMax
		}
		if h.cfg.ClashExcludeRegex != "" {
			excludeRegex = h.cfg.ClashExcludeRegex
		}
		if h.cfg.ClashPriorityRegions != "" {
			priorityRegions = h.cfg.ClashPriorityRegions
		}
		if h.cfg.MihomoConfigPath != "" {
			rawConfigPath = h.cfg.MihomoConfigPath
		}
		if h.cfg.MihomoAPIURL != "" {
			mihomoAPI = h.cfg.MihomoAPIURL
		}
		mihomoSecretConfigured = strings.TrimSpace(h.cfg.MihomoAPISecret) != ""
		syncIntervalHours = h.cfg.ClashSyncIntervalHours
	}
	configPath := config.ResolveMihomoConfigPath(rawConfigPath, dataRoot)

	h.clashMu.RLock()
	lastSync := h.lastClashSync
	h.clashMu.RUnlock()

	return gin.H{
		"sub_configured":           subConfigured,
		"sub_url_masked":           subMasked,
		"target_profile":           targetProfile,
		"listen_host":              listenHost,
		"start_port":               startPort,
		"max_ports":                maxPorts,
		"exclude_regex":            excludeRegex,
		"priority_regions":         priorityRegions,
		"config_path":              configPath,
		"mihomo_api_url":           mihomoAPI,
		"mihomo_secret_configured": mihomoSecretConfigured,
		"sync_interval_hours":      syncIntervalHours,
		"last_sync":                lastSync,
	}
}

// UpdateProxies 批量导入或覆盖指定/当前 Profile 的代理列表（严格校验每条代理 URL 并跨渠道校准失效绑定账号）。
func (h *AdminHandler) UpdateProxies(c *gin.Context) {
	var body struct {
		Profile string   `json:"profile"`
		RawText string   `json:"raw_text"`
		Proxies []string `json:"proxies"`
		Persist bool     `json:"persist"`
		Mode    string   `json:"mode"` // "replace" (默认兼容旧行为) | "append"
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	activeProf := h.activeProfileName()
	targetProf := db.NormalizeProfileName(body.Profile)
	if strings.TrimSpace(body.Profile) == "" {
		targetProf = activeProf
	}
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	if mode == "" {
		mode = "replace"
	}

	var list []string
	var invalidLines []string
	seen := make(map[string]bool)
	appendClean := func(raw string) {
		s := strings.TrimSpace(raw)
		if s == "" || strings.HasPrefix(s, "#") || seen[s] {
			return
		}
		cleanURL, _, _, err := db.ValidateProxyURL(s)
		if err != nil {
			invalidLines = append(invalidLines, fmt.Sprintf("%s (%s)", s, err.Error()))
			return
		}
		if seen[cleanURL] {
			return
		}
		seen[cleanURL] = true
		list = append(list, cleanURL)
	}
	for _, p := range body.Proxies {
		appendClean(p)
	}
	if body.RawText != "" {
		for _, line := range strings.Split(body.RawText, "\n") {
			appendClean(line)
		}
	}
	if len(invalidLines) > 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{
				"message": fmt.Sprintf("存在 %d 条无效代理地址：%s", len(invalidLines), strings.Join(invalidLines, "；")),
			},
			"invalid_lines": invalidLines,
		})
		return
	}

	database := db.GetDB()
	if body.Persist && database != nil {
		if mode == "append" {
			toInsert := make([]db.ProxyNodeRecord, 0, len(list))
			for _, u := range list {
				en := true
				toInsert = append(toInsert, db.ProxyNodeRecord{
					Profile: targetProf,
					URL:     u,
					Source:  "manual",
					Enabled: &en,
					Status:  "active",
				})
			}
			_ = db.InsertMissingProxiesByProfile(database, targetProf, toInsert)
			if allURLs, err := db.LoadProxiesByProfile(database, targetProf); err == nil {
				list = allURLs
			}
		} else {
			_ = db.ReplaceProxiesByProfile(database, targetProf, list)
		}
		_ = db.RegisterCustomProxyProfile(database, targetProf)
	}

	migrated := 0
	if targetProf == activeProf {
		if h.proxyPool != nil {
			if body.Persist && database != nil {
				h.syncActivePoolFromDB(targetProf)
			} else if mode == "append" {
				merged := append(h.proxyPool.List(), list...)
				h.proxyPool.Replace(merged)
				list = h.proxyPool.List()
			} else {
				h.proxyPool.Replace(list)
			}
		}
		if h.proxyPool != nil {
			persistProf := ""
			if body.Persist {
				persistProf = activeProf
			}
			migrated = h.reconcileProxiesAcrossProviders(
				func(u string) bool { return !h.proxyPool.Contains(u) || !h.proxyPool.IsHealthy(u) },
				func(excl map[string]bool) string { return h.proxyPool.AllocateHealthy(excl) },
				persistProf,
			)
		}
	}

	if logBuf := h.auditLog(); logBuf != nil {
		logBuf.RecordEvent("/admin/api/v1/proxies", "", "", fmt.Sprintf("profile_%s_updated_%d_migrated_%d", targetProf, len(list), migrated), "")
	}
	c.JSON(http.StatusOK, gin.H{
		"profile":        targetProf,
		"active_profile": activeProf,
		"proxies_count":  len(list),
		"proxies":        list,
		"migrated":       migrated,
		"profiles":       db.ListProxyProfiles(database),
	})
}

// SwitchProxyProfile 动态切换当前运行时激活的代理 Profile（如 home / office / vps），联动热重载该 Profile 的系统配置与粘性代理绑定。
func (h *AdminHandler) SwitchProxyProfile(c *gin.Context) {
	var body struct {
		Profile string `json:"profile"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.Profile) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请提供要切换的目标 profile 名称（如 home / office / vps）"}})
		return
	}
	targetProf := db.NormalizeProfileName(body.Profile)
	if h.proxyPool != nil {
		h.proxyPool.SetActiveProfile(targetProf)
	}
	// 联动热重载目标 Profile 作用域的系统配置（PROXY_URL / CLASH_MULTIPORT_ENABLED / PROXY_BREAKER_* / KAMI_HEADLESS 等）
	h.ReloadSystemSettings()
	migrated := h.reloadActiveProfileIntoPool(targetProf)
	var nodes []proxy.NodeStatus
	if h.proxyPool != nil {
		totals, byProv := h.boundProxyCountsAcrossProviders()
		nodes = h.proxyPool.SnapshotsWithProviderCounts(totals, byProv)
	}
	if logBuf := h.auditLog(); logBuf != nil {
		logBuf.RecordEvent("/admin/api/v1/proxies/profile", "", "", fmt.Sprintf("switch_profile_%s_migrated_%d", targetProf, migrated), "")
	}
	c.JSON(http.StatusOK, gin.H{
		"active_profile":    targetProf,
		"env_profile":       h.envProfileName(),
		"multiport_enabled": ResolveMultiportEnabled(db.GetDB(), h.cfg, targetProf),
		"migrated":          migrated,
		"summary":           buildProxySummary(nodes),
		"nodes":             nodes,
		"profiles":          db.ListProxyProfiles(db.GetDB()),
	})
}

// SyncClashProxies 拉取或解析 Clash Verge 机场订阅，智能筛选节点并生成 Mihomo 多端口 listeners 入库，默认回写系统配置保持单源一致。
func (h *AdminHandler) SyncClashProxies(c *gin.Context) {
	var body struct {
		SubURL            string `json:"sub_url"`
		RawSubscription   string `json:"raw_subscription"`
		TargetProfile     string `json:"target_profile"`
		ListenHost        string `json:"listen_host"`
		StartPort         int    `json:"start_port"`
		MaxPorts          int    `json:"max_ports"`
		ExcludeRegex      string `json:"exclude_regex"`
		PriorityRegions   string `json:"priority_regions"`
		ConfigPath        string `json:"config_path"`
		MihomoAPIURL      string `json:"mihomo_api_url"`
		MihomoAPISecret   string `json:"mihomo_api_secret"`
		InterfaceName     string `json:"interface_name"`
		SyncIntervalHours *int   `json:"sync_interval_hours"`
		WriteConfig       *bool  `json:"write_config"`
		ReloadMihomo      *bool  `json:"reload_mihomo"`
		ActivateProfile   *bool  `json:"activate_profile"`
		EnableMultiport   *bool  `json:"enable_multiport"`
		SaveSettings      *bool  `json:"save_settings"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}

	opts := proxy.ClashSyncOptions{
		SubURL:          strings.TrimSpace(body.SubURL),
		RawSubscription: body.RawSubscription,
		TargetProfile:   strings.TrimSpace(body.TargetProfile),
		ListenHost:      strings.TrimSpace(body.ListenHost),
		StartPort:       body.StartPort,
		MaxPorts:        body.MaxPorts,
		ExcludeRegex:    strings.TrimSpace(body.ExcludeRegex),
		PriorityRegions: strings.TrimSpace(body.PriorityRegions),
		ConfigPath:      strings.TrimSpace(body.ConfigPath),
		MihomoAPIURL:    strings.TrimSpace(body.MihomoAPIURL),
		MihomoAPISecret: strings.TrimSpace(body.MihomoAPISecret),
		InterfaceName:   strings.TrimSpace(body.InterfaceName),
		WriteConfig:     true,
		ReloadMihomo:    true,
	}

	dataRoot := ""
	if h.cfg != nil {
		dataRoot = h.cfg.DataRoot
		if opts.SubURL == "" {
			opts.SubURL = h.cfg.ClashSubURL
		}
		if opts.TargetProfile == "" {
			opts.TargetProfile = h.cfg.ClashSubProfile
		}
		if opts.ListenHost == "" {
			opts.ListenHost = h.cfg.ClashMultiportHost
		}
		if opts.StartPort <= 0 {
			opts.StartPort = h.cfg.ClashMultiportStart
		}
		if opts.MaxPorts <= 0 {
			opts.MaxPorts = h.cfg.ClashMultiportMax
		}
		if opts.ExcludeRegex == "" {
			opts.ExcludeRegex = h.cfg.ClashExcludeRegex
		}
		if opts.PriorityRegions == "" {
			opts.PriorityRegions = h.cfg.ClashPriorityRegions
		}
		if opts.ConfigPath == "" {
			opts.ConfigPath = h.cfg.MihomoConfigPath
		}
		if opts.MihomoAPIURL == "" {
			opts.MihomoAPIURL = h.cfg.MihomoAPIURL
		}
		if opts.MihomoAPISecret == "" {
			opts.MihomoAPISecret = h.cfg.MihomoAPISecret
		}
		if opts.InterfaceName == "" {
			opts.InterfaceName = h.cfg.MihomoInterfaceName
		}
	}
	if opts.TargetProfile == "" {
		opts.TargetProfile = "vps"
	}
	opts.TargetProfile = db.NormalizeProfileName(opts.TargetProfile)
	opts.ConfigPath = config.ResolveMihomoConfigPath(opts.ConfigPath, dataRoot)
	if body.WriteConfig != nil {
		opts.WriteConfig = *body.WriteConfig
	}
	if body.ReloadMihomo != nil {
		opts.ReloadMihomo = *body.ReloadMihomo
	}

	// 读取该 Profile 下已有 Clash 节点的端口号，保持同节点名端口稳定不漂移
	database := db.GetDB()
	if database != nil {
		if existing, err := db.LoadAllProxyRecordsByProfile(database, opts.TargetProfile); err == nil && len(existing) > 0 {
			portMap := make(map[string]int, len(existing))
			for _, r := range existing {
				if r.Source == "clash_sub" && r.NodeName != "" && r.Port > 0 {
					portMap[r.NodeName] = r.Port
				}
			}
			opts.ExistingPorts = portMap
		}
	}

	res, err := proxy.SyncClashSubscription(c.Request.Context(), opts)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}

	// 将生成的端口节点持久化到数据库对应 Profile (如 vps)
	clashRecords := make([]db.ProxyNodeRecord, 0, len(res.MappedNodes))
	for _, item := range res.MappedNodes {
		clashRecords = append(clashRecords, db.ProxyNodeRecord{
			Profile:  opts.TargetProfile,
			URL:      item.ProxyURL,
			NodeName: item.NodeName,
			Region:   item.Region,
			Source:   "clash_sub",
			Port:     item.Port,
			Protocol: "http",
			Status:   "active",
		})
	}
	if database != nil {
		_ = db.ReplaceClashProxiesByProfile(database, opts.TargetProfile, clashRecords)
		_ = db.RegisterCustomProxyProfile(database, opts.TargetProfile)

		// 默认将表单中显式修改的 Clash / Mihomo 参数回写到系统配置表，消除代理页与系统配置中心割裂
		shouldSaveSettings := body.SaveSettings == nil || *body.SaveSettings
		if shouldSaveSettings {
			var toSave []db.SystemSettingUpsertItem
			addOpt := func(key, val string, isSecret bool) {
				if strings.TrimSpace(val) == "" || (isSecret && strings.Contains(val, "••••")) {
					return
				}
				toSave = append(toSave, db.SystemSettingUpsertItem{
					Key:      key,
					Category: "proxy",
					Value:    strings.TrimSpace(val),
					IsSecret: isSecret,
				})
			}
			if strings.TrimSpace(body.SubURL) != "" {
				addOpt("CLASH_SUB_URL", body.SubURL, true)
			}
			addOpt("CLASH_SUB_PROFILE", opts.TargetProfile, false)
			if strings.TrimSpace(body.ListenHost) != "" {
				addOpt("CLASH_MULTIPORT_HOST", body.ListenHost, false)
			}
			if body.StartPort > 0 {
				addOpt("CLASH_MULTIPORT_START", strconv.Itoa(body.StartPort), false)
			}
			if body.MaxPorts > 0 {
				addOpt("CLASH_MULTIPORT_MAX", strconv.Itoa(body.MaxPorts), false)
			}
			if strings.TrimSpace(body.ExcludeRegex) != "" {
				addOpt("CLASH_EXCLUDE_REGEX", body.ExcludeRegex, false)
			}
			if strings.TrimSpace(body.PriorityRegions) != "" {
				addOpt("CLASH_PRIORITY_REGIONS", body.PriorityRegions, false)
			}
			if strings.TrimSpace(body.ConfigPath) != "" {
				addOpt("MIHOMO_CONFIG_PATH", config.ResolveMihomoConfigPath(body.ConfigPath, dataRoot), false)
			}
			if strings.TrimSpace(body.MihomoAPIURL) != "" {
				addOpt("MIHOMO_API_URL", body.MihomoAPIURL, false)
			}
			if strings.TrimSpace(body.MihomoAPISecret) != "" {
				addOpt("MIHOMO_API_SECRET", body.MihomoAPISecret, true)
			}
			if strings.TrimSpace(body.InterfaceName) != "" {
				addOpt("MIHOMO_INTERFACE_NAME", body.InterfaceName, false)
			}
			if body.SyncIntervalHours != nil && *body.SyncIntervalHours >= 0 {
				addOpt("CLASH_SYNC_INTERVAL_HOURS", strconv.Itoa(*body.SyncIntervalHours), false)
			}
			if body.EnableMultiport != nil {
				addOpt("CLASH_MULTIPORT_ENABLED", strconv.FormatBool(*body.EnableMultiport), false)
			} else if body.ActivateProfile != nil && *body.ActivateProfile {
				addOpt("CLASH_MULTIPORT_ENABLED", "true", false)
			}
			if len(toSave) > 0 {
				_ = db.UpsertSystemSettings(database, opts.TargetProfile, toSave, h.settingsSecret(), "clash_sync")
			}
		} else if body.EnableMultiport != nil || (body.ActivateProfile != nil && *body.ActivateProfile) {
			enVal := true
			if body.EnableMultiport != nil {
				enVal = *body.EnableMultiport
			}
			_ = db.UpsertSystemSettings(database, opts.TargetProfile, []db.SystemSettingUpsertItem{
				{
					Key:      "CLASH_MULTIPORT_ENABLED",
					Category: "proxy",
					Value:    strconv.FormatBool(enVal),
					IsSecret: false,
				},
			}, h.settingsSecret(), "clash_sync")
		}
	}

	h.clashMu.Lock()
	h.lastClashSync = res
	h.clashMu.Unlock()

	shouldActivate := body.ActivateProfile != nil && *body.ActivateProfile
	activeProf := h.activeProfileName()
	migrated := 0
	if shouldActivate || opts.TargetProfile == activeProf {
		if h.proxyPool != nil {
			h.proxyPool.SetActiveProfile(opts.TargetProfile)
		}
		h.ReloadSystemSettings()
		migrated = h.reloadActiveProfileIntoPool(opts.TargetProfile)
		activeProf = opts.TargetProfile
	} else {
		h.ReloadSystemSettings()
		if ResolveMultiportEnabled(database, h.cfg, activeProf) {
			h.syncActivePoolFromDB(activeProf)
		}
	}

	if logBuf := h.auditLog(); logBuf != nil {
		logBuf.RecordEvent("/admin/api/v1/proxies/clash-sync", "", "", fmt.Sprintf("profile_%s_mapped_%d_ports_%d_%d", opts.TargetProfile, res.MappedCount, res.StartPort, res.EndPort), "")
	}

	c.JSON(http.StatusOK, gin.H{
		"result":            res,
		"active_profile":    activeProf,
		"multiport_enabled": ResolveMultiportEnabled(database, h.cfg, opts.TargetProfile),
		"migrated":          migrated,
		"profiles":          db.ListProxyProfiles(database),
	})
}

// AuthStatus 返回 ADMIN_TOKEN 鉴权状态（自身免鉴权以便前端锁屏解锁流程）。
func (h *AdminHandler) AuthStatus(c *gin.Context) {
	expected := ""
	if h.cfg != nil {
		expected = strings.TrimSpace(h.cfg.AdminToken)
	}
	authRequired := expected != ""
	unlocked := !authRequired || middlewares.MatchAdminToken(expected, middlewares.ExtractAdminToken(c))
	c.JSON(http.StatusOK, gin.H{
		"auth_required": authRequired,
		"unlocked":      unlocked,
	})
}

// ListProxies 返回指定或当前激活 Profile 的代理池节点健康矩阵（支持 ?include_all=true 查看含停用与未启用多端节点）。
func (h *AdminHandler) ListProxies(c *gin.Context) {
	activeProf := h.activeProfileName()
	queryProf := strings.TrimSpace(c.Query("profile"))
	includeAll := strings.EqualFold(strings.TrimSpace(c.Query("include_all")), "true")
	viewProf := activeProf
	if queryProf != "" {
		viewProf = db.NormalizeProfileName(queryProf)
	}

	database := db.GetDB()
	profiles := db.ListProxyProfiles(database)
	ensureProfilePresent := func(name string) {
		if name == "" {
			return
		}
		for _, p := range profiles {
			if p.Profile == name {
				return
			}
		}
		profiles = append(profiles, db.ProfileSummary{
			Profile: name,
			Label:   name,
		})
	}
	ensureProfilePresent(activeProf)
	ensureProfilePresent(viewProf)
	clashCfg := h.buildClashConfigSummary()
	mpEnabled := ResolveMultiportEnabled(database, h.cfg, viewProf)

	var policyResp gin.H
	singleProtected := false
	if h.proxyPool != nil {
		pol := h.proxyPool.BreakerPolicy()
		singleProtected = h.proxyPool.IsSingleNodeProtected()
		policyResp = gin.H{
			"fail_threshold":      pol.FailThreshold,
			"cooldown_sec":        int(pol.Cooldown.Seconds()),
			"backoff_enabled":     pol.BackoffEnabled,
			"max_cooldown_sec":    int(pol.MaxCooldown.Seconds()),
			"single_node_protect": pol.SingleNodeProtect,
			"probe_url":           pol.ProbeURL,
			"probe_timeout_sec":   int(pol.ProbeTimeout.Seconds()),
		}
	}
	globalFallback := ""
	if h.cfg != nil {
		globalFallback = strings.TrimSpace(h.cfg.ProxyURL)
	}

	if h.proxyPool == nil && !includeAll {
		c.JSON(http.StatusOK, gin.H{
			"active_profile":                activeProf,
			"env_profile":                   h.envProfileName(),
			"view_profile":                  viewProf,
			"multiport_enabled":             mpEnabled,
			"multiport_node_count":          0,
			"multiport_source_profile":      "",
			"other_profile_multiport_count": 0,
			"single_node_protected":         false,
			"breaker_policy":                policyResp,
			"global_fallback_proxy":         globalFallback,
			"profiles":                      profiles,
			"clash_config":                  clashCfg,
			"summary":                       buildProxySummary(nil),
			"nodes":                         []proxy.NodeStatus{},
		})
		return
	}

	var nodes []proxy.NodeStatus
	multiportCount := 0
	multiportSourceProfile := ""
	otherProfileMultiportCount := 0
	if includeAll {
		nodes, multiportCount, multiportSourceProfile, otherProfileMultiportCount = h.buildAllProfileNodesView(viewProf, activeProf, mpEnabled)
	} else {
		// 默认视图仅返回运行时可用池节点（供号池代理选择器与旧接口兼容）
		if database != nil {
			if allRecs, err := db.LoadAllProxyRecordsByProfile(database, viewProf); err == nil {
				for _, r := range allRecs {
					if r.Source == "clash_sub" {
						multiportCount++
					}
				}
			}
			if multiportCount > 0 {
				multiportSourceProfile = viewProf
			} else if fallbackClash, srcProf := LoadEffectiveMultiportClashRecords(database, h.cfg, viewProf); len(fallbackClash) > 0 && srcProf != "" && srcProf != viewProf {
				multiportSourceProfile = srcProf
				otherProfileMultiportCount = len(fallbackClash)
				if viewProf == activeProf && mpEnabled {
					multiportCount = len(fallbackClash)
					if h.proxyPool != nil {
						needsSync := false
						for _, r := range fallbackClash {
							if r.IsEnabled() && !h.proxyPool.Contains(strings.TrimSpace(r.URL)) {
								needsSync = true
								break
							}
						}
						if needsSync {
							h.syncActivePoolFromDB(activeProf)
						}
					}
				}
			}
		}
		if viewProf == activeProf && h.proxyPool != nil {
			totals, byProv := h.boundProxyCountsAcrossProviders()
			nodes = h.proxyPool.SnapshotsWithProviderCounts(totals, byProv)
		} else {
			records, _ := db.LoadProxyRecordsByProfile(database, viewProf)
			savedBindings := db.LoadAccountProfileProxies(database, viewProf)
			boundByURL := make(map[string]int)
			for _, pURL := range savedBindings {
				boundByURL[pURL]++
			}
			nodes = make([]proxy.NodeStatus, 0, len(records))
			for _, r := range records {
				if r.Source == "clash_sub" && !mpEnabled {
					continue
				}
				st := r.Status
				if st == "" {
					st = "active"
				}
				nodes = append(nodes, nodeStatusFromRecord(r, st, boundByURL[r.URL], nil))
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"active_profile":                activeProf,
		"env_profile":                   h.envProfileName(),
		"view_profile":                  viewProf,
		"multiport_enabled":             mpEnabled,
		"multiport_node_count":          multiportCount,
		"multiport_source_profile":      multiportSourceProfile,
		"other_profile_multiport_count": otherProfileMultiportCount,
		"single_node_protected":         singleProtected,
		"breaker_policy":                policyResp,
		"global_fallback_proxy":         globalFallback,
		"profiles":                      profiles,
		"clash_config":                  clashCfg,
		"summary":                       buildProxySummary(nodes),
		"nodes":                         nodes,
	})
}

// ProbeProxies 并发探测当前激活代理池（或指定 Profile / 来源 / 节点列表）的连通性、延迟与出口 IP/地区，并跨渠道校准失效绑定账号。
func (h *AdminHandler) ProbeProxies(c *gin.Context) {
	var body struct {
		Profile string   `json:"profile"`
		Source  string   `json:"source"` // "" | "all" | "manual" | "clash_sub"
		NodeIDs []string `json:"node_ids"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}

	activeProf := h.activeProfileName()
	targetProf := activeProf
	if strings.TrimSpace(body.Profile) != "" {
		targetProf = db.NormalizeProfileName(body.Profile)
	}
	sourceFilter := strings.ToLower(strings.TrimSpace(body.Source))
	nodeIDSet := make(map[string]bool, len(body.NodeIDs))
	for _, id := range body.NodeIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			nodeIDSet[clean] = true
		}
	}

	isScoped := strings.TrimSpace(body.Profile) != "" ||
		(sourceFilter != "" && sourceFilter != "all") ||
		len(nodeIDSet) > 0

	database := db.GetDB()
	if isScoped {
		policy := proxy.BreakerPolicy{ProbeURL: "https://chatgpt.com/cdn-cgi/trace", ProbeTimeout: 6 * time.Second}
		if h.proxyPool != nil {
			policy = h.proxyPool.BreakerPolicy()
		}

		type probeTarget struct {
			id      string
			profile string
			url     string
			source  string
		}
		targets := make([]probeTarget, 0)
		seenURL := make(map[string]bool)

		matchSource := func(src string) bool {
			switch sourceFilter {
			case "", "all":
				return true
			case "clash_sub":
				return src == "clash_sub"
			case "manual":
				return src != "clash_sub"
			default:
				return src == sourceFilter
			}
		}

		if database != nil {
			mpEnabled := ResolveMultiportEnabled(database, h.cfg, targetProf)
			recs, _ := db.LoadAllProxyRecordsByProfile(database, targetProf)
			hasOwnClash := false
			for _, r := range recs {
				if r.Source == "clash_sub" {
					hasOwnClash = true
					break
				}
			}
			if !hasOwnClash && targetProf == activeProf && mpEnabled {
				if fallbackClash, _ := LoadEffectiveMultiportClashRecords(database, h.cfg, targetProf); len(fallbackClash) > 0 {
					recs = append(recs, fallbackClash...)
				}
			}
			for _, r := range recs {
				if !r.IsEnabled() {
					continue
				}
				u := strings.TrimSpace(r.URL)
				if u == "" || seenURL[u] {
					continue
				}
				if !matchSource(r.Source) {
					continue
				}
				if len(nodeIDSet) > 0 && !nodeIDSet[r.ID] && !nodeIDSet[u] {
					continue
				}
				seenURL[u] = true
				targets = append(targets, probeTarget{
					id:      r.ID,
					profile: r.Profile,
					url:     u,
					source:  r.Source,
				})
			}
		} else if h.proxyPool != nil && targetProf == activeProf {
			for _, snap := range h.proxyPool.Snapshots(nil) {
				if !snap.Enabled || seenURL[snap.URL] {
					continue
				}
				if !matchSource(snap.Source) {
					continue
				}
				if len(nodeIDSet) > 0 && !nodeIDSet[snap.ID] && !nodeIDSet[snap.URL] {
					continue
				}
				seenURL[snap.URL] = true
				targets = append(targets, probeTarget{
					id:      snap.ID,
					profile: snap.Profile,
					url:     snap.URL,
					source:  snap.Source,
				})
			}
		}

		var wg sync.WaitGroup
		sem := make(chan struct{}, 5)
		for _, tgt := range targets {
			wg.Add(1)
			go func(t probeTarget) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				var detail proxy.ProbeDetail
				var probeErr error
				if h.proxyPool != nil && h.proxyPool.Contains(t.url) {
					detail, probeErr = h.proxyPool.ProbeOne(c.Request.Context(), t.url, true, policy.ProbeURL, policy.ProbeTimeout)
				} else {
					detail, probeErr = proxy.ProbeURLWithDetail(c.Request.Context(), t.url, policy.ProbeURL, policy.ProbeTimeout)
				}
				errText := ""
				if probeErr != nil {
					errText = probeErr.Error()
				}
				if database != nil {
					db.UpdateProxyNodeProbeResult(database, t.profile, t.url, detail.LatencyMs, detail.ExitIP, detail.DetectedRegion, errText)
				}
			}(tgt)
		}
		wg.Wait()

		migrated, skippedNoHealthy := 0, 0
		if targetProf == activeProf && h.proxyPool != nil && len(targets) > 0 {
			migrated, skippedNoHealthy = h.reconcileProxiesStrictlyHealthy(
				func(u string) bool { return seenURL[u] && !h.proxyPool.IsHealthy(u) },
				activeProf,
			)
		}

		mpEnabled := ResolveMultiportEnabled(database, h.cfg, targetProf)
		allNodes, _, _, _ := h.buildAllProfileNodesView(targetProf, activeProf, mpEnabled)
		probedNodes := make([]proxy.NodeStatus, 0, len(targets))
		for _, n := range allNodes {
			if seenURL[n.URL] {
				probedNodes = append(probedNodes, n)
			}
		}
		if logBuf := h.auditLog(); logBuf != nil {
			logBuf.RecordEvent("/admin/api/v1/proxies/probe", "", "", fmt.Sprintf("scoped_probe_%s_%s_%d", targetProf, sourceFilter, len(probedNodes)), "")
		}
		resp := gin.H{
			"profile":           targetProf,
			"source":            sourceFilter,
			"probed":            len(probedNodes),
			"migrated":          migrated,
			"migration_skipped": skippedNoHealthy,
			"summary":           buildProxySummary(probedNodes),
			"nodes":             probedNodes,
		}
		if skippedNoHealthy > 0 {
			resp["migration_skipped_reason"] = "无健康替代节点，已跳过迁移并保留原绑定"
		}
		c.JSON(http.StatusOK, resp)
		return
	}

	if h.proxyPool == nil {
		c.JSON(http.StatusOK, gin.H{
			"summary": buildProxySummary(nil),
			"nodes":   []proxy.NodeStatus{},
		})
		return
	}
	totals, byProv := h.boundProxyCountsAcrossProviders()
	nodes := h.proxyPool.ProbeAllDetailed(c.Request.Context(), totals, byProv)

	if database != nil {
		for _, n := range nodes {
			nodeProf := strings.TrimSpace(n.Profile)
			if nodeProf == "" {
				nodeProf = activeProf
			}
			db.UpdateProxyNodeProbeResult(database, nodeProf, n.URL, n.LatencyMs, n.ExitIP, n.DetectedRegion, n.LastError)
		}
	}

	migrated, skippedNoHealthy := h.reconcileProxiesStrictlyHealthy(
		func(u string) bool { return !h.proxyPool.IsHealthy(u) },
		activeProf,
	)
	if migrated > 0 {
		totals, byProv = h.boundProxyCountsAcrossProviders()
		nodes = h.proxyPool.SnapshotsWithProviderCounts(totals, byProv)
	}
	if logBuf := h.auditLog(); logBuf != nil {
		action := fmt.Sprintf("probed_%d_migrated_%d", len(nodes), migrated)
		detail := ""
		if skippedNoHealthy > 0 {
			action = fmt.Sprintf("probed_%d_migrated_%d_skipped_no_healthy_%d", len(nodes), migrated, skippedNoHealthy)
			detail = "无健康替代节点，已跳过迁移并保留原绑定"
		}
		logBuf.RecordEvent("/admin/api/v1/proxies/probe", "", "", action, detail)
	}
	resp := gin.H{
		"migrated":          migrated,
		"migration_skipped": skippedNoHealthy,
		"summary":           buildProxySummary(nodes),
		"nodes":             nodes,
	}
	if skippedNoHealthy > 0 {
		resp["migration_skipped_reason"] = "无健康替代节点，已跳过迁移并保留原绑定"
	}
	c.JSON(http.StatusOK, resp)
}

// ListLogs 查询请求与号池运维环形审计日志。
func (h *AdminHandler) ListLogs(c *gin.Context) {
	filter := c.DefaultQuery("filter", "all")
	pathFilter := c.Query("path")
	limit := 100
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 {
			limit = n
		}
	}
	entries, summary := h.auditLog().Query(filter, pathFilter, limit)
	c.JSON(http.StatusOK, gin.H{
		"summary": summary,
		"entries": entries,
	})
}

// ListOpsLogs 返回后台与前端运行期运维日志及统计摘要。
func (h *AdminHandler) ListOpsLogs(c *gin.Context) {
	source := c.DefaultQuery("source", "all")
	level := c.DefaultQuery("level", "all")
	search := c.Query("q")
	limit := 200
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 {
			limit = n
		}
	}
	entries, summary := h.opsLog().Query(opslog.QueryOptions{
		Source: source,
		Level:  level,
		Search: search,
		Limit:  limit,
	})
	c.JSON(http.StatusOK, gin.H{
		"summary": summary,
		"entries": entries,
	})
}

// IngestFrontendLogs 接收前端主动上报的控制台/网络/渲染错误日志。
func (h *AdminHandler) IngestFrontendLogs(c *gin.Context) {
	var req struct {
		Entries []opslog.Entry `json:"entries"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "无效的日志格式"}})
		return
	}
	if len(req.Entries) > 50 {
		req.Entries = req.Entries[:50]
	}
	buf := h.opsLog()
	recorded := 0
	for _, item := range req.Entries {
		if strings.TrimSpace(item.Message) == "" {
			continue
		}
		item.Source = "frontend"
		item.ID = ""
		buf.Record(item)
		recorded++
	}
	c.JSON(http.StatusOK, gin.H{"recorded": recorded})
}

// ClearOpsLogs 清空当前内存中的前后端运维日志缓冲。
func (h *AdminHandler) ClearOpsLogs(c *gin.Context) {
	h.opsLog().Clear()
	c.JSON(http.StatusOK, gin.H{"cleared": true})
}

// ListChromeProfiles 扫描本机 Chrome/Edge 已存在的 Profile 列表（不解密磁盘 Cookies）。
func (h *AdminHandler) ListChromeProfiles(c *gin.Context) {
	providerID := strings.ToLower(strings.TrimSpace(c.Param("provider")))
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	type chromeProfileLister interface {
		ListChromeProfiles() []provider.LocalChromeProfile
	}
	lister, ok := p.(chromeProfileLister)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": fmt.Sprintf("供应商 %s 暂不支持扫描本机 Chrome Profile", providerID)}})
		return
	}
	profiles := lister.ListChromeProfiles()
	targetURL := "https://gemini.google.com/app"
	if providerID == "grok" {
		targetURL = "https://grok.com/"
	}
	cmds := provider.BuildChromeDebugLaunchCommandsForURL("chrome", "", targetURL)
	c.JSON(http.StatusOK, gin.H{
		"provider":                  providerID,
		"profiles":                  profiles,
		"launch_command":            cmds.CMD,
		"launch_command_powershell": cmds.PowerShell,
	})
}

// LaunchDebugChrome 后台一键拉起独立 user-data-dir 且开启远程调试端口的可见 Chrome 窗口。
func (h *AdminHandler) LaunchDebugChrome(c *gin.Context) {
	providerID := strings.ToLower(strings.TrimSpace(c.Param("provider")))
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	type debugChromeLauncher interface {
		LaunchDebugChrome(req provider.GeminiLaunchDebugChromeRequest) (map[string]interface{}, error)
	}
	launcher, ok := p.(debugChromeLauncher)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": fmt.Sprintf("供应商 %s 暂不支持后台拉起调试浏览器", providerID)}})
		return
	}
	var req provider.GeminiLaunchDebugChromeRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}
	result, err := launcher.LaunchDebugChrome(req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	if al := h.auditLog(); al != nil {
		note := "chrome_debug_launch"
		if okFlag, _ := result["ok"].(bool); !okFlag {
			note = "chrome_debug_launch_failed"
		}
		al.RecordEvent("/admin/api/v1/providers/"+providerID+"/launch-debug-chrome", "", "", note, "")
	}
	c.JSON(http.StatusOK, gin.H{
		"provider": providerID,
		"result":   result,
	})
}

// ExtractFromChromeCDP 通过本机 Chrome 远程调试端口或选定 Profile 提取登录态并入池。
func (h *AdminHandler) ExtractFromChromeCDP(c *gin.Context) {
	providerID := strings.ToLower(strings.TrimSpace(c.Param("provider")))
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return
	}
	type chromeCDPExtractor interface {
		ExtractFromChromeCDP(req provider.GeminiCDPExtractRequest) (map[string]interface{}, error)
	}
	extractor, ok := p.(chromeCDPExtractor)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": fmt.Sprintf("供应商 %s 暂不支持 CDP 浏览器提取", providerID)}})
		return
	}
	var req provider.GeminiCDPExtractRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}
	result, err := extractor.ExtractFromChromeCDP(req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	if al := h.auditLog(); al != nil {
		email, _ := result["email"].(string)
		note := "chrome_cdp_extract"
		if okFlag, _ := result["ok"].(bool); !okFlag {
			note = "chrome_cdp_extract_failed"
		}
		al.RecordEvent("/admin/api/v1/providers/"+providerID+"/extract-cdp", email, "", note, "")
	}
	c.JSON(http.StatusOK, gin.H{
		"provider": providerID,
		"result":   result,
		"stats":    p.Stats(),
	})
}

// ExportAccounts 导出指定供应商账号池（支持 chatgpt 与实现了 PoolExporter 接口的供应商，默认脱敏密钥）。
func (h *AdminHandler) ExportAccounts(c *gin.Context) {
	providerID := strings.ToLower(strings.TrimSpace(c.Param("provider")))
	format := strings.ToLower(strings.TrimSpace(c.DefaultQuery("format", "sub2api_json")))
	includeSecrets := c.Query("include_secrets") == "true" || c.Query("include_secrets") == "1"
	download := c.Query("download") == "true" || c.Query("download") == "1"

	if providerID != "chatgpt" {
		p, ok := h.registry.Get(providerID)
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
			return
		}
		exporter, ok := p.(provider.PoolExporter)
		if !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": fmt.Sprintf("当前不支持导出 %s 供应商号池", providerID)}})
			return
		}
		filename, contentType, body, redacted, err := exporter.ExportPool(format, includeSecrets)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
			return
		}
		if redacted {
			c.Header("X-Secrets-Redacted", "true")
		}
		if download && filename != "" {
			c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		}
		c.Data(http.StatusOK, contentType, body)
		return
	}
	pool := h.accountPool()
	if pool == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"message": "号池运行时未初始化"}})
		return
	}

	switch format {
	case "sub2api_json":
		bundle := accounts.BuildSub2APIJSON(pool.AllPersistentAccounts(), includeSecrets)
		if download {
			c.Header("Content-Disposition", `attachment; filename="ai_web_free_sub2api.json"`)
		}
		c.JSON(http.StatusOK, bundle)

	case "access_tokens":
		tokens := pool.ExportAccessTokens()
		body := strings.Join(tokens, "\n")
		if len(tokens) > 0 {
			body += "\n"
		}
		if download {
			c.Header("Content-Disposition", `attachment; filename="access_tokens.txt"`)
		}
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(body))

	case "kami":
		kamiAccts := pool.ExportKamiAccounts()
		var body string
		if includeSecrets {
			body = accounts.FormatKamiLines(kamiAccts)
		} else {
			c.Header("X-Secrets-Redacted", "true")
			var b strings.Builder
			for _, ka := range kamiAccts {
				b.WriteString(ka.Email)
				b.WriteString("----******----******\n")
			}
			body = b.String()
		}
		if download {
			c.Header("Content-Disposition", `attachment; filename="kami_accounts.txt"`)
		}
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(body))

	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "不支持的导出格式: " + format}})
	}
}

func respondAdminModelsCatalog(
	c *gin.Context,
	upstreamSlugs []string,
	source string,
	cachedAt time.Time,
	warning string,
) {
	seen := make(map[string]bool, len(upstreamSlugs)+20)
	data := make([]gin.H, 0, len(upstreamSlugs)+20)
	upstreamCount := 0
	for _, raw := range upstreamSlugs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		upstreamCount++
		data = append(data, gin.H{
			"id":       id,
			"object":   "model",
			"owned_by": "openai",
			"created":  0,
			"source":   "upstream",
		})
	}
	payload := gin.H{
		"object":         "list",
		"source":         source,
		"upstream_count": upstreamCount,
		"data":           data,
	}
	if !cachedAt.IsZero() {
		payload["cached_at"] = cachedAt.Format(time.RFC3339)
	}
	if strings.TrimSpace(warning) != "" {
		payload["warning"] = warning
	}
	c.JSON(http.StatusOK, payload)
}

func (h *AdminHandler) syncDynamicModelCatalogs(reqCtx context.Context, pool *accounts.Pool, force bool) (bool, string) {
	if h.registry == nil {
		return false, ""
	}
	refreshed := false
	warnings := make([]string, 0)
	probeTimeout := 2500 * time.Millisecond
	if force {
		probeTimeout = 8 * time.Second
	}
	for _, descriptor := range h.registry.ListDescriptors() {
		plugin, ok := h.registry.Get(descriptor.ID)
		if !ok || plugin == nil {
			continue
		}
		catalog, ok := plugin.(provider.ModelCatalogProvider)
		if !ok {
			continue
		}
		if plugin.Stats().Active == 0 {
			if pool != nil {
				pool.RecordProviderModelsAt(descriptor.ID, nil, time.Time{})
			}
			continue
		}
		cached := catalog.CachedModels()
		if len(cached) > 0 && !force {
			if pool != nil {
				pool.RecordProviderModelsAt(descriptor.ID, cached, catalog.ModelsCachedAt())
			}
			continue
		}
		ctx, cancel := context.WithTimeout(reqCtx, probeTimeout)
		models, err := catalog.RefreshModels(ctx)
		cachedAt := catalog.ModelsCachedAt()
		cancel()
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %v", descriptor.Name, err))
			continue
		}
		if pool != nil {
			pool.RecordProviderModelsAt(descriptor.ID, models, cachedAt)
		}
		refreshed = true
	}
	return refreshed, strings.Join(warnings, "; ")
}

// ListModelsCatalog 返回动态获取并池级缓存的模型目录（支持 ?refresh=true 强制重新拉取）。
func (h *AdminHandler) ListModelsCatalog(c *gin.Context) {
	forceRefresh := c.Query("refresh") == "true" || c.Query("refresh") == "1"
	reqCtx := c.Request.Context()
	pool := h.accountPool()
	hadChatGPTCache := false
	if pool != nil {
		if models, _ := pool.ProviderModels("chatgpt"); len(models) > 0 {
			hadChatGPTCache = true
		}
	}
	dynamicRefreshed, dynamicWarning := h.syncDynamicModelCatalogs(reqCtx, pool, forceRefresh)

	if dynamicRefreshed && hadChatGPTCache && pool != nil {
		if cached, cachedAt := pool.CachedModels(); len(cached) > 0 {
			respondAdminModelsCatalog(c, cached, "cache", cachedAt, dynamicWarning)
			return
		}
	}
	if !forceRefresh && !dynamicRefreshed && pool != nil {
		if cached, cachedAt := pool.CachedModels(); len(cached) > 0 {
			respondAdminModelsCatalog(c, cached, "cache", cachedAt, dynamicWarning)
			return
		}
	}

	var lastErr string
	if pool != nil {
		if !forceRefresh {
			h.modelsProbeMu.Lock()
			inFailCooldown := !h.lastModelsProbeFailAt.IsZero() && time.Since(h.lastModelsProbeFailAt) < 60*time.Second
			cachedFailErr := h.lastModelsProbeErr
			h.modelsProbeMu.Unlock()
			if inFailCooldown {
				if cachedFailErr == "" {
					cachedFailErr = "上游模型目录近期探测失败，已快速降级返回"
				}
				respondAdminModelsCatalog(c, nil, "fallback", time.Time{}, joinModelWarnings(dynamicWarning, cachedFailErr))
				return
			}
		}
		const maxProbeAccounts = 3
		probeBudget := 2500 * time.Millisecond
		if forceRefresh {
			probeBudget = 8 * time.Second
		}
		deadline := time.Now().Add(probeBudget)
		attempts := 0
		excluded := make(map[string]bool)
		timedOut := false
		for _, kind := range []accounts.AccountType{accounts.TypeFree, accounts.TypePUID} {
			for attempts < maxProbeAccounts && !timedOut {
				remaining := time.Until(deadline)
				if remaining <= 0 {
					lastErr = "上游模型目录探测超时，已快速返回"
					timedOut = true
					break
				}
				acct, err := pool.AcquireForCapability(kind, "", excluded)
				if err != nil || acct == nil {
					break
				}
				excluded[acct.ID] = true
				attempts++
				if acct.Client == nil {
					_ = acct.InitClient()
				}
				type listRes struct {
					models []chatgpt.Model
					status int
					err    error
				}
				ch := make(chan listRes, 1)
				go func(a *accounts.Account) {
					m, st, e := chatgpt.ListModels(a.Client, a)
					ch <- listRes{models: m, status: st, err: e}
				}(acct)

				timer := time.NewTimer(remaining)
				var models []chatgpt.Model
				var status int
				var listErr error
				select {
				case res := <-ch:
					timer.Stop()
					models, status, listErr = res.models, res.status, res.err
				case <-reqCtx.Done():
					timer.Stop()
					lastErr = "请求已取消"
					timedOut = true
				case <-timer.C:
					lastErr = "上游模型目录探测超时，已快速返回"
					timedOut = true
				}
				if timedOut {
					break
				}
				if listErr == nil {
					slugs := make([]string, 0, len(models))
					seen := make(map[string]bool, len(models))
					for _, m := range models {
						id := strings.TrimSpace(m.Slug)
						if id != "" && !seen[id] {
							seen[id] = true
							slugs = append(slugs, id)
						}
					}
					if len(slugs) > 0 {
						h.modelsProbeMu.Lock()
						h.lastModelsProbeFailAt = time.Time{}
						h.lastModelsProbeErr = ""
						h.modelsProbeMu.Unlock()
						pool.RecordAccountModels(acct.ID, slugs)
						if cached, _ := pool.CachedModels(); len(cached) > 0 {
							slugs = cached
						}
						respondAdminModelsCatalog(c, slugs, "live", time.Now(), dynamicWarning)
						return
					}
					lastErr = "上游返回空模型列表"
					continue
				}
				lastErr = fmt.Sprintf("HTTP %d: %v", status, listErr)
				if status == http.StatusUnauthorized {
					pool.ReportFailure(acct)
				}
			}
			if timedOut {
				break
			}
		}
		if lastErr != "" {
			h.modelsProbeMu.Lock()
			h.lastModelsProbeFailAt = time.Now()
			h.lastModelsProbeErr = lastErr
			h.modelsProbeMu.Unlock()
		}
		if cached, cachedAt := pool.CachedModels(); len(cached) > 0 {
			respondAdminModelsCatalog(c, cached, "cache", cachedAt, joinModelWarnings(dynamicWarning, lastErr))
			return
		}
	}

	if lastErr == "" {
		lastErr = "当前无可用登录态账号，未返回静态模型目录"
	}
	respondAdminModelsCatalog(c, nil, "fallback", time.Time{}, joinModelWarnings(dynamicWarning, lastErr))
}

func joinModelWarnings(values ...string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, "; ")
}
