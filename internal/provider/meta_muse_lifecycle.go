package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/db"
)

// ADR-0028 §6.2 默认主聊 Rollover 与旁聊防膨胀阈值。
const (
	DefaultMasterRolloverMaxMessages = 40
	DefaultMasterRolloverMaxSeq      = 120
	DefaultMasterRolloverMaxShots    = 12
	DefaultMasterRolloverMaxAgeDays  = 7
	DefaultSideChatMaxTurnsHint      = 10
	DefaultSideChatMaxMessagesHint   = 24
)

// MuseRolloverConfig 描述主聊自动 Rollover 硬阈值与旁聊轮次建议阈值（可通过 system_setting_records 覆盖）。
type MuseRolloverConfig struct {
	MaxMessages         int `json:"max_messages"`
	MaxSeq              int `json:"max_seq"`
	MaxShots            int `json:"max_shots"`
	MaxAgeDays          int `json:"max_age_days"`
	SideChatMaxTurns    int `json:"sidechat_max_turns_hint"`
	SideChatMaxMessages int `json:"sidechat_max_messages_hint"`
}

// DefaultMuseRolloverConfig 返回内建默认 Rollover 阈值配置。
func DefaultMuseRolloverConfig() MuseRolloverConfig {
	return MuseRolloverConfig{
		MaxMessages:         DefaultMasterRolloverMaxMessages,
		MaxSeq:              DefaultMasterRolloverMaxSeq,
		MaxShots:            DefaultMasterRolloverMaxShots,
		MaxAgeDays:          DefaultMasterRolloverMaxAgeDays,
		SideChatMaxTurns:    DefaultSideChatMaxTurnsHint,
		SideChatMaxMessages: DefaultSideChatMaxMessagesHint,
	}
}

// EvaluateMasterRolloverReason 根据四项硬阈值判定主聊是否必须触发自动 Rollover；未触发返回空串。
func EvaluateMasterRolloverReason(binding *db.MuseSessionBindingRecord, cfg MuseRolloverConfig, now time.Time) string {
	if binding == nil || binding.Role != MuseRoleMaster || binding.Status != "active" {
		return ""
	}
	if cfg.MaxMessages > 0 && binding.MessageCount >= cfg.MaxMessages {
		return "rollover_msgs"
	}
	if cfg.MaxSeq > 0 && binding.LastSeq >= int64(cfg.MaxSeq) {
		return "rollover_seq"
	}
	if cfg.MaxShots > 0 && binding.ShotCount >= cfg.MaxShots {
		return "rollover_shots"
	}
	if cfg.MaxAgeDays > 0 && !binding.CreatedAt.IsZero() {
		if now.IsZero() {
			now = time.Now().UTC()
		}
		if now.Sub(binding.CreatedAt) >= time.Duration(cfg.MaxAgeDays)*24*time.Hour {
			return "rollover_age"
		}
	}
	return ""
}

// ShouldSuggestFreshSideChat 判断单条活跃旁聊是否超过建议微调轮次/消息数。
func ShouldSuggestFreshSideChat(binding *db.MuseSessionBindingRecord, cfg MuseRolloverConfig) bool {
	if binding == nil || binding.Role != MuseRoleSideChat || binding.Status != "active" {
		return false
	}
	maxMsgs := cfg.SideChatMaxMessages
	if maxMsgs <= 0 && cfg.SideChatMaxTurns > 0 {
		maxMsgs = cfg.SideChatMaxTurns * 2
	}
	if maxMsgs > 0 && binding.MessageCount >= maxMsgs {
		return true
	}
	if cfg.SideChatMaxTurns > 0 && binding.MessageCount >= cfg.SideChatMaxTurns*2 {
		return true
	}
	return false
}

// ─── Lifecycle Request / Response DTOs ───────────────────────────────────────

// MuseCreateSideChatRequest 描述一键创建干净旁聊的请求参数（供 Admin API / PR 2 / PR 3 调用）。
type MuseCreateSideChatRequest struct {
	ScopeType             string   `json:"scope_type,omitempty"`
	ScopeKey              string   `json:"scope_key,omitempty"`
	SeriesID              string   `json:"series_id,omitempty"`
	ProjectID             string   `json:"project_id,omitempty"`
	ProjectTitle          string   `json:"project_title,omitempty"`
	EpisodeID             string   `json:"episode_id,omitempty"`
	EpisodeNumber         int      `json:"episode_number,omitempty"`
	ShotID                string   `json:"shot_id,omitempty"`
	BatchID               string   `json:"batch_id,omitempty"`
	RootTaskID            string   `json:"root_task_id,omitempty"`
	ParentTaskID          string   `json:"parent_task_id,omitempty"`
	Title                 string   `json:"title,omitempty"`
	WorkspaceDir          string   `json:"workspace_dir,omitempty"`
	WorkspaceRefs         []string `json:"workspace_refs,omitempty"`
	RequiredVaultAssetIDs []string `json:"required_vault_asset_ids,omitempty"`
	SeedVideoPath         string   `json:"seed_video_path,omitempty"`
	ForceNew              bool     `json:"force_new,omitempty"`
}

// MuseCreateSideChatResult 描述创建/获取旁聊后的完整结果。
type MuseCreateSideChatResult struct {
	Binding              *db.MuseSessionBindingRecord `json:"binding"`
	Master               *db.MuseSessionBindingRecord `json:"master,omitempty"`
	Session              MuseChatSession              `json:"session"`
	ProtocolMode         string                       `json:"protocol_mode"`
	ProtocolLevel        string                       `json:"protocol_level"`
	ManifestPath         string                       `json:"manifest_path"`
	ManifestVersion      int                          `json:"manifest_version"`
	SeedWorkspaceRefs    []string                     `json:"seed_workspace_refs,omitempty"`
	SyncedFiles          []string                     `json:"synced_files,omitempty"`
	SuggestFreshSideChat bool                         `json:"suggest_fresh_sidechat,omitempty"`
	ReusedExisting       bool                         `json:"reused_existing,omitempty"`
}

