package provider

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"ai-web-free/httpclient"
	"ai-web-free/httpclient/bogdanfinn"
	"ai-web-free/internal/accounts"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/proxy"

	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	ErrNoGeminiAccountAvailable = errors.New("no active gemini account available in pool")
)

var placeholderGeminiEmailRe = regexp.MustCompile(`^gemini-\d+@google\.local$`)

type geminiAccount struct {
	ID                 string
	Email              string
	AccountName        string
	ExternalUserID     string
	ProfileMeta        string
	Remark             string
	Cookie             string
	Proxy              string
	TLSProfile         string
	Tier               string // "free" | "pro" | "ultra"
	FlowAccess         bool
	FlowCredits        int
	ProfileDir         string
	SNlM0eReady        bool
	SNlM0eSyncedAt     string
	BLPresent          bool
	FSIDPresent        bool
	Status             string // "active" | "disabled" | "rate_limited" | "expired" | "banned" | "standby"
	LastError          string
	CooldownUntil      time.Time
	ImageCooldownUntil time.Time
	TotalCalls         int64
	FailedCalls        int64
	LastChecked        time.Time
	CreatedAt          time.Time

	clientMu sync.Mutex
	client   httpclient.HttpClient
}

type geminiProfileMetaPayload struct {
	Source           string `json:"source,omitempty"`
	Tier             string `json:"tier,omitempty"`
	FlowAccess       bool   `json:"flow_access"`
	FlowCredits      int    `json:"flow_credits,omitempty"`
	ProfileDir       string `json:"profile_dir,omitempty"`
	ProfileDirExists bool   `json:"profile_dir_exists"`
	TLSProfile       string `json:"tls_profile,omitempty"`
	StickyProxy      string `json:"sticky_proxy,omitempty"`
	PSIDTSRotatedAt  string `json:"psidts_rotated_at,omitempty"`
	SyncedAt         string `json:"synced_at,omitempty"`
	Has1PSID         bool   `json:"has_1psid"`
	Has1PSIDTS       bool   `json:"has_1psidts"`
	Has1PSIDCC       bool   `json:"has_1psidcc"`
	HasSID           bool   `json:"has_sid"`
	HasSAPISID       bool   `json:"has_sapisid"`
	HasLabsSession   bool   `json:"has_labs_session"`
	SNlM0eReady      bool   `json:"snlm0e_ready"`
	SNlM0eSyncedAt   string `json:"snlm0e_synced_at,omitempty"`
	BLPresent        bool   `json:"bl_present"`
	FSIDPresent      bool   `json:"fsid_present"`
}

type geminiProfileInfo struct {
	Email          string
	AccountName    string
	ExternalUserID string
	Tier           string
	FlowAccess     bool
	FlowCredits    int
	SNlM0eReady    bool
	BLPresent      bool
	FSIDPresent    bool
	Cookie         string
	ProfileMeta    string
}

type geminiBrowserLoginResult struct {
	AccountID  string
	Cookie     string
	Count      int
	Profile    geminiProfileInfo
	ProfileDir string
}

// GeminiProvider Google Gemini Web (gemini.google.com) 与 Google Labs Flow/Whisk (labs.google/fx) 免费/Pro 号池插件
type GeminiProvider struct {
	mu             sync.RWMutex
	geminiBaseURL  string
	rotateBaseURL  string
	uploadBaseURL  string
	flowBaseURL    string
	flowAPIBaseURL string
	accounts       []*geminiAccount
	idx            int
	proxyPool      *proxy.Pool
	dbOverride     *gorm.DB
	skipDB         bool

	modelMu        sync.RWMutex
	cachedModels   []string
	modelsCachedAt time.Time

	browserLocksMu sync.Mutex
	browserLocks   map[string]*sync.Mutex

	probeTaskMu     sync.RWMutex
	activeProbeTask *ProbeTask

	browserLoginFn      func(ctx context.Context, accountID, targetURL, proxyURL string) (geminiBrowserLoginResult, error)
	openBrowserFn       func(ctx context.Context, acct *geminiAccount, targetURL string) (string, error)
	syncProfileFn       func(ctx context.Context, acct *geminiAccount) (geminiProfileInfo, error)
	flowRecaptchaFn     func(ctx context.Context, acct *geminiAccount, flowURL, siteKey, action string) (string, error)
	httpClientFn        func(proxyURL, tlsProfile string) (httpclient.HttpClient, error)
	listChromeProfilesFn func() []LocalChromeProfile
	extractCDPFn         func(ctx context.Context, debugURL string) (geminiBrowserLoginResult, error)
	extractProfileCDPFn  func(ctx context.Context, browser, userDataDir, profileDir string) (geminiBrowserLoginResult, error)
	findBrowserExeFn     func(browser string) (string, error)
	probeDebugPortFn     func(ctx context.Context, debugURL string) bool
	startDebugBrowserFn  func(ctx context.Context, exePath string, args []string, port int) error
}

// NewGeminiProvider 创建 GeminiProvider 实例并从数据库恢复历史账号
func NewGeminiProvider(pPool *proxy.Pool) *GeminiProvider {
	p := &GeminiProvider{
		geminiBaseURL:  "https://gemini.google.com",
		rotateBaseURL:  "https://accounts.google.com",
		uploadBaseURL:  "https://content-push.clients6.google.com",
		flowBaseURL:    "https://labs.google/fx",
		flowAPIBaseURL: "https://aisandbox-pa.googleapis.com",
		proxyPool:      pPool,
		browserLocks:   make(map[string]*sync.Mutex),
	}
	p.loadFromDatabase()
	if p.Stats().Active > 0 {
		p.cachedModels = defaultGeminiModels()
		p.modelsCachedAt = time.Now()
	}
	return p
}

func defaultGeminiModels() []string {
	return []string{
		"gemini-2.5-flash",
		"gemini-2.5-pro",
		"gemini-3-flash",
		"gemini-3-pro",
		"gemini-2.5-flash-image",
		"gemini-3-pro-image",
		"imagen-3",
		"imagen-4",
		"nano-banana",
		"veo-3",
		"veo-3-fast",
		"veo-2",
		"veo-3-flow",
		"veo-2-flow",
	}
}

func newGeminiAccountID() string {
	return "gemini_acct_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
}

func isPlaceholderGeminiEmail(email string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(email))
	return trimmed == "" || placeholderGeminiEmailRe.MatchString(trimmed)
}

func nextPlaceholderGeminiEmail(list []*geminiAccount) string {
	used := make(map[string]bool, len(list))
	for _, a := range list {
		if a != nil && a.Email != "" {
			used[strings.ToLower(strings.TrimSpace(a.Email))] = true
		}
	}
	for n := 1; ; n++ {
		cand := fmt.Sprintf("gemini-%d@google.local", n)
		if !used[cand] {
			return cand
		}
	}
}

func pickGeminiTLSProfile(accountID string) string {
	if len(accounts.DefaultProfiles) == 0 {
		return "chrome_150"
	}
	sum := sha256.Sum256([]byte(accountID))
	idx := int(binary.BigEndian.Uint32(sum[:4])) % len(accounts.DefaultProfiles)
	name := accounts.DefaultProfiles[idx].TLSProfileName
	if name == "" {
		return "chrome_150"
	}
	return name
}

