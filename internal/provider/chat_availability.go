package provider

import (
	"context"
	"strings"
	"time"

	"ai-web-free/internal/accounts"
)

// ChatModelState 与实际网页请求共用型号映射，避免上游缺省型号覆盖固定选择。
func (p *GeminiProvider) ChatModelState(model string) string {
	if geminiModelHeaderID(model) == "" {
		return "unsupported_model"
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now()
	reason := "no_account"
	for _, a := range p.accounts {
		if a == nil || (a.Status != "active" && a.Status != "rate_limited") || strings.TrimSpace(a.Cookie) == "" {
			continue
		}
		if now.Before(a.CooldownUntil) {
			reason = "cooldown"
			continue
		}
		return ""
	}
	return reason
}

// ChatModelState 使用执行时的别名映射和模型冷却范围，不触发实时刷新或轮询。
func (p *GrokProvider) ChatModelState(model string) (string, string) {
	actual, _ := p.resolveUpstreamModel(context.Background(), model, false)
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now()
	reason := "no_account"
	for _, a := range p.accounts {
		if a == nil || a.Cookie == "" || (a.Status != accounts.StatusActive && a.Status != accounts.StatusRateLimited) || invalidGrokAccount(a) {
			continue
		}
		if a.IsInCooldown(now) {
			if reason == "no_account" {
				reason = "cooldown"
			}
			continue
		}
		if a.IsModelInCooldown(actual, now) {
			reason = "model_cooldown"
			continue
		}
		return actual, ""
	}
	return actual, reason
}

func invalidGrokAccount(a *grokAccount) bool {
	return strings.Contains(a.LastError, "401") || strings.Contains(a.LastError, "失效") || strings.Contains(a.LastError, "Invalid credentials")
}
