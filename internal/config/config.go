package config

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ServerHost               string
	ServerPort               string
	TLSCert                  string
	TLSKey                   string
	Authorization            string
	AdminToken               string
	BaseURL                  string
	APIReverseProxy          string
	FilesReverseProxy        string
	StreamMode               bool
	MaxContinueCount         int
	ChatContextTokens          int
	ChatFirstTokenTimeout      time.Duration
	EnableHistory            bool
	EnableExternalToken      bool // 是否接受外部传入的 accessToken
	ToolCallingEnabled       bool
	RefusalRetries           int
	DebugToolLog             string
	FreeAccounts             bool
	FreeAccountsNum          int
	ProxyURL                 string
	HTTPProxy                string
	DebugSentinel            bool
	AuditLogFile             string
	AuditLogMaxMB            int
	KamiAutoRenew            bool
	KamiHeadless             bool
	PromptSyncIntervalHours  int
	PromptPlazaFile          string
	DatabaseURL              string
	DBMaterializeEnabled     bool
	DBLocalPath              string
	DBSyncPushInterval       time.Duration
	DBSyncPullInterval       time.Duration
	DBSyncBatchSize          int
	DBSyncTimeout            time.Duration
	StorageDir               string
	SiliconFlowAPIKey        string
	DashScopeAPIKey          string
	GrokSSOCookies           string
	GrokCredentialLLMEnabled bool
	GrokCredentialLLMModel   string
	LocalTTSBaseURL          string
	LocalTTSAPIKey           string
	LocalTTSModel            string
	RenderServiceURL         string
	QiniuAccessKey           string
	QiniuSecretKey           string
	QiniuBucket              string
	QiniuDomain              string
	QiniuRegion              string
	QiniuUploadURL           string
	AppProfile               string
	ClashSubURL                string
	ClashSubProfile            string
	ClashMultiportEnabled      bool
	ClashMultiportHost         string
	ClashMultiportStart        int
	ClashMultiportMax          int
	ClashExcludeRegex          string
	ClashPriorityRegions       string
	MihomoConfigPath           string
	MihomoAPIURL               string
	MihomoAPISecret            string
	MihomoInterfaceName        string
	ClashSyncIntervalHours     int
	ProxyBreakerFailThreshold  int
	ProxyBreakerCooldownSec    int
	ProxyBreakerBackoffEnabled bool
	ProxyBreakerMaxCooldownSec int
	ProxySingleNodeProtect     bool
	ProxyProbeURL              string
	ProxyProbeTimeoutSec       int
	DataRoot                 string
	DataSource               string
	WorktreeDir              string
	IsWorktree               bool
	LockFile                 string
}

// ApplyRuntimePaths 将相对运行态路径统一锚定到解析后的 DataRoot，并记录来源元数据。
func (c *Config) ApplyRuntimePaths(rp RuntimePaths) {
	if c == nil {
		return
	}
	c.DataRoot = rp.DataRoot
	c.DataSource = rp.Source
	c.WorktreeDir = rp.WorkDir
	c.IsWorktree = rp.IsWorktree
	c.LockFile = rp.LockFile

	if strings.TrimSpace(c.DatabaseURL) == "" {
		c.DatabaseURL = "data/ai-web-free.db"
	}
	c.DatabaseURL = rp.ResolvePath(c.DatabaseURL)

	if strings.TrimSpace(c.DBLocalPath) == "" {
		c.DBLocalPath = "data/ai-web-free.db"
	}
	c.DBLocalPath = rp.ResolvePath(c.DBLocalPath)

	if strings.TrimSpace(c.StorageDir) == "" {
		c.StorageDir = "data/storage"
	}
	c.StorageDir = rp.ResolvePath(c.StorageDir)

	if strings.TrimSpace(c.AuditLogFile) != "" {
		c.AuditLogFile = rp.ResolvePath(c.AuditLogFile)
	}
	if strings.TrimSpace(c.PromptPlazaFile) != "" {
		c.PromptPlazaFile = rp.ResolvePath(c.PromptPlazaFile)
	}
	if strings.TrimSpace(c.DebugToolLog) != "" {
		c.DebugToolLog = rp.ResolvePath(c.DebugToolLog)
	}
	if p := strings.TrimSpace(c.MihomoConfigPath); p != "" && !strings.HasPrefix(p, "/") {
		c.MihomoConfigPath = rp.ResolvePath(p)
	}
}

