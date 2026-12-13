package provider

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// grokSignUpURL 是 xAI 官方注册页。程序只负责打开它并预填邮箱，绝不提交表单。
	grokSignUpURL = "https://accounts.x.ai/sign-up?redirect=grok-com"

	grokSignupHeadlessRejectedMessage = "Grok 引导式注册只允许有头模式：人机验证与邮箱验证需由本人在弹出的 Chrome 窗口中完成，不支持 headless"

	// GrokSignupDefaultTimeout 是等待本人完成注册（含人机验证与邮箱验证）的时限，比有头重登的 240 秒更宽。
	GrokSignupDefaultTimeout = 10 * time.Minute

	// grokSignupOpenPhaseGrace 是「打开注册页」阶段的最长停留时间：超时后即使页面尚未就绪也进入「等待本人完成」。
	grokSignupOpenPhaseGrace = 20 * time.Second
	// grokSignupPrefillWindow 限制程序触碰页面的最长时间：超时后不再尝试预填，把浏览器完全交还本人。
	grokSignupPrefillWindow = 90 * time.Second
	grokSignupPrefillDelay  = 2 * time.Second
	grokSignupPrefillLimit  = 5
	// grokSignupEmailEntryClickLimit / grokSignupEmailEntryRetryDelay 约束「使用邮箱注册」入口的点击：
	// 实测页面刚渲染出来时点击有时不生效（早期演练里单次点击后邮箱输入框没有出现），所以点击后
	// 邮箱输入框没出现时间隔一段时间重试，但整场会话最多点这么多次；邮箱表单一经出现就不再点击。
	grokSignupEmailEntryClickLimit = 6
	grokSignupEmailEntryRetryDelay = 3 * time.Second
	// grokSignupProfileLockWait 是等待独立 profile 目录锁的最长时间（同一邮箱账号可能正在有头重登）。
	grokSignupProfileLockWait = 5 * time.Second
)

var (
	// grokSignupCloseGrace / grokSignupKillGrace 分别是优雅退出与强制结束进程后等待浏览器退出的时限。
	grokSignupCloseGrace = 4 * time.Second
	grokSignupKillGrace  = 5 * time.Second
)

// errGrokSignupCancelled 表示浏览器会话因任务被取消而中断。
var errGrokSignupCancelled = errors.New("引导式注册已取消")

// GrokSignupSession 描述一次引导式注册的可见浏览器会话。
type GrokSignupSession struct {
	Email      string
	ProfileDir string
	ProxyURL   string
	SkipProxy  bool
	Headless   bool
	// Timeout 仅用于组织超时原因文案；真正的超时由调用方的 ctx 控制。
	Timeout time.Duration
	// OnPhase 接收已翻译为引导式注册阶段的进度上报。
	OnPhase func(phase string)
}

// grokSignupBrowserDeps 收集引导式注册浏览器会话的可注入依赖：零值字段取真实实现，单测可整体替换。
type grokSignupBrowserDeps struct {
	findBrowser   func() (string, error)
	launchBrowser func(browserPath string, args []string) (waitFn func(), killFn func(), err error)
	fetchTargets  func(context.Context, string) ([]chromeDebugTarget, error)
	extractCookie func(context.Context, string, string) (string, error)
	probeCookie   func(context.Context, string) (string, error)
	closeBrowser  func(context.Context, string) error
	runnerOptions *grokAutofillOptions
	// pollInterval / settleDelay / cookieProbeInterval 为零时取与有头登录相同的节奏。
	pollInterval        time.Duration
	settleDelay         time.Duration
	cookieProbeInterval time.Duration
}

var (
	// grokSignupFindBrowser / grokSignupLaunchBrowser 是查找与启动桌面 Chrome 的真实实现；
	// 拆成包级变量是为了让单测二进制能把它们整体替换成不触网的桩。
	grokSignupFindBrowser   = resolveChromeExecutable
	grokSignupLaunchBrowser = startPersistentVisibleChromeProcess
)

