package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"sort"
	"strings"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ResolveMultiportEnabled 计算指定 Profile 的多端代理显式启用状态（DB Profile > DB Global > Env > Config > 存量 vps 兼容）。
func ResolveMultiportEnabled(database *gorm.DB, cfg *config.Config, profile string) bool {
	normProfile := db.NormalizeProfileName(profile)
	if database != nil {
		secret := config.ResolveSettingsSecret(cfg)
		if profRecs, err := db.LoadSystemSettingsByScope(database, normProfile); err == nil {
			if rec, ok := profRecs["CLASH_MULTIPORT_ENABLED"]; ok {
				if plain, decErr := db.DecodeSettingValue(rec, secret); decErr == nil {
					return strings.EqualFold(strings.TrimSpace(plain), "true")
				}
			}
		}
		if globalRecs, err := db.LoadSystemSettingsByScope(database, "global"); err == nil {
			if rec, ok := globalRecs["CLASH_MULTIPORT_ENABLED"]; ok {
				if plain, decErr := db.DecodeSettingValue(rec, secret); decErr == nil {
					return strings.EqualFold(strings.TrimSpace(plain), "true")
				}
			}
		}
	}
	if envVal, ok := config.LookupInitialEnv("CLASH_MULTIPORT_ENABLED"); ok {
		return strings.EqualFold(strings.TrimSpace(envVal), "true")
	}
	if cfg != nil && cfg.ClashMultiportEnabled {
		return true
	}
	// 向后兼容：若存量 vps Profile 已有 clash_sub 节点且未显式配置开关，默认平滑兼容启用
	if normProfile == "vps" && database != nil {
		if recs, err := db.LoadProxyRecordsByProfile(database, normProfile); err == nil {
			for _, r := range recs {
				if r.Source == "clash_sub" {
					return true
				}
			}
		}
	}
	return false
}

// LoadEffectiveMultiportClashRecords 查找指定 Profile 应使用的 Mihomo 多端代理节点（source='clash_sub'）。
// 若目标 Profile 自身已有 clash_sub 记录，则仅返回其自身记录；
// 若目标 Profile 无 clash_sub 记录，则按 CLASH_SUB_PROFILE -> vps -> 其余含多端节点的 Profile 顺序回退，
// 解决本地运行 Profile（如 home）与订阅同步目标 Profile（默认 vps）脱节导致绑定弹窗看不到 Mihomo 列表的问题。
func LoadEffectiveMultiportClashRecords(database *gorm.DB, cfg *config.Config, targetProf string) ([]db.ProxyNodeRecord, string) {
	if database == nil {
		return nil, ""
	}
	normTarget := db.NormalizeProfileName(targetProf)
	filterClash := func(recs []db.ProxyNodeRecord) []db.ProxyNodeRecord {
		var out []db.ProxyNodeRecord
		for _, r := range recs {
			if r.Source == "clash_sub" && strings.TrimSpace(r.URL) != "" {
				out = append(out, r)
			}
		}
		return out
	}

	if ownRecs, err := db.LoadAllProxyRecordsByProfile(database, normTarget); err == nil {
		if ownClash := filterClash(ownRecs); len(ownClash) > 0 {
			return ownClash, normTarget
		}
	}

	candidates := make([]string, 0, 4)
	seenProf := map[string]bool{normTarget: true}
	addCand := func(p string) {
		norm := db.NormalizeProfileName(p)
		if strings.TrimSpace(p) == "" || seenProf[norm] {
			return
		}
		seenProf[norm] = true
		candidates = append(candidates, norm)
	}
	if cfg != nil && strings.TrimSpace(cfg.ClashSubProfile) != "" {
		addCand(cfg.ClashSubProfile)
	}
	addCand("vps")
	for _, prof := range db.ListProxyProfiles(database) {
		if prof.ClashCount > 0 {
			addCand(prof.Profile)
		}
	}

	for _, prof := range candidates {
		if recs, err := db.LoadAllProxyRecordsByProfile(database, prof); err == nil {
			if clashRecs := filterClash(recs); len(clashRecs) > 0 {
				return clashRecs, prof
			}
		}
	}
	return nil, ""
}

// boundProxyCountsAcrossProviders 跨全部实现 ProxyAwareProvider 的供应商聚合各代理 URL 绑定账号数与分渠道明细。
func (h *AdminHandler) boundProxyCountsAcrossProviders() (map[string]int, map[string]map[string]int) {
	totals := make(map[string]int)
	byProvider := make(map[string]map[string]int)

	seenChatGPT := false
	if h.registry != nil {
		for _, desc := range h.registry.ListDescriptors() {
			p, ok := h.registry.Get(desc.ID)
			if !ok || p == nil {
				continue
			}
			aware, ok := p.(provider.ProxyAwareProvider)
			if !ok {
				continue
			}
			if desc.ID == "chatgpt" {
				seenChatGPT = true
			}
			for rawURL, cnt := range aware.BoundProxyCounts() {
				u := strings.TrimSpace(rawURL)
				if u == "" || cnt <= 0 {
					continue
				}
				totals[u] += cnt
				if byProvider[u] == nil {
					byProvider[u] = make(map[string]int)
				}
				byProvider[u][desc.ID] += cnt
			}
		}
	}
	if !seenChatGPT {
		if pool := h.accountPool(); pool != nil {
			for rawURL, cnt := range pool.BoundProxyCounts() {
				u := strings.TrimSpace(rawURL)
				if u == "" || cnt <= 0 {
					continue
				}
				totals[u] += cnt
				if byProvider[u] == nil {
					byProvider[u] = make(map[string]int)
				}
				byProvider[u]["chatgpt"] += cnt
			}
		}
	}
	return totals, byProvider
}

func (h *AdminHandler) boundAccountsForProxy(proxyURL string) []provider.BoundAccountBrief {
	target := strings.TrimSpace(proxyURL)
	if target == "" {
		return nil
	}
	var out []provider.BoundAccountBrief
	seenChatGPT := false
	if h.registry != nil {
		for _, desc := range h.registry.ListDescriptors() {
			p, ok := h.registry.Get(desc.ID)
			if !ok || p == nil {
				continue
			}
			if aware, ok := p.(provider.ProxyAwareProvider); ok {
				if desc.ID == "chatgpt" {
					seenChatGPT = true
				}
				out = append(out, aware.BoundAccountsByProxy(target)...)
			}
		}
	}
	if !seenChatGPT {
		if pool := h.accountPool(); pool != nil {
			for _, snap := range pool.ListSnapshots("", "", "") {
				if strings.TrimSpace(snap.Proxy) == target {
					out = append(out, provider.BoundAccountBrief{
						ID:       snap.ID,
						Email:    snap.Email,
						Provider: "chatgpt",
						Status:   snap.Status,
					})
				}
			}
		}
	}
	return out
}

