package provider

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-web-free/internal/audit"
	"ai-web-free/internal/db"
)

func newTestMuseProviderWithStore(t *testing.T, mockT *mockMuseChatTransport) (*MetaMuseProvider, *db.MuseStore) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "muse-lifecycle.db")
	gdb, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	prevDB := db.GetDB()
	db.SetDB(gdb)
	t.Cleanup(func() {
		db.SetDB(prevDB)
		if sqlDB, err := gdb.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	store := db.NewMuseStore(gdb)
	p := NewMetaMuseProvider(nil, "")
	p.skipDB = true
	p.SetMuseStore(store)
	p.SetAuditLogger(audit.NewRingBuffer(100, "", 0))
	p.chatTransport = mockT
	p.sessions = []*metaMuseSession{
		{
			SessionID: "acct_a",
			Email:     "acct-a@meta.local",
			Cookie:    "hatch_sess=sess_a",
			Status:    "active",
		},
		{
			SessionID: "acct_b",
			Email:     "acct-b@meta.local",
			Cookie:    "hatch_sess=sess_b",
			Status:    "active",
		},
	}
	return p, store
}

func TestResolveMuseScopeAndSanitization(t *testing.T) {
	// 1. 短剧按集作用域与路径穿越清洗
	dramaScope := ResolveMuseScope(MuseScopeInput{
		SeriesID:      "../cyber/night 01",
		ProjectID:     "proj_99",
		ProjectTitle:  "赛博雨夜 第一集",
		EpisodeNumber: 3,
		ShotID:        "shot/02..",
	})
	if dramaScope.ScopeType != MuseScopeTypeDramaEpisode {
		t.Fatalf("expected drama_episode, got %s", dramaScope.ScopeType)
	}
	if strings.Contains(dramaScope.WorkspaceDir, "..") || strings.Contains(dramaScope.WorkspaceDir, " ") {
		t.Fatalf("workspace dir contains unsafe traversal or space: %q", dramaScope.WorkspaceDir)
	}
	if dramaScope.EpisodeID != "ep03" || !strings.HasPrefix(dramaScope.WorkspaceDir, "/workspace/drama/") || !strings.HasSuffix(dramaScope.WorkspaceDir, "/ep03") {
		t.Fatalf("unexpected drama workspace dir: %+v", dramaScope)
	}
	if dramaScope.ManifestPath != dramaScope.WorkspaceDir+"/manifest.md" {
		t.Fatalf("unexpected manifest path: %q", dramaScope.ManifestPath)
	}

	// 2. 视频工坊按批次 vs 单任务
	batchScope := ResolveMuseScope(MuseScopeInput{BatchID: "batch_2026_alpha"})
	if batchScope.ScopeType != MuseScopeTypeStudioBatch || batchScope.ScopeKey != "studio:batch:batch_2026_alpha" || batchScope.WorkspaceDir != "/workspace/studio/batch_2026_alpha" {
		t.Fatalf("unexpected batch scope: %+v", batchScope)
	}

	taskScope := ResolveMuseScope(MuseScopeInput{RootTaskID: "vtask_root_1"})
	if taskScope.ScopeType != MuseScopeTypeStudioTask || taskScope.ScopeKey != "studio:task:vtask_root_1" || taskScope.WorkspaceDir != "/workspace/studio/vtask_root_1" {
		t.Fatalf("unexpected task scope: %+v", taskScope)
	}

	// 3. 非法自定义 WorkspaceDir 越界路径被拦截并回落标准目录
	unsafeScope := ResolveMuseScope(MuseScopeInput{
		BatchID:      "b1",
		WorkspaceDir: "/etc/passwd/../../secret",
	})
	if unsafeScope.WorkspaceDir != "/workspace/studio/b1" {
		t.Fatalf("expected unsafe custom WorkspaceDir ignored, got %q", unsafeScope.WorkspaceDir)
	}

	// 4. 标准化子路径生成与分组分类
	refPath := MuseWorkspaceRefPath(dramaScope, "char", "lin_wan", "a1b2c3d4e5f6", ".png")
	if !strings.HasSuffix(refPath, "/refs/char_lin_wan_a1b2c3d4.png") {
		t.Fatalf("unexpected ref path: %q", refPath)
	}
	takePath := MuseWorkspaceShotTakePath(dramaScope, "shot-1", 2, "VID-ABC123")
	if !strings.HasSuffix(takePath, "/shots/shot-1/take_v2_VID-ABC123.mp4") {
		t.Fatalf("unexpected take path: %q", takePath)
	}
	finalPath := MuseWorkspaceFinalPath(dramaScope, "shot-1", 2, "task_1")
	if !strings.HasSuffix(finalPath, "/finals/shot-1_final_v2.mp4") {
		t.Fatalf("unexpected final path: %q", finalPath)
	}
	if ClassifyMuseWorkspaceGroup(dramaScope.WorkspaceDir, finalPath) != "finals" {
		t.Fatalf("expected finals group for %q", finalPath)
	}
}

func TestRenderMuseManifestMD_CompactBudgetUnder1500Runes(t *testing.T) {
	data := MuseManifestData{
		ScopeKey:        "drama:cyber:ep01",
		ScopeType:       MuseScopeTypeDramaEpisode,
		Title:           "赛博雨夜第一集：天台追逐与对峙",
		AspectRatio:     "9:16",
		StyleSnapshot:   strings.Repeat("霓虹雨夜冷暖高对比赛博朋克写实电影感", 6),
		ContinuityLocks: strings.Repeat("主角黑风衣银发左眉伤疤不可变更", 8),
		Version:         3,
	}
	for i := 1; i <= 25; i++ {
		UpsertManifestRef(&data, MuseManifestRef{
			Kind:         "char",
			Name:         fmt.Sprintf("角色_%d", i),
			ID:           fmt.Sprintf("char_%d", i),
			WorkspaceURI: fmt.Sprintf("/workspace/drama/cyber/ep01/refs/char_%d_12345678.png", i),
			Note:         "这是一段非常长非常长的参考资产特征描述用于测试渐进预算截断保护逻辑",
		})
	}
	for i := 1; i <= 20; i++ {
		UpsertManifestFinal(&data, MuseManifestFinal{
			ShotOrItem:   fmt.Sprintf("shot-%d (第%d镜)", i, i),
			ShotID:       fmt.Sprintf("shot-%d", i),
			Revision:     2,
			TaskID:       fmt.Sprintf("vtask_%04d", i),
			WorkspaceURI: fmt.Sprintf("/workspace/drama/cyber/ep01/finals/shot-%d_final_v2.mp4", i),
			DurationSec:  5,
			Note:         "已定稿缓推近景电影级光影效果测试备注超长文案",
		})
	}

	md, hash := RenderMuseManifestMD(data)
	if hash == "" {
		t.Fatalf("expected non-empty sha256 hash")
	}
	runeLen := len([]rune(md))
	if runeLen > MuseManifestMaxRunes {
		t.Fatalf("expected manifest length <= %d runes, got %d:\n%s", MuseManifestMaxRunes, runeLen, md)
	}
	if !strings.Contains(md, "## 2. Confirmed Finals") || !strings.Contains(md, "shot-20_final_v2.mp4") {
		t.Fatalf("expected latest final preserved in manifest, got:\n%s", md)
	}
}

func TestMuseSessionManager_MasterAutoRolloverFourThresholdsAndConcurrency(t *testing.T) {
	mockT := &mockMuseChatTransport{}
	p, store := newTestMuseProviderWithStore(t, mockT)
	mgr := p.GetLifecycleManager()
	mgr.syncArch = true

	baseNow := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	mgr.nowFn = func() time.Time { return baseNow }

	scope := ResolveMuseScope(MuseScopeInput{
		SeriesID:      "series_roll",
		EpisodeNumber: 1,
		ProjectTitle:  "滚动测试集",
	})
	acct := p.sessions[0]

	// 1. max_messages 阈值触发
	mgr.SetRolloverConfigOverride(&MuseRolloverConfig{
		MaxMessages: 5,
		MaxSeq:      50,
		MaxShots:    3,
		MaxAgeDays:  7,
	})
	m1, rolled, err := mgr.EnsureActiveMaster(context.Background(), scope, acct)
	if err != nil || rolled || m1.Generation != 1 {
		t.Fatalf("expected gen=1 master, rolled=%v err=%v m1=%+v", rolled, err, m1)
	}
	if _, err := store.IncrementBindingStats(m1.ID, 5, 0, 10); err != nil {
		t.Fatalf("IncrementBindingStats failed: %v", err)
	}
	m2, rolled2, err := mgr.EnsureActiveMaster(context.Background(), scope, acct)
	if err != nil || !rolled2 || m2.Generation != 2 || m2.PrevBindingID != m1.ID || m2.RootBindingID != m1.ID {
		t.Fatalf("expected max_messages rollover to gen=2, rolled=%v err=%v m2=%+v", rolled2, err, m2)
	}

	// 2. max_seq 阈值触发
	if _, err := store.IncrementBindingStats(m2.ID, 1, 0, 50); err != nil {
		t.Fatalf("IncrementBindingStats failed: %v", err)
	}
	m3, rolled3, err := mgr.EnsureActiveMaster(context.Background(), scope, acct)
	if err != nil || !rolled3 || m3.Generation != 3 || m3.PrevBindingID != m2.ID || m3.RootBindingID != m1.ID {
		t.Fatalf("expected max_seq rollover to gen=3, rolled=%v err=%v m3=%+v", rolled3, err, m3)
	}

	// 3. max_shots 阈值触发
	if _, err := store.IncrementBindingStats(m3.ID, 1, 3, 5); err != nil {
		t.Fatalf("IncrementBindingStats failed: %v", err)
	}
	m4, rolled4, err := mgr.EnsureActiveMaster(context.Background(), scope, acct)
	if err != nil || !rolled4 || m4.Generation != 4 || m4.PrevBindingID != m3.ID || m4.RootBindingID != m1.ID {
		t.Fatalf("expected max_shots rollover to gen=4, rolled=%v err=%v m4=%+v", rolled4, err, m4)
	}

	// 4. max_age_days 阈值触发 + 并发 EnsureActiveMaster 互斥校验（仅触发一次 Rollover）
	mgr.nowFn = func() time.Time { return baseNow.Add(8 * 24 * time.Hour) }
	var wg sync.WaitGroup
	rolledCount := 0
	var rcMu sync.Mutex
	gens := make(map[int]bool)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, r, rErr := mgr.EnsureActiveMaster(context.Background(), scope, acct)
			if rErr != nil {
				t.Errorf("concurrent EnsureActiveMaster failed: %v", rErr)
				return
			}
			rcMu.Lock()
			if r {
				rolledCount++
			}
			gens[res.Generation] = true
			rcMu.Unlock()
		}()
	}
	wg.Wait()

	if rolledCount != 1 {
		t.Fatalf("expected exactly 1 concurrent rollover, got %d", rolledCount)
	}
	if !gens[5] || len(gens) != 1 {
		t.Fatalf("expected all concurrent callers to converge on gen=5, got gens=%+v", gens)
	}

	chain, err := store.GetRolloverChain(scope.ScopeKey, acct.SessionID)
	if err != nil || len(chain) != 5 {
		t.Fatalf("expected 5 generations in rollover chain, got %d err=%v", len(chain), err)
	}
	for i := 0; i < 4; i++ {
		if chain[i].Status != "rolled_over" || chain[i].NextBindingID != chain[i+1].ID {
			t.Fatalf("broken forward rollover pointer at idx %d: %+v", i, chain[i])
		}
	}
	if chain[4].Status != "active" || chain[4].RootBindingID != m1.ID {
		t.Fatalf("unexpected active tail master: %+v", chain[4])
	}
}

