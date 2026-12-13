package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
)

func TestGrokQuotaProbeFailureKeepsConfirmedQuota(t *testing.T) {
	const marker = "never-publish-this-synthetic-value"
	var responseMode atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		origin := "http://" + r.Host
		if err != nil || r.Method != http.MethodPost || r.URL.Path != "/rest/media/imagine/quota_info" || string(body) != "{}" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Origin") != origin || r.Referer() != origin+"/imagine" {
			t.Error("unexpected quota probe method, path, body or headers")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch responseMode.Load() {
		case 1:
			w.Header().Set("Cf-Mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, marker)
			return
		case 2:
			fmt.Fprint(w, `{"imagePro":{"available":true,"remainingQueries":"malformed"}}`)
			return
		}
		fmt.Fprintf(w, `{"imagePro":{"available":true,"remainingQueries":2,"windowSizeSeconds":60,"message":%q},"image":null,"imageEdit":null,"video":null,"video720p":null}`, marker)
	}))
	defer upstream.Close()
	p := NewGrokProvider(nil, upstream.URL, "", accounts.PoolPolicy{})
	p.AddAccounts([]string{"sso=quota-probe-test"}, false)
	id := p.ImageQuotaSnapshots()[0].ID
	changes, stop := p.SubscribeImageQuota()
	defer stop()
	refresh := func() (map[string]interface{}, error) {
		t.Helper()
		result, err := p.RefreshImageQuota(context.Background(), id)
		select {
		case <-changes:
		default:
			t.Fatal("quota update not published")
		}
		return result, err
	}
	if result, err := refresh(); err != nil || result["reason"] != "" {
		t.Fatalf("initial result = %v; err = %v", result, err)
	}
	confirmed := p.ImageQuotaSnapshots()[0]
	responseMode.Store(1)
	_, err := refresh()
	got := p.ImageQuotaSnapshots()[0]
	if err == nil || !strings.Contains(err.Error(), "HTTP 403：Cloudflare") || strings.Contains(err.Error(), marker) || !got.ProbeFailed || got.Reason != err.Error() {
		t.Fatalf("unexpected diagnostic: %v; snapshot: %+v", err, got)
	}
	if got.Available == nil || !*got.Available || got.Remaining == nil || *got.Remaining != 2 || !got.CheckedAt.Equal(*confirmed.CheckedAt) {
		t.Fatalf("failure changed confirmed quota: %+v", got)
	}
	responseMode.Store(2)
	_, err = refresh()
	got = p.ImageQuotaSnapshots()[0]
	if err == nil || !got.ProbeFailed || got.Remaining == nil || *got.Remaining != 2 || !got.CheckedAt.Equal(*confirmed.CheckedAt) || !got.ResetEstimated || got.ResetAt == nil || confirmed.ResetAt == nil || !got.ResetAt.Equal(*confirmed.ResetAt) {
		t.Fatalf("malformed response erased confirmed quota: %v; %+v", err, got)
	}
	responseMode.Store(0)
	if _, err := refresh(); err != nil {
		t.Fatal(err)
	}
	if got := p.ImageQuotaSnapshots()[0]; got.ProbeFailed || got.Reason != "" {
		t.Fatalf("successful refresh retained failed state: %+v", got)
	}
}

func TestGrokQuotaDiagnosticClassification(t *testing.T) {
	for _, tc := range []struct {
		status                      int
		body, challengeHeader, want string
	}{
		{403, `<html>Cloudflare: Sorry, you have been blocked</html>`, "", "Cloudflare"},
		{200, `<html>Challenge</html>`, "challenge", "Cloudflare"},
		{401, `{"error":{"code":"invalid_token","message":"sensitive"}}`, "", "明确拒绝凭据"},
		{403, `{"error":"session_expired"}`, "", "明确拒绝凭据"},
		{401, `{"error":"unauthorized"}`, "", "无法确认凭据失效"},
		{403, `{"message":"sensitive"}`, "", "无法确认凭据失效"},
		{404, "", "", "额度接口协议不匹配（路径不存在）"},
		{405, "", "", "额度接口协议不匹配（不接受当前请求方法）"},
		{501, `Not Implemented`, "", "额度接口协议不匹配（上游未实现此请求；Not Implemented）"},
		{501, `{"code":12,"message":"Method Not Allowed: sensitive"}`, "", "额度接口协议不匹配（Method Not Allowed）"},
		{407, "", "", "代理要求认证"},
	} {
		resp := &http.Response{StatusCode: tc.status, Header: http.Header{}}
		resp.Header.Set("Cf-Mitigated", tc.challengeHeader)
		if got := grokQuotaHTTPReason(resp, []byte(tc.body)); !strings.Contains(got, tc.want) || strings.Contains(got, "sensitive") {
			t.Errorf("HTTP %d: got %q, want %q", tc.status, got, tc.want)
		}
	}
	if got := grokQuotaNetworkReason(true, errors.New(`proxyconnect tcp: dial tcp sensitive: connection refused`)); got != "经代理请求失败：连接被拒绝" {
		t.Errorf("proxy diagnostic: %q", got)
	}
}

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
