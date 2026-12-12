package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"ai-web-free/internal/accounts"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/chromedp"
)

const (
	grokSignInURL        = "https://accounts.x.ai/sign-in?redirect=grok-com&email=true"
	grokEmailSelector    = `input[name="email"], input#email, input[type="email"]`
	grokPasswordSelector = `input[name="password"], input[type="password"]`
	grokOTPSelector      = `input[inputmode="numeric"], input[name="code"], input[name="otp"], input[autocomplete="one-time-code"], input[placeholder*="code" i], input[placeholder*="验证码" i]`
)

var (
	grokTOTPPattern               = regexp.MustCompile(`^[A-Z2-7]+=*$`)
	grokCookiePattern             = regexp.MustCompile(`(?:^|;\s*)(?:sso|sso-rw)\s*=`)
	grokJWTPattern                = regexp.MustCompile(`^eyJ[A-Za-z0-9+/=_-]+\.[A-Za-z0-9+/=_-]+\.[A-Za-z0-9+/=_-]+$`)
	grokAccountBannedPattern      = regexp.MustCompile(`(?i)account(?:\s+has\s+been)?\s+(?:deactivated|suspended|banned|disabled)|permanently\s+banned|已被(?:删除|停用|封禁|禁用)`)
	grokInvalidCredentialsPattern = regexp.MustCompile(`(?i)invalid\s+(?:email\s+or\s+)?password|incorrect\s+password|wrong\s+password|invalid\s+credentials|密码错误|密码不正确`)
	grokTurnstileErrorPattern     = regexp.MustCompile(`(?i)complete\s+the\s+verification\s+challenge|verification\s+failed|verify\s+you\s+are\s+human|challenge\s+failed|please\s+refresh\s+the\s+page\s+and\s+try\s+again|验证失败|故障排除|请完成(?:人机)?验证|验证您是人类|请刷新页面并重试`)

	errGrokTurnstileChallenge = errors.New("Cloudflare Turnstile 人机安全验证未通过，请刷新或重试")
)

// GrokCardAccount describes one email/password/TOTP card line.
type GrokCardAccount struct {
	Email       string
	Password    string
	TOTPSecret  string
	LegacyToken string
	OldCookie   string
	Proxy       string
	LineNo      int
}

type GrokLoginOptions struct {
	ProxyURL    string
	BrowserPath string
	UserDataDir string
	Headless    bool
	Timeout     time.Duration
	OnPhase     KamiPhaseReporter
}

type GrokLoginResult struct {
	Email  string
	OK     bool
	Cookie string
	Error  string
}

func ParseGrokCardLine(line string, lineNo int) (GrokCardAccount, error) {
	var account GrokCardAccount
	parts := splitGrokCardLine(line)
	if len(parts) < 3 {
		return account, fmt.Errorf("line %d: expected email|password|totp_secret", lineNo)
	}

	account.Email = parts[0]
	account.Password = parts[1]
	account.LineNo = lineNo
	third := parts[2]
	switch {
	case grokCookiePattern.MatchString(third):
		account.OldCookie = third
	case isGrokLegacyToken(third):
		account.LegacyToken = third
		if account.OldCookie == "" {
			account.OldCookie = fmt.Sprintf("sso=%s; sso-rw=%s", third, third)
		}
	default:
		account.TOTPSecret = third
	}

	for _, extra := range parts[3:] {
		switch {
		case grokCookiePattern.MatchString(extra):
			account.OldCookie = extra
		case isGrokLegacyToken(extra):
			if account.LegacyToken != "" {
				return GrokCardAccount{}, fmt.Errorf("line %d: duplicate legacy token", lineNo)
			}
			account.LegacyToken = extra
		case regexp.MustCompile(`(?i)^(https?|socks[45])://`).MatchString(extra):
			account.Proxy = extra
		default:
			return GrokCardAccount{}, fmt.Errorf("line %d: unrecognized fourth field", lineNo)
		}
	}

	if account.Email == "" || !strings.Contains(account.Email, "@") || account.Password == "" {
		return GrokCardAccount{}, fmt.Errorf("line %d: invalid email or password", lineNo)
	}
	if account.TOTPSecret == "" && account.OldCookie == "" && account.LegacyToken == "" {
		return GrokCardAccount{}, fmt.Errorf("line %d: missing TOTP secret, legacy token, or old SSO cookie", lineNo)
	}
	if account.TOTPSecret != "" {
		normalized := strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(account.TOTPSecret))
		if len(normalized) < 16 || !grokTOTPPattern.MatchString(normalized) {
			return GrokCardAccount{}, fmt.Errorf("line %d: invalid TOTP secret", lineNo)
		}
	}
	return account, nil
}

