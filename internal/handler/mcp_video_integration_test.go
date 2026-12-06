package handler

import (
	"bytes"
	"context"
	"encoding/binary"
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
	"ai-web-free/internal/mcp"
	"ai-web-free/internal/opslog"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
	"ai-web-free/internal/storage"
	"ai-web-free/middlewares"

	"github.com/gin-gonic/gin"
)

func makeMP4Box(boxType string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], boxType[:4])
	copy(out[8:], payload)
	return out
}

// buildMinimalValidMP4 构造包含 ftyp + moov(mvhd + trak/tkhd) 的合法最小 MP4 字节流（720x1280, 5.0s）。
func buildMinimalValidMP4(width, height int, timescale, duration uint32) []byte {
	ftyp := makeMP4Box("ftyp", []byte("isom\x00\x00\x02\x00isomiso2mp41"))

	// mvhd v0: 4 (ver+flags) + 4(ctime) + 4(mtime) + 4(timescale) + 4(duration) + 76(rest) = 96
	mvhdPayload := make([]byte, 96)
	binary.BigEndian.PutUint32(mvhdPayload[12:16], timescale)
	binary.BigEndian.PutUint32(mvhdPayload[16:20], duration)
	mvhd := makeMP4Box("mvhd", mvhdPayload)

	// tkhd v0: 84 bytes, width@76..80 (16.16 fixed), height@80..84 (16.16 fixed)
	tkhdPayload := make([]byte, 84)
	binary.BigEndian.PutUint32(tkhdPayload[12:16], 1) // track_ID
	binary.BigEndian.PutUint32(tkhdPayload[76:80], uint32(width)<<16)
	binary.BigEndian.PutUint32(tkhdPayload[80:84], uint32(height)<<16)
	tkhd := makeMP4Box("tkhd", tkhdPayload)
	trak := makeMP4Box("trak", tkhd)

	var moovPayload []byte
	moovPayload = append(moovPayload, mvhd...)
	moovPayload = append(moovPayload, trak...)
	moov := makeMP4Box("moov", moovPayload)

	var full []byte
	full = append(full, ftyp...)
	full = append(full, moov...)
	return full
}

func TestInspectMP4File_PureGo(t *testing.T) {
	tmpDir := t.TempDir()
	mp4Path := filepath.Join(tmpDir, "sample.mp4")
	if err := os.WriteFile(mp4Path, buildMinimalValidMP4(720, 1280, 1000, 5000), 0644); err != nil {
		t.Fatalf("write sample mp4: %v", err)
	}
	meta, err := InspectMP4File(mp4Path)
	if err != nil {
		t.Fatalf("InspectMP4File failed: %v", err)
	}
	if meta.Width != 720 || meta.Height != 1280 || meta.Resolution != "720x1280" || meta.DurationSec != 5 {
		t.Fatalf("unexpected MP4 metadata: %+v", meta)
	}
	if meta.FileSize <= 0 {
		t.Fatalf("expected positive FileSize, got %d", meta.FileSize)
	}
}

func callMCPRPC(t *testing.T, router http.Handler, path, token, rpcBody string) (int, map[string]interface{}) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(rpcBody))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var parsed map[string]interface{}
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec.Code, parsed
}

func decodeToolCallTextJSON(t *testing.T, rpcResp map[string]interface{}) map[string]interface{} {
	t.Helper()
	if errObj, hasErr := rpcResp["error"]; hasErr && errObj != nil {
		t.Fatalf("unexpected RPC error: %+v", errObj)
	}
	resMap, ok := rpcResp["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing result in RPC response: %+v", rpcResp)
	}
	contentArr, ok := resMap["content"].([]interface{})
	if !ok || len(contentArr) == 0 {
		t.Fatalf("missing content in RPC result: %+v", resMap)
	}
	first, ok := contentArr[0].(map[string]interface{})
	if !ok {
		t.Fatalf("invalid content item: %+v", contentArr[0])
	}
	text, _ := first["text"].(string)
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("unmarshal tool result text JSON failed: %v\ntext=%s", err, text)
	}
	return payload
}

