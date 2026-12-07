package db

import (
	"context"
	"testing"
	"time"
)

func TestDeterministicPoolAccountID(t *testing.T) {
	id1 := DeterministicPoolAccountID("chatgpt", "User@Example.COM", "")
	id2 := DeterministicPoolAccountID("", "  user@example.com  ", "org-other")
	if id1 == "" || id1 != id2 {
		t.Fatalf("expected identical deterministic IDs for normalized email, got %q vs %q", id1, id2)
	}

	idGrok := DeterministicPoolAccountID("grok", "user@example.com", "")
	if idGrok == id1 {
		t.Fatalf("expected different deterministic IDs across providers, both got %q", id1)
	}

	idChat1 := DeterministicPoolAccountID("chatgpt", "", "org-123")
	idChat2 := DeterministicPoolAccountID("chatgpt", "   ", " org-123 ")
	if idChat1 == "" || idChat1 != idChat2 {
		t.Fatalf("expected identical deterministic IDs for chatgpt_account_id fallback, got %q vs %q", idChat1, idChat2)
	}

	idRand1 := DeterministicPoolAccountID("chatgpt", "", "")
	idRand2 := DeterministicPoolAccountID("chatgpt", "", "")
	if idRand1 == "" || idRand2 == "" || idRand1 == idRand2 {
		t.Fatalf("expected distinct random UUIDs when both email and chatgpt_account_id are empty, got %q and %q", idRand1, idRand2)
	}
}

