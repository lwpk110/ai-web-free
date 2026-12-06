package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"ai-web-free/httpclient"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/proxy"
	officialtypes "ai-web-free/typings/official"
)

type roundTripHTTPClient struct {
	std *http.Client
}

func (c *roundTripHTTPClient) Request(method httpclient.HttpMethod, reqURL string, headers httpclient.Headers, cookies []*http.Cookie, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(string(method), reqURL, body)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	return c.std.Do(req)
}

func (c *roundTripHTTPClient) SetProxy(proxyUrl string) error                 { return nil }
func (c *roundTripHTTPClient) SetCookies(rawUrl string, cookies []*http.Cookie) {}
func (c *roundTripHTTPClient) GetCookies(rawUrl string) []*http.Cookie          { return nil }

func TestGeminiParseCookiesAndImport(t *testing.T) {
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() {
		db.SetDB(nil)
	})
	db.SetDB(testDB)

	pPool := proxy.NewPool([]string{"http://127.0.0.1:7890", "http://127.0.0.1:7891"})
	gp := NewGeminiProvider(pPool)
	gp.dbOverride = testDB

	// 1. Cookie-Editor JSON array import
	cookieEditorJSON := `[
		{"name":"__Secure-1PSID","value":"psid_json_1","domain":".google.com"},
		{"name":"__Secure-1PSIDTS","value":"psidts_json_1","domain":".google.com"},
		{"name":"SID","value":"sid_json_1","domain":".google.com"},
		{"name":"unrelated","value":"skip_me","domain":".example.com"}
	]`
	res, err := gp.ImportCredentials(ImportRequest{
		CredentialType: "cookie",
		RawText:        cookieEditorJSON,
		Remark:         "JSON导入主号",
		Persist:        true,
	})
	if err != nil || res.Added != 1 {
		t.Fatalf("expected 1 added from Cookie-Editor JSON, got res=%+v err=%v", res, err)
	}

	// 2. 4-segment import with explicit proxy and Cookie: prefix + multi-line email----[Cookie-Editor JSON]
	multilineJSON := "multiline@gmail.com----[\n  {\"name\":\"__Secure-1PSID\",\"value\":\"psid_ml\",\"domain\":\".google.com\"},\n  {\"name\":\"SID\",\"value\":\"sid_ml\",\"domain\":\".google.com\"}\n]"
	res2, err := gp.ImportCredentials(ImportRequest{
		CredentialType: "cookie",
		RawText:        "alice@gmail.com----Cookie: __Secure-1PSID=psid_alice; SID=sid_alice; SAPISID=sap_alice----http://127.0.0.1:7891----主号备注\nbad@gmail.com----only_foo=bar",
		Persist:        true,
	})
	if err != nil || res2.Added != 1 || res2.Skipped != 1 {
		t.Fatalf("unexpected 4-segment import result: %+v err=%v", res2, err)
	}
	resML, err := gp.ImportCredentials(ImportRequest{
		CredentialType: "cookie",
		RawText:        multilineJSON,
		Persist:        true,
	})
	if err != nil || resML.Added != 1 {
		t.Fatalf("expected multi-line email----JSON import to succeed, got res=%+v err=%v", resML, err)
	}

	snaps := gp.ListAccounts("", "", "")
	if len(snaps) != 3 {
		t.Fatalf("expected 3 accounts, got %d", len(snaps))
	}
	var aliceSnapFound bool
	for _, s := range snaps {
		if s.Proxy == "" {
			t.Fatalf("expected sticky proxy assigned to %s", s.ID)
		}
		if s.TLSProfile == "" {
			t.Fatalf("expected TLSProfile assigned to %s", s.ID)
		}
		if s.Email == "alice@gmail.com" {
			aliceSnapFound = true
			if s.Proxy != "http://127.0.0.1:7891" || s.Remark != "主号备注" {
				t.Fatalf("unexpected alice snapshot: %+v", s)
			}
		}
	}
	if !aliceSnapFound {
		t.Fatalf("alice@gmail.com not found in snapshots: %+v", snaps)
	}

	// 3. Reload from DB preserves sticky proxy, TLS profile & remark
	gp2 := NewGeminiProvider(pPool)
	gp2.dbOverride = testDB
	gp2.loadFromDatabase()
	snaps2 := gp2.ListAccounts("", "", "alice")
	if len(snaps2) != 1 || snaps2[0].Remark != "主号备注" || snaps2[0].Proxy != "http://127.0.0.1:7891" {
		t.Fatalf("expected DB reload to preserve alice metadata, got %+v", snaps2)
	}
}

