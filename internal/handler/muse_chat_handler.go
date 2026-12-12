package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ai-web-free/internal/db"
	"ai-web-free/internal/provider"

	"github.com/gin-gonic/gin"
)

type museChatProvider interface {
	ListMuseChatSessions(ctx context.Context, accountID string) ([]provider.MuseChatSession, error)
	FetchMuseChatMessages(ctx context.Context, accountID, sessionID string, limit int, beforeSeq int64, includeSessions bool) (*provider.MuseChatHistoryResult, error)
	FetchMuseChatAnchorContext(ctx context.Context, accountID string, query provider.MuseAnchorContextQuery) (*provider.MuseAnchorContextResult, error)
	StartMuseChatSend(accountID string, req provider.MuseChatSendRequest) (*provider.MuseChatSendTask, error)
	GetMuseChatTask(accountID, taskID string) (*provider.MuseChatSendTask, bool)
	MaterializeMuseChatVideo(ctx context.Context, accountID string, video provider.MuseChatVideo) (provider.MuseChatVideo, error)
	ConfirmMuseChat(ctx context.Context, accountID string, req provider.MuseChatConfirmRequest) (*provider.MuseChatConfirmResult, error)
	CloseMuseChatSession(accountID string) error
	ListMuseBindings(ctx context.Context, accountID string, filter db.MuseBindingFilter) (*provider.MuseBindingsQueryResult, error)
	CreateMuseSideChat(ctx context.Context, accountID string, req provider.MuseCreateSideChatRequest) (*provider.MuseCreateSideChatResult, error)
	ArchiveMuseBinding(ctx context.Context, accountID, bindingID, reason string) (*db.MuseSessionBindingRecord, bool, error)
	RolloverMuseBinding(ctx context.Context, accountID, bindingID, reason string) (*provider.MuseRolloverResult, error)
	ListMuseWorkspaceFiles(ctx context.Context, accountID, scopeKey, workspaceDir string) (*provider.MuseWorkspaceListResult, error)
	SyncMuseWorkspaceAssets(ctx context.Context, accountID string, req provider.MuseSyncRequest) (*provider.MuseSyncResult, error)
}

func (h *AdminHandler) resolveMuseChatProvider(c *gin.Context) (museChatProvider, string, string, bool) {
	providerID := strings.TrimSpace(c.Param("provider"))
	accountID := strings.TrimSpace(c.Param("id"))
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return nil, providerID, accountID, false
	}
	mp, ok := p.(museChatProvider)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": fmtErrorUnsupportedMuseChat(providerID)}})
		return nil, providerID, accountID, false
	}
	return mp, providerID, accountID, true
}

func fmtErrorUnsupportedMuseChat(providerID string) string {
	return "供应商 " + providerID + " 不支持 Muse Chat 交互"
}

// MuseChatListSessions 列出指定 Muse 账号下的对话会话:
// GET /admin/api/v1/providers/:provider/accounts/:id/muse-chat/sessions
func (h *AdminHandler) MuseChatListSessions(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 55*time.Second)
	defer cancel()

	sessions, err := mp.ListMuseChatSessions(ctx, accountID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"provider":   providerID,
		"account_id": accountID,
		"sessions":   sessions,
	})
}

// MuseChatFetchMessages 拉取指定 Muse 账号和会话下特定条数的历史消息:
// GET /admin/api/v1/providers/:provider/accounts/:id/muse-chat/messages?limit=20&session_id=...&before_seq=...
func (h *AdminHandler) MuseChatFetchMessages(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	limit := 20
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "limit 参数必须为正整数"}})
			return
		}
		limit = parsed
	}
	var beforeSeq int64
	if rawBefore := strings.TrimSpace(c.Query("before_seq")); rawBefore != "" {
		parsed, err := strconv.ParseInt(rawBefore, 10, 64)
		if err != nil || parsed < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "before_seq 参数无效"}})
			return
		}
		beforeSeq = parsed
	}
	includeSessions := true
	if rawInc := strings.TrimSpace(c.Query("include_sessions")); rawInc != "" {
		includeSessions = rawInc != "false" && rawInc != "0"
	}
	sessionID := strings.TrimSpace(c.Query("session_id"))

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	res, err := mp.FetchMuseChatMessages(ctx, accountID, sessionID, limit, beforeSeq, includeSessions)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"provider":      providerID,
		"account_id":    res.AccountID,
		"account_email": res.AccountEmail,
		"session_id":    res.SessionID,
		"limit":         res.Limit,
		"has_more":      res.HasMore,
		"next_cursor":   res.NextCursor,
		"sessions":      res.Sessions,
		"messages":      res.Messages,
	})
}

