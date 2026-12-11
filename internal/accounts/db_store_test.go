package accounts

import (
	"testing"
	"time"

	"ai-web-free/internal/db"
)

func TestDBStore_RoundTripAndMerge(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}

	profiles := DefaultProfiles

	// 1. 创建并保存一个初始账号（仅包含 email 与 password/totp）
	acct1 := CreateAccount("", TypeFree, profiles)
	acct1.Email = "User1@Example.COM"
	acct1.Password = "SecretPass123"
	acct1.TOTPSecret = "JBSWY3DPEHPK3PXP"
	acct1.Status = StatusPending
	acct1.Proxy = "http://127.0.0.1:7890"

	if err := SaveAccountToDB(testDB, acct1); err != nil {
		t.Fatalf("SaveAccountToDB failed: %v", err)
	}

	// 2. 从数据库加载并校验
	loaded, err := LoadAccountsFromDB(testDB, profiles)
	if err != nil {
		t.Fatalf("LoadAccountsFromDB failed: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected 1 account, got %d", len(loaded))
	}
	loadedAcct := loaded[0]
	if loadedAcct.Email != "User1@Example.COM" || loadedAcct.Password != "SecretPass123" {
		t.Errorf("loaded account credentials mismatch: %+v", loadedAcct)
	}
	if loadedAcct.Status != StatusPending || loadedAcct.Proxy != "http://127.0.0.1:7890" {
		t.Errorf("loaded account status/proxy mismatch: %+v", loadedAcct)
	}

	// 3. 模拟 Playwright 登录成功后赋予 Token，再次保存应平滑合并
	acct2 := CreateAccount("mock-jwt-token-xyz", TypeFree, profiles)
	acct2.Email = "user1@example.com"
	acct2.ChatGPTAccountID = "chatgpt-acc-888"
	acct2.Status = StatusActive
	now := time.Now().Truncate(time.Second)
	acct2.ExpiresAt = now.Add(24 * time.Hour)

	if err := SaveAccountToDB(testDB, acct2); err != nil {
		t.Fatalf("SaveAccountToDB update failed: %v", err)
	}

	loaded2, err := LoadAccountsFromDB(testDB, profiles)
	if err != nil {
		t.Fatalf("LoadAccountsFromDB failed: %v", err)
	}
	if len(loaded2) != 1 {
		t.Fatalf("expected 1 merged account, got %d", len(loaded2))
	}
	merged := loaded2[0]
	if merged.Token != "mock-jwt-token-xyz" {
		t.Errorf("expected token mock-jwt-token-xyz, got %s", merged.Token)
	}
	if merged.Password != "SecretPass123" || merged.TOTPSecret != "JBSWY3DPEHPK3PXP" {
		t.Errorf("expected password/totp to be preserved, got pass=%s totp=%s", merged.Password, merged.TOTPSecret)
	}
	if merged.ChatGPTAccountID != "chatgpt-acc-888" {
		t.Errorf("expected chatgpt account id chatgpt-acc-888, got %s", merged.ChatGPTAccountID)
	}

	// 4. 测试删除
	if err := DeleteAccountFromDB(testDB, merged.ID); err != nil {
		t.Fatalf("DeleteAccountFromDB failed: %v", err)
	}
	loaded3, _ := LoadAccountsFromDB(testDB, profiles)
	if len(loaded3) != 0 {
		t.Errorf("expected 0 accounts after delete, got %d", len(loaded3))
	}

	// 5. 批量保存测试
	accs := []*Account{
		{ID: "batch-1", Email: "b1@test.com", Type: TypeFree, Status: StatusActive},
		{ID: "batch-2", Email: "b2@test.com", Type: TypePUID, Status: StatusActive},
	}
	if err := BatchSaveAccountsToDB(testDB, accs); err != nil {
		t.Fatalf("BatchSaveAccountsToDB failed: %v", err)
	}
	loadedBatch, _ := LoadAccountsFromDB(testDB, profiles)
	if len(loadedBatch) != 2 {
		t.Fatalf("expected 2 accounts from batch, got %d", len(loadedBatch))
	}

	// 6. 空 DB 安全测试
	if err := SaveAccountToDB(nil, accs[0]); err != nil {
		t.Errorf("expected nil error on nil DB, got %v", err)
	}
	if loadedNil, err := LoadAccountsFromDB(nil, profiles); err != nil || loadedNil != nil {
		t.Errorf("expected nil on nil DB load, got %v, %v", loadedNil, err)
	}
}

