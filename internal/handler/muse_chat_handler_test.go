package handler

import (
	"bytes"
	"context"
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
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
)

type stubMuseChatPlugin struct {
	*provider.MetaMuseProvider
	sessions   []provider.MuseChatSession
	historyRes     *provider.MuseChatHistoryResult
	anchorRes      *provider.MuseAnchorContextResult
	lastAnchorQ    provider.MuseAnchorContextQuery
	lastSendReq    provider.MuseChatSendRequest
	lastConfirmReq provider.MuseChatConfirmRequest
	sendTask       *provider.MuseChatSendTask
	matVideo       provider.MuseChatVideo
	confirmRes     *provider.MuseChatConfirmResult
	closedID       string
}

func (s *stubMuseChatPlugin) ListMuseChatSessions(_ context.Context, _ string) ([]provider.MuseChatSession, error) {
	return s.sessions, nil
}

func (s *stubMuseChatPlugin) FetchMuseChatMessages(_ context.Context, accountID, sessionID string, limit int, beforeSeq int64, includeSessions bool) (*provider.MuseChatHistoryResult, error) {
	res := *s.historyRes
	res.AccountID = accountID
	if sessionID != "" {
		res.SessionID = sessionID
	}
	res.Limit = limit
	if !includeSessions {
		res.Sessions = nil
	}
	if beforeSeq > 0 {
		res.HasMore = false
	}
	return &res, nil
}

func (s *stubMuseChatPlugin) FetchMuseChatAnchorContext(_ context.Context, accountID string, query provider.MuseAnchorContextQuery) (*provider.MuseAnchorContextResult, error) {
	s.lastAnchorQ = query
	if s.anchorRes != nil {
		cp := *s.anchorRes
		cp.AccountID = accountID
		if query.SessionID != "" {
			cp.SessionID = query.SessionID
		}
		return &cp, nil
	}
	return &provider.MuseAnchorContextResult{
		AccountID:   accountID,
		SessionID:   query.SessionID,
		AnchorFound: true,
		MatchMethod: "seq",
		AnchorSeq:   query.UpstreamSeq,
		BeforeCount: query.BeforeCount,
		AfterLimit:  query.AfterLimit,
		Messages:    s.historyRes.Messages,
	}, nil
}

func (s *stubMuseChatPlugin) StartMuseChatSend(accountID string, req provider.MuseChatSendRequest) (*provider.MuseChatSendTask, error) {
	s.lastSendReq = req
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, context.DeadlineExceeded
	}
	t := *s.sendTask
	t.AccountID = accountID
	if req.SessionID != "" {
		t.SessionID = req.SessionID
	}
	t.Prompt = req.Prompt
	return &t, nil
}

func (s *stubMuseChatPlugin) GetMuseChatTask(accountID, taskID string) (*provider.MuseChatSendTask, bool) {
	if s.sendTask == nil || s.sendTask.TaskID != taskID {
		return nil, false
	}
	cp := *s.sendTask
	cp.AccountID = accountID
	return &cp, true
}

func (s *stubMuseChatPlugin) MaterializeMuseChatVideo(_ context.Context, _ string, video provider.MuseChatVideo) (provider.MuseChatVideo, error) {
	out := video
	if s.matVideo.LocalURL != "" {
		out.LocalURL = s.matVideo.LocalURL
	}
	if out.ByteLen == 0 {
		out.ByteLen = s.matVideo.ByteLen
	}
	return out, nil
}

func (s *stubMuseChatPlugin) ConfirmMuseChat(_ context.Context, accountID string, req provider.MuseChatConfirmRequest) (*provider.MuseChatConfirmResult, error) {
	s.lastConfirmReq = req
	cp := *s.confirmRes
	cp.AccountID = accountID
	if req.SessionID != "" {
		cp.SessionID = req.SessionID
	}
	return &cp, nil
}

func (s *stubMuseChatPlugin) CloseMuseChatSession(accountID string) error {
	s.closedID = accountID
	return nil
}