func isGrokLegacyToken(value string) bool {
	return grokJWTPattern.MatchString(strings.TrimSpace(value))
}

func splitGrokCardLine(line string) []string {
	var parts []string
	switch {
	case strings.Contains(line, "|"):
		parts = strings.Split(line, "|")
	case strings.Contains(line, "----"):
		parts = strings.Split(line, "----")
	default:
		parts = strings.Fields(line)
	}
	for index := range parts {
		parts[index] = strings.TrimSpace(parts[index])
	}
	return parts
}

// DetectGrokCredentialLine classifies one Grok credential line as kami or cookie.
// It accepts mixed batches: pipe cards, four-dash cards, legacy email----SSO lines,
// and standalone SSO header strings can coexist in the same import.
func DetectGrokCredentialLine(line string) (string, GrokCardAccount, error) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", GrokCardAccount{}, errors.New("empty Grok credential line")
	}
	if card, err := ParseGrokCardLine(trimmed, 1); err == nil {
		return "kami", card, nil
	}
	if grokCookiePattern.MatchString(trimmed) || isGrokLegacyToken(trimmed) {
		return "cookie", GrokCardAccount{}, nil
	}
	if parts := strings.SplitN(trimmed, "----", 2); len(parts) == 2 {
		email := strings.TrimSpace(parts[0])
		cookie := strings.TrimSpace(parts[1])
		if email != "" && strings.Contains(email, "@") && (grokCookiePattern.MatchString(cookie) || isGrokLegacyToken(cookie)) {
			return "cookie", GrokCardAccount{}, nil
		}
	}
	return "", GrokCardAccount{}, errors.New("unrecognized Grok credential format")
}

func ParseGrokCardFile(path string) ([]GrokCardAccount, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := strings.TrimPrefix(string(data), "\ufeff")

	var accounts []GrokCardAccount
	for index, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "=") || strings.HasPrefix(line, "-") {
			continue
		}
		// Skip non-credential instruction lines that do not look like cards or cookies
		if !strings.Contains(line, "@") && !grokCookiePattern.MatchString(line) {
			continue
		}
		account, parseErr := ParseGrokCardLine(line, index+1)
		if parseErr != nil {
			return nil, parseErr
		}
		accounts = append(accounts, account)
	}
	return accounts, nil
}

func FilterGrokCardAccounts(accounts []GrokCardAccount, target string, limit int) []GrokCardAccount {
	selected := make([]GrokCardAccount, 0, len(accounts))
	target = strings.ToLower(strings.TrimSpace(target))
	for _, account := range accounts {
		if target != "" && !strings.Contains(strings.ToLower(account.Email), target) {
			continue
		}
		selected = append(selected, account)
		if limit > 0 && len(selected) == limit {
			break
		}
	}
	return selected
}

