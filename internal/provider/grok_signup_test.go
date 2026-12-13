package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
)

// TestMain 把引导式注册的真实浏览器查找与启动替换成必定失败的桩：
// 任何忘记注入 GrokSignupHooks.RunSession 的用例都会得到明确错误，
// 而不是在本机弹出真实 Chrome 并访问 accounts.x.ai。
func TestMain(m *testing.M) {
	grokSignupFindBrowser = func() (string, error) {
		return "", errors.New("provider tests must not launch a real browser; inject GrokSignupHooks.RunSession")
	}
	grokSignupLaunchBrowser = func(string, []string) (func(), func(), error) {
		return nil, nil, errors.New("provider tests must not launch a real browser; inject GrokSignupHooks.RunSession")
	}
	os.Exit(m.Run())
}

func TestGrokSignupDefaultSessionIsNeutralizedInTests(t *testing.T) {
	// 默认会话（未注入任何依赖）在测试二进制里必须快速失败，且不会留下浏览器进程。
	_, browserClosed, err := runGrokSignupBrowser(context.Background(), GrokSignupSession{
		Email:      "demo@example.com",
		ProfileDir: filepath.Join(t.TempDir(), "profile"),
		SkipProxy:  true,
	}, grokSignupBrowserDeps{})
	if err == nil || !strings.Contains(err.Error(), "must not launch a real browser") || !browserClosed {
		t.Fatalf("default session should fail fast under tests, got closed=%v err=%v", browserClosed, err)
	}
}

func TestKamiPhaseLabelCoversGuidedSignupPhases(t *testing.T) {
	for phase, want := range map[string]string{
		SignupPhaseOpenSignup:         "打开官方注册页",
		SignupPhasePrefillEmail:       "已预填邮箱",
		SignupPhaseWaitHuman:          "等待本人完成注册",
		SignupPhaseExtractCredentials: "提取登录凭据",
		SignupPhaseVerifyPool:         "校验并入池",
		SignupPhaseCompleted:          "注册完成",
		SignupPhaseFailed:             "注册失败",
		SignupPhaseCancelled:          "已取消注册",
	} {
		if got := KamiPhaseLabel(phase); got != want {
			t.Errorf("KamiPhaseLabel(%q) = %q, want %q", phase, got, want)
		}
	}
	// 既有登录阶段标签不受影响。
	if KamiPhaseLabel("waiting_challenge") != "等待安全验证过盾" || KamiPhaseLabel("open_login") != "打开登录页" {
		t.Fatalf("existing login phase labels changed")
	}
}

func TestGrokSignupObservedPhaseMapping(t *testing.T) {
	for observed, want := range map[string]string{
		"":                      "",
		SignupPhasePrefillEmail: SignupPhasePrefillEmail,
		SignupPhaseWaitHuman:    SignupPhaseWaitHuman,
		"wait_session_token":    SignupPhaseExtractCredentials,
		// 观察循环在页面还没加载完时就会上报 waiting_challenge，不能据此宣称「等待本人完成」。
		"waiting_challenge": "",
		"enter_email":       "",
		"enter_password":    "",
		"enter_totp":        "",
	} {
		if got := mapGrokSignupObservedPhase(observed); got != want {
			t.Errorf("mapGrokSignupObservedPhase(%q) = %q, want %q", observed, got, want)
		}
	}
}

func TestGrokSignupPrefillMilestoneAdvancesToWaitingOnHuman(t *testing.T) {
	p, _ := newGrokSignupProbeServer(t, http.StatusOK)
	// 页面加载很快：填表器还没来得及上报 wait_human 就完成了预填。
	p.SetGrokSignupHooks(GrokSignupHooks{OpenGrace: time.Hour, RunSession: func(_ context.Context, session GrokSignupSession) (string, bool, error) {
		session.OnPhase("waiting_challenge")
		session.OnPhase(SignupPhasePrefillEmail)
		return "sso=quick_sso; sso-rw=quick_rw", true, nil
	}})
	task, err := p.StartSignup(SignupOptions{Email: "demo@example.com", Password: "Signup-Pass-123", UseProxy: boolPtr(false)})
	if err != nil {
		t.Fatalf("StartSignup failed: %v", err)
	}
	done := waitForGrokSignupSettled(t, p, task.ID)
	if got := strings.Join(signupPhaseKeys(done), ","); got != strings.Join([]string{
		SignupPhaseOpenSignup, SignupPhasePrefillEmail, SignupPhaseVerifyPool, SignupPhaseCompleted,
	}, ",") {
		t.Fatalf("unexpected phase timeline: %q", got)
	}
	if !done.EmailPrefilled || done.Status != SignupStatusCompleted {
		t.Fatalf("unexpected task: %+v", done)
	}
}

func TestGrokNativeChromeArgsForSignupStayHeaded(t *testing.T) {
	profileDir := filepath.Join(t.TempDir(), "grok-signup-profile")
	for _, goos := range []string{"windows", "darwin", "linux"} {
		args := buildGrokNativeChromeArgsForOS(profileDir, 46001, "http://127.0.0.1:7890", grokSignUpURL, goos)
		// 只允许有头、可见、不伪装：不能出现无头、屏外定位、自动化标志或指纹 / UA 伪装参数。
		for _, forbidden := range []string{
			"--headless", "--window-position", "--enable-automation", "--disable-blink-features",
			"--incognito", "--user-agent",
		} {
			if hasArgPrefix(args, forbidden) {
				t.Fatalf("%s signup args contain %q: %v", goos, forbidden, args)
			}
		}
		if args[len(args)-1] != grokSignUpURL {
			t.Fatalf("signup args must open the official sign-up page, got %v", args)
		}
		if !hasArgExact(args, "--user-data-dir="+profileDir) || !hasArgExact(args, "--new-window") {
			t.Fatalf("signup args must use the isolated profile in a visible new window: %v", args)
		}
	}
}

func TestGrokSignupProfileMatchesLaterReloginProfile(t *testing.T) {
	// 注册时使用的独立 profile 必须与该账号日后有头重登使用的 profile 一致：注册设备即登录设备。
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"demo@example.com|password123|JBSWY3DPEHPK3PXP"}, false)
	list := p.ListAccounts("", "", "")
	if len(list) != 1 {
		t.Fatalf("expected one account, got %d", len(list))
	}
	signupDir := resolveGrokSignupProfileDir("demo@example.com")
	reloginDir := resolveGrokLoginProfileDir(GrokLoginOptions{AccountID: list[0].ID}, GrokCardAccount{})
	if signupDir != reloginDir {
		t.Fatalf("signup profile %q != relogin profile %q", signupDir, reloginDir)
	}
}

