package provider

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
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

func captureGrokChromedpCommandArgs(t *testing.T, opts []chromedp.ExecAllocatorOption) (string, []string) {
	t.Helper()
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Setenv("DISPLAY", ":99")
	}

	var capturedPath string
	var capturedArgs []string
	var cancelRun context.CancelFunc

	allOpts := make([]chromedp.ExecAllocatorOption, 0, len(opts)+1)
	allOpts = append(allOpts, opts...)
	allOpts = append(allOpts, chromedp.ModifyCmdFunc(func(cmd *exec.Cmd) {
		capturedPath = cmd.Path
		capturedArgs = append([]string(nil), cmd.Args...)
		if cancelRun != nil {
			cancelRun()
		}
	}))

	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), allOpts...)
	defer allocCancel()

	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	defer browserCancel()

	runCtx, cancel := context.WithCancel(browserCtx)
	cancelRun = cancel
	defer cancel()

	_ = chromedp.Do(runCtx)
	if len(capturedArgs) == 0 {
		t.Fatal("failed to capture chromedp command arguments")
	}
	return capturedPath, capturedArgs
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

func TestGrokLoginAllocatorOptionsHeaded(t *testing.T) {
	fakeChrome := filepath.Join(t.TempDir(), "chrome")
	customProfile := filepath.Join(t.TempDir(), "grok-profile")

	for _, goos := range []string{"windows", "darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			opts := buildGrokLoginAllocatorOptionsForOS(GrokLoginOptions{
				BrowserPath: fakeChrome,
				Headless:    false,
			}, "http://127.0.0.1:7890", goos)

			execPath, args := captureGrokChromedpCommandArgs(t, opts)
			if execPath != fakeChrome {
				t.Fatalf("execPath = %q, want %q", execPath, fakeChrome)
			}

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
			if os.Getuid() != 0 {
				forbidden = append(forbidden, "--no-sandbox")
			}
			for _, bad := range forbidden {
				if strings.Contains(joined, bad) {
					t.Fatalf("headed %s args unexpectedly contain %q: %v", goos, bad, args)
				}
			}

			for _, required := range []string{
				"--no-first-run",
				"--no-default-browser-check",
				"--window-size=1280,800",
				"--start-maximized",
				"--proxy-server=http://127.0.0.1:7890",
			} {
				if !hasArgExact(args, required) {
					t.Fatalf("headed %s args missing %q: %v", goos, required, args)
				}
			}
			if !hasArgPrefix(args, "--user-data-dir=") {
				t.Fatalf("headed %s args missing non-incognito --user-data-dir: %v", goos, args)
			}

			hasDevShm := hasArgExact(args, "--disable-dev-shm-usage")
			if goos == "linux" && !hasDevShm {
				t.Fatalf("headed linux args missing --disable-dev-shm-usage: %v", args)
			}
			if goos != "linux" && hasDevShm {
				t.Fatalf("headed %s args should not include --disable-dev-shm-usage: %v", goos, args)
			}
		})
	}

	t.Run("custom_user_data_dir_and_no_proxy", func(t *testing.T) {
		opts := buildGrokLoginAllocatorOptions(GrokLoginOptions{
			BrowserPath: fakeChrome,
			UserDataDir: customProfile,
			Headless:    false,
		}, "")
		_, args := captureGrokChromedpCommandArgs(t, opts)
		if !hasArgExact(args, "--user-data-dir="+customProfile) {
			t.Fatalf("expected custom --user-data-dir=%s, got %v", customProfile, args)
		}
		if hasArgPrefix(args, "--proxy-server=") {
			t.Fatalf("unexpected --proxy-server when proxy is empty: %v", args)
		}
	})
}

func TestGrokLoginAllocatorOptionsHeadless(t *testing.T) {
	fakeChrome := filepath.Join(t.TempDir(), "chrome")
	opts := buildGrokLoginAllocatorOptionsForOS(GrokLoginOptions{
		BrowserPath: fakeChrome,
		Headless:    true,
	}, "", "windows")

	_, args := captureGrokChromedpCommandArgs(t, opts)
	if !hasArgExact(args, "--headless=new") {
		t.Fatalf("expected --headless=new in headless args: %v", args)
	}
	if hasArgExact(args, "--start-maximized") {
		t.Fatalf("headless args should not include --start-maximized: %v", args)
	}
	joined := strings.Join(args, " ")
	for _, forbidden := range []string{
		"Chrome/133.0.0.0",
		"--user-agent",
		"--enable-automation",
		"--excludeSwitches",
		"--disable-blink-features",
		"--incognito",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("headless args unexpectedly contain %q: %v", forbidden, args)
		}
	}
}

