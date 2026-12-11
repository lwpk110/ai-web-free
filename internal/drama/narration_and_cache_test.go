package drama

import (
	"testing"
)

func TestOnScreenCharactersDecoupledFromNarratorAndPortraitDep(t *testing.T) {
	proj := &DramaProject{
		ID: "drama_test_narration",
		Characters: []CharacterSpec{
			{ID: "char-1", Name: "萧惊鸿", Role: "主角", AppearanceBible: "白玉直簪素白汉服"},
			{ID: "char-3", Name: "旁白", Role: "旁白", SilentOnly: true},
		},
		Scenes: []SceneSpec{
			{ID: "scene-1", Name: "室内茶楼", Environment: "木质茶楼", Lighting: "冷青微光"},
		},
		Shots: []ShotSpec{
			{
				ID:                   "shot-1",
				Index:                1,
				SpeakerID:            "char-3",
				OnScreenCharacterIDs: []string{"char-1"},
				SceneID:              "scene-1",
				Action:               "低头沉思",
				Dialogue:             "夜色沉沉，萧惊鸿踏入茶楼。",
				DurationSec:          5.0,
			},
		},
	}

	onScreen := EffectiveOnScreenCharacterIDs(proj, proj.Shots[0])
	if len(onScreen) != 1 || onScreen[0] != "char-1" {
		t.Fatalf("expected onScreen=[char-1], got %v", onScreen)
	}
	if IsTalkingShot(proj, proj.Shots[0]) {
		t.Fatalf("expected narrator shot to have IsTalkingShot=false")
	}

	deps := nodeDependencies(proj, KeyframeNodeKey("shot-1"), false)
	hasPortrait := false
	hasNarrator := false
	for _, d := range deps {
		if d == PortraitNodeKey("char-1") {
			hasPortrait = true
		}
		if d == PortraitNodeKey("char-3") {
			hasNarrator = true
		}
	}
	if !hasPortrait {
		t.Fatalf("expected image.keyframe:shot-1 to depend on image.portrait:char-1, deps=%v", deps)
	}
	if hasNarrator {
		t.Fatalf("expected image.keyframe:shot-1 NOT to depend on narrator char-3, deps=%v", deps)
	}
}

func TestVideoClipHashInvalidatesOnKeyframeAssetChange(t *testing.T) {
	proj := &DramaProject{
		ID: "drama_test_hash",
		Assets: map[string]AssetSpec{
			"kf_v1": {ID: "kf_v1", Kind: "image", URL: "/storage/images/kf_v1.png", SHA256: "aaa"},
		},
		Shots: []ShotSpec{
			{ID: "shot-2", Index: 2, Keyframe: "kf_v1", Action: "回眸", DurationSec: 5.0},
		},
	}
	h1 := ComputeNodeInputHash(proj, VideoNodeKey("shot-2"))
	proj.Assets["kf_v1"] = AssetSpec{ID: "kf_v1", Kind: "image", URL: "/storage/images/kf_v1_new.png", SHA256: "bbb"}
	h2 := ComputeNodeInputHash(proj, VideoNodeKey("shot-2"))
	if h1 == h2 {
		t.Fatalf("expected video.clip hash to change when keyframe asset URL/SHA256 changes")
	}
}

func TestShotSilentOnlyFromGraphJSONDisablesTalkingShot(t *testing.T) {
	graphJSON := `{
		"nodes": [
			{"id": "char-1", "type": "character", "data": {"charId": "char-1", "name": "萧惊鸿", "role": "主角"}},
			{"id": "shot-3", "type": "shot", "data": {"shotId": "shot-3", "index": 3, "speakerId": "char-1", "silentOnly": true, "dialogue": "内心独白", "sceneAction": "凝视"}}
		]
	}`
	proj, _, err := MigrateGraphJSON("drama_test_silent", "test", "古风", "9:16", "", "", "", graphJSON)
	if err != nil {
		t.Fatalf("MigrateGraphJSON failed: %v", err)
	}
	if len(proj.Shots) != 1 || !proj.Shots[0].SilentOnly {
		t.Fatalf("expected shot-3 SilentOnly=true, got %+v", proj.Shots)
	}
	if IsTalkingShot(proj, proj.Shots[0]) {
		t.Fatalf("expected shot-3 with silentOnly=true to have IsTalkingShot=false")
	}
}
