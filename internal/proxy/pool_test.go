package proxy

import (
	"testing"
	"time"
)

func TestPoolAllocateAndRelease(t *testing.T) {
	p := NewPool([]string{"http://proxy1:8080", "http://proxy2:8080", "http://proxy3:8080"})

	ip1 := p.Allocate()
	ip2 := p.Allocate()
	ip3 := p.Allocate()
	ip4 := p.Allocate()

	if ip1 == ip2 || ip2 == ip3 {
		t.Errorf("round-robin should cycle: got %q, %q, %q, %q", ip1, ip2, ip3, ip4)
	}
	if ip1 != ip4 {
		t.Errorf("4th allocate should be same as 1st: got %q, want %q", ip4, ip1)
	}
}

func TestPoolEmpty(t *testing.T) {
	p := NewPool(nil)
	ip := p.Allocate()
	if ip != "" {
		t.Errorf("empty pool should return empty string, got %q", ip)
	}
}

func TestPoolCount(t *testing.T) {
	p := NewPool([]string{"a", "b", "c"})
	if p.Count() != 3 {
		t.Errorf("Count = %d, want 3", p.Count())
	}
}

func TestBreakerDefaultsAndNoSlidingDeadlock(t *testing.T) {
	p := NewPool([]string{"http://p1:8080", "http://p2:8080"})
	pol := p.BreakerPolicy()
	if pol.FailThreshold != 3 || pol.Cooldown != 60*time.Second || !pol.BackoffEnabled || pol.MaxCooldown != 300*time.Second || !pol.SingleNodeProtect {
		t.Fatalf("unexpected default breaker policy: %+v", pol)
	}

	// 前 2 次失败不触发熔断
	if p.ReportFailure("http://p1:8080", "err1") {
		t.Fatal("1st failure should not trip")
	}
	if p.ReportFailure("http://p1:8080", "err2") {
		t.Fatal("2nd failure should not trip")
	}
	if !p.IsHealthy("http://p1:8080") {
		t.Fatal("expected p1 still healthy before 3rd failure")
	}

	// 第 3 次触发熔断
	if !p.ReportFailure("http://p1:8080", "err3") {
		t.Fatal("3rd failure should trip breaker")
	}
	if p.IsHealthy("http://p1:8080") {
		t.Fatal("expected p1 cooling after 3rd failure")
	}
	snap1, ok := p.SnapshotOf("http://p1:8080", 0, nil)
	if !ok || snap1.CooldownUntil == "" {
		t.Fatalf("expected cooldown_until set, got %+v", snap1)
	}

	// 冷却期内再次上报失败，绝不能延长 cooldownUntil（消除滑动续期死锁）
	time.Sleep(20 * time.Millisecond)
	if p.ReportFailure("http://p1:8080", "err4-during-cooldown") {
		t.Fatal("failure during cooldown should not re-trip")
	}
	snap2, _ := p.SnapshotOf("http://p1:8080", 0, nil)
	if snap2.CooldownUntil != snap1.CooldownUntil {
		t.Fatalf("cooldownUntil should not slide/extend during active cooldown: before=%s after=%s", snap1.CooldownUntil, snap2.CooldownUntil)
	}
}

