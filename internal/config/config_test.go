package config

import (
	"os"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	// 清除所有相关环境变量
	for _, key := range []string{"SERVER_HOST", "SERVER_PORT", "PORT", "STREAM_MODE", "MAX_CONTINUE_COUNT", "PROMPT_SYNC_INTERVAL_HOURS", "PROMPT_PLAZA_FILE", "DATABASE_URL", "STORAGE_DIR"} {
		os.Unsetenv(key)
	}

	cfg := Load()

	if cfg.ServerHost != "0.0.0.0" {
		t.Errorf("ServerHost = %q, want %q", cfg.ServerHost, "0.0.0.0")
	}
	if cfg.ServerPort != "18080" {
		t.Errorf("ServerPort = %q, want %q", cfg.ServerPort, "18080")
	}
	if !cfg.StreamMode {
		t.Error("StreamMode = false, want true")
	}
	if cfg.MaxContinueCount != 3 {
		t.Errorf("MaxContinueCount = %d, want 3", cfg.MaxContinueCount)
	}
	if cfg.PromptSyncIntervalHours != 6 {
		t.Errorf("PromptSyncIntervalHours = %d, want 6", cfg.PromptSyncIntervalHours)
	}
	if cfg.PromptPlazaFile != "" {
		t.Errorf("PromptPlazaFile = %q, want empty", cfg.PromptPlazaFile)
	}
	if cfg.DatabaseURL != "data/ai-web-free.db" {
		t.Errorf("DatabaseURL = %q, want data/ai-web-free.db", cfg.DatabaseURL)
	}
	if cfg.StorageDir != "data/storage" {
		t.Errorf("StorageDir = %q, want data/storage", cfg.StorageDir)
	}
}

func TestLoadWithEnv(t *testing.T) {
	os.Setenv("SERVER_HOST", "127.0.0.1")
	os.Setenv("SERVER_PORT", "9090")
	os.Setenv("STREAM_MODE", "false")
	os.Setenv("PROMPT_SYNC_INTERVAL_HOURS", "12")
	os.Setenv("PROMPT_PLAZA_FILE", "/tmp/prompts.json")
	defer func() {
		os.Unsetenv("SERVER_HOST")
		os.Unsetenv("SERVER_PORT")
		os.Unsetenv("STREAM_MODE")
		os.Unsetenv("PROMPT_SYNC_INTERVAL_HOURS")
		os.Unsetenv("PROMPT_PLAZA_FILE")
	}()

	cfg := Load()

	if cfg.ServerHost != "127.0.0.1" {
		t.Errorf("ServerHost = %q, want %q", cfg.ServerHost, "127.0.0.1")
	}
	if cfg.ServerPort != "9090" {
		t.Errorf("ServerPort = %q, want %q", cfg.ServerPort, "9090")
	}
	if cfg.StreamMode {
		t.Error("StreamMode = true, want false")
	}
	if cfg.PromptSyncIntervalHours != 12 {
		t.Errorf("PromptSyncIntervalHours = %d, want 12", cfg.PromptSyncIntervalHours)
	}
	if cfg.PromptPlazaFile != "/tmp/prompts.json" {
		t.Errorf("PromptPlazaFile = %q, want %q", cfg.PromptPlazaFile, "/tmp/prompts.json")
	}
}

func TestGetBoolEnvInvalid(t *testing.T) {
	os.Setenv("TEST_BOOL", "notabool")
	defer os.Unsetenv("TEST_BOOL")

	result := getBoolEnv("TEST_BOOL", true)
	if !result {
		t.Error("getBoolEnv with invalid value should return default (true)")
	}
}

func TestCatalogHotReloadMetadataConsistency(t *testing.T) {
	items := Catalog()
	if len(items) == 0 {
		t.Fatal("expected non-empty catalog")
	}

	byKey := make(map[string]SettingSpec, len(items))
	for _, spec := range items {
		byKey[spec.Key] = spec
		if spec.ReadOnlyBootstrap {
			if !spec.RequiresRestart {
				t.Errorf("%s is ReadOnlyBootstrap=true, expected RequiresRestart=true", spec.Key)
			}
			if spec.HotReloadable {
				t.Errorf("%s is ReadOnlyBootstrap=true, expected HotReloadable=false", spec.Key)
			}
		} else if spec.RequiresRestart {
			if spec.HotReloadable {
				t.Errorf("%s is RequiresRestart=true, expected HotReloadable=false", spec.Key)
			}
		} else if !spec.HotReloadable {
			t.Errorf("%s expected HotReloadable=true when not ReadOnlyBootstrap/RequiresRestart", spec.Key)
		}
	}

	if storageSpec, ok := byKey["STORAGE_DIR"]; !ok || !storageSpec.RequiresRestart || storageSpec.HotReloadable || storageSpec.ReadOnlyBootstrap {
		t.Fatalf("expected STORAGE_DIR to be editable but RequiresRestart=true, got %+v", storageSpec)
	}
	for _, hotKey := range []string{
		"KAMI_AUTO_RENEW",
		"KAMI_HEADLESS",
		"FREE_ACCOUNTS",
		"FREE_ACCOUNTS_NUM",
		"PROMPT_SYNC_INTERVAL_HOURS",
		"CLASH_SYNC_INTERVAL_HOURS",
		"DEBUG_SENTINEL",
		"AUDIT_LOG_FILE",
		"QINIU_ACCESS_KEY",
	} {
		spec, ok := byKey[hotKey]
		if !ok || !spec.HotReloadable || spec.RequiresRestart {
			t.Fatalf("expected %s to be HotReloadable=true, got %+v", hotKey, spec)
		}
	}
}
