package provider

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/config"

	"github.com/chromedp/chromedp"
	"github.com/google/uuid"
)

const (
	defaultMuseChatLimit    = 20
	maxMuseChatLimit        = 200
	museChatIdleTTL         = 10 * time.Minute
	museChatSendWaitTimeout = 300 * time.Second
)

// MuseChatSession 表示 Muse 账号下的单个对话会话（主对话或子线程）。
type MuseChatSession struct {
	SessionID       string `json:"session_id"`
	Title           string `json:"title"`
	Snippet         string `json:"snippet,omitempty"`
	IsPrimary       bool   `json:"is_primary"`
	IsThread        bool   `json:"is_thread"`
	Archived        bool   `json:"archived,omitempty"`
	Status          string `json:"status,omitempty"`
	CanSendMessages bool   `json:"can_send_messages"`
	UnreadCount     int    `json:"unread_count,omitempty"`
	CreatedAtMs     int64  `json:"created_at_ms,omitempty"`
	UpdatedAtMs     int64  `json:"updated_at_ms,omitempty"`
}

// MuseChatVideo 表示 Muse 消息中附带的视频产物。
type MuseChatVideo struct {
	Label       string `json:"label,omitempty"`
	Path        string `json:"path,omitempty"`
	OriginalURL string `json:"original_url,omitempty"`
	ByteLen     int64  `json:"byte_len,omitempty"`
	LocalURL    string `json:"local_url,omitempty"`
}

// MuseChatMessage 表示 Muse Chat 中标准化后的一条历史或增量消息。
type MuseChatMessage struct {
	MessageID        string          `json:"message_id"`
	Seq              int64           `json:"seq"`
	SessionID        string          `json:"session_id,omitempty"`
	EventName        string          `json:"event_name,omitempty"`
	Role             string          `json:"role"` // "user" | "assistant" | "system"
	Text             string          `json:"text"`
	Status           string          `json:"status,omitempty"`
	ReplyToMessageID string          `json:"reply_to_message_id,omitempty"`
	CreatedAtMs      int64           `json:"created_at_ms,omitempty"`
	Videos           []MuseChatVideo `json:"videos,omitempty"`
}

// MuseChatHistoryResult 表示按条数拉取 Muse Chat 历史消息的响应结果。
type MuseChatHistoryResult struct {
	AccountID    string            `json:"account_id"`
	AccountEmail string            `json:"account_email,omitempty"`
	SessionID    string            `json:"session_id,omitempty"`
	Limit        int               `json:"limit"`
	HasMore      bool              `json:"has_more"`
	NextCursor   int64             `json:"next_cursor,omitempty"`
	Sessions     []MuseChatSession `json:"sessions,omitempty"`
	Messages     []MuseChatMessage `json:"messages"`
}

// MuseChatSendRequest 表示在指定 Muse Chat 上下文中继续发送调整消息的请求。
type MuseChatSendRequest struct {
	SessionID        string `json:"session_id,omitempty"`
	Prompt           string `json:"prompt"`
	Duration         int    `json:"duration,omitempty"`
	AspectRatio      string `json:"aspect_ratio,omitempty"`
	Resolution       string `json:"resolution,omitempty"`
	ImageURL         string `json:"image_url,omitempty"`
	AudioURL         string `json:"audio_url,omitempty"`
	VideoURL         string `json:"video_url,omitempty"`
	AnchorVideoPath  string `json:"anchor_video_path,omitempty"`
	AnchorVideoLabel string `json:"anchor_video_label,omitempty"`
	AnchorMessageID  string `json:"anchor_message_id,omitempty"`
	AnchorSeq        int64  `json:"anchor_seq,omitempty"`
	AnchorPrompt     string `json:"anchor_prompt,omitempty"`
	AnchorVidID      string `json:"anchor_vid_id,omitempty"`
	ParentTaskID     string `json:"parent_task_id,omitempty"`
	CrossAccountRef  bool   `json:"cross_account_ref,omitempty"`
}

// MuseAnchorContextQuery 描述按视频任务锚点拉取 Muse Chat 双段聚焦上下文的查询参数。
type MuseAnchorContextQuery struct {
	SessionID         string `json:"session_id,omitempty"`
	VideoTaskID       string `json:"video_task_id,omitempty"`
	VidID             string `json:"vid_id,omitempty"`
	UpstreamMsgID     string `json:"upstream_msg_id,omitempty"`
	UpstreamSeq       int64  `json:"upstream_seq,omitempty"`
	UpstreamAssetPath string `json:"upstream_asset_path,omitempty"`
	UpstreamAssetURL  string `json:"upstream_asset_url,omitempty"`
	Prompt            string `json:"prompt,omitempty"`
	CreatedAtMs       int64  `json:"created_at_ms,omitempty"`
	BeforeCount       int    `json:"before_count,omitempty"`
	AfterLimit        int    `json:"after_limit,omitempty"`
	IncludeSessions   bool   `json:"include_sessions"`
}

// MuseAnchorContextResult 表示锚点聚焦双段窗口提取后的会话消息上下文。
type MuseAnchorContextResult struct {
	AccountID          string            `json:"account_id"`
	AccountEmail       string            `json:"account_email,omitempty"`
	SessionID          string            `json:"session_id,omitempty"`
	AnchorFound        bool              `json:"anchor_found"`
	MatchMethod        string            `json:"match_method,omitempty"`
	AnchorMessageID    string            `json:"anchor_message_id,omitempty"`
	AnchorSeq          int64             `json:"anchor_seq,omitempty"`
	AnchorVideo        *MuseChatVideo    `json:"anchor_video,omitempty"`
	BeforeCount        int               `json:"before_count"`
	AfterLimit         int               `json:"after_limit"`
	FilteredNoiseCount int               `json:"filtered_noise_count"`
	HasMoreBefore      bool              `json:"has_more_before"`
	HasMoreAfter       bool              `json:"has_more_after"`
	Sessions           []MuseChatSession `json:"sessions,omitempty"`
	Messages           []MuseChatMessage `json:"messages"`
}

// MuseChatSendTask 表示一次交互式继续对话/调整视频的异步任务状态。
type MuseChatSendTask struct {
	TaskID      string            `json:"task_id"`
	AccountID   string            `json:"account_id"`
	SessionID   string            `json:"session_id,omitempty"`
	Prompt      string            `json:"prompt"`
	Status      string            `json:"status"` // "PENDING" | "RUNNING" | "SUCCEEDED" | "FAILED"
	Progress    int               `json:"progress"`
	StageLabel  string            `json:"stage_label,omitempty"`
	NewMessages []MuseChatMessage `json:"new_messages,omitempty"`
	Videos      []MuseChatVideo   `json:"videos,omitempty"`
	Error       string            `json:"error,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	CompletedAt *time.Time        `json:"completed_at,omitempty"`
}

// MuseChatConfirmRequest 表示用户确认最终调整结果的请求。
type MuseChatConfirmRequest struct {
	SessionID    string `json:"session_id,omitempty"`
	MessageID    string `json:"message_id,omitempty"`
	UpstreamSeq  int64  `json:"upstream_seq,omitempty"`
	VideoPath    string `json:"video_path,omitempty"`
	OriginalURL  string `json:"original_url,omitempty"`
	LocalURL     string `json:"local_url,omitempty"`
	Label        string `json:"label,omitempty"`
	ByteLen      int64  `json:"byte_len,omitempty"`
	Prompt       string `json:"prompt,omitempty"`
	ParentTaskID string `json:"parent_task_id,omitempty"`
	RootTaskID   string `json:"root_task_id,omitempty"`
	Duration     int    `json:"duration,omitempty"`
	AspectRatio  string `json:"aspect_ratio,omitempty"`
	Resolution   string `json:"resolution,omitempty"`
	ImageURL     string `json:"image_url,omitempty"`
	AudioURL     string `json:"audio_url,omitempty"`
	CloseSession *bool  `json:"close_session,omitempty"`
}

// MuseChatConfirmResult 表示确认最终结果并收敛会话的响应。
type MuseChatConfirmResult struct {
	OK            bool           `json:"ok"`
	AccountID     string         `json:"account_id"`
	AccountEmail  string         `json:"account_email,omitempty"`
	SessionID     string         `json:"session_id,omitempty"`
	MessageID     string         `json:"message_id,omitempty"`
	Video         *MuseChatVideo `json:"video,omitempty"`
	SessionClosed bool           `json:"session_closed"`
	Message       string         `json:"message"`
}

type museChatSendOutcome struct {
	SessionID   string
	NewMessages []MuseChatMessage
	Videos      []MuseChatVideo
}

type museChatTransport interface {
	ListSessions(ctx context.Context, sess *metaMuseSession) ([]MuseChatSession, error)
	FetchMessages(ctx context.Context, sess *metaMuseSession, sessionID string, isPrimary bool, limit int, beforeSeq int64) ([]MuseChatMessage, bool, error)
	SendAndWait(ctx context.Context, sess *metaMuseSession, req MuseChatSendRequest, isPrimary bool, onProgress func(progress int, stage string, partialMsgs []MuseChatMessage)) (*museChatSendOutcome, error)
	MaterializeVideo(ctx context.Context, sess *metaMuseSession, video MuseChatVideo) (MuseChatVideo, error)
	CloseSession(accountID string) error
}

type museChatBrowserSession struct {
	mu            sync.Mutex
	accountID     string
	cookieHash    string
	proxy         string
	allocCancel   context.CancelFunc
	browserCancel context.CancelFunc
	ctx           context.Context
	currentRoute  string
	lastUsed      time.Time
}

func (s *museChatBrowserSession) close() {
	if s == nil {
		return
	}
	if s.browserCancel != nil {
		s.browserCancel()
		s.browserCancel = nil
	}
	if s.allocCancel != nil {
		s.allocCancel()
		s.allocCancel = nil
	}
	s.ctx = nil
	s.currentRoute = ""
}

func hashMuseString(val string) string {
	sum := sha256.Sum256([]byte(val))
	return hex.EncodeToString(sum[:])
}

func clampMuseChatLimit(limit int) int {
	if limit <= 0 {
		return defaultMuseChatLimit
	}
	if limit > maxMuseChatLimit {
		return maxMuseChatLimit
	}
	return limit
}

// normalizeMuseWorkspacePath 将 sandbox://workspace/... 或 media/raw/workspace/... 标准化为 /workspace/... 路径。
func normalizeMuseWorkspacePath(rawPath, originalURL string) string {
	p := strings.TrimSpace(rawPath)
	if p == "" && strings.TrimSpace(originalURL) != "" {
		if u, err := url.Parse(strings.TrimSpace(originalURL)); err == nil {
			idx := strings.Index(u.Path, "/workspace/")
			if idx >= 0 {
				if unesc, uErr := url.PathUnescape(u.Path[idx:]); uErr == nil {
					p = unesc
				} else {
					p = u.Path[idx:]
				}
			}
		}
	}
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "sandbox://") {
		p = strings.TrimPrefix(p, "sandbox://")
	}
	p = strings.TrimLeft(p, "/")
	if strings.HasPrefix(p, "home/hatch/workspace/") {
		p = "workspace/" + strings.TrimPrefix(p, "home/hatch/workspace/")
	}
	if strings.HasPrefix(p, "workspace/") {
		return "/" + p
	}
	return "/" + p
}

func museChatVideoCacheID(accountID string, video MuseChatVideo) string {
	key := normalizeMuseWorkspacePath(video.Path, video.OriginalURL)
	if key == "" {
		key = strings.TrimSpace(video.OriginalURL)
	}
	if key == "" {
		key = strings.TrimSpace(video.Label)
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(accountID) + "|" + key))
	return "muse_chat_" + hex.EncodeToString(sum[:])[:16]
}

func lookupLocalMuseChatVideoURL(accountID string, video MuseChatVideo) string {
	if strings.HasPrefix(strings.TrimSpace(video.LocalURL), "/v1/videos/files/") {
		return strings.TrimSpace(video.LocalURL)
	}
	if strings.TrimSpace(video.Path) == "" && strings.TrimSpace(video.OriginalURL) == "" {
		return ""
	}
	cacheID := museChatVideoCacheID(accountID, video)
	localPath := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", cacheID+".mp4"))
	if st, err := os.Stat(localPath); err == nil && !st.IsDir() && st.Size() > 0 {
		return "/v1/videos/files/" + cacheID
	}
	return ""
}

func extractMuseTextFromContent(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var asStr string
	if json.Unmarshal(raw, &asStr) == nil {
		return asStr
	}
	var asArr []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &asArr) == nil && len(asArr) > 0 {
		parts := make([]string, 0, len(asArr))
		for _, item := range asArr {
			if strings.TrimSpace(item.Text) != "" {
				parts = append(parts, item.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	var asObj struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &asObj) == nil && asObj.Text != "" {
		return asObj.Text
	}
	return ""
}

func parseMuseResourceMetadata(raw json.RawMessage) (kind, mimeType, path, originalURL string, byteLen int64) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return
	}
	var unquoted string
	if strings.HasPrefix(trimmed, `"`) && json.Unmarshal(raw, &unquoted) == nil {
		trimmed = strings.TrimSpace(unquoted)
	}
	var meta struct {
		Kind      string `json:"kind"`
		MimeType  string `json:"mime_type"`
		Path      string `json:"path"`
		SizeBytes int64  `json:"size_bytes"`
		ByteLen   int64  `json:"byte_len"`
		Variants  struct {
			Original string `json:"original"`
		} `json:"variants"`
	}
	if json.Unmarshal([]byte(trimmed), &meta) != nil {
		return
	}
	byteLen = meta.SizeBytes
	if byteLen == 0 {
		byteLen = meta.ByteLen
	}
	return strings.TrimSpace(meta.Kind), strings.TrimSpace(meta.MimeType), strings.TrimSpace(meta.Path), strings.TrimSpace(meta.Variants.Original), byteLen
}

