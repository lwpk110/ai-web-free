package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/provider"

	"github.com/gin-gonic/gin"
)

func TestAdminModelPermissionsRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"success":true,"output":{"total":1,"page_no":1,"page_size":200,"permissions":[{"model":"qwen-plus","name":"Qwen Plus","permissions":{"inference":true}}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"output":null}`))
	}))
	defer upstream.Close()

	pool := accounts.NewPool(nil)
	cfg := &config.Config{}
	reg := provider.NewRegistry()
	reg.Register(provider.NewChatGPTProvider(pool, nil, cfg, nil))
	reg.Register(provider.NewDashScopeProvider([]string{"sk-route-test"}, upstream.URL))
	router := RegisterRouterWithDeps(RouterDeps{AccountPool: pool, Registry: reg, Config: cfg})

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/dashscope/accounts/dashscope-key-1/model-permissions?scope=AUTHORIZED", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Result provider.DashScopeModelPermissionPage `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || len(listResp.Result.Permissions) != 1 || listResp.Result.Permissions[0].Model != "qwen-plus" {
		t.Fatalf("unexpected list body %s (err=%v)", w.Body.String(), err)
	}

	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/dashscope/accounts/dashscope-key-1/model-permissions", strings.NewReader(`{"models":[{"model":"qwen-max","inference":true}]}`)))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"updated":1`) {
		t.Fatalf("update status %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/chatgpt/accounts/x/model-permissions", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported provider, got %d", w.Code)
	}
}
