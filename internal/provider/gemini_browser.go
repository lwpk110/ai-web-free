package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-web-free/internal/config"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

const (
	defaultGeminiAppURL  = "https://gemini.google.com/app"
	defaultGoogleFlowURL = "https://labs.google/fx/tools/flow"
)

func (p *GeminiProvider) executeBrowserLoginAction(id string) (map[string]interface{}, error) {
	p.loadFromDatabase()

	accountID := strings.TrimSpace(id)
	var proxyURL string
	var existing *geminiAccount

	p.mu.Lock()
	if accountID != "" && accountID != "current" {
		existing, _ = p.findAccountLocked(accountID)
		if existing != nil {
			accountID = existing.ID
			p.assignStickyProxyIfNeeded(existing)
			proxyURL = existing.Proxy
		}
	}
	if accountID == "" || accountID == "current" {
		accountID = newGeminiAccountID()
	}
	if proxyURL == "" && p.proxyPool != nil {
		if allocated := p.proxyPool.AllocateHealthy(nil); allocated != "" {
			proxyURL = allocated
		} else {
			proxyURL = p.proxyPool.Allocate()
		}
	}
	loginFn := p.browserLoginFn
	p.mu.Unlock()

	unlock := p.acquireBrowserLock(accountID)
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	var res geminiBrowserLoginResult
	var err error
	if loginFn != nil {
		res, err = loginFn(ctx, accountID, defaultGeminiAppURL, proxyURL)
	} else {
		res, err = launchGeminiBrowserLogin(ctx, accountID, defaultGeminiAppURL, proxyURL)
	}
	if err != nil {
		return map[string]interface{}{
			"id":    accountID,
			"ok":    false,
			"error": "Google 浏览器授权登录失败: " + err.Error(),
		}, nil
	}
	if res.AccountID == "" {
		res.AccountID = accountID
	}

	// 真实浏览器登录后立即补充探测 SNlM0e 与 Flow 权限，确保 profile_meta 一次完整
	if loginFn == nil && res.Cookie != "" {
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 15*time.Second)
		probeAcct := &geminiAccount{
			ID:         res.AccountID,
			Email:      res.Profile.Email,
			Cookie:     res.Cookie,
			Proxy:      proxyURL,
			TLSProfile: pickGeminiTLSProfile(res.AccountID),
			Tier:       res.Profile.Tier,
			ProfileDir: res.ProfileDir,
		}
		p.enrichGeminiProfileFromNetwork(probeCtx, probeAcct, &res.Profile)
		probeCancel()
	}

	// 若为已存在账号触发重登，立即回写更新凭据与 Profile 元数据
	if existing != nil {
		p.mu.Lock()
		if cur, _ := p.findAccountLocked(existing.ID); cur != nil {
			if res.Cookie != "" {
				cur.Cookie = res.Cookie
			}
			if res.Profile.Email != "" && !isPlaceholderGeminiEmail(res.Profile.Email) {
				cur.Email = res.Profile.Email
			}
			if res.Profile.AccountName != "" {
				cur.AccountName = res.Profile.AccountName
			}
			if res.Profile.Tier != "" {
				cur.Tier = res.Profile.Tier
			}
			if res.Profile.FlowAccess {
				cur.FlowAccess = true
			}
			if res.Profile.SNlM0eReady {
				cur.SNlM0eReady = true
				cur.SNlM0eSyncedAt = time.Now().UTC().Format(time.RFC3339)
			}
			if res.Profile.BLPresent {
				cur.BLPresent = true
			}
			if res.Profile.FSIDPresent {
				cur.FSIDPresent = true
			}
			if res.ProfileDir != "" {
				cur.ProfileDir = res.ProfileDir
			}
			if proxyURL != "" && cur.Proxy == "" {
				cur.Proxy = proxyURL
			}
			cur.Status = "active"
			cur.LastError = ""
			cur.LastChecked = time.Now()
			cur.ProfileMeta = buildGeminiProfileMeta("browser_login", cur)
			p.saveAccountToDB(cur)
			p.ensureModelsCacheLoaded()
			res.Profile.ProfileMeta = cur.ProfileMeta
		}
		p.mu.Unlock()
	}

	if res.Profile.ProfileMeta == "" {
		tempAcct := &geminiAccount{
			ID:             res.AccountID,
			Email:          res.Profile.Email,
			Cookie:         res.Cookie,
			Tier:           res.Profile.Tier,
			FlowAccess:     res.Profile.FlowAccess,
			ProfileDir:     res.ProfileDir,
			Proxy:          proxyURL,
			TLSProfile:     pickGeminiTLSProfile(res.AccountID),
			SNlM0eReady:    res.Profile.SNlM0eReady,
			BLPresent:      res.Profile.BLPresent,
			FSIDPresent:    res.Profile.FSIDPresent,
		}
		if tempAcct.SNlM0eReady {
			tempAcct.SNlM0eSyncedAt = time.Now().UTC().Format(time.RFC3339)
		}
		res.Profile.ProfileMeta = buildGeminiProfileMeta("browser_login", tempAcct)
	}

	out := map[string]interface{}{
		"ok":          true,
		"id":          res.AccountID,
		"target_id":   res.AccountID,
		"cookie":      res.Cookie,
		"count":       res.Count,
		"profile_dir": res.ProfileDir,
		"proxy":       proxyURL,
		"message":     fmt.Sprintf("已通过持久化浏览器捕获 %d 个 Google 会话 Cookie（含 HttpOnly）", res.Count),
	}
	if res.Profile.Email != "" {
		out["email"] = res.Profile.Email
	}
	if res.Profile.AccountName != "" {
		out["account_name"] = res.Profile.AccountName
	}
	if res.Profile.Tier != "" {
		out["tier"] = res.Profile.Tier
	}
	if res.Profile.FlowAccess {
		out["flow_access"] = true
	}
	if res.Profile.ProfileMeta != "" {
		out["profile_meta"] = res.Profile.ProfileMeta
	}
	return out, nil
}

