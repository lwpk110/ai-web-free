package provider

import (
	"context"
	"net/http"
	"strconv"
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

// ImageModelState 依据内存中账号与生图冷却状态判定 Gemini 生图可用性，不触发实时上游请求。
func (p *GeminiProvider) ImageModelState(model string) (string, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now()
	hasCooling := false
	for _, a := range p.accounts {
		if a == nil || (a.Status != "active" && a.Status != "rate_limited") || strings.TrimSpace(a.Cookie) == "" {
			continue
		}
		if (!a.CooldownUntil.IsZero() && now.Before(a.CooldownUntil)) || (!a.ImageCooldownUntil.IsZero() && now.Before(a.ImageCooldownUntil)) {
			hasCooling = true
			continue
		}
		return "available", ""
	}
	if hasCooling {
		return "unavailable", "cooldown"
	}
	return "unavailable", "no_account"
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

// ImageModelState 依据内存中账号与生图额度探测状态判定 Grok 生图可用性。
// 严格遵守免费账号无生图额度（IMAGINE_USAGE_REASON_NOT_IN_PLAN）不可用规则，不触发实时上游请求。
func (p *GrokProvider) ImageModelState(model string) (string, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now()
	hasCooling := false
	hasPlanLimit := false
	hasQuotaExhausted := false
	hasUnknownQuota := false

	for _, a := range p.accounts {
		if a == nil || a.Cookie == "" || (a.Status != accounts.StatusActive && a.Status != accounts.StatusRateLimited) || invalidGrokAccount(a) {
			continue
		}
		if a.IsInCooldown(now) || (model != "" && a.IsModelInCooldown(model, now)) || now.Before(a.ImageQuotaCooldownUntil) {
			hasCooling = true
			continue
		}
		if a.ImageQuotaAvailable != nil {
			if *a.ImageQuotaAvailable {
				return "available", ""
			}
			if isGrokImagePlanLimit(a.ImageQuotaReason) {
				hasPlanLimit = true
			} else {
				hasQuotaExhausted = true
			}
			continue
		}
		// 生图额度尚未探测，免费账号可能无生图权限，不误报为可用。
		hasUnknownQuota = true
	}
	if hasUnknownQuota {
		return "unknown", "permission_unknown"
	}
	if hasCooling {
		return "unavailable", "cooldown"
	}
	if hasPlanLimit {
		return "unavailable", "image_plan_required"
	}
	if hasQuotaExhausted {
		return "unavailable", "image_quota_exhausted"
	}
	return "unavailable", "no_account"
}

func invalidGrokAccount(a *grokAccount) bool {
	return strings.Contains(a.LastError, "401") || strings.Contains(a.LastError, "失效") || strings.Contains(a.LastError, "Invalid credentials")
}

type singleChatAttemptKey struct{}

// 上层已分配预算时限制插件只尝试一次。由请求处理协程在读取响应头后同步记录退避，
// 不向客户端转发供应商的原始响应头。
type ChatAttempt struct {
	RetryAfter   string
	InvalidDelay bool
}

func WithSingleChatAttempt(ctx context.Context, attempt *ChatAttempt) context.Context {
	return context.WithValue(ctx, singleChatAttemptKey{}, attempt)
}

func RecordChatRetryAfter(ctx context.Context, value string) {
	attempt, _ := ctx.Value(singleChatAttemptKey{}).(*ChatAttempt)
	if attempt == nil || value == "" {
		return
	}
	if secs, err := strconv.ParseUint(value, 10, 32); err == nil {
		attempt.RetryAfter = strconv.FormatUint(secs, 10)
	} else if date, err := http.ParseTime(value); err == nil {
		attempt.RetryAfter = date.UTC().Format(http.TimeFormat)
	} else {
		// 非法退避值应阻止本次自动恢复。
		attempt.InvalidDelay = true
	}
}

func chatAttemptLimit(ctx context.Context, fallback int) int {
	if ctx.Value(singleChatAttemptKey{}) != nil {
		return 1
	}
	return fallback
}
