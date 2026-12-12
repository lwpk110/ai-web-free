package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"ai-web-free/internal/audit"
	"ai-web-free/internal/db"
)

// ADR-0028 作用域类型与协议降级模式常量。
const (
	MuseScopeTypeDramaEpisode = "drama_episode"
	MuseScopeTypeStudioBatch  = "studio_batch"
	MuseScopeTypeStudioTask   = "studio_task"

	MuseRoleMaster   = "master"
	MuseRoleSideChat = "sidechat"

	MuseProtocolModeNativeSideChat = "native_sidechat" // L1: 原生旁聊 + 原生 FS
	MuseProtocolModeDegradedThread = "degraded_thread" // L2: 独立轻量 Thread + 同目录 Workspace 引用
	MuseProtocolModeLegacyPrimary  = "legacy_primary"  // L4: 兼容旧主聊兜底

	MuseSyncMethodNoiseFSWrite      = "noise_fs_write"      // L1: Noise-XX fs.write 直写
	MuseSyncMethodDOMUploadFallback = "dom_upload_fallback" // L3: DOM input[type=file] 上传兜底
	MuseSyncMethodUpstreamNative    = "upstream_native"

	MuseWorkspaceSourceNoiseFS      = "noise_fs"
	MuseWorkspaceSourceVirtualCache = "virtual_cache"

	MuseManifestMaxRunes = 1500
	museCapCacheTTL      = 30 * time.Minute
)

// MuseCapabilityState 表示某项 Muse 上游协议能力的运行期探测状态。
type MuseCapabilityState string

const (
	MuseCapUnknown     MuseCapabilityState = "unknown"
	MuseCapSupported   MuseCapabilityState = "supported"
	MuseCapUnsupported MuseCapabilityState = "unsupported"
)

// ErrMuseMethodUnsupported 表示上游 Noise-XX 网关不支持该 RPC 方法（触发自动降级，而非硬失败）。
var ErrMuseMethodUnsupported = errors.New("muse upstream method unsupported")

// MuseRPCMethodCatalog 固化 ADR-0028 协议探测候选 RPC 方法族（支持后续实机抓包精准微调）。
var MuseRPCMethodCatalog = struct {
	SideChatCreate []string
	ThreadCreate   []string
	SessionArchive []string
	FSList         []string
	FSStat         []string
	FSMkdir        []string
	FSWrite        []string
}{
	SideChatCreate: []string{"sidechats.create", "sessions.create"},
	ThreadCreate:   []string{"sessions.create", "threads.create"},
	SessionArchive: []string{"sessions.archive", "sessions.update", "sessions.close"},
	FSList:         []string{"fs.list", "/fs/list", "fs.ls", "fs.tree"},
	FSStat:         []string{"fs.stat", "/fs/stat"},
	FSMkdir:        []string{"fs.mkdir", "/fs/mkdir"},
	FSWrite:        []string{"fs.write", "/fs/write"},
}

// MuseProtocolCapabilities 记录单个 Muse 账号的能力探测缓存，支持惰性探测与错误驱动即时降级。
type MuseProtocolCapabilities struct {
	AccountID           string              `json:"account_id"`
	SideChatCreate      MuseCapabilityState `json:"sidechat_create"`
	ThreadCreate        MuseCapabilityState `json:"thread_create"`
	SessionArchive      MuseCapabilityState `json:"session_archive"`
	FSList              MuseCapabilityState `json:"fs_list"`
	FSWrite             MuseCapabilityState `json:"fs_write"`
	FSStat              MuseCapabilityState `json:"fs_stat"`
	LastDowngradeReason string              `json:"last_downgrade_reason,omitempty"`
	UpdatedAt           time.Time           `json:"updated_at"`
	ExpiresAt           time.Time           `json:"expires_at"`
}

func newDefaultMuseCapabilities(accountID string, now time.Time) *MuseProtocolCapabilities {
	return &MuseProtocolCapabilities{
		AccountID:      strings.TrimSpace(accountID),
		SideChatCreate: MuseCapUnknown,
		ThreadCreate:   MuseCapUnknown,
		SessionArchive: MuseCapUnknown,
		FSList:         MuseCapUnknown,
		FSWrite:        MuseCapUnknown,
		FSStat:         MuseCapUnknown,
		UpdatedAt:      now,
		ExpiresAt:      now.Add(museCapCacheTTL),
	}
}

// EffectiveLevel 根据当前探测状态计算 L1 / L2 / L3 / L4 有效降级层级。
func (c MuseProtocolCapabilities) EffectiveLevel() string {
	if c.SideChatCreate == MuseCapUnsupported && c.ThreadCreate == MuseCapUnsupported {
		return "L4"
	}
	if c.FSList == MuseCapUnsupported || c.FSWrite == MuseCapUnsupported {
		return "L3"
	}
	if c.SideChatCreate == MuseCapUnsupported || c.SessionArchive == MuseCapUnsupported {
		return "L2"
	}
	return "L1"
}

// EffectiveSessionProtocolMode 返回当前账号在创建会话时应使用的协议模式。
func (c MuseProtocolCapabilities) EffectiveSessionProtocolMode() string {
	if c.SideChatCreate == MuseCapUnsupported && c.ThreadCreate == MuseCapUnsupported {
		return MuseProtocolModeLegacyPrimary
	}
	if c.SideChatCreate == MuseCapUnsupported {
		return MuseProtocolModeDegradedThread
	}
	return MuseProtocolModeNativeSideChat
}

// IsUnsupportedMuseRPCError 识别上游 Noise-XX 返回的「方法不存在 / 未实现 / 不支持」特征错误。
func IsUnsupportedMuseRPCError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrMuseMethodUnsupported) {
		return true
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	for _, pat := range []string{
		"unknown method",
		"method not found",
		"not_supported",
		"not supported",
		"unsupported",
		"unimplemented",
		"not implemented",
		"no such method",
		"unknown rpc",
		"404",
		"status 404",
	} {
		if strings.Contains(msg, pat) {
			return true
		}
	}
	return false
}

// ─── Standardized Scope & Workspace Paths ────────────────────────────────────

// MuseScopeInput 是解析统一作用域的输入参数。
type MuseScopeInput struct {
	ScopeType     string
	ScopeKey      string
	SeriesID      string
	ProjectID     string
	ProjectTitle  string
	EpisodeID     string
	EpisodeNumber int
	ShotID        string
	BatchID       string
	RootTaskID    string
	TaskID        string
	WorkspaceDir  string
}

