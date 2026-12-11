package accounts

import (
	"log"
	"strings"
	"time"

	"ai-web-free/internal/db"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func parseAccountType(s string) AccountType {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "noauth":
		return TypeNoAuth
	case "puid":
		return TypePUID
	default:
		return TypeFree
	}
}

func parseAccountStatus(s string) AccountStatus {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "pending":
		return StatusPending
	case "expired":
		return StatusExpired
	case "rate_limited":
		return StatusRateLimited
	case "disabled":
		return StatusDisabled
	case "banned":
		return StatusBanned
	case "standby":
		return StatusStandby
	default:
		return StatusActive
	}
}

// normalizePersistedRenewState 将仅属于运行期内存的瞬态续期状态（queued / running）归一化为 idle，
// 避免持久化落库或重启加载后出现无人消费的幽灵排队/运行态；保留 cooldown 等非瞬态状态。
func normalizePersistedRenewState(state string) string {
	trimmed := strings.TrimSpace(state)
	switch strings.ToLower(trimmed) {
	case "queued", "running":
		return "idle"
	default:
		return trimmed
	}
}

// AccountToRecord 将内存 Account 转换为持久化 DB 记录
func AccountToRecord(a *Account) *db.PoolAccountRecord {
	if a == nil {
		return nil
	}
	id := strings.TrimSpace(a.ID)
	if id == "" || (a.hasEphemeralID() && (strings.TrimSpace(a.Email) != "" || strings.TrimSpace(a.ChatGPTAccountID) != "")) {
		id = db.DeterministicPoolAccountID("chatgpt", a.Email, a.ChatGPTAccountID)
		a.ID = id
		a.ephemeralID = ""
	}

	rec := &db.PoolAccountRecord{
		ID:               id,
		Provider:         "chatgpt",
		Type:             a.Type.String(),
		Email:            strings.TrimSpace(a.Email),
		Password:         a.Password,
		TOTPSecret:       a.TOTPSecret,
		Token:            a.Token,
		RefreshToken:     a.RefreshToken,
		SessionToken:     a.SessionToken,
		PUID:             a.PUID,
		TeamUserID:       a.TeamUserID,
		ChatGPTAccountID: a.ChatGPTAccountID,
		PlanType:         a.PlanType,
		Proxy:            a.Proxy,
		Remark:           a.Remark,
		Status:           a.Status.String(),
		LastError:        a.LastError,
		RenewState:       normalizePersistedRenewState(a.RenewState),
		RenewFailures:    a.RenewFailures,
		LastRenewError:   a.LastRenewError,
		TotalCalls:       a.TotalCalls,
		FailedCalls:      a.FailedCalls,
		CreatedAt:        a.CreatedAt,
		UpdatedAt:        time.Now(),
	}

	if !a.ExpiresAt.IsZero() {
		t := a.ExpiresAt
		rec.ExpiresAt = &t
	}
	if !a.CooldownUntil.IsZero() {
		t := a.CooldownUntil
		rec.CooldownUntil = &t
	}
	if !a.ImageCooldownUntil.IsZero() {
		t := a.ImageCooldownUntil
		rec.ImageCooldownUntil = &t
	}
	if !a.LastUsed.IsZero() {
		t := a.LastUsed
		rec.LastUsed = &t
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now()
	}
	return rec
}

// RecordToAccount 将 DB 记录恢复为内存 Account 对象，基于 seedKey 确定性绑定指纹画像
func RecordToAccount(r *db.PoolAccountRecord, profilePool []FingerprintProfile) *Account {
	if r == nil {
		return nil
	}
	acctType := parseAccountType(r.Type)
	acct := NewAccount(r.ID, acctType, r.Token)
	acct.Email = r.Email
	acct.Password = r.Password
	acct.TOTPSecret = r.TOTPSecret
	acct.RefreshToken = r.RefreshToken
	acct.SessionToken = r.SessionToken
	acct.PUID = r.PUID
	acct.TeamUserID = r.TeamUserID
	acct.ChatGPTAccountID = r.ChatGPTAccountID
	acct.PlanType = r.PlanType
	acct.Proxy = r.Proxy
	acct.Remark = r.Remark
	acct.Status = parseAccountStatus(r.Status)
	acct.LastError = r.LastError
	acct.RenewState = normalizePersistedRenewState(r.RenewState)
	acct.RenewFailures = r.RenewFailures
	acct.LastRenewError = r.LastRenewError
	acct.TotalCalls = r.TotalCalls
	acct.FailedCalls = r.FailedCalls
	if !r.CreatedAt.IsZero() {
		acct.CreatedAt = r.CreatedAt
	}

	if r.ExpiresAt != nil {
		acct.ExpiresAt = *r.ExpiresAt
	}
	if r.CooldownUntil != nil {
		acct.CooldownUntil = *r.CooldownUntil
	}
	if r.ImageCooldownUntil != nil {
		acct.ImageCooldownUntil = *r.ImageCooldownUntil
	}
	if r.LastUsed != nil {
		acct.LastUsed = *r.LastUsed
	}

	seedKey := acct.Email
	if seedKey == "" {
		seedKey = acct.ChatGPTAccountID
	}
	if seedKey == "" {
		seedKey = acct.Token
	}
	acct.Fingerprint = deterministicProfile(seedKey, profilePool)

	if acct.Token != "" && (acct.ChatGPTAccountID == "" || acct.Email == "") {
		acct.SyncJWTMetadata()
	}

	return acct
}

