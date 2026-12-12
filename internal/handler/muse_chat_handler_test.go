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
	matVideo           provider.MuseChatVideo
	confirmRes         *provider.MuseChatConfirmResult
	closedID           string
	bindingsRes        *provider.MuseBindingsQueryResult
	lastBindingsFilter db.MuseBindingFilter
	sideChatRes        *provider.MuseCreateSideChatResult
	lastSideChatReq    provider.MuseCreateSideChatRequest
	archiveBindingRes  *db.MuseSessionBindingRecord
	archiveUpstream    bool
	lastArchiveID      string
	lastArchiveReason  string
	rolloverRes        *provider.MuseRolloverResult
	lastRolloverID     string
	lastRolloverReason string
	wsFilesRes         *provider.MuseWorkspaceListResult
	lastWSScopeKey     string
	lastWSDir          string
	wsSyncRes          *provider.MuseSyncResult
	lastWSSyncReq      provider.MuseSyncRequest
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

func (s *stubMuseChatPlugin) ListMuseBindings(ctx context.Context, accountID string, filter db.MuseBindingFilter) (*provider.MuseBindingsQueryResult, error) {
	s.lastBindingsFilter = filter
	if s.bindingsRes != nil {
		return s.bindingsRes, nil
	}
	return s.MetaMuseProvider.ListMuseBindings(ctx, accountID, filter)
}

func (s *stubMuseChatPlugin) CreateMuseSideChat(ctx context.Context, accountID string, req provider.MuseCreateSideChatRequest) (*provider.MuseCreateSideChatResult, error) {
	s.lastSideChatReq = req
	if s.sideChatRes != nil {
		return s.sideChatRes, nil
	}
	return s.MetaMuseProvider.CreateMuseSideChat(ctx, accountID, req)
}

func (s *stubMuseChatPlugin) ArchiveMuseBinding(ctx context.Context, accountID, bindingID, reason string) (*db.MuseSessionBindingRecord, bool, error) {
	s.lastArchiveID = bindingID
	s.lastArchiveReason = reason
	if s.archiveBindingRes != nil {
		return s.archiveBindingRes, s.archiveUpstream, nil
	}
	return s.MetaMuseProvider.ArchiveMuseBinding(ctx, accountID, bindingID, reason)
}

func (s *stubMuseChatPlugin) RolloverMuseBinding(ctx context.Context, accountID, bindingID, reason string) (*provider.MuseRolloverResult, error) {
	s.lastRolloverID = bindingID
	s.lastRolloverReason = reason
	if s.rolloverRes != nil {
		return s.rolloverRes, nil
	}
	return s.MetaMuseProvider.RolloverMuseBinding(ctx, accountID, bindingID, reason)
}

func (s *stubMuseChatPlugin) ListMuseWorkspaceFiles(ctx context.Context, accountID, scopeKey, workspaceDir string) (*provider.MuseWorkspaceListResult, error) {
	s.lastWSScopeKey = scopeKey
	s.lastWSDir = workspaceDir
	if s.wsFilesRes != nil {
		return s.wsFilesRes, nil
	}
	return s.MetaMuseProvider.ListMuseWorkspaceFiles(ctx, accountID, scopeKey, workspaceDir)
}

