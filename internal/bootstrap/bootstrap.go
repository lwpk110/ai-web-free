package bootstrap

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"ai-web-free/httpclient"
	bogdanfinn "ai-web-free/httpclient/bogdanfinn"
	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/browserfp"
	"ai-web-free/internal/chatgpt"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/deals"
	"ai-web-free/internal/gatewaykeys"
	"ai-web-free/internal/handler"
	"ai-web-free/internal/health"
	"ai-web-free/internal/opslog"
	"ai-web-free/internal/promptplaza"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
	"ai-web-free/internal/storage"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// App 封装应用启动所需的所有依赖
type App struct {
	Router        *gin.Engine
	Config        *config.Config
	AccountPool   *accounts.Pool
	HealthTracker *health.Tracker
	Cleanup       func() // 服务退出时调用，停止后台协程
}

// Init 完成所有初始化逻辑，返回 App 实例
func Init() (*App, error) {
	opsLog := opslog.Global()
	opsLog.InstallStdLogHook()

	gin.SetMode(gin.ReleaseMode)
	rp := config.ResolveRuntimePaths()
	config.SetRuntimePaths(rp)
	envPath, envLoaded := config.LoadDotEnv(rp)
	browserfp.Init()

	cfg := config.Load()
	cfg.ApplyRuntimePaths(rp)
	config.CaptureInitialEnvSnapshot()

	instanceLock, lockErr := config.AcquireInstanceLock(rp, cfg.ServerPort)
	if lockErr != nil {
		config.ResetRuntimePaths()
		return nil, lockErr
	}
	log.Printf("[Bootstrap] 运行态数据根 DataRoot=%s (source=%s, worktree=%s, env_loaded=%t, env=%s)", rp.DataRoot, rp.Source, rp.WorkDir, envLoaded, envPath)

	// ─── 初始化持久化数据库与物化同步模式判断 ──────────────────────
	materializeActive := cfg.DBMaterializeEnabled && db.IsRemoteDSN(cfg.DatabaseURL)
	primaryDSN := cfg.DatabaseURL
	if materializeActive {
		primaryDSN = cfg.DBLocalPath
		if strings.TrimSpace(primaryDSN) == "" {
			primaryDSN = rp.ResolvePath("data/ai-web-free.db")
		}
	}

	var qiniuClient *storage.QiniuClient
	if cfg.QiniuAccessKey != "" && cfg.QiniuSecretKey != "" && cfg.QiniuBucket != "" {
		qiniuClient = storage.NewQiniuClient(storage.QiniuConfig{
			AccessKey: cfg.QiniuAccessKey,
			SecretKey: cfg.QiniuSecretKey,
			Bucket:    cfg.QiniuBucket,
			Domain:    cfg.QiniuDomain,
			Region:    cfg.QiniuRegion,
			UploadURL: cfg.QiniuUploadURL,
		})
		storage.AutoRestoreDBIfMissing(primaryDSN, qiniuClient)
	}

	database, dbErr := db.InitDB(primaryDSN)
	if dbErr != nil {
		log.Printf("[Bootstrap] 严重警告: 数据库初始化失败: %v", dbErr)
	}
	if materializeActive && dbErr == nil {
		log.Printf("[Bootstrap] 已启用本地 SQLite 物化层 (%s)，云数据库 (%s) 将在后台异步双向同步", primaryDSN, db.MaskDSN(cfg.DatabaseURL))
	}

	activeProfile := config.NormalizeProfile(cfg.AppProfile)
	if database != nil {
		seedAndApplySystemSettings(database, &cfg, activeProfile)
	}
	syncRuntimeAndChatGPTConfig(&cfg, rp)
	multiportEnabled := resolveMultiportEnabledForProfile(database, &cfg, activeProfile)
	proxies, proxyMetas := loadProxyListForProfileWithPolicy(database, activeProfile, multiportEnabled)
	proxyPool := proxy.NewPool(proxies)
	proxyPool.SetActiveProfile(activeProfile)
	proxyPool.SetNodeMetas(proxyMetas)
	proxyPool.SetBreakerPolicy(proxy.BreakerPolicy{
		FailThreshold:     cfg.ProxyBreakerFailThreshold,
		Cooldown:          time.Duration(cfg.ProxyBreakerCooldownSec) * time.Second,
		BackoffEnabled:    cfg.ProxyBreakerBackoffEnabled,
		MaxCooldown:       time.Duration(cfg.ProxyBreakerMaxCooldownSec) * time.Second,
		SingleNodeProtect: cfg.ProxySingleNodeProtect,
		ProbeURL:          cfg.ProxyProbeURL,
		ProbeTimeout:      time.Duration(cfg.ProxyProbeTimeoutSec) * time.Second,
	})
	log.Printf("[Bootstrap] 当前运行环境 Profile=%s，多端代理=%t，已加载 %d 个环境专属代理节点", activeProfile, multiportEnabled, len(proxies))

	// ─── 加载账号 ────────────────────────────────────────────────

	profiles := accounts.DefaultProfiles
	var accs []*accounts.Account

	// 加载已封禁账号持久化名单（结合 SQLite 数据库与本地文件双向对齐）
	bannedMap := accounts.LoadBannedFromFile(rp.ResolvePath("banned_accounts.txt"))
	// 加载管理员手动禁用名单（结合 SQLite 数据库与本地文件双向对齐）
	disabledMap := accounts.LoadDisabledFromFile(rp.ResolvePath("disabled_accounts.txt"))

	if database != nil {
		dbBanned := db.LoadRestrictionsFromDB(database, "banned")
		newBanned := make(map[string]string)
		for id, reason := range bannedMap {
			if _, exists := dbBanned[id]; !exists {
				newBanned[id] = reason
			}
		}
		for id, reason := range dbBanned {
			if _, ok := bannedMap[id]; !ok {
				bannedMap[id] = reason
			}
		}
		if len(newBanned) > 0 {
			_ = db.SaveRestrictionsBatchToDB(database, newBanned, "banned")
		}

		dbDisabled := db.LoadRestrictionsFromDB(database, "disabled")
		newDisabled := make(map[string]string)
		for id, reason := range disabledMap {
			if _, exists := dbDisabled[id]; !exists {
				newDisabled[id] = reason
			}
		}
		for id, reason := range dbDisabled {
			if _, ok := disabledMap[id]; !ok {
				disabledMap[id] = reason
			}
		}
		if len(newDisabled) > 0 {
			_ = db.SaveRestrictionsBatchToDB(database, newDisabled, "disabled")
		}
	}
	// 加载当前 Profile 专属的账号粘性代理绑定关系（与本地 account_proxies.txt 合并，保证不同 Profile 切换时出口 IP 独立且不互相污染）
	accountProxyMap := accounts.LoadAccountProxiesFromFile(rp.ResolvePath("account_proxies.txt"))
	if database != nil {
		for k, u := range db.LoadAccountProfileProxies(database, activeProfile) {
			accountProxyMap[k] = u
		}
	}
	newProfileBindings := make(map[string]string)

	assignStickyProxy := func(acct *accounts.Account) {
		key := strings.ToLower(strings.TrimSpace(acct.Email))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(acct.ChatGPTAccountID))
		}
		if key == "" {
			key = acct.ID
		}
		if savedProxy, ok := accountProxyMap[key]; ok && savedProxy != "" {
			if proxyPool.Contains(savedProxy) && proxyPool.IsHealthy(savedProxy) {
				acct.Proxy = savedProxy
				return
			}
		}
		// 若账号自身的历史 Proxy 在当前 Profile 代理池内且健康，直接复用并记录到当前 Profile 粘性表
		if acct.Proxy != "" && proxyPool.Contains(acct.Proxy) && proxyPool.IsHealthy(acct.Proxy) {
			if key != "" {
				accountProxyMap[key] = acct.Proxy
				newProfileBindings[key] = acct.Proxy
			}
			return
		}
		// 无历史绑定或原绑定节点不属于当前 Profile 时，从当前 Profile 代理池分配新节点并建立 Profile 粘性映射
		newProxy := proxyPool.Allocate()
		acct.Proxy = newProxy
		if key != "" && newProxy != "" {
			accountProxyMap[key] = newProxy
			newProfileBindings[key] = newProxy
		}
	}

	applyRestrictions := func(acct *accounts.Account) {
		chatGPTID := strings.TrimSpace(acct.ChatGPTAccountID)
		email := strings.TrimSpace(acct.Email)
		banReason := ""
		disableReason := ""
		if chatGPTID != "" {
			banReason = bannedMap[strings.ToLower(chatGPTID)]
			disableReason = disabledMap[strings.ToLower(chatGPTID)]
		}
		if banReason == "" && email != "" {
			banReason = bannedMap[strings.ToLower(email)]
		}
		if disableReason == "" && email != "" {
			disableReason = disabledMap[strings.ToLower(email)]
		}

		if banReason != "" {
			acct.Status = accounts.StatusBanned
			acct.LastError = banReason
			acct.Token = ""
		} else if disableReason != "" {
			acct.Status = accounts.StatusDisabled
			acct.LastError = disableReason
		} else if !acct.ExpiresAt.IsZero() && acct.ExpiresAt.Before(time.Now()) {
			acct.Status = accounts.StatusExpired
			acct.LastError = "Token 已过期"
		}
	}

	// 1. 优先从 SQLite 数据库加载已持久化号池账号
	dbAccounts, dbLoadErr := accounts.LoadAccountsFromDB(database, profiles)
	if dbLoadErr != nil {
		log.Printf("[Bootstrap] 警告: 从数据库加载号池失败: %v", dbLoadErr)
	}
	for _, acct := range dbAccounts {
		assignStickyProxy(acct)
		applyRestrictions(acct)
		accs = append(accs, acct)
	}
	if len(dbAccounts) > 0 {
		log.Printf("[Bootstrap] 从持久化数据库成功加载 %d 个号池账号", len(dbAccounts))
	}

	findExisting := func(email, chatGPTID, token string) *accounts.Account {
		emailClean := strings.ToLower(strings.TrimSpace(email))
		idClean := strings.TrimSpace(chatGPTID)
		tokenClean := strings.TrimSpace(token)
		for _, a := range accs {
			if emailClean != "" && strings.ToLower(strings.TrimSpace(a.Email)) == emailClean {
				return a
			}
			if idClean != "" && strings.TrimSpace(a.ChatGPTAccountID) == idClean {
				return a
			}
			if tokenClean != "" && (a.Token == tokenClean || a.RefreshToken == tokenClean || a.SessionToken == tokenClean) {
				return a
			}
		}
		return nil
	}

	var accountsToPersist []*accounts.Account

	// 2. access_tokens.txt — 纯 access token，不可续期
	for _, t := range accounts.LoadTokensFromFile(rp.ResolvePath("access_tokens.txt")) {
		chatGPTID := accounts.ExtractChatGPTAccountID(t.Token)
		email := accounts.ExtractEmail(t.Token)
		if matched := findExisting(email, chatGPTID, t.Token); matched != nil {
			changed := false
			if matched.Token == "" {
				matched.Token = t.Token
				changed = true
			}
			if matched.TeamUserID == "" && t.TeamID != "" {
				matched.TeamUserID = t.TeamID
				changed = true
			}
			if matched.ChatGPTAccountID == "" && chatGPTID != "" {
				matched.ChatGPTAccountID = chatGPTID
				changed = true
			}
			if matched.Email == "" && email != "" {
				matched.Email = email
				changed = true
			}
			applyRestrictions(matched)
			if changed {
				accountsToPersist = append(accountsToPersist, matched)
			}
			continue
		}

		acct := accounts.CreateAccount(t.Token, accounts.TypeFree, profiles)
		acct.TeamUserID = t.TeamID
		acct.ChatGPTAccountID = chatGPTID
		if email != "" {
			acct.Email = email
		}
		assignStickyProxy(acct)
		applyRestrictions(acct)
		if acct.Status == accounts.StatusPending {
			acct.Status = accounts.StatusActive
		}
		accs = append(accs, acct)
		accountsToPersist = append(accountsToPersist, acct)
	}

	// 3. refresh_tokens.txt — 带 refresh_token，可续期（冷启动不发起阻塞 HTTP 请求，由后台巡检异步换取）
	for _, t := range accounts.LoadTokensFromFile(rp.ResolvePath("refresh_tokens.txt")) {
		if matched := findExisting("", "", t.Token); matched != nil {
			if matched.RefreshToken == "" {
				matched.RefreshToken = t.Token
				accountsToPersist = append(accountsToPersist, matched)
			}
			continue
		}

		acct := accounts.CreateAccount("", accounts.TypeFree, profiles)
		acct.RefreshToken = t.Token
		acct.TeamUserID = t.TeamID
		assignStickyProxy(acct)
		applyRestrictions(acct)
		if acct.Status == accounts.StatusPending {
			acct.Status = accounts.StatusExpired
			acct.LastError = "待首次刷新 Access Token"
		}
		accs = append(accs, acct)
		accountsToPersist = append(accountsToPersist, acct)
	}

	// 4. session_tokens.txt — ChatGPT session token，用于免费账号续期（冷启动不发起阻塞 HTTP 请求，由后台巡检异步换取）
	for _, t := range accounts.LoadTokensFromFile(rp.ResolvePath("session_tokens.txt")) {
		if matched := findExisting("", "", t.Token); matched != nil {
			if matched.SessionToken == "" {
				matched.SessionToken = t.Token
				accountsToPersist = append(accountsToPersist, matched)
			}
			continue
		}

		acct := accounts.CreateAccount("", accounts.TypeFree, profiles)
		acct.SessionToken = t.Token
		acct.TeamUserID = t.TeamID
		assignStickyProxy(acct)
		applyRestrictions(acct)
		if acct.Status == accounts.StatusPending {
			acct.Status = accounts.StatusExpired
			acct.LastError = "待首次刷新 Access Token"
		}
		accs = append(accs, acct)
		accountsToPersist = append(accountsToPersist, acct)
	}

	// 5. free_tokens.txt — 设备 UUID
	for _, t := range accounts.LoadTokensFromFile(rp.ResolvePath("free_tokens.txt")) {
		if matched := findExisting("", "", t.Token); matched != nil {
			continue
		}

		acct := accounts.CreateAccount(t.Token, accounts.TypeNoAuth, profiles)
		assignStickyProxy(acct)
		acct.Status = accounts.StatusActive
		accs = append(accs, acct)
		accountsToPersist = append(accountsToPersist, acct)
	}

	// 6. kami_accounts.txt — 卡密账号（邮箱----密码----2FA密钥）
	for _, k := range accounts.LoadKamiFromFile(rp.ResolvePath("kami_accounts.txt")) {
		if matched := findExisting(k.Email, "", ""); matched != nil {
			changed := false
			if matched.Password != k.Password {
				matched.Password = k.Password
				changed = true
			}
			if matched.TOTPSecret != k.TOTPSecret {
				matched.TOTPSecret = k.TOTPSecret
				changed = true
			}
			applyRestrictions(matched)
			if changed {
				accountsToPersist = append(accountsToPersist, matched)
			}
			continue
		}

		acct := accounts.CreateAccount("", accounts.TypeFree, profiles)
		acct.Email = k.Email
		acct.Password = k.Password
		acct.TOTPSecret = k.TOTPSecret
		assignStickyProxy(acct)
		applyRestrictions(acct)
		if acct.Status == accounts.StatusPending {
			acct.LastError = "待浏览器登录提取 Token"
		}
		accs = append(accs, acct)
		accountsToPersist = append(accountsToPersist, acct)
	}

	// 7. FREE_ACCOUNTS — 自动生成 UUID 账号（按当前已加载 noauth 缺口补齐，避免重启重复叠加）
	if cfg.FreeAccounts && cfg.FreeAccountsNum > 0 {
		existingNoAuth := 0
		for _, a := range accs {
			if a != nil && a.Type == accounts.TypeNoAuth && !a.IsTemporary {
				existingNoAuth++
			}
		}
		for i := existingNoAuth; i < cfg.FreeAccountsNum; i++ {
			uid := uuid.NewString()
			acct := accounts.CreateAccount(uid, accounts.TypeNoAuth, profiles)
			acct.Proxy = proxyPool.Allocate()
			acct.Status = accounts.StatusActive
			accs = append(accs, acct)
			accountsToPersist = append(accountsToPersist, acct)
		}
	}

	// 9. 仅将新增或更新的账号持久化增量写入 SQLite 数据库（避免启动全量覆写已有账号产生大量 SQL 往返）
	if database != nil && len(accountsToPersist) > 0 {
		if err := accounts.BatchSaveAccountsToDB(database, accountsToPersist); err != nil {
			log.Printf("[Bootstrap] 同步新增账号至持久化数据库失败: %v", err)
		} else {
			log.Printf("[Bootstrap] 已成功将 %d 个新增/更新号池账号同步持久化至 SQLite 数据库", len(accountsToPersist))
		}
	}
	if database != nil && len(newProfileBindings) > 0 {
		_ = db.SaveAccountProfileProxiesBatch(database, activeProfile, newProfileBindings)
	}

	accountPool := accounts.NewPool(accs)

	// 热池/待命池：按供应商 + 账号类型读取阈值（POOL_CHATGPT_FREE_ACTIVE_TARGET 等），0 表示不限制
	applyPoolPolicy(accountPool, "chatgpt", accounts.TypeFree)
	applyPoolPolicy(accountPool, "chatgpt", accounts.TypePUID)
	accountPool.Rebalance()

	// 启动阶段不再全量同步初始化 TLS Client，改由号池 Acquire 借出或热池轮换激活时按需懒加载（Lazy Init），消除 CPU 与内存冷启动停顿
	stopRebalancer := accountPool.StartRebalancer(time.Minute)
	healthTracker := health.NewTracker()

	var kamiWorker *provider.KamiRenewWorker

	// 启动健康检查（每 10 分钟续期过期 token）
	renewFn := func(acct *accounts.Account) bool {
		if acct.RefreshToken != "" {
			ok := exchangeRefreshToken(acct)
			if ok {
				_ = accounts.SaveAccountToDB(database, acct)
			}
			return ok
		}
		if acct.SessionToken != "" {
			ok := exchangeSessionToken(acct)
			if ok {
				_ = accounts.SaveAccountToDB(database, acct)
			}
			return ok
		}
		if cfg.KamiAutoRenew && kamiWorker != nil && acct.Password != "" && acct.TOTPSecret != "" {
			kamiWorker.Enqueue(acct, "health_check")
		}
		return false
	}
	stopHealthCheck := accountPool.StartHealthCheck(10*time.Minute, renewFn)
	healthTracker.RegisterService(
		"account_health_check",
		"账号健康巡检",
		"scheduler",
		(10 * time.Minute).String(),
		"每 10 分钟恢复冷却账号并主动续期即将过期 Token",
		true,
		true,
	)
	stopTempGC := accountPool.StartTempAccountGC(10*time.Minute, 1*time.Minute)
	healthTracker.RegisterService(
		"temp_account_gc",
		"临时账号清理 GC",
		"scheduler",
		(1 * time.Minute).String(),
		"每 1 分钟清理空闲超过 10 分钟的外部透传临时账号",
		true,
		true,
	)

	// 初始化多供应商插件中心
	chatgptPlugin := provider.NewChatGPTProvider(accountPool, proxyPool, &cfg, renewFn)
	accountPool.SetOnBanned(func(acct *accounts.Account, reason string) {
		if database != nil {
			if acct.Email != "" {
				_ = db.SaveRestrictionToDB(database, acct.Email, "banned", reason)
			}
			if acct.ChatGPTAccountID != "" {
				_ = db.SaveRestrictionToDB(database, acct.ChatGPTAccountID, "banned", reason)
			}
		}
		_ = chatgptPlugin.PersistAccessTokens()
	})
	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, chatgptPlugin)
	provider.ApplyConfig(reg, &cfg)

	// 注册路由与生产级号池运维组件
	defaultProxy := handler.ResolveDefaultProxy(&cfg, proxyPool)
	auditLog := audit.NewRingBuffer(1000, cfg.AuditLogFile, cfg.AuditLogMaxMB)
	kamiWorker = provider.NewKamiRenewWorker(accountPool, defaultProxy, cfg.KamiHeadless, chatgptPlugin.PersistAccessTokens, auditLog)
	chatgptPlugin.SetAuditLog(auditLog)
	chatgptPlugin.SetKamiWorker(kamiWorker)
	if database != nil {
		if grokAny, ok := reg.Get("grok"); ok {
			if grokProvider, ok := grokAny.(*provider.GrokProvider); ok {
				grokProvider.SetGrokCredentialPatternDB(database)
			}
		}

		// 启动 AI 羊毛与福利资讯 4 小时周期性定时抓取调度服务
		dealsService := deals.NewService(database, 4*time.Hour)
		deals.SetService(dealsService)
		dealsService.Start()
		healthTracker.RegisterService(
			"deals_crawler_scheduler",
			"AI 羊毛与福利资讯调度器",
			"scheduler",
			(4 * time.Hour).String(),
			"每 4 小时自动抓取并重排最热 AI 羊毛与免费额度线报",
			true,
			true,
		)
	}
	var storageEngine storage.StorageEngine
	var storageErr error
	localStorage, storageErr := storage.NewLocalStorageEngine(cfg.StorageDir)
	if storageErr != nil {
		storageEngine = storage.NewMemoryStorageEngine()
	} else {
		storageEngine = storage.NewTieredStorageEngine(localStorage, qiniuClient)
	}

	voiceStore := provider.NewVoiceCatalogStore(storageEngine)
	if cachedVoices, _, err := voiceStore.LoadCatalog(context.Background()); err == nil && len(cachedVoices) > 0 {
		if edgeP, ok := reg.Get("edge_tts"); ok {
			if edgeTTS, ok := edgeP.(*provider.EdgeTTSProvider); ok {
				edgeTTS.SeedCachedVoices(cachedVoices)
			}
		}
	}

	rtForPlaza := &handler.GatewayRuntime{
		AccountPool:   accountPool,
		ProxyPool:     proxyPool,
		KamiWorker:    kamiWorker,
		AuditLog:      auditLog,
		Config:        &cfg,
		DB:            database,
		StorageEngine: storageEngine,
	}
	plazaMgr := promptplaza.NewManager(promptplaza.Options{
		PersistFile:  cfg.PromptPlazaFile,
		ProxyFunc:    proxyPool.Allocate,
		ChatExecutor: handler.NewPoolChatExecutor(rtForPlaza, accountPool, &cfg, reg),
	})

	runtimeCtrl := handler.NewRuntimeController(handler.RuntimeControllerDeps{
		AccountPool:   accountPool,
		ProxyPool:     proxyPool,
		Registry:      reg,
		Config:        &cfg,
		KamiWorker:    kamiWorker,
		AuditLog:      auditLog,
		PromptPlaza:   plazaMgr,
		DB:            database,
		StorageEngine: storageEngine,
		HealthTracker: healthTracker,
	})
	runtimeCtrl.Start(&cfg)

	gwSecret := strings.TrimSpace(os.Getenv("GATEWAY_KEY_SECRET"))
	if gwSecret == "" {
		gwSecret = cfg.AdminToken
	}
	gwStore, gwErr := gatewaykeys.NewStore(database, gwSecret)
	if gwErr != nil {
		log.Printf("[Gateway] API Key store init failed: %v", gwErr)
	}

	var syncEngine *db.SyncEngine
	if materializeActive && database != nil {
		syncCfg := db.SyncConfig{
			Enabled:      true,
			LocalPath:    primaryDSN,
			PushInterval: cfg.DBSyncPushInterval,
			PullInterval: cfg.DBSyncPullInterval,
			BatchSize:    cfg.DBSyncBatchSize,
			Timeout:      cfg.DBSyncTimeout,
			OnRemoteChanged: func(changedTables map[string]int) {
				curProf := proxyPool.ActiveProfile()
				if changedTables["proxy_node_records"] > 0 {
					mpEnabled := resolveMultiportEnabledForProfile(database, &cfg, curProf)
					if nextRecords, err := db.LoadProxyRecordsByProfile(database, curProf); err == nil {
						nextProxies := make([]string, 0, len(nextRecords))
						nextMetas := make(map[string]proxy.NodeMeta, len(nextRecords))
						seenNext := make(map[string]bool, len(nextRecords))
						hasOwnClash := false
						for _, r := range nextRecords {
							if r.Source == "clash_sub" {
								hasOwnClash = true
								if !mpEnabled {
									continue
								}
							}
							u := strings.TrimSpace(r.URL)
							if u == "" || seenNext[u] {
								continue
							}
							seenNext[u] = true
							en := r.IsEnabled()
							nextProxies = append(nextProxies, u)
							nextMetas[u] = proxy.NodeMeta{
								ID:             r.ID,
								Profile:        r.Profile,
								NodeName:       r.NodeName,
								Region:         r.Region,
								Source:         r.Source,
								Port:           r.Port,
								Protocol:       r.Protocol,
								Remark:         r.Remark,
								Enabled:        &en,
								ExitIP:         r.ExitIP,
								DetectedRegion: r.DetectedRegion,
							}
						}
						if mpEnabled && !hasOwnClash {
							if fallbackClash, srcProf := handler.LoadEffectiveMultiportClashRecords(database, &cfg, curProf); len(fallbackClash) > 0 && srcProf != curProf {
								for _, r := range fallbackClash {
									if !r.IsEnabled() {
										continue
									}
									u := strings.TrimSpace(r.URL)
									if u == "" || seenNext[u] {
										continue
									}
									seenNext[u] = true
									en := r.IsEnabled()
									nextProxies = append(nextProxies, u)
									nextMetas[u] = proxy.NodeMeta{
										ID:             r.ID,
										Profile:        r.Profile,
										NodeName:       r.NodeName,
										Region:         r.Region,
										Source:         r.Source,
										Port:           r.Port,
										Protocol:       r.Protocol,
										Remark:         r.Remark,
										Enabled:        &en,
										ExitIP:         r.ExitIP,
										DetectedRegion: r.DetectedRegion,
									}
								}
							}
						}
						proxyPool.Replace(nextProxies)
						proxyPool.SetNodeMetas(nextMetas)
					}
				}
				if changedTables["pool_account_records"] > 0 || changedTables["account_restriction_records"] > 0 || changedTables["account_profile_proxies"] > 0 {
					if reloaded, err := accounts.LoadAccountsFromDB(database, profiles); err == nil {
						latestBanned := db.LoadRestrictionsFromDB(database, "banned")
						latestDisabled := db.LoadRestrictionsFromDB(database, "disabled")
						profProxies := db.LoadAccountProfileProxies(database, curProf)
						for _, acct := range reloaded {
							keyID := strings.ToLower(strings.TrimSpace(acct.ChatGPTAccountID))
							keyEmail := strings.ToLower(strings.TrimSpace(acct.Email))
							stickyKey := keyEmail
							if stickyKey == "" {
								stickyKey = keyID
							}
							if stickyKey == "" {
								stickyKey = acct.ID
							}
							if pURL, ok := profProxies[stickyKey]; ok && proxyPool.Contains(pURL) && proxyPool.IsHealthy(pURL) {
								acct.Proxy = pURL
							} else if acct.Proxy == "" || !proxyPool.Contains(acct.Proxy) {
								acct.Proxy = proxyPool.Allocate()
							}
							banReason := ""
							disableReason := ""
							if keyID != "" {
								banReason = latestBanned[keyID]
								disableReason = latestDisabled[keyID]
							}
							if banReason == "" && keyEmail != "" {
								banReason = latestBanned[keyEmail]
							}
							if disableReason == "" && keyEmail != "" {
								disableReason = latestDisabled[keyEmail]
							}
							if banReason != "" {
								acct.Status = accounts.StatusBanned
								acct.LastError = banReason
								acct.Token = ""
							} else if disableReason != "" {
								acct.Status = accounts.StatusDisabled
								acct.LastError = disableReason
							} else if !acct.ExpiresAt.IsZero() && acct.ExpiresAt.Before(time.Now()) {
								acct.Status = accounts.StatusExpired
								acct.LastError = "Token 已过期"
							}
						}
						accountPool.SyncPersistentAccounts(reloaded)
					}
				}
				if changedTables["gateway_groups"] > 0 || changedTables["gateway_keys"] > 0 {
					if gwStore != nil {
						_ = gwStore.ReloadFromDB()
					}
				}
				if changedTables["system_setting_records"] > 0 {
					applyDBSystemSettings(database, &cfg, curProf)
					runtimeCtrl.ApplyRuntimeSettings(&cfg)
					log.Printf("[DB Sync] 检测到远程系统配置变更，已自动热重载内存配置、后台开关与号池策略 (profile=%s)", curProf)
				}
			},
			OnStatusChange: func(st db.SyncStatus) {
				detail := fmt.Sprintf("状态 %s · Outbox %d 条 · 推送 %d / 拉取 %d", st.State, st.OutboxPending, st.TotalPushed, st.TotalPulled)
				if st.LastError != "" {
					detail = fmt.Sprintf("降级重试中 (失败 %d 次): %s", st.ConsecutiveFailures, st.LastError)
				}
				healthTracker.MarkTick("db_materialized_sync", detail)
			},
		}
		syncEngine = db.NewSyncEngine(database, cfg.DatabaseURL, syncCfg)
		tables := append(db.DefaultSyncTables(),
			db.NewTypedSyncTable[gatewaykeys.Group](),
			db.NewTypedSyncTable[gatewaykeys.Key](),
		)
		syncEngine.RegisterTables(tables...)
		if err := syncEngine.PrepareLocal(); err != nil {
			log.Printf("[DB Sync] 本地 SQLite 同步触发器初始化失败: %v", err)
		} else {
			db.SetSyncEngine(syncEngine)
			syncEngine.Start()
			healthTracker.RegisterService(
				"db_materialized_sync",
				"数据库物化同步引擎",
				"worker",
				cfg.DBSyncPushInterval.String(),
				fmt.Sprintf("本地 SQLite (%s) <-> %s 异步双向同步中", primaryDSN, db.MaskDSN(cfg.DatabaseURL)),
				true,
				true,
			)
		}
	} else {
		db.SetSyncEngine(nil)
		disabledReason := "已禁用（DB_MATERIALIZE_ENABLED=false）"
		if cfg.DBMaterializeEnabled && !db.IsRemoteDSN(cfg.DatabaseURL) {
			disabledReason = "未启用（当前 DATABASE_URL 为本地 SQLite，无需额外物化）"
		}
		healthTracker.RegisterService(
			"db_materialized_sync",
			"数据库物化同步引擎",
			"worker",
			"",
			disabledReason,
			false,
			false,
		)
	}

	router := handler.RegisterRouterWithDeps(handler.RouterDeps{
		AccountPool:       accountPool,
		ProxyPool:         proxyPool,
		Registry:          reg,
		Config:            &cfg,
		KamiWorker:        kamiWorker,
		AuditLog:          auditLog,
		OpsLog:            opsLog,
		PromptPlaza:       plazaMgr,
		DB:                database,
		SyncEngine:        syncEngine,
		GatewayKeys:       gwStore,
		StorageEngine:     storageEngine,
		HealthTracker:     healthTracker,
		RuntimeController: runtimeCtrl,
	})

	quotaCtx, stopQuotaRefresh := context.WithCancel(context.Background())
	quotaRefreshDone := make(chan struct{})
	go func() {
		defer close(quotaRefreshDone)
		if plugin, _ := reg.Get("grok"); plugin != nil {
			if grok, ok := plugin.(*provider.GrokProvider); ok {
				grok.RunImageQuotaRefresh(quotaCtx)
			}
		}
	}()
	return &App{
		Router:        router,
		Config:        &cfg,
		AccountPool:   accountPool,
		HealthTracker: healthTracker,
		Cleanup: func() {
			stopQuotaRefresh()
			<-quotaRefreshDone
			if syncEngine != nil {
				syncEngine.Stop(5 * time.Second)
				healthTracker.MarkRunning("db_materialized_sync", false, "已完成停机刷盘并停止")
			}
			stopHealthCheck()
			stopRebalancer()
			healthTracker.MarkRunning("account_health_check", false, "已停止")
			stopTempGC()
			healthTracker.MarkRunning("temp_account_gc", false, "已停止")
			runtimeCtrl.Stop()
			if instanceLock != nil {
				_ = instanceLock.Release()
			}
			config.ResetRuntimePaths()
		},
	}, nil
}