func Load() Config {
	return Config{
		ServerHost:               getEnv("SERVER_HOST", "0.0.0.0"),
		ServerPort:               getEnvWithFallback("SERVER_PORT", "PORT", "18080"),
		TLSCert:                  os.Getenv("TLS_CERT"),
		TLSKey:                   os.Getenv("TLS_KEY"),
		Authorization:            os.Getenv("Authorization"),
		AdminToken:               os.Getenv("ADMIN_TOKEN"),
		BaseURL:                  getEnv("BASE_URL", "https://chatgpt.com/backend-api"),
		APIReverseProxy:          os.Getenv("API_REVERSE_PROXY"),
		FilesReverseProxy:        os.Getenv("FILES_REVERSE_PROXY"),
		StreamMode:               getBoolEnv("STREAM_MODE", true),
		MaxContinueCount:         getIntEnv("MAX_CONTINUE_COUNT", 3),
		ChatContextTokens:          getIntEnv("CHAT_CONTEXT_TOKENS", 0),
		ChatFirstTokenTimeout:      getDurationEnv("CHAT_FIRST_TOKEN_TIMEOUT", 120*time.Second),
		EnableHistory:            getBoolEnv("ENABLE_HISTORY", false),
		EnableExternalToken:      getBoolEnv("ENABLE_EXTERNAL_TOKEN", true),
		ToolCallingEnabled:       getBoolEnv("TOOL_CALLING_ENABLED", true),
		RefusalRetries:           getIntEnv("REFUSAL_RETRIES", 3),
		DebugToolLog:             os.Getenv("DEBUG_TOOL_LOG"),
		FreeAccounts:             getBoolEnv("FREE_ACCOUNTS", false),
		FreeAccountsNum:          getIntEnv("FREE_ACCOUNTS_NUM", 1024),
		ProxyURL:                 os.Getenv("PROXY_URL"),
		HTTPProxy:                os.Getenv("http_proxy"),
		DebugSentinel:            getBoolEnv("DEBUG_SENTINEL", false),
		AuditLogFile:             os.Getenv("AUDIT_LOG_FILE"),
		AuditLogMaxMB:            getIntEnv("AUDIT_LOG_MAX_MB", 10),
		KamiAutoRenew:            getBoolEnv("KAMI_AUTO_RENEW", true),
		KamiHeadless:             getKamiHeadlessDefault(),
		PromptSyncIntervalHours:  getIntEnv("PROMPT_SYNC_INTERVAL_HOURS", 6),
		PromptPlazaFile:          os.Getenv("PROMPT_PLAZA_FILE"),
		DatabaseURL:              getEnvWithFallback("DATABASE_URL", "DB_DSN", "data/ai-web-free.db"),
		DBMaterializeEnabled:     getBoolEnv("DB_MATERIALIZE_ENABLED", false),
		DBLocalPath:              getEnv("DB_LOCAL_PATH", "data/ai-web-free.db"),
		DBSyncPushInterval:       getDurationEnv("DB_SYNC_PUSH_INTERVAL", 5*time.Second),
		DBSyncPullInterval:       getDurationEnv("DB_SYNC_PULL_INTERVAL", 0),
		DBSyncBatchSize:          getIntEnv("DB_SYNC_BATCH_SIZE", 100),
		DBSyncTimeout:            getDurationEnv("DB_SYNC_TIMEOUT", 30*time.Second),
		StorageDir:               getEnv("STORAGE_DIR", "data/storage"),
		SiliconFlowAPIKey:        os.Getenv("SILICONFLOW_API_KEY"),
		DashScopeAPIKey:          os.Getenv("DASHSCOPE_API_KEY"),
		GrokSSOCookies:           os.Getenv("GROK_SSO_COOKIES"),
		GrokCredentialLLMEnabled: getBoolEnv("GROK_CREDENTIAL_LLM_ENABLED", false),
		GrokCredentialLLMModel:   getEnv("GROK_CREDENTIAL_LLM_MODEL", "deepseek-ai/DeepSeek-R1-Distill-Qwen-7B"),
		LocalTTSBaseURL:          getEnvWithFallback("LOCAL_TTS_BASE_URL", "CUSTOM_TTS_BASE_URL", ""),
		LocalTTSAPIKey:           getEnvWithFallback("LOCAL_TTS_API_KEY", "CUSTOM_TTS_API_KEY", ""),
		LocalTTSModel:            getEnvWithFallback("LOCAL_TTS_MODEL", "CUSTOM_TTS_MODEL", "kokoro"),
		RenderServiceURL:         os.Getenv("RENDER_SERVICE_URL"),
		QiniuAccessKey:           os.Getenv("QINIU_ACCESS_KEY"),
		QiniuSecretKey:           os.Getenv("QINIU_SECRET_KEY"),
		QiniuBucket:              getEnv("QINIU_BUCKET", "ai-web-free-storage"),
		QiniuDomain:              os.Getenv("QINIU_DOMAIN"),
		QiniuRegion:              getEnv("QINIU_REGION", "z0"),
		QiniuUploadURL:           getEnv("QINIU_UPLOAD_URL", "https://upload.qiniup.com"),
		AppProfile:               NormalizeProfile(getEnvWithFallback("APP_PROFILE", "PROFILE", "home")),
		ClashSubURL:                strings.TrimSpace(os.Getenv("CLASH_SUB_URL")),
		ClashSubProfile:            NormalizeProfile(getEnv("CLASH_SUB_PROFILE", "vps")),
		ClashMultiportEnabled:      getBoolEnv("CLASH_MULTIPORT_ENABLED", false),
		ClashMultiportHost:         getEnv("CLASH_MULTIPORT_HOST", "127.0.0.1"),
		ClashMultiportStart:        getIntEnv("CLASH_MULTIPORT_START", 20001),
		ClashMultiportMax:          getIntEnv("CLASH_MULTIPORT_MAX", 40),
		ClashExcludeRegex:          getEnv("CLASH_EXCLUDE_REGEX", `(?i)(剩余|流量|到期|官网|重置|群|套餐|网址|失联|维护|测试|CN|中国|HK|香港|MO|澳门|RU|俄罗斯|BY|白俄罗斯|IR|伊朗|KP|朝鲜)`),
		ClashPriorityRegions:       getEnv("CLASH_PRIORITY_REGIONS", "US,JP,SG,TW,KR,DE,UK,NL,CA,AU"),
		MihomoConfigPath:           getEnv("MIHOMO_CONFIG_PATH", DefaultMihomoConfigPath()),
		MihomoAPIURL:               getEnv("MIHOMO_API_URL", "http://127.0.0.1:9090"),
		MihomoAPISecret:            strings.TrimSpace(os.Getenv("MIHOMO_API_SECRET")),
		MihomoInterfaceName:        strings.TrimSpace(os.Getenv("MIHOMO_INTERFACE_NAME")),
		ClashSyncIntervalHours:     getIntEnv("CLASH_SYNC_INTERVAL_HOURS", 12),
		ProxyBreakerFailThreshold:  getIntEnv("PROXY_BREAKER_FAIL_THRESHOLD", 3),
		ProxyBreakerCooldownSec:    getIntEnv("PROXY_BREAKER_COOLDOWN_SEC", 60),
		ProxyBreakerBackoffEnabled: getBoolEnv("PROXY_BREAKER_BACKOFF_ENABLED", true),
		ProxyBreakerMaxCooldownSec: getIntEnv("PROXY_BREAKER_MAX_COOLDOWN_SEC", 300),
		ProxySingleNodeProtect:     getBoolEnv("PROXY_SINGLE_NODE_PROTECT", true),
		ProxyProbeURL:              getEnv("PROXY_PROBE_URL", "https://chatgpt.com/cdn-cgi/trace"),
		ProxyProbeTimeoutSec:       getIntEnv("PROXY_PROBE_TIMEOUT_SEC", 6),
	}
}

