package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/drama"
	"ai-web-free/internal/promptplaza"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/storage"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// GatewayDramaExecutor 将短剧 DAG 节点执行接入网关的生图账号池、TTS 多引擎、视频通道与 StorageEngine。
type GatewayDramaExecutor struct {
	db             *gorm.DB
	pool           *accounts.Pool
	registry       *provider.Registry
	storageEngine  storage.StorageEngine
	imageHandler   *ImageHandler
	audioHandler   *AudioHandler
	videoHandler   *VideoHandler
	galleryHandler *GalleryHandler
	assetVault     *AssetVaultHandler
	chatExec       promptplaza.PoolChatExecutor
}

func (e *GatewayDramaExecutor) SetGalleryHandler(gh *GalleryHandler) {
	e.galleryHandler = gh
}

func (e *GatewayDramaExecutor) SetAssetVault(av *AssetVaultHandler) {
	e.assetVault = av
}

func NewGatewayDramaExecutor(
	database *gorm.DB,
	pool *accounts.Pool,
	reg *provider.Registry,
	engine storage.StorageEngine,
	imageHandler *ImageHandler,
	audioHandler *AudioHandler,
	videoHandler *VideoHandler,
	chatExec promptplaza.PoolChatExecutor,
) *GatewayDramaExecutor {
	return &GatewayDramaExecutor{
		db:            database,
		pool:          pool,
		registry:      reg,
		storageEngine: engine,
		imageHandler:  imageHandler,
		audioHandler:  audioHandler,
		videoHandler:  videoHandler,
		chatExec:      chatExec,
	}
}

// AvailableImageConcurrency 根据当前活跃生图账号/Key 总数计算建议并发上限。
func (e *GatewayDramaExecutor) AvailableImageConcurrency() int {
	total := 0
	if e.pool != nil {
		st := e.pool.Stats()
		paid := st.Active - st.FreeCount - st.NoAuthCount
		if paid > 0 {
			total += paid
		}
	}
	if e.registry != nil {
		for _, id := range []string{"siliconflow", "dashscope", "jimeng", "gemini"} {
			if p, ok := e.registry.Get(id); ok && p != nil {
				st := p.Stats()
				if st.Active > 0 {
					total += st.Active
				}
			}
		}
	}
	if total < 2 {
		return 2
	}
	if total > 8 {
		return 8
	}
	return total
}

func aspectToImageSize(aspectRatio string) string {
	switch strings.TrimSpace(aspectRatio) {
	case "16:9":
		return "1792x1024"
	case "1:1":
		return "1024x1024"
	default:
		return "1024x1792"
	}
}

func isProviderAllowed(allowed []string, id string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, a := range allowed {
		if strings.EqualFold(strings.TrimSpace(a), id) {
			return true
		}
	}
	return false
}

func (e *GatewayDramaExecutor) hasRegistryCreds(id string) bool {
	if e.registry == nil {
		return false
	}
	p, ok := e.registry.Get(id)
	return ok && p != nil && p.Stats().Active > 0
}

func (e *GatewayDramaExecutor) imageProviderForModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "flux"):
		return "siliconflow"
	case strings.Contains(m, "wanx"):
		return "dashscope"
	case strings.Contains(m, "jimeng"):
		return "jimeng"
	case isGrokModelWithRegistry(e.registry, model):
		return "grok"
	case strings.Contains(m, "imagen") || strings.Contains(m, "nano-banana") || strings.Contains(m, "gemini"):
		return "gemini"
	default:
		return "chatgpt"
	}
}

func (e *GatewayDramaExecutor) hasImageProviderCreds(prov string) bool {
	switch prov {
	case "chatgpt":
		if e.pool == nil {
			return false
		}
		st := e.pool.Stats()
		return (st.Active - st.NoAuthCount) > 0
	default:
		return e.hasRegistryCreds(prov)
	}
}

func (e *GatewayDramaExecutor) deterministicImageCandidate(policy, override string, allowed []string) (prov string, model string) {
	if override != "" && !strings.EqualFold(override, "auto") {
		p := e.imageProviderForModel(override)
		if isProviderAllowed(allowed, p) && e.hasImageProviderCreds(p) {
			return p, override
		}
	}

	var order []string
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "quality_first":
		order = []string{"chatgpt", "gemini", "jimeng", "siliconflow", "dashscope", "grok"}
	case "fast", "fast_first":
		order = []string{"siliconflow", "gemini", "dashscope", "jimeng", "chatgpt", "grok"}
	default: // free_first: 优先支持参考图编辑(EditImageData)的免费通道 Gemini
		order = []string{"gemini", "siliconflow", "jimeng", "dashscope", "chatgpt", "grok"}
	}

	preferredModel := func(p string) string {
		switch p {
		case "gemini":
			if strings.EqualFold(policy, "quality_first") {
				return "gemini-3-pro-image"
			}
			return "gemini-2.5-flash-image"
		case "chatgpt":
			return "gpt-image-1"
		case "siliconflow":
			return "flux-schnell"
		case "dashscope":
			return "wanx-v1"
		case "jimeng":
			return "jimeng-4.5"
		case "grok":
			return "grok-2-image"
		default:
			return ""
		}
	}

	for _, candidateProv := range order {
		if !isProviderAllowed(allowed, candidateProv) || !e.hasImageProviderCreds(candidateProv) {
			continue
		}
		if m := preferredModel(candidateProv); m != "" {
			return candidateProv, m
		}
	}

	// 兜底：按目录顺序确定性选取首个可用渠道与模型
	catalog := dramaModelCatalog(e.pool, e.registry, "image_generation", nil)
	for _, item := range catalog {
		if item.Available && len(item.Models) > 0 && isProviderAllowed(allowed, item.ID) && e.hasImageProviderCreds(item.ID) {
			return item.ID, item.Models[0]
		}
	}
	return "", ""
}

func (e *GatewayDramaExecutor) deterministicVideoCandidate(policy, override string, allowed []string, hasAudio bool) (prov string, model string) {
	if override != "" && !strings.EqualFold(override, "auto") {
		p := resolveVideoProviderName(override)
		if isProviderAllowed(allowed, p) && e.videoHandler != nil && e.videoHandler.hasActiveCredentials(p) {
			return p, override
		}
	}
	if e.videoHandler == nil {
		return "", ""
	}

	var order []string
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "quality_first":
		order = []string{"meta_muse", "gemini", "jimeng", "siliconflow", "dashscope"}
	case "fast", "fast_first":
		order = []string{"siliconflow", "gemini", "dashscope", "meta_muse", "jimeng"}
	default: // free_first
		order = []string{"siliconflow", "meta_muse", "gemini", "dashscope", "jimeng"}
	}

	preferredModel := func(p string) string {
		switch p {
		case "siliconflow":
			if strings.EqualFold(policy, "fast") || strings.EqualFold(policy, "fast_first") {
				return "THUDM/CogVideoX-2b"
			}
			return "THUDM/CogVideoX-5b"
		case "meta_muse":
			if hasAudio {
				return "muse-talk"
			}
			return "muse-video"
		case "gemini":
			if strings.EqualFold(policy, "quality_first") {
				return "veo-3"
			}
			return "veo-3-fast"
		case "dashscope":
			return "wan-video-v1"
		case "jimeng":
			return "jimeng-video-2.0"
		default:
			return ""
		}
	}

	for _, candidateProv := range order {
		if !isProviderAllowed(allowed, candidateProv) || !e.videoHandler.hasActiveCredentials(candidateProv) {
			continue
		}
		if m := preferredModel(candidateProv); m != "" {
			return candidateProv, m
		}
	}

	catalog := dramaModelCatalog(e.pool, e.registry, "video_generation", nil)
	for _, item := range catalog {
		if item.Available && len(item.Models) > 0 && isProviderAllowed(allowed, item.ID) && e.videoHandler.hasActiveCredentials(item.ID) {
			return item.ID, item.Models[0]
		}
	}
	return "", ""
}