func TestMuseSessionManager_SideChatLifecycleAndCleanRestart(t *testing.T) {
	mockT := &mockMuseChatTransport{
		sendOutcome: &museChatSendOutcome{
			NewMessages: []MuseChatMessage{
				{MessageID: "u1", Seq: 21, Role: "user", Text: "生成"},
				{MessageID: "a1", Seq: 22, Role: "assistant", Text: "完成"},
			},
		},
	}
	p, store := newTestMuseProviderWithStore(t, mockT)
	mgr := p.GetLifecycleManager()
	mgr.SetRolloverConfigOverride(&MuseRolloverConfig{
		MaxMessages:         40,
		MaxSeq:              120,
		MaxShots:            12,
		MaxAgeDays:          7,
		SideChatMaxTurns:    2,
		SideChatMaxMessages: 4,
	})

	acct := p.sessions[0]
	// 1. 创建第 1 轮旁聊
	sc1, err := mgr.CreateCleanSideChat(context.Background(), acct, MuseCreateSideChatRequest{
		SeriesID:      "cyber",
		EpisodeNumber: 2,
		ShotID:        "shot-7",
		Title:         "Shot 7 首次出片",
	})
	if err != nil {
		t.Fatalf("CreateCleanSideChat #1 failed: %v", err)
	}
	if sc1.Binding.Role != MuseRoleSideChat || sc1.Binding.Generation != 1 || sc1.Binding.Status != "active" {
		t.Fatalf("unexpected sidechat #1 binding: %+v", sc1.Binding)
	}
	if len(sc1.SeedWorkspaceRefs) != 1 || !strings.HasSuffix(sc1.SeedWorkspaceRefs[0], "/manifest.md") {
		t.Fatalf("expected manifest.md seeded on clean sidechat #1, got %+v", sc1.SeedWorkspaceRefs)
	}

	// 2. 模拟多次抽卡触发 SuggestFreshSideChat 提示
	_, sf1, err := mgr.RecordBindingActivity(sc1.Binding.ID, 2, 22)
	if err != nil || sf1 {
		t.Fatalf("expected suggest_fresh_sidechat=false at 2 msgs, got %v err=%v", sf1, err)
	}
	_, sf2, err := mgr.RecordBindingActivity(sc1.Binding.ID, 2, 24)
	if err != nil || !sf2 {
		t.Fatalf("expected suggest_fresh_sidechat=true at 4 msgs, got %v err=%v", sf2, err)
	}

	// 3. 定稿并自动归档，回写 finals/ 与 manifest.md
	confRes, err := mgr.ConfirmAndArchiveSideChat(context.Background(), acct, MuseConfirmBindingRequest{
		BindingID:       sc1.Binding.ID,
		ConfirmedTaskID: "vtask_shot7_v1",
		DurationSec:     5,
		Note:            "第7镜定稿",
		WriteBackFinal:  true,
		ArchiveSideChat: true,
	})
	if err != nil {
		t.Fatalf("ConfirmAndArchiveSideChat failed: %v", err)
	}
	if !confRes.Archived || !confRes.UpstreamArchived || !strings.HasSuffix(confRes.FinalWorkspacePath, "/finals/shot-7_final_v1.mp4") {
		t.Fatalf("unexpected confirm result: %+v", confRes)
	}
	if confRes.ManifestVersion < 2 {
		t.Fatalf("expected manifest version incremented on final writeback, got %d", confRes.ManifestVersion)
	}

	// 4. 尝试向已归档旁聊继续发消息必须被只读拦截
	sendTask, err := p.StartMuseChatSend(acct.SessionID, MuseChatSendRequest{
		BindingID: sc1.Binding.ID,
		Prompt:    "强行在已归档旁聊发送",
	})
	if err != nil {
		t.Fatalf("StartMuseChatSend failed to enqueue: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := p.GetMuseChatTask(acct.SessionID, sendTask.TaskID)
		if cur.Status == "FAILED" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	curSend, _ := p.GetMuseChatTask(acct.SessionID, sendTask.TaskID)
	if curSend.Status != "FAILED" || !strings.Contains(curSend.Error, "已归档") {
		t.Fatalf("expected archived sidechat send rejected with read-only error, got %+v", curSend)
	}

	// 5. 定稿后再改 -> 必开 Gen+1 新干净旁聊，且仅载入 manifest.md + 上轮定稿 finals/ 路径
	sc2, err := mgr.CreateCleanSideChat(context.Background(), acct, MuseCreateSideChatRequest{
		SeriesID:      "cyber",
		EpisodeNumber: 2,
		ShotID:        "shot-7",
	})
	if err != nil {
		t.Fatalf("CreateCleanSideChat #2 failed: %v", err)
	}
	if sc2.Binding.ID == sc1.Binding.ID || sc2.Binding.Generation != 2 || sc2.Binding.PrevBindingID != sc1.Binding.ID || sc2.ReusedExisting {
		t.Fatalf("expected fresh Gen+1 sidechat #2, got %+v", sc2.Binding)
	}
	if len(sc2.SeedWorkspaceRefs) != 2 ||
		!strings.HasSuffix(sc2.SeedWorkspaceRefs[0], "/manifest.md") ||
		!strings.HasSuffix(sc2.SeedWorkspaceRefs[1], "/finals/shot-7_final_v1.mp4") {
		t.Fatalf("expected clean restart seed refs=[manifest.md, finals/shot-7_final_v1.mp4], got %+v", sc2.SeedWorkspaceRefs)
	}

	// 验证数据库中的绑定状态一致
	b1, err := store.GetBindingByID(sc1.Binding.ID)
	if err != nil || b1.Status != "archived" || b1.ConfirmedTaskID != "vtask_shot7_v1" {
		t.Fatalf("unexpected persisted b1: %+v err=%v", b1, err)
	}
}

func TestMuseProtocolDegradation_L1ToL4Matrix(t *testing.T) {
	// L1 -> L2: sidechats.create 返回 unknown method 时自动降级为 degraded_thread
	mockL2 := &mockMuseChatTransport{
		createSessFn: func(_ context.Context, _ *metaMuseSession, req MuseCreateSessionRequest) (MuseChatSession, error) {
			if req.IsSideChat {
				return MuseChatSession{}, errors.New("noise rpc error: unknown method sidechats.create")
			}
			return MuseChatSession{SessionID: "thread-l2-1", Title: req.Title, IsThread: true, CanSendMessages: true}, nil
		},
		archiveSessFn: func(_ context.Context, _ *metaMuseSession, _ string) error {
			return errors.New("404 method not found: sessions.archive")
		},
	}
	pL2, _ := newTestMuseProviderWithStore(t, mockL2)
	sess, mode, err := pL2.CreateSessionWithFallback(context.Background(), pL2.sessions[0], MuseCreateSessionRequest{
		Kind:       MuseRoleSideChat,
		Title:      "L2 Thread",
		IsSideChat: true,
	})
	if err != nil || mode != MuseProtocolModeDegradedThread || sess.SessionID != "thread-l2-1" {
		t.Fatalf("expected L2 degraded_thread fallback, got sess=%+v mode=%q err=%v", sess, mode, err)
	}
	upArch, archMode := pL2.ArchiveSessionWithFallback(context.Background(), pL2.sessions[0], "thread-l2-1")
	if upArch || archMode != MuseProtocolModeDegradedThread {
		t.Fatalf("expected L2 local archive fallback, got upArch=%v mode=%q", upArch, archMode)
	}
	if lvl := pL2.GetAccountCapabilities(pL2.sessions[0].SessionID).EffectiveLevel(); lvl != "L2" {
		t.Fatalf("expected EffectiveLevel=L2, got %s", lvl)
	}

	// L1 -> L3: fs.write 与 fs.list 不可用时，降级为 DOM 上传信号 + 虚拟目录聚合
	mockL3 := &mockMuseChatTransport{
		writeWSFileFn: func(_ context.Context, _ *metaMuseSession, _ string, _ []byte, _ string) error {
			return errors.New("rpc error: method not found fs.write")
		},
		listWSFilesFn: func(_ context.Context, _ *metaMuseSession, _ string) ([]MuseWorkspaceFile, error) {
			return nil, errors.New("rpc error: not implemented fs.list")
		},
	}
	pL3, storeL3 := newTestMuseProviderWithStore(t, mockL3)
	scope := ResolveMuseScope(MuseScopeInput{BatchID: "l3_batch"})
	_, _, err = pL3.GetLifecycleManager().EnsureManifestPersistedAndSynced(context.Background(), scope, pL3.sessions[0], func(d *MuseManifestData) {
		UpsertManifestRef(d, MuseManifestRef{
			Kind:         "char",
			Name:         "Hero",
			ID:           "c1",
			WorkspaceURI: "/workspace/studio/l3_batch/refs/char_c1_aabbccdd.png",
		})
	})
	if err != nil {
		t.Fatalf("EnsureManifestPersistedAndSynced failed: %v", err)
	}
	writeRes, err := pL3.WriteWorkspaceFileWithFallback(
		context.Background(),
		pL3.sessions[0],
		"/workspace/studio/l3_batch/refs/char_c1_aabbccdd.png",
		[]byte("PNG-DATA"),
		"image/png",
		scope.ScopeKey,
		"vault_asset",
		"asset_c1",
	)
	if err != nil || !writeRes.NeedsDOMUpload || writeRes.SyncMethod != MuseSyncMethodDOMUploadFallback {
		t.Fatalf("expected L3 NeedsDOMUpload fallback, got %+v err=%v", writeRes, err)
	}
	// 模拟随消息上传完成后写入 sync_cache
	_ = storeL3.UpsertSyncCache(&db.MuseWorkspaceSyncCacheRecord{
		AccountID:     pL3.sessions[0].SessionID,
		WorkspacePath: "/workspace/studio/l3_batch/refs/char_c1_aabbccdd.png",
		ScopeKey:      scope.ScopeKey,
		VaultAssetID:  "asset_c1",
		ContentHash:   writeRes.ContentHash,
		FileSize:      writeRes.BytesWritten,
		SyncMethod:    MuseSyncMethodDOMUploadFallback,
		Status:        "synced",
	})
	listRes, err := pL3.ListWorkspaceFilesWithFallback(context.Background(), pL3.sessions[0], scope.ScopeKey, scope.WorkspaceDir)
	if err != nil || listRes.Source != MuseWorkspaceSourceVirtualCache || listRes.ProtocolLevel != "L3" {
		t.Fatalf("expected L3 virtual_cache listing, got %+v err=%v", listRes, err)
	}
	if len(listRes.Files) < 2 {
		t.Fatalf("expected manifest.md + ref file in virtual workspace list, got %+v", listRes.Files)
	}

	// L2 -> L4: 连 threads.create 也不可用时，回退复用 Primary Chat (legacy_primary)
	mockL4 := &mockMuseChatTransport{
		sessions: []MuseChatSession{
			{SessionID: "primary-chat-id", Title: "主对话", IsPrimary: true, CanSendMessages: true},
		},
		createSessFn: func(_ context.Context, _ *metaMuseSession, _ MuseCreateSessionRequest) (MuseChatSession, error) {
			return MuseChatSession{}, errors.New("unsupported rpc")
		},
	}
	pL4, _ := newTestMuseProviderWithStore(t, mockL4)
	sessL4, modeL4, err := pL4.CreateSessionWithFallback(context.Background(), pL4.sessions[0], MuseCreateSessionRequest{
		Kind:       MuseRoleSideChat,
		Title:      "L4 Fallback",
		IsSideChat: true,
	})
	if err != nil || modeL4 != MuseProtocolModeLegacyPrimary || sessL4.SessionID != "primary-chat-id" {
		t.Fatalf("expected L4 legacy_primary fallback, got sess=%+v mode=%q err=%v", sessL4, modeL4, err)
	}
	if lvl := pL4.GetAccountCapabilities(pL4.sessions[0].SessionID).EffectiveLevel(); lvl != "L4" {
		t.Fatalf("expected EffectiveLevel=L4, got %s", lvl)
	}
}

func TestMetaMuseProvider_SessionAffinityAndRouteResolution(t *testing.T) {
	mockT := &mockMuseChatTransport{}
	p, store := newTestMuseProviderWithStore(t, mockT)

	// 在 acct_b 上建立 drama:aff:ep01 的活跃主聊
	scope := ResolveMuseScope(MuseScopeInput{SeriesID: "aff", EpisodeNumber: 1})
	if err := store.CreateBinding(&db.MuseSessionBindingRecord{
		ScopeType:         scope.ScopeType,
		ScopeKey:          scope.ScopeKey,
		Role:              MuseRoleMaster,
		Status:            "active",
		AccountID:         "acct_b",
		AccountEmail:      "acct-b@meta.local",
		UpstreamSessionID: "up_master_b",
		WorkspaceDir:      scope.WorkspaceDir,
	}); err != nil {
		t.Fatalf("CreateBinding failed: %v", err)
	}

	// 1. 即使 p.idx 指向 acct_a，亲和调度应优先选中 acct_b
	picked, _, err := p.pickSessionWithAffinity(&MuseRouteOptions{
		SeriesID:      "aff",
		EpisodeNumber: 1,
	})
	if err != nil || picked.SessionID != "acct_b" {
		t.Fatalf("expected affinity pick acct_b, got %+v err=%v", picked, err)
	}

	// 2. 若 acct_b 冷却，自动无缝回退 acct_a
	p.sessions[1].CooldownUntil = time.Now().Add(5 * time.Minute)
	fallbackPicked, _, err := p.pickSessionWithAffinity(&MuseRouteOptions{
		SeriesID:      "aff",
		EpisodeNumber: 1,
	})
	if err != nil || fallbackPicked.SessionID != "acct_a" {
		t.Fatalf("expected cooldown fallback to acct_a, got %+v err=%v", fallbackPicked, err)
	}
	p.sessions[1].CooldownUntil = time.Time{}

	// 3. resolveVideoRouteForGeneration 路由到 /thread/<sidechat_id> 并生成标准化 Prompt
	opts := VideoSubmitOptions{
		AspectRatio: "9:16",
		MuseRoute: &MuseRouteOptions{
			SeriesID:      "aff",
			EpisodeNumber: 1,
			ShotID:        "shot-3",
		},
	}
	targetURL, binding, resolvedOpts := p.resolveVideoRouteForGeneration(context.Background(), "muse_task_99", opts, p.sessions[1])
	if binding == nil || binding.Role != MuseRoleSideChat || binding.WorkspaceDir != "/workspace/drama/aff/ep01" {
		t.Fatalf("unexpected resolved sidechat binding: %+v", binding)
	}
	if !strings.Contains(targetURL, "/thread/"+binding.UpstreamSessionID) {
		t.Fatalf("expected targetURL routed to /thread/%s, got %q", binding.UpstreamSessionID, targetURL)
	}
	builtPrompt := buildMuseVideoPromptWithOptions("主角回头看镜头", "VID-TASK99", 5, true, false, resolvedOpts)
	for _, want := range []string{
		"sandbox://workspace/drama/aff/ep01",
		"sandbox://workspace/drama/aff/ep01/shots/shot-3/",
		"sandbox://workspace/drama/aff/ep01/manifest.md",
		"VID-TASK99",
	} {
		if !strings.Contains(builtPrompt, want) {
			t.Fatalf("expected %q in prompt %q", want, builtPrompt)
		}
	}
}
