package accounts

import (
	"testing"
	"time"
)

func TestTieredCooldownAndCapabilityAcquire(t *testing.T) {
	p := NewPool(nil)
	a1 := CreateAccount("tok-1", TypeFree, DefaultProfiles)
	a1.ID = "acc-1"
	a1.Status = StatusActive
	a2 := CreateAccount("tok-2", TypeFree, DefaultProfiles)
	a2.ID = "acc-2"
	a2.Status = StatusActive
	p.AddAccount(a1)
	p.AddAccount(a2)

	// Case 1: Image-only cooldown on a1 leaves chat available on a1, skips a1 for images.
	p.ReportRateLimit(a1, true, 5*time.Minute, "image limit")
	if a1.Status != StatusActive {
		t.Fatalf("image cooldown should keep account active for chat, got %v", a1.Status)
	}
	if !a1.IsImageInCooldown(time.Now()) {
		t.Fatalf("expected a1 to be in image cooldown")
	}

	// Acquire image capability: should skip a1 and always pick a2 (excluding a2 -> ErrNoAvailable).
	imgAcct, err := p.AcquireForCapability(TypeFree, CapImageGenerate.Name, nil)
	if err != nil || imgAcct.ID != "acc-2" {
		t.Fatalf("expected acc-2 for image generate, got acct=%v err=%v", imgAcct, err)
	}
	if _, err := p.AcquireForCapability(TypeFree, CapImageEdit.Name, map[string]bool{"acc-2": true}); err != ErrNoAvailable {
		t.Fatalf("expected ErrNoAvailable when acc-2 excluded and acc-1 in image cooldown, got %v", err)
	}

	// Text chat capability should still be able to acquire a1 when a2 is excluded.
	chatAcct, err := p.AcquireForCapability(TypeFree, CapChat.Name, map[string]bool{"acc-2": true})
	if err != nil || chatAcct.ID != "acc-1" {
		t.Fatalf("expected acc-1 still usable for text chat, got acct=%v err=%v", chatAcct, err)
	}

	// Case 2: Full rate limit on a2 sets StatusRateLimited and skips for both chat and image.
	p.ReportRateLimit(a2, false, 5*time.Minute, "429 too many requests")
	if a2.Status != StatusRateLimited {
		t.Fatalf("expected StatusRateLimited, got %v", a2.Status)
	}
	if stats := p.Stats(); stats.RateLimited != 1 || stats.ImageLimited != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	// Case 3: RecoverCooldowns restores expired full cooldown and clears expired image cooldown.
	a1.ImageCooldownUntil = time.Now().Add(-1 * time.Second)
	a2.CooldownUntil = time.Now().Add(-1 * time.Second)
	if n := p.RecoverCooldowns(); n != 1 {
		t.Fatalf("expected 1 full cooldown recovery, got %d", n)
	}
	if a2.Status != StatusActive || !a1.ImageCooldownUntil.IsZero() {
		t.Fatalf("expected recovered status and cleared image cooldown, a2=%v img=%v", a2.Status, a1.ImageCooldownUntil)
	}
}

func TestNeedsProactiveRenewAndProxyReconcile(t *testing.T) {
	p := NewPool(nil)
	soon := CreateAccount("tok-soon", TypeFree, DefaultProfiles)
	soon.ID = "kami-soon"
	soon.Status = StatusActive
	soon.Email = "soon@example.com"
	soon.Password = "pass"
	soon.TOTPSecret = "SECRET"
	soon.ExpiresAt = time.Now().Add(6 * time.Hour)
	soon.Proxy = "http://bad-proxy:8080"

	fresh := CreateAccount("tok-fresh", TypeFree, DefaultProfiles)
	fresh.ID = "kami-fresh"
	fresh.Status = StatusActive
	fresh.Email = "fresh@example.com"
	fresh.Password = "pass"
	fresh.TOTPSecret = "SECRET"
	fresh.ExpiresAt = time.Now().Add(72 * time.Hour)
	fresh.Proxy = "http://good-proxy:8080"

	oauth := CreateAccount("tok-oauth", TypeFree, DefaultProfiles)
	oauth.ID = "oauth-1"
	oauth.Status = StatusExpired
	oauth.Password = "pass"
	oauth.TOTPSecret = "SECRET"
	oauth.RefreshToken = "rt-123"

	p.AddAccount(soon)
	p.AddAccount(fresh)
	p.AddAccount(oauth)

	due := p.NeedsProactiveRenew(24 * time.Hour)
	if len(due) != 1 || due[0].ID != "kami-soon" {
		t.Fatalf("expected only kami-soon due for proactive renew, got %+v", due)
	}

	counts := p.BoundProxyCounts()
	if counts["http://bad-proxy:8080"] != 1 || counts["http://good-proxy:8080"] != 1 {
		t.Fatalf("unexpected bound proxy counts: %+v", counts)
	}

	migrated := p.ReconcileProxies(
		func(u string) bool { return u == "http://bad-proxy:8080" },
		func(exclude map[string]bool) string { return "http://good-proxy:8080" },
	)
	if migrated != 1 || soon.Proxy != "http://good-proxy:8080" {
		t.Fatalf("expected 1 migrated to good-proxy, got migrated=%d proxy=%q", migrated, soon.Proxy)
	}
}