func resolveGeminiTLSClientProfile(name string) profiles.ClientProfile {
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

func geminiUserAgentForProfile(tlsProfile string) string {
	for _, prof := range accounts.DefaultProfiles {
		if prof.TLSProfileName == tlsProfile && prof.UserAgent != "" {
			return prof.UserAgent
		}
	}
	return "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
}

func (p *GeminiProvider) getDB() *gorm.DB {
	if p.skipDB {
		return nil
	}
	if p.dbOverride != nil {
		return p.dbOverride
	}
	return db.GetDB()
}

func (p *GeminiProvider) ensureHTTPClient(acct *geminiAccount) (httpclient.HttpClient, error) {
	if acct == nil {
		return nil, errors.New("nil gemini account")
	}
	acct.clientMu.Lock()
	defer acct.clientMu.Unlock()
	if acct.client != nil {
		return acct.client, nil
	}
	if acct.TLSProfile == "" {
		acct.TLSProfile = pickGeminiTLSProfile(acct.ID)
	}
	if p.httpClientFn != nil {
		c, err := p.httpClientFn(acct.Proxy, acct.TLSProfile)
		if err != nil {
			return nil, err
		}
		acct.client = c
		return c, nil
	}
	opts := []tls_client.HttpClientOption{
		tls_client.WithCookieJar(tls_client.NewCookieJar()),
		tls_client.WithTimeoutSeconds(180),
		tls_client.WithClientProfile(resolveGeminiTLSClientProfile(acct.TLSProfile)),
	}
	baseClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	if err != nil {
		return nil, err
	}
	tlsClient := &bogdanfinn.TlsClient{Client: baseClient}
	if strings.TrimSpace(acct.Proxy) != "" {
		if err := tlsClient.SetProxy(strings.TrimSpace(acct.Proxy)); err != nil {
			return nil, err
		}
	}
	acct.client = tlsClient
	return tlsClient, nil
}

func (p *GeminiProvider) resetHTTPClient(acct *geminiAccount) {
	if acct == nil {
		return
	}
	acct.clientMu.Lock()
	acct.client = nil
	acct.clientMu.Unlock()
}

func (p *GeminiProvider) assignStickyProxyIfNeeded(acct *geminiAccount) {
	if acct == nil || p.proxyPool == nil {
		return
	}
	if strings.TrimSpace(acct.Proxy) != "" {
		if p.proxyPool.Contains(acct.Proxy) && p.proxyPool.IsHealthy(acct.Proxy) {
			return
		}
		// 仅当既有绑定节点不在健康池或触发熔断时，才尝试迁移至健康替代节点
		if p.proxyPool.Contains(acct.Proxy) && !p.proxyPool.IsHealthy(acct.Proxy) {
			if replacement := p.proxyPool.AllocateHealthy(nil); replacement != "" {
				acct.Proxy = replacement
				p.resetHTTPClient(acct)
			}
		}
		return
	}
	if allocated := p.proxyPool.AllocateHealthy(nil); allocated != "" {
		acct.Proxy = allocated
	} else if allocated := p.proxyPool.Allocate(); allocated != "" {
		acct.Proxy = allocated
	}
}

func (p *GeminiProvider) acquireBrowserLock(accountID string) func() {
	key := strings.TrimSpace(accountID)
	if key == "" {
		key = "__default__"
	}
	p.browserLocksMu.Lock()
	mu, ok := p.browserLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		p.browserLocks[key] = mu
	}
	p.browserLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func (p *GeminiProvider) loadFromDatabase() {
	database := p.getDB()
	if database == nil {
		return
	}
	var records []db.ProviderAccountRecord
	if err := database.Where("provider = ?", "gemini").Order("created_at asc").Find(&records).Error; err != nil {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	existingIDs := make(map[string]bool, len(p.accounts))
	existingEmails := make(map[string]bool, len(p.accounts))
	for _, a := range p.accounts {
		existingIDs[a.ID] = true
		if a.Email != "" {
			existingEmails[strings.ToLower(strings.TrimSpace(a.Email))] = true
		}
	}

	for _, r := range records {
		emailKey := strings.ToLower(strings.TrimSpace(r.Email))
		if existingIDs[r.ID] || (emailKey != "" && !isPlaceholderGeminiEmail(emailKey) && existingEmails[emailKey]) {
			continue
		}
		acct := &geminiAccount{
			ID:             r.ID,
			Email:          r.Email,
			AccountName:    r.AccountName,
			ExternalUserID: r.ExternalUserID,
			ProfileMeta:    r.ProfileMeta,
			Remark:         r.Remark,
			Cookie:         r.Cookie,
			Proxy:          r.Proxy,
			Status:         r.Status,
			LastError:      r.LastError,
			TotalCalls:     r.TotalCalls,
			FailedCalls:    r.FailedCalls,
			CreatedAt:      r.CreatedAt,
		}
		if r.LastChecked != nil {
			acct.LastChecked = *r.LastChecked
		}
		hydrateGeminiAccountFromProfileMeta(acct)
		if acct.TLSProfile == "" {
			acct.TLSProfile = pickGeminiTLSProfile(acct.ID)
		}
		if acct.Status == "" {
			acct.Status = "active"
		}
		p.assignStickyProxyIfNeeded(acct)
		p.accounts = append(p.accounts, acct)
		existingIDs[acct.ID] = true
		if emailKey != "" {
			existingEmails[emailKey] = true
		}
	}
}

func hydrateGeminiAccountFromProfileMeta(acct *geminiAccount) {
	if acct == nil || strings.TrimSpace(acct.ProfileMeta) == "" {
		return
	}
	var meta geminiProfileMetaPayload
	if json.Unmarshal([]byte(acct.ProfileMeta), &meta) == nil {
		if meta.Tier != "" {
			acct.Tier = meta.Tier
		}
		acct.FlowAccess = meta.FlowAccess
		acct.FlowCredits = meta.FlowCredits
		if meta.ProfileDir != "" {
			acct.ProfileDir = meta.ProfileDir
		}
		if meta.TLSProfile != "" {
			acct.TLSProfile = meta.TLSProfile
		}
		if acct.Proxy == "" && meta.StickyProxy != "" {
			acct.Proxy = meta.StickyProxy
		}
		if meta.SNlM0eReady {
			acct.SNlM0eReady = true
		}
		if meta.SNlM0eSyncedAt != "" {
			acct.SNlM0eSyncedAt = meta.SNlM0eSyncedAt
		}
		if meta.BLPresent {
			acct.BLPresent = true
		}
		if meta.FSIDPresent {
			acct.FSIDPresent = true
		}
	}
}

func computeGeminiCookieFlags(cookieStr string) (has1PSID, has1PSIDTS, has1PSIDCC, hasSID, hasSAPISID, hasLabsSession bool) {
	m := parseCookieMap(cookieStr)
	has1PSID = m["__Secure-1PSID"] != ""
	has1PSIDTS = m["__Secure-1PSIDTS"] != ""
	has1PSIDCC = m["__Secure-1PSIDCC"] != ""
	hasSID = m["SID"] != ""
	hasSAPISID = m["SAPISID"] != ""
	hasLabsSession = m["__Secure-next-auth.session-token"] != "" || m["next-auth.session-token"] != ""
	return
}

func geminiProfileDirExistsOnDisk(acct *geminiAccount) (string, bool) {
	if acct == nil {
		return "", false
	}
	dir := strings.TrimSpace(acct.ProfileDir)
	if dir != "" {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir, true
		}
	}
	if existing := geminiProfileDirIfExists(acct.ID); existing != "" {
		return existing, true
	}
	return dir, false
}

func buildGeminiProfileMeta(source string, acct *geminiAccount) string {
	dir, dirExists := geminiProfileDirExistsOnDisk(acct)
	has1PSID, has1PSIDTS, has1PSIDCC, hasSID, hasSAPISID, hasLabs := computeGeminiCookieFlags(acct.Cookie)
	meta := geminiProfileMetaPayload{
		Source:           source,
		Tier:             acct.Tier,
		FlowAccess:       acct.FlowAccess,
		FlowCredits:      acct.FlowCredits,
		ProfileDir:       dir,
		ProfileDirExists: dirExists,
		TLSProfile:       acct.TLSProfile,
		StickyProxy:      acct.Proxy,
		PSIDTSRotatedAt:  "",
		Has1PSID:         has1PSID,
		Has1PSIDTS:       has1PSIDTS,
		Has1PSIDCC:       has1PSIDCC,
		HasSID:           hasSID,
		HasSAPISID:       hasSAPISID,
		HasLabsSession:   hasLabs,
		SNlM0eReady:      acct.SNlM0eReady,
		SNlM0eSyncedAt:   acct.SNlM0eSyncedAt,
		BLPresent:        acct.BLPresent,
		FSIDPresent:      acct.FSIDPresent,
	}
	if acct.ProfileMeta != "" {
		var prev geminiProfileMetaPayload
		if json.Unmarshal([]byte(acct.ProfileMeta), &prev) == nil {
			if meta.Source == "" {
				meta.Source = prev.Source
			}
			if meta.Tier == "" {
				meta.Tier = prev.Tier
			}
			if !meta.FlowAccess && prev.FlowAccess {
				meta.FlowAccess = prev.FlowAccess
			}
			if meta.FlowCredits == 0 && prev.FlowCredits > 0 {
				meta.FlowCredits = prev.FlowCredits
			}
			if meta.ProfileDir == "" {
				meta.ProfileDir = prev.ProfileDir
			}
			if meta.TLSProfile == "" {
				meta.TLSProfile = prev.TLSProfile
			}
			if meta.StickyProxy == "" {
				meta.StickyProxy = prev.StickyProxy
			}
			meta.PSIDTSRotatedAt = prev.PSIDTSRotatedAt
			if source == "" && prev.SyncedAt != "" {
				meta.SyncedAt = prev.SyncedAt
			}
			if !meta.SNlM0eReady && prev.SNlM0eReady {
				meta.SNlM0eReady = true
			}
			if meta.SNlM0eSyncedAt == "" {
				meta.SNlM0eSyncedAt = prev.SNlM0eSyncedAt
			}
			if !meta.BLPresent && prev.BLPresent {
				meta.BLPresent = true
			}
			if !meta.FSIDPresent && prev.FSIDPresent {
				meta.FSIDPresent = true
			}
		}
	}
	if meta.SyncedAt == "" {
		meta.SyncedAt = time.Now().UTC().Format(time.RFC3339)
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return acct.ProfileMeta
	}
	return string(raw)
}

func (p *GeminiProvider) saveAccountToDB(acct *geminiAccount) {
	database := p.getDB()
	if database == nil || acct == nil {
		return
	}
	now := time.Now()
	if acct.CreatedAt.IsZero() {
		acct.CreatedAt = now
	}
	acct.ProfileMeta = buildGeminiProfileMeta("", acct)
	rec := db.ProviderAccountRecord{
		ID:             acct.ID,
		Provider:       "gemini",
		Email:          acct.Email,
		AccountName:    acct.AccountName,
		ExternalUserID: acct.ExternalUserID,
		ProfileMeta:    acct.ProfileMeta,
		Remark:         acct.Remark,
		Cookie:         acct.Cookie,
		Proxy:          acct.Proxy,
		Status:         acct.Status,
		LastError:      acct.LastError,
		TotalCalls:     acct.TotalCalls,
		FailedCalls:    acct.FailedCalls,
		CreatedAt:      acct.CreatedAt,
		UpdatedAt:      now,
	}
	if !acct.LastChecked.IsZero() {
		t := acct.LastChecked
		rec.LastChecked = &t
	}
	_ = database.Save(&rec).Error
}

func (p *GeminiProvider) deleteAccountFromDB(id string) {
	database := p.getDB()
	if database == nil {
		return
	}
	_ = database.Where("provider = ? AND (id = ? OR email = ?)", "gemini", id, id).Delete(&db.ProviderAccountRecord{}).Error
}

func defaultGeminiImageModels() []string {
	return []string{
		"gemini-2.5-flash-image",
		"gemini-3-pro-image",
		"imagen-3",
		"imagen-4",
		"nano-banana",
	}
}

// ImageCapableCount 返回当前可用于生图的 Gemini 活跃账号数。
func (p *GeminiProvider) ImageCapableCount() int {
	if p == nil {
		return 0
	}
	return p.Stats().Active
}

func (p *GeminiProvider) Descriptor() ProviderDescriptor {
	active := p.Stats().Active
	var models []string
	var imageModels []string
	if active > 0 {
		models = p.CachedModels()
		if len(models) == 0 {
			models = defaultGeminiModels()
		}
		imageModels = defaultGeminiImageModels()
	}
	caps := []string{
		"chat",
		"image_generation",
		"image_edit",
		"video_generation",
		"file_upload",
	}
	return ProviderDescriptor{
		ID:                    "gemini",
		Name:                  "Google Gemini & Flow",
		Vendor:                "Google",
		Status:                "enabled",
		Version:               "1.0.0",
		Description:           "Google Gemini Web 与 Labs Flow/Whisk 号池插件（支持持久化本地浏览器授权、Nano Banana/Imagen 生图编辑、Veo 2/3 视频生成与粘性代理指纹隔离）",
		SupportedAccountTypes: []string{"cookie", "local_profile"},
		CredentialFormats:     []string{"cookie", "cookie_editor_json", "browser_login"},
		Capabilities:          caps,
		SupportedCapabilities: append([]string(nil), caps...),
		FeaturedModels:        models,
		ImageModels:           imageModels,
		Tags:                  MakeTags("daily-credits", "cookie-pool", "reverse-web", "img-flux-wanx", "video-gen", "proxy-bound"),
		CostType:              "daily_credits",
		AuthType:              "cookie",
	}
}

func (p *GeminiProvider) ensureModelsCacheLoaded() {
	p.modelMu.Lock()
	defer p.modelMu.Unlock()
	if len(p.cachedModels) == 0 {
		p.cachedModels = defaultGeminiModels()
		p.modelsCachedAt = time.Now()
	}
}

func (p *GeminiProvider) CachedModels() []string {
	if p.Stats().Active <= 0 {
		return nil
	}
	p.modelMu.RLock()
	defer p.modelMu.RUnlock()
	if len(p.cachedModels) == 0 {
		return nil
	}
	out := make([]string, len(p.cachedModels))
	copy(out, p.cachedModels)
	return out
}

func (p *GeminiProvider) ModelsCachedAt() time.Time {
	p.modelMu.RLock()
	defer p.modelMu.RUnlock()
	return p.modelsCachedAt
}

func (p *GeminiProvider) RefreshModels(ctx context.Context) ([]string, error) {
	if p.Stats().Active <= 0 {
		p.modelMu.Lock()
		p.cachedModels = nil
		p.modelsCachedAt = time.Time{}
		p.modelMu.Unlock()
		return nil, nil
	}
	models := defaultGeminiModels()
	p.modelMu.Lock()
	p.cachedModels = models
	p.modelsCachedAt = time.Now()
	p.modelMu.Unlock()
	return models, nil
}

func (p *GeminiProvider) Stats() accounts.PoolStats {
	p.loadFromDatabase()
	p.mu.RLock()
	defer p.mu.RUnlock()

	now := time.Now()
	var stats accounts.PoolStats
	stats.Total = len(p.accounts)
	for _, a := range p.accounts {
		stats.TotalCalls += a.TotalCalls
		stats.FailedCalls += a.FailedCalls
		switch a.Status {
		case "disabled":
			stats.Disabled++
		case "banned":
			stats.Banned++
		case "expired":
			stats.Expired++
		case "standby":
			stats.Standby++
		case "rate_limited":
			stats.RateLimited++
		default:
			if !a.CooldownUntil.IsZero() && now.Before(a.CooldownUntil) {
				stats.RateLimited++
			} else if strings.TrimSpace(a.Cookie) != "" {
				stats.Active++
			} else {
				stats.Expired++
			}
		}
	}
	return stats
}

func (p *GeminiProvider) ListAccounts(typeFilter, statusFilter, search string) []accounts.AccountSnapshot {
	p.loadFromDatabase()
	p.mu.RLock()
	defer p.mu.RUnlock()

	typeFilter = strings.ToLower(strings.TrimSpace(typeFilter))
	statusFilter = strings.ToLower(strings.TrimSpace(statusFilter))
	search = strings.ToLower(strings.TrimSpace(search))

	now := time.Now()
	out := make([]accounts.AccountSnapshot, 0, len(p.accounts))
	for _, a := range p.accounts {
		acctType := "cookie"
		if strings.TrimSpace(a.ProfileDir) != "" {
			acctType = "local_profile"
		}
		if typeFilter != "" && typeFilter != "all" && typeFilter != acctType && typeFilter != "cookie" {
			continue
		}

		st := a.Status
		if st == "" {
			st = "active"
		}
		if st == "active" && !a.CooldownUntil.IsZero() && now.Before(a.CooldownUntil) {
			st = "rate_limited"
		}
		if statusFilter != "" && statusFilter != "all" && statusFilter != st {
			continue
		}

		preview := maskCookiePreview(a.Cookie)
		if !matchesProviderSearch(search, a.ID, a.Email, a.AccountName, a.ExternalUserID, preview, a.Proxy, a.Remark, a.Tier) {
			continue
		}

		plan := "gemini_free"
		switch strings.ToLower(a.Tier) {
		case "ultra":
			plan = "ai_ultra"
		case "pro", "advanced":
			plan = "ai_pro"
		}
		if a.FlowAccess {
			plan += "+flow"
		}

		cooldownStr := ""
		if !a.CooldownUntil.IsZero() && now.Before(a.CooldownUntil) {
			cooldownStr = a.CooldownUntil.Format(time.RFC3339)
		}
		imgCooldownStr := ""
		if !a.ImageCooldownUntil.IsZero() && now.Before(a.ImageCooldownUntil) {
			imgCooldownStr = a.ImageCooldownUntil.Format(time.RFC3339)
		}
		lastChecked := ""
		if !a.LastChecked.IsZero() {
			lastChecked = a.LastChecked.Format(time.RFC3339)
		}
		createdAt := ""
		if !a.CreatedAt.IsZero() {
			createdAt = a.CreatedAt.Format(time.RFC3339)
		}

		caps := geminiAccountCapabilities(a)
		enrichedMeta := buildGeminiProfileMeta("", a)

		out = append(out, accounts.AccountSnapshot{
			ID:                 a.ID,
			Email:              a.Email,
			AccountName:        a.AccountName,
			ExternalUserID:     a.ExternalUserID,
			ProfileMeta:        enrichedMeta,
			Remark:             a.Remark,
			Type:               acctType,
			Status:             st,
			PlanType:           plan,
			Proxy:              a.Proxy,
			TLSProfile:         a.TLSProfile,
			TokenPreview:       preview,
			LastError:          a.LastError,
			CooldownUntil:      cooldownStr,
			ImageCooldownUntil: imgCooldownStr,
			TotalCalls:         a.TotalCalls,
			FailedCalls:        a.FailedCalls,
			LastChecked:        lastChecked,
			CreatedAt:          createdAt,
			Capabilities:       caps,
		})
	}
	return out
}

func geminiAccountCapabilities(a *geminiAccount) []string {
	caps := []string{"chat", "image_generation", "image_edit"}
	if a == nil {
		return caps
	}
	tierLower := strings.ToLower(strings.TrimSpace(a.Tier))
	if a.FlowAccess || tierLower == "pro" || tierLower == "advanced" || tierLower == "ultra" {
		caps = append(caps, "video_generation")
	}
	return caps
}

func geminiPlanTypeLabel(a *geminiAccount) string {
	if a == nil {
		return "gemini_free"
	}
	plan := "gemini_free"
	switch strings.ToLower(a.Tier) {
	case "ultra":
		plan = "ai_ultra"
	case "pro", "advanced":
		plan = "ai_pro"
	}
	if a.FlowAccess {
		plan += "+flow"
	}
	return plan
}

type geminiCookieEditorItem struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain"`
	Path     string `json:"path"`
	Secure   bool   `json:"secure"`
	HttpOnly bool   `json:"httpOnly"`
	HostOnly bool   `json:"hostOnly"`
	SameSite string `json:"sameSite,omitempty"`
}

