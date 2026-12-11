package db

import (
	"context"
	"encoding/json"
	"log"
	"net/url"
	"path"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// WorkLineageBackfillMetaKey 记录 ADR-0027 一次性历史作品血缘补全迁移是否已完成。
	WorkLineageBackfillMetaKey = "work_lineage_backfill_v1"

	maxDerivedFromEntries = 32
)

// WorkLineageBackfillStats 描述一次性血缘回填迁移的执行结果。
type WorkLineageBackfillStats struct {
	Skipped           bool `json:"skipped"`
	ScannedVideos     int  `json:"scanned_videos"`
	DerivedBackfilled int  `json:"derived_backfilled"`
	ProjectInherited  int  `json:"project_inherited"`
	ChainSynced       int  `json:"chain_synced"`
	UpdatedVideos     int  `json:"updated_videos"`
}

// NormalizeWorkKind 将媒体类型或短前缀归一化为 "image" | "video" | "audio"；无法识别时返回空串。
func NormalizeWorkKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "image", "img":
		return "image"
	case "video", "vid":
		return "video"
	case "audio", "aud":
		return "audio"
	default:
		return ""
	}
}

// FormatWorkRef 生成带媒体前缀的紧凑血缘引用（img:<id> / vid:<id> / aud:<id>）。
func FormatWorkRef(kind, id string) string {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return ""
	}
	switch NormalizeWorkKind(kind) {
	case "image":
		return "img:" + cleanID
	case "video":
		return "vid:" + cleanID
	case "audio":
		return "aud:" + cleanID
	default:
		return cleanID
	}
}

// ParseWorkRef 解析 derived_from 中的引用编码（如 img:<id> / vid:<id> / aud:<id> 或无前缀裸 ID）。
func ParseWorkRef(raw string) (kind string, id string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	if idx := strings.Index(trimmed, ":"); idx > 0 {
		prefix := trimmed[:idx]
		rest := strings.TrimSpace(trimmed[idx+1:])
		if normKind := NormalizeWorkKind(prefix); normKind != "" {
			return normKind, rest
		}
	}
	return "", trimmed
}

// WorkRefMatches 判断单个 derived_from 元素是否指向指定 (kind, id) 作品（兼容带前缀与裸 ID）。
func WorkRefMatches(raw, targetKind, targetID string) bool {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return false
	}
	refKind, refID := ParseWorkRef(raw)
	if refID != targetID {
		return false
	}
	if refKind == "" {
		return true
	}
	return refKind == NormalizeWorkKind(targetKind)
}