func (p *GeminiProvider) openAccountWeb(id, targetURL string) (map[string]interface{}, error) {
	p.loadFromDatabase()
	p.mu.RLock()
	acct, _ := p.findAccountLocked(id)
	var acctCopy *geminiAccount
	if acct != nil {
		cp := *acct
		acctCopy = &cp
	}
	openFn := p.openBrowserFn
	p.mu.RUnlock()

	if acctCopy == nil {
		return nil, fmt.Errorf("未找到账号: %s", id)
	}
	if strings.TrimSpace(acctCopy.Cookie) == "" && strings.TrimSpace(acctCopy.ProfileDir) == "" {
		return map[string]interface{}{
			"id":     acctCopy.ID,
			"ok":     false,
			"status": "error",
			"error":  "账号尚未配置有效 Cookie 或本地浏览器 Profile，请先点击「授权浏览器登录」",
		}, nil
	}
	if strings.TrimSpace(targetURL) == "" {
		targetURL = defaultGeminiAppURL
	}

	unlock := p.acquireBrowserLock(acctCopy.ID)
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var openedURL string
	var err error
	if openFn != nil {
		openedURL, err = openFn(ctx, acctCopy, targetURL)
	} else {
		openedURL, err = launchGeminiAccountBrowserSession(ctx, acctCopy, targetURL)
	}
	if err != nil {
		return map[string]interface{}{
			"id":     acctCopy.ID,
			"ok":     false,
			"status": acctCopy.Status,
			"error":  "打开 Google 网页失败: " + err.Error(),
		}, nil
	}
	if strings.TrimSpace(openedURL) == "" {
		openedURL = targetURL
	}

	identity := acctCopy.Email
	if isPlaceholderGeminiEmail(identity) && acctCopy.AccountName != "" {
		identity = acctCopy.AccountName
	}
	if identity == "" {
		identity = acctCopy.ID
	}
	proxyHint := "直连"
	if strings.TrimSpace(acctCopy.Proxy) != "" {
		proxyHint = "粘性代理 " + strings.TrimSpace(acctCopy.Proxy)
	}

	return map[string]interface{}{
		"id":          acctCopy.ID,
		"ok":          true,
		"status":      acctCopy.Status,
		"url":         openedURL,
		"proxy_bound": strings.TrimSpace(acctCopy.Proxy) != "",
		"profile_dir": geminiProfileDir(acctCopy.ID),
		"message":     fmt.Sprintf("已为账号 %s 启动独立持久化 Chrome Profile 打开 %s（%s）", identity, openedURL, proxyHint),
	}, nil
}

func launchGeminiBrowserLogin(ctx context.Context, accountID, targetURL, proxyURL string) (geminiBrowserLoginResult, error) {
	chromePath, err := resolveChromeExecutable()
	if err != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("未检测到系统 Chrome 浏览器: %w", err)
	}
	if strings.TrimSpace(targetURL) == "" {
		targetURL = defaultGeminiAppURL
	}

	profileDir := geminiProfileDir(accountID)
	if err := os.MkdirAll(profileDir, 0755); err != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("创建持久化浏览器目录失败: %w", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("分配调试端口失败: %w", err)
	}
	debugPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	args := []string{
		fmt.Sprintf("--user-data-dir=%s", profileDir),
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-blink-features=AutomationControlled",
		"--new-window",
	}
	if strings.TrimSpace(proxyURL) != "" {
		args = append(args, fmt.Sprintf("--proxy-server=%s", strings.TrimSpace(proxyURL)))
	}
	args = append(args, targetURL)

	log.Printf("[gemini-login] launching visible chrome=%s port=%d profile=%s proxy_bound=%t", chromePath, debugPort, profileDir, strings.TrimSpace(proxyURL) != "")
	cleanupChrome, err := startVisibleChromeProcess(chromePath, args)
	if err != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("启动 Chrome 浏览器失败: %w", err)
	}
	defer cleanupChrome()

	wsURL, pageTargetID, err := waitChromeDebugWS(ctx, debugPort)
	if err != nil {
		return geminiBrowserLoginResult{}, err
	}

	allocCtx, allocCancel := remote.NewAllocator(context.Background(), wsURL)
	defer allocCancel()

	ctxOpts := []chromedp.ContextOption{}
	if pageTargetID != "" {
		ctxOpts = append(ctxOpts, chromedp.WithTargetID(target.ID(pageTargetID)))
	}
	bCtx, cancel := chromedp.NewContext(allocCtx, ctxOpts...)
	defer cancel()

	opCtx, opCancel := context.WithTimeout(bCtx, 3*time.Minute)
	defer opCancel()

	if _, err := chromedp.Run(opCtx, chromedp.Evaluate[string]("document.readyState")); err != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("连接 Chrome 调试会话失败: %w", err)
	}

	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-opCtx.Done():
			return geminiBrowserLoginResult{}, errors.New("等待 Google 登录超时或窗口已关闭")
		case <-ticker.C:
			cookieRes, cErr := chromedp.Call(opCtx, network.GetCookies, network.GetCookiesParams{
				URLs: []string{
					"https://gemini.google.com/",
					"https://accounts.google.com/",
					"https://labs.google/",
				},
			})
			if cErr != nil {
				continue
			}

			cookieStr, count := formatGoogleCookies(cookieRes.Cookies)
			if !hasValidGoogleSessionCookie(cookieStr) {
				continue
			}

			// 确认当前已跳回 gemini.google.com 或 labs.google 而非停留在登录表单
			curURL, _ := chromedp.Run(opCtx, chromedp.Location())
			if strings.Contains(curURL, "accounts.google.com/v3/signin") || strings.Contains(curURL, "ServiceLogin") {
				continue
			}

			// 稍微等待页面数据水合以提取邮箱、Tier 与 SNlM0e
			time.Sleep(1500 * time.Millisecond)
			if finalRes, fErr := chromedp.Call(opCtx, network.GetCookies, network.GetCookiesParams{
				URLs: []string{
					"https://gemini.google.com/",
					"https://accounts.google.com/",
					"https://labs.google/",
				},
			}); fErr == nil && len(finalRes.Cookies) > 0 {
				if s, cnt := formatGoogleCookies(finalRes.Cookies); cnt > 0 && hasValidGoogleSessionCookie(s) {
					cookieStr, count = s, cnt
				}
			}

			profile := extractGeminiProfileFromPage(opCtx, cookieStr)
			tempAcct := &geminiAccount{
				ID:         accountID,
				Tier:       profile.Tier,
				FlowAccess: profile.FlowAccess,
				ProfileDir: profileDir,
				Proxy:      proxyURL,
				TLSProfile: pickGeminiTLSProfile(accountID),
			}
			profile.ProfileMeta = buildGeminiProfileMeta("browser_login", tempAcct)

			return geminiBrowserLoginResult{
				AccountID:  accountID,
				Cookie:     cookieStr,
				Count:      count,
				Profile:    profile,
				ProfileDir: profileDir,
			}, nil
		}
	}
}

