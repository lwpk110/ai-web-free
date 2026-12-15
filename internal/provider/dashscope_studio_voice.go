package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var dashScopeWorkspaceName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9-]{0,62}$")

func (p *DashScopeProvider) studioVoiceEndpoint(workspace string) string {
	if p.baseURL == "https://dashscope.aliyuncs.com/api/v1" && dashScopeWorkspaceName.MatchString(workspace) {
		return "https://" + workspace + ".cn-beijing.maas.aliyuncs.com/api/v1"
	}
	if p.baseURL == "https://dashscope-intl.aliyuncs.com/api/v1" && dashScopeWorkspaceName.MatchString(workspace) {
		return "https://" + workspace + ".ap-southeast-1.maas.aliyuncs.com/api/v1"
	}
	return p.baseURL
}

func (p *DashScopeProvider) StudioVoiceCapability() StudioVoiceCapability {
	cap := StudioVoiceCapability{Provider: "dashscope", Label: "阿里云百炼", CloneModels: []string{"cosyvoice-v3.5-plus", "cosyvoice-v3-flash"}, DesignModels: []string{"cosyvoice-v3.5-plus"}}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, key := range p.keys {
		if !key.IsExhausted && p.studioVoiceKeyUsable(key) {
			cap.Available = true
			break
		}
	}
	return cap
}

func (p *DashScopeProvider) studioVoiceKeyUsable(key *dashScopeKey) bool {
	if strings.HasSuffix(p.baseURL, "dashscope.aliyuncs.com/api/v1") || strings.HasSuffix(p.baseURL, "dashscope-intl.aliyuncs.com/api/v1") {
		return dashScopeWorkspaceName.MatchString(key.WorkspaceID)
	}
	return true
}

func (p *DashScopeProvider) BindStudioVoice(kind, model string) (VoiceBinding, error) {
	cap := p.StudioVoiceCapability()
	models := cap.CloneModels
	if kind == "design" {
		models = cap.DesignModels
	} else if kind != "clone" {
		models = nil
	}
	if model == "" && len(models) > 0 {
		model = models[0]
	}
	if !slices.Contains(models, model) {
		return VoiceBinding{}, &StudioVoiceError{Code: "voice_model_unsupported", Status: 400, Message: "所选模型不支持该音色操作"}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, key := range p.keys {
		if !key.IsExhausted && p.studioVoiceKeyUsable(key) {
			return VoiceBinding{Model: model, Workspace: key.WorkspaceID, Endpoint: p.studioVoiceEndpoint(key.WorkspaceID), CredentialRef: stableProviderCredID("dashscope", key.Key)}, nil
		}
	}
	return VoiceBinding{}, &StudioVoiceError{Code: "voice_credentials_missing", Status: 503, Message: "请在百炼渠道配置可用 API Key 和业务空间 ID"}
}

func (p *DashScopeProvider) studioVoiceKey(binding VoiceBinding) (string, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, key := range p.keys {
		if !key.IsExhausted && key.WorkspaceID == binding.Workspace && p.studioVoiceEndpoint(key.WorkspaceID) == binding.Endpoint && stableProviderCredID("dashscope", key.Key) == binding.CredentialRef {
			return key.Key, nil
		}
	}
	return "", &StudioVoiceError{Code: "voice_binding_unavailable", Status: 503, Message: "音色绑定的百炼凭据不可用，请恢复原业务空间配置"}
}

type dashScopeVoiceReply struct {
	Code      string `json:"code"`
	RequestID string `json:"request_id"`
	Output    struct {
		ID        string `json:"voice_id"`
		Status    string `json:"status"`
		Model     string `json:"target_model"`
		VoiceList []struct {
			ID string `json:"voice_id"`
		} `json:"voice_list"`
		Preview struct {
			Data   string `json:"data"`
			Format string `json:"response_format"`
		} `json:"preview_audio"`
		Audio struct {
			URL string `json:"url"`
		} `json:"audio"`
	} `json:"output"`
}

func dashScopeStudioVoiceError(code string, status int, requestID string) error {
	e := &StudioVoiceError{Code: "voice_upstream_unavailable", Status: 502, RequestID: requestID, Message: "百炼暂时不可用，请稍后检查音色状态"}
	switch {
	case status == 401 || status == 403 || strings.Contains(strings.ToLower(code), "accessdenied"):
		e.Code, e.Status, e.Message = "voice_permission_denied", 403, "百炼拒绝请求，请检查 API Key 和目标模型权限"
	case status == 402 || strings.Contains(strings.ToLower(code), "quota") || strings.Contains(strings.ToLower(code), "arrears"):
		e.Code, e.Status, e.Message = "voice_quota_exceeded", 402, "百炼额度不足或欠费，请检查账户余额"
	case status == 429:
		e.Code, e.Status, e.Message = "voice_rate_limited", 429, "百炼请求频率受限，请稍后重试"
	case status >= 400 && status < 500:
		e.Code, e.Status, e.Message = "voice_input_rejected", 400, "百炼拒绝音色请求，请检查音频样本、文案和目标模型"
	}
	return e
}

func (p *DashScopeProvider) studioVoiceRequest(ctx context.Context, binding VoiceBinding, path, model string, input, params map[string]any) (dashScopeVoiceReply, []byte, string, error) {
	var out dashScopeVoiceReply
	key, err := p.studioVoiceKey(binding)
	if err != nil {
		return out, nil, "", err
	}
	payload := map[string]any{"model": model, "input": input}
	if params != nil {
		payload["parameters"] = params
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return out, nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, binding.Endpoint+path, bytes.NewReader(data))
	if err != nil {
		return out, nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	if binding.Workspace != "" {
		req.Header.Set("X-DashScope-WorkSpace", binding.Workspace)
	}
	// 固定已配置端点，避免重定向携带认证信息或重复提交付费请求。
	client := *p.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return out, nil, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 25*1024*1024+1))
	if err != nil || len(body) > 25*1024*1024 {
		return out, nil, "", fmt.Errorf("百炼音频响应读取失败")
	}
	mime := resp.Header.Get("Content-Type")
	if resp.StatusCode == 200 && strings.HasPrefix(mime, "audio/") {
		return out, body, mime, nil
	}
	decodeErr := json.Unmarshal(body, &out)
	if out.RequestID == "" {
		out.RequestID = resp.Header.Get("X-Request-Id")
	}
	if resp.StatusCode != 200 || out.Code != "" {
		return out, nil, "", dashScopeStudioVoiceError(out.Code, resp.StatusCode, out.RequestID)
	}
	return out, nil, "", decodeErr
}

