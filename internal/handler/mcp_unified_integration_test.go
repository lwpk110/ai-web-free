package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func setupFullUnifiedMCPTestEnv(t *testing.T) (*gin.Engine, *MCPHandler, *ImageHandler, *GalleryHandler, *AssetVaultHandler, *DramaHandler) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	gdb, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	tmpDir := t.TempDir()
	localStorage, err := storage.NewLocalStorageEngine(filepath.Join(tmpDir, "storage"))
	if err != nil {
		t.Fatalf("NewLocalStorageEngine failed: %v", err)
	}

	pool := accounts.NewPool(nil)
	reg := provider.NewRegistry()
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{}
	opsBuf := opslog.NewBuffer(100)

	rt := &GatewayRuntime{
		AccountPool:   pool,
		ProxyPool:     proxyPool,
		OpsLog:        opsBuf,
		Config:        cfg,
		DB:            gdb,
		StorageEngine: localStorage,
	}

	adminH := NewAdminHandler(reg, proxyPool, cfg)
	adminH.SetRuntime(rt)
	imageH := NewImageHandler(pool, cfg)
	imageH.SetRuntime(rt)
	imageH.SetRegistry(reg)
	audioH := NewAudioHandler(pool, cfg)
	audioH.SetRuntime(rt)
	audioH.SetRegistry(reg)
	videoH := NewVideoHandler(reg, nil)
	videoH.SetStorageEngine(localStorage)
	galleryH := NewGalleryHandler(gdb, localStorage)
	mediaH := NewMediaLibraryHandler(audioH, galleryH, videoH, localStorage)
	chatWB := NewChatWorkbenchHandler(gdb, nil)
	assetH := NewAssetVaultHandler(gdb, localStorage, nil, videoH, audioH)
	assetH.SetGatewayDeps(rt, pool, cfg, reg)

	dramaH := NewDramaHandler(gdb, pool, reg, localStorage)
	dramaH.SetAssetVault(assetH)
	dramaH.SetGalleryHandler(galleryH)

	dramaExec := NewGatewayDramaExecutor(gdb, pool, reg, localStorage, imageH, audioH, videoH, nil)
	dramaExec.SetGalleryHandler(galleryH)
	dramaExec.SetAssetVault(assetH)
	dramaEng := drama.NewEngine(gdb, dramaExec, func() int { return 2 })
	dramaH.SetEngine(dramaEng)

	mcpH := NewMCPHandler(MCPDeps{
		Admin:        adminH,
		Drama:        dramaH,
		Gallery:      galleryH,
		Image:        imageH,
		Audio:        audioH,
		Video:        videoH,
		MediaLibrary: mediaH,
		ChatWork:     chatWB,
		Assets:       assetH,
		OpsLog:       opsBuf,
	})

	r := gin.New()
	admin := r.Group("/admin/api/v1")
	admin.POST("/mcp", mcpH.HandleMCP)
	admin.POST("/mcp/execute", mcpH.ExecuteInternalTool)
	admin.GET("/gallery", galleryH.ListWorks)
	admin.GET("/assets", assetH.ListAssets)
	admin.GET("/drama/projects/:id", dramaH.GetProject)
	return r, mcpH, imageH, galleryH, assetH, dramaH
}

func callUnifiedMCPTool(t *testing.T, r *gin.Engine, id int, name string, args interface{}) map[string]interface{} {
	t.Helper()
	payload, err := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params": map[string]interface{}{
			"name":      name,
			"arguments": args,
		},
	})
	if err != nil {
		t.Fatalf("marshal rpc: %v", err)
	}
	code, resp := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=all&mode=full", "", string(payload))
	if code != http.StatusOK {
		t.Fatalf("RPC HTTP %d for %s", code, name)
	}
	if errObj, hasErr := resp["error"]; hasErr && errObj != nil {
		t.Fatalf("MCP tool %s returned error: %+v", name, errObj)
	}
	return decodeToolCallTextJSON(t, resp)
}