func TestGrokSignupRejectsHeadlessAndInvalidInput(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	var sessions atomic.Int32
	p.SetGrokSignupHooks(GrokSignupHooks{RunSession: func(context.Context, GrokSignupSession) (string, bool, error) {
		sessions.Add(1)
		return "", true, nil
	}})

	if _, err := p.StartSignup(SignupOptions{Email: "demo@example.com", Password: "Signup-Pass-123", Headless: true}); !errors.Is(err, ErrSignupHeadless) {
		t.Fatalf("expected ErrSignupHeadless, got %v", err)
	}
	for name, opts := range map[string]SignupOptions{
		"missing email":    {Password: "Signup-Pass-123"},
		"malformed email":  {Email: "demo(at)example.com", Password: "Signup-Pass-123"},
		"comment email":    {Email: "#demo@example.com", Password: "Signup-Pass-123"},
		"missing password": {Email: "demo@example.com"},
		"short password":   {Email: "demo@example.com", Password: "abc123"},
		"pipe password":    {Email: "demo@example.com", Password: "pass|word123"},
		"padded password":  {Email: "demo@example.com", Password: " password123 "},
		"newline password": {Email: "demo@example.com", Password: "password\n1234"},
		// Go 正则的 \s 只覆盖 ASCII：不换行空格与控制字符要单独拦下。
		"email with no-break space": {Email: "demo" + string(rune(0x00A0)) + "@example.com", Password: "Signup-Pass-123"},
		"email with control char":   {Email: "demo" + string(rune(0x0001)) + "@example.com", Password: "Signup-Pass-123"},
		"password with C1 control":  {Email: "demo@example.com", Password: "password" + string(rune(0x0085)) + "1234"},
	} {
		if _, err := p.StartSignup(opts); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
	if sessions.Load() != 0 {
		t.Fatalf("browser session must not start for rejected input, sessions=%d", sessions.Load())
	}
	// 被拒绝的请求不能占用「单会话」名额。
	task, err := p.StartSignup(SignupOptions{Email: " Demo@Example.com ", Password: "Signup-Pass-123", UseProxy: boolPtr(false)})
	if err != nil {
		t.Fatalf("valid signup should start after rejected attempts: %v", err)
	}
	if task.Email != "Demo@Example.com" || task.Status != SignupStatusRunning || task.Phase != SignupPhaseOpenSignup {
		t.Fatalf("unexpected task: %+v", task)
	}
	if task.TimeoutSeconds != int(GrokSignupDefaultTimeout/time.Second) || task.ProxyMode != SignupProxyModeDirect {
		t.Fatalf("unexpected task defaults: %+v", task)
	}
	// 注入的会话不返回 Cookie：任务必须以失败收尾且不写入账号。
	if done := waitForGrokSignupSettled(t, p, task.ID); done.Status != SignupStatusFailed || p.Stats().Total != 0 {
		t.Fatalf("session without cookie must fail without writing accounts: %+v stats=%+v", done, p.Stats())
	}
}

func boolPtr(value bool) *bool { return &value }

// grokSignupMockPage 模拟 accounts.x.ai 注册页在隔离世界里的表现，并统计程序对页面做过的每一类操作。
type grokSignupMockPage struct {
	mu sync.Mutex
	// chooserEntries 是注册方式选择页上「使用邮箱注册」入口按钮的数量：0 表示当前页面没有该入口。
	chooserEntries int
	// swallowEntryClicks 是没有生效的点击次数（模拟页面刚渲染出来时点击不生效）。
	swallowEntryClicks int
	emailVisible       bool
	emailValue         string
	turnstile          bool
	inspects           int
	fills              int
	entryAttempts      int
	entryClicks        int
	forbiddenOps       []string
	forbiddenExprs     []string
}

const grokSignupEmailEntryMarker = `button:not([type="submit"])`

// classifyGrokSignupEvalJS 在既有分类之上识别注册方式入口点击脚本。
func classifyGrokSignupEvalJS(expr string) (op, arg string) {
	if strings.Contains(expr, grokSignupEmailEntryMarker) {
		return "click_email_entry", ""
	}
	return classifyMockEvalJS(expr)
}

func (page *grokSignupMockPage) handleCDP(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
	switch cmd.Method {
	case "Page.getFrameTree":
		return map[string]interface{}{
			"frameTree": map[string]interface{}{
				"frame": map[string]interface{}{"id": "frame-signup", "url": grokSignUpURL},
			},
		}, nil
	case "Page.createIsolatedWorld":
		return map[string]interface{}{"executionContextId": 701}, nil
	case "Runtime.evaluate":
		expr, _ := cmd.Params["expression"].(string)
		op, arg := classifyGrokSignupEvalJS(expr)
		page.mu.Lock()
		defer page.mu.Unlock()
		switch op {
		case "inspect":
			page.inspects++
			return mockEvalValue(grokCDPPageState{
				ReadyState:       "complete",
				URL:              grokSignUpURL,
				EmailVisible:     page.emailVisible,
				EmailValue:       page.emailValue,
				TurnstilePresent: page.turnstile,
			}), nil
		case "click_email_entry":
			page.entryAttempts++
			// 只有恰好一个入口按钮时才会被点击；点击后页面切换到邮箱表单。
			if page.chooserEntries != 1 {
				return mockEvalValue(false), nil
			}
			page.entryClicks++
			if page.entryClicks <= page.swallowEntryClicks {
				return mockEvalValue(true), nil
			}
			page.emailVisible = true
			return mockEvalValue(true), nil
		case "fill_email":
			page.fills++
			page.emailValue = arg
			return mockEvalValue(true), nil
		default:
			// 提交、返回、社交登录、Cookie 横幅处理、密码 / 验证码填充都属于注册流程禁止的程序动作。
			page.forbiddenOps = append(page.forbiddenOps, op)
			page.forbiddenExprs = append(page.forbiddenExprs, expr)
			return mockEvalValue(true), nil
		}
	}
	return map[string]interface{}{}, nil
}

func mockEvalValue(value interface{}) interface{} {
	return map[string]interface{}{"result": map[string]interface{}{"type": "object", "value": value}}
}

func (page *grokSignupMockPage) snapshot() (inspects, fills int, forbidden []string, email string) {
	page.mu.Lock()
	defer page.mu.Unlock()
	return page.inspects, page.fills, append([]string(nil), page.forbiddenOps...), page.emailValue
}

func (page *grokSignupMockPage) entryStats() (attempts, clicks int) {
	page.mu.Lock()
	defer page.mu.Unlock()
	return page.entryAttempts, page.entryClicks
}

func (page *grokSignupMockPage) setEmail(visible bool, value string) {
	page.mu.Lock()
	defer page.mu.Unlock()
	page.emailVisible, page.emailValue = visible, value
}

func newGrokSignupRunner(t *testing.T, email string) *grokSignupAutofillRunner {
	t.Helper()
	runner := newGrokSignupAutofillRunner(email, &grokAutofillOptions{RetryBackoff: time.Millisecond})
	runner.prefillDelay = time.Millisecond
	t.Cleanup(runner.Close)
	return runner
}

func signupReportCollector() (report func(string), phases func() []string) {
	var mu sync.Mutex
	var collected []string
	return func(phase string) {
			mu.Lock()
			defer mu.Unlock()
			collected = append(collected, phase)
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), collected...)
		}
}

