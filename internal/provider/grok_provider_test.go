package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/db"
	officialtypes "ai-web-free/typings/official"
)

func TestParseGrokImageQuota(t *testing.T) {
	observed := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, body           string
		available, estimated bool
		remaining            int64 // -1 means unknown
		reset                time.Time
	}{
		{"explicit and canonical", `{"image":{"available":false},"image_pro":{"available":false},"imagePro":{"available":true,"remainingQueries":8,"remaining":0,"nextAvailableAt":"2026-12-14T00:00:00Z","windowSizeSeconds":60},"imageEdit":null,"video":null,"video720p":null}`, true, false, 8, observed.Add(12 * time.Hour)},
		{"estimated without count", `{"image":null,"imagePro":{"available":true,"remainingQueries":null,"windowSizeSeconds":60,"nextAvailableAt":null},"imageEdit":null,"video":null,"video720p":null}`, true, true, -1, observed.Add(time.Minute)},
		{"legacy priority", `{"imagePro":null,"image_pro":{"isAvailable":true,"remainingCount":3},"image":{"available":false}}`, true, false, 3, time.Time{}},
		{"legacy exhausted", `{"image":{"available":false,"remaining":0,"resetAt":"2026-12-14T00:00:00Z"}}`, false, false, 0, observed.Add(12 * time.Hour)},
		{"flat legacy", `{"remaining":2}`, true, false, 2, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseGrokImageQuota([]byte(tc.body), observed)
			remaining := int64(-1)
			if got.remaining != nil {
				remaining = *got.remaining
			}
			if err != nil || got.available != tc.available || remaining != tc.remaining || got.resetEstimated != tc.estimated || !got.reset.Equal(tc.reset) {
				t.Fatalf("quota = %+v remaining=%d err=%v", got, remaining, err)
			}
		})
	}
	for _, bad := range []string{
		`{"image":null,"imagePro":null,"imageEdit":null,"video":null,"video720p":null}`,
		`{"imagePro":{},"image":{"available":true}}`,
		`{"imagePro":{"available":true,"remainingQueries":"8"}}`,
		`{"imagePro":{"available":true,"nextAvailableAt":"invalid"}}`,
	} {
		if _, err := parseGrokImageQuota([]byte(bad), observed); err == nil {
			t.Errorf("accepted malformed or missing image quota: %s", bad)
		}
	}
}

func TestGrokLeaseAccountPrioritizesHealthyAndSkipsExpired(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})

	p.accounts = []*grokAccount{
		{
			ID:        "acc-expired-status",
			Email:     "bad1@example.com",
			Cookie:    "sso=token_bad1",
			Status:    accounts.StatusExpired,
			LastError: "凭据已失效 HTTP 401",
		},
		{
			ID:        "acc-active-with-401",
			Email:     "bad2@example.com",
			Cookie:    "sso=token_bad2",
			Status:    accounts.StatusActive,
			LastError: "凭据已失效 HTTP 401",
		},
		{
			ID:        "acc-healthy",
			Email:     "good@example.com",
			Cookie:    "sso=token_good",
			Status:    accounts.StatusActive,
			LastError: "",
		},
	}

	lease, err := p.leaseAccount(nil)
	if err != nil {
		t.Fatalf("expected lease success, got err: %v", err)
	}
	if lease.ID != "acc-healthy" {
		t.Fatalf("expected acc-healthy to be leased, got: %s", lease.ID)
	}

	// 再次 lease 并排除 acc-healthy 时，由于剩余两个均为 expired/401，应返回 ErrNoGrokAccountAvailable
	excluded := map[string]bool{"acc-healthy": true}
	_, err2 := p.leaseAccount(excluded)
	if err2 != ErrNoGrokAccountAvailable {
		t.Fatalf("expected ErrNoGrokAccountAvailable when only expired accounts remain, got: %v", err2)
	}
}

func TestGrokProviderImportAndStats(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})

	tokens := []string{
		"sso=token_1; sso-rw=rw_1",
		"user2@example.com----sso=token_2; sso-rw=rw_2",
		"sso=token_1; sso-rw=rw_1", // 重复项
	}
	added := p.AddAccounts(tokens, false)
	if added != 2 {
		t.Fatalf("expected 2 added, got %d", added)
	}

	stats := p.Stats()
	if stats.Total != 2 || stats.Active != 2 {
		t.Fatalf("stats mismatch: total=%d active=%d", stats.Total, stats.Active)
	}

	accountsList := p.ListAccounts("", "", "")
	if len(accountsList) != 2 {
		t.Fatalf("expected 2 accounts, got %d", len(accountsList))
	}
	if accountsList[1].Email != "user2@example.com" {
		t.Fatalf("expected email user2@example.com, got %s", accountsList[1].Email)
	}
}

