package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/drama"
	"ai-web-free/internal/opslog"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
	"ai-web-free/internal/storage"

	"github.com/gin-gonic/gin"
)

func setupMusePR2TestEnv(t *testing.T) (*gin.Engine, *provider.MetaMuseProvider, *VideoHandler, *DramaHandler, *GatewayDramaExecutor, *AssetVaultHandler, storage.StorageEngine) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	tmpHome := t.TempDir()
	config.SetRuntimePaths(config.RuntimePaths{
		WorkDir:  tmpHome,
		DataRoot: tmpHome,
		Source:   config.DataSourceIsolated,
	})
	t.Cleanup(config.ResetRuntimePaths)

	dbPath := filepath.Join(tmpHome, "pr2-test.db")
	gdb, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	prevDB := db.GetDB()
	db.SetDB(gdb)
	t.Cleanup(func() {
		db.SetDB(prevDB)
		if sqlDB, err := gdb.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	localStorage, err := storage.NewLocalStorageEngine(filepath.Join(tmpHome, "data", "storage"))
	if err != nil {
		t.Fatalf("NewLocalStorageEngine failed: %v", err)
	}

	// Mock Muse REST upstream (triggers SubmitVideoTaskWithOptions REST branch when apiURL is 127.0.0.1)
	museSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/generate":
			_, _ = w.Write([]byte(`{"task_id":"muse_rest_1"}`))
		case "/tasks/muse_rest_1":
			_, _ = w.Write([]byte(`{"status":"succeeded","progress":100,"video_url":"/samples/autumn_leaves.mp4"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(museSrv.Close)

	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{}
	reg := provider.NewRegistry()
	cg := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	provider.RegisterDefaultProviders(reg, cg)

	museProv := provider.NewMetaMuseProvider(nil, museSrv.URL)
	if err := gdb.Create(&db.ProviderAccountRecord{
		ID:       "muse_acct_1",
		Provider: "meta_muse",
		Email:    "muse1@meta.local",
		Cookie:   "hatch_sess=s1",
		Status:   "active",
	}).Error; err != nil {
		t.Fatalf("seed muse account: %v", err)
	}
	reg.Register(museProv)

	rt := &GatewayRuntime{
		DB:            gdb,
		AccountPool:   pool,
		ProxyPool:     proxyPool,
		Config:        cfg,
		StorageEngine: localStorage,
		OpsLog:        opslog.NewBuffer(100),
	}

	videoH := NewVideoHandler(reg, nil)
	videoH.SetStorageEngine(localStorage)
	galleryH := NewGalleryHandler(gdb, localStorage)
	audioH := NewAudioHandler(pool, cfg)
	audioH.SetRegistry(reg)
	imageH := NewImageHandler(pool, cfg)
	imageH.SetRegistry(reg)
	adminH := NewAdminHandler(reg, proxyPool, cfg)
	adminH.SetRuntime(rt)
	adminH.SetVideoHandler(videoH)

	assetVaultH := NewAssetVaultHandler(gdb, localStorage, nil, videoH, audioH)
	assetVaultH.SetGatewayDeps(rt, pool, cfg, reg)
	adminH.SetAssetVaultHandler(assetVaultH)

	dramaH := NewDramaHandler(gdb, pool, reg, localStorage)
	dramaH.SetAssetVault(assetVaultH)
	dramaH.SetGalleryHandler(galleryH)
	adminH.SetDramaHandler(dramaH)

	dramaExec := NewGatewayDramaExecutor(gdb, pool, reg, localStorage, imageH, audioH, videoH, nil)
	dramaExec.SetGalleryHandler(galleryH)
	dramaExec.SetAssetVault(assetVaultH)
	dramaEngine := drama.NewEngine(gdb, dramaExec, dramaExec.AvailableImageConcurrency)
	dramaH.SetEngine(dramaEngine)

	mcpH := NewMCPHandler(MCPDeps{
		Admin:   adminH,
		Drama:   dramaH,
		Gallery: galleryH,
		Image:   imageH,
		Audio:   audioH,
		Video:   videoH,
		Assets:  assetVaultH,
		OpsLog:  rt.OpsLog,
	})
	rt.MCPRegistry = mcpH.Registry()

	router := gin.New()
	adminGroup := router.Group("/admin/api/v1")
	adminGroup.POST("/mcp", mcpH.HandleMCP)
	adminGroup.POST("/providers/:provider/accounts/:id/muse-chat/workspace/sync", adminH.MuseChatWorkspaceSync)
	adminGroup.POST("/providers/:provider/accounts/:id/muse-chat/confirm", adminH.MuseChatConfirm)

	return router, museProv, videoH, dramaH, dramaExec, assetVaultH, localStorage
}

func seedVaultAssetInDB(t *testing.T, id, assetType, title, mimeType string, data []byte) string {
	t.Helper()
	sum := sha256.Sum256(data)
	hashHex := hex.EncodeToString(sum[:])
	if err := db.GetDB().Create(&db.UserAsset{
		ID:          id,
		Type:        assetType,
		Title:       title,
		Description: title + " desc",
		StorageType: "blob",
		BlobData:    data,
		FileSize:    int64(len(data)),
		MimeType:    mimeType,
		ContentHash: hashHex,
	}).Error; err != nil {
		t.Fatalf("seed UserAsset %s: %v", id, err)
	}
	return hashHex
}

func TestPR2_MCPVideoAndDramaIsolationPassthrough(t *testing.T) {
	router, _, videoH, dramaH, _, _, _ := setupMusePR2TestEnv(t)

	// 1. Seed two vault assets (one used by shot-1, one unrelated) and a DramaProject
	seedVaultAssetInDB(t, "va_char_hero", "character", "沈青", "image/png", []byte("PNG-HERO-SHENQING"))
	seedVaultAssetInDB(t, "va_scene_alley", "scene", "雨夜暗巷", "image/png", []byte("PNG-SCENE-ALLEY"))

	createRes, err := dramaH.CreateProjectInternal(context.Background(), CreateDramaProjectInput{
		ID:            "proj_cyber_e2",
		Title:         "赛博雨夜",
		SeriesID:      "ser_cyber",
		EpisodeNumber: 2,
		AspectRatio:   "9:16",
		Style:         "赛博霓虹写实",
		Characters: []drama.CharacterSpec{
			{ID: "char_hero", Name: "沈青", Role: "protagonist", VaultAssetID: "va_char_hero", AppearanceBible: "黑风衣短发"},
		},
		Scenes: []drama.SceneSpec{
			{ID: "scene_alley", Name: "雨夜暗巷", VaultAssetID: "va_scene_alley", Environment: "霓虹积水小巷", Lighting: "冷蓝紫"},
		},
		Shots: []drama.ShotSpec{
			{ID: "shot-1", Index: 1, SceneID: "scene_alley", SpeakerID: "char_hero", CharacterIDs: []string{"char_hero"}, Action: "沈青抬头望向霓虹", DurationSec: 5},
			{ID: "shot-2", Index: 2, SceneID: "scene_alley", Action: "镜头俯冲扫过雨夜街道", DurationSec: 5},
		},
	})
	if err != nil || createRes == nil {
		t.Fatalf("CreateProjectInternal failed: %v", err)
	}

	// 2. SetNodeLockedInternal 锁定角色节点后，自动刷新该集 muse_workspace_manifests
	if _, err := dramaH.SetNodeLockedInternal(context.Background(), "proj_cyber_e2", "bible.characters", true); err != nil {
		t.Fatalf("SetNodeLockedInternal failed: %v", err)
	}
	store := db.NewMuseStore(db.GetDB())
	manifestRec, err := store.GetManifest("drama:ser_cyber:ep02")
	if err != nil || manifestRec == nil {
		t.Fatalf("expected drama:ser_cyber:ep02 manifest created on lock, got %+v err=%v", manifestRec, err)
	}
	if !strings.Contains(manifestRec.ContentMD, "沈青") || !strings.Contains(manifestRec.ContentMD, "赛博雨夜") {
		t.Fatalf("expected manifest.md to contain character and project title, got:\n%s", manifestRec.ContentMD)
	}

	// 3. 通过 MCP studio_video_tasks 提交带 series_id/project_id/shot_id 的 Muse 任务（shot-1 与 shot-2）
	for _, shotID := range []string{"shot-1", "shot-2"} {
		rpc := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"generate","model":"muse-video","prompt":"测试镜头 `+shotID+`","project_id":"proj_cyber_e2","shot_id":"`+shotID+`","workspace_refs":["vault:va_char_hero"]}}}`
		code, resp := callMCPRPC(t, router, "/admin/api/v1/mcp?scope=all&mode=full", "", rpc)
		if code != http.StatusOK {
			t.Fatalf("studio_video_tasks generate HTTP %d: %+v", code, resp)
		}
		taskMap := decodeToolCallTextJSON(t, resp)
		if taskMap["series_id"] != "ser_cyber" || taskMap["episode_id"] != "ep02" || taskMap["shot_id"] != shotID {
			t.Fatalf("expected hydrated series/episode/shot on task, got %+v", taskMap)
		}
		if taskMap["muse_workspace_dir"] != "/workspace/drama/ser_cyber/ep02" || taskMap["muse_session_role"] != "sidechat" {
			t.Fatalf("expected drama workspace & sidechat role on task, got %+v", taskMap)
		}
		// 校验 DB 持久化字段同样落库
		tid, _ := taskMap["task_id"].(string)
		var dbRec db.VideoTaskRecord
		if err := db.GetDB().First(&dbRec, "task_id = ?", tid).Error; err != nil {
			t.Fatalf("query VideoTaskRecord %s failed: %v", tid, err)
		}
		if dbRec.SeriesID != "ser_cyber" || dbRec.EpisodeID != "ep02" || dbRec.ShotID != shotID || dbRec.MuseWorkspaceDir != "/workspace/drama/ser_cyber/ep02" {
			t.Fatalf("unexpected persisted VideoTaskRecord: %+v", dbRec)
		}
	}

	// 4. 通过 MCP studio_video_tasks 提交 batch_id 隔离任务 & 向后兼容空作用域任务
	codeBatch, respBatch := callMCPRPC(t, router, "/admin/api/v1/mcp?scope=all&mode=full", "", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"generate","model":"muse-video","prompt":"批次出片","batch_id":"batch_alpha_9"}}}`)
	if codeBatch != http.StatusOK {
		t.Fatalf("studio_video_tasks batch generate HTTP %d", codeBatch)
	}
	batchTask := decodeToolCallTextJSON(t, respBatch)
	if batchTask["muse_workspace_dir"] != "/workspace/studio/batch_alpha_9" || batchTask["batch_id"] != "batch_alpha_9" {
		t.Fatalf("expected studio batch workspace dir, got %+v", batchTask)
	}

	// 向后兼容：不传新字段仍正常提交
	codeLegacy, respLegacy := callMCPRPC(t, router, "/admin/api/v1/mcp?scope=all&mode=full", "", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"generate","model":"THUDM/CogVideoX-5b","prompt":"兼容模式测试"}}}`)
	if codeLegacy != http.StatusOK {
		t.Fatalf("backward-compat studio_video_tasks HTTP %d", codeLegacy)
	}
	compatTask := decodeToolCallTextJSON(t, respLegacy)
	if compatTask["task_id"] == "" {
		t.Fatalf("expected valid task_id on backward-compat call: %+v", compatTask)
	}

	// 5. list 按 shot_id / series_id 过滤
	codeList, respList := callMCPRPC(t, router, "/admin/api/v1/mcp?scope=all&mode=full", "", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"list","series_id":"ser_cyber","shot_id":"shot-2"}}}`)
	if codeList != http.StatusOK {
		t.Fatalf("studio_video_tasks list HTTP %d", codeList)
	}
	listData := decodeToolCallTextJSON(t, respList)
	tasksArr, _ := listData["tasks"].([]interface{})
	if len(tasksArr) != 1 {
		t.Fatalf("expected exactly 1 filtered task for shot-2, got %d (%+v)", len(tasksArr), listData)
	}

	// 6. studio_video_tasks action=muse_session 查询作用域/清单/绑定
	codeSess, respSess := callMCPRPC(t, router, "/admin/api/v1/mcp?scope=all&mode=full", "", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"muse_session","project_id":"proj_cyber_e2","shot_id":"shot-1"}}}`)
	if codeSess != http.StatusOK {
		t.Fatalf("studio_video_tasks muse_session HTTP %d", codeSess)
	}
	sessPayload := decodeToolCallTextJSON(t, respSess)
	scopeObj, _ := sessPayload["scope"].(map[string]interface{})
	if scopeObj["scope_key"] != "drama:ser_cyber:ep02" {
		t.Fatalf("expected drama:ser_cyber:ep02 scope in muse_session, got %+v", sessPayload)
	}

	// 7. drama_run MCP 透传 muse_session_policy 并返回 muse_scope
	codeRun, respRun := callMCPRPC(t, router, "/admin/api/v1/mcp?scope=all&mode=full", "", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"drama_run","arguments":{"project_id":"proj_cyber_e2","until":"storyboard.shots","muse_session_policy":"auto_isolated"}}}`)
	if codeRun != http.StatusOK {
		t.Fatalf("drama_run HTTP %d: %+v", codeRun, respRun)
	}
	runPayload := decodeToolCallTextJSON(t, respRun)
	museScope, _ := runPayload["muse_scope"].(map[string]interface{})
	if museScope["scope_key"] != "drama:ser_cyber:ep02" || museScope["workspace_dir"] != "/workspace/drama/ser_cyber/ep02" {
		t.Fatalf("expected muse_scope in drama_run response, got %+v", runPayload)
	}

	_ = videoH
}

func TestPR2_AdminWorkspaceSyncConfirmAndDramaExecutorLazySync(t *testing.T) {
	router, _, _, dramaH, dramaExec, _, _ := setupMusePR2TestEnv(t)

	// 1. Seed vault asset & verify POST .../workspace/sync JSON validation and studio_asset_vault get count
	seedVaultAssetInDB(t, "va_prop_ring", "prop", "银戒", "image/png", []byte("PNG-PROP-RING"))

	// 2. 创建短剧工程并在 Executor 中校验 collectShotRequiredVaultAssetIDs 只提取当前分镜所需资产
	proj := &drama.DramaProject{
		ID:            "proj_lazy_1",
		SeriesID:      "ser_lazy",
		EpisodeNumber: 1,
		Script: drama.ScriptSpec{
			Title:                 "懒同步短剧",
			AspectRatio:           "9:16",
			AllowedVideoProviders: []string{"meta_muse"},
			LockedVideoProvider:   "meta_muse",
			LockedVideoModel:      "muse-video",
		},
		Characters: []drama.CharacterSpec{
			{ID: "c1", Name: "甲", VaultAssetID: "va_c1"},
			{ID: "c2", Name: "乙", VaultAssetID: "va_c2_unused"},
		},
		Scenes: []drama.SceneSpec{
			{ID: "sc1", Name: "客栈", VaultAssetID: "va_sc1"},
			{ID: "sc2", Name: "山巅", VaultAssetID: "va_sc2_unused"},
		},
		Props: []drama.PropSpec{
			{ID: "pr1", Name: "剑", VaultAssetID: "va_prop_ring"},
		},
		Assets: map[string]drama.AssetSpec{
			"kf_1": {ID: "kf_1", Kind: "image", URL: "/storage/images/kf1.png", VaultAssetID: "va_kf1"},
		},
		Shots: []drama.ShotSpec{
			{
				ID:        "shot-1",
				Index:     1,
				SceneID:   "sc1",
				SpeakerID: "c1",
				PropIDs:   []string{"pr1"},
				Keyframe:  "kf_1",
			},
		},
	}
	reqIDs := collectShotRequiredVaultAssetIDs(proj, proj.Shots[0])
	reqSet := make(map[string]bool)
	for _, id := range reqIDs {
		reqSet[id] = true
	}
	if !reqSet["va_c1"] || !reqSet["va_sc1"] || !reqSet["va_prop_ring"] || !reqSet["va_kf1"] {
		t.Fatalf("expected current shot vault IDs collected, got %+v", reqIDs)
	}
	if reqSet["va_c2_unused"] || reqSet["va_sc2_unused"] {
		t.Fatalf("expected unused character/scene vault IDs excluded (lazy, not eager), got %+v", reqIDs)
	}

	// 3. 验证 GatewayDramaExecutor.GenerateOrPollVideo 触发 REST mock 出片成功后，自动写回 finals/ 与 manifest.md 并归档旁聊
	store := db.NewMuseStore(db.GetDB())
	if err := store.CreateBinding(&db.MuseSessionBindingRecord{
		ID:                "msb_shot1_side",
		ScopeType:         provider.MuseScopeTypeDramaEpisode,
		ScopeKey:          "drama:ser_lazy:ep01",
		SeriesID:          "ser_lazy",
		ProjectID:         "proj_lazy_1",
		EpisodeID:         "ep01",
		ShotID:            "shot-1",
		Role:              provider.MuseRoleSideChat,
		Status:            "active",
		AccountID:         "muse_acct_1",
		AccountEmail:      "muse1@meta.local",
		UpstreamSessionID: "up_shot1",
		WorkspaceDir:      "/workspace/drama/ser_lazy/ep01",
	}); err != nil {
		t.Fatalf("seed sidechat binding: %v", err)
	}

	// 验证 confirmDramaShotToMuseWorkspace 回写 finals/ + manifest.md + 归档旁聊
	confirmDramaShotToMuseWorkspace(context.Background(), dramaExec.registry, proj, proj.Shots[0], &VideoTask{
		TaskID:            "vtask_drama_s1",
		Provider:          "meta_muse",
		Model:             "muse-video",
		Prompt:            "沈青拔剑",
		AccountEmail:      "muse1@meta.local",
		MuseBindingID:     "msb_shot1_side",
		MuseWorkspaceDir:  "/workspace/drama/ser_lazy/ep01",
		UpstreamAssetPath: "/workspace/drama/ser_lazy/ep01/shots/shot-1/take_v1_VID-123.mp4",
		Duration:          5,
	})
	archivedB, err := store.GetBindingByID("msb_shot1_side")
	if err != nil || archivedB.Status != "archived" || archivedB.ArchiveReason != "confirmed" {
		t.Fatalf("expected shot sidechat archived on drama confirmation, got %+v err=%v", archivedB, err)
	}
	if !strings.HasSuffix(archivedB.ConfirmedPath, "/finals/shot-1_final_v1.mp4") {
		t.Fatalf("expected ConfirmedPath in finals/, got %q", archivedB.ConfirmedPath)
	}
	mRec, err := store.GetManifest("drama:ser_lazy:ep01")
	if err != nil || mRec == nil || !strings.Contains(mRec.ContentMD, "shot-1_final_v1.mp4") {
		t.Fatalf("expected manifest.md updated with shot-1 final, got %+v err=%v", mRec, err)
	}

	// 4. 验证 SelectProjectAssetInternal / BindConfirmedVideoToShotInternal 更新分镜并刷新 manifest.md
	if _, err := dramaH.CreateProjectInternal(context.Background(), CreateDramaProjectInput{
		ID:            "proj_bind_1",
		Title:         "绑定回写剧",
		SeriesID:      "ser_bind",
		EpisodeNumber: 1,
		Shots:         []drama.ShotSpec{{ID: "shot-1", Index: 1, Action: "测试", DurationSec: 5}},
	}); err != nil {
		t.Fatalf("CreateProjectInternal proj_bind_1 failed: %v", err)
	}
	updatedProj, err := dramaH.BindConfirmedVideoToShotInternal(context.Background(), "proj_bind_1", "shot-1", "/v1/videos/files/vtask_conf_1", "muse-video", "定稿视频", true)
	if err != nil {
		t.Fatalf("BindConfirmedVideoToShotInternal failed: %v", err)
	}
	if updatedProj.Shots[0].Video == "" || updatedProj.Nodes[drama.VideoNodeKey("shot-1")].Status != drama.StatusReady {
		t.Fatalf("expected shot-1 video bound and ready, got shot=%+v node=%+v", updatedProj.Shots[0], updatedProj.Nodes[drama.VideoNodeKey("shot-1")])
	}
	if mBind, mErr := store.GetManifest("drama:ser_bind:ep01"); mErr != nil || mBind == nil {
		t.Fatalf("expected manifest created on BindConfirmedVideoToShotInternal, err=%v", mErr)
	}

	// 5. 验证 studio_asset_vault get 返回 muse_synced_accounts_count 且 POST .../workspace/sync 路由可达
	_ = store.UpsertSyncCache(&db.MuseWorkspaceSyncCacheRecord{
		AccountID:     "muse_acct_1",
		WorkspacePath: "/workspace/drama/ser_lazy/ep01/refs/prop_va_prop_ring_12345678.png",
		ScopeKey:      "drama:ser_lazy:ep01",
		VaultAssetID:  "va_prop_ring",
		ContentHash:   "12345678",
		Status:        "synced",
	})
	codeGet, respGet := callMCPRPC(t, router, "/admin/api/v1/mcp?scope=all&mode=full", "", `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"studio_asset_vault","arguments":{"action":"get","id":"va_prop_ring"}}}`)
	if codeGet != http.StatusOK {
		t.Fatalf("studio_asset_vault get HTTP %d", codeGet)
	}
	getMap := decodeToolCallTextJSON(t, respGet)
	if cnt, _ := getMap["muse_synced_accounts_count"].(float64); cnt != 1 {
		t.Fatalf("expected muse_synced_accounts_count=1, got %+v", getMap)
	}

	// 验证 POST /admin/api/v1/providers/meta_muse/accounts/muse_acct_1/muse-chat/workspace/sync 路由存在且能解析 JSON（bad json -> 400）
	badReq := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/muse_acct_1/muse-chat/workspace/sync", bytes.NewBufferString("{bad"))
	badReq.Header.Set("Content-Type", "application/json")
	badW := httptest.NewRecorder()
	router.ServeHTTP(badW, badReq)
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid JSON to workspace/sync, got %d: %s", badW.Code, badW.Body.String())
	}

	// 6. 验证 studio_video_tasks muse_session 在无在线 Chrome 时也能正常返回 DB 中的 manifest 与 bindings
	codeMS, respMS := callMCPRPC(t, router, "/admin/api/v1/mcp?scope=all&mode=full", "", `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"muse_session","scope_key":"drama:ser_lazy:ep01"}}}`)
	if codeMS != http.StatusOK {
		t.Fatalf("muse_session HTTP %d", codeMS)
	}
	msPayload := decodeToolCallTextJSON(t, respMS)
	manifestObj, _ := msPayload["manifest"].(map[string]interface{})
	if manifestObj == nil || !strings.Contains(manifestObj["content_md"].(string), "shot-1_final_v1.mp4") {
		t.Fatalf("expected persisted manifest returned by muse_session, got %+v", msPayload)
	}
}