func TestGrokSignupAutofillRunnerPrefillsEmailAndNeverClicks(t *testing.T) {
	page := &grokSignupMockPage{emailVisible: true, turnstile: true}
	srv := newMockCDPServer(t, page.handleCDP, nil)
	runner := newGrokSignupRunner(t, "demo@example.com")
	report, phases := signupReportCollector()

	target := chromeDebugTarget{
		ID:                   "tab-signup",
		Type:                 "page",
		URL:                  grokSignUpURL,
		WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
	}
	ctx := context.Background()

	// 第 1 步：只写入邮箱，核实之前不宣称「已预填」。
	if err := runner.Step(ctx, target, report); err != nil {
		t.Fatalf("step 1 failed: %v", err)
	}
	if got := phases(); len(got) != 0 {
		t.Fatalf("prefill must not be reported before verification, got %v", got)
	}
	// 第 2 步：复核输入框里确实是预填的邮箱，上报里程碑并断开连接。
	if err := runner.Step(ctx, target, report); err != nil {
		t.Fatalf("step 2 failed: %v", err)
	}
	inspects, fills, forbidden, emailValue := page.snapshot()
	if emailValue != "demo@example.com" || fills != 1 {
		t.Fatalf("expected exactly one email fill, got fills=%d value=%q", fills, emailValue)
	}
	if len(forbidden) != 0 {
		t.Fatalf("signup runner performed forbidden page actions %v: %v", forbidden, page.forbiddenExprs)
	}
	if got := phases(); len(got) != 1 || got[0] != SignupPhasePrefillEmail {
		t.Fatalf("expected single prefill_email milestone, got %v", got)
	}
	// 第 3 步起：不再触碰页面。
	for i := 0; i < 3; i++ {
		if err := runner.Step(ctx, target, report); err != nil {
			t.Fatalf("settled step %d failed: %v", i+3, err)
		}
	}
	if finalInspects, finalFills, _, _ := page.snapshot(); finalInspects != inspects || finalFills != fills {
		t.Fatalf("runner kept touching the page after prefill: inspects %d->%d fills %d->%d", inspects, finalInspects, fills, finalFills)
	}
	for _, expr := range page.forbiddenExprs {
		if strings.Contains(expr, "const step = ") || strings.Contains(expr, "findCookieBannerButton()") {
			t.Fatalf("runner issued a click or cookie-banner action: %s", expr)
		}
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokSignupAutofillRunnerRetriesUntilReactKeepsTheValue(t *testing.T) {
	page := &grokSignupMockPage{emailVisible: true}
	var reverts atomic.Int32
	handler := func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		result, cdpErr := page.handleCDP(cmd)
		if cmd.Method == "Runtime.evaluate" {
			expr, _ := cmd.Params["expression"].(string)
			// 前两次写入被页面的受控输入回退，第三次才生效。
			if reverts.Load() < 2 && strings.Contains(expr, `const kind = "email";`) {
				reverts.Add(1)
				page.setEmail(true, "")
			}
		}
		return result, cdpErr
	}
	srv := newMockCDPServer(t, handler, nil)
	runner := newGrokSignupRunner(t, "demo@example.com")
	report, phases := signupReportCollector()
	target := chromeDebugTarget{
		ID:                   "tab-signup",
		Type:                 "page",
		URL:                  grokSignUpURL,
		WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
	}
	for i := 0; i < 6 && !runner.settled.Load(); i++ {
		if err := runner.Step(context.Background(), target, report); err != nil {
			t.Fatalf("step %d failed: %v", i+1, err)
		}
	}
	if !runner.settled.Load() {
		t.Fatalf("runner should settle once the email sticks")
	}
	if got := phases(); len(got) != 1 || got[0] != SignupPhasePrefillEmail {
		t.Fatalf("expected a single verified prefill milestone, got %v", got)
	}
	if _, fills, forbidden, _ := page.snapshot(); fills != 3 || len(forbidden) != 0 {
		t.Fatalf("expected 3 fill attempts and no other actions, got fills=%d forbidden=%v", fills, forbidden)
	}
}

func TestGrokSignupAutofillRunnerNeverOverwritesHumanInput(t *testing.T) {
	page := &grokSignupMockPage{emailVisible: true, emailValue: "owner-typed@example.com"}
	srv := newMockCDPServer(t, page.handleCDP, nil)
	runner := newGrokSignupRunner(t, "demo@example.com")
	report, phases := signupReportCollector()

	if err := runner.Step(context.Background(), chromeDebugTarget{
		ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
	}, report); err != nil {
		t.Fatalf("step failed: %v", err)
	}
	if _, fills, _, value := page.snapshot(); fills != 0 || value != "owner-typed@example.com" {
		t.Fatalf("runner overwrote the email typed by the operator: fills=%d value=%q", fills, value)
	}
	if !runner.settled.Load() {
		t.Fatalf("runner should stop touching a page the operator already filled in")
	}
	if got := phases(); len(got) != 1 || got[0] != SignupPhaseWaitHuman {
		t.Fatalf("expected wait_human, got %v", got)
	}
}

func TestGrokSignupEmailEntryClickIsNarrowlyScoped(t *testing.T) {
	js := grokSignupClickEmailEntryJS
	for _, guard := range []string{
		`button:not([type="submit"])`,
		`/^(使用邮箱注册|sign up with email)$/i`,
		`candidates.length !== 1`,
		`el.disabled`,
		`aria-disabled`,
		`header, nav, footer, [role="navigation"]`,
		`.cf-turnstile, [data-sitekey], #challenge-form, .cf-browser-verification`,
	} {
		if !strings.Contains(js, guard) {
			t.Fatalf("email entry click script missing guard %q", guard)
		}
	}
	lower := strings.ToLower(js)
	// 只认「使用邮箱注册」入口：社交登录入口、提交按钮与返回按钮都不在白名单里。
	for _, unwanted := range []string{"sign up with x", "apple", "google", "github", `"注册"`, `"返回"`} {
		if strings.Contains(lower, unwanted) {
			t.Fatalf("email entry click script must not reference %q", unwanted)
		}
	}
}

func TestGrokSignupAutofillRunnerRevealsEmailFormThenPrefills(t *testing.T) {
	// 真实注册首页是注册方式选择页：要先点「使用邮箱注册」才会出现邮箱输入框。
	page := &grokSignupMockPage{chooserEntries: 1}
	srv := newMockCDPServer(t, page.handleCDP, nil)
	runner := newGrokSignupRunner(t, "demo@example.com")
	report, phases := signupReportCollector()
	target := chromeDebugTarget{
		ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
	}
	ctx := context.Background()

	// 第 1 步：只点击注册方式入口，此时还没有邮箱可填，也不上报预填。
	if err := runner.Step(ctx, target, report); err != nil {
		t.Fatalf("step on chooser page failed: %v", err)
	}
	if _, fills, _, _ := page.snapshot(); fills != 0 {
		t.Fatalf("no email fill expected before the email form appears, fills=%d", fills)
	}
	if attempts, clicks := page.entryStats(); attempts != 1 || clicks != 1 {
		t.Fatalf("expected exactly one email-entry click, attempts=%d clicks=%d", attempts, clicks)
	}
	if len(phases()) != 0 {
		t.Fatalf("prefill must not be reported yet, phases=%v", phases())
	}
	// 第 2 步：邮箱表单出现，写入邮箱；第 3 步：复核并上报预填里程碑。
	for i := 0; i < 2; i++ {
		if err := runner.Step(ctx, target, report); err != nil {
			t.Fatalf("step %d after email entry failed: %v", i+2, err)
		}
	}
	if _, fills, forbidden, value := page.snapshot(); fills != 1 || value != "demo@example.com" || len(forbidden) != 0 {
		t.Fatalf("expected one email fill and nothing else, fills=%d value=%q forbidden=%v", fills, value, forbidden)
	}
	if got := phases(); len(got) != 1 || got[0] != SignupPhasePrefillEmail || !runner.settled.Load() {
		t.Fatalf("expected verified prefill milestone, phases=%v settled=%v", got, runner.settled.Load())
	}
	// 之后不再点击任何东西。
	for i := 0; i < 3; i++ {
		if err := runner.Step(ctx, target, report); err != nil {
			t.Fatalf("settled step %d failed: %v", i+4, err)
		}
	}
	if attempts, clicks := page.entryStats(); attempts != 1 || clicks != 1 {
		t.Fatalf("email entry must not be clicked again once the email form appeared, attempts=%d clicks=%d", attempts, clicks)
	}
	srv.assertZeroForbiddenMethods(t)
}

func newClockedSignupRunner(t *testing.T, clock *time.Time) *grokSignupAutofillRunner {
	t.Helper()
	runner := newGrokSignupAutofillRunner("demo@example.com", &grokAutofillOptions{
		RetryBackoff: time.Millisecond,
		NowFn:        func() time.Time { return *clock },
	})
	runner.prefillDelay = time.Millisecond
	t.Cleanup(runner.Close)
	return runner
}

func TestGrokSignupAutofillRunnerRetriesEmailEntryWhenPageSwallowsClick(t *testing.T) {
	// 页面刚渲染出来时点击可能不生效：第一次点击没有带出邮箱输入框，间隔一段时间后应重试。
	page := &grokSignupMockPage{chooserEntries: 1, swallowEntryClicks: 1}
	srv := newMockCDPServer(t, page.handleCDP, nil)
	clock := time.Unix(1700000000, 0)
	runner := newClockedSignupRunner(t, &clock)
	report, phases := signupReportCollector()
	target := chromeDebugTarget{
		ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
	}
	step := func() {
		t.Helper()
		if err := runner.Step(context.Background(), target, report); err != nil {
			t.Fatalf("step failed: %v", err)
		}
	}

	step()
	if _, clicks := page.entryStats(); clicks != 1 {
		t.Fatalf("expected the first entry click, clicks=%d", clicks)
	}
	// 重试间隔未到：不重复点击。
	clock = clock.Add(time.Second)
	step()
	if _, clicks := page.entryStats(); clicks != 1 {
		t.Fatalf("entry must not be clicked again before the retry delay, clicks=%d", clicks)
	}
	// 间隔已到：重试一次，这次邮箱表单出现并完成预填。
	clock = clock.Add(grokSignupEmailEntryRetryDelay)
	for i := 0; i < 3 && !runner.settled.Load(); i++ {
		step()
	}
	attempts, clicks := page.entryStats()
	_, fills, forbidden, value := page.snapshot()
	if clicks != 2 || !runner.settled.Load() {
		t.Fatalf("expected a retried entry click followed by prefill, attempts=%d clicks=%d settled=%v", attempts, clicks, runner.settled.Load())
	}
	if fills != 1 || value != "demo@example.com" || len(forbidden) != 0 {
		t.Fatalf("unexpected page actions after retry: fills=%d value=%q forbidden=%v", fills, value, forbidden)
	}
	// 等待重试期间上报过 wait_human；预填成功时上报且只上报一次里程碑。
	if got := phases(); len(got) == 0 || got[len(got)-1] != SignupPhasePrefillEmail || strings.Count(strings.Join(got, ","), SignupPhasePrefillEmail) != 1 {
		t.Fatalf("expected a single verified prefill milestone, got %v", got)
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokSignupAutofillRunnerStopsClickingEmailEntryAfterLimit(t *testing.T) {
	page := &grokSignupMockPage{chooserEntries: 1, swallowEntryClicks: 100}
	srv := newMockCDPServer(t, page.handleCDP, nil)
	clock := time.Unix(1700000000, 0)
	runner := newClockedSignupRunner(t, &clock)
	report, _ := signupReportCollector()
	target := chromeDebugTarget{
		ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
	}
	for i := 0; i < 12; i++ {
		clock = clock.Add(grokSignupEmailEntryRetryDelay + time.Second)
		if err := runner.Step(context.Background(), target, report); err != nil {
			t.Fatalf("step %d failed: %v", i+1, err)
		}
	}
	attempts, clicks := page.entryStats()
	_, fills, forbidden, _ := page.snapshot()
	if clicks != grokSignupEmailEntryClickLimit || fills != 0 || len(forbidden) != 0 {
		t.Fatalf("entry clicks must stop at the limit, attempts=%d clicks=%d fills=%d forbidden=%v", attempts, clicks, fills, forbidden)
	}
	// 预填窗口过后彻底停手，把浏览器交还本人。
	clock = clock.Add(grokSignupPrefillWindow)
	if err := runner.Step(context.Background(), target, report); err != nil {
		t.Fatalf("step after prefill window failed: %v", err)
	}
	if !runner.settled.Load() {
		t.Fatalf("runner must stop touching the page after the prefill window")
	}
	if _, clicks := page.entryStats(); clicks != grokSignupEmailEntryClickLimit {
		t.Fatalf("no clicks are allowed after the runner settled, clicks=%d", clicks)
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokSignupAutofillRunnerLeavesTheChooserAloneAfterOperatorBacksOut(t *testing.T) {
	// 邮箱表单出现后本人点了「返回」：那是有意换一种注册方式，程序不能再替他点「使用邮箱注册」。
	page := &grokSignupMockPage{chooserEntries: 1}
	srv := newMockCDPServer(t, page.handleCDP, nil)
	clock := time.Unix(1700000000, 0)
	runner := newClockedSignupRunner(t, &clock)
	report, phases := signupReportCollector()
	target := chromeDebugTarget{
		ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
	}
	step := func() {
		t.Helper()
		if err := runner.Step(context.Background(), target, report); err != nil {
			t.Fatalf("step failed: %v", err)
		}
	}
	// 入口点击生效、邮箱表单出现、程序写入邮箱。
	step()
	step()
	if _, fills, _, value := page.snapshot(); fills != 1 || value != "demo@example.com" {
		t.Fatalf("expected the email to be filled once the form appeared, fills=%d value=%q", fills, value)
	}
	// 复核之前本人点了「返回」：程序就此停手，不再点击入口，也不宣称已预填。
	page.setEmail(false, "")
	clock = clock.Add(grokSignupEmailEntryRetryDelay + time.Second)
	for i := 0; i < 3; i++ {
		step()
	}
	attempts, clicks := page.entryStats()
	if clicks != 1 || !runner.settled.Load() {
		t.Fatalf("runner must stop instead of re-selecting the email form: attempts=%d clicks=%d settled=%v", attempts, clicks, runner.settled.Load())
	}
	if got := phases(); strings.Contains(strings.Join(got, ","), SignupPhasePrefillEmail) {
		t.Fatalf("prefill must not be claimed when the field disappeared before verification: %v", got)
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokSignupAutofillRunnerNeverClicksMissingOrAmbiguousEmailEntry(t *testing.T) {
	for name, page := range map[string]*grokSignupMockPage{
		"challenge page has no email entry": {turnstile: true},
		"ambiguous entries are not clicked": {chooserEntries: 2},
	} {
		srv := newMockCDPServer(t, page.handleCDP, nil)
		runner := newGrokSignupRunner(t, "demo@example.com")
		report, phases := signupReportCollector()
		for i := 0; i < 3; i++ {
			if err := runner.Step(context.Background(), chromeDebugTarget{
				ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
			}, report); err != nil {
				t.Fatalf("%s: step %d failed: %v", name, i+1, err)
			}
		}
		attempts, clicks := page.entryStats()
		_, fills, forbidden, _ := page.snapshot()
		if attempts == 0 || clicks != 0 || fills != 0 || len(forbidden) != 0 {
			t.Errorf("%s: nothing may be clicked or filled, attempts=%d clicks=%d fills=%d forbidden=%v", name, attempts, clicks, fills, forbidden)
		}
		if got := phases(); len(got) == 0 || got[0] != SignupPhaseWaitHuman {
			t.Errorf("%s: expected wait_human, got %v", name, got)
		}
	}
}

func TestGrokSignupAutofillRunnerWaitsForEmailInputAndStopsAfterWindow(t *testing.T) {
	t.Run("waits_through_challenge_then_prefills", func(t *testing.T) {
		page := &grokSignupMockPage{turnstile: true}
		srv := newMockCDPServer(t, page.handleCDP, nil)
		runner := newGrokSignupRunner(t, "demo@example.com")
		report, phases := signupReportCollector()
		target := chromeDebugTarget{
			ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
		}
		// 人机验证页：没有邮箱输入框，只上报等待，由本人完成验证。
		if err := runner.Step(context.Background(), target, report); err != nil {
			t.Fatalf("step on challenge page failed: %v", err)
		}
		if _, fills, forbidden, _ := page.snapshot(); fills != 0 || len(forbidden) != 0 {
			t.Fatalf("runner must not act on a challenge page: fills=%d forbidden=%v", fills, forbidden)
		}
		if got := phases(); len(got) != 1 || got[0] != SignupPhaseWaitHuman || runner.settled.Load() {
			t.Fatalf("expected to keep waiting for the operator, phases=%v settled=%v", got, runner.settled.Load())
		}
		// 本人过盾后表单出现：预填并核实。
		page.setEmail(true, "")
		for i := 0; i < 6 && !runner.settled.Load(); i++ {
			if err := runner.Step(context.Background(), target, report); err != nil {
				t.Fatalf("step %d after challenge failed: %v", i+2, err)
			}
			time.Sleep(2 * time.Millisecond)
		}
		if _, fills, _, value := page.snapshot(); fills != 1 || value != "demo@example.com" || !runner.settled.Load() {
			t.Fatalf("expected verified prefill after the challenge, fills=%d value=%q settled=%v", fills, value, runner.settled.Load())
		}
	})

	t.Run("stops_touching_page_after_prefill_window", func(t *testing.T) {
		page := &grokSignupMockPage{turnstile: true}
		srv := newMockCDPServer(t, page.handleCDP, nil)
		clock := time.Unix(1700000000, 0)
		runner := newGrokSignupAutofillRunner("demo@example.com", &grokAutofillOptions{RetryBackoff: time.Millisecond, NowFn: func() time.Time { return clock }})
		runner.prefillDelay = time.Millisecond
		defer runner.Close()
		report, _ := signupReportCollector()
		target := chromeDebugTarget{
			ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
		}
		if err := runner.Step(context.Background(), target, report); err != nil {
			t.Fatalf("first step failed: %v", err)
		}
		before, _, _, _ := page.snapshot()
		clock = clock.Add(grokSignupPrefillWindow + time.Second)
		if err := runner.Step(context.Background(), target, report); err != nil {
			t.Fatalf("step after window failed: %v", err)
		}
		if after, _, _, _ := page.snapshot(); after != before || !runner.settled.Load() {
			t.Fatalf("runner must stop inspecting the page once the prefill window closes: inspects %d->%d settled=%v", before, after, runner.settled.Load())
		}
	})

	t.Run("ignores_page_once_flow_left_auth_path", func(t *testing.T) {
		handler := func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
			if cmd.Method == "Runtime.evaluate" {
				expr, _ := cmd.Params["expression"].(string)
				if op, _ := classifyMockEvalJS(expr); op == "inspect" {
					return mockEvalValue(grokCDPPageState{ReadyState: "complete", URL: "https://grok.com/"}), nil
				}
			}
			page := &grokSignupMockPage{emailVisible: true}
			return page.handleCDP(cmd)
		}
		srv := newMockCDPServer(t, handler, nil)
		runner := newGrokSignupRunner(t, "demo@example.com")
		report, phases := signupReportCollector()
		if err := runner.Step(context.Background(), chromeDebugTarget{
			ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
		}, report); err != nil {
			t.Fatalf("step failed: %v", err)
		}
		if len(phases()) != 0 || !runner.settled.Load() {
			t.Fatalf("runner must quietly stop on an authenticated page, phases=%v", phases())
		}
	})
}

func TestGrokSignupBrowserSessionRejectsHeadlessWithoutLaunching(t *testing.T) {
	var launches atomic.Int32
	deps := grokSignupBrowserDeps{
		findBrowser:   func() (string, error) { return "chrome", nil },
		launchBrowser: func(string, []string) (func(), func(), error) { launches.Add(1); return func() {}, func() {}, nil },
	}
	_, browserClosed, err := runGrokSignupBrowser(context.Background(), GrokSignupSession{Email: "demo@example.com", ProfileDir: t.TempDir(), Headless: true}, deps)
	if err == nil || err.Error() != grokSignupHeadlessRejectedMessage {
		t.Fatalf("expected headless rejection, got %v", err)
	}
	if launches.Load() != 0 || !browserClosed {
		t.Fatalf("headless request must not launch a browser: launches=%d", launches.Load())
	}
}

// fakeGrokSignupBrowser 替代真实的可见 Chrome 进程，用于验证会话在各条路径上都会关闭浏览器。
type fakeGrokSignupBrowser struct {
	exited   chan struct{}
	exitOnce sync.Once
	killed   atomic.Int32
	launches atomic.Int32
	args     []string
}

func newFakeGrokSignupBrowser() *fakeGrokSignupBrowser {
	return &fakeGrokSignupBrowser{exited: make(chan struct{})}
}

func (b *fakeGrokSignupBrowser) launch(_ string, args []string) (func(), func(), error) {
	b.args = args
	b.launches.Add(1)
	return func() { <-b.exited }, func() { b.killed.Add(1); b.exit() }, nil
}

func (b *fakeGrokSignupBrowser) exit() {
	b.exitOnce.Do(func() { close(b.exited) })
}

// redirectGrokSignupDebugDeps 把会话函数眼中的「Chrome 调试端口」指向 mock CDP 服务器：
// 仍然走真实的 HTTP 轮询与 CDP 客户端代码，但绝不拉起真实 Chrome，也不触网。
func redirectGrokSignupDebugDeps(base string) grokSignupBrowserDeps {
	return grokSignupBrowserDeps{
		fetchTargets: func(ctx context.Context, _ string) ([]chromeDebugTarget, error) {
			return fetchChromeDebugTargetList(ctx, base)
		},
		extractCookie: func(ctx context.Context, _ string, tabID string) (string, error) {
			return extractGrokCookieOnceFromDebugEndpoint(ctx, base, tabID, true)
		},
		probeCookie: func(ctx context.Context, _ string) (string, error) {
			return probeGrokCookieFromDebugEndpoint(ctx, base)
		},
		closeBrowser: func(ctx context.Context, _ string) error {
			return closeChromeBrowserFromDebugEndpoint(ctx, base)
		},
		pollInterval:        15 * time.Millisecond,
		settleDelay:         5 * time.Millisecond,
		cookieProbeInterval: 15 * time.Millisecond,
	}
}

func TestGrokSignupBrowserSessionExtractsCookieAfterHumanCompletes(t *testing.T) {
	browser := newFakeGrokSignupBrowser()
	page := &grokSignupMockPage{turnstile: true}
	var storageCalls atomic.Int32
	var browserCloses atomic.Int32
	future := float64(time.Now().Add(time.Hour).Unix())

	var srv *mockCDPServer
	srv = newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		switch cmd.Method {
		case "Storage.getCookies":
			// 基线探测时没有 Cookie；本人在浏览器里完成注册后才签发新的 SSO Cookie。
			if storageCalls.Add(1) < 3 {
				return map[string]interface{}{"cookies": []rawCDPCookie{}}, nil
			}
			return map[string]interface{}{"cookies": []rawCDPCookie{
				{Name: "sso", Value: "fresh-sso", Domain: ".x.ai", Expires: future},
				{Name: "sso-rw", Value: "fresh-rw", Domain: ".x.ai", Expires: future},
			}}, nil
		case "Browser.close":
			browserCloses.Add(1)
			browser.exit()
			return map[string]interface{}{}, nil
		default:
			return page.handleCDP(cmd)
		}
	}, func() []chromeDebugTarget {
		return []chromeDebugTarget{{
			ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
		}}
	})
	defer srv.assertZeroForbiddenMethods(t)

	deps := redirectGrokSignupDebugDeps(srv.server.URL)
	deps.findBrowser = func() (string, error) { return `C:\Chrome\chrome.exe`, nil }
	deps.launchBrowser = browser.launch
	deps.runnerOptions = &grokAutofillOptions{RetryBackoff: time.Millisecond}
	report, phases := signupReportCollector()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cookie, browserClosed, err := runGrokSignupBrowser(ctx, GrokSignupSession{
		Email:      "demo@example.com",
		ProfileDir: t.TempDir(),
		SkipProxy:  true,
		OnPhase:    report,
	}, deps)
	if err != nil {
		t.Fatalf("signup session failed: %v", err)
	}
	if cookie != "sso=fresh-sso; sso-rw=fresh-rw" || !browserClosed {
		t.Fatalf("unexpected session result: cookie=%q browserClosed=%v", cookie, browserClosed)
	}
	got := strings.Join(phases(), ",")
	if !strings.Contains(got, SignupPhaseWaitHuman) || !strings.Contains(got, SignupPhaseExtractCredentials) {
		t.Fatalf("expected wait_human and extract_credentials phases, got %q", got)
	}
	if strings.Contains(got, SignupPhasePrefillEmail) {
		t.Fatalf("prefill must not be claimed when the page never showed an email input: %q", got)
	}
	if browser.launches.Load() != 1 || browser.killed.Load() != 0 || browserCloses.Load() != 1 {
		t.Fatalf("expected one launch and one graceful close, launches=%d kills=%d closes=%d", browser.launches.Load(), browser.killed.Load(), browserCloses.Load())
	}
	if _, _, forbidden, _ := page.snapshot(); len(forbidden) != 0 {
		t.Fatalf("session performed forbidden page actions: %v", forbidden)
	}
	if len(browser.args) == 0 || browser.args[len(browser.args)-1] != grokSignUpURL || hasArgPrefix(browser.args, "--proxy-server=") {
		t.Fatalf("unexpected chrome args: %v", browser.args)
	}
}

func TestGrokSignupBrowserSessionClosesBrowserOnCancel(t *testing.T) {
	browser := newFakeGrokSignupBrowser()
	page := &grokSignupMockPage{emailVisible: true}
	var browserCloses atomic.Int32
	var srv *mockCDPServer
	srv = newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		switch cmd.Method {
		case "Storage.getCookies":
			return map[string]interface{}{"cookies": []rawCDPCookie{}}, nil
		case "Browser.close":
			browserCloses.Add(1)
			browser.exit()
			return map[string]interface{}{}, nil
		default:
			return page.handleCDP(cmd)
		}
	}, func() []chromeDebugTarget {
		return []chromeDebugTarget{{
			ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
		}}
	})

	deps := redirectGrokSignupDebugDeps(srv.server.URL)
	deps.findBrowser = func() (string, error) { return "chrome", nil }
	deps.launchBrowser = browser.launch
	deps.runnerOptions = &grokAutofillOptions{RetryBackoff: time.Millisecond}
	report, phases := signupReportCollector()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)

	cookie, browserClosed, err := runGrokSignupBrowser(ctx, GrokSignupSession{
		Email: "demo@example.com", ProfileDir: t.TempDir(), SkipProxy: true, OnPhase: report,
	}, deps)
	if !errors.Is(err, errGrokSignupCancelled) || cookie != "" {
		t.Fatalf("expected cancelled session without cookie, got cookie=%q err=%v", cookie, err)
	}
	if !strings.Contains(err.Error(), "未写入账号") {
		t.Fatalf("cancel reason must state that no account was written: %v", err)
	}
	if !browserClosed || browserCloses.Load() != 1 || browser.killed.Load() != 0 {
		t.Fatalf("cancel must close the browser gracefully: closed=%v closes=%d kills=%d", browserClosed, browserCloses.Load(), browser.killed.Load())
	}
	// 取消前邮箱已预填：里程碑已上报，但任务不会进入提取阶段。
	got := strings.Join(phases(), ",")
	if !strings.Contains(got, SignupPhasePrefillEmail) || strings.Contains(got, SignupPhaseExtractCredentials) {
		t.Fatalf("unexpected phases for a cancelled session: %q", got)
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokSignupBrowserSessionKillsBrowserWhenGracefulCloseHangs(t *testing.T) {
	prevClose, prevKill := grokSignupCloseGrace, grokSignupKillGrace
	grokSignupCloseGrace, grokSignupKillGrace = 30*time.Millisecond, time.Second
	t.Cleanup(func() { grokSignupCloseGrace, grokSignupKillGrace = prevClose, prevKill })

	browser := newFakeGrokSignupBrowser()
	page := &grokSignupMockPage{}
	var srv *mockCDPServer
	srv = newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		switch cmd.Method {
		case "Storage.getCookies":
			return map[string]interface{}{"cookies": []rawCDPCookie{}}, nil
		case "Browser.close":
			// 模拟浏览器卡死：收到 Browser.close 也不退出。
			return map[string]interface{}{}, nil
		default:
			return page.handleCDP(cmd)
		}
	}, func() []chromeDebugTarget {
		return []chromeDebugTarget{{
			ID: "tab-signup", Type: "page", URL: grokSignUpURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-signup"),
		}}
	})
	deps := redirectGrokSignupDebugDeps(srv.server.URL)
	deps.findBrowser = func() (string, error) { return "chrome", nil }
	deps.launchBrowser = browser.launch
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	_, browserClosed, err := runGrokSignupBrowser(ctx, GrokSignupSession{Email: "demo@example.com", ProfileDir: t.TempDir(), SkipProxy: true}, deps)
	if err == nil || !strings.Contains(err.Error(), "超时") || !strings.Contains(err.Error(), "10 分钟") {
		t.Fatalf("expected timeout reason, got %v", err)
	}
	if browser.killed.Load() != 1 || !browserClosed {
		t.Fatalf("hung browser must be force-closed: kills=%d closed=%v", browser.killed.Load(), browserClosed)
	}
}

func TestGrokSignupBrowserSessionReportsWindowClosedByHuman(t *testing.T) {
	browser := newFakeGrokSignupBrowser()
	var closes atomic.Int32
	deps := grokSignupBrowserDeps{
		findBrowser:   func() (string, error) { return "chrome", nil },
		launchBrowser: browser.launch,
		fetchTargets: func(context.Context, string) ([]chromeDebugTarget, error) {
			return nil, errors.New("connection refused")
		},
		closeBrowser: func(context.Context, string) error {
			closes.Add(1)
			return nil
		},
		pollInterval: 15 * time.Millisecond,
	}
	time.AfterFunc(60*time.Millisecond, browser.exit)

	_, browserClosed, err := runGrokSignupBrowser(context.Background(), GrokSignupSession{Email: "demo@example.com", ProfileDir: t.TempDir(), SkipProxy: true}, deps)
	if err == nil || !strings.Contains(err.Error(), "浏览器窗口在注册完成前被关闭") || !strings.Contains(err.Error(), "未写入账号") {
		t.Fatalf("expected window-closed reason, got %v", err)
	}
	if !browserClosed || closes.Load() != 0 || browser.killed.Load() != 0 {
		t.Fatalf("already-exited browser needs no close or kill: closed=%v closes=%d kills=%d", browserClosed, closes.Load(), browser.killed.Load())
	}
}

func TestGrokSignupBrowserSessionRefusesBusyProfile(t *testing.T) {
	profileDir := filepath.Join(t.TempDir(), "busy-profile")
	release := acquireGrokProfileLock(profileDir)

	unlock, ok := acquireGrokSignupProfileLock(profileDir, 30*time.Millisecond)
	if ok {
		unlock()
		t.Fatalf("expected the busy profile lock to be refused")
	}
	// 放弃等待后不能把 profile 永久锁死：原持有者释放后，后续注册会话仍能拿到同一把锁。
	time.AfterFunc(20*time.Millisecond, release)
	secondUnlock, ok := acquireGrokSignupProfileLock(profileDir, 3*time.Second)
	if !ok {
		t.Fatalf("profile lock should become available again")
	}
	secondUnlock()
}

func newGrokSignupProbeServer(t *testing.T, status int) (*GrokProvider, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var cookies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/app-chat/conversations" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		cookies = append(cookies, r.Header.Get("Cookie"))
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return NewGrokProvider(nil, srv.URL, "", accounts.PoolPolicy{}), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), cookies...)
	}
}

