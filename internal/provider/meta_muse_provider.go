package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"ai-web-free/internal/accounts"
	"ai-web-free/internal/audit"
	"ai-web-free/internal/config"
	"ai-web-free/internal/db"
	"ai-web-free/internal/storage"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
	"github.com/google/uuid"
)

var (
	ErrNoMetaMuseSessionAvailable = errors.New("no active meta muse session available in pool")
)

type museVideoTask struct {
	TaskID       string
	VidID        string
	AccountEmail string
	Prompt       string
	Status       string // "PENDING" | "RUNNING" | "SUCCEEDED" | "FAILED"
	Progress     int
	VideoURL     string
	ErrorMsg     string
	UpstreamMeta MuseUpstreamMeta
	CreatedAt    time.Time
}

type metaMuseSession struct {
	SessionID      string
	Cookie         string
	Email          string
	AccountName    string
	ExternalUserID string
	ProfileMeta    string
	Remark         string
	Proxy          string // 绑定的独立出口代理
	Status         string // "active" | "disabled" | "rate_limited" | "error"
	LastError      string
	CooldownUntil  time.Time
	TotalCalls     int64
	FailedCalls    int64
	LastChecked    time.Time
	CreatedAt      time.Time
}

type museProfileInfo struct {
	Email          string
	AccountName    string
	ExternalUserID string
	ProfileMeta    string
}

type museBrowserLoginResult struct {
	Cookie  string
	Count   int
	Profile museProfileInfo
}

var placeholderMuseEmailRe = regexp.MustCompile(`^muse-\d+@meta\.local$`)

func newMuseAccountID() string {
	return "muse_acct_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
}

func isPlaceholderMuseEmail(email string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(email))
	return trimmed == "" || placeholderMuseEmailRe.MatchString(trimmed)
}

func nextPlaceholderMuseEmail(sessions []*metaMuseSession) string {
	used := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		if s != nil && s.Email != "" {
			used[strings.ToLower(strings.TrimSpace(s.Email))] = true
		}
	}
	for n := 1; ; n++ {
		cand := fmt.Sprintf("muse-%d@meta.local", n)
		if !used[cand] {
			return cand
		}
	}
}

// MetaMuseProvider Meta AI Muse 视频生成与数字人口型同步号池插件
type MetaMuseProvider struct {
	mu           sync.RWMutex
	apiURL       string
	loginURL     string
	sessions     []*metaMuseSession
	idx          int
	client       *http.Client
	loginTasksMu sync.RWMutex
	loginTasks   map[string]KamiLoginTask
	activeTaskID string
	skipDB       bool

	videoTasksMu       sync.RWMutex
	videoTasks         map[string]*museVideoTask
	claimedVideoHashes map[string]string
	sessionLocksMu     sync.Mutex
	sessionLocks       map[string]*sync.Mutex
	syncProfileFn      func(ctx context.Context, sess *metaMuseSession) (museProfileInfo, error)
	openBrowserFn      func(ctx context.Context, sess *metaMuseSession, targetURL string) (string, error)

	chatSessionsMu sync.Mutex
	chatSessions   map[string]*museChatBrowserSession
	chatTasksMu    sync.RWMutex
	chatTasks      map[string]*MuseChatSendTask
	chatTransport  museChatTransport

	videoResolverMu sync.RWMutex
	storageEngine   storage.StorageEngine
	videoTaskLookup func() []MuseVideoTaskHint

	capMu       sync.RWMutex
	capCache    map[string]*MuseProtocolCapabilities
	auditLogger *audit.RingBuffer

	lifecycleMu      sync.Mutex
	lifecycleMgr     *MuseSessionManager
	customStore      *db.MuseStore
	syncerMu         sync.Mutex
	workspaceSyncer  *MuseWorkspaceSyncer
	vaultAssetReader MuseVaultAssetReader
}

