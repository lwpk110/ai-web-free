package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/promptplaza"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/storage"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	maxAssetUploadBytes = 50 << 20 // 50 MB
	maxAssetFetchBytes  = 40 << 20 // 40 MB
)

// AssetTextAIExecutor 抽象文本解析 LLM 执行器（返回模型输出、实际模型名与错误）。
type AssetTextAIExecutor func(ctx context.Context, model, systemPrompt, userPrompt string) (output string, usedModel string, err error)

// AssetVisionAIExecutor 抽象多模态视觉推理执行器（返回模型输出、思考过程、实际供应商、实际模型名与错误）。
type AssetVisionAIExecutor func(ctx context.Context, model, systemPrompt, userPrompt string, imgBytes []byte, mimeType, filename string) (output string, reasoning string, usedProvider string, usedModel string, err error)

// AssetBrowserFetchFunc 抽象动态网页浏览器渲染抓取函数（用于测试注入或本机 Chrome SPA 兜底）。
type AssetBrowserFetchFunc func(ctx context.Context, targetURL string) (renderedHTML string, pageTitle string, finalURL string, imageURLs []string, err error)

// AssetVaultHandler 提供统一用户收藏与创意资产库（#/assets）API，
// 支持提示词、图像、视频、音频/音色、角色设定、文本与通用文件持久化、复合资产画廊、AI 智能解析/反推与内存兜底。
type AssetVaultHandler struct {
	db            *gorm.DB
	storageEngine storage.StorageEngine
	promptPlaza   *promptplaza.Manager
	videoHandler  *VideoHandler
	audioHandler  *AudioHandler

	runtime     *GatewayRuntime
	accountPool *accounts.Pool
	cfg         *config.Config
	registry    *provider.Registry

	mu             sync.RWMutex
	memCollections map[string]db.AssetCollection
	memAssets      map[string]db.UserAsset

	fetchClient       *http.Client
	allowPrivateFetch bool
	textAIExec        AssetTextAIExecutor
	visionAIExec      AssetVisionAIExecutor
	browserFetchFn    AssetBrowserFetchFunc
}

// NewAssetVaultHandler 构建统一用户收藏与创意资产库控制器。
func NewAssetVaultHandler(
	database *gorm.DB,
	engine storage.StorageEngine,
	plaza *promptplaza.Manager,
	videoH *VideoHandler,
	audioH *AudioHandler,
) *AssetVaultHandler {
	return &AssetVaultHandler{
		db:             database,
		storageEngine:  engine,
		promptPlaza:    plaza,
		videoHandler:   videoH,
		audioHandler:   audioH,
		memCollections: make(map[string]db.AssetCollection),
		memAssets:      make(map[string]db.UserAsset),
	}
}

// SetGatewayDeps 注入网关运行时、账号池、配置与插件注册表，供 AI 解析/模型探测与视觉反推复用。
func (h *AssetVaultHandler) SetGatewayDeps(rt *GatewayRuntime, pool *accounts.Pool, cfg *config.Config, registry *provider.Registry) {
	h.runtime = rt
	h.accountPool = pool
	h.cfg = cfg
	h.registry = registry
}

// SetFetchOptions 覆盖 URL 抓取 HTTP 客户端与私有网络校验策略（供单元测试注入 mock 服务）。
func (h *AssetVaultHandler) SetFetchOptions(client *http.Client, allowPrivate bool) {
	h.fetchClient = client
	h.allowPrivateFetch = allowPrivate
}

// SetAIExecutors 覆盖文本与多模态视觉 AI 执行器（供单元测试注入 mock 模型响应）。
func (h *AssetVaultHandler) SetAIExecutors(textFn AssetTextAIExecutor, visionFn AssetVisionAIExecutor) {
	h.textAIExec = textFn
	h.visionAIExec = visionFn
}

// SetBrowserFetchFunc 覆盖动态 SPA 浏览器渲染抓取函数（供单元测试注入 mock 渲染结果）。
func (h *AssetVaultHandler) SetBrowserFetchFunc(fn AssetBrowserFetchFunc) {
	h.browserFetchFn = fn
}

// ─── 合集 CRUD ────────────────────────────────────────────────────────────────

type assetCollectionRequest struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Color       string `json:"color"`
	Icon        string `json:"icon"`
	SortOrder   *int   `json:"sort_order"`
}

type assetCollectionWithCount struct {
	db.AssetCollection
	AssetCount int64 `json:"asset_count"`
}

func (h *AssetVaultHandler) listCollectionsInternal() ([]assetCollectionWithCount, error) {
	if h.db == nil {
		h.mu.RLock()
		defer h.mu.RUnlock()
		counts := make(map[string]int64)
		for _, a := range h.memAssets {
			if a.CollectionID != "" {
				counts[a.CollectionID]++
			}
		}
		out := make([]assetCollectionWithCount, 0, len(h.memCollections))
		for _, col := range h.memCollections {
			out = append(out, assetCollectionWithCount{
				AssetCollection: col,
				AssetCount:      counts[col.ID],
			})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].SortOrder != out[j].SortOrder {
				return out[i].SortOrder < out[j].SortOrder
			}
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		})
		return out, nil
	}

	var cols []db.AssetCollection
	if err := h.db.Order("sort_order asc, created_at asc").Find(&cols).Error; err != nil {
		return nil, err
	}
	type countRow struct {
		CollectionID string
		Cnt          int64
	}
	var rows []countRow
	_ = h.db.Model(&db.UserAsset{}).
		Select("collection_id, COUNT(*) as cnt").
		Where("collection_id <> ''").
		Group("collection_id").
		Scan(&rows).Error
	counts := make(map[string]int64, len(rows))
	for _, r := range rows {
		counts[r.CollectionID] = r.Cnt
	}
	out := make([]assetCollectionWithCount, 0, len(cols))
	for _, col := range cols {
		out = append(out, assetCollectionWithCount{
			AssetCollection: col,
			AssetCount:      counts[col.ID],
		})
	}
	return out, nil
}

// ListCollections GET /admin/api/v1/asset-collections
func (h *AssetVaultHandler) ListCollections(c *gin.Context) {
	cols, err := h.listCollectionsInternal()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"collections": cols})
}

// CreateCollection POST /admin/api/v1/asset-collections
func (h *AssetVaultHandler) CreateCollection(c *gin.Context) {
	var req assetCollectionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "collection name is required"})
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = "col-" + uuid.NewString()[:8]
	}
	now := time.Now().UTC()
	col := db.AssetCollection{
		ID:          id,
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		Color:       firstNonEmptyString(strings.TrimSpace(req.Color), "zinc"),
		Icon:        firstNonEmptyString(strings.TrimSpace(req.Icon), "folder"),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if req.SortOrder != nil {
		col.SortOrder = *req.SortOrder
	}

	if h.db == nil {
		h.mu.Lock()
		h.memCollections[col.ID] = col
		h.mu.Unlock()
		c.JSON(http.StatusCreated, col)
		return
	}
	if err := h.db.Create(&col).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, col)
}

// UpdateCollection PUT /admin/api/v1/asset-collections/:id
func (h *AssetVaultHandler) UpdateCollection(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id is required"})
		return
	}
	var req assetCollectionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}

	if h.db == nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		col, ok := h.memCollections[id]
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "collection not found"})
			return
		}
		if strings.TrimSpace(req.Name) != "" {
			col.Name = strings.TrimSpace(req.Name)
		}
		if req.Description != "" {
			col.Description = strings.TrimSpace(req.Description)
		}
		if strings.TrimSpace(req.Color) != "" {
			col.Color = strings.TrimSpace(req.Color)
		}
		if strings.TrimSpace(req.Icon) != "" {
			col.Icon = strings.TrimSpace(req.Icon)
		}
		if req.SortOrder != nil {
			col.SortOrder = *req.SortOrder
		}
		col.UpdatedAt = time.Now().UTC()
		h.memCollections[id] = col
		c.JSON(http.StatusOK, col)
		return
	}

	var col db.AssetCollection
	if err := h.db.First(&col, "id = ?", id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "collection not found"})
		return
	}
	if strings.TrimSpace(req.Name) != "" {
		col.Name = strings.TrimSpace(req.Name)
	}
	if req.Description != "" {
		col.Description = strings.TrimSpace(req.Description)
	}
	if strings.TrimSpace(req.Color) != "" {
		col.Color = strings.TrimSpace(req.Color)
	}
	if strings.TrimSpace(req.Icon) != "" {
		col.Icon = strings.TrimSpace(req.Icon)
	}
	if req.SortOrder != nil {
		col.SortOrder = *req.SortOrder
	}
	col.UpdatedAt = time.Now().UTC()
	if err := h.db.Save(&col).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, col)
}

// DeleteCollection DELETE /admin/api/v1/asset-collections/:id
func (h *AssetVaultHandler) DeleteCollection(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id is required"})
		return
	}
	if h.db == nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.memCollections[id]; !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "collection not found"})
			return
		}
		delete(h.memCollections, id)
		for k, a := range h.memAssets {
			if a.CollectionID == id {
				a.CollectionID = ""
				a.UpdatedAt = time.Now().UTC()
				h.memAssets[k] = a
			}
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "id": id})
		return
	}

	var col db.AssetCollection
	if err := h.db.First(&col, "id = ?", id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "collection not found"})
		return
	}
	err := h.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&db.UserAsset{}).Where("collection_id = ?", id).Updates(map[string]interface{}{
			"collection_id": "",
			"updated_at":    time.Now().UTC(),
		}).Error; err != nil {
			return err
		}
		return tx.Delete(&col).Error
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "id": id})
}

// ─── 资产 CRUD、上传、URL 抓取与内容服务 ────────────────────────────────────

type AssetAttachmentSummary struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	SubType  string `json:"sub_type,omitempty"`
	Title    string `json:"title"`
	URL      string `json:"url,omitempty"`
	ThumbURL string `json:"thumb_url,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	FileSize int64  `json:"file_size,omitempty"`
	IsCover  bool   `json:"is_cover,omitempty"`
}

type AssetParentSummary struct {
	ID             string `json:"id"`
	Type           string `json:"type"`
	SubType        string `json:"sub_type,omitempty"`
	Title          string `json:"title"`
	Content        string `json:"content,omitempty"`
	ContentZH      string `json:"content_zh,omitempty"`
	NegativePrompt string `json:"negative_prompt,omitempty"`
	VariablesJSON  string `json:"variables_json,omitempty"`
	MetaJSON       string `json:"meta_json,omitempty"`
	CoverURL       string `json:"cover_url,omitempty"`
}

type UserAssetResponse struct {
	db.UserAsset
	AttachmentCount int                      `json:"attachment_count,omitempty"`
	Attachments     []AssetAttachmentSummary `json:"attachments,omitempty"`
	ParentAsset     *AssetParentSummary      `json:"parent_asset,omitempty"`
}

type createAssetRequest struct {
	ID             string   `json:"id"`
	Type           string   `json:"type"`
	SubType        string   `json:"sub_type"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Content        string   `json:"content"`
	ContentZH      string   `json:"content_zh"`
	NegativePrompt string   `json:"negative_prompt"`
	VariablesJSON  string   `json:"variables_json"`
	MetaJSON       string   `json:"meta_json"`
	CollectionID   string   `json:"collection_id"`
	ParentAssetID  string   `json:"parent_asset_id"`
	GroupID        string   `json:"group_id"`
	CoverURL       string   `json:"cover_url"`
	Tags           []string `json:"tags"`
	IsPinned       bool     `json:"is_pinned"`
	IsFavorite     *bool    `json:"is_favorite"`
	Source         string   `json:"source"`
	SourceRefID    string   `json:"source_ref_id"`
	SourceURL      string   `json:"source_url"`
	URL            string   `json:"url"`
	B64JSON        string   `json:"b64_json"`
	MimeType       string   `json:"mime_type"`
}

