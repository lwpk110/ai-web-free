package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	historyRes *provider.MuseChatHistoryResult
	sendTask   *provider.MuseChatSendTask
	matVideo   provider.MuseChatVideo
	confirmRes *provider.MuseChatConfirmResult
	closedID   string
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

func (s *stubMuseChatPlugin) StartMuseChatSend(accountID string, req provider.MuseChatSendRequest) (*provider.MuseChatSendTask, error) {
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