// NormalizeDerivedFrom 清洗、去重并规范化 derived_from 引用列表（保持出现顺序）。
func NormalizeDerivedFrom(refs []string) []string {
	if len(refs) == 0 {
		return nil
	}
	out := make([]string, 0, len(refs))
	seen := make(map[string]struct{}, len(refs))
	for _, raw := range refs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		kind, id := ParseWorkRef(trimmed)
		if id == "" {
			continue
		}
		canonical := trimmed
		if kind != "" {
			canonical = FormatWorkRef(kind, id)
		}
		key := strings.ToLower(canonical)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, canonical)
		if len(out) >= maxDerivedFromEntries {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isGenericMediaStem(stem string) bool {
	switch strings.ToLower(strings.TrimSpace(stem)) {
	case "", ".", "image", "img", "photo", "picture", "file", "frame", "video", "audio", "clip", "output", "result", "index":
		return true
	default:
		return false
	}
}

// ExtractMediaLookupKeys 对媒体 URL 或存储路径做归一化（剥离协议/主机名、查询串与片段），
// 输出从高特异性到低特异性的反查键集合，用于精确匹配 gallery_works / audio_generation_records。
func ExtractMediaLookupKeys(rawURL string) []string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil
	}
	lowerRaw := strings.ToLower(trimmed)
	if strings.HasPrefix(lowerRaw, "data:") || strings.HasPrefix(lowerRaw, "blob:") {
		return nil
	}

	rawPath := trimmed
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil {
			rawPath = u.Path
		}
	} else {
		if idx := strings.IndexAny(rawPath, "?#"); idx >= 0 {
			rawPath = rawPath[:idx]
		}
	}
	if unescaped, err := url.PathUnescape(rawPath); err == nil && unescaped != "" {
		rawPath = unescaped
	}
	rawPath = strings.ReplaceAll(rawPath, "\\", "/")
	cleanPath := strings.TrimLeft(path.Clean("/"+rawPath), "/")
	if cleanPath == "" || cleanPath == "." {
		return nil
	}
	lowerPath := strings.ToLower(cleanPath)

	keys := make([]string, 0, 5)
	seen := make(map[string]struct{}, 5)
	addKey := func(k string) {
		if k == "" {
			return
		}
		if _, exists := seen[k]; exists {
			return
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}

	addKey("path:" + lowerPath)

	if strings.HasPrefix(lowerPath, "storage/") {
		rel := strings.TrimPrefix(lowerPath, "storage/")
		if rel != "" {
			addKey("rel:" + rel)
		}
	} else if strings.HasPrefix(lowerPath, "images/") || strings.HasPrefix(lowerPath, "audio/") {
		addKey("rel:" + lowerPath)
	}

	base := path.Base(lowerPath)
	stem := strings.TrimSuffix(base, path.Ext(base))

	if strings.HasPrefix(lowerPath, "storage/images/") || strings.HasPrefix(lowerPath, "images/") {
		if base != "" && base != "." {
			addKey("img_file:" + base)
		}
		if !isGenericMediaStem(stem) {
			addKey("img_id:" + stem)
		}
	}

	if strings.HasPrefix(lowerPath, "storage/audio/") ||
		strings.HasPrefix(lowerPath, "audio/") ||
		strings.HasPrefix(lowerPath, "v1/audio/files/") ||
		strings.HasPrefix(lowerPath, "admin/api/v1/audio/files/") {
		if base != "" && base != "." {
			addKey("aud_file:" + base)
		}
		if !isGenericMediaStem(stem) {
			addKey("aud_id:" + stem)
		}
	}

	return keys
}

type imageLookupRecord struct {
	ID           string
	URL          string
	FilePath     string
	ProjectID    string
	ProjectTitle string
	RoleName     string
	ShotIndex    int
}

type audioLookupRecord struct {
	ID           string
	AudioURL     string
	ProjectID    string
	ProjectTitle string
	RoleName     string
	ShotIndex    int
}

// ResolvedMediaSource 描述通过参考图/音频 URL 反查到的上游作品元数据。
type ResolvedMediaSource struct {
	Ref          string
	Kind         string
	ID           string
	ProjectID    string
	ProjectTitle string
	RoleName     string
	ShotIndex    int
}

// LookupProjectTitle 根据 project_id 查询短剧工程标题，查不到时返回空串。
func LookupProjectTitle(gormDB *gorm.DB, projectID string) string {
	cleanID := strings.TrimSpace(projectID)
	if gormDB == nil || cleanID == "" {
		return ""
	}
	var proj struct {
		Title string
	}
	if err := gormDB.Model(&DramaProjectRecord{}).
		Select("title").
		Where("id = ?", cleanID).
		Limit(1).
		Take(&proj).Error; err == nil {
		return strings.TrimSpace(proj.Title)
	}
	return ""
}

