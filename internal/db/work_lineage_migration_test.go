package db

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestWorkRefNormalizationAndURLKeys(t *testing.T) {
	got := NormalizeDerivedFrom([]string{" img:a1 ", "image:a1", "VID:v2", "aud:au3", "", "bare-id", "bare-id"})
	want := []string{"img:a1", "vid:v2", "aud:au3", "bare-id"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeDerivedFrom = %#v, want %#v", got, want)
	}

	if !WorkRefMatches("img:img-1", "image", "img-1") {
		t.Fatalf("expected img:img-1 to match (image, img-1)")
	}
	if WorkRefMatches("img:img-10", "image", "img-1") {
		t.Fatalf("substring img-10 must not match img-1")
	}
	if WorkRefMatches("vid:img-1", "image", "img-1") {
		t.Fatalf("kind mismatch vid:img-1 must not match image")
	}
	if !WorkRefMatches("img-1", "image", "img-1") {
		t.Fatalf("bare ID should match target ID")
	}

	imgKeys := ExtractMediaLookupKeys("https://studio.example.com:18080/storage/images/img-123.png?w=480#top")
	expectedImgKeys := []string{
		"path:storage/images/img-123.png",
		"rel:images/img-123.png",
		"img_file:img-123.png",
		"img_id:img-123",
	}
	if !reflect.DeepEqual(imgKeys, expectedImgKeys) {
		t.Fatalf("ExtractMediaLookupKeys(image) = %#v, want %#v", imgKeys, expectedImgKeys)
	}

	audKeys := ExtractMediaLookupKeys("/admin/api/v1/audio/files/aud_xyz99.mp3?download=1")
	expectedAudKeys := []string{
		"path:admin/api/v1/audio/files/aud_xyz99.mp3",
		"aud_file:aud_xyz99.mp3",
		"aud_id:aud_xyz99",
	}
	if !reflect.DeepEqual(audKeys, expectedAudKeys) {
		t.Fatalf("ExtractMediaLookupKeys(audio) = %#v, want %#v", audKeys, expectedAudKeys)
	}

	if keys := ExtractMediaLookupKeys("data:image/png;base64,AAAA"); len(keys) != 0 {
		t.Fatalf("data URI must produce no lookup keys, got %#v", keys)
	}
}