func TestAdminMuseChatEndpoints(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(testDB)

	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{}
	reg := provider.NewRegistry()
	chatgptPlugin := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	provider.RegisterDefaultProviders(reg, chatgptPlugin)

	stub := &stubMuseChatPlugin{
		MetaMuseProvider: provider.NewMetaMuseProvider(nil, ""),
		sessions: []provider.MuseChatSession{
			{SessionID: "main-sess", Title: "主对话", IsPrimary: true, CanSendMessages: true},
		},
		historyRes: &provider.MuseChatHistoryResult{
			SessionID: "main-sess",
			HasMore:   true,
			Sessions:  []provider.MuseChatSession{{SessionID: "main-sess", Title: "主对话", IsPrimary: true, CanSendMessages: true}},
			Messages: []provider.MuseChatMessage{
				{MessageID: "m1", Seq: 10, Role: "user", Text: "生成一段古风视频"},
				{MessageID: "m2", Seq: 11, Role: "assistant", Text: "已生成", Videos: []provider.MuseChatVideo{{Label: "古风.mp4", Path: "workspace/muse video/ancient.mp4", ByteLen: 1234567}}},
			},
		},
		sendTask: &provider.MuseChatSendTask{
			TaskID:     "mchat_test_1",
			SessionID:  "main-sess",
			Status:     "SUCCEEDED",
			Progress:   100,
			StageLabel: "已完成本轮回复",
			NewMessages: []provider.MuseChatMessage{
				{MessageID: "m3", Seq: 12, Role: "assistant", Text: "已调整光线", Videos: []provider.MuseChatVideo{{Label: "古风夜景.mp4", LocalURL: "/v1/videos/files/muse_chat_night"}}},
			},
			Videos: []provider.MuseChatVideo{
				{Label: "古风夜景.mp4", LocalURL: "/v1/videos/files/muse_chat_night", ByteLen: 2222222},
			},
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
		},
		matVideo: provider.MuseChatVideo{
			LocalURL: "/v1/videos/files/muse_chat_mat",
			ByteLen:  1234567,
		},
		confirmRes: &provider.MuseChatConfirmResult{
			OK:            true,
			SessionID:     "main-sess",
			MessageID:     "m3",
			SessionClosed: true,
			Video: &provider.MuseChatVideo{
				Label:    "古风夜景.mp4",
				Path:     "workspace/muse video/night.mp4",
				LocalURL: "/v1/videos/files/muse_chat_night",
				ByteLen:  2222222,
			},
			Message: "已确认最终视频结果并完成本轮交互",
		},
	}
	reg.Register(stub)

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
	})

	// 1. 不支持的 provider 返回 400；不存在的 provider 返回 404
	wUnknown := httptest.NewRecorder()
	router.ServeHTTP(wUnknown, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/unknown_p/accounts/a1/muse-chat/messages", nil))
	if wUnknown.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown provider, got %d", wUnknown.Code)
	}
	wUnsupported := httptest.NewRecorder()
	router.ServeHTTP(wUnsupported, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/chatgpt/accounts/a1/muse-chat/messages", nil))
	if wUnsupported.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-muse provider, got %d", wUnsupported.Code)
	}

	// 2. 非法 limit 参数返回 400
	wBadLimit := httptest.NewRecorder()
	router.ServeHTTP(wBadLimit, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/messages?limit=-5", nil))
	if wBadLimit.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative limit, got %d", wBadLimit.Code)
	}

	// 3. 列出会话与拉取特定条数消息
	wSess := httptest.NewRecorder()
	router.ServeHTTP(wSess, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/sessions", nil))
	if wSess.Code != http.StatusOK {
		t.Fatalf("expected 200 on sessions, got %d: %s", wSess.Code, wSess.Body.String())
	}

	wMsg := httptest.NewRecorder()
	router.ServeHTTP(wMsg, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/messages?limit=15", nil))
	if wMsg.Code != http.StatusOK {
		t.Fatalf("expected 200 on messages, got %d: %s", wMsg.Code, wMsg.Body.String())
	}
	var msgResp struct {
		Limit    int                        `json:"limit"`
		Messages []provider.MuseChatMessage `json:"messages"`
		Sessions []provider.MuseChatSession `json:"sessions"`
	}
	if err := json.Unmarshal(wMsg.Body.Bytes(), &msgResp); err != nil {
		t.Fatalf("unmarshal messages resp: %v", err)
	}
	if msgResp.Limit != 15 || len(msgResp.Messages) != 2 || len(msgResp.Sessions) != 1 {
		t.Fatalf("unexpected messages resp: %+v", msgResp)
	}

	// 4. 发送继续交互消息并轮询任务
	sendBody, _ := json.Marshal(map[string]any{
		"session_id": "main-sess",
		"prompt":     "把夜景改成下雨",
		"duration":   5,
	})
	reqSend := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/send", bytes.NewReader(sendBody))
	reqSend.Header.Set("Content-Type", "application/json")
	wSend := httptest.NewRecorder()
	router.ServeHTTP(wSend, reqSend)
	if wSend.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on send, got %d: %s", wSend.Code, wSend.Body.String())
	}

	wPoll := httptest.NewRecorder()
	router.ServeHTTP(wPoll, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/tasks/mchat_test_1", nil))
	if wPoll.Code != http.StatusOK || !strings.Contains(wPoll.Body.String(), "/v1/videos/files/muse_chat_night") {
		t.Fatalf("expected 200 with materialized video url on task poll, got %d: %s", wPoll.Code, wPoll.Body.String())
	}

	wMissTask := httptest.NewRecorder()
	router.ServeHTTP(wMissTask, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/tasks/not_exist", nil))
	if wMissTask.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing task, got %d", wMissTask.Code)
	}

	// 5. 物化历史视频
	matBody, _ := json.Marshal(map[string]any{
		"path": "workspace/muse video/ancient.mp4",
	})
	reqMat := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/video", bytes.NewReader(matBody))
	reqMat.Header.Set("Content-Type", "application/json")
	wMat := httptest.NewRecorder()
	router.ServeHTTP(wMat, reqMat)
	if wMat.Code != http.StatusOK || !strings.Contains(wMat.Body.String(), "/v1/videos/files/muse_chat_mat") {
		t.Fatalf("expected 200 with local_url on materialize, got %d: %s", wMat.Code, wMat.Body.String())
	}

	// 6. 确认完成并验证已同步登记到 VideoHandler 任务列表
	confirmBody, _ := json.Marshal(map[string]any{
		"session_id": "main-sess",
		"message_id": "m3",
		"local_url":  "/v1/videos/files/muse_chat_night",
		"prompt":     "把夜景改成下雨",
	})
	reqConf := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/confirm", bytes.NewReader(confirmBody))
	reqConf.Header.Set("Content-Type", "application/json")
	wConf := httptest.NewRecorder()
	router.ServeHTTP(wConf, reqConf)
	if wConf.Code != http.StatusOK || !strings.Contains(wConf.Body.String(), `"registered_task_id":"muse_chat_night"`) {
		t.Fatalf("expected 200 with registered_task_id on confirm, got %d: %s", wConf.Code, wConf.Body.String())
	}

	wVideos := httptest.NewRecorder()
	router.ServeHTTP(wVideos, httptest.NewRequest(http.MethodGet, "/admin/api/v1/multimodal/video-tasks", nil))
	if wVideos.Code != http.StatusOK || !strings.Contains(wVideos.Body.String(), "muse_chat_night") {
		t.Fatalf("expected confirmed video registered in video-tasks, got %d: %s", wVideos.Code, wVideos.Body.String())
	}

	// 7. 手动关闭会话
	wClose := httptest.NewRecorder()
	router.ServeHTTP(wClose, httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/close", nil))
	if wClose.Code != http.StatusOK || stub.closedID != "muse_1" {
		t.Fatalf("expected 200 and closedID=muse_1, got %d closedID=%q", wClose.Code, stub.closedID)
	}
}

func TestAdminMuseChatAnchorContextAndProvenanceChain(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(testDB)

	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{}
	reg := provider.NewRegistry()
	chatgptPlugin := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	provider.RegisterDefaultProviders(reg, chatgptPlugin)

	stub := &stubMuseChatPlugin{
		MetaMuseProvider: provider.NewMetaMuseProvider(nil, ""),
		sessions: []provider.MuseChatSession{
			{SessionID: "sess-anchor", Title: "主对话", IsPrimary: true, CanSendMessages: true},
		},
		historyRes: &provider.MuseChatHistoryResult{
			SessionID: "sess-anchor",
			Messages: []provider.MuseChatMessage{
				{MessageID: "m10", Seq: 10, Role: "user", Text: "秋风落叶"},
				{MessageID: "m11", Seq: 11, Role: "assistant", Text: "已生成", Videos: []provider.MuseChatVideo{{Label: "v1.mp4", Path: "/workspace/muse video/v1.mp4"}}},
			},
		},
		sendTask: &provider.MuseChatSendTask{
			TaskID:    "mchat_anchor_send",
			SessionID: "sess-anchor",
			Status:    "SUCCEEDED",
			Progress:  100,
		},
		confirmRes: &provider.MuseChatConfirmResult{
			OK:            true,
			AccountEmail:  "muse-active@meta.local",
			SessionID:     "sess-anchor",
			MessageID:     "m13",
			SessionClosed: true,
			Video: &provider.MuseChatVideo{
				Label:    "v2.mp4",
				Path:     "/workspace/muse video/v2.mp4",
				LocalURL: "/v1/videos/files/muse_chat_v2",
				ByteLen:  3333333,
			},
			Message: "已确认最终视频结果并完成本轮交互",
		},
	}
	reg.Register(stub)

	vh := NewVideoHandler(reg, nil)
	// 先注册原片 v1 任务（含上游锚点元数据）
	v1 := vh.RegisterConfirmedMuseVideoWithProvenance(MuseConfirmedVideoParams{
		TaskID:       "vtask_orig_v1",
		Prompt:       "秋风落叶小径",
		LocalURL:     "/v1/videos/files/vtask_orig_v1",
		AccountEmail: "muse-orig@meta.local",
		SessionID:    "sess-anchor",
		MessageID:    "m11",
		UpstreamSeq:  11,
		AssetPath:    "/workspace/muse video/v1.mp4",
		ByteLen:      2000000,
		Duration:     5,
	})
	if v1 == nil || v1.Revision != 1 {
		t.Fatalf("expected v1 task with revision=1, got %+v", v1)
	}

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
	})

	// 1. 按 video_task_id 拉取锚点上下文，验证服务端自动补全上游元数据
	wAnchor := httptest.NewRecorder()
	router.ServeHTTP(wAnchor, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/anchor-context?video_task_id=vtask_orig_v1&before_count=3&after_limit=6", nil))
	if wAnchor.Code != http.StatusOK {
		t.Fatalf("expected 200 on anchor-context, got %d: %s", wAnchor.Code, wAnchor.Body.String())
	}
	if stub.lastAnchorQ.UpstreamSeq != 11 || stub.lastAnchorQ.UpstreamAssetPath != "/workspace/muse video/v1.mp4" || stub.lastAnchorQ.SessionID != "sess-anchor" {
		t.Fatalf("expected anchor query hydrated from video task, got %+v", stub.lastAnchorQ)
	}

	// 2. 跨账号兜底发送微调指令时自动补全原片 video_url 与锚点信息
	crossSendBody, _ := json.Marshal(map[string]any{
		"prompt":            "增加暖阳逆光",
		"parent_task_id":    "vtask_orig_v1",
		"cross_account_ref": true,
	})
	reqCross := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/muse_backup/muse-chat/send", bytes.NewReader(crossSendBody))
	reqCross.Header.Set("Content-Type", "application/json")
	wCross := httptest.NewRecorder()
	router.ServeHTTP(wCross, reqCross)
	if wCross.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on cross-account send, got %d: %s", wCross.Code, wCross.Body.String())
	}
	if stub.lastSendReq.VideoURL != "/v1/videos/files/vtask_orig_v1" || stub.lastSendReq.AnchorVideoPath != "/workspace/muse video/v1.mp4" || stub.lastSendReq.AnchorPrompt != "秋风落叶小径" {
		t.Fatalf("expected cross-account send enriched with original local video & anchor prompt, got %+v", stub.lastSendReq)
	}

	// 3. 确认定稿 v2 与二次微调 v3，验证原片 v1 保留不覆盖且建立版本链
	confV2Body, _ := json.Marshal(map[string]any{
		"session_id":     "sess-anchor",
		"message_id":     "m13",
		"upstream_seq":   13,
		"local_url":      "/v1/videos/files/muse_chat_v2",
		"prompt":         "秋风落叶小径（增加暖阳逆光）",
		"parent_task_id": "vtask_orig_v1",
	})
	reqConfV2 := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/muse_backup/muse-chat/confirm", bytes.NewReader(confV2Body))
	reqConfV2.Header.Set("Content-Type", "application/json")
	wConfV2 := httptest.NewRecorder()
	router.ServeHTTP(wConfV2, reqConfV2)
	if wConfV2.Code != http.StatusOK {
		t.Fatalf("expected 200 on v2 confirm, got %d: %s", wConfV2.Code, wConfV2.Body.String())
	}
	var confV2Resp struct {
		RegisteredTaskID string     `json:"registered_task_id"`
		RegisteredTask   *VideoTask `json:"registered_task"`
	}
	if err := json.Unmarshal(wConfV2.Body.Bytes(), &confV2Resp); err != nil {
		t.Fatalf("unmarshal v2 confirm resp: %v", err)
	}
	if confV2Resp.RegisteredTask == nil || confV2Resp.RegisteredTask.ParentTaskID != "vtask_orig_v1" || confV2Resp.RegisteredTask.RootTaskID != "vtask_orig_v1" || confV2Resp.RegisteredTask.Revision != 2 {
		t.Fatalf("unexpected v2 provenance task: %+v", confV2Resp.RegisteredTask)
	}

	// 二次微调 v3（基于 v2，且即使 local_url 相同也不得覆盖 v2 或 v1）
	confV3Body, _ := json.Marshal(map[string]any{
		"session_id":     "sess-anchor",
		"message_id":     "m15",
		"upstream_seq":   15,
		"local_url":      "/v1/videos/files/muse_chat_v2",
		"prompt":         "秋风落叶小径（二次微调）",
		"parent_task_id": confV2Resp.RegisteredTaskID,
	})
	reqConfV3 := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/muse_backup/muse-chat/confirm", bytes.NewReader(confV3Body))
	reqConfV3.Header.Set("Content-Type", "application/json")
	wConfV3 := httptest.NewRecorder()
	router.ServeHTTP(wConfV3, reqConfV3)
	if wConfV3.Code != http.StatusOK {
		t.Fatalf("expected 200 on v3 confirm, got %d: %s", wConfV3.Code, wConfV3.Body.String())
	}
	var confV3Resp struct {
		RegisteredTaskID string     `json:"registered_task_id"`
		RegisteredTask   *VideoTask `json:"registered_task"`
	}
	if err := json.Unmarshal(wConfV3.Body.Bytes(), &confV3Resp); err != nil {
		t.Fatalf("unmarshal v3 confirm resp: %v", err)
	}
	if confV3Resp.RegisteredTask == nil || confV3Resp.RegisteredTask.TaskID == confV2Resp.RegisteredTaskID || confV3Resp.RegisteredTask.ParentTaskID != confV2Resp.RegisteredTaskID || confV3Resp.RegisteredTask.RootTaskID != "vtask_orig_v1" || confV3Resp.RegisteredTask.Revision != 3 {
		t.Fatalf("unexpected v3 provenance task: %+v", confV3Resp.RegisteredTask)
	}

	// 验证原片 v1、v2、v3 全部保留在视频任务列表中，且 v3 置顶在最前
	wList := httptest.NewRecorder()
	router.ServeHTTP(wList, httptest.NewRequest(http.MethodGet, "/admin/api/v1/multimodal/video-tasks", nil))
	if wList.Code != http.StatusOK {
		t.Fatalf("expected 200 on video-tasks list, got %d", wList.Code)
	}
	var listResp struct {
		Tasks []VideoTask `json:"tasks"`
		Total int         `json:"total"`
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal video-tasks list: %v", err)
	}
	if listResp.Total != 3 || listResp.Tasks[0].TaskID != confV3Resp.RegisteredTaskID || listResp.Tasks[2].TaskID != "vtask_orig_v1" {
		t.Fatalf("expected 3 tasks ordered v3 -> v2 -> v1, got %+v", listResp.Tasks)
	}

	// 验证子代任务溯源字段在拉取 anchor-context 时注入 Lineage*
	wChildAnchor := httptest.NewRecorder()
	router.ServeHTTP(wChildAnchor, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/meta_muse/accounts/muse_1/muse-chat/anchor-context?video_task_id=vtask_orig_v1&before_count=1&after_limit=6", nil))
	if wChildAnchor.Code != http.StatusOK {
		t.Fatalf("expected 200 on child lineage anchor-context, got %d", wChildAnchor.Code)
	}
	if len(stub.lastAnchorQ.LineageTaskIDs) < 3 {
		t.Fatalf("expected >=3 lineage task IDs hydrated for v1->v2->v3, got %+v", stub.lastAnchorQ.LineageTaskIDs)
	}
}

func TestAdminMuseChatVideoHandlerThreeTierMaterialize(t *testing.T) {
	tmpHome := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpHome, DataRoot: tmpHome, Source: "test"})
	defer config.SetRuntimePaths(prevPaths)

	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(testDB)

	vidDir := filepath.Join(tmpHome, "data", "videos")
	if err := os.MkdirAll(vidDir, 0755); err != nil {
		t.Fatalf("mkdir videos: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vidDir, "vtask_handler_local.mp4"), []byte("LOCAL-HANDLER-MP4"), 0644); err != nil {
		t.Fatalf("write local mp4: %v", err)
	}

	qiniuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("QINIU-HANDLER-MP4"))
	}))
	defer qiniuSrv.Close()

	if err := testDB.Create(&db.VideoTaskRecord{
		ID:                "vtask_handler_local",
		TaskID:            "vtask_handler_local",
		Provider:          "meta_muse",
		Model:             "muse-video",
		Prompt:            "本地视频",
		Status:            "SUCCEEDED",
		VideoURL:          "/v1/videos/files/vtask_handler_local",
		UpstreamAssetPath: "/workspace/muse video/handler_local.mp4",
		CreatedAt:         time.Now(),
	}).Error; err != nil {
		t.Fatalf("create local db record: %v", err)
	}
	if err := testDB.Create(&db.VideoTaskRecord{
		ID:                "vtask_handler_qiniu",
		TaskID:            "vtask_handler_qiniu",
		Provider:          "meta_muse",
		Model:             "muse-video",
		Prompt:            "七牛视频",
		Status:            "SUCCEEDED",
		VideoURL:          "/v1/videos/files/vtask_handler_qiniu",
		StorageURL:        qiniuSrv.URL + "/storage/videos/vtask_handler_qiniu.mp4",
		UpstreamAssetPath: "/workspace/muse video/handler_qiniu.mp4",
		CreatedAt:         time.Now(),
	}).Error; err != nil {
		t.Fatalf("create qiniu db record: %v", err)
	}

	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{}
	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, provider.NewChatGPTProvider(pool, proxyPool, cfg, nil))

	museProv := provider.NewMetaMuseProvider(nil, "")
	_, _ = museProv.ImportCredentials(provider.ImportRequest{
		CredentialType: "cookie",
		Tokens:         []string{"tier@example.com----hatch_sess=sess_ok"},
	})
	reg.Register(museProv)

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
	})

	// 1. 本地缓存命中
	bodyLocal, _ := json.Marshal(map[string]any{
		"path": "sandbox://workspace/muse video/handler_local.mp4",
	})
	reqLocal := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/tier@example.com/muse-chat/video", bytes.NewReader(bodyLocal))
	reqLocal.Header.Set("Content-Type", "application/json")
	wLocal := httptest.NewRecorder()
	router.ServeHTTP(wLocal, reqLocal)
	if wLocal.Code != http.StatusOK || !strings.Contains(wLocal.Body.String(), `"source":"local"`) || !strings.Contains(wLocal.Body.String(), "/v1/videos/files/vtask_handler_local") {
		t.Fatalf("expected 200 local source, got %d: %s", wLocal.Code, wLocal.Body.String())
	}

	// 2. 本地缺失、七牛云命中（无需启动 Muse 浏览器）
	bodyQiniu, _ := json.Marshal(map[string]any{
		"path": "/workspace/muse video/handler_qiniu.mp4",
	})
	reqQiniu := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/tier@example.com/muse-chat/video", bytes.NewReader(bodyQiniu))
	reqQiniu.Header.Set("Content-Type", "application/json")
	wQiniu := httptest.NewRecorder()
	router.ServeHTTP(wQiniu, reqQiniu)
	if wQiniu.Code != http.StatusOK || !strings.Contains(wQiniu.Body.String(), `"source":"qiniu"`) || !strings.Contains(wQiniu.Body.String(), "/v1/videos/files/vtask_handler_qiniu") {
		t.Fatalf("expected 200 qiniu source, got %d: %s", wQiniu.Code, wQiniu.Body.String())
	}
}