func waitForGrokSignupSettled(t *testing.T, p *GrokProvider, taskID string) SignupTask {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if task, ok := p.SignupTaskSnapshot(taskID); ok && IsSignupStatusSettled(task.Status) {
			return task
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for signup task %s", taskID)
	return SignupTask{}
}

func signupPhaseKeys(task SignupTask) []string {
	keys := make([]string, 0, len(task.Phases))
	for _, event := range task.Phases {
		keys = append(keys, event.Phase)
	}
	return keys
}

func TestGrokSignupTaskCompletesImportsPasswordAndProbes(t *testing.T) {
	p, probeCookies := newGrokSignupProbeServer(t, http.StatusOK)
	const password = "Signup-Pass-123"
	var firstSession atomic.Bool
	firstSession.Store(true)
	p.SetGrokSignupHooks(GrokSignupHooks{
		OpenGrace: time.Hour,
		RunSession: func(_ context.Context, session GrokSignupSession) (string, bool, error) {
			if firstSession.CompareAndSwap(true, false) && (session.Email != "demo@example.com" || session.ProfileDir == "" || !session.SkipProxy) {
				t.Errorf("unexpected session: %+v", session)
			}
			session.OnPhase(SignupPhaseWaitHuman)
			session.OnPhase(SignupPhasePrefillEmail)
			session.OnPhase(SignupPhaseExtractCredentials)
			return "sso=signup_sso; sso-rw=signup_rw", true, nil
		},
	})
	settled := make(chan SignupTask, 1)

	task, err := p.StartSignup(SignupOptions{
		Email:     "demo@example.com",
		Password:  password,
		UseProxy:  boolPtr(false),
		OnSettled: func(done SignupTask) { settled <- done },
	})
	if err != nil {
		t.Fatalf("StartSignup failed: %v", err)
	}
	done := waitForGrokSignupSettled(t, p, task.ID)

	if done.Status != SignupStatusCompleted || done.Phase != SignupPhaseCompleted || done.Error != "" {
		t.Fatalf("unexpected final task: %+v", done)
	}
	if !done.EmailPrefilled || !done.BrowserClosed || done.AccountID != "grok-demo" || done.AccountStatus != "active" {
		t.Fatalf("unexpected completion details: %+v", done)
	}
	if done.Probe == nil || !done.Probe.OK || done.Probe.HTTPStatus != http.StatusOK || done.Probe.Status != "active" {
		t.Fatalf("expected a passing probe, got %+v", done.Probe)
	}
	wantPhases := []string{
		SignupPhaseOpenSignup, SignupPhaseWaitHuman, SignupPhasePrefillEmail,
		SignupPhaseExtractCredentials, SignupPhaseVerifyPool, SignupPhaseCompleted,
	}
	if got := strings.Join(signupPhaseKeys(done), ","); got != strings.Join(wantPhases, ",") {
		t.Fatalf("phase timeline = %q, want %q", got, strings.Join(wantPhases, ","))
	}
	for _, event := range done.Phases {
		if event.Label == "" || event.Label == event.Phase || event.At == "" {
			t.Errorf("phase event lacks label or timestamp: %+v", event)
		}
	}

	list := p.ListAccounts("", "", "")
	if len(list) != 1 {
		t.Fatalf("expected one pooled account, got %d", len(list))
	}
	if list[0].Email != "demo@example.com" || !list[0].HasKamiCredentials || list[0].Status != "active" {
		t.Fatalf("account not imported with credentials: %+v", list[0])
	}
	if list[0].LastAction != "signup" || !list[0].LastActionOK || list[0].ActiveAction != "" {
		t.Fatalf("signup result was not written back to the account: %+v", list[0])
	}
	p.mu.RLock()
	stored := p.findGrokAccountLocked("grok-demo")
	storedPassword, storedCookie := "", ""
	if stored != nil {
		storedPassword, storedCookie = stored.Password, stored.Cookie
	}
	p.mu.RUnlock()
	if storedPassword != password || storedCookie != "sso=signup_sso; sso-rw=signup_rw" {
		t.Fatalf("password/cookie were not stored with the account: password=%q cookie=%q", storedPassword, storedCookie)
	}
	if cookies := probeCookies(); len(cookies) != 1 || cookies[0] != "sso=signup_sso; sso-rw=signup_rw" {
		t.Fatalf("probe did not use the freshly extracted cookie: %v", cookies)
	}

	select {
	case notified := <-settled:
		if notified.Status != SignupStatusCompleted || notified.ID != task.ID {
			t.Fatalf("unexpected OnSettled payload: %+v", notified)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("OnSettled was not called")
	}
	select {
	case extra := <-settled:
		t.Fatalf("OnSettled must fire exactly once, got %+v", extra)
	default:
	}
	// 任务收尾后同一渠道可以再次发起注册。
	again, err := p.StartSignup(SignupOptions{Email: "second@example.com", Password: password, UseProxy: boolPtr(false)})
	if err != nil || again.Status != SignupStatusRunning {
		t.Fatalf("a settled task must free the single signup slot: %+v %v", again, err)
	}
	waitForGrokSignupSettled(t, p, again.ID)
}

func TestGrokSignupTaskSnapshotNeverLeaksSecrets(t *testing.T) {
	p, _ := newGrokSignupProbeServer(t, http.StatusOK)
	const password = "Signup-Pass-123"
	p.SetGrokSignupHooks(GrokSignupHooks{RunSession: func(context.Context, GrokSignupSession) (string, bool, error) {
		return "sso=secret-sso-value; sso-rw=secret-rw-value", true, nil
	}})
	task, err := p.StartSignup(SignupOptions{Email: "demo@example.com", Password: password, UseProxy: boolPtr(false)})
	if err != nil {
		t.Fatalf("StartSignup failed: %v", err)
	}
	encoded, marshalErr := json.Marshal(task)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if strings.Contains(string(encoded), password) {
		t.Fatalf("running task snapshot leaked the password: %s", encoded)
	}
	done := waitForGrokSignupSettled(t, p, task.ID)
	encoded, _ = json.Marshal(done)
	for _, secret := range []string{password, "secret-sso-value", "secret-rw-value", "sso="} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("task snapshot leaked %q: %s", secret, encoded)
		}
	}
}

