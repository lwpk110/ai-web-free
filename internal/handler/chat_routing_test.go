package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/gatewaykeys"
	"ai-web-free/internal/provider"
	officialtypes "ai-web-free/typings/official"

	"github.com/gin-gonic/gin"
)

func chatTestRouter(pool *accounts.Pool, cfg *config.Config, reg *provider.Registry, store *gatewaykeys.Store) (*gin.Engine, *audit.RingBuffer) {
	r := gin.New()
	log := audit.NewRingBuffer(50, "", 0)
	h := NewChatHandler(pool, cfg)
	h.SetRuntime(&GatewayRuntime{AccountPool: pool, Config: cfg, AuditLog: log})
	h.SetRegistry(reg)
	m := NewModelsHandler(pool, cfg)
	m.SetRegistry(reg)
	r.Use(GatewayKeyAuth(store))
	r.GET("/v1/models", m.ListModels)
	r.POST("/v1/chat/completions", h.Nightmare)
	return r, log
}

func chatRequest(r http.Handler, body string, headers ...string) *httptest.ResponseRecorder {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest("GET", "/v1/models?chat_catalog=1", nil)
	} else {
		req = httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestChatCatalogGroupAndWorkspace(t *testing.T) {
	a := modelTestAccount(accounts.TypeFree, &modelsTestClient{})
	a.Models = []string{"known-a"}
	a.TeamUserID = "space-a"
	b := modelTestAccount(accounts.TypeFree, &modelsTestClient{})
	b.ID = "b"
	b.Models = []string{"known-b"}
	b.TeamUserID = "space-b"
	pool := accounts.NewPool([]*accounts.Account{a, b})
	store, _ := gatewaykeys.NewStore(nil, "")
	group, err := store.CreateGroup(gatewaykeys.Group{Name: "test", Enabled: true, AccountIDs: []string{a.ID}, ModelAllowlist: []string{"known-a"}, ModelAliases: map[string]string{"alias": "known-a"}})
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := store.CreateKey("test", group.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	r, log := chatTestRouter(pool, &config.Config{ToolCallingEnabled: true}, nil, store)
	w := chatRequest(r, "", "Authorization", "Bearer "+key)
	var list struct {
		Data []chatModel `json:"data"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Data) != 2 || list.Data[1].ID != "alias" || !list.Data[1].Alias || list.Data[1].Availability != "available" || !list.Data[1].Capabilities.Tools {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "private, no-store" || a.TotalCalls+b.TotalCalls != 0 {
		t.Fatal("目录查询不应取号或允许共享缓存")
	}
	for _, space := range []string{"a", "b"} {
		w = chatRequest(r, "", "Team-Account-ID", "space-"+space)
		if strings.Count(w.Body.String(), `"id":"known-`) != 1 || !strings.Contains(w.Body.String(), `"id":"known-`+space+`"`) || strings.Contains(w.Body.String(), `"availability":"unknown"`) {
			t.Fatal(w.Body.String())
		}
	}
	w = chatRequest(r, `{"model":"known-b","messages":[{"role":"user","content":"body-private"}]}`, "Authorization", "Bearer "+key)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "model_not_allowed") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	w = chatRequest(r, `{"messages":[{"role":"user","content":"body-private"}]}`, "Authorization", "Bearer "+key)
	if w.Code != 403 {
		t.Fatalf("空模型不能绕过分组限制，得到 %d", w.Code)
	}
	entries, summary := log.Query("all", "", 5)
	if summary.FailedRequests != 2 || len(entries) != 2 || entries[0].Route.Excluded["model_not_allowed"] != 1 {
		t.Fatalf("%+v %+v", summary, entries)
	}
	if chatScope(&accounts.Account{ID: "same", TeamUserID: "a"}, "conv") == chatScope(&accounts.Account{ID: "same", TeamUserID: "b"}, "conv") {
		t.Fatal("会话上下文未限定工作空间")
	}
	if pool.TempAccountInWorkspace("synthetic", "ua", "", "a") == pool.TempAccountInWorkspace("synthetic", "ua", "", "b") {
		t.Fatal("临时工作空间相互污染")
	}
}

func TestChatCatalogCandidateMatchAndCooldown(t *testing.T) {
	a := modelTestAccount(accounts.TypeFree, &modelsTestClient{})
	a.Models = []string{"model-a"}
	b := modelTestAccount(accounts.TypeFree, &modelsTestClient{})
	b.ID = "other"
	b.Models = []string{"model-b"}
	pool := accounts.NewPool([]*accounts.Account{a, b})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	tr := beginChat(c, nil)
	defer tr.finish(c, nil)
	cat := newChatCatalog(c, pool, nil, nil)
	tr.selected(cat.resolve("model-b", false), cat)
	got, _, err := resolveAccountForCapability(c, pool, nil, false, "chat", nil)
	if err != nil || got != b {
		t.Fatal("执行未使用支持该模型的账号")
	}
	pool.ReportRateLimit(b, false, time.Minute, "test")
	cat = newChatCatalog(c, pool, nil, nil)
	if m := cat.resolve("model-b", false); m.Reason != "cooldown" || m.Availability != "unavailable" {
		t.Fatalf("%+v", m)
	}
	if m := cat.resolve("model-a", false); m.Availability != "available" {
		t.Fatalf("%+v", m)
	}
}

