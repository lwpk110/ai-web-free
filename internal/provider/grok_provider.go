package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"math"
	"math/bits"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"ai-web-free/httpclient"
	"ai-web-free/httpclient/bogdanfinn"
	"ai-web-free/internal/accounts"
	"ai-web-free/internal/db"
	"ai-web-free/internal/proxy"
	officialtypes "ai-web-free/typings/official"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const grokBrowserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"

var (
	ErrNoGrokAccountAvailable    = errors.New("no active grok account available in pool")
	ErrNoGrokImageQuotaAvailable = errors.New("no grok account has available image quota; refresh quota and try again")
)

type grokAccount struct {
	ID                      string                 `json:"id"`
	Email                   string                 `json:"email"`
	Password                string                 `json:"password,omitempty"`
	TOTPSecret              string                 `json:"totp_secret,omitempty"`
	LegacyToken             string                 `json:"legacy_token,omitempty"`
	Cookie                  string                 `json:"cookie"`
	Proxy                   string                 `json:"proxy"`
	Status                  accounts.AccountStatus `json:"status"`
	CreatedAt               time.Time              `json:"created_at"`
	LastUsed                time.Time              `json:"last_used"`
	CooldownUntil           time.Time              `json:"cooldown_until"`
	ModelCooldowns          map[string]time.Time   `json:"model_cooldowns,omitempty"`
	ActivatedAt             time.Time              `json:"activated_at"`
	TotalCalls              int64                  `json:"total_calls"`
	FailedCalls             int64                  `json:"failed_calls"`
	LastError               string                 `json:"last_error"`
	ImageQuotaAvailable     *bool                  `json:"image_quota_available,omitempty"`
	ImageQuotaRemaining     *int64                 `json:"image_quota_remaining,omitempty"`
	ImageQuotaResetAt       time.Time              `json:"image_quota_reset_at,omitempty"`
	ImageQuotaResetEstimate bool                   `json:"image_quota_reset_estimated,omitempty"`
	ImageQuotaCheckedAt     time.Time              `json:"image_quota_checked_at,omitempty"`
	ImageQuotaReason        string                 `json:"image_quota_reason,omitempty"`
	imageQuotaProbeError    string
	ImageQuotaCooldownUntil time.Time
	imageQuotaLastAttempt   time.Time
	Remark                  string `json:"remark,omitempty"`

	ActiveAction      string    `json:"active_action,omitempty"`
	ActionPhase       string    `json:"action_phase,omitempty"`
	ActionPhaseLabel  string    `json:"action_phase_label,omitempty"`
	ActionQueuePos    int       `json:"action_queue_pos,omitempty"`
	ActionTaskID      string    `json:"action_task_id,omitempty"`
	ActionStartedAt   time.Time `json:"action_started_at,omitempty"`
	LastAction        string    `json:"last_action,omitempty"`
	LastActionOK      bool      `json:"last_action_ok,omitempty"`
	LastActionSummary string    `json:"last_action_summary,omitempty"`
	LastActionAt      time.Time `json:"last_action_at,omitempty"`
}

func (a *grokAccount) IsInCooldown(now time.Time) bool {
	return !a.CooldownUntil.IsZero() && now.Before(a.CooldownUntil)
}

func normalizeGrokModelKey(model string) string {
	return strings.ToLower(strings.TrimSpace(model))
}

func (a *grokAccount) IsModelInCooldown(model string, now time.Time) bool {
	key := normalizeGrokModelKey(model)
	if key == "" || len(a.ModelCooldowns) == 0 {
		return false
	}
	until, ok := a.ModelCooldowns[key]
	return ok && !until.IsZero() && now.Before(until)
}

func (a *grokAccount) pruneExpiredModelCooldowns(now time.Time) {
	if len(a.ModelCooldowns) == 0 {
		return
	}
	for k, until := range a.ModelCooldowns {
		if until.IsZero() || !now.Before(until) {
			delete(a.ModelCooldowns, k)
		}
	}
}

func (a *grokAccount) occupiesSlot() bool {
	return a.Status == accounts.StatusActive || a.Status == accounts.StatusPending || a.Status == accounts.StatusRateLimited
}

// GrokProvider xAI Grok.com / X Web 免费号池插件
type GrokProvider struct {
	mu                    sync.RWMutex
	baseURL               string
	assetBaseURL          string
	accounts              []*grokAccount
	idx                   int
	policy                accounts.PoolPolicy
	lastRotate            time.Time
	proxyPool             *proxy.Pool
	persistFile           string
	imageQuotaSubscribers map[chan struct{}]struct{}

	grokLoginMu        sync.Mutex
	grokLoginTasks     map[string]*KamiLoginTask
	grokLoginTaskOrder []string
	grokLoginRunning   string
	grokLoginQueue     []grokLoginQueueItem
	grokLoginFn        func(context.Context, GrokCardAccount, GrokLoginOptions) (string, error)
	grokLoginCooldown  time.Duration

	grokSignupMu     sync.Mutex
	grokSignupTasks  map[string]*grokSignupState
	grokSignupOrder  []string
	grokSignupActive string
	grokSignupHooks  GrokSignupHooks

	extractCDPFn         func(ctx context.Context, debugURL string) (string, error)
	extractProfileCDPFn  func(ctx context.Context, browser, userDataDir, profileDir string) (string, error)
	listChromeProfilesFn func() []LocalChromeProfile
	probeDebugPortFn     func(ctx context.Context, debugURL string) bool
	findBrowserExeFn     func(browser string) (string, error)
	startDebugBrowserFn  func(ctx context.Context, exePath string, args []string, port int) error

	grokCredentialLLMFn grokCredentialLLMFn

	grokCredentialPatternMu sync.RWMutex
	grokCredentialPatternDB *gorm.DB

	modelMu        sync.RWMutex
	cachedModels   []string
	modelModes     map[string]string
	modelsCachedAt time.Time
	defaultModel   string
}

// NewGrokProvider 创建 Grok 供应商插件
func NewGrokProvider(pPool *proxy.Pool, baseURL, persistFile string, policy accounts.PoolPolicy) *GrokProvider {
	if baseURL == "" {
		baseURL = "https://grok.com"
	}
	p := &GrokProvider{
		baseURL:           baseURL,
		assetBaseURL:      "https://assets.grok.com",
		proxyPool:         pPool,
		persistFile:       persistFile,
		policy:            policy,
		modelModes:        make(map[string]string),
		grokLoginTasks:    make(map[string]*KamiLoginTask),
		grokLoginCooldown: 10 * time.Second,
		grokLoginFn: func(ctx context.Context, card GrokCardAccount, options GrokLoginOptions) (string, error) {
			results, err := RunGrokCardLogin(ctx, []GrokCardAccount{card}, options)
			if err != nil {
				return "", err
			}
			if len(results) == 0 || !results[0].OK {
				if len(results) > 0 {
					return "", errors.New(results[0].Error)
				}
				return "", errors.New("Grok login returned no result")
			}
			return results[0].Cookie, nil
		},
	}
	p.loadFromDB()
	p.loadFromDisk()
	p.persistToDB()
	p.Rebalance()
	return p
}

// SetAssetBaseURL 设置静态资源下载基准地址（用于单测与反代映射）
func (p *GrokProvider) SetAssetBaseURL(url string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.assetBaseURL = strings.TrimRight(strings.TrimSpace(url), "/")
}

func (p *GrokProvider) loadFromDB() {
	gdb := p.grokCredentialPatternDB
	if gdb == nil {
		gdb = db.GetDB()
	}
	if gdb == nil {
		return
	}
	var records []db.PoolAccountRecord
	if err := gdb.Where("provider = ?", "grok").Order("created_at asc").Find(&records).Error; err != nil || len(records) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	existingCookie := make(map[string]bool, len(p.accounts))
	existingEmail := make(map[string]*grokAccount, len(p.accounts))
	for _, a := range p.accounts {
		if a.Cookie != "" {
			existingCookie[a.Cookie] = true
		}
		if a.Email != "" {
			existingEmail[strings.ToLower(a.Email)] = a
		}
	}

	for _, r := range records {
		recEmail := strings.ToLower(strings.TrimSpace(r.Email))
		if recEmail != "" {
			if matched, ok := existingEmail[recEmail]; ok {
				if matched.Password == "" && r.Password != "" {
					matched.Password = r.Password
				}
				if matched.TOTPSecret == "" && r.TOTPSecret != "" {
					matched.TOTPSecret = r.TOTPSecret
				}
				if matched.Cookie == "" && r.Token != "" {
					matched.Cookie = r.Token
				}
				if matched.Remark == "" && r.Remark != "" {
					matched.Remark = r.Remark
				}
				continue
			}
		}
		if r.Token != "" && existingCookie[r.Token] {
			continue
		}
		acct := &grokAccount{
			ID:          r.ID,
			Email:       r.Email,
			Password:    r.Password,
			TOTPSecret:  r.TOTPSecret,
			LegacyToken: r.SessionToken,
			Cookie:      r.Token,
			Proxy:       r.Proxy,
			CreatedAt:   r.CreatedAt,
			TotalCalls:  r.TotalCalls,
			FailedCalls: r.FailedCalls,
			LastError:   r.LastError,
			Remark:      r.Remark,
		}
		if acct.ID == "" {
			acct.ID = uuid.NewString()
		}
		if r.Status == "banned" {
			acct.Status = accounts.StatusBanned
		} else if r.Status == "disabled" {
			acct.Status = accounts.StatusDisabled
		} else if r.Status == "rate_limited" {
			acct.Status = accounts.StatusRateLimited
		} else if r.Status == "standby" {
			acct.Status = accounts.StatusStandby
		} else if r.Status == "expired" || strings.Contains(r.LastError, "401") || strings.Contains(r.LastError, "失效") || strings.Contains(r.LastError, "Invalid credentials") {
			acct.Status = accounts.StatusExpired
		} else {
			acct.Status = accounts.StatusActive
		}
		if r.CooldownUntil != nil {
			acct.CooldownUntil = *r.CooldownUntil
		}
		if r.LastUsed != nil {
			acct.LastUsed = *r.LastUsed
		}
		p.accounts = append(p.accounts, acct)
		if acct.Cookie != "" {
			existingCookie[acct.Cookie] = true
		}
		if acct.Email != "" {
			existingEmail[strings.ToLower(acct.Email)] = acct
		}
	}
}

func (p *GrokProvider) persistToDB() {
	gdb := p.grokCredentialPatternDB
	if gdb == nil {
		gdb = db.GetDB()
	}
	if gdb == nil {
		return
	}
	p.mu.RLock()
	list := make([]*grokAccount, len(p.accounts))
	copy(list, p.accounts)
	p.mu.RUnlock()

	if len(list) == 0 {
		return
	}

	records := make([]db.PoolAccountRecord, 0, len(list))
	now := time.Now()
	for _, a := range list {
		if a == nil {
			continue
		}
		rec := db.PoolAccountRecord{
			ID:           a.ID,
			Provider:     "grok",
			Type:         "free",
			Email:        a.Email,
			Password:     a.Password,
			TOTPSecret:   a.TOTPSecret,
			SessionToken: a.LegacyToken,
			Token:        a.Cookie,
			Proxy:        a.Proxy,
			Remark:       a.Remark,
			Status:       a.Status.String(),
			LastError:    a.LastError,
			TotalCalls:   a.TotalCalls,
			FailedCalls:  a.FailedCalls,
			CreatedAt:    a.CreatedAt,
			UpdatedAt:    now,
		}
		if rec.ID == "" {
			rec.ID = uuid.NewString()
			a.ID = rec.ID
		}
		if rec.CreatedAt.IsZero() {
			rec.CreatedAt = now
		}
		if !a.CooldownUntil.IsZero() {
			t := a.CooldownUntil
			rec.CooldownUntil = &t
		}
		if !a.LastUsed.IsZero() {
			t := a.LastUsed
			rec.LastUsed = &t
		}
		records = append(records, rec)
	}

	if len(records) > 0 {
		_ = gdb.Clauses(clause.OnConflict{UpdateAll: true}).CreateInBatches(records, 100).Error
	}
}

func (p *GrokProvider) loadFromDisk() {
	if p.persistFile == "" {
		return
	}
	data, err := os.ReadFile(p.persistFile)
	if err != nil {
		return
	}
	lines := strings.Split(string(data), "\n")
	p.AddAccounts(lines, false)
}

func (p *GrokProvider) persistToDisk() {
	p.persistToDB()
	// 当 SQLite 数据库已连接时，数据库即为唯一事实源，不再写回离线文本文件
	if gdb := p.grokCredentialPatternDB; gdb != nil || db.GetDB() != nil {
		return
	}
	if p.persistFile == "" {
		return
	}
	p.mu.RLock()
	defer p.mu.RUnlock()

	var buf bytes.Buffer
	for _, a := range p.accounts {
		if a.Status == accounts.StatusBanned {
			continue
		}
		if a.Password != "" {
			parts := []string{a.Email, a.Password}
			if a.TOTPSecret != "" {
				parts = append(parts, a.TOTPSecret)
			}
			if a.LegacyToken != "" {
				parts = append(parts, a.LegacyToken)
			}
			if a.Cookie != "" && a.Cookie != fmt.Sprintf("sso=%s; sso-rw=%s", a.LegacyToken, a.LegacyToken) {
				parts = append(parts, a.Cookie)
			}
			buf.WriteString(strings.Join(parts, "|") + "\n")
		} else if a.Email != "" {
			buf.WriteString(fmt.Sprintf("%s----%s\n", a.Email, a.Cookie))
		} else {
			buf.WriteString(fmt.Sprintf("%s\n", a.Cookie))
		}
	}
	_ = os.WriteFile(p.persistFile, buf.Bytes(), 0644)
}

// SetPolicy 动态设置热池策略
func (p *GrokProvider) SetPolicy(pol accounts.PoolPolicy) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.policy = pol
}

// AddAccounts 批量导入 Grok Cookie 或 email|password|totp 卡密凭据。
func (p *GrokProvider) AddAccounts(tokens []string, persist bool) int {
	added, _ := p.addAccounts(tokens, persist)
	return added
}

