package provider

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/config"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

const (
	grokSignInURL = "https://accounts.x.ai/sign-in?redirect=grok-com&email=true"
	grokAppURL    = "https://grok.com/"

	grokHeadlessRejectedMessage = "Grok 网页端登录受 Cloudflare Turnstile 防火墙拦截，无头模式已禁用。请使用配套提取工具获取 SSO Cookie 后直接导入，或关闭无头模式手动登录"
)

var (
	grokTOTPPattern   = regexp.MustCompile(`^[A-Z2-7]+=*$`)
	grokCookiePattern = regexp.MustCompile(`(?:^|;\s*)(?:sso|sso-rw)\s*=`)
	grokJWTPattern    = regexp.MustCompile(`^eyJ[A-Za-z0-9+/=_-]+\.[A-Za-z0-9+/=_-]+\.[A-Za-z0-9+/=_-]+$`)

	grokProfileLocksMu sync.Mutex
	grokProfileLocks   = make(map[string]*sync.Mutex)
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
	AccountID   string
	ProxyURL    string
	SkipProxy   bool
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
	if !options.Headless && options.BrowserPath == "" {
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

func acquireGrokProfileLock(profileDir string) func() {
	key := filepath.Clean(strings.TrimSpace(profileDir))
	if key == "" {
		key = "default"
	}
	grokProfileLocksMu.Lock()
	mu, ok := grokProfileLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		grokProfileLocks[key] = mu
	}
	grokProfileLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func resolveGrokLoginProfileDir(options GrokLoginOptions, card GrokCardAccount) string {
	if custom := strings.TrimSpace(options.UserDataDir); custom != "" {
		return filepath.Clean(custom)
	}
	segment := strings.TrimSpace(options.AccountID)
	if segment == "" {
		segment = strings.TrimSpace(card.Email)
	}
	if segment == "" {
		segment = "default"
	}
	return config.ActiveRuntimePaths().ResolvePath(
		filepath.Join("data", "browser_profiles", "grok", sanitizeProfileSegment(segment)),
	)
}

func resolveGrokLoginProxy(card GrokCardAccount, options GrokLoginOptions) string {
	if options.SkipProxy {
		return ""
	}
	if proxyURL := strings.TrimSpace(card.Proxy); proxyURL != "" {
		return proxyURL
	}
	if proxyURL := strings.TrimSpace(options.ProxyURL); proxyURL != "" {
		return proxyURL
	}
	return AutoDetectProxy()
}

// buildGrokNativeChromeArgs 构造零 CDP 自动化标志的原生桌面 Chrome 启动参数：
// 绝不附加 --enable-automation、--disable-blink-features=AutomationControlled、
// --incognito 或伪造 --user-agent，避免触发 accounts.x.ai Cloudflare Bot Management 403。
func buildGrokNativeChromeArgs(profileDir string, debugPort int, proxyURL, targetURL string) []string {
	return buildGrokNativeChromeArgsForOS(profileDir, debugPort, proxyURL, targetURL, runtime.GOOS)
}

func buildGrokNativeChromeArgsForOS(profileDir string, debugPort int, proxyURL, targetURL, goos string) []string {
	trimmedTarget := strings.TrimSpace(targetURL)
	if trimmedTarget == "" {
		trimmedTarget = grokSignInURL
	}
	args := []string{
		fmt.Sprintf("--user-data-dir=%s", strings.TrimSpace(profileDir)),
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
		"--no-first-run",
		"--no-default-browser-check",
		"--new-window",
	}
	if goos == "linux" {
		args = append(args, "--disable-dev-shm-usage")
	}
	if trimmedProxy := strings.TrimSpace(proxyURL); trimmedProxy != "" {
		args = append(args, fmt.Sprintf("--proxy-server=%s", trimmedProxy))
	}
	args = append(args, trimmedTarget)
	return args
}

// isGrokSignInTargetURL 判断标签页是否停留在 accounts.x.ai 登录/验证阶段。
func isGrokSignInTargetURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "accounts.x.ai" || strings.HasSuffix(host, ".accounts.x.ai")
}

// isGrokAuthenticatedTargetURL 判断标签页是否已离开 accounts.x.ai 并跳转到 grok.com 或 x.ai 已认证页面。
func isGrokAuthenticatedTargetURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "accounts.x.ai" || strings.HasSuffix(host, ".accounts.x.ai") {
		return false
	}
	path := strings.ToLower(strings.TrimRight(u.Path, "/"))
	isAuthPath := strings.HasPrefix(path, "/sign-in") ||
		strings.HasPrefix(path, "/signin") ||
		strings.HasPrefix(path, "/login") ||
		strings.HasPrefix(path, "/sign-up") ||
		strings.HasPrefix(path, "/signup") ||
		strings.HasPrefix(path, "/reset-password") ||
		strings.HasPrefix(path, "/verify")
	if isAuthPath {
		return false
	}
	if host == "grok.com" || strings.HasSuffix(host, ".grok.com") {
		return true
	}
	if (host == "x.ai" || strings.HasSuffix(host, ".x.ai")) && path != "" {
		return true
	}
	return false
}

