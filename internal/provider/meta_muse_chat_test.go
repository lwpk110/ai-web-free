package provider

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/storage"
)

type mockMuseChatTransport struct {
	mu            sync.Mutex
	sessions      []MuseChatSession
	pagesByCursor map[int64][]MuseChatMessage
	hasMoreByCur  map[int64]bool
	fetchCalls    []struct {
		sessionID string
		isPrimary bool
		limit     int
		beforeSeq int64
	}
	sendOutcome  *museChatSendOutcome
	sendErr      error
	materialize  func(video MuseChatVideo) (MuseChatVideo, error)
	closedIDs      []string
	sentRequests   []MuseChatSendRequest
	createSessFn   func(ctx context.Context, sess *metaMuseSession, req MuseCreateSessionRequest) (MuseChatSession, error)
	archiveSessFn  func(ctx context.Context, sess *metaMuseSession, upstreamSessionID string) error
	listWSFilesFn  func(ctx context.Context, sess *metaMuseSession, workspaceDir string) ([]MuseWorkspaceFile, error)
	writeWSFileFn  func(ctx context.Context, sess *metaMuseSession, workspacePath string, data []byte, mimeType string) error
	statWSFileFn   func(ctx context.Context, sess *metaMuseSession, workspacePath string) (*MuseWorkspaceFile, error)
	createdReqs    []MuseCreateSessionRequest
	archivedIDs    []string
	writtenWSFiles map[string][]byte
	seqCounter     int
}

func (m *mockMuseChatTransport) ListSessions(_ context.Context, _ *metaMuseSession) ([]MuseChatSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]MuseChatSession(nil), m.sessions...), nil
}

func (m *mockMuseChatTransport) FetchMessages(_ context.Context, sess *metaMuseSession, sessionID string, isPrimary bool, limit int, beforeSeq int64) ([]MuseChatMessage, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fetchCalls = append(m.fetchCalls, struct {
		sessionID string
		isPrimary bool
		limit     int
		beforeSeq int64
	}{sessionID: sessionID, isPrimary: isPrimary, limit: limit, beforeSeq: beforeSeq})

	msgs := m.pagesByCursor[beforeSeq]
	hasMore := m.hasMoreByCur[beforeSeq]
	if msgs == nil && beforeSeq == 0 {
		var all [][]MuseChatMessage
		for _, p := range m.pagesByCursor {
			all = append(all, p)
		}
		return mergeAndLimitMuseChatMessages(all, sess.SessionID, limit), hasMore, nil
	}
	return mergeAndLimitMuseChatMessages([][]MuseChatMessage{msgs}, sess.SessionID, limit), hasMore, nil
}

func (m *mockMuseChatTransport) SendAndWait(
	_ context.Context,
	_ *metaMuseSession,
	req MuseChatSendRequest,
	_ bool,
	onProgress func(progress int, stage string, partialMsgs []MuseChatMessage),
) (*museChatSendOutcome, error) {
	m.mu.Lock()
	m.sentRequests = append(m.sentRequests, req)
	outcome := m.sendOutcome
	sendErr := m.sendErr
	m.mu.Unlock()

	if onProgress != nil {
		onProgress(55, "Muse 正在生成调整视频...", nil)
	}
	if sendErr != nil {
		return nil, sendErr
	}
	return outcome, nil
}

func (m *mockMuseChatTransport) MaterializeVideo(_ context.Context, sess *metaMuseSession, video MuseChatVideo) (MuseChatVideo, error) {
	if m.materialize != nil {
		return m.materialize(video)
	}
	b64 := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString([]byte("FAKE-MP4-BYTES"))
	saved, _, err := saveMuseChatBase64Video(sess.SessionID, video, b64)
	return saved, err
}

func (m *mockMuseChatTransport) CloseSession(accountID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closedIDs = append(m.closedIDs, accountID)
	return nil
}

func (m *mockMuseChatTransport) CreateSession(ctx context.Context, sess *metaMuseSession, req MuseCreateSessionRequest) (MuseChatSession, error) {
	m.mu.Lock()
	m.createdReqs = append(m.createdReqs, req)
	fn := m.createSessFn
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, sess, req)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seqCounter++
	sid := strings.TrimSpace(req.Kind) + "-sess-" + string(rune('a'+((m.seqCounter-1)%26)))
	if req.IsSideChat {
		sid = "sidechat-" + strings.ReplaceAll(time.Now().UTC().Format("150405.000000"), ".", "") + "-" + string(rune('0'+(m.seqCounter%10)))
	} else {
		sid = "thread-" + strings.ReplaceAll(time.Now().UTC().Format("150405.000000"), ".", "") + "-" + string(rune('0'+(m.seqCounter%10)))
	}
	s := MuseChatSession{
		SessionID:       sid,
		Title:           req.Title,
		IsPrimary:       false,
		IsThread:        true,
		CanSendMessages: true,
	}
	m.sessions = append(m.sessions, s)
	return s, nil
}

func (m *mockMuseChatTransport) ArchiveSession(ctx context.Context, sess *metaMuseSession, upstreamSessionID string) error {
	m.mu.Lock()
	m.archivedIDs = append(m.archivedIDs, upstreamSessionID)
	fn := m.archiveSessFn
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, sess, upstreamSessionID)
	}
	return nil
}

func (m *mockMuseChatTransport) ListWorkspaceFiles(ctx context.Context, sess *metaMuseSession, workspaceDir string) ([]MuseWorkspaceFile, error) {
	m.mu.Lock()
	fn := m.listWSFilesFn
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, sess, workspaceDir)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []MuseWorkspaceFile
	for p, data := range m.writtenWSFiles {
		if workspaceDir == "" || strings.HasPrefix(p, strings.TrimRight(workspaceDir, "/")+"/") || p == workspaceDir {
			out = append(out, MuseWorkspaceFile{
				Path:       p,
				SandboxURI: ToSandboxWorkspaceURI(p),
				Size:       int64(len(data)),
				Synced:     true,
				Source:     MuseWorkspaceSourceNoiseFS,
			})
		}
	}
	return out, nil
}

