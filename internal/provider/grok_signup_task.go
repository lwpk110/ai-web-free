package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// grokSignupTaskRetention 是内存中保留的最近注册任务数量（供界面在收尾后继续查询结果）。
const grokSignupTaskRetention = 10

// GrokSignupHooks 用于单测注入引导式注册的浏览器会话与测活行为，避免触网或拉起真实 Chrome。
type GrokSignupHooks struct {
	// RunSession 替代默认的可见浏览器会话：必须遵守 ctx 的取消与超时，并保证返回时浏览器已关闭。
	RunSession func(ctx context.Context, session GrokSignupSession) (cookie string, browserClosed bool, err error)
	// Probe 替代默认的入池后测活（executeGrokProbe）。
	Probe func(accountID string) (map[string]interface{}, error)
	// OpenGrace 覆盖「打开注册页」进入「等待本人完成」之前的等待时间。
	OpenGrace time.Duration
}

// grokSignupState 是单个注册会话的内部状态；view 之外的敏感字段永不外泄，所有字段由 grokSignupMu 保护。
type grokSignupState struct {
	view     SignupTask
	password string
	useProxy bool
	timeout  time.Duration
	// ctx / cancel 是会话的取消源：CancelSignup 通过它中断浏览器会话。
	ctx    context.Context
	cancel context.CancelFunc
}

var _ SignupProvider = (*GrokProvider)(nil)

// SetGrokSignupHooks 覆盖 Grok 引导式注册的浏览器会话、测活与阶段兜底钩子（主要用于测试）。
func (p *GrokProvider) SetGrokSignupHooks(hooks GrokSignupHooks) {
	p.grokSignupMu.Lock()
	defer p.grokSignupMu.Unlock()
	if hooks.RunSession != nil {
		p.grokSignupHooks.RunSession = hooks.RunSession
	}
	if hooks.Probe != nil {
		p.grokSignupHooks.Probe = hooks.Probe
	}
	if hooks.OpenGrace > 0 {
		p.grokSignupHooks.OpenGrace = hooks.OpenGrace
	}
}

// StartSignup 发起一次人工在环的 Grok 引导式注册：单个会话、仅限有头浏览器、同一渠道同时最多一个任务。
// 程序只打开官方注册页并预填邮箱；人机验证与邮箱验证由操作者本人在可见的 Chrome 窗口中完成。
func (p *GrokProvider) StartSignup(opts SignupOptions) (SignupTask, error) {
	if opts.Headless {
		return SignupTask{}, ErrSignupHeadless
	}
	email, err := normalizeSignupEmail(opts.Email)
	if err != nil {
		return SignupTask{}, err
	}
	password, err := validateSignupPassword(opts.Password)
	if err != nil {
		return SignupTask{}, err
	}
	useProxy := true
	if opts.UseProxy != nil {
		useProxy = *opts.UseProxy
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = GrokSignupDefaultTimeout
	}

	sessionCtx, cancel := context.WithCancel(context.Background())
	now := time.Now()
	proxyMode := SignupProxyModeProxy
	if !useProxy {
		proxyMode = SignupProxyModeDirect
	}
	state := &grokSignupState{
		view: SignupTask{
			ID:         uuid.NewString(),
			Provider:   "grok",
			Email:      email,
			Status:     SignupStatusRunning,
			Phase:      SignupPhaseOpenSignup,
			PhaseLabel: KamiPhaseLabel(SignupPhaseOpenSignup),
			Phases: []SignupPhaseEvent{{
				Phase: SignupPhaseOpenSignup,
				Label: KamiPhaseLabel(SignupPhaseOpenSignup),
				At:    now.Format(time.RFC3339),
			}},
			ProfileDir:     resolveGrokSignupProfileDir(email),
			ProxyMode:      proxyMode,
			TimeoutSeconds: int(timeout / time.Second),
			CreatedAt:      now.Format(time.RFC3339),
			UpdatedAt:      now.Format(time.RFC3339),
			ExpiresAt:      now.Add(timeout).Format(time.RFC3339),
		},
		password: password,
		useProxy: useProxy,
		timeout:  timeout,
		ctx:      sessionCtx,
		cancel:   cancel,
	}

	p.grokSignupMu.Lock()
	if p.grokSignupTasks == nil {
		p.grokSignupTasks = make(map[string]*grokSignupState)
	}
	if active := p.grokSignupTasks[p.grokSignupActive]; active != nil && !IsSignupStatusSettled(active.view.Status) {
		busy := &SignupBusyError{Task: cloneSignupTask(&active.view)}
		p.grokSignupMu.Unlock()
		cancel()
		return SignupTask{}, busy
	}
	p.pruneGrokSignupTasksLocked()
	p.grokSignupTasks[state.view.ID] = state
	p.grokSignupOrder = append(p.grokSignupOrder, state.view.ID)
	p.grokSignupActive = state.view.ID
	hooks := p.grokSignupHooks
	snapshot := cloneSignupTask(&state.view)
	p.grokSignupMu.Unlock()

	go p.runGrokSignupTask(state, hooks, opts.OnSettled)
	return snapshot, nil
}