// MuseScope 表示归一化后的「主聊 + Workspace 根目录」隔离作用域。
type MuseScope struct {
	ScopeType    string `json:"scope_type"`
	ScopeKey     string `json:"scope_key"`
	SeriesID     string `json:"series_id,omitempty"`
	ProjectID    string `json:"project_id,omitempty"`
	EpisodeID    string `json:"episode_id,omitempty"`
	ShotID       string `json:"shot_id,omitempty"`
	BatchID      string `json:"batch_id,omitempty"`
	RootTaskID   string `json:"root_task_id,omitempty"`
	Title        string `json:"title,omitempty"`
	WorkspaceDir string `json:"workspace_dir"` // 归一化 /workspace/...
	ManifestPath string `json:"manifest_path"` // /workspace/.../manifest.md
}

// ShortTag 返回用于主聊/旁聊标题前缀的短标签。
func (s MuseScope) ShortTag() string {
	switch s.ScopeType {
	case MuseScopeTypeDramaEpisode:
		return "DRAMA"
	case MuseScopeTypeStudioBatch:
		return "BATCH"
	default:
		return "STUDIO"
	}
}

// DisplayTitle 返回可读标题。
func (s MuseScope) DisplayTitle() string {
	if t := strings.TrimSpace(s.Title); t != "" {
		return truncateRunes(cleanMuseSingleLine(t), 48)
	}
	return s.ScopeKey
}

// SandboxWorkspaceDir 返回 sandbox://workspace/... 形式的根目录 URI。
func (s MuseScope) SandboxWorkspaceDir() string {
	return ToSandboxWorkspaceURI(s.WorkspaceDir)
}

// SandboxManifestURI 返回 sandbox://workspace/.../manifest.md 形式的清单 URI。
func (s MuseScope) SandboxManifestURI() string {
	return ToSandboxWorkspaceURI(s.ManifestPath)
}

// SanitizeMuseWorkspaceSegment 清洗 Workspace 路径段：仅保留 [a-zA-Z0-9._-]，严禁路径遍历与空白，长度 <= 64。
func SanitizeMuseWorkspaceSegment(raw, fallback string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	prevUnderscore := false
	for _, r := range trimmed {
		allowed := (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '.' || r == '_' || r == '-'
		if allowed {
			b.WriteRune(r)
			prevUnderscore = false
		} else if !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "._-")
	// 防止连续 ".."
	for strings.Contains(out, "..") {
		out = strings.ReplaceAll(out, "..", "_")
	}
	out = strings.Trim(out, "._-")
	if len(out) > 64 {
		out = strings.TrimRight(out[:64], "._-")
	}
	if out == "" {
		return fallback
	}
	return out
}

// ToSandboxWorkspaceURI 将归一化 /workspace/... 路径转换为标准 sandbox://workspace/... URI。
func ToSandboxWorkspaceURI(rawPath string) string {
	norm := normalizeMuseWorkspacePath(rawPath, "")
	if norm == "" {
		return ""
	}
	return "sandbox://" + strings.TrimLeft(norm, "/")
}

// NormalizeStandardMuseWorkspaceDir 归一化并安全清洗 Workspace 根目录，确保始终落在 /workspace/ 下且无路径穿越。
func NormalizeStandardMuseWorkspaceDir(rawDir string) string {
	trimmed := strings.TrimSpace(rawDir)
	if trimmed == "" {
		return ""
	}
	norm := normalizeMuseWorkspacePath(trimmed, "")
	norm = strings.TrimRight(norm, "/")
	if !strings.HasPrefix(norm, "/workspace/") {
		return ""
	}
	rest := strings.TrimPrefix(norm, "/workspace/")
	segs := strings.Split(rest, "/")
	cleanSegs := make([]string, 0, len(segs))
	for _, seg := range segs {
		if strings.TrimSpace(seg) == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return ""
		}
		cleanSegs = append(cleanSegs, SanitizeMuseWorkspaceSegment(seg, "item"))
	}
	if len(cleanSegs) == 0 {
		return ""
	}
	return "/workspace/" + strings.Join(cleanSegs, "/")
}

// ResolveMuseScope 按 ADR-0028 §3.1 规范解析并归一化短剧按集 / 视频工坊按批次 / 单任务作用域。
func ResolveMuseScope(in MuseScopeInput) MuseScope {
	scopeType := strings.ToLower(strings.TrimSpace(in.ScopeType))
	rawScopeKey := strings.TrimSpace(in.ScopeKey)

	// 若未显式传 ScopeType，根据字段或 ScopeKey 前缀推断
	if scopeType == "" {
		switch {
		case strings.HasPrefix(rawScopeKey, "drama:"):
			scopeType = MuseScopeTypeDramaEpisode
		case strings.HasPrefix(rawScopeKey, "studio:batch:"):
			scopeType = MuseScopeTypeStudioBatch
		case strings.HasPrefix(rawScopeKey, "studio:task:"):
			scopeType = MuseScopeTypeStudioTask
		case strings.TrimSpace(in.SeriesID) != "" || strings.TrimSpace(in.ProjectID) != "" || strings.TrimSpace(in.EpisodeID) != "" || in.EpisodeNumber > 0:
			scopeType = MuseScopeTypeDramaEpisode
		case strings.TrimSpace(in.BatchID) != "":
			scopeType = MuseScopeTypeStudioBatch
		default:
			scopeType = MuseScopeTypeStudioTask
		}
	}

	out := MuseScope{
		ScopeType:  scopeType,
		ProjectID:  strings.TrimSpace(in.ProjectID),
		ShotID:     strings.TrimSpace(in.ShotID),
		BatchID:    strings.TrimSpace(in.BatchID),
		RootTaskID: strings.TrimSpace(in.RootTaskID),
		Title:      strings.TrimSpace(in.ProjectTitle),
	}

	switch scopeType {
	case MuseScopeTypeDramaEpisode:
		seriesRaw := strings.TrimSpace(in.SeriesID)
		epRaw := strings.TrimSpace(in.EpisodeID)
		if (seriesRaw == "" || epRaw == "") && strings.HasPrefix(rawScopeKey, "drama:") {
			parts := strings.Split(strings.TrimPrefix(rawScopeKey, "drama:"), ":")
			if seriesRaw == "" && len(parts) >= 1 {
				seriesRaw = parts[0]
			}
			if epRaw == "" && len(parts) >= 2 {
				epRaw = parts[1]
			}
		}
		if seriesRaw == "" {
			if out.ProjectID != "" {
				seriesRaw = "proj_" + out.ProjectID
			} else {
				seriesRaw = "default_series"
			}
		}
		if epRaw == "" {
			if in.EpisodeNumber > 0 {
				epRaw = fmt.Sprintf("ep%02d", in.EpisodeNumber)
			} else if out.ProjectID != "" {
				epRaw = out.ProjectID
			} else {
				epRaw = "ep01"
			}
		}
		seriesSeg := SanitizeMuseWorkspaceSegment(seriesRaw, "series")
		epSeg := SanitizeMuseWorkspaceSegment(epRaw, "ep01")
		out.SeriesID = seriesSeg
		out.EpisodeID = epSeg
		out.ScopeKey = fmt.Sprintf("drama:%s:%s", seriesSeg, epSeg)
		out.WorkspaceDir = fmt.Sprintf("/workspace/drama/%s/%s", seriesSeg, epSeg)

	case MuseScopeTypeStudioBatch:
		batchRaw := strings.TrimSpace(in.BatchID)
		if batchRaw == "" && strings.HasPrefix(rawScopeKey, "studio:batch:") {
			batchRaw = strings.TrimPrefix(rawScopeKey, "studio:batch:")
		}
		if batchRaw == "" {
			batchRaw = firstNonEmptyStr(in.RootTaskID, in.TaskID, "default_batch")
		}
		batchSeg := SanitizeMuseWorkspaceSegment(batchRaw, "batch")
		out.BatchID = batchSeg
		out.ScopeKey = "studio:batch:" + batchSeg
		out.WorkspaceDir = "/workspace/studio/" + batchSeg

	default:
		out.ScopeType = MuseScopeTypeStudioTask
		taskRaw := firstNonEmptyStr(strings.TrimSpace(in.RootTaskID), strings.TrimSpace(in.TaskID))
		if taskRaw == "" && strings.HasPrefix(rawScopeKey, "studio:task:") {
			taskRaw = strings.TrimPrefix(rawScopeKey, "studio:task:")
		}
		if taskRaw == "" && strings.HasPrefix(rawScopeKey, "studio:") {
			taskRaw = strings.TrimPrefix(rawScopeKey, "studio:")
		}
		if taskRaw == "" {
			taskRaw = "default_task"
		}
		taskSeg := SanitizeMuseWorkspaceSegment(taskRaw, "task")
		out.RootTaskID = taskSeg
		out.ScopeKey = "studio:task:" + taskSeg
		out.WorkspaceDir = "/workspace/studio/" + taskSeg
	}

	// 若外部显式指定且合法的 WorkspaceDir，允许覆盖（仍必须经安全清洗并落在 /workspace/ 下）
	if customDir := NormalizeStandardMuseWorkspaceDir(in.WorkspaceDir); customDir != "" {
		out.WorkspaceDir = customDir
	}
	out.ManifestPath = out.WorkspaceDir + "/manifest.md"
	return out
}

