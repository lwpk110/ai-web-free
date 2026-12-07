package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ai-web-free/internal/db"
	"ai-web-free/internal/storage"

	"github.com/gin-gonic/gin"
)

func TestAssetVaultSceneAndPropFirstClassTypes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	gdb, err := db.InitDB(":memory:")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	mem := storage.NewMemoryStorageEngine()
	av := NewAssetVaultHandler(gdb, mem, nil, nil, nil)

	r := gin.New()
	r.GET("/admin/api/v1/assets", av.ListAssets)
	r.GET("/admin/api/v1/assets/:id", av.GetAsset)
	r.POST("/admin/api/v1/assets", av.CreateAsset)
	r.POST("/admin/api/v1/assets/bundle", av.CreateAssetBundle)

	tinyPNG := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nSCENE_IMG_MOCK"))

	// 1. Create composite scene asset bundle with attachments + cover_url.
	sceneBundleBody := `{
		"primary": {
			"type": "scene",
			"sub_type": "interior",
			"title": "太虚仙宫大殿",
			"content": "悬浮玉石主殿，蟠龙金柱，仙雾缭绕",
			"meta_json": "{\"visual_anchors\":[\"蟠龙金柱\",\"白玉阶\"],\"lighting_variant\":\"晨曦金光\"}",
			"tags": ["国漫", "仙侠"]
		},
		"attachments": [
			{"type": "image", "sub_type": "scene_ref", "title": "空景正面", "b64_json": "` + tinyPNG + `", "mime_type": "image/png", "is_cover": true}
		]
	}`
	req1 := httptest.NewRequest(http.MethodPost, "/admin/api/v1/assets/bundle", bytes.NewBufferString(sceneBundleBody))
	req1.Header.Set("Content-Type", "application/json")
	resp1 := httptest.NewRecorder()
	r.ServeHTTP(resp1, req1)
	if resp1.Code != http.StatusCreated && resp1.Code != http.StatusOK {
		t.Fatalf("create scene bundle failed: %d %s", resp1.Code, resp1.Body.String())
	}
	var sceneOut struct {
		Asset       UserAssetResponse   `json:"asset"`
		Attachments []UserAssetResponse `json:"attachments"`
	}
	if err := json.Unmarshal(resp1.Body.Bytes(), &sceneOut); err != nil {
		t.Fatalf("decode scene bundle: %v", err)
	}
	if sceneOut.Asset.Type != "scene" || sceneOut.Asset.CoverURL == "" || len(sceneOut.Attachments) != 1 {
		t.Fatalf("unexpected scene bundle response: %+v", sceneOut)
	}

	// 2. Create prop asset.
	propBody := `{
		"type": "prop",
		"sub_type": "narrative_prop",
		"title": "青霜古剑",
		"content": "三尺青锋，剑柄镶嵌玄冰玉髓",
		"meta_json": "{\"state_variants\":\"未出鞘 / 灵力激活发光\",\"scale_ref\":\"单手持握，约1.05米\"}",
		"tags": ["法宝", "道具"]
	}`
	req2 := httptest.NewRequest(http.MethodPost, "/admin/api/v1/assets", bytes.NewBufferString(propBody))
	req2.Header.Set("Content-Type", "application/json")
	resp2 := httptest.NewRecorder()
	r.ServeHTTP(resp2, req2)
	if resp2.Code != http.StatusCreated && resp2.Code != http.StatusOK {
		t.Fatalf("create prop failed: %d %s", resp2.Code, resp2.Body.String())
	}

	// 3. Filter list by type=scene and verify type_counts includes scene & prop.
	req3 := httptest.NewRequest(http.MethodGet, "/admin/api/v1/assets?type=scene", nil)
	resp3 := httptest.NewRecorder()
	r.ServeHTTP(resp3, req3)
	if resp3.Code != http.StatusOK {
		t.Fatalf("list scenes failed: %d %s", resp3.Code, resp3.Body.String())
	}
	var listOut struct {
		Items      []UserAssetResponse `json:"items"`
		TypeCounts map[string]int64    `json:"type_counts"`
	}
	if err := json.Unmarshal(resp3.Body.Bytes(), &listOut); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listOut.Items) != 1 || listOut.Items[0].Type != "scene" || listOut.Items[0].CoverURL == "" {
		t.Fatalf("expected 1 scene with cover_url, got %+v", listOut.Items)
	}
	if listOut.TypeCounts["scene"] != 1 || listOut.TypeCounts["prop"] != 1 {
		t.Fatalf("expected type_counts scene=1 prop=1, got %+v", listOut.TypeCounts)
	}
}