// MuseChatAnchorContext 按视频任务锚点拉取 Muse Chat 双段聚焦上下文:
// GET /admin/api/v1/providers/:provider/accounts/:id/muse-chat/anchor-context?video_task_id=...&before_count=3&after_limit=6
func (h *AdminHandler) MuseChatAnchorContext(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}

	beforeCount := 3
	if raw := strings.TrimSpace(c.Query("before_count")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "before_count 参数必须为正整数"}})
			return
		}
		beforeCount = parsed
	}
	afterLimit := 6
	if raw := strings.TrimSpace(c.Query("after_limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "after_limit 参数必须为正整数"}})
			return
		}
		afterLimit = parsed
	}

	var anchorSeq int64
	if raw := strings.TrimSpace(c.Query("anchor_seq")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "anchor_seq 参数无效"}})
			return
		}
		anchorSeq = parsed
	}
	var createdAtMs int64
	if raw := strings.TrimSpace(c.Query("created_at_ms")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			createdAtMs = parsed
		}
	}

	includeSessions := true
	if rawInc := strings.TrimSpace(c.Query("include_sessions")); rawInc != "" {
		includeSessions = rawInc != "false" && rawInc != "0"
	}

	query := provider.MuseAnchorContextQuery{
		SessionID:         strings.TrimSpace(c.Query("session_id")),
		VideoTaskID:       strings.TrimSpace(c.Query("video_task_id")),
		VidID:             strings.TrimSpace(c.Query("vid_id")),
		UpstreamMsgID:     strings.TrimSpace(c.Query("anchor_msg_id")),
		UpstreamSeq:       anchorSeq,
		UpstreamAssetPath: strings.TrimSpace(c.Query("anchor_asset_path")),
		UpstreamAssetURL:  strings.TrimSpace(c.Query("anchor_asset_url")),
		Prompt:            strings.TrimSpace(c.Query("anchor_prompt")),
		CreatedAtMs:       createdAtMs,
		BeforeCount:       beforeCount,
		AfterLimit:        afterLimit,
		IncludeSessions:   includeSessions,
	}

	if query.VideoTaskID != "" && h.videoHandler != nil {
		if task, exists := h.videoHandler.GetVideoTaskInternal(query.VideoTaskID); exists && task != nil {
			if query.SessionID == "" {
				query.SessionID = task.UpstreamSessionID
			}
			if query.VidID == "" {
				query.VidID = task.VidID
			}
			if query.UpstreamMsgID == "" {
				query.UpstreamMsgID = task.UpstreamMsgID
			}
			if query.UpstreamSeq == 0 {
				query.UpstreamSeq = task.UpstreamSeq
			}
			if query.UpstreamAssetPath == "" {
				query.UpstreamAssetPath = task.UpstreamAssetPath
			}
			if query.UpstreamAssetURL == "" {
				query.UpstreamAssetURL = task.UpstreamAssetURL
			}
			if query.Prompt == "" {
				query.Prompt = task.Prompt
			}
			if query.CreatedAtMs == 0 && !task.CreatedAt.IsZero() {
				query.CreatedAtMs = task.CreatedAt.UnixMilli()
			}
		}
		for _, lt := range h.videoHandler.GetVideoLineageTasks(query.VideoTaskID) {
			if lt == nil {
				continue
			}
			if lt.TaskID != "" {
				query.LineageTaskIDs = append(query.LineageTaskIDs, lt.TaskID)
			}
			if lt.VidID != "" {
				query.LineageVidIDs = append(query.LineageVidIDs, lt.VidID)
			}
			if lt.UpstreamMsgID != "" {
				query.LineageMsgIDs = append(query.LineageMsgIDs, lt.UpstreamMsgID)
			}
			if lt.UpstreamSeq > 0 {
				query.LineageSeqs = append(query.LineageSeqs, lt.UpstreamSeq)
			}
			if lt.UpstreamAssetPath != "" {
				query.LineageAssetPaths = append(query.LineageAssetPaths, lt.UpstreamAssetPath)
			}
			if lt.UpstreamAssetURL != "" {
				query.LineageAssetURLs = append(query.LineageAssetURLs, lt.UpstreamAssetURL)
			}
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 75*time.Second)
	defer cancel()

	res, err := mp.FetchMuseChatAnchorContext(ctx, accountID, query)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"provider":             providerID,
		"account_id":           res.AccountID,
		"account_email":        res.AccountEmail,
		"session_id":           res.SessionID,
		"anchor_found":         res.AnchorFound,
		"match_method":         res.MatchMethod,
		"anchor_message_id":    res.AnchorMessageID,
		"anchor_seq":           res.AnchorSeq,
		"anchor_video":         res.AnchorVideo,
		"before_count":         res.BeforeCount,
		"after_limit":          res.AfterLimit,
		"filtered_noise_count": res.FilteredNoiseCount,
		"has_more_before":      res.HasMoreBefore,
		"has_more_after":       res.HasMoreAfter,
		"sessions":             res.Sessions,
		"messages":             res.Messages,
	})
}

