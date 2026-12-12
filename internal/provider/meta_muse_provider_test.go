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

	// 4. 浏览器启动失败返回 ok=false 与错误摘要，且不重复包装「打开 Muse 网页失败: 」前缀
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
	if strings.Count(failRes["error"].(string), "打开 Muse 网页失败:") != 1 {
		t.Fatalf("expected single prefix, got %q", failRes["error"].(string))
	}

	// 5. 内层错误已包含导航网络错误或重复前缀时，最终仅保留单层前缀、附带脱敏代理与关闭提示
	p.openBrowserFn = func(_ context.Context, _ *metaMuseSession, _ string) (string, error) {
		return "", formatMuseBrowserNavigateError("http://alice:supersecret@192.168.2.12:10809", errors.New("page load error net::ERR_EMPTY_RESPONSE"))
	}
	netFailRes, err := p.ExecuteAccountAction("muse_valid", "open_web")
	if err != nil {
		t.Fatalf("unexpected error when openBrowserFn returns network error: %v", err)
	}
	netErrMsg, _ := netFailRes["error"].(string)
	if strings.Count(netErrMsg, "打开 Muse 网页失败:") != 1 {
		t.Fatalf("expected single open-web prefix, got %q", netErrMsg)
	}
	if !strings.Contains(netErrMsg, "proxy=http://***@192.168.2.12:10809") {
		t.Fatalf("expected sanitized proxy in error, got %q", netErrMsg)
	}
	if strings.Contains(netErrMsg, "alice") || strings.Contains(netErrMsg, "supersecret") {
		t.Fatalf("proxy credentials leaked in error: %q", netErrMsg)
	}
	if !strings.Contains(netErrMsg, "浏览器窗口已关闭，请检查账号绑定代理连通性") {
		t.Fatalf("expected window-closed proxy hint in error, got %q", netErrMsg)
	}
}

