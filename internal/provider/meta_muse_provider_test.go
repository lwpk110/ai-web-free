package provider

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/db"
)

func TestMetaMuseProvider_ImportAndList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/generate" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"task_id": "test_muse_task_123",
			})
			return
		}
		if r.URL.Path == "/tasks/test_muse_task_123" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"status":    "succeeded",
				"progress":  100,
				"video_url": "https://example.com/video.mp4",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	p := NewMetaMuseProvider(nil, server.URL)
	p.skipDB = true
	p.client = server.Client()
	p.sessions = nil // 隔离测试避免受现有 SQLite 脏数据干扰

	// 1. 导入纯 Cookie
	resCookie, err := p.ImportCredentials(ImportRequest{
		RawText: "datr=abc123456789; ps_l=1; session=xyz",
	})
	if err != nil {
		t.Fatalf("Import Cookie failed: %v", err)
	}
	if resCookie.Added != 1 {
		t.Errorf("expected 1 added, got %d", resCookie.Added)
	}

	// 2. 导入带用户名前缀的 Cookie 凭据 (有效增加方式)
	resNamed, err := p.ImportCredentials(ImportRequest{
		RawText: "testuser@meta.ai----datr=named123; ps_l=1; hatch_sess=sess1\nanother@meta.ai----datr=named456; ps_l=1; hatch_sess=sess2",
	})
	if err != nil {
		t.Fatalf("Import Named Cookie failed: %v", err)
	}
	if resNamed.Added != 2 {
		t.Errorf("expected 2 added, got %d", resNamed.Added)
	}

	// 3. 导入无效的卡密纯密码格式（已移除的失效方式，应被跳过并不入池）
	resInvalid, err := p.ImportCredentials(ImportRequest{
		RawText: "invalid_user@meta.ai----OnlyPasswordNoEqual\nsecond_invalid@meta.ai----JustPass",
	})
	if err != nil {
		t.Fatalf("Import Invalid format failed: %v", err)
	}
	if resInvalid.Added != 0 {
		t.Errorf("expected 0 added for invalid plain password, got %d", resInvalid.Added)
	}

	// 4. 检查账号列表快照
	accounts := p.ListAccounts("", "", "")
	if len(accounts) != 3 {
		t.Fatalf("expected 3 accounts, got %d", len(accounts))
	}

	// 检查 Cookie 账号（所有账号均统一为有效 active cookie 凭据）
	for _, acc := range accounts {
		if acc.Status != "active" {
			t.Errorf("expected active status, got %s", acc.Status)
		}
		if acc.Type != "cookie" {
			t.Errorf("expected cookie type, got %s", acc.Type)
		}
		if acc.HasKamiCredentials {
			t.Errorf("expected HasKamiCredentials to be false for muse accounts")
		}
	}

	// 5. 测试任务提交与查询
	taskID, err := p.SubmitVideoTask(context.Background(), "muse-video", "test prompt", "", "", 5)
	if err != nil {
		t.Fatalf("SubmitVideoTask failed: %v", err)
	}
	if taskID != "test_muse_task_123" {
		t.Errorf("expected test_muse_task_123, got %s", taskID)
	}

	status, vURL, progress, err := p.QueryVideoTask(context.Background(), taskID)
	if err != nil {
		t.Fatalf("QueryVideoTask failed: %v", err)
	}
	if status != "SUCCEEDED" || progress != 100 || vURL != "https://example.com/video.mp4" {
		t.Errorf("unexpected query result: status=%s, progress=%d, url=%s", status, progress, vURL)
	}

	// 6. 检查失效登录任务接口返回明确提示
	_, err = p.StartKamiLoginBatch([]string{"non-existent"}, true)
	if err == nil {
		t.Errorf("expected error when calling unsupported KamiLoginBatch on muse")
	}
}

