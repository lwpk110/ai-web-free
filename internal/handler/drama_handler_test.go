package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/db"
	"ai-web-free/internal/drama"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/storage"

	"github.com/gin-gonic/gin"
)

func TestDramaHandlerCapabilitiesProjectsAndCache(t *testing.T) {
	gin.SetMode(gin.TestMode)

	gdb, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	mem := storage.NewMemoryStorageEngine()
	reg := provider.NewRegistry()
	reg.Register(provider.NewDashScopeProvider([]string{"sk-ds-1"}, "https://dashscope.aliyuncs.com/api/v1"))
	reg.Register(provider.NewEdgeTTSProvider())

	pool := accounts.NewPool([]*accounts.Account{
		{ID: "cgpt-1", Email: "drama@example.com", Token: "tok-1", Status: accounts.StatusActive},
	})

	dh := NewDramaHandler(gdb, pool, reg, mem)
	gh := NewGalleryHandler(gdb, mem)

	r := gin.New()
	r.GET("/admin/api/v1/drama/capabilities", dh.Capabilities)
	r.GET("/admin/api/v1/drama/projects", dh.ListProjects)
	r.POST("/admin/api/v1/drama/projects", dh.SaveProject)
	r.GET("/admin/api/v1/drama/projects/:id", dh.GetProject)
	r.PUT("/admin/api/v1/drama/projects/:id", dh.SaveProject)
	r.DELETE("/admin/api/v1/drama/projects/:id", dh.DeleteProject)
	r.POST("/admin/api/v1/drama/media/cache", dh.CacheMedia)
	r.GET("/storage/images/:filename", gh.ServeStaticImage)
	r.GET("/storage/audio/:filename", dh.ServeCachedAudio)

	// 1. Capabilities check reflects active ChatGPT + DashScope + zero-config TTS.
	capReq := httptest.NewRequest(http.MethodGet, "/admin/api/v1/drama/capabilities", nil)
	capResp := httptest.NewRecorder()
	r.ServeHTTP(capResp, capReq)
	if capResp.Code != http.StatusOK {
		t.Fatalf("capabilities failed: %d %s", capResp.Code, capResp.Body.String())
	}
	var capPayload map[string]map[string]interface{}
	if err := json.Unmarshal(capResp.Body.Bytes(), &capPayload); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if capPayload["llm"]["available"] != true || capPayload["video"]["available"] != true || capPayload["tts"]["available"] != true {
		t.Fatalf("unexpected capabilities flags: %+v", capPayload)
	}

	// 2. Project Save / Get / List / Delete round-trip.
	saveBody := `{"id":"proj-canvas-1","title":"霓虹雨夜","genre":"悬疑","aspect_ratio":"9:16","graph_json":"{\"nodes\":[]}","shot_count":3}`
	saveReq := httptest.NewRequest(http.MethodPost, "/admin/api/v1/drama/projects", bytes.NewBufferString(saveBody))
	saveReq.Header.Set("Content-Type", "application/json")
	saveResp := httptest.NewRecorder()
	r.ServeHTTP(saveResp, saveReq)
	if saveResp.Code != http.StatusOK {
		t.Fatalf("save project failed: %d %s", saveResp.Code, saveResp.Body.String())
	}

	getReq := httptest.NewRequest(http.MethodGet, "/admin/api/v1/drama/projects/proj-canvas-1", nil)
	getResp := httptest.NewRecorder()
	r.ServeHTTP(getResp, getReq)
	if getResp.Code != http.StatusOK || !bytes.Contains(getResp.Body.Bytes(), []byte("霓虹雨夜")) {
		t.Fatalf("get project failed: %d %s", getResp.Code, getResp.Body.String())
	}

	listReq := httptest.NewRequest(http.MethodGet, "/admin/api/v1/drama/projects", nil)
	listResp := httptest.NewRecorder()
	r.ServeHTTP(listResp, listReq)
	if listResp.Code != http.StatusOK || !bytes.Contains(listResp.Body.Bytes(), []byte("proj-canvas-1")) {
		t.Fatalf("list projects failed: %d %s", listResp.Code, listResp.Body.String())
	}

	// 3. CacheMedia with base64 data URL -> serves cleanly via /storage/audio/:filename & /storage/images/:filename.
	rawAudio := []byte("ID3-TEST-MP3")
	audioDataURL := "data:audio/mpeg;base64," + base64.StdEncoding.EncodeToString(rawAudio)
	cacheAudioReq := httptest.NewRequest(http.MethodPost, "/admin/api/v1/drama/media/cache", bytes.NewBufferString(`{"data_url":"`+audioDataURL+`","category":"audio","id":"bgm-1"}`))
	cacheAudioReq.Header.Set("Content-Type", "application/json")
	cacheAudioResp := httptest.NewRecorder()
	r.ServeHTTP(cacheAudioResp, cacheAudioReq)
	if cacheAudioResp.Code != http.StatusOK {
		t.Fatalf("cache audio failed: %d %s", cacheAudioResp.Code, cacheAudioResp.Body.String())
	}
	var cachedOut struct {
		LocalURL string `json:"local_url"`
	}
	_ = json.Unmarshal(cacheAudioResp.Body.Bytes(), &cachedOut)
	if cachedOut.LocalURL != "/storage/audio/bgm-1.mp3" {
		t.Fatalf("unexpected cached audio url: %s", cachedOut.LocalURL)
	}

	audioFetchReq := httptest.NewRequest(http.MethodGet, cachedOut.LocalURL, nil)
	audioFetchResp := httptest.NewRecorder()
	r.ServeHTTP(audioFetchResp, audioFetchReq)
	if audioFetchResp.Code != http.StatusOK || !bytes.Equal(audioFetchResp.Body.Bytes(), rawAudio) {
		t.Fatalf("serve cached audio failed: %d len=%d", audioFetchResp.Code, audioFetchResp.Body.Len())
	}

	// Also test Delete project.
	delReq := httptest.NewRequest(http.MethodDelete, "/admin/api/v1/drama/projects/proj-canvas-1", nil)
	delResp := httptest.NewRecorder()
	r.ServeHTTP(delResp, delReq)
	if delResp.Code != http.StatusOK {
		t.Fatalf("delete project failed: %d", delResp.Code)
	}
}

func TestDramaProjectAssetSelectPruneAndSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)

	gdb, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	mem := storage.NewMemoryStorageEngine()
	reg := provider.NewRegistry()
	dh := NewDramaHandler(gdb, nil, reg, mem)
	eng := drama.NewEngine(gdb, nil, nil)
	dh.SetEngine(eng)

	ctx := context.Background()
	_, _, err = mem.SaveInCategory(ctx, "audio", "aud_old_unused", []byte("OLD-MP3"), "audio/mpeg")
	if err != nil {
		t.Fatalf("save unused audio: %v", err)
	}
	_, _, err = mem.SaveInCategory(ctx, "audio", "aud_active", []byte("NEW-MP3"), "audio/mpeg")
	if err != nil {
		t.Fatalf("save active audio: %v", err)
	}
	_, _, err = mem.SaveInCategory(ctx, "images", "img_shared", []byte("PNG-DATA"), "image/png")
	if err != nil {
		t.Fatalf("save shared image: %v", err)
	}

	// Simulate cross-table reference in GalleryWork so deep prune preserves shared file.
	if err := gdb.Create(&db.GalleryWork{
		ID:     "gw-shared-1",
		Prompt: "shared portrait",
		Model:  "gpt-image-1",
		Size:   "1024x1024",
		URL:    "/storage/images/img_shared.png",
	}).Error; err != nil {
		t.Fatalf("create gallery work: %v", err)
	}

	proj := &drama.DramaProject{
		ID:            "proj-assets-1",
		SchemaVersion: 1,
		Revision:      1,
		Script: drama.ScriptSpec{
			Title:         "资产测试工程",
			Genre:         "悬疑",
			AspectRatio:   "9:16",
			Style:         "电影感",
			RoutingPolicy: "free_first",
		},
		Characters: []drama.CharacterSpec{
			{ID: "c1", Name: "林默", Role: "主角", Portrait: "a_char_cur"},
		},
		Shots: []drama.ShotSpec{
			{ID: "sh1", Index: 1, SpeakerID: "c1", Dialogue: "你好", Audio: "a_aud_cur"},
		},
		Assets: map[string]drama.AssetSpec{
			"a_char_cur":   {ID: "a_char_cur", Kind: "image", URL: "/storage/images/char_cur.png"},
			"a_char_old":   {ID: "a_char_old", Kind: "image", URL: "/storage/images/img_shared.png"},
			"a_aud_cur":    {ID: "a_aud_cur", Kind: "audio", URL: "/storage/audio/aud_active.mp3"},
			"a_aud_alt":    {ID: "a_aud_alt", Kind: "audio", URL: "/storage/audio/aud_old_unused.mp3"},
		},
		Nodes: map[string]*drama.NodeState{
			drama.PortraitNodeKey("c1"): {Status: drama.StatusReady, Output: "a_char_cur"},
			drama.TTSNodeKey("sh1"):     {Status: drama.StatusReady, Output: "a_aud_cur"},
			drama.TimelineNodeKey():     {Status: drama.StatusReady},
		},
		Timeline: drama.TimelineSpec{
			DurationSec: 3.0,
			Tracks:      []drama.TimelineTrackItem{{ShotID: "sh1", Index: 1, DurationSec: 3.0}},
		},
	}
	projBytes, _ := json.Marshal(proj)
	if err := gdb.Create(&db.DramaProjectRecord{
		ID:            "proj-assets-1",
		Title:         proj.Script.Title,
		SchemaVersion: 1,
		Revision:      1,
		ProjectJSON:   string(projBytes),
		ShotCount:     1,
	}).Error; err != nil {
		t.Fatalf("create project: %v", err)
	}

	r := gin.New()
	r.GET("/admin/api/v1/drama/projects", dh.ListProjects)
	r.POST("/admin/api/v1/drama/projects/:id/assets/select", dh.SelectProjectAsset)
	r.POST("/admin/api/v1/drama/projects/:id/assets/prune", dh.PruneProjectAssets)

	// 1. ListProjects includes summary counts.
	listW := httptest.NewRecorder()
	r.ServeHTTP(listW, httptest.NewRequest(http.MethodGet, "/admin/api/v1/drama/projects", nil))
	if listW.Code != http.StatusOK {
		t.Fatalf("list projects: %d %s", listW.Code, listW.Body.String())
	}
	var listResp struct {
		Data []dramaProjectListItem `json:"data"`
	}
	if err := json.Unmarshal(listW.Body.Bytes(), &listResp); err != nil || len(listResp.Data) != 1 {
		t.Fatalf("decode list: err=%v body=%s", err, listW.Body.String())
	}
	if listResp.Data[0].AssetCount != 4 || listResp.Data[0].UnusedAssetCount != 2 || !listResp.Data[0].HasTimeline {
		t.Fatalf("unexpected project summary item: %+v", listResp.Data[0])
	}

	// 2. SelectProjectAsset switches sh1 audio to a_aud_alt and marks timeline stale.
	selReq := httptest.NewRequest(http.MethodPost, "/admin/api/v1/drama/projects/proj-assets-1/assets/select",
		bytes.NewBufferString(`{"node_key":"tts.line:sh1","asset_id":"a_aud_alt"}`))
	selReq.Header.Set("Content-Type", "application/json")
	selW := httptest.NewRecorder()
	r.ServeHTTP(selW, selReq)
	if selW.Code != http.StatusOK {
		t.Fatalf("select asset failed: %d %s", selW.Code, selW.Body.String())
	}
	var selOut struct {
		Project drama.DramaProject `json:"project"`
	}
	_ = json.Unmarshal(selW.Body.Bytes(), &selOut)
	if selOut.Project.Shots[0].Audio != "a_aud_alt" || selOut.Project.Nodes[drama.TimelineNodeKey()].Status != drama.StatusStale {
		t.Fatalf("expected shot audio switched and timeline stale, got shot=%+v tl=%+v",
			selOut.Project.Shots[0], selOut.Project.Nodes[drama.TimelineNodeKey()])
	}

	// 3. PruneProjectAssets with delete_storage_files=true deletes unreferenced aud_active.mp3,
	//    but skips img_shared.png because GalleryWork references it.
	pruneReq := httptest.NewRequest(http.MethodPost, "/admin/api/v1/drama/projects/proj-assets-1/assets/prune",
		bytes.NewBufferString(`{"delete_storage_files":true}`))
	pruneReq.Header.Set("Content-Type", "application/json")
	pruneW := httptest.NewRecorder()
	r.ServeHTTP(pruneW, pruneReq)
	if pruneW.Code != http.StatusOK {
		t.Fatalf("prune failed: %d %s", pruneW.Code, pruneW.Body.String())
	}
	var pruneOut struct {
		RemovedAssets          int      `json:"removed_assets"`
		DeletedFiles           []string `json:"deleted_files"`
		SkippedReferencedFiles []string `json:"skipped_referenced_files"`
	}
	_ = json.Unmarshal(pruneW.Body.Bytes(), &pruneOut)
	if pruneOut.RemovedAssets != 2 {
		t.Fatalf("expected 2 removed assets, got %+v", pruneOut)
	}
	if len(pruneOut.DeletedFiles) != 1 || pruneOut.DeletedFiles[0] != "/storage/audio/aud_active.mp3" {
		t.Fatalf("expected aud_active.mp3 deleted, got %+v", pruneOut)
	}
	if len(pruneOut.SkippedReferencedFiles) != 1 || pruneOut.SkippedReferencedFiles[0] != "/storage/images/img_shared.png" {
		t.Fatalf("expected img_shared.png skipped due to GalleryWork ref, got %+v", pruneOut)
	}
	if mem.Exists(ctx, "audio/aud_active.mp3") {
		t.Fatalf("expected audio/aud_active.mp3 removed from storage")
	}
	if !mem.Exists(ctx, "images/img_shared.png") {
		t.Fatalf("expected images/img_shared.png preserved in storage")
	}
}
