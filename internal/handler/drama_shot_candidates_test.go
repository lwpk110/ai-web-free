package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"ai-web-free/internal/db"
	"ai-web-free/internal/drama"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type shotCandidateExecutor struct {
	mu    sync.Mutex
	calls []string
	mode  string
}

func (e *shotCandidateExecutor) generate(ctx context.Context, key, kind string) (drama.AssetSpec, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, key)
	if (e.mode != "first") != drama.IsShotMediaCandidate(ctx) {
		return drama.AssetSpec{}, errors.New("unexpected generation mode")
	}
	if e.mode == "fail" {
		return drama.AssetSpec{}, errors.New("fixture generation failed")
	}
	return drama.AssetSpec{Kind: kind, URL: "/storage/fixture/" + kind + "-" + e.mode}, nil
}

func (e *shotCandidateExecutor) GeneratePortrait(ctx context.Context, _ *drama.DramaProject, ch drama.CharacterSpec) (drama.AssetSpec, string, error) {
	asset, err := e.generate(ctx, drama.PortraitNodeKey(ch.ID), "image")
	return asset, "fixture", err
}

func (e *shotCandidateExecutor) GenerateSceneAnchor(ctx context.Context, _ *drama.DramaProject, scene drama.SceneSpec) (drama.AssetSpec, string, error) {
	asset, err := e.generate(ctx, drama.SceneNodeKey(scene.ID), "image")
	return asset, "fixture", err
}

func (e *shotCandidateExecutor) GenerateKeyframe(ctx context.Context, _ *drama.DramaProject, shot drama.ShotSpec, _ []string) (drama.AssetSpec, string, bool, string, error) {
	asset, err := e.generate(ctx, drama.KeyframeNodeKey(shot.ID), "image")
	return asset, "fixture", false, "", err
}

func (e *shotCandidateExecutor) GenerateTTS(ctx context.Context, _ *drama.DramaProject, shot drama.ShotSpec, _ *drama.CharacterSpec) (drama.AssetSpec, float64, error) {
	asset, err := e.generate(ctx, drama.TTSNodeKey(shot.ID), "audio")
	dur := 3.0
	if drama.IsShotMediaCandidate(ctx) {
		dur = 7.0
	}
	return asset, dur, err
}

func (e *shotCandidateExecutor) GenerateOrPollVideo(ctx context.Context, _ *drama.DramaProject, shot drama.ShotSpec, existing string, onTaskID func(string)) (drama.AssetSpec, string, bool, string, error) {
	if existing != "" {
		return drama.AssetSpec{}, "", false, "", errors.New("reused the active video task")
	}
	asset, err := e.generate(ctx, drama.VideoNodeKey(shot.ID), "video")
	if err != nil {
		return drama.AssetSpec{}, "ken_burns", true, err.Error(), nil
	}
	onTaskID("task-" + asset.URL)
	return asset, "fixture", false, "", nil
}

