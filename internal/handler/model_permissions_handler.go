package handler

import (
	"context"
	"net/http"
	"strconv"

	"ai-web-free/internal/provider"

	"github.com/gin-gonic/gin"
)

type modelPermissionManager interface {
	ListModelPermissions(ctx context.Context, id, scope, name string, pageNo, pageSize int) (provider.DashScopeModelPermissionPage, error)
	UpdateModelInferencePermissions(ctx context.Context, id string, updates []provider.DashScopeModelInferenceUpdate) (map[string]interface{}, error)
}

func (h *AdminHandler) modelPermissionManager(c *gin.Context) (modelPermissionManager, bool) {
	providerID := c.Param("provider")
	p, ok := h.registry.Get(providerID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"message": "未找到供应商插件: " + providerID}})
		return nil, false
	}
	mgr, ok := p.(modelPermissionManager)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "供应商 " + providerID + " 不支持模型权限管理"}})
		return nil, false
	}
	return mgr, true
}

// ListAccountModelPermissions GET /admin/api/v1/providers/:provider/accounts/:id/model-permissions
func (h *AdminHandler) ListAccountModelPermissions(c *gin.Context) {
	mgr, ok := h.modelPermissionManager(c)
	if !ok {
		return
	}
	pageNo, _ := strconv.Atoi(c.Query("page_no"))
	pageSize, _ := strconv.Atoi(c.Query("page_size"))
	page, err := mgr.ListModelPermissions(c.Request.Context(), c.Param("id"), c.Query("scope"), c.Query("name"), pageNo, pageSize)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"provider": c.Param("provider"), "result": page})
}

// UpdateAccountModelPermissions POST /admin/api/v1/providers/:provider/accounts/:id/model-permissions
func (h *AdminHandler) UpdateAccountModelPermissions(c *gin.Context) {
	mgr, ok := h.modelPermissionManager(c)
	if !ok {
		return
	}
	var body struct {
		Models []provider.DashScopeModelInferenceUpdate `json:"models"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": "请求 JSON 格式无效: " + err.Error()}})
		return
	}
	res, err := mgr.UpdateModelInferencePermissions(c.Request.Context(), c.Param("id"), body.Models)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": err.Error()}})
		return
	}
	if al := h.auditLog(); al != nil {
		al.RecordEvent("/admin/api/v1/providers/"+c.Param("provider")+"/accounts/"+c.Param("id")+"/model-permissions", "", "", "model_permissions_updated", "")
	}
	c.JSON(http.StatusOK, gin.H{"provider": c.Param("provider"), "result": res})
}
