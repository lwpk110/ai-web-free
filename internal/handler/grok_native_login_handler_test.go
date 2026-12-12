package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
)

func setupGrokNativeLoginRouter(t *testing.T, adminToken string) (*http.ServeMux, http.Handler, *provider.GrokProvider) {
	t.Helper()
	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool([]string{"http://127.0.0.1:7890"})
	cfg := &config.Config{AdminToken: adminToken}
	reg := provider.NewRegistry()
	grokProv := provider.NewGrokProvider(proxyPool, "https://grok.com", "", accounts.PoolPolicy{})
	reg.Register(grokProv)
	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
	})
	return nil, router, grokProv
}

func TestGrokLoginHelperAuthAndZeroLeakListAccounts(t *testing.T) {
	_, router, grokProv := setupGrokNativeLoginRouter(t, "secret-admin-token")
	grokProv.AddAccounts([]string{"alice@example.com|MyPlainPassword123|JBSWY3DPEHPK3PXP"}, false)

	// 1. Unauthorized request to login-helper must be rejected (401)
	wUnauth := httptest.NewRecorder()
	router.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/grok/accounts/grok-alice/login-helper", nil))
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without admin token, got %d: %s", wUnauth.Code, wUnauth.Body.String())
	}

	// 2. Authorized request returns email, password, live 6-digit TOTP, and Cache-Control: no-store
	req := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/grok/accounts/grok-alice/login-helper", nil)
	req.Header.Set("X-Admin-Token", "secret-admin-token")
	wAuth := httptest.NewRecorder()
	router.ServeHTTP(wAuth, req)
	if wAuth.Code != http.StatusOK {
		t.Fatalf("expected 200 with admin token, got %d: %s", wAuth.Code, wAuth.Body.String())
	}
	if cc := wAuth.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", cc)
	}
	var helperResp struct {
		Email                string `json:"email"`
		Password             string `json:"password"`
		TOTPCode             string `json:"totp_code"`
		TOTPRemainingSeconds int    `json:"totp_remaining_seconds"`
	}
	if err := json.Unmarshal(wAuth.Body.Bytes(), &helperResp); err != nil {
		t.Fatalf("decode login-helper failed: %v", err)
	}
	if helperResp.Email != "alice@example.com" || helperResp.Password != "MyPlainPassword123" || len(helperResp.TOTPCode) != 6 || helperResp.TOTPRemainingSeconds < 1 {
		t.Fatalf("unexpected login-helper payload: %+v", helperResp)
	}

	// 3. ListAccounts must NEVER expose password or TOTP secret
	listReq := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/grok/accounts", nil)
	listReq.Header.Set("X-Admin-Token", "secret-admin-token")
	wList := httptest.NewRecorder()
	router.ServeHTTP(wList, listReq)
	if wList.Code != http.StatusOK {
		t.Fatalf("ListAccounts failed: %d %s", wList.Code, wList.Body.String())
	}
	bodyStr := wList.Body.String()
	if strings.Contains(bodyStr, "MyPlainPassword123") || strings.Contains(bodyStr, "JBSWY3DPEHPK3PXP") {
		t.Fatalf("ListAccounts leaked plaintext credential in JSON response: %s", bodyStr)
	}
}

func TestGrokUseProxyFalsePropagationThroughAdminEndpoints(t *testing.T) {
	_, router, grokProv := setupGrokNativeLoginRouter(t, "")
	grokProv.AddAccounts([]string{"bob@example.com|pass456|JBSWY3DPEHPK3PXP|http://127.0.0.1:7890"}, false)

	optsCh := make(chan provider.GrokLoginOptions, 4)
	grokProv.SetGrokLoginExecutor(func(_ context.Context, _ provider.GrokCardAccount, opts provider.GrokLoginOptions) (string, error) {
		optsCh <- opts
		return "sso=bob_sso; sso-rw=bob_rw", nil
	}, 0)

	// 1. POST /admin/api/v1/providers/grok/accounts/:id/action with relogin + use_proxy=false
	actReq := httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/grok/accounts/grok-bob/action",
		strings.NewReader(`{"action":"relogin","headless":false,"use_proxy":false}`),
	)
	actReq.Header.Set("Content-Type", "application/json")
	wAct := httptest.NewRecorder()
	router.ServeHTTP(wAct, actReq)
	if wAct.Code != http.StatusOK {
		t.Fatalf("relogin action failed: %d %s", wAct.Code, wAct.Body.String())
	}

	select {
	case got := <-optsCh:
		if !got.SkipProxy || got.ProxyURL != "" {
			t.Fatalf("action relogin did not propagate use_proxy=false: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for relogin executor")
	}

	// Wait for task completion before triggering kami-login
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if active := grokProv.ActiveKamiLoginTask(); active != nil && active.Status == "completed" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// 2. POST /admin/api/v1/providers/grok/accounts/kami-login with skip_proxy=true
	batchReq := httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/grok/accounts/kami-login",
		strings.NewReader(`{"account_ids":["grok-bob"],"headless":false,"skip_proxy":true}`),
	)
	batchReq.Header.Set("Content-Type", "application/json")
	wBatch := httptest.NewRecorder()
	router.ServeHTTP(wBatch, batchReq)
	if wBatch.Code != http.StatusAccepted {
		t.Fatalf("kami-login batch failed: %d %s", wBatch.Code, wBatch.Body.String())
	}

	select {
	case got := <-optsCh:
		if !got.SkipProxy || got.ProxyURL != "" {
			t.Fatalf("kami-login did not propagate skip_proxy=true: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for kami-login executor")
	}
}