// EnsureLockedChannels 实现 drama.ChannelLocker：在项目执行前确定性锁定单生图与单视频渠道，防止跨镜头随机漂移。
func (e *GatewayDramaExecutor) EnsureLockedChannels(proj *drama.DramaProject) (bool, []string) {
	if proj == nil {
		return false, nil
	}
	changed := false
	var logs []string

	// 1. 锁定生图渠道
	imgOverride := strings.TrimSpace(proj.Script.ImageModelOverride)
	if imgOverride != "" && !strings.EqualFold(imgOverride, "auto") {
		prov := e.imageProviderForModel(imgOverride)
		if isProviderAllowed(proj.Script.AllowedImageProviders, prov) && e.hasImageProviderCreds(prov) {
			if proj.Script.LockedImageProvider != prov || proj.Script.LockedImageModel != imgOverride {
				proj.Script.LockedImageProvider = prov
				proj.Script.LockedImageModel = imgOverride
				changed = true
				logs = append(logs, fmt.Sprintf("生图渠道已按工程覆盖锁定：%s / %s", prov, imgOverride))
			}
		}
	} else {
		curModel := strings.TrimSpace(proj.Script.LockedImageModel)
		curProv := strings.TrimSpace(proj.Script.LockedImageProvider)
		if curProv == "" && curModel != "" {
			curProv = e.imageProviderForModel(curModel)
		}
		stillOK := curModel != "" && curProv != "" &&
			isProviderAllowed(proj.Script.AllowedImageProviders, curProv) &&
			e.hasImageProviderCreds(curProv)
		if !stillOK {
			newProv, newModel := e.deterministicImageCandidate(proj.Script.RoutingPolicy, "", proj.Script.AllowedImageProviders)
			if newModel != "" {
				if curModel != "" {
					logs = append(logs, fmt.Sprintf("⚠ 原锁定生图渠道 %s/%s 当前不可用或被禁用，已告警降级并锁定为 %s/%s", curProv, curModel, newProv, newModel))
				} else {
					logs = append(logs, fmt.Sprintf("项目级生图渠道首次锁定：%s / %s（全剧角色、场景与首帧统一使用）", newProv, newModel))
				}
				proj.Script.LockedImageProvider = newProv
				proj.Script.LockedImageModel = newModel
				changed = true
			}
		}
	}

	// 2. 锁定视频渠道
	hasDialogue := false
	for _, sh := range proj.Shots {
		if strings.TrimSpace(sh.Dialogue) != "" {
			hasDialogue = true
			break
		}
	}
	vidOverride := strings.TrimSpace(proj.Script.VideoModelOverride)
	if vidOverride != "" && !strings.EqualFold(vidOverride, "auto") {
		prov := resolveVideoProviderName(vidOverride)
		if isProviderAllowed(proj.Script.AllowedVideoProviders, prov) && e.videoHandler != nil && e.videoHandler.hasActiveCredentials(prov) {
			if proj.Script.LockedVideoProvider != prov || proj.Script.LockedVideoModel != vidOverride {
				proj.Script.LockedVideoProvider = prov
				proj.Script.LockedVideoModel = vidOverride
				changed = true
				logs = append(logs, fmt.Sprintf("视频渠道已按工程覆盖锁定：%s / %s", prov, vidOverride))
			}
		}
	} else if e.videoHandler != nil {
		curModel := strings.TrimSpace(proj.Script.LockedVideoModel)
		curProv := strings.TrimSpace(proj.Script.LockedVideoProvider)
		if curProv == "" && curModel != "" {
			curProv = resolveVideoProviderName(curModel)
		}
		stillOK := curModel != "" && curProv != "" &&
			isProviderAllowed(proj.Script.AllowedVideoProviders, curProv) &&
			e.videoHandler.hasActiveCredentials(curProv)
		if !stillOK {
			newProv, newModel := e.deterministicVideoCandidate(proj.Script.RoutingPolicy, "", proj.Script.AllowedVideoProviders, hasDialogue)
			if newModel != "" {
				if curModel != "" {
					logs = append(logs, fmt.Sprintf("⚠ 原锁定视频渠道 %s/%s 当前不可用或被禁用，已告警降级并锁定为 %s/%s", curProv, curModel, newProv, newModel))
				} else {
					logs = append(logs, fmt.Sprintf("项目级视频渠道首次锁定：%s / %s（全剧分镜统一使用）", newProv, newModel))
				}
				proj.Script.LockedVideoProvider = newProv
				proj.Script.LockedVideoModel = newModel
				changed = true
			}
		}
	}

	return changed, logs
}

func (e *GatewayDramaExecutor) pickImageModel(proj *drama.DramaProject) string {
	var allowed []string
	policy := ""
	override := ""
	lockedModel := ""
	lockedProv := ""
	if proj != nil {
		allowed = proj.Script.AllowedImageProviders
		policy = proj.Script.RoutingPolicy
		override = strings.TrimSpace(proj.Script.ImageModelOverride)
		lockedModel = strings.TrimSpace(proj.Script.LockedImageModel)
		lockedProv = strings.TrimSpace(proj.Script.LockedImageProvider)
	}

	if override != "" && !strings.EqualFold(override, "auto") {
		prov := e.imageProviderForModel(override)
		if isProviderAllowed(allowed, prov) && e.hasImageProviderCreds(prov) {
			return override
		}
	}
	if lockedModel != "" {
		if lockedProv == "" {
			lockedProv = e.imageProviderForModel(lockedModel)
		}
		if isProviderAllowed(allowed, lockedProv) && e.hasImageProviderCreds(lockedProv) {
			return lockedModel
		}
	}

	prov, model := e.deterministicImageCandidate(policy, override, allowed)
	if proj != nil && model != "" {
		proj.Script.LockedImageProvider = prov
		proj.Script.LockedImageModel = model
	}
	return model
}
func (e *GatewayDramaExecutor) canEditWithRefs() bool {
	if e.hasRegistryCreds("gemini") {
		return true
	}
	if e.pool == nil {
		return false
	}
	st := e.pool.Stats()
	return (st.Active - st.FreeCount - st.NoAuthCount) > 0
}

func (e *GatewayDramaExecutor) loadImageBytes(ctx context.Context, rawURL string) ([]byte, string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, "", fmt.Errorf("empty url")
	}
	if strings.HasPrefix(rawURL, "data:") {
		mimeType, data, err := decodeDataURLPayload(rawURL)
		return data, mimeType, err
	}
	if strings.HasPrefix(rawURL, "/storage/") {
		if me, ok := e.storageEngine.(storage.MediaStorageEngine); ok {
			rel := strings.TrimPrefix(rawURL, "/storage/")
			data, err := me.Read(ctx, rel)
			if err == nil {
				return data, "image/png", nil
			}
		}
	}
	if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, "", err
		}
		client := &http.Client{Timeout: 30 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return nil, "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, "", fmt.Errorf("http %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 25<<20))
		if err != nil {
			return nil, "", err
		}
		ct := resp.Header.Get("Content-Type")
		if ct == "" {
			ct = "image/png"
		}
		return data, ct, nil
	}
	return nil, "", fmt.Errorf("unsupported image url scheme: %s", rawURL)
}