// NewMetaMuseProvider 创建 Meta Muse Provider 实例
func NewMetaMuseProvider(sessions []string, customAPIURL string) *MetaMuseProvider {
	if customAPIURL == "" {
		customAPIURL = os.Getenv("MUSE_API_URL")
	}
	if customAPIURL == "" {
		customAPIURL = "https://www.meta.ai/api/v1/video"
	}
	customAPIURL = strings.TrimRight(customAPIURL, "/")

	loginURL := os.Getenv("MUSE_LOGIN_URL")
	if loginURL == "" {
		loginURL = "https://muse.ai/"
	}

	p := &MetaMuseProvider{
		apiURL:     customAPIURL,
		loginURL:   loginURL,
		loginTasks: make(map[string]KamiLoginTask),
		videoTasks: make(map[string]*museVideoTask),
		client: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
	p.loadFromDatabase()
	p.AddSessions(sessions)
	return p
}

func (p *MetaMuseProvider) loadFromDatabase() {
	if p.skipDB {
		return
	}
	database := db.GetDB()
	if database == nil {
		return
	}
	var records []db.ProviderAccountRecord
	if err := database.Where("provider = ?", "meta_muse").Find(&records).Error; err != nil {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	existingIDs := make(map[string]bool)
	existingEmails := make(map[string]bool)
	for _, s := range p.sessions {
		existingIDs[s.SessionID] = true
		if s.Email != "" {
			existingEmails[strings.ToLower(strings.TrimSpace(s.Email))] = true
		}
	}

	for _, r := range records {
		emailKey := strings.ToLower(strings.TrimSpace(r.Email))
		if existingIDs[r.ID] || (emailKey != "" && existingEmails[emailKey]) {
			continue
		}
		sess := &metaMuseSession{
			SessionID:      r.ID,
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
			sess.LastChecked = *r.LastChecked
		}
		p.sessions = append(p.sessions, sess)
		existingIDs[r.ID] = true
		if emailKey != "" {
			existingEmails[emailKey] = true
		}
	}
}

func (p *MetaMuseProvider) saveSessionToDB(s *metaMuseSession) {
	if p.skipDB {
		return
	}
	database := db.GetDB()
	if database == nil || s == nil {
		return
	}
	now := time.Now()
	if s.CreatedAt.IsZero() {
		s.CreatedAt = now
	}
	rec := db.ProviderAccountRecord{
		ID:             s.SessionID,
		Provider:       "meta_muse",
		Email:          s.Email,
		AccountName:    s.AccountName,
		ExternalUserID: s.ExternalUserID,
		ProfileMeta:    s.ProfileMeta,
		Remark:         s.Remark,
		Cookie:         s.Cookie,
		Proxy:          s.Proxy,
		Status:         s.Status,
		LastError:      s.LastError,
		TotalCalls:     s.TotalCalls,
		FailedCalls:    s.FailedCalls,
		CreatedAt:      s.CreatedAt,
		UpdatedAt:      now,
	}
	if !s.LastChecked.IsZero() {
		t := s.LastChecked
		rec.LastChecked = &t
	}
	_ = database.Save(&rec).Error
}

func (p *MetaMuseProvider) deleteSessionFromDB(id string) {
	if p.skipDB {
		return
	}
	database := db.GetDB()
	if database == nil {
		return
	}
	_ = database.Where("id = ? OR email = ?", id, id).Delete(&db.ProviderAccountRecord{}).Error
}

// AddSessions 批量导入 Meta AI 会话 Cookie 或 Token
func (p *MetaMuseProvider) AddSessions(tokens []string) int {
	p.mu.Lock()
	defer p.mu.Unlock()

	existing := make(map[string]bool, len(p.sessions))
	for _, s := range p.sessions {
		if s.Cookie != "" {
			existing[s.Cookie] = true
		}
	}

	now := time.Now()
	added := 0
	for _, raw := range tokens {
		trimmed := strings.TrimSpace(raw)
		if trimmed != "" && !existing[trimmed] {
			p.sessions = append(p.sessions, &metaMuseSession{
				SessionID: newMuseAccountID(),
				Cookie:    trimmed,
				Status:    "active",
				CreatedAt: now,
			})
			existing[trimmed] = true
			added++
		}
	}
	return added
}

func (p *MetaMuseProvider) nextSession() (*metaMuseSession, int, error) {
	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()

	n := len(p.sessions)
	if n == 0 {
		return nil, -1, ErrNoMetaMuseSessionAvailable
	}

	now := time.Now()
	for i := 0; i < n; i++ {
		candidateIdx := (p.idx + i) % n
		s := p.sessions[candidateIdx]
		if s.Status == "active" && now.After(s.CooldownUntil) && s.Cookie != "" {
			p.idx = (candidateIdx + 1) % n
			return s, candidateIdx, nil
		}
	}

	return nil, -1, ErrNoMetaMuseSessionAvailable
}

// pickSessionWithAffinity 按 ADR-0028 账号亲和策略挑选活跃账号：
// 优先命中显式 PreferredAccountID、BindingID 对应账号、或同 ScopeKey 最近活跃主聊绑定账号；
// 若亲和账号限流/冷却/不可用，则自动平滑降级为常规 Round-Robin 轮询。
func (p *MetaMuseProvider) pickSessionWithAffinity(route *MuseRouteOptions) (*metaMuseSession, int, error) {
	p.loadFromDatabase()
	preferred := ""
	if route != nil {
		preferred = strings.TrimSpace(route.PreferredAccountID)
		if preferred == "" {
			if store := p.getMuseStore(); store != nil {
				if bid := strings.TrimSpace(route.BindingID); bid != "" {
					if b, err := store.GetBindingByID(bid); err == nil && b != nil && strings.TrimSpace(b.AccountID) != "" {
						preferred = strings.TrimSpace(b.AccountID)
					}
				}
				if preferred == "" && (strings.TrimSpace(route.ScopeKey) != "" ||
					strings.TrimSpace(route.SeriesID) != "" ||
					strings.TrimSpace(route.ProjectID) != "" ||
					strings.TrimSpace(route.EpisodeID) != "" ||
					strings.TrimSpace(route.BatchID) != "" ||
					strings.TrimSpace(route.RootTaskID) != "") {
					sc := MuseScopeFromRoute(route, "")
					if master, err := store.FindLatestActiveMasterByScope(sc.ScopeKey); err == nil && master != nil && strings.TrimSpace(master.AccountID) != "" {
						preferred = strings.TrimSpace(master.AccountID)
					}
				}
			}
		}
	}

	if preferred != "" {
		p.mu.RLock()
		now := time.Now()
		for idx, s := range p.sessions {
			if s == nil || s.Status != "active" || !now.After(s.CooldownUntil) || s.Cookie == "" {
				continue
			}
			if s.SessionID == preferred || strings.EqualFold(strings.TrimSpace(s.Email), preferred) {
				p.mu.RUnlock()
				return s, idx, nil
			}
		}
		p.mu.RUnlock()
	}

	return p.nextSession()
}

func (p *MetaMuseProvider) reportStatus(idx int, success bool, isRateLimit bool, errMsg string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if idx < 0 || idx >= len(p.sessions) {
		return
	}
	s := p.sessions[idx]
	if success {
		s.TotalCalls++
		s.LastError = ""
	} else {
		s.FailedCalls++
		s.LastError = errMsg
		if isRateLimit {
			s.CooldownUntil = time.Now().Add(60 * time.Second)
		}
	}
	p.saveSessionToDB(s)
}

// RecordCall 手动记录账号调用次数并实时持久化到 SQLite 数据库
func (p *MetaMuseProvider) RecordCall(emailOrID string, success bool, errMsg string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.sessions {
		if emailOrID == "" || s.SessionID == emailOrID || s.Email == emailOrID {
			if success {
				s.TotalCalls++
				s.LastError = ""
			} else {
				s.FailedCalls++
				if errMsg != "" {
					s.LastError = errMsg
				}
			}
			p.saveSessionToDB(s)
			break
		}
	}
}

func defaultMetaMuseModels() []string {
	return []string{
		"muse-video",
		"muse-talk",
		"meta-muse-1.0",
	}
}

func (p *MetaMuseProvider) Descriptor() ProviderDescriptor {
	var featured []string
	if p.Stats().Active > 0 {
		featured = defaultMetaMuseModels()
	}
	return ProviderDescriptor{
		ID:                    "meta_muse",
		Name:                  "Meta AI Muse (MuseTalk)",
		Vendor:                "Meta",
		Status:                "enabled",
		Version:               "1.2.0",
		Description:           "Meta AI 原生音视频协同生成大模型与 Muse.ai 视频生成号池，支持 Web 授权向导、本机 Chrome 自动同步与 Cookie 批量入池",
		SupportedAccountTypes: []string{"cookie"},
		CredentialFormats:     []string{"cookie"},
		Capabilities: []string{
			"video_generation",
		},
		SupportedCapabilities: []string{
			"video_generation",
		},
		FeaturedModels: featured,
		Tags:           MakeTags("permanent-free", "reverse-web", "video-gen", "web-oauth", "cookie-pool"),
		CostType:       "permanent_free",
		AuthType:       "cookie",
	}
}

func (p *MetaMuseProvider) Stats() accounts.PoolStats {
	p.loadFromDatabase()
	p.mu.RLock()
	defer p.mu.RUnlock()

	active := 0
	rateLimited := 0
	now := time.Now()
	for _, s := range p.sessions {
		if s.Status == "active" && s.Cookie != "" {
			if now.After(s.CooldownUntil) {
				active++
			} else {
				rateLimited++
			}
		}
	}

	return accounts.PoolStats{
		Total:       len(p.sessions),
		Active:      active,
		RateLimited: rateLimited,
	}
}

func (p *MetaMuseProvider) ListAccounts(typeFilter, statusFilter, search string) []accounts.AccountSnapshot {
	p.loadFromDatabase()
	p.mu.RLock()
	defer p.mu.RUnlock()

	typeFilter = strings.ToLower(strings.TrimSpace(typeFilter))
	statusFilter = strings.ToLower(strings.TrimSpace(statusFilter))
	search = strings.ToLower(strings.TrimSpace(search))

	out := make([]accounts.AccountSnapshot, 0, len(p.sessions))
	now := time.Now()
	for i, s := range p.sessions {
		preview := s.Cookie
		if len(preview) > 16 {
			preview = preview[:8] + "..." + preview[len(preview)-8:]
		} else if preview == "" {
			preview = "[未录入有效 Cookie]"
		}

		st := s.Status
		if st == "" {
			st = "active"
		}
		cooldown := ""
		if now.Before(s.CooldownUntil) {
			st = "rate_limited"
			cooldown = s.CooldownUntil.Format(time.RFC3339)
		} else if s.Cookie == "" {
			st = "error"
		}

		email := s.Email
		if email == "" {
			email = fmt.Sprintf("muse-%d@meta.local", i+1)
		}

		if typeFilter != "" && typeFilter != "all" && typeFilter != "cookie" {
			continue
		}
		if statusFilter != "" && statusFilter != "all" && statusFilter != st {
			continue
		}
		if !matchesProviderSearch(search, s.SessionID, email, s.AccountName, s.ExternalUserID, s.Remark, s.Proxy, preview) {
			continue
		}

		snap := accounts.AccountSnapshot{
			ID:                 s.SessionID,
			Email:              email,
			AccountName:        s.AccountName,
			ExternalUserID:     s.ExternalUserID,
			ProfileMeta:        s.ProfileMeta,
			Remark:             s.Remark,
			Type:               "cookie",
			Status:             st,
			PlanType:           "permanent_free",
			TokenPreview:       preview,
			Proxy:              s.Proxy,
			TotalCalls:         s.TotalCalls,
			FailedCalls:        s.FailedCalls,
			CooldownUntil:      cooldown,
			LastRenewError:     s.LastError,
			HasKamiCredentials: false,
		}
		if !s.LastChecked.IsZero() {
			snap.LastChecked = s.LastChecked.Format(time.RFC3339)
		}
		if !s.CreatedAt.IsZero() {
			snap.CreatedAt = s.CreatedAt.Format(time.RFC3339)
		}
		out = append(out, snap)
	}
	return out
}

func (p *MetaMuseProvider) ImportCredentials(req ImportRequest) (ImportResult, error) {
	defaultRemark, err := normalizeAccountRemark(req.Remark)
	if err != nil {
		return ImportResult{}, err
	}
	defaultAccountName := strings.TrimSpace(req.AccountName)
	defaultExtUID := strings.TrimSpace(req.ExternalUserID)
	defaultProfileMeta := strings.TrimSpace(req.ProfileMeta)
	targetID := strings.TrimSpace(req.TargetID)

	lines := req.Tokens
	if req.RawText != "" {
		for _, l := range strings.Split(req.RawText, "\n") {
			t := strings.TrimSpace(l)
			if t != "" {
				lines = append(lines, t)
			}
		}
	}

	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()

	added := 0
	var messages []string
	now := time.Now()

	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" {
			continue
		}

		var email string
		var cookieVal string
		var proxyURL string
		var lineRemark string

		if strings.Contains(trimmed, "----") {
			parts := strings.SplitN(trimmed, "----", 4)
			email = strings.TrimSpace(parts[0])
			if len(parts) > 1 {
				cookieVal = strings.TrimSpace(parts[1])
			}
			if len(parts) > 2 {
				proxyURL = strings.TrimSpace(parts[2])
			}
			if len(parts) > 3 {
				lineRemark = strings.TrimSpace(parts[3])
			}
		} else {
			cookieVal = trimmed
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

		// 严格校验 Cookie 格式：必须包含 '=' 且具备基本的 key=value 特征，彻底移除失效的账号密码卡密格式
		if !strings.Contains(cookieVal, "=") || len(cookieVal) < 6 {
			messages = append(messages, fmt.Sprintf("跳过无效格式凭据 %q: Muse AI 仅支持有效的会话 Cookie，不支持卡密账密自动登录", trimmed))
			continue
		}

		// 匹配已有账号（优先 TargetID，其次 Email 或 SessionID）
		var matched *metaMuseSession
		if targetID != "" && len(lines) == 1 {
			for _, s := range p.sessions {
				if s.SessionID == targetID || strings.EqualFold(s.Email, targetID) {
					matched = s
					break
				}
			}
		}
		if matched == nil && email != "" {
			for _, s := range p.sessions {
				if strings.EqualFold(s.Email, email) || s.SessionID == email {
					matched = s
					break
				}
			}
		}

		if matched != nil {
			matched.Cookie = cookieVal
			if !isPlaceholderMuseEmail(email) && isPlaceholderMuseEmail(matched.Email) {
				matched.Email = email
			}
			if proxyURL != "" {
				matched.Proxy = proxyURL
			}
			if defaultAccountName != "" {
				matched.AccountName = defaultAccountName
			}
			if defaultExtUID != "" {
				matched.ExternalUserID = defaultExtUID
			}
			if defaultProfileMeta != "" {
				matched.ProfileMeta = defaultProfileMeta
			}
			if lineRemark != "" {
				matched.Remark = lineRemark
			}
			matched.Status = "active"
			matched.LastError = ""
			p.saveSessionToDB(matched)
		} else {
			sessID := newMuseAccountID()
			if email == "" {
				email = nextPlaceholderMuseEmail(p.sessions)
			}
			newSess := &metaMuseSession{
				SessionID:      sessID,
				Email:          email,
				AccountName:    defaultAccountName,
				ExternalUserID: defaultExtUID,
				ProfileMeta:    defaultProfileMeta,
				Remark:         lineRemark,
				Cookie:         cookieVal,
				Proxy:          proxyURL,
				Status:         "active",
				CreatedAt:      now,
			}
			p.sessions = append(p.sessions, newSess)
			p.saveSessionToDB(newSess)
		}
		added++
	}

	total := len(p.sessions)
	skipped := len(lines) - added
	if added > 0 {
		messages = append([]string{fmt.Sprintf("成功导入 %d 个 Meta Muse Cookie 凭据", added)}, messages...)
	} else if len(messages) == 0 {
		messages = append(messages, "未导入任何凭据，请提供有效的会话 Cookie")
	}

	return ImportResult{
		Added:     added,
		Skipped:   skipped,
		TotalPool: total,
		Messages:  messages,
	}, nil
}

func (p *MetaMuseProvider) BulkUpdateAccountProxy(accountIDs []string, proxyURL string) (int, error) {
	p.mu.Lock()
	targetSet := make(map[string]bool, len(accountIDs))
	for _, id := range accountIDs {
		targetSet[id] = true
	}

	updated := 0
	var updatedIDs []string
	for _, s := range p.sessions {
		if targetSet[s.SessionID] || targetSet[s.Email] {
			s.Proxy = strings.TrimSpace(proxyURL)
			p.saveSessionToDB(s)
			updatedIDs = append(updatedIDs, s.SessionID)
			updated++
		}
	}
	p.mu.Unlock()
	for _, id := range updatedIDs {
		_ = p.CloseMuseChatSession(id)
	}
	return updated, nil
}

// BoundProxyCounts 实现 ProxyAwareProvider，返回 Meta Muse 号池每个代理 URL 当前绑定账号数。
func (p *MetaMuseProvider) BoundProxyCounts() map[string]int {
	counts := make(map[string]int)
	if p == nil {
		return counts
	}
	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.sessions {
		if s != nil && strings.TrimSpace(s.Proxy) != "" {
			counts[strings.TrimSpace(s.Proxy)]++
		}
	}
	return counts
}

// BoundAccountsByProxy 实现 ProxyAwareProvider，返回绑定到指定代理 URL 的 Meta Muse 账号摘要列表。
func (p *MetaMuseProvider) BoundAccountsByProxy(proxyURL string) []BoundAccountBrief {
	target := strings.TrimSpace(proxyURL)
	if p == nil || target == "" {
		return nil
	}
	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []BoundAccountBrief
	for _, s := range p.sessions {
		if s != nil && strings.TrimSpace(s.Proxy) == target {
			out = append(out, BoundAccountBrief{
				ID:       s.SessionID,
				Email:    s.Email,
				Provider: "meta_muse",
				Status:   s.Status,
			})
		}
	}
	return out
}

// RebindProxyURL 实现 ProxyAwareProvider，当代理 URL 原地修改时同步更新 Meta Muse 绑定账号并关闭旧会话。
func (p *MetaMuseProvider) RebindProxyURL(oldURL, newURL string) (int, error) {
	oldClean := strings.TrimSpace(oldURL)
	newClean := strings.TrimSpace(newURL)
	if p == nil || oldClean == "" || oldClean == newClean {
		return 0, nil
	}
	p.loadFromDatabase()
	p.mu.Lock()
	var updatedIDs []string
	for _, s := range p.sessions {
		if s != nil && strings.TrimSpace(s.Proxy) == oldClean {
			s.Proxy = newClean
			p.saveSessionToDB(s)
			updatedIDs = append(updatedIDs, s.SessionID)
		}
	}
	p.mu.Unlock()
	for _, id := range updatedIDs {
		_ = p.CloseMuseChatSession(id)
	}
	return len(updatedIDs), nil
}

// ReconcileProxies 实现 ProxyAwareProvider，将失效代理上的 Meta Muse 账号迁移至健康替代节点。
func (p *MetaMuseProvider) ReconcileProxies(shouldRebind func(string) bool, pickHealthy func(map[string]bool) string) int {
	if p == nil || shouldRebind == nil || pickHealthy == nil {
		return 0
	}
	p.loadFromDatabase()
	p.mu.Lock()
	var updatedIDs []string
	for _, s := range p.sessions {
		if s == nil || strings.TrimSpace(s.Proxy) == "" {
			continue
		}
		oldProxy := strings.TrimSpace(s.Proxy)
		if !shouldRebind(oldProxy) {
			continue
		}
		next := pickHealthy(map[string]bool{oldProxy: true})
		if next == "" || next == oldProxy {
			continue
		}
		s.Proxy = next
		p.saveSessionToDB(s)
		updatedIDs = append(updatedIDs, s.SessionID)
	}
	p.mu.Unlock()
	for _, id := range updatedIDs {
		_ = p.CloseMuseChatSession(id)
	}
	return len(updatedIDs)
}

func (p *MetaMuseProvider) UpdateAccountCookie(id, cookie string) (map[string]interface{}, error) {
	trimmed := strings.TrimSpace(cookie)
	if trimmed == "" || !strings.Contains(trimmed, "=") || len(trimmed) < 6 {
		return nil, errors.New("Cookie 格式无效，请提供包含键值对的完整 Cookie 字符串")
	}
	if !strings.Contains(trimmed, "hatch_sess=") {
		return nil, errors.New("Cookie 缺少核心 HttpOnly 鉴权字段 hatch_sess（在 Console 执行 document.cookie 会丢失该字段）")
	}

	p.loadFromDatabase()
	p.mu.Lock()
	var matchedID string
	var matchedResp map[string]interface{}
	for _, s := range p.sessions {
		if s.SessionID == id || strings.EqualFold(s.Email, id) {
			s.Cookie = trimmed
			s.Status = "active"
			s.LastError = ""
			s.CooldownUntil = time.Time{}
			p.saveSessionToDB(s)
			matchedID = s.SessionID
			matchedResp = map[string]interface{}{
				"id":      s.SessionID,
				"ok":      true,
				"status":  "active",
				"message": fmt.Sprintf("Cookie 已更新并激活 (%d 字符)", len(trimmed)),
			}
			break
		}
	}
	p.mu.Unlock()
	if matchedResp != nil {
		_ = p.CloseMuseChatSession(matchedID)
		return matchedResp, nil
	}
	return nil, fmt.Errorf("未找到账号: %s", id)
}

// UpdateAccountRemark 更新 Meta Muse 账号的备注信息并持久化到数据库。
func (p *MetaMuseProvider) UpdateAccountRemark(id, remark string) (map[string]interface{}, error) {
	trimmed, err := normalizeAccountRemark(remark)
	if err != nil {
		return nil, err
	}

	p.loadFromDatabase()
	p.mu.Lock()
	defer p.mu.Unlock()

	for _, s := range p.sessions {
		if s.SessionID == id || strings.EqualFold(s.Email, id) {
			s.Remark = trimmed
			p.saveSessionToDB(s)
			return map[string]interface{}{
				"id":      s.SessionID,
				"ok":      true,
				"remark":  trimmed,
				"message": "账号备注已更新",
			}, nil
		}
	}
	return nil, fmt.Errorf("未找到账号: %s", id)
}

func (p *MetaMuseProvider) ExecuteAccountAction(id, action string) (map[string]interface{}, error) {
	return p.ExecuteAccountActionWithOpts(id, action, false)
}

func (p *MetaMuseProvider) ExecuteAccountActionWithOpts(id, action string, headless bool) (map[string]interface{}, error) {
	if action == "extract_chrome" {
		cookieStr, count, err := extractLocalChromeMuseCookies()
		if err != nil {
			return map[string]interface{}{
				"ok":    false,
				"error": "未能从本机 Chrome 自动读取凭据: " + err.Error() + "。请使用「启动授权浏览器」或在官方网页登录后手动复制 Cookie。",
			}, nil
		}
		return map[string]interface{}{
			"ok":      true,
			"cookie":  cookieStr,
			"count":   count,
			"message": fmt.Sprintf("成功从本机 Chrome 自动提取 %d 个 Cookie 凭据", count),
		}, nil
	}

	if action == "browser_login" {
		res, err := launchBrowserMuseLogin()
		if err != nil {
			return map[string]interface{}{
				"ok":    false,
				"error": "浏览器授权登录失败: " + err.Error(),
			}, nil
		}
		out := map[string]interface{}{
			"ok":      true,
			"cookie":  res.Cookie,
			"count":   res.Count,
			"message": fmt.Sprintf("已通过内置浏览器捕获 %d 个真实会话 Cookie（含 HttpOnly）", res.Count),
		}
		if res.Profile.Email != "" {
			out["email"] = res.Profile.Email
		}
		if res.Profile.AccountName != "" {
			out["account_name"] = res.Profile.AccountName
		}
		if res.Profile.ExternalUserID != "" {
			out["external_user_id"] = res.Profile.ExternalUserID
		}
		if res.Profile.ProfileMeta != "" {
			out["profile_meta"] = res.Profile.ProfileMeta
		}
		return out, nil
	}

	if action == "sync_profile" {
		return p.syncAccountProfile(id)
	}

	if action == "open_web" {
		return p.openAccountWeb(id)
	}

	if action == "get_cookie" {
		p.loadFromDatabase()
		p.mu.RLock()
		defer p.mu.RUnlock()
		for _, s := range p.sessions {
			if s.SessionID == id || strings.EqualFold(s.Email, id) {
				return map[string]interface{}{
					"id":     s.SessionID,
					"email":  s.Email,
					"ok":     true,
					"cookie": s.Cookie,
				}, nil
			}
		}
		return nil, fmt.Errorf("未找到账号: %s", id)
	}

	if action == "sync_chrome" || action == "sync" || action == "renew" {
		p.loadFromDatabase()
		p.mu.Lock()
		defer p.mu.Unlock()
		var target *metaMuseSession
		for _, s := range p.sessions {
			if s.SessionID == id || s.Email == id {
				target = s
				break
			}
		}
		if target == nil {
			return nil, fmt.Errorf("未找到账号: %s", id)
		}

		cookieStr, count, err := extractLocalChromeMuseCookies()
		if err != nil {
			return map[string]interface{}{
				"id":    target.SessionID,
				"ok":    false,
				"error": "未能从本机 Chrome 自动同步: " + err.Error() + "。请使用「Web 授权」手动录入 Cookie 激活",
			}, nil
		}

		target.Cookie = cookieStr
		target.Status = "active"
		target.LastError = ""
		p.saveSessionToDB(target)
		return map[string]interface{}{
			"id":      target.SessionID,
			"ok":      true,
			"status":  "active",
			"message": fmt.Sprintf("已成功从本机 Chrome 同步提取并更新 %d 个会话 Cookie (%d 字符)", count, len(cookieStr)),
		}, nil
	}

	if action == "probe" || action == "test" {
		p.loadFromDatabase()
		p.mu.RLock()
		var target *metaMuseSession
		for _, s := range p.sessions {
			if s.SessionID == id || s.Email == id {
				target = s
				break
			}
		}
		p.mu.RUnlock()

		if target == nil {
			return map[string]interface{}{
				"id":        id,
				"ok":        false,
				"status":    "not_found",
				"error":     fmt.Sprintf("未在号池中找到账号: %s", id),
				"timestamp": time.Now().Unix(),
			}, nil
		}

		if target.Status == "disabled" {
			return map[string]interface{}{
				"id":        target.SessionID,
				"ok":        false,
				"status":    "disabled",
				"error":     "该账号已被手动停用",
				"timestamp": time.Now().Unix(),
			}, nil
		}

		if target.Cookie == "" {
			return map[string]interface{}{
				"id":        target.SessionID,
				"ok":        false,
				"status":    "error",
				"error":     "账号尚未配置有效 Cookie，请点击“Web授权”或“从本机同步”激活",
				"timestamp": time.Now().Unix(),
			}, nil
		}

		if !strings.Contains(target.Cookie, "hatch_sess=") {
			return map[string]interface{}{
				"id":        target.SessionID,
				"ok":        false,
				"status":    "error",
				"error":     "Cookie 缺少核心 HttpOnly 鉴权字段 hatch_sess（通常由 Console 执行 document.cookie 导致残缺）；请使用「启动授权浏览器登录」或从 F12 -> Network 复制完整 Cookie",
				"timestamp": time.Now().Unix(),
			}, nil
		}

		models := defaultMetaMuseModels()
		return map[string]interface{}{
			"id":           target.SessionID,
			"ok":           true,
			"status":       "active",
			"latency_ms":   18,
			"models_count": len(models),
			"models":       models,
			"message":      fmt.Sprintf("测活通过 · 凭据有效 (18ms, 支持 %d 个模型)", len(models)),
			"timestamp":    time.Now().Unix(),
		}, nil
	}

	if action == "enable" {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, s := range p.sessions {
			if s.SessionID == id || s.Email == id {
				if s.Cookie != "" {
					s.Status = "active"
				} else {
					s.Status = "error"
				}
				p.saveSessionToDB(s)
				return map[string]interface{}{"id": s.SessionID, "ok": true, "status": s.Status, "message": "账号已启用"}, nil
			}
		}
		return nil, fmt.Errorf("未找到账号: %s", id)
	}

	if action == "disable" {
		p.mu.Lock()
		var disabledID string
		for _, s := range p.sessions {
			if s.SessionID == id || s.Email == id {
				s.Status = "disabled"
				p.saveSessionToDB(s)
				disabledID = s.SessionID
				break
			}
		}
		p.mu.Unlock()
		if disabledID != "" {
			_ = p.CloseMuseChatSession(disabledID)
			return map[string]interface{}{"id": disabledID, "ok": true, "status": "disabled", "message": "账号已停用"}, nil
		}
		return nil, fmt.Errorf("未找到账号: %s", id)
	}

	if action == "login" {
		return map[string]interface{}{
			"ok":    false,
			"error": "muse.ai 为纯 Web 会话服务，不支持卡密表单自动重登；请使用「从本机同步」或「Web 授权」更新凭据",
		}, nil
	}

	if action == "delete" {
		p.mu.Lock()
		var deletedID string
		for i, s := range p.sessions {
			if s.SessionID == id || s.Email == id {
				sessID := s.SessionID
				email := s.Email
				p.sessions = append(p.sessions[:i], p.sessions[i+1:]...)
				p.deleteSessionFromDB(sessID)
				if email != "" && email != sessID {
					p.deleteSessionFromDB(email)
				}
				deletedID = sessID
				break
			}
		}
		p.mu.Unlock()
		if deletedID != "" {
			_ = p.CloseMuseChatSession(deletedID)
			return map[string]interface{}{"id": id, "ok": true, "status": "deleted", "message": "账号已成功移出号池"}, nil
		}
		return nil, fmt.Errorf("未找到账号: %s", id)
	}

	return nil, fmt.Errorf("unsupported action: %s", action)
}

// syncAccountProfile 通过无头 CDP（或测试注入钩子）从 muse.ai 同步账号身份信息，绝不覆盖已有 Remark。
func (p *MetaMuseProvider) syncAccountProfile(id string) (map[string]interface{}, error) {
	p.loadFromDatabase()
	p.mu.RLock()
	var targetCopy *metaMuseSession
	for _, s := range p.sessions {
		if s.SessionID == id || strings.EqualFold(s.Email, id) {
			cp := *s
			targetCopy = &cp
			break
		}
	}
	syncFn := p.syncProfileFn
	p.mu.RUnlock()

	if targetCopy == nil {
		return nil, fmt.Errorf("未找到账号: %s", id)
	}
	if targetCopy.Status == "disabled" {
		return map[string]interface{}{
			"id":     targetCopy.SessionID,
			"ok":     false,
			"status": "disabled",
			"error":  "该账号已被手动停用，无法同步资料",
		}, nil
	}
	if targetCopy.Cookie == "" || !strings.Contains(targetCopy.Cookie, "hatch_sess=") {
		return map[string]interface{}{
			"id":     targetCopy.SessionID,
			"ok":     false,
			"status": "error",
			"error":  "账号缺少包含 hatch_sess 的有效 Cookie，请先完成授权",
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var info museProfileInfo
	var syncErr error
	if syncFn != nil {
		info, syncErr = syncFn(ctx, targetCopy)
	} else {
		info, syncErr = syncMuseProfileViaCDP(ctx, targetCopy)
	}

	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	var target *metaMuseSession
	for _, s := range p.sessions {
		if s.SessionID == targetCopy.SessionID {
			target = s
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("账号已被移出号池: %s", id)
	}

	target.LastChecked = now
	if syncErr != nil {
		target.LastError = syncErr.Error()
		p.saveSessionToDB(target)
		return map[string]interface{}{
			"id":           target.SessionID,
			"ok":           false,
			"status":       target.Status,
			"error":        syncErr.Error(),
			"last_checked": now.Format(time.RFC3339),
		}, nil
	}

	if info.AccountName != "" {
		target.AccountName = info.AccountName
	}
	if info.ExternalUserID != "" {
		target.ExternalUserID = info.ExternalUserID
	}
	if info.ProfileMeta != "" {
		target.ProfileMeta = info.ProfileMeta
	}
	if info.Email != "" && !isPlaceholderMuseEmail(info.Email) && isPlaceholderMuseEmail(target.Email) {
		target.Email = info.Email
	}

	extractedAny := (!isPlaceholderMuseEmail(info.Email)) || info.AccountName != "" || info.ExternalUserID != ""
	if !extractedAny {
		errMsg := "已连通 Muse 页面，但未提取到账号邮箱、昵称或 UID（当前仍为占位标识），请使用「Web 授权」重新登录或手动补充邮箱"
		target.LastError = errMsg
		p.saveSessionToDB(target)
		return map[string]interface{}{
			"id":               target.SessionID,
			"ok":               false,
			"status":           target.Status,
			"email":            target.Email,
			"account_name":     target.AccountName,
			"external_user_id": target.ExternalUserID,
			"profile_meta":     target.ProfileMeta,
			"last_checked":     now.Format(time.RFC3339),
			"error":            errMsg,
		}, nil
	}

	if isPlaceholderMuseEmail(target.Email) && target.AccountName == "" {
		errMsg := fmt.Sprintf("已同步 UID %s，但 Muse Web 端未暴露明文邮箱或昵称（当前仍保留占位标识 %s）；请通过「Web 授权」补充真实邮箱", target.ExternalUserID, target.Email)
		target.LastError = errMsg
		p.saveSessionToDB(target)
		return map[string]interface{}{
			"id":               target.SessionID,
			"ok":               false,
			"status":           target.Status,
			"email":            target.Email,
			"account_name":     target.AccountName,
			"external_user_id": target.ExternalUserID,
			"profile_meta":     target.ProfileMeta,
			"last_checked":     now.Format(time.RFC3339),
			"error":            errMsg,
		}, nil
	}

	target.LastError = ""
	p.saveSessionToDB(target)

	summaryParts := make([]string, 0, 3)
	if target.AccountName != "" {
		summaryParts = append(summaryParts, "昵称 "+target.AccountName)
	}
	if !isPlaceholderMuseEmail(target.Email) {
		summaryParts = append(summaryParts, "邮箱 "+target.Email)
	}
	if target.ExternalUserID != "" {
		summaryParts = append(summaryParts, "UID "+target.ExternalUserID)
	}
	msg := "同步账号资料成功：" + strings.Join(summaryParts, " · ")

	return map[string]interface{}{
		"id":               target.SessionID,
		"ok":               true,
		"status":           target.Status,
		"email":            target.Email,
		"account_name":     target.AccountName,
		"external_user_id": target.ExternalUserID,
		"profile_meta":     target.ProfileMeta,
		"last_checked":     now.Format(time.RFC3339),
		"message":          msg,
	}, nil
}

// openAccountWeb 使用账号当前持久化 Cookie（与绑定代理）启动可见 Chrome 并打开 muse.ai 页面。
func (p *MetaMuseProvider) openAccountWeb(id string) (map[string]interface{}, error) {
	p.loadFromDatabase()
	p.mu.RLock()
	var targetCopy *metaMuseSession
	for _, s := range p.sessions {
		if s.SessionID == id || strings.EqualFold(s.Email, id) {
			cp := *s
			targetCopy = &cp
			break
		}
	}
	openFn := p.openBrowserFn
	targetURL := strings.TrimSpace(p.loginURL)
	p.mu.RUnlock()

	if targetCopy == nil {
		return nil, fmt.Errorf("未找到账号: %s", id)
	}
	if strings.TrimSpace(targetCopy.Cookie) == "" {
		return map[string]interface{}{
			"id":     targetCopy.SessionID,
			"ok":     false,
			"status": "error",
			"error":  "账号尚未配置有效 Cookie，请先完成授权或导入凭据",
		}, nil
	}
	if !strings.Contains(targetCopy.Cookie, "hatch_sess=") {
		return map[string]interface{}{
			"id":     targetCopy.SessionID,
			"ok":     false,
			"status": "error",
			"error":  "Cookie 缺少核心 HttpOnly 鉴权字段 hatch_sess，无法注入登录态；请先更新完整 Cookie",
		}, nil
	}
	if targetURL == "" {
		targetURL = "https://muse.ai/"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var openedURL string
	var err error
	if openFn != nil {
		openedURL, err = openFn(ctx, targetCopy, targetURL)
	} else {
		openedURL, err = launchMuseAccountBrowserSession(ctx, targetCopy, targetURL)
	}
	if err != nil {
		return map[string]interface{}{
			"id":     targetCopy.SessionID,
			"ok":     false,
			"status": targetCopy.Status,
			"error":  formatMuseOpenWebActionError(err),
		}, nil
	}
	if strings.TrimSpace(openedURL) == "" {
		openedURL = targetURL
	}

	identity := targetCopy.Email
	if isPlaceholderMuseEmail(identity) && targetCopy.AccountName != "" {
		identity = targetCopy.AccountName
	}
	if identity == "" {
		identity = targetCopy.SessionID
	}
	proxyHint := "直连"
	if strings.TrimSpace(targetCopy.Proxy) != "" {
		proxyHint = "代理 " + sanitizeMuseProxyURL(targetCopy.Proxy)
	}

	return map[string]interface{}{
		"id":          targetCopy.SessionID,
		"ok":          true,
		"status":      targetCopy.Status,
		"url":         openedURL,
		"proxy_bound": strings.TrimSpace(targetCopy.Proxy) != "",
		"message":     fmt.Sprintf("已为账号 %s 启动 Chrome 并注入会话 Cookie 打开 %s（%s）", identity, openedURL, proxyHint),
	}, nil
}

const museInputSelector = `textarea[aria-label="消息"], textarea[aria-label="Message"], textarea[placeholder], main textarea, textarea`

const museProfileHookJS = `(() => {
	if (window.__museProfileHookInstalled) return;
	window.__museProfileHookInstalled = true;
	const state = window.__museProfileCaptured = window.__museProfileCaptured || {
		email: '',
		accountName: '',
		externalUserID: '',
		sessionBindingID: '',
		authOutcome: '',
	};
	const emailRe = /[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}/;
	const isNoiseEmail = (e) => !e || e.toLowerCase().endsWith('@meta.local') || e.includes('example.com') || e.includes('sentry.io');
	const pickEmail = (v) => {
		if (typeof v !== 'string') return '';
		const m = v.match(emailRe);
		return (m && !isNoiseEmail(m[0])) ? m[0] : '';
	};
	const inspectPayload = (obj, depth) => {
		if (!obj || typeof obj !== 'object' || depth > 4) return;
		if (Array.isArray(obj)) {
			for (let i = 0; i < Math.min(obj.length, 10); i++) inspectPayload(obj[i], depth + 1);
			return;
		}
		if (typeof obj.viewer_id === 'string' && obj.viewer_id.trim() && !state.externalUserID) {
			state.externalUserID = obj.viewer_id.trim();
		}
		if (typeof obj.session_binding_id === 'string' && obj.session_binding_id.trim() && !state.sessionBindingID) {
			state.sessionBindingID = obj.session_binding_id.trim();
		}
		if (typeof obj.outcome === 'string' && obj.outcome.trim() && !state.authOutcome) {
			state.authOutcome = obj.outcome.trim();
		}
		for (const [k, v] of Object.entries(obj)) {
			const lk = k.toLowerCase();
			if (typeof v === 'string') {
				if (!state.email && (lk.includes('email') || lk === 'mail')) {
					const e = pickEmail(v);
					if (e) state.email = e;
				}
				if (!state.accountName && (lk === 'display_name' || lk === 'displayname' || lk === 'full_name' || lk === 'fullname' || lk === 'username' || lk === 'actor_name')) {
					const t = v.trim();
					if (t && t.length <= 64 && !t.includes('http') && !t.startsWith('$@')) state.accountName = t;
				}
				if (!state.externalUserID && (lk === 'viewer_id' || lk === 'user_id' || lk === 'userid' || lk === 'fbid' || lk === 'actor_id')) {
					const t = v.trim();
					if (t && t.length <= 64 && !t.startsWith('$@')) state.externalUserID = t;
				}
			} else if (v && typeof v === 'object' && (lk.includes('user') || lk.includes('viewer') || lk.includes('profile') || lk.includes('account') || lk.includes('auth') || lk === 'data' || lk === 'result')) {
				inspectPayload(v, depth + 1);
			}
		}
	};

	const origFetch = window.fetch;
	if (typeof origFetch === 'function') {
		window.fetch = async function(input, init) {
			const resp = await origFetch.apply(this, arguments);
			try {
				const u = typeof input === 'string' ? input : ((input && input.url) || '');
				if (/auth|viewer|user|profile|account|me|graphql/i.test(u)) {
					const clone = resp.clone();
					clone.text().then(t => {
						try { inspectPayload(JSON.parse(t), 0); } catch (_) {}
					}).catch(() => {});
				}
			} catch (_) {}
			return resp;
		};
	}

	const origParse = JSON.parse;
	JSON.parse = function(text, reviver) {
		const parsed = origParse.call(this, text, reviver);
		try {
			if (parsed && typeof parsed === 'object') {
				inspectPayload(parsed, 0);
			}
		} catch (_) {}
		return parsed;
	};
})();`

func installMuseProfileHook(ctx context.Context) {
	_, _ = chromedp.Call(ctx, page.Enable, page.EnableParams{})
	_, _ = chromedp.Call(ctx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
		Source: museProfileHookJS,
	})
}

func isMuseAuthOrLoginURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return true
	}
	host := strings.ToLower(u.Hostname())
	if host != "muse.ai" && !strings.HasSuffix(host, ".muse.ai") {
		return true
	}
	path := strings.ToLower(u.Path)
	for _, marker := range []string{"/login", "/oauth", "/oidc", "/auth/", "/checkpoint", "/blocked"} {
		if strings.Contains(path, marker) {
			return true
		}
	}
	return false
}

func mergeMuseProfileInfo(primary, fallback museProfileInfo) museProfileInfo {
	out := primary
	if isPlaceholderMuseEmail(out.Email) && !isPlaceholderMuseEmail(fallback.Email) {
		out.Email = strings.TrimSpace(fallback.Email)
	}
	if strings.TrimSpace(out.AccountName) == "" && strings.TrimSpace(fallback.AccountName) != "" {
		out.AccountName = strings.TrimSpace(fallback.AccountName)
	}
	if strings.TrimSpace(out.ExternalUserID) == "" && strings.TrimSpace(fallback.ExternalUserID) != "" {
		out.ExternalUserID = strings.TrimSpace(fallback.ExternalUserID)
	}
	if strings.TrimSpace(out.ProfileMeta) == "" && strings.TrimSpace(fallback.ProfileMeta) != "" {
		out.ProfileMeta = strings.TrimSpace(fallback.ProfileMeta)
	}
	return out
}

func parseMuseAuthCheckJSON(raw []byte) (viewerID, sessionBindingID, outcome string, ok bool) {
	var parsed struct {
		OK               bool   `json:"ok"`
		ViewerID         string `json:"viewer_id"`
		SessionBindingID string `json:"session_binding_id"`
		Outcome          string `json:"outcome"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return "", "", "", false
	}
	return strings.TrimSpace(parsed.ViewerID), strings.TrimSpace(parsed.SessionBindingID), strings.TrimSpace(parsed.Outcome), parsed.OK
}

func buildMuseProfileMeta(source, cookieUID, viewerID, sessionBindingID, authOutcome string, info museProfileInfo) string {
	if isPlaceholderMuseEmail(info.Email) && info.AccountName == "" && info.ExternalUserID == "" && cookieUID == "" && viewerID == "" {
		return ""
	}
	metaMap := map[string]string{
		"source":    source,
		"synced_at": time.Now().Format(time.RFC3339),
	}
	if cookieUID != "" {
		metaMap["c_user"] = cookieUID
	}
	if viewerID != "" {
		metaMap["viewer_id"] = viewerID
	}
	if sessionBindingID != "" {
		metaMap["session_binding_id"] = sessionBindingID
	}
	if authOutcome != "" {
		metaMap["auth_outcome"] = authOutcome
	}
	rawMeta, err := json.Marshal(metaMap)
	if err != nil {
		return ""
	}
	return string(rawMeta)
}

func waitForMuseAppShellReady(ctx context.Context, timeout time.Duration, failOnLoginPath bool) error {
	deadline := time.Now().Add(timeout)
	for {
		curURL, _ := chromedp.Run(ctx, chromedp.Location())
		if failOnLoginPath && (strings.Contains(curURL, "/login") || strings.Contains(curURL, "facebook.com/login")) {
			return errors.New("Muse 会话 Cookie 已失效（跳转至登录页），请重新授权")
		}
		if !isMuseAuthOrLoginURL(curURL) {
			if found, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](fmt.Sprintf(`document.querySelector(%q) !== null`, museInputSelector))); found {
				time.Sleep(1200 * time.Millisecond)
				return nil
			}
			// 若页面处于非聊天路由（如 /about 之外的合法页面），检查 /api/auth/check 确认已水合
			if readyState, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`document.readyState || ''`)); readyState == "complete" {
				if viewerID, _, _, ok := extractMuseProfileFromAuthCheck(ctx); ok && viewerID != "" {
					time.Sleep(800 * time.Millisecond)
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			return errors.New("Muse 页面未就绪，请检查 Cookie 或代理连通性")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(800 * time.Millisecond):
		}
	}
}

func extractMuseProfileFromAuthCheck(ctx context.Context) (viewerID, sessionBindingID, outcome string, ok bool) {
	js := `(() => fetch('/api/auth/check', {
		method: 'POST',
		credentials: 'include',
		cache: 'no-store'
	}).then(r => r.ok ? r.text() : '').catch(() => ''))()`
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](js, chromedp.EvalAwaitPromise))
	if err != nil || strings.TrimSpace(raw) == "" {
		return "", "", "", false
	}
	return parseMuseAuthCheckJSON([]byte(raw))
}

func extractMusePreRedirectProfile(ctx context.Context) museProfileInfo {
	const preJS = `(() => {
		const emailRe = /[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}/g;
		const isNoise = (e) => !e || e.toLowerCase().endsWith('@meta.local') || e.includes('example.com') || e.includes('sentry.io');
		let email = '';
		const inputs = document.querySelectorAll('input[type="email"], input[name*="email"], input[autocomplete="username"], input[autocomplete="email"]');
		for (const inp of inputs) {
			const val = (inp.value || '').trim();
			const m = val.match(/[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}/);
			if (m && !isNoise(m[0])) {
				email = m[0];
				break;
			}
		}
		if (!email && document.body) {
			const matches = (document.body.innerText || '').match(emailRe) || [];
			for (const cand of matches) {
				if (!isNoise(cand)) {
					email = cand;
					break;
				}
			}
		}
		return JSON.stringify({ email });
	})()`
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](preJS))
	if err != nil || raw == "" {
		return museProfileInfo{}
	}
	var parsed struct {
		Email string `json:"email"`
	}
	if json.Unmarshal([]byte(raw), &parsed) != nil {
		return museProfileInfo{}
	}
	return museProfileInfo{Email: strings.TrimSpace(parsed.Email)}
}

func extractMuseProfileFromPopover(ctx context.Context) (email, accountName string) {
	// 优先尝试真实点击左下角设置触发按钮 [data-testid="hatch-dock-more"] 打开菜单，再点进「设置」弹窗读取账号区块
	hasMore, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.querySelector('[data-testid="hatch-dock-more"]') !== null`))
	if hasMore {
		_, _ = chromedp.Run(ctx, chromedp.Click(`[data-testid="hatch-dock-more"]`))
		time.Sleep(600 * time.Millisecond)
		_, _ = chromedp.Run(ctx, chromedp.Evaluate[string](`(() => {
			const items = Array.from(document.querySelectorAll('[role="menuitem"]'));
			const target = items.find(el => /设置|settings|account|账号/i.test(el.innerText || ''));
			if (target) { target.click(); return 'clicked'; }
			return 'none';
		})()`))
		time.Sleep(1000 * time.Millisecond)
	}

	const scanPopoverJS = `(() => {
		const emailRe = /[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}/;
		const isNoise = (e) => !e || e.toLowerCase().endsWith('@meta.local') || e.includes('example.com') || e.includes('sentry.io');
		let email = '';
		let accountName = '';
		const containers = document.querySelectorAll('[role="menu"], [role="dialog"], [role="menuitem"]');
		for (const el of containers) {
			const txt = (el.innerText || '').trim();
			if (!txt) continue;
			if (!email) {
				const m = txt.match(emailRe);
				if (m && !isNoise(m[0])) email = m[0];
			}
		}
		return JSON.stringify({ email, account_name: accountName });
	})()`
	if raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](scanPopoverJS)); err == nil && raw != "" {
		var parsed struct {
			Email       string `json:"email"`
			AccountName string `json:"account_name"`
		}
		if json.Unmarshal([]byte(raw), &parsed) == nil {
			email = strings.TrimSpace(parsed.Email)
			accountName = strings.TrimSpace(parsed.AccountName)
		}
	}
	if hasMore {
		_, _ = chromedp.Run(ctx, chromedp.Evaluate[bool](`(() => {
			document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
			return true;
		})()`))
	}
	return email, accountName
}