func (s *stubMuseChatPlugin) SyncMuseWorkspaceAssets(ctx context.Context, accountID string, req provider.MuseSyncRequest) (*provider.MuseSyncResult, error) {
	s.lastWSSyncReq = req
	if s.wsSyncRes != nil {
		return s.wsSyncRes, nil
	}
	return s.MetaMuseProvider.SyncMuseWorkspaceAssets(ctx, accountID, req)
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

func TestAdminMuseChatADR0028BindingsAndWorkspaceEndpoints(t *testing.T) {
	testDB, err := db.InitDB(filepath.Join(t.TempDir(), "handler-adr0028.db"))
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	prevDB := db.GetDB()
	db.SetDB(testDB)
	t.Cleanup(func() {
		db.SetDB(prevDB)
		if sqlDB, err := testDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{}
	reg := provider.NewRegistry()
	provider.RegisterDefaultProviders(reg, provider.NewChatGPTProvider(pool, proxyPool, cfg, nil))

	stub := &stubMuseChatPlugin{
		MetaMuseProvider: provider.NewMetaMuseProvider(nil, ""),
		bindingsRes: &provider.MuseBindingsQueryResult{
			ScopeKey:        "drama:s1:ep01",
			WorkspaceDir:    "/workspace/drama/s1/ep01",
			ProtocolMode:    provider.MuseProtocolModeNativeSideChat,
			ProtocolLevel:   "L1",
			ManifestVersion: 2,
			Master: &db.MuseSessionBindingRecord{
				ID:           "msb_master_1",
				ScopeKey:     "drama:s1:ep01",
				Role:         "master",
				Status:       "active",
				Generation:   1,
				WorkspaceDir: "/workspace/drama/s1/ep01",
			},
			RolloverChain: []db.MuseSessionBindingRecord{
				{ID: "msb_master_1", Role: "master", Status: "active", Generation: 1},
			},
			SideChats: []db.MuseSessionBindingRecord{
				{ID: "msb_sc_1", Role: "sidechat", ShotID: "shot-1", Status: "active", Generation: 1},
			},
		},
		sideChatRes: &provider.MuseCreateSideChatResult{
			Binding: &db.MuseSessionBindingRecord{
				ID:                "msb_sc_2",
				ScopeKey:          "drama:s1:ep01",
				SeriesID:          "s1",
				EpisodeID:         "ep01",
				ShotID:            "shot-1",
				Role:              "sidechat",
				Status:            "active",
				UpstreamSessionID: "up_sc_2",
				WorkspaceDir:      "/workspace/drama/s1/ep01",
			},
			Session:           provider.MuseChatSession{SessionID: "up_sc_2", Title: "Shot 1 v2", IsThread: true, CanSendMessages: true},
			ProtocolMode:      provider.MuseProtocolModeNativeSideChat,
			ProtocolLevel:     "L1",
			ManifestPath:      "/workspace/drama/s1/ep01/manifest.md",
			ManifestVersion:   2,
			SeedWorkspaceRefs: []string{"sandbox://workspace/drama/s1/ep01/manifest.md"},
		},
		archiveBindingRes: &db.MuseSessionBindingRecord{
			ID:            "msb_sc_1",
			Role:          "sidechat",
			Status:        "archived",
			ArchiveReason: "manual_clean",
		},
		archiveUpstream: true,
		rolloverRes: &provider.MuseRolloverResult{
			OldBinding:      &db.MuseSessionBindingRecord{ID: "msb_master_1", Status: "rolled_over", Generation: 1},
			NewBinding:      &db.MuseSessionBindingRecord{ID: "msb_master_2", Status: "active", Generation: 2},
			Reason:          "manual_ops",
			ManifestVersion: 3,
		},
		wsFilesRes: &provider.MuseWorkspaceListResult{
			WorkspaceDir:    "/workspace/drama/s1/ep01",
			SandboxDir:      "sandbox://workspace/drama/s1/ep01",
			Source:          provider.MuseWorkspaceSourceNoiseFS,
			ProtocolLevel:   "L1",
			ManifestVersion: 3,
			Files: []provider.MuseWorkspaceFile{
				{Path: "/workspace/drama/s1/ep01/manifest.md", SandboxURI: "sandbox://workspace/drama/s1/ep01/manifest.md", Name: "manifest.md", Group: "manifest", Synced: true},
			},
		},
		confirmRes: &provider.MuseChatConfirmResult{
			OK:                 true,
			AccountEmail:       "muse@meta.local",
			SessionID:          "up_sc_2",
			MessageID:          "m9",
			SessionClosed:      true,
			ArchivedSideChat:   true,
			FinalWorkspacePath: "sandbox://workspace/drama/s1/ep01/finals/shot-1_final_v2.mp4",
			ManifestVersion:    3,
			Binding: &db.MuseSessionBindingRecord{
				ID:           "msb_sc_2",
				ScopeKey:     "drama:s1:ep01",
				SeriesID:     "s1",
				EpisodeID:    "ep01",
				ShotID:       "shot-1",
				Role:         "sidechat",
				Status:       "archived",
				WorkspaceDir: "/workspace/drama/s1/ep01",
			},
			Video: &provider.MuseChatVideo{
				Label:    "shot-1定稿.mp4",
				Path:     "/workspace/drama/s1/ep01/finals/shot-1_final_v2.mp4",
				LocalURL: "/v1/videos/files/vtask_sc2_final",
				ByteLen:  4096000,
			},
			Message: "已确认最终视频结果并完成本轮交互，旁聊已自动归档",
		},
	}
	reg.Register(stub)

	vh := NewVideoHandler(reg, nil)
	parentTask := vh.RegisterConfirmedMuseVideoWithProvenance(MuseConfirmedVideoParams{
		TaskID:           "vtask_parent_shot1",
		Prompt:           "镜头1初版",
		LocalURL:         "/v1/videos/files/vtask_parent_shot1",
		SeriesID:         "s1",
		ProjectID:        "proj_1",
		EpisodeID:        "ep01",
		ShotID:           "shot-1",
		MuseWorkspaceDir: "/workspace/drama/s1/ep01",
		AssetPath:        "/workspace/drama/s1/ep01/finals/shot-1_final_v1.mp4",
	})
	if parentTask == nil {
		t.Fatalf("failed to seed parent video task")
	}

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
	})

	// 1. GET .../bindings
	wBind := httptest.NewRecorder()
	router.ServeHTTP(wBind, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/meta_muse/accounts/acct_1/muse-chat/bindings?scope_key=drama:s1:ep01&include_archived=true", nil))
	if wBind.Code != http.StatusOK || !strings.Contains(wBind.Body.String(), `"msb_master_1"`) || !stub.lastBindingsFilter.IncludeArchived {
		t.Fatalf("unexpected bindings response: code=%d body=%s filter=%+v", wBind.Code, wBind.Body.String(), stub.lastBindingsFilter)
	}

	// 2. POST .../sidechats (带 parent_task_id 自动补全作用域字段)
	scBody, _ := json.Marshal(map[string]any{
		"parent_task_id": "vtask_parent_shot1",
		"force_new":      true,
	})
	reqSC := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/acct_1/muse-chat/sidechats", bytes.NewReader(scBody))
	reqSC.Header.Set("Content-Type", "application/json")
	wSC := httptest.NewRecorder()
	router.ServeHTTP(wSC, reqSC)
	if wSC.Code != http.StatusOK || !strings.Contains(wSC.Body.String(), `"msb_sc_2"`) {
		t.Fatalf("unexpected create sidechat response: code=%d body=%s", wSC.Code, wSC.Body.String())
	}
	if stub.lastSideChatReq.SeriesID != "s1" || stub.lastSideChatReq.ShotID != "shot-1" || stub.lastSideChatReq.SeedVideoPath != "/workspace/drama/s1/ep01/finals/shot-1_final_v1.mp4" {
		t.Fatalf("expected sidechat req hydrated from parent_task_id, got %+v", stub.lastSideChatReq)
	}

	// 3. POST .../bindings/:bindingID/archive
	archBody, _ := json.Marshal(map[string]any{"reason": "manual_clean"})
	reqArch := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/acct_1/muse-chat/bindings/msb_sc_1/archive", bytes.NewReader(archBody))
	reqArch.Header.Set("Content-Type", "application/json")
	wArch := httptest.NewRecorder()
	router.ServeHTTP(wArch, reqArch)
	if wArch.Code != http.StatusOK || stub.lastArchiveID != "msb_sc_1" || stub.lastArchiveReason != "manual_clean" {
		t.Fatalf("unexpected archive binding response: code=%d body=%s id=%q reason=%q", wArch.Code, wArch.Body.String(), stub.lastArchiveID, stub.lastArchiveReason)
	}

	// 4. POST .../bindings/:bindingID/rollover
	rollBody, _ := json.Marshal(map[string]any{"reason": "manual_ops"})
	reqRoll := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/acct_1/muse-chat/bindings/msb_master_1/rollover", bytes.NewReader(rollBody))
	reqRoll.Header.Set("Content-Type", "application/json")
	wRoll := httptest.NewRecorder()
	router.ServeHTTP(wRoll, reqRoll)
	if wRoll.Code != http.StatusOK || !strings.Contains(wRoll.Body.String(), `"msb_master_2"`) || stub.lastRolloverID != "msb_master_1" {
		t.Fatalf("unexpected rollover binding response: code=%d body=%s", wRoll.Code, wRoll.Body.String())
	}

	// 5. GET .../workspace/files
	wFiles := httptest.NewRecorder()
	router.ServeHTTP(wFiles, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/meta_muse/accounts/acct_1/muse-chat/workspace/files?scope_key=drama:s1:ep01", nil))
	if wFiles.Code != http.StatusOK || !strings.Contains(wFiles.Body.String(), `"manifest.md"`) || stub.lastWSScopeKey != "drama:s1:ep01" {
		t.Fatalf("unexpected workspace files response: code=%d body=%s", wFiles.Code, wFiles.Body.String())
	}

	// 6. POST .../confirm 联动旁聊自动归档并将 muse_binding_id / muse_workspace_dir / shot_id 写入视频任务
	confBody, _ := json.Marshal(map[string]any{
		"binding_id":     "msb_sc_2",
		"parent_task_id": "vtask_parent_shot1",
		"local_url":      "/v1/videos/files/vtask_sc2_final",
	})
	reqConf := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/acct_1/muse-chat/confirm", bytes.NewReader(confBody))
	reqConf.Header.Set("Content-Type", "application/json")
	wConf := httptest.NewRecorder()
	router.ServeHTTP(wConf, reqConf)
	if wConf.Code != http.StatusOK {
		t.Fatalf("unexpected confirm response: code=%d body=%s", wConf.Code, wConf.Body.String())
	}
	var confResp struct {
		RegisteredTask *VideoTask `json:"registered_task"`
	}
	if err := json.Unmarshal(wConf.Body.Bytes(), &confResp); err != nil {
		t.Fatalf("unmarshal confirm resp: %v", err)
	}
	if confResp.RegisteredTask == nil ||
		confResp.RegisteredTask.MuseBindingID != "msb_sc_2" ||
		confResp.RegisteredTask.MuseSessionRole != "sidechat" ||
		confResp.RegisteredTask.MuseWorkspaceDir != "/workspace/drama/s1/ep01" ||
		confResp.RegisteredTask.SeriesID != "s1" ||
		confResp.RegisteredTask.ShotID != "shot-1" {
		t.Fatalf("expected ADR-0028 binding metadata on confirmed VideoTask, got %+v", confResp.RegisteredTask)
	}

	// 7. POST .../workspace/sync 显式按需懒同步端点
	stub.wsSyncRes = &provider.MuseSyncResult{
		AccountID:       "acct_1",
		ScopeKey:        "drama:s1:ep01",
		WorkspaceDir:    "/workspace/drama/s1/ep01",
		ManifestPath:    "sandbox://workspace/drama/s1/ep01/manifest.md",
		ManifestVersion: 4,
		Synced: []provider.MuseWorkspaceFile{
			{Path: "/workspace/drama/s1/ep01/refs/char_c1_a1b2c3d4.png", SandboxURI: "sandbox://workspace/drama/s1/ep01/refs/char_c1_a1b2c3d4.png", Synced: true, VaultAssetID: "va_c1"},
		},
		Skipped:         []provider.MuseWorkspaceFile{},
		FallbackUploads: []provider.MuseFallbackUpload{},
		ResolvedRefs:    []string{"sandbox://workspace/drama/s1/ep01/refs/char_c1_a1b2c3d4.png"},
	}
	syncBody, _ := json.Marshal(map[string]any{
		"scope_key":       "drama:s1:ep01",
		"vault_asset_ids": []string{"va_c1"},
	})
	reqSync := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/meta_muse/accounts/acct_1/muse-chat/workspace/sync", bytes.NewReader(syncBody))
	reqSync.Header.Set("Content-Type", "application/json")
	wSync := httptest.NewRecorder()
	router.ServeHTTP(wSync, reqSync)
	if wSync.Code != http.StatusOK || !strings.Contains(wSync.Body.String(), `"va_c1"`) || stub.lastWSSyncReq.ScopeKey != "drama:s1:ep01" {
		t.Fatalf("unexpected workspace/sync response: code=%d body=%s req=%+v", wSync.Code, wSync.Body.String(), stub.lastWSSyncReq)
	}
}