type updateAssetRequest struct {
	Type           *string   `json:"type"`
	SubType        *string   `json:"sub_type"`
	Title          *string   `json:"title"`
	Description    *string   `json:"description"`
	Content        *string   `json:"content"`
	ContentZH      *string   `json:"content_zh"`
	NegativePrompt *string   `json:"negative_prompt"`
	VariablesJSON  *string   `json:"variables_json"`
	MetaJSON       *string   `json:"meta_json"`
	CollectionID   *string   `json:"collection_id"`
	ParentAssetID  *string   `json:"parent_asset_id"`
	GroupID        *string   `json:"group_id"`
	CoverURL       *string   `json:"cover_url"`
	Tags           *[]string `json:"tags"`
	IsPinned       *bool     `json:"is_pinned"`
	IsFavorite     *bool     `json:"is_favorite"`
}

func normalizeAssetType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "prompt", "prompts":
		return "prompt"
	case "image", "images", "img":
		return "image"
	case "video", "videos":
		return "video"
	case "audio", "audios", "voice", "sound":
		return "audio"
	case "character", "characters", "role", "persona":
		return "character"
	case "scene", "scenes", "location", "env", "environment":
		return "scene"
	case "prop", "props", "item", "object":
		return "prop"
	case "text", "texts", "script", "note":
		return "text"
	case "file", "files", "document", "doc":
		return "file"
	default:
		return "prompt"
	}
}

func assetTypeToStorageCategory(assetType string) string {
	switch normalizeAssetType(assetType) {
	case "image":
		return "images"
	case "video":
		return "videos"
	case "audio":
		return "audio"
	default:
		return "files"
	}
}

func inferAssetTypeFromMime(mimeType, filename string) string {
	lowerMime := strings.ToLower(strings.TrimSpace(mimeType))
	lowerExt := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	switch {
	case strings.HasPrefix(lowerMime, "image/") || lowerExt == ".png" || lowerExt == ".jpg" || lowerExt == ".jpeg" || lowerExt == ".webp" || lowerExt == ".gif":
		return "image"
	case strings.HasPrefix(lowerMime, "video/") || lowerExt == ".mp4" || lowerExt == ".webm" || lowerExt == ".mov":
		return "video"
	case strings.HasPrefix(lowerMime, "audio/") || lowerExt == ".mp3" || lowerExt == ".wav" || lowerExt == ".ogg" || lowerExt == ".m4a" || lowerExt == ".flac":
		return "audio"
	case strings.HasPrefix(lowerMime, "text/") || lowerExt == ".txt" || lowerExt == ".md" || lowerExt == ".csv":
		return "text"
	default:
		return "file"
	}
}

func computeAssetContentHash(assetType, subType, content, contentZH, negativePrompt, variablesJSON, rawURL string, binaryData []byte) string {
	h := sha256.New()
	if len(binaryData) > 0 {
		_, _ = h.Write([]byte("bin:" + normalizeAssetType(assetType) + "\n"))
		_, _ = h.Write(binaryData)
		return hex.EncodeToString(h.Sum(nil))
	}
	_, _ = h.Write([]byte("txt:" + normalizeAssetType(assetType) + "\n"))
	_, _ = h.Write([]byte(strings.TrimSpace(subType) + "\n"))
	_, _ = h.Write([]byte(strings.TrimSpace(content) + "\n"))
	if strings.TrimSpace(contentZH) != "" {
		_, _ = h.Write([]byte("zh:" + strings.TrimSpace(contentZH) + "\n"))
	}
	_, _ = h.Write([]byte(strings.TrimSpace(negativePrompt) + "\n"))
	_, _ = h.Write([]byte(strings.TrimSpace(variablesJSON) + "\n"))
	_, _ = h.Write([]byte(strings.TrimSpace(rawURL)))
	return hex.EncodeToString(h.Sum(nil))
}

func buildThumbURL(assetType, assetURL string) string {
	if assetType == "image" && strings.HasPrefix(assetURL, "/storage/images/") && !strings.Contains(assetURL, "?") {
		return assetURL + "?w=480"
	}
	return ""
}

func decodeBase64OrDataURL(b64JSON, rawURL, hintMime string) ([]byte, string) {
	mimeType := strings.TrimSpace(hintMime)
	if strings.TrimSpace(b64JSON) != "" {
		clean := strings.TrimSpace(b64JSON)
		if strings.HasPrefix(clean, "data:") {
			rawURL = clean
		} else {
			if idx := strings.Index(clean, ","); idx != -1 && strings.Contains(clean[:idx], "base64") {
				clean = clean[idx+1:]
			}
			if decoded, err := base64.StdEncoding.DecodeString(clean); err == nil && len(decoded) > 0 {
				if mimeType == "" {
					mimeType = http.DetectContentType(decoded)
				}
				return decoded, mimeType
			}
		}
	}
	if strings.HasPrefix(rawURL, "data:") {
		if comma := strings.Index(rawURL, ","); comma != -1 {
			header := rawURL[:comma]
			if mimeType == "" {
				semi := strings.Index(header, ";")
				if semi > 5 {
					mimeType = strings.TrimSpace(header[5:semi])
				}
			}
			if decoded, err := base64.StdEncoding.DecodeString(rawURL[comma+1:]); err == nil && len(decoded) > 0 {
				if mimeType == "" {
					mimeType = http.DetectContentType(decoded)
				}
				return decoded, mimeType
			}
		}
	}
	return nil, mimeType
}

func (h *AssetVaultHandler) findByContentHash(hash string) (*db.UserAsset, bool) {
	if strings.TrimSpace(hash) == "" {
		return nil, false
	}
	if h.db == nil {
		h.mu.RLock()
		defer h.mu.RUnlock()
		for _, a := range h.memAssets {
			if a.ContentHash == hash {
				cp := a
				return &cp, true
			}
		}
		return nil, false
	}
	var existing db.UserAsset
	if err := h.db.Omit("blob_data").Where("content_hash = ?", hash).First(&existing).Error; err == nil {
		return &existing, true
	}
	return nil, false
}

func (h *AssetVaultHandler) findBySourceRef(source, sourceRefID string) (*db.UserAsset, bool) {
	if strings.TrimSpace(sourceRefID) == "" {
		return nil, false
	}
	if h.db == nil {
		h.mu.RLock()
		defer h.mu.RUnlock()
		for _, a := range h.memAssets {
			if a.SourceRefID == sourceRefID && (source == "" || a.Source == source) {
				cp := a
				return &cp, true
			}
		}
		return nil, false
	}
	var existing db.UserAsset
	q := h.db.Omit("blob_data").Where("source_ref_id = ?", sourceRefID)
	if source != "" {
		q = q.Where("source = ?", source)
	}
	if err := q.First(&existing).Error; err == nil {
		return &existing, true
	}
	return nil, false
}

func (h *AssetVaultHandler) persistBinaryForAsset(ctx context.Context, assetID, assetType, mimeType string, binaryData []byte) (url string, filePath string, storageType string) {
	if len(binaryData) == 0 {
		return "", "", "inline"
	}
	cat := assetTypeToStorageCategory(assetType)
	if h.storageEngine != nil {
		if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
			if u, p, err := mse.SaveInCategory(ctx, cat, assetID, binaryData, mimeType); err == nil {
				st := h.storageEngine.Type()
				// 视频走 /v1/assets/:id/content 兼容任意格式（webm/mov/mp4）及纯内存存储引擎
				if cat == "videos" && (st == "memory" || !strings.HasSuffix(strings.ToLower(p), ".mp4")) {
					u = "/v1/assets/" + assetID + "/content"
				}
				return u, p, st
			}
		}
		if cat == "images" {
			if u, p, err := h.storageEngine.Save(ctx, assetID, binaryData, mimeType); err == nil {
				return u, p, h.storageEngine.Type()
			}
		}
	}
	return "/v1/assets/" + assetID + "/content", "", "blob"
}

