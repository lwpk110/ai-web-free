package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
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

	"github.com/gin-gonic/gin"
)

func TestReloadSystemSettingsHotToggleKamiSchedulersAndComponents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevDB := db.GetDB()
	prevDebugSentinel := chatgpt.IsDebugSentinel()

	// 清空影响 BuildEffectiveMap 的环境变量快照
	for _, k := range []string{
		"KAMI_AUTO_RENEW", "KAMI_HEADLESS", "FREE_ACCOUNTS", "FREE_ACCOUNTS_NUM",
		"PROMPT_SYNC_INTERVAL_HOURS", "CLASH_SUB_URL", "CLASH_SYNC_INTERVAL_HOURS",
		"DEBUG_SENTINEL", "AUDIT_LOG_FILE", "AUDIT_LOG_MAX_MB",
		"QINIU_ACCESS_KEY", "QINIU_SECRET_KEY", "QINIU_BUCKET",
		"SILICONFLOW_API_KEY", "DASHSCOPE_API_KEY", "GROK_CREDENTIAL_LLM_ENABLED",
		"STORAGE_DIR",
	} {
		t.Setenv(k, "")
	}
	config.RefreshInitialEnvSnapshot()

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "hot_reload.db")
	testDB, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() {
		chatgpt.SetDebugSentinel(prevDebugSentinel)
		if sqlDB, err := testDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		db.SetDB(prevDB)
		config.RefreshInitialEnvSnapshot()
	})

	// Mock PromptPlaza 外部源避免测试发外网请求
	plazaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer plazaSrv.Close()

	pool := accounts.NewPool(nil)
	kamiAcct := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
	kamiAcct.ID = "kami-hot-1"
	kamiAcct.Email = "kami-hot@example.com"
	kamiAcct.Password = "pass"
	kamiAcct.TOTPSecret = "JBSWY3DPEHPK3PXP"
	kamiAcct.Status = accounts.StatusExpired
	pool.AddAccount(kamiAcct)

	proxyPool := proxy.NewPool([]string{"http://127.0.0.1:18888"})
	proxyPool.SetActiveProfile("home")

	cfg := &config.Config{
		KamiAutoRenew:           false,
		KamiHeadless:            true,
		FreeAccounts:            false,
		FreeAccountsNum:         0,
		PromptSyncIntervalHours: 0,
		ClashSyncIntervalHours:  0,
		StorageDir:              filepath.Join(tmpDir, "storage"),
	}

	localStore, err := storage.NewLocalStorageEngine(cfg.StorageDir)
	if err != nil {
		t.Fatalf("NewLocalStorageEngine failed: %v", err)
	}
	tieredStore := storage.NewTieredStorageEngine(localStore, nil)

	auditLog := audit.NewRingBuffer(100, "", 10)
	chatgptPlugin := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, chatgptPlugin)

	var renewCalls atomic.Int32
	var lastHeadless atomic.Bool
	kamiWorker := provider.NewKamiRenewWorker(pool, "", cfg.KamiHeadless, nil, auditLog)
	kamiWorker.SetLoginExecutor(func(acct *accounts.Account, _ string, headless bool) provider.KamiLoginOutcome {
		renewCalls.Add(1)
		lastHeadless.Store(headless)
		return provider.KamiLoginOutcome{
			Email:       acct.Email,
			OK:          true,
			AccessToken: "hot-renewed-tok-" + acct.ID,
			ExpiresAt:   time.Now().Add(72 * time.Hour).Unix(),
		}
	})
	chatgptPlugin.SetAuditLog(auditLog)
	chatgptPlugin.SetKamiWorker(kamiWorker)

	plazaMgr := promptplaza.NewManager(promptplaza.Options{
		Endpoints: promptplaza.Endpoints{
			CivitaiURL:     plazaSrv.URL,
			LexicaURL:      plazaSrv.URL,
			RedditURL:      plazaSrv.URL,
			HuggingFaceURL: plazaSrv.URL,
		},
		HTTPTimeout: time.Second,
	})

	healthTracker := health.NewTracker()
	var clashSyncTicks atomic.Int32
	ctrl := NewRuntimeController(RuntimeControllerDeps{
		AccountPool:         pool,
		ProxyPool:           proxyPool,
		Registry:            reg,
		Config:              cfg,
		KamiWorker:          kamiWorker,
		AuditLog:            auditLog,
		PromptPlaza:         plazaMgr,
		DB:                  testDB,
		StorageEngine:       tieredStore,
		HealthTracker:       healthTracker,
		KamiFirstScanDelay:  15 * time.Second,
		KamiDueScanInterval: 10 * time.Minute,
		ClashFirstDelay:     20 * time.Millisecond,
		ClashSyncFunc: func(ctx context.Context, snap config.Config) (string, error) {
			clashSyncTicks.Add(1)
			return "mock clash synced: " + snap.ClashSubURL, nil
		},
	})
	t.Cleanup(ctrl.Stop)
	ctrl.Start(cfg)

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool:       pool,
		ProxyPool:         proxyPool,
		Registry:          reg,
		Config:            cfg,
		KamiWorker:        kamiWorker,
		AuditLog:          auditLog,
		PromptPlaza:       plazaMgr,
		DB:                testDB,
		StorageEngine:     tieredStore,
		HealthTracker:     healthTracker,
		RuntimeController: ctrl,
	})

	findSvc := func(name string) (health.BackgroundServiceStatus, bool) {
		for _, s := range healthTracker.Snapshot() {
			if s.Name == name {
				return s, true
			}
		}
		return health.BackgroundServiceStatus{}, false
	}

	// 1. 初始冷启动态：KAMI_AUTO_RENEW=false，调度器均为 disabled
	if kamiWorker.IsStarted() {
		t.Fatalf("expected kamiWorker initially stopped")
	}
	for _, svcName := range []string{"kami_renew_worker", "kami_due_scan", "prompt_plaza_sync", "clash_multiport_sync"} {
		svc, ok := findSvc(svcName)
		if !ok || svc.Enabled || svc.Running || svc.Status != "disabled" {
			t.Fatalf("expected %s initially disabled, got ok=%v svc=%+v", svcName, ok, svc)
		}
	}

	// 2. 热开启 KAMI_AUTO_RENEW=true, KAMI_HEADLESS=false, FREE_ACCOUNTS=true (5), 调度间隔, DEBUG_SENTINEL, 审计文件, 七牛与多模态 Key
	hotAuditFile := filepath.Join(tmpDir, "hot_audit.jsonl")
	putBody1, _ := json.Marshal(map[string]any{
		"scope": "global",
		"values": map[string]string{
			"KAMI_AUTO_RENEW":             "true",
			"KAMI_HEADLESS":               "false",
			"FREE_ACCOUNTS":               "true",
			"FREE_ACCOUNTS_NUM":           "5",
			"PROMPT_SYNC_INTERVAL_HOURS":  "4",
			"CLASH_SUB_URL":               "https://sub.example.com/test",
			"CLASH_SYNC_INTERVAL_HOURS":   "6",
			"DEBUG_SENTINEL":              "true",
			"AUDIT_LOG_FILE":              hotAuditFile,
			"AUDIT_LOG_MAX_MB":            "15",
			"QINIU_ACCESS_KEY":            "ak-hot-123",
			"QINIU_SECRET_KEY":            "sk-hot-456",
			"QINIU_BUCKET":                "bucket-hot",
			"SILICONFLOW_API_KEY":         "sk-sf-1,sk-sf-2",
			"DASHSCOPE_API_KEY":           "dsk-hot-1",
			"GROK_CREDENTIAL_LLM_ENABLED": "true",
		},
	})
	req := httptest.NewRequest(http.MethodPut, "/admin/api/v1/settings", strings.NewReader(string(putBody1)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT settings step 2 expected 200, got %d: %s", w.Code, w.Body.String())
	}

	if !kamiWorker.IsStarted() || kamiWorker.Headless() {
		t.Fatalf("expected kamiWorker started=true headless=false, got started=%v headless=%v", kamiWorker.IsStarted(), kamiWorker.Headless())
	}

	// KAMI_AUTO_RENEW 热开启必须立即触发一次 EnqueueDue(24*time.Hour)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if renewCalls.Load() >= 1 && !kamiWorker.Stats().Running && clashSyncTicks.Load() >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if renewCalls.Load() != 1 || lastHeadless.Load() {
		t.Fatalf("expected immediate EnqueueDue renew with headless=false, got calls=%d lastHeadless=%v", renewCalls.Load(), lastHeadless.Load())
	}
	if kamiAcct.Status != accounts.StatusActive || kamiAcct.Token != "hot-renewed-tok-kami-hot-1" {
		t.Fatalf("expected kamiAcct renewed on hot-enable, got status=%v tok=%q", kamiAcct.Status, kamiAcct.Token)
	}

	for _, check := range []struct {
		name     string
		interval string
	}{
		{"kami_renew_worker", ""},
		{"kami_due_scan", (10 * time.Minute).String()},
		{"prompt_plaza_sync", "4h0m0s"},
		{"clash_multiport_sync", "6h0m0s"},
	} {
		svc, ok := findSvc(check.name)
		if !ok || !svc.Enabled || !svc.Running || svc.Status != "running" {
			t.Fatalf("expected %s running after hot-enable, got ok=%v svc=%+v", check.name, ok, svc)
		}
		if check.interval != "" && svc.Interval != check.interval {
			t.Fatalf("expected %s interval=%q, got %q", check.name, check.interval, svc.Interval)
		}
	}

	if got := pool.Stats().NoAuthCount; got != 5 {
		t.Fatalf("expected 5 generated noauth accounts on FREE_ACCOUNTS hot-enable, got %d", got)
	}
	if !cfg.DebugSentinel || !chatgpt.IsDebugSentinel() {
		t.Fatalf("expected DebugSentinel hot-enabled in cfg and chatgpt")
	}
	if tieredStore.GetQiniuClient() == nil {
		t.Fatalf("expected TieredStorageEngine QiniuClient hot-attached")
	}
	if sfAny, ok := reg.Get("siliconflow"); !ok || sfAny.Stats().Total != 2 {
		t.Fatalf("expected 2 siliconflow keys hot-loaded, got %+v", sfAny)
	}
	if dsAny, ok := reg.Get("dashscope"); !ok || dsAny.Stats().Total != 1 {
		t.Fatalf("expected 1 dashscope key hot-loaded, got %+v", dsAny)
	}
	if _, statErr := os.Stat(hotAuditFile); statErr != nil {
		t.Fatalf("expected hot-configured audit log file %s to exist: %v", hotAuditFile, statErr)
	}

	// 3. 热调高 FREE_ACCOUNTS_NUM=8、调整定时周期并替换 SILICONFLOW_API_KEY
	putBody2, _ := json.Marshal(map[string]any{
		"scope": "global",
		"values": map[string]string{
			"FREE_ACCOUNTS_NUM":           "8",
			"PROMPT_SYNC_INTERVAL_HOURS":  "12",
			"CLASH_SYNC_INTERVAL_HOURS":   "2",
			"SILICONFLOW_API_KEY":         "sk-sf-replaced",
			"GROK_CREDENTIAL_LLM_ENABLED": "false",
		},
	})
	req = httptest.NewRequest(http.MethodPut, "/admin/api/v1/settings", strings.NewReader(string(putBody2)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT settings step 3 expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := pool.Stats().NoAuthCount; got != 8 {
		t.Fatalf("expected noauth accounts supplemented to 8, got %d", got)
	}
	if svc, _ := findSvc("prompt_plaza_sync"); svc.Interval != "12h0m0s" {
		t.Fatalf("expected prompt_plaza_sync interval updated to 12h0m0s, got %q", svc.Interval)
	}
	if svc, _ := findSvc("clash_multiport_sync"); svc.Interval != "2h0m0s" {
		t.Fatalf("expected clash_multiport_sync interval updated to 2h0m0s, got %q", svc.Interval)
	}
	if sfAny, _ := reg.Get("siliconflow"); sfAny.Stats().Total != 1 {
		t.Fatalf("expected siliconflow keys synced to 1 replaced key, got %d", sfAny.Stats().Total)
	}

	// 4. 热关闭后台开关、清空 QINIU 与 SILICONFLOW_API_KEY
	putBody3, _ := json.Marshal(map[string]any{
		"scope": "global",
		"values": map[string]string{
			"KAMI_AUTO_RENEW":            "false",
			"PROMPT_SYNC_INTERVAL_HOURS": "0",
			"CLASH_SYNC_INTERVAL_HOURS":  "0",
			"DEBUG_SENTINEL":             "false",
			"QINIU_ACCESS_KEY":           "",
			"SILICONFLOW_API_KEY":        "",
		},
	})
	req = httptest.NewRequest(http.MethodPut, "/admin/api/v1/settings", strings.NewReader(string(putBody3)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT settings step 4 expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if kamiWorker.IsStarted() {
		t.Fatalf("expected kamiWorker stopped after KAMI_AUTO_RENEW=false")
	}
	for _, svcName := range []string{"kami_renew_worker", "kami_due_scan", "prompt_plaza_sync", "clash_multiport_sync"} {
		svc, ok := findSvc(svcName)
		if !ok || svc.Enabled || svc.Running || svc.Status != "disabled" {
			t.Fatalf("expected %s disabled after hot-disable, got ok=%v svc=%+v", svcName, ok, svc)
		}
	}
	if chatgpt.IsDebugSentinel() {
		t.Fatalf("expected chatgpt DebugSentinel=false after hot-disable")
	}
	if tieredStore.GetQiniuClient() != nil {
		t.Fatalf("expected QiniuClient cleared when QINIU_ACCESS_KEY emptied")
	}
	if sfAny, _ := reg.Get("siliconflow"); sfAny.Stats().Total != 0 {
		t.Fatalf("expected siliconflow config keys removed when emptied, got %d", sfAny.Stats().Total)
	}

	// 5. 再次热开启 KAMI_AUTO_RENEW=true 与 KAMI_HEADLESS=true（验证二次重启不 panic 且继续消费）
	kamiAcct.Status = accounts.StatusExpired
	kamiAcct.Token = ""
	putBody4, _ := json.Marshal(map[string]any{
		"scope": "global",
		"values": map[string]string{
			"KAMI_AUTO_RENEW": "true",
			"KAMI_HEADLESS":   "true",
		},
	})
	req = httptest.NewRequest(http.MethodPut, "/admin/api/v1/settings", strings.NewReader(string(putBody4)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT settings step 5 expected 200, got %d: %s", w.Code, w.Body.String())
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if renewCalls.Load() >= 2 && !kamiWorker.Stats().Running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if renewCalls.Load() != 2 || !lastHeadless.Load() {
		t.Fatalf("expected 2nd hot-enable cycle renew with headless=true, got calls=%d lastHeadless=%v", renewCalls.Load(), lastHeadless.Load())
	}

	// 6. 验证需重启标识字段（STORAGE_DIR）
	putRestartBody, _ := json.Marshal(map[string]any{
		"scope": "global",
		"values": map[string]string{
			"STORAGE_DIR": "data/custom_storage",
		},
	})
	req = httptest.NewRequest(http.MethodPut, "/admin/api/v1/settings", strings.NewReader(string(putRestartBody)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT STORAGE_DIR expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var restartResp struct {
		RequiresRestartKeys []string            `json:"requires_restart_keys"`
		Items               []SystemSettingView `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &restartResp); err != nil {
		t.Fatalf("unmarshal STORAGE_DIR response: %v", err)
	}
	if len(restartResp.RequiresRestartKeys) != 1 || restartResp.RequiresRestartKeys[0] != "STORAGE_DIR" {
		t.Fatalf("expected requires_restart_keys=[STORAGE_DIR], got %+v", restartResp.RequiresRestartKeys)
	}
	byKey := make(map[string]SystemSettingView, len(restartResp.Items))
	for _, it := range restartResp.Items {
		byKey[it.Key] = it
	}
	if !byKey["STORAGE_DIR"].RequiresRestart || byKey["STORAGE_DIR"].HotReloadable {
		t.Fatalf("expected STORAGE_DIR view RequiresRestart=true HotReloadable=false, got %+v", byKey["STORAGE_DIR"])
	}
	if !byKey["KAMI_AUTO_RENEW"].HotReloadable || byKey["KAMI_AUTO_RENEW"].RequiresRestart {
		t.Fatalf("expected KAMI_AUTO_RENEW view HotReloadable=true RequiresRestart=false, got %+v", byKey["KAMI_AUTO_RENEW"])
	}
}
