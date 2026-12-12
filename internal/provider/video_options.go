package provider

import "strings"

// MuseRouteOptions 描述 Meta Muse 双场景会话隔离与标准化 Workspace 路由参数（ADR-0028）。
// 其他视频供应商（SiliconFlow / DashScope / Jimeng / Gemini）完全忽略该可选字段。
type MuseRouteOptions struct {
	ScopeType             string   `json:"scope_type,omitempty"`               // drama_episode | studio_batch | studio_task
	ScopeKey              string   `json:"scope_key,omitempty"`                // drama:{series}:{ep} | studio:batch:{batch} | studio:task:{task}
	SeriesID              string   `json:"series_id,omitempty"`
	ProjectID             string   `json:"project_id,omitempty"`
	ProjectTitle          string   `json:"project_title,omitempty"`
	EpisodeID             string   `json:"episode_id,omitempty"`
	EpisodeNumber         int      `json:"episode_number,omitempty"`
	ShotID                string   `json:"shot_id,omitempty"`
	ShotIndex             int      `json:"shot_index,omitempty"`
	BatchID               string   `json:"batch_id,omitempty"`
	RootTaskID            string   `json:"root_task_id,omitempty"`
	SessionMode           string   `json:"session_mode,omitempty"`             // auto | sidechat | master | legacy
	WorkspaceDir          string   `json:"workspace_dir,omitempty"`
	WorkspaceRefs         []string `json:"workspace_refs,omitempty"`
	PreferredAccountID    string   `json:"preferred_account_id,omitempty"`
	RequiredVaultAssetIDs []string `json:"required_vault_asset_ids,omitempty"`
	BindingID             string   `json:"binding_id,omitempty"`
	UpstreamSessionID     string   `json:"upstream_session_id,omitempty"`
}

// VideoSubmitOptions 统一描述视频生成请求的可选画幅、分辨率与 Muse 路由参数。
type VideoSubmitOptions struct {
	AspectRatio string
	Resolution  string
	MuseRoute   *MuseRouteOptions
}

// NormalizeVideoAspectRatio 规范化画幅比例字符串（如 "9:16"、"16:9"、"1:1"）。
func NormalizeVideoAspectRatio(raw string) string {
	return strings.TrimSpace(raw)
}

// NormalizeVideoResolution 规范化分辨率字符串，剥离展示标签后缀（如 "720x1280 (9:16)" -> "720x1280"）。
func NormalizeVideoResolution(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if idx := strings.Index(trimmed, " ("); idx > 0 && strings.HasSuffix(trimmed, ")") {
		return strings.TrimSpace(trimmed[:idx])
	}
	return trimmed
}

func resolveSiliconFlowImageSize(opts VideoSubmitOptions) string {
	if res := NormalizeVideoResolution(opts.Resolution); res != "" {
		return res
	}
	switch NormalizeVideoAspectRatio(opts.AspectRatio) {
	case "9:16":
		return "720x1280"
	case "16:9":
		return "1280x720"
	case "1:1":
		return "1024x1024"
	case "3:2", "":
		return "720x480"
	default:
		return "720x480"
	}
}

func resolveDashScopeVideoSize(opts VideoSubmitOptions) string {
	if res := NormalizeVideoResolution(opts.Resolution); res != "" {
		return strings.ReplaceAll(strings.ToLower(res), "x", "*")
	}
	switch NormalizeVideoAspectRatio(opts.AspectRatio) {
	case "9:16":
		return "720*1280"
	case "16:9":
		return "1280*720"
	case "1:1":
		return "960*960"
	default:
		return ""
	}
}