func launchGeminiAccountBrowserSession(ctx context.Context, acct *geminiAccount, targetURL string) (string, error) {
	chromePath, err := resolveChromeExecutable()
	if err != nil {
		return "", fmt.Errorf("未检测到系统 Chrome 浏览器: %w", err)
	}
	if strings.TrimSpace(targetURL) == "" {
		targetURL = defaultGeminiAppURL
	}

	profileDir := geminiProfileDir(acct.ID)
	if err := os.MkdirAll(profileDir, 0755); err != nil {
		return "", fmt.Errorf("创建持久化浏览器目录失败: %w", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("分配调试端口失败: %w", err)
	}
	debugPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	args := []string{
		fmt.Sprintf("--user-data-dir=%s", profileDir),
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-blink-features=AutomationControlled",
		"--new-window",
	}
	if proxyURL := strings.TrimSpace(acct.Proxy); proxyURL != "" {
		args = append(args, fmt.Sprintf("--proxy-server=%s", proxyURL))
	}
	args = append(args, "about:blank")

	log.Printf("[gemini-open-web] launching visible chrome=%s port=%d account=%s profile=%s proxy_bound=%t", chromePath, debugPort, acct.ID, profileDir, strings.TrimSpace(acct.Proxy) != "")
	waitFn, killFn, err := startPersistentVisibleChromeProcess(chromePath, args)
	if err != nil {
		return "", fmt.Errorf("启动 Chrome 浏览器失败: %w", err)
	}
	abortLaunch := func() {
		killFn()
		waitFn()
	}

	wsURL, pageTargetID, err := waitChromeDebugWS(ctx, debugPort)
	if err != nil {
		abortLaunch()
		return "", err
	}

	allocCtx, allocCancel := remote.NewAllocator(context.Background(), wsURL)
	defer allocCancel()

	ctxOpts := []chromedp.ContextOption{chromedp.WithDetachOnCancel()}
	if pageTargetID != "" {
		ctxOpts = append(ctxOpts, chromedp.WithTargetID(target.ID(pageTargetID)))
	}
	bCtx, cancel := chromedp.NewContext(allocCtx, ctxOpts...)
	defer cancel()

	opCtx, opCancel := context.WithTimeout(bCtx, 30*time.Second)
	defer opCancel()

	if _, err := chromedp.Run(opCtx, chromedp.Evaluate[string]("document.readyState")); err != nil {
		abortLaunch()
		return "", fmt.Errorf("连接 Chrome 调试会话失败: %w", err)
	}

	// 若持久化 Profile 尚未持有有效 Google Cookie 且数据库有 Cookie，则注入之
	if strings.TrimSpace(acct.Cookie) != "" {
		cookieRes, cErr := chromedp.Call(opCtx, network.GetCookies, network.GetCookiesParams{
			URLs: []string{"https://gemini.google.com/", "https://labs.google/", "https://accounts.google.com/"},
		})
		existingStr := ""
		if cErr == nil {
			existingStr, _ = formatGoogleCookies(cookieRes.Cookies)
		}
		if !hasValidGoogleSessionCookie(existingStr) {
			injectGoogleCookiesToCDP(opCtx, acct.Cookie)
		}
	}

	if _, err := chromedp.Run(opCtx, chromedp.Navigate(targetURL)); err != nil {
		abortLaunch()
		return "", fmt.Errorf("打开 Google 网页失败: %w", err)
	}

	// 持久化 Profile 目录保留在磁盘，仅回收进程句柄
	go func() {
		waitFn()
	}()

	return targetURL, nil
}

func formatGoogleCookies(cookies []*network.Cookie) (string, int) {
	seen := make(map[string]string)
	var order []string
	for _, c := range cookies {
		if c == nil || c.Name == "" || c.Value == "" {
			continue
		}
		if _, ok := seen[c.Name]; !ok {
			order = append(order, c.Name)
		}
		seen[c.Name] = c.Value
	}
	parts := make([]string, 0, len(order))
	for _, n := range order {
		parts = append(parts, n+"="+seen[n])
	}
	return strings.Join(parts, "; "), len(parts)
}

func injectGoogleCookiesToCDP(ctx context.Context, cookieStr string) {
	m := parseCookieMap(cookieStr)
	for name, val := range m {
		if name == "" || val == "" {
			continue
		}
		isSecure := true
		targetDomains := []string{".google.com"}
		if strings.Contains(name, "next-auth") {
			targetDomains = []string{"labs.google"}
		}
		for _, dom := range targetDomains {
			baseURL := "https://gemini.google.com/"
			if dom == "labs.google" {
				baseURL = "https://labs.google/"
			}
			params := network.SetCookieParams{
				Name:   name,
				Value:  val,
				URL:    baseURL,
				Path:   "/",
				Secure: &isSecure,
			}
			if !strings.HasPrefix(name, "__Host-") {
				params.Domain = dom
			}
			_, _ = chromedp.Call(ctx, network.SetCookie, params)
		}
	}
}

func extractGeminiProfileFromPage(ctx context.Context, cookieStr string) geminiProfileInfo {
	var info geminiProfileInfo
	info.Cookie = cookieStr
	info.Tier = "free"

	const js = `(() => {
		const emailRe = /[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}/;
		let email = '';
		let accountName = '';
		let tier = 'free';
		const btns = document.querySelectorAll('a[aria-label*="Google"], button[aria-label*="Google"], [aria-label*="@"]');
		for (const el of btns) {
			const lbl = (el.getAttribute('aria-label') || '').trim();
			const m = lbl.match(emailRe);
			if (m) {
				email = m[0];
				const parts = lbl.split(/[:：\n(]/);
				if (parts.length > 0 && !parts[0].includes('@') && parts[0].trim().length <= 48) {
					accountName = parts[0].trim();
				}
				break;
			}
		}
		const bodyText = (document.body ? document.body.innerText : '') || '';
		if (/gemini\s*ultra|ai\s*ultra/i.test(bodyText)) {
			tier = 'ultra';
		} else if (/gemini\s*advanced|ai\s*pro|google\s*one\s*ai/i.test(bodyText)) {
			tier = 'pro';
		}
		const wiz = (typeof window.WIZ_global_data === 'object' && window.WIZ_global_data) ? window.WIZ_global_data : {};
		const html = (document.documentElement && document.documentElement.innerHTML) ? document.documentElement.innerHTML : '';
		const snlm0eReady = Boolean(wiz.SNlM0e) || /"SNlM0e"\s*:\s*"[^"]+"/.test(html);
		const blPresent = Boolean(wiz.cfb2h) || /"cfb2h"\s*:\s*"[^"]+"/.test(html);
		const fsidPresent = Boolean(wiz.FdrFJe) || /"FdrFJe"\s*:\s*"[^"]+"/.test(html);
		return JSON.stringify({
			email,
			account_name: accountName,
			tier,
			snlm0e_ready: snlm0eReady,
			bl_present: blPresent,
			fsid_present: fsidPresent,
		});
	})()`

	if raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](js)); err == nil && raw != "" {
		var parsed struct {
			Email       string `json:"email"`
			AccountName string `json:"account_name"`
			Tier        string `json:"tier"`
			SNlM0eReady bool   `json:"snlm0e_ready"`
			BLPresent   bool   `json:"bl_present"`
			FSIDPresent bool   `json:"fsid_present"`
		}
		if json.Unmarshal([]byte(raw), &parsed) == nil {
			info.Email = strings.TrimSpace(parsed.Email)
			info.AccountName = strings.TrimSpace(parsed.AccountName)
			if parsed.Tier != "" {
				info.Tier = parsed.Tier
			}
			info.SNlM0eReady = parsed.SNlM0eReady
			info.BLPresent = parsed.BLPresent
			info.FSIDPresent = parsed.FSIDPresent
		}
	}
	return info
}

