package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/audit"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/storage"
	"ai-web-free/web"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// VideoModelInfo 视频模型元数据
type VideoModelInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Provider     string   `json:"provider"`
	Description  string   `json:"description"`
	MaxDuration  int      `json:"max_duration"`
	Resolutions  []string `json:"resolutions"`
	AspectRatios []string `json:"aspect_ratios,omitempty"`
	SupportsI2V  bool     `json:"supports_i2v"`
	SupportsA2V  bool     `json:"supports_a2v"`
	IsFreeTier   bool     `json:"is_free_tier"`
	Available    bool     `json:"available"`
	Tag          string   `json:"tag"`
}

// SupportedVideoModels 预置支持的免费视频大模型清单
var SupportedVideoModels = []VideoModelInfo{
	{
		ID:           "THUDM/CogVideoX-5b",
		Name:         "CogVideoX-5B (硅基流动 / 智谱)",
		Provider:     "siliconflow",
		Description:  "清华 & 智谱开源 50 亿参数商业级视频大模型，高动作流畅度与 3D 深度物理表现",
		MaxDuration:  10,
		Resolutions:  []string{"720x480", "1024x1024", "1280x720", "720x1280"},
		AspectRatios: []string{"16:9", "9:16", "1:1", "3:2"},
		SupportsI2V:  true,
		SupportsA2V:  false,
		IsFreeTier:   true,
		Tag:          "官方SLA · 免费额度",
	},
	{
		ID:           "THUDM/CogVideoX-2b",
		Name:         "CogVideoX-2B 极速版",
		Provider:     "siliconflow",
		Description:  "轻量版极速文生视频模型，快速生成 5 秒创意镜头与原型预览",
		MaxDuration:  5,
		Resolutions:  []string{"720x480"},
		AspectRatios: []string{"3:2"},
		SupportsI2V:  true,
		SupportsA2V:  false,
		IsFreeTier:   true,
		Tag:          "轻量极速 · 极低延迟",
	},
	{
		ID:           "muse-video",
		Name:         "Meta AI Muse (音画一体协同)",
		Provider:     "meta_muse",
		Description:  "Meta Superintelligence 原生多模态音视频协同大模型，自带环境音效与动态背景配乐",
		MaxDuration:  10,
		Resolutions:  []string{"720x1280 (9:16)", "1280x720 (16:9)"},
		AspectRatios: []string{"9:16", "16:9", "1:1"},
		SupportsI2V:  true,
		SupportsA2V:  true,
		IsFreeTier:   true,
		Tag:          "原生音视频 · 免算力逆向",
	},
	{
		ID:           "muse-talk",
		Name:         "Meta MuseTalk (角色数字人口型同步)",
		Provider:     "meta_muse",
		Description:  "短剧短视频主力驱动：将角色正脸定妆图与 TTS 语音精确对齐口型，生成自然说话视频",
		MaxDuration:  15,
		Resolutions:  []string{"720x1280 (9:16)", "1080x1920 (9:16)"},
		AspectRatios: []string{"9:16"},
		SupportsI2V:  true,
		SupportsA2V:  true,
		IsFreeTier:   true,
		Tag:          "数字人对白 · 短剧主力",
	},
	{
		ID:           "jimeng-video-2.0",
		Name:         "字节即梦 2.0 (电影级运镜)",
		Provider:     "jimeng",
		Description:  "字节跳动自研高质量文生视频，专业级镜头运动（推拉摇移）与超清光影",
		MaxDuration:  5,
		Resolutions:  []string{"1080p", "720p"},
		AspectRatios: []string{"16:9", "9:16", "1:1", "4:3", "3:4"},
		SupportsI2V:  true,
		SupportsA2V:  false,
		IsFreeTier:   true,
		Tag:          "每日免费积分",
	},
	{
		ID:           "wan-video-v1",
		Name:         "通义万相 Wanx 2.1 (文生/首帧图生视频)",
		Provider:     "dashscope",
		Description:  "阿里云百炼通义万相 Wan2.1，支持文本与参考首帧图生视频，人物景别与运动过渡稳定",
		MaxDuration:  5,
		Resolutions:  []string{"1280x720", "720x1280", "960x960"},
		AspectRatios: []string{"16:9", "9:16", "1:1"},
		SupportsI2V:  true,
		SupportsA2V:  false,
		IsFreeTier:   true,
		Tag:          "百炼 API · 图生视频",
	},
	{
		ID:           "veo-3",
		Name:         "Google Veo 3 (Flow / Gemini Pro)",
		Provider:     "gemini",
		Description:  "Google 最新旗舰视频大模型，支持高动态光影文生视频与首帧参考图生视频",
		MaxDuration:  8,
		Resolutions:  []string{"1280x720 (16:9)", "720x1280 (9:16)", "1024x1024 (1:1)"},
		AspectRatios: []string{"16:9", "9:16", "1:1"},
		SupportsI2V:  true,
		SupportsA2V:  false,
		IsFreeTier:   true,
		Tag:          "Google Flow · 旗舰视频",
	},
	{
		ID:           "veo-3-fast",
		Name:         "Google Veo 3 Fast (极速出片)",
		Provider:     "gemini",
		Description:  "Google Veo 3 快速通道，低配额消耗高速生成 16:9 / 9:16 高清视频",
		MaxDuration:  8,
		Resolutions:  []string{"1280x720 (16:9)", "720x1280 (9:16)", "1024x1024 (1:1)"},
		AspectRatios: []string{"16:9", "9:16", "1:1"},
		SupportsI2V:  true,
		SupportsA2V:  false,
		IsFreeTier:   true,
		Tag:          "Google Flow · 极速",
	},
	{
		ID:           "veo-2",
		Name:         "Google Veo 2 (经典稳定版)",
		Provider:     "gemini",
		Description:  "Google Veo 2 视频大模型，镜头稳定、物理一致性出色",
		MaxDuration:  8,
		Resolutions:  []string{"1280x720 (16:9)", "720x1280 (9:16)", "1024x1024 (1:1)"},
		AspectRatios: []string{"16:9", "9:16", "1:1"},
		SupportsI2V:  true,
		SupportsA2V:  false,
		IsFreeTier:   true,
		Tag:          "Google Flow · 稳定",
	},
	{
		ID:           "veo-3-flow",
		Name:         "Google Flow Veo 3 (Labs 专属)",
		Provider:     "gemini",
		Description:  "强制走 labs.google/fx Flow 工作室与 reCAPTCHA 通道生成 Veo 3 视频",
		MaxDuration:  8,
		Resolutions:  []string{"1280x720 (16:9)", "720x1280 (9:16)", "1024x1024 (1:1)"},
		AspectRatios: []string{"16:9", "9:16", "1:1"},
		SupportsI2V:  true,
		SupportsA2V:  false,
		IsFreeTier:   true,
		Tag:          "Labs Flow 专线",
	},
	{
		ID:           "veo-2-flow",
		Name:         "Google Flow Veo 2 (Labs 专属)",
		Provider:     "gemini",
		Description:  "强制走 labs.google/fx Flow 工作室通道生成 Veo 2 视频",
		MaxDuration:  8,
		Resolutions:  []string{"1280x720 (16:9)", "720x1280 (9:16)", "1024x1024 (1:1)"},
		AspectRatios: []string{"16:9", "9:16", "1:1"},
		SupportsI2V:  true,
		SupportsA2V:  false,
		IsFreeTier:   true,
		Tag:          "Labs Flow 专线",
	},
}

