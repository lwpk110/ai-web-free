package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-web-free/httpclient"
	"ai-web-free/internal/accounts"
	"ai-web-free/internal/chatgpt"
	"ai-web-free/internal/config"
	"ai-web-free/internal/provider"
	"ai-web-free/middlewares"

	"github.com/gin-gonic/gin"
)

type modelsTestClient struct {
	status  int
	body    string
	err     error
	calls   int
	method  httpclient.HttpMethod
	url     string
	headers httpclient.Headers
	cookies []*http.Cookie
}

func (f *modelsTestClient) Request(method httpclient.HttpMethod, url string, headers httpclient.Headers, cookies []*http.Cookie, body io.Reader) (*http.Response, error) {
	f.calls++
	f.method, f.url, f.headers, f.cookies = method, url, headers, cookies
	if f.err != nil {
		return nil, f.err
	}
	return &http.Response{StatusCode: f.status, Body: io.NopCloser(strings.NewReader(f.body))}, nil
}

func (f *modelsTestClient) SetProxy(string) error             { return nil }
func (f *modelsTestClient) SetCookies(string, []*http.Cookie) {}
func (f *modelsTestClient) GetCookies(string) []*http.Cookie  { return nil }

func modelTestAccount(kind accounts.AccountType, client *modelsTestClient) *accounts.Account {
	acct := accounts.NewAccount("model-test", kind, "upstream-token")
	acct.Status = accounts.StatusActive
	acct.Client = client
	acct.Fingerprint = accounts.BrowserFingerprint{OaiDeviceID: "test-device", UserAgent: "test-agent"}
	return acct
}

func requestModels(h *ModelsHandler, auth, team string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Request.Header.Set("Authorization", auth)
	c.Request.Header.Set("ChatGPT-Account-ID", team)
	h.ListModels(c)
	return w
}