func acquireFlowRecaptchaViaCDP(ctx context.Context, acct *geminiAccount, flowURL, siteKey, action string) (string, error) {
	chromePath, err := resolveChromeExecutable()
	if err != nil {
		return "", fmt.Errorf("未检测到系统 Chrome 浏览器以执行 Flow reCAPTCHA Enterprise: %w", err)
	}
	if strings.TrimSpace(flowURL) == "" {
		flowURL = defaultGoogleFlowURL
	}
	if strings.TrimSpace(action) == "" {
		action = "FLOW_GENERATION"
	}

	profileDir := geminiProfileDir(acct.ID)
	tempProfile := false
	if _, statErr := os.Stat(profileDir); statErr != nil {
		tmpDir, mkErr := os.MkdirTemp("", "ai-web-free-flow-rc-*")
		if mkErr != nil {
			return "", mkErr
		}
		profileDir = tmpDir
		tempProfile = true
	}
	if tempProfile {
		defer os.RemoveAll(profileDir)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chromePath),
		chromedp.Flag("user-data-dir", profileDir),
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("headless", "new"),
		chromedp.WindowSize(1280, 800),
	)
	if strings.TrimSpace(acct.Proxy) != "" {
		opts = append(opts, chromedp.ProxyServer(strings.TrimSpace(acct.Proxy)))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(ctx, opts...)
	defer allocCancel()

	bCtx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	if strings.TrimSpace(acct.Cookie) != "" && tempProfile {
		if _, err := chromedp.Run(bCtx, chromedp.Navigate("https://labs.google/")); err == nil {
			injectGoogleCookiesToCDP(bCtx, acct.Cookie)
		}
	}

	if _, err := chromedp.Run(bCtx, chromedp.Navigate(flowURL)); err != nil {
		return "", fmt.Errorf("加载 Flow 页面获取 reCAPTCHA 失败: %w", err)
	}

	// 等待 grecaptcha.enterprise 就绪并执行
	siteKeyJSON, _ := json.Marshal(siteKey)
	actionJSON, _ := json.Marshal(action)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		evalJS := fmt.Sprintf(`(async () => {
			const g = window.grecaptcha && (window.grecaptcha.enterprise || window.grecaptcha);
			if (!g || typeof g.execute !== 'function') return '';
			let sk = %s;
			if (!sk) {
				const s = Array.from(document.querySelectorAll('script[src*="recaptcha"]')).map(x => x.src).join(' ');
				const m = s.match(/render=([A-Za-z0-9_-]{20,})/);
				if (m) sk = m[1];
			}
			if (!sk) return '';
			return await new Promise((resolve) => {
				try {
					g.ready(() => {
						g.execute(sk, { action: %s }).then(tok => resolve(tok || '')).catch(() => resolve(''));
					});
				} catch (_) { resolve(''); }
			});
		})()`, string(siteKeyJSON), string(actionJSON))

		token, runErr := chromedp.Run(bCtx, chromedp.Evaluate[string](evalJS, chromedp.EvalAwaitPromise))
		if runErr == nil && strings.TrimSpace(token) != "" {
			return strings.TrimSpace(token), nil
		}
		// Wait briefly and retry
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(1 * time.Second):
		}
	}
	return "", errors.New("未能在 labs.google/fx/tools/flow 页面获取 reCAPTCHA Enterprise token")
}

func syncGeminiProfileViaCDP(ctx context.Context, acct *geminiAccount) (geminiProfileInfo, error) {
	chromePath, err := resolveChromeExecutable()
	if err != nil {
		return geminiProfileInfo{}, fmt.Errorf("未检测到系统 Chrome 浏览器: %w", err)
	}

	profileDir := geminiProfileDir(acct.ID)
	tempProfile := false
	if _, statErr := os.Stat(profileDir); statErr != nil {
		tmpDir, mkErr := os.MkdirTemp("", "ai-web-free-gemini-sync-*")
		if mkErr != nil {
			return geminiProfileInfo{}, mkErr
		}
		profileDir = tmpDir
		tempProfile = true
		defer os.RemoveAll(profileDir)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chromePath),
		chromedp.Flag("user-data-dir", profileDir),
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("headless", "new"),
		chromedp.WindowSize(1280, 800),
	)
	if strings.TrimSpace(acct.Proxy) != "" {
		opts = append(opts, chromedp.ProxyServer(strings.TrimSpace(acct.Proxy)))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(ctx, opts...)
	defer allocCancel()

	bCtx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	if strings.TrimSpace(acct.Cookie) != "" && tempProfile {
		_, _ = chromedp.Run(bCtx, chromedp.Navigate("https://gemini.google.com/"))
		injectGoogleCookiesToCDP(bCtx, acct.Cookie)
	}
	if _, err := chromedp.Run(bCtx, chromedp.Navigate(defaultGeminiAppURL)); err != nil {
		return geminiProfileInfo{}, fmt.Errorf("加载 Gemini 页面失败: %w", err)
	}
	time.Sleep(2 * time.Second)

	curURL, _ := chromedp.Run(bCtx, chromedp.Location())
	if u, pErr := url.Parse(curURL); pErr == nil && strings.Contains(strings.ToLower(u.Host), "accounts.google.com") {
		return geminiProfileInfo{}, errors.New("Google 会话已过期（跳转至登录页），请重新执行授权浏览器登录")
	}

	cookieRes, cErr := chromedp.Call(bCtx, network.GetCookies, network.GetCookiesParams{
		URLs: []string{"https://gemini.google.com/", "https://accounts.google.com/", "https://labs.google/"},
	})
	cookieStr := acct.Cookie
	if cErr == nil && len(cookieRes.Cookies) > 0 {
		if s, _ := formatGoogleCookies(cookieRes.Cookies); hasValidGoogleSessionCookie(s) {
			cookieStr = mergeCookieStrings(acct.Cookie, s)
		}
	}

	info := extractGeminiProfileFromPage(bCtx, cookieStr)
	return info, nil
}