func TestGrokSignupTaskUpdatesExistingAccountInPlace(t *testing.T) {
	p, _ := newGrokSignupProbeServer(t, http.StatusOK)
	p.AddAccounts([]string{"demo@example.com|Old-Pass-123|JBSWY3DPEHPK3PXP"}, false)
	p.SetGrokSignupHooks(GrokSignupHooks{RunSession: func(context.Context, GrokSignupSession) (string, bool, error) {
		return "sso=renewed_sso; sso-rw=renewed_rw", true, nil
	}})
	task, err := p.StartSignup(SignupOptions{Email: "demo@example.com", Password: "New-Pass-456", UseProxy: boolPtr(false)})
	if err != nil {
		t.Fatalf("StartSignup failed: %v", err)
	}
	done := waitForGrokSignupSettled(t, p, task.ID)
	if done.Status != SignupStatusCompleted {
		t.Fatalf("unexpected task: %+v", done)
	}
	list := p.ListAccounts("", "", "")
	if len(list) != 1 || list[0].Status != "active" || !list[0].HasTOTPSecret {
		t.Fatalf("existing account should be updated in place: %+v", list)
	}
	p.mu.RLock()
	stored := p.findGrokAccountLocked(list[0].ID)
	password, cookie := stored.Password, stored.Cookie
	p.mu.RUnlock()
	if password != "New-Pass-456" || cookie != "sso=renewed_sso; sso-rw=renewed_rw" {
		t.Fatalf("existing account credentials were not refreshed: password=%q cookie=%q", password, cookie)
	}
}