const dashScopeVoicePath = "/services/audio/tts/customization"

func (p *DashScopeProvider) CreateStudioVoice(ctx context.Context, b VoiceBinding, r StudioVoiceCreate) (StudioVoiceResult, error) {
	input := map[string]any{"action": "create_voice", "target_model": b.Model, "prefix": r.Correlation}
	var params map[string]any
	if r.Kind == "clone" {
		input["audio"] = r.Audio
	} else {
		input["voice_prompt"], input["preview_text"] = r.Prompt, r.PreviewText
		params = map[string]any{"sample_rate": 24000, "response_format": "wav"}
	}
	out, _, _, err := p.studioVoiceRequest(ctx, b, dashScopeVoicePath, "voice-enrollment", input, params)
	if err != nil {
		return StudioVoiceResult{}, err
	}
	if out.Output.ID == "" {
		return StudioVoiceResult{}, fmt.Errorf("百炼未返回音色 ID")
	}
	result := StudioVoiceResult{ID: out.Output.ID, RequestID: out.RequestID}
	if out.Output.Preview.Data != "" {
		if data, err := base64.StdEncoding.DecodeString(out.Output.Preview.Data); err == nil {
			switch out.Output.Preview.Format {
			case "mp3":
				result.Preview, result.PreviewMIME = data, "audio/mpeg"
			case "", "wav":
				result.Preview, result.PreviewMIME = data, "audio/wav"
			}
		}
	}
	return result, nil
}

func (p *DashScopeProvider) queryStudioVoice(ctx context.Context, b VoiceBinding, id string) (dashScopeVoiceReply, error) {
	out, _, _, err := p.studioVoiceRequest(ctx, b, dashScopeVoicePath, "voice-enrollment", map[string]any{"action": "query_voice", "voice_id": id}, nil)
	return out, err
}

func (p *DashScopeProvider) QueryStudioVoice(ctx context.Context, b VoiceBinding, id string) (string, error) {
	out, err := p.queryStudioVoice(ctx, b, id)
	if err != nil {
		return "", err
	}
	if out.Output.Model != "" && out.Output.Model != b.Model {
		return "", &StudioVoiceError{Code: "voice_model_mismatch", Status: 409, Message: "百炼返回的音色模型与绑定不一致"}
	}
	switch strings.ToUpper(out.Output.Status) {
	case "OK":
		return "ready", nil
	case "DEPLOYING":
		return "creating", nil
	case "FAILED", "FAIL", "ERROR", "UNDEPLOYED":
		return "failed", nil
	default:
		return "", fmt.Errorf("百炼返回未知音色状态")
	}
}