// GeminiCDPExtractRequest 描述从本机已登录 Chrome 调试端口或指定 Profile 目录提取 Gemini 认证信息的请求参数。
type GeminiCDPExtractRequest struct {
	DebugURL    string `json:"debug_url,omitempty"`
	Browser     string `json:"browser,omitempty"`
	UserDataDir string `json:"user_data_dir,omitempty"`
	ProfileDir  string `json:"profile_dir,omitempty"`
	TargetID    string `json:"target_id,omitempty"`
	Remark      string `json:"remark,omitempty"`
}

// GeminiLaunchDebugChromeRequest 描述后台一键拉起带远程调试端口 Chrome 窗口的参数。
type GeminiLaunchDebugChromeRequest struct {
	Browser     string `json:"browser,omitempty"`
	Port        int    `json:"port,omitempty"`
	TargetURL   string `json:"target_url,omitempty"`
	UserDataDir string `json:"user_data_dir,omitempty"`
	Proxy       string `json:"proxy,omitempty"`
	TargetID    string `json:"target_id,omitempty"`
}

func probeChromeDebugEndpoint(ctx context.Context, debugURL string) bool {
	httpBase, _, err := normalizeChromeDebugURL(debugURL)
	if err != nil || httpBase == "" {
		return false
	}
	client := &http.Client{Timeout: 800 * time.Millisecond}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(httpBase, "/")+"/json/version", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	var ver struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if json.NewDecoder(resp.Body).Decode(&ver) != nil {
		return false
	}
	return strings.TrimSpace(ver.WebSocketDebuggerURL) != ""
}

func launchVisibleDebugChromeAndWaitReady(ctx context.Context, exePath string, args []string, port int) error {
	waitFn, killFn, err := startPersistentVisibleChromeProcess(exePath, args)
	if err != nil {
		return fmt.Errorf("启动调试 Chrome 浏览器失败: %w", err)
	}
	go waitFn()

	waitCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if _, _, wsErr := waitChromeDebugWS(waitCtx, port); wsErr != nil {
		killFn()
		return wsErr
	}
	return nil
}

// LaunchDebugChrome 后台拉起一个独立 user-data-dir 且开启远程调试端口的可见 Chrome/Edge 窗口，
// 若目标调试端口已就绪则直接复用并返回，避免用户手动复制命令行或误贴至地址栏。
func (p *GeminiProvider) LaunchDebugChrome(req GeminiLaunchDebugChromeRequest) (map[string]interface{}, error) {
	port := req.Port
	if port == 0 {
		port = 9222
	}
	if port < 1 || port > 65535 {
		return map[string]interface{}{
			"ok":    false,
			"error": "调试端口必须在 1 到 65535 之间",
		}, nil
	}

	debugURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	targetURL := strings.TrimSpace(req.TargetURL)
	if targetURL == "" {
		targetURL = defaultGeminiAppURL
	}
	userDataDir := strings.TrimSpace(req.UserDataDir)
	if userDataDir == "" {
		userDataDir = config.ActiveRuntimePaths().ResolvePath(
			filepath.Join("data", "browser_profiles", "gemini", fmt.Sprintf("_debug_%d", port)),
		)
	}

	proxyURL := strings.TrimSpace(req.Proxy)
	if proxyURL == "" {
		if tid := strings.TrimSpace(req.TargetID); tid != "" && tid != "current" {
			p.loadFromDatabase()
			p.mu.RLock()
			if acct, _ := p.findAccountLocked(tid); acct != nil {
				proxyURL = strings.TrimSpace(acct.Proxy)
			}
			p.mu.RUnlock()
		}
	}

	p.mu.RLock()
	probeFn := p.probeDebugPortFn
	findExeFn := p.findBrowserExeFn
	startFn := p.startDebugBrowserFn
	p.mu.RUnlock()

	if probeFn == nil {
		probeFn = probeChromeDebugEndpoint
	}
	if findExeFn == nil {
		findExeFn = FindBrowserExecutable
	}
	if startFn == nil {
		startFn = launchVisibleDebugChromeAndWaitReady
	}

	probeCtx, probeCancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	alreadyRunning := probeFn(probeCtx, debugURL)
	probeCancel()
	if alreadyRunning {
		return map[string]interface{}{
			"ok":              true,
			"debug_url":       debugURL,
			"port":            port,
			"user_data_dir":   userDataDir,
			"already_running": true,
			"message":         fmt.Sprintf("检测到本机调试端口 %d 已就绪，请在已打开的 Chrome 窗口登录 Gemini 后点击「连接调试端口并入池」", port),
		}, nil
	}

	cmds := BuildChromeDebugLaunchCommands(req.Browser, "")
	exePath, err := findExeFn(req.Browser)
	if err != nil || strings.TrimSpace(exePath) == "" {
		errMsg := "未检测到系统 Chrome/Edge 浏览器"
		if err != nil {
			errMsg = fmt.Sprintf("未检测到系统 Chrome/Edge 浏览器: %v", err)
		}
		return map[string]interface{}{
			"ok":                        false,
			"error":                     errMsg,
			"launch_command":            cmds.CMD,
			"launch_command_powershell": cmds.PowerShell,
			"hint":                      "可在 PowerShell / CMD / Win+R 运行框手动执行下方命令启动调试浏览器（切勿粘贴到 Chrome 地址栏）。",
		}, nil
	}

	if mkErr := os.MkdirAll(userDataDir, 0755); mkErr != nil {
		return map[string]interface{}{
			"ok":                        false,
			"error":                     fmt.Sprintf("创建调试浏览器配置目录失败: %v", mkErr),
			"launch_command":            cmds.CMD,
			"launch_command_powershell": cmds.PowerShell,
		}, nil
	}

	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		fmt.Sprintf("--user-data-dir=%s", userDataDir),
		"--no-first-run",
		"--no-default-browser-check",
		"--new-window",
	}
	if proxyURL != "" {
		args = append(args, fmt.Sprintf("--proxy-server=%s", proxyURL))
	}
	args = append(args, targetURL)

	log.Printf("[gemini-debug-launch] starting browser=%s port=%d user_data_dir=%s proxy_bound=%t", exePath, port, userDataDir, proxyURL != "")
	launchCtx, launchCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer launchCancel()
	if err := startFn(launchCtx, exePath, args, port); err != nil {
		return map[string]interface{}{
			"ok":                        false,
			"error":                     err.Error(),
			"launch_command":            cmds.CMD,
			"launch_command_powershell": cmds.PowerShell,
			"hint":                      "若后台拉起失败，请复制下方命令在 PowerShell / CMD / Win+R 运行框执行（切勿粘贴到 Chrome 地址栏）。",
		}, nil
	}

	return map[string]interface{}{
		"ok":              true,
		"debug_url":       debugURL,
		"port":            port,
		"user_data_dir":   userDataDir,
		"already_running": false,
		"message":         fmt.Sprintf("已启动独立调试 Chrome 窗口（端口 %d），请在新窗口登录 gemini.google.com 后点击「连接调试端口并入池」", port),
	}, nil
}