// exchangeRefreshToken 用 refresh_token 换 access_token，使用账号自身的 Client（已绑定代理）
// applyPoolPolicy 读取「供应商 + 账号类型」热池阈值并注入号池。
func applyPoolPolicy(pool *accounts.Pool, providerID string, t accounts.AccountType) {
	pc := config.LoadPoolPolicy(providerID, t.String())
	pool.SetPolicy(t, accounts.PoolPolicy{
		ActiveTarget:   pc.ActiveTarget,
		MinHealthy:     pc.MinHealthy,
		MaxActive:      pc.MaxActive,
		RotateInterval: pc.RotateInterval,
		RotateRatio:    pc.RotateRatio,
		ActivateBatch:  pc.ActivateBatch,
	})
	if pc.ActiveTarget > 0 {
		log.Printf("[pool] %s/%s hot-pool policy: target=%d min_healthy=%d max_active=%d rotate=%s",
			providerID, t.String(), pc.ActiveTarget, pc.MinHealthy, pc.MaxActive, pc.RotateInterval)
	}
}

func exchangeRefreshToken(acct *accounts.Account) bool {
	if acct.RefreshToken == "" {
		return false
	}
	if acct.Client == nil {
		_ = acct.InitClient()
	}
	result, _, err := chatgpt.GETTokenForRefreshToken(acct.Client, acct.RefreshToken, "")
	if err != nil {
		acct.LastError = err.Error()
		if chatgpt.LooksLikeAccountBanned(0, err.Error()) {
			acct.Status = accounts.StatusBanned
		}
		return false
	}
	// 优先尝试 struct 形式 (*OpenAIAccessTokenWithSession 等)
	if r, ok := result.(interface{ GetAccessToken() string }); ok {
		if at := r.GetAccessToken(); at != "" {
			acct.Token = at
			acct.LastError = ""
			return true
		}
	}
	// fallback: map[string]interface{} (旧 API 直接返回 map)
	if data, ok := result.(map[string]interface{}); ok {
		if errVal, _ := data["error"].(string); errVal != "" {
			desc, _ := data["error_description"].(string)
			fullErr := errVal
			if desc != "" {
				fullErr = fmt.Sprintf("%s: %s", errVal, desc)
			}
			acct.LastError = fullErr
			if chatgpt.LooksLikeAccountBanned(0, fullErr) {
				acct.Status = accounts.StatusBanned
			}
			return false
		}
		if accessToken, ok := data["access_token"].(string); ok && accessToken != "" {
			acct.Token = accessToken
			acct.LastError = ""
			return true
		}
	}
	return false
}

