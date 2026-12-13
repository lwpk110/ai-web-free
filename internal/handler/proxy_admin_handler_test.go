package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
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

type proxiesListResp struct {
	Nodes   []proxy.NodeStatus `json:"nodes"`
	Summary map[string]int     `json:"summary"`
}

func fetchProxiesList(t *testing.T, router *gin.Engine, path string) proxiesListResp {
	t.Helper()
	w := performJSONRequest(t, router, http.MethodGet, path, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s failed: %d %s", path, w.Code, w.Body.String())
	}
	var resp proxiesListResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal proxies list: %v", err)
	}
	return resp
}

// reserveClosedLoopbackPort 申请并立即释放一个 127.0.0.1 回环端口，得到一个当前必然未监听的端口号。
func reserveClosedLoopbackPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on loopback ephemeral port: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

func findNode(t *testing.T, nodes []proxy.NodeStatus, u string) proxy.NodeStatus {
	t.Helper()
	for _, n := range nodes {
		if n.URL == u {
			return n
		}
	}
	t.Fatalf("node %q not found in %+v", u, nodes)
	return proxy.NodeStatus{}
}

// 调度状态（status）与测活健康（health）必须解耦：非运行 Profile 的节点仅凭数据库记录展示，
// 从未测活的节点不得显示为 active=在线可用，手动测活失败后必须落库 last_checked / last_error。
func TestProxyListSeparatesSchedulingStatusFromProbeHealth(t *testing.T) {
	router, _, proxyPool, _, _, _, _, cfg := setupProxyTestEnv(t)
	database := db.GetDB()

	// 进程级环境变量快照在同包其他测试中可能已捕获为 false，这里用 Profile 级数据库开关显式固定多端代理为启用
	if err := db.UpsertSystemSettings(database, "vps", []db.SystemSettingUpsertItem{
		{Key: "CLASH_MULTIPORT_ENABLED", Category: "proxy", Value: "true"},
	}, config.ResolveSettingsSecret(cfg), "test"); err != nil {
		t.Fatalf("enable vps multiport setting failed: %v", err)
	}

	// 取一个刚释放的本地端口，保证「端口未监听」的测活必然被拒绝（不依赖固定端口在本机恰好空闲）
	closedPort := reserveClosedLoopbackPort(t)
	us01, err := db.CreateProxyNode(database, db.ProxyNodeRecord{Profile: "vps", URL: fmt.Sprintf("http://127.0.0.1:%d", closedPort), NodeName: "美国|01", Region: "US", Source: "clash_sub", Port: closedPort})
	if err != nil {
		t.Fatalf("create vps node 1: %v", err)
	}
	us02, err := db.CreateProxyNode(database, db.ProxyNodeRecord{Profile: "vps", URL: "http://127.0.0.1:20002", NodeName: "美国|02", Region: "US", Source: "clash_sub", Port: 20002})
	if err != nil {
		t.Fatalf("create vps node 2: %v", err)
	}
	vpsListPath := "/admin/api/v1/proxies?profile=vps&include_all=true"

	// 1. vps 非当前运行 Profile：节点未测活 → 调度态 active，但健康态 unchecked
	resp := fetchProxiesList(t, router, vpsListPath)
	for _, u := range []string{us01.URL, us02.URL} {
		n := findNode(t, resp.Nodes, u)
		if n.Status != "active" || n.Health != proxy.HealthUnchecked || n.DisplayState() != "unchecked" {
			t.Fatalf("never-probed node %s must be active+unchecked, got status=%q health=%q", u, n.Status, n.Health)
		}
		if n.InRuntimePool || n.LastChecked != "" {
			t.Fatalf("non-runtime profile node must not claim runtime state: %+v", n)
		}
	}
	if s := resp.Summary; s["total"] != 2 || s["active"] != 2 || s["healthy"] != 0 || s["unchecked"] != 2 || s["failed"] != 0 {
		t.Fatalf("unexpected summary for unprobed nodes: %+v", s)
	}

	// 2. 手动单节点测活失败（端口未监听）：无论成功失败都要记录 last_checked，并保持调度态 active
	wProbe := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/nodes/"+us01.ID+"/probe", map[string]interface{}{})
	if wProbe.Code != http.StatusOK {
		t.Fatalf("probe node failed: %d %s", wProbe.Code, wProbe.Body.String())
	}
	var probeResp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(wProbe.Body.Bytes(), &probeResp)
	if probeResp.OK || probeResp.Error == "" {
		t.Fatalf("expected refused probe against closed port %d, got %+v", closedPort, probeResp)
	}
	rec, err := db.GetProxyNodeByID(database, us01.ID)
	if err != nil || !rec.HasBeenProbed() || rec.LastError == "" {
		t.Fatalf("failed manual probe must persist last_checked + last_error: %+v (err=%v)", rec, err)
	}

	resp = fetchProxiesList(t, router, vpsListPath)
	failedNode := findNode(t, resp.Nodes, us01.URL)
	if failedNode.Status != "active" || failedNode.Health != proxy.HealthFailed || failedNode.DisplayState() != "failed" {
		t.Fatalf("probe-failed node must be active+failed, got status=%q health=%q", failedNode.Status, failedNode.Health)
	}
	if failedNode.LastChecked == "" || failedNode.LastError == "" || failedNode.LatencyMs != 0 {
		t.Fatalf("probe-failed node snapshot incomplete: %+v", failedNode)
	}
	if n := findNode(t, resp.Nodes, us02.URL); n.Health != proxy.HealthUnchecked {
		t.Fatalf("untouched node must stay unchecked: %+v", n)
	}
	if s := resp.Summary; s["active"] != 2 || s["healthy"] != 0 || s["unchecked"] != 1 || s["failed"] != 1 {
		t.Fatalf("unexpected summary after failed probe: %+v", s)
	}

	// 3. 解除/重置后回到未检测（而不是在线可用）
	wReset := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/nodes/"+us01.ID+"/reset", map[string]interface{}{})
	if wReset.Code != http.StatusOK {
		t.Fatalf("reset node failed: %d %s", wReset.Code, wReset.Body.String())
	}
	rec, _ = db.GetProxyNodeByID(database, us01.ID)
	if rec.HasBeenProbed() || rec.LastError != "" {
		t.Fatalf("reset must clear persisted probe result: %+v", rec)
	}
	resp = fetchProxiesList(t, router, vpsListPath)
	if n := findNode(t, resp.Nodes, us01.URL); n.Health != proxy.HealthUnchecked {
		t.Fatalf("reset node must return to unchecked: %+v", n)
	}

	// 4. 当前运行 Profile（home）的内存池节点：未达熔断阈值的失败 → active + failed；成功后恢复 healthy
	homeNode, err := db.CreateProxyNode(database, db.ProxyNodeRecord{Profile: "home", URL: "http://home-clash.test:10809", NodeName: "Home Clash"})
	if err != nil {
		t.Fatalf("create home node: %v", err)
	}
	proxyPool.Replace([]string{homeNode.URL})
	resp = fetchProxiesList(t, router, "/admin/api/v1/proxies")
	if n := findNode(t, resp.Nodes, homeNode.URL); n.Health != proxy.HealthUnchecked || !n.InRuntimePool {
		t.Fatalf("runtime node starts unchecked: %+v", n)
	}
	proxyPool.ReportFailure(homeNode.URL, "upstream reachability failed: unexpected EOF")
	resp = fetchProxiesList(t, router, "/admin/api/v1/proxies")
	n := findNode(t, resp.Nodes, homeNode.URL)
	if n.Status != "active" || n.Health != proxy.HealthFailed || n.DisplayState() != "failed" || n.LastChecked == "" {
		t.Fatalf("sub-threshold traffic failure must be active+failed with last_checked: %+v", n)
	}
	if s := resp.Summary; s["active"] != 1 || s["healthy"] != 0 || s["failed"] != 1 {
		t.Fatalf("unexpected summary for sub-threshold failure: %+v", s)
	}
	proxyPool.ReportSuccess(homeNode.URL, 42)
	resp = fetchProxiesList(t, router, "/admin/api/v1/proxies")
	if n := findNode(t, resp.Nodes, homeNode.URL); n.DisplayState() != "healthy" || n.LatencyMs != 42 {
		t.Fatalf("successful request must restore healthy: %+v", n)
	}
	if s := resp.Summary; s["active"] != 1 || s["healthy"] != 1 || s["failed"] != 0 {
		t.Fatalf("unexpected summary after success: %+v", s)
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

func TestActiveProfileBridgesOtherProfileMihomoNodesWhenMultiportEnabled(t *testing.T) {
	router, acctPool, proxyPool, _, _, _, _, _ := setupProxyTestEnv(t)
	database := db.GetDB()

	// home 有 1 个手动节点（健康），Mihomo 多端节点被同步到了 vps（复现 Windows home 与 vps 脱节场景）
	_, err := db.CreateProxyNode(database, db.ProxyNodeRecord{
		Profile:  "home",
		URL:      "http://127.0.0.1:10809",
		NodeName: "本地手动",
		Region:   "FI",
		Source:   "manual",
	})
	if err != nil {
		t.Fatalf("create home manual node: %v", err)
	}
	if err := db.ReplaceClashProxiesByProfile(database, "vps", []db.ProxyNodeRecord{
		{Profile: "vps", URL: "http://127.0.0.1:20001", NodeName: "美国1", Region: "US", Source: "clash_sub", Port: 20001},
		{Profile: "vps", URL: "http://127.0.0.1:20002", NodeName: "美国2", Region: "US", Source: "clash_sub", Port: 20002},
		{Profile: "vps", URL: "http://127.0.0.1:20003", NodeName: "日本1", Region: "JP", Source: "clash_sub", Port: 20003},
	}); err != nil {
		t.Fatalf("seed vps clash_sub nodes: %v", err)
	}
	proxyPool.Replace([]string{"http://127.0.0.1:10809"})
	proxyPool.ReportSuccess("http://127.0.0.1:10809", 120)

	type extendedProxiesResp struct {
		ActiveProfile              string             `json:"active_profile"`
		MultiportEnabled           bool               `json:"multiport_enabled"`
		MultiportNodeCount         int                `json:"multiport_node_count"`
		MultiportSourceProfile     string             `json:"multiport_source_profile"`
		OtherProfileMultiportCount int                `json:"other_profile_multiport_count"`
		Nodes                      []proxy.NodeStatus `json:"nodes"`
	}

	// 1. home 未开启多端代理时：列表保持仅含手动节点，同时告知前端 vps 有 3 个可一键纳入的 Mihomo 节点
	wBefore := performJSONRequest(t, router, http.MethodGet, "/admin/api/v1/proxies?include_all=true", nil)
	if wBefore.Code != http.StatusOK {
		t.Fatalf("GET proxies before toggle: %d %s", wBefore.Code, wBefore.Body.String())
	}
	var beforeResp extendedProxiesResp
	if err := json.Unmarshal(wBefore.Body.Bytes(), &beforeResp); err != nil {
		t.Fatalf("unmarshal beforeResp: %v", err)
	}
	if beforeResp.MultiportEnabled || len(beforeResp.Nodes) != 1 || beforeResp.MultiportSourceProfile != "vps" || beforeResp.OtherProfileMultiportCount != 3 {
		t.Fatalf("unexpected beforeResp: %+v", beforeResp)
	}

	// 2. 在 home 一键开启多端代理：自动纳入 vps 里的 3 个 Mihomo 节点，且可直接在号池绑定
	wOn := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/multiport/toggle", map[string]interface{}{
		"profile": "home",
		"enabled": true,
	})
	if wOn.Code != http.StatusOK {
		t.Fatalf("enable multiport on home failed: %d %s", wOn.Code, wOn.Body.String())
	}
	wAfter := performJSONRequest(t, router, http.MethodGet, "/admin/api/v1/proxies?include_all=true", nil)
	if wAfter.Code != http.StatusOK {
		t.Fatalf("GET proxies after toggle: %d %s", wAfter.Code, wAfter.Body.String())
	}
	var afterResp extendedProxiesResp
	if err := json.Unmarshal(wAfter.Body.Bytes(), &afterResp); err != nil {
		t.Fatalf("unmarshal afterResp: %v", err)
	}
	if !afterResp.MultiportEnabled || len(afterResp.Nodes) != 4 || afterResp.MultiportNodeCount != 3 || afterResp.MultiportSourceProfile != "vps" {
		t.Fatalf("expected 4 nodes (1 manual + 3 bridged Mihomo nodes), got %+v", afterResp)
	}
	us1 := findNode(t, afterResp.Nodes, "http://127.0.0.1:20001")
	if us1.NodeName != "美国1" || us1.Source != "clash_sub" || !us1.InRuntimePool {
		t.Fatalf("expected bridged Mihomo node 美国1 in runtime pool, got %+v", us1)
	}

	// 3. 绑定账号到纳入的 Mihomo 节点「美国1」应成功
	wBind := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/bulk-proxy", map[string]interface{}{
		"account_ids": []string{"cg-1"},
		"mode":        "fixed",
		"proxy_url":   "http://127.0.0.1:20001",
	})
	if wBind.Code != http.StatusOK {
		t.Fatalf("bind to bridged Mihomo node failed: %d %s", wBind.Code, wBind.Body.String())
	}
	if acct := acctPool.GetByID("cg-1"); acct == nil || acct.Proxy != "http://127.0.0.1:20001" {
		t.Fatalf("expected cg-1 bound to 20001, got %+v", acct)
	}

	// 4. 关闭 home 多端代理：绑定到跨 Profile 纳入节点的账号应被平滑迁移回手动节点
	wOff := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/multiport/toggle", map[string]interface{}{
		"profile":          "home",
		"enabled":          false,
		"migrate_strategy": "fallback_manual",
	})
	if wOff.Code != http.StatusOK {
		t.Fatalf("disable multiport on home failed: %d %s", wOff.Code, wOff.Body.String())
	}
	if acct := acctPool.GetByID("cg-1"); acct == nil || acct.Proxy != "http://127.0.0.1:10809" {
		t.Fatalf("expected cg-1 migrated back to manual 10809, got %+v", acct)
	}
}