func TestGrokSignupTaskKeepsAccountWhenProbeRejectsCookie(t *testing.T) {
	p, _ := newGrokSignupProbeServer(t, http.StatusUnauthorized)
	p.SetGrokSignupHooks(GrokSignupHooks{RunSession: func(context.Context, GrokSignupSession) (string, bool, error) {
		return "sso=not_yet_valid; sso-rw=not_yet_valid", true, nil
	}})
	task, err := p.StartSignup(SignupOptions{Email: "demo@example.com", Password: "Signup-Pass-123", UseProxy: boolPtr(false)})
	if err != nil {
		t.Fatalf("StartSignup failed: %v", err)
	}
	done := waitForGrokSignupSettled(t, p, task.ID)
	if done.Status != SignupStatusCompleted || done.Probe == nil || done.Probe.OK || done.Probe.HTTPStatus != http.StatusUnauthorized {
		t.Fatalf("probe failure must be reported on the completed task: %+v", done)
	}
	if done.AccountStatus != "expired" || done.AccountID != "grok-demo" {
		t.Fatalf("account must stay in the pool with its probe status: %+v", done)
	}
	if stats := p.Stats(); stats.Total != 1 || stats.Expired != 1 {
		t.Fatalf("unexpected pool stats: %+v", stats)
	}
}

