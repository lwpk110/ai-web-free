package db

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MuseBindingFilter 描述查询 muse_session_bindings 的过滤条件。
type MuseBindingFilter struct {
	ScopeKey        string
	ScopeType       string
	SeriesID        string
	ProjectID       string
	EpisodeID       string
	ShotID          string
	BatchID         string
	RootTaskID      string
	AccountID       string
	Role            string // master | sidechat
	IncludeArchived bool
	Limit           int
}

// MuseStore 封装 ADR-0028 三张零 CGO 核心表（主聊/旁聊绑定、Manifest 快照、Workspace 同步缓存）的持久化操作。
type MuseStore struct {
	db *gorm.DB
}

// NewMuseStore 基于给定 GORM 实例构建 MuseStore；传 nil 时自动使用全局 GetDB()。
func NewMuseStore(gormDB *gorm.DB) *MuseStore {
	if gormDB == nil {
		gormDB = GetDB()
	}
	return &MuseStore{db: gormDB}
}

func (s *MuseStore) conn() (*gorm.DB, error) {
	if s != nil && s.db != nil {
		return s.db, nil
	}
	if g := GetDB(); g != nil {
		return g, nil
	}
	return nil, errors.New("database not initialized")
}

// NewMuseBindingID 生成标准主聊/旁聊绑定 ID（msb_ + 12 位十六进制）。
func NewMuseBindingID() string {
	return "msb_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}

// NewMuseSyncCacheID 生成标准 Workspace 同步缓存 ID（mws_ + 12 位十六进制）。
func NewMuseSyncCacheID() string {
	return "mws_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}

// GetBindingByID 按主键查询单个会话绑定记录。
func (s *MuseStore) GetBindingByID(id string) (*MuseSessionBindingRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var rec MuseSessionBindingRecord
	if err := conn.Where("id = ?", cleanID).Limit(1).Take(&rec).Error; err != nil {
		return nil, err
	}
	return &rec, nil
}

// FindActiveMaster 查找指定作用域与账号当前处于 active 状态的主聊绑定。
func (s *MuseStore) FindActiveMaster(scopeKey, accountID string) (*MuseSessionBindingRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	q := conn.Where("scope_key = ? AND role = ? AND status = ?",
		strings.TrimSpace(scopeKey), "master", "active")
	if acct := strings.TrimSpace(accountID); acct != "" {
		q = q.Where("account_id = ?", acct)
	}
	var rec MuseSessionBindingRecord
	if err := q.Order("generation DESC, created_at DESC").Limit(1).Take(&rec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &rec, nil
}

// FindLatestActiveMasterByScope 查找指定作用域下最近活跃的主聊绑定（不限账号，用于账号亲和调度）。
func (s *MuseStore) FindLatestActiveMasterByScope(scopeKey string) (*MuseSessionBindingRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	cleanKey := strings.TrimSpace(scopeKey)
	if cleanKey == "" {
		return nil, nil
	}
	var rec MuseSessionBindingRecord
	if err := conn.Where("scope_key = ? AND role = ? AND status = ?", cleanKey, "master", "active").
		Order("updated_at DESC, generation DESC").Limit(1).Take(&rec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &rec, nil
}

// FindBindingByUpstreamSession 按账号与上游会话 ID 反查最近的本地绑定记录。
func (s *MuseStore) FindBindingByUpstreamSession(accountID, upstreamSessionID string) (*MuseSessionBindingRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	cleanAcct := strings.TrimSpace(accountID)
	cleanSess := strings.TrimSpace(upstreamSessionID)
	if cleanAcct == "" || cleanSess == "" {
		return nil, nil
	}
	var rec MuseSessionBindingRecord
	if err := conn.Where("account_id = ? AND upstream_session_id = ?", cleanAcct, cleanSess).
		Order("updated_at DESC, created_at DESC").Limit(1).Take(&rec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &rec, nil
}

// FindLatestSideChat 查找指定作用域与镜头/根任务下最新的一条旁聊（可选过滤账号和仅 active）。
func (s *MuseStore) FindLatestSideChat(scopeKey, accountID, shotID, rootTaskID string, activeOnly bool) (*MuseSessionBindingRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	q := conn.Where("scope_key = ? AND role = ?", strings.TrimSpace(scopeKey), "sidechat")
	if acct := strings.TrimSpace(accountID); acct != "" {
		q = q.Where("account_id = ?", acct)
	}
	if shot := strings.TrimSpace(shotID); shot != "" {
		q = q.Where("shot_id = ?", shot)
	}
	if root := strings.TrimSpace(rootTaskID); root != "" {
		q = q.Where("root_task_id = ?", root)
	}
	if activeOnly {
		q = q.Where("status = ?", "active")
	}
	var rec MuseSessionBindingRecord
	if err := q.Order("generation DESC, created_at DESC").Limit(1).Take(&rec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &rec, nil
}

// ListBindings 按复合过滤条件列出主聊与旁聊绑定记录。
func (s *MuseStore) ListBindings(filter MuseBindingFilter) ([]MuseSessionBindingRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	q := conn.Model(&MuseSessionBindingRecord{})
	if v := strings.TrimSpace(filter.ScopeKey); v != "" {
		q = q.Where("scope_key = ?", v)
	}
	if v := strings.TrimSpace(filter.ScopeType); v != "" {
		q = q.Where("scope_type = ?", v)
	}
	if v := strings.TrimSpace(filter.SeriesID); v != "" {
		q = q.Where("series_id = ?", v)
	}
	if v := strings.TrimSpace(filter.ProjectID); v != "" {
		q = q.Where("project_id = ?", v)
	}
	if v := strings.TrimSpace(filter.EpisodeID); v != "" {
		q = q.Where("episode_id = ?", v)
	}
	if v := strings.TrimSpace(filter.ShotID); v != "" {
		q = q.Where("shot_id = ?", v)
	}
	if v := strings.TrimSpace(filter.BatchID); v != "" {
		q = q.Where("batch_id = ?", v)
	}
	if v := strings.TrimSpace(filter.RootTaskID); v != "" {
		q = q.Where("root_task_id = ?", v)
	}
	if v := strings.TrimSpace(filter.AccountID); v != "" {
		q = q.Where("account_id = ?", v)
	}
	if v := strings.TrimSpace(filter.Role); v != "" {
		q = q.Where("role = ?", v)
	}
	if !filter.IncludeArchived {
		q = q.Where("status NOT IN ?", []string{"archived", "rolled_over"})
	}
	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var out []MuseSessionBindingRecord
	if err := q.Order("generation DESC, created_at DESC").Limit(limit).Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// GetRolloverChain 按代数升序返回指定作用域（及可选账号）的完整主聊 Rollover 链。
func (s *MuseStore) GetRolloverChain(scopeKey, accountID string) ([]MuseSessionBindingRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	q := conn.Where("scope_key = ? AND role = ?", strings.TrimSpace(scopeKey), "master")
	if acct := strings.TrimSpace(accountID); acct != "" {
		q = q.Where("account_id = ?", acct)
	}
	var out []MuseSessionBindingRecord
	if err := q.Order("generation ASC, created_at ASC").Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// CreateBinding 写入新的主聊或旁聊绑定记录。
func (s *MuseStore) CreateBinding(rec *MuseSessionBindingRecord) error {
	conn, err := s.conn()
	if err != nil {
		return err
	}
	if rec == nil {
		return errors.New("nil binding record")
	}
	now := time.Now().UTC()
	if strings.TrimSpace(rec.ID) == "" {
		rec.ID = NewMuseBindingID()
	}
	if rec.Generation <= 0 {
		rec.Generation = 1
	}
	if strings.TrimSpace(rec.Status) == "" {
		rec.Status = "active"
	}
	if strings.TrimSpace(rec.ProtocolMode) == "" {
		rec.ProtocolMode = "native_sidechat"
	}
	if rec.RootBindingID == "" && rec.PrevBindingID == "" {
		rec.RootBindingID = rec.ID
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	if rec.LastActivityAt == nil {
		t := now
		rec.LastActivityAt = &t
	}
	return conn.Create(rec).Error
}

// UpdateBinding 持久化更新绑定记录。
func (s *MuseStore) UpdateBinding(rec *MuseSessionBindingRecord) error {
	conn, err := s.conn()
	if err != nil {
		return err
	}
	if rec == nil || strings.TrimSpace(rec.ID) == "" {
		return errors.New("invalid binding record")
	}
	rec.UpdatedAt = time.Now().UTC()
	return conn.Save(rec).Error
}

// CommitMasterRolloverTx 在单一数据库事务中原子完成主聊 Rollover：
// 写入新一代主聊、将旧主聊标为只读 rolled_over、回填 prev/next/root 指针链。
func (s *MuseStore) CommitMasterRolloverTx(oldMaster, newMaster *MuseSessionBindingRecord, reason string) error {
	conn, err := s.conn()
	if err != nil {
		return err
	}
	if oldMaster == nil || newMaster == nil {
		return errors.New("oldMaster and newMaster are required")
	}
	now := time.Now().UTC()
	if strings.TrimSpace(newMaster.ID) == "" {
		newMaster.ID = NewMuseBindingID()
	}
	rootID := strings.TrimSpace(oldMaster.RootBindingID)
	if rootID == "" {
		rootID = oldMaster.ID
	}
	newMaster.Role = "master"
	newMaster.Status = "active"
	newMaster.RootBindingID = rootID
	newMaster.PrevBindingID = oldMaster.ID
	if newMaster.Generation <= oldMaster.Generation {
		newMaster.Generation = oldMaster.Generation + 1
	}
	if newMaster.CreatedAt.IsZero() {
		newMaster.CreatedAt = now
	}
	newMaster.UpdatedAt = now
	if newMaster.LastActivityAt == nil {
		t := now
		newMaster.LastActivityAt = &t
	}

	return conn.Transaction(func(tx *gorm.DB) error {
		// 1. 冻结旧主聊并写入 NextBindingID
		updates := map[string]any{
			"status":          "rolled_over",
			"next_binding_id": newMaster.ID,
			"root_binding_id": rootID,
			"archive_reason":  strings.TrimSpace(reason),
			"archived_at":     now,
			"updated_at":      now,
		}
		res := tx.Model(&MuseSessionBindingRecord{}).
			Where("id = ? AND status = ?", oldMaster.ID, "active").
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			// 若旧主聊已被其他并发调用滚动，允许外层重新读取最新 active master
			return errors.New("old master binding is no longer active")
		}
		// 2. 插入新主聊
		if err := tx.Create(newMaster).Error; err != nil {
			return err
		}
		oldMaster.Status = "rolled_over"
		oldMaster.NextBindingID = newMaster.ID
		oldMaster.RootBindingID = rootID
		oldMaster.ArchiveReason = strings.TrimSpace(reason)
		archived := now
		oldMaster.ArchivedAt = &archived
		oldMaster.UpdatedAt = now
		return nil
	})
}

// IncrementBindingStats 原子递增绑定的消息数/镜头数并推进 LastSeq。
func (s *MuseStore) IncrementBindingStats(bindingID string, msgDelta, shotDelta int, lastSeq int64) (*MuseSessionBindingRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	cleanID := strings.TrimSpace(bindingID)
	if cleanID == "" {
		return nil, errors.New("empty binding id")
	}
	var updated MuseSessionBindingRecord
	now := time.Now().UTC()
	err = conn.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ?", cleanID).Limit(1).Take(&updated).Error; err != nil {
			return err
		}
		if msgDelta > 0 {
			updated.MessageCount += msgDelta
		}
		if shotDelta > 0 {
			updated.ShotCount += shotDelta
		}
		if lastSeq > updated.LastSeq {
			updated.LastSeq = lastSeq
		}
		t := now
		updated.LastActivityAt = &t
		updated.UpdatedAt = now
		return tx.Save(&updated).Error
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// MarkBindingArchived 将指定绑定标记为 archived 只读态，并记录归档原因与定稿产物路径。
func (s *MuseStore) MarkBindingArchived(bindingID, reason, confirmedTaskID, confirmedPath string) (*MuseSessionBindingRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	cleanID := strings.TrimSpace(bindingID)
	if cleanID == "" {
		return nil, errors.New("empty binding id")
	}
	var rec MuseSessionBindingRecord
	now := time.Now().UTC()
	err = conn.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ?", cleanID).Limit(1).Take(&rec).Error; err != nil {
			return err
		}
		rec.Status = "archived"
		if r := strings.TrimSpace(reason); r != "" {
			rec.ArchiveReason = r
		}
		if tid := strings.TrimSpace(confirmedTaskID); tid != "" {
			rec.ConfirmedTaskID = tid
		}
		if cp := strings.TrimSpace(confirmedPath); cp != "" {
			rec.ConfirmedPath = cp
		}
		t := now
		rec.ArchivedAt = &t
		rec.UpdatedAt = now
		return tx.Save(&rec).Error
	})
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// GetManifest 按 scope_key 查询本地真源 manifest.md 快照。
func (s *MuseStore) GetManifest(scopeKey string) (*MuseWorkspaceManifestRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	cleanKey := strings.TrimSpace(scopeKey)
	if cleanKey == "" {
		return nil, nil
	}
	var rec MuseWorkspaceManifestRecord
	if err := conn.Where("scope_key = ?", cleanKey).Limit(1).Take(&rec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &rec, nil
}

// UpsertManifest 原子写入或更新指定作用域的 manifest.md 快照（内容哈希变化时自动递增版本号）。
func (s *MuseStore) UpsertManifest(rec *MuseWorkspaceManifestRecord) (*MuseWorkspaceManifestRecord, bool, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, false, err
	}
	if rec == nil || strings.TrimSpace(rec.ScopeKey) == "" {
		return nil, false, errors.New("manifest scope_key is required")
	}
	now := time.Now().UTC()
	var result MuseWorkspaceManifestRecord
	changed := false
	err = conn.Transaction(func(tx *gorm.DB) error {
		var existing MuseWorkspaceManifestRecord
		qErr := tx.Where("scope_key = ?", strings.TrimSpace(rec.ScopeKey)).Limit(1).Take(&existing).Error
		if errors.Is(qErr, gorm.ErrRecordNotFound) {
			result = *rec
			if result.Version <= 0 {
				result.Version = 1
			}
			result.CreatedAt = now
			result.UpdatedAt = now
			changed = true
			return tx.Create(&result).Error
		}
		if qErr != nil {
			return qErr
		}
		result = existing
		if existing.ContentHash != rec.ContentHash || existing.ContentMD != rec.ContentMD || (rec.StructuredJSON != "" && existing.StructuredJSON != rec.StructuredJSON) {
			result.Version = existing.Version + 1
			if rec.Version > result.Version {
				result.Version = rec.Version
			}
			result.ContentHash = rec.ContentHash
			result.ContentMD = rec.ContentMD
			if rec.StructuredJSON != "" {
				result.StructuredJSON = rec.StructuredJSON
			}
			if rec.ScopeType != "" {
				result.ScopeType = rec.ScopeType
			}
			if rec.WorkspaceDir != "" {
				result.WorkspaceDir = rec.WorkspaceDir
			}
			if rec.ManifestPath != "" {
				result.ManifestPath = rec.ManifestPath
			}
			result.UpdatedAt = now
			changed = true
			return tx.Save(&result).Error
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return &result, changed, nil
}

// ListSyncCacheByAccountAndScope 查询指定账号与作用域下的 Workspace 同步缓存条目。
func (s *MuseStore) ListSyncCacheByAccountAndScope(accountID, scopeKey string) ([]MuseWorkspaceSyncCacheRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	q := conn.Model(&MuseWorkspaceSyncCacheRecord{})
	if acct := strings.TrimSpace(accountID); acct != "" {
		q = q.Where("account_id = ?", acct)
	}
	if sk := strings.TrimSpace(scopeKey); sk != "" {
		q = q.Where("scope_key = ?", sk)
	}
	var out []MuseWorkspaceSyncCacheRecord
	if err := q.Order("workspace_path ASC").Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// ListSyncCacheByWorkspaceDir 按账号和 Workspace 目录前缀查询同步缓存（用于 L3 虚拟文件树聚合）。
func (s *MuseStore) ListSyncCacheByWorkspaceDir(accountID, workspaceDir string) ([]MuseWorkspaceSyncCacheRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	dir := strings.TrimRight(strings.TrimSpace(workspaceDir), "/")
	if dir == "" {
		return nil, nil
	}
	q := conn.Model(&MuseWorkspaceSyncCacheRecord{}).
		Where("workspace_path = ? OR workspace_path LIKE ?", dir, dir+"/%")
	if acct := strings.TrimSpace(accountID); acct != "" {
		q = q.Where("account_id = ?", acct)
	}
	var out []MuseWorkspaceSyncCacheRecord
	if err := q.Order("workspace_path ASC").Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// ListSyncCacheByAccountAndPaths 批量查询某账号下指定 Workspace 路径集合的同步状态。
func (s *MuseStore) ListSyncCacheByAccountAndPaths(accountID string, paths []string) ([]MuseWorkspaceSyncCacheRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(accountID) == "" || len(paths) == 0 {
		return nil, nil
	}
	var out []MuseWorkspaceSyncCacheRecord
	if err := conn.Where("account_id = ? AND workspace_path IN ?", strings.TrimSpace(accountID), paths).Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// UpsertSyncCache 幂等写入或更新 (account_id, workspace_path) 的 Workspace 同步缓存条目。
func (s *MuseStore) UpsertSyncCache(rec *MuseWorkspaceSyncCacheRecord) error {
	conn, err := s.conn()
	if err != nil {
		return err
	}
	if rec == nil || strings.TrimSpace(rec.AccountID) == "" || strings.TrimSpace(rec.WorkspacePath) == "" {
		return errors.New("account_id and workspace_path are required")
	}
	now := time.Now().UTC()
	if strings.TrimSpace(rec.ID) == "" {
		rec.ID = NewMuseSyncCacheID()
	}
	if strings.TrimSpace(rec.Status) == "" {
		rec.Status = "synced"
	}
	if strings.TrimSpace(rec.SyncMethod) == "" {
		rec.SyncMethod = "noise_fs_write"
	}
	if rec.Status == "synced" && rec.SyncedAt == nil {
		t := now
		rec.SyncedAt = &t
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now

	return conn.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "account_id"}, {Name: "workspace_path"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"scope_key",
			"vault_asset_id",
			"source_ref_type",
			"source_ref_id",
			"content_hash",
			"file_size",
			"mime_type",
			"sync_method",
			"status",
			"last_error",
			"last_verified_at",
			"synced_at",
			"updated_at",
		}),
	}).Create(rec).Error
}

// MarkSyncCacheStale 将指定账号的 Workspace 文件缓存标记为 stale，以便下次按需重传。
func (s *MuseStore) MarkSyncCacheStale(accountID, workspacePath, errMsg string) error {
	conn, err := s.conn()
	if err != nil {
		return err
	}
	return conn.Model(&MuseWorkspaceSyncCacheRecord{}).
		Where("account_id = ? AND workspace_path = ?", strings.TrimSpace(accountID), strings.TrimSpace(workspacePath)).
		Updates(map[string]any{
			"status":     "stale",
			"last_error": strings.TrimSpace(errMsg),
			"updated_at": time.Now().UTC(),
		}).Error
}

// FindLatestSyncCacheByPath 查询任意账号在指定 Workspace 路径下的最新同步记录（用于跨账号切号时反查 VaultAssetID）。
func (s *MuseStore) FindLatestSyncCacheByPath(workspacePath string) (*MuseWorkspaceSyncCacheRecord, error) {
	conn, err := s.conn()
	if err != nil {
		return nil, err
	}
	cleanPath := strings.TrimSpace(workspacePath)
	if cleanPath == "" {
		return nil, nil
	}
	var rec MuseWorkspaceSyncCacheRecord
	if err := conn.Where("workspace_path = ?", cleanPath).Order("updated_at DESC").Limit(1).Take(&rec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &rec, nil
}

// CountSyncedAccountsByVaultAssetID 统计某统一资产库资产已同步到多少个 Muse 账号 Workspace。
func (s *MuseStore) CountSyncedAccountsByVaultAssetID(vaultAssetID string) (int64, error) {
	conn, err := s.conn()
	if err != nil {
		return 0, err
	}
	cleanID := strings.TrimSpace(vaultAssetID)
	if cleanID == "" {
		return 0, nil
	}
	var cnt int64
	err = conn.Model(&MuseWorkspaceSyncCacheRecord{}).
		Where("(vault_asset_id = ? OR source_ref_id = ?) AND status = ?", cleanID, cleanID, "synced").
		Distinct("account_id").
		Count(&cnt).Error
	return cnt, err
}