// SignupTaskSnapshot 返回指定注册任务的脱敏快照（不含密码与 Cookie）。
func (p *GrokProvider) SignupTaskSnapshot(taskID string) (SignupTask, bool) {
	p.grokSignupMu.Lock()
	defer p.grokSignupMu.Unlock()
	state := p.grokSignupTasks[strings.TrimSpace(taskID)]
	if state == nil {
		return SignupTask{}, false
	}
	return cloneSignupTask(&state.view), true
}

// CancelSignup 请求中止进行中的注册会话：立即进入 cancelling，浏览器会话收到取消后关闭浏览器并以 cancelled 收尾。
func (p *GrokProvider) CancelSignup(taskID string) (SignupTask, error) {
	p.grokSignupMu.Lock()
	defer p.grokSignupMu.Unlock()
	state := p.grokSignupTasks[strings.TrimSpace(taskID)]
	if state == nil {
		return SignupTask{}, ErrSignupTaskNotFound
	}
	switch state.view.Status {
	case SignupStatusCancelling:
		return cloneSignupTask(&state.view), nil
	case SignupStatusRunning:
		state.view.Status = SignupStatusCancelling
		state.view.UpdatedAt = time.Now().Format(time.RFC3339)
		if state.cancel != nil {
			state.cancel()
		}
		return cloneSignupTask(&state.view), nil
	default:
		return SignupTask{}, ErrSignupAlreadySettled
	}
}

func (p *GrokProvider) pruneGrokSignupTasksLocked() {
	for len(p.grokSignupOrder) >= grokSignupTaskRetention {
		oldest := p.grokSignupOrder[0]
		if oldest == p.grokSignupActive {
			return
		}
		p.grokSignupOrder = p.grokSignupOrder[1:]
		delete(p.grokSignupTasks, oldest)
	}
}

