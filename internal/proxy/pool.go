package proxy

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"ai-web-free/httpclient/bogdanfinn"

	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

const (
	defaultFailThreshold   = 3
	defaultCooldown        = 60 * time.Second
	defaultMaxCooldown     = 300 * time.Second
	singleNodeSoftCooldown = 15 * time.Second
	defaultProbeURL        = "https://chatgpt.com/cdn-cgi/trace"
	defaultProbeTimeout    = 6 * time.Second
)

// 测活健康态（Health）：与调度状态（Status: active / cooling / disabled）解耦，
// 仅描述「最近一次测活或真实请求」的连通性结论，供管理台与 MCP 消费方精确区分展示。
const (
	// HealthUnchecked 表示进程启动后尚未测活过（绝不等于在线可用）。
	HealthUnchecked = "unchecked"
	// HealthHealthy 表示最近一次测活或请求成功。
	HealthHealthy = "healthy"
	// HealthFailed 表示最近一次测活或请求失败（冷却期满后可能已重新参与调度，但在再次成功前仍视为异常）。
	HealthFailed = "failed"
)

// DeriveHealth 由「是否测活过」与「最近错误」推导测活健康态（用于持久化记录等无内存状态的节点）。
func DeriveHealth(checked bool, lastErr string) string {
	if !checked {
		return HealthUnchecked
	}
	if strings.TrimSpace(lastErr) != "" {
		return HealthFailed
	}
	return HealthHealthy
}

// BreakerPolicy 控制代理池熔断阈值、基础冷却、指数退避、单节点保护与探活参数。
type BreakerPolicy struct {
	FailThreshold     int           `json:"fail_threshold"`
	Cooldown          time.Duration `json:"cooldown"`
	BackoffEnabled    bool          `json:"backoff_enabled"`
	MaxCooldown       time.Duration `json:"max_cooldown"`
	SingleNodeProtect bool          `json:"single_node_protect"`
	ProbeURL          string        `json:"probe_url"`
	ProbeTimeout      time.Duration `json:"probe_timeout"`
}

// ProbeDetail 封装单次代理节点测活返回的延迟、HTTP 状态码、出口 IP 与识别地区。
type ProbeDetail struct {
	LatencyMs      int64  `json:"latency_ms"`
	StatusCode     int    `json:"status_code,omitempty"`
	ExitIP         string `json:"exit_ip,omitempty"`
	DetectedRegion string `json:"detected_region,omitempty"`
	WAFBlocked     bool   `json:"waf_blocked,omitempty"`
}

// NodeMeta 描述代理节点的 Profile 归属与机场/手工节点元数据。
type NodeMeta struct {
	ID             string `json:"id,omitempty"`
	Profile        string `json:"profile,omitempty"`
	NodeName       string `json:"node_name,omitempty"`
	Region         string `json:"region,omitempty"`
	Source         string `json:"source,omitempty"`
	Port           int    `json:"port,omitempty"`
	Protocol       string `json:"protocol,omitempty"`
	Remark         string `json:"remark,omitempty"`
	Enabled        *bool  `json:"enabled,omitempty"`
	ExitIP         string `json:"exit_ip,omitempty"`
	DetectedRegion string `json:"detected_region,omitempty"`
}

// NodeStatus 描述单个出口代理节点的实时健康状态、元数据与绑定统计。
// Status 为调度状态（是否参与请求调度），Health 为测活健康状态，两者相互独立：
// Status=active 仅代表节点在调度池内，展示「在线可用」前必须同时满足 Health=healthy。
type NodeStatus struct {
	ID                   string         `json:"id,omitempty"`
	URL                  string         `json:"url"`
	Profile              string         `json:"profile,omitempty"`
	NodeName             string         `json:"node_name,omitempty"`
	Region               string         `json:"region,omitempty"`
	Source               string         `json:"source,omitempty"`
	Port                 int            `json:"port,omitempty"`
	Protocol             string         `json:"protocol,omitempty"`
	Remark               string         `json:"remark,omitempty"`
	Enabled              bool           `json:"enabled"`
	ExitIP               string         `json:"exit_ip,omitempty"`
	DetectedRegion       string         `json:"detected_region,omitempty"`
	Status               string         `json:"status"` // 调度状态: "active" | "cooling" | "disabled"
	Health               string         `json:"health"` // 测活健康状态: "healthy" | "failed" | "unchecked"
	InRuntimePool        bool           `json:"in_runtime_pool"`
	WAFBlocked           bool           `json:"waf_blocked,omitempty"`
	LatencyMs            int64          `json:"latency_ms"`
	ConsecutiveErrors    int            `json:"consecutive_errors"`
	TotalFailures        int64          `json:"total_failures"`
	LastChecked          string         `json:"last_checked,omitempty"`
	LastError            string         `json:"last_error,omitempty"`
	CooldownUntil        string         `json:"cooldown_until,omitempty"`
	CooldownRemainingSec int64          `json:"cooldown_remaining_sec,omitempty"`
	BoundAccounts        int            `json:"bound_accounts"`
	BoundByProvider      map[string]int `json:"bound_by_provider,omitempty"`
}

