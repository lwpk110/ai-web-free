package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVideoSubmitWithOptions_AllProviders(t *testing.T) {
	// 1. SiliconFlow: aspect_ratio & explicit resolution -> image_size
	var sfSizes []string
	sfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if sz, ok := body["image_size"].(string); ok {
			sfSizes = append(sfSizes, sz)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"requestId":"sf-req-1"}`))
	}))
	defer sfSrv.Close()

	sf := NewSiliconFlowProvider([]string{"sk-sf-test"}, sfSrv.URL)
	sf.client = sfSrv.Client()
	if _, err := sf.SubmitVideoTaskWithOptions(context.Background(), "THUDM/CogVideoX-5b", "portrait", "", 5, VideoSubmitOptions{AspectRatio: "9:16"}); err != nil {
		t.Fatalf("sf SubmitVideoTaskWithOptions aspect_ratio failed: %v", err)
	}
	if _, err := sf.SubmitVideoTaskWithOptions(context.Background(), "THUDM/CogVideoX-5b", "square", "", 5, VideoSubmitOptions{Resolution: "1024x1024"}); err != nil {
		t.Fatalf("sf SubmitVideoTaskWithOptions resolution failed: %v", err)
	}
	if len(sfSizes) != 2 || sfSizes[0] != "720x1280" || sfSizes[1] != "1024x1024" {
		t.Fatalf("unexpected siliconflow image_size values: %+v", sfSizes)
	}

	// 2. DashScope: aspect_ratio & resolution -> parameters.size (WxH with '*')
	var dsSizes []string
	dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Parameters map[string]interface{} `json:"parameters"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if sz, ok := body.Parameters["size"].(string); ok {
			dsSizes = append(dsSizes, sz)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output":{"task_id":"wan-opt-1","task_status":"PENDING"}}`))
	}))
	defer dsSrv.Close()

	ds := NewDashScopeProvider([]string{"sk-ds-test"}, dsSrv.URL)
	ds.client = dsSrv.Client()
	if _, err := ds.SubmitVideoTaskWithOptions(context.Background(), "wan-video-v1", "vertical", "", 5, VideoSubmitOptions{AspectRatio: "9:16"}); err != nil {
		t.Fatalf("ds SubmitVideoTaskWithOptions aspect_ratio failed: %v", err)
	}
	if _, err := ds.SubmitVideoTaskWithOptions(context.Background(), "wan-video-v1", "wide", "", 5, VideoSubmitOptions{Resolution: "1280x720"}); err != nil {
		t.Fatalf("ds SubmitVideoTaskWithOptions resolution failed: %v", err)
	}
	if len(dsSizes) != 2 || dsSizes[0] != "720*1280" || dsSizes[1] != "1280*720" {
		t.Fatalf("unexpected dashscope parameters.size values: %+v", dsSizes)
	}

	// 3. Jimeng: aspect_ratio & resolution forwarded in JSON body
	var jmCaptured map[string]interface{}
	jmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&jmCaptured)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"task_id":"jm-opt-1"}}`))
	}))
	defer jmSrv.Close()

	jm := NewJimengProvider([]string{"sess-test"})
	jm.baseURL = jmSrv.URL
	jm.client = jmSrv.Client()
	if _, err := jm.SubmitVideoTaskWithOptions(context.Background(), "cinematic", "", 5, VideoSubmitOptions{AspectRatio: "9:16", Resolution: "1080p"}); err != nil {
		t.Fatalf("jm SubmitVideoTaskWithOptions failed: %v", err)
	}
	if jmCaptured["aspect_ratio"] != "9:16" || jmCaptured["resolution"] != "1080p" {
		t.Fatalf("unexpected jimeng payload: %+v", jmCaptured)
	}

	// 4. MetaMuse prompt builder with options & audio
	gotPrompt := buildMuseVideoPromptWithOptions("主角微笑", "VID-9999AAAA", 10, true, true, VideoSubmitOptions{
		AspectRatio: "9:16",
		Resolution:  "720x1280 (9:16)",
	})
	for _, want := range []string{"10 秒", "画面比例 9:16", "分辨率 720x1280", "参考图像", "参考音频", "VID-9999AAAA"} {
		if !strings.Contains(gotPrompt, want) {
			t.Fatalf("expected %q in muse prompt %q", want, gotPrompt)
		}
	}
}
