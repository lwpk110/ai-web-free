package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"ai-web-free/internal/db"
	"ai-web-free/internal/drama"
	"ai-web-free/internal/mcp"
	"ai-web-free/internal/opslog"
	"ai-web-free/internal/provider"

	"github.com/gin-gonic/gin"
)

// MCPDeps 聚合统一 MCP 注册表所需的各领域处理器依赖。
type MCPDeps struct {
	Admin        *AdminHandler
	Drama        *DramaHandler
	Gallery      *GalleryHandler
	Image        *ImageHandler
	Audio        *AudioHandler
	Video        *VideoHandler
	MediaLibrary *MediaLibraryHandler
	ChatWork     *ChatWorkbenchHandler
	Assets       *AssetVaultHandler
	OpsLog       *opslog.Buffer
}

// MCPHandler 提供内外 Agent 共用的统一 MCP 服务与进程内工具注册表。
type MCPHandler struct {
	deps     MCPDeps
	registry *mcp.Registry
}

// NewMCPHandler 初始化统一 MCP 注册表并注册 ops / drama / studio 三大领域的工具与资源。
func NewMCPHandler(deps MCPDeps) *MCPHandler {
	reg := mcp.NewRegistry("ai-web-free-mcp", "1.0.0")
	if deps.OpsLog != nil {
		reg.SetAuditRecorder(func(ev mcp.AuditEvent) {
			level := "info"
			msg := fmt.Sprintf("MCP %s %s (%s)", ev.Method, ev.Target, ev.Caller)
			if !ev.Success {
				level = "warn"
			}
			deps.OpsLog.Record(opslog.Entry{
				Source:  "backend",
				Level:   level,
				Module:  "mcp:" + string(ev.Scope),
				Message: msg,
				Detail:  ev.ErrorMsg,
			})
		})
	}

	h := &MCPHandler{
		deps:     deps,
		registry: reg,
	}
	h.registerOpsTools()
	h.registerDramaTools()
	h.registerStudioTools()
	return h
}

// Registry 返回底层统一 MCP 注册表，供内部 Agent / Copilot 进程内直调。
func (h *MCPHandler) Registry() *mcp.Registry {
	return h.registry
}

// HandleMCP POST /admin/api/v1/mcp
// 统一 MCP Streamable HTTP (JSON-RPC 2.0) 入口，支持 ?scope=ops|studio|drama|all 与 ?mode=readonly|full。
func (h *MCPHandler) HandleMCP(c *gin.Context) {
	scope := mcp.ParseScope(c.Query("scope"))
	mode := mcp.ParseMode(c.Query("mode"))
	h.serveJSONRPC(c, scope, mode)
}

// HandleDramaMCP POST /admin/api/v1/drama/mcp
// 向后兼容的短剧领域 MCP 入口，强制限定 scope=drama。
func (h *MCPHandler) HandleDramaMCP(c *gin.Context) {
	mode := mcp.ParseMode(c.Query("mode"))
	h.serveJSONRPC(c, mcp.ScopeDrama, mode)
}

func (h *MCPHandler) serveJSONRPC(c *gin.Context, scope mcp.Scope, mode mcp.Mode) {
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusOK, mcp.RPCResponse{
			JSONRPC: "2.0",
			Error:   &mcp.RPCError{Code: mcp.CodeParseError, Message: "read body error: " + err.Error()},
		})
		return
	}
	resp := h.registry.HandleJSONRPC(c.Request.Context(), mcp.CallContext{
		Caller:   "external:mcp",
		Scope:    scope,
		Mode:     mode,
		ClientIP: c.ClientIP(),
	}, raw)
	c.JSON(http.StatusOK, resp)
}

// ListOpenAITools GET /admin/api/v1/mcp/openai-tools
// 将当前统一注册表中的工具导出为 OpenAI tools[] 格式，供内部 Chat Copilot 使用。
func (h *MCPHandler) ListOpenAITools(c *gin.Context) {
	scope := mcp.ParseScope(c.Query("scope"))
	mode := mcp.ParseMode(c.Query("mode"))
	c.JSON(http.StatusOK, gin.H{
		"scope": scope,
		"mode":  mode,
		"tools": h.registry.OpenAITools(scope, mode),
	})
}