type nodeState struct {
	meta              NodeMeta
	status            string
	health            string // "" 视为 unchecked（见 DeriveHealth / healthStateLocked）
	wafBlocked        bool
	latencyMs         int64
	consecutiveErrors int
	tripCount         int
	totalFailures     int64
	lastChecked       time.Time
	lastError         string
	cooldownUntil     time.Time
}

// healthStateLocked 返回节点的测活健康态；未显式记录时按「是否测活过 + 最近错误」回退推导。
func (st *nodeState) healthStateLocked() string {
	if st.health != "" {
		return st.health
	}
	return DeriveHealth(!st.lastChecked.IsZero(), st.lastError)
}

// DisplayState 返回节点面向用户的 5 态展示状态：
// disabled（已停用）/ cooling（熔断冷却）/ failed（测活异常）/ unchecked（未检测）/ healthy（在线可用）。
// 优先级：停用 > 熔断 > 测活健康；Status=active 但 Health 非 healthy 的节点绝不会被归为 healthy。
func (n NodeStatus) DisplayState() string {
	if n.Status == "disabled" || !n.Enabled {
		return "disabled"
	}
	if n.Status == "cooling" {
		return "cooling"
	}
	switch n.HealthState() {
	case HealthHealthy:
		return "healthy"
	case HealthFailed:
		return "failed"
	default:
		return "unchecked"
	}
}

// HealthState 返回节点的测活健康态（healthy / failed / unchecked），兼容未携带 Health 的旧快照。
func (n NodeStatus) HealthState() string {
	if n.Health != "" {
		return n.Health
	}
	return DeriveHealth(n.LastChecked != "" || n.LatencyMs > 0, n.LastError)
}

// Pool 管理代理 IP 的分配、健康状态机与容灾切换。
type Pool struct {
	mu                sync.Mutex
	activeProfile     string
	cursor            int
	ipv4List          []string
	nodes             map[string]*nodeState
	failThreshold     int
	cooldown          time.Duration
	backoffEnabled    bool
	maxCooldown       time.Duration
	singleNodeProtect bool
	probeURL          string
	probeTimeout      time.Duration
}

func NewPool(ipv4Proxies []string) *Pool {
	if ipv4Proxies == nil {
		ipv4Proxies = []string{}
	}
	p := &Pool{
		activeProfile:     "home",
		ipv4List:          make([]string, 0, len(ipv4Proxies)),
		nodes:             make(map[string]*nodeState),
		failThreshold:     defaultFailThreshold,
		cooldown:          defaultCooldown,
		backoffEnabled:    true,
		maxCooldown:       defaultMaxCooldown,
		singleNodeProtect: true,
		probeURL:          defaultProbeURL,
		probeTimeout:      defaultProbeTimeout,
	}
	for _, raw := range ipv4Proxies {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		p.ipv4List = append(p.ipv4List, s)
		if _, exists := p.nodes[s]; !exists {
			p.nodes[s] = &nodeState{status: "active"}
		}
	}
	return p
}

