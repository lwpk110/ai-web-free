package config

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/joho/godotenv"
)

const (
	// DataSourceLocal 表示运行态数据位于当前工作目录。
	DataSourceLocal = "local"
	// DataSourceEnvHome 表示由环境变量 AI_WEB_FREE_HOME 显式指定数据根目录。
	DataSourceEnvHome = "env_home"
	// DataSourceWorktreeFallback 表示在 Git linked worktree 中自动回退复用主 worktree 的数据目录。
	DataSourceWorktreeFallback = "worktree_fallback"
	// DataSourceIsolated 表示由 AI_WEB_FREE_ISOLATED=true 显式启用的纯净沙盒隔离模式。
	DataSourceIsolated = "isolated"
)

// RuntimePaths 描述解析后的当前进程工作目录、数据根目录及实例锁位置。
type RuntimePaths struct {
	WorkDir      string
	DataRoot     string
	MainWorktree string
	Source       string
	IsWorktree   bool
	LockFile     string
}

var (
	runtimePathsMu  sync.RWMutex
	activePaths     RuntimePaths
	activePathsOver bool
)

// SetRuntimePaths 显式设置进程级活动运行态路径（由服务与 CLI 入口初始化时调用）。
func SetRuntimePaths(rp RuntimePaths) {
	runtimePathsMu.Lock()
	activePaths = rp
	activePathsOver = true
	runtimePathsMu.Unlock()
}

// ResetRuntimePaths 清除显式设置，恢复按当前工作目录动态解析。
func ResetRuntimePaths() {
	runtimePathsMu.Lock()
	activePaths = RuntimePaths{}
	activePathsOver = false
	runtimePathsMu.Unlock()
}

// ActiveRuntimePaths 返回当前进程生效的运行态路径；若未显式设置，则基于当前工作目录动态解析。
func ActiveRuntimePaths() RuntimePaths {
	runtimePathsMu.RLock()
	if activePathsOver {
		rp := activePaths
		runtimePathsMu.RUnlock()
		return rp
	}
	runtimePathsMu.RUnlock()
	return ResolveRuntimePaths()
}

// ResolveRuntimePaths 基于当前进程工作目录与环境变量解析运行态数据根。
func ResolveRuntimePaths() RuntimePaths {
	cwd, err := os.Getwd()
	if err != nil || strings.TrimSpace(cwd) == "" {
		cwd = "."
	}
	return ResolveRuntimePathsForDir(cwd)
}

// ResolveRuntimePathsForDir 基于给定目录与当前环境变量解析运行态数据根。
func ResolveRuntimePathsForDir(cwd string) RuntimePaths {
	cwd = cleanAbsPath(cwd)
	mainRoot, isWorktree := detectGitMainWorktree(cwd)

	rp := RuntimePaths{
		WorkDir:      cwd,
		MainWorktree: mainRoot,
		IsWorktree:   isWorktree,
	}

	switch {
	case getBoolEnv("AI_WEB_FREE_ISOLATED", false):
		rp.DataRoot = cwd
		rp.Source = DataSourceIsolated
	case strings.TrimSpace(os.Getenv("AI_WEB_FREE_HOME")) != "":
		home := strings.TrimSpace(os.Getenv("AI_WEB_FREE_HOME"))
		if !filepath.IsAbs(home) {
			home = filepath.Join(cwd, home)
		}
		rp.DataRoot = cleanAbsPath(home)
		rp.Source = DataSourceEnvHome
	case !isWorktree || mainRoot == "":
		rp.DataRoot = cwd
		rp.Source = DataSourceLocal
	default:
		if isRegularFile(filepath.Join(cwd, ".env")) {
			rp.DataRoot = cwd
			rp.Source = DataSourceLocal
		} else if hasRuntimeData(mainRoot) {
			rp.DataRoot = mainRoot
			rp.Source = DataSourceWorktreeFallback
		} else {
			rp.DataRoot = cwd
			rp.Source = DataSourceLocal
		}
	}

	rp.LockFile = filepath.Join(rp.DataRoot, "data", ".instance.lock")
	return rp
}

