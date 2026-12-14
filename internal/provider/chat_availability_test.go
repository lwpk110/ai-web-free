package provider

import (
	"testing"
	"time"

	"ai-web-free/internal/accounts"
)

func TestGrokImageModelStateRespectsFreePlanAndQuota(t *testing.T) {
	p := NewGrokProvider(nil, "http://127.0.0.1:1", "", accounts.PoolPolicy{})

	// 1. No accounts -> no_account
	if avail, reason := p.ImageModelState("grok-2-image"); avail != "unavailable" || reason != "no_account" {
		t.Fatalf("empty pool: want unavailable/no_account, got %s/%s", avail, reason)
	}

	// 2. Unprobed active account -> unknown/permission_unknown (never assume free account can generate images)
	p.AddAccounts([]string{"sso=grok-free-unprobed"}, false)
	if avail, reason := p.ImageModelState("grok-2-image"); avail != "unknown" || reason != "permission_unknown" {
		t.Fatalf("unprobed account: want unknown/permission_unknown, got %s/%s", avail, reason)
	}

	// 3. Free account probed with IMAGINE_USAGE_REASON_NOT_IN_PLAN -> unavailable/image_plan_required
	falseVal := false
	p.mu.Lock()
	p.accounts[0].ImageQuotaAvailable = &falseVal
	p.accounts[0].ImageQuotaReason = "当前方案不含生图额度 (IMAGINE_USAGE_REASON_NOT_IN_PLAN)"
	p.mu.Unlock()
	if avail, reason := p.ImageModelState("grok-2-image"); avail != "unavailable" || reason != "image_plan_required" {
		t.Fatalf("free plan limit: want unavailable/image_plan_required, got %s/%s", avail, reason)
	}

	// 4. Exhausted image quota (non-plan limit) -> unavailable/image_quota_exhausted
	p.mu.Lock()
	p.accounts[0].ImageQuotaReason = "上游报告生图额度不可用"
	p.mu.Unlock()
	if avail, reason := p.ImageModelState("grok-2-image"); avail != "unavailable" || reason != "image_quota_exhausted" {
		t.Fatalf("quota exhausted: want unavailable/image_quota_exhausted, got %s/%s", avail, reason)
	}

	// 5. Image quota cooldown -> unavailable/cooldown
	p.mu.Lock()
	p.accounts[0].ImageQuotaCooldownUntil = time.Now().Add(5 * time.Minute)
	p.mu.Unlock()
	if avail, reason := p.ImageModelState("grok-2-image"); avail != "unavailable" || reason != "cooldown" {
		t.Fatalf("image quota cooldown: want unavailable/cooldown, got %s/%s", avail, reason)
	}

	// 6. Second account with confirmed image quota -> available
	p.AddAccounts([]string{"sso=grok-paid-ok"}, false)
	trueVal := true
	p.mu.Lock()
	p.accounts[1].ImageQuotaAvailable = &trueVal
	p.mu.Unlock()
	if avail, reason := p.ImageModelState("grok-2-image"); avail != "available" || reason != "" {
		t.Fatalf("confirmed quota: want available/'', got %s/%s", avail, reason)
	}
}

func TestGeminiImageModelState(t *testing.T) {
	p := NewGeminiProvider(nil)

	if avail, reason := p.ImageModelState("gemini-2.5-flash-image"); avail != "unavailable" || reason != "no_account" {
		t.Fatalf("empty pool: want unavailable/no_account, got %s/%s", avail, reason)
	}

	p.mu.Lock()
	p.accounts = append(p.accounts, &geminiAccount{
		ID:     "gem-1",
		Status: "active",
		Cookie: "__Secure-1PSID=synthetic",
	})
	p.mu.Unlock()

	if avail, reason := p.ImageModelState("gemini-2.5-flash-image"); avail != "available" || reason != "" {
		t.Fatalf("active account: want available/'', got %s/%s", avail, reason)
	}

	p.mu.Lock()
	p.accounts[0].ImageCooldownUntil = time.Now().Add(2 * time.Minute)
	p.mu.Unlock()

	if avail, reason := p.ImageModelState("gemini-2.5-flash-image"); avail != "unavailable" || reason != "cooldown" {
		t.Fatalf("image cooldown: want unavailable/cooldown, got %s/%s", avail, reason)
	}
}
