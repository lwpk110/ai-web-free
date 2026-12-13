package proxy

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testLauncher(process *bool, starts *atomic.Int32, gate chan struct{}) *MihomoLauncher {
	l := NewMihomoLauncher()
	l.supported = func() bool { return true }
	l.discover = func() []MihomoCandidate {
		return []MihomoCandidate{{ID: "first", Path: filepath.Join("trusted", "mihomo.exe")}}
	}
	l.configUsable = func(string) bool { return true }
	l.processExists = func(context.Context, string, string) (bool, error) { return *process, nil }
	l.controllerPortBusy = func(context.Context, string) bool { return false }
	l.controllerReady = func(context.Context, string, string) bool { return false }
	l.startProcess = func(_, _, _, _ string) (<-chan error, error) {
		starts.Add(1)
		if gate != nil {
			<-gate
		}
		*process = true
		return nil, nil
	}
	return l
}

func TestMihomoLauncherDeduplicatesConcurrentStartAndBlocksLiveUnresponsiveProcess(t *testing.T) {
	process := false
	var starts atomic.Int32
	gate := make(chan struct{})
	l := testLauncher(&process, &starts, gate)
	entered := make(chan struct{})
	finished := make(chan struct{})
	spawn := l.startProcess
	l.startProcess = func(exe, dir, cfg, extCtl string) (<-chan error, error) {
		close(entered)
		return spawn(exe, dir, cfg, extCtl)
	}
	controllerURL := "http://127.0.0.1:9090"
	const config = "trusted-config"
	go func() { defer close(finished); l.Start(context.Background(), controllerURL, "", config, "first") }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("launch never reached the fake process starter")
	}
	second := l.Start(context.Background(), controllerURL, "", config, "first")
	if second.State != MihomoLaunchStarting {
		t.Fatalf("second start state = %s", second.State)
	}
	if err := l.Select(context.Background(), controllerURL, "", config, "first"); err == nil {
		t.Fatal("selection raced the launch reservation")
	}
	close(gate)
	<-finished
	l.pendingUntil = time.Now().Add(-time.Second)
	if starts.Load() != 1 {
		t.Fatalf("start calls = %d, want 1", starts.Load())
	}
	status := l.Status(context.Background(), controllerURL, "", config)
	if status.State != MihomoLaunchTimedOut || status.CanStart || status.CanSelect {
		t.Fatalf("live unresponsive process should block start: %+v", status)
	}
	if got := l.Start(context.Background(), controllerURL, "", config, "first"); got.CanStart || starts.Load() != 1 {
		t.Fatalf("unexpected repeated launch: %+v starts=%d", got, starts.Load())
	}
	process = false
	l.startProcess = func(_, _, _, _ string) (<-chan error, error) { starts.Add(1); return nil, nil }
	if got := l.Start(context.Background(), controllerURL, "", config, "first"); got.State != MihomoLaunchStarting || starts.Load() != 2 {
		t.Fatalf("retry after confirmed exit failed: %+v starts=%d", got, starts.Load())
	}
}