// NormalizeProfile 规范化运行时 Profile 名称（空值默认回退为 "home"）。
func NormalizeProfile(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return "home"
	}
	return p
}

// DefaultMihomoConfigPath 返回当前操作系统的默认 Mihomo 配置文件路径：
// Windows 默认 data/mihomo.yaml（经 RuntimePaths 锚定至 <DataRoot>\data\mihomo.yaml），
// Linux/macOS 等类 Unix 系统保持 /etc/mihomo/config.yaml。
func DefaultMihomoConfigPath() string {
	return defaultMihomoConfigPathForOS(runtime.GOOS)
}

func defaultMihomoConfigPathForOS(goos string) string {
	if goos == "windows" {
		return "data/mihomo.yaml"
	}
	return "/etc/mihomo/config.yaml"
}

// IsPOSIXDriveRelativeOnWindows 判断路径是否为 Windows 上无盘符的 POSIX 根路径（如 /etc/mihomo/config.yaml）。
// 在 Windows 上这类路径会隐式解析到当前工作目录所在盘符（例如 D:\etc\mihomo\config.yaml），不应视为本地有效配置路径。
func IsPOSIXDriveRelativeOnWindows(raw string) bool {
	return isPOSIXDriveRelativeForOS(runtime.GOOS, raw)
}