// SetBreakerPolicy 热更新代理池熔断阈值、冷却时长、退避策略、单节点保护与探活端点。
func (p *Pool) SetBreakerPolicy(policy BreakerPolicy) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if policy.FailThreshold >= 1 && policy.FailThreshold <= 20 {
		p.failThreshold = policy.FailThreshold
	}
	if policy.Cooldown >= 5*time.Second && policy.Cooldown <= time.Hour {
		p.cooldown = policy.Cooldown
	}
	p.backoffEnabled = policy.BackoffEnabled
	if policy.MaxCooldown >= p.cooldown && policy.MaxCooldown <= 2*time.Hour {
		p.maxCooldown = policy.MaxCooldown
	} else if p.maxCooldown < p.cooldown {
		p.maxCooldown = p.cooldown
	}
	p.singleNodeProtect = policy.SingleNodeProtect
	if strings.TrimSpace(policy.ProbeURL) != "" {
		p.probeURL = strings.TrimSpace(policy.ProbeURL)
	}
	if policy.ProbeTimeout >= time.Second && policy.ProbeTimeout <= 30*time.Second {
		p.probeTimeout = policy.ProbeTimeout
	}
}

// BreakerPolicy 返回当前生效的代理熔断与探活策略。
func (p *Pool) BreakerPolicy() BreakerPolicy {
	p.mu.Lock()
	defer p.mu.Unlock()
	return BreakerPolicy{
		FailThreshold:     p.failThreshold,
		Cooldown:          p.cooldown,
		BackoffEnabled:    p.backoffEnabled,
		MaxCooldown:       p.maxCooldown,
		SingleNodeProtect: p.singleNodeProtect,
		ProbeURL:          p.probeURL,
		ProbeTimeout:      p.probeTimeout,
	}
}

// IsSingleNodeProtected 判断当前代理池是否处于「单节点保护模式」（仅 1 个活跃节点且开启保护）。
func (p *Pool) IsSingleNodeProtected() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.singleNodeProtect && len(p.ipv4List) == 1
}

// ActiveProfile 返回当前代理池生效的 Runtime Profile 名称。
func (p *Pool) ActiveProfile() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.activeProfile == "" {
		return "home"
	}
	return p.activeProfile
}

// SetActiveProfile 设置当前代理池生效的 Runtime Profile。
func (p *Pool) SetActiveProfile(profile string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	clean := strings.ToLower(strings.TrimSpace(profile))
	if clean == "" {
		clean = "home"
	}
	p.activeProfile = clean
}

// SetNodeMetas 批量注入代理节点的元数据（Profile、机场节点名、地区、端口号）。
func (p *Pool) SetNodeMetas(metas map[string]NodeMeta) {
	if len(metas) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for rawURL, meta := range metas {
		u := strings.TrimSpace(rawURL)
		if u == "" {
			continue
		}
		st := p.ensureNodeLocked(u)
		st.meta = meta
	}
}

// Allocate 返回一个代理 IP，优先选择健康节点按 round-robin 轮询。
func (p *Pool) Allocate() string {
	return p.AllocateHealthy(nil)
}

// AllocateHealthy 跳过 exclude 集合与冷却期内的失效代理；若全部冷却则返回任一非 exclude 代理兜底。
func (p *Pool) AllocateHealthy(exclude map[string]bool) string {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.ipv4List) == 0 {
		return ""
	}

	now := time.Now()
	p.recoverExpiredLocked(now)

	// 第 1 轮：找健康且不在 exclude 中的节点
	for i := 0; i < len(p.ipv4List); i++ {
		idx := (p.cursor + i) % len(p.ipv4List)
		candidate := p.ipv4List[idx]
		if exclude != nil && exclude[candidate] {
			continue
		}
		st := p.ensureNodeLocked(candidate)
		if st.status == "active" {
			p.cursor = (idx + 1) % len(p.ipv4List)
			return candidate
		}
	}

	// 第 2 轮：兜底非 exclude 节点
	for i := 0; i < len(p.ipv4List); i++ {
		idx := (p.cursor + i) % len(p.ipv4List)
		candidate := p.ipv4List[idx]
		if exclude != nil && exclude[candidate] {
			continue
		}
		p.cursor = (idx + 1) % len(p.ipv4List)
		return candidate
	}
	return ""
}

