package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/chatgpt"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/opslog"
	"ai-web-free/internal/promptplaza"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"

	"github.com/gin-gonic/gin"
)

func setupTestAdminRouter(t *testing.T, adminToken string, proxies []string) (*gin.Engine, *accounts.Pool, *proxy.Pool, *audit.RingBuffer) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	origBaseURL := chatgpt.BaseURL
	dplSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><script src="https://cdn.oaistatic.com/test?dpl=test-dpl"></script></html>`))
	}))
	chatgpt.BaseURL = dplSrv.URL + "/backend-api"
	t.Cleanup(func() {
		chatgpt.BaseURL = origBaseURL
		dplSrv.Close()
	})

	pool := accounts.NewPool(nil)
	acct := accounts.CreateAccount("test-access-token", accounts.TypeFree, accounts.DefaultProfiles)
	acct.ID = "acc-admin-1"
	acct.Email = "admin-test@example.com"
	acct.Password = "secret-pass"
	acct.TOTPSecret = "JBSWY3DPEHPK3PXP"
	acct.Status = accounts.StatusActive
	if len(proxies) > 0 {
		acct.Proxy = proxies[0]
	}
	pool.AddAccount(acct)

	proxyPool := proxy.NewPool(proxies)
	cfg := &config.Config{
		AdminToken:    adminToken,
		KamiAutoRenew: false,
	}
	chatgptPlugin := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, chatgptPlugin)

	auditLog := audit.NewRingBuffer(100, "", 0)
	worker := provider.NewKamiRenewWorker(pool, "", true, nil, auditLog)
	chatgptPlugin.SetAuditLog(auditLog)
	chatgptPlugin.SetKamiWorker(worker)

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
		KamiWorker:  worker,
		AuditLog:    auditLog,
	})
	return router, pool, proxyPool, auditLog
}

func TestAdminAuthStatusAndOverviewProtection(t *testing.T) {
	router, _, _, _ := setupTestAdminRouter(t, "top-secret-token", []string{"http://127.0.0.1:8888"})

	// 1. auth/status always accessible
	req := httptest.NewRequest(http.MethodGet, "/admin/api/v1/auth/status", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on auth/status, got %d", w.Code)
	}
	var statusResp map[string]bool
	if err := json.Unmarshal(w.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("unmarshal auth/status: %v", err)
	}
	if !statusResp["auth_required"] || statusResp["unlocked"] {
		t.Fatalf("expected auth_required=true unlocked=false, got %+v", statusResp)
	}

	// 2. overview blocked without token
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/overview", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on protected overview without token, got %d", w.Code)
	}

	// 3. auth/status reports unlocked=true with valid X-Admin-Token
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/auth/status", nil)
	req.Header.Set("X-Admin-Token", "top-secret-token")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	statusResp = map[string]bool{}
	_ = json.Unmarshal(w.Body.Bytes(), &statusResp)
	if !statusResp["auth_required"] || !statusResp["unlocked"] {
		t.Fatalf("expected unlocked=true with valid header, got %+v", statusResp)
	}

	// 4. overview returns enriched resilience fields when authorized
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/overview", nil)
	req.Header.Set("X-Admin-Token", "top-secret-token")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on authorized overview, got %d: %s", w.Code, w.Body.String())
	}
	var ov map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &ov); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}
	for _, key := range []string{"admin_auth_required", "proxies_summary", "kami_worker", "audit_summary"} {
		if _, ok := ov[key]; !ok {
			t.Fatalf("expected overview key %q, got keys %+v", key, ov)
		}
	}
}

func TestMihomoRoutesRequireAdminAuthorizationAndOnlyAcceptCandidateID(t *testing.T) {
	router, _, _, _ := setupTestAdminRouter(t, "mihomo-admin-token", nil)
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "status"}, {http.MethodPost, "start"}, {http.MethodPut, "selection"},
	} {
		request := func(token string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(route.method, "/admin/api/v1/proxies/mihomo/"+route.path, strings.NewReader(`{"id":"candidate","executable":"untrusted.exe"}`))
			req.Header.Set("X-Admin-Token", token)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			return w
		}
		if w := request(""); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s without authorization: %d %s", route.path, w.Code, w.Body.String())
		}
		if route.method != http.MethodGet {
			if w := request("mihomo-admin-token"); w.Code != http.StatusBadRequest {
				t.Fatalf("%s accepted executable: %d %s", route.path, w.Code, w.Body.String())
			}
		}
	}
}

func TestMihomoRoutesWorkWithoutConfiguredAdminToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := RegisterRouterWithDeps(RouterDeps{
		ProxyPool: proxy.NewPool(nil),
		Registry:  provider.NewRegistry(),
		Config: &config.Config{
			AdminToken:   "",
			MihomoAPIURL: "http://127.0.0.1:9",
		},
	})

	// GET /status must not return the old ADMIN_TOKEN requirement message.
	reqStatus := httptest.NewRequest(http.MethodGet, "/admin/api/v1/proxies/mihomo/status", nil)
	wStatus := httptest.NewRecorder()
	router.ServeHTTP(wStatus, reqStatus)
	if wStatus.Code != http.StatusOK {
		t.Fatalf("status without configured token = %d, want 200, body=%s", wStatus.Code, wStatus.Body.String())
	}
	var statusResp struct {
		Launch proxy.MihomoLaunchStatus `json:"launch"`
	}
	if err := json.Unmarshal(wStatus.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("unmarshal status response: %v", err)
	}
	if strings.Contains(statusResp.Launch.Message, "ADMIN_TOKEN") {
		t.Fatalf("unexpected ADMIN_TOKEN gate in status message: %+v", statusResp.Launch)
	}
	if runtime.GOOS == "windows" {
		if !statusResp.Launch.Supported || statusResp.Launch.State == proxy.MihomoLaunchUnsupported {
			t.Fatalf("expected windows loopback launch to be supported without ADMIN_TOKEN, got %+v", statusResp.Launch)
		}
	}

	// Mutations must not return 403 Forbidden when ADMIN_TOKEN is unset;
	// input validation and launcher checks must still run.
	for _, route := range []struct {
		method, path, body string
		wantCode           int
	}{
		{http.MethodPost, "start", `{"id":"candidate"}`, http.StatusConflict},
		{http.MethodPost, "start", `{"path":"C:\\mihomo.exe"}`, http.StatusBadRequest},
		{http.MethodPut, "selection", `{"id":"candidate"}`, http.StatusConflict},
		{http.MethodPut, "selection", `{"id":"candidate","executable":"untrusted.exe"}`, http.StatusBadRequest},
	} {
		req := httptest.NewRequest(route.method, "/admin/api/v1/proxies/mihomo/"+route.path, strings.NewReader(route.body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != route.wantCode {
			t.Fatalf("%s %s body=%s without configured token = %d, want %d, resp=%s",
				route.method, route.path, route.body, w.Code, route.wantCode, w.Body.String())
		}
	}
}

func TestMihomoStartRequiresAdminAuthorization(t *testing.T) {
	router, _, _, _ := setupTestAdminRouter(t, "mihomo-admin-token", nil)
	req := httptest.NewRequest(http.MethodPost, "/admin/api/v1/proxies/mihomo/start", strings.NewReader(`{"executable":"C:\\evil.exe"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized launch status = %d, want 401, body=%s", w.Code, w.Body.String())
	}
}

func TestMihomoSelectionInputValidationAndStartRejectsPath(t *testing.T) {
	router, _, _, _ := setupTestAdminRouter(t, "mihomo-admin-token", nil)

	// /start must still only accept candidate id (never raw path).
	startWithPath := httptest.NewRequest(http.MethodPost, "/admin/api/v1/proxies/mihomo/start", strings.NewReader(`{"path":"C:\\mihomo.exe"}`))
	startWithPath.Header.Set("X-Admin-Token", "mihomo-admin-token")
	wStart := httptest.NewRecorder()
	router.ServeHTTP(wStart, startWithPath)
	if wStart.Code != http.StatusBadRequest {
		t.Fatalf("start with path status = %d, want 400, body=%s", wStart.Code, wStart.Body.String())
	}

	// /selection must reject empty payload and mutually-inclusive id+path.
	for _, payload := range []string{`{}`, `{"id":"","path":""}`, `{"id":"abc","path":"C:\\mihomo.exe"}`} {
		req := httptest.NewRequest(http.MethodPut, "/admin/api/v1/proxies/mihomo/selection", strings.NewReader(payload))
		req.Header.Set("X-Admin-Token", "mihomo-admin-token")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("selection %s status = %d, want 400, body=%s", payload, w.Code, w.Body.String())
		}
	}
}

func TestMihomoSelectionCustomPathRouteWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only local mihomo selection route test")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(base, "verge-mihomo.exe")
	if err := os.WriteFile(exePath, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	badExePath := filepath.Join(base, "cmd.exe")
	if err := os.WriteFile(badExePath, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		AdminToken:       "mihomo-admin-token",
		DataRoot:         base,
		MihomoAPIURL:     "http://127.0.0.1:9",
		MihomoConfigPath: filepath.Join(base, "data", "mihomo.yaml"),
	}
	reg := provider.NewRegistry()
	router := RegisterRouterWithDeps(RouterDeps{
		ProxyPool: proxy.NewPool(nil),
		Registry:  reg,
		Config:    cfg,
	})

	// Disallowed executable name -> 400 Bad Request
	badBody, _ := json.Marshal(map[string]string{"path": badExePath})
	reqBad := httptest.NewRequest(http.MethodPut, "/admin/api/v1/proxies/mihomo/selection", bytes.NewReader(badBody))
	reqBad.Header.Set("X-Admin-Token", "mihomo-admin-token")
	wBad := httptest.NewRecorder()
	router.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("disallowed exe status = %d, want 400, body=%s", wBad.Code, wBad.Body.String())
	}

	// UNC path -> 400 Bad Request
	reqUNC := httptest.NewRequest(http.MethodPut, "/admin/api/v1/proxies/mihomo/selection", strings.NewReader(`{"path":"\\\\server\\share\\mihomo.exe"}`))
	reqUNC.Header.Set("X-Admin-Token", "mihomo-admin-token")
	wUNC := httptest.NewRecorder()
	router.ServeHTTP(wUNC, reqUNC)
	if wUNC.Code != http.StatusBadRequest {
		t.Fatalf("UNC path status = %d, want 400, body=%s", wUNC.Code, wUNC.Body.String())
	}

	// Valid whitelisted path -> 200 OK and reflected in GET /status
	okBody, _ := json.Marshal(map[string]string{"path": exePath})
	reqOK := httptest.NewRequest(http.MethodPut, "/admin/api/v1/proxies/mihomo/selection", bytes.NewReader(okBody))
	reqOK.Header.Set("X-Admin-Token", "mihomo-admin-token")
	wOK := httptest.NewRecorder()
	router.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("valid exe status = %d, want 200, body=%s", wOK.Code, wOK.Body.String())
	}

	reqStatus := httptest.NewRequest(http.MethodGet, "/admin/api/v1/proxies/mihomo/status", nil)
	reqStatus.Header.Set("X-Admin-Token", "mihomo-admin-token")
	wStatus := httptest.NewRecorder()
	router.ServeHTTP(wStatus, reqStatus)
	if wStatus.Code != http.StatusOK {
		t.Fatalf("status route = %d, want 200, body=%s", wStatus.Code, wStatus.Body.String())
	}
	var statusResp struct {
		Launch proxy.MihomoLaunchStatus `json:"launch"`
	}
	if err := json.Unmarshal(wStatus.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("unmarshal status failed: %v", err)
	}
	if statusResp.Launch.Executable != exePath || statusResp.Launch.CustomPath != exePath || !statusResp.Launch.CanSelect {
		t.Fatalf("unexpected persisted launch status: %+v", statusResp.Launch)
	}
}