func (h *AssetVaultHandler) saveAssetRecord(ctx context.Context, asset db.UserAsset, binaryData []byte, mergeIfDup bool) (*db.UserAsset, bool, error) {
	asset.Type = normalizeAssetType(asset.Type)
	asset.Title = strings.TrimSpace(asset.Title)
	if asset.Title == "" {
		asset.Title = "未命名资产"
	}
	asset.Tags = normalizeGalleryTags(asset.Tags)
	if asset.Source == "" {
		asset.Source = "manual"
	}

	// 若 URL 指向本机 /storage/... 且未显式携带二进制，尝试回读以计算准确 SHA-256
	if len(binaryData) == 0 && strings.HasPrefix(asset.URL, "/storage/") {
		if data, mt, _, ok := LoadLocalImageAsset(asset.URL, h.storageEngine, h.db); ok && len(data) > 0 {
			binaryData = data
			if asset.MimeType == "" {
				asset.MimeType = mt
			}
			if asset.FileSize == 0 {
				asset.FileSize = int64(len(data))
			}
		}
	}

	if asset.ContentHash == "" {
		asset.ContentHash = computeAssetContentHash(
			asset.Type,
			asset.SubType,
			asset.Content,
			asset.ContentZH,
			asset.NegativePrompt,
			asset.VariablesJSON,
			asset.URL,
			binaryData,
		)
	}

	if existing, dup := h.findByContentHash(asset.ContentHash); dup {
		if mergeIfDup {
			changed := false
			if asset.IsFavorite && !existing.IsFavorite {
				existing.IsFavorite = true
				changed = true
			}
			if asset.IsPinned && !existing.IsPinned {
				existing.IsPinned = true
				changed = true
			}
			if asset.CollectionID != "" && existing.CollectionID == "" {
				existing.CollectionID = asset.CollectionID
				changed = true
			}
			if asset.ParentAssetID != "" && existing.ParentAssetID == "" {
				existing.ParentAssetID = asset.ParentAssetID
				changed = true
			}
			if asset.GroupID != "" && existing.GroupID == "" {
				existing.GroupID = asset.GroupID
				changed = true
			}
			if asset.CoverURL != "" && existing.CoverURL == "" {
				existing.CoverURL = asset.CoverURL
				changed = true
			}
			if asset.ContentZH != "" && existing.ContentZH == "" {
				existing.ContentZH = asset.ContentZH
				changed = true
			}
			if len(asset.Tags) > 0 {
				mergedTags := normalizeGalleryTags(append(append([]string(nil), existing.Tags...), asset.Tags...))
				if len(mergedTags) != len(existing.Tags) {
					existing.Tags = mergedTags
					changed = true
				}
			}
			if changed {
				existing.UpdatedAt = time.Now().UTC()
				if h.db == nil {
					h.mu.Lock()
					if cur, ok := h.memAssets[existing.ID]; ok {
						cur.IsFavorite = existing.IsFavorite
						cur.IsPinned = existing.IsPinned
						cur.CollectionID = existing.CollectionID
						cur.ParentAssetID = existing.ParentAssetID
						cur.GroupID = existing.GroupID
						cur.CoverURL = existing.CoverURL
						cur.ContentZH = existing.ContentZH
						cur.Tags = existing.Tags
						cur.UpdatedAt = existing.UpdatedAt
						h.memAssets[existing.ID] = cur
					}
					h.mu.Unlock()
				} else {
					_ = h.db.Model(&db.UserAsset{}).Where("id = ?", existing.ID).Updates(map[string]interface{}{
						"is_favorite":     existing.IsFavorite,
						"is_pinned":       existing.IsPinned,
						"collection_id":   existing.CollectionID,
						"parent_asset_id": existing.ParentAssetID,
						"group_id":        existing.GroupID,
						"cover_url":       existing.CoverURL,
						"content_zh":      existing.ContentZH,
						"tags":            existing.Tags,
						"updated_at":      existing.UpdatedAt,
					}).Error
				}
			}
		}
		return existing, true, nil
	}

	if strings.TrimSpace(asset.ID) == "" {
		asset.ID = "asset-" + uuid.NewString()[:12]
	}
	now := time.Now().UTC()
	if asset.CreatedAt.IsZero() {
		asset.CreatedAt = now
	}
	asset.UpdatedAt = now

	if len(binaryData) > 0 {
		if asset.MimeType == "" {
			asset.MimeType = http.DetectContentType(binaryData)
		}
		asset.FileSize = int64(len(binaryData))
		if asset.FilePath == "" || !strings.HasPrefix(asset.URL, "/storage/") {
			savedURL, savedPath, st := h.persistBinaryForAsset(ctx, asset.ID, asset.Type, asset.MimeType, binaryData)
			asset.URL = savedURL
			asset.FilePath = savedPath
			asset.StorageType = st
			if st == "blob" || st == "memory" {
				asset.BlobData = append([]byte(nil), binaryData...)
			}
		} else if asset.StorageType == "" {
			if h.storageEngine != nil {
				asset.StorageType = h.storageEngine.Type()
			} else {
				asset.StorageType = "local"
			}
		}
	} else if asset.URL != "" {
		if asset.StorageType == "" {
			if strings.HasPrefix(asset.URL, "/storage/") {
				asset.StorageType = "local"
			} else {
				asset.StorageType = "remote"
			}
		}
	} else if asset.StorageType == "" {
		asset.StorageType = "inline"
	}

	if asset.ThumbURL == "" {
		asset.ThumbURL = buildThumbURL(asset.Type, asset.URL)
	}

	if h.db == nil {
		h.mu.Lock()
		h.memAssets[asset.ID] = asset
		h.mu.Unlock()
		cp := asset
		cp.BlobData = nil
		return &cp, false, nil
	}

	if err := h.db.Create(&asset).Error; err != nil {
		return nil, false, err
	}
	asset.BlobData = nil
	return &asset, false, nil
}

func (h *AssetVaultHandler) enrichAssetResponses(items []db.UserAsset) []UserAssetResponse {
	out := make([]UserAssetResponse, len(items))
	if len(items) == 0 {
		return out
	}

	itemIDs := make([]string, 0, len(items))
	parentIDSet := make(map[string]bool)
	parentIDs := make([]string, 0)
	for _, a := range items {
		itemIDs = append(itemIDs, a.ID)
		if a.ParentAssetID != "" && !parentIDSet[a.ParentAssetID] {
			parentIDSet[a.ParentAssetID] = true
			parentIDs = append(parentIDs, a.ParentAssetID)
		}
	}

	childrenByParent := make(map[string][]db.UserAsset)
	parentByID := make(map[string]db.UserAsset)

	if h.db == nil {
		h.mu.RLock()
		itemIDSet := make(map[string]bool, len(itemIDs))
		for _, id := range itemIDs {
			itemIDSet[id] = true
		}
		for _, candidate := range h.memAssets {
			candidate.BlobData = nil
			if candidate.ParentAssetID != "" && itemIDSet[candidate.ParentAssetID] {
				childrenByParent[candidate.ParentAssetID] = append(childrenByParent[candidate.ParentAssetID], candidate)
			}
			if parentIDSet[candidate.ID] {
				parentByID[candidate.ID] = candidate
			}
		}
		h.mu.RUnlock()
	} else {
		var children []db.UserAsset
		if err := h.db.Omit("blob_data").Where("parent_asset_id IN ?", itemIDs).Order("created_at asc").Find(&children).Error; err == nil {
			for _, ch := range children {
				childrenByParent[ch.ParentAssetID] = append(childrenByParent[ch.ParentAssetID], ch)
			}
		}
		if len(parentIDs) > 0 {
			var parents []db.UserAsset
			if err := h.db.Omit("blob_data").Where("id IN ?", parentIDs).Find(&parents).Error; err == nil {
				for _, p := range parents {
					parentByID[p.ID] = p
				}
			}
		}
	}

	for i, item := range items {
		item.BlobData = nil
		resp := UserAssetResponse{UserAsset: item}
		children := childrenByParent[item.ID]
		if len(children) > 0 {
			sort.SliceStable(children, func(a, b int) bool {
				return children[a].CreatedAt.Before(children[b].CreatedAt)
			})
			coverMatch := strings.TrimSpace(item.CoverURL)
			atts := make([]AssetAttachmentSummary, 0, len(children))
			for _, ch := range children {
				isCover := coverMatch != "" && (ch.URL == coverMatch || ch.ThumbURL == coverMatch)
				atts = append(atts, AssetAttachmentSummary{
					ID:       ch.ID,
					Type:     ch.Type,
					SubType:  ch.SubType,
					Title:    ch.Title,
					URL:      ch.URL,
					ThumbURL: ch.ThumbURL,
					MimeType: ch.MimeType,
					FileSize: ch.FileSize,
					IsCover:  isCover,
				})
			}
			// 若未显式设置封面且存在附件图，自动用首张附件作为响应封面
			if resp.CoverURL == "" {
				resp.CoverURL = firstNonEmptyString(atts[0].ThumbURL, atts[0].URL)
				atts[0].IsCover = true
			}
			resp.Attachments = atts
			resp.AttachmentCount = len(atts)
		}
		if item.ParentAssetID != "" {
			if p, ok := parentByID[item.ParentAssetID]; ok {
				resp.ParentAsset = &AssetParentSummary{
					ID:             p.ID,
					Type:           p.Type,
					SubType:        p.SubType,
					Title:          p.Title,
					Content:        p.Content,
					ContentZH:      p.ContentZH,
					NegativePrompt: p.NegativePrompt,
					VariablesJSON:  p.VariablesJSON,
					MetaJSON:       p.MetaJSON,
					CoverURL:       p.CoverURL,
				}
			}
		}
		out[i] = resp
	}
	return out
}

func (h *AssetVaultHandler) enrichSingleAsset(item db.UserAsset) UserAssetResponse {
	res := h.enrichAssetResponses([]db.UserAsset{item})
	if len(res) > 0 {
		return res[0]
	}
	return UserAssetResponse{UserAsset: item}
}

// ListAssets GET /admin/api/v1/assets & GET /v1/assets
func (h *AssetVaultHandler) ListAssets(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "60"))
	if pageSize < 1 || pageSize > 200 {
		pageSize = 60
	}

	assetType := strings.TrimSpace(c.Query("type"))
	subType := strings.TrimSpace(c.Query("sub_type"))
	collectionID := strings.TrimSpace(c.Query("collection_id"))
	parentAssetID := strings.TrimSpace(c.Query("parent_asset_id"))
	groupID := strings.TrimSpace(c.Query("group_id"))
	source := strings.TrimSpace(c.Query("source"))
	tag := strings.ToLower(strings.TrimSpace(c.Query("tag")))
	pinnedOnly := strings.EqualFold(strings.TrimSpace(c.Query("pinned")), "true")
	favoriteOnly := strings.EqualFold(strings.TrimSpace(c.Query("favorite")), "true")
	q := strings.ToLower(strings.TrimSpace(c.Query("q")))

	collections, _ := h.listCollectionsInternal()

	if h.db == nil {
		h.mu.RLock()
		all := make([]db.UserAsset, 0, len(h.memAssets))
		for _, a := range h.memAssets {
			a.BlobData = nil
			all = append(all, a)
		}
		h.mu.RUnlock()

		typeCounts := map[string]int64{"all": int64(len(all))}
		filtered := make([]db.UserAsset, 0, len(all))
		for _, a := range all {
			typeCounts[a.Type]++
			if assetType != "" && assetType != "all" && a.Type != normalizeAssetType(assetType) {
				continue
			}
			if subType != "" && subType != "all" && a.SubType != subType {
				continue
			}
			if collectionID == "__none__" {
				if a.CollectionID != "" {
					continue
				}
			} else if collectionID != "" && collectionID != "all" && a.CollectionID != collectionID {
				continue
			}
			if parentAssetID != "" && a.ParentAssetID != parentAssetID {
				continue
			}
			if groupID != "" && a.GroupID != groupID {
				continue
			}
			if source != "" && source != "all" && a.Source != source {
				continue
			}
			if pinnedOnly && !a.IsPinned {
				continue
			}
			if favoriteOnly && !a.IsFavorite {
				continue
			}
			if tag != "" {
				matchedTag := false
				for _, tg := range a.Tags {
					if strings.ToLower(tg) == tag {
						matchedTag = true
						break
					}
				}
				if !matchedTag {
					continue
				}
			}
			if q != "" {
				haystack := strings.ToLower(a.Title + " " + a.Description + " " + a.Content + " " + a.ContentZH + " " + a.NegativePrompt + " " + strings.Join(a.Tags, " "))
				if !strings.Contains(haystack, q) {
					continue
				}
			}
			filtered = append(filtered, a)
		}
		sort.Slice(filtered, func(i, j int) bool {
			if filtered[i].IsPinned != filtered[j].IsPinned {
				return filtered[i].IsPinned
			}
			return filtered[i].UpdatedAt.After(filtered[j].UpdatedAt)
		})
		total := int64(len(filtered))
		start := (page - 1) * pageSize
		if start > len(filtered) {
			start = len(filtered)
		}
		end := start + pageSize
		if end > len(filtered) {
			end = len(filtered)
		}
		c.JSON(http.StatusOK, gin.H{
			"items":       h.enrichAssetResponses(filtered[start:end]),
			"total":       total,
			"page":        page,
			"page_size":   pageSize,
			"type_counts": typeCounts,
			"collections": collections,
		})
		return
	}

	// 计算全局类型计数
	typeCounts := map[string]int64{"all": 0}
	type typeRow struct {
		Type string
		Cnt  int64
	}
	var tRows []typeRow
	_ = h.db.Model(&db.UserAsset{}).Select("type, COUNT(*) as cnt").Group("type").Scan(&tRows).Error
	for _, r := range tRows {
		typeCounts[r.Type] = r.Cnt
		typeCounts["all"] += r.Cnt
	}

	query := h.db.Model(&db.UserAsset{})
	if assetType != "" && assetType != "all" {
		query = query.Where("type = ?", normalizeAssetType(assetType))
	}
	if subType != "" && subType != "all" {
		query = query.Where("sub_type = ?", subType)
	}
	if collectionID == "__none__" {
		query = query.Where("collection_id = '' OR collection_id IS NULL")
	} else if collectionID != "" && collectionID != "all" {
		query = query.Where("collection_id = ?", collectionID)
	}
	if parentAssetID != "" {
		query = query.Where("parent_asset_id = ?", parentAssetID)
	}
	if groupID != "" {
		query = query.Where("group_id = ?", groupID)
	}
	if source != "" && source != "all" {
		query = query.Where("source = ?", source)
	}
	if pinnedOnly {
		query = query.Where("is_pinned = ?", true)
	}
	if favoriteOnly {
		query = query.Where("is_favorite = ?", true)
	}
	if tag != "" {
		query = query.Where("LOWER(tags) LIKE ?", "%"+tag+"%")
	}
	if q != "" {
		pat := "%" + q + "%"
		query = query.Where("(LOWER(title) LIKE ? OR LOWER(description) LIKE ? OR LOWER(content) LIKE ? OR LOWER(content_zh) LIKE ? OR LOWER(negative_prompt) LIKE ? OR LOWER(tags) LIKE ?)", pat, pat, pat, pat, pat, pat)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var items []db.UserAsset
	offset := (page - 1) * pageSize
	if err := query.Omit("blob_data").Order("is_pinned desc, updated_at desc").Offset(offset).Limit(pageSize).Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"items":       h.enrichAssetResponses(items),
		"total":       total,
		"page":        page,
		"page_size":   pageSize,
		"type_counts": typeCounts,
		"collections": collections,
	})
}