func RunGrokCardLogin(ctx context.Context, cards []GrokCardAccount, options GrokLoginOptions) ([]GrokLoginResult, error) {
	if options.Timeout < 30*time.Second {
		options.Timeout = 180 * time.Second
	}
	if options.BrowserPath == "" {
		browserPath, err := resolveChromeExecutable()
		if err != nil {
			return nil, err
		}
		options.BrowserPath = browserPath
	}

	results := make([]GrokLoginResult, 0, len(cards))
	for _, card := range cards {
		cookie, err := loginGrokCard(ctx, card, options)
		result := GrokLoginResult{Email: card.Email}
		if err != nil {
			result.Error = err.Error()
		} else {
			result.OK = true
			result.Cookie = cookie
		}
		results = append(results, result)
	}
	return results, nil
}

func buildGrokLoginAllocatorOptions(options GrokLoginOptions, proxyURL string) []chromedp.ExecAllocatorOption {
	return buildGrokLoginAllocatorOptionsForOS(options, proxyURL, runtime.GOOS)
}

func buildGrokLoginAllocatorOptionsForOS(options GrokLoginOptions, proxyURL, goos string) []chromedp.ExecAllocatorOption {
	// Construct a clean option slice without chromedp.DefaultExecAllocatorOptions so headed
	// Chrome launches like a normal desktop browser:
	// - No --enable-automation or invalid --excludeSwitches flags
	// - No --disable-blink-features=AutomationControlled (avoids Chrome's unsupported-flag infobar;
	//   without --enable-automation, navigator.webdriver is already false)
	// - No hardcoded stale --user-agent (keeps native UA + Sec-CH-UA Client Hints consistent)
	// - No --incognito in headed mode (uses a clean non-incognito profile per run)
	allocatorOptions := []chromedp.ExecAllocatorOption{
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
	}
	if browserPath := strings.TrimSpace(options.BrowserPath); browserPath != "" {
		allocatorOptions = append(allocatorOptions, chromedp.ExecPath(browserPath))
	}
	if userDataDir := strings.TrimSpace(options.UserDataDir); userDataDir != "" {
		allocatorOptions = append(allocatorOptions, chromedp.UserDataDir(userDataDir))
	}
	if goos == "linux" {
		allocatorOptions = append(allocatorOptions, chromedp.Flag("disable-dev-shm-usage", true))
	}
	if options.Headless {
		allocatorOptions = append(allocatorOptions,
			chromedp.Flag("headless", "new"),
			chromedp.WindowSize(1280, 800),
		)
	} else {
		allocatorOptions = append(allocatorOptions,
			chromedp.WindowSize(1280, 800),
			chromedp.VisibleWindow,
		)
	}
	if trimmedProxy := strings.TrimSpace(proxyURL); trimmedProxy != "" {
		allocatorOptions = append(allocatorOptions, chromedp.ProxyServer(trimmedProxy))
	}
	return allocatorOptions
}

func isGrokTurnstileError(err error) bool {
	return errors.Is(err, errGrokTurnstileChallenge)
}

func classifyGrokPostSubmitError(pageText string) error {
	trimmed := strings.TrimSpace(pageText)
	if trimmed == "" {
		return nil
	}
	if grokAccountBannedPattern.MatchString(trimmed) {
		return errors.New("account_deactivated: 该账号已被删除或封禁")
	}
	if grokInvalidCredentialsPattern.MatchString(trimmed) {
		return errors.New("邮箱或密码错误")
	}
	if grokTurnstileErrorPattern.MatchString(trimmed) {
		return errGrokTurnstileChallenge
	}
	return nil
}

type grokLoginPageState struct {
	Present     bool   `json:"present"`
	Token       string `json:"token"`
	ReadyState  string `json:"readyState"`
	BodyText    string `json:"bodyText"`
	HasPassword bool   `json:"hasPassword"`
	HasOTP      bool   `json:"hasOtp"`
}

type grokTurnstileWaitAction int

const (
	grokTurnstileWaitContinue grokTurnstileWaitAction = iota
	grokTurnstileWaitResolved
	grokTurnstileWaitFatal
)