func (p *GrokProvider) addAccounts(tokens []string, persist bool) (int, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	existingCookie := make(map[string]bool, len(p.accounts))
	existingEmail := make(map[string]*grokAccount, len(p.accounts))
	for _, account := range p.accounts {
		existingCookie[account.Cookie] = true
		if account.Email != "" {
			existingEmail[account.Email] = account
		}
	}

	added := 0
	affectedIDs := make([]string, 0, len(tokens))
	now := time.Now()
	for _, raw := range tokens {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		email := ""
		cookie := ""
		password := ""
		totpSecret := ""
		legacyToken := ""
		kind, parsedCard, detectErr := DetectGrokCredentialLine(trimmed)
		if detectErr != nil {
			continue
		}
		var card GrokCardAccount
		if kind == "kami" {
			card = parsedCard
			email, password, totpSecret, legacyToken, cookie =
				card.Email, card.Password, card.TOTPSecret, card.LegacyToken, card.OldCookie
		} else {
			if strings.Contains(trimmed, "----") {
				parts := strings.SplitN(trimmed, "----", 2)
				email = strings.TrimSpace(parts[0])
				cookie = strings.TrimSpace(parts[1])
			} else {
				cookie = trimmed
			}
			if isGrokLegacyToken(cookie) {
				legacyToken = cookie
				cookie = fmt.Sprintf("sso=%s; sso-rw=%s", cookie, cookie)
			}
			if cookie == "" || existingCookie[cookie] {
				continue
			}
		}

		if target := existingEmail[email]; email != "" && target != nil {
			credentialsChanged := false
			if password != "" && password != target.Password {
				target.Password = password
				credentialsChanged = true
			}
			if totpSecret != "" && totpSecret != target.TOTPSecret {
				target.TOTPSecret = totpSecret
				credentialsChanged = true
			}
			if legacyToken != "" && legacyToken != target.LegacyToken {
				target.LegacyToken = legacyToken
				credentialsChanged = true
			}
			if cookie != "" && cookie != target.Cookie && !existingCookie[cookie] {
				p.updateGrokCookieLocked(target, cookie)
				target.Status = accounts.StatusActive
				target.LastError = ""
				target.ActivatedAt = now
				credentialsChanged = true
			}
			if card.Proxy != "" && card.Proxy != target.Proxy {
				target.Proxy = card.Proxy
				credentialsChanged = true
			}
			if credentialsChanged {
				affectedIDs = append(affectedIDs, target.ID)
			}
			continue
		}
		if cookie != "" && existingCookie[cookie] {
			continue
		}

		accountProxy := card.Proxy
		if accountProxy == "" && p.proxyPool != nil {
			accountProxy = p.proxyPool.Allocate()
		}
		id := fmt.Sprintf("grok-%s", uuid.NewString()[:8])
		if email != "" && strings.Contains(email, "@") {
			id = "grok-" + strings.Split(email, "@")[0]
		}

		status := accounts.StatusActive
		if cookie == "" {
			status = accounts.StatusPending
		}
		account := &grokAccount{
			ID:          id,
			Email:       email,
			Password:    password,
			TOTPSecret:  totpSecret,
			LegacyToken: legacyToken,
			Cookie:      cookie,
			Proxy:       accountProxy,
			Status:      status,
			CreatedAt:   now,
			ActivatedAt: now,
		}
		p.accounts = append(p.accounts, account)
		existingCookie[cookie] = true
		if email != "" {
			existingEmail[email] = account
		}
		added++
		affectedIDs = append(affectedIDs, account.ID)
	}

	if added > 0 {
		p.notifyImageQuotaLocked()
		p.rebalanceLocked(now)
		if persist {
			go p.persistToDisk()
		}
	}
	return added, affectedIDs
}

// Rebalance 对 Grok 号池执行热池与待命池调谐
func (p *GrokProvider) Rebalance() []accounts.RebalanceResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	return []accounts.RebalanceResult{p.rebalanceLocked(time.Now())}
}

func (p *GrokProvider) rebalanceLocked(now time.Time) accounts.RebalanceResult {
	res := accounts.RebalanceResult{
		Type:   "grok_free",
		Target: p.policy.ActiveTarget,
	}

	if !p.policy.Enabled() || len(p.accounts) == 0 {
		slots := p.countSlotsLocked(now)
		res.Working, res.Healthy, res.Standby = slots[0], slots[1], slots[2]
		return res
	}

	justDemoted := make(map[string]bool)
	demote := func(a *grokAccount) {
		a.Status = accounts.StatusStandby
		justDemoted[a.ID] = true
		res.Demoted++
	}

	// 1. 定时轮换
	if p.policy.RotateInterval > 0 {
		if p.lastRotate.IsZero() {
			p.lastRotate = now
		} else if now.Sub(p.lastRotate) >= p.policy.RotateInterval {
			p.lastRotate = now
			slots := p.countSlotsLocked(now)
			standbyCount := slots[2]
			if standbyCount > 0 {
				cands := p.getDemotableAccountsLocked()
				n := int(math.Ceil(float64(len(cands)) * p.policy.RotateRatio))
				if n > standbyCount {
					n = standbyCount
				}
				for i := 0; i < n && i < len(cands); i++ {
					demote(cands[i])
					res.Rotated++
				}
			}
		}
	}

	// 2. 超额收缩
	slots := p.countSlotsLocked(now)
	working := slots[0]
	limit := p.policy.ActiveTarget
	if p.policy.MaxActive > 0 && p.policy.MaxActive < limit {
		limit = p.policy.MaxActive
	}
	if working > limit {
		for _, a := range p.getDemotableAccountsLocked() {
			if working <= limit {
				break
			}
			demote(a)
			working--
		}
	}

	// 3. 补位
	slots = p.countSlotsLocked(now)
	working, healthy := slots[0], slots[1]
	want := p.policy.ActiveTarget - working
	if d := p.policy.MinHealthy - healthy; d > want {
		want = d
	}
	if p.policy.MaxActive > 0 && want > p.policy.MaxActive-working {
		want = p.policy.MaxActive - working
	}
	if want > p.policy.ActivateBatch {
		want = p.policy.ActivateBatch
	}
	if want > 0 {
		var standbys []*grokAccount
		for _, a := range p.accounts {
			if a.Status == accounts.StatusStandby && !justDemoted[a.ID] {
				standbys = append(standbys, a)
			}
		}
		sort.SliceStable(standbys, func(i, j int) bool {
			if !standbys[i].ActivatedAt.Equal(standbys[j].ActivatedAt) {
				return standbys[i].ActivatedAt.Before(standbys[j].ActivatedAt)
			}
			return standbys[i].FailedCalls < standbys[j].FailedCalls
		})
		for _, a := range standbys {
			if want <= 0 {
				break
			}
			a.Status = accounts.StatusActive
			a.ActivatedAt = now
			a.CooldownUntil = time.Time{}
			res.Activated++
			want--
		}
	}

	finalSlots := p.countSlotsLocked(now)
	res.Working, res.Healthy, res.Standby = finalSlots[0], finalSlots[1], finalSlots[2]
	return res
}

func (p *GrokProvider) countSlotsLocked(now time.Time) [3]int {
	working, healthy, standby := 0, 0, 0
	for _, a := range p.accounts {
		if a.occupiesSlot() {
			working++
		}
		if a.Status == accounts.StatusActive && !a.IsInCooldown(now) {
			healthy++
		}
		if a.Status == accounts.StatusStandby {
			standby++
		}
	}
	return [3]int{working, healthy, standby}
}

func (p *GrokProvider) getDemotableAccountsLocked() []*grokAccount {
	var cands []*grokAccount
	for _, a := range p.accounts {
		if a.Status == accounts.StatusActive || a.Status == accounts.StatusRateLimited {
			cands = append(cands, a)
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		ri, rj := cands[i].Status == accounts.StatusRateLimited, cands[j].Status == accounts.StatusRateLimited
		if ri != rj {
			return ri
		}
		if !cands[i].ActivatedAt.Equal(cands[j].ActivatedAt) {
			return cands[i].ActivatedAt.Before(cands[j].ActivatedAt)
		}
		return cands[i].FailedCalls > cands[j].FailedCalls
	})
	return cands
}

func (p *GrokProvider) nextAccount() (*grokAccount, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	n := len(p.accounts)
	if n == 0 {
		return nil, -1, ErrNoGrokAccountAvailable
	}

	now := time.Now()
	for i := 0; i < n; i++ {
		candidateIdx := (p.idx + i) % n
		a := p.accounts[candidateIdx]
		if a.Status == accounts.StatusRateLimited && !a.IsInCooldown(now) {
			a.Status = accounts.StatusActive
			a.CooldownUntil = time.Time{}
		}
		if a.Status == accounts.StatusActive && !a.IsInCooldown(now) {
			p.idx = (candidateIdx + 1) % n
			a.TotalCalls++
			a.LastUsed = now
			return a, candidateIdx, nil
		}
	}
	return nil, -1, ErrNoGrokAccountAvailable
}

// CachedModels 返回最近一次实时拉取的 Grok 模型目录。
func (p *GrokProvider) CachedModels() []string {
	p.modelMu.RLock()
	defer p.modelMu.RUnlock()
	if len(p.cachedModels) == 0 {
		return nil
	}
	out := make([]string, len(p.cachedModels))
	copy(out, p.cachedModels)
	return out
}

// ModelsCachedAt 返回 Grok 模型目录缓存时间。
func (p *GrokProvider) ModelsCachedAt() time.Time {
	p.modelMu.RLock()
	defer p.modelMu.RUnlock()
	return p.modelsCachedAt
}

func (p *GrokProvider) defaultGrokModel() string {
	p.modelMu.RLock()
	defer p.modelMu.RUnlock()
	return p.defaultModel
}

type grokModelsResponse struct {
	Models []struct {
		ModelID   string `json:"modelId"`
		ModelMode string `json:"modelMode,omitempty"`
	} `json:"models"`
	DefaultFreeModel string `json:"defaultFreeModel"`
	DefaultAnonModel string `json:"defaultAnonModel"`
}

func (p *GrokProvider) modelCatalogTarget() (string, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now()
	for _, account := range p.accounts {
		if account.Status == accounts.StatusActive && !account.IsInCooldown(now) {
			return account.Cookie, account.Proxy
		}
	}
	if len(p.accounts) > 0 {
		return p.accounts[0].Cookie, p.accounts[0].Proxy
	}
	return "", ""
}

func isGrokInternalNoiseModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return true
	}
	return strings.HasPrefix(m, "grok-plugins-") ||
		strings.HasPrefix(m, "imagine-agent-mode") ||
		m == "imagine-video-prompt-enhance"
}

// RefreshModels 调用 Grok Web 实时模型目录端点并更新本地缓存。
func (p *GrokProvider) RefreshModels(ctx context.Context) ([]string, error) {
	cookie, proxyURL := p.modelCatalogTarget()
	body := []byte(`{"locale":"en-US"}`)
	resp, _, err := p.doRequestWithProxyFallback(ctx, proxyURL, func() (*http.Request, error) {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/rest/models", bytes.NewReader(body))
		if reqErr != nil {
			return nil, reqErr
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", grokBrowserUserAgent)
		req.Header.Set("Origin", p.baseURL)
		req.Header.Set("Referer", p.baseURL+"/")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("grok models returned HTTP %d", resp.StatusCode)
	}
	var payload grokModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	models := make([]string, 0, len(payload.Models))
	rawModels := make([]string, 0, len(payload.Models))
	for _, item := range payload.Models {
		model := strings.TrimSpace(item.ModelID)
		if model == "" || seen[model] {
			continue
		}
		seen[model] = true
		rawModels = append(rawModels, model)
		if isGrokInternalNoiseModel(model) {
			continue
		}
		models = append(models, model)
	}
	if len(rawModels) == 0 {
		return nil, errors.New("grok models returned an empty catalog")
	}
	if len(models) == 0 {
		models = rawModels
	}
	defaultModel := payload.DefaultFreeModel
	if defaultModel == "" {
		defaultModel = payload.DefaultAnonModel
	}
	if defaultModel == "" || isGrokInternalNoiseModel(defaultModel) {
		defaultModel = models[0]
	}

	p.modelMu.Lock()
	p.cachedModels = models
	p.defaultModel = defaultModel
	p.modelsCachedAt = time.Now()
	if p.modelModes == nil {
		p.modelModes = make(map[string]string)
	}
	for _, item := range payload.Models {
		if item.ModelID != "" && item.ModelMode != "" {
			p.modelModes[item.ModelID] = item.ModelMode
			p.modelModes[strings.ToLower(strings.TrimSpace(item.ModelID))] = item.ModelMode
		}
	}
	p.modelMu.Unlock()
	return p.CachedModels(), nil
}

// IsKnownGrokModel 判断模型名是否属于已知 Grok 模型或非 grok 前缀目录模型（不依赖运行时缓存）。
func IsKnownGrokModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" || m == "auto" {
		return false
	}
	return m == "grok" ||
		strings.Contains(m, "grok") ||
		m == "aurora" ||
		strings.HasPrefix(m, "imagine-agent-mode") ||
		m == "imagine-video-prompt-enhance" ||
		m == "build"
}

// OwnsModel 判断给定模型 ID 是否归属于 Grok 供应商（包含已知静态前缀/别名与实时模型目录缓存）。
func (p *GrokProvider) OwnsModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" || m == "auto" {
		return false
	}
	if IsKnownGrokModel(m) {
		return true
	}
	if p == nil {
		return false
	}
	p.modelMu.RLock()
	defer p.modelMu.RUnlock()
	for _, cm := range p.cachedModels {
		if strings.EqualFold(strings.TrimSpace(cm), m) {
			return true
		}
	}
	for k := range p.modelModes {
		if strings.EqualFold(strings.TrimSpace(k), m) {
			return true
		}
	}
	return false
}

func isGrokAliasModel(model string, forImage bool) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" || m == "grok" || m == "grok-2-image" || m == "aurora" || strings.HasPrefix(m, "grok-imagine-image") {
		return true
	}
	if forImage && strings.HasPrefix(m, "imagine-agent-mode") {
		return true
	}
	return strings.HasPrefix(m, "imagine-agent-mode")
}

func (p *GrokProvider) lookupModelModeLocked(model string) string {
	if p.modelModes == nil || model == "" {
		return ""
	}
	if mode := p.modelModes[model]; mode != "" {
		return mode
	}
	return p.modelModes[strings.ToLower(strings.TrimSpace(model))]
}