// ExecuteInternalTool POST /admin/api/v1/mcp/execute
// 供内部 Chat Copilot 通过统一注册表进程内执行工具调用（共用鉴权、护栏与审计日志）。
func (h *MCPHandler) ExecuteInternalTool(c *gin.Context) {
	var req struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Scope     string          `json:"scope"`
		Mode      string          `json:"mode"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	scope := mcp.ParseScope(req.Scope)
	mode := mcp.ParseMode(req.Mode)
	if len(req.Arguments) == 0 {
		req.Arguments = json.RawMessage(`{}`)
	}
	res, err := h.registry.CallTool(c.Request.Context(), mcp.CallContext{
		Caller:   "internal:copilot",
		Scope:    scope,
		Mode:     mode,
		ClientIP: c.ClientIP(),
	}, req.Name, req.Arguments)
	if err != nil {
		status := http.StatusBadRequest
		var coded *mcp.CodedError
		if errors.As(err, &coded) {
			switch coded.Code {
			case mcp.CodeReadOnlyDenied:
				status = http.StatusForbidden
			case mcp.CodeGuardrail:
				status = http.StatusConflict
			case mcp.CodeMethodNotFound:
				status = http.StatusNotFound
			}
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"result": res})
}

// invokeGinJSON 在进程内直接复用来着各域 Gin Handler 的校验、序列化与业务逻辑，避免重复实现。
func invokeGinJSON(
	ctx context.Context,
	fn gin.HandlerFunc,
	method string,
	path string,
	params gin.Params,
	query url.Values,
	body interface{},
) (interface{}, error) {
	if fn == nil {
		return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "handler not initialized")
	}
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "marshal body: %v", err)
		}
		bodyReader = bytes.NewReader(b)
	}
	target := path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req, err := http.NewRequestWithContext(ctx, method, target, bodyReader)
	if err != nil {
		return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.Request = req
	c.Params = params

	fn(c)

	raw := bytes.TrimSpace(rec.Body.Bytes())
	var parsed interface{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &parsed); err != nil {
			parsed = string(raw)
		}
	}
	if rec.Code >= http.StatusBadRequest {
		return nil, mcp.ErrorWithCode(mcp.CodeToolError, "handler returned %d: %s", rec.Code, string(raw))
	}
	return parsed, nil
}

// ─── 1. 运维控制面 (ops) ────────────────────────────────────────────────────────

func (h *MCPHandler) registerOpsTools() {
	r := h.registry
	admin := h.deps.Admin

	r.RegisterTool(mcp.ToolDef{
		Name:        "ops_get_overview",
		Description: "获取平台运行总览、号池健康统计、代理汇总与系统状态",
		Scope:       mcp.ScopeOps,
		ReadOnly:    true,
		Annotations: &mcp.ToolAnnotations{Title: "Platform Overview", ReadOnlyHint: mcp.BoolPtr(true), DestructiveHint: mcp.BoolPtr(false), IdempotentHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		Handler: func(ctx context.Context, _ mcp.CallContext, _ json.RawMessage) (interface{}, error) {
			if admin == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "admin handler not initialized")
			}
			overview, err := invokeGinJSON(ctx, admin.Overview, http.MethodGet, "/admin/api/v1/overview", nil, nil, nil)
			if err != nil {
				return nil, err
			}
			return map[string]interface{}{
				"overview":      overview,
				"system_status": admin.BuildServerStatus(),
			}, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "ops_diagnostics",
		Description: "执行全平台健康诊断，返回健康评分、根因分析、受影响账号/代理及推荐修复方案",
		Scope:       mcp.ScopeOps,
		ReadOnly:    true,
		Annotations: &mcp.ToolAnnotations{Title: "Platform Diagnostics", ReadOnlyHint: mcp.BoolPtr(true), DestructiveHint: mcp.BoolPtr(false), IdempotentHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		Handler: func(_ context.Context, _ mcp.CallContext, _ json.RawMessage) (interface{}, error) {
			if admin == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "admin handler not initialized")
			}
			return admin.BuildDiagnosticsReport(), nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "ops_repair",
		Description: "执行平台诊断修复动作（rebind_proxies / renew_expired / topup_free_uuid / disable_banned / delete_banned / smart_heal）。支持 dry_run 预览，实际执行必须显式传入 confirm=true",
		Scope:       mcp.ScopeOps,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Execute Diagnostic Repair", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]interface{}{
				"action":   map[string]interface{}{"type": "string", "enum": []string{"rebind_proxies", "renew_expired", "topup_free_uuid", "disable_banned", "delete_banned", "smart_heal"}},
				"provider": map[string]interface{}{"type": "string", "default": "chatgpt"},
				"count":    map[string]interface{}{"type": "integer", "default": 2},
				"dry_run":  map[string]interface{}{"type": "boolean", "description": "为 true 时仅返回当前诊断报告与待修复评估，不产生写副作用"},
				"confirm":  map[string]interface{}{"type": "boolean", "description": "执行写/修复动作时必须显式传入 true"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if admin == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "admin handler not initialized")
			}
			var p struct {
				Action   string `json:"action"`
				Provider string `json:"provider"`
				Count    int    `json:"count"`
				DryRun   bool   `json:"dry_run"`
				Confirm  bool   `json:"confirm"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			if strings.TrimSpace(p.Action) == "" {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "action is required")
			}
			if p.DryRun {
				report := admin.BuildDiagnosticsReport()
				return map[string]interface{}{
					"dry_run":        true,
					"planned_action": p.Action,
					"health_score":   report.HealthScore,
					"severity":       report.OverallSeverity,
					"repair_options": report.RepairOptions,
				}, nil
			}
			if err := mcp.RequireConfirm(p.Confirm, "ops_repair:"+p.Action); err != nil {
				return nil, err
			}
			return invokeGinJSON(ctx, admin.ExecuteDiagnosticRepair, http.MethodPost, "/admin/api/v1/diagnostics/repair", nil, nil, map[string]interface{}{
				"action":   p.Action,
				"provider": p.Provider,
				"count":    p.Count,
			})
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "ops_query_logs",
		Description: "查询网关请求审计日志（request）或后台运维事件日志（ops），支持级别、模块与数量过滤",
		Scope:       mcp.ScopeOps,
		ReadOnly:    true,
		Annotations: &mcp.ToolAnnotations{Title: "Query Logs", ReadOnlyHint: mcp.BoolPtr(true), DestructiveHint: mcp.BoolPtr(false), IdempotentHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"kind":   map[string]interface{}{"type": "string", "enum": []string{"ops", "request"}, "default": "ops"},
				"level":  map[string]interface{}{"type": "string"},
				"module": map[string]interface{}{"type": "string"},
				"limit":  map[string]interface{}{"type": "integer", "default": 50},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if admin == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "admin handler not initialized")
			}
			var p struct {
				Kind   string `json:"kind"`
				Level  string `json:"level"`
				Module string `json:"module"`
				Limit  int    `json:"limit"`
			}
			_ = json.Unmarshal(args, &p)
			q := url.Values{}
			if p.Limit > 0 {
				q.Set("limit", fmt.Sprintf("%d", p.Limit))
			}
			if p.Level != "" {
				q.Set("level", p.Level)
			}
			if p.Module != "" {
				q.Set("module", p.Module)
			}
			if strings.EqualFold(p.Kind, "request") {
				return invokeGinJSON(ctx, admin.ListLogs, http.MethodGet, "/admin/api/v1/logs", nil, q, nil)
			}
			return invokeGinJSON(ctx, admin.ListOpsLogs, http.MethodGet, "/admin/api/v1/ops-logs", nil, q, nil)
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "ops_manage_proxies",
		Description: "管理代理池：list / probe / probe_node / reset_node / reset_cooling / mihomo_status / add_node / update_node / delete_node / toggle_multiport / update（变更类操作需 confirm=true）。节点字段：status 为调度状态（active=在调度池内 / cooling=熔断冷却 / disabled=停用），health 为测活健康状态（healthy=最近测活通过 / failed=最近测活失败 / unchecked=从未测活）；判断节点是否真正可用须同时满足 status=active 且 health=healthy，summary.healthy 为在线可用数",
		Scope:       mcp.ScopeOps,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Manage Proxies", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]interface{}{
				"action": map[string]interface{}{
					"type": "string",
					"enum": []string{"list", "probe", "probe_node", "reset_node", "reset_cooling", "mihomo_status", "add_node", "update_node", "delete_node", "toggle_multiport", "update"},
				},
				"profile":          map[string]interface{}{"type": "string"},
				"include_all":      map[string]interface{}{"type": "boolean"},
				"id":               map[string]interface{}{"type": "string"},
				"url":              map[string]interface{}{"type": "string"},
				"node_name":        map[string]interface{}{"type": "string"},
				"region":           map[string]interface{}{"type": "string"},
				"remark":           map[string]interface{}{"type": "string"},
				"enabled":          map[string]interface{}{"type": "boolean"},
				"migrate_strategy": map[string]interface{}{"type": "string", "enum": []string{"fallback_manual", "keep_warning"}},
				"proxies":          map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"confirm":          map[string]interface{}{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if admin == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "admin handler not initialized")
			}
			var p struct {
				Action          string   `json:"action"`
				Profile         string   `json:"profile"`
				IncludeAll      bool     `json:"include_all"`
				ID              string   `json:"id"`
				URL             string   `json:"url"`
				NodeName        string   `json:"node_name"`
				Region          string   `json:"region"`
				Remark          string   `json:"remark"`
				Enabled         *bool    `json:"enabled"`
				MigrateStrategy string   `json:"migrate_strategy"`
				Proxies         []string `json:"proxies"`
				Confirm         bool     `json:"confirm"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			switch p.Action {
			case "list":
				q := url.Values{}
				if p.Profile != "" {
					q.Set("profile", p.Profile)
				}
				if p.IncludeAll {
					q.Set("include_all", "true")
				}
				return invokeGinJSON(ctx, admin.ListProxies, http.MethodGet, "/admin/api/v1/proxies", nil, q, nil)
			case "probe":
				return invokeGinJSON(ctx, admin.ProbeProxies, http.MethodPost, "/admin/api/v1/proxies/probe", nil, nil, map[string]interface{}{})
			case "probe_node":
				if strings.TrimSpace(p.ID) == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "id is required for probe_node")
				}
				return invokeGinJSON(ctx, admin.ProbeSingleProxyNode, http.MethodPost, "/admin/api/v1/proxies/nodes/"+p.ID+"/probe", gin.Params{{Key: "id", Value: p.ID}}, nil, map[string]interface{}{})
			case "reset_node":
				if strings.TrimSpace(p.ID) == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "id is required for reset_node")
				}
				return invokeGinJSON(ctx, admin.ResetSingleProxyNode, http.MethodPost, "/admin/api/v1/proxies/nodes/"+p.ID+"/reset", gin.Params{{Key: "id", Value: p.ID}}, nil, map[string]interface{}{})
			case "reset_cooling":
				return invokeGinJSON(ctx, admin.ResetAllCoolingProxies, http.MethodPost, "/admin/api/v1/proxies/reset-cooling", nil, nil, map[string]interface{}{})
			case "mihomo_status":
				return invokeGinJSON(ctx, admin.GetMihomoStatus, http.MethodGet, "/admin/api/v1/proxies/mihomo/status", nil, nil, nil)
			case "add_node":
				if err := mcp.RequireConfirm(p.Confirm, "ops_manage_proxies:add_node"); err != nil {
					return nil, err
				}
				return invokeGinJSON(ctx, admin.CreateProxyNode, http.MethodPost, "/admin/api/v1/proxies/nodes", nil, nil, map[string]interface{}{
					"profile":   p.Profile,
					"url":       p.URL,
					"node_name": p.NodeName,
					"region":    p.Region,
					"remark":    p.Remark,
					"enabled":   p.Enabled,
				})
			case "update_node":
				if err := mcp.RequireConfirm(p.Confirm, "ops_manage_proxies:update_node"); err != nil {
					return nil, err
				}
				if strings.TrimSpace(p.ID) == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "id is required for update_node")
				}
				payload := map[string]interface{}{}
				if p.URL != "" {
					payload["url"] = p.URL
				}
				if p.NodeName != "" {
					payload["node_name"] = p.NodeName
				}
				if p.Region != "" {
					payload["region"] = p.Region
				}
				if p.Remark != "" {
					payload["remark"] = p.Remark
				}
				if p.Enabled != nil {
					payload["enabled"] = *p.Enabled
				}
				return invokeGinJSON(ctx, admin.UpdateProxyNode, http.MethodPut, "/admin/api/v1/proxies/nodes/"+p.ID, gin.Params{{Key: "id", Value: p.ID}}, nil, payload)
			case "delete_node":
				if err := mcp.RequireConfirm(p.Confirm, "ops_manage_proxies:delete_node"); err != nil {
					return nil, err
				}
				if strings.TrimSpace(p.ID) == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "id is required for delete_node")
				}
				return invokeGinJSON(ctx, admin.DeleteProxyNode, http.MethodDelete, "/admin/api/v1/proxies/nodes/"+p.ID, gin.Params{{Key: "id", Value: p.ID}}, nil, nil)
			case "toggle_multiport":
				if err := mcp.RequireConfirm(p.Confirm, "ops_manage_proxies:toggle_multiport"); err != nil {
					return nil, err
				}
				enabled := false
				if p.Enabled != nil {
					enabled = *p.Enabled
				}
				return invokeGinJSON(ctx, admin.ToggleMultiportProxies, http.MethodPost, "/admin/api/v1/proxies/multiport/toggle", nil, nil, map[string]interface{}{
					"profile":          p.Profile,
					"enabled":          enabled,
					"migrate_strategy": p.MigrateStrategy,
				})
			case "update":
				if err := mcp.RequireConfirm(p.Confirm, "ops_manage_proxies:update"); err != nil {
					return nil, err
				}
				return invokeGinJSON(ctx, admin.UpdateProxies, http.MethodPost, "/admin/api/v1/proxies", nil, nil, map[string]interface{}{"proxies": p.Proxies, "profile": p.Profile, "persist": true})
			default:
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "unknown action: %s", p.Action)
			}
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "ops_manage_accounts",
		Description: "管理供应商号池（零明文凭据）：list / stats / probe_all / account_action / kami_login / kami_task_status。高危操作（delete/disable/kami_login）需 confirm=true",
		Scope:       mcp.ScopeOps,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Manage Provider Accounts", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]interface{}{
				"action":         map[string]interface{}{"type": "string", "enum": []string{"list", "stats", "probe_all", "account_action", "kami_login", "kami_task_status"}},
				"provider":       map[string]interface{}{"type": "string", "default": "chatgpt"},
				"account_id":     map[string]interface{}{"type": "string"},
				"account_action": map[string]interface{}{"type": "string", "description": "用于 action=account_action，如 enable/disable/delete/refresh/probe"},
				"task_id":        map[string]interface{}{"type": "string"},
				"accounts_text":  map[string]interface{}{"type": "string"},
				"confirm":        map[string]interface{}{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if admin == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "admin handler not initialized")
			}
			var p struct {
				Action        string `json:"action"`
				Provider      string `json:"provider"`
				AccountID     string `json:"account_id"`
				AccountAction string `json:"account_action"`
				TaskID        string `json:"task_id"`
				AccountsText  string `json:"accounts_text"`
				Confirm       bool   `json:"confirm"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			if strings.TrimSpace(p.Provider) == "" {
				p.Provider = "chatgpt"
			}
			params := gin.Params{{Key: "provider", Value: p.Provider}}
			switch p.Action {
			case "list":
				return invokeGinJSON(ctx, admin.ListAccounts, http.MethodGet, "/admin/api/v1/providers/"+p.Provider+"/accounts", params, nil, nil)
			case "stats":
				return invokeGinJSON(ctx, admin.ProviderStats, http.MethodGet, "/admin/api/v1/providers/"+p.Provider+"/stats", params, nil, nil)
			case "probe_all":
				return invokeGinJSON(ctx, admin.ProbeAllAccounts, http.MethodPost, "/admin/api/v1/providers/"+p.Provider+"/pool/probe-all", params, nil, map[string]interface{}{})
			case "account_action":
				if p.AccountID == "" || p.AccountAction == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "account_id and account_action are required")
				}
				actLower := strings.ToLower(strings.TrimSpace(p.AccountAction))
				if actLower == "delete" || actLower == "disable" || actLower == "remove" {
					if err := mcp.RequireConfirm(p.Confirm, "account_action:"+actLower); err != nil {
						return nil, err
					}
				}
				actParams := gin.Params{{Key: "provider", Value: p.Provider}, {Key: "id", Value: p.AccountID}}
				return invokeGinJSON(ctx, admin.AccountAction, http.MethodPost, "/admin/api/v1/providers/"+p.Provider+"/accounts/"+p.AccountID+"/action", actParams, nil, map[string]interface{}{"action": p.AccountAction})
			case "kami_login":
				if err := mcp.RequireConfirm(p.Confirm, "kami_login"); err != nil {
					return nil, err
				}
				return invokeGinJSON(ctx, admin.LoginKamiAccounts, http.MethodPost, "/admin/api/v1/providers/"+p.Provider+"/accounts/kami-login", params, nil, map[string]interface{}{"accounts_text": p.AccountsText})
			case "kami_task_status":
				if p.TaskID == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "task_id is required")
				}
				tParams := gin.Params{{Key: "provider", Value: p.Provider}, {Key: "taskID", Value: p.TaskID}}
				return invokeGinJSON(ctx, admin.KamiLoginTask, http.MethodGet, "/admin/api/v1/providers/"+p.Provider+"/accounts/kami-login/tasks/"+p.TaskID, tParams, nil, nil)
			default:
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "unknown action: %s", p.Action)
			}
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "ops_list_models",
		Description: "获取平台可用模型目录与多供应商通道列表",
		Scope:       mcp.ScopeOps,
		ReadOnly:    true,
		Annotations: &mcp.ToolAnnotations{Title: "List Models and Channels", ReadOnlyHint: mcp.BoolPtr(true), DestructiveHint: mcp.BoolPtr(false), IdempotentHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		Handler: func(ctx context.Context, _ mcp.CallContext, _ json.RawMessage) (interface{}, error) {
			if admin == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "admin handler not initialized")
			}
			models, err := invokeGinJSON(ctx, admin.ListModelsCatalog, http.MethodGet, "/admin/api/v1/models", nil, nil, nil)
			if err != nil {
				return nil, err
			}
			channels, _ := invokeGinJSON(ctx, admin.ListChannels, http.MethodGet, "/admin/api/v1/providers/channels", nil, nil, nil)
			return map[string]interface{}{
				"models":   models,
				"channels": channels,
			}, nil
		},
	})

	// 运维只读 Resources（双模读取兼容）
	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://ops/overview",
		Name:        "Platform Overview",
		Description: "平台概览与系统运行状态",
		Scope:       mcp.ScopeOps,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "ops_get_overview", json.RawMessage(`{}`))
			return res, "application/json", err
		},
	})
	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://ops/diagnostics",
		Name:        "Platform Diagnostics",
		Description: "当前平台健康诊断报告",
		Scope:       mcp.ScopeOps,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "ops_diagnostics", json.RawMessage(`{}`))
			return res, "application/json", err
		},
	})
	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://ops/logs",
		Name:        "Recent Ops Logs",
		Description: "最近 50 条运维事件日志",
		Scope:       mcp.ScopeOps,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "ops_query_logs", json.RawMessage(`{"kind":"ops","limit":50}`))
			return res, "application/json", err
		},
	})
	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://ops/models",
		Name:        "Models Catalog",
		Description: "平台可用模型目录与通道",
		Scope:       mcp.ScopeOps,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "ops_list_models", json.RawMessage(`{}`))
			return res, "application/json", err
		},
	})
}

