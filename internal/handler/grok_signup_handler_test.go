package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/config"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
)

const (
	grokSignupTestEmail    = "demo@example.com"
	grokSignupTestPassword = "Signup-Pass-123"
	grokSignupTestCookie   = "sso=handler_sso; sso-rw=handler_rw"
	grokSignupAdminPath    = "/admin/api/v1/providers/grok/signup"
)

// setupGrokSignupRouter 搭建只注册了 Grok 的管理端路由；Grok 的上游地址指向本地 httptest 服务器，测活不触网。
func setupGrokSignupRouter(t *testing.T, adminToken, upstreamURL string, hooks provider.GrokSignupHooks) (http.Handler, *provider.GrokProvider, *audit.RingBuffer) {
	t.Helper()
	auditLog := audit.NewRingBuffer(200, "", 0)
	reg := provider.NewRegistry()
	grokProv := provider.NewGrokProvider(nil, upstreamURL, "", accounts.PoolPolicy{})
	grokProv.SetGrokSignupHooks(hooks)
	reg.Register(grokProv)
	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: accounts.NewPool(nil),
		ProxyPool:   proxy.NewPool([]string{"http://127.0.0.1:7890"}),
		Registry:    reg,
		Config:      &config.Config{AdminToken: adminToken},
		AuditLog:    auditLog,
	})
	return router, grokProv, auditLog
}

