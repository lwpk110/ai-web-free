package db

import (
	"testing"
)

func TestProxiesAndRestrictionsCRUD(t *testing.T) {
	database, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}

	// 1. 代理节点 CRUD 测试
	urls := []string{
		"http://127.0.0.1:7890",
		"socks5://10.0.0.1:1080",
	}
	if err := SaveProxiesToDB(database, urls); err != nil {
		t.Fatalf("SaveProxiesToDB failed: %v", err)
	}
	loaded, err := LoadProxiesFromDB(database)
	if err != nil {
		t.Fatalf("LoadProxiesFromDB failed: %v", err)
	}
	if len(loaded) != 2 {
		t.Fatalf("expected 2 proxies, got %d", len(loaded))
	}
	if err := DeleteProxyFromDB(database, "http://127.0.0.1:7890"); err != nil {
		t.Fatalf("DeleteProxyFromDB failed: %v", err)
	}
	loadedAfterDel, _ := LoadProxiesFromDB(database)
	if len(loadedAfterDel) != 1 || loadedAfterDel[0] != "socks5://10.0.0.1:1080" {
		t.Fatalf("expected 1 proxy remaining, got %v", loadedAfterDel)
	}

	// 2. 账号限制名单（黑名单/禁用）CRUD 测试
	if err := SaveRestrictionToDB(database, "banned@test.com", "banned", "风控停用"); err != nil {
		t.Fatalf("SaveRestrictionToDB banned failed: %v", err)
	}
	if err := SaveRestrictionToDB(database, "disabled@test.com", "disabled", "手工禁用"); err != nil {
		t.Fatalf("SaveRestrictionToDB disabled failed: %v", err)
	}

	bannedMap := LoadRestrictionsFromDB(database, "banned")
	if bannedMap["banned@test.com"] != "风控停用" {
		t.Errorf("expected banned reason, got %v", bannedMap)
	}
	disabledMap := LoadRestrictionsFromDB(database, "disabled")
	if disabledMap["disabled@test.com"] != "手工禁用" {
		t.Errorf("expected disabled reason, got %v", disabledMap)
	}

	if err := DeleteRestrictionFromDB(database, "banned@test.com", "banned"); err != nil {
		t.Fatalf("DeleteRestrictionFromDB failed: %v", err)
	}
	bannedAfterDel := LoadRestrictionsFromDB(database, "banned")
	if _, ok := bannedAfterDel["banned@test.com"]; ok {
		t.Errorf("expected banned to be deleted")
	}

	// 3. 多 Profile (home / office / vps) 代理节点隔离与专属粘性映射 CRUD 测试
	if err := ReplaceProxiesByProfile(database, "home", []string{"http://127.0.0.1:10809"}); err != nil {
		t.Fatalf("ReplaceProxiesByProfile home failed: %v", err)
	}
	if err := ReplaceProxiesByProfile(database, "office", []string{"http://192.168.2.12:10809"}); err != nil {
		t.Fatalf("ReplaceProxiesByProfile office failed: %v", err)
	}
	if err := ReplaceClashProxiesByProfile(database, "vps", []ProxyNodeRecord{
		{URL: "http://127.0.0.1:20001", NodeName: "🇺🇸 美国 01", Region: "US", Port: 20001},
		{URL: "http://127.0.0.1:20002", NodeName: "🇯🇵 日本 01", Region: "JP", Port: 20002},
	}); err != nil {
		t.Fatalf("ReplaceClashProxiesByProfile vps failed: %v", err)
	}

	homeProxies, err := LoadProxiesByProfile(database, "home")
	if err != nil || len(homeProxies) != 1 || homeProxies[0] != "http://127.0.0.1:10809" {
		t.Fatalf("unexpected home proxies: %v (err=%v)", homeProxies, err)
	}
	officeProxies, err := LoadProxiesByProfile(database, "office")
	if err != nil || len(officeProxies) != 1 || officeProxies[0] != "http://192.168.2.12:10809" {
		t.Fatalf("unexpected office proxies: %v (err=%v)", officeProxies, err)
	}
	vpsRecords, err := LoadProxyRecordsByProfile(database, "vps")
	if err != nil || len(vpsRecords) != 2 || vpsRecords[0].NodeName != "🇺🇸 美国 01" || vpsRecords[0].Port != 20001 {
		t.Fatalf("unexpected vps proxy records: %+v (err=%v)", vpsRecords, err)
	}

	// 验证同一账号在不同 Profile 下拥有独立的粘性代理绑定且互不覆盖
	if err := SaveAccountProfileProxy(database, "home", "user1@example.com", "http://127.0.0.1:10809"); err != nil {
		t.Fatalf("SaveAccountProfileProxy home failed: %v", err)
	}
	if err := SaveAccountProfileProxy(database, "office", "user1@example.com", "http://192.168.2.12:10809"); err != nil {
		t.Fatalf("SaveAccountProfileProxy office failed: %v", err)
	}
	if err := SaveAccountProfileProxy(database, "vps", "user1@example.com", "http://127.0.0.1:20002"); err != nil {
		t.Fatalf("SaveAccountProfileProxy vps failed: %v", err)
	}

	if got := LoadAccountProfileProxies(database, "home")["user1@example.com"]; got != "http://127.0.0.1:10809" {
		t.Fatalf("expected home sticky proxy http://127.0.0.1:10809, got %q", got)
	}
	if got := LoadAccountProfileProxies(database, "office")["user1@example.com"]; got != "http://192.168.2.12:10809" {
		t.Fatalf("expected office sticky proxy http://192.168.2.12:10809, got %q", got)
	}
	if got := LoadAccountProfileProxies(database, "vps")["user1@example.com"]; got != "http://127.0.0.1:20002" {
		t.Fatalf("expected vps sticky proxy http://127.0.0.1:20002, got %q", got)
	}
}

