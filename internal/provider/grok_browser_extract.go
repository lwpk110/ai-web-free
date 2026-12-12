package provider

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"

	"github.com/google/uuid"
)

// GrokChromeExtractHooks 用于单测注入本机 Chrome 调试提取与拉起行为。
type GrokChromeExtractHooks struct {
	ExtractCDP         func(ctx context.Context, debugURL string) (string, error)
	ExtractProfileCDP  func(ctx context.Context, browser, userDataDir, profileDir string) (string, error)
	ListChromeProfiles func() []LocalChromeProfile
	ProbeDebugPort     func(ctx context.Context, debugURL string) bool
	FindBrowserExe     func(browser string) (string, error)
	StartDebugBrowser  func(ctx context.Context, exePath string, args []string, port int) error
}

// SetChromeExtractHooks 覆盖 Grok 的本机 Chrome 提取/调试拉起钩子（主要用于测试）。
func (p *GrokProvider) SetChromeExtractHooks(hooks GrokChromeExtractHooks) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if hooks.ExtractCDP != nil {
		p.extractCDPFn = hooks.ExtractCDP
	}
	if hooks.ExtractProfileCDP != nil {
		p.extractProfileCDPFn = hooks.ExtractProfileCDP
	}
	if hooks.ListChromeProfiles != nil {
		p.listChromeProfilesFn = hooks.ListChromeProfiles
	}
	if hooks.ProbeDebugPort != nil {
		p.probeDebugPortFn = hooks.ProbeDebugPort
	}
	if hooks.FindBrowserExe != nil {
		p.findBrowserExeFn = hooks.FindBrowserExe
	}
	if hooks.StartDebugBrowser != nil {
		p.startDebugBrowserFn = hooks.StartDebugBrowser
	}
}

// ListChromeProfiles 扫描本机 Chrome / Edge 可用的 Profile 列表（不解密磁盘 Cookies SQLite）。
func (p *GrokProvider) ListChromeProfiles() []LocalChromeProfile {
	p.mu.RLock()
	fn := p.listChromeProfilesFn
	p.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return ListLocalChromeProfiles()
}

// LaunchDebugChrome 后台拉起带独立 user-data-dir 与远程调试端口的原生 Chrome 窗口以打开 grok.com。
func (p *GrokProvider) LaunchDebugChrome(req GeminiLaunchDebugChromeRequest) (map[string]interface{}, error) {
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
		targetURL = grokAppURL
	}
	userDataDir := strings.TrimSpace(req.UserDataDir)
	if userDataDir == "" {
		userDataDir = config.ActiveRuntimePaths().ResolvePath(
			filepath.Join("data", "browser_profiles", "grok", fmt.Sprintf("_debug_%d", port)),
		)
	}

	proxyURL := strings.TrimSpace(req.Proxy)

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
			"message":         fmt.Sprintf("检测到本机调试端口 %d 已就绪，请在已打开的 Chrome 窗口登录 grok.com 后点击「连接调试端口并提取 SSO」", port),
		}, nil
	}

	cmds := BuildChromeDebugLaunchCommandsForURL(req.Browser, "", grokAppURL)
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

	args := buildGrokNativeChromeArgs(userDataDir, port, proxyURL, targetURL)
	log.Printf("[grok-debug-launch] starting browser=%s port=%d user_data_dir=%s proxy_bound=%t", exePath, port, userDataDir, proxyURL != "")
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
		"message":         fmt.Sprintf("已启动独立调试 Chrome 窗口（端口 %d），请在新窗口登录 grok.com 后点击「连接调试端口并提取 SSO」", port),
	}, nil
}