func TestBulkProxyRandomMultiportAssignmentAndDispersion(t *testing.T) {
	router, acctPool, _, _, _, _, _, _ := setupProxyTestEnv(t)
	database := db.GetDB()

	// 增加第 3 个账号以测试 3 账号分散到 3 个 Mihomo 节点零碰撞
	a3 := accounts.CreateAccount("tok-3", accounts.TypeFree, accounts.DefaultProfiles)
	a3.ID = "cg-3"
	a3.Email = "cg3@example.com"
	a3.Status = accounts.StatusActive
	acctPool.AddAccount(a3)
	_ = accounts.SaveAccountToDB(database, a3)

	_, _ = db.CreateProxyNode(database, db.ProxyNodeRecord{
		Profile:  "home",
		URL:      "http://127.0.0.1:10809",
		NodeName: "手动节点",
		Region:   "FI",
		Source:   "manual",
	})
	_ = db.ReplaceClashProxiesByProfile(database, "home", []db.ProxyNodeRecord{
		{Profile: "home", URL: "http://127.0.0.1:20001", NodeName: "美国1", Region: "US", Source: "clash_sub", Port: 20001},
		{Profile: "home", URL: "http://127.0.0.1:20002", NodeName: "美国2", Region: "US", Source: "clash_sub", Port: 20002},
		{Profile: "home", URL: "http://127.0.0.1:20003", NodeName: "日本1", Region: "JP", Source: "clash_sub", Port: 20003},
	})

	// 1. 多端未启用时调用 random_multiport 应返回 409
	wNoMP := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/bulk-proxy", map[string]interface{}{
		"account_ids": []string{"cg-1", "cg-2", "cg-3"},
		"mode":        "random_multiport",
	})
	if wNoMP.Code != http.StatusConflict {
		t.Fatalf("expected 409 when multiport disabled, got %d %s", wNoMP.Code, wNoMP.Body.String())
	}

	// 2. 开启多端后执行 random_multiport：3 个账号应全部分散到 3 个不同 Mihomo 节点（不落到手动节点）
	wOn := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/multiport/toggle", map[string]interface{}{
		"profile": "home",
		"enabled": true,
	})
	if wOn.Code != http.StatusOK {
		t.Fatalf("enable multiport failed: %d %s", wOn.Code, wOn.Body.String())
	}

	wRand := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/bulk-proxy", map[string]interface{}{
		"account_ids": []string{"cg-1", "cg-2", "cg-3"},
		"mode":        "random_multiport",
	})
	if wRand.Code != http.StatusOK {
		t.Fatalf("random_multiport failed: %d %s", wRand.Code, wRand.Body.String())
	}
	var randResp struct {
		Mode   string `json:"mode"`
		Result struct {
			Total             int `json:"total"`
			Updated           int `json:"updated"`
			UniqueProxiesUsed int `json:"unique_proxies_used"`
			Results           []struct {
				ID       string `json:"id"`
				ProxyURL string `json:"proxy_url"`
				NodeName string `json:"node_name"`
				OK       bool   `json:"ok"`
			} `json:"results"`
		} `json:"result"`
	}
	if err := json.Unmarshal(wRand.Body.Bytes(), &randResp); err != nil {
		t.Fatalf("unmarshal randResp: %v", err)
	}
	if randResp.Mode != "random_multiport" || randResp.Result.Updated != 3 || randResp.Result.UniqueProxiesUsed != 3 {
		t.Fatalf("expected 3 accounts dispersed across 3 distinct Mihomo nodes, got %+v", randResp)
	}
	allowedAll := map[string]bool{
		"http://127.0.0.1:20001": true,
		"http://127.0.0.1:20002": true,
		"http://127.0.0.1:20003": true,
	}
	seenAssigned := make(map[string]bool)
	for _, r := range randResp.Result.Results {
		if !allowedAll[r.ProxyURL] || r.NodeName == "" {
			t.Fatalf("expected only clash_sub node with NodeName, got %+v", r)
		}
		seenAssigned[r.ProxyURL] = true
	}
	if len(seenAssigned) != 3 {
		t.Fatalf("expected zero collisions across 3 Mihomo nodes, got %v", seenAssigned)
	}

	// 3. 限定地区 US 时，仅随机分配到美国1 / 美国2，不分配日本1或手动节点
	wRandUS := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/bulk-proxy", map[string]interface{}{
		"account_ids": []string{"cg-1", "cg-2", "cg-3"},
		"mode":        "random_multiport",
		"regions":     []string{"US"},
	})
	if wRandUS.Code != http.StatusOK {
		t.Fatalf("random_multiport US failed: %d %s", wRandUS.Code, wRandUS.Body.String())
	}
	for _, id := range []string{"cg-1", "cg-2", "cg-3"} {
		acct := acctPool.GetByID(id)
		if acct == nil || (acct.Proxy != "http://127.0.0.1:20001" && acct.Proxy != "http://127.0.0.1:20002") {
			t.Fatalf("expected US-only Mihomo node for %s, got %+v", id, acct)
		}
	}
}

