package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
	"ai-web-free/internal/storage"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func setupWorkLineageTestEnv(t *testing.T, adminToken string) (*gin.Engine, *gorm.DB, *VideoHandler, *AudioHandler, *provider.Registry) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	gdb, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB(:memory:) failed: %v", err)
	}

	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{AdminToken: adminToken}
	reg := provider.NewRegistry()
	chatgptPlugin := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	provider.RegisterDefaultProviders(reg, chatgptPlugin)

	eng := storage.NewMemoryStorageEngine()
	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool:   pool,
		ProxyPool:     proxyPool,
		Registry:      reg,
		Config:        cfg,
		DB:            gdb,
		StorageEngine: eng,
	})

	vh := NewVideoHandler(reg, nil)
	vh.SetStorageEngine(eng)
	ah := NewAudioHandler(pool, cfg)
	ah.SetRegistry(reg)
	return router, gdb, vh, ah, reg
}

func TestWorkLineageEndpointsAuthAndRouting(t *testing.T) {
	router, gdb, _, _, _ := setupWorkLineageTestEnv(t, "secret-admin-token")

	now := time.Now().UTC()
	_ = gdb.Create(&db.DramaProjectRecord{ID: "proj-auth", Title: "鉴权工程", CreatedAt: now, UpdatedAt: now}).Error
	_ = gdb.Create(&db.GalleryWork{
		ID: "img-auth-1", Prompt: "test", Model: "gpt-image-1", Size: "1024x1024",
		URL: "/storage/images/img-auth-1.png", ProjectID: "proj-auth", CreatedAt: now, UpdatedAt: now,
	}).Error

	for _, path := range []string{
		"/admin/api/v1/works/projects",
		"/admin/api/v1/works/projects/proj-auth",
		"/admin/api/v1/works/image/img-auth-1/lineage",
	} {
		// 无令牌应返回 401
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		router.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s without token = %d, want 401", path, w.Code)
		}

		// 携带正确 Admin Token 应返回 200
		w2 := httptest.NewRecorder()
		req2 := httptest.NewRequest(http.MethodGet, path, nil)
		req2.Header.Set("Authorization", "Bearer secret-admin-token")
		router.ServeHTTP(w2, req2)
		if w2.Code != http.StatusOK {
			t.Fatalf("GET %s with token = %d, want 200; body=%s", path, w2.Code, w2.Body.String())
		}
	}
}