func TestListModelsMapsUpstream(t *testing.T) {
	client := &modelsTestClient{status: 200, body: `{"models":[{"slug":"new-model","title":"New Model"},{"slug":"thinking-model"},{"slug":"new-model"},{"slug":""}]}`}
	acct := modelTestAccount(accounts.TypeFree, client)
	h := NewModelsHandler(accounts.NewPool([]*accounts.Account{acct}), &config.Config{Authorization: "service-key"})
	w := requestModels(h, "Bearer service-key", "workspace-id")
	if w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	var got struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			Created int64  `json:"created"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Object != "list" || len(got.Data) != 2 || got.Data[0].ID != "new-model" || got.Data[1].ID != "thinking-model" {
		t.Fatalf("unexpected model list: %s", w.Body.String())
	}
	for _, model := range got.Data {
		if model.Object != "model" || model.OwnedBy != "openai" || model.Created != 0 {
			t.Fatalf("unexpected model metadata: %+v", model)
		}
	}
	if client.method != httpclient.GET || client.url != chatgpt.BaseURL+"/models" {
		t.Fatalf("upstream request = %s %s", client.method, client.url)
	}
	for key, want := range map[string]string{"Authorization": "Bearer upstream-token", "Chatgpt-Account-Id": "workspace-id", "User-Agent": "test-agent", "Oai-Device-Id": "test-device"} {
		if client.headers[key] != want {
			t.Errorf("header %s = %q, want %q", key, client.headers[key], want)
		}
	}
	if acct.TeamUserID != "" {
		t.Fatal("request team selection leaked into pooled account")
	}
	client.body = `{"models":[{"slug":"updated-model"}]}`
	w = requestModels(h, "Bearer service-key", "")
	if w.Code != 200 || client.calls != 2 || !strings.Contains(w.Body.String(), `"id":"updated-model"`) {
		t.Fatalf("model list did not refresh: %s", w.Body.String())
	}
	if client.headers["Chatgpt-Account-Id"] != "" {
		t.Fatal("workspace header leaked into next request")
	}
}

func TestListModelsErrors(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status int
		body   string
		err    error
		want   int
	}{
		{"unauthorized", 401, `{"detail":"expired"}`, nil, 401},
		{"forbidden", 403, "<html>blocked</html>", nil, 403},
		{"rate limited", 429, `{"detail":"limited"}`, nil, 429},
		{"server error", 503, "unavailable", nil, 503},
		{"invalid json", 200, "<html>challenge</html>", nil, 502},
		{"missing models", 200, `{}`, nil, 502},
		{"null models", 200, `{"models":null}`, nil, 502},
		{"wrong model type", 200, `{"models":"bad"}`, nil, 502},
		{"transport", 0, "", errors.New("connection failed"), 502},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := &modelsTestClient{status: tt.status, body: tt.body, err: tt.err}
			acct := modelTestAccount(accounts.TypeFree, client)
			h := NewModelsHandler(accounts.NewPool([]*accounts.Account{acct}), &config.Config{})
			w := requestModels(h, "", "")
			if w.Code != tt.want || !strings.Contains(w.Body.String(), `"error":`) || strings.Contains(w.Body.String(), `"data":`) {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if tt.status == 401 && acct.Status != accounts.StatusExpired {
				t.Fatal("expired token was not reported to account pool")
			}
		})
	}
}

func TestListModelsEmptyAndPaidPool(t *testing.T) {
	client := &modelsTestClient{status: 200, body: `{"models":[]}`}
	acct := modelTestAccount(accounts.TypePUID, client)
	h := NewModelsHandler(accounts.NewPool([]*accounts.Account{acct}), &config.Config{})
	w := requestModels(h, "", "")
	if w.Code != 200 || w.Body.String() != `{"object":"list","data":[]}` {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestListModelsRequiresLoggedInAccount(t *testing.T) {
	for _, kind := range []accounts.AccountType{accounts.TypeNoAuth, accounts.TypeFree} {
		client := &modelsTestClient{status: 200, body: `{"models":[]}`}
		acct := modelTestAccount(kind, client)
		if kind == accounts.TypeFree {
			acct.Status = accounts.StatusDisabled
		}
		h := NewModelsHandler(accounts.NewPool([]*accounts.Account{acct}), &config.Config{})
		w := requestModels(h, "", "")
		if w.Code != 401 || client.calls != 0 {
			t.Fatalf("status=%d calls=%d body=%s", w.Code, client.calls, w.Body.String())
		}
	}
	h := NewModelsHandler(accounts.NewPool(nil), &config.Config{EnableExternalToken: false})
	w := requestModels(h, "Bearer eyJexternal", "")
	if w.Code != 401 {
		t.Fatalf("disabled external token status=%d", w.Code)
	}
	w = requestModels(h, "Bearer 00000000-0000-0000-0000-000000000001", "")
	if w.Code != 403 {
		t.Fatalf("anonymous token status=%d", w.Code)
	}
}

func TestListModelsMiddlewareExternalToken(t *testing.T) {
	t.Setenv("Authorization", "service-key")
	pool := accounts.NewPool(nil)
	acct := pool.GetOrCreateTempAccount("eyJexternal-token", "test-agent", "")
	client := &modelsTestClient{status: 200, body: `{"models":[{"slug":"external-model"}]}`}
	acct.Client = client
	h := NewModelsHandler(pool, &config.Config{Authorization: "service-key", EnableExternalToken: true})
	router := gin.New()
	router.GET("/v1/models", middlewares.Authorization, h.ListModels)
	for _, tt := range []struct {
		auth string
		want int
	}{
		{"Bearer wrong-key", 401},
		{"Bearer service-key eyJexternal-token,team-id", 200},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", tt.auth)
		router.ServeHTTP(w, req)
		if w.Code != tt.want {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	}
	if acct.TeamUserID != "" {
		t.Fatal("external workspace selection leaked into cached account")
	}
	if client.calls != 1 || client.headers["Authorization"] != "Bearer eyJexternal-token" || client.headers["Chatgpt-Account-Id"] != "team-id" {
		t.Fatalf("external account request = %+v", client)
	}
}

func TestListModelsUsesUpstreamCatalogOnly(t *testing.T) {
	client := &modelsTestClient{
		status: 200,
		body:   `{"models":[{"slug":"gpt-5-6"},{"slug":"gpt-image-2.5"}]}`,
	}
	acct := modelTestAccount(accounts.TypeFree, client)
	h := NewModelsHandler(accounts.NewPool([]*accounts.Account{acct}), &config.Config{})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	h.ListModels(c)

	if w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	var got struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, m := range got.Data {
		counts[m.ID]++
	}
	for _, want := range []string{"gpt-5-6", "gpt-image-2.5"} {
		if counts[want] != 1 {
			t.Errorf("model %q count = %d, want 1 (body=%s)", want, counts[want], w.Body.String())
		}
	}
	if len(got.Data) != 2 {
		t.Fatalf("expected only upstream models, got %+v", got.Data)
	}

	// use_cache=true should reuse pool cache without additional upstream calls
	wCache := httptest.NewRecorder()
	cCache, _ := gin.CreateTestContext(wCache)
	cCache.Request = httptest.NewRequest(http.MethodGet, "/v1/models?use_cache=true", nil)
	h.ListModels(cCache)
	if wCache.Code != 200 || client.calls != 1 || !strings.Contains(wCache.Body.String(), `"id":"gpt-5-6"`) {
		t.Fatalf("expected cached /v1/models response with calls=1, got code=%d calls=%d body=%s", wCache.Code, client.calls, wCache.Body.String())
	}
}

func TestListModelsDoesNotPolluteChatGPTPoolCacheWithOtherProviders(t *testing.T) {
	client := &modelsTestClient{
		status: 200,
		body:   `{"models":[{"slug":"gpt-5-6"},{"slug":"gpt-image-2.5"}]}`,
	}
	acct := modelTestAccount(accounts.TypeFree, client)
	pool := accounts.NewPool([]*accounts.Account{acct})

	reg := provider.NewRegistry()
	gemini := provider.NewGeminiProvider(nil)
	if _, err := gemini.ImportCredentials(provider.ImportRequest{
		CredentialType: "cookie",
		RawText:        "acct@gmail.com----__Secure-1PSID=fake-psid; __Secure-1PSIDTS=fake-ts",
	}); err != nil {
		t.Fatalf("import gemini cookie failed: %v", err)
	}
	reg.Register(gemini)

	h := NewModelsHandler(pool, &config.Config{})
	h.SetRegistry(reg)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	h.ListModels(c)

	if w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"id":"gemini-2.5-flash-image"`) {
		t.Fatalf("expected merged /v1/models response to contain gemini image model, got %s", w.Body.String())
	}

	chatgptModels, _ := pool.ProviderModels("chatgpt")
	for _, id := range chatgptModels {
		if strings.Contains(strings.ToLower(id), "gemini") || strings.Contains(strings.ToLower(id), "imagen") || strings.Contains(strings.ToLower(id), "nano-banana") {
			t.Fatalf("chatgpt pool model cache polluted with non-ChatGPT model %q: %+v", id, chatgptModels)
		}
	}
}