func parseMuseChatSessionsJSON(raw []byte) ([]MuseChatSession, error) {
	var envelope struct {
		OK       *bool             `json:"ok"`
		Sessions []MuseChatSession `json:"sessions"`
		Result   *struct {
			Sessions []MuseChatSession `json:"sessions"`
		} `json:"result"`
		Error interface{} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("解析 Muse 会话列表响应失败: %w", err)
	}
	if envelope.OK != nil && !*envelope.OK {
		return nil, fmt.Errorf("Muse 会话列表返回失败: %v", envelope.Error)
	}
	list := envelope.Sessions
	if len(list) == 0 && envelope.Result != nil {
		list = envelope.Result.Sessions
	}
	out := make([]MuseChatSession, 0, len(list))
	for _, s := range list {
		if strings.TrimSpace(s.SessionID) == "" {
			continue
		}
		if strings.TrimSpace(s.Title) == "" {
			if s.IsPrimary {
				s.Title = "主对话 (Primary Chat)"
			} else {
				s.Title = "会话 " + s.SessionID[:min(8, len(s.SessionID))]
			}
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].IsPrimary != out[j].IsPrimary {
			return out[i].IsPrimary
		}
		if out[i].UpdatedAtMs != out[j].UpdatedAtMs {
			return out[i].UpdatedAtMs > out[j].UpdatedAtMs
		}
		if out[i].CreatedAtMs != out[j].CreatedAtMs {
			return out[i].CreatedAtMs > out[j].CreatedAtMs
		}
		return out[i].SessionID < out[j].SessionID
	})
	return out, nil
}

type rawMuseChatEvent struct {
	EventName        string          `json:"event_name"`
	MessageID        string          `json:"message_id"`
	ID               string          `json:"id"`
	Seq              int64           `json:"seq"`
	ChatEventSeq     int64           `json:"chat_event_seq"`
	Role             string          `json:"role"`
	Status           string          `json:"status"`
	DisplayText      string          `json:"display_text"`
	Content          json.RawMessage `json:"content"`
	FallbackText     string          `json:"fallback_text"`
	ReplyToMessageID string          `json:"reply_to_message_id"`
	OccurredAtMs     int64           `json:"occurred_at_ms"`
	CreatedAtMs      int64           `json:"created_at_ms"`
	DisplayUpdatedMs int64           `json:"display_text_updated_at_ms"`
	SessionID        string          `json:"session_id"`
	ChatContext      *struct {
		ChatID string `json:"chat_id"`
	} `json:"chat_context"`
	Resources []struct {
		Kind     string          `json:"kind"`
		Label    string          `json:"label"`
		URI      string          `json:"uri"`
		MimeType string          `json:"mime_type"`
		Metadata json.RawMessage `json:"metadata"`
	} `json:"resources"`
	Transcript *struct {
		Messages []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
	} `json:"transcript"`
	Data *struct {
		FallbackText string `json:"fallback_text"`
		Videos       []struct {
			Path     string `json:"path"`
			Label    string `json:"label"`
			ByteLen  int64  `json:"byte_len"`
			Variants struct {
				Original string `json:"original"`
			} `json:"variants"`
		} `json:"videos"`
	} `json:"data"`
	Payload *rawMuseChatEvent `json:"payload"`
}

func parseSingleMuseChatEvent(ev rawMuseChatEvent) (MuseChatMessage, bool) {
	if ev.EventName == "dictation_lifecycle" {
		return MuseChatMessage{}, false
	}
	p := ev.Payload
	msgID := strings.TrimSpace(ev.MessageID)
	if msgID == "" {
		msgID = strings.TrimSpace(ev.ID)
	}
	if msgID == "" && p != nil {
		msgID = strings.TrimSpace(p.MessageID)
		if msgID == "" {
			msgID = strings.TrimSpace(p.ID)
		}
	}

	seq := ev.Seq
	if seq == 0 {
		seq = ev.ChatEventSeq
	}
	if seq == 0 && p != nil {
		seq = p.Seq
		if seq == 0 {
			seq = p.ChatEventSeq
		}
	}

	sessionID := strings.TrimSpace(ev.SessionID)
	if sessionID == "" && p != nil {
		sessionID = strings.TrimSpace(p.SessionID)
	}
	if sessionID == "" && ev.ChatContext != nil {
		sessionID = strings.TrimSpace(ev.ChatContext.ChatID)
	}
	if sessionID == "" && p != nil && p.ChatContext != nil {
		sessionID = strings.TrimSpace(p.ChatContext.ChatID)
	}

	role := strings.ToLower(strings.TrimSpace(ev.Role))
	if role == "" && p != nil {
		role = strings.ToLower(strings.TrimSpace(p.Role))
	}
	if role == "" {
		switch ev.EventName {
		case "message.user":
			role = "user"
		case "message.assistant", "delta.presentation", "presentation":
			role = "assistant"
		}
	}
	if role == "" {
		role = "assistant"
	}

	status := strings.TrimSpace(ev.Status)
	if status == "" && p != nil {
		status = strings.TrimSpace(p.Status)
	}

	replyTo := strings.TrimSpace(ev.ReplyToMessageID)
	if replyTo == "" && p != nil {
		replyTo = strings.TrimSpace(p.ReplyToMessageID)
	}

	createdAtMs := ev.OccurredAtMs
	if createdAtMs == 0 {
		createdAtMs = ev.CreatedAtMs
	}
	if createdAtMs == 0 && p != nil {
		createdAtMs = p.OccurredAtMs
		if createdAtMs == 0 {
			createdAtMs = p.CreatedAtMs
		}
	}
	if createdAtMs == 0 {
		createdAtMs = ev.DisplayUpdatedMs
	}

	text := strings.TrimSpace(ev.DisplayText)
	if text == "" && p != nil {
		text = strings.TrimSpace(p.DisplayText)
	}
	if text == "" {
		text = strings.TrimSpace(extractMuseTextFromContent(ev.Content))
	}
	if text == "" && p != nil {
		text = strings.TrimSpace(extractMuseTextFromContent(p.Content))
	}
	if text == "" && ev.Transcript != nil {
		var parts []string
		for _, tm := range ev.Transcript.Messages {
			for _, c := range tm.Content {
				if strings.TrimSpace(c.Text) != "" {
					parts = append(parts, c.Text)
				}
			}
		}
		text = strings.TrimSpace(strings.Join(parts, "\n"))
	}
	if text == "" {
		text = strings.TrimSpace(ev.FallbackText)
	}
	if text == "" && p != nil {
		text = strings.TrimSpace(p.FallbackText)
		if text == "" && p.Data != nil {
			text = strings.TrimSpace(p.Data.FallbackText)
		}
	}
	if text == "" && ev.Data != nil {
		text = strings.TrimSpace(ev.Data.FallbackText)
	}

	var videos []MuseChatVideo
	seenVideos := make(map[string]bool)
	addVideo := func(v MuseChatVideo) {
		normPath := normalizeMuseWorkspacePath(v.Path, v.OriginalURL)
		dedupKey := normPath
		if dedupKey == "" {
			dedupKey = strings.TrimSpace(v.OriginalURL)
		}
		if dedupKey == "" {
			return
		}
		if seenVideos[dedupKey] {
			return
		}
		seenVideos[dedupKey] = true
		if v.Path == "" && normPath != "" {
			v.Path = normPath
		}
		videos = append(videos, v)
	}

	resList := ev.Resources
	if len(resList) == 0 && p != nil {
		resList = p.Resources
	}
	for _, r := range resList {
		mKind, mMime, mPath, mOrig, mBytes := parseMuseResourceMetadata(r.Metadata)
		kind := strings.ToLower(strings.TrimSpace(r.Kind))
		if kind == "" {
			kind = strings.ToLower(mKind)
		}
		mime := strings.ToLower(strings.TrimSpace(r.MimeType))
		if mime == "" {
			mime = strings.ToLower(mMime)
		}
		if kind == "video" || strings.HasPrefix(mime, "video/") {
			path := mPath
			if path == "" {
				path = strings.TrimSpace(r.URI)
			}
			addVideo(MuseChatVideo{
				Label:       strings.TrimSpace(r.Label),
				Path:        path,
				OriginalURL: mOrig,
				ByteLen:     mBytes,
			})
		}
	}

	dataBlock := ev.Data
	if dataBlock == nil && p != nil {
		dataBlock = p.Data
	}
	if dataBlock != nil {
		for _, v := range dataBlock.Videos {
			addVideo(MuseChatVideo{
				Label:       strings.TrimSpace(v.Label),
				Path:        strings.TrimSpace(v.Path),
				OriginalURL: strings.TrimSpace(v.Variants.Original),
				ByteLen:     v.ByteLen,
			})
		}
	}

	isMessageEvent := ev.EventName == "message.user" ||
		ev.EventName == "message.assistant" ||
		ev.EventName == "delta.presentation" ||
		ev.EventName == "presentation" ||
		ev.EventName == ""
	if !isMessageEvent && text == "" && len(videos) == 0 {
		return MuseChatMessage{}, false
	}
	if text == "" && len(videos) == 0 {
		return MuseChatMessage{}, false
	}

	return MuseChatMessage{
		MessageID:        msgID,
		Seq:              seq,
		SessionID:        sessionID,
		EventName:        ev.EventName,
		Role:             role,
		Text:             text,
		Status:           status,
		ReplyToMessageID: replyTo,
		CreatedAtMs:      createdAtMs,
		Videos:           videos,
	}, true
}