func (h *AdminHandler) rebindProxyURLAcrossProviders(profile, oldURL, newURL, newNodeName string) int {
	migrated := 0
	seenChatGPT := false
	if h.registry != nil {
		for _, desc := range h.registry.ListDescriptors() {
			p, ok := h.registry.Get(desc.ID)
			if !ok || p == nil {
				continue
			}
			if aware, ok := p.(provider.ProxyAwareProvider); ok {
				if desc.ID == "chatgpt" {
					seenChatGPT = true
				}
				if n, err := aware.RebindProxyURL(oldURL, newURL); err == nil {
					migrated += n
				}
			}
		}
	}
	if !seenChatGPT {
		if pool := h.accountPool(); pool != nil {
			for _, acct := range pool.AllPersistentAccounts() {
				if strings.TrimSpace(acct.Proxy) == strings.TrimSpace(oldURL) {
					if err := pool.RebindAccountProxy(acct, newURL); err == nil {
						_ = accounts.SaveAccountToDB(db.GetDB(), acct)
						migrated++
					}
				}
			}
		}
	}
	_, _ = db.UpdateAccountProfileProxyURL(db.GetDB(), profile, oldURL, newURL, newNodeName)
	return migrated
}

func (h *AdminHandler) reconcileProxiesAcrossProviders(shouldRebind func(string) bool, pickHealthy func(map[string]bool) string, persistProfile string) int {
	migrated := 0
	seenChatGPT := false
	if h.registry != nil {
		for _, desc := range h.registry.ListDescriptors() {
			p, ok := h.registry.Get(desc.ID)
			if !ok || p == nil {
				continue
			}
			if aware, ok := p.(provider.ProxyAwareProvider); ok {
				if desc.ID == "chatgpt" {
					seenChatGPT = true
				}
				migrated += aware.ReconcileProxies(shouldRebind, pickHealthy)
			}
		}
	}
	if !seenChatGPT {
		if pool := h.accountPool(); pool != nil {
			migrated += pool.ReconcileProxies(shouldRebind, pickHealthy)
		}
	}
	if migrated > 0 && strings.TrimSpace(persistProfile) != "" {
		if pool := h.accountPool(); pool != nil {
			updatedBindings := make(map[string]string)
			for _, acct := range pool.AllPersistentAccounts() {
				if k := accountStickyKey(acct); k != "" && acct.Proxy != "" {
					updatedBindings[k] = acct.Proxy
				}
			}
			_ = db.SaveAccountProfileProxiesBatch(db.GetDB(), persistProfile, updatedBindings)
		}
	}
	return migrated
}

// reconcileProxiesStrictlyHealthy 仅在存在真正健康的替代节点时跨渠道迁移受影响账号；
// 若无健康替代节点则跳过迁移并保持原绑定不动，返回 (migrated, skippedNoHealthy)。
func (h *AdminHandler) reconcileProxiesStrictlyHealthy(shouldRebind func(string) bool, persistProfile string) (int, int) {
	if h.proxyPool == nil {
		return 0, 0
	}
	skippedNoHealthy := 0
	migrated := h.reconcileProxiesAcrossProviders(
		shouldRebind,
		func(excl map[string]bool) string {
			next := h.proxyPool.AllocateStrictlyHealthy(excl)
			if next == "" {
				skippedNoHealthy++
			}
			return next
		},
		persistProfile,
	)
	return migrated, skippedNoHealthy
}

func recordToNodeMeta(r db.ProxyNodeRecord) proxy.NodeMeta {
	en := r.IsEnabled()
	return proxy.NodeMeta{
		ID:             r.ID,
		Profile:        r.Profile,
		NodeName:       r.NodeName,
		Region:         r.Region,
		Source:         r.Source,
		Port:           r.Port,
		Protocol:       r.Protocol,
		Remark:         r.Remark,
		Enabled:        &en,
		ExitIP:         r.ExitIP,
		DetectedRegion: r.DetectedRegion,
	}
}

// nodeStatusFromRecord 由持久化节点记录构造展示快照，用于不在运行内存池中的节点
// （非当前 Profile、人工停用或多端开关关闭）。status 仅表示是否参与调度；
// 测活健康由 Health 单独表达，避免把从未测活或最近测活失败的节点误报为「在线可用」。
func nodeStatusFromRecord(r db.ProxyNodeRecord, status string, boundCount int, provCounts map[string]int) proxy.NodeStatus {
	region := r.Region
	if region == "" && r.DetectedRegion != "" {
		region = r.DetectedRegion
	}
	health := proxy.DeriveHealth(r.HasBeenProbed(), r.LastError)
	item := proxy.NodeStatus{
		ID:              r.ID,
		URL:             strings.TrimSpace(r.URL),
		Profile:         r.Profile,
		NodeName:        r.NodeName,
		Region:          region,
		Source:          r.Source,
		Port:            r.Port,
		Protocol:        r.Protocol,
		Remark:          r.Remark,
		Enabled:         r.IsEnabled(),
		ExitIP:          r.ExitIP,
		DetectedRegion:  r.DetectedRegion,
		Status:          status,
		Health:          health,
		LastError:       r.LastError,
		BoundAccounts:   boundCount,
		BoundByProvider: provCounts,
	}
	// 仅在最近一次测活成功时展示延迟，避免沿用历史成功延迟误导判断。
	if health == proxy.HealthHealthy {
		item.LatencyMs = r.LatencyMs
	}
	if r.HasBeenProbed() {
		item.LastChecked = r.LastChecked.UTC().Format(time.RFC3339)
	}
	return item
}