func buildGeminiCookieEditorItems(cookieStr string, maskValues bool) []geminiCookieEditorItem {
	m := parseCookieMap(cookieStr)
	if len(m) == 0 {
		return []geminiCookieEditorItem{}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	items := make([]geminiCookieEditorItem, 0, len(keys))
	for _, name := range keys {
		val := m[name]
		if maskValues {
			val = maskCookiePreview(val)
		}
		domain := ".google.com"
		if strings.Contains(name, "next-auth") {
			domain = ".labs.google"
		}
		isHTTPOnly := strings.HasPrefix(name, "__Secure-") ||
			strings.HasPrefix(name, "__Host-") ||
			strings.Contains(name, "PSID") ||
			strings.Contains(name, "next-auth") ||
			name == "SID" ||
			name == "HSID" ||
			name == "SSID"
		items = append(items, geminiCookieEditorItem{
			Name:     name,
			Value:    val,
			Domain:   domain,
			Path:     "/",
			Secure:   true,
			HttpOnly: isHTTPOnly,
			HostOnly: false,
			SameSite: "no_restriction",
		})
	}
	return items
}

func buildGeminiCookieEditorJSON(cookieStr string, maskValues bool) string {
	items := buildGeminiCookieEditorItems(cookieStr, maskValues)
	raw, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func maskCookiePreview(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if len(trimmed) <= 12 {
		return trimmed[:min(4, len(trimmed))] + "..."
	}
	return trimmed[:6] + "..." + trimmed[len(trimmed)-6:]
}

// ParseGeminiCookiesInput 将 Cookie-Editor JSON 数组、Cookie: 请求头字符串或分号分隔键值对归一化为标准 Cookie 串。
func ParseGeminiCookiesInput(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("Cookie 内容不能为空")
	}

	// 支持 Cookie-Editor JSON 数组或 {"cookies":[...]} 对象
	if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
		type cookieJSON struct {
			Name   string `json:"name"`
			Value  string `json:"value"`
			Domain string `json:"domain"`
		}
		var list []cookieJSON
		if strings.HasPrefix(trimmed, "[") {
			if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
				return "", fmt.Errorf("解析 Cookie-Editor JSON 数组失败: %w", err)
			}
		} else {
			var wrapper struct {
				Cookies []cookieJSON `json:"cookies"`
			}
			if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil || len(wrapper.Cookies) == 0 {
				return "", errors.New("JSON Cookie 格式无效，需为 Cookie-Editor 导出的数组或包含 cookies 字段的对象")
			}
			list = wrapper.Cookies
		}
		seen := make(map[string]string)
		var order []string
		for _, item := range list {
			name := strings.TrimSpace(item.Name)
			val := strings.TrimSpace(item.Value)
			if name == "" || val == "" {
				continue
			}
			dom := strings.ToLower(strings.TrimSpace(item.Domain))
			if dom != "" && !strings.Contains(dom, "google.") && !strings.Contains(dom, "labs.google") && !strings.Contains(dom, "googleapis.com") {
				continue
			}
			if _, ok := seen[name]; !ok {
				order = append(order, name)
			}
			seen[name] = val
		}
		if len(order) == 0 {
			return "", errors.New("JSON 中未找到 google.com / gemini.google.com / labs.google 相关 Cookie")
		}
		parts := make([]string, 0, len(order))
		for _, n := range order {
			parts = append(parts, n+"="+seen[n])
		}
		normalized := strings.Join(parts, "; ")
		if !hasValidGoogleSessionCookie(normalized) {
			return "", errors.New("Cookie 缺少核心 Google 鉴权字段（需包含 __Secure-1PSID、SID+SAPISID 或 next-auth.session-token）")
		}
		return normalized, nil
	}

	// 支持粘贴带 "Cookie:" 前缀的 HTTP 请求头
	if len(trimmed) >= 7 && strings.EqualFold(trimmed[:7], "cookie:") {
		trimmed = strings.TrimSpace(trimmed[7:])
	}

	seen := make(map[string]string)
	var order []string
	for _, seg := range strings.Split(trimmed, ";") {
		kv := strings.SplitN(strings.TrimSpace(seg), "=", 2)
		if len(kv) != 2 {
			continue
		}
		name := strings.TrimSpace(kv[0])
		val := strings.TrimSpace(kv[1])
		if name == "" || val == "" {
			continue
		}
		if _, ok := seen[name]; !ok {
			order = append(order, name)
		}
		seen[name] = val
	}
	if len(order) == 0 {
		return "", errors.New("Cookie 格式无效，请粘贴完整 Cookie 头或 Cookie-Editor JSON")
	}
	parts := make([]string, 0, len(order))
	for _, n := range order {
		parts = append(parts, n+"="+seen[n])
	}
	normalized := strings.Join(parts, "; ")
	if !hasValidGoogleSessionCookie(normalized) {
		return "", errors.New("Cookie 缺少核心 Google 鉴权字段（需包含 __Secure-1PSID、SID+SAPISID 或 next-auth.session-token）")
	}
	return normalized, nil
}