func parseMuseChatHistoryJSON(raw []byte) ([]MuseChatMessage, bool, error) {
	var envelope struct {
		OK         *bool              `json:"ok"`
		HasMore    bool               `json:"has_more"`
		ChatEvents []rawMuseChatEvent `json:"chat_events"`
		Result     *struct {
			HasMore    bool               `json:"has_more"`
			ChatEvents []rawMuseChatEvent `json:"chat_events"`
		} `json:"result"`
		Error interface{} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, false, fmt.Errorf("解析 Muse chat_events 失败: %w", err)
	}
	if envelope.OK != nil && !*envelope.OK {
		return nil, false, fmt.Errorf("Muse chat.history 返回失败: %v", envelope.Error)
	}
	events := envelope.ChatEvents
	hasMore := envelope.HasMore
	if len(events) == 0 && envelope.Result != nil {
		events = envelope.Result.ChatEvents
		hasMore = envelope.Result.HasMore
	}
	out := make([]MuseChatMessage, 0, len(events))
	for _, ev := range events {
		if msg, ok := parseSingleMuseChatEvent(ev); ok {
			out = append(out, msg)
		}
	}
	return out, hasMore, nil
}

func mergeAndLimitMuseChatMessages(pages [][]MuseChatMessage, accountID string, limit int) []MuseChatMessage {
	seen := make(map[string]bool)
	merged := make([]MuseChatMessage, 0)
	for _, page := range pages {
		for _, m := range page {
			dedupKey := ""
			if m.Seq > 0 {
				dedupKey = fmt.Sprintf("seq:%d:%s", m.Seq, m.MessageID)
			} else if m.MessageID != "" {
				dedupKey = "id:" + m.MessageID
			} else {
				dedupKey = fmt.Sprintf("txt:%s:%d:%s", m.Role, m.CreatedAtMs, m.Text)
			}
			if seen[dedupKey] {
				continue
			}
			seen[dedupKey] = true
			for idx := range m.Videos {
				if m.Videos[idx].LocalURL == "" {
					m.Videos[idx].LocalURL = lookupLocalMuseChatVideoURL(accountID, m.Videos[idx])
				}
			}
			merged = append(merged, m)
		}
	}

	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].Seq != merged[j].Seq {
			return merged[i].Seq < merged[j].Seq
		}
		if merged[i].CreatedAtMs != merged[j].CreatedAtMs {
			return merged[i].CreatedAtMs < merged[j].CreatedAtMs
		}
		return merged[i].MessageID < merged[j].MessageID
	})

	if limit > 0 && len(merged) > limit {
		merged = merged[len(merged)-limit:]
	}
	return merged
}

type museFollowupAnchor struct {
	VideoPath       string
	VideoLabel      string
	MessageID       string
	Seq             int64
	OriginalPrompt  string
	VidID           string
	HasRefVideo     bool
	CrossAccountRef bool
}

func cleanMuseSingleLine(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if maxRunes <= 0 || len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}

func buildMuseFollowupPrompt(prompt string, duration int, aspectRatio, resolution string, hasRefImage, hasRefAudio bool) string {
	return buildMuseFollowupPromptWithAnchor(prompt, duration, aspectRatio, resolution, hasRefImage, hasRefAudio, museFollowupAnchor{})
}

func buildMuseFollowupPromptWithAnchor(prompt string, duration int, aspectRatio, resolution string, hasRefImage, hasRefAudio bool, anchor museFollowupAnchor) string {
	cleanPrompt := cleanMuseSingleLine(prompt)
	var extras []string
	if duration > 0 {
		extras = append(extras, fmt.Sprintf("视频时长 %d 秒", duration))
	}
	if ar := NormalizeVideoAspectRatio(aspectRatio); ar != "" {
		extras = append(extras, fmt.Sprintf("画面比例 %s", ar))
	}
	if res := NormalizeVideoResolution(resolution); res != "" {
		extras = append(extras, fmt.Sprintf("分辨率 %s", res))
	}
	if anchor.HasRefVideo {
		extras = append(extras, "请结合我上传的参考视频执行微调")
	}
	if hasRefImage {
		extras = append(extras, "请结合我上传的参考图像执行调整")
	}
	if hasRefAudio {
		extras = append(extras, "请结合我上传的参考音频执行音画调整")
	}

	normPath := normalizeMuseWorkspacePath(anchor.VideoPath, "")
	cleanLabel := cleanMuseSingleLine(anchor.VideoLabel)
	cleanMsgID := cleanMuseSingleLine(anchor.MessageID)
	cleanOrigPrompt := truncateRunes(cleanMuseSingleLine(anchor.OriginalPrompt), 140)
	cleanVidID := cleanMuseSingleLine(anchor.VidID)

	var anchorRefs []string
	if normPath != "" {
		anchorRefs = append(anchorRefs, fmt.Sprintf("视频文件 %q", normPath))
	} else if cleanLabel != "" {
		anchorRefs = append(anchorRefs, fmt.Sprintf("视频 %q", cleanLabel))
	}
	if anchor.Seq > 0 {
		anchorRefs = append(anchorRefs, fmt.Sprintf("消息序号 #%d", anchor.Seq))
	}
	if cleanMsgID != "" {
		anchorRefs = append(anchorRefs, fmt.Sprintf("消息ID %s", cleanMsgID))
	}
	if cleanVidID != "" {
		anchorRefs = append(anchorRefs, fmt.Sprintf("VID=%s", cleanVidID))
	}
	if cleanOrigPrompt != "" {
		anchorRefs = append(anchorRefs, fmt.Sprintf("原提示词「%s」", cleanOrigPrompt))
	}

	body := cleanPrompt
	if len(extras) > 0 {
		if body == "" {
			body = strings.Join(extras, "，")
		} else {
			body = fmt.Sprintf("%s（%s）", body, strings.Join(extras, "，"))
		}
	}

	if len(anchorRefs) > 0 || anchor.HasRefVideo || anchor.CrossAccountRef {
		refDesc := strings.Join(anchorRefs, "，")
		var prefix string
		if anchor.CrossAccountRef && anchor.HasRefVideo {
			if refDesc != "" {
				prefix = fmt.Sprintf("[锚定参考视频微调] 请严格基于我随本消息上传的参考视频文件（%s）继续微调并生成新视频，保持主体与连续性一致，不要虚构无关画面：", refDesc)
			} else {
				prefix = "[锚定参考视频微调] 请严格基于我随本消息上传的参考视频文件继续微调并生成新视频："
			}
		} else if refDesc != "" {
			prefix = fmt.Sprintf("[锚定视频微调] 请仅针对本会话中指定的目标短片（%s）进行局部微调并重新生成，严禁误改或替换同会话中的其他短片：", refDesc)
		} else {
			prefix = "[锚定视频微调] 请仅针对当前锚定的目标短片进行微调并重新生成："
		}
		if body == "" {
			return prefix
		}
		return prefix + " " + body
	}
	return body
}

var (
	museVidRegex     = regexp.MustCompile(`\bVID-[A-Z0-9]{6,}\b`)
	museWsPathRegex  = regexp.MustCompile(`(?i)(?:sandbox://)?/?workspace/[^\s"'）)]+\.mp4`)
	museSeqTagRegex  = regexp.MustCompile(`消息序号\s*#(\d+)`)
)

func stripMusePromptWrapper(raw string) string {
	s := cleanMuseSingleLine(raw)
	if idx := strings.Index(s, "画面要求："); idx >= 0 {
		s = strings.TrimSpace(s[idx+len("画面要求："):])
		if vIdx := strings.Index(s, "（注意：请在生成完成后的文字回复中"); vIdx >= 0 {
			s = strings.TrimSpace(s[:vIdx])
		}
	}
	if strings.HasPrefix(s, "[锚定") {
		if cIdx := strings.Index(s, "："); cIdx >= 0 {
			s = strings.TrimSpace(s[cIdx+len("："):])
		}
	}
	return s
}

func messageTextMatchesPrompt(candidateText, normTargetPath, targetVid string, targetMsgID string, targetSeq int64) bool {
	if normTargetPath != "" && strings.Contains(strings.ToLower(candidateText), strings.ToLower(normTargetPath)) {
		return true
	}
	if targetVid != "" && strings.Contains(strings.ToUpper(candidateText), strings.ToUpper(targetVid)) {
		return true
	}
	if targetMsgID != "" && strings.Contains(candidateText, targetMsgID) {
		return true
	}
	if targetSeq > 0 && strings.Contains(candidateText, fmt.Sprintf("#%d", targetSeq)) {
		return true
	}
	return false
}

