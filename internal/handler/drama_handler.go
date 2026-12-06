package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/drama"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/storage"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// DramaHandler 为短剧工坊无限画布提供全平台能力探测、多工程图状态持久化及同源媒体缓存接口
type DramaHandler struct {
	db            *gorm.DB
	pool          *accounts.Pool
	registry      *provider.Registry
	storageEngine storage.StorageEngine
	engine        *drama.Engine
}

func NewDramaHandler(database *gorm.DB, pool *accounts.Pool, reg *provider.Registry, engine storage.StorageEngine) *DramaHandler {
	return &DramaHandler{
		db:            database,
		pool:          pool,
		registry:      reg,
		storageEngine: engine,
	}
}

func (h *DramaHandler) SetEngine(eng *drama.Engine) {
	h.engine = eng
}

func (h *DramaHandler) providerActive(id string) (bool, int) {
	if h.registry == nil {
		return false, 0
	}
	p, ok := h.registry.Get(id)
	if !ok || p == nil {
		return false, 0
	}
	st := p.Stats()
	return st.Active > 0, st.Active
}

func (h *DramaHandler) chatGPTStats() (active int, paid int) {
	if h.pool == nil {
		return 0, 0
	}
	st := h.pool.Stats()
	paidCount := st.Active - st.FreeCount - st.NoAuthCount
	if paidCount < 0 {
		paidCount = 0
	}
	return st.Active, paidCount
}

// Capabilities GET /admin/api/v1/drama/capabilities
// 实时探测脚本分析、角色/分镜生图、图生图改图、TTS配音、Whisper转写与视频/口型合成可用性
func (h *DramaHandler) Capabilities(c *gin.Context) {
	cgptActive, cgptPaid := h.chatGPTStats()
	_, dsActive := h.providerActive("dashscope")
	_, sfActive := h.providerActive("siliconflow")
	_, jmActive := h.providerActive("jimeng")
	_, museActive := h.providerActive("meta_muse")
	_, grokActive := h.providerActive("grok")
	_, geminiActive := h.providerActive("gemini")
	localConfigured, localActive := h.providerActive("local_tts")

	imageProviderCatalog := dramaModelCatalog(h.pool, h.registry, "image_generation", nil)
	imageProviders := make(map[string]gin.H, len(imageProviderCatalog))
	for _, item := range imageProviderCatalog {
		imageProviders[item.ID] = gin.H{
			"available": item.Available,
			"active":    item.Active,
			"models":    item.Models,
			"status":    item.Status,
			"reason":    item.Reason,
		}
	}

	defaultImageModel := "auto"

	videoProviders := map[string]gin.H{
		"siliconflow": {
			"available":    sfActive > 0,
			"active":       sfActive,
			"models":       []string{"THUDM/CogVideoX-5b", "THUDM/CogVideoX-2b"},
			"supports_i2v": true,
			"supports_a2v": false,
		},
		"dashscope": {
			"available":    dsActive > 0,
			"active":       dsActive,
			"models":       []string{"wan-video-v1"},
			"supports_i2v": true,
			"supports_a2v": false,
		},
		"meta_muse": {
			"available":    museActive > 0,
			"active":       museActive,
			"models":       []string{"muse-video", "muse-talk"},
			"supports_i2v": true,
			"supports_a2v": true,
		},
		"jimeng": {
			"available":    jmActive > 0,
			"active":       jmActive,
			"models":       []string{"jimeng-video-2.0"},
			"supports_i2v": true,
			"supports_a2v": false,
		},
		"gemini": {
			"available":    geminiActive > 0,
			"active":       geminiActive,
			"models":       []string{"veo-3", "veo-3-fast", "veo-2", "veo-3-flow", "veo-2-flow"},
			"supports_i2v": true,
			"supports_a2v": false,
		},
	}

	imageAvailable := cgptActive > 0 || sfActive > 0 || dsActive > 0 || jmActive > 0 || grokActive > 0 || geminiActive > 0
	videoAvailable := sfActive > 0 || dsActive > 0 || museActive > 0 || jmActive > 0 || geminiActive > 0

	pickVideo := func(order ...string) string {
		for _, candidate := range order {
			switch candidate {
			case "THUDM/CogVideoX-5b", "THUDM/CogVideoX-2b":
				if sfActive > 0 {
					return candidate
				}
			case "wan-video-v1":
				if dsActive > 0 {
					return candidate
				}
			case "muse-video", "muse-talk":
				if museActive > 0 {
					return candidate
				}
			case "jimeng-video-2.0":
				if jmActive > 0 {
					return candidate
				}
			case "veo-3", "veo-3-fast", "veo-2", "veo-3-flow", "veo-2-flow":
				if geminiActive > 0 {
					return candidate
				}
			}
		}
		return ""
	}

	pickImage := func(order ...string) string {
		for _, candidate := range order {
			switch candidate {
			case "gpt-image-1":
				if cgptActive > 0 {
					return candidate
				}
			case "flux-schnell":
				if sfActive > 0 {
					return candidate
				}
			case "wanx-v1":
				if dsActive > 0 {
					return candidate
				}
			case "jimeng-4.5":
				if jmActive > 0 {
					return candidate
				}
			case "gemini-2.5-flash-image", "gemini-3-pro-image", "imagen-4", "imagen-3", "nano-banana":
				if geminiActive > 0 {
					return candidate
				}
			}
		}
		return defaultImageModel
	}

	var cachedLLMModels []string
	if h.pool != nil {
		cachedLLMModels = h.pool.CollectModels([]accounts.AccountType{accounts.TypeFree, accounts.TypePUID}, func(a *accounts.Account) bool {
			return AccountSatisfies(a, accounts.CapChat.Name)
		})
	}
	llmCatalog := dramaModelCatalog(h.pool, h.registry, "chat", cachedLLMModels)
	llmModels := append([]string{"auto"}, flattenDramaModelCatalog(llmCatalog, false)...)
	llmAvailable := false
	llmActive := 0
	for _, item := range llmCatalog {
		if item.Available && len(item.Models) > 0 {
			llmAvailable = true
		}
		if item.Available {
			llmActive += item.Active
		}
	}
	llmProviders := make(map[string]gin.H, len(llmCatalog))
	for _, item := range llmCatalog {
		llmProviders[item.ID] = gin.H{
			"available": item.Available,
			"active":    item.Active,
			"models":    item.Models,
			"status":    item.Status,
			"name":      item.Name,
			"reason":    item.Reason,
		}
	}

	videoModelsDetail := make([]VideoModelInfo, len(SupportedVideoModels))
	for i, vm := range SupportedVideoModels {
		active, _ := h.providerActive(vm.Provider)
		vm.Available = active
		videoModelsDetail[i] = vm
	}

	c.JSON(http.StatusOK, gin.H{
		"llm": gin.H{
			"available": llmAvailable,
			"active":    llmActive,
			"models":    llmModels,
			"providers": llmProviders,
			"reason": func() string {
				if llmAvailable {
					return ""
				}
				return "暂无可用拆本模型凭据；auto 会从配置后的可用文本模型随机选择"
			}(),
		},
		"image": gin.H{
			"available":      imageAvailable,
			"edit_available": cgptActive > 0 || geminiActive > 0,
			"default_model":  defaultImageModel,
			"providers":      imageProviders,
			"reason": func() string {
				if imageAvailable {
					return ""
				}
				return "暂无已激活生图供应商，请在账号/密钥池配置 SiliconFlow、百炼、即梦、Gemini 或 ChatGPT 账号"
			}(),
		},
		"tts": gin.H{
			"available":              true,
			"voice_design_available": dsActive > 0,
			"voice_clone_available":  dsActive > 0,
			"providers": gin.H{
				"local_tts":   gin.H{"available": localActive > 0, "active": localActive, "configured": localConfigured},
				"edge_tts":    gin.H{"available": true, "zero_config": true},
				"jianying":    gin.H{"available": false, "retired": true},
				"dashscope":   gin.H{"available": dsActive > 0, "active": dsActive},
				"siliconflow": gin.H{"available": sfActive > 0, "active": sfActive},
				"chatgpt":     gin.H{"available": cgptActive > 0, "active": cgptActive},
			},
		},
		"stt": gin.H{
			"available": cgptPaid > 0,
			"active":    cgptPaid,
			"models":    []string{"whisper-1"},
			"reason": func() string {
				if cgptPaid > 0 {
					return ""
				}
				return "Whisper 语音转写需要至少 1 个 Plus/付费 ChatGPT 会话账号；也可直接手动输入剧本"
			}(),
		},
		"video": gin.H{
			"available":         videoAvailable,
			"lipsync_available": museActive > 0,
			"providers":         videoProviders,
			"models_detail":     videoModelsDetail,
			"reason": func() string {
				if videoAvailable {
					return ""
				}
				return "暂无可用视频大模型凭据（CogVideoX / 通义万相 / Meta Muse / 即梦 / Google Veo），将自动切换高清关键帧 Ken Burns 运镜合成成片"
			}(),
		},
		"video_models": gin.H{
			"models": videoModelsDetail,
		},
		"recommended": gin.H{
			"free_first": gin.H{
				"llm_model":     "gpt-4o",
				"image_model":   pickImage("flux-schnell", "gemini-2.5-flash-image", "jimeng-4.5", "wanx-v1", "gpt-image-1"),
				"tts_voice":     "zh-CN-YunxiNeural",
				"video_model":   pickVideo("THUDM/CogVideoX-5b", "veo-3-fast", "wan-video-v1", "jimeng-video-2.0", "muse-video"),
				"fallback_mode": "ken_burns",
			},
			"quality_first": gin.H{
				"llm_model":     "gpt-4o",
				"image_model":   pickImage("gpt-image-1", "gemini-3-pro-image", "jimeng-4.5", "flux-schnell", "wanx-v1"),
				"tts_voice":     "zh-CN-XiaoxiaoNeural",
				"video_model":   pickVideo("muse-talk", "veo-3", "jimeng-video-2.0", "THUDM/CogVideoX-5b", "wan-video-v1"),
				"fallback_mode": "ken_burns",
			},
			"fast": gin.H{
				"llm_model":     "gpt-4o",
				"image_model":   pickImage("flux-schnell", "gemini-2.5-flash-image", "wanx-v1", "jimeng-4.5", "gpt-image-1"),
				"tts_voice":     "zh-CN-YunxiNeural",
				"video_model":   pickVideo("THUDM/CogVideoX-2b", "veo-3-fast", "wan-video-v1", "muse-video", "jimeng-video-2.0"),
				"fallback_mode": "ken_burns",
			},
		},
	})
}