// resolveUpstreamModel 将用户传入的模型别名（如 grok-2-image / aurora / imagine-agent-mode）映射为 Grok Web 可执行的模型与模式。
func (p *GrokProvider) resolveUpstreamModel(ctx context.Context, requested string, forImage bool) (string, string) {
	requested = strings.TrimSpace(requested)
	p.modelMu.RLock()
	cachedDef := strings.TrimSpace(p.defaultModel)
	mode := p.lookupModelModeLocked(requested)
	p.modelMu.RUnlock()

	targetModel := requested
	lowerReq := strings.ToLower(targetModel)
	if targetModel == "" ||
		strings.EqualFold(targetModel, "grok") ||
		strings.EqualFold(targetModel, "grok-2-image") ||
		strings.EqualFold(targetModel, "aurora") ||
		strings.HasPrefix(lowerReq, "grok-imagine-image") ||
		(strings.HasPrefix(lowerReq, "imagine-agent-mode") && (mode == "" || forImage)) {
		if cachedDef != "" && !isGrokAliasModel(cachedDef, forImage) {
			targetModel = cachedDef
		} else {
			targetModel = "grok-3"
		}
	}

	if mode == "" {
		p.modelMu.RLock()
		mode = p.lookupModelModeLocked(targetModel)
		p.modelMu.RUnlock()
	}

	if mode == "" {
		lowerTarget := strings.ToLower(targetModel)
		switch {
		case strings.HasPrefix(lowerTarget, "grok-4-1-thinking"):
			mode = "MODEL_MODE_GROK_4_1_THINKING"
		case strings.HasPrefix(lowerTarget, "grok-420"):
			mode = "MODEL_MODE_GROK_420"
		case strings.HasPrefix(lowerTarget, "grok-3"):
			mode = "MODEL_MODE_FAST"
		default:
			mode = "MODEL_MODE_FAST"
		}
	}

	return targetModel, mode
}

type grokAccountLease struct {
	ID     string
	Email  string
	Cookie string
	Proxy  string
}

func (p *GrokProvider) leaseAccount(excludedIDs map[string]bool) (*grokAccountLease, error) {
	return p.leaseAccountForModel(excludedIDs, "")
}

func (p *GrokProvider) leaseAccountForModel(excludedIDs map[string]bool, model string) (*grokAccountLease, error) {
	return p.leaseGrokAccount(excludedIDs, model, isGrokImageModel(model))
}

func (p *GrokProvider) leaseGrokAccount(excludedIDs map[string]bool, model string, forImage bool) (*grokAccountLease, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	n := len(p.accounts)
	if n == 0 {
		return nil, ErrNoGrokAccountAvailable
	}

	now := time.Now()

	// 候选过滤：排除已被排除、已封禁、已禁用、已失效、全局或当前模型冷却中或无凭据的账号
	isCandidate := func(a *grokAccount) bool {
		if a == nil || (excludedIDs != nil && excludedIDs[a.ID]) {
			return false
		}
		if a.Status == accounts.StatusRateLimited && !a.IsInCooldown(now) {
			a.Status = accounts.StatusActive
			a.CooldownUntil = time.Time{}
		}
		a.pruneExpiredModelCooldowns(now)
		if a.Status != accounts.StatusActive || a.IsInCooldown(now) || a.Cookie == "" {
			return false
		}
		if model != "" && a.IsModelInCooldown(model, now) {
			return false
		}
		if forImage && a.imageQuotaLimited(now) {
			return false
		}
		// 若已有明确凭据失效错误记录且未更换新 Cookie，自动置为 expired 并跳过
		if invalidGrokAccount(a) {
			a.Status = accounts.StatusExpired
			return false
		}
		return true
	}

	// 第一轮优先挑选完全无报错记录的健康活跃账号
	for i := 0; i < n; i++ {
		candidateIdx := (p.idx + i) % n
		a := p.accounts[candidateIdx]
		if isCandidate(a) && a.LastError == "" {
			p.idx = (candidateIdx + 1) % n
			a.TotalCalls++
			a.LastUsed = now
			return &grokAccountLease{
				ID:     a.ID,
				Email:  a.Email,
				Cookie: a.Cookie,
				Proxy:  a.Proxy,
			}, nil
		}
	}

	// 第二轮选择其余候选可用账号
	for i := 0; i < n; i++ {
		candidateIdx := (p.idx + i) % n
		a := p.accounts[candidateIdx]
		if isCandidate(a) {
			p.idx = (candidateIdx + 1) % n
			a.TotalCalls++
			a.LastUsed = now
			return &grokAccountLease{
				ID:     a.ID,
				Email:  a.Email,
				Cookie: a.Cookie,
				Proxy:  a.Proxy,
			}, nil
		}
	}

	if forImage {
		return nil, ErrNoGrokImageQuotaAvailable
	}
	return nil, ErrNoGrokAccountAvailable
}

func isGrokImageModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	return m == "grok-2-image" || m == "aurora" || strings.Contains(m, "imagine")
}

func readGrokErrorSnippet(body io.Reader) string {
	if body == nil {
		return ""
	}
	raw, _ := io.ReadAll(io.LimitReader(body, 4096))
	return strings.TrimSpace(string(raw))
}