func newGrokSignupUpstream(t *testing.T, status int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/app-chat/conversations" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

type grokSignupAPIResponse struct {
	Provider string              `json:"provider"`
	Task     provider.SignupTask `json:"task"`
	Error    struct {
		Message string `json:"message"`
	} `json:"error"`
}

func doGrokSignupRequest(t *testing.T, router http.Handler, method, path, token, body string) (int, string, grokSignupAPIResponse) {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var parsed grokSignupAPIResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec.Code, rec.Body.String(), parsed
}

func pollGrokSignupTask(t *testing.T, router http.Handler, token, taskID string) provider.SignupTask {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		status, _, res := doGrokSignupRequest(t, router, http.MethodGet, grokSignupAdminPath+"/tasks/"+taskID, token, "")
		if status == http.StatusOK && provider.IsSignupStatusSettled(res.Task.Status) {
			return res.Task
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for signup task %s", taskID)
	return provider.SignupTask{}
}

func grokSignupAuditEntries(auditLog *audit.RingBuffer, pathPrefix string) []audit.Entry {
	entries, _ := auditLog.Query("all", "", 200)
	filtered := make([]audit.Entry, 0, len(entries))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Path, pathPrefix) {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

func grokSignupAuditNotes(auditLog *audit.RingBuffer, pathPrefix string) []string {
	notes := make([]string, 0)
	for _, entry := range grokSignupAuditEntries(auditLog, pathPrefix) {
		notes = append(notes, entry.Note)
	}
	return notes
}

func TestGrokSignupRoutesAssertOptionalCapability(t *testing.T) {
	const signupURL = "/admin/api/v1/providers/grok/signup"

	t.Run("unknown provider", func(t *testing.T) {
		router, _, _ := setupGrokSignupRouter(t, "", "https://grok.com", provider.GrokSignupHooks{})
		status, body, res := doGrokSignupRequest(t, router, http.MethodPost, "/admin/api/v1/providers/nope/signup", "", `{"email":"demo@example.com","password":"Signup-Pass-123"}`)
		if status != http.StatusNotFound || !strings.Contains(res.Error.Message, "未找到供应商插件") {
			t.Fatalf("expected 404 for unknown provider, got %d %s", status, body)
		}
	})

	t.Run("provider without signup capability", func(t *testing.T) {
		auditLog := audit.NewRingBuffer(50, "", 0)
		reg := provider.NewRegistry()
		reg.Register(provider.NewStubProvider(provider.ProviderDescriptor{ID: "stub", Status: "enabled"}))
		router := RegisterRouterWithDeps(RouterDeps{
			AccountPool: accounts.NewPool(nil),
			Registry:    reg,
			Config:      &config.Config{},
			AuditLog:    auditLog,
		})
		for _, tc := range []struct {
			method, path, body string
		}{
			{http.MethodPost, "/admin/api/v1/providers/stub/signup", `{"email":"demo@example.com","password":"Signup-Pass-123"}`},
			{http.MethodGet, "/admin/api/v1/providers/stub/signup/tasks/abc", ""},
			{http.MethodPost, "/admin/api/v1/providers/stub/signup/cancel", `{"task_id":"abc"}`},
		} {
			status, body, res := doGrokSignupRequest(t, router, tc.method, tc.path, "", tc.body)
			if status != http.StatusBadRequest || !strings.Contains(res.Error.Message, provider.ErrSignupNotSupported.Error()) {
				t.Fatalf("%s %s: expected 400 not-supported, got %d %s", tc.method, tc.path, status, body)
			}
		}
	})

	t.Run("route registered for signup capable provider", func(t *testing.T) {
		router, _, _ := setupGrokSignupRouter(t, "", "https://grok.com", provider.GrokSignupHooks{})
		status, _, res := doGrokSignupRequest(t, router, http.MethodGet, signupURL+"/tasks/missing", "", "")
		if status != http.StatusNotFound || !strings.Contains(res.Error.Message, provider.ErrSignupTaskNotFound.Error()) {
			t.Fatalf("expected 404 task-not-found on the signup status route, got %d %+v", status, res)
		}
	})
}

func TestGrokSignupHandlerRejectsHeadlessAndInvalidStart(t *testing.T) {
	var sessions atomic.Int32
	router, _, auditLog := setupGrokSignupRouter(t, "", "https://grok.com", provider.GrokSignupHooks{
		RunSession: func(context.Context, provider.GrokSignupSession) (string, bool, error) {
			sessions.Add(1)
			return "", true, nil
		},
	})

	for name, tc := range map[string]struct {
		body       string
		wantStatus int
		wantMsg    string
	}{
		"headless true":    {`{"email":"demo@example.com","password":"Signup-Pass-123","headless":true}`, http.StatusBadRequest, provider.ErrSignupHeadless.Error()},
		"missing password": {`{"email":"demo@example.com"}`, http.StatusBadRequest, "登录密码"},
		"malformed email":  {`{"email":"demo","password":"Signup-Pass-123"}`, http.StatusBadRequest, "邮箱格式无效"},
		"broken json":      {`{"email":`, http.StatusBadRequest, "JSON 格式无效"},
	} {
		status, body, res := doGrokSignupRequest(t, router, http.MethodPost, grokSignupAdminPath, "", tc.body)
		if status != tc.wantStatus || !strings.Contains(res.Error.Message, tc.wantMsg) {
			t.Errorf("%s: expected %d with %q, got %d %s", name, tc.wantStatus, tc.wantMsg, status, body)
		}
	}
	if sessions.Load() != 0 {
		t.Fatalf("rejected starts must not open a browser session, sessions=%d", sessions.Load())
	}
	notes := grokSignupAuditNotes(auditLog, grokSignupAdminPath)
	rejected, failed := 0, 0
	for _, note := range notes {
		switch note {
		case "signup_start_rejected":
			rejected++
		case "signup_start_failed":
			failed++
		}
	}
	// 无头参数记一条 rejected；两条通过 JSON 校验但输入不合法的请求各记一条 failed（JSON 本身损坏的请求不记事件）。
	if rejected != 1 || failed != 2 || len(notes) != 3 {
		t.Fatalf("unexpected audit notes for rejected starts: %v", notes)
	}
}

func TestGrokSignupHandlerStartPollCancelLifecycle(t *testing.T) {
	started := make(chan struct{}, 4)
	router, grokProv, auditLog := setupGrokSignupRouter(t, "secret-admin-token", "https://grok.com", provider.GrokSignupHooks{
		OpenGrace: time.Hour,
		RunSession: func(ctx context.Context, session provider.GrokSignupSession) (string, bool, error) {
			started <- struct{}{}
			<-ctx.Done()
			return "", true, ctx.Err()
		},
	})
	const taskPath = grokSignupAdminPath + "/tasks/"
	const cancelPath = grokSignupAdminPath + "/cancel"
	const startBody = `{"email":"demo@example.com","password":"Signup-Pass-123","use_proxy":false}`

	// 1. 管理令牌保护：未带令牌的发起、查询、取消都被拒绝。
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, grokSignupAdminPath, startBody},
		{http.MethodGet, taskPath + "any", ""},
		{http.MethodPost, cancelPath, `{"task_id":"any"}`},
	} {
		if status, _, _ := doGrokSignupRequest(t, router, tc.method, tc.path, "", tc.body); status != http.StatusUnauthorized {
			t.Fatalf("%s %s without admin token: expected 401, got %d", tc.method, tc.path, status)
		}
	}

	// 2. 发起注册：202 + 脱敏任务快照。
	status, body, res := doGrokSignupRequest(t, router, http.MethodPost, grokSignupAdminPath, "secret-admin-token", startBody)
	if status != http.StatusAccepted || res.Provider != "grok" || res.Task.ID == "" {
		t.Fatalf("start signup failed: %d %s", status, body)
	}
	if strings.Contains(body, grokSignupTestPassword) || strings.Contains(body, "sso=") {
		t.Fatalf("start response leaked credentials: %s", body)
	}
	taskID := res.Task.ID
	if res.Task.Status != provider.SignupStatusRunning || res.Task.Phase != provider.SignupPhaseOpenSignup ||
		res.Task.PhaseLabel != "打开官方注册页" || res.Task.ProxyMode != provider.SignupProxyModeDirect ||
		res.Task.TimeoutSeconds != 600 || res.Task.Email != grokSignupTestEmail {
		t.Fatalf("unexpected initial task: %+v", res.Task)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatalf("browser session was not started")
	}

	// 3. 查询：200、禁止缓存、仍是脱敏快照。
	status, body, res = doGrokSignupRequest(t, router, http.MethodGet, taskPath+taskID, "secret-admin-token", "")
	if status != http.StatusOK || res.Task.ID != taskID || strings.Contains(body, grokSignupTestPassword) {
		t.Fatalf("status poll failed: %d %s", status, body)
	}
	statusReq := httptest.NewRequest(http.MethodGet, taskPath+taskID, nil)
	statusReq.Header.Set("X-Admin-Token", "secret-admin-token")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, statusReq)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status endpoint must send Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}

	// 4. 单会话：运行中再次发起返回 409，并携带运行中的任务供界面接续。
	status, body, res = doGrokSignupRequest(t, router, http.MethodPost, grokSignupAdminPath, "secret-admin-token", `{"email":"second@example.com","password":"Signup-Pass-123"}`)
	if status != http.StatusConflict || res.Task.ID != taskID || res.Task.Status != provider.SignupStatusRunning || !strings.Contains(res.Error.Message, "正在进行") {
		t.Fatalf("expected 409 carrying the running task, got %d %s", status, body)
	}

	// 5. 取消：先进入 cancelling，随后浏览器关闭并以 cancelled 收尾；号池不新增账号。
	status, body, res = doGrokSignupRequest(t, router, http.MethodPost, cancelPath, "secret-admin-token", `{"task_id":"`+taskID+`"}`)
	if status != http.StatusOK || res.Task.Status != provider.SignupStatusCancelling {
		t.Fatalf("cancel should be accepted while running: %d %s", status, body)
	}
	done := pollGrokSignupTask(t, router, "secret-admin-token", taskID)
	if done.Status != provider.SignupStatusCancelled || done.Phase != provider.SignupPhaseCancelled || !done.BrowserClosed {
		t.Fatalf("unexpected settled task: %+v", done)
	}
	if !strings.Contains(done.Error, "已取消") || !strings.Contains(done.Error, "未写入账号") {
		t.Fatalf("cancel reason missing: %q", done.Error)
	}
	if list := grokProv.ListAccounts("", "", ""); len(list) != 0 {
		t.Fatalf("cancelled signup must not write any account: %+v", list)
	}

	// 6. 终态之后：再取消被拒绝，未知任务返回 404。
	status, _, res = doGrokSignupRequest(t, router, http.MethodPost, cancelPath, "secret-admin-token", `{"task_id":"`+taskID+`"}`)
	if status != http.StatusConflict || !strings.Contains(res.Error.Message, "已结束") {
		t.Fatalf("cancelling a settled task should return 409, got %d %+v", status, res.Error)
	}
	if status, _, res = doGrokSignupRequest(t, router, http.MethodPost, cancelPath, "secret-admin-token", `{"task_id":"missing"}`); status != http.StatusNotFound {
		t.Fatalf("cancelling an unknown task should return 404, got %d %+v", status, res.Error)
	}

	// 7. 审计：发起、取消请求、取消收尾都有事件，且不含密码或 Cookie。
	notes := grokSignupAuditNotes(auditLog, grokSignupAdminPath)
	joined := strings.Join(notes, ",")
	for _, want := range []string{"signup_started", "signup_cancel_requested", "signup_cancelled"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing audit note %q in %v", want, notes)
		}
	}
	encoded, _ := json.Marshal(grokSignupAuditEntries(auditLog, grokSignupAdminPath))
	if strings.Contains(string(encoded), grokSignupTestPassword) || strings.Contains(string(encoded), "sso=") {
		t.Fatalf("audit entries leaked credentials: %s", encoded)
	}
}