// MuseScopeFromRoute 将 VideoSubmitOptions.MuseRoute 转换为标准 MuseScope。
func MuseScopeFromRoute(route *MuseRouteOptions, fallbackTaskID string) MuseScope {
	if route == nil {
		return ResolveMuseScope(MuseScopeInput{
			ScopeType: MuseScopeTypeStudioTask,
			TaskID:    fallbackTaskID,
		})
	}
	return ResolveMuseScope(MuseScopeInput{
		ScopeType:     route.ScopeType,
		ScopeKey:      route.ScopeKey,
		SeriesID:      route.SeriesID,
		ProjectID:     route.ProjectID,
		ProjectTitle:  route.ProjectTitle,
		EpisodeID:     route.EpisodeID,
		EpisodeNumber: route.EpisodeNumber,
		ShotID:        route.ShotID,
		BatchID:       route.BatchID,
		RootTaskID:    route.RootTaskID,
		TaskID:        fallbackTaskID,
		WorkspaceDir:  route.WorkspaceDir,
	})
}

// MuseWorkspaceRefPath 构造带短 SHA-256 哈希的不可变母版参考素材路径（/workspace/.../refs/{kind}_{id}_{shortHash}{ext}）。
func MuseWorkspaceRefPath(scope MuseScope, kind, assetID, contentHash, ext string) string {
	k := SanitizeMuseWorkspaceSegment(strings.ToLower(strings.TrimSpace(kind)), "ref")
	id := SanitizeMuseWorkspaceSegment(assetID, "asset")
	hash := strings.ToLower(strings.TrimSpace(contentHash))
	if len(hash) > 8 {
		hash = hash[:8]
	}
	hash = SanitizeMuseWorkspaceSegment(hash, "00000000")
	cleanExt := strings.ToLower(strings.TrimSpace(ext))
	if cleanExt == "" {
		cleanExt = ".bin"
	}
	if !strings.HasPrefix(cleanExt, ".") {
		cleanExt = "." + cleanExt
	}
	return fmt.Sprintf("%s/refs/%s_%s_%s%s", strings.TrimRight(scope.WorkspaceDir, "/"), k, id, hash, cleanExt)
}

// MuseWorkspaceShotTakePath 构造过程试片路径（短剧走 shots/{shot_id}/，视频工坊走 takes/）。
func MuseWorkspaceShotTakePath(scope MuseScope, shotID string, rev int, vidID string) string {
	if rev <= 0 {
		rev = 1
	}
	vSeg := SanitizeMuseWorkspaceSegment(vidID, "take")
	base := strings.TrimRight(scope.WorkspaceDir, "/")
	if scope.ScopeType == MuseScopeTypeDramaEpisode {
		sSeg := SanitizeMuseWorkspaceSegment(shotID, "shot")
		return fmt.Sprintf("%s/shots/%s/take_v%d_%s.mp4", base, sSeg, rev, vSeg)
	}
	return fmt.Sprintf("%s/takes/take_v%d_%s.mp4", base, rev, vSeg)
}

// MuseWorkspaceFinalPath 构造标准化定稿成片路径（写入 finals/）。
func MuseWorkspaceFinalPath(scope MuseScope, shotID string, rev int, taskID string) string {
	if rev <= 0 {
		rev = 1
	}
	base := strings.TrimRight(scope.WorkspaceDir, "/")
	if scope.ScopeType == MuseScopeTypeDramaEpisode {
		sSeg := SanitizeMuseWorkspaceSegment(shotID, "shot")
		return fmt.Sprintf("%s/finals/%s_final_v%d.mp4", base, sSeg, rev)
	}
	tSeg := SanitizeMuseWorkspaceSegment(taskID, "task")
	return fmt.Sprintf("%s/finals/final_v%d_%s.mp4", base, rev, tSeg)
}