func TestCreateAccountAndAccountToRecord_DeterministicID(t *testing.T) {
	jwt := makeTestJWT("Alice@Example.COM", "org-alice", 4102444800)
	acctJWT := CreateAccount(jwt, TypeFree, DefaultProfiles)
	wantID := db.DeterministicPoolAccountID("chatgpt", "alice@example.com", "org-alice")
	if acctJWT.ID != wantID {
		t.Fatalf("CreateAccount with JWT expected deterministic ID %s, got %s", wantID, acctJWT.ID)
	}

	// 空 token 创建后补填 Email，AccountToRecord 应自动收敛到确定性 ID
	acctKami := CreateAccount("", TypeFree, DefaultProfiles)
	if acctKami.ID == "" || acctKami.ID == wantID {
		t.Fatalf("unexpected initial ephemeral ID: %s", acctKami.ID)
	}
	acctKami.Email = "  ALICE@example.com "
	rec := AccountToRecord(acctKami)
	if rec.ID != wantID || acctKami.ID != wantID {
		t.Fatalf("AccountToRecord expected deterministic ID %s, got rec.ID=%s acct.ID=%s", wantID, rec.ID, acctKami.ID)
	}

	// 从 DB 加载的既有自定义 ID 不应被 AccountToRecord 篡改
	loaded := RecordToAccount(&db.PoolAccountRecord{
		ID:       "legacy-db-id",
		Provider: "chatgpt",
		Type:     "free",
		Email:    "alice@example.com",
		Status:   "active",
	}, DefaultProfiles)
	recLoaded := AccountToRecord(loaded)
	if recLoaded.ID != "legacy-db-id" {
		t.Fatalf("expected existing DB ID preserved, got %s", recLoaded.ID)
	}
}

func TestBatchSaveAccountsToDB_MultiKeyAndInputDedup(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}

	// 预置一条仅有 ChatGPTAccountID 而无 Email 的记录
	if err := testDB.Create(&db.PoolAccountRecord{
		ID:               "existing-chat-row",
		Provider:         "chatgpt",
		Type:             "free",
		ChatGPTAccountID: "org-999",
		Password:         "keep-secret",
		Status:           "pending",
		CreatedAt:        time.Now().UTC(),
		UpdatedAt:        time.Now().UTC(),
	}).Error; err != nil {
		t.Fatalf("seed existing failed: %v", err)
	}

	// 输入包含：
	// 1) 同一邮箱的大小写重复条目（应合并）
	// 2) 同时带 Email 与 ChatGPTAccountID="org-999" 的条目（应顺序匹配到 existing-chat-row，不因 Email 未命中而跳过 ChatGPTAccountID）
	aDup1 := CreateAccount("", TypeFree, DefaultProfiles)
	aDup1.Email = "Dup@Example.com"
	aDup1.Password = "pw-dup"
	aDup1.Status = StatusPending

	aDup2 := CreateAccount("tok-dup-fresh", TypeFree, DefaultProfiles)
	aDup2.Email = "dup@example.com"
	aDup2.Status = StatusActive
	aDup2.ExpiresAt = time.Now().UTC().Add(12 * time.Hour)

	aMatchChat := CreateAccount("tok-chat-999", TypeFree, DefaultProfiles)
	aMatchChat.Email = "resolved@example.com"
	aMatchChat.ChatGPTAccountID = "org-999"
	aMatchChat.Status = StatusActive

	if err := BatchSaveAccountsToDB(testDB, []*Account{aDup1, aDup2, aMatchChat}); err != nil {
		t.Fatalf("BatchSaveAccountsToDB failed: %v", err)
	}

	var count int64
	testDB.Model(&db.PoolAccountRecord{}).Count(&count)
	if count != 2 {
		t.Fatalf("expected 2 deduplicated rows in DB, got %d", count)
	}

	var gotChat db.PoolAccountRecord
	if err := testDB.First(&gotChat, "id = ?", "existing-chat-row").Error; err != nil {
		t.Fatalf("expected existing-chat-row updated in-place: %v", err)
	}
	if gotChat.Email != "resolved@example.com" || gotChat.Password != "keep-secret" || gotChat.Token != "tok-chat-999" {
		t.Fatalf("unexpected merged chat row: %+v", gotChat)
	}

	var gotDup db.PoolAccountRecord
	if err := testDB.First(&gotDup, "LOWER(TRIM(email)) = ?", "dup@example.com").Error; err != nil {
		t.Fatalf("expected dup@example.com row: %v", err)
	}
	if gotDup.Password != "pw-dup" || gotDup.Token != "tok-dup-fresh" || gotDup.Status != "active" {
		t.Fatalf("unexpected merged dup row: %+v", gotDup)
	}
}

