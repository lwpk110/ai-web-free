package proxy

import (
	"context"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

func testLauncher(process *bool, starts *atomic.Int32, gate chan struct{}) *MihomoLauncher {
	l := NewMihomoLauncher()
	l.supported = func() bool { return true }
	l.discover = func(string) (string, string) {
		return filepath.Join(string(filepath.Separator), "trusted", "mihomo.exe"), filepath.Join(string(filepath.Separator), "trusted")
	}
	l.configUsable = func(string) bool { return true }
	l.processExists = func() (bool, error) { return *process, nil }
	l.controllerReady = func(context.Context, string, string) bool { return false }
	l.startProcess = func(_, _, _ string) error {
		starts.Add(1)
		if gate != nil {
			<-gate
		}
		*process = true
		return nil
	}
	return l
}

func TestMihomoLauncherDeduplicatesConcurrentStartAndBlocksLiveUnresponsiveProcess(t *testing.T) {
	process := false
	var starts atomic.Int32
	gate := make(chan struct{})
	l := testLauncher(&process, &starts, gate)
	controllerURL := "http://127.0.0.1:9090"
	const config = "trusted-config"
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); l.Start(context.Background(), controllerURL, "", config) }()
	for l.Status(context.Background(), controllerURL, "", config).State != MihomoLaunchStarting {
	}
	second := l.Start(context.Background(), controllerURL, "", config)
	if second.State != MihomoLaunchStarting {
		t.Fatalf("second start state = %s", second.State)
	}
	close(gate)
	wg.Wait()
	if starts.Load() != 1 {
		t.Fatalf("start calls = %d, want 1", starts.Load())
	}
	status := l.Status(context.Background(), controllerURL, "", config)
	if status.State != MihomoLaunchUnresponsive || status.CanStart {
		t.Fatalf("live unresponsive process should block start: %+v", status)
	}
	if got := l.Start(context.Background(), controllerURL, "", config); got.CanStart || starts.Load() != 1 {
		t.Fatalf("unexpected repeated launch: %+v starts=%d", got, starts.Load())
	}
	process = false
	l.startProcess = func(_, _, _ string) error { starts.Add(1); return nil }
	if got := l.Start(context.Background(), controllerURL, "", config); got.State != MihomoLaunchStarting || starts.Load() != 2 {
		t.Fatalf("retry after confirmed exit failed: %+v starts=%d", got, starts.Load())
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
	l := NewMihomoLauncher()
	st := l.Status(context.Background(), "http://127.0.0.1:9", "secret-must-not-appear", "")
	if runtime.GOOS != "windows" {
		if st.State != MihomoLaunchUnsupported || st.Supported || st.CanStart {
			t.Fatalf("unexpected unsupported status: %+v", st)
		}
		started := l.Start(context.Background(), "http://127.0.0.1:9", "secret-must-not-appear", "")
		if started.State != MihomoLaunchUnsupported || started.CanStart {
			t.Fatalf("start must remain disabled on unsupported host: %+v", started)
		}
	}
}

func TestMihomoLauncherMissingDeploymentIsDisabled(t *testing.T) {
	if runtime.GOOS != "windows" {
		return
	}
	l := NewMihomoLauncher()
	st := l.Status(context.Background(), "http://127.0.0.1:9", "", `C:\path\that\does\not\exist\mihomo.yaml`)
	if st.State != MihomoLaunchNotFound && st.State != MihomoLaunchNotRunning {
		t.Fatalf("missing deployment/config should disable start: %+v", st)
	}
	if st.CanStart {
		t.Fatalf("missing deployment/config unexpectedly startable: %+v", st)
	}
}