func parseCookieMap(cookieStr string) map[string]string {
	out := make(map[string]string)
	for _, seg := range strings.Split(cookieStr, ";") {
		kv := strings.SplitN(strings.TrimSpace(seg), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func mergeCookieStrings(base, updates string) string {
	baseMap := parseCookieMap(base)
	updMap := parseCookieMap(updates)
	for k, v := range updMap {
		baseMap[k] = v
	}
	keys := make([]string, 0, len(baseMap))
	for k := range baseMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+baseMap[k])
	}
	return strings.Join(parts, "; ")
}

func hasValidGoogleSessionCookie(cookieStr string) bool {
	m := parseCookieMap(cookieStr)
	if m["__Secure-1PSID"] != "" || m["__Secure-3PSID"] != "" {
		return true
	}
	if m["SID"] != "" && m["SAPISID"] != "" {
		return true
	}
	if m["__Secure-next-auth.session-token"] != "" || m["next-auth.session-token"] != "" {
		return true
	}
	return false
}

func (p *GeminiProvider) ImportCredentials(req ImportRequest) (ImportResult, error) {
	defaultRemark, err := normalizeAccountRemark(req.Remark)
	if err != nil {
		return ImportResult{}, err
	}
	defaultAccountName := strings.TrimSpace(req.AccountName)
	defaultExtUID := strings.TrimSpace(req.ExternalUserID)
	defaultProfileMeta := strings.TrimSpace(req.ProfileMeta)
	targetID := strings.TrimSpace(req.TargetID)

	var entries []string
	entries = append(entries, req.Tokens...)
	rawText := strings.TrimSpace(req.RawText)
	if rawText != "" {
		// 支持整体 Cookie-Editor JSON 或 email----<多行 Cookie-Editor JSON>
		if isSingleGeminiJSONEntry(rawText) {
			entries = append(entries, rawText)
		} else {
			for _, line := range strings.Split(rawText, "\n") {
				if t := strings.TrimSpace(line); t != "" {
					entries = append(entries, t)
				}
			}
		}
	}

	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()

	added := 0
	var messages []string
	now := time.Now()

	for _, rawLine := range entries {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}

		var email, cookieInput, proxyURL, lineRemark string
		if strings.Contains(trimmed, "----") {
			parts := strings.SplitN(trimmed, "----", 4)
			email = strings.TrimSpace(parts[0])
			if len(parts) > 1 {
				cookieInput = strings.TrimSpace(parts[1])
			}
			if len(parts) > 2 {
				proxyURL = strings.TrimSpace(parts[2])
			}
			if len(parts) > 3 {
				lineRemark = strings.TrimSpace(parts[3])
			}
		} else {
			cookieInput = trimmed
		}

		if lineRemark == "" {
			lineRemark = defaultRemark
		} else {
			var rErr error
			lineRemark, rErr = normalizeAccountRemark(lineRemark)
			if rErr != nil {
				messages = append(messages, fmt.Sprintf("跳过无效备注 (%s): %v", email, rErr))
				continue
			}
		}

		normalizedCookie, parseErr := ParseGeminiCookiesInput(cookieInput)
		if parseErr != nil {
			messages = append(messages, fmt.Sprintf("跳过无效凭据 (%s): %v", email, parseErr))
			continue
		}

		var matched *geminiAccount
		if targetID != "" && len(entries) == 1 {
			for _, a := range p.accounts {
				if a.ID == targetID || strings.EqualFold(a.Email, targetID) {
					matched = a
					break
				}
			}
		}
		if matched == nil && email != "" {
			for _, a := range p.accounts {
				if strings.EqualFold(a.Email, email) || a.ID == email {
					matched = a
					break
				}
			}
		}

		if matched != nil {
			matched.Cookie = normalizedCookie
			if !isPlaceholderGeminiEmail(email) && isPlaceholderGeminiEmail(matched.Email) {
				matched.Email = email
			}
			if proxyURL != "" && proxyURL != matched.Proxy {
				matched.Proxy = proxyURL
				p.resetHTTPClient(matched)
			}
			p.assignStickyProxyIfNeeded(matched)
			if defaultAccountName != "" {
				matched.AccountName = defaultAccountName
			}
			if defaultExtUID != "" {
				matched.ExternalUserID = defaultExtUID
			}
			if defaultProfileMeta != "" {
				matched.ProfileMeta = defaultProfileMeta
				hydrateGeminiAccountFromProfileMeta(matched)
			}
			if matched.ProfileDir == "" {
				matched.ProfileDir = geminiProfileDirIfExists(matched.ID)
			}
			if lineRemark != "" {
				matched.Remark = lineRemark
			}
			matched.Status = "active"
			matched.LastError = ""
			matched.CooldownUntil = time.Time{}
			matched.ImageCooldownUntil = time.Time{}
			p.saveAccountToDB(matched)
		} else {
			acctID := targetID
			if acctID == "" || acctID == "current" {
				acctID = newGeminiAccountID()
			}
			if email == "" {
				email = nextPlaceholderGeminiEmail(p.accounts)
			}
			acct := &geminiAccount{
				ID:             acctID,
				Email:          email,
				AccountName:    defaultAccountName,
				ExternalUserID: defaultExtUID,
				ProfileMeta:    defaultProfileMeta,
				Remark:         lineRemark,
				Cookie:         normalizedCookie,
				Proxy:          proxyURL,
				TLSProfile:     pickGeminiTLSProfile(acctID),
				Status:         "active",
				CreatedAt:      now,
			}
			hydrateGeminiAccountFromProfileMeta(acct)
			if acct.ProfileDir == "" {
				acct.ProfileDir = geminiProfileDirIfExists(acct.ID)
			}
			p.assignStickyProxyIfNeeded(acct)
			p.accounts = append(p.accounts, acct)
			p.saveAccountToDB(acct)
		}
		added++
	}

	total := len(p.accounts)
	skipped := len(entries) - added
	if skipped < 0 {
		skipped = 0
	}
	if added > 0 {
		p.ensureModelsCacheLoaded()
		messages = append([]string{fmt.Sprintf("成功导入 %d 个 Google Gemini 账号凭据", added)}, messages...)
	} else if len(messages) == 0 {
		messages = append(messages, "未导入任何凭据，请检查 Google Cookie 格式")
	}

	return ImportResult{
		Added:     added,
		Skipped:   skipped,
		TotalPool: total,
		Persisted: p.getDB() != nil,
		Messages:  messages,
	}, nil
}