// exchangeSessionToken 用 session_token 换 access_token。
// 必须全程使用普通 std client：指纹 TLS client 请求 /api/auth/session 时，
// 即使响应被 Cloudflare 拦截无法解析，OpenAI 端也已消费掉一次性轮换的会话令牌，
// 任何后续重试都会拿到匿名空会话。
// OpenAI 会话令牌为一次性轮换，成功后必须把新令牌写回文件并更新账号，
// 否则重启加载与 10 分钟健康续期都会拿已消费的旧令牌。
func exchangeSessionToken(acct *accounts.Account) bool {
	if acct.SessionToken == "" {
		return false
	}
	fetch := func(client httpclient.HttpClient) (string, string) {
		result, _, err := chatgpt.GETTokenForSessionToken(client, acct.SessionToken, acct.Proxy)
		if err != nil {
			return "", ""
		}
		if r, ok := result.(interface {
			GetAccessToken() string
			GetSessionToken() string
		}); ok {
			return r.GetAccessToken(), r.GetSessionToken()
		}
		if data, ok := result.(map[string]interface{}); ok {
			accessToken, _ := data["accessToken"].(string)
			sessionToken, _ := data["session_token"].(string)
			return accessToken, sessionToken
		}
		return "", ""
	}
	accessToken, rotated := fetch(bogdanfinn.NewStdClient())
	if accessToken == "" {
		return false
	}
	acct.Token = accessToken
	if rotated != "" && rotated != acct.SessionToken {
		oldToken := acct.SessionToken
		acct.SessionToken = rotated
		if db.GetDB() != nil {
			_ = accounts.SaveAccountToDB(db.GetDB(), acct)
		} else {
			persistRotatedSessionToken(oldToken, rotated, acct.TeamUserID)
		}
	}
	return true
}

