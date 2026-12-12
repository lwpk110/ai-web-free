package proxy

import (
	"testing"
	"time"
)

func TestAllocateStrictlyHealthyRejectsCoolingAndFailedNodes(t *testing.T) {
	p := NewPool([]string{"http://p1:8080", "http://p2:8080"})
	p.failThreshold = 2
	p.cooldown = time.Minute

	// 1. 全部节点均处于 cooling 状态时，AllocateStrictlyHealthy 必须返回 ""（绝不兜底返回坏节点）
	p.ReportFailure("http://p1:8080", "dial error 1")
	p.ReportFailure("http://p1:8080", "dial error 2")
	p.ReportFailure("http://p2:8080", "dial error 1")
	p.ReportFailure("http://p2:8080", "dial error 2")

	if got := p.AllocateStrictlyHealthy(nil); got != "" {
		t.Fatalf("expected empty string when all nodes are cooling, got %q", got)
	}
	if got := p.AllocateStrictlyHealthy(map[string]bool{"http://p1:8080": true}); got != "" {
		t.Fatalf("expected empty string when remaining node is cooling, got %q", got)
	}
	// AllocateHealthy 仍保持原有兜底行为以兼容非迁移调用方
	if got := p.AllocateHealthy(map[string]bool{"http://p1:8080": true}); got != "http://p2:8080" {
		t.Fatalf("expected AllocateHealthy fallback to p2, got %q", got)
	}

	// 2. 节点虽为 active 但存在未清空的 lastError / consecutiveErrors（未达到熔断阈值或非熔断探活失败）也不得被严格分配选中
	p.ResetNode("http://p2:8080")
	p.ReportFailure("http://p2:8080", "single transient failure")
	if got := p.AllocateStrictlyHealthy(map[string]bool{"http://p1:8080": true}); got != "" {
		t.Fatalf("expected empty string when candidate has recent failure error, got %q", got)
	}

	// 3. 节点标记 WAF 拦截（单节点软保护或未熔断状态）同样不视为严格健康
	p.ResetNode("http://p2:8080")
	p.ReportFailureWithKind("http://p2:8080", "HTTP 403 WAF", true)
	if got := p.AllocateStrictlyHealthy(map[string]bool{"http://p1:8080": true}); got != "" {
		t.Fatalf("expected empty string when candidate is WAF blocked, got %q", got)
	}

	// 4. 恢复为健康节点后，AllocateStrictlyHealthy 应正常返回该健康节点
	p.ReportSuccess("http://p2:8080", 35)
	if got := p.AllocateStrictlyHealthy(map[string]bool{"http://p1:8080": true}); got != "http://p2:8080" {
		t.Fatalf("expected healthy p2 after ReportSuccess, got %q", got)
	}

	// 5. 若唯一健康节点在 exclude 集合中，仍应返回 ""
	if got := p.AllocateStrictlyHealthy(map[string]bool{"http://p2:8080": true}); got != "" {
		t.Fatalf("expected empty string when only healthy node is excluded, got %q", got)
	}
}

func TestAllocateStrictlyHealthySkipsDisabledNodeMeta(t *testing.T) {
	p := NewPool([]string{"http://p1:8080", "http://p2:8080"})
	disabled := false
	enabled := true
	p.SetNodeMetas(map[string]NodeMeta{
		"http://p1:8080": {Enabled: &disabled},
		"http://p2:8080": {Enabled: &enabled},
	})

	for i := 0; i < 4; i++ {
		if got := p.AllocateStrictlyHealthy(nil); got != "http://p2:8080" {
			t.Fatalf("expected enabled healthy p2, got %q", got)
		}
	}
}

func TestAllocateStrictlyHealthyRejectsExpiredCooldownHealthFailed(t *testing.T) {
	p := NewPool([]string{"http://p1:8080", "http://p2:8080"})
	p.failThreshold = 1
	p.cooldown = 20 * time.Millisecond

	p.ReportFailure("http://p1:8080", "dial refused")
	p.ReportFailure("http://p2:8080", "dial refused")

	// 冷却期满后状态恢复为 active（半开），但健康态仍为 HealthFailed，严禁被严格分配选中
	time.Sleep(30 * time.Millisecond)
	if !p.IsHealthy("http://p2:8080") {
		t.Fatal("expected p2 scheduling status active after cooldown expired")
	}
	if got := p.AllocateStrictlyHealthy(map[string]bool{"http://p1:8080": true}); got != "" {
		t.Fatalf("expected empty string when expired-cooldown node is still HealthFailed, got %q", got)
	}

	// 测活/请求成功后转为 HealthHealthy，才允许选中
	p.ReportSuccess("http://p2:8080", 15)
	if got := p.AllocateStrictlyHealthy(map[string]bool{"http://p1:8080": true}); got != "http://p2:8080" {
		t.Fatalf("expected p2 after ReportSuccess clears HealthFailed, got %q", got)
	}
}
