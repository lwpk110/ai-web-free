package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/provider"
	"ai-web-free/internal/proxy"
	"ai-web-free/internal/storage"
)

func TestGeminiEndToEndGatewayRoutingAndNoMockFallback(t *testing.T) {
	tmpRoot := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpRoot, DataRoot: tmpRoot, Source: "test"})
	t.Cleanup(func() { config.SetRuntimePaths(prevPaths) })

	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { db.SetDB(nil) })
	db.SetDB(testDB)

	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool(nil)
	cfg := &config.Config{}
	reg := provider.NewRegistry()
	cg := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	provider.RegisterDefaultProviders(reg, cg)

	gemAny, ok := reg.Get("gemini")
	if !ok {
		t.Fatalf("expected gemini provider registered")
	}
	gem, ok := gemAny.(*provider.GeminiProvider)
	if !ok {
		t.Fatalf("expected *provider.GeminiProvider, got %T", gemAny)
	}
	if gem.Descriptor().Status != "enabled" {
		t.Fatalf("expected gemini status=enabled, got %s", gem.Descriptor().Status)
	}

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool:   pool,
		ProxyPool:     proxyPool,
		Registry:      reg,
		Config:        cfg,
		StorageEngine: storage.NewMemoryStorageEngine(),
	})

	// 1. 视频提交在无可用 Gemini 账号时，必须标记 FAILED（禁止静默回退示例视频）
	vidReqBody := `{"model":"veo-3-flow","prompt":"autumn leaves falling","aspect_ratio":"16:9"}`
	wVid := httptest.NewRecorder()
	reqVid := httptest.NewRequest(http.MethodPost, "/v1/videos/generations", strings.NewReader(vidReqBody))
	reqVid.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wVid, reqVid)
	if wVid.Code != http.StatusAccepted {
		t.Fatalf("expected 202 accepted for async video task, got %d: %s", wVid.Code, wVid.Body.String())
	}
	var vidAccepted struct {
		TaskID   string `json:"task_id"`
		Provider string `json:"provider"`
	}
	_ = json.Unmarshal(wVid.Body.Bytes(), &vidAccepted)
	if vidAccepted.Provider != "gemini" || vidAccepted.TaskID == "" {
		t.Fatalf("expected provider=gemini task_id, got %+v", vidAccepted)
	}

	deadline := time.Now().Add(3 * time.Second)
	var finalTask VideoTask
	for time.Now().Before(deadline) {
		wPoll := httptest.NewRecorder()
		router.ServeHTTP(wPoll, httptest.NewRequest(http.MethodGet, "/v1/videos/tasks/"+vidAccepted.TaskID, nil))
		_ = json.Unmarshal(wPoll.Body.Bytes(), &finalTask)
		if finalTask.Status == "FAILED" || finalTask.Status == "SUCCEEDED" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if finalTask.Status != "FAILED" || finalTask.VideoURL != "" {
		t.Fatalf("expected FAILED without mock fallback video_url, got %+v", finalTask)
	}

	// 2. 启动 mock Google 服务器并校验端到端 Chat / Image / Edits / Flow Veo / MCP
	var mockSrv *httptest.Server
	mockSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/app":
			if strings.Contains(r.Header.Get("Cookie"), "psid_fail") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html>"SNlM0e":"sn_ok","cfb2h":"bl_ok","FdrFJe":"111","is_plus":true</html>`))
		case r.URL.Path == "/RotateCookies":
			_, _ = w.Write([]byte(`{}`))
		case r.URL.Path == "/upload/":
			_, _ = w.Write([]byte("/contrib_service/ttl_1d/ref_ok"))
		case strings.HasPrefix(r.URL.Path, "/_/BardChatUi/data/assistant.lamda.BardFrontendService/StreamGenerate"):
			_ = r.ParseForm()
			fReq := r.FormValue("f.req")
			if strings.Contains(fReq, "Generate an image") || strings.Contains(fReq, "Edit the attached reference") {
				innerJSON, _ := json.Marshal([]interface{}{
					nil, nil, nil, nil,
					[]interface{}{[]interface{}{"rc_1", []interface{}{"Here is image: https://lh3.googleusercontent.com/gen_ok=s0"}}},
				})
				outerJSON, _ := json.Marshal([][]interface{}{{"wrb.fr", nil, string(innerJSON)}})
				_, _ = w.Write([]byte(")]}'\n" + string(outerJSON) + "\n"))
				return
			}
			innerJSON, _ := json.Marshal([]interface{}{
				nil, nil, nil, nil,
				[]interface{}{[]interface{}{"rc_1", []interface{}{"Gemini reply ok"}}},
			})
			outerJSON, _ := json.Marshal([][]interface{}{{"wrb.fr", nil, string(innerJSON)}})
			_, _ = w.Write([]byte(")]}'\n" + string(outerJSON) + "\n"))
		case r.URL.Path == "/gen_ok=s0":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("PNG_OK"))
		case r.URL.Path == "/fx/api/auth/session":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"access_token": "ya29.handler_test",
				"user":         map[string]string{"email": "handler@gmail.com"},
			})
		case r.URL.Path == "/v1/video:batchAsyncGenerateVideoText":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"operations": []map[string]interface{}{
					{"operation": map[string]string{"name": "op_handler_1"}, "sceneId": "scene_h1"},
				},
			})
		case r.URL.Path == "/v1/video:batchCheckAsyncVideoGenerationStatus":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"operations": []map[string]interface{}{
					{
						"status": "MEDIA_GENERATION_STATUS_SUCCESSFUL",
						"operation": map[string]interface{}{
							"metadata": map[string]interface{}{
								"video": map[string]interface{}{
									"fifeUrl": mockSrv.URL + "/flow_veo.mp4",
								},
							},
						},
					},
				},
			})
		case r.URL.Path == "/flow_veo.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("FLOW_MP4_OK"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockSrv.Close()

	// 先导入一个失效账号，验证 pre-header 错误不写 SSE header
	impBad, _ := json.Marshal(map[string]any{
		"credential_type": "cookie",
		"raw_text":        `bad@gmail.com----__Secure-1PSID=psid_fail; SID=s_bad; SAPISID=sp_bad`,
	})
	wBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/gemini/accounts/import", bytes.NewReader(impBad))
	reqBad.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusOK {
		t.Fatalf("import bad failed: %d", wBad.Code)
	}

	gem.SetTestOverrides(
		mockSrv.URL, mockSrv.URL, mockSrv.URL, mockSrv.URL+"/fx", mockSrv.URL,
		func(ctx context.Context, accountID, flowURL, siteKey, action string) (string, error) {
			return "rc_ok", nil
		},
		nil,
	)

	// 全部失败时必须在写出 SSE 头前返回 HTTP 错误
	wChatFail := httptest.NewRecorder()
	reqChatFail := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gemini-2.5-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	reqChatFail.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wChatFail, reqChatFail)
	if wChatFail.Code != http.StatusUnauthorized || strings.Contains(wChatFail.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected 401 JSON before SSE header on chat failure, got %d ct=%s", wChatFail.Code, wChatFail.Header().Get("Content-Type"))
	}

	// 导入有效 Cookie-Editor JSON 账号
	impBody, _ := json.Marshal(map[string]any{
		"credential_type": "cookie",
		"raw_text":        `[{"name":"__Secure-1PSID","value":"psid_handler","domain":".google.com"},{"name":"SID","value":"sid_h","domain":".google.com"}]`,
	})
	wImp := httptest.NewRecorder()
	reqImp := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/gemini/accounts/import", bytes.NewReader(impBody))
	reqImp.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wImp, reqImp)
	if wImp.Code != http.StatusOK {
		t.Fatalf("admin gemini import failed: %d %s", wImp.Code, wImp.Body.String())
	}

	// /v1/models 在 ChatGPT 池为空时应返回已激活的 Gemini 模型目录
	wModels := httptest.NewRecorder()
	router.ServeHTTP(wModels, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if wModels.Code != http.StatusOK || !strings.Contains(wModels.Body.String(), "gemini-2.5-flash") || !strings.Contains(wModels.Body.String(), "veo-3") {
		t.Fatalf("expected gemini models in /v1/models, got %d %s", wModels.Code, wModels.Body.String())
	}

	// /admin/api/v1/drama/capabilities 应正确汇报 Gemini 图像/编辑与 Veo 视频能力
	wCaps := httptest.NewRecorder()
	router.ServeHTTP(wCaps, httptest.NewRequest(http.MethodGet, "/admin/api/v1/drama/capabilities", nil))
	if wCaps.Code != http.StatusOK || !strings.Contains(wCaps.Body.String(), `"edit_available":true`) || !strings.Contains(wCaps.Body.String(), `"veo-3-flow"`) {
		t.Fatalf("expected gemini capabilities in drama capabilities, got %d %s", wCaps.Code, wCaps.Body.String())
	}

	// Chat 流式请求成功
	wChatOK := httptest.NewRecorder()
	reqChatOK := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gemini-2.5-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	reqChatOK.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wChatOK, reqChatOK)
	if wChatOK.Code != http.StatusOK || !strings.Contains(wChatOK.Body.String(), "Gemini reply ok") {
		t.Fatalf("expected gemini SSE chat ok, got %d %s", wChatOK.Code, wChatOK.Body.String())
	}

	// MCP studio_video_tasks list_models 应包含 veo-3 且 available=true，并支持直接 generate
	mcpReq := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"list_models"}}}`
	wMCP := httptest.NewRecorder()
	reqMCP := httptest.NewRequest(http.MethodPost, "/admin/api/v1/mcp?scope=studio", strings.NewReader(mcpReq))
	reqMCP.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wMCP, reqMCP)
	if wMCP.Code != http.StatusOK || !strings.Contains(wMCP.Body.String(), "veo-3") {
		t.Fatalf("expected veo-3 in MCP studio_video_tasks list_models, got %d %s", wMCP.Code, wMCP.Body.String())
	}

	mcpGenReq := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"generate","model":"veo-3-flow","prompt":"mcp veo test","aspect_ratio":"16:9"}}}`
	wMCPGen := httptest.NewRecorder()
	reqMCPGen := httptest.NewRequest(http.MethodPost, "/admin/api/v1/mcp?scope=studio", strings.NewReader(mcpGenReq))
	reqMCPGen.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wMCPGen, reqMCPGen)
	if wMCPGen.Code != http.StatusOK || !strings.Contains(wMCPGen.Body.String(), "vtask_") {
		t.Fatalf("expected MCP studio_video_tasks generate veo-3-flow ok, got %d %s", wMCPGen.Code, wMCPGen.Body.String())
	}
	var mcpGenResp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	_ = json.Unmarshal(wMCPGen.Body.Bytes(), &mcpGenResp)
	var mcpTask struct {
		TaskID string `json:"task_id"`
	}
	if len(mcpGenResp.Result.Content) > 0 {
		_ = json.Unmarshal([]byte(mcpGenResp.Result.Content[0].Text), &mcpTask)
	}
	if mcpTask.TaskID != "" {
		mcpWaitReq := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"studio_video_tasks","arguments":{"action":"wait_task","task_id":"` + mcpTask.TaskID + `","timeout_sec":10}}}`
		wMCPWait := httptest.NewRecorder()
		reqMCPWait := httptest.NewRequest(http.MethodPost, "/admin/api/v1/mcp?scope=studio", strings.NewReader(mcpWaitReq))
		reqMCPWait.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(wMCPWait, reqMCPWait)
		if wMCPWait.Code != http.StatusOK || !strings.Contains(wMCPWait.Body.String(), "SUCCEEDED") {
			t.Fatalf("expected MCP studio_video_tasks wait_task SUCCEEDED, got %d %s", wMCPWait.Code, wMCPWait.Body.String())
		}
	}

	// /v1/images/edits 在未匹配有效图片前返回 502 JSON 而非 SSE 200
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", "gemini-2.5-flash-image")
	_ = mw.WriteField("prompt", "add neon lights")
	_ = mw.WriteField("stream", "true")
	fw, _ := mw.CreateFormFile("image", "test.png")
	_, _ = io.WriteString(fw, "PNGDATA")
	_ = mw.Close()

	wEdit := httptest.NewRecorder()
	reqEdit := httptest.NewRequest(http.MethodPost, "/v1/images/edits", &buf)
	reqEdit.Header.Set("Content-Type", mw.FormDataContentType())
	router.ServeHTTP(wEdit, reqEdit)
	if wEdit.Code != http.StatusOK || !strings.Contains(wEdit.Body.String(), "image.generation.completed") {
		t.Fatalf("expected gemini image edit SSE success, got %d ct=%s body=%s", wEdit.Code, wEdit.Header().Get("Content-Type"), wEdit.Body.String())
	}

	// Flow Veo 视频生成端到端成功并持久化流式回放
	wVeo := httptest.NewRecorder()
	reqVeo := httptest.NewRequest(http.MethodPost, "/v1/videos/generations", strings.NewReader(`{"model":"veo-3-flow","prompt":"cyberpunk rain","aspect_ratio":"16:9"}`))
	reqVeo.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wVeo, reqVeo)
	if wVeo.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for veo-3-flow, got %d %s", wVeo.Code, wVeo.Body.String())
	}
	var veoAcc struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(wVeo.Body.Bytes(), &veoAcc)

	deadline2 := time.Now().Add(8 * time.Second)
	var veoTask VideoTask
	for time.Now().Before(deadline2) {
		wPoll := httptest.NewRecorder()
		router.ServeHTTP(wPoll, httptest.NewRequest(http.MethodGet, "/v1/videos/tasks/"+veoAcc.TaskID, nil))
		_ = json.Unmarshal(wPoll.Body.Bytes(), &veoTask)
		if veoTask.Status == "SUCCEEDED" || veoTask.Status == "FAILED" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if veoTask.Status != "SUCCEEDED" {
		t.Fatalf("expected veo-3-flow task SUCCEEDED, got %+v", veoTask)
	}
}

