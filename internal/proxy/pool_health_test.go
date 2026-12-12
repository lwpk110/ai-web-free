package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestProxyHealthTripAndFailoverAllocation(t *testing.T) {
	p := NewPool([]string{"http://p1:8080", "http://p2:8080"})
	p.failThreshold = 2
	p.cooldown = 50 * time.Millisecond

	if p.ReportFailure("http://p1:8080", "dial error 1") {
		t.Fatal("first failure should not trip breaker")
	}
	if !p.ReportFailure("http://p1:8080", "dial error 2") {
		t.Fatal("second failure should trip breaker")
	}
	if p.IsHealthy("http://p1:8080") {
		t.Fatal("p1 should be cooling after trip")
	}

	// AllocateHealthy 应避开 cooling 状态的 p1
	for i := 0; i < 4; i++ {
		got := p.AllocateHealthy(nil)
		if got != "http://p2:8080" {
			t.Fatalf("expected healthy p2, got %q", got)
		}
	}

	// 冷却期过后自动恢复
	time.Sleep(60 * time.Millisecond)
	if !p.IsHealthy("http://p1:8080") {
		t.Fatal("p1 should recover automatically after cooldown")
	}
}

func TestProxyProbeAll(t *testing.T) {
	p := NewPool([]string{"http://good:8080", "http://bad:8080"})
	snaps := p.ProbeAll(context.Background(), func(_ context.Context, proxyURL string) (int64, error) {
		if proxyURL == "http://bad:8080" {
			return 0, errors.New("connection refused")
		}
		return 42, nil
	}, map[string]int{"http://good:8080": 5})

	if len(snaps) != 2 {
		t.Fatalf("expected 2 snapshots, got %d", len(snaps))
	}
	if snaps[0].Status != "active" || snaps[0].LatencyMs != 42 || snaps[0].BoundAccounts != 5 {
		t.Fatalf("unexpected good snapshot: %+v", snaps[0])
	}
	if snaps[1].Status != "cooling" || snaps[1].LastError == "" {
		t.Fatalf("unexpected bad snapshot: %+v", snaps[1])
	}
	if snaps[0].Health != HealthHealthy || snaps[1].Health != HealthFailed {
		t.Fatalf("unexpected probe health after ProbeAll: good=%s bad=%s", snaps[0].Health, snaps[1].Health)
	}
}

func snapshotByURL(t *testing.T, p *Pool, u string) NodeStatus {
	t.Helper()
	snap, ok := p.SnapshotOf(u, 0, nil)
	if !ok {
		t.Fatalf("node %q not found in pool", u)
	}
	return snap
}

// 未测活节点：调度状态仍为 active（不改变调度行为），但健康态必须是 unchecked 而非 healthy。
func TestUnprobedNodeIsUncheckedNotHealthy(t *testing.T) {
	p := NewPool([]string{"http://never-probed:20001"})
	snap := snapshotByURL(t, p, "http://never-probed:20001")
	if snap.Status != "active" || !p.IsHealthy("http://never-probed:20001") {
		t.Fatalf("unprobed node must stay schedulable: %+v", snap)
	}
	if snap.Health != HealthUnchecked || snap.DisplayState() != "unchecked" {
		t.Fatalf("unprobed node must be unchecked, got health=%q display=%q", snap.Health, snap.DisplayState())
	}
	if snap.LastChecked != "" || snap.LatencyMs != 0 || !snap.InRuntimePool {
		t.Fatalf("unexpected unprobed snapshot: %+v", snap)
	}
	// 管理接口 JSON 契约：新增 health / in_runtime_pool 为增量字段，status 取值保持不变
	raw, _ := json.Marshal(snap)
	var payload map[string]any
	_ = json.Unmarshal(raw, &payload)
	if payload["status"] != "active" || payload["health"] != HealthUnchecked || payload["in_runtime_pool"] != true {
		t.Fatalf("unexpected JSON payload: %s", raw)
	}
	if _, ok := payload["last_checked"]; ok {
		t.Fatalf("unprobed node must omit last_checked: %s", raw)
	}
}