type dramaProjectListItem struct {
	ID               string    `json:"id"`
	Title            string    `json:"title"`
	Genre            string    `json:"genre"`
	AspectRatio      string    `json:"aspect_ratio"`
	StylePreset      string    `json:"style_preset"`
	RoutingPolicy    string    `json:"routing_policy"`
	Outline          string    `json:"outline"`
	SchemaVersion    int       `json:"schema_version"`
	Revision         int64     `json:"revision"`
	Status           string    `json:"status"`
	ShotCount        int       `json:"shot_count"`
	ReadyNodes       int       `json:"ready_nodes"`
	TotalNodes       int       `json:"total_nodes"`
	AssetCount       int       `json:"asset_count"`
	UnusedAssetCount int       `json:"unused_asset_count"`
	HasTimeline      bool      `json:"has_timeline"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func collectActiveDramaAssetIDs(proj *drama.DramaProject) map[string]bool {
	active := make(map[string]bool)
	if proj == nil {
		return active
	}
	for _, ch := range proj.Characters {
		if ch.Portrait != "" {
			active[ch.Portrait] = true
		}
		for _, r := range []string{ch.RefImages.AnchorFull, ch.RefImages.FaceClose, ch.RefImages.SideView, ch.RefImages.BackView} {
			if r != "" {
				active[r] = true
			}
		}
	}
	for _, sc := range proj.Scenes {
		if sc.Anchor != "" {
			active[sc.Anchor] = true
		}
		for _, va := range sc.VisualAnchors {
			if va != "" {
				active[va] = true
			}
		}
	}
	for _, sh := range proj.Shots {
		if sh.Keyframe != "" {
			active[sh.Keyframe] = true
		}
		if sh.EndFrame != "" {
			active[sh.EndFrame] = true
		}
		for _, ref := range sh.ReferenceAssetIDs {
			if ref != "" {
				active[ref] = true
			}
		}
		for _, cand := range sh.CandidateKeyframes {
			if cand != "" {
				active[cand] = true
			}
		}
		if sh.Audio != "" {
			active[sh.Audio] = true
		}
		if sh.Video != "" {
			active[sh.Video] = true
		}
	}
	for _, st := range proj.Nodes {
		if st != nil && st.Output != "" && (st.Status == drama.StatusReady || st.Status == drama.StatusDegraded) {
			active[st.Output] = true
		}
	}
	if proj.Timeline.RenderedMP4 != "" {
		for id, asset := range proj.Assets {
			if asset.URL == proj.Timeline.RenderedMP4 {
				active[id] = true
			}
		}
	}
	return active
}

func summarizeDramaProject(rec db.DramaProjectRecord) dramaProjectListItem {
	item := dramaProjectListItem{
		ID:            rec.ID,
		Title:         rec.Title,
		Genre:         rec.Genre,
		AspectRatio:   rec.AspectRatio,
		StylePreset:   rec.StylePreset,
		RoutingPolicy: rec.RoutingPolicy,
		Outline:       rec.Outline,
		SchemaVersion: rec.SchemaVersion,
		Revision:      rec.Revision,
		Status:        rec.Status,
		ShotCount:     rec.ShotCount,
		CreatedAt:     rec.CreatedAt,
		UpdatedAt:     rec.UpdatedAt,
	}

	var proj *drama.DramaProject
	if strings.TrimSpace(rec.ProjectJSON) != "" {
		var parsed drama.DramaProject
		if json.Unmarshal([]byte(rec.ProjectJSON), &parsed) == nil {
			parsed.EnsureMaps()
			proj = &parsed
		}
	} else if strings.TrimSpace(rec.GraphJSON) != "" {
		if migrated, _, err := drama.MigrateGraphJSON(
			rec.ID, rec.Title, rec.Genre, rec.AspectRatio, rec.StylePreset, rec.RoutingPolicy, rec.Outline, rec.GraphJSON,
		); err == nil {
			proj = migrated
		}
	}

	if proj != nil {
		if len(proj.Shots) > 0 {
			item.ShotCount = len(proj.Shots)
		}
		expectedKeys := drama.ExpectedNodeKeys(proj)
		item.TotalNodes = len(expectedKeys)
		for _, k := range expectedKeys {
			if st := proj.Nodes[k]; st != nil && (st.Status == drama.StatusReady || st.Status == drama.StatusDegraded) {
				item.ReadyNodes++
			}
		}
		item.AssetCount = len(proj.Assets)
		active := collectActiveDramaAssetIDs(proj)
		for id := range proj.Assets {
			if !active[id] {
				item.UnusedAssetCount++
			}
		}
		item.HasTimeline = len(proj.Timeline.Tracks) > 0
	}
	return item
}

// ListProjects GET /admin/api/v1/drama/projects
func (h *DramaHandler) ListProjects(c *gin.Context) {
	if h.db == nil {
		c.JSON(http.StatusOK, gin.H{"data": []dramaProjectListItem{}})
		return
	}
	var records []db.DramaProjectRecord
	if err := h.db.Omit("layout_json").Order("updated_at desc").Limit(100).Find(&records).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	out := make([]dramaProjectListItem, 0, len(records))
	for _, rec := range records {
		out = append(out, summarizeDramaProject(rec))
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// GetProject GET /admin/api/v1/drama/projects/:id
func (h *DramaHandler) GetProject(c *gin.Context) {
	if h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database not initialized"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if h.engine != nil {
		proj, layout, rec, err := h.engine.LoadOrMigrateProject(id)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "drama project not found"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		drama.SyncNodeHashesAndStates(proj, false)
		var latestRun gin.H
		var latestRec db.DramaRunRecord
		if rErr := h.db.Where("project_id = ?", id).Order("created_at desc").First(&latestRec).Error; rErr == nil {
			latestRun = hydrateRunRecord(latestRec)
		}
		renderedLocalPath, _ := h.ResolveRenderedMP4LocalPath(proj.Timeline.RenderedMP4)
		respPayload := gin.H{
			"id":             rec.ID,
			"title":          rec.Title,
			"genre":          rec.Genre,
			"aspect_ratio":   rec.AspectRatio,
			"style_preset":   rec.StylePreset,
			"routing_policy": rec.RoutingPolicy,
			"outline":        rec.Outline,
			"schema_version": rec.SchemaVersion,
			"revision":       proj.Revision,
			"graph_json":     rec.GraphJSON,
			"status":         rec.Status,
			"shot_count":     len(proj.Shots),
			"created_at":     rec.CreatedAt,
			"updated_at":     rec.UpdatedAt,
			"project":        proj,
			"layout":         layout,
			"active_run_id":  h.engine.GetActiveRunID(id),
			"latest_run":     latestRun,
		}
		if renderedLocalPath != "" {
			respPayload["rendered_mp4_local_path"] = renderedLocalPath
		}
		c.JSON(http.StatusOK, respPayload)
		return
	}

	var rec db.DramaProjectRecord
	if err := h.db.First(&rec, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "drama project not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, rec)
}

type saveDramaProjectRequest struct {
	ID            string              `json:"id"`
	Title         string              `json:"title"`
	Genre         string              `json:"genre"`
	AspectRatio   string              `json:"aspect_ratio"`
	StylePreset   string              `json:"style_preset"`
	RoutingPolicy string              `json:"routing_policy"`
	Outline       string              `json:"outline"`
	GraphJSON     string              `json:"graph_json"`
	Project       *drama.DramaProject `json:"project,omitempty"`
	Layout        *drama.LayoutData   `json:"layout,omitempty"`
	Status        string              `json:"status"`
	ShotCount     int                 `json:"shot_count"`
}

// SaveProject POST /admin/api/v1/drama/projects 与 PUT /admin/api/v1/drama/projects/:id
func (h *DramaHandler) SaveProject(c *gin.Context) {
	if h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database not initialized"})
		return
	}
	var req saveDramaProjectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	paramID := strings.TrimSpace(c.Param("id"))
	if paramID != "" {
		req.ID = paramID
	}
	if strings.TrimSpace(req.ID) == "" {
		req.ID = "drama_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	}
	if strings.TrimSpace(req.Title) == "" {
		req.Title = "未命名短剧工程"
	}
	if strings.TrimSpace(req.AspectRatio) == "" {
		req.AspectRatio = "9:16"
	}
	if strings.TrimSpace(req.RoutingPolicy) == "" {
		req.RoutingPolicy = "free_first"
	}
	if strings.TrimSpace(req.Status) == "" {
		req.Status = "draft"
	}

	var projBytesStr, layoutBytesStr string
	var schemaVer int = drama.CurrentSchemaVersion
	var revision int64 = 1

	var existing db.DramaProjectRecord
	err := h.db.First(&existing, "id = ?", req.ID).Error

	if req.Project != nil {
		req.Project.ID = req.ID
		req.Project.EnsureMaps()
		drama.SyncNodeHashesAndStates(req.Project, false)
		if err == nil {
			req.Project.Revision = existing.Revision + 1
		}
		revision = req.Project.Revision
		schemaVer = req.Project.SchemaVersion
		req.Title = req.Project.Script.Title
		req.Genre = req.Project.Script.Genre
		req.AspectRatio = req.Project.Script.AspectRatio
		req.StylePreset = req.Project.Script.Style
		req.RoutingPolicy = req.Project.Script.RoutingPolicy
		req.Outline = req.Project.Script.Outline
		req.ShotCount = len(req.Project.Shots)
		if b, mErr := json.Marshal(req.Project); mErr == nil {
			projBytesStr = string(b)
		}
	} else if strings.TrimSpace(req.GraphJSON) != "" {
		if migrated, migLayout, mErr := drama.MigrateGraphJSON(req.ID, req.Title, req.Genre, req.AspectRatio, req.StylePreset, req.RoutingPolicy, req.Outline, req.GraphJSON); mErr == nil {
			if err == nil {
				migrated.Revision = existing.Revision + 1
			}
			revision = migrated.Revision
			if b, jErr := json.Marshal(migrated); jErr == nil {
				projBytesStr = string(b)
			}
			if req.Layout == nil && migLayout != nil {
				req.Layout = migLayout
			}
		}
	}
	if req.Layout != nil {
		if lb, lErr := json.Marshal(req.Layout); lErr == nil {
			layoutBytesStr = string(lb)
		}
	}

	if err == nil {
		existing.Title = req.Title
		existing.Genre = req.Genre
		existing.AspectRatio = req.AspectRatio
		existing.StylePreset = req.StylePreset
		existing.RoutingPolicy = req.RoutingPolicy
		existing.Outline = req.Outline
		existing.SchemaVersion = schemaVer
		if revision > existing.Revision {
			existing.Revision = revision
		}
		if projBytesStr != "" {
			existing.ProjectJSON = projBytesStr
		}
		if layoutBytesStr != "" {
			existing.LayoutJSON = layoutBytesStr
		}
		if req.GraphJSON != "" {
			existing.GraphJSON = req.GraphJSON
		}
		existing.Status = req.Status
		existing.ShotCount = req.ShotCount
		if saveErr := h.db.Save(&existing).Error; saveErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": saveErr.Error()})
			return
		}
		c.JSON(http.StatusOK, existing)
		return
	}

	rec := db.DramaProjectRecord{
		ID:            req.ID,
		Title:         req.Title,
		Genre:         req.Genre,
		AspectRatio:   req.AspectRatio,
		StylePreset:   req.StylePreset,
		RoutingPolicy: req.RoutingPolicy,
		Outline:       req.Outline,
		SchemaVersion: schemaVer,
		Revision:      revision,
		ProjectJSON:   projBytesStr,
		LayoutJSON:    layoutBytesStr,
		GraphJSON:     req.GraphJSON,
		Status:        req.Status,
		ShotCount:     req.ShotCount,
	}
	if createErr := h.db.Create(&rec).Error; createErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": createErr.Error()})
		return
	}
	c.JSON(http.StatusOK, rec)
}

// DeleteProject DELETE /admin/api/v1/drama/projects/:id
func (h *DramaHandler) DeleteProject(c *gin.Context) {
	if h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database not initialized"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing project id"})
		return
	}
	if err := h.db.Delete(&db.DramaProjectRecord{}, "id = ?", id).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "deleted", "id": id})
}

type cacheMediaRequest struct {
	URL      string `json:"url"`
	DataURL  string `json:"data_url"`
	Category string `json:"category"` // images | videos | audio
	ID       string `json:"id"`
	MimeType string `json:"mime_type"`
}

func inferCategoryFromMime(mimeType string) string {
	lower := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.HasPrefix(lower, "video/"):
		return "videos"
	case strings.HasPrefix(lower, "audio/"):
		return "audio"
	default:
		return "images"
	}
}

func decodeDataURLPayload(raw string) (mimeType string, data []byte, err error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "data:") {
		return "", nil, fmt.Errorf("not a data URL")
	}
	rest := strings.TrimPrefix(trimmed, "data:")
	commaIdx := strings.Index(rest, ",")
	if commaIdx <= 0 {
		return "", nil, fmt.Errorf("malformed data URL")
	}
	meta := rest[:commaIdx]
	payload := rest[commaIdx+1:]
	if !strings.Contains(meta, ";base64") {
		return "", nil, fmt.Errorf("only base64 data URLs are supported")
	}
	mimeType = strings.TrimSpace(strings.SplitN(meta, ";", 2)[0])
	decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
	if decErr != nil {
		decoded, decErr = base64.RawStdEncoding.DecodeString(strings.TrimSpace(payload))
		if decErr != nil {
			return "", nil, decErr
		}
	}
	return mimeType, decoded, nil
}

// CacheMedia POST /admin/api/v1/drama/media/cache
// 将远程媒体 URL 或前端本地上传 Data URL 缓存为站内同源 `/storage/...` 静态资源，避免 Canvas 跨域污染与 URL 过期失效
func (h *DramaHandler) CacheMedia(c *gin.Context) {
	if h.storageEngine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "storage engine unavailable"})
		return
	}
	mse, ok := h.storageEngine.(storage.MediaStorageEngine)
	if !ok || mse == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "storage engine does not support categorized media"})
		return
	}

	var req cacheMediaRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	rawURL := strings.TrimSpace(req.URL)
	rawDataURL := strings.TrimSpace(req.DataURL)
	if rawDataURL == "" && strings.HasPrefix(rawURL, "data:") {
		rawDataURL = rawURL
		rawURL = ""
	}

	if rawDataURL == "" && strings.HasPrefix(rawURL, "/storage/") {
		c.JSON(http.StatusOK, gin.H{
			"local_url": rawURL,
			"cached":    true,
		})
		return
	}

	var data []byte
	mimeType := strings.TrimSpace(req.MimeType)
	if rawDataURL != "" {
		decMime, decBytes, err := decodeDataURLPayload(rawDataURL)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		data = decBytes
		if mimeType == "" {
			mimeType = decMime
		}
	} else if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
		fetchCtx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, rawURL, nil)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		client := &http.Client{Timeout: 45 * time.Second}
		resp, err := client.Do(httpReq)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			c.JSON(http.StatusBadGateway, gin.H{"error": fmt.Sprintf("upstream returned status %d", resp.StatusCode)})
			return
		}
		readBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
		if readErr != nil || len(readBytes) == 0 {
			c.JSON(http.StatusBadGateway, gin.H{"error": "empty or unreadable upstream media"})
			return
		}
		data = readBytes
		if mimeType == "" {
			mimeType = strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0])
		}
	} else {
		c.JSON(http.StatusBadRequest, gin.H{"error": "either url or data_url must be provided"})
		return
	}

	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	category := strings.TrimSpace(req.Category)
	if category == "" {
		category = inferCategoryFromMime(mimeType)
	}

	fileID := strings.TrimSpace(req.ID)
	if fileID == "" {
		fileID = "drama_media_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	}

	localURL, relPath, err := mse.SaveInCategory(context.Background(), category, fileID, data, mimeType)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"local_url":  localURL,
		"rel_path":   relPath,
		"category":   category,
		"mime_type":  mimeType,
		"size_bytes": len(data),
		"cached":     true,
	})
}

// ServeCachedAudio GET /storage/audio/:filename
func (h *DramaHandler) ServeCachedAudio(c *gin.Context) {
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Cross-Origin-Resource-Policy", "cross-origin")
	filename := filepath.Base(strings.TrimSpace(c.Param("filename")))
	if filename == "" || filename == "." || strings.Contains(filename, "..") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid audio filename"})
		return
	}
	const cacheCtl = "public, max-age=31536000, immutable"
	if serveLocalMediaFile(c, h.storageEngine, "audio/"+filename, cacheCtl) {
		return
	}
	if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
		if data, err := mse.Read(c.Request.Context(), "audio/"+filename); err == nil && len(data) > 0 {
			serveRangeMediaBytes(c, filename, detectMediaMimeFromExt(filepath.Ext(filename), data), cacheCtl, time.Time{}, data)
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "audio not found"})
}

// PatchProject PATCH /admin/api/v1/drama/projects/:id
// 支持 RFC 6902 JSON Patch 与 If-Match: <revision> 乐观锁，并触发下游连带 stale 传播。
func (h *DramaHandler) PatchProject(c *gin.Context) {
	if h.engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "drama engine not initialized"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, 4<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var ops []drama.PatchOperation
	var bodyRevision int64
	if len(rawBody) > 0 && rawBody[0] == '[' {
		if err := json.Unmarshal(rawBody, &ops); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	} else {
		var wrapper struct {
			Revision int64                  `json:"revision"`
			Ops      []drama.PatchOperation `json:"ops"`
		}
		if err := json.Unmarshal(rawBody, &wrapper); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		ops = wrapper.Ops
		bodyRevision = wrapper.Revision
	}

	proj, layout, _, err := h.engine.LoadOrMigrateProject(id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "drama project not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	ifMatch := strings.TrimSpace(c.GetHeader("If-Match"))
	expectedRev := bodyRevision
	if ifMatch != "" {
		cleaned := strings.Trim(ifMatch, `"W/ `)
		if parsed, pErr := strconv.ParseInt(cleaned, 10, 64); pErr == nil {
			expectedRev = parsed
		}
	}
	if expectedRev > 0 && expectedRev != proj.Revision {
		c.JSON(http.StatusConflict, gin.H{
			"error":            "revision conflict",
			"current_revision": proj.Revision,
		})
		return
	}

	updated, err := drama.ApplyJSONPatch(proj, ops)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.engine.SaveProjectState(id, updated, layout); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"revision": updated.Revision,
		"project":  updated,
		"layout":   layout,
	})
}

