package db

import (
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const PoolAccountsProviderEmailIndex = "idx_pool_accounts_provider_email"

// PoolDedupSummary 记录一次号池去重清理的执行摘要。
type PoolDedupSummary struct {
	TotalBefore       int `json:"total_before"`
	TotalAfter        int `json:"total_after"`
	DuplicateGroups   int `json:"duplicate_groups"`
	DeletedRows       int `json:"deleted_rows"`
	CanonicalMigrated int `json:"canonical_migrated"`
}

// NormalizePoolProvider 归一化供应商名称（空值默认视为 chatgpt）。
func NormalizePoolProvider(provider string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		return "chatgpt"
	}
	return p
}

// NormalizePoolEmail 归一化号池邮箱（去首尾空白并转小写）。
func NormalizePoolEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// DeterministicPoolAccountID 生成基于 (provider, email) 或 (provider, chatgpt_account_id) 的确定性 UUID。
// 当两者均为空时回退随机 UUIDv4。
func DeterministicPoolAccountID(provider, email, chatgptAccountID string) string {
	normProvider := NormalizePoolProvider(provider)
	if normEmail := NormalizePoolEmail(email); normEmail != "" {
		return uuid.NewSHA1(uuid.NameSpaceURL, []byte("pool_account:"+normProvider+":email:"+normEmail)).String()
	}
	if normChatID := strings.TrimSpace(chatgptAccountID); normChatID != "" {
		return uuid.NewSHA1(uuid.NameSpaceURL, []byte("pool_account:"+normProvider+":chatgpt_id:"+normChatID)).String()
	}
	return uuid.NewString()
}

func poolStatusPriority(status string) int {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "banned":
		return 7
	case "disabled":
		return 6
	case "active":
		return 5
	case "rate_limited":
		return 4
	case "expired":
		return 3
	case "standby":
		return 2
	case "pending":
		return 1
	default:
		return 0
	}
}

func poolTypePriority(acctType string) int {
	switch strings.ToLower(strings.TrimSpace(acctType)) {
	case "puid":
		return 3
	case "free":
		return 2
	case "noauth":
		return 1
	default:
		return 0
	}
}

func recordFreshnessTime(r PoolAccountRecord) time.Time {
	if !r.UpdatedAt.IsZero() {
		return r.UpdatedAt.UTC()
	}
	return r.CreatedAt.UTC()
}

func tokenFreshnessLess(a, b PoolAccountRecord) bool {
	var expA, expB time.Time
	if a.ExpiresAt != nil {
		expA = a.ExpiresAt.UTC()
	}
	if b.ExpiresAt != nil {
		expB = b.ExpiresAt.UTC()
	}
	if !expA.Equal(expB) {
		return expA.Before(expB)
	}
	fa, fb := recordFreshnessTime(a), recordFreshnessTime(b)
	if !fa.Equal(fb) {
		return fa.Before(fb)
	}
	return a.ID < b.ID
}

