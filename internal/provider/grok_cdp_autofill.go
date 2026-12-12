package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ai-web-free/internal/accounts"

	"github.com/bogdanfinn/websocket"
)

const (
	grokIsolatedWorldName      = "grok_autofill"
	grokAutofillDefaultTimeout = 4 * time.Second
	grokAutofillRetryBackoff   = 2 * time.Second
	grokCDPWriteTimeout        = 5 * time.Second
	grokCDPHandshakeTimeout    = 5 * time.Second
	grokEmailInputSelector     = `input[name="email"], input#email, input[type="email"], input[autocomplete="email"], input[autocomplete="username"]`
	grokPasswordInputSelector  = `input[name="password"], input[type="password"], input[autocomplete="current-password"]`
	grokOTPInputSelector       = `input[autocomplete="one-time-code"], input[name="code"], input[name="otp"], input[inputmode="numeric"], input[data-input-otp="true"], input[placeholder*="code" i], input[placeholder*="验证码" i]`
)

// forbiddenStealthCDPMethods enforces the strict anti-detection invariant:
// accounts.x.ai Cloudflare Turnstile detects Runtime.enable / Console.enable / Network.enable.
var forbiddenStealthCDPMethods = map[string]struct{}{
	"Runtime.enable": {},
	"Console.enable": {},
	"Network.enable": {},
}

type cdpRawRequest struct {
	ID        int64       `json:"id"`
	Method    string      `json:"method"`
	Params    interface{} `json:"params,omitempty"`
	SessionID string      `json:"sessionId,omitempty"`
}

type cdpRawError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type cdpRawResponse struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpRawError    `json:"error,omitempty"`
}

type cdpProtocolError struct {
	Code    int
	Message string
}

func (e *cdpProtocolError) Error() string {
	return fmt.Sprintf("cdp error (%d): %s", e.Code, e.Message)
}

func isCDPContextInvalidatedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "cannot find context with specified id") ||
		strings.Contains(msg, "execution context was destroyed") ||
		strings.Contains(msg, "cannot find default execution context") ||
		strings.Contains(msg, "no frame for given id") ||
		strings.Contains(msg, "frame with the given id was not found") ||
		strings.Contains(msg, "inspected target navigated or closed")
}

// rawCDPClient is a minimal, pure-Go CDP JSON-RPC client over WebSocket.
// Unlike high-level chromedp, it NEVER sends Runtime.enable, Console.enable, or Network.enable.
type rawCDPClient struct {
	conn *websocket.Conn

	writeMu sync.Mutex
	nextID  atomic.Int64

	sessionMu sync.RWMutex
	sessionID string

	pendingMu sync.Mutex
	pending   map[int64]chan cdpRawResponse

	closedCh   chan struct{}
	closeOnce  sync.Once
	closeErrMu sync.Mutex
	closeErr   error
}

func dialRawCDPClient(ctx context.Context, wsURL string) (*rawCDPClient, error) {
	trimmed := strings.TrimSpace(wsURL)
	if trimmed == "" {
		return nil, errors.New("empty CDP websocket URL")
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: grokCDPHandshakeTimeout,
	}
	conn, _, err := dialer.DialContext(ctx, trimmed, nil)
	if err != nil {
		return nil, fmt.Errorf("dial raw CDP websocket: %w", err)
	}
	client := &rawCDPClient{
		conn:     conn,
		pending:  make(map[int64]chan cdpRawResponse),
		closedCh: make(chan struct{}),
	}
	go client.readLoop()
	return client, nil
}

func (c *rawCDPClient) readLoop() {
	for {
		_, payload, err := c.conn.ReadMessage()
		if err != nil {
			c.shutdown(err)
			return
		}
		var msg cdpRawResponse
		if json.Unmarshal(payload, &msg) != nil || msg.ID == 0 {
			continue
		}
		c.pendingMu.Lock()
		ch, ok := c.pending[msg.ID]
		if ok {
			delete(c.pending, msg.ID)
		}
		c.pendingMu.Unlock()
		if ok {
			ch <- msg
		}
	}
}

func (c *rawCDPClient) shutdown(err error) {
	c.closeOnce.Do(func() {
		c.closeErrMu.Lock()
		if err != nil {
			c.closeErr = err
		} else {
			c.closeErr = errors.New("raw CDP connection closed")
		}
		c.closeErrMu.Unlock()

		close(c.closedCh)
		_ = c.conn.Close()

		c.pendingMu.Lock()
		for id, ch := range c.pending {
			delete(c.pending, id)
			close(ch)
		}
		c.pendingMu.Unlock()
	})
}