func TestDramaShotRetryKeepsActiveMediaAndPersistsSelectableCandidates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drama.db")
	open := func() *gorm.DB {
		gdb, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		sqlDB, err := gdb.DB()
		if err != nil {
			t.Fatal(err)
		}
		sqlDB.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = sqlDB.Close() })
		return gdb
	}
	database := open()
	if err := database.AutoMigrate(&db.DramaProjectRecord{}, &db.DramaRunRecord{}); err != nil {
		t.Fatal(err)
	}
	const id = "two-shots"
	const api = "/drama/" + id
	portraitKey := drama.PortraitNodeKey("cast")
	prevKey := drama.KeyframeNodeKey("first")
	keys := []string{drama.KeyframeNodeKey("second"), drama.TTSNodeKey("second"), drama.VideoNodeKey("second")}
	proj := &drama.DramaProject{
		ID: id, SchemaVersion: 1, Revision: 1,
		Script:     drama.ScriptSpec{Title: "Two shots", AspectRatio: "9:16"},
		Characters: []drama.CharacterSpec{{ID: "cast", Portrait: "cast-image"}},
		Shots: []drama.ShotSpec{
			{ID: "first", Index: 1, Keyframe: "first-frame", DurationSec: 4},
			{ID: "second", Index: 2, SpeakerID: "cast", Continuous: true, Dialogue: "Two", DurationSec: 4},
		},
		Assets: map[string]drama.AssetSpec{
			"cast-image":  {ID: "cast-image", Kind: "image", URL: "/storage/fixture/cast"},
			"first-frame": {ID: "first-frame", Kind: "image", URL: "/storage/fixture/first"},
		},
		Nodes: map[string]*drama.NodeState{
			portraitKey: {Status: drama.StatusReady, Output: "cast-image", Locked: true},
			prevKey:     {Status: drama.StatusReady, Output: "first-frame"},
		},
	}
	drama.SyncNodeHashesAndStates(proj, true)
	projectJSON, err := json.Marshal(proj)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Create(&db.DramaProjectRecord{ID: id, ProjectJSON: string(projectJSON), Revision: proj.Revision}).Error; err != nil {
		t.Fatal(err)
	}
	exec := &shotCandidateExecutor{mode: "first"}
	routerFor := func(database *gorm.DB, engine *drama.Engine) *gin.Engine {
		h := NewDramaHandler(database, nil, nil, nil)
		h.SetEngine(engine)
		r := gin.New()
		r.GET("/drama/:id", h.GetProject)
		r.POST("/drama/:id/nodes/:nodeKey/retry", h.RetryNode)
		r.POST("/drama/:id/assets/select", h.SelectProjectAsset)
		r.POST("/drama/:id/assets/prune", h.PruneProjectAssets)
		return r
	}
	engine := drama.NewEngine(database, exec, nil)
	router := routerFor(database, engine)
	request := func(method, url, body string, status int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, url, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, url, w.Code, status, w.Body.String())
		}
		return w.Body.Bytes()
	}
	readProject := func() *drama.DramaProject {
		t.Helper()
		var out struct{ Project *drama.DramaProject }
		if err := json.Unmarshal(request(http.MethodGet, api, "", http.StatusOK), &out); err != nil || out.Project == nil {
			t.Fatalf("read project: %v", err)
		}
		return out.Project
	}
	run := func(key, wantStatus string) {
		t.Helper()
		var started struct{ Run db.DramaRunRecord }
		if err := json.Unmarshal(request(http.MethodPost, api+"/nodes/"+key+"/retry", "", http.StatusAccepted), &started); err != nil || started.Run.ID == "" {
			t.Fatalf("start %s: %v", key, err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if engine.GetActiveRunID(id) == "" {
				var finished db.DramaRunRecord
				if err := database.First(&finished, "id = ?", started.Run.ID).Error; err != nil {
					t.Fatal(err)
				}
				if finished.Status != wantStatus {
					t.Fatalf("%s: got %s, want %s: %s", key, finished.Status, wantStatus, finished.Error)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("run %s timed out", key)
	}
	for _, key := range keys {
		run(key, "completed")
		p := readProject()
		_, active, candidates, kind := p.ShotMediaSlot(key)
		if p.Assets[*active].URL != "/storage/fixture/"+kind+"-first" || len(*candidates) != 0 || p.Nodes[key].Output != *active {
			t.Fatalf("first generation should activate %s: active=%q history=%v", key, *active, *candidates)
		}
	}

	// Make a prerequisite stale and keep an unrelated failed node. A candidate retry must leave both untouched.
	before, layout, _, err := engine.LoadOrMigrateProject(id)
	if err != nil {
		t.Fatal(err)
	}
	before.Nodes[prevKey].Status = drama.StatusStale
	before.Nodes[drama.VideoNodeKey("first")] = &drama.NodeState{Status: drama.StatusFailed, Error: "prior fixture failure"}
	before.Timeline = drama.AssembleTimeline(before)
	expectedRevision := before.Revision
	before.Revision++
	if err := engine.SaveProjectState(id, expectedRevision, before, layout); err != nil {
		t.Fatal(err)
	}
	before = readProject()
	exec.mu.Lock()
	exec.mode, exec.calls = "candidate", nil
	exec.mu.Unlock()
	for _, key := range keys {
		run(key, "completed")
	}
	exec.mu.Lock()
	calls := slices.Clone(exec.calls)
	exec.mode = "fail"
	exec.mu.Unlock()
	if !slices.Equal(calls, keys) {
		t.Fatalf("candidate runs generated other nodes: %v", calls)
	}
	withCandidates := readProject()
	if !reflect.DeepEqual(before.Nodes, withCandidates.Nodes) || !reflect.DeepEqual(before.Timeline, withCandidates.Timeline) ||
		!reflect.DeepEqual(before.Characters, withCandidates.Characters) || !reflect.DeepEqual(before.Shots[0], withCandidates.Shots[0]) {
		t.Fatal("candidate generation changed effective project state")
	}
	for _, key := range []string{keys[0], keys[2]} {
		run(key, "failed")
	}
	if after := readProject(); !reflect.DeepEqual(after, withCandidates) {
		t.Fatal("failed generation changed project state")
	}

	// Reopen the database and select each candidate through the same API as the UI, then switch back.
	database = open()
	engine = drama.NewEngine(database, nil, nil)
	router = routerFor(database, engine)
	request(http.MethodPost, api+"/assets/prune", `{}`, http.StatusOK)
	reopened := readProject()
	for _, key := range keys {
		_, original, history, kind := reopened.ShotMediaSlot(key)
		if len(*history) != 2 || (*history)[0] != *original || reopened.Assets[(*history)[1]].URL != "/storage/fixture/"+kind+"-candidate" {
			t.Fatalf("reopened history for %s: %v", key, *history)
		}
		candidate := (*history)[1]
		if key == keys[0] {
			request(http.MethodPost, api+"/assets/select", fmt.Sprintf(`{"node_key":%q,"asset_id":%q}`, prevKey, candidate), http.StatusBadRequest)
		}
		for _, assetID := range []string{candidate, *original} {
			request(http.MethodPost, api+"/assets/select", fmt.Sprintf(`{"node_key":%q,"asset_id":%q}`, key, assetID), http.StatusOK)
			p := readProject()
			shot, active, retained, _ := p.ShotMediaSlot(key)
			if *active != assetID || p.Nodes[key].Output != assetID || !slices.Equal(*retained, *history) || !reflect.DeepEqual(p.Shots[0], before.Shots[0]) {
				t.Fatalf("switching %s to %s changed the wrong slot or lost history", key, assetID)
			}
			if kind == "audio" && shot.ActualAudioDuration != *p.Assets[assetID].AudioDurationSec {
				t.Fatal("selected audio duration was not restored")
			}
			if kind == "video" && p.Nodes[key].TaskID != p.Assets[assetID].TaskID {
				t.Fatal("selected video task was not restored")
			}
		}
	}
}