// ClassifyMuseWorkspaceGroup 根据路径判断文件所属标准目录分组（manifest / refs / shots / takes / finals / other）。
func ClassifyMuseWorkspaceGroup(workspaceDir, filePath string) string {
	normDir := strings.TrimRight(normalizeMuseWorkspacePath(workspaceDir, ""), "/")
	normFile := normalizeMuseWorkspacePath(filePath, "")
	rel := normFile
	if normDir != "" && strings.HasPrefix(normFile, normDir+"/") {
		rel = strings.TrimPrefix(normFile, normDir+"/")
	} else {
		rel = strings.TrimLeft(normFile, "/")
	}
	lower := strings.ToLower(rel)
	switch {
	case lower == "manifest.md" || strings.HasSuffix(lower, "/manifest.md"):
		return "manifest"
	case strings.HasPrefix(lower, "refs/") || strings.Contains(lower, "/refs/"):
		return "refs"
	case strings.HasPrefix(lower, "finals/") || strings.Contains(lower, "/finals/"):
		return "finals"
	case strings.HasPrefix(lower, "shots/") || strings.Contains(lower, "/shots/"):
		return "shots"
	case strings.HasPrefix(lower, "takes/") || strings.Contains(lower, "/takes/"):
		return "takes"
	default:
		return "other"
	}
}

// ─── Compact manifest.md Model & Renderer ────────────────────────────────────

// MuseManifestRef 表示 manifest.md 中的单条视觉/音频锚点引用。
type MuseManifestRef struct {
	Kind         string `json:"kind"` // char | scene | prop | audio | ref
	Name         string `json:"name"`
	ID           string `json:"id,omitempty"`
	WorkspaceURI string `json:"workspace_uri"` // sandbox://workspace/.../refs/...
	VaultAssetID string `json:"vault_asset_id,omitempty"`
	Note         string `json:"note,omitempty"`
}

// MuseManifestFinal 表示 manifest.md 中的单条已定稿成片记录。
type MuseManifestFinal struct {
	ShotOrItem   string `json:"shot_or_item"` // 如 "shot-1 (第1镜)" 或 "clip-1"
	ShotID       string `json:"shot_id,omitempty"`
	Revision     int    `json:"revision"`
	TaskID       string `json:"task_id"`
	WorkspaceURI string `json:"workspace_uri"` // sandbox://workspace/.../finals/...
	DurationSec  int    `json:"duration_sec,omitempty"`
	Note         string `json:"note,omitempty"`
}

// MuseManifestData 是 manifest.md 的结构化真源，持久化于 muse_workspace_manifests.structured_json。
type MuseManifestData struct {
	ScopeKey        string              `json:"scope_key"`
	ScopeType       string              `json:"scope_type"`
	Title           string              `json:"title,omitempty"`
	AspectRatio     string              `json:"aspect_ratio,omitempty"`
	StyleSnapshot   string              `json:"style_snapshot,omitempty"`
	ContinuityLocks string              `json:"continuity_locks,omitempty"`
	Refs            []MuseManifestRef   `json:"refs,omitempty"`
	Finals          []MuseManifestFinal `json:"finals,omitempty"`
	Version         int                 `json:"version"`
	UpdatedAt       time.Time           `json:"updated_at"`
}

// UpsertManifestRef 幂等更新或追加参考素材锚点条目。
func UpsertManifestRef(data *MuseManifestData, ref MuseManifestRef) {
	if data == nil || strings.TrimSpace(ref.WorkspaceURI) == "" {
		return
	}
	ref.WorkspaceURI = ToSandboxWorkspaceURI(ref.WorkspaceURI)
	if ref.Kind == "" {
		ref.Kind = "ref"
	}
	for i := range data.Refs {
		if (ref.ID != "" && data.Refs[i].ID == ref.ID && data.Refs[i].Kind == ref.Kind) ||
			strings.EqualFold(data.Refs[i].WorkspaceURI, ref.WorkspaceURI) {
			data.Refs[i] = ref
			return
		}
	}
	data.Refs = append(data.Refs, ref)
}

// UpsertManifestFinal 幂等更新或追加已定稿成片条目（同一 shot_id 或 shot_or_item 覆盖为最新版本）。
func UpsertManifestFinal(data *MuseManifestData, final MuseManifestFinal) {
	if data == nil || strings.TrimSpace(final.WorkspaceURI) == "" {
		return
	}
	final.WorkspaceURI = ToSandboxWorkspaceURI(final.WorkspaceURI)
	if final.Revision <= 0 {
		final.Revision = 1
	}
	for i := range data.Finals {
		sameShot := final.ShotID != "" && data.Finals[i].ShotID == final.ShotID
		sameItem := final.ShotID == "" && final.ShotOrItem != "" && data.Finals[i].ShotOrItem == final.ShotOrItem
		sameTask := final.TaskID != "" && data.Finals[i].TaskID == final.TaskID
		if sameShot || sameItem || sameTask {
			data.Finals[i] = final
			return
		}
	}
	data.Finals = append(data.Finals, final)
}

