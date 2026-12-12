package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"ai-web-free/httpclient/bogdanfinn"
	"ai-web-free/internal/db"
	"ai-web-free/internal/drama"
	"ai-web-free/internal/mcp"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/storage"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func (h *MCPHandler) registerExtendedDramaTools() {
	r := h.registry
	dh := h.deps.Drama

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_create_project",
		Description: "创建或导入完整短剧工程（支持 series_id、episode_number、collection_id/collection_name、locked_image_model、locked_video_model、outline、script、characters、scenes、props、shots），自动生成无重叠无限画布 LayoutData 与 GraphJSON、可选同步资产库 v2 并返回初始硬门禁校验报告与 #/drama?project=<id> 链接",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Create Drama Project", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"id":                    map[string]interface{}{"type": "string"},
				"title":                 map[string]interface{}{"type": "string"},
				"genre":                 map[string]interface{}{"type": "string"},
				"aspect_ratio":          map[string]interface{}{"type": "string", "default": "9:16"},
				"style_preset":          map[string]interface{}{"type": "string"},
				"style":                 map[string]interface{}{"type": "string"},
				"style_snapshot":        map[string]interface{}{"type": "string"},
				"negative_prompt":       map[string]interface{}{"type": "string"},
				"routing_policy":        map[string]interface{}{"type": "string", "default": "free_first"},
				"series_id":             map[string]interface{}{"type": "string"},
				"episode_number":        map[string]interface{}{"type": "integer"},
				"collection_id":         map[string]interface{}{"type": "string"},
				"collection_name":       map[string]interface{}{"type": "string"},
				"locked_image_provider": map[string]interface{}{"type": "string"},
				"locked_image_model":    map[string]interface{}{"type": "string"},
				"locked_video_provider": map[string]interface{}{"type": "string"},
				"locked_video_model":    map[string]interface{}{"type": "string"},
				"outline":               map[string]interface{}{"description": "大纲对象（novel_source/chapter_range/adaptation_notes/hook_summary/target_duration_sec）或字符串"},
				"script":                map[string]interface{}{"description": "ScriptSpec 对象或剧本文案字符串"},
				"characters":            map[string]interface{}{"type": "array"},
				"scenes":                map[string]interface{}{"type": "array"},
				"props":                 map[string]interface{}{"type": "array"},
				"shots":                 map[string]interface{}{"type": "array"},
				"sync_to_vault":         map[string]interface{}{"type": "boolean", "default": true},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama handler not initialized")
			}
			var in CreateDramaProjectInput
			if err := json.Unmarshal(args, &in); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			res, err := dh.CreateProjectInternal(ctx, in)
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			return res, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_validate_project",
		Description: "对指定短剧工程执行纯 Go 硬质量门校验（模型锁、资产完整性、节奏与时长、台词密度与 silent_only 哑角红线、三视图防穿帮），返回 passed / errors / warnings / metrics",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    true,
		Annotations: &mcp.ToolAnnotations{Title: "Validate Drama Project", ReadOnlyHint: mcp.BoolPtr(true), DestructiveHint: mcp.BoolPtr(false), IdempotentHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type":       "object",
			"required":   []string{"project_id"},
			"properties": map[string]interface{}{"project_id": map[string]interface{}{"type": "string"}},
		},
		Handler: func(_ context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama handler not initialized")
			}
			var p struct {
				ProjectID string `json:"project_id"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			if strings.TrimSpace(p.ProjectID) == "" {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "project_id is required")
			}
			rep, err := dh.ValidateProjectInternal(p.ProjectID)
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			return rep, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_select_asset",
		Description: "为短剧工程指定节点（image.portrait:<id> / image.scene:<id> / image.prop:<id> / image.keyframe:<id> / tts.line:<id> / video.clip:<id>）选定候选资产，支持从 project.assets、gallery_work_id 或 vault_asset_id 绑定，并支持自动锁定与回写资产库 v2",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Select Drama Node Asset", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"project_id", "node_key"},
			"properties": map[string]interface{}{
				"project_id":      map[string]interface{}{"type": "string"},
				"node_key":        map[string]interface{}{"type": "string"},
				"asset_id":        map[string]interface{}{"type": "string"},
				"gallery_work_id": map[string]interface{}{"type": "string"},
				"vault_asset_id":  map[string]interface{}{"type": "string"},
				"lock":            map[string]interface{}{"type": "boolean", "default": false},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama handler not initialized")
			}
			var p struct {
				ProjectID     string `json:"project_id"`
				NodeKey       string `json:"node_key"`
				AssetID       string `json:"asset_id"`
				GalleryWorkID string `json:"gallery_work_id"`
				VaultAssetID  string `json:"vault_asset_id"`
				Lock          bool   `json:"lock"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			proj, layout, err := dh.SelectProjectAssetInternal(ctx, p.ProjectID, p.NodeKey, p.AssetID, p.GalleryWorkID, p.VaultAssetID, p.Lock)
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			return map[string]interface{}{
				"revision": proj.Revision,
				"node_key": p.NodeKey,
				"locked":   p.Lock,
				"project":  proj,
				"layout":   layout,
			}, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_retry_node",
		Description: "强制重试指定短剧工程的单个节点或单镜（如 image.keyframe:shot-1 / video.clip:shot-2），不影响已锁定的其他节点",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Retry Drama Node", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"project_id", "node_key"},
			"properties": map[string]interface{}{
				"project_id": map[string]interface{}{"type": "string"},
				"node_key":   map[string]interface{}{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil || dh.engine == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama engine not initialized")
			}
			var p struct {
				ProjectID string `json:"project_id"`
				NodeKey   string `json:"node_key"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			runRec, dup, err := dh.RetryNodeInternal(ctx, p.ProjectID, p.NodeKey)
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			return map[string]interface{}{
				"run":             runRec,
				"already_running": dup,
				"node_key":        p.NodeKey,
			}, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_export_jianying",
		Description: "导出完整剪映草稿目录（draft_content.json + draft_meta_info.json + subtitles.srt），返回本地落盘目录路径与轨道校验摘要",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Export Jianying Draft", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"project_id"},
			"properties": map[string]interface{}{
				"project_id": map[string]interface{}{"type": "string"},
				"output_dir": map[string]interface{}{"type": "string", "description": "可选自定义导出目录，留空则落盘至 data/exports/jianying/<project_id>"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama handler not initialized")
			}
			var p struct {
				ProjectID string `json:"project_id"`
				OutputDir string `json:"output_dir"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			if strings.TrimSpace(p.ProjectID) == "" {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "project_id is required")
			}
			res, err := dh.ExportProjectJianyingDraft(ctx, p.ProjectID, p.OutputDir)
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			return res, nil
		},
	})
}