// StartRun POST /admin/api/v1/drama/projects/:id/runs
func (h *DramaHandler) StartRun(c *gin.Context) {
	if h.engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "drama engine not initialized"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	var opts drama.RunOptions
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&opts); err != nil && !errors.Is(err, io.EOF) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	runRec, alreadyRunning, err := h.engine.StartRun(c.Request.Context(), id, opts)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "drama project not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	status := http.StatusAccepted
	if alreadyRunning {
		status = http.StatusOK
	}
	c.JSON(status, gin.H{
		"run":             runRec,
		"already_running": alreadyRunning,
	})
}

func hydrateRunRecord(rec db.DramaRunRecord) gin.H {
	var logs []drama.RunLogEntry
	if strings.TrimSpace(rec.LogsJSON) != "" {
		_ = json.Unmarshal([]byte(rec.LogsJSON), &logs)
	}
	if logs == nil {
		logs = []drama.RunLogEntry{}
	}
	var summary *drama.RunSummary
	if strings.TrimSpace(rec.SummaryJSON) != "" {
		var s drama.RunSummary
		if err := json.Unmarshal([]byte(rec.SummaryJSON), &s); err == nil {
			summary = &s
		}
	}
	return gin.H{
		"id":          rec.ID,
		"project_id":  rec.ProjectID,
		"status":      rec.Status,
		"until":       rec.Until,
		"error":       rec.Error,
		"logs":        logs,
		"summary":     summary,
		"created_at":  rec.CreatedAt,
		"updated_at":  rec.UpdatedAt,
		"finished_at": rec.FinishedAt,
	}
}

