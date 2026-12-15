package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"ai-web-free/internal/db"
	"ai-web-free/internal/provider"

	"github.com/gin-gonic/gin"
)

func TestStudioVoiceDashScopeLifecycle(t *testing.T) {
	var creates, queries, synth atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string
			Input map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("X-DashScope-WorkSpace") != "workspace-a" {
			t.Error("错误的百炼凭据范围")
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "SpeechSynthesizer") {
			synth.Add(1)
			if req.Model != "cosyvoice-v3.5-plus" || req.Input["voice"] != "voice-exact" {
				t.Error("合成没有复用绑定")
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3-test-audio"))
			return
		}
		if r.URL.Path != "/services/audio/tts/customization" || req.Model != "voice-enrollment" {
			t.Error("音色管理请求错误")
		}
		switch req.Input["action"] {
		case "create_voice":
			creates.Add(1)
			if req.Input["target_model"] != "cosyvoice-v3.5-plus" {
				t.Error("创建请求未指定目标模型")
			}
			if req.Input["audio"] != nil {
				if !strings.HasPrefix(req.Input["audio"].(string), "data:audio/wav;base64,") {
					t.Error("参考音频格式错误")
				}
				_, _ = w.Write([]byte(`{"output":{"voice_id":"voice-exact"}}`))
			} else {
				if req.Input["voice_prompt"] != "低沉旁白" || req.Input["prefix"] == "" {
					t.Error("设计参数缺失")
				}
				_, _ = w.Write([]byte(`{"request_id":"test-1","output":{"voice_id":"voice-exact","preview_audio":{"data":"UklGRg==","response_format":"wav"}}}`))
			}
		case "query_voice":
			if queries.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"output":{"status":"DEPLOYING"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"output":{"status":"OK","target_model":"cosyvoice-v3.5-plus"}}`))
		default:
			t.Error("意外的上游请求")
		}
	}))
	defer upstream.Close()
	dsn := filepath.Join(t.TempDir(), "studio.db")
	database, err := db.InitDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	reg := provider.NewRegistry()
	reg.Register(provider.NewDashScopeProvider([]string{"test-key#workspace-a", "other-key#workspace-b"}, upstream.URL))
	service := studioVoiceService{db: database, registry: reg}
	ctx := context.Background()
	input := studioVoiceInput{Provider: "dashscope", Kind: "design", Prompt: "低沉旁白"}
	rec, err := service.create(ctx, studioAdminScope, "request-1", input)
	if err != nil || rec.Status != "creating" || string(rec.PreviewData) != "RIFF" {
		t.Fatalf("创建结果 %+v, %v", rec, err)
	}
	old, err := service.create(ctx, studioAdminScope, "request-1", input)
	if err != nil || old.ID != rec.ID || creates.Load() != 1 {
		t.Fatal("重复请求触发了上游创建")
	}
	input.Prompt = "另一段描述"
	if _, err = service.create(ctx, studioAdminScope, "request-1", input); err == nil {
		t.Fatal("同键不同请求未被拦截")
	}
	if _, err = service.get(ctx, "other-scope", rec.ID); err == nil {
		t.Fatal("跨范围读取成功")
	}
	for _, expected := range []string{"creating", "ready"} {
		rec, err = service.refresh(ctx, studioAdminScope, rec.ID)
		if err != nil || rec.Status != expected {
			t.Fatalf("expected %s, got %s, %v", expected, rec.Status, err)
		}
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err = sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	service.db, err = db.InitDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, audio, err := service.synthesize(ctx, studioAdminScope, rec.ID, "新台词", 1)
	if err != nil || string(audio.Data) != "ID3-test-audio" {
		t.Fatalf("刷新后合成失败: %v", err)
	}
	clone, err := service.create(ctx, studioAdminScope, "request-2", studioVoiceInput{Provider: "dashscope", Kind: "clone", Audio: "data:audio/wav;base64,UklGRg=="})
	if err != nil || creates.Load() != 2 {
		t.Fatalf("复刻失败: %v", err)
	}
	clone, err = service.refresh(ctx, studioAdminScope, clone.ID)
	if err != nil || clone.Status != "ready" {
		t.Fatalf("复刻状态=%s %v", clone.Status, err)
	}
	gin.SetMode(gin.TestMode)
	h := &AudioHandler{runtime: &GatewayRuntime{DB: service.db}, registry: reg}
	r := gin.New()
	r.POST("/admin/preview/:id", markStudioVoiceAdmin, h.PreviewStudioVoice)
	r.POST("/v1/audio/speech", h.TTS)
	for range 2 {
		response := httptest.NewRecorder()
		r.ServeHTTP(response, httptest.NewRequest("POST", "/admin/preview/"+clone.ID, nil))
		if response.Code != 200 || response.Body.String() != "ID3-test-audio" {
			t.Fatalf("复刻试听失败: %d", response.Code)
		}
	}
	if synth.Load() != 2 {
		t.Fatal("重复试听触发了付费合成")
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(`{"input":"test","voice":"`+rec.ID+`"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Allow-Fallback", "true")
	r.ServeHTTP(response, request)
	if response.Code != 404 || synth.Load() != 2 {
		t.Fatal("兼容入口绕过了音色授权")
	}
}

func TestStudioVoiceUnknownCreateDoesNotRetry(t *testing.T) {
	var creates atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Input map[string]any }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Input["action"] == "create_voice" {
			creates.Add(1)
			w.WriteHeader(504)
			return
		}
		_, _ = w.Write([]byte(`{"output":{"voice_list":[]}}`))
	}))
	defer upstream.Close()
	database, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	reg := provider.NewRegistry()
	reg.Register(provider.NewDashScopeProvider([]string{"test-key#a"}, upstream.URL))
	service := studioVoiceService{db: database, registry: reg}
	ctx := context.Background()
	in := studioVoiceInput{Provider: "dashscope", Kind: "design", Prompt: "低沉旁白"}
	rec, err := service.create(ctx, studioAdminScope, "timeout", in)
	if err != nil || rec.Status != "unknown" {
		t.Fatalf("expected unknown, got %s %v", rec.Status, err)
	}
	rec, err = service.refresh(ctx, studioAdminScope, rec.ID)
	if err != nil || rec.Status != "unknown" {
		t.Fatalf("unexpected reconciliation result %s %v", rec.Status, err)
	}
	if _, err = service.create(ctx, studioAdminScope, "timeout", in); err != nil || creates.Load() != 1 {
		t.Fatal("待确认请求被重复执行")
	}
}

