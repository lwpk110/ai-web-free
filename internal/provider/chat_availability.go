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