func TestRebindAccountProxyKeepsOldBindingWhenClientRebuildFails(t *testing.T) {
	p := NewPool(nil)
	acct := CreateAccount("token", TypeFree, DefaultProfiles)
	acct.Proxy = "http://127.0.0.1:8080"

	if err := p.RebindAccountProxy(acct, "://invalid-proxy"); err == nil {
		t.Fatal("expected invalid proxy to fail client rebuild")
	}
	if acct.Proxy != "http://127.0.0.1:8080" {
		t.Fatalf("failed rebind changed the existing proxy: %q", acct.Proxy)
	}
}

func TestReconcileProxiesKeepsBindingWhenNoHealthyAlternativeExists(t *testing.T) {
	p := NewPool(nil)
	acct := CreateAccount("token", TypeFree, DefaultProfiles)
	acct.Proxy = "http://bad-proxy:8080"
	p.AddAccount(acct)

	migrated := p.ReconcileProxies(
		func(u string) bool { return u == acct.Proxy },
		func(exclude map[string]bool) string { return "" },
	)
	if migrated != 0 || acct.Proxy != "http://bad-proxy:8080" {
		t.Fatalf("expected existing proxy binding to be preserved without a healthy alternative, migrated=%d proxy=%q", migrated, acct.Proxy)
	}
}

func TestPoolSyncPersistentAccounts(t *testing.T) {
	p := NewPool(nil)

	a1 := CreateAccount("old-tok-1", TypeFree, DefaultProfiles)
	a1.ID = "acc-1"
	a1.Email = "one@example.com"
	a1.Proxy = "http://127.0.0.1:8001"
	a1.Status = StatusActive
	_ = a1.InitClient()
	origClient := a1.Client

	aBusy := CreateAccount("busy-tok", TypeFree, DefaultProfiles)
	aBusy.ID = "acc-busy"
	aBusy.Status = StatusActive
	aBusy.ActiveAction = "login"

	aDel := CreateAccount("del-tok", TypeFree, DefaultProfiles)
	aDel.ID = "acc-deleted"
	aDel.Status = StatusActive

	aTemp := CreateAccount("temp-tok", TypeFree, DefaultProfiles)
	aTemp.ID = "temp-1"
	aTemp.IsTemporary = true
	aTemp.Status = StatusActive

	p.AddAccount(a1)
	p.AddAccount(aBusy)
	p.AddAccount(aDel)
	p.AddAccount(aTemp)

	// 构造云端拉取到的最新持久化账号快照：
	// - acc-1 更新了 Token，Proxy 未变（应保持 *Account 指针与原 Client）
	// - acc-busy 进行中不应被覆写
	// - acc-deleted 被云端删除（应从池中移除）
	// - acc-new 为新增账号（应加入池）
	inc1 := CreateAccount("new-tok-1", TypeFree, DefaultProfiles)
	inc1.ID = "acc-1"
	inc1.Email = "one@example.com"
	inc1.Proxy = "http://127.0.0.1:8001"
	inc1.Status = StatusRateLimited
	inc1.LastError = "429"

	incBusy := CreateAccount("override-tok", TypeFree, DefaultProfiles)
	incBusy.ID = "acc-busy"
	incBusy.Status = StatusExpired

	incNew := CreateAccount("tok-new", TypePUID, DefaultProfiles)
	incNew.ID = "acc-new"
	incNew.Status = StatusActive

	added, updated, removed := p.SyncPersistentAccounts([]*Account{inc1, incBusy, incNew})
	if added != 1 || updated != 1 || removed != 1 {
		t.Fatalf("unexpected sync counts: added=%d updated=%d removed=%d", added, updated, removed)
	}

	got1 := p.GetByID("acc-1")
	if got1 != a1 || got1.Token != "new-tok-1" || got1.Status != StatusRateLimited || got1.Client != origClient {
		t.Fatalf("expected in-place update preserving pointer & client, got %+v", got1)
	}
	if p.GetByID("acc-busy").Token != "busy-tok" {
		t.Fatal("expected in-flight ActiveAction account not to be clobbered")
	}
	if p.GetByID("acc-deleted") != nil {
		t.Fatal("expected deleted persistent account to be removed")
	}
	if p.GetByID("temp-1") == nil {
		t.Fatal("expected temporary account to be preserved")
	}
	if gotNew := p.GetByID("acc-new"); gotNew == nil || gotNew.Client == nil || gotNew.Type != TypePUID {
		t.Fatalf("expected new PUID account initialized in pool, got %+v", gotNew)
	}
}