func (deps grokSignupBrowserDeps) withDefaults() grokSignupBrowserDeps {
	if deps.findBrowser == nil {
		deps.findBrowser = grokSignupFindBrowser
	}
	if deps.launchBrowser == nil {
		deps.launchBrowser = grokSignupLaunchBrowser
	}
	if deps.fetchTargets == nil {
		deps.fetchTargets = fetchChromeDebugTargetList
	}
	if deps.extractCookie == nil {
		deps.extractCookie = func(ctx context.Context, httpBase, tabID string) (string, error) {
			return extractGrokCookieOnceFromDebugEndpoint(ctx, httpBase, tabID, true)
		}
	}
	if deps.probeCookie == nil {
		deps.probeCookie = probeGrokCookieFromDebugEndpoint
	}
	if deps.closeBrowser == nil {
		deps.closeBrowser = closeChromeBrowserFromDebugEndpoint
	}
	// 与 loginGrokCard 相同的轮询节奏：每秒观察标签页，每 2 秒探测一次 Cookie，检测到新 Cookie 后静置 1.2 秒。
	if deps.pollInterval <= 0 {
		deps.pollInterval = time.Second
	}
	if deps.settleDelay <= 0 {
		deps.settleDelay = 1200 * time.Millisecond
	}
	if deps.cookieProbeInterval <= 0 {
		deps.cookieProbeInterval = 2 * time.Second
	}
	return deps
}

// grokSignupProfileKey 返回注册会话使用的独立 profile 目录名。
// 与号池按邮箱生成账号 ID 的规则（grok-<邮箱本地部分>）保持一致，使该账号日后的有头重登
// 复用同一独立 profile：注册时的浏览器设备就是之后登录时的设备。
func grokSignupProfileKey(email string) string {
	local, _, found := strings.Cut(strings.TrimSpace(email), "@")
	if !found || local == "" {
		return "signup-default"
	}
	return "grok-" + local
}

func resolveGrokSignupProfileDir(email string) string {
	return resolveGrokLoginProfileDir(GrokLoginOptions{AccountID: grokSignupProfileKey(email)}, GrokCardAccount{})
}

// acquireGrokSignupProfileLock 复用有头登录的 profile 目录锁，但最多只等待 grokSignupProfileLockWait：
// 同一邮箱的账号若正在有头重登，注册任务不能无限期卡在「打开注册页」而没有可见窗口。
func acquireGrokSignupProfileLock(profileDir string, wait time.Duration) (unlock func(), ok bool) {
	// result 必须是无缓冲通道：交接只在等待方仍在接收时成立，
	// 等待方已放弃时后台协程拿到的锁会被立刻释放，不会把 profile 永久锁死。
	result := make(chan func())
	abort := make(chan struct{})
	go func() {
		release := acquireGrokProfileLock(profileDir)
		select {
		case result <- release:
		case <-abort:
			release()
		}
	}()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case release := <-result:
		return release, true
	case <-timer.C:
		close(abort)
		return nil, false
	}
}