func (m *mockMuseChatTransport) WriteWorkspaceFile(ctx context.Context, sess *metaMuseSession, workspacePath string, data []byte, mimeType string) error {
	m.mu.Lock()
	fn := m.writeWSFileFn
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, sess, workspacePath, data, mimeType)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.writtenWSFiles == nil {
		m.writtenWSFiles = make(map[string][]byte)
	}
	cp := append([]byte(nil), data...)
	m.writtenWSFiles[normalizeMuseWorkspacePath(workspacePath, "")] = cp
	return nil
}

func (m *mockMuseChatTransport) StatWorkspaceFile(ctx context.Context, sess *metaMuseSession, workspacePath string) (*MuseWorkspaceFile, error) {
	m.mu.Lock()
	fn := m.statWSFileFn
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, sess, workspacePath)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	np := normalizeMuseWorkspacePath(workspacePath, "")
	if data, ok := m.writtenWSFiles[np]; ok {
		return &MuseWorkspaceFile{
			Path:       np,
			SandboxURI: ToSandboxWorkspaceURI(np),
			Size:       int64(len(data)),
			Synced:     true,
			Source:     MuseWorkspaceSourceNoiseFS,
		}, nil
	}
	return nil, os.ErrNotExist
}

func TestParseMuseChatSessionsAndEvents(t *testing.T) {
	rawSessions := []byte(`{
		"sessions": [
			{"session_id":"thread-1","title":"支线对话","is_primary":false,"is_thread":true,"status":"completed","can_send_messages":true,"updated_at_ms":200},
			{"session_id":"main-1","title":"主对话","is_primary":true,"is_thread":false,"status":"completed","can_send_messages":true,"updated_at_ms":100}
		]
	}`)
	sessions, err := parseMuseChatSessionsJSON(rawSessions)
	if err != nil {
		t.Fatalf("parseMuseChatSessionsJSON failed: %v", err)
	}
	if len(sessions) != 2 || !sessions[0].IsPrimary || sessions[0].SessionID != "main-1" {
		t.Fatalf("expected primary session sorted first, got %+v", sessions)
	}

	rawHist := []byte(`{
		"has_more": true,
		"chat_events": [
			{"event_name":"dictation_lifecycle","seq":360},
			{
				"event_name":"message.user",
				"message_id":"u-1",
				"seq":363,
				"role":"user",
				"occurred_at_ms":1700000001000,
				"display_text":"生成赛博朋克雨夜视频"
			},
			{
				"event_name":"message.assistant",
				"message_id":"a-1",
				"seq":368,
				"role":"assistant",
				"occurred_at_ms":1700000002000,
				"display_text":"好的，视频已生成完成",
				"resources":[
					{
						"kind":"video",
						"label":"cyber-5s.mp4",
						"metadata":"{\"path\":\"workspace/muse video/cyber-5s.mp4\",\"size_bytes\":4018413,\"variants\":{\"original\":\"https://vm.metaaivm.com/media/raw/workspace/muse%20video/cyber-5s.mp4\"}}"
					}
				],
				"payload":{"status":"completed","session_id":"main-1"}
			},
			{
				"event_name":"delta.presentation",
				"message_id":"p-1",
				"seq":369,
				"role":"assistant",
				"occurred_at_ms":1700000003000,
				"payload":{
					"session_id":"main-1",
					"fallback_text":"![赛博朋克](sandbox://workspace/muse%20video/cyber-5s.mp4)",
					"data":{
						"videos":[
							{"path":"sandbox://workspace/muse video/cyber-5s.mp4","label":"赛博朋克成片","byte_len":4018413,"variants":{"original":"https://vm.metaaivm.com/media/raw/workspace/muse%20video/cyber-5s.mp4"}}
						]
					}
				}
			}
		]
	}`)

	msgs, hasMore, err := parseMuseChatHistoryJSON(rawHist)
	if err != nil {
		t.Fatalf("parseMuseChatHistoryJSON failed: %v", err)
	}
	if !hasMore {
		t.Fatalf("expected has_more=true")
	}
	if len(msgs) != 3 {
		t.Fatalf("expected 3 parsed messages (dictation filtered), got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "user" || msgs[0].Text != "生成赛博朋克雨夜视频" {
		t.Fatalf("unexpected user message: %+v", msgs[0])
	}
	if len(msgs[1].Videos) != 1 || msgs[1].Videos[0].ByteLen != 4018413 || msgs[1].Status != "completed" {
		t.Fatalf("unexpected assistant resource video message: %+v", msgs[1])
	}
	if len(msgs[2].Videos) != 1 || msgs[2].Videos[0].Label != "赛博朋克成片" {
		t.Fatalf("unexpected presentation video message: %+v", msgs[2])
	}
}

func TestNormalizePathAndPromptHelpers(t *testing.T) {
	if got := normalizeMuseWorkspacePath("sandbox://workspace/muse video/a.mp4", ""); got != "/workspace/muse video/a.mp4" {
		t.Fatalf("unexpected normalized sandbox path: %q", got)
	}
	if got := normalizeMuseWorkspacePath("", "https://vm.metaaivm.com/media/raw/workspace/muse%20video/b.mp4"); got != "/workspace/muse video/b.mp4" {
		t.Fatalf("unexpected normalized url path: %q", got)
	}
	p := buildMuseFollowupPrompt("把镜头拉近\n色调变暗", 5, "16:9", "1080p", true, false)
	if strings.Contains(p, "\n") {
		t.Fatalf("expected single-line followup prompt, got %q", p)
	}
	for _, want := range []string{"把镜头拉近 色调变暗", "5 秒", "16:9", "1080p", "参考图像"} {
		if !strings.Contains(p, want) {
			t.Fatalf("expected %q in %q", want, p)
		}
	}
}

func TestMetaMuseProvider_InteractiveChatWorkflow(t *testing.T) {
	tmpHome := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpHome, DataRoot: tmpHome, Source: "test"})
	defer config.SetRuntimePaths(prevPaths)

	p := NewMetaMuseProvider(nil, "")
	p.skipDB = true
	p.sessions = []*metaMuseSession{
		{
			SessionID: "muse_chat_acct_1",
			Email:     "muse-chat@example.com",
			Cookie:    "hatch_sess=sess_ok; datr=d1",
			Status:    "active",
		},
		{
			SessionID: "muse_chat_disabled",
			Email:     "disabled@example.com",
			Cookie:    "hatch_sess=sess_dis",
			Status:    "disabled",
		},
	}

	mockT := &mockMuseChatTransport{
		sessions: []MuseChatSession{
			{SessionID: "sess-main", Title: "主对话", IsPrimary: true, CanSendMessages: true},
			{SessionID: "sess-thread-2", Title: "短剧分镜", IsPrimary: false, IsThread: true, CanSendMessages: true},
		},
		pagesByCursor: map[int64][]MuseChatMessage{
			0: {
				{MessageID: "m1", Seq: 101, SessionID: "sess-main", Role: "user", Text: "第一条"},
				{MessageID: "m2", Seq: 102, SessionID: "sess-main", Role: "assistant", Text: "第二条", Videos: []MuseChatVideo{{Label: "old.mp4", Path: "workspace/muse video/old.mp4", ByteLen: 2048}}},
				{MessageID: "m3", Seq: 103, SessionID: "sess-main", Role: "user", Text: "第三条"},
			},
		},
		hasMoreByCur: map[int64]bool{0: true},
		sendOutcome: &museChatSendOutcome{
			SessionID: "sess-main",
			NewMessages: []MuseChatMessage{
				{MessageID: "m4", Seq: 104, SessionID: "sess-main", Role: "user", Text: "画面调暗"},
				{MessageID: "m5", Seq: 105, SessionID: "sess-main", Role: "assistant", Text: "已重新生成", Status: "completed", Videos: []MuseChatVideo{{Label: "adjusted.mp4", Path: "workspace/muse video/adjusted.mp4", LocalURL: "/v1/videos/files/muse_chat_adj"}}},
			},
			Videos: []MuseChatVideo{{Label: "adjusted.mp4", Path: "workspace/muse video/adjusted.mp4", LocalURL: "/v1/videos/files/muse_chat_adj"}},
		},
	}
	p.chatTransport = mockT

	// 1. 禁用账号禁止交互
	if _, err := p.FetchMuseChatMessages(context.Background(), "muse_chat_disabled", "", 10, 0, true); err == nil {
		t.Fatalf("expected error for disabled account")
	}

	// 2. 拉取指定条数 (limit=2) 历史消息
	hist, err := p.FetchMuseChatMessages(context.Background(), "muse_chat_acct_1", "", 2, 0, true)
	if err != nil {
		t.Fatalf("FetchMuseChatMessages failed: %v", err)
	}
	if hist.SessionID != "sess-main" || len(hist.Sessions) != 2 || len(hist.Messages) != 2 || hist.Messages[0].Seq != 102 || hist.Messages[1].Seq != 103 || !hist.HasMore || hist.NextCursor != 102 {
		t.Fatalf("unexpected history result: %+v", hist)
	}

	// 3. 空提示词与空媒体校验
	if _, err := p.StartMuseChatSend("muse_chat_acct_1", MuseChatSendRequest{SessionID: "sess-main"}); err == nil {
		t.Fatalf("expected validation error for empty prompt")
	}

	// 4. 在该会话上下文中继续发送调整指令并轮询结果
	task, err := p.StartMuseChatSend("muse_chat_acct_1", MuseChatSendRequest{
		SessionID: "sess-thread-2",
		Prompt:    "画面调暗",
		Duration:  5,
	})
	if err != nil {
		t.Fatalf("StartMuseChatSend failed: %v", err)
	}

	var doneTask *MuseChatSendTask
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := p.GetMuseChatTask("muse_chat_acct_1", task.TaskID)
		if ok && (snap.Status == "SUCCEEDED" || snap.Status == "FAILED") {
			doneTask = snap
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if doneTask == nil || doneTask.Status != "SUCCEEDED" || len(doneTask.Videos) != 1 || doneTask.Videos[0].LocalURL != "/v1/videos/files/muse_chat_adj" {
		t.Fatalf("unexpected send task outcome: %+v", doneTask)
	}

	// 5. 物化历史视频到同源流地址
	matVid, err := p.MaterializeMuseChatVideo(context.Background(), "muse_chat_acct_1", MuseChatVideo{
		Label: "old.mp4",
		Path:  "workspace/muse video/old.mp4",
	})
	if err != nil {
		t.Fatalf("MaterializeMuseChatVideo failed: %v", err)
	}
	if !strings.HasPrefix(matVid.LocalURL, "/v1/videos/files/muse_chat_") {
		t.Fatalf("expected materialized local_url, got %+v", matVid)
	}
	cachedFile := filepath.Join(tmpHome, "data", "videos", strings.TrimPrefix(matVid.LocalURL, "/v1/videos/files/")+".mp4")
	if _, err := os.Stat(cachedFile); err != nil {
		t.Fatalf("expected cached mp4 file at %s: %v", cachedFile, err)
	}

	// 6. 确认完成调整并关闭会话
	confirmRes, err := p.ConfirmMuseChat(context.Background(), "muse_chat_acct_1", MuseChatConfirmRequest{
		SessionID: "sess-thread-2",
		MessageID: "m5",
		VideoPath: "workspace/muse video/old.mp4",
		Label:     "old.mp4",
	})
	if err != nil {
		t.Fatalf("ConfirmMuseChat failed: %v", err)
	}
	if !confirmRes.OK || !confirmRes.SessionClosed || confirmRes.Video == nil || confirmRes.Video.LocalURL != matVid.LocalURL {
		t.Fatalf("unexpected ConfirmMuseChat result: %+v", confirmRes)
	}
	if len(mockT.closedIDs) != 1 || mockT.closedIDs[0] != "muse_chat_acct_1" {
		t.Fatalf("expected CloseSession called for muse_chat_acct_1, got %+v", mockT.closedIDs)
	}

	// 7. 传输错误时异步任务应如实标记为 FAILED 并记录 Error
	mockT.mu.Lock()
	mockT.sendErr = errors.New("noise rpc timeout")
	mockT.mu.Unlock()
	errTask, err := p.StartMuseChatSend("muse_chat_acct_1", MuseChatSendRequest{
		SessionID: "sess-main",
		Prompt:    "重试一下",
	})
	if err != nil {
		t.Fatalf("StartMuseChatSend for error case failed: %v", err)
	}
	var failedTask *MuseChatSendTask
	failDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(failDeadline) {
		snap, ok := p.GetMuseChatTask("muse_chat_acct_1", errTask.TaskID)
		if ok && (snap.Status == "SUCCEEDED" || snap.Status == "FAILED") {
			failedTask = snap
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if failedTask == nil || failedTask.Status != "FAILED" || !strings.Contains(failedTask.Error, "noise rpc timeout") {
		t.Fatalf("expected FAILED task with noise rpc timeout, got %+v", failedTask)
	}
}

func TestBuildMuseFollowupPromptWithAnchor(t *testing.T) {
	got := buildMuseFollowupPromptWithAnchor("把主角表情改成微笑\n镜头稍微推近", 5, "16:9", "1080p", false, false, museFollowupAnchor{
		VideoPath:      "sandbox://workspace/muse video/clip_01.mp4",
		MessageID:      "msg-anchor-1",
		Seq:            42,
		VidID:          "VID-ANCHOR01",
		OriginalPrompt: "秋日落叶小径慢镜头",
	})
	if strings.Contains(got, "\n") {
		t.Fatalf("anchored prompt must be single-line, got %q", got)
	}
	for _, want := range []string{
		"[锚定视频微调]",
		`/workspace/muse video/clip_01.mp4`,
		"#42",
		"msg-anchor-1",
		"VID-ANCHOR01",
		"秋日落叶小径慢镜头",
		"把主角表情改成微笑 镜头稍微推近",
		"严禁误改或替换同会话中的其他短片",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in anchored prompt %q", want, got)
		}
	}

	crossGot := buildMuseFollowupPromptWithAnchor("色调偏暖一些", 5, "", "", false, false, museFollowupAnchor{
		VideoPath:       "/workspace/muse video/old_clip.mp4",
		OriginalPrompt:  "雨夜霓虹",
		HasRefVideo:     true,
		CrossAccountRef: true,
	})
	for _, want := range []string{"[锚定参考视频微调]", "上传的参考视频文件", "色调偏暖一些"} {
		if !strings.Contains(crossGot, want) {
			t.Fatalf("expected %q in cross-account prompt %q", want, crossGot)
		}
	}
}

func TestFetchMuseChatAnchorContext_DualWindowNoiseFilterAndFuzzyFallback(t *testing.T) {
	tmpHome := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpHome, DataRoot: tmpHome, Source: "test"})
	defer config.SetRuntimePaths(prevPaths)

	baseMs := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	p := NewMetaMuseProvider(nil, "")
	p.skipDB = true
	p.sessions = []*metaMuseSession{
		{
			SessionID: "muse_anchor_acct",
			Email:     "anchor@example.com",
			Cookie:    "hatch_sess=sess_ok",
			Status:    "active",
		},
	}

	msgs := []MuseChatMessage{
		{MessageID: "m1", Seq: 1, SessionID: "sess-main", Role: "user", Text: "无关历史开场", CreatedAtMs: baseMs - 600000},
		{MessageID: "m2", Seq: 2, SessionID: "sess-main", Role: "assistant", Text: "你好", CreatedAtMs: baseMs - 590000},
		{MessageID: "m3", Seq: 3, SessionID: "sess-main", Role: "user", Text: "上传参考图准备生成古风雨夜"},
		{MessageID: "m4", Seq: 4, SessionID: "sess-main", Role: "user", Text: "请在“muse video”工作空间中完成本次视频生成。画面要求：古风雨夜剑客立于竹林（注意：请在生成完成后的文字回复中必须原样包含视频ID：VID-TARGET01）", CreatedAtMs: baseMs - 10000},
		{MessageID: "m5", Seq: 5, SessionID: "sess-main", Role: "assistant", Text: "已生成 VID-TARGET01", CreatedAtMs: baseMs, Videos: []MuseChatVideo{{Label: "bamboo.mp4", Path: "workspace/muse video/bamboo_v1.mp4", ByteLen: 3000000}}},
		// 后续微调 1
		{MessageID: "m6", Seq: 6, SessionID: "sess-main", Role: "user", Text: "[锚定视频微调] 请仅针对本会话中指定的目标短片（视频文件 \"/workspace/muse video/bamboo_v1.mp4\"，消息序号 #5）：把雨点加大", CreatedAtMs: baseMs + 20000},
		{MessageID: "m7", Seq: 7, SessionID: "sess-main", Role: "assistant", Text: "已加大雨势", Videos: []MuseChatVideo{{Label: "bamboo_v2.mp4", Path: "workspace/muse video/bamboo_v2.mp4", ByteLen: 3200000}}},
		// 穿插的无关短片噪音
		{MessageID: "m8", Seq: 8, SessionID: "sess-main", Role: "user", Text: "请在“muse video”工作空间中完成本次视频生成。画面要求：太空飞船穿越星云（注意：请在生成完成后的文字回复中必须原样包含视频ID：VID-OTHER99）", CreatedAtMs: baseMs + 40000},
		{MessageID: "m9", Seq: 9, SessionID: "sess-main", Role: "assistant", Text: "已生成 VID-OTHER99", Videos: []MuseChatVideo{{Label: "space.mp4", Path: "workspace/muse video/space.mp4", ByteLen: 4000000}}},
		// 后续微调 2..4（基于锚点继续微调，含 reply_to_message_id 链式继承）
		{MessageID: "m10", Seq: 10, SessionID: "sess-main", Role: "user", Text: "[锚定视频微调] 请仅针对本会话中指定的目标短片（视频文件 \"/workspace/muse video/bamboo_v2.mp4\"）：镜头缓慢推进", CreatedAtMs: baseMs + 60000},
		{MessageID: "m11", Seq: 11, SessionID: "sess-main", Role: "assistant", ReplyToMessageID: "m10", Text: "已推进镜头", Videos: []MuseChatVideo{{Label: "bamboo_v3.mp4", Path: "workspace/muse video/bamboo_v3.mp4"}}},
		{MessageID: "m12", Seq: 12, SessionID: "sess-main", Role: "user", ReplyToMessageID: "m11", Text: "再把灯笼光效调暖一点"},
		{MessageID: "m13", Seq: 13, SessionID: "sess-main", Role: "assistant", ReplyToMessageID: "m12", Text: "已调暖光效"},
		{MessageID: "m14", Seq: 14, SessionID: "sess-main", Role: "user", ReplyToMessageID: "m13", Text: "再加一点雾气"},
		{MessageID: "m15", Seq: 15, SessionID: "sess-main", Role: "assistant", ReplyToMessageID: "m14", Text: "已加雾气", Videos: []MuseChatVideo{{Label: "bamboo_v4.mp4", Path: "workspace/muse video/bamboo_v4.mp4"}}},
	}

	p.chatTransport = &mockMuseChatTransport{
		sessions: []MuseChatSession{
			{SessionID: "sess-main", Title: "主对话", IsPrimary: true, CanSendMessages: true},
		},
		pagesByCursor: map[int64][]MuseChatMessage{
			0: msgs,
		},
	}

	// 1. 精确锚定 + 双段窗口（前 3 条 + 锚点 m5 + 过滤 m8/m9 无关短片 + 后续最新 6 条）
	res, err := p.FetchMuseChatAnchorContext(context.Background(), "muse_anchor_acct", MuseAnchorContextQuery{
		UpstreamSeq:       5,
		UpstreamAssetPath: "/workspace/muse video/bamboo_v1.mp4",
		VidID:             "VID-TARGET01",
		BeforeCount:       3,
		AfterLimit:        6,
		IncludeSessions:   true,
	})
	if err != nil {
		t.Fatalf("FetchMuseChatAnchorContext failed: %v", err)
	}
	if !res.AnchorFound || res.AnchorMessageID != "m5" || res.AnchorSeq != 5 {
		t.Fatalf("unexpected anchor metadata: %+v", res)
	}
	if res.FilteredNoiseCount < 2 {
		t.Fatalf("expected unrelated VID-OTHER99 turn filtered (>=2), got %d", res.FilteredNoiseCount)
	}
	// 期望窗口：仅保留配对触发词 m4 (前1) + m5 (锚点) + m7,m10..m15 中的最新6条 (m10..m15)，前置 m1..m3 与异片 m8/m9 均被严格过滤
	if res.BeforeCount != 1 {
		t.Fatalf("expected BeforeCount=1 (only paired user prompt m4), got %d", res.BeforeCount)
	}
	if len(res.Messages) != 8 {
		t.Fatalf("expected 8 messages (1 paired user + 1 anchor + 6 after), got %d", len(res.Messages))
	}
	if res.Messages[0].MessageID != "m4" || res.Messages[1].MessageID != "m5" || res.Messages[7].MessageID != "m15" {
		t.Fatalf("unexpected window boundaries: first=%s anchor=%s last=%s", res.Messages[0].MessageID, res.Messages[1].MessageID, res.Messages[7].MessageID)
	}
	for _, m := range res.Messages {
		if m.MessageID == "m1" || m.MessageID == "m2" || m.MessageID == "m3" || m.MessageID == "m8" || m.MessageID == "m9" {
			t.Fatalf("unrelated noise message %s leaked into anchor window", m.MessageID)
		}
	}

	// 2. 情形 A：老记录缺少 upstream_seq / upstream_asset_path，按原 Prompt 与创建时间模糊匹配
	fuzzyRes, err := p.FetchMuseChatAnchorContext(context.Background(), "muse_anchor_acct", MuseAnchorContextQuery{
		Prompt:      "古风雨夜剑客立于竹林",
		CreatedAtMs: baseMs + 5000,
		BeforeCount: 2,
		AfterLimit:  6,
	})
	if err != nil {
		t.Fatalf("fuzzy FetchMuseChatAnchorContext failed: %v", err)
	}
	if !fuzzyRes.AnchorFound || fuzzyRes.MatchMethod != "fuzzy_prompt_time" || fuzzyRes.AnchorMessageID != "m5" {
		t.Fatalf("expected fuzzy_prompt_time matching m5, got %+v", fuzzyRes)
	}

	// 3. 情形 B：本地相对视频路径 /v1/videos/files/... 解析支持（跨账号续调上传参考原片）
	vidDir := filepath.Join(tmpHome, "data", "videos")
	if mkErr := os.MkdirAll(vidDir, 0755); mkErr != nil {
		t.Fatalf("mkdir videos: %v", mkErr)
	}
	localVid := filepath.Join(vidDir, "vtask_ref_01.mp4")
	if wErr := os.WriteFile(localVid, []byte("FAKE_MP4_DATA"), 0644); wErr != nil {
		t.Fatalf("write local video: %v", wErr)
	}
	resolvedPath, cleanup, prepErr := prepareMuseReferenceMediaFile(context.Background(), "/v1/videos/files/vtask_ref_01", ".mp4")
	if prepErr != nil {
		t.Fatalf("prepareMuseReferenceMediaFile failed for local video: %v", prepErr)
	}
	defer cleanup()
	if resolvedPath != localVid {
		t.Fatalf("expected resolved local video path %q, got %q", localVid, resolvedPath)
	}
}