func evaluateGrokTurnstilePoll(state grokLoginPageState, absentStreak int) (grokTurnstileWaitAction, int, error) {
	if postErr := classifyGrokPostSubmitError(state.BodyText); postErr != nil {
		if !isGrokTurnstileError(postErr) {
			return grokTurnstileWaitFatal, 0, postErr
		}
		return grokTurnstileWaitContinue, 0, nil
	}
	if state.HasOTP {
		return grokTurnstileWaitResolved, 0, nil
	}
	if state.Present {
		if strings.TrimSpace(state.Token) != "" {
			return grokTurnstileWaitResolved, 0, nil
		}
		return grokTurnstileWaitContinue, 0, nil
	}
	if state.ReadyState == "complete" {
		absentStreak++
		if absentStreak >= 3 {
			return grokTurnstileWaitResolved, absentStreak, nil
		}
		return grokTurnstileWaitContinue, absentStreak, nil
	}
	return grokTurnstileWaitContinue, 0, nil
}

func loginGrokCard(ctx context.Context, card GrokCardAccount, options GrokLoginOptions) (string, error) {
	if options.Headless {
		return "", errors.New("Grok 网页端登录受 Cloudflare Turnstile 防火墙拦截，无头模式已禁用。请使用配套提取工具获取 SSO Cookie 后直接导入，或关闭无头模式手动登录")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if options.Timeout < 30*time.Second {
		options.Timeout = 180 * time.Second
	}

	if options.BrowserPath == "" {
		browserPath, err := resolveChromeExecutable()
		if err != nil {
			return "", err
		}
		options.BrowserPath = browserPath
	}

	proxyURL := card.Proxy
	if proxyURL == "" {
		proxyURL = options.ProxyURL
	}
	if proxyURL == "" {
		proxyURL = AutoDetectProxy()
	}

	allocatorOptions := buildGrokLoginAllocatorOptions(options, proxyURL)

	allocatorContext, allocatorCancel := chromedp.NewExecAllocator(ctx, allocatorOptions...)
	defer allocatorCancel()

	browserContext, browserCancel := chromedp.NewContext(allocatorContext)
	defer browserCancel()

	loginContext, loginCancel := context.WithTimeout(browserContext, options.Timeout)
	defer loginCancel()

	if _, err := chromedp.Call(loginContext, network.Enable, network.EnableParams{}); err != nil {
		return "", fmt.Errorf("enable network events: %w", err)
	}

	reportPhase := func(phase string) {
		if options.OnPhase != nil {
			options.OnPhase(card.Email, phase, KamiPhaseLabel(phase))
		}
	}

	// 轮询检查是否已在任意页面截获有效 SSO Cookie
	pollCookie := func() string {
		return extractGrokSSOCookie(loginContext)
	}

	// 等待 Turnstile 人机验证通过或捕获 SSO Cookie 的统一循环；
	// 在有头模式下容忍页面刷新与中英文验证失败提示，持续等待用户手动完成验证，
	// 同时即时识别邮箱/密码错误或账号封禁等致命错误。
	waitForTurnstileOrCookie := func(maxWait time.Duration) (bool, error) {
		deadline := time.Now().Add(maxWait)
		absentStreak := 0
		for time.Now().Before(deadline) {
			select {
			case <-loginContext.Done():
				return false, loginContext.Err()
			case <-time.After(500 * time.Millisecond):
			}
			if cookie := pollCookie(); cookie != "" {
				return true, nil
			}
			state, err := inspectGrokLoginPageState(loginContext)
			if err != nil {
				// 用户刷新页面或跳转期间可能出现短暂执行上下文切换，继续等待
				absentStreak = 0
				continue
			}
			var action grokTurnstileWaitAction
			var fatalErr error
			action, absentStreak, fatalErr = evaluateGrokTurnstilePoll(state, absentStreak)
			switch action {
			case grokTurnstileWaitFatal:
				return false, fatalErr
			case grokTurnstileWaitResolved:
				return true, nil
			}
		}
		return false, nil
	}

	challengeWaitMax := 15 * time.Second
	if !options.Headless {
		challengeWaitMax = 120 * time.Second
	}

	reportPhase("open_login")
	if err := chromedp.Do(loginContext, chromedp.Navigate(grokSignInURL)); err != nil {
		return "", fmt.Errorf("open sign-in page: %w", err)
	}
	_, _ = chromedp.Call(loginContext, page.BringToFront, cdp.Empty{})
	time.Sleep(500 * time.Millisecond)
	dismissGrokCookieBanner(loginContext)

	if cookie := pollCookie(); cookie != "" {
		return cookie, nil
	}

	reportPhase("enter_email")
	if err := waitGrokVisible(loginContext, grokEmailSelector, 30*time.Second); err != nil {
		if cookie := pollCookie(); cookie != "" {
			return cookie, nil
		}
		if postErr := checkGrokPostSubmitError(loginContext); postErr != nil && !isGrokTurnstileError(postErr) {
			return "", postErr
		}
		return "", fmt.Errorf("email input not found: %w", err)
	}
	if err := chromedp.Do(loginContext,
		chromedp.Focus(chromedp.CSS(grokEmailSelector)),
		chromedp.SendKeys(chromedp.CSS(grokEmailSelector), card.Email),
	); err != nil {
		return "", fmt.Errorf("fill email: %w", err)
	}
	time.Sleep(300 * time.Millisecond)
	if !isGrokElementVisible(loginContext, grokPasswordSelector) {
		if err := clickGrokSubmit(loginContext); err != nil {
			if cookie := pollCookie(); cookie != "" {
				return cookie, nil
			}
			return "", fmt.Errorf("submit email: %w", err)
		}
	}

	if cookie := pollCookie(); cookie != "" {
		return cookie, nil
	}

	reportPhase("enter_password")
	if err := waitGrokVisible(loginContext, grokPasswordSelector, 30*time.Second); err != nil {
		if cookie := pollCookie(); cookie != "" {
			return cookie, nil
		}
		if postErr := checkGrokPostSubmitError(loginContext); postErr != nil && !isGrokTurnstileError(postErr) {
			return "", postErr
		}
		return "", fmt.Errorf("password input not found: %w", err)
	}
	dismissGrokCookieBanner(loginContext)
	if err := chromedp.Do(loginContext,
		chromedp.Focus(chromedp.CSS(grokPasswordSelector)),
		chromedp.SendKeys(chromedp.CSS(grokPasswordSelector), card.Password),
	); err != nil {
		return "", fmt.Errorf("fill password: %w", err)
	}

	// 探测 Cloudflare Turnstile 人机验证（密码输入后）
	pageState, _ := inspectGrokLoginPageState(loginContext)
	postErr := classifyGrokPostSubmitError(pageState.BodyText)
	if postErr != nil && !isGrokTurnstileError(postErr) {
		return "", postErr
	}
	if (pageState.Present && pageState.Token == "") || isGrokTurnstileError(postErr) {
		_, _ = chromedp.Call(loginContext, page.BringToFront, cdp.Empty{})
		reportPhase("waiting_challenge")
		resolved, err := waitForTurnstileOrCookie(challengeWaitMax)
		if err != nil {
			return "", err
		}
		if cookie := pollCookie(); cookie != "" {
			return cookie, nil
		}
		if !resolved {
			return "", errors.New("等待 Cloudflare 人机安全验证超时，请在浏览器中完成验证后重试")
		}
		reportPhase("enter_password")
	}

	if isGrokElementVisible(loginContext, grokPasswordSelector) {
		dismissGrokCookieBanner(loginContext)
		_ = clickGrokSubmit(loginContext)
		time.Sleep(1 * time.Second)
	}
	if cookie := pollCookie(); cookie != "" {
		return cookie, nil
	}

	// 若点击提交后再次触发 Turnstile 人机验证或出现错误提示
	pageState, _ = inspectGrokLoginPageState(loginContext)
	postErr = classifyGrokPostSubmitError(pageState.BodyText)
	if postErr != nil && !isGrokTurnstileError(postErr) {
		if cookie := pollCookie(); cookie != "" {
			return cookie, nil
		}
		return "", postErr
	}
	if (pageState.Present && pageState.Token == "") || isGrokTurnstileError(postErr) {
		_, _ = chromedp.Call(loginContext, page.BringToFront, cdp.Empty{})
		reportPhase("waiting_challenge")
		resolved, err := waitForTurnstileOrCookie(challengeWaitMax)
		if err != nil {
			return "", err
		}
		if cookie := pollCookie(); cookie != "" {
			return cookie, nil
		}
		if resolved && isGrokElementVisible(loginContext, grokPasswordSelector) {
			_ = clickGrokSubmit(loginContext)
			time.Sleep(1 * time.Second)
		}
		if retryErr := checkGrokPostSubmitError(loginContext); retryErr != nil && !isGrokTurnstileError(retryErr) {
			if cookie := pollCookie(); cookie != "" {
				return cookie, nil
			}
			return "", retryErr
		}
	}

	otpSubmitted := false
	tryFillAndSubmitOTP := func() (string, bool, error) {
		if cookie := pollCookie(); cookie != "" {
			return cookie, true, nil
		}
		reportPhase("enter_totp")
		if card.TOTPSecret == "" {
			if !options.Headless {
				deadline := time.Now().Add(60 * time.Second)
				for time.Now().Before(deadline) {
					if cookie := pollCookie(); cookie != "" {
						return cookie, true, nil
					}
					select {
					case <-loginContext.Done():
						return "", false, loginContext.Err()
					case <-time.After(1 * time.Second):
					}
				}
			}
			return "", false, errors.New("该账号需要 2FA 验证码，但卡密中未配置 TOTP Secret")
		}
		code, _, totpErr := accounts.GenerateTOTP(card.TOTPSecret, time.Now())
		if totpErr != nil {
			return "", false, fmt.Errorf("generate TOTP: %w", totpErr)
		}
		otpSubmitted = true
		if err := chromedp.Do(loginContext,
			chromedp.Focus(chromedp.CSS(grokOTPSelector)),
			chromedp.SendKeys(chromedp.CSS(grokOTPSelector), code),
		); err != nil {
			return "", false, fmt.Errorf("fill OTP: %w", err)
		}
		if err := clickGrokSubmit(loginContext); err != nil {
			if cookie := pollCookie(); cookie != "" {
				return cookie, true, nil
			}
			return "", false, fmt.Errorf("submit OTP: %w", err)
		}
		return "", false, nil
	}

	if err := waitGrokVisible(loginContext, grokOTPSelector, 10*time.Second); err == nil {
		cookie, done, otpErr := tryFillAndSubmitOTP()
		if otpErr != nil {
			return "", otpErr
		}
		if done {
			return cookie, nil
		}
	}

	reportPhase("wait_session_token")
	waitingChallenge := false
	deadline := time.Now().Add(options.Timeout)
	for time.Now().Before(deadline) {
		cookie := pollCookie()
		if cookie != "" {
			return cookie, nil
		}
		if state, stateErr := inspectGrokLoginPageState(loginContext); stateErr == nil {
			if stateErr := classifyGrokPostSubmitError(state.BodyText); stateErr != nil {
				if !isGrokTurnstileError(stateErr) {
					return "", stateErr
				}
				if !options.Headless && !waitingChallenge {
					waitingChallenge = true
					reportPhase("waiting_challenge")
				}
			} else if state.Present && state.Token == "" {
				if !options.Headless && !waitingChallenge {
					waitingChallenge = true
					reportPhase("waiting_challenge")
				}
			} else if waitingChallenge {
				waitingChallenge = false
				reportPhase("wait_session_token")
			}
			if state.HasOTP && !otpSubmitted && card.TOTPSecret != "" {
				cookie, done, otpErr := tryFillAndSubmitOTP()
				if otpErr != nil {
					return "", otpErr
				}
				if done {
					return cookie, nil
				}
				reportPhase("wait_session_token")
			}
		}
		select {
		case <-loginContext.Done():
			return "", loginContext.Err()
		case <-time.After(time.Second):
		}
	}
	return "", fmt.Errorf("SSO cookie not found within %s", options.Timeout)
}

func waitGrokVisible(ctx context.Context, selector string, timeout time.Duration) error {
	waitContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	encodedSelector, _ := json.Marshal(selector)
	expression := `(() => Array.from(document.querySelectorAll(` + string(encodedSelector) + `)).some(element => element.offsetParent !== null))()`
	for {
		visible, err := chromedp.Run(waitContext, chromedp.Evaluate[bool](expression))
		if err != nil {
			if waitContext.Err() != nil {
				return waitContext.Err()
			}
		} else if visible {
			return nil
		}
		select {
		case <-waitContext.Done():
			return waitContext.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func isGrokElementVisible(ctx context.Context, selector string) bool {
	encodedSelector, _ := json.Marshal(selector)
	expression := `(() => Array.from(document.querySelectorAll(` + string(encodedSelector) + `)).some(element => element.offsetParent !== null))()`
	visible, err := chromedp.Run(ctx, chromedp.Evaluate[bool](expression))
	return err == nil && visible
}

func clickGrokSubmit(ctx context.Context) error {
	clicked, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(() => {
		const submit = document.querySelector('button[type="submit"], input[type="submit"]');
		if (submit && submit.offsetParent !== null && !submit.disabled) { submit.click(); return true; }
		const buttons = Array.from(document.querySelectorAll("button, input[type=\"button\"]"));
		const match = buttons.find(button => button.offsetParent !== null && !button.disabled && /^(next|continue|verify|submit|log in|sign in|下一步|继续|验证|登录)$/i.test((button.innerText || button.value || "").trim()));
		if (match) { match.click(); return true; }
		if (submit && submit.offsetParent !== null) { submit.click(); return true; }
		return false;
	})()`))
	if err != nil {
		return err
	}
	if !clicked {
		return errors.New("submit button not found")
	}
	return nil
}

func dismissGrokCookieBanner(ctx context.Context) {
	_, _ = chromedp.Run(ctx, chromedp.Evaluate[bool](`(() => {
		const selectors = [
			"#onetrust-accept-btn-handler",
			".onetrust-close-btn-handler",
			"#onetrust-policy-close",
			"#onetrust-close-btn-container button",
			'button[aria-label="Close"]',
			'button[aria-label="关闭"]'
		];
		for (const selector of selectors) {
			const element = document.querySelector(selector);
			if (element && element.offsetParent !== null) { element.click(); return true; }
		}
		return false;
	})()`))
}

func inspectGrokLoginPageState(ctx context.Context) (grokLoginPageState, error) {
	encodedPasswordSel, _ := json.Marshal(grokPasswordSelector)
	encodedOTPSel, _ := json.Marshal(grokOTPSelector)
	expression := `(() => {
		const input = document.querySelector('input[name="cf-turnstile-response"]');
		const hasIframe = Boolean(document.querySelector('iframe[src*="challenges.cloudflare.com"]'));
		const token = input ? (input.value || '').trim() : '';
		const isVisible = (sel) => Array.from(document.querySelectorAll(sel)).some(el => el.offsetParent !== null);
		return JSON.stringify({
			present: Boolean(input || hasIframe),
			token: token,
			readyState: document.readyState || '',
			bodyText: document.body ? (document.body.innerText || '') : '',
			hasPassword: isVisible(` + string(encodedPasswordSel) + `),
			hasOtp: isVisible(` + string(encodedOTPSel) + `)
		});
	})()`
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](expression))
	if err != nil {
		return grokLoginPageState{}, err
	}
	var state grokLoginPageState
	if unmarshalErr := json.Unmarshal([]byte(raw), &state); unmarshalErr != nil {
		return grokLoginPageState{}, unmarshalErr
	}
	return state, nil
}

func checkGrokTurnstileState(ctx context.Context) (present bool, token string) {
	state, err := inspectGrokLoginPageState(ctx)
	if err != nil {
		return false, ""
	}
	return state.Present, state.Token
}

func checkGrokPostSubmitError(ctx context.Context) error {
	text, err := chromedp.Run(ctx, chromedp.Evaluate[string](`(() => (document.body ? (document.body.innerText || '') : ''))()`))
	if err != nil {
		return nil
	}
	return classifyGrokPostSubmitError(text)
}

func extractGrokSSOCookie(ctx context.Context) string {
	values := make(map[string]string)

	// 1. 全局存储检索（不受特定 URL 路径限制）
	if storageRes, err := chromedp.Call(ctx, storage.GetCookies, storage.GetCookiesParams{}); err == nil {
		for _, cookie := range storageRes.Cookies {
			name := strings.ToLower(cookie.Name)
			if (name == "sso" || name == "sso-rw") && cookie.Value != "" && grokCookieDomainAllowed(cookie.Domain) {
				values[name] = cookie.Value
			}
		}
		if len(values) > 0 {
			return FormatGrokSSOCookie(values)
		}
	}

	// 2. 显式 URL 域检索兜底
	response, err := chromedp.Call(ctx, network.GetCookies, network.GetCookiesParams{
		URLs: []string{"https://grok.com", "https://x.ai", "https://accounts.x.ai", "https://x.com"},
	})
	if err != nil {
		return ""
	}

	for _, cookie := range response.Cookies {
		name := strings.ToLower(cookie.Name)
		if (name == "sso" || name == "sso-rw") && cookie.Value != "" && grokCookieDomainAllowed(cookie.Domain) {
			values[name] = cookie.Value
		}
	}
	return FormatGrokSSOCookie(values)
}

func grokCookieDomainAllowed(domain string) bool {
	domain = strings.ToLower(strings.TrimPrefix(domain, "."))
	return domain == "grok.com" || strings.HasSuffix(domain, ".grok.com") || domain == "x.ai" || strings.HasSuffix(domain, ".x.ai")
}

func FormatGrokSSOCookie(values map[string]string) string {
	var pieces []string
	for _, name := range []string{"sso", "sso-rw"} {
		if value := strings.TrimSpace(values[name]); value != "" {
			pieces = append(pieces, name+"="+value)
		}
	}
	return strings.Join(pieces, "; ")
}

func WriteGrokCookieOutput(path string, results []GrokLoginResult, merge bool) (int, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return 0, err
	}

	outputByEmail := make(map[string]string)
	if merge {
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return 0, err
		}
		for _, rawLine := range strings.Split(string(data), "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "----") {
				continue
			}
			email, _, _ := strings.Cut(line, "----")
			outputByEmail[strings.ToLower(strings.TrimSpace(email))] = line
		}
	}

	var ordered []string
	seen := make(map[string]bool)
	for _, result := range results {
		if !result.OK || result.Cookie == "" {
			continue
		}
		line := result.Email + "----" + result.Cookie
		key := strings.ToLower(result.Email)
		outputByEmail[key] = line
		ordered = append(ordered, line)
		seen[key] = true
	}
	for key, line := range outputByEmail {
		if !seen[key] {
			ordered = append(ordered, line)
			seen[key] = true
		}
	}

	content := strings.Join(ordered, "\n")
	if content != "" {
		content += "\n"
	}
	temporaryPath := path + ".tmp"
	if err := os.WriteFile(temporaryPath, []byte(content), 0600); err != nil {
		return 0, err
	}
	if err := os.Chmod(temporaryPath, 0600); err != nil {
		_ = os.Remove(temporaryPath)
		return 0, err
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		_ = os.Remove(temporaryPath)
		return 0, err
	}
	return len(ordered), nil
}