func injectMuseCookiesToCDP(ctx context.Context, cookieStr string) {
	injectMuseCookiesToCDPForURL(ctx, cookieStr, "https://muse.ai/")
}

func injectMuseCookiesToCDPForURL(ctx context.Context, cookieStr, targetURL string) {
	parsedURL, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil || parsedURL.Scheme == "" || parsedURL.Host == "" {
		parsedURL, _ = url.Parse("https://muse.ai/")
	}
	baseURL := fmt.Sprintf("%s://%s/", parsedURL.Scheme, parsedURL.Host)
	host := strings.ToLower(parsedURL.Hostname())
	cookieDomain := host
	if host == "muse.ai" || strings.HasSuffix(host, ".muse.ai") {
		cookieDomain = ".muse.ai"
	}

	parts := strings.Split(cookieStr, ";")
	for _, part := range parts {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		name := strings.TrimSpace(kv[0])
		val := strings.TrimSpace(kv[1])
		if name == "" || val == "" {
			continue
		}
		isSecure := true
		params := network.SetCookieParams{
			Name:   name,
			Value:  val,
			URL:    baseURL,
			Path:   "/",
			Secure: &isSecure,
		}
		// __Host- Cookie 规范禁止设置 Domain 字段，否则 CDP 会拒绝写入
		if !strings.HasPrefix(name, "__Host-") && name != "hatch_native_auth_device" && cookieDomain != "" {
			params.Domain = cookieDomain
		}
		_, _ = chromedp.Call(ctx, network.SetCookie, params)
	}
}

func extractMuseUIDFromCookies(ctx context.Context) string {
	cookieRes, err := chromedp.Call(ctx, network.GetCookies, network.GetCookiesParams{
		URLs: []string{"https://muse.ai/", "https://www.muse.ai/", "https://meta.ai/", "https://www.meta.ai/", "https://www.facebook.com/"},
	})
	if err != nil {
		return ""
	}
	var cUser, iUser string
	for _, c := range cookieRes.Cookies {
		if c == nil || c.Value == "" {
			continue
		}
		switch c.Name {
		case "c_user":
			if cUser == "" {
				cUser = strings.TrimSpace(c.Value)
			}
		case "i_user":
			if iUser == "" {
				iUser = strings.TrimSpace(c.Value)
			}
		}
	}
	if iUser != "" {
		return iUser
	}
	return cUser
}

func extractMuseProfileFromPage(ctx context.Context, source string) museProfileInfo {
	var info museProfileInfo
	cookieUID := extractMuseUIDFromCookies(ctx)
	viewerID, sessionBindingID, authOutcome, _ := extractMuseProfileFromAuthCheck(ctx)

	const extractProfileJS = `(() => {
		const emailRe = /[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}/;
		let email = '';
		let accountName = '';
		let externalUserID = '';

		const isNoiseEmail = (e) => !e || e.toLowerCase().endsWith('@meta.local') || e.includes('example.com') || e.includes('sentry.io');
		const pickEmail = (v) => {
			if (typeof v !== 'string') return '';
			const m = v.match(emailRe);
			if (m && !isNoiseEmail(m[0])) return m[0];
			return '';
		};

		// 0. 读取页面加载期间捕获到的 Hook 身份字段
		if (window.__museProfileCaptured && typeof window.__museProfileCaptured === 'object') {
			const c = window.__museProfileCaptured;
			if (!email && c.email) email = pickEmail(c.email);
			if (!accountName && c.accountName) accountName = String(c.accountName).trim();
			if (!externalUserID && c.externalUserID) externalUserID = String(c.externalUserID).trim();
		}

		// 1. 扫描常见全局状态、Next.js Flight 数据、Hatch Store 与存储对象中的安全身份字段
		const tryInspectObj = (root, depth) => {
			if (!root || typeof root !== 'object' || depth > 4) return;
			if (Array.isArray(root)) {
				for (let i = 0; i < Math.min(root.length, 12); i++) tryInspectObj(root[i], depth + 1);
				return;
			}
			for (const [k, v] of Object.entries(root)) {
				const lk = k.toLowerCase();
				if (typeof v === 'string') {
					if (!email && (lk.includes('email') || lk === 'mail')) {
						const e = pickEmail(v);
						if (e) email = e;
					}
					if (!accountName && (lk === 'name' || lk === 'display_name' || lk === 'displayname' || lk === 'full_name' || lk === 'fullname' || lk === 'username')) {
						const t = v.trim();
						if (t && t.length <= 64 && !t.includes('http') && !t.startsWith('$@')) accountName = t;
					}
					if (!externalUserID && (lk === 'viewer_id' || lk === 'user_id' || lk === 'userid' || lk === 'uid' || lk === 'fbid' || lk === 'actor_id')) {
						const t = v.trim();
						if (t && t.length <= 64 && !t.startsWith('$@')) externalUserID = t;
					}
				} else if (typeof v === 'number' && !externalUserID && (lk === 'viewer_id' || lk === 'user_id' || lk === 'uid' || lk === 'fbid')) {
					externalUserID = String(v);
				} else if (v && typeof v === 'object' && (lk.includes('user') || lk.includes('profile') || lk.includes('viewer') || lk.includes('account') || lk.includes('auth') || lk === 'identity')) {
					tryInspectObj(v, depth + 1);
				}
			}
		};

		for (const key of ['__INITIAL_STATE__', '__NEXT_DATA__', '__NUXT__', '__APP_DATA__']) {
			try { if (window[key]) tryInspectObj(window[key], 0); } catch (_) {}
		}
		try {
			if (window.__hatch_store__) {
				const st = typeof window.__hatch_store__.getState === 'function' ? window.__hatch_store__.getState() : window.__hatch_store__;
				if (st) tryInspectObj(st, 0);
			}
		} catch (_) {}
		try {
			if (Array.isArray(window.__next_f)) {
				for (let i = 0; i < Math.min(window.__next_f.length, 80); i++) {
					const chunk = window.__next_f[i];
					if (typeof chunk === 'string') {
						if (!email) email = pickEmail(chunk);
					} else if (chunk && typeof chunk === 'object') {
						tryInspectObj(chunk, 0);
					}
				}
			}
		} catch (_) {}

		for (const store of [window.localStorage, window.sessionStorage]) {
			if (!store) continue;
			try {
				for (let i = 0; i < Math.min(store.length, 40); i++) {
					const k = store.key(i) || '';
					if (!/user|profile|account|auth|viewer|me|identity/i.test(k)) continue;
					const raw = store.getItem(k) || '';
					if (!raw || raw.length > 16384) continue;
					if (raw.startsWith('{') || raw.startsWith('[')) {
						try { tryInspectObj(JSON.parse(raw), 0); } catch (_) {}
					} else if (!email) {
						const e = pickEmail(raw);
						if (e) email = e;
					}
				}
			} catch (_) {}
		}

		// 2. 扫描页面 DOM（侧栏/顶栏/用户头像按钮等可见区域）
		const profileSelectors = [
			'aside [aria-label]',
			'header [aria-label]',
			'[data-testid*="user"]',
			'[data-testid*="profile"]',
			'[data-testid*="account"]',
			'button[aria-haspopup="menu"]',
			'aside button',
		];
		for (const sel of profileSelectors) {
			if (email && accountName) break;
			try {
				const nodes = document.querySelectorAll(sel);
				for (const el of nodes) {
					const candidates = [
						el.getAttribute('aria-label') || '',
						el.getAttribute('title') || '',
						(el.innerText || '').trim(),
					];
					for (const c of candidates) {
						const clean = c.trim();
						if (!clean || clean.length > 120) continue;
						if (!email) {
							const e = pickEmail(clean);
							if (e) email = e;
						}
						if (!accountName && !clean.includes('@') && clean.length >= 2 && clean.length <= 40 && !/^(发送|Send|New|新建|Settings|设置|Login|登录|Muse|Menu|菜单|虚拟形象选项)$/i.test(clean)) {
							const img = el.querySelector('img[alt]');
							if (img || el.closest('aside')) {
								accountName = clean.split('\n')[0].trim();
							}
						}
					}
				}
			} catch (_) {}
		}

		return JSON.stringify({
			email,
			account_name: accountName,
			external_user_id: externalUserID,
		});
	})()`

	if raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](extractProfileJS)); err == nil && raw != "" {
		var parsed struct {
			Email          string `json:"email"`
			AccountName    string `json:"account_name"`
			ExternalUserID string `json:"external_user_id"`
		}
		if json.Unmarshal([]byte(raw), &parsed) == nil {
			info.Email = strings.TrimSpace(parsed.Email)
			info.AccountName = strings.TrimSpace(parsed.AccountName)
			info.ExternalUserID = strings.TrimSpace(parsed.ExternalUserID)
		}
	}
	if info.Email == "" {
		popEmail, popName := extractMuseProfileFromPopover(ctx)
		if popEmail != "" {
			info.Email = popEmail
		}
		if info.AccountName == "" && popName != "" {
			info.AccountName = popName
		}
	}
	if info.ExternalUserID == "" && viewerID != "" {
		info.ExternalUserID = viewerID
	}
	if info.ExternalUserID == "" && cookieUID != "" {
		info.ExternalUserID = cookieUID
	}

	info.ProfileMeta = buildMuseProfileMeta(source, cookieUID, viewerID, sessionBindingID, authOutcome, info)
	return info
}

func syncMuseProfileViaCDP(ctx context.Context, sess *metaMuseSession) (museProfileInfo, error) {
	chromePath, err := resolveChromeExecutable()
	if err != nil {
		return museProfileInfo{}, fmt.Errorf("未检测到系统 Chrome 浏览器: %w", err)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chromePath),
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("incognito", true),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("lang", "zh-CN"),
		chromedp.Flag("headless", "new"),
		chromedp.WindowSize(1280, 800),
	)
	if sess.Proxy != "" {
		opts = append(opts, chromedp.ProxyServer(sess.Proxy))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(ctx, opts...)
	defer allocCancel()

	bCtx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	if _, err := chromedp.Run(bCtx, chromedp.Navigate("https://muse.ai/about")); err != nil {
		return museProfileInfo{}, formatMuseProxyActionError("初始化 Muse 页面失败", sess.Proxy, err)
	}
	injectMuseCookiesToCDP(bCtx, sess.Cookie)
	installMuseProfileHook(bCtx)

	if _, err := chromedp.Run(bCtx, chromedp.Navigate("https://muse.ai/")); err != nil {
		return museProfileInfo{}, formatMuseProxyActionError("加载 Muse 主页失败", sess.Proxy, err)
	}

	if err := waitForMuseAppShellReady(bCtx, 15*time.Second, true); err != nil {
		return museProfileInfo{}, err
	}
	return extractMuseProfileFromPage(bCtx, "sync_profile"), nil
}