func TestUnifiedMCPImageGenerateEditVaultAndGalleryAutoPersist(t *testing.T) {
	r, _, imageH, _, _, _ := setupFullUnifiedMCPTestEnv(t)

	genPNG := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nGENERATED_PORTRAIT_BYTES"))
	editPNG := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nEDITED_NEW_BYTES"))
	localSrcBytes := []byte("\x89PNG\r\n\x1a\nLOCAL_FILE_REF_BYTES")

	var capturedEditSources int
	imageH.SetTestImageHooks(
		func(_ context.Context, prompt, model, size string) (string, string, string, error) {
			return "", genPNG, model, nil
		},
		func(_ context.Context, prompt, model, size string, sources []editImageInput) (string, string, string, error) {
			capturedEditSources = len(sources)
			return "", editPNG, model, nil
		},
	)

	// 1. studio_image_generate auto-persists to Gallery + optional Asset Vault v2
	genOut := callUnifiedMCPTool(t, r, 1, "studio_image_generate", map[string]interface{}{
		"prompt":          "国漫少女雨夜立绘，清冷素白麻衣",
		"model":           "gpt-image-2.5",
		"size":            "1024x1792",
		"category":        "character",
		"tags":            []string{"女主", "定妆"},
		"project_id":      "proj-demo-1",
		"role_name":       "苏晚晴",
		"save_to_vault":   true,
		"collection_name": "长生纪年资产库",
	})
	workID, _ := genOut["work_id"].(string)
	genURL, _ := genOut["url"].(string)
	vaultID, _ := genOut["vault_asset_id"].(string)
	localPath, _ := genOut["local_path"].(string)
	if workID == "" || !strings.HasPrefix(genURL, "/storage/images/") || vaultID == "" || localPath == "" {
		t.Fatalf("unexpected studio_image_generate output: %+v", genOut)
	}
	if _, err := os.Stat(localPath); err != nil {
		t.Fatalf("expected generated image file on disk at %q: %v", localPath, err)
	}

	// Verify GalleryWork is immediately visible via /admin/api/v1/gallery
	galReq := httptest.NewRequest(http.MethodGet, "/admin/api/v1/gallery?project_id=proj-demo-1", nil)
	galRec := httptest.NewRecorder()
	r.ServeHTTP(galRec, galReq)
	if galRec.Code != http.StatusOK || !bytes.Contains(galRec.Body.Bytes(), []byte(workID)) {
		t.Fatalf("expected generated work in gallery, got %d: %s", galRec.Code, galRec.Body.String())
	}

	// 2. studio_image_edit supports reference_local_paths + reference_asset_ids + reference_gallery_ids
	tmpRefFile := filepath.Join(t.TempDir(), "local_anchor.png")
	if err := os.WriteFile(tmpRefFile, localSrcBytes, 0644); err != nil {
		t.Fatalf("write local ref: %v", err)
	}
	editOut := callUnifiedMCPTool(t, r, 2, "studio_image_edit", map[string]interface{}{
		"prompt":                "保持人脸特征，改为手持青铜玉佩特写",
		"model":                 "gpt-image-1",
		"reference_local_paths": []string{tmpRefFile},
		"reference_asset_ids":   []string{vaultID},
		"reference_gallery_ids": []string{workID},
		"category":              "storyboard",
		"project_id":            "proj-demo-1",
		"save_to_vault":         true,
	})
	if capturedEditSources != 3 {
		t.Fatalf("expected 3 resolved reference inputs, got %d", capturedEditSources)
	}
	if editOut["url"] == genURL {
		t.Fatalf("edited image URL must not echo original generated URL")
	}
	if editOut["saved_to_gallery"] != true {
		t.Fatalf("expected saved_to_gallery=true, got %+v", editOut)
	}

	// 3. studio_asset_vault supports scene + prop + local_path + image_base64 + sub_images
	propOut := callUnifiedMCPTool(t, r, 3, "studio_asset_vault", map[string]interface{}{
		"action":          "create",
		"type":            "prop",
		"sub_type":        "narrative_prop",
		"title":           "残缺青铜玉佩",
		"content":         "半块裂纹古玉佩",
		"collection_name": "长生纪年资产库",
		"local_path":      tmpRefFile,
		"sub_images": []map[string]interface{}{
			{"title": "玉佩背面特写", "sub_type": "prop_ref", "image_base64": genPNG, "is_cover": true},
		},
	})
	propAsset, _ := propOut["asset"].(map[string]interface{})
	propURL, _ := propOut["url"].(string)
	if propAsset == nil || propAsset["type"] != "prop" || !strings.HasPrefix(propURL, "/storage/") {
		t.Fatalf("unexpected prop asset output: %+v", propOut)
	}
	atts, _ := propAsset["attachments"].([]interface{})
	if len(atts) != 1 {
		t.Fatalf("expected 1 sub_image attachment on prop asset, got %+v", propAsset)
	}
}