func TestDeduplicatePoolAccounts_FourCopiesMergeAndIdempotent(t *testing.T) {
	testDB, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}

	// 模拟历史未建唯一索引的数据库：临时移除条件唯一索引后写入 4 倍重复副本
	if err := testDB.Exec("DROP INDEX IF EXISTS " + PoolAccountsProviderEmailIndex).Error; err != nil {
		t.Fatalf("drop unique index failed: %v", err)
	}

	t0 := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	t1 := t0.Add(1 * time.Hour)
	t2 := t0.Add(2 * time.Hour)
	t3 := t0.Add(3 * time.Hour)
	expOld := t0.Add(10 * time.Hour)
	expNew := t0.Add(48 * time.Hour)

	rows := []PoolAccountRecord{
		// 1) UserA x4：分散在不同副本中的凭据、更新的 token、调用次数与状态
		{
			ID:          "rand-a-1",
			Provider:    "chatgpt",
			Type:        "free",
			Email:       "UserA@Example.com",
			Password:    "passA",
			TOTPSecret:  "TOTPA",
			Status:      "pending",
			LastError:   "待浏览器登录提取 Token",
			TotalCalls:  5,
			FailedCalls: 1,
			CreatedAt:   t0,
			UpdatedAt:   t0,
		},
		{
			ID:           "rand-a-2",
			Provider:     "",
			Type:         "free",
			Email:        " usera@example.com ",
			Token:        "tok-old",
			ExpiresAt:    &expOld,
			RefreshToken: "ref-a",
			Status:       "active",
			TotalCalls:   10,
			FailedCalls:  2,
			CreatedAt:    t1,
			UpdatedAt:    t1,
		},
		{
			ID:               "rand-a-3",
			Provider:         "chatgpt",
			Type:             "puid",
			Email:            "USERA@example.com",
			Token:            "tok-newest",
			ExpiresAt:        &expNew,
			ChatGPTAccountID: "org-user-a",
			Proxy:            "http://127.0.0.1:20001",
			Status:           "active",
			TotalCalls:       3,
			FailedCalls:      0,
			CreatedAt:        t2,
			UpdatedAt:        t2,
		},
		{
			ID:           "rand-a-4",
			Provider:     "chatgpt",
			Type:         "free",
			Email:        "usera@example.com",
			SessionToken: "sess-a",
			TeamUserID:   "team-a",
			Status:       "expired",
			TotalCalls:   2,
			FailedCalls:  1,
			CreatedAt:    t3,
			UpdatedAt:    t3,
		},

		// 2) Banned@Example.com x4：1 条 banned + 3 条 active，不能被误复活
		{
			ID:        "rand-b-1",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "banned@example.com",
			Password:  "passB",
			Status:    "banned",
			LastError: "account_deactivated",
			CreatedAt: t0,
			UpdatedAt: t1,
		},
		{
			ID:        "rand-b-2",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "BANNED@example.com",
			Token:     "tok-b-1",
			ExpiresAt: &expNew,
			Status:    "active",
			CreatedAt: t1,
			UpdatedAt: t3,
		},
		{
			ID:        "rand-b-3",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "banned@example.com",
			Status:    "active",
			CreatedAt: t2,
			UpdatedAt: t2,
		},
		{
			ID:         "rand-b-4",
			Provider:   "chatgpt",
			Type:       "free",
			Email:      "banned@example.com",
			TOTPSecret: "TOTPB",
			Status:     "pending",
			CreatedAt:  t3,
			UpdatedAt:  t3,
		},

		// 3) Restriction table banned x2：表中记录为 active，但 account_restriction_records 标记 banned
		{
			ID:        "rand-r-1",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "restr@example.com",
			Token:     "tok-r-1",
			Status:    "active",
			CreatedAt: t0,
			UpdatedAt: t1,
		},
		{
			ID:        "rand-r-2",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "RESTR@example.com",
			Password:  "passR",
			Status:    "active",
			CreatedAt: t1,
			UpdatedAt: t2,
		},

		// 4) Disabled x2：1 条 disabled + 1 条 active，保留 disabled
		{
			ID:        "rand-d-1",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "disabled@example.com",
			Status:    "disabled",
			LastError: "管理员手动禁用",
			CreatedAt: t0,
			UpdatedAt: t1,
		},
		{
			ID:        "rand-d-2",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "disabled@example.com",
			Password:  "passD",
			Status:    "active",
			CreatedAt: t1,
			UpdatedAt: t2,
		},

		// 5) 2 条无邮箱的 noauth 账号：允许并存且不受邮箱唯一索引限制
		{
			ID:        "noauth-1",
			Provider:  "chatgpt",
			Type:      "noauth",
			Token:     "uuid-1",
			Status:    "active",
			CreatedAt: t0,
			UpdatedAt: t0,
		},
		{
			ID:        "noauth-2",
			Provider:  "chatgpt",
			Type:      "noauth",
			Token:     "uuid-2",
			Status:    "active",
			CreatedAt: t1,
			UpdatedAt: t1,
		},
	}

	if err := testDB.Create(&rows).Error; err != nil {
		t.Fatalf("seed duplicate rows failed: %v", err)
	}
	if err := SaveRestrictionToDB(testDB, "restr@example.com", "banned", "风控封禁"); err != nil {
		t.Fatalf("SaveRestrictionToDB failed: %v", err)
	}

	summary, err := DeduplicatePoolAccounts(testDB)
	if err != nil {
		t.Fatalf("DeduplicatePoolAccounts failed: %v", err)
	}
	if summary.TotalBefore != 14 || summary.TotalAfter != 6 || summary.DuplicateGroups != 4 || summary.DeletedRows != 8 {
		t.Fatalf("unexpected dedup summary: %+v", summary)
	}

	if err := EnsurePoolAccountUniqueIndexes(testDB); err != nil {
		t.Fatalf("EnsurePoolAccountUniqueIndexes failed after dedup: %v", err)
	}

	// 验证 UserA 合并结果
	detUserA := DeterministicPoolAccountID("chatgpt", "usera@example.com", "")
	var gotUserA PoolAccountRecord
	if err := testDB.First(&gotUserA, "id = ?", detUserA).Error; err != nil {
		t.Fatalf("expected canonical UserA row (%s): %v", detUserA, err)
	}
	if gotUserA.Status != "active" || gotUserA.Type != "puid" {
		t.Fatalf("unexpected UserA status/type: %s / %s", gotUserA.Status, gotUserA.Type)
	}
	if gotUserA.Token != "tok-newest" || gotUserA.Password != "passA" || gotUserA.TOTPSecret != "TOTPA" ||
		gotUserA.RefreshToken != "ref-a" || gotUserA.SessionToken != "sess-a" ||
		gotUserA.ChatGPTAccountID != "org-user-a" || gotUserA.TeamUserID != "team-a" || gotUserA.Proxy != "http://127.0.0.1:20001" {
		t.Fatalf("UserA merged fields incomplete: %+v", gotUserA)
	}
	if gotUserA.TotalCalls != 20 || gotUserA.FailedCalls != 4 {
		t.Fatalf("UserA summed calls mismatch: total=%d failed=%d", gotUserA.TotalCalls, gotUserA.FailedCalls)
	}

	// 验证 banned / restriction / disabled 状态严格保留
	var gotBanned PoolAccountRecord
	if err := testDB.First(&gotBanned, "id = ?", DeterministicPoolAccountID("chatgpt", "banned@example.com", "")).Error; err != nil {
		t.Fatalf("load banned row failed: %v", err)
	}
	if gotBanned.Status != "banned" || gotBanned.LastError != "account_deactivated" || gotBanned.Password != "passB" || gotBanned.TOTPSecret != "TOTPB" {
		t.Fatalf("banned row not preserved properly: %+v", gotBanned)
	}

	var gotRestr PoolAccountRecord
	if err := testDB.First(&gotRestr, "id = ?", DeterministicPoolAccountID("chatgpt", "restr@example.com", "")).Error; err != nil {
		t.Fatalf("load restriction row failed: %v", err)
	}
	if gotRestr.Status != "banned" || gotRestr.Password != "passR" {
		t.Fatalf("restriction banned row not preserved properly: %+v", gotRestr)
	}

	var gotDisabled PoolAccountRecord
	if err := testDB.First(&gotDisabled, "id = ?", DeterministicPoolAccountID("chatgpt", "disabled@example.com", "")).Error; err != nil {
		t.Fatalf("load disabled row failed: %v", err)
	}
	if gotDisabled.Status != "disabled" || gotDisabled.Password != "passD" {
		t.Fatalf("disabled row not preserved properly: %+v", gotDisabled)
	}

	// 幂等性校验：再次运行不应产生删除或迁移
	summary2, err := DeduplicatePoolAccounts(testDB)
	if err != nil {
		t.Fatalf("second DeduplicatePoolAccounts failed: %v", err)
	}
	if summary2.DeletedRows != 0 || summary2.CanonicalMigrated != 0 || summary2.TotalAfter != 6 {
		t.Fatalf("expected idempotent second run, got %+v", summary2)
	}

	// 条件唯一索引校验：同 (provider, LOWER(TRIM(email))) 插入应被数据库拒绝
	dupInsert := PoolAccountRecord{
		ID:       "should-fail-uuid",
		Provider: "chatgpt",
		Type:     "free",
		Email:    "  usera@EXAMPLE.com ",
		Status:   "active",
	}
	if err := testDB.Create(&dupInsert).Error; err == nil {
		t.Fatal("expected unique index violation when inserting duplicate normalized email")
	}

	// 空邮箱 noauth 插入不应受唯一索引阻碍
	extraNoAuth := PoolAccountRecord{
		ID:       "noauth-3",
		Provider: "chatgpt",
		Type:     "noauth",
		Email:    "   ",
		Token:    "uuid-3",
		Status:   "active",
	}
	if err := testDB.Create(&extraNoAuth).Error; err != nil {
		t.Fatalf("expected empty-email noauth insert to succeed under partial unique index: %v", err)
	}
}