// ─── 2. 短剧编排域 (drama) ───────────────────────────────────────────────────────

func (h *MCPHandler) registerDramaTools() {
	r := h.registry
	dh := h.deps.Drama

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_capabilities",
		Description: "获取短剧工坊支持的模型、配音、画幅与节点能力矩阵",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    true,
		Annotations: &mcp.ToolAnnotations{Title: "Drama Capabilities", ReadOnlyHint: mcp.BoolPtr(true), DestructiveHint: mcp.BoolPtr(false), IdempotentHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		Handler: func(ctx context.Context, _ mcp.CallContext, _ json.RawMessage) (interface{}, error) {
			if dh == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama handler not initialized")
			}
			return invokeGinJSON(ctx, dh.Capabilities, http.MethodGet, "/admin/api/v1/drama/capabilities", nil, nil, nil)
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_list_projects",
		Description: "列出所有短剧工程摘要（ID、标题、题材、分镜数）",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    true,
		Annotations: &mcp.ToolAnnotations{Title: "List Drama Projects", ReadOnlyHint: mcp.BoolPtr(true), DestructiveHint: mcp.BoolPtr(false), IdempotentHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		Handler: func(_ context.Context, _ mcp.CallContext, _ json.RawMessage) (interface{}, error) {
			if dh == nil || dh.db == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama engine not initialized")
			}
			var records []db.DramaProjectRecord
			_ = dh.db.Order("updated_at desc").Limit(50).Find(&records).Error
			out := make([]map[string]interface{}, 0, len(records))
			for _, rec := range records {
				out = append(out, map[string]interface{}{
					"id":         rec.ID,
					"title":      rec.Title,
					"genre":      rec.Genre,
					"revision":   rec.Revision,
					"shot_count": rec.ShotCount,
					"status":     rec.Status,
				})
			}
			return out, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_get_project",
		Description: "获取指定短剧工程的结构化 DramaProject JSON。提供 tts_shot_ids 时，仅返回指定分镜的配音状态与音频资产引用。subtitles_only=true 返回当前逐句字幕与 SRT",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    true,
		Annotations: &mcp.ToolAnnotations{Title: "Get Drama Project", ReadOnlyHint: mcp.BoolPtr(true), DestructiveHint: mcp.BoolPtr(false), IdempotentHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"project_id"},
			"properties": map[string]interface{}{
				"project_id":     map[string]interface{}{"type": "string"},
				"subtitles_only": map[string]interface{}{"type": "boolean"},
				"tts_shot_ids":   map[string]interface{}{"type": "array", "minItems": 1, "items": map[string]interface{}{"type": "string"}},
			},
		},
		Handler: func(_ context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil || dh.engine == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama engine not initialized")
			}
			var p struct {
				ProjectID     string   `json:"project_id"`
				ShotIDs       []string `json:"tts_shot_ids"`
				SubtitlesOnly bool     `json:"subtitles_only"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			if p.SubtitlesOnly && p.ShotIDs != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "subtitles_only 与 tts_shot_ids 请分别查询")
			}
			if p.ShotIDs != nil && len(p.ShotIDs) == 0 {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "tts_shot_ids 至少需要一个分镜 ID")
			}
			proj, _, _, err := dh.engine.LoadOrMigrateProject(strings.TrimSpace(p.ProjectID))
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			if p.ShotIDs != nil {
				return dramaShotAudioView(proj, p.ShotIDs)
			}
			if p.SubtitlesOnly {
				tl := drama.AssembleTimeline(proj)
				cues := tl.Subtitles
				if cues == nil {
					cues = []drama.SubtitleCue{}
				}
				return map[string]any{"project_id": proj.ID, "revision": proj.Revision, "timing": "estimated", "subtitles": cues, "srt": tl.SRT}, nil
			}
			if proj != nil && proj.Timeline.RenderedMP4 != "" {
				if localPath, ok := dh.ResolveRenderedMP4LocalPath(proj.Timeline.RenderedMP4); ok {
					proj.Timeline.RenderedMP4LocalPath = localPath
				}
			}
			return proj, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_patch_project",
		Description: "使用 RFC 6902 JSON Patch 修改短剧工程并触发下游 stale 传播（需提供 revision 乐观锁）。同镜多人对白使用 shots[].dialogue_lines，按数组顺序独立配音",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Patch Drama Project", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"project_id", "revision", "ops"},
			"properties": map[string]interface{}{
				"project_id": map[string]interface{}{"type": "string"},
				"revision":   map[string]interface{}{"type": "integer"},
				"ops":        map[string]interface{}{"type": "array"},
			},
		},
		Handler: func(_ context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil || dh.engine == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama engine not initialized")
			}
			var p struct {
				ProjectID string                 `json:"project_id"`
				Revision  int64                  `json:"revision"`
				Ops       []drama.PatchOperation `json:"ops"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			proj, layout, _, err := dh.engine.LoadOrMigrateProject(strings.TrimSpace(p.ProjectID))
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			if p.Revision != proj.Revision {
				return nil, mcp.ErrorWithCode(mcp.CodeGuardrail, "revision conflict")
			}
			updated, err := drama.ApplyJSONPatch(proj, p.Ops)
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			if err := dh.engine.SaveProjectState(p.ProjectID, proj.Revision, updated, layout); err != nil {
				if errors.Is(err, drama.ErrRevisionConflict) {
					return nil, mcp.ErrorWithCode(mcp.CodeGuardrail, "revision conflict")
				}
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "%v", err)
			}
			return updated, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_run",
		Description: "异步触发后台 DAG 引擎执行指定节点或全流水线，立即返回 run_id 句柄与本集 Muse Workspace 作用域摘要",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Run Drama Pipeline", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"project_id"},
			"properties": map[string]interface{}{
				"project_id":          map[string]interface{}{"type": "string"},
				"targets":             map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"force":               map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"until":               map[string]interface{}{"type": "string"},
				"muse_session_policy": map[string]interface{}{"type": "string", "enum": []string{"auto_isolated", "legacy_primary"}, "default": "auto_isolated"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil || dh.engine == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama engine not initialized")
			}
			var p struct {
				ProjectID         string   `json:"project_id"`
				Targets           []string `json:"targets"`
				Force             []string `json:"force"`
				Until             string   `json:"until"`
				MuseSessionPolicy string   `json:"muse_session_policy"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			pid := strings.TrimSpace(p.ProjectID)
			policy := strings.TrimSpace(p.MuseSessionPolicy)
			if policy == "" {
				policy = "auto_isolated"
			}
			runRec, dup, err := dh.engine.StartRun(ctx, pid, drama.RunOptions{
				Targets:           p.Targets,
				Force:             p.Force,
				Until:             p.Until,
				MuseSessionPolicy: policy,
			})
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			resp := map[string]interface{}{
				"run":             runRec,
				"already_running": dup,
			}
			if proj, _, _, pErr := dh.engine.LoadOrMigrateProject(pid); pErr == nil && proj != nil {
				sc := provider.ResolveMuseScope(buildDramaMuseScopeInput(proj, ""))
				scopeInfo := map[string]interface{}{
					"scope_type":          sc.ScopeType,
					"scope_key":           sc.ScopeKey,
					"series_id":           sc.SeriesID,
					"episode_id":          sc.EpisodeID,
					"workspace_dir":       sc.WorkspaceDir,
					"manifest_path":       sc.SandboxManifestURI(),
					"muse_session_policy": policy,
				}
				if store := db.NewMuseStore(dh.db); store != nil {
					if master, mErr := store.FindLatestActiveMasterByScope(sc.ScopeKey); mErr == nil && master != nil {
						scopeInfo["master_binding_id"] = master.ID
						scopeInfo["master_generation"] = master.Generation
						scopeInfo["master_account_id"] = master.AccountID
					}
				}
				resp["muse_scope"] = scopeInfo
			}
			return resp, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_get_run",
		Description: "查询短剧 DAG 后台运行任务的进度与状态",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    true,
		Annotations: &mcp.ToolAnnotations{Title: "Get Drama Run Status", ReadOnlyHint: mcp.BoolPtr(true), DestructiveHint: mcp.BoolPtr(false), IdempotentHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"project_id", "run_id"},
			"properties": map[string]interface{}{
				"project_id": map[string]interface{}{"type": "string"},
				"run_id":     map[string]interface{}{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama handler not initialized")
			}
			var p struct {
				ProjectID string `json:"project_id"`
				RunID     string `json:"run_id"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			params := gin.Params{{Key: "id", Value: p.ProjectID}, {Key: "rid", Value: p.RunID}}
			return invokeGinJSON(ctx, dh.GetRun, http.MethodGet, "/admin/api/v1/drama/projects/"+p.ProjectID+"/runs/"+p.RunID, params, nil, nil)
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_lock_node",
		Description: "锁定或解锁指定产物节点（锁定后不会被重跑或上游改动覆盖）",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Lock Drama Node", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"project_id", "node_key", "locked"},
			"properties": map[string]interface{}{
				"project_id": map[string]interface{}{"type": "string"},
				"node_key":   map[string]interface{}{"type": "string"},
				"locked":     map[string]interface{}{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil || dh.engine == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama engine not initialized")
			}
			var p struct {
				ProjectID string `json:"project_id"`
				NodeKey   string `json:"node_key"`
				Locked    bool   `json:"locked"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			proj, err := dh.SetNodeLockedInternal(ctx, strings.TrimSpace(p.ProjectID), strings.TrimSpace(p.NodeKey), p.Locked)
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			return map[string]interface{}{
				"revision": proj.Revision,
				"node_key": p.NodeKey,
				"locked":   p.Locked,
			}, nil
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_delete_project",
		Description: "删除指定短剧工程（破坏性操作，必须显式传入 confirm=true）",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Delete Drama Project", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"project_id", "confirm"},
			"properties": map[string]interface{}{
				"project_id": map[string]interface{}{"type": "string"},
				"confirm":    map[string]interface{}{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama handler not initialized")
			}
			var p struct {
				ProjectID string `json:"project_id"`
				Confirm   bool   `json:"confirm"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			if err := mcp.RequireConfirm(p.Confirm, "drama_delete_project:"+p.ProjectID); err != nil {
				return nil, err
			}
			params := gin.Params{{Key: "id", Value: p.ProjectID}}
			return invokeGinJSON(ctx, dh.DeleteProject, http.MethodDelete, "/admin/api/v1/drama/projects/"+p.ProjectID, params, nil, nil)
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "drama_export_mp4",
		Description: "导出短剧工程最终 MP4 成片：若已渲染则校验并落盘返回 local_file_path 与视频元数据；若未渲染且配置了 RENDER_SERVICE_URL 可同步渲染；未配置渲染器时返回明确提示",
		Scope:       mcp.ScopeDrama,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Export Drama MP4", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"project_id"},
			"properties": map[string]interface{}{
				"project_id":        map[string]interface{}{"type": "string"},
				"render_if_missing": map[string]interface{}{"type": "boolean", "default": true},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if dh == nil || dh.engine == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "drama engine not initialized")
			}
			var p struct {
				ProjectID       string `json:"project_id"`
				RenderIfMissing *bool  `json:"render_if_missing"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			pid := strings.TrimSpace(p.ProjectID)
			if pid == "" {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "project_id is required")
			}
			renderIfMissing := true
			if p.RenderIfMissing != nil {
				renderIfMissing = *p.RenderIfMissing
			}
			res, err := dh.ExportProjectMP4(ctx, pid, renderIfMissing)
			if err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
			}
			return res, nil
		},
	})

	h.registerExtendedDramaTools()

	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://drama/capabilities",
		Name:        "Drama Capabilities",
		Description: "短剧工坊能力矩阵",
		Scope:       mcp.ScopeDrama,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "drama_capabilities", json.RawMessage(`{}`))
			return res, "application/json", err
		},
	})
	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://drama/projects",
		Name:        "Drama Projects",
		Description: "短剧工程列表",
		Scope:       mcp.ScopeDrama,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "drama_list_projects", json.RawMessage(`{}`))
			return res, "application/json", err
		},
	})
}

// ─── 3. 产品创作与工坊域 (studio) ───────────────────────────────────────────────

func (h *MCPHandler) registerStudioTools() {
	r := h.registry
	admin := h.deps.Admin
	gallery := h.deps.Gallery
	media := h.deps.MediaLibrary
	video := h.deps.Video
	audio := h.deps.Audio
	chatWB := h.deps.ChatWork

	r.RegisterTool(mcp.ToolDef{
		Name:        "studio_gallery",
		Description: "图像画廊管理：list / favorite / update_metadata / delete / clear（delete 与 clear 需 confirm=true）",
		Scope:       mcp.ScopeStudio,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Gallery Works", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]interface{}{
				"action":   map[string]interface{}{"type": "string", "enum": []string{"list", "favorite", "update_metadata", "delete", "clear"}},
				"id":       map[string]interface{}{"type": "string"},
				"query":    map[string]interface{}{"type": "string"},
				"limit":    map[string]interface{}{"type": "integer", "default": 20},
				"category": map[string]interface{}{"type": "string"},
				"tags":     map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"confirm":  map[string]interface{}{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if gallery == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "gallery handler not initialized")
			}
			var p struct {
				Action   string   `json:"action"`
				ID       string   `json:"id"`
				Query    string   `json:"query"`
				Limit    int      `json:"limit"`
				Category string   `json:"category"`
				Tags     []string `json:"tags"`
				Confirm  bool     `json:"confirm"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			switch p.Action {
			case "list":
				if strings.TrimSpace(p.Query) != "" {
					limit := p.Limit
					if limit <= 0 {
						limit = 20
					}
					return map[string]interface{}{"works": gallery.SearchWorks(p.Query, limit)}, nil
				}
				return invokeGinJSON(ctx, gallery.ListWorks, http.MethodGet, "/admin/api/v1/gallery", nil, nil, nil)
			case "favorite":
				if p.ID == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "id is required")
				}
				return invokeGinJSON(ctx, gallery.ToggleFavorite, http.MethodPut, "/admin/api/v1/gallery/"+p.ID+"/favorite", gin.Params{{Key: "id", Value: p.ID}}, nil, map[string]interface{}{})
			case "update_metadata":
				if p.ID == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "id is required")
				}
				return invokeGinJSON(ctx, gallery.UpdateMetadata, http.MethodPut, "/admin/api/v1/gallery/"+p.ID+"/metadata", gin.Params{{Key: "id", Value: p.ID}}, nil, map[string]interface{}{"category": p.Category, "tags": p.Tags})
			case "delete":
				if p.ID == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "id is required")
				}
				if err := mcp.RequireConfirm(p.Confirm, "studio_gallery:delete:"+p.ID); err != nil {
					return nil, err
				}
				return invokeGinJSON(ctx, gallery.DeleteWork, http.MethodDelete, "/admin/api/v1/gallery/"+p.ID, gin.Params{{Key: "id", Value: p.ID}}, nil, nil)
			case "clear":
				if err := mcp.RequireConfirm(p.Confirm, "studio_gallery:clear"); err != nil {
					return nil, err
				}
				return invokeGinJSON(ctx, gallery.ClearWorks, http.MethodDelete, "/admin/api/v1/gallery", nil, nil, nil)
			default:
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "unknown action: %s", p.Action)
			}
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "studio_prompts",
		Description: "提示词广场与智能扩写：list / expand / video_expand / favorites / toggle_favorite",
		Scope:       mcp.ScopeStudio,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Prompt Plaza", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]interface{}{
				"action":    map[string]interface{}{"type": "string", "enum": []string{"list", "expand", "video_expand", "favorites", "toggle_favorite"}},
				"prompt":    map[string]interface{}{"type": "string"},
				"style":     map[string]interface{}{"type": "string"},
				"prompt_id": map[string]interface{}{"type": "string"},
				"query":     map[string]interface{}{"type": "string"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			var p struct {
				Action   string `json:"action"`
				Prompt   string `json:"prompt"`
				Style    string `json:"style"`
				PromptID string `json:"prompt_id"`
				Query    string `json:"query"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			switch p.Action {
			case "list":
				if admin == nil {
					return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "admin handler not initialized")
				}
				q := url.Values{}
				if p.Query != "" {
					q.Set("q", p.Query)
				}
				return invokeGinJSON(ctx, admin.ListPrompts, http.MethodGet, "/admin/api/v1/prompts", nil, q, nil)
			case "expand":
				if admin == nil {
					return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "admin handler not initialized")
				}
				return invokeGinJSON(ctx, admin.ExpandPrompt, http.MethodPost, "/admin/api/v1/prompts/expand", nil, nil, map[string]interface{}{"prompt": p.Prompt, "style": p.Style})
			case "video_expand":
				if admin == nil {
					return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "admin handler not initialized")
				}
				return invokeGinJSON(ctx, admin.ExpandVideoPrompt, http.MethodPost, "/admin/api/v1/prompts/video-expand", nil, nil, map[string]interface{}{"prompt": p.Prompt, "style": p.Style})
			case "favorites":
				if gallery == nil {
					return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "gallery handler not initialized")
				}
				return invokeGinJSON(ctx, gallery.ListPromptFavorites, http.MethodGet, "/admin/api/v1/prompts/favorites", nil, nil, nil)
			case "toggle_favorite":
				if gallery == nil {
					return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "gallery handler not initialized")
				}
				return invokeGinJSON(ctx, gallery.TogglePromptFavorite, http.MethodPost, "/admin/api/v1/prompts/favorites/toggle", nil, nil, map[string]interface{}{"prompt_id": p.PromptID})
			default:
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "unknown action: %s", p.Action)
			}
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "studio_media_assets",
		Description: "跨工坊系统媒体资产库与网页媒体爬虫：list / crawl / import",
		Scope:       mcp.ScopeStudio,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Media Assets & Crawler", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]interface{}{
				"action": map[string]interface{}{"type": "string", "enum": []string{"list", "crawl", "import"}},
				"query":  map[string]interface{}{"type": "string"},
				"kind":   map[string]interface{}{"type": "string", "enum": []string{"all", "image", "audio", "video"}},
				"url":    map[string]interface{}{"type": "string"},
				"title":  map[string]interface{}{"type": "string"},
				"limit":  map[string]interface{}{"type": "integer", "default": 20},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if media == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "media library handler not initialized")
			}
			var p struct {
				Action string `json:"action"`
				Query  string `json:"query"`
				Kind   string `json:"kind"`
				URL    string `json:"url"`
				Title  string `json:"title"`
				Limit  int    `json:"limit"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			switch p.Action {
			case "list":
				q := url.Values{}
				if p.Query != "" {
					q.Set("q", p.Query)
				}
				if p.Kind != "" {
					q.Set("kind", p.Kind)
				}
				if p.Limit > 0 {
					q.Set("limit", fmt.Sprintf("%d", p.Limit))
				}
				return invokeGinJSON(ctx, media.ListSystemAssets, http.MethodGet, "/admin/api/v1/media/assets", nil, q, nil)
			case "crawl":
				return invokeGinJSON(ctx, media.CrawlMedia, http.MethodPost, "/admin/api/v1/media/crawl", nil, nil, map[string]interface{}{"query": p.Query, "kind": p.Kind, "limit": p.Limit})
			case "import":
				return invokeGinJSON(ctx, media.ImportCrawledMedia, http.MethodPost, "/admin/api/v1/media/crawl-import", nil, nil, map[string]interface{}{"url": p.URL, "kind": p.Kind, "title": p.Title})
			default:
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "unknown action: %s", p.Action)
			}
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "studio_video_tasks",
		Description: "多模态视频生成与任务管理：generate / get_task / wait_task / export_artifact / list / list_models / rescue / delete / clear / muse_session（支持 series_id/project_id/episode_id/shot_id/batch_id/workspace_refs 会话与 Workspace 隔离透传；delete 与 clear 需 confirm=true）",
		Scope:       mcp.ScopeStudio,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Video Generation & Tasks", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]interface{}{
				"action":                   map[string]interface{}{"type": "string", "enum": []string{"generate", "get_task", "wait_task", "export_artifact", "list", "list_models", "rescue", "delete", "clear", "muse_session"}},
				"task_id":                  map[string]interface{}{"type": "string"},
				"prompt":                   map[string]interface{}{"type": "string"},
				"model":                    map[string]interface{}{"type": "string"},
				"image_url":                map[string]interface{}{"type": "string"},
				"audio_url":                map[string]interface{}{"type": "string"},
				"duration":                 map[string]interface{}{"type": "integer"},
				"aspect_ratio":             map[string]interface{}{"type": "string", "description": "如 9:16、16:9、1:1"},
				"resolution":               map[string]interface{}{"type": "string", "description": "如 720x1280、1280x720、1024x1024"},
				"no_mock_fallback":         map[string]interface{}{"type": "boolean"},
				"series_id":                map[string]interface{}{"type": "string"},
				"project_id":               map[string]interface{}{"type": "string"},
				"episode_id":               map[string]interface{}{"type": "string"},
				"episode_number":           map[string]interface{}{"type": "integer"},
				"shot_id":                  map[string]interface{}{"type": "string"},
				"batch_id":                 map[string]interface{}{"type": "string"},
				"root_task_id":             map[string]interface{}{"type": "string"},
				"scope_key":                map[string]interface{}{"type": "string"},
				"muse_session_mode":        map[string]interface{}{"type": "string", "enum": []string{"auto", "sidechat", "master", "legacy"}, "default": "auto"},
				"workspace_dir":            map[string]interface{}{"type": "string"},
				"workspace_refs":           map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"required_vault_asset_ids": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"preferred_account_id":     map[string]interface{}{"type": "string"},
				"account_id":               map[string]interface{}{"type": "string"},
				"binding_id":               map[string]interface{}{"type": "string"},
				"create_sidechat":          map[string]interface{}{"type": "boolean", "default": false},
				"force_new":                map[string]interface{}{"type": "boolean", "default": false},
				"refresh_remote":           map[string]interface{}{"type": "boolean", "default": false},
				"timeout_sec":              map[string]interface{}{"type": "integer", "default": 120},
				"ensure_local":             map[string]interface{}{"type": "boolean", "default": false},
				"query":                    map[string]interface{}{"type": "string"},
				"limit":                    map[string]interface{}{"type": "integer", "default": 20},
				"confirm":                  map[string]interface{}{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if video == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "video handler not initialized")
			}
			var p struct {
				Action                string   `json:"action"`
				TaskID                string   `json:"task_id"`
				Prompt                string   `json:"prompt"`
				Model                 string   `json:"model"`
				ImageURL              string   `json:"image_url"`
				AudioURL              string   `json:"audio_url"`
				Duration              int      `json:"duration"`
				AspectRatio           string   `json:"aspect_ratio"`
				Resolution            string   `json:"resolution"`
				NoMockFallback        bool     `json:"no_mock_fallback"`
				SeriesID              string   `json:"series_id"`
				ProjectID             string   `json:"project_id"`
				EpisodeID             string   `json:"episode_id"`
				EpisodeNumber         int      `json:"episode_number"`
				ShotID                string   `json:"shot_id"`
				BatchID               string   `json:"batch_id"`
				RootTaskID            string   `json:"root_task_id"`
				ScopeKey              string   `json:"scope_key"`
				MuseSessionMode       string   `json:"muse_session_mode"`
				WorkspaceDir          string   `json:"workspace_dir"`
				WorkspaceRefs         []string `json:"workspace_refs"`
				RequiredVaultAssetIDs []string `json:"required_vault_asset_ids"`
				PreferredAccountID    string   `json:"preferred_account_id"`
				AccountID             string   `json:"account_id"`
				BindingID             string   `json:"binding_id"`
				CreateSideChat        bool     `json:"create_sidechat"`
				ForceNew              bool     `json:"force_new"`
				RefreshRemote         bool     `json:"refresh_remote"`
				TimeoutSec            int      `json:"timeout_sec"`
				EnsureLocal           bool     `json:"ensure_local"`
				Query                 string   `json:"query"`
				Limit                 int      `json:"limit"`
				Confirm               bool     `json:"confirm"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			switch p.Action {
			case "generate":
				if strings.TrimSpace(p.Prompt) == "" && strings.TrimSpace(p.ImageURL) == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "prompt or image_url is required")
				}
				task, err := video.SubmitVideoTaskInternal(VideoGenerationRequest{
					Prompt:                p.Prompt,
					Model:                 p.Model,
					ImageURL:              p.ImageURL,
					AudioURL:              p.AudioURL,
					Duration:              p.Duration,
					AspectRatio:           p.AspectRatio,
					Resolution:            p.Resolution,
					NoMockFallback:        p.NoMockFallback,
					SeriesID:              p.SeriesID,
					ProjectID:             p.ProjectID,
					EpisodeID:             p.EpisodeID,
					EpisodeNumber:         p.EpisodeNumber,
					ShotID:                p.ShotID,
					BatchID:               p.BatchID,
					RootTaskID:            p.RootTaskID,
					ScopeKey:              p.ScopeKey,
					MuseSessionMode:       p.MuseSessionMode,
					WorkspaceDir:          p.WorkspaceDir,
					WorkspaceRefs:         p.WorkspaceRefs,
					RequiredVaultAssetIDs: p.RequiredVaultAssetIDs,
					MuseBindingID:         p.BindingID,
					PreferredAccountID:    firstNonEmptyString(p.PreferredAccountID, p.AccountID),
				})
				if err != nil {
					if errors.Is(err, ErrNoVideoProvider) {
						return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
					}
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
				}
				return task, nil
			case "get_task":
				if p.TaskID == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "task_id is required")
				}
				task, ok := video.GetVideoTaskEnriched(p.TaskID)
				if !ok {
					return nil, mcp.ErrorWithCode(mcp.CodeToolError, "video task not found: %s", p.TaskID)
				}
				return task, nil
			case "wait_task":
				if p.TaskID == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "task_id is required")
				}
				timeoutSec := p.TimeoutSec
				if timeoutSec <= 0 {
					timeoutSec = 120
				}
				if timeoutSec > 300 {
					timeoutSec = 300
				}
				waitCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
				defer cancel()
				ticker := time.NewTicker(500 * time.Millisecond)
				defer ticker.Stop()

				for {
					task, ok := video.GetVideoTaskEnriched(p.TaskID)
					if !ok {
						return nil, mcp.ErrorWithCode(mcp.CodeToolError, "video task not found: %s", p.TaskID)
					}
					switch task.Status {
					case "SUCCEEDED":
						if p.EnsureLocal {
							if _, err := video.EnsureVideoLocal(waitCtx, p.TaskID); err != nil {
								return nil, mcp.ErrorWithCode(mcp.CodeToolError, "ensure local artifact failed: %v", err)
							}
							task, _ = video.GetVideoTaskEnriched(p.TaskID)
						}
						return task, nil
					case "FAILED":
						return nil, mcp.ErrorWithCode(mcp.CodeToolError, "video task failed: %s", task.ErrorMsg)
					}
					select {
					case <-waitCtx.Done():
						if ctx.Err() != nil {
							return nil, mcp.ErrorWithCode(mcp.CodeToolError, "wait_task cancelled: %v", ctx.Err())
						}
						return map[string]interface{}{
							"timed_out": true,
							"task":      task,
						}, nil
					case <-ticker.C:
					}
				}
			case "export_artifact":
				if p.TaskID == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "task_id is required")
				}
				art, err := video.EnsureVideoLocal(ctx, p.TaskID)
				if err != nil {
					return nil, mcp.ErrorWithCode(mcp.CodeToolError, "%v", err)
				}
				return art, nil
			case "list_models":
				return map[string]interface{}{"models": video.BuildVideoModelsList()}, nil
			case "list":
				limit := p.Limit
				if limit <= 0 {
					limit = 20
				}
				return map[string]interface{}{
					"tasks": video.ListTasksFiltered(VideoTaskFilter{
						Query:     p.Query,
						ProjectID: p.ProjectID,
						SeriesID:  p.SeriesID,
						EpisodeID: p.EpisodeID,
						ShotID:    p.ShotID,
						BatchID:   p.BatchID,
						Limit:     limit,
					}),
				}, nil
			case "muse_session":
				return h.handleStudioVideoMuseSession(ctx, video, p.AccountID, p.PreferredAccountID, p.ScopeKey, p.SeriesID, p.ProjectID, p.EpisodeID, p.EpisodeNumber, p.ShotID, p.BatchID, p.RootTaskID, p.WorkspaceDir, p.WorkspaceRefs, p.RequiredVaultAssetIDs, p.CreateSideChat, p.ForceNew, p.RefreshRemote)
			case "rescue":
				if p.TaskID == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "task_id is required")
				}
				return invokeGinJSON(ctx, video.RescueTask, http.MethodPost, "/admin/api/v1/multimodal/video-tasks/"+p.TaskID+"/rescue", gin.Params{{Key: "id", Value: p.TaskID}}, nil, map[string]interface{}{})
			case "delete":
				if p.TaskID == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "task_id is required")
				}
				if err := mcp.RequireConfirm(p.Confirm, "studio_video_tasks:delete:"+p.TaskID); err != nil {
					return nil, err
				}
				return invokeGinJSON(ctx, video.DeleteTask, http.MethodDelete, "/admin/api/v1/multimodal/video-tasks/"+p.TaskID, gin.Params{{Key: "id", Value: p.TaskID}}, nil, nil)
			case "clear":
				if err := mcp.RequireConfirm(p.Confirm, "studio_video_tasks:clear"); err != nil {
					return nil, err
				}
				return invokeGinJSON(ctx, video.ClearTasks, http.MethodDelete, "/admin/api/v1/multimodal/video-tasks", nil, nil, nil)
			default:
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "unknown action: %s", p.Action)
			}
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "studio_audio",
		Description: "音频与 TTS 工坊：list_voices（音色列表，purpose=drama 时含可用定制音色）/ history（历史记录）/ tts（语音合成，返回 base64 音频摘要）",
		Scope:       mcp.ScopeStudio,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Audio & TTS Studio", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]interface{}{
				"action":  map[string]interface{}{"type": "string", "enum": []string{"list_voices", "history", "tts"}},
				"purpose": map[string]interface{}{"type": "string", "enum": []string{"drama"}},
				"input":   map[string]interface{}{"type": "string"},
				"voice":   map[string]interface{}{"type": "string"},
				"model":   map[string]interface{}{"type": "string"},
				"speed":   map[string]interface{}{"type": "number"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if audio == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "audio handler not initialized")
			}
			var p struct {
				Action  string  `json:"action"`
				Purpose string  `json:"purpose"`
				Input   string  `json:"input"`
				Voice   string  `json:"voice"`
				Model   string  `json:"model"`
				Speed   float64 `json:"speed"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			switch p.Action {
			case "list_voices":
				if p.Purpose == "drama" {
					return audio.listDramaVoices(ctx)
				}
				if p.Purpose != "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "unknown voice purpose")
				}
				return invokeGinJSON(ctx, audio.ListVoices, http.MethodGet, "/v1/audio/voices", nil, nil, nil)
			case "history":
				return invokeGinJSON(ctx, audio.ListAudioHistory, http.MethodGet, "/admin/api/v1/multimodal/audio-history", nil, nil, nil)
			case "tts":
				if strings.TrimSpace(p.Input) == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "input is required")
				}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				payload, _ := json.Marshal(map[string]interface{}{
					"input": p.Input,
					"voice": p.Voice,
					"model": p.Model,
					"speed": p.Speed,
				})
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/audio/speech", bytes.NewReader(payload))
				if err != nil {
					return nil, err
				}
				req.Header.Set("Content-Type", "application/json")
				c.Request = req
				audio.TTS(c)
				if rec.Code >= http.StatusBadRequest {
					return nil, mcp.ErrorWithCode(mcp.CodeToolError, "tts failed (%d): %s", rec.Code, rec.Body.String())
				}
				raw := rec.Body.Bytes()
				return map[string]interface{}{
					"content_type": rec.Header().Get("Content-Type"),
					"bytes":        len(raw),
					"audio_base64": base64.StdEncoding.EncodeToString(raw),
				}, nil
			default:
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "unknown action: %s", p.Action)
			}
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "studio_chat_workbench",
		Description: "对话工作台与知识检索：list_conversations / get_conversation / search / list_presets / save_preset",
		Scope:       mcp.ScopeStudio,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "Chat Workbench", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(false)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]interface{}{
				"action":          map[string]interface{}{"type": "string", "enum": []string{"list_conversations", "get_conversation", "search", "list_presets", "save_preset"}},
				"conversation_id": map[string]interface{}{"type": "string"},
				"query":           map[string]interface{}{"type": "string"},
				"preset":          map[string]interface{}{"type": "object"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			if chatWB == nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInternalError, "chat workbench handler not initialized")
			}
			var p struct {
				Action         string                 `json:"action"`
				ConversationID string                 `json:"conversation_id"`
				Query          string                 `json:"query"`
				Preset         map[string]interface{} `json:"preset"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "%v", err)
			}
			switch p.Action {
			case "list_conversations":
				return invokeGinJSON(ctx, chatWB.ListConversations, http.MethodGet, "/admin/api/v1/chat/conversations", nil, nil, nil)
			case "get_conversation":
				if p.ConversationID == "" {
					return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "conversation_id is required")
				}
				return invokeGinJSON(ctx, chatWB.GetConversation, http.MethodGet, "/admin/api/v1/chat/conversations/"+p.ConversationID, gin.Params{{Key: "id", Value: p.ConversationID}}, nil, nil)
			case "search":
				q := url.Values{}
				q.Set("q", p.Query)
				return invokeGinJSON(ctx, chatWB.SearchChat, http.MethodGet, "/admin/api/v1/chat/search", nil, q, nil)
			case "list_presets":
				return invokeGinJSON(ctx, chatWB.ListPresets, http.MethodGet, "/admin/api/v1/chat/presets", nil, nil, nil)
			case "save_preset":
				return invokeGinJSON(ctx, chatWB.SavePreset, http.MethodPost, "/admin/api/v1/chat/presets", nil, nil, p.Preset)
			default:
				return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "unknown action: %s", p.Action)
			}
		},
	})

	r.RegisterTool(mcp.ToolDef{
		Name:        "studio_asset_vault",
		Description: "统一用户收藏与创意资产库：list / search / get / create / fetch_url / update / delete / list_collections / create_collection / sync_to_muse_workspace（支持 scene/prop、local_path、image_base64、gallery_work_id、sub_images 复合图组、bind_to_drama 与 Muse Workspace 懒同步；delete 需 confirm=true）",
		Scope:       mcp.ScopeStudio,
		ReadOnly:    false,
		Annotations: &mcp.ToolAnnotations{Title: "User Asset Vault", ReadOnlyHint: mcp.BoolPtr(false), DestructiveHint: mcp.BoolPtr(true)},
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]interface{}{
				"action":           map[string]interface{}{"type": "string", "enum": []string{"list", "search", "get", "create", "fetch_url", "update", "delete", "list_collections", "create_collection", "sync_to_muse_workspace"}},
				"id":               map[string]interface{}{"type": "string"},
				"type":             map[string]interface{}{"type": "string", "enum": []string{"all", "prompt", "image", "video", "audio", "character", "scene", "prop", "text", "file"}},
				"sub_type":         map[string]interface{}{"type": "string"},
				"title":            map[string]interface{}{"type": "string"},
				"description":      map[string]interface{}{"type": "string"},
				"content":          map[string]interface{}{"type": "string"},
				"negative_prompt":  map[string]interface{}{"type": "string"},
				"variables_json":   map[string]interface{}{"type": "string"},
				"meta_json":        map[string]interface{}{"type": "string"},
				"collection_id":    map[string]interface{}{"type": "string"},
				"collection_name":  map[string]interface{}{"type": "string"},
				"name":             map[string]interface{}{"type": "string"},
				"tags":             map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"url":              map[string]interface{}{"type": "string"},
				"local_path":       map[string]interface{}{"type": "string"},
				"image_base64":     map[string]interface{}{"type": "string"},
				"b64_json":         map[string]interface{}{"type": "string"},
				"gallery_work_id":  map[string]interface{}{"type": "string"},
				"sub_images":       map[string]interface{}{"type": "array"},
				"bind_to_drama":    map[string]interface{}{"type": "object"},
				"scope_key":        map[string]interface{}{"type": "string"},
				"series_id":        map[string]interface{}{"type": "string"},
				"project_id":       map[string]interface{}{"type": "string"},
				"episode_id":       map[string]interface{}{"type": "string"},
				"episode_number":   map[string]interface{}{"type": "integer"},
				"batch_id":         map[string]interface{}{"type": "string"},
				"account_id":       map[string]interface{}{"type": "string"},
				"vault_asset_ids":  map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"include_manifest": map[string]interface{}{"type": "boolean", "default": true},
				"query":            map[string]interface{}{"type": "string"},
				"pinned":           map[string]interface{}{"type": "boolean"},
				"favorite":         map[string]interface{}{"type": "boolean"},
				"limit":            map[string]interface{}{"type": "integer", "default": 20},
				"confirm":          map[string]interface{}{"type": "boolean"},
			},
		},
		Handler: func(ctx context.Context, _ mcp.CallContext, args json.RawMessage) (interface{}, error) {
			return h.handleStudioAssetVaultTool(ctx, args)
		},
	})

	h.registerStudioImageTools()

	// 创作域只读 Resources
	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://studio/asset-vault",
		Name:        "User Asset Vault",
		Description: "统一用户收藏与创意资产库（提示词/图片/视频/音频/角色/文件）",
		Scope:       mcp.ScopeStudio,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "studio_asset_vault", json.RawMessage(`{"action":"list","limit":20}`))
			return res, "application/json", err
		},
	})
	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://studio/asset-collections",
		Name:        "User Asset Collections",
		Description: "用户资产合集列表",
		Scope:       mcp.ScopeStudio,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "studio_asset_vault", json.RawMessage(`{"action":"list_collections"}`))
			return res, "application/json", err
		},
	})
	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://studio/gallery",
		Name:        "Gallery Works",
		Description: "图像工坊作品列表",
		Scope:       mcp.ScopeStudio,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "studio_gallery", json.RawMessage(`{"action":"list"}`))
			return res, "application/json", err
		},
	})
	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://studio/media-assets",
		Name:        "System Media Assets",
		Description: "跨工坊系统媒体资产库",
		Scope:       mcp.ScopeStudio,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "studio_media_assets", json.RawMessage(`{"action":"list","limit":20}`))
			return res, "application/json", err
		},
	})
	r.RegisterResource(mcp.ResourceDef{
		URI:         "ai-web-free://studio/video-tasks",
		Name:        "Video Tasks",
		Description: "视频生成任务队列快照",
		Scope:       mcp.ScopeStudio,
		Handler: func(ctx context.Context, callCtx mcp.CallContext) (interface{}, string, error) {
			res, err := r.CallTool(ctx, callCtx, "studio_video_tasks", json.RawMessage(`{"action":"list","limit":20}`))
			return res, "application/json", err
		},
	})
}
