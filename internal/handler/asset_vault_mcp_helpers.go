package handler

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-web-free/internal/db"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/storage"

	"github.com/google/uuid"
)

// AssetSubImageInput 描述复合资产中的单张子图（支持 URL、本地文件路径、Base64 或画廊作品 ID）。
type AssetSubImageInput struct {
	AssetID       string   `json:"asset_id,omitempty"`
	Title         string   `json:"title,omitempty"`
	SubType       string   `json:"sub_type,omitempty"` // anchor_full | face_close | side_view | back_view | scene_ref | prop_ref
	URL           string   `json:"url,omitempty"`
	LocalPath     string   `json:"local_path,omitempty"`
	ImageBase64   string   `json:"image_base64,omitempty"`
	B64JSON       string   `json:"b64_json,omitempty"`
	GalleryWorkID string   `json:"gallery_work_id,omitempty"`
	MimeType      string   `json:"mime_type,omitempty"`
	IsCover       bool     `json:"is_cover,omitempty"`
	Tags          []string `json:"tags,omitempty"`
}

// AssetVaultUpsertInput 统一的资产创建/更新输入（供 MCP studio_asset_vault 与短剧自动沉淀复用）。
type AssetVaultUpsertInput struct {
	ID             string               `json:"id,omitempty"`
	Type           string               `json:"type,omitempty"`
	SubType        string               `json:"sub_type,omitempty"`
	Title          string               `json:"title,omitempty"`
	Description    string               `json:"description,omitempty"`
	Content        string               `json:"content,omitempty"`
	ContentZH      string               `json:"content_zh,omitempty"`
	NegativePrompt string               `json:"negative_prompt,omitempty"`
	VariablesJSON  string               `json:"variables_json,omitempty"`
	MetaJSON       string               `json:"meta_json,omitempty"`
	CollectionID   string               `json:"collection_id,omitempty"`
	CollectionName string               `json:"collection_name,omitempty"`
	ParentAssetID  string               `json:"parent_asset_id,omitempty"`
	GroupID        string               `json:"group_id,omitempty"`
	CoverURL       string               `json:"cover_url,omitempty"`
	Tags           []string             `json:"tags,omitempty"`
	Pinned         *bool                `json:"pinned,omitempty"`
	Favorite       *bool                `json:"favorite,omitempty"`
	Source         string               `json:"source,omitempty"`
	SourceRefID    string               `json:"source_ref_id,omitempty"`
	SourceURL      string               `json:"source_url,omitempty"`
	URL            string               `json:"url,omitempty"`
	LocalPath      string               `json:"local_path,omitempty"`
	ImageBase64    string               `json:"image_base64,omitempty"`
	B64JSON        string               `json:"b64_json,omitempty"`
	GalleryWorkID  string               `json:"gallery_work_id,omitempty"`
	MimeType       string               `json:"mime_type,omitempty"`
	SubImages      []AssetSubImageInput `json:"sub_images,omitempty"`
}

func readLocalAssetFile(localPath string) ([]byte, string, string, error) {
	trimmed := strings.TrimSpace(localPath)
	if trimmed == "" {
		return nil, "", "", fmt.Errorf("empty local_path")
	}
	abs, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return nil, "", "", fmt.Errorf("invalid local_path: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, "", "", fmt.Errorf("stat local_path %q: %w", abs, err)
	}
	if info.IsDir() {
		return nil, "", "", fmt.Errorf("local_path %q is a directory", abs)
	}
	if info.Size() == 0 {
		return nil, "", "", fmt.Errorf("local_path %q is empty", abs)
	}
	if info.Size() > maxAssetUploadBytes {
		return nil, "", "", fmt.Errorf("local_path %q exceeds 50MB limit", abs)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, "", "", fmt.Errorf("read local_path %q: %w", abs, err)
	}
	mimeType := mime.TypeByExtension(filepath.Ext(abs))
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	return data, mimeType, filepath.Base(abs), nil
}