// MuseChatSendMessage 在指定 Muse Chat 上下文中发送调整指令并异步跟踪视频生成:
// POST /admin/api/v1/providers/:provider/accounts/:id/muse-chat/send
func (h *AdminHandler) MuseChatSendMessage(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	var req provider.MuseChatSendRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}

	if h.videoHandler != nil {
		if strings.TrimSpace(req.ParentTaskID) != "" {
			if pt, exists := h.videoHandler.GetVideoTaskInternal(strings.TrimSpace(req.ParentTaskID)); exists && pt != nil {
				if req.AnchorPrompt == "" {
					req.AnchorPrompt = pt.Prompt
				}
				if req.AnchorVideoPath == "" {
					req.AnchorVideoPath = pt.UpstreamAssetPath
				}
				if req.AnchorMessageID == "" {
					req.AnchorMessageID = pt.UpstreamMsgID
				}
				if req.AnchorSeq == 0 {
					req.AnchorSeq = pt.UpstreamSeq
				}
				if req.AnchorVidID == "" {
					req.AnchorVidID = pt.VidID
				}
				if req.WorkspaceDir == "" && pt.MuseWorkspaceDir != "" {
					req.WorkspaceDir = pt.MuseWorkspaceDir
				}
				if req.SeriesID == "" && pt.SeriesID != "" {
					req.SeriesID = pt.SeriesID
				}
				if req.ProjectID == "" && pt.ProjectID != "" {
					req.ProjectID = pt.ProjectID
				}
				if req.EpisodeID == "" && pt.EpisodeID != "" {
					req.EpisodeID = pt.EpisodeID
				}
				if req.ShotID == "" && pt.ShotID != "" {
					req.ShotID = pt.ShotID
				}
				if req.BatchID == "" && pt.BatchID != "" {
					req.BatchID = pt.BatchID
				}
				if req.CrossAccountRef {
					if strings.TrimSpace(req.VideoURL) == "" {
						if art, artErr := h.videoHandler.EnsureVideoLocal(c.Request.Context(), pt.TaskID); artErr == nil && art != nil && art.LocalURL != "" {
							req.VideoURL = art.LocalURL
						} else if pt.LocalURL != "" {
							req.VideoURL = pt.LocalURL
						} else if pt.VideoURL != "" {
							req.VideoURL = pt.VideoURL
						}
					}
					if strings.TrimSpace(req.VideoURL) == "" && strings.TrimSpace(req.ImageURL) == "" && pt.ImageURL != "" {
						req.ImageURL = pt.ImageURL
					}
				}
			}
		}
		if strings.HasPrefix(strings.TrimSpace(req.VideoURL), "/v1/videos/files/") {
			vidFileID := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(req.VideoURL), "/v1/videos/files/"), ".mp4")
			if q := strings.IndexAny(vidFileID, "?#"); q >= 0 {
				vidFileID = vidFileID[:q]
			}
			if vidFileID != "" {
				_, _ = h.videoHandler.EnsureVideoLocal(c.Request.Context(), vidFileID)
			}
		}
		if strings.HasPrefix(strings.TrimSpace(req.ImageURL), "/storage/") {
			req.ImageURL = ResolveMediaURLToDataURI(req.ImageURL, h.videoHandler.storageEngine, db.GetDB())
		}
	}

	task, err := mp.StartMuseChatSend(accountID, req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{
		"provider":   providerID,
		"account_id": task.AccountID,
		"task":       task,
	})
}