func TestMetaMuseProvider_DatabasePersistence(t *testing.T) {
	_, err := db.InitDB("")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}

	p1 := NewMetaMuseProvider(nil, "https://api.muse.test")
	_, err = p1.ImportCredentials(ImportRequest{
		RawText: "persist_user@meta.ai----datr=test_datr; ps_l=1; hatch_sess=test_sess;",
	})
	if err != nil {
		t.Fatalf("ImportCredentials failed: %v", err)
	}

	_, _ = p1.BulkUpdateAccountProxy([]string{"persist_user@meta.ai"}, "http://127.0.0.1:8080")

	// 模拟重启：新建 Provider 实例
	p2 := NewMetaMuseProvider(nil, "https://api.muse.test")
	list := p2.ListAccounts("", "", "")
	found := false
	for _, a := range list {
		if a.Email == "persist_user@meta.ai" {
			found = true
			if a.Proxy != "http://127.0.0.1:8080" {
				t.Errorf("expected proxy http://127.0.0.1:8080, got %s", a.Proxy)
			}
			break
		}
	}
	if !found {
		t.Errorf("account not recovered from database after restart")
	}

	// 6. 测试 AccountAction (probe, disable, enable)
	probeRes, err := p2.ExecuteAccountAction("persist_user@meta.ai", "probe")
	if err != nil {
		t.Fatalf("probe failed: %v", err)
	}
	if okFlag, _ := probeRes["ok"].(bool); !okFlag {
		t.Errorf("expected probe to pass for active account, got %+v", probeRes)
	}

	// 测试禁用后测活应失败
	_, _ = p2.ExecuteAccountAction("persist_user@meta.ai", "disable")
	probeDis, err := p2.ExecuteAccountAction("persist_user@meta.ai", "probe")
	if err != nil {
		t.Fatalf("probe after disable failed: %v", err)
	}
	if okFlag, _ := probeDis["ok"].(bool); okFlag {
		t.Errorf("expected probe to fail for disabled account")
	}

	// 重新启用后测活
	_, _ = p2.ExecuteAccountAction("persist_user@meta.ai", "enable")
	probeRes2, err := p2.ExecuteAccountAction("persist_user@meta.ai", "probe")
	if err != nil {
		t.Fatalf("probe2 failed: %v", err)
	}
	if okFlag, _ := probeRes2["ok"].(bool); !okFlag {
		t.Errorf("expected probe2 to pass, got %+v", probeRes2)
	}
	if probeRes2["latency_ms"] == nil || probeRes2["models_count"] == nil {
		t.Errorf("expected latency_ms and models_count in probe result, got %+v", probeRes2)
	}

	// 7. 测试 extract_chrome 动作（从本机 Chrome 读取已解密的 muse.ai Cookie）
	extRes, err := p2.ExecuteAccountAction("persist_user@meta.ai", "extract_chrome")
	if err != nil {
		t.Fatalf("extract_chrome action failed: %v", err)
	}
	if okFlag, _ := extRes["ok"].(bool); okFlag {
		t.Logf("extract_chrome successfully extracted %v cookies", extRes["count"])
	}

	// 8. 测试 sync_chrome 动作
	syncRes, err := p2.ExecuteAccountAction("persist_user@meta.ai", "sync_chrome")
	if err != nil {
		t.Fatalf("sync_chrome action failed: %v", err)
	}
	t.Logf("sync_chrome result: %+v", syncRes)

	// 9. 测试 get_cookie 与 UpdateAccountCookie（手动编辑 Cookie）
	getRes, err := p2.ExecuteAccountAction("persist_user@meta.ai", "get_cookie")
	if err != nil {
		t.Fatalf("get_cookie failed: %v", err)
	}
	if gotCookie, _ := getRes["cookie"].(string); gotCookie == "" {
		t.Fatalf("expected non-empty cookie from get_cookie, got %+v", getRes)
	}
	if _, err := p2.UpdateAccountCookie("persist_user@meta.ai", "datr=only_partial_cookie"); err == nil {
		t.Fatalf("expected error when updating cookie without hatch_sess")
	}
	updRes, err := p2.UpdateAccountCookie("persist_user@meta.ai", "hatch_sess=edited_sess_999; hatch_gw=gw_1;")
	if err != nil {
		t.Fatalf("UpdateAccountCookie failed: %v", err)
	}
	if okFlag, _ := updRes["ok"].(bool); !okFlag {
		t.Fatalf("expected ok=true from UpdateAccountCookie, got %+v", updRes)
	}
	getRes2, err := p2.ExecuteAccountAction("persist_user@meta.ai", "get_cookie")
	if err != nil || getRes2["cookie"] != "hatch_sess=edited_sess_999; hatch_gw=gw_1;" {
		t.Fatalf("expected updated cookie, got %+v, err=%v", getRes2, err)
	}
}