func TestScopedProbeMihomoNodesOnly(t *testing.T) {
	router, _, _, _, _, _, _, _ := setupProxyTestEnv(t)
	database := db.GetDB()

	closedManual := reserveClosedLoopbackPort(t)
	closedClash1 := reserveClosedLoopbackPort(t)
	closedClash2 := reserveClosedLoopbackPort(t)

	manualRec, err := db.CreateProxyNode(database, db.ProxyNodeRecord{
		Profile:  "vps",
		URL:      fmt.Sprintf("http://127.0.0.1:%d", closedManual),
		NodeName: "手动节点",
		Region:   "SG",
		Source:   "manual",
	})
	if err != nil {
		t.Fatalf("create vps manual node: %v", err)
	}
	if err := db.ReplaceClashProxiesByProfile(database, "vps", []db.ProxyNodeRecord{
		{Profile: "vps", URL: fmt.Sprintf("http://127.0.0.1:%d", closedClash1), NodeName: "美国1", Region: "US", Source: "clash_sub", Port: closedClash1},
		{Profile: "vps", URL: fmt.Sprintf("http://127.0.0.1:%d", closedClash2), NodeName: "日本1", Region: "JP", Source: "clash_sub", Port: closedClash2},
	}); err != nil {
		t.Fatalf("seed vps clash nodes: %v", err)
	}

	wProbe := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/probe", map[string]interface{}{
		"profile": "vps",
		"source":  "clash_sub",
	})
	if wProbe.Code != http.StatusOK {
		t.Fatalf("scoped probe failed: %d %s", wProbe.Code, wProbe.Body.String())
	}
	var probeResp struct {
		Profile string             `json:"profile"`
		Source  string             `json:"source"`
		Probed  int                `json:"probed"`
		Nodes   []proxy.NodeStatus `json:"nodes"`
	}
	if err := json.Unmarshal(wProbe.Body.Bytes(), &probeResp); err != nil {
		t.Fatalf("unmarshal scoped probe resp: %v", err)
	}
	if probeResp.Profile != "vps" || probeResp.Source != "clash_sub" || probeResp.Probed != 2 || len(probeResp.Nodes) != 2 {
		t.Fatalf("expected exactly 2 clash_sub nodes probed in vps, got %+v", probeResp)
	}
	for _, n := range probeResp.Nodes {
		if n.Source != "clash_sub" || n.Health != proxy.HealthFailed {
			t.Fatalf("expected probed clash_sub node to record failed health on closed port, got %+v", n)
		}
	}
	// 手动节点未被测活，应保持 unchecked
	manualAfter, err := db.GetProxyNodeByID(database, manualRec.ID)
	if err != nil || manualAfter.HasBeenProbed() {
		t.Fatalf("expected untouched manual node to remain unprobed, got %+v (err=%v)", manualAfter, err)
	}
}