func TestMihomoSelectionPersistsAndMissingSelectionDoesNotFallBack(t *testing.T) {
	ctx := context.Background()
	const controller = "http://localhost:9"
	path := filepath.Join(t.TempDir(), "selection")
	var starts atomic.Int32
	running := false
	l := testLauncher(&running, &starts, nil).WithSelectionFile(path)
	first := l.discover()[0]
	second := MihomoCandidate{ID: "second", Path: filepath.Join("other", "verge-mihomo.exe")}
	l.discover = func() []MihomoCandidate { return []MihomoCandidate{first, second} }
	if st := l.Status(ctx, controller, "", "config"); st.CanStart || !st.CanSelect || st.SelectedID != "" {
		t.Fatalf("multiple candidates must require selection: %+v", st)
	}
	if err := l.Select(ctx, controller, "", "config", second.Path); err == nil {
		t.Fatal("accepted path instead of candidate ID")
	}
	if err := l.Select(ctx, controller, "", "config", first.ID); err != nil {
		t.Fatal(err)
	}
	if err := l.Select(ctx, controller, "", "config", second.ID); err != nil {
		t.Fatal(err)
	}
	restarted := testLauncher(&running, &starts, nil).WithSelectionFile(path)
	restarted.discover = l.discover
	if st := restarted.Status(ctx, controller, "", "config"); st.SelectedID != second.ID || !st.CanStart {
		t.Fatalf("did not restore selection: %+v", st)
	}
	if st := restarted.Start(ctx, controller, "", "config", first.ID); st.State != MihomoLaunchFailed || starts.Load() != 0 {
		t.Fatalf("stale ID launched a different selection: %+v", st)
	}
	restarted.controllerReady = func(context.Context, string, string) bool { return true }
	if st := restarted.Status(ctx, controller, "", "config"); st.State != MihomoLaunchReady || st.CanSelect || st.CanStart {
		t.Fatalf("ready controller did not lock operations: %+v", st)
	}
	if err := restarted.Select(ctx, controller, "", "config", first.ID); err == nil {
		t.Fatal("ready controller allowed selection")
	}
	restarted.controllerReady = func(context.Context, string, string) bool { return false }
	restarted.discover = func() []MihomoCandidate { return []MihomoCandidate{first} }
	if st := restarted.Start(ctx, controller, "", "config", second.ID); st.SelectedID != second.ID || st.CanStart || starts.Load() != 0 {
		t.Fatalf("missing candidate fell back: %+v", st)
	}
	running = true
	if err := restarted.Select(ctx, controller, "", "config", first.ID); err == nil {
		t.Fatal("selection allowed while running")
	}
	restarted.processExists = func(context.Context, string, string) (bool, error) { return false, errors.New("cannot inspect") }
	if err := restarted.Select(ctx, controller, "", "config", first.ID); err == nil {
		t.Fatal("selection allowed with unknown process status")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != second.ID+"\n" {
		t.Fatalf("selection changed: %q %v", data, err)
	}
}

func TestMihomoCandidatePathsAreAbsoluteExistingLocalFiles(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(base, "mihomo.exe")
	alphaExe := filepath.Join(base, "verge-mihomo-alpha.exe")
	wrongName := filepath.Join(base, "other.exe")
	for _, path := range []string{exe, alphaExe, wrongName} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	got := mihomoCandidates([]string{
		exe,
		alphaExe,
		"mihomo.exe",
		exe,
		filepath.Join(base, "missing", "mihomo.exe"),
		wrongName,
		`\\server\share\mihomo.exe`,
		`//server/share/mihomo.exe`,
	})
	if len(got) != 2 || got[0].Path != exe || got[1].Path != alphaExe || got[0].ID == "" || got[1].ID == "" {
		t.Fatalf("unexpected candidates: %+v", got)
	}
}

func TestValidateMihomoExecutablePathStrictRules(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mihomoExe := filepath.Join(base, "mihomo.exe")
	vergeExe := filepath.Join(base, "verge-mihomo.exe")
	alphaExe := filepath.Join(base, "verge-mihomo-alpha.exe")
	cmdExe := filepath.Join(base, "cmd.exe")
	for _, p := range []string{mihomoExe, vergeExe, alphaExe, cmdExe} {
		if err := os.WriteFile(p, []byte("stub"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dirAsExe := filepath.Join(base, "dir-as-exe", "mihomo.exe")
	if err := os.MkdirAll(dirAsExe, 0700); err != nil {
		t.Fatal(err)
	}

	// Valid whitelisted binaries (including quoted path)
	for _, valid := range []string{mihomoExe, vergeExe, alphaExe, `"` + alphaExe + `"`} {
		resolved, err := ValidateMihomoExecutablePath(valid)
		if err != nil {
			t.Fatalf("expected valid path %q, got error: %v", valid, err)
		}
		if resolved == "" {
			t.Fatalf("expected non-empty resolved path for %q", valid)
		}
	}

	// Rejected paths
	invalidCases := []struct {
		name string
		path string
	}{
		{"empty", "   "},
		{"nul", mihomoExe + "\x00"},
		{"newline", mihomoExe + "\n"},
		{"relative_name", "mihomo.exe"},
		{"relative_dot", filepath.Join(".", "mihomo.exe")},
		{"unc_backslash", `\\127.0.0.1\c$\mihomo.exe`},
		{"unc_slash", `//server/share/verge-mihomo.exe`},
		{"device_path", `\\?\C:\mihomo.exe`},
		{"disallowed_name", cmdExe},
		{"missing_file", filepath.Join(base, "missing", "mihomo.exe")},
		{"directory", dirAsExe},
	}
	for _, tc := range invalidCases {
		if got, err := ValidateMihomoExecutablePath(tc.path); err == nil {
			t.Fatalf("case %s (%q): expected error, got %q", tc.name, tc.path, got)
		} else if !errors.Is(err, ErrInvalidMihomoPath) {
			t.Fatalf("case %s (%q): error does not wrap ErrInvalidMihomoPath: %v", tc.name, tc.path, err)
		}
	}

	// Symlink pointing to another file must be rejected (best-effort on hosts allowing symlinks)
	symPath := filepath.Join(base, "symlink-dir", "mihomo.exe")
	if err := os.MkdirAll(filepath.Dir(symPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cmdExe, symPath); err == nil {
		if got, vErr := ValidateMihomoExecutablePath(symPath); vErr == nil {
			t.Fatalf("symlink to cmd.exe was accepted: %q", got)
		} else if !errors.Is(vErr, ErrInvalidMihomoPath) {
			t.Fatalf("symlink error does not wrap ErrInvalidMihomoPath: %v", vErr)
		}
	}
}

func TestMihomoSelectPathPersistsAndAllowsLaunchWithoutDiscoveredCandidates(t *testing.T) {
	ctx := context.Background()
	const controller = "http://127.0.0.1:9"
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	customExe := filepath.Join(base, "custom", "verge-mihomo-alpha.exe")
	if err := os.MkdirAll(filepath.Dir(customExe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(customExe, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	selectionFile := filepath.Join(base, "data", "mihomo-selection")
	runtimeDir := filepath.Join(base, "data", "mihomo-runtime")
	configFile := filepath.Join(base, "data", "mihomo.yaml")

	var starts atomic.Int32
	var startedExe, startedDir, startedCfg, startedCtl string
	running := false
	l := testLauncher(&running, &starts, nil).WithSelectionFile(selectionFile).WithRuntimeDir(runtimeDir)
	l.discover = func() []MihomoCandidate { return nil }
	l.startProcess = func(exe, dir, cfg, extCtl string) (<-chan error, error) {
		starts.Add(1)
		startedExe, startedDir, startedCfg, startedCtl = exe, dir, cfg, extCtl
		return nil, nil
	}

	// Initially no discovered candidates, but admin MUST still be allowed to enter custom path.
	initial := l.Status(ctx, controller, "", configFile)
	if initial.State != MihomoLaunchNotFound || !initial.CanSelect || initial.CanStart {
		t.Fatalf("expected CanSelect=true when no candidates exist: %+v", initial)
	}

	// Invalid path rejected without modifying selection.
	if _, err := l.SelectPath(ctx, controller, "", configFile, filepath.Join(base, "cmd.exe")); !errors.Is(err, ErrInvalidMihomoPath) {
		t.Fatalf("expected ErrInvalidMihomoPath, got %v", err)
	}

	// Valid custom path persists and unlocks launch with isolated runtimeDir.
	updated, err := l.SelectPath(ctx, controller, "", configFile, customExe)
	if err != nil {
		t.Fatalf("SelectPath valid exe failed: %v", err)
	}
	if !updated.CanStart || updated.Executable != customExe || updated.CustomPath != customExe {
		t.Fatalf("unexpected status after SelectPath: %+v", updated)
	}
	if updated.WorkingDir != runtimeDir {
		t.Fatalf("working_dir = %q, want isolated runtimeDir %q", updated.WorkingDir, runtimeDir)
	}
	if len(updated.Candidates) != 1 || updated.Candidates[0].Source != "custom" || updated.Candidates[0].ID != updated.SelectedID {
		t.Fatalf("custom candidate missing from candidates: %+v", updated.Candidates)
	}

	// Simulated restart restores persisted custom path.
	restarted := testLauncher(&running, &starts, nil).WithSelectionFile(selectionFile).WithRuntimeDir(runtimeDir)
	restarted.discover = func() []MihomoCandidate { return nil }
	restarted.startProcess = l.startProcess
	restored := restarted.Status(ctx, controller, "", configFile)
	if !restored.CanStart || restored.SelectedID != updated.SelectedID || restored.Executable != customExe {
		t.Fatalf("restarted launcher did not restore custom path: %+v", restored)
	}

	// Launching uses isolated runtimeDir (not exe directory).
	started := restarted.Start(ctx, controller, "", configFile, restored.SelectedID)
	if started.State != MihomoLaunchStarting || starts.Load() != 1 {
		t.Fatalf("Start failed: %+v starts=%d", started, starts.Load())
	}
	if startedExe != customExe || startedDir != runtimeDir || startedCfg != configFile || startedCtl != "127.0.0.1:9" {
		t.Fatalf("unexpected launch args: exe=%q dir=%q cfg=%q ctl=%q", startedExe, startedDir, startedCfg, startedCtl)
	}

	// If custom binary disappears from disk, launcher must NOT auto-fallback to discovered candidate.
	restarted.pendingUntil = time.Time{}
	restarted.childExit = nil
	restarted.lastState, restarted.lastMessage = "", ""
	otherExe := filepath.Join(base, "other", "mihomo.exe")
	if err := os.MkdirAll(filepath.Dir(otherExe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherExe, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	restarted.discover = func() []MihomoCandidate { return mihomoCandidates([]string{otherExe}) }
	if err := os.Remove(customExe); err != nil {
		t.Fatal(err)
	}
	afterDelete := restarted.Status(ctx, controller, "", configFile)
	if afterDelete.CanStart || afterDelete.SelectedID != updated.SelectedID || afterDelete.CustomPath != customExe {
		t.Fatalf("missing custom binary should block start without fallback: %+v", afterDelete)
	}
}

func TestMihomoProcessMatchingIgnoresDesktopClashVergeAndMatchesOwnInstance(t *testing.T) {
	runtimeDir := `D:\workspace\orca\ai-web-free\minnow\data\mihomo-runtime`
	configPath := `D:\workspace\orca\ai-web-free\minnow\data\mihomo.yaml`

	desktopClashVergeOnly := []mihomoProcessInfo{
		// Elevated Clash Verge Windows Service (CommandLine unreadable by standard user)
		{PID: 5588, Name: "verge-mihomo.exe", CommandLine: ""},
		// Desktop Clash Verge named-pipe mode
		{PID: 6120, Name: "verge-mihomo.exe", CommandLine: `"D:\programs\clash verge\verge-mihomo.exe" -d "C:\Users\alice\AppData\Roaming\io.github.clash-verge-rev.clash-verge-rev" --ext-ctl-pipe \\.\pipe\verge-mihomo`},
		// Separate standalone Mihomo instance using a different directory
		{PID: 37048, Name: "verge-mihomo.exe", CommandLine: `"D:\programs\clash verge\verge-mihomo.exe" -d C:\Users\alice\AppData\Local\ai-web-free\mihomo-standalone\68df7fc976f24963888586849adc2ffb`},
		// Unrelated executable referencing same directory
		{PID: 9999, Name: "notepad.exe", CommandLine: `notepad.exe -d "` + runtimeDir + `"`},
	}
	if matchesInstanceMihomoProcess(desktopClashVergeOnly, runtimeDir, configPath) {
		t.Fatal("desktop Clash Verge or unrelated Mihomo process must not be treated as this instance")
	}

	// Match by own runtimeDir (-d) with case/slash variations
	ownByDir := append(desktopClashVergeOnly, mihomoProcessInfo{
		PID:         42001,
		Name:        "verge-mihomo-alpha.exe",
		CommandLine: `"D:\programs\clash verge\verge-mihomo-alpha.exe" -d "d:/workspace/orca/ai-web-free/minnow/data/mihomo-runtime/" -f "D:\other\temp.yaml"`,
	})
	if !matchesInstanceMihomoProcess(ownByDir, runtimeDir, configPath) {
		t.Fatal("expected match for own Mihomo process via -d runtimeDir")
	}

	// Match by own configPath (-f=...)
	ownByCfg := append(desktopClashVergeOnly, mihomoProcessInfo{
		PID:         42002,
		Name:        "mihomo.exe",
		CommandLine: `"C:\tools\mihomo.exe" -d "C:\other" -f="D:\workspace\orca\ai-web-free\minnow\data\mihomo.yaml"`,
	})
	if !matchesInstanceMihomoProcess(ownByCfg, runtimeDir, configPath) {
		t.Fatal("expected match for own Mihomo process via -f configPath")
	}
}

func TestMihomoLauncherControllerPortBusyBlocksStartAndSelect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	controllerURL := "http://" + ln.Addr().String()
	process := false
	var starts atomic.Int32
	l := testLauncher(&process, &starts, nil).WithSelectionFile(filepath.Join(t.TempDir(), "selection"))
	l.controllerPortBusy = controllerPortListening

	st := l.Status(context.Background(), controllerURL, "", "config")
	if st.State != MihomoLaunchUnresponsive || st.CanStart || st.CanSelect {
		t.Fatalf("occupied controller port must block start and select: %+v", st)
	}
	if !strings.Contains(st.Message, "控制器端口") {
		t.Fatalf("expected controller port reason in message, got %q", st.Message)
	}

	_ = ln.Close()
	afterClose := l.Status(context.Background(), controllerURL, "", "config")
	if afterClose.State != MihomoLaunchNotRunning || !afterClose.CanStart || !afterClose.CanSelect {
		t.Fatalf("closed controller port should allow start and select: %+v", afterClose)
	}
}

func TestMihomoStartRevalidatesAndReportsEarlyExit(t *testing.T) {
	ctx := context.Background()
	const controller = "http://localhost:9"
	var starts atomic.Int32
	l := testLauncher(new(bool), &starts, nil).WithSelectionFile(filepath.Join(t.TempDir(), "selection"))
	discover := l.discover
	calls := 0
	l.discover = func() []MihomoCandidate {
		calls++
		if calls > 1 {
			return nil
		}
		return discover()
	}
	if st := l.Start(ctx, controller, "", "config", "first"); st.State != MihomoLaunchFailed || starts.Load() != 0 {
		t.Fatalf("disappearing candidate was launched: %+v", st)
	}
	l.discover = discover
	exit := make(chan error, 1)
	l.startProcess = func(_, _, _, _ string) (<-chan error, error) { return exit, nil }
	if st := l.Start(ctx, controller, "", "config", "first"); st.State != MihomoLaunchStarting || st.CanSelect {
		t.Fatalf("expected pending startup: %+v", st)
	}
	if err := l.Select(ctx, controller, "", "config", "first"); err == nil {
		t.Fatal("startup allowed selection")
	}
	exit <- errors.New("early exit: port 9090 in use")
	if st := l.Status(ctx, controller, "", "config"); st.State != MihomoLaunchFailed || !st.CanStart || !strings.Contains(st.Message, "port 9090 in use") {
		t.Fatalf("expected explicit exit detail and safe retry: %+v", st)
	}
}

func TestMihomoLauncherRemoteControllerIsStatusOnly(t *testing.T) {
	l := testLauncher(new(bool), new(atomic.Int32), nil)
	status := l.Status(context.Background(), "https://remote.example:9090", "", "config")
	if status.Supported || status.CanStart || status.Executable != "" || status.ConfigPath != "" {
		t.Fatalf("remote controller must not expose local launch details: %+v", status)
	}
}

func TestMihomoLauncherUnsupportedDoesNotStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires non-Windows host")
	}
	l := NewMihomoLauncher()
	st := l.Status(context.Background(), "http://127.0.0.1:9", "secret-must-not-appear", "")
	if st.State != MihomoLaunchUnsupported || st.Supported || st.CanStart {
		t.Fatalf("unexpected unsupported status: %+v", st)
	}
	started := l.Start(context.Background(), "http://127.0.0.1:9", "secret-must-not-appear", "", "first")
	if started.State != MihomoLaunchUnsupported || started.CanStart {
		t.Fatalf("start must remain disabled on unsupported host: %+v", started)
	}
}

func TestMihomoLauncherMissingDeploymentIsDisabled(t *testing.T) {
	l := testLauncher(new(bool), new(atomic.Int32), nil)
	l.discover = func() []MihomoCandidate { return nil }
	st := l.Status(context.Background(), "http://127.0.0.1:9", "", `C:\path\that\does\not\exist\mihomo.yaml`)
	if st.State != MihomoLaunchNotFound && st.State != MihomoLaunchNotRunning {
		t.Fatalf("missing deployment/config should disable start: %+v", st)
	}
	if st.CanStart {
		t.Fatalf("missing deployment/config unexpectedly startable: %+v", st)
	}
}

func TestWindowsRejectsPOSIXDriveRelativeConfigPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only POSIX path guard test")
	}
	if isUsableLocalMihomoConfigPath("/etc/mihomo/config.yaml") {
		t.Fatal("Windows must not treat drive-relative POSIX path /etc/mihomo/config.yaml as a usable local config")
	}
	st := CheckMihomoStatus(context.Background(), "http://127.0.0.1:9", "", "/etc/mihomo/config.yaml", nil)
	if st.ConfigExists {
		t.Fatalf("CheckMihomoStatus on Windows must not report POSIX /etc/mihomo/config.yaml as ready: %+v", st)
	}
}
