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
	"ai-web-free/internal/gatewaykeys"
	"ai-web-free/internal/provider"
)

func indexCatalogModels(t *testing.T, body []byte) map[string]chatModel {
	t.Helper()
	var resp struct {
		Data []chatModel `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("unmarshal catalog: %v (%s)", err, string(body))
	}
	out := make(map[string]chatModel, len(resp.Data))
	for _, m := range resp.Data {
		out[m.Provider+":"+m.ID] = m
	}
	return out
}

func TestChatCatalogImageModelAvailabilityAndIsolation(t *testing.T) {
	isolateChatProvider(t)

	// Mock Grok rate-limits endpoint returning IMAGINE_USAGE_REASON_NOT_IN_PLAN for free account.
	grokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"image":{"available":false,"remainingQueries":0,"reason":"IMAGINE_USAGE_REASON_NOT_IN_PLAN"}}`))
	}))
	t.Cleanup(grokSrv.Close)

	grokProv := provider.NewGrokProvider(nil, grokSrv.URL, "", accounts.PoolPolicy{})
	grokProv.AddAccounts([]string{"sso=grok-free-account"}, false)
	grokSnaps := grokProv.ListAccounts("", "", "")
	if len(grokSnaps) != 1 {
		t.Fatalf("expected 1 grok account, got %d", len(grokSnaps))
	}
	if _, err := grokProv.RefreshImageQuota(context.Background(), grokSnaps[0].ID); err != nil {
		t.Fatalf("refresh grok quota: %v", err)
	}

	reg := provider.NewRegistry()
	freeAcct := modelTestAccount(accounts.TypeFree, &modelsTestClient{})
	freeAcct.ID = "cg-free-1"
	freeAcct.Models = []string{"gpt-6"}
	pool := accounts.NewPool([]*accounts.Account{freeAcct})

	cgProv := provider.NewChatGPTProvider(pool, nil, &config.Config{}, nil)
	reg.Register(cgProv)
	reg.Register(grokProv)
	reg.Register(provider.NewGeminiProvider(nil))
	dsProv := provider.NewDashScopeProvider(nil, "http://127.0.0.1:1")
	dsProv.AddKeys([]string{"sk-dashscope-unit"})
	reg.Register(dsProv)
	sfProv := provider.NewSiliconFlowProvider(nil, "http://127.0.0.1:1")
	reg.Register(sfProv)
	jmProv := provider.NewJimengProvider(nil)
	reg.Register(jmProv)

	r, _ := chatTestRouter(pool, &config.Config{ToolCallingEnabled: true}, reg, nil)
	w := chatRequest(r, "")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d %s", w.Code, w.Body.String())
	}
	byKey := indexCatalogModels(t, w.Body.Bytes())

	// 1. ChatGPT image models are present with kind="image" and available because logged-in free account is active.
	for _, id := range []string{"gpt-image-2.5", "gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "gpt-image-2.6", "gpt-image-1", "dall-e-3"} {
		m, ok := byKey["chatgpt:"+id]
		if !ok {
			t.Fatalf("missing chatgpt image model %s in catalog", id)
		}
		if m.Kind != "image" || m.Availability != "available" || m.Reason != "" {
			t.Fatalf("%s: want kind=image available/'', got %+v", id, m)
		}
		if m.Capabilities.Images || m.Capabilities.Tools {
			t.Fatalf("%s: image generation model should not claim chat upload/tool capabilities: %+v", id, m.Capabilities)
		}
	}

	// 2. Grok free account probed as IMAGINE_USAGE_REASON_NOT_IN_PLAN -> unavailable / image_plan_required.
	grokImg, ok := byKey["grok:grok-2-image"]
	if !ok || grokImg.Kind != "image" || grokImg.Availability != "unavailable" || grokImg.Reason != "image_plan_required" {
		t.Fatalf("grok-2-image: want kind=image unavailable/image_plan_required, got %+v (ok=%v)", grokImg, ok)
	}

	// 3. Gemini / SiliconFlow / Jimeng with empty pools -> unavailable / no_account.
	for _, key := range []string{"gemini:gemini-2.5-flash-image", "siliconflow:flux-schnell", "jimeng:jimeng-4.5"} {
		m, ok := byKey[key]
		if !ok || m.Kind != "image" || m.Availability != "unavailable" || m.Reason != "no_account" {
			t.Fatalf("%s: want kind=image unavailable/no_account, got %+v (ok=%v)", key, m, ok)
		}
	}

	// 4. DashScope with active key -> available.
	wanx, ok := byKey["dashscope:wanx-v1"]
	if !ok || wanx.Kind != "image" || wanx.Availability != "available" || wanx.Reason != "" {
		t.Fatalf("dashscope:wanx-v1: want kind=image available/'', got %+v (ok=%v)", wanx, ok)
	}

	// 5. Image cooldown on ChatGPT account marks ChatGPT image models unavailable/cooldown while chat stays available.
	pool.ReportRateLimit(freeAcct, true, 5*time.Minute, "image limit")
	wCooldown := chatRequest(r, "")
	byKeyCooldown := indexCatalogModels(t, wCooldown.Body.Bytes())
	if m := byKeyCooldown["chatgpt:gpt-image-2.5"]; m.Availability != "unavailable" || m.Reason != "cooldown" {
		t.Fatalf("image cooldown: want unavailable/cooldown, got %+v", m)
	}
	if m := byKeyCooldown["chatgpt:gpt-6"]; m.Availability != "available" {
		t.Fatalf("chat model should stay available during image-only cooldown, got %+v", m)
	}

	// 6. POST /v1/chat/completions still rejects gpt-image-2.5 with wrong_modality.
	wChat := chatRequest(r, `{"model":"gpt-image-2.5","messages":[{"role":"user","content":"draw"}]}`)
	if wChat.Code != http.StatusBadRequest || !strings.Contains(wChat.Body.String(), "wrong_modality") {
		t.Fatalf("chat completions with image model: want 400 wrong_modality, got %d %s", wChat.Code, wChat.Body.String())
	}
}