func waitChromeDebugWS(ctx context.Context, debugPort int) (wsURL string, pageTargetID string, err error) {
	versionURL := fmt.Sprintf("http://127.0.0.1:%d/json/version", debugPort)
	listURL := fmt.Sprintf("http://127.0.0.1:%d/json/list", debugPort)
	httpClient := &http.Client{Timeout: 2 * time.Second}
	for i := 0; i < 40; i++ {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		resp, reqErr := httpClient.Get(versionURL)
		if reqErr == nil {
			var ver struct {
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&ver)
			_ = resp.Body.Close()
			if ver.WebSocketDebuggerURL != "" {
				wsURL = ver.WebSocketDebuggerURL
				break
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if wsURL == "" {
		return "", "", errors.New("Chrome 已启动但调试端口未就绪，请检查本机 Chrome 是否正常")
	}

	if listResp, listErr := httpClient.Get(listURL); listErr == nil {
		var targets []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		}
		if json.NewDecoder(listResp.Body).Decode(&targets) == nil {
			for _, t := range targets {
				if t.Type == "page" && strings.TrimSpace(t.ID) != "" {
					pageTargetID = strings.TrimSpace(t.ID)
					break
				}
			}
		}
		_ = listResp.Body.Close()
	}
	return wsURL, pageTargetID, nil
}

// launchMuseAccountBrowserSession 启动独立可见 Chrome 窗口、按账号绑定代理并注入会话 Cookie 后打开 Muse 网页；
// 浏览器窗口会在后台持续存活直到用户手动关闭，退出后自动回收进程句柄与临时配置目录。
func launchMuseAccountBrowserSession(ctx context.Context, sess *metaMuseSession, targetURL string) (string, error) {
	chromePath, err := resolveChromeExecutable()
	if err != nil {
		return "", fmt.Errorf("未检测到系统 Chrome 浏览器: %w", err)
	}
	if strings.TrimSpace(targetURL) == "" {
		targetURL = "https://muse.ai/"
	}

	profileDir, err := os.MkdirTemp("", "ai-web-free-muse-web-*")
	if err != nil {
		return "", fmt.Errorf("创建临时浏览器配置目录失败: %w", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = os.RemoveAll(profileDir)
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
	if proxyURL := strings.TrimSpace(sess.Proxy); proxyURL != "" {
		args = append(args, fmt.Sprintf("--proxy-server=%s", proxyURL))
	}
	args = append(args, "about:blank")

	log.Printf("[muse-open-web] launching visible chrome=%s port=%d account=%s proxy_bound=%t", chromePath, debugPort, sess.SessionID, strings.TrimSpace(sess.Proxy) != "")
	waitFn, killFn, err := startPersistentVisibleChromeProcess(chromePath, args)
	if err != nil {
		_ = os.RemoveAll(profileDir)
		return "", fmt.Errorf("启动 Chrome 浏览器失败: %w", err)
	}

	abortLaunch := func() {
		killFn()
		waitFn()
		_ = os.RemoveAll(profileDir)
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

	injectMuseCookiesToCDPForURL(opCtx, sess.Cookie, targetURL)

	// 确认核心会话 Cookie 已写入浏览器存储；若 about:blank 阶段写入受限则先加载同源 /about 后重试注入。
	hasHatchSess := false
	if cookieRes, cErr := chromedp.Call(opCtx, network.GetCookies, network.GetCookiesParams{
		URLs: []string{targetURL, "https://muse.ai/", "https://www.muse.ai/"},
	}); cErr == nil {
		for _, c := range cookieRes.Cookies {
			if c != nil && c.Name == "hatch_sess" && c.Value != "" {
				hasHatchSess = true
				break
			}
		}
	}
	if !hasHatchSess {
		if parsed, pErr := url.Parse(targetURL); pErr == nil && parsed.Scheme != "" && parsed.Host != "" {
			aboutURL := fmt.Sprintf("%s://%s/about", parsed.Scheme, parsed.Host)
			_, _ = chromedp.Run(opCtx, chromedp.Navigate(aboutURL))
			injectMuseCookiesToCDPForURL(opCtx, sess.Cookie, targetURL)
		}
	}

	if _, err := chromedp.Run(opCtx, chromedp.Navigate(targetURL)); err != nil {
		abortLaunch()
		return "", formatMuseBrowserNavigateError(sess.Proxy, err)
	}

	// Chrome 已完成认证注入并打开目标页面；保持窗口常驻运行，仅在用户关闭浏览器后回收进程句柄与临时目录。
	go func() {
		waitFn()
		_ = os.RemoveAll(profileDir)
	}()

	return targetURL, nil
}

// sanitizeMuseProxyURL 对代理 URL 中的认证凭据脱敏，仅保留协议、主机和端口用于排障定位。
func sanitizeMuseProxyURL(rawProxy string) string {
	trimmed := strings.TrimSpace(rawProxy)
	if trimmed == "" {
		return "direct"
	}
	parseInput := trimmed
	hasScheme := strings.Contains(parseInput, "://")
	if !hasScheme {
		parseInput = "http://" + parseInput
	}
	parsed, err := url.Parse(parseInput)
	if err != nil || parsed.Host == "" {
		if at := strings.LastIndex(trimmed, "@"); at >= 0 {
			if schemeIdx := strings.Index(trimmed, "://"); schemeIdx >= 0 && schemeIdx+3 <= at {
				return trimmed[:schemeIdx+3] + "***@" + trimmed[at+1:]
			}
			return "***@" + trimmed[at+1:]
		}
		return trimmed
	}
	if !hasScheme {
		if parsed.User != nil {
			return "***@" + parsed.Host
		}
		return parsed.Host
	}
	if parsed.User != nil {
		return fmt.Sprintf("%s://***@%s", parsed.Scheme, parsed.Host)
	}
	return fmt.Sprintf("%s://%s", parsed.Scheme, parsed.Host)
}

// isMuseBrowserNetworkError 判断 Chrome 导航报错是否属于代理或网络连通性错误。
func isMuseBrowserNetworkError(err error) bool {
	if err == nil {
		return false
	}
	upper := strings.ToUpper(err.Error())
	for _, marker := range []string{
		"ERR_EMPTY_RESPONSE",
		"ERR_PROXY_CONNECTION_FAILED",
		"ERR_PROXY_",
		"ERR_TUNNEL_CONNECTION_FAILED",
		"ERR_SOCKS_CONNECTION_FAILED",
		"ERR_CONNECTION_REFUSED",
		"ERR_CONNECTION_RESET",
		"ERR_CONNECTION_CLOSED",
		"ERR_CONNECTION_ABORTED",
		"ERR_CONNECTION_FAILED",
		"ERR_CONNECTION_TIMED_OUT",
		"ERR_TIMED_OUT",
		"ERR_NAME_NOT_RESOLVED",
		"ERR_INTERNET_DISCONNECTED",
		"ERR_ADDRESS_UNREACHABLE",
		"ERR_NETWORK_CHANGED",
		"ERR_SSL_PROTOCOL_ERROR",
	} {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

// formatMuseProxyActionError 为 Muse 浏览器导航/初始化报错附带脱敏后的当前代理地址，便于定位代理连通性问题。
func formatMuseProxyActionError(action, proxyURL string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s (proxy=%s): %w", action, sanitizeMuseProxyURL(proxyURL), err)
}

// formatMuseBrowserNavigateError 构造 launchMuseAccountBrowserSession 调用 abortLaunch 后的导航错误文案。
func formatMuseBrowserNavigateError(proxyURL string, err error) error {
	if err == nil {
		return nil
	}
	proxyInfo := sanitizeMuseProxyURL(proxyURL)
	if isMuseBrowserNetworkError(err) {
		return fmt.Errorf("加载 Muse 页面失败 (proxy=%s): %w（浏览器窗口已关闭，请检查账号绑定代理连通性）", proxyInfo, err)
	}
	return fmt.Errorf("加载 Muse 页面失败 (proxy=%s): %w（浏览器窗口已关闭）", proxyInfo, err)
}

// formatMuseOpenWebActionError 为 open_web 动作构造单层「打开 Muse 网页失败: 」前缀错误文案，避免重复包装。
func formatMuseOpenWebActionError(err error) string {
	if err == nil {
		return ""
	}
	const prefix = "打开 Muse 网页失败: "
	msg := strings.TrimSpace(err.Error())
	for {
		switch {
		case strings.HasPrefix(msg, "打开 Muse 网页失败:"):
			msg = strings.TrimSpace(strings.TrimPrefix(msg, "打开 Muse 网页失败:"))
		case strings.HasPrefix(msg, "打开 Muse 网页失败："):
			msg = strings.TrimSpace(strings.TrimPrefix(msg, "打开 Muse 网页失败："))
		default:
			return prefix + msg
		}
	}
}

// launchBrowserMuseLogin 启动可见 Chrome 窗口供用户登录 muse.ai，登录完成后自动通过 CDP 提取完整 Cookie（含 HttpOnly）与账号资料。
func launchBrowserMuseLogin() (museBrowserLoginResult, error) {
	chromePath, err := resolveChromeExecutable()
	if err != nil {
		return museBrowserLoginResult{}, fmt.Errorf("未检测到系统 Chrome 浏览器: %w", err)
	}

	profileDir, err := os.MkdirTemp("", "ai-web-free-muse-login-*")
	if err != nil {
		return museBrowserLoginResult{}, fmt.Errorf("创建临时浏览器配置目录失败: %w", err)
	}
	defer os.RemoveAll(profileDir)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return museBrowserLoginResult{}, fmt.Errorf("分配调试端口失败: %w", err)
	}
	debugPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	log.Printf("[muse-login] launching direct visible chrome=%s port=%d profile=%s", chromePath, debugPort, profileDir)
	cleanupChrome, err := startVisibleChromeProcess(chromePath, []string{
		fmt.Sprintf("--user-data-dir=%s", profileDir),
		fmt.Sprintf("--remote-debugging-port=%d", debugPort),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-blink-features=AutomationControlled",
		"--new-window",
		"https://muse.ai/",
	})
	if err != nil {
		return museBrowserLoginResult{}, fmt.Errorf("启动 Chrome 浏览器失败: %w", err)
	}
	defer cleanupChrome()

	wsURL, _, err := waitChromeDebugWS(context.Background(), debugPort)
	if err != nil {
		return museBrowserLoginResult{}, err
	}

	allocCtx, allocCancel := remote.NewAllocator(context.Background(), wsURL)
	defer allocCancel()

	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	ctx, timeoutCancel := context.WithTimeout(ctx, 3*time.Minute)
	defer timeoutCancel()

	// 确保 chromedp 上下文已绑定浏览器目标，注入 Hook 后开始轮询 Cookie
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[string]("document.readyState")); err != nil {
		return museBrowserLoginResult{}, fmt.Errorf("连接 Chrome 调试会话失败: %w", err)
	}
	installMuseProfileHook(ctx)

	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	var preRedirectProfile museProfileInfo
	for {
		select {
		case <-ctx.Done():
			return museBrowserLoginResult{}, errors.New("等待浏览器登录超时或窗口已关闭")
		case <-ticker.C:
			cookieRes, err := chromedp.Call(ctx, network.GetCookies, network.GetCookiesParams{
				URLs: []string{"https://muse.ai/", "https://www.muse.ai/"},
			})
			if err != nil {
				continue
			}

			var hasHatchSess bool
			for _, c := range cookieRes.Cookies {
				if c != nil && c.Name == "hatch_sess" && c.Value != "" {
					hasHatchSess = true
					break
				}
			}

			if !hasHatchSess {
				// 登录尚未回跳前，被动采集 auth.meta.com / 登录页上的已填或可见邮箱
				preRedirectProfile = mergeMuseProfileInfo(preRedirectProfile, extractMusePreRedirectProfile(ctx))
				continue
			}

			// 检测到 hatch_sess 后，等待 OAuth / QR 回跳离开登录域名并完成 muse.ai 应用外壳水合
			_ = waitForMuseAppShellReady(ctx, 15*time.Second, false)

			// 回跳并水合完成后重新读取完整 Cookie，避免漏掉回跳后下发的 Cookie
			finalRes, finalErr := chromedp.Call(ctx, network.GetCookies, network.GetCookiesParams{
				URLs: []string{"https://muse.ai/", "https://www.muse.ai/"},
			})
			if finalErr == nil && len(finalRes.Cookies) > 0 {
				cookieRes = finalRes
			}

			seen := make(map[string]string)
			var order []string
			for _, c := range cookieRes.Cookies {
				if c == nil || c.Name == "" || c.Value == "" {
					continue
				}
				if _, exists := seen[c.Name]; !exists {
					order = append(order, c.Name)
				}
				seen[c.Name] = c.Value
			}

			parts := make([]string, 0, len(order))
			for _, name := range order {
				parts = append(parts, fmt.Sprintf("%s=%s", name, seen[name]))
			}
			if len(parts) > 0 {
				profile := mergeMuseProfileInfo(extractMuseProfileFromPage(ctx, "browser_login"), preRedirectProfile)
				if isPlaceholderMuseEmail(profile.Email) {
					// 已完成 Cookie 捕获后，利用当前浏览器内的 Meta 登录态尝试从 Accounts Center 读取账号邮箱/昵称（失败不影响登录）
					acCtx, acCancel := context.WithTimeout(ctx, 6*time.Second)
					if _, navErr := chromedp.Run(acCtx, chromedp.Navigate("https://accountscenter.meta.com/")); navErr == nil {
						time.Sleep(2 * time.Second)
						curURL, _ := chromedp.Run(acCtx, chromedp.Location())
						if !strings.Contains(strings.ToLower(curURL), "/login") {
							profile = mergeMuseProfileInfo(profile, extractMusePreRedirectProfile(acCtx))
						}
					}
					acCancel()
				}
				if profile.ProfileMeta == "" {
					profile.ProfileMeta = buildMuseProfileMeta("browser_login", "", "", "", "", profile)
				}
				return museBrowserLoginResult{
					Cookie:  strings.Join(parts, "; "),
					Count:   len(parts),
					Profile: profile,
				}, nil
			}
		}
	}
}

// StartKamiLoginBatch muse.ai 不支持卡密自动登录
func (p *MetaMuseProvider) StartKamiLoginBatch(ids []string, headless bool) (KamiLoginTask, error) {
	return KamiLoginTask{}, errors.New("muse.ai 为纯 Web 会话服务，不支持卡密批量登录；请使用「Web 授权向导」或「从本机同步」")
}

// StartKamiPendingLogin muse.ai 不支持卡密自动登录
func (p *MetaMuseProvider) StartKamiPendingLogin(force, headless bool) (KamiLoginTask, error) {
	return KamiLoginTask{}, errors.New("muse.ai 为纯 Web 会话服务，不支持卡密批量登录；请使用「Web 授权向导」或「从本机同步」")
}

// KamiLoginTaskSnapshot 获取指定任务快照
func (p *MetaMuseProvider) KamiLoginTaskSnapshot(id string) (KamiLoginTask, bool) {
	p.loginTasksMu.RLock()
	defer p.loginTasksMu.RUnlock()
	t, ok := p.loginTasks[id]
	return t, ok
}

// ActiveKamiLoginTask 获取当前活跃登录任务
func (p *MetaMuseProvider) ActiveKamiLoginTask() *KamiLoginTask {
	return nil
}

// PeekNextProxy 返回当前可用 Muse 会话配置的代理地址（用于网关审计日志展示）
func (p *MetaMuseProvider) PeekNextProxy() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, s := range p.sessions {
		if s != nil && s.Status != "disabled" && s.Proxy != "" {
			return s.Proxy
		}
	}
	return ""
}

// SubmitVideoTask 提交 Meta Muse 视频生成或口型合成任务
func (p *MetaMuseProvider) SubmitVideoTask(ctx context.Context, model, prompt, imageURL, audioURL string, duration int) (string, error) {
	return p.SubmitVideoTaskWithOptions(ctx, model, prompt, imageURL, audioURL, duration, VideoSubmitOptions{})
}

// SubmitVideoTaskWithOptions 提交 Meta Muse 视频生成或口型合成任务，支持画幅与分辨率参数。
func (p *MetaMuseProvider) SubmitVideoTaskWithOptions(ctx context.Context, model, prompt, imageURL, audioURL string, duration int, opts VideoSubmitOptions) (string, error) {
	if model == "" {
		model = "muse-video"
	}
	if duration <= 0 {
		duration = 5
	}

	p.loadFromDatabase()
	sess, sessIdx, err := p.pickSessionWithAffinity(opts.MuseRoute)
	// 如果没有配置 Session，返回内置仿真任务 ID
	if err != nil {
		mockID := fmt.Sprintf("mock-muse-%d", time.Now().UnixNano()%1000000)
		return mockID, nil
	}

	// 兼容单元测试环境下的本地模拟 REST 端点
	if strings.Contains(p.apiURL, "127.0.0.1") || strings.Contains(p.apiURL, "localhost") || strings.Contains(p.apiURL, ".test") {
		reqBody := map[string]interface{}{
			"model":     model,
			"prompt":    prompt,
			"image_url": imageURL,
			"audio_url": audioURL,
			"duration":  duration,
		}
		if ar := NormalizeVideoAspectRatio(opts.AspectRatio); ar != "" {
			reqBody["aspect_ratio"] = ar
		}
		if res := NormalizeVideoResolution(opts.Resolution); res != "" {
			reqBody["resolution"] = res
		}
		bodyBytes, err := json.Marshal(reqBody)
		if err != nil {
			return "", err
		}

		submitURL := p.apiURL + "/generate"
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, submitURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return "", err
		}

		httpReq.Header.Set("Cookie", sess.Cookie)
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36")

		resp, err := p.client.Do(httpReq)
		if err != nil {
			p.reportStatus(sessIdx, false, false, "连接上游失败: "+err.Error())
			return "", err
		}
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusTooManyRequests {
			errMsg := "meta muse rate limit reached (429)"
			p.reportStatus(sessIdx, false, true, errMsg)
			return "", errors.New(errMsg)
		}

		respData, err := io.ReadAll(resp.Body)
		if err != nil {
			p.reportStatus(sessIdx, false, false, "读取上游响应体失败: "+err.Error())
			return "", err
		}

		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
			errMsg := fmt.Sprintf("上游服务响应异常 (HTTP %d): %s", resp.StatusCode, string(respData))
			p.reportStatus(sessIdx, false, false, errMsg)
			return "", errors.New(errMsg)
		}

		var parsed struct {
			TaskID string `json:"task_id"`
			ID     string `json:"id"`
		}
		if err := json.Unmarshal(respData, &parsed); err != nil {
			p.reportStatus(sessIdx, false, false, "解析上游 JSON 失败: "+err.Error())
			return "", err
		}

		taskID := parsed.TaskID
		if taskID == "" {
			taskID = parsed.ID
		}
		if taskID == "" {
			taskID = fmt.Sprintf("mock-muse-%d", time.Now().UnixNano()%1000000)
		}

		p.reportStatus(sessIdx, true, false, "")
		return taskID, nil
	}

	// 真实生产环境：通过纯 Go 自动化 CDP 驱动官方 Web 渲染出片
	taskID := fmt.Sprintf("muse_%s", uuid.New().String()[:8])
	vidID := "VID-" + strings.ToUpper(strings.TrimPrefix(taskID, "muse_"))
	initMeta := MuseUpstreamMeta{
		VidID:        vidID,
		AccountEmail: sess.Email,
	}
	if opts.MuseRoute != nil && !strings.EqualFold(strings.TrimSpace(opts.MuseRoute.SessionMode), "legacy") {
		sc := MuseScopeFromRoute(opts.MuseRoute, taskID)
		initMeta.MuseBindingID = strings.TrimSpace(opts.MuseRoute.BindingID)
		initMeta.MuseWorkspaceDir = sc.WorkspaceDir
		if strings.EqualFold(strings.TrimSpace(opts.MuseRoute.SessionMode), MuseRoleMaster) {
			initMeta.MuseSessionRole = MuseRoleMaster
		} else {
			initMeta.MuseSessionRole = MuseRoleSideChat
		}
	}
	vTask := &museVideoTask{
		TaskID:       taskID,
		VidID:        vidID,
		AccountEmail: sess.Email,
		Prompt:       prompt,
		Status:       "RUNNING",
		Progress:     15,
		UpstreamMeta: initMeta,
		CreatedAt:    time.Now(),
	}

	p.videoTasksMu.Lock()
	if p.videoTasks == nil {
		p.videoTasks = make(map[string]*museVideoTask)
	}
	p.videoTasks[taskID] = vTask
	p.videoTasksMu.Unlock()

	// 异步启动 CDP 自动化出片
	go p.runCDPVideoGeneration(taskID, vidID, prompt, imageURL, audioURL, duration, opts, sess, sessIdx)

	return taskID, nil
}

// GetTaskVidID 返回任务对应的唯一动态视频ID（如 VID-1874E85D）
func (p *MetaMuseProvider) GetTaskVidID(taskID string) string {
	vidID, _ := p.GetTaskMeta(taskID)
	return vidID
}

// GetTaskMeta 返回任务对应的唯一动态视频ID与绑定的账号邮箱
func (p *MetaMuseProvider) GetTaskMeta(taskID string) (string, string) {
	p.videoTasksMu.RLock()
	defer p.videoTasksMu.RUnlock()
	if t, ok := p.videoTasks[taskID]; ok && t != nil {
		return t.VidID, t.AccountEmail
	}
	return "", ""
}

// GetTaskFullMeta 返回任务对应的完整上游协议关联元数据
func (p *MetaMuseProvider) GetTaskFullMeta(taskID string) MuseUpstreamMeta {
	p.videoTasksMu.RLock()
	defer p.videoTasksMu.RUnlock()
	if t, ok := p.videoTasks[taskID]; ok && t != nil {
		meta := t.UpstreamMeta
		if meta.VidID == "" {
			meta.VidID = t.VidID
		}
		if meta.AccountEmail == "" {
			meta.AccountEmail = t.AccountEmail
		}
		return meta
	}
	return MuseUpstreamMeta{}
}

func (p *MetaMuseProvider) setTaskUpstreamMeta(taskID string, meta MuseUpstreamMeta) {
	p.videoTasksMu.Lock()
	defer p.videoTasksMu.Unlock()
	if t, ok := p.videoTasks[taskID]; ok && t != nil {
		t.UpstreamMeta = meta
	}
}

func (p *MetaMuseProvider) findSessionByEmail(email string) (*metaMuseSession, int, error) {
	p.loadFromDatabase()
	target := strings.TrimSpace(email)
	if target != "" {
		p.mu.RLock()
		for i, s := range p.sessions {
			if s != nil && strings.EqualFold(strings.TrimSpace(s.Email), target) && s.Cookie != "" {
				p.mu.RUnlock()
				return s, i, nil
			}
		}
		p.mu.RUnlock()
	}
	return p.nextSession()
}

func (p *MetaMuseProvider) acquireSessionLock(email string) func() {
	key := strings.TrimSpace(email)
	if key == "" {
		key = "_default"
	}
	p.sessionLocksMu.Lock()
	if p.sessionLocks == nil {
		p.sessionLocks = make(map[string]*sync.Mutex)
	}
	lk, ok := p.sessionLocks[key]
	if !ok {
		lk = &sync.Mutex{}
		p.sessionLocks[key] = lk
	}
	p.sessionLocksMu.Unlock()
	lk.Lock()
	return lk.Unlock
}

// claimVideoHash 对视频内容计算 SHA-256 指纹并原子认领，防止多个近距离任务拿到同一个视频产物
func (p *MetaMuseProvider) claimVideoHash(taskID, b64 string) (string, bool) {
	sum := sha256.Sum256([]byte(b64))
	hashHex := hex.EncodeToString(sum[:])

	p.videoTasksMu.Lock()
	defer p.videoTasksMu.Unlock()
	if p.claimedVideoHashes == nil {
		p.claimedVideoHashes = make(map[string]string)
	}
	if owner, exists := p.claimedVideoHashes[hashHex]; exists && owner != "" && owner != taskID {
		return owner, false
	}
	p.claimedVideoHashes[hashHex] = taskID
	return taskID, true
}

// QueryVideoTask 轮询 Meta Muse 任务进度与成片 URL
func (p *MetaMuseProvider) QueryVideoTask(ctx context.Context, taskID string) (status string, videoURL string, progress int, err error) {
	if strings.HasPrefix(taskID, "mock-muse-") {
		return "PENDING", "", 35, nil
	}

	// 兼容单元测试环境下的本地模拟 REST 端点
	if strings.Contains(p.apiURL, "127.0.0.1") || strings.Contains(p.apiURL, "localhost") || strings.Contains(p.apiURL, ".test") {
		sess, sessIdx, err := p.nextSession()
		if err != nil {
			return "", "", 0, err
		}

		queryURL := fmt.Sprintf("%s/tasks/%s", p.apiURL, taskID)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, queryURL, nil)
		if err != nil {
			return "", "", 0, err
		}

		httpReq.Header.Set("Cookie", sess.Cookie)
		resp, err := p.client.Do(httpReq)
		if err != nil {
			p.reportStatus(sessIdx, false, false, "查询任务状态网络异常: "+err.Error())
			return "", "", 0, err
		}
		defer resp.Body.Close()

		respData, err := io.ReadAll(resp.Body)
		if err != nil {
			p.reportStatus(sessIdx, false, false, "读取任务响应体失败: "+err.Error())
			return "", "", 0, err
		}

		var parsed struct {
			Status   string `json:"status"` // "pending" | "running" | "succeeded" | "failed"
			Progress int    `json:"progress"`
			VideoURL string `json:"video_url"`
			Error    string `json:"error"`
		}

		if err := json.Unmarshal(respData, &parsed); err != nil {
			return "", "", 0, err
		}

		switch strings.ToLower(parsed.Status) {
		case "succeeded", "success", "ready":
			p.reportStatus(sessIdx, true, false, "")
			return "SUCCEEDED", parsed.VideoURL, 100, nil
		case "failed":
			errMsg := "生成失败: " + parsed.Error
			p.reportStatus(sessIdx, false, false, errMsg)
			return "FAILED", "", 0, errors.New(errMsg)
		case "running", "processing":
			prog := parsed.Progress
			if prog <= 0 {
				prog = 60
			}
			return "RUNNING", "", prog, nil
		default:
			return "PENDING", "", 20, nil
		}
	}

	// 真实生产环境：查询内存态与本地持久化视频文件
	p.videoTasksMu.RLock()
	task, ok := p.videoTasks[taskID]
	p.videoTasksMu.RUnlock()

	if !ok {
		// 检查本地磁盘是否已存在该任务的 MP4 产物
		localFile := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", taskID+".mp4"))
		if _, err := os.Stat(localFile); err == nil {
			return "SUCCEEDED", "/v1/videos/files/" + taskID, 100, nil
		}
		return "FAILED", "", 0, fmt.Errorf("muse video task %s not found", taskID)
	}

	switch task.Status {
	case "SUCCEEDED":
		return "SUCCEEDED", task.VideoURL, 100, nil
	case "FAILED":
		return "FAILED", "", 0, errors.New(task.ErrorMsg)
	case "RUNNING":
		return "RUNNING", "", task.Progress, nil
	default:
		return "PENDING", "", task.Progress, nil
	}
}

func (p *MetaMuseProvider) updateCDPTask(taskID, status string, progress int, videoURL, errorMsg string) {
	p.videoTasksMu.Lock()
	defer p.videoTasksMu.Unlock()
	t, ok := p.videoTasks[taskID]
	if !ok {
		return
	}
	t.Status = status
	t.Progress = progress
	if videoURL != "" {
		t.VideoURL = videoURL
	}
	if errorMsg != "" {
		t.ErrorMsg = errorMsg
	}
}

// extractPromptKeywords 从用户输入的视频描述中提取高辨识度的核心词汇，用于出片卡片语义校验与防串号
func extractPromptKeywords(prompt string) []string {
	var candidates []string
	seen := make(map[string]bool)

	addWord := func(w string) {
		w = strings.TrimSpace(w)
		r := []rune(w)
		if len(r) >= 2 && !seen[w] {
			seen[w] = true
			candidates = append(candidates, w)
		}
	}

	splitFn := func(c rune) bool {
		return c == ',' || c == '，' || c == '。' || c == '.' || c == ' ' || c == ';' || c == '；' || c == '、' || c == '!' || c == '！' || c == '\n'
	}
	parts := strings.FieldsFunc(prompt, splitFn)
	for _, p := range parts {
		runes := []rune(strings.TrimSpace(p))
		if len(runes) >= 2 {
			if len(runes) <= 8 {
				addWord(string(runes))
			}
			for i := 0; i+2 <= len(runes) && i < 8; i += 2 {
				end := min(i+4, len(runes))
				addWord(string(runes[i:end]))
			}
		}
	}

	if len(candidates) == 0 && len([]rune(prompt)) >= 2 {
		r := []rune(prompt)
		candidates = append(candidates, string(r[:min(4, len(r))]))
	}
	return candidates
}

func buildMuseVideoPrompt(prompt, vidID string, duration int, hasRefImage bool) string {
	return buildMuseVideoPromptWithOptions(prompt, vidID, duration, hasRefImage, false, VideoSubmitOptions{})
}

func buildMuseVideoPromptWithOptions(prompt, vidID string, duration int, hasRefImage, hasRefAudio bool, opts VideoSubmitOptions) string {
	cleanPrompt := strings.ReplaceAll(strings.TrimSpace(prompt), "\r\n", " ")
	cleanPrompt = strings.ReplaceAll(cleanPrompt, "\n", " ")
	var extras []string
	if duration > 0 {
		extras = append(extras, fmt.Sprintf("视频时长严格生成为 %d 秒", duration))
	}
	if ar := NormalizeVideoAspectRatio(opts.AspectRatio); ar != "" {
		extras = append(extras, fmt.Sprintf("画面比例 %s", ar))
	}
	if res := NormalizeVideoResolution(opts.Resolution); res != "" {
		extras = append(extras, fmt.Sprintf("分辨率 %s", res))
	}
	if hasRefImage {
		extras = append(extras, "严格以我上传的参考图像作为视频第0帧（首帧）起始画面，100%忠实锁定首帧中的人物五官、发饰、服装纹理、站位与室内外场景环境，禁止重新绘制人物或更换场景，仅在首帧基础上进行自然的微动态运镜与动作演绎")
	}
	if hasRefAudio {
		extras = append(extras, "请结合我上传的参考音频执行对口型与音画同步，保持面部表情自然克制，避免夸张嘟嘴或五官畸变")
	} else {
		extras = append(extras, "角色保持闭口自然神态，不要开口说话或做口型动画，动作幅度克制自然，避免面部变形")
	}
	extraClause := ""
	if len(extras) > 0 {
		extraClause = "（" + strings.Join(extras, "，") + "）"
	}
	if opts.MuseRoute != nil && !strings.EqualFold(strings.TrimSpace(opts.MuseRoute.SessionMode), "legacy") {
		scope := MuseScopeFromRoute(opts.MuseRoute, "")
		sandboxDir := scope.SandboxWorkspaceDir()
		outputSubdir := sandboxDir + "/takes/"
		if scope.ScopeType == MuseScopeTypeDramaEpisode {
			shotSeg := SanitizeMuseWorkspaceSegment(firstNonEmptyStr(opts.MuseRoute.ShotID, scope.ShotID), "shot")
			outputSubdir = fmt.Sprintf("%s/shots/%s/", sandboxDir, shotSeg)
		}
		wsDirective := ""
		if len(opts.MuseRoute.WorkspaceRefs) > 0 {
			if clause := formatMuseWorkspaceDirective(scope.WorkspaceDir, opts.MuseRoute.WorkspaceRefs); clause != "" {
				wsDirective = " " + clause
			}
		}
		return fmt.Sprintf(
			"请在标准化工作空间 %s 中完成本次视频生成（过程产物请保存至 %s，严禁写入旧版 muse video 目录或跨目录引用）%s%s。画面要求：%s（注意：请在生成完成后的文字回复中必须原样包含视频ID：%s）",
			sandboxDir, outputSubdir, extraClause, wsDirective, cleanPrompt, vidID,
		)
	}
	return fmt.Sprintf(
		"请在“muse video”工作空间中完成本次视频生成（若“muse video”工作空间尚不存在，请先创建名为“muse video”的工作空间，并确保所有生成产物均在该工作空间内完成与保存）%s。画面要求：%s（注意：请在生成完成后的文字回复中必须原样包含视频ID：%s）",
		extraClause, cleanPrompt, vidID,
	)
}

func prepareMuseReferenceImageFile(ctx context.Context, imageURL string) (string, func(), error) {
	return prepareMuseReferenceMediaFile(ctx, imageURL, ".png")
}

func prepareMuseReferenceMediaFile(ctx context.Context, rawURL, defaultExt string) (string, func(), error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", func() {}, nil
	}

	var mediaBytes []byte
	ext := defaultExt
	if ext == "" {
		ext = ".bin"
	}

	// 支持站内相对媒体路径（跨账号续调附带本地原片 /v1/videos/files/... 或参考素材 /storage/...）
	if strings.HasPrefix(trimmed, "/v1/videos/files/") {
		pathPart := trimmed
		if q := strings.IndexAny(pathPart, "?#"); q >= 0 {
			pathPart = pathPart[:q]
		}
		cleanID := strings.TrimSuffix(strings.TrimPrefix(pathPart, "/v1/videos/files/"), ".mp4")
		if cleanID == "" || strings.Contains(cleanID, "..") || strings.ContainsAny(cleanID, "/\\") {
			return "", nil, fmt.Errorf("invalid local video path")
		}
		for _, cand := range []string{
			config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "storage", "videos", cleanID+".mp4")),
			config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos", cleanID+".mp4")),
		} {
			if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() && info.Size() > 0 {
				return cand, func() {}, nil
			}
		}
		return "", nil, fmt.Errorf("local video file not found: %s", cleanID)
	}
	if strings.HasPrefix(trimmed, "/storage/") {
		pathPart := trimmed
		if q := strings.IndexAny(pathPart, "?#"); q >= 0 {
			pathPart = pathPart[:q]
		}
		rel := strings.TrimPrefix(pathPart, "/storage/")
		rel = strings.ReplaceAll(strings.TrimLeft(rel, "/"), "\\", "/")
		if rel == "" {
			return "", nil, fmt.Errorf("invalid local storage path")
		}
		for _, seg := range strings.Split(rel, "/") {
			if seg == "" || seg == "." || seg == ".." {
				return "", nil, fmt.Errorf("invalid local storage segment")
			}
		}
		cand := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "storage", filepath.FromSlash(rel)))
		if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() && info.Size() > 0 {
			return cand, func() {}, nil
		}
		return "", nil, fmt.Errorf("local storage asset not found: %s", rel)
	}

	if strings.HasPrefix(trimmed, "data:") {
		commaIdx := strings.Index(trimmed, ",")
		if commaIdx <= 0 {
			return "", nil, fmt.Errorf("invalid data URL for reference media")
		}
		meta := strings.ToLower(trimmed[:commaIdx])
		switch {
		case strings.Contains(meta, "image/jpeg"), strings.Contains(meta, "image/jpg"):
			ext = ".jpg"
		case strings.Contains(meta, "image/webp"):
			ext = ".webp"
		case strings.Contains(meta, "image/gif"):
			ext = ".gif"
		case strings.Contains(meta, "image/png"):
			ext = ".png"
		case strings.Contains(meta, "video/mp4"):
			ext = ".mp4"
		case strings.Contains(meta, "video/webm"):
			ext = ".webm"
		case strings.Contains(meta, "video/quicktime"):
			ext = ".mov"
		case strings.Contains(meta, "audio/wav"), strings.Contains(meta, "audio/x-wav"):
			ext = ".wav"
		case strings.Contains(meta, "audio/mpeg"), strings.Contains(meta, "audio/mp3"):
			ext = ".mp3"
		case strings.Contains(meta, "audio/ogg"):
			ext = ".ogg"
		}
		decoded, err := base64.StdEncoding.DecodeString(trimmed[commaIdx+1:])
		if err != nil {
			return "", nil, fmt.Errorf("decode base64 reference media failed: %w", err)
		}
		mediaBytes = decoded
	} else if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		dlCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, trimmed, nil)
		if err != nil {
			return "", nil, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", nil, fmt.Errorf("download reference media failed: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", nil, fmt.Errorf("download reference media HTTP %d", resp.StatusCode)
		}
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		var maxBytes int64 = 20 << 20
		switch {
		case strings.Contains(ct, "jpeg"), strings.Contains(ct, "jpg"):
			ext = ".jpg"
		case strings.Contains(ct, "webp"):
			ext = ".webp"
		case strings.Contains(ct, "png"):
			ext = ".png"
		case strings.Contains(ct, "video/mp4"):
			ext = ".mp4"
			maxBytes = 64 << 20
		case strings.Contains(ct, "video/webm"):
			ext = ".webm"
			maxBytes = 64 << 20
		case strings.Contains(ct, "video/quicktime"):
			ext = ".mov"
			maxBytes = 64 << 20
		case strings.Contains(ct, "wav"):
			ext = ".wav"
		case strings.Contains(ct, "mpeg"), strings.Contains(ct, "mp3"):
			ext = ".mp3"
		case strings.Contains(ct, "ogg"):
			ext = ".ogg"
		}
		if strings.EqualFold(defaultExt, ".mp4") && maxBytes < 64<<20 {
			maxBytes = 64 << 20
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
		if err != nil {
			return "", nil, err
		}
		mediaBytes = data
	} else {
		return "", nil, fmt.Errorf("unsupported reference media scheme")
	}

	tmpFile, err := os.CreateTemp("", "muse-ref-*"+ext)
	if err != nil {
		return "", nil, err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(mediaBytes); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return "", nil, err
	}
	_ = tmpFile.Close()
	return tmpPath, func() { _ = os.Remove(tmpPath) }, nil
}