// syncActivePoolFromDB 根据数据库最新记录、当前 Profile 的多端代理开关以及全局 PROXY_URL，无损刷新内存 proxyPool。
func (h *AdminHandler) syncActivePoolFromDB(profile string) {
	if h.proxyPool == nil {
		return
	}
	database := db.GetDB()
	if database == nil {
		return
	}
	normProfile := db.NormalizeProfileName(profile)
	mpEnabled := ResolveMultiportEnabled(database, h.cfg, normProfile)
	records, err := db.LoadProxyRecordsByProfile(database, normProfile)
	if err != nil {
		return
	}
	nextGlobalProxy := ""
	if h.cfg != nil {
		nextGlobalProxy = strings.TrimSpace(h.cfg.ProxyURL)
	}
	urls := make([]string, 0, len(records)+1)
	seen := make(map[string]bool, len(records)+1)
	metas := make(map[string]proxy.NodeMeta, len(records)+1)
	hasOwnClash := false
	for _, r := range records {
		if r.Source == "clash_sub" {
			hasOwnClash = true
			if !mpEnabled {
				continue
			}
		}
		u := strings.TrimSpace(r.URL)
		if u == "" || seen[u] {
			continue
		}
		if r.Source == "env_seed" && u != nextGlobalProxy {
			continue
		}
		seen[u] = true
		urls = append(urls, u)
		metas[u] = recordToNodeMeta(r)
	}
	// 当多端代理已启用且当前 Profile 自身尚未写入 clash_sub 节点时，自动纳入已生成的 Mihomo 多端节点（例如默认同步到 vps 的节点）。
	if mpEnabled && !hasOwnClash {
		if fallbackClash, srcProf := LoadEffectiveMultiportClashRecords(database, h.cfg, normProfile); len(fallbackClash) > 0 && srcProf != normProfile {
			for _, r := range fallbackClash {
				if !r.IsEnabled() {
					continue
				}
				u := strings.TrimSpace(r.URL)
				if u == "" || seen[u] {
					continue
				}
				seen[u] = true
				urls = append(urls, u)
				metas[u] = recordToNodeMeta(r)
			}
		}
	}
	if nextGlobalProxy != "" && !seen[nextGlobalProxy] {
		en := true
		seen[nextGlobalProxy] = true
		urls = append(urls, nextGlobalProxy)
		metas[nextGlobalProxy] = proxy.NodeMeta{
			Profile:  normProfile,
			NodeName: "默认全局代理 (PROXY_URL)",
			Source:   "env_seed",
			Enabled:  &en,
		}
	}
	h.proxyPool.SetActiveProfile(normProfile)
	h.proxyPool.Replace(urls)
	h.proxyPool.SetNodeMetas(metas)
}

// buildAllProfileNodesView 合并数据库全量节点（含停用节点与未启用的多端节点）及内存池实时状态，供代理中心与号池选择器使用。
func (h *AdminHandler) buildAllProfileNodesView(viewProf, activeProf string, mpEnabled bool) ([]proxy.NodeStatus, int, string, int) {
	database := db.GetDB()
	boundTotals, boundByProv := h.boundProxyCountsAcrossProviders()
	multiportCount := 0
	multiportSourceProfile := ""
	otherProfileMultiportCount := 0

	if database == nil {
		if h.proxyPool != nil && viewProf == activeProf {
			snaps := h.proxyPool.SnapshotsWithProviderCounts(boundTotals, boundByProv)
			for _, n := range snaps {
				if n.Source == "clash_sub" {
					multiportCount++
				}
			}
			if multiportCount > 0 {
				multiportSourceProfile = viewProf
			}
			return snaps, multiportCount, multiportSourceProfile, 0
		}
		return []proxy.NodeStatus{}, 0, "", 0
	}

	records, _ := db.LoadAllProxyRecordsByProfile(database, viewProf)
	hasOwnClash := false
	for _, r := range records {
		if r.Source == "clash_sub" && strings.TrimSpace(r.URL) != "" {
			hasOwnClash = true
			break
		}
	}

	var fallbackClash []db.ProxyNodeRecord
	if !hasOwnClash {
		var srcProf string
		fallbackClash, srcProf = LoadEffectiveMultiportClashRecords(database, h.cfg, viewProf)
		if len(fallbackClash) > 0 && srcProf != "" && srcProf != viewProf {
			multiportSourceProfile = srcProf
			otherProfileMultiportCount = len(fallbackClash)
			if viewProf == activeProf && mpEnabled && h.proxyPool != nil {
				needsSync := false
				for _, r := range fallbackClash {
					if r.IsEnabled() && !h.proxyPool.Contains(strings.TrimSpace(r.URL)) {
						needsSync = true
						break
					}
				}
				if needsSync {
					h.syncActivePoolFromDB(activeProf)
				}
			}
		} else {
			fallbackClash = nil
		}
	} else {
		multiportSourceProfile = viewProf
	}

	var savedBindings map[string]string
	nonActiveBound := make(map[string]int)
	if viewProf != activeProf {
		savedBindings = db.LoadAccountProfileProxies(database, viewProf)
		for _, pURL := range savedBindings {
			nonActiveBound[pURL]++
		}
	}

	appendRecord := func(nodes []proxy.NodeStatus, seenURLs map[string]bool, r db.ProxyNodeRecord) []proxy.NodeStatus {
		u := strings.TrimSpace(r.URL)
		if u == "" || seenURLs[u] {
			return nodes
		}
		seenURLs[u] = true
		if r.Source == "clash_sub" {
			multiportCount++
		}
		enabled := r.IsEnabled()
		inRuntime := viewProf == activeProf && enabled && (r.Source != "clash_sub" || mpEnabled)

		if inRuntime && h.proxyPool != nil {
			if snap, ok := h.proxyPool.SnapshotOf(u, boundTotals[u], boundByProv[u]); ok {
				snap.ID = r.ID
				snap.Remark = r.Remark
				snap.Enabled = enabled
				if snap.Profile == "" {
					snap.Profile = r.Profile
				}
				if snap.NodeName == "" {
					snap.NodeName = r.NodeName
				}
				if snap.Region == "" {
					snap.Region = r.Region
				}
				if snap.ExitIP == "" {
					snap.ExitIP = r.ExitIP
				}
				if snap.DetectedRegion == "" {
					snap.DetectedRegion = r.DetectedRegion
				}
				if snap.Region == "" && snap.DetectedRegion != "" {
					snap.Region = snap.DetectedRegion
				}
				// 内存池尚未测活过但数据库已有最近一次测活结果时，回填持久化测活快照以保持前后端状态一致
				if snap.Health == proxy.HealthUnchecked && r.HasBeenProbed() {
					snap.Health = proxy.DeriveHealth(true, r.LastError)
					snap.LastChecked = r.LastChecked.UTC().Format(time.RFC3339)
					snap.LastError = r.LastError
					if snap.Health == proxy.HealthHealthy && snap.LatencyMs == 0 {
						snap.LatencyMs = r.LatencyMs
					}
				}
				return append(nodes, snap)
			}
		}

		// 不在运行池中的节点（非当前 Profile / 人工停用 / 多端开关关闭）：仅持久化记录可参考，
		// status 表示是否参与调度，测活健康见 Health（从未测活 = unchecked，绝不等于在线可用）。
		st := "active"
		if !enabled {
			st = "disabled"
		} else if r.Source == "clash_sub" && !mpEnabled {
			st = "disabled"
		}
		bc := nonActiveBound[u]
		var bProv map[string]int
		if viewProf == activeProf {
			bc = boundTotals[u]
			bProv = boundByProv[u]
		}
		return append(nodes, nodeStatusFromRecord(r, st, bc, bProv))
	}

	nodes := make([]proxy.NodeStatus, 0, len(records)+len(fallbackClash))
	seenURLs := make(map[string]bool, len(records)+len(fallbackClash))
	for _, r := range records {
		nodes = appendRecord(nodes, seenURLs, r)
	}
	// 当查看当前激活 Profile 且已启用多端代理时，纳入跨 Profile 的已生成 Mihomo 多端节点
	if viewProf == activeProf && mpEnabled && len(fallbackClash) > 0 {
		for _, r := range fallbackClash {
			nodes = appendRecord(nodes, seenURLs, r)
		}
	}

	// 兼容纯内存模式（或测试中直接构造 NewPool 未写库）
	if viewProf == activeProf && h.proxyPool != nil {
		for _, snap := range h.proxyPool.SnapshotsWithProviderCounts(boundTotals, boundByProv) {
			if !seenURLs[snap.URL] {
				if snap.Source == "clash_sub" {
					multiportCount++
				}
				nodes = append(nodes, snap)
			}
		}
	}
	return nodes, multiportCount, multiportSourceProfile, otherProfileMultiportCount
}

