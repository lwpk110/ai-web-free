package proxy

import (
	"context"
	"runtime"
	"testing"
)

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