func (h *MCPHandler) persistGeneratedImageResult(
	ctx context.Context,
	prompt, model, size, mode, category string,
	tags []string,
	projectID, projectTitle, roleName string,
	shotIndex int,
	imgURL, b64JSON string,
	saveToGallery bool,
	saveToVault bool,
	collectionID, collectionName, vaultTitle string,
) (map[string]interface{}, error) {
	enrichedTags := append([]string(nil), tags...)
	if strings.TrimSpace(projectID) != "" {
		enrichedTags = append(enrichedTags, "project:"+strings.TrimSpace(projectID))
	}
	if strings.TrimSpace(model) != "" {
		enrichedTags = append(enrichedTags, "model:"+strings.TrimSpace(model))
	}
	enrichedTags = normalizeGalleryTags(enrichedTags)

	workID := ""
	outURL := strings.TrimSpace(imgURL)
	localPath := ""

	if saveToGallery && h.deps.Gallery != nil {
		work, err := h.deps.Gallery.SaveWorkInternal(ctx, SaveWorkRequest{
			Prompt:        prompt,
			RevisedPrompt: prompt,
			Model:         model,
			Size:          size,
			Quality:       "standard",
			Mode:          mode,
			Category:      category,
			Source:        "mcp",
			ProjectID:     projectID,
			ProjectTitle:  projectTitle,
			RoleName:      roleName,
			ShotIndex:     shotIndex,
			Tags:          enrichedTags,
			B64JSON:       b64JSON,
			URL:           outURL,
		}, "mcp:studio")
		if err != nil {
			return nil, err
		}
		workID = work.ID
		outURL = work.URL
		localPath = h.deps.Gallery.ResolveWorkLocalPath(work)
	} else if outURL == "" && b64JSON != "" {
		rawBytes, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(b64JSON))
		if decErr == nil && len(rawBytes) > 0 {
			var stEngine storage.StorageEngine
			if h.deps.Gallery != nil && h.deps.Gallery.storageEngine != nil {
				stEngine = h.deps.Gallery.storageEngine
			} else if h.deps.Image != nil && h.deps.Image.runtime != nil {
				stEngine = h.deps.Image.runtime.StorageEngine
			}
			if stEngine != nil {
				idHint := "mcp-img-" + uuid.NewString()[:8]
				if savedURL, relPath, sErr := stEngine.Save(ctx, idHint, rawBytes, "image/png"); sErr == nil {
					outURL = savedURL
					if lpr, ok := stEngine.(storage.LocalPathResolver); ok && lpr != nil {
						if fp, exists := lpr.LocalFilePath(relPath); exists {
							if abs, aErr := filepath.Abs(fp); aErr == nil {
								localPath = filepath.Clean(abs)
							}
						}
					}
				}
			}
			if outURL == "" {
				outURL = "data:image/png;base64," + b64JSON
			}
		}
	}

	vaultAssetID := ""
	if saveToVault && h.deps.Assets != nil {
		title := firstNonEmptyString(strings.TrimSpace(vaultTitle), strings.TrimSpace(roleName), strings.TrimSpace(prompt))
		if len([]rune(title)) > 64 {
			title = string([]rune(title)[:64])
		}
		up, _, vErr := h.deps.Assets.UpsertAssetWithSubImages(ctx, h.deps.Gallery, AssetVaultUpsertInput{
			Type:           "image",
			SubType:        firstNonEmptyString(strings.TrimSpace(category), "reference"),
			Title:          title,
			Content:        prompt,
			CollectionID:   collectionID,
			CollectionName: collectionName,
			Tags:           enrichedTags,
			Source:         "mcp",
			SourceRefID:    workID,
			URL:            outURL,
			B64JSON:        b64JSON,
			GalleryWorkID:  workID,
			MetaJSON: func() string {
				b, _ := json.Marshal(map[string]interface{}{"model": model, "size": size, "mode": mode, "project_id": projectID})
				return string(b)
			}(),
		})
		if vErr == nil && up != nil {
			vaultAssetID = up.ID
			if outURL == "" || strings.HasPrefix(outURL, "data:") {
				outURL = firstNonEmptyString(up.URL, up.CoverURL)
			}
		}
	}

	out := map[string]interface{}{
		"work_id":          workID,
		"url":              outURL,
		"local_path":       localPath,
		"model":            model,
		"size":             size,
		"mode":             mode,
		"category":         category,
		"tags":             enrichedTags,
		"saved_to_gallery": saveToGallery && workID != "",
	}
	if vaultAssetID != "" {
		out["vault_asset_id"] = vaultAssetID
	}
	return out, nil
}