// cloneOnlyVoicePlugin 验证新渠道可以复用生命周期，也可以只提供复刻。
type cloneOnlyVoicePlugin struct {
	provider.ProviderPlugin
}

func (p cloneOnlyVoicePlugin) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{ID: "clone-only"}
}

func (p cloneOnlyVoicePlugin) StudioVoiceCapability() provider.StudioVoiceCapability {
	return provider.StudioVoiceCapability{Provider: "clone-only", Label: "仅支持复刻的测试渠道", Available: true, CloneModels: []string{"clone-test"}}
}

func (p cloneOnlyVoicePlugin) BindStudioVoice(kind, model string) (provider.VoiceBinding, error) {
	if kind != "clone" || model != "clone-test" {
		return provider.VoiceBinding{}, studioVoiceErr(400, "voice_model_unsupported", "渠道仅支持复刻")
	}
	return provider.VoiceBinding{Model: model, CredentialRef: "fake-account"}, nil
}

func (p cloneOnlyVoicePlugin) CreateStudioVoice(_ context.Context, b provider.VoiceBinding, in provider.StudioVoiceCreate) (provider.StudioVoiceResult, error) {
	if b.Model != "clone-test" || in.Audio == "" {
		return provider.StudioVoiceResult{}, studioVoiceErr(400, "voice_input_invalid", "参考音频缺失")
	}
	return provider.StudioVoiceResult{ID: "clone-test-upstream"}, nil
}

func (p cloneOnlyVoicePlugin) QueryStudioVoice(_ context.Context, b provider.VoiceBinding, id string) (string, error) {
	if b.CredentialRef != "fake-account" || id != "clone-test-upstream" {
		return "", studioVoiceErr(403, "voice_binding_unavailable", "音色归属错误")
	}
	return "ready", nil
}

func (p cloneOnlyVoicePlugin) SynthesizeStudioVoice(_ context.Context, b provider.VoiceBinding, id, text string, speed float64) (provider.StudioVoiceAudio, error) {
	if b.Model != "clone-test" || id != "clone-test-upstream" {
		return provider.StudioVoiceAudio{}, studioVoiceErr(400, "voice_input_invalid", "音色绑定错误")
	}
	return provider.StudioVoiceAudio{Data: []byte(text), MIME: "audio/mpeg"}, nil
}

func TestStudioVoiceCloneOnlyChannel(t *testing.T) {
	database, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	reg := provider.NewRegistry()
	reg.Register(cloneOnlyVoicePlugin{})
	h := &AudioHandler{runtime: &GatewayRuntime{DB: database}, registry: reg}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/capabilities", markStudioVoiceAdmin, h.StudioVoiceCapabilities)
	response := httptest.NewRecorder()
	r.ServeHTTP(response, httptest.NewRequest("GET", "/capabilities", nil))
	var caps struct {
		Channels []provider.StudioVoiceCapability
	}
	if err = json.Unmarshal(response.Body.Bytes(), &caps); err != nil || len(caps.Channels) != 1 || len(caps.Channels[0].CloneModels) != 1 || len(caps.Channels[0].DesignModels) != 0 {
		t.Fatalf("能力错误: %s", response.Body)
	}
	svc := h.studioVoices()
	ctx := context.Background()
	rec, err := svc.create(ctx, studioAdminScope, "clone", studioVoiceInput{Provider: "clone-only", Model: "clone-test", Kind: "clone", Audio: "data:audio/wav;base64,UklGRg=="})
	if err != nil {
		t.Fatal(err)
	}
	rec, err = svc.refresh(ctx, studioAdminScope, rec.ID)
	if err != nil || rec.Status != "ready" {
		t.Fatalf("状态错误: %v", err)
	}
	_, a, err := svc.synthesize(ctx, studioAdminScope, rec.ID, "测试台词", 1)
	if err != nil || string(a.Data) != "测试台词" {
		t.Fatalf("合成错误: %v", err)
	}
}