// VideoTask 视频生成任务模型（内存态与 API 响应）
type VideoTask struct {
	TaskID            string    `json:"task_id"`
	VidID             string    `json:"vid_id,omitempty"`
	AccountEmail      string    `json:"account_email,omitempty"`
	Provider          string    `json:"provider"`
	Model             string    `json:"model"`
	Prompt            string    `json:"prompt"`
	ImageURL          string    `json:"image_url,omitempty"`
	AudioURL          string    `json:"audio_url,omitempty"`
	Duration          int       `json:"duration"`
	AspectRatio       string    `json:"aspect_ratio,omitempty"`
	Resolution        string    `json:"resolution,omitempty"`
	Status            string    `json:"status"` // "PENDING" | "RUNNING" | "SUCCEEDED" | "FAILED"
	Progress          int       `json:"progress"`
	VideoURL          string    `json:"video_url,omitempty"`
	LocalURL          string    `json:"local_url,omitempty"`
	LocalFilePath     string    `json:"local_file_path,omitempty"`
	LocalExists       bool      `json:"local_exists,omitempty"`
	StorageURL        string    `json:"storage_url,omitempty"`
	FileSize          int64     `json:"file_size,omitempty"`
	Width             int       `json:"width,omitempty"`
	Height            int       `json:"height,omitempty"`
	DurationSec       float64   `json:"duration_sec,omitempty"`
	CoverPath         string    `json:"cover_path,omitempty"`
	ErrorMsg          string    `json:"error_msg,omitempty"`
	UpstreamSessionID string    `json:"upstream_session_id,omitempty"`
	UpstreamMsgID     string    `json:"upstream_msg_id,omitempty"`
	UpstreamSeq       int64     `json:"upstream_seq,omitempty"`
	UpstreamAssetPath string    `json:"upstream_asset_path,omitempty"`
	UpstreamAssetURL  string    `json:"upstream_asset_url,omitempty"`
	ExpectedBytes     int64     `json:"expected_bytes,omitempty"`
	UpstreamMeta      string    `json:"upstream_meta,omitempty"`
	ParentTaskID      string    `json:"parent_task_id,omitempty"`
	RootTaskID        string    `json:"root_task_id,omitempty"`
	Revision          int       `json:"revision,omitempty"`
	ProjectID         string    `json:"project_id,omitempty"`
	ProjectTitle      string    `json:"project_title,omitempty"`
	RoleName          string    `json:"role_name,omitempty"`
	ShotIndex         int       `json:"shot_index,omitempty"`
	Source            string    `json:"source,omitempty"`
	BatchID           string    `json:"batch_id,omitempty"`
	DerivedFrom       []string  `json:"derived_from,omitempty"`
	SeriesID          string    `json:"series_id,omitempty"`
	EpisodeID         string    `json:"episode_id,omitempty"`
	ShotID            string    `json:"shot_id,omitempty"`
	MuseBindingID     string    `json:"muse_binding_id,omitempty"`
	MuseSessionRole   string    `json:"muse_session_role,omitempty"`
	MuseWorkspaceDir  string    `json:"muse_workspace_dir,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	CompletedAt       time.Time `json:"completed_at,omitempty"`
	museRoute         *provider.MuseRouteOptions
}

// LocalVideoArtifact 表示已落地本地磁盘的视频文件及其纯 Go 解析元数据。
type LocalVideoArtifact struct {
	TaskID        string  `json:"task_id"`
	LocalFilePath string  `json:"local_file_path"`
	LocalExists   bool    `json:"local_exists"`
	LocalURL      string  `json:"local_url"`
	StorageURL    string  `json:"storage_url,omitempty"`
	MimeType      string  `json:"mime_type"`
	FileSize      int64   `json:"file_size"`
	Width         int     `json:"width,omitempty"`
	Height        int     `json:"height,omitempty"`
	Resolution    string  `json:"resolution,omitempty"`
	AspectRatio   string  `json:"aspect_ratio,omitempty"`
	DurationSec   float64 `json:"duration_sec,omitempty"`
	CoverPath     string  `json:"cover_path,omitempty"`
}

// VideoHandler 处理 /v1/videos/* 视频生成、模型列表与任务轮询
type VideoHandler struct {
	mu                   sync.RWMutex
	tasks                map[string]*VideoTask
	order                []string
	registry             *provider.Registry
	auditLog             *audit.RingBuffer
	storageEngine        storage.StorageEngine
	pollIntervalOverride time.Duration
}

// SetStorageEngine 注入统一媒体存储引擎，用于解析本地参考图与缓存同源视频文件
func (h *VideoHandler) SetStorageEngine(engine storage.StorageEngine) {
	h.storageEngine = engine
}

// NewVideoHandler 创建视频处理器并恢复数据库历史任务
func NewVideoHandler(reg *provider.Registry, auditLog *audit.RingBuffer) *VideoHandler {
	h := &VideoHandler{
		tasks:    make(map[string]*VideoTask),
		registry: reg,
		auditLog: auditLog,
	}

	// 尝试从持久化数据库恢复历史视频任务（按创建时间倒序取最新 200 条，再正序写入 h.order）
	gormDB := db.GetDB()
	if gormDB != nil {
		var records []db.VideoTaskRecord
		if err := gormDB.Order("created_at desc").Limit(200).Find(&records).Error; err == nil {
			for i := len(records) - 1; i >= 0; i-- {
				r := records[i]
				task := videoTaskFromRecord(r)
				// 服务重启前遗留的 RUNNING/PENDING 任务无法继续后台执行，转为 FAILED 以便界面显示并支持「抢救拉取」
				if r.Status == "RUNNING" || r.Status == "PENDING" {
					task.Status = "FAILED"
					task.Progress = 0
					if task.ErrorMsg == "" {
						task.ErrorMsg = "服务重启导致任务中断，若 Muse 已出片可点击「抢救拉取」恢复"
					}
					_ = gormDB.Model(&db.VideoTaskRecord{}).
						Where("task_id = ? OR id = ?", r.TaskID, r.TaskID).
						Updates(map[string]interface{}{
							"status":    "FAILED",
							"progress":  0,
							"error_msg": task.ErrorMsg,
						}).Error
				}
				h.tasks[r.TaskID] = task
				h.order = append(h.order, r.TaskID)
			}
		}
	}

	return h
}

// VideoGenerationRequest 视频生成请求体
type VideoGenerationRequest struct {
	Model                 string   `json:"model"`
	Prompt                string   `json:"prompt"`
	ImageURL              string   `json:"image_url,omitempty"`
	AudioURL              string   `json:"audio_url,omitempty"`
	Duration              int      `json:"duration,omitempty"`
	AspectRatio           string   `json:"aspect_ratio,omitempty"`
	Resolution            string   `json:"resolution,omitempty"`
	Wait                  bool     `json:"wait,omitempty"`
	NoMockFallback        bool     `json:"no_mock_fallback,omitempty"`
	ProjectID             string   `json:"project_id,omitempty"`
	ProjectTitle          string   `json:"project_title,omitempty"`
	RoleName              string   `json:"role_name,omitempty"`
	ShotIndex             int      `json:"shot_index,omitempty"`
	Source                string   `json:"source,omitempty"`
	BatchID               string   `json:"batch_id,omitempty"`
	DerivedFrom           []string `json:"derived_from,omitempty"`
	ParentTaskID          string   `json:"parent_task_id,omitempty"`
	RootTaskID            string   `json:"root_task_id,omitempty"`
	SeriesID              string   `json:"series_id,omitempty"`
	EpisodeID             string   `json:"episode_id,omitempty"`
	EpisodeNumber         int      `json:"episode_number,omitempty"`
	ShotID                string   `json:"shot_id,omitempty"`
	ScopeKey              string   `json:"scope_key,omitempty"`
	MuseSessionMode       string   `json:"muse_session_mode,omitempty"`
	WorkspaceDir          string   `json:"workspace_dir,omitempty"`
	WorkspaceRefs         []string `json:"workspace_refs,omitempty"`
	RequiredVaultAssetIDs []string `json:"required_vault_asset_ids,omitempty"`
	MuseBindingID         string   `json:"muse_binding_id,omitempty"`
	PreferredAccountID    string   `json:"preferred_account_id,omitempty"`
}

type resolvedVideoLineage struct {
	ProjectID             string
	ProjectTitle          string
	RoleName              string
	ShotIndex             int
	Source                string
	BatchID               string
	DerivedFrom           []string
	ParentTaskID          string
	RootTaskID            string
	SeriesID              string
	EpisodeID             string
	EpisodeNumber         int
	ShotID                string
	ScopeKey              string
	MuseSessionMode       string
	MuseBindingID         string
	MuseSessionRole       string
	MuseWorkspaceDir      string
	WorkspaceRefs         []string
	RequiredVaultAssetIDs []string
	PreferredAccountID    string
}

func resolveVideoLineage(req VideoGenerationRequest, providerName, taskID string) resolvedVideoLineage {
	gormDB := db.GetDB()
	projectID := strings.TrimSpace(req.ProjectID)
	projectTitle := strings.TrimSpace(req.ProjectTitle)
	roleName := strings.TrimSpace(req.RoleName)
	shotIndex := req.ShotIndex
	if shotIndex < 0 {
		shotIndex = 0
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "video_studio"
	}
	batchID := strings.TrimSpace(req.BatchID)
	seriesID := strings.TrimSpace(req.SeriesID)
	episodeID := strings.TrimSpace(req.EpisodeID)
	episodeNumber := req.EpisodeNumber
	shotID := strings.TrimSpace(req.ShotID)
	parentTaskID := strings.TrimSpace(req.ParentTaskID)
	rootTaskID := strings.TrimSpace(req.RootTaskID)
	scopeKey := strings.TrimSpace(req.ScopeKey)
	sessionMode := strings.TrimSpace(req.MuseSessionMode)
	bindingID := strings.TrimSpace(req.MuseBindingID)
	workspaceDir := strings.TrimSpace(req.WorkspaceDir)
	preferredAccount := strings.TrimSpace(req.PreferredAccountID)

	if parentTaskID != "" && gormDB != nil {
		var pt db.VideoTaskRecord
		if err := gormDB.Where("task_id = ? OR id = ?", parentTaskID, parentTaskID).Limit(1).Take(&pt).Error; err == nil {
			if rootTaskID == "" {
				rootTaskID = firstNonEmptyString(pt.RootTaskID, pt.TaskID)
			}
			if projectID == "" {
				projectID = pt.ProjectID
			}
			if projectTitle == "" {
				projectTitle = pt.ProjectTitle
			}
			if batchID == "" {
				batchID = pt.BatchID
			}
			if seriesID == "" {
				seriesID = pt.SeriesID
			}
			if episodeID == "" {
				episodeID = pt.EpisodeID
			}
			if shotID == "" {
				shotID = pt.ShotID
			}
			if workspaceDir == "" {
				workspaceDir = pt.MuseWorkspaceDir
			}
			if preferredAccount == "" {
				preferredAccount = pt.AccountEmail
			}
		}
	}

	derivedFrom := db.NormalizeDerivedFrom(req.DerivedFrom)
	if len(derivedFrom) == 0 && (strings.TrimSpace(req.ImageURL) != "" || strings.TrimSpace(req.AudioURL) != "") && gormDB != nil {
		derivedFrom = db.ResolveMediaDerivedFrom(gormDB, req.ImageURL, req.AudioURL)
	}
	if projectID != "" && gormDB != nil {
		var hTitle string
		hTitle, seriesID, episodeID, episodeNumber = hydrateScopeFromDramaProject(projectID, seriesID, episodeID, episodeNumber)
		if projectTitle == "" {
			projectTitle = hTitle
		}
	}
	if episodeID == "" && episodeNumber > 0 {
		episodeID = fmt.Sprintf("ep%02d", episodeNumber)
	}

	museSessionRole := ""
	if providerName == "meta_muse" {
		if strings.EqualFold(sessionMode, "legacy") {
			museSessionRole = "legacy"
		} else {
			if sessionMode == "" {
				sessionMode = "auto"
			}
			if strings.EqualFold(sessionMode, provider.MuseRoleMaster) {
				museSessionRole = provider.MuseRoleMaster
			} else {
				museSessionRole = provider.MuseRoleSideChat
			}
			sc := provider.ResolveMuseScope(provider.MuseScopeInput{
				ScopeKey:      scopeKey,
				SeriesID:      seriesID,
				ProjectID:     projectID,
				ProjectTitle:  projectTitle,
				EpisodeID:     episodeID,
				EpisodeNumber: episodeNumber,
				ShotID:        shotID,
				BatchID:       batchID,
				RootTaskID:    firstNonEmptyString(rootTaskID, taskID),
				TaskID:        taskID,
				WorkspaceDir:  workspaceDir,
			})
			scopeKey = sc.ScopeKey
			workspaceDir = sc.WorkspaceDir
			if sc.SeriesID != "" && seriesID == "" {
				seriesID = sc.SeriesID
			}
			if sc.EpisodeID != "" && episodeID == "" {
				episodeID = sc.EpisodeID
			}
		}
	}

	return resolvedVideoLineage{
		ProjectID:             projectID,
		ProjectTitle:          projectTitle,
		RoleName:              roleName,
		ShotIndex:             shotIndex,
		Source:                source,
		BatchID:               batchID,
		DerivedFrom:           derivedFrom,
		ParentTaskID:          parentTaskID,
		RootTaskID:            rootTaskID,
		SeriesID:              seriesID,
		EpisodeID:             episodeID,
		EpisodeNumber:         episodeNumber,
		ShotID:                shotID,
		ScopeKey:              scopeKey,
		MuseSessionMode:       sessionMode,
		MuseBindingID:         bindingID,
		MuseSessionRole:       museSessionRole,
		MuseWorkspaceDir:      workspaceDir,
		WorkspaceRefs:         append([]string(nil), req.WorkspaceRefs...),
		RequiredVaultAssetIDs: append([]string(nil), req.RequiredVaultAssetIDs...),
		PreferredAccountID:    preferredAccount,
	}
}

func hydrateScopeFromDramaProject(projectID, seriesID, episodeID string, episodeNumber int) (projectTitle, outSeriesID, outEpisodeID string, outEpisodeNumber int) {
	outSeriesID = strings.TrimSpace(seriesID)
	outEpisodeID = strings.TrimSpace(episodeID)
	outEpisodeNumber = episodeNumber
	pid := strings.TrimSpace(projectID)
	gormDB := db.GetDB()
	if pid == "" || gormDB == nil {
		return "", outSeriesID, outEpisodeID, outEpisodeNumber
	}
	projectTitle = db.LookupProjectTitle(gormDB, pid)
	if outSeriesID == "" || (outEpisodeID == "" && outEpisodeNumber <= 0) {
		var pRec db.DramaProjectRecord
		if err := gormDB.Select("project_json,title").Where("id = ?", pid).Limit(1).Take(&pRec).Error; err == nil {
			if projectTitle == "" {
				projectTitle = pRec.Title
			}
			if strings.TrimSpace(pRec.ProjectJSON) != "" {
				var meta struct {
					SeriesID      string `json:"series_id"`
					EpisodeNumber int    `json:"episode_number"`
				}
				if json.Unmarshal([]byte(pRec.ProjectJSON), &meta) == nil {
					if outSeriesID == "" {
						outSeriesID = strings.TrimSpace(meta.SeriesID)
					}
					if outEpisodeNumber <= 0 && meta.EpisodeNumber > 0 {
						outEpisodeNumber = meta.EpisodeNumber
					}
				}
			}
		}
	}
	if outEpisodeID == "" && outEpisodeNumber > 0 {
		outEpisodeID = fmt.Sprintf("ep%02d", outEpisodeNumber)
	}
	return projectTitle, outSeriesID, outEpisodeID, outEpisodeNumber
}

func buildMuseRouteFromLineage(l resolvedVideoLineage, taskID string) *provider.MuseRouteOptions {
	if strings.EqualFold(strings.TrimSpace(l.MuseSessionMode), "legacy") {
		return &provider.MuseRouteOptions{SessionMode: "legacy"}
	}
	return &provider.MuseRouteOptions{
		ScopeKey:              l.ScopeKey,
		SeriesID:              l.SeriesID,
		ProjectID:             l.ProjectID,
		ProjectTitle:          l.ProjectTitle,
		EpisodeID:             l.EpisodeID,
		EpisodeNumber:         l.EpisodeNumber,
		ShotID:                l.ShotID,
		ShotIndex:             l.ShotIndex,
		BatchID:               l.BatchID,
		RootTaskID:            firstNonEmptyString(l.RootTaskID, taskID),
		SessionMode:           l.MuseSessionMode,
		WorkspaceDir:          l.MuseWorkspaceDir,
		WorkspaceRefs:         append([]string(nil), l.WorkspaceRefs...),
		RequiredVaultAssetIDs: append([]string(nil), l.RequiredVaultAssetIDs...),
		BindingID:             l.MuseBindingID,
		PreferredAccountID:    l.PreferredAccountID,
	}
}

func findVideoModelInfo(model string) (VideoModelInfo, bool) {
	trimmed := strings.TrimSpace(model)
	for _, m := range SupportedVideoModels {
		if strings.EqualFold(m.ID, trimmed) {
			return m, true
		}
	}
	return VideoModelInfo{}, false
}

func modelSupportsAspectRatio(m VideoModelInfo, ar string) bool {
	if len(m.AspectRatios) == 0 {
		return true
	}
	for _, cand := range m.AspectRatios {
		if strings.EqualFold(cand, ar) {
			return true
		}
	}
	return false
}

func modelSupportsResolution(m VideoModelInfo, res string) bool {
	if len(m.Resolutions) == 0 {
		return true
	}
	norm := provider.NormalizeVideoResolution(res)
	for _, cand := range m.Resolutions {
		if strings.EqualFold(cand, res) || strings.EqualFold(provider.NormalizeVideoResolution(cand), norm) {
			return true
		}
	}
	return false
}

func validateAndNormalizeVideoRequest(req *VideoGenerationRequest) (string, string, error) {
	if req == nil {
		return "", "prompt", fmt.Errorf("empty video generation request")
	}
	if strings.TrimSpace(req.Prompt) == "" && strings.TrimSpace(req.ImageURL) == "" {
		return "", "prompt", fmt.Errorf("Either prompt or image_url must be provided for video generation")
	}
	if strings.TrimSpace(req.Model) == "" {
		req.Model = "THUDM/CogVideoX-5b"
	} else {
		req.Model = strings.TrimSpace(req.Model)
	}
	if req.Duration < 0 {
		return "", "duration", fmt.Errorf("duration must be positive")
	}
	if req.Duration == 0 {
		req.Duration = 5
	}
	req.AspectRatio = provider.NormalizeVideoAspectRatio(req.AspectRatio)
	req.Resolution = provider.NormalizeVideoResolution(req.Resolution)

	if info, ok := findVideoModelInfo(req.Model); ok {
		if info.MaxDuration > 0 && req.Duration > info.MaxDuration {
			return "", "duration", fmt.Errorf("duration %d exceeds max_duration %d for model %s", req.Duration, info.MaxDuration, info.ID)
		}
		if strings.TrimSpace(req.ImageURL) != "" && !info.SupportsI2V {
			return "", "image_url", fmt.Errorf("model %s does not support image_url (image-to-video)", info.ID)
		}
		if strings.TrimSpace(req.AudioURL) != "" && !info.SupportsA2V {
			return "", "audio_url", fmt.Errorf("model %s does not support audio_url (audio-to-video)", info.ID)
		}
		if req.AspectRatio != "" && !modelSupportsAspectRatio(info, req.AspectRatio) {
			return "", "aspect_ratio", fmt.Errorf("unsupported aspect_ratio %q for model %s (supported: %s)", req.AspectRatio, info.ID, strings.Join(info.AspectRatios, ", "))
		}
		if req.Resolution != "" && !modelSupportsResolution(info, req.Resolution) {
			return "", "resolution", fmt.Errorf("unsupported resolution %q for model %s (supported: %s)", req.Resolution, info.ID, strings.Join(info.Resolutions, ", "))
		}
	}
	return resolveVideoProviderName(req.Model), "", nil
}

// BuildVideoModelsList 返回携带实时渠道可用状态的视频模型列表。
func (h *VideoHandler) BuildVideoModelsList() []VideoModelInfo {
	out := make([]VideoModelInfo, len(SupportedVideoModels))
	for i, m := range SupportedVideoModels {
		m.Available = h.hasActiveCredentials(m.Provider)
		out[i] = m
	}
	return out
}

// ListModels 获取支持的视频模型列表: GET /v1/videos/models
func (h *VideoHandler) ListModels(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"object": "list",
		"data":   h.BuildVideoModelsList(),
	})
}

// Generations 提交视频生成任务: POST /v1/videos/generations
func (h *VideoHandler) Generations(c *gin.Context) {
	var req VideoGenerationRequest
	if err := c.BindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{
			"message": "Invalid JSON request: " + err.Error(),
			"type":    "invalid_request_error",
		}})
		return
	}

	providerName, badParam, valErr := validateAndNormalizeVideoRequest(&req)
	if valErr != nil {
		errObj := gin.H{
			"message": valErr.Error(),
			"type":    "invalid_request_error",
		}
		if badParam != "" {
			errObj["param"] = badParam
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": errObj})
		return
	}

	if req.NoMockFallback && !h.hasActiveCredentials(providerName) {
		c.JSON(http.StatusFailedDependency, gin.H{"error": gin.H{
			"message":  fmt.Sprintf("视频模型 %s 所属供应商 %s 暂无可用凭据或账号，已拒绝静默回退示例视频（请配置对应 Key/账号或由短剧画布自动降级为 Ken Burns 动效）", req.Model, providerName),
			"type":     "no_video_provider",
			"code":     "no_video_provider",
			"provider": providerName,
			"model":    req.Model,
		}})
		return
	}

	taskID := "vtask_" + uuid.New().String()[:12]
	task := h.createAndPersistVideoTask(taskID, providerName, req)

	// 异步执行生成
	go h.executeVideoTask(task)

	if h.auditLog != nil {
		proxyURL := ""
		if providerName == "meta_muse" {
			if muse := h.getMetaMuseProvider(); muse != nil {
				proxyURL = muse.PeekNextProxy()
			}
		} else if providerName == "gemini" {
			if gem := h.getGeminiProvider(); gem != nil {
				proxyURL = gem.PeekNextProxy()
			}
		}
		h.auditLog.Record(audit.Entry{
			Kind:         "request",
			Method:       "POST",
			Path:         "/v1/videos/generations",
			Model:        req.Model,
			AccountID:    taskID,
			AccountEmail: providerName,
			Proxy:        proxyURL,
			Status:       http.StatusAccepted,
			DurationMs:   10,
			AttemptCount: 1,
			Note:         fmt.Sprintf("提交视频生成任务: prompt=%q, model=%s", req.Prompt, req.Model),
		})
	}

	// 若客户端要求同步等待出片 (wait=true)
	if req.Wait {
		timeoutCtx, cancel := context.WithTimeout(c.Request.Context(), 300*time.Second)
		defer cancel()

		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-timeoutCtx.Done():
				c.JSON(http.StatusGatewayTimeout, gin.H{"error": gin.H{
					"message": "Video generation wait timed out (300s)",
					"task_id": taskID,
				}})
				return
			case <-ticker.C:
				curTask, ok := h.GetVideoTaskEnriched(taskID)
				if !ok || curTask == nil {
					continue
				}
				if curTask.Status == "SUCCEEDED" {
					c.JSON(http.StatusOK, curTask)
					return
				}
				if curTask.Status == "FAILED" {
					c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{
						"message": curTask.ErrorMsg,
						"task_id": taskID,
					}})
					return
				}
			}
		}
	}

	respPayload := gin.H{
		"task_id":      taskID,
		"id":           taskID,
		"model":        req.Model,
		"provider":     providerName,
		"aspect_ratio": req.AspectRatio,
		"resolution":   req.Resolution,
		"duration":     req.Duration,
		"status":       "PENDING",
		"local_url":    "/v1/videos/files/" + taskID,
		"source":       task.Source,
		"created_at":   task.CreatedAt.Unix(),
		"eta_seconds":  60,
	}
	if task.ProjectID != "" {
		respPayload["project_id"] = task.ProjectID
	}
	if task.ProjectTitle != "" {
		respPayload["project_title"] = task.ProjectTitle
	}
	if task.RoleName != "" {
		respPayload["role_name"] = task.RoleName
	}
	if task.ShotIndex > 0 {
		respPayload["shot_index"] = task.ShotIndex
	}
	if task.BatchID != "" {
		respPayload["batch_id"] = task.BatchID
	}
	if task.SeriesID != "" {
		respPayload["series_id"] = task.SeriesID
	}
	if task.EpisodeID != "" {
		respPayload["episode_id"] = task.EpisodeID
	}
	if task.ShotID != "" {
		respPayload["shot_id"] = task.ShotID
	}
	if task.MuseBindingID != "" {
		respPayload["muse_binding_id"] = task.MuseBindingID
	}
	if task.MuseSessionRole != "" {
		respPayload["muse_session_role"] = task.MuseSessionRole
	}
	if task.MuseWorkspaceDir != "" {
		respPayload["muse_workspace_dir"] = task.MuseWorkspaceDir
	}
	if len(task.DerivedFrom) > 0 {
		respPayload["derived_from"] = task.DerivedFrom
	}
	c.JSON(http.StatusAccepted, respPayload)
}

// GetTask 查询任务状态: GET /v1/videos/tasks/:id 与 GET /v1/videos/:id
func (h *VideoHandler) GetTask(c *gin.Context) {
	taskID := c.Param("id")
	task, exists := h.GetVideoTaskEnriched(taskID)
	if !exists || task == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{
			"message": fmt.Sprintf("Video task %s not found", taskID),
			"type":    "not_found_error",
		}})
		return
	}
	c.JSON(http.StatusOK, task)
}

// ListTasks 管理端列表: GET /admin/api/v1/multimodal/video-tasks
func (h *VideoHandler) ListTasks(c *gin.Context) {
	projectID := strings.TrimSpace(c.Query("project_id"))
	seriesID := strings.TrimSpace(c.Query("series_id"))
	episodeID := strings.TrimSpace(c.Query("episode_id"))
	shotID := strings.TrimSpace(c.Query("shot_id"))
	source := strings.TrimSpace(c.Query("source"))
	batchID := strings.TrimSpace(c.Query("batch_id"))

	h.mu.RLock()
	defer h.mu.RUnlock()

	out := make([]*VideoTask, 0, len(h.order))
	for i := len(h.order) - 1; i >= 0; i-- {
		id := h.order[i]
		if t, ok := h.tasks[id]; ok {
			if projectID != "" && t.ProjectID != projectID {
				continue
			}
			if seriesID != "" && t.SeriesID != seriesID {
				continue
			}
			if episodeID != "" && t.EpisodeID != episodeID {
				continue
			}
			if shotID != "" && t.ShotID != shotID {
				continue
			}
			if source != "" && source != "all" && t.Source != source {
				continue
			}
			if batchID != "" && t.BatchID != batchID {
				continue
			}
			out = append(out, t)
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"tasks": out,
		"total": len(out),
	})
}

// DeleteTask 管理端删除单条视频任务: DELETE /admin/api/v1/multimodal/video-tasks/:id
func (h *VideoHandler) DeleteTask(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing task id"})
		return
	}

	h.mu.Lock()
	_, existed := h.tasks[id]
	if existed {
		delete(h.tasks, id)
		filtered := make([]string, 0, len(h.order))
		for _, oid := range h.order {
			if oid != id {
				filtered = append(filtered, oid)
			}
		}
		h.order = filtered
	}
	h.mu.Unlock()

	if gormDB := db.GetDB(); gormDB != nil {
		_ = gormDB.Where("task_id = ?", id).Delete(&db.VideoTaskRecord{}).Error
	}
	h.deleteLocalVideoFiles(context.Background(), id)

	if !existed {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

// ClearTasks 管理端按状态批量清理视频任务: DELETE /admin/api/v1/multimodal/video-tasks?status=FAILED
func (h *VideoHandler) ClearTasks(c *gin.Context) {
	targetStatus := strings.ToUpper(strings.TrimSpace(c.Query("status")))
	if targetStatus == "" {
		targetStatus = "FAILED"
	}

	h.mu.Lock()
	removedIDs := make([]string, 0)
	keptOrder := make([]string, 0, len(h.order))
	for _, id := range h.order {
		t, ok := h.tasks[id]
		if ok && strings.EqualFold(t.Status, targetStatus) {
			delete(h.tasks, id)
			removedIDs = append(removedIDs, id)
		} else if ok {
			keptOrder = append(keptOrder, id)
		}
	}
	h.order = keptOrder
	h.mu.Unlock()

	if gormDB := db.GetDB(); gormDB != nil {
		_ = gormDB.Where("status = ?", targetStatus).Delete(&db.VideoTaskRecord{}).Error
	}
	for _, id := range removedIDs {
		h.deleteLocalVideoFiles(context.Background(), id)
	}

	c.JSON(http.StatusOK, gin.H{
		"status":        targetStatus,
		"deleted_count": len(removedIDs),
	})
}

// RescueTask 管理端抢救拉取 Muse 已出片但本地状态失败的视频产物: POST /admin/api/v1/multimodal/video-tasks/:id/rescue
func (h *VideoHandler) RescueTask(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing task id"})
		return
	}

	h.mu.RLock()
	task, exists := h.tasks[id]
	h.mu.RUnlock()
	if !exists || task == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
		return
	}

	if task.Provider != "meta_muse" && !strings.Contains(strings.ToLower(task.Model), "muse") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅 Meta Muse 渠道任务支持从官方会话抢救拉取"})
		return
	}

	muse := h.getMetaMuseProvider()
	if muse == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Meta Muse Provider 未初始化"})
		return
	}

	h.updateTaskStatus(id, "RUNNING", 25, "", "")

	initMeta := provider.MuseUpstreamMeta{
		VidID:             task.VidID,
		AccountEmail:      task.AccountEmail,
		UpstreamSessionID: task.UpstreamSessionID,
		UpstreamMsgID:     task.UpstreamMsgID,
		UpstreamSeq:       task.UpstreamSeq,
		UpstreamAssetPath: task.UpstreamAssetPath,
		UpstreamAssetURL:  task.UpstreamAssetURL,
		ExpectedBytes:     task.ExpectedBytes,
		UpstreamMeta:      task.UpstreamMeta,
	}

	go func(taskID string, meta provider.MuseUpstreamMeta, prompt string) {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()

		videoURL, updatedMeta, err := muse.RescueVideoTaskWithMeta(ctx, taskID, meta, prompt)
		if err != nil {
			// 若抢救校验发现旧元数据与当前任务不匹配并已将其置空，则同步清理本地脏元数据，防止后续重复误拉
			if (meta.UpstreamAssetPath != "" || meta.UpstreamMsgID != "" || meta.UpstreamSeq > 0) &&
				updatedMeta.UpstreamAssetPath == "" && updatedMeta.UpstreamMsgID == "" && updatedMeta.UpstreamSeq == 0 {
				h.clearMuseUpstreamAssetMeta(taskID, updatedMeta)
			} else {
				h.applyMuseUpstreamMeta(taskID, updatedMeta)
			}
			h.updateTaskStatus(taskID, "FAILED", 0, "", "抢救拉取失败: "+err.Error())
			return
		}
		h.applyMuseUpstreamMeta(taskID, updatedMeta)
		h.mu.Lock()
		if cur, ok := h.tasks[taskID]; ok && cur != nil {
			cur.LocalURL = videoURL
		}
		h.mu.Unlock()
		h.updateTaskStatus(taskID, "SUCCEEDED", 100, videoURL, "")
	}(task.TaskID, initMeta, task.Prompt)

	h.mu.RLock()
	snap := *task
	h.mu.RUnlock()

	c.JSON(http.StatusAccepted, gin.H{
		"task":    snap,
		"message": "已启动 Muse 产物抢救拉取，请稍候自动刷新",
	})
}

func (h *VideoHandler) executeVideoTask(task *VideoTask) {
	h.updateTaskStatus(task.TaskID, "RUNNING", 30, "", "")

	taskTimeout := 360 * time.Second
	if task.Provider == "meta_muse" {
		taskTimeout = 420 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), taskTimeout)
	defer cancel()

	// 将站内 /storage/... 相对路径透明解析为 data URI，保证任意远程供应商可消费首帧参考图/对白音频
	gormDB := db.GetDB()
	resolvedImageURL := ResolveMediaURLToDataURI(task.ImageURL, h.storageEngine, gormDB)
	resolvedAudioURL := ResolveMediaURLToDataURI(task.AudioURL, h.storageEngine, gormDB)

	submitOpts := provider.VideoSubmitOptions{
		AspectRatio: task.AspectRatio,
		Resolution:  task.Resolution,
		MuseRoute:   task.museRoute,
	}

	// 1. 尝试通过硅基流动 CogVideoX
	if task.Provider == "siliconflow" {
		if sf := h.getSiliconFlowProvider(); sf != nil {
			reqID, err := sf.SubmitVideoTaskWithOptions(ctx, task.Model, task.Prompt, resolvedImageURL, task.Duration, submitOpts)
			if err != nil {
				h.updateTaskStatus(task.TaskID, "FAILED", 0, "", fmt.Sprintf("SiliconFlow 上游调用失败: %v", err))
				return
			}
			if reqID != "" && !strings.HasPrefix(reqID, "mock-") {
				// 轮询真实结果
				ticker := time.NewTicker(3 * time.Second)
				defer ticker.Stop()
				curProgress := 35
				for {
					select {
					case <-ctx.Done():
						h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "Video generation timed out upstream")
						return
					case <-ticker.C:
						curProgress += 8
						if curProgress > 95 {
							curProgress = 95
						}
						st, vURL, _, qErr := sf.QueryVideoTask(ctx, reqID)
						if qErr != nil {
							h.updateTaskStatus(task.TaskID, "FAILED", 0, "", qErr.Error())
							return
						}
						if st == "SUCCEEDED" && vURL != "" {
							h.finalizeSucceededVideoTask(task.TaskID, vURL)
							return
						}
						if st == "FAILED" {
							h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "upstream generation failed")
							return
						}
						h.updateTaskStatus(task.TaskID, "RUNNING", curProgress, "", "")
					}
				}
			}
		}
	}

	// 2. 尝试通过 Meta Muse
	if task.Provider == "meta_muse" {
		if muse := h.getMetaMuseProvider(); muse != nil {
			reqID, err := muse.SubmitVideoTaskWithOptions(ctx, task.Model, task.Prompt, resolvedImageURL, resolvedAudioURL, task.Duration, submitOpts)
			if err != nil {
				// 真实账号调用失败：如实报告错误，绝不静默伪装成功回退静态视频！
				h.updateTaskStatus(task.TaskID, "FAILED", 0, "", fmt.Sprintf("Meta Muse 上游调用失败: %v", err))
				return
			}
			meta := muse.GetTaskFullMeta(reqID)
			h.applyMuseUpstreamMeta(task.TaskID, meta)
			if meta.VidID != "" || meta.AccountEmail != "" {
				if h.auditLog != nil {
					h.auditLog.Record(audit.Entry{
						Kind:         "event",
						Path:         "/v1/videos/generations",
						Model:        task.Model,
						AccountID:    task.TaskID,
						AccountEmail: meta.AccountEmail,
						Status:       http.StatusOK,
						DurationMs:   time.Since(task.CreatedAt).Milliseconds(),
						Note:         fmt.Sprintf("Muse 元数据绑定: vid_id=%s, account=%s, duration=%ds, prompt=%q", meta.VidID, meta.AccountEmail, task.Duration, task.Prompt),
					})
				}
			}
			if reqID != "" && !strings.HasPrefix(reqID, "mock-") {
				ticker := time.NewTicker(2 * time.Second)
				defer ticker.Stop()
				curProgress := 35
				for {
					select {
					case <-ctx.Done():
						h.applyMuseUpstreamMeta(task.TaskID, muse.GetTaskFullMeta(reqID))
						h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "Muse 视频生成超时 (上游生成耗时超出限制)")
						return
					case <-ticker.C:
						st, vURL, prog, qErr := muse.QueryVideoTask(ctx, reqID)
						h.applyMuseUpstreamMeta(task.TaskID, muse.GetTaskFullMeta(reqID))
						if qErr != nil {
							h.updateTaskStatus(task.TaskID, "FAILED", 0, "", qErr.Error())
							return
						}
						if prog > 0 {
							curProgress = prog
						}
						if st == "SUCCEEDED" && vURL != "" {
							h.finalizeSucceededVideoTask(task.TaskID, vURL)
							return
						}
						if st == "FAILED" {
							h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "Muse 视频生成失败")
							return
						}
						h.updateTaskStatus(task.TaskID, "RUNNING", curProgress, "", "")
					}
				}
			}
		}
	}

	// 3. 尝试通过 即梦 Jimeng（真实异步提交 + 轮询查询上游状态，绝不静态拼 URL 伪造成功）
	if task.Provider == "jimeng" {
		jm := h.getJimengProvider()
		if jm == nil {
			h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "即梦 Provider 未初始化")
			return
		}
		upstreamTID, err := jm.SubmitVideoTaskWithOptions(ctx, task.Prompt, resolvedImageURL, task.Duration, submitOpts)
		if err != nil {
			h.updateTaskStatus(task.TaskID, "FAILED", 0, "", fmt.Sprintf("即梦上游调用失败: %v", err))
			return
		}
		if upstreamTID == "" {
			h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "即梦上游未返回有效 task_id")
			return
		}
		pollInterval := h.jimengPollInterval()
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		curProgress := 35
		for {
			select {
			case <-ctx.Done():
				h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "即梦视频生成超时 (上游耗时超出限制)")
				return
			case <-ticker.C:
				st, vURL, prog, qErr := jm.QueryVideoTask(ctx, upstreamTID)
				if qErr != nil {
					h.updateTaskStatus(task.TaskID, "FAILED", 0, "", qErr.Error())
					return
				}
				if prog > 0 {
					curProgress = prog
				} else if curProgress < 95 {
					curProgress += 8
				}
				if st == "SUCCEEDED" && vURL != "" {
					if _, saveErr := h.fetchAndSaveRemoteVideo(ctx, task.TaskID, vURL); saveErr != nil {
						h.updateTaskStatus(task.TaskID, "FAILED", 0, "", fmt.Sprintf("即梦视频探测下载校验失败: %v", saveErr))
						return
					}
					h.finalizeSucceededVideoTask(task.TaskID, vURL)
					return
				}
				if st == "FAILED" {
					h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "即梦上游视频生成失败")
					return
				}
				h.updateTaskStatus(task.TaskID, "RUNNING", curProgress, "", "")
			}
		}
	}

	// 3.5 尝试通过 阿里云百炼 通义万相 Wanx 2.1
	if task.Provider == "dashscope" {
		if ds := h.getDashScopeProvider(); ds != nil && ds.Stats().Active > 0 {
			reqID, err := ds.SubmitVideoTaskWithOptions(ctx, task.Model, task.Prompt, resolvedImageURL, task.Duration, submitOpts)
			if err != nil {
				h.updateTaskStatus(task.TaskID, "FAILED", 0, "", fmt.Sprintf("通义万相上游调用失败: %v", err))
				return
			}
			if reqID != "" {
				ticker := time.NewTicker(3 * time.Second)
				defer ticker.Stop()
				curProgress := 35
				for {
					select {
					case <-ctx.Done():
						h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "通义万相视频生成超时 (上游耗时超出限制)")
						return
					case <-ticker.C:
						st, vURL, prog, qErr := ds.QueryVideoTask(ctx, reqID)
						if qErr != nil {
							h.updateTaskStatus(task.TaskID, "FAILED", 0, "", qErr.Error())
							return
						}
						if prog > 0 {
							curProgress = prog
						} else if curProgress < 95 {
							curProgress += 8
						}
						if st == "SUCCEEDED" && vURL != "" {
							h.finalizeSucceededVideoTask(task.TaskID, vURL)
							return
						}
						if st == "FAILED" {
							h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "通义万相视频生成失败")
							return
						}
						h.updateTaskStatus(task.TaskID, "RUNNING", curProgress, "", "")
					}
				}
			}
		}
	}

	// 3.6 尝试通过 Google Gemini / Labs Flow (Veo 2/3)
	if task.Provider == "gemini" {
		gem := h.getGeminiProvider()
		if gem == nil {
			h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "Google Gemini Provider 未初始化")
			return
		}
		res, err := gem.GenerateVideoWithOptions(ctx, task.TaskID, task.Model, task.Prompt, resolvedImageURL, task.Duration, submitOpts, func(progress int, note string) {
			if progress > 0 && progress < 100 {
				h.updateTaskStatus(task.TaskID, "RUNNING", progress, "", "")
			}
		})
		if err != nil {
			h.updateTaskStatus(task.TaskID, "FAILED", 0, "", fmt.Sprintf("Google Veo/Flow 上游调用失败: %v", err))
			return
		}
		if res.AccountEmail != "" {
			h.mu.Lock()
			if cur, ok := h.tasks[task.TaskID]; ok && cur != nil {
				cur.AccountEmail = res.AccountEmail
			}
			h.mu.Unlock()
			if gormDB != nil {
				_ = gormDB.Model(&db.VideoTaskRecord{}).Where("task_id = ? OR id = ?", task.TaskID, task.TaskID).Update("account_email", res.AccountEmail).Error
			}
		}
		finalURL := res.VideoURL
		if len(res.VideoBytes) > 0 {
			if _, sURL, saveErr := h.saveVideoBytesLocally(ctx, task.TaskID, res.VideoBytes); saveErr == nil {
				if sURL != "" {
					finalURL = sURL
				} else {
					finalURL = "/v1/videos/files/" + task.TaskID
				}
			}
		}
		if finalURL == "" {
			h.updateTaskStatus(task.TaskID, "FAILED", 0, "", "Google Veo/Flow 未返回有效视频地址或字节流")
			return
		}
		h.updateTaskStatus(task.TaskID, "SUCCEEDED", 100, finalURL, "")
		h.populateExistingLocalMetadata(task.TaskID)
		return
	}

	// 4. 演示 / Fallback 仿真出片（根据提示词 Prompt 进行多维智能语义匹配，彻底杜绝画不对题）
	time.Sleep(1 * time.Second)
	h.updateTaskStatus(task.TaskID, "RUNNING", 60, "", "")
	time.Sleep(2 * time.Second)
	h.updateTaskStatus(task.TaskID, "RUNNING", 88, "", "")
	time.Sleep(1 * time.Second)

	// 智能语义匹配：根据 Prompt 关键词选择真正切题的高清视频（仅限无账号未配置仿真演示模式）
	demoURL := matchSemanticDemoVideo(task.Prompt, task.Model)

	h.updateTaskStatus(task.TaskID, "SUCCEEDED", 100, demoURL, "")
	h.populateExistingLocalMetadata(task.TaskID)
}

// matchSemanticDemoVideo 根据 Prompt 关键词多维分析，精准匹配切题的高清视频资产，避免演示时画不对题
func matchSemanticDemoVideo(prompt, model string) string {
	lower := strings.ToLower(prompt)

	// 1. 秋天 / 落叶 / 森林 / 树木 / 自然风光 / 小径 / 阳光 / 漫步
	if strings.Contains(lower, "落叶") || strings.Contains(lower, "秋") || strings.Contains(lower, "树") ||
		strings.Contains(lower, "林") || strings.Contains(lower, "小径") || strings.Contains(lower, "path") ||
		strings.Contains(lower, "autumn") || strings.Contains(lower, "leaf") || strings.Contains(lower, "leaves") ||
		strings.Contains(lower, "forest") || strings.Contains(lower, "nature") || strings.Contains(lower, "阳光") {
		return "/samples/autumn_leaves.mp4"
	}

	// 2. 海洋 / 鱼群 / 潜水 / 水下 / 浪花 / 鲸鱼 / 珊瑚
	if strings.Contains(lower, "海") || strings.Contains(lower, "鱼") || strings.Contains(lower, "水下") ||
		strings.Contains(lower, "ocean") || strings.Contains(lower, "sea") || strings.Contains(lower, "fish") ||
		strings.Contains(lower, "coral") || strings.Contains(lower, "wave") {
		return "https://vjs.zencdn.net/v/oceans.mp4"
	}

	// 3. 花卉 / 微距 / 植物 / 绽放 / 花瓣 / 草原
	if strings.Contains(lower, "花") || strings.Contains(lower, "植物") || strings.Contains(lower, "草") ||
		strings.Contains(lower, "flower") || strings.Contains(lower, "plant") || strings.Contains(lower, "bloom") ||
		strings.Contains(lower, "rose") {
		return "https://interactive-examples.mdn.mozilla.net/media/cc0-videos/flower.mp4"
	}

	// 4. 科幻 / 赛博 / 电影 / 运镜 / 战斗 / 奇幻 / 动画 / 龙 / 雪山
	if strings.Contains(lower, "科幻") || strings.Contains(lower, "赛博") || strings.Contains(lower, "电影") ||
		strings.Contains(lower, "运镜") || strings.Contains(lower, "未来") || strings.Contains(lower, "sci-fi") ||
		strings.Contains(lower, "cyberpunk") || strings.Contains(lower, "movie") || strings.Contains(lower, "trailer") ||
		strings.Contains(lower, "dragon") || strings.Contains(lower, "snow") {
		return "https://media.w3.org/2010/05/sintel/trailer.mp4"
	}

	// 兜底按模型默认偏好
	if strings.Contains(model, "muse") {
		return "/samples/autumn_leaves.mp4"
	}
	return "https://interactive-examples.mdn.mozilla.net/media/cc0-videos/flower.mp4"
}

func (h *VideoHandler) applyMuseUpstreamMeta(taskID string, meta provider.MuseUpstreamMeta) {
	if meta.VidID == "" && meta.AccountEmail == "" && meta.UpstreamSessionID == "" &&
		meta.UpstreamMsgID == "" && meta.UpstreamSeq == 0 && meta.UpstreamAssetPath == "" &&
		meta.UpstreamAssetURL == "" && meta.ExpectedBytes == 0 && meta.UpstreamMeta == "" &&
		meta.MuseBindingID == "" && meta.MuseSessionRole == "" && meta.MuseWorkspaceDir == "" {
		return
	}

	updates := map[string]interface{}{}
	h.mu.Lock()
	if cur, ok := h.tasks[taskID]; ok && cur != nil {
		if meta.VidID != "" {
			cur.VidID = meta.VidID
			updates["vid_id"] = meta.VidID
		}
		if meta.AccountEmail != "" {
			cur.AccountEmail = meta.AccountEmail
			updates["account_email"] = meta.AccountEmail
		}
		if meta.UpstreamSessionID != "" {
			cur.UpstreamSessionID = meta.UpstreamSessionID
			updates["upstream_session_id"] = meta.UpstreamSessionID
		}
		if meta.UpstreamMsgID != "" {
			cur.UpstreamMsgID = meta.UpstreamMsgID
			updates["upstream_msg_id"] = meta.UpstreamMsgID
		}
		if meta.UpstreamSeq > 0 {
			cur.UpstreamSeq = meta.UpstreamSeq
			updates["upstream_seq"] = meta.UpstreamSeq
		}
		if meta.UpstreamAssetPath != "" {
			cur.UpstreamAssetPath = meta.UpstreamAssetPath
			updates["upstream_asset_path"] = meta.UpstreamAssetPath
		}
		if meta.UpstreamAssetURL != "" {
			cur.UpstreamAssetURL = meta.UpstreamAssetURL
			updates["upstream_asset_url"] = meta.UpstreamAssetURL
		}
		if meta.ExpectedBytes > 0 {
			cur.ExpectedBytes = meta.ExpectedBytes
			updates["expected_bytes"] = meta.ExpectedBytes
		}
		if meta.UpstreamMeta != "" {
			cur.UpstreamMeta = meta.UpstreamMeta
			updates["upstream_meta"] = meta.UpstreamMeta
		}
		if meta.MuseBindingID != "" {
			cur.MuseBindingID = meta.MuseBindingID
			updates["muse_binding_id"] = meta.MuseBindingID
		}
		if meta.MuseSessionRole != "" {
			cur.MuseSessionRole = meta.MuseSessionRole
			updates["muse_session_role"] = meta.MuseSessionRole
		}
		if meta.MuseWorkspaceDir != "" {
			cur.MuseWorkspaceDir = meta.MuseWorkspaceDir
			updates["muse_workspace_dir"] = meta.MuseWorkspaceDir
		}
	}
	h.mu.Unlock()

	if len(updates) > 0 {
		if gormDB := db.GetDB(); gormDB != nil {
			_ = gormDB.Model(&db.VideoTaskRecord{}).Where("task_id = ? OR id = ?", taskID, taskID).Updates(updates).Error
		}
	}
}

// clearMuseUpstreamAssetMeta 在校验发现已持久化的资产元数据被历史串台污染时清理脏资产字段，仅保留合法的 vid_id/account_email/session_id。
func (h *VideoHandler) clearMuseUpstreamAssetMeta(taskID string, clean provider.MuseUpstreamMeta) {
	updates := map[string]interface{}{
		"upstream_msg_id":     "",
		"upstream_seq":        int64(0),
		"upstream_asset_path": "",
		"upstream_asset_url":  "",
		"expected_bytes":      int64(0),
		"upstream_meta":       "",
	}
	h.mu.Lock()
	if cur, ok := h.tasks[taskID]; ok && cur != nil {
		if clean.VidID != "" {
			cur.VidID = clean.VidID
			updates["vid_id"] = clean.VidID
		}
		if clean.AccountEmail != "" {
			cur.AccountEmail = clean.AccountEmail
			updates["account_email"] = clean.AccountEmail
		}
		if clean.UpstreamSessionID != "" {
			cur.UpstreamSessionID = clean.UpstreamSessionID
			updates["upstream_session_id"] = clean.UpstreamSessionID
		}
		cur.UpstreamMsgID = ""
		cur.UpstreamSeq = 0
		cur.UpstreamAssetPath = ""
		cur.UpstreamAssetURL = ""
		cur.ExpectedBytes = 0
		cur.UpstreamMeta = ""
	}
	h.mu.Unlock()

	if gormDB := db.GetDB(); gormDB != nil {
		_ = gormDB.Model(&db.VideoTaskRecord{}).Where("task_id = ? OR id = ?", taskID, taskID).Updates(updates).Error
	}
}

func (h *VideoHandler) updateTaskStatus(taskID, status string, progress int, videoURL, errorMsg string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	task, ok := h.tasks[taskID]
	if !ok {
		return
	}

	task.Status = status
	task.Progress = progress
	if videoURL != "" {
		task.VideoURL = videoURL
		task.LocalURL = "/v1/videos/files/" + task.TaskID
	}
	if errorMsg != "" {
		task.ErrorMsg = errorMsg
	} else if status == "SUCCEEDED" {
		task.ErrorMsg = ""
	}
	if status == "SUCCEEDED" || status == "FAILED" {
		task.CompletedAt = time.Now()
	}

	// 同步写 DB
	gormDB := db.GetDB()
	if gormDB != nil {
		updates := map[string]interface{}{
			"status":   status,
			"progress": progress,
		}
		if videoURL != "" {
			updates["video_url"] = videoURL
		}
		if errorMsg != "" {
			updates["error_msg"] = errorMsg
		} else if status == "SUCCEEDED" {
			updates["error_msg"] = ""
		}
		if status == "SUCCEEDED" || status == "FAILED" {
			updates["completed_at"] = time.Now()
		}
		_ = gormDB.Model(&db.VideoTaskRecord{}).Where("task_id = ? OR id = ?", taskID, taskID).Updates(updates).Error
	}

	if (status == "SUCCEEDED" || status == "FAILED") && h.auditLog != nil {
		stCode := http.StatusOK
		if status == "FAILED" {
			stCode = http.StatusInternalServerError
		}
		acctEmail := task.AccountEmail
		if acctEmail == "" {
			acctEmail = task.Provider
		}
		h.auditLog.Record(audit.Entry{
			Kind:         "event",
			Path:         "/v1/videos/generations",
			Model:        task.Model,
			AccountID:    task.TaskID,
			AccountEmail: acctEmail,
			Status:       stCode,
			DurationMs:   time.Since(task.CreatedAt).Milliseconds(),
			Error:        errorMsg,
			Note:         fmt.Sprintf("视频元数据结果: status=%s, vid_id=%s, account=%s, provider=%s, duration=%ds, seq=%d, msg_id=%s, bytes=%d, asset=%q, url=%s, prompt=%q", status, task.VidID, task.AccountEmail, task.Provider, task.Duration, task.UpstreamSeq, task.UpstreamMsgID, task.ExpectedBytes, task.UpstreamAssetPath, task.VideoURL, task.Prompt),
		})
	}
}

func (h *VideoHandler) getSiliconFlowProvider() *provider.SiliconFlowProvider {
	if h.registry == nil {
		return nil
	}
	if p, ok := h.registry.Get("siliconflow"); ok {
		if casted, ok := p.(*provider.SiliconFlowProvider); ok {
			return casted
		}
	}
	return nil
}

func (h *VideoHandler) getMetaMuseProvider() *provider.MetaMuseProvider {
	if h.registry == nil {
		return nil
	}
	if p, ok := h.registry.Get("meta_muse"); ok {
		if casted, ok := p.(*provider.MetaMuseProvider); ok {
			return casted
		}
	}
	return nil
}

func (h *VideoHandler) getJimengProvider() *provider.JimengProvider {
	if h.registry == nil {
		return nil
	}
	if p, ok := h.registry.Get("jimeng"); ok {
		if casted, ok := p.(*provider.JimengProvider); ok {
			return casted
		}
	}
	return nil
}

func (h *VideoHandler) getDashScopeProvider() *provider.DashScopeProvider {
	if h.registry == nil {
		return nil
	}
	if p, ok := h.registry.Get("dashscope"); ok {
		if casted, ok := p.(*provider.DashScopeProvider); ok {
			return casted
		}
	}
	return nil
}

func (h *VideoHandler) getGeminiProvider() *provider.GeminiProvider {
	if h.registry == nil {
		return nil
	}
	if p, ok := h.registry.Get("gemini"); ok {
		if casted, ok := p.(*provider.GeminiProvider); ok {
			return casted
		}
	}
	return nil
}

func (h *VideoHandler) hasActiveCredentials(providerName string) bool {
	if h.registry == nil {
		return false
	}
	p, ok := h.registry.Get(providerName)
	if !ok || p == nil {
		return false
	}
	return p.Stats().Active > 0
}

func writeVideoCORSHeaders(c *gin.Context) {
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	c.Header("Cross-Origin-Resource-Policy", "cross-origin")
}

func serveVideoBytes(c *gin.Context, filename string, data []byte) {
	if filename == "" {
		filename = "video.mp4"
	}
	serveRangeMediaBytes(c, filename, "video/mp4", "public, max-age=604800", time.Time{}, data)
}

func (h *VideoHandler) serveLocalVideoID(c *gin.Context, id string) bool {
	if id == "" {
		return false
	}
	const cacheCtl = "public, max-age=604800"
	// 1. 优先命中 data/storage/videos/{id}.mp4（本地 L1 零拷贝流式输出，支持 Range/206）
	if serveLocalMediaFile(c, h.storageEngine, "videos/"+id+".mp4", cacheCtl) {
		return true
	}
	// 2. 优先检查传统磁盘目录 data/videos/{id}.mp4（必须在远端 Qiniu L2 回源之前命中！）
	directFile := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", id+".mp4"))
	if info, err := os.Stat(directFile); err == nil && !info.IsDir() && info.Size() > 0 {
		c.Header("Cache-Control", cacheCtl)
		c.Header("Cross-Origin-Resource-Policy", "cross-origin")
		c.File(directFile)
		return true
	}
	return false
}

// StreamVideoFile 本地流媒体中继与同源缓存服务: GET /v1/videos/files/:id 及 /storage/videos/:id
func (h *VideoHandler) StreamVideoFile(c *gin.Context) {
	writeVideoCORSHeaders(c)
	id := strings.TrimSuffix(strings.TrimSpace(c.Param("id")), ".mp4")
	if id == "" || strings.Contains(id, "..") || strings.ContainsAny(id, "/\\") {
		c.Status(http.StatusBadRequest)
		return
	}

	// 1. 严格优先使用本地磁盘 data/ 缓存（包含 data/storage/videos 与 data/videos）
	if h.serveLocalVideoID(c, id) {
		return
	}

	h.mu.RLock()
	task, exists := h.tasks[id]
	h.mu.RUnlock()

	if !exists {
		if gormDB := db.GetDB(); gormDB != nil {
			var rec db.VideoTaskRecord
			vidQuery := "VID-" + strings.ToUpper(strings.TrimPrefix(id, "muse_"))
			if err := gormDB.Where("task_id = ? OR id = ? OR vid_id = ? OR video_url LIKE ?", id, id, vidQuery, "%"+id+"%").First(&rec).Error; err == nil {
				targetURL := rec.VideoURL
				if targetURL == "" || strings.Contains(targetURL, "/v1/videos/files/"+id) {
					if rec.UpstreamAssetURL != "" {
						targetURL = rec.UpstreamAssetURL
					}
				}
				task = &VideoTask{
					TaskID:        rec.TaskID,
					VideoURL:      targetURL,
					LocalFilePath: rec.LocalFilePath,
					StorageURL:    rec.StorageURL,
					Status:        rec.Status,
				}
				exists = true
			}
		}
	}

	// 1.2 若任务记录了有效本地文件路径，直接本地输出
	if exists && task != nil && strings.TrimSpace(task.LocalFilePath) != "" {
		if info, statErr := os.Stat(strings.TrimSpace(task.LocalFilePath)); statErr == nil && !info.IsDir() && info.Size() > 0 {
			c.Header("Cache-Control", "public, max-age=604800")
			c.Header("Cross-Origin-Resource-Policy", "cross-origin")
			c.File(strings.TrimSpace(task.LocalFilePath))
			return
		}
	}

	// 1.5 若任务别名（如 vtask_*）指向本地 /v1/videos/files/<subID>，先于远程存储引擎直接命中本地磁盘缓存
	if exists && task != nil && strings.Contains(task.VideoURL, "/v1/videos/files/") {
		parts := strings.Split(task.VideoURL, "/v1/videos/files/")
		if len(parts) == 2 {
			subID := strings.TrimSuffix(parts[1], ".mp4")
			if subID != "" && subID != id && h.serveLocalVideoID(c, subID) {
				return
			}
		}
	}

	// 2. 其次走存储引擎 Read（内存存储或 L2 七牛云按需回填并写回 L1）
	if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
		if data, err := mse.Read(c.Request.Context(), "videos/"+id+".mp4"); err == nil && len(data) > 0 {
			serveVideoBytes(c, id+".mp4", data)
			return
		}
	}

	// 2.5 若任务关联了七牛云 storage_url，优先从七牛存储拉取/回填，避免无效外部地址
	if exists && task != nil && strings.TrimSpace(task.StorageURL) != "" {
		sURL := strings.TrimSpace(task.StorageURL)
		if strings.HasPrefix(sURL, "/storage/") {
			if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
				if data, err := mse.Read(c.Request.Context(), strings.TrimPrefix(sURL, "/storage/")); err == nil && len(data) > 0 {
					serveVideoBytes(c, id+".mp4", data)
					return
				}
			}
		} else if strings.HasPrefix(sURL, "http://") || strings.HasPrefix(sURL, "https://") {
			if te, ok := h.storageEngine.(*storage.TieredStorageEngine); ok && te != nil && te.GetQiniuClient() != nil {
				sURL = te.GetQiniuClient().SignURLIfMatching(sURL)
			}
			fetchCtx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
			req, reqErr := http.NewRequestWithContext(fetchCtx, http.MethodGet, sURL, nil)
			if reqErr == nil {
				if resp, respErr := (&http.Client{Timeout: 60 * time.Second}).Do(req); respErr == nil {
					data, readErr := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
					resp.Body.Close()
					if resp.StatusCode >= 200 && resp.StatusCode < 300 && readErr == nil && len(data) > 0 &&
						(resp.ContentLength <= 0 || int64(len(data)) == resp.ContentLength) &&
						ValidateMP4BytesIfBMFF(data) == nil {
						_, _, _ = h.saveVideoBytesLocally(context.Background(), id, data)
						cancel()
						serveVideoBytes(c, id+".mp4", data)
						return
					}
				}
			}
			cancel()
		}
	}

	// 3. 若任务存在且 VideoURL 指向内部任务或远程地址，拉取并透明缓存为同源字节流
	if exists && task != nil && task.VideoURL != "" {
		if strings.Contains(task.VideoURL, "/v1/videos/files/") {
			parts := strings.Split(task.VideoURL, "/v1/videos/files/")
			if len(parts) == 2 {
				subID := strings.TrimSuffix(parts[1], ".mp4")
				if h.serveLocalVideoID(c, subID) {
					return
				}
				if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
					if data, err := mse.Read(c.Request.Context(), "videos/"+subID+".mp4"); err == nil && len(data) > 0 {
						serveVideoBytes(c, subID+".mp4", data)
						return
					}
				}
			}
		}

		if strings.HasPrefix(task.VideoURL, "http://") || strings.HasPrefix(task.VideoURL, "https://") {
			fetchCtx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, task.VideoURL, nil)
			if err == nil {
				client := &http.Client{Timeout: 60 * time.Second}
				resp, respErr := client.Do(req)
				if respErr == nil {
					defer resp.Body.Close()
					if resp.StatusCode >= 200 && resp.StatusCode < 300 {
						data, readErr := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
						if readErr == nil && len(data) > 0 &&
							(resp.ContentLength <= 0 || int64(len(data)) == resp.ContentLength) &&
							ValidateMP4BytesIfBMFF(data) == nil {
							if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
								_, _, _ = mse.SaveInCategory(context.Background(), "videos", id, data, "video/mp4")
							}
							h.mu.Lock()
							if h.tasks[id] != nil {
								h.tasks[id].LocalURL = "/v1/videos/files/" + id
							}
							h.mu.Unlock()
							serveVideoBytes(c, id+".mp4", data)
							return
						}
					}
				}
			}
		}

		c.Redirect(http.StatusFound, task.VideoURL)
		return
	}

	c.JSON(http.StatusNotFound, gin.H{"error": "video not found", "id": id})
}

// RegisterImportedVideo 将通过 Chat 爬虫/外链抓取并本地缓存的视频片段写入系统视频库（兼供视频工坊与短剧工坊复用）。
func (h *VideoHandler) RegisterImportedVideo(taskID, title, sourceURL string) *VideoTask {
	cleanID := strings.TrimSpace(taskID)
	if cleanID == "" {
		cleanID = "crawl-vid-" + uuid.NewString()[:8]
	}
	now := time.Now().UTC()
	task := &VideoTask{
		TaskID:      cleanID,
		VidID:       cleanID,
		Provider:    "crawler",
		Model:       "crawled-ref",
		Prompt:      strings.TrimSpace(title),
		Duration:    5,
		Status:      "SUCCEEDED",
		Progress:    100,
		VideoURL:    strings.TrimSpace(sourceURL),
		LocalURL:    "/v1/videos/files/" + cleanID,
		CreatedAt:   now,
		CompletedAt: now,
	}

	h.mu.Lock()
	if _, exists := h.tasks[cleanID]; !exists {
		h.order = append(h.order, cleanID)
	}
	h.tasks[cleanID] = task
	h.mu.Unlock()

	if gormDB := db.GetDB(); gormDB != nil {
		completedAt := now
		rec := db.VideoTaskRecord{
			ID:          cleanID,
			TaskID:      cleanID,
			VidID:       cleanID,
			Provider:    task.Provider,
			Model:       task.Model,
			Prompt:      task.Prompt,
			Duration:    task.Duration,
			Status:      "SUCCEEDED",
			Progress:    100,
			VideoURL:    task.VideoURL,
			CreatedAt:   now,
			CompletedAt: &completedAt,
		}
		_ = gormDB.Save(&rec).Error
	}
	return task
}

// MuseConfirmedVideoParams 描述从 Muse Chat 交互调优定稿并回写系统视频库的参数。
type MuseConfirmedVideoParams struct {
	TaskID       string
	Prompt       string
	LocalURL     string
	AccountEmail string
	SessionID    string
	MessageID    string
	UpstreamSeq  int64
	AssetPath    string
	AssetURL     string
	ByteLen      int64
	ParentTaskID string
	RootTaskID   string
	Duration     int
	AspectRatio  string
	Resolution   string
	ImageURL     string
	AudioURL     string
	ProjectID    string
	ProjectTitle string
	RoleName     string
	ShotIndex    int
	Source            string
	BatchID           string
	DerivedFrom       []string
	SeriesID          string
	EpisodeID         string
	ShotID            string
	MuseBindingID     string
	MuseSessionRole   string
	MuseWorkspaceDir  string
}

// RegisterConfirmedMuseVideo 将在 Muse Chat 中交互调优并确认定稿的视频登记至系统视频任务库。
func (h *VideoHandler) RegisterConfirmedMuseVideo(taskID, prompt, localURL, accountID, sessionID, messageID, assetPath, assetURL string, byteLen int64) *VideoTask {
	return h.RegisterConfirmedMuseVideoWithProvenance(MuseConfirmedVideoParams{
		TaskID:       taskID,
		Prompt:       prompt,
		LocalURL:     localURL,
		AccountEmail: accountID,
		SessionID:    sessionID,
		MessageID:    messageID,
		AssetPath:    assetPath,
		AssetURL:     assetURL,
		ByteLen:      byteLen,
	})
}

// RegisterConfirmedMuseVideoWithProvenance 将在 Muse Chat 中交互微调定稿的视频保留原片不覆盖、建立溯源链并置顶入库。
func (h *VideoHandler) RegisterConfirmedMuseVideoWithProvenance(params MuseConfirmedVideoParams) *VideoTask {
	localURL := strings.TrimSpace(params.LocalURL)
	cleanID := strings.TrimSpace(params.TaskID)
	if cleanID == "" {
		if strings.HasPrefix(localURL, "/v1/videos/files/") {
			cleanID = strings.TrimSuffix(strings.TrimPrefix(localURL, "/v1/videos/files/"), ".mp4")
		}
		if cleanID == "" {
			cleanID = "muse_chat_" + uuid.NewString()[:8]
		}
	}
	if localURL == "" {
		localURL = "/v1/videos/files/" + cleanID
	}

	parentTaskID := strings.TrimSpace(params.ParentTaskID)
	rootTaskID := strings.TrimSpace(params.RootTaskID)
	revision := 1
	model := "muse-video"
	duration := params.Duration
	aspectRatio := strings.TrimSpace(params.AspectRatio)
	resolution := strings.TrimSpace(params.Resolution)
	imageURL := strings.TrimSpace(params.ImageURL)
	audioURL := strings.TrimSpace(params.AudioURL)
	accountEmail := strings.TrimSpace(params.AccountEmail)
	prompt := strings.TrimSpace(params.Prompt)
	sessionID := strings.TrimSpace(params.SessionID)
	projectID := strings.TrimSpace(params.ProjectID)
	projectTitle := strings.TrimSpace(params.ProjectTitle)
	roleName := strings.TrimSpace(params.RoleName)
	shotIndex := params.ShotIndex
	source := strings.TrimSpace(params.Source)
	batchID := strings.TrimSpace(params.BatchID)
	derivedFrom := db.NormalizeDerivedFrom(params.DerivedFrom)
	seriesID := strings.TrimSpace(params.SeriesID)
	episodeID := strings.TrimSpace(params.EpisodeID)
	shotID := strings.TrimSpace(params.ShotID)
	museBindingID := strings.TrimSpace(params.MuseBindingID)
	museSessionRole := strings.TrimSpace(params.MuseSessionRole)
	museWorkspaceDir := strings.TrimSpace(params.MuseWorkspaceDir)

	if parentTaskID != "" {
		var parentTask *VideoTask
		if pt, ok := h.GetVideoTaskInternal(parentTaskID); ok && pt != nil {
			parentTask = pt
		}
		if parentTask != nil {
			if parentTask.RootTaskID != "" {
				rootTaskID = parentTask.RootTaskID
			} else {
				rootTaskID = parentTask.TaskID
			}
			parentRev := parentTask.Revision
			if parentRev <= 0 {
				parentRev = 1
			}
			revision = parentRev + 1
			if strings.TrimSpace(parentTask.Model) != "" {
				model = parentTask.Model
			}
			if duration <= 0 && parentTask.Duration > 0 {
				duration = parentTask.Duration
			}
			if aspectRatio == "" {
				aspectRatio = parentTask.AspectRatio
			}
			if resolution == "" {
				resolution = parentTask.Resolution
			}
			if imageURL == "" {
				imageURL = parentTask.ImageURL
			}
			if audioURL == "" {
				audioURL = parentTask.AudioURL
			}
			if accountEmail == "" {
				accountEmail = parentTask.AccountEmail
			}
			if sessionID == "" {
				sessionID = parentTask.UpstreamSessionID
			}
			if prompt == "" {
				prompt = parentTask.Prompt
			}
			if projectID == "" {
				projectID = parentTask.ProjectID
			}
			if projectTitle == "" && projectID == parentTask.ProjectID {
				projectTitle = parentTask.ProjectTitle
			}
			if roleName == "" {
				roleName = parentTask.RoleName
			}
			if shotIndex == 0 {
				shotIndex = parentTask.ShotIndex
			}
			if source == "" {
				source = parentTask.Source
			}
			if batchID == "" {
				batchID = parentTask.BatchID
			}
			if len(derivedFrom) == 0 && len(parentTask.DerivedFrom) > 0 {
				derivedFrom = append([]string(nil), parentTask.DerivedFrom...)
			}
			if seriesID == "" {
				seriesID = parentTask.SeriesID
			}
			if episodeID == "" {
				episodeID = parentTask.EpisodeID
			}
			if shotID == "" {
				shotID = parentTask.ShotID
			}
			if museWorkspaceDir == "" {
				museWorkspaceDir = parentTask.MuseWorkspaceDir
			}
		} else {
			if rootTaskID == "" {
				rootTaskID = parentTaskID
			}
			revision = 2
		}
	}
	if source == "" {
		source = "video_studio"
	}
	if duration <= 0 {
		duration = 5
	}
	if rootTaskID == "" {
		rootTaskID = cleanID
	}

	// 确保不覆盖原任务或任何已有版本记录，生成独立新 TaskID 置顶入库
	gormDB := db.GetDB()
	if len(derivedFrom) == 0 && (imageURL != "" || audioURL != "") && gormDB != nil {
		derivedFrom = db.ResolveMediaDerivedFrom(gormDB, imageURL, audioURL)
	}
	if projectID != "" && projectTitle == "" && gormDB != nil {
		projectTitle = db.LookupProjectTitle(gormDB, projectID)
	}
	taskIDExists := func(candidate string) bool {
		if candidate == "" || candidate == parentTaskID {
			return true
		}
		h.mu.RLock()
		_, inMem := h.tasks[candidate]
		h.mu.RUnlock()
		if inMem {
			return true
		}
		if gormDB != nil {
			var cnt int64
			if err := gormDB.Model(&db.VideoTaskRecord{}).Where("task_id = ? OR id = ?", candidate, candidate).Count(&cnt).Error; err == nil && cnt > 0 {
				return true
			}
		}
		return false
	}
	if params.TaskID == "" && (parentTaskID != "" || taskIDExists(cleanID)) {
		if taskIDExists(cleanID) {
			cleanID = fmt.Sprintf("%s_v%d_%s", cleanID, revision, strings.ReplaceAll(uuid.NewString(), "-", "")[:4])
		}
	}

	now := time.Now().UTC()
	task := &VideoTask{
		TaskID:            cleanID,
		VidID:             cleanID,
		Provider:          "meta_muse",
		Model:             model,
		Prompt:            prompt,
		ImageURL:          imageURL,
		AudioURL:          audioURL,
		Duration:          duration,
		AspectRatio:       aspectRatio,
		Resolution:        resolution,
		Status:            "SUCCEEDED",
		Progress:          100,
		VideoURL:          localURL,
		LocalURL:          localURL,
		AccountEmail:      accountEmail,
		UpstreamSessionID: sessionID,
		UpstreamMsgID:     strings.TrimSpace(params.MessageID),
		UpstreamSeq:       params.UpstreamSeq,
		UpstreamAssetPath: strings.TrimSpace(params.AssetPath),
		UpstreamAssetURL:  strings.TrimSpace(params.AssetURL),
		ExpectedBytes:     params.ByteLen,
		ParentTaskID:      parentTaskID,
		RootTaskID:        rootTaskID,
		Revision:          revision,
		ProjectID:         projectID,
		ProjectTitle:      projectTitle,
		RoleName:          roleName,
		ShotIndex:         shotIndex,
		Source:            source,
		BatchID:           batchID,
		DerivedFrom:       derivedFrom,
		SeriesID:          seriesID,
		EpisodeID:         episodeID,
		ShotID:            shotID,
		MuseBindingID:     museBindingID,
		MuseSessionRole:   museSessionRole,
		MuseWorkspaceDir:  museWorkspaceDir,
		CreatedAt:         now,
		CompletedAt:       now,
	}

	h.mu.Lock()
	if _, exists := h.tasks[cleanID]; !exists {
		h.order = append(h.order, cleanID)
	}
	h.tasks[cleanID] = task
	h.mu.Unlock()

	if gormDB != nil {
		completedAt := now
		rec := db.VideoTaskRecord{
			ID:                cleanID,
			TaskID:            cleanID,
			VidID:             cleanID,
			Provider:          task.Provider,
			Model:             task.Model,
			Prompt:            task.Prompt,
			ImageURL:          task.ImageURL,
			AudioURL:          task.AudioURL,
			Duration:          task.Duration,
			AspectRatio:       task.AspectRatio,
			Resolution:        task.Resolution,
			Status:            "SUCCEEDED",
			Progress:          100,
			VideoURL:          task.VideoURL,
			AccountEmail:      task.AccountEmail,
			UpstreamSessionID: task.UpstreamSessionID,
			UpstreamMsgID:     task.UpstreamMsgID,
			UpstreamSeq:       task.UpstreamSeq,
			UpstreamAssetPath: task.UpstreamAssetPath,
			UpstreamAssetURL:  task.UpstreamAssetURL,
			ExpectedBytes:     task.ExpectedBytes,
			ParentTaskID:      task.ParentTaskID,
			RootTaskID:        task.RootTaskID,
			Revision:          task.Revision,
			ProjectID:         task.ProjectID,
			ProjectTitle:      task.ProjectTitle,
			RoleName:          task.RoleName,
			ShotIndex:         task.ShotIndex,
			Source:            task.Source,
			BatchID:           task.BatchID,
			DerivedFrom:       task.DerivedFrom,
			SeriesID:          task.SeriesID,
			EpisodeID:         task.EpisodeID,
			ShotID:            task.ShotID,
			MuseBindingID:     task.MuseBindingID,
			MuseSessionRole:   task.MuseSessionRole,
			MuseWorkspaceDir:  task.MuseWorkspaceDir,
			CreatedAt:         now,
			CompletedAt:       &completedAt,
		}
		_ = gormDB.Save(&rec).Error
	}
	h.populateExistingLocalMetadata(cleanID)
	return task
}

// VideoTaskFilter 描述按隔离作用域过滤视频任务列表的查询条件。
type VideoTaskFilter struct {
	Query     string
	ProjectID string
	SeriesID  string
	EpisodeID string
	ShotID    string
	BatchID   string
	Limit     int
}

// ListTasksFiltered 线程安全地按时间倒序与作用域条件过滤视频任务列表。
func (h *VideoHandler) ListTasksFiltered(f VideoTaskFilter) []*VideoTask {
	limit := f.Limit
	if limit <= 0 {
		limit = 30
	}
	q := strings.ToLower(strings.TrimSpace(f.Query))
	pid := strings.TrimSpace(f.ProjectID)
	sid := strings.TrimSpace(f.SeriesID)
	eid := strings.TrimSpace(f.EpisodeID)
	shid := strings.TrimSpace(f.ShotID)
	bid := strings.TrimSpace(f.BatchID)

	h.mu.RLock()
	defer h.mu.RUnlock()

	out := make([]*VideoTask, 0, limit)
	for i := len(h.order) - 1; i >= 0; i-- {
		t, ok := h.tasks[h.order[i]]
		if !ok || t == nil {
			continue
		}
		if pid != "" && t.ProjectID != pid {
			continue
		}
		if sid != "" && t.SeriesID != sid {
			continue
		}
		if eid != "" && t.EpisodeID != eid {
			continue
		}
		if shid != "" && t.ShotID != shid {
			continue
		}
		if bid != "" && t.BatchID != bid {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(t.Prompt+" "+t.Model+" "+t.Provider+" "+t.SeriesID+" "+t.ShotID+" "+t.BatchID), q) {
			continue
		}
		out = append(out, t)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// ListTasksSnapshot 线程安全地按时间倒序返回系统中的视频任务/缓存视频列表。
func (h *VideoHandler) ListTasksSnapshot(query string, limit int) []*VideoTask {
	return h.ListTasksFiltered(VideoTaskFilter{Query: query, Limit: limit})
}

// ErrNoVideoProvider 表示当前无可用视频算力凭据，需由调用方诚实降级。
var ErrNoVideoProvider = fmt.Errorf("no_video_provider")

func resolveVideoProviderName(model string) string {
	lowerModel := strings.ToLower(model)
	switch {
	case strings.Contains(lowerModel, "veo") || strings.Contains(lowerModel, "gemini") || strings.Contains(lowerModel, "flow"):
		return "gemini"
	case strings.Contains(lowerModel, "muse") || strings.Contains(lowerModel, "meta"):
		return "meta_muse"
	case strings.Contains(lowerModel, "jimeng") || strings.Contains(lowerModel, "dreamina"):
		return "jimeng"
	case strings.Contains(lowerModel, "wan") || strings.Contains(lowerModel, "dashscope"):
		return "dashscope"
	default:
		return "siliconflow"
	}
}

func (h *VideoHandler) createAndPersistVideoTask(taskID, providerName string, req VideoGenerationRequest) *VideoTask {
	lineage := resolveVideoLineage(req, providerName, taskID)
	var museRoute *provider.MuseRouteOptions
	if providerName == "meta_muse" {
		museRoute = buildMuseRouteFromLineage(lineage, taskID)
	}
	task := &VideoTask{
		TaskID:           taskID,
		Provider:         providerName,
		Model:            req.Model,
		Prompt:           req.Prompt,
		ImageURL:         req.ImageURL,
		AudioURL:         req.AudioURL,
		Duration:         req.Duration,
		AspectRatio:      req.AspectRatio,
		Resolution:       req.Resolution,
		Status:           "PENDING",
		Progress:         10,
		ParentTaskID:     lineage.ParentTaskID,
		RootTaskID:       lineage.RootTaskID,
		ProjectID:        lineage.ProjectID,
		ProjectTitle:     lineage.ProjectTitle,
		RoleName:         lineage.RoleName,
		ShotIndex:        lineage.ShotIndex,
		Source:           lineage.Source,
		BatchID:          lineage.BatchID,
		DerivedFrom:      lineage.DerivedFrom,
		SeriesID:         lineage.SeriesID,
		EpisodeID:        lineage.EpisodeID,
		ShotID:           lineage.ShotID,
		MuseBindingID:    lineage.MuseBindingID,
		MuseSessionRole:  lineage.MuseSessionRole,
		MuseWorkspaceDir: lineage.MuseWorkspaceDir,
		CreatedAt:        time.Now(),
		museRoute:        museRoute,
	}

	h.mu.Lock()
	if len(h.order) >= 1000 {
		oldest := h.order[0]
		h.order = h.order[1:]
		delete(h.tasks, oldest)
	}
	h.tasks[taskID] = task
	h.order = append(h.order, taskID)
	h.mu.Unlock()

	if gormDB := db.GetDB(); gormDB != nil {
		_ = gormDB.Create(&db.VideoTaskRecord{
			ID:               taskID,
			TaskID:           taskID,
			Provider:         providerName,
			Model:            req.Model,
			Prompt:           req.Prompt,
			ImageURL:         req.ImageURL,
			AudioURL:         req.AudioURL,
			Duration:         req.Duration,
			AspectRatio:      req.AspectRatio,
			Resolution:       req.Resolution,
			Status:           "PENDING",
			Progress:         10,
			ParentTaskID:     lineage.ParentTaskID,
			RootTaskID:       lineage.RootTaskID,
			ProjectID:        lineage.ProjectID,
			ProjectTitle:     lineage.ProjectTitle,
			RoleName:         lineage.RoleName,
			ShotIndex:        lineage.ShotIndex,
			Source:           lineage.Source,
			BatchID:          lineage.BatchID,
			DerivedFrom:      lineage.DerivedFrom,
			SeriesID:         lineage.SeriesID,
			EpisodeID:        lineage.EpisodeID,
			ShotID:           lineage.ShotID,
			MuseBindingID:    lineage.MuseBindingID,
			MuseSessionRole:  lineage.MuseSessionRole,
			MuseWorkspaceDir: lineage.MuseWorkspaceDir,
			CreatedAt:        task.CreatedAt,
		}).Error
	}
	return task
}

// SubmitVideoTaskInternal 供短剧 DAG 引擎及 MCP 工具直接提交异步视频生成任务。
func (h *VideoHandler) SubmitVideoTaskInternal(req VideoGenerationRequest) (*VideoTask, error) {
	providerName, _, valErr := validateAndNormalizeVideoRequest(&req)
	if valErr != nil {
		return nil, valErr
	}
	if req.NoMockFallback && !h.hasActiveCredentials(providerName) {
		return nil, ErrNoVideoProvider
	}

	taskID := "vtask_" + uuid.New().String()[:12]
	task := h.createAndPersistVideoTask(taskID, providerName, req)

	go h.executeVideoTask(task)
	snap := *task
	return &snap, nil
}

func videoTaskFromRecord(r db.VideoTaskRecord) *VideoTask {
	task := &VideoTask{
		TaskID:            r.TaskID,
		VidID:             r.VidID,
		AccountEmail:      r.AccountEmail,
		Provider:          r.Provider,
		Model:             r.Model,
		Prompt:            r.Prompt,
		ImageURL:          r.ImageURL,
		AudioURL:          r.AudioURL,
		Duration:          r.Duration,
		AspectRatio:       r.AspectRatio,
		Resolution:        r.Resolution,
		Status:            r.Status,
		Progress:          r.Progress,
		VideoURL:          r.VideoURL,
		LocalFilePath:     r.LocalFilePath,
		StorageURL:        r.StorageURL,
		FileSize:          r.FileSize,
		Width:             r.Width,
		Height:            r.Height,
		DurationSec:       r.DurationSec,
		CoverPath:         r.CoverPath,
		ErrorMsg:          r.ErrorMsg,
		UpstreamSessionID: r.UpstreamSessionID,
		UpstreamMsgID:     r.UpstreamMsgID,
		UpstreamSeq:       r.UpstreamSeq,
		UpstreamAssetPath: r.UpstreamAssetPath,
		UpstreamAssetURL:  r.UpstreamAssetURL,
		ExpectedBytes:     r.ExpectedBytes,
		UpstreamMeta:      r.UpstreamMeta,
		ParentTaskID:      r.ParentTaskID,
		RootTaskID:        r.RootTaskID,
		Revision:          r.Revision,
		ProjectID:         r.ProjectID,
		ProjectTitle:      r.ProjectTitle,
		RoleName:          r.RoleName,
		ShotIndex:         r.ShotIndex,
		Source:            r.Source,
		BatchID:           r.BatchID,
		DerivedFrom:       append([]string(nil), r.DerivedFrom...),
		SeriesID:          r.SeriesID,
		EpisodeID:         r.EpisodeID,
		ShotID:            r.ShotID,
		MuseBindingID:     r.MuseBindingID,
		MuseSessionRole:   r.MuseSessionRole,
		MuseWorkspaceDir:  r.MuseWorkspaceDir,
		CreatedAt:         r.CreatedAt,
	}
	if r.CompletedAt != nil {
		task.CompletedAt = *r.CompletedAt
	}
	if r.Status == "SUCCEEDED" && r.VideoURL != "" {
		task.LocalURL = "/v1/videos/files/" + r.TaskID
	}
	return task
}

// LookupMuseVideoHints 返回视频工坊内存态任务线索列表，供 Muse Chat 三级缓存解析使用。
func (h *VideoHandler) LookupMuseVideoHints() []provider.MuseVideoTaskHint {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]provider.MuseVideoTaskHint, 0, len(h.order))
	for i := len(h.order) - 1; i >= 0; i-- {
		t, ok := h.tasks[h.order[i]]
		if !ok || t == nil {
			continue
		}
		out = append(out, provider.MuseVideoTaskHint{
			TaskID:            t.TaskID,
			VidID:             t.VidID,
			AccountEmail:      t.AccountEmail,
			VideoURL:          t.VideoURL,
			LocalURL:          t.LocalURL,
			LocalFilePath:     t.LocalFilePath,
			StorageURL:        t.StorageURL,
			UpstreamSessionID: t.UpstreamSessionID,
			UpstreamMsgID:     t.UpstreamMsgID,
			UpstreamSeq:       t.UpstreamSeq,
			UpstreamAssetPath: t.UpstreamAssetPath,
			UpstreamAssetURL:  t.UpstreamAssetURL,
			Status:            t.Status,
		})
	}
	return out
}

// GetVideoLineageTasks 返回与指定任务处于同一祖先/派生溯源链（root_task_id / parent_task_id）的所有任务快照。
func (h *VideoHandler) GetVideoLineageTasks(taskID string) []*VideoTask {
	if h == nil || strings.TrimSpace(taskID) == "" {
		return nil
	}
	anchor, ok := h.GetVideoTaskInternal(strings.TrimSpace(taskID))
	if !ok || anchor == nil {
		return nil
	}
	rootID := strings.TrimSpace(anchor.RootTaskID)
	if rootID == "" {
		rootID = anchor.TaskID
	}

	seen := make(map[string]bool)
	var out []*VideoTask
	addTask := func(t *VideoTask) {
		if t == nil || t.TaskID == "" || seen[t.TaskID] {
			return
		}
		seen[t.TaskID] = true
		cp := *t
		out = append(out, &cp)
	}
	addTask(anchor)

	h.mu.RLock()
	for _, t := range h.tasks {
		if t == nil {
			continue
		}
		if t.TaskID == rootID || t.RootTaskID == rootID || t.ParentTaskID == anchor.TaskID || t.TaskID == anchor.ParentTaskID {
			addTask(t)
		}
	}
	h.mu.RUnlock()

	if gormDB := db.GetDB(); gormDB != nil {
		var records []db.VideoTaskRecord
		if err := gormDB.Where("task_id = ? OR root_task_id = ? OR parent_task_id = ?", rootID, rootID, anchor.TaskID).Find(&records).Error; err == nil {
			for _, r := range records {
				addTask(videoTaskFromRecord(r))
			}
		}
	}
	return out
}

// GetVideoTaskInternal 供短剧 DAG 引擎查询视频任务最新状态（内存优先，兜底查库）。
func (h *VideoHandler) GetVideoTaskInternal(taskID string) (*VideoTask, bool) {
	h.mu.RLock()
	if t, ok := h.tasks[taskID]; ok && t != nil {
		snap := *t
		h.mu.RUnlock()
		return &snap, true
	}
	h.mu.RUnlock()

	if gormDB := db.GetDB(); gormDB != nil {
		var rec db.VideoTaskRecord
		if err := gormDB.First(&rec, "task_id = ? OR id = ?", taskID, taskID).Error; err == nil {
			task := videoTaskFromRecord(rec)
			h.mu.Lock()
			h.tasks[taskID] = task
			h.mu.Unlock()
			snap := *task
			return &snap, true
		}
	}
	return nil, false
}

// GetVideoTaskEnriched 查询任务快照并附带最新本地文件存在性、绝对路径、封面路径与 MP4 元数据。
func (h *VideoHandler) GetVideoTaskEnriched(taskID string) (*VideoTask, bool) {
	task, ok := h.GetVideoTaskInternal(taskID)
	if !ok || task == nil {
		return nil, false
	}
	h.refreshTaskLocalMetadata(task)
	return task, true
}

func (h *VideoHandler) deleteLocalVideoFiles(ctx context.Context, id string) {
	cleanID := strings.TrimSuffix(strings.TrimSpace(id), ".mp4")
	if cleanID == "" || strings.Contains(cleanID, "..") || strings.ContainsAny(cleanID, "/\\") {
		return
	}
	_ = os.Remove(config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", cleanID+".mp4")))
	if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
		_ = mse.Delete(ctx, "videos/"+cleanID+".mp4")
	}
}

func (h *VideoHandler) findExistingLocalVideoPath(id string, videoURL string) (absPath string, storageURL string, ok bool) {
	candidates := []string{id}
	if strings.Contains(videoURL, "/v1/videos/files/") {
		parts := strings.Split(videoURL, "/v1/videos/files/")
		if len(parts) == 2 {
			subID := strings.TrimSuffix(strings.TrimSpace(parts[1]), ".mp4")
			if subID != "" && subID != id {
				candidates = append(candidates, subID)
			}
		}
	}
	for _, cid := range candidates {
		if cid == "" || strings.Contains(cid, "..") || strings.ContainsAny(cid, "/\\") {
			continue
		}
		if lpr, okLPR := h.storageEngine.(storage.LocalPathResolver); okLPR && lpr != nil {
			if fp, exists := lpr.LocalFilePath("videos/" + cid + ".mp4"); exists {
				if abs, err := filepath.Abs(fp); err == nil {
					return filepath.Clean(abs), "/storage/videos/" + cid + ".mp4", true
				}
			}
		}
		directFile := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", cid+".mp4"))
		if info, err := os.Stat(directFile); err == nil && !info.IsDir() && info.Size() > 0 {
			if abs, err := filepath.Abs(directFile); err == nil {
				return filepath.Clean(abs), "", true
			}
		}
	}
	return "", "", false
}

func (h *VideoHandler) resolveTaskCoverPath(task *VideoTask) string {
	if task == nil {
		return ""
	}
	// 1. 优先检查任务同级封面图 (<task_id>.jpg/.png/.webp)
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp"} {
		cand := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", task.TaskID+ext))
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Size() > 0 {
			if abs, err := filepath.Abs(cand); err == nil {
				return filepath.Clean(abs)
			}
		}
	}
	// 2. 图生视频任务若引用了站内 /storage/images/... 资源，解析其真实本地文件路径作为封面
	if relPath, ok := extractLocalStorageRelPath(task.ImageURL); ok {
		if lpr, okLPR := h.storageEngine.(storage.LocalPathResolver); okLPR && lpr != nil {
			if fp, exists := lpr.LocalFilePath(relPath); exists {
				if abs, err := filepath.Abs(fp); err == nil {
					return filepath.Clean(abs)
				}
			}
		}
	}
	return ""
}

func (h *VideoHandler) persistLocalArtifactToTask(taskID string, art *LocalVideoArtifact) {
	if art == nil {
		return
	}
	updates := map[string]interface{}{
		"local_file_path": art.LocalFilePath,
		"storage_url":     art.StorageURL,
		"file_size":       art.FileSize,
		"width":           art.Width,
		"height":          art.Height,
		"duration_sec":    art.DurationSec,
		"cover_path":      art.CoverPath,
	}
	if art.Resolution != "" {
		updates["resolution"] = art.Resolution
	}
	h.mu.Lock()
	if cur, ok := h.tasks[taskID]; ok && cur != nil {
		cur.LocalFilePath = art.LocalFilePath
		cur.LocalExists = art.LocalExists
		if art.LocalURL != "" {
			cur.LocalURL = art.LocalURL
		}
		if art.StorageURL != "" {
			cur.StorageURL = art.StorageURL
		}
		cur.FileSize = art.FileSize
		if art.Width > 0 {
			cur.Width = art.Width
		}
		if art.Height > 0 {
			cur.Height = art.Height
		}
		if art.Resolution != "" {
			cur.Resolution = art.Resolution
		}
		if art.DurationSec > 0 {
			cur.DurationSec = art.DurationSec
		}
		if art.CoverPath != "" {
			cur.CoverPath = art.CoverPath
		}
	}
	h.mu.Unlock()

	if gormDB := db.GetDB(); gormDB != nil {
		_ = gormDB.Model(&db.VideoTaskRecord{}).Where("task_id = ? OR id = ?", taskID, taskID).Updates(updates).Error
	}
}

func (h *VideoHandler) refreshTaskLocalMetadata(task *VideoTask) {
	if task == nil {
		return
	}
	if task.CoverPath == "" {
		task.CoverPath = h.resolveTaskCoverPath(task)
	}
	if absPath, sURL, ok := h.findExistingLocalVideoPath(task.TaskID, task.VideoURL); ok {
		task.LocalFilePath = absPath
		task.LocalExists = true
		if sURL != "" && task.StorageURL == "" {
			task.StorageURL = sURL
		}
		if task.LocalURL == "" {
			task.LocalURL = "/v1/videos/files/" + task.TaskID
		}
		if meta, err := InspectMP4File(absPath); err == nil {
			if meta.FileSize > 0 {
				task.FileSize = meta.FileSize
			}
			if meta.Width > 0 {
				task.Width = meta.Width
			}
			if meta.Height > 0 {
				task.Height = meta.Height
			}
			if meta.Resolution != "" {
				task.Resolution = meta.Resolution
			}
			if meta.DurationSec > 0 {
				task.DurationSec = meta.DurationSec
			}
		}
		return
	}
	if task.LocalFilePath != "" {
		if info, err := os.Stat(task.LocalFilePath); err == nil && !info.IsDir() && info.Size() > 0 {
			task.LocalExists = true
			if task.FileSize <= 0 {
				task.FileSize = info.Size()
			}
			return
		}
	}
	task.LocalExists = false
	task.LocalFilePath = ""
}

func (h *VideoHandler) finalizeSucceededVideoTask(taskID, vURL string) {
	h.updateTaskStatus(taskID, "RUNNING", 98, vURL, "")
	h.populateExistingLocalMetadata(taskID)
	if latestTask, ok := h.GetVideoTaskInternal(taskID); ok && latestTask != nil {
		if latestTask.ExpectedBytes > 0 && latestTask.FileSize > 0 && latestTask.FileSize < latestTask.ExpectedBytes {
			h.updateTaskStatus(taskID, "FAILED", 0, "", fmt.Sprintf("视频文件不完整 (%d < expected %d bytes)", latestTask.FileSize, latestTask.ExpectedBytes))
			return
		}
		if latestTask.LocalFilePath != "" {
			if mp4Err := ValidateMP4FileIfBMFF(latestTask.LocalFilePath); mp4Err != nil {
				h.updateTaskStatus(taskID, "FAILED", 0, "", fmt.Sprintf("视频 MP4 完整性校验失败: %v", mp4Err))
				return
			}
		}
	}
	h.updateTaskStatus(taskID, "SUCCEEDED", 100, vURL, "")
	if latestTask, ok := h.GetVideoTaskInternal(taskID); ok && latestTask != nil &&
		latestTask.Provider == "meta_muse" &&
		latestTask.MuseSessionRole != "legacy" &&
		latestTask.Source != "drama_canvas" &&
		(latestTask.MuseWorkspaceDir != "" || latestTask.MuseBindingID != "") {
		if muse := h.getMetaMuseProvider(); muse != nil {
			bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_, _ = muse.ConfirmMuseWorkspaceFinal(bgCtx, latestTask.AccountEmail, provider.MuseConfirmBindingRequest{
				BindingID:       latestTask.MuseBindingID,
				SeriesID:        latestTask.SeriesID,
				ProjectID:       latestTask.ProjectID,
				EpisodeID:       latestTask.EpisodeID,
				ShotID:          latestTask.ShotID,
				BatchID:         latestTask.BatchID,
				RootTaskID:      firstNonEmptyString(latestTask.RootTaskID, latestTask.TaskID),
				ConfirmedTaskID: latestTask.TaskID,
				SourceVideoPath: latestTask.UpstreamAssetPath,
				DurationSec:     int(latestTask.DurationSec),
				Note:            latestTask.Prompt,
				WriteBackFinal:  true,
				ArchiveSideChat: false,
			})
		}
	}
}

func (h *VideoHandler) populateExistingLocalMetadata(taskID string) {
	task, ok := h.GetVideoTaskInternal(taskID)
	if !ok || task == nil {
		return
	}
	if strings.HasPrefix(task.VideoURL, "/samples/") {
		_, _ = h.EnsureVideoLocal(context.Background(), taskID)
		return
	}
	h.refreshTaskLocalMetadata(task)
	if task.LocalExists {
		h.persistLocalArtifactToTask(taskID, &LocalVideoArtifact{
			TaskID:        task.TaskID,
			LocalFilePath: task.LocalFilePath,
			LocalExists:   true,
			LocalURL:      task.LocalURL,
			StorageURL:    task.StorageURL,
			MimeType:      "video/mp4",
			FileSize:      task.FileSize,
			Width:         task.Width,
			Height:        task.Height,
			Resolution:    task.Resolution,
			AspectRatio:   task.AspectRatio,
			DurationSec:   task.DurationSec,
			CoverPath:     task.CoverPath,
		})
	}
}

func (h *VideoHandler) jimengPollInterval() time.Duration {
	if h.pollIntervalOverride > 0 {
		return h.pollIntervalOverride
	}
	return 3 * time.Second
}

func (h *VideoHandler) fetchAndSaveRemoteVideo(ctx context.Context, id, remoteURL string) (string, error) {
	trimmed := strings.TrimSpace(remoteURL)
	if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		return "", fmt.Errorf("invalid remote video url: %s", remoteURL)
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, trimmed, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 90 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", fmt.Errorf("empty video response")
	}
	if resp.ContentLength > 0 && int64(len(data)) != resp.ContentLength {
		return "", fmt.Errorf("incomplete video download: got %d of %d bytes", len(data), resp.ContentLength)
	}
	if mp4Err := ValidateMP4BytesIfBMFF(data); mp4Err != nil {
		return "", fmt.Errorf("truncated or corrupt MP4 response: %w", mp4Err)
	}
	absPath, _, saveErr := h.saveVideoBytesLocally(ctx, id, data)
	return absPath, saveErr
}

func (h *VideoHandler) saveVideoBytesLocally(ctx context.Context, id string, data []byte) (absPath string, storageURL string, err error) {
	if len(data) == 0 {
		return "", "", fmt.Errorf("empty video bytes")
	}
	if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
		if savedURL, relPath, saveErr := mse.SaveInCategory(ctx, "videos", id, data, "video/mp4"); saveErr == nil {
			storageURL = savedURL
			if lpr, okLPR := h.storageEngine.(storage.LocalPathResolver); okLPR && lpr != nil {
				if fp, exists := lpr.LocalFilePath(relPath); exists {
					if abs, absErr := filepath.Abs(fp); absErr == nil {
						return filepath.Clean(abs), storageURL, nil
					}
				}
			}
		}
	}

	outDir := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos"))
	if mkErr := os.MkdirAll(outDir, 0755); mkErr != nil {
		return "", storageURL, mkErr
	}
	outPath := filepath.Join(outDir, id+".mp4")
	if wErr := os.WriteFile(outPath, data, 0644); wErr != nil {
		return "", storageURL, wErr
	}
	abs, absErr := filepath.Abs(outPath)
	if absErr != nil {
		return filepath.Clean(outPath), storageURL, nil
	}
	return filepath.Clean(abs), storageURL, nil
}

// EnsureVideoLocal 确保任务对应的 .mp4 产物已落盘并返回已校验的本地绝对路径与 MP4 元数据。
func (h *VideoHandler) EnsureVideoLocal(ctx context.Context, taskID string) (*LocalVideoArtifact, error) {
	cleanID := strings.TrimSuffix(strings.TrimSpace(taskID), ".mp4")
	if cleanID == "" || strings.Contains(cleanID, "..") || strings.ContainsAny(cleanID, "/\\") {
		return nil, fmt.Errorf("invalid task_id: %q", taskID)
	}

	task, exists := h.GetVideoTaskInternal(cleanID)
	if !exists || task == nil {
		return nil, fmt.Errorf("video task not found: %s", cleanID)
	}
	if task.Status != "SUCCEEDED" {
		return nil, fmt.Errorf("video task %s status is %s, artifact not ready", cleanID, task.Status)
	}

	absPath, storageURL, found := h.findExistingLocalVideoPath(cleanID, task.VideoURL)
	if !found {
		// 1. 从存储引擎（含内存缓存或七牛云 L2 回填）读取并落盘
		if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
			candidates := []string{"videos/" + cleanID + ".mp4"}
			if strings.Contains(task.VideoURL, "/v1/videos/files/") {
				parts := strings.Split(task.VideoURL, "/v1/videos/files/")
				if len(parts) == 2 {
					subID := strings.TrimSuffix(strings.TrimSpace(parts[1]), ".mp4")
					if subID != "" && subID != cleanID {
						candidates = append(candidates, "videos/"+subID+".mp4")
					}
				}
			}
			for _, rel := range candidates {
				if data, readErr := mse.Read(ctx, rel); readErr == nil && len(data) > 0 {
					absPath, storageURL, _ = h.saveVideoBytesLocally(ctx, cleanID, data)
					found = absPath != ""
					break
				}
			}
		}
	}

	if !found && strings.HasPrefix(task.VideoURL, "/storage/") {
		rel := strings.TrimPrefix(task.VideoURL, "/storage/")
		if mse, ok := h.storageEngine.(storage.MediaStorageEngine); ok && mse != nil {
			if data, readErr := mse.Read(ctx, rel); readErr == nil && len(data) > 0 {
				absPath, storageURL, _ = h.saveVideoBytesLocally(ctx, cleanID, data)
				found = absPath != ""
			}
		}
	}

	if !found && strings.HasPrefix(task.VideoURL, "/samples/") {
		sampleRel := "dist" + task.VideoURL
		if data, readErr := fs.ReadFile(web.StaticFS, sampleRel); readErr == nil && len(data) > 0 {
			var saveErr error
			absPath, storageURL, saveErr = h.saveVideoBytesLocally(ctx, cleanID, data)
			if saveErr != nil {
				return nil, fmt.Errorf("materialize embedded sample failed: %w", saveErr)
			}
			found = absPath != ""
		}
	}

	if !found && (strings.HasPrefix(task.VideoURL, "http://") || strings.HasPrefix(task.VideoURL, "https://")) {
		fetchCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		req, reqErr := http.NewRequestWithContext(fetchCtx, http.MethodGet, task.VideoURL, nil)
		if reqErr != nil {
			return nil, fmt.Errorf("build video download request: %w", reqErr)
		}
		client := &http.Client{Timeout: 90 * time.Second}
		resp, respErr := client.Do(req)
		if respErr != nil {
			return nil, fmt.Errorf("download upstream video failed: %w", respErr)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("download upstream video HTTP %d", resp.StatusCode)
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
		if readErr != nil || len(data) == 0 {
			return nil, fmt.Errorf("read upstream video failed: %v", readErr)
		}
		var saveErr error
		absPath, storageURL, saveErr = h.saveVideoBytesLocally(ctx, cleanID, data)
		if saveErr != nil {
			return nil, fmt.Errorf("save downloaded video failed: %w", saveErr)
		}
		found = absPath != ""
	}

	if !found || absPath == "" {
		return nil, fmt.Errorf("video artifact for task %s could not be materialized locally (video_url=%q)", cleanID, task.VideoURL)
	}

	info, statErr := os.Stat(absPath)
	if statErr != nil || info.IsDir() || info.Size() <= 0 {
		return nil, fmt.Errorf("local video artifact missing or empty at %q", absPath)
	}

	meta, _ := InspectMP4File(absPath)
	resStr := meta.Resolution
	if resStr == "" {
		resStr = task.Resolution
	}
	art := &LocalVideoArtifact{
		TaskID:        cleanID,
		LocalFilePath: absPath,
		LocalExists:   true,
		LocalURL:      "/v1/videos/files/" + cleanID,
		StorageURL:    storageURL,
		MimeType:      "video/mp4",
		FileSize:      info.Size(),
		Width:         meta.Width,
		Height:        meta.Height,
		Resolution:    resStr,
		AspectRatio:   task.AspectRatio,
		DurationSec:   meta.DurationSec,
		CoverPath:     h.resolveTaskCoverPath(task),
	}
	h.persistLocalArtifactToTask(cleanID, art)
	return art, nil
}
