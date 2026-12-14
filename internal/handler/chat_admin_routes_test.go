package handler

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/chatgpt"
	"ai-web-free/internal/config"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"

	"github.com/gin-gonic/gin"
)

func setupChatAdminRoutesTestRouter(t *testing.T, adminToken string) (*gin.Engine, *audit.RingBuffer, *[]string) {
	t.Helper()
	isolateChatProvider(t)
	gin.SetMode(gin.TestMode)

	var capturedUploadAuth []string
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/app-chat/conversations/new":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"result\":{\"response\":{\"token\":\"admin-chat-ok\"}}}\n\ndata: [DONE]\n\n"))
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files":
			capturedUploadAuth = append(capturedUploadAuth, r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"file_id":    "file-admin-1",
				"upload_url": ts.URL + "/upload-blob",
			})
		case r.Method == http.MethodPut && r.URL.Path == "/upload-blob":
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files/file-admin-1/uploaded":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success"}`))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><script src="https://cdn.oaistatic.com/test?dpl=test-dpl"></script></html>`))
		}
	}))
	t.Cleanup(ts.Close)

	origBaseURL := chatgpt.BaseURL
	chatgpt.BaseURL = ts.URL + "/backend-api"
	t.Cleanup(func() {
		chatgpt.BaseURL = origBaseURL
	})

	acct := accounts.NewAccount("pool-chatgpt-acct", accounts.TypeFree, "pool-chatgpt-token")
	acct.Status = accounts.StatusActive
	acct.Models = []string{"gpt-5-3", "gpt-4o"}
	pool := accounts.NewPool([]*accounts.Account{acct})

	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{
		AdminToken:         adminToken,
		Authorization:      "gateway-secret-key",
		ToolCallingEnabled: true,
	}

	grokProv := provider.NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	grokProv.SetAssetBaseURL(ts.URL)
	grokProv.AddAccounts([]string{"sso=grok-admin-ok; sso-rw=grok-admin-ok"}, false)

	chatgptPlugin := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, chatgptPlugin)
	reg.Register(grokProv)

	auditLog := audit.NewRingBuffer(100, "", 0)
	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
		AuditLog:    auditLog,
	})
	return router, auditLog, &capturedUploadAuth
}

func newMultipartChatFileRequest(t *testing.T, path, filename string, content []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.WriteField("purpose", "assistants"); err != nil {
		t.Fatalf("write purpose: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func TestAdminChatRoutesBypassGatewayAuthorization(t *testing.T) {
	t.Setenv("Authorization", "gateway-secret-key")
	router, auditLog, uploadAuth := setupChatAdminRoutesTestRouter(t, "")

	chatBody := []byte(`{"model":"grok-3","stream":false,"messages":[{"role":"user","content":"hello"}]}`)

	// 1. /v1/* endpoints without Authorization must still return 401 Unauthorized.
	for _, tc := range []struct {
		name string
		req  *http.Request
	}{
		{
			name: "v1 models catalog",
			req:  httptest.NewRequest(http.MethodGet, "/v1/models?chat_catalog=1", nil),
		},
		{
			name: "v1 chat completions",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(chatBody))
				r.Header.Set("Content-Type", "application/json")
				return r
			}(),
		},
		{
			name: "v1 files",
			req:  newMultipartChatFileRequest(t, "/v1/files", "spec.pdf", []byte("%PDF-1.4 sample")),
		},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, tc.req)
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "Unauthorized") {
			t.Fatalf("%s: expected 401 Unauthorized, got %d %s", tc.name, w.Code, w.Body.String())
		}
	}

	// 2. GET /admin/api/v1/chat/models returns live account-pool catalog.
	reqModels := httptest.NewRequest(http.MethodGet, "/admin/api/v1/chat/models", nil)
	wModels := httptest.NewRecorder()
	router.ServeHTTP(wModels, reqModels)
	if wModels.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /admin/api/v1/chat/models, got %d %s", wModels.Code, wModels.Body.String())
	}
	var catResp struct {
		Object string      `json:"object"`
		Data   []chatModel `json:"data"`
	}
	if err := json.Unmarshal(wModels.Body.Bytes(), &catResp); err != nil {
		t.Fatalf("unmarshal chat catalog: %v", err)
	}
	foundChatGPT, foundGrok := false, false
	for _, item := range catResp.Data {
		if item.ID == "gpt-5-3" && item.Provider == "chatgpt" && item.Availability == "available" && item.Capabilities.Images {
			foundChatGPT = true
		}
		if item.Provider == "grok" && item.Availability == "available" {
			foundGrok = true
		}
	}
	if !foundChatGPT || !foundGrok {
		t.Fatalf("expected both chatgpt (gpt-5-3) and grok models available in admin catalog, got %+v", catResp.Data)
	}

	// 3. POST /admin/api/v1/chat/completions serves via pool and logs admin path.
	reqChat := httptest.NewRequest(http.MethodPost, "/admin/api/v1/chat/completions", bytes.NewReader(chatBody))
	reqChat.Header.Set("Content-Type", "application/json")
	wChat := httptest.NewRecorder()
	router.ServeHTTP(wChat, reqChat)
	if wChat.Code != http.StatusOK || !strings.Contains(wChat.Body.String(), "admin-chat-ok") {
		t.Fatalf("expected 200 OK with admin-chat-ok, got %d %s", wChat.Code, wChat.Body.String())
	}
	entries, _ := auditLog.Query("all", "/admin/api/v1/chat/completions", 10)
	if len(entries) == 0 {
		t.Fatalf("expected audit log entry for /admin/api/v1/chat/completions")
	}

	// 4. POST /admin/api/v1/chat/files uploads using pool ChatGPT account.
	reqFile := newMultipartChatFileRequest(t, "/admin/api/v1/chat/files", "spec.pdf", []byte("%PDF-1.4 sample"))
	wFile := httptest.NewRecorder()
	router.ServeHTTP(wFile, reqFile)
	if wFile.Code != http.StatusOK || !strings.Contains(wFile.Body.String(), "file-admin-1") {
		t.Fatalf("expected 200 OK with file-admin-1 on /admin/api/v1/chat/files, got %d %s", wFile.Code, wFile.Body.String())
	}
	if len(*uploadAuth) != 1 || (*uploadAuth)[0] != "Bearer pool-chatgpt-token" {
		t.Fatalf("expected pool ChatGPT token on upstream file upload, got %v", *uploadAuth)
	}
}

