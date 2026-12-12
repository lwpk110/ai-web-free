package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-web-free/internal/config"
)

func TestParseGrokCardLine(t *testing.T) {
	card, err := ParseGrokCardLine("user@example.com|pass-word|sso=old; sso-rw=old-rw", 3)
	if err != nil {
		t.Fatal(err)
	}
	if card.Email != "user@example.com" || card.Password != "pass-word" || card.TOTPSecret != "" {
		t.Fatalf("unexpected card: %+v", card)
	}
	if card.OldCookie != "sso=old; sso-rw=old-rw" {
		t.Fatalf("unexpected old cookie: %q", card.OldCookie)
	}
}

func TestDetectGrokCredentialLine(t *testing.T) {
	cases := []struct {
		line string
		kind string
	}{
		{"user@example.com|password|JBSWY3DPEHPK3PXP", "kami"},
		{"user@example.com----password----JBSWY3DPEHPK3PXP", "kami"},
		{"user@example.com----sso=old; sso-rw=old-rw", "cookie"},
		{"sso=pure; sso-rw=pure-rw", "cookie"},
	}
	for _, tc := range cases {
		kind, card, err := DetectGrokCredentialLine(tc.line)
		if err != nil {
			t.Fatalf("detect %q failed: %v", tc.line, err)
		}
		if kind != tc.kind {
			t.Fatalf("detect %q kind = %q, want %q", tc.line, kind, tc.kind)
		}
		if kind == "kami" && card.Email == "" {
			t.Fatalf("detect %q did not return card data", tc.line)
		}
	}
	if _, _, err := DetectGrokCredentialLine("not-a-grok-credential"); err == nil {
		t.Fatal("expected unsupported credential to fail")
	}
}

func TestParseGrokCardLineWithProxy(t *testing.T) {
	card, err := ParseGrokCardLine("user@example.com----pass-word----JBSWY3DPEHPK3PXP----http://127.0.0.1:7890", 1)
	if err != nil {
		t.Fatal(err)
	}
	if card.TOTPSecret != "JBSWY3DPEHPK3PXP" || card.Proxy != "http://127.0.0.1:7890" || card.OldCookie != "" {
		t.Fatalf("unexpected card: %+v", card)
	}
}

func TestParseGrokCardLineWithLegacyJWT(t *testing.T) {
	token := "eyJhbGciOiJIUzI1NiJ9.eyJzZXNzaW9uX2lkIjoiMTIzNDU2Nzg5MCJ9.c2lnbmF0dXJl"
	card, err := ParseGrokCardLine("user@example.com|password123|"+token, 1)
	if err != nil {
		t.Fatal(err)
	}
	expectedCookie := "sso=" + token + "; sso-rw=" + token
	if card.LegacyToken != token || card.TOTPSecret != "" || card.OldCookie != expectedCookie {
		t.Fatalf("unexpected legacy JWT card: %+v", card)
	}
}

func TestParseGrokCardLineRejectsInvalid(t *testing.T) {
	if _, err := ParseGrokCardLine("user@example.com|password", 7); err == nil {
		t.Fatal("expected error")
	}
	if _, err := ParseGrokCardLine("user@example.com|password|short", 8); err == nil {
		t.Fatal("expected invalid TOTP error")
	}
}

func TestParseGrokCardFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards.txt")
	content := "# comment\n\na@example.com|password1|JBSWY3DPEHPK3PXP\nb@example.com----password2----JBSWY3DPEHPK3PXP\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	cards, err := ParseGrokCardFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 2 || cards[0].LineNo != 3 || cards[1].Email != "b@example.com" {
		t.Fatalf("unexpected cards: %+v", cards)
	}
}