// CreateProxyNode 新增单条结构化代理节点（校验 URL、自动推导地区、可选立即测活并热加载进运行池）。
func (h *AdminHandler) CreateProxyNode(c *gin.Context) {
	database := db.GetDB()
	if database == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"message": "当前未挂载持久化数据库，无法创建代理节点"}})
		return
	}
	var body struct {
		Profile  string `json:"profile"`
		URL      string `json:"url"`
		NodeName string `json:"node_name"`
		Region   string `json:"region"`
		Remark   string `json:"remark"`
		Enabled  *bool  `json:"enabled"`
		ProbeNow bool   `json:"probe_now"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}
	activeProf := h.activeProfileName()
	targetProf := activeProf
	if strings.TrimSpace(body.Profile) != "" {
		targetProf = db.NormalizeProfileName(body.Profile)
	}
	region := strings.ToUpper(strings.TrimSpace(body.Region))
	if region == "" && strings.TrimSpace(body.NodeName) != "" {
		if detected := proxy.DetectNodeRegion(body.NodeName); detected != "" && detected != "OTHER" {
			region = detected
		}
	}
	rec, err := db.CreateProxyNode(database, db.ProxyNodeRecord{
		Profile:  targetProf,
		URL:      body.URL,
		NodeName: body.NodeName,
		Region:   region,
		Remark:   body.Remark,
		Source:   "manual",
		Enabled:  body.Enabled,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}

	if targetProf == activeProf {
		h.syncActivePoolFromDB(activeProf)
	}

	var probeDetail *proxy.ProbeDetail
	var probeErrText string
	if body.ProbeNow {
		policy := proxy.BreakerPolicy{ProbeURL: "https://chatgpt.com/cdn-cgi/trace", ProbeTimeout: 6 * time.Second}
		if h.proxyPool != nil {
			policy = h.proxyPool.BreakerPolicy()
		}
		var detail proxy.ProbeDetail
		var pErr error
		if targetProf == activeProf && h.proxyPool != nil && rec.IsEnabled() {
			detail, pErr = h.proxyPool.ProbeOne(c.Request.Context(), rec.URL, false, policy.ProbeURL, policy.ProbeTimeout)
		} else {
			detail, pErr = proxy.ProbeURLWithDetail(c.Request.Context(), rec.URL, policy.ProbeURL, policy.ProbeTimeout)
		}
		probeDetail = &detail
		if pErr != nil {
			probeErrText = pErr.Error()
		}
		db.UpdateProxyNodeProbeResult(database, targetProf, rec.URL, detail.LatencyMs, detail.ExitIP, detail.DetectedRegion, probeErrText)
		if refreshed, gErr := db.GetProxyNodeByID(database, rec.ID); gErr == nil && refreshed != nil {
			rec = *refreshed
		}
	}

	if logBuf := h.auditLog(); logBuf != nil {
		logBuf.RecordEvent("/admin/api/v1/proxies/nodes", "", rec.URL, fmt.Sprintf("proxy_node_created_%s", targetProf), rec.NodeName)
	}
	c.JSON(http.StatusOK, gin.H{
		"node":        rec,
		"probe":       probeDetail,
		"probe_error": probeErrText,
		"profiles":    db.ListProxyProfiles(database),
	})
}

// UpdateProxyNode 原地编辑单条代理节点（支持改 URL 并无损原地热迁移全渠道绑定账号、改名/地区/备注/启停）。
func (h *AdminHandler) UpdateProxyNode(c *gin.Context) {
	database := db.GetDB()
	if database == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"message": "当前未挂载持久化数据库，无法编辑代理节点"}})
		return
	}
	nodeID := strings.TrimSpace(c.Param("id"))
	if nodeID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "缺少代理节点 ID"}})
		return
	}
	var body struct {
		URL          *string `json:"url"`
		NodeName     *string `json:"node_name"`
		Region       *string `json:"region"`
		Remark       *string `json:"remark"`
		Enabled      *bool   `json:"enabled"`
		MigrateBound bool    `json:"migrate_bound"`
		ProbeNow     bool    `json:"probe_now"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}

	oldRec, nextRec, err := db.UpdateProxyNode(database, nodeID, db.ProxyNodePatch{
		URL:      body.URL,
		NodeName: body.NodeName,
		Region:   body.Region,
		Remark:   body.Remark,
		Enabled:  body.Enabled,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}

	activeProf := h.activeProfileName()
	migrated := 0
	skippedNoHealthy := 0

	if oldRec.Profile == activeProf {
		if oldRec.URL != nextRec.URL {
			if h.proxyPool != nil && nextRec.IsEnabled() {
				h.proxyPool.RenameNodeURL(oldRec.URL, nextRec.URL, recordToNodeMeta(nextRec))
			}
			migrated = h.rebindProxyURLAcrossProviders(activeProf, oldRec.URL, nextRec.URL, nextRec.NodeName)
		}
		h.syncActivePoolFromDB(activeProf)
		if oldRec.IsEnabled() && !nextRec.IsEnabled() && body.MigrateBound && h.proxyPool != nil {
			m, skipped := h.reconcileProxiesStrictlyHealthy(
				func(u string) bool { return strings.TrimSpace(u) == nextRec.URL },
				activeProf,
			)
			migrated += m
			skippedNoHealthy += skipped
		}
	} else if oldRec.URL != nextRec.URL {
		_, _ = db.UpdateAccountProfileProxyURL(database, oldRec.Profile, oldRec.URL, nextRec.URL, nextRec.NodeName)
	}

	var probeDetail *proxy.ProbeDetail
	var probeErrText string
	if body.ProbeNow {
		policy := proxy.BreakerPolicy{ProbeURL: "https://chatgpt.com/cdn-cgi/trace", ProbeTimeout: 6 * time.Second}
		if h.proxyPool != nil {
			policy = h.proxyPool.BreakerPolicy()
		}
		var detail proxy.ProbeDetail
		var pErr error
		if oldRec.Profile == activeProf && h.proxyPool != nil && nextRec.IsEnabled() {
			detail, pErr = h.proxyPool.ProbeOne(c.Request.Context(), nextRec.URL, false, policy.ProbeURL, policy.ProbeTimeout)
		} else {
			detail, pErr = proxy.ProbeURLWithDetail(c.Request.Context(), nextRec.URL, policy.ProbeURL, policy.ProbeTimeout)
		}
		probeDetail = &detail
		if pErr != nil {
			probeErrText = pErr.Error()
		}
		db.UpdateProxyNodeProbeResult(database, oldRec.Profile, nextRec.URL, detail.LatencyMs, detail.ExitIP, detail.DetectedRegion, probeErrText)
		if refreshed, gErr := db.GetProxyNodeByID(database, nextRec.ID); gErr == nil && refreshed != nil {
			nextRec = *refreshed
		}
	}

	boundAfter := h.boundAccountsForProxy(nextRec.URL)
	if logBuf := h.auditLog(); logBuf != nil {
		action := fmt.Sprintf("proxy_node_updated_migrated_%d", migrated)
		detail := nextRec.NodeName
		if skippedNoHealthy > 0 {
			action = fmt.Sprintf("proxy_node_updated_migrated_%d_skipped_no_healthy_%d", migrated, skippedNoHealthy)
			if detail != "" {
				detail += " | 无健康替代节点，已跳过迁移并保留原绑定"
			} else {
				detail = "无健康替代节点，已跳过迁移并保留原绑定"
			}
		}
		logBuf.RecordEvent("/admin/api/v1/proxies/nodes/"+nodeID, "", nextRec.URL, action, detail)
	}
	resp := gin.H{
		"node":              nextRec,
		"migrated":          migrated,
		"migration_skipped": skippedNoHealthy,
		"bound_accounts":    len(boundAfter),
		"probe":             probeDetail,
		"probe_error":       probeErrText,
		"profiles":          db.ListProxyProfiles(database),
	}
	if skippedNoHealthy > 0 {
		resp["migration_skipped_reason"] = "无健康替代节点，已跳过迁移并保留原绑定"
	}
	c.JSON(http.StatusOK, resp)
}