func isPOSIXDriveRelativeForOS(goos, raw string) bool {
	if goos != "windows" {
		return false
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return false
	}
	return strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`)
}

// ResolveMihomoConfigPath 将 Mihomo 配置文件路径解析为当前平台安全可用的本地路径：
// - Windows 下空路径或 Linux 风格路径（如 /etc/mihomo/config.yaml）自动回退到 data/mihomo.yaml；
// - 相对路径在提供 dataRoot 时锚定到 dataRoot。
func ResolveMihomoConfigPath(rawPath, dataRoot string) string {
	return resolveMihomoConfigPathForOS(runtime.GOOS, rawPath, dataRoot)
}

func resolveMihomoConfigPathForOS(goos, rawPath, dataRoot string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || isPOSIXDriveRelativeForOS(goos, trimmed) {
		trimmed = defaultMihomoConfigPathForOS(goos)
	}
	if goos != "windows" && strings.HasPrefix(trimmed, "/") {
		return path.Clean(trimmed)
	}
	root := strings.TrimSpace(dataRoot)
	if root != "" {
		if goos == "windows" {
			if !isWindowsAbsPath(trimmed) {
				return filepath.Join(filepath.Clean(root), filepath.FromSlash(trimmed))
			}
			return filepath.Clean(trimmed)
		}
		if !filepath.IsAbs(trimmed) {
			return filepath.Join(filepath.Clean(root), trimmed)
		}
	}
	if goos == "windows" {
		return filepath.Clean(filepath.FromSlash(trimmed))
	}
	return filepath.Clean(trimmed)
}

func isWindowsAbsPath(p string) bool {
	if len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

func getEnv(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}

func getEnvWithFallback(key, fallbackKey, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	if v := os.Getenv(fallbackKey); v != "" {
		return v
	}
	return defaultVal
}

func getBoolEnv(key string, defaultVal bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return defaultVal
	}
	return b
}

func getIntEnv(key string, defaultVal int) int {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return defaultVal
	}
	return n
}

func getDurationEnv(key string, defaultVal time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return defaultVal
	}
	if d, err := time.ParseDuration(v); err == nil {
		if d < 0 {
			return defaultVal
		}
		return d
	}
	if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	return defaultVal
}

func getKamiHeadlessDefault() bool {
	if v := os.Getenv("KAMI_HEADLESS"); v != "" {
		return strings.EqualFold(v, "true") || v == "1"
	}
	// 在无图形环境（如无 DISPLAY 的 Linux 生产容器）下默认无头；桌面/调试环境下默认有头以方便人工过盾与封号呈现
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" {
		return true
	}
	return false
}