func TestGeminiBrowserActionsAndProfileCleanup(t *testing.T) {
	tmpRoot := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpRoot, DataRoot: tmpRoot, Source: "test"})
	defer config.SetRuntimePaths(prevPaths)

	gp := NewGeminiProvider(proxy.NewPool([]string{"http://127.0.0.1:7890", "http://127.0.0.1:7891"}))
	gp.skipDB = true

	gp.browserLoginFn = func(ctx context.Context, accountID, targetURL, proxyURL string) (geminiBrowserLoginResult, error) {
		pDir := geminiProfileDir(accountID)
		if err := os.MkdirAll(pDir, 0755); err != nil {
			return geminiBrowserLoginResult{}, err
		}
		meta := buildGeminiProfileMeta("browser_login", &geminiAccount{
			ID:         accountID,
			Tier:       "pro",
			FlowAccess: true,
			ProfileDir: pDir,
			Proxy:      proxyURL,
		})
		return geminiBrowserLoginResult{
			AccountID:  accountID,
			Cookie:     "__Secure-1PSID=psid_browser; __Secure-1PSIDTS=ts_1; SID=s1; SAPISID=sp1",
			Count:      4,
			ProfileDir: pDir,
			Profile: geminiProfileInfo{
				Email:       "user@gmail.com",
				AccountName: "Gemini User",
				Tier:        "pro",
				FlowAccess:  true,
				ProfileMeta: meta,
			},
		}, nil
	}

	loginRes, err := gp.ExecuteAccountActionWithOpts("current", "browser_login", false)
	if err != nil || loginRes["ok"] != true {
		t.Fatalf("browser_login failed: res=%+v err=%v", loginRes, err)
	}
	targetID, _ := loginRes["target_id"].(string)
	loginProxy, _ := loginRes["proxy"].(string)
	loginMeta, _ := loginRes["profile_meta"].(string)
	if targetID == "" || loginProxy == "" || loginMeta == "" {
		t.Fatalf("expected non-empty target_id, proxy, profile_meta from browser_login: %+v", loginRes)
	}

	// Import using the returned target_id + metadata preserves sticky proxy from browser_login
	impRes, err := gp.ImportCredentials(ImportRequest{
		CredentialType: "cookie",
		RawText:        "user@gmail.com----" + loginRes["cookie"].(string),
		TargetID:       targetID,
		AccountName:    "Gemini User",
		ProfileMeta:    loginMeta,
		Remark:         "不可覆盖备注",
	})
	if err != nil || impRes.Added != 1 {
		t.Fatalf("import after browser_login failed: res=%+v err=%v", impRes, err)
	}
	snapsAfterImp := gp.ListAccounts("", "", "user@gmail.com")
	if len(snapsAfterImp) != 1 || snapsAfterImp[0].Proxy != loginProxy {
		t.Fatalf("expected imported account to preserve browser_login sticky proxy %q, got %+v", loginProxy, snapsAfterImp)
	}

	var openedURLs []string
	gp.openBrowserFn = func(ctx context.Context, acct *geminiAccount, targetURL string) (string, error) {
		openedURLs = append(openedURLs, targetURL)
		return targetURL, nil
	}
	openWebRes, err := gp.ExecuteAccountAction(targetID, "open_web")
	if err != nil || openWebRes["ok"] != true {
		t.Fatalf("open_web failed: %+v err=%v", openWebRes, err)
	}
	openFlowRes, err := gp.ExecuteAccountAction(targetID, "open_flow")
	if err != nil || openFlowRes["ok"] != true {
		t.Fatalf("open_flow failed: %+v err=%v", openFlowRes, err)
	}
	if len(openedURLs) != 2 || !strings.Contains(openedURLs[0], "gemini.google.com") || !strings.Contains(openedURLs[1], "labs.google/fx/tools/flow") {
		t.Fatalf("unexpected openedURLs: %+v", openedURLs)
	}

	// Delete removes persistent profile directory
	profPath := geminiProfileDir(targetID)
	if _, statErr := os.Stat(profPath); statErr != nil {
		t.Fatalf("expected profile dir %s to exist before delete: %v", profPath, statErr)
	}
	if _, err := gp.ExecuteAccountAction(targetID, "delete"); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if _, statErr := os.Stat(profPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected profile dir %s to be deleted", profPath)
	}
	_ = filepath.Clean(profPath)
}