// AllocateStrictlyHealthy 仅在存在真正健康的替代节点时返回节点，严禁兜底回退到冷却或失败节点。
// 严格健康判定：节点不在 exclude 集合内、未显式禁用、status == "active"、非 HealthFailed、无连续失败计数、无未清空的最近错误且未被标记为 WAF 拦截。
// 若无符合条件的健康节点则返回 ""，调用方应跳过迁移并保持账号原绑定不动。
func (p *Pool) AllocateStrictlyHealthy(exclude map[string]bool) string {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.ipv4List) == 0 {
		return ""
	}

	now := time.Now()
	p.recoverExpiredLocked(now)

	for i := 0; i < len(p.ipv4List); i++ {
		idx := (p.cursor + i) % len(p.ipv4List)
		candidate := p.ipv4List[idx]
		if exclude != nil && exclude[candidate] {
			continue
		}
		st := p.ensureNodeLocked(candidate)
		if isNodeStrictlyHealthyLocked(st) {
			p.cursor = (idx + 1) % len(p.ipv4List)
			return candidate
		}
	}
	return ""
}

func isNodeStrictlyHealthyLocked(st *nodeState) bool {
	if st == nil {
		return false
	}
	if st.meta.Enabled != nil && !*st.meta.Enabled {
		return false
	}
	return st.status == "active" &&
		st.healthStateLocked() != HealthFailed &&
		st.consecutiveErrors == 0 &&
		strings.TrimSpace(st.lastError) == "" &&
		!st.wafBlocked
}

// Release 回收一个代理 IP。
func (p *Pool) Release(ip string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ip != "" {
		log.Printf("[proxy] released %s", ip)
	}
}

// Count 返回可用 IPv4 代理数量。
func (p *Pool) Count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.ipv4List)
}

// List 返回当前代理池列表副本。
func (p *Pool) List() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.ipv4List))
	copy(out, p.ipv4List)
	return out
}

// Contains 检查指定代理是否在当前池列表中。
func (p *Pool) Contains(proxyURL string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, item := range p.ipv4List {
		if item == proxyURL {
			return true
		}
	}
	return false
}

// Replace 动态替换代理池列表，保留仍存在节点的历史健康信息。
func (p *Pool) Replace(proxies []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	nextList := make([]string, 0, len(proxies))
	seen := make(map[string]bool, len(proxies))
	for _, raw := range proxies {
		s := strings.TrimSpace(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		nextList = append(nextList, s)
		p.ensureNodeLocked(s)
	}
	p.ipv4List = nextList
	p.cursor = 0
}

// RenameNodeURL 当节点 URL 被原地编辑修改时，同步更新内存池中的槽位与元数据并清空陈旧失败状态。
func (p *Pool) RenameNodeURL(oldURL, newURL string, meta NodeMeta) {
	oldClean := strings.TrimSpace(oldURL)
	newClean := strings.TrimSpace(newURL)
	if oldClean == "" || newClean == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if oldClean == newClean {
		st := p.ensureNodeLocked(newClean)
		st.meta = meta
		return
	}
	found := false
	for i, item := range p.ipv4List {
		if item == oldClean {
			p.ipv4List[i] = newClean
			found = true
			break
		}
	}
	delete(p.nodes, oldClean)
	st := &nodeState{
		meta:   meta,
		status: "active",
	}
	p.nodes[newClean] = st
	if !found {
		p.ipv4List = append(p.ipv4List, newClean)
	}
}

// ResetNode 立即解除单个节点的熔断状态并恢复为可用（清空连续错误、退避次数、冷却截止时间与上次错误）。
// 解除后节点回到调度池但尚未重新测活，因此健康态归为 unchecked（未检测）而非在线可用。
func (p *Pool) ResetNode(proxyURL string) bool {
	u := strings.TrimSpace(proxyURL)
	if u == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.nodes[u]
	if !ok {
		return false
	}
	p.resetNodeStateLocked(st)
	return true
}

func (p *Pool) resetNodeStateLocked(st *nodeState) {
	st.status = "active"
	st.wafBlocked = false
	st.consecutiveErrors = 0
	st.tripCount = 0
	st.cooldownUntil = time.Time{}
	st.lastError = ""
	st.health = HealthUnchecked
	st.latencyMs = 0
}

// ResetAllCooling 一键解除当前代理池中全部处于熔断冷却状态的节点，返回恢复的节点数量。
func (p *Pool) ResetAllCooling() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	recovered := 0
	for _, u := range p.ipv4List {
		st, ok := p.nodes[u]
		if !ok {
			continue
		}
		if st.status == "cooling" || st.consecutiveErrors > 0 || !st.cooldownUntil.IsZero() {
			p.resetNodeStateLocked(st)
			recovered++
		}
	}
	return recovered
}