func TestGrokSignupHandlerCompletionShowsAccountAndProbe(t *testing.T) {
	upstream := newGrokSignupUpstream(t, http.StatusOK)
	router, _, auditLog := setupGrokSignupRouter(t, "", upstream.URL, provider.GrokSignupHooks{
		OpenGrace: time.Hour,
		RunSession: func(_ context.Context, session provider.GrokSignupSession) (string, bool, error) {
			session.OnPhase(provider.SignupPhaseWaitHuman)
			session.OnPhase(provider.SignupPhasePrefillEmail)
			session.OnPhase(provider.SignupPhaseExtractCredentials)
			return grokSignupTestCookie, true, nil
		},
	})

	_, _, res := doGrokSignupRequest(t, router, http.MethodPost, grokSignupAdminPath, "", `{"email":"demo@example.com","password":"Signup-Pass-123","skip_proxy":true}`)
	if res.Task.ID == "" {
		t.Fatalf("start signup failed: %+v", res)
	}
	done := pollGrokSignupTask(t, router, "", res.Task.ID)
	if done.Status != provider.SignupStatusCompleted || done.AccountID != "grok-demo" || done.AccountStatus != "active" {
		t.Fatalf("unexpected completed task: %+v", done)
	}
	if done.Probe == nil || !done.Probe.OK || done.Probe.HTTPStatus != http.StatusOK || !done.EmailPrefilled {
		t.Fatalf("expected passing probe and prefill milestone: %+v", done)
	}
	wantPhases := []string{
		provider.SignupPhaseOpenSignup, provider.SignupPhaseWaitHuman, provider.SignupPhasePrefillEmail,
		provider.SignupPhaseExtractCredentials, provider.SignupPhaseVerifyPool, provider.SignupPhaseCompleted,
	}
	var gotPhases []string
	for _, event := range done.Phases {
		gotPhases = append(gotPhases, event.Phase)
	}
	if strings.Join(gotPhases, ",") != strings.Join(wantPhases, ",") {
		t.Fatalf("phase timeline = %v, want %v", gotPhases, wantPhases)
	}

	// 号池里出现该账号，列表接口照旧不外泄密码。
	listReq := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/grok/accounts", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, listReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), grokSignupTestEmail) || strings.Contains(rec.Body.String(), grokSignupTestPassword) {
		t.Fatalf("account list after signup: %d %s", rec.Code, rec.Body.String())
	}
	if notes := grokSignupAuditNotes(auditLog, grokSignupAdminPath); !containsString(notes, "signup_completed") {
		t.Fatalf("missing signup_completed audit note: %v", notes)
	}
}