// MuseChatGetTask 查询交互式发送与视频调整任务进度:
// GET /admin/api/v1/providers/:provider/accounts/:id/muse-chat/tasks/:taskID
func (h *AdminHandler) MuseChatGetTask(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	taskID := strings.TrimSpace(c.Param("taskID"))
	task, exists := mp.GetMuseChatTask(accountID, taskID)
	if !exists {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到 Muse Chat 任务: " + taskID}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"provider":   providerID,
		"account_id": task.AccountID,
		"task":       task,
	})
}

// MuseChatMaterializeVideo 将 Muse 历史消息中的视频物化缓存为可同源播放的 /v1/videos/files/...:
// POST /admin/api/v1/providers/:provider/accounts/:id/muse-chat/video
func (h *AdminHandler) MuseChatMaterializeVideo(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	var body struct {
		provider.MuseChatVideo
		MessageID    string `json:"message_id,omitempty"`
		AnchorTaskID string `json:"anchor_task_id,omitempty"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}
	videoReq := body.MuseChatVideo
	if strings.TrimSpace(videoReq.Path) == "" && strings.TrimSpace(videoReq.OriginalURL) == "" && strings.TrimSpace(videoReq.LocalURL) == "" && strings.TrimSpace(videoReq.StorageURL) == "" && strings.TrimSpace(videoReq.TaskID) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "缺少视频 path 或 original_url"}})
		return
	}
	if videoReq.TaskID == "" && strings.TrimSpace(body.AnchorTaskID) != "" && h.videoHandler != nil {
		if t, exists := h.videoHandler.GetVideoTaskInternal(strings.TrimSpace(body.AnchorTaskID)); exists && t != nil {
			msgMatch := strings.TrimSpace(body.MessageID) != "" && t.UpstreamMsgID != "" && strings.TrimSpace(body.MessageID) == t.UpstreamMsgID
			urlMatch := strings.TrimSpace(videoReq.OriginalURL) != "" && t.UpstreamAssetURL != "" && strings.TrimSpace(videoReq.OriginalURL) == strings.TrimSpace(t.UpstreamAssetURL)
			pathMatch := strings.TrimSpace(videoReq.Path) != "" && t.UpstreamAssetPath != "" && strings.Contains(strings.ToLower(t.UpstreamAssetPath), strings.ToLower(strings.TrimLeft(strings.TrimPrefix(strings.TrimSpace(videoReq.Path), "sandbox://"), "/")))
			if msgMatch || urlMatch || pathMatch {
				videoReq.TaskID = t.TaskID
				if videoReq.StorageURL == "" && t.StorageURL != "" {
					videoReq.StorageURL = t.StorageURL
				}
			}
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 65*time.Second)
	defer cancel()

	video, err := mp.MaterializeMuseChatVideo(ctx, accountID, videoReq)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"provider":   providerID,
		"account_id": accountID,
		"video":      video,
	})
}

// MuseChatConfirm 确认 Muse Chat 视频调整定稿，可选登记至系统视频库并关闭浏览器会话:
// POST /admin/api/v1/providers/:provider/accounts/:id/muse-chat/confirm
func (h *AdminHandler) MuseChatConfirm(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	var req provider.MuseChatConfirmRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}
	if h.videoHandler != nil && strings.TrimSpace(req.ParentTaskID) != "" {
		if pt, exists := h.videoHandler.GetVideoTaskInternal(strings.TrimSpace(req.ParentTaskID)); exists && pt != nil {
			if req.SeriesID == "" {
				req.SeriesID = pt.SeriesID
			}
			if req.ProjectID == "" {
				req.ProjectID = pt.ProjectID
			}
			if req.EpisodeID == "" {
				req.EpisodeID = pt.EpisodeID
			}
			if req.ShotID == "" {
				req.ShotID = pt.ShotID
			}
			if req.BatchID == "" {
				req.BatchID = pt.BatchID
			}
			if req.RootTaskID == "" {
				req.RootTaskID = pt.RootTaskID
			}
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 65*time.Second)
	defer cancel()

	res, err := mp.ConfirmMuseChat(ctx, accountID, req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}

	var registeredTaskID string
	var registeredTask *VideoTask
	if h.videoHandler != nil && res.Video != nil && res.Video.LocalURL != "" {
		prompt := strings.TrimSpace(req.Prompt)
		if prompt == "" {
			prompt = res.Video.Label
		}
		if prompt == "" {
			prompt = "Muse Chat 确认成片"
		}
		acctEmail := strings.TrimSpace(res.AccountEmail)
		if acctEmail == "" {
			acctEmail = res.AccountID
		}
		seriesID := strings.TrimSpace(req.SeriesID)
		episodeID := strings.TrimSpace(req.EpisodeID)
		shotID := strings.TrimSpace(req.ShotID)
		projectID := strings.TrimSpace(req.ProjectID)
		batchID := strings.TrimSpace(req.BatchID)
		museBindingID := strings.TrimSpace(req.BindingID)
		museSessionRole := ""
		museWorkspaceDir := ""
		if res.Binding != nil {
			if museBindingID == "" {
				museBindingID = res.Binding.ID
			}
			museSessionRole = res.Binding.Role
			museWorkspaceDir = res.Binding.WorkspaceDir
			if seriesID == "" {
				seriesID = res.Binding.SeriesID
			}
			if projectID == "" {
				projectID = res.Binding.ProjectID
			}
			if episodeID == "" {
				episodeID = res.Binding.EpisodeID
			}
			if shotID == "" {
				shotID = res.Binding.ShotID
			}
			if batchID == "" {
				batchID = res.Binding.BatchID
			}
		}
		vt := h.videoHandler.RegisterConfirmedMuseVideoWithProvenance(MuseConfirmedVideoParams{
			Prompt:           prompt,
			LocalURL:         res.Video.LocalURL,
			AccountEmail:     acctEmail,
			SessionID:        res.SessionID,
			MessageID:        res.MessageID,
			UpstreamSeq:      req.UpstreamSeq,
			AssetPath:        res.Video.Path,
			AssetURL:         res.Video.OriginalURL,
			ByteLen:          res.Video.ByteLen,
			ParentTaskID:     req.ParentTaskID,
			RootTaskID:       req.RootTaskID,
			Duration:         req.Duration,
			AspectRatio:      req.AspectRatio,
			Resolution:       req.Resolution,
			ImageURL:         req.ImageURL,
			AudioURL:         req.AudioURL,
			ProjectID:        projectID,
			BatchID:          batchID,
			SeriesID:         seriesID,
			EpisodeID:        episodeID,
			ShotID:           shotID,
			MuseBindingID:    museBindingID,
			MuseSessionRole:  museSessionRole,
			MuseWorkspaceDir: museWorkspaceDir,
		})
		if vt != nil {
			registeredTaskID = vt.TaskID
			registeredTask = vt
			if req.SyncToDrama && h.dramaHandler != nil && projectID != "" && shotID != "" {
				_, _ = h.dramaHandler.BindConfirmedVideoToShotInternal(c.Request.Context(), projectID, shotID, vt.LocalURL, vt.Model, vt.Prompt, true)
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"provider":           providerID,
		"result":             res,
		"registered_task_id": registeredTaskID,
		"registered_task":    registeredTask,
	})
}

// MuseChatCloseSession 手动释放指定账号的 Muse Chat 无头浏览器会话:
// POST /admin/api/v1/providers/:provider/accounts/:id/muse-chat/close
func (h *AdminHandler) MuseChatCloseSession(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	if err := mp.CloseMuseChatSession(accountID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"provider":   providerID,
		"account_id": accountID,
		"message":    "已关闭 Muse Chat 交互浏览器会话",
	})
}

// MuseChatListBindings 查询作用域对应的主聊、Rollover 链与旁聊列表:
// GET /admin/api/v1/providers/:provider/accounts/:id/muse-chat/bindings
func (h *AdminHandler) MuseChatListBindings(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	includeArchived := false
	if raw := strings.TrimSpace(c.Query("include_archived")); raw != "" {
		includeArchived = raw == "true" || raw == "1"
	}
	limit := 0
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		if parsed, err := strconv.Atoi(rawLimit); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	filter := db.MuseBindingFilter{
		ScopeKey:        strings.TrimSpace(c.Query("scope_key")),
		ScopeType:       strings.TrimSpace(c.Query("scope_type")),
		SeriesID:        strings.TrimSpace(c.Query("series_id")),
		ProjectID:       strings.TrimSpace(c.Query("project_id")),
		EpisodeID:       strings.TrimSpace(c.Query("episode_id")),
		ShotID:          strings.TrimSpace(c.Query("shot_id")),
		BatchID:         strings.TrimSpace(c.Query("batch_id")),
		RootTaskID:      strings.TrimSpace(c.Query("root_task_id")),
		Role:            strings.TrimSpace(c.Query("role")),
		IncludeArchived: includeArchived,
		Limit:           limit,
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()

	res, err := mp.ListMuseBindings(ctx, accountID, filter)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":               true,
		"provider":         providerID,
		"account_id":       accountID,
		"scope_key":        res.ScopeKey,
		"workspace_dir":    res.WorkspaceDir,
		"master":           res.Master,
		"rollover_chain":   res.RolloverChain,
		"sidechats":        res.SideChats,
		"protocol_mode":    res.ProtocolMode,
		"protocol_level":   res.ProtocolLevel,
		"manifest_version": res.ManifestVersion,
		"rollover_config":  res.RolloverConfig,
	})
}

// MuseChatCreateSideChat 一键创建干净旁聊（支持基于定稿/镜头/勾选 Workspace 文件初始化）:
// POST /admin/api/v1/providers/:provider/accounts/:id/muse-chat/sidechats
func (h *AdminHandler) MuseChatCreateSideChat(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	var req provider.MuseCreateSideChatRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}

	if h.videoHandler != nil && strings.TrimSpace(req.ParentTaskID) != "" {
		if pt, exists := h.videoHandler.GetVideoTaskInternal(strings.TrimSpace(req.ParentTaskID)); exists && pt != nil {
			if req.SeriesID == "" {
				req.SeriesID = pt.SeriesID
			}
			if req.ProjectID == "" {
				req.ProjectID = pt.ProjectID
			}
			if req.ProjectTitle == "" {
				req.ProjectTitle = pt.ProjectTitle
			}
			if req.EpisodeID == "" {
				req.EpisodeID = pt.EpisodeID
			}
			if req.ShotID == "" {
				req.ShotID = pt.ShotID
			}
			if req.BatchID == "" {
				req.BatchID = pt.BatchID
			}
			if req.RootTaskID == "" {
				req.RootTaskID = pt.RootTaskID
			}
			if req.WorkspaceDir == "" {
				req.WorkspaceDir = pt.MuseWorkspaceDir
			}
			if req.SeedVideoPath == "" {
				req.SeedVideoPath = pt.UpstreamAssetPath
			}
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	res, err := mp.CreateMuseSideChat(ctx, accountID, req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":                     true,
		"provider":               providerID,
		"account_id":             accountID,
		"binding":                res.Binding,
		"master":                 res.Master,
		"session":                res.Session,
		"protocol_mode":          res.ProtocolMode,
		"protocol_level":         res.ProtocolLevel,
		"manifest_path":          res.ManifestPath,
		"manifest_version":       res.ManifestVersion,
		"seed_workspace_refs":    res.SeedWorkspaceRefs,
		"synced_files":           res.SyncedFiles,
		"suggest_fresh_sidechat": res.SuggestFreshSideChat,
		"reused_existing":        res.ReusedExisting,
	})
}

// MuseChatArchiveBinding 手动归档指定旁聊或主聊绑定:
// POST /admin/api/v1/providers/:provider/accounts/:id/muse-chat/bindings/:bindingID/archive
func (h *AdminHandler) MuseChatArchiveBinding(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	bindingID := strings.TrimSpace(c.Param("bindingID"))
	if bindingID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "bindingID 不能为空"}})
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()

	rec, upstreamArchived, err := mp.ArchiveMuseBinding(ctx, accountID, bindingID, body.Reason)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":                true,
		"provider":          providerID,
		"account_id":        accountID,
		"binding":           rec,
		"upstream_archived": upstreamArchived,
	})
}

// MuseChatRolloverBinding 手动触发指定主聊绑定的 Rollover:
// POST /admin/api/v1/providers/:provider/accounts/:id/muse-chat/bindings/:bindingID/rollover
func (h *AdminHandler) MuseChatRolloverBinding(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	bindingID := strings.TrimSpace(c.Param("bindingID"))
	if bindingID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "bindingID 不能为空"}})
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
			return
		}
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	res, err := mp.RolloverMuseBinding(ctx, accountID, bindingID, body.Reason)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":               true,
		"provider":         providerID,
		"account_id":       accountID,
		"old_binding":      res.OldBinding,
		"new_binding":      res.NewBinding,
		"reason":           res.Reason,
		"manifest_version": res.ManifestVersion,
	})
}

// MuseChatListWorkspaceFiles 列举当前作用域 Workspace 标准化目录下的文件（支持 L1 Noise-FS 与 L3 虚拟目录树降级）:
// GET /admin/api/v1/providers/:provider/accounts/:id/muse-chat/workspace/files
func (h *AdminHandler) MuseChatListWorkspaceFiles(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	scopeKey := strings.TrimSpace(c.Query("scope_key"))
	workspaceDir := strings.TrimSpace(c.Query("workspace_dir"))

	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()

	res, err := mp.ListMuseWorkspaceFiles(ctx, accountID, scopeKey, workspaceDir)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":               true,
		"provider":         providerID,
		"account_id":       accountID,
		"workspace_dir":    res.WorkspaceDir,
		"sandbox_dir":      res.SandboxDir,
		"source":           res.Source,
		"protocol_level":   res.ProtocolLevel,
		"manifest_version": res.ManifestVersion,
		"files":            res.Files,
	})
}

// MuseChatWorkspaceSync 显式按需同步指定统一资产库资产与 manifest.md 至目标 Muse 账号 Workspace:
// POST /admin/api/v1/providers/:provider/accounts/:id/muse-chat/workspace/sync
func (h *AdminHandler) MuseChatWorkspaceSync(c *gin.Context) {
	mp, providerID, accountID, ok := h.resolveMuseChatProvider(c)
	if !ok {
		return
	}
	var req provider.MuseSyncRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	res, err := mp.SyncMuseWorkspaceAssets(ctx, accountID, req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":               true,
		"provider":         providerID,
		"account_id":       res.AccountID,
		"scope_key":        res.ScopeKey,
		"workspace_dir":    res.WorkspaceDir,
		"manifest_path":    res.ManifestPath,
		"manifest_version": res.ManifestVersion,
		"synced":           res.Synced,
		"skipped":          res.Skipped,
		"fallback_uploads": res.FallbackUploads,
		"resolved_refs":    res.ResolvedRefs,
		"errors":           res.Errors,
	})
}