// ListChromeProfiles 列出本机 Chrome / Edge 中可用的 Profile（不解密磁盘 Cookies）。
func (p *GeminiProvider) ListChromeProfiles() []LocalChromeProfile {
	p.mu.RLock()
	fn := p.listChromeProfilesFn
	p.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return ListLocalChromeProfiles()
}

func (p *GeminiProvider) enrichGeminiProfileFromNetwork(ctx context.Context, acct *geminiAccount, prof *geminiProfileInfo) {
	if acct == nil || prof == nil || strings.TrimSpace(acct.Cookie) == "" {
		return
	}
	if pg, _, err := p.fetchGeminiPageContext(ctx, acct); err == nil {
		if pg.SNlM0e != "" {
			prof.SNlM0eReady = true
		}
		if pg.BL != "" {
			prof.BLPresent = true
		}
		if pg.FSID != "" {
			prof.FSIDPresent = true
		}
		if pg.Tier != "" {
			prof.Tier = pg.Tier
		}
		if pg.Email != "" && isPlaceholderGeminiEmail(prof.Email) {
			prof.Email = pg.Email
		}
	}
	if flowSess, fErr := p.fetchFlowSession(ctx, acct); fErr == nil && flowSess.AccessToken != "" {
		prof.FlowAccess = true
		if flowSess.UserEmail != "" && isPlaceholderGeminiEmail(prof.Email) {
			prof.Email = flowSess.UserEmail
		}
		if flowSess.UserName != "" && prof.AccountName == "" {
			prof.AccountName = flowSess.UserName
		}
	}
}

func (p *GeminiProvider) executeExtractChromeAction(id string) (map[string]interface{}, error) {
	targetID := strings.TrimSpace(id)
	if targetID == "" || targetID == "current" {
		targetID = ""
	}
	return p.ExtractFromChromeCDP(GeminiCDPExtractRequest{
		DebugURL: "http://127.0.0.1:9222",
		TargetID: targetID,
	})
}