func TestBuildMuseVideoPrompt(t *testing.T) {
	got := buildMuseVideoPrompt("第一行\n第二行", "VID-1234ABCD", 8, true)
	if strings.Contains(got, "\n") || strings.Contains(got, "\r") {
		t.Fatalf("expected single-line prompt for SendKeys safety, got %q", got)
	}
	for _, want := range []string{"muse video", "工作空间", "8 秒", "参考图像", "第一行 第二行", "VID-1234ABCD"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in built prompt %q", want, got)
		}
	}
}

func TestMetaMuseProvider_ClaimVideoHashDedup(t *testing.T) {
	p := NewMetaMuseProvider(nil, "")
	if owner, ok := p.claimVideoHash("muse_task_a", "data:video/mp4;base64,AAA111"); !ok || owner != "muse_task_a" {
		t.Fatalf("expected task_a to claim hash, got owner=%s ok=%v", owner, ok)
	}
	if owner, ok := p.claimVideoHash("muse_task_b", "data:video/mp4;base64,AAA111"); ok || owner != "muse_task_a" {
		t.Fatalf("expected task_b to be rejected for duplicate video hash, got owner=%s ok=%v", owner, ok)
	}
	if owner, ok := p.claimVideoHash("muse_task_b", "data:video/mp4;base64,BBB222"); !ok || owner != "muse_task_b" {
		t.Fatalf("expected task_b to claim distinct hash, got owner=%s ok=%v", owner, ok)
	}
}

func TestToMuseUpstreamMetaAndGetTaskFullMeta(t *testing.T) {
	res := &museProtoMatchResult{
		Found: true,
		Tier:  "tier1_presentation_vid",
		Asset: &museProtoVideoAsset{
			Source:      "presentation",
			MsgID:       "msg-123",
			Seq:         194,
			SessionID:   "sess-456",
			Path:        "sandbox://workspace/muse video/media-generation-5s-VID-ABCD1234.mp4",
			Label:       "test video",
			OriginalURL: "https://vm.metaaivm.com/media/raw/test.mp4",
			ByteLen:     2165681,
		},
	}
	meta := toMuseUpstreamMeta(res, "VID-ABCD1234", "muse-1@meta.local")
	if meta.UpstreamSessionID != "sess-456" || meta.UpstreamMsgID != "msg-123" || meta.UpstreamSeq != 194 || meta.ExpectedBytes != 2165681 {
		t.Fatalf("unexpected mapped meta: %+v", meta)
	}
	if !strings.Contains(meta.UpstreamMeta, "tier1_presentation_vid") {
		t.Fatalf("expected match_tier in UpstreamMeta JSON, got %q", meta.UpstreamMeta)
	}

	p := NewMetaMuseProvider(nil, "")
	p.videoTasks["t1"] = &museVideoTask{TaskID: "t1", VidID: "VID-ABCD1234", AccountEmail: "muse-1@meta.local"}
	p.setTaskUpstreamMeta("t1", meta)
	got := p.GetTaskFullMeta("t1")
	if got.UpstreamSeq != 194 || got.ExpectedBytes != 2165681 || got.UpstreamAssetPath != res.Asset.Path {
		t.Fatalf("unexpected GetTaskFullMeta: %+v", got)
	}
}

