package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-web-free/internal/db"
	"ai-web-free/internal/promptplaza"
	"ai-web-free/internal/storage"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openAssetTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "asset_vault_test.db")
	gdb, err := gorm.Open(sqlite.Open(dbPath+"?_pragma=busy_timeout(5000)"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
		NowFunc: func() time.Time {
			return time.Now().UTC()
		},
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if sqlDB, err := gdb.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	if err := gdb.AutoMigrate(db.CoreModels()...); err != nil {
		t.Fatalf("AutoMigrate CoreModels: %v", err)
	}
	return gdb
}

func setupAssetVaultRouter(t *testing.T, gdb *gorm.DB, eng storage.StorageEngine, plaza *promptplaza.Manager) (*gin.Engine, *AssetVaultHandler) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h := NewAssetVaultHandler(gdb, eng, plaza, nil, nil)
	r := gin.New()
	admin := r.Group("/admin/api/v1")
	{
		admin.GET("/asset-collections", h.ListCollections)
		admin.POST("/asset-collections", h.CreateCollection)
		admin.PUT("/asset-collections/:id", h.UpdateCollection)
		admin.DELETE("/asset-collections/:id", h.DeleteCollection)
		admin.GET("/assets", h.ListAssets)
		admin.POST("/assets", h.CreateAsset)
		admin.POST("/assets/upload", h.UploadAsset)
		admin.POST("/assets/fetch-url", h.FetchURLAsset)
		admin.POST("/assets/sync-existing", h.SyncExistingAssets)
		admin.GET("/assets/export", h.ExportAssets)
		admin.POST("/assets/import", h.ImportAssets)
		admin.GET("/assets/:id", h.GetAsset)
		admin.PUT("/assets/:id", h.UpdateAsset)
		admin.DELETE("/assets/:id", h.DeleteAsset)
		admin.POST("/assets/:id/use", h.UseAsset)
		admin.GET("/assets/:id/content", h.ServeAssetContent)
		admin.HEAD("/assets/:id/content", h.ServeAssetContent)
	}
	r.GET("/storage/files/:filename", h.ServeStaticFile)
	r.GET("/v1/assets/:id/content", h.ServeAssetContent)
	return r, h
}

func TestAssetVaultDBModelsAndSyncTables(t *testing.T) {
	gdb := openAssetTestDB(t)
	if !gdb.Migrator().HasTable(&db.AssetCollection{}) {
		t.Fatalf("expected asset_collections table to exist")
	}
	if !gdb.Migrator().HasTable(&db.UserAsset{}) {
		t.Fatalf("expected user_assets table to exist")
	}

	foundCols, foundAssets := false, false
	for _, spec := range db.DefaultSyncTables() {
		if spec.TableName == "asset_collections" {
			foundCols = true
		}
		if spec.TableName == "user_assets" {
			foundAssets = true
			if !spec.HasBlobData {
				t.Fatalf("expected user_assets sync spec to mark HasBlobData=true")
			}
		}
	}
	if !foundCols || !foundAssets {
		t.Fatalf("expected asset_collections and user_assets in DefaultSyncTables, got cols=%v assets=%v", foundCols, foundAssets)
	}
}