func TestGrokSignupTaskCancelLandingBeforeImportWritesNothing(t *testing.T) {
	p, probeCookies := newGrokSignupProbeServer(t, http.StatusOK)
	release := make(chan struct{})
	var probes atomic.Int32
	p.SetGrokSignupHooks(GrokSignupHooks{
		Probe: func(string) (map[string]interface{}, error) {
			probes.Add(1)
			return map[string]interface{}{"ok": true}, nil
		},
		RunSession: func(context.Context, GrokSignupSession) (string, bool, error) {
			// 模拟竞态：浏览器会话已经拿到 Cookie，但取消请求先一步到达。
			<-release
			return "sso=raced_sso; sso-rw=raced_rw", true, nil
		},
	})
	task, err := p.StartSignup(SignupOptions{Email: "demo@example.com", Password: "Signup-Pass-123", UseProxy: boolPtr(false)})
	if err != nil {
		t.Fatalf("StartSignup failed: %v", err)
	}
	if _, err := p.CancelSignup(task.ID); err != nil {
		t.Fatalf("CancelSignup failed: %v", err)
	}
	close(release)

	done := waitForGrokSignupSettled(t, p, task.ID)
	if done.Status != SignupStatusCancelled || done.AccountID != "" || !strings.Contains(done.Error, "未写入账号") {
		t.Fatalf("a cancel that lands before the import must win over the import: %+v", done)
	}
	if stats := p.Stats(); stats.Total != 0 || probes.Load() != 0 || len(probeCookies()) != 0 {
		t.Fatalf("nothing may be written or probed after cancel: stats=%+v probes=%d http=%v", stats, probes.Load(), probeCookies())
	}
	if got := strings.Join(signupPhaseKeys(done), ","); strings.Contains(got, SignupPhaseVerifyPool) {
		t.Fatalf("the task must not enter verify_pool once cancel was requested: %q", got)
	}
}

func TestGrokSignupTaskNeverProbesAnotherAccountOnIDCollision(t *testing.T) {
	p, probeCookies := newGrokSignupProbeServer(t, http.StatusOK)
	// 号池按「邮箱 @ 前部分」生成账号 ID：不同域名、相同本地部分的两个邮箱会撞 ID。
	p.AddAccounts([]string{"demo@example.com|First-Pass-123|JBSWY3DPEHPK3PXP"}, false)
	var probes atomic.Int32
	p.SetGrokSignupHooks(GrokSignupHooks{
		Probe: func(string) (map[string]interface{}, error) {
			probes.Add(1)
			return map[string]interface{}{"ok": true, "status": "active"}, nil
		},
		RunSession: func(context.Context, GrokSignupSession) (string, bool, error) {
			return "sso=second_sso; sso-rw=second_rw", true, nil
		},
	})
	task, err := p.StartSignup(SignupOptions{Email: "demo@example.org", Password: "Signup-Pass-123", UseProxy: boolPtr(false)})
	if err != nil {
		t.Fatalf("StartSignup failed: %v", err)
	}
	done := waitForGrokSignupSettled(t, p, task.ID)
	if done.Status != SignupStatusCompleted || done.AccountID != "grok-demo" || done.AccountStatus != "active" {
		t.Fatalf("the registered account must still be written: %+v", done)
	}
	if done.Probe == nil || done.Probe.OK || done.Probe.Status != "id_conflict" {
		t.Fatalf("the probe must be skipped and explained when the account ID is ambiguous: %+v", done.Probe)
	}
	if probes.Load() != 0 || len(probeCookies()) != 0 {
		t.Fatalf("probing by a colliding ID would act on another account: probes=%d http=%v", probes.Load(), probeCookies())
	}

	p.mu.RLock()
	firstEmail, firstPassword, firstCookie := p.accounts[0].Email, p.accounts[0].Password, p.accounts[0].Cookie
	secondEmail, secondPassword, secondCookie := p.accounts[1].Email, p.accounts[1].Password, p.accounts[1].Cookie
	p.mu.RUnlock()
	if len(p.accounts) != 2 || firstEmail != "demo@example.com" || firstPassword != "First-Pass-123" || firstCookie != "" {
		t.Fatalf("the pre-existing account must be left alone: %d accounts, first=%s/%s/%q", len(p.accounts), firstEmail, firstPassword, firstCookie)
	}
	if secondEmail != "demo@example.org" || secondPassword != "Signup-Pass-123" || secondCookie != "sso=second_sso; sso-rw=second_rw" {
		t.Fatalf("the signed-up account was not imported correctly: %s/%s/%q", secondEmail, secondPassword, secondCookie)
	}
}

func TestGrokSignupTaskSingleSessionConflict(t *testing.T) {
	p, _ := newGrokSignupProbeServer(t, http.StatusOK)
	var holdFirstSession atomic.Bool
	holdFirstSession.Store(true)
	p.SetGrokSignupHooks(GrokSignupHooks{RunSession: func(ctx context.Context, session GrokSignupSession) (string, bool, error) {
		if holdFirstSession.CompareAndSwap(true, false) {
			// 首个会话一直等到被取消，模拟本人尚未完成注册。
			<-ctx.Done()
			return "", true, ctx.Err()
		}
		return "sso=second_sso; sso-rw=second_rw", true, nil
	}})
	first, err := p.StartSignup(SignupOptions{Email: "first@example.com", Password: "Signup-Pass-123", UseProxy: boolPtr(false)})
	if err != nil {
		t.Fatalf("first StartSignup failed: %v", err)
	}
	waitUntil := func(cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("condition not met in time")
	}
	waitUntil(func() bool { return !holdFirstSession.Load() })

	_, err = p.StartSignup(SignupOptions{Email: "second@example.com", Password: "Signup-Pass-123", UseProxy: boolPtr(false)})
	var busy *SignupBusyError
	if !errors.As(err, &busy) || !errors.Is(err, ErrSignupBusy) {
		t.Fatalf("expected SignupBusyError, got %v", err)
	}
	if busy.Task.ID != first.ID || busy.Task.Status != SignupStatusRunning || busy.Task.Email != "first@example.com" {
		t.Fatalf("busy error should carry the running task for reattachment: %+v", busy.Task)
	}
	if stats := p.Stats(); stats.Total != 0 {
		t.Fatalf("a rejected start must not touch the pool: %+v", stats)
	}

	// 收尾之后名额释放。
	if _, err := p.CancelSignup(first.ID); err != nil {
		t.Fatalf("CancelSignup failed: %v", err)
	}
	waitForGrokSignupSettled(t, p, first.ID)
	next, err := p.StartSignup(SignupOptions{Email: "second@example.com", Password: "Signup-Pass-123", UseProxy: boolPtr(false)})
	if err != nil {
		t.Fatalf("StartSignup should succeed after the previous task settled: %v", err)
	}
	if done := waitForGrokSignupSettled(t, p, next.ID); done.Status != SignupStatusCompleted || done.AccountID != "grok-second" {
		t.Fatalf("second session should complete normally: %+v", done)
	}
}

