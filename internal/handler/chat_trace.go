package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/chatgpt"
	"ai-web-free/internal/config"
	"ai-web-free/internal/provider"
	chatgpttypes "ai-web-free/typings/chatgpt"
	officialtypes "ai-web-free/typings/official"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const chatTraceKey = "chat_route_trace"

var errFirstToken = errors.New("first_token_timeout")

type chatTrace struct {
	start         time.Time
	entry         audit.Entry
	route         *audit.ChatRoute
	eligible      map[string]bool
	cancel        context.CancelCauseFunc
	timer         *time.Timer
	knownModels   []string
	singleAttempt bool
	attempt       provider.ChatAttempt
	recovery      bool
}

func chatTraceFor(c *gin.Context) *chatTrace {
	if c == nil {
		return nil
	}
	v, _ := c.Get(chatTraceKey)
	tr, _ := v.(*chatTrace)
	return tr
}

func (tr *chatTrace) match(a *accounts.Account) bool {
	return tr.eligible == nil || tr.eligible[a.ID]
}

func beginChat(c *gin.Context, cfg *config.Config) *chatTrace {
	source := c.GetHeader("X-Chat-Source")
	switch source {
	case "override", "session", "agent", "global", "intent", "classifier":
	default:
		source = "api"
	}
	mode := "fixed"
	if c.GetHeader("X-Chat-Mode") == "auto" {
		mode = "auto"
	}
	path := "/v1/chat/completions"
	if c != nil && c.Request != nil && c.Request.URL != nil && c.Request.URL.Path != "" {
		path = c.Request.URL.Path
	}
	route := &audit.ChatRoute{Source: source, Mode: mode}
	tr := &chatTrace{start: time.Now(), route: route, entry: audit.Entry{ID: uuid.NewString(), Kind: "request", Method: http.MethodPost, Path: path, Route: route}}
	c.Set(chatTraceKey, tr)
	c.Header("X-Request-ID", tr.entry.ID)
	ctx, cancel := context.WithCancelCause(c.Request.Context())
	tr.cancel = cancel
	var timeout time.Duration
	if cfg != nil {
		timeout = cfg.ChatFirstTokenTimeout
	}
	tr.singleAttempt = mode == "auto" && c.GetHeader("X-Chat-Recovery") == "single"
	if tr.singleAttempt {
		ctx = provider.WithSingleChatAttempt(ctx, &tr.attempt)
		if timeout <= 0 || timeout > 40*time.Second {
			timeout = 40 * time.Second
		}
	}
	c.Request = c.Request.WithContext(ctx)
	if timeout > 0 {
		tr.timer = time.AfterFunc(timeout, func() { cancel(errFirstToken) })
	}
	return tr
}

var safeModelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,79}$`)

func (tr *chatTrace) auditModel(id string) string {
	lower := strings.ToLower(id)
	if !slices.Contains(tr.knownModels, id) || !safeModelID.MatchString(id) || strings.HasPrefix(lower, "sk-") || strings.HasPrefix(lower, "eyj") || strings.HasPrefix(lower, "sso") || strings.Contains(lower, "token") {
		return "[custom]"
	}
	return id
}

func (tr *chatTrace) selected(m chatModel, cat *chatCatalog) {
	tr.knownModels = append(cat.ids(), "grok", "grok-3", "build", "aurora", "imagine-agent-mode", "imagine-video-prompt-enhance", "gpt-5-6-t-mini", "gpt-5-6-thinking")
	if cat.group != nil {
		for _, target := range cat.group.ModelAliases {
			tr.knownModels = append(tr.knownModels, target)
		}
	}
	tr.entry.Model = tr.auditModel(m.ID)
	tr.route.Provider = m.Provider
	tr.route.Availability = m.Availability
	if m.ID == "auto" && tr.route.Source == "api" {
		tr.route.Mode = "auto"
	}
	tr.eligible = m.eligible
	tr.route.Excluded = make(map[string]int)
	if tr.route.Mode == "auto" {
		tr.entry.Model = "auto"
		for _, candidate := range cat.list() {
			if candidate.ID != m.ID && candidate.Availability != "available" {
				tr.route.Excluded[candidate.Reason]++
			}
		}
	}
}

func (tr *chatTrace) firstToken() {
	if tr.route.FirstTokenMs != nil {
		return
	}
	if tr.timer != nil {
		tr.timer.Stop()
	}
	ms := time.Since(tr.start).Milliseconds()
	tr.route.FirstTokenMs = &ms
}

func (tr *chatTrace) finish(c *gin.Context, rt *GatewayRuntime) {
	if tr.timer != nil {
		tr.timer.Stop()
	}
	defer tr.cancel(nil)
	if tr.entry.Status == 0 {
		tr.entry.Status = c.Writer.Status()
	}
	if c.Request.Context().Err() != nil {
		tr.entry.Error = chatCancelReason(c)
		tr.entry.Status, _ = chatReason(tr.entry.Error)
	}
	if tr.entry.Error == "" && tr.entry.Status >= 400 {
		tr.entry.Error = "request_failed"
	}
	if tr.entry.Error != "" {
		c.Set("chat_failed", true)
		tr.route.Result = "error"
		if tr.entry.Error == "canceled" {
			tr.route.Result = "canceled"
		}
	} else {
		tr.route.Result = "completed"
		for _, status := range tr.route.Attempts {
			if status != http.StatusOK {
				tr.entry.FailoverTrace = "recovered"
				break
			}
		}
	}
	tr.entry.DurationMs = time.Since(tr.start).Milliseconds()
	tr.entry.AttemptCount = len(tr.route.Attempts)
	if rt != nil && rt.AuditLog != nil {
		rt.AuditLog.Record(tr.entry)
	}
}

func chatCancelReason(c *gin.Context) string {
	if errors.Is(context.Cause(c.Request.Context()), errFirstToken) {
		return "first_token_timeout"
	}
	return "canceled"
}

// 只有主对话的纯文本请求可以交给客户端恢复。工具结果和附件也可能已经产生副作用。
func plainChatRequest(req officialtypes.APIRequest) bool {
	if len(req.Tools) != 0 || original_requestHasFiles(req) || req.ArtifactDelivery != "" {
		return false
	}
	for _, m := range req.Messages {
		if m.HasToolCalls() || m.IsToolResult() || m.ToolCallID != "" || len(m.Attachments) > 0 {
			return false
		}
	}
	return true
}

func (tr *chatTrace) canRecover(status int, code string) bool {
	if tr == nil || !tr.recovery || tr.attempt.InvalidDelay || tr.route.FirstTokenMs != nil || len(tr.route.Attempts) > 1 {
		return false
	}
	switch code {
	case "model_cooldown", "no_account", "first_token_timeout":
		return true
	case "upstream_error":
		// 无 HTTP 响应时无法判断上游是否已经处理。只接受明确的临时失败。
		return len(tr.route.Attempts) == 1 && tr.route.Attempts[0] == status &&
			(status == 500 || status == 502 || status == 503 || status == 504)
	}
	return false
}

func failChat(c *gin.Context, status int, code string) {
	if c.Request.Context().Err() != nil {
		code = chatCancelReason(c)
		status = 0
	}
	if status == http.StatusTooManyRequests && code == "upstream_error" {
		code = "rate_limited"
	}
	defaultStatus, message := chatReason(code)
	if status < 400 || status > 599 {
		status = defaultStatus
	}
	if tr := chatTraceFor(c); tr != nil {
		tr.entry.Status = status
		tr.entry.Error = code
		if len(tr.route.Attempts) == 0 && tr.route.Excluded != nil {
			tr.route.Excluded[code]++
		}
	}
	if code == "canceled" {
		return
	}
	kind := "upstream_error"
	if status < 500 && status != 429 {
		kind = "invalid_request_error"
	}
	detail := gin.H{"message": message, "type": kind, "param": "model", "code": code}
	payload := gin.H{"error": detail}
	if !c.Writer.Written() {
		if tr := chatTraceFor(c); tr.canRecover(status, code) {
			detail["retryable"] = true
			if tr.attempt.RetryAfter != "" {
				c.Header("Retry-After", tr.attempt.RetryAfter)
			}
		}
		c.Header("Content-Type", "application/json; charset=utf-8")
		c.JSON(status, payload)
		return
	}
	if strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream") {
		b, _ := json.Marshal(payload)
		_, _ = c.Writer.WriteString("data: " + string(b) + "\n\n")
		c.Writer.Flush()
	}
}

// SDK 的旧响应体不接收请求上下文，取消时主动关闭读端，避免首字等待悬挂。
func readChatResult(c *gin.Context, resp *http.Response, b chatAttemptBundle, account *accounts.Account, uid string, req chatgpttypes.ChatGPTRequest, stream bool, model string, opts chatgpt.HandlerDetailedOptions) chatgpt.HandlerResult {
	if tr := chatTraceFor(c); tr != nil {
		opts.StrictStream = true
		opts.OnFirstToken = tr.firstToken
		stop := context.AfterFunc(c.Request.Context(), func() {
			_ = resp.Body.Close()
			if opts.Websocket != nil {
				_ = opts.Websocket.Close()
			}
		})
		defer stop()
	}
	return chatgpt.HandlerDetailedWithOptions(c, resp, b.client, account, uid, req, stream, model, opts)
}