func (h *AssetVaultHandler) resolveGalleryWorkSource(gallery *GalleryHandler, workID string) (data []byte, mimeType, url, title, prompt string, err error) {
	cleanID := strings.TrimSpace(workID)
	if cleanID == "" {
		return nil, "", "", "", "", fmt.Errorf("empty gallery_work_id")
	}
	var work *db.GalleryWork
	if gallery != nil {
		if w, ok := gallery.GetWorkByID(cleanID); ok {
			work = w
		}
	}
	if work == nil && h.db != nil {
		var row db.GalleryWork
		if qErr := h.db.First(&row, "id = ?", cleanID).Error; qErr == nil {
			work = &row
		}
	}
	if work == nil {
		return nil, "", "", "", "", fmt.Errorf("gallery work %q not found", cleanID)
	}
	url = work.URL
	mimeType = work.MimeType
	title = work.RoleName
	if title == "" {
		title = work.Prompt
	}
	prompt = work.Prompt
	if len(work.BlobData) > 0 {
		data = work.BlobData
	} else if strings.HasPrefix(work.URL, "/storage/") {
		if loaded, mt, _, ok := LoadLocalImageAsset(work.URL, h.storageEngine, h.db); ok && len(loaded) > 0 {
			data = loaded
			if mimeType == "" {
				mimeType = mt
			}
		}
	}
	return data, mimeType, url, title, prompt, nil
}