func TestGrokSignupTaskCancelClosesBrowserAndWritesNothing(t *testing.T) {
	p, probeCookies := newGrokSignupProbeServer(t, http.StatusOK)
	var sessionClosed atomic.Int32
	started := make(chan struct{})
	// release 把「任务收尾」挡在测试完成重复取消之后，避免用例依赖两个协程的调度先后。
	release := make(chan struct{})
	p.SetGrokSignupHooks(GrokSignupHooks{RunSession: func(ctx context.Context, session GrokSignupSession) (string, bool, error) {
		close(started)
		<-ctx.Done()
		<-release
		// 模拟默认会话的收尾：先关闭浏览器，再回报取消。
		sessionClosed.Add(1)
		session.OnPhase(SignupPhaseWaitHuman)
		return "", true, context.Canceled
	}})
	settled := make(chan SignupTask, 1)
	task, err := p.StartSignup(SignupOptions{
		Email:     "demo@example.com",
		Password:  "Signup-Pass-123",
		UseProxy:  boolPtr(false),
		OnSettled: func(done SignupTask) { settled <- done },
	})
	if err != nil {
		t.Fatalf("StartSignup failed: %v", err)
	}
	<-started

	cancelling, err := p.CancelSignup(task.ID)
	if err != nil || cancelling.Status != SignupStatusCancelling {
		t.Fatalf("CancelSignup should enter cancelling: %+v %v", cancelling, err)
	}
	if again, err := p.CancelSignup(task.ID); err != nil || again.Status != SignupStatusCancelling {
		t.Fatalf("repeated cancel should be idempotent while cancelling: %+v %v", again, err)
	}
	if _, err := p.CancelSignup("missing-task"); !errors.Is(err, ErrSignupTaskNotFound) {
		t.Fatalf("expected ErrSignupTaskNotFound, got %v", err)
	}
	if _, found := p.SignupTaskSnapshot("missing-task"); found {
		t.Fatalf("unknown task should not be found")
	}
	close(release)

	done := waitForGrokSignupSettled(t, p, task.ID)
	if done.Status != SignupStatusCancelled || done.Phase != SignupPhaseCancelled || !done.BrowserClosed {
		t.Fatalf("unexpected cancelled task: %+v", done)
	}
	if !strings.Contains(done.Error, "已取消") || !strings.Contains(done.Error, "未写入账号") {
		t.Fatalf("cancel reason missing: %q", done.Error)
	}
	if sessionClosed.Load() != 1 || done.EmailPrefilled {
		t.Fatalf("browser session should close exactly once without prefill: closed=%d prefill=%v", sessionClosed.Load(), done.EmailPrefilled)
	}
	if stats := p.Stats(); stats.Total != 0 || len(probeCookies()) != 0 {
		t.Fatalf("cancelled signup must not write or probe any account: stats=%+v probes=%v", stats, probeCookies())
	}
	if _, err := p.CancelSignup(task.ID); !errors.Is(err, ErrSignupAlreadySettled) {
		t.Fatalf("cancelling a settled task should be rejected, got %v", err)
	}
	select {
	case notified := <-settled:
		if notified.Status != SignupStatusCancelled {
			t.Fatalf("unexpected OnSettled payload: %+v", notified)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("OnSettled was not called")
	}
}

func TestGrokSignupTaskTimeoutWritesNothing(t *testing.T) {
	p, probeCookies := newGrokSignupProbeServer(t, http.StatusOK)
	p.SetGrokSignupHooks(GrokSignupHooks{
		OpenGrace: 20 * time.Millisecond,
		RunSession: func(ctx context.Context, session GrokSignupSession) (string, bool, error) {
			// 与默认会话一致：等到 ctx 超时后关闭浏览器并回报超时原因。
			<-ctx.Done()
			return "", true, mapGrokSignupWaitError(ctx.Err(), false, session.Timeout)
		},
	})
	task, err := p.StartSignup(SignupOptions{Email: "demo@example.com", Password: "Signup-Pass-123", UseProxy: boolPtr(false), Timeout: 80 * time.Millisecond})
	if err != nil {
		t.Fatalf("StartSignup failed: %v", err)
	}
	done := waitForGrokSignupSettled(t, p, task.ID)
	if done.Status != SignupStatusFailed || done.Phase != SignupPhaseFailed || !strings.Contains(done.Error, "超时") {
		t.Fatalf("expected a timeout failure, got %+v", done)
	}
	// 注册页迟迟未就绪时，兜底定时器把阶段推进到「等待本人完成」。
	if got := strings.Join(signupPhaseKeys(done), ","); !strings.Contains(got, SignupPhaseWaitHuman) {
		t.Fatalf("open_signup watchdog did not advance the phase: %q", got)
	}
	if done.FinishedAt == "" || done.ExpiresAt == "" {
		t.Fatalf("task should record deadline and finish time: %+v", done)
	}
	if stats := p.Stats(); stats.Total != 0 || len(probeCookies()) != 0 {
		t.Fatalf("timed-out signup must not write any account: stats=%+v", stats)
	}
}

func TestGrokSignupPhasesNeverRegress(t *testing.T) {
	p, _ := newGrokSignupProbeServer(t, http.StatusOK)
	var late atomic.Int32
	release := make(chan struct{})
	p.SetGrokSignupHooks(GrokSignupHooks{OpenGrace: time.Hour, RunSession: func(ctx context.Context, session GrokSignupSession) (string, bool, error) {
		session.OnPhase(SignupPhaseExtractCredentials)
		session.OnPhase(SignupPhaseVerifyPool)
		// 迟到的等待上报不能把阶段拉回去。
		session.OnPhase(SignupPhaseWaitHuman)
		session.OnPhase(SignupPhaseWaitHuman)
		session.OnPhase(SignupPhasePrefillEmail)
		session.OnPhase(SignupPhasePrefillEmail)
		late.Add(1)
		close(release)
		<-ctx.Done()
		return "", true, ctx.Err()
	}})
	task, err := p.StartSignup(SignupOptions{Email: "demo@example.com", Password: "Signup-Pass-123", UseProxy: boolPtr(false)})
	if err != nil {
		t.Fatalf("StartSignup failed: %v", err)
	}
	<-release
	snapshot, _ := p.SignupTaskSnapshot(task.ID)
	if snapshot.Phase != SignupPhaseVerifyPool || snapshot.PhaseLabel != KamiPhaseLabel(SignupPhaseVerifyPool) {
		t.Fatalf("phase regressed: %+v", snapshot)
	}
	if got := signupPhaseKeys(snapshot); strings.Join(got, ",") != strings.Join([]string{
		SignupPhaseOpenSignup, SignupPhaseExtractCredentials, SignupPhaseVerifyPool, SignupPhasePrefillEmail,
	}, ",") {
		t.Fatalf("duplicate or regressed phases in timeline: %v", got)
	}
	if _, err := p.CancelSignup(task.ID); err != nil {
		t.Fatalf("CancelSignup failed: %v", err)
	}
	waitForGrokSignupSettled(t, p, task.ID)
}

func TestGrokSignupTaskRetentionKeepsRecentTasks(t *testing.T) {
	p, _ := newGrokSignupProbeServer(t, http.StatusOK)
	p.SetGrokSignupHooks(GrokSignupHooks{RunSession: func(context.Context, GrokSignupSession) (string, bool, error) {
		return "sso=retention_sso; sso-rw=retention_rw", true, nil
	}})
	ids := make([]string, 0, grokSignupTaskRetention+2)
	for i := 0; i < grokSignupTaskRetention+2; i++ {
		task, err := p.StartSignup(SignupOptions{Email: "user" + string(rune('a'+i)) + "@example.com", Password: "Signup-Pass-123", UseProxy: boolPtr(false)})
		if err != nil {
			t.Fatalf("StartSignup %d failed: %v", i, err)
		}
		ids = append(ids, task.ID)
		waitForGrokSignupSettled(t, p, task.ID)
	}
	if _, found := p.SignupTaskSnapshot(ids[0]); found {
		t.Fatalf("oldest tasks should be pruned")
	}
	if _, found := p.SignupTaskSnapshot(ids[len(ids)-1]); !found {
		t.Fatalf("latest task should remain queryable")
	}
}

func TestGrokUpdateAccountPassword(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"demo@example.com|Old-Pass-123|sso=keep_sso; sso-rw=keep_rw"}, false)
	list := p.ListAccounts("", "", "")
	if len(list) != 1 {
		t.Fatalf("expected one account, got %d", len(list))
	}
	res, err := p.UpdateAccountPassword(list[0].ID, "Actual-Pass-456")
	if err != nil || res["updated"] != true {
		t.Fatalf("UpdateAccountPassword failed: %v %v", res, err)
	}
	p.mu.RLock()
	account := p.findGrokAccountLocked(list[0].ID)
	password, cookie, status := account.Password, account.Cookie, account.Status
	p.mu.RUnlock()
	if password != "Actual-Pass-456" || cookie != "sso=keep_sso; sso-rw=keep_rw" || status != accounts.StatusActive {
		t.Fatalf("password update must not touch cookie or status: password=%q cookie=%q status=%v", password, cookie, status)
	}
	if list := p.ListAccounts("", "", ""); list[0].LastAction != "update_password" || !list[0].LastActionOK {
		t.Fatalf("password update was not written back: %+v", list[0])
	}
	if _, err := p.UpdateAccountPassword(list[0].ID, "bad|password"); err == nil {
		t.Fatalf("password that breaks the card-line format must be rejected")
	}
	if _, err := p.UpdateAccountPassword("missing", "Actual-Pass-456"); err == nil {
		t.Fatalf("unknown account must be rejected")
	}
}