func (e *GatewayDramaExecutor) persistImage(
	ctx context.Context,
	proj *drama.DramaProject,
	idHint, imgURL, b64JSON, prompt, model, size, category, roleName string,
	shotIndex int,
	tags []string,
	batchID string,
	derivedFrom []string,
) (drama.AssetSpec, error) {
	var data []byte
	mimeType := "image/png"
	if b64JSON != "" {
		decoded, err := base64.StdEncoding.DecodeString(b64JSON)
		if err != nil {
			return drama.AssetSpec{}, err
		}
		data = decoded
	} else if imgURL != "" {
		loaded, ct, err := e.loadImageBytes(ctx, imgURL)
		if err == nil && len(loaded) > 0 {
			data = loaded
			if ct != "" {
				mimeType = ct
			}
		}
	}

	localURL := imgURL
	sha := ""
	if len(data) > 0 {
		sum := sha256.Sum256(data)
		sha = hex.EncodeToString(sum[:])
		if me, ok := e.storageEngine.(storage.MediaStorageEngine); ok {
			if savedURL, _, err := me.SaveInCategory(ctx, "images", idHint, data, mimeType); err == nil && savedURL != "" {
				localURL = savedURL
			}
		} else if e.storageEngine != nil {
			if savedURL, _, err := e.storageEngine.Save(ctx, idHint, data, mimeType); err == nil && savedURL != "" {
				localURL = savedURL
			}
		}
		if localURL == "" {
			localURL = "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
		}
	}

	if localURL == "" {
		return drama.AssetSpec{}, fmt.Errorf("failed to resolve generated image output")
	}

	enrichedTags := append([]string(nil), tags...)
	if proj != nil {
		if proj.ID != "" {
			enrichedTags = append(enrichedTags, "project:"+proj.ID)
		}
		if proj.SeriesID != "" {
			enrichedTags = append(enrichedTags, "series:"+proj.SeriesID)
		}
		if proj.EpisodeNumber > 0 {
			enrichedTags = append(enrichedTags, fmt.Sprintf("ep:%d", proj.EpisodeNumber))
		}
	}
	if strings.TrimSpace(model) != "" {
		enrichedTags = append(enrichedTags, "model:"+strings.TrimSpace(model))
	}
	enrichedTags = normalizeGalleryTags(enrichedTags)

	normDerived := db.NormalizeDerivedFrom(derivedFrom)
	if e.galleryHandler != nil {
		_, _ = e.galleryHandler.SaveWorkInternal(ctx, SaveWorkRequest{
			ID:           idHint,
			Prompt:       prompt,
			Model:        model,
			Size:         size,
			Quality:      "standard",
			Mode:         "generations",
			URL:          localURL,
			Category:     category,
			Source:       "drama_canvas",
			ProjectID:    proj.ID,
			ProjectTitle: proj.Script.Title,
			RoleName:     roleName,
			ShotIndex:    shotIndex,
			BatchID:      strings.TrimSpace(batchID),
			DerivedFrom:  normDerived,
			Tags:         enrichedTags,
		}, "drama-executor")
	} else if e.db != nil {
		_ = e.db.Create(&db.GalleryWork{
			ID:           idHint,
			Prompt:       prompt,
			Model:        model,
			Size:         size,
			Quality:      "standard",
			Mode:         "generations",
			URL:          localURL,
			Category:     category,
			Source:       "drama_canvas",
			ProjectID:    proj.ID,
			ProjectTitle: proj.Script.Title,
			RoleName:     roleName,
			ShotIndex:    shotIndex,
			BatchID:      strings.TrimSpace(batchID),
			DerivedFrom:  normDerived,
			Tags:         enrichedTags,
		}).Error
	}

	return drama.AssetSpec{
		ID:        "asset_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
		Kind:      "image",
		URL:       localURL,
		SHA256:    sha,
		Model:     model,
		Prompt:    prompt,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func effectiveStyleText(proj *drama.DramaProject) string {
	if proj == nil {
		return ""
	}
	if s := strings.TrimSpace(proj.Script.StyleSnapshot); s != "" {
		return s
	}
	return strings.TrimSpace(proj.Script.Style)
}

func formatCharacterLocksText(char *drama.CharacterSpec) string {
	if char == nil || len(char.ContinuityLocks) == 0 {
		return ""
	}
	parts := make([]string, 0, len(char.ContinuityLocks))
	for _, lk := range char.ContinuityLocks {
		phrase := strings.TrimSpace(lk.Phrase)
		if phrase == "" {
			continue
		}
		if lk.LockID != "" {
			parts = append(parts, fmt.Sprintf("[%s] %s", lk.LockID, phrase))
		} else {
			parts = append(parts, phrase)
		}
	}
	return strings.Join(parts, "; ")
}

func appendNegativePromptClause(prompt, neg string) string {
	neg = strings.TrimSpace(neg)
	if neg == "" {
		return prompt
	}
	return prompt + ". Avoid: " + neg
}

func (e *GatewayDramaExecutor) GeneratePortrait(ctx context.Context, proj *drama.DramaProject, char drama.CharacterSpec) (drama.AssetSpec, string, error) {
	if e.imageHandler == nil {
		return drama.AssetSpec{}, "", fmt.Errorf("image handler not initialized")
	}
	model := e.pickImageModel(proj)
	if model == "" {
		return drama.AssetSpec{}, "", fmt.Errorf("当前无可用生图凭据，请在「能力设置」或「配置云端 API Key」中配置硅基流动/百炼/即梦/ChatGPT 生图账号")
	}
	prompt := strings.TrimSpace(char.PortraitPrompt)
	if prompt == "" {
		lockText := formatCharacterLocksText(&char)
		prompt = fmt.Sprintf(
			"Character reference portrait, single front-facing upper body centered, neutral studio backdrop, clean consistent facial features & outfit. Role: %s (%s). Visual bible: %s. Style: %s",
			char.Name, char.Role, char.AppearanceBible, effectiveStyleText(proj),
		)
		if lockText != "" {
			prompt += ". Continuity locks: " + lockText
		}
	}
	prompt = appendNegativePromptClause(prompt, proj.Script.NegativePrompt)
	imgURL, b64, usedModel, err := e.imageHandler.GenerateImageData(ctx, prompt, model, "1024x1024")
	if err != nil {
		return drama.AssetSpec{}, "", err
	}
	if usedModel == "" {
		usedModel = model
	}
	idHint := fmt.Sprintf("char_%s_%d", char.ID, time.Now().UnixMilli())
	asset, err := e.persistImage(ctx, proj, idHint, imgURL, b64, prompt, usedModel, "1024x1024", "character_portrait", char.Name, 0, []string{"短剧画布", "角色设定", char.Role}, "", nil)
	if err == nil && e.assetVault != nil && asset.URL != "" {
		metaBytes, _ := json.Marshal(map[string]interface{}{
			"appearance":       char.AppearanceBible,
			"role":             char.Role,
			"silent_only":      char.SilentOnly,
			"continuity_locks": char.ContinuityLocks,
			"voice_id":         char.Voice.ID,
			"project_id":       proj.ID,
			"series_id":        proj.SeriesID,
		})
		if va, vErr := e.assetVault.SyncDramaAnchorToVault(
			ctx, char.VaultAssetID, proj.CollectionID, "character", proj.ID+":"+char.ID,
			char.Name, char.AppearanceBible, asset.URL, string(metaBytes),
			[]string{"短剧角色", proj.Script.Title, "project:" + proj.ID},
		); vErr == nil && va != nil {
			asset.VaultAssetID = va.ID
			refreshDramaAnchorInManifest(ctx, e.registry, proj, "char", char.ID, char.Name, char.AppearanceBible, va)
		}
	}
	return asset, usedModel, err
}

func (e *GatewayDramaExecutor) GenerateSceneAnchor(ctx context.Context, proj *drama.DramaProject, scene drama.SceneSpec) (drama.AssetSpec, string, error) {
	if e.imageHandler == nil {
		return drama.AssetSpec{}, "", fmt.Errorf("image handler not initialized")
	}
	model := e.pickImageModel(proj)
	if model == "" {
		return drama.AssetSpec{}, "", fmt.Errorf("当前无可用生图凭据，请在「能力设置」或「配置云端 API Key」中配置硅基流动/百炼/即梦/ChatGPT 生图账号")
	}
	size := aspectToImageSize(proj.Script.AspectRatio)
	lighting := strings.TrimSpace(scene.LightingVariant)
	if lighting == "" {
		lighting = strings.TrimSpace(scene.Lighting)
	}
	prompt := fmt.Sprintf(
		"Empty architectural / environment establishing shot, no random crowd, consistent spatial layout & color palette. Location: %s. Environment: %s. Lighting: %s. Style: %s",
		scene.Name, scene.Environment, lighting, effectiveStyleText(proj),
	)
	if len(scene.VisualAnchors) > 0 {
		prompt += ". Key spatial anchors: " + strings.Join(scene.VisualAnchors, ", ")
	}
	prompt = appendNegativePromptClause(prompt, proj.Script.NegativePrompt)
	imgURL, b64, usedModel, err := e.imageHandler.GenerateImageData(ctx, prompt, model, size)
	if err != nil {
		return drama.AssetSpec{}, "", err
	}
	if usedModel == "" {
		usedModel = model
	}
	idHint := fmt.Sprintf("scene_%s_%d", scene.ID, time.Now().UnixMilli())
	asset, err := e.persistImage(ctx, proj, idHint, imgURL, b64, prompt, usedModel, size, "scene_anchor", scene.Name, 0, []string{"短剧画布", "场景设定"}, "", nil)
	if err == nil && e.assetVault != nil && asset.URL != "" {
		metaBytes, _ := json.Marshal(map[string]interface{}{
			"lighting":         scene.Lighting,
			"lighting_variant": scene.LightingVariant,
			"visual_anchors":   scene.VisualAnchors,
			"project_id":       proj.ID,
			"series_id":        proj.SeriesID,
		})
		if va, vErr := e.assetVault.SyncDramaAnchorToVault(
			ctx, scene.VaultAssetID, proj.CollectionID, "scene", proj.ID+":"+scene.ID,
			scene.Name, scene.Environment, asset.URL, string(metaBytes),
			[]string{"短剧场景", proj.Script.Title, "project:" + proj.ID},
		); vErr == nil && va != nil {
			asset.VaultAssetID = va.ID
			refreshDramaAnchorInManifest(ctx, e.registry, proj, "scene", scene.ID, scene.Name, scene.Environment, va)
		}
	}
	return asset, usedModel, err
}

func (e *GatewayDramaExecutor) GeneratePropAnchor(ctx context.Context, proj *drama.DramaProject, prop drama.PropSpec) (drama.AssetSpec, string, error) {
	if e.imageHandler == nil {
		return drama.AssetSpec{}, "", fmt.Errorf("image handler not initialized")
	}
	model := e.pickImageModel(proj)
	if model == "" {
		return drama.AssetSpec{}, "", fmt.Errorf("当前无可用生图凭据，请在「能力设置」或「配置云端 API Key」中配置硅基流动/百炼/即梦/ChatGPT 生图账号")
	}
	prompt := fmt.Sprintf(
		"Isolated narrative prop reference sheet, clean neutral studio backdrop, crisp material texture and geometry. Prop: %s. Details: %s. Style: %s",
		prop.Name, prop.VisualPrompt, effectiveStyleText(proj),
	)
	if strings.TrimSpace(prop.ScaleNote) != "" {
		prompt += ". Scale: " + prop.ScaleNote
	}
	if strings.TrimSpace(prop.ContinuityLock) != "" {
		prompt += ". Lock: " + prop.ContinuityLock
	}
	prompt = appendNegativePromptClause(prompt, proj.Script.NegativePrompt)
	imgURL, b64, usedModel, err := e.imageHandler.GenerateImageData(ctx, prompt, model, "1024x1024")
	if err != nil {
		return drama.AssetSpec{}, "", err
	}
	if usedModel == "" {
		usedModel = model
	}
	idHint := fmt.Sprintf("prop_%s_%d", prop.ID, time.Now().UnixMilli())
	asset, err := e.persistImage(ctx, proj, idHint, imgURL, b64, prompt, usedModel, "1024x1024", "prop", prop.Name, 0, []string{"短剧画布", "道具设定"}, "", nil)
	if err == nil && e.assetVault != nil && asset.URL != "" {
		metaBytes, _ := json.Marshal(map[string]interface{}{
			"scale_ref":       prop.ScaleNote,
			"state_variants":  prop.StateVariants,
			"continuity_lock": prop.ContinuityLock,
			"project_id":      proj.ID,
			"series_id":       proj.SeriesID,
		})
		if va, vErr := e.assetVault.SyncDramaAnchorToVault(
			ctx, prop.VaultAssetID, proj.CollectionID, "prop", proj.ID+":"+prop.ID,
			prop.Name, prop.VisualPrompt, asset.URL, string(metaBytes),
			[]string{"短剧道具", proj.Script.Title, "project:" + proj.ID},
		); vErr == nil && va != nil {
			asset.VaultAssetID = va.ID
			refreshDramaAnchorInManifest(ctx, e.registry, proj, "prop", prop.ID, prop.Name, prop.VisualPrompt, va)
		}
	}
	return asset, usedModel, err
}

func (e *GatewayDramaExecutor) GenerateKeyframeCandidates(ctx context.Context, proj *drama.DramaProject, shot drama.ShotSpec, refImageURLs []string, count int) (drama.AssetSpec, []drama.AssetSpec, string, bool, string, error) {
	if count < 1 {
		count = 1
	}
	if count > 4 {
		count = 4
	}
	batchID := "b_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	primary, usedModel, degraded, statusNote, err := e.generateKeyframeWithBatch(ctx, proj, shot, refImageURLs, batchID)
	if err != nil || count == 1 {
		return primary, nil, usedModel, degraded, statusNote, err
	}
	extras := make([]drama.AssetSpec, 0, count-1)
	for i := 1; i < count; i++ {
		cand, _, _, _, cErr := e.generateKeyframeWithBatch(ctx, proj, shot, refImageURLs, batchID)
		if cErr == nil && cand.URL != "" {
			extras = append(extras, cand)
		}
	}
	return primary, extras, usedModel, degraded, statusNote, nil
}

func (e *GatewayDramaExecutor) GenerateKeyframe(ctx context.Context, proj *drama.DramaProject, shot drama.ShotSpec, refImageURLs []string) (drama.AssetSpec, string, bool, string, error) {
	return e.generateKeyframeWithBatch(ctx, proj, shot, refImageURLs, "")
}

func (e *GatewayDramaExecutor) generateKeyframeWithBatch(ctx context.Context, proj *drama.DramaProject, shot drama.ShotSpec, refImageURLs []string, batchID string) (drama.AssetSpec, string, bool, string, error) {
	if e.imageHandler == nil {
		return drama.AssetSpec{}, "", false, "", fmt.Errorf("image handler not initialized")
	}
	size := aspectToImageSize(proj.Script.AspectRatio)

	var speaker *drama.CharacterSpec
	for i := range proj.Characters {
		if proj.Characters[i].ID == shot.SpeakerID {
			speaker = &proj.Characters[i]
			break
		}
	}
	var scene *drama.SceneSpec
	for i := range proj.Scenes {
		if proj.Scenes[i].ID == shot.SceneID {
			scene = &proj.Scenes[i]
			break
		}
	}

	parts := []string{
		fmt.Sprintf("Shot #%d [%s] [%s]", shot.Index, shot.ShotType, shot.CameraMove),
		fmt.Sprintf("Style lock: %s", effectiveStyleText(proj)),
	}
	if speaker != nil {
		parts = append(parts, fmt.Sprintf("Character appearance lock: %s(%s): %s", speaker.Name, speaker.Role, speaker.AppearanceBible))
		if lockText := formatCharacterLocksText(speaker); lockText != "" {
			parts = append(parts, "Continuity locks: "+lockText)
		}
	}
	if scene != nil {
		lighting := strings.TrimSpace(scene.LightingVariant)
		if lighting == "" {
			lighting = strings.TrimSpace(scene.Lighting)
		}
		parts = append(parts, fmt.Sprintf("Scene anchor: %s: %s, lighting %s", scene.Name, scene.Environment, lighting))
		if len(scene.VisualAnchors) > 0 {
			parts = append(parts, "Scene anchors: "+strings.Join(scene.VisualAnchors, ", "))
		}
	}
	if shot.Action != "" {
		parts = append(parts, "Action & Composition: "+shot.Action)
	}
	if shot.BlockingNote != "" {
		parts = append(parts, "Blocking: "+shot.BlockingNote)
	}
	if shot.ContinuityNotes != "" {
		parts = append(parts, "Note: "+shot.ContinuityNotes)
	}
	compositePrompt := appendNegativePromptClause(strings.Join(parts, ". "), proj.Script.NegativePrompt)

	roleName := ""
	if speaker != nil {
		roleName = speaker.Name
	}
	idHint := fmt.Sprintf("shot_kf_%s_%d", shot.ID, time.Now().UnixMilli())
	tags := []string{"短剧画布", "分镜首帧", fmt.Sprintf("第%d镜", shot.Index)}
	lookupDB := e.db
	if lookupDB == nil {
		lookupDB = db.GetDB()
	}
	derivedFrom := db.ResolveImageDerivedFromURLs(lookupDB, refImageURLs)

	degraded := false
	statusNote := ""

	lockedOrSelected := e.pickImageModel(proj)
	lockedProv := e.imageProviderForModel(lockedOrSelected)

	if len(refImageURLs) > 0 && e.canEditWithRefs() && (lockedProv == "gemini" || lockedProv == "chatgpt" || lockedProv == "") {
		var sources []editImageInput
		for idx, ref := range refImageURLs {
			if idx >= 4 {
				break
			}
			data, ct, err := e.loadImageBytes(ctx, ref)
			if err == nil && len(data) > 0 {
				ext := ".png"
				if strings.Contains(ct, "jpeg") || strings.Contains(ct, "jpg") {
					ext = ".jpg"
				}
				sources = append(sources, editImageInput{
					Data:        data,
					Filename:    fmt.Sprintf("ref-%d%s", idx+1, ext),
					ContentType: ct,
				})
			}
		}
		if len(sources) > 0 {
			editPrompt := compositePrompt + ". Strictly preserve the face, hairstyle, outfit and architectural lighting from the attached reference anchor images."
			editModel := "gpt-image-1"
			if isGeminiImageModel(strings.ToLower(lockedOrSelected)) && e.hasRegistryCreds("gemini") {
				editModel = lockedOrSelected
			} else if (e.pool == nil || (e.pool.Stats().Active-e.pool.Stats().FreeCount-e.pool.Stats().NoAuthCount) <= 0) && e.hasRegistryCreds("gemini") {
				editModel = "gemini-2.5-flash-image"
			}
			imgURL, b64, _, editErr := e.imageHandler.EditImageData(ctx, editPrompt, editModel, size, sources)
			if editErr == nil {
				asset, pErr := e.persistImage(ctx, proj, idHint, imgURL, b64, compositePrompt, editModel+" (refs-lock)", size, "storyboard_frame", roleName, shot.Index, tags, batchID, derivedFrom)
				if pErr == nil {
					return asset, editModel + " (refs-lock)", false, "多参考图视觉锁定生成", nil
				}
			} else {
				degraded = true
				statusNote = "参考图编辑失败，已降级为文生图"
			}
		}
	}

	model := lockedOrSelected
	if model == "" {
		return drama.AssetSpec{}, "", false, "", fmt.Errorf("当前无可用生图凭据，请在「能力设置」或「配置云端 API Key」中配置硅基流动/百炼/即梦/ChatGPT 生图账号")
	}
	imgURL, b64, usedModel, err := e.imageHandler.GenerateImageData(ctx, compositePrompt, model, size)
	if err != nil {
		return drama.AssetSpec{}, "", false, "", err
	}
	if usedModel == "" {
		usedModel = model
	}
	asset, err := e.persistImage(ctx, proj, idHint, imgURL, b64, compositePrompt, usedModel, size, "storyboard_frame", roleName, shot.Index, tags, batchID, derivedFrom)
	return asset, usedModel, degraded, statusNote, err
}

func normalizeDramaTTSEngine(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "edge", "edge_tts", "edge-tts":
		return "edge_tts"
	case "local", "local_tts", "kokoro":
		return "local_tts"
	case "dashscope", "aliyun", "bailian":
		return "dashscope"
	case "siliconflow", "sf":
		return "siliconflow"
	case "chatgpt", "openai":
		return "chatgpt"
	default:
		return ""
	}
}

func isTTSProviderAllowed(allowed []string, engine string) bool {
	if len(allowed) == 0 {
		return true
	}
	target := normalizeDramaTTSEngine(engine)
	for _, item := range allowed {
		if normalizeDramaTTSEngine(item) == target {
			return true
		}
	}
	return false
}

func (e *GatewayDramaExecutor) GenerateTTS(ctx context.Context, proj *drama.DramaProject, shot drama.ShotSpec, speaker *drama.CharacterSpec) (drama.AssetSpec, float64, error) {
	if e.audioHandler == nil {
		return drama.AssetSpec{}, 0, fmt.Errorf("audio handler not initialized")
	}
	text := strings.TrimSpace(shot.Dialogue)
	if text == "" {
		text = strings.TrimSpace(shot.Action)
	}
	if text == "" {
		return drama.AssetSpec{}, 0, fmt.Errorf("shot dialogue and action are empty")
	}

	engine := ""
	voiceID := ""
	speed := 1.0
	if speaker != nil {
		engine = normalizeDramaTTSEngine(speaker.Voice.Engine)
		voiceID = strings.TrimSpace(speaker.Voice.ID)
		if speaker.Voice.Speed > 0 {
			speed = speaker.Voice.Speed
		}
	}
	defaultEngine := normalizeDramaTTSEngine(proj.Script.DefaultTTSEngine)
	defaultVoice := strings.TrimSpace(proj.Script.DefaultTTSVoiceID)
	if engine == "" {
		engine = defaultEngine
		voiceID = defaultVoice
	}
	if voiceID == "" && defaultVoice != "" && (engine == "" || engine == defaultEngine) {
		voiceID = defaultVoice
	}
	if engine == "" {
		engine = "edge_tts"
	}
	if !isTTSProviderAllowed(proj.Script.AllowedTTSProviders, engine) {
		if defaultEngine != "" && isTTSProviderAllowed(proj.Script.AllowedTTSProviders, defaultEngine) {
			engine = defaultEngine
			voiceID = defaultVoice
		} else {
			engine = ""
			for _, candidate := range proj.Script.AllowedTTSProviders {
				if normalized := normalizeDramaTTSEngine(candidate); normalized != "" && normalized != "chatgpt" {
					engine = normalized
					break
				}
			}
			if engine == "" {
				return drama.AssetSpec{}, 0, fmt.Errorf("TTS 白名单中没有画布可用的直连引擎")
			}
			voiceID = ""
		}
	}
	if voiceID == "" {
		voiceID = "zh-CN-YunxiNeural"
	}

	audioBytes, usedProv, usedVoice, err := e.audioHandler.SynthesizeSpeechDataWithPreferredProvider(ctx, text, voiceID, "tts-1", engine, speed)
	if err != nil {
		return drama.AssetSpec{}, 0, err
	}
	if usedVoice == "" {
		usedVoice = voiceID
	}

	idHint := fmt.Sprintf("shot_aud_%s_%d", shot.ID, time.Now().UnixMilli())
	localURL := ""
	if me, ok := e.storageEngine.(storage.MediaStorageEngine); ok {
		if savedURL, _, saveErr := me.SaveInCategory(ctx, "audio", idHint, audioBytes, "audio/mpeg"); saveErr == nil && savedURL != "" {
			localURL = savedURL
		}
	}
	if localURL == "" {
		localURL = "data:audio/mpeg;base64," + base64.StdEncoding.EncodeToString(audioBytes)
	}

	sum := sha256.Sum256(audioBytes)
	// 优先使用纯 Go 音频物理时长探测（MP3/WAV/OGG），仅在格式无法识别时回退字数估算
	actualDur, _ := drama.ProbeAudioDuration(audioBytes)
	if actualDur <= 0 {
		runeLen := utf8.RuneCountInString(text)
		actualDur = float64(runeLen) / (4.2 * speed)
		if actualDur < 1.8 {
			actualDur = 1.8
		}
	}

	// 将短剧分镜配音持久化至 audio_generation_records，补齐跨媒体血缘
	roleName := ""
	if speaker != nil {
		roleName = strings.TrimSpace(speaker.Name)
	}
	var audDerived []string
	if proj != nil && shot.Keyframe != "" {
		if kfAsset, ok := proj.Assets[shot.Keyframe]; ok && kfAsset.URL != "" {
			lookupDB := e.db
			if lookupDB == nil {
				lookupDB = db.GetDB()
			}
			audDerived = db.ResolveImageDerivedFromURLs(lookupDB, []string{kfAsset.URL})
		}
	}
	var persistBlob []byte
	if !strings.HasPrefix(localURL, "/storage/") {
		persistBlob = audioBytes
	}
	var projID, projTitle string
	if proj != nil {
		projID = proj.ID
		projTitle = proj.Script.Title
	}
	e.audioHandler.RecordAudioHistoryWithMeta(
		idHint, usedVoice, usedProv, usedProv, text, localURL, speed, actualDur, persistBlob,
		AudioLineageMeta{
			ProjectID:    projID,
			ProjectTitle: projTitle,
			RoleName:     roleName,
			ShotIndex:    shot.Index,
			Source:       "drama_canvas",
			DerivedFrom:  audDerived,
		},
	)

	return drama.AssetSpec{
		ID:        "asset_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
		Kind:      "audio",
		URL:       localURL,
		SHA256:    hex.EncodeToString(sum[:]),
		Model:     usedProv,
		Prompt:    text,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}, actualDur, nil
}

// ─── P2: 多阶段拆剧本（带 JSON 校验与修复重试） ─────────────────────────

func extractCleanJSON(raw string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.ReplaceAll(cleaned, "```json", "")
	cleaned = strings.ReplaceAll(cleaned, "```", "")
	cleaned = strings.TrimSpace(cleaned)
	startObj := strings.Index(cleaned, "{")
	endObj := strings.LastIndex(cleaned, "}")
	if startObj >= 0 && endObj > startObj {
		return cleaned[startObj : endObj+1], nil
	}
	startArr := strings.Index(cleaned, "[")
	endArr := strings.LastIndex(cleaned, "]")
	if startArr >= 0 && endArr > startArr {
		return cleaned[startArr : endArr+1], nil
	}
	return "", fmt.Errorf("no JSON object or array found in LLM output")
}

func (e *GatewayDramaExecutor) scriptModel(proj *drama.DramaProject) string {
	if proj != nil && strings.TrimSpace(proj.Script.ScriptModelOverride) != "" {
		return strings.TrimSpace(proj.Script.ScriptModelOverride)
	}
	return "auto"
}

func (e *GatewayDramaExecutor) callJSONWithRepair(
	ctx context.Context,
	systemPrompt, userPrompt, model string,
	parseAndValidate func(jsonStr string) error,
) error {
	if e.chatExec == nil {
		return fmt.Errorf("chat executor not initialized")
	}
	curPrompt := userPrompt
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		raw, err := e.chatExec(ctx, systemPrompt, curPrompt, false, model)
		if err != nil {
			lastErr = err
			continue
		}
		jsonStr, jErr := extractCleanJSON(raw)
		if jErr != nil {
			lastErr = jErr
			curPrompt = fmt.Sprintf("%s\n\n上次输出格式校验失败：%v。\n请严格只输出合法 JSON，不要包含 Markdown 或多余解释。", userPrompt, jErr)
			continue
		}
		if vErr := parseAndValidate(jsonStr); vErr != nil {
			lastErr = vErr
			curPrompt = fmt.Sprintf("%s\n\n上次输出的 JSON 结构校验失败：%v。\n请修复上述字段问题并严格输出合法 JSON。", userPrompt, vErr)
			continue
		}
		return nil
	}
	return lastErr
}

