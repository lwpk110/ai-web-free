package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"ai-web-free/internal/provider"
	"ai-web-free/internal/storage"
)

func TestVideoHandlerJimengPollingSucceededAndDownloadVerify(t *testing.T) {
	var queryCount int32
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/video/create":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{"task_id": "jm_poll_1"},
			})
		case "/api/v1/video/query":
			n := atomic.AddInt32(&queryCount, 1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"code": 0,
					"data": map[string]interface{}{"status": "RUNNING", "progress": 60},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{
					"status":    "SUCCEEDED",
					"progress":  100,
					"video_url": srvURL + "/files/jm_poll_1.mp4",
				},
			})
		case "/files/jm_poll_1.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("MOCK-MP4-BYTES"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	jm := provider.NewJimengProvider([]string{"sess-1"})
	jm.SetBaseURL(srv.URL)
	reg := provider.NewRegistry()
	reg.Register(jm)

	vh := NewVideoHandler(reg, nil)
	localStore, err := storage.NewLocalStorageEngine(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStorageEngine failed: %v", err)
	}
	vh.SetStorageEngine(localStore)
	vh.pollIntervalOverride = 20 * time.Millisecond

	task := &VideoTask{
		TaskID:    "vtask_jm_1",
		Provider:  "jimeng",
		Model:     "jimeng-video-2.0",
		Prompt:    "test jimeng polling",
		Duration:  5,
		Status:    "PENDING",
		CreatedAt: time.Now(),
	}
	vh.mu.Lock()
	vh.tasks[task.TaskID] = task
	vh.order = append(vh.order, task.TaskID)
	vh.mu.Unlock()

	vh.executeVideoTask(task)

	got, ok := vh.GetVideoTaskInternal(task.TaskID)
	if !ok || got.Status != "SUCCEEDED" {
		t.Fatalf("expected SUCCEEDED, got status=%q err=%q", got.Status, got.ErrorMsg)
	}
	if atomic.LoadInt32(&queryCount) < 2 {
		t.Fatalf("expected real polling (>=2 queries), got %d", queryCount)
	}
}

func TestVideoHandlerJimengNeverFakesSucceededOnQueryError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/video/create":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{"task_id": "jm_poll_404"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	jm := provider.NewJimengProvider([]string{"sess-2"})
	jm.SetBaseURL(srv.URL)
	reg := provider.NewRegistry()
	reg.Register(jm)

	vh := NewVideoHandler(reg, nil)
	vh.pollIntervalOverride = 20 * time.Millisecond

	task := &VideoTask{
		TaskID:    "vtask_jm_2",
		Provider:  "jimeng",
		Model:     "jimeng-video-2.0",
		Prompt:    "test jimeng no fake success",
		Duration:  5,
		Status:    "PENDING",
		CreatedAt: time.Now(),
	}
	vh.mu.Lock()
	vh.tasks[task.TaskID] = task
	vh.order = append(vh.order, task.TaskID)
	vh.mu.Unlock()

	vh.executeVideoTask(task)

	got, ok := vh.GetVideoTaskInternal(task.TaskID)
	if !ok || got.Status != "FAILED" {
		t.Fatalf("expected FAILED when upstream query endpoint missing, got status=%q url=%q", got.Status, got.VideoURL)
	}
}