func TestMihomoSelectionCustomPathAndStartFlowWithoutAdminTokenWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only local mihomo selection route test")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(base, "verge-mihomo.exe")
	if err := os.WriteFile(exePath, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	badExePath := filepath.Join(base, "cmd.exe")
	if err := os.WriteFile(badExePath, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(base, "data", "mihomo.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("mixed-port: 7890\n"), 0600); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		AdminToken:       "",
		DataRoot:         base,
		MihomoAPIURL:     "http://127.0.0.1:9",
		MihomoConfigPath: cfgPath,
	}
	router := RegisterRouterWithDeps(RouterDeps{
		ProxyPool: proxy.NewPool(nil),
		Registry:  provider.NewRegistry(),
		Config:    cfg,
	})

	// 1. GET /status without ADMIN_TOKEN returns supported=true and can_select=true.
	reqInit := httptest.NewRequest(http.MethodGet, "/admin/api/v1/proxies/mihomo/status", nil)
	wInit := httptest.NewRecorder()
	router.ServeHTTP(wInit, reqInit)
	if wInit.Code != http.StatusOK {
		t.Fatalf("initial status without ADMIN_TOKEN = %d, want 200, body=%s", wInit.Code, wInit.Body.String())
	}
	var initResp struct {
		Launch proxy.MihomoLaunchStatus `json:"launch"`
	}
	if err := json.Unmarshal(wInit.Body.Bytes(), &initResp); err != nil {
		t.Fatalf("unmarshal initial status: %v", err)
	}
	if !initResp.Launch.Supported || initResp.Launch.State == proxy.MihomoLaunchUnsupported || !initResp.Launch.CanSelect {
		t.Fatalf("expected supported & selectable launch without ADMIN_TOKEN, got %+v", initResp.Launch)
	}

	// 2. Security validation still blocks disallowed exe names, relative paths, and UNC paths.
	for name, pathVal := range map[string]string{
		"disallowed exe": badExePath,
		"relative path":  "verge-mihomo.exe",
		"UNC path":       `\\server\share\mihomo.exe`,
	} {
		body, _ := json.Marshal(map[string]string{"path": pathVal})
		req := httptest.NewRequest(http.MethodPut, "/admin/api/v1/proxies/mihomo/selection", bytes.NewReader(body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400, body=%s", name, w.Code, w.Body.String())
		}
	}

	// 3. Valid whitelisted path succeeds without ADMIN_TOKEN.
	okBody, _ := json.Marshal(map[string]string{"path": exePath})
	reqSave := httptest.NewRequest(http.MethodPut, "/admin/api/v1/proxies/mihomo/selection", bytes.NewReader(okBody))
	wSave := httptest.NewRecorder()
	router.ServeHTTP(wSave, reqSave)
	if wSave.Code != http.StatusOK {
		t.Fatalf("save custom path without ADMIN_TOKEN = %d, want 200, body=%s", wSave.Code, wSave.Body.String())
	}
	var saveResp struct {
		OK     bool                     `json:"ok"`
		Launch proxy.MihomoLaunchStatus `json:"launch"`
	}
	if err := json.Unmarshal(wSave.Body.Bytes(), &saveResp); err != nil {
		t.Fatalf("unmarshal save response: %v", err)
	}
	if !saveResp.OK || saveResp.Launch.SelectedID == "" || saveResp.Launch.Executable != exePath || !saveResp.Launch.CanStart {
		t.Fatalf("expected saved custom path to be ready to start, got %+v", saveResp)
	}

	// 4. Selecting deployment by candidate ID succeeds without ADMIN_TOKEN.
	selBody, _ := json.Marshal(map[string]string{"id": saveResp.Launch.SelectedID})
	reqSel := httptest.NewRequest(http.MethodPut, "/admin/api/v1/proxies/mihomo/selection", bytes.NewReader(selBody))
	wSel := httptest.NewRecorder()
	router.ServeHTTP(wSel, reqSel)
	if wSel.Code != http.StatusOK {
		t.Fatalf("select candidate by id without ADMIN_TOKEN = %d, want 200, body=%s", wSel.Code, wSel.Body.String())
	}

	// 5. GET /status reflects persisted path and can_start=true.
	reqStatus := httptest.NewRequest(http.MethodGet, "/admin/api/v1/proxies/mihomo/status", nil)
	wStatus := httptest.NewRecorder()
	router.ServeHTTP(wStatus, reqStatus)
	if wStatus.Code != http.StatusOK {
		t.Fatalf("status after save = %d, want 200, body=%s", wStatus.Code, wStatus.Body.String())
	}
	var statusResp struct {
		Launch proxy.MihomoLaunchStatus `json:"launch"`
	}
	if err := json.Unmarshal(wStatus.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("unmarshal status after save: %v", err)
	}
	if !statusResp.Launch.Supported || !statusResp.Launch.CanSelect || !statusResp.Launch.CanStart ||
		statusResp.Launch.Executable != exePath || statusResp.Launch.CustomPath != exePath {
		t.Fatalf("unexpected launch status without ADMIN_TOKEN: %+v", statusResp.Launch)
	}

	// 6. POST /start reaches launcher validation (409 on mismatched ID, 400 on raw path) rather than 403.
	reqStartMismatch := httptest.NewRequest(http.MethodPost, "/admin/api/v1/proxies/mihomo/start", strings.NewReader(`{"id":"stale-id"}`))
	wStartMismatch := httptest.NewRecorder()
	router.ServeHTTP(wStartMismatch, reqStartMismatch)
	if wStartMismatch.Code != http.StatusConflict {
		t.Fatalf("start with stale id = %d, want 409, body=%s", wStartMismatch.Code, wStartMismatch.Body.String())
	}
	reqStartRawPath := httptest.NewRequest(http.MethodPost, "/admin/api/v1/proxies/mihomo/start", bytes.NewReader(okBody))
	wStartRawPath := httptest.NewRecorder()
	router.ServeHTTP(wStartRawPath, reqStartRawPath)
	if wStartRawPath.Code != http.StatusBadRequest {
		t.Fatalf("start with raw path = %d, want 400, body=%s", wStartRawPath.Code, wStartRawPath.Body.String())
	}
}

func TestMihomoStatusResolvesWindowsDefaultConfigPathInsteadOfPOSIX(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only Mihomo default config path test")
	}
	gin.SetMode(gin.TestMode)
	base := t.TempDir()
	wantCfg := filepath.Join(base, "data", "mihomo.yaml")

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: accounts.NewPool(nil),
		ProxyPool:   proxy.NewPool(nil),
		Config: &config.Config{
			DataRoot:         base,
			MihomoAPIURL:     "http://127.0.0.1:9",
			MihomoConfigPath: "/etc/mihomo/config.yaml",
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/admin/api/v1/proxies/mihomo/status", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Mihomo proxy.MihomoStatus       `json:"mihomo"`
		Launch proxy.MihomoLaunchStatus `json:"launch"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if resp.Mihomo.ConfigPath != wantCfg || resp.Launch.ConfigPath != wantCfg {
		t.Fatalf("expected Windows fallback config path %q, got mihomo=%q launch=%q", wantCfg, resp.Mihomo.ConfigPath, resp.Launch.ConfigPath)
	}
	if resp.Mihomo.ConfigExists {
		t.Fatalf("expected config_exists=false before %q is created, got true", wantCfg)
	}
}

func TestBulkUpdateAccountProxyRebindsSelectedAccounts(t *testing.T) {
	router, pool, _, auditLog := setupTestAdminRouter(t, "", []string{
		"http://127.0.0.1:8888",
		"http://127.0.0.1:8889",
	})

	req := httptest.NewRequest(http.MethodPost,
		"/admin/api/v1/providers/chatgpt/accounts/bulk-proxy",
		strings.NewReader(`{"account_ids":["acc-admin-1"],"proxy_url":"http://127.0.0.1:8889"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	acct := pool.GetByID("acc-admin-1")
	if acct == nil || acct.Proxy != "http://127.0.0.1:8889" {
		t.Fatalf("expected selected account to bind requested proxy, got %+v", acct)
	}
	entries, _ := auditLog.Query("all", "/admin/api/v1/providers/chatgpt/accounts/bulk-proxy", 10)
	if len(entries) != 1 || entries[0].Note != "account_proxy_set_bound" {
		t.Fatalf("expected proxy update audit event, got %+v", entries)
	}

	req = httptest.NewRequest(http.MethodPost,
		"/admin/api/v1/providers/chatgpt/accounts/bulk-proxy",
		strings.NewReader(`{"account_ids":["acc-admin-1"],"proxy_url":""}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected direct egress to be rejected while proxy nodes exist, got %d", w.Code)
	}
}

func TestKamiLoginEndpointReturnsPollableAsyncTask(t *testing.T) {
	router, _, _, _ := setupTestAdminRouter(t, "", nil)
	req := httptest.NewRequest(http.MethodPost,
		"/admin/api/v1/providers/chatgpt/accounts/kami-login",
		strings.NewReader(`{"headless":true,"account_ids":["missing-account-id"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for queued task, got %d: %s", w.Code, w.Body.String())
	}
	var startResp struct {
		Task provider.KamiLoginTask `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("unmarshal task start response: %v", err)
	}
	if startResp.Task.ID == "" || startResp.Task.Total != 1 {
		t.Fatalf("unexpected task start snapshot: %+v", startResp.Task)
	}

	deadline := time.Now().Add(time.Second)
	var task provider.KamiLoginTask
	for time.Now().Before(deadline) {
		req = httptest.NewRequest(http.MethodGet,
			"/admin/api/v1/providers/chatgpt/accounts/kami-login/tasks/"+startResp.Task.ID, nil)
		w = httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 while polling task, got %d: %s", w.Code, w.Body.String())
		}
		var pollResp struct {
			Task provider.KamiLoginTask `json:"task"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &pollResp); err != nil {
			t.Fatalf("unmarshal task poll response: %v", err)
		}
		task = pollResp.Task
		if task.Status == "completed" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if task.Status != "completed" || task.Failed != 1 || len(task.Results) != 1 || task.Results[0].Error != "账号不存在" {
		t.Fatalf("unexpected async task result: %+v", task)
	}
}

func TestAdminProxiesProbeAndReconcile(t *testing.T) {
	// 启动一个本地 mock 代理端口，使 TCP 拨号立即响应、CONNECT 快速返回错误而不阻塞等待上游超时
	mockProxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer mockProxySrv.Close()

	oldProxy := "http://127.0.0.1:1"
	router, pool, _, auditLog := setupTestAdminRouter(t, "", []string{oldProxy})

	// 1. GET /proxies
	req := httptest.NewRequest(http.MethodGet, "/admin/api/v1/proxies", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /proxies, got %d", w.Code)
	}
	var listResp struct {
		Summary struct {
			Total int `json:"total"`
		} `json:"summary"`
		Nodes []struct {
			URL           string `json:"url"`
			BoundAccounts int    `json:"bound_accounts"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal GET /proxies: %v", err)
	}
	if listResp.Summary.Total != 1 || len(listResp.Nodes) != 1 || listResp.Nodes[0].BoundAccounts != 1 {
		t.Fatalf("unexpected proxy list payload: %+v", listResp)
	}

	// 2. POST /proxies replaces oldProxy with mockProxySrv.URL and migrates bound account
	bodyBytes, _ := json.Marshal(map[string]any{
		"proxies": []string{mockProxySrv.URL},
		"persist": false,
	})
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/proxies", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on POST /proxies, got %d: %s", w.Code, w.Body.String())
	}
	var updResp struct {
		ProxiesCount int `json:"proxies_count"`
		Migrated     int `json:"migrated"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &updResp)
	if updResp.ProxiesCount != 1 || updResp.Migrated != 1 {
		t.Fatalf("expected proxies_count=1 migrated=1, got %+v", updResp)
	}
	accts := pool.AllPersistentAccounts()
	if len(accts) != 1 || accts[0].Proxy != mockProxySrv.URL {
		t.Fatalf("expected account migrated to %s, got %v", mockProxySrv.URL, accts[0].Proxy)
	}

	// 3. POST /proxies/probe runs probe
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/proxies/probe", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on POST /proxies/probe, got %d: %s", w.Code, w.Body.String())
	}

	// 4. GET /logs should reflect proxy update event
	if _, summary := auditLog.Query("all", "", 1); summary.TotalEvents == 0 {
		t.Fatalf("expected proxy update recorded in auditLog")
	}
}

func TestAdminLogsFilterAndAccountsExportRedaction(t *testing.T) {
	router, _, _, auditLog := setupTestAdminRouter(t, "", nil)

	auditLog.Record(audit.Entry{
		Kind:          "request",
		Method:        "POST",
		Path:          "/v1/images/generations",
		Model:         "gpt-image-1",
		Status:        200,
		AttemptCount:  2,
		FailoverTrace: "acc-1:429 -> acc-admin-1:200",
	})
	auditLog.Record(audit.Entry{
		Kind:   "request",
		Method: "POST",
		Path:   "/v1/chat/completions",
		Model:  "gpt-4o",
		Status: 502,
		Error:  "upstream failed",
	})
	auditLog.RecordEvent("/admin/api/v1/test", "acc-admin-1", "admin-test@example.com", "probe_ok", "note")

	// Filter failover
	req := httptest.NewRequest(http.MethodGet, "/admin/api/v1/logs?filter=failover&limit=10", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /logs, got %d", w.Code)
	}
	var logsResp struct {
		Entries []audit.Entry `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &logsResp); err != nil {
		t.Fatalf("unmarshal /logs: %v", err)
	}
	if len(logsResp.Entries) != 1 || logsResp.Entries[0].Path != "/v1/images/generations" {
		t.Fatalf("expected 1 failover entry, got %+v", logsResp.Entries)
	}

	// Export sub2api_json redacted by default
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/chatgpt/export?format=sub2api_json", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on export sub2api_json, got %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "secret-pass") || strings.Contains(w.Body.String(), "JBSWY3DPEHPK3PXP") {
		t.Fatalf("expected secrets redacted when include_secrets=false, got %s", w.Body.String())
	}

	// Export sub2api_json with include_secrets=true
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/chatgpt/export?format=sub2api_json&include_secrets=true&download=true", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on export with secrets, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "secret-pass") || !strings.Contains(w.Header().Get("Content-Disposition"), "ai_web_free_sub2api.json") {
		t.Fatalf("expected secrets and attachment header, got body=%s disp=%s", w.Body.String(), w.Header().Get("Content-Disposition"))
	}

	// Export kami redacted vs unredacted
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/chatgpt/export?format=kami", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("X-Secrets-Redacted") != "true" {
		t.Fatalf("expected 200 + X-Secrets-Redacted on kami export, got %d hdr=%s", w.Code, w.Header().Get("X-Secrets-Redacted"))
	}
	if strings.Contains(w.Body.String(), "secret-pass") {
		t.Fatalf("expected kami export redacted by default, got %s", w.Body.String())
	}

	// Export access_tokens
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/chatgpt/export?format=access_tokens", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "test-access-token") {
		t.Fatalf("expected access_tokens output, got %d %s", w.Code, w.Body.String())
	}
}

func TestAdminDiagnosticsAndRepair(t *testing.T) {
	router, pool, pxPool, auditLog := setupTestAdminRouter(t, "", []string{"http://127.0.0.1:18081", "http://127.0.0.1:18082"})

	// 将初始账号标为永久封禁，并添加 403 WAF 与 401 过期账号，制造 active == 0 故障场景
	for _, a := range pool.AllPersistentAccounts() {
		pool.MarkBanned(a, "HTTP 403: account_deactivated")
	}

	wafAcct := accounts.CreateAccount("eyJ.waf.tok", accounts.TypeFree, accounts.DefaultProfiles)
	wafAcct.ID = "acc-waf-2"
	wafAcct.Email = "waf-2@example.com"
	wafAcct.Proxy = "http://127.0.0.1:18081"
	wafAcct.Status = accounts.StatusActive
	pool.AddAccount(wafAcct)
	pool.RecordProxyBlock(wafAcct, 2*time.Minute, "HTTP 403: Just a moment Cloudflare cf-ray")
	pxPool.ReportFailure("http://127.0.0.1:18081", "HTTP 403 WAF")

	expAcct := accounts.CreateAccount("eyJ.exp.tok", accounts.TypeFree, accounts.DefaultProfiles)
	expAcct.ID = "acc-exp-3"
	expAcct.Email = "exp-3@example.com"
	expAcct.Status = accounts.StatusActive
	pool.AddAccount(expAcct)
	pool.MarkExpired(expAcct, "HTTP 401: token_expired")

	auditLog.RecordEvent("/v1/chat/completions", "waf-2@example.com", "http://127.0.0.1:18081", "waf_403", "Cloudflare challenge")

	// 1. 查询全平台诊断报告
	req := httptest.NewRequest(http.MethodGet, "/admin/api/v1/diagnostics", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on diagnostics, got %d body=%s", w.Code, w.Body.String())
	}
	var diag DiagnosticsReport
	if err := json.Unmarshal(w.Body.Bytes(), &diag); err != nil {
		t.Fatalf("unmarshal diagnostics: %v", err)
	}
	if diag.OverallSeverity != "critical" || diag.HealthScore > 20 {
		t.Fatalf("expected critical severity & low health score when active==0, got sev=%s score=%d", diag.OverallSeverity, diag.HealthScore)
	}
	if !strings.Contains(diag.MarkdownReport, "平台全链路诊断报告") {
		t.Fatalf("expected non-empty chinese markdown_report, got %s", diag.MarkdownReport)
	}
	seenCats := map[string]bool{}
	for _, rc := range diag.RootCauses {
		seenCats[rc.Category] = true
	}
	for _, reqCat := range []string{"banned", "waf_proxy_block", "token_expired"} {
		if !seenCats[reqCat] {
			t.Fatalf("expected root cause category %s in report, got %+v", reqCat, diag.RootCauses)
		}
	}

	// 2. 删除封禁账号缺少 confirm=true 必须拒绝 (400)
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/diagnostics/repair", strings.NewReader(`{"action":"delete_banned","confirm":false}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when delete_banned without confirm, got %d body=%s", w.Code, w.Body.String())
	}

	// 3. confirm=true 后允许清理封禁账号
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/diagnostics/repair", strings.NewReader(`{"action":"delete_banned","confirm":true}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on confirmed delete_banned, got %d body=%s", w.Code, w.Body.String())
	}
	if pool.Stats().Banned != 0 {
		t.Fatalf("expected banned count 0 after deletion, got %d", pool.Stats().Banned)
	}

	// 4. 在 0 可用账号状态下执行 smart_heal 应自动补充匿名 UUID 恢复可用态
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/diagnostics/repair", strings.NewReader(`{"action":"smart_heal"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on smart_heal, got %d body=%s", w.Code, w.Body.String())
	}
	var repairResp struct {
		OK          bool              `json:"ok"`
		Details     map[string]int    `json:"details"`
		Diagnostics DiagnosticsReport `json:"diagnostics"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &repairResp); err != nil {
		t.Fatalf("unmarshal smart_heal resp: %v", err)
	}
	if !repairResp.OK || repairResp.Diagnostics.PoolStats.Active < 3 {
		t.Fatalf("expected smart_heal to restore >=3 active accounts via emergency free_uuid, got active=%d resp=%s",
			repairResp.Diagnostics.PoolStats.Active, w.Body.String())
	}
}

func TestAdminTasksInlineOverviewCancelDismissAndAsyncProbe(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"slug":"gpt-4o","title":"GPT-4o"}]}`))
	}))
	defer upstream.Close()

	origBaseURL := chatgpt.BaseURL
	chatgpt.BaseURL = upstream.URL + "/backend-api"
	defer func() { chatgpt.BaseURL = origBaseURL }()

	pool := accounts.NewPool(nil)
	makeKami := func(id, email string) *accounts.Account {
		a := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
		a.ID = id
		a.Email = email
		a.Password = "secret"
		a.TOTPSecret = "JBSWY3DPEHPK3PXP"
		a.Status = accounts.StatusExpired
		pool.AddAccount(a)
		return a
	}
	a1 := makeKami("adm-1", "one@example.com")
	a2 := makeKami("adm-2", "two@example.com")

	cfg := &config.Config{KamiAutoRenew: false}
	cg := provider.NewChatGPTProvider(pool, nil, cfg, nil)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	cg.SetKamiLoginExecutor(func(targets []*accounts.Account, _ string, _ bool, onPhase provider.KamiPhaseReporter) (map[string]provider.KamiLoginOutcome, error) {
		out := make(map[string]provider.KamiLoginOutcome, len(targets))
		for _, acct := range targets {
			if onPhase != nil {
				onPhase(acct.ID, "wait_session_token", "提取会话 Token")
			}
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			out[strings.ToLower(acct.Email)] = provider.KamiLoginOutcome{
				Email:       acct.Email,
				OK:          true,
				AccessToken: "tok-" + acct.ID,
				ExpiresAt:   time.Now().Add(5 * 24 * time.Hour).Unix(),
			}
		}
		return out, nil
	})

	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, cg)
	auditLog := audit.NewRingBuffer(50, "", 0)
	worker := provider.NewKamiRenewWorker(pool, "", true, nil, auditLog)
	cg.SetKamiWorker(worker)
	cg.SetAuditLog(auditLog)

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		Registry:    reg,
		Config:      cfg,
		KamiWorker:  worker,
		AuditLog:    auditLog,
	})

	// 1. Trigger single-account login via POST /accounts/:id/action with headless=false
	req := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/"+a1.ID+"/action", strings.NewReader(`{"action":"login","headless":false}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on single login action, got %d body=%s", w.Code, w.Body.String())
	}

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for mock login")
	}

	// Queue second account dynamically while first is running
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/"+a2.ID+"/action", strings.NewReader(`{"action":"login","headless":true}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 queueing second account, got %d body=%s", w.Code, w.Body.String())
	}

	// 2. GET /overview & GET /accounts inline current login_task & phase
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/overview", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	var ov struct {
		LoginTask *provider.KamiLoginTask `json:"login_task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ov); err != nil || ov.LoginTask == nil || ov.LoginTask.CurrentPhase != "wait_session_token" {
		t.Fatalf("expected inline login_task in overview with wait_session_token, got body=%s", w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/chatgpt/accounts", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	var accResp struct {
		Accounts  []accounts.AccountSnapshot `json:"accounts"`
		LoginTask *provider.KamiLoginTask    `json:"login_task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &accResp); err != nil || accResp.LoginTask == nil || len(accResp.Accounts) != 2 {
		t.Fatalf("expected inline login_task & 2 accounts, got body=%s", w.Body.String())
	}

	// 3. Cancel queued a2 via POST .../kami-login/cancel
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/kami-login/cancel", strings.NewReader(`{"account_id":"`+a2.ID+`"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on cancel, got %d body=%s", w.Code, w.Body.String())
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	var taskID = ov.LoginTask.ID
	for time.Now().Before(deadline) {
		if snap, ok := cg.KamiLoginTaskSnapshot(taskID); ok && snap.Status == "completed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 4. Dismiss completed task via POST .../tasks/dismiss
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/chatgpt/tasks/dismiss", strings.NewReader(`{"kind":"login","task_id":"`+taskID+`"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on dismiss, got %d body=%s", w.Code, w.Body.String())
	}
	if cg.ActiveKamiLoginTask() != nil {
		t.Fatalf("expected nil ActiveKamiLoginTask after HTTP dismiss")
	}

	// 5. Async probe-all returns 202 and transitions to completed
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/chatgpt/pool/probe-all?async=true", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on async probe-all, got %d body=%s", w.Code, w.Body.String())
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		pt := cg.ActiveProbeTask()
		if pt != nil && pt.Status == "completed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pt := cg.ActiveProbeTask()
	if pt == nil || pt.Status != "completed" || pt.Probed != 2 {
		t.Fatalf("expected completed probe task for 2 accounts, got %+v", pt)
	}
}

func TestAdminPromptPlazaEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	mockCivitai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				{
					"id":     777,
					"url":    "https://cdn.example.test/civitai-777.jpg",
					"width":  1024,
					"height": 1024,
					"nsfw":   false,
					"stats":  map[string]int{"likeCount": 250, "heartCount": 90},
					"meta":   map[string]string{"prompt": "Minimalist glass coffee table with golden morning sunlight"},
				},
			},
		})
	}))
	defer mockCivitai.Close()

	mockEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer mockEmpty.Close()

	plazaMgr := promptplaza.NewManager(promptplaza.Options{
		Endpoints: promptplaza.Endpoints{
			CivitaiURL:     mockCivitai.URL,
			LexicaURL:      mockEmpty.URL,
			RedditURL:      mockEmpty.URL,
			HuggingFaceURL: mockEmpty.URL,
			LexicaTopics:   []string{"glass"},
		},
		ChatExecutor: func(ctx context.Context, sys, user string, useWebSearch bool, model ...string) (string, error) {
			if useWebSearch {
				return `[{"title_zh":"AI 趋势测试卡","category":"3D 与微缩","prompt_en":"Tiny glowing crystal cube with [主体] inside","prompt_zh":"内部封装微缩[主体]的发光晶体方块","recommended_mode":"generations","recommended_model":"gpt-image-2.5-sunburst","recommended_size":"1024x1024","variables":[{"key":"主体","label":"核心主体","default_value":"floating bonsai","options":["floating bonsai"]}]}]`, nil
			}
			if strings.Contains(user, "创意想法：") {
				return `{"title_zh":"霓虹猫咪咖啡馆","category":"摄影写实","prompt_en":"Cyberpunk ginger cat sipping espresso in neon rain, [光影材质]","prompt_zh":"霓虹雨夜喝咖啡的赛博朋克橘猫，[光影材质]","recommended_mode":"generations","recommended_model":"gpt-image-2.5-sunburst","recommended_size":"1792x1024","variables":[{"key":"光影材质","label":"氛围","default_value":"wet reflections","options":["wet reflections"]}]}`, nil
			}
			return `[]`, nil
		},
	})

	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{AdminToken: "plaza-secret"}
	chatgptPlugin := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, chatgptPlugin)

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
		PromptPlaza: plazaMgr,
	})

	// 1. Unauthorized blocked
	req := httptest.NewRequest(http.MethodGet, "/admin/api/v1/prompts", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without admin token, got %d", w.Code)
	}

	// 2. GET /prompts with token returns seeds + category stats
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/prompts?category="+url.QueryEscape(promptplaza.Category3DMiniature), nil)
	req.Header.Set("X-Admin-Token", "plaza-secret")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /prompts, got %d body=%s", w.Code, w.Body.String())
	}
	var listResp promptplaza.ListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal listResp: %v", err)
	}
	if len(listResp.Items) == 0 || listResp.Categories["all"] < 24 {
		t.Fatalf("expected seed items and total >= 24, got items=%d categories=%+v", len(listResp.Items), listResp.Categories)
	}

	// 3. POST /prompts/sync?wait=1 merges civitai & ai_search
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/prompts/sync?wait=1", nil)
	req.Header.Set("X-Admin-Token", "plaza-secret")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on POST /prompts/sync, got %d body=%s", w.Code, w.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/prompts?source=civitai", nil)
	req.Header.Set("X-Admin-Token", "plaza-secret")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	var civResp promptplaza.ListResponse
	_ = json.Unmarshal(w.Body.Bytes(), &civResp)
	if len(civResp.Items) != 1 || civResp.Items[0].ID != "civitai-777" {
		t.Fatalf("expected civitai-777 after sync, got %+v", civResp.Items)
	}

	// 4. POST /prompts/expand validates empty idea -> 400
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/prompts/expand", strings.NewReader(`{"idea":"  "}`))
	req.Header.Set("X-Admin-Token", "plaza-secret")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on blank idea, got %d", w.Code)
	}

	// 5. POST /prompts/expand returns AI expanded prompt
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/prompts/expand", strings.NewReader(`{"idea":"赛博朋克猫咪喝咖啡","mode":"generations","size":"1792x1024"}`))
	req.Header.Set("X-Admin-Token", "plaza-secret")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid expand, got %d body=%s", w.Code, w.Body.String())
	}
	var expResp promptplaza.ExpandResponse
	if err := json.Unmarshal(w.Body.Bytes(), &expResp); err != nil {
		t.Fatalf("unmarshal expand response: %v", err)
	}
	if expResp.Source != "ai_pool" || expResp.TitleZH != "霓虹猫咪咖啡馆" {
		t.Fatalf("unexpected expand response: %+v", expResp)
	}

	// 6. POST /prompts/video-expand validates empty prompt -> 400 & valid -> 200
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/prompts/video-expand", strings.NewReader(`{"prompt":"  "}`))
	req.Header.Set("X-Admin-Token", "plaza-secret")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on blank video prompt, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/prompts/video-expand", strings.NewReader(`{"prompt":"秋叶古道缓缓推近","action":"polish","camera_style":"Slow Dolly In","duration":5}`))
	req.Header.Set("X-Admin-Token", "plaza-secret")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid video-expand, got %d body=%s", w.Code, w.Body.String())
	}
	var vidResp promptplaza.VideoExpandResponse
	if err := json.Unmarshal(w.Body.Bytes(), &vidResp); err != nil {
		t.Fatalf("unmarshal video-expand response: %v", err)
	}
	if vidResp.Action != "polish" || vidResp.PromptZH == "" || vidResp.PromptEN == "" {
		t.Fatalf("unexpected video-expand response: %+v", vidResp)
	}
}