func findGrokAuthenticatedTarget(targets []chromeDebugTarget) (chromeDebugTarget, bool) {
	for _, t := range targets {
		if t.Type == "page" && isGrokAuthenticatedTargetURL(t.URL) {
			return t, true
		}
	}
	return chromeDebugTarget{}, false
}

func findGrokSignInTarget(targets []chromeDebugTarget) (chromeDebugTarget, bool) {
	for _, t := range targets {
		if t.Type == "page" && isGrokSignInTargetURL(t.URL) {
			return t, true
		}
	}
	return chromeDebugTarget{}, false
}

func hasGrokSignInTarget(targets []chromeDebugTarget) bool {
	_, ok := findGrokSignInTarget(targets)
	return ok
}

type grokNativePollConfig struct {
	httpBase        string
	exitedCh        <-chan struct{}
	pollInterval    time.Duration
	settleDelay     time.Duration
	retryBackoff    time.Duration
	startupGrace    time.Duration
	card            GrokCardAccount
	disableAutofill bool
	autofillRunner  grokAutofillRunner
	fetchTargets    func(context.Context, string) ([]chromeDebugTarget, error)
	extractCookie   func(context.Context, string, string) (string, error)
	onPhase         func(phase string)
}

// waitGrokLoginViaHTTPTargets 通过 HTTP 轮询 /json/list 观察标签页状态：
// 在 accounts.x.ai 登录页可选启用纯 Go 隔离世界（Page.createIsolatedWorld + Runtime.evaluate）
// 静默填表（严禁发送 Runtime.enable / Console.enable / Network.enable），且绝不干预 Turnstile；
// 当标签页跳转到 grok.com / x.ai 已认证页面后先断开填表连接，再一次性提取 SSO Cookie。
func waitGrokLoginViaHTTPTargets(ctx context.Context, cfg grokNativePollConfig) (string, error) {
	if cfg.pollInterval <= 0 {
		cfg.pollInterval = time.Second
	}
	if cfg.settleDelay < 0 {
		cfg.settleDelay = 0
	}
	if cfg.retryBackoff <= 0 {
		cfg.retryBackoff = 3 * time.Second
	}
	if cfg.startupGrace <= 0 {
		cfg.startupGrace = 15 * time.Second
	}
	if cfg.fetchTargets == nil {
		cfg.fetchTargets = fetchChromeDebugTargetList
	}
	if cfg.extractCookie == nil {
		cfg.extractCookie = func(c context.Context, base, tabID string) (string, error) {
			return extractGrokCookieOnceFromDebugEndpoint(c, base, tabID, true)
		}
	}

	var autofill grokAutofillRunner
	if cfg.autofillRunner != nil {
		autofill = cfg.autofillRunner
	} else if !cfg.disableAutofill && hasGrokAutofillCredentials(cfg.card) {
		autofill = newGrokAutofillController(cfg.card, nil)
	}
	if autofill != nil {
		defer autofill.Close()
	}

	lastPhase := ""
	report := func(phase string) {
		if phase == "" || phase == lastPhase {
			return
		}
		lastPhase = phase
		if cfg.onPhase != nil {
			cfg.onPhase(phase)
		}
	}

	startupDeadline := time.Now().Add(cfg.startupGrace)
	debugPortReady := false
	sawLoginPage := false
	consecutiveFetchErrors := 0
	var lastExtractAttempt time.Time

	checkOnce := func() (cookie string, done bool, err error) {
		if ctx.Err() != nil {
			return "", true, ctx.Err()
		}

		processExited := false
		if cfg.exitedCh != nil {
			select {
			case <-cfg.exitedCh:
				processExited = true
			default:
			}
		}

		targets, fetchErr := cfg.fetchTargets(ctx, cfg.httpBase)
		if fetchErr != nil {
			if ctx.Err() != nil {
				return "", true, ctx.Err()
			}
			if processExited {
				return "", true, errors.New("Chrome 浏览器窗口已关闭，Grok 登录已取消")
			}
			if !debugPortReady {
				if time.Now().After(startupDeadline) {
					return "", true, errors.New("Chrome 已启动但调试端口未就绪，请检查本机 Chrome 是否正常")
				}
				return "", false, nil
			}
			consecutiveFetchErrors++
			if consecutiveFetchErrors >= 3 {
				return "", true, errors.New("Chrome 浏览器窗口已关闭，Grok 登录已取消")
			}
			return "", false, nil
		}

		debugPortReady = true
		consecutiveFetchErrors = 0

		if targetTab, ok := findGrokAuthenticatedTarget(targets); ok {
			if autofill != nil {
				autofill.Disconnect()
			}
			if !lastExtractAttempt.IsZero() && time.Since(lastExtractAttempt) < cfg.retryBackoff {
				return "", false, nil
			}
			report("wait_session_token")
			if cfg.settleDelay > 0 {
				timer := time.NewTimer(cfg.settleDelay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return "", true, ctx.Err()
				case <-timer.C:
				}
			}
			extracted, extractErr := cfg.extractCookie(ctx, cfg.httpBase, targetTab.ID)
			if extractErr == nil && strings.TrimSpace(extracted) != "" {
				return strings.TrimSpace(extracted), true, nil
			}
			lastExtractAttempt = time.Now()
			if sawLoginPage {
				report("waiting_challenge")
			}
			return "", false, nil
		}

		if signInTab, ok := findGrokSignInTarget(targets); ok {
			firstSignInSeen := !sawLoginPage
			sawLoginPage = true
			if autofill != nil && strings.TrimSpace(signInTab.WebSocketDebuggerURL) != "" {
				if stepErr := autofill.Step(ctx, signInTab, report); stepErr != nil && lastPhase == "" {
					report("waiting_challenge")
				}
			} else if firstSignInSeen {
				report("waiting_challenge")
			}
		}
		return "", false, nil
	}

	if cookie, done, err := checkOnce(); done {
		return cookie, err
	}

	ticker := time.NewTicker(cfg.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-cfg.exitedCh:
			if cookie, done, err := checkOnce(); done {
				return cookie, err
			}
		case <-ticker.C:
			if cookie, done, err := checkOnce(); done {
				return cookie, err
			}
		}
	}
}