// MuseConfirmBindingRequest 描述旁聊定稿并自动归档的请求参数。
type MuseConfirmBindingRequest struct {
	BindingID       string `json:"binding_id,omitempty"`
	ScopeKey        string `json:"scope_key,omitempty"`
	SeriesID        string `json:"series_id,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	EpisodeID       string `json:"episode_id,omitempty"`
	ShotID          string `json:"shot_id,omitempty"`
	BatchID         string `json:"batch_id,omitempty"`
	RootTaskID      string `json:"root_task_id,omitempty"`
	ConfirmedTaskID string `json:"confirmed_task_id,omitempty"`
	SourceVideoPath string `json:"source_video_path,omitempty"`
	DurationSec     int    `json:"duration_sec,omitempty"`
	Note            string `json:"note,omitempty"`
	WriteBackFinal  bool   `json:"write_back_final"`
	ArchiveSideChat bool   `json:"archive_sidechat"`
}

// MuseConfirmBindingResult 描述旁聊定稿与自动归档/主聊 Rollover 联动结果。
type MuseConfirmBindingResult struct {
	Binding            *db.MuseSessionBindingRecord `json:"binding,omitempty"`
	Archived           bool                         `json:"archived"`
	UpstreamArchived   bool                         `json:"upstream_archived"`
	FinalWorkspacePath string                       `json:"final_workspace_path,omitempty"`
	ManifestVersion    int                          `json:"manifest_version,omitempty"`
	MasterRolledOver   bool                         `json:"master_rolled_over,omitempty"`
	NewMasterBindingID string                       `json:"new_master_binding_id,omitempty"`
}

// MuseRolloverResult 描述主聊 Rollover（自动或手动）的结果。
type MuseRolloverResult struct {
	OldBinding      *db.MuseSessionBindingRecord `json:"old_binding"`
	NewBinding      *db.MuseSessionBindingRecord `json:"new_binding"`
	Reason          string                       `json:"reason"`
	ManifestVersion int                          `json:"manifest_version"`
}

// MuseBindingsQueryResult 描述查询某作用域主聊、Rollover 链与旁聊列表的响应。
type MuseBindingsQueryResult struct {
	ScopeKey        string                        `json:"scope_key,omitempty"`
	WorkspaceDir    string                        `json:"workspace_dir,omitempty"`
	Master          *db.MuseSessionBindingRecord  `json:"master,omitempty"`
	RolloverChain   []db.MuseSessionBindingRecord `json:"rollover_chain"`
	SideChats       []db.MuseSessionBindingRecord `json:"sidechats"`
	ProtocolMode    string                        `json:"protocol_mode"`
	ProtocolLevel   string                        `json:"protocol_level"`
	ManifestVersion int                           `json:"manifest_version"`
	RolloverConfig  MuseRolloverConfig            `json:"rollover_config"`
}

// ─── MuseSessionManager ──────────────────────────────────────────────────────

// MuseSessionManager 负责管理 ADR-0028 主聊自动 Rollover、旁聊全生命周期、作用域互斥与 manifest.md 渲染落盘。
type MuseSessionManager struct {
	provider   *MetaMuseProvider
	store      *db.MuseStore
	cfgMu      sync.RWMutex
	cfgOver    *MuseRolloverConfig
	nowFn      func() time.Time
	syncArch   bool // 测试可置 true 以同步执行旧主聊上游归档
	scopeMu    sync.Mutex
	scopeLocks map[string]*sync.Mutex
}

// NewMuseSessionManager 创建绑定到 MetaMuseProvider 的生命周期管理器。
func NewMuseSessionManager(p *MetaMuseProvider, store *db.MuseStore) *MuseSessionManager {
	return &MuseSessionManager{
		provider:   p,
		store:      store,
		nowFn:      func() time.Time { return time.Now().UTC() },
		scopeLocks: make(map[string]*sync.Mutex),
	}
}

func (m *MuseSessionManager) getStore() *db.MuseStore {
	if m != nil && m.store != nil {
		return m.store
	}
	if m != nil && m.provider != nil {
		return m.provider.getMuseStore()
	}
	return db.NewMuseStore(nil)
}

func (m *MuseSessionManager) now() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn().UTC()
	}
	return time.Now().UTC()
}

// SetRolloverConfigOverride 在运行期或单元测试中显式覆盖 Rollover 阈值。
func (m *MuseSessionManager) SetRolloverConfigOverride(cfg *MuseRolloverConfig) {
	m.cfgMu.Lock()
	if cfg == nil {
		m.cfgOver = nil
	} else {
		cp := *cfg
		m.cfgOver = &cp
	}
	m.cfgMu.Unlock()
}

// RolloverConfig 读取生效的主聊 Rollover 阈值配置（显式覆盖 > system_setting_records > 内建默认值）。
func (m *MuseSessionManager) RolloverConfig() MuseRolloverConfig {
	m.cfgMu.RLock()
	if m.cfgOver != nil {
		cp := *m.cfgOver
		m.cfgMu.RUnlock()
		return cp
	}
	m.cfgMu.RUnlock()

	cfg := DefaultMuseRolloverConfig()
	if gormDB := db.GetDB(); gormDB != nil {
		keys := []string{
			"muse.master_rollover.max_messages",
			"muse.master_rollover.max_seq",
			"muse.master_rollover.max_shots",
			"muse.master_rollover.max_age_days",
			"muse.sidechat.max_turns_hint",
			"muse.sidechat.max_messages_hint",
		}
		var recs []db.SystemSettingRecord
		if err := gormDB.Where("scope = ? AND key IN ?", "global", keys).Find(&recs).Error; err == nil {
			for _, r := range recs {
				val, err := strconv.Atoi(strings.TrimSpace(r.Value))
				if err != nil || val <= 0 {
					continue
				}
				switch r.Key {
				case "muse.master_rollover.max_messages":
					cfg.MaxMessages = val
				case "muse.master_rollover.max_seq":
					cfg.MaxSeq = val
				case "muse.master_rollover.max_shots":
					cfg.MaxShots = val
				case "muse.master_rollover.max_age_days":
					cfg.MaxAgeDays = val
				case "muse.sidechat.max_turns_hint":
					cfg.SideChatMaxTurns = val
				case "muse.sidechat.max_messages_hint":
					cfg.SideChatMaxMessages = val
				}
			}
		}
	}
	return cfg
}

func (m *MuseSessionManager) lockScope(scopeKey string) func() {
	key := strings.TrimSpace(scopeKey)
	if key == "" {
		key = "_global"
	}
	m.scopeMu.Lock()
	if m.scopeLocks == nil {
		m.scopeLocks = make(map[string]*sync.Mutex)
	}
	lk, ok := m.scopeLocks[key]
	if !ok {
		lk = &sync.Mutex{}
		m.scopeLocks[key] = lk
	}
	m.scopeMu.Unlock()
	lk.Lock()
	return lk.Unlock
}

// EnsureManifestPersistedAndSynced 生成/更新精简 manifest.md（≤1500 字符），落库真源并尽力同步到目标账号 Workspace（L1/L3）。
func (m *MuseSessionManager) EnsureManifestPersistedAndSynced(
	ctx context.Context,
	scope MuseScope,
	acct *metaMuseSession,
	mutate func(data *MuseManifestData),
) (*db.MuseWorkspaceManifestRecord, *MuseWorkspaceWriteResult, error) {
	store := m.getStore()
	if store == nil {
		return nil, nil, errors.New("muse store unavailable")
	}

	var data MuseManifestData
	nextVersion := 1
	existing, err := store.GetManifest(scope.ScopeKey)
	if err == nil && existing != nil {
		nextVersion = existing.Version
		if strings.TrimSpace(existing.StructuredJSON) != "" {
			_ = json.Unmarshal([]byte(existing.StructuredJSON), &data)
		}
	}
	if data.ScopeKey == "" {
		data.ScopeKey = scope.ScopeKey
	}
	if data.ScopeType == "" {
		data.ScopeType = scope.ScopeType
	}
	if data.Title == "" && scope.Title != "" {
		data.Title = scope.Title
	}

	semanticDigest := func(d MuseManifestData) string {
		d.Version = 0
		d.UpdatedAt = time.Time{}
		b, _ := json.Marshal(d)
		return string(b)
	}
	prevSemantic := semanticDigest(data)
	if existing == nil || data.UpdatedAt.IsZero() {
		data.UpdatedAt = m.now()
	}

	if mutate != nil {
		mutate(&data)
		if existing != nil && semanticDigest(data) != prevSemantic {
			nextVersion = existing.Version + 1
			data.UpdatedAt = m.now()
		}
	}
	data.Version = nextVersion
	var renderedMD, contentHash string
	if existing != nil && semanticDigest(data) == prevSemantic && existing.ContentMD != "" && existing.ContentHash != "" {
		renderedMD = existing.ContentMD
		contentHash = existing.ContentHash
	} else {
		renderedMD, contentHash = RenderMuseManifestMD(data)
	}
	structBytes, _ := json.Marshal(data)

	saved, changed, upErr := store.UpsertManifest(&db.MuseWorkspaceManifestRecord{
		ScopeKey:       scope.ScopeKey,
		ScopeType:      scope.ScopeType,
		WorkspaceDir:   scope.WorkspaceDir,
		ManifestPath:   scope.ManifestPath,
		Version:        nextVersion,
		ContentHash:    contentHash,
		ContentMD:      renderedMD,
		StructuredJSON: string(structBytes),
	})
	if upErr != nil {
		return nil, nil, upErr
	}
	// 如果版本号被 UpsertManifest 修正，重新渲染标题中的 v{version} 保持一致
	if saved.Version != data.Version {
		data.Version = saved.Version
		renderedMD, contentHash = RenderMuseManifestMD(data)
		structBytes, _ = json.Marshal(data)
		saved.ContentMD = renderedMD
		saved.ContentHash = contentHash
		saved.StructuredJSON = string(structBytes)
		if g := db.GetDB(); g != nil {
			_ = g.Save(saved).Error
		}
	}

	var writeRes *MuseWorkspaceWriteResult
	if acct != nil && m.provider != nil {
		needWrite := changed
		if !needWrite {
			cached, cErr := store.ListSyncCacheByAccountAndPaths(acct.SessionID, []string{scope.ManifestPath})
			if cErr != nil || len(cached) == 0 || cached[0].ContentHash != saved.ContentHash || cached[0].Status != "synced" {
				needWrite = true
			}
		}
		if needWrite {
			if syncer := m.provider.GetSyncer(); syncer != nil {
				writeRes, _ = syncer.WriteBytesWithSingleflight(
					ctx, acct, scope.ManifestPath, []byte(saved.ContentMD), "text/markdown",
					scope.ScopeKey, "manifest", scope.ScopeKey, saved.ContentHash,
				)
			} else {
				writeRes, _ = m.provider.WriteWorkspaceFileWithFallback(
					ctx, acct, scope.ManifestPath, []byte(saved.ContentMD), "text/markdown",
					scope.ScopeKey, "manifest", scope.ScopeKey,
				)
			}
		}
	}
	return saved, writeRes, nil
}

// EnsureActiveMaster 获取或创建指定作用域的活跃主聊；若当前主聊触及任意 Rollover 硬阈值，则原子自动滚动至新一代主聊。
func (m *MuseSessionManager) EnsureActiveMaster(
	ctx context.Context,
	scope MuseScope,
	acct *metaMuseSession,
) (*db.MuseSessionBindingRecord, bool, error) {
	if acct == nil {
		return nil, false, errors.New("nil meta muse account")
	}
	unlock := m.lockScope(scope.ScopeKey)
	defer unlock()
	return m.ensureActiveMasterLocked(ctx, scope, acct)
}

func (m *MuseSessionManager) ensureActiveMasterLocked(
	ctx context.Context,
	scope MuseScope,
	acct *metaMuseSession,
) (*db.MuseSessionBindingRecord, bool, error) {
	store := m.getStore()
	if store == nil {
		return nil, false, errors.New("muse store unavailable")
	}
	cur, err := store.FindActiveMaster(scope.ScopeKey, acct.SessionID)
	if err != nil {
		return nil, false, err
	}
	if cur != nil {
		reason := EvaluateMasterRolloverReason(cur, m.RolloverConfig(), m.now())
		if reason == "" {
			return cur, false, nil
		}
		rolled, rErr := m.rolloverMasterLocked(ctx, scope, acct, cur, reason)
		if rErr != nil {
			return nil, false, rErr
		}
		return rolled.NewBinding, true, nil
	}
	fresh, fErr := m.createFreshMasterLocked(ctx, scope, acct)
	return fresh, false, fErr
}

func (m *MuseSessionManager) createFreshMasterLocked(
	ctx context.Context,
	scope MuseScope,
	acct *metaMuseSession,
) (*db.MuseSessionBindingRecord, error) {
	store := m.getStore()
	manifest, _, err := m.EnsureManifestPersistedAndSynced(ctx, scope, acct, nil)
	if err != nil {
		return nil, err
	}

	title := fmt.Sprintf("[%s] %s · Master #1", scope.ShortTag(), scope.DisplayTitle())
	createdSess, protoMode, err := m.provider.CreateSessionWithFallback(ctx, acct, MuseCreateSessionRequest{
		Kind:         MuseRoleMaster,
		Title:        title,
		WorkspaceDir: scope.WorkspaceDir,
		IsSideChat:   false,
	})
	if err != nil {
		return nil, err
	}

	now := m.now()
	bindingID := db.NewMuseBindingID()
	rec := &db.MuseSessionBindingRecord{
		ID:                bindingID,
		ScopeType:         scope.ScopeType,
		ScopeKey:          scope.ScopeKey,
		SeriesID:          scope.SeriesID,
		ProjectID:         scope.ProjectID,
		EpisodeID:         scope.EpisodeID,
		BatchID:           scope.BatchID,
		RootTaskID:        scope.RootTaskID,
		Role:              MuseRoleMaster,
		ProtocolMode:      protoMode,
		Status:            "active",
		AccountID:         acct.SessionID,
		AccountEmail:      acct.Email,
		UpstreamSessionID: createdSess.SessionID,
		Title:             title,
		WorkspaceDir:      scope.WorkspaceDir,
		ManifestVersion:   manifest.Version,
		RootBindingID:     bindingID,
		Generation:        1,
		CreatedAt:         now,
		UpdatedAt:         now,
		LastActivityAt:    &now,
	}
	if err := store.CreateBinding(rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func (m *MuseSessionManager) rolloverMasterLocked(
	ctx context.Context,
	scope MuseScope,
	acct *metaMuseSession,
	oldMaster *db.MuseSessionBindingRecord,
	reason string,
) (*MuseRolloverResult, error) {
	store := m.getStore()
	if oldMaster == nil {
		return nil, errors.New("nil old master binding")
	}

	// 1. 刷新并同步最新 manifest.md 到目标账号 Workspace
	manifest, _, err := m.EnsureManifestPersistedAndSynced(ctx, scope, acct, nil)
	if err != nil {
		return nil, err
	}

	// 2. 通过 L1/L2/L4 降级传输层创建新一代主聊（仅承载最新 manifest.md，不搬运旧聊天流水）
	newGen := oldMaster.Generation + 1
	title := fmt.Sprintf("[%s] %s · Master #%d", scope.ShortTag(), scope.DisplayTitle(), newGen)
	createdSess, protoMode, err := m.provider.CreateSessionWithFallback(ctx, acct, MuseCreateSessionRequest{
		Kind:         MuseRoleMaster,
		Title:        title,
		WorkspaceDir: scope.WorkspaceDir,
		IsSideChat:   false,
	})
	if err != nil {
		return nil, err
	}

	now := m.now()
	rootID := firstNonEmptyStr(oldMaster.RootBindingID, oldMaster.ID)
	newRec := &db.MuseSessionBindingRecord{
		ID:                db.NewMuseBindingID(),
		ScopeType:         scope.ScopeType,
		ScopeKey:          scope.ScopeKey,
		SeriesID:          firstNonEmptyStr(scope.SeriesID, oldMaster.SeriesID),
		ProjectID:         firstNonEmptyStr(scope.ProjectID, oldMaster.ProjectID),
		EpisodeID:         firstNonEmptyStr(scope.EpisodeID, oldMaster.EpisodeID),
		BatchID:           firstNonEmptyStr(scope.BatchID, oldMaster.BatchID),
		RootTaskID:        firstNonEmptyStr(scope.RootTaskID, oldMaster.RootTaskID),
		Role:              MuseRoleMaster,
		ProtocolMode:      protoMode,
		Status:            "active",
		AccountID:         acct.SessionID,
		AccountEmail:      acct.Email,
		UpstreamSessionID: createdSess.SessionID,
		Title:             title,
		WorkspaceDir:      scope.WorkspaceDir,
		ManifestVersion:   manifest.Version,
		RootBindingID:     rootID,
		PrevBindingID:     oldMaster.ID,
		Generation:        newGen,
		CreatedAt:         now,
		UpdatedAt:         now,
		LastActivityAt:    &now,
	}

	if err := store.CommitMasterRolloverTx(oldMaster, newRec, firstNonEmptyStr(reason, "manual")); err != nil {
		return nil, err
	}

	m.provider.recordMuseAuditEvent(acct, fmt.Sprintf("ADR-0028 主聊自动 Rollover: scope=%s gen=%d->%d reason=%s manifest=v%d",
		scope.ScopeKey, oldMaster.Generation, newRec.Generation, reason, manifest.Version), "")

	// 3. 尽力归档旧上游主聊会话（异步或测试同步，不阻塞主流程）
	archiveOld := func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		m.provider.ArchiveSessionWithFallback(bgCtx, acct, oldMaster.UpstreamSessionID)
	}
	if m.syncArch {
		archiveOld()
	} else {
		go archiveOld()
	}

	return &MuseRolloverResult{
		OldBinding:      oldMaster,
		NewBinding:      newRec,
		Reason:          firstNonEmptyStr(reason, "manual"),
		ManifestVersion: manifest.Version,
	}, nil
}

// RolloverMasterByID 手动触发指定主聊绑定的 Rollover（供运维/调试与 Admin API 调用）。
func (m *MuseSessionManager) RolloverMasterByID(
	ctx context.Context,
	acct *metaMuseSession,
	bindingID string,
	reason string,
) (*MuseRolloverResult, error) {
	store := m.getStore()
	if store == nil {
		return nil, errors.New("muse store unavailable")
	}
	oldMaster, err := store.GetBindingByID(bindingID)
	if err != nil {
		return nil, fmt.Errorf("未找到主聊绑定 %s: %w", bindingID, err)
	}
	if oldMaster.Role != MuseRoleMaster {
		return nil, errors.New("仅主聊（master）绑定支持执行 Rollover")
	}
	if oldMaster.Status != "active" {
		return nil, fmt.Errorf("主聊绑定当前状态为 %s，无法重复 Rollover", oldMaster.Status)
	}
	scope := ResolveMuseScope(MuseScopeInput{
		ScopeType:    oldMaster.ScopeType,
		ScopeKey:     oldMaster.ScopeKey,
		SeriesID:     oldMaster.SeriesID,
		ProjectID:    oldMaster.ProjectID,
		EpisodeID:    oldMaster.EpisodeID,
		BatchID:      oldMaster.BatchID,
		RootTaskID:   oldMaster.RootTaskID,
		WorkspaceDir: oldMaster.WorkspaceDir,
	})
	unlock := m.lockScope(scope.ScopeKey)
	defer unlock()

	// 重新读取最新态防并发双滚
	freshOld, err := store.GetBindingByID(bindingID)
	if err != nil {
		return nil, err
	}
	if freshOld.Status != "active" {
		return nil, fmt.Errorf("主聊绑定已非 active 状态 (%s)", freshOld.Status)
	}
	return m.rolloverMasterLocked(ctx, scope, acct, freshOld, firstNonEmptyStr(reason, "manual"))
}

// CreateCleanSideChat 为单镜头/单条视频微调创建（或非 ForceNew 时复用活跃的）干净旁聊。
// 核心不变量：
//   - 若上一轮旁聊已定稿归档或 ForceNew=true，绝不重开旧旁聊，必开 Gen+1 新干净旁聊；
//   - 新旁聊仅载入「上轮定稿 finals/ 路径 + 最新 manifest.md + 显式 workspace_refs」，上下文恒定 O(1)。
func (m *MuseSessionManager) CreateCleanSideChat(
	ctx context.Context,
	acct *metaMuseSession,
	req MuseCreateSideChatRequest,
) (*MuseCreateSideChatResult, error) {
	if acct == nil {
		return nil, errors.New("nil meta muse account")
	}
	store := m.getStore()
	if store == nil {
		return nil, errors.New("muse store unavailable")
	}

	scope := ResolveMuseScope(MuseScopeInput{
		ScopeType:     req.ScopeType,
		ScopeKey:      req.ScopeKey,
		SeriesID:      req.SeriesID,
		ProjectID:     req.ProjectID,
		ProjectTitle:  req.ProjectTitle,
		EpisodeID:     req.EpisodeID,
		EpisodeNumber: req.EpisodeNumber,
		ShotID:        req.ShotID,
		BatchID:       req.BatchID,
		RootTaskID:    firstNonEmptyStr(req.RootTaskID, req.ParentTaskID),
		WorkspaceDir:  req.WorkspaceDir,
	})

	unlock := m.lockScope(scope.ScopeKey)
	defer unlock()

	master, _, err := m.ensureActiveMasterLocked(ctx, scope, acct)
	if err != nil {
		return nil, err
	}

	var syncedFiles []string
	resolvedRefs := append([]string(nil), req.WorkspaceRefs...)
	if (len(req.RequiredVaultAssetIDs) > 0 || len(req.WorkspaceRefs) > 0) && m.provider != nil {
		if syncer := m.provider.GetSyncer(); syncer != nil {
			if syncRes, sErr := syncer.SyncAssetsToAccount(ctx, acct, MuseSyncRequest{
				ScopeType:     scope.ScopeType,
				ScopeKey:      scope.ScopeKey,
				SeriesID:      scope.SeriesID,
				ProjectID:     scope.ProjectID,
				ProjectTitle:  scope.Title,
				EpisodeID:     scope.EpisodeID,
				EpisodeNumber: req.EpisodeNumber,
				BatchID:       scope.BatchID,
				RootTaskID:    scope.RootTaskID,
				WorkspaceDir:  scope.WorkspaceDir,
				VaultAssetIDs: req.RequiredVaultAssetIDs,
				WorkspaceRefs: req.WorkspaceRefs,
			}); sErr == nil && syncRes != nil {
				if len(syncRes.ResolvedRefs) > 0 {
					resolvedRefs = syncRes.ResolvedRefs
				}
				for _, sf := range syncRes.Synced {
					if sf.SandboxURI != "" {
						syncedFiles = append(syncedFiles, sf.SandboxURI)
					}
				}
				CleanupMuseFallbackUploads(syncRes.FallbackUploads)
			}
		}
	}

	manifest, writeRes, err := m.EnsureManifestPersistedAndSynced(ctx, scope, acct, nil)
	if err != nil {
		return nil, err
	}

	// 检查同镜头/同根任务的历史旁聊
	prevSideChat, _ := store.FindLatestSideChat(scope.ScopeKey, acct.SessionID, scope.ShotID, scope.RootTaskID, false)
	if !req.ForceNew && prevSideChat != nil && prevSideChat.Status == "active" {
		seedRefs := buildSideChatSeedRefs(scope.ManifestPath, req.SeedVideoPath, resolvedRefs)
		return &MuseCreateSideChatResult{
			Binding:              prevSideChat,
			Master:               master,
			Session:              MuseChatSession{SessionID: prevSideChat.UpstreamSessionID, Title: prevSideChat.Title, IsThread: true, CanSendMessages: true},
			ProtocolMode:         prevSideChat.ProtocolMode,
			ProtocolLevel:        m.provider.GetAccountCapabilities(acct.SessionID).EffectiveLevel(),
			ManifestPath:         scope.ManifestPath,
			ManifestVersion:      manifest.Version,
			SeedWorkspaceRefs:    seedRefs,
			SyncedFiles:          syncedFiles,
			SuggestFreshSideChat: ShouldSuggestFreshSideChat(prevSideChat, m.RolloverConfig()),
			ReusedExisting:       true,
		}, nil
	}

	gen := 1
	prevID := ""
	rootID := ""
	seedVideo := strings.TrimSpace(req.SeedVideoPath)
	if prevSideChat != nil {
		gen = prevSideChat.Generation + 1
		prevID = prevSideChat.ID
		rootID = firstNonEmptyStr(prevSideChat.RootBindingID, prevSideChat.ID)
		// 定稿后再改：自动继承上一轮定稿写入 finals/ 的产物路径（绝不搬运旧聊天记录）
		if seedVideo == "" && strings.TrimSpace(prevSideChat.ConfirmedPath) != "" {
			seedVideo = strings.TrimSpace(prevSideChat.ConfirmedPath)
		}
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		itemTag := firstNonEmptyStr(scope.ShotID, scope.RootTaskID, "clip")
		title = fmt.Sprintf("[%s] %s · SideChat #%d", scope.ShortTag(), itemTag, gen)
	}

	createdSess, protoMode, err := m.provider.CreateSessionWithFallback(ctx, acct, MuseCreateSessionRequest{
		Kind:            MuseRoleSideChat,
		Title:           title,
		ParentSessionID: master.UpstreamSessionID,
		WorkspaceDir:    scope.WorkspaceDir,
		IsSideChat:      true,
	})
	if err != nil {
		return nil, err
	}

	// 构造干净冷启动上下文引用清单：仅含 manifest.md + 定稿路径 + 显式引用
	seedRefs := buildSideChatSeedRefs(scope.ManifestPath, seedVideo, resolvedRefs)
	metaPayload, _ := json.Marshal(map[string]any{
		"seed_workspace_refs": seedRefs,
		"seed_video_path":     ToSandboxWorkspaceURI(seedVideo),
		"clean_restart":       prevSideChat != nil,
	})

	now := m.now()
	bindingID := db.NewMuseBindingID()
	if rootID == "" {
		rootID = bindingID
	}
	rec := &db.MuseSessionBindingRecord{
		ID:                bindingID,
		ScopeType:         scope.ScopeType,
		ScopeKey:          scope.ScopeKey,
		SeriesID:          scope.SeriesID,
		ProjectID:         scope.ProjectID,
		EpisodeID:         scope.EpisodeID,
		ShotID:            scope.ShotID,
		BatchID:           scope.BatchID,
		RootTaskID:        scope.RootTaskID,
		Role:              MuseRoleSideChat,
		ProtocolMode:      protoMode,
		Status:            "active",
		AccountID:         acct.SessionID,
		AccountEmail:      acct.Email,
		UpstreamSessionID: createdSess.SessionID,
		Title:             title,
		WorkspaceDir:      scope.WorkspaceDir,
		ManifestVersion:   manifest.Version,
		MasterBindingID:   master.ID,
		RootBindingID:     rootID,
		PrevBindingID:     prevID,
		Generation:        gen,
		MetaJSON:          string(metaPayload),
		CreatedAt:         now,
		UpdatedAt:         now,
		LastActivityAt:    &now,
	}
	if err := store.CreateBinding(rec); err != nil {
		return nil, err
	}

	if writeRes != nil && !writeRes.NeedsDOMUpload && writeRes.SandboxURI != "" {
		already := false
		for _, sf := range syncedFiles {
			if strings.EqualFold(sf, writeRes.SandboxURI) {
				already = true
				break
			}
		}
		if !already {
			syncedFiles = append(syncedFiles, writeRes.SandboxURI)
		}
	}

	return &MuseCreateSideChatResult{
		Binding:           rec,
		Master:            master,
		Session:           createdSess,
		ProtocolMode:      protoMode,
		ProtocolLevel:     m.provider.GetAccountCapabilities(acct.SessionID).EffectiveLevel(),
		ManifestPath:      scope.ManifestPath,
		ManifestVersion:   manifest.Version,
		SeedWorkspaceRefs: seedRefs,
		SyncedFiles:       syncedFiles,
		ReusedExisting:    false,
	}, nil
}

func buildSideChatSeedRefs(manifestPath, seedVideoPath string, extraRefs []string) []string {
	out := make([]string, 0, 2+len(extraRefs))
	seen := make(map[string]bool)
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		if strings.HasPrefix(trimmed, "/workspace/") || strings.HasPrefix(trimmed, "sandbox://") || strings.HasPrefix(trimmed, "workspace/") {
			trimmed = ToSandboxWorkspaceURI(trimmed)
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	add(manifestPath)
	add(seedVideoPath)
	for _, r := range extraRefs {
		add(r)
	}
	return out
}

// RecordBindingActivity 递增会话消息计数/最新 seq，并返回旁聊是否已达建议切换干净旁聊阈值。
func (m *MuseSessionManager) RecordBindingActivity(bindingID string, msgDelta int, lastSeq int64) (*db.MuseSessionBindingRecord, bool, error) {
	store := m.getStore()
	if store == nil {
		return nil, false, errors.New("muse store unavailable")
	}
	updated, err := store.IncrementBindingStats(bindingID, msgDelta, 0, lastSeq)
	if err != nil {
		return nil, false, err
	}
	return updated, ShouldSuggestFreshSideChat(updated, m.RolloverConfig()), nil
}

// ConfirmAndArchiveSideChat 完成定稿收口：
//  1. 计算并登记 finals/ 路径、更新 manifest.md；
//  2. 将旁聊标记为 archived（reason="confirmed"）并尽力归档上游会话（L1/L2 降级）；
//  3. 递增所属主聊 shot_count / message_count，并检查是否触发主聊自动 Rollover。
func (m *MuseSessionManager) ConfirmAndArchiveSideChat(
	ctx context.Context,
	acct *metaMuseSession,
	req MuseConfirmBindingRequest,
) (*MuseConfirmBindingResult, error) {
	store := m.getStore()
	if store == nil {
		return nil, errors.New("muse store unavailable")
	}

	var binding *db.MuseSessionBindingRecord
	if strings.TrimSpace(req.BindingID) != "" {
		b, err := store.GetBindingByID(req.BindingID)
		if err != nil {
			return nil, err
		}
		binding = b
	}

	scopeInput := MuseScopeInput{
		ScopeKey:   req.ScopeKey,
		SeriesID:   req.SeriesID,
		ProjectID:  req.ProjectID,
		EpisodeID:  req.EpisodeID,
		ShotID:     req.ShotID,
		BatchID:    req.BatchID,
		RootTaskID: firstNonEmptyStr(req.RootTaskID, req.ConfirmedTaskID),
	}
	if binding != nil {
		scopeInput.ScopeType = binding.ScopeType
		scopeInput.ScopeKey = firstNonEmptyStr(binding.ScopeKey, scopeInput.ScopeKey)
		scopeInput.SeriesID = firstNonEmptyStr(binding.SeriesID, scopeInput.SeriesID)
		scopeInput.ProjectID = firstNonEmptyStr(binding.ProjectID, scopeInput.ProjectID)
		scopeInput.EpisodeID = firstNonEmptyStr(binding.EpisodeID, scopeInput.EpisodeID)
		scopeInput.ShotID = firstNonEmptyStr(binding.ShotID, scopeInput.ShotID)
		scopeInput.BatchID = firstNonEmptyStr(binding.BatchID, scopeInput.BatchID)
		scopeInput.RootTaskID = firstNonEmptyStr(binding.RootTaskID, scopeInput.RootTaskID)
		scopeInput.WorkspaceDir = binding.WorkspaceDir
	}
	scope := ResolveMuseScope(scopeInput)

	unlock := m.lockScope(scope.ScopeKey)
	defer unlock()

	rev := 1
	if binding != nil && binding.Generation > 0 {
		rev = binding.Generation
	}
	taskID := firstNonEmptyStr(req.ConfirmedTaskID, req.RootTaskID)
	finalPath := ""
	if req.WriteBackFinal {
		// 若源路径已在 finals/ 下直接复用，否则按标准目录构造 finals/ 目标路径
		normSrc := normalizeMuseWorkspacePath(req.SourceVideoPath, "")
		if normSrc != "" && ClassifyMuseWorkspaceGroup(scope.WorkspaceDir, normSrc) == "finals" {
			finalPath = normSrc
		} else {
			finalPath = MuseWorkspaceFinalPath(scope, scope.ShotID, rev, firstNonEmptyStr(taskID, "confirmed"))
		}
	}

	manifestVersion := 0
	if finalPath != "" {
		manifest, _, mErr := m.EnsureManifestPersistedAndSynced(ctx, scope, acct, func(data *MuseManifestData) {
			UpsertManifestFinal(data, MuseManifestFinal{
				ShotOrItem:   firstNonEmptyStr(scope.ShotID, taskID, "final"),
				ShotID:       scope.ShotID,
				Revision:     rev,
				TaskID:       taskID,
				WorkspaceURI: ToSandboxWorkspaceURI(finalPath),
				DurationSec:  req.DurationSec,
				Note:         req.Note,
			})
		})
		if mErr == nil && manifest != nil {
			manifestVersion = manifest.Version
		}
	}

	out := &MuseConfirmBindingResult{
		FinalWorkspacePath: ToSandboxWorkspaceURI(finalPath),
		ManifestVersion:    manifestVersion,
	}

	if binding != nil && req.ArchiveSideChat && binding.Role == MuseRoleSideChat {
		archivedRec, aErr := store.MarkBindingArchived(binding.ID, "confirmed", taskID, finalPath)
		if aErr != nil {
			return nil, aErr
		}
		out.Binding = archivedRec
		out.Archived = true
		if acct != nil && m.provider != nil && archivedRec.UpstreamSessionID != "" {
			upArch, _ := m.provider.ArchiveSessionWithFallback(ctx, acct, archivedRec.UpstreamSessionID)
			out.UpstreamArchived = upArch
		}
	} else {
		out.Binding = binding
	}

	// 更新所属主聊定稿计数并检查是否触发主聊自动 Rollover
	var master *db.MuseSessionBindingRecord
	if binding != nil && strings.TrimSpace(binding.MasterBindingID) != "" {
		master, _ = store.GetBindingByID(binding.MasterBindingID)
	}
	if master == nil && acct != nil {
		master, _ = store.FindActiveMaster(scope.ScopeKey, acct.SessionID)
	}
	if master != nil && master.Status == "active" {
		updatedMaster, incErr := store.IncrementBindingStats(master.ID, 1, 1, 0)
		if incErr == nil && updatedMaster != nil && acct != nil {
			if reason := EvaluateMasterRolloverReason(updatedMaster, m.RolloverConfig(), m.now()); reason != "" {
				if rollRes, rErr := m.rolloverMasterLocked(ctx, scope, acct, updatedMaster, reason); rErr == nil && rollRes != nil && rollRes.NewBinding != nil {
					out.MasterRolledOver = true
					out.NewMasterBindingID = rollRes.NewBinding.ID
					if rollRes.ManifestVersion > out.ManifestVersion {
						out.ManifestVersion = rollRes.ManifestVersion
					}
				}
			}
		}
	}

	return out, nil
}

// ArchiveBinding 手动归档指定旁聊或主聊绑定，并尽力归档上游会话（L1/L2 降级）。
func (m *MuseSessionManager) ArchiveBinding(
	ctx context.Context,
	acct *metaMuseSession,
	bindingID string,
	reason string,
) (*db.MuseSessionBindingRecord, bool, error) {
	store := m.getStore()
	if store == nil {
		return nil, false, errors.New("muse store unavailable")
	}
	rec, err := store.MarkBindingArchived(bindingID, firstNonEmptyStr(reason, "manual"), "", "")
	if err != nil {
		return nil, false, err
	}
	upstreamArchived := false
	if acct != nil && m.provider != nil && rec.UpstreamSessionID != "" {
		upstreamArchived, _ = m.provider.ArchiveSessionWithFallback(ctx, acct, rec.UpstreamSessionID)
	}
	return rec, upstreamArchived, nil
}

// ListScopeBindings 查询作用域对应的当前主聊、Rollover 历史链、旁聊列表与协议降级模式。
func (m *MuseSessionManager) ListScopeBindings(
	accountID string,
	filter db.MuseBindingFilter,
) (*MuseBindingsQueryResult, error) {
	store := m.getStore()
	if store == nil {
		return nil, errors.New("muse store unavailable")
	}

	if strings.TrimSpace(filter.AccountID) == "" {
		filter.AccountID = strings.TrimSpace(accountID)
	}
	// 如果没有显式 scope_key 但传了 series_id / project_id / episode_id，不强制改写 filter，直接按复合条件查
	all, err := store.ListBindings(filter)
	if err != nil {
		return nil, err
	}

	scopeKey := strings.TrimSpace(filter.ScopeKey)
	if scopeKey == "" && len(all) > 0 {
		scopeKey = all[0].ScopeKey
	}

	var master *db.MuseSessionBindingRecord
	var sidechats []db.MuseSessionBindingRecord
	workspaceDir := ""
	protoMode := ""

	for i := range all {
		item := all[i]
		if workspaceDir == "" && item.WorkspaceDir != "" {
			workspaceDir = item.WorkspaceDir
		}
		if item.Role == MuseRoleMaster {
			if item.Status == "active" && (master == nil || item.Generation > master.Generation) {
				cp := item
				master = &cp
			}
		} else {
			sidechats = append(sidechats, item)
		}
	}

	var chain []db.MuseSessionBindingRecord
	if scopeKey != "" {
		if ch, cErr := store.GetRolloverChain(scopeKey, filter.AccountID); cErr == nil {
			chain = ch
			if master == nil {
				for i := len(chain) - 1; i >= 0; i-- {
					if chain[i].Status == "active" {
						cp := chain[i]
						master = &cp
						break
					}
				}
			}
		}
	}
	if master != nil {
		protoMode = master.ProtocolMode
		if workspaceDir == "" {
			workspaceDir = master.WorkspaceDir
		}
	}

	manifestVersion := 0
	if scopeKey != "" {
		if mRec, mErr := store.GetManifest(scopeKey); mErr == nil && mRec != nil {
			manifestVersion = mRec.Version
			if workspaceDir == "" {
				workspaceDir = mRec.WorkspaceDir
			}
		}
	}

	caps := m.provider.GetAccountCapabilities(accountID)
	if protoMode == "" {
		protoMode = caps.EffectiveSessionProtocolMode()
	}
	if chain == nil {
		chain = []db.MuseSessionBindingRecord{}
	}
	if sidechats == nil {
		sidechats = []db.MuseSessionBindingRecord{}
	}

	return &MuseBindingsQueryResult{
		ScopeKey:        scopeKey,
		WorkspaceDir:    workspaceDir,
		Master:          master,
		RolloverChain:   chain,
		SideChats:       sidechats,
		ProtocolMode:    protoMode,
		ProtocolLevel:   caps.EffectiveLevel(),
		ManifestVersion: manifestVersion,
		RolloverConfig:  m.RolloverConfig(),
	}, nil
}

// ─── Public Facade Methods on MetaMuseProvider (for Admin API & PR 2/PR 3) ───

func (p *MetaMuseProvider) getMuseStore() *db.MuseStore {
	if p == nil || p.skipDB {
		if p != nil && p.customStore != nil {
			return p.customStore
		}
		return nil
	}
	if p.customStore != nil {
		return p.customStore
	}
	if g := db.GetDB(); g != nil {
		return db.NewMuseStore(g)
	}
	return nil
}

// SetMuseStore 允许在单元测试或定制注入场景显式设置 MuseStore。
func (p *MetaMuseProvider) SetMuseStore(store *db.MuseStore) {
	if p == nil {
		return
	}
	p.lifecycleMu.Lock()
	p.customStore = store
	if p.lifecycleMgr != nil {
		p.lifecycleMgr.store = store
	}
	p.lifecycleMu.Unlock()
}

// GetLifecycleManager 返回（并惰性初始化）挂在 MetaMuseProvider 上的 MuseSessionManager。
func (p *MetaMuseProvider) GetLifecycleManager() *MuseSessionManager {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	if p.lifecycleMgr == nil {
		p.lifecycleMgr = NewMuseSessionManager(p, p.getMuseStore())
	} else if p.lifecycleMgr.store == nil {
		p.lifecycleMgr.store = p.getMuseStore()
	}
	return p.lifecycleMgr
}

// ListMuseBindings 查询指定 Muse 账号在某作用域下的主聊、Rollover 链与旁聊列表。
func (p *MetaMuseProvider) ListMuseBindings(ctx context.Context, accountID string, filter db.MuseBindingFilter) (*MuseBindingsQueryResult, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, err
	}
	filter.AccountID = sess.SessionID
	return p.GetLifecycleManager().ListScopeBindings(sess.SessionID, filter)
}

// CreateMuseSideChat 一键创建干净旁聊（支持基于定稿/镜头/勾选 Workspace 文件冷启动）。
func (p *MetaMuseProvider) CreateMuseSideChat(ctx context.Context, accountID string, req MuseCreateSideChatRequest) (*MuseCreateSideChatResult, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, err
	}
	return p.GetLifecycleManager().CreateCleanSideChat(ctx, sess, req)
}

// ArchiveMuseBinding 归档指定旁聊或主聊绑定。
func (p *MetaMuseProvider) ArchiveMuseBinding(ctx context.Context, accountID, bindingID, reason string) (*db.MuseSessionBindingRecord, bool, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, false, err
	}
	return p.GetLifecycleManager().ArchiveBinding(ctx, sess, bindingID, reason)
}

// RolloverMuseBinding 手动触发指定主聊绑定的 Rollover。
func (p *MetaMuseProvider) RolloverMuseBinding(ctx context.Context, accountID, bindingID, reason string) (*MuseRolloverResult, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, err
	}
	return p.GetLifecycleManager().RolloverMasterByID(ctx, sess, bindingID, reason)
}

// ListMuseWorkspaceFiles 列举指定账号作用域下的标准化 Workspace 文件（支持 L1 Noise-FS 与 L3 虚拟目录降级）。
func (p *MetaMuseProvider) ListMuseWorkspaceFiles(ctx context.Context, accountID, scopeKey, workspaceDir string) (*MuseWorkspaceListResult, error) {
	sess, _, err := p.findActiveMuseAccount(accountID)
	if err != nil {
		return nil, err
	}
	return p.ListWorkspaceFilesWithFallback(ctx, sess, scopeKey, workspaceDir)
}