// sessionTokenFileMu 保护 session_tokens.txt 的读-改-写，避免并发续期互相覆盖。
var sessionTokenFileMu sync.Mutex

// persistRotatedSessionToken 将轮换得到的新 session token 写回 session_tokens.txt，
// 只替换旧令牌所在行，保留其它账号的行；文件不存在时直接写入。
// 写入经临时文件 + rename，避免中途失败把整个凭据文件截断。
func persistRotatedSessionToken(oldToken, newToken, teamID string) {
	path := config.ActiveRuntimePaths().ResolvePath("session_tokens.txt")

	value := newToken
	if teamID != "" {
		value += ":" + teamID
	}

	sessionTokenFileMu.Lock()
	defer sessionTokenFileMu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		writeFileAtomic(path, []byte(value+"\n"))
		return
	}
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	replaced := false
	for i, line := range lines {
		// 与 accounts.LoadTokensFromFile 一致：token 在 ":" 前，其后为 team_id
		if strings.TrimSpace(strings.SplitN(strings.TrimSpace(line), ":", 2)[0]) == oldToken {
			lines[i] = value
			replaced = true
			break
		}
	}
	if !replaced {
		lines = append(lines, value)
	}
	writeFileAtomic(path, []byte(strings.Join(lines, "\n")+"\n"))
}

