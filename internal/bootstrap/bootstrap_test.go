package bootstrap

import (
	"os"
	"path/filepath"
	"testing"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
)

// chdirTemp 把工作目录切到临时目录，persistRotatedSessionToken 用的是相对路径。
func chdirTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	return dir
}

func readTokenFile(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "session_tokens.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPersistRotatedSessionTokenReplacesOnlyMatchingLine(t *testing.T) {
	dir := chdirTemp(t)
	if err := os.WriteFile("session_tokens.txt", []byte("aaa\nbbb\nccc\n"), 0644); err != nil {
		t.Fatal(err)
	}

	persistRotatedSessionToken("bbb", "bbb-new", "")

	if got, want := readTokenFile(t, dir), "aaa\nbbb-new\nccc\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPersistRotatedSessionTokenPreservesTeamID(t *testing.T) {
	dir := chdirTemp(t)
	if err := os.WriteFile("session_tokens.txt", []byte("aaa:team-a\nbbb\n"), 0644); err != nil {
		t.Fatal(err)
	}

	persistRotatedSessionToken("aaa", "aaa-new", "team-a")

	if got, want := readTokenFile(t, dir), "aaa-new:team-a\nbbb\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// 旧实现用 HasPrefix，短 token 会错误命中以它为前缀的另一行。
func TestPersistRotatedSessionTokenDoesNotMatchOnPrefix(t *testing.T) {
	dir := chdirTemp(t)
	if err := os.WriteFile("session_tokens.txt", []byte("abcdef\nabc\n"), 0644); err != nil {
		t.Fatal(err)
	}

	persistRotatedSessionToken("abc", "abc-new", "")

	if got, want := readTokenFile(t, dir), "abcdef\nabc-new\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPersistRotatedSessionTokenAppendsWhenAbsent(t *testing.T) {
	dir := chdirTemp(t)
	if err := os.WriteFile("session_tokens.txt", []byte("aaa\n"), 0644); err != nil {
		t.Fatal(err)
	}

	persistRotatedSessionToken("zzz", "zzz-new", "")

	if got, want := readTokenFile(t, dir), "aaa\nzzz-new\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPersistRotatedSessionTokenCreatesFileWhenMissing(t *testing.T) {
	dir := chdirTemp(t)

	persistRotatedSessionToken("old", "new", "team-x")

	if got, want := readTokenFile(t, dir), "new:team-x\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// 轮换写回后重新加载，应能读到新令牌（重启持久性）。
func TestRotatedTokenSurvivesReload(t *testing.T) {
	chdirTemp(t)
	if err := os.WriteFile("session_tokens.txt", []byte("old:team-a\n"), 0644); err != nil {
		t.Fatal(err)
	}

	persistRotatedSessionToken("old", "rotated", "team-a")

	loaded := accounts.LoadTokensFromFile("session_tokens.txt")
	if len(loaded) != 1 {
		t.Fatalf("expected 1 token, got %d", len(loaded))
	}
	if loaded[0].Token != "rotated" {
		t.Errorf("token = %q, want %q", loaded[0].Token, "rotated")
	}
	if loaded[0].TeamID != "team-a" {
		t.Errorf("teamID = %q, want %q", loaded[0].TeamID, "team-a")
	}
}

func TestExchangeSessionTokenNoopWithoutToken(t *testing.T) {
	acct := &accounts.Account{}
	if exchangeSessionToken(acct) {
		t.Error("expected false for empty session token")
	}
}

func TestApplyPoolPolicyDefaultsTo15ForChatGPTFree(t *testing.T) {
	pool := accounts.NewPool(nil)
	applyPoolPolicy(pool, "chatgpt", accounts.TypeFree)
	pol, ok := pool.Policy(accounts.TypeFree)
	if !ok {
		t.Fatal("expected policy to be set")
	}
	if pol.ActiveTarget != 15 {
		t.Errorf("ActiveTarget = %d, want 15", pol.ActiveTarget)
	}
	if pol.MinHealthy != 7 && pol.MinHealthy != 8 {
		t.Errorf("MinHealthy = %d, want 7 or 8", pol.MinHealthy)
	}
}

func TestBenchmarkInitTiming(t *testing.T) {
	t.Log("Starting Init timing test...")
	app, err := Init()
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer app.Cleanup()
	t.Log("Init completed successfully!")
}

func TestLoadProxyListPreservesClashMetadataAndMultiportPolicy(t *testing.T) {
	database, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}

	// 1. 预先写入带有完整元数据的 Clash 多端口节点与手动节点
	if err := db.ReplaceClashProxiesByProfile(database, "vps", []db.ProxyNodeRecord{
		{
			Profile:        "vps",
			URL:            "http://127.0.0.1:20001",
			NodeName:       "🇺🇸 美国专线 01",
			Region:         "US",
			Source:         "clash_sub",
			Port:           20001,
			ExitIP:         "198.51.100.20",
			DetectedRegion: "US",
		},
	}); err != nil {
		t.Fatalf("ReplaceClashProxiesByProfile failed: %v", err)
	}
	if _, err := db.CreateProxyNode(database, db.ProxyNodeRecord{
		Profile:  "vps",
		URL:      "http://127.0.0.1:10809",
		NodeName: "手动节点",
		Region:   "JP",
		Source:   "manual",
	}); err != nil {
		t.Fatalf("CreateProxyNode failed: %v", err)
	}

	// 写入冲突的 proxies.txt 与 PROXY_URL，验证重启加载绝不覆写既有 Clash 元数据
	dir := chdirTemp(t)
	if err := os.WriteFile(filepath.Join(dir, "proxies.txt"), []byte("http://127.0.0.1:20001\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROXY_URL", "http://127.0.0.1:20001")

	// 2. 向后兼容：存量 vps 已有 clash_sub 节点且未显式配置开关时默认启用
	cfg := config.Config{}
	if !resolveMultiportEnabledForProfile(database, &cfg, "vps") {
		t.Fatal("expected legacy vps profile with clash_sub nodes to enable multiport by default")
	}

	// 3. 启用状态下加载：DB 中 Clash 节点元数据完整保留
	proxies, metas := loadProxyListForProfileWithPolicy(database, "vps", true)
	if len(proxies) != 2 {
		t.Fatalf("expected 2 proxies when multiport enabled, got %v", proxies)
	}
	clashMeta := metas["http://127.0.0.1:20001"]
	if clashMeta.Source != "clash_sub" || clashMeta.NodeName != "🇺🇸 美国专线 01" || clashMeta.Port != 20001 || clashMeta.ExitIP != "198.51.100.20" {
		t.Fatalf("clash metadata was overwritten or lost: %+v", clashMeta)
	}
	recsAfter, _ := db.LoadAllProxyRecordsByProfile(database, "vps")
	var foundClash db.ProxyNodeRecord
	for _, r := range recsAfter {
		if r.URL == "http://127.0.0.1:20001" {
			foundClash = r
		}
	}
	if foundClash.Source != "clash_sub" || foundClash.NodeName != "🇺🇸 美国专线 01" || foundClash.Port != 20001 {
		t.Fatalf("db clash record overwritten on restart: %+v", foundClash)
	}

	// 4. 显式关闭多端代理开关：resolve 返回 false，运行时池仅保留手动节点，DB 仍保留 clash_sub
	if err := db.UpsertSystemSettings(database, "vps", []db.SystemSettingUpsertItem{
		{Key: "CLASH_MULTIPORT_ENABLED", Category: "proxy", Value: "false"},
	}, config.ResolveSettingsSecret(&cfg), "test"); err != nil {
		t.Fatalf("UpsertSystemSettings failed: %v", err)
	}
	if resolveMultiportEnabledForProfile(database, &cfg, "vps") {
		t.Fatal("expected explicit CLASH_MULTIPORT_ENABLED=false to override legacy compat")
	}
	proxiesOff, _ := loadProxyListForProfileWithPolicy(database, "vps", false)
	if len(proxiesOff) != 1 || proxiesOff[0] != "http://127.0.0.1:10809" {
		t.Fatalf("expected only manual proxy when multiport disabled, got %v", proxiesOff)
	}
}
