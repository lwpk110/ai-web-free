package handler

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"

	"ai-web-free/internal/db"
)

func reserveClosedLocalProxyURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral port failed: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return "http://" + addr
}

func TestProbeProxiesDoesNotMigrateToCoolingNodeWhenAllFail(t *testing.T) {
	router, acctPool, proxyPool, _, grokPlugin, geminiPlugin, musePlugin, _ := setupProxyTestEnv(t)

	bad1 := reserveClosedLocalProxyURL(t)
	bad2 := reserveClosedLocalProxyURL(t)

	for _, u := range []string{bad1, bad2} {
		w := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/nodes", map[string]interface{}{
			"profile":   "home",
			"url":       u,
			"node_name": "Dead Node",
		})
		if w.Code != http.StatusOK {
			t.Fatalf("CreateProxyNode(%s) failed: %d %s", u, w.Code, w.Body.String())
		}
	}

	// 将 4 个渠道账号分别绑定到 bad1
	wBindCG := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/bulk-proxy", map[string]interface{}{
		"account_ids": []string{"cg-1"},
		"proxy_url":   bad1,
	})
	if wBindCG.Code != http.StatusOK {
		t.Fatalf("bind chatgpt failed: %d %s", wBindCG.Code, wBindCG.Body.String())
	}
	grokID := grokPlugin.ListAccounts("", "", "")[0].ID
	_, _ = grokPlugin.BulkUpdateAccountProxy([]string{grokID}, bad1)
	gemID := geminiPlugin.ListAccounts("", "", "")[0].ID
	_, _ = geminiPlugin.BulkUpdateAccountProxy([]string{gemID}, bad1)
	museID := musePlugin.ListAccounts("", "", "")[0].ID
	_, _ = musePlugin.BulkUpdateAccountProxy([]string{museID}, bad1)

	// 触发全池探测：两个本地关闭端口均探测失败进入 cooling，必须跳过迁移并保持原绑定 bad1 不动
	wProbe := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/probe", nil)
	if wProbe.Code != http.StatusOK {
		t.Fatalf("ProbeProxies failed: %d %s", wProbe.Code, wProbe.Body.String())
	}
	var probeResp struct {
		Migrated               int    `json:"migrated"`
		MigrationSkipped       int    `json:"migration_skipped"`
		MigrationSkippedReason string `json:"migration_skipped_reason"`
	}
	if err := json.Unmarshal(wProbe.Body.Bytes(), &probeResp); err != nil {
		t.Fatalf("unmarshal ProbeProxies response: %v", err)
	}
	if probeResp.Migrated != 0 {
		t.Fatalf("expected migrated=0 when all proxy nodes are cooling, got %+v", probeResp)
	}
	if probeResp.MigrationSkipped != 4 || probeResp.MigrationSkippedReason == "" {
		t.Fatalf("expected migration_skipped=4 with clear reason, got %+v", probeResp)
	}
	if proxyPool.IsHealthy(bad1) || proxyPool.IsHealthy(bad2) {
		t.Fatalf("expected both probed dead nodes to be cooling")
	}

	// 验证全部 4 个渠道账号都保留原绑定 bad1，未被错误迁移到 bad2
	for _, snap := range acctPool.ListSnapshots("", "", "") {
		if snap.ID == "cg-1" && snap.Proxy != bad1 {
			t.Fatalf("chatgpt account proxy was wrongly migrated from %q to %q", bad1, snap.Proxy)
		}
	}
	if got := grokPlugin.ListAccounts("", "", "")[0].Proxy; got != bad1 {
		t.Fatalf("grok account proxy was wrongly migrated from %q to %q", bad1, got)
	}
	if got := geminiPlugin.ListAccounts("", "", "")[0].Proxy; got != bad1 {
		t.Fatalf("gemini account proxy was wrongly migrated from %q to %q", bad1, got)
	}
	if got := musePlugin.ListAccounts("", "", "")[0].Proxy; got != bad1 {
		t.Fatalf("muse account proxy was wrongly migrated from %q to %q", bad1, got)
	}

	// 验证审计日志记录了跳过迁移信息
	wLogs := performJSONRequest(t, router, http.MethodGet, "/admin/api/v1/logs?limit=20", nil)
	if wLogs.Code != http.StatusOK || !strings.Contains(wLogs.Body.String(), "skipped_no_healthy_4") {
		t.Fatalf("expected audit log to record skipped_no_healthy_4, got code=%d body=%s", wLogs.Code, wLogs.Body.String())
	}
}

