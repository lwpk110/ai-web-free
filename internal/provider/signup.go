package provider

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// 人工在环引导式注册的阶段常量（人工在环：程序只打开官方注册页并预填邮箱，
// 人机验证与邮箱验证由操作者本人在可见浏览器中完成）。
const (
	// SignupPhaseOpenSignup 正在启动可见浏览器并打开官方注册页。
	SignupPhaseOpenSignup = "open_signup"
	// SignupPhasePrefillEmail 邮箱已由程序预填。它是里程碑事件而不是停留阶段：
	// 记录之后任务的当前阶段仍然是 SignupPhaseWaitHuman。
	SignupPhasePrefillEmail = "prefill_email"
	// SignupPhaseWaitHuman 等待操作者本人在浏览器内完成人机验证与邮箱验证。
	SignupPhaseWaitHuman = "wait_human"
	// SignupPhaseExtractCredentials 注册完成，正在从浏览器提取登录凭据。
	SignupPhaseExtractCredentials = "extract_credentials"
	// SignupPhaseVerifyPool 校验凭据并写入号池。
	SignupPhaseVerifyPool = "verify_pool"

	// 终态阶段。
	SignupPhaseCompleted = "signup_completed"
	SignupPhaseFailed    = "signup_failed"
	SignupPhaseCancelled = "signup_cancelled"
)

// signupProgressPhases 按先后顺序列出引导式注册的停留阶段，用于保证任务阶段只前进不后退。
// prefill_email 是里程碑事件，不属于停留阶段。
var signupProgressPhases = [...]string{
	SignupPhaseOpenSignup,
	SignupPhaseWaitHuman,
	SignupPhaseExtractCredentials,
	SignupPhaseVerifyPool,
}

const (
	SignupStatusRunning    = "running"
	SignupStatusCancelling = "cancelling"
	SignupStatusCompleted  = "completed"
	SignupStatusFailed     = "failed"
	SignupStatusCancelled  = "cancelled"
)

const (
	// SignupProxyModeProxy 表示浏览器经由号池代理或本机代理出口打开注册页。
	SignupProxyModeProxy = "proxy"
	// SignupProxyModeDirect 表示浏览器跟随本机网络直连。
	SignupProxyModeDirect = "direct"
)

var (
	// ErrSignupNotSupported 表示该渠道插件没有实现引导式注册。
	ErrSignupNotSupported = errors.New("该供应商插件暂不支持引导式注册")
	// ErrSignupHeadless 表示引导式注册拒绝无头参数。
	ErrSignupHeadless = errors.New("引导式注册只允许有头模式：人机验证与邮箱验证需由本人在弹出的浏览器窗口中完成，不支持 headless")
	// ErrSignupBusy 表示同一渠道已有一个进行中的注册会话。
	ErrSignupBusy = errors.New("已有引导式注册任务正在进行，请先完成或取消后再发起新的注册")
	// ErrSignupTaskNotFound 表示注册任务不存在或已被清理。
	ErrSignupTaskNotFound = errors.New("注册任务不存在或已过期")
	// ErrSignupAlreadySettled 表示注册任务已进入终态，无法再取消。
	ErrSignupAlreadySettled = errors.New("注册任务已结束，无需取消")
)

// SignupBusyError 表示同一渠道已有进行中的注册会话，并携带该任务快照供界面重新接续进度。
type SignupBusyError struct {
	Task SignupTask
}

func (e *SignupBusyError) Error() string {
	return ErrSignupBusy.Error()
}

func (e *SignupBusyError) Unwrap() error {
	return ErrSignupBusy
}

// SignupPhaseEvent 是任务阶段时间线里的一条记录。
type SignupPhaseEvent struct {
	Phase string `json:"phase"`
	Label string `json:"label"`
	At    string `json:"at"`
}

// SignupProbeResult 是账号入池后的测活结果摘要。
type SignupProbeResult struct {
	OK         bool   `json:"ok"`
	Status     string `json:"status"`
	HTTPStatus int    `json:"http_status,omitempty"`
	LatencyMS  int64  `json:"latency_ms"`
	Message    string `json:"message"`
}

// SignupTask 是一次人工在环引导式注册的可序列化状态快照。
// 密码与 Cookie 只存在于任务内部，永不出现在快照里。
type SignupTask struct {
	ID             string             `json:"id"`
	Provider       string             `json:"provider"`
	Email          string             `json:"email"`
	Status         string             `json:"status"`
	Phase          string             `json:"phase"`
	PhaseLabel     string             `json:"phase_label"`
	EmailPrefilled bool               `json:"email_prefilled"`
	BrowserClosed  bool               `json:"browser_closed"`
	ProfileDir     string             `json:"profile_dir,omitempty"`
	ProxyMode      string             `json:"proxy_mode"`
	Error          string             `json:"error,omitempty"`
	AccountID      string             `json:"account_id,omitempty"`
	AccountStatus  string             `json:"account_status,omitempty"`
	Probe          *SignupProbeResult `json:"probe,omitempty"`
	Phases         []SignupPhaseEvent `json:"phases"`
	TimeoutSeconds int                `json:"timeout_seconds"`
	CreatedAt      string             `json:"created_at"`
	UpdatedAt      string             `json:"updated_at"`
	ExpiresAt      string             `json:"expires_at,omitempty"`
	FinishedAt     string             `json:"finished_at,omitempty"`
}