// EnsureCollectionInternal 按 ID 或名称查找或自动创建资产合集。
func (h *AssetVaultHandler) EnsureCollectionInternal(ctx context.Context, collectionID, collectionName, description string) (*db.AssetCollection, error) {
	cid := strings.TrimSpace(collectionID)
	cname := strings.TrimSpace(collectionName)
	if cid == "" && cname == "" {
		return nil, fmt.Errorf("collection_id or collection_name is required")
	}

	cols, err := h.listCollectionsInternal()
	if err == nil {
		for _, col := range cols {
			if cid != "" && col.ID == cid {
				cp := col.AssetCollection
				return &cp, nil
			}
			if cname != "" && strings.EqualFold(strings.TrimSpace(col.Name), cname) {
				cp := col.AssetCollection
				return &cp, nil
			}
		}
	}

	if cid == "" {
		cid = "col-" + uuid.NewString()[:8]
	}
	if cname == "" {
		cname = cid
	}
	now := time.Now().UTC()
	col := db.AssetCollection{
		ID:          cid,
		Name:        cname,
		Description: strings.TrimSpace(description),
		Color:       "zinc",
		Icon:        "folder",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if h.db == nil {
		h.mu.Lock()
		h.memCollections[col.ID] = col
		h.mu.Unlock()
		return &col, nil
	}
	if err := h.db.Create(&col).Error; err != nil {
		return nil, err
	}
	return &col, nil
}

func (h *AssetVaultHandler) resolveMediaInputs(ctx context.Context, gallery *GalleryHandler, rawURL, localPath, b64A, b64B, galleryWorkID, hintMime string) (binaryData []byte, mimeType, cleanURL, filename string, err error) {
	mimeType = strings.TrimSpace(hintMime)
	if lp := strings.TrimSpace(localPath); lp != "" {
		data, mt, fname, rErr := readLocalAssetFile(lp)
		if rErr != nil {
			return nil, "", "", "", rErr
		}
		if mimeType == "" {
			mimeType = mt
		}
		return data, mimeType, "", fname, nil
	}
	b64Input := firstNonEmptyString(strings.TrimSpace(b64A), strings.TrimSpace(b64B))
	if b64Input != "" || strings.HasPrefix(strings.TrimSpace(rawURL), "data:") {
		data, mt := decodeBase64OrDataURL(b64Input, rawURL, mimeType)
		if len(data) == 0 {
			return nil, "", "", "", fmt.Errorf("invalid image_base64 / data URL")
		}
		return data, mt, "", "", nil
	}
	if wid := strings.TrimSpace(galleryWorkID); wid != "" {
		data, mt, wURL, _, _, gErr := h.resolveGalleryWorkSource(gallery, wid)
		if gErr != nil {
			return nil, "", "", "", gErr
		}
		if mimeType == "" {
			mimeType = mt
		}
		return data, mimeType, wURL, "", nil
	}
	return nil, mimeType, strings.TrimSpace(rawURL), "", nil
}

// UpsertAssetWithSubImages 创建结构化资产（支持 local_path / image_base64 / gallery_work_id / sub_images 复合图组）。
func (h *AssetVaultHandler) UpsertAssetWithSubImages(ctx context.Context, gallery *GalleryHandler, in AssetVaultUpsertInput) (*UserAssetResponse, bool, error) {
	colID := strings.TrimSpace(in.CollectionID)
	if colID == "" && strings.TrimSpace(in.CollectionName) != "" {
		if col, cErr := h.EnsureCollectionInternal(ctx, "", in.CollectionName, ""); cErr == nil && col != nil {
			colID = col.ID
		}
	}

	assetType := normalizeAssetType(in.Type)
	binaryData, mimeType, cleanURL, fname, err := h.resolveMediaInputs(ctx, gallery, in.URL, in.LocalPath, in.ImageBase64, in.B64JSON, in.GalleryWorkID, in.MimeType)
	if err != nil {
		return nil, false, err
	}
	if in.Type == "" && len(binaryData) > 0 && fname != "" {
		assetType = inferAssetTypeFromMime(mimeType, fname)
	}

	title := strings.TrimSpace(in.Title)
	if title == "" && fname != "" {
		title = strings.TrimSuffix(fname, filepath.Ext(fname))
	}
	if assetType != "prompt" && assetType != "text" && assetType != "character" && assetType != "scene" && assetType != "prop" && len(binaryData) == 0 && cleanURL == "" && strings.TrimSpace(in.Content) == "" && len(in.SubImages) == 0 {
		return nil, false, fmt.Errorf("media asset requires url, local_path, image_base64, gallery_work_id or content")
	}

	isFav := true
	if in.Favorite != nil {
		isFav = *in.Favorite
	}
	isPinned := false
	if in.Pinned != nil {
		isPinned = *in.Pinned
	}
	groupID := strings.TrimSpace(in.GroupID)
	if groupID == "" && len(in.SubImages) > 0 {
		groupID = "grp-" + uuid.NewString()[:10]
	}

	asset := db.UserAsset{
		ID:             strings.TrimSpace(in.ID),
		Type:           assetType,
		SubType:        strings.TrimSpace(in.SubType),
		Title:          title,
		Description:    strings.TrimSpace(in.Description),
		Content:        in.Content,
		ContentZH:      in.ContentZH,
		NegativePrompt: in.NegativePrompt,
		VariablesJSON:  strings.TrimSpace(in.VariablesJSON),
		MetaJSON:       strings.TrimSpace(in.MetaJSON),
		CollectionID:   colID,
		ParentAssetID:  strings.TrimSpace(in.ParentAssetID),
		GroupID:        groupID,
		CoverURL:       strings.TrimSpace(in.CoverURL),
		Tags:           in.Tags,
		IsPinned:       isPinned,
		IsFavorite:     isFav,
		Source:         firstNonEmptyString(strings.TrimSpace(in.Source), "copilot"),
		SourceRefID:    strings.TrimSpace(in.SourceRefID),
		SourceURL:      strings.TrimSpace(in.SourceURL),
		URL:            cleanURL,
		MimeType:       mimeType,
	}

	saved, dup, err := h.saveAssetRecord(ctx, asset, binaryData, true)
	if err != nil {
		return nil, false, err
	}

	if len(in.SubImages) > 0 {
		chosenCover := saved.CoverURL
		if chosenCover == "" && saved.URL != "" && (saved.Type == "image" || strings.HasPrefix(saved.MimeType, "image/")) {
			chosenCover = firstNonEmptyString(saved.ThumbURL, saved.URL)
		}
		for idx, sub := range in.SubImages {
			if strings.TrimSpace(sub.AssetID) != "" {
				linked, lErr := h.linkExistingAssetAsChild(strings.TrimSpace(sub.AssetID), saved.ID, groupID)
				if lErr == nil && linked != nil {
					imgURL := firstNonEmptyString(linked.ThumbURL, linked.URL)
					if sub.IsCover && imgURL != "" {
						chosenCover = imgURL
					} else if chosenCover == "" && imgURL != "" {
						chosenCover = imgURL
					}
				}
				continue
			}
			sBin, sMime, sURL, sFname, sErr := h.resolveMediaInputs(ctx, gallery, sub.URL, sub.LocalPath, sub.ImageBase64, sub.B64JSON, sub.GalleryWorkID, sub.MimeType)
			if sErr != nil {
				return nil, dup, fmt.Errorf("sub_images[%d]: %w", idx, sErr)
			}
			subTitle := strings.TrimSpace(sub.Title)
			if subTitle == "" {
				if sFname != "" {
					subTitle = strings.TrimSuffix(sFname, filepath.Ext(sFname))
				} else {
					subTitle = fmt.Sprintf("%s · 视图 %d", saved.Title, idx+1)
				}
			}
			tags := normalizeGalleryTags(append(append([]string(nil), saved.Tags...), sub.Tags...))
			child := db.UserAsset{
				Type:          "image",
				SubType:       firstNonEmptyString(strings.TrimSpace(sub.SubType), "reference"),
				Title:         subTitle,
				Content:       saved.Content,
				CollectionID:  saved.CollectionID,
				ParentAssetID: saved.ID,
				GroupID:       groupID,
				Tags:          tags,
				IsFavorite:    true,
				Source:        "bundle_attachment",
				SourceURL:     sURL,
				URL:           sURL,
				MimeType:      sMime,
			}
			if len(sBin) > 0 {
				child.URL = ""
			}
			savedChild, _, saveErr := h.saveAssetRecord(ctx, child, sBin, true)
			if saveErr != nil {
				return nil, dup, fmt.Errorf("save sub_images[%d]: %w", idx, saveErr)
			}
			if savedChild.ParentAssetID == "" {
				_, _ = h.linkExistingAssetAsChild(savedChild.ID, saved.ID, groupID)
			}
			imgURL := firstNonEmptyString(savedChild.ThumbURL, savedChild.URL)
			if sub.IsCover && imgURL != "" {
				chosenCover = imgURL
			} else if chosenCover == "" && imgURL != "" {
				chosenCover = imgURL
			}
		}
		if chosenCover != "" && chosenCover != saved.CoverURL {
			saved.CoverURL = chosenCover
			h.updateAssetCoverAndGroup(saved.ID, chosenCover, groupID)
		}
	}

	enriched := h.enrichSingleAsset(*saved)
	return &enriched, dup, nil
}

// UpdateAssetWithMedia 更新资产，同时支持替换本地文件/Base64/画廊引用与追加 sub_images。
func (h *AssetVaultHandler) UpdateAssetWithMedia(ctx context.Context, gallery *GalleryHandler, id string, in AssetVaultUpsertInput) (*UserAssetResponse, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return nil, fmt.Errorf("id is required")
	}

	var cur *db.UserAsset
	if h.db == nil {
		h.mu.RLock()
		if a, ok := h.memAssets[cleanID]; ok {
			cp := a
			cur = &cp
		}
		h.mu.RUnlock()
	} else {
		var row db.UserAsset
		if err := h.db.Omit("blob_data").First(&row, "id = ?", cleanID).Error; err == nil {
			cur = &row
		}
	}
	if cur == nil {
		return nil, fmt.Errorf("asset not found: %s", cleanID)
	}

	if in.Type != nilString() && strings.TrimSpace(in.Type) != "" {
		cur.Type = normalizeAssetType(in.Type)
	}
	if strings.TrimSpace(in.SubType) != "" {
		cur.SubType = strings.TrimSpace(in.SubType)
	}
	if strings.TrimSpace(in.Title) != "" {
		cur.Title = strings.TrimSpace(in.Title)
	}
	if in.Description != "" {
		cur.Description = strings.TrimSpace(in.Description)
	}
	if in.Content != "" {
		cur.Content = in.Content
	}
	if in.ContentZH != "" {
		cur.ContentZH = in.ContentZH
	}
	if in.NegativePrompt != "" {
		cur.NegativePrompt = in.NegativePrompt
	}
	if in.VariablesJSON != "" {
		cur.VariablesJSON = strings.TrimSpace(in.VariablesJSON)
	}
	if in.MetaJSON != "" {
		cur.MetaJSON = strings.TrimSpace(in.MetaJSON)
	}
	if strings.TrimSpace(in.CollectionID) != "" {
		cur.CollectionID = strings.TrimSpace(in.CollectionID)
	} else if strings.TrimSpace(in.CollectionName) != "" {
		if col, cErr := h.EnsureCollectionInternal(ctx, "", in.CollectionName, ""); cErr == nil && col != nil {
			cur.CollectionID = col.ID
		}
	}
	if in.Tags != nil {
		cur.Tags = normalizeGalleryTags(in.Tags)
	}
	if in.Pinned != nil {
		cur.IsPinned = *in.Pinned
	}
	if in.Favorite != nil {
		cur.IsFavorite = *in.Favorite
	}
	if strings.TrimSpace(in.CoverURL) != "" {
		cur.CoverURL = strings.TrimSpace(in.CoverURL)
	}

	hasMediaOverride := strings.TrimSpace(in.LocalPath) != "" ||
		strings.TrimSpace(in.ImageBase64) != "" ||
		strings.TrimSpace(in.B64JSON) != "" ||
		strings.TrimSpace(in.GalleryWorkID) != "" ||
		strings.TrimSpace(in.URL) != ""
	if hasMediaOverride {
		binData, mt, cleanURL, _, rErr := h.resolveMediaInputs(ctx, gallery, in.URL, in.LocalPath, in.ImageBase64, in.B64JSON, in.GalleryWorkID, in.MimeType)
		if rErr != nil {
			return nil, rErr
		}
		if len(binData) > 0 {
			if mt == "" {
				mt = http.DetectContentType(binData)
			}
			savedURL, savedPath, st := h.persistBinaryForAsset(ctx, cur.ID, cur.Type, mt, binData)
			cur.URL = savedURL
			cur.FilePath = savedPath
			cur.StorageType = st
			cur.FileSize = int64(len(binData))
			cur.MimeType = mt
			cur.ThumbURL = buildThumbURL(cur.Type, savedURL)
			if cur.CoverURL == "" && (cur.Type == "image" || strings.HasPrefix(mt, "image/")) {
				cur.CoverURL = firstNonEmptyString(cur.ThumbURL, cur.URL)
			}
			if st == "blob" || st == "memory" {
				cur.BlobData = append([]byte(nil), binData...)
			}
		} else if cleanURL != "" {
			cur.URL = cleanURL
			cur.ThumbURL = buildThumbURL(cur.Type, cleanURL)
			if cur.CoverURL == "" {
				cur.CoverURL = firstNonEmptyString(cur.ThumbURL, cur.URL)
			}
		}
	}

	cur.UpdatedAt = time.Now().UTC()
	if h.db == nil {
		h.mu.Lock()
		h.memAssets[cur.ID] = *cur
		h.mu.Unlock()
	} else {
		if err := h.db.Omit("blob_data").Save(cur).Error; err != nil {
			return nil, err
		}
		if len(cur.BlobData) > 0 {
			_ = h.db.Model(&db.UserAsset{}).Where("id = ?", cur.ID).Update("blob_data", cur.BlobData).Error
		}
	}

	if len(in.SubImages) > 0 {
		groupID := cur.GroupID
		if groupID == "" {
			groupID = "grp-" + uuid.NewString()[:10]
			cur.GroupID = groupID
		}
		chosenCover := cur.CoverURL
		for idx, sub := range in.SubImages {
			if strings.TrimSpace(sub.AssetID) != "" {
				linked, lErr := h.linkExistingAssetAsChild(strings.TrimSpace(sub.AssetID), cur.ID, groupID)
				if lErr == nil && linked != nil && (sub.IsCover || chosenCover == "") {
					chosenCover = firstNonEmptyString(linked.ThumbURL, linked.URL)
				}
				continue
			}
			sBin, sMime, sURL, sFname, sErr := h.resolveMediaInputs(ctx, gallery, sub.URL, sub.LocalPath, sub.ImageBase64, sub.B64JSON, sub.GalleryWorkID, sub.MimeType)
			if sErr != nil {
				return nil, fmt.Errorf("sub_images[%d]: %w", idx, sErr)
			}
			subTitle := strings.TrimSpace(sub.Title)
			if subTitle == "" {
				if sFname != "" {
					subTitle = strings.TrimSuffix(sFname, filepath.Ext(sFname))
				} else {
					subTitle = fmt.Sprintf("%s · 视图 %d", cur.Title, idx+1)
				}
			}
			tags := normalizeGalleryTags(append(append([]string(nil), cur.Tags...), sub.Tags...))
			child := db.UserAsset{
				Type:          "image",
				SubType:       firstNonEmptyString(strings.TrimSpace(sub.SubType), "reference"),
				Title:         subTitle,
				Content:       cur.Content,
				CollectionID:  cur.CollectionID,
				ParentAssetID: cur.ID,
				GroupID:       groupID,
				Tags:          tags,
				IsFavorite:    true,
				Source:        "bundle_attachment",
				SourceURL:     sURL,
				URL:           sURL,
				MimeType:      sMime,
			}
			if len(sBin) > 0 {
				child.URL = ""
			}
			savedChild, _, saveErr := h.saveAssetRecord(ctx, child, sBin, true)
			if saveErr != nil {
				return nil, fmt.Errorf("save sub_images[%d]: %w", idx, saveErr)
			}
			if savedChild.ParentAssetID == "" {
				_, _ = h.linkExistingAssetAsChild(savedChild.ID, cur.ID, groupID)
			}
			imgURL := firstNonEmptyString(savedChild.ThumbURL, savedChild.URL)
			if sub.IsCover && imgURL != "" {
				chosenCover = imgURL
			} else if chosenCover == "" && imgURL != "" {
				chosenCover = imgURL
			}
		}
		if chosenCover != "" {
			cur.CoverURL = chosenCover
			h.updateAssetCoverAndGroup(cur.ID, chosenCover, groupID)
		}
	}

	enriched := h.enrichSingleAsset(*cur)
	return &enriched, nil
}