// ListRuns GET /admin/api/v1/drama/projects/:id/runs
func (h *DramaHandler) ListRuns(c *gin.Context) {
	if h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database not initialized"})
		return
	}
	pid := strings.TrimSpace(c.Param("id"))
	var records []db.DramaRunRecord
	if err := h.db.Where("project_id = ?", pid).Order("created_at desc").Limit(15).Find(&records).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	out := make([]gin.H, 0, len(records))
	for _, r := range records {
		out = append(out, hydrateRunRecord(r))
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// GetRun GET /admin/api/v1/drama/projects/:id/runs/:rid
func (h *DramaHandler) GetRun(c *gin.Context) {
	if h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database not initialized"})
		return
	}
	rid := strings.TrimSpace(c.Param("rid"))
	var rec db.DramaRunRecord
	if err := h.db.First(&rec, "id = ?", rid).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "run not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, hydrateRunRecord(rec))
}

// StreamRunEvents GET /admin/api/v1/drama/projects/:id/runs/:rid/events
func (h *DramaHandler) StreamRunEvents(c *gin.Context) {
	if h.engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "drama engine not initialized"})
		return
	}
	rid := strings.TrimSpace(c.Param("rid"))
	pid := strings.TrimSpace(c.Param("id"))

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	ch, unsub, ok := h.engine.Subscribe(rid)
	if !ok {
		// Run 已完成或不在内存，查库后回放历史日志与终态事件并结束
		var rec db.DramaRunRecord
		if err := h.db.First(&rec, "id = ?", rid).Error; err == nil {
			var logs []drama.RunLogEntry
			if strings.TrimSpace(rec.LogsJSON) != "" {
				_ = json.Unmarshal([]byte(rec.LogsJSON), &logs)
			}
			var summary *drama.RunSummary
			if strings.TrimSpace(rec.SummaryJSON) != "" {
				var s drama.RunSummary
				if json.Unmarshal([]byte(rec.SummaryJSON), &s) == nil {
					summary = &s
				}
			}
			for i := range logs {
				entry := logs[i]
				b, _ := json.Marshal(drama.RunEvent{
					Type:      "run.log",
					RunID:     rec.ID,
					ProjectID: pid,
					NodeKey:   entry.NodeKey,
					Log:       &entry,
					Summary:   summary,
					Timestamp: entry.Timestamp,
				})
				_, _ = fmt.Fprintf(c.Writer, "event: run.log\ndata: %s\n\n", b)
			}
			payload, _ := json.Marshal(drama.RunEvent{
				Type:      "run.update",
				RunID:     rec.ID,
				ProjectID: pid,
				Status:    rec.Status,
				Message:   rec.Error,
				Summary:   summary,
				Timestamp: time.Now().UTC().Format(time.RFC3339),
			})
			_, _ = fmt.Fprintf(c.Writer, "event: run.update\ndata: %s\n\n", payload)
			c.Writer.Flush()
		}
		return
	}
	defer unsub()

	// 先回放当前内存中已产生的历史日志与进度汇总，避免刷新丢日志
	if snapLogs, snapSum, hasSnap := h.engine.GetRunSnapshot(rid); hasSnap {
		for i := range snapLogs {
			entry := snapLogs[i]
			b, _ := json.Marshal(drama.RunEvent{
				Type:      "run.log",
				RunID:     rid,
				ProjectID: pid,
				NodeKey:   entry.NodeKey,
				Log:       &entry,
				Summary:   &snapSum,
				Timestamp: entry.Timestamp,
			})
			_, _ = fmt.Fprintf(c.Writer, "event: run.log\ndata: %s\n\n", b)
		}
		c.Writer.Flush()
	}

	ctx := c.Request.Context()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-keepalive.C:
			_, _ = fmt.Fprint(c.Writer, ": keepalive\n\n")
			c.Writer.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			b, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", ev.Type, b)
			c.Writer.Flush()
			if ev.Type == "run.update" && (ev.Status == "completed" || ev.Status == "partial" || ev.Status == "failed" || ev.Status == "cancelled") {
				return
			}
		}
	}
}

