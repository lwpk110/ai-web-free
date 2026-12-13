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
	MihomoLaunchTimedOut     MihomoLaunchState = "timed_out"
)

type MihomoLaunchStatus struct {
	State             MihomoLaunchState `json:"state"`
	Supported         bool              `json:"supported"`
	Executable        string            `json:"executable,omitempty"`
	ConfigPath        string            `json:"config_path,omitempty"`
	WorkingDir        string            `json:"working_dir,omitempty"`
	CanStart          bool              `json:"can_start"`
	Message           string            `json:"message,omitempty"`
	CheckedAt         string            `json:"checked_at"`
	Candidates        []MihomoCandidate `json:"candidates,omitempty"`
	SelectedID        string            `json:"selected_id,omitempty"`
	CanSelect         bool              `json:"can_select"`
	SelectReason      string            `json:"select_reason,omitempty"`
	implicitSelection bool
}

type MihomoLauncher struct {
	mu              sync.Mutex
	selectionFile   string
	pendingUntil    time.Time
	childExit       <-chan error
	lastState       MihomoLaunchState
	lastMessage     string
	supported       func() bool
	discover        func() []MihomoCandidate
	configUsable    func(string) bool
	processExists   func() (bool, error)
	startProcess    func(string, string, string) (<-chan error, error)
	controllerReady func(context.Context, string, string) bool
}

func NewMihomoLauncher() *MihomoLauncher {
	return &MihomoLauncher{
		supported:     func() bool { return runtime.GOOS == "windows" },
		discover:      discoverMihomoCandidates,
		configUsable:  func(path string) bool { fi, err := os.Stat(path); return err == nil && !fi.IsDir() },
		processExists: localMihomoProcessExists,
		startProcess:  startMihomoProcess,
		controllerReady: func(ctx context.Context, apiURL, secret string) bool {
			return CheckMihomoStatus(ctx, apiURL, secret, "", nil).Reachable
		},
	}
}

func (l *MihomoLauncher) WithSelectionFile(path string) *MihomoLauncher {
	l.selectionFile = path
	return l
}

func (l *MihomoLauncher) Status(ctx context.Context, apiURL, secret, configPath string) MihomoLaunchStatus {
	return l.lockedStatus(ctx, apiURL, configPath, func() bool { return l.controllerReady(ctx, apiURL, secret) })
}

func (l *MihomoLauncher) StatusWithProbe(ctx context.Context, apiURL, configPath string, reachable bool) MihomoLaunchStatus {
	return l.lockedStatus(ctx, apiURL, configPath, func() bool { return reachable })
}

func (l *MihomoLauncher) lockedStatus(ctx context.Context, apiURL, configPath string, reachable func() bool) MihomoLaunchStatus {
	if !l.mu.TryLock() {
		return l.busy(apiURL)
	}
	defer l.mu.Unlock()
	return l.status(ctx, apiURL, configPath, reachable)
}

func (l *MihomoLauncher) busy(apiURL string) MihomoLaunchStatus {
	return MihomoLaunchStatus{Supported: l.supported() && isLoopbackController(apiURL), State: MihomoLaunchStarting, Message: "正在处理 Mihomo 操作，请稍候", SelectReason: "正在处理 Mihomo 操作，不能切换部署"}
}