func TestParseGrokCardFileWithHeadersAndLegacyJWT(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cards_with_header.txt")
	content := `=== 使用说明 ===
批量提取工具： https://example.com 密码:xyz

=== 卡密内容 ===
user1@example.com|pass1|eyJhbGciOiJIUzI1NiJ9.eyJzZXNzaW9uX2lkIjoiMTIzIn0.X2E9cw5QUAA6QspOIz7qOPEB3b12i0stW91+bA==
user2@example.com----pass2----JBSWY3DPEHPK3PXP
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	cards, err := ParseGrokCardFile(path)
	if err != nil {
		t.Fatalf("expected file to parse cleanly with headers: %v", err)
	}
	if len(cards) != 2 {
		t.Fatalf("expected 2 cards, got %d", len(cards))
	}
	if cards[0].Email != "user1@example.com" || cards[0].LegacyToken == "" || cards[0].TOTPSecret != "" {
		t.Fatalf("unexpected card 0: %+v", cards[0])
	}
	if cards[1].Email != "user2@example.com" || cards[1].TOTPSecret != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("unexpected card 1: %+v", cards[1])
	}
}

func TestFilterGrokCardAccounts(t *testing.T) {
	cards := []GrokCardAccount{
		{Email: "alpha@example.com"},
		{Email: "beta@example.com"},
		{Email: "gamma@example.com"},
	}
	if filtered := FilterGrokCardAccounts(cards, "missing", 0); len(filtered) != 0 {
		t.Fatalf("expected no matches, got %+v", filtered)
	}
	if filtered := FilterGrokCardAccounts(cards, "", 2); len(filtered) != 2 || filtered[1].Email != "beta@example.com" {
		t.Fatalf("unexpected filtered cards: %+v", filtered)
	}
}

func TestFormatGrokSSOCookie(t *testing.T) {
	cookie := FormatGrokSSOCookie(map[string]string{"sso-rw": "rw", "sso": "ro"})
	if cookie != "sso=ro; sso-rw=rw" {
		t.Fatalf("unexpected cookie: %q", cookie)
	}
}

func TestGrokCookieDomainAllowed(t *testing.T) {
	for _, domain := range []string{"grok.com", ".grok.com", "x.ai", "accounts.x.ai"} {
		if !grokCookieDomainAllowed(domain) {
			t.Fatalf("expected domain %q to be allowed", domain)
		}
	}
	if grokCookieDomainAllowed("example.com") {
		t.Fatal("expected unrelated domain to be rejected")
	}
}

func TestWriteGrokCookieOutputAndMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sso.txt")
	if err := os.WriteFile(path, []byte("old@example.com----sso=old\n"), 0600); err != nil {
		t.Fatal(err)
	}

	results := []GrokLoginResult{
		{Email: "old@example.com", Error: "expired"},
		{Email: "new@example.com", OK: true, Cookie: "sso=fresh"},
	}
	written, err := WriteGrokCookieOutput(path, results, true)
	if err != nil {
		t.Fatal(err)
	}
	if written != 2 {
		t.Fatalf("expected 2 entries, got %d", written)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 2 || lines[0] != "new@example.com----sso=fresh" || lines[1] != "old@example.com----sso=old" {
		t.Fatalf("unexpected output: %q", lines)
	}
}

func TestWriteGrokCookieOutputCreatesParent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "sso.txt")
	results := []GrokLoginResult{{Email: "user@example.com", OK: true, Cookie: "sso=value"}}
	written, err := WriteGrokCookieOutput(path, results, false)
	if err != nil || written != 1 {
		t.Fatalf("write=%d err=%v", written, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("unexpected file mode: %v", info.Mode().Perm())
	}
}

func TestResolveChromeExecutableAndAutoDetectProxy(t *testing.T) {
	exe, err := ResolveChromeExecutable()
	if err != nil {
		t.Logf("ResolveChromeExecutable returned err: %v", err)
	} else {
		t.Logf("ResolveChromeExecutable found browser: %s", exe)
		if !strings.Contains(strings.ToLower(exe), "chrome") &&
			!strings.Contains(strings.ToLower(exe), "edge") &&
			!strings.Contains(strings.ToLower(exe), "chromium") &&
			!strings.Contains(strings.ToLower(exe), "brave") {
			t.Fatalf("unexpected browser executable: %s", exe)
		}
	}

	proxy := AutoDetectProxy()
	t.Logf("AutoDetectProxy: %s", proxy)
}

func hasArgExact(args []string, target string) bool {
	for _, arg := range args {
		if arg == target {
			return true
		}
	}
	return false
}

func hasArgPrefix(args []string, prefix string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}

func TestGrokNativeChromeArgsBuilder(t *testing.T) {
	profileDir := filepath.Join(t.TempDir(), "grok-profile")

	for _, goos := range []string{"windows", "darwin", "linux"} {
		t.Run(goos+"_with_proxy", func(t *testing.T) {
			args := buildGrokNativeChromeArgsForOS(profileDir, 45678, "http://127.0.0.1:7890", grokSignInURL, goos)

			joined := strings.Join(args, " ")
			forbidden := []string{
				"Chrome/133.0.0.0",
				"--user-agent",
				"--enable-automation",
				"--excludeSwitches",
				"--disable-blink-features",
				"--incognito",
				"--headless",
				"--lang=",
			}
			for _, bad := range forbidden {
				if strings.Contains(joined, bad) {
					t.Fatalf("native %s args unexpectedly contain %q: %v", goos, bad, args)
				}
			}

			for _, required := range []string{
				"--user-data-dir=" + profileDir,
				"--remote-debugging-port=45678",
				"--no-first-run",
				"--no-default-browser-check",
				"--new-window",
				"--proxy-server=http://127.0.0.1:7890",
				grokSignInURL,
			} {
				if !hasArgExact(args, required) {
					t.Fatalf("native %s args missing %q: %v", goos, required, args)
				}
			}

			hasDevShm := hasArgExact(args, "--disable-dev-shm-usage")
			if goos == "linux" && !hasDevShm {
				t.Fatalf("native linux args missing --disable-dev-shm-usage: %v", args)
			}
			if goos != "linux" && hasDevShm {
				t.Fatalf("native %s args should not include --disable-dev-shm-usage: %v", goos, args)
			}
		})
	}

	t.Run("direct_without_proxy", func(t *testing.T) {
		args := buildGrokNativeChromeArgsForOS(profileDir, 45679, "", "", "windows")
		if hasArgPrefix(args, "--proxy-server=") {
			t.Fatalf("unexpected --proxy-server when proxy is empty: %v", args)
		}
		if !hasArgExact(args, grokSignInURL) {
			t.Fatalf("expected default sign-in URL %q in args: %v", grokSignInURL, args)
		}
	})
}

func TestResolveGrokLoginProfileDirAndProxy(t *testing.T) {
	tmpRoot := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpRoot, DataRoot: tmpRoot, Source: "test"})
	t.Cleanup(func() { config.SetRuntimePaths(prevPaths) })

	// Default per-account persistent directory under data/browser_profiles/grok/<sanitized>
	dir := resolveGrokLoginProfileDir(GrokLoginOptions{AccountID: "grok-user@example.com"}, GrokCardAccount{Email: "user@example.com"})
	wantSuffix := filepath.Join("data", "browser_profiles", "grok", "grok-user_example_com")
	if !strings.HasSuffix(dir, wantSuffix) {
		t.Fatalf("profile dir = %q, want suffix %q", dir, wantSuffix)
	}

	// Custom UserDataDir override
	custom := filepath.Join(tmpRoot, "custom-profile")
	if got := resolveGrokLoginProfileDir(GrokLoginOptions{UserDataDir: custom}, GrokCardAccount{}); got != filepath.Clean(custom) {
		t.Fatalf("custom profile dir = %q, want %q", got, custom)
	}

	// SkipProxy=true ignores both card.Proxy and options.ProxyURL
	if got := resolveGrokLoginProxy(GrokCardAccount{Proxy: "http://127.0.0.1:7890"}, GrokLoginOptions{ProxyURL: "http://127.0.0.1:8888", SkipProxy: true}); got != "" {
		t.Fatalf("expected empty proxy when SkipProxy=true, got %q", got)
	}
	if got := resolveGrokLoginProxy(GrokCardAccount{Proxy: "http://127.0.0.1:7890"}, GrokLoginOptions{ProxyURL: "http://127.0.0.1:8888"}); got != "http://127.0.0.1:7890" {
		t.Fatalf("expected card proxy precedence, got %q", got)
	}
}

func TestGrokLoginRejectsHeadlessMode(t *testing.T) {
	results, err := RunGrokCardLogin(context.Background(), []GrokCardAccount{{Email: "u@example.com", Password: "pw"}}, GrokLoginOptions{
		Headless: true,
	})
	if err != nil {
		t.Fatalf("unexpected top-level error: %v", err)
	}
	if len(results) != 1 || results[0].OK || results[0].Error != grokHeadlessRejectedMessage {
		t.Fatalf("expected clear headless rejection, got %+v", results)
	}
}

func TestIsGrokAuthenticatedTargetURL(t *testing.T) {
	cases := []struct {
		url        string
		wantAuth   bool
		wantSignIn bool
	}{
		{"https://accounts.x.ai/sign-in?redirect=grok-com&email=true", false, true},
		{"https://accounts.x.ai/sign-in?redirect=account&return_to=%2F", false, true},
		{"https://accounts.x.ai/signin", false, true},
		{"https://accounts.x.ai/login", false, true},
		{"https://accounts.x.ai/sign-up", false, true},
		{"https://accounts.x.ai/signup", false, true},
		{"https://accounts.x.ai/reset-password", false, true},
		{"https://accounts.x.ai/verify", false, true},
		{"https://accounts.x.ai/oauth2/authorize?client_id=grok", false, true},
		{"https://accounts.x.ai/account", true, false},
		{"https://accounts.x.ai/", true, false},
		{"https://challenges.cloudflare.com/turnstile", false, false},
		{"about:blank", false, false},
		{"chrome://newtab/", false, false},
		{"https://grok.com/sign-in", false, false},
		{"https://grok.com/login", false, false},
		{"https://grok.com/", true, false},
		{"https://grok.com/c/abc-123", true, false},
		{"https://grok.com/?referrer=accounts", true, false},
		{"https://x.ai/", true, false},
		{"https://x.ai/account", true, false},
		{"https://console.x.ai/team", true, false},
	}
	for _, tc := range cases {
		if got := isGrokAuthenticatedTargetURL(tc.url); got != tc.wantAuth {
			t.Errorf("isGrokAuthenticatedTargetURL(%q) = %v, want %v", tc.url, got, tc.wantAuth)
		}
		if got := isGrokSignInTargetURL(tc.url); got != tc.wantSignIn {
			t.Errorf("isGrokSignInTargetURL(%q) = %v, want %v", tc.url, got, tc.wantSignIn)
		}
	}
}

func TestWaitGrokLoginViaHTTPTargetsStaysDetachedOnAccountsXAI(t *testing.T) {
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/list" {
			t.Errorf("unexpected HTTP path during polling: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		cur := step.Add(1)
		var tabs []chromeDebugTarget
		switch {
		case cur <= 2:
			tabs = []chromeDebugTarget{
				{ID: "tab-1", Type: "page", URL: "https://accounts.x.ai/sign-in?redirect=grok-com&email=true"},
			}
		case cur == 3:
			tabs = []chromeDebugTarget{
				{ID: "tab-1", Type: "page", URL: "https://accounts.x.ai/verify"},
			}
		default:
			tabs = []chromeDebugTarget{
				{ID: "tab-1", Type: "page", URL: "https://grok.com/"},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(tabs)
	}))
	defer srv.Close()

	var extractCalls atomic.Int32
	var extractedTabID string
	var phases []string

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cookie, err := waitGrokLoginViaHTTPTargets(ctx, grokNativePollConfig{
		httpBase:     srv.URL,
		pollInterval: 15 * time.Millisecond,
		settleDelay:  5 * time.Millisecond,
		startupGrace: 2 * time.Second,
		extractCookie: func(_ context.Context, base, tabID string) (string, error) {
			if step.Load() < 4 {
				t.Errorf("extractCookie called prematurely at step %d while still on accounts.x.ai", step.Load())
			}
			extractCalls.Add(1)
			extractedTabID = tabID
			if base != srv.URL {
				t.Errorf("extractCookie base = %q, want %q", base, srv.URL)
			}
			return "sso=fresh_sso_token; sso-rw=fresh_rw_token", nil
		},
		onPhase: func(phase string) {
			phases = append(phases, phase)
		},
	})
	if err != nil {
		t.Fatalf("waitGrokLoginViaHTTPTargets failed: %v", err)
	}
	if cookie != "sso=fresh_sso_token; sso-rw=fresh_rw_token" {
		t.Fatalf("unexpected cookie: %q", cookie)
	}
	if extractCalls.Load() != 1 || extractedTabID != "tab-1" {
		t.Fatalf("expected single extraction on tab-1, got calls=%d tab=%q", extractCalls.Load(), extractedTabID)
	}
	joinedPhases := strings.Join(phases, ",")
	if !strings.Contains(joinedPhases, "waiting_challenge") || !strings.Contains(joinedPhases, "wait_session_token") {
		t.Fatalf("expected waiting_challenge and wait_session_token phases, got %v", phases)
	}
}

func TestWaitGrokLoginViaHTTPTargetsHandlesBrowserExitAndTimeout(t *testing.T) {
	t.Run("browser_closed_by_user", func(t *testing.T) {
		exited := make(chan struct{})
		close(exited)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		_, err := waitGrokLoginViaHTTPTargets(ctx, grokNativePollConfig{
			httpBase:     "http://127.0.0.1:1",
			exitedCh:     exited,
			pollInterval: 15 * time.Millisecond,
			fetchTargets: func(context.Context, string) ([]chromeDebugTarget, error) {
				return nil, errors.New("connection refused")
			},
		})
		if err == nil || !strings.Contains(err.Error(), "已关闭") {
			t.Fatalf("expected browser-closed error, got %v", err)
		}
	})

	t.Run("timeout_while_on_accounts_x_ai", func(t *testing.T) {
		var extractCalls atomic.Int32
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()

		_, err := waitGrokLoginViaHTTPTargets(ctx, grokNativePollConfig{
			httpBase:     "http://127.0.0.1:9222",
			pollInterval: 15 * time.Millisecond,
			fetchTargets: func(context.Context, string) ([]chromeDebugTarget, error) {
				return []chromeDebugTarget{
					{ID: "tab-login", Type: "page", URL: grokSignInURL},
				}, nil
			},
			extractCookie: func(context.Context, string, string) (string, error) {
				extractCalls.Add(1)
				return "", nil
			},
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		if extractCalls.Load() != 0 {
			t.Fatalf("expected zero CDP extraction calls while on accounts.x.ai, got %d", extractCalls.Load())
		}
	})
}

func TestGrokExtractSSOCookieFromRawCookies(t *testing.T) {
	now := time.Unix(1750000000, 0)
	cookies := []rawCDPCookie{
		{Name: "sso", Value: "expired-token", Domain: ".x.ai", Expires: float64(now.Add(-time.Hour).Unix())},
		{Name: "sso", Value: "unrelated-domain", Domain: "example.com", Expires: float64(now.Add(time.Hour).Unix())},
		{Name: "sso", Value: "older-valid", Domain: ".x.ai", Expires: float64(now.Add(time.Hour).Unix())},
		{Name: "sso", Value: "newer-valid", Domain: ".grok.com", Expires: float64(now.Add(24 * time.Hour).Unix())},
		{Name: "sso-rw", Value: "session-rw", Domain: "accounts.x.ai", Expires: -1},
	}
	got := extractGrokSSOCookieFromRawCookies(cookies, now)
	want := "sso=newer-valid; sso-rw=session-rw"
	if got != want {
		t.Fatalf("extractGrokSSOCookieFromRawCookies = %q, want %q", got, want)
	}
}

func TestGrokWaitLoginAutoExtractsOnAccountsXAIAccountWithoutGrokCom(t *testing.T) {
	var listCalls atomic.Int32
	var browserClosed atomic.Int32
	futureExp := float64(time.Now().Add(24 * time.Hour).Unix())

	srv := newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		switch cmd.Method {
		case "Storage.getCookies":
			if listCalls.Load() < 3 {
				return map[string]interface{}{"cookies": []rawCDPCookie{}}, nil
			}
			return map[string]interface{}{
				"cookies": []rawCDPCookie{
					{Name: "sso", Value: "acct-sso-token", Domain: ".x.ai", Expires: futureExp},
					{Name: "sso-rw", Value: "acct-rw-token", Domain: ".x.ai", Expires: futureExp},
				},
			}, nil
		case "Browser.close":
			browserClosed.Add(1)
			return map[string]interface{}{}, nil
		default:
			return map[string]interface{}{}, nil
		}
	}, func() []chromeDebugTarget {
		n := listCalls.Add(1)
		if n < 3 {
			return []chromeDebugTarget{
				{ID: "tab-acct", Type: "page", URL: "https://accounts.x.ai/sign-in?redirect=account&return_to=%2F"},
			}
		}
		// Never navigates to grok.com — stays on accounts.x.ai/account.
		return []chromeDebugTarget{
			{ID: "tab-acct", Type: "page", URL: "https://accounts.x.ai/account"},
		}
	})

	var phases []string
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cookie, err := waitGrokLoginViaHTTPTargets(ctx, grokNativePollConfig{
		httpBase:            srv.server.URL,
		pollInterval:        15 * time.Millisecond,
		settleDelay:         5 * time.Millisecond,
		startupGrace:        2 * time.Second,
		cookieProbeInterval: 15 * time.Millisecond,
		disableAutofill:     true,
		onPhase: func(phase string) {
			phases = append(phases, phase)
		},
	})
	if err != nil {
		t.Fatalf("waitGrokLoginViaHTTPTargets failed: %v", err)
	}
	if cookie != "sso=acct-sso-token; sso-rw=acct-rw-token" {
		t.Fatalf("unexpected cookie: %q", cookie)
	}
	if browserClosed.Load() != 1 {
		t.Fatalf("expected Browser.close once, got %d", browserClosed.Load())
	}
	joined := strings.Join(phases, ",")
	if !strings.Contains(joined, "waiting_challenge") || !strings.Contains(joined, "wait_session_token") {
		t.Fatalf("expected waiting_challenge and wait_session_token phases, got %v", phases)
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokWaitLoginAutoExtractsNewCookieViaStorageWhileStillOnAccountsXAI(t *testing.T) {
	var storageCalls atomic.Int32
	var browserClosed atomic.Int32
	futureExp := float64(time.Now().Add(24 * time.Hour).Unix())

	srv := newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		switch cmd.Method {
		case "Storage.getCookies":
			n := storageCalls.Add(1)
			if n <= 2 {
				return map[string]interface{}{"cookies": []rawCDPCookie{}}, nil
			}
			return map[string]interface{}{
				"cookies": []rawCDPCookie{
					{Name: "sso", Value: "live-sso-jwt", Domain: ".x.ai", Expires: futureExp},
					{Name: "sso-rw", Value: "live-sso-rw-jwt", Domain: ".x.ai", Expires: futureExp},
				},
			}, nil
		case "Browser.close":
			browserClosed.Add(1)
			return map[string]interface{}{}, nil
		default:
			return map[string]interface{}{}, nil
		}
	}, func() []chromeDebugTarget {
		// Tab remains on accounts.x.ai sign-in URL the entire time (no redirect).
		return []chromeDebugTarget{
			{ID: "tab-signin", Type: "page", URL: "https://accounts.x.ai/sign-in?redirect=account&return_to=%2F"},
		}
	})

	var phases []string
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cookie, err := waitGrokLoginViaHTTPTargets(ctx, grokNativePollConfig{
		httpBase:            srv.server.URL,
		pollInterval:        15 * time.Millisecond,
		settleDelay:         5 * time.Millisecond,
		startupGrace:        2 * time.Second,
		cookieProbeInterval: 15 * time.Millisecond,
		disableAutofill:     true,
		onPhase: func(phase string) {
			phases = append(phases, phase)
		},
	})
	if err != nil {
		t.Fatalf("waitGrokLoginViaHTTPTargets failed: %v", err)
	}
	if cookie != "sso=live-sso-jwt; sso-rw=live-sso-rw-jwt" {
		t.Fatalf("unexpected cookie: %q", cookie)
	}
	if browserClosed.Load() != 1 {
		t.Fatalf("expected Browser.close once, got %d", browserClosed.Load())
	}
	if !strings.Contains(strings.Join(phases, ","), "wait_session_token") {
		t.Fatalf("expected wait_session_token phase, got %v", phases)
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokWaitLoginIgnoresStaleCookieOnSignInUntilNewCookieIssued(t *testing.T) {
	futureExp := float64(time.Now().Add(24 * time.Hour).Unix())

	t.Run("waits_until_stale_cookie_is_replaced", func(t *testing.T) {
		var storageCalls atomic.Int32
		var browserClosed atomic.Int32

		srv := newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
			switch cmd.Method {
			case "Storage.getCookies":
				n := storageCalls.Add(1)
				if n <= 3 {
					// Pre-existing stale cookie present from reused profile before user finishes login.
					return map[string]interface{}{
						"cookies": []rawCDPCookie{
							{Name: "sso", Value: "stale-old-sso", Domain: ".x.ai", Expires: futureExp},
							{Name: "sso-rw", Value: "stale-old-rw", Domain: ".x.ai", Expires: futureExp},
						},
					}, nil
				}
				// Fresh cookie issued after user completes login.
				return map[string]interface{}{
					"cookies": []rawCDPCookie{
						{Name: "sso", Value: "brand-new-sso", Domain: ".x.ai", Expires: futureExp},
						{Name: "sso-rw", Value: "brand-new-rw", Domain: ".x.ai", Expires: futureExp},
					},
				}, nil
			case "Browser.close":
				browserClosed.Add(1)
				return map[string]interface{}{}, nil
			default:
				return map[string]interface{}{}, nil
			}
		}, func() []chromeDebugTarget {
			return []chromeDebugTarget{
				{ID: "tab-stale", Type: "page", URL: "https://accounts.x.ai/sign-in?redirect=grok-com&email=true"},
			}
		})

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		cookie, err := waitGrokLoginViaHTTPTargets(ctx, grokNativePollConfig{
			httpBase:            srv.server.URL,
			pollInterval:        15 * time.Millisecond,
			settleDelay:         5 * time.Millisecond,
			startupGrace:        2 * time.Second,
			cookieProbeInterval: 15 * time.Millisecond,
			disableAutofill:     true,
		})
		if err != nil {
			t.Fatalf("waitGrokLoginViaHTTPTargets failed: %v", err)
		}
		if cookie != "sso=brand-new-sso; sso-rw=brand-new-rw" {
			t.Fatalf("expected fresh cookie, got %q", cookie)
		}
		if storageCalls.Load() < 4 {
			t.Fatalf("expected stale cookie to be ignored for first 3 probes, storageCalls=%d", storageCalls.Load())
		}
		if browserClosed.Load() != 1 {
			t.Fatalf("expected Browser.close once after fresh cookie, got %d", browserClosed.Load())
		}
		srv.assertZeroForbiddenMethods(t)
	})

	t.Run("never_accepts_unchanged_stale_cookie_before_timeout", func(t *testing.T) {
		var browserClosed atomic.Int32
		srv := newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
			switch cmd.Method {
			case "Storage.getCookies":
				return map[string]interface{}{
					"cookies": []rawCDPCookie{
						{Name: "sso", Value: "stale-never-refreshed", Domain: ".x.ai", Expires: futureExp},
						{Name: "sso-rw", Value: "stale-never-refreshed-rw", Domain: ".x.ai", Expires: futureExp},
					},
				}, nil
			case "Browser.close":
				browserClosed.Add(1)
				return map[string]interface{}{}, nil
			default:
				return map[string]interface{}{}, nil
			}
		}, func() []chromeDebugTarget {
			return []chromeDebugTarget{
				{ID: "tab-stale-timeout", Type: "page", URL: "https://accounts.x.ai/sign-in?redirect=account&return_to=%2F"},
			}
		})

		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()

		cookie, err := waitGrokLoginViaHTTPTargets(ctx, grokNativePollConfig{
			httpBase:            srv.server.URL,
			pollInterval:        15 * time.Millisecond,
			settleDelay:         5 * time.Millisecond,
			startupGrace:        2 * time.Second,
			cookieProbeInterval: 15 * time.Millisecond,
			disableAutofill:     true,
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded when only stale cookie exists, got cookie=%q err=%v", cookie, err)
		}
		if browserClosed.Load() != 0 {
			t.Fatalf("expected zero Browser.close calls for stale cookie, got %d", browserClosed.Load())
		}
		srv.assertZeroForbiddenMethods(t)
	})
}