func (h *MCPHandler) resolveEditInputFromVaultAsset(ctx context.Context, assetID string) (editImageInput, error) {
	assets := h.deps.Assets
	if assets == nil {
		return editImageInput{}, fmt.Errorf("asset vault handler not initialized")
	}
	cleanID := strings.TrimSpace(assetID)
	var row *db.UserAsset
	if assets.db == nil {
		assets.mu.RLock()
		if a, ok := assets.memAssets[cleanID]; ok {
			cp := a
			row = &cp
		}
		assets.mu.RUnlock()
	} else {
		var dbRow db.UserAsset
		if err := assets.db.First(&dbRow, "id = ?", cleanID).Error; err == nil {
			row = &dbRow
		}
	}
	if row == nil {
		return editImageInput{}, fmt.Errorf("vault asset %q not found", cleanID)
	}

	if len(row.BlobData) > 0 {
		mt := firstNonEmptyString(row.MimeType, http.DetectContentType(row.BlobData))
		return editImageInput{Data: row.BlobData, Filename: cleanID + ".png", ContentType: mt}, nil
	}

	candidateURL := firstNonEmptyString(strings.TrimSpace(row.URL), strings.TrimSpace(row.CoverURL))
	if candidateURL == "" {
		enriched := assets.enrichSingleAsset(*row)
		if len(enriched.Attachments) > 0 {
			candidateURL = firstNonEmptyString(enriched.Attachments[0].URL, enriched.Attachments[0].ThumbURL)
		}
	}
	if candidateURL == "" {
		return editImageInput{}, fmt.Errorf("vault asset %q has no image data or URL", cleanID)
	}
	if data, mt, fname, ok := LoadLocalImageAsset(candidateURL, assets.storageEngine, assets.db); ok && len(data) > 0 {
		return editImageInput{Data: data, Filename: fname, ContentType: mt}, nil
	}
	item, ok, err := imageEditConvertURLWithRuntime(bogdanfinn.NewStdClient(), h.deps.Image.runtime, candidateURL)
	if err != nil || !ok || len(item.Data) == 0 {
		return editImageInput{}, fmt.Errorf("load vault asset %q image failed: %v", cleanID, err)
	}
	return item, nil
}