// DeleteProxyNode 删除单条代理节点，并按需将跨渠道绑定账号迁移至剩余健康节点。
func (h *AdminHandler) DeleteProxyNode(c *gin.Context) {
	database := db.GetDB()
	if database == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"message": "当前未挂载持久化数据库"}})
		return
	}
	nodeID := strings.TrimSpace(c.Param("id"))
	if nodeID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "缺少代理节点 ID"}})
		return
	}
	migrateOnDelete := !strings.EqualFold(strings.TrimSpace(c.DefaultQuery("migrate_on_delete", "true")), "false")
	deletedRec, err := db.DeleteProxyNodeByID(database, nodeID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}

	activeProf := h.activeProfileName()
	migrated := 0
	skippedNoHealthy := 0
	if deletedRec.Profile == activeProf {
		h.syncActivePoolFromDB(activeProf)
		if migrateOnDelete && h.proxyPool != nil {
			migrated, skippedNoHealthy = h.reconcileProxiesStrictlyHealthy(
				func(u string) bool { return strings.TrimSpace(u) == deletedRec.URL },
				activeProf,
			)
		}
	}

	if logBuf := h.auditLog(); logBuf != nil {
		action := fmt.Sprintf("proxy_node_deleted_migrated_%d", migrated)
		detail := ""
		if skippedNoHealthy > 0 {
			action = fmt.Sprintf("proxy_node_deleted_migrated_%d_skipped_no_healthy_%d", migrated, skippedNoHealthy)
			detail = "无健康替代节点，已跳过迁移并保留原绑定"
		}
		logBuf.RecordEvent("/admin/api/v1/proxies/nodes/"+nodeID, "", deletedRec.URL, action, detail)
	}
	resp := gin.H{
		"deleted":           deletedRec,
		"migrated":          migrated,
		"migration_skipped": skippedNoHealthy,
		"profiles":          db.ListProxyProfiles(database),
	}
	if skippedNoHealthy > 0 {
		resp["migration_skipped_reason"] = "无健康替代节点，已跳过迁移并保留原绑定"
	}
	c.JSON(http.StatusOK, resp)
}

// ProbeSingleProxyNode 对单个代理节点执行实时连通性/延迟/出口 IP 与地区测活（默认不直接硬熔断）。
func (h *AdminHandler) ProbeSingleProxyNode(c *gin.Context) {
	database := db.GetDB()
	nodeID := strings.TrimSpace(c.Param("id"))
	if nodeID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "缺少代理节点 ID"}})
		return
	}
	var body struct {
		TripOnFailure bool `json:"trip_on_failure"`
	}
	if c.Request.ContentLength > 0 {
		_ = c.ShouldBindJSON(&body)
	}

	var targetURL, targetProfile string
	if database != nil {
		if rec, err := db.GetProxyNodeByID(database, nodeID); err == nil && rec != nil {
			targetURL = rec.URL
			targetProfile = rec.Profile
		}
	}
	// 兼容按 URL 直接传入（纯内存池节点）
	if targetURL == "" && h.proxyPool != nil {
		for _, snap := range h.proxyPool.Snapshots(nil) {
			if snap.ID == nodeID || snap.URL == nodeID {
				targetURL = snap.URL
				targetProfile = snap.Profile
				break
			}
		}
	}
	if targetURL == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到代理节点: " + nodeID}})
		return
	}

	policy := proxy.BreakerPolicy{ProbeURL: "https://chatgpt.com/cdn-cgi/trace", ProbeTimeout: 6 * time.Second}
	if h.proxyPool != nil {
		policy = h.proxyPool.BreakerPolicy()
	}

	var detail proxy.ProbeDetail
	var probeErr error
	if h.proxyPool != nil && h.proxyPool.Contains(targetURL) {
		detail, probeErr = h.proxyPool.ProbeOne(c.Request.Context(), targetURL, body.TripOnFailure, policy.ProbeURL, policy.ProbeTimeout)
	} else {
		detail, probeErr = proxy.ProbeURLWithDetail(c.Request.Context(), targetURL, policy.ProbeURL, policy.ProbeTimeout)
	}

	errText := ""
	if probeErr != nil {
		errText = probeErr.Error()
	}
	if database != nil {
		db.UpdateProxyNodeProbeResult(database, targetProfile, targetURL, detail.LatencyMs, detail.ExitIP, detail.DetectedRegion, errText)
	}

	var nodeSnap *proxy.NodeStatus
	if h.proxyPool != nil {
		totals, byProv := h.boundProxyCountsAcrossProviders()
		if snap, ok := h.proxyPool.SnapshotOf(targetURL, totals[targetURL], byProv[targetURL]); ok {
			nodeSnap = &snap
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"ok":      probeErr == nil,
		"url":     targetURL,
		"profile": targetProfile,
		"detail":  detail,
		"error":   errText,
		"node":    nodeSnap,
	})
}