func TestBreakerExponentialBackoffCapAndReset(t *testing.T) {
	p := NewPool([]string{"http://p1:8080", "http://p2:8080"})
	p.SetBreakerPolicy(BreakerPolicy{
		FailThreshold:     1,
		Cooldown:          10 * time.Second,
		BackoffEnabled:    true,
		MaxCooldown:       25 * time.Second,
		SingleNodeProtect: true,
	})

	// tripCount=0 -> 10s
	p.ReportFailure("http://p1:8080", "e1")
	p.mu.Lock()
	d0 := time.Until(p.nodes["http://p1:8080"].cooldownUntil)
	// 模拟到期后再次触发
	p.nodes["http://p1:8080"].cooldownUntil = time.Now().Add(-time.Second)
	p.mu.Unlock()
	if d0 < 8*time.Second || d0 > 11*time.Second {
		t.Fatalf("expected ~10s first cooldown, got %v", d0)
	}

	// tripCount=1 -> 20s
	p.ReportFailure("http://p1:8080", "e2")
	p.mu.Lock()
	d1 := time.Until(p.nodes["http://p1:8080"].cooldownUntil)
	p.nodes["http://p1:8080"].cooldownUntil = time.Now().Add(-time.Second)
	p.mu.Unlock()
	if d1 < 18*time.Second || d1 > 21*time.Second {
		t.Fatalf("expected ~20s second cooldown, got %v", d1)
	}

	// tripCount=2 -> capped at 25s
	p.ReportFailure("http://p1:8080", "e3")
	p.mu.Lock()
	d2 := time.Until(p.nodes["http://p1:8080"].cooldownUntil)
	p.mu.Unlock()
	if d2 < 23*time.Second || d2 > 26*time.Second {
		t.Fatalf("expected capped ~25s third cooldown, got %v", d2)
	}

	// 单节点解除熔断
	if !p.ResetNode("http://p1:8080") {
		t.Fatal("expected ResetNode true")
	}
	if !p.IsHealthy("http://p1:8080") {
		t.Fatal("expected p1 healthy after ResetNode")
	}

	// 一键解除全部熔断
	p.ReportFailure("http://p1:8080", "e4")
	p.ReportFailure("http://p2:8080", "e5")
	if recovered := p.ResetAllCooling(); recovered != 2 {
		t.Fatalf("expected 2 recovered, got %d", recovered)
	}
	if !p.IsHealthy("http://p1:8080") || !p.IsHealthy("http://p2:8080") {
		t.Fatal("expected both nodes healthy after ResetAllCooling")
	}
}

func TestSingleNodeProtectionPolicy(t *testing.T) {
	p := NewPool([]string{"http://only:8080"})
	if !p.IsSingleNodeProtected() {
		t.Fatal("expected single node protection active when pool has 1 node")
	}

	// 1. 业务层 WAF 403 不熔断唯一代理
	for i := 0; i < 5; i++ {
		if p.ReportFailureWithKind("http://only:8080", "cloudflare 403", true) {
			t.Fatal("single node protection should not trip on WAF 403")
		}
	}
	if !p.IsHealthy("http://only:8080") {
		t.Fatal("sole node should remain active after WAF 403")
	}

	// 2. 传输错误达到阈值仅施加 <= 15s 短软冷却，且 IsUsableForAdmin 仍为 true 不锁死管理台与登录
	for i := 0; i < 3; i++ {
		p.ReportFailureWithKind("http://only:8080", "tcp dial timeout", false)
	}
	p.mu.Lock()
	rem := time.Until(p.nodes["http://only:8080"].cooldownUntil)
	p.mu.Unlock()
	if rem > 16*time.Second || rem <= 0 {
		t.Fatalf("expected short <=15s cooldown in single node mode, got %v", rem)
	}
	if !p.IsUsableForAdmin("http://only:8080") {
		t.Fatal("expected IsUsableForAdmin true under single node protection")
	}
}

func TestRenameNodeURLAndParseCloudflareTrace(t *testing.T) {
	p := NewPool([]string{"http://old:8080"})
	p.ReportFailure("http://old:8080", "old error")
	p.RenameNodeURL("http://old:8080", "http://new:9090", NodeMeta{
		ID:       "id-1",
		NodeName: "Tokyo-1",
		Region:   "JP",
	})
	if p.Contains("http://old:8080") || !p.Contains("http://new:9090") {
		t.Fatalf("expected pool URL renamed, got %v", p.List())
	}
	snap, ok := p.SnapshotOf("http://new:9090", 0, nil)
	if !ok || snap.Status != "active" || snap.ConsecutiveErrors != 0 || snap.NodeName != "Tokyo-1" {
		t.Fatalf("unexpected snapshot after rename: %+v", snap)
	}

	ip, loc := ParseCloudflareTrace("fl=123\nip=203.0.113.42\nloc=GB\n")
	if ip != "203.0.113.42" || loc != "UK" {
		t.Fatalf("expected ip=203.0.113.42 loc=UK (GB normalized), got ip=%q loc=%q", ip, loc)
	}
	ip2, loc2 := ParseCloudflareTrace("ip=1.2.3.4\nloc=XX\n")
	if ip2 != "1.2.3.4" || loc2 != "" {
		t.Fatalf("expected XX loc ignored, got ip=%q loc=%q", ip2, loc2)
	}
}
