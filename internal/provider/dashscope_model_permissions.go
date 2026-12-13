package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	dashScopeModelPermissionMaxBatch = 20
)

// DashScopeModelPermission 单个模型在 API Key 所属业务空间内的授权状态。
type DashScopeModelPermission struct {
	Model     string `json:"model"`
	Name      string `json:"name"`
	Inference bool   `json:"inference"`
	FineTune  bool   `json:"fine_tune"`
	Deploy    bool   `json:"deploy"`
}

// DashScopeModelPermissionPage 模型权限分页查询结果。
type DashScopeModelPermissionPage struct {
	WorkspaceID string                     `json:"workspace_id"`
	Scope       string                     `json:"scope"`
	Total       int                        `json:"total"`
	PageNo      int                        `json:"page_no"`
	PageSize    int                        `json:"page_size"`
	Permissions []DashScopeModelPermission `json:"permissions"`
}

// DashScopeModelInferenceUpdate 单个模型调用权限变更。
type DashScopeModelInferenceUpdate struct {
	Model     string `json:"model"`
	Inference bool   `json:"inference"`
}

type dashScopePermissionEnvelope struct {
	Code    *string         `json:"code"`
	Message *string         `json:"message"`
	Success bool            `json:"success"`
	Output  json.RawMessage `json:"output"`
}

func (p *DashScopeProvider) lookupKey(id string) (dashScopeKey, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for i, k := range p.keys {
		if k == nil {
			continue
		}
		if fmt.Sprintf("dashscope-key-%d", i+1) == id ||
			fmt.Sprintf("dashscope-%d@aliyun.local", i+1) == id ||
			stableProviderCredID("dashscope", k.Key) == id {
			return *k, true
		}
	}
	return dashScopeKey{}, false
}

// modelPermissionsURL 统一复用 DashScope Base URL（实测基础域名 + X-DashScope-WorkSpace 头可直接查询/更新所属业务空间模型权限，避免硬编码单地域子域名）。
func (p *DashScopeProvider) modelPermissionsURL() string {
	return p.baseURL + "/models/permissions"
}

func isDashScopePermissionDenied(code, msg string) bool {
	c := strings.ToLower(strings.TrimSpace(code))
	m := strings.ToLower(strings.TrimSpace(msg))
	if strings.Contains(c, "accessdenied") ||
		strings.Contains(c, "forbidden") ||
		strings.Contains(c, "unauthorized") ||
		strings.Contains(c, "nopermission") ||
		c == "10110403" {
		return true
	}
	return strings.Contains(m, "access denied") ||
		strings.Contains(m, "no permission") ||
		strings.Contains(m, "permission denied") ||
		strings.Contains(m, "forbidden") ||
		strings.Contains(m, "无权限")
}