// ResetSingleProxyNode 一键立刻解除单个代理节点的熔断状态并重新启用，可选附带实时测活。
func (h *AdminHandler) ResetSingleProxyNode(c *gin.Context) {
	database := db.GetDB()
	nodeID := strings.TrimSpace(c.Param("id"))
	if nodeID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "缺少代理节点 ID"}})
		return
	}
	var body struct {
		ProbeFirst bool `json:"probe_first"`
	}
	if c.Request.ContentLength > 0 {
		_ = c.ShouldBindJSON(&body)
	}

	var targetURL, targetProfile string
	if database != nil {
		if rec, err := db.GetProxyNodeByID(database, nodeID); err == nil && rec != nil {
			targetURL = rec.URL
			targetProfile = rec.Profile
			if !rec.IsEnabled() {
				en := true
				_, _, _ = db.UpdateProxyNode(database, rec.ID, db.ProxyNodePatch{Enabled: &en})
				if targetProfile == h.activeProfileName() {
					h.syncActivePoolFromDB(targetProfile)
				}
			}
		}
	}
	if targetURL == "" && h.proxyPool != nil {
		for _, snap := range h.proxyPool.Snapshots(nil) {
			if snap.ID == nodeID || snap.URL == nodeID {
				targetURL = snap.URL
				targetProfile = snap.Profile
				break
			}
		}
	}
	if targetURL == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到代理节点: " + nodeID}})
		return
	}

	resetOK := false
	if h.proxyPool != nil {
		resetOK = h.proxyPool.ResetNode(targetURL)
	}
	if database != nil {
		db.ClearProxyProbeResult(database, targetProfile, targetURL)
	}

	var probeDetail *proxy.ProbeDetail
	var probeErrText string
	if body.ProbeFirst && h.proxyPool != nil {
		policy := h.proxyPool.BreakerPolicy()
		detail, pErr := h.proxyPool.ProbeOne(c.Request.Context(), targetURL, false, policy.ProbeURL, policy.ProbeTimeout)
		probeDetail = &detail
		if pErr != nil {
			probeErrText = pErr.Error()
		}
		if database != nil {
			db.UpdateProxyNodeProbeResult(database, targetProfile, targetURL, detail.LatencyMs, detail.ExitIP, detail.DetectedRegion, probeErrText)
		}
	}

	var nodeSnap *proxy.NodeStatus
	if h.proxyPool != nil {
		totals, byProv := h.boundProxyCountsAcrossProviders()
		if snap, ok := h.proxyPool.SnapshotOf(targetURL, totals[targetURL], byProv[targetURL]); ok {
			nodeSnap = &snap
		}
	}
	if logBuf := h.auditLog(); logBuf != nil {
		logBuf.RecordEvent("/admin/api/v1/proxies/nodes/"+nodeID+"/reset", "", targetURL, "proxy_node_reset", probeErrText)
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":          true,
		"reset":       resetOK,
		"url":         targetURL,
		"node":        nodeSnap,
		"probe":       probeDetail,
		"probe_error": probeErrText,
	})
}

// ResetAllCoolingProxies 一键解除当前激活代理池中全部处于熔断冷却状态的节点。
func (h *AdminHandler) ResetAllCoolingProxies(c *gin.Context) {
	if h.proxyPool == nil {
		c.JSON(http.StatusOK, gin.H{
			"recovered": 0,
			"summary":   buildProxySummary(nil),
			"nodes":     []proxy.NodeStatus{},
		})
		return
	}
	recovered := h.proxyPool.ResetAllCooling()
	totals, byProv := h.boundProxyCountsAcrossProviders()
	nodes := h.proxyPool.SnapshotsWithProviderCounts(totals, byProv)
	if logBuf := h.auditLog(); logBuf != nil {
		logBuf.RecordEvent("/admin/api/v1/proxies/reset-cooling", "", "", fmt.Sprintf("reset_cooling_%d", recovered), "")
	}
	c.JSON(http.StatusOK, gin.H{
		"recovered": recovered,
		"summary":   buildProxySummary(nodes),
		"nodes":     nodes,
	})
}

// GetMihomoStatus 检测本机 Mihomo External Controller 运行状态与配置文件状态。
func (h *AdminHandler) GetMihomoStatus(c *gin.Context) {
	apiURL, secret, cfgPath := h.mihomoSettings()
	status := proxy.CheckMihomoStatus(c.Request.Context(), apiURL, secret, cfgPath, nil)
	launch := h.mihomoLauncher.StatusWithProbe(c.Request.Context(), apiURL, cfgPath, status.Reachable)
	c.JSON(http.StatusOK, gin.H{"mihomo": status, "launch": launch})
}

func (h *AdminHandler) mihomoSettings() (apiURL, secret, cfgPath string) {
	apiURL = "http://127.0.0.1:9090"
	rawCfgPath, dataRoot := "", ""
	if h.cfg != nil {
		if strings.TrimSpace(h.cfg.MihomoAPIURL) != "" {
			apiURL = h.cfg.MihomoAPIURL
		}
		secret = h.cfg.MihomoAPISecret
		rawCfgPath = h.cfg.MihomoConfigPath
		dataRoot = h.cfg.DataRoot
	}
	cfgPath = config.ResolveMihomoConfigPath(rawCfgPath, dataRoot)
	return
}

// StartMihomo starts the trusted local Windows deployment once after a final status recheck.
func (h *AdminHandler) StartMihomo(c *gin.Context) {
	id, ok := readMihomoCandidateID(c)
	if !ok {
		return
	}
	apiURL, secret, cfgPath := h.mihomoSettings()
	ifaceName := ""
	if h.cfg != nil {
		ifaceName = strings.TrimSpace(h.cfg.MihomoInterfaceName)
	}
	launch := h.mihomoLauncher.StartWithInterface(c.Request.Context(), apiURL, secret, cfgPath, id, ifaceName)
	code := http.StatusOK
	if launch.State != proxy.MihomoLaunchStarting && launch.State != proxy.MihomoLaunchReady {
		code = http.StatusConflict
	}
	c.JSON(code, gin.H{"launch": launch})
}