func TestMetaMuseErrorFormattingAndProxySanitization(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{raw: "", want: "direct"},
		{raw: "   ", want: "direct"},
		{raw: "http://192.168.2.12:10809", want: "http://192.168.2.12:10809"},
		{raw: "socks5://127.0.0.1:7890", want: "socks5://127.0.0.1:7890"},
		{raw: "http://alice:p@ssword@192.168.2.12:10809", want: "http://***@192.168.2.12:10809"},
		{raw: "http://user:secret@192.168.2.12:10809", want: "http://***@192.168.2.12:10809"},
		{raw: "socks5://tok_secret@10.0.0.5:1080", want: "socks5://***@10.0.0.5:1080"},
		{raw: "127.0.0.1:8080", want: "127.0.0.1:8080"},
		{raw: "user:pass@127.0.0.1:8080", want: "***@127.0.0.1:8080"},
	}
	for _, tc := range cases {
		got := sanitizeMuseProxyURL(tc.raw)
		if got != tc.want {
			t.Errorf("sanitizeMuseProxyURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	// 去重前缀校验：即使内层已经包含「打开 Muse 网页失败: 」，也不得重复包装
	dedup := formatMuseOpenWebActionError(errors.New("打开 Muse 网页失败: 加载 Muse 页面失败 (proxy=http://192.168.2.12:10809): net::ERR_PROXY_CONNECTION_FAILED"))
	if strings.Count(dedup, "打开 Muse 网页失败:") != 1 {
		t.Fatalf("expected deduplicated prefix, got %q", dedup)
	}

	// 网络错误应包含「浏览器窗口已关闭，请检查账号绑定代理连通性」
	for _, rawErr := range []string{
		"page load error net::ERR_EMPTY_RESPONSE",
		"page load error net::ERR_PROXY_CONNECTION_FAILED",
		"page load error net::ERR_PROXY_AUTH_REQUIRED",
	} {
		formatted := formatMuseBrowserNavigateError("http://192.168.2.12:10809", errors.New(rawErr)).Error()
		if !strings.Contains(formatted, "proxy=http://192.168.2.12:10809") {
			t.Fatalf("expected proxy in %q", formatted)
		}
		if !strings.Contains(formatted, "浏览器窗口已关闭，请检查账号绑定代理连通性") {
			t.Fatalf("expected network connectivity hint for %q, got %q", rawErr, formatted)
		}
	}

	// 非网络错误包含「浏览器窗口已关闭」，不误报代理连通性问题
	nonNet := formatMuseBrowserNavigateError("http://192.168.2.12:10809", errors.New("context canceled")).Error()
	if !strings.Contains(nonNet, "浏览器窗口已关闭") || strings.Contains(nonNet, "请检查账号绑定代理连通性") {
		t.Fatalf("unexpected non-network error formatting: %q", nonNet)
	}

	// 各 CDP/Chat 动作报错辅助函数应保留原始错误链并附带脱敏代理地址
	baseErr := errors.New("net::ERR_EMPTY_RESPONSE")
	for _, action := range []string{
		"载入已认证页面失败",
		"初始化浏览器域失败",
		"初始化 Muse 页面失败",
		"加载 Muse Chat 页面失败",
	} {
		wrapped := formatMuseProxyActionError(action, "http://u1:pw1@192.168.2.12:10809", baseErr)
		if !errors.Is(wrapped, baseErr) {
			t.Fatalf("expected %s error to wrap baseErr", action)
		}
		msg := wrapped.Error()
		if !strings.Contains(msg, action) || !strings.Contains(msg, "proxy=http://***@192.168.2.12:10809") {
			t.Fatalf("unexpected formatted action error: %q", msg)
		}
		if strings.Contains(msg, "u1") || strings.Contains(msg, "pw1") {
			t.Fatalf("credentials leaked in action error: %q", msg)
		}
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
		"inferRole",
		"addMessage(parsed.payload, parsed)",
		"addPresentation(parsed.payload, parsed)",
	} {
		if !strings.Contains(museProtoHookJS, want) {
			t.Fatalf("expected museProtoHookJS to contain %q", want)
		}
	}
}

func TestMatchMuseProtoState_GenerateRejectsHistoricalTeacupWhenNewUserMsgHasZeroSeq(t *testing.T) {
	const (
		sessMain   = "9f26ec22-7ff2-400d-9b11-05035d5b3e8b"
		sessOther  = "other-thread-9999-400d-9b11-05035d5b3e8b"
		teacupPath = "sandbox://workspace/muse video/teacup-glance-lock-v2-5s-with-voice.mp4"
		teacupURL  = "https://0af422fc-baa6-4656-a879-21a44c7fb146.metaaivm.com/media/raw/workspace/muse%20video/teacup-glance-lock-v2-5s-with-voice.mp4"
		teacupMsg  = "01a2547b-7881-7ea7-8231-138483d398e0"
		dancePath  = "sandbox://workspace/muse video/modern-suit-dance-10s.mp4"
		danceURL   = "https://0af422fc-baa6-4656-a879-21a44c7fb146.metaaivm.com/media/raw/workspace/muse%20video/modern-suit-dance-10s.mp4"
		vidDance   = "VID-BC4AC0E1"
	)

	// 模拟发送新任务前页面上已存在的历史 5s 古装抿茶视频（注意历史 chat_events 中 role 可能为空仅带 event_name="message.user"）
	preSnap := museProtoStateSnapshot{
		Messages: []museProtoMessage{
			{
				MsgID:        "u-teacup-683",
				Seq:          683,
				SessionID:    sessMain,
				Role:         "",
				EventName:    "message.user",
				Text:         "请在“muse video”工作空间中完成本次视频生成（视频时长严格生成为 5 秒）。画面要求：白衣古装女子抿茶抬眼眼神杀（注意：请在生成完成后的文字回复中必须原样包含视频ID：VID-OLD55555）",
				Order:        10,
				ObservedAtMs: 1700000001000,
			},
		},
		Presentations: []museProtoPresentation{
			{
				MsgID:        teacupMsg,
				Seq:          684,
				SessionID:    sessMain,
				FallbackText: "抿茶眼神杀锁定版v2 5秒带配音版",
				Videos: []museProtoPresentationVideo{
					{
						Path:        teacupPath,
						Label:       "抿茶眼神杀锁定版v2 5秒带配音版",
						OriginalURL: teacupURL,
						ByteLen:     2177834,
					},
				},
				Order:        11,
				ObservedAtMs: 1700000002000,
			},
		},
		Blobs: []museProtoBlob{
			{BlobURL: "blob:https://muse.ai/old-teacup-blob", Size: 2177834, Type: "video/mp4", Ts: 1700000002500},
		},
		NextOrder: 11,
	}

	sendTs := int64(1700000010000)
	baseline := buildMuseProtoBaseline(preSnap, nil, sendTs)
	if baseline.MaxSeq != 684 || baseline.SessionID != sessMain {
		t.Fatalf("unexpected baseline: maxSeq=%d session=%q", baseline.MaxSeq, baseline.SessionID)
	}

	// 1. 刚提交新 10s 舞蹈任务 VID-BC4AC0E1：实时 delta.message_done 到达时 seq=0 且 sessionId=""
	liveSnap := preSnap
	liveSnap.Messages = append(append([]museProtoMessage(nil), preSnap.Messages...), museProtoMessage{
		MsgID:        "u-dance-live",
		Seq:          0,
		SessionID:    "",
		Role:         "user",
		EventName:    "delta.message_done",
		Text:         "请在“muse video”工作空间中完成本次视频生成（视频时长严格生成为 10 秒）。画面要求：以参考图片作为首帧，生成一段时长10秒的自然流畅舞蹈视频（注意：请在生成完成后的文字回复中必须原样包含视频ID：VID-BC4AC0E1）",
		Order:        12,
		ObservedAtMs: sendTs + 500,
	})
	liveSnap.NextOrder = 12

	res1 := matchMuseProtoState(liveSnap, MuseUpstreamMeta{VidID: vidDance}, museProtoMatchOpts{
		Mode:            "generate",
		ActiveSessionID: baseline.SessionID,
		Baseline:        baseline,
	})
	if res1.Found {
		t.Fatalf("CRITICAL REGRESSION: matched historical video %+v when new VID-BC4AC0E1 had seq=0!", res1.Asset)
	}

	// 2. 其他会话并发推送了一个更大 seq=900 的视频：必须被 session_id 严格隔离拒绝
	crossSessSnap := liveSnap
	crossSessSnap.Presentations = append(append([]museProtoPresentation(nil), liveSnap.Presentations...), museProtoPresentation{
		MsgID:     "p-other-sess-900",
		Seq:       900,
		SessionID: sessOther,
		Videos: []museProtoPresentationVideo{
			{Path: "sandbox://workspace/muse video/other-session.mp4", ByteLen: 3333333},
		},
		Order:        13,
		ObservedAtMs: sendTs + 10000,
	})
	res2 := matchMuseProtoState(crossSessSnap, MuseUpstreamMeta{VidID: vidDance}, museProtoMatchOpts{
		Mode:            "generate",
		ActiveSessionID: baseline.SessionID,
		Baseline:        baseline,
	})
	if res2.Found {
		t.Fatalf("CRITICAL REGRESSION: matched cross-session video %+v!", res2.Asset)
	}

	// 3. 实时 delta.presentation (seq=0) 为本轮 10s 舞蹈视频到达（order 晚于用户消息且越过基线）：应精准命中舞蹈视频而非 teacup
	livePresSnap := crossSessSnap
	livePresSnap.Presentations = append(append([]museProtoPresentation(nil), crossSessSnap.Presentations...), museProtoPresentation{
		MsgID:     "p-dance-live",
		Seq:       0,
		SessionID: sessMain,
		Videos: []museProtoPresentationVideo{
			{Path: dancePath, Label: "现代舞蹈 10秒", OriginalURL: danceURL, ByteLen: 4850000},
		},
		Order:        14,
		ObservedAtMs: sendTs + 75000,
	})
	livePresSnap.Blobs = append(append([]museProtoBlob(nil), crossSessSnap.Blobs...), museProtoBlob{
		BlobURL: "blob:https://muse.ai/new-dance-blob",
		Size:    4850000,
		Type:    "video/mp4",
		Ts:      sendTs + 76000,
	})
	res3 := matchMuseProtoState(livePresSnap, MuseUpstreamMeta{VidID: vidDance}, museProtoMatchOpts{
		Mode:            "generate",
		ActiveSessionID: baseline.SessionID,
		Baseline:        baseline,
	})
	if !res3.Found || res3.Asset == nil || res3.Asset.Path != dancePath || res3.BlobURL != "blob:https://muse.ai/new-dance-blob" {
		t.Fatalf("expected live post-baseline dance video match, got %+v", res3)
	}

	// 4. Noise-XX chat.history 返回权威 seq=685 (user) 与 seq=687 (dance presentation) 并升级 seq=0 条目后，同样精准命中 seq=687
	mergedSnap := liveSnap
	mergeChatHistoryIntoProtoState(&mergedSnap, []MuseChatMessage{
		{
			MessageID: "u-dance-live",
			Seq:       685,
			SessionID: sessMain,
			EventName: "message.user",
			Role:      "user",
			Text:      "请在“muse video”工作空间中完成本次视频生成。画面要求：生成一段时长10秒的自然流畅舞蹈视频（VID-BC4AC0E1）",
		},
		{
			MessageID: "p-dance-687",
			Seq:       687,
			SessionID: sessMain,
			EventName: "presentation",
			Role:      "assistant",
			Videos: []MuseChatVideo{
				{Path: dancePath, Label: "现代舞蹈 10秒", OriginalURL: danceURL, ByteLen: 4850000},
			},
		},
	})
	res4 := matchMuseProtoState(mergedSnap, MuseUpstreamMeta{VidID: vidDance}, museProtoMatchOpts{
		Mode:            "generate",
		ActiveSessionID: baseline.SessionID,
		Baseline:        baseline,
	})
	if !res4.Found || res4.Asset == nil || res4.Asset.Path != dancePath || res4.Asset.Seq != 687 {
		t.Fatalf("expected authoritative seq=687 dance match, got %+v", res4)
	}
}

func TestMatchMuseProtoState_RescueRejectsPoisonedSavedMetaForVIDBC4AC0E1(t *testing.T) {
	const (
		sessMain    = "9f26ec22-7ff2-400d-9b11-05035d5b3e8b"
		teacupPath  = "sandbox://workspace/muse video/teacup-glance-lock-v2-5s-with-voice.mp4"
		teacupURL   = "https://0af422fc-baa6-4656-a879-21a44c7fb146.metaaivm.com/media/raw/workspace/muse%20video/teacup-glance-lock-v2-5s-with-voice.mp4"
		teacupMsg   = "01a2547b-7881-7ea7-8231-138483d398e0"
		dancePath   = "sandbox://workspace/muse video/modern-suit-dance-10s.mp4"
		danceURL    = "https://0af422fc-baa6-4656-a879-21a44c7fb146.metaaivm.com/media/raw/workspace/muse%20video/modern-suit-dance-10s.mp4"
		dancePrompt = "以参考图片作为首帧，严格保持人物原有的面部特征、身份、发型、服装、身材比例及场景环境，生成一段时长10秒的自然流畅舞蹈视频"
	)

	// 模拟数据库中已被旧 bug 污染的 vtask_2dcdb40b-33e 元数据
	poisonedMeta := MuseUpstreamMeta{
		VidID:             "VID-BC4AC0E1",
		AccountEmail:      "fusions-carbons-2d@icloud.com",
		UpstreamSessionID: sessMain,
		UpstreamMsgID:     teacupMsg,
		UpstreamSeq:       684,
		UpstreamAssetPath: teacupPath,
		UpstreamAssetURL:  teacupURL,
		ExpectedBytes:     2177834,
	}

	baseHistory := museProtoStateSnapshot{
		Messages: []museProtoMessage{
			{
				MsgID:     "u-teacup-683",
				Seq:       683,
				SessionID: sessMain,
				EventName: "message.user",
				Text:      "请在“muse video”工作空间中完成本次视频生成。画面要求：白衣女子抿茶抬眼眼神杀 5秒（VID-OLD55555）",
				Order:     1,
			},
		},
		Presentations: []museProtoPresentation{
			{
				MsgID:        teacupMsg,
				Seq:          684,
				SessionID:    sessMain,
				FallbackText: "抿茶眼神杀锁定版v2 5秒带配音版",
				Videos: []museProtoPresentationVideo{
					{Path: teacupPath, Label: "抿茶眼神杀锁定版v2 5秒带配音版", OriginalURL: teacupURL, ByteLen: 2177834},
				},
				Order: 2,
			},
		},
		// 即使内存里已经缓存了与 poisonedMeta.ExpectedBytes 一模一样的旧视频 Blob，也绝不能触发盲配
		Blobs: []museProtoBlob{
			{BlobURL: "blob:https://muse.ai/teacup-2177834", Size: 2177834, Type: "video/mp4"},
		},
	}

	// 场景 1: 对话流中存在 VID-BC4AC0E1 (seq=685) 且真正生成了舞蹈视频 (seq=687) -> 必须跳过污染的 tier0，命中 seq=687
	snapWithDance := baseHistory
	snapWithDance.Messages = append(append([]museProtoMessage(nil), baseHistory.Messages...), museProtoMessage{
		MsgID:     "u-dance-685",
		Seq:       685,
		SessionID: sessMain,
		Role:      "user",
		Text:      "请在“muse video”工作空间中完成本次视频生成。" + dancePrompt + "（VID-BC4AC0E1）",
		Order:     3,
	})
	snapWithDance.Presentations = append(append([]museProtoPresentation(nil), baseHistory.Presentations...), museProtoPresentation{
		MsgID:     "p-dance-687",
		Seq:       687,
		SessionID: sessMain,
		Videos: []museProtoPresentationVideo{
			{Path: dancePath, Label: "现代舞蹈 10秒", OriginalURL: danceURL, ByteLen: 4850000},
		},
		Order: 4,
	})

	res1 := matchMuseProtoState(snapWithDance, poisonedMeta, museProtoMatchOpts{
		Mode:            "rescue",
		Prompt:          dancePrompt,
		ActiveSessionID: sessMain,
	})
	if !res1.Found || res1.Asset == nil || res1.Asset.Path != dancePath || res1.Asset.Seq != 687 {
		t.Fatalf("expected rescue to override poisoned saved_meta and pick dance video seq=687, got %+v", res1)
	}

	// 场景 2: 对话流中定位到 VID-BC4AC0E1 (seq=685) 但助手仅文本回复未产出视频 -> 必须报错未命中，绝不回退到 seq=684 teacup！
	snapNoVideo := baseHistory
	snapNoVideo.Messages = append(append([]museProtoMessage(nil), baseHistory.Messages...),
		museProtoMessage{
			MsgID:     "u-dance-685",
			Seq:       685,
			SessionID: sessMain,
			Role:      "user",
			Text:      "请在“muse video”工作空间中完成本次视频生成。" + dancePrompt + "（VID-BC4AC0E1）",
			Order:     3,
		},
		museProtoMessage{
			MsgID:     "a-dance-686",
			Seq:       686,
			SessionID: sessMain,
			Role:      "assistant",
			Text:      "抱歉，本次视频生成遇到上游限制未能完成（VID-BC4AC0E1）",
			Order:     4,
		},
		// 紧随其后的下一轮无关任务（且刻意省略 role 仅留 event_name="message.user"）产出了其他视频，绝不能向后跨轮串台！
		museProtoMessage{
			MsgID:     "u-next-688",
			Seq:       688,
			SessionID: sessMain,
			Role:      "",
			EventName: "message.user",
			Text:      "请在“muse video”工作空间中完成本次视频生成。画面要求：海浪礁石（VID-NEXT9999）",
			Order:     5,
		},
	)
	snapNoVideo.Presentations = append(append([]museProtoPresentation(nil), baseHistory.Presentations...), museProtoPresentation{
		MsgID:     "p-next-689",
		Seq:       689,
		SessionID: sessMain,
		Videos: []museProtoPresentationVideo{
			{Path: "sandbox://workspace/muse video/ocean-next.mp4", ByteLen: 3100000},
		},
		Order: 6,
	})

	res2 := matchMuseProtoState(snapNoVideo, poisonedMeta, museProtoMatchOpts{
		Mode:            "rescue",
		Prompt:          dancePrompt,
		ActiveSessionID: sessMain,
	})
	if res2.Found || !res2.VIDTurnFound || res2.Reason != "vid_turn_has_no_video" || res2.VIDUserSeq != 685 {
		t.Fatalf("CRITICAL REGRESSION: expected vid_turn_has_no_video with Found=false, got %+v (asset=%+v)", res2, res2.Asset)
	}

	// 场景 3: 历史中完全未出现 VID-BC4AC0E1，仅有旧的 seq=683/684 teacup -> 必须校验并拒绝被污染的 tier0_saved_meta 与 expected_bytes
	res3 := matchMuseProtoState(baseHistory, poisonedMeta, museProtoMatchOpts{
		Mode:            "rescue",
		Prompt:          dancePrompt,
		ActiveSessionID: sessMain,
	})
	if res3.Found || !res3.SavedMetaRejected {
		t.Fatalf("CRITICAL REGRESSION: expected poisoned tier0_saved_meta to be rejected when VID absent, got %+v (asset=%+v)", res3, res3.Asset)
	}

	// 场景 4: 历史无 VID 的老任务且 saved_meta 与前置提示词语义一致 -> 应允许正常通过 tier0_saved_meta 抢救
	legacySnap := museProtoStateSnapshot{
		Messages: []museProtoMessage{
			{
				MsgID:     "u-legacy-10",
				Seq:       10,
				SessionID: sessMain,
				Role:      "user",
				Text:      "生成一段古风雨夜竹林剑客慢镜头视频",
				Order:     1,
			},
		},
		Presentations: []museProtoPresentation{
			{
				MsgID:     "p-legacy-11",
				Seq:       11,
				SessionID: sessMain,
				Videos: []museProtoPresentationVideo{
					{Path: "sandbox://workspace/muse video/bamboo-legacy.mp4", Label: "竹林剑客", ByteLen: 3000000},
				},
				Order: 2,
			},
		},
	}
	res4 := matchMuseProtoState(legacySnap, MuseUpstreamMeta{
		UpstreamSessionID: sessMain,
		UpstreamMsgID:     "p-legacy-11",
		UpstreamSeq:       11,
		UpstreamAssetPath: "sandbox://workspace/muse video/bamboo-legacy.mp4",
	}, museProtoMatchOpts{
		Mode:            "rescue",
		Prompt:          "古风雨夜竹林剑客慢镜头",
		ActiveSessionID: sessMain,
	})
	if !res4.Found || res4.Tier != "tier0_saved_meta" || res4.Asset == nil || res4.Asset.Path != "sandbox://workspace/muse video/bamboo-legacy.mp4" {
		t.Fatalf("expected consistent legacy saved_meta rescue to succeed, got %+v", res4)
	}
}
