package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
)

// Diagnostics return only fixed labels, never upstream text, headers or URLs.
func grokQuotaHTTPReason(resp *http.Response, body []byte) string {
	code := resp.StatusCode
	text := strings.ToLower(string(body))
	if strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge") ||
		(strings.Contains(text, "cloudflare") && (strings.Contains(text, "attention required") || strings.Contains(text, "sorry, you have been blocked") || strings.Contains(text, "/cdn-cgi/challenge-platform/"))) {
		return fmt.Sprintf("HTTP %d：Cloudflare 拦截（安全验证页面）", code)
	}
	if code >= 200 && code < 300 {
		return ""
	}
	var payload struct {
		Code    string          `json:"code"`
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	var nested struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &payload)
	_ = json.Unmarshal(payload.Error, &nested)
	var errorCode string
	_ = json.Unmarshal(payload.Error, &errorCode)
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden:
		for _, candidate := range []string{payload.Code, nested.Code, errorCode} {
			switch strings.ToLower(candidate) {
			case "invalid_credentials", "invalid_token", "expired_token", "invalid_session", "session_expired", "token_expired":
				return fmt.Sprintf("HTTP %d：上游明确拒绝凭据（无效或过期）", code)
			}
		}
		return fmt.Sprintf("HTTP %d：上游拒绝访问，无法确认凭据失效（%s）", code, grokQuotaBodyKind(resp, body))
	case http.StatusProxyAuthRequired:
		return fmt.Sprintf("HTTP %d：代理要求认证", code)
	case http.StatusNotFound:
		return fmt.Sprintf("HTTP %d：额度接口协议不匹配（路径不存在）", code)
	case http.StatusMethodNotAllowed:
		return fmt.Sprintf("HTTP %d：额度接口协议不匹配（不接受当前请求方法）", code)
	case http.StatusNotImplemented:
		if strings.Contains(strings.ToLower(payload.Message), "method not allowed") {
			return fmt.Sprintf("HTTP %d：额度接口协议不匹配（Method Not Allowed）", code)
		}
		return fmt.Sprintf("HTTP %d：额度接口协议不匹配（上游未实现此请求；%s）", code, grokQuotaBodyKind(resp, body))
	default:
		return fmt.Sprintf("HTTP %d：额度接口请求失败（%s）", code, grokQuotaBodyKind(resp, body))
	}
}

func grokQuotaBodyKind(resp *http.Response, body []byte) string {
	text := strings.ToLower(strings.TrimSpace(string(body)))
	switch {
	case text == "":
		return "空响应"
	case text == "not implemented":
		return "Not Implemented"
	case json.Valid(body):
		return "JSON 响应"
	case strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html"), strings.HasPrefix(text, "<!doctype html"), strings.HasPrefix(text, "<html"):
		return "HTML 页面"
	default:
		return "非 JSON 响应"
	}
}

func grokQuotaNetworkReason(proxied bool, err error) string {
	prefix := "网络错误："
	detail := "请求失败"
	var dns *net.DNSError
	var network net.Error
	text := strings.ToLower(err.Error())
	if proxied {
		prefix = "经代理请求失败："
	}
	switch {
	case errors.Is(err, context.Canceled):
		detail = "请求已取消"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		detail = "请求超时"
	case errors.As(err, &dns):
		detail = "DNS 解析失败"
	case strings.Contains(text, "407 proxy authentication required"):
		detail = "HTTP 407 代理要求认证"
	case strings.Contains(text, "connection refused"), strings.Contains(text, "actively refused"):
		detail = "连接被拒绝"
	case strings.Contains(text, "proxyconnect"), strings.Contains(text, "socks connect"):
		detail = "无法建立代理连接"
	case strings.Contains(text, "tls:"), strings.Contains(text, "x509:"):
		detail = "TLS 连接失败"
	}
	return prefix + detail
}