func (h *AdminHandler) SelectMihomoDeployment(c *gin.Context) {
	input, ok := readMihomoSelectionInput(c)
	if !ok {
		return
	}
	apiURL, secret, cfgPath := h.mihomoSettings()
	if input.Path != "" {
		launch, err := h.mihomoLauncher.SelectPath(c.Request.Context(), apiURL, secret, cfgPath, input.Path)
		if err != nil {
			code := http.StatusConflict
			if errors.Is(err, proxy.ErrInvalidMihomoPath) {
				code = http.StatusBadRequest
			}
			c.JSON(code, gin.H{"error": gin.H{"message": err.Error()}})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "launch": launch})
		return
	}
	if err := h.mihomoLauncher.Select(c.Request.Context(), apiURL, secret, cfgPath, input.ID); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type mihomoSelectionInput struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

func readMihomoSelectionInput(c *gin.Context) (mihomoSelectionInput, bool) {
	var input mihomoSelectionInput
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "仅接受 Mihomo 部署候选 ID 或本机可执行文件路径"}})
		return mihomoSelectionInput{}, false
	}
	input.ID = strings.TrimSpace(input.ID)
	input.Path = strings.TrimSpace(input.Path)
	if (input.ID == "") == (input.Path == "") {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请提供候选 ID 或本机可执行文件路径（二者选一）"}})
		return mihomoSelectionInput{}, false
	}
	return input, true
}

func readMihomoCandidateID(c *gin.Context) (string, bool) {
	var input struct {
		ID string `json:"id"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || input.ID == "" || decoder.Decode(new(any)) != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "仅接受 Mihomo 部署候选 ID"}})
		return "", false
	}
	return input.ID, true
}

// ToggleMultiportProxies 显式启用或停用指定 Profile 的多端代理池（Clash/Mihomo 多端口节点），并处理跨渠道绑定迁移。
func (h *AdminHandler) ToggleMultiportProxies(c *gin.Context) {
	database := db.GetDB()
	if database == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"message": "当前未挂载持久化数据库"}})
		return
	}
	var body struct {
		Profile         string `json:"profile"`
		Enabled         bool   `json:"enabled"`
		MigrateStrategy string `json:"migrate_strategy"` // "fallback_manual" | "keep_warning"
		Force           bool   `json:"force"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}

	activeProf := h.activeProfileName()
	targetProf := activeProf
	if strings.TrimSpace(body.Profile) != "" {
		targetProf = db.NormalizeProfileName(body.Profile)
	}
	strategy := strings.TrimSpace(body.MigrateStrategy)
	if strategy == "" {
		strategy = "fallback_manual"
	}

	// 检测 Mihomo 进程状态（开启前提供存活状态参考）
	var mihomoStatus *proxy.MihomoStatus
	if body.Enabled {
		apiURL, apiSecret, cfgPath := h.mihomoSettings()
		st := proxy.CheckMihomoStatus(c.Request.Context(), apiURL, apiSecret, cfgPath, nil)
		mihomoStatus = &st
	}

	// 收集当前绑定到该 Profile（及回退多端来源 Profile）下 clash_sub 节点的跨渠道受影响账号
	allRecs, _ := db.LoadAllProxyRecordsByProfile(database, targetProf)
	clashURLs := make(map[string]bool)
	for _, r := range allRecs {
		if r.Source == "clash_sub" {
			clashURLs[strings.TrimSpace(r.URL)] = true
		}
	}
	if len(clashURLs) == 0 && targetProf == activeProf {
		if fallbackClash, _ := LoadEffectiveMultiportClashRecords(database, h.cfg, targetProf); len(fallbackClash) > 0 {
			for _, r := range fallbackClash {
				clashURLs[strings.TrimSpace(r.URL)] = true
			}
		}
	}
	var affected []provider.BoundAccountBrief
	if targetProf == activeProf {
		for u := range clashURLs {
			affected = append(affected, h.boundAccountsForProxy(u)...)
		}
	}

	// 持久化 CLASH_MULTIPORT_ENABLED 至对应 Profile Scope（与系统配置中心单一数据源同步）
	valStr := "false"
	if body.Enabled {
		valStr = "true"
	}
	if err := db.UpsertSystemSettings(database, targetProf, []db.SystemSettingUpsertItem{
		{
			Key:      "CLASH_MULTIPORT_ENABLED",
			Category: "proxy",
			Value:    valStr,
			IsSecret: false,
		},
	}, h.settingsSecret(), "proxy_center"); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"message": "保存多端代理开关失败: " + err.Error()}})
		return
	}

	// 热同步运行时配置与内存代理池
	h.ReloadSystemSettings()

	migrated := 0
	skippedNoHealthy := 0
	restored := 0
	if targetProf == activeProf && h.proxyPool != nil {
		h.syncActivePoolFromDB(activeProf)
		if !body.Enabled {
			if strategy == "fallback_manual" && h.proxyPool.Count() > 0 {
				migrated, skippedNoHealthy = h.reconcileProxiesStrictlyHealthy(
					func(u string) bool { return clashURLs[strings.TrimSpace(u)] },
					activeProf,
				)
			}
		} else {
			// 重新开启多端代理时，若 ChatGPT 账号历史粘性表记录了某个多端口节点且当前在池内健康，自动无缝恢复原端口粘性
			if pool := h.accountPool(); pool != nil {
				savedBindings := db.LoadAccountProfileProxies(database, activeProf)
				for _, acct := range pool.AllPersistentAccounts() {
					key := accountStickyKey(acct)
					if saved, ok := savedBindings[key]; ok && clashURLs[saved] && h.proxyPool.Contains(saved) && h.proxyPool.IsHealthy(saved) && acct.Proxy != saved {
						if err := pool.RebindAccountProxy(acct, saved); err == nil {
							_ = accounts.SaveAccountToDB(database, acct)
							restored++
						}
					}
				}
			}
		}
	}

	if logBuf := h.auditLog(); logBuf != nil {
		action := fmt.Sprintf("profile_%s_enabled_%t_migrated_%d_restored_%d", targetProf, body.Enabled, migrated, restored)
		detail := ""
		if skippedNoHealthy > 0 {
			action = fmt.Sprintf("profile_%s_enabled_%t_migrated_%d_skipped_no_healthy_%d_restored_%d", targetProf, body.Enabled, migrated, skippedNoHealthy, restored)
			detail = "无健康替代节点，已跳过迁移并保留原绑定"
		}
		logBuf.RecordEvent("/admin/api/v1/proxies/multiport/toggle", "", "", action, detail)
	}

	resp := gin.H{
		"profile":           targetProf,
		"multiport_enabled": body.Enabled,
		"affected_count":    len(affected),
		"affected_accounts": affected,
		"migrated":          migrated,
		"migration_skipped": skippedNoHealthy,
		"restored":          restored,
		"mihomo_status":     mihomoStatus,
		"remaining_pool_cnt": func() int {
			if h.proxyPool != nil {
				return h.proxyPool.Count()
			}
			return 0
		}(),
	}
	if skippedNoHealthy > 0 {
		resp["migration_skipped_reason"] = "无健康替代节点，已跳过迁移并保留原绑定"
	}
	c.JSON(http.StatusOK, resp)
}

