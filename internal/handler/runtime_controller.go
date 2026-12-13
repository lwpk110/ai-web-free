package handler

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/chatgpt"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/health"
	"ai-web-free/internal/promptplaza"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
	"ai-web-free/internal/storage"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// RuntimeControllerDeps 聚合后台调度器与运行态热更新控制器的全部依赖。
type RuntimeControllerDeps struct {
	AccountPool   *accounts.Pool
	ProxyPool     *proxy.Pool
	Registry      *provider.Registry
	Config        *config.Config
	KamiWorker    *provider.KamiRenewWorker
	AuditLog      *audit.RingBuffer
	PromptPlaza   *promptplaza.Manager
	DB            *gorm.DB
	StorageEngine storage.StorageEngine
	HealthTracker *health.Tracker

	// 可选测试钩子：覆盖扫描周期与 Clash 同步执行器，避免单元测试等待真实定时器或访问外网。
	KamiFirstScanDelay  time.Duration
	KamiDueScanInterval time.Duration
	ClashFirstDelay     time.Duration
	ClashSyncFunc       func(ctx context.Context, cfg config.Config) (string, error)
}

// RuntimeController 统一托管可热启停的后台 Worker 与周期调度器（kami_renew_worker、
// kami_due_scan、prompt_plaza_sync、clash_multiport_sync），并与 health.Tracker 保持强一致。
type RuntimeController struct {
	opMu sync.Mutex
	mu   sync.Mutex

	accountPool   *accounts.Pool
	proxyPool     *proxy.Pool
	registry      *provider.Registry
	cfg           *config.Config
	kamiWorker    *provider.KamiRenewWorker
	auditLog      *audit.RingBuffer
	promptPlaza   *promptplaza.Manager
	db            *gorm.DB
	storageEngine storage.StorageEngine
	healthTracker *health.Tracker

	kamiFirstScanDelay  time.Duration
	kamiDueScanInterval time.Duration
	clashFirstDelay     time.Duration
	clashSyncFunc       func(ctx context.Context, cfg config.Config) (string, error)

	kamiScanStopCh  chan struct{}
	kamiScanDoneCh  chan struct{}
	kamiScanRunning bool

	promptSyncStop   func()
	promptSyncActive bool
	promptSyncHours  int

	clashStopCh chan struct{}
	clashDoneCh chan struct{}
	clashActive bool
	clashSig    string

	stopped bool
}

// NewRuntimeController 创建后台服务热切换与配置同步控制器。
func NewRuntimeController(deps RuntimeControllerDeps) *RuntimeController {
	kamiFirstDelay := deps.KamiFirstScanDelay
	if kamiFirstDelay <= 0 {
		kamiFirstDelay = 15 * time.Second
	}
	kamiInterval := deps.KamiDueScanInterval
	if kamiInterval <= 0 {
		kamiInterval = 10 * time.Minute
	}
	clashFirstDelay := deps.ClashFirstDelay
	if clashFirstDelay <= 0 {
		clashFirstDelay = 5 * time.Second
	}
	return &RuntimeController{
		accountPool:         deps.AccountPool,
		proxyPool:           deps.ProxyPool,
		registry:            deps.Registry,
		cfg:                 deps.Config,
		kamiWorker:          deps.KamiWorker,
		auditLog:            deps.AuditLog,
		promptPlaza:         deps.PromptPlaza,
		db:                  deps.DB,
		storageEngine:       deps.StorageEngine,
		healthTracker:       deps.HealthTracker,
		kamiFirstScanDelay:  kamiFirstDelay,
		kamiDueScanInterval: kamiInterval,
		clashFirstDelay:     clashFirstDelay,
		clashSyncFunc:       deps.ClashSyncFunc,
	}
}

