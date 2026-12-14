package handler

import (
	"net/http"
	"strings"
	"time"

	"ai-web-free/internal/provider"
	officialtypes "ai-web-free/typings/official"
	"ai-web-free/util"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// 两个插件均在写出响应之前完成账号级尝试。开始消费 token 后，失败只终止本次请求。
func (h *ChatHandler) servePluginChat(c *gin.Context, channel string, req officialtypes.APIRequest, model string, input int) {
	if h.registry == nil {
		failChat(c, 0, "unsupported_channel")
		return
	}
	p, _ := h.registry.Get(channel)
	tr := chatTraceFor(c)
	var tokens <-chan string
	var done <-chan error
	var cancel func()
	var status int
	var attempts []int
	var err error
	actual := req.Model
	switch p := p.(type) {
	case *provider.GrokProvider:
		var result provider.GrokChatResult
		result, err = p.ChatCompletionDetailed(c.Request.Context(), req)
		tokens, done, cancel = result.TokenChan, result.Done, result.Cancel
		status, attempts, actual = result.StatusCode, result.Statuses, result.Model
	case *provider.GeminiProvider:
		var result provider.GeminiChatResult
		result, err = p.ChatCompletion(c.Request.Context(), req)
		tokens, cancel = result.TokenChan, result.Cancel
		status, attempts = result.StatusCode, result.Statuses
	default:
		failChat(c, 0, "unsupported_channel")
		return
	}
	if tr != nil {
		tr.route.Attempts = attempts
		tr.route.Actual = tr.auditModel(actual)
	}
	if cancel != nil {
		defer cancel()
	}
	if err != nil || tokens == nil {
		failChat(c, status, "upstream_error")
		return
	}
	id := "chatcmpl-" + uuid.NewString()
	created := time.Now().Unix()
	var text strings.Builder
	received := false
	for {
		select {
		case <-c.Request.Context().Done():
			failChat(c, 0, "canceled")
			return
		case token, open := <-tokens:
			if !open {
				if done != nil {
					select {
					case err = <-done:
					case <-c.Request.Context().Done():
						err = c.Request.Context().Err()
					}
				}
				if err != nil || !received || c.Request.Context().Err() != nil {
					failChat(c, 0, "stream_error")
					return
				}
				if !req.Stream {
					c.JSON(http.StatusOK, officialtypes.NewChatCompletion(text.String(), input, util.CountToken(text.String()), model))
					return
				}
				stop := officialtypes.StopChunk("stop", model)
				stop.ID, stop.Created = id, created
				if _, err = c.Writer.WriteString("data: " + stop.String() + "\n\ndata: [DONE]\n\n"); err != nil {
					failChat(c, 0, "stream_error")
					return
				}
				c.Writer.Flush()
				return
			}
			if token == "" {
				continue
			}
			if c.Request.Context().Err() != nil {
				failChat(c, 0, "canceled")
				return
			}
			if !received {
				if tr != nil {
					tr.firstToken()
				}
				if req.Stream {
					c.Header("Content-Type", "text/event-stream")
					c.Header("Cache-Control", "no-cache")
					c.Header("Connection", "keep-alive")
					c.Header("X-Accel-Buffering", "no")
				}
			}
			received = true
			if !req.Stream {
				text.WriteString(token)
			} else {
				chunk := officialtypes.NewChatCompletionChunk(token, model)
				chunk.ID, chunk.Created = id, created
				if _, err = c.Writer.WriteString("data: " + chunk.String() + "\n\n"); err != nil {
					failChat(c, 0, "stream_error")
					return
				}
				c.Writer.Flush()
			}
		}
	}
}