// ReportSuccess 重置代理连续失败计数与退避阶梯，并标记为健康（最近一次请求成功）。
func (p *Pool) ReportSuccess(proxyURL string, latencyMs int64) {
	if proxyURL == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.ensureNodeLocked(proxyURL)
	st.status = "active"
	st.wafBlocked = false
	st.consecutiveErrors = 0
	st.tripCount = 0
	st.lastError = ""
	st.cooldownUntil = time.Time{}
	st.health = HealthHealthy
	st.lastChecked = time.Now()
	if latencyMs > 0 {
		st.latencyMs = latencyMs
	}
}

// ReportFailure 上报一次代理传输错误，连续达到阈值则熔断并进入冷却，返回本次是否触发熔断。
func (p *Pool) ReportFailure(proxyURL, errMsg string) bool {
	return p.ReportFailureWithKind(proxyURL, errMsg, false)
}

// ReportFailureWithKind 上报一次代理错误（区分普通传输故障与业务 WAF 403 拦截）。
// 关键修复：若节点已处于冷却期内，绝不再重复推迟 cooldownUntil（消除滑动续期死锁）；
// 在单节点保护模式下，WAF 403 仅记录告警不锁死唯一代理，传输错误仅施加短软冷却（15s）。
func (p *Pool) ReportFailureWithKind(proxyURL, errMsg string, isWAF bool) bool {
	if proxyURL == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	p.recoverExpiredLocked(now)

	st := p.ensureNodeLocked(proxyURL)
	st.totalFailures++
	st.lastError = strings.TrimSpace(errMsg)
	st.lastChecked = now
	st.health = HealthFailed
	st.latencyMs = 0
	if isWAF {
		st.wafBlocked = true
	}

	// 已处于冷却期内的节点，不再延长 cooldownUntil，彻底根除滑动续期死锁。
	if st.status == "cooling" && !st.cooldownUntil.IsZero() && now.Before(st.cooldownUntil) {
		return false
	}

	// 单节点保护模式下，业务层 WAF 403 仅做诊断标记，不熔断唯一的出口代理。
	if isWAF && p.singleNodeProtect && len(p.ipv4List) <= 1 {
		return false
	}

	st.consecutiveErrors++
	if st.consecutiveErrors >= p.failThreshold {
		wasActive := st.status == "active"
		cd := p.computeCooldownLocked(st.tripCount)
		st.tripCount++
		st.status = "cooling"
		st.cooldownUntil = now.Add(cd)
		return wasActive
	}
	return false
}

func (p *Pool) computeCooldownLocked(tripCount int) time.Duration {
	if p.singleNodeProtect && len(p.ipv4List) <= 1 {
		if p.cooldown < singleNodeSoftCooldown {
			return p.cooldown
		}
		return singleNodeSoftCooldown
	}
	cd := p.cooldown
	if cd <= 0 {
		cd = defaultCooldown
	}
	if p.backoffEnabled && tripCount > 0 {
		shift := tripCount
		if shift > 4 {
			shift = 4
		}
		scaled := cd * time.Duration(1<<shift)
		maxCD := p.maxCooldown
		if maxCD < cd {
			maxCD = cd
		}
		if scaled > maxCD {
			scaled = maxCD
		}
		cd = scaled
	}
	return cd
}

