package provider

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/storage"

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
	Source      string `json:"source,omitempty"`      // "local" | "qiniu" | "muse"
	StorageURL  string `json:"storage_url,omitempty"` // 七牛云远程存储地址
	TaskID      string `json:"task_id,omitempty"`     // 关联的视频工坊任务 ID
}

// MuseVideoTaskHint 为 Muse Chat 三级视频解析提供的视频任务索引线索（来自 VideoHandler 内存与 VideoTaskRecord 表）。
type MuseVideoTaskHint struct {
	TaskID            string
	VidID             string
	AccountEmail      string
	VideoURL          string
	LocalURL          string
	LocalFilePath     string
	StorageURL        string
	UpstreamSessionID string
	UpstreamMsgID     string
	UpstreamSeq       int64
	UpstreamAssetPath string
	UpstreamAssetURL  string
	Status            string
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
	SessionID             string   `json:"session_id,omitempty"`
	BindingID             string   `json:"binding_id,omitempty"`
	ScopeKey              string   `json:"scope_key,omitempty"`
	SeriesID              string   `json:"series_id,omitempty"`
	ProjectID             string   `json:"project_id,omitempty"`
	EpisodeID             string   `json:"episode_id,omitempty"`
	ShotID                string   `json:"shot_id,omitempty"`
	BatchID               string   `json:"batch_id,omitempty"`
	WorkspaceDir          string   `json:"workspace_dir,omitempty"`
	WorkspaceRefs         []string `json:"workspace_refs,omitempty"`
	RequiredVaultAssetIDs []string `json:"required_vault_asset_ids,omitempty"`
	AutoCreateSideChat    bool     `json:"auto_create_sidechat,omitempty"`
	Prompt                string   `json:"prompt"`
	Duration              int      `json:"duration,omitempty"`
	AspectRatio           string   `json:"aspect_ratio,omitempty"`
	Resolution            string   `json:"resolution,omitempty"`
	ImageURL              string   `json:"image_url,omitempty"`
	AudioURL              string   `json:"audio_url,omitempty"`
	VideoURL              string   `json:"video_url,omitempty"`
	AnchorVideoPath       string   `json:"anchor_video_path,omitempty"`
	AnchorVideoLabel      string   `json:"anchor_video_label,omitempty"`
	AnchorMessageID       string   `json:"anchor_message_id,omitempty"`
	AnchorSeq             int64    `json:"anchor_seq,omitempty"`
	AnchorPrompt          string   `json:"anchor_prompt,omitempty"`
	AnchorVidID           string   `json:"anchor_vid_id,omitempty"`
	ParentTaskID          string   `json:"parent_task_id,omitempty"`
	CrossAccountRef       bool     `json:"cross_account_ref,omitempty"`
	ExtraUploadLocalPaths []string `json:"-"`
}

// MuseAnchorContextQuery 描述按视频任务锚点拉取 Muse Chat 双段聚焦上下文的查询参数。
type MuseAnchorContextQuery struct {
	SessionID         string   `json:"session_id,omitempty"`
	VideoTaskID       string   `json:"video_task_id,omitempty"`
	VidID             string   `json:"vid_id,omitempty"`
	UpstreamMsgID     string   `json:"upstream_msg_id,omitempty"`
	UpstreamSeq       int64    `json:"upstream_seq,omitempty"`
	UpstreamAssetPath string   `json:"upstream_asset_path,omitempty"`
	UpstreamAssetURL  string   `json:"upstream_asset_url,omitempty"`
	Prompt            string   `json:"prompt,omitempty"`
	CreatedAtMs       int64    `json:"created_at_ms,omitempty"`
	BeforeCount       int      `json:"before_count,omitempty"`
	AfterLimit        int      `json:"after_limit,omitempty"`
	IncludeSessions   bool     `json:"include_sessions"`
	LineageTaskIDs    []string `json:"lineage_task_ids,omitempty"`
	LineageVidIDs     []string `json:"lineage_vid_ids,omitempty"`
	LineageMsgIDs     []string `json:"lineage_msg_ids,omitempty"`
	LineageSeqs       []int64  `json:"lineage_seqs,omitempty"`
	LineageAssetPaths []string `json:"lineage_asset_paths,omitempty"`
	LineageAssetURLs  []string `json:"lineage_asset_urls,omitempty"`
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
	TaskID               string            `json:"task_id"`
	AccountID            string            `json:"account_id"`
	SessionID            string            `json:"session_id,omitempty"`
	BindingID            string            `json:"binding_id,omitempty"`
	ProtocolMode         string            `json:"protocol_mode,omitempty"`
	WorkspaceDir         string            `json:"workspace_dir,omitempty"`
	SuggestFreshSideChat bool              `json:"suggest_fresh_sidechat,omitempty"`
	Prompt               string            `json:"prompt"`
	Status               string            `json:"status"` // "PENDING" | "RUNNING" | "SUCCEEDED" | "FAILED"
	Progress             int               `json:"progress"`
	StageLabel           string            `json:"stage_label,omitempty"`
	NewMessages          []MuseChatMessage `json:"new_messages,omitempty"`
	Videos               []MuseChatVideo   `json:"videos,omitempty"`
	Error                string            `json:"error,omitempty"`
	CreatedAt            time.Time         `json:"created_at"`
	UpdatedAt            time.Time         `json:"updated_at"`
	CompletedAt          *time.Time        `json:"completed_at,omitempty"`
}