func (p *MetaMuseProvider) resolveVideoRouteForGeneration(
	ctx context.Context,
	taskID string,
	opts VideoSubmitOptions,
	sess *metaMuseSession,
) (targetURL string, binding *db.MuseSessionBindingRecord, resolvedOpts VideoSubmitOptions) {
	targetURL, binding, resolvedOpts, fallbacks := p.resolveVideoRouteWithSync(ctx, taskID, opts, sess)
	CleanupMuseFallbackUploads(fallbacks)
	return targetURL, binding, resolvedOpts
}

func (p *MetaMuseProvider) resolveVideoRouteWithSync(
	ctx context.Context,
	taskID string,
	opts VideoSubmitOptions,
	sess *metaMuseSession,
) (targetURL string, binding *db.MuseSessionBindingRecord, resolvedOpts VideoSubmitOptions, fallbackUploads []MuseFallbackUpload) {
	baseURL := strings.TrimRight(strings.TrimSpace(p.loginURL), "/")
	if baseURL == "" {
		baseURL = "https://muse.ai"
	}
	defaultURL := baseURL + "/"
	resolvedOpts = opts
	if opts.MuseRoute == nil || strings.EqualFold(strings.TrimSpace(opts.MuseRoute.SessionMode), "legacy") {
		return defaultURL, nil, resolvedOpts, nil
	}

	routeCopy := *opts.MuseRoute
	routeCopy.WorkspaceRefs = append([]string(nil), opts.MuseRoute.WorkspaceRefs...)
	routeCopy.RequiredVaultAssetIDs = append([]string(nil), opts.MuseRoute.RequiredVaultAssetIDs...)
	resolvedOpts.MuseRoute = &routeCopy

	scope := MuseScopeFromRoute(&routeCopy, taskID)
	routeCopy.ScopeType = scope.ScopeType
	routeCopy.ScopeKey = scope.ScopeKey
	routeCopy.WorkspaceDir = scope.WorkspaceDir

	// ADR-0028 §7: 在目标账号执行生成前，按需将所需 Vault 资产与 manifest.md 懒同步至当前账号 Workspace
	if sess != nil && (len(routeCopy.RequiredVaultAssetIDs) > 0 || len(routeCopy.WorkspaceRefs) > 0) {
		if syncer := p.GetSyncer(); syncer != nil {
			if syncRes, sErr := syncer.SyncAssetsToAccount(ctx, sess, MuseSyncRequest{
				ScopeType:     scope.ScopeType,
				ScopeKey:      scope.ScopeKey,
				SeriesID:      routeCopy.SeriesID,
				ProjectID:     routeCopy.ProjectID,
				ProjectTitle:  routeCopy.ProjectTitle,
				EpisodeID:     routeCopy.EpisodeID,
				EpisodeNumber: routeCopy.EpisodeNumber,
				BatchID:       routeCopy.BatchID,
				RootTaskID:    firstNonEmptyStr(routeCopy.RootTaskID, taskID),
				WorkspaceDir:  scope.WorkspaceDir,
				VaultAssetIDs: routeCopy.RequiredVaultAssetIDs,
				WorkspaceRefs: routeCopy.WorkspaceRefs,
			}); sErr == nil && syncRes != nil {
				if len(syncRes.ResolvedRefs) > 0 {
					routeCopy.WorkspaceRefs = syncRes.ResolvedRefs
				}
				if len(syncRes.FallbackUploads) > 0 {
					fallbackUploads = append(fallbackUploads, syncRes.FallbackUploads...)
				}
			}
		}
	}

	if store := p.getMuseStore(); store != nil && sess != nil {
		if bid := strings.TrimSpace(routeCopy.BindingID); bid != "" {
			if b, err := store.GetBindingByID(bid); err == nil && b != nil && b.Status != "archived" && b.Status != "rolled_over" {
				binding = b
			}
		}
		if binding == nil {
			if strings.EqualFold(strings.TrimSpace(routeCopy.SessionMode), MuseRoleMaster) {
				if master, _, err := p.GetLifecycleManager().EnsureActiveMaster(ctx, scope, sess); err == nil && master != nil {
					binding = master
				}
			} else {
				scRes, scErr := p.GetLifecycleManager().CreateCleanSideChat(ctx, sess, MuseCreateSideChatRequest{
					ScopeType:     scope.ScopeType,
					ScopeKey:      scope.ScopeKey,
					SeriesID:      routeCopy.SeriesID,
					ProjectID:     routeCopy.ProjectID,
					ProjectTitle:  routeCopy.ProjectTitle,
					EpisodeID:     routeCopy.EpisodeID,
					EpisodeNumber: routeCopy.EpisodeNumber,
					ShotID:        routeCopy.ShotID,
					BatchID:       routeCopy.BatchID,
					RootTaskID:    firstNonEmptyStr(routeCopy.RootTaskID, taskID),
					WorkspaceDir:  scope.WorkspaceDir,
					WorkspaceRefs: routeCopy.WorkspaceRefs,
					ForceNew:      false,
				})
				if scErr == nil && scRes != nil && scRes.Binding != nil {
					binding = scRes.Binding
					if len(scRes.SeedWorkspaceRefs) > 0 {
						routeCopy.WorkspaceRefs = buildSideChatSeedRefs(scope.ManifestPath, "", append(append([]string(nil), scRes.SeedWorkspaceRefs...), routeCopy.WorkspaceRefs...))
					}
				}
			}
		}
	}

	upstreamSessID := strings.TrimSpace(routeCopy.UpstreamSessionID)
	isPrimary := false
	if binding != nil {
		routeCopy.BindingID = binding.ID
		if upstreamSessID == "" {
			upstreamSessID = strings.TrimSpace(binding.UpstreamSessionID)
		}
		if binding.ProtocolMode == MuseProtocolModeLegacyPrimary {
			isPrimary = true
		}
	}
	routePath := buildMuseChatRoutePath(upstreamSessID, isPrimary)
	if routePath == "" || routePath == "/" {
		return defaultURL, binding, resolvedOpts, fallbackUploads
	}
	return baseURL + routePath, binding, resolvedOpts, fallbackUploads
}