// ResolveImageSourceByURL 通过参考图 URL 反查匹配 gallery_works（跳过 blob_data）。
func ResolveImageSourceByURL(gormDB *gorm.DB, imageURL string) (*ResolvedMediaSource, bool) {
	if gormDB == nil || strings.TrimSpace(imageURL) == "" {
		return nil, false
	}
	keys := ExtractMediaLookupKeys(imageURL)
	if len(keys) == 0 {
		return nil, false
	}

	var idCandidates []string
	var fileCandidates []string
	for _, k := range keys {
		switch {
		case strings.HasPrefix(k, "img_id:"):
			idCandidates = append(idCandidates, strings.TrimPrefix(k, "img_id:"))
		case strings.HasPrefix(k, "img_file:"):
			fileCandidates = append(fileCandidates, strings.TrimPrefix(k, "img_file:"))
		}
	}

	// 优先按 ID 精确命中，避免全表扫表
	if len(idCandidates) > 0 {
		var rows []imageLookupRecord
		if err := gormDB.Model(&GalleryWork{}).
			Select("id, url, file_path, project_id, project_title, role_name, shot_index").
			Where("LOWER(id) IN ?", idCandidates).
			Find(&rows).Error; err == nil && len(rows) > 0 {
			r := rows[0]
			return &ResolvedMediaSource{
				Ref:          FormatWorkRef("image", r.ID),
				Kind:         "image",
				ID:           r.ID,
				ProjectID:    strings.TrimSpace(r.ProjectID),
				ProjectTitle: strings.TrimSpace(r.ProjectTitle),
				RoleName:     strings.TrimSpace(r.RoleName),
				ShotIndex:    r.ShotIndex,
			}, true
		}
	}

	// 兜底按归一化文件名/路径模糊过滤后做严格键比对
	var rows []imageLookupRecord
	q := gormDB.Model(&GalleryWork{}).
		Select("id, url, file_path, project_id, project_title, role_name, shot_index")
	if len(fileCandidates) > 0 {
		pat := "%" + fileCandidates[0] + "%"
		q = q.Where("LOWER(url) LIKE ? OR LOWER(file_path) LIKE ?", pat, pat)
	} else {
		pathKey := strings.TrimPrefix(keys[0], "path:")
		base := path.Base(pathKey)
		if base == "" || base == "." {
			return nil, false
		}
		pat := "%" + base + "%"
		q = q.Where("LOWER(url) LIKE ? OR LOWER(file_path) LIKE ?", pat, pat)
	}
	if err := q.Order("created_at desc").Limit(50).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, false
	}

	idx := buildImageLookupIndex(rows)
	if hit, ok := matchImageLookupIndex(idx, keys); ok {
		return &ResolvedMediaSource{
			Ref:          FormatWorkRef("image", hit.ID),
			Kind:         "image",
			ID:           hit.ID,
			ProjectID:    strings.TrimSpace(hit.ProjectID),
			ProjectTitle: strings.TrimSpace(hit.ProjectTitle),
			RoleName:     strings.TrimSpace(hit.RoleName),
			ShotIndex:    hit.ShotIndex,
		}, true
	}
	return nil, false
}

// ResolveAudioSourceByURL 通过音频 URL 反查匹配 audio_generation_records（跳过 blob_data）。
func ResolveAudioSourceByURL(gormDB *gorm.DB, audioURL string) (*ResolvedMediaSource, bool) {
	if gormDB == nil || strings.TrimSpace(audioURL) == "" {
		return nil, false
	}
	keys := ExtractMediaLookupKeys(audioURL)
	if len(keys) == 0 {
		return nil, false
	}

	var idCandidates []string
	var fileCandidates []string
	for _, k := range keys {
		switch {
		case strings.HasPrefix(k, "aud_id:"):
			idCandidates = append(idCandidates, strings.TrimPrefix(k, "aud_id:"))
		case strings.HasPrefix(k, "aud_file:"):
			fileCandidates = append(fileCandidates, strings.TrimPrefix(k, "aud_file:"))
		}
	}

	if len(idCandidates) > 0 {
		var rows []audioLookupRecord
		if err := gormDB.Model(&AudioGenerationRecord{}).
			Select("id, audio_url, project_id, project_title, role_name, shot_index").
			Where("LOWER(id) IN ?", idCandidates).
			Find(&rows).Error; err == nil && len(rows) > 0 {
			r := rows[0]
			return &ResolvedMediaSource{
				Ref:          FormatWorkRef("audio", r.ID),
				Kind:         "audio",
				ID:           r.ID,
				ProjectID:    strings.TrimSpace(r.ProjectID),
				ProjectTitle: strings.TrimSpace(r.ProjectTitle),
				RoleName:     strings.TrimSpace(r.RoleName),
				ShotIndex:    r.ShotIndex,
			}, true
		}
	}

	var rows []audioLookupRecord
	q := gormDB.Model(&AudioGenerationRecord{}).
		Select("id, audio_url, project_id, project_title, role_name, shot_index")
	if len(fileCandidates) > 0 {
		pat := "%" + fileCandidates[0] + "%"
		q = q.Where("LOWER(audio_url) LIKE ?", pat)
	} else {
		pathKey := strings.TrimPrefix(keys[0], "path:")
		base := path.Base(pathKey)
		if base == "" || base == "." {
			return nil, false
		}
		q = q.Where("LOWER(audio_url) LIKE ?", "%"+base+"%")
	}
	if err := q.Order("created_at desc").Limit(50).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, false
	}

	idx := buildAudioLookupIndex(rows)
	if hit, ok := matchAudioLookupIndex(idx, keys); ok {
		return &ResolvedMediaSource{
			Ref:          FormatWorkRef("audio", hit.ID),
			Kind:         "audio",
			ID:           hit.ID,
			ProjectID:    strings.TrimSpace(hit.ProjectID),
			ProjectTitle: strings.TrimSpace(hit.ProjectTitle),
			RoleName:     strings.TrimSpace(hit.RoleName),
			ShotIndex:    hit.ShotIndex,
		}, true
	}
	return nil, false
}