// runGrokSignupTask 串起一次注册会话：打开注册页并预填邮箱 → 等待本人完成 → 提取凭据 → 校验入池。
// 失败、超时与取消都在浏览器关闭后收尾，且不写入任何账号。
func (p *GrokProvider) runGrokSignupTask(state *grokSignupState, hooks GrokSignupHooks, onSettled func(SignupTask)) {
	taskID := state.view.ID
	email, password, profileDir := state.view.Email, state.password, state.view.ProfileDir
	useProxy, timeout := state.useProxy, state.timeout

	// 会话 ctx 派生自任务的取消源：取消与超时任一先到都会中断浏览器会话。
	ctx, cancel := context.WithTimeout(state.ctx, timeout)
	defer cancel()

	runSession := hooks.RunSession
	if runSession == nil {
		runSession = runGrokSignupBrowserSession
	}
	openGrace := hooks.OpenGrace
	if openGrace <= 0 {
		openGrace = grokSignupOpenPhaseGrace
	}
	proxyURL := p.resolveGrokLoginProxyForTask(useProxy, "")

	// 兜底：注册页迟迟未就绪时也进入「等待本人完成」，避免界面一直停在「打开注册页」。
	watchdog := time.AfterFunc(openGrace, func() {
		p.reportGrokSignupPhase(taskID, SignupPhaseWaitHuman)
	})
	cookie, browserClosed, err := runSession(ctx, GrokSignupSession{
		Email:      email,
		ProfileDir: profileDir,
		ProxyURL:   proxyURL,
		SkipProxy:  !useProxy,
		Timeout:    timeout,
		OnPhase: func(phase string) {
			p.reportGrokSignupPhase(taskID, phase)
		},
	})
	watchdog.Stop()
	p.updateGrokSignup(taskID, func(current *grokSignupState) {
		current.view.BrowserClosed = browserClosed
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, errGrokSignupCancelled) {
			p.settleGrokSignup(taskID, SignupStatusCancelled, grokSignupCancelledReason(err), nil, onSettled)
			return
		}
		p.settleGrokSignup(taskID, SignupStatusFailed, err.Error(), nil, onSettled)
		return
	}
	if strings.TrimSpace(cookie) == "" {
		p.settleGrokSignup(taskID, SignupStatusFailed, "未提取到 Grok SSO Cookie，未写入账号", nil, onSettled)
		return
	}

	p.reportGrokSignupPhase(taskID, SignupPhaseVerifyPool)
	accountID, probe, importErr := p.importGrokSignupCredentials(email, password, cookie, hooks.Probe)
	if importErr != nil {
		p.settleGrokSignup(taskID, SignupStatusFailed, importErr.Error(), nil, onSettled)
		return
	}
	accountStatus := p.grokAccountStatusByID(accountID)
	p.settleGrokSignup(taskID, SignupStatusCompleted, "", func(view *SignupTask) {
		view.AccountID = accountID
		view.AccountStatus = accountStatus
		if probe != nil {
			view.Probe = probe
		}
	}, onSettled)
}

// grokSignupCancelledReason 统一取消原因文案：会话实现若只返回裸的 context.Canceled，也补成面向操作者的说明。
func grokSignupCancelledReason(err error) string {
	if errors.Is(err, errGrokSignupCancelled) || strings.Contains(err.Error(), "未写入账号") {
		return err.Error()
	}
	return errGrokSignupCancelled.Error() + "，浏览器已关闭，未写入账号"
}

func (p *GrokProvider) updateGrokSignup(taskID string, update func(*grokSignupState)) {
	p.grokSignupMu.Lock()
	defer p.grokSignupMu.Unlock()
	state := p.grokSignupTasks[taskID]
	if state == nil || IsSignupStatusSettled(state.view.Status) {
		return
	}
	update(state)
	state.view.UpdatedAt = time.Now().Format(time.RFC3339)
}

// reportGrokSignupPhase 记录阶段事件并推进当前阶段。进度阶段只前进不后退；
// prefill_email 是里程碑：置位 email_prefilled，并把当前阶段推进到「等待本人完成」（预填完就是等本人继续）。
func (p *GrokProvider) reportGrokSignupPhase(taskID, phase string) {
	if phase == "" {
		return
	}
	p.updateGrokSignup(taskID, func(state *grokSignupState) {
		task := &state.view
		if phase == SignupPhasePrefillEmail {
			if task.EmailPrefilled {
				return
			}
			task.EmailPrefilled = true
			if signupProgressRank(SignupPhaseWaitHuman) > signupProgressRank(task.Phase) {
				task.Phase = SignupPhaseWaitHuman
				task.PhaseLabel = KamiPhaseLabel(SignupPhaseWaitHuman)
			}
		} else {
			if task.Phase == phase || signupProgressRank(phase) < signupProgressRank(task.Phase) {
				return
			}
			task.Phase = phase
			task.PhaseLabel = KamiPhaseLabel(phase)
		}
		task.Phases = append(task.Phases, SignupPhaseEvent{
			Phase: phase,
			Label: KamiPhaseLabel(phase),
			At:    time.Now().Format(time.RFC3339),
		})
	})
}

