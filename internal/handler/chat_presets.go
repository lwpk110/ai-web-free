package handler

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"ai-web-free/internal/db"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const maxPresetHistory = 10

// 历史里可能有已从角色移除的资料，只在管理员打开版本面板时读取。
func (h *ChatWorkbenchHandler) PresetVersions(c *gin.Context) {
	if h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database not initialized"})
		return
	}
	p, ok := h.readPreset(c, c.Param("id"))
	if ok {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"revision": p.Revision, "versions": p.Versions})
	}
}

func (h *ChatWorkbenchHandler) readPreset(c *gin.Context, id string) (db.ChatPreset, bool) {
	var p db.ChatPreset
	err := h.db.Where("id = ?", id).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "preset not found"})
	} else if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read preset"})
	}
	return p, err == nil
}

func validPreset(p db.ChatPreset) bool {
	if p.Name == "" || p.SystemPrompt == "" || utf8.RuneCountInString(p.Name) > 128 ||
		utf8.RuneCountInString(p.Description) > 255 || utf8.RuneCountInString(p.DefaultModel) > 64 ||
		utf8.RuneCountInString(p.Icon) > 64 || utf8.RuneCountInString(p.SystemPrompt) > 32000 {
		return false
	}
	s := p.Settings
	if s == nil {
		return true
	}
	return (s.Memory == "branch" || s.Memory == "recent" || s.Memory == "single") &&
		utf8.RuneCountInString(s.Knowledge) <= 8000 && utf8.RuneCountInString(s.Provider) <= 128 &&
		(s.Provider == "" || p.DefaultModel != "")
}

func (h *ChatWorkbenchHandler) SavePreset(c *gin.Context) {
	if h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database not initialized"})
		return
	}
	// 白名单接收可编辑字段，不接受客户端提交的内置标记、时间戳和历史。
	var input struct {
		ID string `json:"id"`
		db.ChatPresetRevision
		Icon      string `json:"icon"`
		SortOrder int    `json:"sort_order"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 512<<10)
	if c.ShouldBindJSON(&input) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid preset"})
		return
	}
	preset := db.ChatPreset{
		ID: input.ID, Name: strings.TrimSpace(input.Name), SystemPrompt: strings.TrimSpace(input.SystemPrompt),
		Description: strings.TrimSpace(input.Description), DefaultModel: strings.TrimSpace(input.DefaultModel),
		Icon: input.Icon, SortOrder: input.SortOrder, Settings: input.Settings, Revision: 1,
	}
	if preset.Settings != nil {
		preset.Settings.Provider = strings.TrimSpace(preset.Settings.Provider)
		preset.Settings.Knowledge = strings.TrimSpace(preset.Settings.Knowledge)
	}
	if !validPreset(preset) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid preset configuration"})
		return
	}
	var result *gorm.DB
	if preset.ID == "" {
		preset.ID = "preset-custom-" + uuid.NewString()
		preset.CreatedAt = time.Now().UTC()
		result = h.db.Create(&preset)
	} else {
		current, ok := h.readPreset(c, preset.ID)
		if !ok {
			return
		}
		if current.IsBuiltin {
			c.JSON(http.StatusForbidden, gin.H{"error": "cannot edit builtin preset"})
			return
		}
		// 旧客户端仍可维护旧预设，但不能静默覆盖已经升级的配置。
		if input.Revision != current.Revision && (input.Revision != 0 || current.Settings != nil || preset.Settings != nil) {
			c.JSON(http.StatusConflict, gin.H{"error": "preset changed"})
			return
		}
		if preset.Settings == nil && current.Settings != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "settings required"})
			return
		}
		prior := db.ChatPresetRevision{
			Revision: current.Revision, Name: current.Name, Description: current.Description,
			DefaultModel: current.DefaultModel, SystemPrompt: current.SystemPrompt, Settings: current.Settings, UpdatedAt: current.UpdatedAt,
		}
		preset.CreatedAt = current.CreatedAt
		preset.Revision = current.Revision + 1
		preset.Versions = append([]db.ChatPresetRevision{prior}, current.Versions...)
		if len(preset.Versions) > maxPresetHistory {
			preset.Versions = preset.Versions[:maxPresetHistory]
		}
		// 同时保存时只有一个提交能写入。避免 Save 在条件未命中时回退为插入。
		result = h.db.Model(&preset).Where("revision = ? AND is_builtin = ?", current.Revision, false).
			Select("Name", "Description", "DefaultModel", "SystemPrompt", "Settings", "Revision", "Versions", "Icon", "SortOrder", "UpdatedAt").Updates(&preset)
	}
	if result.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save preset"})
		return
	}
	if result.RowsAffected != 1 {
		c.JSON(http.StatusConflict, gin.H{"error": "preset changed"})
		return
	}
	preset.Versions = nil
	c.JSON(http.StatusOK, preset)
}
