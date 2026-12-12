package proxy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

type MihomoLaunchState string

const (
	MihomoLaunchUnsupported  MihomoLaunchState = "unsupported"
	MihomoLaunchNotFound     MihomoLaunchState = "not_found"
	MihomoLaunchNotRunning   MihomoLaunchState = "not_running"
	MihomoLaunchStarting     MihomoLaunchState = "starting"
	MihomoLaunchReady        MihomoLaunchState = "controller_ready"
	MihomoLaunchUnresponsive MihomoLaunchState = "process_controller_unreachable"
	MihomoLaunchFailed       MihomoLaunchState = "failed"
)

type MihomoLaunchStatus struct {
	State      MihomoLaunchState `json:"state"`
	Supported  bool              `json:"supported"`
	Executable string            `json:"executable,omitempty"`
	ConfigPath string            `json:"config_path,omitempty"`
	WorkingDir string            `json:"working_dir,omitempty"`
	CanStart   bool              `json:"can_start"`
	Message    string            `json:"message,omitempty"`
	CheckedAt  string            `json:"checked_at"`
}

type MihomoLauncher struct {
	mu       sync.Mutex
	proc     *launchProcess
	starting bool
}

func NewMihomoLauncher() *MihomoLauncher { return &MihomoLauncher{} }

func (l *MihomoLauncher) Status(ctx context.Context, apiURL, secret, configPath string) MihomoLaunchStatus {
	st := MihomoLaunchStatus{Supported: runtime.GOOS == "windows", CheckedAt: time.Now().UTC().Format(time.RFC3339), ConfigPath: configPath}
	if !st.Supported {
		st.State, st.Message = MihomoLaunchUnsupported, "仅支持在 Windows 本机启动 Mihomo"
		return st
	}
	exe, dir := discoverMihomoExecutable(configPath)
	st.Executable, st.WorkingDir = exe, dir
	if exe == "" {
		st.State, st.Message = MihomoLaunchNotFound, "未找到可信部署目录中的 mihomo.exe"
		return st
	}
	if configPath == "" {
		st.State, st.Message = MihomoLaunchNotRunning, "Mihomo 配置文件路径未配置"
		return st
	}
	if fi, err := os.Stat(configPath); err != nil || fi.IsDir() {
		st.State, st.Message = MihomoLaunchNotRunning, "Mihomo 配置文件不存在，请先生成配置"
		return st
	}
	l.mu.Lock()
	starting := l.starting
	p := l.proc
	l.mu.Unlock()
	if starting {
		st.State, st.Message = MihomoLaunchStarting, "Mihomo 正在启动，请稍候"
		return st
	}
	if p != nil && p.alive() {
		st.State, st.Message, st.CanStart = MihomoLaunchUnresponsive, "Mihomo 进程存在但控制器无法连接", false
	}
	if p == nil || !p.alive() {
		st.State, st.CanStart = MihomoLaunchNotRunning, true
	}
	return st
}

func (l *MihomoLauncher) Start(ctx context.Context, apiURL, secret, configPath string) MihomoLaunchStatus {
	st := l.Status(ctx, apiURL, secret, configPath)
	if !st.Supported || !st.CanStart {
		return st
	}
	l.mu.Lock()
	if l.starting {
		l.mu.Unlock()
		st.State, st.CanStart, st.Message = MihomoLaunchStarting, false, "Mihomo 正在启动，请稍候"
		return st
	}
	l.starting = true
	l.mu.Unlock()
	defer func() { l.mu.Lock(); l.starting = false; l.mu.Unlock() }()
	// Re-check immediately before spawning to deduplicate concurrent clicks.
	if again := l.Status(ctx, apiURL, secret, configPath); !again.CanStart {
		return again
	}
	p, err := startMihomoProcess(st.Executable, st.WorkingDir, configPath)
	if err != nil {
		st.State, st.CanStart, st.Message = MihomoLaunchFailed, false, fmt.Sprintf("启动 Mihomo 失败: %v", err)
		return st
	}
	l.mu.Lock()
	l.proc = p
	l.mu.Unlock()
	st.State, st.CanStart, st.Message = MihomoLaunchStarting, false, "Mihomo 已启动，正在等待控制器就绪"
	return st
}

func discoverMihomoExecutable(configPath string) (string, string) {
	var candidates []string
	if d := filepath.Dir(configPath); d != "." && d != "" {
		candidates = append(candidates, filepath.Join(d, "mihomo.exe"), filepath.Join(d, "verge-mihomo.exe"))
	}
	for _, root := range []string{os.Getenv("LOCALAPPDATA"), os.Getenv("PROGRAMFILES"), os.Getenv("PROGRAMFILES(X86)")} {
		if root != "" {
			candidates = append(candidates, filepath.Join(root, "Clash Verge", "mihomo.exe"), filepath.Join(root, "Clash Verge", "verge-mihomo.exe"))
		}
	}
	for _, p := range candidates {
		if !filepath.IsAbs(p) {
			continue
		}
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, filepath.Dir(p)
		}
	}
	return "", ""
}

var errUnsupported = errors.New("mihomo launch is supported on Windows only")
