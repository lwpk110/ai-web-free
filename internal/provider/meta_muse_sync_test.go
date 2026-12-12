package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ai-web-free/internal/db"
)

func seedTestVaultAsset(t *testing.T, gdb *db.MuseStore, id, assetType, title, mimeType string, data []byte) string {
	t.Helper()
	sum := sha256.Sum256(data)
	hashHex := hex.EncodeToString(sum[:])
	rec := db.UserAsset{
		ID:          id,
		Type:        assetType,
		Title:       title,
		Description: title + " description",
		StorageType: "blob",
		BlobData:    append([]byte(nil), data...),
		FileSize:    int64(len(data)),
		MimeType:    mimeType,
		ContentHash: hashHex,
	}
	if err := db.GetDB().Create(&rec).Error; err != nil {
		t.Fatalf("create test UserAsset %s: %v", id, err)
	}
	return hashHex
}

func TestMuseWorkspaceSyncer_CrossAccountLazySyncCacheHitAndSingleflight(t *testing.T) {
	var writeCount atomic.Int32
	mockT := &mockMuseChatTransport{}
	mockT.writeWSFileFn = func(_ context.Context, _ *metaMuseSession, workspacePath string, data []byte, _ string) error {
		writeCount.Add(1)
		mockT.mu.Lock()
		if mockT.writtenWSFiles == nil {
			mockT.writtenWSFiles = make(map[string][]byte)
		}
		mockT.writtenWSFiles[normalizeMuseWorkspacePath(workspacePath, "")] = append([]byte(nil), data...)
		mockT.mu.Unlock()
		return nil
	}

	p, store := newTestMuseProviderWithStore(t, mockT)
	charBytes := []byte("PNG-CHAR-LINWAN-V1")
	unusedBytes := []byte("PNG-UNUSED-PROP-V1")
	charHash := seedTestVaultAsset(t, store, "ua_char_1", "character", "林晚", "image/png", charBytes)
	_ = seedTestVaultAsset(t, store, "ua_unused_2", "prop", "闲置道具", "image/png", unusedBytes)

	acctA := p.sessions[0]
	acctB := p.sessions[1]
	syncer := p.GetSyncer()

	// 1. 首次向账号 A 按需懒同步 ua_char_1（不触发 ua_unused_2）
	res1, err := syncer.SyncAssetsToAccount(context.Background(), acctA, MuseSyncRequest{
		SeriesID:      "ser_1",
		EpisodeNumber: 1,
		ProjectTitle:  "第一集",
		VaultAssetIDs: []string{"ua_char_1"},
	})
	if err != nil {
		t.Fatalf("SyncAssetsToAccount #1 failed: %v", err)
	}
	if len(res1.Synced) < 2 { // ref + manifest.md
		t.Fatalf("expected ref + manifest synced, got %+v", res1)
	}
	if len(res1.Skipped) != 0 {
		t.Fatalf("expected 0 skipped on cold sync, got %+v", res1.Skipped)
	}
	if cnt, err := store.CountSyncedAccountsByVaultAssetID("ua_char_1"); err != nil || cnt != 1 {
		t.Fatalf("expected synced account count=1, got %d err=%v", cnt, err)
	}
	// 确认未请求同步的 ua_unused_2 绝不会被全量同步
	if unusedCached, _ := store.ListSyncCacheByAccountAndScope(acctA.SessionID, res1.ScopeKey); len(unusedCached) > 0 {
		for _, item := range unusedCached {
			if item.VaultAssetID == "ua_unused_2" {
				t.Fatalf("unexpected eager sync of unused asset ua_unused_2")
			}
		}
	}

	// 2. 同一账号 A 再次同步相同内容：应命中 SHA-256 缓存，0 次重传
	writesBeforeHit := writeCount.Load()
	resHit, err := syncer.SyncAssetsToAccount(context.Background(), acctA, MuseSyncRequest{
		SeriesID:      "ser_1",
		EpisodeNumber: 1,
		VaultAssetIDs: []string{"ua_char_1"},
	})
	if err != nil {
		t.Fatalf("SyncAssetsToAccount cache-hit failed: %v", err)
	}
	if len(resHit.Skipped) != 1 || resHit.Skipped[0].VaultAssetID != "ua_char_1" {
		t.Fatalf("expected ua_char_1 skipped on cache hit, got %+v", resHit)
	}
	if writeCount.Load() != writesBeforeHit {
		t.Fatalf("expected 0 upstream writes on cache hit, writes went %d -> %d", writesBeforeHit, writeCount.Load())
	}

	// 3. 账号切换至 B：仅传入 WorkspaceRefs（sandbox://workspace/.../refs/...），应自动反查资产库并并发 singleflight 懒同步到 B
	expectedRefPath := "/workspace/drama/ser_1/ep01/refs/character_ua_char_1_" + charHash[:8] + ".png"
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var syncErrs []error
	writesBeforeB := writeCount.Load()
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, sErr := syncer.SyncAssetsToAccount(context.Background(), acctB, MuseSyncRequest{
				ScopeKey:      res1.ScopeKey,
				WorkspaceRefs: []string{ToSandboxWorkspaceURI(expectedRefPath)},
			})
			if sErr != nil {
				errMu.Lock()
				syncErrs = append(syncErrs, sErr)
				errMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(syncErrs) > 0 {
		t.Fatalf("concurrent SyncAssetsToAccount to acctB errors: %v", syncErrs)
	}
	// 期望对 ua_char_1 仅写入 1 次（singleflight 合并并发写），外加 manifest.md
	if delta := writeCount.Load() - writesBeforeB; delta > 2 {
		t.Fatalf("expected singleflight deduplicated writes <= 2 (ref + manifest), got %d", delta)
	}
	if cnt, err := store.CountSyncedAccountsByVaultAssetID("ua_char_1"); err != nil || cnt != 2 {
		t.Fatalf("expected synced account count=2 after acctB sync, got %d err=%v", cnt, err)
	}

	// 4. 上游沙箱文件过期缺失（VerifyUpstream=true, Stat 返回 os.ErrNotExist）：标 stale 并触发 1 次重传
	mockT.mu.Lock()
	delete(mockT.writtenWSFiles, expectedRefPath)
	mockT.mu.Unlock()
	resVerify, err := syncer.SyncAssetsToAccount(context.Background(), acctB, MuseSyncRequest{
		ScopeKey:       res1.ScopeKey,
		VaultAssetIDs:  []string{"ua_char_1"},
		VerifyUpstream: true,
	})
	if err != nil {
		t.Fatalf("VerifyUpstream re-sync failed: %v", err)
	}
	if len(resVerify.Synced) == 0 || resVerify.Synced[0].Path != expectedRefPath {
		t.Fatalf("expected re-upload after upstream missing, got %+v", resVerify)
	}
}

func TestMuseWorkspaceSyncer_L3DOMUploadFallbackAndSendLazySync(t *testing.T) {
	mockT := &mockMuseChatTransport{
		writeWSFileFn: func(_ context.Context, _ *metaMuseSession, _ string, _ []byte, _ string) error {
			return errors.New("unknown method fs.write")
		},
		sendOutcome: &museChatSendOutcome{
			NewMessages: []MuseChatMessage{
				{MessageID: "u1", Seq: 1, Role: "user", Text: "生成"},
				{MessageID: "a1", Seq: 2, Role: "assistant", Text: "完成"},
			},
		},
	}
	p, store := newTestMuseProviderWithStore(t, mockT)
	sceneBytes := []byte("PNG-SCENE-ROOFTOP")
	_ = seedTestVaultAsset(t, store, "ua_scene_1", "scene", "天台夜景", "image/png", sceneBytes)

	acct := p.sessions[0]
	// 1. 直接验证 SyncAssetsToAccount 在 L3 下生成 FallbackUploads 并在 MarkFallbackUploadsSynced 后写为 synced
	res, err := p.GetSyncer().SyncAssetsToAccount(context.Background(), acct, MuseSyncRequest{
		BatchID:       "batch_l3",
		WorkspaceRefs: []string{"vault:ua_scene_1"},
	})
	if err != nil {
		t.Fatalf("L3 SyncAssetsToAccount failed: %v", err)
	}
	defer CleanupMuseFallbackUploads(res.FallbackUploads)
	if len(res.FallbackUploads) != 1 || res.FallbackUploads[0].VaultAssetID != "ua_scene_1" || res.FallbackUploads[0].LocalTempPath == "" {
		t.Fatalf("expected 1 L3 fallback upload with temp file, got %+v", res.FallbackUploads)
	}
	if _, statErr := os.Stat(res.FallbackUploads[0].LocalTempPath); statErr != nil {
		t.Fatalf("expected temp file to exist at %q: %v", res.FallbackUploads[0].LocalTempPath, statErr)
	}
	if len(res.ResolvedRefs) != 1 || !strings.HasPrefix(res.ResolvedRefs[0], "sandbox://workspace/studio/batch_l3/refs/") {
		t.Fatalf("expected vault:ua_scene_1 replaced with sandbox:// URI, got %+v", res.ResolvedRefs)
	}

	p.GetSyncer().MarkFallbackUploadsSynced(acct.SessionID, res.ScopeKey, res.FallbackUploads)
	cached, err := store.ListSyncCacheByAccountAndScope(acct.SessionID, res.ScopeKey)
	if err != nil || len(cached) != 1 || cached[0].Status != "synced" || cached[0].SyncMethod != MuseSyncMethodDOMUploadFallback {
		t.Fatalf("expected dom_upload_fallback synced in cache, got %+v err=%v", cached, err)
	}

	// 2. 验证 StartMuseChatSend 发送前自动解析 vault:<id> 并透传 sandbox:// 引用与 ExtraUploadLocalPaths
	_ = seedTestVaultAsset(t, store, "ua_prop_2", "prop", "机械怀表", "image/png", []byte("PNG-PROP-WATCH"))
	task, err := p.StartMuseChatSend(acct.SessionID, MuseChatSendRequest{
		ScopeKey:           "studio:batch:batch_l3_send",
		AutoCreateSideChat: true,
		WorkspaceRefs:      []string{"vault:ua_prop_2"},
		Prompt:             "让角色拿起怀表特写",
	})
	if err != nil {
		t.Fatalf("StartMuseChatSend failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, ok := p.GetMuseChatTask(acct.SessionID, task.TaskID)
		if ok && (cur.Status == "SUCCEEDED" || cur.Status == "FAILED") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	finalTask, _ := p.GetMuseChatTask(acct.SessionID, task.TaskID)
	if finalTask == nil || finalTask.Status != "SUCCEEDED" {
		t.Fatalf("expected send task SUCCEEDED, got %+v", finalTask)
	}
	mockT.mu.Lock()
	defer mockT.mu.Unlock()
	if len(mockT.sentRequests) != 1 {
		t.Fatalf("expected 1 SendAndWait call, got %d", len(mockT.sentRequests))
	}
	sent := mockT.sentRequests[0]
	foundSandboxRef := false
	for _, r := range sent.WorkspaceRefs {
		if strings.HasPrefix(r, "sandbox://workspace/studio/batch_l3_send/refs/") {
			foundSandboxRef = true
		}
	}
	if !foundSandboxRef {
		t.Fatalf("expected resolved sandbox:// ref injected into SendAndWait request, got %+v", sent.WorkspaceRefs)
	}
	if len(sent.ExtraUploadLocalPaths) == 0 {
		t.Fatalf("expected L3 ExtraUploadLocalPaths populated on SendAndWait request")
	}
}
