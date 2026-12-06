package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ai-web-free/internal/provider"

	"github.com/gin-gonic/gin"
)

type museChatProvider interface {
	ListMuseChatSessions(ctx context.Context, accountID string) ([]provider.MuseChatSession, error)
	FetchMuseChatMessages(ctx context.Context, accountID, sessionID string, limit int, beforeSeq int64, includeSessions bool) (*provider.MuseChatHistoryResult, error)
	StartMuseChatSend(accountID string, req provider.MuseChatSendRequest) (*provider.MuseChatSendTask, error)
	GetMuseChatTask(accountID, taskID string) (*provider.MuseChatSendTask, bool)
	MaterializeMuseChatVideo(ctx context.Context, accountID string, video provider.MuseChatVideo) (provider.MuseChatVideo, error)
	ConfirmMuseChat(ctx context.Context, accountID string, req provider.MuseChatConfirmRequest) (*provider.MuseChatConfirmResult, error)
	CloseMuseChatSession(accountID string) error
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
	var body provider.MuseChatVideo
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}
	if strings.TrimSpace(body.Path) == "" && strings.TrimSpace(body.OriginalURL) == "" && strings.TrimSpace(body.LocalURL) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "缺少视频 path 或 original_url"}})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 65*time.Second)
	defer cancel()

	video, err := mp.MaterializeMuseChatVideo(ctx, accountID, body)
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
	ctx, cancel := context.WithTimeout(c.Request.Context(), 65*time.Second)
	defer cancel()

	res, err := mp.ConfirmMuseChat(ctx, accountID, req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}

	var registeredTaskID string
	if h.videoHandler != nil && res.Video != nil && res.Video.LocalURL != "" {
		prompt := strings.TrimSpace(req.Prompt)
		if prompt == "" {
			prompt = res.Video.Label
		}
		if prompt == "" {
			prompt = "Muse Chat 确认成片"
		}
		vt := h.videoHandler.RegisterConfirmedMuseVideo(
			"",
			prompt,
			res.Video.LocalURL,
			res.AccountID,
			res.SessionID,
			res.MessageID,
			res.Video.Path,
			res.Video.OriginalURL,
			res.Video.ByteLen,
		)
		if vt != nil {
			registeredTaskID = vt.TaskID
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"provider":           providerID,
		"result":             res,
		"registered_task_id": registeredTaskID,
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