// GetAsset GET /admin/api/v1/assets/:id & GET /v1/assets/:id
func (h *AssetVaultHandler) GetAsset(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id is required"})
		return
	}
	if h.db == nil {
		h.mu.RLock()
		a, ok := h.memAssets[id]
		h.mu.RUnlock()
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "asset not found"})
			return
		}
		c.JSON(http.StatusOK, h.enrichSingleAsset(a))
		return
	}
	var asset db.UserAsset
	if err := h.db.Omit("blob_data").First(&asset, "id = ?", id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "asset not found"})
		return
	}
	c.JSON(http.StatusOK, h.enrichSingleAsset(asset))
}

// CreateAsset POST /admin/api/v1/assets & POST /v1/assets
func (h *AssetVaultHandler) CreateAsset(c *gin.Context) {
	var req createAssetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}
	assetType := normalizeAssetType(req.Type)
	binaryData, mimeType := decodeBase64OrDataURL(req.B64JSON, req.URL, req.MimeType)
	rawURL := strings.TrimSpace(req.URL)
	if strings.HasPrefix(rawURL, "data:") {
		rawURL = ""
	}
	if assetType != "prompt" && assetType != "text" && assetType != "character" && assetType != "scene" && assetType != "prop" && len(binaryData) == 0 && rawURL == "" && strings.TrimSpace(req.Content) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "media asset requires url, b64_json or content"})
		return
	}
	if (assetType == "prompt" || assetType == "text") && strings.TrimSpace(req.Content) == "" && strings.TrimSpace(req.Title) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "content or title is required"})
		return
	}

	isFav := true
	if req.IsFavorite != nil {
		isFav = *req.IsFavorite
	}

	asset := db.UserAsset{
		ID:             strings.TrimSpace(req.ID),
		Type:           assetType,
		SubType:        strings.TrimSpace(req.SubType),
		Title:          strings.TrimSpace(req.Title),
		Description:    strings.TrimSpace(req.Description),
		Content:        req.Content,
		ContentZH:      req.ContentZH,
		NegativePrompt: req.NegativePrompt,
		VariablesJSON:  strings.TrimSpace(req.VariablesJSON),
		MetaJSON:       strings.TrimSpace(req.MetaJSON),
		CollectionID:   strings.TrimSpace(req.CollectionID),
		ParentAssetID:  strings.TrimSpace(req.ParentAssetID),
		GroupID:        strings.TrimSpace(req.GroupID),
		CoverURL:       strings.TrimSpace(req.CoverURL),
		Tags:           req.Tags,
		IsPinned:       req.IsPinned,
		IsFavorite:     isFav,
		Source:         firstNonEmptyString(strings.TrimSpace(req.Source), "manual"),
		SourceRefID:    strings.TrimSpace(req.SourceRefID),
		SourceURL:      strings.TrimSpace(req.SourceURL),
		URL:            rawURL,
		MimeType:       mimeType,
	}

	saved, dup, err := h.saveAssetRecord(c.Request.Context(), asset, binaryData, true)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	status := http.StatusCreated
	if dup {
		status = http.StatusOK
	}
	c.JSON(status, gin.H{
		"asset":        h.enrichSingleAsset(*saved),
		"deduplicated": dup,
	})
}

// UpdateAsset PUT /admin/api/v1/assets/:id & PUT /v1/assets/:id
func (h *AssetVaultHandler) UpdateAsset(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id is required"})
		return
	}
	var req updateAssetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}

	applyUpdates := func(a *db.UserAsset) {
		if req.Type != nil {
			a.Type = normalizeAssetType(*req.Type)
		}
		if req.SubType != nil {
			a.SubType = strings.TrimSpace(*req.SubType)
		}
		if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
			a.Title = strings.TrimSpace(*req.Title)
		}
		if req.Description != nil {
			a.Description = strings.TrimSpace(*req.Description)
		}
		if req.Content != nil {
			a.Content = *req.Content
		}
		if req.ContentZH != nil {
			a.ContentZH = *req.ContentZH
		}
		if req.NegativePrompt != nil {
			a.NegativePrompt = *req.NegativePrompt
		}
		if req.VariablesJSON != nil {
			a.VariablesJSON = strings.TrimSpace(*req.VariablesJSON)
		}
		if req.MetaJSON != nil {
			a.MetaJSON = strings.TrimSpace(*req.MetaJSON)
		}
		if req.CollectionID != nil {
			a.CollectionID = strings.TrimSpace(*req.CollectionID)
		}
		if req.ParentAssetID != nil {
			a.ParentAssetID = strings.TrimSpace(*req.ParentAssetID)
		}
		if req.GroupID != nil {
			a.GroupID = strings.TrimSpace(*req.GroupID)
		}
		if req.CoverURL != nil {
			a.CoverURL = strings.TrimSpace(*req.CoverURL)
		}
		if req.Tags != nil {
			a.Tags = normalizeGalleryTags(*req.Tags)
		}
		if req.IsPinned != nil {
			a.IsPinned = *req.IsPinned
		}
		if req.IsFavorite != nil {
			a.IsFavorite = *req.IsFavorite
		}
		a.UpdatedAt = time.Now().UTC()
	}

	if h.db == nil {
		h.mu.Lock()
		a, ok := h.memAssets[id]
		if !ok {
			h.mu.Unlock()
			c.JSON(http.StatusNotFound, gin.H{"error": "asset not found"})
			return
		}
		applyUpdates(&a)
		h.memAssets[id] = a
		h.mu.Unlock()
		c.JSON(http.StatusOK, h.enrichSingleAsset(a))
		return
	}

	var asset db.UserAsset
	if err := h.db.Omit("blob_data").First(&asset, "id = ?", id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "asset not found"})
		return
	}
	applyUpdates(&asset)
	if err := h.db.Model(&db.UserAsset{}).Where("id = ?", id).Updates(map[string]interface{}{
		"type":            asset.Type,
		"sub_type":        asset.SubType,
		"title":           asset.Title,
		"description":     asset.Description,
		"content":         asset.Content,
		"content_zh":      asset.ContentZH,
		"negative_prompt": asset.NegativePrompt,
		"variables_json":  asset.VariablesJSON,
		"meta_json":       asset.MetaJSON,
		"collection_id":   asset.CollectionID,
		"parent_asset_id": asset.ParentAssetID,
		"group_id":        asset.GroupID,
		"cover_url":       asset.CoverURL,
		"tags":            asset.Tags,
		"is_pinned":       asset.IsPinned,
		"is_favorite":     asset.IsFavorite,
		"updated_at":      asset.UpdatedAt,
	}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, h.enrichSingleAsset(asset))
}

// UseAsset POST /admin/api/v1/assets/:id/use — 递增引用次数
func (h *AssetVaultHandler) UseAsset(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id is required"})
		return
	}
	now := time.Now().UTC()
	if h.db == nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		a, ok := h.memAssets[id]
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "asset not found"})
			return
		}
		a.UseCount++
		a.LastUsedAt = &now
		h.memAssets[id] = a
		a.BlobData = nil
		c.JSON(http.StatusOK, a)
		return
	}
	var asset db.UserAsset
	if err := h.db.Omit("blob_data").First(&asset, "id = ?", id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "asset not found"})
		return
	}
	asset.UseCount++
	asset.LastUsedAt = &now
	_ = h.db.Model(&db.UserAsset{}).Where("id = ?", id).Updates(map[string]interface{}{
		"use_count":    asset.UseCount,
		"last_used_at": now,
	}).Error
	c.JSON(http.StatusOK, asset)
}