// ExtractFromChromeCDP 通过本机 Chrome 远程调试端口或选定的 Chrome/Edge Profile 启动 CDP 会话，
// 绕过 Windows v20 App-Bound SQLite 加密直接提取完整 Google Cookie（含 HttpOnly），
// 探测 Tier/Flow/SNlM0e 并建立/更新带独立持久化 Profile 与粘性代理的 Gemini 号池账号。
func (p *GeminiProvider) ExtractFromChromeCDP(req GeminiCDPExtractRequest) (map[string]interface{}, error) {
	remark, rErr := normalizeAccountRemark(req.Remark)
	if rErr != nil {
		return map[string]interface{}{
			"ok":    false,
			"error": rErr.Error(),
		}, nil
	}

	useProfileMode := strings.TrimSpace(req.UserDataDir) != "" && strings.TrimSpace(req.DebugURL) == ""
	debugURL := strings.TrimSpace(req.DebugURL)
	if !useProfileMode && debugURL == "" {
		debugURL = "http://127.0.0.1:9222"
	}

	p.loadFromDatabase()
	p.mu.RLock()
	extractCDPFn := p.extractCDPFn
	extractProfileFn := p.extractProfileCDPFn
	hasCustomClient := p.httpClientFn != nil
	p.mu.RUnlock()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var res geminiBrowserLoginResult
	var err error
	source := "cdp_debug_port"
	if useProfileMode {
		source = "chrome_profile_cdp"
		if extractProfileFn != nil {
			res, err = extractProfileFn(ctx, req.Browser, req.UserDataDir, req.ProfileDir)
		} else {
			res, err = extractFromLocalChromeProfile(ctx, req.Browser, req.UserDataDir, req.ProfileDir)
		}
	} else {
		if extractCDPFn != nil {
			res, err = extractCDPFn(ctx, debugURL)
		} else {
			res, err = extractFromChromeDebugPort(ctx, debugURL)
		}
	}

	if err != nil {
		cmds := BuildChromeDebugLaunchCommands(req.Browser, req.ProfileDir)
		return map[string]interface{}{
			"ok":                        false,
			"error":                     err.Error(),
			"launch_command":            cmds.CMD,
			"launch_command_powershell": cmds.PowerShell,
			"hint":                      "若本机 Chrome 已开启或 Chrome 136+ 拦截默认 User Data 调试端口，可点击「一键后台拉起调试浏览器」，或在 PowerShell / CMD / Win+R 运行框执行下方命令（切勿粘贴到 Chrome 地址栏）并登录 Gemini 后再提取。",
		}, nil
	}

	if !hasValidGoogleSessionCookie(res.Cookie) {
		return map[string]interface{}{
			"ok":    false,
			"error": "已连接 Chrome，但未检测到有效的 Google/Gemini 登录 Cookie（缺少 __Secure-1PSID / SID+SAPISID）。请先在对应浏览器窗口登录 gemini.google.com 后重试。",
		}, nil
	}

	p.mu.Lock()
	var matched *geminiAccount
	if tid := strings.TrimSpace(req.TargetID); tid != "" {
		matched, _ = p.findAccountLocked(tid)
	}
	if matched == nil && strings.TrimSpace(res.Profile.Email) != "" && !isPlaceholderGeminiEmail(res.Profile.Email) {
		matched, _ = p.findAccountLocked(res.Profile.Email)
	}

	var acct *geminiAccount
	created := false
	if matched != nil {
		acct = matched
	} else {
		acctID := strings.TrimSpace(req.TargetID)
		if acctID == "" || acctID == "current" {
			acctID = newGeminiAccountID()
		}
		email := strings.TrimSpace(res.Profile.Email)
		if email == "" {
			email = nextPlaceholderGeminiEmail(p.accounts)
		}
		acct = &geminiAccount{
			ID:         acctID,
			Email:      email,
			TLSProfile: pickGeminiTLSProfile(acctID),
			Status:     "active",
			CreatedAt:  time.Now(),
		}
		p.accounts = append(p.accounts, acct)
		created = true
	}

	acct.Cookie = mergeCookieStrings(acct.Cookie, res.Cookie)
	if res.Profile.Email != "" && !isPlaceholderGeminiEmail(res.Profile.Email) && isPlaceholderGeminiEmail(acct.Email) {
		acct.Email = res.Profile.Email
	} else if res.Profile.Email != "" && !isPlaceholderGeminiEmail(res.Profile.Email) {
		acct.Email = res.Profile.Email
	}
	if res.Profile.AccountName != "" {
		acct.AccountName = res.Profile.AccountName
	}
	if res.Profile.Tier != "" {
		acct.Tier = res.Profile.Tier
	}
	if res.Profile.FlowAccess {
		acct.FlowAccess = true
	}
	if res.Profile.SNlM0eReady {
		acct.SNlM0eReady = true
		acct.SNlM0eSyncedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if res.Profile.BLPresent {
		acct.BLPresent = true
	}
	if res.Profile.FSIDPresent {
		acct.FSIDPresent = true
	}
	if remark != "" {
		acct.Remark = remark
	}
	p.assignStickyProxyIfNeeded(acct)
	acct.Status = "active"
	acct.LastError = ""
	acct.CooldownUntil = time.Time{}
	acct.ImageCooldownUntil = time.Time{}
	acct.LastChecked = time.Now()
	acctCopy := *acct
	p.mu.Unlock()

	// 在真实提取场景或注入了 mock httpClient 时补充探测 Tier / Flow / SNlM0e
	if (extractCDPFn == nil && extractProfileFn == nil) || hasCustomClient {
		netCtx, netCancel := context.WithTimeout(context.Background(), 12*time.Second)
		prof := res.Profile
		p.enrichGeminiProfileFromNetwork(netCtx, &acctCopy, &prof)
		netCancel()

		p.mu.Lock()
		if cur, _ := p.findAccountLocked(acctCopy.ID); cur != nil {
			if prof.Email != "" && !isPlaceholderGeminiEmail(prof.Email) && isPlaceholderGeminiEmail(cur.Email) {
				cur.Email = prof.Email
			}
			if prof.AccountName != "" && cur.AccountName == "" {
				cur.AccountName = prof.AccountName
			}
			if prof.Tier != "" {
				cur.Tier = prof.Tier
			}
			if prof.FlowAccess {
				cur.FlowAccess = true
			}
			if prof.SNlM0eReady {
				cur.SNlM0eReady = true
				cur.SNlM0eSyncedAt = time.Now().UTC().Format(time.RFC3339)
			}
			if prof.BLPresent {
				cur.BLPresent = true
			}
			if prof.FSIDPresent {
				cur.FSIDPresent = true
			}
			acctCopy = *cur
		}
		p.mu.Unlock()
	}

	// 将提取到的 Cookie 写入该账号独立的持久化 Chrome Profile 目录，确保后续 open_web/open_flow/reCAPTCHA 独立隔离运行
	if extractCDPFn == nil && extractProfileFn == nil {
		seedCtx, seedCancel := context.WithTimeout(context.Background(), 20*time.Second)
		if seededDir, seedErr := seedGeminiIsolatedProfile(seedCtx, acctCopy.ID, acctCopy.Proxy, acctCopy.Cookie); seedErr == nil && seededDir != "" {
			acctCopy.ProfileDir = seededDir
		}
		seedCancel()
	}

	p.mu.Lock()
	if cur, _ := p.findAccountLocked(acctCopy.ID); cur != nil {
		if acctCopy.ProfileDir != "" {
			cur.ProfileDir = acctCopy.ProfileDir
		}
		cur.ProfileMeta = buildGeminiProfileMeta(source, cur)
		p.saveAccountToDB(cur)
		p.ensureModelsCacheLoaded()
		acctCopy = *cur
	}
	p.mu.Unlock()

	actionLabel := "已更新现有账号"
	if created {
		actionLabel = "已导入新账号"
	}
	return map[string]interface{}{
		"ok":            true,
		"id":            acctCopy.ID,
		"target_id":     acctCopy.ID,
		"created":       created,
		"email":         acctCopy.Email,
		"account_name":  acctCopy.AccountName,
		"plan_type":     geminiPlanTypeLabel(&acctCopy),
		"tier":          acctCopy.Tier,
		"flow_access":   acctCopy.FlowAccess,
		"proxy":         acctCopy.Proxy,
		"tls_profile":   acctCopy.TLSProfile,
		"profile_dir":   acctCopy.ProfileDir,
		"profile_meta":  acctCopy.ProfileMeta,
		"token_preview": maskCookiePreview(acctCopy.Cookie),
		"count":         res.Count,
		"message":       fmt.Sprintf("通过本机 Chrome CDP 捕获 %d 个 Google Cookie，%s %s", res.Count, actionLabel, acctCopy.Email),
	}, nil
}

func normalizeChromeDebugURL(raw string) (httpBase string, wsDirect string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "http://127.0.0.1:9222", "", nil
	}
	if strings.HasPrefix(trimmed, "ws://") || strings.HasPrefix(trimmed, "wss://") {
		return "", trimmed, nil
	}
	if !strings.Contains(trimmed, "://") {
		if strings.HasPrefix(trimmed, ":") {
			trimmed = "127.0.0.1" + trimmed
		} else if isDigitsOnly(trimmed) {
			trimmed = "127.0.0.1:" + trimmed
		}
		trimmed = "http://" + trimmed
	}
	u, parseErr := url.Parse(trimmed)
	if parseErr != nil || u.Host == "" {
		return "", "", fmt.Errorf("无效的 Chrome 调试地址: %s", raw)
	}
	u.Path = ""
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/"), "", nil
}

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func fetchChromeDebugTargets(ctx context.Context, httpBase string) (wsURL string, geminiTabID string, err error) {
	client := &http.Client{Timeout: 3 * time.Second}

	verReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(httpBase, "/")+"/json/version", nil)
	if err != nil {
		return "", "", err
	}
	verResp, err := client.Do(verReq)
	if err != nil {
		return "", "", fmt.Errorf("无法连接 Chrome 调试端口 %s（请确认 Chrome 已带 --remote-debugging-port 启动）: %w", httpBase, err)
	}
	var ver struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	_ = json.NewDecoder(verResp.Body).Decode(&ver)
	_ = verResp.Body.Close()
	wsURL = strings.TrimSpace(ver.WebSocketDebuggerURL)
	if wsURL == "" {
		return "", "", fmt.Errorf("Chrome 调试端口 %s 未返回 webSocketDebuggerUrl", httpBase)
	}

	listReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(httpBase, "/")+"/json/list", nil)
	if err == nil {
		if listResp, lErr := client.Do(listReq); lErr == nil {
			var tabs []struct {
				ID   string `json:"id"`
				Type string `json:"type"`
				URL  string `json:"url"`
			}
			if json.NewDecoder(listResp.Body).Decode(&tabs) == nil {
				for _, t := range tabs {
					if t.Type == "page" && strings.Contains(strings.ToLower(t.URL), "gemini.google.com") {
						geminiTabID = strings.TrimSpace(t.ID)
						break
					}
				}
			}
			_ = listResp.Body.Close()
		}
	}
	return wsURL, geminiTabID, nil
}

