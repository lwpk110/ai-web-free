package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDashScopeModelPermissionsListAndUpdate(t *testing.T) {
	var gotAuth, gotWorkspace, gotQuery string
	var gotBody struct {
		Models []DashScopeModelInferenceUpdate `json:"models"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models/permissions" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		gotWorkspace = r.Header.Get("X-DashScope-WorkSpace")
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			gotQuery = r.URL.RawQuery
			_, _ = w.Write([]byte(`{"code":null,"message":null,"success":true,"output":{"total":1,"page_no":1,"page_size":200,"permissions":[{"model":"qwen-plus","name":"Qwen-Plus","permissions":{"inference":true,"fine_tune":null,"deploy":null}}]},"request_id":"r1"}`))
		case http.MethodPost:
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			_, _ = w.Write([]byte(`{"code":null,"message":null,"success":true,"output":null,"request_id":"r2"}`))
		}
	}))
	defer srv.Close()

	p := NewDashScopeProvider([]string{"sk-perm-test#ws-123"}, srv.URL)

	page, err := p.ListModelPermissions(context.Background(), "dashscope-key-1", "authorized", "", 0, 0)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if gotAuth != "Bearer sk-perm-test" || gotWorkspace != "ws-123" {
		t.Fatalf("unexpected headers auth=%q ws=%q", gotAuth, gotWorkspace)
	}
	if !strings.Contains(gotQuery, "authorization_scope=AUTHORIZED") || !strings.Contains(gotQuery, "action=INFERENCE") {
		t.Fatalf("unexpected query %q", gotQuery)
	}
	if page.Total != 1 || len(page.Permissions) != 1 || page.Permissions[0].Model != "qwen-plus" || !page.Permissions[0].Inference {
		t.Fatalf("unexpected page %+v", page)
	}

	res, err := p.UpdateModelInferencePermissions(context.Background(), "dashscope-key-1", []DashScopeModelInferenceUpdate{
		{Model: " qwen-max ", Inference: true},
		{Model: "qwen-max", Inference: false},
		{Model: "wanx-v1", Inference: false},
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if res["updated"] != 2 || len(gotBody.Models) != 2 || gotBody.Models[0].Model != "qwen-max" || !gotBody.Models[0].Inference || gotBody.Models[1].Inference {
		t.Fatalf("unexpected update result=%v body=%+v", res, gotBody)
	}
}

func TestDashScopeModelPermissionsErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"AccessDenied","message":"no permission","success":false,"output":null}`))
	}))
	defer srv.Close()

	p := NewDashScopeProvider([]string{"sk-perm-test"}, srv.URL)
	if _, err := p.ListModelPermissions(context.Background(), "dashscope-key-1", "", "", 1, 20); err == nil || !strings.Contains(err.Error(), "AccessDenied") || !strings.Contains(err.Error(), "超级管理员") {
		t.Fatalf("expected access denied with hint, got %v", err)
	}
	if _, err := p.ListModelPermissions(context.Background(), "missing", "", "", 1, 20); err == nil {
		t.Fatal("expected unknown account error")
	}
	if _, err := p.UpdateModelInferencePermissions(context.Background(), "dashscope-key-1", nil); err == nil {
		t.Fatal("expected empty update error")
	}
	many := make([]DashScopeModelInferenceUpdate, 21)
	for i := range many {
		many[i] = DashScopeModelInferenceUpdate{Model: "m" + string(rune('a'+i)), Inference: true}
	}
	if _, err := p.UpdateModelInferencePermissions(context.Background(), "dashscope-key-1", many); err == nil {
		t.Fatal("expected batch limit error")
	}
}

func TestDashScopeModelPermissionsBusinessErrors(t *testing.T) {
	t.Run("http 200 success false business error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"code":"10110438","message":"Model is not authorized for this workspace: bad-model","success":false,"output":null,"request_id":"r-biz"}`))
		}))
		defer srv.Close()

		p := NewDashScopeProvider([]string{"sk-perm-test"}, srv.URL)
		_, err := p.UpdateModelInferencePermissions(context.Background(), "dashscope-key-1", []DashScopeModelInferenceUpdate{
			{Model: "bad-model", Inference: true},
		})
		if err == nil || !strings.Contains(err.Error(), "10110438") || !strings.Contains(err.Error(), "bad-model") {
			t.Fatalf("expected 10110438 business error, got %v", err)
		}
		if strings.Contains(err.Error(), "超级管理员") {
			t.Fatalf("model-not-authorized error should not claim admin hint, got %v", err)
		}
	})

	t.Run("http 200 success false permission denied", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"code":"AccessDenied","message":"no permission","success":false,"output":null}`))
		}))
		defer srv.Close()

		p := NewDashScopeProvider([]string{"sk-perm-test"}, srv.URL)
		if _, err := p.ListModelPermissions(context.Background(), "dashscope-key-1", "", "", 1, 20); err == nil || !strings.Contains(err.Error(), "AccessDenied") || !strings.Contains(err.Error(), "超级管理员") {
			t.Fatalf("expected access denied hint on HTTP 200 success=false, got %v", err)
		}
	})

	t.Run("http 401 invalid api key", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"InvalidApiKey","message":"Invalid API-key provided.","request_id":"r-401"}`))
		}))
		defer srv.Close()

		p := NewDashScopeProvider([]string{"sk-invalid"}, srv.URL)
		_, err := p.ListModelPermissions(context.Background(), "dashscope-key-1", "", "", 1, 20)
		if err == nil || !strings.Contains(err.Error(), "InvalidApiKey") || !strings.Contains(err.Error(), "API Key 无效") {
			t.Fatalf("expected invalid key hint, got %v", err)
		}
		if strings.Contains(err.Error(), "超级管理员") {
			t.Fatalf("InvalidApiKey should not show super admin hint, got %v", err)
		}
	})
}

func TestDashScopeModelPermissionsURL(t *testing.T) {
	p := NewDashScopeProvider(nil, "")
	if got := p.modelPermissionsURL(); got != "https://dashscope.aliyuncs.com/api/v1/models/permissions" {
		t.Fatalf("default url = %q", got)
	}
	custom := NewDashScopeProvider(nil, "https://dashscope-intl.aliyuncs.com/api/v1/")
	if got := custom.modelPermissionsURL(); got != "https://dashscope-intl.aliyuncs.com/api/v1/models/permissions" {
		t.Fatalf("custom url = %q", got)
	}
}