func (p *GeminiProvider) findAccountLocked(id string) (*geminiAccount, int) {
	for i, a := range p.accounts {
		if a.ID == id || (a.Email != "" && strings.EqualFold(a.Email, id)) {
			return a, i
		}
	}
	return nil, -1
}

func (p *GeminiProvider) BulkUpdateAccountProxy(accountIDs []string, proxyURL string) (int, error) {
	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()

	targetSet := make(map[string]bool, len(accountIDs))
	for _, id := range accountIDs {
		targetSet[id] = true
	}

	updated := 0
	for _, a := range p.accounts {
		if len(accountIDs) == 0 || targetSet[a.ID] || targetSet[a.Email] {
			a.Proxy = strings.TrimSpace(proxyURL)
			p.resetHTTPClient(a)
			p.saveAccountToDB(a)
			updated++
		}
	}
	return updated, nil
}

// BoundProxyCounts 实现 ProxyAwareProvider，返回 Gemini 号池每个代理 URL 当前绑定账号数。
func (p *GeminiProvider) BoundProxyCounts() map[string]int {
	counts := make(map[string]int)
	if p == nil {
		return counts
	}
	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.accounts {
		if a != nil && strings.TrimSpace(a.Proxy) != "" {
			counts[strings.TrimSpace(a.Proxy)]++
		}
	}
	return counts
}

// BoundAccountsByProxy 实现 ProxyAwareProvider，返回绑定到指定代理 URL 的 Gemini 账号摘要列表。
func (p *GeminiProvider) BoundAccountsByProxy(proxyURL string) []BoundAccountBrief {
	target := strings.TrimSpace(proxyURL)
	if p == nil || target == "" {
		return nil
	}
	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []BoundAccountBrief
	for _, a := range p.accounts {
		if a != nil && strings.TrimSpace(a.Proxy) == target {
			out = append(out, BoundAccountBrief{
				ID:       a.ID,
				Email:    a.Email,
				Provider: "gemini",
				Status:   a.Status,
			})
		}
	}
	return out
}

// RebindProxyURL 实现 ProxyAwareProvider，当代理 URL 原地修改时同步更新 Gemini 绑定账号并重建客户端。
func (p *GeminiProvider) RebindProxyURL(oldURL, newURL string) (int, error) {
	oldClean := strings.TrimSpace(oldURL)
	newClean := strings.TrimSpace(newURL)
	if p == nil || oldClean == "" || oldClean == newClean {
		return 0, nil
	}
	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()
	migrated := 0
	for _, a := range p.accounts {
		if a != nil && strings.TrimSpace(a.Proxy) == oldClean {
			a.Proxy = newClean
			p.resetHTTPClient(a)
			p.saveAccountToDB(a)
			migrated++
		}
	}
	return migrated, nil
}