// ResolveMediaDerivedFrom 根据参考图与驱动音频 URL 反查对应的 derived_from 紧凑引用列表。
func ResolveMediaDerivedFrom(gormDB *gorm.DB, imageURL, audioURL string) []string {
	if gormDB == nil {
		return nil
	}
	var refs []string
	if imgSrc, ok := ResolveImageSourceByURL(gormDB, imageURL); ok && imgSrc != nil {
		refs = append(refs, imgSrc.Ref)
	}
	if audSrc, ok := ResolveAudioSourceByURL(gormDB, audioURL); ok && audSrc != nil {
		refs = append(refs, audSrc.Ref)
	}
	return NormalizeDerivedFrom(refs)
}

// ResolveImageDerivedFromURLs 批量反查多张参考图 URL 对应的 img:<id> 引用列表。
func ResolveImageDerivedFromURLs(gormDB *gorm.DB, imageURLs []string) []string {
	if gormDB == nil || len(imageURLs) == 0 {
		return nil
	}
	refs := make([]string, 0, len(imageURLs))
	for _, u := range imageURLs {
		if src, ok := ResolveImageSourceByURL(gormDB, u); ok && src != nil {
			refs = append(refs, src.Ref)
		}
	}
	return NormalizeDerivedFrom(refs)
}

func buildImageLookupIndex(rows []imageLookupRecord) map[string]imageLookupRecord {
	idx := make(map[string]imageLookupRecord, len(rows)*3)
	for _, r := range rows {
		cleanID := strings.TrimSpace(r.ID)
		if cleanID != "" {
			key := "img_id:" + strings.ToLower(cleanID)
			if _, exists := idx[key]; !exists {
				idx[key] = r
			}
		}
		for _, k := range ExtractMediaLookupKeys(r.URL) {
			if _, exists := idx[k]; !exists {
				idx[k] = r
			}
		}
		for _, k := range ExtractMediaLookupKeys(r.FilePath) {
			if _, exists := idx[k]; !exists {
				idx[k] = r
			}
		}
	}
	return idx
}

func matchImageLookupIndex(idx map[string]imageLookupRecord, keys []string) (imageLookupRecord, bool) {
	for _, k := range keys {
		if hit, ok := idx[k]; ok {
			return hit, true
		}
	}
	return imageLookupRecord{}, false
}

func buildAudioLookupIndex(rows []audioLookupRecord) map[string]audioLookupRecord {
	idx := make(map[string]audioLookupRecord, len(rows)*3)
	for _, r := range rows {
		cleanID := strings.TrimSpace(r.ID)
		if cleanID != "" {
			key := "aud_id:" + strings.ToLower(cleanID)
			if _, exists := idx[key]; !exists {
				idx[key] = r
			}
		}
		for _, k := range ExtractMediaLookupKeys(r.AudioURL) {
			if _, exists := idx[k]; !exists {
				idx[k] = r
			}
		}
	}
	return idx
}

func matchAudioLookupIndex(idx map[string]audioLookupRecord, keys []string) (audioLookupRecord, bool) {
	for _, k := range keys {
		if hit, ok := idx[k]; ok {
			return hit, true
		}
	}
	return audioLookupRecord{}, false
}

