package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
)

func TestGrokBackgroundProbeAndRequestPublishQuota(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/media/imagine/quota_info":
			fmt.Fprint(w, `{"imagePro":{"available":true,"remaining":2}}`)
		case "/rest/app-chat/conversations/new":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, `data: {"error":{"message":"Rate limited","renderToolRateLimited":{"reason":"IMAGINE_USAGE_REASON_NOT_IN_PLAN"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	p := NewGrokProvider(nil, upstream.URL, "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"sso=quota-test; sso-rw=quota-test"}, false)
	changes, unsubscribe := p.SubscribeImageQuota()
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	read := func() GrokImageQuotaSnapshot {
		t.Helper()
		select {
		case <-changes:
			return p.ImageQuotaSnapshots()[0]
		case <-ctx.Done():
			t.Fatal("quota change was not published")
			return GrokImageQuotaSnapshot{}
		}
	}
	p.refreshDueImageQuotas(ctx, time.Now())
	if got := read(); got.Available == nil || !*got.Available || got.Remaining == nil || *got.Remaining != 2 {
		t.Fatalf("initial quota = %+v", got)
	}
	if _, err := p.GenerateImageAsset(ctx, "test", "grok-2-image", "1024x1024", 1); !errors.Is(err, ErrNoGrokImageQuotaAvailable) {
		t.Fatalf("expected a quota error, got %v", err)
	}
	if got := read(); got.Available == nil || *got.Available || got.Reason == "" {
		t.Fatalf("quota after upstream denial = %+v", got)
	}
	if _, err := p.leaseGrokAccount(nil, "custom-image-alias", true); !errors.Is(err, ErrNoGrokImageQuotaAvailable) {
		t.Fatalf("image lease error = %v", err)
	}
	chatLease, err := p.leaseAccount(nil)
	if err != nil {
		t.Fatalf("chat lease error = %v", err)
	}
	if _, err := p.RefreshImageQuota(ctx, chatLease.ID); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Available == nil || !*got.Available {
		t.Fatalf("recovered quota = %+v", got)
	}
	p.recordImageQuotaLimit(chatLease, "rate_limit_exceeded")
	if got := read(); got.CooldownUntil == nil || !got.CooldownUntil.After(time.Now()) {
		t.Fatalf("quota cooldown = %+v", got)
	}
}
