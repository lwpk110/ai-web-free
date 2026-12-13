package provider

import (
	"context"
	"strings"
	"time"

	"ai-web-free/internal/accounts"
)

const grokQuotaRefreshInterval = 30 * time.Minute

type GrokImageQuotaSnapshot struct {
	ID             string     `json:"id"`
	Available      *bool      `json:"image_quota_available,omitempty"`
	Remaining      *int64     `json:"image_quota_remaining,omitempty"`
	ResetAt        *time.Time `json:"image_quota_reset_at,omitempty"`
	ResetEstimated bool       `json:"image_quota_reset_estimated,omitempty"`
	CheckedAt      *time.Time `json:"image_quota_checked_at,omitempty"`
	Reason         string     `json:"image_quota_reason,omitempty"`
	ProbeFailed    bool       `json:"image_quota_probe_failed,omitempty"`
	CooldownUntil  *time.Time `json:"image_quota_cooldown_until,omitempty"`
}

func (a *grokAccount) imageQuotaLimited(now time.Time) bool {
	return now.Before(a.ImageQuotaCooldownUntil) || (a.ImageQuotaAvailable != nil && !*a.ImageQuotaAvailable)
}

func (a *grokAccount) imageQuotaDisplayReason() string {
	if a.imageQuotaProbeError != "" {
		return a.imageQuotaProbeError
	}
	return a.ImageQuotaReason
}

func isGrokImagePlanLimit(detail string) bool {
	return strings.Contains(strings.ToUpper(detail), "IMAGINE_USAGE_REASON_NOT_IN_PLAN")
}

func (p *GrokProvider) updateGrokCookieLocked(a *grokAccount, cookie string) {
	if a.Cookie == cookie {
		return
	}
	a.Cookie = cookie
	a.ImageQuotaAvailable = nil
	a.ImageQuotaRemaining = nil
	a.ImageQuotaResetAt = time.Time{}
	a.ImageQuotaResetEstimate = false
	a.ImageQuotaCheckedAt = time.Time{}
	a.imageQuotaLastAttempt = time.Time{}
	a.ImageQuotaCooldownUntil = time.Time{}
	a.ImageQuotaReason = ""
	a.imageQuotaProbeError = ""
	p.notifyImageQuotaLocked()
}

func (p *GrokProvider) recordImageQuotaLimit(lease *grokAccountLease, detail string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a := p.findGrokAccountLocked(lease.ID)
	if a == nil || a.Cookie != lease.Cookie {
		return
	}
	now := time.Now()
	a.ImageQuotaCheckedAt = now
	a.imageQuotaProbeError = ""
	a.ImageQuotaRemaining = nil
	a.ImageQuotaResetAt = time.Time{}
	a.ImageQuotaResetEstimate = false
	if isGrokImagePlanLimit(detail) || (a.ImageQuotaAvailable != nil && !*a.ImageQuotaAvailable && isGrokImagePlanLimit(a.ImageQuotaReason)) {
		available := false
		a.ImageQuotaAvailable = &available
		a.ImageQuotaCooldownUntil = time.Time{}
		a.ImageQuotaReason = "当前方案不含生图额度 (IMAGINE_USAGE_REASON_NOT_IN_PLAN)"
	} else {
		a.ImageQuotaAvailable = nil
		a.ImageQuotaCooldownUntil = now.Add(10 * time.Minute)
		a.ImageQuotaReason = "上游生图暂时冷却"
	}
	p.notifyImageQuotaLocked()
}

func (p *GrokProvider) notifyImageQuotaLocked() {
	for subscriber := range p.imageQuotaSubscribers {
		select {
		case subscriber <- struct{}{}:
		default:
		}
	}
}

// SubscribeImageQuota signals that the current snapshot should be read again.
func (p *GrokProvider) SubscribeImageQuota() (<-chan struct{}, func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch := make(chan struct{}, 1)
	if p.imageQuotaSubscribers == nil {
		p.imageQuotaSubscribers = make(map[chan struct{}]struct{})
	}
	p.imageQuotaSubscribers[ch] = struct{}{}
	return ch, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.imageQuotaSubscribers, ch)
	}
}

func (p *GrokProvider) ImageQuotaSnapshots() []GrokImageQuotaSnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]GrokImageQuotaSnapshot, 0, len(p.accounts))
	for _, a := range p.accounts {
		out = append(out, GrokImageQuotaSnapshot{
			ID: a.ID, Available: a.ImageQuotaAvailable, Remaining: a.ImageQuotaRemaining,
			Reason: a.imageQuotaDisplayReason(), ProbeFailed: a.imageQuotaProbeError != "", ResetAt: quotaTime(a.ImageQuotaResetAt),
			ResetEstimated: a.ImageQuotaResetEstimate,
			CheckedAt:      quotaTime(a.ImageQuotaCheckedAt), CooldownUntil: quotaTime(a.ImageQuotaCooldownUntil),
		})
	}
	return out
}

func quotaTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// RunImageQuotaRefresh refreshes immediately and checks for accounts due for a probe each minute.
func (p *GrokProvider) RunImageQuotaRefresh(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		p.refreshDueImageQuotas(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (p *GrokProvider) refreshDueImageQuotas(ctx context.Context, now time.Time) {
	p.mu.RLock()
	ids := make([]string, 0, len(p.accounts))
	for _, a := range p.accounts {
		if a.Cookie == "" || (a.Status != accounts.StatusActive && a.Status != accounts.StatusStandby && a.Status != accounts.StatusRateLimited) {
			continue
		}
		if now.Sub(a.imageQuotaLastAttempt) < 5*time.Minute {
			continue
		}
		resetDue := a.ImageQuotaResetAt.After(a.ImageQuotaCheckedAt) && !now.Before(a.ImageQuotaResetAt)
		cooldownDue := !a.ImageQuotaCooldownUntil.IsZero() && !now.Before(a.ImageQuotaCooldownUntil)
		if now.Sub(a.ImageQuotaCheckedAt) >= grokQuotaRefreshInterval || resetDue || cooldownDue {
			ids = append(ids, a.ID)
		}
	}
	p.mu.RUnlock()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		probe, cancel := context.WithTimeout(ctx, 20*time.Second)
		_, _ = p.RefreshImageQuota(probe, id)
		cancel()
	}
}