func TestGrokPostSubmitErrorClassification(t *testing.T) {
	turnstileCases := []string{
		"Complete the verification challenge",
		"Verification failed. Please refresh the page and try again.",
		"Verify you are human",
		"验证失败",
		"故障排除",
		"验证失败\n故障排除\n验证失败。请刷新页面并重试。",
		"请完成人机验证后再继续",
	}
	for _, text := range turnstileCases {
		err := classifyGrokPostSubmitError(text)
		if err == nil {
			t.Fatalf("expected Turnstile error for %q, got nil", text)
		}
		if !isGrokTurnstileError(err) {
			t.Fatalf("expected isGrokTurnstileError=true for %q, got %v", text, err)
		}
	}

	credentialCases := []string{
		"Invalid email or password",
		"Incorrect password",
		"邮箱或密码错误",
		"密码不正确，请重试",
		// Credential error must take precedence even if Turnstile widget text is also visible on page.
		"Invalid email or password\n故障排除\nComplete the verification challenge",
	}
	for _, text := range credentialCases {
		err := classifyGrokPostSubmitError(text)
		if err == nil {
			t.Fatalf("expected credential error for %q, got nil", text)
		}
		if isGrokTurnstileError(err) {
			t.Fatalf("credential error %q misclassified as Turnstile error: %v", text, err)
		}
		if err.Error() != "邮箱或密码错误" {
			t.Fatalf("credential error for %q = %q, want %q", text, err.Error(), "邮箱或密码错误")
		}
	}

	bannedCases := []string{
		"Your account has been deactivated",
		"This account is permanently banned",
		"该账号已被封禁",
		"账户已被停用\n验证失败",
	}
	for _, text := range bannedCases {
		err := classifyGrokPostSubmitError(text)
		if err == nil {
			t.Fatalf("expected banned error for %q, got nil", text)
		}
		if isGrokTurnstileError(err) {
			t.Fatalf("banned error %q misclassified as Turnstile error: %v", text, err)
		}
		if !strings.Contains(err.Error(), "account_deactivated") {
			t.Fatalf("banned error for %q = %q, want account_deactivated", text, err.Error())
		}
	}

	benignCases := []string{
		"",
		"Sign in to xAI\nEmail\nPassword\nForgot password?\nContinue",
		"登录 xAI\n邮箱\n密码\n忘记密码？\n登录",
	}
	for _, text := range benignCases {
		if err := classifyGrokPostSubmitError(text); err != nil {
			t.Fatalf("expected nil error for benign page text %q, got %v", text, err)
		}
	}
}

func TestGrokTurnstilePollDecisions(t *testing.T) {
	// Turnstile still active without token -> keep waiting
	action, streak, err := evaluateGrokTurnstilePoll(grokLoginPageState{
		Present:    true,
		Token:      "",
		ReadyState: "complete",
	}, 2)
	if action != grokTurnstileWaitContinue || streak != 0 || err != nil {
		t.Fatalf("active turnstile: got (%v, %d, %v), want (continue, 0, nil)", action, streak, err)
	}

	// Turnstile failure prompt in Chinese -> keep waiting even if widget momentarily absent
	action, streak, err = evaluateGrokTurnstilePoll(grokLoginPageState{
		Present:    false,
		ReadyState: "complete",
		BodyText:   "验证失败。请刷新页面并重试。\n故障排除",
	}, 2)
	if action != grokTurnstileWaitContinue || streak != 0 || err != nil {
		t.Fatalf("turnstile retry prompt: got (%v, %d, %v), want (continue, 0, nil)", action, streak, err)
	}

	// Page reloading -> keep waiting and reset absent streak
	action, streak, err = evaluateGrokTurnstilePoll(grokLoginPageState{
		Present:    false,
		ReadyState: "loading",
	}, 2)
	if action != grokTurnstileWaitContinue || streak != 0 || err != nil {
		t.Fatalf("reloading page: got (%v, %d, %v), want (continue, 0, nil)", action, streak, err)
	}

	// Turnstile token populated -> resolved
	action, _, err = evaluateGrokTurnstilePoll(grokLoginPageState{
		Present:    true,
		Token:      "0.valid-turnstile-token",
		ReadyState: "complete",
	}, 0)
	if action != grokTurnstileWaitResolved || err != nil {
		t.Fatalf("resolved token: got (%v, %v), want (resolved, nil)", action, err)
	}

	// User manually submitted and reached OTP -> resolved
	action, _, err = evaluateGrokTurnstilePoll(grokLoginPageState{
		Present:    false,
		HasOTP:     true,
		ReadyState: "complete",
	}, 0)
	if action != grokTurnstileWaitResolved || err != nil {
		t.Fatalf("otp reached: got (%v, %v), want (resolved, nil)", action, err)
	}

	// Absent on stable complete page requires 3 consecutive ticks to resolve
	streak = 0
	for i := 1; i <= 2; i++ {
		action, streak, err = evaluateGrokTurnstilePoll(grokLoginPageState{
			Present:    false,
			ReadyState: "complete",
		}, streak)
		if action != grokTurnstileWaitContinue || streak != i || err != nil {
			t.Fatalf("absent tick %d: got (%v, %d, %v), want (continue, %d, nil)", i, action, streak, err, i)
		}
	}
	action, streak, err = evaluateGrokTurnstilePoll(grokLoginPageState{
		Present:    false,
		ReadyState: "complete",
	}, streak)
	if action != grokTurnstileWaitResolved || streak != 3 || err != nil {
		t.Fatalf("absent tick 3: got (%v, %d, %v), want (resolved, 3, nil)", action, streak, err)
	}

	// Wrong password -> immediate fatal error
	action, _, err = evaluateGrokTurnstilePoll(grokLoginPageState{
		Present:    true,
		ReadyState: "complete",
		BodyText:   "Invalid email or password",
	}, 0)
	if action != grokTurnstileWaitFatal || err == nil || err.Error() != "邮箱或密码错误" {
		t.Fatalf("wrong password: got (%v, %v), want (fatal, 邮箱或密码错误)", action, err)
	}
}