// MergePoolAccountRecords 将同一账号的多个副本记录合并为单条规范记录。
// 保留优先级：banned > disabled > active > rate_limited > expired > standby > pending；
// Token 取 expires_at / updated_at 最新者；缺失凭据从其他副本补齐；调用统计累加。
func MergePoolAccountRecords(group []PoolAccountRecord, bannedReasons, disabledReasons map[string]string) PoolAccountRecord {
	if len(group) == 0 {
		return PoolAccountRecord{}
	}

	// 按更新时间倒序（同时间按创建时间倒序）便于提取最新非空字段
	byNewest := append([]PoolAccountRecord(nil), group...)
	sort.SliceStable(byNewest, func(i, j int) bool {
		fi, fj := recordFreshnessTime(byNewest[i]), recordFreshnessTime(byNewest[j])
		if !fi.Equal(fj) {
			return fi.After(fj)
		}
		if !byNewest[i].CreatedAt.Equal(byNewest[j].CreatedAt) {
			return byNewest[i].CreatedAt.After(byNewest[j].CreatedAt)
		}
		return byNewest[i].ID < byNewest[j].ID
	})

	provider := NormalizePoolProvider(byNewest[0].Provider)
	canonical := PoolAccountRecord{
		Provider: provider,
	}

	var totalCalls, failedCalls int64
	var earliestCreated time.Time
	var latestUpdated time.Time
	var latestUsed *time.Time
	var latestCooldown *time.Time
	var latestImageCooldown *time.Time

	var tokenCandidates []PoolAccountRecord
	bestType := ""
	bestTypeScore := -1
	bestStatus := ""
	bestStatusScore := -1
	bestStatusErr := ""

	var banReasonFromTable, disableReasonFromTable string

	for _, r := range byNewest {
		totalCalls += r.TotalCalls
		failedCalls += r.FailedCalls

		if !r.CreatedAt.IsZero() && (earliestCreated.IsZero() || r.CreatedAt.Before(earliestCreated)) {
			earliestCreated = r.CreatedAt
		}
		if !r.UpdatedAt.IsZero() && (latestUpdated.IsZero() || r.UpdatedAt.After(latestUpdated)) {
			latestUpdated = r.UpdatedAt
		}
		if r.LastUsed != nil && !r.LastUsed.IsZero() && (latestUsed == nil || r.LastUsed.After(*latestUsed)) {
			t := *r.LastUsed
			latestUsed = &t
		}
		if r.CooldownUntil != nil && !r.CooldownUntil.IsZero() && (latestCooldown == nil || r.CooldownUntil.After(*latestCooldown)) {
			t := *r.CooldownUntil
			latestCooldown = &t
		}
		if r.ImageCooldownUntil != nil && !r.ImageCooldownUntil.IsZero() && (latestImageCooldown == nil || r.ImageCooldownUntil.After(*latestImageCooldown)) {
			t := *r.ImageCooldownUntil
			latestImageCooldown = &t
		}

		if canonical.Email == "" && strings.TrimSpace(r.Email) != "" {
			canonical.Email = strings.TrimSpace(r.Email)
		}
		if canonical.Password == "" && r.Password != "" {
			canonical.Password = r.Password
		}
		if canonical.TOTPSecret == "" && r.TOTPSecret != "" {
			canonical.TOTPSecret = r.TOTPSecret
		}
		if canonical.RefreshToken == "" && r.RefreshToken != "" {
			canonical.RefreshToken = r.RefreshToken
		}
		if canonical.SessionToken == "" && r.SessionToken != "" {
			canonical.SessionToken = r.SessionToken
		}
		if canonical.ChatGPTAccountID == "" && strings.TrimSpace(r.ChatGPTAccountID) != "" {
			canonical.ChatGPTAccountID = strings.TrimSpace(r.ChatGPTAccountID)
		}
		if canonical.TeamUserID == "" && strings.TrimSpace(r.TeamUserID) != "" {
			canonical.TeamUserID = strings.TrimSpace(r.TeamUserID)
		}
		if canonical.Proxy == "" && strings.TrimSpace(r.Proxy) != "" {
			canonical.Proxy = strings.TrimSpace(r.Proxy)
		}
		if canonical.Remark == "" && strings.TrimSpace(r.Remark) != "" {
			canonical.Remark = strings.TrimSpace(r.Remark)
		}
		if canonical.PUID == "" && strings.TrimSpace(r.PUID) != "" {
			canonical.PUID = strings.TrimSpace(r.PUID)
		}
		if canonical.PlanType == "" && strings.TrimSpace(r.PlanType) != "" {
			canonical.PlanType = strings.TrimSpace(r.PlanType)
		}
		if canonical.RenewState == "" && r.RenewState != "" {
			canonical.RenewState = r.RenewState
			canonical.RenewFailures = r.RenewFailures
			canonical.LastRenewError = r.LastRenewError
		}

		if strings.TrimSpace(r.Token) != "" {
			tokenCandidates = append(tokenCandidates, r)
		}

		if sc := poolTypePriority(r.Type); sc > bestTypeScore {
			bestTypeScore = sc
			bestType = strings.ToLower(strings.TrimSpace(r.Type))
		}

		st := strings.ToLower(strings.TrimSpace(r.Status))
		if sc := poolStatusPriority(st); sc > bestStatusScore {
			bestStatusScore = sc
			bestStatus = st
			bestStatusErr = r.LastError
		} else if sc == bestStatusScore && bestStatusErr == "" && r.LastError != "" {
			bestStatusErr = r.LastError
		}

		if normEmail := NormalizePoolEmail(r.Email); normEmail != "" {
			if banReasonFromTable == "" && bannedReasons != nil {
				banReasonFromTable = bannedReasons[normEmail]
			}
			if disableReasonFromTable == "" && disabledReasons != nil {
				disableReasonFromTable = disabledReasons[normEmail]
			}
		}
		if chatID := strings.ToLower(strings.TrimSpace(r.ChatGPTAccountID)); chatID != "" {
			if banReasonFromTable == "" && bannedReasons != nil {
				banReasonFromTable = bannedReasons[chatID]
			}
			if disableReasonFromTable == "" && disabledReasons != nil {
				disableReasonFromTable = disabledReasons[chatID]
			}
		}
	}

	// 挑选最新 Token（优先 expires_at 最新，其次 updated_at 最新）
	if len(tokenCandidates) > 0 {
		bestTokRow := tokenCandidates[0]
		for _, cand := range tokenCandidates[1:] {
			if tokenFreshnessLess(bestTokRow, cand) {
				bestTokRow = cand
			}
		}
		canonical.Token = bestTokRow.Token
		if bestTokRow.ExpiresAt != nil {
			t := *bestTokRow.ExpiresAt
			canonical.ExpiresAt = &t
		}
		if strings.TrimSpace(bestTokRow.PlanType) != "" {
			canonical.PlanType = strings.TrimSpace(bestTokRow.PlanType)
		}
		if strings.TrimSpace(bestTokRow.PUID) != "" {
			canonical.PUID = strings.TrimSpace(bestTokRow.PUID)
		}
	}

	if bestType == "" {
		bestType = "free"
	}
	canonical.Type = bestType

	// 强制叠加 account_restriction_records 中的封禁/禁用名单
	if banReasonFromTable != "" || bestStatus == "banned" {
		canonical.Status = "banned"
		if bestStatusErr != "" && bestStatus == "banned" {
			canonical.LastError = bestStatusErr
		} else if banReasonFromTable != "" {
			canonical.LastError = banReasonFromTable
		} else {
			canonical.LastError = bestStatusErr
		}
	} else if disableReasonFromTable != "" || bestStatus == "disabled" {
		canonical.Status = "disabled"
		if bestStatusErr != "" && bestStatus == "disabled" {
			canonical.LastError = bestStatusErr
		} else if disableReasonFromTable != "" {
			canonical.LastError = disableReasonFromTable
		} else {
			canonical.LastError = bestStatusErr
		}
	} else {
		if bestStatus == "" {
			bestStatus = "active"
		}
		canonical.Status = bestStatus
		canonical.LastError = bestStatusErr
	}

	canonical.TotalCalls = totalCalls
	canonical.FailedCalls = failedCalls
	canonical.LastUsed = latestUsed
	canonical.CooldownUntil = latestCooldown
	canonical.ImageCooldownUntil = latestImageCooldown
	if earliestCreated.IsZero() {
		earliestCreated = time.Now().UTC()
	}
	canonical.CreatedAt = earliestCreated
	if latestUpdated.IsZero() {
		latestUpdated = earliestCreated
	}
	canonical.UpdatedAt = latestUpdated

	// 决定主键 ID：多行合并（或缺少 ID）时对 ChatGPT 统一收敛到确定性 UUID；
	// 单行切片去重时保留原 ID 以兼容调用方/测试中的显式主键（如 acc-1）。
	if len(group) == 1 && strings.TrimSpace(group[0].ID) != "" {
		canonical.ID = strings.TrimSpace(group[0].ID)
	} else if provider == "chatgpt" && (NormalizePoolEmail(canonical.Email) != "" || strings.TrimSpace(canonical.ChatGPTAccountID) != "") {
		canonical.ID = DeterministicPoolAccountID(provider, canonical.Email, canonical.ChatGPTAccountID)
	} else if strings.TrimSpace(byNewest[len(byNewest)-1].ID) != "" {
		canonical.ID = strings.TrimSpace(byNewest[len(byNewest)-1].ID)
	} else {
		canonical.ID = DeterministicPoolAccountID(provider, canonical.Email, canonical.ChatGPTAccountID)
	}

	return canonical
}

