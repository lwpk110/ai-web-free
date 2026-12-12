package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/config"
	"ai-web-free/internal/provider"
	officialtypes "ai-web-free/typings/official"

	"github.com/gin-gonic/gin"
)

func TestGrokImageGenerationsHandlerSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fakeImageBytes := []byte("FAKE_GROK_JPEG_DATA")
	expectedB64 := base64.StdEncoding.EncodeToString(fakeImageBytes)

	// Mock Grok Upstream Server
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/app-chat/conversations/new":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			payload := `data: {"result":{"response":{"cardAttachment":{"jsonData":"{\"image_chunk\":{\"imageUrl\":\"users/test/generated/img-001/image.jpg\",\"imageUuid\":\"img-001\"}}","type":"IMAGE"}}}}`
			_, _ = w.Write([]byte(payload + "\n\n"))
		case "/users/test/generated/img-001/image.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fakeImageBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	// Setup Grok Provider
	grokProv := provider.NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	grokProv.SetAssetBaseURL(ts.URL)
	grokProv.AddAccounts([]string{"sso=grok-token-ok; sso-rw=grok-token-ok"}, false)

	reg := provider.NewRegistry()
	reg.Register(grokProv)

	// Setup ImageHandler with audit log
	auditLog := audit.NewRingBuffer(100, "", 0)
	rt := &GatewayRuntime{
		AuditLog: auditLog,
		Config:   &config.Config{},
	}

	h := NewImageHandler(nil, &config.Config{})
	h.SetRegistry(reg)
	h.SetRuntime(rt)

	r := gin.New()
	r.POST("/v1/images/generations", h.Generations)

	// 1. Test standard JSON response (b64_json format)
	reqBody := []byte(`{"prompt":"a red panda astronaut","model":"grok-2-image","response_format":"b64_json"}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("X-Image-Provider") != "grok" {
		t.Fatalf("expected X-Image-Provider: grok, got: %s", w.Header().Get("X-Image-Provider"))
	}

	var resp officialtypes.ImageGenerationResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to parse response JSON: %v", err)
	}
	if len(resp.Data) == 0 {
		t.Fatalf("expected non-empty image data")
	}
	if resp.Data[0].B64JSON != expectedB64 {
		t.Fatalf("expected b64_json to match encoded bytes")
	}

	// Verify AuditLog was recorded with Grok model
	entries, _ := auditLog.Query("all", "", 10)
	if len(entries) == 0 {
		t.Fatalf("expected audit log entry recorded")
	}
	lastEntry := entries[0]
	if lastEntry.Model != "grok-2-image" {
		t.Fatalf("expected audit log Model=grok-2-image, got: %s", lastEntry.Model)
	}
	if lastEntry.Status != 200 {
		t.Fatalf("expected audit log Status=200, got: %d", lastEntry.Status)
	}
	if !strings.Contains(lastEntry.AccountID, "grok-") {
		t.Fatalf("expected audit log AccountID containing grok-, got: %s", lastEntry.AccountID)
	}
}

func TestGrokImageGenerationsStreamHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fakeImageBytes := []byte("STREAM_GROK_BYTES")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/app-chat/conversations/new":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			payload := `data: {"result":{"response":{"cardAttachment":{"jsonData":"{\"image_chunk\":{\"imageUrl\":\"users/test/image.jpg\"}}","type":"IMAGE"}}}}`
			_, _ = w.Write([]byte(payload + "\n\n"))
		case "/users/test/image.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fakeImageBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	grokProv := provider.NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	grokProv.SetAssetBaseURL(ts.URL)
	grokProv.AddAccounts([]string{"sso=grok-stream-tok; sso-rw=grok-stream-tok"}, false)

	reg := provider.NewRegistry()
	reg.Register(grokProv)

	h := NewImageHandler(nil, &config.Config{})
	h.SetRegistry(reg)
	h.SetRuntime(&GatewayRuntime{Config: &config.Config{}})

	r := gin.New()
	r.POST("/v1/images/generations", h.Generations)

	reqBody := []byte(`{"prompt":"a starry night sky","model":"grok-2-image","stream":true}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for stream, got %d", w.Code)
	}
	bodyStr := w.Body.String()
	if !strings.Contains(bodyStr, "image.generation.result") {
		t.Fatalf("expected stream to contain image.generation.result event")
	}
	if !strings.Contains(bodyStr, "image.generation.completed") {
		t.Fatalf("expected stream to contain image.generation.completed event")
	}
	if !strings.Contains(bodyStr, "data: [DONE]") {
		t.Fatalf("expected stream to end with [DONE]")
	}
}

