package drama

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBackwardCompatibleSchemaAndExtendedHashInvalidation(t *testing.T) {
	// Legacy schema_version: 1 JSON without new P1 fields must deserialize cleanly.
	legacyJSON := `{
		"id": "proj-legacy",
		"schema_version": 1,
		"revision": 3,
		"script": {
			"title": "旧版短剧",
			"outline": "测试兼容",
			"genre": "都市",
			"aspect_ratio": "9:16",
			"style": "电影感写实",
			"routing_policy": "free_first"
		},
		"characters": [
			{"id": "c1", "name": "陆沉", "role": "主角", "appearance_bible": "黑风衣", "voice": {"engine": "edge-tts", "id": "zh-CN-YunyangNeural"}}
		],
		"scenes": [
			{"id": "s1", "name": "宴会厅", "environment": "水晶吊灯", "lighting": "暖金"}
		],
		"shots": [
			{"id": "sh1", "index": 1, "speaker_id": "c1", "scene_id": "s1", "shot_type": "中景", "camera_move": "Push In", "action": "转身", "dialogue": "我回来了。", "duration_sec": 4.0}
		],
		"assets": {},
		"nodes": {
			"image.keyframe:sh1": {"status": "ready", "input_hash": ""}
		}
	}`
	var proj DramaProject
	if err := json.Unmarshal([]byte(legacyJSON), &proj); err != nil {
		t.Fatalf("unmarshal legacy schema failed: %v", err)
	}
	proj.EnsureMaps()
	SyncNodeHashesAndStates(&proj, true)
	if proj.Nodes["image.keyframe:sh1"].Status != StatusReady {
		t.Fatalf("expected legacy ready node to remain ready after hash init")
	}

	// Updating ContinuityLocks must invalidate downstream portrait and keyframe nodes.
	proj.Characters[0].ContinuityLocks = []ContinuityLockSpec{
		{LockID: "LOCK-WARDROBE", Scope: "outfit", Phrase: "black tailored trench coat with silver cufflinks"},
	}
	SyncNodeHashesAndStates(&proj, false)
	if proj.Nodes["image.keyframe:sh1"].Status != StatusStale {
		t.Fatalf("expected keyframe to become stale after ContinuityLocks change, got %s", proj.Nodes["image.keyframe:sh1"].Status)
	}
	if proj.Nodes["image.portrait:c1"].Status != StatusPending && proj.Nodes["image.portrait:c1"].Status != StatusStale {
		t.Fatalf("expected portrait node created/stale, got %s", proj.Nodes["image.portrait:c1"].Status)
	}
}

func TestSamePassAudioRouteSkipsTTSDependency(t *testing.T) {
	proj := &DramaProject{
		ID:            "proj-samepass",
		SchemaVersion: 1,
		Script: ScriptSpec{
			Title:       "同传音画",
			AspectRatio: "9:16",
		},
		Shots: []ShotSpec{
			{ID: "sh1", Index: 1, Dialogue: "台词一", AudioRoute: "same_pass", DurationSec: 4},
			{ID: "sh2", Index: 2, Dialogue: "台词二", AudioRoute: "separate", DurationSec: 4},
		},
	}
	keys := ExpectedNodeKeys(proj)
	joined := strings.Join(keys, ",")
	if strings.Contains(joined, "tts.line:sh1") {
		t.Fatalf("expected same_pass shot sh1 to skip tts.line node, keys=%v", keys)
	}
	if !strings.Contains(joined, "tts.line:sh2") {
		t.Fatalf("expected separate shot sh2 to include tts.line node, keys=%v", keys)
	}
}

func TestAssembleTimelineIncludesTextTrackAndDraftMeta(t *testing.T) {
	proj := &DramaProject{
		ID:            "proj-draft",
		SchemaVersion: 1,
		Script: ScriptSpec{
			Title:       "国漫试跑",
			AspectRatio: "9:16",
		},
		Assets: map[string]AssetSpec{
			"kf1":  {ID: "kf1", Kind: "image", URL: "/storage/images/kf1.png"},
			"aud1": {ID: "aud1", Kind: "audio", URL: "/storage/audio/aud1.mp3"},
		},
		Shots: []ShotSpec{
			{
				ID:                  "sh1",
				Index:               1,
				Dialogue:            "剑气破空，万法归宗。",
				Keyframe:            "kf1",
				Audio:               "aud1",
				ActualAudioDuration: 3.4,
				DurationSec:         4.0,
				AudioRoute:          "separate",
			},
		},
	}

	tl := AssembleTimeline(proj)
	if len(tl.Tracks) != 1 || tl.Tracks[0].AudioRoute != "separate" {
		t.Fatalf("unexpected timeline tracks: %+v", tl.Tracks)
	}

	var draft struct {
		Materials struct {
			Texts []struct {
				ID      string `json:"id"`
				Content string `json:"content"`
			} `json:"texts"`
		} `json:"materials"`
		Tracks []struct {
			Type     string `json:"type"`
			Segments []struct {
				ID string `json:"id"`
			} `json:"segments"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal(tl.JianyingDraft, &draft); err != nil {
		t.Fatalf("unmarshal JianyingDraft failed: %v", err)
	}
	if len(draft.Materials.Texts) != 1 || !strings.Contains(draft.Materials.Texts[0].Content, "剑气破空") {
		t.Fatalf("expected text material in JianyingDraft, got %+v", draft.Materials.Texts)
	}
	hasTextTrack := false
	for _, tr := range draft.Tracks {
		if tr.Type == "text" && len(tr.Segments) == 1 {
			hasTextTrack = true
		}
	}
	if !hasTextTrack {
		t.Fatalf("expected text track with 1 segment in JianyingDraft, got %+v", draft.Tracks)
	}

	var meta map[string]interface{}
	if err := json.Unmarshal(tl.JianyingDraftMeta, &meta); err != nil {
		t.Fatalf("unmarshal JianyingDraftMeta failed: %v", err)
	}
	if meta["draft_id"] != "proj-draft" {
		t.Fatalf("expected draft_id=proj-draft, got %v", meta["draft_id"])
	}
}