func TestFetchMuseChatAnchorContext_StrictFilteringAndIndexSyncNoise(t *testing.T) {
	tmpHome := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpHome, DataRoot: tmpHome, Source: "test"})
	defer config.SetRuntimePaths(prevPaths)

	p := NewMetaMuseProvider(nil, "")
	p.skipDB = true
	p.sessions = []*metaMuseSession{
		{
			SessionID: "muse_strict_acct",
			Email:     "strict@example.com",
			Cookie:    "hatch_sess=sess_ok",
			Status:    "active",
		},
	}

	msgs := []MuseChatMessage{
		{MessageID: "u-prev", Seq: 10, SessionID: "sess-main", Role: "user", Text: "生成第5条：萧惊鸿雪夜独行"},
		{MessageID: "a-prev", Seq: 11, SessionID: "sess-main", Role: "assistant", Text: "已生成第5条 VID-PREV5555", Videos: []MuseChatVideo{{Label: "prev5.mp4", Path: "/workspace/muse video/prev5.mp4"}}},
		{MessageID: "a-sync-prev", Seq: 12, SessionID: "sess-main", Role: "assistant", Text: "顺手同步一下：萧惊鸿这条新片段已经加进 “muse video” 里的片段索引了，就是第 5 条 — 10 秒 — VID-PREV5555"},
		// 目标锚点轮次（第 6 条）
		{MessageID: "u-target", Seq: 13, SessionID: "sess-main", Role: "user", Text: "请在“muse video”工作空间中完成本次视频生成。画面要求：萧惊鸿跃马扬鞭冲破雨幕（注意：请在生成完成后的文字回复中必须原样包含视频ID：VID-1A12E245）"},
		{MessageID: "a-target", Seq: 14, SessionID: "sess-main", Role: "assistant", ReplyToMessageID: "u-target", Text: "已生成片段 VID-1A12E245", Videos: []MuseChatVideo{{Label: "clip6.mp4", Path: "/workspace/muse video/clip6.mp4"}}},
		{MessageID: "a-sync-after", Seq: 15, SessionID: "sess-main", Role: "assistant", ReplyToMessageID: "u-target", Text: "顺手同步一下：萧惊鸿这条新片段已经加进 “muse video” 里的片段索引了，就是第 6 条 — 10 秒 — VID-1A12E245"},
		// 后续无关轮次（无 VID 且无锚点引用）
		{MessageID: "u-other-novid", Seq: 16, SessionID: "sess-main", Role: "user", Text: "帮我再把第7条角色定妆照的旁白写一下"},
		{MessageID: "a-other-novid", Seq: 17, SessionID: "sess-main", Role: "assistant", Text: "好的，第7条旁白草稿如下：……"},
		// 后续针对其他短片的锚定微调
		{MessageID: "u-other-anchor", Seq: 18, SessionID: "sess-main", Role: "user", Text: "[锚定视频微调] 请仅针对本会话中指定的目标短片（视频文件 \"/workspace/muse video/prev5.mp4\"，消息序号 #11）：雪再下大一点"},
		{MessageID: "a-other-anchor", Seq: 19, SessionID: "sess-main", Role: "assistant", ReplyToMessageID: "u-other-anchor", Text: "已微调第5条", Videos: []MuseChatVideo{{Label: "prev5_v2.mp4", Path: "/workspace/muse video/prev5_v2.mp4"}}},
		// 真正针对本条锚定视频的微调轮次 1（引用锚点路径）
		{MessageID: "u-refine-1", Seq: 20, SessionID: "sess-main", Role: "user", Text: "[锚定视频微调] 请仅针对本会话中指定的目标短片（视频文件 \"/workspace/muse video/clip6.mp4\"）：马蹄溅起更多水花"},
		{MessageID: "a-refine-1", Seq: 21, SessionID: "sess-main", Role: "assistant", ReplyToMessageID: "u-refine-1", Text: "已强化水花飞溅效果", Videos: []MuseChatVideo{{Label: "clip6_v2.mp4", Path: "/workspace/muse video/clip6_v2.mp4"}}},
		// 真正针对本条锚定视频的微调轮次 2（通过 reply_to 链路继承）
		{MessageID: "u-refine-2", Seq: 22, SessionID: "sess-main", Role: "user", ReplyToMessageID: "a-refine-1", Text: "镜头再压低一点"},
		{MessageID: "a-refine-2", Seq: 23, SessionID: "sess-main", Role: "assistant", ReplyToMessageID: "u-refine-2", Text: "已压低机位", Videos: []MuseChatVideo{{Label: "clip6_v3.mp4", Path: "/workspace/muse video/clip6_v3.mp4"}}},
		// 后续再次出现的索引汇总
		{MessageID: "a-summary-tail", Seq: 24, SessionID: "sess-main", Role: "assistant", Text: "片段索引汇总：第5条 VID-PREV5555；第6条 VID-1A12E245"},
	}

	p.chatTransport = &mockMuseChatTransport{
		sessions: []MuseChatSession{{SessionID: "sess-main", Title: "主对话", IsPrimary: true, CanSendMessages: true}},
		pagesByCursor: map[int64][]MuseChatMessage{
			0: msgs,
		},
	}

	res, err := p.FetchMuseChatAnchorContext(context.Background(), "muse_strict_acct", MuseAnchorContextQuery{
		UpstreamMsgID:     "a-target",
		UpstreamSeq:       14,
		UpstreamAssetPath: "/workspace/muse video/clip6.mp4",
		VidID:             "VID-1A12E245",
		BeforeCount:       3,
		AfterLimit:        10,
	})
	if err != nil {
		t.Fatalf("FetchMuseChatAnchorContext failed: %v", err)
	}

	wantIDs := []string{"u-target", "a-target", "u-refine-1", "a-refine-1", "u-refine-2", "a-refine-2"}
	if len(res.Messages) != len(wantIDs) {
		gotIDs := make([]string, 0, len(res.Messages))
		for _, m := range res.Messages {
			gotIDs = append(gotIDs, m.MessageID)
		}
		t.Fatalf("expected messages %v, got %v", wantIDs, gotIDs)
	}
	for i, want := range wantIDs {
		if res.Messages[i].MessageID != want {
			t.Fatalf("messages[%d] = %s, want %s", i, res.Messages[i].MessageID, want)
		}
	}
	if res.BeforeCount != 1 {
		t.Fatalf("expected BeforeCount=1, got %d", res.BeforeCount)
	}
	if res.FilteredNoiseCount != 9 {
		t.Fatalf("expected FilteredNoiseCount=9 (3 pre-anchor + 6 post-anchor noise), got %d", res.FilteredNoiseCount)
	}
}