func TestChatCatalogImageModelStatesForNoAuthAndGatewayGroup(t *testing.T) {
	isolateChatProvider(t)

	// 1. NoAuth-only pool -> login_required for ChatGPT image models.
	noAuth := modelTestAccount(accounts.TypeNoAuth, &modelsTestClient{})
	noAuth.ID = "noauth-1"
	poolNoAuth := accounts.NewPool([]*accounts.Account{noAuth})
	rNoAuth, _ := chatTestRouter(poolNoAuth, &config.Config{}, nil, nil)
	byKey := indexCatalogModels(t, chatRequest(rNoAuth, "").Body.Bytes())
	if m := byKey["chatgpt:gpt-image-2.5"]; m.Kind != "image" || m.Availability != "unavailable" || m.Reason != "login_required" {
		t.Fatalf("noauth pool: want unavailable/login_required, got %+v", m)
	}

	// 2. Gateway group isolates channels: allows ChatGPT image models in allowlist, never leaks Grok/DashScope.
	freeAcct := modelTestAccount(accounts.TypeFree, &modelsTestClient{})
	freeAcct.ID = "grp-cg-1"
	freeAcct.Models = []string{"gpt-6"}
	pool := accounts.NewPool([]*accounts.Account{freeAcct})
	store, _ := gatewaykeys.NewStore(nil, "")
	group, err := store.CreateGroup(gatewaykeys.Group{
		Name:           "img-group",
		Enabled:        true,
		AccountIDs:     []string{freeAcct.ID},
		ModelAllowlist: []string{"gpt-6", "gpt-image-2.5"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := store.CreateKey("img-key", group.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	reg := provider.NewRegistry()
	dsProv := provider.NewDashScopeProvider(nil, "http://127.0.0.1:1")
	dsProv.AddKeys([]string{"sk-ds"})
	reg.Register(dsProv)

	rGrp, _ := chatTestRouter(pool, &config.Config{}, reg, store)
	w := chatRequest(rGrp, "", "Authorization", "Bearer "+key)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d %s", w.Code, w.Body.String())
	}
	byGrp := indexCatalogModels(t, w.Body.Bytes())
	if len(byGrp) != 2 {
		t.Fatalf("expected exactly 2 allowed models (gpt-6, gpt-image-2.5), got %+v", byGrp)
	}
	if m, ok := byGrp["chatgpt:gpt-image-2.5"]; !ok || m.Kind != "image" || m.Availability != "available" {
		t.Fatalf("expected chatgpt:gpt-image-2.5 available in group catalog, got %+v", m)
	}
	if _, leaked := byGrp["dashscope:wanx-v1"]; leaked {
		t.Fatalf("gateway group must not leak non-chatgpt image models: %+v", byGrp)
	}
}