func TestBackfillWorkLineageAndIdempotency(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "lineage_migration.db")

	// 1. 初始化数据库并移除 backfill 标记，模拟从旧版本升级并存在历史数据的场景
	gdb, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("initial InitDB failed: %v", err)
	}
	if err := gdb.Where("key = ?", WorkLineageBackfillMetaKey).Delete(&SchemaMetaRecord{}).Error; err != nil {
		t.Fatalf("delete backfill meta failed: %v", err)
	}

	now := time.Now().UTC()
	if err := gdb.Create(&DramaProjectRecord{
		ID:        "proj-rain",
		Title:     "霓虹雨夜",
		CreatedAt: now,
		UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create project failed: %v", err)
	}

	if err := gdb.Create(&GalleryWork{
		ID:           "img-shot1",
		Prompt:       "林月站在雨夜霓虹桥上",
		Model:        "gpt-image-1",
		Size:         "1024x1792",
		Category:     "storyboard_frame",
		Source:       "drama_canvas",
		ProjectID:    "proj-rain",
		ProjectTitle: "",
		RoleName:     "林月",
		ShotIndex:    1,
		FilePath:     "images/img-shot1.png",
		URL:          "/storage/images/img-shot1.png",
		CreatedAt:    now.Add(-10 * time.Minute),
		UpdatedAt:    now.Add(-10 * time.Minute),
	}).Error; err != nil {
		t.Fatalf("create gallery work failed: %v", err)
	}

	if err := gdb.Create(&AudioGenerationRecord{
		ID:        "aud-shot1",
		VoiceID:   "zh-CN-XiaoxiaoNeural",
		VoiceName: "晓晓",
		Provider:  "edge_tts",
		InputText: "今晚的雨不会停。",
		AudioURL:  "/v1/audio/files/aud-shot1",
		ProjectID: "proj-rain",
		RoleName:  "林月",
		ShotIndex: 1,
		CreatedAt: now.Add(-9 * time.Minute),
	}).Error; err != nil {
		t.Fatalf("create audio record failed: %v", err)
	}

	// 历史视频 1（根任务）：带域名与 ?w=480 缩略图后缀的参考图 + 驱动语音，无 derived_from 与 project_id
	if err := gdb.Create(&VideoTaskRecord{
		ID:        "vid-v1",
		TaskID:    "vid-v1",
		Provider:  "meta_muse",
		Model:     "muse-talk",
		Prompt:    "雨夜对白镜头",
		ImageURL:  "https://gateway.local:18080/storage/images/img-shot1.png?w=480",
		AudioURL:  "/admin/api/v1/audio/files/aud-shot1.mp3",
		Status:    "SUCCEEDED",
		Revision:  1,
		CreatedAt: now.Add(-8 * time.Minute),
	}).Error; err != nil {
		t.Fatalf("create vid-v1 failed: %v", err)
	}

	// 历史视频 2（精修子版本）：无 image_url / project_id，仅通过 root_task_id 指向 vid-v1
	if err := gdb.Create(&VideoTaskRecord{
		ID:           "vid-v2",
		TaskID:       "vid-v2",
		Provider:     "meta_muse",
		Model:        "muse-talk",
		Prompt:       "雨夜对白镜头 · 精修加强光影",
		ParentTaskID: "vid-v1",
		RootTaskID:   "vid-v1",
		Status:       "SUCCEEDED",
		Revision:     2,
		CreatedAt:    now.Add(-7 * time.Minute),
	}).Error; err != nil {
		t.Fatalf("create vid-v2 failed: %v", err)
	}

	// 历史视频 3（已有显式血缘）：迁移不得覆盖其已有 derived_from / project_id / role_name / shot_index
	if err := gdb.Create(&VideoTaskRecord{
		ID:           "vid-preserve",
		TaskID:       "vid-preserve",
		Provider:     "siliconflow",
		Model:        "THUDM/CogVideoX-5b",
		Prompt:       "手工指定血缘的视频",
		ImageURL:     "/storage/images/img-shot1.png",
		Status:       "SUCCEEDED",
		ProjectID:    "proj-custom",
		ProjectTitle: "自定义工程",
		RoleName:     "原角色",
		ShotIndex:    9,
		DerivedFrom:  []string{"img:manual-ref"},
		CreatedAt:    now.Add(-6 * time.Minute),
	}).Error; err != nil {
		t.Fatalf("create vid-preserve failed: %v", err)
	}

	// 历史视频 4（外部过期签名 URL）：应安全跳过不报错
	if err := gdb.Create(&VideoTaskRecord{
		ID:        "vid-expired",
		TaskID:    "vid-expired",
		Provider:  "siliconflow",
		Model:     "THUDM/CogVideoX-5b",
		Prompt:    "外部签名图",
		ImageURL:  "https://expired.cdn.example.com/signed/not-in-db.png?sig=deadbeef",
		Status:    "SUCCEEDED",
		CreatedAt: now.Add(-5 * time.Minute),
	}).Error; err != nil {
		t.Fatalf("create vid-expired failed: %v", err)
	}

	if sqlDB, err := gdb.DB(); err == nil {
		_ = sqlDB.Close()
	}

	// 2. 再次调用 InitDB 触发自动一次性迁移
	gdb2, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("re-open InitDB failed: %v", err)
	}
	if sqlDB, err := gdb2.DB(); err == nil {
		defer sqlDB.Close()
	}

	// 验证 schema_meta 标记已落库
	var meta SchemaMetaRecord
	if err := gdb2.Where("key = ?", WorkLineageBackfillMetaKey).First(&meta).Error; err != nil {
		t.Fatalf("expected schema_meta %s to exist: %v", WorkLineageBackfillMetaKey, err)
	}

	// 验证 vid-v1 反查 derived_from + 向上继承 project_id / project_title / role_name / shot_index
	var v1 VideoTaskRecord
	if err := gdb2.First(&v1, "id = ?", "vid-v1").Error; err != nil {
		t.Fatalf("query vid-v1 failed: %v", err)
	}
	wantDerived := []string{"img:img-shot1", "aud:aud-shot1"}
	if !reflect.DeepEqual(v1.DerivedFrom, wantDerived) {
		t.Fatalf("vid-v1 DerivedFrom = %#v, want %#v", v1.DerivedFrom, wantDerived)
	}
	if v1.ProjectID != "proj-rain" || v1.ProjectTitle != "霓虹雨夜" || v1.RoleName != "林月" || v1.ShotIndex != 1 {
		t.Fatalf("vid-v1 project lineage mismatch: project=%q title=%q role=%q shot=%d",
			v1.ProjectID, v1.ProjectTitle, v1.RoleName, v1.ShotIndex)
	}

	// 验证 vid-v2 经精修链从根任务向下同步
	var v2 VideoTaskRecord
	if err := gdb2.First(&v2, "id = ?", "vid-v2").Error; err != nil {
		t.Fatalf("query vid-v2 failed: %v", err)
	}
	if v2.ProjectID != "proj-rain" || v2.ProjectTitle != "霓虹雨夜" || v2.RoleName != "林月" || v2.ShotIndex != 1 {
		t.Fatalf("vid-v2 chain sync mismatch: project=%q title=%q role=%q shot=%d",
			v2.ProjectID, v2.ProjectTitle, v2.RoleName, v2.ShotIndex)
	}

	// 验证已有血缘的 vid-preserve 未被破坏
	var vKeep VideoTaskRecord
	if err := gdb2.First(&vKeep, "id = ?", "vid-preserve").Error; err != nil {
		t.Fatalf("query vid-preserve failed: %v", err)
	}
	if !reflect.DeepEqual(vKeep.DerivedFrom, []string{"img:manual-ref"}) ||
		vKeep.ProjectID != "proj-custom" || vKeep.ProjectTitle != "自定义工程" ||
		vKeep.RoleName != "原角色" || vKeep.ShotIndex != 9 {
		t.Fatalf("vid-preserve was unexpectedly modified: %+v", vKeep)
	}

	// 验证外部未匹配 URL 安全跳过
	var vExp VideoTaskRecord
	if err := gdb2.First(&vExp, "id = ?", "vid-expired").Error; err != nil {
		t.Fatalf("query vid-expired failed: %v", err)
	}
	if len(vExp.DerivedFrom) != 0 || vExp.ProjectID != "" {
		t.Fatalf("vid-expired should remain unassigned, got derived=%v project=%q", vExp.DerivedFrom, vExp.ProjectID)
	}

	// 3. 验证幂等性（带 schema_meta 标记时直接跳过）
	statsAgain, err := BackfillWorkLineage(context.Background(), gdb2)
	if err != nil {
		t.Fatalf("second BackfillWorkLineage failed: %v", err)
	}
	if !statsAgain.Skipped {
		t.Fatalf("expected second BackfillWorkLineage to be skipped, got %+v", statsAgain)
	}

	// 4. 验证即使清除 schema_meta 强制重跑，也不会重复改写或破坏已有数据
	if err := gdb2.Where("key = ?", WorkLineageBackfillMetaKey).Delete(&SchemaMetaRecord{}).Error; err != nil {
		t.Fatalf("delete backfill meta failed: %v", err)
	}
	statsReplay, err := BackfillWorkLineage(context.Background(), gdb2)
	if err != nil {
		t.Fatalf("replay BackfillWorkLineage failed: %v", err)
	}
	if statsReplay.Skipped || statsReplay.UpdatedVideos != 0 {
		t.Fatalf("expected replay BackfillWorkLineage to update 0 records, got %+v", statsReplay)
	}
}