func TestGrokImageGenerationsFailureNeverFallsThroughToChatGPT(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Mock Grok upstream that fails with 500
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"Internal upstream failure"}}`))
	}))
	defer ts.Close()

	grokProv := provider.NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	grokProv.AddAccounts([]string{"sso=tok-fail; sso-rw=tok-fail"}, false)

	reg := provider.NewRegistry()
	reg.Register(grokProv)

	// We pass a nil/empty ChatGPT pool so if it ever fell through to ChatGPT pool, it would panic or error on ChatGPT
	auditLog := audit.NewRingBuffer(100, "", 0)
	rt := &GatewayRuntime{
		AuditLog: auditLog,
		Config:   &config.Config{},
	}

	h := NewImageHandler(nil, &config.Config{})
	h.SetRegistry(reg)
	h.SetRuntime(rt)

	r := gin.New()
	r.POST("/v1/images/generations", h.Generations)

	reqBody := []byte(`{"prompt":"test grok failure","model":"grok-2-image"}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	// MUST be 500/502 error from Grok, NOT a ChatGPT prepare sentinel EOF
	if w.Code == http.StatusOK {
		t.Fatalf("expected error code, got 200")
	}
	if strings.Contains(w.Body.String(), "chatgpt.com") || strings.Contains(w.Body.String(), "sentinel") {
		t.Fatalf("violation: Grok failure fell through to ChatGPT: %s", w.Body.String())
	}

	entries, _ := auditLog.Query("all", "", 10)
	if len(entries) > 0 {
		lastEntry := entries[0]
		if strings.Contains(lastEntry.Error, "chatgpt.com") {
			t.Fatalf("violation: audit log shows ChatGPT touched: %s", lastEntry.Error)
		}
	}
}

func TestGrokImageEditsReturnsBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)

	h := NewImageHandler(nil, &config.Config{})
	r := gin.New()
	r.POST("/v1/images/edits", h.Edits)

	reqBody := []byte(`{"prompt":"make it blue","model":"grok-2-image"}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for Grok edits, got: %d (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Grok does not support image editing") {
		t.Fatalf("expected rejection message, got: %s", w.Body.String())
	}
}

func TestGrokNonGrokPrefixedModelsRoutingImageAndChat(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fakeImageBytes := []byte("GROK_IMAGINE_AGENT_JPEG")
	expectedB64 := base64.StdEncoding.EncodeToString(fakeImageBytes)
	var seenImageModelNames []string
	var seenChatModelNames []string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"models": [
					{"modelId": "grok-3", "modelMode": "MODEL_MODE_FAST"},
					{"modelId": "imagine-agent-mode"},
					{"modelId": "imagine-video-prompt-enhance"},
					{"modelId": "build"},
					{"modelId": "custom-grok-catalog-canvas"}
				],
				"defaultFreeModel": "grok-3"
			}`))
		case "/rest/app-chat/conversations/new":
			var body struct {
				ModelName             string `json:"modelName"`
				EnableImageGeneration bool   `json:"enableImageGeneration"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if body.EnableImageGeneration {
				seenImageModelNames = append(seenImageModelNames, body.ModelName)
				payload := `data: {"result":{"response":{"cardAttachment":{"jsonData":"{\"image_chunk\":{\"imageUrl\":\"users/test/generated/img-agent/image.jpg\",\"imageUuid\":\"img-agent\"}}","type":"IMAGE"}}}}`
				_, _ = w.Write([]byte(payload + "\n\n"))
			} else {
				seenChatModelNames = append(seenChatModelNames, body.ModelName)
				payload := `data: {"result":{"response":{"token":"routed:` + body.ModelName + `"}}}`
				_, _ = w.Write([]byte(payload + "\n\n"))
			}
		case "/users/test/generated/img-agent/image.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fakeImageBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	grokProv := provider.NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	grokProv.SetAssetBaseURL(ts.URL)
	grokProv.AddAccounts([]string{"sso=grok-routing-tok; sso-rw=grok-routing-tok"}, false)
	if _, err := grokProv.RefreshModels(context.Background()); err != nil {
		t.Fatalf("RefreshModels failed: %v", err)
	}

	reg := provider.NewRegistry()
	reg.Register(grokProv)

	// Empty ChatGPT pool (no conduit_token / no accounts) ensures any misrouting to ChatGPT fails immediately.
	emptyPool := accounts.NewPool(nil)
	cfg := &config.Config{StreamMode: true}
	rt := &GatewayRuntime{
		AccountPool: emptyPool,
		AuditLog:    audit.NewRingBuffer(100, "", 0),
		Config:      cfg,
	}

	imgH := NewImageHandler(emptyPool, cfg)
	imgH.SetRegistry(reg)
	imgH.SetRuntime(rt)

	chatH := NewChatHandler(emptyPool, cfg)
	chatH.SetRegistry(reg)
	chatH.SetRuntime(rt)

	r := gin.New()
	r.POST("/v1/images/generations", imgH.Generations)
	r.POST("/v1/images/edits", imgH.Edits)
	r.POST("/v1/chat/completions", chatH.Nightmare)
	r.POST("/v1/responses", chatH.Responses)

	// 1. /v1/images/generations routes imagine-agent-mode, imagine-agent-mode-v2, build, and dynamic catalog model to Grok
	for _, m := range []string{"imagine-agent-mode", "imagine-agent-mode-v2", "build", "custom-grok-catalog-canvas"} {
		reqBody, _ := json.Marshal(map[string]any{
			"prompt":          "cinematic neon city",
			"model":           m,
			"response_format": "b64_json",
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 for image model %q, got %d: %s", m, w.Code, w.Body.String())
		}
		if w.Header().Get("X-Image-Provider") != "grok" {
			t.Fatalf("expected X-Image-Provider=grok for %q, got %q", m, w.Header().Get("X-Image-Provider"))
		}
	}

	// 2. GenerateImageData (used by studio_image_generate MCP tool) routes imagine-agent-mode to Grok
	_, b64, usedModel, err := imgH.GenerateImageData(context.Background(), "studio prompt", "imagine-agent-mode", "1024x1024")
	if err != nil {
		t.Fatalf("GenerateImageData(imagine-agent-mode) failed: %v", err)
	}
	if b64 != expectedB64 || usedModel != "imagine-agent-mode" {
		t.Fatalf("unexpected GenerateImageData result: usedModel=%q b64Len=%d", usedModel, len(b64))
	}

	// Verify imagine-agent-mode* resolved to executable upstream model grok-3 for image generation
	if len(seenImageModelNames) < 2 || seenImageModelNames[0] != "grok-3" || seenImageModelNames[1] != "grok-3" {
		t.Fatalf("expected imagine-agent-mode* to resolve to grok-3 upstream, got %v", seenImageModelNames)
	}

	// 3. /v1/images/edits rejects imagine-agent-mode consistently as Grok
	editReq := httptest.NewRequest(http.MethodPost, "/v1/images/edits", strings.NewReader(`{"prompt":"relight","model":"imagine-agent-mode"}`))
	editReq.Header.Set("Content-Type", "application/json")
	editW := httptest.NewRecorder()
	r.ServeHTTP(editW, editReq)
	if editW.Code != http.StatusBadRequest || !strings.Contains(editW.Body.String(), "Grok does not support image editing") {
		t.Fatalf("expected 400 Grok edit rejection for imagine-agent-mode, got %d: %s", editW.Code, editW.Body.String())
	}

	// 4. /v1/chat/completions and /v1/responses route imagine-agent-mode, imagine-video-prompt-enhance, build, and catalog models to Grok
	for _, m := range []string{"imagine-agent-mode", "imagine-video-prompt-enhance", "build", "custom-grok-catalog-canvas"} {
		chatBody, _ := json.Marshal(map[string]any{
			"model": m,
			"messages": []map[string]any{
				{"role": "user", "content": "hello"},
			},
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(chatBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 for chat model %q, got %d: %s", m, w.Code, w.Body.String())
		}
	}

	respReq := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"build","input":"hello"}`))
	respReq.Header.Set("Content-Type", "application/json")
	respW := httptest.NewRecorder()
	r.ServeHTTP(respW, respReq)
	if respW.Code != http.StatusOK {
		t.Fatalf("expected 200 for /v1/responses model=build, got %d: %s", respW.Code, respW.Body.String())
	}
	if len(seenChatModelNames) != 5 {
		t.Fatalf("expected 5 chat calls routed to Grok, got %d (%v)", len(seenChatModelNames), seenChatModelNames)
	}
	if seenChatModelNames[0] != "grok-3" || seenChatModelNames[2] != "build" {
		t.Fatalf("unexpected resolved chat upstream models: %v", seenChatModelNames)
	}
}

