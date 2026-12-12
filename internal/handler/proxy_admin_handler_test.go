package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"

	"github.com/gin-gonic/gin"
)

func setupProxyTestEnv(t *testing.T) (*gin.Engine, *accounts.Pool, *proxy.Pool, *provider.ChatGPTProvider, *provider.GrokProvider, *provider.GeminiProvider, *provider.MetaMuseProvider, *config.Config) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	database, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	prevDB := db.GetDB()
	db.SetDB(database)
	t.Cleanup(func() { db.SetDB(prevDB) })

	// 清理影响测试的环境变量
	for _, k := range []string{"PROXY_URL", "CLASH_MULTIPORT_ENABLED", "PROXY_BREAKER_FAIL_THRESHOLD", "PROXY_BREAKER_COOLDOWN_SEC"} {
		t.Setenv(k, "")
	}
	config.CaptureInitialEnvSnapshot()

	cfg := &config.Config{
		AppProfile:                 "home",
		ProxyBreakerFailThreshold:  3,
		ProxyBreakerCooldownSec:    60,
		ProxyBreakerBackoffEnabled: true,
		ProxyBreakerMaxCooldownSec: 300,
		ProxySingleNodeProtect:     true,
		ProxyProbeURL:              "https://chatgpt.com/cdn-cgi/trace",
		ProxyProbeTimeoutSec:       6,
	}

	proxyPool := proxy.NewPool(nil)
	proxyPool.SetActiveProfile("home")

	acctPool := accounts.NewPool(nil)
	a1 := accounts.CreateAccount("tok-1", accounts.TypeFree, accounts.DefaultProfiles)
	a1.ID = "cg-1"
	a1.Email = "cg1@example.com"
	a1.Status = accounts.StatusActive
	acctPool.AddAccount(a1)
	_ = accounts.SaveAccountToDB(database, a1)

	a2 := accounts.CreateAccount("tok-2", accounts.TypeFree, accounts.DefaultProfiles)
	a2.ID = "cg-2"
	a2.Email = "cg2@example.com"
	a2.Status = accounts.StatusActive
	acctPool.AddAccount(a2)
	_ = accounts.SaveAccountToDB(database, a2)

	chatgptPlugin := provider.NewChatGPTProvider(acctPool, proxyPool, cfg, nil)
	grokPlugin := provider.NewGrokProvider(proxyPool, "https://grok.com", "", accounts.PoolPolicy{})
	grokPlugin.AddAccounts([]string{
		"grok1@example.com----sso=tok_grok_1; sso-rw=rw_grok_1",
	}, true)
	geminiPlugin := provider.NewGeminiProvider(proxyPool)
	if _, err := geminiPlugin.ImportCredentials(provider.ImportRequest{
		CredentialType: "cookie",
		RawText:        "__Secure-1PSID=gem_psid_1",
		Persist:        true,
	}); err != nil {
		t.Fatalf("import gemini failed: %v", err)
	}
	musePlugin := provider.NewMetaMuseProvider(nil, "")
	if _, err := musePlugin.ImportCredentials(provider.ImportRequest{
		CredentialType: "cookie",
		RawText:        "hatch_sess=muse_sess_1",
		Persist:        true,
	}); err != nil {
		t.Fatalf("import muse failed: %v", err)
	}

	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, chatgptPlugin)
	reg.Register(grokPlugin)
	reg.Register(geminiPlugin)
	reg.Register(musePlugin)

	auditLog := audit.NewRingBuffer(100, "", 0)
	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: acctPool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
		AuditLog:    auditLog,
	})
	return router, acctPool, proxyPool, chatgptPlugin, grokPlugin, geminiPlugin, musePlugin, cfg
}

