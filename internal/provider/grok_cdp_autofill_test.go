package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ai-web-free/internal/accounts"

	fhttp "github.com/bogdanfinn/fhttp"
	fhttptest "github.com/bogdanfinn/fhttp/httptest"
	"github.com/bogdanfinn/websocket"
)

type recordedCDPCommand struct {
	ID        int64                  `json:"id"`
	Method    string                 `json:"method"`
	SessionID string                 `json:"sessionId,omitempty"`
	Params    map[string]interface{} `json:"params,omitempty"`
}

type mockCDPServer struct {
	server *fhttptest.Server

	mu            sync.Mutex
	commands      []recordedCDPCommand
	activeWSConns int
	closedWSConns int
	handler       func(cmd recordedCDPCommand) (interface{}, *cdpRawError)
	listHandler   func() []chromeDebugTarget
	rejectWS      bool
}

func newMockCDPServer(t *testing.T, handler func(cmd recordedCDPCommand) (interface{}, *cdpRawError), listHandler func() []chromeDebugTarget) *mockCDPServer {
	t.Helper()
	m := &mockCDPServer{
		handler:     handler,
		listHandler: listHandler,
	}
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *fhttp.Request) bool { return true },
	}
	m.server = fhttptest.NewServer(fhttp.HandlerFunc(func(w fhttp.ResponseWriter, r *fhttp.Request) {
		switch {
		case r.URL.Path == "/json/version":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"Browser":              "Chrome/Mock",
				"webSocketDebuggerUrl": m.wsURL("/devtools/browser/mock-browser"),
			})
			return
		case r.URL.Path == "/json/list":
			var tabs []chromeDebugTarget
			if m.listHandler != nil {
				tabs = m.listHandler()
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(tabs)
			return
		case strings.HasPrefix(r.URL.Path, "/devtools/"):
			m.mu.Lock()
			reject := m.rejectWS
			m.mu.Unlock()
			if reject {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			m.mu.Lock()
			m.activeWSConns++
			m.mu.Unlock()
			defer func() {
				_ = conn.Close()
				m.mu.Lock()
				m.activeWSConns--
				m.closedWSConns++
				m.mu.Unlock()
			}()

			for {
				_, raw, err := conn.ReadMessage()
				if err != nil {
					return
				}
				var cmd recordedCDPCommand
				if json.Unmarshal(raw, &cmd) != nil {
					continue
				}
				m.mu.Lock()
				m.commands = append(m.commands, cmd)
				h := m.handler
				m.mu.Unlock()

				resp := map[string]interface{}{"id": cmd.ID}
				if cmd.SessionID != "" {
					resp["sessionId"] = cmd.SessionID
				}
				if h != nil {
					result, cdpErr := h(cmd)
					if cdpErr != nil {
						resp["error"] = cdpErr
					} else if result != nil {
						resp["result"] = result
					} else {
						resp["result"] = map[string]interface{}{}
					}
				} else {
					resp["result"] = map[string]interface{}{}
				}
				if writeErr := conn.WriteJSON(resp); writeErr != nil {
					return
				}
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(func() {
		m.server.Close()
	})
	return m
}

func (m *mockCDPServer) wsURL(path string) string {
	base := strings.TrimPrefix(m.server.URL, "http://")
	return "ws://" + base + path
}

func (m *mockCDPServer) recordedCommands() []recordedCDPCommand {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]recordedCDPCommand, len(m.commands))
	copy(out, m.commands)
	return out
}

func (m *mockCDPServer) assertZeroForbiddenMethods(t *testing.T) {
	t.Helper()
	for _, cmd := range m.recordedCommands() {
		switch cmd.Method {
		case "Runtime.enable", "Console.enable", "Network.enable":
			t.Fatalf("forbidden CDP method %q was sent over WebSocket! full traffic=%+v", cmd.Method, m.recordedCommands())
		}
	}
}

func (m *mockCDPServer) wsConnCounts() (active, closed int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeWSConns, m.closedWSConns
}

func classifyMockEvalJS(expr string) (op string, arg string) {
	switch {
	case strings.Contains(expr, "cookieBannerVisible: Boolean"):
		return "inspect", ""
	case strings.Contains(expr, "const btn = findCookieBannerButton()"):
		return "dismiss_cookie", ""
	case strings.Contains(expr, `const kind = "email";`):
		return "fill_email", extractMockJSStringConst(expr, "const val = ")
	case strings.Contains(expr, `const kind = "password";`):
		return "fill_password", extractMockJSStringConst(expr, "const val = ")
	case strings.Contains(expr, `const kind = "otp";`):
		return "fill_otp", extractMockJSStringConst(expr, "const val = ")
	case strings.Contains(expr, `const step = "email";`):
		return "click_email", ""
	case strings.Contains(expr, `const step = "password";`):
		return "click_password", ""
	case strings.Contains(expr, `const step = "otp";`):
		return "click_otp", ""
	default:
		return "other", ""
	}
}

func extractMockJSStringConst(expr, prefix string) string {
	idx := strings.Index(expr, prefix)
	if idx < 0 {
		return ""
	}
	rest := expr[idx+len(prefix):]
	end := strings.Index(rest, ";")
	if end < 0 {
		return ""
	}
	var decoded string
	if json.Unmarshal([]byte(strings.TrimSpace(rest[:end])), &decoded) == nil {
		return decoded
	}
	return ""
}

func TestGrokRawCDPClientIsolatedWorldAndZeroForbiddenMethods(t *testing.T) {
	srv := newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		switch cmd.Method {
		case "Target.attachToTarget":
			if cmd.Params["flatten"] != true {
				return nil, &cdpRawError{Code: -32602, Message: "expected flatten=true"}
			}
			return map[string]interface{}{"sessionId": "sess-42"}, nil
		case "Page.getFrameTree":
			return map[string]interface{}{
				"frameTree": map[string]interface{}{
					"frame": map[string]interface{}{
						"id":  "frame-main-1",
						"url": grokSignInURL,
					},
				},
			}, nil
		case "Page.createIsolatedWorld":
			if cmd.Params["frameId"] != "frame-main-1" {
				return nil, &cdpRawError{Code: -32602, Message: "unexpected frameId"}
			}
			if cmd.Params["grantUniveralAccess"] != true {
				return nil, &cdpRawError{Code: -32602, Message: "expected grantUniveralAccess=true"}
			}
			return map[string]interface{}{"executionContextId": 77}, nil
		case "Runtime.evaluate":
			if int64(cmd.Params["contextId"].(float64)) != 77 {
				return nil, &cdpRawError{Code: -32000, Message: "wrong contextId"}
			}
			if cmd.Params["returnByValue"] != true {
				return nil, &cdpRawError{Code: -32602, Message: "expected returnByValue=true"}
			}
			return map[string]interface{}{
				"result": map[string]interface{}{
					"type":  "string",
					"value": "ok-from-isolated-world",
				},
			}, nil
		default:
			return map[string]interface{}{}, nil
		}
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := dialRawCDPClient(ctx, srv.wsURL("/devtools/page/tab-1"))
	if err != nil {
		t.Fatalf("dialRawCDPClient failed: %v", err)
	}
	defer func() { _ = client.Close() }()

	// Client-side guard must reject forbidden methods without transmitting them.
	for _, forbidden := range []string{"Runtime.enable", "Console.enable", "Network.enable"} {
		if callErr := client.Call(ctx, forbidden, map[string]interface{}{}, nil); callErr == nil {
			t.Fatalf("expected forbidden method %q to be blocked", forbidden)
		}
	}

	if err := client.AttachToTarget(ctx, "tab-1"); err != nil {
		t.Fatalf("AttachToTarget failed: %v", err)
	}
	frameID, err := client.GetMainFrameID(ctx)
	if err != nil || frameID != "frame-main-1" {
		t.Fatalf("GetMainFrameID = %q, %v", frameID, err)
	}
	contextID, err := client.CreateIsolatedWorld(ctx, frameID, grokIsolatedWorldName)
	if err != nil || contextID != 77 {
		t.Fatalf("CreateIsolatedWorld = %d, %v", contextID, err)
	}
	var out string
	if err := client.EvaluateInContext(ctx, contextID, "1+1", &out); err != nil {
		t.Fatalf("EvaluateInContext failed: %v", err)
	}
	if out != "ok-from-isolated-world" {
		t.Fatalf("EvaluateInContext out = %q, want ok-from-isolated-world", out)
	}

	cmds := srv.recordedCommands()
	if len(cmds) != 4 {
		t.Fatalf("expected 4 CDP commands, got %d: %+v", len(cmds), cmds)
	}
	wantMethods := []string{"Target.attachToTarget", "Page.getFrameTree", "Page.createIsolatedWorld", "Runtime.evaluate"}
	for i, want := range wantMethods {
		if cmds[i].Method != want {
			t.Fatalf("cmd[%d] method = %q, want %q", i, cmds[i].Method, want)
		}
		if i > 0 && cmds[i].SessionID != "sess-42" {
			t.Fatalf("cmd[%d] sessionId = %q, want sess-42", i, cmds[i].SessionID)
		}
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokCDPAutofillFullLoginFlowWithTurnstileAndTOTP(t *testing.T) {
	const (
		testEmail  = "alice@example.com"
		testPass   = "P@ssw0rd!2026"
		testSecret = "JBSWY3DPEHPK3PXP"
	)
	fixedNow := time.Unix(1700000010, 0)
	wantTOTP, _, err := accounts.GenerateTOTP(testSecret, fixedNow)
	if err != nil {
		t.Fatalf("GenerateTOTP failed: %v", err)
	}

	var (
		stateMu          sync.Mutex
		stage            = "email" // email -> password_turnstile -> password_solved -> otp -> done
		cookieDismissed  bool
		emailVal         string
		passwordVal      string
		otpVal           string
		emailSubmitted   int
		passSubmitted    int
		otpSubmitted     int
		turnstileInspect int
	)

	var srv *mockCDPServer
	srv = newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		switch cmd.Method {
		case "Page.getFrameTree":
			return map[string]interface{}{
				"frameTree": map[string]interface{}{
					"frame": map[string]interface{}{"id": "frame-1", "url": grokSignInURL},
				},
			}, nil
		case "Page.createIsolatedWorld":
			return map[string]interface{}{"executionContextId": 301}, nil
		case "Runtime.evaluate":
			if int64(cmd.Params["contextId"].(float64)) != 301 {
				return nil, &cdpRawError{Code: -32000, Message: "Cannot find context with specified id"}
			}
			expr, _ := cmd.Params["expression"].(string)
			op, arg := classifyMockEvalJS(expr)

			stateMu.Lock()
			defer stateMu.Unlock()

			switch op {
			case "inspect":
				var st grokCDPPageState
				st.ReadyState = "complete"
				st.URL = grokSignInURL
				st.CookieBannerVisible = !cookieDismissed
				switch stage {
				case "email":
					st.EmailVisible = true
					st.EmailValue = emailVal
				case "password_turnstile":
					st.PasswordVisible = true
					st.PasswordValue = passwordVal
					st.TurnstilePresent = true
					st.TurnstileToken = ""
					turnstileInspect++
					if turnstileInspect >= 2 && passwordVal != "" {
						// Simulate user completing Cloudflare Turnstile in the visible Chrome window.
						stage = "password_solved"
					}
				case "password_solved":
					st.PasswordVisible = true
					st.PasswordValue = passwordVal
					st.TurnstilePresent = true
					st.TurnstileToken = "cf-turnstile-user-solved-token"
				case "otp":
					st.OTPVisible = true
					st.OTPValue = otpVal
					st.OTPBoxCount = 6
				}
				return map[string]interface{}{"result": map[string]interface{}{"type": "object", "value": st}}, nil
			case "dismiss_cookie":
				cookieDismissed = true
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "fill_email":
				emailVal = arg
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "click_email":
				emailSubmitted++
				stage = "password_turnstile"
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "fill_password":
				passwordVal = arg
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "click_password":
				if stage == "password_turnstile" {
					t.Errorf("autofill clicked password submit while Turnstile was unresolved!")
				}
				passSubmitted++
				stage = "otp"
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "fill_otp":
				otpVal = arg
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "click_otp":
				otpSubmitted++
				stage = "done"
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			default:
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": false}}, nil
			}
		default:
			return map[string]interface{}{}, nil
		}
	}, func() []chromeDebugTarget {
		stateMu.Lock()
		curStage := stage
		stateMu.Unlock()
		if curStage == "done" {
			return []chromeDebugTarget{
				{ID: "tab-grok", Type: "page", URL: "https://grok.com/", WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-grok")},
			}
		}
		return []chromeDebugTarget{
			{ID: "tab-grok", Type: "page", URL: grokSignInURL, WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-grok")},
		}
	})

	card := GrokCardAccount{
		Email:      testEmail,
		Password:   testPass,
		TOTPSecret: testSecret,
	}
	ctrl := newGrokAutofillController(card, &grokAutofillOptions{
		NowFn:        func() time.Time { return fixedNow },
		RetryBackoff: 10 * time.Millisecond,
	})

	var phases []string
	var wsActiveAtExtract int
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cookie, err := waitGrokLoginViaHTTPTargets(ctx, grokNativePollConfig{
		httpBase:       srv.server.URL,
		pollInterval:   15 * time.Millisecond,
		settleDelay:    25 * time.Millisecond,
		startupGrace:   2 * time.Second,
		card:           card,
		autofillRunner: ctrl,
		extractCookie: func(_ context.Context, _ string, tabID string) (string, error) {
			if tabID != "tab-grok" {
				t.Errorf("unexpected tabID %q", tabID)
			}
			active, _ := srv.wsConnCounts()
			wsActiveAtExtract = active
			return "sso=grok-sso-ok; sso-rw=grok-rw-ok", nil
		},
		onPhase: func(phase string) {
			phases = append(phases, phase)
		},
	})
	if err != nil {
		t.Fatalf("waitGrokLoginViaHTTPTargets failed: %v", err)
	}
	if cookie != "sso=grok-sso-ok; sso-rw=grok-rw-ok" {
		t.Fatalf("unexpected cookie: %q", cookie)
	}

	stateMu.Lock()
	if !cookieDismissed {
		t.Errorf("expected cookie consent banner to be dismissed")
	}
	if emailVal != testEmail || emailSubmitted != 1 {
		t.Errorf("email step mismatch: val=%q submitted=%d", emailVal, emailSubmitted)
	}
	if passwordVal != testPass || passSubmitted != 1 {
		t.Errorf("password step mismatch: val=%q submitted=%d", passwordVal, passSubmitted)
	}
	if otpVal != wantTOTP || otpSubmitted != 1 {
		t.Errorf("otp step mismatch: val=%q want=%q submitted=%d", otpVal, wantTOTP, otpSubmitted)
	}
	stateMu.Unlock()

	if wsActiveAtExtract != 0 {
		t.Fatalf("expected autofill WS to be disconnected before cookie extraction, active=%d", wsActiveAtExtract)
	}

	wantPhases := []string{"enter_email", "enter_password", "waiting_challenge", "enter_totp", "wait_session_token"}
	gotJoined := strings.Join(phases, " -> ")
	for _, wp := range wantPhases {
		if !strings.Contains(gotJoined, wp) {
			t.Fatalf("missing phase %q in %q", wp, gotJoined)
		}
	}

	srv.assertZeroForbiddenMethods(t)
}

func TestGrokCDPAutofillDoesNotOverwriteManualEdits(t *testing.T) {
	var (
		mu             sync.Mutex
		emailVal       = ""
		passwordVal    = "already-typed-by-user"
		emailFillCount int
		passFillCount  int
		clickCount     int
	)

	srv := newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		switch cmd.Method {
		case "Page.getFrameTree":
			return map[string]interface{}{
				"frameTree": map[string]interface{}{
					"frame": map[string]interface{}{"id": "f-1", "url": grokSignInURL},
				},
			}, nil
		case "Page.createIsolatedWorld":
			return map[string]interface{}{"executionContextId": 55}, nil
		case "Runtime.evaluate":
			expr, _ := cmd.Params["expression"].(string)
			op, arg := classifyMockEvalJS(expr)
			mu.Lock()
			defer mu.Unlock()
			switch op {
			case "inspect":
				return map[string]interface{}{
					"result": map[string]interface{}{
						"type": "object",
						"value": grokCDPPageState{
							ReadyState:       "complete",
							URL:              grokSignInURL,
							EmailVisible:     true,
							EmailValue:       emailVal,
							PasswordVisible:  true,
							PasswordValue:    passwordVal,
							TurnstilePresent: true,
							TurnstileToken:   "",
						},
					},
				}, nil
			case "fill_email":
				emailFillCount++
				emailVal = arg
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "fill_password":
				passFillCount++
				passwordVal = arg
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "click_email", "click_password":
				clickCount++
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			default:
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": false}}, nil
			}
		default:
			return map[string]interface{}{}, nil
		}
	}, nil)

	ctrl := newGrokAutofillController(GrokCardAccount{
		Email:    "card@example.com",
		Password: "card-password",
	}, nil)
	defer ctrl.Close()

	target := chromeDebugTarget{
		ID:                   "tab-manual",
		Type:                 "page",
		URL:                  grokSignInURL,
		WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-manual"),
	}

	ctx := context.Background()
	if err := ctrl.Step(ctx, target, nil); err != nil {
		t.Fatalf("first Step failed: %v", err)
	}

	// User manually edits email and clears it on a subsequent tick; autofill must never overwrite.
	mu.Lock()
	emailVal = "user-edited@example.com"
	mu.Unlock()
	if err := ctrl.Step(ctx, target, nil); err != nil {
		t.Fatalf("second Step failed: %v", err)
	}

	mu.Lock()
	emailVal = ""
	mu.Unlock()
	if err := ctrl.Step(ctx, target, nil); err != nil {
		t.Fatalf("third Step failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if emailFillCount != 1 {
		t.Fatalf("expected email to be filled exactly once, got %d", emailFillCount)
	}
	if passFillCount != 0 {
		t.Fatalf("expected pre-filled password to never be overwritten, got %d fills", passFillCount)
	}
	if passwordVal != "already-typed-by-user" {
		t.Fatalf("password was unexpectedly mutated to %q", passwordVal)
	}
	if clickCount != 0 {
		t.Fatalf("expected zero clicks while Turnstile blocking / user edited, got %d", clickCount)
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokCDPAutofillRefreshesIsolatedWorldOnNavigation(t *testing.T) {
	var (
		mu             sync.Mutex
		activeCtxID    int64 = 101
		createWorldCnt int
		emailVal       string
		passwordVal    string
		navigated      bool
	)

	srv := newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		mu.Lock()
		defer mu.Unlock()

		switch cmd.Method {
		case "Page.getFrameTree":
			frameID := "frame-before"
			if navigated {
				frameID = "frame-after"
			}
			return map[string]interface{}{
				"frameTree": map[string]interface{}{
					"frame": map[string]interface{}{"id": frameID, "url": grokSignInURL},
				},
			}, nil
		case "Page.createIsolatedWorld":
			createWorldCnt++
			if navigated {
				activeCtxID = 202
			} else {
				activeCtxID = 101
			}
			return map[string]interface{}{"executionContextId": activeCtxID}, nil
		case "Runtime.evaluate":
			ctxID := int64(cmd.Params["contextId"].(float64))
			if ctxID != activeCtxID {
				return nil, &cdpRawError{Code: -32000, Message: "Cannot find context with specified id"}
			}
			expr, _ := cmd.Params["expression"].(string)
			op, arg := classifyMockEvalJS(expr)
			switch op {
			case "inspect":
				st := grokCDPPageState{ReadyState: "complete", URL: grokSignInURL}
				if !navigated {
					st.EmailVisible = true
					st.EmailValue = emailVal
				} else {
					st.PasswordVisible = true
					st.PasswordValue = passwordVal
				}
				return map[string]interface{}{"result": map[string]interface{}{"type": "object", "value": st}}, nil
			case "fill_email":
				emailVal = arg
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "click_email":
				// Full page navigation invalidates contextId 101.
				navigated = true
				activeCtxID = 202
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "fill_password":
				passwordVal = arg
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			case "click_password":
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			default:
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": false}}, nil
			}
		default:
			return map[string]interface{}{}, nil
		}
	}, nil)

	ctrl := newGrokAutofillController(GrokCardAccount{
		Email:    "nav@example.com",
		Password: "nav-password",
	}, nil)
	defer ctrl.Close()

	target := chromeDebugTarget{
		ID:                   "tab-nav",
		Type:                 "page",
		URL:                  grokSignInURL,
		WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-nav"),
	}

	ctx := context.Background()
	if err := ctrl.Step(ctx, target, nil); err != nil {
		t.Fatalf("step 1 (email) failed: %v", err)
	}
	if err := ctrl.Step(ctx, target, nil); err != nil {
		t.Fatalf("step 2 (post-navigation password) failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if createWorldCnt != 2 {
		t.Fatalf("expected 2 Page.createIsolatedWorld calls across navigation, got %d", createWorldCnt)
	}
	if emailVal != "nav@example.com" || passwordVal != "nav-password" {
		t.Fatalf("unexpected filled values: email=%q password=%q", emailVal, passwordVal)
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokCDPAutofillGracefulDegradationOnCDPError(t *testing.T) {
	var polls atomic.Int32
	var srv *mockCDPServer
	srv = newMockCDPServer(t, nil, func() []chromeDebugTarget {
		n := polls.Add(1)
		if n <= 2 {
			return []chromeDebugTarget{
				{
					ID:                   "tab-err",
					Type:                 "page",
					URL:                  grokSignInURL,
					WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-err"),
				},
			}
		}
		return []chromeDebugTarget{
			{
				ID:                   "tab-err",
				Type:                 "page",
				URL:                  "https://grok.com/",
				WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-err"),
			},
		}
	})
	// Force WebSocket upgrade failure to verify graceful fallback to HTTP polling.
	srv.mu.Lock()
	srv.rejectWS = true
	srv.mu.Unlock()

	card := GrokCardAccount{
		Email:    "fallback@example.com",
		Password: "fallback-password",
	}
	ctrl := newGrokAutofillController(card, &grokAutofillOptions{
		RetryBackoff: 5 * time.Millisecond,
	})

	var phases []string
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cookie, err := waitGrokLoginViaHTTPTargets(ctx, grokNativePollConfig{
		httpBase:       srv.server.URL,
		pollInterval:   15 * time.Millisecond,
		settleDelay:    5 * time.Millisecond,
		startupGrace:   2 * time.Second,
		card:           card,
		autofillRunner: ctrl,
		extractCookie: func(_ context.Context, _ string, tabID string) (string, error) {
			if tabID != "tab-err" {
				return "", errors.New("wrong tab")
			}
			return "sso=manual-ok; sso-rw=manual-rw", nil
		},
		onPhase: func(phase string) {
			phases = append(phases, phase)
		},
	})
	if err != nil {
		t.Fatalf("expected graceful fallback to succeed, got error: %v", err)
	}
	if cookie != "sso=manual-ok; sso-rw=manual-rw" {
		t.Fatalf("unexpected cookie: %q", cookie)
	}
	joined := strings.Join(phases, ",")
	if !strings.Contains(joined, "waiting_challenge") || !strings.Contains(joined, "wait_session_token") {
		t.Fatalf("expected waiting_challenge and wait_session_token phases, got %v", phases)
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokRawCDPClientRespectsContextTimeout(t *testing.T) {
	unblock := make(chan struct{})
	defer close(unblock)

	srv := newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
		<-unblock
		return map[string]interface{}{}, nil
	}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := dialRawCDPClient(ctx, srv.wsURL("/devtools/page/tab-timeout"))
	if err != nil {
		t.Fatalf("dialRawCDPClient failed: %v", err)
	}
	defer func() { _ = client.Close() }()

	callCtx, callCancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer callCancel()
	if _, err := client.GetMainFrameID(callCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	srv.assertZeroForbiddenMethods(t)
}

func TestGrokCDPAutofillSkipsAuthenticatedPageAndGuardsSubmitJS(t *testing.T) {
	t.Run("submit_js_guards_nav_links_and_forbidden_buttons", func(t *testing.T) {
		for _, step := range []string{"email", "password", "otp"} {
			js := buildGrokCDPClickSubmitJS(step)
			for _, wantFragment := range []string{
				`header, nav, footer, a[href], [role="navigation"]`,
				`aria-disabled`,
				`forgot`,
				`switch\s*account`,
				`if (!activeInput) return false;`,
			} {
				if !strings.Contains(js, wantFragment) {
					t.Fatalf("buildGrokCDPClickSubmitJS(%q) missing safety guard %q", step, wantFragment)
				}
			}
		}
	})

	t.Run("step_is_noop_when_page_already_authenticated", func(t *testing.T) {
		var fillOrClickCalls atomic.Int32
		srv := newMockCDPServer(t, func(cmd recordedCDPCommand) (interface{}, *cdpRawError) {
			switch cmd.Method {
			case "Page.getFrameTree":
				return map[string]interface{}{
					"frameTree": map[string]interface{}{
						"frame": map[string]interface{}{"id": "frame-acct", "url": "https://accounts.x.ai/account"},
					},
				}, nil
			case "Page.createIsolatedWorld":
				return map[string]interface{}{"executionContextId": 99}, nil
			case "Runtime.evaluate":
				expr, _ := cmd.Params["expression"].(string)
				op, _ := classifyMockEvalJS(expr)
				if op == "inspect" {
					return map[string]interface{}{
						"result": map[string]interface{}{
							"type": "object",
							"value": grokCDPPageState{
								ReadyState:   "complete",
								URL:          "https://accounts.x.ai/account",
								EmailVisible: true,
							},
						},
					}, nil
				}
				fillOrClickCalls.Add(1)
				return map[string]interface{}{"result": map[string]interface{}{"type": "boolean", "value": true}}, nil
			default:
				return map[string]interface{}{}, nil
			}
		}, nil)

		ctrl := newGrokAutofillController(GrokCardAccount{
			Email:    "alice@example.com",
			Password: "secret",
		}, nil)
		defer ctrl.Close()

		target := chromeDebugTarget{
			ID:                   "tab-acct",
			Type:                 "page",
			URL:                  "https://accounts.x.ai/sign-in?redirect=account&return_to=%2F",
			WebSocketDebuggerURL: srv.wsURL("/devtools/page/tab-acct"),
		}
		if err := ctrl.Step(context.Background(), target, nil); err != nil {
			t.Fatalf("Step returned unexpected error: %v", err)
		}
		if fillOrClickCalls.Load() != 0 {
			t.Fatalf("expected zero fill/click calls on authenticated page, got %d", fillOrClickCalls.Load())
		}
		srv.assertZeroForbiddenMethods(t)
	})
}