// DeleteAsset DELETE /admin/api/v1/assets/:id & DELETE /v1/assets/:id
// 支持 ?delete_children=true（默认 false，仅解除子资产的 parent_asset_id 关联而保留独立图像）。
func (h *AssetVaultHandler) DeleteAsset(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id is required"})
		return
	}
	deleteChildren := strings.EqualFold(strings.TrimSpace(c.Query("delete_children")), "true")
	if !deleteChildren && c.Request.ContentLength > 0 {
		var body struct {
			DeleteChildren bool `json:"delete_children"`
		}
		if err := c.ShouldBindJSON(&body); err == nil {
			deleteChildren = body.DeleteChildren
		}
	}

	var deletePaths []string
	var unlinkedCount int
	var deletedChildrenCount int

	if h.db == nil {
		h.mu.Lock()
		a, ok := h.memAssets[id]
		if ok {
			if a.FilePath != "" {
				deletePaths = append(deletePaths, a.FilePath)
			}
			delete(h.memAssets, id)
			for k, ch := range h.memAssets {
				if ch.ParentAssetID == id {
					if deleteChildren {
						if ch.FilePath != "" {
							deletePaths = append(deletePaths, ch.FilePath)
						}
						delete(h.memAssets, k)
						deletedChildrenCount++
					} else {
						ch.ParentAssetID = ""
						ch.UpdatedAt = time.Now().UTC()
						h.memAssets[k] = ch
						unlinkedCount++
					}
				}
			}
		}
		h.mu.Unlock()
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "asset not found"})
			return
		}
		if h.storageEngine != nil {
			for _, fp := range deletePaths {
				if fp != "" {
					_ = h.storageEngine.Delete(c.Request.Context(), fp)
				}
			}
		}
		c.JSON(http.StatusOK, gin.H{
			"success":          true,
			"id":               id,
			"unlinked_count":   unlinkedCount,
			"deleted_children": deletedChildrenCount,
		})
		return
	}

	var asset db.UserAsset
	if err := h.db.Omit("blob_data").First(&asset, "id = ?", id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "asset not found"})
		return
	}
	if asset.FilePath != "" {
		deletePaths = append(deletePaths, asset.FilePath)
	}

	var children []db.UserAsset
	_ = h.db.Omit("blob_data").Where("parent_asset_id = ?", id).Find(&children).Error

	err := h.db.Transaction(func(tx *gorm.DB) error {
		if deleteChildren {
			for _, ch := range children {
				if ch.FilePath != "" {
					deletePaths = append(deletePaths, ch.FilePath)
				}
			}
			res := tx.Delete(&db.UserAsset{}, "parent_asset_id = ?", id)
			if res.Error != nil {
				return res.Error
			}
			deletedChildrenCount = int(res.RowsAffected)
		} else if len(children) > 0 {
			res := tx.Model(&db.UserAsset{}).Where("parent_asset_id = ?", id).Updates(map[string]interface{}{
				"parent_asset_id": "",
				"updated_at":      time.Now().UTC(),
			})
			if res.Error != nil {
				return res.Error
			}
			unlinkedCount = int(res.RowsAffected)
		}
		return tx.Delete(&db.UserAsset{}, "id = ?", id).Error
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	if h.storageEngine != nil {
		for _, fp := range deletePaths {
			if fp == "" {
				continue
			}
			var refCount int64
			_ = h.db.Model(&db.UserAsset{}).Where("file_path = ?", fp).Count(&refCount).Error
			if refCount == 0 {
				_ = h.storageEngine.Delete(c.Request.Context(), fp)
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success":          true,
		"id":               id,
		"unlinked_count":   unlinkedCount,
		"deleted_children": deletedChildrenCount,
	})
}

// UploadAsset POST /admin/api/v1/assets/upload & POST /v1/assets/upload
func (h *AssetVaultHandler) UploadAsset(c *gin.Context) {
	fh, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing file field: " + err.Error()})
		return
	}
	if fh.Size > maxAssetUploadBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "file exceeds 50MB limit"})
		return
	}
	f, err := fh.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "open uploaded file: " + err.Error()})
		return
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxAssetUploadBytes+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "read uploaded file: " + err.Error()})
		return
	}
	if len(data) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "uploaded file is empty"})
		return
	}
	if len(data) > maxAssetUploadBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "file exceeds 50MB limit"})
		return
	}

	mimeType := strings.TrimSpace(fh.Header.Get("Content-Type"))
	if mimeType == "" || mimeType == "application/octet-stream" {
		if byExt := mime.TypeByExtension(filepath.Ext(fh.Filename)); byExt != "" {
			mimeType = byExt
		} else {
			mimeType = http.DetectContentType(data)
		}
	}

	rawType := strings.TrimSpace(c.PostForm("type"))
	if rawType == "" {
		rawType = inferAssetTypeFromMime(mimeType, fh.Filename)
	} else {
		rawType = normalizeAssetType(rawType)
	}

	title := strings.TrimSpace(c.PostForm("title"))
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(fh.Filename), filepath.Ext(fh.Filename))
		if title == "" {
			title = fh.Filename
		}
	}

	var tags []string
	if rawTags := strings.TrimSpace(c.PostForm("tags")); rawTags != "" {
		if strings.HasPrefix(rawTags, "[") {
			_ = json.Unmarshal([]byte(rawTags), &tags)
		} else {
			for _, part := range strings.Split(rawTags, ",") {
				if t := strings.TrimSpace(part); t != "" {
					tags = append(tags, t)
				}
			}
		}
	}

	content := strings.TrimSpace(c.PostForm("content"))
	if (rawType == "text" || rawType == "prompt") && content == "" && len(data) <= 512*1024 {
		content = string(data)
	}

	asset := db.UserAsset{
		Type:          rawType,
		SubType:       strings.TrimSpace(c.PostForm("sub_type")),
		Title:         title,
		Description:   strings.TrimSpace(c.PostForm("description")),
		Content:       content,
		ContentZH:     strings.TrimSpace(c.PostForm("content_zh")),
		MetaJSON:      strings.TrimSpace(c.PostForm("meta_json")),
		CollectionID:  strings.TrimSpace(c.PostForm("collection_id")),
		ParentAssetID: strings.TrimSpace(c.PostForm("parent_asset_id")),
		GroupID:       strings.TrimSpace(c.PostForm("group_id")),
		CoverURL:      strings.TrimSpace(c.PostForm("cover_url")),
		Tags:          tags,
		IsPinned:      strings.EqualFold(c.PostForm("is_pinned"), "true"),
		IsFavorite:    true,
		Source:        firstNonEmptyString(strings.TrimSpace(c.PostForm("source")), "upload"),
		MimeType:      mimeType,
	}

	saved, dup, err := h.saveAssetRecord(c.Request.Context(), asset, data, true)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	status := http.StatusCreated
	if dup {
		status = http.StatusOK
	}
	c.JSON(status, gin.H{
		"asset":        h.enrichSingleAsset(*saved),
		"deduplicated": dup,
	})
}