// RenderMuseManifestMD 渲染 ADR-0028 §5.2 精简 manifest.md，并保证总长度严格 <= 1500 字符（UTF-8 rune）。
func RenderMuseManifestMD(data MuseManifestData) (contentMD string, contentHash string) {
	ver := data.Version
	if ver <= 0 {
		ver = 1
	}
	ts := data.UpdatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	scopeType := firstNonEmptyStr(data.ScopeType, MuseScopeTypeStudioTask)
	title := truncateRunes(cleanMuseSingleLine(firstNonEmptyStr(data.Title, data.ScopeKey)), 64)
	aspect := firstNonEmptyStr(cleanMuseSingleLine(data.AspectRatio), "auto")
	style := truncateRunes(cleanMuseSingleLine(data.StyleSnapshot), 120)
	locks := truncateRunes(cleanMuseSingleLine(data.ContinuityLocks), 200)

	renderWithLimits := func(maxRefs, maxFinals, noteLimit int) string {
		var b strings.Builder
		fmt.Fprintf(&b, "# Workspace Manifest · %s (v%d)\n", data.ScopeKey, ver)
		fmt.Fprintf(&b, "- Updated: %s\n", ts.UTC().Format("2006-01-02 15:04:05 UTC"))
		fmt.Fprintf(&b, "- Scenario: %s\n", scopeType)
		fmt.Fprintf(&b, "- Title: %s\n", title)
		if style != "" {
			fmt.Fprintf(&b, "- Aspect / Style: %s | %s\n", aspect, style)
		} else {
			fmt.Fprintf(&b, "- Aspect / Style: %s\n", aspect)
		}
		if locks != "" {
			fmt.Fprintf(&b, "- Continuity Locks: %s\n", locks)
		}

		b.WriteString("\n## 1. Visual & Audio Refs (Source: Asset Vault v2)\n")
		if len(data.Refs) == 0 {
			b.WriteString("- (none)\n")
		} else {
			refs := data.Refs
			if maxRefs > 0 && len(refs) > maxRefs {
				refs = refs[len(refs)-maxRefs:]
			}
			for _, r := range refs {
				uri := ToSandboxWorkspaceURI(r.WorkspaceURI)
				note := truncateRunes(cleanMuseSingleLine(r.Note), noteLimit)
				idPart := ""
				if strings.TrimSpace(r.ID) != "" {
					idPart = fmt.Sprintf(" (`%s`)", strings.TrimSpace(r.ID))
				}
				if note != "" {
					fmt.Fprintf(&b, "- [%s] %s%s: `%s` — %s\n", firstNonEmptyStr(r.Kind, "ref"), cleanMuseSingleLine(r.Name), idPart, uri, note)
				} else {
					fmt.Fprintf(&b, "- [%s] %s%s: `%s`\n", firstNonEmptyStr(r.Kind, "ref"), cleanMuseSingleLine(r.Name), idPart, uri)
				}
			}
		}

		b.WriteString("\n## 2. Confirmed Finals\n")
		if len(data.Finals) == 0 {
			b.WriteString("- (none yet)\n")
		} else {
			b.WriteString("| Shot / Item | Rev | Task ID | Workspace Final Path | Duration | Note |\n")
			b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- |\n")
			finals := data.Finals
			if maxFinals > 0 && len(finals) > maxFinals {
				finals = finals[len(finals)-maxFinals:]
			}
			for _, f := range finals {
				dur := "-"
				if f.DurationSec > 0 {
					dur = fmt.Sprintf("%ds", f.DurationSec)
				}
				note := truncateRunes(cleanMuseSingleLine(f.Note), noteLimit)
				if note == "" {
					note = "已定稿"
				}
				fmt.Fprintf(&b, "| %s | v%d | %s | `%s` | %s | %s |\n",
					cleanMuseSingleLine(firstNonEmptyStr(f.ShotOrItem, f.ShotID, "item")),
					max(1, f.Revision),
					cleanMuseSingleLine(f.TaskID),
					ToSandboxWorkspaceURI(f.WorkspaceURI),
					dur,
					note,
				)
			}
		}

		b.WriteString("\n## 3. Rules\n")
		b.WriteString("- 仅引用本清单与当前任务明确指定的 `sandbox://workspace/...` 文件，严禁复用历史废弃草稿。\n")
		b.WriteString("- 过程试片输出至 `shots/` 或 `takes/`，定稿产物归档至 `finals/`。\n")
		return b.String()
	}

	// 渐进预算收敛：优先保留完整内容；超 1500 runes 时依次压缩备注与最早条目，始终保留最新定稿和规则
	attempts := []struct {
		maxRefs   int
		maxFinals int
		noteLimit int
	}{
		{0, 0, 48},
		{0, 0, 20},
		{8, 8, 14},
		{5, 6, 10},
		{3, 4, 8},
		{2, 2, 6},
	}
	for _, a := range attempts {
		rendered := renderWithLimits(a.maxRefs, a.maxFinals, a.noteLimit)
		if len([]rune(rendered)) <= MuseManifestMaxRunes {
			sum := sha256.Sum256([]byte(rendered))
			return rendered, hex.EncodeToString(sum[:])
		}
	}
	// 终极硬截断保护
	rendered := renderWithLimits(1, 1, 4)
	runes := []rune(rendered)
	if len(runes) > MuseManifestMaxRunes {
		rendered = string(runes[:MuseManifestMaxRunes-3]) + "..."
	}
	sum := sha256.Sum256([]byte(rendered))
	return rendered, hex.EncodeToString(sum[:])
}

// ─── Workspace & Session Protocol DTOs ───────────────────────────────────────

// MuseCreateSessionRequest 描述在 Muse 上游创建主聊/旁聊/独立线程的请求参数。
type MuseCreateSessionRequest struct {
	Kind            string `json:"kind"` // master | sidechat | thread
	Title           string `json:"title,omitempty"`
	ParentSessionID string `json:"parent_session_id,omitempty"`
	WorkspaceDir    string `json:"workspace_dir,omitempty"`
	IsSideChat      bool   `json:"is_sidechat,omitempty"`
}

// MuseWorkspaceFile 表示 Workspace 中的单个文件或目录条目。
type MuseWorkspaceFile struct {
	Path         string `json:"path"`        // 归一化 /workspace/...
	SandboxURI   string `json:"sandbox_uri"` // sandbox://workspace/...
	Name         string `json:"name"`
	Group        string `json:"group"` // manifest | refs | shots | takes | finals | other
	IsDir        bool   `json:"is_dir,omitempty"`
	Size         int64  `json:"size,omitempty"`
	ModTimeMs    int64  `json:"mod_time_ms,omitempty"`
	Synced       bool   `json:"synced"`
	VaultAssetID string `json:"vault_asset_id,omitempty"`
	LocalURL     string `json:"local_url,omitempty"`
	Source       string `json:"source,omitempty"` // noise_fs | sync_cache | manifest_db | chat_history
}

// MuseWorkspaceListResult 是列举 Workspace 文件的统一响应（支持 L1 Noise-FS 与 L3 虚拟目录降级）。
type MuseWorkspaceListResult struct {
	WorkspaceDir    string              `json:"workspace_dir"`
	SandboxDir      string              `json:"sandbox_dir"`
	Source          string              `json:"source"`         // noise_fs | virtual_cache
	ProtocolLevel   string              `json:"protocol_level"` // L1 | L2 | L3 | L4
	ManifestVersion int                 `json:"manifest_version"`
	Files           []MuseWorkspaceFile `json:"files"`
}

// MuseWorkspaceWriteResult 描述向 Workspace 写入文件的结果（支持 L1 直写与 L3 DOM 上传降级信号）。
type MuseWorkspaceWriteResult struct {
	WorkspacePath  string `json:"workspace_path"`
	SandboxURI     string `json:"sandbox_uri"`
	SyncMethod     string `json:"sync_method"` // noise_fs_write | dom_upload_fallback
	NeedsDOMUpload bool   `json:"needs_dom_upload"`
	FallbackNote   string `json:"fallback_note,omitempty"`
	ContentHash    string `json:"content_hash"`
	BytesWritten   int64  `json:"bytes_written"`
}

// ─── Capabilities Cache & L1-L4 Graceful Degradation on MetaMuseProvider ─────

// SetAuditLogger 注入可选的网关审计日志环形缓冲，用于记录协议降级与 Rollover 事件。
func (p *MetaMuseProvider) SetAuditLogger(logger *audit.RingBuffer) {
	if p == nil {
		return
	}
	p.capMu.Lock()
	p.auditLogger = logger
	p.capMu.Unlock()
}