func extractFromChromeDebugPort(ctx context.Context, debugURL string) (geminiBrowserLoginResult, error) {
	httpBase, wsDirect, err := normalizeChromeDebugURL(debugURL)
	if err != nil {
		return geminiBrowserLoginResult{}, err
	}

	wsURL := wsDirect
	var geminiTabID string
	if wsURL == "" {
		wsURL, geminiTabID, err = fetchChromeDebugTargets(ctx, httpBase)
		if err != nil {
			return geminiBrowserLoginResult{}, err
		}
	}

	allocCtx, allocCancel := remote.NewAllocator(ctx, wsURL)
	defer allocCancel()

	// 先创建一个临时标签页读取浏览器 Cookie，退出时只关闭该临时标签，绝不关闭用户现有标签或进程
	tabCtx, tabCancel := chromedp.NewContext(allocCtx)
	defer tabCancel()

	if _, err := chromedp.Run(tabCtx, chromedp.Evaluate[string]("document.readyState")); err != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("连接 Chrome CDP 会话失败: %w", err)
	}

	cookieRes, err := chromedp.Call(tabCtx, network.GetCookies, network.GetCookiesParams{
		URLs: []string{
			"https://gemini.google.com/",
			"https://accounts.google.com/",
			"https://labs.google/",
		},
	})
	if err != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("读取 Chrome Cookie 失败: %w", err)
	}
	cookieStr, count := formatGoogleCookies(cookieRes.Cookies)

	var profile geminiProfileInfo
	profile.Cookie = cookieStr
	profile.Tier = "free"

	// 若用户已打开 gemini.google.com 标签页，以只读附着方式提取页面账号邮箱与 Tier（WithDetachOnCancel 不关闭原标签）
	if geminiTabID != "" {
		attachCtx, attachCancel := chromedp.NewContext(allocCtx,
			chromedp.WithTargetID(target.ID(geminiTabID)),
			chromedp.WithDetachOnCancel(),
		)
		profile = extractGeminiProfileFromPage(attachCtx, cookieStr)
		attachCancel()
	} else if hasValidGoogleSessionCookie(cookieStr) {
		if _, navErr := chromedp.Run(tabCtx, chromedp.Navigate(defaultGeminiAppURL)); navErr == nil {
			time.Sleep(1500 * time.Millisecond)
			profile = extractGeminiProfileFromPage(tabCtx, cookieStr)
		}
	}

	return geminiBrowserLoginResult{
		Cookie:  cookieStr,
		Count:   count,
		Profile: profile,
	}, nil
}

func extractFromLocalChromeProfile(ctx context.Context, browser, userDataDir, profileDir string) (geminiBrowserLoginResult, error) {
	ud := strings.TrimSpace(userDataDir)
	if ud == "" {
		return geminiBrowserLoginResult{}, errors.New("未指定本机 Chrome/Edge User Data 目录")
	}
	if st, err := os.Stat(ud); err != nil || !st.IsDir() {
		return geminiBrowserLoginResult{}, fmt.Errorf("指定的浏览器数据目录不存在: %s", ud)
	}
	prof := strings.TrimSpace(profileDir)
	if prof == "" {
		prof = "Default"
	}

	exePath, err := FindBrowserExecutable(browser)
	if err != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("未检测到系统 Chrome/Edge 浏览器: %w", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("分配调试端口失败: %w", err)
	}
	debugPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	args := []string{
		fmt.Sprintf("--user-data-dir=%s", ud),
		fmt.Sprintf("--profile-directory=%s", prof),
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
		"--no-first-run",
		"--no-default-browser-check",
		"--new-window",
		defaultGeminiAppURL,
	}

	log.Printf("[gemini-chrome-profile] launching exe=%s port=%d user_data=%s profile=%s", exePath, debugPort, ud, prof)
	cleanupChrome, err := startVisibleChromeProcess(exePath, args)
	if err != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("启动本机浏览器失败: %w", err)
	}
	defer cleanupChrome()

	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	wsURL, _, wsErr := waitChromeDebugWS(waitCtx, debugPort)
	if wsErr != nil {
		return geminiBrowserLoginResult{}, fmt.Errorf("未能从所选浏览器 Profile (%s) 开启调试端口：可能该浏览器正在运行占用数据目录，或 Chrome 136+ 已限制默认 User Data 目录开启远程调试", prof)
	}

	return extractFromChromeDebugPort(ctx, wsURL)
}

func seedGeminiIsolatedProfile(ctx context.Context, accountID, proxyURL, cookieStr string) (string, error) {
	if isTemporaryProfileID(accountID) || strings.TrimSpace(cookieStr) == "" {
		return "", nil
	}
	chromePath, err := resolveChromeExecutable()
	if err != nil {
		return "", err
	}
	profileDir := geminiProfileDir(accountID)
	if err := os.MkdirAll(profileDir, 0755); err != nil {
		return "", err
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chromePath),
		chromedp.Flag("user-data-dir", profileDir),
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("headless", "new"),
	)
	if strings.TrimSpace(proxyURL) != "" {
		opts = append(opts, chromedp.ProxyServer(strings.TrimSpace(proxyURL)))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(ctx, opts...)
	defer allocCancel()
	bCtx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	if _, err := chromedp.Run(bCtx, chromedp.Navigate("about:blank")); err != nil {
		return profileDir, err
	}
	injectGoogleCookiesToCDP(bCtx, cookieStr)
	return profileDir, nil
}