func dashScopePermissionErrorHint(statusCode int, code, msg string) string {
	if strings.EqualFold(strings.TrimSpace(code), "InvalidApiKey") {
		return "（API Key 无效或已失效，请检查凭据是否正确）"
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden || isDashScopePermissionDenied(code, msg) {
		return "（该 Key 无权管理所属业务空间的模型权限，请由超级管理员在百炼控制台「业务空间管理 → 模型列表」中操作）"
	}
	return ""
}

func (p *DashScopeProvider) doModelPermissionRequest(ctx context.Context, k dashScopeKey, method, target string, body []byte) (json.RawMessage, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+k.Key)
	req.Header.Set("Content-Type", "application/json")
	if k.WorkspaceID != "" {
		req.Header.Set("X-DashScope-WorkSpace", k.WorkspaceID)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求百炼模型权限接口失败: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	var env dashScopePermissionEnvelope
	unmarshalErr := json.Unmarshal(data, &env)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && unmarshalErr == nil && env.Success {
		return env.Output, nil
	}

	code, msg := "", ""
	if env.Code != nil {
		code = strings.TrimSpace(*env.Code)
	}
	if env.Message != nil {
		msg = strings.TrimSpace(*env.Message)
	}
	if msg == "" {
		msg = strings.TrimSpace(string(data))
		if len(msg) > 300 {
			msg = msg[:300]
		}
	}
	hint := dashScopePermissionErrorHint(resp.StatusCode, code, msg)
	if code != "" {
		return nil, fmt.Errorf("百炼模型权限接口返回错误 (status %d, code=%s): %s%s", resp.StatusCode, code, msg, hint)
	}
	return nil, fmt.Errorf("百炼模型权限接口返回错误 (status %d): %s%s", resp.StatusCode, msg, hint)
}

// ListModelPermissions 查询 API Key 所属业务空间的模型授权（scope: AUTHORIZED 已授权 / AUTHORIZABLE 可授权）。
func (p *DashScopeProvider) ListModelPermissions(ctx context.Context, id, scope, name string, pageNo, pageSize int) (DashScopeModelPermissionPage, error) {
	k, ok := p.lookupKey(id)
	if !ok {
		return DashScopeModelPermissionPage{}, fmt.Errorf("未找到账号: %s", id)
	}
	scope = strings.ToUpper(strings.TrimSpace(scope))
	if scope != "AUTHORIZABLE" {
		scope = "AUTHORIZED"
	}
	if pageNo < 1 {
		pageNo = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 200
	}

	q := url.Values{}
	q.Set("authorization_scope", scope)
	q.Set("action", "INFERENCE")
	q.Set("page_no", strconv.Itoa(pageNo))
	q.Set("page_size", strconv.Itoa(pageSize))
	if n := strings.TrimSpace(name); n != "" {
		q.Set("name", n)
	}

	raw, err := p.doModelPermissionRequest(ctx, k, http.MethodGet, p.modelPermissionsURL()+"?"+q.Encode(), nil)
	if err != nil {
		return DashScopeModelPermissionPage{}, err
	}

	var out struct {
		Total       int `json:"total"`
		PageNo      int `json:"page_no"`
		PageSize    int `json:"page_size"`
		Permissions []struct {
			Model       string                   `json:"model"`
			Name        string                   `json:"name"`
			Permissions DashScopeModelPermission `json:"permissions"`
		} `json:"permissions"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &out); err != nil {
			return DashScopeModelPermissionPage{}, fmt.Errorf("解析百炼模型权限响应失败: %w", err)
		}
	}

	page := DashScopeModelPermissionPage{
		WorkspaceID: k.WorkspaceID,
		Scope:       scope,
		Total:       out.Total,
		PageNo:      out.PageNo,
		PageSize:    out.PageSize,
		Permissions: make([]DashScopeModelPermission, 0, len(out.Permissions)),
	}
	for _, item := range out.Permissions {
		perm := item.Permissions
		perm.Model = item.Model
		perm.Name = item.Name
		page.Permissions = append(page.Permissions, perm)
	}
	return page, nil
}

// UpdateModelInferencePermissions 为 API Key 所属业务空间开通/关闭指定模型的调用权限（单次最多 20 个）。
func (p *DashScopeProvider) UpdateModelInferencePermissions(ctx context.Context, id string, updates []DashScopeModelInferenceUpdate) (map[string]interface{}, error) {
	k, ok := p.lookupKey(id)
	if !ok {
		return nil, fmt.Errorf("未找到账号: %s", id)
	}
	models := make([]DashScopeModelInferenceUpdate, 0, len(updates))
	seen := make(map[string]bool, len(updates))
	for _, u := range updates {
		m := strings.TrimSpace(u.Model)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		models = append(models, DashScopeModelInferenceUpdate{Model: m, Inference: u.Inference})
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("未指定需要变更权限的模型")
	}
	if len(models) > dashScopeModelPermissionMaxBatch {
		return nil, fmt.Errorf("单次最多变更 %d 个模型权限", dashScopeModelPermissionMaxBatch)
	}

	body, err := json.Marshal(map[string]interface{}{"models": models})
	if err != nil {
		return nil, err
	}
	if _, err := p.doModelPermissionRequest(ctx, k, http.MethodPost, p.modelPermissionsURL(), body); err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"ok":           true,
		"workspace_id": k.WorkspaceID,
		"updated":      len(models),
		"message":      fmt.Sprintf("已提交 %d 个模型调用权限变更", len(models)),
	}, nil
}