func (h *MCPHandler) registerStudioImageTools() {
	r := h.registry

	r.RegisterTool(mcp.ToolDef{
		Name:        "studio_image_generate",
		Description: "统一文生图入口：调用锁定模型（如 gpt-image-2.5 / gemini-2.5-flash-image / gpt-image-1）生成图像，默认自动落盘并写入图片工坊画廊（gallery_works），可选同步入统一资产库 v2（save_to_vault=true）",
		Scope:       mcp.ScopeStudio,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Generate Image", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"prompt"},
			"properties": map[string]interface{}{
				"prompt":          map[string]interface{}{"type": "string"},
				"model":           map[string]interface{}{"type": "string", "default": "gpt-image-2.5"},
				"size":            map[string]interface{}{"type": "string", "default": "1024x1024"},
				"category":        map[string]interface{}{"type": "string", "default": "general"},
				"tags":            map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"project_id":      map[string]interface{}{"type": "string"},
				"project_title":   map[string]interface{}{"type": "string"},
				"role_name":       map[string]interface{}{"type": "string"},
				"shot_index":      map[string]interface{}{"type": "integer"},
				"save_to_gallery": map[string]interface{}{"type": "boolean", "default": true},
				"save_to_vault":   map[string]interface{}{"type": "boolean", "default": false},
				"collection_id":   map[string]interface{}{"type": "string"},
				"collection_name": map[string]interface{}{"type": "string"},
				"title":           map[string]interface{}{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			imgH := h.deps.Image
			if imgH == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "image handler not initialized")
			}
			var p struct {
				Prompt         string   `json:"prompt"`
				Model          string   `json:"model"`
				Size           string   `json:"size"`
				Category       string   `json:"category"`
				Tags           []string `json:"tags"`
				ProjectID      string   `json:"project_id"`
				ProjectTitle   string   `json:"project_title"`
				RoleName       string   `json:"role_name"`
				ShotIndex      int      `json:"shot_index"`
				SaveToGallery  *bool    `json:"save_to_gallery"`
				SaveToVault    bool     `json:"save_to_vault"`
				CollectionID   string   `json:"collection_id"`
				CollectionName string   `json:"collection_name"`
				Title          string   `json:"title"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			if strings.TrimSpace(p.Prompt) == "" {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "prompt is required")
			}
			if strings.TrimSpace(p.Model) == "" {
				p.Model = "gpt-image-2.5"
			}
			if strings.TrimSpace(p.Size) == "" {
				p.Size = "1024x1024"
			}
			saveToGallery := true
			if p.SaveToGallery != nil {
				saveToGallery = *p.SaveToGallery
			}

			imgURL, b64, usedModel, err := imgH.GenerateImageData(ctx, p.Prompt, p.Model, p.Size)
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			if usedModel == "" {
				usedModel = p.Model
			}
			res, pErr := h.persistGeneratedImageResult(
				ctx, p.Prompt, usedModel, p.Size, "generations", p.Category, p.Tags,
				p.ProjectID, p.ProjectTitle, p.RoleName, p.ShotIndex,
				imgURL, b64, saveToGallery, p.SaveToVault, p.CollectionID, p.CollectionName, p.Title,
			)
			if pErr != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", pErr)
			}
			return res, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "studio_image_edit",
		Description: "统一参考图编辑与一致性重绘入口：支持 reference_urls / reference_local_paths / reference_asset_ids / reference_gallery_ids，走已修复防原图回显的编辑链，默认自动写入图片工坊画廊（gallery_works），可选同步入资产库 v2",
		Scope:       mcp.ScopeStudio,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Edit Image with References", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"prompt"},
			"properties": map[string]interface{}{
				"prompt":                map[string]interface{}{"type": "string"},
				"model":                 map[string]interface{}{"type": "string", "default": "gpt-image-1"},
				"size":                  map[string]interface{}{"type": "string", "default": "1024x1024"},
				"reference_urls":        map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"reference_local_paths": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"reference_asset_ids":   map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"reference_gallery_ids": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"category":              map[string]interface{}{"type": "string", "default": "reference"},
				"tags":                  map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"project_id":            map[string]interface{}{"type": "string"},
				"project_title":         map[string]interface{}{"type": "string"},
				"role_name":             map[string]interface{}{"type": "string"},
				"shot_index":            map[string]interface{}{"type": "integer"},
				"save_to_gallery":       map[string]interface{}{"type": "boolean", "default": true},
				"save_to_vault":         map[string]interface{}{"type": "boolean", "default": false},
				"collection_id":         map[string]interface{}{"type": "string"},
				"collection_name":       map[string]interface{}{"type": "string"},
				"title":                 map[string]interface{}{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			imgH := h.deps.Image
			if imgH == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "image handler not initialized")
			}
			var p struct {
				Prompt              string   `json:"prompt"`
				Model               string   `json:"model"`
				Size                string   `json:"size"`
				ReferenceURLs       []string `json:"reference_urls"`
				ReferenceLocalPaths []string `json:"reference_local_paths"`
				ReferenceAssetIDs   []string `json:"reference_asset_ids"`
				ReferenceGalleryIDs []string `json:"reference_gallery_ids"`
				Category            string   `json:"category"`
				Tags                []string `json:"tags"`
				ProjectID           string   `json:"project_id"`
				ProjectTitle        string   `json:"project_title"`
				RoleName            string   `json:"role_name"`
				ShotIndex           int      `json:"shot_index"`
				SaveToGallery       *bool    `json:"save_to_gallery"`
				SaveToVault         bool     `json:"save_to_vault"`
				CollectionID        string   `json:"collection_id"`
				CollectionName      string   `json:"collection_name"`
				Title               string   `json:"title"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			if strings.TrimSpace(p.Prompt) == "" {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "prompt is required")
			}
			if strings.TrimSpace(p.Model) == "" {
				p.Model = "gpt-image-1"
			}
			if strings.TrimSpace(p.Size) == "" {
				p.Size = "1024x1024"
			}

			var sources []editImageInput
			stdClient := bogdanfinn.NewStdClient()
			for _, u := range p.ReferenceURLs {
				item, ok, err := imageEditConvertURLWithRuntime(stdClient, imgH.runtime, u)
				if err != nil {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "invalid reference_url %q: %v", u, err)
				}
				if ok && len(item.Data) > 0 {
					sources = append(sources, item)
				}
			}
			for _, lp := range p.ReferenceLocalPaths {
				data, mt, fname, err := readLocalAssetFile(lp)
				if err != nil {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "invalid reference_local_path %q: %v", lp, err)
				}
				sources = append(sources, editImageInput{Data: data, Filename: fname, ContentType: mt})
			}
			for _, aid := range p.ReferenceAssetIDs {
				item, err := h.resolveEditInputFromVaultAsset(ctx, aid)
				if err != nil {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
				}
				sources = append(sources, item)
			}
			for _, gid := range p.ReferenceGalleryIDs {
				if h.deps.Gallery == nil {
					return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "gallery handler not initialized")
				}
				work, ok := h.deps.Gallery.GetWorkByID(gid)
				if !ok || work == nil {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "gallery work %q not found", gid)
				}
				var item editImageInput
				if len(work.BlobData) > 0 {
					item = editImageInput{Data: work.BlobData, Filename: gid + ".png", ContentType: firstNonEmptyString(work.MimeType, "image/png")}
				} else if data, mt, fname, loaded := LoadLocalImageAsset(work.URL, h.deps.Gallery.storageEngine, h.deps.Gallery.db); loaded && len(data) > 0 {
					item = editImageInput{Data: data, Filename: fname, ContentType: mt}
				} else {
					conv, okConv, cErr := imageEditConvertURLWithRuntime(stdClient, imgH.runtime, work.URL)
					if cErr != nil || !okConv || len(conv.Data) == 0 {
						return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "load gallery work %q image failed", gid)
					}
					item = conv
				}
				sources = append(sources, item)
			}

			if len(sources) == 0 {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "at least one reference image (reference_urls / reference_local_paths / reference_asset_ids / reference_gallery_ids) is required")
			}

			saveToGallery := true
			if p.SaveToGallery != nil {
				saveToGallery = *p.SaveToGallery
			}

			imgURL, b64, usedModel, err := imgH.EditImageData(ctx, p.Prompt, p.Model, p.Size, sources)
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			if usedModel == "" {
				usedModel = p.Model
			}
			res, pErr := h.persistGeneratedImageResult(
				ctx, p.Prompt, usedModel, p.Size, "edits", p.Category, p.Tags,
				p.ProjectID, p.ProjectTitle, p.RoleName, p.ShotIndex,
				imgURL, b64, saveToGallery, p.SaveToVault, p.CollectionID, p.CollectionName, p.Title,
			)
			if pErr != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", pErr)
			}
			res["references_count"] = len(sources)
			return res, nil
		},
	})
}

