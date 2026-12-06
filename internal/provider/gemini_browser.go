package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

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
			if res.ProfileDir != "" {
				cur.ProfileDir = res.ProfileDir
			}
			if proxyURL != "" && cur.Proxy == "" {
				cur.Proxy = proxyURL
			}
			cur.Status = "active"
			cur.LastError = ""
			cur.LastChecked = time.Now()
			p.saveAccountToDB(cur)
			p.ensureModelsCacheLoaded()
		}
		p.mu.Unlock()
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
		return JSON.stringify({ email, account_name: accountName, tier });
	})()`

	if raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](js)); err == nil && raw != "" {
		var parsed struct {
			Email       string `json:"email"`
			AccountName string `json:"account_name"`
			Tier        string `json:"tier"`
		}
		if json.Unmarshal([]byte(raw), &parsed) == nil {
			info.Email = strings.TrimSpace(parsed.Email)
			info.AccountName = strings.TrimSpace(parsed.AccountName)
			if parsed.Tier != "" {
				info.Tier = parsed.Tier
			}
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