func nilString() string { return "" }

// SyncDramaAnchorToVault 幂等将短剧工坊定稿角色/场景/道具锚点同步入统一资产库 v2。
func (h *AssetVaultHandler) SyncDramaAnchorToVault(
	ctx context.Context,
	existingVaultID string,
	collectionID string,
	kind string,
	entityID string,
	title string,
	content string,
	imageURL string,
	metaJSON string,
	tags []string,
) (*db.UserAsset, error) {
	normKind := normalizeAssetType(kind)
	if normKind != "character" && normKind != "scene" && normKind != "prop" {
		normKind = "image"
	}
	subType := "role_card"
	switch normKind {
	case "scene":
		subType = "location"
	case "prop":
		subType = "narrative_prop"
	}
	srcRef := strings.TrimSpace(kind) + ":" + strings.TrimSpace(entityID)

	if strings.TrimSpace(existingVaultID) != "" {
		up, err := h.UpdateAssetWithMedia(ctx, nil, existingVaultID, AssetVaultUpsertInput{
			Title:        title,
			Content:      content,
			MetaJSON:     metaJSON,
			CollectionID: collectionID,
			CoverURL:     imageURL,
			URL:          imageURL,
			Tags:         tags,
		})
		if err == nil && up != nil {
			cp := up.UserAsset
			return &cp, nil
		}
	}

	if existing, ok := h.findBySourceRef("drama_studio", srcRef); ok && existing != nil {
		up, err := h.UpdateAssetWithMedia(ctx, nil, existing.ID, AssetVaultUpsertInput{
			Title:        title,
			Content:      content,
			MetaJSON:     metaJSON,
			CollectionID: collectionID,
			CoverURL:     imageURL,
			URL:          imageURL,
			Tags:         tags,
		})
		if err == nil && up != nil {
			cp := up.UserAsset
			return &cp, nil
		}
		return existing, nil
	}

	var binData []byte
	var mimeType string
	cleanURL := strings.TrimSpace(imageURL)
	if strings.HasPrefix(cleanURL, "/storage/") {
		if loaded, mt, _, ok := LoadLocalImageAsset(cleanURL, h.storageEngine, h.db); ok && len(loaded) > 0 {
			binData = loaded
			mimeType = mt
		}
	}

	isFav := true
	asset := db.UserAsset{
		Type:         normKind,
		SubType:      subType,
		Title:        strings.TrimSpace(title),
		Content:      content,
		MetaJSON:     metaJSON,
		CollectionID: strings.TrimSpace(collectionID),
		CoverURL:     cleanURL,
		URL:          cleanURL,
		ThumbURL:     buildThumbURL("image", cleanURL),
		Tags:         tags,
		IsFavorite:   isFav,
		Source:       "drama_studio",
		SourceRefID:  srcRef,
		MimeType:     mimeType,
	}
	saved, _, err := h.saveAssetRecord(ctx, asset, binData, true)
	return saved, err
}

