package proxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
	l.processExists = func() (bool, error) { return *process, nil }
	l.controllerReady = func(context.Context, string, string) bool { return false }
	l.startProcess = func(_, _, _ string) (<-chan error, error) {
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
	l.startProcess = func(exe, dir, cfg string) (<-chan error, error) {
		close(entered)
		return spawn(exe, dir, cfg)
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
	l.startProcess = func(_, _, _ string) (<-chan error, error) { starts.Add(1); return nil, nil }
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
	restarted.processExists = func() (bool, error) { return false, errors.New("cannot inspect") }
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
	wrongName := filepath.Join(base, "other.exe")
	for _, path := range []string{exe, wrongName} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	got := mihomoCandidates([]string{exe, "mihomo.exe", exe, filepath.Join(base, "missing", "mihomo.exe"), wrongName})
	if len(got) != 1 || got[0].Path != exe || got[0].ID == "" {
		t.Fatalf("unexpected candidates: %+v", got)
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
	l.startProcess = func(_, _, _ string) (<-chan error, error) { return exit, nil }
	if st := l.Start(ctx, controller, "", "config", "first"); st.State != MihomoLaunchStarting || st.CanSelect {
		t.Fatalf("expected pending startup: %+v", st)
	}
	if err := l.Select(ctx, controller, "", "config", "first"); err == nil {
		t.Fatal("startup allowed selection")
	}
	exit <- errors.New("early exit")
	if st := l.Status(ctx, controller, "", "config"); st.State != MihomoLaunchFailed || !st.CanStart {
		t.Fatalf("expected explicit exit and safe retry: %+v", st)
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
