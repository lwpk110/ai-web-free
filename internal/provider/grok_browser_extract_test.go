package provider

import (
	"context"
	"errors"
	"strings"
	"testing"

	"ai-web-free/internal/accounts"
)

func TestGrokLoginTaskUseProxyFalseSkipsProxy(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"direct@example.com|pass123|JBSWY3DPEHPK3PXP|http://127.0.0.1:7890"}, false)
	p.grokLoginMu.Lock()
	p.grokLoginCooldown = 0
	p.grokLoginMu.Unlock()

	var capturedCard GrokCardAccount
	var capturedOpts GrokLoginOptions
	p.SetGrokLoginExecutor(func(_ context.Context, card GrokCardAccount, opts GrokLoginOptions) (string, error) {
		capturedCard = card
		capturedOpts = opts
		return "sso=direct_sso; sso-rw=direct_rw", nil
	}, 0)

	useProxy := false
	res, err := p.ExecuteAccountActionWithLoginOpts("grok-direct", "relogin", false, &useProxy, "")
	if err != nil {
		t.Fatalf("relogin action failed: %v", err)
	}
	if res["task_id"] == "" {
		t.Fatalf("expected task_id, got %+v", res)
	}
	task := waitForGrokLoginTask(t, p, 1)
	if task.Success != 1 || task.Failed != 0 {
		t.Fatalf("expected success task, got %+v", task)
	}
	if !capturedOpts.SkipProxy || capturedOpts.ProxyURL != "" || capturedCard.Proxy != "" {
		t.Fatalf("expected SkipProxy=true and empty proxy, got opts=%+v card.Proxy=%q", capturedOpts, capturedCard.Proxy)
	}
	if capturedOpts.AccountID != "grok-direct" {
		t.Fatalf("expected AccountID=grok-direct, got %q", capturedOpts.AccountID)
	}
}

func TestGrokGetLoginHelperAndZeroLeakListAccounts(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"helper@example.com|SuperSecretPass!|JBSWY3DPEHPK3PXP"}, false)

	helper, err := p.GetLoginHelper("grok-helper")
	if err != nil {
		t.Fatalf("GetLoginHelper failed: %v", err)
	}
	if helper["email"] != "helper@example.com" {
		t.Fatalf("unexpected email: %v", helper["email"])
	}
	if helper["password"] != "SuperSecretPass!" {
		t.Fatalf("unexpected password: %v", helper["password"])
	}
	code, _ := helper["totp_code"].(string)
	if len(code) != 6 {
		t.Fatalf("expected 6-digit totp_code, got %q", code)
	}
	rem, _ := helper["totp_remaining_seconds"].(int)
	if rem < 1 || rem > 30 {
		t.Fatalf("unexpected totp_remaining_seconds: %d", rem)
	}

	// ListAccounts must NEVER include plaintext password or TOTP secret.
	snaps := p.ListAccounts("", "", "")
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(snaps))
	}
	if !snaps[0].HasKamiCredentials || !snaps[0].HasTOTPSecret {
		t.Fatalf("expected credential presence flags set, got %+v", snaps[0])
	}
	if strings.Contains(snaps[0].TokenPreview, "SuperSecretPass") || strings.Contains(snaps[0].TokenPreview, "JBSWY3DPEHPK3PXP") {
		t.Fatalf("ListAccounts leaked secret in preview: %+v", snaps[0])
	}
}

func TestGrokExtractFromChromeCDPImportUpdateAndErrorHints(t *testing.T) {
	p := NewGrokProvider(nil, "https://grok.com", "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"existing@example.com|pw123|JBSWY3DPEHPK3PXP"}, false)

	// 1. Error case returns launch_command & launch_command_powershell targeting grok.com
	p.SetChromeExtractHooks(GrokChromeExtractHooks{
		ExtractCDP: func(context.Context, string) (string, error) {
			return "", errors.New("connection refused")
		},
	})
	failRes, err := p.ExtractFromChromeCDP(GeminiCDPExtractRequest{DebugURL: "http://127.0.0.1:9222"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if ok, _ := failRes["ok"].(bool); ok {
		t.Fatalf("expected ok=false on connection failure: %+v", failRes)
	}
	cmdHint, _ := failRes["launch_command"].(string)
	psHint, _ := failRes["launch_command_powershell"].(string)
	if !strings.Contains(cmdHint, "https://grok.com/") || !strings.Contains(psHint, "https://grok.com/") {
		t.Fatalf("expected grok.com launch commands, got cmd=%q ps=%q", cmdHint, psHint)
	}

	// 2. Bind extracted cookie to existing account_id
	p.SetChromeExtractHooks(GrokChromeExtractHooks{
		ExtractCDP: func(_ context.Context, debugURL string) (string, error) {
			if debugURL != "http://127.0.0.1:9222" {
				t.Errorf("unexpected debugURL: %q", debugURL)
			}
			return "sso=extracted_sso_1; sso-rw=extracted_rw_1", nil
		},
	})
	updRes, err := p.ExtractFromChromeCDP(GeminiCDPExtractRequest{
		DebugURL:  "http://127.0.0.1:9222",
		AccountID: "grok-existing",
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if ok, _ := updRes["ok"].(bool); !ok || updRes["created"] != false || updRes["id"] != "grok-existing" {
		t.Fatalf("expected existing account updated, got %+v", updRes)
	}
	p.mu.RLock()
	existingAcct := p.findGrokAccountLocked("grok-existing")
	p.mu.RUnlock()
	if existingAcct == nil || existingAcct.Status != accounts.StatusActive || existingAcct.Cookie != "sso=extracted_sso_1; sso-rw=extracted_rw_1" {
		t.Fatalf("existing account not updated cleanly: %+v", existingAcct)
	}

	// 3. Import new Grok account when no account_id specified
	p.SetChromeExtractHooks(GrokChromeExtractHooks{
		ExtractCDP: func(context.Context, string) (string, error) {
			return "sso=brand_new_sso; sso-rw=brand_new_rw", nil
		},
	})
	newRes, err := p.ExtractFromChromeCDP(GeminiCDPExtractRequest{
		DebugURL: "http://127.0.0.1:9222",
		Email:    "fresh@example.com",
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if ok, _ := newRes["ok"].(bool); !ok || newRes["created"] != true || newRes["email"] != "fresh@example.com" {
		t.Fatalf("expected new account created, got %+v", newRes)
	}
	if p.Stats().Total != 2 || p.Stats().Active != 2 {
		t.Fatalf("expected 2 active accounts, got %+v", p.Stats())
	}
}