// 手动单节点测活（不触发熔断）失败：必须记录 last_checked 与 last_error、延迟归零，
// 调度状态保持 active，但健康态为 failed，不得再展示为在线可用。
func TestManualProbeFailureRecordsLastCheckedAndKeepsScheduling(t *testing.T) {
	// 取一个刚释放的回环端口，保证连接必然被拒绝（不依赖固定端口在本机恰好空闲）
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on loopback ephemeral port: %v", err)
	}
	u := fmt.Sprintf("http://127.0.0.1:%d", l.Addr().(*net.TCPAddr).Port)
	_ = l.Close()

	p := NewPool([]string{u})
	// 先模拟一次成功（延迟 88ms），验证失败后不会残留历史成功延迟
	p.mu.Lock()
	p.applyProbeResultLocked(u, time.Now(), ProbeDetail{LatencyMs: 88, ExitIP: "203.0.113.7", DetectedRegion: "US"}, nil, false)
	p.mu.Unlock()
	if before := snapshotByURL(t, p, u); before.Health != HealthHealthy || before.LatencyMs != 88 {
		t.Fatalf("expected healthy snapshot before failure, got %+v", before)
	}

	if _, err := p.ProbeOne(context.Background(), u, false, "", time.Second); err == nil {
		t.Fatalf("probe against closed port %s unexpectedly succeeded", u)
	}
	snap := snapshotByURL(t, p, u)
	if snap.Status != "active" || !p.IsHealthy(u) {
		t.Fatalf("trip_on_failure=false must not trip the breaker: %+v", snap)
	}
	if snap.Health != HealthFailed || snap.DisplayState() != "failed" {
		t.Fatalf("failed manual probe must be reported as failed, got health=%q display=%q", snap.Health, snap.DisplayState())
	}
	if snap.LastChecked == "" || snap.LastError == "" {
		t.Fatalf("manual probe failure must persist last_checked and last_error: %+v", snap)
	}
	if snap.LatencyMs != 0 || snap.ExitIP != "203.0.113.7" {
		t.Fatalf("failed probe must zero latency while keeping known exit ip: %+v", snap)
	}
	if snap.ConsecutiveErrors != 0 {
		t.Fatalf("trip_on_failure=false must not accumulate consecutive errors: %+v", snap)
	}
}

func TestProbeResultSuccessClearsErrorAndWritesLatency(t *testing.T) {
	p := NewPool([]string{"http://n:8080"})
	u := "http://n:8080"
	p.ReportFailure(u, "dial tcp: connection refused")
	if snap := snapshotByURL(t, p, u); snap.Health != HealthFailed || snap.DisplayState() != "failed" {
		t.Fatalf("traffic failure must mark node failed: %+v", snap)
	}

	now := time.Now()
	p.mu.Lock()
	p.applyProbeResultLocked(u, now, ProbeDetail{LatencyMs: 120}, nil, false)
	p.mu.Unlock()
	snap := snapshotByURL(t, p, u)
	if snap.Health != HealthHealthy || snap.DisplayState() != "healthy" || snap.LastError != "" || snap.LatencyMs != 120 {
		t.Fatalf("successful probe must clear error and restore healthy state: %+v", snap)
	}
	if want := now.Format(time.RFC3339); snap.LastChecked != want {
		t.Fatalf("last_checked = %q, want %q", snap.LastChecked, want)
	}
	if snap.TotalFailures != 1 {
		t.Fatalf("total_failures is cumulative and should survive success, got %d", snap.TotalFailures)
	}
}