func TestGeminiStickyProxyCircuitBreakAndChatImageFlowFailover(t *testing.T) {
	var acct1Calls int32
	var acct2Calls int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie := r.Header.Get("Cookie")
		switch {
		case r.URL.Path == "/app":
			if strings.Contains(cookie, "psid_1") {
				atomic.AddInt32(&acct1Calls, 1)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			atomic.AddInt32(&acct2Calls, 1)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html>"SNlM0e":"token_abc123","cfb2h":"bl_test","FdrFJe":"999","is_plus":true,"owner":"pro@gmail.com"</html>`))
		case r.URL.Path == "/RotateCookies":
			w.Header().Add("Set-Cookie", "__Secure-1PSIDTS=rotated_ts_999; Path=/; Secure; HttpOnly")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case strings.HasPrefix(r.URL.Path, "/_/BardChatUi/data/assistant.lamda.BardFrontendService/StreamGenerate"):
			_ = r.ParseForm()
			fReq := r.FormValue("f.req")
			if strings.Contains(fReq, "Edit the attached reference") || strings.Contains(fReq, "Generate an image") {
				innerJSON, _ := json.Marshal([]interface{}{
					nil, nil, nil, nil,
					[]interface{}{[]interface{}{"rc_1", []interface{}{"Here is your image: https://lh3.googleusercontent.com/mock_img=s0"}}},
				})
				outerJSON, _ := json.Marshal([][]interface{}{{"wrb.fr", nil, string(innerJSON)}})
				_, _ = w.Write([]byte(")]}'\n" + string(outerJSON) + "\n"))
				return
			}
			innerJSON, _ := json.Marshal([]interface{}{
				nil, nil, nil, nil,
				[]interface{}{[]interface{}{"rc_1", []interface{}{"Hello from Gemini Web"}}},
			})
			outerJSON, _ := json.Marshal([][]interface{}{{"wrb.fr", nil, string(innerJSON)}})
			_, _ = w.Write([]byte(")]}'\n" + string(outerJSON) + "\n"))
		case r.URL.Path == "/upload/":
			_, _ = w.Write([]byte("/contrib_service/ttl_1d/uploaded_ref_123"))
		case r.URL.Path == "/mock_img=s0":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("PNG_BYTES_OK"))
		case r.URL.Path == "/fx/api/auth/session":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"access_token": "ya29.flow_test_token",
				"user":         map[string]string{"email": "pro@gmail.com", "name": "Pro User"},
			})
		case r.URL.Path == "/v1/video:batchAsyncGenerateVideoText" || r.URL.Path == "/v1/video:batchAsyncGenerateVideoStartImage":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"operations": []map[string]interface{}{
					{"operation": map[string]string{"name": "op_veo_1"}, "sceneId": "scene_1"},
				},
			})
		case r.URL.Path == "/v1:uploadUserImage":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"mediaGenerationId": map[string]string{"mediaGenerationId": "media_ref_1"},
			})
		case r.URL.Path == "/v1/video:batchCheckAsyncVideoGenerationStatus":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"operations": []map[string]interface{}{
					{
						"status": "MEDIA_GENERATION_STATUS_SUCCESSFUL",
						"operation": map[string]interface{}{
							"metadata": map[string]interface{}{
								"video": map[string]interface{}{
									"fifeUrl": r.Host, // handled below
								},
							},
						},
					},
				},
			})
		case r.URL.Path == "/video.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("FAKE_MP4_STREAM"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Wrap fifeUrl cleanly with a second muxed handler that knows srv.URL
	var vidSrv *httptest.Server
	vidSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/video:batchCheckAsyncVideoGenerationStatus":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"operations": []map[string]interface{}{
					{
						"status": "MEDIA_GENERATION_STATUS_SUCCESSFUL",
						"operation": map[string]interface{}{
							"metadata": map[string]interface{}{
								"video": map[string]interface{}{
									"fifeUrl": vidSrv.URL + "/video.mp4",
								},
							},
						},
					},
				},
			})
		case "/video.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("FAKE_MP4_STREAM"))
		case "/mock_img=s0":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("PNG_BYTES_OK"))
		default:
			srv.Config.Handler.ServeHTTP(w, r)
		}
	}))
	defer vidSrv.Close()

	pPool := proxy.NewPool([]string{"http://bad-proxy:8080", "http://good-proxy:8080"})
	gp := NewGeminiProvider(pPool)
	gp.skipDB = true
	gp.geminiBaseURL = vidSrv.URL
	gp.rotateBaseURL = vidSrv.URL
	gp.uploadBaseURL = vidSrv.URL
	gp.flowBaseURL = vidSrv.URL + "/fx"
	gp.flowAPIBaseURL = vidSrv.URL
	gp.flowRecaptchaFn = func(ctx context.Context, acct *geminiAccount, flowURL, siteKey, action string) (string, error) {
		return "rc_tok_123", nil
	}

	var transportFailedOnce int32
	gp.httpClientFn = func(proxyURL, tlsProfile string) (httpclient.HttpClient, error) {
		return &failFirstProxyClient{
			proxyURL: proxyURL,
			std:      vidSrv.Client(),
			failBad: func(u string) bool {
				return proxyURL == "http://bad-proxy:8080" && atomic.LoadInt32(&transportFailedOnce) < 4
			},
		}, nil
	}

	_, _ = gp.ImportCredentials(ImportRequest{
		RawText: "acct1@gmail.com----__Secure-1PSID=psid_1; SID=s1; SAPISID=sp1----http://good-proxy:8080\n" +
			"acct2@gmail.com----__Secure-1PSID=psid_2; SID=s2; SAPISID=sp2----http://good-proxy:8080",
	})

	// Rewrite image URL in StreamGenerate to hit our test server
	origHandler := vidSrv.Config.Handler
	vidSrv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_/BardChatUi/data/assistant.lamda.BardFrontendService/StreamGenerate") {
			_ = r.ParseForm()
			fReq := r.FormValue("f.req")
			if strings.Contains(fReq, "Edit the attached reference") || strings.Contains(fReq, "Generate an image") {
				innerJSON, _ := json.Marshal([]interface{}{
					nil, nil, nil, nil,
					[]interface{}{[]interface{}{"rc_1", []interface{}{"Here is your image: https://lh3.googleusercontent.com/mock_img=s0"}}},
				})
				outerJSON, _ := json.Marshal([][]interface{}{{"wrb.fr", nil, string(innerJSON)}})
				_, _ = w.Write([]byte(")]}'\n" + string(outerJSON) + "\n"))
				return
			}
		}
		origHandler.ServeHTTP(w, r)
	})

	// 1. ChatCompletion: acct1 returns 401 -> fails over to acct2 before returning stream
	chatRes, err := gp.ChatCompletion(context.Background(), officialtypes.APIRequest{
		Model:    "gemini-2.5-flash",
		Messages: []officialtypes.APIMessage{{Role: "user", Content: officialtypes.MessageContent{TextValue: "Hi"}}},
	})
	if err != nil {
		t.Fatalf("ChatCompletion failover failed: %v", err)
	}
	defer chatRes.Cancel()
	var sb strings.Builder
	for tok := range chatRes.TokenChan {
		sb.WriteString(tok)
	}
	if sb.String() != "Hello from Gemini Web" || chatRes.Attempts != 2 {
		t.Fatalf("unexpected chat result: text=%q attempts=%d trace=%s", sb.String(), chatRes.Attempts, chatRes.Trace)
	}

	// 2. Probe syncs FlowAccess + rotates PSIDTS
	probeRes, err := gp.ExecuteAccountAction("acct2@gmail.com", "probe")
	if err != nil || probeRes["ok"] != true || probeRes["flow_access"] != true {
		t.Fatalf("expected probe ok and flow_access=true, got %+v err=%v", probeRes, err)
	}

	// 3. Flow Veo T2V & I2V
	vidRes, err := gp.GenerateVideoWithOptions(context.Background(), "vtask_1", "veo-3-flow", "a cat running", "", 5, VideoSubmitOptions{AspectRatio: "16:9"}, nil)
	if err != nil || string(vidRes.VideoBytes) != "FAKE_MP4_STREAM" {
		t.Fatalf("expected Flow Veo video bytes, got err=%v bytes=%q", err, string(vidRes.VideoBytes))
	}
	vidI2V, err := gp.GenerateVideoWithOptions(context.Background(), "vtask_2", "veo-3-flow", "animate frame", "data:image/png;base64,iVBORw0KGgo=", 5, VideoSubmitOptions{AspectRatio: "9:16"}, nil)
	if err != nil || string(vidI2V.VideoBytes) != "FAKE_MP4_STREAM" {
		t.Fatalf("expected Flow Veo I2V video bytes, got err=%v", err)
	}

	// 4. Image Edit upload + generation (mock download via redirect to local server)
	gp.httpClientFn = func(proxyURL, tlsProfile string) (httpclient.HttpClient, error) {
		return &rewriteHostClient{std: vidSrv.Client(), rewriteBase: vidSrv.URL}, nil
	}
	gp.mu.Lock()
	for _, a := range gp.accounts {
		a.client = nil
	}
	gp.mu.Unlock()

	imgRes, err := gp.GenerateImageAsset(context.Background(), "make it cyberpunk", "gemini-2.5-flash-image", "1024x1024", 1, []GeminiImageInput{
		{Data: []byte("REF_PNG"), Filename: "ref.png", ContentType: "image/png"},
	})
	if err != nil || len(imgRes.Images) != 1 || imgRes.Images[0].B64JSON == "" {
		t.Fatalf("expected edited image result, got %+v err=%v", imgRes, err)
	}

	// 5. Sticky proxy circuit breaker: 3 failures on bad-proxy trigger migration to good-proxy
	atomic.StoreInt32(&transportFailedOnce, 0)
	gp.httpClientFn = func(proxyURL, tlsProfile string) (httpclient.HttpClient, error) {
		if proxyURL == "http://bad-proxy:8080" {
			return &alwaysFailClient{}, nil
		}
		return &roundTripHTTPClient{std: vidSrv.Client()}, nil
	}
	_, _ = gp.BulkUpdateAccountProxy([]string{"acct2@gmail.com"}, "http://bad-proxy:8080")
	// Trigger 2 failures directly on proxyPool so the 3rd failure inside doRequestWithStickyProxy trips the breaker
	pPool.ReportFailure("http://bad-proxy:8080", "dial error 1")
	pPool.ReportFailure("http://bad-proxy:8080", "dial error 2")

	gp.mu.RLock()
	acct2, _ := gp.findAccountLocked("acct2@gmail.com")
	acct2Copy := *acct2
	gp.mu.RUnlock()

	resp, effectiveProxy, err := gp.doRequestWithStickyProxy(context.Background(), &acct2Copy, func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error) {
		return http.MethodGet, vidSrv.URL + "/app", httpclient.Headers{"Cookie": acct2Copy.Cookie}, nil, nil, nil
	})
	if err != nil {
		t.Fatalf("expected circuit breaker migration to succeed, got err=%v", err)
	}
	_ = resp.Body.Close()
	if effectiveProxy != "http://good-proxy:8080" {
		t.Fatalf("expected migrated proxy http://good-proxy:8080, got %s", effectiveProxy)
	}
}

type failFirstProxyClient struct {
	proxyURL string
	std      *http.Client
	failBad  func(string) bool
}

func (c *failFirstProxyClient) Request(method httpclient.HttpMethod, reqURL string, headers httpclient.Headers, cookies []*http.Cookie, body io.Reader) (*http.Response, error) {
	if c.failBad != nil && c.failBad(reqURL) {
		return nil, errors.New("proxyconnect dial tcp: connection refused")
	}
	req, err := http.NewRequest(string(method), reqURL, body)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return c.std.Do(req)
}

func (c *failFirstProxyClient) SetProxy(proxyUrl string) error                 { return nil }
func (c *failFirstProxyClient) SetCookies(rawUrl string, cookies []*http.Cookie) {}
func (c *failFirstProxyClient) GetCookies(rawUrl string) []*http.Cookie          { return nil }

type alwaysFailClient struct{}

func (c *alwaysFailClient) Request(method httpclient.HttpMethod, reqURL string, headers httpclient.Headers, cookies []*http.Cookie, body io.Reader) (*http.Response, error) {
	return nil, errors.New("proxyconnect dial tcp: connection refused")
}
func (c *alwaysFailClient) SetProxy(proxyUrl string) error                 { return nil }
func (c *alwaysFailClient) SetCookies(rawUrl string, cookies []*http.Cookie) {}
func (c *alwaysFailClient) GetCookies(rawUrl string) []*http.Cookie          { return nil }

type rewriteHostClient struct {
	std         *http.Client
	rewriteBase string
}

func (c *rewriteHostClient) Request(method httpclient.HttpMethod, reqURL string, headers httpclient.Headers, cookies []*http.Cookie, body io.Reader) (*http.Response, error) {
	if strings.Contains(reqURL, "lh3.googleusercontent.com") {
		reqURL = c.rewriteBase + "/mock_img=s0"
	}
	req, err := http.NewRequest(string(method), reqURL, body)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return c.std.Do(req)
}
func (c *rewriteHostClient) SetProxy(proxyUrl string) error                 { return nil }
func (c *rewriteHostClient) SetCookies(rawUrl string, cookies []*http.Cookie) {}
func (c *rewriteHostClient) GetCookies(rawUrl string) []*http.Cookie          { return nil }

func TestGeminiAuthInfoDiagnosticsGetCookieAndExportPool(t *testing.T) {
	tmpRoot := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpRoot, DataRoot: tmpRoot, Source: "test"})
	defer config.SetRuntimePaths(prevPaths)

	gp := NewGeminiProvider(proxy.NewPool([]string{"http://127.0.0.1:7890"}))
	gp.skipDB = true

	secretPSID := "secret_psid_value_9988776655"
	secretTS := "secret_psidts_value_44332211"
	secretLabs := "secret_nextauth_token_112233"
	rawCookie := "__Secure-1PSID=" + secretPSID + "; __Secure-1PSIDTS=" + secretTS + "; __Secure-1PSIDCC=cc_val; SID=sid_val; SAPISID=sap_val; __Secure-next-auth.session-token=" + secretLabs

	impRes, err := gp.ImportCredentials(ImportRequest{
		CredentialType: "cookie",
		RawText:        "diag@gmail.com----" + rawCookie + "----http://127.0.0.1:7890----诊断测试号",
	})
	if err != nil || impRes.Added != 1 {
		t.Fatalf("import failed: res=%+v err=%v", impRes, err)
	}

	// Mark SNlM0e & Flow via probe mock server
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html>"SNlM0e":"sn_diag_1","cfb2h":"bl_diag_1","FdrFJe":"fs_diag_1","is_plus":true</html>`))
		case "/RotateCookies":
			_, _ = w.Write([]byte(`{}`))
		case "/fx/api/auth/session":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"access_token": "ya29.diag",
				"user":         map[string]string{"email": "diag@gmail.com", "name": "Diag User"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	gp.SetTestOverrides(srv.URL, srv.URL, srv.URL, srv.URL+"/fx", srv.URL, nil, func(proxyURL, tlsProfile string) (httpclient.HttpClient, error) {
		return &roundTripHTTPClient{std: srv.Client()}, nil
	})
	if _, err := gp.ExecuteAccountAction("diag@gmail.com", "probe"); err != nil {
		t.Fatalf("probe failed: %v", err)
	}

	// 1. ListAccounts populates CreatedAt, Capabilities, non-secret ProfileMeta, and NEVER leaks plaintext secrets
	snaps := gp.ListAccounts("", "", "diag@gmail.com")
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(snaps))
	}
	snap := snaps[0]
	if snap.CreatedAt == "" {
		t.Fatalf("expected non-empty CreatedAt on Gemini AccountSnapshot")
	}
	if len(snap.Capabilities) < 4 || !strings.Contains(strings.Join(snap.Capabilities, ","), "video_generation") {
		t.Fatalf("expected video_generation capability for Flow/Pro account, got %+v", snap.Capabilities)
	}
	snapJSON, _ := json.Marshal(snap)
	for _, secret := range []string{secretPSID, secretTS, secretLabs} {
		if strings.Contains(string(snapJSON), secret) {
			t.Fatalf("plaintext secret %q leaked in ListAccounts snapshot: %s", secret, string(snapJSON))
		}
	}
	var meta geminiProfileMetaPayload
	if err := json.Unmarshal([]byte(snap.ProfileMeta), &meta); err != nil {
		t.Fatalf("unmarshal ProfileMeta: %v", err)
	}
	if !meta.Has1PSID || !meta.Has1PSIDTS || !meta.Has1PSIDCC || !meta.HasSID || !meta.HasSAPISID || !meta.HasLabsSession {
		t.Fatalf("expected all 6 cookie health flags true, got %+v", meta)
	}
	if !meta.SNlM0eReady || !meta.BLPresent || !meta.FSIDPresent || !meta.FlowAccess {
		t.Fatalf("expected SNlM0e/BL/FSID/Flow ready flags true, got %+v", meta)
	}

	// 2. get_cookie / get_auth_info returns plaintext cookie + valid Cookie-Editor JSON on explicit admin request
	for _, act := range []string{"get_cookie", "get_auth_info"} {
		res, err := gp.ExecuteAccountAction(snap.ID, act)
		if err != nil || res["ok"] != true {
			t.Fatalf("%s failed: res=%+v err=%v", act, res, err)
		}
		cookieOut, _ := res["cookie"].(string)
		ceJSON, _ := res["cookie_editor_json"].(string)
		if !strings.Contains(cookieOut, secretPSID) {
			t.Fatalf("%s missing plaintext cookie", act)
		}
		var ceItems []geminiCookieEditorItem
		if err := json.Unmarshal([]byte(ceJSON), &ceItems); err != nil || len(ceItems) < 5 {
			t.Fatalf("%s invalid cookie_editor_json: %v %s", act, err, ceJSON)
		}
		var hasGoogleDomain, hasLabsDomain bool
		for _, it := range ceItems {
			if it.Domain == ".google.com" && it.Name == "__Secure-1PSID" {
				hasGoogleDomain = true
			}
			if it.Domain == ".labs.google" && strings.Contains(it.Name, "next-auth") {
				hasLabsDomain = true
			}
		}
		if !hasGoogleDomain || !hasLabsDomain {
			t.Fatalf("expected both .google.com and .labs.google domains in Cookie-Editor JSON: %+v", ceItems)
		}
	}

	// 3. ExportPool redacts secrets by default and includes plaintext only when includeSecrets=true
	for _, fmtName := range []string{"gemini_json", "cookie_editor_json", "cookie_txt"} {
		_, _, maskedBytes, redacted, err := gp.ExportPool(fmtName, false)
		if err != nil || !redacted {
			t.Fatalf("ExportPool(%s, false) failed: redacted=%v err=%v", fmtName, redacted, err)
		}
		if strings.Contains(string(maskedBytes), secretPSID) || strings.Contains(string(maskedBytes), secretLabs) {
			t.Fatalf("ExportPool(%s, false) leaked plaintext secret: %s", fmtName, string(maskedBytes))
		}
		_, _, plainBytes, redacted2, err := gp.ExportPool(fmtName, true)
		if err != nil || redacted2 {
			t.Fatalf("ExportPool(%s, true) failed: redacted=%v err=%v", fmtName, redacted2, err)
		}
		if !strings.Contains(string(plainBytes), secretPSID) {
			t.Fatalf("ExportPool(%s, true) missing plaintext secret", fmtName)
		}
	}
}