func TestMetaMuseProvider_RemarkImportAndProfileSync(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(testDB)

	p := NewMetaMuseProvider(nil, "https://api.muse.test")

	// 1. 4 段式导入 (email----cookie----proxy----remark) 与匿名 4 段式导入
	res, err := p.ImportCredentials(ImportRequest{
		RawText: strings.Join([]string{
			"fixed@example.com----hatch_sess=sess_fixed; datr=d1----http://127.0.0.1:7890----固定主号",
			"----hatch_sess=sess_anon; datr=d2--------匿名备号",
		}, "\n"),
	})
	if err != nil {
		t.Fatalf("ImportCredentials failed: %v", err)
	}
	if res.Added != 2 {
		t.Fatalf("expected 2 added, got %d", res.Added)
	}

	// 2. 重导入不带备注的同邮箱账号，不应抹除已有 Remark
	_, err = p.ImportCredentials(ImportRequest{
		RawText: "fixed@example.com----hatch_sess=sess_fixed_v2; datr=d1",
	})
	if err != nil {
		t.Fatalf("re-import failed: %v", err)
	}

	// 3. 验证搜索过滤（支持按备注搜索）
	byRemark := p.ListAccounts("", "", "固定主号")
	if len(byRemark) != 1 || byRemark[0].Email != "fixed@example.com" || byRemark[0].Remark != "固定主号" {
		t.Fatalf("expected remark search hit fixed@example.com, got %+v", byRemark)
	}
	byAnonRemark := p.ListAccounts("", "", "匿名备号")
	if len(byAnonRemark) != 1 || !isPlaceholderMuseEmail(byAnonRemark[0].Email) {
		t.Fatalf("expected placeholder email with remark 匿名备号, got %+v", byAnonRemark)
	}
	anonID := byAnonRemark[0].ID
	fixedID := byRemark[0].ID

	// 4. 验证 sync_profile: 占位邮箱自动覆写为真实邮箱，真实邮箱保持不变，两者均保留 Remark
	p.syncProfileFn = func(_ context.Context, sess *metaMuseSession) (museProfileInfo, error) {
		if sess.SessionID == anonID {
			return museProfileInfo{
				Email:          "discovered@meta.ai",
				AccountName:    "Muse Creator",
				ExternalUserID: "uid_9001",
				ProfileMeta:    `{"source":"test"}`,
			}, nil
		}
		return museProfileInfo{
			Email:          "other-ignored@meta.ai",
			AccountName:    "Fixed User",
			ExternalUserID: "uid_1001",
			ProfileMeta:    `{"source":"test"}`,
		}, nil
	}

	syncAnonRes, err := p.ExecuteAccountAction(anonID, "sync_profile")
	if err != nil || syncAnonRes["ok"] != true {
		t.Fatalf("sync_profile anon failed: res=%+v err=%v", syncAnonRes, err)
	}
	syncFixedRes, err := p.ExecuteAccountAction(fixedID, "sync_profile")
	if err != nil || syncFixedRes["ok"] != true {
		t.Fatalf("sync_profile fixed failed: res=%+v err=%v", syncFixedRes, err)
	}

	// 5. 验证 UpdateAccountRemark 与重启恢复（CreatedAt、Remark、AccountName、ExternalUserID）
	if _, err := p.UpdateAccountRemark(fixedID, "更新后备注"); err != nil {
		t.Fatalf("UpdateAccountRemark failed: %v", err)
	}
	if _, err := p.UpdateAccountRemark(fixedID, strings.Repeat("a", 501)); err == nil {
		t.Fatalf("expected error for oversized remark")
	}

	pReloaded := NewMetaMuseProvider(nil, "https://api.muse.test")
	snaps := pReloaded.ListAccounts("", "", "")
	var gotAnon, gotFixed *accounts.AccountSnapshot
	for i := range snaps {
		switch snaps[i].ID {
		case anonID:
			gotAnon = &snaps[i]
		case fixedID:
			gotFixed = &snaps[i]
		}
	}
	if gotAnon == nil || gotAnon.Email != "discovered@meta.ai" || gotAnon.AccountName != "Muse Creator" || gotAnon.ExternalUserID != "uid_9001" || gotAnon.Remark != "匿名备号" || gotAnon.LastChecked == "" {
		t.Fatalf("unexpected reloaded anon snapshot: %+v", gotAnon)
	}
	if gotFixed == nil || gotFixed.Email != "fixed@example.com" || gotFixed.AccountName != "Fixed User" || gotFixed.ExternalUserID != "uid_1001" || gotFixed.Remark != "更新后备注" || gotFixed.CreatedAt == "" {
		t.Fatalf("unexpected reloaded fixed snapshot: %+v", gotFixed)
	}
}