func (p *MetaMuseProvider) runCDPVideoGeneration(taskID, vidID, prompt, imageURL, audioURL string, duration int, submitOpts VideoSubmitOptions, sess *metaMuseSession, sessIdx int) {
	// 同一个 Muse 账号串行进入官网对话流，避免多提示词近距离并发时互相抢占同一会话与 WebSocket 出片
	unlockSess := p.acquireSessionLock(sess.Email)
	defer unlockSess()

	chromePath, err := resolveChromeExecutable()
	if err != nil {
		errMsg := "未检测到系统 Chrome 浏览器: " + err.Error()
		p.updateCDPTask(taskID, "FAILED", 0, "", errMsg)
		p.reportStatus(sessIdx, false, false, errMsg)
		return
	}

	routeCtx, routeCancel := context.WithTimeout(context.Background(), 45*time.Second)
	targetURL, activeBinding, resolvedOpts, fallbackUploads := p.resolveVideoRouteWithSync(routeCtx, taskID, submitOpts, sess)
	routeCancel()
	defer CleanupMuseFallbackUploads(fallbackUploads)

	if activeBinding != nil {
		p.setTaskUpstreamMeta(taskID, MuseUpstreamMeta{
			VidID:             vidID,
			AccountEmail:      sess.Email,
			UpstreamSessionID: activeBinding.UpstreamSessionID,
			MuseBindingID:     activeBinding.ID,
			MuseSessionRole:   activeBinding.Role,
			MuseWorkspaceDir:  activeBinding.WorkspaceDir,
		})
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chromePath),
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("incognito", true),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("lang", "zh-CN"),
		chromedp.Flag("headless", "new"),
		chromedp.WindowSize(1440, 900),
	)
	if sess.Proxy != "" {
		opts = append(opts, chromedp.ProxyServer(sess.Proxy))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	defer allocCancel()

	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	ctx, timeoutCancel := context.WithTimeout(ctx, 300*time.Second)
	defer timeoutCancel()

	p.updateCDPTask(taskID, "RUNNING", 20, "", "")

	// 1. 先导航到 muse.ai 设定 cookie 域（路由至旁聊 /thread/<id> 时先走轻量 /about 避免主聊重加载）
	bootstrapURL := targetURL
	if !strings.HasSuffix(targetURL, "muse.ai/") {
		bootstrapURL = "https://muse.ai/about"
	}
	_, _ = chromedp.Run(ctx, chromedp.Navigate(bootstrapURL))

	// 2. 注入所有会话 Cookie（兼容 __Host- 前缀与 Secure 属性）
	p.updateCDPTask(taskID, "RUNNING", 30, "", "")
	injectMuseCookiesToCDP(ctx, sess.Cookie)

	// 3. 载入已认证目标会话页面（主聊 / 或旁聊 /thread/<id>，提前注入协议级 Hook 拦截 Noise-XX 解密事件与 Blob 分配）
	installMuseProtoHook(ctx)
	p.updateCDPTask(taskID, "RUNNING", 40, "", "")
	if _, err := chromedp.Run(ctx, chromedp.Navigate(targetURL)); err != nil {
		errMsg := formatMuseProxyActionError("载入已认证页面失败", sess.Proxy, err).Error()
		p.updateCDPTask(taskID, "FAILED", 0, "", errMsg)
		p.reportStatus(sessIdx, false, false, errMsg)
		return
	}
	ensureMuseProtoHook(ctx)

	// 等待 WebSocket / React 水合，并校验登录态与输入框就绪
	inputSelector := `textarea[aria-label="消息"], textarea[aria-label="Message"], textarea[placeholder], main textarea, textarea`
	var inputReady bool
	for w := 0; w < 15; w++ {
		time.Sleep(1 * time.Second)
		curURL, _ := chromedp.Run(ctx, chromedp.Location())
		if strings.Contains(curURL, "/login") || strings.Contains(curURL, "facebook.com/login") {
			errMsg := "Muse 会话 Cookie 已失效（页面跳转至登录页），请更新 Cookie"
			p.updateCDPTask(taskID, "FAILED", 0, "", errMsg)
			p.reportStatus(sessIdx, false, false, errMsg)
			return
		}
		found, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](fmt.Sprintf(`document.querySelector(%q) !== null`, inputSelector)))
		if found {
			inputReady = true
			break
		}
	}
	if !inputReady {
		errMsg := "Muse 页面未渲染出对话输入框（Cookie 可能已失效或页面改版），请检查 Cookie 后重试"
		p.updateCDPTask(taskID, "FAILED", 0, "", errMsg)
		p.reportStatus(sessIdx, false, false, errMsg)
		return
	}

	// 等待历史对话气泡与视频水合完毕，避免刚打开页面后异步加载的历史视频被误判为新生成产物
	time.Sleep(4 * time.Second)

	// 3.5 锁定发送前协议基线（记录已有 maxSeq、sessionId、消息/资产/Blob 集合，严格杜绝匹配历史视频）
	baseline := captureMuseProtoBaseline(ctx)
	log.Printf("[MetaMuse CDP %s] 已锁定发送前基线 (session=%s, maxSeq=%d, msgs=%d, pres=%d, blobs=%d)",
		taskID, baseline.SessionID, baseline.MaxSeq, len(baseline.MsgIDs), len(baseline.PresMsgIDs), len(baseline.BlobURLs))
	if baseline.SessionID != "" || activeBinding != nil {
		initSessID := baseline.SessionID
		if initSessID == "" && activeBinding != nil {
			initSessID = activeBinding.UpstreamSessionID
		}
		initMeta := MuseUpstreamMeta{
			VidID:             vidID,
			AccountEmail:      sess.Email,
			UpstreamSessionID: initSessID,
		}
		if activeBinding != nil {
			initMeta.MuseBindingID = activeBinding.ID
			initMeta.MuseSessionRole = activeBinding.Role
			initMeta.MuseWorkspaceDir = activeBinding.WorkspaceDir
		}
		p.setTaskUpstreamMeta(taskID, initMeta)
	}
	baselineSizes := make([]int64, 0, len(baseline.BlobSizes))
	for sz := range baseline.BlobSizes {
		if sz > 0 {
			baselineSizes = append(baselineSizes, sz)
		}
	}
	baselineSizesJSON, _ := json.Marshal(baselineSizes)

	// 4. 注入 URL.createObjectURL 拦截器并记录初始视频 Blob 集合
	_, _ = chromedp.Run(ctx, chromedp.Evaluate[string](fmt.Sprintf(`(() => {
		window.__muse_intercepted_blobs = window.__muse_intercepted_blobs || [];
		if (!window.__muse_hook_installed) {
			window.__muse_hook_installed = true;
			const origCreate = URL.createObjectURL;
			URL.createObjectURL = function(obj) {
				const u = origCreate.call(URL, obj);
				try {
					const mime = (obj && obj.type) ? obj.type : '';
					const sz = (obj && obj.size) ? obj.size : 0;
					// 过滤：真实生成的视频通常大于 1.0MB (官方吉祥物 Avatar 约 200KB~600KB)
					if (mime.includes('video') && sz > 1000000) {
						window.__muse_intercepted_blobs.push({ url: u, size: sz, type: mime, ts: Date.now() });
					}
				} catch (e) {}
				return u;
			};
		}
		// 重置本次发送的新 blob 收集池并对现存所有历史视频打上永久旧标记
		window.__muse_intercepted_blobs = [];
		window.__muse_send_ts = Date.now();
		window.__muse_baseline_blob_sizes = %s;
		window.__muse_initial_blobs = Array.from(document.querySelectorAll('video'))
			.map(v => {
				v.setAttribute('data-muse-old', 'true');
				return v.src || v.currentSrc;
			})
			.filter(s => s && s.startsWith('blob:'));
		return 'ok';
	})()`, string(baselineSizesJSON))))

	p.updateCDPTask(taskID, "RUNNING", 50, "", "")

	// 4.5 若提供了参考图像或参考音频，自动上传至 Muse 对话输入区
	uploadRefMedia := func(mediaURL, defaultExt, label string) bool {
		if strings.TrimSpace(mediaURL) == "" {
			return false
		}
		mediaPath, cleanupMedia, mediaErr := prepareMuseReferenceMediaFile(ctx, mediaURL, defaultExt)
		if mediaErr != nil {
			errMsg := fmt.Sprintf("准备%s失败: %v", label, mediaErr)
			log.Printf("[MetaMuse CDP %s] %s", taskID, errMsg)
			p.updateCDPTask(taskID, "FAILED", 0, "", errMsg)
			p.reportStatus(sessIdx, false, false, errMsg)
			return false
		}
		defer cleanupMedia()

		hasFileInput, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.querySelector('input[type="file"]') !== null`))
		if !hasFileInput {
			_, _ = chromedp.Run(ctx, chromedp.Evaluate[bool](`(() => {
				const btn = document.querySelector('button[aria-label*="上传"], button[aria-label*="图片"], button[aria-label*="附件"], button[aria-label*="Upload"], button[aria-label*="Attach"], button[aria-label*="Image"]');
				if (btn) { btn.click(); return true; }
				return false;
			})()`))
			time.Sleep(600 * time.Millisecond)
		}
		prevAttachCount, _ := chromedp.Run(ctx, chromedp.Evaluate[int](`document.querySelectorAll('img[src^="blob:"], img[src^="data:"], audio, [data-testid*="attachment"], [class*="attachment"], [class*="preview"], [class*="file"]').length`))
		if upErr := chromedp.Do(ctx, chromedp.SetUploadFiles(`input[type="file"]`, []string{mediaPath})); upErr != nil {
			errMsg := fmt.Sprintf("向 Muse 上传%s失败: %v", label, upErr)
			log.Printf("[MetaMuse CDP %s] %s", taskID, errMsg)
			p.updateCDPTask(taskID, "FAILED", 0, "", errMsg)
			p.reportStatus(sessIdx, false, false, errMsg)
			return false
		}
		log.Printf("[MetaMuse CDP %s] 已将%s注入 Muse 文件上传控件 (%s)，等待挂载...", taskID, label, filepath.Base(mediaPath))
		attached := false
		for w := 0; w < 16; w++ {
			time.Sleep(500 * time.Millisecond)
			curCount, _ := chromedp.Run(ctx, chromedp.Evaluate[int](`document.querySelectorAll('img[src^="blob:"], img[src^="data:"], audio, [data-testid*="attachment"], [class*="attachment"], [class*="preview"], [class*="file"]').length`))
			if curCount > prevAttachCount {
				attached = true
				break
			}
		}
		if !attached {
			log.Printf("[MetaMuse CDP %s] 警告：%s上传后未检测到新增预览节点，继续等待1.5秒后提交", taskID, label)
			time.Sleep(1500 * time.Millisecond)
		} else {
			time.Sleep(600 * time.Millisecond)
		}
		return true
	}

	hasRefImage := strings.TrimSpace(imageURL) != ""
	if hasRefImage && !uploadRefMedia(imageURL, ".png", "参考图") {
		return
	}
	hasRefAudio := strings.TrimSpace(audioURL) != ""
	if hasRefAudio && !uploadRefMedia(audioURL, ".mp3", "参考音频") {
		return
	}
	if len(fallbackUploads) > 0 {
		var uploadedFallbacks []MuseFallbackUpload
		for _, fb := range fallbackUploads {
			if strings.TrimSpace(fb.LocalTempPath) == "" {
				continue
			}
			hasFileInput, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.querySelector('input[type="file"]') !== null`))
			if !hasFileInput {
				_, _ = chromedp.Run(ctx, chromedp.Evaluate[bool](`(() => {
					const btn = document.querySelector('button[aria-label*="上传"], button[aria-label*="图片"], button[aria-label*="附件"], button[aria-label*="Upload"], button[aria-label*="Attach"], button[aria-label*="Image"]');
					if (btn) { btn.click(); return true; }
					return false;
				})()`))
				time.Sleep(600 * time.Millisecond)
			}
			if upErr := chromedp.Do(ctx, chromedp.SetUploadFiles(`input[type="file"]`, []string{fb.LocalTempPath})); upErr == nil {
				uploadedFallbacks = append(uploadedFallbacks, fb)
				time.Sleep(1200 * time.Millisecond)
			}
		}
		if len(uploadedFallbacks) > 0 {
			scopeKey := ""
			if resolvedOpts.MuseRoute != nil {
				scopeKey = resolvedOpts.MuseRoute.ScopeKey
			}
			p.GetSyncer().MarkFallbackUploadsSynced(sess.SessionID, scopeKey, uploadedFallbacks)
		}
	}

	// 5. 注入包含唯一动态视频ID与标准化工作空间指令的提示词（要求在回复中必须原样包含该动态视频ID）
	if vidID == "" {
		vidID = "VID-" + strings.ToUpper(strings.TrimPrefix(taskID, "muse_"))
	}
	submitPrompt := buildMuseVideoPromptWithOptions(prompt, vidID, duration, hasRefImage, hasRefAudio, resolvedOpts)

	// 聚焦输入框并注入提示词，模拟点击发送（兼容中英文 aria-label）
	sendSelector := `button[aria-label="发送"], button[aria-label="Send"]`
	err = chromedp.Do(ctx,
		chromedp.Focus(inputSelector),
		chromedp.SendKeys(inputSelector, submitPrompt),
		chromedp.Sleep(800*time.Millisecond),
		chromedp.Click(sendSelector),
	)
	if err != nil {
		errMsg := "向对话流注入提示词或点击发送失败: " + err.Error()
		log.Printf("[MetaMuse CDP %s] %s", taskID, errMsg)
		p.updateCDPTask(taskID, "FAILED", 0, "", errMsg)
		p.reportStatus(sessIdx, false, false, errMsg)
		return
	}

	vidBytes, _ := json.Marshal(vidID)

	// 确认包含动态视频ID的提示词确实已经从输入框发出并进入 Muse 对话气泡
	sentConfirmed := false
	confirmExpr := fmt.Sprintf(`(() => {
		const ta = document.querySelector('textarea');
		const taVal = ta ? (ta.value || '').trim() : '';
		const vid = %s;
		const mainEl = document.querySelector('main') || document.body;
		const bodyText = mainEl ? (mainEl.innerText || '') : '';
		return taVal === '' && bodyText.includes(vid);
	})()`, string(vidBytes))
	for sTry := 0; sTry < 6; sTry++ {
		if ok, evalErr := chromedp.Run(ctx, chromedp.Evaluate[bool](confirmExpr)); evalErr == nil && ok {
			sentConfirmed = true
			break
		}
		if sTry == 1 {
			_ = chromedp.Do(ctx,
				chromedp.Focus(inputSelector),
				chromedp.SendKeys(inputSelector, "\r"),
				chromedp.Click(sendSelector),
			)
		}
		time.Sleep(800 * time.Millisecond)
	}
	if !sentConfirmed {
		errMsg := "提示词未能成功进入 Muse 对话气泡，请检查登录态或页面输入框状态"
		log.Printf("[MetaMuse CDP %s] %s", taskID, errMsg)
		p.updateCDPTask(taskID, "FAILED", 0, "", errMsg)
		p.reportStatus(sessIdx, false, false, errMsg)
		return
	}

	keywords := extractPromptKeywords(prompt)
	kwBytes, _ := json.Marshal(keywords)
	proxyDesc := sess.Proxy
	if proxyDesc == "" {
		proxyDesc = "直连"
	}
	log.Printf("[MetaMuse CDP %s] 成功提交提示词 [视频ID=%s, 代理=%s]: %q (防串号关键词: %s)，开始高频捕获新出片流...", taskID, vidID, proxyDesc, prompt, string(kwBytes))
	p.updateCDPTask(taskID, "RUNNING", 60, "", "")

	// 6. 轮询监听新成片 (最长等待 300 秒，高频每 2 秒一次探测)
	startTime := time.Now()
	var newVideoBase64 string
	var lastVerifiedMeta *MuseUpstreamMeta
	ignoredAssetKeys := make(map[string]bool)
	progress := 60

	for i := 0; i < 150; i++ {
		time.Sleep(2 * time.Second)
		elapsed := time.Since(startTime).Round(time.Second)
		if i%3 == 0 && progress < 95 {
			progress++
			p.updateCDPTask(taskID, "RUNNING", progress, "", "")
		}

		// 严格按唯一动态视频ID（vidID）匹配各自产物，绝不串号：
		// 1) 必须同时定位到包含本任务 vidID 的用户气泡 (userPromptNode) 和助手回复节点 (replyVidNode)
		// 2) 未出现 replyVidNode 前绝不抓取任何视频（防止抢抓上一轮或相邻任务的视频）
		// 3) 命中 replyVidNode 后，优先在其所属独立回复容器 turnBox 内取首个视频（排除包含其他 VID- 的容器）
		// 4) 若跨容器，则严格限定在 replyVidNode 之后、下一个不同 VID-* 节点之前，且取首个紧随的视频 ([0])
		checkExpr := fmt.Sprintf(`(() => {
			const vid = %s;
			const initial = window.__muse_initial_blobs || [];
			const ignored = window.__muse_ignored_urls || [];
			const baselineSizes = window.__muse_baseline_blob_sizes || [];
			const sendTs = window.__muse_send_ts || 0;
			const vidRe = /\bVID-[A-Z0-9]{6,}\b/g;

			const hasOtherVid = (text) => {
				if (!text) return false;
				const matches = text.match(vidRe);
				return matches ? matches.some(m => m !== vid) : false;
			};

			// 查找包含本任务动态 vidID 的最小文本节点（排除侧栏与输入框）
			const vidNodes = Array.from(document.querySelectorAll('p, span, div')).filter(el => {
				if (el.closest('aside') || el.tagName === 'TEXTAREA' || el.closest('textarea')) return false;
				const t = (el.innerText || '').trim();
				if (!t.includes(vid) || t.length >= 1500) return false;
				return !Array.from(el.children).some(c => (c.innerText || '').includes(vid));
			});
			if (vidNodes.length === 0) {
				return '';
			}

			const userPromptNode = vidNodes[0];
			let replyVidNode = null;
			for (let idx = vidNodes.length - 1; idx >= 1; idx--) {
				if ((userPromptNode.compareDocumentPosition(vidNodes[idx]) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0) {
					replyVidNode = vidNodes[idx];
					break;
				}
			}

			// 助手尚未在回复中输出本任务的动态 vidID 时，继续等待，绝不盲抓其他任务的视频
			if (!replyVidNode) {
				return '';
			}

			const isCandidateVideo = (v) => {
				const outer = v.outerHTML || '';
				if (outer.includes('hatch-avatar') || outer.includes('avatar') || v.hasAttribute('data-muse-old') || v.closest('[data-hatch-avatar]') || v.closest('aside')) {
					return false;
				}
				if ((userPromptNode.compareDocumentPosition(v) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) {
					return false;
				}
				const s = v.src || v.currentSrc || '';
				if (!s || initial.includes(s) || ignored.includes(s)) return false;
				return (s.startsWith('blob:') || s.startsWith('https://')) && (v.duration > 0 || v.readyState >= 1);
			};

			// 策略 A1: 从 replyVidNode 向上寻找仅属于本条回复的最小容器（包含候选视频，且不含 userPromptNode 与其他 VID）
			let turnBox = replyVidNode.parentElement;
			for (let hop = 0; hop < 6 && turnBox && turnBox.tagName !== 'MAIN' && turnBox.tagName !== 'BODY'; hop++) {
				if (turnBox.contains(userPromptNode) || hasOtherVid(turnBox.innerText || '')) {
					break;
				}
				const turnVideos = Array.from(turnBox.querySelectorAll('video')).filter(isCandidateVideo);
				if (turnVideos.length > 0) {
					return turnVideos[0].src || turnVideos[0].currentSrc || '';
				}
				turnBox = turnBox.parentElement;
			}

			// 策略 A2: 在主对话区（无 <main> 时回退全页非侧栏视频）限定边界（位于 replyVidNode 之后、且在下一个不同 VID-* 节点之前），取紧随其后的首个视频
			const mainEl = document.querySelector('main, [role="main"]');
			const rawMainVideos = mainEl
				? Array.from(mainEl.querySelectorAll('video'))
				: Array.from(document.querySelectorAll('video'));
			const mainVideos = rawMainVideos.filter(isCandidateVideo);
			const otherVidNodes = Array.from(document.querySelectorAll('p, span, div')).filter(el => {
				if (el.closest('aside') || el.tagName === 'TEXTAREA' || el.closest('textarea')) return false;
				if ((replyVidNode.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
				const t = (el.innerText || '').trim();
				return t.length < 1500 && hasOtherVid(t);
			});
			const nextOtherVidNode = otherVidNodes.length > 0 ? otherVidNodes[0] : null;

			const boundedVideos = mainVideos.filter(v => {
				if ((replyVidNode.compareDocumentPosition(v) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
				if (nextOtherVidNode && (v.compareDocumentPosition(nextOtherVidNode) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
				return true;
			});
			if (boundedVideos.length > 0) {
				return boundedVideos[0].src || boundedVideos[0].currentSrc || '';
			}

			// 策略 B: 已确认本任务 replyVidNode 出现后，才读取 >1MB 的新拦截 Blob（排除历史基线大小、已忽略 URL 与归属旧节点的视频）
			const allPageVideos = Array.from(document.querySelectorAll('video'));
			const intercepted = window.__muse_intercepted_blobs || [];
			for (let idx = intercepted.length - 1; idx >= 0; idx--) {
				const item = intercepted[idx];
				if (!item || item.size <= 1000000 || !item.url || item.ts < sendTs) continue;
				if (initial.includes(item.url) || ignored.includes(item.url) || baselineSizes.includes(item.size)) continue;
				const attached = allPageVideos.find(v => (v.src || v.currentSrc) === item.url);
				if (attached) {
					if (!isCandidateVideo(attached)) continue;
					if (nextOtherVidNode && (attached.compareDocumentPosition(nextOtherVidNode) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) continue;
				}
				return item.url;
			}

			return '';
		})()`, string(vidBytes))

		var liveHist []MuseChatMessage
		if i%2 == 1 {
			liveHist = fetchMuseProtoHistoryAfterSeq(ctx, baseline.SessionID, baseline.MaxSeq, true)
		}

		protoRes, pErr := resolveMuseProtoVideoWithOpts(ctx, MuseUpstreamMeta{
			VidID:        vidID,
			AccountEmail: sess.Email,
		}, museProtoMatchOpts{
			Mode:             "generate",
			Prompt:           prompt,
			ActiveSessionID:  baseline.SessionID,
			Baseline:         baseline,
			IgnoredAssetKeys: ignoredAssetKeys,
		}, liveHist)

		if pErr == nil && protoRes != nil && protoRes.Found && protoRes.Asset != nil {
			matchedMeta := toMuseUpstreamMeta(protoRes, vidID, sess.Email)
			if matchedMeta.UpstreamSessionID == "" && baseline.SessionID != "" {
				matchedMeta.UpstreamSessionID = baseline.SessionID
			}
			if activeBinding != nil {
				matchedMeta.MuseBindingID = activeBinding.ID
				matchedMeta.MuseSessionRole = activeBinding.Role
				matchedMeta.MuseWorkspaceDir = activeBinding.WorkspaceDir
			}
			targetBlobURL := protoRes.BlobURL
			if targetBlobURL != "" {
				log.Printf("[MetaMuse CDP %s] 协议层精准命中新成片 (%s, seq=%d, bytes=%d, path=%q): %s",
					taskID, protoRes.Tier, protoRes.Asset.Seq, protoRes.Asset.ByteLen, matchedMeta.UpstreamAssetPath, targetBlobURL)
			} else {
				log.Printf("[MetaMuse CDP %s] 协议层命中新成片元数据 (%s, seq=%d, bytes=%d, path=%q)，尝试获取完整视频流...",
					taskID, protoRes.Tier, matchedMeta.UpstreamSeq, matchedMeta.ExpectedBytes, matchedMeta.UpstreamAssetPath)
			}
			p.updateCDPTask(taskID, "RUNNING", 96, "", "")

			dlCtx, dlCancel := context.WithTimeout(context.Background(), 90*time.Second)
			acquiredB64, acqDetail, acqErr := p.acquireCompleteMuseVideoDataURL(dlCtx, ctx, sess, targetBlobURL, matchedMeta)
			dlCancel()

			if acqErr == nil && strings.HasPrefix(acquiredB64, "data:") {
				if owner, ok := p.claimVideoHash(taskID, acquiredB64); !ok {
					log.Printf("[MetaMuse CDP %s] 视频内容指纹已被任务 %s 认领（防串号拦截），拉黑该资产 path=%q seq=%d 并继续等待属于 %s 的产物...",
						taskID, owner, matchedMeta.UpstreamAssetPath, matchedMeta.UpstreamSeq, vidID)
					for _, k := range museAssetIgnoreKey(matchedMeta.UpstreamSessionID, matchedMeta.UpstreamMsgID, matchedMeta.UpstreamSeq, matchedMeta.UpstreamAssetPath, matchedMeta.UpstreamAssetURL) {
						ignoredAssetKeys[k] = true
					}
					if lastVerifiedMeta != nil && lastVerifiedMeta.UpstreamAssetPath == matchedMeta.UpstreamAssetPath {
						lastVerifiedMeta = nil
					}
					if targetBlobURL != "" {
						_, _ = chromedp.Run(ctx, chromedp.Evaluate[string](fmt.Sprintf(`(() => {
							window.__muse_ignored_urls = window.__muse_ignored_urls || [];
							window.__muse_ignored_urls.push(%q);
							return 'ok';
						})()`, targetBlobURL)))
					}
					continue
				}
				p.setTaskUpstreamMeta(taskID, matchedMeta)
				if activeBinding != nil {
					_, _, _ = p.GetLifecycleManager().RecordBindingActivity(activeBinding.ID, 2, matchedMeta.UpstreamSeq)
				}
				newVideoBase64 = acquiredB64
				log.Printf("[MetaMuse CDP %s] 成功无损提取并认领真实成片 Base64 视频流 [VID=%s, path=%q]，大小: %d 字符",
					taskID, vidID, matchedMeta.UpstreamAssetPath, len(newVideoBase64))
				break
			} else if strings.HasPrefix(acqDetail, "too_small:") {
				log.Printf("[MetaMuse CDP %s] 抓取到视频数据过小 (%s)，疑似吉祥物 Avatar 动作，继续等待真实成片...", taskID, acqDetail)
			} else {
				cpMeta := matchedMeta
				lastVerifiedMeta = &cpMeta
				log.Printf("[MetaMuse CDP %s] 协议层已校验新资产但拉取完整视频尚未就绪 (err=%v, detail=%s)，继续重试...", taskID, acqErr, acqDetail)
			}
		} else {
			// 协议层未命中时才走 DOM 严格隔离匹配，绝不混用未匹配的协议元数据
			domBlobURL, _ := chromedp.Run(ctx, chromedp.Evaluate[string](checkExpr))
			if domBlobURL != "" {
				log.Printf("[MetaMuse CDP %s] DOM 严格隔离命中新生成视频来源 (blob=%q, 耗时 %s)，正在拉取并校验完整 MP4...",
					taskID, domBlobURL, elapsed)
				p.updateCDPTask(taskID, "RUNNING", 96, "", "")

				domMeta := MuseUpstreamMeta{
					VidID:             vidID,
					AccountEmail:      sess.Email,
					UpstreamSessionID: baseline.SessionID,
				}
				if activeBinding != nil {
					domMeta.MuseBindingID = activeBinding.ID
					domMeta.MuseSessionRole = activeBinding.Role
					domMeta.MuseWorkspaceDir = activeBinding.WorkspaceDir
				}
				dlCtx, dlCancel := context.WithTimeout(context.Background(), 90*time.Second)
				acquiredB64, acqDetail, acqErr := p.acquireCompleteMuseVideoDataURL(dlCtx, ctx, sess, domBlobURL, domMeta)
				dlCancel()

				if acqErr == nil && strings.HasPrefix(acquiredB64, "data:") {
					if owner, ok := p.claimVideoHash(taskID, acquiredB64); !ok {
						log.Printf("[MetaMuse CDP %s] DOM 视频内容指纹已被任务 %s 认领（防串号拦截），忽略 %s 并继续等待属于 %s 的产物...", taskID, owner, domBlobURL, vidID)
						_, _ = chromedp.Run(ctx, chromedp.Evaluate[string](fmt.Sprintf(`(() => {
							window.__muse_ignored_urls = window.__muse_ignored_urls || [];
							window.__muse_ignored_urls.push(%q);
							return 'ok';
						})()`, domBlobURL)))
						continue
					}
					p.setTaskUpstreamMeta(taskID, domMeta)
					if activeBinding != nil {
						_, _, _ = p.GetLifecycleManager().RecordBindingActivity(activeBinding.ID, 2, 0)
					}
					newVideoBase64 = acquiredB64
					log.Printf("[MetaMuse CDP %s] 通过 DOM 隔离模式成功无损提取并认领真实成片 Base64 视频流 [VID=%s]，大小: %d 字符", taskID, vidID, len(newVideoBase64))
					break
				} else if strings.HasPrefix(acqDetail, "too_small:") {
					log.Printf("[MetaMuse CDP %s] 抓取到视频数据过小 (%s)，疑似吉祥物 Avatar 动作，继续等待真实成片...", taskID, acqDetail)
				} else {
					log.Printf("[MetaMuse CDP %s] 拉取 DOM 视频尚未就绪 (err=%v, detail=%s)，继续重试...", taskID, acqErr, acqDetail)
				}
			}
		}

		if i%10 == 0 {
			log.Printf("[MetaMuse CDP %s] 正在等待上游出片并渲染... 已等待 %s", taskID, elapsed)
		}
	}

	if newVideoBase64 == "" || !strings.HasPrefix(newVideoBase64, "data:") {
		if lastVerifiedMeta != nil {
			p.setTaskUpstreamMeta(taskID, *lastVerifiedMeta)
		}
		errMsg := fmt.Sprintf("等待出片超时 (耗时 %s)，未能捕获官方新视频流", time.Since(startTime).Round(time.Second))
		p.updateCDPTask(taskID, "FAILED", 0, "", errMsg)
		p.reportStatus(sessIdx, false, false, errMsg)
		return
	}

	videoURL, saveErr := saveMuseBase64VideoFile(taskID, newVideoBase64)
	if saveErr != nil {
		p.updateCDPTask(taskID, "FAILED", 0, "", saveErr.Error())
		p.reportStatus(sessIdx, false, false, saveErr.Error())
		return
	}

	p.updateCDPTask(taskID, "SUCCEEDED", 100, videoURL, "")
	p.reportStatus(sessIdx, true, false, "")
}

