package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRunStdioBridge_RoundTripAndAuth(t *testing.T) {
	reg := NewRegistry("test-mcp", "1.0.0")
	reg.RegisterTool(ToolDef{
		Name:        "ping_tool",
		Description: "test tool",
		Scope:       ScopeStudio,
		ReadOnly:    true,
		Handler: func(_ context.Context, _ CallContext, _ json.RawMessage) (interface{}, error) {
			return map[string]interface{}{"ok": true}, nil
		},
	})

	const expectedToken = "secret-admin-token"
	var seenNotifications int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Admin-Token") != expectedToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"admin_unauthorized"}}`))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var peek struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &peek)
		if peek.Method == "notifications/initialized" {
			seenNotifications++
		}
		resp := reg.HandleJSONRPC(r.Context(), CallContext{
			Caller: "external:mcp",
			Scope:  ScopeStudio,
			Mode:   ModeFull,
		}, raw)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	inputLines := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ping_tool","arguments":{}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	err := RunStdioBridge(context.Background(), strings.NewReader(inputLines), &out, StdioBridgeOptions{
		URL:     srv.URL + "/admin/api/v1/mcp?scope=studio&mode=full",
		Token:   expectedToken,
		Timeout: 10 * time.Second,
		Client:  srv.Client(),
	})
	if err != nil {
		t.Fatalf("RunStdioBridge failed: %v", err)
	}
	if seenNotifications != 1 {
		t.Fatalf("expected notification to be forwarded once, got %d", seenNotifications)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected exactly 3 response lines (notification must not emit stdout), got %d:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], `"protocolVersion"`) {
		t.Fatalf("expected initialize response on line 0, got %s", lines[0])
	}
	if !strings.Contains(lines[1], `"ping_tool"`) {
		t.Fatalf("expected ping_tool in tools/list line 1, got %s", lines[1])
	}
	if !strings.Contains(lines[2], `\"ok\": true`) && !strings.Contains(lines[2], `\"ok\":true`) {
		t.Fatalf("expected tool result on line 2, got %s", lines[2])
	}

	// Verify 401 from server maps cleanly to a JSON-RPC error line
	var errOut bytes.Buffer
	err = RunStdioBridge(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"tools/list"}`+"\n"), &errOut, StdioBridgeOptions{
		URL:     srv.URL,
		Token:   "wrong-token",
		Timeout: 5 * time.Second,
		Client:  srv.Client(),
	})
	if err != nil {
		t.Fatalf("RunStdioBridge error case failed: %v", err)
	}
	if !strings.Contains(errOut.String(), `"error"`) || !strings.Contains(errOut.String(), "HTTP 401") {
		t.Fatalf("expected JSON-RPC HTTP 401 error line, got %s", errOut.String())
	}
}