// writeFileAtomic 先写同目录临时文件再 rename，保证凭据文件不会被写成半截。
func writeFileAtomic(path string, data []byte) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp")
	if err != nil {
		_ = os.WriteFile(path, data, 0644)
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return
	}
	// Windows 下 rename 到已存在的文件需要先移除目标
	if runtime.GOOS == "windows" {
		_ = os.Remove(path)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		_ = os.WriteFile(path, data, 0644)
	}
}

// resolveMultiportEnabledForProfile 计算指定 Profile 的多端代理显式启用状态（向后兼容存量 vps Profile 已有 clash_sub 节点的场景）。
func resolveMultiportEnabledForProfile(database *gorm.DB, cfg *config.Config, profile string) bool {
	normProfile := db.NormalizeProfileName(profile)
	if database != nil {
		secret := config.ResolveSettingsSecret(cfg)
		if profRecs, err := db.LoadSystemSettingsByScope(database, normProfile); err == nil {
			if rec, ok := profRecs["CLASH_MULTIPORT_ENABLED"]; ok {
				if plain, decErr := db.DecodeSettingValue(rec, secret); decErr == nil {
					return strings.EqualFold(strings.TrimSpace(plain), "true")
				}
			}
		}
		if globalRecs, err := db.LoadSystemSettingsByScope(database, "global"); err == nil {
			if rec, ok := globalRecs["CLASH_MULTIPORT_ENABLED"]; ok {
				if plain, decErr := db.DecodeSettingValue(rec, secret); decErr == nil {
					return strings.EqualFold(strings.TrimSpace(plain), "true")
				}
			}
		}
	}
	if envVal, ok := config.LookupInitialEnv("CLASH_MULTIPORT_ENABLED"); ok {
		return strings.EqualFold(strings.TrimSpace(envVal), "true")
	}
	if cfg != nil && cfg.ClashMultiportEnabled {
		return true
	}
	// 平滑向后兼容：若存量 vps Profile 数据库已有 clash_sub 节点且未显式配置开关，默认视为启用
	if normProfile == "vps" && database != nil {
		if recs, err := db.LoadProxyRecordsByProfile(database, normProfile); err == nil {
			for _, r := range recs {
				if r.Source == "clash_sub" {
					return true
				}
			}
		}
	}
	return false
}