func TestAdminModelsCatalogCacheAndFallback(t *testing.T) {
	// 1. No logged-in account (only noauth) -> empty fallback; static catalogs are no longer injected.
	noauthAcct := modelTestAccount(accounts.TypeNoAuth, &modelsTestClient{status: 200, body: `{"models":[]}`})
	emptyPool := accounts.NewPool([]*accounts.Account{noauthAcct})
	emptyReg := provider.NewRegistry()
	provider.RegisterDefaultProviders(emptyReg, provider.NewChatGPTProvider(emptyPool, proxy.NewPool(nil), &config.Config{}, nil))
	emptyRouter := RegisterRouterWithDeps(RouterDeps{
		AccountPool: emptyPool,
		ProxyPool:   proxy.NewPool(nil),
		Registry:    emptyReg,
		Config:      &config.Config{},
	})
	w := httptest.NewRecorder()
	emptyRouter.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/models", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("fallback status = %d: %s", w.Code, w.Body.String())
	}
	var fallbackResp struct {
		Source        string `json:"source"`
		UpstreamCount int    `json:"upstream_count"`
		Data          []struct {
			ID     string `json:"id"`
			Source string `json:"source"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &fallbackResp); err != nil {
		t.Fatal(err)
	}
	if fallbackResp.Source != "fallback" || fallbackResp.UpstreamCount != 0 || len(fallbackResp.Data) != 0 {
		t.Fatalf("unexpected fallback response: %+v", fallbackResp)
	}

	// 2. Pool with active free account: first call fetches live, second reuses cache, refresh=true re-fetches
	client := &modelsTestClient{
		status: 200,
		body:   `{"models":[{"slug":"gpt-5-8"},{"slug":"gpt-5-6"}]}`,
	}
	freeAcct := modelTestAccount(accounts.TypeFree, client)
	pool := accounts.NewPool([]*accounts.Account{freeAcct})
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{}
	chatgptPlugin := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, chatgptPlugin)
	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
	})

	// First fetch -> live (calls=1)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/models", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("first fetch status = %d: %s", w.Code, w.Body.String())
	}
	var liveResp struct {
		Source        string `json:"source"`
		CachedAt      string `json:"cached_at"`
		UpstreamCount int    `json:"upstream_count"`
		Data          []struct {
			ID     string `json:"id"`
			Source string `json:"source"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &liveResp); err != nil {
		t.Fatal(err)
	}
	if liveResp.Source != "live" || liveResp.UpstreamCount != 2 || client.calls != 1 || liveResp.CachedAt == "" {
		t.Fatalf("expected live catalog calls=1, got %+v calls=%d", liveResp, client.calls)
	}

	// Second fetch without refresh -> cached (calls remains 1)
	client.body = `{"models":[{"slug":"gpt-6-preview"}]}`
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/models", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("cached fetch status = %d: %s", w.Code, w.Body.String())
	}
	var cacheResp struct {
		Source        string `json:"source"`
		UpstreamCount int    `json:"upstream_count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cacheResp); err != nil {
		t.Fatal(err)
	}
	if cacheResp.Source != "cache" || client.calls != 1 || cacheResp.UpstreamCount != 2 {
		t.Fatalf("expected cached response calls=1, got %+v calls=%d", cacheResp, client.calls)
	}

	// Force refresh -> live again (calls=2) and replaces stale provider cache.
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/models?refresh=true", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("refresh fetch status = %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &liveResp); err != nil {
		t.Fatal(err)
	}
	if liveResp.Source != "live" || client.calls != 2 {
		t.Fatalf("expected refreshed live response calls=2, got %+v calls=%d", liveResp, client.calls)
	}
	cached, _ := pool.CachedModels()
	if len(cached) != 1 || cached[0] != "gpt-6-preview" {
		t.Fatalf("expected refreshed pool cache of 1 slug, got %v", cached)
	}
}

func TestAdminCancelRenewQueueEndpoint(t *testing.T) {
	pool := accounts.NewPool(nil)
	makeAcct := func(id, email string) *accounts.Account {
		a := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
		a.ID = id
		a.Email = email
		a.Password = "p"
		a.TOTPSecret = "SECRET"
		a.Status = accounts.StatusExpired
		pool.AddAccount(a)
		return a
	}

	a1 := makeAcct("rq-1", "rq1@example.com")
	a2 := makeAcct("rq-2", "rq2@example.com")
	a3 := makeAcct("rq-3", "rq3@example.com")

	started := make(chan struct{})
	release := make(chan struct{})
	cfg := &config.Config{}
	auditLog := audit.NewRingBuffer(50, "", 0)
	worker := provider.NewKamiRenewWorker(pool, "", true, nil, auditLog)
	worker.SetLoginExecutor(func(acct *accounts.Account, _ string, _ bool) provider.KamiLoginOutcome {
		close(started)
		<-release
		return provider.KamiLoginOutcome{Email: acct.Email, OK: true, AccessToken: "tok"}
	})
	worker.Start()
	defer worker.Stop()

	reg := provider.NewRegistry()
	cg := provider.NewChatGPTProvider(pool, nil, cfg, nil)
	cg.SetKamiWorker(worker)
	cg.SetAuditLog(auditLog)
	provider.RegisterDefaultProviders(reg, cg)

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		Registry:    reg,
		Config:      cfg,
		KamiWorker:  worker,
		AuditLog:    auditLog,
	})

	worker.Enqueue(a1, "test")
	worker.Enqueue(a2, "test")
	worker.Enqueue(a3, "test")
	<-started

	req := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/kami-login/cancel", strings.NewReader(`{"cancel_all":true,"queue":"renew"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on renew queue cancel_all, got %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Cancelled int `json:"cancelled"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Cancelled != 2 {
		t.Fatalf("expected cancelled=2, got %d", resp.Cancelled)
	}
	if worker.Stats().QueueLength != 0 {
		t.Fatalf("expected worker queue length 0, got %+v", worker.Stats())
	}

	close(release)
}

func TestAdminOpsLogsIngestQueryAndClear(t *testing.T) {
	router, _, _, _ := setupTestAdminRouter(t, "", nil)
	opslog.Global().Clear()

	opslog.Global().Record(opslog.Entry{
		Source:  "backend",
		Level:   "error",
		Module:  "kami-login",
		Message: "backend login error",
		Detail:  "context deadline exceeded",
	})

	req := httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/ops-logs/frontend",
		strings.NewReader(`{"entries":[{"level":"error","module":"fetch","message":"POST /v1/videos/generations -> 500","detail":"upstream failed","page":"#/video"}]}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on ingest frontend logs, got %d body=%s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/ops-logs?source=frontend&level=error&q=videos", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /ops-logs, got %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Summary opslog.Summary `json:"summary"`
		Entries []opslog.Entry `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal /ops-logs: %v", err)
	}
	if len(resp.Entries) != 1 || resp.Entries[0].Module != "fetch" || resp.Summary.TotalFrontend != 1 || resp.Summary.TotalBackend != 1 {
		t.Fatalf("unexpected /ops-logs response: %+v", resp)
	}

	req = httptest.NewRequest(http.MethodDelete, "/admin/api/v1/ops-logs", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on DELETE /ops-logs, got %d", w.Code)
	}
	entries, _ := opslog.Global().Query(opslog.QueryOptions{Limit: 10})
	if len(entries) != 0 {
		t.Fatalf("expected empty ops logs after clear, got %d", len(entries))
	}
}

func TestAdminBatchCancelQueueEndpoint(t *testing.T) {
	pool := accounts.NewPool(nil)
	makeAcct := func(id, email string) *accounts.Account {
		a := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
		a.ID = id
		a.Email = email
		a.Password = "p"
		a.TOTPSecret = "SECRET"
		a.Status = accounts.StatusExpired
		pool.AddAccount(a)
		return a
	}

	a1 := makeAcct("bq-1", "bq1@example.com")
	a2 := makeAcct("bq-2", "bq2@example.com")
	a3 := makeAcct("bq-3", "bq3@example.com")
	a4 := makeAcct("bq-4", "bq4@example.com")

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	worker := provider.NewKamiRenewWorker(pool, "", true, nil, nil)
	worker.SetLoginExecutor(func(acct *accounts.Account, _ string, _ bool) provider.KamiLoginOutcome {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return provider.KamiLoginOutcome{Email: acct.Email, OK: true, AccessToken: "tok"}
	})
	worker.Start()
	defer worker.Stop()

	cfg := &config.Config{}
	auditLog := audit.NewRingBuffer(50, "", 0)
	reg := provider.NewRegistry()
	cg := provider.NewChatGPTProvider(pool, nil, cfg, nil)
	cg.SetKamiWorker(worker)
	cg.SetAuditLog(auditLog)
	provider.RegisterDefaultProviders(reg, cg)

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		Registry:    reg,
		Config:      cfg,
		KamiWorker:  worker,
		AuditLog:    auditLog,
	})

	worker.Enqueue(a1, "test")
	worker.Enqueue(a2, "test")
	worker.Enqueue(a3, "test")
	worker.Enqueue(a4, "test")
	<-started

	req := httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/chatgpt/accounts/kami-login/cancel",
		strings.NewReader(`{"account_ids":["`+a2.ID+`","`+a4.ID+`"]}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on batch cancel, got %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Cancelled int `json:"cancelled"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Cancelled != 2 {
		t.Fatalf("expected cancelled=2, got %d", resp.Cancelled)
	}
	if st := worker.Stats(); st.QueueLength != 1 || len(st.QueuedAccountIDs) != 1 || st.QueuedAccountIDs[0] != a3.ID {
		t.Fatalf("expected only bq-3 remaining in queue, got %+v", st)
	}

	close(release)
}

func TestAdminProxyProfilesAndClashSyncEndpoints(t *testing.T) {
	database, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() {
		db.SetDB(nil)
	})
	_ = database

	router, pool, proxyPool, _ := setupTestAdminRouter(t, "", []string{"http://127.0.0.1:10809"})
	_ = db.ReplaceProxiesByProfile(database, "home", []string{"http://127.0.0.1:10809"})

	// 1. 保存 office 环境专属代理 (192.168.2.12:10809)
	req := httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/proxies",
		strings.NewReader(`{"profile":"office","proxies":["http://192.168.2.12:10809"],"persist":true}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("save office proxies failed: %d %s", w.Code, w.Body.String())
	}

	// 当前激活仍是 home，所以账号仍绑定 home 代理
	acct := pool.GetByID("acc-admin-1")
	if acct.Proxy != "http://127.0.0.1:10809" {
		t.Fatalf("expected account still bound to home proxy, got %q", acct.Proxy)
	}

	// 2. 热切换当前激活 Profile 至 office，账号应自动迁移至 192.168.2.12:10809
	req = httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/proxies/profile",
		strings.NewReader(`{"profile":"office"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("switch profile to office failed: %d %s", w.Code, w.Body.String())
	}
	if proxyPool.ActiveProfile() != "office" || acct.Proxy != "http://192.168.2.12:10809" {
		t.Fatalf("expected activeProfile=office and account bound to office proxy, got profile=%s proxy=%s", proxyPool.ActiveProfile(), acct.Proxy)
	}

	// 3. 调用 clash-sync 将 Clash 订阅转换为 vps 多端口 (20001..20002) 并立即激活 vps Profile
	clashPayload := map[string]any{
		"raw_subscription": "proxies:\n  - { name: '🇭🇰 香港 01', type: ss, server: hk.example.com, port: 443, cipher: aes-128-gcm, password: 'p' }\n  - { name: '🇺🇸 美国 01', type: ss, server: us.example.com, port: 443, cipher: aes-128-gcm, password: 'p' }\n  - { name: '🇯🇵 日本 01', type: ss, server: jp.example.com, port: 443, cipher: aes-128-gcm, password: 'p' }\n",
		"target_profile":   "vps",
		"start_port":       20001,
		"max_ports":        10,
		"write_config":     false,
		"reload_mihomo":    false,
		"activate_profile": true,
	}
	bodyBytes, _ := json.Marshal(clashPayload)
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/proxies/clash-sync", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("clash-sync failed: %d %s", w.Code, w.Body.String())
	}
	if proxyPool.ActiveProfile() != "vps" || (acct.Proxy != "http://127.0.0.1:20001" && acct.Proxy != "http://127.0.0.1:20002") {
		t.Fatalf("expected vps profile active and account bound to 20001/20002, got profile=%s proxy=%s", proxyPool.ActiveProfile(), acct.Proxy)
	}

	// 4. 切回 office 时，应自动恢复 office 的粘性代理 192.168.2.12:10809
	req = httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/proxies/profile",
		strings.NewReader(`{"profile":"office"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK || acct.Proxy != "http://192.168.2.12:10809" {
		t.Fatalf("expected office sticky proxy restored on switch back, got code=%d proxy=%s", w.Code, acct.Proxy)
	}
}

func TestAdminSystemSettingsLifecycleAndHotReload(t *testing.T) {
	prevDB := db.GetDB()
	t.Setenv("SILICONFLOW_API_KEY", "")
	t.Setenv("POOL_CHATGPT_FREE_ACTIVE_TARGET", "")
	t.Setenv("PROXY_URL", "")
	config.RefreshInitialEnvSnapshot()

	dbPath := filepath.Join(t.TempDir(), "settings_handler.db")
	testDB, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatalf("init sqlite db failed: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := testDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		db.SetDB(prevDB)
		config.RefreshInitialEnvSnapshot()
	})

	router, _, proxyPool, _ := setupTestAdminRouter(t, "", []string{"http://127.0.0.1:8888"})
	proxyPool.SetActiveProfile("vps")

	// 1. GET /admin/api/v1/settings?scope=global
	req := httptest.NewRequest(http.MethodGet, "/admin/api/v1/settings?scope=global", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET settings expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var initialResp struct {
		Scope         string              `json:"scope"`
		ActiveProfile string              `json:"active_profile"`
		Items         []SystemSettingView `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &initialResp); err != nil {
		t.Fatalf("unmarshal initial settings response: %v", err)
	}
	if initialResp.Scope != "global" || len(initialResp.Items) < 20 {
		t.Fatalf("unexpected initial settings payload: scope=%s items=%d", initialResp.Scope, len(initialResp.Items))
	}

	// 2. PUT /admin/api/v1/settings 保存全局密钥与热池目标，并在 vps Scope 覆盖 PROXY_URL
	putGlobalBody := `{"scope":"global","values":{"SILICONFLOW_API_KEY":"sk-sf-live-1234567890","POOL_CHATGPT_FREE_ACTIVE_TARGET":"6"}}`
	req = httptest.NewRequest(http.MethodPut, "/admin/api/v1/settings", strings.NewReader(putGlobalBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT global settings expected 200, got %d: %s", w.Code, w.Body.String())
	}

	putVpsBody := `{"scope":"vps","values":{"PROXY_URL":"http://127.0.0.1:20099"}}`
	req = httptest.NewRequest(http.MethodPut, "/admin/api/v1/settings", strings.NewReader(putVpsBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT vps settings expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 3. 验证列表脱敏与热重载 (os.Getenv & proxyPool)
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/settings?scope=vps", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET vps settings failed: %d", w.Code)
	}
	var afterResp struct {
		Items []SystemSettingView `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &afterResp); err != nil {
		t.Fatalf("unmarshal after settings: %v", err)
	}
	byKey := make(map[string]SystemSettingView, len(afterResp.Items))
	for _, it := range afterResp.Items {
		byKey[it.Key] = it
	}
	if got := byKey["SILICONFLOW_API_KEY"].EffectiveValue; !strings.Contains(got, "••••") || got == "sk-sf-live-1234567890" {
		t.Fatalf("expected masked SILICONFLOW_API_KEY in list response, got %q", got)
	}
	if os.Getenv("POOL_CHATGPT_FREE_ACTIVE_TARGET") != "6" {
		t.Fatalf("expected POOL_CHATGPT_FREE_ACTIVE_TARGET hot-reloaded to 6, got %q", os.Getenv("POOL_CHATGPT_FREE_ACTIVE_TARGET"))
	}
	if !proxyPool.Contains("http://127.0.0.1:20099") {
		t.Fatalf("expected proxyPool to contain hot-reloaded vps PROXY_URL")
	}

	// 4. Reveal 取回明文 + 传入脱敏值不应覆写真实密钥
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/settings/reveal", strings.NewReader(`{"scope":"global","key":"SILICONFLOW_API_KEY"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("reveal expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var revealResp struct {
		Value string `json:"value"`
		Found bool   `json:"found"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &revealResp)
	if !revealResp.Found || revealResp.Value != "sk-sf-live-1234567890" {
		t.Fatalf("expected revealed plaintext, got %+v", revealResp)
	}

	maskedPut := `{"scope":"global","values":{"SILICONFLOW_API_KEY":"` + byKey["SILICONFLOW_API_KEY"].EffectiveValue + `"}}`
	req = httptest.NewRequest(http.MethodPut, "/admin/api/v1/settings", strings.NewReader(maskedPut))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("masked put expected 200, got %d", w.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/settings/reveal", strings.NewReader(`{"scope":"global","key":"SILICONFLOW_API_KEY"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	_ = json.Unmarshal(w.Body.Bytes(), &revealResp)
	if revealResp.Value != "sk-sf-live-1234567890" {
		t.Fatalf("masked put must not overwrite stored plaintext, got %q", revealResp.Value)
	}

	// 5. DELETE vps override 回退
	req = httptest.NewRequest(http.MethodDelete, "/admin/api/v1/settings?scope=vps&key=PROXY_URL", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE override expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if os.Getenv("PROXY_URL") != "" {
		t.Fatalf("expected PROXY_URL reverted to empty after deleting override, got %q", os.Getenv("PROXY_URL"))
	}
}

func TestCleanBannedAccountsEndpoint(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	prevDB := db.GetDB()
	db.SetDB(testDB)
	t.Cleanup(func() { db.SetDB(prevDB) })

	router, pool, _, auditLog := setupTestAdminRouter(t, "", []string{"http://127.0.0.1:8080"})

	banAcct := accounts.CreateAccount("ban-tok", accounts.TypeFree, accounts.DefaultProfiles)
	banAcct.ID = "acc-clean-ban-1"
	banAcct.Email = "clean-ban1@example.com"
	banAcct.ChatGPTAccountID = "org-clean-ban-1"
	banAcct.Status = accounts.StatusBanned
	banAcct.LastError = "account_deactivated"
	pool.AddAccount(banAcct)

	_ = accounts.SaveAccountToDB(testDB, pool.GetByID("acc-admin-1"))
	_ = accounts.SaveAccountToDB(testDB, banAcct)
	_ = db.SaveRestrictionToDB(testDB, "clean-ban1@example.com", "banned", "account_deactivated")
	_ = db.SaveRestrictionToDB(testDB, "org-clean-ban-1", "banned", "account_deactivated")
	_ = db.SaveAccountProfileProxy(testDB, "home", "clean-ban1@example.com", "http://127.0.0.1:8080")
	_ = testDB.Create(&db.AccountRuntimeState{AccountID: "clean-ban1@example.com", Status: "banned", UpdatedAt: time.Now().UTC()}).Error

	// 1. 缺少 confirm=true 必须返回 400
	req := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/clean-banned", strings.NewReader(`{"confirm":false}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when confirm=false, got %d body=%s", w.Code, w.Body.String())
	}

	// 2. 未知供应商返回 404
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/not_exists/accounts/clean-banned", strings.NewReader(`{"confirm":true}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown provider, got %d", w.Code)
	}

	// 3. confirm=true 清理封禁账号及关联 DB 数据
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/clean-banned", strings.NewReader(`{"confirm":true,"clear_restrictions":true}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on clean-banned, got %d body=%s", w.Code, w.Body.String())
	}

	var resp struct {
		OK     bool                           `json:"ok"`
		Result provider.BannedDataPurgeResult `json:"result"`
		Stats  accounts.PoolStats             `json:"stats"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if !resp.OK || resp.Result.RemovedMemory != 1 || resp.Result.PoolRecordsDeleted != 1 || resp.Result.RestrictionsDeleted != 2 || resp.Result.ProfileProxiesDeleted != 1 || resp.Result.RuntimeStatesDeleted != 1 {
		t.Fatalf("unexpected purge response: %+v", resp)
	}
	if resp.Stats.Banned != 0 || resp.Stats.Total != 1 {
		t.Fatalf("expected only active account remaining, got stats=%+v", resp.Stats)
	}
	entries, _ := auditLog.Query("all", "/admin/api/v1/providers/chatgpt/accounts/clean-banned", 10)
	if len(entries) == 0 {
		t.Fatalf("expected clean_banned audit event recorded")
	}
}

func TestAdminUpdateRemarkAcrossProviders(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(testDB)

	router, _, _, _ := setupTestAdminRouter(t, "", nil)

	// 导入各供应商测试账号
	imports := []struct {
		provider       string
		credentialType string
		rawText        string
		remark         string
	}{
		{"chatgpt", "", "", "ChatGPT 主号"},
		{"grok", "cookie", "grok-admin@example.com----sso=s1; sso-rw=s1", "Grok 主号"},
		{"meta_muse", "cookie", "muse-admin@example.com----hatch_sess=ms1; datr=d1", "Muse 主号"},
		{"jimeng", "cookie", "sessionid=jm-admin-1", "即梦主号"},
		{"siliconflow", "apikey", "sk-sf-admin-1", "硅基主号"},
		{"dashscope", "apikey", "dsk-admin-1", "百炼主号"},
	}

	for _, item := range imports {
		if item.provider != "chatgpt" {
			bodyBytes, _ := json.Marshal(map[string]any{
				"credential_type": item.credentialType,
				"raw_text":        item.rawText,
			})
			req := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/"+item.provider+"/accounts/import", bytes.NewReader(bodyBytes))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("import %s failed: status=%d body=%s", item.provider, w.Code, w.Body.String())
			}
		}

		// 获取账号列表并更新备注
		reqList := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/"+item.provider+"/accounts", nil)
		wList := httptest.NewRecorder()
		router.ServeHTTP(wList, reqList)
		if wList.Code != http.StatusOK {
			t.Fatalf("list %s failed: status=%d", item.provider, wList.Code)
		}
		var listResp struct {
			Accounts []accounts.AccountSnapshot `json:"accounts"`
		}
		if err := json.Unmarshal(wList.Body.Bytes(), &listResp); err != nil || len(listResp.Accounts) == 0 {
			t.Fatalf("expected non-empty accounts for %s, err=%v body=%s", item.provider, err, wList.Body.String())
		}

		acctID := listResp.Accounts[0].ID
		actionBody, _ := json.Marshal(map[string]any{
			"action": "update_remark",
			"remark": item.remark,
		})
		reqAct := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/"+item.provider+"/accounts/"+url.PathEscape(acctID)+"/action", bytes.NewReader(actionBody))
		reqAct.Header.Set("Content-Type", "application/json")
		wAct := httptest.NewRecorder()
		router.ServeHTTP(wAct, reqAct)
		if wAct.Code != http.StatusOK {
			t.Fatalf("update_remark %s failed: status=%d body=%s", item.provider, wAct.Code, wAct.Body.String())
		}

		// 验证列表回显更新后的备注
		reqList2 := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/"+item.provider+"/accounts", nil)
		wList2 := httptest.NewRecorder()
		router.ServeHTTP(wList2, reqList2)
		var listResp2 struct {
			Accounts []accounts.AccountSnapshot `json:"accounts"`
		}
		_ = json.Unmarshal(wList2.Body.Bytes(), &listResp2)
		if len(listResp2.Accounts) == 0 || listResp2.Accounts[0].Remark != item.remark {
			t.Fatalf("expected remark %q for %s, got %+v", item.remark, item.provider, listResp2.Accounts)
		}
	}
}

func TestAdminMetaMuseOpenWebAction(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(testDB)

	router, _, _, _ := setupTestAdminRouter(t, "", nil)

	// 1. 不存在的账号应返回 400
	reqMissing := httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/meta_muse/accounts/muse_not_exist/action",
		strings.NewReader(`{"action":"open_web"}`),
	)
	reqMissing.Header.Set("Content-Type", "application/json")
	wMissing := httptest.NewRecorder()
	router.ServeHTTP(wMissing, reqMissing)
	if wMissing.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-existent account open_web, got %d: %s", wMissing.Code, wMissing.Body.String())
	}

	// 2. 导入缺少 hatch_sess 的 Cookie 账号，路由层应正确派发并返回 result.ok=false 提示
	importBody, _ := json.Marshal(map[string]any{
		"credential_type": "cookie",
		"raw_text":        "muse-partial@example.com----datr=only_partial_cookie",
	})
	reqImport := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/import", bytes.NewReader(importBody))
	reqImport.Header.Set("Content-Type", "application/json")
	wImport := httptest.NewRecorder()
	router.ServeHTTP(wImport, reqImport)
	if wImport.Code != http.StatusOK {
		t.Fatalf("import failed: %d %s", wImport.Code, wImport.Body.String())
	}

	reqList := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/meta_muse/accounts", nil)
	wList := httptest.NewRecorder()
	router.ServeHTTP(wList, reqList)
	var listResp struct {
		Accounts []accounts.AccountSnapshot `json:"accounts"`
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &listResp); err != nil || len(listResp.Accounts) == 0 {
		t.Fatalf("list meta_muse failed: err=%v body=%s", err, wList.Body.String())
	}

	var partialID string
	for _, a := range listResp.Accounts {
		if a.Email == "muse-partial@example.com" {
			partialID = a.ID
			break
		}
	}
	if partialID == "" {
		t.Fatalf("imported partial muse account not found in %+v", listResp.Accounts)
	}

	reqOpen := httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/meta_muse/accounts/"+url.PathEscape(partialID)+"/action",
		strings.NewReader(`{"action":"open_web"}`),
	)
	reqOpen.Header.Set("Content-Type", "application/json")
	wOpen := httptest.NewRecorder()
	router.ServeHTTP(wOpen, reqOpen)
	if wOpen.Code != http.StatusOK {
		t.Fatalf("expected 200 on open_web action, got %d: %s", wOpen.Code, wOpen.Body.String())
	}
	var openResp struct {
		Provider string                 `json:"provider"`
		Result   map[string]interface{} `json:"result"`
	}
	if err := json.Unmarshal(wOpen.Body.Bytes(), &openResp); err != nil {
		t.Fatalf("unmarshal open_web response: %v", err)
	}
	if openResp.Provider != "meta_muse" || openResp.Result["ok"] != false {
		t.Fatalf("expected provider=meta_muse and ok=false, got %+v", openResp)
	}
	if errMsg, _ := openResp.Result["error"].(string); !strings.Contains(errMsg, "hatch_sess") {
		t.Fatalf("expected hatch_sess hint in error, got %q", errMsg)
	}
}

type stubProbeAllPlugin struct {
	snaps  []accounts.AccountSnapshot
	mu     sync.Mutex
	probed []string
}

func (s *stubProbeAllPlugin) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{ID: "stub_probe", Name: "Stub", Status: "enabled"}
}

func (s *stubProbeAllPlugin) Stats() accounts.PoolStats {
	return accounts.PoolStats{Total: len(s.snaps)}
}

func (s *stubProbeAllPlugin) ListAccounts(typeFilter, statusFilter, search string) []accounts.AccountSnapshot {
	var out []accounts.AccountSnapshot
	for _, snap := range s.snaps {
		if typeFilter != "" && typeFilter != "all" && snap.Type != typeFilter {
			continue
		}
		if statusFilter != "" && statusFilter != "all" && snap.Status != statusFilter {
			continue
		}
		out = append(out, snap)
	}
	return out
}

func (s *stubProbeAllPlugin) ImportCredentials(provider.ImportRequest) (provider.ImportResult, error) {
	return provider.ImportResult{}, nil
}

func (s *stubProbeAllPlugin) ExecuteAccountAction(id, action string) (map[string]interface{}, error) {
	if action == "probe" {
		s.mu.Lock()
		s.probed = append(s.probed, id)
		s.mu.Unlock()
		return map[string]interface{}{"id": id, "ok": true}, nil
	}
	return nil, nil
}

func TestProbeAllProviderAccountsIncludesGrokKamiAndSSOCookie(t *testing.T) {
	grokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/app-chat/conversations" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		cookie := r.Header.Get("Cookie")
		if strings.Contains(cookie, "kami-valid") || strings.Contains(cookie, "cookie-valid") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"conversations":[]}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer grokSrv.Close()

	grokProv := provider.NewGrokProvider(nil, grokSrv.URL, "", accounts.PoolPolicy{})
	added := grokProv.AddAccounts([]string{
		"kami1@example.com|pass123|JBSWY3DPEHPK3PXP|sso=kami-valid; sso-rw=kami-valid",
		"cookie1@example.com----sso=cookie-valid; sso-rw=cookie-valid",
		"disabled@example.com|pass456|JBSWY3DPEHPK3PXP|sso=disabled-tok; sso-rw=disabled-tok",
	}, false)
	if added != 3 {
		t.Fatalf("expected 3 grok accounts added, got %d", added)
	}
	if _, err := grokProv.ExecuteAccountAction("grok-disabled", "disable"); err != nil {
		t.Fatalf("disable grok-disabled failed: %v", err)
	}

	// 1. Direct probeAllProviderAccounts call must probe kami + sso_cookie, skipping disabled
	probed, passed, failed, results := probeAllProviderAccounts(grokProv)
	if probed != 2 || passed != 2 || failed != 0 || len(results) != 2 {
		t.Fatalf("expected probed=2 passed=2 failed=0, got probed=%d passed=%d failed=%d results=%+v", probed, passed, failed, results)
	}

	// 2. End-to-end HTTP POST /admin/api/v1/providers/grok/pool/probe-all
	pool := accounts.NewPool(nil)
	cfg := &config.Config{}
	reg := provider.NewRegistry()
	cg := provider.NewChatGPTProvider(pool, nil, cfg, nil)
	reg.Register(cg)
	reg.Register(grokProv)
	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		Registry:    reg,
		Config:      cfg,
	})

	req := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/grok/pool/probe-all", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on grok probe-all, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Provider string `json:"provider"`
		Probed   int    `json:"probed"`
		Passed   int    `json:"passed"`
		Failed   int    `json:"failed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal probe-all response: %v", err)
	}
	if resp.Provider != "grok" || resp.Probed != 2 || resp.Passed != 2 || resp.Failed != 0 {
		t.Fatalf("unexpected grok probe-all response: %+v", resp)
	}

	// 3. Generic ProviderPlugin fallback preserves disabled and noauth exclusions while probing kami/free
	stub := &stubProbeAllPlugin{
		snaps: []accounts.AccountSnapshot{
			{ID: "acc-free", Type: "free", Status: "active"},
			{ID: "acc-kami", Type: "kami", Status: "active"},
			{ID: "acc-noauth", Type: "noauth", Status: "active"},
			{ID: "acc-no-auth", Type: "no_auth", Status: "active"},
			{ID: "acc-disabled", Type: "kami", Status: "disabled"},
		},
	}
	sProbed, sPassed, sFailed, _ := probeAllProviderAccounts(stub)
	if sProbed != 2 || sPassed != 2 || sFailed != 0 || len(stub.probed) != 2 {
		t.Fatalf("expected only free & kami probed, got probed=%d passed=%d failed=%d ids=%v", sProbed, sPassed, sFailed, stub.probed)
	}
}

