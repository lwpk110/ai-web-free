package provider

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
)

func setupTestProviderDB(t *testing.T) {
	t.Helper()
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	db.SetDB(testDB)
	t.Cleanup(func() {
		db.SetDB(nil)
	})
}

func TestDashScopeProvider_DBPersistenceAndLifecycle(t *testing.T) {
	setupTestProviderDB(t)

	p := NewDashScopeProvider(nil, "")
	res, err := p.ImportCredentials(ImportRequest{
		CredentialType: "api_key",
		RawText:        "dsk-persist-1#ws-alpha\ndsk-persist-2",
		Persist:        true,
	})
	if err != nil {
		t.Fatalf("ImportCredentials failed: %v", err)
	}
	if res.Added != 2 || !res.Persisted || res.TotalPool != 2 {
		t.Fatalf("unexpected import result: %+v", res)
	}

	// 非持久化导入不应写入数据库
	resNoPersist, err := p.ImportCredentials(ImportRequest{
		CredentialType: "api_key",
		RawText:        "dsk-temp-only",
		Persist:        false,
	})
	if err != nil {
		t.Fatalf("ImportCredentials (non-persist) failed: %v", err)
	}
	if resNoPersist.Persisted || resNoPersist.Added != 1 {
		t.Fatalf("unexpected non-persist result: %+v", resNoPersist)
	}

	// 禁用第 2 个 Key 并验证重启恢复（含 WorkspaceID 与禁用状态）
	if _, err := p.ExecuteAccountAction("dashscope-key-2", "disable"); err != nil {
		t.Fatalf("disable failed: %v", err)
	}

	restarted := NewDashScopeProvider(nil, "")
	if st := restarted.Stats(); st.Total != 2 || st.Active != 1 || st.Disabled != 1 {
		t.Fatalf("unexpected restarted stats: %+v", st)
	}
	snaps := restarted.ListAccounts("", "", "ws-alpha")
	if len(snaps) != 1 || snaps[0].Status != "active" {
		t.Fatalf("expected workspace_id restored for key 1, got %+v", snaps)
	}

	// 环境变量兜底去重 + SyncConfigKeys 保留数据库持久化 Key
	restarted.SyncConfigKeys([]string{"dsk-persist-1", "dsk-env-fallback"})
	if st := restarted.Stats(); st.Total != 3 || st.Active != 2 || st.Disabled != 1 {
		t.Fatalf("unexpected stats after env sync: %+v", st)
	}

	// 启用第 2 个 Key 并删除第 1 个 Key，验证重启后状态同步
	if _, err := restarted.ExecuteAccountAction("dashscope-key-2", "enable"); err != nil {
		t.Fatalf("enable failed: %v", err)
	}
	if _, err := restarted.ExecuteAccountAction("dashscope-key-1", "delete"); err != nil {
		t.Fatalf("delete failed: %v", err)
	}

	afterDelete := NewDashScopeProvider(nil, "")
	if st := afterDelete.Stats(); st.Total != 1 || st.Active != 1 {
		t.Fatalf("expected only 1 active key after delete & restart, got %+v", st)
	}
}

func TestSiliconFlowProvider_DBPersistenceAndLifecycle(t *testing.T) {
	setupTestProviderDB(t)

	p := NewSiliconFlowProvider(nil, "")
	res, err := p.ImportCredentials(ImportRequest{
		CredentialType: "api_key",
		RawText:        "sk-sf-persist-1\nsk-sf-persist-2",
		Persist:        true,
	})
	if err != nil {
		t.Fatalf("ImportCredentials failed: %v", err)
	}
	if res.Added != 2 || !res.Persisted || res.TotalPool != 2 {
		t.Fatalf("unexpected import result: %+v", res)
	}

	if _, err := p.ImportCredentials(ImportRequest{
		CredentialType: "api_key",
		RawText:        "sk-sf-temp",
		Persist:        false,
	}); err != nil {
		t.Fatalf("non-persist import failed: %v", err)
	}

	if _, err := p.ExecuteAccountAction("siliconflow-key-1", "disable"); err != nil {
		t.Fatalf("disable failed: %v", err)
	}

	restarted := NewSiliconFlowProvider(nil, "")
	if st := restarted.Stats(); st.Total != 2 || st.Active != 1 || st.Disabled != 1 {
		t.Fatalf("unexpected restarted stats: %+v", st)
	}

	// 环境变量兜底去重
	restarted.SyncConfigKeys([]string{"sk-sf-persist-2", "sk-sf-env-3"})
	if st := restarted.Stats(); st.Total != 3 || st.Active != 2 || st.Disabled != 1 {
		t.Fatalf("unexpected stats after env sync: %+v", st)
	}

	if _, err := restarted.ExecuteAccountAction("siliconflow-key-2", "delete"); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if _, err := restarted.ExecuteAccountAction("siliconflow-key-1", "enable"); err != nil {
		t.Fatalf("enable failed: %v", err)
	}

	afterRestart := NewSiliconFlowProvider(nil, "")
	if st := afterRestart.Stats(); st.Total != 1 || st.Active != 1 {
		t.Fatalf("expected 1 active key after enable+delete+restart, got %+v", st)
	}
}