type fetchURLAssetRequest struct {
	URL           string   `json:"url" binding:"required"`
	Type          string   `json:"type"`
	SubType       string   `json:"sub_type"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	CollectionID  string   `json:"collection_id"`
	ParentAssetID string   `json:"parent_asset_id"`
	GroupID       string   `json:"group_id"`
	Tags          []string `json:"tags"`
	IsPinned      bool     `json:"is_pinned"`
}

// FetchURLAsset POST /admin/api/v1/assets/fetch-url & POST /v1/assets/fetch-url
func (h *AssetVaultHandler) FetchURLAsset(c *gin.Context) {
	var req fetchURLAssetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}

	parsedURL, err := provider.ValidatePublicMediaURL(req.URL, h.allowPrivateFetch)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	client := h.fetchClient
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	httpReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	httpReq.Header.Set("User-Agent", "ai-web-free-asset-vault/1.0")
	resp, err := client.Do(httpReq)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "fetch url failed: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.JSON(http.StatusBadGateway, gin.H{"error": fmt.Sprintf("upstream returned status %d", resp.StatusCode)})
		return
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAssetFetchBytes+1))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "read upstream body: " + err.Error()})
		return
	}
	if len(data) == 0 {
		c.JSON(http.StatusBadGateway, gin.H{"error": "upstream returned empty body"})
		return
	}
	if len(data) > maxAssetFetchBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "remote file exceeds 40MB limit"})
		return
	}

	mimeType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if idx := strings.Index(mimeType, ";"); idx > 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}
	if mimeType == "" || mimeType == "application/octet-stream" {
		if byExt := mime.TypeByExtension(filepath.Ext(parsedURL.Path)); byExt != "" {
			mimeType = byExt
		} else {
			mimeType = http.DetectContentType(data)
		}
	}

	assetType := strings.TrimSpace(req.Type)
	if assetType == "" || assetType == "auto" {
		assetType = inferAssetTypeFromMime(mimeType, parsedURL.Path)
	} else {
		assetType = normalizeAssetType(assetType)
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		base := filepath.Base(parsedURL.Path)
		if base != "" && base != "/" && base != "." {
			title = base
		} else {
			title = parsedURL.Hostname()
		}
	}

	content := ""
	if assetType == "text" && len(data) <= 256*1024 {
		content = string(data)
	}

	asset := db.UserAsset{
		Type:          assetType,
		SubType:       strings.TrimSpace(req.SubType),
		Title:         title,
		Description:   strings.TrimSpace(req.Description),
		Content:       content,
		CollectionID:  strings.TrimSpace(req.CollectionID),
		ParentAssetID: strings.TrimSpace(req.ParentAssetID),
		GroupID:       strings.TrimSpace(req.GroupID),
		Tags:          req.Tags,
		IsPinned:      req.IsPinned,
		IsFavorite:    true,
		Source:        "url_fetch",
		SourceURL:     parsedURL.String(),
		MimeType:      mimeType,
	}

	saved, dup, err := h.saveAssetRecord(c.Request.Context(), asset, data, true)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	status := http.StatusCreated
	if dup {
		status = http.StatusOK
	}
	c.JSON(status, gin.H{
		"asset":        h.enrichSingleAsset(*saved),
		"deduplicated": dup,
	})
}

// ─── 复合资产与关联画廊创建 (Bundle) ─────────────────────────────────────────────

type bundleAttachmentInput struct {
	AssetID   string   `json:"asset_id"`
	Type      string   `json:"type"`
	SubType   string   `json:"sub_type"`
	Title     string   `json:"title"`
	Content   string   `json:"content"`
	URL       string   `json:"url"`
	RemoteURL string   `json:"remote_url"`
	B64JSON   string   `json:"b64_json"`
	DataURL   string   `json:"data_url"`
	MimeType  string   `json:"mime_type"`
	Tags      []string `json:"tags"`
	IsCover   bool     `json:"is_cover"`
}

type createAssetBundleRequest struct {
	Primary     createAssetRequest      `json:"primary"`
	Attachments []bundleAttachmentInput `json:"attachments"`
	CoverURL    string                  `json:"cover_url"`
}

func (h *AssetVaultHandler) downloadRemoteURLBytes(ctx context.Context, rawURL string) ([]byte, string, string, error) {
	parsedURL, err := provider.ValidatePublicMediaURL(rawURL, h.allowPrivateFetch)
	if err != nil {
		return nil, "", "", err
	}
	client := h.httpClientWithSSRFCheck()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return nil, "", "", err
	}
	httpReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "", fmt.Errorf("upstream returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAssetFetchBytes+1))
	if err != nil {
		return nil, "", "", err
	}
	if len(data) == 0 {
		return nil, "", "", fmt.Errorf("empty body from %s", rawURL)
	}
	if len(data) > maxAssetFetchBytes {
		return nil, "", "", fmt.Errorf("remote file exceeds 40MB limit")
	}
	mimeType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if idx := strings.Index(mimeType, ";"); idx > 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}
	if mimeType == "" || mimeType == "application/octet-stream" {
		if byExt := mime.TypeByExtension(filepath.Ext(parsedURL.Path)); byExt != "" {
			mimeType = byExt
		} else {
			mimeType = http.DetectContentType(data)
		}
	}
	return data, mimeType, parsedURL.String(), nil
}

func (h *AssetVaultHandler) updateAssetCoverAndGroup(id, coverURL, groupID string) {
	if id == "" {
		return
	}
	now := time.Now().UTC()
	if h.db == nil {
		h.mu.Lock()
		if cur, ok := h.memAssets[id]; ok {
			if coverURL != "" {
				cur.CoverURL = coverURL
			}
			if groupID != "" {
				cur.GroupID = groupID
			}
			cur.UpdatedAt = now
			h.memAssets[id] = cur
		}
		h.mu.Unlock()
		return
	}
	updates := map[string]interface{}{"updated_at": now}
	if coverURL != "" {
		updates["cover_url"] = coverURL
	}
	if groupID != "" {
		updates["group_id"] = groupID
	}
	_ = h.db.Model(&db.UserAsset{}).Where("id = ?", id).Updates(updates).Error
}

func (h *AssetVaultHandler) linkExistingAssetAsChild(id, parentID, groupID string) (*db.UserAsset, error) {
	now := time.Now().UTC()
	if h.db == nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		cur, ok := h.memAssets[id]
		if !ok {
			return nil, fmt.Errorf("asset %s not found", id)
		}
		cur.ParentAssetID = parentID
		if groupID != "" {
			cur.GroupID = groupID
		}
		cur.UpdatedAt = now
		h.memAssets[id] = cur
		cp := cur
		cp.BlobData = nil
		return &cp, nil
	}
	var cur db.UserAsset
	if err := h.db.Omit("blob_data").First(&cur, "id = ?", id).Error; err != nil {
		return nil, err
	}
	cur.ParentAssetID = parentID
	if groupID != "" {
		cur.GroupID = groupID
	}
	cur.UpdatedAt = now
	if err := h.db.Model(&db.UserAsset{}).Where("id = ?", id).Updates(map[string]interface{}{
		"parent_asset_id": parentID,
		"group_id":        cur.GroupID,
		"updated_at":      now,
	}).Error; err != nil {
		return nil, err
	}
	return &cur, nil
}

// CreateAssetBundle POST /admin/api/v1/assets/bundle & POST /v1/assets/bundle
// 一次创建复合资产（例如「提示词/角色卡 + 一批效果图」），并发下载远程候选图经 StorageEngine 落盘与 SHA-256 去重。
func (h *AssetVaultHandler) CreateAssetBundle(c *gin.Context) {
	var req createAssetBundleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}
	pType := normalizeAssetType(req.Primary.Type)
	pBin, pMime := decodeBase64OrDataURL(req.Primary.B64JSON, req.Primary.URL, req.Primary.MimeType)
	pURL := strings.TrimSpace(req.Primary.URL)
	if strings.HasPrefix(pURL, "data:") {
		pURL = ""
	}
	if pType != "prompt" && pType != "text" && pType != "character" && pType != "scene" && pType != "prop" && len(pBin) == 0 && pURL == "" && strings.TrimSpace(req.Primary.Content) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "primary asset content, url or b64_json is required"})
		return
	}
	if (pType == "prompt" || pType == "text") && strings.TrimSpace(req.Primary.Content) == "" && strings.TrimSpace(req.Primary.Title) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "primary content or title is required"})
		return
	}

	groupID := strings.TrimSpace(req.Primary.GroupID)
	if groupID == "" {
		groupID = "grp-" + uuid.NewString()[:10]
	}
	isFav := true
	if req.Primary.IsFavorite != nil {
		isFav = *req.Primary.IsFavorite
	}

	primaryAsset := db.UserAsset{
		ID:             strings.TrimSpace(req.Primary.ID),
		Type:           pType,
		SubType:        strings.TrimSpace(req.Primary.SubType),
		Title:          strings.TrimSpace(req.Primary.Title),
		Description:    strings.TrimSpace(req.Primary.Description),
		Content:        req.Primary.Content,
		ContentZH:      req.Primary.ContentZH,
		NegativePrompt: req.Primary.NegativePrompt,
		VariablesJSON:  strings.TrimSpace(req.Primary.VariablesJSON),
		MetaJSON:       strings.TrimSpace(req.Primary.MetaJSON),
		CollectionID:   strings.TrimSpace(req.Primary.CollectionID),
		ParentAssetID:  strings.TrimSpace(req.Primary.ParentAssetID),
		GroupID:        groupID,
		CoverURL:       firstNonEmptyString(strings.TrimSpace(req.CoverURL), strings.TrimSpace(req.Primary.CoverURL)),
		Tags:           req.Primary.Tags,
		IsPinned:       req.Primary.IsPinned,
		IsFavorite:     isFav,
		Source:         firstNonEmptyString(strings.TrimSpace(req.Primary.Source), "manual"),
		SourceRefID:    strings.TrimSpace(req.Primary.SourceRefID),
		SourceURL:      strings.TrimSpace(req.Primary.SourceURL),
		URL:            pURL,
		MimeType:       pMime,
	}

	savedPrimary, primaryDup, err := h.saveAssetRecord(c.Request.Context(), primaryAsset, pBin, true)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	ctx := c.Request.Context()
	type attOutcome struct {
		idx     int
		asset   *db.UserAsset
		dup     bool
		isCover bool
		err     error
	}
	outcomes := make([]attOutcome, len(req.Attachments))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)

	for i, att := range req.Attachments {
		wg.Add(1)
		go func(idx int, item bundleAttachmentInput) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			if strings.TrimSpace(item.AssetID) != "" {
				linked, lErr := h.linkExistingAssetAsChild(strings.TrimSpace(item.AssetID), savedPrimary.ID, groupID)
				outcomes[idx] = attOutcome{idx: idx, asset: linked, isCover: item.IsCover, err: lErr}
				return
			}

			rawDataURL := firstNonEmptyString(item.DataURL, item.B64JSON)
			binData, mimeType := decodeBase64OrDataURL(rawDataURL, item.URL, item.MimeType)
			srcURL := firstNonEmptyString(strings.TrimSpace(item.RemoteURL), strings.TrimSpace(item.URL))
			if strings.HasPrefix(srcURL, "data:") {
				srcURL = ""
			}
			if len(binData) == 0 && (strings.HasPrefix(strings.ToLower(srcURL), "http://") || strings.HasPrefix(strings.ToLower(srcURL), "https://")) {
				dlBytes, dlMime, finalSrc, dlErr := h.downloadRemoteURLBytes(ctx, srcURL)
				if dlErr != nil {
					outcomes[idx] = attOutcome{idx: idx, err: dlErr}
					return
				}
				binData = dlBytes
				if mimeType == "" {
					mimeType = dlMime
				}
				srcURL = finalSrc
			}

			attType := strings.TrimSpace(item.Type)
			if attType == "" {
				if mimeType != "" {
					attType = inferAssetTypeFromMime(mimeType, item.Title)
				} else {
					attType = "image"
				}
			} else {
				attType = normalizeAssetType(attType)
			}

			attTitle := strings.TrimSpace(item.Title)
			if attTitle == "" {
				attTitle = fmt.Sprintf("%s · 附图 %d", savedPrimary.Title, idx+1)
			}

			tags := normalizeGalleryTags(append(append([]string(nil), savedPrimary.Tags...), item.Tags...))
			child := db.UserAsset{
				Type:          attType,
				SubType:       firstNonEmptyString(strings.TrimSpace(item.SubType), "reference"),
				Title:         attTitle,
				Content:       firstNonEmptyString(strings.TrimSpace(item.Content), savedPrimary.Content),
				CollectionID:  savedPrimary.CollectionID,
				ParentAssetID: savedPrimary.ID,
				GroupID:       groupID,
				Tags:          tags,
				IsFavorite:    true,
				Source:        "bundle_attachment",
				SourceURL:     srcURL,
				URL:           srcURL,
				MimeType:      mimeType,
			}
			if len(binData) > 0 {
				child.URL = ""
			}
			savedChild, childDup, saveErr := h.saveAssetRecord(ctx, child, binData, true)
			if saveErr == nil && savedChild != nil && savedChild.ParentAssetID == "" {
				_, _ = h.linkExistingAssetAsChild(savedChild.ID, savedPrimary.ID, groupID)
				savedChild.ParentAssetID = savedPrimary.ID
			}
			outcomes[idx] = attOutcome{idx: idx, asset: savedChild, dup: childDup, isCover: item.IsCover, err: saveErr}
		}(i, att)
	}
	wg.Wait()

	createdAtts := 0
	dupAtts := 0
	failedAtts := 0
	var warnings []string
	var savedChildren []db.UserAsset
	chosenCover := strings.TrimSpace(req.CoverURL)
	if chosenCover == "" {
		chosenCover = savedPrimary.CoverURL
	}

	for _, o := range outcomes {
		if o.err != nil {
			failedAtts++
			warnings = append(warnings, o.err.Error())
			continue
		}
		if o.asset == nil {
			continue
		}
		if o.dup {
			dupAtts++
		} else {
			createdAtts++
		}
		savedChildren = append(savedChildren, *o.asset)
		imgURL := firstNonEmptyString(o.asset.ThumbURL, o.asset.URL)
		if o.isCover && imgURL != "" {
			chosenCover = imgURL
		} else if chosenCover == "" && o.asset.Type == "image" && imgURL != "" {
			chosenCover = imgURL
		}
	}

	if chosenCover != "" && chosenCover != savedPrimary.CoverURL {
		savedPrimary.CoverURL = chosenCover
		h.updateAssetCoverAndGroup(savedPrimary.ID, chosenCover, groupID)
	}

	c.JSON(http.StatusCreated, gin.H{
		"asset":                    h.enrichSingleAsset(*savedPrimary),
		"attachments":              savedChildren,
		"primary_deduplicated":     primaryDup,
		"created_attachments":      createdAtts,
		"deduplicated_attachments": dupAtts,
		"failed_attachments":       failedAtts,
		"warnings":                 warnings,
	})
}

// ServeAssetContent GET|HEAD /admin/api/v1/assets/:id/content & /v1/assets/:id/content
func (h *AssetVaultHandler) ServeAssetContent(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id is required"})
		return
	}
	var asset db.UserAsset
	var found bool
	if h.db == nil {
		h.mu.RLock()
		asset, found = h.memAssets[id]
		h.mu.RUnlock()
	} else {
		if err := h.db.First(&asset, "id = ?", id).Error; err == nil {
			found = true
		}
	}
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "asset not found"})
		return
	}

	const cacheCtl = "public, max-age=604800"
	filename := asset.ID
	if asset.FilePath != "" {
		filename = filepath.Base(asset.FilePath)
		if serveLocalMediaFile(c, h.storageEngine, asset.FilePath, cacheCtl) {
			return
		}
		if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
			if data, err := mse.Read(c.Request.Context(), asset.FilePath); err == nil && len(data) > 0 {
				mt := firstNonEmptyString(asset.MimeType, detectMediaMimeFromExt(filepath.Ext(filename), data))
				serveRangeMediaBytes(c, filename, mt, cacheCtl, asset.CreatedAt, data)
				return
			}
		}
	}
	if len(asset.BlobData) > 0 {
		mt := firstNonEmptyString(asset.MimeType, detectMediaMimeFromExt(filepath.Ext(filename), asset.BlobData))
		serveRangeMediaBytes(c, filename, mt, cacheCtl, asset.CreatedAt, asset.BlobData)
		return
	}
	if asset.Content != "" {
		mt := firstNonEmptyString(asset.MimeType, "text/plain; charset=utf-8")
		serveRangeMediaBytes(c, filename+".txt", mt, cacheCtl, asset.CreatedAt, []byte(asset.Content))
		return
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "asset binary content not found"})
}

// ServeStaticFile GET|HEAD /storage/files/:filename
func (h *AssetVaultHandler) ServeStaticFile(c *gin.Context) {
	filename := filepath.Base(strings.TrimSpace(c.Param("filename")))
	if filename == "" || filename == "." || strings.Contains(filename, "..") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid filename"})
		return
	}
	const cacheCtl = "public, max-age=31536000, immutable"
	c.Header("Access-Control-Allow-Origin", "*")
	relPath := "files/" + filename
	if serveLocalMediaFile(c, h.storageEngine, relPath, cacheCtl) {
		return
	}
	if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
		if data, err := mse.Read(c.Request.Context(), relPath); err == nil && len(data) > 0 {
			serveRangeMediaBytes(c, filename, detectMediaMimeFromExt(filepath.Ext(filename), data), cacheCtl, time.Time{}, data)
			return
		}
	}
	if h.db != nil {
		var asset db.UserAsset
		idNoExt := strings.TrimSuffix(filename, filepath.Ext(filename))
		if err := h.db.Where("id = ? OR file_path LIKE ? OR url LIKE ?", idNoExt, "%"+filename, "%"+filename).First(&asset).Error; err == nil && len(asset.BlobData) > 0 {
			mt := firstNonEmptyString(asset.MimeType, detectMediaMimeFromExt(filepath.Ext(filename), asset.BlobData))
			serveRangeMediaBytes(c, filename, mt, cacheCtl, asset.CreatedAt, asset.BlobData)
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
}

// ─── 从既有收藏/创作历史一键转存 ─────────────────────────────────────────────

type syncExistingRequest struct {
	Sources              []string `json:"sources"`
	GalleryFavoritesOnly bool     `json:"gallery_favorites_only"`
	CollectionID         string   `json:"collection_id"`
}

// SyncExistingAssets POST /admin/api/v1/assets/sync-existing
func (h *AssetVaultHandler) SyncExistingAssets(c *gin.Context) {
	var req syncExistingRequest
	_ = c.ShouldBindJSON(&req)

	enabledSources := map[string]bool{
		"gallery": true,
		"prompts": true,
		"videos":  true,
		"voices":  true,
	}
	if len(req.Sources) > 0 {
		enabledSources = make(map[string]bool, len(req.Sources))
		for _, s := range req.Sources {
			enabledSources[strings.ToLower(strings.TrimSpace(s))] = true
		}
	}

	ctx := c.Request.Context()
	created := 0
	skipped := 0
	scanned := 0
	bySource := map[string]int{}

	// 1. 同步图像工坊画廊 (GalleryWork)
	if enabledSources["gallery"] && h.db != nil {
		var works []db.GalleryWork
		q := h.db.Model(&db.GalleryWork{})
		if req.GalleryFavoritesOnly {
			q = q.Where("is_favorite = ?", true)
		}
		if err := q.Order("created_at desc").Find(&works).Error; err == nil {
			for _, w := range works {
				scanned++
				if _, exists := h.findBySourceRef("gallery", w.ID); exists {
					skipped++
					continue
				}
				metaBytes, _ := json.Marshal(map[string]interface{}{
					"model":         w.Model,
					"size":          w.Size,
					"quality":       w.Quality,
					"mode":          w.Mode,
					"category":      w.Category,
					"project_id":    w.ProjectID,
					"project_title": w.ProjectTitle,
					"role_name":     w.RoleName,
				})
				title := strings.TrimSpace(w.Prompt)
				if len([]rune(title)) > 48 {
					title = string([]rune(title)[:48]) + "..."
				}
				if title == "" {
					title = "画廊作品 " + w.ID
				}
				asset := db.UserAsset{
					Type:         "image",
					SubType:      firstNonEmptyString(w.Category, "reference"),
					Title:        title,
					Description:  w.RevisedPrompt,
					Content:      w.Prompt,
					MetaJSON:     string(metaBytes),
					CollectionID: req.CollectionID,
					Tags:         w.Tags,
					IsFavorite:   w.IsFavorite,
					Source:       "gallery",
					SourceRefID:  w.ID,
					SourceURL:    w.URL,
					StorageType:  w.StorageType,
					FilePath:     w.FilePath,
					URL:          w.URL,
					ThumbURL:     buildThumbURL("image", w.URL),
					FileSize:     w.FileSize,
					MimeType:     w.MimeType,
				}
				_, dup, err := h.saveAssetRecord(ctx, asset, w.BlobData, false)
				if err != nil || dup {
					skipped++
				} else {
					created++
					bySource["gallery"]++
				}
			}
		}
	}

	// 2. 同步提示词广场收藏 (PromptFavorite + PromptPlaza)
	if enabledSources["prompts"] && h.db != nil {
		var favs []db.PromptFavorite
		if err := h.db.Order("created_at desc").Find(&favs).Error; err == nil && len(favs) > 0 {
			plazaByID := make(map[string]promptplaza.PromptItem)
			if h.promptPlaza != nil {
				list := h.promptPlaza.List(promptplaza.ListFilter{})
				for _, item := range list.Items {
					plazaByID[item.ID] = item
				}
			}
			for _, fav := range favs {
				scanned++
				if _, exists := h.findBySourceRef("prompt_plaza", fav.PromptID); exists {
					skipped++
					continue
				}
				item, ok := plazaByID[fav.PromptID]
				if !ok {
					skipped++
					continue
				}
				varsBytes, _ := json.Marshal(item.Variables)
				metaBytes, _ := json.Marshal(map[string]interface{}{
					"model":     item.RecommendedModel,
					"size":      item.RecommendedSize,
					"mode":      item.RecommendedMode,
					"category":  item.Category,
					"source":    item.Source,
					"prompt_zh": item.PromptZH,
				})
				asset := db.UserAsset{
					Type:          "prompt",
					SubType:       "image",
					Title:         firstNonEmptyString(item.TitleZH, fav.PromptID),
					Description:   item.PromptZH,
					Content:       firstNonEmptyString(item.PromptEN, item.PromptZH),
					VariablesJSON: string(varsBytes),
					MetaJSON:      string(metaBytes),
					CollectionID:  req.CollectionID,
					Tags:          []string{item.Category, item.Source},
					IsFavorite:    true,
					Source:        "prompt_plaza",
					SourceRefID:   fav.PromptID,
					SourceURL:     item.PreviewURL,
					URL:           item.PreviewURL,
				}
				_, dup, err := h.saveAssetRecord(ctx, asset, nil, false)
				if err != nil || dup {
					skipped++
				} else {
					created++
					bySource["prompts"]++
				}
			}
		}
	}

	// 3. 同步成功视频生成任务 (VideoTaskRecord)
	if enabledSources["videos"] && h.db != nil {
		var tasks []db.VideoTaskRecord
		if err := h.db.Where("status = ?", "SUCCEEDED").Order("created_at desc").Find(&tasks).Error; err == nil {
			for _, t := range tasks {
				scanned++
				refID := firstNonEmptyString(t.TaskID, t.ID)
				if _, exists := h.findBySourceRef("video_studio", refID); exists {
					skipped++
					continue
				}
				videoURL := firstNonEmptyString(t.StorageURL, t.VideoURL)
				if videoURL == "" && t.LocalFilePath == "" {
					skipped++
					continue
				}
				metaBytes, _ := json.Marshal(map[string]interface{}{
					"model":        t.Model,
					"provider":     t.Provider,
					"duration":     t.Duration,
					"aspect_ratio": t.AspectRatio,
					"resolution":   t.Resolution,
					"image_url":    t.ImageURL,
					"audio_url":    t.AudioURL,
				})
				title := strings.TrimSpace(t.Prompt)
				if len([]rune(title)) > 48 {
					title = string([]rune(title)[:48]) + "..."
				}
				if title == "" {
					title = "视频任务 " + refID
				}
				asset := db.UserAsset{
					Type:         "video",
					SubType:      "clip",
					Title:        title,
					Content:      t.Prompt,
					MetaJSON:     string(metaBytes),
					CollectionID: req.CollectionID,
					Tags:         []string{t.Provider, t.Model},
					IsFavorite:   true,
					Source:       "video_studio",
					SourceRefID:  refID,
					SourceURL:    t.VideoURL,
					FilePath:     t.LocalFilePath,
					URL:          videoURL,
					FileSize:     t.FileSize,
					MimeType:     "video/mp4",
				}
				_, dup, err := h.saveAssetRecord(ctx, asset, nil, false)
				if err != nil || dup {
					skipped++
				} else {
					created++
					bySource["videos"]++
				}
			}
		}
	}

	// 4. 同步自定义与克隆音色 (CustomVoiceModelRecord)
	if enabledSources["voices"] && h.db != nil {
		var voices []db.CustomVoiceModelRecord
		if err := h.db.Order("created_at desc").Find(&voices).Error; err == nil {
			for _, v := range voices {
				scanned++
				if _, exists := h.findBySourceRef("tts_studio", v.ID); exists {
					skipped++
					continue
				}
				var tags []string
				if v.TagsJSON != "" {
					_ = json.Unmarshal([]byte(v.TagsJSON), &tags)
				}
				metaBytes, _ := json.Marshal(map[string]interface{}{
					"voice_id":        firstNonEmptyString(v.ClonedVoiceID, v.ID),
					"cloned_voice_id": v.ClonedVoiceID,
					"clone_engine":    v.CloneEngine,
					"clone_status":    v.CloneStatus,
					"role":            v.Role,
					"gender":          v.Gender,
					"locale":          v.Locale,
					"transcript":      v.Transcript,
				})
				asset := db.UserAsset{
					Type:         "audio",
					SubType:      "voice_sample",
					Title:        firstNonEmptyString(v.Name, v.ID),
					Description:  v.Role,
					Content:      v.Transcript,
					MetaJSON:     string(metaBytes),
					CollectionID: req.CollectionID,
					Tags:         tags,
					IsFavorite:   true,
					Source:       "tts_studio",
					SourceRefID:  v.ID,
					SourceURL:    v.SourceURL,
					URL:          provider.SamplePreviewURL(v.ID),
					FileSize:     int64(v.SampleBytes),
					MimeType:     "audio/mpeg",
				}
				_, dup, err := h.saveAssetRecord(ctx, asset, nil, false)
				if err != nil || dup {
					skipped++
				} else {
					created++
					bySource["voices"]++
				}
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"created":   created,
		"skipped":   skipped,
		"scanned":   scanned,
		"by_source": bySource,
	})
}

// ─── 批量导入与导出 (JSON / Markdown) ─────────────────────────────────────────

type assetVaultExportBundle struct {
	Schema      string               `json:"schema"`
	ExportedAt  string               `json:"exported_at"`
	Collections []db.AssetCollection `json:"collections"`
	Assets      []db.UserAsset       `json:"assets"`
}

// ExportAssets GET /admin/api/v1/assets/export?format=json|markdown
func (h *AssetVaultHandler) ExportAssets(c *gin.Context) {
	format := strings.ToLower(strings.TrimSpace(c.DefaultQuery("format", "json")))
	collectionID := strings.TrimSpace(c.Query("collection_id"))
	assetType := strings.TrimSpace(c.Query("type"))

	var cols []db.AssetCollection
	var assets []db.UserAsset

	if h.db == nil {
		h.mu.RLock()
		for _, col := range h.memCollections {
			cols = append(cols, col)
		}
		for _, a := range h.memAssets {
			if collectionID != "" && collectionID != "all" && a.CollectionID != collectionID {
				continue
			}
			if assetType != "" && assetType != "all" && a.Type != normalizeAssetType(assetType) {
				continue
			}
			a.BlobData = nil
			assets = append(assets, a)
		}
		h.mu.RUnlock()
	} else {
		_ = h.db.Order("sort_order asc, created_at asc").Find(&cols).Error
		q := h.db.Model(&db.UserAsset{}).Omit("blob_data").Order("is_pinned desc, created_at desc")
		if collectionID != "" && collectionID != "all" {
			q = q.Where("collection_id = ?", collectionID)
		}
		if assetType != "" && assetType != "all" {
			q = q.Where("type = ?", normalizeAssetType(assetType))
		}
		_ = q.Find(&assets).Error
	}

	if format == "markdown" || format == "md" {
		colNames := make(map[string]string, len(cols))
		for _, col := range cols {
			colNames[col.ID] = col.Name
		}
		var sb strings.Builder
		sb.WriteString("# AI-Web-Free 创意资产库导出\n\n")
		sb.WriteString(fmt.Sprintf("- 导出时间: %s\n", time.Now().UTC().Format(time.RFC3339)))
		sb.WriteString(fmt.Sprintf("- 资产总数: %d\n\n", len(assets)))

		for _, a := range assets {
			sb.WriteString(fmt.Sprintf("## %s\n\n", a.Title))
			sb.WriteString(fmt.Sprintf("- **ID**: `%s`\n", a.ID))
			sb.WriteString(fmt.Sprintf("- **Type**: `%s`", a.Type))
			if a.SubType != "" {
				sb.WriteString(fmt.Sprintf(" (`%s`)", a.SubType))
			}
			sb.WriteString("\n")
			if a.CollectionID != "" {
				sb.WriteString(fmt.Sprintf("- **Collection**: %s (`%s`)\n", firstNonEmptyString(colNames[a.CollectionID], a.CollectionID), a.CollectionID))
			}
			if len(a.Tags) > 0 {
				sb.WriteString(fmt.Sprintf("- **Tags**: %s\n", strings.Join(a.Tags, ", ")))
			}
			if a.URL != "" {
				sb.WriteString(fmt.Sprintf("- **URL**: %s\n", a.URL))
			}
			if a.Description != "" {
				sb.WriteString(fmt.Sprintf("- **Description**: %s\n", strings.ReplaceAll(a.Description, "\n", " ")))
			}
			if a.Content != "" {
				sb.WriteString("\n### Content\n\n```text\n")
				sb.WriteString(strings.TrimRight(a.Content, "\n"))
				sb.WriteString("\n```\n")
			}
			if a.ContentZH != "" {
				sb.WriteString("\n### Content ZH\n\n```text\n")
				sb.WriteString(strings.TrimRight(a.ContentZH, "\n"))
				sb.WriteString("\n```\n")
			}
			if a.NegativePrompt != "" {
				sb.WriteString("\n### Negative Prompt\n\n```text\n")
				sb.WriteString(strings.TrimRight(a.NegativePrompt, "\n"))
				sb.WriteString("\n```\n")
			}
			if a.VariablesJSON != "" && a.VariablesJSON != "[]" {
				sb.WriteString("\n### Variables\n\n```json\n")
				sb.WriteString(a.VariablesJSON)
				sb.WriteString("\n```\n")
			}
			if a.MetaJSON != "" && a.MetaJSON != "{}" {
				sb.WriteString("\n### Meta\n\n```json\n")
				sb.WriteString(a.MetaJSON)
				sb.WriteString("\n```\n")
			}
			sb.WriteString("\n---\n\n")
		}
		c.Header("Content-Disposition", `attachment; filename="ai-web-free-assets.md"`)
		c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(sb.String()))
		return
	}

	bundle := assetVaultExportBundle{
		Schema:      "ai-web-free.asset-vault.v1",
		ExportedAt:  time.Now().UTC().Format(time.RFC3339),
		Collections: cols,
		Assets:      assets,
	}
	c.Header("Content-Disposition", `attachment; filename="ai-web-free-assets.json"`)
	c.JSON(http.StatusOK, bundle)
}