func findMuseAnchorIndex(msgs []MuseChatMessage, q MuseAnchorContextQuery) (int, string) {
	if len(msgs) == 0 {
		return -1, "fallback_latest"
	}

	resolveForwardVideoIdx := func(idx int) int {
		if idx < 0 || idx >= len(msgs) {
			return idx
		}
		if len(msgs[idx].Videos) > 0 || msgs[idx].Role != "user" {
			return idx
		}
		for j := idx + 1; j < len(msgs) && j <= idx+4; j++ {
			if msgs[j].Role == "user" {
				break
			}
			if len(msgs[j].Videos) > 0 {
				return j
			}
		}
		return idx
	}

	targetNormPath := normalizeMuseWorkspacePath(q.UpstreamAssetPath, q.UpstreamAssetURL)
	targetAssetURL := strings.TrimSpace(q.UpstreamAssetURL)
	if targetNormPath != "" || targetAssetURL != "" {
		// 优先同时匹配 message_id 或 seq 的视频消息
		if q.UpstreamMsgID != "" {
			for i, m := range msgs {
				if m.MessageID == q.UpstreamMsgID {
					for _, v := range m.Videos {
						if (targetNormPath != "" && normalizeMuseWorkspacePath(v.Path, v.OriginalURL) == targetNormPath) ||
							(targetAssetURL != "" && strings.TrimSpace(v.OriginalURL) == targetAssetURL) {
							return i, "asset_path"
						}
					}
				}
			}
		}
		if q.UpstreamSeq > 0 {
			for i, m := range msgs {
				if m.Seq == q.UpstreamSeq {
					for _, v := range m.Videos {
						if (targetNormPath != "" && normalizeMuseWorkspacePath(v.Path, v.OriginalURL) == targetNormPath) ||
							(targetAssetURL != "" && strings.TrimSpace(v.OriginalURL) == targetAssetURL) {
							return i, "asset_path"
						}
					}
				}
			}
		}
		for i, m := range msgs {
			for _, v := range m.Videos {
				if (targetNormPath != "" && normalizeMuseWorkspacePath(v.Path, v.OriginalURL) == targetNormPath) ||
					(targetAssetURL != "" && strings.TrimSpace(v.OriginalURL) == targetAssetURL) {
					return i, "asset_path"
				}
			}
		}
	}

	if q.UpstreamSeq > 0 {
		for i, m := range msgs {
			if m.Seq == q.UpstreamSeq {
				return resolveForwardVideoIdx(i), "seq"
			}
		}
	}

	if strings.TrimSpace(q.UpstreamMsgID) != "" {
		targetID := strings.TrimSpace(q.UpstreamMsgID)
		for i, m := range msgs {
			if m.MessageID == targetID {
				return resolveForwardVideoIdx(i), "msg_id"
			}
		}
	}

	if strings.TrimSpace(q.VidID) != "" {
		vid := strings.ToUpper(strings.TrimSpace(q.VidID))
		for i, m := range msgs {
			if len(m.Videos) > 0 && strings.Contains(strings.ToUpper(m.Text), vid) {
				return i, "vid_id"
			}
		}
		for i, m := range msgs {
			if strings.Contains(strings.ToUpper(m.Text), vid) {
				return resolveForwardVideoIdx(i), "vid_id"
			}
		}
	}

	// 情形 A 兜底：老记录缺少 upstream_seq / upstream_asset_path 时，按原 Prompt 与创建时间模糊匹配最相关视频消息
	corePrompt := strings.ToLower(stripMusePromptWrapper(q.Prompt))
	keywords := extractPromptKeywords(corePrompt)
	prefixRunes := []rune(corePrompt)
	prefix := ""
	if len(prefixRunes) >= 4 {
		prefix = string(prefixRunes[:min(12, len(prefixRunes))])
	}

	bestIdx := -1
	bestScore := 0
	var bestDiff int64 = 1<<62 - 1
	lastUserIdx := -1
	lastUserText := ""

	for i, m := range msgs {
		if m.Role == "user" {
			lastUserIdx = i
			lastUserText = strings.ToLower(stripMusePromptWrapper(m.Text))
			continue
		}
		if len(m.Videos) == 0 {
			continue
		}
		combined := strings.ToLower(stripMusePromptWrapper(m.Text))
		if lastUserIdx >= 0 && i-lastUserIdx <= 4 && lastUserText != "" {
			combined = strings.TrimSpace(lastUserText + " " + combined)
		}

		textScore := 0
		if corePrompt != "" && combined != "" {
			if len([]rune(corePrompt)) >= 4 && strings.Contains(combined, corePrompt) {
				textScore += 60
			} else if prefix != "" && strings.Contains(combined, prefix) {
				textScore += 35
			}
			kwHits := 0
			for _, kw := range keywords {
				if kw != "" && strings.Contains(combined, strings.ToLower(kw)) {
					kwHits++
				}
			}
			textScore += min(48, kwHits*12)
		}

		timeScore := 0
		var diffMs int64 = 1<<62 - 1
		if q.CreatedAtMs > 0 && m.CreatedAtMs > 0 {
			diffMs = m.CreatedAtMs - q.CreatedAtMs
			if diffMs < 0 {
				diffMs = -diffMs
			}
			switch {
			case diffMs <= 5*60*1000:
				timeScore = 40
			case diffMs <= 30*60*1000:
				timeScore = 25
			case diffMs <= 2*3600*1000:
				timeScore = 15
			case diffMs <= 24*3600*1000:
				timeScore = 5
			case diffMs > 7*24*3600*1000:
				timeScore = -10
			}
		}

		hasEvidence := textScore > 0 || (q.CreatedAtMs > 0 && diffMs <= 2*3600*1000)
		if !hasEvidence {
			continue
		}
		total := textScore + timeScore
		if total > bestScore || (total == bestScore && diffMs < bestDiff) {
			bestScore = total
			bestDiff = diffMs
			bestIdx = i
		}
	}

	if bestIdx >= 0 {
		return bestIdx, "fuzzy_prompt_time"
	}
	return -1, "fallback_latest"
}

func filterAnchorFollowupMessages(afterMsgs []MuseChatMessage, beforeMsgs []MuseChatMessage, anchorMsg MuseChatMessage, q MuseAnchorContextQuery) ([]MuseChatMessage, int) {
	if len(afterMsgs) == 0 {
		return nil, 0
	}

	knownMsgIDs := make(map[string]bool)
	knownPaths := make(map[string]bool)
	knownSeqs := make(map[int64]bool)

	if anchorMsg.MessageID != "" {
		knownMsgIDs[anchorMsg.MessageID] = true
	}
	if anchorMsg.Seq > 0 {
		knownSeqs[anchorMsg.Seq] = true
	}
	for _, v := range anchorMsg.Videos {
		if np := normalizeMuseWorkspacePath(v.Path, v.OriginalURL); np != "" {
			knownPaths[strings.ToLower(np)] = true
		}
	}
	if np := normalizeMuseWorkspacePath(q.UpstreamAssetPath, q.UpstreamAssetURL); np != "" {
		knownPaths[strings.ToLower(np)] = true
	}

	anchorVid := strings.ToUpper(strings.TrimSpace(q.VidID))
	if anchorVid == "" {
		if m := museVidRegex.FindString(strings.ToUpper(anchorMsg.Text)); m != "" {
			anchorVid = m
		} else {
			for i := len(beforeMsgs) - 1; i >= 0; i-- {
				if m := museVidRegex.FindString(strings.ToUpper(beforeMsgs[i].Text)); m != "" {
					anchorVid = m
					break
				}
			}
		}
	}

	kept := make([]MuseChatMessage, 0, len(afterMsgs))
	filteredCount := 0
	inUnrelatedTurn := false

	for _, m := range afterMsgs {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		upperText := strings.ToUpper(m.Text)
		vidsInMsg := museVidRegex.FindAllString(upperText, -1)

		if role == "user" {
			// 1. 是否显式引用了当前锚点视频链上的任意消息/路径/序号/VID
			explicitAnchorHit := false
			if m.ReplyToMessageID != "" && knownMsgIDs[m.ReplyToMessageID] {
				explicitAnchorHit = true
			}
			if !explicitAnchorHit && anchorVid != "" && strings.Contains(upperText, anchorVid) {
				explicitAnchorHit = true
			}
			if !explicitAnchorHit && anchorMsg.MessageID != "" && strings.Contains(m.Text, anchorMsg.MessageID) {
				explicitAnchorHit = true
			}
			if !explicitAnchorHit {
				for seq := range knownSeqs {
					if seq > 0 && strings.Contains(m.Text, fmt.Sprintf("#%d", seq)) {
						explicitAnchorHit = true
						break
					}
				}
			}
			if !explicitAnchorHit {
				for kp := range knownPaths {
					if kp != "" && strings.Contains(strings.ToLower(m.Text), kp) {
						explicitAnchorHit = true
						break
					}
				}
			}

			if explicitAnchorHit {
				inUnrelatedTurn = false
				if m.MessageID != "" {
					knownMsgIDs[m.MessageID] = true
				}
				if m.Seq > 0 {
					knownSeqs[m.Seq] = true
				}
				kept = append(kept, m)
				continue
			}

			// 2. 是否显式指向了另一个不相关的 VID-* 或另一条锚定视频文件
			targetsOther := false
			for _, v := range vidsInMsg {
				if anchorVid == "" || v != anchorVid {
					targetsOther = true
					break
				}
			}
			if !targetsOther && (strings.Contains(m.Text, "[锚定视频微调]") || strings.Contains(m.Text, "[锚定参考视频微调]")) {
				// 有锚定前缀但既未命中已知路径/序号/MSGID，则检查是否显式指定了其他路径或序号
				if pathMatch := museWsPathRegex.FindString(m.Text); pathMatch != "" {
					np := strings.ToLower(normalizeMuseWorkspacePath(pathMatch, ""))
					if np != "" && !knownPaths[np] {
						targetsOther = true
					}
				}
				if !targetsOther {
					if seqMatch := museSeqTagRegex.FindStringSubmatch(m.Text); len(seqMatch) == 2 {
						var parsedSeq int64
						fmt.Sscanf(seqMatch[1], "%d", &parsedSeq)
						if parsedSeq > 0 && !knownSeqs[parsedSeq] {
							targetsOther = true
						}
					}
				}
			}

			if targetsOther {
				inUnrelatedTurn = true
				filteredCount++
				continue
			}

			if inUnrelatedTurn {
				filteredCount++
				continue
			}

			if m.MessageID != "" {
				knownMsgIDs[m.MessageID] = true
			}
			if m.Seq > 0 {
				knownSeqs[m.Seq] = true
			}
			kept = append(kept, m)
			continue
		}

		// assistant / system 消息
		if m.ReplyToMessageID != "" && knownMsgIDs[m.ReplyToMessageID] {
			inUnrelatedTurn = false
			if m.MessageID != "" {
				knownMsgIDs[m.MessageID] = true
			}
			if m.Seq > 0 {
				knownSeqs[m.Seq] = true
			}
			for _, v := range m.Videos {
				if np := normalizeMuseWorkspacePath(v.Path, v.OriginalURL); np != "" {
					knownPaths[strings.ToLower(np)] = true
				}
			}
			kept = append(kept, m)
			continue
		}

		hasOtherVid := false
		for _, v := range vidsInMsg {
			if anchorVid == "" || v != anchorVid {
				hasOtherVid = true
				break
			}
		}
		if hasOtherVid {
			inUnrelatedTurn = true
			filteredCount++
			continue
		}
		if inUnrelatedTurn {
			filteredCount++
			continue
		}
		if m.MessageID != "" {
			knownMsgIDs[m.MessageID] = true
		}
		if m.Seq > 0 {
			knownSeqs[m.Seq] = true
		}
		for _, v := range m.Videos {
			if np := normalizeMuseWorkspacePath(v.Path, v.OriginalURL); np != "" {
				knownPaths[strings.ToLower(np)] = true
			}
		}
		kept = append(kept, m)
	}

	return kept, filteredCount
}

func extractMuseAnchorWindow(allMsgs []MuseChatMessage, accountID string, q MuseAnchorContextQuery) *MuseAnchorContextResult {
	beforeCount := q.BeforeCount
	if beforeCount <= 0 {
		beforeCount = 3
	}
	if beforeCount > 10 {
		beforeCount = 10
	}
	afterLimit := q.AfterLimit
	if afterLimit <= 0 {
		afterLimit = 6
	}
	if afterLimit > 50 {
		afterLimit = 50
	}

	sorted := mergeAndLimitMuseChatMessages([][]MuseChatMessage{allMsgs}, accountID, 0)
	anchorIdx, matchMethod := findMuseAnchorIndex(sorted, q)
	res := &MuseAnchorContextResult{
		MatchMethod: matchMethod,
		BeforeCount: beforeCount,
		AfterLimit:  afterLimit,
	}

	if anchorIdx < 0 || anchorIdx >= len(sorted) {
		res.AnchorFound = false
		fallbackLimit := beforeCount + 1 + afterLimit
		if len(sorted) > fallbackLimit {
			res.HasMoreBefore = true
			res.Messages = append([]MuseChatMessage(nil), sorted[len(sorted)-fallbackLimit:]...)
		} else {
			res.Messages = append([]MuseChatMessage(nil), sorted...)
		}
		return res
	}

	res.AnchorFound = true
	anchorMsg := sorted[anchorIdx]
	res.AnchorMessageID = anchorMsg.MessageID
	res.AnchorSeq = anchorMsg.Seq
	if len(anchorMsg.Videos) > 0 {
		targetNorm := normalizeMuseWorkspacePath(q.UpstreamAssetPath, q.UpstreamAssetURL)
		picked := anchorMsg.Videos[0]
		if targetNorm != "" {
			for _, v := range anchorMsg.Videos {
				if normalizeMuseWorkspacePath(v.Path, v.OriginalURL) == targetNorm {
					picked = v
					break
				}
			}
		}
		if picked.LocalURL == "" {
			picked.LocalURL = lookupLocalMuseChatVideoURL(accountID, picked)
		}
		cpVid := picked
		res.AnchorVideo = &cpVid
	}

	beforeStart := anchorIdx - beforeCount
	if beforeStart < 0 {
		beforeStart = 0
	} else if beforeStart > 0 {
		res.HasMoreBefore = true
	}
	beforeMsgs := append([]MuseChatMessage(nil), sorted[beforeStart:anchorIdx]...)

	rawAfter := sorted[anchorIdx+1:]
	filteredAfter, filteredCount := filterAnchorFollowupMessages(rawAfter, beforeMsgs, anchorMsg, q)
	res.FilteredNoiseCount = filteredCount

	if len(filteredAfter) > afterLimit {
		res.HasMoreAfter = true
		filteredAfter = filteredAfter[len(filteredAfter)-afterLimit:]
	}

	window := make([]MuseChatMessage, 0, len(beforeMsgs)+1+len(filteredAfter))
	window = append(window, beforeMsgs...)
	window = append(window, anchorMsg)
	window = append(window, filteredAfter...)
	res.Messages = window
	return res
}