// ExtractFromChromeCDP 从本机已运行 Chrome 远程调试端口或选定 Profile 提取 Grok sso / sso-rw Cookie 并更新/入池。
func (p *GrokProvider) ExtractFromChromeCDP(req GeminiCDPExtractRequest) (map[string]interface{}, error) {
	remark, rErr := normalizeAccountRemark(req.Remark)
	if rErr != nil {
		return map[string]interface{}{
			"ok":    false,
			"error": rErr.Error(),
		}, nil
	}

	targetID := strings.TrimSpace(req.TargetID)
	if targetID == "" {
		targetID = strings.TrimSpace(req.AccountID)
	}
	if targetID == "current" {
		targetID = ""
	}

	if targetID != "" {
		p.mu.RLock()
		exists := p.findGrokAccountLocked(targetID) != nil
		p.mu.RUnlock()
		if !exists {
			return map[string]interface{}{
				"ok":    false,
				"error": "指定的目标 Grok 账号不存在: " + targetID,
			}, nil
		}
	}

	useProfileMode := strings.TrimSpace(req.UserDataDir) != "" && strings.TrimSpace(req.DebugURL) == ""
	debugURL := strings.TrimSpace(req.DebugURL)
	if !useProfileMode && debugURL == "" {
		debugURL = "http://127.0.0.1:9222"
	}

	p.mu.RLock()
	extractCDPFn := p.extractCDPFn
	extractProfileFn := p.extractProfileCDPFn
	p.mu.RUnlock()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var rawCookie string
	var err error
	if useProfileMode {
		if extractProfileFn != nil {
			rawCookie, err = extractProfileFn(ctx, req.Browser, req.UserDataDir, req.ProfileDir)
		} else {
			rawCookie, err = extractGrokFromLocalChromeProfile(ctx, req.Browser, req.UserDataDir, req.ProfileDir)
		}
	} else {
		if extractCDPFn != nil {
			rawCookie, err = extractCDPFn(ctx, debugURL)
		} else {
			rawCookie, err = extractGrokFromChromeDebugPort(ctx, debugURL)
		}
	}

	cmds := BuildChromeDebugLaunchCommandsForURL(req.Browser, req.ProfileDir, grokAppURL)
	if err != nil {
		return map[string]interface{}{
			"ok":                        false,
			"error":                     err.Error(),
			"launch_command":            cmds.CMD,
			"launch_command_powershell": cmds.PowerShell,
			"hint":                      "若本机 Chrome 未开启远程调试端口，或 Chrome 136+ 拦截默认 User Data 目录调试端口，可点击「一键后台拉起调试浏览器」，或在 PowerShell / CMD / Win+R 运行框执行下方命令并登录 grok.com 后再提取。",
		}, nil
	}

	cookie := normalizeExtractedGrokCookie(rawCookie)
	if cookie == "" {
		return map[string]interface{}{
			"ok":                        false,
			"error":                     "已连接 Chrome，但未检测到有效的 Grok SSO Cookie（缺少 sso / sso-rw）。请先在对应浏览器窗口登录 grok.com 后重试。",
			"launch_command":            cmds.CMD,
			"launch_command_powershell": cmds.PowerShell,
		}, nil
	}

	cookieCount := len(strings.Split(cookie, "; "))
	now := time.Now()
	reqEmail := strings.TrimSpace(req.Email)

	p.mu.Lock()
	var matched *grokAccount
	if targetID != "" {
		matched = p.findGrokAccountLocked(targetID)
	}
	if matched == nil && reqEmail != "" {
		for _, a := range p.accounts {
			if strings.EqualFold(strings.TrimSpace(a.Email), reqEmail) {
				matched = a
				break
			}
		}
	}
	if matched == nil {
		for _, a := range p.accounts {
			if a.Cookie == cookie {
				matched = a
				break
			}
		}
	}

	created := false
	if matched == nil {
		acctID := fmt.Sprintf("grok-%s", uuid.NewString()[:8])
		if reqEmail != "" && strings.Contains(reqEmail, "@") {
			candidate := "grok-" + sanitizeProfileSegment(strings.Split(reqEmail, "@")[0])
			if p.findGrokAccountLocked(candidate) == nil {
				acctID = candidate
			}
		}
		accountProxy := ""
		if p.proxyPool != nil {
			accountProxy = p.proxyPool.Allocate()
		}
		matched = &grokAccount{
			ID:          acctID,
			Email:       reqEmail,
			Cookie:      cookie,
			Proxy:       accountProxy,
			Status:      accounts.StatusActive,
			CreatedAt:   now,
			ActivatedAt: now,
		}
		p.accounts = append(p.accounts, matched)
		created = true
	}

	p.updateGrokCookieLocked(matched, cookie)
	if reqEmail != "" && matched.Email == "" {
		matched.Email = reqEmail
	}
	if remark != "" {
		matched.Remark = remark
	}
	matched.Status = accounts.StatusActive
	matched.LastError = ""
	matched.CooldownUntil = time.Time{}
	matched.ModelCooldowns = nil
	matched.ActivatedAt = now
	matched.LastAction = "extract_chrome"
	matched.LastActionOK = true
	matched.LastActionSummary = "已通过本机 Chrome 提取 SSO Cookie"
	matched.LastActionAt = now

	if created {
		p.rebalanceLocked(now)
	}
	acctCopy := *matched
	p.mu.Unlock()

	p.persistToDisk()

	preview := acctCopy.Cookie
	if len(preview) > 16 {
		preview = preview[:8] + "..." + preview[len(preview)-6:]
	}
	actionLabel := "已更新现有 Grok 账号"
	if created {
		actionLabel = "已导入新 Grok 账号"
	}
	displayIdent := acctCopy.Email
	if displayIdent == "" {
		displayIdent = acctCopy.ID
	}

	return map[string]interface{}{
		"ok":            true,
		"id":            acctCopy.ID,
		"target_id":     acctCopy.ID,
		"account_id":    acctCopy.ID,
		"created":       created,
		"email":         acctCopy.Email,
		"proxy":         acctCopy.Proxy,
		"token_preview": preview,
		"count":         cookieCount,
		"message":       fmt.Sprintf("已从本机 Chrome 提取 %d 个 Grok SSO Cookie，%s %s", cookieCount, actionLabel, displayIdent),
	}, nil
}