// extractGrokCookieOnceFromDebugEndpoint 在用户完成登录后一次性附着远程调试端口提取 sso / sso-rw Cookie，
// 提取后立即断开（并按 closeBrowser 参数优雅关闭浏览器以落盘持久化 Profile）。
func extractGrokCookieOnceFromDebugEndpoint(ctx context.Context, httpBase, targetID string, closeBrowser bool) (string, error) {
	wsURL, err := fetchChromeDebugVersionWS(ctx, httpBase)
	if err != nil {
		return "", err
	}
	return extractGrokCookieOnceFromWS(ctx, wsURL, targetID, closeBrowser)
}

func extractGrokCookieOnceFromWS(ctx context.Context, wsURL, targetID string, closeBrowser bool) (string, error) {
	extractCtx, extractCancel := context.WithTimeout(ctx, 15*time.Second)
	defer extractCancel()

	allocCtx, allocCancel := remote.NewAllocator(extractCtx, wsURL)
	defer allocCancel()

	var ctxOpts []chromedp.ContextOption
	if strings.TrimSpace(targetID) != "" {
		ctxOpts = append(ctxOpts,
			chromedp.WithTargetID(target.ID(strings.TrimSpace(targetID))),
			chromedp.WithDetachOnCancel(),
		)
	}
	tabCtx, tabCancel := chromedp.NewContext(allocCtx, ctxOpts...)
	defer tabCancel()

	cookie := extractGrokSSOCookie(tabCtx)
	if cookie == "" {
		return "", errors.New("未提取到 Grok SSO Cookie")
	}
	if closeBrowser {
		_, _ = chromedp.Call(tabCtx, browser.Close, cdp.Empty{})
	}
	return cookie, nil
}