func TestAdminGrokCancelKamiLoginQueueAndProviderIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	pool := accounts.NewPool(nil)
	cgAcct1 := accounts.CreateAccount("tok-cg-1", accounts.TypeFree, accounts.DefaultProfiles)
	cgAcct1.ID = "cg-1"
	cgAcct1.Email = "cg1@example.com"
	cgAcct1.Password = "pw"
	cgAcct1.TOTPSecret = "JBSWY3DPEHPK3PXP"
	cgAcct1.Status = accounts.StatusExpired
	cgAcct2 := accounts.CreateAccount("tok-cg-2", accounts.TypeFree, accounts.DefaultProfiles)
	cgAcct2.ID = "cg-2"
	cgAcct2.Email = "cg2@example.com"
	cgAcct2.Password = "pw"
	cgAcct2.TOTPSecret = "JBSWY3DPEHPK3PXP"
	cgAcct2.Status = accounts.StatusExpired
	pool.AddAccount(cgAcct1)
	pool.AddAccount(cgAcct2)

	cfg := &config.Config{}
	auditLog := audit.NewRingBuffer(100, "", 0)
	cg := provider.NewChatGPTProvider(pool, nil, cfg, nil)
	cgStarted := make(chan struct{}, 1)
	cgRelease := make(chan struct{})
	cg.SetKamiLoginExecutor(func(targets []*accounts.Account, _ string, _ bool, _ provider.KamiPhaseReporter) (map[string]provider.KamiLoginOutcome, error) {
		select {
		case cgStarted <- struct{}{}:
		default:
		}
		<-cgRelease
		out := make(map[string]provider.KamiLoginOutcome, len(targets))
		for _, a := range targets {
			out[strings.ToLower(a.Email)] = provider.KamiLoginOutcome{Email: a.Email, OK: true, AccessToken: "tok"}
		}
		return out, nil
	})
	worker := provider.NewKamiRenewWorker(pool, "", true, nil, auditLog)
	worker.SetLoginExecutor(func(acct *accounts.Account, _ string, _ bool) provider.KamiLoginOutcome {
		<-cgRelease
		return provider.KamiLoginOutcome{Email: acct.Email, OK: true, AccessToken: "tok"}
	})
	worker.Start()
	defer worker.Stop()
	cg.SetKamiWorker(worker)
	cg.SetAuditLog(auditLog)

	grokProv := provider.NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	if added := grokProv.AddAccounts([]string{
		"g1@example.com|pass123|JBSWY3DPEHPK3PXP",
		"g2@example.com|pass123|JBSWY3DPEHPK3PXP",
		"g3@example.com|pass123|JBSWY3DPEHPK3PXP",
		"g4@example.com|pass123|JBSWY3DPEHPK3PXP",
	}, false); added != 4 {
		t.Fatalf("expected 4 grok accounts added, got %d", added)
	}
	grokStarted := make(chan string, 4)
	grokRelease := make(chan struct{})
	grokProv.SetGrokLoginExecutor(func(_ context.Context, card provider.GrokCardAccount, _ provider.GrokLoginOptions) (string, error) {
		grokStarted <- card.Email
		<-grokRelease
		return "sso=" + card.Email + "; sso-rw=rw", nil
	}, 0)

	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, cg)
	reg.Register(grokProv)

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		Registry:    reg,
		Config:      cfg,
		KamiWorker:  worker,
		AuditLog:    auditLog,
	})

	// Start ChatGPT login task + renew worker queue + bulk task to verify Grok /accounts isolation
	if _, err := cg.StartKamiLoginBatch([]string{cgAcct1.ID}, true); err != nil {
		t.Fatalf("start chatgpt login failed: %v", err)
	}
	<-cgStarted
	worker.Enqueue(cgAcct2, "test")

	req := httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/chatgpt/accounts/bulk-action",
		strings.NewReader(`{"account_ids":["cg-1"],"action":"enable","async":true}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on chatgpt bulk-action, got %d body=%s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/grok/accounts", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET grok accounts, got %d body=%s", w.Code, w.Body.String())
	}
	var grokListResp struct {
		Accounts   []accounts.AccountSnapshot `json:"accounts"`
		LoginTask  *provider.KamiLoginTask    `json:"login_task"`
		ProbeTask  *provider.ProbeTask        `json:"probe_task"`
		KamiWorker *provider.KamiWorkerStats  `json:"kami_worker"`
		BulkTask   *BulkActionTask            `json:"bulk_task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &grokListResp); err != nil {
		t.Fatalf("unmarshal grok accounts: %v", err)
	}
	if grokListResp.LoginTask != nil {
		t.Fatalf("expected nil grok login_task, got %+v", grokListResp.LoginTask)
	}
	if grokListResp.ProbeTask != nil {
		t.Fatalf("expected nil grok probe_task, got %+v", grokListResp.ProbeTask)
	}
	if grokListResp.KamiWorker != nil {
		t.Fatalf("expected nil grok kami_worker, got %+v", grokListResp.KamiWorker)
	}
	if grokListResp.BulkTask != nil {
		t.Fatalf("expected nil grok bulk_task when chatgpt bulk_task is active, got %+v", grokListResp.BulkTask)
	}

	// Start Grok login queue via HTTP API
	req = httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/grok/accounts/kami-login",
		strings.NewReader(`{"headless":true,"account_ids":["grok-g1","grok-g2","grok-g3","grok-g4"]}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 starting grok kami-login, got %d body=%s", w.Code, w.Body.String())
	}
	var startResp struct {
		Task provider.KamiLoginTask `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("unmarshal startResp: %v", err)
	}
	select {
	case firstEmail := <-grokStarted:
		if firstEmail != "g1@example.com" {
			t.Fatalf("expected g1 to start first, got %s", firstEmail)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for grok-g1 to start")
	}

	// 1. Renew queue cancellation is rejected cleanly on Grok without touching login queue
	req = httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/grok/accounts/kami-login/cancel",
		strings.NewReader(`{"cancel_all":true,"queue":"renew"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for grok renew queue cancel, got %d body=%s", w.Code, w.Body.String())
	}

	// 2. Single account cancel (grok-g2)
	req = httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/grok/accounts/kami-login/cancel",
		strings.NewReader(`{"task_id":"`+startResp.Task.ID+`","account_id":"grok-g2"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on grok single cancel, got %d body=%s", w.Code, w.Body.String())
	}
	var cancelResp struct {
		Provider  string                  `json:"provider"`
		Cancelled int                     `json:"cancelled"`
		Task      *provider.KamiLoginTask `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cancelResp); err != nil {
		t.Fatalf("unmarshal single cancel resp: %v", err)
	}
	if cancelResp.Provider != "grok" || cancelResp.Cancelled != 1 || cancelResp.Task == nil || len(cancelResp.Task.QueuedAccountIDs) != 2 {
		t.Fatalf("unexpected single cancel resp: %+v", cancelResp)
	}

	// 3. Batch cancel selected queued account (grok-g3)
	req = httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/grok/accounts/kami-login/cancel",
		strings.NewReader(`{"task_id":"`+startResp.Task.ID+`","account_ids":["grok-g3"]}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on grok batch cancel, got %d body=%s", w.Code, w.Body.String())
	}
	cancelResp = struct {
		Provider  string                  `json:"provider"`
		Cancelled int                     `json:"cancelled"`
		Task      *provider.KamiLoginTask `json:"task"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &cancelResp); err != nil {
		t.Fatalf("unmarshal batch cancel resp: %v", err)
	}
	if cancelResp.Provider != "grok" || cancelResp.Cancelled != 1 || cancelResp.Task == nil || len(cancelResp.Task.QueuedAccountIDs) != 1 || cancelResp.Task.QueuedAccountIDs[0] != "grok-g4" {
		t.Fatalf("unexpected batch cancel resp: %+v", cancelResp)
	}

	// 4. Cancel remaining queued accounts (cancel_all=true, matching NoticeBanner error path)
	req = httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/grok/accounts/kami-login/cancel",
		strings.NewReader(`{"task_id":"`+startResp.Task.ID+`","cancel_all":true}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on grok cancel_all, got %d body=%s", w.Code, w.Body.String())
	}
	cancelResp = struct {
		Provider  string                  `json:"provider"`
		Cancelled int                     `json:"cancelled"`
		Task      *provider.KamiLoginTask `json:"task"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &cancelResp); err != nil {
		t.Fatalf("unmarshal cancel_all resp: %v", err)
	}
	if cancelResp.Provider != "grok" || cancelResp.Cancelled != 1 || cancelResp.Task == nil || cancelResp.Task.Cancelled != 3 || len(cancelResp.Task.QueuedAccountIDs) != 0 {
		t.Fatalf("unexpected cancel_all resp: %+v", cancelResp)
	}

	// 5. Providers without queue cancellation still return 400
	req = httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/gemini/accounts/kami-login/cancel",
		strings.NewReader(`{"cancel_all":true}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for gemini queue cancel, got %d body=%s", w.Code, w.Body.String())
	}

	close(grokRelease)
	close(cgRelease)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if snap, ok := grokProv.KamiLoginTaskSnapshot(startResp.Task.ID); ok && snap.Status == "completed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snap, ok := grokProv.KamiLoginTaskSnapshot(startResp.Task.ID); !ok || snap.Status != "completed" || snap.Success != 1 || snap.Cancelled != 3 {
		t.Fatalf("expected completed grok task with 1 success and 3 cancelled, got ok=%v snap=%+v", ok, snap)
	}
}