func TestMetaMuseProvider_SyncProfileEmptyAndPartialExtraction(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(testDB)

	p := NewMetaMuseProvider(nil, "https://api.muse.test")
	res, err := p.ImportCredentials(ImportRequest{
		RawText: strings.Join([]string{
			"hatch_sess=sess_empty_1; datr=d1",
			"hatch_sess=sess_uid_only_2; datr=d2",
			"hatch_sess=sess_real_3; datr=d3",
		}, "\n"),
	})
	if err != nil || res.Added != 3 {
		t.Fatalf("ImportCredentials failed: res=%+v err=%v", res, err)
	}

	snaps := p.ListAccounts("", "", "")
	if len(snaps) != 3 {
		t.Fatalf("expected 3 accounts, got %d", len(snaps))
	}
	emptyID := snaps[0].ID
	uidOnlyID := snaps[1].ID
	realID := snaps[2].ID

	p.syncProfileFn = func(_ context.Context, sess *metaMuseSession) (museProfileInfo, error) {
		switch sess.SessionID {
		case emptyID:
			return museProfileInfo{}, nil
		case uidOnlyID:
			return museProfileInfo{
				ExternalUserID: "1438959935970813",
				ProfileMeta:    `{"source":"sync_profile","viewer_id":"1438959935970813"}`,
			}, nil
		case realID:
			return museProfileInfo{
				Email:          "fusions-carbons-2d@icloud.com",
				ExternalUserID: "1438959935970813",
				ProfileMeta:    `{"source":"sync_profile","viewer_id":"1438959935970813"}`,
			}, nil
		default:
			return museProfileInfo{}, nil
		}
	}

	// 1. 全空提取不得静默返回 ok=true，且应保留占位邮箱并记录 LastError
	emptyRes, err := p.ExecuteAccountAction(emptyID, "sync_profile")
	if err != nil {
		t.Fatalf("unexpected error on empty sync_profile: %v", err)
	}
	if emptyRes["ok"] != false {
		t.Fatalf("expected ok=false on empty extraction, got %+v", emptyRes)
	}
	if errMsg, _ := emptyRes["error"].(string); errMsg == "" {
		t.Fatalf("expected non-empty error on empty extraction, got %+v", emptyRes)
	}

	// 2. 仅提取到 UID 但仍为占位邮箱且无昵称：持久化 UID 与 ProfileMeta，同时返回 ok=false 提示未暴露邮箱
	uidRes, err := p.ExecuteAccountAction(uidOnlyID, "sync_profile")
	if err != nil {
		t.Fatalf("unexpected error on uid-only sync_profile: %v", err)
	}
	if uidRes["ok"] != false || uidRes["external_user_id"] != "1438959935970813" {
		t.Fatalf("expected ok=false with persisted UID, got %+v", uidRes)
	}

	// 3. 提取到真实邮箱：覆写占位邮箱并返回 ok=true
	realRes, err := p.ExecuteAccountAction(realID, "sync_profile")
	if err != nil {
		t.Fatalf("unexpected error on real sync_profile: %v", err)
	}
	if realRes["ok"] != true || realRes["email"] != "fusions-carbons-2d@icloud.com" {
		t.Fatalf("expected ok=true and replaced real email, got %+v", realRes)
	}

	// 4. 重载 DB 校验持久化状态
	pReloaded := NewMetaMuseProvider(nil, "https://api.muse.test")
	byID := make(map[string]accounts.AccountSnapshot)
	for _, s := range pReloaded.ListAccounts("", "", "") {
		byID[s.ID] = s
	}
	if !isPlaceholderMuseEmail(byID[emptyID].Email) || byID[emptyID].LastChecked == "" {
		t.Fatalf("expected emptyID placeholder preserved with LastChecked, got %+v", byID[emptyID])
	}
	if !isPlaceholderMuseEmail(byID[uidOnlyID].Email) || byID[uidOnlyID].ExternalUserID != "1438959935970813" || byID[uidOnlyID].ProfileMeta == "" {
		t.Fatalf("expected uidOnlyID to persist ExternalUserID and ProfileMeta, got %+v", byID[uidOnlyID])
	}
	if byID[realID].Email != "fusions-carbons-2d@icloud.com" || byID[realID].ExternalUserID != "1438959935970813" {
		t.Fatalf("expected realID email replaced and persisted, got %+v", byID[realID])
	}
}