// settleGrokSignup 把任务置为终态并回调一次 OnSettled（用于审计）。
func (p *GrokProvider) settleGrokSignup(taskID, status, errText string, decorate func(*SignupTask), onSettled func(SignupTask)) {
	now := time.Now().Format(time.RFC3339)
	p.grokSignupMu.Lock()
	state := p.grokSignupTasks[taskID]
	if state == nil {
		p.grokSignupMu.Unlock()
		return
	}
	if state.view.Status == SignupStatusCancelling && status == SignupStatusFailed {
		// 取消请求先于失败原因到达：按取消收尾。
		status = SignupStatusCancelled
	}
	phase := signupPhaseForStatus(status)
	state.view.Status = status
	state.view.Phase = phase
	state.view.PhaseLabel = KamiPhaseLabel(phase)
	state.view.Error = summarizeSignupError(errText)
	state.view.FinishedAt = now
	state.view.UpdatedAt = now
	state.view.Phases = append(state.view.Phases, SignupPhaseEvent{Phase: phase, Label: state.view.PhaseLabel, At: now})
	if decorate != nil {
		decorate(&state.view)
	}
	if p.grokSignupActive == taskID {
		p.grokSignupActive = ""
	}
	snapshot := cloneSignupTask(&state.view)
	p.grokSignupMu.Unlock()

	if onSettled != nil {
		onSettled(snapshot)
	}
}

// importGrokSignupCredentials 把「邮箱|密码|SSO Cookie」交给 ImportCredentials 入池：
// 新邮箱新建账号，同邮箱账号原地更新密码与 Cookie。随后参照有头重登的回填写法标记账号并测活。
func (p *GrokProvider) importGrokSignupCredentials(email, password, cookie string, probeFn func(string) (map[string]interface{}, error)) (string, *SignupProbeResult, error) {
	result, err := p.ImportCredentials(ImportRequest{
		CredentialType: "kami",
		Tokens:         []string{email + "|" + password + "|" + cookie},
		Persist:        true,
	})
	if err != nil {
		return "", nil, fmt.Errorf("凭据写入号池失败: %w", err)
	}
	if result.Added == 0 && result.Failed > 0 {
		return "", nil, errors.New("提取到的凭据未被号池接受，未写入账号")
	}
	accountID := p.markGrokAccountSignedUp(email)
	if accountID == "" {
		return "", nil, errors.New("提取到的凭据未能写入号池：找不到对应账号")
	}
	// 同邮箱账号的原地更新不会触发 ImportCredentials 的持久化，这里显式落盘。
	go p.persistToDisk()

	if probeFn == nil {
		probeFn = p.executeGrokProbe
	}
	probe := SignupProbeResult{}
	if probeRes, probeErr := probeFn(accountID); probeErr != nil {
		probe.Message = probeErr.Error()
	} else {
		probe.OK, _ = probeRes["ok"].(bool)
		probe.Status, _ = probeRes["status"].(string)
		probe.HTTPStatus, _ = probeRes["http_status"].(int)
		probe.LatencyMS, _ = probeRes["latency_ms"].(int64)
		probe.Message, _ = probeRes["message"].(string)
		if probe.Message == "" {
			probe.Message, _ = probeRes["error"].(string)
		}
	}
	return accountID, &probe, nil
}

// markGrokAccountSignedUp 参照 applyGrokLoginResult 回写账号的动作状态（Cookie 与激活状态已由导入完成）。
func (p *GrokProvider) markGrokAccountSignedUp(email string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, account := range p.accounts {
		if account.Email == "" || !strings.EqualFold(account.Email, email) {
			continue
		}
		account.ActiveAction = ""
		account.ActionPhase = ""
		account.ActionPhaseLabel = ""
		account.ActionQueuePos = 0
		account.ActionTaskID = ""
		account.ActionStartedAt = time.Time{}
		account.LastAction = "signup"
		account.LastActionOK = true
		account.LastActionSummary = "引导式注册完成，邮箱、密码与 SSO Cookie 已入库"
		account.LastActionAt = time.Now()
		return account.ID
	}
	return ""
}

func (p *GrokProvider) grokAccountStatusByID(id string) string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if account := p.findGrokAccountLocked(id); account != nil {
		return account.Status.String()
	}
	return ""
}

// runGrokSignupBrowserSession 是默认的浏览器会话实现：可见的原生 Chrome + 有头登录的观察循环。
func runGrokSignupBrowserSession(ctx context.Context, session GrokSignupSession) (string, bool, error) {
	return runGrokSignupBrowser(ctx, session, grokSignupBrowserDeps{})
}