func TestMuseChatVideoThreeTierPriority(t *testing.T) {
	tmpHome := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpHome, DataRoot: tmpHome, Source: "test"})
	defer config.SetRuntimePaths(prevPaths)

	prevDB := db.GetDB()
	memDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(memDB)
	defer db.SetDB(prevDB)

	// 模拟远程七牛存储 HTTP 服务
	qiniuHits := 0
	qiniuMissing := false
	qiniuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		qiniuHits++
		if qiniuMissing {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("QINIU-MP4-PAYLOAD"))
	}))
	defer qiniuSrv.Close()

	// 在数据库登记 2 个视频任务记录
	if err := memDB.Create(&db.VideoTaskRecord{
		ID:                "vtask_local_1",
		TaskID:            "vtask_local_1",
		Provider:          "meta_muse",
		Model:             "muse-video",
		Prompt:            "本地已缓存片段",
		Status:            "SUCCEEDED",
		VideoURL:          "/v1/videos/files/vtask_local_1",
		StorageURL:        qiniuSrv.URL + "/storage/videos/vtask_local_1.mp4",
		UpstreamMsgID:     "msg-local",
		UpstreamAssetPath: "workspace/muse video/local_clip.mp4",
		CreatedAt:         time.Now(),
	}).Error; err != nil {
		t.Fatalf("create local record: %v", err)
	}
	if err := memDB.Create(&db.VideoTaskRecord{
		ID:                "vtask_qiniu_2",
		TaskID:            "vtask_qiniu_2",
		Provider:          "meta_muse",
		Model:             "muse-video",
		Prompt:            "仅七牛云已存片段",
		Status:            "SUCCEEDED",
		VideoURL:          "/v1/videos/files/vtask_qiniu_2",
		StorageURL:        qiniuSrv.URL + "/storage/videos/vtask_qiniu_2.mp4",
		UpstreamMsgID:     "msg-qiniu",
		UpstreamAssetPath: "workspace/muse video/qiniu_clip.mp4",
		CreatedAt:         time.Now(),
	}).Error; err != nil {
		t.Fatalf("create qiniu record: %v", err)
	}

	// 写入 Priority 1 的本地文件 data/videos/vtask_local_1.mp4
	vidDir := filepath.Join(tmpHome, "data", "videos")
	if err := os.MkdirAll(vidDir, 0755); err != nil {
		t.Fatalf("mkdir videos: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vidDir, "vtask_local_1.mp4"), []byte("LOCAL-MP4-BYTES"), 0644); err != nil {
		t.Fatalf("write local mp4: %v", err)
	}

	museCalls := 0
	p := NewMetaMuseProvider(nil, "")
	p.skipDB = true
	p.sessions = []*metaMuseSession{
		{
			SessionID: "muse_tier_acct",
			Email:     "tier@example.com",
			Cookie:    "hatch_sess=sess_ok",
			Status:    "active",
		},
	}
	p.chatTransport = &mockMuseChatTransport{
		sessions: []MuseChatSession{{SessionID: "sess-main", Title: "主对话", IsPrimary: true, CanSendMessages: true}},
		pagesByCursor: map[int64][]MuseChatMessage{
			0: {
				{MessageID: "msg-local", Seq: 1, Role: "assistant", Text: "本地视频", Videos: []MuseChatVideo{{Label: "local_clip.mp4", Path: "sandbox://workspace/muse video/local_clip.mp4"}}},
				{MessageID: "msg-qiniu", Seq: 2, Role: "assistant", Text: "七牛视频", Videos: []MuseChatVideo{{Label: "qiniu_clip.mp4", Path: "/workspace/muse video/qiniu_clip.mp4"}}},
				{MessageID: "msg-muse", Seq: 3, Role: "assistant", Text: "Muse视频", Videos: []MuseChatVideo{{Label: "muse_clip.mp4", Path: "workspace/muse video/muse_only.mp4"}}},
			},
		},
		materialize: func(video MuseChatVideo) (MuseChatVideo, error) {
			museCalls++
			b64 := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString([]byte("MUSE-MP4-BYTES"))
			saved, _, saveErr := saveMuseChatBase64Video("muse_tier_acct", video, b64)
			return saved, saveErr
		},
	}

	// A. 拉取历史消息列表：应自动命中本地缓存与七牛云，Muse 仅保留空地址，且全过程不调用七牛下载或 Muse 浏览器
	hist, err := p.FetchMuseChatMessages(context.Background(), "muse_tier_acct", "", 10, 0, false)
	if err != nil {
		t.Fatalf("FetchMuseChatMessages failed: %v", err)
	}
	if len(hist.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(hist.Messages))
	}
	vLocal := hist.Messages[0].Videos[0]
	if vLocal.LocalURL != "/v1/videos/files/vtask_local_1" || vLocal.Source != "local" || vLocal.TaskID != "vtask_local_1" {
		t.Fatalf("expected Priority 1 local hit for vLocal, got %+v", vLocal)
	}
	vQiniu := hist.Messages[1].Videos[0]
	if vQiniu.LocalURL != qiniuSrv.URL+"/storage/videos/vtask_qiniu_2.mp4" || vQiniu.Source != "qiniu" || vQiniu.TaskID != "vtask_qiniu_2" {
		t.Fatalf("expected Priority 2 qiniu hit for vQiniu, got %+v", vQiniu)
	}
	vMuse := hist.Messages[2].Videos[0]
	if vMuse.LocalURL != "" || vMuse.Source != "" {
		t.Fatalf("expected Priority 3 muse_only video unmaterialized on list, got %+v", vMuse)
	}
	if qiniuHits != 0 || museCalls != 0 {
		t.Fatalf("FetchMuseChatMessages should not trigger remote downloads or Muse browser, got qiniuHits=%d museCalls=%d", qiniuHits, museCalls)
	}

	// B. MaterializeMuseChatVideo：
	// 1) 本地命中：不走七牛，不走 Muse
	res1, err := p.MaterializeMuseChatVideo(context.Background(), "muse_tier_acct", MuseChatVideo{
		Path: "sandbox://workspace/muse video/local_clip.mp4",
	})
	if err != nil || res1.LocalURL != "/v1/videos/files/vtask_local_1" || res1.Source != "local" {
		t.Fatalf("Materialize Tier 1 local mismatch: res=%+v err=%v", res1, err)
	}
	if qiniuHits != 0 || museCalls != 0 {
		t.Fatalf("Tier 1 hit must not call Qiniu or Muse, got qiniuHits=%d museCalls=%d", qiniuHits, museCalls)
	}

	// 2) 本地缺失 + 七牛命中：走七牛并回填本地，不走 Muse
	res2, err := p.MaterializeMuseChatVideo(context.Background(), "muse_tier_acct", MuseChatVideo{
		Path: "/workspace/muse video/qiniu_clip.mp4",
	})
	if err != nil || res2.LocalURL != "/v1/videos/files/vtask_qiniu_2" || res2.Source != "qiniu" {
		t.Fatalf("Materialize Tier 2 qiniu mismatch: res=%+v err=%v", res2, err)
	}
	if qiniuHits != 1 || museCalls != 0 {
		t.Fatalf("Tier 2 hit must call Qiniu once and never Muse, got qiniuHits=%d museCalls=%d", qiniuHits, museCalls)
	}
	if data, rErr := os.ReadFile(filepath.Join(vidDir, "vtask_qiniu_2.mp4")); rErr != nil || string(data) != "QINIU-MP4-PAYLOAD" {
		t.Fatalf("expected Qiniu payload backfilled to local disk, err=%v data=%q", rErr, string(data))
	}

	// 3) 本地缺失 + 七牛无记录：走 Muse 兜底
	res3, err := p.MaterializeMuseChatVideo(context.Background(), "muse_tier_acct", MuseChatVideo{
		Path: "workspace/muse video/muse_only.mp4",
	})
	if err != nil || !strings.HasPrefix(res3.LocalURL, "/v1/videos/files/muse_chat_") || res3.Source != "muse" {
		t.Fatalf("Materialize Tier 3 muse mismatch: res=%+v err=%v", res3, err)
	}
	if museCalls != 1 {
		t.Fatalf("expected Muse fallback called once, got %d", museCalls)
	}

	// 4) 验证 TieredStorageEngine 集成（无 storage_url 但七牛对象已存在时也可命中 Priority 2）
	localStore, err := storage.NewLocalStorageEngine(filepath.Join(tmpHome, "data", "storage"))
	if err != nil {
		t.Fatalf("NewLocalStorageEngine failed: %v", err)
	}
	qiniuClient := storage.NewQiniuClient(storage.QiniuConfig{
		AccessKey: "ak",
		SecretKey: "sk",
		Bucket:    "bucket",
		Domain:    strings.TrimPrefix(qiniuSrv.URL, "http://"),
	})
	// 删除 vtask_qiniu_2 本地回填文件并用 TieredStorageEngine 测试 Read 回填
	_ = os.Remove(filepath.Join(vidDir, "vtask_qiniu_2.mp4"))
	qiniuMissing = false
	tiered := storage.NewTieredStorageEngine(localStore, qiniuClient)
	p.SetStorageEngine(tiered)
	resTiered, err := p.MaterializeMuseChatVideo(context.Background(), "muse_tier_acct", MuseChatVideo{
		Path: "/workspace/muse video/qiniu_clip.mp4",
	})
	if err != nil || resTiered.LocalURL != "/v1/videos/files/vtask_qiniu_2" || resTiered.Source != "qiniu" || museCalls != 1 {
		t.Fatalf("expected TieredStorageEngine Priority 2 hit without Muse call, res=%+v err=%v museCalls=%d", resTiered, err, museCalls)
	}
}