func TestMetaMuseHelpers_AuthCheckURLMergeAndMeta(t *testing.T) {
	viewerID, bindID, outcome, ok := parseMuseAuthCheckJSON([]byte(`{"ok":true,"access_token":"ABRA_TEST","session_binding_id":"bind_123","viewer_id":"1438959935970813","outcome":"validated"}`))
	if !ok || viewerID != "1438959935970813" || bindID != "bind_123" || outcome != "validated" {
		t.Fatalf("unexpected parseMuseAuthCheckJSON result: ok=%v viewer=%q bind=%q outcome=%q", ok, viewerID, bindID, outcome)
	}
	if _, _, _, ok := parseMuseAuthCheckJSON([]byte(`{"ok":false}`)); ok {
		t.Fatalf("expected ok=false for failed auth check")
	}

	if !isMuseAuthOrLoginURL("") || !isMuseAuthOrLoginURL("https://auth.meta.com/oidc") || !isMuseAuthOrLoginURL("https://accountscenter.meta.com/") || !isMuseAuthOrLoginURL("https://muse.ai/login?next=/") || !isMuseAuthOrLoginURL("https://muse.ai/api/hatch/oauth/callback") {
		t.Fatalf("expected auth/login URLs to be detected")
	}
	if isMuseAuthOrLoginURL("https://muse.ai/") || isMuseAuthOrLoginURL("https://www.muse.ai/?chat=123") {
		t.Fatalf("expected authenticated muse.ai app URLs not to be treated as login URLs")
	}

	merged := mergeMuseProfileInfo(
		museProfileInfo{Email: "muse-1@meta.local", ExternalUserID: "1438959935970813"},
		museProfileInfo{Email: "real@icloud.com", AccountName: "Creator", ExternalUserID: "ignored_uid"},
	)
	if merged.Email != "real@icloud.com" || merged.AccountName != "Creator" || merged.ExternalUserID != "1438959935970813" {
		t.Fatalf("unexpected mergeMuseProfileInfo result: %+v", merged)
	}

	if meta := buildMuseProfileMeta("sync_profile", "", "", "", "", museProfileInfo{Email: "muse-1@meta.local"}); meta != "" {
		t.Fatalf("expected empty profile meta when only placeholder email exists, got %q", meta)
	}
	meta := buildMuseProfileMeta("sync_profile", "", "1438959935970813", "bind_123", "validated", museProfileInfo{ExternalUserID: "1438959935970813"})
	if !strings.Contains(meta, `"viewer_id":"1438959935970813"`) || !strings.Contains(meta, `"session_binding_id":"bind_123"`) || !strings.Contains(meta, `"auth_outcome":"validated"`) {
		t.Fatalf("unexpected buildMuseProfileMeta output: %q", meta)
	}
}