func saveMuseChatBase64Video(accountID string, video MuseChatVideo, dataURL string) (MuseChatVideo, int64, error) {
	b64Parts := strings.SplitN(dataURL, ",", 2)
	if len(b64Parts) != 2 {
		return video, 0, fmt.Errorf("视频 Base64 格式解析异常")
	}
	videoBytes, decErr := base64.StdEncoding.DecodeString(b64Parts[1])
	if decErr != nil || len(videoBytes) == 0 {
		if decErr != nil {
			return video, 0, fmt.Errorf("视频二进制解码异常: %w", decErr)
		}
		return video, 0, fmt.Errorf("视频二进制内容为空")
	}

	cacheID := museChatVideoCacheID(accountID, video)
	outDir := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos"))
	_ = os.MkdirAll(outDir, 0755)
	outPath := filepath.Join(outDir, cacheID+".mp4")
	if err := os.WriteFile(outPath, videoBytes, 0644); err != nil {
		return video, 0, fmt.Errorf("持久化视频文件失败: %w", err)
	}
	video.LocalURL = "/v1/videos/files/" + cacheID
	if video.ByteLen == 0 {
		video.ByteLen = int64(len(videoBytes))
	}
	return video, int64(len(videoBytes)), nil
}

// ─── Provider-level API & Warm CDP Transport ──────────────────────────────────

func (p *MetaMuseProvider) getChatTransport() museChatTransport {
	if p.chatTransport != nil {
		return p.chatTransport
	}
	return &cdpMuseChatTransport{provider: p}
}

func (p *MetaMuseProvider) findActiveMuseAccount(id string) (*metaMuseSession, int, error) {
	p.loadFromDatabase()
	p.mu.RLock()
	defer p.mu.RUnlock()

	var target *metaMuseSession
	targetIdx := -1
	for i, s := range p.sessions {
		if s != nil && (s.SessionID == id || strings.EqualFold(s.Email, id)) {
			cp := *s
			target = &cp
			targetIdx = i
			break
		}
	}
	if target == nil {
		return nil, -1, fmt.Errorf("未找到 Muse 账号: %s", id)
	}
	if target.Status == "disabled" || target.Status == "banned" || target.Status == "expired" || target.Status == "error" {
		return nil, -1, fmt.Errorf("该 Muse 账号状态不可用 (%s)，请切换其他活跃账号或重新授权", target.Status)
	}
	if strings.TrimSpace(target.Cookie) == "" || !strings.Contains(target.Cookie, "hatch_sess=") {
		return nil, -1, errors.New("该 Muse 账号缺少核心 hatch_sess Cookie，请先完成授权或更新凭据")
	}
	return target, targetIdx, nil
}

// ListMuseChatSessions 列出指定 Muse 账号下的主对话及子线程会话。
func (p *MetaMuseProvider) ListMuseChatSessions(ctx context.Context, accountID string) ([]MuseChatSession, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, err
	}
	return p.getChatTransport().ListSessions(ctx, sess)
}

// FetchMuseChatMessages 拉取指定 Muse 账号在对应会话下的最近 limit 条历史消息。
func (p *MetaMuseProvider) FetchMuseChatMessages(ctx context.Context, accountID, sessionID string, limit int, beforeSeq int64, includeSessions bool) (*MuseChatHistoryResult, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, err
	}
	limit = clampMuseChatLimit(limit)
	transport := p.getChatTransport()

	var sessions []MuseChatSession
	isPrimary := strings.TrimSpace(sessionID) == ""
	if includeSessions || strings.TrimSpace(sessionID) != "" {
		if listed, sErr := transport.ListSessions(ctx, sess); sErr == nil {
			sessions = listed
			if strings.TrimSpace(sessionID) == "" {
				for _, item := range listed {
					if item.IsPrimary {
						sessionID = item.SessionID
						isPrimary = true
						break
					}
				}
			} else {
				for _, item := range listed {
					if item.SessionID == sessionID {
						isPrimary = item.IsPrimary
						break
					}
				}
			}
		}
	}

	msgs, hasMore, err := transport.FetchMessages(ctx, sess, sessionID, isPrimary, limit, beforeSeq)
	if err != nil {
		return nil, err
	}
	for i := range msgs {
		for j := range msgs[i].Videos {
			if msgs[i].Videos[j].LocalURL == "" {
				msgs[i].Videos[j].LocalURL = lookupLocalMuseChatVideoURL(sess.SessionID, msgs[i].Videos[j])
			}
		}
	}

	var nextCursor int64
	if len(msgs) > 0 && hasMore {
		nextCursor = msgs[0].Seq
	}

	out := &MuseChatHistoryResult{
		AccountID:    sess.SessionID,
		AccountEmail: sess.Email,
		SessionID:    sessionID,
		Limit:        limit,
		HasMore:      hasMore,
		NextCursor:   nextCursor,
		Messages:     msgs,
	}
	if includeSessions {
		out.Sessions = sessions
	}
	return out, nil
}

// FetchMuseChatAnchorContext 按视频任务锚点提取 Muse Chat 双段窗口上下文（锚点前 2~3 条 + 锚点本身 + 后续最新 N 条微调），过滤无关短片噪音并兜底老数据。
func (p *MetaMuseProvider) FetchMuseChatAnchorContext(ctx context.Context, accountID string, query MuseAnchorContextQuery) (*MuseAnchorContextResult, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, err
	}
	transport := p.getChatTransport()
	sessionID := strings.TrimSpace(query.SessionID)
	isPrimary := sessionID == ""

	var sessions []MuseChatSession
	if query.IncludeSessions || sessionID != "" {
		if listed, sErr := transport.ListSessions(ctx, sess); sErr == nil {
			sessions = listed
			if sessionID == "" {
				for _, item := range listed {
					if item.IsPrimary {
						sessionID = item.SessionID
						isPrimary = true
						break
					}
				}
			} else {
				for _, item := range listed {
					if item.SessionID == sessionID {
						isPrimary = item.IsPrimary
						break
					}
				}
			}
		}
	}

	beforeCount := query.BeforeCount
	if beforeCount <= 0 {
		beforeCount = 3
	}
	if beforeCount > 10 {
		beforeCount = 10
	}

	var pages [][]MuseChatMessage
	var cursor int64
	hasOlderPages := false

	for pageIdx := 0; pageIdx < 3; pageIdx++ {
		msgs, pageHasMore, fErr := transport.FetchMessages(ctx, sess, sessionID, isPrimary, 80, cursor)
		if fErr != nil {
			if len(pages) > 0 {
				break
			}
			return nil, fErr
		}
		hasOlderPages = pageHasMore
		if len(msgs) == 0 {
			break
		}
		pages = append(pages, msgs)
		merged := mergeAndLimitMuseChatMessages(pages, sess.SessionID, 0)
		idx, _ := findMuseAnchorIndex(merged, query)
		if idx >= beforeCount || !pageHasMore {
			break
		}
		minSeq := merged[0].Seq
		if minSeq <= 1 || minSeq == cursor {
			break
		}
		cursor = minSeq
	}

	allMsgs := mergeAndLimitMuseChatMessages(pages, sess.SessionID, 0)
	res := extractMuseAnchorWindow(allMsgs, sess.SessionID, query)
	if hasOlderPages {
		res.HasMoreBefore = true
	}
	res.AccountID = sess.SessionID
	res.AccountEmail = sess.Email
	res.SessionID = sessionID
	if query.IncludeSessions {
		res.Sessions = sessions
	}
	for i := range res.Messages {
		for j := range res.Messages[i].Videos {
			if res.Messages[i].Videos[j].LocalURL == "" {
				res.Messages[i].Videos[j].LocalURL = lookupLocalMuseChatVideoURL(sess.SessionID, res.Messages[i].Videos[j])
			}
		}
	}
	return res, nil
}

// StartMuseChatSend 在指定 Muse Chat 上下文中异步发送调整提示词并追踪回复与新视频产物。
func (p *MetaMuseProvider) StartMuseChatSend(accountID string, req MuseChatSendRequest) (*MuseChatSendTask, error) {
	if strings.TrimSpace(req.Prompt) == "" && strings.TrimSpace(req.ImageURL) == "" && strings.TrimSpace(req.AudioURL) == "" && strings.TrimSpace(req.VideoURL) == "" {
		return nil, errors.New("请输入提示词或提供参考媒体")
	}
	sess, sessIdx, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	taskID := "mchat_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	task := &MuseChatSendTask{
		TaskID:     taskID,
		AccountID:  sess.SessionID,
		SessionID:  strings.TrimSpace(req.SessionID),
		Prompt:     strings.TrimSpace(req.Prompt),
		Status:     "RUNNING",
		Progress:   10,
		StageLabel: "准备发送至 Muse Chat...",
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	p.chatTasksMu.Lock()
	if p.chatTasks == nil {
		p.chatTasks = make(map[string]*MuseChatSendTask)
	}
	p.chatTasks[taskID] = task
	p.chatTasksMu.Unlock()

	go p.runMuseChatSendTask(taskID, sess, sessIdx, req)

	cp := *task
	return &cp, nil
}

func (p *MetaMuseProvider) updateMuseChatTask(taskID string, fn func(t *MuseChatSendTask)) {
	p.chatTasksMu.Lock()
	defer p.chatTasksMu.Unlock()
	t, ok := p.chatTasks[taskID]
	if !ok || t == nil {
		return
	}
	fn(t)
	t.UpdatedAt = time.Now()
}

func (p *MetaMuseProvider) runMuseChatSendTask(taskID string, sess *metaMuseSession, sessIdx int, req MuseChatSendRequest) {
	unlock := p.acquireSessionLock(sess.Email)
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), museChatSendWaitTimeout)
	defer cancel()

	transport := p.getChatTransport()
	isPrimary := strings.TrimSpace(req.SessionID) == ""
	if strings.TrimSpace(req.SessionID) != "" {
		if sessions, sErr := transport.ListSessions(ctx, sess); sErr == nil {
			for _, item := range sessions {
				if item.SessionID == req.SessionID {
					isPrimary = item.IsPrimary
					break
				}
			}
		}
	}

	outcome, err := transport.SendAndWait(ctx, sess, req, isPrimary, func(progress int, stage string, partialMsgs []MuseChatMessage) {
		p.updateMuseChatTask(taskID, func(t *MuseChatSendTask) {
			if progress > 0 {
				t.Progress = progress
			}
			if stage != "" {
				t.StageLabel = stage
			}
			if len(partialMsgs) > 0 {
				t.NewMessages = partialMsgs
			}
		})
	})
	if err != nil {
		p.reportStatus(sessIdx, false, false, err.Error())
		p.updateMuseChatTask(taskID, func(t *MuseChatSendTask) {
			now := time.Now()
			t.Status = "FAILED"
			t.StageLabel = "交互失败"
			t.Error = err.Error()
			t.CompletedAt = &now
		})
		return
	}

	p.reportStatus(sessIdx, true, false, "")
	p.updateMuseChatTask(taskID, func(t *MuseChatSendTask) {
		now := time.Now()
		t.Status = "SUCCEEDED"
		t.Progress = 100
		t.StageLabel = "已完成本轮回复"
		if outcome != nil {
			if outcome.SessionID != "" {
				t.SessionID = outcome.SessionID
			}
			t.NewMessages = outcome.NewMessages
			t.Videos = outcome.Videos
		}
		t.CompletedAt = &now
	})
}