func (p *MetaMuseProvider) recordMuseAuditEvent(acct *metaMuseSession, note string, errMsg string) {
	if p == nil {
		return
	}
	p.capMu.RLock()
	logger := p.auditLogger
	p.capMu.RUnlock()
	if logger == nil {
		return
	}
	entry := audit.Entry{
		Kind:  "event",
		Model: "meta_muse",
		Note:  note,
		Error: errMsg,
	}
	if acct != nil {
		entry.AccountID = acct.SessionID
		entry.AccountEmail = acct.Email
		entry.Proxy = acct.Proxy
	}
	logger.Record(entry)
}

// GetAccountCapabilities 获取指定 Muse 账号当前的协议能力缓存（惰性初始化，TTL 30 分钟）。
func (p *MetaMuseProvider) GetAccountCapabilities(accountID string) MuseProtocolCapabilities {
	now := time.Now().UTC()
	key := strings.TrimSpace(accountID)
	if key == "" {
		key = "_default"
	}
	p.capMu.Lock()
	defer p.capMu.Unlock()
	if p.capCache == nil {
		p.capCache = make(map[string]*MuseProtocolCapabilities)
	}
	cur, ok := p.capCache[key]
	if !ok || cur == nil || now.After(cur.ExpiresAt) {
		cur = newDefaultMuseCapabilities(key, now)
		p.capCache[key] = cur
	}
	return *cur
}

func (p *MetaMuseProvider) updateAccountCapability(accountID string, mutate func(c *MuseProtocolCapabilities)) {
	now := time.Now().UTC()
	key := strings.TrimSpace(accountID)
	if key == "" {
		key = "_default"
	}
	p.capMu.Lock()
	defer p.capMu.Unlock()
	if p.capCache == nil {
		p.capCache = make(map[string]*MuseProtocolCapabilities)
	}
	cur, ok := p.capCache[key]
	if !ok || cur == nil || now.After(cur.ExpiresAt) {
		cur = newDefaultMuseCapabilities(key, now)
		p.capCache[key] = cur
	}
	mutate(cur)
	cur.UpdatedAt = now
	cur.ExpiresAt = now.Add(museCapCacheTTL)
}

// CreateSessionWithFallback 实现 ADR-0028 L1 -> L2 -> L4 会话创建优雅降级链：
//   - L1: 原生旁聊创建（native_sidechat）
//   - L2: 独立轻量 Thread（degraded_thread，同目录 Workspace 引用语义完全一致）
//   - L4: 兼容旧主聊兜底（legacy_primary）
func (p *MetaMuseProvider) CreateSessionWithFallback(
	ctx context.Context,
	sess *metaMuseSession,
	req MuseCreateSessionRequest,
) (MuseChatSession, string, error) {
	if sess == nil {
		return MuseChatSession{}, "", errors.New("nil meta muse session")
	}
	transport := p.getChatTransport()
	caps := p.GetAccountCapabilities(sess.SessionID)

	// 1) L1: 尝试原生旁聊 / 会话创建
	if req.IsSideChat && caps.SideChatCreate != MuseCapUnsupported {
		created, err := transport.CreateSession(ctx, sess, req)
		if err == nil && strings.TrimSpace(created.SessionID) != "" {
			p.updateAccountCapability(sess.SessionID, func(c *MuseProtocolCapabilities) {
				c.SideChatCreate = MuseCapSupported
			})
			return created, MuseProtocolModeNativeSideChat, nil
		}
		if err != nil {
			if IsUnsupportedMuseRPCError(err) {
				p.updateAccountCapability(sess.SessionID, func(c *MuseProtocolCapabilities) {
					c.SideChatCreate = MuseCapUnsupported
					c.LastDowngradeReason = "sidechat_create_unsupported: " + err.Error()
				})
				p.recordMuseAuditEvent(sess, "ADR-0028 L1->L2 协议降级：原生旁聊创建不支持，自动切为独立 Thread 模式", err.Error())
			} else {
				// 非协议不支持类错误（例如临时抖动或需降级）仍尝试 L2 独立线程兜底，避免阻塞主流程
				p.recordMuseAuditEvent(sess, "ADR-0028 原生旁聊创建异常，尝试 L2 独立 Thread 兜底", err.Error())
			}
		}
	}

	// 2) L2: 优雅降级为独立轻量 Thread（/thread/<id> + 同目录 Workspace 引用）
	if caps.ThreadCreate != MuseCapUnsupported {
		threadReq := req
		threadReq.Kind = "thread"
		threadReq.IsSideChat = false
		created, err := transport.CreateSession(ctx, sess, threadReq)
		if err == nil && strings.TrimSpace(created.SessionID) != "" {
			p.updateAccountCapability(sess.SessionID, func(c *MuseProtocolCapabilities) {
				c.ThreadCreate = MuseCapSupported
			})
			mode := MuseProtocolModeDegradedThread
			if !req.IsSideChat && caps.SideChatCreate != MuseCapUnsupported {
				// 主聊创建使用常规线程时，如果原生旁聊尚未被否定，记录为 degraded_thread 或 native_sidechat 均清晰可识别
				mode = MuseProtocolModeNativeSideChat
			}
			return created, mode, nil
		}
		if err != nil && IsUnsupportedMuseRPCError(err) {
			p.updateAccountCapability(sess.SessionID, func(c *MuseProtocolCapabilities) {
				c.ThreadCreate = MuseCapUnsupported
				c.LastDowngradeReason = "thread_create_unsupported: " + err.Error()
			})
			p.recordMuseAuditEvent(sess, "ADR-0028 L2->L4 协议降级：独立 Thread 创建不支持，自动回退旧主聊兼容模式", err.Error())
		}
	}

	// 3) L4: 兜底复用账号 Primary Chat（legacy_primary），绝不阻塞视频生成
	primary := MuseChatSession{
		SessionID:       "",
		Title:           firstNonEmptyStr(req.Title, "主对话 (Primary Chat)"),
		IsPrimary:       true,
		IsThread:        false,
		CanSendMessages: true,
	}
	if sessions, listErr := transport.ListSessions(ctx, sess); listErr == nil {
		for _, item := range sessions {
			if item.IsPrimary {
				primary = item
				break
			}
		}
		if primary.SessionID == "" && len(sessions) > 0 {
			primary = sessions[0]
		}
	}
	return primary, MuseProtocolModeLegacyPrimary, nil
}