func TestAssetVaultCollectionsCRUDAndDedup(t *testing.T) {
	gdb := openAssetTestDB(t)
	eng, err := storage.NewLocalStorageEngine(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStorageEngine: %v", err)
	}
	r, _ := setupAssetVaultRouter(t, gdb, eng, nil)

	// 1. Create collection
	recCol := postJSON(r, "/admin/api/v1/asset-collections", `{"name":"赛博角色库","description":"常用人物提示词","color":"indigo"}`)
	if recCol.Code != http.StatusCreated {
		t.Fatalf("create collection expected 201, got %d: %s", recCol.Code, recCol.Body.String())
	}
	var col db.AssetCollection
	if err := json.Unmarshal(recCol.Body.Bytes(), &col); err != nil {
		t.Fatalf("unmarshal col: %v", err)
	}

	// 2. Create prompt asset with variables & negative prompt
	recCreate := postJSON(r, "/admin/api/v1/assets", `{
		"type":"prompt",
		"sub_type":"image",
		"title":"霓虹雨夜女武士",
		"content":"Cyberpunk [主体] standing in neon rain, volumetric light",
		"negative_prompt":"blurry, lowres",
		"variables_json":"[{\"key\":\"主体\",\"label\":\"主角\",\"default_value\":\"female samurai\"}]",
		"meta_json":"{\"model\":\"gpt-image-2.5-sunburst\",\"size\":\"1024x1024\"}",
		"collection_id":"`+col.ID+`",
		"tags":["cyberpunk","portrait"]
	}`)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create asset expected 201, got %d: %s", recCreate.Code, recCreate.Body.String())
	}
	var createResp struct {
		Asset        db.UserAsset `json:"asset"`
		Deduplicated bool         `json:"deduplicated"`
	}
	if err := json.Unmarshal(recCreate.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("unmarshal createResp: %v", err)
	}
	if createResp.Deduplicated || createResp.Asset.ContentHash == "" {
		t.Fatalf("unexpected create response: %+v", createResp)
	}

	// 3. Duplicate prompt creation triggers SHA-256 dedup
	recDup := postJSON(r, "/admin/api/v1/assets", `{
		"type":"prompt",
		"sub_type":"image",
		"title":"重复名称",
		"content":"Cyberpunk [主体] standing in neon rain, volumetric light",
		"negative_prompt":"blurry, lowres",
		"variables_json":"[{\"key\":\"主体\",\"label\":\"主角\",\"default_value\":\"female samurai\"}]",
		"is_pinned":true
	}`)
	if recDup.Code != http.StatusOK {
		t.Fatalf("dup create expected 200, got %d: %s", recDup.Code, recDup.Body.String())
	}
	var dupResp struct {
		Asset        db.UserAsset `json:"asset"`
		Deduplicated bool         `json:"deduplicated"`
	}
	_ = json.Unmarshal(recDup.Body.Bytes(), &dupResp)
	if !dupResp.Deduplicated || dupResp.Asset.ID != createResp.Asset.ID || !dupResp.Asset.IsPinned {
		t.Fatalf("expected deduplicated existing asset with merged pin, got %+v", dupResp)
	}

	// 4. UseAsset increments use_count
	recUse := postJSON(r, "/admin/api/v1/assets/"+createResp.Asset.ID+"/use", `{}`)
	if recUse.Code != http.StatusOK {
		t.Fatalf("use asset expected 200, got %d", recUse.Code)
	}
	var used db.UserAsset
	_ = json.Unmarshal(recUse.Body.Bytes(), &used)
	if used.UseCount != 1 {
		t.Fatalf("expected use_count=1, got %d", used.UseCount)
	}

	// 5. List collections shows asset_count = 1
	recListCol := httptest.NewRecorder()
	r.ServeHTTP(recListCol, httptest.NewRequest(http.MethodGet, "/admin/api/v1/asset-collections", nil))
	if !strings.Contains(recListCol.Body.String(), `"asset_count":1`) {
		t.Fatalf("expected asset_count=1 in collections list, got %s", recListCol.Body.String())
	}

	// 6. Delete collection keeps asset but clears collection_id
	reqDelCol := httptest.NewRequest(http.MethodDelete, "/admin/api/v1/asset-collections/"+col.ID, nil)
	recDelCol := httptest.NewRecorder()
	r.ServeHTTP(recDelCol, reqDelCol)
	if recDelCol.Code != http.StatusOK {
		t.Fatalf("delete collection expected 200, got %d", recDelCol.Code)
	}
	recGet := httptest.NewRecorder()
	r.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/admin/api/v1/assets/"+createResp.Asset.ID, nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("asset should survive collection deletion, got %d", recGet.Code)
	}
	var afterAsset db.UserAsset
	_ = json.Unmarshal(recGet.Body.Bytes(), &afterAsset)
	if afterAsset.CollectionID != "" {
		t.Fatalf("expected collection_id cleared, got %q", afterAsset.CollectionID)
	}
}