// groupPoolAccountRecords 将记录按 (provider, LOWER(TRIM(email))) 分组；
// 对无邮箱但有唯一归属 chatgpt_account_id 的记录自动归并到同账号组。
func groupPoolAccountRecords(records []PoolAccountRecord) [][]PoolAccountRecord {
	type groupBucket struct {
		key  string
		rows []PoolAccountRecord
	}
	var buckets []*groupBucket
	byKey := make(map[string]*groupBucket, len(records))
	// 记录每个 (provider, chatgpt_account_id) 对应的唯一邮箱组 key；若多个不同邮箱共享同一 workspace ID，则标记为歧义避免误合并
	chatIDOwner := make(map[string]string)
	ambiguousChatID := make(map[string]bool)

	addToBucket := func(key string, r PoolAccountRecord) *groupBucket {
		b, ok := byKey[key]
		if !ok {
			b = &groupBucket{key: key}
			byKey[key] = b
			buckets = append(buckets, b)
		}
		b.rows = append(b.rows, r)
		return b
	}

	var noEmailRows []PoolAccountRecord
	for _, r := range records {
		prov := NormalizePoolProvider(r.Provider)
		normEmail := NormalizePoolEmail(r.Email)
		if normEmail == "" {
			noEmailRows = append(noEmailRows, r)
			continue
		}
		key := "email:" + prov + ":" + normEmail
		addToBucket(key, r)
		if chatID := strings.TrimSpace(r.ChatGPTAccountID); chatID != "" {
			ck := prov + ":" + chatID
			if prev, exists := chatIDOwner[ck]; exists && prev != key {
				ambiguousChatID[ck] = true
			} else {
				chatIDOwner[ck] = key
			}
		}
	}

	for _, r := range noEmailRows {
		prov := NormalizePoolProvider(r.Provider)
		if chatID := strings.TrimSpace(r.ChatGPTAccountID); chatID != "" {
			ck := prov + ":" + chatID
			if ownerKey, ok := chatIDOwner[ck]; ok && !ambiguousChatID[ck] {
				addToBucket(ownerKey, r)
				continue
			}
			addToBucket("chatid:"+ck, r)
			continue
		}
		addToBucket("id:"+prov+":"+strings.TrimSpace(r.ID), r)
	}

	out := make([][]PoolAccountRecord, 0, len(buckets))
	for _, b := range buckets {
		out = append(out, b.rows)
	}
	return out
}