func TestMetaMuseProvider_OpenAccountWeb(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(testDB)

	p := NewMetaMuseProvider(nil, "https://api.muse.test")
	p.skipDB = true
	p.sessions = []*metaMuseSession{
		{
			SessionID: "muse_empty",
			Email:     "empty@meta.ai",
			Status:    "error",
		},
		{
			SessionID: "muse_partial",
			Email:     "partial@meta.ai",
			Cookie:    "datr=only_partial_cookie",
			Status:    "active",
		},
		{
			SessionID:   "muse_valid",
			Email:       "muse-1@meta.local",
			AccountName: "Muse Creator",
			Cookie:      "hatch_sess=sess_secret_999; datr=d1",
			Proxy:       "http://127.0.0.1:7890",
			Status:      "active",
		},
	}

	// 1. 不存在的账号返回 error
	if _, err := p.ExecuteAccountAction("non_existent", "open_web"); err == nil {
		t.Fatalf("expected error for non-existent account")
	}

	// 2. 空 Cookie 与缺少 hatch_sess 均返回 ok=false
	emptyRes, err := p.ExecuteAccountAction("muse_empty", "open_web")
	if err != nil {
		t.Fatalf("unexpected error on empty cookie open_web: %v", err)
	}
	if emptyRes["ok"] != false {
		t.Fatalf("expected ok=false for empty cookie, got %+v", emptyRes)
	}

	partialRes, err := p.ExecuteAccountAction("muse_partial", "open_web")
	if err != nil {
		t.Fatalf("unexpected error on partial cookie open_web: %v", err)
	}
	if partialRes["ok"] != false || !strings.Contains(partialRes["error"].(string), "hatch_sess") {
		t.Fatalf("expected ok=false mentioning hatch_sess, got %+v", partialRes)
	}

	// 3. 有效凭据注入与代理透传，且返回值脱敏不得包含明文 Cookie
	var capturedSess *metaMuseSession
	var capturedURL string
	p.openBrowserFn = func(_ context.Context, sess *metaMuseSession, targetURL string) (string, error) {
		capturedSess = sess
		capturedURL = targetURL
		return targetURL, nil
	}

	res, err := p.ExecuteAccountAction("muse_valid", "open_web")
	if err != nil {
		t.Fatalf("unexpected error on valid open_web: %v", err)
	}
	if res["ok"] != true || res["url"] != "https://muse.ai/" || res["proxy_bound"] != true {
		t.Fatalf("unexpected open_web success result: %+v", res)
	}
	if capturedSess == nil || capturedSess.Cookie != "hatch_sess=sess_secret_999; datr=d1" || capturedSess.Proxy != "http://127.0.0.1:7890" || capturedURL != "https://muse.ai/" {
		t.Fatalf("unexpected captured browser launch args: sess=%+v url=%q", capturedSess, capturedURL)
	}
	if msg, _ := res["message"].(string); !strings.Contains(msg, "Muse Creator") || !strings.Contains(msg, "http://127.0.0.1:7890") {
		t.Fatalf("expected account display name and proxy hint in message, got %q", msg)
	}
	rawJSON, _ := json.Marshal(res)
	if strings.Contains(string(rawJSON), "sess_secret_999") {
		t.Fatalf("open_web response must not expose raw cookie secret: %s", string(rawJSON))
	}

	// 4. 浏览器启动失败返回 ok=false 与错误摘要
	p.openBrowserFn = func(_ context.Context, _ *metaMuseSession, _ string) (string, error) {
		return "", errors.New("chrome binary missing")
	}
	failRes, err := p.ExecuteAccountAction("muse_valid", "open_web")
	if err != nil {
		t.Fatalf("unexpected error when openBrowserFn fails: %v", err)
	}
	if failRes["ok"] != false || !strings.Contains(failRes["error"].(string), "chrome binary missing") {
		t.Fatalf("expected ok=false with failure detail, got %+v", failRes)
	}
}