func TestSingleProxyNodeCRUDAndProbeMetaPersistence(t *testing.T) {
	database, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}

	// 1. CreateProxyNode assigns UUID ID, derives protocol/port, and rejects invalid URL
	if _, err := CreateProxyNode(database, ProxyNodeRecord{Profile: "home", URL: "not-a-proxy"}); err == nil {
		t.Fatal("expected invalid proxy URL to fail")
	}

	created, err := CreateProxyNode(database, ProxyNodeRecord{
		Profile:  "vps",
		URL:      "socks5://127.0.0.1:10808",
		NodeName: "Tokyo Direct",
		Region:   "jp",
		Remark:   "专线入口",
	})
	if err != nil {
		t.Fatalf("CreateProxyNode failed: %v", err)
	}
	if created.ID == "" || created.Protocol != "socks5" || created.Port != 10808 || created.Region != "JP" || !created.IsEnabled() {
		t.Fatalf("unexpected created proxy record: %+v", created)
	}

	// Duplicate URL in same profile rejected
	if _, err := CreateProxyNode(database, ProxyNodeRecord{Profile: "vps", URL: "socks5://127.0.0.1:10808"}); err == nil {
		t.Fatal("expected duplicate URL in same profile to fail")
	}

	// 2. UpdateProxyNode keeps UUID primary key stable even when URL changes
	newURL := "http://127.0.0.1:28080"
	newName := "US East"
	newRegion := "us"
	disabled := false
	oldRec, nextRec, err := UpdateProxyNode(database, created.ID, ProxyNodePatch{
		URL:      &newURL,
		NodeName: &newName,
		Region:   &newRegion,
		Enabled:  &disabled,
	})
	if err != nil {
		t.Fatalf("UpdateProxyNode failed: %v", err)
	}
	if oldRec.URL != "socks5://127.0.0.1:10808" || nextRec.ID != created.ID || nextRec.URL != newURL || nextRec.Protocol != "http" || nextRec.Port != 28080 || nextRec.Region != "US" || nextRec.IsEnabled() {
		t.Fatalf("unexpected updated record: old=%+v next=%+v", oldRec, nextRec)
	}

	// LoadProxyRecordsByProfile filters disabled, while LoadAllProxyRecordsByProfile retains it
	enabledList, _ := LoadProxyRecordsByProfile(database, "vps")
	if len(enabledList) != 0 {
		t.Fatalf("expected 0 enabled nodes, got %d", len(enabledList))
	}
	allList, _ := LoadAllProxyRecordsByProfile(database, "vps")
	if len(allList) != 1 || allList[0].ID != created.ID {
		t.Fatalf("expected 1 total node, got %+v", allList)
	}

	// 3. UpdateProxyNodeProbeResult stores exit_ip, detected_region, latency
	UpdateProxyNodeProbeResult(database, "vps", newURL, 145, "198.51.100.10", "US", "")
	fetched, err := GetProxyNodeByID(database, created.ID)
	if err != nil || fetched.ExitIP != "198.51.100.10" || fetched.DetectedRegion != "US" || fetched.LatencyMs != 145 {
		t.Fatalf("unexpected probe meta persisted: %+v (err=%v)", fetched, err)
	}
	if !fetched.HasBeenProbed() {
		t.Fatalf("successful probe must persist last_checked: %+v", fetched)
	}
	successCheckedAt := fetched.LastChecked

	// 3b. 测活失败同样记录 last_checked，写入 last_error 并将历史成功延迟清零
	UpdateProxyNodeProbeResult(database, "vps", newURL, 0, "", "", "proxy dial failed: dial tcp 127.0.0.1:28080: connectex: connection refused")
	fetched, err = GetProxyNodeByID(database, created.ID)
	if err != nil || fetched.LastError == "" || fetched.LatencyMs != 0 || !fetched.HasBeenProbed() {
		t.Fatalf("failed probe must record last_checked + last_error and zero latency: %+v (err=%v)", fetched, err)
	}
	if fetched.LastChecked.Before(*successCheckedAt) {
		t.Fatalf("failed probe should refresh last_checked: success=%v failure=%v", successCheckedAt, fetched.LastChecked)
	}
	ClearProxyProbeResult(database, "vps", newURL)
	fetched, _ = GetProxyNodeByID(database, created.ID)
	if fetched.HasBeenProbed() || fetched.LastError != "" || fetched.LatencyMs != 0 {
		t.Fatalf("cleared probe result must return node to never-probed state: %+v", fetched)
	}
	UpdateProxyNodeProbeResult(database, "vps", newURL, 145, "198.51.100.10", "US", "")
	if fetched, _ = GetProxyNodeByID(database, created.ID); fetched.LastChecked == nil || fetched.LastError != "" {
		t.Fatalf("successful probe must clear last_error and set last_checked: %+v", fetched)
	}

	// 4. Legacy SHA1 ID compatibility: pre-existing SHA1 record can still be queried & updated & deleted
	legacyID := proxyProfileID("home", "http://127.0.0.1:7890")
	if err := database.Create(&ProxyNodeRecord{
		ID:       legacyID,
		Profile:  "home",
		URL:      "http://127.0.0.1:7890",
		NodeName: "Legacy Home",
		Source:   "manual",
		Status:   "active",
	}).Error; err != nil {
		t.Fatalf("seed legacy SHA1 node failed: %v", err)
	}
	legacyName := "Updated Legacy"
	if _, updLeg, err := UpdateProxyNode(database, legacyID, ProxyNodePatch{NodeName: &legacyName}); err != nil || updLeg.ID != legacyID || updLeg.NodeName != legacyName {
		t.Fatalf("expected legacy SHA1 node update success, got %+v (err=%v)", updLeg, err)
	}

	// 5. DeleteProxyNodeByID removes node
	delRec, err := DeleteProxyNodeByID(database, created.ID)
	if err != nil || delRec.ID != created.ID {
		t.Fatalf("DeleteProxyNodeByID failed: %+v (err=%v)", delRec, err)
	}
	if _, err := GetProxyNodeByID(database, created.ID); err == nil {
		t.Fatal("expected deleted node lookup to fail")
	}
}