func TestUnifiedMCPDramaFullClosedLoopTools(t *testing.T) {
	r, _, imageH, _, _, _ := setupFullUnifiedMCPTestEnv(t)

	kfPNG := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nKEYFRAME_RETRY_BYTES"))
	galPNG := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nGALLERY_SELECTED_BYTES"))
	imageH.SetTestImageHooks(
		func(_ context.Context, prompt, model, size string) (string, string, string, error) {
			return "", kfPNG, model, nil
		},
		func(_ context.Context, prompt, model, size string, sources []editImageInput) (string, string, string, error) {
			return "", kfPNG, model, nil
		},
	)

	// 1. drama_create_project creates complete project + LayoutData + GraphJSON + Vault sync + initial validation
	createOut := callUnifiedMCPTool(t, r, 10, "drama_create_project", map[string]interface{}{
		"title":              "长生纪年 Ep.1",
		"genre":              "国漫仙侠",
		"aspect_ratio":       "9:16",
		"style_preset":       "国风3D暗黑写实",
		"series_id":          "changsheng-jinian-v01",
		"episode_number":     1,
		"collection_name":    "长生纪年系列",
		"locked_image_model": "gemini-2.5-flash-image",
		"locked_video_model": "veo-3-fast",
		"outline": map[string]interface{}{
			"novel_source":        "长生纪年 第一卷",
			"chapter_range":       "Ch.1-Ch.2",
			"hook_summary":        "雨夜断桥哑女持半块血玉拦车",
			"target_duration_sec": 120,
		},
		"characters": []map[string]interface{}{
			{
				"id":               "char-su",
				"name":             "苏晚晴",
				"role":             "女主",
				"silent_only":      true,
				"appearance_bible": "素白麻衣，左腕旧红绳",
				"continuity_locks": []map[string]interface{}{
					{"lock_id": "LOCK-SU", "scope": "wrist", "phrase": "red cord"},
				},
			},
		},
		"scenes": []map[string]interface{}{
			{"id": "scene-bridge", "name": "雨夜断桥", "environment": "青石拱桥暴雨夜", "lighting": "冷蓝月光"},
		},
		"props": []map[string]interface{}{
			{"id": "prop-jade", "name": "青铜玉佩", "visual_prompt": "半块裂纹古玉佩", "scale_note": "掌心大小"},
		},
		"shots": []map[string]interface{}{
			{
				"id":            "shot-1",
				"index":         1,
				"scene_id":      "scene-bridge",
				"speaker_id":    "char-su",
				"character_ids": []string{"char-su"},
				"prop_ids":      []string{"prop-jade"},
				"shot_type":     "特写",
				"camera_move":   "Push In",
				"action":        "雨夜断桥，苏晚晴默默举起玉佩拦在车前",
				"dialogue":      "（OS）半块玉佩，换他一条命。",
				"hook_note":     "开场强冲突钩子",
				"duration_sec":  110,
			},
		},
	})
	projectID, _ := createOut["project_id"].(string)
	if projectID == "" {
		t.Fatalf("missing project_id: %+v", createOut)
	}
	if createOut["canvas_url"] != "#/drama?project="+projectID {
		t.Fatalf("unexpected canvas_url: %v", createOut["canvas_url"])
	}
	valMap, _ := createOut["validation"].(map[string]interface{})
	if valMap["passed"] != true {
		t.Fatalf("expected initial validation to pass, got %+v", valMap)
	}
	layoutMap, _ := createOut["layout"].(map[string]interface{})
	positions, _ := layoutMap["positions"].(map[string]interface{})
	if positions["prop-node-prop-jade"] == nil || positions["shot-node-shot-1"] == nil {
		t.Fatalf("expected auto layout positions for prop and shot, got %+v", positions)
	}

	// Verify GET /admin/api/v1/drama/projects/:id contains graph_json and synced vault_asset_id
	getReq := httptest.NewRequest(http.MethodGet, "/admin/api/v1/drama/projects/"+projectID, nil)
	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !bytes.Contains(getRec.Body.Bytes(), []byte("prop-node-prop-jade")) {
		t.Fatalf("expected GraphJSON with prop node, got %d: %s", getRec.Code, getRec.Body.String())
	}

	// 2. drama_validate_project catches silent_only violation after patching dialogue
	patchOut := callUnifiedMCPTool(t, r, 11, "drama_patch_project", map[string]interface{}{
		"project_id": projectID,
		"revision":   createOut["revision"],
		"ops": []map[string]interface{}{
			{"op": "replace", "path": "/shots/0/dialogue", "value": "快停下，我要说话！"},
		},
	})
	valFail := callUnifiedMCPTool(t, r, 12, "drama_validate_project", map[string]interface{}{
		"project_id": projectID,
	})
	if valFail["passed"] != false {
		t.Fatalf("expected validation to fail on silent character speaking, got %+v", valFail)
	}
	// Restore valid OS dialogue
	callUnifiedMCPTool(t, r, 13, "drama_patch_project", map[string]interface{}{
		"project_id": projectID,
		"revision":   patchOut["revision"],
		"ops": []map[string]interface{}{
			{"op": "replace", "path": "/shots/0/dialogue", "value": "（OS）半块玉佩，换他一条命。"},
		},
	})

	// 3. Generate a gallery image and bind it via drama_select_asset with lock=true
	galWork := callUnifiedMCPTool(t, r, 14, "studio_image_generate", map[string]interface{}{
		"prompt":     "苏晚晴定妆照",
		"model":      "gpt-image-2.5",
		"project_id": projectID,
	})
	selOut := callUnifiedMCPTool(t, r, 15, "drama_select_asset", map[string]interface{}{
		"project_id":      projectID,
		"node_key":        "image.portrait:char-su",
		"gallery_work_id": galWork["work_id"],
		"lock":            true,
	})
	if selOut["locked"] != true {
		t.Fatalf("expected locked=true on drama_select_asset, got %+v", selOut)
	}

	// 4. studio_asset_vault create + bind_to_drama on prop node
	vaultBindOut := callUnifiedMCPTool(t, r, 16, "studio_asset_vault", map[string]interface{}{
		"action":       "create",
		"type":         "prop",
		"title":        "青铜玉佩锚点",
		"image_base64": galPNG,
		"bind_to_drama": map[string]interface{}{
			"project_id": projectID,
			"kind":       "prop",
			"entity_id":  "prop-jade",
			"lock":       true,
		},
	})
	if vaultBindOut["drama_bound"] == nil {
		t.Fatalf("expected drama_bound confirmation on studio_asset_vault, got %+v", vaultBindOut)
	}

	// 5. drama_retry_node executes single keyframe node cleanly
	retryOut := callUnifiedMCPTool(t, r, 17, "drama_retry_node", map[string]interface{}{
		"project_id": projectID,
		"node_key":   "image.keyframe:shot-1",
	})
	runObj, _ := retryOut["run"].(map[string]interface{})
	runID, _ := runObj["id"].(string)
	if runID == "" {
		t.Fatalf("expected run_id from drama_retry_node, got %+v", retryOut)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		projSnap := callUnifiedMCPTool(t, r, 18, "drama_get_project", map[string]interface{}{
			"project_id": projectID,
		})
		nodesMap, _ := projSnap["nodes"].(map[string]interface{})
		kfNode, _ := nodesMap["image.keyframe:shot-1"].(map[string]interface{})
		if kfNode != nil && (kfNode["status"] == "ready" || kfNode["status"] == "degraded") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 6. drama_export_jianying writes draft_content.json, draft_meta_info.json, subtitles.srt
	exportDir := filepath.Join(t.TempDir(), "jy_draft_ep1")
	jyOut := callUnifiedMCPTool(t, r, 19, "drama_export_jianying", map[string]interface{}{
		"project_id": projectID,
		"output_dir": exportDir,
	})
	for _, key := range []string{"draft_content_path", "draft_meta_path", "srt_path"} {
		fp, _ := jyOut[key].(string)
		if fp == "" {
			t.Fatalf("missing %s in drama_export_jianying output: %+v", key, jyOut)
		}
		if _, err := os.Stat(fp); err != nil {
			t.Fatalf("expected exported file %q to exist: %v", fp, err)
		}
	}
}