// 其他集成测试可能留下全局内存库。各故障样例不能读写其中的账号及冷却状态。
func isolateChatProvider(t *testing.T) {
	t.Helper()
	previous := db.GetDB()
	db.SetDB(nil)
	t.Cleanup(func() { db.SetDB(previous) })
}

func TestChatHardConstraints(t *testing.T) {
	isolateChatProvider(t)
	var called atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called.Add(1); w.WriteHeader(500) }))
	defer server.Close()
	reg := provider.NewRegistry()
	g := provider.NewGrokProvider(nil, server.URL, "", accounts.PoolPolicy{})
	g.AddAccounts([]string{"sso=synthetic-unit"}, false)
	reg.Register(g)
	reg.Register(provider.NewDashScopeProvider(nil, server.URL))
	r, log := chatTestRouter(accounts.NewPool(nil), &config.Config{ChatContextTokens: 10, ToolCallingEnabled: true}, reg, nil)
	for _, tc := range []struct {
		body, reason string
		status       int
	}{
		{`{"model":"build","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,private"}}]}]}`, "images_unsupported", 400},
		{`{"model":"grok-3","tools":[{"type":"function","function":{"name":"f"}}],"messages":[{"role":"user","content":"hi"}]}`, "tools_unsupported", 400},
		{`{"model":"grok","max_completion_tokens":11,"messages":[{"role":"user","content":"hi"}]}`, "context_exceeded", 400},
		{`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`, "no_account", 503},
		{`{"model":"qwen-plus","messages":[{"role":"user","content":"hi"}]}`, "unsupported_channel", 400},
		{`{"model":"gemini-3-pro","messages":[{"role":"user","content":"hi"}]}`, "unsupported_channel", 400},
	} {
		w := chatRequest(r, tc.body, "X-Chat-Source", "session", "X-Chat-Mode", "fixed")
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.reason) || w.Header().Get("X-Request-ID") == "" {
			t.Errorf("want %s got %d %s", tc.reason, w.Code, w.Body.String())
		}
	}
	entries, summary := log.Query("all", "", 20)
	if called.Load() != 0 || summary.FailedRequests != 6 || len(entries) != 6 {
		t.Fatalf("%d %+v", called.Load(), summary)
	}
	for _, e := range entries {
		if e.Route.Source != "session" || e.Route.Mode != "fixed" || e.Route.Result != "error" || e.Route.Excluded[e.Error] != 1 || e.AttemptCount != 0 {
			t.Errorf("%+v", e)
		}
	}
}