func TestAdminChatRoutesEnforceAdminTokenAndStripHeader(t *testing.T) {
	t.Setenv("Authorization", "gateway-secret-key")
	router, _, uploadAuth := setupChatAdminRoutesTestRouter(t, "admin-secret-token")

	chatBody := []byte(`{"model":"grok-3","stream":false,"messages":[{"role":"user","content":"hello"}]}`)

	// 1. Missing or wrong admin token must be rejected with 401 admin_unauthorized.
	for _, tc := range []struct {
		name  string
		req   *http.Request
		token string
	}{
		{"models no token", httptest.NewRequest(http.MethodGet, "/admin/api/v1/chat/models", nil), ""},
		{"models wrong token", httptest.NewRequest(http.MethodGet, "/admin/api/v1/chat/models", nil), "wrong"},
		{
			"completions no token",
			func() *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/admin/api/v1/chat/completions", bytes.NewReader(chatBody))
				r.Header.Set("Content-Type", "application/json")
				return r
			}(),
			"",
		},
		{"files no token", newMultipartChatFileRequest(t, "/admin/api/v1/chat/files", "a.pdf", []byte("%PDF-1.4")), ""},
	} {
		if tc.token != "" {
			tc.req.Header.Set("X-Admin-Token", tc.token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, tc.req)
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "admin_unauthorized") {
			t.Fatalf("%s: expected 401 admin_unauthorized, got %d %s", tc.name, w.Code, w.Body.String())
		}
	}

	// 2. Valid admin token via Authorization Bearer is stripped before pool resolution.
	reqModels := httptest.NewRequest(http.MethodGet, "/admin/api/v1/chat/models", nil)
	reqModels.Header.Set("Authorization", "Bearer admin-secret-token")
	wModels := httptest.NewRecorder()
	router.ServeHTTP(wModels, reqModels)
	if wModels.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with Bearer admin token on /admin/api/v1/chat/models, got %d %s", wModels.Code, wModels.Body.String())
	}
	var catResp struct {
		Data []chatModel `json:"data"`
	}
	if err := json.Unmarshal(wModels.Body.Bytes(), &catResp); err != nil {
		t.Fatalf("unmarshal catalog: %v", err)
	}
	foundAvailable := false
	for _, item := range catResp.Data {
		if item.ID == "gpt-5-3" && item.Availability == "available" {
			foundAvailable = true
		}
	}
	if !foundAvailable {
		t.Fatalf("expected gpt-5-3 available (not treated as external token), got %+v", catResp.Data)
	}

	// 3. Valid X-Admin-Token on completions and Bearer admin token on files both succeed via pool.
	reqChat := httptest.NewRequest(http.MethodPost, "/admin/api/v1/chat/completions", bytes.NewReader(chatBody))
	reqChat.Header.Set("Content-Type", "application/json")
	reqChat.Header.Set("X-Admin-Token", "admin-secret-token")
	wChat := httptest.NewRecorder()
	router.ServeHTTP(wChat, reqChat)
	if wChat.Code != http.StatusOK || !strings.Contains(wChat.Body.String(), "admin-chat-ok") {
		t.Fatalf("expected 200 OK with X-Admin-Token on /admin/api/v1/chat/completions, got %d %s", wChat.Code, wChat.Body.String())
	}

	reqFile := newMultipartChatFileRequest(t, "/admin/api/v1/chat/files", "b.pdf", []byte("%PDF-1.4"))
	reqFile.Header.Set("Authorization", "Bearer admin-secret-token")
	wFile := httptest.NewRecorder()
	router.ServeHTTP(wFile, reqFile)
	if wFile.Code != http.StatusOK || !strings.Contains(wFile.Body.String(), "file-admin-1") {
		t.Fatalf("expected 200 OK with Bearer admin token on /admin/api/v1/chat/files, got %d %s", wFile.Code, wFile.Body.String())
	}
	if len(*uploadAuth) != 1 || (*uploadAuth)[0] != "Bearer pool-chatgpt-token" {
		t.Fatalf("expected stripped admin header and pool ChatGPT token on upload, got %v", *uploadAuth)
	}
}