func TestGrokSignupProbeFailureIsSurfacedOnCompletedTask(t *testing.T) {
	upstream := newGrokSignupUpstream(t, http.StatusUnauthorized)
	router, _, _ := setupGrokSignupRouter(t, "", upstream.URL, provider.GrokSignupHooks{
		RunSession: func(context.Context, provider.GrokSignupSession) (string, bool, error) {
			return "sso=not_yet_valid; sso-rw=not_yet_valid", true, nil
		},
	})
	_, _, res := doGrokSignupRequest(t, router, http.MethodPost, grokSignupAdminPath, "", `{"email":"demo@example.com","password":"Signup-Pass-123","skip_proxy":true}`)
	done := pollGrokSignupTask(t, router, "", res.Task.ID)
	if done.Status != provider.SignupStatusCompleted || done.Probe == nil || done.Probe.OK || done.AccountStatus != "expired" {
		t.Fatalf("probe failure must be visible on the completed task: %+v", done)
	}
}

func TestGrokAccountUpdatePasswordAction(t *testing.T) {
	router, grokProv, _ := setupGrokSignupRouter(t, "secret-admin-token", "https://grok.com", provider.GrokSignupHooks{})
	grokProv.AddAccounts([]string{"demo@example.com|Old-Pass-123|sso=keep_sso; sso-rw=keep_rw"}, false)
	const actionPath = "/admin/api/v1/providers/grok/accounts/grok-demo/action"

	if status, _, _ := doGrokSignupRequest(t, router, http.MethodPost, actionPath, "", `{"action":"update_password","password":"Actual-Pass-456"}`); status != http.StatusUnauthorized {
		t.Fatalf("update_password must be admin protected, got %d", status)
	}
	status, _, res := doGrokSignupRequest(t, router, http.MethodPost, actionPath, "secret-admin-token", `{"action":"update_password","password":"Actual-Pass-456"}`)
	if status != http.StatusOK {
		t.Fatalf("update_password failed: %d %+v", status, res)
	}

	// 登录辅助接口回读：密码已更新，Cookie 与状态保持不变。
	helperReq := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/grok/accounts/grok-demo/login-helper", nil)
	helperReq.Header.Set("X-Admin-Token", "secret-admin-token")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, helperReq)
	var helper struct {
		Password string `json:"password"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &helper)
	if rec.Code != http.StatusOK || helper.Password != "Actual-Pass-456" {
		t.Fatalf("password was not updated in the pool: %d %s", rec.Code, rec.Body.String())
	}
	if list := grokProv.ListAccounts("", "", ""); list[0].Status != "active" || list[0].TokenPreview == "未提取 SSO" {
		t.Fatalf("password update must keep the account usable: %+v", list[0])
	}

	status, _, res = doGrokSignupRequest(t, router, http.MethodPost, actionPath, "secret-admin-token", `{"action":"update_password","password":"bad|password"}`)
	if status != http.StatusBadRequest || !strings.Contains(res.Error.Message, "密码") {
		t.Fatalf("invalid password must be rejected: %d %+v", status, res.Error)
	}
	status, _, res = doGrokSignupRequest(t, router, http.MethodPost, "/admin/api/v1/providers/grok/accounts/missing/action", "secret-admin-token", `{"action":"update_password","password":"Actual-Pass-456"}`)
	if status != http.StatusBadRequest || !strings.Contains(res.Error.Message, "账号不存在") {
		t.Fatalf("unknown account must be rejected: %d %+v", status, res.Error)
	}
}