// 节点 URL 被原地修改后，旧地址的测活结论（延迟 / 错误 / last_checked）必须一并失效，新地址回到「未检测」。
func TestUpdateProxyNodeURLChangeClearsProbeResult(t *testing.T) {
	database, err := InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	created, err := CreateProxyNode(database, ProxyNodeRecord{Profile: "vps", URL: "http://127.0.0.1:20001", NodeName: "US-01"})
	if err != nil {
		t.Fatalf("CreateProxyNode failed: %v", err)
	}
	rename := "US-01 renamed"
	UpdateProxyNodeProbeResult(database, "vps", created.URL, 0, "", "", "proxy dial failed: connection refused")
	_, nextRec, err := UpdateProxyNode(database, created.ID, ProxyNodePatch{NodeName: &rename})
	if err != nil {
		t.Fatalf("rename node failed: %v", err)
	}
	if nextRec.LastError == "" || !nextRec.HasBeenProbed() {
		t.Fatalf("metadata-only edit must keep probe result: %+v", nextRec)
	}

	newURL := "http://127.0.0.1:20002"
	_, nextRec, err = UpdateProxyNode(database, created.ID, ProxyNodePatch{URL: &newURL})
	if err != nil {
		t.Fatalf("change node url failed: %v", err)
	}
	fetched, err := GetProxyNodeByID(database, created.ID)
	if err != nil || fetched.URL != newURL || fetched.LastError != "" || fetched.LatencyMs != 0 || fetched.HasBeenProbed() {
		t.Fatalf("url change must clear probe result: %+v (err=%v)", fetched, err)
	}
}
