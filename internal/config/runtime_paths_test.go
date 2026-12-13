package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func clearRuntimeEnv(t *testing.T) {
	t.Helper()
	t.Setenv("AI_WEB_FREE_ISOLATED", "")
	t.Setenv("AI_WEB_FREE_HOME", "")
	t.Setenv("AI_WEB_FREE_ALLOW_SHARED_WRITE", "")
	ResetRuntimePaths()
	t.Cleanup(ResetRuntimePaths)
}

func makeFakeWorktree(t *testing.T) (mainDir, wtDir string) {
	t.Helper()
	root := t.TempDir()
	mainDir = filepath.Join(root, "main-repo")
	wtDir = filepath.Join(root, "wt-branch")

	gitWorktreeMeta := filepath.Join(mainDir, ".git", "worktrees", "wt-branch")
	if err := os.MkdirAll(gitWorktreeMeta, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitWorktreeMeta, "commondir"), []byte("../..\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+gitWorktreeMeta+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return mainDir, wtDir
}

func TestResolveRuntimePaths_NormalDir(t *testing.T) {
	clearRuntimeEnv(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}

	rp := ResolveRuntimePathsForDir(dir)
	if rp.IsWorktree {
		t.Fatalf("expected IsWorktree=false, got true")
	}
	if rp.Source != DataSourceLocal {
		t.Fatalf("Source = %q, want %q", rp.Source, DataSourceLocal)
	}
	if !sameCleanPath(rp.DataRoot, dir) {
		t.Fatalf("DataRoot = %q, want %q", rp.DataRoot, dir)
	}
}

func TestResolveRuntimePaths_WorktreeFallbackIgnoresEmptyLocalDataDir(t *testing.T) {
	clearRuntimeEnv(t)
	mainDir, wtDir := makeFakeWorktree(t)

	if err := os.MkdirAll(filepath.Join(mainDir, "data"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainDir, "data", "ai-web-free.db"), []byte("sqlite"), 0644); err != nil {
		t.Fatal(err)
	}
	// 即使当前 worktree 意外存在空 data 目录，也不应阻断回退到主 worktree。
	if err := os.MkdirAll(filepath.Join(wtDir, "data"), 0755); err != nil {
		t.Fatal(err)
	}

	rp := ResolveRuntimePathsForDir(wtDir)
	if !rp.IsWorktree {
		t.Fatalf("expected IsWorktree=true")
	}
	if rp.Source != DataSourceWorktreeFallback {
		t.Fatalf("Source = %q, want %q", rp.Source, DataSourceWorktreeFallback)
	}
	if !sameCleanPath(rp.DataRoot, mainDir) {
		t.Fatalf("DataRoot = %q, want %q", rp.DataRoot, mainDir)
	}
	if !sameCleanPath(rp.MainWorktree, mainDir) {
		t.Fatalf("MainWorktree = %q, want %q", rp.MainWorktree, mainDir)
	}
}

func TestResolveRuntimePaths_WorktreeFallbackSkippedWhenMainEmpty(t *testing.T) {
	clearRuntimeEnv(t)
	_, wtDir := makeFakeWorktree(t)

	rp := ResolveRuntimePathsForDir(wtDir)
	if !rp.IsWorktree {
		t.Fatalf("expected IsWorktree=true")
	}
	if rp.Source != DataSourceLocal {
		t.Fatalf("Source = %q, want %q", rp.Source, DataSourceLocal)
	}
	if !sameCleanPath(rp.DataRoot, wtDir) {
		t.Fatalf("DataRoot = %q, want %q", rp.DataRoot, wtDir)
	}
}

func TestResolveRuntimePaths_WorktreeLocalDotEnvOptIn(t *testing.T) {
	clearRuntimeEnv(t)
	mainDir, wtDir := makeFakeWorktree(t)

	if err := os.WriteFile(filepath.Join(mainDir, ".env"), []byte("SERVER_PORT=18080\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".env"), []byte("SERVER_PORT=19090\n"), 0644); err != nil {
		t.Fatal(err)
	}

	rp := ResolveRuntimePathsForDir(wtDir)
	if rp.Source != DataSourceLocal {
		t.Fatalf("Source = %q, want %q", rp.Source, DataSourceLocal)
	}
	if !sameCleanPath(rp.DataRoot, wtDir) {
		t.Fatalf("DataRoot = %q, want %q", rp.DataRoot, wtDir)
	}
}

func TestResolveRuntimePaths_IsolatedModeDoesNotLoadMainDotEnv(t *testing.T) {
	clearRuntimeEnv(t)
	mainDir, wtDir := makeFakeWorktree(t)

	const testKey = "TEST_WORKTREE_MAIN_ONLY_KEY"
	t.Setenv(testKey, "")
	if err := os.WriteFile(filepath.Join(mainDir, ".env"), []byte(testKey+"=from_main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AI_WEB_FREE_ISOLATED", "true")

	rp := ResolveRuntimePathsForDir(wtDir)
	if rp.Source != DataSourceIsolated {
		t.Fatalf("Source = %q, want %q", rp.Source, DataSourceIsolated)
	}
	if !sameCleanPath(rp.DataRoot, wtDir) {
		t.Fatalf("DataRoot = %q, want %q", rp.DataRoot, wtDir)
	}
	if _, loaded := LoadDotEnv(rp); loaded {
		t.Fatalf("expected isolated mode not to load main .env")
	}
	if got := os.Getenv(testKey); got != "" {
		t.Fatalf("expected %s to stay empty in isolated mode, got %q", testKey, got)
	}
}

func TestResolveRuntimePaths_EnvHomeOverride(t *testing.T) {
	clearRuntimeEnv(t)
	mainDir, wtDir := makeFakeWorktree(t)
	if err := os.WriteFile(filepath.Join(mainDir, ".env"), []byte("SERVER_PORT=18080\n"), 0644); err != nil {
		t.Fatal(err)
	}
	customHome := filepath.Join(t.TempDir(), "shared-home")
	t.Setenv("AI_WEB_FREE_HOME", customHome)

	rp := ResolveRuntimePathsForDir(wtDir)
	if rp.Source != DataSourceEnvHome {
		t.Fatalf("Source = %q, want %q", rp.Source, DataSourceEnvHome)
	}
	if !sameCleanPath(rp.DataRoot, customHome) {
		t.Fatalf("DataRoot = %q, want %q", rp.DataRoot, customHome)
	}
}

func TestResolveRuntimePaths_GitSubmoduleNotTreatedAsWorktree(t *testing.T) {
	clearRuntimeEnv(t)
	root := t.TempDir()
	subDir := filepath.Join(root, "vendor-sub")
	modGitDir := filepath.Join(root, ".git", "modules", "vendor-sub")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(modGitDir, 0755); err != nil {
		t.Fatal(err)
	}
	// Git submodule 仅包含 gitdir 指向 .git/modules/<name>，不存在 commondir。
	if err := os.WriteFile(filepath.Join(subDir, ".git"), []byte("gitdir: ../.git/modules/vendor-sub\n"), 0644); err != nil {
		t.Fatal(err)
	}

	rp := ResolveRuntimePathsForDir(subDir)
	if rp.IsWorktree {
		t.Fatalf("expected submodule not to be treated as linked worktree")
	}
	if rp.Source != DataSourceLocal {
		t.Fatalf("Source = %q, want %q", rp.Source, DataSourceLocal)
	}
}

func TestRuntimePaths_ResolvePathAndApplyIdempotent(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "data-root")
	rp := RuntimePaths{
		WorkDir:  t.TempDir(),
		DataRoot: dataRoot,
		Source:   DataSourceWorktreeFallback,
		LockFile: filepath.Join(dataRoot, "data", ".instance.lock"),
	}

	absCustom := filepath.Join(t.TempDir(), "custom.db")
	for _, preserved := range []string{
		":memory:",
		"file:memdb1?mode=memory",
		"postgres://user:pass@localhost:5432/neondb?sslmode=require",
		"user:pass@tcp(127.0.0.1:3306)/aidb",
		absCustom,
	} {
		if got := rp.ResolvePath(preserved); got != filepath.Clean(preserved) && got != preserved {
			t.Errorf("ResolvePath(%q) = %q, want preserved", preserved, got)
		}
	}

	cfg := Config{
		DatabaseURL:      "data/ai-web-free.db",
		DBLocalPath:      "data/ai-web-free.db",
		StorageDir:       "data/storage",
		AuditLogFile:     "data/audit.jsonl",
		PromptPlazaFile:  "prompt_plaza_cache.json",
		DebugToolLog:     "tool_debug.log",
		MihomoConfigPath: "data/mihomo_test.yaml",
	}
	cfg.ApplyRuntimePaths(rp)
	firstDB := cfg.DatabaseURL
	firstStorage := cfg.StorageDir
	cfg.ApplyRuntimePaths(rp)

	wantDB := filepath.Join(dataRoot, "data", "ai-web-free.db")
	wantStorage := filepath.Join(dataRoot, "data", "storage")
	if cfg.DatabaseURL != wantDB || firstDB != wantDB {
		t.Fatalf("DatabaseURL = %q (first %q), want %q", cfg.DatabaseURL, firstDB, wantDB)
	}
	if cfg.StorageDir != wantStorage || firstStorage != wantStorage {
		t.Fatalf("StorageDir = %q (first %q), want %q", cfg.StorageDir, firstStorage, wantStorage)
	}
	if cfg.AuditLogFile != filepath.Join(dataRoot, "data", "audit.jsonl") {
		t.Fatalf("AuditLogFile = %q", cfg.AuditLogFile)
	}
	if cfg.PromptPlazaFile != filepath.Join(dataRoot, "prompt_plaza_cache.json") {
		t.Fatalf("PromptPlazaFile = %q", cfg.PromptPlazaFile)
	}
	if cfg.DebugToolLog != filepath.Join(dataRoot, "tool_debug.log") {
		t.Fatalf("DebugToolLog = %q", cfg.DebugToolLog)
	}
	if cfg.MihomoConfigPath != filepath.Join(dataRoot, "data", "mihomo_test.yaml") {
		t.Fatalf("MihomoConfigPath = %q", cfg.MihomoConfigPath)
	}

	posixCfg := Config{MihomoConfigPath: "/etc/mihomo/config.yaml"}
	posixCfg.ApplyRuntimePaths(rp)
	if posixCfg.MihomoConfigPath != "/etc/mihomo/config.yaml" {
		t.Fatalf("expected POSIX MihomoConfigPath to remain untouched, got %q", posixCfg.MihomoConfigPath)
	}
}

func TestResolveMihomoConfigPath_CrossPlatformDefaults(t *testing.T) {
	if got := defaultMihomoConfigPathForOS("windows"); got != "data/mihomo.yaml" {
		t.Fatalf("windows default = %q, want data/mihomo.yaml", got)
	}
	if got := defaultMihomoConfigPathForOS("linux"); got != "/etc/mihomo/config.yaml" {
		t.Fatalf("linux default = %q, want /etc/mihomo/config.yaml", got)
	}
	if !isPOSIXDriveRelativeForOS("windows", "/etc/mihomo/config.yaml") {
		t.Fatal("expected /etc/mihomo/config.yaml to be detected as POSIX drive-relative on Windows")
	}
	if isPOSIXDriveRelativeForOS("linux", "/etc/mihomo/config.yaml") {
		t.Fatal("expected /etc/mihomo/config.yaml not to be flagged on Linux")
	}

	winRoot := filepath.Join(t.TempDir(), "win-root")
	wantWinDefault := filepath.Join(winRoot, "data", "mihomo.yaml")
	for _, raw := range []string{"", "   ", "/etc/mihomo/config.yaml", `\etc\mihomo\config.yaml`} {
		got := resolveMihomoConfigPathForOS("windows", raw, winRoot)
		if filepath.ToSlash(got) != filepath.ToSlash(wantWinDefault) {
			t.Fatalf("resolveMihomoConfigPathForOS(windows, %q) = %q, want %q", raw, got, wantWinDefault)
		}
	}
	customRel := resolveMihomoConfigPathForOS("windows", "data/mihomo_test.yaml", winRoot)
	if filepath.ToSlash(customRel) != filepath.ToSlash(filepath.Join(winRoot, "data", "mihomo_test.yaml")) {
		t.Fatalf("windows relative path = %q", customRel)
	}
	customWinAbs := resolveMihomoConfigPathForOS("windows", `D:\custom\mihomo.yaml`, winRoot)
	if filepath.ToSlash(customWinAbs) != "D:/custom/mihomo.yaml" && customWinAbs != `D:\custom\mihomo.yaml` {
		t.Fatalf("windows absolute path = %q", customWinAbs)
	}

	linuxDefault := resolveMihomoConfigPathForOS("linux", "", "/opt/ai-web-free")
	if linuxDefault != "/etc/mihomo/config.yaml" {
		t.Fatalf("linux empty default = %q, want /etc/mihomo/config.yaml", linuxDefault)
	}
	linuxExplicit := resolveMihomoConfigPathForOS("linux", "/etc/mihomo/config.yaml", "/opt/ai-web-free")
	if linuxExplicit != "/etc/mihomo/config.yaml" {
		t.Fatalf("linux explicit = %q, want /etc/mihomo/config.yaml", linuxExplicit)
	}
}

func TestInstanceLock_MutualExclusionAndRelease(t *testing.T) {
	clearRuntimeEnv(t)
	dataRoot := filepath.Join(t.TempDir(), "shared-root")
	wtDir := filepath.Join(t.TempDir(), "wt-one")
	rp := RuntimePaths{
		WorkDir:  wtDir,
		DataRoot: dataRoot,
		Source:   DataSourceWorktreeFallback,
		LockFile: filepath.Join(dataRoot, "data", ".instance.lock"),
	}

	lock1, err := AcquireInstanceLock(rp, "18080")
	if err != nil {
		t.Fatalf("first AcquireInstanceLock failed: %v", err)
	}
	if lock1 == nil {
		t.Fatalf("expected non-nil lock1")
	}

	raw, err := os.ReadFile(rp.LockFile)
	if err != nil {
		t.Fatalf("read lock file failed: %v", err)
	}
	var info InstanceLockInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatalf("unmarshal lock info failed: %v", err)
	}
	if info.PID != os.Getpid() || !sameCleanPath(info.DataRoot, dataRoot) || info.Port != "18080" {
		t.Fatalf("unexpected lock metadata: %+v", info)
	}

	_, err = AcquireInstanceLock(rp, "18081")
	if err == nil {
		t.Fatalf("expected second AcquireInstanceLock on same DataRoot to fail")
	}
	errMsg := err.Error()
	if !strings.Contains(errMsg, strconv.Itoa(os.Getpid())) || !strings.Contains(errMsg, dataRoot) {
		t.Fatalf("unexpected lock contention error message: %s", errMsg)
	}

	t.Setenv("AI_WEB_FREE_ALLOW_SHARED_WRITE", "true")
	lockBypass, err := AcquireInstanceLock(rp, "18081")
	if err != nil || lockBypass != nil {
		t.Fatalf("expected AI_WEB_FREE_ALLOW_SHARED_WRITE=true to bypass lock, got lock=%v err=%v", lockBypass, err)
	}
	t.Setenv("AI_WEB_FREE_ALLOW_SHARED_WRITE", "")

	if err := lock1.Release(); err != nil {
		t.Fatalf("Release lock1 failed: %v", err)
	}

	lock2, err := AcquireInstanceLock(rp, "18081")
	if err != nil {
		t.Fatalf("expected AcquireInstanceLock after Release to succeed, got: %v", err)
	}
	_ = lock2.Release()
}