func (e *GatewayDramaExecutor) AnalyzeScript(ctx context.Context, proj *drama.DramaProject) ([]drama.BeatSpec, error) {
	model := e.scriptModel(proj)
	if strings.TrimSpace(proj.Script.Outline) == "" {
		return nil, fmt.Errorf("剧本梗概为空")
	}
	sys := `你是短剧总编剧。请把输入剧本拆解为 4~8 个关键故事节拍（beats），输出纯 JSON：
{"beats":[{"id":"b1","summary":"节拍剧情摘要","conflict":"核心冲突或悬念","hook_score":0.92}]}`
	user := fmt.Sprintf("剧名：%s\n题材：%s\n风格：%s\n剧本梗概：%s",
		proj.Script.Title, proj.Script.Genre, proj.Script.Style, proj.Script.Outline)

	var out struct {
		Beats []drama.BeatSpec `json:"beats"`
	}
	err := e.callJSONWithRepair(ctx, sys, user, model, func(js string) error {
		if err := json.Unmarshal([]byte(js), &out); err != nil {
			return err
		}
		if len(out.Beats) == 0 {
			return fmt.Errorf("beats 不能为空")
		}
		for i := range out.Beats {
			if out.Beats[i].ID == "" {
				out.Beats[i].ID = fmt.Sprintf("b%d", i+1)
			}
			if strings.TrimSpace(out.Beats[i].Summary) == "" {
				return fmt.Errorf("beats[%d].summary 不能为空", i)
			}
		}
		return nil
	})
	return out.Beats, err
}

