package chatgpt

import (
	"bytes"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/google/uuid"
	"github.com/joho/godotenv"

	"ai-web-free/httpclient"
	"ai-web-free/internal/accounts"
	"ai-web-free/internal/headerbuilder"
	"ai-web-free/util"
)

var BaseURL string

var (
	API_REVERSE_PROXY   = os.Getenv("API_REVERSE_PROXY")
	FILES_REVERSE_PROXY = os.Getenv("FILES_REVERSE_PROXY")
	debugSentinel       atomic.Bool
	// oaiDeviceID / oaiSessionID 进程启动时随机生成。
	// 每次进程启动都重新生成,保持"每次运行都是新设备"的风控画像,
	// 避免多个进程/部署共享同一个指纹导致关联降权。
	// 不落盘:二进制发布到不同机器时指纹天然不同。
	oaiDeviceID        = uuid.NewString()
	oaiSessionID       = uuid.NewString()
	oaiStartTime       = time.Now()
	timeLayout         = "Mon Jan 2 2006 15:04:05"
	BasicCookies       []*http.Cookie
	cachedHardware     = 0
	cachedScriptsMu    sync.RWMutex
	cachedScripts      = []string{"https://cdn.oaistatic.com/_next/static/chunks/polyfills-78c92fac7aa8fdd8.js?dpl=baf36960d05dde6d8b941194fa4093fb5cb78c6a"}
	cachedDpl          = "dpl=baf36960d05dde6d8b941194fa4093fb5cb78c6a"
	cachedRequireProof = ""
)

// SetDebugSentinel 热切换 Sentinel 过盾调试日志开关。
func SetDebugSentinel(enabled bool) {
	debugSentinel.Store(enabled)
}

// IsDebugSentinel 返回当前是否启用 Sentinel 调试日志。
func IsDebugSentinel() bool {
	return debugSentinel.Load()
}

func init() {
	_ = godotenv.Load(".env")
	BaseURL = os.Getenv("BASE_URL")
	if BaseURL == "" {
		BaseURL = "https://chatgpt.com/backend-api"
	}
	cores := []int{8, 12, 16, 24}
	screens := []int{3000, 4000, 6000}
	rand.New(rand.NewSource(time.Now().UnixNano()))
	core := cores[rand.Intn(4)]
	rand.New(rand.NewSource(time.Now().UnixNano()))
	screen := screens[rand.Intn(3)]
	cachedHardware = core + screen
}

// GetRandomCachedScript 线程安全地随机获取一个缓存的 script 标签链接
func GetRandomCachedScript() string {
	cachedScriptsMu.RLock()
	defer cachedScriptsMu.RUnlock()
	if len(cachedScripts) == 0 {
		return "https://cdn.oaistatic.com/_next/static/chunks/polyfills-78c92fac7aa8fdd8.js?dpl=baf36960d05dde6d8b941194fa4093fb5cb78c6a"
	}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	return cachedScripts[rng.Intn(len(cachedScripts))]
}

// GetDpl 从 ChatGPT 首页解析 script 标签和 dpl 参数。
// 缓存结果,避免重复请求。
func GetDpl(client httpclient.HttpClient, proxy string) {
	requestURL := strings.Replace(BaseURL, "/backend-api", "", 1)

	cachedScriptsMu.RLock()
	hasScripts := len(cachedScripts) > 1
	cachedScriptsMu.RUnlock()
	if hasScripts {
		return
	}
	if proxy != "" {
		client.SetProxy(proxy)
	}
	header := createBaseHeader()
	response, err := client.Request(http.MethodGet, requestURL, header, nil, nil)

	if err != nil {
		return
	}
	defer response.Body.Close()
	doc, _ := goquery.NewDocumentFromReader(response.Body)
	var parsedScripts []string
	var newDpl string
	doc.Find("script[src]").Each(func(i int, s *goquery.Selection) {
		src, exists := s.Attr("src")
		if exists {
			parsedScripts = append(parsedScripts, src)
			if newDpl == "" {
				idx := strings.Index(src, "dpl")
				if idx >= 0 {
					newDpl = src[idx:]
				}
			}
		}
	})
	if len(parsedScripts) > 0 {
		cachedScriptsMu.Lock()
		cachedScripts = parsedScripts
		if newDpl != "" {
			cachedDpl = newDpl
		}
		cachedScriptsMu.Unlock()
	}
	if BasicCookies == nil {
		for _, cookie := range client.GetCookies("https://chatgpt.com") {
			// __Secure-next-auth.callback-url 在登录后服务端会下发,这里强制为根路径
			if cookie.Name == "__Secure-next-auth.callback-url" {
				cookie.Value = "https://chatgpt.com"
			}
			BasicCookies = append(BasicCookies, cookie)
		}
	}
}