func (c *rawCDPClient) Close() error {
	if c == nil {
		return nil
	}
	c.writeMu.Lock()
	_ = c.conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		time.Now().Add(300*time.Millisecond),
	)
	c.writeMu.Unlock()
	c.shutdown(nil)
	return nil
}

func (c *rawCDPClient) isClosed() bool {
	if c == nil {
		return true
	}
	select {
	case <-c.closedCh:
		return true
	default:
		return false
	}
}

func (c *rawCDPClient) getCloseErr() error {
	c.closeErrMu.Lock()
	defer c.closeErrMu.Unlock()
	if c.closeErr != nil {
		return c.closeErr
	}
	return errors.New("raw CDP connection closed")
}

func (c *rawCDPClient) setSessionID(sessionID string) {
	c.sessionMu.Lock()
	c.sessionID = strings.TrimSpace(sessionID)
	c.sessionMu.Unlock()
}

func (c *rawCDPClient) getSessionID() string {
	c.sessionMu.RLock()
	defer c.sessionMu.RUnlock()
	return c.sessionID
}

// Call sends a single CDP JSON-RPC command and waits for the correlated response.
func (c *rawCDPClient) Call(ctx context.Context, method string, params interface{}, out interface{}) error {
	if c == nil {
		return errors.New("raw CDP client is nil")
	}
	if _, forbidden := forbiddenStealthCDPMethods[method]; forbidden {
		return fmt.Errorf("forbidden stealth CDP method blocked: %s", method)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.isClosed() {
		return c.getCloseErr()
	}

	id := c.nextID.Add(1)
	respCh := make(chan cdpRawResponse, 1)

	c.pendingMu.Lock()
	if c.isClosed() {
		c.pendingMu.Unlock()
		return c.getCloseErr()
	}
	c.pending[id] = respCh
	c.pendingMu.Unlock()

	req := cdpRawRequest{
		ID:        id,
		Method:    method,
		Params:    params,
		SessionID: c.getSessionID(),
	}

	writeDeadline := time.Now().Add(grokCDPWriteTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(writeDeadline) {
		writeDeadline = dl
	}

	c.writeMu.Lock()
	_ = c.conn.SetWriteDeadline(writeDeadline)
	writeErr := c.conn.WriteJSON(req)
	c.writeMu.Unlock()
	if writeErr != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		c.shutdown(writeErr)
		return fmt.Errorf("write CDP %s: %w", method, writeErr)
	}

	select {
	case resp, ok := <-respCh:
		if !ok {
			return c.getCloseErr()
		}
		if resp.Error != nil {
			return &cdpProtocolError{Code: resp.Error.Code, Message: resp.Error.Message}
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("decode CDP %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return ctx.Err()
	case <-c.closedCh:
		return c.getCloseErr()
	}
}

// rawCDPCookie models one cookie entry returned by CDP Storage.getCookies.
type rawCDPCookie struct {
	Name    string  `json:"name"`
	Value   string  `json:"value"`
	Domain  string  `json:"domain"`
	Expires float64 `json:"expires"`
}

// GetStorageCookies calls browser-level Storage.getCookies without Runtime.enable, Console.enable, or Network.enable.
func (c *rawCDPClient) GetStorageCookies(ctx context.Context) ([]rawCDPCookie, error) {
	var res struct {
		Cookies []rawCDPCookie `json:"cookies"`
	}
	if err := c.Call(ctx, "Storage.getCookies", map[string]interface{}{}, &res); err != nil {
		return nil, err
	}
	return res.Cookies, nil
}

// CloseBrowser sends browser-level Browser.close to gracefully persist the browser profile and exit Chrome.
func (c *rawCDPClient) CloseBrowser(ctx context.Context) error {
	c.setSessionID("")
	return c.Call(ctx, "Browser.close", map[string]interface{}{}, nil)
}

// AttachToTarget optionally attaches to a target over a browser-level CDP WebSocket using flattened sessions.
func (c *rawCDPClient) AttachToTarget(ctx context.Context, targetID string) error {
	var res struct {
		SessionID string `json:"sessionId"`
	}
	err := c.Call(ctx, "Target.attachToTarget", map[string]interface{}{
		"targetId": strings.TrimSpace(targetID),
		"flatten":  true,
	}, &res)
	if err != nil {
		return err
	}
	if strings.TrimSpace(res.SessionID) == "" {
		return errors.New("Target.attachToTarget returned empty sessionId")
	}
	c.setSessionID(res.SessionID)
	return nil
}

// GetMainFrameID queries Page.getFrameTree and returns the top-level frame ID.
func (c *rawCDPClient) GetMainFrameID(ctx context.Context) (string, error) {
	var res struct {
		FrameTree struct {
			Frame struct {
				ID  string `json:"id"`
				URL string `json:"url"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := c.Call(ctx, "Page.getFrameTree", map[string]interface{}{}, &res); err != nil {
		return "", err
	}
	frameID := strings.TrimSpace(res.FrameTree.Frame.ID)
	if frameID == "" {
		return "", errors.New("Page.getFrameTree returned empty frameId")
	}
	return frameID, nil
}

// CreateIsolatedWorld creates an isolated JS execution world for the given frame without calling Runtime.enable.
func (c *rawCDPClient) CreateIsolatedWorld(ctx context.Context, frameID, worldName string) (int64, error) {
	var res struct {
		ExecutionContextID int64 `json:"executionContextId"`
	}
	// Note: Chromium's CDP specification intentionally spells this parameter "grantUniveralAccess".
	params := map[string]interface{}{
		"frameId":             strings.TrimSpace(frameID),
		"worldName":           worldName,
		"grantUniveralAccess": true,
	}
	if err := c.Call(ctx, "Page.createIsolatedWorld", params, &res); err != nil {
		return 0, err
	}
	if res.ExecutionContextID <= 0 {
		return 0, errors.New("Page.createIsolatedWorld returned invalid executionContextId")
	}
	return res.ExecutionContextID, nil
}

// EvaluateInContext runs Runtime.evaluate inside an explicit isolated executionContextId with returnByValue: true.
func (c *rawCDPClient) EvaluateInContext(ctx context.Context, contextID int64, expression string, out interface{}) error {
	if contextID <= 0 {
		return errors.New("invalid isolated world contextId")
	}
	var res struct {
		Result struct {
			Type        string          `json:"type"`
			Value       json.RawMessage `json:"value"`
			Description string          `json:"description,omitempty"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception,omitempty"`
		} `json:"exceptionDetails,omitempty"`
	}
	params := map[string]interface{}{
		"expression":    expression,
		"contextId":     contextID,
		"returnByValue": true,
		"silent":        true,
		"userGesture":   true,
	}
	if err := c.Call(ctx, "Runtime.evaluate", params, &res); err != nil {
		return err
	}
	if res.ExceptionDetails != nil {
		detail := strings.TrimSpace(res.ExceptionDetails.Text)
		if res.ExceptionDetails.Exception != nil && strings.TrimSpace(res.ExceptionDetails.Exception.Description) != "" {
			detail = strings.TrimSpace(res.ExceptionDetails.Exception.Description)
		}
		if detail == "" {
			detail = "unknown JS exception"
		}
		return fmt.Errorf("Runtime.evaluate exception: %s", detail)
	}
	if out != nil && len(res.Result.Value) > 0 {
		if err := json.Unmarshal(res.Result.Value, out); err != nil {
			return fmt.Errorf("unmarshal Runtime.evaluate value: %w", err)
		}
	}
	return nil
}

// grokAutofillRunner abstracts the per-poll autofill controller for easy testing and clean integration.
type grokAutofillRunner interface {
	Step(ctx context.Context, target chromeDebugTarget, reportPhase func(string)) error
	Disconnect()
	Close()
}

type grokCDPPageState struct {
	ReadyState          string `json:"readyState"`
	URL                 string `json:"url"`
	EmailVisible        bool   `json:"emailVisible"`
	EmailValue          string `json:"emailValue"`
	PasswordVisible     bool   `json:"passwordVisible"`
	PasswordValue       string `json:"passwordValue"`
	OTPVisible          bool   `json:"otpVisible"`
	OTPValue            string `json:"otpValue"`
	OTPBoxCount         int    `json:"otpBoxCount"`
	TurnstilePresent    bool   `json:"turnstilePresent"`
	TurnstileToken      string `json:"turnstileToken"`
	TurnstileError      bool   `json:"turnstileError"`
	CookieBannerVisible bool   `json:"cookieBannerVisible"`
}

type grokAutofillOptions struct {
	DialFn       func(ctx context.Context, wsURL string) (*rawCDPClient, error)
	NowFn        func() time.Time
	CallTimeout  time.Duration
	RetryBackoff time.Duration
}

// grokAutofillController manages stealth isolated-world form autofill while the user is on accounts.x.ai.
// It never touches Cloudflare Turnstile widgets and degrades gracefully on any transient CDP failure.
type grokAutofillController struct {
	card         GrokCardAccount
	dialFn       func(ctx context.Context, wsURL string) (*rawCDPClient, error)
	nowFn        func() time.Time
	callTimeout  time.Duration
	retryBackoff time.Duration

	targetID  string
	wsURL     string
	client    *rawCDPClient
	frameID   string
	contextID int64

	cookieBannerDismissed bool
	emailFilled           bool
	emailSubmitted        bool
	lastFilledEmail       string
	passwordFilled        bool
	passwordSubmitted     bool
	lastFilledPassword    string
	otpFilled             bool
	otpSubmitted          bool
	lastFilledOTP         string

	nextAttemptAt time.Time
	lastLoggedErr string
}

func hasGrokAutofillCredentials(card GrokCardAccount) bool {
	return strings.TrimSpace(card.Email) != "" ||
		strings.TrimSpace(card.Password) != "" ||
		strings.TrimSpace(card.TOTPSecret) != ""
}

func newGrokAutofillController(card GrokCardAccount, opts *grokAutofillOptions) *grokAutofillController {
	ctrl := &grokAutofillController{
		card:         card,
		dialFn:       dialRawCDPClient,
		nowFn:        time.Now,
		callTimeout:  grokAutofillDefaultTimeout,
		retryBackoff: grokAutofillRetryBackoff,
	}
	if opts != nil {
		if opts.DialFn != nil {
			ctrl.dialFn = opts.DialFn
		}
		if opts.NowFn != nil {
			ctrl.nowFn = opts.NowFn
		}
		if opts.CallTimeout > 0 {
			ctrl.callTimeout = opts.CallTimeout
		}
		if opts.RetryBackoff >= 0 {
			ctrl.retryBackoff = opts.RetryBackoff
		}
	}
	return ctrl
}

func (c *grokAutofillController) resetDocumentState() {
	c.cookieBannerDismissed = false
	c.emailFilled = false
	c.emailSubmitted = false
	c.lastFilledEmail = ""
	c.passwordFilled = false
	c.passwordSubmitted = false
	c.lastFilledPassword = ""
	c.otpFilled = false
	c.otpSubmitted = false
	c.lastFilledOTP = ""
}

func (c *grokAutofillController) Disconnect() {
	if c == nil {
		return
	}
	if c.client != nil {
		_ = c.client.Close()
		c.client = nil
	}
	c.targetID = ""
	c.wsURL = ""
	c.frameID = ""
	c.contextID = 0
}

func (c *grokAutofillController) Close() {
	if c == nil {
		return
	}
	c.Disconnect()
}

func (c *grokAutofillController) ensureConnected(ctx context.Context, target chromeDebugTarget) error {
	wsURL := strings.TrimSpace(target.WebSocketDebuggerURL)
	if wsURL == "" {
		return errors.New("sign-in target has no webSocketDebuggerUrl")
	}

	if c.client != nil && !c.client.isClosed() && c.wsURL == wsURL && c.targetID == target.ID {
		return nil
	}

	if c.client != nil {
		c.Disconnect()
		c.resetDocumentState()
	}

	callCtx, cancel := context.WithTimeout(ctx, c.callTimeout)
	defer cancel()

	client, err := c.dialFn(callCtx, wsURL)
	if err != nil {
		return err
	}
	c.client = client
	c.wsURL = wsURL
	c.targetID = target.ID
	c.frameID = ""
	c.contextID = 0
	return nil
}

func (c *grokAutofillController) ensureIsolatedWorld(ctx context.Context) (int64, bool, error) {
	if c.contextID > 0 {
		return c.contextID, false, nil
	}
	frameID, err := c.client.GetMainFrameID(ctx)
	if err != nil {
		return 0, false, err
	}
	contextID, err := c.client.CreateIsolatedWorld(ctx, frameID, grokIsolatedWorldName)
	if err != nil {
		return 0, false, err
	}
	c.frameID = frameID
	c.contextID = contextID
	return contextID, true, nil
}

func (c *grokAutofillController) evalInIsolatedWorld(ctx context.Context, expression string, out interface{}) (bool, error) {
	contextID, _, err := c.ensureIsolatedWorld(ctx)
	if err != nil {
		return false, err
	}
	err = c.client.EvaluateInContext(ctx, contextID, expression, out)
	if err == nil {
		return false, nil
	}
	if !isCDPContextInvalidatedError(err) {
		return false, err
	}

	// Execution context was invalidated by navigation or reload; create a fresh isolated world and retry once.
	c.frameID = ""
	c.contextID = 0
	c.resetDocumentState()

	newContextID, _, recreateErr := c.ensureIsolatedWorld(ctx)
	if recreateErr != nil {
		return true, recreateErr
	}
	retryErr := c.client.EvaluateInContext(ctx, newContextID, expression, out)
	return true, retryErr
}

// Step performs one non-blocking autofill pass on an active accounts.x.ai tab.
func (c *grokAutofillController) Step(ctx context.Context, target chromeDebugTarget, reportPhase func(string)) error {
	if c == nil || !hasGrokAutofillCredentials(c.card) {
		return nil
	}
	if now := c.nowFn(); !c.nextAttemptAt.IsZero() && now.Before(c.nextAttemptAt) {
		return nil
	}

	if err := c.ensureConnected(ctx, target); err != nil {
		c.handleStepError(err)
		return err
	}

	stepCtx, cancel := context.WithTimeout(ctx, c.callTimeout)
	defer cancel()

	var state grokCDPPageState
	if _, err := c.evalInIsolatedWorld(stepCtx, grokCDPInspectPageJS, &state); err != nil {
		c.handleStepError(err)
		return err
	}
	c.lastLoggedErr = ""

	if strings.TrimSpace(state.URL) != "" && isGrokAuthenticatedTargetURL(state.URL) {
		return nil
	}

	if state.ReadyState == "loading" && !state.EmailVisible && !state.PasswordVisible && !state.OTPVisible {
		return nil
	}

	if state.CookieBannerVisible && !c.cookieBannerDismissed {
		var dismissed bool
		if _, err := c.evalInIsolatedWorld(stepCtx, grokCDPDismissCookieBannerJS, &dismissed); err == nil && dismissed {
			c.cookieBannerDismissed = true
		}
	}

	turnstileBlocking := (state.TurnstilePresent && strings.TrimSpace(state.TurnstileToken) == "") || state.TurnstileError
	report := func(phase string) {
		if reportPhase != nil && phase != "" {
			reportPhase(phase)
		}
	}

	// 1. TOTP / 2FA verification step
	if state.OTPVisible {
		if strings.TrimSpace(state.OTPValue) != "" {
			c.otpFilled = true
		}
		if !c.otpFilled {
			report("enter_totp")
			if secret := strings.TrimSpace(c.card.TOTPSecret); secret != "" {
				code, _, totpErr := accounts.GenerateTOTP(secret, c.nowFn())
				if totpErr == nil && code != "" {
					var filled bool
					if _, err := c.evalInIsolatedWorld(stepCtx, buildGrokCDPFillInputJS("otp", code), &filled); err != nil {
						c.handleStepError(err)
						return err
					}
					if filled {
						c.otpFilled = true
						c.lastFilledOTP = code
						state.OTPValue = code
					}
				}
			}
		}
		if turnstileBlocking {
			report("waiting_challenge")
			return nil
		}
		if c.otpFilled && !c.otpSubmitted && c.lastFilledOTP != "" && strings.TrimSpace(state.OTPValue) == c.lastFilledOTP {
			var clicked bool
			if _, err := c.evalInIsolatedWorld(stepCtx, buildGrokCDPClickSubmitJS("otp"), &clicked); err == nil && clicked {
				c.otpSubmitted = true
			}
		}
		return nil
	}

	// 2. Email step (or combined email + password form)
	if state.EmailVisible {
		if strings.TrimSpace(state.EmailValue) != "" {
			c.emailFilled = true
		}
		if !c.emailFilled && strings.TrimSpace(c.card.Email) != "" {
			report("enter_email")
			var filled bool
			if _, err := c.evalInIsolatedWorld(stepCtx, buildGrokCDPFillInputJS("email", c.card.Email), &filled); err != nil {
				c.handleStepError(err)
				return err
			}
			if filled {
				c.emailFilled = true
				c.lastFilledEmail = c.card.Email
				state.EmailValue = c.card.Email
			}
		}
		if !state.PasswordVisible {
			if turnstileBlocking {
				report("waiting_challenge")
				return nil
			}
			if c.emailFilled && !c.emailSubmitted && c.lastFilledEmail != "" && strings.TrimSpace(state.EmailValue) == strings.TrimSpace(c.lastFilledEmail) {
				var clicked bool
				if _, err := c.evalInIsolatedWorld(stepCtx, buildGrokCDPClickSubmitJS("email"), &clicked); err == nil && clicked {
					c.emailSubmitted = true
				}
			}
			return nil
		}
	}

	// 3. Password step
	if state.PasswordVisible {
		if state.PasswordValue != "" {
			c.passwordFilled = true
		}
		if !c.passwordFilled && c.card.Password != "" {
			report("enter_password")
			var filled bool
			if _, err := c.evalInIsolatedWorld(stepCtx, buildGrokCDPFillInputJS("password", c.card.Password), &filled); err != nil {
				c.handleStepError(err)
				return err
			}
			if filled {
				c.passwordFilled = true
				c.lastFilledPassword = c.card.Password
				state.PasswordValue = c.card.Password
			}
		}
		if turnstileBlocking {
			report("waiting_challenge")
			return nil
		}
		if c.passwordFilled && !c.passwordSubmitted && c.lastFilledPassword != "" && state.PasswordValue == c.lastFilledPassword {
			var clicked bool
			if _, err := c.evalInIsolatedWorld(stepCtx, buildGrokCDPClickSubmitJS("password"), &clicked); err == nil && clicked {
				c.passwordSubmitted = true
			}
		}
		return nil
	}

	// 4. Standalone Turnstile / security verification page
	if turnstileBlocking {
		report("waiting_challenge")
	}
	return nil
}

func (c *grokAutofillController) handleStepError(err error) {
	if err == nil {
		return
	}
	if !isCDPContextInvalidatedError(err) {
		c.Disconnect()
		if c.retryBackoff > 0 {
			c.nextAttemptAt = c.nowFn().Add(c.retryBackoff)
		}
	}
	msg := err.Error()
	if msg != c.lastLoggedErr {
		c.lastLoggedErr = msg
		log.Printf("[grok-autofill] transient CDP error (falling back to HTTP polling): %v", err)
	}
}

const grokCDPCommonJS = `
const isVisible = (el) => {
  if (!el || el.disabled) return false;
  if (el.tagName === 'INPUT' && (el.type || '').toLowerCase() === 'hidden') return false;
  const style = window.getComputedStyle ? window.getComputedStyle(el) : null;
  if (style && (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0')) return false;
  if (typeof el.getBoundingClientRect === 'function') {
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return false;
  } else if (el.offsetParent === null) {
    return false;
  }
  return true;
};

const findEmailInput = () => {
  const list = Array.from(document.querySelectorAll(` + "`" + grokEmailInputSelector + "`" + `));
  return list.find((el) => {
    const t = (el.type || '').toLowerCase();
    return t !== 'password' && t !== 'hidden' && isVisible(el);
  }) || null;
};

const findPasswordInput = () => {
  const list = Array.from(document.querySelectorAll(` + "`" + grokPasswordInputSelector + "`" + `));
  return list.find((el) => isVisible(el)) || null;
};

const findOTPInputs = () => {
  const list = Array.from(document.querySelectorAll(` + "`" + grokOTPInputSelector + "`" + `));
  return list.filter((el) => {
    const t = (el.type || '').toLowerCase();
    return t !== 'password' && t !== 'email' && t !== 'hidden' && isVisible(el);
  });
};

const isLoginForm = (form) => {
  if (!form) return false;
  return Boolean(form.querySelector('input[type="email"], input[name="email"], input[type="password"], input[name="password"], input[autocomplete="one-time-code"]'));
};

const findCookieBannerButton = () => {
  const selectors = [
    '#onetrust-accept-btn-handler',
    '.onetrust-close-btn-handler',
    '#onetrust-policy-close',
    '#onetrust-close-btn-container button'
  ];
  for (const sel of selectors) {
    const el = document.querySelector(sel);
    if (el && isVisible(el)) return el;
  }
  const buttons = Array.from(document.querySelectorAll('button, [role="button"]'));
  return buttons.find((el) => {
    if (!isVisible(el)) return false;
    if (el.closest && el.closest('header, nav, a[href]')) return false;
    if (isLoginForm(el.closest && el.closest('form'))) return false;
    const text = (el.innerText || el.textContent || el.value || '').trim();
    return /^(accept all cookies?|accept cookies?|accept all|接受所有\s*cookie|同意所有\s*cookie|全部接受)$/i.test(text);
  }) || null;
};

const setReactInputValue = (el, val) => {
  if (!el) return false;
  if (typeof el.focus === 'function') el.focus();
  const proto = Object.getPrototypeOf(el);
  const desc = (window.HTMLInputElement && Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')) ||
    (proto && Object.getOwnPropertyDescriptor(proto, 'value'));
  if (desc && typeof desc.set === 'function') {
    desc.set.call(el, val);
  } else {
    el.value = val;
  }
  try {
    el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText', data: val }));
  } catch (_) {
    el.dispatchEvent(new Event('input', { bubbles: true }));
  }
  el.dispatchEvent(new Event('change', { bubbles: true }));
  return true;
};
`

const grokCDPInspectPageJS = `(() => {` + grokCDPCommonJS + `
  const emailEl = findEmailInput();
  const passEl = findPasswordInput();
  const otpEls = findOTPInputs();
  const singleCharOTP = otpEls.length >= 4 && otpEls.every((el) => Number(el.maxLength) === 1);
  let otpValue = '';
  if (singleCharOTP) {
    otpValue = otpEls.map((el) => (el.value || '').trim()).join('');
  } else if (otpEls.length > 0) {
    otpValue = otpEls[0].value || '';
  }

  const tsInput = document.querySelector('input[name="cf-turnstile-response"]');
  const tsIframe = document.querySelector('iframe[src*="challenges.cloudflare.com"]');
  const tsContainer = document.querySelector('.cf-turnstile, [data-sitekey]');
  const tsToken = tsInput ? (tsInput.value || '').trim() : '';
  const bodyText = (document.body && document.body.innerText) ? document.body.innerText : '';
  const tsError = /(?:complete\s+the\s+verification\s+challenge|verification\s+failed|verify\s+you\s+are\s+human|challenge\s+failed|please\s+refresh\s+the\s+page\s+and\s+try\s+again|验证失败|请完成(?:人机)?验证|验证您是人类)/i.test(bodyText);

  return {
    readyState: document.readyState || '',
    url: window.location ? (window.location.href || '') : '',
    emailVisible: Boolean(emailEl),
    emailValue: emailEl ? (emailEl.value || '') : '',
    passwordVisible: Boolean(passEl),
    passwordValue: passEl ? (passEl.value || '') : '',
    otpVisible: otpEls.length > 0,
    otpValue: otpValue,
    otpBoxCount: otpEls.length,
    turnstilePresent: Boolean(tsInput || tsIframe || (tsContainer && isVisible(tsContainer))),
    turnstileToken: tsToken,
    turnstileError: tsError,
    cookieBannerVisible: Boolean(findCookieBannerButton())
  };
})()`

const grokCDPDismissCookieBannerJS = `(() => {` + grokCDPCommonJS + `
  const btn = findCookieBannerButton();
  if (!btn) return false;
  btn.click();
  return true;
})()`

func buildGrokCDPFillInputJS(kind, value string) string {
	kindJSON, _ := json.Marshal(kind)
	valJSON, _ := json.Marshal(value)
	return `(() => {` + grokCDPCommonJS + `
  const kind = ` + string(kindJSON) + `;
  const val = ` + string(valJSON) + `;
  if (kind === 'email') {
    const el = findEmailInput();
    if (!el || el.readOnly || (el.value || '').trim() !== '') return false;
    return setReactInputValue(el, val);
  }
  if (kind === 'password') {
    const el = findPasswordInput();
    if (!el || el.readOnly || (el.value || '') !== '') return false;
    return setReactInputValue(el, val);
  }
  if (kind === 'otp') {
    const els = findOTPInputs();
    if (els.length === 0) return false;
    const singleChar = els.length >= 4 && els.every((el) => Number(el.maxLength) === 1);
    if (singleChar) {
      if (els.some((el) => el.readOnly || (el.value || '').trim() !== '')) return false;
      const chars = Array.from(val);
      for (let i = 0; i < els.length && i < chars.length; i++) {
        setReactInputValue(els[i], chars[i]);
      }
      return true;
    }
    const el = els[0];
    if (el.readOnly || (el.value || '').trim() !== '') return false;
    return setReactInputValue(el, val);
  }
  return false;
})()`
}

func buildGrokCDPClickSubmitJS(step string) string {
	stepJSON, _ := json.Marshal(step)
	return `(() => {` + grokCDPCommonJS + `
  const step = ` + string(stepJSON) + `;
  const isTurnstileEl = (el) => {
    if (!el || !el.closest) return false;
    return Boolean(el.closest('.cf-turnstile, [data-sitekey], #challenge-form, .cf-browser-verification'));
  };
  const isNavOrLinkEl = (el) => {
    if (!el) return false;
    if (el.tagName === 'A') return true;
    if (el.getAttribute && (el.getAttribute('role') || '').toLowerCase() === 'link') return true;
    if (el.closest && el.closest('header, nav, footer, a[href], [role="navigation"]')) return true;
    return false;
  };
  const forbiddenActionRe = /(?:back|cancel|return|close|forgot|reset\s*password|switch\s*account|another\s*account|sign\s*out|log\s*out|sign\s*up|create\s*account|register|resend|show\s*password|hide\s*password|google|apple|github|passkey|home|logo|返回|取消|上一步|关闭|忘记密码|重置密码|切换账|退出|注册|创建账|重新发送|显示密码|隐藏密码)/i;
  const isForbiddenActionEl = (el) => {
    if (!el) return true;
    const label = [
      el.innerText || '',
      el.textContent || '',
      el.value || '',
      el.getAttribute ? (el.getAttribute('aria-label') || '') : '',
      el.getAttribute ? (el.getAttribute('title') || '') : ''
    ].join(' ').trim();
    return forbiddenActionRe.test(label);
  };
  const isDisplayed = (el) => {
    if (!el) return false;
    const style = window.getComputedStyle ? window.getComputedStyle(el) : null;
    if (style && (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0')) return false;
    if (typeof el.getBoundingClientRect === 'function') {
      const rect = el.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) return false;
    } else if (el.offsetParent === null) {
      return false;
    }
    return true;
  };
  const isDisabledEl = (el) => {
    if (!el) return true;
    if (el.disabled) return true;
    if (el.getAttribute && (el.getAttribute('aria-disabled') === 'true' || el.hasAttribute('data-disabled'))) return true;
    return false;
  };
  const cookieBtn = findCookieBannerButton();
  const isSafeCandidate = (el) => Boolean(
    el &&
    el !== cookieBtn &&
    !isTurnstileEl(el) &&
    !isNavOrLinkEl(el) &&
    !isForbiddenActionEl(el) &&
    isDisplayed(el)
  );
  const canClick = (el) => Boolean(isSafeCandidate(el) && isVisible(el) && !isDisabledEl(el));

  let activeInput = null;
  if (step === 'email') activeInput = findEmailInput();
  else if (step === 'password') activeInput = findPasswordInput();
  else if (step === 'otp') {
    const els = findOTPInputs();
    activeInput = els.length > 0 ? els[0] : null;
  }
  if (!activeInput) return false;

  let labelRe = /^(next|continue|下一步|继续|sign\s*in|log\s*in|登录)$/i;
  if (step === 'password') {
    labelRe = /^(sign\s*in|log\s*in|login|continue|next|submit|登录|下一步|继续)$/i;
  } else if (step === 'otp') {
    labelRe = /^(verify|continue|confirm|submit|sign\s*in|log\s*in|验证|确认|继续|登录|提交)$/i;
  }

  const activeForm = activeInput.form ? activeInput.form : (activeInput.closest ? activeInput.closest('form') : null);
  if (activeForm) {
    const formSubmits = Array.from(activeForm.querySelectorAll('button[type="submit"], input[type="submit"]')).filter(isSafeCandidate);
    if (formSubmits.length > 0) {
      const enabledSubmit = formSubmits.find(canClick);
      if (enabledSubmit) { enabledSubmit.click(); return true; }
      return false;
    }
    const formButtons = Array.from(activeForm.querySelectorAll('button, input[type="button"]')).filter((el) => {
      if (!isSafeCandidate(el)) return false;
      const text = (el.innerText || el.textContent || el.value || '').trim();
      return labelRe.test(text);
    });
    if (formButtons.length > 0) {
      const enabledBtn = formButtons.find(canClick);
      if (enabledBtn) { enabledBtn.click(); return true; }
      return false;
    }
    return false;
  }

  const scope = (activeInput.closest && activeInput.closest('main, [role="main"], section, dialog')) || document;
  const scopedSubmits = Array.from(scope.querySelectorAll('button[type="submit"], input[type="submit"]')).filter(isSafeCandidate);
  if (scopedSubmits.length > 0) {
    const enabledSubmit = scopedSubmits.find(canClick);
    if (enabledSubmit) { enabledSubmit.click(); return true; }
    return false;
  }

  const buttons = Array.from(scope.querySelectorAll('button, input[type="button"]'));
  const textMatch = buttons.find((el) => {
    if (!canClick(el)) return false;
    const text = (el.innerText || el.textContent || el.value || '').trim();
    return labelRe.test(text);
  });
  if (textMatch) { textMatch.click(); return true; }
  return false;
})()`
}