// SignupOptions 描述发起一次引导式注册的参数。
type SignupOptions struct {
	Email    string
	Password string
	Headless bool
	// UseProxy 为 nil 时沿用有头登录任务的默认值（使用代理）。
	UseProxy *bool
	// Timeout 为等待本人完成注册的时限，<= 0 时由渠道使用默认值。
	Timeout time.Duration
	// OnSettled 在任务进入终态后被回调一次（用于审计），不得阻塞。
	OnSettled func(SignupTask)
}

// SignupProvider 是「人工在环引导式注册」的可选能力接口：
// 按可选接口断言能力，哪个渠道插件实现了它，哪个渠道就在号池控制台获得注册入口。
// 约束：单会话（无队列、无批量）、仅限有头浏览器；人机验证与邮箱验证由操作者本人完成。
type SignupProvider interface {
	StartSignup(opts SignupOptions) (SignupTask, error)
	SignupTaskSnapshot(taskID string) (SignupTask, bool)
	CancelSignup(taskID string) (SignupTask, error)
}

// IsSignupStatusSettled 判断注册任务状态是否已是终态。
func IsSignupStatusSettled(status string) bool {
	switch status {
	case SignupStatusCompleted, SignupStatusFailed, SignupStatusCancelled:
		return true
	}
	return false
}

func signupPhaseForStatus(status string) string {
	switch status {
	case SignupStatusCompleted:
		return SignupPhaseCompleted
	case SignupStatusCancelled:
		return SignupPhaseCancelled
	}
	return SignupPhaseFailed
}

// signupProgressRank 返回进度阶段的序号；里程碑与终态阶段不计入单调性比较。
func signupProgressRank(phase string) int {
	for index, candidate := range signupProgressPhases {
		if candidate == phase {
			return index
		}
	}
	return -1
}

var signupEmailPattern = regexp.MustCompile(`^[^\s@|#]+@[^\s@|#]+\.[^\s@|#]{2,}$`)

// hasSignupUnicodeSpaceOrControl 拦下 Go 正则 \s 覆盖不到的 Unicode 空白与控制字符
// （例如不换行空格），避免它们混进邮箱后进入卡密行、profile 目录与界面。
func hasSignupUnicodeSpaceOrControl(value string) bool {
	return strings.ContainsFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

// normalizeSignupEmail 校验并规范化操作者本人提供的邮箱（不接受临时邮箱来源参数，邮箱只来自本人输入）。
func normalizeSignupEmail(raw string) (string, error) {
	email := strings.TrimSpace(raw)
	if email == "" {
		return "", errors.New("请填写你本人的邮箱地址")
	}
	if len(email) > 254 || hasSignupUnicodeSpaceOrControl(email) || !signupEmailPattern.MatchString(email) {
		return "", errors.New("邮箱格式无效，请填写你本人可正常收信的邮箱地址")
	}
	return email, nil
}

// validateSignupPassword 校验将随 Cookie 一并入库的登录密码。
// 密码会与邮箱、Cookie 拼成「邮箱|密码|Cookie」卡密行，因此不能包含会破坏该格式的字符。
func validateSignupPassword(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("请提供登录密码（可使用自动生成的密码）")
	}
	if raw != strings.TrimSpace(raw) {
		return "", errors.New("密码首尾不能包含空白字符")
	}
	hasForbiddenChar := strings.ContainsFunc(raw, func(r rune) bool {
		return r == '|' || unicode.IsControl(r)
	})
	if hasForbiddenChar {
		return "", errors.New("密码不能包含 | 、换行或控制字符")
	}
	if length := len([]rune(raw)); length < 8 || length > 128 {
		return "", errors.New("密码长度需在 8 到 128 位之间")
	}
	return raw, nil
}

func cloneSignupTask(task *SignupTask) SignupTask {
	if task == nil {
		return SignupTask{}
	}
	snapshot := *task
	snapshot.Phases = append([]SignupPhaseEvent(nil), task.Phases...)
	if task.Probe != nil {
		probe := *task.Probe
		snapshot.Probe = &probe
	}
	return snapshot
}

// summarizeSignupError 把失败原因压成单行并限长，保证任务快照里的原因可读且不夹带多行堆栈。
func summarizeSignupError(errMsg string) string {
	s := strings.TrimSpace(errMsg)
	if idx := strings.Index(s, "\n"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	runes := []rune(s)
	if len(runes) > 200 {
		return string(runes[:200]) + "..."
	}
	return s
}