func TestProxyAdminMigrationsRespectStrictHealth(t *testing.T) {
	router, acctPool, proxyPool, _, _, _, musePlugin, _ := setupProxyTestEnv(t)
	database := db.GetDB()

	// 创建 2 个手动节点
	createNode := func(u, name string) string {
		w := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/nodes", map[string]interface{}{
			"profile":   "home",
			"url":       u,
			"node_name": name,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("CreateProxyNode(%s) failed: %d %s", u, w.Code, w.Body.String())
		}
		var resp struct {
			Node db.ProxyNodeRecord `json:"node"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		return resp.Node.ID
	}

	nodeA := "http://127.0.0.1:19101"
	nodeB := "http://127.0.0.1:19102"
	idA := createNode(nodeA, "Node A")
	_ = createNode(nodeB, "Node B")

	// 绑定账号到 nodeA
	wBind := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/bulk-proxy", map[string]interface{}{
		"account_ids": []string{"cg-1"},
		"proxy_url":   nodeA,
	})
	if wBind.Code != http.StatusOK {
		t.Fatalf("bind cg-1 failed: %d %s", wBind.Code, wBind.Body.String())
	}
	museID := musePlugin.ListAccounts("", "", "")[0].ID
	_, _ = musePlugin.BulkUpdateAccountProxy([]string{museID}, nodeA)

	// 让 nodeB 熔断进入 cooling（无健康替代节点）
	for i := 0; i < 3; i++ {
		proxyPool.ReportFailure(nodeB, "dial refused")
	}

	// 1. 停用 nodeA 并请求 migrate_bound=true：因 nodeB 处于 cooling，必须跳过迁移并保持原绑定
	disabled := false
	wDisable := performJSONRequest(t, router, http.MethodPatch, "/admin/api/v1/proxies/nodes/"+idA, map[string]interface{}{
		"enabled":       disabled,
		"migrate_bound": true,
	})
	if wDisable.Code != http.StatusOK {
		t.Fatalf("disable nodeA failed: %d %s", wDisable.Code, wDisable.Body.String())
	}
	var disableResp struct {
		Migrated               int    `json:"migrated"`
		MigrationSkipped       int    `json:"migration_skipped"`
		MigrationSkippedReason string `json:"migration_skipped_reason"`
	}
	_ = json.Unmarshal(wDisable.Body.Bytes(), &disableResp)
	if disableResp.Migrated != 0 || disableResp.MigrationSkipped != 2 || disableResp.MigrationSkippedReason == "" {
		t.Fatalf("expected disable migration skipped when only remaining node is cooling, got %+v", disableResp)
	}
	if got := musePlugin.ListAccounts("", "", "")[0].Proxy; got != nodeA {
		t.Fatalf("expected muse proxy to stay %q when remaining node is cooling, got %q", nodeA, got)
	}

	// 2. 删除 nodeA（migrate_on_delete=true）但 nodeB 仍处于 cooling：同样跳过迁移
	wDelCooling := performJSONRequest(t, router, http.MethodDelete, "/admin/api/v1/proxies/nodes/"+idA+"?migrate_on_delete=true", nil)
	if wDelCooling.Code != http.StatusOK {
		t.Fatalf("delete nodeA failed: %d %s", wDelCooling.Code, wDelCooling.Body.String())
	}
	var delResp struct {
		Migrated               int    `json:"migrated"`
		MigrationSkipped       int    `json:"migration_skipped"`
		MigrationSkippedReason string `json:"migration_skipped_reason"`
	}
	_ = json.Unmarshal(wDelCooling.Body.Bytes(), &delResp)
	if delResp.Migrated != 0 || delResp.MigrationSkipped != 2 || delResp.MigrationSkippedReason == "" {
		t.Fatalf("expected delete migration skipped when remaining node is cooling, got %+v", delResp)
	}
	if got := musePlugin.ListAccounts("", "", "")[0].Proxy; got != nodeA {
		t.Fatalf("expected muse proxy to stay %q after delete without healthy node, got %q", nodeA, got)
	}

	// 3. 恢复 nodeB 为健康状态并新建 nodeC 绑定后删除 nodeC：应正常迁移到健康的 nodeB
	proxyPool.ReportSuccess(nodeB, 20)
	nodeC := "http://127.0.0.1:19103"
	idC := createNode(nodeC, "Node C")
	_, _ = musePlugin.BulkUpdateAccountProxy([]string{museID}, nodeC)
	wDelHealthy := performJSONRequest(t, router, http.MethodDelete, "/admin/api/v1/proxies/nodes/"+idC+"?migrate_on_delete=true", nil)
	if wDelHealthy.Code != http.StatusOK {
		t.Fatalf("delete nodeC failed: %d %s", wDelHealthy.Code, wDelHealthy.Body.String())
	}
	var delHealthyResp struct {
		Migrated         int `json:"migrated"`
		MigrationSkipped int `json:"migration_skipped"`
	}
	_ = json.Unmarshal(wDelHealthy.Body.Bytes(), &delHealthyResp)
	if delHealthyResp.Migrated != 1 || delHealthyResp.MigrationSkipped != 0 {
		t.Fatalf("expected 1 account migrated to healthy nodeB, got %+v", delHealthyResp)
	}
	if got := musePlugin.ListAccounts("", "", "")[0].Proxy; got != nodeB {
		t.Fatalf("expected muse proxy migrated to healthy %q, got %q", nodeB, got)
	}

	// 4. ToggleMultiportProxies 关闭多端代理（fallback_manual），若唯一手动节点 nodeB 处于失败/冷却态，必须跳过迁移
	_ = db.ReplaceClashProxiesByProfile(database, "home", []db.ProxyNodeRecord{
		{Profile: "home", URL: "http://127.0.0.1:20101", NodeName: "US-01", Region: "US", Source: "clash_sub", Port: 20101},
	})
	wOn := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/multiport/toggle", map[string]interface{}{
		"profile": "home",
		"enabled": true,
	})
	if wOn.Code != http.StatusOK {
		t.Fatalf("enable multiport failed: %d %s", wOn.Code, wOn.Body.String())
	}
	_, _ = musePlugin.BulkUpdateAccountProxy([]string{museID}, "http://127.0.0.1:20101")
	wBindCG2 := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/providers/chatgpt/accounts/bulk-proxy", map[string]interface{}{
		"account_ids": []string{"cg-1"},
		"proxy_url":   "http://127.0.0.1:20101",
	})
	if wBindCG2.Code != http.StatusOK {
		t.Fatalf("bind cg-1 to clash port failed: %d %s", wBindCG2.Code, wBindCG2.Body.String())
	}
	// 让手动节点 nodeB 标记一次失败（存在 lastError）
	proxyPool.ReportFailure(nodeB, "upstream timeout")

	wOff := performJSONRequest(t, router, http.MethodPost, "/admin/api/v1/proxies/multiport/toggle", map[string]interface{}{
		"profile":          "home",
		"enabled":          false,
		"migrate_strategy": "fallback_manual",
	})
	if wOff.Code != http.StatusOK {
		t.Fatalf("disable multiport failed: %d %s", wOff.Code, wOff.Body.String())
	}
	var offResp struct {
		Migrated               int    `json:"migrated"`
		MigrationSkipped       int    `json:"migration_skipped"`
		MigrationSkippedReason string `json:"migration_skipped_reason"`
	}
	_ = json.Unmarshal(wOff.Body.Bytes(), &offResp)
	if offResp.Migrated != 0 || offResp.MigrationSkipped != 2 || offResp.MigrationSkippedReason == "" {
		t.Fatalf("expected multiport fallback skipped when manual node has failure state, got %+v", offResp)
	}
	for _, snap := range acctPool.ListSnapshots("", "", "") {
		if snap.ID == "cg-1" && snap.Proxy != "http://127.0.0.1:20101" {
			t.Fatalf("expected cg-1 proxy to stay on clash node without healthy fallback, got %q", snap.Proxy)
		}
	}
}
