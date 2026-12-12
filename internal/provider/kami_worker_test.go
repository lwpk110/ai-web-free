package provider

import (
	"sync/atomic"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
)

func TestKamiRenewWorkerSerialAndBackoff(t *testing.T) {
	pool := accounts.NewPool(nil)
	auditLog := audit.NewRingBuffer(50, "", 0)

	acct1 := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
	acct1.ID = "k-1"
	acct1.Email = "one@example.com"
	acct1.Password = "p1"
	acct1.TOTPSecret = "SECRET1"
	acct1.Status = accounts.StatusExpired

	acct2 := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
	acct2.ID = "k-2"
	acct2.Email = "two@example.com"
	acct2.Password = "p2"
	acct2.TOTPSecret = "SECRET2"
	acct2.Status = accounts.StatusExpired

	pool.AddAccount(acct1)
	pool.AddAccount(acct2)

	var persisted atomic.Int32
	var inFlight atomic.Int32
	var maxConcurrent atomic.Int32

	w := NewKamiRenewWorker(pool, "", true, func() error {
		persisted.Add(1)
		return nil
	}, auditLog)
	w.backoff = []time.Duration{50 * time.Millisecond, 200 * time.Millisecond, 500 * time.Millisecond}

	w.SetLoginExecutor(func(acct *accounts.Account, _ string, _ bool) KamiLoginOutcome {
		cur := inFlight.Add(1)
		if cur > maxConcurrent.Load() {
			maxConcurrent.Store(cur)
		}
		time.Sleep(15 * time.Millisecond)
		inFlight.Add(-1)

		if acct.ID == "k-1" {
			return KamiLoginOutcome{
				Email:            acct.Email,
				OK:               true,
				AccessToken:      "new-access-token-1",
				ChatGPTAccountID: "acct-123",
				ExpiresAt:        time.Now().Add(9 * 24 * time.Hour).Unix(),
			}
		}
		return KamiLoginOutcome{
			Email: acct.Email,
			OK:    false,
			Error: "2FA timeout",
		}
	})

	w.Start()
	defer w.Stop()

	// Duplicate enqueue on k-1 must be ignored.
	if !w.Enqueue(acct1, "test") {
		t.Fatalf("expected enqueue acct1 to succeed")
	}
	if w.Enqueue(acct1, "dup") {
		t.Fatalf("expected duplicate enqueue acct1 to be deduplicated")
	}
	if !w.Enqueue(acct2, "test") {
		t.Fatalf("expected enqueue acct2 to succeed")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := w.Stats()
		if !st.Running && st.QueueLength == 0 && st.TotalSucceeded+st.TotalFailed == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if maxConcurrent.Load() != 1 {
		t.Fatalf("expected strictly serial execution (max concurrency 1), got %d", maxConcurrent.Load())
	}
	if acct1.Status != accounts.StatusActive || acct1.Token != "new-access-token-1" || persisted.Load() != 1 {
		t.Fatalf("unexpected acct1 after renew: status=%v tok=%q persisted=%d", acct1.Status, acct1.Token, persisted.Load())
	}
	if acct2.RenewState != "cooldown" || acct2.RenewFailures != 1 || acct2.RenewCooldownUntil.IsZero() {
		t.Fatalf("expected acct2 in failure backoff cooldown, got state=%q failures=%d until=%v", acct2.RenewState, acct2.RenewFailures, acct2.RenewCooldownUntil)
	}
	// Backoff must block immediate re-enqueue while inside cooldown.
	if w.Enqueue(acct2, "too_soon") {
		t.Fatalf("expected enqueue during backoff cooldown to be rejected")
	}

	entries, _ := auditLog.Query("all", "", 10)
	if len(entries) != 2 {
		t.Fatalf("expected 2 audit events for renew success+failure, got %d", len(entries))
	}
}

func TestKamiRenewWorkerCancelQueuedAndPhaseSync(t *testing.T) {
	pool := accounts.NewPool(nil)
	acct1 := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
	acct1.ID = "kw-1"
	acct1.Email = "kw1@example.com"
	acct1.Password = "p1"
	acct1.TOTPSecret = "SECRET1"
	acct1.Status = accounts.StatusExpired

	acct2 := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
	acct2.ID = "kw-2"
	acct2.Email = "kw2@example.com"
	acct2.Password = "p2"
	acct2.TOTPSecret = "SECRET2"
	acct2.Status = accounts.StatusExpired

	pool.AddAccount(acct1)
	pool.AddAccount(acct2)

	started := make(chan struct{})
	release := make(chan struct{})
	w := NewKamiRenewWorker(pool, "", true, nil, nil)
	w.SetLoginExecutor(func(acct *accounts.Account, _ string, _ bool) KamiLoginOutcome {
		close(started)
		<-release
		return KamiLoginOutcome{Email: acct.Email, OK: true, AccessToken: "kw-tok-1"}
	})
	w.Start()
	defer w.Stop()

	if !w.Enqueue(acct1, "test") || !w.Enqueue(acct2, "test") {
		t.Fatalf("expected both accounts to enqueue")
	}
	<-started

	// kw-1 should expose running action state, kw-2 is queued and cancellable.
	st := w.Stats()
	if !st.Running || st.RunningAccountID != acct1.ID || st.QueueLength != 1 {
		t.Fatalf("unexpected worker stats while running: %+v", st)
	}
	if !w.CancelQueued(acct2.ID) {
		t.Fatalf("expected CancelQueued(kw-2) to return true")
	}
	if w.Stats().QueueLength != 0 {
		t.Fatalf("expected queue length 0 after cancel")
	}
	snap2 := pool.ListSnapshots("", "", "kw2@example.com")
	if len(snap2) != 1 || snap2[0].ActiveAction != "" || snap2[0].RenewState != "idle" {
		t.Fatalf("expected kw-2 state cleared on cancel, got %+v", snap2)
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !w.Stats().Running && w.Stats().TotalSucceeded == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if w.Stats().TotalSucceeded != 1 || acct1.LastActionSummary != "后台自动续期成功，Token 已更新" {
		t.Fatalf("expected acct1 completed renew action summary, stats=%+v sum=%q", w.Stats(), acct1.LastActionSummary)
	}
}

func TestKamiRenewWorkerCancelAllQueued(t *testing.T) {
	pool := accounts.NewPool(nil)
	makeAcct := func(id, email string) *accounts.Account {
		a := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
		a.ID = id
		a.Email = email
		a.Password = "p"
		a.TOTPSecret = "SECRET"
		a.Status = accounts.StatusExpired
		pool.AddAccount(a)
		return a
	}

	a1 := makeAcct("kw-all-1", "kwall1@example.com")
	a2 := makeAcct("kw-all-2", "kwall2@example.com")
	a3 := makeAcct("kw-all-3", "kwall3@example.com")

	started := make(chan struct{})
	release := make(chan struct{})
	w := NewKamiRenewWorker(pool, "", true, nil, nil)
	w.SetLoginExecutor(func(acct *accounts.Account, _ string, _ bool) KamiLoginOutcome {
		close(started)
		<-release
		return KamiLoginOutcome{Email: acct.Email, OK: true, AccessToken: "kw-tok-all"}
	})
	w.Start()
	defer w.Stop()

	if !w.Enqueue(a1, "test") || !w.Enqueue(a2, "test") || !w.Enqueue(a3, "test") {
		t.Fatalf("expected all 3 accounts to enqueue")
	}
	<-started

	if st := w.Stats(); st.QueueLength != 2 {
		t.Fatalf("expected queue length 2 while kw-all-1 running, got %+v", st)
	}
	if n := w.CancelAllQueued(); n != 2 {
		t.Fatalf("expected CancelAllQueued to cancel 2 accounts, got %d", n)
	}
	if st := w.Stats(); st.QueueLength != 0 {
		t.Fatalf("expected queue length 0 after CancelAllQueued, got %+v", st)
	}
	for _, email := range []string{"kwall2@example.com", "kwall3@example.com"} {
		snap := pool.ListSnapshots("", "", email)
		if len(snap) != 1 || snap[0].ActiveAction != "" || snap[0].RenewState != "idle" {
			t.Fatalf("expected %s state cleared after CancelAllQueued, got %+v", email, snap)
		}
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !w.Stats().Running && w.Stats().TotalSucceeded == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if w.Stats().TotalSucceeded != 1 {
		t.Fatalf("expected only running account to complete, got %+v", w.Stats())
	}
}

func TestKamiRenewWorkerAccountDeactivatedBanned(t *testing.T) {
	pool := accounts.NewPool(nil)
	auditLog := audit.NewRingBuffer(50, "", 0)

	acct := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
	acct.ID = "kw-deact-1"
	acct.Email = "dead@example.com"
	acct.Password = "p"
	acct.TOTPSecret = "SECRET"
	acct.Status = accounts.StatusExpired
	pool.AddAccount(acct)

	w := NewKamiRenewWorker(pool, "", true, nil, auditLog)
	w.SetLoginExecutor(func(a *accounts.Account, _ string, _ bool) KamiLoginOutcome {
		return KamiLoginOutcome{
			Email: a.Email,
			OK:    false,
			Error: "account_deactivated: 该账户已被删除或停用 (error_code: account_deactivated)",
		}
	})
	w.Start()
	defer w.Stop()

	if !w.Enqueue(acct, "expired_test") {
		t.Fatalf("expected initial enqueue to succeed")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := w.Stats()
		if !st.Running && st.QueueLength == 0 && st.TotalFailed == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if acct.Status != accounts.StatusBanned {
		t.Fatalf("expected account status to become StatusBanned, got %v", acct.Status)
	}
	if acct.RenewState != "" || !acct.RenewCooldownUntil.IsZero() {
		t.Fatalf("expected renew backoff state cleared for banned account, got state=%q until=%v", acct.RenewState, acct.RenewCooldownUntil)
	}

	// Banned account must NEVER be allowed into renew worker again
	if w.Enqueue(acct, "retry_banned") {
		t.Fatalf("expected banned account to be rejected from renew queue")
	}

	entries, _ := auditLog.Query("all", "", 10)
	foundBannedLog := false
	for _, entry := range entries {
		if entry.Note == "kami_renew_banned" {
			foundBannedLog = true
			break
		}
	}
	if !foundBannedLog {
		t.Fatalf("expected kami_renew_banned audit event recorded")
	}
}

func TestKamiRenewWorkerRejectsEnqueueWhenNotStartedOrStopped(t *testing.T) {
	pool := accounts.NewPool(nil)
	acct := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
	acct.ID = "kw-unstarted-1"
	acct.Email = "unstarted@example.com"
	acct.Password = "p"
	acct.TOTPSecret = "SECRET"
	acct.Status = accounts.StatusExpired
	pool.AddAccount(acct)

	w := NewKamiRenewWorker(pool, "", true, nil, nil)
	w.SetLoginExecutor(func(a *accounts.Account, _ string, _ bool) KamiLoginOutcome {
		return KamiLoginOutcome{Email: a.Email, OK: true, AccessToken: "tok-ok"}
	})

	// 1. Worker 未启动时，严禁入队并严禁将账号标记为 queued
	if w.IsStarted() {
		t.Fatalf("expected worker IsStarted=false before Start()")
	}
	if w.Enqueue(acct, "unstarted_test") {
		t.Fatalf("expected Enqueue to return false when worker is not started")
	}
	if n := w.EnqueueDue(24 * time.Hour); n != 0 {
		t.Fatalf("expected EnqueueDue=0 when worker is not started, got %d", n)
	}
	if st := w.Stats(); st.QueueLength != 0 || st.Running {
		t.Fatalf("expected empty worker stats before Start(), got %+v", st)
	}
	snap := pool.ListSnapshots("", "", "unstarted@example.com")
	if len(snap) != 1 || snap[0].RenewState != "" || snap[0].ActiveAction != "" {
		t.Fatalf("expected account untouched when worker not started, got %+v", snap)
	}

	// 2. 启动后允许入队并正常消费
	w.Start()
	if !w.IsStarted() {
		t.Fatalf("expected worker IsStarted=true after Start()")
	}
	if !w.Enqueue(acct, "started_test") {
		t.Fatalf("expected Enqueue to succeed after Start()")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := w.Stats()
		if !st.Running && st.QueueLength == 0 && st.TotalSucceeded == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if w.Stats().TotalSucceeded != 1 {
		t.Fatalf("expected worker to consume enqueued account, stats=%+v", w.Stats())
	}

	// 3. Stop 后再次拒绝入队
	w.Stop()
	if w.IsStarted() {
		t.Fatalf("expected worker IsStarted=false after Stop()")
	}
	acct.Status = accounts.StatusExpired
	acct.Token = ""
	if w.Enqueue(acct, "after_stop") {
		t.Fatalf("expected Enqueue to return false after Stop()")
	}
	if n := w.EnqueueDue(24 * time.Hour); n != 0 {
		t.Fatalf("expected EnqueueDue=0 after Stop(), got %d", n)
	}
}

func TestKamiRenewWorkerRestartableSetHeadlessAndStopClearsQueue(t *testing.T) {
	pool := accounts.NewPool(nil)
	makeAcct := func(id, email string) *accounts.Account {
		a := accounts.CreateAccount("", accounts.TypeFree, accounts.DefaultProfiles)
		a.ID = id
		a.Email = email
		a.Password = "p"
		a.TOTPSecret = "SECRET"
		a.Status = accounts.StatusExpired
		pool.AddAccount(a)
		return a
	}

	a1 := makeAcct("kw-re-1", "re1@example.com")
	a2 := makeAcct("kw-re-2", "re2@example.com")

	var muHeadless []bool
	var proxiesSeen []string
	started1 := make(chan struct{}, 4)
	release1 := make(chan struct{})

	w := NewKamiRenewWorker(pool, "http://127.0.0.1:8001", true, nil, nil)
	w.SetLoginExecutor(func(acct *accounts.Account, defaultProxy string, headless bool) KamiLoginOutcome {
		muHeadless = append(muHeadless, headless)
		proxiesSeen = append(proxiesSeen, defaultProxy)
		if acct.ID == "kw-re-1" {
			select {
			case started1 <- struct{}{}:
			default:
			}
			<-release1
		}
		return KamiLoginOutcome{
			Email:       acct.Email,
			OK:          true,
			AccessToken: "tok-" + acct.ID,
			ExpiresAt:   time.Now().Add(48 * time.Hour).Unix(),
		}
	})

	// 未启动时 Stop 幂等无 panic
	w.Stop()
	w.Start()
	w.Start() // 重复 Start 幂等

	if !w.Enqueue(a1, "cycle1") || !w.Enqueue(a2, "cycle1") {
		t.Fatalf("expected both accounts to enqueue in cycle 1")
	}
	<-started1

	// Stop 时：kw-re-1 等待完成，仍在队列中的 kw-re-2 必须被清理出瞬态排队状态
	go func() {
		time.Sleep(20 * time.Millisecond)
		close(release1)
	}()
	w.Stop()
	w.Stop() // 重复 Stop 幂等无 panic

	if w.IsStarted() {
		t.Fatalf("expected IsStarted=false after Stop()")
	}
	snap2 := pool.ListSnapshots("", "", "re2@example.com")
	if len(snap2) != 1 || snap2[0].ActiveAction != "" || snap2[0].RenewState != "idle" {
		t.Fatalf("expected queued account kw-re-2 cleared on Stop(), got %+v", snap2)
	}

	// 热修改 headless=false 与默认代理后二次 Start
	w.SetHeadless(false)
	w.SetDefaultProxy("http://127.0.0.1:9002")
	if w.Headless() {
		t.Fatalf("expected Headless()=false after SetHeadless(false)")
	}
	w.Start()
	defer w.Stop()

	if !w.IsStarted() {
		t.Fatalf("expected IsStarted=true after second Start()")
	}
	a2.Status = accounts.StatusExpired
	a2.Token = ""
	if !w.Enqueue(a2, "cycle2") {
		t.Fatalf("expected Enqueue to succeed after second Start()")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := w.Stats()
		if !st.Running && st.QueueLength == 0 && st.TotalSucceeded == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if w.Stats().TotalSucceeded != 2 {
		t.Fatalf("expected 2 succeeded renewals across restart cycles, got %+v", w.Stats())
	}
	if len(muHeadless) != 2 || !muHeadless[0] || muHeadless[1] {
		t.Fatalf("expected headless sequence [true, false], got %+v", muHeadless)
	}
	if len(proxiesSeen) != 2 || proxiesSeen[0] != "http://127.0.0.1:8001" || proxiesSeen[1] != "http://127.0.0.1:9002" {
		t.Fatalf("unexpected proxies seen across SetDefaultProxy: %+v", proxiesSeen)
	}
}