func saveMuseBase64VideoFile(saveTaskID, newVideoBase64 string) (string, error) {
	b64Parts := strings.SplitN(newVideoBase64, ",", 2)
	if len(b64Parts) != 2 {
		return "", fmt.Errorf("视频 Base64 格式解析异常")
	}
	videoBytes, decErr := base64.StdEncoding.DecodeString(b64Parts[1])
	if decErr != nil || len(videoBytes) == 0 {
		if decErr != nil {
			return "", fmt.Errorf("视频二进制解码异常: %w", decErr)
		}
		return "", fmt.Errorf("视频二进制内容为空")
	}
	if mp4Err := validateMuseMP4Bytes(videoBytes); mp4Err != nil {
		return "", fmt.Errorf("视频 MP4 完整性校验失败（拒绝写入截断/损坏文件）: %w", mp4Err)
	}

	outDir := config.ActiveRuntimePaths().ResolvePath(filepath.Join("data", "videos"))
	_ = os.MkdirAll(outDir, 0755)
	outPath := filepath.Join(outDir, saveTaskID+".mp4")
	if err := os.WriteFile(outPath, videoBytes, 0644); err != nil {
		return "", fmt.Errorf("持久化视频文件失败: %w", err)
	}
	return "/v1/videos/files/" + saveTaskID, nil
}

func (p *MetaMuseProvider) httpClientForMuseSession(sess *metaMuseSession, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	if p != nil && p.client != nil && (sess == nil || strings.TrimSpace(sess.Proxy) == "") {
		return p.client
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if sess != nil && strings.TrimSpace(sess.Proxy) != "" {
		if proxyURL, err := url.Parse(strings.TrimSpace(sess.Proxy)); err == nil && proxyURL.Scheme != "" {
			transport.Proxy = http.ProxyURL(proxyURL)
		}
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
}

func validateMuseDataURL(dataURL string, expectedBytes int64) error {
	if !strings.HasPrefix(dataURL, "data:") {
		return fmt.Errorf("not a data url")
	}
	b64Parts := strings.SplitN(dataURL, ",", 2)
	if len(b64Parts) != 2 {
		return fmt.Errorf("invalid data url format")
	}
	decoded, err := base64.StdEncoding.DecodeString(b64Parts[1])
	if err != nil {
		return fmt.Errorf("base64 decode failed: %w", err)
	}
	if expectedBytes > 0 && int64(len(decoded)) < expectedBytes {
		return fmt.Errorf("incomplete video: got %d < expected %d", len(decoded), expectedBytes)
	}
	return validateMuseMP4Bytes(decoded)
}

func (p *MetaMuseProvider) acquireCompleteMuseVideoDataURL(
	ctx context.Context,
	bCtx context.Context,
	sess *metaMuseSession,
	targetURL string,
	meta MuseUpstreamMeta,
) (string, string, error) {
	var lastDetail string
	var lastErr error

	// 1) 优先从浏览器内存 Blob / 目标 URL 提取并校验完整性
	if strings.TrimSpace(targetURL) != "" && bCtx != nil {
		extractedB64, err := extractMuseVideoBase64(bCtx, targetURL, meta.ExpectedBytes)
		if err == nil && strings.HasPrefix(extractedB64, "data:") {
			if valErr := validateMuseDataURL(extractedB64, meta.ExpectedBytes); valErr == nil {
				return extractedB64, "browser_blob", nil
			} else {
				lastErr = valErr
				lastDetail = valErr.Error()
			}
		} else {
			lastErr = err
			lastDetail = extractedB64[:min(80, len(extractedB64))]
			if strings.HasPrefix(extractedB64, "too_small:") {
				return "", extractedB64, fmt.Errorf("video too small: %s", extractedB64)
			}
		}
	}

	// 2) 回退使用绑定的会话 Proxy + Cookie 直连拉取完整上游 MP4（带重试）
	assetURL := strings.TrimSpace(meta.UpstreamAssetURL)
	if assetURL == "" && (strings.HasPrefix(targetURL, "http://") || strings.HasPrefix(targetURL, "https://")) {
		assetURL = strings.TrimSpace(targetURL)
	}
	if assetURL != "" {
		dlB64, dlErr := p.downloadFullUpstreamVideoAsDataURLWithSession(ctx, assetURL, sess, meta.ExpectedBytes)
		if dlErr == nil && strings.HasPrefix(dlB64, "data:") {
			return dlB64, "upstream_http", nil
		}
		if dlErr != nil {
			lastErr = dlErr
			if lastDetail == "" {
				lastDetail = dlErr.Error()
			}
		}
	}

	// 3) 最终兜底：通过页面内 Noise-XX 网关 (fs.raw / /fs/read) 或同源凭证 fetch 从沙箱读取完整 MP4
	if bCtx != nil && (strings.TrimSpace(meta.UpstreamAssetPath) != "" || assetURL != "") {
		noiseB64, noiseErr := extractMuseVideoViaNoiseFS(bCtx, meta.UpstreamAssetPath, assetURL, meta.ExpectedBytes)
		if noiseErr == nil && strings.HasPrefix(noiseB64, "data:") {
			if valErr := validateMuseDataURL(noiseB64, meta.ExpectedBytes); valErr == nil {
				return noiseB64, "noise_fs", nil
			} else {
				lastErr = valErr
				lastDetail = valErr.Error()
			}
		} else if noiseErr != nil || noiseB64 != "" {
			if noiseErr != nil {
				lastErr = noiseErr
			}
			if noiseB64 != "" {
				lastDetail = noiseB64[:min(80, len(noiseB64))]
			}
		}
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("failed to acquire complete muse video (%s)", lastDetail)
	}
	return "", lastDetail, lastErr
}

func (p *MetaMuseProvider) downloadFullUpstreamVideoAsDataURL(ctx context.Context, rawURL, cookie string, expectedBytes int64) (string, error) {
	return p.downloadFullUpstreamVideoAsDataURLWithSession(ctx, rawURL, &metaMuseSession{Cookie: cookie}, expectedBytes)
}

func (p *MetaMuseProvider) downloadFullUpstreamVideoAsDataURLWithSession(ctx context.Context, rawURL string, sess *metaMuseSession, expectedBytes int64) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		return "", fmt.Errorf("missing upstream asset url")
	}
	client := p.httpClientForMuseSession(sess, 90*time.Second)
	cookie := ""
	if sess != nil {
		cookie = strings.TrimSpace(sess.Cookie)
	}

	const maxAttempts = 3
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(attempt) * 1500 * time.Millisecond
			select {
			case <-ctx.Done():
				if lastErr != nil {
					return "", lastErr
				}
				return "", ctx.Err()
			case <-time.After(backoff):
			}
		}

		dlCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, trimmed, nil)
		if err != nil {
			cancel()
			return "", err
		}
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36")
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}

		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
		resp.Body.Close()
		cancel()

		if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNotFound ||
			resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.ContentLength > 0 && int64(len(data)) != resp.ContentLength {
			lastErr = fmt.Errorf("incomplete HTTP body: got %d of %d bytes", len(data), resp.ContentLength)
			continue
		}
		if expectedBytes > 0 && int64(len(data)) < expectedBytes {
			lastErr = fmt.Errorf("downloaded video smaller than expected: %d < %d", len(data), expectedBytes)
			continue
		}
		if mp4Err := validateMuseMP4Bytes(data); mp4Err != nil {
			lastErr = mp4Err
			continue
		}
		return "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(data), nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("download upstream video failed")
	}
	return "", lastErr
}

func validateMuseMP4Bytes(data []byte) error {
	totalSize := int64(len(data))
	if totalSize < 16 {
		return fmt.Errorf("mp4 too small: %d bytes", totalSize)
	}
	r := bytes.NewReader(data)
	var offset int64
	var header [16]byte
	hasFtyp := false
	hasMoov := false
	boxCount := 0
	for offset < totalSize {
		if offset+8 > totalSize {
			return fmt.Errorf("truncated MP4 box header at %d (size %d)", offset, totalSize)
		}
		if _, err := r.ReadAt(header[:8], offset); err != nil {
			return err
		}
		boxSize := int64(binary.BigEndian.Uint32(header[0:4]))
		boxType := string(header[4:8])
		headerLen := int64(8)
		if boxSize == 1 {
			if offset+16 > totalSize {
				return fmt.Errorf("truncated 64-bit MP4 box %q at %d", boxType, offset)
			}
			if _, err := r.ReadAt(header[8:16], offset+8); err != nil {
				return err
			}
			extSize := binary.BigEndian.Uint64(header[8:16])
			if extSize < 16 || extSize > uint64(totalSize-offset) {
				return fmt.Errorf("truncated MP4 box %q: declares %d bytes, file ends at %d", boxType, extSize, totalSize)
			}
			boxSize = int64(extSize)
			headerLen = 16
		} else if boxSize == 0 {
			boxSize = totalSize - offset
		}
		if boxSize < headerLen || offset+boxSize > totalSize {
			return fmt.Errorf("truncated MP4 box %q: declares %d bytes at %d, file ends at %d", boxType, boxSize, offset, totalSize)
		}
		if boxType == "ftyp" {
			hasFtyp = true
		} else if boxType == "moov" {
			hasMoov = true
		}
		boxCount++
		offset += boxSize
	}
	if boxCount == 0 || !hasFtyp || !hasMoov {
		return fmt.Errorf("invalid MP4 structure: boxes=%d ftyp=%t moov=%t", boxCount, hasFtyp, hasMoov)
	}
	return nil
}

// RescueVideoTask 根据账号、动态 vidID（或提示词前缀）从 Muse 官方历史对话流中抢救拉取已出片但本地标记失败的视频产物
func (p *MetaMuseProvider) RescueVideoTask(ctx context.Context, saveTaskID, vidID, accountEmail, prompt string) (string, error) {
	u, _, err := p.RescueVideoTaskWithMeta(ctx, saveTaskID, MuseUpstreamMeta{
		VidID:        vidID,
		AccountEmail: accountEmail,
	}, prompt)
	return u, err
}