// ReconcileProxies 实现 ProxyAwareProvider，将失效代理上的 Gemini 账号迁移至健康替代节点。
func (p *GeminiProvider) ReconcileProxies(shouldRebind func(string) bool, pickHealthy func(map[string]bool) string) int {
	if p == nil || shouldRebind == nil || pickHealthy == nil {
		return 0
	}
	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()
	migrated := 0
	for _, a := range p.accounts {
		if a == nil || strings.TrimSpace(a.Proxy) == "" {
			continue
		}
		oldProxy := strings.TrimSpace(a.Proxy)
		if !shouldRebind(oldProxy) {
			continue
		}
		next := pickHealthy(map[string]bool{oldProxy: true})
		if next == "" || next == oldProxy {
			continue
		}
		a.Proxy = next
		p.resetHTTPClient(a)
		p.saveAccountToDB(a)
		migrated++
	}
	return migrated
}

func (p *GeminiProvider) UpdateAccountCookie(id, cookie string) (map[string]interface{}, error) {
	normalized, err := ParseGeminiCookiesInput(cookie)
	if err != nil {
		return nil, err
	}

	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()

	acct, _ := p.findAccountLocked(id)
	if acct == nil {
		return nil, fmt.Errorf("未找到账号: %s", id)
	}
	acct.Cookie = normalized
	acct.Status = "active"
	acct.LastError = ""
	acct.CooldownUntil = time.Time{}
	acct.ImageCooldownUntil = time.Time{}
	p.saveAccountToDB(acct)
	p.ensureModelsCacheLoaded()
	return map[string]interface{}{
		"id":      acct.ID,
		"ok":      true,
		"status":  "active",
		"message": fmt.Sprintf("Google Cookie 已更新并激活 (%d 字符)", len(normalized)),
	}, nil
}

func (p *GeminiProvider) UpdateAccountRemark(id, remark string) (map[string]interface{}, error) {
	trimmed, err := normalizeAccountRemark(remark)
	if err != nil {
		return nil, err
	}

	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()

	acct, _ := p.findAccountLocked(id)
	if acct == nil {
		return nil, fmt.Errorf("未找到账号: %s", id)
	}
	acct.Remark = trimmed
	p.saveAccountToDB(acct)
	return map[string]interface{}{
		"id":      acct.ID,
		"ok":      true,
		"remark":  trimmed,
		"message": "账号备注已更新",
	}, nil
}

func (p *GeminiProvider) PurgeBannedAccounts(clearRestrictions bool) (BannedDataPurgeResult, error) {
	res := BannedDataPurgeResult{Provider: "gemini"}
	p.loadFromDatabase()

	p.mu.Lock()
	kept := make([]*geminiAccount, 0, len(p.accounts))
	var idents []string
	var removedIDs []string
	for _, a := range p.accounts {
		if a == nil {
			continue
		}
		if a.Status == "banned" {
			res.RemovedMemory++
			idents = append(idents, a.ID, a.Email)
			removedIDs = append(removedIDs, a.ID)
			continue
		}
		kept = append(kept, a)
	}
	p.accounts = kept
	database := p.getDB()
	p.mu.Unlock()

	for _, id := range removedIDs {
		p.deleteAccountFromDB(id)
		removeGeminiProfileDir(id)
	}
	if database != nil {
		dbRes, err := db.PurgeBannedPoolData(database, "gemini", idents, clearRestrictions)
		if err != nil {
			return res, err
		}
		res.PoolRecordsDeleted = dbRes.PoolRecordsDeleted
		res.RestrictionsDeleted = dbRes.RestrictionsDeleted
		res.ProfileProxiesDeleted = dbRes.ProfileProxiesDeleted
		res.RuntimeStatesDeleted = dbRes.RuntimeStatesDeleted
	}
	return res, nil
}

func (p *GeminiProvider) ExecuteAccountAction(id, action string) (map[string]interface{}, error) {
	return p.ExecuteAccountActionWithOpts(id, action, false)
}

func (p *GeminiProvider) ExecuteAccountActionWithOpts(id, action string, headless bool) (map[string]interface{}, error) {
	action = strings.ToLower(strings.TrimSpace(action))

	switch action {
	case "browser_login":
		return p.executeBrowserLoginAction(id)
	case "launch_debug_chrome":
		return p.LaunchDebugChrome(GeminiLaunchDebugChromeRequest{TargetID: id})
	case "extract_chrome", "sync_chrome":
		return p.executeExtractChromeAction(id)
	case "open_web":
		return p.openAccountWeb(id, "")
	case "open_flow":
		return p.openAccountWeb(id, "https://labs.google/fx/tools/flow")
	case "sync_profile", "refresh":
		return p.syncAccountProfile(id)
	case "probe", "test":
		return p.probeAccount(id)
	case "get_cookie", "get_auth_info":
		p.loadFromDatabase()
		p.mu.RLock()
		defer p.mu.RUnlock()
		acct, _ := p.findAccountLocked(id)
		if acct == nil {
			return nil, fmt.Errorf("未找到账号: %s", id)
		}
		return map[string]interface{}{
			"id":                 acct.ID,
			"email":              acct.Email,
			"account_name":       acct.AccountName,
			"external_user_id":   acct.ExternalUserID,
			"plan_type":          geminiPlanTypeLabel(acct),
			"tier":               acct.Tier,
			"flow_access":        acct.FlowAccess,
			"flow_credits":       acct.FlowCredits,
			"proxy":              acct.Proxy,
			"tls_profile":        acct.TLSProfile,
			"profile_dir":        acct.ProfileDir,
			"profile_meta":       buildGeminiProfileMeta("", acct),
			"token_preview":      maskCookiePreview(acct.Cookie),
			"ok":                 true,
			"cookie":             acct.Cookie,
			"cookie_editor_json": buildGeminiCookieEditorJSON(acct.Cookie, false),
		}, nil
	case "enable", "activate":
		p.loadFromDatabase()
		p.mu.Lock()
		defer p.mu.Unlock()
		acct, _ := p.findAccountLocked(id)
		if acct == nil {
			return nil, fmt.Errorf("未找到账号: %s", id)
		}
		if strings.TrimSpace(acct.Cookie) != "" {
			acct.Status = "active"
			acct.CooldownUntil = time.Time{}
			acct.ImageCooldownUntil = time.Time{}
			acct.LastError = ""
		} else {
			acct.Status = "expired"
		}
		p.saveAccountToDB(acct)
		if acct.Status == "active" {
			p.ensureModelsCacheLoaded()
		}
		return map[string]interface{}{"id": acct.ID, "ok": true, "status": acct.Status, "message": "账号已启用"}, nil
	case "standby":
		p.loadFromDatabase()
		p.mu.Lock()
		defer p.mu.Unlock()
		acct, _ := p.findAccountLocked(id)
		if acct == nil {
			return nil, fmt.Errorf("未找到账号: %s", id)
		}
		acct.Status = "standby"
		p.saveAccountToDB(acct)
		return map[string]interface{}{"id": acct.ID, "ok": true, "status": "standby", "message": "账号已切为待命"}, nil
	case "disable":
		p.loadFromDatabase()
		p.mu.Lock()
		defer p.mu.Unlock()
		acct, _ := p.findAccountLocked(id)
		if acct == nil {
			return nil, fmt.Errorf("未找到账号: %s", id)
		}
		acct.Status = "disabled"
		p.saveAccountToDB(acct)
		return map[string]interface{}{"id": acct.ID, "ok": true, "status": "disabled", "message": "账号已停用"}, nil
	case "delete":
		p.loadFromDatabase()
		p.mu.Lock()
		acct, idx := p.findAccountLocked(id)
		if acct == nil {
			p.mu.Unlock()
			return nil, fmt.Errorf("未找到账号: %s", id)
		}
		acctID := acct.ID
		p.accounts = append(p.accounts[:idx], p.accounts[idx+1:]...)
		p.mu.Unlock()
		p.deleteAccountFromDB(acctID)
		removeGeminiProfileDir(acctID)
		return map[string]interface{}{"id": acctID, "ok": true, "status": "deleted", "message": "账号及关联本地浏览器 Profile 已删除"}, nil
	default:
		return nil, fmt.Errorf("unsupported action: %s", action)
	}
}