func TestGrokChromeProfilesAndExtractChromeEndpoint(t *testing.T) {
	_, router, grokProv := setupGrokNativeLoginRouter(t, "")
	grokProv.AddAccounts([]string{"carol@example.com|pass789|JBSWY3DPEHPK3PXP"}, false)

	grokProv.SetChromeExtractHooks(provider.GrokChromeExtractHooks{
		ListChromeProfiles: func() []provider.LocalChromeProfile {
			return []provider.LocalChromeProfile{
				{
					Browser:      "chrome",
					BrowserLabel: "Google Chrome",
					UserDataDir:  "/tmp/chrome-ud",
					ProfileDir:   "Default",
					DisplayName:  "Personal",
					Email:        "carol@example.com",
					IsActive:     true,
				},
			}
		},
		ExtractCDP: func(_ context.Context, debugURL string) (string, error) {
			if debugURL != "http://127.0.0.1:9222" {
				t.Errorf("unexpected debugURL: %q", debugURL)
			}
			return "sso=carol_chrome_sso; sso-rw=carol_chrome_rw", nil
		},
	})

	// 1. GET /admin/api/v1/providers/grok/chrome-profiles
	wProf := httptest.NewRecorder()
	router.ServeHTTP(wProf, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/grok/chrome-profiles", nil))
	if wProf.Code != http.StatusOK {
		t.Fatalf("chrome-profiles failed: %d %s", wProf.Code, wProf.Body.String())
	}
	var profResp struct {
		Provider                string                        `json:"provider"`
		Profiles                []provider.LocalChromeProfile `json:"profiles"`
		LaunchCommand           string                        `json:"launch_command"`
		LaunchCommandPowerShell string                        `json:"launch_command_powershell"`
	}
	if err := json.Unmarshal(wProf.Body.Bytes(), &profResp); err != nil {
		t.Fatalf("decode chrome-profiles failed: %v", err)
	}
	if profResp.Provider != "grok" || len(profResp.Profiles) != 1 || !strings.Contains(profResp.LaunchCommand, "https://grok.com/") || !strings.Contains(profResp.LaunchCommandPowerShell, "https://grok.com/") {
		t.Fatalf("unexpected chrome-profiles response: %+v", profResp)
	}

	// 2. POST /admin/api/v1/providers/grok/accounts/extract-chrome
	extReq := httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/grok/accounts/extract-chrome",
		strings.NewReader(`{"debug_url":"http://127.0.0.1:9222","account_id":"grok-carol"}`),
	)
	extReq.Header.Set("Content-Type", "application/json")
	wExt := httptest.NewRecorder()
	router.ServeHTTP(wExt, extReq)
	if wExt.Code != http.StatusOK {
		t.Fatalf("extract-chrome failed: %d %s", wExt.Code, wExt.Body.String())
	}
	var extResp struct {
		Provider string `json:"provider"`
		Result   struct {
			OK        bool   `json:"ok"`
			ID        string `json:"id"`
			AccountID string `json:"account_id"`
			Created   bool   `json:"created"`
			Count     int    `json:"count"`
		} `json:"result"`
		Stats accounts.PoolStats `json:"stats"`
	}
	if err := json.Unmarshal(wExt.Body.Bytes(), &extResp); err != nil {
		t.Fatalf("decode extract-chrome failed: %v", err)
	}
	if !extResp.Result.OK || extResp.Result.ID != "grok-carol" || extResp.Result.Created || extResp.Result.Count != 2 || extResp.Stats.Active != 1 {
		t.Fatalf("unexpected extract-chrome response: %+v", extResp)
	}
}