func TestLoadAccountsFromDB_DefensiveDedup(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	if err := testDB.Exec("DROP INDEX IF EXISTS " + db.PoolAccountsProviderEmailIndex).Error; err != nil {
		t.Fatalf("drop index failed: %v", err)
	}

	now := time.Now().UTC()
	if err := testDB.Create(&[]db.PoolAccountRecord{
		{
			ID:        "old-1",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "LoadDup@Example.com",
			Password:  "pw-1",
			Status:    "pending",
			CreatedAt: now.Add(-2 * time.Hour),
			UpdatedAt: now.Add(-2 * time.Hour),
		},
		{
			ID:        "old-2",
			Provider:  "chatgpt",
			Type:      "free",
			Email:     "loaddup@example.com",
			Token:     "tok-2",
			Status:    "active",
			CreatedAt: now.Add(-1 * time.Hour),
			UpdatedAt: now.Add(-1 * time.Hour),
		},
	}).Error; err != nil {
		t.Fatalf("seed duplicates failed: %v", err)
	}

	loaded, err := LoadAccountsFromDB(testDB, DefaultProfiles)
	if err != nil {
		t.Fatalf("LoadAccountsFromDB failed: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected LoadAccountsFromDB defensive dedup to return 1 account, got %d", len(loaded))
	}
	if loaded[0].Password != "pw-1" || loaded[0].Token != "tok-2" || loaded[0].Status != StatusActive {
		t.Fatalf("unexpected merged loaded account: %+v", loaded[0])
	}
}

func TestDBStore_RemarkPreservationAndExplicitClear(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}

	profiles := DefaultProfiles
	acct := CreateAccount("tok-remark-1", TypeFree, profiles)
	acct.Email = "remark@example.com"
	acct.Status = StatusActive
	acct.Remark = "主力测试账号"

	if err := SaveAccountToDB(testDB, acct); err != nil {
		t.Fatalf("SaveAccountToDB failed: %v", err)
	}

	// 模拟无 Remark 的重导入/刷新合并，不得覆盖已有备注
	reimport := CreateAccount("tok-remark-2", TypeFree, profiles)
	reimport.Email = "remark@example.com"
	reimport.Status = StatusActive
	if err := SaveAccountToDB(testDB, reimport); err != nil {
		t.Fatalf("SaveAccountToDB merge failed: %v", err)
	}
	if reimport.Remark != "主力测试账号" {
		t.Fatalf("expected Remark to be preserved on merge, got %q", reimport.Remark)
	}

	// 通过 Pool.SetRemark + UpdateAccountRemarkInDB 显式更新与清空
	pool := NewPool([]*Account{reimport})
	if updated, ok := pool.SetRemark(reimport.ID, "更新后的备注"); !ok || updated.Remark != "更新后的备注" {
		t.Fatalf("Pool.SetRemark failed")
	}
	if err := UpdateAccountRemarkInDB(testDB, reimport); err != nil {
		t.Fatalf("UpdateAccountRemarkInDB update failed: %v", err)
	}

	// 验证 ListSnapshots 搜索可命中备注
	snaps := pool.ListSnapshots("", "", "更新后")
	if len(snaps) != 1 || snaps[0].Remark != "更新后的备注" {
		t.Fatalf("expected ListSnapshots search to match remark, got %+v", snaps)
	}

	// 显式清空备注
	pool.SetRemark(reimport.ID, "")
	if err := UpdateAccountRemarkInDB(testDB, reimport); err != nil {
		t.Fatalf("UpdateAccountRemarkInDB clear failed: %v", err)
	}
	loaded, err := LoadAccountsFromDB(testDB, profiles)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("LoadAccountsFromDB failed: len=%d err=%v", len(loaded), err)
	}
	if loaded[0].Remark != "" {
		t.Fatalf("expected cleared Remark in DB, got %q", loaded[0].Remark)
	}
}