func (h *MCPHandler) bindVaultAssetToDramaNode(
	ctx context.Context,
	vaultAssetID string,
	bind *struct {
		ProjectID string `json:"project_id"`
		NodeKey   string `json:"node_key"`
		Kind      string `json:"kind"`
		EntityID  string `json:"entity_id"`
		Lock      bool   `json:"lock"`
	},
) (bool, map[string]interface{}, error) {
	if bind == nil || strings.TrimSpace(bind.ProjectID) == "" || h.deps.Drama == nil {
		return false, nil, nil
	}
	nodeKey := strings.TrimSpace(bind.NodeKey)
	if nodeKey == "" && strings.TrimSpace(bind.EntityID) != "" {
		eid := strings.TrimSpace(bind.EntityID)
		switch strings.ToLower(strings.TrimSpace(bind.Kind)) {
		case "character", "portrait":
			nodeKey = drama.PortraitNodeKey(eid)
		case "scene":
			nodeKey = drama.SceneNodeKey(eid)
		case "prop":
			nodeKey = drama.PropNodeKey(eid)
		case "keyframe", "shot":
			nodeKey = drama.KeyframeNodeKey(eid)
		}
	}
	if nodeKey == "" {
		return false, nil, fmt.Errorf("bind_to_drama requires node_key or kind+entity_id")
	}
	proj, _, err := h.deps.Drama.SelectProjectAssetInternal(ctx, bind.ProjectID, nodeKey, "", "", vaultAssetID, bind.Lock)
	if err != nil {
		return false, nil, err
	}
	return true, map[string]interface{}{
		"project_id": proj.ID,
		"node_key":   nodeKey,
		"revision":   proj.Revision,
		"locked":     bind.Lock,
	}, nil
}