func TestLineageWritePathsGalleryVideoAudio(t *testing.T) {
	router, gdb, vh, ah, reg := setupWorkLineageTestEnv(t, "")

	now := time.Now().UTC()
	if err := gdb.Create(&db.DramaProjectRecord{
		ID:        "proj-w1",
		Title:     "云城奇谭",
		CreatedAt: now,
		UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create project failed: %v", err)
	}

	// 1. POST /admin/api/v1/gallery 写入 batch_id & derived_from，并自动回填 project_title
	fakeB64 := base64.StdEncoding.EncodeToString([]byte("fake-png-data"))
	saveBody, _ := json.Marshal(SaveWorkRequest{
		ID:          "img-kf-1",
		Prompt:      "女主角特写分镜",
		Model:       "gpt-image-1",
		Size:        "1024x1792",
		Category:    "storyboard_frame",
		Source:      "image_studio",
		ProjectID:   "proj-w1",
		RoleName:    "苏晚",
		ShotIndex:   2,
		BatchID:     "b_abc12345",
		DerivedFrom: []string{"image:img-char-0", "img:img-char-0"},
		B64JSON:     fakeB64,
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/api/v1/gallery", bytes.NewReader(saveBody))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /gallery failed: %d %s", w.Code, w.Body.String())
	}
	var savedImg db.GalleryWork
	if err := json.Unmarshal(w.Body.Bytes(), &savedImg); err != nil {
		t.Fatalf("unmarshal saved gallery work failed: %v", err)
	}
	if savedImg.BatchID != "b_abc12345" || savedImg.ProjectTitle != "云城奇谭" || !reflect.DeepEqual(savedImg.DerivedFrom, []string{"img:img-char-0"}) {
		t.Fatalf("gallery lineage mismatch: %+v", savedImg)
	}

	// GET /admin/api/v1/gallery?batch_id=b_abc12345
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/gallery?batch_id=b_abc12345", nil)
	router.ServeHTTP(w, req)
	var listResp struct {
		Items []db.GalleryWork `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || listResp.Total != 1 || listResp.Items[0].BatchID != "b_abc12345" {
		t.Fatalf("gallery batch_id filter failed: status=%d body=%s", w.Code, w.Body.String())
	}

	// 2. 写入带血缘的语音历史记录，并验证 GET /admin/api/v1/audio/history?project_id=proj-w1
	audID := ah.RecordAudioHistoryWithMeta(
		"aud-w1", "zh-CN-XiaoxiaoNeural", "晓晓", "edge_tts",
		"别回头，往前跑。", "/v1/audio/files/aud-w1", 1.0, 2.5, []byte("mp3-bytes"),
		AudioLineageMeta{
			ProjectID:   "proj-w1",
			RoleName:    "苏晚",
			ShotIndex:   2,
			Source:      "tts_studio",
			BatchID:     "b_aud_01",
			DerivedFrom: []string{"img:img-kf-1"},
		},
	)
	if audID != "aud-w1" {
		t.Fatalf("expected aud-w1, got %q", audID)
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/admin/api/v1/audio/history?project_id=proj-w1", nil)
	router.ServeHTTP(w, req)
	var audHist struct {
		Records []db.AudioGenerationRecord `json:"records"`
		Total   int                        `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &audHist); err != nil || audHist.Total != 1 {
		t.Fatalf("audio history filter failed: status=%d body=%s", w.Code, w.Body.String())
	}
	if audHist.Records[0].ProjectTitle != "云城奇谭" || audHist.Records[0].RoleName != "苏晚" || audHist.Records[0].ShotIndex != 2 ||
		audHist.Records[0].BatchID != "b_aud_01" || !reflect.DeepEqual(audHist.Records[0].DerivedFrom, []string{"img:img-kf-1"}) {
		t.Fatalf("audio lineage mismatch: %+v", audHist.Records[0])
	}

	// 3. POST /admin/api/v1/videos/generations 不显式传 derived_from，自动根据 image_url & audio_url 反查来源 ID
	vidReqBody, _ := json.Marshal(VideoGenerationRequest{
		Model:     "muse-talk",
		Prompt:    "苏晚说话镜头",
		ImageURL:  savedImg.URL + "?w=480",
		AudioURL:  "/v1/audio/files/aud-w1",
		Duration:  5,
		ProjectID: "proj-w1",
		RoleName:  "苏晚",
		ShotIndex: 2,
		BatchID:   "b_vid_01",
	})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/videos/generations", bytes.NewReader(vidReqBody))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("POST /videos/generations failed: %d %s", w.Code, w.Body.String())
	}
	var vidResp struct {
		TaskID       string   `json:"task_id"`
		ProjectID    string   `json:"project_id"`
		ProjectTitle string   `json:"project_title"`
		RoleName     string   `json:"role_name"`
		ShotIndex    int      `json:"shot_index"`
		Source       string   `json:"source"`
		BatchID      string   `json:"batch_id"`
		DerivedFrom  []string `json:"derived_from"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &vidResp); err != nil {
		t.Fatalf("unmarshal video submit response failed: %v", err)
	}
	wantVidDerived := []string{"img:img-kf-1", "aud:aud-w1"}
	if vidResp.ProjectID != "proj-w1" || vidResp.ProjectTitle != "云城奇谭" ||
		vidResp.RoleName != "苏晚" || vidResp.ShotIndex != 2 ||
		vidResp.Source != "video_studio" || vidResp.BatchID != "b_vid_01" ||
		!reflect.DeepEqual(vidResp.DerivedFrom, wantVidDerived) {
		t.Fatalf("video generation lineage mismatch: %+v", vidResp)
	}

	// 验证落库记录同步包含血缘字段
	var dbVid db.VideoTaskRecord
	if err := gdb.First(&dbVid, "task_id = ?", vidResp.TaskID).Error; err != nil {
		t.Fatalf("query persisted video task failed: %v", err)
	}
	if !reflect.DeepEqual(dbVid.DerivedFrom, wantVidDerived) || dbVid.ProjectID != "proj-w1" || dbVid.BatchID != "b_vid_01" {
		t.Fatalf("persisted video lineage mismatch: %+v", dbVid)
	}

	// 4. 验证 Muse 精修版本自动继承父任务的 project / role / shot / derived_from
	v2 := vh.RegisterConfirmedMuseVideoWithProvenance(MuseConfirmedVideoParams{
		TaskID:       "vid-refine-v2",
		Prompt:       "精修版",
		LocalURL:     "/v1/videos/files/vid-refine-v2",
		ParentTaskID: vidResp.TaskID,
	})
	if v2.ProjectID != "proj-w1" || v2.ProjectTitle != "云城奇谭" || v2.RoleName != "苏晚" || v2.ShotIndex != 2 ||
		!reflect.DeepEqual(v2.DerivedFrom, wantVidDerived) || v2.Revision != 2 {
		t.Fatalf("refined video failed to inherit parent lineage: %+v", v2)
	}

	// 5. 验证 POST /admin/api/v1/audio/speech 透传并持久化血缘字段
	mockLocal := startMockLocalTTSServer(t, nil)
	defer mockLocal.Close()
	if p, ok := reg.Get("local_tts"); ok {
		p.(*provider.LocalTTSProvider).Configure(mockLocal.URL, "", "kokoro")
	}
	ttsBody, _ := json.Marshal(map[string]any{
		"model":        "tts-1",
		"voice":        "zf_xiaoxiao",
		"input":        "通过语音接口透传血缘字段。",
		"project_id":   "proj-w1",
		"role_name":    "苏晚",
		"shot_index":   3,
		"source":       "tts_studio",
		"batch_id":     "b_tts_http",
		"derived_from": []string{"img:img-kf-1"},
	})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/admin/api/v1/audio/speech", bytes.NewReader(ttsBody))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /admin/api/v1/audio/speech failed: %d %s", w.Code, w.Body.String())
	}
	recID := w.Header().Get("X-Audio-Record-Id")
	if recID == "" {
		t.Fatalf("expected X-Audio-Record-Id header")
	}
	var dbAud db.AudioGenerationRecord
	if err := gdb.First(&dbAud, "id = ?", recID).Error; err != nil {
		t.Fatalf("query persisted audio record failed: %v", err)
	}
	if dbAud.ProjectID != "proj-w1" || dbAud.ProjectTitle != "云城奇谭" || dbAud.RoleName != "苏晚" ||
		dbAud.ShotIndex != 3 || dbAud.Source != "tts_studio" || dbAud.BatchID != "b_tts_http" ||
		!reflect.DeepEqual(dbAud.DerivedFrom, []string{"img:img-kf-1"}) {
		t.Fatalf("POST /audio/speech lineage mismatch: %+v", dbAud)
	}
}

func TestWorksProjectsAggregationAndDetail(t *testing.T) {
	router, gdb, _, _, _ := setupWorkLineageTestEnv(t, "")

	t0 := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	_ = gdb.Create(&db.DramaProjectRecord{ID: "proj-a", Title: "霓虹雨夜", CreatedAt: t0, UpdatedAt: t0}).Error
	_ = gdb.Create(&db.DramaProjectRecord{ID: "proj-b", Title: "古宅迷踪", CreatedAt: t0, UpdatedAt: t0}).Error

	// Project A: 角色定妆图 + 场景图 + 镜头#1 分镜图 + 镜头#1 视频精修链 (v1, v2) + 失败视频(应过滤) + 镜头#1 配音 + 未分组图
	imgs := []db.GalleryWork{
		{ID: "a-char", Prompt: "林月定妆照", Model: "gpt-image-1", Category: "character_portrait", Source: "drama_canvas", ProjectID: "proj-a", RoleName: "林月", ShotIndex: 0, URL: "/storage/images/a-char.png", CreatedAt: t0.Add(1 * time.Minute)},
		{ID: "a-scene", Prompt: "天台雨景", Model: "gpt-image-1", Category: "scene_anchor", Source: "drama_canvas", ProjectID: "proj-a", RoleName: "天台", ShotIndex: 0, URL: "/storage/images/a-scene.png", CreatedAt: t0.Add(2 * time.Minute)},
		{ID: "a-s1-kf", Prompt: "镜头1首帧", Model: "gpt-image-1", Category: "storyboard_frame", Source: "drama_canvas", ProjectID: "proj-a", RoleName: "林月", ShotIndex: 1, URL: "/storage/images/a-s1-kf.png", DerivedFrom: []string{"img:a-char", "img:a-scene"}, CreatedAt: t0.Add(3 * time.Minute)},
		{ID: "a-extra", Prompt: "概念海报", Model: "gpt-image-1", Category: "general", Source: "image_studio", ProjectID: "proj-a", URL: "/storage/images/a-extra.png", CreatedAt: t0.Add(15 * time.Minute)},
		// Project B: 较早更新时间
		{ID: "b-img", Prompt: "古宅大门", Model: "flux", Category: "scene_anchor", Source: "image_studio", ProjectID: "proj-b", RoleName: "古宅", URL: "/storage/images/b-img.png", CreatedAt: t0.Add(4 * time.Minute)},
		// 未归属工程
		{ID: "u-img", Prompt: "随手测试图", Model: "flux", Category: "general", Source: "image_studio", URL: "/storage/images/u-img.png", CreatedAt: t0.Add(5 * time.Minute)},
	}
	for _, img := range imgs {
		if err := gdb.Create(&img).Error; err != nil {
			t.Fatalf("seed gallery work %s failed: %v", img.ID, err)
		}
	}

	vids := []db.VideoTaskRecord{
		{ID: "a-v1", TaskID: "a-v1", Provider: "meta_muse", Model: "muse-video", Prompt: "镜头1视频v1", Status: "SUCCEEDED", RootTaskID: "a-v1", Revision: 1, ProjectID: "proj-a", RoleName: "林月", ShotIndex: 1, ImageURL: "/storage/images/a-s1-kf.png", DerivedFrom: []string{"img:a-s1-kf"}, CreatedAt: t0.Add(6 * time.Minute)},
		{ID: "a-v2", TaskID: "a-v2", Provider: "meta_muse", Model: "muse-video", Prompt: "镜头1视频v2精修", Status: "SUCCEEDED", ParentTaskID: "a-v1", RootTaskID: "a-v1", Revision: 2, ProjectID: "proj-a", RoleName: "林月", ShotIndex: 1, ImageURL: "/storage/images/a-s1-kf.png", DerivedFrom: []string{"img:a-s1-kf", "aud:a-aud1"}, CreatedAt: t0.Add(7 * time.Minute)},
		{ID: "a-v-fail", TaskID: "a-v-fail", Provider: "meta_muse", Model: "muse-video", Prompt: "失败尝试", Status: "FAILED", ProjectID: "proj-a", RoleName: "林月", ShotIndex: 1, CreatedAt: t0.Add(20 * time.Minute)},
		{ID: "u-v1", TaskID: "u-v1", Provider: "siliconflow", Model: "THUDM/CogVideoX-5b", Prompt: "独立视频", Status: "SUCCEEDED", ProjectID: "", CreatedAt: t0.Add(8 * time.Minute)},
	}
	for _, v := range vids {
		if err := gdb.Create(&v).Error; err != nil {
			t.Fatalf("seed video %s failed: %v", v.ID, err)
		}
	}

	auds := []db.AudioGenerationRecord{
		{ID: "a-aud1", VoiceID: "zh-CN-XiaoxiaoNeural", VoiceName: "晓晓", Provider: "edge_tts", InputText: "镜头1台词", AudioURL: "/v1/audio/files/a-aud1", Duration: 3.2, ProjectID: "proj-a", RoleName: "林月", ShotIndex: 1, CreatedAt: t0.Add(9 * time.Minute)},
		{ID: "u-aud1", VoiceID: "zh-CN-YunxiNeural", VoiceName: "云希", Provider: "edge_tts", InputText: "旁白测试", AudioURL: "/v1/audio/files/u-aud1", Duration: 2.0, CreatedAt: t0.Add(10 * time.Minute)},
	}
	for _, a := range auds {
		if err := gdb.Create(&a).Error; err != nil {
			t.Fatalf("seed audio %s failed: %v", a.ID, err)
		}
	}

	// 1. GET /admin/api/v1/works/projects
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/works/projects", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /works/projects failed: %d %s", w.Code, w.Body.String())
	}
	var projList struct {
		Projects      []WorkProjectSummary `json:"projects"`
		Unassigned    WorkProjectSummary   `json:"unassigned"`
		TotalProjects int                  `json:"total_projects"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &projList); err != nil {
		t.Fatalf("unmarshal /works/projects failed: %v", err)
	}
	if projList.TotalProjects != 2 || len(projList.Projects) != 2 {
		t.Fatalf("expected 2 projects, got %+v", projList)
	}
	// proj-a 最新（t0+15m），排在 proj-b（t0+4m）前面；失败视频 a-v-fail (t0+20m) 不应计入
	if projList.Projects[0].ProjectID != "proj-a" || projList.Projects[0].ProjectTitle != "霓虹雨夜" {
		t.Fatalf("expected proj-a first, got %+v", projList.Projects[0])
	}
	if projList.Projects[0].ImageCount != 4 || projList.Projects[0].VideoCount != 2 || projList.Projects[0].AudioCount != 1 {
		t.Fatalf("proj-a counts mismatch: %+v", projList.Projects[0])
	}
	if len(projList.Projects[0].CoverURLs) != 3 {
		t.Fatalf("proj-a cover_urls should be capped at 3, got %v", projList.Projects[0].CoverURLs)
	}
	if projList.Projects[1].ProjectID != "proj-b" || projList.Projects[1].ImageCount != 1 {
		t.Fatalf("proj-b mismatch: %+v", projList.Projects[1])
	}
	if projList.Unassigned.ImageCount != 1 || projList.Unassigned.VideoCount != 1 || projList.Unassigned.AudioCount != 1 {
		t.Fatalf("unassigned bucket mismatch: %+v", projList.Unassigned)
	}

	// 2. GET /admin/api/v1/works/projects/proj-a
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/works/projects/proj-a", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /works/projects/proj-a failed: %d %s", w.Code, w.Body.String())
	}
	var detail struct {
		ProjectID    string           `json:"project_id"`
		ProjectTitle string           `json:"project_title"`
		ImageCount   int              `json:"image_count"`
		VideoCount   int              `json:"video_count"`
		AudioCount   int              `json:"audio_count"`
		Rows         []WorkProjectRow `json:"rows"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("unmarshal project detail failed: %v", err)
	}
	if detail.ProjectTitle != "霓虹雨夜" || detail.ImageCount != 4 || detail.VideoCount != 2 || detail.AudioCount != 1 {
		t.Fatalf("detail header mismatch: %+v", detail)
	}
	// 应有 4 行：role:天台, role:林月, shot:1, ungrouped
	if len(detail.Rows) != 4 {
		t.Fatalf("expected 4 rows, got %d: %+v", len(detail.Rows), detail.Rows)
	}
	if detail.Rows[0].RowType != "role" || detail.Rows[1].RowType != "role" || detail.Rows[2].RowType != "shot" || detail.Rows[3].RowType != "ungrouped" {
		t.Fatalf("row ordering mismatch: %+v", detail.Rows)
	}
	shotRow := detail.Rows[2]
	if shotRow.ShotIndex != 1 || len(shotRow.Items) != 3 {
		t.Fatalf("shot #1 should have 3 items (image -> folded video chain -> audio), got %+v", shotRow.Items)
	}
	if shotRow.Items[0].Kind != "image" || shotRow.Items[0].ID != "a-s1-kf" || shotRow.Items[0].ThumbURL != "/storage/images/a-s1-kf.png?w=480" {
		t.Fatalf("shot #1 item[0] mismatch: %+v", shotRow.Items[0])
	}
	if shotRow.Items[1].Kind != "video" || shotRow.Items[1].ID != "a-v2" || shotRow.Items[1].VersionCount != 2 || len(shotRow.Items[1].Versions) != 2 {
		t.Fatalf("shot #1 video chain folding mismatch: %+v", shotRow.Items[1])
	}
	if shotRow.Items[2].Kind != "audio" || shotRow.Items[2].ID != "a-aud1" {
		t.Fatalf("shot #1 item[2] mismatch: %+v", shotRow.Items[2])
	}

	// 3. GET /admin/api/v1/works/projects/__unassigned__ 与 404 不存在工程
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/works/projects/__unassigned__", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET __unassigned__ failed: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/works/projects/non-existent-proj", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown project, got %d", w.Code)
	}
}

func TestSingleWorkLineageEndpoint(t *testing.T) {
	router, gdb, _, _, _ := setupWorkLineageTestEnv(t, "")

	t0 := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	_ = gdb.Create(&db.DramaProjectRecord{ID: "proj-lin", Title: "血缘验证剧", CreatedAt: t0, UpdatedAt: t0}).Error
	_ = gdb.Create(&db.GalleryWork{
		ID: "img-1", Prompt: "角色定妆图", Model: "gpt-image-1", Category: "character_portrait",
		ProjectID: "proj-lin", RoleName: "陈墨", URL: "/storage/images/img-1.png", CreatedAt: t0,
	}).Error
	// 故意制造子串 ID img-10，验证反向查询不会误匹配 img-1
	_ = gdb.Create(&db.GalleryWork{
		ID: "img-10", Prompt: "无关角色", Model: "gpt-image-1", Category: "character_portrait",
		ProjectID: "proj-lin", RoleName: "路人", URL: "/storage/images/img-10.png", CreatedAt: t0.Add(1 * time.Minute),
	}).Error
	// 分镜图使用裸 ID "img-1" 引用上游，验证无前缀兼容
	_ = gdb.Create(&db.GalleryWork{
		ID: "img-shot", Prompt: "分镜图", Model: "gpt-image-1", Category: "storyboard_frame",
		ProjectID: "proj-lin", RoleName: "陈墨", ShotIndex: 1, URL: "/storage/images/img-shot.png",
		DerivedFrom: []string{"img-1"}, CreatedAt: t0.Add(2 * time.Minute),
	}).Error
	_ = gdb.Create(&db.AudioGenerationRecord{
		ID: "aud-1", VoiceID: "zh-CN-YunxiNeural", VoiceName: "云希", Provider: "edge_tts",
		InputText: "行动开始。", AudioURL: "/v1/audio/files/aud-1", ProjectID: "proj-lin",
		RoleName: "陈墨", ShotIndex: 1, CreatedAt: t0.Add(3 * time.Minute),
	}).Error
	_ = gdb.Create(&db.VideoTaskRecord{
		ID: "vid-1", TaskID: "vid-1", Provider: "meta_muse", Model: "muse-talk", Prompt: "分镜视频v1",
		Status: "SUCCEEDED", RootTaskID: "vid-1", Revision: 1, ProjectID: "proj-lin",
		RoleName: "陈墨", ShotIndex: 1, DerivedFrom: []string{"img:img-shot", "aud:aud-1"}, CreatedAt: t0.Add(4 * time.Minute),
	}).Error
	_ = gdb.Create(&db.VideoTaskRecord{
		ID: "vid-2", TaskID: "vid-2", Provider: "meta_muse", Model: "muse-talk", Prompt: "分镜视频v2精修",
		Status: "SUCCEEDED", ParentTaskID: "vid-1", RootTaskID: "vid-1", Revision: 2, ProjectID: "proj-lin",
		RoleName: "陈墨", ShotIndex: 1, CreatedAt: t0.Add(5 * time.Minute),
	}).Error
	// 派生自 img-10 的视频，不应出现在 img-1 的 derivatives 中
	_ = gdb.Create(&db.VideoTaskRecord{
		ID: "vid-other", TaskID: "vid-other", Provider: "siliconflow", Model: "THUDM/CogVideoX-5b", Prompt: "路人视频",
		Status: "SUCCEEDED", ProjectID: "proj-lin", DerivedFrom: []string{"img:img-10"}, CreatedAt: t0.Add(6 * time.Minute),
	}).Error

	type lineagePayload struct {
		Work         WorkNode   `json:"work"`
		ProjectID    string     `json:"project_id"`
		ProjectTitle string     `json:"project_title"`
		RoleName     string     `json:"role_name"`
		ShotIndex    int        `json:"shot_index"`
		Sources      []WorkNode `json:"sources"`
		Derivatives  []WorkNode `json:"derivatives"`
	}

	fetchLineage := func(kind, id string) (int, lineagePayload) {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/works/"+kind+"/"+id+"/lineage", nil))
		var resp lineagePayload
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		return w.Code, resp
	}

	// 非法 kind -> 400；不存在作品 -> 404
	if code, _ := fetchLineage("unknown", "img-1"); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid kind, got %d", code)
	}
	if code, _ := fetchLineage("image", "does-not-exist"); code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing work, got %d", code)
	}

	// img-1: 无上游，下游仅 img-shot（不包含 vid-other）
	code, linImg1 := fetchLineage("image", "img-1")
	if code != http.StatusOK || len(linImg1.Sources) != 0 || len(linImg1.Derivatives) != 1 || linImg1.Derivatives[0].ID != "img-shot" {
		t.Fatalf("img-1 lineage mismatch: code=%d %+v", code, linImg1)
	}

	// img-shot: 上游 img-1（裸 ID 解析），下游 vid-1
	code, linShot := fetchLineage("image", "img-shot")
	if code != http.StatusOK || linShot.ProjectTitle != "血缘验证剧" || linShot.ShotIndex != 1 ||
		len(linShot.Sources) != 1 || linShot.Sources[0].ID != "img-1" ||
		len(linShot.Derivatives) != 1 || linShot.Derivatives[0].ID != "vid-1" {
		t.Fatalf("img-shot lineage mismatch: code=%d %+v", code, linShot)
	}

	// vid-1: 上游 [img-shot, aud-1]，下游 [vid-2]（经 parent_task_id）
	code, linVid1 := fetchLineage("video", "vid-1")
	if code != http.StatusOK || len(linVid1.Sources) != 2 || len(linVid1.Derivatives) != 1 || linVid1.Derivatives[0].ID != "vid-2" {
		t.Fatalf("vid-1 lineage mismatch: code=%d %+v", code, linVid1)
	}

	// vid-2: 上游 [vid-1]（经 parent_task_id），无下游
	code, linVid2 := fetchLineage("video", "vid-2")
	if code != http.StatusOK || len(linVid2.Sources) != 1 || linVid2.Sources[0].ID != "vid-1" || len(linVid2.Derivatives) != 0 {
		t.Fatalf("vid-2 lineage mismatch: code=%d %+v", code, linVid2)
	}

	// aud-1: 下游 [vid-1]
	code, linAud1 := fetchLineage("audio", "aud-1")
	if code != http.StatusOK || len(linAud1.Derivatives) != 1 || linAud1.Derivatives[0].ID != "vid-1" {
		t.Fatalf("aud-1 lineage mismatch: code=%d %+v", code, linAud1)
	}
}
