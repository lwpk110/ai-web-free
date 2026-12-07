package accounts

import (
	"fmt"
	"sync"
	"time"

	"ai-web-free/httpclient"
	"ai-web-free/httpclient/bogdanfinn"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

// AccountType 账号类型
type AccountType int

const (
	TypeNoAuth AccountType = iota // 匿名设备 UUID
	TypeFree                      // ChatGPT 免费登录账号
	TypePUID                      // ChatGPT 付费/PRO 账号
)

func (t AccountType) String() string {
	switch t {
	case TypeNoAuth:
		return "noauth"
	case TypeFree:
		return "free"
	case TypePUID:
		return "puid"
	}
	return fmt.Sprintf("unknown(%d)", t)
}

// AccountStatus 账号生命周期状态
type AccountStatus int

const (
	StatusPending     AccountStatus = iota // 初始化中
	StatusActive                           // 正常
	StatusExpired                          // Token 过期，可续期
	StatusRateLimited                      // 被限流，等待冷却
	StatusDisabled                         // 手动停用
	StatusBanned                           // 被封禁
	StatusStandby                          // 待命：凭据保留但不参与调度、续期与连接占用
)

func (s AccountStatus) String() string {
	switch s {
	case StatusPending:
		return "pending"
	case StatusActive:
		return "active"
	case StatusExpired:
		return "expired"
	case StatusRateLimited:
		return "rate_limited"
	case StatusDisabled:
		return "disabled"
	case StatusBanned:
		return "banned"
	case StatusStandby:
		return "standby"
	}
	return fmt.Sprintf("unknown(%d)", s)
}

// Account 一个账号 = 完整隔离单元
// 每个账号拥有独立的 TLS Client、代理 IP、浏览器指纹和 WSS 连接
type Account struct {
	ID          string
	ephemeralID string
	Type        AccountType

	// 认证
	Token        string // access_token 或 UUID
	RefreshToken string // 用于自动续期（/auth/refresh）
	SessionToken string // 仅免费账号有，用于续期（/auth/session）
	IsTemporary  bool   // 外部传入 token 临时创建的账号,会被 GC 清理

	// 身份
	PUID             string
	TeamUserID       string
	ChatGPTAccountID string // 来自 JWT: https://api.openai.com/auth.chatgpt_account_id
	Email            string // 来自 JWT: https://api.openai.com/profile.email 或卡密导入邮箱
	Password         string // 卡密账号密码（用于 Playwright 登录提取/续期）
	TOTPSecret       string // 卡密账号 2FA TOTP Base32 密钥
	PlanType         string // 来自 JWT: chatgpt_plan_type (如 free / plus / team)
	Remark           string // 管理员自定义备注

	// 隔离单元（每个账号独立）
	clientMu    sync.Mutex
	Client      httpclient.HttpClient // 专属 TLS Client
	Proxy       string                // 专属代理 IP
	Fingerprint BrowserFingerprint          // 专属指纹

	// WSS (free/puid 有, noauth 无)
	WSSActor interface{} // *WSSActor — 避免 import 循环

	// 状态
	Status             AccountStatus
	ExpiresAt          time.Time
	CooldownUntil      time.Time
	ImageCooldownUntil time.Time
	LastError          string

	// 卡密自动续期状态
	RenewState         string
	RenewCooldownUntil time.Time
	RenewFailures      int
	LastRenewError     string

	// 实时操作进度状态（重登 / 续期 / 测活 / 刷新）
	ActiveAction     string    // "login" | "renew" | "probe" | "refresh" | ""
	ActionPhase      string    // "queued" | "checking_proxy" | "launch_browser" | "open_login" | "enter_email" | "enter_password" | "enter_totp" | "waiting_challenge" | "wait_session_token" | "probing" | "refreshing" | ""
	ActionPhaseLabel string    // 中文阶段描述
	ActionQueuePos   int       // 排队序号（1-based，非排队态为 0）
	ActionTaskID     string    // 关联任务 ID
	ActionStartedAt  time.Time // 当前操作/阶段开始时间

	// 最近一次操作结果回显
	LastAction        string // "login" | "renew" | "probe" | "refresh" | ""
	LastActionOK      bool
	LastActionSummary string
	LastActionAt      time.Time

	// 已探测上游模型缓存
	Models []string

	// 统计
	TotalCalls  int64
	FailedCalls int64
	LastUsed    time.Time
	ActivatedAt time.Time // 最近一次进入热池的时间（用于轮换）
	LastChecked time.Time
	CreatedAt   time.Time
}

func (a *Account) hasEphemeralID() bool {
	return a != nil && a.ephemeralID != "" && a.ID == a.ephemeralID
}

// IsInCooldown reports whether the account is currently in full-request cooldown.
func (a *Account) IsInCooldown(now time.Time) bool {
	return !a.CooldownUntil.IsZero() && now.Before(a.CooldownUntil)
}

// IsImageInCooldown reports whether the account is currently in image-generation cooldown.
func (a *Account) IsImageInCooldown(now time.Time) bool {
	return !a.ImageCooldownUntil.IsZero() && now.Before(a.ImageCooldownUntil)
}

// BrowserFingerprint 浏览器指纹（所有参数自洽配套）
type BrowserFingerprint struct {
	OaiDeviceID         string
	OaiSessionID        string
	UserAgent           string
	ScreenWidth         int
	ScreenHeight        int
	HardwareConcurrency int
	Platform            string
	TLSProfileName      string // 对应 bogdanfinn profiles 名称
}

// NewAccount 创建新账号
func NewAccount(id string, acctType AccountType, token string) *Account {
	now := time.Now()
	acct := &Account{
		ID:        id,
		Type:      acctType,
		Token:     token,
		Status:    StatusPending,
		CreatedAt: now,
	}
	acct.SyncJWTMetadata()
	return acct
}

// SyncJWTMetadata 从当前 Token 解析并同步 JWT 元信息（AccountID、Email、PlanType、ExpiresAt）
func (a *Account) SyncJWTMetadata() {
	if a == nil || a.Token == "" {
		return
	}
	if id := ExtractChatGPTAccountID(a.Token); id != "" {
		a.ChatGPTAccountID = id
	}
	if email := ExtractEmail(a.Token); email != "" {
		a.Email = email
	}
	if plan := ExtractPlanType(a.Token); plan != "" {
		a.PlanType = plan
	}
	if exp := ExtractExpiresAt(a.Token); !exp.IsZero() {
		a.ExpiresAt = exp
	}
}

// EnsureClient 确保专属 TLS Client 已初始化（懒加载入口）
func (a *Account) EnsureClient() error {
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	if a.Client != nil {
		return nil
	}
	return a.initClientLocked()
}

// InitClient 创建专属 TLS Client
func (a *Account) InitClient() error {
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	return a.initClientLocked()
}

func (a *Account) initClientLocked() error {
	if a.Client != nil {
		return nil
	}
	opts := []tls_client.HttpClientOption{
		tls_client.WithCookieJar(tls_client.NewCookieJar()),
		tls_client.WithTimeoutSeconds(600),
	}

	// 绑定指纹画像
	profile := resolveTLSProfile(a.Fingerprint.TLSProfileName)
	opts = append(opts, tls_client.WithClientProfile(profile))

	// 创建底层 client
	baseClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	if err != nil {
		return err
	}
	tlsClient := &bogdanfinn.TlsClient{Client: baseClient}

	// 设代理
	if a.Proxy != "" {
		if err := tlsClient.SetProxy(a.Proxy); err != nil {
			return err
		}
	}

	a.Client = tlsClient
	return nil
}

// resolveTLSProfile 映射指纹画像名到 tls-client profile
func resolveTLSProfile(name string) profiles.ClientProfile {
	switch name {
	case "chrome_150":
		return profiles.Chrome_150
	case "safari_16_0":
		return profiles.Safari_16_0
	case "safari_ios_18_5":
		return profiles.Safari_IOS_18_5
	case "safari_ios_17_0":
		return profiles.Safari_IOS_17_0
	case "safari_ipad_15_6":
		return profiles.Safari_Ipad_15_6
	default:
		return profiles.Chrome_150
	}
}