func (h *MCPHandler) handleStudioAssetVaultTool(ctx context.Context, args json.RawMessage) (interface{}, error) {
	assets := h.deps.Assets
	if assets == nil {
		return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "asset vault handler not initialized")
	}
	var p struct {
		Action         string               `json:"action"`
		ID             string               `json:"id"`
		Type           string               `json:"type"`
		SubType        string               `json:"sub_type"`
		Title          string               `json:"title"`
		Description    string               `json:"description"`
		Content        string               `json:"content"`
		NegativePrompt string               `json:"negative_prompt"`
		VariablesJSON  string               `json:"variables_json"`
		MetaJSON       string               `json:"meta_json"`
		CollectionID   string               `json:"collection_id"`
		CollectionName string               `json:"collection_name"`
		Name           string               `json:"name"`
		Tags           []string             `json:"tags"`
		URL            string               `json:"url"`
		LocalPath      string               `json:"local_path"`
		ImageBase64    string               `json:"image_base64"`
		B64JSON        string               `json:"b64_json"`
		GalleryWorkID  string               `json:"gallery_work_id"`
		SubImages      []AssetSubImageInput `json:"sub_images"`
		BindToDrama    *struct {
			ProjectID string `json:"project_id"`
			NodeKey   string `json:"node_key"`
			Kind      string `json:"kind"`
			EntityID  string `json:"entity_id"`
			Lock      bool   `json:"lock"`
		} `json:"bind_to_drama"`
		ScopeKey        string   `json:"scope_key"`
		SeriesID        string   `json:"series_id"`
		ProjectID       string   `json:"project_id"`
		EpisodeID       string   `json:"episode_id"`
		EpisodeNumber   int      `json:"episode_number"`
		BatchID         string   `json:"batch_id"`
		AccountID       string   `json:"account_id"`
		VaultAssetIDs   []string `json:"vault_asset_ids"`
		IncludeManifest *bool    `json:"include_manifest"`
		Query           string   `json:"query"`
		Pinned          *bool    `json:"pinned"`
		Favorite        *bool    `json:"favorite"`
		Limit           int      `json:"limit"`
		Confirm         bool     `json:"confirm"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
	}
	switch p.Action {
	case "list", "search":
		q := url.Values{}
		if p.Query != "" {
			q.Set("q", p.Query)
		}
		if p.Type != "" {
			q.Set("type", p.Type)
		}
		if p.SubType != "" {
			q.Set("sub_type", p.SubType)
		}
		if p.CollectionID != "" {
			q.Set("collection_id", p.CollectionID)
		}
		if p.Pinned != nil && *p.Pinned {
			q.Set("pinned", "true")
		}
		if p.Favorite != nil && *p.Favorite {
			q.Set("favorite", "true")
		}
		if p.Limit > 0 {
			q.Set("page_size", fmt.Sprintf("%d", p.Limit))
		}
		return invokeGinJSON(ctx, assets.ListAssets, http.MethodGet, "/admin/api/v1/assets", nil, q, nil)
	case "get":
		if strings.TrimSpace(p.ID) == "" {
			return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "id is required")
		}
		res, gErr := invokeGinJSON(ctx, assets.GetAsset, http.MethodGet, "/admin/api/v1/assets/"+p.ID, gin.Params{{Key: "id", Value: p.ID}}, nil, nil)
		if gErr != nil {
			return nil, gErr
		}
		if resMap, ok := res.(map[string]interface{}); ok {
			if store := db.NewMuseStore(assets.db); store != nil {
				if cnt, cErr := store.CountSyncedAccountsByVaultAssetID(p.ID); cErr == nil {
					resMap["muse_synced_accounts_count"] = cnt
				}
			}
		}
		return res, nil
	case "create":
		res, dup, err := assets.UpsertAssetWithSubImages(ctx, h.deps.Gallery, AssetVaultUpsertInput{
			Type:           p.Type,
			SubType:        p.SubType,
			Title:          p.Title,
			Description:    p.Description,
			Content:        p.Content,
			NegativePrompt: p.NegativePrompt,
			VariablesJSON:  p.VariablesJSON,
			MetaJSON:       p.MetaJSON,
			CollectionID:   p.CollectionID,
			CollectionName: p.CollectionName,
			Tags:           p.Tags,
			Pinned:         p.Pinned,
			Favorite:       p.Favorite,
			Source:         "copilot",
			URL:            p.URL,
			LocalPath:      p.LocalPath,
			ImageBase64:    p.ImageBase64,
			B64JSON:        p.B64JSON,
			GalleryWorkID:  p.GalleryWorkID,
			SubImages:      p.SubImages,
		})
		if err != nil {
			return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
		}
		out := map[string]interface{}{
			"asset":        res,
			"url":          firstNonEmptyString(res.URL, res.CoverURL),
			"deduplicated": dup,
		}
		if bound, info, bErr := h.bindVaultAssetToDramaNode(ctx, res.ID, p.BindToDrama); bErr != nil {
			return nil, mcp.ErrorWithCode(mcp.CodeToolError, "asset created (%s) but bind_to_drama failed: %v", res.ID, bErr)
		} else if bound {
			out["drama_bound"] = info
		}
		return out, nil
	case "fetch_url":
		if strings.TrimSpace(p.URL) == "" {
			return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "url is required")
		}
		body := map[string]interface{}{
			"url":           p.URL,
			"type":          p.Type,
			"sub_type":      p.SubType,
			"title":         p.Title,
			"description":   p.Description,
			"collection_id": p.CollectionID,
			"tags":          p.Tags,
		}
		return invokeGinJSON(ctx, assets.FetchURLAsset, http.MethodPost, "/admin/api/v1/assets/fetch-url", nil, nil, body)
	case "update":
		if strings.TrimSpace(p.ID) == "" {
			return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "id is required")
		}
		res, err := assets.UpdateAssetWithMedia(ctx, h.deps.Gallery, p.ID, AssetVaultUpsertInput{
			Type:           p.Type,
			SubType:        p.SubType,
			Title:          p.Title,
			Description:    p.Description,
			Content:        p.Content,
			NegativePrompt: p.NegativePrompt,
			VariablesJSON:  p.VariablesJSON,
			MetaJSON:       p.MetaJSON,
			CollectionID:   p.CollectionID,
			CollectionName: p.CollectionName,
			Tags:           p.Tags,
			Pinned:         p.Pinned,
			Favorite:       p.Favorite,
			URL:            p.URL,
			LocalPath:      p.LocalPath,
			ImageBase64:    p.ImageBase64,
			B64JSON:        p.B64JSON,
			GalleryWorkID:  p.GalleryWorkID,
			SubImages:      p.SubImages,
		})
		if err != nil {
			return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
		}
		out := map[string]interface{}{
			"asset": res,
			"url":   firstNonEmptyString(res.URL, res.CoverURL),
		}
		if bound, info, bErr := h.bindVaultAssetToDramaNode(ctx, res.ID, p.BindToDrama); bErr != nil {
			return nil, mcp.ErrorWithCode(mcp.CodeToolError, "asset updated (%s) but bind_to_drama failed: %v", res.ID, bErr)
		} else if bound {
			out["drama_bound"] = info
		}
		return out, nil
	case "delete":
		if strings.TrimSpace(p.ID) == "" {
			return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "id is required")
		}
		if err := mcp.RequireConfirm(p.Confirm, "studio_asset_vault:delete:"+p.ID); err != nil {
			return nil, err
		}
		return invokeGinJSON(ctx, assets.DeleteAsset, http.MethodDelete, "/admin/api/v1/assets/"+p.ID, gin.Params{{Key: "id", Value: p.ID}}, nil, nil)
	case "list_collections":
		return invokeGinJSON(ctx, assets.ListCollections, http.MethodGet, "/admin/api/v1/asset-collections", nil, nil, nil)
	case "create_collection":
		return invokeGinJSON(ctx, assets.CreateCollection, http.MethodPost, "/admin/api/v1/asset-collections", nil, nil, map[string]interface{}{
			"name":        firstNonEmptyString(p.Name, p.Title),
			"description": p.Description,
		})
	case "sync_to_muse_workspace":
		muse := h.resolveMetaMuseProvider()
		if muse == nil {
			return nil, mcp.ErrorWithCode(mcp.CodeToolError, "meta_muse provider not initialized")
		}
		acctID := strings.TrimSpace(p.AccountID)
		if acctID == "" {
			snaps := muse.ListAccounts("", "active", "")
			if len(snaps) > 0 {
				acctID = snaps[0].ID
			}
		}
		if acctID == "" {
			return nil, mcp.ErrorWithCode(mcp.CodeToolError, "no active meta_muse account available")
		}
		assetIDs := append([]string(nil), p.VaultAssetIDs...)
		if strings.TrimSpace(p.ID) != "" {
			assetIDs = append(assetIDs, strings.TrimSpace(p.ID))
		}
		projTitle, hSeriesID, hEpisodeID, hEpNum := hydrateScopeFromDramaProject(p.ProjectID, p.SeriesID, p.EpisodeID, p.EpisodeNumber)
		syncRes, sErr := muse.SyncMuseWorkspaceAssets(ctx, acctID, provider.MuseSyncRequest{
			ScopeKey:        p.ScopeKey,
			SeriesID:        hSeriesID,
			ProjectID:       p.ProjectID,
			ProjectTitle:    projTitle,
			EpisodeID:       hEpisodeID,
			EpisodeNumber:   hEpNum,
			BatchID:         p.BatchID,
			CollectionID:    p.CollectionID,
			VaultAssetIDs:   assetIDs,
			IncludeManifest: p.IncludeManifest,
		})
		if sErr != nil {
			return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", sErr)
		}
		return syncRes, nil
	default:
		return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "unknown action: %s", p.Action)
	}
}

func (h *MCPHandler) resolveMetaMuseProvider() *provider.MetaMuseProvider {
	if h == nil {
		return nil
	}
	if h.deps.Video != nil {
		if mp := h.deps.Video.getMetaMuseProvider(); mp != nil {
			return mp
		}
	}
	if h.deps.Admin != nil && h.deps.Admin.registry != nil {
		if raw, ok := h.deps.Admin.registry.Get("meta_muse"); ok {
			if mp, ok := raw.(*provider.MetaMuseProvider); ok {
				return mp
			}
		}
	}
	return nil
}

func (h *MCPHandler) handleStudioVideoMuseSession(
	ctx context.Context,
	video *VideoHandler,
	accountID, preferredAccountID, scopeKey, seriesID, projectID, episodeID string,
	episodeNumber int,
	shotID, batchID, rootTaskID, workspaceDir string,
	workspaceRefs, requiredVaultAssetIDs []string,
	createSideChat, forceNew, refreshRemote bool,
) (interface{}, error) {
	projTitle, hSeriesID, hEpisodeID, hEpNum := hydrateScopeFromDramaProject(projectID, seriesID, episodeID, episodeNumber)
	scope := provider.ResolveMuseScope(provider.MuseScopeInput{
		ScopeKey:      scopeKey,
		SeriesID:      hSeriesID,
		ProjectID:     projectID,
		ProjectTitle:  projTitle,
		EpisodeID:     hEpisodeID,
		EpisodeNumber: hEpNum,
		ShotID:        shotID,
		BatchID:       batchID,
		RootTaskID:    rootTaskID,
		WorkspaceDir:  workspaceDir,
	})
	store := db.NewMuseStore(db.GetDB())
	var bindingsRes *provider.MuseBindingsQueryResult
	var manifestRec *db.MuseWorkspaceManifestRecord
	var wsFiles *provider.MuseWorkspaceListResult
	var createdSideChat *provider.MuseCreateSideChatResult

	muse := h.resolveMetaMuseProvider()
	targetAcct := firstNonEmptyString(strings.TrimSpace(accountID), strings.TrimSpace(preferredAccountID))
	if targetAcct == "" && store != nil {
		if m, mErr := store.FindLatestActiveMasterByScope(scope.ScopeKey); mErr == nil && m != nil {
			targetAcct = m.AccountID
		}
	}
	if targetAcct == "" && muse != nil {
		if snaps := muse.ListAccounts("", "active", ""); len(snaps) > 0 {
			targetAcct = snaps[0].ID
		}
	}

	if muse != nil && targetAcct != "" {
		if createSideChat {
			scRes, err := muse.CreateMuseSideChat(ctx, targetAcct, provider.MuseCreateSideChatRequest{
				ScopeType:             scope.ScopeType,
				ScopeKey:              scope.ScopeKey,
				SeriesID:              scope.SeriesID,
				ProjectID:             scope.ProjectID,
				EpisodeID:             scope.EpisodeID,
				EpisodeNumber:         episodeNumber,
				ShotID:                shotID,
				BatchID:               scope.BatchID,
				RootTaskID:            scope.RootTaskID,
				WorkspaceDir:          scope.WorkspaceDir,
				WorkspaceRefs:         workspaceRefs,
				RequiredVaultAssetIDs: requiredVaultAssetIDs,
				ForceNew:              forceNew,
			})
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			createdSideChat = scRes
		}
		if bRes, err := muse.ListMuseBindings(ctx, targetAcct, db.MuseBindingFilter{
			ScopeKey:        scope.ScopeKey,
			ShotID:          strings.TrimSpace(shotID),
			IncludeArchived: true,
		}); err == nil {
			bindingsRes = bRes
		}
		if refreshRemote {
			if fRes, err := muse.ListMuseWorkspaceFiles(ctx, targetAcct, scope.ScopeKey, scope.WorkspaceDir); err == nil {
				wsFiles = fRes
			}
		}
	} else if store != nil {
		all, _ := store.ListBindings(db.MuseBindingFilter{
			ScopeKey:        scope.ScopeKey,
			IncludeArchived: true,
		})
		bindingsRes = &provider.MuseBindingsQueryResult{
			ScopeKey:     scope.ScopeKey,
			WorkspaceDir: scope.WorkspaceDir,
			SideChats:    all,
		}
	}

	if store != nil {
		manifestRec, _ = store.GetManifest(scope.ScopeKey)
		if wsFiles == nil {
			cached, _ := store.ListSyncCacheByWorkspaceDir(targetAcct, scope.WorkspaceDir)
			files := make([]provider.MuseWorkspaceFile, 0, len(cached)+1)
			if manifestRec != nil {
				files = append(files, provider.MuseWorkspaceFile{
					Path:       manifestRec.ManifestPath,
					SandboxURI: provider.ToSandboxWorkspaceURI(manifestRec.ManifestPath),
					Name:       "manifest.md",
					Group:      "manifest",
					Size:       int64(len(manifestRec.ContentMD)),
					Source:     "manifest_db",
				})
			}
			for _, c := range cached {
				files = append(files, provider.MuseWorkspaceFile{
					Path:         c.WorkspacePath,
					SandboxURI:   provider.ToSandboxWorkspaceURI(c.WorkspacePath),
					Name:         filepath.Base(c.WorkspacePath),
					Group:        provider.ClassifyMuseWorkspaceGroup(scope.WorkspaceDir, c.WorkspacePath),
					Size:         c.FileSize,
					Synced:       c.Status == "synced",
					VaultAssetID: c.VaultAssetID,
					Source:       "sync_cache",
				})
			}
			mVer := 0
			if manifestRec != nil {
				mVer = manifestRec.Version
			}
			wsFiles = &provider.MuseWorkspaceListResult{
				WorkspaceDir:    scope.WorkspaceDir,
				SandboxDir:      scope.SandboxWorkspaceDir(),
				Source:          provider.MuseWorkspaceSourceVirtualCache,
				ManifestVersion: mVer,
				Files:           files,
			}
		}
	}

	return map[string]interface{}{
		"scope":            scope,
		"account_id":       targetAcct,
		"bindings":         bindingsRes,
		"manifest":         manifestRec,
		"workspace_files":  wsFiles,
		"created_sidechat": createdSideChat,
	}, nil
}