// BackfillWorkLineage 执行 ADR-0027 一次性幂等历史血缘迁移（受 schema_meta.work_lineage_backfill_v1 门控）。
//
// 迁移规则：
//  1. 扫描 gallery_works 与 audio_generation_records（跳过 blob_data），构建归一化 URL / 路径 / ID 内存索引；
//  2. 为 derived_from 为空且存在 image_url 或 audio_url 的历史 video_task_records 反查补全 img:<id> / aud:<id>；
//  3. 若历史视频 project_id 为空且反查来源图/音拥有非空 project_id，自动继承 project_id / project_title / role_name / shot_index（已有值绝不覆盖）；
//  4. 若视频属于精修链（root_task_id / parent_task_id 非空），将根任务的 project_id / project_title / role_name / shot_index 向下同步给缺失字段的同链子版本。
func BackfillWorkLineage(ctx context.Context, gormDB *gorm.DB) (*WorkLineageBackfillStats, error) {
	stats := &WorkLineageBackfillStats{}
	if gormDB == nil {
		stats.Skipped = true
		return stats, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var meta SchemaMetaRecord
	if err := gormDB.WithContext(ctx).Where("key = ?", WorkLineageBackfillMetaKey).Limit(1).Take(&meta).Error; err == nil && meta.Key == WorkLineageBackfillMetaKey {
		stats.Skipped = true
		return stats, nil
	}

	// 1. 构建图片与语音反查索引（严格跳过 blob_data）
	var imgRows []imageLookupRecord
	if err := gormDB.WithContext(ctx).
		Model(&GalleryWork{}).
		Select("id, url, file_path, project_id, project_title, role_name, shot_index").
		Order("created_at desc").
		Find(&imgRows).Error; err != nil {
		return nil, err
	}
	imgByKey := buildImageLookupIndex(imgRows)
	imgByID := make(map[string]imageLookupRecord, len(imgRows))
	for _, r := range imgRows {
		if cleanID := strings.TrimSpace(r.ID); cleanID != "" {
			imgByID[cleanID] = r
		}
	}

	var audRows []audioLookupRecord
	if err := gormDB.WithContext(ctx).
		Model(&AudioGenerationRecord{}).
		Select("id, audio_url, project_id, project_title, role_name, shot_index").
		Order("created_at desc").
		Find(&audRows).Error; err != nil {
		return nil, err
	}
	audByKey := buildAudioLookupIndex(audRows)
	audByID := make(map[string]audioLookupRecord, len(audRows))
	for _, r := range audRows {
		if cleanID := strings.TrimSpace(r.ID); cleanID != "" {
			audByID[cleanID] = r
		}
	}

	// 加载工程标题映射，用于补全空 project_title
	var projRows []struct {
		ID    string
		Title string
	}
	_ = gormDB.WithContext(ctx).Model(&DramaProjectRecord{}).Select("id, title").Find(&projRows).Error
	projTitleByID := make(map[string]string, len(projRows))
	for _, p := range projRows {
		if id := strings.TrimSpace(p.ID); id != "" && strings.TrimSpace(p.Title) != "" {
			projTitleByID[id] = strings.TrimSpace(p.Title)
		}
	}

	// 2. 读取所有视频记录（仅血缘与定位所需字段）
	var videos []VideoTaskRecord
	if err := gormDB.WithContext(ctx).
		Model(&VideoTaskRecord{}).
		Select("id, task_id, image_url, audio_url, parent_task_id, root_task_id, project_id, project_title, role_name, shot_index, derived_from").
		Find(&videos).Error; err != nil {
		return nil, err
	}
	stats.ScannedVideos = len(videos)

	changedColsByIdx := make([]map[string]bool, len(videos))
	markChanged := func(idx int, col string) {
		if changedColsByIdx[idx] == nil {
			changedColsByIdx[idx] = make(map[string]bool)
		}
		changedColsByIdx[idx][col] = true
	}

	// Pass 1: 反查 derived_from，并通过来源图（优先）或来源音继承 project_id / project_title / role_name / shot_index
	for i := range videos {
		v := &videos[i]
		var matchedImg *imageLookupRecord
		var matchedAud *audioLookupRecord

		if len(v.DerivedFrom) == 0 && (strings.TrimSpace(v.ImageURL) != "" || strings.TrimSpace(v.AudioURL) != "") {
			var refs []string
			if keys := ExtractMediaLookupKeys(v.ImageURL); len(keys) > 0 {
				if hit, ok := matchImageLookupIndex(imgByKey, keys); ok {
					hitCopy := hit
					matchedImg = &hitCopy
					refs = append(refs, FormatWorkRef("image", hit.ID))
				}
			}
			if keys := ExtractMediaLookupKeys(v.AudioURL); len(keys) > 0 {
				if hit, ok := matchAudioLookupIndex(audByKey, keys); ok {
					hitCopy := hit
					matchedAud = &hitCopy
					refs = append(refs, FormatWorkRef("audio", hit.ID))
				}
			}
			if normRefs := NormalizeDerivedFrom(refs); len(normRefs) > 0 {
				v.DerivedFrom = normRefs
				markChanged(i, "derived_from")
				stats.DerivedBackfilled++
			}
		} else if len(v.DerivedFrom) > 0 && strings.TrimSpace(v.ProjectID) == "" {
			// 若已有 derived_from 但尚无 project_id，也允许从已关联来源图/音安全继承
			for _, rawRef := range v.DerivedFrom {
				kind, id := ParseWorkRef(rawRef)
				if matchedImg == nil && (kind == "image" || kind == "") {
					if hit, ok := imgByID[id]; ok {
						hitCopy := hit
						matchedImg = &hitCopy
					}
				}
				if matchedAud == nil && (kind == "audio" || kind == "") {
					if hit, ok := audByID[id]; ok {
						hitCopy := hit
						matchedAud = &hitCopy
					}
				}
			}
		}

		// 若历史视频 project_id 为空，从来源图（或来源音）向上继承（已有值不覆盖）
		if strings.TrimSpace(v.ProjectID) == "" {
			var srcProjID, srcProjTitle, srcRole string
			var srcShot int
			if matchedImg != nil && strings.TrimSpace(matchedImg.ProjectID) != "" {
				srcProjID = strings.TrimSpace(matchedImg.ProjectID)
				srcProjTitle = strings.TrimSpace(matchedImg.ProjectTitle)
				srcRole = strings.TrimSpace(matchedImg.RoleName)
				srcShot = matchedImg.ShotIndex
			} else if matchedAud != nil && strings.TrimSpace(matchedAud.ProjectID) != "" {
				srcProjID = strings.TrimSpace(matchedAud.ProjectID)
				srcProjTitle = strings.TrimSpace(matchedAud.ProjectTitle)
				srcRole = strings.TrimSpace(matchedAud.RoleName)
				srcShot = matchedAud.ShotIndex
			}
			if srcProjID != "" {
				v.ProjectID = srcProjID
				markChanged(i, "project_id")
				stats.ProjectInherited++
				if strings.TrimSpace(v.ProjectTitle) == "" {
					title := srcProjTitle
					if title == "" {
						title = projTitleByID[srcProjID]
					}
					if title != "" {
						v.ProjectTitle = title
						markChanged(i, "project_title")
					}
				}
				if strings.TrimSpace(v.RoleName) == "" && srcRole != "" {
					v.RoleName = srcRole
					markChanged(i, "role_name")
				}
				if v.ShotIndex == 0 && srcShot > 0 {
					v.ShotIndex = srcShot
					markChanged(i, "shot_index")
				}
			}
		} else if strings.TrimSpace(v.ProjectTitle) == "" {
			if title := projTitleByID[strings.TrimSpace(v.ProjectID)]; title != "" {
				v.ProjectTitle = title
				markChanged(i, "project_title")
			}
		}
	}

	// Pass 2: 精修链根任务 -> 子版本向下同步 project_id / project_title / role_name / shot_index
	videoIdxByKey := make(map[string]int, len(videos)*2)
	for i := range videos {
		if tid := strings.TrimSpace(videos[i].TaskID); tid != "" {
			videoIdxByKey[tid] = i
		}
		if id := strings.TrimSpace(videos[i].ID); id != "" {
			if _, exists := videoIdxByKey[id]; !exists {
				videoIdxByKey[id] = i
			}
		}
	}

	resolveRootIdx := func(startIdx int) (int, bool) {
		cur := startIdx
		visited := make(map[int]bool, 4)
		for depth := 0; depth < 16; depth++ {
			visited[cur] = true
			rootID := strings.TrimSpace(videos[cur].RootTaskID)
			parentID := strings.TrimSpace(videos[cur].ParentTaskID)
			nextKey := ""
			if rootID != "" && rootID != strings.TrimSpace(videos[cur].TaskID) && rootID != strings.TrimSpace(videos[cur].ID) {
				nextKey = rootID
			} else if parentID != "" && parentID != strings.TrimSpace(videos[cur].TaskID) && parentID != strings.TrimSpace(videos[cur].ID) {
				nextKey = parentID
			}
			if nextKey == "" {
				break
			}
			nextIdx, ok := videoIdxByKey[nextKey]
			if !ok || visited[nextIdx] {
				break
			}
			cur = nextIdx
		}
		if cur == startIdx {
			return -1, false
		}
		return cur, true
	}

	for i := range videos {
		rootIdx, ok := resolveRootIdx(i)
		if !ok {
			continue
		}
		root := &videos[rootIdx]
		child := &videos[i]
		synced := false

		if strings.TrimSpace(child.ProjectID) == "" && strings.TrimSpace(root.ProjectID) != "" {
			child.ProjectID = strings.TrimSpace(root.ProjectID)
			markChanged(i, "project_id")
			synced = true
		}
		if strings.TrimSpace(child.ProjectTitle) == "" && strings.TrimSpace(root.ProjectTitle) != "" &&
			strings.TrimSpace(child.ProjectID) == strings.TrimSpace(root.ProjectID) {
			child.ProjectTitle = strings.TrimSpace(root.ProjectTitle)
			markChanged(i, "project_title")
			synced = true
		}
		if strings.TrimSpace(child.RoleName) == "" && strings.TrimSpace(root.RoleName) != "" {
			child.RoleName = strings.TrimSpace(root.RoleName)
			markChanged(i, "role_name")
			synced = true
		}
		if child.ShotIndex == 0 && root.ShotIndex > 0 {
			child.ShotIndex = root.ShotIndex
			markChanged(i, "shot_index")
			synced = true
		}
		if synced {
			stats.ChainSynced++
		}
	}

	// 3. 事务内仅更新实际变更的字段（使用 struct + Select 确保 GORM JSON serializer 生效），并写入幂等完成标记
	err := gormDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		for i := range videos {
			colsMap := changedColsByIdx[i]
			if len(colsMap) == 0 {
				continue
			}
			cols := make([]string, 0, len(colsMap)+1)
			for col := range colsMap {
				cols = append(cols, col)
			}
			videos[i].UpdatedAt = now
			cols = append(cols, "updated_at")
			if err := tx.Model(&VideoTaskRecord{}).
				Where("id = ?", videos[i].ID).
				Select(cols).
				Updates(&videos[i]).Error; err != nil {
				return err
			}
			stats.UpdatedVideos++
		}

		payload, _ := json.Marshal(map[string]any{
			"completed_at":       time.Now().UTC().Format(time.RFC3339),
			"scanned_videos":     stats.ScannedVideos,
			"derived_backfilled": stats.DerivedBackfilled,
			"project_inherited":  stats.ProjectInherited,
			"chain_synced":       stats.ChainSynced,
			"updated_videos":     stats.UpdatedVideos,
		})
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&SchemaMetaRecord{
			Key:   WorkLineageBackfillMetaKey,
			Value: string(payload),
		}).Error
	})
	if err != nil {
		return nil, err
	}

	if stats.UpdatedVideos > 0 {
		log.Printf("[DB] ADR-0027 历史作品血缘迁移完成: scanned=%d updated=%d derived=%d project=%d chain=%d",
			stats.ScannedVideos, stats.UpdatedVideos, stats.DerivedBackfilled, stats.ProjectInherited, stats.ChainSynced)
	}
	return stats, nil
}
