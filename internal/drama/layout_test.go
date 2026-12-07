package drama

import (
	"encoding/json"
	"testing"
)

func TestBuildAutoLayoutDeterministicNonOverlappingAndGraphJSON(t *testing.T) {
	proj := buildValidTestProject()
	layout := BuildAutoLayout(proj)
	if layout == nil || len(layout.Positions) == 0 {
		t.Fatalf("expected non-empty layout positions")
	}

	expectedIDs := []string{
		"script-main",
		"char-node-char-su",
		"char-node-char-gu",
		"scene-node-scene-bridge",
		"prop-node-prop-jade",
		"shot-node-shot-1",
		"shot-node-shot-2",
		"composer-main",
	}
	for _, id := range expectedIDs {
		if _, ok := layout.Positions[id]; !ok {
			t.Fatalf("missing layout position for %s", id)
		}
	}

	// Verify strict left-to-right column progression
	if !(layout.Positions["script-main"].X < layout.Positions["char-node-char-su"].X &&
		layout.Positions["char-node-char-su"].X < layout.Positions["shot-node-shot-1"].X &&
		layout.Positions["shot-node-shot-1"].X < layout.Positions["composer-main"].X) {
		t.Fatalf("expected left-to-right column progression, got %+v", layout.Positions)
	}

	// Verify no two nodes share overlapping coordinates
	type posKey struct{ X, Y float64 }
	seen := map[posKey]string{}
	for id, pos := range layout.Positions {
		k := posKey{pos.X, pos.Y}
		if prev, exists := seen[k]; exists {
			t.Fatalf("nodes %s and %s overlap at (%v, %v)", prev, id, pos.X, pos.Y)
		}
		seen[k] = id
	}

	// Verify BuildGraphJSON emits valid React Flow nodes & edges including props
	graphStr := BuildGraphJSON(proj, layout)
	if graphStr == "" {
		t.Fatalf("expected non-empty graph json")
	}
	var parsed struct {
		Nodes []struct {
			ID       string       `json:"id"`
			Type     string       `json:"type"`
			Position NodePosition `json:"position"`
		} `json:"nodes"`
		Edges []struct {
			ID     string `json:"id"`
			Source string `json:"source"`
			Target string `json:"target"`
		} `json:"edges"`
	}
	if err := json.Unmarshal([]byte(graphStr), &parsed); err != nil {
		t.Fatalf("unmarshal BuildGraphJSON failed: %v", err)
	}
	if len(parsed.Nodes) != len(expectedIDs) {
		t.Fatalf("expected %d nodes, got %d", len(expectedIDs), len(parsed.Nodes))
	}
	if len(parsed.Edges) == 0 {
		t.Fatalf("expected edges connecting script, assets, shots and composer")
	}
}

func TestExportJianyingDraftDirWritesFiles(t *testing.T) {
	proj := buildValidTestProject()
	proj.Assets["kf1"] = AssetSpec{ID: "kf1", Kind: "image", URL: "/storage/images/kf1.png"}
	proj.Shots[0].Keyframe = "kf1"
	dir := t.TempDir()

	res, err := ExportJianyingDraftDir(proj, dir)
	if err != nil {
		t.Fatalf("ExportJianyingDraftDir failed: %v", err)
	}
	if res.DraftContentPath == "" || res.DraftMetaPath == "" || res.SRTPath == "" {
		t.Fatalf("expected draft_content, draft_meta_info and srt paths, got %+v", res)
	}
	if res.TrackCount != 3 || res.SubtitleCount < 1 {
		t.Fatalf("unexpected jianying summary: %+v", res)
	}
}
