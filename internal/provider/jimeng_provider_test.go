package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestJimengQueryVideoTaskStateMachine(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/video/create":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{"task_id": "jm_tid_123"},
			})
		case "/api/v1/video/query":
			n := atomic.AddInt32(&calls, 1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"code": 0,
					"data": map[string]interface{}{"status": "RUNNING", "progress": 55},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{
					"status":    "SUCCEEDED",
					"progress":  100,
					"video_url": "https://cdn.example.com/jm_tid_123.mp4",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := NewJimengProvider([]string{"sess-test-1"})
	p.SetBaseURL(srv.URL)

	ctx := context.Background()
	tid, err := p.SubmitVideoTask(ctx, "test prompt", "", 5)
	if err != nil || tid != "jm_tid_123" {
		t.Fatalf("SubmitVideoTask failed: tid=%q err=%v", tid, err)
	}

	st, vurl, prog, err := p.QueryVideoTask(ctx, tid)
	if err != nil || st != "RUNNING" || prog != 55 || vurl != "" {
		t.Fatalf("expected RUNNING/55, got st=%q vurl=%q prog=%d err=%v", st, vurl, prog, err)
	}

	st, vurl, prog, err = p.QueryVideoTask(ctx, tid)
	if err != nil || st != "SUCCEEDED" || prog != 100 || vurl != "https://cdn.example.com/jm_tid_123.mp4" {
		t.Fatalf("expected SUCCEEDED, got st=%q vurl=%q prog=%d err=%v", st, vurl, prog, err)
	}
}

func TestJimengQueryVideoTaskRejectsMissingUpstreamEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	p := NewJimengProvider([]string{"sess-test-2"})
	p.SetBaseURL(srv.URL)

	st, vurl, _, err := p.QueryVideoTask(context.Background(), "jm_tid_404")
	if err == nil || st != "FAILED" || vurl != "" {
		t.Fatalf("expected FAILED + error when upstream query endpoint missing, got st=%q vurl=%q err=%v", st, vurl, err)
	}
	if !strings.Contains(err.Error(), "拒绝伪造成功状态") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestJimengQueryVideoTaskUpstreamFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"code": 0,
			"data": map[string]interface{}{
				"status":    "FAILED",
				"error_msg": "content policy rejected",
			},
		})
	}))
	defer srv.Close()

	p := NewJimengProvider([]string{"sess-test-3"})
	p.SetBaseURL(srv.URL)

	st, _, _, err := p.QueryVideoTask(context.Background(), "jm_tid_fail")
	if err == nil || st != "FAILED" {
		t.Fatalf("expected FAILED, got st=%q err=%v", st, err)
	}
}