func TestChromeLocalStateScannerAndCDPOnboarding(t *testing.T) {
	tmpRoot := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpRoot, DataRoot: tmpRoot, Source: "test"})
	defer config.SetRuntimePaths(prevPaths)

	// Build synthetic Chrome User Data directory with Local State (never touches %LOCALAPPDATA%)
	chromeUD := filepath.Join(tmpRoot, "FakeChrome", "User Data")
	if err := os.MkdirAll(filepath.Join(chromeUD, "Default"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(chromeUD, "Profile 1"), 0755); err != nil {
		t.Fatal(err)
	}
	localStateJSON := `{
		"profile": {
			"last_used": "Profile 1",
			"info_cache": {
				"Default": { "name": "Work", "user_name": "work@gmail.com", "gaia_name": "Work User" },
				"Profile 1": { "name": "Personal", "user_name": "personal@gmail.com", "gaia_name": "Personal User" }
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(chromeUD, "Local State"), []byte(localStateJSON), 0644); err != nil {
		t.Fatal(err)
	}

	profiles := ScanChromeProfilesFromUserDataDirs([]ChromeUserDataRoot{
		{Browser: "chrome", BrowserLabel: "Google Chrome", UserDataDir: chromeUD},
	})
	if len(profiles) != 2 {
		t.Fatalf("expected 2 synthetic Chrome profiles, got %+v", profiles)
	}
	if profiles[0].ProfileDir != "Default" || profiles[0].Email != "work@gmail.com" || profiles[0].IsActive {
		t.Fatalf("unexpected Default profile: %+v", profiles[0])
	}
	if profiles[1].ProfileDir != "Profile 1" || profiles[1].Email != "personal@gmail.com" || !profiles[1].IsActive {
		t.Fatalf("unexpected Profile 1: %+v", profiles[1])
	}

	// Test CDP extraction onboarding + fallback hint on error
	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.SetDB(nil)
	db.SetDB(testDB)

	gp := NewGeminiProvider(proxy.NewPool([]string{"http://127.0.0.1:7890"}))
	gp.dbOverride = testDB
	gp.listChromeProfilesFn = func() []LocalChromeProfile { return profiles }

	if got := gp.ListChromeProfiles(); len(got) != 2 {
		t.Fatalf("expected 2 profiles from provider, got %d", len(got))
	}

	gp.extractCDPFn = func(ctx context.Context, debugURL string) (geminiBrowserLoginResult, error) {
		return geminiBrowserLoginResult{
			Cookie: "__Secure-1PSID=cdp_psid_1; __Secure-1PSIDTS=cdp_ts_1; SID=cdp_sid; SAPISID=cdp_sap",
			Count:  4,
			Profile: geminiProfileInfo{
				Email:       "cdp-user@gmail.com",
				AccountName: "CDP User",
				Tier:        "pro",
				FlowAccess:  true,
				SNlM0eReady: true,
				BLPresent:   true,
				FSIDPresent: true,
			},
		}, nil
	}

	res, err := gp.ExtractFromChromeCDP(GeminiCDPExtractRequest{
		DebugURL: "http://127.0.0.1:9222",
		Remark:   "CDP导入主号",
	})
	if err != nil || res["ok"] != true || res["email"] != "cdp-user@gmail.com" {
		t.Fatalf("ExtractFromChromeCDP debug port failed: res=%+v err=%v", res, err)
	}

	// Verify profile-mode error returns actionable launch_command & hint
	gp.extractProfileCDPFn = func(ctx context.Context, browser, userDataDir, profileDir string) (geminiBrowserLoginResult, error) {
		return geminiBrowserLoginResult{}, errors.New("Chrome 正在运行占用目录")
	}
	errRes, err := gp.ExtractFromChromeCDP(GeminiCDPExtractRequest{
		Browser:     "chrome",
		UserDataDir: chromeUD,
		ProfileDir:  "Profile 1",
	})
	if err != nil || errRes["ok"] != false || errRes["launch_command"] == "" || errRes["launch_command_powershell"] == "" || errRes["hint"] == "" {
		t.Fatalf("expected structured error with launch_command, launch_command_powershell & hint, got res=%+v err=%v", errRes, err)
	}
}

func TestBuildChromeDebugLaunchCommandsAndLaunchDebugChrome(t *testing.T) {
	cmds := BuildChromeDebugLaunchCommands("chrome", "Profile 1")
	if cmds.CMD == "" || cmds.PowerShell == "" {
		t.Fatalf("expected both cmd and powershell commands, got %+v", cmds)
	}
	if strings.Contains(cmds.CMD, "%TEMP%") || strings.Contains(cmds.PowerShell, "%TEMP%") {
		t.Fatalf("expected resolved temp dir without literal %%TEMP%%, got cmd=%q ps=%q", cmds.CMD, cmds.PowerShell)
	}
	if !strings.HasPrefix(cmds.CMD, `"`) || !strings.Contains(cmds.CMD, "--remote-debugging-port=9222") || !strings.Contains(cmds.CMD, "ai-web-free-chrome-debug") {
		t.Fatalf("unexpected cmd command: %q", cmds.CMD)
	}
	if !strings.HasPrefix(cmds.PowerShell, `& "`) || !strings.Contains(cmds.PowerShell, "--remote-debugging-port=9222") || !strings.Contains(cmds.PowerShell, "ai-web-free-chrome-debug") {
		t.Fatalf("unexpected powershell command: %q", cmds.PowerShell)
	}
	if runtime.GOOS == "windows" {
		if psExe, lookErr := exec.LookPath("powershell"); lookErr == nil {
			checkScript := `$errors = $null; $null = [System.Management.Automation.Language.Parser]::ParseInput($env:AIF_PS_CMD, [ref]$null, [ref]$errors); if ($errors) { $errors | ForEach-Object { $_.Message }; exit 1 }`
			psCmd := exec.Command(psExe, "-NoProfile", "-Command", checkScript)
			psCmd.Env = append(os.Environ(), "AIF_PS_CMD="+cmds.PowerShell)
			if out, psErr := psCmd.CombinedOutput(); psErr != nil {
				t.Fatalf("PowerShell AST validation failed for %q: %v (%s)", cmds.PowerShell, psErr, string(out))
			}
		}
	}

	tmpRoot := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpRoot, DataRoot: tmpRoot, Source: "test"})
	defer config.SetRuntimePaths(prevPaths)

	gp := NewGeminiProvider(proxy.NewPool([]string{"http://127.0.0.1:7890"}))
	gp.skipDB = true

	// 1. Already listening port should be detected and reused without spawning Chrome
	cdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			_, _ = w.Write([]byte(`{"webSocketDebuggerUrl":"ws://127.0.0.1:9222/devtools/browser/mock"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer cdpSrv.Close()

	portStr := strings.TrimPrefix(cdpSrv.URL, "http://127.0.0.1:")
	listenPort, pErr := strconv.Atoi(portStr)
	if pErr != nil {
		t.Fatalf("parse mock server port %q: %v", portStr, pErr)
	}
	reuseRes, err := gp.LaunchDebugChrome(GeminiLaunchDebugChromeRequest{Port: listenPort})
	if err != nil {
		t.Fatalf("LaunchDebugChrome reuse failed: %v", err)
	}
	if reuseRes["ok"] != true || reuseRes["already_running"] != true || reuseRes["debug_url"] != cdpSrv.URL {
		t.Fatalf("unexpected reuse result: %+v", reuseRes)
	}

	// 2. Cold launch should invoke startDebugBrowserFn with isolated user-data-dir and proxy
	var capturedExe string
	var capturedArgs []string
	var capturedPort int
	gp.probeDebugPortFn = func(ctx context.Context, debugURL string) bool { return false }
	gp.findBrowserExeFn = func(browser string) (string, error) { return "/mock/chrome", nil }
	gp.startDebugBrowserFn = func(ctx context.Context, exePath string, args []string, port int) error {
		capturedExe = exePath
		capturedArgs = append([]string(nil), args...)
		capturedPort = port
		return nil
	}

	launchRes, err := gp.LaunchDebugChrome(GeminiLaunchDebugChromeRequest{
		Proxy: "http://127.0.0.1:7890",
	})
	if err != nil {
		t.Fatalf("LaunchDebugChrome cold launch failed: %v", err)
	}
	if launchRes["ok"] != true || launchRes["already_running"] != false || launchRes["debug_url"] != "http://127.0.0.1:9222" {
		t.Fatalf("unexpected cold launch result: %+v", launchRes)
	}
	if capturedExe != "/mock/chrome" || capturedPort != 9222 {
		t.Fatalf("unexpected browser launch invocation: exe=%q port=%d", capturedExe, capturedPort)
	}
	joinedArgs := strings.Join(capturedArgs, " ")
	if !strings.Contains(joinedArgs, "--remote-debugging-port=9222") ||
		!strings.Contains(joinedArgs, "_debug_9222") ||
		!strings.Contains(joinedArgs, "--proxy-server=http://127.0.0.1:7890") ||
		!strings.Contains(joinedArgs, "https://gemini.google.com/app") {
		t.Fatalf("unexpected launched args: %+v", capturedArgs)
	}

	// 3. Failure path returns both cmd and powershell fallback commands
	gp.startDebugBrowserFn = func(ctx context.Context, exePath string, args []string, port int) error {
		return errors.New("mock launch error")
	}
	failRes, err := gp.LaunchDebugChrome(GeminiLaunchDebugChromeRequest{})
	if err != nil {
		t.Fatalf("unexpected error on LaunchDebugChrome failure payload: %v", err)
	}
	if failRes["ok"] != false || failRes["launch_command"] == "" || failRes["launch_command_powershell"] == "" {
		t.Fatalf("expected structured failure payload with cmd & powershell commands, got %+v", failRes)
	}
}