// loadProxyListForProfile 按指定 Runtime Profile 从数据库 / proxies.txt / PROXY_URL / http_proxy 加载代理列表并安全增量对齐（绝不覆写既有 Clash 节点元数据）
func loadProxyListForProfile(database *gorm.DB, profile string) ([]string, map[string]proxy.NodeMeta) {
	return loadProxyListForProfileWithPolicy(database, profile, true)
}

func loadProxyListForProfileWithPolicy(database *gorm.DB, profile string, multiportEnabled bool) ([]string, map[string]proxy.NodeMeta) {
	normProfile := db.NormalizeProfileName(profile)
	var proxies []string
	seen := make(map[string]bool)
	metas := make(map[string]proxy.NodeMeta)
	var missingToInsert []db.ProxyNodeRecord

	addProxy := func(raw string, meta proxy.NodeMeta, persistIfMissing bool) {
		clean := strings.TrimSpace(raw)
		if clean == "" || strings.HasPrefix(clean, "#") || seen[clean] {
			return
		}
		seen[clean] = true
		proxies = append(proxies, clean)
		if meta.Profile == "" {
			meta.Profile = normProfile
		}
		metas[clean] = meta
		if persistIfMissing {
			en := true
			missingToInsert = append(missingToInsert, db.ProxyNodeRecord{
				Profile:  normProfile,
				URL:      clean,
				NodeName: meta.NodeName,
				Region:   meta.Region,
				Source:   meta.Source,
				Port:     meta.Port,
				Protocol: meta.Protocol,
				Remark:   meta.Remark,
				Enabled:  &en,
				Status:   "active",
			})
		}
	}

	// 1. 优先从数据库读取当前 Profile 的全部已启用代理节点（受多端代理开关控制）
	var dbTotalCount int
	if database != nil {
		hasOwnClash := false
		if allRecs, err := db.LoadAllProxyRecordsByProfile(database, normProfile); err == nil {
			dbTotalCount = len(allRecs)
			for _, r := range allRecs {
				if r.Source == "clash_sub" {
					hasOwnClash = true
				}
				if !r.IsEnabled() {
					continue
				}
				if r.Source == "clash_sub" && !multiportEnabled {
					continue
				}
				en := true
				addProxy(r.URL, proxy.NodeMeta{
					ID:             r.ID,
					Profile:        r.Profile,
					NodeName:       r.NodeName,
					Region:         r.Region,
					Source:         r.Source,
					Port:           r.Port,
					Protocol:       r.Protocol,
					Remark:         r.Remark,
					Enabled:        &en,
					ExitIP:         r.ExitIP,
					DetectedRegion: r.DetectedRegion,
				}, false)
			}
		}
		if multiportEnabled && !hasOwnClash {
			if fallbackClash, srcProf := handler.LoadEffectiveMultiportClashRecords(database, nil, normProfile); len(fallbackClash) > 0 && srcProf != normProfile {
				for _, r := range fallbackClash {
					if !r.IsEnabled() {
						continue
					}
					en := true
					addProxy(r.URL, proxy.NodeMeta{
						ID:             r.ID,
						Profile:        r.Profile,
						NodeName:       r.NodeName,
						Region:         r.Region,
						Source:         r.Source,
						Port:           r.Port,
						Protocol:       r.Protocol,
						Remark:         r.Remark,
						Enabled:        &en,
						ExitIP:         r.ExitIP,
						DetectedRegion: r.DetectedRegion,
					}, false)
				}
			}
		}
	}

	// 2. 合并 proxies.txt（仅在当前 Profile 数据库尚无节点或为默认 home Profile 时增量导入缺失 URL，绝不覆写既有元数据）
	proxiesPath := config.ActiveRuntimePaths().ResolvePath("proxies.txt")
	if dbTotalCount == 0 || normProfile == "home" {
		if _, err := os.Stat(proxiesPath); err == nil {
			if data, err := os.ReadFile(proxiesPath); err == nil {
				for _, line := range strings.Split(string(data), "\n") {
					addProxy(line, proxy.NodeMeta{Profile: normProfile, Source: "manual"}, true)
				}
			}
		}
	}

	// 3. 仅当当前 Profile 数据库尚无任何代理节点时，才以 PROXY_URL / http_proxy 种子初始化，
	// 避免把全局兜底 PROXY_URL 混入已有独立节点池并污染元数据。
	if dbTotalCount == 0 {
		if p := strings.TrimSpace(os.Getenv("PROXY_URL")); p != "" {
			addProxy(p, proxy.NodeMeta{Profile: normProfile, Source: "env_seed"}, true)
		}
		if len(proxies) == 0 {
			if p := strings.TrimSpace(os.Getenv("http_proxy")); p != "" {
				addProxy(p, proxy.NodeMeta{Profile: normProfile, Source: "env_seed"}, true)
			}
		}
	}

	// 4. 仅增量写入真正缺失的节点记录，彻底修复重启覆写清空 Clash 节点名/地区元数据的 Bug
	if database != nil && len(missingToInsert) > 0 {
		_ = db.InsertMissingProxiesByProfile(database, normProfile, missingToInsert)
	} else if database == nil && len(proxies) > 0 {
		content := strings.Join(proxies, "\n") + "\n"
		_ = os.WriteFile(proxiesPath, []byte(content), 0644)
	}

	return proxies, metas
}