func TestChatPluginTerminalAudit(t *testing.T) {
	for _, tc := range []struct {
		name, suffix, code string
		stream             bool
		status             int
	}{
		{"normal", "data: [DONE]\n\n", "", true, 200},
		{"json", "data: [DONE]\n\n", "", false, 200},
		{"late-error", "data: {\"error\":{\"message\":\"sensitive-detail\"}}\n\n", "stream_error", true, 200},
		{"truncated", "", "stream_error", true, 200},
		{"partial-json", "", "stream_error", false, 502},
		{"rate-limit", "", "rate_limited", false, 429},
		{"timeout", "", "first_token_timeout", true, 504},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateChatProvider(t)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.status == 429 {
					w.WriteHeader(429)
					io.WriteString(w, `{"error":{"message":"sensitive-detail"}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(200)
				w.(http.Flusher).Flush()
				if tc.status == 504 {
					select {
					case <-r.Context().Done():
					case <-time.After(2 * time.Second):
					}
					return
				}
				io.WriteString(w, "data: {\"result\":{\"response\":{\"token\":\"partial\"}}}\n\n"+tc.suffix)
			}))
			defer server.Close()
			reg := provider.NewRegistry()
			g := provider.NewGrokProvider(nil, server.URL, "", accounts.PoolPolicy{})
			g.AddAccounts([]string{"sso=synthetic-unit"}, false)
			reg.Register(g)
			cfg := &config.Config{StreamMode: true}
			if tc.status == 504 {
				cfg.ChatFirstTokenTimeout = 150 * time.Millisecond
			}
			r, log := chatTestRouter(accounts.NewPool(nil), cfg, reg, nil)
			body := fmt.Sprintf(`{"model":"grok","stream":%t,"messages":[{"role":"user","content":"body-private"}]}`, tc.stream)
			w := chatRequest(r, body)
			entries, stats := log.Query("all", "", 5)
			if calls.Load() != 1 || w.Code != tc.status || len(entries) != 1 {
				t.Fatalf("calls %d status %d, %s %+v", calls.Load(), w.Code, w.Body.String(), entries)
			}
			e := entries[0]
			if e.ID != w.Header().Get("X-Request-ID") || e.Error != tc.code || e.Route.Provider != "grok" || e.Route.Actual != "grok-3" || e.Route.Source != "api" || e.AttemptCount != 1 {
				t.Fatalf("%+v %+v body=%s", e, e.Route, w.Body.String())
			}
			if tc.status != 429 && tc.status != 504 && e.Route.FirstTokenMs == nil {
				t.Fatal("未记录首字")
			}
			if tc.code != "" {
				if stats.FailedRequests != 1 || e.Route.Result != "error" || strings.Contains(w.Body.String(), "[DONE]") || !strings.Contains(w.Body.String(), tc.code) {
					t.Fatalf("%+v %s", e, w.Body.String())
				}
			} else if stats.FailedRequests != 0 || e.Route.Result != "completed" || !strings.Contains(w.Body.String(), "partial") || tc.stream != strings.Contains(w.Body.String(), "[DONE]") {
				t.Fatalf("%+v %s", e, w.Body.String())
			}
			raw, _ := json.Marshal(e)
			for _, secret := range []string{"body-private", "synthetic-unit", "sensitive-detail", "account_id", "account_email", "proxy"} {
				if strings.Contains(string(raw)+w.Body.String(), secret) {
					t.Fatalf("泄漏 %s", secret)
				}
			}
		})
	}
}

func TestChatCanceledNoRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, log := chatTestRouter(accounts.NewPool([]*accounts.Account{modelTestAccount(accounts.TypeFree, &modelsTestClient{})}), &config.Config{}, nil, nil)
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, "POST", "/v1/chat/completions", strings.NewReader(`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`))
	r.ServeHTTP(w, req)
	entries, _ := log.Query("all", "", 1)
	if len(entries) != 1 || entries[0].Route.Result != "canceled" || entries[0].AttemptCount != 0 || entries[0].Status != 499 || slices.Contains(entries[0].Route.Attempts, 200) || w.Body.Len() != 0 {
		t.Fatalf("%+v %s", entries, w.Body.String())
	}
}

type cancelOnFlush struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w cancelOnFlush) Flush() {
	w.ResponseRecorder.Flush()
	w.cancel()
}

func TestChatCancelAfterFirstToken(t *testing.T) {
	isolateChatProvider(t)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, "data: {\"token\":\"partial\"}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer up.Close()
	reg := provider.NewRegistry()
	g := provider.NewGrokProvider(nil, up.URL, "", accounts.PoolPolicy{})
	g.AddAccounts([]string{"sso=synthetic-one", "sso=synthetic-two"}, false)
	reg.Register(g)
	r, log := chatTestRouter(accounts.NewPool(nil), &config.Config{StreamMode: true}, reg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	w := cancelOnFlush{httptest.NewRecorder(), cancel}
	req := httptest.NewRequestWithContext(ctx, "POST", "/v1/chat/completions", strings.NewReader(`{"model":"grok","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("X-Chat-Source", "agent")
	req.Header.Set("X-Chat-Mode", "auto")
	r.ServeHTTP(w, req)
	entries, _ := log.Query("all", "", 1)
	if calls.Load() != 1 || len(entries) != 1 || entries[0].Route.Result != "canceled" || entries[0].Model != "auto" || entries[0].Route.Source != "agent" || entries[0].Route.Selected != "grok" || entries[0].Route.Actual != "grok-3" || entries[0].Route.FirstTokenMs == nil || !strings.Contains(w.Body.String(), "partial") || strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatalf("calls=%d entries=%+v body=%s", calls.Load(), entries, w.Body.String())
	}
}

func TestChatUnknownNotAutomaticOrLogged(t *testing.T) {
	a := modelTestAccount(accounts.TypeFree, &modelsTestClient{})
	r, log := chatTestRouter(accounts.NewPool([]*accounts.Account{a}), &config.Config{}, nil, nil)
	w := chatRequest(r, `{"model":"private-identifier","messages":[{"role":"user","content":"hi"}]}`, "X-Chat-Mode", "auto")
	if w.Code != 400 || a.TotalCalls != 0 || !strings.Contains(w.Body.String(), "permission_unknown") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = chatRequest(r, `{"model":"private-identifier","tools":[{"type":"function","function":{"name":"f"}}],"messages":[{"role":"user","content":"hi"}]}`, "X-Chat-Mode", "fixed")
	entries, _ := log.Query("all", "", 2)
	if w.Code != 400 || len(entries) != 2 || entries[0].Model != "[custom]" || entries[0].Error != "tools_unsupported" {
		t.Fatal(entries, w.Body.String())
	}
}

func TestChatRecoveryContract(t *testing.T) {
	for _, tc := range []struct {
		name, mode, flag, code string
		status                 int
		allow                  bool
	}{
		{"temporary", "auto", "single", "upstream_error", 503, true},
		{"legacy", "auto", "", "upstream_error", 503, false},
		{"fixed", "fixed", "single", "upstream_error", 503, false},
		{"unauthorized", "auto", "single", "upstream_error", 401, false},
		{"rate-limit", "auto", "single", "rate_limited", 429, false},
		{"model-limit", "auto", "single", "model_cooldown", 429, true},
		{"timeout", "auto", "single", "first_token_timeout", 504, true},
		{"bad-context", "auto", "single", "context_exceeded", 400, false},
		{"late", "auto", "single", "stream_error", 502, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			c.Request.Header.Set("X-Chat-Mode", tc.mode)
			c.Request.Header.Set("X-Chat-Recovery", tc.flag)
			tr := beginChat(c, nil)
			defer tr.finish(c, nil)
			tr.recovery = tr.singleAttempt
			tr.route.Attempts = []int{tc.status}
			failChat(c, tc.status, tc.code)
			if strings.Contains(w.Body.String(), `"retryable":true`) != tc.allow {
				t.Fatal(w.Body.String())
			}
			tr.firstToken()
			if tr.canRecover(tc.status, tc.code) {
				t.Fatal("已收到首字，不能再试")
			}
		})
	}
}

func TestChatRecoveryOnlyForPlainText(t *testing.T) {
	for _, body := range []string{
		`{"messages":[{"role":"tool","content":"result"}]}`,
		`{"messages":[{"role":"assistant","tool_calls":[{"id":"call"}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,YQ=="}}]}]}`,
		`{"tools":[{"type":"function","function":{"name":"save"}}]}`,
	} {
		var req officialtypes.APIRequest
		if err := json.Unmarshal([]byte(body), &req); err != nil || plainChatRequest(req) {
			t.Fatalf("不可重放的请求 %s: %v", body, err)
		}
	}
}

func TestChatRecoveryNoNestedAttempts(t *testing.T) {
	isolateChatProvider(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "9")
		w.WriteHeader(503)
	}))
	defer server.Close()
	reg := provider.NewRegistry()
	g := provider.NewGrokProvider(nil, server.URL, "", accounts.PoolPolicy{})
	g.AddAccounts([]string{"sso=synthetic-one", "sso=synthetic-two"}, false)
	reg.Register(g)
	r, log := chatTestRouter(accounts.NewPool(nil), &config.Config{StreamMode: true}, reg, nil)
	w := chatRequest(r, `{"model":"grok","stream":true,"messages":[{"role":"user","content":"hello"}]}`,
		"X-Chat-Mode", "auto", "X-Chat-Recovery", "single")
	entries, _ := log.Query("all", "", 1)
	if w.Code != 503 || w.Header().Get("Retry-After") != "9" || !strings.Contains(w.Body.String(), `"retryable":true`) ||
		calls.Load() != 1 || len(entries) != 1 || entries[0].AttemptCount != 1 {
		t.Fatalf("calls=%d, status=%d body=%s", calls.Load(), w.Code, w.Body.String())
	}
}