// MuseChatConfirmRequest 表示用户确认最终调整结果的请求。
type MuseChatConfirmRequest struct {
	SessionID       string `json:"session_id,omitempty"`
	BindingID       string `json:"binding_id,omitempty"`
	ScopeKey        string `json:"scope_key,omitempty"`
	SeriesID        string `json:"series_id,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	EpisodeID       string `json:"episode_id,omitempty"`
	ShotID          string `json:"shot_id,omitempty"`
	BatchID         string `json:"batch_id,omitempty"`
	MessageID       string `json:"message_id,omitempty"`
	UpstreamSeq     int64  `json:"upstream_seq,omitempty"`
	VideoPath       string `json:"video_path,omitempty"`
	OriginalURL     string `json:"original_url,omitempty"`
	LocalURL        string `json:"local_url,omitempty"`
	Label           string `json:"label,omitempty"`
	ByteLen         int64  `json:"byte_len,omitempty"`
	Prompt          string `json:"prompt,omitempty"`
	ParentTaskID    string `json:"parent_task_id,omitempty"`
	RootTaskID      string `json:"root_task_id,omitempty"`
	Duration        int    `json:"duration,omitempty"`
	AspectRatio     string `json:"aspect_ratio,omitempty"`
	Resolution      string `json:"resolution,omitempty"`
	ImageURL        string `json:"image_url,omitempty"`
	AudioURL        string `json:"audio_url,omitempty"`
	CloseSession    *bool  `json:"close_session,omitempty"`
	WriteBackFinal  *bool  `json:"write_back_final,omitempty"`
	ArchiveSideChat *bool  `json:"archive_sidechat,omitempty"`
	SyncToDrama     bool   `json:"sync_to_drama,omitempty"`
}

// MuseChatConfirmResult 表示确认最终结果并收敛会话的响应。
type MuseChatConfirmResult struct {
	OK                 bool                         `json:"ok"`
	AccountID          string                       `json:"account_id"`
	AccountEmail       string                       `json:"account_email,omitempty"`
	SessionID          string                       `json:"session_id,omitempty"`
	MessageID          string                       `json:"message_id,omitempty"`
	Video              *MuseChatVideo               `json:"video,omitempty"`
	SessionClosed      bool                         `json:"session_closed"`
	Binding            *db.MuseSessionBindingRecord `json:"binding,omitempty"`
	ArchivedSideChat   bool                         `json:"archived_sidechat,omitempty"`
	FinalWorkspacePath string                       `json:"final_workspace_path,omitempty"`
	ManifestVersion    int                          `json:"manifest_version,omitempty"`
	MasterRolledOver   bool                         `json:"master_rolled_over,omitempty"`
	NewMasterBindingID string                       `json:"new_master_binding_id,omitempty"`
	Message            string                       `json:"message"`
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
	CreateSession(ctx context.Context, sess *metaMuseSession, req MuseCreateSessionRequest) (MuseChatSession, error)
	ArchiveSession(ctx context.Context, sess *metaMuseSession, upstreamSessionID string) error
	ListWorkspaceFiles(ctx context.Context, sess *metaMuseSession, workspaceDir string) ([]MuseWorkspaceFile, error)
	WriteWorkspaceFile(ctx context.Context, sess *metaMuseSession, workspacePath string, data []byte, mimeType string) error
	StatWorkspaceFile(ctx context.Context, sess *metaMuseSession, workspacePath string) (*MuseWorkspaceFile, error)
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

func extractVideoFileIDFromURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if qIdx := strings.IndexAny(trimmed, "?#"); qIdx >= 0 {
		trimmed = trimmed[:qIdx]
	}
	for _, prefix := range []string{"/v1/videos/files/", "/storage/videos/"} {
		if idx := strings.Index(trimmed, prefix); idx >= 0 {
			id := strings.TrimSuffix(strings.TrimSpace(trimmed[idx+len(prefix):]), ".mp4")
			if id != "" && !strings.Contains(id, "..") && !strings.ContainsAny(id, "/\\") {
				return id
			}
		}
	}
	return ""
}

func checkLocalVideoIDExists(id string, engine storage.StorageEngine) bool {
	cleanID := strings.TrimSuffix(strings.TrimSpace(id), ".mp4")
	if cleanID == "" || strings.Contains(cleanID, "..") || strings.ContainsAny(cleanID, "/\\") {
		return false
	}
	if lpr, ok := engine.(storage.LocalPathResolver); ok && lpr != nil {
		if fp, exists := lpr.LocalFilePath("videos/" + cleanID + ".mp4"); exists {
			if st, err := os.Stat(fp); err == nil && !st.IsDir() && st.Size() > 0 {
				return true
			}
		}
	}
	localPath := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", cleanID+".mp4"))
	if st, err := os.Stat(localPath); err == nil && !st.IsDir() && st.Size() > 0 {
		return true
	}
	return false
}

func lookupLocalMuseChatVideoURL(accountID string, video MuseChatVideo) string {
	if existingID := extractVideoFileIDFromURL(video.LocalURL); existingID != "" {
		if checkLocalVideoIDExists(existingID, nil) {
			return "/v1/videos/files/" + existingID
		}
	}
	if strings.TrimSpace(video.Path) == "" && strings.TrimSpace(video.OriginalURL) == "" {
		return ""
	}
	cacheID := museChatVideoCacheID(accountID, video)
	if checkLocalVideoIDExists(cacheID, nil) {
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
					if u := lookupLocalMuseChatVideoURL(accountID, m.Videos[idx]); u != "" {
						m.Videos[idx].LocalURL = u
						if m.Videos[idx].Source == "" {
							m.Videos[idx].Source = "local"
						}
					}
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
	WorkspaceDir    string
	WorkspaceRefs   []string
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

	result := body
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
			result = prefix
		} else {
			result = prefix + " " + body
		}
	}

	if wsClause := formatMuseWorkspaceDirective(anchor.WorkspaceDir, anchor.WorkspaceRefs); wsClause != "" {
		if result == "" {
			return wsClause
		}
		return wsClause + " " + result
	}
	return result
}

func formatMuseWorkspaceDirective(workspaceDir string, refs []string) string {
	dirURI := ToSandboxWorkspaceURI(workspaceDir)
	cleanRefs := make([]string, 0, len(refs))
	seen := make(map[string]bool)
	for _, r := range refs {
		trimmed := strings.TrimSpace(r)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "/workspace/") || strings.HasPrefix(trimmed, "sandbox://") || strings.HasPrefix(trimmed, "workspace/") {
			trimmed = ToSandboxWorkspaceURI(trimmed)
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		cleanRefs = append(cleanRefs, trimmed)
	}
	if dirURI == "" && len(cleanRefs) == 0 {
		return ""
	}
	var parts []string
	if dirURI != "" {
		parts = append(parts, fmt.Sprintf("工作目录=%s", dirURI))
	}
	if len(cleanRefs) > 0 {
		parts = append(parts, fmt.Sprintf("参考文件=[%s]", strings.Join(cleanRefs, ", ")))
	}
	return "[Workspace 上下文: " + strings.Join(parts, "；") + "]"
}

var (
	museVidRegex    = regexp.MustCompile(`\bVID-[A-Z0-9]{6,}\b`)
	museWsPathRegex = regexp.MustCompile(`(?i)(?:sandbox://)?/?workspace/[^\s"'）)]+\.mp4`)
	museSeqTagRegex = regexp.MustCompile(`消息序号\s*#(\d+)`)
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

	targetVid := strings.ToUpper(strings.TrimSpace(q.VidID))
	vidIdx := -1
	if targetVid != "" {
		for i, m := range msgs {
			if len(m.Videos) > 0 && strings.Contains(strings.ToUpper(m.Text), targetVid) && !hasForeignVidInText(m.Text, targetVid) {
				vidIdx = i
				break
			}
		}
		if vidIdx < 0 {
			for i, m := range msgs {
				if strings.Contains(strings.ToUpper(m.Text), targetVid) && !hasForeignVidInText(m.Text, targetVid) {
					vidIdx = resolveForwardVideoIdx(i)
					break
				}
			}
		}
	}

	// 检查候选锚点索引是否与 targetVid 所属轮次一致，防止旧版本污染的 asset_path/seq/msg_id 把锚点拉歪到无关历史视频
	isConsistentWithTargetVid := func(idx int) bool {
		if targetVid == "" || idx < 0 || idx >= len(msgs) {
			return true
		}
		cand := msgs[idx]
		if hasForeignVidInText(cand.Text, targetVid) {
			return false
		}
		// 检查候选消息紧邻前置用户消息
		prevUserIdx := -1
		for i := idx - 1; i >= 0; i-- {
			if strings.EqualFold(strings.TrimSpace(msgs[i].Role), "user") {
				prevUserIdx = i
				break
			}
		}
		if prevUserIdx >= 0 && hasForeignVidInText(msgs[prevUserIdx].Text, targetVid) {
			return false
		}
		if vidIdx >= 0 {
			if idx == vidIdx {
				return true
			}
			// 必须在同一用户轮次内（两者之间不得间隔新的 user 消息，且同会话）
			if !sessionsCompatible(cand.SessionID, msgs[vidIdx].SessionID) {
				return false
			}
			lo, hi := idx, vidIdx
			if lo > hi {
				lo, hi = hi, lo
			}
			for k := lo + 1; k <= hi; k++ {
				if strings.EqualFold(strings.TrimSpace(msgs[k].Role), "user") {
					return false
				}
			}
			return true
		}
		// 若 msgs 中完全未出现 targetVid，但候选消息已有明确前置用户消息且该用户消息和候选本身都不含 targetVid，则拒绝盲信
		if prevUserIdx >= 0 && !strings.Contains(strings.ToUpper(msgs[prevUserIdx].Text), targetVid) && !strings.Contains(strings.ToUpper(cand.Text), targetVid) {
			return false
		}
		return true
	}

	targetNormPath := normalizeMuseWorkspacePath(q.UpstreamAssetPath, q.UpstreamAssetURL)
	targetAssetURL := strings.TrimSpace(q.UpstreamAssetURL)
	if targetNormPath != "" || targetAssetURL != "" {
		// 优先同时匹配 message_id 或 seq 的视频消息
		if q.UpstreamMsgID != "" {
			for i, m := range msgs {
				if m.MessageID == q.UpstreamMsgID && isConsistentWithTargetVid(i) {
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
				if m.Seq == q.UpstreamSeq && isConsistentWithTargetVid(i) {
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
			if !isConsistentWithTargetVid(i) {
				continue
			}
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
				cand := resolveForwardVideoIdx(i)
				if isConsistentWithTargetVid(cand) {
					return cand, "seq"
				}
			}
		}
	}

	if strings.TrimSpace(q.UpstreamMsgID) != "" {
		targetID := strings.TrimSpace(q.UpstreamMsgID)
		for i, m := range msgs {
			if m.MessageID == targetID {
				cand := resolveForwardVideoIdx(i)
				if isConsistentWithTargetVid(cand) {
					return cand, "msg_id"
				}
			}
		}
	}

	if vidIdx >= 0 {
		return vidIdx, "vid_id"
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
		if targetVid != "" {
			if hasForeignVidInText(m.Text, targetVid) || (lastUserIdx >= 0 && hasForeignVidInText(msgs[lastUserIdx].Text, targetVid)) {
				continue
			}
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

func isMuseIndexOrSyncNoise(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "片段索引") || strings.Contains(trimmed, "索引表") || strings.Contains(trimmed, "片段汇总") {
		return true
	}
	if strings.Contains(trimmed, "顺手同步") {
		return true
	}
	if strings.Contains(trimmed, "同步一下") && (strings.Contains(trimmed, "片段") || strings.Contains(trimmed, "索引") || strings.Contains(trimmed, "第")) {
		return true
	}
	if (strings.Contains(trimmed, "加进") || strings.Contains(trimmed, "加入") || strings.Contains(trimmed, "录入")) && strings.Contains(trimmed, "索引") {
		return true
	}
	return false
}

func hasForeignMuseVid(text string, knownVids map[string]bool) bool {
	if len(knownVids) == 0 {
		return false
	}
	vids := museVidRegex.FindAllString(strings.ToUpper(text), -1)
	for _, v := range vids {
		if !knownVids[v] {
			return true
		}
	}
	return false
}

func hasForeignMusePathInText(text string, knownPaths map[string]bool) bool {
	if len(knownPaths) == 0 {
		return false
	}
	matches := museWsPathRegex.FindAllString(text, -1)
	for _, raw := range matches {
		np := strings.ToLower(normalizeMuseWorkspacePath(raw, ""))
		if np != "" && !knownPaths[np] {
			return true
		}
	}
	return false
}

func pickAnchorPairedUserMessage(sorted []MuseChatMessage, anchorIdx int, anchorMsg MuseChatMessage, q MuseAnchorContextQuery) []MuseChatMessage {
	if anchorIdx <= 0 || anchorIdx >= len(sorted) {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(anchorMsg.Role), "user") {
		return nil
	}

	knownVids := make(map[string]bool)
	if v := strings.ToUpper(strings.TrimSpace(q.VidID)); v != "" {
		knownVids[v] = true
	}
	for _, lv := range q.LineageVidIDs {
		if v := strings.ToUpper(strings.TrimSpace(lv)); v != "" {
			knownVids[v] = true
		}
	}
	for _, v := range museVidRegex.FindAllString(strings.ToUpper(anchorMsg.Text), -1) {
		knownVids[v] = true
	}

	knownPaths := make(map[string]bool)
	for _, v := range anchorMsg.Videos {
		if np := normalizeMuseWorkspacePath(v.Path, v.OriginalURL); np != "" {
			knownPaths[strings.ToLower(np)] = true
		}
	}
	if np := normalizeMuseWorkspacePath(q.UpstreamAssetPath, q.UpstreamAssetURL); np != "" {
		knownPaths[strings.ToLower(np)] = true
	}

	if anchorMsg.ReplyToMessageID != "" {
		for i := anchorIdx - 1; i >= 0; i-- {
			m := sorted[i]
			if m.MessageID == anchorMsg.ReplyToMessageID && strings.EqualFold(strings.TrimSpace(m.Role), "user") {
				if !isMuseIndexOrSyncNoise(m.Text) && !hasForeignMuseVid(m.Text, knownVids) {
					return []MuseChatMessage{m}
				}
				break
			}
		}
	}

	corePrompt := strings.ToLower(stripMusePromptWrapper(q.Prompt))
	nearestIdx := -1
	for i := anchorIdx - 1; i >= 0; i-- {
		m := sorted[i]
		if !strings.EqualFold(strings.TrimSpace(m.Role), "user") {
			continue
		}
		if isMuseIndexOrSyncNoise(m.Text) || hasForeignMuseVid(m.Text, knownVids) {
			continue
		}
		if hasForeignMusePathInText(m.Text, knownPaths) {
			continue
		}
		if nearestIdx < 0 {
			nearestIdx = i
		}
		upper := strings.ToUpper(m.Text)
		lower := strings.ToLower(m.Text)
		explicitHit := false
		for vid := range knownVids {
			if strings.Contains(upper, vid) {
				explicitHit = true
				break
			}
		}
		if !explicitHit && len([]rune(corePrompt)) >= 4 && strings.Contains(strings.ToLower(stripMusePromptWrapper(m.Text)), corePrompt) {
			explicitHit = true
		}
		if !explicitHit {
			for kp := range knownPaths {
				if strings.Contains(lower, kp) {
					explicitHit = true
					break
				}
			}
		}
		if explicitHit {
			return []MuseChatMessage{m}
		}
		// 若已回溯超过 4 条用户消息仍未遇到显式 VID/Prompt 命中，直接取紧邻触发的那 1 条用户消息
		if nearestIdx >= 0 && nearestIdx-i >= 4 {
			break
		}
	}

	if nearestIdx >= 0 {
		return []MuseChatMessage{sorted[nearestIdx]}
	}
	return nil
}

func filterAnchorFollowupMessages(afterMsgs []MuseChatMessage, beforeMsgs []MuseChatMessage, anchorMsg MuseChatMessage, q MuseAnchorContextQuery) ([]MuseChatMessage, int) {
	if len(afterMsgs) == 0 {
		return nil, 0
	}

	knownMsgIDs := make(map[string]bool)
	knownPaths := make(map[string]bool)
	knownSeqs := make(map[int64]bool)
	knownTaskIDs := make(map[string]bool)
	knownVids := make(map[string]bool)

	addKnownPath := func(rawPath, rawURL string) {
		if np := normalizeMuseWorkspacePath(rawPath, rawURL); np != "" {
			knownPaths[strings.ToLower(np)] = true
		}
	}

	if anchorMsg.MessageID != "" {
		knownMsgIDs[anchorMsg.MessageID] = true
	}
	if q.UpstreamMsgID != "" {
		knownMsgIDs[q.UpstreamMsgID] = true
	}
	for _, id := range q.LineageMsgIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			knownMsgIDs[trimmed] = true
		}
	}
	for _, bm := range beforeMsgs {
		if bm.MessageID != "" {
			knownMsgIDs[bm.MessageID] = true
		}
		if bm.Seq > 0 {
			knownSeqs[bm.Seq] = true
		}
	}

	if anchorMsg.Seq > 0 {
		knownSeqs[anchorMsg.Seq] = true
	}
	if q.UpstreamSeq > 0 {
		knownSeqs[q.UpstreamSeq] = true
	}
	for _, s := range q.LineageSeqs {
		if s > 0 {
			knownSeqs[s] = true
		}
	}

	for _, v := range anchorMsg.Videos {
		addKnownPath(v.Path, v.OriginalURL)
	}
	addKnownPath(q.UpstreamAssetPath, q.UpstreamAssetURL)
	for _, lp := range q.LineageAssetPaths {
		addKnownPath(lp, "")
	}
	for _, lu := range q.LineageAssetURLs {
		addKnownPath("", lu)
	}

	if tid := strings.TrimSpace(q.VideoTaskID); tid != "" {
		knownTaskIDs[tid] = true
	}
	for _, ltid := range q.LineageTaskIDs {
		if trimmed := strings.TrimSpace(ltid); trimmed != "" {
			knownTaskIDs[trimmed] = true
		}
	}

	if v := strings.ToUpper(strings.TrimSpace(q.VidID)); v != "" {
		knownVids[v] = true
	}
	for _, lv := range q.LineageVidIDs {
		if v := strings.ToUpper(strings.TrimSpace(lv)); v != "" {
			knownVids[v] = true
		}
	}
	for _, v := range museVidRegex.FindAllString(strings.ToUpper(anchorMsg.Text), -1) {
		knownVids[v] = true
	}
	if len(knownVids) == 0 {
		for i := len(beforeMsgs) - 1; i >= 0; i-- {
			if m := museVidRegex.FindString(strings.ToUpper(beforeMsgs[i].Text)); m != "" {
				knownVids[m] = true
				break
			}
		}
	}

	corePrompt := strings.ToLower(stripMusePromptWrapper(q.Prompt))
	kept := make([]MuseChatMessage, 0, len(afterMsgs))
	filteredCount := 0
	sameTurnAsAnchor := true
	inKeptTurn := false

	for _, m := range afterMsgs {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		upperText := strings.ToUpper(m.Text)
		lowerText := strings.ToLower(m.Text)

		if role == "user" {
			sameTurnAsAnchor = false

			if isMuseIndexOrSyncNoise(m.Text) || hasForeignMuseVid(m.Text, knownVids) {
				inKeptTurn = false
				filteredCount++
				continue
			}

			// 若包含锚定前缀但引用了其他视频的路径或序号，直接剔除
			targetsOtherAnchor := false
			if strings.Contains(m.Text, "[锚定视频微调]") || strings.Contains(m.Text, "[锚定参考视频微调]") {
				if hasForeignMusePathInText(m.Text, knownPaths) {
					targetsOtherAnchor = true
				}
				if !targetsOtherAnchor {
					if seqMatch := museSeqTagRegex.FindStringSubmatch(m.Text); len(seqMatch) == 2 {
						var parsedSeq int64
						fmt.Sscanf(seqMatch[1], "%d", &parsedSeq)
						if parsedSeq > 0 && len(knownSeqs) > 0 && !knownSeqs[parsedSeq] {
							targetsOtherAnchor = true
						}
					}
				}
			}
			if targetsOtherAnchor {
				inKeptTurn = false
				filteredCount++
				continue
			}

			// 必须具有明确的当前锚点/lineage 链路命中，才保留该后续微调用户消息
			explicitAnchorHit := false
			if m.ReplyToMessageID != "" && knownMsgIDs[m.ReplyToMessageID] {
				explicitAnchorHit = true
			}
			if !explicitAnchorHit {
				for vid := range knownVids {
					if strings.Contains(upperText, vid) {
						explicitAnchorHit = true
						break
					}
				}
			}
			if !explicitAnchorHit {
				for id := range knownMsgIDs {
					if id != "" && strings.Contains(m.Text, id) {
						explicitAnchorHit = true
						break
					}
				}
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
					if kp != "" && strings.Contains(lowerText, kp) {
						explicitAnchorHit = true
						break
					}
				}
			}
			if !explicitAnchorHit {
				for _, rawPath := range museWsPathRegex.FindAllString(m.Text, -1) {
					np := strings.ToLower(normalizeMuseWorkspacePath(rawPath, ""))
					if np != "" && knownPaths[np] {
						explicitAnchorHit = true
						break
					}
				}
			}
			if !explicitAnchorHit {
				for tid := range knownTaskIDs {
					if tid != "" && strings.Contains(m.Text, tid) {
						explicitAnchorHit = true
						break
					}
				}
			}
			if !explicitAnchorHit && (strings.Contains(m.Text, "[锚定视频微调]") || strings.Contains(m.Text, "[锚定参考视频微调]")) {
				if len([]rune(corePrompt)) >= 4 && strings.Contains(lowerText, corePrompt) {
					explicitAnchorHit = true
				}
			}

			// 全新独立视频生成提示词且无任何锚点命中，必定为无关短片
			if !explicitAnchorHit || (strings.Contains(m.Text, "完成本次视频生成") && !explicitAnchorHit) {
				inKeptTurn = false
				filteredCount++
				continue
			}

			inKeptTurn = true
			if m.MessageID != "" {
				knownMsgIDs[m.MessageID] = true
			}
			if m.Seq > 0 {
				knownSeqs[m.Seq] = true
			}
			kept = append(kept, m)
			continue
		}

		// assistant / system 消息：首先严厉拦截片段索引同步、系统同步提示与异片 VID
		if isMuseIndexOrSyncNoise(m.Text) || hasForeignMuseVid(m.Text, knownVids) {
			if !inKeptTurn {
				inKeptTurn = false
			}
			filteredCount++
			continue
		}

		if sameTurnAsAnchor {
			// 仅保留同轮次附加呈现（例如 reply_to 指向配对用户消息或携带同视频路径）
			matchesKnownVideo := false
			for _, v := range m.Videos {
				if np := strings.ToLower(normalizeMuseWorkspacePath(v.Path, v.OriginalURL)); np != "" && knownPaths[np] {
					matchesKnownVideo = true
					break
				}
			}
			if (m.ReplyToMessageID != "" && knownMsgIDs[m.ReplyToMessageID]) || (matchesKnownVideo && !hasForeignMusePathInText(m.Text, knownPaths)) {
				if m.MessageID != "" {
					knownMsgIDs[m.MessageID] = true
				}
				if m.Seq > 0 {
					knownSeqs[m.Seq] = true
				}
				kept = append(kept, m)
				continue
			}
			filteredCount++
			continue
		}

		// 后续微调轮次的助手回复：必须明确 reply_to 已知链路消息，或紧随已保留的微调用户轮次
		replyHit := m.ReplyToMessageID != "" && knownMsgIDs[m.ReplyToMessageID]
		if !replyHit && (!inKeptTurn || role == "system") {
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
			addKnownPath(v.Path, v.OriginalURL)
		}
		kept = append(kept, m)
	}

	return kept, filteredCount
}

func extractMuseAnchorWindow(allMsgs []MuseChatMessage, accountID string, q MuseAnchorContextQuery) *MuseAnchorContextResult {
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
		AfterLimit:  afterLimit,
	}

	if anchorIdx < 0 || anchorIdx >= len(sorted) {
		res.AnchorFound = false
		beforeCount := q.BeforeCount
		if beforeCount <= 0 {
			beforeCount = 1
		}
		if beforeCount > 10 {
			beforeCount = 10
		}
		res.BeforeCount = beforeCount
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
			if u := lookupLocalMuseChatVideoURL(accountID, picked); u != "" {
				picked.LocalURL = u
				if picked.Source == "" {
					picked.Source = "local"
				}
			}
		}
		cpVid := picked
		res.AnchorVideo = &cpVid
	}

	beforeMsgs := pickAnchorPairedUserMessage(sorted, anchorIdx, anchorMsg, q)
	res.BeforeCount = len(beforeMsgs)
	res.HasMoreBefore = anchorIdx > len(beforeMsgs)
	preFilteredCount := anchorIdx - len(beforeMsgs)

	rawAfter := sorted[anchorIdx+1:]
	filteredAfter, afterFilteredCount := filterAnchorFollowupMessages(rawAfter, beforeMsgs, anchorMsg, q)
	res.FilteredNoiseCount = preFilteredCount + afterFilteredCount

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
				if u := lookupLocalMuseChatVideoURL(sess.SessionID, msgs[i].Videos[j]); u != "" {
					msgs[i].Videos[j].LocalURL = u
					if msgs[i].Videos[j].Source == "" {
						msgs[i].Videos[j].Source = "local"
					}
				}
			}
		}
	}
	p.resolveMessagesVideos(ctx, sess.SessionID, msgs, "", "", 0)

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
	p.resolveMessagesVideos(ctx, sess.SessionID, res.Messages, query.VideoTaskID, res.AnchorMessageID, res.AnchorSeq)
	if res.AnchorVideo != nil {
		hints := p.collectMuseVideoTaskHints()
		qiniuListed := p.loadQiniuVideosPrefixMap(ctx)
		resolved, _ := p.resolveMuseChatVideoWithTiers(ctx, sess.SessionID, *res.AnchorVideo, museVideoResolveOpts{
			MsgID:               res.AnchorMessageID,
			MsgSeq:              res.AnchorSeq,
			AnchorTaskID:        query.VideoTaskID,
			IsAnchorMsg:         true,
			AllowRemoteDownload: false,
			Hints:               hints,
			QiniuListed:         qiniuListed,
		})
		res.AnchorVideo = &resolved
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
		TaskID:       taskID,
		AccountID:    sess.SessionID,
		SessionID:    strings.TrimSpace(req.SessionID),
		BindingID:    strings.TrimSpace(req.BindingID),
		WorkspaceDir: strings.TrimSpace(req.WorkspaceDir),
		Prompt:       strings.TrimSpace(req.Prompt),
		Status:       "RUNNING",
		Progress:     10,
		StageLabel:   "准备发送至 Muse Chat...",
		CreatedAt:    now,
		UpdatedAt:    now,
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
	activeBindingID := strings.TrimSpace(req.BindingID)
	activeProtocolMode := ""

	// ADR-0028: 若指定了 BindingID 或请求自动创建干净旁聊，解析目标会话与标准 Workspace 目录
	syncScopeKey := strings.TrimSpace(req.ScopeKey)
	if activeBindingID == "" && req.AutoCreateSideChat && (syncScopeKey != "" || strings.TrimSpace(req.SeriesID) != "" || strings.TrimSpace(req.ProjectID) != "" || strings.TrimSpace(req.BatchID) != "") {
		if scRes, scErr := p.GetLifecycleManager().CreateCleanSideChat(ctx, sess, MuseCreateSideChatRequest{
			ScopeKey:              syncScopeKey,
			SeriesID:              req.SeriesID,
			ProjectID:             req.ProjectID,
			EpisodeID:             req.EpisodeID,
			ShotID:                req.ShotID,
			BatchID:               req.BatchID,
			WorkspaceDir:          req.WorkspaceDir,
			WorkspaceRefs:         req.WorkspaceRefs,
			RequiredVaultAssetIDs: req.RequiredVaultAssetIDs,
			SeedVideoPath:         req.AnchorVideoPath,
			ParentTaskID:          req.ParentTaskID,
			ForceNew:              true,
		}); scErr == nil && scRes != nil && scRes.Binding != nil {
			activeBindingID = scRes.Binding.ID
			activeProtocolMode = scRes.Binding.ProtocolMode
			if syncScopeKey == "" {
				syncScopeKey = scRes.Binding.ScopeKey
			}
			if strings.TrimSpace(req.SessionID) == "" && scRes.Binding.UpstreamSessionID != "" {
				req.SessionID = scRes.Binding.UpstreamSessionID
			}
			if strings.TrimSpace(req.WorkspaceDir) == "" {
				req.WorkspaceDir = scRes.Binding.WorkspaceDir
			}
			if len(scRes.SeedWorkspaceRefs) > 0 {
				req.WorkspaceRefs = buildSideChatSeedRefs(scRes.ManifestPath, "", append(append([]string(nil), scRes.SeedWorkspaceRefs...), req.WorkspaceRefs...))
			}
			p.updateMuseChatTask(taskID, func(t *MuseChatSendTask) {
				t.BindingID = activeBindingID
				t.ProtocolMode = activeProtocolMode
				t.SessionID = req.SessionID
				t.WorkspaceDir = req.WorkspaceDir
			})
		}
	} else if activeBindingID != "" {
		if store := p.getMuseStore(); store != nil {
			if b, bErr := store.GetBindingByID(activeBindingID); bErr == nil && b != nil {
				if b.Status == "archived" || b.Status == "rolled_over" {
					p.updateMuseChatTask(taskID, func(t *MuseChatSendTask) {
						now := time.Now()
						t.Status = "FAILED"
						t.StageLabel = "会话已只读归档"
						t.Error = "当前绑定会话已归档（只读），请基于定稿新建干净旁聊继续微调"
						t.CompletedAt = &now
					})
					return
				}
				activeProtocolMode = b.ProtocolMode
				if syncScopeKey == "" {
					syncScopeKey = b.ScopeKey
				}
				if strings.TrimSpace(req.SessionID) == "" && b.UpstreamSessionID != "" {
					req.SessionID = b.UpstreamSessionID
				}
				if strings.TrimSpace(req.WorkspaceDir) == "" && b.WorkspaceDir != "" {
					req.WorkspaceDir = b.WorkspaceDir
				}
			}
		}
	}

	// ADR-0028 §9.1: 发送前自动完成缺失 workspace_refs / required_vault_asset_ids 按需懒同步
	var sendFallbackUploads []MuseFallbackUpload
	defer func() {
		CleanupMuseFallbackUploads(sendFallbackUploads)
	}()
	if len(req.WorkspaceRefs) > 0 || len(req.RequiredVaultAssetIDs) > 0 {
		if syncer := p.GetSyncer(); syncer != nil {
			if syncRes, sErr := syncer.SyncAssetsToAccount(ctx, sess, MuseSyncRequest{
				ScopeKey:      syncScopeKey,
				SeriesID:      req.SeriesID,
				ProjectID:     req.ProjectID,
				EpisodeID:     req.EpisodeID,
				BatchID:       req.BatchID,
				RootTaskID:    req.ParentTaskID,
				WorkspaceDir:  req.WorkspaceDir,
				VaultAssetIDs: req.RequiredVaultAssetIDs,
				WorkspaceRefs: req.WorkspaceRefs,
			}); sErr == nil && syncRes != nil {
				if strings.TrimSpace(req.WorkspaceDir) == "" && syncRes.WorkspaceDir != "" {
					req.WorkspaceDir = syncRes.WorkspaceDir
				}
				if syncScopeKey == "" && syncRes.ScopeKey != "" {
					syncScopeKey = syncRes.ScopeKey
				}
				if len(syncRes.ResolvedRefs) > 0 {
					req.WorkspaceRefs = syncRes.ResolvedRefs
				}
				if len(syncRes.FallbackUploads) > 0 {
					sendFallbackUploads = append(sendFallbackUploads, syncRes.FallbackUploads...)
					for _, fb := range syncRes.FallbackUploads {
						if strings.TrimSpace(fb.LocalTempPath) != "" {
							req.ExtraUploadLocalPaths = append(req.ExtraUploadLocalPaths, fb.LocalTempPath)
						}
					}
				}
			}
		}
	}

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
	if len(sendFallbackUploads) > 0 {
		p.GetSyncer().MarkFallbackUploadsSynced(sess.SessionID, syncScopeKey, sendFallbackUploads)
	}
	suggestFresh := false
	if activeBindingID != "" {
		var maxSeq int64
		msgDelta := 2
		if outcome != nil && len(outcome.NewMessages) > 0 {
			msgDelta = len(outcome.NewMessages)
			for _, m := range outcome.NewMessages {
				if m.Seq > maxSeq {
					maxSeq = m.Seq
				}
			}
		}
		if _, sf, rErr := p.GetLifecycleManager().RecordBindingActivity(activeBindingID, msgDelta, maxSeq); rErr == nil {
			suggestFresh = sf
		}
	}
	p.updateMuseChatTask(taskID, func(t *MuseChatSendTask) {
		now := time.Now()
		t.Status = "SUCCEEDED"
		t.Progress = 100
		t.StageLabel = "已完成本轮回复"
		if activeBindingID != "" {
			t.BindingID = activeBindingID
		}
		if activeProtocolMode != "" {
			t.ProtocolMode = activeProtocolMode
		}
		if req.WorkspaceDir != "" {
			t.WorkspaceDir = req.WorkspaceDir
		}
		t.SuggestFreshSideChat = suggestFresh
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

// SetStorageEngine 注入统一存储引擎（用于三级视频缓存解析：本地缓存 → 七牛云 → Muse 账号）。
func (p *MetaMuseProvider) SetStorageEngine(engine storage.StorageEngine) {
	if p == nil {
		return
	}
	p.videoResolverMu.Lock()
	p.storageEngine = engine
	p.videoResolverMu.Unlock()
}

// SetVideoTaskLookup 注入内存态视频任务线索读取函数（配合 VideoTaskRecord 数据库实现三级缓存解析）。
func (p *MetaMuseProvider) SetVideoTaskLookup(fn func() []MuseVideoTaskHint) {
	if p == nil {
		return
	}
	p.videoResolverMu.Lock()
	p.videoTaskLookup = fn
	p.videoResolverMu.Unlock()
}

func (p *MetaMuseProvider) getStorageEngine() storage.StorageEngine {
	if p == nil {
		return nil
	}
	p.videoResolverMu.RLock()
	eng := p.storageEngine
	p.videoResolverMu.RUnlock()
	return eng
}

func (p *MetaMuseProvider) collectMuseVideoTaskHints() []MuseVideoTaskHint {
	seen := make(map[string]int)
	var out []MuseVideoTaskHint

	addHint := func(h MuseVideoTaskHint) {
		tid := strings.TrimSpace(h.TaskID)
		if tid == "" {
			return
		}
		if idx, exists := seen[tid]; exists {
			cur := &out[idx]
			if cur.LocalFilePath == "" {
				cur.LocalFilePath = h.LocalFilePath
			}
			if cur.StorageURL == "" {
				cur.StorageURL = h.StorageURL
			}
			if cur.VideoURL == "" {
				cur.VideoURL = h.VideoURL
			}
			if cur.LocalURL == "" {
				cur.LocalURL = h.LocalURL
			}
			if cur.UpstreamAssetPath == "" {
				cur.UpstreamAssetPath = h.UpstreamAssetPath
			}
			if cur.UpstreamAssetURL == "" {
				cur.UpstreamAssetURL = h.UpstreamAssetURL
			}
			if cur.UpstreamMsgID == "" {
				cur.UpstreamMsgID = h.UpstreamMsgID
			}
			if cur.UpstreamSeq == 0 {
				cur.UpstreamSeq = h.UpstreamSeq
			}
			if cur.Status == "" {
				cur.Status = h.Status
			}
			return
		}
		seen[tid] = len(out)
		out = append(out, h)
	}

	p.videoResolverMu.RLock()
	lookupFn := p.videoTaskLookup
	p.videoResolverMu.RUnlock()
	if lookupFn != nil {
		for _, h := range lookupFn() {
			addHint(h)
		}
	}

	if gormDB := db.GetDB(); gormDB != nil {
		var records []db.VideoTaskRecord
		if err := gormDB.Order("created_at desc").Limit(500).Find(&records).Error; err == nil {
			for _, r := range records {
				localURL := ""
				if r.Status == "SUCCEEDED" && r.VideoURL != "" {
					localURL = "/v1/videos/files/" + r.TaskID
				}
				addHint(MuseVideoTaskHint{
					TaskID:            r.TaskID,
					VidID:             r.VidID,
					AccountEmail:      r.AccountEmail,
					VideoURL:          r.VideoURL,
					LocalURL:          localURL,
					LocalFilePath:     r.LocalFilePath,
					StorageURL:        r.StorageURL,
					UpstreamSessionID: r.UpstreamSessionID,
					UpstreamMsgID:     r.UpstreamMsgID,
					UpstreamSeq:       r.UpstreamSeq,
					UpstreamAssetPath: r.UpstreamAssetPath,
					UpstreamAssetURL:  r.UpstreamAssetURL,
					Status:            r.Status,
				})
			}
		}
	}

	return out
}

func matchMuseVideoTaskHint(hints []MuseVideoTaskHint, video MuseChatVideo, msgID string, msgSeq int64, anchorTaskID string, isAnchorMsg bool) *MuseVideoTaskHint {
	if len(hints) == 0 {
		return nil
	}
	normVidPath := strings.ToLower(normalizeMuseWorkspacePath(video.Path, video.OriginalURL))
	origURL := strings.TrimSpace(video.OriginalURL)
	vidTaskID := strings.TrimSpace(video.TaskID)
	urlFileID := extractVideoFileIDFromURL(video.LocalURL)
	cleanMsgID := strings.TrimSpace(msgID)

	bestScore := 0
	var best *MuseVideoTaskHint
	for i := range hints {
		h := &hints[i]
		score := 0
		if vidTaskID != "" && h.TaskID == vidTaskID {
			score = 100
		} else if isAnchorMsg && anchorTaskID != "" && h.TaskID == anchorTaskID {
			score = 95
		} else if normVidPath != "" {
			hp := strings.ToLower(normalizeMuseWorkspacePath(h.UpstreamAssetPath, h.UpstreamAssetURL))
			if hp != "" && hp == normVidPath {
				score = 90
			}
		}
		if score == 0 && origURL != "" && strings.TrimSpace(h.UpstreamAssetURL) == origURL {
			score = 85
		}
		if score == 0 && cleanMsgID != "" && strings.TrimSpace(h.UpstreamMsgID) == cleanMsgID {
			score = 80
		}
		if score == 0 && urlFileID != "" && (h.TaskID == urlFileID || extractVideoFileIDFromURL(h.VideoURL) == urlFileID) {
			score = 75
		}
		if score == 0 && msgSeq > 0 && h.UpstreamSeq == msgSeq && normVidPath == "" && origURL == "" {
			score = 60
		}
		if score == 0 {
			continue
		}
		if strings.EqualFold(h.Status, "SUCCEEDED") {
			score += 5
		}
		if h.StorageURL != "" || h.LocalFilePath != "" {
			score += 2
		}
		if score > bestScore {
			bestScore = score
			best = h
		}
	}
	return best
}

type museVideoResolveOpts struct {
	MsgID               string
	MsgSeq              int64
	AnchorTaskID        string
	IsAnchorMsg         bool
	AllowRemoteDownload bool
	Hints               []MuseVideoTaskHint
	QiniuListed         map[string]bool
}

func (p *MetaMuseProvider) loadQiniuVideosPrefixMap(ctx context.Context) map[string]bool {
	eng := p.getStorageEngine()
	if eng == nil {
		return nil
	}
	te, isTiered := eng.(*storage.TieredStorageEngine)
	if !isTiered || te == nil || te.GetQiniuClient() == nil {
		return nil
	}
	items, err := te.ListPrefix(ctx, "videos")
	if err != nil || len(items) == 0 {
		return nil
	}
	out := make(map[string]bool, len(items))
	for _, it := range items {
		norm := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(it), "\\", "/"), "storage/")
		if norm != "" {
			out[norm] = true
		}
	}
	return out
}

func (p *MetaMuseProvider) resolveMessagesVideos(ctx context.Context, accountID string, msgs []MuseChatMessage, anchorTaskID, anchorMsgID string, anchorSeq int64) {
	if len(msgs) == 0 {
		return
	}
	hints := p.collectMuseVideoTaskHints()
	qiniuListed := p.loadQiniuVideosPrefixMap(ctx)
	for i := range msgs {
		if len(msgs[i].Videos) == 0 {
			continue
		}
		isAnchor := (anchorMsgID != "" && msgs[i].MessageID == anchorMsgID) || (anchorSeq > 0 && msgs[i].Seq == anchorSeq)
		for j := range msgs[i].Videos {
			resolved, _ := p.resolveMuseChatVideoWithTiers(ctx, accountID, msgs[i].Videos[j], museVideoResolveOpts{
				MsgID:               msgs[i].MessageID,
				MsgSeq:              msgs[i].Seq,
				AnchorTaskID:        anchorTaskID,
				IsAnchorMsg:         isAnchor,
				AllowRemoteDownload: false,
				Hints:               hints,
				QiniuListed:         qiniuListed,
			})
			msgs[i].Videos[j] = resolved
		}
	}
}

func (p *MetaMuseProvider) resolveMuseChatVideoWithTiers(ctx context.Context, accountID string, video MuseChatVideo, opts museVideoResolveOpts) (MuseChatVideo, bool) {
	eng := p.getStorageEngine()
	hints := opts.Hints
	if hints == nil {
		hints = p.collectMuseVideoTaskHints()
	}
	matched := matchMuseVideoTaskHint(hints, video, opts.MsgID, opts.MsgSeq, opts.AnchorTaskID, opts.IsAnchorMsg)
	if matched != nil {
		if video.TaskID == "" {
			video.TaskID = matched.TaskID
		}
		if video.StorageURL == "" && matched.StorageURL != "" {
			video.StorageURL = matched.StorageURL
		}
	}

	// 汇总所有候选 ID（优先任务 ID，其次提取子 ID，最后 hash cacheID）
	var candidateIDs []string
	seenCand := make(map[string]bool)
	addCand := func(raw string) {
		clean := strings.TrimSuffix(strings.TrimSpace(raw), ".mp4")
		if clean == "" || strings.Contains(clean, "..") || strings.ContainsAny(clean, "/\\") || seenCand[clean] {
			return
		}
		seenCand[clean] = true
		candidateIDs = append(candidateIDs, clean)
	}
	if matched != nil {
		addCand(matched.TaskID)
		addCand(extractVideoFileIDFromURL(matched.VideoURL))
		addCand(extractVideoFileIDFromURL(matched.LocalURL))
	}
	addCand(video.TaskID)
	if opts.IsAnchorMsg {
		addCand(opts.AnchorTaskID)
	}
	addCand(extractVideoFileIDFromURL(video.LocalURL))
	if strings.TrimSpace(video.Path) != "" || strings.TrimSpace(video.OriginalURL) != "" {
		addCand(museChatVideoCacheID(accountID, video))
	}

	// ── 优先级 1：本地磁盘缓存 (data/videos/*.mp4、data/storage/videos/*.mp4、LocalFilePath) ──
	for _, cid := range candidateIDs {
		if checkLocalVideoIDExists(cid, eng) {
			video.LocalURL = "/v1/videos/files/" + cid
			video.Source = "local"
			return video, true
		}
	}
	if matched != nil && strings.TrimSpace(matched.LocalFilePath) != "" {
		if st, err := os.Stat(strings.TrimSpace(matched.LocalFilePath)); err == nil && !st.IsDir() && st.Size() > 0 {
			id := matched.TaskID
			if id == "" && len(candidateIDs) > 0 {
				id = candidateIDs[0]
			}
			if id != "" {
				video.LocalURL = "/v1/videos/files/" + id
				video.Source = "local"
				return video, true
			}
		}
	}

	// ── 优先级 2：远程七牛云存储 (storage_url 或 TieredStorageEngine 七牛 L2) ──
	var qiniuClient *storage.QiniuClient
	if te, ok := eng.(*storage.TieredStorageEngine); ok && te != nil {
		qiniuClient = te.GetQiniuClient()
	}

	remoteStorageURL := strings.TrimSpace(video.StorageURL)
	if remoteStorageURL == "" && matched != nil {
		remoteStorageURL = strings.TrimSpace(matched.StorageURL)
	}

	if strings.HasPrefix(remoteStorageURL, "http://") || strings.HasPrefix(remoteStorageURL, "https://") {
		playableURL := remoteStorageURL
		if qiniuClient != nil {
			playableURL = qiniuClient.SignURLIfMatching(remoteStorageURL)
		}
		video.StorageURL = remoteStorageURL
		if !opts.AllowRemoteDownload {
			video.LocalURL = playableURL
			video.Source = "qiniu"
			return video, true
		}

		// 若 storageEngine 为分层七牛引擎，优先通过引擎 Read（自动回填 L1）
		if te, ok := eng.(*storage.TieredStorageEngine); ok && te != nil && te.GetQiniuClient() != nil {
			for _, cid := range candidateIDs {
				if data, readErr := te.Read(ctx, "videos/"+cid+".mp4"); readErr == nil && len(data) > 0 {
					video.LocalURL = "/v1/videos/files/" + cid
					video.Source = "qiniu"
					if video.ByteLen == 0 {
						video.ByteLen = int64(len(data))
					}
					return video, true
				}
			}
		}

		// 直接从七牛 storage_url 下载回填到本地 data/videos/<saveID>.mp4
		dlCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		req, reqErr := http.NewRequestWithContext(dlCtx, http.MethodGet, playableURL, nil)
		if reqErr == nil {
			resp, respErr := (&http.Client{Timeout: 45 * time.Second}).Do(req)
			if respErr == nil {
				func() {
					defer resp.Body.Close()
					if resp.StatusCode >= 200 && resp.StatusCode < 300 {
						data, readErr := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
						if readErr == nil && len(data) > 0 {
							saveID := ""
							if len(candidateIDs) > 0 {
								saveID = candidateIDs[0]
							} else {
								saveID = museChatVideoCacheID(accountID, video)
							}
							outDir := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos"))
							_ = os.MkdirAll(outDir, 0755)
							outPath := filepath.Join(outDir, saveID+".mp4")
							if wErr := os.WriteFile(outPath, data, 0644); wErr == nil {
								video.LocalURL = "/v1/videos/files/" + saveID
								video.Source = "qiniu"
								if video.ByteLen == 0 {
									video.ByteLen = int64(len(data))
								}
								return
							}
						}
					} else if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
						// 明确 404/410 说明七牛侧对象已不存在，允许继续检查/回退 Muse
						playableURL = ""
					}
				}()
			}
		}
		cancel()

		if video.Source == "qiniu" && video.LocalURL != "" {
			return video, true
		}
		if playableURL != "" {
			// 七牛地址存在但服务端网络直连受限或无需重传：直接复用七牛地址供前端播放，绝不绕去启动 Muse 浏览器
			video.LocalURL = playableURL
			video.Source = "qiniu"
			return video, true
		}
	}

	// 检查分层存储引擎（TieredStorageEngine 七牛云 L2 或显式非本地远程引擎）
	var relCandidates []string
	if strings.HasPrefix(remoteStorageURL, "/storage/") {
		relCandidates = append(relCandidates, strings.TrimPrefix(remoteStorageURL, "/storage/"))
	}
	for _, cid := range candidateIDs {
		relCandidates = append(relCandidates, "videos/"+cid+".mp4")
	}

	if te, ok := eng.(*storage.TieredStorageEngine); ok && te != nil && te.GetQiniuClient() != nil {
		for idx, rel := range relCandidates {
			cid := extractVideoFileIDFromURL("/storage/" + rel)
			if cid == "" && idx < len(candidateIDs) {
				cid = candidateIDs[idx]
			}
			if !opts.AllowRemoteDownload {
				if qURL, exists := te.QiniuObjectURL(ctx, rel, opts.QiniuListed); exists {
					if qURL != "" && video.StorageURL == "" {
						video.StorageURL = qURL
					}
					if cid != "" {
						video.LocalURL = "/v1/videos/files/" + cid
					} else if qURL != "" {
						video.LocalURL = qURL
					}
					video.Source = "qiniu"
					return video, true
				}
			} else {
				if data, readErr := te.Read(ctx, rel); readErr == nil && len(data) > 0 {
					if cid == "" {
						cid = museChatVideoCacheID(accountID, video)
					}
					if qURL := te.GetQiniuClient().DownloadURL("storage/" + rel); qURL != "" && video.StorageURL == "" {
						video.StorageURL = qURL
					}
					video.LocalURL = "/v1/videos/files/" + cid
					video.Source = "qiniu"
					if video.ByteLen == 0 {
						video.ByteLen = int64(len(data))
					}
					return video, true
				}
			}
		}
	} else if mse, ok := eng.(storage.MediaStorageEngine); ok && mse != nil && eng.Type() != "local" && eng.Type() != "memory" {
		for _, rel := range relCandidates {
			cid := extractVideoFileIDFromURL("/storage/" + rel)
			if !opts.AllowRemoteDownload {
				if mse.Exists(ctx, rel) && cid != "" {
					video.LocalURL = "/v1/videos/files/" + cid
					video.Source = "qiniu"
					return video, true
				}
			} else if data, readErr := mse.Read(ctx, rel); readErr == nil && len(data) > 0 {
				if cid == "" {
					cid = museChatVideoCacheID(accountID, video)
				}
				outDir := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos"))
				_ = os.MkdirAll(outDir, 0755)
				_ = os.WriteFile(filepath.Join(outDir, cid+".mp4"), data, 0644)
				video.LocalURL = "/v1/videos/files/" + cid
				video.Source = "qiniu"
				if video.ByteLen == 0 {
					video.ByteLen = int64(len(data))
				}
				return video, true
			}
		}
	}

	return video, false
}