func loadProxyList(database *gorm.DB) []string {
	list, _ := loadProxyListForProfile(database, "home")
	return list
}

// seedAndApplySystemSettings 首次启动时将 .env 中的非空业务配置一次性写入 DB（updated_by="env_seed"），
// 并按 DB Profile > DB Global > .env > Default 优先级覆盖运行时 *config.Config 与进程环境变量。
func seedAndApplySystemSettings(database *gorm.DB, cfg *config.Config, activeProfile string) {
	if database == nil || cfg == nil {
		return
	}
	secret := config.ResolveSettingsSecret(cfg)
	globalRecs, err := db.LoadSystemSettingsByScope(database, "global")
	if err != nil {
		log.Printf("[Settings] 加载全局系统配置失败: %v", err)
		return
	}
	var profileRecs map[string]db.SystemSettingRecord
	normProf := config.NormalizeProfile(activeProfile)
	if normProf != "" && normProf != "global" {
		profileRecs, _ = db.LoadSystemSettingsByScope(database, normProf)
	}

	var seedItems []db.SystemSettingUpsertItem
	for _, spec := range config.Catalog() {
		if spec.ReadOnlyBootstrap {
			continue
		}
		if _, exists := globalRecs[spec.Key]; exists {
			continue
		}
		if _, exists := profileRecs[spec.Key]; exists {
			continue
		}
		if envVal, ok := config.LookupInitialEnv(spec.Key); ok && strings.TrimSpace(envVal) != "" {
			seedItems = append(seedItems, db.SystemSettingUpsertItem{
				Key:      spec.Key,
				Category: spec.Category,
				Value:    envVal,
				IsSecret: spec.IsSecret,
			})
		}
	}
	if len(seedItems) > 0 {
		if err := db.UpsertSystemSettings(database, "global", seedItems, secret, "env_seed"); err != nil {
			log.Printf("[Settings] 从 .env 迁移业务配置至数据库失败: %v", err)
		} else {
			log.Printf("[Settings] 已自动将 %d 项 .env 业务配置首次迁移写入数据库系统配置中心 (scope=global)", len(seedItems))
		}
	}

	applyDBSystemSettings(database, cfg, normProf)
}