func TestChatCatalogExcludesInactiveProvidersAndStaleBaseModels(t *testing.T) {
	isolateChatProvider(t)
	reg := provider.NewRegistry()
	reg.Register(provider.NewGeminiProvider(nil))
	reg.Register(provider.NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{}))
	reg.Register(provider.NewDashScopeProvider(nil, ""))

	a := modelTestAccount(accounts.TypeFree, &modelsTestClient{})
	a.Models = []string{"gpt-6"}
	r, _ := chatTestRouter(accounts.NewPool([]*accounts.Account{a}), &config.Config{}, reg, nil)

	w := chatRequest(r, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var list struct {
		Data []chatModel `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	gotIDs := make([]string, 0, len(list.Data))
	for _, m := range list.Data {
		gotIDs = append(gotIDs, m.ID)
	}
	if !slices.Contains(gotIDs, "auto") || !slices.Contains(gotIDs, "gpt-6") {
		t.Fatalf("expected auto and gpt-6, got %v", gotIDs)
	}
	for _, forbidden := range []string{"gpt-4o", "gpt-5-3", "gemini-2.5-flash", "grok", "qwen-plus"} {
		if slices.Contains(gotIDs, forbidden) {
			t.Fatalf("did not expect stale or inactive provider model %q in chat catalog: %v", forbidden, gotIDs)
		}
	}
}