// GetMuseChatTask 查询指定交互式发消息任务的实时状态。
func (p *MetaMuseProvider) GetMuseChatTask(accountID, taskID string) (*MuseChatSendTask, bool) {
	p.chatTasksMu.RLock()
	defer p.chatTasksMu.RUnlock()
	t, ok := p.chatTasks[taskID]
	if !ok || t == nil {
		return nil, false
	}
	if accountID != "" && t.AccountID != accountID {
		// 兼容传入 email 作为 accountID
		if sess, _, err := p.findActiveMuseAccount(accountID); err != nil || sess.SessionID != t.AccountID {
			return nil, false
		}
	}
	cp := *t
	if len(t.NewMessages) > 0 {
		cp.NewMessages = append([]MuseChatMessage(nil), t.NewMessages...)
	}
	if len(t.Videos) > 0 {
		cp.Videos = append([]MuseChatVideo(nil), t.Videos...)
	}
	return &cp, true
}

// MaterializeMuseChatVideo 将 Muse 历史消息中的视频缓存为可同源流式播放的 /v1/videos/files/...。
func (p *MetaMuseProvider) MaterializeMuseChatVideo(ctx context.Context, accountID string, video MuseChatVideo) (MuseChatVideo, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return video, err
	}
	if localURL := lookupLocalMuseChatVideoURL(sess.SessionID, video); localURL != "" {
		video.LocalURL = localURL
		return video, nil
	}
	return p.getChatTransport().MaterializeVideo(ctx, sess, video)
}

// ConfirmMuseChat 完成多轮交互调整并确定最终视频结果（必要时缓存视频并释放浏览器会话）。
func (p *MetaMuseProvider) ConfirmMuseChat(ctx context.Context, accountID string, req MuseChatConfirmRequest) (*MuseChatConfirmResult, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, err
	}

	var confirmedVideo *MuseChatVideo
	if strings.TrimSpace(req.LocalURL) != "" || strings.TrimSpace(req.VideoPath) != "" || strings.TrimSpace(req.OriginalURL) != "" {
		cand := MuseChatVideo{
			Label:       strings.TrimSpace(req.Label),
			Path:        strings.TrimSpace(req.VideoPath),
			OriginalURL: strings.TrimSpace(req.OriginalURL),
			ByteLen:     req.ByteLen,
			LocalURL:    strings.TrimSpace(req.LocalURL),
		}
		if cand.LocalURL == "" {
			mat, matErr := p.MaterializeMuseChatVideo(ctx, sess.SessionID, cand)
			if matErr != nil {
				return nil, fmt.Errorf("确认前拉取最终视频失败: %w", matErr)
			}
			cand = mat
		}
		confirmedVideo = &cand
	}

	closeSess := true
	if req.CloseSession != nil {
		closeSess = *req.CloseSession
	}
	closed := false
	if closeSess {
		if err := p.CloseMuseChatSession(sess.SessionID); err == nil {
			closed = true
		}
	}

	msg := "已确认完成 Muse Chat 视频调整"
	if confirmedVideo != nil && confirmedVideo.LocalURL != "" {
		msg = "已确认最终视频结果并完成本轮交互"
	}
	return &MuseChatConfirmResult{
		OK:            true,
		AccountID:     sess.SessionID,
		AccountEmail:  sess.Email,
		SessionID:     strings.TrimSpace(req.SessionID),
		MessageID:     strings.TrimSpace(req.MessageID),
		Video:         confirmedVideo,
		SessionClosed: closed,
		Message:       msg,
	}, nil
}

// CloseMuseChatSession 关闭指定账号的交互式无头 Chrome 会话。
func (p *MetaMuseProvider) CloseMuseChatSession(accountID string) error {
	if p.chatTransport != nil {
		return p.chatTransport.CloseSession(accountID)
	}
	p.chatSessionsMu.Lock()
	defer p.chatSessionsMu.Unlock()
	if p.chatSessions == nil {
		return nil
	}
	if bs, ok := p.chatSessions[accountID]; ok && bs != nil {
		bs.mu.Lock()
		bs.close()
		bs.mu.Unlock()
		delete(p.chatSessions, accountID)
	}
	return nil
}

// ─── cdpMuseChatTransport (Real Headless Chrome + Noise-XX RPC) ─────────────

type cdpMuseChatTransport struct {
	provider *MetaMuseProvider
}

func (t *cdpMuseChatTransport) getOrCreateSession(sess *metaMuseSession) *museChatBrowserSession {
	p := t.provider
	p.chatSessionsMu.Lock()
	defer p.chatSessionsMu.Unlock()

	if p.chatSessions == nil {
		p.chatSessions = make(map[string]*museChatBrowserSession)
	}
	// 顺便清理超时闲置会话，避免长时间挂留无头 Chrome
	now := time.Now()
	for id, existing := range p.chatSessions {
		if id != sess.SessionID && existing != nil && now.Sub(existing.lastUsed) > museChatIdleTTL {
			existing.mu.Lock()
			existing.close()
			existing.mu.Unlock()
			delete(p.chatSessions, id)
		}
	}

	bs, ok := p.chatSessions[sess.SessionID]
	if !ok || bs == nil {
		bs = &museChatBrowserSession{
			accountID: sess.SessionID,
			lastUsed:  now,
		}
		p.chatSessions[sess.SessionID] = bs
	}
	bs.lastUsed = now
	return bs
}

func (t *cdpMuseChatTransport) CloseSession(accountID string) error {
	p := t.provider
	p.chatSessionsMu.Lock()
	defer p.chatSessionsMu.Unlock()
	if p.chatSessions == nil {
		return nil
	}
	if bs, ok := p.chatSessions[accountID]; ok && bs != nil {
		bs.mu.Lock()
		bs.close()
		bs.mu.Unlock()
		delete(p.chatSessions, accountID)
	}
	return nil
}

func buildMuseChatRoutePath(sessionID string, isPrimary bool) string {
	trimmed := strings.TrimSpace(sessionID)
	if trimmed == "" || isPrimary {
		return "/"
	}
	return "/thread/" + url.PathEscape(trimmed)
}

func (t *cdpMuseChatTransport) ensureReadyPage(ctx context.Context, bs *museChatBrowserSession, sess *metaMuseSession, targetPath string) (context.Context, error) {
	if targetPath == "" {
		targetPath = "/"
	}
	cHash := hashMuseString(sess.Cookie)
	targetURL := "https://muse.ai" + targetPath

	// 检查已有会话是否健康且同源同路线
	if bs.ctx != nil && bs.cookieHash == cHash && bs.proxy == sess.Proxy {
		probeCtx, probeCancel := context.WithTimeout(bs.ctx, 5*time.Second)
		readyState, evalErr := chromedp.Run(probeCtx, chromedp.Evaluate[string](`document.readyState || ''`))
		probeCancel()
		if evalErr == nil && readyState != "" {
			if bs.currentRoute != targetPath {
				navCtx, navCancel := context.WithTimeout(bs.ctx, 25*time.Second)
				_, navErr := chromedp.Run(navCtx, chromedp.Navigate(targetURL))
				if navErr == nil {
					ensureMuseProtoHook(navCtx)
					navErr = waitForMuseNoiseReady(navCtx, 20*time.Second)
				}
				navCancel()
				if navErr == nil {
					bs.currentRoute = targetPath
					bs.lastUsed = time.Now()
					return bs.ctx, nil
				}
				bs.close()
			} else {
				ensureMuseProtoHook(bs.ctx)
				waitCtx, waitCancel := context.WithTimeout(bs.ctx, 15*time.Second)
				wErr := waitForMuseNoiseReady(waitCtx, 15*time.Second)
				waitCancel()
				if wErr == nil {
					bs.lastUsed = time.Now()
					return bs.ctx, nil
				}
				bs.close()
			}
		} else {
			bs.close()
		}
	} else if bs.ctx != nil {
		bs.close()
	}

	chromePath, err := resolveChromeExecutable()
	if err != nil {
		return nil, fmt.Errorf("未检测到系统 Chrome 浏览器: %w", err)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chromePath),
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("incognito", true),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("lang", "zh-CN"),
		chromedp.Flag("headless", "new"),
		chromedp.WindowSize(1440, 900),
	)
	if strings.TrimSpace(sess.Proxy) != "" {
		opts = append(opts, chromedp.ProxyServer(sess.Proxy))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	bCtx, bCancel := chromedp.NewContext(allocCtx)

	// 先在 bCtx 本身触发浏览器启动，避免子超时上下文退出时意外销毁 ExecAllocator/Target
	initDone := make(chan struct{})
	initTimedOut := false
	var initMu sync.Mutex
	go func() {
		timer := time.NewTimer(45 * time.Second)
		defer timer.Stop()
		select {
		case <-initDone:
			return
		case <-ctx.Done():
		case <-timer.C:
		}
		initMu.Lock()
		initTimedOut = true
		initMu.Unlock()
		bCancel()
		allocCancel()
	}()
	var initOnce sync.Once
	finishInit := func() bool {
		initOnce.Do(func() { close(initDone) })
		initMu.Lock()
		defer initMu.Unlock()
		return !initTimedOut
	}

	if _, err := chromedp.Run(bCtx, chromedp.Navigate("https://muse.ai/about")); err != nil {
		finishInit()
		bCancel()
		allocCancel()
		return nil, fmt.Errorf("初始化 Muse 页面失败: %w", err)
	}
	injectMuseCookiesToCDP(bCtx, sess.Cookie)
	installMuseProtoHook(bCtx)

	if _, err := chromedp.Run(bCtx, chromedp.Navigate(targetURL)); err != nil {
		finishInit()
		bCancel()
		allocCancel()
		return nil, fmt.Errorf("加载 Muse Chat 页面失败: %w", err)
	}
	ensureMuseProtoHook(bCtx)

	if err := waitForMuseNoiseReady(bCtx, 25*time.Second); err != nil {
		finishInit()
		bCancel()
		allocCancel()
		return nil, err
	}
	if !finishInit() {
		return nil, errors.New("初始化 Muse Chat 会话超时或已取消")
	}

	bs.allocCancel = allocCancel
	bs.browserCancel = bCancel
	bs.ctx = bCtx
	bs.cookieHash = cHash
	bs.proxy = sess.Proxy
	bs.currentRoute = targetPath
	bs.lastUsed = time.Now()
	return bs.ctx, nil
}