func TestSyncEngine_PoolAccountOldUUIDConflictMerge(t *testing.T) {
	localDB := openTestSQLite(t, "local_conflict.db")
	cloudDB := openTestSQLite(t, "cloud_conflict.db")

	eng := newTestSyncEngine(t, localDB, cloudDB, SyncConfig{LocalPath: "local_conflict.db"})
	ctx := context.Background()

	t1 := time.Now().UTC().Add(-20 * time.Minute).Truncate(time.Second)
	t2 := time.Now().UTC().Add(-5 * time.Minute).Truncate(time.Second)

	// 云端存在旧随机 UUID 副本（且包含较新/互补字段与一个 banned 账号）
	if err := cloudDB.Create(&[]PoolAccountRecord{
		{
			ID:        "old-random-uuid-1",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "syncdup@example.com",
			Token:     "cloud-token-1",
			Status:    "active",
			CreatedAt: t1,
			UpdatedAt: t1,
		},
		{
			ID:        "old-random-uuid-ban",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "syncban@example.com",
			Status:    "banned",
			LastError: "account_deactivated",
			CreatedAt: t1,
			UpdatedAt: t1,
		},
	}).Error; err != nil {
		t.Fatalf("seed cloudDB failed: %v", err)
	}

	// 本地使用确定性 UUID（并带本地密码，模拟尚未清理的老云端节点碰撞）
	detSyncID := DeterministicPoolAccountID("chatgpt", "syncdup@example.com", "")
	detBanID := DeterministicPoolAccountID("chatgpt", "syncban@example.com", "")
	if err := localDB.Create(&[]PoolAccountRecord{
		{
			ID:        detSyncID,
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "syncdup@example.com",
			Password:  "local-pass",
			Status:    "active",
			CreatedAt: t2,
			UpdatedAt: t2,
		},
		{
			ID:        detBanID,
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "syncban@example.com",
			Password:  "ban-pass",
			Status:    "active",
			CreatedAt: t2,
			UpdatedAt: t2,
		},
	}).Error; err != nil {
		t.Fatalf("seed localDB failed: %v", err)
	}

	// 双向同步不应因 idx_pool_accounts_provider_email 冲突失败，且两端应收敛为单一确定性主键行
	if err := eng.SyncOnce(ctx, SyncDirectionBoth); err != nil {
		t.Fatalf("SyncOnce failed on cross-ID email conflict: %v", err)
	}

	var localRows, cloudRows []PoolAccountRecord
	_ = localDB.Order("email asc").Find(&localRows).Error
	_ = cloudDB.Order("email asc").Find(&cloudRows).Error
	if len(localRows) != 2 || len(cloudRows) != 2 {
		t.Fatalf("expected 2 converged rows on both sides, got local=%d cloud=%d", len(localRows), len(cloudRows))
	}

	var gotLocalSync, gotCloudSync PoolAccountRecord
	if err := localDB.First(&gotLocalSync, "id = ?", detSyncID).Error; err != nil {
		t.Fatalf("expected local detSyncID row: %v", err)
	}
	if err := cloudDB.First(&gotCloudSync, "id = ?", detSyncID).Error; err != nil {
		t.Fatalf("expected cloud detSyncID row (old UUID replaced): %v", err)
	}
	if gotLocalSync.Password != "local-pass" || gotLocalSync.Token != "cloud-token-1" {
		t.Fatalf("expected merged password and cloud token locally, got %+v", gotLocalSync)
	}
	if gotCloudSync.Password != "local-pass" || gotCloudSync.Token != "cloud-token-1" {
		t.Fatalf("expected merged password and cloud token in cloud, got %+v", gotCloudSync)
	}

	var gotLocalBan, gotCloudBan PoolAccountRecord
	_ = localDB.First(&gotLocalBan, "id = ?", detBanID).Error
	_ = cloudDB.First(&gotCloudBan, "id = ?", detBanID).Error
	if gotLocalBan.Status != "banned" || gotCloudBan.Status != "banned" {
		t.Fatalf("expected banned status preserved across sync conflict merge, got local=%s cloud=%s", gotLocalBan.Status, gotCloudBan.Status)
	}
}