type importAssetsRequest struct {
	Format      string               `json:"format"` // json | markdown
	Markdown    string               `json:"markdown"`
	Collections []db.AssetCollection `json:"collections"`
	Assets      []createAssetRequest `json:"assets"`
}

// ImportAssets POST /admin/api/v1/assets/import
func (h *AssetVaultHandler) ImportAssets(c *gin.Context) {
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, 20<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "read body: " + err.Error()})
		return
	}
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "empty import payload"})
		return
	}

	var collections []db.AssetCollection
	var items []createAssetRequest

	// 支持直接提交 JSON 数组或 Bundle 对象或 Markdown 文本
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &items); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json array: " + err.Error()})
			return
		}
	} else if trimmed[0] == '{' {
		var req importAssetsRequest
		if err := json.Unmarshal(trimmed, &req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json payload: " + err.Error()})
			return
		}
		collections = req.Collections
		items = req.Assets
		if strings.TrimSpace(req.Markdown) != "" {
			items = append(items, parseAssetsMarkdown(req.Markdown)...)
		}
	} else {
		items = parseAssetsMarkdown(string(trimmed))
	}

	ctx := c.Request.Context()
	// 先创建缺失合集
	for _, col := range collections {
		if strings.TrimSpace(col.Name) == "" {
			continue
		}
		if col.ID == "" {
			col.ID = "col-" + uuid.NewString()[:8]
		}
		now := time.Now().UTC()
		if col.CreatedAt.IsZero() {
			col.CreatedAt = now
		}
		col.UpdatedAt = now
		if h.db == nil {
			h.mu.Lock()
			if _, ok := h.memCollections[col.ID]; !ok {
				h.memCollections[col.ID] = col
			}
			h.mu.Unlock()
		} else {
			var count int64
			h.db.Model(&db.AssetCollection{}).Where("id = ?", col.ID).Count(&count)
			if count == 0 {
				_ = h.db.Create(&col).Error
			}
		}
	}

	imported := 0
	deduplicated := 0
	failed := 0
	for _, item := range items {
		binaryData, mimeType := decodeBase64OrDataURL(item.B64JSON, item.URL, item.MimeType)
		isFav := true
		if item.IsFavorite != nil {
			isFav = *item.IsFavorite
		}
		asset := db.UserAsset{
			ID:             strings.TrimSpace(item.ID),
			Type:           normalizeAssetType(item.Type),
			SubType:        strings.TrimSpace(item.SubType),
			Title:          strings.TrimSpace(item.Title),
			Description:    strings.TrimSpace(item.Description),
			Content:        item.Content,
			ContentZH:      item.ContentZH,
			NegativePrompt: item.NegativePrompt,
			VariablesJSON:  strings.TrimSpace(item.VariablesJSON),
			MetaJSON:       strings.TrimSpace(item.MetaJSON),
			CollectionID:   strings.TrimSpace(item.CollectionID),
			ParentAssetID:  strings.TrimSpace(item.ParentAssetID),
			GroupID:        strings.TrimSpace(item.GroupID),
			CoverURL:       strings.TrimSpace(item.CoverURL),
			Tags:           item.Tags,
			IsPinned:       item.IsPinned,
			IsFavorite:     isFav,
			Source:         firstNonEmptyString(strings.TrimSpace(item.Source), "import"),
			SourceRefID:    strings.TrimSpace(item.SourceRefID),
			SourceURL:      strings.TrimSpace(item.SourceURL),
			URL:            strings.TrimSpace(item.URL),
			MimeType:       mimeType,
		}
		_, dup, saveErr := h.saveAssetRecord(ctx, asset, binaryData, true)
		if saveErr != nil {
			failed++
		} else if dup {
			deduplicated++
		} else {
			imported++
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"imported":     imported,
		"deduplicated": deduplicated,
		"failed":       failed,
		"total":        len(items),
	})
}