func TestGeminiAdminAuthInfoExportAndChromeCDPEndpoints(t *testing.T) {
	tmpRoot := t.TempDir()
	prevPaths := config.ActiveRuntimePaths()
	config.SetRuntimePaths(config.RuntimePaths{WorkDir: tmpRoot, DataRoot: tmpRoot, Source: "test"})
	t.Cleanup(func() { config.SetRuntimePaths(prevPaths) })

	testDB, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { db.SetDB(nil) })
	db.SetDB(testDB)

	pool := accounts.NewPool(nil)
	proxyPool := proxy.NewPool([]string{"http://127.0.0.1:7890"})
	cfg := &config.Config{AdminToken: "adm-secret-gemini"}
	reg := provider.NewRegistry()
	cg := provider.NewChatGPTProvider(pool, proxyPool, cfg, nil)
	provider.RegisterDefaultProviders(reg, cg)

	gemAny, _ := reg.Get("gemini")
	gem := gemAny.(*provider.GeminiProvider)
	secretVal := "gemini_admin_secret_cookie_xyz"
	_, impErr := gem.ImportCredentials(provider.ImportRequest{
		CredentialType: "cookie",
		RawText:        "admin-gem@gmail.com----__Secure-1PSID=" + secretVal + "; SID=s1; SAPISID=sp1----http://127.0.0.1:7890----管理台号",
	})
	if impErr != nil {
		t.Fatalf("import failed: %v", impErr)
	}

	router := RegisterRouterWithDeps(RouterDeps{
		AccountPool: pool,
		ProxyPool:   proxyPool,
		Registry:    reg,
		Config:      cfg,
	})

	// 1. Unauthenticated get_cookie & chrome-profiles blocked by AdminToken
	wUnauth := httptest.NewRecorder()
	router.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/gemini/chrome-profiles", nil))
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without admin token, got %d", wUnauth.Code)
	}

	// 2. Authorized accounts list never leaks plaintext secret
	reqList := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/gemini/accounts", nil)
	reqList.Header.Set("X-Admin-Token", "adm-secret-gemini")
	wList := httptest.NewRecorder()
	router.ServeHTTP(wList, reqList)
	if wList.Code != http.StatusOK {
		t.Fatalf("expected 200 on list accounts, got %d: %s", wList.Code, wList.Body.String())
	}
	if strings.Contains(wList.Body.String(), secretVal) {
		t.Fatalf("accounts list leaked plaintext cookie: %s", wList.Body.String())
	}

	var listBody struct {
		Accounts []accounts.AccountSnapshot `json:"accounts"`
	}
	_ = json.Unmarshal(wList.Body.Bytes(), &listBody)
	if len(listBody.Accounts) != 1 || listBody.Accounts[0].CreatedAt == "" {
		t.Fatalf("unexpected accounts list payload: %+v", listBody)
	}
	acctID := listBody.Accounts[0].ID

	// 3. Explicit admin get_cookie returns plaintext + Cookie-Editor JSON
	reqCookie := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/gemini/accounts/"+acctID+"/action", strings.NewReader(`{"action":"get_cookie"}`))
	reqCookie.Header.Set("Content-Type", "application/json")
	reqCookie.Header.Set("X-Admin-Token", "adm-secret-gemini")
	wCookie := httptest.NewRecorder()
	router.ServeHTTP(wCookie, reqCookie)
	if wCookie.Code != http.StatusOK || !strings.Contains(wCookie.Body.String(), secretVal) || !strings.Contains(wCookie.Body.String(), "cookie_editor_json") {
		t.Fatalf("unexpected get_cookie response: %d %s", wCookie.Code, wCookie.Body.String())
	}

	// 4. Export endpoint supports gemini (redacted by default, plaintext with include_secrets=true)
	reqExpMasked := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/gemini/export?format=gemini_json&include_secrets=false", nil)
	reqExpMasked.Header.Set("X-Admin-Token", "adm-secret-gemini")
	wExpMasked := httptest.NewRecorder()
	router.ServeHTTP(wExpMasked, reqExpMasked)
	if wExpMasked.Code != http.StatusOK || wExpMasked.Header().Get("X-Secrets-Redacted") != "true" || strings.Contains(wExpMasked.Body.String(), secretVal) {
		t.Fatalf("unexpected masked gemini export: code=%d redacted=%q body=%s", wExpMasked.Code, wExpMasked.Header().Get("X-Secrets-Redacted"), wExpMasked.Body.String())
	}

	reqExpPlain := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/gemini/export?format=cookie_txt&include_secrets=true", nil)
	reqExpPlain.Header.Set("X-Admin-Token", "adm-secret-gemini")
	wExpPlain := httptest.NewRecorder()
	router.ServeHTTP(wExpPlain, reqExpPlain)
	if wExpPlain.Code != http.StatusOK || !strings.Contains(wExpPlain.Body.String(), secretVal) {
		t.Fatalf("unexpected plaintext gemini export: code=%d body=%s", wExpPlain.Code, wExpPlain.Body.String())
	}

	// 5. chrome-profiles, launch-debug-chrome & extract-cdp endpoints respond cleanly
	reqProf := httptest.NewRequest(http.MethodGet, "/admin/api/v1/providers/gemini/chrome-profiles", nil)
	reqProf.Header.Set("X-Admin-Token", "adm-secret-gemini")
	wProf := httptest.NewRecorder()
	router.ServeHTTP(wProf, reqProf)
	if wProf.Code != http.StatusOK ||
		!strings.Contains(wProf.Body.String(), "launch_command") ||
		!strings.Contains(wProf.Body.String(), "launch_command_powershell") ||
		strings.Contains(wProf.Body.String(), "%TEMP%") {
		t.Fatalf("unexpected chrome-profiles response: %d %s", wProf.Code, wProf.Body.String())
	}

	reqLaunchUnauth := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/gemini/launch-debug-chrome", strings.NewReader(`{}`))
	wLaunchUnauth := httptest.NewRecorder()
	router.ServeHTTP(wLaunchUnauth, reqLaunchUnauth)
	if wLaunchUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without admin token on launch-debug-chrome, got %d", wLaunchUnauth.Code)
	}

	mockCDPSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			_, _ = w.Write([]byte(`{"webSocketDebuggerUrl":"ws://127.0.0.1:9222/devtools/browser/handler-mock"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer mockCDPSrv.Close()
	mockPort, pErr := strconv.Atoi(strings.TrimPrefix(mockCDPSrv.URL, "http://127.0.0.1:"))
	if pErr != nil {
		t.Fatalf("parse mock CDP port failed: %v", pErr)
	}
	reqLaunch := httptest.NewRequest(
		http.MethodPost,
		"/admin/api/v1/providers/gemini/launch-debug-chrome",
		strings.NewReader(`{"port":`+strconv.Itoa(mockPort)+`}`),
	)
	reqLaunch.Header.Set("Content-Type", "application/json")
	reqLaunch.Header.Set("X-Admin-Token", "adm-secret-gemini")
	wLaunch := httptest.NewRecorder()
	router.ServeHTTP(wLaunch, reqLaunch)
	if wLaunch.Code != http.StatusOK ||
		!strings.Contains(wLaunch.Body.String(), `"ok":true`) ||
		!strings.Contains(wLaunch.Body.String(), `"already_running":true`) {
		t.Fatalf("unexpected launch-debug-chrome response: %d %s", wLaunch.Code, wLaunch.Body.String())
	}

	reqExtract := httptest.NewRequest(http.MethodPost, "/admin/api/v1/providers/gemini/extract-cdp", strings.NewReader(`{"debug_url":"http://127.0.0.1:1"}`))
	reqExtract.Header.Set("Content-Type", "application/json")
	reqExtract.Header.Set("X-Admin-Token", "adm-secret-gemini")
	wExtract := httptest.NewRecorder()
	router.ServeHTTP(wExtract, reqExtract)
	if wExtract.Code != http.StatusOK ||
		!strings.Contains(wExtract.Body.String(), `"ok":false`) ||
		!strings.Contains(wExtract.Body.String(), "launch_command") ||
		!strings.Contains(wExtract.Body.String(), "launch_command_powershell") {
		t.Fatalf("unexpected extract-cdp failure payload: %d %s", wExtract.Code, wExtract.Body.String())
	}
}