func TestAssetVaultUploadFetchURLAndMemoryFallback(t *testing.T) {
	// Test memory fallback (db == nil, memory storage)
	memEng := storage.NewMemoryStorageEngine()
	r, h := setupAssetVaultRouter(t, nil, memEng, nil)

	// 1. Upload a file via multipart form
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "notes.md")
	_, _ = fw.Write([]byte("# Reference Spec\nHello World"))
	_ = mw.WriteField("type", "file")
	_ = mw.WriteField("tags", "spec,docs")
	_ = mw.Close()

	reqUpload := httptest.NewRequest(http.MethodPost, "/admin/api/v1/assets/upload", &body)
	reqUpload.Header.Set("Content-Type", mw.FormDataContentType())
	recUpload := httptest.NewRecorder()
	r.ServeHTTP(recUpload, reqUpload)
	if recUpload.Code != http.StatusCreated {
		t.Fatalf("upload expected 201, got %d: %s", recUpload.Code, recUpload.Body.String())
	}
	var upResp struct {
		Asset db.UserAsset `json:"asset"`
	}
	_ = json.Unmarshal(recUpload.Body.Bytes(), &upResp)
	if upResp.Asset.ID == "" || upResp.Asset.URL == "" {
		t.Fatalf("unexpected upload response: %+v", upResp)
	}

	// Verify content serving via /storage/files/... and /v1/assets/:id/content
	recFile := httptest.NewRecorder()
	r.ServeHTTP(recFile, httptest.NewRequest(http.MethodGet, upResp.Asset.URL, nil))
	if recFile.Code != http.StatusOK || !strings.Contains(recFile.Body.String(), "Reference Spec") {
		t.Fatalf("expected static file content, got %d %q", recFile.Code, recFile.Body.String())
	}
	recContent := httptest.NewRecorder()
	r.ServeHTTP(recContent, httptest.NewRequest(http.MethodGet, "/v1/assets/"+upResp.Asset.ID+"/content", nil))
	if recContent.Code != http.StatusOK || !strings.Contains(recContent.Body.String(), "Reference Spec") {
		t.Fatalf("expected /v1/assets/:id/content, got %d %q", recContent.Code, recContent.Body.String())
	}

	// 2. SSRF rejection when allowPrivateFetch is false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, "\x89PNG\r\n\x1a\nfake-png-bytes")
	}))
	defer srv.Close()

	recSSRF := postJSON(r, "/admin/api/v1/assets/fetch-url", `{"url":"`+srv.URL+`/test.png"}`)
	if recSSRF.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 SSRF block for localhost url, got %d: %s", recSSRF.Code, recSSRF.Body.String())
	}

	// 3. Allowed fetch-url with mock server
	h.SetFetchOptions(srv.Client(), true)
	recFetch := postJSON(r, "/admin/api/v1/assets/fetch-url", `{"url":"`+srv.URL+`/test.png","title":"测试抓图"}`)
	if recFetch.Code != http.StatusCreated {
		t.Fatalf("expected 201 for fetch-url, got %d: %s", recFetch.Code, recFetch.Body.String())
	}
	var fetchResp struct {
		Asset        db.UserAsset `json:"asset"`
		Deduplicated bool         `json:"deduplicated"`
	}
	_ = json.Unmarshal(recFetch.Body.Bytes(), &fetchResp)
	if fetchResp.Asset.Type != "image" || fetchResp.Asset.Source != "url_fetch" {
		t.Fatalf("unexpected fetched asset: %+v", fetchResp.Asset)
	}

	// Fetch same URL again -> SHA-256 deduplicated
	recFetchDup := postJSON(r, "/admin/api/v1/assets/fetch-url", `{"url":"`+srv.URL+`/test.png"}`)
	if recFetchDup.Code != http.StatusOK {
		t.Fatalf("expected 200 on duplicate fetch-url, got %d", recFetchDup.Code)
	}
	var fetchDupResp struct {
		Deduplicated bool `json:"deduplicated"`
	}
	_ = json.Unmarshal(recFetchDup.Body.Bytes(), &fetchDupResp)
	if !fetchDupResp.Deduplicated {
		t.Fatalf("expected deduplicated=true on second fetch")
	}
}