func TestFetchMuseChatAnchorContext_PoisonedSavedMetaOverriddenByVidID(t *testing.T) {
	tmpHome := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpHome, DataRoot: tmpHome, Source: "test"})
	defer config.SetRuntimePaths(prevPaths)

	const (
		sessMain   = "9f26ec22-7ff2-400d-9b11-05035d5b3e8b"
		teacupMsg  = "01a2547b-7881-7ea7-8231-138483d398e0"
		teacupPath = "sandbox://workspace/muse video/teacup-glance-lock-v2-5s-with-voice.mp4"
		dancePath  = "sandbox://workspace/muse video/modern-suit-dance-10s.mp4"
	)

	p := NewMetaMuseProvider(nil, "")
	p.skipDB = true
	p.sessions = []*metaMuseSession{
		{
			SessionID: "muse_acct_1",
			Email:     "fusions-carbons-2d@icloud.com",
			Cookie:    "hatch_sess=sess_ok",
			Status:    "active",
		},
	}

	msgs := []MuseChatMessage{
		{MessageID: "u-teacup", Seq: 683, SessionID: sessMain, Role: "user", Text: "生成5秒抿茶眼神杀视频（VID-OLD55555）"},
		{MessageID: teacupMsg, Seq: 684, SessionID: sessMain, Role: "assistant", Text: "抿茶眼神杀锁定版v2 5秒带配音版", Videos: []MuseChatVideo{{Label: "抿茶眼神杀锁定版v2 5秒带配音版", Path: teacupPath}}},
		{MessageID: "u-dance", Seq: 685, SessionID: sessMain, Role: "user", Text: "以参考图片作为首帧生成10秒舞蹈视频（VID-BC4AC0E1）"},
		{MessageID: "a-dance", Seq: 687, SessionID: sessMain, Role: "assistant", ReplyToMessageID: "u-dance", Text: "已生成舞蹈视频 VID-BC4AC0E1", Videos: []MuseChatVideo{{Label: "现代舞蹈 10秒", Path: dancePath}}},
	}

	p.chatTransport = &mockMuseChatTransport{
		sessions: []MuseChatSession{{SessionID: sessMain, Title: "主对话", IsPrimary: true, CanSendMessages: true}},
		pagesByCursor: map[int64][]MuseChatMessage{
			0: msgs,
		},
	}

	res, err := p.FetchMuseChatAnchorContext(context.Background(), "muse_acct_1", MuseAnchorContextQuery{
		SessionID:         sessMain,
		VideoTaskID:       "vtask_2dcdb40b-33e",
		VidID:             "VID-BC4AC0E1",
		UpstreamMsgID:     teacupMsg,
		UpstreamSeq:       684,
		UpstreamAssetPath: teacupPath,
		Prompt:            "以参考图片作为首帧生成10秒舞蹈视频",
	})
	if err != nil {
		t.Fatalf("FetchMuseChatAnchorContext failed: %v", err)
	}
	if !res.AnchorFound || res.MatchMethod != "vid_id" || res.AnchorMessageID != "a-dance" || res.AnchorSeq != 687 {
		t.Fatalf("expected VID-BC4AC0E1 to override poisoned seq=684 teacup anchor, got %+v", res)
	}
	if res.AnchorVideo == nil || res.AnchorVideo.Path != dancePath {
		t.Fatalf("expected anchor video %q, got %+v", dancePath, res.AnchorVideo)
	}
}