func normalizeExtractedGrokCookie(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	values := make(map[string]string, 2)
	for _, part := range strings.Split(trimmed, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		if (name == "sso" || name == "sso-rw") && val != "" {
			values[name] = val
		}
	}
	return FormatGrokSSOCookie(values)
}

func extractGrokFromChromeDebugPort(ctx context.Context, debugURL string) (string, error) {
	httpBase, wsDirect, err := normalizeChromeDebugURL(debugURL)
	if err != nil {
		return "", err
	}
	wsURL := wsDirect
	var grokTabID string
	if wsURL == "" {
		wsURL, grokTabID, err = fetchChromeDebugTargetsForURLMatch(ctx, httpBase, func(u string) bool {
			lower := strings.ToLower(u)
			return strings.Contains(lower, "grok.com") || strings.Contains(lower, "x.ai")
		})
		if err != nil {
			return "", err
		}
	}
	return extractGrokCookieOnceFromWS(ctx, wsURL, grokTabID, false)
}

func extractGrokFromLocalChromeProfile(ctx context.Context, browser, userDataDir, profileDir string) (string, error) {
	ud := strings.TrimSpace(userDataDir)
	if ud == "" {
		return "", errors.New("未指定本机 Chrome/Edge User Data 目录")
	}
	if st, err := os.Stat(ud); err != nil || !st.IsDir() {
		return "", fmt.Errorf("指定的浏览器数据目录不存在: %s", ud)
	}
	prof := strings.TrimSpace(profileDir)
	if prof == "" {
		prof = "Default"
	}

	exePath, err := FindBrowserExecutable(browser)
	if err != nil {
		return "", fmt.Errorf("未检测到系统 Chrome/Edge 浏览器: %w", err)
	}

	debugPort, err := allocateLoopbackPort()
	if err != nil {
		return "", err
	}

	args := []string{
		fmt.Sprintf("--user-data-dir=%s", ud),
		fmt.Sprintf("--profile-directory=%s", prof),
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
		"--no-first-run",
		"--no-default-browser-check",
		"--new-window",
		grokAppURL,
	}

	log.Printf("[grok-chrome-profile] launching exe=%s port=%d user_data=%s profile=%s", exePath, debugPort, ud, prof)
	cleanupChrome, err := startVisibleChromeProcess(exePath, args)
	if err != nil {
		return "", fmt.Errorf("启动本机浏览器失败: %w", err)
	}
	defer cleanupChrome()

	waitCtx, waitCancel := context.WithTimeout(ctx, 10*time.Second)
	defer waitCancel()
	wsURL, _, wsErr := waitChromeDebugWS(waitCtx, debugPort)
	if wsErr != nil {
		return "", fmt.Errorf("未能从所选浏览器 Profile (%s) 开启调试端口：可能该浏览器正在运行占用数据目录，或 Chrome 136+ 已限制默认 User Data 目录开启远程调试", prof)
	}

	return extractGrokCookieOnceFromWS(ctx, wsURL, "", false)
}