// defaultUserAgent 返回全局统一的 User-Agent (Chrome 150 Windows)。
func defaultUserAgent() string {
	return util.FixedUserAgent
}

// createBaseHeader 创建基础 header（无 state）。
func createBaseHeader() httpclient.Headers {
	return createBaseHeaderForState(nil)
}

// createBaseHeaderForState 创建带 state 的基础 header。
func createBaseHeaderForState(state *ChatClientState) httpclient.Headers {
	conversationID := ""
	deviceID := oaiDeviceID
	sessionID := oaiSessionID
	ua := ""
	if state != nil {
		if state.ConversationID != "" {
			conversationID = state.ConversationID
		}
		if state.DeviceID != "" {
			deviceID = state.DeviceID
		}
		if state.SessionID != "" {
			sessionID = state.SessionID
		}
		if state.UserAgent != "" {
			ua = state.UserAgent
		}
	}
	return headerbuilder.NewBaseHeaderWithState(conversationID, deviceID, sessionID, ua)
}

// baseHeaderFromAccount 返回带 account.Fingerprint 设备标识的基础 headers。
func baseHeaderFromAccount(account *accounts.Account) httpclient.Headers {
	h := createBaseHeader()
	if account != nil {
		if account.Fingerprint.OaiDeviceID != "" {
			h.Set("Oai-Device-Id", account.Fingerprint.OaiDeviceID)
		} else {
			h.Set("Oai-Device-Id", oaiDeviceID)
		}
		if account.Fingerprint.OaiSessionID != "" {
			h.Set("Oai-Session-Id", account.Fingerprint.OaiSessionID)
		}
		if account.Fingerprint.UserAgent != "" {
			h.Set("User-Agent", account.Fingerprint.UserAgent)
		}
	}
	return h
}

// readResponseSnippet 读取响应体的前 limit 字节用于错误报告。
func readResponseSnippet(body io.Reader, limit int64) string {
	if limit <= 0 {
		limit = 500
	}
	data, err := io.ReadAll(io.LimitReader(body, limit))
	if err != nil {
		return err.Error()
	}
	return string(data)
}

var urlAttrMap = make(map[string]string)

type urlAttr struct {
	Url         string `json:"url"`
	Attribution string `json:"attribution"`
}

// setTeamAccountHeader 设置 ChatGPT-Account-Id header（如果有 team account）。
func setTeamAccountHeader(header httpclient.Headers, account *accounts.Account) {
	if account != nil && strings.TrimSpace(account.TeamUserID) != "" {
		header.Set("Chatgpt-Account-Id", strings.TrimSpace(account.TeamUserID))
	}
}

// getURLAttribution 获取 URL 的 attribution。
func getURLAttribution(client httpclient.HttpClient, account *accounts.Account, url string) string {
	requestURL := BaseURL + "/attributions"
	payload := bytes.NewBuffer([]byte(`{"urls":["` + url + `"]}`))
	header := baseHeaderFromAccount(account)
	if account != nil && account.PUID != "" {
		header.Set("Cookie", "_puid="+account.PUID+";")
	}
	header.Set("Content-Type", "application/json")
	if account != nil && account.Token != "" {
		header.Set("Authorization", "Bearer "+account.Token)
	}
	setTeamAccountHeader(header, account)
	response, err := client.Request(http.MethodPost, requestURL, header, nil, payload)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	var attr urlAttr
	err = json.NewDecoder(response.Body).Decode(&attr)
	if err != nil {
		return ""
	}
	return attr.Attribution
}