func TestPurgeBannedPoolData(t *testing.T) {
	testDB, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}

	now := time.Now().UTC()
	if err := testDB.Create(&[]PoolAccountRecord{
		{
			ID:               "ban-1",
			Provider:         "chatgpt",
			Type:             "free",
			Email:            "banned1@example.com",
			ChatGPTAccountID: "org-ban-1",
			Status:           "banned",
			CreatedAt:        now,
			UpdatedAt:        now,
		},
		{
			ID:        "active-1",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "active1@example.com",
			Status:    "active",
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "grok-ban-1",
			Provider:  "grok",
			Type:      "free",
			Email:     "grokban@example.com",
			Status:    "banned",
			CreatedAt: now,
			UpdatedAt: now,
		},
	}).Error; err != nil {
		t.Fatalf("seed accounts failed: %v", err)
	}

	_ = SaveRestrictionToDB(testDB, "banned1@example.com", "banned", "account_deactivated")
	_ = SaveRestrictionToDB(testDB, "org-ban-1", "banned", "account_deactivated")
	_ = SaveRestrictionToDB(testDB, "active1@example.com", "disabled", "keep-me")
	_ = SaveAccountProfileProxy(testDB, "home", "banned1@example.com", "http://127.0.0.1:7890")
	_ = SaveAccountProfileProxy(testDB, "home", "active1@example.com", "http://127.0.0.1:7891")
	_ = testDB.Create(&AccountRuntimeState{AccountID: "banned1@example.com", Status: "banned", UpdatedAt: now}).Error
	_ = testDB.Create(&AccountRuntimeState{AccountID: "active1@example.com", Status: "active", UpdatedAt: now}).Error

	res, err := PurgeBannedPoolData(testDB, "chatgpt", nil, true)
	if err != nil {
		t.Fatalf("PurgeBannedPoolData failed: %v", err)
	}
	if res.PoolRecordsDeleted != 1 || res.RestrictionsDeleted != 2 || res.ProfileProxiesDeleted != 1 || res.RuntimeStatesDeleted != 1 {
		t.Fatalf("unexpected purge result: %+v", res)
	}

	var cntChatGPT, cntGrok, cntRestr, cntProxy, cntState int64
	testDB.Model(&PoolAccountRecord{}).Where("provider = ?", "chatgpt").Count(&cntChatGPT)
	testDB.Model(&PoolAccountRecord{}).Where("provider = ?", "grok").Count(&cntGrok)
	testDB.Model(&AccountRestrictionRecord{}).Count(&cntRestr)
	testDB.Model(&AccountProfileProxyRecord{}).Count(&cntProxy)
	testDB.Model(&AccountRuntimeState{}).Count(&cntState)
	if cntChatGPT != 1 || cntGrok != 1 || cntRestr != 1 || cntProxy != 1 || cntState != 1 {
		t.Fatalf("unexpected remaining counts: chatgpt=%d grok=%d restr=%d proxy=%d state=%d",
			cntChatGPT, cntGrok, cntRestr, cntProxy, cntState)
	}
}