// IsHealthy 判断代理当前是否处于可用状态（冷却期满自动恢复）。
func (p *Pool) IsHealthy(proxyURL string) bool {
	if proxyURL == "" {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	p.recoverExpiredLocked(now)
	st, ok := p.nodes[proxyURL]
	if !ok {
		return false
	}
	return st.status == "active"
}

// IsUsableForAdmin 判断代理是否允许管理台绑定或登录使用（健康或处于单节点软保护模式）。
func (p *Pool) IsUsableForAdmin(proxyURL string) bool {
	if proxyURL == "" {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	p.recoverExpiredLocked(now)
	st, ok := p.nodes[proxyURL]
	if !ok {
		return false
	}
	if st.status == "active" {
		return true
	}
	return p.singleNodeProtect && len(p.ipv4List) <= 1
}

// Snapshots 返回所有节点健康快照与绑定账号数。
func (p *Pool) Snapshots(boundCounts map[string]int) []NodeStatus {
	return p.SnapshotsWithProviderCounts(boundCounts, nil)
}

// SnapshotsWithProviderCounts 返回所有节点健康快照、总绑定数及按供应商拆分的绑定明细。
func (p *Pool) SnapshotsWithProviderCounts(boundCounts map[string]int, byProvider map[string]map[string]int) []NodeStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	p.recoverExpiredLocked(now)

	out := make([]NodeStatus, 0, len(p.ipv4List))
	for _, u := range p.ipv4List {
		st := p.ensureNodeLocked(u)
		out = append(out, p.buildNodeStatusLocked(u, st, now, boundCounts[u], byProvider[u]))
	}
	return out
}

// SnapshotOf 返回指定 URL 在内存池中的实时快照（若存在）。
func (p *Pool) SnapshotOf(proxyURL string, boundCount int, provCounts map[string]int) (NodeStatus, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	p.recoverExpiredLocked(now)
	st, ok := p.nodes[strings.TrimSpace(proxyURL)]
	if !ok {
		return NodeStatus{}, false
	}
	return p.buildNodeStatusLocked(strings.TrimSpace(proxyURL), st, now, boundCount, provCounts), true
}

func (p *Pool) buildNodeStatusLocked(u string, st *nodeState, now time.Time, boundCount int, provCounts map[string]int) NodeStatus {
	prof := st.meta.Profile
	if prof == "" {
		prof = p.activeProfile
	}
	enabled := true
	if st.meta.Enabled != nil {
		enabled = *st.meta.Enabled
	}
	region := st.meta.Region
	if region == "" && st.meta.DetectedRegion != "" {
		region = st.meta.DetectedRegion
	}
	proto := st.meta.Protocol
	if proto == "" {
		if parsed, err := url.Parse(u); err == nil && parsed.Scheme != "" {
			proto = strings.ToLower(parsed.Scheme)
		}
	}
	item := NodeStatus{
		ID:                st.meta.ID,
		URL:               u,
		Profile:           prof,
		NodeName:          st.meta.NodeName,
		Region:            region,
		Source:            st.meta.Source,
		Port:              st.meta.Port,
		Protocol:          proto,
		Remark:            st.meta.Remark,
		Enabled:           enabled,
		ExitIP:            st.meta.ExitIP,
		DetectedRegion:    st.meta.DetectedRegion,
		Status:            st.status,
		Health:            st.healthStateLocked(),
		InRuntimePool:     true,
		WAFBlocked:        st.wafBlocked,
		LatencyMs:         st.latencyMs,
		ConsecutiveErrors: st.consecutiveErrors,
		TotalFailures:     st.totalFailures,
		LastError:         st.lastError,
		BoundAccounts:     boundCount,
	}
	if len(provCounts) > 0 {
		cp := make(map[string]int, len(provCounts))
		for k, v := range provCounts {
			if v > 0 {
				cp[k] = v
			}
		}
		if len(cp) > 0 {
			item.BoundByProvider = cp
		}
	}
	if !st.lastChecked.IsZero() {
		item.LastChecked = st.lastChecked.Format(time.RFC3339)
	}
	if !st.cooldownUntil.IsZero() && now.Before(st.cooldownUntil) {
		item.CooldownUntil = st.cooldownUntil.Format(time.RFC3339)
		rem := int64(st.cooldownUntil.Sub(now).Seconds())
		if rem < 1 {
			rem = 1
		}
		item.CooldownRemainingSec = rem
	}
	return item
}

// ProbeFn 定义单节点连通性探测器，返回延迟毫秒数或错误。
type ProbeFn func(ctx context.Context, proxyURL string) (int64, error)

// ProbeAll 并发探测当前所有代理节点的连通性与延迟（保持向后兼容签名）。
func (p *Pool) ProbeAll(ctx context.Context, probeFn ProbeFn, boundCounts map[string]int) []NodeStatus {
	if probeFn == nil {
		return p.ProbeAllDetailed(ctx, boundCounts, nil)
	}
	list := p.List()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 5)

	for _, proxyURL := range list {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			latency, err := probeFn(ctx, u)
			if err != nil {
				p.mu.Lock()
				p.applyProbeResultLocked(u, time.Now(), ProbeDetail{}, err, true)
				p.mu.Unlock()
			} else {
				p.ReportSuccess(u, latency)
			}
		}(proxyURL)
	}
	wg.Wait()
	return p.Snapshots(boundCounts)
}

