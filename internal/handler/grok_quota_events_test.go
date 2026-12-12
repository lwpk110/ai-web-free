package handler

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
)

func TestGrokImageQuotaStreamRefreshAndReconnect(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"imagePro":{"available":false,"remaining":0,"reason":"quota exhausted"}}`)
	}))
	defer upstream.Close()
	grok := provider.NewGrokProvider(nil, upstream.URL, "", accounts.PoolPolicy{})
	grok.AddAccounts([]string{"sso=stream-test; sso-rw=stream-test"}, false)
	registry := provider.NewRegistry()
	registry.Register(grok)
	server := httptest.NewServer(RegisterRouterWithDeps(RouterDeps{
		AccountPool: accounts.NewPool(nil), ProxyPool: proxy.NewPool(nil),
		Registry: registry, Config: &config.Config{AdminToken: "test-admin"},
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	path := server.URL + "/admin/api/v1/providers/grok/pool/image-quota/events"
	open := func(token string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Admin-Token", token)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	read := func(scanner *bufio.Scanner) provider.GrokImageQuotaSnapshot {
		t.Helper()
		for scanner.Scan() {
			if raw, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				var snapshots []provider.GrokImageQuotaSnapshot
				if err := json.Unmarshal([]byte(raw), &snapshots); err != nil || len(snapshots) != 1 {
					t.Fatalf("invalid SSE snapshot: %s (%v)", raw, err)
				}
				return snapshots[0]
			}
		}
		t.Fatalf("SSE ended before the next snapshot: %v", scanner.Err())
		return provider.GrokImageQuotaSnapshot{}
	}
	unauthorized := open("")
	unauthorized.Body.Close()
	if unauthorized.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", unauthorized.StatusCode)
	}
	first := open("test-admin")
	defer first.Body.Close()
	stream := bufio.NewScanner(first.Body)
	initial := read(stream)
	if initial.Available != nil || initial.CheckedAt != nil {
		t.Fatalf("unexpected initial quota: %+v", initial)
	}
	if _, err := grok.ExecuteAccountAction(initial.ID, "refresh_quota"); err != nil {
		t.Fatal(err)
	}
	updated := read(stream)
	if updated.Available == nil || *updated.Available || updated.CheckedAt == nil || updated.Remaining == nil || *updated.Remaining != 0 {
		t.Fatalf("unexpected updated quota: %+v", updated)
	}
	first.Body.Close()
	second := open("test-admin")
	defer second.Body.Close()
	reconnected := read(bufio.NewScanner(second.Body))
	if reconnected.ID != initial.ID || reconnected.CheckedAt == nil || !reconnected.CheckedAt.Equal(*updated.CheckedAt) || reconnected.Reason != updated.Reason {
		t.Fatalf("reconnected snapshot = %+v, want %+v", reconnected, updated)
	}
}