func TestGrokImageHandlerRejectsSearchCardAndRequiresExplicitFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	grokTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`data: {"result":{"response":{"cardAttachment":{"cardType":"image_card","type":"render_searched_image","jsonData":"{\"cardType\":\"image_card\",\"type\":\"render_searched_image\",\"url\":\"https://images.unsplash.com/photo-maple.jpg\"}"}}}}` + "\n\n"))
	}))
	defer grokTS.Close()

	sfTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/images/generations" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"images":[{"url":"https://sf.example.com/flux-fallback.png"}]}`))
	}))
	defer sfTS.Close()

	grokProv := provider.NewGrokProvider(nil, grokTS.URL, "", accounts.PoolPolicy{})
	grokProv.SetAssetBaseURL(grokTS.URL)
	grokProv.AddAccounts([]string{"sso=search-token; sso-rw=search-token"}, false)

	sfProv := provider.NewSiliconFlowProvider([]string{"sk-sf-fallback-test"}, sfTS.URL)

	reg := provider.NewRegistry()
	reg.Register(grokProv)
	reg.Register(sfProv)

	emptyPool := &accounts.Pool{}
	cfg := &config.Config{}
	rt := &GatewayRuntime{
		AccountPool: emptyPool,
		AuditLog:    audit.NewRingBuffer(100, "", 0),
		Config:      cfg,
	}

	h := NewImageHandler(emptyPool, cfg)
	h.SetRegistry(reg)
	h.SetRuntime(rt)

	r := gin.New()
	r.POST("/v1/images/generations", h.Generations)

	// 1. Without X-Allow-Fallback, search-card Grok failure MUST return error (no silent fallback)
	req1 := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"prompt":"cyberpunk cat","model":"grok-2-image"}`))
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	if w1.Code == http.StatusOK {
		t.Fatalf("expected non-200 when Grok returns search card and X-Allow-Fallback is absent, got 200: %s", w1.Body.String())
	}

	// 2. GenerateImageData (internal MCP / drama executor) MUST NOT silently fall back to SiliconFlow
	if _, _, usedModel, gdErr := h.GenerateImageData(context.Background(), "cyberpunk cat", "grok-2-image", "1024x1024"); gdErr == nil {
		t.Fatalf("expected GenerateImageData to fail on Grok search card without silent SiliconFlow fallback (got usedModel=%q)", usedModel)
	}

	// 3. With X-Allow-Fallback: true (JSON response), fallback occurs with explicit headers & actual_model
	req2 := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"prompt":"cyberpunk cat","model":"grok-2-image"}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Allow-Fallback", "true")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 on explicit fallback, got %d: %s", w2.Code, w2.Body.String())
	}
	if w2.Header().Get("X-Image-Provider") != "siliconflow" ||
		w2.Header().Get("X-Fallback-Provider") != "siliconflow" ||
		w2.Header().Get("X-Image-Fallback") != "true" ||
		w2.Header().Get("X-Image-Model") != "black-forest-labs/FLUX.1-schnell" ||
		w2.Header().Get("X-Fallback-Reason") == "" {
		t.Fatalf("missing fallback headers: %v", w2.Header())
	}
	var payload map[string]any
	if err := json.Unmarshal(w2.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode fallback json: %v", err)
	}
	if payload["fallback"] != true || payload["actual_provider"] != "siliconflow" || payload["actual_model"] != "black-forest-labs/FLUX.1-schnell" {
		t.Fatalf("unexpected fallback metadata in body: %v", payload)
	}

	// 4. With X-Allow-Fallback: true and stream: true, emits SSE events with actual model
	req3 := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"prompt":"cyberpunk cat","model":"grok-2-image","stream":true}`))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-Allow-Fallback", "true")
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK || !strings.Contains(w3.Body.String(), "image.generation.completed") || !strings.Contains(w3.Body.String(), "black-forest-labs/FLUX.1-schnell") {
		t.Fatalf("expected SSE fallback stream with actual model, got code=%d body=%s", w3.Code, w3.Body.String())
	}
}