// ProbeAllDetailed 使用当前配置的探活目标与超时并发探测全池节点，并自动解析出口 IP 与地区。
func (p *Pool) ProbeAllDetailed(ctx context.Context, boundCounts map[string]int, byProvider map[string]map[string]int) []NodeStatus {
	policy := p.BreakerPolicy()
	list := p.List()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 5)

	for _, proxyURL := range list {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			_, _ = p.ProbeOne(ctx, u, true, policy.ProbeURL, policy.ProbeTimeout)
		}(proxyURL)
	}
	wg.Wait()
	return p.SnapshotsWithProviderCounts(boundCounts, byProvider)
}

// ProbeOne 对单个代理节点发起连通性、延迟与出口 IP/地区测活；支持仅测活不直接硬熔断（tripOnFailure=false）。
// 无论成功或失败都会记录 last_checked：成功时清空 last_error 并写入 latency_ms，失败时写入 last_error 并将 latency_ms 置 0。
// 返回的 error 仅为调用方的结果通知，池内状态已同步更新。
func (p *Pool) ProbeOne(ctx context.Context, proxyURL string, tripOnFailure bool, targetURL string, timeout time.Duration) (ProbeDetail, error) {
	u := strings.TrimSpace(proxyURL)
	policy := p.BreakerPolicy()
	if strings.TrimSpace(targetURL) == "" {
		targetURL = policy.ProbeURL
	}
	if timeout <= 0 {
		timeout = policy.ProbeTimeout
	}
	detail, err := ProbeURLWithDetail(ctx, u, targetURL, timeout)

	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.nodes[u]; !exists {
		return detail, err
	}
	p.applyProbeResultLocked(u, time.Now(), detail, err, tripOnFailure)
	return detail, err
}

// applyProbeResultLocked 将一次测活结论落入节点状态（调用方须持有 p.mu，且节点已存在于池中）。
func (p *Pool) applyProbeResultLocked(u string, now time.Time, detail ProbeDetail, probeErr error, tripOnFailure bool) {
	st := p.ensureNodeLocked(u)
	st.lastChecked = now
	if detail.ExitIP != "" {
		st.meta.ExitIP = detail.ExitIP
	}
	if detail.DetectedRegion != "" {
		st.meta.DetectedRegion = detail.DetectedRegion
		if st.meta.Region == "" {
			st.meta.Region = detail.DetectedRegion
		}
	}
	if probeErr != nil {
		st.totalFailures++
		st.lastError = strings.TrimSpace(probeErr.Error())
		st.health = HealthFailed
		st.latencyMs = 0
		st.wafBlocked = detail.WAFBlocked
		if tripOnFailure && !(detail.WAFBlocked && p.singleNodeProtect && len(p.ipv4List) <= 1) {
			if st.status != "cooling" || st.cooldownUntil.IsZero() || !now.Before(st.cooldownUntil) {
				st.consecutiveErrors = p.failThreshold
				st.status = "cooling"
				st.cooldownUntil = now.Add(p.computeCooldownLocked(st.tripCount))
				st.tripCount++
			}
		}
		return
	}
	st.status = "active"
	st.wafBlocked = detail.WAFBlocked
	st.consecutiveErrors = 0
	st.tripCount = 0
	st.lastError = ""
	st.health = HealthHealthy
	st.cooldownUntil = time.Time{}
	st.latencyMs = detail.LatencyMs
}

