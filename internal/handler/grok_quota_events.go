package handler

import (
	"net/http"
	"time"

	"ai-web-free/internal/httpstream"
	"ai-web-free/internal/provider"

	"github.com/gin-gonic/gin"
)

func (h *AdminHandler) StreamImageQuota(c *gin.Context) {
	if h.registry == nil || c.Param("provider") != "grok" {
		c.JSON(http.StatusNotFound, gin.H{"error": "image quota events unavailable"})
		return
	}
	plugin, _ := h.registry.Get("grok")
	grok, ok := plugin.(*provider.GrokProvider)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "Grok provider unavailable"})
		return
	}
	changes, unsubscribe := grok.SubscribeImageQuota()
	defer unsubscribe()
	httpstream.WriteSSEHeader(c)
	writeSnapshot := func() bool {
		return httpstream.WriteSSEEvent(c, "image_quota", grok.ImageQuotaSnapshots())
	}
	if !writeSnapshot() {
		return
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-changes:
			if !writeSnapshot() {
				return
			}
		case <-heartbeat.C:
			if _, err := c.Writer.WriteString(": keep-alive\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		}
	}
}