func (p *DashScopeProvider) FindStudioVoice(ctx context.Context, b VoiceBinding, r StudioVoiceCreate) (string, error) {
	out, _, _, err := p.studioVoiceRequest(ctx, b, dashScopeVoicePath, "voice-enrollment", map[string]any{"action": "list_voice", "prefix": r.Correlation, "page_size": 10, "page_index": 0}, nil)
	if err != nil {
		return "", err
	}
	var found string
	prefix := b.Model + "-" + r.Correlation + "-"
	if r.Kind == "design" {
		prefix = b.Model + "-vd-" + r.Correlation + "-"
	}
	for _, item := range out.Output.VoiceList {
		if !strings.HasPrefix(item.ID, prefix) {
			continue
		}
		if found != "" {
			return "", nil
		}
		found = item.ID
	}
	if found == "" {
		return "", nil
	}
	checked, err := p.queryStudioVoice(ctx, b, found)
	if err != nil || checked.Output.ID != found || checked.Output.Model != b.Model {
		return "", err
	}
	return found, nil
}

func (p *DashScopeProvider) SynthesizeStudioVoice(ctx context.Context, b VoiceBinding, id, text string, speed float64) (StudioVoiceAudio, error) {
	if speed == 0 {
		speed = 1
	}
	// CosyVoice 正式业务空间使用官方 WebSocket 流，保留显式配置的 HTTP 兼容端点。
	if u, err := url.Parse(b.Endpoint); err == nil && u.Scheme == "https" && strings.HasSuffix(u.Hostname(), ".maas.aliyuncs.com") && strings.HasPrefix(b.Model, "cosyvoice-") {
		key, err := p.studioVoiceKey(b)
		if err != nil {
			return StudioVoiceAudio{}, err
		}
		u.Scheme, u.Path, u.RawPath = "wss", "/api-ws/v1/inference", ""
		audio, err := p.synthesizeSpeechWS(ctx, u.String(), &dashScopeKey{Key: key, WorkspaceID: b.Workspace}, b.Model, text, id, speed)
		if err != nil {
			if isDashScopeQuotaError(err) {
				return StudioVoiceAudio{}, dashScopeStudioVoiceError("quota", 402, "")
			}
			return StudioVoiceAudio{}, dashScopeStudioVoiceError("", 502, "")
		}
		return StudioVoiceAudio{Data: audio, MIME: "audio/mpeg"}, nil
	}
	out, bytes, mime, err := p.studioVoiceRequest(ctx, b, "/services/audio/tts/SpeechSynthesizer", b.Model, map[string]any{"text": text, "voice": id, "format": "mp3", "rate": speed}, nil)
	if err != nil {
		return StudioVoiceAudio{}, err
	}
	if len(bytes) > 0 {
		return StudioVoiceAudio{Data: bytes, MIME: mime, RequestID: out.RequestID}, nil
	}
	u, err := ValidatePublicMediaURL(out.Output.Audio.URL, false)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") || !strings.HasSuffix(strings.ToLower(u.Hostname()), ".aliyuncs.com") {
		return StudioVoiceAudio{}, fmt.Errorf("百炼未返回可用的音频地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return StudioVoiceAudio{}, err
	}
	client := *p.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// 下载供应商返回的音频地址时不发送百炼凭据。
	resp, err := client.Do(req)
	if err != nil {
		return StudioVoiceAudio{}, err
	}
	defer resp.Body.Close()
	bytes, err = io.ReadAll(io.LimitReader(resp.Body, 25*1024*1024+1))
	if err != nil || resp.StatusCode != 200 || len(bytes) == 0 || len(bytes) > 25*1024*1024 {
		return StudioVoiceAudio{}, fmt.Errorf("百炼音频下载失败")
	}
	mime = resp.Header.Get("Content-Type")
	if !strings.HasPrefix(mime, "audio/") {
		mime = "audio/mpeg"
	}
	return StudioVoiceAudio{Data: bytes, MIME: mime, RequestID: out.RequestID}, nil
}

var _ StudioVoiceProvider = (*DashScopeProvider)(nil)
var _ StudioVoiceReconciler = (*DashScopeProvider)(nil)