func TestGrokRefreshModelsFetchesLiveCatalog(t *testing.T) {
	var requests []struct {
		Locale string `json:"locale"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/rest/models" {
			t.Errorf("unexpected catalog request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var payload struct {
			Locale string `json:"locale"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests = append(requests, payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"models": [
				{"modelId": "grok-live-4"},
				{"modelId": "grok-live-4"},
				{"modelId": "grok-plugins-4p5-excel"},
				{"modelId": "imagine-agent-mode"},
				{"modelId": "imagine-video-prompt-enhance"},
				{"modelId": ""}
			],
			"defaultFreeModel": "grok-live-default"
		}`)
	}))
	defer server.Close()

	provider := NewGrokProvider(nil, server.URL, "", accounts.PoolPolicy{})
	models, err := provider.RefreshModels(context.Background())
	if err != nil {
		t.Fatalf("refresh models: %v", err)
	}
	if len(models) != 1 || models[0] != "grok-live-4" {
		t.Fatalf("unexpected live models (noise should be filtered): %v", models)
	}
	if len(requests) != 1 || requests[0].Locale != "en-US" {
		t.Fatalf("unexpected catalog requests: %+v", requests)
	}
	provider.modelMu.RLock()
	defaultModel := provider.defaultModel
	provider.modelMu.RUnlock()
	if defaultModel != "grok-live-default" {
		t.Fatalf("unexpected default model: %q", defaultModel)
	}
	if cached := provider.CachedModels(); len(cached) != 1 || cached[0] != "grok-live-4" {
		t.Fatalf("unexpected cached models: %v", cached)
	}
	if provider.ModelsCachedAt().IsZero() {
		t.Fatal("expected model cache timestamp")
	}

	// 0 accounts: Descriptor should not expose models or image capability.
	if featured := provider.Descriptor().FeaturedModels; len(featured) != 0 {
		t.Fatalf("expected empty featured models with 0 accounts, got: %v", featured)
	}
	if imageModels := provider.Descriptor().ImageModels; len(imageModels) != 0 {
		t.Fatalf("expected empty image models with 0 image-capable accounts, got: %v", imageModels)
	}

	// Active free account without image quota: chat models exposed, image_generation/ImageModels hidden, Stats.ImageLimited=1.
	provider.AddAccounts([]string{"free@example.com----sso=free-cookie"}, false)
	noQuota := false
	provider.mu.Lock()
	provider.accounts[0].ImageQuotaAvailable = &noQuota
	provider.mu.Unlock()

	if stats := provider.Stats(); stats.Active != 1 || stats.ImageLimited != 1 {
		t.Fatalf("expected Active=1 ImageLimited=1, got %+v", stats)
	}
	if provider.ImageCapableCount() != 0 {
		t.Fatalf("expected ImageCapableCount=0, got %d", provider.ImageCapableCount())
	}
	freeDesc := EnrichDescriptor(provider)
	if len(freeDesc.FeaturedModels) != 1 || freeDesc.FeaturedModels[0] != "grok-live-4" {
		t.Fatalf("unexpected descriptor models for active free account: %v", freeDesc.FeaturedModels)
	}
	if len(freeDesc.ImageModels) != 0 || freeDesc.ImageCapable != 0 || freeDesc.ImageUnavailableReason == "" {
		t.Fatalf("expected grok image disabled for free account, got %+v", freeDesc)
	}
	for _, capName := range freeDesc.Capabilities {
		if capName == "image_generation" {
			t.Fatalf("did not expect image_generation in active capabilities when ImageCapableCount=0: %v", freeDesc.Capabilities)
		}
	}

	// Account with confirmed image quota: image_generation & grok-2-image exposed.
	hasQuota := true
	provider.mu.Lock()
	provider.accounts[0].ImageQuotaAvailable = &hasQuota
	provider.mu.Unlock()

	if stats := provider.Stats(); stats.Active != 1 || stats.ImageLimited != 0 {
		t.Fatalf("expected Active=1 ImageLimited=0, got %+v", stats)
	}
	if provider.ImageCapableCount() != 1 {
		t.Fatalf("expected ImageCapableCount=1, got %d", provider.ImageCapableCount())
	}
	paidDesc := EnrichDescriptor(provider)
	if len(paidDesc.ImageModels) != 1 || paidDesc.ImageModels[0] != "grok-2-image" || paidDesc.ImageCapable != 1 || paidDesc.ImageUnavailableReason != "" {
		t.Fatalf("expected grok-2-image enabled for image-capable account, got %+v", paidDesc)
	}
}

func TestGrokProviderRebalanceAndBackfill(t *testing.T) {
	pol := accounts.PoolPolicy{
		ActiveTarget:  3,
		MinHealthy:    2,
		MaxActive:     5,
		ActivateBatch: 3,
	}
	p := NewGrokProvider(nil, "https://grok.com", "", pol)

	var tokens []string
	for i := 1; i <= 10; i++ {
		tokens = append(tokens, fmt.Sprintf("u%d@example.com----sso=token_%d", i, i))
	}
	p.AddAccounts(tokens, false)

	// 调谐后应只有 3 个 active，其余 7 个 standby
	stats := p.Stats()
	if stats.Active != 3 {
		t.Fatalf("expected 3 active accounts, got %d", stats.Active)
	}
	if stats.Standby != 7 {
		t.Fatalf("expected 7 standby accounts, got %d", stats.Standby)
	}

	// 模拟当前活跃账号全部由于 429 冷却或封禁
	p.mu.Lock()
	for _, a := range p.accounts {
		if a.Status == accounts.StatusActive {
			a.Status = accounts.StatusBanned
		}
	}
	p.mu.Unlock()

	// 再次触发调谐，应自动从待命池补位 3 个
	results := p.Rebalance()
	if len(results) == 0 || results[0].Activated != 3 {
		t.Fatalf("expected 3 accounts activated, got %+v", results)
	}

	statsAfter := p.Stats()
	if statsAfter.Active != 3 {
		t.Fatalf("expected 3 active accounts after rebalance, got %d", statsAfter.Active)
	}
	if statsAfter.Banned != 3 {
		t.Fatalf("expected 3 banned accounts, got %d", statsAfter.Banned)
	}
	if statsAfter.Standby != 4 {
		t.Fatalf("expected 4 standby accounts left, got %d", statsAfter.Standby)
	}
}

func TestGrokProviderAccountActions(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"sso=action_token; sso-rw=action_rw"}, false)

	list := p.ListAccounts("", "", "")
	if len(list) != 1 {
		t.Fatalf("expected 1 account, got %d", len(list))
	}
	acctID := list[0].ID

	// 1. 转为待命
	res, err := p.ExecuteAccountAction(acctID, "standby")
	if err != nil || res["status"] != "standby" {
		t.Fatalf("failed to standby: %v, %v", res, err)
	}
	if p.Stats().Standby != 1 {
		t.Fatalf("expected 1 standby account")
	}

	// 2. 重新激活
	res, err = p.ExecuteAccountAction(acctID, "activate")
	if err != nil || res["status"] != "active" {
		t.Fatalf("failed to activate: %v, %v", res, err)
	}
	if p.Stats().Active != 1 {
		t.Fatalf("expected 1 active account")
	}

	// 3. 读取 Cookie
	res, err = p.ExecuteAccountAction(acctID, "get_cookie")
	if err != nil || res["cookie"] != "sso=action_token; sso-rw=action_rw" {
		t.Fatalf("failed to get_cookie: %v, %v", res, err)
	}

	// 4. 手动更新 Cookie
	updRes, err := p.UpdateAccountCookie(acctID, "sso=new_sso; sso-rw=new_rw")
	if err != nil || updRes["updated"] != true {
		t.Fatalf("failed to update cookie: %v, %v", updRes, err)
	}
	res, err = p.ExecuteAccountAction(acctID, "get_cookie")
	if err != nil || res["cookie"] != "sso=new_sso; sso-rw=new_rw" {
		t.Fatalf("failed to verify updated cookie: %v, %v", res, err)
	}

	// 5. 停用
	res, err = p.ExecuteAccountAction(acctID, "disable")
	if err != nil || res["status"] != "disabled" {
		t.Fatalf("failed to disable: %v, %v", res, err)
	}
	if p.Stats().Disabled != 1 {
		t.Fatalf("expected 1 disabled account")
	}

	// 6. 删除
	res, err = p.ExecuteAccountAction(acctID, "delete")
	if err != nil || res["deleted"] != true {
		t.Fatalf("failed to delete: %v, %v", res, err)
	}
	if p.Stats().Total != 0 {
		t.Fatalf("expected 0 accounts left")
	}
}

func waitForGrokLoginTask(t *testing.T, p *GrokProvider, total int) KamiLoginTask {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if task := p.ActiveKamiLoginTask(); task != nil && task.Status == "completed" && task.Completed >= total {
			return *task
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for Grok login task, got %+v", p.ActiveKamiLoginTask())
	return KamiLoginTask{}
}

func TestGrokKamiImportAutoLoginUpdatesSSO(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.grokLoginMu.Lock()
	p.grokLoginCooldown = 0
	p.grokLoginMu.Unlock()
	p.grokLoginFn = func(_ context.Context, card GrokCardAccount, options GrokLoginOptions) (string, error) {
		if options.Headless {
			t.Errorf("expected headed login by default")
		}
		if card.Email == "" || card.Password == "" || card.TOTPSecret == "" {
			t.Fatalf("incomplete card: %+v", card)
		}
		return "sso=new_token; sso-rw=new_rw", nil
	}

	result, err := p.ImportCredentials(ImportRequest{
		CredentialType: "kami",
		RawText:        "user@example.com|password123|JBSWY3DPEHPK3PXP",
		Persist:        false,
		AutoLogin:      true,
	})
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if result.Added != 1 || result.Failed != 0 {
		t.Fatalf("unexpected import result: %+v", result)
	}

	task := waitForGrokLoginTask(t, p, 1)
	if task.Status != "completed" || task.Success != 1 || task.Failed != 0 {
		t.Fatalf("unexpected task: %+v", task)
	}
	list := p.ListAccounts("kami", "", "")
	if len(list) != 1 {
		t.Fatalf("expected one kami account, got %d", len(list))
	}
	if list[0].Status != "active" || !list[0].HasKamiCredentials || list[0].TokenPreview == "未提取 SSO" {
		t.Fatalf("account was not activated: %+v", list[0])
	}
	if list[0].LastAction != "login" || !list[0].LastActionOK {
		t.Fatalf("login action state missing: %+v", list[0])
	}
}

func TestGrokLoginActionReturnsAsyncTask(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"login@example.com|password123|JBSWY3DPEHPK3PXP"}, false)
	p.grokLoginMu.Lock()
	p.grokLoginCooldown = 0
	p.grokLoginMu.Unlock()
	p.grokLoginFn = func(_ context.Context, _ GrokCardAccount, _ GrokLoginOptions) (string, error) {
		return "sso=action_cookie; sso-rw=action_rw", nil
	}

	result, err := p.ExecuteAccountActionWithOpts("grok-login", "login", true)
	if err != nil {
		t.Fatalf("login action failed: %v", err)
	}
	taskID, _ := result["task_id"].(string)
	if taskID == "" || result["task"] == nil {
		t.Fatalf("login action did not return a task: %+v", result)
	}
	task := waitForGrokLoginTask(t, p, 1)
	if task.ID != taskID || task.Success != 1 {
		t.Fatalf("unexpected login task: %+v", task)
	}
	if !p.DismissKamiLoginTask(taskID) {
		t.Fatalf("expected completed task to be dismissible")
	}
}

func TestGrokLoginFailureKeepsCardCredentials(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"failed@example.com|password123|JBSWY3DPEHPK3PXP"}, false)
	p.grokLoginMu.Lock()
	p.grokLoginCooldown = 0
	p.grokLoginFn = func(_ context.Context, _ GrokCardAccount, _ GrokLoginOptions) (string, error) {
		return "", errors.New("captcha required")
	}
	p.grokLoginMu.Unlock()

	task, err := p.StartKamiPendingLogin(false, true)
	if err != nil {
		t.Fatalf("start login failed: %v", err)
	}
	completed := waitForGrokLoginTask(t, p, 1)
	if completed.ID != task.ID || completed.Failed != 1 || completed.Success != 0 {
		t.Fatalf("unexpected failed task: %+v", completed)
	}

	p.mu.RLock()
	account := p.findGrokAccountLocked("grok-failed")
	p.mu.RUnlock()
	if account == nil || account.Password == "" || account.TOTPSecret == "" || account.Cookie != "" {
		t.Fatalf("card credentials were lost: %+v", account)
	}
	if account.Status != accounts.StatusPending || account.LastError == "" {
		t.Fatalf("failure state was not recorded: %+v", account)
	}
}

func TestGrokLoginQueueCancellation(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.AddAccounts([]string{
		"first@example.com|password123|JBSWY3DPEHPK3PXP",
		"second@example.com|password123|JBSWY3DPEHPK3PXP",
	}, false)
	p.grokLoginMu.Lock()
	p.grokLoginCooldown = 0
	p.grokLoginMu.Unlock()
	release := make(chan struct{})
	p.grokLoginFn = func(_ context.Context, card GrokCardAccount, _ GrokLoginOptions) (string, error) {
		select {
		case <-release:
			return "sso=" + card.Email + "; sso-rw=rw", nil
		default:
			<-release
			return "sso=" + card.Email + "; sso-rw=rw", nil
		}
	}

	task, err := p.StartKamiLoginBatch([]string{"grok-first", "grok-second"}, true)
	if err != nil {
		t.Fatalf("start login failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if snapshot, ok := p.KamiLoginTaskSnapshot(task.ID); ok && snapshot.CurrentAccountID == "grok-first" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snapshot, _ := p.KamiLoginTaskSnapshot(task.ID); snapshot.CurrentAccountID != "grok-first" {
		t.Fatalf("first account did not start: %+v", snapshot)
	}

	cancelledTask, count, err := p.CancelKamiLoginBatch(task.ID, []string{"grok-second"})
	if err != nil || count != 1 || cancelledTask == nil || cancelledTask.Cancelled != 1 {
		t.Fatalf("unexpected cancellation: task=%+v count=%d err=%v", cancelledTask, count, err)
	}
	close(release)

	completed := waitForGrokLoginTask(t, p, 2)
	if completed.Success != 1 || completed.Cancelled != 1 || completed.Failed != 0 {
		t.Fatalf("unexpected completed task: %+v", completed)
	}
	if !p.DismissKamiLoginTask(task.ID) {
		t.Fatalf("expected task to be dismissible")
	}
}

func TestGrokImportAutoDetectsMixedCredentialFormats(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.grokLoginMu.Lock()
	p.grokLoginCooldown = 0
	p.grokLoginMu.Unlock()
	logins := make(chan string, 2)
	p.grokLoginFn = func(_ context.Context, card GrokCardAccount, options GrokLoginOptions) (string, error) {
		if options.Headless {
			t.Errorf("expected headed login by default")
		}
		logins <- card.Email
		return "sso=" + card.Email + "; sso-rw=rw", nil
	}

	result, err := p.ImportCredentials(ImportRequest{
		CredentialType: "auto",
		RawText: strings.Join([]string{
			"pipe@example.com|password123|JBSWY3DPEHPK3PXP",
			"dash@example.com----password123----JBSWY3DPEHPK3PXP",
			"legacy@example.com----sso=legacy; sso-rw=legacy-rw",
			"sso=pure; sso-rw=pure-rw",
			"not-a-grok-credential",
		}, "\n"),
		Persist:   false,
		AutoLogin: true,
	})
	if err != nil {
		t.Fatalf("auto import failed: %v", err)
	}
	if result.Added != 4 || result.Failed != 1 || result.Skipped != 0 {
		t.Fatalf("unexpected import result: %+v", result)
	}
	if len(result.Messages) != 3 {
		t.Fatalf("expected import, detection, and login messages: %+v", result.Messages)
	}
	if result.LoginTask == nil || result.LoginTask.Total != 2 {
		t.Fatalf("expected import response to carry the exact two-card login task: %+v", result.LoginTask)
	}

	task := waitForGrokLoginTask(t, p, 2)
	if task.Total != 2 || task.Success != 2 || task.Failed != 0 {
		t.Fatalf("expected only two card accounts to login: %+v", task)
	}
	close(logins)
	loggedIn := make(map[string]bool, 2)
	for email := range logins {
		loggedIn[email] = true
	}
	if !loggedIn["pipe@example.com"] || !loggedIn["dash@example.com"] {
		t.Fatalf("unexpected card logins: %+v", loggedIn)
	}

	stats := p.Stats()
	if stats.Total != 4 || stats.Pending != 0 || stats.Active != 4 {
		t.Fatalf("unexpected mixed-format pool stats: %+v", stats)
	}
}

func TestGrokImportUsesLLMFallbackForUnrecognizedLine(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.grokCredentialLLMFn = func(_ context.Context, lines []string) ([]grokCredentialLLMResult, error) {
		if len(lines) != 1 || !strings.Contains(lines[0], "llm@example.com") {
			t.Fatalf("unexpected fallback input: %d line(s)", len(lines))
		}
		return []grokCredentialLLMResult{{
			Index: 0,
			Kind:  "kami",
			Value: "llm@example.com|password123|JBSWY3DPEHPK3PXP",
		}}, nil
	}

	result, err := p.ImportCredentials(ImportRequest{
		CredentialType: "auto",
		RawText:        "邮箱: llm@example.com  密码: password123  2FA: JBSWY3DPEHPK3PXP",
		Persist:        false,
	})
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if result.Added != 1 || result.Failed != 0 {
		t.Fatalf("unexpected import result: %+v", result)
	}
	if len(result.Messages) != 2 || !strings.Contains(result.Messages[1], "LLM 兜底：卡密 1 条") {
		t.Fatalf("unexpected messages: %+v", result.Messages)
	}
	if p.Stats().Pending != 1 || p.Stats().Active != 0 {
		t.Fatalf("normalized card was not imported as pending: %+v", p.Stats())
	}
}

func TestGrokImportLegacyJWTAsPendingCredential(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.grokLoginFn = func(context.Context, GrokCardAccount, GrokLoginOptions) (string, error) {
		t.Fatal("legacy JWT should be mapped to active SSO cookie and not start an automatic login")
		return "", nil
	}

	result, err := p.ImportCredentials(ImportRequest{
		CredentialType: "auto",
		RawText: "legacy@example.com|password123|" +
			"eyJhbGciOiJIUzI1NiJ9.eyJzZXNzaW9uX2lkIjoiMTIzNDU2Nzg5MCJ9.c2lnbmF0dXJl",
		Persist:   false,
		AutoLogin: true,
	})
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if result.Added != 1 || result.Failed != 0 || result.LoginTask != nil {
		t.Fatalf("unexpected import result: %+v", result)
	}
	if stats := p.Stats(); stats.Total != 1 || stats.Active != 1 {
		t.Fatalf("legacy JWT was not imported as active: %+v", stats)
	}
	list := p.ListAccounts("", "", "")
	if len(list) != 1 || !strings.HasPrefix(list[0].TokenPreview, "sso=eyJ") || !list[0].HasKamiCredentials {
		t.Fatalf("unexpected legacy JWT snapshot: %+v", list)
	}
}

func TestGrokLegacyJWTPersistsAcrossReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "grok-accounts.txt")
	p := NewGrokProvider(nil, "https://grok.com", path, accounts.PoolPolicy{})
	p.AddAccounts([]string{
		"persist@example.com|password123|" +
			"eyJhbGciOiJIUzI1NiJ9.eyJzZXNzaW9uX2lkIjoiMTIzNDU2Nzg5MCJ9.c2lnbmF0dXJl",
	}, false)
	p.persistToDisk()

	reloaded := NewGrokProvider(nil, "https://grok.com", path, accounts.PoolPolicy{})
	if stats := reloaded.Stats(); stats.Total != 1 || stats.Active != 1 {
		t.Fatalf("unexpected reload stats: %+v", stats)
	}
	reloaded.mu.RLock()
	account := reloaded.findGrokAccountLocked("grok-persist")
	reloaded.mu.RUnlock()
	if account == nil || !strings.HasPrefix(account.LegacyToken, "eyJ") || account.Cookie == "" {
		t.Fatalf("legacy JWT was not preserved on reload: %+v", account)
	}
}

func TestGrokImportRejectsHallucinatedLLMCredential(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.grokCredentialLLMFn = func(_ context.Context, _ []string) ([]grokCredentialLLMResult, error) {
		return []grokCredentialLLMResult{{
			Index: 0,
			Kind:  "kami",
			Value: "other@example.com|password123|JBSWY3DPEHPK3PXP",
		}}, nil
	}

	result, err := p.ImportCredentials(ImportRequest{
		CredentialType: "auto",
		RawText:        "邮箱: llm@example.com  密码: password123  2FA: JBSWY3DPEHPK3PXP",
		Persist:        false,
	})
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if result.Added != 0 || result.Failed != 1 || p.Stats().Total != 0 {
		t.Fatalf("hallucinated credential was imported: %+v stats=%+v", result, p.Stats())
	}
	for _, message := range result.Messages {
		if strings.Contains(message, "password123") || strings.Contains(message, "JBSWY3DPEHPK3PXP") {
			t.Fatalf("message leaked credential: %s", message)
		}
	}
}

func TestGrokImportLLMFallbackPreservesDeterministicLines(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.grokCredentialLLMFn = func(_ context.Context, lines []string) ([]grokCredentialLLMResult, error) {
		if len(lines) != 1 || !strings.Contains(lines[0], "llm@example.com") {
			t.Fatalf("unexpected fallback input: %d line(s)", len(lines))
		}
		return []grokCredentialLLMResult{{
			Index: 0,
			Kind:  "cookie",
			Value: "llm@example.com----sso=from-llm; sso-rw=from-llm-rw",
		}}, nil
	}

	result, err := p.ImportCredentials(ImportRequest{
		CredentialType: "auto",
		RawText: strings.Join([]string{
			"deterministic@example.com----sso=fixed; sso-rw=fixed-rw",
			"邮箱: llm@example.com SSO: sso=from-llm; sso-rw=from-llm-rw",
		}, "\n"),
		Persist: false,
	})
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if result.Added != 2 || result.Failed != 0 {
		t.Fatalf("unexpected import result: %+v", result)
	}
	if p.Stats().Active != 2 || p.Stats().Total != 2 {
		t.Fatalf("unexpected pool stats: %+v", p.Stats())
	}
}

func TestDecodeGrokCredentialLLMJSONStripsReasoning(t *testing.T) {
	var parsed struct {
		Results []grokCredentialLLMResult `json:"results"`
	}
	output := "<think>normalize only</think>\n{\"results\":[{\"index\":0,\"kind\":\"unknown\"}]}"
	if err := decodeGrokCredentialLLMJSON(output, &parsed); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if len(parsed.Results) != 1 || parsed.Results[0].Kind != "unknown" {
		t.Fatalf("unexpected parsed result: %+v", parsed.Results)
	}
}

func TestGrokChatCompletionMultiAccountFailover(t *testing.T) {
	var seenCookies []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/app-chat/conversations/new" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		cookie := r.Header.Get("Cookie")
		seenCookies = append(seenCookies, cookie)
		switch {
		case strings.Contains(cookie, "tok-401"):
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":16,"message":"Invalid credentials"}}`))
		case strings.Contains(cookie, "tok-429"):
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":8,"message":"Rate limited"}}`))
		case strings.Contains(cookie, "tok-500"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"Upstream temporary error"}}`))
		case strings.Contains(cookie, "tok-ok"):
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"result\":{\"response\":{\"token\":\"Hello\"}}}\n\n"))
			_, _ = w.Write([]byte("data: {\"result\":{\"response\":{\"token\":\" Grok\"}}}\n\n"))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer ts.Close()

	p := NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	added := p.AddAccounts([]string{
		"a1@example.com----sso=tok-401; sso-rw=tok-401",
		"a2@example.com----sso=tok-429; sso-rw=tok-429",
		"a3@example.com----sso=tok-500; sso-rw=tok-500",
		"a4@example.com----sso=tok-ok; sso-rw=tok-ok",
	}, false)
	if added != 4 {
		t.Fatalf("expected 4 accounts added, got %d", added)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, closeFn, err := p.ChatCompletion(ctx, officialtypes.APIRequest{
		Model: "grok-3",
		Messages: []officialtypes.APIMessage{
			{Role: "user", Content: officialtypes.MessageContent{TextValue: "hi"}},
		},
	})
	if err != nil {
		t.Fatalf("expected ChatCompletion failover to succeed, got err: %v", err)
	}
	defer closeFn()

	var sb strings.Builder
	for tok := range ch {
		sb.WriteString(tok)
	}
	if sb.String() != "Hello Grok" {
		t.Fatalf("expected 'Hello Grok', got %q", sb.String())
	}
	if len(seenCookies) != 4 {
		t.Fatalf("expected 4 account attempts, got %d (%v)", len(seenCookies), seenCookies)
	}

	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.findGrokAccountLocked("grok-a1").Status != accounts.StatusExpired {
		t.Fatalf("expected a1 StatusExpired, got %s", p.findGrokAccountLocked("grok-a1").Status)
	}
	a2 := p.findGrokAccountLocked("grok-a2")
	if a2.Status != accounts.StatusRateLimited || !a2.IsInCooldown(time.Now()) {
		t.Fatalf("expected a2 StatusRateLimited in cooldown, got status=%s cooldown=%v", a2.Status, a2.CooldownUntil)
	}
	a3 := p.findGrokAccountLocked("grok-a3")
	if a3.Status != accounts.StatusActive || a3.FailedCalls != 1 {
		t.Fatalf("expected a3 to remain active with FailedCalls=1, got status=%s failed=%d", a3.Status, a3.FailedCalls)
	}
	a4 := p.findGrokAccountLocked("grok-a4")
	if a4.Status != accounts.StatusActive || a4.LastError != "" {
		t.Fatalf("expected a4 active with empty LastError, got status=%s err=%q", a4.Status, a4.LastError)
	}
}

func TestGrokChatCompletionModelSpecificVsAccountRateLimit429(t *testing.T) {
	var upstreamModels []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/app-chat/conversations/new" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var payload struct {
			ModelName string `json:"modelName"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		upstreamModels = append(upstreamModels, payload.ModelName)
		cookie := r.Header.Get("Cookie")

		if strings.Contains(cookie, "tok-free") {
			switch payload.ModelName {
			case "grok-420":
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"code":8,"message":"You have reached your limit for grok-420. Upgrade to SuperGrok or try grok-3."}}`))
				return
			case "grok-4-1-thinking-1129":
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"code":8,"message":"Free tier quota exceeded for thinking mode"}}`))
				return
			case "grok-3":
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("data: {\"result\":{\"response\":{\"token\":\"grok-3 ok\"}}}\n\n"))
				return
			}
		}

		if strings.Contains(cookie, "tok-global429") {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":8,"message":"Rate limited"}}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer ts.Close()

	// 1. Model-specific 429 on grok-420 and grok-4-1-thinking-1129 must NOT cool down the account for grok-3.
	p := NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"free1@example.com----sso=tok-free; sso-rw=tok-free"}, false)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, _, err := p.ChatCompletion(ctx, officialtypes.APIRequest{
		Model:    "grok-420",
		Messages: []officialtypes.APIMessage{{Role: "user", Content: officialtypes.MessageContent{TextValue: "hi"}}},
	}); err == nil {
		t.Fatalf("expected error on grok-420 429")
	}

	if actual, reason := p.ChatModelState("grok-420"); actual != "grok-420" || reason != "model_cooldown" {
		t.Fatalf("目录未反映型号冷却: %s %s", actual, reason)
	}
	if actual, reason := p.ChatModelState("grok"); actual != "grok-3" || reason != "" {
		t.Fatalf("别名被其他型号冷却污染: %s %s", actual, reason)
	}

	p.mu.RLock()
	acct := p.accounts[0]
	statusAfter420 := acct.Status
	globalCooldownAfter420 := acct.IsInCooldown(time.Now())
	modelCooldown420 := acct.IsModelInCooldown("grok-420", time.Now())
	modelCooldownGrok3 := acct.IsModelInCooldown("grok-3", time.Now())
	p.mu.RUnlock()

	if statusAfter420 != accounts.StatusActive || globalCooldownAfter420 {
		t.Fatalf("model-specific 429 must not cool down whole account: status=%s globalCooldown=%v", statusAfter420, globalCooldownAfter420)
	}
	if !modelCooldown420 || modelCooldownGrok3 {
		t.Fatalf("expected cooldown scoped to grok-420 only, got grok-420=%v grok-3=%v", modelCooldown420, modelCooldownGrok3)
	}

	if _, _, err := p.ChatCompletion(ctx, officialtypes.APIRequest{
		Model:    "grok-4-1-thinking-1129",
		Messages: []officialtypes.APIMessage{{Role: "user", Content: officialtypes.MessageContent{TextValue: "think"}}},
	}); err == nil {
		t.Fatalf("expected error on grok-4-1-thinking-1129 429")
	}

	// grok-420 retry should be skipped in-memory without hitting upstream again
	beforeSkipCount := len(upstreamModels)
	if _, _, err := p.ChatCompletion(ctx, officialtypes.APIRequest{
		Model:    "grok-420",
		Messages: []officialtypes.APIMessage{{Role: "user", Content: officialtypes.MessageContent{TextValue: "retry"}}},
	}); !errors.Is(err, ErrNoGrokAccountAvailable) {
		t.Fatalf("expected ErrNoGrokAccountAvailable while grok-420 is in model cooldown, got %v", err)
	}
	if len(upstreamModels) != beforeSkipCount {
		t.Fatalf("expected cooled-down model request not to hit upstream")
	}

	// grok-3 must still work on the exact same account!
	ch, closeFn, err := p.ChatCompletion(ctx, officialtypes.APIRequest{
		Model:    "grok-3",
		Messages: []officialtypes.APIMessage{{Role: "user", Content: officialtypes.MessageContent{TextValue: "hello"}}},
	})
	if err != nil {
		t.Fatalf("expected grok-3 to work despite grok-420 cooldown, got %v", err)
	}
	defer closeFn()
	var out strings.Builder
	for tok := range ch {
		out.WriteString(tok)
	}
	if out.String() != "grok-3 ok" {
		t.Fatalf("expected 'grok-3 ok', got %q", out.String())
	}

	// 2. True account-level 429 must still mark StatusRateLimited + global CooldownUntil
	p2 := NewGrokProvider(nil, ts.URL, "", accounts.PoolPolicy{})
	p2.AddAccounts([]string{"global@example.com----sso=tok-global429; sso-rw=tok-global429"}, false)
	if _, _, err := p2.ChatCompletion(ctx, officialtypes.APIRequest{
		Model:    "grok-3",
		Messages: []officialtypes.APIMessage{{Role: "user", Content: officialtypes.MessageContent{TextValue: "hi"}}},
	}); err == nil {
		t.Fatalf("expected error on global 429")
	}
	p2.mu.RLock()
	acct2 := p2.accounts[0]
	p2.mu.RUnlock()
	if acct2.Status != accounts.StatusRateLimited || !acct2.IsInCooldown(time.Now()) {
		t.Fatalf("expected global 429 to set StatusRateLimited + cooldown, got status=%s cooldown=%v", acct2.Status, acct2.CooldownUntil)
	}
}