func (l *MihomoLauncher) status(ctx context.Context, apiURL, configPath string, reachable func() bool) (st MihomoLaunchStatus) {
	st = MihomoLaunchStatus{Supported: l.supported(), CheckedAt: time.Now().UTC().Format(time.RFC3339), ConfigPath: configPath}
	if !st.Supported {
		st.State, st.Message = MihomoLaunchUnsupported, "仅支持在 Windows 本机启动 Mihomo"
		return st
	}
	if !isLoopbackController(apiURL) {
		st.Supported, st.State, st.Message = false, MihomoLaunchUnsupported, "当前配置为远程 Mihomo Controller，仅显示连接状态，不支持本机启动"
		st.ConfigPath = ""
		return st
	}
	selectionReason := l.resolveSelection(&st)
	defer func() {
		if selectionReason != "" {
			st.Message = strings.TrimPrefix(st.Message+"；"+selectionReason, "；")
		}
	}()
	if reachable() {
		l.pendingUntil = time.Time{}
		l.lastState, l.lastMessage = "", ""
		st.State, st.Message = MihomoLaunchReady, "Mihomo Controller 已就绪"
		st.SelectReason = "Mihomo 正在运行，不能切换部署"
		return st
	}
	select {
	case <-l.childExit:
		l.childExit = nil
		if !l.pendingUntil.IsZero() {
			l.lastState, l.lastMessage = MihomoLaunchFailed, "Mihomo 进程在控制器就绪前退出，请检查配置或日志"
			l.pendingUntil = time.Time{}
		}
	default:
	}
	if time.Now().Before(l.pendingUntil) {
		st.State, st.Message = MihomoLaunchStarting, "等待 Mihomo Controller 就绪"
		st.SelectReason = "Mihomo 正在启动，不能切换部署"
		return st
	}
	if !l.pendingUntil.IsZero() {
		l.pendingUntil = time.Time{}
		l.lastState, l.lastMessage = MihomoLaunchTimedOut, "等待 Mihomo Controller 就绪超时，请检查配置或日志"
	}
	defer func() {
		if l.lastState != "" {
			st.State = l.lastState
			if st.Message == "" {
				st.Message = l.lastMessage
			} else {
				st.Message = l.lastMessage + "；" + st.Message
			}
		}
	}()
	processRunning, err := l.processExists()
	if err != nil || ctx.Err() != nil {
		st.State, st.Message = MihomoLaunchUnresponsive, "无法确认 Mihomo 进程状态，已禁用启动"
		st.SelectReason = "无法确认 Mihomo 已停止，不能切换部署"
		return st
	}
	if processRunning || l.childExit != nil {
		st.State, st.Message = MihomoLaunchUnresponsive, "Mihomo 进程存在但控制器无法连接"
		st.SelectReason = "Mihomo 正在运行，不能切换部署"
		return st
	}
	st.CanSelect = l.selectionFile != "" && len(st.Candidates) > 0
	if !st.CanSelect {
		st.SelectReason = "没有可选部署或后端未配置选择存储"
	}
	st.State = MihomoLaunchNotRunning
	if selectionReason != "" {
		st.State = MihomoLaunchNotFound
	} else if configPath == "" || !l.configUsable(configPath) {
		st.Message = "Mihomo 配置文件不存在，请先生成配置"
	} else {
		st.CanStart = true
	}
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

func (l *MihomoLauncher) Start(ctx context.Context, apiURL, secret, configPath, expectedID string) MihomoLaunchStatus {
	if !l.mu.TryLock() {
		return l.busy(apiURL)
	}
	defer l.mu.Unlock()
	st := l.status(ctx, apiURL, configPath, func() bool { return l.controllerReady(ctx, apiURL, secret) })
	if !st.Supported || !st.CanStart {
		return st
	}
	if expectedID != st.SelectedID {
		st.State, st.CanStart, st.Message = MihomoLaunchFailed, false, "已选 Mihomo 部署已变更，请重新检测后再启动"
		return st
	}
	// Process/controller checks above run under the start reservation. Revalidate
	// the candidate after those probes, before persisting a default or launching.
	if !l.hasCandidate(st.SelectedID, st.Executable) || !l.configUsable(configPath) || ctx.Err() != nil {
		st.State, st.CanStart, st.Message = MihomoLaunchFailed, false, "启动前无法重新验证已选 Mihomo 部署或配置"
		return st
	}
	if l.selectionFile != "" && st.implicitSelection {
		if err := saveMihomoSelection(l.selectionFile, st.SelectedID); err != nil {
			st.State, st.CanStart, st.Message = MihomoLaunchFailed, false, "无法保存默认 Mihomo 部署选择："+err.Error()
			return st
		}
	}
	child, err := l.startProcess(st.Executable, st.WorkingDir, configPath)
	if err != nil {
		st.State, st.CanStart, st.Message = MihomoLaunchFailed, false, fmt.Sprintf("启动 Mihomo 失败: %v", err)
		return st
	}
	l.childExit = child
	l.lastState, l.lastMessage = "", ""
	l.pendingUntil = time.Now().Add(15 * time.Second)
	st.CanSelect, st.SelectReason = false, "Mihomo 正在启动，不能切换部署"
	st.State, st.CanStart, st.Message = MihomoLaunchStarting, false, "Mihomo 已启动，正在等待控制器就绪"
	return st
}

func defaultMihomoCandidatePaths() []string {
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
	return candidates
}

var errUnsupported = errors.New("mihomo launch is supported on Windows only")