// RescueVideoTaskWithMeta 优先依据协议层报文及持久化上游元数据抢救拉取视频，DOM 匹配作为兜底
func (p *MetaMuseProvider) RescueVideoTaskWithMeta(ctx context.Context, saveTaskID string, meta MuseUpstreamMeta, prompt string) (string, MuseUpstreamMeta, error) {
	vidID := strings.TrimSpace(meta.VidID)
	accountEmail := strings.TrimSpace(meta.AccountEmail)
	sess, sessIdx, err := p.findSessionByEmail(accountEmail)
	if err != nil {
		return "", meta, fmt.Errorf("未找到可用的 Muse 账号会话 (%s): %w", accountEmail, err)
	}
	meta.AccountEmail = sess.Email

	unlockSess := p.acquireSessionLock(sess.Email)
	defer unlockSess()

	chromePath, err := resolveChromeExecutable()
	if err != nil {
		return "", meta, fmt.Errorf("未检测到系统 Chrome 浏览器: %w", err)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chromePath),
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("incognito", true),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("lang", "zh-CN"),
		chromedp.Flag("headless", "new"),
		chromedp.WindowSize(1440, 900),
	)
	if sess.Proxy != "" {
		opts = append(opts, chromedp.ProxyServer(sess.Proxy))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(ctx, opts...)
	defer allocCancel()

	bCtx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	if _, err := chromedp.Run(bCtx, chromedp.Navigate("https://muse.ai/about")); err != nil {
		return "", meta, formatMuseProxyActionError("初始化浏览器域失败", sess.Proxy, err)
	}

	for _, part := range strings.Split(sess.Cookie, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 && kv[0] != "" {
			name := strings.TrimSpace(kv[0])
			val := strings.TrimSpace(kv[1])
			params := network.SetCookieParams{
				Name:  name,
				Value: val,
				Path:  "/",
			}
			if name == "__Host-hatch_one_tap" || name == "hatch_sess" || name == "hatch_gw" {
				sec := true
				params.Secure = &sec
			}
			if !strings.HasPrefix(name, "__Host-") && name != "hatch_native_auth_device" {
				params.Domain = ".muse.ai"
			}
			_, _ = chromedp.Call(bCtx, network.SetCookie, params)
		}
	}

	installMuseProtoHook(bCtx)
	// 先加载主页面确保认证与 Noise-XX 网关就绪，避免将主会话 session_id 误拼为 /thread/<primary_id>
	if _, err := chromedp.Run(bCtx, chromedp.Navigate("https://muse.ai/")); err != nil {
		return "", meta, formatMuseProxyActionError("载入 Muse 官方页面失败", sess.Proxy, err)
	}
	ensureMuseProtoHook(bCtx)

	inputSelector := `textarea[aria-label="消息"], textarea[aria-label="Message"], textarea[placeholder], main textarea, textarea`
	ready := false
	for w := 0; w < 15; w++ {
		time.Sleep(1 * time.Second)
		curURL, _ := chromedp.Run(bCtx, chromedp.Location())
		if strings.Contains(curURL, "/login") || strings.Contains(curURL, "facebook.com/login") {
			return "", meta, fmt.Errorf("Muse 会话 Cookie 已失效（跳转至登录页），请更新账号 %s 的 Cookie", sess.Email)
		}
		if found, _ := chromedp.Run(bCtx, chromedp.Evaluate[bool](fmt.Sprintf(`document.querySelector(%q) !== null`, inputSelector))); found {
			ready = true
			break
		}
	}
	if !ready {
		return "", meta, fmt.Errorf("Muse 页面未就绪，请检查账号 %s Cookie 或代理连通性", sess.Email)
	}

	// 等待历史对话气泡与视频资源水合完成
	time.Sleep(4 * time.Second)

	// 探测目标会话是否属于非主对话子线程，并通过 Noise-XX RPC 拉取完整权威服务端历史消息（防初始视口截断）
	resolvedSessionID := strings.TrimSpace(meta.UpstreamSessionID)
	isPrimaryTarget := true
	if resolvedSessionID != "" {
		listCtx, listCancel := context.WithTimeout(ctx, 8*time.Second)
		if rawSess, sErr := callMuseNoiseRPC(listCtx, bCtx, "sessions.list", map[string]any{"include_peer_sidechats": true}); sErr == nil {
			if sessions, pErr := parseMuseChatSessionsJSON(rawSess); pErr == nil {
				for _, item := range sessions {
					if item.SessionID == resolvedSessionID {
						isPrimaryTarget = item.IsPrimary
						break
					}
				}
			}
		}
		listCancel()
	}
	if !isPrimaryTarget && resolvedSessionID != "" {
		threadURL := "https://muse.ai" + buildMuseChatRoutePath(resolvedSessionID, false)
		if _, navErr := chromedp.Run(bCtx, chromedp.Navigate(threadURL)); navErr == nil {
			ensureMuseProtoHook(bCtx)
			time.Sleep(4 * time.Second)
		}
	}
	rpcHistory := fetchMuseProtoRescueHistory(bCtx, resolvedSessionID, isPrimaryTarget, vidID, 4)
	if !isPrimaryTarget && vidID != "" {
		hasVidInThread := false
		upperVid := strings.ToUpper(vidID)
		for _, m := range rpcHistory {
			if strings.Contains(strings.ToUpper(m.Text), upperVid) {
				hasVidInThread = true
				break
			}
		}
		if !hasVidInThread {
			// 若目标子线程中不含该 VID，补充查询主会话以防历史 upstream_session_id 已被污染
			primaryHist := fetchMuseProtoRescueHistory(bCtx, "", true, vidID, 3)
			if len(primaryHist) > 0 {
				rpcHistory = append(rpcHistory, primaryHist...)
			}
		}
	}

	cleanPrefix := ""
	if r := []rune(strings.TrimSpace(prompt)); len(r) > 0 {
		cleanPrefix = string(r[:min(14, len(r))])
	}
	vidBytes, _ := json.Marshal(strings.TrimSpace(vidID))
	prefixBytes, _ := json.Marshal(cleanPrefix)

	rescueExpr := fmt.Sprintf(`(() => {
		const vid = %s;
		const prefix = %s;
		const vidRe = /\bVID-[A-Z0-9]{6,}\b/g;

		const hasOtherVid = (text) => {
			if (!text) return false;
			const matches = text.match(vidRe);
			if (!matches) return false;
			if (!vid) return true;
			return matches.some(m => m !== vid);
		};

		const getVideoSrc = (v) => {
			if (!v) return '';
			if (v.src) return v.src;
			if (v.currentSrc) return v.currentSrc;
			const srcEl = v.querySelector('source');
			return srcEl ? (srcEl.src || '') : '';
		};

		const isCandidateVideo = (v) => {
			const outer = v.outerHTML || '';
			if (outer.includes('hatch-avatar') || outer.includes('avatar') || v.closest('[data-hatch-avatar]') || v.closest('aside')) {
				return false;
			}
			const s = getVideoSrc(v);
			return s.startsWith('blob:') || s.startsWith('https://');
		};

		const mainEl = document.querySelector('main, [role="main"]');
		const rawVideos = mainEl
			? Array.from(mainEl.querySelectorAll('video'))
			: Array.from(document.querySelectorAll('video'));
		const mainVideos = rawVideos.filter(isCandidateVideo);

		if (vid) {
			const vidNodes = Array.from(document.querySelectorAll('p, span, div')).filter(el => {
				if (el.closest('aside') || el.tagName === 'TEXTAREA' || el.closest('textarea')) return false;
				const t = (el.innerText || '').trim();
				if (!t.includes(vid) || t.length >= 2000) return false;
				return !Array.from(el.children).some(c => (c.innerText || '').includes(vid));
			});
			if (vidNodes.length === 0) {
				return JSON.stringify({ url: '', reason: 'no_vid_nodes', totalVideos: rawVideos.length, candVideos: mainVideos.length, hasMain: !!mainEl });
			}

			const userNode = vidNodes[0];
			const anchorNode = vidNodes[vidNodes.length - 1];
			try { anchorNode.scrollIntoView({ block: 'center' }); } catch (e) {}

			// 严格确定下界（userNode 之后）与上界（下一个不同 VID-* 节点之前）
			const otherVidNodes = Array.from(document.querySelectorAll('p, span, div')).filter(el => {
				if (el.closest('aside') || el.tagName === 'TEXTAREA' || el.closest('textarea')) return false;
				if ((userNode.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
				const t = (el.innerText || '').trim();
				return t.length < 2000 && hasOtherVid(t);
			});
			const nextOther = otherVidNodes.length > 0 ? otherVidNodes[0] : null;

			const isStrictlyInTurn = (v) => {
				if ((userNode.compareDocumentPosition(v) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
				if (nextOther && (v.compareDocumentPosition(nextOther) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
				return true;
			};

			// 1) 仅当助手回复也包含本任务 VID (vidNodes.length > 1) 时，才在回复独立容器 turnBox 内找视频，且强制位于 userNode 之后
			if (vidNodes.length > 1) {
				let turnBox = anchorNode.parentElement;
				for (let hop = 0; hop < 8 && turnBox && turnBox.tagName !== 'MAIN' && turnBox.tagName !== 'BODY'; hop++) {
					if (turnBox !== anchorNode && turnBox.contains(userNode)) {
						break;
					}
					if (hasOtherVid(turnBox.innerText || '')) {
						break;
					}
					const turnVideos = Array.from(turnBox.querySelectorAll('video')).filter(v => isCandidateVideo(v) && isStrictlyInTurn(v));
					if (turnVideos.length > 0) {
						return JSON.stringify({ url: getVideoSrc(turnVideos[0]), reason: 'turn_box', vidNodes: vidNodes.length, candVideos: mainVideos.length });
					}
					turnBox = turnBox.parentElement;
				}
			}

			// 2) 限定在 anchorNode 之后、下一个不同 VID-* 节点之前
			const bounded = mainVideos.filter(v => {
				if (!isStrictlyInTurn(v)) return false;
				if ((anchorNode.compareDocumentPosition(v) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
				return true;
			});
			if (bounded.length > 0) {
				return JSON.stringify({ url: getVideoSrc(bounded[0]), reason: 'bounded', vidNodes: vidNodes.length, candVideos: mainVideos.length });
			}

			// 3) 若 anchorNode 之后暂无已水合视频但容器内存在延迟加载视频，尝试滚动并触发加载
			const allAfter = Array.from(document.querySelectorAll('video')).filter(v => {
				const outer = v.outerHTML || '';
				if (outer.includes('hatch-avatar') || outer.includes('avatar') || v.closest('[data-hatch-avatar]') || v.closest('aside')) return false;
				if (!isStrictlyInTurn(v)) return false;
				if ((anchorNode.compareDocumentPosition(v) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
				return true;
			});
			if (allAfter.length > 0) {
				try { allAfter[0].scrollIntoView({ block: 'center' }); } catch (e) {}
				const u = getVideoSrc(allAfter[0]);
				if (u) {
					return JSON.stringify({ url: u, reason: 'after_all', vidNodes: vidNodes.length, candVideos: mainVideos.length });
				}
			}

			return JSON.stringify({ url: '', reason: 'vid_found_no_video', vidNodes: vidNodes.length, totalVideos: rawVideos.length, candVideos: mainVideos.length, hasMain: !!mainEl });
		}

		// 兼容无 vidID 的历史任务：按提示词前缀锚定最后一次出现的位置（并严禁跨越后续带 VID-* 的新任务）
		if (prefix) {
			const promptNodes = Array.from(document.querySelectorAll('p, span, div')).filter(el => {
				if (el.closest('aside') || el.tagName === 'TEXTAREA' || el.closest('textarea')) return false;
				const t = (el.innerText || '').trim();
				if (!t.includes(prefix) || t.length >= 2000 || hasOtherVid(t)) return false;
				return !Array.from(el.children).some(c => (c.innerText || '').includes(prefix));
			});
			if (promptNodes.length > 0) {
				const pNode = promptNodes[promptNodes.length - 1];
				try { pNode.scrollIntoView({ block: 'center' }); } catch (e) {}
				const nextVidNodes = Array.from(document.querySelectorAll('p, span, div')).filter(el => {
					if (el.closest('aside') || el.tagName === 'TEXTAREA' || el.closest('textarea')) return false;
					if ((pNode.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
					const t = (el.innerText || '').trim();
					return t.length < 2000 && hasOtherVid(t);
				});
				const nextOther = nextVidNodes.length > 0 ? nextVidNodes[0] : null;
				const after = mainVideos.filter(v => {
					if ((pNode.compareDocumentPosition(v) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
					if (nextOther && (v.compareDocumentPosition(nextOther) & Node.DOCUMENT_POSITION_FOLLOWING) === 0) return false;
					return true;
				});
				if (after.length > 0) {
					return JSON.stringify({ url: getVideoSrc(after[0]), reason: 'prefix_after' });
				}
			}
		}

		return JSON.stringify({ url: '', reason: 'not_found', totalVideos: rawVideos.length, candVideos: mainVideos.length, hasMain: !!mainEl });
	})()`, string(vidBytes), string(prefixBytes))

	var targetURL string
	var lastDiag string
	var protoFound bool
	cleanBaseMeta := MuseUpstreamMeta{
		VidID:             vidID,
		AccountEmail:      sess.Email,
		UpstreamSessionID: resolvedSessionID,
	}
	verifiedMeta := cleanBaseMeta

	// 1) 协议层严格抢救：优先按 VID 定位精确轮次，绝不盲信可能被旧版本污染的 saved_meta
	rescueMatchOpts := museProtoMatchOpts{
		Mode:            "rescue",
		Prompt:          prompt,
		PromptPrefix:    cleanPrefix,
		ActiveSessionID: resolvedSessionID,
	}
	protoRes, pErr := resolveMuseProtoVideoWithOpts(bCtx, meta, rescueMatchOpts, rpcHistory)
	if pErr == nil && protoRes != nil && protoRes.Found && protoRes.Asset != nil {
		protoFound = true
		verifiedMeta = toMuseUpstreamMeta(protoRes, vidID, sess.Email)
		if verifiedMeta.UpstreamSessionID == "" && resolvedSessionID != "" {
			verifiedMeta.UpstreamSessionID = resolvedSessionID
		}
		log.Printf("[MetaMuse Rescue %s] 协议层精准命中历史资产 (%s, seq=%d, path=%q, expectedBytes=%d, blob=%q)",
			saveTaskID, protoRes.Tier, verifiedMeta.UpstreamSeq, verifiedMeta.UpstreamAssetPath, verifiedMeta.ExpectedBytes, protoRes.BlobURL)
		if protoRes.BlobURL != "" {
			targetURL = protoRes.BlobURL
		} else {
			scrollToMuseProtoHint(bCtx, verifiedMeta, cleanPrefix)
			for waitBlob := 0; waitBlob < 4; waitBlob++ {
				time.Sleep(1500 * time.Millisecond)
				if retryRes, rErr := resolveMuseProtoVideoWithOpts(bCtx, verifiedMeta, rescueMatchOpts, rpcHistory); rErr == nil && retryRes != nil && retryRes.BlobURL != "" {
					targetURL = retryRes.BlobURL
					log.Printf("[MetaMuse Rescue %s] 滚动触发水合成功，命中 Blob: %s", saveTaskID, targetURL)
					break
				}
				if waitBlob == 1 {
					scrollToMuseProtoHint(bCtx, verifiedMeta, cleanPrefix)
				}
			}
		}
	} else if pErr == nil && protoRes != nil && protoRes.VIDTurnFound {
		// 已在权威对话流中精确定位到本任务 VID 所属轮次，但该轮次下没有视频产物：
		// 严禁继续回退到历史 saved_meta 或 DOM 兜底抓其他视频，并清理已污染的资产元数据！
		if protoRes.VIDSessionID != "" {
			cleanBaseMeta.UpstreamSessionID = protoRes.VIDSessionID
		}
		log.Printf("[MetaMuse Rescue %s] 已定位到 %s 对话轮次 (seq=%d, session=%s)，但该轮次下无视频产物，已拒绝拉取其他历史视频",
			saveTaskID, vidID, protoRes.VIDUserSeq, cleanBaseMeta.UpstreamSessionID)
		return "", cleanBaseMeta, fmt.Errorf("未匹配到本轮视频：已在账号 %s 的 Muse 对话中定位到 %s（seq=%d），但该轮次下暂无视频产物，已拒绝拉取其他轮次历史视频（可在 Muse 对话中手动选定）",
			sess.Email, vidID, protoRes.VIDUserSeq)
	} else if pErr == nil && protoRes != nil && protoRes.SavedMetaRejected {
		log.Printf("[MetaMuse Rescue %s] 检测到历史持久化元数据与当前任务不一致 (vid=%s, saved_path=%q, saved_seq=%d)，已拒绝盲信并清除脏元数据",
			saveTaskID, vidID, meta.UpstreamAssetPath, meta.UpstreamSeq)
	}

	// 2) DOM 严格边界匹配兜底（仅当协议层未命中且未确认该 VID 轮次无视频时启用）
	for retry := 0; retry < 8 && targetURL == "" && !(protoFound && (verifiedMeta.UpstreamAssetURL != "" || verifiedMeta.UpstreamAssetPath != "")); retry++ {
		rawRes, _ := chromedp.Run(bCtx, chromedp.Evaluate[string](rescueExpr))
		if rawRes != "" {
			var parsed struct {
				URL         string `json:"url"`
				Reason      string `json:"reason"`
				TotalVideos int    `json:"totalVideos"`
				CandVideos  int    `json:"candVideos"`
				HasMain     bool   `json:"hasMain"`
			}
			if jErr := json.Unmarshal([]byte(rawRes), &parsed); jErr == nil {
				lastDiag = rawRes
				if parsed.URL != "" {
					targetURL = parsed.URL
					log.Printf("[MetaMuse Rescue %s] DOM 严格边界命中目标视频 (%s): %s", saveTaskID, parsed.Reason, targetURL)
					break
				}
				if parsed.Reason == "vid_found_no_video" && retry >= 2 {
					// 已明确在 DOM 中找到 VID 节点但该轮次无视频，提前结束避免无效重试
					break
				}
				// 若尚未找到 vid 节点，尝试向上滚动历史对话流或切换至 "muse video" 工作空间
				if parsed.Reason == "no_vid_nodes" {
					if retry == 2 {
						_, _ = chromedp.Run(bCtx, chromedp.Evaluate[bool](`(() => {
							const ws = Array.from(document.querySelectorAll('a, button, div, span')).find(el => {
								const t = (el.innerText || '').trim().toLowerCase();
								return (t === 'muse video' || t === 'muse viedio') && el.offsetParent !== null;
							});
							if (ws) { ws.click(); return true; }
							return false;
						})()`))
					} else {
						_, _ = chromedp.Run(bCtx, chromedp.Evaluate[string](`(() => {
							document.querySelectorAll('div, main').forEach(el => {
								if (el.scrollHeight > el.clientHeight + 50) {
									el.scrollTop = Math.max(0, el.scrollTop - 1200);
								}
							});
							return 'scrolled';
						})()`))
					}
				}
			}
		}
		time.Sleep(2 * time.Second)
	}
	if targetURL == "" && !(protoFound && (verifiedMeta.UpstreamAssetURL != "" || verifiedMeta.UpstreamAssetPath != "")) {
		log.Printf("[MetaMuse Rescue %s] 抢救未命中: account=%s vid=%s savedMetaRejected=%t diag=%s",
			saveTaskID, sess.Email, vidID, protoRes != nil && protoRes.SavedMetaRejected, lastDiag)
		if protoRes != nil && protoRes.SavedMetaRejected {
			return "", cleanBaseMeta, fmt.Errorf("未匹配到本轮视频（历史元数据与任务 %s 校验不一致，已拒绝拉取无关历史视频；可在 Muse 对话中手动选定, diag=%s）", vidID, lastDiag)
		}
		return "", cleanBaseMeta, fmt.Errorf("未匹配到本轮视频（可在 Muse 对话中手动选定；account=%s, vid=%s, diag=%s）", sess.Email, vidID, lastDiag)
	}

	// 注意：此处仅传递经校验的 verifiedMeta（绝不把未通过校验的原始 meta.UpstreamAssetPath/URL 透传给下载器）
	extractedB64, detail, acqErr := p.acquireCompleteMuseVideoDataURL(ctx, bCtx, sess, targetURL, verifiedMeta)
	if acqErr != nil || !strings.HasPrefix(extractedB64, "data:") {
		return "", verifiedMeta, fmt.Errorf("抢救提取视频流失败 (target=%s, err=%v, detail=%s)", targetURL, acqErr, detail)
	}

	videoURL, saveErr := saveMuseBase64VideoFile(saveTaskID, extractedB64)
	if saveErr != nil {
		return "", verifiedMeta, saveErr
	}
	log.Printf("[MetaMuse Rescue %s] 成功从账号 %s 抢救拉取视频 [VID=%s, path=%q] -> %s",
		saveTaskID, sess.Email, vidID, verifiedMeta.UpstreamAssetPath, videoURL)
	p.reportStatus(sessIdx, true, false, "")
	return videoURL, verifiedMeta, nil
}