func (h *DramaHandler) setNodeLock(c *gin.Context, locked bool) {
	if h.engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "drama engine not initialized"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	nodeKey := strings.TrimSpace(c.Param("nodeKey"))
	proj, err := h.engine.SetNodeLocked(id, nodeKey, locked)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "drama project not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"revision": proj.Revision,
		"node_key": nodeKey,
		"locked":   locked,
		"project":  proj,
	})
}

// LockNode POST /admin/api/v1/drama/projects/:id/nodes/:nodeKey/lock
func (h *DramaHandler) LockNode(c *gin.Context) {
	h.setNodeLock(c, true)
}

// UnlockNode POST /admin/api/v1/drama/projects/:id/nodes/:nodeKey/unlock
func (h *DramaHandler) UnlockNode(c *gin.Context) {
	h.setNodeLock(c, false)
}

// RetryNode POST /admin/api/v1/drama/projects/:id/nodes/:nodeKey/retry
func (h *DramaHandler) RetryNode(c *gin.Context) {
	if h.engine == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "drama engine not initialized"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	nodeKey := strings.TrimSpace(c.Param("nodeKey"))
	runRec, alreadyRunning, err := h.engine.StartRun(c.Request.Context(), id, drama.RunOptions{
		Targets: []string{nodeKey},
		Force:   []string{nodeKey},
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{
		"run":             runRec,
		"already_running": alreadyRunning,
	})
}

func (h *DramaHandler) loadProjectAndLayout(id string) (*drama.DramaProject, *drama.LayoutData, *db.DramaProjectRecord, error) {
	if h.engine != nil {
		return h.engine.LoadOrMigrateProject(id)
	}
	if h.db == nil {
		return nil, nil, nil, errors.New("database not initialized")
	}
	var rec db.DramaProjectRecord
	if err := h.db.First(&rec, "id = ?", id).Error; err != nil {
		return nil, nil, nil, err
	}
	var layout drama.LayoutData
	if strings.TrimSpace(rec.LayoutJSON) != "" {
		_ = json.Unmarshal([]byte(rec.LayoutJSON), &layout)
	}
	if strings.TrimSpace(rec.ProjectJSON) != "" {
		var proj drama.DramaProject
		if err := json.Unmarshal([]byte(rec.ProjectJSON), &proj); err == nil {
			proj.ID = rec.ID
			proj.EnsureMaps()
			if rec.Revision > proj.Revision {
				proj.Revision = rec.Revision
			}
			return &proj, &layout, &rec, nil
		}
	}
	proj, migLayout, err := drama.MigrateGraphJSON(rec.ID, rec.Title, rec.Genre, rec.AspectRatio, rec.StylePreset, rec.RoutingPolicy, rec.Outline, rec.GraphJSON)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(layout.Positions) == 0 && migLayout != nil {
		layout = *migLayout
	}
	return proj, &layout, &rec, nil
}

func (h *DramaHandler) saveProjectAndLayout(id string, proj *drama.DramaProject, layout *drama.LayoutData, rec *db.DramaProjectRecord) error {
	if h.engine != nil {
		return h.engine.SaveProjectState(id, proj, layout)
	}
	if h.db == nil || rec == nil || proj == nil {
		return errors.New("database not initialized")
	}
	proj.EnsureMaps()
	b, err := json.Marshal(proj)
	if err != nil {
		return err
	}
	rec.ProjectJSON = string(b)
	rec.Revision = proj.Revision
	rec.ShotCount = len(proj.Shots)
	if layout != nil {
		if lb, lErr := json.Marshal(layout); lErr == nil {
			rec.LayoutJSON = string(lb)
		}
	}
	return h.db.Save(rec).Error
}

// SelectProjectAsset POST /admin/api/v1/drama/projects/:id/assets/select
// 将历史候选物料切换绑定为指定节点的当前生效版本，并自动标记下游时间线为待更新。
func (h *DramaHandler) SelectProjectAsset(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	var req struct {
		NodeKey string `json:"node_key"`
		AssetID string `json:"asset_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	req.NodeKey = strings.TrimSpace(req.NodeKey)
	req.AssetID = strings.TrimSpace(req.AssetID)
	if req.NodeKey == "" || req.AssetID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "node_key and asset_id are required"})
		return
	}

	proj, layout, rec, err := h.loadProjectAndLayout(id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "drama project not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	asset, exists := proj.Assets[req.AssetID]
	if !exists || strings.TrimSpace(asset.URL) == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "asset not found in project"})
		return
	}

	bound := false
	switch {
	case strings.HasPrefix(req.NodeKey, "image.portrait:"):
		cid := strings.TrimPrefix(req.NodeKey, "image.portrait:")
		for i := range proj.Characters {
			if proj.Characters[i].ID == cid {
				proj.Characters[i].Portrait = req.AssetID
				bound = true
				break
			}
		}
	case strings.HasPrefix(req.NodeKey, "image.scene:"):
		sid := strings.TrimPrefix(req.NodeKey, "image.scene:")
		for i := range proj.Scenes {
			if proj.Scenes[i].ID == sid {
				proj.Scenes[i].Anchor = req.AssetID
				bound = true
				break
			}
		}
	case strings.HasPrefix(req.NodeKey, "image.keyframe:"):
		shid := strings.TrimPrefix(req.NodeKey, "image.keyframe:")
		for i := range proj.Shots {
			if proj.Shots[i].ID == shid {
				proj.Shots[i].Keyframe = req.AssetID
				bound = true
				break
			}
		}
	case strings.HasPrefix(req.NodeKey, "tts.line:"):
		shid := strings.TrimPrefix(req.NodeKey, "tts.line:")
		for i := range proj.Shots {
			if proj.Shots[i].ID == shid {
				proj.Shots[i].Audio = req.AssetID
				bound = true
				break
			}
		}
	case strings.HasPrefix(req.NodeKey, "video.clip:"):
		shid := strings.TrimPrefix(req.NodeKey, "video.clip:")
		for i := range proj.Shots {
			if proj.Shots[i].ID == shid {
				proj.Shots[i].Video = req.AssetID
				bound = true
				break
			}
		}
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported node_key for asset selection"})
		return
	}
	if !bound {
		c.JSON(http.StatusNotFound, gin.H{"error": "target entity for node_key not found"})
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	st := proj.Nodes[req.NodeKey]
	if st == nil {
		st = &drama.NodeState{}
		proj.Nodes[req.NodeKey] = st
	}
	st.Status = drama.StatusReady
	st.Output = req.AssetID
	st.Error = ""
	st.StatusNote = "已从历史版本切换绑定"
	if asset.Model != "" {
		st.ModelUsed = asset.Model
	}
	st.InputHash = drama.ComputeNodeInputHash(proj, req.NodeKey)
	st.UpdatedAt = now

	drama.SyncNodeHashesAndStates(proj, false)
	if tlSt := proj.Nodes[drama.TimelineNodeKey()]; tlSt != nil && !tlSt.Locked && tlSt.Status == drama.StatusReady {
		tlSt.Status = drama.StatusStale
		tlSt.UpdatedAt = now
	}
	proj.Revision++

	if err := h.saveProjectAndLayout(id, proj, layout, rec); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"revision": proj.Revision,
		"project":  proj,
		"layout":   layout,
	})
}

func isStorageURLReferencedElsewhere(gdb *gorm.DB, currentProjectID, storageURL string) bool {
	if gdb == nil || strings.TrimSpace(storageURL) == "" {
		return false
	}
	likePattern := "%" + storageURL + "%"
	var otherProjCount int64
	_ = gdb.Model(&db.DramaProjectRecord{}).
		Where("id <> ? AND (project_json LIKE ? OR graph_json LIKE ?)", currentProjectID, likePattern, likePattern).
		Count(&otherProjCount).Error
	if otherProjCount > 0 {
		return true
	}

	var galleryCount int64
	_ = gdb.Model(&db.GalleryWork{}).Where("url = ?", storageURL).Count(&galleryCount).Error
	if galleryCount > 0 {
		return true
	}

	var audioCount int64
	_ = gdb.Model(&db.AudioGenerationRecord{}).Where("audio_url = ?", storageURL).Count(&audioCount).Error
	if audioCount > 0 {
		return true
	}

	var videoCount int64
	_ = gdb.Model(&db.VideoTaskRecord{}).
		Where("video_url = ? OR image_url = ? OR audio_url = ?", storageURL, storageURL, storageURL).
		Count(&videoCount).Error
	return videoCount > 0
}

// PruneProjectAssets POST /admin/api/v1/drama/projects/:id/assets/prune
// 清理工程中未被任何角色、场景、分镜或时间线引用的冗余历史物料；
// 当 delete_storage_files=true 时，先校验全库无跨工程/图库引用再删除底层 /storage/* 文件。
func (h *DramaHandler) PruneProjectAssets(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	var req struct {
		DeleteStorageFiles bool `json:"delete_storage_files"`
	}
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}

	proj, layout, rec, err := h.loadProjectAndLayout(id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "drama project not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	activeIDs := collectActiveDramaAssetIDs(proj)
	removedAssets := make([]drama.AssetSpec, 0)
	for assetID, asset := range proj.Assets {
		if !activeIDs[assetID] {
			removedAssets = append(removedAssets, asset)
			delete(proj.Assets, assetID)
		}
	}

	if len(removedAssets) > 0 {
		proj.Revision++
		if err := h.saveProjectAndLayout(id, proj, layout, rec); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}

	deletedFiles := []string{}
	skippedFiles := []string{}
	if req.DeleteStorageFiles && h.storageEngine != nil && len(removedAssets) > 0 {
		remainingURLs := make(map[string]bool, len(proj.Assets))
		for _, a := range proj.Assets {
			if a.URL != "" {
				remainingURLs[a.URL] = true
			}
		}
		seenCandidate := make(map[string]bool)
		for _, a := range removedAssets {
			u := strings.TrimSpace(a.URL)
			if !strings.HasPrefix(u, "/storage/") || seenCandidate[u] {
				continue
			}
			seenCandidate[u] = true
			if remainingURLs[u] || isStorageURLReferencedElsewhere(h.db, id, u) {
				skippedFiles = append(skippedFiles, u)
				continue
			}
			relPath := strings.TrimPrefix(u, "/storage/")
			if delErr := h.storageEngine.Delete(c.Request.Context(), relPath); delErr == nil {
				deletedFiles = append(deletedFiles, u)
			} else {
				skippedFiles = append(skippedFiles, u)
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"revision":                 proj.Revision,
		"removed_assets":           len(removedAssets),
		"deleted_files":            deletedFiles,
		"skipped_referenced_files": skippedFiles,
		"project":                  proj,
	})
}

// ResolveRenderedMP4LocalPath 在不触发网络下载的前提下解析站内成片 URL 对应的本地绝对路径。
func (h *DramaHandler) ResolveRenderedMP4LocalPath(renderedURL string) (string, bool) {
	u := strings.TrimSpace(renderedURL)
	if u == "" {
		return "", false
	}
	if strings.HasPrefix(u, "/storage/videos/") {
		filename := filepath.Base(strings.TrimPrefix(u, "/storage/videos/"))
		if filename != "" && filename != "." && !strings.Contains(filename, "..") {
			if lpr, ok := h.storageEngine.(storage.LocalPathResolver); ok && lpr != nil {
				if fp, exists := lpr.LocalFilePath("videos/" + filename); exists {
					if abs, err := filepath.Abs(fp); err == nil {
						return filepath.Clean(abs), true
					}
				}
			}
			direct := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", filename))
			if info, err := os.Stat(direct); err == nil && !info.IsDir() && info.Size() > 0 {
				if abs, err := filepath.Abs(direct); err == nil {
					return filepath.Clean(abs), true
				}
			}
		}
	}
	if strings.HasPrefix(u, "/v1/videos/files/") {
		id := strings.TrimSuffix(filepath.Base(strings.TrimPrefix(u, "/v1/videos/files/")), ".mp4")
		if id != "" && id != "." && !strings.Contains(id, "..") {
			if lpr, ok := h.storageEngine.(storage.LocalPathResolver); ok && lpr != nil {
				if fp, exists := lpr.LocalFilePath("videos/" + id + ".mp4"); exists {
					if abs, err := filepath.Abs(fp); err == nil {
						return filepath.Clean(abs), true
					}
				}
			}
			direct := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", id+".mp4"))
			if info, err := os.Stat(direct); err == nil && !info.IsDir() && info.Size() > 0 {
				if abs, err := filepath.Abs(direct); err == nil {
					return filepath.Clean(abs), true
				}
			}
		}
	}
	return "", false
}

func (h *DramaHandler) materializeDramaVideoLocal(ctx context.Context, projectID, renderedURL string) (absPath, localURL, storageURL string, err error) {
	if p, ok := h.ResolveRenderedMP4LocalPath(renderedURL); ok {
		return p, renderedURL, renderedURL, nil
	}
	u := strings.TrimSpace(renderedURL)
	var data []byte
	idHint := fmt.Sprintf("drama_mp4_%s_%d", projectID, time.Now().UnixMilli())
	if strings.HasPrefix(u, "/storage/") {
		if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
			rel := strings.TrimPrefix(u, "/storage/")
			data, _ = mse.Read(ctx, rel)
			idHint = strings.TrimSuffix(filepath.Base(rel), ".mp4")
		}
	} else if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		fetchCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
		defer cancel()
		req, rErr := http.NewRequestWithContext(fetchCtx, http.MethodGet, u, nil)
		if rErr != nil {
			return "", "", "", rErr
		}
		client := &http.Client{Timeout: 120 * time.Second}
		resp, dErr := client.Do(req)
		if dErr != nil {
			return "", "", "", dErr
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", "", "", fmt.Errorf("download rendered MP4 HTTP %d", resp.StatusCode)
		}
		readBytes, rdErr := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
		if rdErr != nil || len(readBytes) == 0 {
			return "", "", "", fmt.Errorf("read rendered MP4 failed: %v", rdErr)
		}
		data = readBytes
	}
	if len(data) == 0 {
		return "", "", "", fmt.Errorf("rendered MP4 is not available locally (url=%q)", u)
	}
	if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
		if savedURL, relPath, sErr := mse.SaveInCategory(ctx, "videos", idHint, data, "video/mp4"); sErr == nil {
			storageURL = savedURL
			localURL = savedURL
			if lpr, okLPR := h.storageEngine.(storage.LocalPathResolver); okLPR && lpr != nil {
				if fp, exists := lpr.LocalFilePath(relPath); exists {
					if abs, aErr := filepath.Abs(fp); aErr == nil {
						return filepath.Clean(abs), localURL, storageURL, nil
					}
				}
			}
		}
	}
	outDir := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos"))
	if mkErr := os.MkdirAll(outDir, 0755); mkErr != nil {
		return "", "", "", mkErr
	}
	outPath := filepath.Join(outDir, idHint+".mp4")
	if wErr := os.WriteFile(outPath, data, 0644); wErr != nil {
		return "", "", "", wErr
	}
	abs, aErr := filepath.Abs(outPath)
	if aErr != nil {
		abs = filepath.Clean(outPath)
	} else {
		abs = filepath.Clean(abs)
	}
	if localURL == "" {
		localURL = "/v1/videos/files/" + idHint
	}
	return abs, localURL, storageURL, nil
}

// ExportProjectMP4 解析或同步渲染指定短剧工程的最终 MP4 成片，并返回校验后的本地绝对路径与 MP4 元数据。
func (h *DramaHandler) ExportProjectMP4(ctx context.Context, projectID string, renderIfMissing bool) (map[string]interface{}, error) {
	if h.engine == nil {
		return nil, fmt.Errorf("drama engine not initialized")
	}
	pid := strings.TrimSpace(projectID)
	proj, _, _, err := h.engine.LoadOrMigrateProject(pid)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(proj.Timeline.RenderedMP4) == "" {
		if strings.TrimSpace(os.Getenv("RENDER_SERVICE_URL")) == "" {
			return map[string]interface{}{
				"project_id":     proj.ID,
				"status":         "not_configured",
				"local_exists":   false,
				"timeline_ready": len(proj.Timeline.Tracks) > 0,
				"duration_sec":   proj.Timeline.DurationSec,
				"aspect_ratio":   proj.Script.AspectRatio,
				"message":        "RENDER_SERVICE_URL is not configured and no local rendered MP4 exists; configure RENDER_SERVICE_URL to render server-side MP4 or export via browser Canvas+MediaRecorder",
			}, nil
		}
		if !renderIfMissing {
			return map[string]interface{}{
				"project_id":     proj.ID,
				"status":         "not_rendered",
				"local_exists":   false,
				"timeline_ready": len(proj.Timeline.Tracks) > 0,
				"duration_sec":   proj.Timeline.DurationSec,
				"aspect_ratio":   proj.Script.AspectRatio,
				"message":        "rendered_mp4 is empty; pass render_if_missing=true or run render.mp4 first",
			}, nil
		}
		renderedProj, degraded, statusNote, rErr := h.engine.RenderProjectMP4Sync(ctx, pid)
		if rErr != nil {
			return nil, rErr
		}
		if degraded || renderedProj == nil || strings.TrimSpace(renderedProj.Timeline.RenderedMP4) == "" {
			return map[string]interface{}{
				"project_id":   proj.ID,
				"status":       "degraded",
				"local_exists": false,
				"aspect_ratio": proj.Script.AspectRatio,
				"message":      statusNote,
			}, nil
		}
		proj = renderedProj
	}

	absPath, localURL, storageURL, matErr := h.materializeDramaVideoLocal(ctx, proj.ID, proj.Timeline.RenderedMP4)
	if matErr != nil {
		return nil, matErr
	}
	info, statErr := os.Stat(absPath)
	if statErr != nil || info.IsDir() || info.Size() <= 0 {
		return nil, fmt.Errorf("rendered MP4 missing or empty at %q", absPath)
	}
	meta, _ := InspectMP4File(absPath)
	durSec := meta.DurationSec
	if durSec <= 0 {
		durSec = proj.Timeline.DurationSec
	}
	return map[string]interface{}{
		"project_id":      proj.ID,
		"status":          "ready",
		"local_file_path": absPath,
		"local_exists":    true,
		"local_url":       localURL,
		"storage_url":     storageURL,
		"file_size":       info.Size(),
		"width":           meta.Width,
		"height":          meta.Height,
		"resolution":      meta.Resolution,
		"aspect_ratio":    proj.Script.AspectRatio,
		"duration_sec":    durSec,
		"srt":             proj.Timeline.SRT,
	}, nil
}

// ExportProjectMP4HTTP POST /admin/api/v1/drama/projects/:id/export-mp4
func (h *DramaHandler) ExportProjectMP4HTTP(c *gin.Context) {
	pid := strings.TrimSpace(c.Param("id"))
	var req struct {
		RenderIfMissing *bool `json:"render_if_missing"`
	}
	if c.Request.ContentLength > 0 {
		_ = c.ShouldBindJSON(&req)
	}
	renderIfMissing := true
	if req.RenderIfMissing != nil {
		renderIfMissing = *req.RenderIfMissing
	}
	res, err := h.ExportProjectMP4(c.Request.Context(), pid, renderIfMissing)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "drama project not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}