// 熔断冷却期满仅恢复调度资格：节点回到 active 但健康态仍为 failed 并保留错误原因，直至再次成功。
func TestCooldownExpiryRestoresSchedulingButKeepsFailedHealth(t *testing.T) {
	p := NewPool([]string{"http://a:8080", "http://b:8080"})
	u := "http://a:8080"
	p.ReportSuccess(u, 30)
	for i := 0; i < 3; i++ {
		p.ReportFailure(u, "upstream unreachable")
	}
	if snap := snapshotByURL(t, p, u); snap.Status != "cooling" || snap.DisplayState() != "cooling" {
		t.Fatalf("expected cooling node: %+v", snap)
	}

	p.mu.Lock()
	p.nodes[u].cooldownUntil = time.Now().Add(-time.Second)
	p.mu.Unlock()
	if !p.IsHealthy(u) {
		t.Fatal("node must rejoin scheduling after cooldown expiry")
	}
	snap := snapshotByURL(t, p, u)
	if snap.Status != "active" || snap.ConsecutiveErrors != 0 || snap.CooldownUntil != "" {
		t.Fatalf("cooldown expiry must clear breaker state: %+v", snap)
	}
	if snap.Health != HealthFailed || snap.DisplayState() != "failed" || snap.LastError != "upstream unreachable" || snap.LatencyMs != 0 {
		t.Fatalf("half-open node must stay failed (not healthy) until it succeeds again: %+v", snap)
	}

	p.ReportSuccess(u, 25)
	if snap := snapshotByURL(t, p, u); snap.DisplayState() != "healthy" || snap.LatencyMs != 25 {
		t.Fatalf("first success after cooldown must restore healthy state: %+v", snap)
	}
}

func TestResetNodeReturnsToUnchecked(t *testing.T) {
	p := NewPool([]string{"http://a:8080", "http://b:8080"})
	for i := 0; i < 3; i++ {
		p.ReportFailure("http://a:8080", "dial error")
		p.ReportFailure("http://b:8080", "dial error")
	}
	if !p.ResetNode("http://a:8080") {
		t.Fatal("ResetNode should succeed")
	}
	if snap := snapshotByURL(t, p, "http://a:8080"); snap.Status != "active" || snap.Health != HealthUnchecked || snap.LastError != "" {
		t.Fatalf("reset node must be active + unchecked: %+v", snap)
	}
	if got := p.ResetAllCooling(); got != 1 {
		t.Fatalf("ResetAllCooling recovered = %d, want 1", got)
	}
	if snap := snapshotByURL(t, p, "http://b:8080"); snap.Status != "active" || snap.Health != HealthUnchecked {
		t.Fatalf("reset-all node must be active + unchecked: %+v", snap)
	}
}

func TestNodeStatusDisplayState(t *testing.T) {
	cases := []struct {
		name   string
		node   NodeStatus
		health string
		want   string
	}{
		{"disabled by status", NodeStatus{Status: "disabled", Enabled: true, Health: HealthHealthy}, "healthy", "disabled"},
		{"disabled by enabled=false", NodeStatus{Status: "active", Enabled: false, Health: HealthHealthy}, "healthy", "disabled"},
		{"cooling wins over health", NodeStatus{Status: "cooling", Enabled: true, Health: HealthFailed}, "failed", "cooling"},
		{"active but probe failed", NodeStatus{Status: "active", Enabled: true, Health: HealthFailed, LastError: "x"}, "failed", "failed"},
		{"active but never probed", NodeStatus{Status: "active", Enabled: true, Health: HealthUnchecked}, "unchecked", "unchecked"},
		{"active and probed ok", NodeStatus{Status: "active", Enabled: true, Health: HealthHealthy}, "healthy", "healthy"},
		{"legacy snapshot with error", NodeStatus{Status: "active", Enabled: true, LastChecked: "2026-01-01T00:00:00Z", LastError: "boom"}, "failed", "failed"},
		{"legacy snapshot probed ok", NodeStatus{Status: "active", Enabled: true, LastChecked: "2026-01-01T00:00:00Z", LatencyMs: 50}, "healthy", "healthy"},
		{"legacy snapshot without probe", NodeStatus{Status: "active", Enabled: true}, "unchecked", "unchecked"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.node.HealthState(); got != tc.health {
				t.Fatalf("HealthState() = %q, want %q", got, tc.health)
			}
			if got := tc.node.DisplayState(); got != tc.want {
				t.Fatalf("DisplayState() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDeriveHealth(t *testing.T) {
	if got := DeriveHealth(false, "stale error"); got != HealthUnchecked {
		t.Fatalf("never-probed record must be unchecked even with stale error, got %q", got)
	}
	if got := DeriveHealth(true, "boom"); got != HealthFailed {
		t.Fatalf("probed record with error must be failed, got %q", got)
	}
	if got := DeriveHealth(true, "  "); got != HealthHealthy {
		t.Fatalf("probed record without error must be healthy, got %q", got)
	}
}