func (e *GatewayDramaExecutor) SelectHighlights(ctx context.Context, proj *drama.DramaProject) ([]string, error) {
	model := e.scriptModel(proj)
	if len(proj.Analysis.Beats) == 0 {
		return nil, fmt.Errorf("缺少故事节拍分析结果")
	}
	targetDur := proj.Script.TargetDurationSec
	if targetDur <= 0 {
		targetDur = 30
	}
	maxBeats := int(math.Max(2, math.Min(6, math.Round(float64(targetDur)/6.0))))
	beatsJSON, _ := json.Marshal(proj.Analysis.Beats)
	sys := fmt.Sprintf(`你是短剧剪辑导演。请从故事节拍中挑选最具戏剧张力和传播爆点的 %d 个高光节拍 ID，输出纯 JSON：
{"highlight_beat_ids":["b1","b3"]}`, maxBeats)
	user := fmt.Sprintf("目标短剧时长：%d 秒\n全部节拍：%s", targetDur, string(beatsJSON))

	var out struct {
		HighlightBeatIDs []string `json:"highlight_beat_ids"`
	}
	err := e.callJSONWithRepair(ctx, sys, user, model, func(js string) error {
		if err := json.Unmarshal([]byte(js), &out); err != nil {
			return err
		}
		if len(out.HighlightBeatIDs) == 0 {
			return fmt.Errorf("highlight_beat_ids 不能为空")
		}
		return nil
	})
	return out.HighlightBeatIDs, err
}

