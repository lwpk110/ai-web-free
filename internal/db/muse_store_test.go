package db

import (
	"path/filepath"
	"testing"
	"time"
)

func TestMuseStore_AutoMigrateAndLifecycleCRUD(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "muse-store.db")
	gdb, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	if sqlDB, err := gdb.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}

	// 验证三张新表与 video_task_records 增量字段均已自动迁移
	for _, model := range []any{
		&MuseSessionBindingRecord{},
		&MuseWorkspaceSyncCacheRecord{},
		&MuseWorkspaceManifestRecord{},
		&VideoTaskRecord{},
	} {
		if !gdb.Migrator().HasTable(model) {
			t.Fatalf("expected table for %T to exist after InitDB", model)
		}
	}
	for _, col := range []string{"series_id", "episode_id", "shot_id", "muse_binding_id", "muse_session_role", "muse_workspace_dir"} {
		if !gdb.Migrator().HasColumn(&VideoTaskRecord{}, col) {
			t.Fatalf("expected VideoTaskRecord column %q to exist", col)
		}
	}

	// 验证老库重新打开无损升级（幂等 AutoMigrate）
	gdb2, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("re-open InitDB failed: %v", err)
	}
	if sqlDB2, err := gdb2.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB2.Close() })
	}
	store := NewMuseStore(gdb2)

	// 1. 创建主聊 v1 与旁聊，测试查询、计数递增与 Rollover 事务链
	m1 := &MuseSessionBindingRecord{
		ScopeType:         "drama_episode",
		ScopeKey:          "drama:s1:ep01",
		SeriesID:          "s1",
		ProjectID:         "p1",
		EpisodeID:         "ep01",
		Role:              "master",
		ProtocolMode:      "native_sidechat",
		Status:            "active",
		AccountID:         "acct_1",
		AccountEmail:      "acct1@meta.local",
		UpstreamSessionID: "up_master_1",
		Title:             "[DRAMA] ep01 Master #1",
		WorkspaceDir:      "/workspace/drama/s1/ep01",
		ManifestVersion:   1,
		Generation:        1,
	}
	if err := store.CreateBinding(m1); err != nil {
		t.Fatalf("CreateBinding m1 failed: %v", err)
	}
	if m1.ID == "" || m1.RootBindingID != m1.ID {
		t.Fatalf("expected RootBindingID == ID on fresh master, got %+v", m1)
	}

	foundMaster, err := store.FindLatestActiveMasterByScope("drama:s1:ep01")
	if err != nil || foundMaster == nil || foundMaster.ID != m1.ID {
		t.Fatalf("FindLatestActiveMasterByScope failed: got=%+v err=%v", foundMaster, err)
	}

	inc, err := store.IncrementBindingStats(m1.ID, 4, 2, 55)
	if err != nil {
		t.Fatalf("IncrementBindingStats failed: %v", err)
	}
	if inc.MessageCount != 4 || inc.ShotCount != 2 || inc.LastSeq != 55 {
		t.Fatalf("unexpected incremented stats: %+v", inc)
	}

	m2 := &MuseSessionBindingRecord{
		ScopeType:         "drama_episode",
		ScopeKey:          "drama:s1:ep01",
		SeriesID:          "s1",
		ProjectID:         "p1",
		EpisodeID:         "ep01",
		Role:              "master",
		ProtocolMode:      "native_sidechat",
		AccountID:         "acct_1",
		UpstreamSessionID: "up_master_2",
		Title:             "[DRAMA] ep01 Master #2",
		WorkspaceDir:      "/workspace/drama/s1/ep01",
		ManifestVersion:   2,
	}
	if err := store.CommitMasterRolloverTx(inc, m2, "rollover_msgs"); err != nil {
		t.Fatalf("CommitMasterRolloverTx failed: %v", err)
	}
	// 并发/重复滚动同一旧主聊必须被拒绝
	m3Dup := *m2
	m3Dup.ID = ""
	if err := store.CommitMasterRolloverTx(inc, &m3Dup, "dup"); err == nil {
		t.Fatalf("expected error on rolling over already rolled_over master")
	}

	chain, err := store.GetRolloverChain("drama:s1:ep01", "acct_1")
	if err != nil || len(chain) != 2 {
		t.Fatalf("GetRolloverChain expected 2 entries, got %+v err=%v", chain, err)
	}
	if chain[0].Status != "rolled_over" || chain[0].NextBindingID != m2.ID || chain[0].ArchiveReason != "rollover_msgs" {
		t.Fatalf("unexpected old master in chain: %+v", chain[0])
	}
	if chain[1].Status != "active" || chain[1].PrevBindingID != m1.ID || chain[1].RootBindingID != m1.ID || chain[1].Generation != 2 {
		t.Fatalf("unexpected new master in chain: %+v", chain[1])
	}

	// 2. Manifest 幂等写入与内容变更递增版本
	savedM1, changed, err := store.UpsertManifest(&MuseWorkspaceManifestRecord{
		ScopeKey:     "drama:s1:ep01",
		ScopeType:    "drama_episode",
		WorkspaceDir: "/workspace/drama/s1/ep01",
		ManifestPath: "/workspace/drama/s1/ep01/manifest.md",
		ContentHash:  "hash_v1",
		ContentMD:    "# Manifest v1",
	})
	if err != nil || !changed || savedM1.Version != 1 {
		t.Fatalf("expected v1 created, got=%+v changed=%v err=%v", savedM1, changed, err)
	}
	savedSame, changedSame, err := store.UpsertManifest(&MuseWorkspaceManifestRecord{
		ScopeKey:     "drama:s1:ep01",
		ScopeType:    "drama_episode",
		WorkspaceDir: "/workspace/drama/s1/ep01",
		ManifestPath: "/workspace/drama/s1/ep01/manifest.md",
		ContentHash:  "hash_v1",
		ContentMD:    "# Manifest v1",
	})
	if err != nil || changedSame || savedSame.Version != 1 {
		t.Fatalf("expected unchanged v1, got=%+v changed=%v err=%v", savedSame, changedSame, err)
	}
	savedV2, changedV2, err := store.UpsertManifest(&MuseWorkspaceManifestRecord{
		ScopeKey:     "drama:s1:ep01",
		ScopeType:    "drama_episode",
		WorkspaceDir: "/workspace/drama/s1/ep01",
		ManifestPath: "/workspace/drama/s1/ep01/manifest.md",
		ContentHash:  "hash_v2",
		ContentMD:    "# Manifest v2",
	})
	if err != nil || !changedV2 || savedV2.Version != 2 {
		t.Fatalf("expected v2 bumped, got=%+v changed=%v err=%v", savedV2, changedV2, err)
	}

	// 3. SyncCache 幂等 Upsert 与 Stale 标记
	now := time.Now().UTC()
	if err := store.UpsertSyncCache(&MuseWorkspaceSyncCacheRecord{
		AccountID:     "acct_1",
		WorkspacePath: "/workspace/drama/s1/ep01/refs/char_1_abcd1234.png",
		ScopeKey:      "drama:s1:ep01",
		VaultAssetID:  "asset_1",
		ContentHash:   "abcd1234",
		FileSize:      1024,
		Status:        "synced",
		SyncedAt:      &now,
	}); err != nil {
		t.Fatalf("UpsertSyncCache failed: %v", err)
	}
	// 同 (account_id, workspace_path) 更新内容哈希
	if err := store.UpsertSyncCache(&MuseWorkspaceSyncCacheRecord{
		AccountID:     "acct_1",
		WorkspacePath: "/workspace/drama/s1/ep01/refs/char_1_abcd1234.png",
		ScopeKey:      "drama:s1:ep01",
		VaultAssetID:  "asset_1",
		ContentHash:   "efgh5678",
		FileSize:      2048,
		Status:        "synced",
	}); err != nil {
		t.Fatalf("UpsertSyncCache conflict update failed: %v", err)
	}
	cached, err := store.ListSyncCacheByAccountAndPaths("acct_1", []string{"/workspace/drama/s1/ep01/refs/char_1_abcd1234.png"})
	if err != nil || len(cached) != 1 || cached[0].ContentHash != "efgh5678" || cached[0].FileSize != 2048 {
		t.Fatalf("unexpected sync cache after upsert: %+v err=%v", cached, err)
	}
	if err := store.MarkSyncCacheStale("acct_1", "/workspace/drama/s1/ep01/refs/char_1_abcd1234.png", "remote missing"); err != nil {
		t.Fatalf("MarkSyncCacheStale failed: %v", err)
	}
	cachedDir, err := store.ListSyncCacheByWorkspaceDir("acct_1", "/workspace/drama/s1/ep01")
	if err != nil || len(cachedDir) != 1 || cachedDir[0].Status != "stale" || cachedDir[0].LastError != "remote missing" {
		t.Fatalf("unexpected sync cache after stale: %+v err=%v", cachedDir, err)
	}
}