func waitForMuseNoiseReady(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		curURL, _ := chromedp.Run(ctx, chromedp.Location())
		if strings.Contains(curURL, "/login") || strings.Contains(curURL, "facebook.com/login") {
			return errors.New("Muse 会话 Cookie 已失效（页面跳转至登录页），请更新 Cookie")
		}
		ready, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](fmt.Sprintf(`(() => {
			const hasInput = document.querySelector(%q) !== null;
			const rt = globalThis.__hatchEarlyGatewayRuntimeState && globalThis.__hatchEarlyGatewayRuntimeState.activeRuntime;
			const snap = rt && typeof rt.getSnapshot === 'function' ? rt.getSnapshot() : null;
			const hasRPC = Boolean(snap && typeof snap.sendRequest === 'function' && (snap.isReady || snap.connectionState === 'connected'));
			return hasInput && hasRPC;
		})()`, museInputSelector)))
		if ready {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("Muse Noise 网关尚未连接就绪，请检查 Cookie 或代理连通性")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(600 * time.Millisecond):
		}
	}
}

func callMuseNoiseRPC(ctx context.Context, bCtx context.Context, method string, params map[string]any) ([]byte, error) {
	if params == nil {
		params = map[string]any{}
	}
	paramsJSON, _ := json.Marshal(params)
	js := fmt.Sprintf(`(async () => {
		const rt = globalThis.__hatchEarlyGatewayRuntimeState && globalThis.__hatchEarlyGatewayRuntimeState.activeRuntime;
		if (!rt || typeof rt.getSnapshot !== 'function') {
			return JSON.stringify({ __rpc_error: 'Muse gateway runtime unavailable' });
		}
		const snap = rt.getSnapshot();
		if (!snap || typeof snap.sendRequest !== 'function') {
			return JSON.stringify({ __rpc_error: 'Muse sendRequest unavailable' });
		}
		try {
			if (!snap.isReady && typeof snap.ensureLiveConnection === 'function') {
				await snap.ensureLiveConnection();
			}
			const res = await snap.sendRequest(%q, %s);
			return JSON.stringify(res);
		} catch (e) {
			return JSON.stringify({ __rpc_error: String(e && e.message ? e.message : e) });
		}
	})()`, method, string(paramsJSON))

	opCtx, cancel := context.WithTimeout(bCtx, 25*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			cancel()
		case <-done:
		}
	}()
	defer close(done)

	raw, err := chromedp.Run(opCtx, chromedp.Evaluate[string](js, chromedp.EvalAwaitPromise))
	if err != nil {
		return nil, err
	}
	var errWrap struct {
		RPCError string `json:"__rpc_error"`
	}
	if json.Unmarshal([]byte(raw), &errWrap) == nil && errWrap.RPCError != "" {
		return nil, errors.New(errWrap.RPCError)
	}
	return []byte(raw), nil
}

func (t *cdpMuseChatTransport) ListSessions(ctx context.Context, sess *metaMuseSession) ([]MuseChatSession, error) {
	bs := t.getOrCreateSession(sess)
	bs.mu.Lock()
	defer bs.mu.Unlock()

	bCtx, err := t.ensureReadyPage(ctx, bs, sess, "/")
	if err != nil {
		return nil, err
	}
	raw, err := callMuseNoiseRPC(ctx, bCtx, "sessions.list", map[string]any{
		"include_peer_sidechats": true,
	})
	if err != nil {
		return nil, err
	}
	return parseMuseChatSessionsJSON(raw)
}

func (t *cdpMuseChatTransport) FetchMessages(ctx context.Context, sess *metaMuseSession, sessionID string, isPrimary bool, limit int, beforeSeq int64) ([]MuseChatMessage, bool, error) {
	bs := t.getOrCreateSession(sess)
	bs.mu.Lock()
	defer bs.mu.Unlock()

	targetPath := buildMuseChatRoutePath(sessionID, isPrimary)
	bCtx, err := t.ensureReadyPage(ctx, bs, sess, targetPath)
	if err != nil {
		return nil, false, err
	}

	pages := make([][]MuseChatMessage, 0, 4)
	cursor := beforeSeq
	hasMore := false
	totalCollected := 0

	for pageIdx := 0; pageIdx < 10; pageIdx++ {
		need := limit - totalCollected
		if need <= 0 {
			break
		}
		pageLimit := need
		if pageLimit < 20 {
			pageLimit = 20
		}
		if pageLimit > 80 {
			pageLimit = 80
		}
		params := map[string]any{
			"limit":           pageLimit,
			"transcript_mode": "messages",
		}
		if !isPrimary && strings.TrimSpace(sessionID) != "" {
			params["session_id"] = strings.TrimSpace(sessionID)
		}
		if cursor > 0 {
			params["before_seq"] = cursor
		}

		raw, rpcErr := callMuseNoiseRPC(ctx, bCtx, "chat.history", params)
		if rpcErr != nil {
			if len(pages) > 0 {
				break
			}
			return nil, false, rpcErr
		}
		msgs, pageHasMore, parseErr := parseMuseChatHistoryJSON(raw)
		if parseErr != nil {
			if len(pages) > 0 {
				break
			}
			return nil, false, parseErr
		}
		hasMore = pageHasMore
		if len(msgs) == 0 {
			break
		}
		pages = append(pages, msgs)
		mergedNow := mergeAndLimitMuseChatMessages(pages, sess.SessionID, 0)
		totalCollected = len(mergedNow)
		if totalCollected >= limit || !hasMore {
			break
		}
		minSeq := mergedNow[0].Seq
		if minSeq <= 1 || minSeq == cursor {
			break
		}
		cursor = minSeq
	}

	result := mergeAndLimitMuseChatMessages(pages, sess.SessionID, limit)
	return result, hasMore, nil
}

func (t *cdpMuseChatTransport) MaterializeVideo(ctx context.Context, sess *metaMuseSession, video MuseChatVideo) (MuseChatVideo, error) {
	bs := t.getOrCreateSession(sess)
	bs.mu.Lock()
	defer bs.mu.Unlock()

	if localURL := lookupLocalMuseChatVideoURL(sess.SessionID, video); localURL != "" {
		video.LocalURL = localURL
		return video, nil
	}

	bCtx, err := t.ensureReadyPage(ctx, bs, sess, bs.currentRoute)
	if err != nil {
		return video, err
	}
	return t.materializeLocked(ctx, bCtx, sess, video)
}