func (p *GeminiProvider) StartOrRunProbeAll(async bool) (ProbeTask, error) {
	p.loadFromDatabase()
	p.mu.RLock()
	ids := make([]string, 0, len(p.accounts))
	for _, a := range p.accounts {
		if a != nil && a.Status != "disabled" && a.Status != "banned" && a.Status != "standby" {
			ids = append(ids, a.ID)
		}
	}
	p.mu.RUnlock()

	nowStr := time.Now().Format(time.RFC3339)
	task := ProbeTask{
		ID:        "probe_" + uuid.NewString()[:8],
		Status:    "running",
		Total:     len(ids),
		CreatedAt: nowStr,
		UpdatedAt: nowStr,
	}

	runProbe := func() ProbeTask {
		results := make([]map[string]interface{}, 0, len(ids))
		passed, failed := 0, 0
		for _, id := range ids {
			res, err := p.probeAccount(id)
			if err != nil {
				failed++
				results = append(results, map[string]interface{}{"id": id, "ok": false, "error": err.Error()})
			} else {
				if okFlag, _ := res["ok"].(bool); okFlag {
					passed++
				} else {
					failed++
				}
				results = append(results, res)
			}
		}
		task.Probed = len(results)
		task.Passed = passed
		task.Failed = failed
		task.Results = results
		task.Status = "completed"
		task.UpdatedAt = time.Now().Format(time.RFC3339)
		p.probeTaskMu.Lock()
		cp := task
		p.activeProbeTask = &cp
		p.probeTaskMu.Unlock()
		return task
	}

	if async {
		p.probeTaskMu.Lock()
		cp := task
		p.activeProbeTask = &cp
		p.probeTaskMu.Unlock()
		go runProbe()
		return task, nil
	}
	return runProbe(), nil
}

func (p *GeminiProvider) leaseAccount(excluded map[string]bool, requireImage, requireFlow bool) (*geminiAccount, error) {
	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()

	n := len(p.accounts)
	if n == 0 {
		return nil, ErrNoGeminiAccountAvailable
	}

	now := time.Now()
	var fallback *geminiAccount
	for i := 0; i < n; i++ {
		candIdx := (p.idx + i) % n
		a := p.accounts[candIdx]
		if a == nil || excluded[a.ID] {
			continue
		}
		if a.Status != "active" && a.Status != "rate_limited" {
			continue
		}
		if !a.CooldownUntil.IsZero() && now.Before(a.CooldownUntil) {
			continue
		}
		if a.Status == "rate_limited" {
			a.Status = "active"
		}
		if requireImage && !a.ImageCooldownUntil.IsZero() && now.Before(a.ImageCooldownUntil) {
			continue
		}
		if strings.TrimSpace(a.Cookie) == "" {
			continue
		}
		if requireFlow && !a.FlowAccess {
			if fallback == nil {
				fallback = a
			}
			continue
		}
		p.idx = (candIdx + 1) % n
		cp := *a
		return &cp, nil
	}
	if fallback != nil {
		cp := *fallback
		return &cp, nil
	}
	return nil, ErrNoGeminiAccountAvailable
}

func (p *GeminiProvider) reportAccountOutcome(accountID string, success bool, statusCode int, isImage bool, errMsg string) {
	p.mu.Lock()
	acct, _ := p.findAccountLocked(accountID)
	if acct == nil {
		p.mu.Unlock()
		return
	}
	now := time.Now()
	if success {
		acct.TotalCalls++
		acct.Status = "active"
		acct.LastError = ""
		acct.LastChecked = now
	} else {
		acct.FailedCalls++
		acct.LastError = errMsg
		acct.LastChecked = now
		lower := strings.ToLower(errMsg)
		switch {
		case strings.Contains(lower, "suspended") || strings.Contains(lower, "disabled account") || strings.Contains(lower, "permanently banned"):
			acct.Status = "banned"
		case statusCode == http.StatusUnauthorized || strings.Contains(lower, "snlm0e") || strings.Contains(lower, "session expired") || strings.Contains(lower, "login required"):
			acct.Status = "expired"
		case statusCode == http.StatusTooManyRequests || strings.Contains(lower, "rate limit") || strings.Contains(lower, "quota"):
			if isImage {
				acct.ImageCooldownUntil = now.Add(2 * time.Minute)
			} else {
				acct.Status = "rate_limited"
				acct.CooldownUntil = now.Add(90 * time.Second)
			}
		}
	}
	p.saveAccountToDB(acct)
	p.mu.Unlock()
}

func (p *GeminiProvider) updateAccountCookieValue(accountID, newCookie string) {
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(newCookie) == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	acct, _ := p.findAccountLocked(accountID)
	if acct == nil {
		return
	}
	acct.Cookie = mergeCookieStrings(acct.Cookie, newCookie)
	p.saveAccountToDB(acct)
}

func (p *GeminiProvider) markAccountPSIDTSRotated(accountID string, rotatedAt time.Time) {
	if strings.TrimSpace(accountID) == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	acct, _ := p.findAccountLocked(accountID)
	if acct == nil {
		return
	}
	var meta geminiProfileMetaPayload
	if acct.ProfileMeta != "" {
		_ = json.Unmarshal([]byte(acct.ProfileMeta), &meta)
	}
	meta.PSIDTSRotatedAt = rotatedAt.UTC().Format(time.RFC3339)
	if raw, err := json.Marshal(meta); err == nil {
		acct.ProfileMeta = string(raw)
	}
	p.saveAccountToDB(acct)
}

func needsPSIDTSRotation(acct *geminiAccount) bool {
	if acct == nil || strings.TrimSpace(acct.ProfileMeta) == "" {
		return true
	}
	var meta geminiProfileMetaPayload
	if json.Unmarshal([]byte(acct.ProfileMeta), &meta) != nil || strings.TrimSpace(meta.PSIDTSRotatedAt) == "" {
		return true
	}
	ts, err := time.Parse(time.RFC3339, meta.PSIDTSRotatedAt)
	if err != nil {
		return true
	}
	return time.Since(ts) >= 9*time.Minute
}

func isSingleGeminiJSONEntry(rawText string) bool {
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		return false
	}
	if json.Valid([]byte(trimmed)) {
		return true
	}
	if strings.Contains(trimmed, "----") {
		parts := strings.SplitN(trimmed, "----", 2)
		if len(parts) == 2 {
			candidate := strings.TrimSpace(parts[1])
			if (strings.HasPrefix(candidate, "[") || strings.HasPrefix(candidate, "{")) && json.Valid([]byte(candidate)) {
				return true
			}
		}
	}
	return false
}

func (p *GeminiProvider) doRequestWithStickyProxy(
	ctx context.Context,
	acct *geminiAccount,
	buildReq func() (httpclient.HttpMethod, string, httpclient.Headers, []*http.Cookie, []byte, error),
) (*http.Response, string, error) {
	if acct == nil {
		return nil, "", errors.New("nil gemini account")
	}

	// 在内存中定位真实账号以持久化熔断迁移
	p.mu.RLock()
	realAcct, _ := p.findAccountLocked(acct.ID)
	p.mu.RUnlock()
	if realAcct == nil {
		realAcct = acct
	}

	p.mu.Lock()
	p.assignStickyProxyIfNeeded(realAcct)
	curProxy := realAcct.Proxy
	p.mu.Unlock()

	client, err := p.ensureHTTPClient(realAcct)
	if err != nil {
		return nil, curProxy, err
	}

	method, reqURL, headers, cookies, bodyBytes, err := buildReq()
	if err != nil {
		return nil, curProxy, err
	}
	start := time.Now()
	resp, reqErr := doHTTPWithContext(ctx, client, method, reqURL, headers, cookies, bodyBytes)
	if reqErr == nil {
		if curProxy != "" && p.proxyPool != nil {
			p.proxyPool.ReportSuccess(curProxy, time.Since(start).Milliseconds())
		}
		return resp, curProxy, nil
	}

	// 粘性代理保护：仅当该代理触发熔断阈值且代理池存在健康替代节点时才迁移
	if curProxy != "" && p.proxyPool != nil {
		p.proxyPool.ReportFailure(curProxy, reqErr.Error())
		if !p.proxyPool.IsHealthy(curProxy) {
			excluded := map[string]bool{curProxy: true}
			if nextProxy := p.proxyPool.AllocateHealthy(excluded); nextProxy != "" && nextProxy != curProxy {
				p.mu.Lock()
				realAcct.Proxy = nextProxy
				p.resetHTTPClient(realAcct)
				p.saveAccountToDB(realAcct)
				p.mu.Unlock()

				acct.Proxy = nextProxy
				if retryClient, cErr := p.ensureHTTPClient(realAcct); cErr == nil {
					m2, u2, h2, ck2, b2, bErr := buildReq()
					if bErr == nil {
						start2 := time.Now()
						resp2, err2 := doHTTPWithContext(ctx, retryClient, m2, u2, h2, ck2, b2)
						if err2 == nil {
							p.proxyPool.ReportSuccess(nextProxy, time.Since(start2).Milliseconds())
							return resp2, nextProxy, nil
						}
						p.proxyPool.ReportFailure(nextProxy, err2.Error())
						return nil, nextProxy, err2
					}
				}
			}
		}
	}
	return nil, curProxy, reqErr
}