func buildTestValidMP4Bytes(mdatPayloadSize int) []byte {
	total := 16 + 16 + 8 + mdatPayloadSize
	buf := make([]byte, total)
	binary.BigEndian.PutUint32(buf[0:4], 16)
	copy(buf[4:8], "ftyp")
	binary.BigEndian.PutUint32(buf[16:20], 16)
	copy(buf[20:24], "moov")
	binary.BigEndian.PutUint32(buf[32:36], uint32(8+mdatPayloadSize))
	copy(buf[36:40], "mdat")
	return buf
}

func TestMetaMuseProvider_DownloadUpstreamVideoRetryAndProxy(t *testing.T) {
	validMP4 := buildTestValidMP4Bytes(64)
	truncatedMP4 := append([]byte(nil), validMP4[:40]...) // declares larger mdat than actual bytes

	var attempts atomic.Int32
	var gotCookie string
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		n := attempts.Add(1)
		switch n {
		case 1:
			// Simulate CDN not yet replicated
			w.WriteHeader(http.StatusAccepted)
		case 2:
			// Simulate truncated/incomplete MP4 payload
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(truncatedMP4)
		default:
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(validMP4)
		}
	}))
	defer cdnSrv.Close()

	p := NewMetaMuseProvider(nil, "")
	p.skipDB = true

	// 1. Direct retry recovery: 202 -> truncated MP4 -> valid complete MP4
	dataURL, source, err := p.acquireCompleteMuseVideoDataURL(
		context.Background(),
		nil,
		&metaMuseSession{Cookie: "hatch_sess=test_cookie"},
		"",
		MuseUpstreamMeta{
			UpstreamAssetURL: cdnSrv.URL + "/media/raw/video.mp4",
			ExpectedBytes:    int64(len(validMP4)),
		},
	)
	if err != nil {
		t.Fatalf("expected retry recovery to succeed, got err=%v", err)
	}
	if source != "upstream_http" || !strings.HasPrefix(dataURL, "data:video/mp4;base64,") {
		t.Fatalf("unexpected acquire result: source=%q prefix=%q", source, dataURL[:min(32, len(dataURL))])
	}
	if gotCookie != "hatch_sess=test_cookie" {
		t.Fatalf("expected session cookie forwarded, got %q", gotCookie)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}

	// 2. Proxy binding verification: session proxy must be configured on HTTP client
	var proxyHit atomic.Bool
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHit.Store(true)
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(validMP4)
	}))
	defer proxySrv.Close()

	proxiedURL, err := p.downloadFullUpstreamVideoAsDataURLWithSession(
		context.Background(),
		"http://example.invalid/video.mp4",
		&metaMuseSession{
			Cookie: "hatch_sess=proxy_cookie",
			Proxy:  proxySrv.URL,
		},
		int64(len(validMP4)),
	)
	if err != nil {
		t.Fatalf("expected proxied download to succeed, got %v", err)
	}
	if !proxyHit.Load() || !strings.HasPrefix(proxiedURL, "data:video/mp4;base64,") {
		t.Fatalf("expected request to route through session proxy, proxyHit=%v", proxyHit.Load())
	}
}

func TestMetaMuseProtoHookJS_TopLevelPresentationSeqAndSession(t *testing.T) {
	for _, want := range []string{
		"pr.message_id || pr.id || p.message_id || p.id",
		"pr.seq ?? pr.chat_event_seq ?? p.seq ?? p.chat_event_seq",
		"pr.session_id || p.session_id || pr.chat_context?.chat_id",
		"m.session_id || p.session_id || m.chat_context?.chat_id",
	} {
		if !strings.Contains(museProtoHookJS, want) {
			t.Fatalf("expected museProtoHookJS to contain %q", want)
		}
	}
}