func TestEndToEnd_MCPStudioVideoAndDramaExport(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpHome := t.TempDir()
	config.SetRuntimePaths(config.RuntimePaths{
		WorkDir:  tmpHome,
		DataRoot: tmpHome,
		Source:   config.DataSourceIsolated,
	})
	defer config.ResetRuntimePaths()

	gdb, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB(:memory:) failed: %v", err)
	}

	storageDir := filepath.Join(tmpHome, "data", "storage")
	localStorage, err := storage.NewLocalStorageEngine(storageDir)
	if err != nil {
		t.Fatalf("NewLocalStorageEngine failed: %v", err)
	}

	// 保存一张本地封面参考图用于 I2V & cover_path 校验
	coverURL, _, err := localStorage.SaveInCategory(context.Background(), "images", "cover-ref", []byte("FAKEPNGDATA"), "image/png")
	if err != nil {
		t.Fatalf("save cover-ref failed: %v", err)
	}

	validMP4 := buildMinimalValidMP4(720, 1280, 1000, 5000)

	// Mock 上游 DashScope 视频服务 & 外部 FFmpeg RENDER_SERVICE_URL
	var mockBaseURL string
	var capturedDSSize string
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/services/aigc/video-generation/video-synthesis":
			var body struct {
				Parameters struct {
					Size string `json:"size"`
				} `json:"parameters"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			capturedDSSize = body.Parameters.Size
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"output":{"task_id":"wan-e2e-1","task_status":"PENDING"}}`))
		case "/tasks/wan-e2e-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"output":{"task_id":"wan-e2e-1","task_status":"SUCCEEDED","video_url":"` + mockBaseURL + `/cdn/wan-e2e-1.mp4"}}`))
		case "/cdn/wan-e2e-1.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(validMP4)
		case "/render":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(validMP4)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstreamSrv.Close()
	mockBaseURL = upstreamSrv.URL

	pool := accounts.NewPool(nil)
	reg := provider.NewRegistry()
	ds := provider.NewDashScopeProvider([]string{"sk-ds-e2e"}, upstreamSrv.URL)
	reg.Register(ds)
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{AdminToken: "e2e-admin-token"}
	opsBuf := opslog.NewBuffer(100)

	rt := &GatewayRuntime{
		DB:            gdb,
		AccountPool:   pool,
		ProxyPool:     proxyPool,
		OpsLog:        opsBuf,
		Config:        cfg,
		StorageEngine: localStorage,
	}
	adminH := NewAdminHandler(reg, proxyPool, cfg)
	adminH.SetRuntime(rt)
	audioH := NewAudioHandler(pool, cfg)
	audioH.SetRuntime(rt)
	audioH.SetRegistry(reg)
	videoH := NewVideoHandler(reg, nil)
	videoH.SetStorageEngine(localStorage)
	galleryH := NewGalleryHandler(gdb, localStorage)
	mediaH := NewMediaLibraryHandler(audioH, galleryH, videoH, localStorage)
	chatWB := NewChatWorkbenchHandler(gdb, nil)

	dramaH := NewDramaHandler(gdb, pool, reg, localStorage)
	dramaExec := NewGatewayDramaExecutor(gdb, pool, reg, localStorage, nil, audioH, videoH, nil)
	dramaEng := drama.NewEngine(gdb, dramaExec, nil)
	dramaH.SetEngine(dramaEng)

	mcpH := NewMCPHandler(MCPDeps{
		Admin:        adminH,
		Drama:        dramaH,
		Gallery:      galleryH,
		Audio:        audioH,
		Video:        videoH,
		MediaLibrary: mediaH,
		ChatWork:     chatWB,
		OpsLog:       opsBuf,
	})

	r := gin.New()
	admin := r.Group("/admin/api/v1")
	admin.Use(middlewares.AdminAuthorization(cfg.AdminToken))
	admin.POST("/mcp", mcpH.HandleMCP)
	admin.GET("/drama/capabilities", dramaH.Capabilities)
	admin.POST("/drama/projects/:id/export-mp4", dramaH.ExportProjectMP4HTTP)

	// 1. ADMIN_TOKEN 鉴权校验：未携带返回 401，携带 X-Admin-Token / Bearer 返回 200
	code401, _ := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=studio&mode=full", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if code401 != http.StatusUnauthorized {
		t.Fatalf("expected 401 without ADMIN_TOKEN, got %d", code401)
	}

	reqBearer := httptest.NewRequest(http.MethodPost, "/admin/api/v1/mcp?scope=studio&mode=full", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	reqBearer.Header.Set("Content-Type", "application/json")
	reqBearer.Header.Set("Authorization", "Bearer "+cfg.AdminToken)
	recBearer := httptest.NewRecorder()
	r.ServeHTTP(recBearer, reqBearer)
	if recBearer.Code != http.StatusOK {
		t.Fatalf("expected 200 with Bearer token, got %d", recBearer.Code)
	}

	// 2. scope=all 同时包含 studio_video_tasks 与 drama_export_mp4
	codeAll, allResp := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=all", cfg.AdminToken, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if codeAll != http.StatusOK {
		t.Fatalf("expected 200 for scope=all, got %d", codeAll)
	}
	allBytes, _ := json.Marshal(allResp)
	if !strings.Contains(string(allBytes), "studio_video_tasks") || !strings.Contains(string(allBytes), "drama_export_mp4") {
		t.Fatalf("expected both studio_video_tasks and drama_export_mp4 in scope=all: %s", string(allBytes))
	}

	// 3. studio_video_tasks list_models 返回 aspect_ratios 与实时 available 状态
	_, listModelsRPC := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=studio&mode=full", cfg.AdminToken,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"list_models"}}}`)
	modelsPayload := decodeToolCallTextJSON(t, listModelsRPC)
	modelsArr, ok := modelsPayload["models"].([]interface{})
	if !ok || len(modelsArr) < 6 {
		t.Fatalf("expected >=6 video models, got %+v", modelsPayload)
	}
	wanFoundAndAvailable := false
	for _, rawM := range modelsArr {
		m := rawM.(map[string]interface{})
		if m["id"] == "wan-video-v1" {
			if avail, _ := m["available"].(bool); avail {
				if ratios, ok := m["aspect_ratios"].([]interface{}); ok && len(ratios) > 0 {
					wanFoundAndAvailable = true
				}
			}
		}
	}
	if !wanFoundAndAvailable {
		t.Fatalf("expected wan-video-v1 available=true with aspect_ratios in list_models: %+v", modelsPayload)
	}

	// 4. 参数校验：超出 max_duration 或不支持的 aspect_ratio 应返回明确错误
	_, badDurRPC := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=studio&mode=full", cfg.AdminToken,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"generate","model":"wan-video-v1","prompt":"test","duration":9}}}`)
	if badDurRPC["error"] == nil {
		t.Fatalf("expected validation error for duration>max_duration, got %+v", badDurRPC)
	}

	// 5. 允许 image_url-only（空 prompt）+ aspect_ratio + resolution + duration -> wait_task -> export_artifact
	genArgs, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]interface{}{
			"name": "studio_video_tasks",
			"arguments": map[string]interface{}{
				"action":           "generate",
				"model":            "wan-video-v1",
				"image_url":        coverURL,
				"duration":         5,
				"aspect_ratio":     "9:16",
				"resolution":       "720x1280",
				"no_mock_fallback": true,
			},
		},
	})
	_, genRPC := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=studio&mode=full", cfg.AdminToken, string(genArgs))
	genTask := decodeToolCallTextJSON(t, genRPC)
	taskID, _ := genTask["task_id"].(string)
	if taskID == "" {
		t.Fatalf("missing task_id in generate response: %+v", genTask)
	}

	// wait_task (ensure_local=true)
	waitArgs, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		"params": map[string]interface{}{
			"name": "studio_video_tasks",
			"arguments": map[string]interface{}{
				"action":       "wait_task",
				"task_id":      taskID,
				"timeout_sec":  20,
				"ensure_local": true,
			},
		},
	})
	_, waitRPC := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=studio&mode=full", cfg.AdminToken, string(waitArgs))
	waitedTask := decodeToolCallTextJSON(t, waitRPC)
	if waitedTask["status"] != "SUCCEEDED" || waitedTask["local_exists"] != true {
		t.Fatalf("expected SUCCEEDED with local_exists=true, got %+v", waitedTask)
	}
	if capturedDSSize != "720*1280" {
		t.Fatalf("expected dashscope parameters.size=720*1280, got %q", capturedDSSize)
	}

	localPath, _ := waitedTask["local_file_path"].(string)
	if !filepath.IsAbs(localPath) {
		t.Fatalf("expected absolute local_file_path, got %q", localPath)
	}
	diskBytes, err := os.ReadFile(localPath)
	if err != nil || !bytes.Equal(diskBytes, validMP4) {
		t.Fatalf("local file mismatch at %q: err=%v len=%d", localPath, err, len(diskBytes))
	}
	if waitedTask["resolution"] != "720x1280" || waitedTask["duration_sec"] != float64(5) {
		t.Fatalf("unexpected probed MP4 metadata on wait_task: %+v", waitedTask)
	}
	coverPath, _ := waitedTask["cover_path"].(string)
	if coverPath == "" {
		t.Fatalf("expected non-empty cover_path for local /storage/images ref, got %+v", waitedTask)
	}
	if _, statErr := os.Stat(coverPath); statErr != nil {
		t.Fatalf("cover_path does not exist on disk (%q): %v", coverPath, statErr)
	}

	// export_artifact & DB fallback parity (清除内存 map 后验证 GetVideoTaskEnriched 兜底查库仍返回完整字段)
	videoH.mu.Lock()
	delete(videoH.tasks, taskID)
	videoH.mu.Unlock()

	_, getRPC := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=studio&mode=full", cfg.AdminToken,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"get_task","task_id":"`+taskID+`"}}}`)
	dbTask := decodeToolCallTextJSON(t, getRPC)
	if dbTask["local_url"] != "/v1/videos/files/"+taskID || dbTask["aspect_ratio"] != "9:16" || dbTask["local_file_path"] != localPath {
		t.Fatalf("DB fallback parity check failed: %+v", dbTask)
	}

	_, expRPC := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=studio&mode=full", cfg.AdminToken,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"export_artifact","task_id":"`+taskID+`"}}}`)
	expArt := decodeToolCallTextJSON(t, expRPC)
	if expArt["local_file_path"] != localPath || expArt["local_exists"] != true {
		t.Fatalf("export_artifact mismatch: %+v", expArt)
	}

	// 6. drama_export_mp4：未配置 RENDER_SERVICE_URL 返回 not_configured；配置后完成本地落盘与元数据探测
	proj := &drama.DramaProject{
		ID:            "proj-mcp-mp4",
		SchemaVersion: drama.CurrentSchemaVersion,
		Revision:      1,
		Script: drama.ScriptSpec{
			Title:       "MCP 测试短剧",
			AspectRatio: "9:16",
		},
		Shots: []drama.ShotSpec{
			{ID: "shot-1", Index: 1, DurationSec: 5, Dialogue: "你好世界"},
		},
		Timeline: drama.TimelineSpec{
			DurationSec: 5,
			SRT:         "1\n00:00:00,000 --> 00:00:05,000\n你好世界\n",
			Tracks: []drama.TimelineTrackItem{
				{ShotID: "shot-1", Index: 1, StartSec: 0, EndSec: 5, DurationSec: 5, RenderMode: "video", VisualURL: "/v1/videos/files/" + taskID},
			},
		},
		Assets: make(map[string]drama.AssetSpec),
		Nodes:  make(map[string]*drama.NodeState),
	}
	projBytes, _ := json.Marshal(proj)
	if err := gdb.Create(&db.DramaProjectRecord{
		ID:          proj.ID,
		Title:       proj.Script.Title,
		AspectRatio: proj.Script.AspectRatio,
		Revision:    1,
		ProjectJSON: string(projBytes),
		ShotCount:   1,
	}).Error; err != nil {
		t.Fatalf("create drama project failed: %v", err)
	}

	t.Setenv("RENDER_SERVICE_URL", "")
	_, dramaNoCfgRPC := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=all", cfg.AdminToken,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"drama_export_mp4","arguments":{"project_id":"proj-mcp-mp4"}}}`)
	dramaNoCfg := decodeToolCallTextJSON(t, dramaNoCfgRPC)
	if dramaNoCfg["status"] != "not_configured" || dramaNoCfg["local_exists"] != false {
		t.Fatalf("expected not_configured when RENDER_SERVICE_URL unset, got %+v", dramaNoCfg)
	}

	t.Setenv("RENDER_SERVICE_URL", upstreamSrv.URL)
	_, dramaReadyRPC := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=all", cfg.AdminToken,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"drama_export_mp4","arguments":{"project_id":"proj-mcp-mp4"}}}`)
	dramaReady := decodeToolCallTextJSON(t, dramaReadyRPC)
	if dramaReady["status"] != "ready" || dramaReady["local_exists"] != true || dramaReady["resolution"] != "720x1280" {
		t.Fatalf("expected ready drama_export_mp4 with 720x1280, got %+v", dramaReady)
	}
	dramaLocalPath, _ := dramaReady["local_file_path"].(string)
	if _, err := os.Stat(dramaLocalPath); err != nil {
		t.Fatalf("drama_export_mp4 file missing at %q: %v", dramaLocalPath, err)
	}

	_, dramaProjRPC := callMCPRPC(t, r, "/admin/api/v1/mcp?scope=drama", cfg.AdminToken,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"drama_get_project","arguments":{"project_id":"proj-mcp-mp4"}}}`)
	dramaProj := decodeToolCallTextJSON(t, dramaProjRPC)
	tlMap, _ := dramaProj["timeline"].(map[string]interface{})
	if tlMap["rendered_mp4_local_path"] != dramaLocalPath {
		t.Fatalf("expected rendered_mp4_local_path=%q in drama_get_project timeline, got %+v", dramaLocalPath, tlMap)
	}

	// 7. mcp-stdio 端到端往返验证（走真实 httptest.Server + AdminAuthorization）
	httpSrv := httptest.NewServer(r)
	defer httpSrv.Close()

	var stdioOut bytes.Buffer
	stdioIn := strings.Join([]string{
		`{"jsonrpc":"2.0","id":100,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":101,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"list_models"}}}`,
	}, "\n") + "\n"

	if err := mcp.RunStdioBridge(context.Background(), strings.NewReader(stdioIn), &stdioOut, mcp.StdioBridgeOptions{
		URL:     httpSrv.URL + "/admin/api/v1/mcp?scope=studio&mode=full",
		Token:   cfg.AdminToken,
		Timeout: 10 * time.Second,
		Client:  httpSrv.Client(),
	}); err != nil {
		t.Fatalf("mcp-stdio round-trip failed: %v", err)
	}
	stdioLines := strings.Split(strings.TrimSpace(stdioOut.String()), "\n")
	if len(stdioLines) != 2 || !strings.Contains(stdioLines[1], "wan-video-v1") {
		t.Fatalf("unexpected mcp-stdio output: %s", stdioOut.String())
	}
}