// SetTestOverrides 允许在集成测试中注入本地 mock 端点与 reCAPTCHA / HTTP 钩子。
func (p *GeminiProvider) SetTestOverrides(
	geminiURL, rotateURL, uploadURL, flowURL, flowAPIURL string,
	recaptchaFn func(ctx context.Context, accountID, flowURL, siteKey, action string) (string, error),
	httpClientFn func(proxyURL, tlsProfile string) (httpclient.HttpClient, error),
) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if geminiURL != "" {
		p.geminiBaseURL = strings.TrimRight(geminiURL, "/")
	}
	if rotateURL != "" {
		p.rotateBaseURL = strings.TrimRight(rotateURL, "/")
	}
	if uploadURL != "" {
		p.uploadBaseURL = strings.TrimRight(uploadURL, "/")
	}
	if flowURL != "" {
		p.flowBaseURL = strings.TrimRight(flowURL, "/")
	}
	if flowAPIURL != "" {
		p.flowAPIBaseURL = strings.TrimRight(flowAPIURL, "/")
	}
	if recaptchaFn != nil {
		p.flowRecaptchaFn = func(ctx context.Context, acct *geminiAccount, flowURL, siteKey, action string) (string, error) {
			id := ""
			if acct != nil {
				id = acct.ID
			}
			return recaptchaFn(ctx, id, flowURL, siteKey, action)
		}
	}
	if httpClientFn != nil {
		p.httpClientFn = httpClientFn
		for _, a := range p.accounts {
			a.client = nil
		}
	}
}

// PeekNextProxy 返回当前可用 Gemini 账号绑定的代理地址（供审计日志使用）。
func (p *GeminiProvider) PeekNextProxy() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, a := range p.accounts {
		if a != nil && a.Status == "active" && a.Proxy != "" {
			return a.Proxy
		}
	}
	return ""
}

func resolveRelativeSafeTarget(baseURL, path string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Scheme == "" {
		return strings.TrimRight(baseURL, "/") + path
	}
	return strings.TrimRight(baseURL, "/") + path
}

func isTemporaryProfileID(id string) bool {
	return id == "" || id == "current"
}

func geminiProfileDirIfExists(accountID string) string {
	if isTemporaryProfileID(accountID) {
		return ""
	}
	dir := geminiProfileDir(accountID)
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return dir
	}
	return ""
}

func sanitizeProfileSegment(id string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(id) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := b.String()
	if res == "" {
		return "default"
	}
	return res
}

func geminiProfileDir(accountID string) string {
	return config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "browser_profiles", "gemini", sanitizeProfileSegment(accountID)))
}

func removeGeminiProfileDir(accountID string) {
	if isTemporaryProfileID(accountID) {
		return
	}
	_ = os.RemoveAll(geminiProfileDir(accountID))
}

// ExportPool 按指定格式导出 Gemini 号池凭据（默认脱敏，仅 includeSecrets=true 时包含明文 Cookie）。
func (p *GeminiProvider) ExportPool(format string, includeSecrets bool) (filename string, contentType string, body []byte, redacted bool, err error) {
	p.loadFromDatabase()
	p.mu.RLock()
	defer p.mu.RUnlock()

	fmtKey := strings.ToLower(strings.TrimSpace(format))
	if fmtKey == "" {
		fmtKey = "gemini_json"
	}
	redacted = !includeSecrets

	switch fmtKey {
	case "gemini_json", "sub2api_json":
		type geminiExportAccount struct {
			ID               string                   `json:"id"`
			Email            string                   `json:"email"`
			AccountName      string                   `json:"account_name,omitempty"`
			ExternalUserID   string                   `json:"external_user_id,omitempty"`
			Status           string                   `json:"status"`
			PlanType         string                   `json:"plan_type"`
			Tier             string                   `json:"tier,omitempty"`
			FlowAccess       bool                     `json:"flow_access"`
			FlowCredits      int                      `json:"flow_credits,omitempty"`
			Proxy            string                   `json:"proxy,omitempty"`
			TLSProfile       string                   `json:"tls_profile,omitempty"`
			ProfileDir       string                   `json:"profile_dir,omitempty"`
			Remark           string                   `json:"remark,omitempty"`
			CookiePreview    string                   `json:"cookie_preview"`
			Cookie           string                   `json:"cookie,omitempty"`
			CookieEditorJSON []geminiCookieEditorItem `json:"cookie_editor_items,omitempty"`
			ProfileMeta      geminiProfileMetaPayload `json:"profile_meta"`
		}
		items := make([]geminiExportAccount, 0, len(p.accounts))
		for _, a := range p.accounts {
			if a == nil {
				continue
			}
			var meta geminiProfileMetaPayload
			_ = json.Unmarshal([]byte(buildGeminiProfileMeta("", a)), &meta)
			item := geminiExportAccount{
				ID:             a.ID,
				Email:          a.Email,
				AccountName:    a.AccountName,
				ExternalUserID: a.ExternalUserID,
				Status:         a.Status,
				PlanType:       geminiPlanTypeLabel(a),
				Tier:           a.Tier,
				FlowAccess:     a.FlowAccess,
				FlowCredits:    a.FlowCredits,
				Proxy:          a.Proxy,
				TLSProfile:     a.TLSProfile,
				ProfileDir:     a.ProfileDir,
				Remark:         a.Remark,
				CookiePreview:  maskCookiePreview(a.Cookie),
				ProfileMeta:    meta,
			}
			if includeSecrets {
				item.Cookie = a.Cookie
				item.CookieEditorJSON = buildGeminiCookieEditorItems(a.Cookie, false)
			}
			items = append(items, item)
		}
		bundle := map[string]interface{}{
			"provider":    "gemini",
			"exported_at": time.Now().UTC().Format(time.RFC3339),
			"redacted":    redacted,
			"count":       len(items),
			"accounts":    items,
		}
		raw, mErr := json.MarshalIndent(bundle, "", "  ")
		if mErr != nil {
			return "", "", nil, redacted, mErr
		}
		return "gemini_pool_accounts.json", "application/json; charset=utf-8", raw, redacted, nil

	case "cookie_editor_json":
		type geminiCookieEditorBundleEntry struct {
			ID      string                   `json:"id"`
			Email   string                   `json:"email"`
			Proxy   string                   `json:"proxy,omitempty"`
			Remark  string                   `json:"remark,omitempty"`
			Cookies []geminiCookieEditorItem `json:"cookies"`
		}
		entries := make([]geminiCookieEditorBundleEntry, 0, len(p.accounts))
		for _, a := range p.accounts {
			if a == nil || strings.TrimSpace(a.Cookie) == "" {
				continue
			}
			entries = append(entries, geminiCookieEditorBundleEntry{
				ID:      a.ID,
				Email:   a.Email,
				Proxy:   a.Proxy,
				Remark:  a.Remark,
				Cookies: buildGeminiCookieEditorItems(a.Cookie, !includeSecrets),
			})
		}
		raw, mErr := json.MarshalIndent(entries, "", "  ")
		if mErr != nil {
			return "", "", nil, redacted, mErr
		}
		return "gemini_cookie_editor.json", "application/json; charset=utf-8", raw, redacted, nil

	case "cookie_txt":
		var b strings.Builder
		for _, a := range p.accounts {
			if a == nil || strings.TrimSpace(a.Cookie) == "" {
				continue
			}
			cookieOut := maskCookiePreview(a.Cookie)
			if includeSecrets {
				cookieOut = a.Cookie
			}
			b.WriteString(a.Email)
			b.WriteString("----")
			b.WriteString(cookieOut)
			if a.Proxy != "" || a.Remark != "" {
				b.WriteString("----")
				b.WriteString(a.Proxy)
				if a.Remark != "" {
					b.WriteString("----")
					b.WriteString(a.Remark)
				}
			}
			b.WriteByte('\n')
		}
		return "gemini_cookies.txt", "text/plain; charset=utf-8", []byte(b.String()), redacted, nil

	default:
		return "", "", nil, redacted, fmt.Errorf("不支持的 Gemini 导出格式: %s（支持 gemini_json / cookie_editor_json / cookie_txt）", format)
	}
}