// DeduplicatePoolAccountSlice 在内存中对 PoolAccountRecord 切片按 (provider, normalized email) 去重合并。
func DeduplicatePoolAccountSlice(records []PoolAccountRecord, bannedReasons, disabledReasons map[string]string) ([]PoolAccountRecord, int) {
	if len(records) == 0 {
		return nil, 0
	}
	groups := groupPoolAccountRecords(records)
	out := make([]PoolAccountRecord, 0, len(groups))
	for _, g := range groups {
		out = append(out, MergePoolAccountRecords(g, bannedReasons, disabledReasons))
	}
	return out, len(records) - len(out)
}

// DeduplicatePoolAccounts 幂等清理数据库中重复的 pool_account_records，
// 按 (provider, LOWER(TRIM(email)))（及无邮箱的 chatgpt_account_id）合并为单一确定性主键记录。
func DeduplicatePoolAccounts(database *gorm.DB) (PoolDedupSummary, error) {
	var summary PoolDedupSummary
	if database == nil {
		return summary, nil
	}

	var records []PoolAccountRecord
	if err := database.Order("created_at asc, id asc").Find(&records).Error; err != nil {
		return summary, fmt.Errorf("load pool_account_records for dedup: %w", err)
	}
	summary.TotalBefore = len(records)
	if len(records) == 0 {
		return summary, nil
	}

	bannedReasons := LoadRestrictionsFromDB(database, "banned")
	disabledReasons := LoadRestrictionsFromDB(database, "disabled")

	groups := groupPoolAccountRecords(records)
	summary.TotalAfter = len(groups)

	now := time.Now().UTC()
	var allDeleteIDs []string
	var toUpsert []PoolAccountRecord

	for _, g := range groups {
		canonical := MergePoolAccountRecords(g, bannedReasons, disabledReasons)
		if canonical.Provider == "chatgpt" && (NormalizePoolEmail(canonical.Email) != "" || strings.TrimSpace(canonical.ChatGPTAccountID) != "") {
			canonical.ID = DeterministicPoolAccountID(canonical.Provider, canonical.Email, canonical.ChatGPTAccountID)
		}

		// 若本就只有 1 条且主键、provider 已规范，直接跳过避免无谓写库
		if len(g) == 1 && g[0].ID == canonical.ID && g[0].Provider == canonical.Provider {
			continue
		}

		if len(g) > 1 {
			summary.DuplicateGroups++
			summary.DeletedRows += len(g) - 1
		}
		if len(g) == 1 && g[0].ID != canonical.ID {
			summary.CanonicalMigrated++
		}
		if canonical.UpdatedAt.Before(now) && len(g) > 1 {
			canonical.UpdatedAt = now
		}

		for _, r := range g {
			if r.ID != "" && r.ID != canonical.ID {
				allDeleteIDs = append(allDeleteIDs, r.ID)
			}
		}
		toUpsert = append(toUpsert, canonical)
	}

	if len(allDeleteIDs) > 0 || len(toUpsert) > 0 {
		if err := database.Transaction(func(tx *gorm.DB) error {
			for _, chunk := range chunkStrings(allDeleteIDs, 400) {
				if err := tx.Where("id IN ?", chunk).Delete(&PoolAccountRecord{}).Error; err != nil {
					return err
				}
			}
			if len(toUpsert) > 0 {
				if err := tx.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "id"}},
					UpdateAll: true,
				}).CreateInBatches(&toUpsert, 100).Error; err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return summary, fmt.Errorf("batch deduplicate pool_account_records: %w", err)
		}
	}

	if summary.DeletedRows > 0 || summary.CanonicalMigrated > 0 {
		log.Printf("[DB Dedup] 已完成号池去重收敛：%d -> %d 条记录（清理重复组 %d 个，删除冗余 %d 条，主键规范化 %d 条）",
			summary.TotalBefore, summary.TotalAfter, summary.DuplicateGroups, summary.DeletedRows, summary.CanonicalMigrated)
	}
	return summary, nil
}