func TestAssetVaultExportImportAndSyncExisting(t *testing.T) {
	gdb := openAssetTestDB(t)
	eng := storage.NewMemoryStorageEngine()
	plaza := promptplaza.NewManager(promptplaza.Options{})
	plazaItems := plaza.List(promptplaza.ListFilter{}).Items
	if len(plazaItems) == 0 {
		t.Fatalf("expected built-in prompt plaza seed items")
	}
	seedPrompt := plazaItems[0]

	// Seed existing gallery, prompt favorite, video task, and custom voice
	now := time.Now().UTC()
	if err := gdb.Create(&db.GalleryWork{
		ID:         "gal-1",
		Prompt:     "sunset castle on cliff",
		Model:      "gpt-image-2.5",
		Size:       "1024x1024",
		URL:        "/storage/images/gal-1.png",
		IsFavorite: true,
		CreatedAt:  now,
		UpdatedAt:  now,
	}).Error; err != nil {
		t.Fatalf("seed gallery: %v", err)
	}
	if err := gdb.Create(&db.PromptFavorite{
		PromptID:  seedPrompt.ID,
		CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed prompt fav: %v", err)
	}
	if err := gdb.Create(&db.VideoTaskRecord{
		ID:        "vid-1",
		TaskID:    "vid-1",
		Provider:  "jimeng",
		Model:     "jimeng-video-2.0",
		Prompt:    "aerial shot over snowy mountains",
		Status:    "SUCCEEDED",
		VideoURL:  "https://example.com/v1.mp4",
		CreatedAt: now,
		UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := gdb.Create(&db.CustomVoiceModelRecord{
		ID:          "voice-1",
		Name:        "磁性旁白",
		Role:        "悬疑旁白",
		Transcript:  "夜色降临。",
		CloneStatus: "cloned",
		CreatedAt:   now,
		UpdatedAt:   now,
	}).Error; err != nil {
		t.Fatalf("seed voice: %v", err)
	}

	r, _ := setupAssetVaultRouter(t, gdb, eng, plaza)

	// 1. Sync existing -> 4 items created
	recSync := postJSON(r, "/admin/api/v1/assets/sync-existing", `{}`)
	if recSync.Code != http.StatusOK {
		t.Fatalf("sync-existing expected 200, got %d: %s", recSync.Code, recSync.Body.String())
	}
	var syncResp struct {
		Created int            `json:"created"`
		Skipped int            `json:"skipped"`
		BySrc   map[string]int `json:"by_source"`
	}
	_ = json.Unmarshal(recSync.Body.Bytes(), &syncResp)
	if syncResp.Created != 4 {
		t.Fatalf("expected 4 synced assets, got %+v", syncResp)
	}

	// Second sync is idempotent
	recSync2 := postJSON(r, "/admin/api/v1/assets/sync-existing", `{}`)
	var syncResp2 struct {
		Created int `json:"created"`
	}
	_ = json.Unmarshal(recSync2.Body.Bytes(), &syncResp2)
	if syncResp2.Created != 0 {
		t.Fatalf("expected idempotent 0 created on second sync, got %d", syncResp2.Created)
	}

	// 2. Export Markdown & JSON
	recMD := httptest.NewRecorder()
	r.ServeHTTP(recMD, httptest.NewRequest(http.MethodGet, "/admin/api/v1/assets/export?format=markdown", nil))
	if recMD.Code != http.StatusOK || !strings.Contains(recMD.Body.String(), "# AI-Web-Free 创意资产库导出") {
		t.Fatalf("unexpected markdown export: %d %s", recMD.Code, recMD.Body.String())
	}

	recJSON := httptest.NewRecorder()
	r.ServeHTTP(recJSON, httptest.NewRequest(http.MethodGet, "/admin/api/v1/assets/export?format=json", nil))
	if recJSON.Code != http.StatusOK || !strings.Contains(recJSON.Body.String(), `"ai-web-free.asset-vault.v1"`) {
		t.Fatalf("unexpected json export: %d", recJSON.Code)
	}

	// 3. Re-import exported Markdown -> all deduplicated, plus one new item
	mdImport := recMD.Body.String() + "\n## 新增导入角色\n\n- **Type**: `character` (`persona`)\n- **Tags**: hero, scifi\n\n### Content\n\n```text\nA calm starship navigator\n```\n\n---\n"
	importBody, _ := json.Marshal(map[string]string{
		"format":   "markdown",
		"markdown": mdImport,
	})
	recImp := postJSON(r, "/admin/api/v1/assets/import", string(importBody))
	if recImp.Code != http.StatusOK {
		t.Fatalf("import expected 200, got %d: %s", recImp.Code, recImp.Body.String())
	}
	var impResp struct {
		Imported     int `json:"imported"`
		Deduplicated int `json:"deduplicated"`
	}
	_ = json.Unmarshal(recImp.Body.Bytes(), &impResp)
	if impResp.Imported != 1 || impResp.Deduplicated != 4 {
		t.Fatalf("expected 1 imported & 4 deduplicated, got %+v", impResp)
	}
}