// ArchiveSessionWithFallback 实现 L1 上游归档 -> L2 本地只读归档降级（永不阻塞主流程）。
func (p *MetaMuseProvider) ArchiveSessionWithFallback(
	ctx context.Context,
	sess *metaMuseSession,
	upstreamSessionID string,
) (upstreamArchived bool, protocolMode string) {
	if sess == nil || strings.TrimSpace(upstreamSessionID) == "" {
		return false, MuseProtocolModeDegradedThread
	}
	caps := p.GetAccountCapabilities(sess.SessionID)
	if caps.SessionArchive == MuseCapUnsupported {
		return false, MuseProtocolModeDegradedThread
	}
	err := p.getChatTransport().ArchiveSession(ctx, sess, strings.TrimSpace(upstreamSessionID))
	if err == nil {
		p.updateAccountCapability(sess.SessionID, func(c *MuseProtocolCapabilities) {
			c.SessionArchive = MuseCapSupported
		})
		return true, MuseProtocolModeNativeSideChat
	}
	if IsUnsupportedMuseRPCError(err) {
		p.updateAccountCapability(sess.SessionID, func(c *MuseProtocolCapabilities) {
			c.SessionArchive = MuseCapUnsupported
			c.LastDowngradeReason = "session_archive_unsupported: " + err.Error()
		})
		p.recordMuseAuditEvent(sess, "ADR-0028 归档 RPC 降级：上游不支持 sessions.archive，本地已标记只读归档", err.Error())
	}
	return false, MuseProtocolModeDegradedThread
}

// WriteWorkspaceFileWithFallback 实现 L1 Noise-FS 直写 -> L3 DOM 上传降级。
func (p *MetaMuseProvider) WriteWorkspaceFileWithFallback(
	ctx context.Context,
	sess *metaMuseSession,
	workspacePath string,
	data []byte,
	mimeType string,
	scopeKey string,
	sourceRefType string,
	sourceRefID string,
) (*MuseWorkspaceWriteResult, error) {
	if sess == nil {
		return nil, errors.New("nil meta muse session")
	}
	normPath := normalizeMuseWorkspacePath(workspacePath, "")
	if normPath == "" {
		return nil, errors.New("empty workspace path")
	}
	sum := sha256.Sum256(data)
	hashHex := hex.EncodeToString(sum[:])

	caps := p.GetAccountCapabilities(sess.SessionID)
	if caps.FSWrite != MuseCapUnsupported {
		err := p.getChatTransport().WriteWorkspaceFile(ctx, sess, normPath, data, mimeType)
		if err == nil {
			p.updateAccountCapability(sess.SessionID, func(c *MuseProtocolCapabilities) {
				c.FSWrite = MuseCapSupported
			})
			if store := p.getMuseStore(); store != nil {
				vaultAssetID := ""
				if sourceRefType == "vault_asset" {
					vaultAssetID = strings.TrimSpace(sourceRefID)
				}
				_ = store.UpsertSyncCache(&db.MuseWorkspaceSyncCacheRecord{
					AccountID:     sess.SessionID,
					WorkspacePath: normPath,
					ScopeKey:      scopeKey,
					VaultAssetID:  vaultAssetID,
					SourceRefType: firstNonEmptyStr(sourceRefType, "inline"),
					SourceRefID:   sourceRefID,
					ContentHash:   hashHex,
					FileSize:      int64(len(data)),
					MimeType:      mimeType,
					SyncMethod:    MuseSyncMethodNoiseFSWrite,
					Status:        "synced",
				})
			}
			return &MuseWorkspaceWriteResult{
				WorkspacePath:  normPath,
				SandboxURI:     ToSandboxWorkspaceURI(normPath),
				SyncMethod:     MuseSyncMethodNoiseFSWrite,
				NeedsDOMUpload: false,
				ContentHash:    hashHex,
				BytesWritten:   int64(len(data)),
			}, nil
		}
		if IsUnsupportedMuseRPCError(err) {
			p.updateAccountCapability(sess.SessionID, func(c *MuseProtocolCapabilities) {
				c.FSWrite = MuseCapUnsupported
				c.LastDowngradeReason = "fs_write_unsupported: " + err.Error()
			})
			p.recordMuseAuditEvent(sess, "ADR-0028 L1->L3 协议降级：fs.write 不可用，自动切换为 DOM 上传 + 指令落盘模式", err.Error())
		} else {
			return &MuseWorkspaceWriteResult{
				WorkspacePath:  normPath,
				SandboxURI:     ToSandboxWorkspaceURI(normPath),
				SyncMethod:     MuseSyncMethodDOMUploadFallback,
				NeedsDOMUpload: true,
				FallbackNote:   err.Error(),
				ContentHash:    hashHex,
				BytesWritten:   int64(len(data)),
			}, nil
		}
	}

	return &MuseWorkspaceWriteResult{
		WorkspacePath:  normPath,
		SandboxURI:     ToSandboxWorkspaceURI(normPath),
		SyncMethod:     MuseSyncMethodDOMUploadFallback,
		NeedsDOMUpload: true,
		FallbackNote:   "fs.write unavailable, use DOM file upload and workspace path directive",
		ContentHash:    hashHex,
		BytesWritten:   int64(len(data)),
	}, nil
}