func applyDBSystemSettings(database *gorm.DB, cfg *config.Config, activeProfile string) {
	if database == nil || cfg == nil {
		return
	}
	secret := config.ResolveSettingsSecret(cfg)
	globalRecs, err := db.LoadSystemSettingsByScope(database, "global")
	if err != nil {
		log.Printf("[Settings] 读取系统配置失败: %v", err)
		return
	}
	globalVals := make(map[string]string, len(globalRecs))
	for k, rec := range globalRecs {
		val, decErr := db.DecodeSettingValue(rec, secret)
		if decErr != nil {
			log.Printf("[Settings] 解密全局配置 %s 失败: %v", k, decErr)
			continue
		}
		globalVals[k] = val
	}

	profileVals := make(map[string]string)
	normProf := config.NormalizeProfile(activeProfile)
	if normProf != "" && normProf != "global" {
		if profRecs, err := db.LoadSystemSettingsByScope(database, normProf); err == nil {
			for k, rec := range profRecs {
				val, decErr := db.DecodeSettingValue(rec, secret)
				if decErr != nil {
					log.Printf("[Settings] 解密 Profile=%s 配置 %s 失败: %v", normProf, k, decErr)
					continue
				}
				profileVals[k] = val
			}
		}
	}

	effective, _ := config.BuildEffectiveMap(globalVals, profileVals)
	config.ApplyEffectiveMap(cfg, effective)
	syncRuntimeAndChatGPTConfig(cfg, config.ActiveRuntimePaths())
	if len(globalVals) > 0 || len(profileVals) > 0 {
		log.Printf("[Settings] 已加载并应用数据库系统配置（global=%d 项, profile[%s]=%d 项）", len(globalVals), normProf, len(profileVals))
	}
}

func syncRuntimeAndChatGPTConfig(cfg *config.Config, rp config.RuntimePaths) {
	if cfg == nil {
		return
	}
	cfg.ApplyRuntimePaths(rp)
	if strings.TrimSpace(cfg.BaseURL) != "" {
		chatgpt.BaseURL = strings.TrimSpace(cfg.BaseURL)
	}
	chatgpt.API_REVERSE_PROXY = cfg.APIReverseProxy
	chatgpt.FILES_REVERSE_PROXY = cfg.FilesReverseProxy
	chatgpt.SetDebugSentinel(cfg.DebugSentinel)
}