// MaterializeMuseChatVideo 按严格三级优先级（本地缓存 → 七牛云存储 → Muse 账号兜底）将视频解析/物化为可播放地址。
func (p *MetaMuseProvider) MaterializeMuseChatVideo(ctx context.Context, accountID string, video MuseChatVideo) (MuseChatVideo, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return video, err
	}
	if resolved, ok := p.resolveMuseChatVideoWithTiers(ctx, sess.SessionID, video, museVideoResolveOpts{
		AnchorTaskID:        video.TaskID,
		IsAnchorMsg:         video.TaskID != "",
		AllowRemoteDownload: true,
	}); ok {
		return resolved, nil
	}
	mat, matErr := p.getChatTransport().MaterializeVideo(ctx, sess, video)
	if matErr != nil {
		return mat, matErr
	}
	if mat.Source == "" {
		mat.Source = "muse"
	}
	return mat, nil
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

	// ADR-0028: 定稿联动旁聊自动归档、manifest.md finals/ 更新与主聊 Rollover 检查
	var archivedBinding *db.MuseSessionBindingRecord
	archivedSideChat := false
	finalWorkspacePath := ""
	manifestVersion := 0
	masterRolledOver := false
	newMasterBindingID := ""

	shouldArchive := true
	if req.ArchiveSideChat != nil {
		shouldArchive = *req.ArchiveSideChat
	}
	shouldWriteBack := true
	if req.WriteBackFinal != nil {
		shouldWriteBack = *req.WriteBackFinal
	}
	bindingID := strings.TrimSpace(req.BindingID)
	if bindingID == "" && strings.TrimSpace(req.SessionID) != "" {
		if store := p.getMuseStore(); store != nil {
			if found, fErr := store.FindBindingByUpstreamSession(sess.SessionID, req.SessionID); fErr == nil && found != nil && found.Role == MuseRoleSideChat && found.Status == "active" {
				bindingID = found.ID
			}
		}
	}
	if (bindingID != "" || strings.TrimSpace(req.ScopeKey) != "") && (shouldArchive || shouldWriteBack) {
		confirmPath := strings.TrimSpace(req.VideoPath)
		if confirmPath == "" && confirmedVideo != nil {
			confirmPath = strings.TrimSpace(confirmedVideo.Path)
		}
		if lcRes, lcErr := p.GetLifecycleManager().ConfirmAndArchiveSideChat(ctx, sess, MuseConfirmBindingRequest{
			BindingID:       bindingID,
			ScopeKey:        req.ScopeKey,
			SeriesID:        req.SeriesID,
			ProjectID:       req.ProjectID,
			EpisodeID:       req.EpisodeID,
			ShotID:          req.ShotID,
			BatchID:         req.BatchID,
			RootTaskID:      req.RootTaskID,
			ConfirmedTaskID: firstNonEmptyStr(req.ParentTaskID, req.RootTaskID),
			SourceVideoPath: confirmPath,
			DurationSec:     req.Duration,
			Note:            truncateRunes(cleanMuseSingleLine(firstNonEmptyStr(req.Prompt, req.Label)), 36),
			WriteBackFinal:  shouldWriteBack,
			ArchiveSideChat: shouldArchive,
		}); lcErr == nil && lcRes != nil {
			archivedBinding = lcRes.Binding
			archivedSideChat = lcRes.Archived
			finalWorkspacePath = lcRes.FinalWorkspacePath
			manifestVersion = lcRes.ManifestVersion
			masterRolledOver = lcRes.MasterRolledOver
			newMasterBindingID = lcRes.NewMasterBindingID
		}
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
	if archivedSideChat {
		msg += "，旁聊已自动归档"
	}
	return &MuseChatConfirmResult{
		OK:                 true,
		AccountID:          sess.SessionID,
		AccountEmail:       sess.Email,
		SessionID:          strings.TrimSpace(req.SessionID),
		MessageID:          strings.TrimSpace(req.MessageID),
		Video:              confirmedVideo,
		SessionClosed:      closed,
		Binding:            archivedBinding,
		ArchivedSideChat:   archivedSideChat,
		FinalWorkspacePath: finalWorkspacePath,
		ManifestVersion:    manifestVersion,
		MasterRolledOver:   masterRolledOver,
		NewMasterBindingID: newMasterBindingID,
		Message:            msg,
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
	if t != nil && t.provider != nil {
		api := strings.TrimSpace(t.provider.apiURL)
		if strings.Contains(api, "127.0.0.1") || strings.Contains(api, "localhost") || strings.Contains(api, ".test") {
			return nil, fmt.Errorf("%w: local mock api mode skips headless Chrome", ErrMuseMethodUnsupported)
		}
	}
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
		return nil, formatMuseProxyActionError("初始化 Muse 页面失败", sess.Proxy, err)
	}
	injectMuseCookiesToCDP(bCtx, sess.Cookie)
	installMuseProtoHook(bCtx)

	if _, err := chromedp.Run(bCtx, chromedp.Navigate(targetURL)); err != nil {
		finishInit()
		bCancel()
		allocCancel()
		return nil, formatMuseProxyActionError("加载 Muse Chat 页面失败", sess.Proxy, err)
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
	for _, localPath := range req.ExtraUploadLocalPaths {
		if strings.TrimSpace(localPath) == "" {
			continue
		}
		hasInput, _ := chromedp.Run(bCtx, chromedp.Evaluate[bool](`document.querySelector('input[type="file"]') !== null`))
		if !hasInput {
			_, _ = chromedp.Run(bCtx, chromedp.Evaluate[bool](`(() => {
				const btn = document.querySelector('button[aria-label*="上传"], button[aria-label*="图片"], button[aria-label*="附件"], button[aria-label*="Upload"], button[aria-label*="Attach"], button[aria-label*="Image"]');
				if (btn) { btn.click(); return true; }
				return false;
			})()`))
			time.Sleep(600 * time.Millisecond)
		}
		if upErr := chromedp.Do(bCtx, chromedp.SetUploadFiles(`input[type="file"]`, []string{localPath})); upErr == nil {
			time.Sleep(1200 * time.Millisecond)
		}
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
		WorkspaceDir:    req.WorkspaceDir,
		WorkspaceRefs:   req.WorkspaceRefs,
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

func parseMuseCreatedSessionJSON(raw []byte, fallbackTitle string, isThread bool) (MuseChatSession, error) {
	var env struct {
		OK        *bool            `json:"ok"`
		SessionID string           `json:"session_id"`
		ID        string           `json:"id"`
		Title     string           `json:"title"`
		Session   *MuseChatSession `json:"session"`
		Thread    *MuseChatSession `json:"thread"`
		Result    *struct {
			SessionID string           `json:"session_id"`
			ID        string           `json:"id"`
			Title     string           `json:"title"`
			Session   *MuseChatSession `json:"session"`
			Thread    *MuseChatSession `json:"thread"`
		} `json:"result"`
		Error interface{} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return MuseChatSession{}, fmt.Errorf("解析 Muse 创建会话响应失败: %w", err)
	}
	if env.OK != nil && !*env.OK {
		return MuseChatSession{}, fmt.Errorf("Muse 创建会话失败: %v", env.Error)
	}
	var out MuseChatSession
	switch {
	case env.Session != nil && strings.TrimSpace(env.Session.SessionID) != "":
		out = *env.Session
	case env.Thread != nil && strings.TrimSpace(env.Thread.SessionID) != "":
		out = *env.Thread
	case env.Result != nil && env.Result.Session != nil && strings.TrimSpace(env.Result.Session.SessionID) != "":
		out = *env.Result.Session
	case env.Result != nil && env.Result.Thread != nil && strings.TrimSpace(env.Result.Thread.SessionID) != "":
		out = *env.Result.Thread
	default:
		sid := firstNonEmptyStr(env.SessionID, env.ID)
		if sid == "" && env.Result != nil {
			sid = firstNonEmptyStr(env.Result.SessionID, env.Result.ID)
		}
		title := firstNonEmptyStr(env.Title, fallbackTitle)
		if title == "" && env.Result != nil {
			title = env.Result.Title
		}
		out = MuseChatSession{
			SessionID:       sid,
			Title:           title,
			IsPrimary:       false,
			IsThread:        isThread,
			CanSendMessages: true,
			CreatedAtMs:     time.Now().UnixMilli(),
			UpdatedAtMs:     time.Now().UnixMilli(),
		}
	}
	if strings.TrimSpace(out.SessionID) == "" {
		return MuseChatSession{}, errors.New("Muse 创建会话响应缺少 session_id")
	}
	if strings.TrimSpace(out.Title) == "" {
		out.Title = firstNonEmptyStr(fallbackTitle, "会话 "+out.SessionID[:min(8, len(out.SessionID))])
	}
	out.CanSendMessages = true
	return out, nil
}

func parseMuseWorkspaceListJSON(raw []byte, baseDir string) ([]MuseWorkspaceFile, error) {
	type rawEntry struct {
		Name      string `json:"name"`
		Path      string `json:"path"`
		URI       string `json:"uri"`
		IsDir     bool   `json:"is_dir"`
		Dir       bool   `json:"dir"`
		Type      string `json:"type"`
		Size      int64  `json:"size"`
		SizeBytes int64  `json:"size_bytes"`
		ModTimeMs int64  `json:"mtime_ms"`
		UpdatedMs int64  `json:"updated_at_ms"`
	}
	var env struct {
		OK      *bool      `json:"ok"`
		Entries []rawEntry `json:"entries"`
		Files   []rawEntry `json:"files"`
		Items   []rawEntry `json:"items"`
		Result  *struct {
			Entries []rawEntry `json:"entries"`
			Files   []rawEntry `json:"files"`
			Items   []rawEntry `json:"items"`
		} `json:"result"`
		Error interface{} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("解析 Muse Workspace 文件列表失败: %w", err)
	}
	if env.OK != nil && !*env.OK {
		return nil, fmt.Errorf("Muse fs.list 返回失败: %v", env.Error)
	}
	list := env.Entries
	if len(list) == 0 {
		list = env.Files
	}
	if len(list) == 0 {
		list = env.Items
	}
	if len(list) == 0 && env.Result != nil {
		list = env.Result.Entries
		if len(list) == 0 {
			list = env.Result.Files
		}
		if len(list) == 0 {
			list = env.Result.Items
		}
	}
	normBase := strings.TrimRight(normalizeMuseWorkspacePath(baseDir, ""), "/")
	out := make([]MuseWorkspaceFile, 0, len(list))
	for _, it := range list {
		rawPath := firstNonEmptyStr(it.Path, it.URI)
		if rawPath == "" && strings.TrimSpace(it.Name) != "" && normBase != "" {
			rawPath = normBase + "/" + strings.TrimLeft(strings.TrimSpace(it.Name), "/")
		}
		np := normalizeMuseWorkspacePath(rawPath, "")
		if np == "" {
			continue
		}
		sz := it.Size
		if sz == 0 {
			sz = it.SizeBytes
		}
		mod := it.ModTimeMs
		if mod == 0 {
			mod = it.UpdatedMs
		}
		isDir := it.IsDir || it.Dir || strings.EqualFold(it.Type, "dir") || strings.EqualFold(it.Type, "directory")
		name := strings.TrimSpace(it.Name)
		if name == "" {
			name = filepath.Base(np)
		}
		out = append(out, MuseWorkspaceFile{
			Path:       np,
			SandboxURI: ToSandboxWorkspaceURI(np),
			Name:       name,
			Group:      ClassifyMuseWorkspaceGroup(normBase, np),
			IsDir:      isDir,
			Size:       sz,
			ModTimeMs:  mod,
			Synced:     true,
			Source:     MuseWorkspaceSourceNoiseFS,
		})
	}
	return out, nil
}

func (t *cdpMuseChatTransport) CreateSession(ctx context.Context, sess *metaMuseSession, req MuseCreateSessionRequest) (MuseChatSession, error) {
	bs := t.getOrCreateSession(sess)
	bs.mu.Lock()
	defer bs.mu.Unlock()

	bCtx, err := t.ensureReadyPage(ctx, bs, sess, "/")
	if err != nil {
		return MuseChatSession{}, err
	}

	methods := MuseRPCMethodCatalog.ThreadCreate
	if req.IsSideChat {
		methods = MuseRPCMethodCatalog.SideChatCreate
	}
	var lastErr error
	allUnsupported := true
	for _, method := range methods {
		params := map[string]any{
			"title":     strings.TrimSpace(req.Title),
			"is_thread": true,
		}
		if req.IsSideChat {
			params["kind"] = "sidechat"
			params["is_sidechat"] = true
		} else if strings.TrimSpace(req.Kind) != "" {
			params["kind"] = strings.TrimSpace(req.Kind)
		}
		if pid := strings.TrimSpace(req.ParentSessionID); pid != "" {
			params["parent_session_id"] = pid
		}
		if wd := strings.TrimSpace(req.WorkspaceDir); wd != "" {
			params["workspace_dir"] = wd
		}
		raw, rpcErr := callMuseNoiseRPC(ctx, bCtx, method, params)
		if rpcErr == nil {
			created, parseErr := parseMuseCreatedSessionJSON(raw, req.Title, true)
			if parseErr == nil && created.SessionID != "" {
				return created, nil
			}
			lastErr = parseErr
			allUnsupported = false
			continue
		}
		lastErr = rpcErr
		if !IsUnsupportedMuseRPCError(rpcErr) {
			allUnsupported = false
		}
	}

	// L2 独立 Thread DOM 兜底：若 Noise RPC 暂未命中且允许创建独立 Thread，尝试页面「新建对话/Thread」按钮
	if !req.IsSideChat {
		beforeRaw, _ := callMuseNoiseRPC(ctx, bCtx, "sessions.list", map[string]any{"include_peer_sidechats": true})
		beforeList, _ := parseMuseChatSessionsJSON(beforeRaw)
		beforeSet := make(map[string]bool, len(beforeList))
		for _, s := range beforeList {
			beforeSet[s.SessionID] = true
		}
		clicked, _ := chromedp.Run(bCtx, chromedp.Evaluate[bool](`(() => {
			const selectors = [
				'button[aria-label*="New chat"]',
				'button[aria-label*="New thread"]',
				'button[aria-label*="新建"]',
				'a[href*="/thread/new"]',
				'button[data-testid*="new-chat"]',
				'button[data-testid*="new-thread"]'
			];
			for (const sel of selectors) {
				const el = document.querySelector(sel);
				if (el) { el.click(); return true; }
			}
			return false;
		})()`))
		if clicked {
			time.Sleep(1500 * time.Millisecond)
			curURL, _ := chromedp.Run(bCtx, chromedp.Location())
			if idx := strings.Index(curURL, "/thread/"); idx >= 0 {
				sid := strings.Trim(strings.SplitN(curURL[idx+len("/thread/"):], "?", 2)[0], "/")
				if sid != "" && sid != "new" {
					bs.currentRoute = "/thread/" + sid
					return MuseChatSession{
						SessionID:       sid,
						Title:           firstNonEmptyStr(req.Title, "线程 "+sid[:min(8, len(sid))]),
						IsPrimary:       false,
						IsThread:        true,
						CanSendMessages: true,
						CreatedAtMs:     time.Now().UnixMilli(),
						UpdatedAtMs:     time.Now().UnixMilli(),
					}, nil
				}
			}
			afterRaw, _ := callMuseNoiseRPC(ctx, bCtx, "sessions.list", map[string]any{"include_peer_sidechats": true})
			afterList, _ := parseMuseChatSessionsJSON(afterRaw)
			for _, s := range afterList {
				if !beforeSet[s.SessionID] && !s.IsPrimary {
					return s, nil
				}
			}
		}
	}

	if allUnsupported {
		if lastErr != nil {
			return MuseChatSession{}, fmt.Errorf("%w: %v", ErrMuseMethodUnsupported, lastErr)
		}
		return MuseChatSession{}, ErrMuseMethodUnsupported
	}
	if lastErr != nil {
		return MuseChatSession{}, lastErr
	}
	return MuseChatSession{}, ErrMuseMethodUnsupported
}

func (t *cdpMuseChatTransport) ArchiveSession(ctx context.Context, sess *metaMuseSession, upstreamSessionID string) error {
	cleanID := strings.TrimSpace(upstreamSessionID)
	if cleanID == "" {
		return nil
	}
	bs := t.getOrCreateSession(sess)
	bs.mu.Lock()
	defer bs.mu.Unlock()

	bCtx, err := t.ensureReadyPage(ctx, bs, sess, bs.currentRoute)
	if err != nil {
		return err
	}
	var lastErr error
	allUnsupported := true
	for _, method := range MuseRPCMethodCatalog.SessionArchive {
		params := map[string]any{
			"id":         cleanID,
			"session_id": cleanID,
		}
		if method == "sessions.update" {
			params["archived"] = true
		}
		raw, rpcErr := callMuseNoiseRPC(ctx, bCtx, method, params)
		if rpcErr == nil {
			var env struct {
				OK    *bool       `json:"ok"`
				Error interface{} `json:"error"`
			}
			if json.Unmarshal(raw, &env) != nil || env.OK == nil || *env.OK {
				return nil
			}
			rpcErr = fmt.Errorf("archive failed: %v", env.Error)
		}
		lastErr = rpcErr
		if !IsUnsupportedMuseRPCError(rpcErr) {
			allUnsupported = false
		}
	}
	if allUnsupported {
		if lastErr != nil {
			return fmt.Errorf("%w: %v", ErrMuseMethodUnsupported, lastErr)
		}
		return ErrMuseMethodUnsupported
	}
	return lastErr
}

func (t *cdpMuseChatTransport) ListWorkspaceFiles(ctx context.Context, sess *metaMuseSession, workspaceDir string) ([]MuseWorkspaceFile, error) {
	bs := t.getOrCreateSession(sess)
	bs.mu.Lock()
	defer bs.mu.Unlock()

	bCtx, err := t.ensureReadyPage(ctx, bs, sess, bs.currentRoute)
	if err != nil {
		return nil, err
	}
	normDir := strings.TrimRight(normalizeMuseWorkspacePath(workspaceDir, ""), "/")
	if normDir == "" {
		normDir = "/workspace"
	}
	var lastErr error
	allUnsupported := true
	for _, method := range MuseRPCMethodCatalog.FSList {
		raw, rpcErr := callMuseNoiseRPC(ctx, bCtx, method, map[string]any{
			"path":      normDir,
			"recursive": true,
		})
		if rpcErr == nil {
			files, parseErr := parseMuseWorkspaceListJSON(raw, normDir)
			if parseErr == nil {
				return files, nil
			}
			lastErr = parseErr
			allUnsupported = false
			continue
		}
		lastErr = rpcErr
		if !IsUnsupportedMuseRPCError(rpcErr) {
			allUnsupported = false
		}
	}
	if allUnsupported {
		if lastErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrMuseMethodUnsupported, lastErr)
		}
		return nil, ErrMuseMethodUnsupported
	}
	return nil, lastErr
}

func (t *cdpMuseChatTransport) StatWorkspaceFile(ctx context.Context, sess *metaMuseSession, workspacePath string) (*MuseWorkspaceFile, error) {
	bs := t.getOrCreateSession(sess)
	bs.mu.Lock()
	defer bs.mu.Unlock()

	bCtx, err := t.ensureReadyPage(ctx, bs, sess, bs.currentRoute)
	if err != nil {
		return nil, err
	}
	normPath := normalizeMuseWorkspacePath(workspacePath, "")
	var lastErr error
	allUnsupported := true
	for _, method := range MuseRPCMethodCatalog.FSStat {
		raw, rpcErr := callMuseNoiseRPC(ctx, bCtx, method, map[string]any{"path": normPath})
		if rpcErr == nil {
			var res struct {
				OK        *bool       `json:"ok"`
				Exists    *bool       `json:"exists"`
				IsDir     bool        `json:"is_dir"`
				Size      int64       `json:"size"`
				SizeBytes int64       `json:"size_bytes"`
				ModTimeMs int64       `json:"mtime_ms"`
				Error     interface{} `json:"error"`
			}
			if json.Unmarshal(raw, &res) == nil {
				if res.OK != nil && !*res.OK {
					lastErr = fmt.Errorf("fs.stat failed: %v", res.Error)
					allUnsupported = false
					continue
				}
				if res.Exists != nil && !*res.Exists {
					return nil, os.ErrNotExist
				}
				sz := res.Size
				if sz == 0 {
					sz = res.SizeBytes
				}
				return &MuseWorkspaceFile{
					Path:       normPath,
					SandboxURI: ToSandboxWorkspaceURI(normPath),
					Name:       filepath.Base(normPath),
					Group:      ClassifyMuseWorkspaceGroup("", normPath),
					IsDir:      res.IsDir,
					Size:       sz,
					ModTimeMs:  res.ModTimeMs,
					Synced:     true,
					Source:     MuseWorkspaceSourceNoiseFS,
				}, nil
			}
		}
		lastErr = rpcErr
		if !IsUnsupportedMuseRPCError(rpcErr) {
			allUnsupported = false
		}
	}
	if allUnsupported {
		if lastErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrMuseMethodUnsupported, lastErr)
		}
		return nil, ErrMuseMethodUnsupported
	}
	return nil, lastErr
}