// ListWorkspaceFilesWithFallback 实现 L1 Noise-FS 目录列举 -> L3 虚拟目录树降级（合并 sync_cache + manifest + 绑定定稿路径）。
func (p *MetaMuseProvider) ListWorkspaceFilesWithFallback(
	ctx context.Context,
	sess *metaMuseSession,
	scopeKey string,
	workspaceDir string,
) (*MuseWorkspaceListResult, error) {
	if sess == nil {
		return nil, errors.New("nil meta muse session")
	}
	normDir := strings.TrimRight(normalizeMuseWorkspacePath(workspaceDir, ""), "/")
	if normDir == "" && strings.TrimSpace(scopeKey) != "" {
		sc := ResolveMuseScope(MuseScopeInput{ScopeKey: scopeKey})
		normDir = sc.WorkspaceDir
	}
	if normDir == "" {
		normDir = "/workspace"
	}

	manifestVersion := 0
	var manifestRec *db.MuseWorkspaceManifestRecord
	store := p.getMuseStore()
	if store != nil && strings.TrimSpace(scopeKey) != "" {
		if m, err := store.GetManifest(scopeKey); err == nil && m != nil {
			manifestRec = m
			manifestVersion = m.Version
		}
	}

	caps := p.GetAccountCapabilities(sess.SessionID)
	if caps.FSList != MuseCapUnsupported {
		files, err := p.getChatTransport().ListWorkspaceFiles(ctx, sess, normDir)
		if err == nil {
			p.updateAccountCapability(sess.SessionID, func(c *MuseProtocolCapabilities) {
				c.FSList = MuseCapSupported
			})
			for i := range files {
				files[i].Path = normalizeMuseWorkspacePath(files[i].Path, "")
				files[i].SandboxURI = ToSandboxWorkspaceURI(files[i].Path)
				if files[i].Name == "" {
					files[i].Name = path.Base(files[i].Path)
				}
				if files[i].Group == "" {
					files[i].Group = ClassifyMuseWorkspaceGroup(normDir, files[i].Path)
				}
				files[i].Synced = true
				if files[i].Source == "" {
					files[i].Source = MuseWorkspaceSourceNoiseFS
				}
			}
			// 用本地 sync_cache 补充 VaultAssetID 等元数据
			if store != nil {
				if cached, cErr := store.ListSyncCacheByWorkspaceDir(sess.SessionID, normDir); cErr == nil && len(cached) > 0 {
					byPath := make(map[string]db.MuseWorkspaceSyncCacheRecord, len(cached))
					for _, c := range cached {
						byPath[strings.ToLower(normalizeMuseWorkspacePath(c.WorkspacePath, ""))] = c
					}
					for i := range files {
						if c, ok := byPath[strings.ToLower(files[i].Path)]; ok && files[i].VaultAssetID == "" {
							files[i].VaultAssetID = c.VaultAssetID
						}
					}
				}
			}
			sortMuseWorkspaceFiles(files)
			return &MuseWorkspaceListResult{
				WorkspaceDir:    normDir,
				SandboxDir:      ToSandboxWorkspaceURI(normDir),
				Source:          MuseWorkspaceSourceNoiseFS,
				ProtocolLevel:   p.GetAccountCapabilities(sess.SessionID).EffectiveLevel(),
				ManifestVersion: manifestVersion,
				Files:           files,
			}, nil
		}
		if IsUnsupportedMuseRPCError(err) {
			p.updateAccountCapability(sess.SessionID, func(c *MuseProtocolCapabilities) {
				c.FSList = MuseCapUnsupported
				c.LastDowngradeReason = "fs_list_unsupported: " + err.Error()
			})
			p.recordMuseAuditEvent(sess, "ADR-0028 L1->L3 协议降级：fs.list 不可用，自动切换为虚拟 Workspace 目录树", err.Error())
		}
	}

	// L3 虚拟目录树降级：合并 muse_workspace_sync_cache + muse_workspace_manifests + 绑定定稿产物 + 历史消息视频
	fileByPath := make(map[string]MuseWorkspaceFile)
	addVirtual := func(f MuseWorkspaceFile) {
		np := normalizeMuseWorkspacePath(f.Path, "")
		if np == "" {
			return
		}
		key := strings.ToLower(np)
		f.Path = np
		f.SandboxURI = ToSandboxWorkspaceURI(np)
		if f.Name == "" {
			f.Name = path.Base(np)
		}
		if f.Group == "" {
			f.Group = ClassifyMuseWorkspaceGroup(normDir, np)
		}
		if existing, exists := fileByPath[key]; exists {
			if existing.Synced && !f.Synced {
				f.Synced = true
			}
			if f.Size == 0 {
				f.Size = existing.Size
			}
			if f.VaultAssetID == "" {
				f.VaultAssetID = existing.VaultAssetID
			}
			if f.LocalURL == "" {
				f.LocalURL = existing.LocalURL
			}
		}
		fileByPath[key] = f
	}

	// 1) manifest.md 本地真源
	if manifestRec != nil {
		addVirtual(MuseWorkspaceFile{
			Path:   manifestRec.ManifestPath,
			Name:   "manifest.md",
			Group:  "manifest",
			Size:   int64(len(manifestRec.ContentMD)),
			Synced: false,
			Source: "manifest_db",
		})
		if strings.TrimSpace(manifestRec.StructuredJSON) != "" {
			var md MuseManifestData
			if json.Unmarshal([]byte(manifestRec.StructuredJSON), &md) == nil {
				for _, r := range md.Refs {
					addVirtual(MuseWorkspaceFile{
						Path:         r.WorkspaceURI,
						Group:        "refs",
						VaultAssetID: r.VaultAssetID,
						Synced:       false,
						Source:       "manifest_db",
					})
				}
				for _, fin := range md.Finals {
					addVirtual(MuseWorkspaceFile{
						Path:   fin.WorkspaceURI,
						Group:  "finals",
						Synced: false,
						Source: "manifest_db",
					})
				}
			}
		}
	}

	// 2) muse_workspace_sync_cache（该账号已同步/待同步缓存）
	if store != nil {
		cached, _ := store.ListSyncCacheByWorkspaceDir(sess.SessionID, normDir)
		for _, c := range cached {
			var modMs int64
			if c.SyncedAt != nil {
				modMs = c.SyncedAt.UnixMilli()
			} else {
				modMs = c.UpdatedAt.UnixMilli()
			}
			addVirtual(MuseWorkspaceFile{
				Path:         c.WorkspacePath,
				Size:         c.FileSize,
				ModTimeMs:    modMs,
				Synced:       c.Status == "synced",
				VaultAssetID: c.VaultAssetID,
				Source:       "sync_cache",
			})
		}

		// 3) 作用域内已定稿的旁聊 ConfirmedPath
		if strings.TrimSpace(scopeKey) != "" {
			bindings, _ := store.ListBindings(db.MuseBindingFilter{
				ScopeKey:        scopeKey,
				IncludeArchived: true,
			})
			for _, b := range bindings {
				if strings.TrimSpace(b.ConfirmedPath) != "" {
					addVirtual(MuseWorkspaceFile{
						Path:   b.ConfirmedPath,
						Group:  "finals",
						Synced: b.AccountID == sess.SessionID,
						Source: "binding_confirmed",
					})
				}
			}
		}
	}

	outFiles := make([]MuseWorkspaceFile, 0, len(fileByPath))
	for _, f := range fileByPath {
		outFiles = append(outFiles, f)
	}
	sortMuseWorkspaceFiles(outFiles)

	return &MuseWorkspaceListResult{
		WorkspaceDir:    normDir,
		SandboxDir:      ToSandboxWorkspaceURI(normDir),
		Source:          MuseWorkspaceSourceVirtualCache,
		ProtocolLevel:   p.GetAccountCapabilities(sess.SessionID).EffectiveLevel(),
		ManifestVersion: manifestVersion,
		Files:           outFiles,
	}, nil
}

func sortMuseWorkspaceFiles(files []MuseWorkspaceFile) {
	groupRank := map[string]int{
		"manifest": 0,
		"refs":     1,
		"finals":   2,
		"shots":    3,
		"takes":    4,
		"other":    5,
	}
	sort.SliceStable(files, func(i, j int) bool {
		ri, okI := groupRank[files[i].Group]
		if !okI {
			ri = 9
		}
		rj, okJ := groupRank[files[j].Group]
		if !okJ {
			rj = 9
		}
		if ri != rj {
			return ri < rj
		}
		return files[i].Path < files[j].Path
	})
}