func extractGrokErrorMessage(body string) string {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return ""
	}
	var parsed struct {
		Error *struct {
			Message string `json:"message"`
			Detail  string `json:"detail"`
		} `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal([]byte(trimmed), &parsed) == nil {
		if parsed.Error != nil {
			if msg := strings.TrimSpace(parsed.Error.Message); msg != "" {
				return msg
			}
			if msg := strings.TrimSpace(parsed.Error.Detail); msg != "" {
				return msg
			}
		}
		if msg := strings.TrimSpace(parsed.Message); msg != "" {
			return msg
		}
		if msg := strings.TrimSpace(parsed.Detail); msg != "" {
			return msg
		}
	}
	if len(trimmed) > 240 {
		return trimmed[:240]
	}
	return trimmed
}

func isGrokModelSpecificRateLimit(modelScope, body string) bool {
	scope := normalizeGrokModelKey(modelScope)
	if scope == "" {
		return false
	}
	lower := strings.ToLower(body)
	if msg := extractGrokErrorMessage(body); msg != "" {
		lower += " " + strings.ToLower(msg)
	}
	if strings.TrimSpace(lower) == "" {
		return false
	}
	if strings.Contains(lower, scope) {
		return true
	}
	for _, kw := range []string{
		"grok-4",
		"grok-420",
		"grok-4-1",
		"thinking",
		"deepsearch",
		"deepersearch",
		"supergrok",
		"upgrade",
		"subscription",
		"premium",
		"free tier",
		"free user",
		"free account",
		"entitlement",
		"model",
		"quota",
		"reached your limit",
		"reached the limit",
		"you've reached",
		"limit for",
		"usage limit",
		"daily limit",
		"hourly limit",
		"message limit",
		"image limit",
		"image generation limit",
		"generation limit",
		"credits",
		"switch to",
		"try grok-3",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func (p *GrokProvider) reportOutcomeByID(id string, success bool, statusCode int, errMsg string) {
	p.reportOutcomeForModelByID(id, "", success, statusCode, errMsg)
}

func (p *GrokProvider) reportOutcomeForModelByID(id, modelScope string, success bool, statusCode int, errMsg string) {
	p.mu.Lock()
	var acct *grokAccount
	for _, a := range p.accounts {
		if a.ID == id {
			acct = a
			break
		}
	}
	if acct == nil {
		p.mu.Unlock()
		return
	}

	now := time.Now()
	if success {
		acct.LastError = ""
		if key := normalizeGrokModelKey(modelScope); key != "" && acct.ModelCooldowns != nil {
			delete(acct.ModelCooldowns, key)
		}
		p.mu.Unlock()
		return
	}

	acct.FailedCalls++
	acct.LastError = errMsg
	needPersist := false
	needRebalance := false

	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		acct.Status = accounts.StatusExpired
		acct.LastError = fmt.Sprintf("凭据已失效 HTTP %d: %s", statusCode, errMsg)
		needPersist = true
		needRebalance = true
	} else if statusCode == http.StatusTooManyRequests {
		if modelScope != "" && isGrokModelSpecificRateLimit(modelScope, errMsg) {
			if acct.ModelCooldowns == nil {
				acct.ModelCooldowns = make(map[string]time.Time)
			}
			acct.ModelCooldowns[normalizeGrokModelKey(modelScope)] = now.Add(10 * time.Minute)
			detail := extractGrokErrorMessage(errMsg)
			if detail == "" {
				detail = "model quota rate limited"
			}
			acct.LastError = fmt.Sprintf("模型 %s 限流 (429): %s", modelScope, detail)
		} else {
			acct.Status = accounts.StatusRateLimited
			acct.CooldownUntil = now.Add(10 * time.Minute)
			needPersist = true
		}
	}
	if needRebalance {
		p.rebalanceLocked(now)
	}
	p.mu.Unlock()

	if needPersist {
		go p.persistToDB()
	}
}

func sanitizeTraceErr(errStr string) string {
	errStr = strings.ReplaceAll(errStr, ":", "_")
	errStr = strings.ReplaceAll(errStr, " ", "_")
	errStr = strings.ReplaceAll(errStr, "\"", "")
	if len(errStr) > 40 {
		return errStr[:40]
	}
	return errStr
}

func (p *GrokProvider) reportStatus(idx int, success bool, isRateLimit bool, errMsg string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if idx < 0 || idx >= len(p.accounts) {
		return
	}
	a := p.accounts[idx]
	if success {
		a.LastError = ""
	} else {
		a.FailedCalls++
		a.LastError = errMsg
		if isRateLimit {
			a.Status = accounts.StatusRateLimited
			a.CooldownUntil = time.Now().Add(10 * time.Minute)
		}
	}
}

func (p *GrokProvider) createHTTPClient(proxyURL string) *http.Client {
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   4 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:       10,
		IdleConnTimeout:    30 * time.Second,
		DisableCompression: false,
	}
	if proxyURL != "" {
		if parsed, err := url.Parse(proxyURL); err == nil {
			transport.Proxy = http.ProxyURL(parsed)
		}
	}
	return &http.Client{
		Transport: transport,
		Timeout:   120 * time.Second,
	}
}

func isGrokProxyTransportError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, kw := range []string{
		"proxyconnect",
		"connection refused",
		"socks",
		"no such host",
		"i/o timeout",
		"dial tcp",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// doRequestWithProxyFallback 优先使用账号粘性代理发起请求；若代理本身不可达，上报代理池熔断并依次尝试健康备选代理与直连兜底。
func (p *GrokProvider) doRequestWithProxyFallback(ctx context.Context, primaryProxy string, buildReq func() (*http.Request, error)) (*http.Response, string, error) {
	return p.doRequestReportingProxyErrors(ctx, primaryProxy, buildReq, error.Error)
}

func (p *GrokProvider) doRequestReportingProxyErrors(ctx context.Context, primaryProxy string, buildReq func() (*http.Request, error), reportError func(error) string) (*http.Response, string, error) {
	candidates := []string{primaryProxy}
	if primaryProxy == "" {
		req, err := buildReq()
		if err != nil {
			return nil, "", err
		}
		resp, err := p.createHTTPClient("").Do(req)
		return resp, "", err
	}

	seen := map[string]bool{primaryProxy: true}
	var lastErr error
	for idx := 0; idx < len(candidates); idx++ {
		proxyURL := candidates[idx]
		req, err := buildReq()
		if err != nil {
			return nil, proxyURL, err
		}
		start := time.Now()
		resp, err := p.createHTTPClient(proxyURL).Do(req)
		if err == nil {
			if proxyURL != "" && p.proxyPool != nil {
				p.proxyPool.ReportSuccess(proxyURL, time.Since(start).Milliseconds())
			}
			return resp, proxyURL, nil
		}
		lastErr = err
		if proxyURL != "" && isGrokProxyTransportError(err) {
			if p.proxyPool != nil {
				p.proxyPool.ReportFailure(proxyURL, reportError(err))
				altProxy := p.proxyPool.AllocateHealthy(seen)
				if altProxy != "" && !seen[altProxy] && p.proxyPool.IsHealthy(altProxy) {
					seen[altProxy] = true
					candidates = append(candidates, altProxy)
					continue
				}
			}
			if !seen[""] {
				seen[""] = true
				candidates = append(candidates, "")
			}
			continue
		}
		return nil, proxyURL, err
	}
	return nil, primaryProxy, lastErr
}

// ImageCapableCount 返回当前号池中活跃、非冷却/非失效且已确认具备可用生图额度的账号数。
func (p *GrokProvider) ImageCapableCount() int {
	if p == nil {
		return 0
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.imageCapableCountLocked(time.Now())
}

func (p *GrokProvider) imageCapableCountLocked(now time.Time) int {
	count := 0
	for _, a := range p.accounts {
		if a == nil || a.Cookie == "" || invalidGrokAccount(a) {
			continue
		}
		if a.Status != accounts.StatusActive || a.IsInCooldown(now) {
			continue
		}
		if a.ImageQuotaAvailable != nil && *a.ImageQuotaAvailable && !a.imageQuotaLimited(now) {
			count++
		}
	}
	return count
}

// Descriptor 返回供应商插件元信息
func (p *GrokProvider) Descriptor() ProviderDescriptor {
	stats := p.Stats()
	imageCapable := p.ImageCapableCount()
	var models []string
	if stats.Active > 0 {
		models = p.CachedModels()
	}
	caps := []string{"chat"}
	var imageModels []string
	if imageCapable > 0 {
		caps = append(caps, "image_generation")
		imageModels = []string{"grok-2-image"}
	}
	return ProviderDescriptor{
		ID:                    "grok",
		Name:                  "xAI Grok",
		Vendor:                "xAI",
		Status:                "enabled",
		Version:               "1.0.0",
		Description:           "Grok.com / X 免登与 SSO 免费号池插件（支持实时模型目录与 Aurora Image 逆向生图）",
		SupportedAccountTypes: []string{"free", "sso_cookie", "kami"},
		CredentialFormats:     []string{"auto", "kami", "cookie"},
		Capabilities:          caps,
		SupportedCapabilities: []string{"chat", "image_generation"},
		FeaturedModels:        models,
		ImageModels:           imageModels,
		Tags:                  MakeTags("daily-credits", "cookie-pool", "reverse-web", "img-flux-wanx"),
		CostType:              "daily_credits",
		AuthType:              "cookie",
	}
}

// Stats 统计号池状态
func (p *GrokProvider) Stats() accounts.PoolStats {
	p.mu.RLock()
	defer p.mu.RUnlock()

	now := time.Now()
	var stats accounts.PoolStats
	stats.Total = len(p.accounts)
	for _, a := range p.accounts {
		stats.TotalCalls += a.TotalCalls
		stats.FailedCalls += a.FailedCalls
		switch a.Status {
		case accounts.StatusActive:
			if a.IsInCooldown(now) {
				stats.RateLimited++
			} else {
				stats.Active++
				if a.imageQuotaLimited(now) {
					stats.ImageLimited++
				}
			}
		case accounts.StatusStandby:
			stats.Standby++
		case accounts.StatusPending:
			stats.Pending++
		case accounts.StatusRateLimited:
			stats.RateLimited++
		case accounts.StatusExpired:
			stats.Expired++
		case accounts.StatusDisabled:
			stats.Disabled++
		case accounts.StatusBanned:
			stats.Banned++
		}
	}
	return stats
}

// ListAccounts 返回脱敏的账号列表
func (p *GrokProvider) ListAccounts(typeFilter, statusFilter, search string) []accounts.AccountSnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()

	typeFilter = strings.ToLower(strings.TrimSpace(typeFilter))
	statusFilter = strings.ToLower(strings.TrimSpace(statusFilter))
	search = strings.ToLower(strings.TrimSpace(search))

	out := make([]accounts.AccountSnapshot, 0, len(p.accounts))
	now := time.Now()
	for _, a := range p.accounts {
		accountType := "sso_cookie"
		if a.Password != "" {
			accountType = "kami"
		}
		if typeFilter != "" && typeFilter != "all" && typeFilter != accountType && !(typeFilter == "cookie" && accountType == "sso_cookie") {
			continue
		}
		st := a.Status.String()
		if a.Status == accounts.StatusActive && a.IsInCooldown(now) {
			st = "rate_limited"
		}
		if statusFilter != "" && statusFilter != "all" && st != statusFilter {
			continue
		}
		if search != "" {
			haystack := strings.ToLower(fmt.Sprintf("%s %s %s %s", a.ID, a.Email, a.Proxy, a.Remark))
			if !strings.Contains(haystack, search) {
				continue
			}
		}

		preview := a.Cookie
		if preview == "" {
			if a.LegacyToken != "" {
				preview = "旧 Token 未启用"
			} else {
				preview = "未提取 SSO"
			}
		} else if len(preview) > 16 {
			preview = preview[:8] + "..." + preview[len(preview)-6:]
		}

		cd := ""
		if !a.CooldownUntil.IsZero() {
			cd = a.CooldownUntil.Format(time.RFC3339)
		}
		lastUsed := ""
		if !a.LastUsed.IsZero() {
			lastUsed = a.LastUsed.Format(time.RFC3339)
		}
		actionStartedAt := ""
		if !a.ActionStartedAt.IsZero() {
			actionStartedAt = a.ActionStartedAt.Format(time.RFC3339)
		}
		lastActionAt := ""
		if !a.LastActionAt.IsZero() {
			lastActionAt = a.LastActionAt.Format(time.RFC3339)
		}
		quotaReset, quotaChecked := "", ""
		if !a.ImageQuotaResetAt.IsZero() {
			quotaReset = a.ImageQuotaResetAt.Format(time.RFC3339)
		}
		if !a.ImageQuotaCheckedAt.IsZero() {
			quotaChecked = a.ImageQuotaCheckedAt.Format(time.RFC3339)
		}

		out = append(out, accounts.AccountSnapshot{
			ID:                  a.ID,
			Email:               a.Email,
			Remark:              a.Remark,
			Type:                accountType,
			Status:              st,
			PlanType:            "grok_free",
			TokenPreview:        preview,
			HasKamiCredentials:  a.Password != "",
			HasTOTPSecret:       a.TOTPSecret != "",
			Proxy:               a.Proxy,
			TotalCalls:          a.TotalCalls,
			FailedCalls:         a.FailedCalls,
			CooldownUntil:       cd,
			ActiveAction:        a.ActiveAction,
			ActionPhase:         a.ActionPhase,
			ActionPhaseLabel:    a.ActionPhaseLabel,
			ActionQueuePos:      a.ActionQueuePos,
			ActionTaskID:        a.ActionTaskID,
			ActionStartedAt:     actionStartedAt,
			LastAction:          a.LastAction,
			LastActionOK:        a.LastActionOK,
			LastActionSummary:   a.LastActionSummary,
			LastActionAt:        lastActionAt,
			LastUsed:            lastUsed,
			LastError:           a.LastError,
			ImageQuotaAvailable: a.ImageQuotaAvailable,
			ImageQuotaRemaining: a.ImageQuotaRemaining,
			ImageQuotaResetAt:   quotaReset,
			ImageQuotaCheckedAt: quotaChecked,
			ImageQuotaReason:    a.imageQuotaDisplayReason(),
			QuotaProbeFailed:    a.imageQuotaProbeError != "",
			QuotaResetEstimated: a.ImageQuotaResetEstimate,
			CreatedAt:           a.CreatedAt.Format(time.RFC3339),
			Capabilities:        []string{"chat", "image_generation"},
		})
	}
	return out
}

func normalizeGrokCredentialLines(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			out = append(out, trimmed)
		}
	}
	return out
}

// ImportCredentials 导入 Grok Cookie 或卡密凭据；auto 模式逐行自动识别混合格式。
func (p *GrokProvider) ImportCredentials(req ImportRequest) (ImportResult, error) {
	credentialType := strings.ToLower(strings.TrimSpace(req.CredentialType))
	if credentialType == "" {
		credentialType = "auto"
	}
	if credentialType != "auto" && credentialType != "kami" && credentialType != "cookie" {
		return ImportResult{}, errors.New("Grok 支持 auto 自动识别、kami 卡密或 cookie SSO 凭据")
	}

	rawTokens := make([]string, 0, len(req.Tokens))
	rawTokens = append(rawTokens, req.Tokens...)
	if strings.TrimSpace(req.RawText) != "" {
		for _, line := range strings.Split(req.RawText, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				rawTokens = append(rawTokens, trimmed)
			}
		}
	}
	tokens := normalizeGrokCredentialLines(rawTokens)
	importTokens := make([]string, 0, len(tokens))
	unknownLines := make([]string, 0)
	failed := 0
	detectedKami := 0
	detectedCookie := 0
	llmKami := 0
	llmCookie := 0
	for _, line := range tokens {
		kind, _, err := DetectGrokCredentialLine(line)
		if err != nil {
			if credentialType == "auto" {
				unknownLines = append(unknownLines, line)
			}
			failed++
			continue
		}
		if credentialType != "auto" && kind != credentialType {
			failed++
			continue
		}
		importTokens = append(importTokens, line)
		switch kind {
		case "kami":
			detectedKami++
		case "cookie":
			detectedCookie++
		}
	}

	learnedPatterns := p.learnedGrokCredentialPatterns()
	learnedKami := 0
	learnedCookie := 0
	llmLines := make([]string, 0, len(unknownLines))
	for _, line := range unknownLines {
		kind, value, matched := p.matchLearnedGrokCredential(line, learnedPatterns)
		if !matched {
			llmLines = append(llmLines, line)
			continue
		}
		failed--
		importTokens = append(importTokens, value)
		switch kind {
		case "kami":
			learnedKami++
		case "cookie":
			learnedCookie++
		}
	}

	llmFallbackUsed := false
	var llmError string
	if len(llmLines) > 0 && credentialType == "auto" {
		p.mu.RLock()
		llmFn := p.grokCredentialLLMFn
		p.mu.RUnlock()
		if llmFn != nil {
			llmFallbackUsed = true
			ctx, cancel := context.WithTimeout(context.Background(), grokCredentialLLMTimeout)
			items, err := llmFn(ctx, llmLines)
			cancel()
			if err != nil {
				llmError = grokCredentialLLMError(err)
			} else {
				for _, item := range items {
					original := ""
					if item.Index >= 0 && item.Index < len(llmLines) {
						original = llmLines[item.Index]
					}
					kind, validateErr := validateGrokCredentialLLMResult(original, item)
					if validateErr != nil || kind == "unknown" || original == "" {
						continue
					}
					failed--
					value := strings.TrimSpace(item.Value)
					importTokens = append(importTokens, value)
					switch kind {
					case "kami":
						llmKami++
					case "cookie":
						llmCookie++
					}
					_ = p.learnGrokCredentialPattern(original, value, kind)
				}
			}
		}
	}
	if failed < 0 {
		failed = 0
	}

	added, affectedIDs := p.addAccounts(importTokens, req.Persist)
	p.mu.RLock()
	total := len(p.accounts)
	loginIDs := make([]string, 0, len(affectedIDs))
	for _, id := range affectedIDs {
		if account := p.findGrokAccountLocked(id); account != nil && account.Password != "" && account.Cookie == "" && account.TOTPSecret != "" {
			loginIDs = append(loginIDs, id)
		}
	}
	p.mu.RUnlock()

	skipped := len(tokens) - added - failed
	if skipped < 0 {
		skipped = 0
	}
	messages := []string{fmt.Sprintf("成功导入 %d 个 Grok 凭据", added)}
	if credentialType == "auto" {
		detectionMessage := fmt.Sprintf("自动识别：卡密 %d 条，SSO Cookie %d 条", detectedKami, detectedCookie)
		if learnedKami+learnedCookie > 0 {
			detectionMessage += fmt.Sprintf("；记忆格式：卡密 %d 条，SSO Cookie %d 条", learnedKami, learnedCookie)
		}
		if llmFallbackUsed {
			detectionMessage += fmt.Sprintf("；LLM 兜底：卡密 %d 条，SSO Cookie %d 条", llmKami, llmCookie)
		}
		detectionMessage += fmt.Sprintf("，无法识别 %d 条", failed)
		messages = append(messages, detectionMessage)
		if llmError != "" {
			messages = append(messages, llmError)
		}
	}
	var loginTask *KamiLoginTask
	if req.AutoLogin && len(loginIDs) > 0 {
		if task, err := p.StartKamiLoginBatch(loginIDs, req.Headless); err == nil {
			loginTask = &task
			messages = append(messages, fmt.Sprintf("已启动后台重登任务，队列 %d 个账号", task.Total-task.Completed))
		} else {
			messages = append(messages, "自动重登未启动: "+err.Error())
		}
	}

	return ImportResult{
		Added:     added,
		Skipped:   skipped,
		Failed:    failed,
		TotalPool: total,
		Persisted: req.Persist,
		Messages:  messages,
		LoginTask: loginTask,
	}, nil
}

// ExecuteAccountAction 执行单账号运维操作
func (p *GrokProvider) ExecuteAccountAction(id, action string) (map[string]interface{}, error) {
	return p.ExecuteAccountActionWithOpts(id, action, false)
}

func (p *GrokProvider) executeGrokProbe(id string) (map[string]interface{}, error) {
	p.mu.RLock()
	target := p.findGrokAccountLocked(id)
	if target == nil {
		p.mu.RUnlock()
		return nil, errors.New("账号不存在")
	}
	email := target.Email
	proxyURL := target.Proxy
	cookie := target.Cookie
	p.mu.RUnlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	start := time.Now()
	resp, _, err := p.doRequestWithProxyFallback(ctx, proxyURL, func() (*http.Request, error) {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/rest/app-chat/conversations?limit=1", nil)
		if reqErr != nil {
			return nil, reqErr
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Referer", p.baseURL+"/")
		return req, nil
	})
	latency := time.Since(start).Milliseconds()
	if err != nil {
		errMsg := fmt.Sprintf("网络连接异常: %v", err)
		p.mu.Lock()
		if account := p.findGrokAccountLocked(id); account != nil {
			account.FailedCalls++
			account.LastError = errMsg
		}
		p.mu.Unlock()
		go p.persistToDB()
		return map[string]interface{}{
			"id":         id,
			"email":      email,
			"ok":         false,
			"status":     "network_error",
			"latency_ms": latency,
			"error":      errMsg,
		}, nil
	}
	defer resp.Body.Close()

	p.mu.Lock()
	defer p.mu.Unlock()
	target = p.findGrokAccountLocked(id)
	if target == nil {
		return nil, errors.New("账号不存在")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		target.Status = accounts.StatusExpired
		target.LastError = fmt.Sprintf("凭据已失效 HTTP %d", resp.StatusCode)
		go p.persistToDB()
		return map[string]interface{}{
			"id":          id,
			"email":       email,
			"ok":          false,
			"status":      "expired",
			"http_status": resp.StatusCode,
			"latency_ms":  latency,
			"error":       target.LastError,
		}, nil
	}
	if resp.StatusCode != http.StatusOK {
		target.LastError = fmt.Sprintf("探测异常 HTTP %d", resp.StatusCode)
		go p.persistToDB()
		return map[string]interface{}{
			"id":          id,
			"email":       email,
			"ok":          false,
			"status":      target.Status.String(),
			"http_status": resp.StatusCode,
			"latency_ms":  latency,
			"error":       target.LastError,
		}, nil
	}

	target.LastError = ""
	target.Status = accounts.StatusActive
	go p.persistToDB()
	models := p.CachedModels()
	return map[string]interface{}{
		"id":           id,
		"email":        email,
		"ok":           true,
		"status":       "active",
		"http_status":  resp.StatusCode,
		"latency_ms":   latency,
		"models_count": len(models),
		"models":       models,
		"message":      fmt.Sprintf("测活通过 (%dms)", latency),
	}, nil
}

// RefreshImageQuota probes one account and records the result for scheduling
// and the admin pool view. It never falls back to another image provider.
func (p *GrokProvider) RefreshImageQuota(ctx context.Context, id string) (map[string]interface{}, error) {
	p.mu.Lock()
	a := p.findGrokAccountLocked(id)
	if a == nil {
		p.mu.Unlock()
		return nil, errors.New("账号不存在")
	}
	cookie, proxyURL := a.Cookie, a.Proxy
	started := time.Now()
	a.imageQuotaLastAttempt = started
	p.mu.Unlock()
	current := func(a *grokAccount) bool {
		return a != nil && a.Cookie == cookie && a.imageQuotaLastAttempt == started && !a.ImageQuotaCheckedAt.After(started)
	}
	fail := func(reason string) (map[string]interface{}, error) {
		p.mu.Lock()
		if a := p.findGrokAccountLocked(id); current(a) {
			a.imageQuotaProbeError = reason
			p.notifyImageQuotaLocked()
		}
		p.mu.Unlock()
		return nil, errors.New(reason)
	}
	if cookie == "" {
		return fail("账号尚未配置 Grok Cookie")
	}
	resp, effectiveProxy, err := p.doRequestReportingProxyErrors(ctx, proxyURL, func() (*http.Request, error) {
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/rest/media/imagine/quota_info", strings.NewReader("{}"))
		if e == nil {
			req.Header.Set("User-Agent", grokBrowserUserAgent)
			req.Header.Set("Cookie", cookie)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", req.URL.Scheme+"://"+req.URL.Host)
			req.Header.Set("Referer", p.baseURL+"/imagine")
		}
		return req, e
	}, func(err error) string { return grokQuotaNetworkReason(true, err) })
	if err != nil {
		return fail(grokQuotaNetworkReason(effectiveProxy != "", err))
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if reason := grokQuotaHTTPReason(resp, body); reason != "" {
		return fail(reason)
	}
	if readErr != nil {
		return fail(fmt.Sprintf("HTTP %d：读取额度响应失败（%s）", resp.StatusCode, grokQuotaNetworkReason(effectiveProxy != "", readErr)))
	}
	checked := time.Now().UTC()
	quota, err := parseGrokImageQuota(body, checked)
	if err != nil {
		return fail(fmt.Sprintf("HTTP %d：响应缺少有效的生图额度数据（%s）", resp.StatusCode, grokQuotaBodyKind(resp, body)))
	}
	p.mu.Lock()
	if a := p.findGrokAccountLocked(id); current(a) {
		a.ImageQuotaAvailable = &quota.available
		a.ImageQuotaRemaining = quota.remaining
		a.ImageQuotaResetAt = quota.reset
		a.ImageQuotaResetEstimate = quota.resetEstimated
		a.ImageQuotaCheckedAt = checked
		a.ImageQuotaReason = quota.reason
		a.imageQuotaProbeError = ""
		a.ImageQuotaCooldownUntil = time.Time{}
		p.notifyImageQuotaLocked()
	}
	p.mu.Unlock()
	return map[string]interface{}{"id": id, "available": quota.available, "remaining": quota.remaining, "reset_at": quotaTime(quota.reset), "reset_estimated": quota.resetEstimated, "checked_at": checked, "reason": quota.reason}, nil
}

// GetLoginHelper 返回指定 Grok 卡密账号的一次性手动登录辅助信息（邮箱、密码与实时 6 位 TOTP），
// 仅限受 AdminAuthorization 保护的显式管理端点按需读取，绝不随 ListAccounts 下发。
func (p *GrokProvider) GetLoginHelper(id string) (map[string]interface{}, error) {
	p.mu.RLock()
	target := p.findGrokAccountLocked(strings.TrimSpace(id))
	if target == nil {
		p.mu.RUnlock()
		return nil, errors.New("账号不存在")
	}
	acctID := target.ID
	email := target.Email
	password := target.Password
	totpSecret := target.TOTPSecret
	proxyURL := target.Proxy
	p.mu.RUnlock()

	res := map[string]interface{}{
		"id":           acctID,
		"email":        email,
		"password":     password,
		"has_password": password != "",
		"has_totp":     totpSecret != "",
		"proxy":        proxyURL,
	}
	if totpSecret != "" {
		code, remaining, err := accounts.GenerateTOTP(totpSecret, time.Now())
		if err != nil {
			res["totp_error"] = err.Error()
		} else {
			res["totp_code"] = code
			res["totp_remaining_seconds"] = remaining
		}
	}
	return res, nil
}

// ExecuteAccountActionWithOpts 执行单账号运维操作（带选项）。
func (p *GrokProvider) ExecuteAccountActionWithOpts(id, action string, headless bool) (map[string]interface{}, error) {
	return p.ExecuteAccountActionWithLoginOpts(id, action, headless, nil, "")
}

// ExecuteAccountActionWithLoginOpts 执行单账号运维操作，并允许透传代理模式与浏览器配置目录。
func (p *GrokProvider) ExecuteAccountActionWithLoginOpts(id, action string, headless bool, useProxy *bool, userDataDir string) (map[string]interface{}, error) {
	action = strings.ToLower(strings.TrimSpace(action))

	if action == "login" || action == "relogin" || action == "refresh" {
		p.mu.RLock()
		target := p.findGrokAccountLocked(id)
		if target == nil {
			p.mu.RUnlock()
			return nil, errors.New("账号不存在")
		}
		email := target.Email
		status := target.Status.String()
		if target.Status == accounts.StatusDisabled {
			p.mu.RUnlock()
			return nil, errors.New("账号已停用，请先启用后再重登")
		}
		if target.Email == "" || target.Password == "" {
			p.mu.RUnlock()
			return nil, errors.New("该账号未配置邮箱与密码凭据，无法自动登录")
		}
		p.mu.RUnlock()

		task, err := p.StartKamiLoginBatchWithOptions([]string{id}, GrokLoginTaskOptions{
			Headless:    headless,
			UseProxy:    useProxy,
			UserDataDir: userDataDir,
		})
		if err != nil {
			return nil, err
		}
		modeHint := "原生 Chrome 有头模式（使用代理），请在弹出的窗口中完成登录与验证"
		if headless {
			modeHint = "无头模式"
		} else if useProxy != nil && !*useProxy {
			modeHint = "原生 Chrome 有头模式（跟随本机网络直连），请在弹出的窗口中完成登录与验证"
		}
		message := fmt.Sprintf("账号 %s 已加入 Grok 重登任务（%s）", email, modeHint)
		if task.CurrentAccountID != "" && task.CurrentAccountID != id {
			for index, queuedID := range task.QueuedAccountIDs {
				if queuedID == id {
					message = fmt.Sprintf("账号 %s 已加入 Grok 重登队列（排队 #%d，%s）", email, index+1, modeHint)
					break
				}
			}
		}
		return map[string]interface{}{
			"id":      id,
			"email":   email,
			"status":  status,
			"queued":  true,
			"task_id": task.ID,
			"task":    task,
			"message": message,
		}, nil
	}

	if action == "totp" {
		p.mu.RLock()
		target := p.findGrokAccountLocked(id)
		if target == nil {
			p.mu.RUnlock()
			return nil, errors.New("账号不存在")
		}
		email := target.Email
		secret := target.TOTPSecret
		p.mu.RUnlock()
		if secret == "" {
			return nil, errors.New("该账号未配置 2FA 密钥")
		}
		code, remaining, err := accounts.GenerateTOTP(secret, time.Now())
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{
			"id":                id,
			"email":             email,
			"totp_code":         code,
			"remaining_seconds": remaining,
			"message":           fmt.Sprintf("2FA 动态码: %s (剩余 %ds)", code, remaining),
		}, nil
	}

	if action == "get_cookie" {
		p.mu.RLock()
		target := p.findGrokAccountLocked(id)
		if target == nil {
			p.mu.RUnlock()
			return nil, errors.New("账号不存在")
		}
		cookie := target.Cookie
		email := target.Email
		p.mu.RUnlock()
		return map[string]interface{}{
			"id":     id,
			"email":  email,
			"cookie": cookie,
		}, nil
	}

	if action == "probe" || action == "test" {
		return p.executeGrokProbe(id)
	}
	if action == "refresh_quota" || action == "quota" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return p.RefreshImageQuota(ctx, id)
	}

	p.mu.Lock()
	var target *grokAccount
	targetIdx := -1
	for index, account := range p.accounts {
		if account.ID == id {
			target = account
			targetIdx = index
			break
		}
	}
	if target == nil {
		p.mu.Unlock()
		return nil, errors.New("账号不存在")
	}

	switch action {
	case "standby":
		target.Status = accounts.StatusStandby
		p.mu.Unlock()
		go p.persistToDB()
		return map[string]interface{}{"id": target.ID, "status": "standby"}, nil
	case "activate", "enable":
		target.Status = accounts.StatusActive
		target.CooldownUntil = time.Time{}
		target.ModelCooldowns = nil
		target.ActivatedAt = time.Now()
		p.mu.Unlock()
		go p.persistToDB()
		return map[string]interface{}{"id": target.ID, "status": "active"}, nil
	case "disable":
		target.Status = accounts.StatusDisabled
		p.mu.Unlock()
		go p.persistToDB()
		return map[string]interface{}{"id": target.ID, "status": "disabled"}, nil
	case "delete":
		deletedID := id
		p.accounts = append(p.accounts[:targetIdx], p.accounts[targetIdx+1:]...)
		p.notifyImageQuotaLocked()
		p.mu.Unlock()
		go p.persistToDisk()
		if gdb := p.grokCredentialPatternDB; gdb != nil || db.GetDB() != nil {
			if gdb == nil {
				gdb = db.GetDB()
			}
			if gdb != nil {
				_ = gdb.Where("id = ? AND provider = ?", deletedID, "grok").Delete(&db.PoolAccountRecord{}).Error
			}
		}
		return map[string]interface{}{"id": id, "deleted": true}, nil
	default:
		p.mu.Unlock()
		return nil, fmt.Errorf("不支持的操作: %s", action)
	}
}

// BulkUpdateAccountProxy 批量分配代理并同步持久化至数据库（修复重启后丢失绑定 Bug）
func (p *GrokProvider) BulkUpdateAccountProxy(accountIDs []string, proxyURL string) (int, error) {
	cleanProxy := strings.TrimSpace(proxyURL)
	p.mu.Lock()
	idMap := make(map[string]bool, len(accountIDs))
	for _, id := range accountIDs {
		idMap[id] = true
	}

	updated := 0
	for _, a := range p.accounts {
		if len(accountIDs) == 0 || idMap[a.ID] || (a.Email != "" && idMap[a.Email]) {
			a.Proxy = cleanProxy
			updated++
		}
	}
	p.mu.Unlock()
	if updated > 0 {
		p.persistToDB()
	}
	return updated, nil
}

// BoundProxyCounts 实现 ProxyAwareProvider，返回 Grok 号池每个代理 URL 当前绑定账号数。
func (p *GrokProvider) BoundProxyCounts() map[string]int {
	counts := make(map[string]int)
	if p == nil {
		return counts
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, a := range p.accounts {
		if a != nil && strings.TrimSpace(a.Proxy) != "" {
			counts[strings.TrimSpace(a.Proxy)]++
		}
	}
	return counts
}

// BoundAccountsByProxy 实现 ProxyAwareProvider，返回绑定到指定代理 URL 的 Grok 账号摘要列表。
func (p *GrokProvider) BoundAccountsByProxy(proxyURL string) []BoundAccountBrief {
	target := strings.TrimSpace(proxyURL)
	if p == nil || target == "" {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	var out []BoundAccountBrief
	for _, a := range p.accounts {
		if a != nil && strings.TrimSpace(a.Proxy) == target {
			out = append(out, BoundAccountBrief{
				ID:       a.ID,
				Email:    a.Email,
				Provider: "grok",
				Status:   a.Status.String(),
			})
		}
	}
	return out
}

// RebindProxyURL 实现 ProxyAwareProvider，当代理 URL 原地修改时同步更新 Grok 绑定账号并持久化。
func (p *GrokProvider) RebindProxyURL(oldURL, newURL string) (int, error) {
	oldClean := strings.TrimSpace(oldURL)
	newClean := strings.TrimSpace(newURL)
	if p == nil || oldClean == "" || oldClean == newClean {
		return 0, nil
	}
	p.mu.Lock()
	migrated := 0
	for _, a := range p.accounts {
		if a != nil && strings.TrimSpace(a.Proxy) == oldClean {
			a.Proxy = newClean
			migrated++
		}
	}
	p.mu.Unlock()
	if migrated > 0 {
		p.persistToDB()
	}
	return migrated, nil
}

// ReconcileProxies 实现 ProxyAwareProvider，将失效代理上的 Grok 账号迁移至健康替代节点并持久化。
func (p *GrokProvider) ReconcileProxies(shouldRebind func(string) bool, pickHealthy func(map[string]bool) string) int {
	if p == nil || shouldRebind == nil || pickHealthy == nil {
		return 0
	}
	p.mu.Lock()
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
		migrated++
	}
	p.mu.Unlock()
	if migrated > 0 {
		p.persistToDB()
	}
	return migrated
}

// PurgeBannedAccounts 一键清理 Grok 号池中所有封禁账号及其关联持久化数据。
func (p *GrokProvider) PurgeBannedAccounts(clearRestrictions bool) (BannedDataPurgeResult, error) {
	res := BannedDataPurgeResult{Provider: "grok"}
	if p == nil {
		return res, nil
	}

	p.mu.Lock()
	kept := make([]*grokAccount, 0, len(p.accounts))
	var idents []string
	for _, a := range p.accounts {
		if a == nil {
			continue
		}
		if a.Status == accounts.StatusBanned {
			res.RemovedMemory++
			idents = append(idents, a.ID, a.Email)
			continue
		}
		kept = append(kept, a)
	}
	p.accounts = kept
	if res.RemovedMemory > 0 {
		p.notifyImageQuotaLocked()
	}
	gdb := p.grokCredentialPatternDB
	if gdb == nil {
		gdb = db.GetDB()
	}
	p.mu.Unlock()

	if res.RemovedMemory > 0 {
		p.persistToDisk()
		p.Rebalance()
	}

	dbRes, err := db.PurgeBannedPoolData(gdb, "grok", idents, clearRestrictions)
	if err != nil {
		return res, err
	}
	res.PoolRecordsDeleted = dbRes.PoolRecordsDeleted
	res.RestrictionsDeleted = dbRes.RestrictionsDeleted
	res.ProfileProxiesDeleted = dbRes.ProfileProxiesDeleted
	res.RuntimeStatesDeleted = dbRes.RuntimeStatesDeleted
	return res, nil
}

// UpdateAccountCookie 更新单个账号 Cookie
func (p *GrokProvider) UpdateAccountCookie(id, cookie string) (map[string]interface{}, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for _, a := range p.accounts {
		if a.ID == id {
			p.updateGrokCookieLocked(a, strings.TrimSpace(cookie))
			a.Status = accounts.StatusActive
			a.LastError = ""
			a.CooldownUntil = time.Time{}
			a.ModelCooldowns = nil
			a.ActivatedAt = time.Now()
			a.LastAction = "update_cookie"
			a.LastActionOK = true
			a.LastActionSummary = "已手动更新 Cookie 凭据"
			a.LastActionAt = time.Now()
			go p.persistToDisk()
			go p.persistToDB()
			return map[string]interface{}{"id": id, "updated": true, "message": "Cookie 更新成功，账号已重新激活"}, nil
		}
	}
	return nil, errors.New("账号不存在")
}

// UpdateAccountPassword 更新单个卡密账号的登录密码，不改动 Cookie 与账号状态。
func (p *GrokProvider) UpdateAccountPassword(id, password string) (map[string]interface{}, error) {
	// 密码会与邮箱、Cookie 拼成卡密行，因此沿用同一套格式校验。
	if _, err := validateSignupPassword(password); err != nil {
		return nil, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	target := p.findGrokAccountLocked(id)
	if target == nil {
		return nil, errors.New("账号不存在")
	}
	target.Password = password
	target.LastAction = "update_password"
	target.LastActionOK = true
	target.LastActionSummary = "已更新登录密码"
	target.LastActionAt = time.Now()
	go p.persistToDisk()
	go p.persistToDB()
	return map[string]interface{}{"id": id, "updated": true, "message": "登录密码已更新"}, nil
}

// UpdateAccountRemark 更新 Grok 账号备注并同步写入数据库。
func (p *GrokProvider) UpdateAccountRemark(id, remark string) (map[string]interface{}, error) {
	trimmed, err := normalizeAccountRemark(remark)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	var target *grokAccount
	for _, a := range p.accounts {
		if a.ID == id || (a.Email != "" && strings.EqualFold(a.Email, id)) {
			a.Remark = trimmed
			target = a
			break
		}
	}
	gdb := p.grokCredentialPatternDB
	if gdb == nil {
		gdb = db.GetDB()
	}
	p.mu.Unlock()

	if target == nil {
		return nil, errors.New("账号不存在")
	}

	if gdb != nil {
		res := gdb.Model(&db.PoolAccountRecord{}).
			Where("id = ? AND provider = ?", target.ID, "grok").
			Updates(map[string]any{
				"remark":     trimmed,
				"updated_at": time.Now(),
			})
		if res.Error != nil {
			return nil, fmt.Errorf("保存备注失败: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			p.persistToDB()
		}
	}

	return map[string]interface{}{
		"id":      target.ID,
		"ok":      true,
		"remark":  trimmed,
		"message": "账号备注已更新",
	}, nil
}

// ChatCompletion 对话实现（支持流式 SSE、完整文本与多账号容灾轮转）
func (p *GrokProvider) ChatCompletion(ctx context.Context, originalReq officialtypes.APIRequest) (<-chan string, func(), error) {
	result, err := p.chatCompletion(ctx, originalReq, false)
	return result.TokenChan, result.Cancel, err
}

type GrokChatResult struct {
	TokenChan  <-chan string
	Done       <-chan error
	Cancel     func()
	Model      string
	StatusCode int
	Statuses   []int
}

func (p *GrokProvider) ChatCompletionDetailed(ctx context.Context, req officialtypes.APIRequest) (GrokChatResult, error) {
	return p.chatCompletion(ctx, req, true)
}

func (p *GrokProvider) chatCompletion(ctx context.Context, originalReq officialtypes.APIRequest, strict bool) (GrokChatResult, error) {
	upstreamModel, modelMode := p.resolveUpstreamModel(ctx, originalReq.Model, false)

	result := GrokChatResult{Model: upstreamModel}
	// 拼接提示词
	var promptBuilder strings.Builder
	for _, m := range originalReq.Messages {
		text := m.Text()
		if text != "" {
			if promptBuilder.Len() > 0 {
				promptBuilder.WriteString("\n\n")
			}
			promptBuilder.WriteString(fmt.Sprintf("%s: %s", strings.ToUpper(m.Role), text))
		}
	}
	finalPrompt := promptBuilder.String()

	payload := map[string]interface{}{
		"temporary":             true,
		"modelName":             upstreamModel,
		"modelMode":             modelMode,
		"message":               finalPrompt,
		"fileAttachments":       []interface{}{},
		"imageAttachments":      []interface{}{},
		"disableSearch":         false,
		"enableImageGeneration": false,
		"returnImageBytes":      false,
		"returnBuffers":         true,
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return result, err
	}

	excluded := make(map[string]bool)
	maxAttempts := chatAttemptLimit(ctx, 10)
	p.mu.RLock()
	if totalAccs := len(p.accounts); totalAccs > 0 && totalAccs < maxAttempts {
		maxAttempts = totalAccs
	}
	p.mu.RUnlock()

	reqURL := p.baseURL + "/rest/app-chat/conversations/new"
	var lastErr error

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			if lastErr == nil {
				lastErr = ctx.Err()
			}
			break
		}

		lease, leaseErr := p.leaseAccountForModel(excluded, upstreamModel)
		if leaseErr != nil {
			if lastErr == nil {
				lastErr = leaseErr
			}
			break
		}
		excluded[lease.ID] = true

		resp, _, reqErr := p.doRequestWithProxyFallback(ctx, lease.Proxy, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, "POST", reqURL, bytes.NewReader(bodyBytes))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", grokBrowserUserAgent)
			req.Header.Set("Origin", p.baseURL)
			req.Header.Set("Referer", p.baseURL+"/")
			req.Header.Set("Cookie", lease.Cookie)
			req.Header.Set("Accept", "text/event-stream")
			return req, nil
		})
		result.StatusCode = 0
		if resp != nil {
			result.StatusCode = resp.StatusCode
			RecordChatRetryAfter(ctx, resp.Header.Get("Retry-After"))
		}
		result.Statuses = append(result.Statuses, result.StatusCode)
		if reqErr != nil {
			p.reportOutcomeForModelByID(lease.ID, upstreamModel, false, 0, reqErr.Error())
			lastErr = reqErr
			if ctx.Err() != nil {
				break
			}
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			snippet := readGrokErrorSnippet(resp.Body)
			resp.Body.Close()
			p.reportOutcomeForModelByID(lease.ID, upstreamModel, false, http.StatusTooManyRequests, snippet)
			if detail := extractGrokErrorMessage(snippet); detail != "" {
				lastErr = fmt.Errorf("grok upstream rate limited (429): %s", detail)
			} else {
				lastErr = errors.New("grok upstream rate limited (429)")
			}
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			snippet := readGrokErrorSnippet(resp.Body)
			resp.Body.Close()
			errMsg := "Invalid credentials"
			if detail := extractGrokErrorMessage(snippet); detail != "" {
				errMsg = "Invalid credentials: " + detail
			}
			p.reportOutcomeForModelByID(lease.ID, upstreamModel, false, resp.StatusCode, errMsg)
			lastErr = fmt.Errorf("grok upstream invalid credentials (%d)", resp.StatusCode)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			snippet := readGrokErrorSnippet(resp.Body)
			resp.Body.Close()
			errMsg := fmt.Sprintf("HTTP %d", resp.StatusCode)
			if detail := extractGrokErrorMessage(snippet); detail != "" {
				errMsg = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, detail)
			}
			p.reportOutcomeForModelByID(lease.ID, upstreamModel, false, resp.StatusCode, errMsg)
			lastErr = fmt.Errorf("grok upstream returned %s", errMsg)
			continue
		}

		tokenChan := make(chan string, 100)
		done := make(chan error, 1)
		streamCtx, stop := context.WithCancel(ctx)
		result.TokenChan, result.Done = tokenChan, done
		result.Cancel = func() { stop(); _ = resp.Body.Close() }
		go func() {
			defer stop()
			defer close(tokenChan)
			defer resp.Body.Close()
			err := readGrokTokens(streamCtx, resp.Body, tokenChan, strict)
			if streamCtx.Err() == nil {
				if err == nil {
					p.reportOutcomeForModelByID(lease.ID, upstreamModel, true, 200, "")
				} else {
					p.reportOutcomeForModelByID(lease.ID, upstreamModel, false, 502, "stream_error")
				}
			}
			done <- err
			close(done)
		}()
		return result, nil
	}
	if lastErr == nil {
		lastErr = ErrNoGrokAccountAvailable
	}
	return result, lastErr
}

// SSE 需要终止信号。原生 NDJSON 没有 [DONE]，只能在完整 JSON 行之后接受正常 EOF。
func readGrokTokens(ctx context.Context, body io.Reader, tokens chan<- string, strict bool) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var sse, received bool
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			if strings.TrimSpace(strings.TrimPrefix(line, "event:")) == "error" {
				return errors.New("upstream stream error")
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			sse = true
			line = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
		if line == "[DONE]" {
			if !received {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		var parsed struct {
			Token  string `json:"token"`
			Error  any    `json:"error"`
			Result struct {
				Error    any `json:"error"`
				Response struct {
					Token         string          `json:"token"`
					Error         any             `json:"error"`
					ModelResponse json.RawMessage `json:"modelResponse"`
				} `json:"response"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &parsed); err != nil {
			if strict {
				return io.ErrUnexpectedEOF
			}
			continue
		}
		if parsed.Error != nil || parsed.Result.Error != nil || parsed.Result.Response.Error != nil {
			return errors.New("upstream stream error")
		}
		delta := parsed.Token
		if delta == "" {
			delta = parsed.Result.Response.Token
		}
		if delta != "" {
			select {
			case tokens <- delta:
				received = true
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if received && len(parsed.Result.Response.ModelResponse) > 0 && string(parsed.Result.Response.ModelResponse) != "null" {
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !received || strict && sse {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// GrokImageItem 单张生成的图像元数据。
type GrokImageItem struct {
	URL           string `json:"url,omitempty"`
	B64JSON       string `json:"b64_json,omitempty"`
	RevisedPrompt string `json:"revised_prompt,omitempty"`
}

// GrokImageAttemptSpan 单次 Grok 账号生图尝试追踪跨度。
type GrokImageAttemptSpan struct {
	AccountID string `json:"account_id"`
	Email     string `json:"email"`
	Proxy     string `json:"proxy"`
	Status    int    `json:"status"`
	Error     string `json:"error,omitempty"`
}

// GrokImageResult Grok 图像生成结果及容灾追踪元数据。
type GrokImageResult struct {
	Images     []GrokImageItem        `json:"images"`
	Model      string                 `json:"model"`
	AccountID  string                 `json:"account_id"`
	Email      string                 `json:"email"`
	Proxy      string                 `json:"proxy"`
	Attempts   int                    `json:"attempts"`
	DurationMs int64                  `json:"duration_ms"`
	Trace      string                 `json:"trace"`
	Spans      []GrokImageAttemptSpan `json:"spans"`
}

var grokPlaceholderDecoys = []struct {
	Name   string
	Width  int
	Height int
	Hash   uint64
}{
	{Name: "stock_lighthouse", Width: 832, Height: 1248, Hash: 0xfff9f9f9fc7e1e4e},
	{Name: "stock_misty_lake_landscape", Width: 1248, Height: 832, Hash: 0x0f0f0d0f0f0f0f1b},
	{Name: "stock_autumn_maple_portrait", Width: 832, Height: 1248, Hash: 0x3a1c0c0e160719b2},
	{Name: "stock_autumn_maple_landscape", Width: 1248, Height: 832, Hash: 0x1e9f4e4c0c0f1713},
}

type grokDecoyImageError struct {
	Label  string
	Hash   uint64
	Width  int
	Height int
}

func (e *grokDecoyImageError) Error() string {
	return fmt.Sprintf("grok upstream returned known stock decoy placeholder (%s, %dx%d, dhash=0x%016x)", e.Label, e.Width, e.Height, e.Hash)
}

func isValidGrokGeneratedImageURL(raw, assetBaseURL string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "-part-") {
		return false
	}
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		clean := strings.TrimLeft(raw, "/")
		return strings.HasPrefix(clean, "users/") || strings.Contains(clean, "/generated/")
	}

	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	trustedHost := host == "assets.grok.com" ||
		host == "imagine-public.x.ai" ||
		host == "imgen.x.ai" ||
		host == "cdn.grok.com" ||
		strings.HasSuffix(host, ".grok.com") ||
		strings.HasSuffix(host, ".x.ai")
	if !trustedHost && assetBaseURL != "" {
		if baseU, bErr := url.Parse(assetBaseURL); bErr == nil && baseU.Hostname() != "" {
			trustedHost = strings.EqualFold(host, baseU.Hostname())
		}
	}
	if !trustedHost {
		return false
	}
	cleanPath := strings.TrimLeft(u.Path, "/")
	if cleanPath == "" {
		return false
	}
	if host == "grok.com" {
		return strings.HasPrefix(cleanPath, "users/") || strings.Contains(cleanPath, "/generated/")
	}
	if host == "imagine-public.x.ai" || host == "imgen.x.ai" || host == "cdn.grok.com" {
		return true
	}
	return strings.HasPrefix(cleanPath, "users/") || strings.Contains(cleanPath, "/generated/")
}

func isAllowedGrokCardMeta(cardType, typ string) bool {
	ct := strings.ToLower(strings.TrimSpace(cardType))
	t := strings.ToLower(strings.TrimSpace(typ))
	if ct != "" && ct != "generated_image_card" {
		return false
	}
	if t != "" && t != "render_generated_image" && t != "image" {
		return false
	}
	return true
}

func extractNestedGeneratedImageURL(v interface{}, assetBaseURL string) string {
	switch node := v.(type) {
	case map[string]interface{}:
		if rawURL, ok := node["imageUrl"].(string); ok {
			if isValidGrokGeneratedImageURL(rawURL, assetBaseURL) {
				return strings.TrimSpace(rawURL)
			}
		}
		for k, child := range node {
			lk := strings.ToLower(strings.TrimSpace(k))
			switch lk {
			case "image", "images", "search", "websearch", "websearchresults", "citation", "citations", "thumbnail", "thumbnails", "metadata":
				continue
			}
			if found := extractNestedGeneratedImageURL(child, assetBaseURL); found != "" {
				return found
			}
		}
	case []interface{}:
		for _, item := range node {
			if found := extractNestedGeneratedImageURL(item, assetBaseURL); found != "" {
				return found
			}
		}
	}
	return ""
}

func parseGrokCardAttachmentJSON(rawJSON string) string {
	u, _ := parseGrokCardAttachmentJSONWithBase(rawJSON, "")
	return u
}

func parseGrokCardAttachmentJSONWithBase(rawJSON, assetBaseURL string) (string, string) {
	rawJSON = strings.TrimSpace(rawJSON)
	if rawJSON == "" {
		return "", ""
	}
	var card struct {
		Type       string `json:"type"`
		CardType   string `json:"cardType"`
		ImageChunk *struct {
			ImageURL      string `json:"imageUrl"`
			ImageUUID     string `json:"imageUuid"`
			Moderated     bool   `json:"moderated"`
			SystemErrCode int    `json:"systemErrCode"`
			Progress      *int   `json:"progress"`
		} `json:"image_chunk"`
		ImageURL string `json:"imageUrl"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &card); err != nil {
		return "", "invalid card attachment json"
	}
	if !isAllowedGrokCardMeta(card.CardType, card.Type) {
		return "", fmt.Sprintf("disallowed card type=%q cardType=%q", card.Type, card.CardType)
	}
	if card.ImageChunk != nil {
		if card.ImageChunk.Moderated {
			return "", "image moderated by upstream"
		}
		if card.ImageChunk.SystemErrCode != 0 {
			return "", fmt.Sprintf("image generation systemErrCode=%d", card.ImageChunk.SystemErrCode)
		}
		if card.ImageChunk.Progress != nil && *card.ImageChunk.Progress < 100 {
			return "", fmt.Sprintf("incomplete card progress=%d", *card.ImageChunk.Progress)
		}
		if card.ImageChunk.ImageURL != "" {
			if isValidGrokGeneratedImageURL(card.ImageChunk.ImageURL, assetBaseURL) {
				return strings.TrimSpace(card.ImageChunk.ImageURL), ""
			}
			return "", fmt.Sprintf("invalid generated image_chunk url=%q", card.ImageChunk.ImageURL)
		}
	}
	if card.ImageURL != "" {
		if isValidGrokGeneratedImageURL(card.ImageURL, assetBaseURL) {
			return strings.TrimSpace(card.ImageURL), ""
		}
		return "", fmt.Sprintf("invalid generated card imageUrl=%q", card.ImageURL)
	}
	if strings.TrimSpace(card.Type) == "" && strings.TrimSpace(card.CardType) == "" {
		var generic interface{}
		if json.Unmarshal([]byte(rawJSON), &generic) == nil {
			if found := extractNestedGeneratedImageURL(generic, assetBaseURL); found != "" {
				return found, ""
			}
		}
	}
	return "", "no valid generated image url in card"
}

func isGrokStreamRateLimitHint(msg string) bool {
	lm := strings.ToLower(msg)
	return strings.Contains(lm, "imagine_usage_reason_") ||
		strings.Contains(lm, "rate_limit") ||
		strings.Contains(lm, "ratelimit") ||
		strings.Contains(lm, "too many requests") ||
		strings.Contains(lm, "quota") ||
		strings.Contains(lm, "limit exceeded")
}

func parseGrokImageStream(r io.Reader) (string, error) {
	u, _, err := parseGrokImageStreamWithBase(r, "")
	return u, err
}

func parseGrokImageStreamWithBase(r io.Reader, assetBaseURL string) (string, bool, error) {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 64*1024)
	scanner.Buffer(buf, 2*1024*1024)

	var foundURL string
	var lastErr string
	var rateLimited bool
	var moderated bool
	var rejectedReasons []string

	recordReject := func(reason string) {
		reason = strings.TrimSpace(reason)
		if reason == "" || len(rejectedReasons) >= 4 {
			return
		}
		for _, existing := range rejectedReasons {
			if existing == reason {
				return
			}
		}
		rejectedReasons = append(rejectedReasons, reason)
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "data: ") {
			line = strings.TrimPrefix(line, "data: ")
		}
		if line == "[DONE]" {
			continue
		}

		var chunk struct {
			Error *struct {
				Message               string          `json:"message"`
				Code                  any             `json:"code"`
				RenderToolRateLimited json.RawMessage `json:"renderToolRateLimited"`
				Details               json.RawMessage `json:"details"`
			} `json:"error"`
			Result struct {
				Response struct {
					StreamingImageGenerationResponse *struct {
						ImageURL  string `json:"imageUrl"`
						Progress  *int   `json:"progress"`
						Moderated bool   `json:"moderated"`
					} `json:"streamingImageGenerationResponse"`
					CardAttachment struct {
						Type     string `json:"type"`
						CardType string `json:"cardType"`
						JSONData string `json:"jsonData"`
					} `json:"cardAttachment"`
					ModelResponse struct {
						CardAttachmentsJson []string          `json:"cardAttachmentsJson"`
						GeneratedImageURLs  []string          `json:"generatedImageUrls"`
						StreamErrors        []json.RawMessage `json:"streamErrors"`
					} `json:"modelResponse"`
					ModelOutput struct {
						ImageURLs []string `json:"imageUrls"`
					} `json:"modelOutput"`
				} `json:"response"`
			} `json:"result"`
			ImageURL string `json:"imageUrl"`
		}

		if err := json.Unmarshal([]byte(line), &chunk); err != nil {
			continue
		}

		if chunk.Error != nil {
			rawErrBytes, _ := json.Marshal(chunk.Error)
			rawErrStr := string(rawErrBytes)
			if len(chunk.Error.RenderToolRateLimited) > 0 && string(chunk.Error.RenderToolRateLimited) != "null" {
				rateLimited = true
				lastErr = "renderToolRateLimited: " + string(chunk.Error.RenderToolRateLimited)
			} else if chunk.Error.Message != "" {
				lastErr = chunk.Error.Message
			}
			if fmt.Sprint(chunk.Error.Code) == "429" || isGrokStreamRateLimitHint(rawErrStr) {
				rateLimited = true
				if lastErr == "" {
					lastErr = rawErrStr
				}
			}
		}

		for _, se := range chunk.Result.Response.ModelResponse.StreamErrors {
			seStr := strings.TrimSpace(string(se))
			if seStr == "" || seStr == "null" {
				continue
			}
			lastErr = seStr
			if isGrokStreamRateLimitHint(seStr) {
				rateLimited = true
			}
		}

		// 1. Streaming image generation progressive/final event
		if sig := chunk.Result.Response.StreamingImageGenerationResponse; sig != nil {
			if sig.Moderated {
				moderated = true
				foundURL = ""
				recordReject("streaming image moderated by upstream")
			} else if sig.Progress != nil && *sig.Progress < 100 {
				recordReject(fmt.Sprintf("incomplete streaming progress=%d", *sig.Progress))
			} else if sig.ImageURL != "" {
				if isValidGrokGeneratedImageURL(sig.ImageURL, assetBaseURL) {
					foundURL = strings.TrimSpace(sig.ImageURL)
				} else {
					recordReject(fmt.Sprintf("invalid streaming imageUrl=%q", sig.ImageURL))
				}
			}
		}

		// 2. Check cardAttachment.jsonData
		if chunk.Result.Response.CardAttachment.JSONData != "" {
			if !isAllowedGrokCardMeta(chunk.Result.Response.CardAttachment.CardType, chunk.Result.Response.CardAttachment.Type) {
				recordReject(fmt.Sprintf("disallowed attachment type=%q cardType=%q", chunk.Result.Response.CardAttachment.Type, chunk.Result.Response.CardAttachment.CardType))
			} else {
				u, reason := parseGrokCardAttachmentJSONWithBase(chunk.Result.Response.CardAttachment.JSONData, assetBaseURL)
				if u != "" {
					foundURL = u
				} else if reason != "" {
					if strings.Contains(reason, "moderated") {
						moderated = true
					}
					recordReject(reason)
				}
			}
		}

		// 3. Check modelResponse.cardAttachmentsJson
		for _, cardStr := range chunk.Result.Response.ModelResponse.CardAttachmentsJson {
			u, reason := parseGrokCardAttachmentJSONWithBase(cardStr, assetBaseURL)
			if u != "" {
				foundURL = u
			} else if reason != "" {
				if strings.Contains(reason, "moderated") {
					moderated = true
				}
				recordReject(reason)
			}
		}

		// 4. Check modelResponse.generatedImageUrls
		for _, u := range chunk.Result.Response.ModelResponse.GeneratedImageURLs {
			if isValidGrokGeneratedImageURL(u, assetBaseURL) {
				foundURL = strings.TrimSpace(u)
				break
			}
			if strings.TrimSpace(u) != "" {
				recordReject(fmt.Sprintf("invalid generatedImageUrl=%q", u))
			}
		}

		// 5. Check modelOutput.imageUrls (must pass strict generated-asset URL validation)
		for _, u := range chunk.Result.Response.ModelOutput.ImageURLs {
			if isValidGrokGeneratedImageURL(u, assetBaseURL) {
				if foundURL == "" {
					foundURL = strings.TrimSpace(u)
				}
				break
			}
			if strings.TrimSpace(u) != "" {
				recordReject(fmt.Sprintf("rejected modelOutput non-generated imageUrl=%q", u))
			}
		}

		// 6. Check top-level imageUrl (must pass strict generated-asset URL validation)
		if chunk.ImageURL != "" {
			if isValidGrokGeneratedImageURL(chunk.ImageURL, assetBaseURL) {
				if foundURL == "" {
					foundURL = strings.TrimSpace(chunk.ImageURL)
				}
			} else {
				recordReject(fmt.Sprintf("rejected top-level non-generated imageUrl=%q", chunk.ImageURL))
			}
		}
	}

	if len(rejectedReasons) > 0 {
		log.Printf("[GrokImage] stream candidate diagnostics: %s (foundURL=%q rateLimited=%v)", strings.Join(rejectedReasons, "; "), foundURL, rateLimited)
	}

	if moderated && foundURL == "" {
		return "", rateLimited, errors.New("grok upstream moderated the generated image")
	}
	if foundURL == "" {
		if lastErr != "" {
			return "", rateLimited, fmt.Errorf("grok stream error: %s", lastErr)
		}
		if len(rejectedReasons) > 0 {
			return "", rateLimited, fmt.Errorf("grok upstream did not return valid generated image (%s)", strings.Join(rejectedReasons, "; "))
		}
		return "", rateLimited, errors.New("grok upstream did not return image url")
	}
	return foundURL, false, nil
}

func resolveGrokAssetURL(assetBaseURL, raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw
	}
	if assetBaseURL == "" {
		assetBaseURL = "https://assets.grok.com"
	}
	assetBaseURL = strings.TrimRight(assetBaseURL, "/")
	raw = strings.TrimLeft(raw, "/")
	return assetBaseURL + "/" + raw
}

func validateGrokAssetContentType(ct string) error {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if ct == "" {
		return nil
	}
	if semi := strings.Index(ct, ";"); semi != -1 {
		ct = strings.TrimSpace(ct[:semi])
	}
	if strings.HasPrefix(ct, "image/") || ct == "application/octet-stream" || ct == "binary/octet-stream" {
		return nil
	}
	return fmt.Errorf("grok asset returned unexpected content-type %q", ct)
}

func computeGrokImageDHash(img image.Image) (uint64, int, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return 0, w, h
	}
	var avg [8][9]uint64
	for y := 0; y < 8; y++ {
		y0, y1 := y*h/8, (y+1)*h/8
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < 9; x++ {
			x0, x1 := x*w/9, (x+1)*w/9
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sum, cnt uint64
			for py := y0; py < y1; py++ {
				sy := b.Min.Y + py
				if sy >= b.Max.Y {
					sy = b.Max.Y - 1
				}
				for px := x0; px < x1; px++ {
					sx := b.Min.X + px
					if sx >= b.Max.X {
						sx = b.Max.X - 1
					}
					r, g, bl, _ := img.At(sx, sy).RGBA()
					sum += uint64(299*(r>>8) + 587*(g>>8) + 114*(bl>>8))
					cnt++
				}
			}
			if cnt > 0 {
				avg[y][x] = sum / (cnt * 1000)
			}
		}
	}
	var hash uint64
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			hash <<= 1
			if avg[y][x] > avg[y][x+1] {
				hash |= 1
			}
		}
	}
	return hash, w, h
}

func hasKnownRasterMagic(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	// JPEG
	if data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return true
	}
	// PNG
	if len(data) >= 8 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G' {
		return true
	}
	// GIF
	if data[0] == 'G' && data[1] == 'I' && data[2] == 'F' && data[3] == '8' {
		return true
	}
	return false
}

func validateGrokDownloadedImage(imgBytes []byte) error {
	if len(imgBytes) == 0 {
		return errors.New("grok downloaded asset is empty")
	}
	head := strings.ToLower(strings.TrimSpace(string(imgBytes[:min(len(imgBytes), 256)])))
	if strings.HasPrefix(head, "<html") || strings.HasPrefix(head, "<!doctype") || strings.HasPrefix(head, "<?xml") || strings.HasPrefix(head, "{") || strings.HasPrefix(head, "[") {
		return errors.New("grok downloaded asset appears to be HTML/JSON rather than an image")
	}
	if !hasKnownRasterMagic(imgBytes) {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(imgBytes))
	if err != nil {
		return fmt.Errorf("grok downloaded asset failed image decode: %w", err)
	}
	hash, w, h := computeGrokImageDHash(img)
	for _, decoy := range grokPlaceholderDecoys {
		dist := bits.OnesCount64(hash ^ decoy.Hash)
		if (w == decoy.Width && h == decoy.Height && dist <= 3) || dist <= 1 {
			return &grokDecoyImageError{
				Label:  decoy.Name,
				Hash:   hash,
				Width:  w,
				Height: h,
			}
		}
	}
	return nil
}

func (p *GrokProvider) downloadGrokImageAsset(ctx context.Context, rawURL, cookie, proxyURL string) ([]byte, error) {
	p.mu.RLock()
	assetBaseURL := p.assetBaseURL
	p.mu.RUnlock()
	if !isValidGrokGeneratedImageURL(rawURL, assetBaseURL) {
		return nil, fmt.Errorf("refusing non-generated grok image url %q", rawURL)
	}
	targetURL := resolveGrokAssetURL(assetBaseURL, rawURL)
	const maxAssetBytes = 32 * 1024 * 1024

	resp, effectiveProxy, err := p.doRequestWithProxyFallback(ctx, proxyURL, func() (*http.Request, error) {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if reqErr != nil {
			return nil, reqErr
		}
		req.Header.Set("User-Agent", grokBrowserUserAgent)
		req.Header.Set("Referer", p.baseURL+"/")
		req.Header.Set("Origin", p.baseURL)
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		return req, nil
	})
	if err != nil || (resp != nil && resp.StatusCode == http.StatusForbidden) {
		if resp != nil {
			_ = resp.Body.Close()
		}
		// 备用：若标准 net/http 遭遇 403 挑战，使用 Bogdanfinn TLS 客户端穿透
		tlsClient := bogdanfinn.NewStdClient()
		if effectiveProxy != "" {
			_ = tlsClient.SetProxy(effectiveProxy)
		}
		headers := httpclient.Headers{
			"User-Agent": grokBrowserUserAgent,
			"Referer":    p.baseURL + "/",
			"Origin":     p.baseURL,
		}
		if cookie != "" {
			headers["Cookie"] = cookie
		}
		tlsResp, doErr := tlsClient.Request(httpclient.GET, targetURL, headers, nil, nil)
		if doErr == nil && tlsResp.StatusCode == http.StatusOK {
			defer tlsResp.Body.Close()
			if ctErr := validateGrokAssetContentType(tlsResp.Header.Get("Content-Type")); ctErr != nil {
				return nil, ctErr
			}
			return io.ReadAll(io.LimitReader(tlsResp.Body, maxAssetBytes))
		}
		if tlsResp != nil {
			_ = tlsResp.Body.Close()
		}
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("download grok asset returned HTTP %d", resp.StatusCode)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download grok asset returned HTTP %d", resp.StatusCode)
	}
	if ctErr := validateGrokAssetContentType(resp.Header.Get("Content-Type")); ctErr != nil {
		return nil, ctErr
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxAssetBytes))
}

// GenerateImageAsset 使用 Grok Web Aurora 逆向生图（带多账号容灾轮转与资源安全回传）。
func (p *GrokProvider) GenerateImageAsset(ctx context.Context, prompt, requestedModel, size string, count int) (GrokImageResult, error) {
	start := time.Now()
	res := GrokImageResult{
		Model: requestedModel,
		Spans: make([]GrokImageAttemptSpan, 0, 3),
	}

	upstreamModel, modelMode := p.resolveUpstreamModel(ctx, requestedModel, true)
	rateLimitScope := strings.TrimSpace(requestedModel)
	if rateLimitScope == "" {
		rateLimitScope = upstreamModel
	}
	if count <= 0 {
		count = 1
	}
	if count > 4 {
		count = 4
	}

	excluded := make(map[string]bool)
	maxAttempts := 10
	p.mu.RLock()
	if totalAccs := len(p.accounts); totalAccs > 0 && totalAccs < maxAttempts {
		maxAttempts = totalAccs
	}
	p.mu.RUnlock()
	var lastErr error
	var traceParts []string

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		lease, err := p.leaseGrokAccount(excluded, rateLimitScope, true)
		if err != nil {
			if lastErr == nil {
				lastErr = err
			}
			break
		}
		excluded[lease.ID] = true
		res.AccountID = lease.ID
		res.Email = lease.Email
		res.Proxy = lease.Proxy
		res.Attempts = attempt

		payload := map[string]interface{}{
			"temporary":             true,
			"modelName":             upstreamModel,
			"modelMode":             modelMode,
			"message":               "Generate an image: " + prompt,
			"fileAttachments":       []interface{}{},
			"imageAttachments":      []interface{}{},
			"disableSearch":         true,
			"enableImageGeneration": true,
			"returnImageBytes":      false,
			"enableImageStreaming":  true,
			"enableSideBySide":      true,
			"skipResponseCache":     true,
			"imageGenerationCount":  count,
			"toolOverrides":         map[string]interface{}{"webSearch": false, "xSearch": false},
			"sendFinalMetadata":     true,
		}

		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			lastErr = err
			span := GrokImageAttemptSpan{
				AccountID: lease.ID,
				Email:     lease.Email,
				Proxy:     lease.Proxy,
				Status:    500,
				Error:     err.Error(),
			}
			res.Spans = append(res.Spans, span)
			traceParts = append(traceParts, fmt.Sprintf("%s(500:marshal_err)", lease.ID))
			break
		}

		reqURL := p.baseURL + "/rest/app-chat/conversations/new"
		resp, effectiveProxy, err := p.doRequestWithProxyFallback(ctx, lease.Proxy, func() (*http.Request, error) {
			req, reqErr := http.NewRequestWithContext(ctx, "POST", reqURL, bytes.NewReader(bodyBytes))
			if reqErr != nil {
				return nil, reqErr
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "text/event-stream")
			req.Header.Set("User-Agent", grokBrowserUserAgent)
			req.Header.Set("Origin", p.baseURL)
			req.Header.Set("Referer", p.baseURL+"/")
			req.Header.Set("Cookie", lease.Cookie)
			return req, nil
		})
		if err != nil {
			p.reportOutcomeByID(lease.ID, false, 0, err.Error())
			lastErr = err
			span := GrokImageAttemptSpan{
				AccountID: lease.ID,
				Email:     lease.Email,
				Proxy:     lease.Proxy,
				Status:    0,
				Error:     err.Error(),
			}
			res.Spans = append(res.Spans, span)
			traceParts = append(traceParts, fmt.Sprintf("%s(err:%s)", lease.ID, sanitizeTraceErr(err.Error())))
			continue
		}

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			detail := readGrokErrorSnippet(resp.Body)
			resp.Body.Close()
			if isGrokImagePlanLimit(detail) {
				p.recordImageQuotaLimit(lease, detail)
				lastErr = ErrNoGrokImageQuotaAvailable
			} else {
				p.reportOutcomeByID(lease.ID, false, resp.StatusCode, "Invalid credentials")
				lastErr = fmt.Errorf("grok account %s invalid credentials (%d)", lease.ID, resp.StatusCode)
			}
			span := GrokImageAttemptSpan{
				AccountID: lease.ID,
				Email:     lease.Email,
				Proxy:     lease.Proxy,
				Status:    resp.StatusCode,
				Error:     "Invalid credentials",
			}
			res.Spans = append(res.Spans, span)
			traceParts = append(traceParts, fmt.Sprintf("%s(%d:auth_fail)", lease.ID, resp.StatusCode))
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			snippet := readGrokErrorSnippet(resp.Body)
			resp.Body.Close()
			p.recordImageQuotaLimit(lease, snippet)
			if isGrokImagePlanLimit(snippet) {
				p.reportOutcomeByID(lease.ID, false, http.StatusOK, "当前方案不含生图额度")
			} else {
				p.reportOutcomeForModelByID(lease.ID, rateLimitScope, false, resp.StatusCode, snippet)
			}
			detail := extractGrokErrorMessage(snippet)
			if detail == "" {
				detail = "Rate limited"
			}
			lastErr = fmt.Errorf("grok account %s rate limited (429): %s", lease.ID, detail)
			if isGrokImagePlanLimit(snippet) {
				lastErr = ErrNoGrokImageQuotaAvailable
			}
			span := GrokImageAttemptSpan{
				AccountID: lease.ID,
				Email:     lease.Email,
				Proxy:     lease.Proxy,
				Status:    resp.StatusCode,
				Error:     detail,
			}
			res.Spans = append(res.Spans, span)
			traceParts = append(traceParts, fmt.Sprintf("%s(429:rate_limit)", lease.ID))
			continue
		}

		if resp.StatusCode != http.StatusOK {
			bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			resp.Body.Close()
			errMsg := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodySnippet)))
			if isGrokImagePlanLimit(errMsg) {
				p.recordImageQuotaLimit(lease, errMsg)
			}
			p.reportOutcomeByID(lease.ID, false, resp.StatusCode, errMsg)
			lastErr = fmt.Errorf("grok upstream returned %s", errMsg)
			if isGrokImagePlanLimit(errMsg) {
				lastErr = ErrNoGrokImageQuotaAvailable
			}
			span := GrokImageAttemptSpan{
				AccountID: lease.ID,
				Email:     lease.Email,
				Proxy:     lease.Proxy,
				Status:    resp.StatusCode,
				Error:     errMsg,
			}
			res.Spans = append(res.Spans, span)
			traceParts = append(traceParts, fmt.Sprintf("%s(%d:status_err)", lease.ID, resp.StatusCode))
			continue
		}

		// 解析图像流响应（仅接受有效生成图 card / 最终图，排除搜索卡与限流错误）
		p.mu.RLock()
		assetBaseURL := p.assetBaseURL
		p.mu.RUnlock()
		rawImageURL, streamRateLimited, parseErr := parseGrokImageStreamWithBase(resp.Body, assetBaseURL)
		resp.Body.Close()
		if parseErr != nil {
			log.Printf("[GrokImage] attempt=%d account=%s model=%s->%s parse failed (rateLimited=%v): %v", attempt, lease.ID, requestedModel, upstreamModel, streamRateLimited, parseErr)
			lastErr = parseErr
			if isGrokImagePlanLimit(parseErr.Error()) {
				p.recordImageQuotaLimit(lease, parseErr.Error())
				p.reportOutcomeByID(lease.ID, false, http.StatusOK, "当前方案不含生图额度")
				traceParts = append(traceParts, fmt.Sprintf("%s(429:image_plan_limit)", lease.ID))
				lastErr = ErrNoGrokImageQuotaAvailable
			} else if streamRateLimited {
				p.recordImageQuotaLimit(lease, parseErr.Error())
				p.reportOutcomeForModelByID(lease.ID, rateLimitScope, false, http.StatusTooManyRequests, parseErr.Error())
				traceParts = append(traceParts, fmt.Sprintf("%s(429:stream_rate_limit)", lease.ID))
			} else {
				p.reportOutcomeByID(lease.ID, false, 200, parseErr.Error())
				traceParts = append(traceParts, fmt.Sprintf("%s(200:parse_err)", lease.ID))
			}
			span := GrokImageAttemptSpan{
				AccountID: lease.ID,
				Email:     lease.Email,
				Proxy:     lease.Proxy,
				Status:    200,
				Error:     parseErr.Error(),
			}
			res.Spans = append(res.Spans, span)
			continue
		}

		// 使用当前已登录账号的鉴权 Cookie 与实际生效出口下载图像字节
		imgBytes, dlErr := p.downloadGrokImageAsset(ctx, rawImageURL, lease.Cookie, effectiveProxy)
		if dlErr != nil {
			log.Printf("[GrokImage] attempt=%d account=%s asset download failed url=%q: %v", attempt, lease.ID, rawImageURL, dlErr)
			p.reportOutcomeByID(lease.ID, false, 200, dlErr.Error())
			lastErr = dlErr
			span := GrokImageAttemptSpan{
				AccountID: lease.ID,
				Email:     lease.Email,
				Proxy:     lease.Proxy,
				Status:    200,
				Error:     dlErr.Error(),
			}
			res.Spans = append(res.Spans, span)
			traceParts = append(traceParts, fmt.Sprintf("%s(200:dl_err)", lease.ID))
			continue
		}

		if valErr := validateGrokDownloadedImage(imgBytes); valErr != nil {
			log.Printf("[GrokImage] attempt=%d account=%s asset validation failed url=%q bytes=%d: %v", attempt, lease.ID, rawImageURL, len(imgBytes), valErr)
			var decoyErr *grokDecoyImageError
			if errors.As(valErr, &decoyErr) {
				p.recordImageQuotaLimit(lease, "上游返回占位图，生图暂时冷却")
				p.reportOutcomeForModelByID(lease.ID, rateLimitScope, false, http.StatusTooManyRequests, valErr.Error())
				traceParts = append(traceParts, fmt.Sprintf("%s(200:decoy_err)", lease.ID))
			} else {
				p.reportOutcomeByID(lease.ID, false, 200, valErr.Error())
				traceParts = append(traceParts, fmt.Sprintf("%s(200:invalid_asset)", lease.ID))
			}
			lastErr = valErr
			span := GrokImageAttemptSpan{
				AccountID: lease.ID,
				Email:     lease.Email,
				Proxy:     lease.Proxy,
				Status:    200,
				Error:     valErr.Error(),
			}
			res.Spans = append(res.Spans, span)
			continue
		}

		// 成功返回
		p.reportOutcomeByID(lease.ID, true, 200, "")
		span := GrokImageAttemptSpan{
			AccountID: lease.ID,
			Email:     lease.Email,
			Proxy:     lease.Proxy,
			Status:    200,
		}
		res.Spans = append(res.Spans, span)
		traceParts = append(traceParts, fmt.Sprintf("%s(200:ok)", lease.ID))

		b64 := base64.StdEncoding.EncodeToString(imgBytes)
		fullAssetURL := resolveGrokAssetURL(assetBaseURL, rawImageURL)
		res.Images = []GrokImageItem{
			{
				URL:           fullAssetURL,
				B64JSON:       b64,
				RevisedPrompt: prompt,
			},
		}
		res.DurationMs = time.Since(start).Milliseconds()
		res.Trace = strings.Join(traceParts, " -> ")
		return res, nil
	}

	res.DurationMs = time.Since(start).Milliseconds()
	res.Trace = strings.Join(traceParts, " -> ")
	if lastErr == nil {
		lastErr = ErrNoGrokAccountAvailable
	}
	return res, lastErr
}

// GenerateImage 使用 Grok Aurora 逆向生图（兼容旧接口签名）
func (p *GrokProvider) GenerateImage(ctx context.Context, prompt, model, size string) (string, error) {
	res, err := p.GenerateImageAsset(ctx, prompt, model, size, 1)
	if err != nil {
		return "", err
	}
	if len(res.Images) == 0 {
		return "", errors.New("grok image generation returned no images")
	}
	if res.Images[0].URL != "" {
		return res.Images[0].URL, nil
	}
	if res.Images[0].B64JSON != "" {
		return "data:image/jpeg;base64," + res.Images[0].B64JSON, nil
	}
	return "", errors.New("empty grok image result")
}
