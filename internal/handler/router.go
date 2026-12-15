package handler

import (
	"context"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"ai-web-free/httpclient/bogdanfinn"
	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/chatgpt"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/drama"
	"ai-web-free/internal/gatewaykeys"
	"ai-web-free/internal/health"
	"ai-web-free/internal/opslog"
	"ai-web-free/internal/promptplaza"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
	"ai-web-free/internal/storage"
	"ai-web-free/internal/vectorstore"
	"ai-web-free/middlewares"
	"ai-web-free/web"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func stripAdminAuthorizationHeader(c *gin.Context) {
	// 清除管理台 Bearer 头，避免后续号池解析把 ADMIN_TOKEN 误当成上游 ChatGPT 令牌。
	c.Request.Header.Del("Authorization")
	c.Next()
}

func optionsHandler(c *gin.Context) {
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Access-Control-Allow-Methods", "POST")
	c.Header("Access-Control-Allow-Headers", "*")
	c.JSON(200, gin.H{
		"message": "pong",
	})
}

// RouterDeps 聚合 RegisterRouterWithDeps 所需的运行时依赖。
type RouterDeps struct {
	AccountPool       *accounts.Pool
	ProxyPool         *proxy.Pool
	Registry          *provider.Registry
	Config            *config.Config
	KamiWorker        *provider.KamiRenewWorker
	AuditLog          *audit.RingBuffer
	OpsLog            *opslog.Buffer
	PromptPlaza       *promptplaza.Manager
	DB                *gorm.DB
	SyncEngine        *db.SyncEngine
	StorageEngine     storage.StorageEngine
	VectorStore       vectorstore.VectorStore
	HealthTracker     *health.Tracker
	RuntimeController *RuntimeController
	// GatewayKeys 网关 API Key / 分组存储；为空时基于 DB 自动创建。
	GatewayKeys *gatewaykeys.Store
}

func RegisterRouter(accountPool *accounts.Pool, proxyPool *proxy.Pool, registry *provider.Registry, cfg *config.Config) *gin.Engine {
	return RegisterRouterWithDeps(RouterDeps{
		AccountPool: accountPool,
		ProxyPool:   proxyPool,
		Registry:    registry,
		Config:      cfg,
	})
}

func RegisterRouterWithDeps(deps RouterDeps) *gin.Engine {
	accountPool := deps.AccountPool
	proxyPool := deps.ProxyPool
	registry := deps.Registry
	cfg := deps.Config

	opsLogBuf := deps.OpsLog
	if opsLogBuf == nil {
		opsLogBuf = opslog.Global()
	}

	if deps.Registry != nil && deps.AuditLog != nil {
		if mp, ok := deps.Registry.Get("meta_muse"); ok {
			if museProv, ok := mp.(*provider.MetaMuseProvider); ok && museProv != nil {
				museProv.SetAuditLogger(deps.AuditLog)
			}
		}
	}

	rt := &GatewayRuntime{
		AccountPool:       accountPool,
		ProxyPool:         proxyPool,
		KamiWorker:        deps.KamiWorker,
		AuditLog:          deps.AuditLog,
		OpsLog:            opsLogBuf,
		PromptPlaza:       deps.PromptPlaza,
		Config:            cfg,
		DB:                deps.DB,
		SyncEngine:        deps.SyncEngine,
		StorageEngine:     deps.StorageEngine,
		VectorStore:       deps.VectorStore,
		HealthTracker:     deps.HealthTracker,
		RuntimeController: deps.RuntimeController,
	}
	if rt.VectorStore == nil {
		rt.VectorStore = vectorstore.NewMemoryVectorStore()
	}
	if rt.PromptPlaza == nil {
		var proxyFn promptplaza.ProxyFunc
		if proxyPool != nil {
			proxyFn = proxyPool.Allocate
		}
		var persistFile string
		if cfg != nil {
			persistFile = cfg.PromptPlazaFile
		}
		rt.PromptPlaza = promptplaza.NewManager(promptplaza.Options{
			PersistFile:  persistFile,
			ProxyFunc:    proxyFn,
			ChatExecutor: NewPoolChatExecutor(rt, accountPool, cfg, registry),
		})
	}
	chatHandler := NewChatHandler(accountPool, cfg)
	imageHandler := NewImageHandler(accountPool, cfg)
	audioHandler := NewAudioHandler(accountPool, cfg)
	authHandler := NewAuthHandler(accountPool)
	modelsHandler := NewModelsHandler(accountPool, cfg)
	adminHandler := NewAdminHandler(registry, proxyPool, cfg)
	galleryHandler := NewGalleryHandler(rt.DB, rt.StorageEngine)
	workLineageHandler := NewWorkLineageHandler(rt.DB)
	chatWorkbenchHandler := NewChatWorkbenchHandler(rt.DB, rt.VectorStore)
	chatHandler.SetRuntime(rt)
	imageHandler.SetRuntime(rt)
	audioHandler.SetRuntime(rt)
	adminHandler.SetRuntime(rt)
	chatHandler.SetRegistry(registry)
	audioHandler.SetRegistry(registry)
	imageHandler.SetRegistry(registry)
	modelsHandler.SetRegistry(registry)
	videoHandler := NewVideoHandler(registry, deps.AuditLog)
	videoHandler.SetStorageEngine(rt.StorageEngine)
	adminHandler.SetVideoHandler(videoHandler)
	mediaLibraryHandler := NewMediaLibraryHandler(audioHandler, galleryHandler, videoHandler, rt.StorageEngine)
	assetVaultHandler := NewAssetVaultHandler(rt.DB, rt.StorageEngine, rt.PromptPlaza, videoHandler, audioHandler)
	assetVaultHandler.SetGatewayDeps(rt, accountPool, cfg, registry)
	adminHandler.SetAssetVaultHandler(assetVaultHandler)
	dramaHandler := NewDramaHandler(rt.DB, accountPool, registry, rt.StorageEngine)
	dramaHandler.SetAssetVault(assetVaultHandler)
	dramaHandler.SetGalleryHandler(galleryHandler)
	adminHandler.SetDramaHandler(dramaHandler)
	dramaExecutor := NewGatewayDramaExecutor(
		rt.DB, accountPool, registry, rt.StorageEngine,
		imageHandler, audioHandler, videoHandler,
		NewPoolChatExecutor(rt, accountPool, cfg, registry),
	)
	dramaExecutor.SetGalleryHandler(galleryHandler)
	dramaExecutor.SetAssetVault(assetVaultHandler)
	dramaEngine := drama.NewEngine(rt.DB, dramaExecutor, dramaExecutor.AvailableImageConcurrency)
	dramaHandler.SetEngine(dramaEngine)
	dramaEngine.ResumeInterruptedRuns(context.Background())
	mcpHandler := NewMCPHandler(MCPDeps{
		Admin:        adminHandler,
		Drama:        dramaHandler,
		Gallery:      galleryHandler,
		Image:        imageHandler,
		Audio:        audioHandler,
		Video:        videoHandler,
		MediaLibrary: mediaLibraryHandler,
		ChatWork:     chatWorkbenchHandler,
		Assets:       assetVaultHandler,
		OpsLog:       opsLogBuf,
	})
	rt.MCPRegistry = mcpHandler.Registry()

	// 异步预热基础前置参数（DPL、BasicCookies 等），避免阻塞服务端口监听
	proxyUrl := cfg.ProxyURL
	if proxyUrl == "" {
		proxyUrl = cfg.HTTPProxy
	}
	client := bogdanfinn.NewStdClient()
	go chatgpt.GetDpl(client, proxyUrl)

	router := gin.Default()
	router.Use(middlewares.Cors)
	router.Use(gzipMiddleware())
	router.Use(func(c *gin.Context) {
		c.Next()
		status := c.Writer.Status()
		if status >= 500 || len(c.Errors) > 0 {
			level := "error"
			if status < 500 {
				level = "warn"
			}
			detail := c.Errors.String()
			opsLogBuf.Record(opslog.Entry{
				Source:  "backend",
				Level:   level,
				Module:  "http",
				Message: c.Request.Method + " " + c.Request.URL.Path + " -> " + http.StatusText(status),
				Detail:  detail,
			})
		}
	})

	// ─── 内嵌 Thesys OpenUI React 构建产物 (web/dist) ─────────────
	distFS, err := fs.Sub(web.StaticFS, "dist")
	if err == nil {
		fileServer := http.FileServer(http.FS(distFS))
		serveIndex := func(c *gin.Context) {
			indexData, readErr := fs.ReadFile(distFS, "index.html")
			if readErr != nil {
				if c.Request.Method == http.MethodHead {
					c.Header("Content-Type", "application/json; charset=utf-8")
					c.Status(http.StatusOK)
					return
				}
				c.JSON(http.StatusOK, gin.H{"message": "Hello, world!"})
				return
			}
			c.Header("Cache-Control", "no-cache")
			if c.Request.Method == http.MethodHead {
				c.Header("Content-Type", "text/html; charset=utf-8")
				c.Header("Content-Length", strconv.Itoa(len(indexData)))
				c.Status(http.StatusOK)
				return
			}
			c.Data(http.StatusOK, "text/html; charset=utf-8", indexData)
		}
		serveRoot := func(c *gin.Context) {
			if strings.Contains(c.GetHeader("Accept"), "application/json") {
				if c.Request.Method == http.MethodHead {
					c.Header("Content-Type", "application/json; charset=utf-8")
					c.Status(http.StatusOK)
					return
				}
				c.JSON(200, gin.H{"message": "Hello, world!", "service": "ai-web-free"})
				return
			}
			serveIndex(c)
		}
		router.GET("/", serveRoot)
		router.HEAD("/", serveRoot)
		router.GET("/index.html", serveIndex)
		router.HEAD("/index.html", serveIndex)
		serveAssets := func(c *gin.Context) {
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
			fileServer.ServeHTTP(c.Writer, c.Request)
		}
		router.GET("/assets/*filepath", serveAssets)
		router.HEAD("/assets/*filepath", serveAssets)
		serveSamples := func(c *gin.Context) {
			c.Header("Cache-Control", "public, max-age=604800")
			fileServer.ServeHTTP(c.Writer, c.Request)
		}
		router.GET("/samples/*filepath", serveSamples)
		router.HEAD("/samples/*filepath", serveSamples)
	} else {
		router.GET("/", func(c *gin.Context) { c.JSON(200, gin.H{"message": "Hello, world!"}) })
	}

	router.GET("/ping", func(c *gin.Context) { c.JSON(200, gin.H{"message": "pong"}) })
	router.GET("/health", adminHandler.PublicHealth)
	router.GET("/healthz", adminHandler.PublicHealth)

	// ─── 管理端 Admin APIs (/admin/api/v1/*) ───────────────────────
	adminToken := ""
	if cfg != nil {
		adminToken = cfg.AdminToken
	}
	gwStore := deps.GatewayKeys
	if gwStore == nil {
		secret := os.Getenv("GATEWAY_KEY_SECRET")
		if secret == "" {
			secret = adminToken
		}
		var err error
		if gwStore, err = gatewaykeys.NewStore(deps.DB, secret); err != nil {
			log.Printf("[Gateway] API Key store init failed: %v", err)
		}
	}
	adminGroup := router.Group("/admin/api/v1")
	adminGroup.Use(middlewares.AdminAuthorization(adminToken))
	{
		adminGroup.GET("/auth/status", adminHandler.AuthStatus)
		if gwStore != nil {
			gw := NewGatewayKeysHandler(gwStore)
			adminGroup.GET("/gateway/groups", gw.ListGroups)
			adminGroup.POST("/gateway/groups", gw.CreateGroup)
			adminGroup.PUT("/gateway/groups/:id", gw.UpdateGroup)
			adminGroup.DELETE("/gateway/groups/:id", gw.DeleteGroup)
			adminGroup.GET("/gateway/keys", gw.ListKeys)
			adminGroup.POST("/gateway/keys", gw.CreateKey)
			adminGroup.PUT("/gateway/keys/:id", gw.UpdateKey)
			adminGroup.DELETE("/gateway/keys/:id", gw.DeleteKey)
			adminGroup.GET("/gateway/keys/:id/secret", gw.RevealKey)
		}
		adminGroup.GET("/overview", adminHandler.Overview)
		adminGroup.GET("/system/status", adminHandler.SystemStatus)
		adminGroup.GET("/db/sync/status", adminHandler.DBSyncStatus)
		adminGroup.POST("/db/sync/trigger", adminHandler.TriggerDBSync)
		adminGroup.GET("/models", adminHandler.ListModelsCatalog)
		adminGroup.GET("/diagnostics", adminHandler.Diagnostics)
		adminGroup.POST("/diagnostics/repair", adminHandler.ExecuteDiagnosticRepair)
		adminGroup.GET("/logs", adminHandler.ListLogs)
		adminGroup.GET("/ops-logs", adminHandler.ListOpsLogs)
		adminGroup.POST("/ops-logs/frontend", adminHandler.IngestFrontendLogs)
		adminGroup.DELETE("/ops-logs", adminHandler.ClearOpsLogs)
		adminGroup.GET("/proxies", adminHandler.ListProxies)
		adminGroup.POST("/proxies/probe", adminHandler.ProbeProxies)
		adminGroup.POST("/proxies/reset-cooling", adminHandler.ResetAllCoolingProxies)
		adminGroup.POST("/proxies/profile", adminHandler.SwitchProxyProfile)
		adminGroup.POST("/proxies/profiles", adminHandler.CreateCustomProxyProfile)
		adminGroup.DELETE("/proxies/profiles/:profile", adminHandler.DeleteCustomProxyProfile)
		adminGroup.POST("/proxies/clash-sync", adminHandler.SyncClashProxies)
		adminGroup.POST("/proxies/multiport/toggle", adminHandler.ToggleMultiportProxies)
		adminGroup.GET("/proxies/mihomo/status", adminHandler.GetMihomoStatus)
		adminGroup.POST("/proxies/mihomo/start", adminHandler.StartMihomo)
		adminGroup.PUT("/proxies/mihomo/selection", adminHandler.SelectMihomoDeployment)
		adminGroup.POST("/proxies/nodes", adminHandler.CreateProxyNode)
		adminGroup.PUT("/proxies/nodes/:id", adminHandler.UpdateProxyNode)
		adminGroup.PATCH("/proxies/nodes/:id", adminHandler.UpdateProxyNode)
		adminGroup.DELETE("/proxies/nodes/:id", adminHandler.DeleteProxyNode)
		adminGroup.POST("/proxies/nodes/:id/probe", adminHandler.ProbeSingleProxyNode)
		adminGroup.POST("/proxies/nodes/:id/reset", adminHandler.ResetSingleProxyNode)
		adminGroup.POST("/proxies", adminHandler.UpdateProxies)
		adminGroup.GET("/settings", adminHandler.GetSystemSettings)
		adminGroup.PUT("/settings", adminHandler.UpdateSystemSettings)
		adminGroup.DELETE("/settings", adminHandler.DeleteSystemSettingOverride)
		adminGroup.POST("/settings/reveal", adminHandler.RevealSystemSetting)
		adminGroup.GET("/settings/export", adminHandler.ExportSystemSettings)
		adminGroup.GET("/providers", adminHandler.ListProviders)
		adminGroup.GET("/providers/:provider/stats", adminHandler.ProviderStats)
		adminGroup.GET("/providers/:provider/accounts", adminHandler.ListAccounts)
		adminGroup.GET("/providers/:provider/pool/image-quota/events", adminHandler.StreamImageQuota)
		adminGroup.POST("/providers/:provider/accounts/bulk-proxy", adminHandler.BulkUpdateAccountProxy)
		adminGroup.POST("/providers/:provider/accounts/bulk-action", adminHandler.BulkAccountAction)
		adminGroup.POST("/providers/:provider/accounts/clean-banned", adminHandler.CleanBannedAccounts)
		adminGroup.GET("/providers/:provider/accounts/bulk-action/task", adminHandler.GetBulkActionTaskHandler)
		adminGroup.POST("/providers/:provider/accounts/bulk-action/cancel", adminHandler.CancelBulkActionTaskHandler)
		adminGroup.GET("/providers/:provider/export", adminHandler.ExportAccounts)
		adminGroup.GET("/providers/:provider/chrome-profiles", adminHandler.ListChromeProfiles)
		adminGroup.POST("/providers/:provider/launch-debug-chrome", adminHandler.LaunchDebugChrome)
		adminGroup.POST("/providers/:provider/extract-cdp", adminHandler.ExtractFromChromeCDP)
		adminGroup.POST("/providers/:provider/accounts/extract-chrome", adminHandler.ExtractFromChromeCDP)
		adminGroup.POST("/providers/:provider/accounts/import", adminHandler.ImportAccounts)
		adminGroup.POST("/providers/:provider/accounts/kami-login", adminHandler.LoginKamiAccounts)
		adminGroup.POST("/providers/:provider/accounts/kami-login/cancel", adminHandler.CancelKamiLogin)
		adminGroup.GET("/providers/:provider/accounts/kami-login/tasks/:taskID", adminHandler.KamiLoginTask)
		adminGroup.POST("/providers/:provider/signup", adminHandler.StartSignup)
		adminGroup.GET("/providers/:provider/signup/tasks/:taskID", adminHandler.SignupTask)
		adminGroup.POST("/providers/:provider/signup/cancel", adminHandler.CancelSignup)
		adminGroup.POST("/providers/:provider/tasks/dismiss", adminHandler.DismissTask)
		adminGroup.GET("/providers/:provider/accounts/:id/login-helper", adminHandler.AccountLoginHelper)
		adminGroup.POST("/providers/:provider/accounts/:id/action", adminHandler.AccountAction)
		adminGroup.GET("/providers/:provider/accounts/:id/model-permissions", adminHandler.ListAccountModelPermissions)
		adminGroup.POST("/providers/:provider/accounts/:id/model-permissions", adminHandler.UpdateAccountModelPermissions)
		adminGroup.GET("/providers/:provider/accounts/:id/muse-chat/sessions", adminHandler.MuseChatListSessions)
		adminGroup.GET("/providers/:provider/accounts/:id/muse-chat/messages", adminHandler.MuseChatFetchMessages)
		adminGroup.GET("/providers/:provider/accounts/:id/muse-chat/anchor-context", adminHandler.MuseChatAnchorContext)
		adminGroup.POST("/providers/:provider/accounts/:id/muse-chat/send", adminHandler.MuseChatSendMessage)
		adminGroup.GET("/providers/:provider/accounts/:id/muse-chat/tasks/:taskID", adminHandler.MuseChatGetTask)
		adminGroup.POST("/providers/:provider/accounts/:id/muse-chat/video", adminHandler.MuseChatMaterializeVideo)
		adminGroup.POST("/providers/:provider/accounts/:id/muse-chat/confirm", adminHandler.MuseChatConfirm)
		adminGroup.POST("/providers/:provider/accounts/:id/muse-chat/close", adminHandler.MuseChatCloseSession)
		adminGroup.GET("/providers/:provider/accounts/:id/muse-chat/bindings", adminHandler.MuseChatListBindings)
		adminGroup.POST("/providers/:provider/accounts/:id/muse-chat/sidechats", adminHandler.MuseChatCreateSideChat)
		adminGroup.POST("/providers/:provider/accounts/:id/muse-chat/bindings/:bindingID/archive", adminHandler.MuseChatArchiveBinding)
		adminGroup.POST("/providers/:provider/accounts/:id/muse-chat/bindings/:bindingID/rollover", adminHandler.MuseChatRolloverBinding)
		adminGroup.GET("/providers/:provider/accounts/:id/muse-chat/workspace/files", adminHandler.MuseChatListWorkspaceFiles)
		adminGroup.POST("/providers/:provider/accounts/:id/muse-chat/workspace/sync", adminHandler.MuseChatWorkspaceSync)
		adminGroup.POST("/providers/:provider/pool/rebalance", adminHandler.RebalancePool)
		adminGroup.POST("/providers/:provider/pool/probe-all", adminHandler.ProbeAllAccounts)
		adminGroup.GET("/prompts", adminHandler.ListPrompts)
		adminGroup.POST("/prompts/sync", adminHandler.SyncPrompts)
		adminGroup.POST("/prompts/expand", adminHandler.ExpandPrompt)
		adminGroup.POST("/prompts/video-expand", adminHandler.ExpandVideoPrompt)

		// 图像工坊作品画廊
		adminGroup.GET("/gallery", galleryHandler.ListWorks)
		adminGroup.POST("/gallery", galleryHandler.SaveWork)
		adminGroup.POST("/gallery/batch-migrate", galleryHandler.BatchMigrate)
		adminGroup.PUT("/gallery/:id/metadata", galleryHandler.UpdateMetadata)
		adminGroup.PUT("/gallery/:id/favorite", galleryHandler.ToggleFavorite)
		adminGroup.DELETE("/gallery/:id", galleryHandler.DeleteWork)
		adminGroup.DELETE("/gallery", galleryHandler.ClearWorks)

		// 跨媒体作品聚合与单作品血缘查询（ADR-0027 只读接口）
		adminGroup.GET("/works/projects", workLineageHandler.ListProjectCollections)
		adminGroup.GET("/works/projects/:project_id", workLineageHandler.GetProjectWorks)
		adminGroup.GET("/works/:kind/:id/lineage", workLineageHandler.GetWorkLineage)

		// AI Copilot 会话历史持久化（旧版兼容接口）
		adminGroup.GET("/chat/messages", galleryHandler.ListChatMessages)
		adminGroup.POST("/chat/messages", galleryHandler.SaveChatMessages)
		adminGroup.DELETE("/chat/messages", galleryHandler.ClearChatMessages)

		// 专业 AI 对话工作台（多会话、预设、全文检索与导入导出）
		adminGroup.GET("/chat/conversations", chatWorkbenchHandler.ListConversations)
		adminGroup.POST("/chat/conversations", chatWorkbenchHandler.CreateConversation)
		adminGroup.GET("/chat/conversations/:id", chatWorkbenchHandler.GetConversation)
		adminGroup.PATCH("/chat/conversations/:id", chatWorkbenchHandler.UpdateConversation)
		adminGroup.DELETE("/chat/conversations/:id", chatWorkbenchHandler.DeleteConversation)
		adminGroup.POST("/chat/conversations/:id/messages", chatWorkbenchHandler.SaveConversationMessages)
		adminGroup.POST("/chat/conversations/:id/messages/append", chatWorkbenchHandler.AppendConversationMessage)
		adminGroup.DELETE("/chat/conversations/:id/messages/:msg_id", chatWorkbenchHandler.DeleteConversationMessage)
		adminGroup.GET("/chat/conversations/:id/export", chatWorkbenchHandler.ExportConversation)
		adminGroup.POST("/chat/conversations/import", chatWorkbenchHandler.ImportConversations)
		adminGroup.GET("/chat/search", chatWorkbenchHandler.SearchChat)
		adminGroup.GET("/chat/presets", chatWorkbenchHandler.ListPresets)
		adminGroup.GET("/chat/presets/:id/versions", chatWorkbenchHandler.PresetVersions)
		adminGroup.POST("/chat/presets", chatWorkbenchHandler.SavePreset)
		adminGroup.DELETE("/chat/presets/:id", chatWorkbenchHandler.DeletePreset)

		// 提示词广场收藏持久化
		adminGroup.GET("/prompts/favorites", galleryHandler.ListPromptFavorites)
		adminGroup.POST("/prompts/favorites/toggle", galleryHandler.TogglePromptFavorite)
		adminGroup.POST("/prompts/favorites/sync", galleryHandler.SyncPromptFavorites)

		// 多模态音频与视频任务运维
		adminGroup.GET("/multimodal/video-tasks", videoHandler.ListTasks)
		adminGroup.POST("/multimodal/video-tasks/:id/rescue", videoHandler.RescueTask)
		adminGroup.DELETE("/multimodal/video-tasks/:id", videoHandler.DeleteTask)
		adminGroup.DELETE("/multimodal/video-tasks", videoHandler.ClearTasks)
		adminGroup.GET("/multimodal/audio-history", audioHandler.ListAudioHistory)
		adminGroup.GET("/providers/channels", adminHandler.ListChannels)

		// 短剧工坊无限画布：能力矩阵、工程持久化与同源媒体缓存
		adminGroup.GET("/drama/capabilities", dramaHandler.Capabilities)
		adminGroup.GET("/drama/projects", dramaHandler.ListProjects)
		adminGroup.POST("/drama/projects", dramaHandler.SaveProject)
		adminGroup.GET("/drama/projects/:id", dramaHandler.GetProject)
		adminGroup.PUT("/drama/projects/:id", dramaHandler.SaveProject)
		adminGroup.PATCH("/drama/projects/:id", dramaHandler.PatchProject)
		adminGroup.DELETE("/drama/projects/:id", dramaHandler.DeleteProject)
		adminGroup.POST("/drama/projects/:id/runs", dramaHandler.StartRun)
		adminGroup.GET("/drama/projects/:id/runs", dramaHandler.ListRuns)
		adminGroup.GET("/drama/projects/:id/runs/:rid", dramaHandler.GetRun)
		adminGroup.GET("/drama/projects/:id/runs/:rid/events", dramaHandler.StreamRunEvents)
		adminGroup.POST("/drama/projects/:id/nodes/:nodeKey/lock", dramaHandler.LockNode)
		adminGroup.POST("/drama/projects/:id/nodes/:nodeKey/unlock", dramaHandler.UnlockNode)
		adminGroup.POST("/drama/projects/:id/nodes/:nodeKey/retry", dramaHandler.RetryNode)
		adminGroup.POST("/drama/projects/:id/assets/select", dramaHandler.SelectProjectAsset)
		adminGroup.POST("/drama/projects/:id/assets/prune", dramaHandler.PruneProjectAssets)
		adminGroup.POST("/drama/projects/:id/validate", dramaHandler.ValidateProjectHTTP)
		adminGroup.GET("/drama/projects/:id/validate", dramaHandler.ValidateProjectHTTP)
		adminGroup.POST("/drama/projects/:id/export-mp4", dramaHandler.ExportProjectMP4HTTP)
		adminGroup.POST("/drama/projects/:id/export-jianying", dramaHandler.ExportProjectJianyingDraftHTTP)
		adminGroup.POST("/drama/mcp", mcpHandler.HandleDramaMCP)
		adminGroup.POST("/drama/media/cache", dramaHandler.CacheMedia)

		// 统一 MCP 网关与内部 Copilot 工具桥（支持 ?scope=ops|studio|drama|all 与 ?mode=readonly|full）
		adminGroup.POST("/mcp", mcpHandler.HandleMCP)
		adminGroup.GET("/mcp/openai-tools", mcpHandler.ListOpenAITools)
		adminGroup.POST("/mcp/execute", mcpHandler.ExecuteInternalTool)

		// Chat Copilot 网页媒体爬虫与跨工坊系统资产库复用
		adminGroup.POST("/media/crawl", mediaLibraryHandler.CrawlMedia)
		adminGroup.POST("/media/crawl-import", mediaLibraryHandler.ImportCrawledMedia)
		adminGroup.GET("/media/assets", mediaLibraryHandler.ListSystemAssets)
		adminGroup.POST("/audio/voices/custom/:id/clone", audioHandler.CloneCustomVoice)
		adminGroup.DELETE("/audio/voices/custom/:id", audioHandler.DeleteCustomVoice)

		// 语音工坊、视频工坊、图像工坊与对话工坊管理台直连路由（走 AdminAuthorization，不受 /v1/* 对外 API Authorization 密钥拦截）
		adminGroup.GET("/audio/voices", audioHandler.ListVoices)
		adminGroup.GET("/audio/voices/:id/preview", audioHandler.PreviewVoice)
		adminGroup.GET("/audio/voice-preview", audioHandler.PreviewVoice)
		adminGroup.POST("/audio/voices/pull-local", audioHandler.PullLocalVoices)
		adminGroup.POST("/audio/voices/design", markStudioVoiceAdmin, audioHandler.VoiceDesign)
		adminGroup.POST("/audio/voices/clone", markStudioVoiceAdmin, audioHandler.VoiceClone)
		adminGroup.POST("/audio/speech", markStudioVoiceAdmin, audioHandler.TTS)
		studioVoices := adminGroup.Group("/audio/custom-voices", markStudioVoiceAdmin)
		studioVoices.GET("/capabilities", audioHandler.StudioVoiceCapabilities)
		studioVoices.GET("", audioHandler.ListStudioVoices)
		studioVoices.POST("", audioHandler.CreateStudioVoice)
		studioVoices.POST("/:id/refresh", audioHandler.RefreshStudioVoice)
		studioVoices.GET("/:id/preview", audioHandler.PreviewStudioVoice)
		studioVoices.POST("/:id/preview", audioHandler.PreviewStudioVoice)
		adminGroup.POST("/audio/transcriptions", audioHandler.Transcriptions)
		adminGroup.GET("/audio/history", audioHandler.ListAudioHistory)
		adminGroup.GET("/audio/files/:id", audioHandler.GetAudioFile)
		adminGroup.HEAD("/audio/files/:id", audioHandler.GetAudioFile)
		adminGroup.GET("/videos/models", videoHandler.ListModels)
		adminGroup.POST("/videos/generations", videoHandler.Generations)
		adminGroup.GET("/videos/tasks/:id", videoHandler.GetTask)
		adminGroup.POST("/images/generations", stripAdminAuthorizationHeader, imageHandler.Generations)
		adminGroup.POST("/images/edits", stripAdminAuthorizationHeader, imageHandler.Edits)
		adminGroup.GET("/chat/models", stripAdminAuthorizationHeader, modelsHandler.ListChatCatalog)
		adminGroup.POST("/chat/completions", stripAdminAuthorizationHeader, chatHandler.Nightmare)
		adminGroup.POST("/chat/files", stripAdminAuthorizationHeader, chatHandler.Files)

		// AI 羊毛与福利线报（4小时定时更新与热度排序）
		dealsHandler := NewDealsHandler(nil)
		dealsHandler.SetChatExecutor(NewPoolChatExecutor(rt, accountPool, cfg, registry))
		adminGroup.GET("/deals", dealsHandler.ListDeals)
		adminGroup.POST("/deals/refresh", dealsHandler.RefreshDeals)
		adminGroup.GET("/deals/status", dealsHandler.GetDealsStatus)
		adminGroup.POST("/deals/chat", dealsHandler.Chat)

		// 统一用户收藏与创意资产库 (#/assets)
		adminGroup.GET("/asset-collections", assetVaultHandler.ListCollections)
		adminGroup.POST("/asset-collections", assetVaultHandler.CreateCollection)
		adminGroup.PUT("/asset-collections/:id", assetVaultHandler.UpdateCollection)
		adminGroup.DELETE("/asset-collections/:id", assetVaultHandler.DeleteCollection)
		adminGroup.GET("/assets", assetVaultHandler.ListAssets)
		adminGroup.POST("/assets", assetVaultHandler.CreateAsset)
		adminGroup.POST("/assets/bundle", assetVaultHandler.CreateAssetBundle)
		adminGroup.GET("/assets/ai-models", assetVaultHandler.ListAIModels)
		adminGroup.POST("/assets/ai-parse", assetVaultHandler.AIParseAsset)
		adminGroup.POST("/assets/extract-url", assetVaultHandler.ExtractURLAsset)
		adminGroup.POST("/assets/reverse-prompt", assetVaultHandler.ReversePromptAsset)
		adminGroup.POST("/assets/upload", assetVaultHandler.UploadAsset)
		adminGroup.POST("/assets/fetch-url", assetVaultHandler.FetchURLAsset)
		adminGroup.POST("/assets/sync-existing", assetVaultHandler.SyncExistingAssets)
		adminGroup.GET("/assets/export", assetVaultHandler.ExportAssets)
		adminGroup.POST("/assets/import", assetVaultHandler.ImportAssets)
		adminGroup.GET("/assets/:id", assetVaultHandler.GetAsset)
		adminGroup.PUT("/assets/:id", assetVaultHandler.UpdateAsset)
		adminGroup.DELETE("/assets/:id", assetVaultHandler.DeleteAsset)
		adminGroup.POST("/assets/:id/use", assetVaultHandler.UseAsset)
		adminGroup.GET("/assets/:id/content", assetVaultHandler.ServeAssetContent)
		adminGroup.HEAD("/assets/:id/content", assetVaultHandler.ServeAssetContent)
	}

	// 静态生图/音频/通用文件资源强缓存分发（支持 GET 与 HEAD）
	router.GET("/storage/images/:filename", galleryHandler.ServeStaticImage)
	router.HEAD("/storage/images/:filename", galleryHandler.ServeStaticImage)
	router.GET("/storage/audio/:filename", dramaHandler.ServeCachedAudio)
	router.HEAD("/storage/audio/:filename", dramaHandler.ServeCachedAudio)
	router.GET("/storage/files/:filename", assetVaultHandler.ServeStaticFile)
	router.HEAD("/storage/files/:filename", assetVaultHandler.ServeStaticFile)

	router.POST("/auth/session", authHandler.Session)
	router.POST("/auth/refresh", authHandler.Refresh)

	router.OPTIONS("/v1/chat/completions", optionsHandler)
	router.OPTIONS("/v1/models", optionsHandler)
	router.OPTIONS("/v1/responses", optionsHandler)
	router.OPTIONS("/v1/images/generations", optionsHandler)
	router.OPTIONS("/v1/images/edits", optionsHandler)
	router.OPTIONS("/v1/images/variations", optionsHandler)
	router.OPTIONS("/v1/files", optionsHandler)
	router.OPTIONS("/v1/audio/speech", optionsHandler)
	router.OPTIONS("/v1/audio/transcriptions", optionsHandler)
	router.OPTIONS("/v1/audio/translations", optionsHandler)
	router.OPTIONS("/v1/audio/voices", optionsHandler)
	router.OPTIONS("/v1/audio/voices/:id/preview", optionsHandler)
	router.OPTIONS("/v1/audio/voice-preview", optionsHandler)
	router.OPTIONS("/v1/audio/voices/pull-local", optionsHandler)
	router.OPTIONS("/v1/audio/voices/design", optionsHandler)
	router.OPTIONS("/v1/audio/voices/clone", optionsHandler)
	router.OPTIONS("/v1/audio/voices/crawl", optionsHandler)
	router.OPTIONS("/v1/audio/voices/crawl-import", optionsHandler)
	router.OPTIONS("/v1/audio/voices/custom/:id/clone", optionsHandler)
	router.OPTIONS("/v1/audio/voices/custom/:id", optionsHandler)
	router.OPTIONS("/v1/audio/history", optionsHandler)
	router.OPTIONS("/v1/audio/files/:id", optionsHandler)
	router.OPTIONS("/v1/media/crawl", optionsHandler)
	router.OPTIONS("/v1/media/crawl-import", optionsHandler)
	router.OPTIONS("/v1/media/assets", optionsHandler)
	router.OPTIONS("/v1/videos/generations", optionsHandler)
	router.OPTIONS("/v1/videos/tasks/:id", optionsHandler)
	router.OPTIONS("/v1/videos/:id", optionsHandler)
	router.OPTIONS("/v1/videos/:id/content", optionsHandler)
	router.OPTIONS("/v1/videos/models", optionsHandler)
	router.OPTIONS("/v1/videos/files/:id", optionsHandler)
	router.OPTIONS("/v1/assets", optionsHandler)
	router.OPTIONS("/v1/assets/bundle", optionsHandler)
	router.OPTIONS("/v1/assets/ai-models", optionsHandler)
	router.OPTIONS("/v1/assets/ai-parse", optionsHandler)
	router.OPTIONS("/v1/assets/extract-url", optionsHandler)
	router.OPTIONS("/v1/assets/reverse-prompt", optionsHandler)
	router.OPTIONS("/v1/assets/upload", optionsHandler)
	router.OPTIONS("/v1/assets/fetch-url", optionsHandler)
	router.OPTIONS("/v1/assets/:id", optionsHandler)
	router.GET("/v1/assets/:id/content", assetVaultHandler.ServeAssetContent)
	router.HEAD("/v1/assets/:id/content", assetVaultHandler.ServeAssetContent)
	router.GET("/v1/audio/files/:id", audioHandler.GetAudioFile)
	router.HEAD("/v1/audio/files/:id", audioHandler.GetAudioFile)
	router.GET("/v1/videos/files/:id", videoHandler.StreamVideoFile)
	router.HEAD("/v1/videos/files/:id", videoHandler.StreamVideoFile)
	router.GET("/v1/videos/:id/content", videoHandler.StreamVideoFile)
	router.HEAD("/v1/videos/:id/content", videoHandler.StreamVideoFile)
	router.GET("/storage/videos/:id", videoHandler.StreamVideoFile)
	router.HEAD("/storage/videos/:id", videoHandler.StreamVideoFile)

	authGroup := router.Group("").Use(GatewayKeyAuth(gwStore), LegacyAuthorization(middlewares.Authorization))
	authGroup.POST("/v1/chat/completions", chatHandler.Nightmare)
	authGroup.POST("/v1/responses", chatHandler.Responses)
	authGroup.POST("/v1/files", chatHandler.Files)
	authGroup.GET("/v1/models", modelsHandler.ListModels)
	authGroup.POST("/backend-api/conversation", chatHandler.ChatGPTConversation)
	authGroup.POST("/v1/images/generations", imageHandler.Generations)
	authGroup.POST("/v1/images/edits", imageHandler.Edits)
	authGroup.POST("/v1/images/variations", imageHandler.Variations)
	authGroup.POST("/v1/audio/speech", audioHandler.TTS)
	authGroup.POST("/v1/audio/transcriptions", audioHandler.Transcriptions)
	authGroup.POST("/v1/audio/translations", audioHandler.Translations)
	authGroup.GET("/v1/audio/voices", audioHandler.ListVoices)
	authGroup.GET("/v1/audio/voices/:id/preview", audioHandler.PreviewVoice)
	authGroup.GET("/v1/audio/voice-preview", audioHandler.PreviewVoice)
	authGroup.POST("/v1/audio/voices/pull-local", audioHandler.PullLocalVoices)
	authGroup.POST("/v1/audio/voices/design", audioHandler.VoiceDesign)
	authGroup.POST("/v1/audio/voices/clone", audioHandler.VoiceClone)
	authGroup.POST("/v1/audio/voices/crawl", audioHandler.CrawlVoices)
	authGroup.POST("/v1/audio/voices/crawl-import", audioHandler.ImportCrawledVoice)
	authGroup.POST("/v1/audio/voices/custom/:id/clone", audioHandler.CloneCustomVoice)
	authGroup.DELETE("/v1/audio/voices/custom/:id", audioHandler.DeleteCustomVoice)
	authGroup.GET("/v1/audio/history", audioHandler.ListAudioHistory)
	authGroup.POST("/v1/media/crawl", mediaLibraryHandler.CrawlMedia)
	authGroup.POST("/v1/media/crawl-import", mediaLibraryHandler.ImportCrawledMedia)
	authGroup.GET("/v1/media/assets", mediaLibraryHandler.ListSystemAssets)
	authGroup.POST("/v1/videos/generations", videoHandler.Generations)
	authGroup.GET("/v1/videos/tasks/:id", videoHandler.GetTask)
	authGroup.GET("/v1/videos/:id", videoHandler.GetTask)
	authGroup.GET("/v1/videos/models", videoHandler.ListModels)
	authGroup.GET("/v1/assets", assetVaultHandler.ListAssets)
	authGroup.POST("/v1/assets", assetVaultHandler.CreateAsset)
	authGroup.POST("/v1/assets/bundle", assetVaultHandler.CreateAssetBundle)
	authGroup.GET("/v1/assets/ai-models", assetVaultHandler.ListAIModels)
	authGroup.POST("/v1/assets/ai-parse", assetVaultHandler.AIParseAsset)
	authGroup.POST("/v1/assets/extract-url", assetVaultHandler.ExtractURLAsset)
	authGroup.POST("/v1/assets/reverse-prompt", assetVaultHandler.ReversePromptAsset)
	authGroup.POST("/v1/assets/upload", assetVaultHandler.UploadAsset)
	authGroup.POST("/v1/assets/fetch-url", assetVaultHandler.FetchURLAsset)
	authGroup.GET("/v1/assets/:id", assetVaultHandler.GetAsset)
	authGroup.PUT("/v1/assets/:id", assetVaultHandler.UpdateAsset)
	authGroup.DELETE("/v1/assets/:id", assetVaultHandler.DeleteAsset)

	return router
}
