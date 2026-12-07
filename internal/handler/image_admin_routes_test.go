package handler

import (
	"bytes"
	"encoding/base64"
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
	officialtypes "ai-web-free/typings/official"

	"github.com/gin-gonic/gin"
)

func setupImageAdminRoutesTestRouter(t *testing.T, adminToken string) (*gin.Engine, *audit.RingBuffer) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	fakeImageBytes := []byte("FAKE_ADMIN_IMAGE_PNG")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/app-chat/conversations/new":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			payload := `data: {"result":{"response":{"cardAttachment":{"jsonData":"{\"image_chunk\":{\"imageUrl\":\"users/test/generated/img-admin/image.jpg\",\"imageUuid\":\"img-admin\"}}","type":"IMAGE"}}}}`
			_, _ = w.Write([]byte(payload + "\n\n"))
		case "/users/test/generated/img-admin/image.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fakeImageBytes)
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

	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{
		AdminToken:    adminToken,
		Authorization: "gateway-secret-key",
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
	return router, auditLog
}

func newMultipartEditRequest(t *testing.T, path, model, prompt string) (*http.Request, error) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("model", model); err != nil {
		return nil, err
	}
	if err := writer.WriteField("prompt", prompt); err != nil {
		return nil, err
	}
	part, err := writer.CreateFormFile("image", "ref.png")
	if err != nil {
		return nil, err
	}
	if _, err := part.Write([]byte("PNG_DATA")); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req, nil
}

func TestAdminImageRoutesBypassGatewayAuthorization(t *testing.T) {
	t.Setenv("Authorization", "gateway-secret-key")
	router, auditLog := setupImageAdminRoutesTestRouter(t, "")

	genBody := []byte(`{"prompt":"sunset glass pavilion","model":"grok-2-image","response_format":"b64_json"}`)

	// 1. /v1/images/generations without Authorization must still return 401 Unauthorized.
	reqV1Gen := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(genBody))
	reqV1Gen.Header.Set("Content-Type", "application/json")
	wV1Gen := httptest.NewRecorder()
	router.ServeHTTP(wV1Gen, reqV1Gen)
	if wV1Gen.Code != http.StatusUnauthorized || !strings.Contains(wV1Gen.Body.String(), "Unauthorized") {
		t.Fatalf("expected 401 Unauthorized on /v1/images/generations without key, got %d %s", wV1Gen.Code, wV1Gen.Body.String())
	}

	// 2. /v1/images/edits without Authorization must still return 401 Unauthorized.
	reqV1Edit, err := newMultipartEditRequest(t, "/v1/images/edits", "grok-2-image", "relight")
	if err != nil {
		t.Fatalf("build multipart request: %v", err)
	}
	wV1Edit := httptest.NewRecorder()
	router.ServeHTTP(wV1Edit, reqV1Edit)
	if wV1Edit.Code != http.StatusUnauthorized || !strings.Contains(wV1Edit.Body.String(), "Unauthorized") {
		t.Fatalf("expected 401 Unauthorized on /v1/images/edits without key, got %d %s", wV1Edit.Code, wV1Edit.Body.String())
	}

	// 3. /admin/api/v1/images/generations bypasses /v1/* Authorization when ADMIN_TOKEN is unset.
	reqAdminGen := httptest.NewRequest(http.MethodPost, "/admin/api/v1/images/generations", bytes.NewReader(genBody))
	reqAdminGen.Header.Set("Content-Type", "application/json")
	wAdminGen := httptest.NewRecorder()
	router.ServeHTTP(wAdminGen, reqAdminGen)
	if wAdminGen.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /admin/api/v1/images/generations, got %d %s", wAdminGen.Code, wAdminGen.Body.String())
	}
	var genResp officialtypes.ImageGenerationResponse
	if err := json.Unmarshal(wAdminGen.Body.Bytes(), &genResp); err != nil {
		t.Fatalf("unmarshal admin generations response: %v", err)
	}
	expectedB64 := base64.StdEncoding.EncodeToString([]byte("FAKE_ADMIN_IMAGE_PNG"))
	if len(genResp.Data) != 1 || genResp.Data[0].B64JSON != expectedB64 {
		t.Fatalf("unexpected admin generations payload: %+v", genResp)
	}
	entries, _ := auditLog.Query("all", "/admin/api/v1/images/generations", 10)
	if len(entries) == 0 {
		t.Fatalf("expected audit log entry for /admin/api/v1/images/generations")
	}

	// 4. /admin/api/v1/images/edits bypasses /v1/* Authorization and reaches ImageHandler.Edits.
	reqAdminEdit, err := newMultipartEditRequest(t, "/admin/api/v1/images/edits", "grok-2-image", "relight")
	if err != nil {
		t.Fatalf("build admin multipart request: %v", err)
	}
	wAdminEdit := httptest.NewRecorder()
	router.ServeHTTP(wAdminEdit, reqAdminEdit)
	if wAdminEdit.Code != http.StatusBadRequest || !strings.Contains(wAdminEdit.Body.String(), "model_unsupported") {
		t.Fatalf("expected ImageHandler.Edits validation 400 model_unsupported (not 401), got %d %s", wAdminEdit.Code, wAdminEdit.Body.String())
	}
}

func TestAdminImageRoutesRespectAdminTokenProtection(t *testing.T) {
	t.Setenv("Authorization", "gateway-secret-key")
	router, _ := setupImageAdminRoutesTestRouter(t, "admin-secret-token")

	genBody := []byte(`{"prompt":"sunset glass pavilion","model":"grok-2-image","response_format":"b64_json"}`)

	// 1. Missing ADMIN_TOKEN is rejected with 401 admin_unauthorized.
	reqUnauth := httptest.NewRequest(http.MethodPost, "/admin/api/v1/images/generations", bytes.NewReader(genBody))
	reqUnauth.Header.Set("Content-Type", "application/json")
	wUnauth := httptest.NewRecorder()
	router.ServeHTTP(wUnauth, reqUnauth)
	if wUnauth.Code != http.StatusUnauthorized || !strings.Contains(wUnauth.Body.String(), "admin_unauthorized") {
		t.Fatalf("expected 401 admin_unauthorized without token, got %d %s", wUnauth.Code, wUnauth.Body.String())
	}

	reqEditUnauth, err := newMultipartEditRequest(t, "/admin/api/v1/images/edits", "grok-2-image", "relight")
	if err != nil {
		t.Fatalf("build multipart request: %v", err)
	}
	wEditUnauth := httptest.NewRecorder()
	router.ServeHTTP(wEditUnauth, reqEditUnauth)
	if wEditUnauth.Code != http.StatusUnauthorized || !strings.Contains(wEditUnauth.Body.String(), "admin_unauthorized") {
		t.Fatalf("expected 401 admin_unauthorized on edits without token, got %d %s", wEditUnauth.Code, wEditUnauth.Body.String())
	}

	// 2. Valid X-Admin-Token succeeds regardless of global Authorization key.
	reqXToken := httptest.NewRequest(http.MethodPost, "/admin/api/v1/images/generations", bytes.NewReader(genBody))
	reqXToken.Header.Set("Content-Type", "application/json")
	reqXToken.Header.Set("X-Admin-Token", "admin-secret-token")
	wXToken := httptest.NewRecorder()
	router.ServeHTTP(wXToken, reqXToken)
	if wXToken.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with X-Admin-Token, got %d %s", wXToken.Code, wXToken.Body.String())
	}

	// 3. Valid Authorization: Bearer <ADMIN_TOKEN> succeeds and is stripped before handler execution.
	reqBearerAdmin := httptest.NewRequest(http.MethodPost, "/admin/api/v1/images/generations", bytes.NewReader(genBody))
	reqBearerAdmin.Header.Set("Content-Type", "application/json")
	reqBearerAdmin.Header.Set("Authorization", "Bearer admin-secret-token")
	wBearerAdmin := httptest.NewRecorder()
	router.ServeHTTP(wBearerAdmin, reqBearerAdmin)
	if wBearerAdmin.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with Bearer ADMIN_TOKEN, got %d %s", wBearerAdmin.Code, wBearerAdmin.Body.String())
	}

	reqEditXToken, err := newMultipartEditRequest(t, "/admin/api/v1/images/edits", "grok-2-image", "relight")
	if err != nil {
		t.Fatalf("build admin multipart request: %v", err)
	}
	reqEditXToken.Header.Set("X-Admin-Token", "admin-secret-token")
	wEditXToken := httptest.NewRecorder()
	router.ServeHTTP(wEditXToken, reqEditXToken)
	if wEditXToken.Code != http.StatusBadRequest || !strings.Contains(wEditXToken.Body.String(), "model_unsupported") {
		t.Fatalf("expected ImageHandler.Edits validation 400 with X-Admin-Token, got %d %s", wEditXToken.Code, wEditXToken.Body.String())
	}
}

func TestStripAdminAuthorizationHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	cfg := &config.Config{Authorization: "gateway-secret-key"}
	poolMode := false
	seenAuth := "unchanged"
	r.POST("/admin/api/v1/images/generations", stripAdminAuthorizationHeader, func(c *gin.Context) {
		seenAuth = c.GetHeader("Authorization")
		poolMode = isPoolAuthorization(c, cfg)
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/admin/api/v1/images/generations", nil)
	req.Header.Set("Authorization", "Bearer admin-secret-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK || seenAuth != "" || !poolMode {
		t.Fatalf("expected Authorization header stripped and pool mode enabled, code=%d seenAuth=%q poolMode=%v", w.Code, seenAuth, poolMode)
	}
}