// mergeExistingRecordCredentials 将已有 DB 记录的稳定主键与缺失凭据补全回待写记录与内存 Account。
func mergeExistingRecordCredentials(rec *db.PoolAccountRecord, a *Account, existing *db.PoolAccountRecord) {
	if existing == nil || existing.ID == "" {
		return
	}
	rec.ID = existing.ID
	a.ID = existing.ID
	a.ephemeralID = ""
	if rec.CreatedAt.IsZero() || (!existing.CreatedAt.IsZero() && existing.CreatedAt.Before(rec.CreatedAt)) {
		rec.CreatedAt = existing.CreatedAt
	}
	if rec.Password == "" && existing.Password != "" {
		rec.Password = existing.Password
		a.Password = existing.Password
	}
	if rec.TOTPSecret == "" && existing.TOTPSecret != "" {
		rec.TOTPSecret = existing.TOTPSecret
		a.TOTPSecret = existing.TOTPSecret
	}
	if rec.RefreshToken == "" && existing.RefreshToken != "" {
		rec.RefreshToken = existing.RefreshToken
		a.RefreshToken = existing.RefreshToken
	}
	if rec.SessionToken == "" && existing.SessionToken != "" {
		rec.SessionToken = existing.SessionToken
		a.SessionToken = existing.SessionToken
	}
	if rec.Token == "" && existing.Token != "" {
		rec.Token = existing.Token
		a.Token = existing.Token
		if rec.ExpiresAt == nil && existing.ExpiresAt != nil {
			t := *existing.ExpiresAt
			rec.ExpiresAt = &t
			a.ExpiresAt = t
		}
	}
	if rec.ChatGPTAccountID == "" && existing.ChatGPTAccountID != "" {
		rec.ChatGPTAccountID = existing.ChatGPTAccountID
		a.ChatGPTAccountID = existing.ChatGPTAccountID
	}
	if rec.TeamUserID == "" && existing.TeamUserID != "" {
		rec.TeamUserID = existing.TeamUserID
		a.TeamUserID = existing.TeamUserID
	}
	if rec.Proxy == "" && existing.Proxy != "" {
		rec.Proxy = existing.Proxy
		a.Proxy = existing.Proxy
	}
	if rec.Remark == "" && existing.Remark != "" {
		rec.Remark = existing.Remark
		a.Remark = existing.Remark
	}
}

func findExistingChatGPTAccountRecord(database *gorm.DB, rec *db.PoolAccountRecord) *db.PoolAccountRecord {
	if database == nil || rec == nil {
		return nil
	}
	var existing db.PoolAccountRecord
	if err := database.Where("(provider = ? OR provider = '') AND id = ?", "chatgpt", rec.ID).First(&existing).Error; err == nil && existing.ID != "" {
		return &existing
	}
	if normEmail := db.NormalizePoolEmail(rec.Email); normEmail != "" {
		if err := database.Where("(provider = ? OR provider = '') AND LOWER(TRIM(email)) = ?", "chatgpt", normEmail).Order("created_at asc").First(&existing).Error; err == nil && existing.ID != "" {
			return &existing
		}
	}
	if chatID := strings.TrimSpace(rec.ChatGPTAccountID); chatID != "" {
		if err := database.Where("(provider = ? OR provider = '') AND chatgpt_account_id = ?", "chatgpt", chatID).Order("created_at asc").First(&existing).Error; err == nil && existing.ID != "" {
			return &existing
		}
	}
	return nil
}

// SaveAccountToDB 将单个账号幂等保存/更新至 SQLite，支持凭据合并防丢失
func SaveAccountToDB(database *gorm.DB, a *Account) error {
	if database == nil || a == nil || a.IsTemporary {
		return nil
	}
	rec := AccountToRecord(a)
	if rec == nil {
		return nil
	}

	if existing := findExistingChatGPTAccountRecord(database, rec); existing != nil {
		mergeExistingRecordCredentials(rec, a, existing)
	}

	return database.Save(rec).Error
}