// ResolvePath 将相对运行态路径锚定到 DataRoot；绝对路径与远程/内存 DSN 原样返回。
func (rp RuntimePaths) ResolvePath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if trimmed == ":memory:" || strings.HasPrefix(trimmed, "file:") || strings.Contains(trimmed, "://") || strings.Contains(trimmed, "@tcp(") {
		return trimmed
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	root := strings.TrimSpace(rp.DataRoot)
	if root == "" || root == "." {
		return filepath.Clean(trimmed)
	}
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(trimmed)
	if sameCleanPath(cleanTarget, cleanRoot) || hasPathPrefix(cleanTarget, cleanRoot) {
		return cleanTarget
	}
	return filepath.Join(cleanRoot, cleanTarget)
}

// LoadDotEnv 按 RuntimePaths 解析并加载 .env（仅填充进程中尚未设置的变量）。
func LoadDotEnv(rp RuntimePaths) (envPath string, loaded bool) {
	envPath = rp.ResolvePath(".env")
	content, err := os.ReadFile(envPath)
	if err != nil {
		return envPath, false
	}
	content = bytes.TrimPrefix(content, []byte("\xef\xbb\xbf"))
	envMap, err := godotenv.Unmarshal(string(content))
	if err != nil {
		return envPath, false
	}
	for k, v := range envMap {
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	return envPath, true
}

// detectGitMainWorktree 纯 Go 解析 .git 文件识别 Git linked worktree，并返回主 worktree 根目录。
// 通过校验 gitdir/commondir 的存在与否，可可靠区分 worktree 与仅含 gitdir 的 git submodule。
func detectGitMainWorktree(dir string) (string, bool) {
	gitMarker := filepath.Join(dir, ".git")
	info, err := os.Stat(gitMarker)
	if err != nil || info.IsDir() {
		return "", false
	}

	raw, err := os.ReadFile(gitMarker)
	if err != nil {
		return "", false
	}
	line := firstTrimmedLine(raw)
	if len(line) < len("gitdir:") || !strings.EqualFold(line[:len("gitdir:")], "gitdir:") {
		return "", false
	}
	gitDir := strings.TrimSpace(line[len("gitdir:"):])
	if gitDir == "" {
		return "", false
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	gitDir = cleanAbsPath(gitDir)

	commonRaw, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return "", false
	}
	commonDir := firstTrimmedLine(commonRaw)
	if commonDir == "" {
		return "", false
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(gitDir, commonDir)
	}
	commonDir = cleanAbsPath(commonDir)

	if !strings.EqualFold(filepath.Base(commonDir), ".git") {
		return "", false
	}
	mainRoot := cleanAbsPath(filepath.Dir(commonDir))
	if mainRoot == "" {
		return "", false
	}
	st, err := os.Stat(mainRoot)
	if err != nil || !st.IsDir() {
		return "", false
	}
	if sameCleanPath(mainRoot, dir) {
		return "", false
	}
	return mainRoot, true
}

func hasRuntimeData(dir string) bool {
	if isRegularFile(filepath.Join(dir, ".env")) {
		return true
	}
	if isRegularFile(filepath.Join(dir, "data", "ai-web-free.db")) {
		return true
	}
	if st, err := os.Stat(filepath.Join(dir, "data", "storage")); err == nil && st.IsDir() {
		return true
	}
	return false
}

func isRegularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func firstTrimmedLine(raw []byte) string {
	trimmed := strings.TrimSpace(string(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))))
	if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return strings.TrimSpace(trimmed)
}

func cleanAbsPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(trimmed)
}

func sameCleanPath(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func hasPathPrefix(target, prefix string) bool {
	sep := string(filepath.Separator)
	p := strings.TrimSuffix(prefix, sep) + sep
	if runtime.GOOS == "windows" {
		return len(target) >= len(p) && strings.EqualFold(target[:len(p)], p)
	}
	return strings.HasPrefix(target, p)
}
