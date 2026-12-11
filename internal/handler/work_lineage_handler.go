package handler

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"ai-web-free/internal/db"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const UnassignedWorksProjectID = "__unassigned__"

// WorkVersionSummary 表示视频精修链中的单个版本节点摘要。
type WorkVersionSummary struct {
	ID        string    `json:"id"`
	Revision  int       `json:"revision"`
	Status    string    `json:"status,omitempty"`
	URL       string    `json:"url,omitempty"`
	ThumbURL  string    `json:"thumb_url,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// WorkNode 表示跨媒体作品聚合与血缘链中的统一轻量作品节点。
type WorkNode struct {
	ID           string               `json:"id"`
	Kind         string               `json:"kind"` // "image" | "video" | "audio"
	Ref          string               `json:"ref"`  // "img:<id>" | "vid:<id>" | "aud:<id>"
	Title        string               `json:"title,omitempty"`
	Prompt       string               `json:"prompt,omitempty"`
	Model        string               `json:"model,omitempty"`
	Provider     string               `json:"provider,omitempty"`
	URL          string               `json:"url,omitempty"`
	ThumbURL     string               `json:"thumb_url,omitempty"`
	Category     string               `json:"category,omitempty"`
	Label        string               `json:"label,omitempty"`
	Source       string               `json:"source,omitempty"`
	Status       string               `json:"status,omitempty"`
	ProjectID    string               `json:"project_id,omitempty"`
	ProjectTitle string               `json:"project_title,omitempty"`
	RoleName     string               `json:"role_name,omitempty"`
	ShotIndex    int                  `json:"shot_index,omitempty"`
	BatchID      string               `json:"batch_id,omitempty"`
	RootTaskID   string               `json:"root_task_id,omitempty"`
	ParentTaskID string               `json:"parent_task_id,omitempty"`
	Revision     int                  `json:"revision,omitempty"`
	VersionCount int                  `json:"version_count,omitempty"`
	Versions     []WorkVersionSummary `json:"versions,omitempty"`
	Duration     float64              `json:"duration,omitempty"`
	DerivedFrom  []string             `json:"derived_from,omitempty"`
	CreatedAt    time.Time            `json:"created_at"`
}

// WorkProjectSummary 表示按工程聚合的跨媒体合集摘要卡片。
type WorkProjectSummary struct {
	ProjectID    string     `json:"project_id"`
	ProjectTitle string     `json:"project_title"`
	CoverURLs    []string   `json:"cover_urls"`
	ImageCount   int        `json:"image_count"`
	VideoCount   int        `json:"video_count"`
	AudioCount   int        `json:"audio_count"`
	TotalCount   int        `json:"total_count"`
	LatestAt     *time.Time `json:"latest_at,omitempty"`
}

// WorkProjectRow 表示工程血缘明细中的一行（按角色 / 镜头 / 未分组）。
type WorkProjectRow struct {
	RowKey    string     `json:"row_key"`
	RowType   string     `json:"row_type"` // "role" | "shot" | "ungrouped"
	Label     string     `json:"label"`
	RoleName  string     `json:"role_name,omitempty"`
	ShotIndex int        `json:"shot_index,omitempty"`
	Items     []WorkNode `json:"items"`
}

// WorkLineageHandler 提供 ADR-0027 只读跨媒体作品聚合与单作品血缘查询接口。
type WorkLineageHandler struct {
	db *gorm.DB
}

// NewWorkLineageHandler 创建作品聚合与血缘查询处理器。
func NewWorkLineageHandler(database *gorm.DB) *WorkLineageHandler {
	return &WorkLineageHandler{db: database}
}

func (h *WorkLineageHandler) database() *gorm.DB {
	if h != nil && h.db != nil {
		return h.db
	}
	return db.GetDB()
}

// ListProjectCollections GET /admin/api/v1/works/projects
// 按工程返回跨媒体合集摘要列表（按 latest_at 降序），并附带 unassigned（未归属工程）统计桶。
func (h *WorkLineageHandler) ListProjectCollections(c *gin.Context) {
	unassigned := WorkProjectSummary{
		ProjectID:    UnassignedWorksProjectID,
		ProjectTitle: "未归属工程",
		CoverURLs:    []string{},
	}

	gormDB := h.database()
	if gormDB == nil {
		c.JSON(http.StatusOK, gin.H{
			"projects":       []WorkProjectSummary{},
			"unassigned":     unassigned,
			"total_projects": 0,
		})
		return
	}

	projTitles := loadDramaProjectTitles(gormDB)

	type projectAcc struct {
		summary   WorkProjectSummary
		coverSeen map[string]struct{}
	}
	buckets := make(map[string]*projectAcc)
	unassignedCoverSeen := make(map[string]struct{})

	getBucket := func(projectID, fallbackTitle string) (*WorkProjectSummary, map[string]struct{}) {
		pid := strings.TrimSpace(projectID)
		if pid == "" {
			return &unassigned, unassignedCoverSeen
		}
		acc, ok := buckets[pid]
		if !ok {
			title := projTitles[pid]
			if title == "" {
				title = strings.TrimSpace(fallbackTitle)
			}
			if title == "" {
				title = pid
			}
			acc = &projectAcc{
				summary: WorkProjectSummary{
					ProjectID:    pid,
					ProjectTitle: title,
					CoverURLs:    []string{},
				},
				coverSeen: make(map[string]struct{}, 4),
			}
			buckets[pid] = acc
		} else if acc.summary.ProjectTitle == pid && strings.TrimSpace(fallbackTitle) != "" {
			acc.summary.ProjectTitle = strings.TrimSpace(fallbackTitle)
		}
		return &acc.summary, acc.coverSeen
	}

	addCover := func(s *WorkProjectSummary, seen map[string]struct{}, rawURL string) {
		if len(s.CoverURLs) >= 3 {
			return
		}
		u := strings.TrimSpace(rawURL)
		if u == "" {
			return
		}
		if _, exists := seen[u]; exists {
			return
		}
		seen[u] = struct{}{}
		s.CoverURLs = append(s.CoverURLs, u)
	}

	touchLatest := func(s *WorkProjectSummary, ts time.Time) {
		if ts.IsZero() {
			return
		}
		if s.LatestAt == nil || ts.After(*s.LatestAt) {
			t := ts.UTC()
			s.LatestAt = &t
		}
	}

	// 1. 扫描图片作品（Omit blob_data）
	var imgRows []db.GalleryWork
	if err := gormDB.Model(&db.GalleryWork{}).
		Select("id, url, project_id, project_title, created_at").
		Order("created_at desc").
		Find(&imgRows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	for _, img := range imgRows {
		s, seen := getBucket(img.ProjectID, img.ProjectTitle)
		s.ImageCount++
		s.TotalCount++
		addCover(s, seen, img.URL)
		touchLatest(s, img.CreatedAt)
	}

	// 2. 扫描视频作品（跳过 FAILED 状态）
	var vidRows []db.VideoTaskRecord
	if err := gormDB.Model(&db.VideoTaskRecord{}).
		Select("id, task_id, status, cover_path, image_url, project_id, project_title, created_at").
		Order("created_at desc").
		Find(&vidRows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	for _, v := range vidRows {
		if strings.EqualFold(strings.TrimSpace(v.Status), "FAILED") {
			continue
		}
		s, seen := getBucket(v.ProjectID, v.ProjectTitle)
		s.VideoCount++
		s.TotalCount++
		if cover := resolveVideoCoverURL(v); cover != "" {
			addCover(s, seen, cover)
		}
		touchLatest(s, v.CreatedAt)
	}

	// 3. 扫描语音作品（Omit blob_data）
	var audRows []db.AudioGenerationRecord
	if err := gormDB.Model(&db.AudioGenerationRecord{}).
		Select("id, project_id, project_title, created_at").
		Order("created_at desc").
		Find(&audRows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	for _, a := range audRows {
		s, _ := getBucket(a.ProjectID, a.ProjectTitle)
		s.AudioCount++
		s.TotalCount++
		touchLatest(s, a.CreatedAt)
	}

	projects := make([]WorkProjectSummary, 0, len(buckets))
	for _, acc := range buckets {
		projects = append(projects, acc.summary)
	}
	sort.Slice(projects, func(i, j int) bool {
		ti := projects[i].LatestAt
		tj := projects[j].LatestAt
		switch {
		case ti != nil && tj != nil && !ti.Equal(*tj):
			return ti.After(*tj)
		case ti != nil && tj == nil:
			return true
		case ti == nil && tj != nil:
			return false
		default:
			return projects[i].ProjectID < projects[j].ProjectID
		}
	})

	c.JSON(http.StatusOK, gin.H{
		"projects":       projects,
		"unassigned":     unassigned,
		"total_projects": len(projects),
	})
}

// GetProjectWorks GET /admin/api/v1/works/projects/:project_id
// 返回指定工程（或 __unassigned__）的跨媒体血缘明细，按角色/镜头分行，每行内按 image -> video(链折叠) -> audio 排序。
func (h *WorkLineageHandler) GetProjectWorks(c *gin.Context) {
	rawProjectID := strings.TrimSpace(c.Param("project_id"))
	if rawProjectID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "project_id is required"})
		return
	}

	gormDB := h.database()
	if gormDB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database not initialized"})
		return
	}

	isUnassigned := rawProjectID == UnassignedWorksProjectID || strings.EqualFold(rawProjectID, "unassigned")
	queryProjectID := rawProjectID
	if isUnassigned {
		queryProjectID = ""
	}

	var imgRows []db.GalleryWork
	if err := gormDB.Model(&db.GalleryWork{}).
		Omit("blob_data").
		Where("project_id = ?", queryProjectID).
		Order("created_at asc").
		Find(&imgRows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var vidRows []db.VideoTaskRecord
	if err := gormDB.Model(&db.VideoTaskRecord{}).
		Where("project_id = ?", queryProjectID).
		Order("created_at asc").
		Find(&vidRows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var audRows []db.AudioGenerationRecord
	if err := gormDB.Model(&db.AudioGenerationRecord{}).
		Omit("blob_data").
		Where("project_id = ?", queryProjectID).
		Order("created_at asc").
		Find(&audRows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 过滤掉 FAILED 视频
	activeVideos := make([]db.VideoTaskRecord, 0, len(vidRows))
	for _, v := range vidRows {
		if strings.EqualFold(strings.TrimSpace(v.Status), "FAILED") {
			continue
		}
		activeVideos = append(activeVideos, v)
	}

	projectTitle := "未归属工程"
	projectExists := isUnassigned
	if !isUnassigned {
		if title := db.LookupProjectTitle(gormDB, rawProjectID); title != "" {
			projectTitle = title
			projectExists = true
		} else {
			var count int64
			if gormDB.Model(&db.DramaProjectRecord{}).Where("id = ?", rawProjectID).Count(&count).Error == nil && count > 0 {
				projectExists = true
				projectTitle = rawProjectID
			}
		}
		if !projectExists && len(imgRows) == 0 && len(activeVideos) == 0 && len(audRows) == 0 {
			c.JSON(http.StatusNotFound, gin.H{"error": "project not found"})
			return
		}
		if projectTitle == "未归属工程" || projectTitle == "" || projectTitle == rawProjectID {
			if fallback := firstNonEmptyWorkTitle(imgRows, activeVideos, audRows); fallback != "" {
				projectTitle = fallback
			} else {
				projectTitle = rawProjectID
			}
		}
	}

	coverURLs := make([]string, 0, 3)
	coverSeen := make(map[string]struct{}, 4)
	addCover := func(u string) {
		if len(coverURLs) >= 3 {
			return
		}
		u = strings.TrimSpace(u)
		if u == "" {
			return
		}
		if _, ok := coverSeen[u]; ok {
			return
		}
		coverSeen[u] = struct{}{}
		coverURLs = append(coverURLs, u)
	}

	var latestAt *time.Time
	touchLatest := func(ts time.Time) {
		if ts.IsZero() {
			return
		}
		if latestAt == nil || ts.After(*latestAt) {
			t := ts.UTC()
			latestAt = &t
		}
	}

	// 倒序挑最近 3 张拼图封面
	for i := len(imgRows) - 1; i >= 0; i-- {
		addCover(imgRows[i].URL)
		touchLatest(imgRows[i].CreatedAt)
	}
	for i := len(activeVideos) - 1; i >= 0; i-- {
		addCover(resolveVideoCoverURL(activeVideos[i]))
		touchLatest(activeVideos[i].CreatedAt)
	}
	for i := len(audRows) - 1; i >= 0; i-- {
		touchLatest(audRows[i].CreatedAt)
	}

	type rowBucket struct {
		rowKey    string
		rowType   string
		roleName  string
		shotIndex int
		images    []db.GalleryWork
		videos    []db.VideoTaskRecord
		audios    []db.AudioGenerationRecord
	}

	rowMap := make(map[string]*rowBucket)
	getRow := func(roleName string, shotIndex int) *rowBucket {
		role := strings.TrimSpace(roleName)
		var key, rType string
		if shotIndex > 0 {
			key = fmt.Sprintf("shot:%d", shotIndex)
			rType = "shot"
		} else if role != "" {
			key = "role:" + role
			rType = "role"
		} else {
			key = "ungrouped"
			rType = "ungrouped"
		}
		b, ok := rowMap[key]
		if !ok {
			b = &rowBucket{
				rowKey:    key,
				rowType:   rType,
				roleName:  role,
				shotIndex: shotIndex,
			}
			rowMap[key] = b
		} else if b.roleName == "" && role != "" {
			b.roleName = role
		}
		return b
	}

	for _, img := range imgRows {
		b := getRow(img.RoleName, img.ShotIndex)
		b.images = append(b.images, img)
	}
	for _, v := range activeVideos {
		b := getRow(v.RoleName, v.ShotIndex)
		b.videos = append(b.videos, v)
	}
	for _, a := range audRows {
		b := getRow(a.RoleName, a.ShotIndex)
		b.audios = append(b.audios, a)
	}

	buckets := make([]*rowBucket, 0, len(rowMap))
	for _, b := range rowMap {
		buckets = append(buckets, b)
	}
	sort.Slice(buckets, func(i, j int) bool {
		ri := rowTypeSortWeight(buckets[i].rowType)
		rj := rowTypeSortWeight(buckets[j].rowType)
		if ri != rj {
			return ri < rj
		}
		if buckets[i].rowType == "shot" {
			return buckets[i].shotIndex < buckets[j].shotIndex
		}
		return buckets[i].roleName < buckets[j].roleName
	})

	rows := make([]WorkProjectRow, 0, len(buckets))
	for _, b := range buckets {
		sort.SliceStable(b.images, func(i, j int) bool {
			wi := imageCategoryStageOrder(b.images[i].Category)
			wj := imageCategoryStageOrder(b.images[j].Category)
			if wi != wj {
				return wi < wj
			}
			return b.images[i].CreatedAt.Before(b.images[j].CreatedAt)
		})

		foldedVideos := foldVideoVersionChains(b.videos, projectTitle)

		sort.SliceStable(b.audios, func(i, j int) bool {
			return b.audios[i].CreatedAt.Before(b.audios[j].CreatedAt)
		})

		items := make([]WorkNode, 0, len(b.images)+len(foldedVideos)+len(b.audios))
		for _, img := range b.images {
			items = append(items, galleryWorkToNode(img, projectTitle))
		}
		items = append(items, foldedVideos...)
		for _, a := range b.audios {
			items = append(items, audioRecordToNode(a, projectTitle))
		}

		rows = append(rows, WorkProjectRow{
			RowKey:    b.rowKey,
			RowType:   b.rowType,
			Label:     buildRowLabel(b.rowType, b.roleName, b.shotIndex, b.images),
			RoleName:  b.roleName,
			ShotIndex: b.shotIndex,
			Items:     items,
		})
	}

	respProjectID := rawProjectID
	if isUnassigned {
		respProjectID = UnassignedWorksProjectID
	}

	c.JSON(http.StatusOK, gin.H{
		"project_id":    respProjectID,
		"project_title": projectTitle,
		"cover_urls":    coverURLs,
		"image_count":   len(imgRows),
		"video_count":   len(activeVideos),
		"audio_count":   len(audRows),
		"total_count":   len(imgRows) + len(activeVideos) + len(audRows),
		"latest_at":     latestAt,
		"rows":          rows,
	})
}

// GetWorkLineage GET /admin/api/v1/works/:kind/:id/lineage
// 返回单作品的归属工程/角色/镜头、直接上游来源 sources 与直接下游派生 derivatives。
func (h *WorkLineageHandler) GetWorkLineage(c *gin.Context) {
	kind := db.NormalizeWorkKind(c.Param("kind"))
	if kind == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid kind, expected one of: image, video, audio"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "work id is required"})
		return
	}

	gormDB := h.database()
	if gormDB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database not initialized"})
		return
	}

	projTitles := loadDramaProjectTitles(gormDB)

	targetNode, ok := loadWorkNodeByKindID(gormDB, kind, id, projTitles)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": fmt.Sprintf("%s work %q not found", kind, id)})
		return
	}

	// 1. 直接上游 sources（derived_from + 视频的 parent_task_id）
	sourceRefs := make([]string, 0, len(targetNode.DerivedFrom)+1)
	sourceRefs = append(sourceRefs, targetNode.DerivedFrom...)
	if kind == "video" && targetNode.ParentTaskID != "" && targetNode.ParentTaskID != targetNode.ID {
		sourceRefs = append(sourceRefs, db.FormatWorkRef("video", targetNode.ParentTaskID))
	}

	sources := make([]WorkNode, 0, len(sourceRefs))
	seenSources := map[string]struct{}{
		targetNode.Ref: {},
	}
	for _, rawRef := range sourceRefs {
		refKind, refID := db.ParseWorkRef(rawRef)
		if refID == "" {
			continue
		}
		var node WorkNode
		var found bool
		if refKind != "" {
			node, found = loadWorkNodeByKindID(gormDB, refKind, refID, projTitles)
		} else {
			for _, candidateKind := range []string{"image", "video", "audio"} {
				if node, found = loadWorkNodeByKindID(gormDB, candidateKind, refID, projTitles); found {
					break
				}
			}
		}
		if !found {
			continue
		}
		if _, dup := seenSources[node.Ref]; dup {
			continue
		}
		seenSources[node.Ref] = struct{}{}
		sources = append(sources, node)
	}

	// 2. 直接下游 derivatives（反向匹配 derived_from 与 parent_task_id）
	derivatives := make([]WorkNode, 0)
	seenDerivs := map[string]struct{}{
		targetNode.Ref: {},
	}
	likePattern := "%" + targetNode.ID + "%"

	var derivImgs []db.GalleryWork
	if err := gormDB.Model(&db.GalleryWork{}).
		Omit("blob_data").
		Where("derived_from LIKE ?", likePattern).
		Order("created_at asc").
		Find(&derivImgs).Error; err == nil {
		for _, img := range derivImgs {
			if !hasMatchingDerivedRef(img.DerivedFrom, kind, targetNode.ID) {
				continue
			}
			node := galleryWorkToNode(img, projTitles[strings.TrimSpace(img.ProjectID)])
			if _, dup := seenDerivs[node.Ref]; dup {
				continue
			}
			seenDerivs[node.Ref] = struct{}{}
			derivatives = append(derivatives, node)
		}
	}

	var derivVids []db.VideoTaskRecord
	vidQuery := gormDB.Model(&db.VideoTaskRecord{})
	if kind == "video" {
		vidQuery = vidQuery.Where("derived_from LIKE ? OR parent_task_id = ?", likePattern, targetNode.ID)
	} else {
		vidQuery = vidQuery.Where("derived_from LIKE ?", likePattern)
	}
	if err := vidQuery.Order("created_at asc").Find(&derivVids).Error; err == nil {
		for _, v := range derivVids {
			matched := hasMatchingDerivedRef(v.DerivedFrom, kind, targetNode.ID) ||
				(kind == "video" && strings.TrimSpace(v.ParentTaskID) == targetNode.ID)
			if !matched {
				continue
			}
			node := videoRecordToNode(v, projTitles[strings.TrimSpace(v.ProjectID)])
			if _, dup := seenDerivs[node.Ref]; dup {
				continue
			}
			seenDerivs[node.Ref] = struct{}{}
			derivatives = append(derivatives, node)
		}
	}

	var derivAuds []db.AudioGenerationRecord
	if err := gormDB.Model(&db.AudioGenerationRecord{}).
		Omit("blob_data").
		Where("derived_from LIKE ?", likePattern).
		Order("created_at asc").
		Find(&derivAuds).Error; err == nil {
		for _, a := range derivAuds {
			if !hasMatchingDerivedRef(a.DerivedFrom, kind, targetNode.ID) {
				continue
			}
			node := audioRecordToNode(a, projTitles[strings.TrimSpace(a.ProjectID)])
			if _, dup := seenDerivs[node.Ref]; dup {
				continue
			}
			seenDerivs[node.Ref] = struct{}{}
			derivatives = append(derivatives, node)
		}
	}

	sort.SliceStable(derivatives, func(i, j int) bool {
		ki := workKindSortWeight(derivatives[i].Kind)
		kj := workKindSortWeight(derivatives[j].Kind)
		if ki != kj {
			return ki < kj
		}
		return derivatives[i].CreatedAt.Before(derivatives[j].CreatedAt)
	})

	c.JSON(http.StatusOK, gin.H{
		"work":          targetNode,
		"project_id":    targetNode.ProjectID,
		"project_title": targetNode.ProjectTitle,
		"role_name":     targetNode.RoleName,
		"shot_index":    targetNode.ShotIndex,
		"sources":       sources,
		"derivatives":   derivatives,
	})
}

func loadDramaProjectTitles(gormDB *gorm.DB) map[string]string {
	out := make(map[string]string)
	if gormDB == nil {
		return out
	}
	var rows []struct {
		ID    string
		Title string
	}
	if err := gormDB.Model(&db.DramaProjectRecord{}).Select("id, title").Find(&rows).Error; err == nil {
		for _, r := range rows {
			id := strings.TrimSpace(r.ID)
			title := strings.TrimSpace(r.Title)
			if id != "" && title != "" {
				out[id] = title
			}
		}
	}
	return out
}

func loadWorkNodeByKindID(gormDB *gorm.DB, kind, id string, projTitles map[string]string) (WorkNode, bool) {
	switch kind {
	case "image":
		var img db.GalleryWork
		if err := gormDB.Model(&db.GalleryWork{}).Omit("blob_data").Where("id = ?", id).First(&img).Error; err != nil {
			return WorkNode{}, false
		}
		return galleryWorkToNode(img, projTitles[strings.TrimSpace(img.ProjectID)]), true
	case "video":
		var v db.VideoTaskRecord
		if err := gormDB.Model(&db.VideoTaskRecord{}).Where("task_id = ? OR id = ?", id, id).First(&v).Error; err != nil {
			return WorkNode{}, false
		}
		return videoRecordToNode(v, projTitles[strings.TrimSpace(v.ProjectID)]), true
	case "audio":
		var a db.AudioGenerationRecord
		if err := gormDB.Model(&db.AudioGenerationRecord{}).Omit("blob_data").Where("id = ?", id).First(&a).Error; err != nil {
			return WorkNode{}, false
		}
		return audioRecordToNode(a, projTitles[strings.TrimSpace(a.ProjectID)]), true
	default:
		return WorkNode{}, false
	}
}

func hasMatchingDerivedRef(refs []string, targetKind, targetID string) bool {
	for _, r := range refs {
		if db.WorkRefMatches(r, targetKind, targetID) {
			return true
		}
	}
	return false
}

func toThumbURL(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return ""
	}
	if strings.HasPrefix(u, "/storage/images/") && !strings.Contains(u, "?") {
		return u + "?w=480"
	}
	return u
}

func resolveVideoCoverURL(v db.VideoTaskRecord) string {
	cover := strings.TrimSpace(v.CoverPath)
	if strings.HasPrefix(cover, "/storage/") || strings.HasPrefix(cover, "/v1/") || strings.HasPrefix(cover, "http://") || strings.HasPrefix(cover, "https://") {
		return cover
	}
	if img := strings.TrimSpace(v.ImageURL); img != "" && !strings.HasPrefix(strings.ToLower(img), "data:") {
		return img
	}
	return ""
}

func resolveVideoPlaybackURL(v db.VideoTaskRecord) string {
	taskID := strings.TrimSpace(v.TaskID)
	if taskID == "" {
		taskID = strings.TrimSpace(v.ID)
	}
	if strings.EqualFold(strings.TrimSpace(v.Status), "SUCCEEDED") && taskID != "" {
		return "/v1/videos/files/" + taskID
	}
	if strings.TrimSpace(v.StorageURL) != "" {
		return strings.TrimSpace(v.StorageURL)
	}
	return strings.TrimSpace(v.VideoURL)
}

func truncateSummary(text string, maxRunes int) string {
	clean := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " "))
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	return string(runes[:maxRunes]) + "…"
}

func imageCategoryLabel(category string) string {
	switch strings.TrimSpace(category) {
	case "character_portrait", "character":
		return "定妆图"
	case "scene_anchor", "scene":
		return "场景锚点"
	case "prop":
		return "道具参考"
	case "storyboard_frame", "storyboard":
		return "分镜图"
	case "reference":
		return "参考图"
	default:
		return "图片"
	}
}

func imageCategoryStageOrder(category string) int {
	switch strings.TrimSpace(category) {
	case "character_portrait", "character":
		return 1
	case "scene_anchor", "scene":
		return 2
	case "prop":
		return 3
	case "storyboard_frame", "storyboard":
		return 4
	case "reference":
		return 5
	default:
		return 6
	}
}

func rowTypeSortWeight(rowType string) int {
	switch rowType {
	case "role":
		return 1
	case "shot":
		return 2
	default:
		return 3
	}
}

func workKindSortWeight(kind string) int {
	switch kind {
	case "image":
		return 1
	case "video":
		return 2
	case "audio":
		return 3
	default:
		return 4
	}
}

func buildRowLabel(rowType, roleName string, shotIndex int, images []db.GalleryWork) string {
	switch rowType {
	case "shot":
		if roleName != "" {
			return fmt.Sprintf("镜头 #%d · %s", shotIndex, roleName)
		}
		return fmt.Sprintf("镜头 #%d", shotIndex)
	case "role":
		prefix := "角色"
		if len(images) > 0 {
			allScene := true
			allProp := true
			for _, img := range images {
				if img.Category != "scene_anchor" && img.Category != "scene" {
					allScene = false
				}
				if img.Category != "prop" {
					allProp = false
				}
			}
			if allScene {
				prefix = "场景"
			} else if allProp {
				prefix = "道具"
			}
		}
		return prefix + " · " + roleName
	default:
		return "未分组产出"
	}
}

func firstNonEmptyWorkTitle(imgs []db.GalleryWork, vids []db.VideoTaskRecord, auds []db.AudioGenerationRecord) string {
	for _, w := range imgs {
		if t := strings.TrimSpace(w.ProjectTitle); t != "" {
			return t
		}
	}
	for _, v := range vids {
		if t := strings.TrimSpace(v.ProjectTitle); t != "" {
			return t
		}
	}
	for _, a := range auds {
		if t := strings.TrimSpace(a.ProjectTitle); t != "" {
			return t
		}
	}
	return ""
}

func galleryWorkToNode(img db.GalleryWork, fallbackProjectTitle string) WorkNode {
	title := strings.TrimSpace(img.ProjectTitle)
	if title == "" {
		title = strings.TrimSpace(fallbackProjectTitle)
	}
	src := strings.TrimSpace(img.Source)
	if src == "" {
		src = "image_studio"
	}
	return WorkNode{
		ID:           img.ID,
		Kind:         "image",
		Ref:          db.FormatWorkRef("image", img.ID),
		Title:        truncateSummary(img.Prompt, 48),
		Prompt:       img.Prompt,
		Model:        img.Model,
		URL:          img.URL,
		ThumbURL:     toThumbURL(img.URL),
		Category:     img.Category,
		Label:        imageCategoryLabel(img.Category),
		Source:       src,
		ProjectID:    strings.TrimSpace(img.ProjectID),
		ProjectTitle: title,
		RoleName:     strings.TrimSpace(img.RoleName),
		ShotIndex:    img.ShotIndex,
		BatchID:      strings.TrimSpace(img.BatchID),
		VersionCount: 1,
		DerivedFrom:  append([]string(nil), img.DerivedFrom...),
		CreatedAt:    img.CreatedAt,
	}
}

func videoRecordToNode(v db.VideoTaskRecord, fallbackProjectTitle string) WorkNode {
	taskID := strings.TrimSpace(v.TaskID)
	if taskID == "" {
		taskID = strings.TrimSpace(v.ID)
	}
	title := strings.TrimSpace(v.ProjectTitle)
	if title == "" {
		title = strings.TrimSpace(fallbackProjectTitle)
	}
	src := strings.TrimSpace(v.Source)
	if src == "" {
		src = "video_studio"
	}
	rev := v.Revision
	if rev <= 0 {
		rev = 1
	}
	rootID := strings.TrimSpace(v.RootTaskID)
	if rootID == "" {
		rootID = taskID
	}
	dur := v.DurationSec
	if dur <= 0 && v.Duration > 0 {
		dur = float64(v.Duration)
	}
	cover := resolveVideoCoverURL(v)
	label := fmt.Sprintf("视频 v%d", rev)
	if rev <= 1 {
		label = "视频"
	}
	return WorkNode{
		ID:           taskID,
		Kind:         "video",
		Ref:          db.FormatWorkRef("video", taskID),
		Title:        truncateSummary(v.Prompt, 48),
		Prompt:       v.Prompt,
		Model:        v.Model,
		Provider:     v.Provider,
		URL:          resolveVideoPlaybackURL(v),
		ThumbURL:     toThumbURL(cover),
		Label:        label,
		Source:       src,
		Status:       v.Status,
		ProjectID:    strings.TrimSpace(v.ProjectID),
		ProjectTitle: title,
		RoleName:     strings.TrimSpace(v.RoleName),
		ShotIndex:    v.ShotIndex,
		BatchID:      strings.TrimSpace(v.BatchID),
		RootTaskID:   rootID,
		ParentTaskID: strings.TrimSpace(v.ParentTaskID),
		Revision:     rev,
		VersionCount: 1,
		Duration:     dur,
		DerivedFrom:  append([]string(nil), v.DerivedFrom...),
		CreatedAt:    v.CreatedAt,
	}
}

func audioRecordToNode(a db.AudioGenerationRecord, fallbackProjectTitle string) WorkNode {
	title := strings.TrimSpace(a.ProjectTitle)
	if title == "" {
		title = strings.TrimSpace(fallbackProjectTitle)
	}
	src := strings.TrimSpace(a.Source)
	if src == "" {
		src = "tts_studio"
	}
	label := "配音"
	if strings.TrimSpace(a.VoiceName) != "" {
		label = "配音 · " + strings.TrimSpace(a.VoiceName)
	}
	return WorkNode{
		ID:           a.ID,
		Kind:         "audio",
		Ref:          db.FormatWorkRef("audio", a.ID),
		Title:        truncateSummary(a.InputText, 48),
		Prompt:       a.InputText,
		Model:        a.VoiceID,
		Provider:     a.Provider,
		URL:          a.AudioURL,
		Label:        label,
		Source:       src,
		ProjectID:    strings.TrimSpace(a.ProjectID),
		ProjectTitle: title,
		RoleName:     strings.TrimSpace(a.RoleName),
		ShotIndex:    a.ShotIndex,
		BatchID:      strings.TrimSpace(a.BatchID),
		VersionCount: 1,
		Duration:     a.Duration,
		DerivedFrom:  append([]string(nil), a.DerivedFrom...),
		CreatedAt:    a.CreatedAt,
	}
}

// foldVideoVersionChains 按 root_task_id || task_id 折叠视频精修版本链，每链输出 1 个代表节点（取最新版）并附带版本列表。
func foldVideoVersionChains(videos []db.VideoTaskRecord, fallbackProjectTitle string) []WorkNode {
	if len(videos) == 0 {
		return nil
	}
	type chainGroup struct {
		chainKey   string
		records    []db.VideoTaskRecord
		earliestAt time.Time
	}
	groups := make(map[string]*chainGroup)
	order := make([]string, 0, len(videos))

	for _, v := range videos {
		taskID := strings.TrimSpace(v.TaskID)
		if taskID == "" {
			taskID = strings.TrimSpace(v.ID)
		}
		chainKey := strings.TrimSpace(v.RootTaskID)
		if chainKey == "" {
			chainKey = taskID
		}
		g, ok := groups[chainKey]
		if !ok {
			g = &chainGroup{
				chainKey:   chainKey,
				earliestAt: v.CreatedAt,
			}
			groups[chainKey] = g
			order = append(order, chainKey)
		} else if !v.CreatedAt.IsZero() && (g.earliestAt.IsZero() || v.CreatedAt.Before(g.earliestAt)) {
			g.earliestAt = v.CreatedAt
		}
		g.records = append(g.records, v)
	}

	sort.SliceStable(order, func(i, j int) bool {
		return groups[order[i]].earliestAt.Before(groups[order[j]].earliestAt)
	})

	out := make([]WorkNode, 0, len(order))
	for _, key := range order {
		g := groups[key]
		sort.SliceStable(g.records, func(i, j int) bool {
			ri := g.records[i].Revision
			if ri <= 0 {
				ri = 1
			}
			rj := g.records[j].Revision
			if rj <= 0 {
				rj = 1
			}
			if ri != rj {
				return ri < rj
			}
			return g.records[i].CreatedAt.Before(g.records[j].CreatedAt)
		})

		latest := g.records[len(g.records)-1]
		node := videoRecordToNode(latest, fallbackProjectTitle)
		node.RootTaskID = g.chainKey
		node.VersionCount = len(g.records)
		if len(g.records) > 1 {
			node.Label = fmt.Sprintf("视频 v%d", node.Revision)
		}

		versions := make([]WorkVersionSummary, 0, len(g.records))
		var unionDerived []string
		for idx, r := range g.records {
			rev := r.Revision
			if rev <= 0 {
				rev = idx + 1
			}
			tid := strings.TrimSpace(r.TaskID)
			if tid == "" {
				tid = strings.TrimSpace(r.ID)
			}
			versions = append(versions, WorkVersionSummary{
				ID:        tid,
				Revision:  rev,
				Status:    r.Status,
				URL:       resolveVideoPlaybackURL(r),
				ThumbURL:  toThumbURL(resolveVideoCoverURL(r)),
				CreatedAt: r.CreatedAt,
			})
			unionDerived = append(unionDerived, r.DerivedFrom...)
		}
		node.Versions = versions
		node.DerivedFrom = db.NormalizeDerivedFrom(unionDerived)
		out = append(out, node)
	}
	return out
}