// BatchSaveAccountsToDB 批量持久化账号列表至数据库（通过内存去重、多键顺序匹配与批量 Upsert，防止重复写入）
func BatchSaveAccountsToDB(database *gorm.DB, accs []*Account) error {
	if database == nil || len(accs) == 0 {
		return nil
	}

	// 0. 入口防重：按归一化邮箱（回退 ChatGPTAccountID / ID）合并输入切片中的重复账号
	dedupedInput := deduplicateAccountsSlice(accs, "BatchSaveAccountsToDB")

	// 1. 一次性读取已有 ChatGPT 账号建立索引映射（ID -> Email -> ChatGPTAccountID）
	var existingList []db.PoolAccountRecord
	_ = database.Where("provider = ? OR provider = ''", "chatgpt").Order("created_at asc, id asc").Find(&existingList).Error
	existingByID := make(map[string]*db.PoolAccountRecord, len(existingList))
	existingByEmail := make(map[string]*db.PoolAccountRecord, len(existingList))
	existingByChatID := make(map[string]*db.PoolAccountRecord, len(existingList))
	for i := range existingList {
		r := &existingList[i]
		detID := db.DeterministicPoolAccountID("chatgpt", r.Email, r.ChatGPTAccountID)
		if r.ID != "" {
			existingByID[r.ID] = r
		}
		if normEmail := db.NormalizePoolEmail(r.Email); normEmail != "" {
			if prev, exists := existingByEmail[normEmail]; !exists || (r.ID == detID && prev.ID != detID) {
				existingByEmail[normEmail] = r
			}
		}
		if chatID := strings.TrimSpace(r.ChatGPTAccountID); chatID != "" {
			if prev, exists := existingByChatID[chatID]; !exists || (r.ID == detID && prev.ID != detID) {
				existingByChatID[chatID] = r
			}
		}
	}

	// 2. 在内存中按 ID -> Email -> ChatGPTAccountID 顺序查找并合并已有凭据，同时对输出记录按 PK 去重
	recordsToSave := make([]*db.PoolAccountRecord, 0, len(dedupedInput))
	savedIdxByID := make(map[string]int, len(dedupedInput))
	for _, a := range dedupedInput {
		if a == nil || a.IsTemporary {
			continue
		}
		rec := AccountToRecord(a)
		if rec == nil {
			continue
		}

		var existing *db.PoolAccountRecord
		if ex, ok := existingByID[rec.ID]; ok {
			existing = ex
		}
		if existing == nil && rec.Email != "" {
			if ex, ok := existingByEmail[db.NormalizePoolEmail(rec.Email)]; ok {
				existing = ex
			}
		}
		if existing == nil && rec.ChatGPTAccountID != "" {
			if ex, ok := existingByChatID[strings.TrimSpace(rec.ChatGPTAccountID)]; ok {
				existing = ex
			}
		}

		if existing != nil {
			mergeExistingRecordCredentials(rec, a, existing)
		}

		if idx, dup := savedIdxByID[rec.ID]; dup {
			merged := db.MergePoolAccountRecords([]db.PoolAccountRecord{*recordsToSave[idx], *rec}, nil, nil)
			merged.ID = rec.ID
			recordsToSave[idx] = &merged
			continue
		}
		savedIdxByID[rec.ID] = len(recordsToSave)
		recordsToSave = append(recordsToSave, rec)
	}

	if len(recordsToSave) == 0 {
		return nil
	}

	// 3. 批量 Upsert（支持 SQLite 与 PostgreSQL）
	return database.Clauses(clause.OnConflict{
		UpdateAll: true,
	}).CreateInBatches(recordsToSave, 100).Error
}

// UpdateAccountRemarkInDB 显式更新账号备注（支持清空为 ""），若记录尚未入库则自动执行 SaveAccountToDB。
func UpdateAccountRemarkInDB(database *gorm.DB, a *Account) error {
	if database == nil || a == nil || a.IsTemporary {
		return nil
	}
	trimmed := strings.TrimSpace(a.Remark)
	a.Remark = trimmed
	res := database.Model(&db.PoolAccountRecord{}).
		Where("id = ?", a.ID).
		Updates(map[string]any{
			"remark":     trimmed,
			"updated_at": time.Now(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return SaveAccountToDB(database, a)
	}
	return nil
}

// LoadAccountsFromDB 从数据库读取全部号池账号（含防御性内存去重）
func LoadAccountsFromDB(database *gorm.DB, profilePool []FingerprintProfile) ([]*Account, error) {
	if database == nil {
		return nil, nil
	}
	var records []db.PoolAccountRecord
	if err := database.Where("provider = ? OR provider = ''", "chatgpt").Order("created_at asc, id asc").Find(&records).Error; err != nil {
		return nil, err
	}
	dedupedRecords, dupCount := db.DeduplicatePoolAccountSlice(records, nil, nil)
	if dupCount > 0 {
		log.Printf("[Accounts] LoadAccountsFromDB 检测到 %d 条重复号池记录，已在加载阶段自动合并去重 (%d -> %d)", dupCount, len(records), len(dedupedRecords))
	}
	var accountsList []*Account
	for _, rec := range dedupedRecords {
		r := rec
		acct := RecordToAccount(&r, profilePool)
		if acct != nil {
			accountsList = append(accountsList, acct)
		}
	}
	return accountsList, nil
}

// DeleteAccountFromDB 从数据库删除指定账号记录
func DeleteAccountFromDB(database *gorm.DB, id string) error {
	if database == nil || strings.TrimSpace(id) == "" {
		return nil
	}
	cleanID := strings.TrimSpace(id)
	return database.Where("(provider = ? OR provider = '') AND (id = ? OR (email != '' AND LOWER(TRIM(email)) = ?) OR (chatgpt_account_id != '' AND chatgpt_account_id = ?))",
		"chatgpt", cleanID, db.NormalizePoolEmail(cleanID), cleanID).Delete(&db.PoolAccountRecord{}).Error
}