// CreateCustomProxyProfile 持久化创建一个自定义 Runtime Profile（空 Profile 刷新也不会丢失）。
func (h *AdminHandler) CreateCustomProxyProfile(c *gin.Context) {
	database := db.GetDB()
	if database == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"message": "当前未挂载持久化数据库"}})
		return
	}
	var body struct {
		Profile string `json:"profile"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}
	norm := db.NormalizeProfileName(body.Profile)
	if strings.TrimSpace(body.Profile) == "" || norm == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请提供有效的 Profile 名称"}})
		return
	}
	if err := db.RegisterCustomProxyProfile(database, norm); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"message": "创建 Profile 失败: " + err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"profile":  norm,
		"profiles": db.ListProxyProfiles(database),
	})
}

// DeleteCustomProxyProfile 删除自定义 Runtime Profile（禁止删除内置 home/office/vps 或当前正在运行的 Profile）。
func (h *AdminHandler) DeleteCustomProxyProfile(c *gin.Context) {
	database := db.GetDB()
	if database == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"message": "当前未挂载持久化数据库"}})
		return
	}
	target := db.NormalizeProfileName(c.Param("profile"))
	if target == h.activeProfileName() {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"message": fmt.Sprintf("Profile [%s] 正在作为当前运行环境生效中，请先切换到其他环境再删除", target)}})
		return
	}
	if err := db.DeleteCustomProxyProfile(database, target); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"deleted":  target,
		"profiles": db.ListProxyProfiles(database),
	})
}

// pickDistributedProxyCandidates 根据所选地区或指定代理 URL 过滤当前运行池中的可用节点，并按当前绑定数最少 + 延迟最低排序。
func (h *AdminHandler) pickDistributedProxyCandidates(regions []string, explicitURLs []string) []proxy.NodeStatus {
	if h.proxyPool == nil {
		return nil
	}
	totals, byProv := h.boundProxyCountsAcrossProviders()
	snaps := h.proxyPool.SnapshotsWithProviderCounts(totals, byProv)

	regionSet := make(map[string]bool, len(regions))
	for _, r := range regions {
		if clean := strings.ToUpper(strings.TrimSpace(r)); clean != "" {
			regionSet[clean] = true
		}
	}
	urlSet := make(map[string]bool, len(explicitURLs))
	for _, u := range explicitURLs {
		if clean := strings.TrimSpace(u); clean != "" {
			urlSet[clean] = true
		}
	}

	candidates := make([]proxy.NodeStatus, 0, len(snaps))
	for _, n := range snaps {
		if !h.proxyPool.IsUsableForAdmin(n.URL) {
			continue
		}
		if len(urlSet) > 0 && !urlSet[n.URL] {
			continue
		}
		if len(regionSet) > 0 {
			r := strings.ToUpper(strings.TrimSpace(n.Region))
			if r == "" {
				r = "OTHER"
			}
			if !regionSet[r] {
				continue
			}
		}
		candidates = append(candidates, n)
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].BoundAccounts != candidates[j].BoundAccounts {
			return candidates[i].BoundAccounts < candidates[j].BoundAccounts
		}
		li, lj := candidates[i].LatencyMs, candidates[j].LatencyMs
		if li <= 0 {
			li = 999999
		}
		if lj <= 0 {
			lj = 999999
		}
		if li != lj {
			return li < lj
		}
		return candidates[i].URL < candidates[j].URL
	})
	return candidates
}

// pickRandomMultiportCandidates 从当前运行池筛选可用的 Mihomo 多端代理节点（source='clash_sub'），
// 支持按地区或指定 URL 子集过滤；若同时存在未失败节点与测活失败节点，则优先避开测活失败节点。
func (h *AdminHandler) pickRandomMultiportCandidates(regions []string, explicitURLs []string) []proxy.NodeStatus {
	if h.proxyPool == nil {
		return nil
	}
	totals, byProv := h.boundProxyCountsAcrossProviders()
	snaps := h.proxyPool.SnapshotsWithProviderCounts(totals, byProv)

	regionSet := make(map[string]bool, len(regions))
	for _, r := range regions {
		if clean := strings.ToUpper(strings.TrimSpace(r)); clean != "" {
			regionSet[clean] = true
		}
	}
	urlSet := make(map[string]bool, len(explicitURLs))
	for _, u := range explicitURLs {
		if clean := strings.TrimSpace(u); clean != "" {
			urlSet[clean] = true
		}
	}

	allUsable := make([]proxy.NodeStatus, 0, len(snaps))
	nonFailed := make([]proxy.NodeStatus, 0, len(snaps))
	for _, n := range snaps {
		if n.Source != "clash_sub" {
			continue
		}
		if !h.proxyPool.IsUsableForAdmin(n.URL) {
			continue
		}
		if len(urlSet) > 0 && !urlSet[n.URL] {
			continue
		}
		if len(regionSet) > 0 {
			r := strings.ToUpper(strings.TrimSpace(n.Region))
			if r == "" {
				r = "OTHER"
			}
			if !regionSet[r] {
				continue
			}
		}
		allUsable = append(allUsable, n)
		if n.HealthState() != proxy.HealthFailed {
			nonFailed = append(nonFailed, n)
		}
	}
	if len(nonFailed) > 0 {
		return nonFailed
	}
	return allUsable
}

// assignRandomMultiportNodes 将选中账号随机且均匀地分散绑定到多端代理候选集合：
// 每轮随机打乱候选列表，账号数不超过节点数时保证零碰撞，超过时每轮洗牌分散绑定。
func assignRandomMultiportNodes(ids []string, candidates []proxy.NodeStatus) map[string]proxy.NodeStatus {
	out := make(map[string]proxy.NodeStatus, len(ids))
	if len(ids) == 0 || len(candidates) == 0 {
		return out
	}
	pool := make([]proxy.NodeStatus, len(candidates))
	copy(pool, candidates)

	idx := 0
	for _, id := range ids {
		if idx%len(pool) == 0 {
			rand.Shuffle(len(pool), func(i, j int) {
				pool[i], pool[j] = pool[j], pool[i]
			})
		}
		out[id] = pool[idx%len(pool)]
		idx++
	}
	return out
}