func loginGrokCard(ctx context.Context, card GrokCardAccount, options GrokLoginOptions) (string, error) {
	if options.Headless {
		return "", errors.New(grokHeadlessRejectedMessage)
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

	proxyURL := resolveGrokLoginProxy(card, options)
	profileDir := resolveGrokLoginProfileDir(options, card)
	unlock := acquireGrokProfileLock(profileDir)
	defer unlock()

	if err := os.MkdirAll(profileDir, 0755); err != nil {
		return "", fmt.Errorf("创建持久化浏览器目录失败: %w", err)
	}

	debugPort, err := allocateLoopbackPort()
	if err != nil {
		return "", err
	}

	args := buildGrokNativeChromeArgs(profileDir, debugPort, proxyURL, grokSignInURL)
	log.Printf("[grok-login] launching native chrome=%s port=%d profile=%s proxy_bound=%t", options.BrowserPath, debugPort, profileDir, proxyURL != "")

	reportPhase := func(phase string) {
		if options.OnPhase != nil {
			options.OnPhase(card.Email, phase, KamiPhaseLabel(phase))
		}
	}
	reportPhase("open_login")

	waitFn, killFn, err := startPersistentVisibleChromeProcess(options.BrowserPath, args)
	if err != nil {
		return "", fmt.Errorf("启动原生 Chrome 浏览器失败: %w", err)
	}

	exitedCh := make(chan struct{})
	go func() {
		waitFn()
		close(exitedCh)
	}()
	defer func() {
		select {
		case <-exitedCh:
			return
		case <-time.After(1500 * time.Millisecond):
			killFn()
			<-exitedCh
		}
	}()

	loginCtx, loginCancel := context.WithTimeout(ctx, options.Timeout)
	defer loginCancel()

	httpBase := fmt.Sprintf("http://127.0.0.1:%d", debugPort)
	cookie, err := waitGrokLoginViaHTTPTargets(loginCtx, grokNativePollConfig{
		httpBase:     httpBase,
		exitedCh:     exitedCh,
		pollInterval: time.Second,
		settleDelay:  1200 * time.Millisecond,
		retryBackoff: 3 * time.Second,
		startupGrace: 15 * time.Second,
		card:         card,
		onPhase:      reportPhase,
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("等待原生 Chrome 完成 Grok 登录超时 (%s)", options.Timeout)
		}
		return "", err
	}
	return cookie, nil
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