func parseAssetsMarkdown(md string) []createAssetRequest {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var out []createAssetRequest
	var cur *createAssetRequest
	section := ""
	inFence := false
	var fenceBuf strings.Builder

	flushFence := func() {
		if cur == nil {
			return
		}
		val := strings.TrimRight(fenceBuf.String(), "\n")
		fenceBuf.Reset()
		switch section {
		case "content":
			cur.Content = val
		case "content_zh":
			cur.ContentZH = val
		case "negative":
			cur.NegativePrompt = val
		case "variables":
			cur.VariablesJSON = val
		case "meta":
			cur.MetaJSON = val
		}
	}
	flushAsset := func() {
		if cur == nil {
			return
		}
		if inFence {
			inFence = false
			flushFence()
		}
		if cur.Title != "" || cur.Content != "" || cur.URL != "" {
			if cur.Type == "" {
				cur.Type = "prompt"
			}
			out = append(out, *cur)
		}
		cur = nil
		section = ""
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inFence {
			if strings.HasPrefix(trimmed, "```") {
				inFence = false
				flushFence()
			} else {
				fenceBuf.WriteString(line)
				fenceBuf.WriteByte('\n')
			}
			continue
		}
		if strings.HasPrefix(trimmed, "## ") {
			flushAsset()
			title := strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
			cur = &createAssetRequest{Title: title, Type: "prompt", Source: "import"}
			continue
		}
		if cur == nil {
			continue
		}
		if trimmed == "---" {
			flushAsset()
			continue
		}
		if strings.HasPrefix(trimmed, "### ") {
			h3 := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "### ")))
			switch {
			case strings.Contains(h3, "negative"):
				section = "negative"
			case strings.Contains(h3, "variable"):
				section = "variables"
			case strings.Contains(h3, "meta"):
				section = "meta"
			case strings.Contains(h3, "content zh"):
				section = "content_zh"
			default:
				section = "content"
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			inFence = true
			if section == "" {
				section = "content"
			}
			fenceBuf.Reset()
			continue
		}
		if strings.HasPrefix(trimmed, "- **Type**:") {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "- **Type**:"))
			val = strings.ReplaceAll(val, "`", "")
			if idx := strings.Index(val, "("); idx > 0 {
				cur.Type = strings.TrimSpace(val[:idx])
				cur.SubType = strings.Trim(strings.TrimSpace(val[idx+1:]), "()")
			} else {
				cur.Type = strings.TrimSpace(val)
			}
		} else if strings.HasPrefix(trimmed, "- **Tags**:") {
			rawTags := strings.TrimSpace(strings.TrimPrefix(trimmed, "- **Tags**:"))
			for _, t := range strings.Split(rawTags, ",") {
				if clean := strings.TrimSpace(t); clean != "" {
					cur.Tags = append(cur.Tags, clean)
				}
			}
		} else if strings.HasPrefix(trimmed, "- **URL**:") {
			cur.URL = strings.TrimSpace(strings.TrimPrefix(trimmed, "- **URL**:"))
		} else if strings.HasPrefix(trimmed, "- **Description**:") {
			cur.Description = strings.TrimSpace(strings.TrimPrefix(trimmed, "- **Description**:"))
		} else if section == "content" && trimmed != "" && cur.Content == "" {
			cur.Content = line
		}
	}
	flushAsset()
	return out
}