// EnsurePoolAccountUniqueIndexes 在 SQLite / PostgreSQL 上为 pool_account_records 建立条件唯一索引，
// 防止同供应商同邮箱重复插入。调用前应先执行 DeduplicatePoolAccounts。
func EnsurePoolAccountUniqueIndexes(database *gorm.DB) error {
	if database == nil || database.Dialector == nil {
		return nil
	}
	switch database.Dialector.Name() {
	case "sqlite", "postgres":
		stmt := fmt.Sprintf(
			`CREATE UNIQUE INDEX IF NOT EXISTS %s ON pool_account_records (provider, LOWER(TRIM(email))) WHERE TRIM(email) != ''`,
			PoolAccountsProviderEmailIndex,
		)
		if err := database.Exec(stmt).Error; err != nil {
			return fmt.Errorf("create unique index %s: %w", PoolAccountsProviderEmailIndex, err)
		}
	}
	return nil
}

// mergePoolAccountConflictOnSync 处理同步过程中跨 PK 的 (provider, email) 冲突：
// 当 incoming 与目标库 existing 邮箱相同但 PK 不同时，合并为单一记录并返回应删除的旧 PK（若有）。
func mergePoolAccountConflictOnSync(existing, incoming PoolAccountRecord) (merged PoolAccountRecord, deleteID string) {
	normProv := NormalizePoolProvider(incoming.Provider)
	existingProv := NormalizePoolProvider(existing.Provider)
	if normProv == "" {
		normProv = existingProv
	}

	detID := DeterministicPoolAccountID(normProv, incoming.Email, incoming.ChatGPTAccountID)
	incomingIsDet := incoming.ID == detID && (NormalizePoolEmail(incoming.Email) != "" || strings.TrimSpace(incoming.ChatGPTAccountID) != "")
	existingIsDet := existing.ID == detID && (NormalizePoolEmail(existing.Email) != "" || strings.TrimSpace(existing.ChatGPTAccountID) != "")

	// 选择时间上更晚的记录作为可变字段（token/status/last_error）主来源
	newer := existing
	older := incoming
	if !recordFreshnessTime(incoming).Before(recordFreshnessTime(existing)) {
		newer = incoming
		older = existing
	}

	merged = newer
	merged.Provider = normProv
	if strings.TrimSpace(merged.Email) == "" {
		merged.Email = strings.TrimSpace(older.Email)
	} else {
		merged.Email = strings.TrimSpace(merged.Email)
	}
	if merged.Password == "" {
		merged.Password = older.Password
	}
	if merged.TOTPSecret == "" {
		merged.TOTPSecret = older.TOTPSecret
	}
	if merged.RefreshToken == "" {
		merged.RefreshToken = older.RefreshToken
	}
	if merged.SessionToken == "" {
		merged.SessionToken = older.SessionToken
	}
	if merged.Token == "" {
		merged.Token = older.Token
		if merged.ExpiresAt == nil && older.ExpiresAt != nil {
			t := *older.ExpiresAt
			merged.ExpiresAt = &t
		}
	}
	if strings.TrimSpace(merged.ChatGPTAccountID) == "" {
		merged.ChatGPTAccountID = strings.TrimSpace(older.ChatGPTAccountID)
	}
	if strings.TrimSpace(merged.TeamUserID) == "" {
		merged.TeamUserID = strings.TrimSpace(older.TeamUserID)
	}
	if strings.TrimSpace(merged.Proxy) == "" {
		merged.Proxy = strings.TrimSpace(older.Proxy)
	}
	if strings.TrimSpace(merged.Remark) == "" {
		merged.Remark = strings.TrimSpace(older.Remark)
	}
	if strings.TrimSpace(merged.PUID) == "" {
		merged.PUID = strings.TrimSpace(older.PUID)
	}
	if strings.TrimSpace(merged.PlanType) == "" {
		merged.PlanType = strings.TrimSpace(older.PlanType)
	}

	// 保护 banned / disabled 不被另一副本误复活
	exStatus := strings.ToLower(strings.TrimSpace(existing.Status))
	inStatus := strings.ToLower(strings.TrimSpace(incoming.Status))
	if exStatus == "banned" || inStatus == "banned" {
		merged.Status = "banned"
		if merged.LastError == "" {
			if exStatus == "banned" && existing.LastError != "" {
				merged.LastError = existing.LastError
			} else if inStatus == "banned" && incoming.LastError != "" {
				merged.LastError = incoming.LastError
			}
		}
	} else if exStatus == "disabled" || inStatus == "disabled" {
		merged.Status = "disabled"
		if merged.LastError == "" {
			if exStatus == "disabled" && existing.LastError != "" {
				merged.LastError = existing.LastError
			} else if inStatus == "disabled" && incoming.LastError != "" {
				merged.LastError = incoming.LastError
			}
		}
	}

	if older.TotalCalls > merged.TotalCalls {
		merged.TotalCalls = older.TotalCalls
	}
	if older.FailedCalls > merged.FailedCalls {
		merged.FailedCalls = older.FailedCalls
	}
	if !older.CreatedAt.IsZero() && (merged.CreatedAt.IsZero() || older.CreatedAt.Before(merged.CreatedAt)) {
		merged.CreatedAt = older.CreatedAt
	}
	if older.LastUsed != nil && (merged.LastUsed == nil || older.LastUsed.After(*merged.LastUsed)) {
		t := *older.LastUsed
		merged.LastUsed = &t
	}

	// 决定保留主键：优先确定性 UUID，否则保留目标库已存在的 PK
	if incomingIsDet && !existingIsDet {
		merged.ID = incoming.ID
		deleteID = existing.ID
	} else {
		merged.ID = existing.ID
	}
	return merged, deleteID
}