func (t *cdpMuseChatTransport) SendAndWait(
	ctx context.Context,
	sess *metaMuseSession,
	req MuseChatSendRequest,
	isPrimary bool,
	onProgress func(progress int, stage string, partialMsgs []MuseChatMessage),
) (*museChatSendOutcome, error) {
	bs := t.getOrCreateSession(sess)
	bs.mu.Lock()
	defer bs.mu.Unlock()

	targetPath := buildMuseChatRoutePath(req.SessionID, isPrimary)
	if onProgress != nil {
		onProgress(15, "正在连接 Muse Chat 会话...", nil)
	}
	bCtx, err := t.ensureReadyPage(ctx, bs, sess, targetPath)
	if err != nil {
		return nil, err
	}

	// 1. 记录发送前基线 seq
	histParams := map[string]any{
		"limit":           10,
		"transcript_mode": "messages",
	}
	if !isPrimary && strings.TrimSpace(req.SessionID) != "" {
		histParams["session_id"] = strings.TrimSpace(req.SessionID)
	}
	var beforeMaxSeq int64
	if preRaw, preErr := callMuseNoiseRPC(ctx, bCtx, "chat.history", histParams); preErr == nil {
		if preMsgs, _, pErr := parseMuseChatHistoryJSON(preRaw); pErr == nil {
			for _, m := range preMsgs {
				if m.Seq > beforeMaxSeq {
					beforeMaxSeq = m.Seq
				}
			}
		}
	}

	// 2. 标记旧视频并重置拦截器与活动状态
	_, _ = chromedp.Run(bCtx, chromedp.Evaluate[string](`(() => {
		window.__muse_intercepted_blobs = window.__muse_intercepted_blobs || [];
		if (!window.__muse_hook_installed) {
			window.__muse_hook_installed = true;
			const origCreate = URL.createObjectURL;
			URL.createObjectURL = function(obj) {
				const u = origCreate.call(URL, obj);
				try {
					const mime = (obj && obj.type) ? obj.type : '';
					const sz = (obj && obj.size) ? obj.size : 0;
					if (mime.includes('video') && sz > 1000000) {
						window.__muse_intercepted_blobs.push({ url: u, size: sz, type: mime, ts: Date.now() });
					}
				} catch (_) {}
				return u;
			};
		}
		window.__muse_intercepted_blobs = [];
		window.__muse_send_ts = Date.now();
		if (window.__museProtoState) {
			window.__museProtoState.activeStreams = 0;
			window.__museProtoState.activeTools = 0;
			window.__museProtoState.lastActivityTs = Date.now();
		}
		window.__muse_initial_blobs = Array.from(document.querySelectorAll('video'))
			.map(v => {
				v.setAttribute('data-muse-old', 'true');
				return v.src || v.currentSrc;
			})
			.filter(s => s && s.startsWith('blob:'));
		return 'ok';
	})()`))

	// 3. 如附带参考图像/音频则先行上传
	uploadMedia := func(mediaURL, defaultExt, label string) error {
		if strings.TrimSpace(mediaURL) == "" {
			return nil
		}
		mediaPath, cleanup, mErr := prepareMuseReferenceMediaFile(ctx, mediaURL, defaultExt)
		if mErr != nil {
			return fmt.Errorf("准备%s失败: %w", label, mErr)
		}
		defer cleanup()

		hasInput, _ := chromedp.Run(bCtx, chromedp.Evaluate[bool](`document.querySelector('input[type="file"]') !== null`))
		if !hasInput {
			_, _ = chromedp.Run(bCtx, chromedp.Evaluate[bool](`(() => {
				const btn = document.querySelector('button[aria-label*="上传"], button[aria-label*="图片"], button[aria-label*="附件"], button[aria-label*="Upload"], button[aria-label*="Attach"], button[aria-label*="Image"]');
				if (btn) { btn.click(); return true; }
				return false;
			})()`))
			time.Sleep(600 * time.Millisecond)
		}
		if upErr := chromedp.Do(bCtx, chromedp.SetUploadFiles(`input[type="file"]`, []string{mediaPath})); upErr != nil {
			return fmt.Errorf("上传%s失败: %w", label, upErr)
		}
		time.Sleep(1500 * time.Millisecond)
		return nil
	}

	hasVid := strings.TrimSpace(req.VideoURL) != ""
	hasImg := strings.TrimSpace(req.ImageURL) != ""
	hasAud := strings.TrimSpace(req.AudioURL) != ""
	if err := uploadMedia(req.VideoURL, ".mp4", "参考视频"); err != nil {
		return nil, err
	}
	if err := uploadMedia(req.ImageURL, ".png", "参考图像"); err != nil {
		return nil, err
	}
	if err := uploadMedia(req.AudioURL, ".mp3", "参考音频"); err != nil {
		return nil, err
	}

	// 4. 在当前 Muse Chat 输入并发送提示词
	if onProgress != nil {
		onProgress(25, "正在发送调整指令...", nil)
	}
	submitPrompt := buildMuseFollowupPromptWithAnchor(req.Prompt, req.Duration, req.AspectRatio, req.Resolution, hasImg, hasAud, museFollowupAnchor{
		VideoPath:       req.AnchorVideoPath,
		VideoLabel:      req.AnchorVideoLabel,
		MessageID:       req.AnchorMessageID,
		Seq:             req.AnchorSeq,
		OriginalPrompt:  req.AnchorPrompt,
		VidID:           req.AnchorVidID,
		HasRefVideo:     hasVid,
		CrossAccountRef: req.CrossAccountRef,
	})
	sendSelector := `button[aria-label="发送"], button[aria-label="Send"]`
	if err := chromedp.Do(bCtx,
		chromedp.Focus(museInputSelector),
		chromedp.SendKeys(museInputSelector, submitPrompt),
		chromedp.Sleep(500*time.Millisecond),
		chromedp.Click(sendSelector),
	); err != nil {
		return nil, fmt.Errorf("发送消息至 Muse Chat 失败: %w", err)
	}

	// 确认输入框清空
	sentConfirmed := false
	for try := 0; try < 6; try++ {
		cleared, _ := chromedp.Run(bCtx, chromedp.Evaluate[bool](`(() => {
			const ta = document.querySelector('textarea');
			return ta ? (ta.value || '').trim() === '' : false;
		})()`))
		if cleared {
			sentConfirmed = true
			break
		}
		if try == 1 {
			_ = chromedp.Do(bCtx,
				chromedp.Focus(museInputSelector),
				chromedp.SendKeys(museInputSelector, "\r"),
				chromedp.Click(sendSelector),
			)
		}
		time.Sleep(700 * time.Millisecond)
	}
	if !sentConfirmed {
		return nil, errors.New("消息未能从 Muse 输入框发出，请检查登录态或页面状态")
	}

	if onProgress != nil {
		onProgress(35, "Muse 正在思考与生成视频...", nil)
	}

	// 5. 轮询 chat.history (after_seq) 与会话状态，直到本轮回复与新视频完整落定
	startTime := time.Now()
	progress := 35
	var latestMsgs []MuseChatMessage
	var settledSince time.Time

	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("等待 Muse Chat 回复超时 (%s)", time.Since(startTime).Round(time.Second))
		case <-time.After(2 * time.Second):
		}

		afterParams := map[string]any{
			"limit":           40,
			"transcript_mode": "messages",
		}
		if beforeMaxSeq > 0 {
			afterParams["after_seq"] = beforeMaxSeq
		}
		if !isPrimary && strings.TrimSpace(req.SessionID) != "" {
			afterParams["session_id"] = strings.TrimSpace(req.SessionID)
		}

		rawHist, hErr := callMuseNoiseRPC(ctx, bCtx, "chat.history", afterParams)
		if hErr == nil {
			if msgs, _, pErr := parseMuseChatHistoryJSON(rawHist); pErr == nil {
				filtered := make([]MuseChatMessage, 0, len(msgs))
				for _, m := range msgs {
					if m.Seq > beforeMaxSeq || beforeMaxSeq == 0 {
						filtered = append(filtered, m)
					}
				}
				latestMsgs = mergeAndLimitMuseChatMessages([][]MuseChatMessage{filtered}, sess.SessionID, 40)
			}
		}

		hasAssistantReply := false
		hasCompletedAssistant := false
		hasNewVideo := false
		for _, m := range latestMsgs {
			if m.Role == "assistant" {
				hasAssistantReply = true
				if m.Status == "completed" || m.Status == "interrupted" || m.Status == "failed" {
					hasCompletedAssistant = true
				}
			}
			if len(m.Videos) > 0 {
				hasNewVideo = true
			}
		}

		// 检查客户端实时流/工具状态
		var runtimeState struct {
			ActiveStreams  int   `json:"activeStreams"`
			ActiveTools    int   `json:"activeTools"`
			LastActivityTs int64 `json:"lastActivityTs"`
		}
		if rawRt, rtErr := chromedp.Run(bCtx, chromedp.Evaluate[string](`(() => {
			const st = window.__museProtoState || {};
			return JSON.stringify({
				activeStreams: st.activeStreams || 0,
				activeTools: st.activeTools || 0,
				lastActivityTs: st.lastActivityTs || 0
			});
		})()`)); rtErr == nil {
			_ = json.Unmarshal([]byte(rawRt), &runtimeState)
		}

		// 检查会话级别 status (当拿到 session_id 时)
		sessionStatus := ""
		checkSessionID := strings.TrimSpace(req.SessionID)
		if checkSessionID == "" {
			for _, m := range latestMsgs {
				if m.SessionID != "" {
					checkSessionID = m.SessionID
					break
				}
			}
		}
		if checkSessionID != "" {
			if rawSess, sErr := callMuseNoiseRPC(ctx, bCtx, "sessions.get", map[string]any{"id": checkSessionID}); sErr == nil {
				var sessWrap struct {
					Status  string `json:"status"`
					Session *struct {
						Status string `json:"status"`
					} `json:"session"`
				}
				if json.Unmarshal(rawSess, &sessWrap) == nil {
					sessionStatus = strings.ToLower(strings.TrimSpace(sessWrap.Status))
					if sessionStatus == "" && sessWrap.Session != nil {
						sessionStatus = strings.ToLower(strings.TrimSpace(sessWrap.Session.Status))
					}
				}
			}
		}

		if progress < 92 {
			if hasNewVideo {
				progress = 92
			} else if hasAssistantReply {
				progress = min(90, progress+5)
			} else {
				progress = min(75, progress+3)
			}
		}

		stage := "Muse 正在处理请求..."
		if hasNewVideo {
			stage = "已检测到新视频生成，正在确认并落盘..."
		} else if runtimeState.ActiveTools > 0 {
			stage = "Muse 正在执行视频生成工具..."
		} else if hasAssistantReply {
			stage = "Muse 正在输出回复..."
		}
		if onProgress != nil {
			onProgress(progress, stage, latestMsgs)
		}

		sessionDone := sessionStatus == "completed" || sessionStatus == "idle" || sessionStatus == "errored" || sessionStatus == "interrupted"
		streamIdle := runtimeState.ActiveStreams == 0 && runtimeState.ActiveTools == 0
		if hasAssistantReply && streamIdle && (sessionDone || hasCompletedAssistant || hasNewVideo) {
			if settledSince.IsZero() {
				settledSince = time.Now()
			}
			// 若已有成片或会话状态已明确为 completed，仅短暂稳定 1.5s 即收口；纯文本回复多等 2.5s 防工具调用紧随
			settleWait := 2500 * time.Millisecond
			if hasNewVideo || sessionDone {
				settleWait = 1200 * time.Millisecond
			}
			if time.Since(settledSince) >= settleWait {
				break
			}
		} else {
			settledSince = time.Time{}
		}
	}

	// 6. 物化本轮产生的所有新视频为可同源播放的 /v1/videos/files/...
	var materializedVideos []MuseChatVideo
	for i := range latestMsgs {
		for j := range latestMsgs[i].Videos {
			v := latestMsgs[i].Videos[j]
			if v.LocalURL == "" {
				if mat, mErr := t.materializeLocked(ctx, bCtx, sess, v); mErr == nil {
					v = mat
				} else {
					log.Printf("[MetaMuseChat] materialize video failed path=%q err=%v", v.Path, mErr)
				}
			}
			latestMsgs[i].Videos[j] = v
			materializedVideos = append(materializedVideos, v)
		}
	}

	return &museChatSendOutcome{
		SessionID:   req.SessionID,
		NewMessages: latestMsgs,
		Videos:      materializedVideos,
	}, nil
}

func (t *cdpMuseChatTransport) materializeLocked(ctx context.Context, bCtx context.Context, sess *metaMuseSession, video MuseChatVideo) (MuseChatVideo, error) {
	if localURL := lookupLocalMuseChatVideoURL(sess.SessionID, video); localURL != "" {
		video.LocalURL = localURL
		return video, nil
	}
	normPath := normalizeMuseWorkspacePath(video.Path, video.OriginalURL)
	js := fmt.Sprintf(`(async () => {
		const origUrl = %q;
		const normPath = %q;
		const expBytes = %d;

		const blobToDataURL = (blob) => new Promise((resolve) => {
			if (!blob || blob.size < 10000) return resolve('ERR:too_small:' + (blob ? blob.size : 0));
			const reader = new FileReader();
			reader.onloadend = () => resolve(reader.result || 'ERR:empty_reader');
			reader.onerror = () => resolve('ERR:reader_error');
			reader.readAsDataURL(blob);
		});

		// 1. 优先查当前页面已水合的内存 Blob
		if (typeof window.__museReadVideoDataURL === 'function' && (origUrl || expBytes > 0)) {
			try {
				const direct = await window.__museReadVideoDataURL(origUrl, expBytes);
				if (typeof direct === 'string' && direct.startsWith('data:')) return direct;
			} catch (_) {}
		}

		// 2. 通过 Noise fs.raw 通道直接从沙箱读取视频二进制（免疫跨域与认证拦截）
		const rt = globalThis.__hatchEarlyGatewayRuntimeState && globalThis.__hatchEarlyGatewayRuntimeState.activeRuntime;
		const snap = rt && typeof rt.getSnapshot === 'function' ? rt.getSnapshot() : null;
		if (snap && typeof snap.sendRequest === 'function' && normPath) {
			try {
				if (!snap.isReady && typeof snap.ensureLiveConnection === 'function') {
					await snap.ensureLiveConnection();
				}
				const blob = await snap.sendRequest('fs.raw', { path: normPath });
				if (blob instanceof Blob && blob.size > 10000) {
					const typed = blob.type && blob.type.startsWith('video/') ? blob : new Blob([blob], { type: 'video/mp4' });
					const res = await blobToDataURL(typed);
					if (typeof res === 'string' && res.startsWith('data:')) return res;
				}
			} catch (_) {}

			// 3. 回退使用 /fs/read 分块 Base64 拉取
			try {
				const chunks = [];
				let offset = 0;
				let eof = false;
				while (!eof && offset < 128 * 1024 * 1024) {
					const part = await snap.sendRequest('/fs/read', { path: normPath, offset, len: 1048576 });
					if (!part || !part.data_base64) break;
					const binStr = atob(part.data_base64);
					const bytes = new Uint8Array(binStr.length);
					for (let i = 0; i < binStr.length; i++) bytes[i] = binStr.charCodeAt(i);
					chunks.push(bytes);
					offset += bytes.length;
					eof = Boolean(part.eof) || bytes.length === 0;
				}
				if (chunks.length > 0) {
					const res = await blobToDataURL(new Blob(chunks, { type: 'video/mp4' }));
					if (typeof res === 'string' && res.startsWith('data:')) return res;
				}
			} catch (_) {}
		}

		if (origUrl) {
			try {
				const r = await fetch(origUrl, { credentials: 'include' });
				if (r.ok) {
					return await blobToDataURL(await r.blob());
				}
				return 'ERR:http_' + r.status;
			} catch (e) {
				return 'ERR:fetch_' + (e && e.message ? e.message : String(e));
			}
		}
		return 'ERR:no_source';
	})()`, video.OriginalURL, normPath, video.ByteLen)

	opCtx, cancel := context.WithTimeout(bCtx, 60*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			cancel()
		case <-done:
		}
	}()
	defer close(done)

	dataURL, evalErr := chromedp.Run(opCtx, chromedp.Evaluate[string](js, chromedp.EvalAwaitPromise))
	if evalErr != nil || !strings.HasPrefix(dataURL, "data:") {
		detail := dataURL
		if len(detail) > 120 {
			detail = detail[:120]
		}
		return video, fmt.Errorf("提取 Muse 视频失败 (err=%v, detail=%s)", evalErr, detail)
	}
	saved, _, saveErr := saveMuseChatBase64Video(sess.SessionID, video, dataURL)
	if saveErr != nil {
		return video, saveErr
	}
	return saved, nil
}