func TestDBStore_NormalizeTransientRenewState(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}

	// 1. AccountToRecord 必须将瞬态 queued / running 归一化为 idle，保留 cooldown / idle / ""，且不篡改内存态
	cases := []struct {
		name     string
		inState  string
		wantRec  string
		wantLoad string
	}{
		{name: "queued", inState: "queued", wantRec: "idle", wantLoad: "idle"},
		{name: "running", inState: "running", wantRec: "idle", wantLoad: "idle"},
		{name: "running_upper_space", inState: " RUNNING ", wantRec: "idle", wantLoad: "idle"},
		{name: "cooldown", inState: "cooldown", wantRec: "cooldown", wantLoad: "cooldown"},
		{name: "idle", inState: "idle", wantRec: "idle", wantLoad: "idle"},
		{name: "empty", inState: "", wantRec: "", wantLoad: ""},
	}
	for _, tc := range cases {
		acct := CreateAccount("tok-"+tc.name, TypeFree, DefaultProfiles)
		acct.ID = "acc-" + tc.name
		acct.Email = tc.name + "@example.com"
		acct.Status = StatusActive
		acct.RenewState = tc.inState

		rec := AccountToRecord(acct)
		if rec.RenewState != tc.wantRec {
			t.Fatalf("AccountToRecord(%q): want %q, got %q", tc.inState, tc.wantRec, rec.RenewState)
		}
		if acct.RenewState != tc.inState {
			t.Fatalf("AccountToRecord must not mutate in-memory RenewState: want %q, got %q", tc.inState, acct.RenewState)
		}

		// RecordToAccount 也必须将遗留 DB 中的瞬态状态归一化为 idle
		legacyRec := &db.PoolAccountRecord{
			ID:         "legacy-" + tc.name,
			Provider:   "chatgpt",
			Type:       "free",
			Email:      "legacy-" + tc.name + "@example.com",
			Status:     "active",
			RenewState: tc.inState,
		}
		restored := RecordToAccount(legacyRec, DefaultProfiles)
		if restored.RenewState != tc.wantLoad {
			t.Fatalf("RecordToAccount(%q): want %q, got %q", tc.inState, tc.wantLoad, restored.RenewState)
		}
	}

	// 2. 端到端落库与历史脏记录加载：
	//    SaveAccountToDB 不会将 running 写入 DB；且即便 DB 中存在历史 queued/running 脏行，LoadAccountsFromDB 也会恢复为 idle，保留 cooldown。
	liveRunning := CreateAccount("tok-live", TypeFree, DefaultProfiles)
	liveRunning.ID = "db-live-running"
	liveRunning.Email = "live-running@example.com"
	liveRunning.Status = StatusActive
	liveRunning.RenewState = "running"
	if err := SaveAccountToDB(testDB, liveRunning); err != nil {
		t.Fatalf("SaveAccountToDB failed: %v", err)
	}
	var persisted db.PoolAccountRecord
	if err := testDB.First(&persisted, "id = ?", liveRunning.ID).Error; err != nil {
		t.Fatalf("query persisted row failed: %v", err)
	}
	if persisted.RenewState != "idle" {
		t.Fatalf("expected persisted renew_state=idle for live running account, got %q", persisted.RenewState)
	}

	now := time.Now().UTC()
	if err := testDB.Create(&[]db.PoolAccountRecord{
		{
			ID:         "legacy-queued-row",
			Provider:   "chatgpt",
			Type:       "free",
			Email:      "legacy-queued@example.com",
			Status:     "expired",
			RenewState: "queued",
			CreatedAt:  now,
			UpdatedAt:  now,
		},
		{
			ID:         "legacy-running-row",
			Provider:   "chatgpt",
			Type:       "free",
			Email:      "legacy-running@example.com",
			Status:     "expired",
			RenewState: "running",
			CreatedAt:  now,
			UpdatedAt:  now,
		},
		{
			ID:         "legacy-cooldown-row",
			Provider:   "chatgpt",
			Type:       "free",
			Email:      "legacy-cooldown@example.com",
			Status:     "expired",
			RenewState: "cooldown",
			CreatedAt:  now,
			UpdatedAt:  now,
		},
	}).Error; err != nil {
		t.Fatalf("seed legacy rows failed: %v", err)
	}

	loaded, err := LoadAccountsFromDB(testDB, DefaultProfiles)
	if err != nil {
		t.Fatalf("LoadAccountsFromDB failed: %v", err)
	}
	stateByID := make(map[string]string, len(loaded))
	for _, a := range loaded {
		stateByID[a.ID] = a.RenewState
	}
	if stateByID["legacy-queued-row"] != "idle" {
		t.Fatalf("expected legacy-queued-row normalized to idle, got %q", stateByID["legacy-queued-row"])
	}
	if stateByID["legacy-running-row"] != "idle" {
		t.Fatalf("expected legacy-running-row normalized to idle, got %q", stateByID["legacy-running-row"])
	}
	if stateByID["legacy-cooldown-row"] != "cooldown" {
		t.Fatalf("expected legacy-cooldown-row preserved as cooldown, got %q", stateByID["legacy-cooldown-row"])
	}
}