// BannedPurgeDBResult 记录一次封禁账号关联数据库清理的统计摘要。
type BannedPurgeDBResult struct {
	PoolRecordsDeleted    int64    `json:"pool_records_deleted"`
	RestrictionsDeleted   int64    `json:"restrictions_deleted"`
	ProfileProxiesDeleted int64    `json:"profile_proxies_deleted"`
	RuntimeStatesDeleted  int64    `json:"runtime_states_deleted"`
	CleanedIdentifiers    []string `json:"-"`
}

func providerScopeQuery(tx *gorm.DB, provider string) *gorm.DB {
	normProv := strings.ToLower(strings.TrimSpace(provider))
	switch normProv {
	case "":
		return tx
	case "chatgpt":
		return tx.Where("(LOWER(TRIM(provider)) = ? OR provider = '')", "chatgpt")
	default:
		return tx.Where("LOWER(TRIM(provider)) = ?", normProv)
	}
}

// PurgeBannedPoolData 在单一事务内彻底清理指定供应商下所有封禁账号的持久化记录、
// 粘性代理绑定、运行态及（可选）封禁黑名单记录。
func PurgeBannedPoolData(database *gorm.DB, provider string, identifiers []string, clearRestrictions bool) (BannedPurgeDBResult, error) {
	var res BannedPurgeDBResult
	if database == nil {
		return res, nil
	}

	rawSet := make(map[string]struct{}, len(identifiers))
	lowerSet := make(map[string]struct{}, len(identifiers))
	addIdent := func(v string) {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return
		}
		rawSet[trimmed] = struct{}{}
		lowerSet[strings.ToLower(trimmed)] = struct{}{}
	}
	for _, id := range identifiers {
		addIdent(id)
	}

	err := database.Transaction(func(tx *gorm.DB) error {
		rawList := make([]string, 0, len(rawSet))
		for k := range rawSet {
			rawList = append(rawList, k)
		}
		lowerList := make([]string, 0, len(lowerSet))
		for k := range lowerSet {
			lowerList = append(lowerList, k)
		}

		// 1. 查询所有待清理的 pool_account_records（状态为 banned 或命中内存封禁标识）
		var matchedRows []PoolAccountRecord
		q := providerScopeQuery(tx.Model(&PoolAccountRecord{}), provider)
		if len(rawList) > 0 || len(lowerList) > 0 {
			q = q.Where(
				"LOWER(TRIM(status)) = ? OR id IN ? OR (email != '' AND LOWER(TRIM(email)) IN ?) OR (chatgpt_account_id != '' AND chatgpt_account_id IN ?)",
				"banned", rawList, lowerList, rawList,
			)
		} else {
			q = q.Where("LOWER(TRIM(status)) = ?", "banned")
		}
		if err := q.Find(&matchedRows).Error; err != nil {
			return fmt.Errorf("query banned pool_account_records: %w", err)
		}

		poolIDs := make([]string, 0, len(matchedRows))
		for _, r := range matchedRows {
			if r.ID != "" {
				poolIDs = append(poolIDs, r.ID)
			}
			addIdent(r.ID)
			addIdent(r.Email)
			addIdent(r.ChatGPTAccountID)
		}

		// 重建合并后的标识集合
		rawList = rawList[:0]
		for k := range rawSet {
			rawList = append(rawList, k)
		}
		lowerList = lowerList[:0]
		for k := range lowerSet {
			lowerList = append(lowerList, k)
		}
		res.CleanedIdentifiers = append([]string(nil), lowerList...)

		for _, chunk := range chunkStrings(poolIDs, 400) {
			delTx := tx.Where("id IN ?", chunk).Delete(&PoolAccountRecord{})
			if delTx.Error != nil {
				return fmt.Errorf("delete banned pool_account_records: %w", delTx.Error)
			}
			res.PoolRecordsDeleted += delTx.RowsAffected
		}

		for _, chunk := range chunkStrings(lowerList, 400) {
			proxyTx := tx.Where("LOWER(TRIM(account_key)) IN ?", chunk).Delete(&AccountProfileProxyRecord{})
			if proxyTx.Error != nil {
				return fmt.Errorf("delete banned account_profile_proxies: %w", proxyTx.Error)
			}
			res.ProfileProxiesDeleted += proxyTx.RowsAffected

			stateTx := tx.Where("LOWER(TRIM(account_id)) IN ?", chunk).Delete(&AccountRuntimeState{})
			if stateTx.Error != nil {
				return fmt.Errorf("delete banned account_runtime_states: %w", stateTx.Error)
			}
			res.RuntimeStatesDeleted += stateTx.RowsAffected
		}
		for _, chunk := range chunkStrings(rawList, 400) {
			stateTx := tx.Where("account_id IN ?", chunk).Delete(&AccountRuntimeState{})
			if stateTx.Error != nil {
				return fmt.Errorf("delete banned account_runtime_states by raw id: %w", stateTx.Error)
			}
			res.RuntimeStatesDeleted += stateTx.RowsAffected
		}

		if clearRestrictions {
			for _, chunk := range chunkStrings(lowerList, 400) {
				restTx := tx.Where("type = ? AND id IN ?", "banned", chunk).Delete(&AccountRestrictionRecord{})
				if restTx.Error != nil {
					return fmt.Errorf("delete banned account_restriction_records: %w", restTx.Error)
				}
				res.RestrictionsDeleted += restTx.RowsAffected
			}
		}
		return nil
	})

	return res, err
}