func (e *GatewayDramaExecutor) BuildCharacters(ctx context.Context, proj *drama.DramaProject) ([]drama.CharacterSpec, error) {
	model := e.scriptModel(proj)
	beatsJSON, _ := json.Marshal(proj.Analysis.Beats)
	sys := `你是短剧美术与选角导演。根据高光剧情生成 2~4 个核心角色（含旁白如需要），输出纯 JSON：
{"characters":[{"id":"char-1","name":"角色名","role":"主角/女主/反派/旁白","appearance_bible":"极其详尽的外貌发型服饰特征（用于多镜头锁定）","voice_hint":"稳重男声/清亮女声/旁白"}]}`
	user := fmt.Sprintf("剧名：%s\n风格：%s\n高光节拍：%v\n节拍详情：%s",
		proj.Script.Title, proj.Script.Style, proj.Analysis.HighlightBeatIDs, string(beatsJSON))

	var out struct {
		Characters []struct {
			ID              string `json:"id"`
			Name            string `json:"name"`
			Role            string `json:"role"`
			AppearanceBible string `json:"appearance_bible"`
			VoiceHint       string `json:"voice_hint"`
		} `json:"characters"`
	}
	err := e.callJSONWithRepair(ctx, sys, user, model, func(js string) error {
		if err := json.Unmarshal([]byte(js), &out); err != nil {
			return err
		}
		if len(out.Characters) == 0 {
			return fmt.Errorf("characters 不能为空")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	colors := []string{"#2563eb", "#ec4899", "#ef4444", "#8b5cf6", "#10b981", "#f59e0b"}
	res := make([]drama.CharacterSpec, 0, len(out.Characters))
	for i, c := range out.Characters {
		cid := c.ID
		if cid == "" {
			cid = fmt.Sprintf("char-%d", i+1)
		}
		hint := c.Role + c.VoiceHint
		voiceID := "zh-CN-YunxiNeural"
		voiceName := "云希 (Yunxi · 青年/解说)"
		if strings.Contains(hint, "女") || strings.Contains(hint, "千金") {
			voiceID = "zh-CN-XiaoxiaoNeural"
			voiceName = "晓晓 (Xiaoxiao · 知性女主)"
		} else if strings.Contains(hint, "反") || strings.Contains(hint, "霸") {
			voiceID = "zh-CN-YunyangNeural"
			voiceName = "云扬 (Yunyang · 沉稳霸总)"
		}
		res = append(res, drama.CharacterSpec{
			ID:              cid,
			Name:            c.Name,
			Role:            c.Role,
			AvatarColor:     colors[i%len(colors)],
			AppearanceBible: c.AppearanceBible,
			Voice: drama.VoiceSpec{
				Engine: "edge-tts",
				ID:     voiceID,
				Name:   voiceName,
				Speed:  1.0,
			},
		})
	}
	return res, nil
}

func (e *GatewayDramaExecutor) BuildScenes(ctx context.Context, proj *drama.DramaProject) ([]drama.SceneSpec, error) {
	model := e.scriptModel(proj)
	beatsJSON, _ := json.Marshal(proj.Analysis.Beats)
	sys := `你是短剧场景概念师。根据高光剧情设计 1~3 个核心固定场景，输出纯 JSON：
{"scenes":[{"id":"scene-1","name":"场景名称","environment":"环境建筑陈设天气细节","lighting":"光影色调"}]}`
	user := fmt.Sprintf("剧名：%s\n风格：%s\n高光节拍：%v\n节拍详情：%s",
		proj.Script.Title, proj.Script.Style, proj.Analysis.HighlightBeatIDs, string(beatsJSON))

	var out struct {
		Scenes []drama.SceneSpec `json:"scenes"`
	}
	err := e.callJSONWithRepair(ctx, sys, user, model, func(js string) error {
		if err := json.Unmarshal([]byte(js), &out); err != nil {
			return err
		}
		if len(out.Scenes) == 0 {
			return fmt.Errorf("scenes 不能为空")
		}
		for i := range out.Scenes {
			if out.Scenes[i].ID == "" {
				out.Scenes[i].ID = fmt.Sprintf("scene-%d", i+1)
			}
		}
		return nil
	})
	return out.Scenes, err
}

func (e *GatewayDramaExecutor) BuildShots(ctx context.Context, proj *drama.DramaProject) ([]drama.ShotSpec, error) {
	model := e.scriptModel(proj)
	beatsJSON, _ := json.Marshal(proj.Analysis.Beats)
	charsJSON, _ := json.Marshal(proj.Characters)
	scenesJSON, _ := json.Marshal(proj.Scenes)
	sys := `你是短剧分镜导演。根据高光节拍、角色与场景，拆解为 4~6 个高张力分镜，输出纯 JSON：
{"shots":[{"id":"shot-1","index":1,"beat_id":"b1","speaker_id":"char-1","scene_id":"scene-1","continuous":false,"shot_type":"中景","camera_move":"缓推镜头 (Push In)","dialogue":"角色台词(20-45字)","action":"人物动作表情构图","continuity_notes":"衔接说明","duration_sec":4.5}]}`
	user := fmt.Sprintf("高光节拍：%v\n节拍：%s\n角色：%s\n场景：%s",
		proj.Analysis.HighlightBeatIDs, string(beatsJSON), string(charsJSON), string(scenesJSON))

	var out struct {
		Shots []drama.ShotSpec `json:"shots"`
	}
	err := e.callJSONWithRepair(ctx, sys, user, model, func(js string) error {
		if err := json.Unmarshal([]byte(js), &out); err != nil {
			return err
		}
		if len(out.Shots) == 0 {
			return fmt.Errorf("shots 不能为空")
		}
		for i := range out.Shots {
			if out.Shots[i].ID == "" {
				out.Shots[i].ID = fmt.Sprintf("shot-%d", i+1)
			}
			out.Shots[i].Index = i + 1
			if out.Shots[i].DurationSec <= 0 {
				out.Shots[i].DurationSec = 4.5
			}
			if out.Shots[i].Transition == "" {
				out.Shots[i].Transition = "cut"
			}
		}
		return nil
	})
	return out.Shots, err
}

// ─── P2: 视频生成与重启按 task_id 续轮询 ────────────────────────────────

func (e *GatewayDramaExecutor) pickVideoModel(proj *drama.DramaProject, hasAudio bool) string {
	var allowed []string
	policy := ""
	override := ""
	lockedModel := ""
	lockedProv := ""
	if proj != nil {
		allowed = proj.Script.AllowedVideoProviders
		policy = proj.Script.RoutingPolicy
		override = strings.TrimSpace(proj.Script.VideoModelOverride)
		lockedModel = strings.TrimSpace(proj.Script.LockedVideoModel)
		lockedProv = strings.TrimSpace(proj.Script.LockedVideoProvider)
	}

	if override != "" && !strings.EqualFold(override, "auto") {
		prov := resolveVideoProviderName(override)
		if isProviderAllowed(allowed, prov) && e.videoHandler != nil && e.videoHandler.hasActiveCredentials(prov) {
			if prov == "meta_muse" && !hasAudio && strings.EqualFold(override, "muse-talk") {
				return "muse-video"
			}
			return override
		}
	}
	if lockedModel != "" && e.videoHandler != nil {
		if lockedProv == "" {
			lockedProv = resolveVideoProviderName(lockedModel)
		}
		if isProviderAllowed(allowed, lockedProv) && e.videoHandler.hasActiveCredentials(lockedProv) {
			if lockedProv == "meta_muse" {
				if !hasAudio {
					return "muse-video"
				}
				return "muse-talk"
			}
			return lockedModel
		}
	}

	prov, model := e.deterministicVideoCandidate(policy, override, allowed, hasAudio)
	if proj != nil && model != "" {
		proj.Script.LockedVideoProvider = prov
		proj.Script.LockedVideoModel = model
	}
	return model
}

func buildVideoPromptWithLockExemption(proj *drama.DramaProject, shot drama.ShotSpec, hasFirstFrameImage bool) string {
	if p := strings.TrimSpace(shot.PolishedVideoPrompt); p != "" {
		return p
	}
	var parts []string
	if shot.CameraMove != "" {
		parts = append(parts, shot.CameraMove)
	}
	if shot.Action != "" {
		parts = append(parts, shot.Action)
	}
	if shot.BlockingNote != "" {
		parts = append(parts, "Blocking: "+shot.BlockingNote)
	}
	if hasFirstFrameImage {
		// 图生视频已挂载首帧图，遵循 LOCK-* 条件豁免原则：不重复堆砌静态服装/外貌词，避免模型重绘冲突
		parts = append(parts, "Strict first-frame lock: keep face, hairpins, outfit, and background 100% identical to frame 0")
		if drama.IsTalkingShot(proj, shot) {
			parts = append(parts, "Natural subtle lip-sync, avoid exaggerated mouth distortion")
		} else {
			parts = append(parts, "Keep mouth closed with natural expression, no lip-sync, subtle natural motion only")
		}
		if style := effectiveStyleText(proj); style != "" {
			parts = append(parts, "Motion style: "+style)
		}
		return strings.Join(parts, ", ")
	}
	// 文生视频无参考图时，注入角色外貌圣经与 LOCK-* 约束
	if proj != nil {
		for i := range proj.Characters {
			if proj.Characters[i].ID == shot.SpeakerID {
				ch := &proj.Characters[i]
				parts = append(parts, fmt.Sprintf("%s (%s): %s", ch.Name, ch.Role, ch.AppearanceBible))
				if lk := formatCharacterLocksText(ch); lk != "" {
					parts = append(parts, "Continuity locks: "+lk)
				}
				break
			}
		}
		if style := effectiveStyleText(proj); style != "" {
			parts = append(parts, style)
		}
	}
	return strings.Join(parts, ", ")
}

func (e *GatewayDramaExecutor) GenerateOrPollVideo(
	ctx context.Context,
	proj *drama.DramaProject,
	shot drama.ShotSpec,
	existingTaskID string,
	onTaskID func(taskID string),
) (drama.AssetSpec, string, bool, string, error) {
	if e.videoHandler == nil {
		return drama.AssetSpec{}, "ken_burns", true, "视频处理器未初始化，使用 Ken Burns 动效", nil
	}

	imageURL := ""
	if shot.Keyframe != "" {
		if a, ok := proj.Assets[shot.Keyframe]; ok {
			imageURL = a.URL
		}
	}
	audioRoute := strings.ToLower(strings.TrimSpace(shot.AudioRoute))
	if audioRoute == "" && proj != nil {
		audioRoute = strings.ToLower(strings.TrimSpace(proj.Script.AudioRouteDefault))
	}
	isTalking := drama.IsTalkingShot(proj, shot)
	audioURL := ""
	if audioRoute != "same_pass" && isTalking && shot.Audio != "" {
		if a, ok := proj.Assets[shot.Audio]; ok {
			audioURL = a.URL
		}
	}

	model := e.pickVideoModel(proj, isTalking && audioURL != "")
	taskID := strings.TrimSpace(existingTaskID)

	if taskID == "" {
		if model == "" {
			allowFallback := true
			if proj != nil && proj.Script.AutoFallbackKenBurns != nil {
				allowFallback = *proj.Script.AutoFallbackKenBurns
			}
			if allowFallback {
				return drama.AssetSpec{}, "ken_burns", true, "当前允许的视频通道均无可用凭据，已自动切换 Ken Burns 运镜", nil
			}
			return drama.AssetSpec{}, "", false, "", fmt.Errorf("当前允许的视频通道均无可用凭据（已关闭 Ken Burns 自动降级）")
		}
		dur := int(math.Round(shot.DurationSec))
		if dur < 4 {
			dur = 4
		}
		if dur > 10 {
			dur = 10
		}
		aspectRatio := strings.TrimSpace(proj.Script.AspectRatio)
		if info, ok := findVideoModelInfo(model); ok {
			if info.MaxDuration > 0 && dur > info.MaxDuration {
				dur = info.MaxDuration
			}
			if aspectRatio != "" && !modelSupportsAspectRatio(info, aspectRatio) {
				aspectRatio = ""
			}
		}
		roleName := ""
		if proj != nil && shot.SpeakerID != "" {
			for i := range proj.Characters {
				if proj.Characters[i].ID == shot.SpeakerID {
					roleName = strings.TrimSpace(proj.Characters[i].Name)
					break
				}
			}
		}
		var projID, projTitle, seriesID, epID string
		var epNum int
		if proj != nil {
			projID = proj.ID
			projTitle = proj.Script.Title
			seriesID = proj.SeriesID
			epNum = proj.EpisodeNumber
			if epNum > 0 {
				epID = fmt.Sprintf("ep%02d", epNum)
			} else {
				epID = proj.ID
			}
		}
		museMode := "auto"
		if strings.EqualFold(drama.MuseSessionPolicyFromContext(ctx), "legacy_primary") {
			museMode = "legacy"
		}
		requiredVaultIDs := collectShotRequiredVaultAssetIDs(proj, shot)
		prompt := buildVideoPromptWithLockExemption(proj, shot, imageURL != "")
		sub, err := e.videoHandler.SubmitVideoTaskInternal(VideoGenerationRequest{
			Model:                 model,
			Prompt:                prompt,
			ImageURL:              imageURL,
			AudioURL:              audioURL,
			Duration:              dur,
			AspectRatio:           aspectRatio,
			NoMockFallback:        true,
			ProjectID:             projID,
			ProjectTitle:          projTitle,
			SeriesID:              seriesID,
			EpisodeID:             epID,
			EpisodeNumber:         epNum,
			ShotID:                shot.ID,
			MuseSessionMode:       museMode,
			RequiredVaultAssetIDs: requiredVaultIDs,
			RoleName:              roleName,
			ShotIndex:             shot.Index,
			Source:                "drama_canvas",
		})
		if err != nil {
			if errors.Is(err, ErrNoVideoProvider) {
				return drama.AssetSpec{}, "ken_burns", true, "无可用视频算力凭据，已诚实切换 Ken Burns 运镜", nil
			}
			return drama.AssetSpec{}, "", false, "", err
		}
		taskID = sub.TaskID
		if onTaskID != nil {
			onTaskID(taskID)
		}
	}

	ticker := time.NewTicker(2500 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(5 * time.Minute)

	for time.Now().Before(deadline) {
		task, ok := e.videoHandler.GetVideoTaskInternal(taskID)
		if ok {
			switch task.Status {
			case "SUCCEEDED":
				if task.ExpectedBytes > 0 && task.FileSize > 0 && task.FileSize < task.ExpectedBytes {
					return drama.AssetSpec{}, "", false, "", fmt.Errorf("视频文件截断 (%d < expected %d bytes)，拒绝标记为就绪", task.FileSize, task.ExpectedBytes)
				}
				if task.LocalFilePath != "" {
					if mp4Err := ValidateMP4FileIfBMFF(task.LocalFilePath); mp4Err != nil {
						return drama.AssetSpec{}, "", false, "", fmt.Errorf("视频 MP4 完整性校验失败，拒绝标记为就绪: %w", mp4Err)
					}
				}
				playURL := task.LocalURL
				if playURL == "" {
					playURL = "/v1/videos/files/" + task.TaskID
				}
				if task.Provider == "meta_muse" &&
					!drama.IsShotMediaCandidate(ctx) &&
					!strings.EqualFold(drama.MuseSessionPolicyFromContext(ctx), "legacy_primary") &&
					(task.MuseBindingID != "" || task.MuseWorkspaceDir != "") {
					confirmDramaShotToMuseWorkspace(ctx, e.registry, proj, shot, task)
				}
				return drama.AssetSpec{
					ID:        "asset_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
					Kind:      "video",
					URL:       playURL,
					Model:     task.Model,
					Prompt:    task.Prompt,
					TaskID:    task.TaskID,
					CreatedAt: time.Now().UTC().Format(time.RFC3339),
				}, task.Model, false, fmt.Sprintf("%s (%s) 出片完成", task.Provider, task.Model), nil
			case "FAILED":
				return drama.AssetSpec{}, "ken_burns", true, fmt.Sprintf("视频生成失败(%s)，已降级 Ken Burns 动效", task.ErrorMsg), nil
			}
		}
		select {
		case <-ctx.Done():
			return drama.AssetSpec{}, "", false, "", ctx.Err()
		case <-ticker.C:
		}
	}

	return drama.AssetSpec{}, "ken_burns", true, "视频轮询超时，已降级 Ken Burns 动效", nil
}

// ─── P3: 可选外部 FFmpeg 成片渲染服务 (RENDER_SERVICE_URL) ────────────────

func (e *GatewayDramaExecutor) RenderMP4(ctx context.Context, proj *drama.DramaProject) (drama.AssetSpec, bool, string, error) {
	renderURL := strings.TrimRight(strings.TrimSpace(os.Getenv("RENDER_SERVICE_URL")), "/")
	if renderURL == "" {
		return drama.AssetSpec{}, true, "未配置 RENDER_SERVICE_URL，已回退前端 Canvas+MediaRecorder 合成", nil
	}
	showSubs := true
	if proj.Script.ShowSubtitles != nil {
		showSubs = *proj.Script.ShowSubtitles
	}
	gatewayBase := strings.TrimSpace(os.Getenv("INTERNAL_GATEWAY_URL"))
	if gatewayBase == "" {
		port := strings.TrimSpace(os.Getenv("SERVER_PORT"))
		if port == "" {
			port = "18080"
		}
		gatewayBase = "http://127.0.0.1:" + port
	}
	payload := map[string]interface{}{
		"project_id":       proj.ID,
		"title":            proj.Script.Title,
		"aspect_ratio":     proj.Script.AspectRatio,
		"timeline":         proj.Timeline,
		"shots":            proj.Shots,
		"bgm_url":          proj.Script.BGMURL,
		"bgm_volume":       proj.Script.BGMVolume,
		"show_subtitles":   showSubs,
		"gateway_base_url": gatewayBase,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return drama.AssetSpec{}, false, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, renderURL+"/render", bytes.NewReader(body))
	if err != nil {
		return drama.AssetSpec{}, false, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return drama.AssetSpec{}, true, fmt.Sprintf("外部渲染服务不可达(%v)，已回退前端合成", err), nil
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return drama.AssetSpec{}, false, "", fmt.Errorf("render service HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBytes)))
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	idHint := fmt.Sprintf("drama_mp4_%s_%d", proj.ID, time.Now().UnixMilli())
	if strings.Contains(ct, "video/mp4") || strings.Contains(ct, "application/octet-stream") {
		mp4Bytes, rErr := io.ReadAll(io.LimitReader(resp.Body, 200<<20))
		if rErr != nil {
			return drama.AssetSpec{}, false, "", rErr
		}
		localURL := ""
		if me, ok := e.storageEngine.(storage.MediaStorageEngine); ok {
			if savedURL, _, sErr := me.SaveInCategory(ctx, "videos", idHint, mp4Bytes, "video/mp4"); sErr == nil {
				localURL = savedURL
			}
		}
		if localURL == "" {
			outDir := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos"))
			if mkErr := os.MkdirAll(outDir, 0755); mkErr == nil {
				outPath := filepath.Join(outDir, idHint+".mp4")
				if wErr := os.WriteFile(outPath, mp4Bytes, 0644); wErr == nil {
					localURL = "/v1/videos/files/" + idHint
				}
			}
		}
		sum := sha256.Sum256(mp4Bytes)
		return drama.AssetSpec{
			ID:        "asset_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
			Kind:      "video",
			URL:       localURL,
			SHA256:    hex.EncodeToString(sum[:]),
			Model:     "ffmpeg-render-service",
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}, false, "外部 FFmpeg 服务端渲染完成", nil
	}

	var jsonResp struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&jsonResp); err != nil || jsonResp.URL == "" {
		return drama.AssetSpec{}, false, "", fmt.Errorf("invalid render service response")
	}
	finalURL := strings.TrimSpace(jsonResp.URL)
	var shaHex string
	if strings.HasPrefix(finalURL, "http://") || strings.HasPrefix(finalURL, "https://") {
		if dlReq, dlErr := http.NewRequestWithContext(ctx, http.MethodGet, finalURL, nil); dlErr == nil {
			if dlResp, dlDoErr := client.Do(dlReq); dlDoErr == nil {
				func() {
					defer dlResp.Body.Close()
					if dlResp.StatusCode >= 200 && dlResp.StatusCode < 300 {
						if mp4Bytes, rErr := io.ReadAll(io.LimitReader(dlResp.Body, 200<<20)); rErr == nil && len(mp4Bytes) > 0 {
							if me, ok := e.storageEngine.(storage.MediaStorageEngine); ok {
								if savedURL, _, sErr := me.SaveInCategory(ctx, "videos", idHint, mp4Bytes, "video/mp4"); sErr == nil && savedURL != "" {
									finalURL = savedURL
								}
							}
							sum := sha256.Sum256(mp4Bytes)
							shaHex = hex.EncodeToString(sum[:])
						}
					}
				}()
			}
		}
	}
	return drama.AssetSpec{
		ID:        "asset_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
		Kind:      "video",
		URL:       finalURL,
		SHA256:    shaHex,
		Model:     "ffmpeg-render-service",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}, false, "外部 FFmpeg 服务端渲染完成", nil
}

// ─── ADR-0028 PR 2: 短剧作用域推导、按需资产收集与 manifest.md 自动刷新 ──────────

func buildDramaMuseScopeInput(proj *drama.DramaProject, shotID string) provider.MuseScopeInput {
	if proj == nil {
		return provider.MuseScopeInput{
			ScopeType: provider.MuseScopeTypeDramaEpisode,
			ShotID:    strings.TrimSpace(shotID),
		}
	}
	epID := ""
	if proj.EpisodeNumber > 0 {
		epID = fmt.Sprintf("ep%02d", proj.EpisodeNumber)
	} else {
		epID = proj.ID
	}
	return provider.MuseScopeInput{
		ScopeType:     provider.MuseScopeTypeDramaEpisode,
		SeriesID:      proj.SeriesID,
		ProjectID:     proj.ID,
		ProjectTitle:  proj.Script.Title,
		EpisodeID:     epID,
		EpisodeNumber: proj.EpisodeNumber,
		ShotID:        strings.TrimSpace(shotID),
	}
}

func collectShotRequiredVaultAssetIDs(proj *drama.DramaProject, shot drama.ShotSpec) []string {
	if proj == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	add := func(id string) {
		clean := strings.TrimSpace(id)
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}

	charIDs := make(map[string]bool)
	if strings.TrimSpace(shot.SpeakerID) != "" {
		charIDs[strings.TrimSpace(shot.SpeakerID)] = true
	}
	for _, cid := range shot.CharacterIDs {
		if strings.TrimSpace(cid) != "" {
			charIDs[strings.TrimSpace(cid)] = true
		}
	}
	for _, cid := range shot.OnScreenCharacterIDs {
		if strings.TrimSpace(cid) != "" {
			charIDs[strings.TrimSpace(cid)] = true
		}
	}
	for i := range proj.Characters {
		ch := &proj.Characters[i]
		if charIDs[ch.ID] && ch.VaultAssetID != "" {
			add(ch.VaultAssetID)
		}
	}
	if strings.TrimSpace(shot.SceneID) != "" {
		for i := range proj.Scenes {
			if proj.Scenes[i].ID == shot.SceneID && proj.Scenes[i].VaultAssetID != "" {
				add(proj.Scenes[i].VaultAssetID)
			}
		}
	}
	if len(shot.PropIDs) > 0 {
		propSet := make(map[string]bool, len(shot.PropIDs))
		for _, pid := range shot.PropIDs {
			propSet[strings.TrimSpace(pid)] = true
		}
		for i := range proj.Props {
			if propSet[proj.Props[i].ID] && proj.Props[i].VaultAssetID != "" {
				add(proj.Props[i].VaultAssetID)
			}
		}
	}
	for _, aid := range append([]string{shot.Keyframe, shot.Audio}, shot.ReferenceAssetIDs...) {
		clean := strings.TrimSpace(aid)
		if clean == "" {
			continue
		}
		if a, ok := proj.Assets[clean]; ok && a.VaultAssetID != "" {
			add(a.VaultAssetID)
		} else if gormDB := db.GetDB(); gormDB != nil {
			var cnt int64
			if gormDB.Model(&db.UserAsset{}).Where("id = ?", clean).Count(&cnt).Error == nil && cnt > 0 {
				add(clean)
			}
		}
	}
	return out
}

func resolveVaultRefHashAndExt(vaultAssetID string) (string, string) {
	if strings.TrimSpace(vaultAssetID) == "" {
		return "00000000", ".png"
	}
	if gormDB := db.GetDB(); gormDB != nil {
		var ua db.UserAsset
		if err := gormDB.Select("content_hash,mime_type,type").Where("id = ?", strings.TrimSpace(vaultAssetID)).Limit(1).Take(&ua).Error; err == nil {
			hash := ua.ContentHash
			if hash == "" {
				hash = "00000000"
			}
			ext := ".png"
			mt := strings.ToLower(ua.MimeType)
			switch {
			case strings.Contains(mt, "jpeg"), strings.Contains(mt, "jpg"):
				ext = ".jpg"
			case strings.Contains(mt, "webp"):
				ext = ".webp"
			case strings.Contains(mt, "mpeg"), strings.Contains(mt, "mp3"):
				ext = ".mp3"
			case strings.Contains(mt, "wav"):
				ext = ".wav"
			case strings.Contains(mt, "mp4"), ua.Type == "video":
				ext = ".mp4"
			case ua.Type == "audio":
				ext = ".mp3"
			}
			return hash, ext
		}
	}
	return "00000000", ".png"
}

func buildDramaMuseManifestSnapshot(proj *drama.DramaProject, scope provider.MuseScope) provider.MuseManifestData {
	if proj == nil {
		return provider.MuseManifestData{
			ScopeKey:  scope.ScopeKey,
			ScopeType: scope.ScopeType,
		}
	}
	var lockPhrases []string
	var refs []provider.MuseManifestRef
	for i := range proj.Characters {
		ch := &proj.Characters[i]
		for _, lk := range ch.ContinuityLocks {
			if p := strings.TrimSpace(lk.Phrase); p != "" {
				lockPhrases = append(lockPhrases, ch.Name+":"+p)
			}
		}
		if ch.VaultAssetID != "" {
			h, ext := resolveVaultRefHashAndExt(ch.VaultAssetID)
			refs = append(refs, provider.MuseManifestRef{
				Kind:         "char",
				Name:         ch.Name,
				ID:           ch.ID,
				WorkspaceURI: provider.ToSandboxWorkspaceURI(provider.MuseWorkspaceRefPath(scope, "char", ch.ID, h, ext)),
				VaultAssetID: ch.VaultAssetID,
				Note:         ch.AppearanceBible,
			})
		}
	}
	for i := range proj.Scenes {
		sc := &proj.Scenes[i]
		if sc.VaultAssetID != "" {
			h, ext := resolveVaultRefHashAndExt(sc.VaultAssetID)
			refs = append(refs, provider.MuseManifestRef{
				Kind:         "scene",
				Name:         sc.Name,
				ID:           sc.ID,
				WorkspaceURI: provider.ToSandboxWorkspaceURI(provider.MuseWorkspaceRefPath(scope, "scene", sc.ID, h, ext)),
				VaultAssetID: sc.VaultAssetID,
				Note:         sc.Environment,
			})
		}
	}
	for i := range proj.Props {
		pr := &proj.Props[i]
		if pr.VaultAssetID != "" {
			h, ext := resolveVaultRefHashAndExt(pr.VaultAssetID)
			refs = append(refs, provider.MuseManifestRef{
				Kind:         "prop",
				Name:         pr.Name,
				ID:           pr.ID,
				WorkspaceURI: provider.ToSandboxWorkspaceURI(provider.MuseWorkspaceRefPath(scope, "prop", pr.ID, h, ext)),
				VaultAssetID: pr.VaultAssetID,
				Note:         pr.VisualPrompt,
			})
		}
	}
	return provider.MuseManifestData{
		ScopeKey:        scope.ScopeKey,
		ScopeType:       scope.ScopeType,
		Title:           proj.Script.Title,
		AspectRatio:     proj.Script.AspectRatio,
		StyleSnapshot:   effectiveStyleText(proj),
		ContinuityLocks: strings.Join(lockPhrases, "; "),
		Refs:            refs,
	}
}

func refreshDramaProjectMuseManifest(ctx context.Context, reg *provider.Registry, proj *drama.DramaProject) {
	if reg == nil || proj == nil {
		return
	}
	p, ok := reg.Get("meta_muse")
	if !ok || p == nil {
		return
	}
	muse, ok := p.(*provider.MetaMuseProvider)
	if !ok || muse == nil {
		return
	}
	scopeIn := buildDramaMuseScopeInput(proj, "")
	scope := provider.ResolveMuseScope(scopeIn)
	snap := buildDramaMuseManifestSnapshot(proj, scope)
	_, _ = muse.RefreshScopeManifest(ctx, scopeIn, "", snap)
}

func refreshDramaAnchorInManifest(ctx context.Context, reg *provider.Registry, proj *drama.DramaProject, kind, entityID, name, note string, va *db.UserAsset) {
	if reg == nil || proj == nil || va == nil {
		return
	}
	p, ok := reg.Get("meta_muse")
	if !ok || p == nil {
		return
	}
	muse, ok := p.(*provider.MetaMuseProvider)
	if !ok || muse == nil {
		return
	}
	scopeIn := buildDramaMuseScopeInput(proj, "")
	scope := provider.ResolveMuseScope(scopeIn)
	snap := buildDramaMuseManifestSnapshot(proj, scope)
	hash := va.ContentHash
	if hash == "" {
		hash = "00000000"
	}
	ext := ".png"
	if strings.Contains(strings.ToLower(va.MimeType), "jpeg") || strings.Contains(strings.ToLower(va.MimeType), "jpg") {
		ext = ".jpg"
	} else if strings.Contains(strings.ToLower(va.MimeType), "webp") {
		ext = ".webp"
	}
	provider.UpsertManifestRef(&snap, provider.MuseManifestRef{
		Kind:         kind,
		Name:         name,
		ID:           entityID,
		WorkspaceURI: provider.ToSandboxWorkspaceURI(provider.MuseWorkspaceRefPath(scope, kind, entityID, hash, ext)),
		VaultAssetID: va.ID,
		Note:         note,
	})
	_, _ = muse.RefreshScopeManifest(ctx, scopeIn, "", snap)
}

func confirmDramaShotToMuseWorkspace(ctx context.Context, registry *provider.Registry, proj *drama.DramaProject, shot drama.ShotSpec, task *VideoTask) {
	if registry == nil || task == nil {
		return
	}
	p, ok := registry.Get("meta_muse")
	if !ok || p == nil {
		return
	}
	muse, ok := p.(*provider.MetaMuseProvider)
	if !ok || muse == nil {
		return
	}
	var projID, seriesID, epID string
	if proj != nil {
		projID = proj.ID
		seriesID = proj.SeriesID
		if proj.EpisodeNumber > 0 {
			epID = fmt.Sprintf("ep%02d", proj.EpisodeNumber)
		} else {
			epID = proj.ID
		}
	}
	dur := int(math.Round(shot.DurationSec))
	if task.DurationSec > 0 {
		dur = int(math.Round(task.DurationSec))
	}
	if dur <= 0 {
		dur = task.Duration
	}
	_, _ = muse.ConfirmMuseWorkspaceFinal(ctx, task.AccountEmail, provider.MuseConfirmBindingRequest{
		BindingID:       task.MuseBindingID,
		SeriesID:        firstNonEmptyString(task.SeriesID, seriesID),
		ProjectID:       firstNonEmptyString(task.ProjectID, projID),
		EpisodeID:       firstNonEmptyString(task.EpisodeID, epID),
		ShotID:          firstNonEmptyString(task.ShotID, shot.ID),
		RootTaskID:      firstNonEmptyString(task.RootTaskID, task.TaskID),
		ConfirmedTaskID: task.TaskID,
		SourceVideoPath: task.UpstreamAssetPath,
		DurationSec:     dur,
		Note:            firstNonEmptyString(shot.Action, task.Prompt),
		WriteBackFinal:  true,
		ArchiveSideChat: true,
	})
}