// runGrokSignupBrowser 是引导式注册的默认浏览器会话实现：启动可见的原生 Chrome 打开官方注册页，
// 预填邮箱后交由本人完成，并复用有头登录的观察循环提取 SSO Cookie。
// 无论成功、失败、超时还是取消，返回时都会关闭浏览器。
func runGrokSignupBrowser(ctx context.Context, session GrokSignupSession, deps grokSignupBrowserDeps) (cookie string, browserClosed bool, err error) {
	if session.Headless {
		return "", true, errors.New(grokSignupHeadlessRejectedMessage)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if session.Timeout <= 0 {
		session.Timeout = GrokSignupDefaultTimeout
	}
	deps = deps.withDefaults()

	profileDir := strings.TrimSpace(session.ProfileDir)
	if profileDir == "" {
		profileDir = resolveGrokSignupProfileDir(session.Email)
	}
	unlock, ok := acquireGrokSignupProfileLock(profileDir, grokSignupProfileLockWait)
	if !ok {
		return "", true, errors.New("该邮箱对应的浏览器配置正被另一个登录任务占用，请等它结束后重试")
	}
	defer unlock()

	if mkErr := os.MkdirAll(profileDir, 0755); mkErr != nil {
		return "", true, fmt.Errorf("创建浏览器配置目录失败: %w", mkErr)
	}
	debugPort, portErr := allocateLoopbackPort()
	if portErr != nil {
		return "", true, portErr
	}
	proxyURL := resolveGrokLoginProxy(GrokCardAccount{}, GrokLoginOptions{ProxyURL: session.ProxyURL, SkipProxy: session.SkipProxy})
	args := buildGrokNativeChromeArgs(profileDir, debugPort, proxyURL, grokSignUpURL)

	browserPath, browserErr := deps.findBrowser()
	if browserErr != nil {
		return "", true, fmt.Errorf("未检测到可用的桌面浏览器: %w", browserErr)
	}
	log.Printf("[grok-signup] launching native chrome=%s port=%d profile=%s proxy_bound=%t", browserPath, debugPort, profileDir, proxyURL != "")
	waitFn, killFn, launchErr := deps.launchBrowser(browserPath, args)
	if launchErr != nil {
		return "", true, fmt.Errorf("启动原生 Chrome 浏览器失败: %w", launchErr)
	}

	exitedCh := make(chan struct{})
	go func() {
		waitFn()
		close(exitedCh)
	}()
	// 兜底：函数返回前保证浏览器进程退出。成功路径由观察循环发出 Browser.close，这里只等待其落地。
	defer func() {
		if waitGrokSignupProcessExit(exitedCh, grokSignupCloseGrace) {
			browserClosed = true
			return
		}
		killFn()
		browserClosed = waitGrokSignupProcessExit(exitedCh, grokSignupKillGrace)
		if !browserClosed {
			log.Printf("[grok-signup] warning: browser process did not exit after kill profile=%s", profileDir)
		}
	}()

	httpBase := fmt.Sprintf("http://127.0.0.1:%d", debugPort)
	cookie, waitErr := waitGrokLoginViaHTTPTargets(ctx, grokNativePollConfig{
		httpBase:            httpBase,
		exitedCh:            exitedCh,
		pollInterval:        deps.pollInterval,
		settleDelay:         deps.settleDelay,
		retryBackoff:        3 * time.Second,
		startupGrace:        15 * time.Second,
		cookieProbeInterval: deps.cookieProbeInterval,
		autofillRunner:      newGrokSignupAutofillRunner(session.Email, deps.runnerOptions),
		fetchTargets:        deps.fetchTargets,
		extractCookie:       deps.extractCookie,
		probeCookie:         deps.probeCookie,
		closeBrowser:        deps.closeBrowser,
		onPhase: func(phase string) {
			if session.OnPhase != nil {
				session.OnPhase(mapGrokSignupObservedPhase(phase))
			}
		},
	})
	if waitErr != nil {
		// 超时、取消或异常：先请求浏览器优雅退出（落盘 profile），再交给上面的兜底逻辑。
		if !grokSignupProcessExited(exitedCh) {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = deps.closeBrowser(closeCtx, httpBase)
			closeCancel()
		}
		return "", false, mapGrokSignupWaitError(waitErr, grokSignupProcessExited(exitedCh), session.Timeout)
	}
	if strings.TrimSpace(cookie) == "" {
		return "", false, errors.New("注册流程已结束，但未提取到 Grok SSO Cookie，未写入账号")
	}
	log.Printf("[grok-signup] session cookie extracted profile=%s", profileDir)
	return strings.TrimSpace(cookie), false, nil
}

func grokSignupProcessExited(exitedCh <-chan struct{}) bool {
	select {
	case <-exitedCh:
		return true
	default:
		return false
	}
}

func waitGrokSignupProcessExit(exitedCh <-chan struct{}, timeout time.Duration) bool {
	if grokSignupProcessExited(exitedCh) {
		return true
	}
	if timeout <= 0 {
		return false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-exitedCh:
		return true
	case <-timer.C:
		return false
	}
}

// mapGrokSignupWaitError 把观察循环的失败归因翻译成面向操作者的原因（不夹带 Cookie 或凭据）。
func mapGrokSignupWaitError(waitErr error, browserExited bool, timeout time.Duration) error {
	switch {
	case errors.Is(waitErr, context.Canceled):
		return fmt.Errorf("%w，浏览器已关闭，未写入账号", errGrokSignupCancelled)
	case errors.Is(waitErr, context.DeadlineExceeded):
		return fmt.Errorf("等待本人完成注册超时（%s），浏览器已关闭，未写入账号", formatGrokSignupTimeout(timeout))
	case browserExited || strings.Contains(waitErr.Error(), "已关闭"):
		return errors.New("浏览器窗口在注册完成前被关闭，未写入账号")
	default:
		return fmt.Errorf("引导式注册中断，浏览器已关闭，未写入账号: %w", waitErr)
	}
}

func formatGrokSignupTimeout(timeout time.Duration) string {
	if timeout <= 0 {
		timeout = GrokSignupDefaultTimeout
	}
	if timeout%time.Minute == 0 {
		return fmt.Sprintf("%d 分钟", int(timeout/time.Minute))
	}
	return timeout.String()
}

// mapGrokSignupObservedPhase 翻译观察循环交给 OnPhase 的阶段上报。
// 注册填表器自己的上报（wait_human / prefill_email）一定发生在实际检查过页面之后，原样透传；
// 循环自身在页面尚未加载完时就会上报 waiting_challenge，并不代表真的出现了人机验证，
// 因此只认它上报的「检测到新会话 Cookie」。
func mapGrokSignupObservedPhase(phase string) string {
	switch phase {
	case SignupPhaseWaitHuman, SignupPhasePrefillEmail:
		return phase
	case "wait_session_token":
		return SignupPhaseExtractCredentials
	default:
		return ""
	}
}

// grokSignupClickEmailEntryJS 只会点击「使用邮箱注册」这一个注册方式入口按钮。
// x.ai 注册首页是注册方式选择页（X / 邮箱 / Apple / Google / GitHub），邮箱输入框要选中「使用邮箱注册」
// 才会出现，且地址不变、没有可直达的链接。因此按精确文案匹配：必须恰好一个可见、可用、非提交类型、
// 不在页面头尾导航与人机验证容器内的按钮，否则什么都不点。
const grokSignupClickEmailEntryJS = `(() => {` + grokCDPCommonJS + `
  const label = (el) => (el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim();
  const inChrome = (el) => Boolean(el.closest && el.closest('header, nav, footer, [role="navigation"]'));
  const inTurnstile = (el) => Boolean(el.closest && el.closest('.cf-turnstile, [data-sitekey], #challenge-form, .cf-browser-verification'));
  const candidates = Array.from(document.querySelectorAll('button:not([type="submit"])')).filter((el) =>
    /^(使用邮箱注册|sign up with email)$/i.test(label(el)) &&
    isVisible(el) &&
    !el.disabled &&
    el.getAttribute('aria-disabled') !== 'true' &&
    !inChrome(el) &&
    !inTurnstile(el)
  );
  if (candidates.length !== 1) return false;
  candidates[0].click();
  return true;
})()`

// grokSignupAutofillRunner 是注册专用的隔离世界填表器。它复用登录填表器的连接、隔离世界与
// React 受控输入赋值等底层能力（不发送 Runtime.enable / Console.enable / Network.enable），
// 但行为严格收敛为：只在「使用邮箱注册」入口上做有上限的点击以显示邮箱表单，然后只预填邮箱；
// 绝不点击「注册」等提交按钮、不处理 Cookie 同意横幅、不触碰 Turnstile。
// 预填完成或确认无法预填后立即断开与页面的 CDP 连接，把浏览器完全交还本人。
type grokSignupAutofillRunner struct {
	*grokAutofillController

	email        string
	prefillDelay time.Duration
	prefillLimit int

	settled         atomic.Bool
	startedAt       time.Time
	awaitVerify     bool
	attempts        int
	entryClicks     int
	lastEntryAt     time.Time
	entryClickLimit int
	entryRetryDelay time.Duration
	// prefilled 表示已在下一轮复核到输入框里是程序写入的邮箱。
	prefilled bool
	// emailFormSeen 表示邮箱表单已经出现过。之后本人若点「返回」回到注册方式选择页，
	// 那是有意换一种注册方式，程序不再替他点「使用邮箱注册」。
	emailFormSeen bool
}

func newGrokSignupAutofillRunner(email string, opts *grokAutofillOptions) *grokSignupAutofillRunner {
	return &grokSignupAutofillRunner{
		grokAutofillController: newGrokAutofillController(GrokCardAccount{}, opts),
		email:                  strings.TrimSpace(email),
		prefillDelay:           grokSignupPrefillDelay,
		prefillLimit:           grokSignupPrefillLimit,
		entryClickLimit:        grokSignupEmailEntryClickLimit,
		entryRetryDelay:        grokSignupEmailEntryRetryDelay,
	}
}

// canClickEmailEntry 判断这一轮是否可以点击「使用邮箱注册」入口：首次直接点；
// 之后只有在上一次点击没有带出邮箱输入框、且间隔足够时才重试，并受总次数上限约束。
// 邮箱表单出现过之后就再也不点（本人可能点了「返回」想换别的注册方式）。
func (r *grokSignupAutofillRunner) canClickEmailEntry(now time.Time) bool {
	if r.emailFormSeen || r.entryClicks >= r.entryClickLimit {
		return false
	}
	return r.entryClicks == 0 || !r.lastEntryAt.After(now.Add(-r.entryRetryDelay))
}

// Step 由观察循环在每个轮询周期调用一次。它只会在注册方式入口上做有上限的点击、只写入邮箱输入框，
// 且写完即撤，不会持续附着页面。
func (r *grokSignupAutofillRunner) Step(ctx context.Context, target chromeDebugTarget, reportPhase func(string)) error {
	if r == nil || r.settled.Load() || r.email == "" {
		return nil
	}
	report := func(phase string) {
		if reportPhase != nil {
			reportPhase(phase)
		}
	}

	now := r.nowFn()
	if r.startedAt.IsZero() {
		r.startedAt = now
	} else if now.Sub(r.startedAt) > grokSignupPrefillWindow {
		// 页面长时间没有出现可预填的邮箱输入框：停止触碰页面，交还本人。
		report(SignupPhaseWaitHuman)
		r.finish()
		return nil
	}
	if !r.nextAttemptAt.IsZero() && now.Before(r.nextAttemptAt) {
		return nil
	}

	if err := r.ensureConnected(ctx, target); err != nil {
		r.handleStepError(err)
		return err
	}
	stepCtx, cancel := context.WithTimeout(ctx, r.callTimeout)
	defer cancel()

	var state grokCDPPageState
	if _, err := r.evalInIsolatedWorld(stepCtx, grokCDPInspectPageJS, &state); err != nil {
		r.handleStepError(err)
		return err
	}
	r.lastLoggedErr = ""

	if strings.TrimSpace(state.URL) != "" && isGrokAuthenticatedTargetURL(state.URL) {
		// 页面已离开注册流程，不再需要预填。
		r.finish()
		return nil
	}

	current := strings.TrimSpace(state.EmailValue)
	if state.EmailVisible {
		r.emailFormSeen = true
	}
	if r.awaitVerify {
		r.awaitVerify = false
		if strings.EqualFold(current, r.email) {
			// 复核通过：输入框里确实是我们写入的邮箱。
			r.prefilled = true
			report(SignupPhasePrefillEmail)
			r.finish()
			return nil
		}
	}
	if !state.EmailVisible {
		if r.attempts > 0 || r.emailFormSeen {
			// 邮箱表单出现过又不见了：要么流程已进入下一步，要么本人点了「返回」，都不再打扰。
			r.finish()
			return nil
		}
		// 注册方式选择页：邮箱输入框要点「使用邮箱注册」才出现。页面刚渲染出来时点击有时不生效，
		// 所以点击后若邮箱输入框一直没出现，间隔一段时间后重试，总次数有上限；
		// 人机验证页等没有该按钮的页面自然不会点到任何东西。
		if r.canClickEmailEntry(now) {
			var clicked bool
			if _, err := r.evalInIsolatedWorld(stepCtx, grokSignupClickEmailEntryJS, &clicked); err != nil {
				r.handleStepError(err)
				return err
			}
			if clicked {
				r.entryClicks++
				r.lastEntryAt = r.nowFn()
				// 下一轮立即检查邮箱输入框并预填。
				r.nextAttemptAt = time.Time{}
				return nil
			}
		}
		// 等待本人继续，稍后再看邮箱输入框是否出现。
		report(SignupPhaseWaitHuman)
		r.nextAttemptAt = r.nowFn().Add(r.prefillDelay)
		return nil
	}
	if current != "" || r.attempts >= r.prefillLimit {
		// 本人已自行填写（或浏览器自动填充）时不覆盖；多次写入未生效时也不再打扰。
		report(SignupPhaseWaitHuman)
		r.finish()
		return nil
	}

	r.attempts++
	var filled bool
	if _, err := r.evalInIsolatedWorld(stepCtx, buildGrokCDPFillInputJS("email", r.email), &filled); err != nil {
		r.handleStepError(err)
		return err
	}
	if filled {
		// 下一轮立即复核写入结果；核实之前不宣称「已预填」。
		r.nextAttemptAt = time.Time{}
		r.awaitVerify = true
		return nil
	}
	r.nextAttemptAt = r.nowFn().Add(r.prefillDelay)
	return nil
}

func (r *grokSignupAutofillRunner) finish() {
	r.settled.Store(true)
	r.Disconnect()
	// 运维诊断用：页面忽略了几次入口点击、写了几次邮箱、最终是否核实到预填结果（不含任何凭据）。
	log.Printf("[grok-signup] autofill settled email_prefilled=%t entry_clicks=%d fill_attempts=%d", r.prefilled, r.entryClicks, r.attempts)
}

var _ grokAutofillRunner = (*grokSignupAutofillRunner)(nil)