func TestNewPoolAndSyncPersistentAccounts_DefensiveDedup(t *testing.T) {
	a1 := CreateAccount("", TypeFree, DefaultProfiles)
	a1.Email = "PoolDup@Example.com"
	a1.Password = "pass-1"
	a1.Status = StatusPending

	a2 := CreateAccount("tok-fresh", TypeFree, DefaultProfiles)
	a2.Email = "pooldup@example.com"
	a2.Status = StatusActive
	a2.ExpiresAt = time.Now().Add(8 * time.Hour)

	p := NewPool([]*Account{a1, a2})
	if got := p.Stats().Total; got != 1 {
		t.Fatalf("NewPool expected 1 deduplicated account, got %d", got)
	}
	cur := p.FindByEmail("pooldup@example.com")
	if cur == nil || cur.Password != "pass-1" || cur.Token != "tok-fresh" || cur.Status != StatusActive {
		t.Fatalf("NewPool merged account mismatch: %+v", cur)
	}

	// AddAccount 重复邮箱应合并而非新增第 2 条
	a3 := CreateAccount("", TypeFree, DefaultProfiles)
	a3.Email = "POOLDUP@example.com"
	a3.TOTPSecret = "TOTP-3"
	p.AddAccount(a3)
	if got := p.Stats().Total; got != 1 {
		t.Fatalf("AddAccount expected pool total to stay 1, got %d", got)
	}
	if cur.TOTPSecret != "TOTP-3" {
		t.Fatalf("expected TOTP merged into existing account, got %q", cur.TOTPSecret)
	}

	// SyncPersistentAccounts 传入含重复邮箱及新主键的快照，应去重且原位更新
	incDup1 := CreateAccount("tok-sync-old", TypeFree, DefaultProfiles)
	incDup1.ID = "migrated-det-id"
	incDup1.Email = "pooldup@example.com"
	incDup1.Status = StatusActive

	incDup2 := CreateAccount("tok-sync-new", TypeFree, DefaultProfiles)
	incDup2.ID = "migrated-det-id-2"
	incDup2.Email = "PoolDup@example.com"
	incDup2.Status = StatusBanned
	incDup2.LastError = "account_deactivated"

	_, updated, _ := p.SyncPersistentAccounts([]*Account{incDup1, incDup2})
	if updated == 0 || p.Stats().Total != 1 {
		t.Fatalf("SyncPersistentAccounts expected 1 updated account, total=%d updated=%d", p.Stats().Total, updated)
	}
	after := p.FindByEmail("pooldup@example.com")
	if after != cur || after.Status != StatusBanned || after.LastError != "account_deactivated" {
		t.Fatalf("expected in-place banned update preserving pointer, got %+v", after)
	}
}

func TestPoolRecordProviderModelsAtClearsWhenEmptyAndImageCapableCount(t *testing.T) {
	noauth := NewAccount("na-1", TypeNoAuth, "uuid-1")
	noauth.Status = StatusActive
	freeOK := NewAccount("free-ok", TypeFree, "tok-ok")
	freeOK.Status = StatusActive
	freeImgLimited := NewAccount("free-img-lim", TypeFree, "tok-lim")
	freeImgLimited.Status = StatusActive
	freeImgLimited.ImageCooldownUntil = time.Now().Add(10 * time.Minute)
	freeExpired := NewAccount("free-exp", TypeFree, "tok-exp")
	freeExpired.Status = StatusExpired

	p := NewPool([]*Account{noauth, freeOK, freeImgLimited, freeExpired})
	if got := p.ImageCapableCount(); got != 1 {
		t.Fatalf("expected ImageCapableCount=1, got %d", got)
	}

	now := time.Now()
	p.RecordProviderModelsAt("chatgpt", []string{"gpt-6"}, now)
	p.RecordProviderModelsAt("gemini", []string{"gemini-2.5-flash"}, now)
	if all, _ := p.CachedModels(); len(all) != 2 {
		t.Fatalf("expected 2 cached models, got %v", all)
	}

	// Clearing gemini must remove stale gemini models while keeping chatgpt intact.
	p.RecordProviderModelsAt("gemini", nil, time.Time{})
	if gemModels, _ := p.ProviderModels("gemini"); len(gemModels) != 0 {
		t.Fatalf("expected gemini provider cache cleared, got %v", gemModels)
	}
	if all, _ := p.CachedModels(); len(all) != 1 || all[0] != "gpt-6" {
		t.Fatalf("expected only gpt-6 remaining after clearing gemini, got %v", all)
	}
}