func TestJimengProvider_DBPersistenceAndLifecycle(t *testing.T) {
	setupTestProviderDB(t)

	p := NewJimengProvider(nil)
	res, err := p.ImportCredentials(ImportRequest{
		CredentialType: "cookie",
		RawText:        "sessionid=jm-persist-1\njm-persist-2",
		Persist:        true,
	})
	if err != nil {
		t.Fatalf("ImportCredentials failed: %v", err)
	}
	if res.Added != 2 || !res.Persisted || res.TotalPool != 2 {
		t.Fatalf("unexpected import result: %+v", res)
	}

	if _, err := p.ImportCredentials(ImportRequest{
		CredentialType: "cookie",
		RawText:        "jm-temp-only",
		Persist:        false,
	}); err != nil {
		t.Fatalf("non-persist import failed: %v", err)
	}

	if _, err := p.ExecuteAccountAction("jimeng-acct-2", "disable"); err != nil {
		t.Fatalf("disable failed: %v", err)
	}

	restarted := NewJimengProvider([]string{"jm-persist-1", "jm-extra-env"})
	if st := restarted.Stats(); st.Total != 3 || st.Active != 2 || st.Disabled != 1 {
		t.Fatalf("unexpected restarted stats with deduped fallback: %+v", st)
	}

	if _, err := restarted.ExecuteAccountAction("jimeng-acct-1", "delete"); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if _, err := restarted.ExecuteAccountAction("jimeng-acct-1", "enable"); err != nil {
		t.Fatalf("enable failed: %v", err)
	}

	afterRestart := NewJimengProvider(nil)
	if st := afterRestart.Stats(); st.Total != 1 || st.Active != 1 {
		t.Fatalf("expected 1 active jimeng account after restart, got %+v", st)
	}
}

func TestLocalTTSProvider_DBPersistenceAndApplyConfig(t *testing.T) {
	setupTestProviderDB(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/audio/voices" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"voices":["alloy"]}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	p := NewLocalTTSProvider("", "", "")
	res, err := p.ImportCredentials(ImportRequest{
		CredentialType: "endpoint",
		RawText:        srv.URL + "|sk-local-secret|tts-1-hd",
		Persist:        true,
	})
	if err != nil {
		t.Fatalf("ImportCredentials failed: %v", err)
	}
	if res.Added != 1 || !res.Persisted {
		t.Fatalf("unexpected import result: %+v", res)
	}

	// 模拟重启并通过 Registry + ApplyConfig（空环境变量）加载
	reg := NewRegistry()
	RegisterDefaultProviders(reg, nil)
	ApplyConfig(reg, &config.Config{})

	rawLocal, ok := reg.Get("local_tts")
	if !ok {
		t.Fatalf("local_tts not registered")
	}
	restarted := rawLocal.(*LocalTTSProvider)
	if restarted.Endpoint() != srv.URL {
		t.Fatalf("expected DB-persisted endpoint %q preserved after empty ApplyConfig, got %q", srv.URL, restarted.Endpoint())
	}
	if restarted.defaultModel != "tts-1-hd" || restarted.apiKey != "sk-local-secret" {
		t.Fatalf("expected apiKey and model restored, got key=%q model=%q", restarted.apiKey, restarted.defaultModel)
	}

	// 环境变量覆盖与清空回退到数据库配置
	ApplyConfig(reg, &config.Config{
		LocalTTSBaseURL: "http://127.0.0.1:19999",
		LocalTTSAPIKey:  "env-key",
		LocalTTSModel:   "kokoro",
	})
	if restarted.Endpoint() != "http://127.0.0.1:19999" {
		t.Fatalf("expected env override endpoint, got %q", restarted.Endpoint())
	}
	ApplyConfig(reg, &config.Config{})
	if restarted.Endpoint() != srv.URL {
		t.Fatalf("expected fallback to DB endpoint %q when env cleared, got %q", srv.URL, restarted.Endpoint())
	}

	// 删除端点后重启不应再恢复
	if _, err := restarted.ExecuteAccountAction("local-tts-endpoint", "delete"); err != nil {
		t.Fatalf("delete local_tts failed: %v", err)
	}
	afterDelete := NewLocalTTSProvider("", "", "")
	if afterDelete.Endpoint() != "" {
		t.Fatalf("expected empty endpoint after delete & restart, got %q", afterDelete.Endpoint())
	}
}