// ReadAssetPayloadForMuse 从统一资产库 v2 读取指定资产的二进制内容与元数据，供 Muse 跨账号按需懒同步使用。
func (h *AssetVaultHandler) ReadAssetPayloadForMuse(ctx context.Context, assetID string) (*provider.MuseVaultAssetPayload, error) {
	if h == nil {
		return nil, fmt.Errorf("asset vault handler unavailable")
	}
	cleanID := strings.TrimSpace(assetID)
	if cleanID == "" {
		return nil, fmt.Errorf("empty asset id")
	}
	var asset *db.UserAsset
	if h.db == nil {
		h.mu.RLock()
		if a, ok := h.memAssets[cleanID]; ok {
			cp := a
			asset = &cp
		}
		h.mu.RUnlock()
	} else {
		var row db.UserAsset
		if err := h.db.First(&row, "id = ?", cleanID).Error; err == nil {
			asset = &row
		}
	}
	if asset == nil {
		return nil, fmt.Errorf("vault asset %q not found", cleanID)
	}

	var data []byte
	mimeType := strings.TrimSpace(asset.MimeType)
	if len(asset.BlobData) > 0 {
		data = asset.BlobData
	}
	if len(data) == 0 && strings.TrimSpace(asset.FilePath) != "" {
		if lpr, ok := h.storageEngine.(storage.LocalPathResolver); ok && lpr != nil {
			if fp, exists := lpr.LocalFilePath(asset.FilePath); exists {
				if b, err := os.ReadFile(fp); err == nil && len(b) > 0 {
					data = b
				}
			}
		}
		if len(data) == 0 {
			if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
				if b, err := mse.Read(ctx, asset.FilePath); err == nil && len(b) > 0 {
					data = b
				}
			}
		}
	}
	if len(data) == 0 {
		for _, candURL := range []string{asset.URL, asset.CoverURL} {
			if strings.HasPrefix(strings.TrimSpace(candURL), "/storage/") {
				if b, mt, _, ok := LoadLocalImageAsset(candURL, h.storageEngine, h.db); ok && len(b) > 0 {
					data = b
					if mimeType == "" {
						mimeType = mt
					}
					break
				}
			}
		}
	}
	if len(data) == 0 && strings.TrimSpace(asset.Content) != "" {
		data = []byte(asset.Content)
		if mimeType == "" {
			mimeType = "text/plain; charset=utf-8"
		}
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("vault asset %q has no readable payload", cleanID)
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	return &provider.MuseVaultAssetPayload{
		VaultAssetID: asset.ID,
		Kind:         asset.Type,
		Name:         asset.Title,
		Note:         firstNonEmptyString(asset.Description, asset.Content),
		ContentHash:  asset.ContentHash,
		MimeType:     mimeType,
		Data:         data,
		SourceURL:    firstNonEmptyString(asset.URL, asset.CoverURL),
	}, nil
}