func (t *cdpMuseChatTransport) WriteWorkspaceFile(ctx context.Context, sess *metaMuseSession, workspacePath string, data []byte, mimeType string) error {
	bs := t.getOrCreateSession(sess)
	bs.mu.Lock()
	defer bs.mu.Unlock()

	bCtx, err := t.ensureReadyPage(ctx, bs, sess, bs.currentRoute)
	if err != nil {
		return err
	}
	normPath := normalizeMuseWorkspacePath(workspacePath, "")
	if normPath == "" {
		return errors.New("empty workspace path")
	}
	parentDir := strings.TrimRight(strings.ReplaceAll(filepath.Dir(normPath), "\\", "/"), "/")
	if parentDir != "" && parentDir != "/" && parentDir != "/workspace" {
		for _, mkMethod := range MuseRPCMethodCatalog.FSMkdir {
			if _, mkErr := callMuseNoiseRPC(ctx, bCtx, mkMethod, map[string]any{
				"path":      parentDir,
				"recursive": true,
			}); mkErr == nil {
				break
			}
		}
	}

	const chunkSize = 1024 * 1024 // 1MB chunks to prevent OOM over CDP/Noise-XX
	var lastErr error
	allUnsupported := true
	for _, writeMethod := range MuseRPCMethodCatalog.FSWrite {
		writeOK := true
		for offset := 0; offset < len(data) || (len(data) == 0 && offset == 0); offset += chunkSize {
			end := offset + chunkSize
			if end > len(data) {
				end = len(data)
			}
			chunk := data[offset:end]
			eof := end >= len(data)
			params := map[string]any{
				"path":        normPath,
				"offset":      offset,
				"data_base64": base64.StdEncoding.EncodeToString(chunk),
				"append":      offset > 0,
				"eof":         eof,
				"mime_type":   strings.TrimSpace(mimeType),
			}
			raw, rpcErr := callMuseNoiseRPC(ctx, bCtx, writeMethod, params)
			if rpcErr != nil {
				lastErr = rpcErr
				if !IsUnsupportedMuseRPCError(rpcErr) {
					allUnsupported = false
				}
				writeOK = false
				break
			}
			var env struct {
				OK    *bool       `json:"ok"`
				Error interface{} `json:"error"`
			}
			if json.Unmarshal(raw, &env) == nil && env.OK != nil && !*env.OK {
				lastErr = fmt.Errorf("fs.write failed: %v", env.Error)
				allUnsupported = false
				writeOK = false
				break
			}
			if len(data) == 0 {
				break
			}
		}
		if writeOK {
			return nil
		}
	}
	if allUnsupported {
		if lastErr != nil {
			return fmt.Errorf("%w: %v", ErrMuseMethodUnsupported, lastErr)
		}
		return ErrMuseMethodUnsupported
	}
	return lastErr
}