func performJSONRequest(t *testing.T, router *gin.Engine, method, path string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestProxyNodeCRUDCrossChannelHotMigrateAndReset(t *testing.T) {
	router, _, proxyPool, _, grokPlugin, geminiPlugin, musePlugin, _ := setupProxyTestEnv(t)

	// 1. 创建代理节点
	w := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/nodes", map[string]interface{}{
		"profile":   "home",
		"url":       "http://127.0.0.1:18801",
		"node_name": "Tokyo Node",
		"region":    "JP",
		"remark":    "主力",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("CreateProxyNode failed: %d %s", w.Code, w.Body.String())
	}
	var createResp struct {
		Node db.ProxyNodeRecord `json:"node"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("unmarshal createResp: %v", err)
	}
	nodeID := createResp.Node.ID
	if nodeID == "" || !proxyPool.Contains("http://127.0.0.1:18801") {
		t.Fatalf("expected created node in proxy pool, got %+v", createResp.Node)
	}

	// 2. 跨 4 渠道绑定到该节点
	wBindCG := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/bulk-proxy", map[string]interface{}{
		"account_ids": []string{"cg-1"},
		"proxy_url":   "http://127.0.0.1:18801",
	})
	if wBindCG.Code != http.StatusOK {
		t.Fatalf("bind chatgpt proxy failed: %d %s", wBindCG.Code, wBindCG.Body.String())
	}
	grokList := grokPlugin.ListAccounts("", "", "")
	_, _ = grokPlugin.BulkUpdateAccountProxy([]string{grokList[0].ID}, "http://127.0.0.1:18801")
	gemList := geminiPlugin.ListAccounts("", "", "")
	_, _ = geminiPlugin.BulkUpdateAccountProxy([]string{gemList[0].ID}, "http://127.0.0.1:18801")
	museList := musePlugin.ListAccounts("", "", "")
	_, _ = musePlugin.BulkUpdateAccountProxy([]string{museList[0].ID}, "http://127.0.0.1:18801")

	// 验证 ListProxies 返回真实的跨渠道绑定数 (4) 与 bound_by_provider 明细
	wList := performJSONRequest(t, router, http.MethodGet, "/admin/api/v1/proxies", nil)
	if wList.Code != http.StatusOK {
		t.Fatalf("ListProxies failed: %d %s", wList.Code, wList.Body.String())
	}
	var listResp struct {
		Nodes []proxy.NodeStatus `json:"nodes"`
	}
	_ = json.Unmarshal(wList.Body.Bytes(), &listResp)
	if len(listResp.Nodes) != 1 || listResp.Nodes[0].BoundAccounts != 4 {
		t.Fatalf("expected 4 cross-channel bound accounts, got %+v", listResp.Nodes)
	}
	bp := listResp.Nodes[0].BoundByProvider
	if bp["chatgpt"] != 1 || bp["grok"] != 1 || bp["gemini"] != 1 || bp["meta_muse"] != 1 {
		t.Fatalf("unexpected bound_by_provider breakdown: %+v", bp)
	}

	// 3. 原地修改 URL：自动热迁移全部 4 个渠道的账号并保持节点主键 ID 不变
	wPatch := performJSONRequest(t, router, http.MethodPatch, "/admin/api/v1/proxies/nodes/"+nodeID, map[string]interface{}{
		"url": "socks5://127.0.0.1:18802",
	})
	if wPatch.Code != http.StatusOK {
		t.Fatalf("UpdateProxyNode failed: %d %s", wPatch.Code, wPatch.Body.String())
	}
	var patchResp struct {
		Node          db.ProxyNodeRecord `json:"node"`
		Migrated      int                  `json:"migrated"`
		BoundAccounts int                  `json:"bound_accounts"`
	}
	_ = json.Unmarshal(wPatch.Body.Bytes(), &patchResp)
	if patchResp.Node.ID != nodeID || patchResp.Migrated != 4 || patchResp.BoundAccounts != 4 {
		t.Fatalf("expected all 4 cross-channel accounts hot-migrated, got %+v", patchResp)
	}
	if proxyPool.Contains("http://127.0.0.1:18801") || !proxyPool.Contains("socks5://127.0.0.1:18802") {
		t.Fatalf("expected proxyPool updated to new URL, got %v", proxyPool.List())
	}

	// 4. 制造第 2 个节点并触发熔断，验证 ResetSingleProxyNode 与 ResetAllCoolingProxies
	wCreate2 := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/nodes", map[string]interface{}{
		"profile":   "home",
		"url":       "http://127.0.0.1:18803",
		"node_name": "US Node",
		"region":    "US",
	})
	if wCreate2.Code != http.StatusOK {
		t.Fatalf("CreateProxyNode 2 failed: %d", wCreate2.Code)
	}
	for i := 0; i < 3; i++ {
		proxyPool.ReportFailure("socks5://127.0.0.1:18802", "dial err")
		proxyPool.ReportFailure("http://127.0.0.1:18803", "dial err")
	}
	if proxyPool.IsHealthy("socks5://127.0.0.1:18802") || proxyPool.IsHealthy("http://127.0.0.1:18803") {
		t.Fatal("expected both nodes cooling")
	}

	wResetOne := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/nodes/"+nodeID+"/reset", map[string]interface{}{})
	if wResetOne.Code != http.StatusOK {
		t.Fatalf("ResetSingleProxyNode failed: %d %s", wResetOne.Code, wResetOne.Body.String())
	}
	if !proxyPool.IsHealthy("socks5://127.0.0.1:18802") {
		t.Fatal("expected node 1 healthy after single reset")
	}

	wResetAll := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/reset-cooling", nil)
	if wResetAll.Code != http.StatusOK {
		t.Fatalf("ResetAllCoolingProxies failed: %d %s", wResetAll.Code, wResetAll.Body.String())
	}
	if !proxyPool.IsHealthy("http://127.0.0.1:18803") {
		t.Fatal("expected node 2 healthy after reset-cooling")
	}

	// 5. 删除节点 1 并迁移其绑定的 4 个账号至剩余健康节点 2
	wDel := performJSONRequest(t, router, http.MethodDelete, "/admin/api/v1/proxies/nodes/"+nodeID+"?migrate_on_delete=true", nil)
	if wDel.Code != http.StatusOK {
		t.Fatalf("DeleteProxyNode failed: %d %s", wDel.Code, wDel.Body.String())
	}
	var delResp struct {
		Migrated int `json:"migrated"`
	}
	_ = json.Unmarshal(wDel.Body.Bytes(), &delResp)
	if delResp.Migrated != 4 {
		t.Fatalf("expected 4 accounts migrated on delete, got %d", delResp.Migrated)
	}
}

func TestSwitchProfileReloadsSettingsAndRemovesOldEnvSeedProxy(t *testing.T) {
	router, _, proxyPool, _, _, _, _, cfg := setupProxyTestEnv(t)
	database := db.GetDB()
	secret := config.ResolveSettingsSecret(cfg)

	// 给 office Profile 配置专属 PROXY_URL 与更严格的熔断阈值
	if err := db.UpsertSystemSettings(database, "office", []db.SystemSettingUpsertItem{
		{Key: "PROXY_URL", Category: "proxy", Value: "http://192.168.10.1:7890"},
		{Key: "PROXY_BREAKER_FAIL_THRESHOLD", Category: "proxy", Value: "5"},
	}, secret, "test"); err != nil {
		t.Fatalf("UpsertSystemSettings office failed: %v", err)
	}

	// 1. 切换到 office：应自动联动 ReloadSystemSettings 生效 office 的 PROXY_URL 与 FailThreshold=5
	wSw := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/profile", map[string]interface{}{
		"profile": "office",
	})
	if wSw.Code != http.StatusOK {
		t.Fatalf("SwitchProxyProfile failed: %d %s", wSw.Code, wSw.Body.String())
	}
	if cfg.ProxyURL != "http://192.168.10.1:7890" {
		t.Fatalf("expected cfg.ProxyURL reloaded for office, got %q", cfg.ProxyURL)
	}
	if pol := proxyPool.BreakerPolicy(); pol.FailThreshold != 5 {
		t.Fatalf("expected FailThreshold=5 after profile switch, got %d", pol.FailThreshold)
	}
	if !proxyPool.Contains("http://192.168.10.1:7890") {
		t.Fatalf("expected office env_seed proxy loaded into pool, got %v", proxyPool.List())
	}

	// 2. 更新 office 的 PROXY_URL 为新地址：旧的 env_seed 节点必须被替换移除，绝不遗留旧地址
	if err := db.UpsertSystemSettings(database, "office", []db.SystemSettingUpsertItem{
		{Key: "PROXY_URL", Category: "proxy", Value: "http://192.168.10.2:7890"},
	}, secret, "test"); err != nil {
		t.Fatalf("UpsertSystemSettings update PROXY_URL failed: %v", err)
	}
	// 清空 DB 中旧 env_seed 并调用 ApplyNonSchedulerRuntimeSettings（与 SettingsView 保存同链路）
	ApplyNonSchedulerRuntimeSettings(RuntimeApplyDeps{
		DB:        database,
		Config:    cfg,
		ProxyPool: proxyPool,
	})
	// 验证内存池里：即使 DB 仍记录旧 env_seed，Reload 后也应过滤旧 env_seed 只留新 PROXY_URL
	cfg.ProxyURL = "http://192.168.10.2:7890"
	ApplyNonSchedulerRuntimeSettings(RuntimeApplyDeps{
		DB:        database,
		Config:    cfg,
		ProxyPool: proxyPool,
	})
	if proxyPool.Contains("http://192.168.10.1:7890") || !proxyPool.Contains("http://192.168.10.2:7890") {
		t.Fatalf("expected old env_seed PROXY_URL removed and new one added, got %v", proxyPool.List())
	}
}

func TestMultiportToggleAndDistributeByRegion(t *testing.T) {
	router, acctPool, proxyPool, _, grokPlugin, _, _, _ := setupProxyTestEnv(t)
	database := db.GetDB()

	// 准备 1 个手动节点 + 2 个 Clash 多端口节点（US 与 JP）
	_, _ = db.CreateProxyNode(database, db.ProxyNodeRecord{
		Profile:  "home",
		URL:      "http://127.0.0.1:10809",
		NodeName: "Manual SG",
		Region:   "SG",
		Source:   "manual",
	})
	_ = db.ReplaceClashProxiesByProfile(database, "home", []db.ProxyNodeRecord{
		{Profile: "home", URL: "http://127.0.0.1:20001", NodeName: "US-01", Region: "US", Source: "clash_sub", Port: 20001},
		{Profile: "home", URL: "http://127.0.0.1:20002", NodeName: "US-02", Region: "US", Source: "clash_sub", Port: 20002},
		{Profile: "home", URL: "http://127.0.0.1:20003", NodeName: "JP-01", Region: "JP", Source: "clash_sub", Port: 20003},
	})

	// 1. 开启多端代理
	wOn := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/multiport/toggle", map[string]interface{}{
		"profile": "home",
		"enabled": true,
	})
	if wOn.Code != http.StatusOK {
		t.Fatalf("enable multiport failed: %d %s", wOn.Code, wOn.Body.String())
	}
	if proxyPool.Count() != 4 {
		t.Fatalf("expected 4 nodes (1 manual + 3 clash_sub) in runtime pool, got %d (%v)", proxyPool.Count(), proxyPool.List())
	}

	// 2. 按地区自动均分：将 2 个 ChatGPT 账号分配到 US 地区，应均匀落到 20001 和 20002
	wDist := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/bulk-proxy", map[string]interface{}{
		"account_ids": []string{"cg-1", "cg-2"},
		"mode":        "distribute",
		"regions":     []string{"US"},
	})
	if wDist.Code != http.StatusOK {
		t.Fatalf("distribute bulk-proxy failed: %d %s", wDist.Code, wDist.Body.String())
	}
	var p1, p2 string
	for _, snap := range acctPool.ListSnapshots("", "", "") {
		if snap.ID == "cg-1" {
			p1 = snap.Proxy
		} else if snap.ID == "cg-2" {
			p2 = snap.Proxy
		}
	}
	if (p1 != "http://127.0.0.1:20001" && p1 != "http://127.0.0.1:20002") ||
		(p2 != "http://127.0.0.1:20001" && p2 != "http://127.0.0.1:20002") || p1 == p2 {
		t.Fatalf("expected 2 accounts distributed evenly across US-01 and US-02, got p1=%q p2=%q", p1, p2)
	}

	// Grok 账号也绑到 clash_sub 节点
	grokList := grokPlugin.ListAccounts("", "", "")
	_, _ = grokPlugin.BulkUpdateAccountProxy([]string{grokList[0].ID}, "http://127.0.0.1:20003")

	// 3. 停用多端代理（fallback_manual）：3 个跨渠道账号应自动迁移至手动节点，DB 仍保留 3 个 clash_sub 节点
	wOff := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/multiport/toggle", map[string]interface{}{
		"profile":          "home",
		"enabled":          false,
		"migrate_strategy": "fallback_manual",
	})
	if wOff.Code != http.StatusOK {
		t.Fatalf("disable multiport failed: %d %s", wOff.Code, wOff.Body.String())
	}
	var offResp struct {
		AffectedCount int `json:"affected_count"`
		Migrated      int `json:"migrated"`
	}
	_ = json.Unmarshal(wOff.Body.Bytes(), &offResp)
	if offResp.AffectedCount != 3 || offResp.Migrated != 3 {
		t.Fatalf("expected 3 affected & 3 migrated to manual node, got %+v", offResp)
	}
	if proxyPool.Count() != 1 || !proxyPool.Contains("http://127.0.0.1:10809") {
		t.Fatalf("expected only manual node in runtime pool when multiport disabled, got %v", proxyPool.List())
	}
	allInDB, _ := db.LoadAllProxyRecordsByProfile(database, "home")
	if len(allInDB) != 4 {
		t.Fatalf("expected DB to retain all 4 nodes (1 manual + 3 clash_sub), got %d", len(allInDB))
	}
}