func TestGrokOwnsModelAndResolveUpstreamModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"models": [
				{"modelId": "grok-3", "modelMode": "MODEL_MODE_FAST"},
				{"modelId": "imagine-agent-mode"},
				{"modelId": "imagine-video-prompt-enhance"},
				{"modelId": "build"},
				{"modelId": "custom-xai-canvas"}
			],
			"defaultFreeModel": "grok-3"
		}`)
	}))
	defer server.Close()

	p := NewGrokProvider(nil, server.URL, "", accounts.PoolPolicy{})
	for _, known := range []string{"grok-3", "grok-420", "imagine-agent-mode", "imagine-agent-mode-v2", "imagine-video-prompt-enhance", "build", "aurora"} {
		if !p.OwnsModel(known) {
			t.Fatalf("expected OwnsModel(%q) == true before RefreshModels", known)
		}
	}
	for _, nonGrok := range []string{"", "auto", "gpt-4o", "gpt-image-1", "gemini-2.5-pro"} {
		if p.OwnsModel(nonGrok) {
			t.Fatalf("expected OwnsModel(%q) == false", nonGrok)
		}
	}

	// Without explicit modelMode, imagine-agent-mode* resolves to executable grok-3 + MODEL_MODE_FAST
	mImg, modeImg := p.resolveUpstreamModel(context.Background(), "imagine-agent-mode", true)
	if mImg != "grok-3" || modeImg != "MODEL_MODE_FAST" {
		t.Fatalf("expected imagine-agent-mode (image) -> (grok-3, MODEL_MODE_FAST), got (%q, %q)", mImg, modeImg)
	}
	mChat, modeChat := p.resolveUpstreamModel(context.Background(), "imagine-agent-mode-beta", false)
	if mChat != "grok-3" || modeChat != "MODEL_MODE_FAST" {
		t.Fatalf("expected imagine-agent-mode-beta (chat) -> (grok-3, MODEL_MODE_FAST), got (%q, %q)", mChat, modeChat)
	}

	if _, err := p.RefreshModels(context.Background()); err != nil {
		t.Fatalf("RefreshModels failed: %v", err)
	}
	if !p.OwnsModel("custom-xai-canvas") {
		t.Fatalf("expected OwnsModel to recognize refreshed catalog model custom-xai-canvas")
	}
	mBuild, modeBuild := p.resolveUpstreamModel(context.Background(), "build", false)
	if mBuild != "build" || modeBuild != "MODEL_MODE_FAST" {
		t.Fatalf("expected build -> (build, MODEL_MODE_FAST), got (%q, %q)", mBuild, modeBuild)
	}
}

func TestGrokBulkUpdateAccountProxyPersistsAndRebinds(t *testing.T) {
	prevDB := db.GetDB()
	database, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.SetDB(prevDB)

	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.AddAccounts([]string{
		"g1@example.com----sso=tok_g1; sso-rw=rw_g1",
		"g2@example.com----sso=tok_g2; sso-rw=rw_g2",
	}, false)
	p.SetGrokCredentialPatternDB(database)
	p.persistToDB()

	list := p.ListAccounts("", "", "")
	if len(list) != 2 {
		t.Fatalf("expected 2 grok accounts, got %d", len(list))
	}

	// 1. BulkUpdateAccountProxy 更新代理并持久化到 DB
	updated, err := p.BulkUpdateAccountProxy([]string{list[0].ID}, "http://127.0.0.1:20001")
	if err != nil || updated != 1 {
		t.Fatalf("BulkUpdateAccountProxy failed: updated=%d err=%v", updated, err)
	}

	// 从 DB 重新加载一个新实例，验证代理绑定不丢失
	pReloaded := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	pReloaded.loadFromDB()
	counts := pReloaded.BoundProxyCounts()
	if counts["http://127.0.0.1:20001"] != 1 {
		t.Fatalf("expected reloaded grok account proxy persisted, got counts=%+v", counts)
	}

	// 2. RebindProxyURL 原地迁移并持久化
	rebound, err := pReloaded.RebindProxyURL("http://127.0.0.1:20001", "http://127.0.0.1:20002")
	if err != nil || rebound != 1 {
		t.Fatalf("RebindProxyURL failed: rebound=%d err=%v", rebound, err)
	}
	pReloaded2 := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	pReloaded2.loadFromDB()
	briefs := pReloaded2.BoundAccountsByProxy("http://127.0.0.1:20002")
	if len(briefs) != 1 || briefs[0].Provider != "grok" {
		t.Fatalf("expected grok bound account migrated and persisted, got %+v", briefs)
	}
}
