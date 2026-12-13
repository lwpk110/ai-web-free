package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	mu              sync.Mutex
	starting        bool
	supported       func() bool
	discover        func(string) (string, string)
	configUsable    func(string) bool
	processExists   func() (bool, error)
	startProcess    func(string, string, string) error
	controllerReady func(context.Context, string, string) bool
}

func NewMihomoLauncher() *MihomoLauncher {
	return &MihomoLauncher{
		supported:     func() bool { return runtime.GOOS == "windows" },
		discover:      discoverMihomoExecutable,
		configUsable:  func(path string) bool { fi, err := os.Stat(path); return err == nil && !fi.IsDir() },
		processExists: localMihomoProcessExists,
		startProcess:  func(exe, dir, config string) error { _, err := startMihomoProcess(exe, dir, config); return err },
		controllerReady: func(ctx context.Context, apiURL, secret string) bool {
			return CheckMihomoStatus(ctx, apiURL, secret, "", nil).Reachable
		},
	}
}

func (l *MihomoLauncher) Status(ctx context.Context, apiURL, secret, configPath string) MihomoLaunchStatus {
	st := MihomoLaunchStatus{Supported: l.supported(), CheckedAt: time.Now().UTC().Format(time.RFC3339), ConfigPath: configPath}
	if !st.Supported {
		st.State, st.Message = MihomoLaunchUnsupported, "仅支持在 Windows 本机启动 Mihomo"
		return st
	}
	if !isLoopbackController(apiURL) {
		st.Supported, st.State, st.Message = false, MihomoLaunchUnsupported, "当前配置为远程 Mihomo Controller，仅显示连接状态，不支持本机启动"
		st.ConfigPath = ""
		return st
	}
	exe, dir := l.discover(configPath)
	st.Executable, st.WorkingDir = exe, dir
	if exe == "" {
		st.State, st.Message = MihomoLaunchNotFound, "未找到可信部署目录中的 mihomo.exe"
		return st
	}
	if configPath == "" {
		st.State, st.Message = MihomoLaunchNotRunning, "Mihomo 配置文件路径未配置"
		return st
	}
	if !l.configUsable(configPath) {
		st.State, st.Message = MihomoLaunchNotRunning, "Mihomo 配置文件不存在，请先生成配置"
		return st
	}
	l.mu.Lock()
	starting := l.starting
	l.mu.Unlock()
	if starting {
		st.State, st.Message = MihomoLaunchStarting, "Mihomo 正在启动，请稍候"
		return st
	}
	if l.controllerReady(ctx, apiURL, secret) {
		st.State, st.Message = MihomoLaunchReady, "Mihomo Controller 已就绪"
		return st
	}
	processRunning, err := l.processExists()
	if err != nil {
		st.State, st.Message = MihomoLaunchUnresponsive, "无法确认 Mihomo 进程状态，已禁用启动"
		return st
	}
	if processRunning {
		st.State, st.Message = MihomoLaunchUnresponsive, "Mihomo 进程存在但控制器无法连接"
		return st
	}
	st.State, st.CanStart = MihomoLaunchNotRunning, true
	return st
}

func isLoopbackController(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return false
	}
	if strings.EqualFold(u.Hostname(), "localhost") {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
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
	// Re-check environmental state while holding the start reservation.
	if !l.configUsable(configPath) {
		st.State, st.CanStart, st.Message = MihomoLaunchNotRunning, false, "Mihomo 配置文件不存在，请先生成配置"
		return st
	}
	if l.controllerReady(ctx, apiURL, secret) {
		st.State, st.CanStart, st.Message = MihomoLaunchReady, false, "Mihomo Controller 已就绪"
		return st
	}
	processRunning, processErr := l.processExists()
	if processErr != nil || processRunning {
		st.State, st.CanStart = MihomoLaunchUnresponsive, false
		st.Message = "无法确认 Mihomo 进程状态，已禁用启动"
		if processErr == nil {
			st.Message = "Mihomo 进程存在但控制器无法连接"
		}
		return st
	}
	if err := l.startProcess(st.Executable, st.WorkingDir, configPath); err != nil {
		st.State, st.CanStart, st.Message = MihomoLaunchFailed, false, fmt.Sprintf("启动 Mihomo 失败: %v", err)
		return st
	}
	st.State, st.CanStart, st.Message = MihomoLaunchStarting, false, "Mihomo 已启动，正在等待控制器就绪"
	return st
}

func discoverMihomoExecutable(configPath string) (string, string) {
	var candidates []string
	for _, root := range []string{os.Getenv("LOCALAPPDATA"), os.Getenv("PROGRAMFILES"), os.Getenv("PROGRAMFILES(X86)")} {
		if root != "" {
			for _, bin := range []string{"mihomo.exe", "verge-mihomo.exe"} {
				candidates = append(candidates,
					filepath.Join(root, "Clash Verge", "resources", bin),
					filepath.Join(root, "Clash Verge", bin),
				)
			}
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