// ParseCloudflareTrace 解析 Cloudflare /cdn-cgi/trace 响应体中的真实出口 IP (ip=) 与国家/地区代码 (loc=)。
func ParseCloudflareTrace(body string) (exitIP, region string) {
	for _, rawLine := range strings.Split(body, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "ip=") {
			exitIP = strings.TrimSpace(strings.TrimPrefix(line, "ip="))
		} else if strings.HasPrefix(line, "loc=") {
			loc := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(line, "loc=")))
			if loc == "GB" {
				loc = "UK"
			}
			if loc != "" && loc != "XX" && loc != "T1" {
				region = loc
			}
		}
	}
	return exitIP, region
}

// ProbeURLWithDetail 对指定代理执行 TCP + HTTPS 测活，并尝试解析出口 IP、地区与 WAF 拦截状态。
func ProbeURLWithDetail(ctx context.Context, proxyURL, targetURL string, timeout time.Duration) (ProbeDetail, error) {
	var detail ProbeDetail
	u, err := url.Parse(strings.TrimSpace(proxyURL))
	if err != nil || u.Host == "" {
		return detail, fmt.Errorf("invalid proxy url: %q", proxyURL)
	}
	if strings.TrimSpace(targetURL) == "" {
		targetURL = defaultProbeURL
	}
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	start := time.Now()
	dialTimeout := 3 * time.Second
	if timeout < dialTimeout {
		dialTimeout = timeout
	}
	dialer := &net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return detail, fmt.Errorf("proxy dial failed: %w", err)
	}
	_ = conn.Close()

	timeoutSec := int(timeout.Seconds())
	if timeoutSec < 1 {
		timeoutSec = 1
	}
	baseClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(),
		tls_client.WithTimeoutSeconds(timeoutSec),
		tls_client.WithClientProfile(profiles.Chrome_150),
	)
	if err != nil {
		detail.LatencyMs = maxInt64(time.Since(start).Milliseconds(), 1)
		return detail, nil
	}
	tc := &bogdanfinn.TlsClient{Client: baseClient}
	if err := tc.SetProxy(proxyURL); err != nil {
		return detail, err
	}
	resp, err := tc.Request(http.MethodGet, targetURL, nil, nil, nil)
	if err != nil {
		return detail, fmt.Errorf("upstream reachability failed: %w", err)
	}
	defer resp.Body.Close()

	detail.StatusCode = resp.StatusCode
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	bodyStr := string(bodyBytes)
	if strings.Contains(bodyStr, "ip=") || strings.Contains(bodyStr, "loc=") {
		detail.ExitIP, detail.DetectedRegion = ParseCloudflareTrace(bodyStr)
	}
	latency := maxInt64(time.Since(start).Milliseconds(), 1)
	detail.LatencyMs = latency

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusServiceUnavailable {
		lower := strings.ToLower(bodyStr)
		if strings.Contains(lower, "cloudflare") || strings.Contains(lower, "just a moment") || strings.Contains(lower, "cf-ray") || resp.StatusCode == http.StatusForbidden {
			detail.WAFBlocked = true
			return detail, fmt.Errorf("upstream WAF/Cloudflare blocked (HTTP %d)", resp.StatusCode)
		}
	}
	if resp.StatusCode >= 500 {
		return detail, fmt.Errorf("upstream probe returned HTTP %d", resp.StatusCode)
	}
	return detail, nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// DefaultProbeFunc 先验证代理 URL 与 TCP 可达性，再通过代理发起轻量 HTTPS 请求测试出站延迟。
func DefaultProbeFunc(ctx context.Context, proxyURL string) (int64, error) {
	detail, err := ProbeURLWithDetail(ctx, proxyURL, defaultProbeURL, defaultProbeTimeout)
	return detail.LatencyMs, err
}

func (p *Pool) ensureNodeLocked(u string) *nodeState {
	st, ok := p.nodes[u]
	if !ok {
		st = &nodeState{status: "active"}
		p.nodes[u] = st
	}
	return st
}

func (p *Pool) recoverExpiredLocked(now time.Time) {
	for _, st := range p.nodes {
		if st.status == "cooling" && !st.cooldownUntil.IsZero() && !now.Before(st.cooldownUntil) {
			// 冷却期满仅恢复调度资格（半开重试）；最近一次测活/请求仍是失败，
			// 因此保留 lastError 与 health=failed，直至再次成功前不得展示为「在线可用」。
			st.status = "active"
			st.consecutiveErrors = 0
			st.cooldownUntil = time.Time{}
		}
	}
}