// Start 在冷启动阶段按配置初始化并拉起全部启用的后台服务。
func (c *RuntimeController) Start(cfg *config.Config) {
	if c == nil {
		return
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.reconcileLocked(cfg, true)
}

// Reconcile 在系统配置热更新后动态启停、重建周期或同步更新各后台服务与健康状态。
func (c *RuntimeController) Reconcile(cfg *config.Config) {
	if c == nil {
		return
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.reconcileLocked(cfg, false)
}

// ApplyRuntimeSettings 执行全量配置热同步（供应商、号池、代理、审计、存储与后台调度器）。
func (c *RuntimeController) ApplyRuntimeSettings(cfg *config.Config) {
	if c == nil {
		return
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()

	if cfg != nil {
		c.cfg = cfg
	}
	ApplyNonSchedulerRuntimeSettings(RuntimeApplyDeps{
		AccountPool:   c.accountPool,
		ProxyPool:     c.proxyPool,
		Registry:      c.registry,
		Config:        c.cfg,
		KamiWorker:    c.kamiWorker,
		AuditLog:      c.auditLog,
		DB:            c.db,
		StorageEngine: c.storageEngine,
	})
	c.reconcileLocked(c.cfg, false)
}

// Stop 优雅停止全部受控后台调度器与卡密续期 Worker。
func (c *RuntimeController) Stop() {
	if c == nil {
		return
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()

	c.mu.Lock()
	c.stopped = true
	kamiScanWasRunning := c.kamiScanRunning
	promptWasActive := c.promptSyncActive
	promptStop := c.promptSyncStop
	c.promptSyncStop = nil
	c.promptSyncActive = false
	clashWasActive := c.clashActive
	c.mu.Unlock()

	c.stopKamiScan()
	if promptStop != nil {
		promptStop()
	}
	c.stopClashSync()

	kamiWorkerWasStarted := c.kamiWorker != nil && c.kamiWorker.IsStarted()
	if c.kamiWorker != nil {
		c.kamiWorker.Stop()
	}

	if c.healthTracker != nil {
		if kamiScanWasRunning {
			c.healthTracker.MarkRunning("kami_due_scan", false, "已停止")
		}
		if kamiWorkerWasStarted {
			c.healthTracker.MarkRunning("kami_renew_worker", false, "已停止")
		}
		if promptWasActive {
			c.healthTracker.MarkRunning("prompt_plaza_sync", false, "已停止")
		}
		if clashWasActive {
			c.healthTracker.MarkRunning("clash_multiport_sync", false, "已停止")
		}
	}
}

func (c *RuntimeController) reconcileLocked(cfg *config.Config, initialBoot bool) {
	if cfg == nil {
		cfg = c.cfg
	} else {
		c.cfg = cfg
	}
	if cfg == nil {
		return
	}

	c.mu.Lock()
	stopped := c.stopped
	c.mu.Unlock()
	if stopped {
		return
	}

	c.reconcileKami(cfg, initialBoot)
	c.reconcilePromptPlaza(cfg)
	c.reconcileClashSync(cfg)
}

func (c *RuntimeController) reconcileKami(cfg *config.Config, initialBoot bool) {
	if c.kamiWorker != nil {
		c.kamiWorker.SetHeadless(cfg.KamiHeadless)
		c.kamiWorker.SetDefaultProxy(ResolveDefaultProxy(cfg, c.proxyPool))
	}

	if cfg.KamiAutoRenew {
		wasWorkerStarted := c.kamiWorker != nil && c.kamiWorker.IsStarted()
		if c.kamiWorker != nil {
			c.kamiWorker.Start()
			if c.healthTracker != nil {
				c.healthTracker.RegisterService(
					"kami_renew_worker",
					"卡密自动续期 Worker",
					"worker",
					"",
					"串行无头浏览器续期消费者已就绪",
					true,
					true,
				)
			}
		}

		c.mu.Lock()
		scanRunning := c.kamiScanRunning
		c.mu.Unlock()

		if !scanRunning && c.kamiWorker != nil {
			c.startKamiScan()
			if c.healthTracker != nil {
				c.healthTracker.RegisterService(
					"kami_due_scan",
					"卡密到期扫描调度",
					"scheduler",
					c.kamiDueScanInterval.String(),
					"每 10 分钟扫描 24 小时内到期的卡密账号",
					true,
					true,
				)
			}
		}

		if !initialBoot && !wasWorkerStarted && c.kamiWorker != nil {
			added := c.kamiWorker.EnqueueDue(24 * time.Hour)
			if c.healthTracker != nil {
				c.healthTracker.MarkTick("kami_due_scan", fmt.Sprintf("热开启即时到期扫描入队 %d 项", added))
			}
		}
		return
	}

	// KAMI_AUTO_RENEW=false：先停扫描器再停 Worker，避免新任务在关闭前重新入队
	c.stopKamiScan()
	if c.kamiWorker != nil {
		c.kamiWorker.Stop()
	}
	if c.healthTracker != nil {
		c.healthTracker.RegisterService(
			"kami_renew_worker",
			"卡密自动续期 Worker",
			"worker",
			"",
			"已禁用（KAMI_AUTO_RENEW=false）",
			false,
			false,
		)
		c.healthTracker.RegisterService(
			"kami_due_scan",
			"卡密到期扫描调度",
			"scheduler",
			c.kamiDueScanInterval.String(),
			"已禁用（KAMI_AUTO_RENEW=false）",
			false,
			false,
		)
	}
}

func (c *RuntimeController) startKamiScan() {
	c.mu.Lock()
	if c.kamiScanRunning || c.stopped || c.kamiWorker == nil {
		c.mu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	c.kamiScanStopCh = stopCh
	c.kamiScanDoneCh = doneCh
	c.kamiScanRunning = true
	firstDelay := c.kamiFirstScanDelay
	interval := c.kamiDueScanInterval
	worker := c.kamiWorker
	tracker := c.healthTracker
	c.mu.Unlock()

	go func() {
		defer close(doneCh)
		firstScan := time.NewTimer(firstDelay)
		ticker := time.NewTicker(interval)
		defer firstScan.Stop()
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-firstScan.C:
				worker.EnqueueDue(24 * time.Hour)
				if tracker != nil {
					tracker.MarkTick("kami_due_scan", "已完成到期卡密扫描入队")
				}
			case <-ticker.C:
				worker.EnqueueDue(24 * time.Hour)
				if tracker != nil {
					tracker.MarkTick("kami_due_scan", "已完成定时到期卡密扫描")
				}
			}
		}
	}()
}

func (c *RuntimeController) stopKamiScan() {
	c.mu.Lock()
	if !c.kamiScanRunning {
		c.mu.Unlock()
		return
	}
	stopCh := c.kamiScanStopCh
	doneCh := c.kamiScanDoneCh
	c.kamiScanRunning = false
	c.kamiScanStopCh = nil
	c.kamiScanDoneCh = nil
	if stopCh != nil {
		close(stopCh)
	}
	c.mu.Unlock()

	if doneCh != nil {
		<-doneCh
	}
}

func (c *RuntimeController) reconcilePromptPlaza(cfg *config.Config) {
	if c.promptPlaza == nil {
		return
	}
	hours := cfg.PromptSyncIntervalHours

	c.mu.Lock()
	active := c.promptSyncActive
	prevHours := c.promptSyncHours
	prevStop := c.promptSyncStop
	c.mu.Unlock()

	if hours <= 0 {
		if prevStop != nil {
			prevStop()
		}
		c.mu.Lock()
		c.promptSyncStop = nil
		c.promptSyncActive = false
		c.promptSyncHours = hours
		c.mu.Unlock()
		if c.healthTracker != nil {
			c.healthTracker.RegisterService(
				"prompt_plaza_sync",
				"提示词广场热榜同步",
				"scheduler",
				"",
				"已禁用（PROMPT_SYNC_INTERVAL_HOURS<=0）",
				false,
				false,
			)
		}
		return
	}

	if active && prevHours == hours {
		return
	}

	if prevStop != nil {
		prevStop()
	}
	interval := time.Duration(hours) * time.Hour
	nextStop := c.promptPlaza.StartScheduler(interval)
	c.mu.Lock()
	c.promptSyncStop = nextStop
	c.promptSyncActive = true
	c.promptSyncHours = hours
	c.mu.Unlock()

	if c.healthTracker != nil {
		c.healthTracker.RegisterService(
			"prompt_plaza_sync",
			"提示词广场热榜同步",
			"scheduler",
			interval.String(),
			"后台周期性拉取多源提示词与预览图",
			true,
			true,
		)
	}
}

func clashSyncSignature(cfg config.Config) string {
	return strings.Join([]string{
		strings.TrimSpace(cfg.ClashSubURL),
		fmt.Sprintf("%d", cfg.ClashSyncIntervalHours),
		db.NormalizeProfileName(cfg.ClashSubProfile),
		strings.TrimSpace(cfg.ClashMultiportHost),
		fmt.Sprintf("%d", cfg.ClashMultiportStart),
		fmt.Sprintf("%d", cfg.ClashMultiportMax),
		cfg.ClashExcludeRegex,
		strings.TrimSpace(cfg.ClashPriorityRegions),
		strings.TrimSpace(cfg.MihomoConfigPath),
		strings.TrimSpace(cfg.MihomoAPIURL),
		strings.TrimSpace(cfg.MihomoAPISecret),
		strings.TrimSpace(cfg.MihomoInterfaceName),
	}, "\x00")
}

func (c *RuntimeController) reconcileClashSync(cfg *config.Config) {
	enabled := strings.TrimSpace(cfg.ClashSubURL) != "" && cfg.ClashSyncIntervalHours > 0
	if !enabled {
		c.stopClashSync()
		if c.healthTracker != nil {
			c.healthTracker.RegisterService(
				"clash_multiport_sync",
				"Clash 订阅多端口同步器",
				"scheduler",
				"",
				"未启用自动定时同步（未设置 CLASH_SUB_URL 或 CLASH_SYNC_INTERVAL_HOURS<=0，支持管理台手动触发）",
				false,
				false,
			)
		}
		return
	}

	snap := *cfg
	sig := clashSyncSignature(snap)

	c.mu.Lock()
	alreadyActive := c.clashActive && c.clashSig == sig
	c.mu.Unlock()
	if alreadyActive {
		return
	}

	c.stopClashSync()
	c.startClashSync(snap, sig)

	clashInterval := time.Duration(snap.ClashSyncIntervalHours) * time.Hour
	if c.healthTracker != nil {
		c.healthTracker.RegisterService(
			"clash_multiport_sync",
			"Clash 订阅多端口同步器",
			"scheduler",
			clashInterval.String(),
			fmt.Sprintf("自动拉取机场订阅并映射端口 %d..%d 至 Profile %s", snap.ClashMultiportStart, snap.ClashMultiportStart+snap.ClashMultiportMax-1, snap.ClashSubProfile),
			true,
			true,
		)
	}
}

func (c *RuntimeController) startClashSync(snap config.Config, sig string) {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	c.clashStopCh = stopCh
	c.clashDoneCh = doneCh
	c.clashActive = true
	c.clashSig = sig
	firstDelay := c.clashFirstDelay
	customSyncFn := c.clashSyncFunc
	database := c.db
	proxyPool := c.proxyPool
	accountPool := c.accountPool
	tracker := c.healthTracker
	c.mu.Unlock()

	clashInterval := time.Duration(snap.ClashSyncIntervalHours) * time.Hour
	runOnce := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		if customSyncFn != nil {
			detail, err := customSyncFn(ctx, snap)
			if err != nil {
				log.Printf("[ClashSync] 自动同步机场订阅失败: %v", err)
				if tracker != nil {
					tracker.MarkTick("clash_multiport_sync", "同步失败: "+err.Error())
				}
				return
			}
			if tracker != nil {
				tracker.MarkTick("clash_multiport_sync", detail)
			}
			return
		}

		targetProf := db.NormalizeProfileName(snap.ClashSubProfile)
		existingPorts := make(map[string]int)
		if database != nil {
			if existing, err := db.LoadProxyRecordsByProfile(database, targetProf); err == nil {
				for _, r := range existing {
					if r.Source == "clash_sub" && r.NodeName != "" && r.Port > 0 {
						existingPorts[r.NodeName] = r.Port
					}
				}
			}
		}
		res, err := proxy.SyncClashSubscription(ctx, proxy.ClashSyncOptions{
			SubURL:          snap.ClashSubURL,
			TargetProfile:   targetProf,
			ListenHost:      snap.ClashMultiportHost,
			StartPort:       snap.ClashMultiportStart,
			MaxPorts:        snap.ClashMultiportMax,
			ExcludeRegex:    snap.ClashExcludeRegex,
			PriorityRegions: snap.ClashPriorityRegions,
			ConfigPath:      config.ResolveMihomoConfigPath(snap.MihomoConfigPath, snap.DataRoot),
			MihomoAPIURL:    snap.MihomoAPIURL,
			MihomoAPISecret: snap.MihomoAPISecret,
			InterfaceName:   snap.MihomoInterfaceName,
			WriteConfig:     true,
			ReloadMihomo:    true,
			ExistingPorts:   existingPorts,
		})
		if err != nil {
			log.Printf("[ClashSync] 自动同步机场订阅失败: %v", err)
			if tracker != nil {
				tracker.MarkTick("clash_multiport_sync", "同步失败: "+err.Error())
			}
			return
		}
		clashRecords := make([]db.ProxyNodeRecord, 0, len(res.MappedNodes))
		for _, item := range res.MappedNodes {
			clashRecords = append(clashRecords, db.ProxyNodeRecord{
				Profile:  targetProf,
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
			_ = db.ReplaceClashProxiesByProfile(database, targetProf, clashRecords)
		}
		if proxyPool != nil && proxyPool.ActiveProfile() == targetProf {
			mpEnabled := ResolveMultiportEnabled(database, &snap, targetProf)
			records, _ := db.LoadProxyRecordsByProfile(database, targetProf)
			urls := make([]string, 0, len(records))
			metas := make(map[string]proxy.NodeMeta, len(records))
			for _, r := range records {
				if r.Source == "clash_sub" && !mpEnabled {
					continue
				}
				en := r.IsEnabled()
				urls = append(urls, r.URL)
				metas[r.URL] = proxy.NodeMeta{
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
			proxyPool.Replace(urls)
			proxyPool.SetNodeMetas(metas)
			if accountPool != nil {
				accountPool.ReconcileProxies(
					func(u string) bool { return !proxyPool.Contains(u) || !proxyPool.IsHealthy(u) },
					func(excl map[string]bool) string { return proxyPool.AllocateHealthy(excl) },
				)
			}
		}
		detail := fmt.Sprintf("已同步 %d 个多端口节点 (%d..%d) 至 Profile %s", res.MappedCount, res.StartPort, res.EndPort, targetProf)
		log.Printf("[ClashSync] %s", detail)
		if tracker != nil {
			tracker.MarkTick("clash_multiport_sync", detail)
		}
	}

	go func() {
		defer close(doneCh)
		firstTimer := time.NewTimer(firstDelay)
		ticker := time.NewTicker(clashInterval)
		defer firstTimer.Stop()
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-firstTimer.C:
				runOnce()
			case <-ticker.C:
				runOnce()
			}
		}
	}()
}

func (c *RuntimeController) stopClashSync() {
	c.mu.Lock()
	if !c.clashActive {
		c.mu.Unlock()
		return
	}
	stopCh := c.clashStopCh
	doneCh := c.clashDoneCh
	c.clashActive = false
	c.clashSig = ""
	c.clashStopCh = nil
	c.clashDoneCh = nil
	if stopCh != nil {
		close(stopCh)
	}
	c.mu.Unlock()

	if doneCh != nil {
		<-doneCh
	}
}

// RuntimeApplyDeps 聚合非定时调度类的实时配置热应用目标组件。
type RuntimeApplyDeps struct {
	AccountPool   *accounts.Pool
	ProxyPool     *proxy.Pool
	Registry      *provider.Registry
	Config        *config.Config
	KamiWorker    *provider.KamiRenewWorker
	AuditLog      *audit.RingBuffer
	DB            *gorm.DB
	StorageEngine storage.StorageEngine
}

// ResolveDefaultProxy 按 PROXY_URL -> HTTP_PROXY -> proxyPool 首节点解析卡密浏览器默认代理。
func ResolveDefaultProxy(cfg *config.Config, proxyPool *proxy.Pool) string {
	if cfg != nil {
		if p := strings.TrimSpace(cfg.ProxyURL); p != "" {
			return p
		}
		if p := strings.TrimSpace(cfg.HTTPProxy); p != "" {
			return p
		}
	}
	if proxyPool != nil {
		if list := proxyPool.List(); len(list) > 0 {
			return list[0]
		}
	}
	return ""
}

// ReconcileFreeAccounts 在开启 FREE_ACCOUNTS 时按当前号池缺口即时生成匿名 noauth UUID 账号并持久化。
func ReconcileFreeAccounts(pool *accounts.Pool, proxyPool *proxy.Pool, database *gorm.DB, cfg *config.Config) int {
	if pool == nil || cfg == nil || !cfg.FreeAccounts || cfg.FreeAccountsNum <= 0 {
		return 0
	}
	existing := pool.Stats().NoAuthCount
	if existing >= cfg.FreeAccountsNum {
		return 0
	}
	need := cfg.FreeAccountsNum - existing
	created := make([]*accounts.Account, 0, need)
	for i := 0; i < need; i++ {
		uid := uuid.NewString()
		acct := accounts.CreateAccount(uid, accounts.TypeNoAuth, accounts.DefaultProfiles)
		if proxyPool != nil {
			acct.Proxy = proxyPool.Allocate()
		}
		acct.Status = accounts.StatusActive
		pool.AddAccount(acct)
		created = append(created, acct)
	}
	if database != nil && len(created) > 0 {
		if err := accounts.BatchSaveAccountsToDB(database, created); err != nil {
			log.Printf("[Settings] 热生成免登 UUID 账号写入数据库失败: %v", err)
		}
	}
	return len(created)
}

// ApplyNonSchedulerRuntimeSettings 将最新 *config.Config 热同步至 ChatGPT 协议变量、供应商插件、
// 号池热池策略、免登账号补充、代理池、审计落盘配置、七牛云存储客户端与卡密 Worker 参数。
func ApplyNonSchedulerRuntimeSettings(deps RuntimeApplyDeps) {
	cfg := deps.Config
	if cfg != nil {
		cfg.ApplyRuntimePaths(config.ActiveRuntimePaths())
		if strings.TrimSpace(cfg.BaseURL) != "" {
			chatgpt.BaseURL = strings.TrimSpace(cfg.BaseURL)
		}
		chatgpt.API_REVERSE_PROXY = cfg.APIReverseProxy
		chatgpt.FILES_REVERSE_PROXY = cfg.FilesReverseProxy
		chatgpt.SetDebugSentinel(cfg.DebugSentinel)
	}

	if deps.Registry != nil && cfg != nil {
		provider.ApplyConfig(deps.Registry, cfg)
	}

	if deps.AccountPool != nil {
		for _, acctType := range []accounts.AccountType{accounts.TypeFree, accounts.TypePUID} {
			pc := config.LoadPoolPolicy("chatgpt", acctType.String())
			deps.AccountPool.SetPolicy(acctType, accounts.PoolPolicy{
				ActiveTarget:   pc.ActiveTarget,
				MinHealthy:     pc.MinHealthy,
				MaxActive:      pc.MaxActive,
				RotateInterval: pc.RotateInterval,
				RotateRatio:    pc.RotateRatio,
				ActivateBatch:  pc.ActivateBatch,
			})
		}
		deps.AccountPool.Rebalance()
		ReconcileFreeAccounts(deps.AccountPool, deps.ProxyPool, deps.DB, cfg)
	}

	if deps.ProxyPool != nil && cfg != nil {
		deps.ProxyPool.SetBreakerPolicy(proxy.BreakerPolicy{
			FailThreshold:     cfg.ProxyBreakerFailThreshold,
			Cooldown:          time.Duration(cfg.ProxyBreakerCooldownSec) * time.Second,
			BackoffEnabled:    cfg.ProxyBreakerBackoffEnabled,
			MaxCooldown:       time.Duration(cfg.ProxyBreakerMaxCooldownSec) * time.Second,
			SingleNodeProtect: cfg.ProxySingleNodeProtect,
			ProbeURL:          cfg.ProxyProbeURL,
			ProbeTimeout:      time.Duration(cfg.ProxyProbeTimeoutSec) * time.Second,
		})
		// 热同步当前激活 Profile 的运行时代理节点：
		// 1) 严格按多端代理开关过滤 clash_sub 节点；
		// 2) 对 PROXY_URL (source="env_seed") 做替换/清除对齐，彻底修复旧版只追加不删除的 Bug。
		activeProf := deps.ProxyPool.ActiveProfile()
		nextGlobalProxy := strings.TrimSpace(cfg.ProxyURL)
		urls := make([]string, 0)
		seen := make(map[string]bool)
		metas := make(map[string]proxy.NodeMeta)

		if deps.DB != nil {
			mpEnabled := ResolveMultiportEnabled(deps.DB, cfg, activeProf)
			hasOwnClash := false
			if records, err := db.LoadProxyRecordsByProfile(deps.DB, activeProf); err == nil {
				for _, r := range records {
					if r.Source == "clash_sub" {
						hasOwnClash = true
						if !mpEnabled {
							continue
						}
					}
					u := strings.TrimSpace(r.URL)
					if u == "" || seen[u] {
						continue
					}
					// 旧的 env_seed 节点若已不再等于当前 PROXY_URL，自动剔除
					if r.Source == "env_seed" && u != nextGlobalProxy {
						continue
					}
					en := r.IsEnabled()
					seen[u] = true
					urls = append(urls, u)
					metas[u] = proxy.NodeMeta{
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
			if mpEnabled && !hasOwnClash {
				if fallbackClash, srcProf := LoadEffectiveMultiportClashRecords(deps.DB, cfg, activeProf); len(fallbackClash) > 0 && srcProf != activeProf {
					for _, r := range fallbackClash {
						if !r.IsEnabled() {
							continue
						}
						u := strings.TrimSpace(r.URL)
						if u == "" || seen[u] {
							continue
						}
						en := r.IsEnabled()
						seen[u] = true
						urls = append(urls, u)
						metas[u] = proxy.NodeMeta{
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
		} else {
			for _, snap := range deps.ProxyPool.Snapshots(nil) {
				if snap.Source == "env_seed" && snap.URL != nextGlobalProxy {
					continue
				}
				if seen[snap.URL] {
					continue
				}
				seen[snap.URL] = true
				urls = append(urls, snap.URL)
				en := snap.Enabled
				metas[snap.URL] = proxy.NodeMeta{
					ID:             snap.ID,
					Profile:        snap.Profile,
					NodeName:       snap.NodeName,
					Region:         snap.Region,
					Source:         snap.Source,
					Port:           snap.Port,
					Protocol:       snap.Protocol,
					Remark:         snap.Remark,
					Enabled:        &en,
					ExitIP:         snap.ExitIP,
					DetectedRegion: snap.DetectedRegion,
				}
			}
		}

		if nextGlobalProxy != "" && !seen[nextGlobalProxy] {
			en := true
			seen[nextGlobalProxy] = true
			urls = append(urls, nextGlobalProxy)
			metas[nextGlobalProxy] = proxy.NodeMeta{
				Profile:  activeProf,
				NodeName: "默认全局代理 (PROXY_URL)",
				Source:   "env_seed",
				Enabled:  &en,
			}
		}
		deps.ProxyPool.Replace(urls)
		deps.ProxyPool.SetNodeMetas(metas)
	}

	if deps.AuditLog != nil && cfg != nil {
		deps.AuditLog.Reconfigure(cfg.AuditLogFile, cfg.AuditLogMaxMB)
	}

	if te, ok := deps.StorageEngine.(*storage.TieredStorageEngine); ok && te != nil && cfg != nil {
		if cfg.QiniuAccessKey != "" && cfg.QiniuSecretKey != "" && cfg.QiniuBucket != "" {
			te.SetQiniuClient(storage.NewQiniuClient(storage.QiniuConfig{
				AccessKey: cfg.QiniuAccessKey,
				SecretKey: cfg.QiniuSecretKey,
				Bucket:    cfg.QiniuBucket,
				Domain:    cfg.QiniuDomain,
				Region:    cfg.QiniuRegion,
				UploadURL: cfg.QiniuUploadURL,
			}))
		} else {
			te.SetQiniuClient(nil)
		}
	}

	if deps.KamiWorker != nil && cfg != nil {
		deps.KamiWorker.SetHeadless(cfg.KamiHeadless)
		deps.KamiWorker.SetDefaultProxy(ResolveDefaultProxy(cfg, deps.ProxyPool))
	}
}
