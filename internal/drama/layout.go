package drama

import (
	"encoding/json"
	"math"
	"sort"
	"strings"
)

const (
	LayoutScriptX    = 40.0
	LayoutAssetX     = 430.0
	LayoutShotX      = 840.0
	LayoutComposerX  = 1290.0
	LayoutAssetStepY = 235.0
	LayoutShotStepY  = 295.0
)

// BuildAutoLayout 根据 DramaProject 确定性生成从左到右分列、零重叠的无限画布节点坐标布局：
// script -> characters/scenes/props 资产列 -> shots 分镜列 -> timeline 合成列。
func BuildAutoLayout(proj *DramaProject) *LayoutData {
	layout := &LayoutData{
		Positions: make(map[string]NodePosition),
	}
	if proj == nil {
		return layout
	}

	layout.Positions["script-main"] = NodePosition{X: LayoutScriptX, Y: 120}

	assetY := 40.0
	for _, ch := range proj.Characters {
		layout.Positions["char-node-"+ch.ID] = NodePosition{X: LayoutAssetX, Y: assetY}
		assetY += LayoutAssetStepY
	}
	for _, sc := range proj.Scenes {
		layout.Positions["scene-node-"+sc.ID] = NodePosition{X: LayoutAssetX, Y: assetY}
		assetY += LayoutAssetStepY
	}
	for _, pr := range proj.Props {
		layout.Positions["prop-node-"+pr.ID] = NodePosition{X: LayoutAssetX, Y: assetY}
		assetY += LayoutAssetStepY
	}

	shots := make([]ShotSpec, len(proj.Shots))
	copy(shots, proj.Shots)
	sort.Slice(shots, func(i, j int) bool { return shots[i].Index < shots[j].Index })

	shotY := 40.0
	for _, sh := range shots {
		layout.Positions["shot-node-"+sh.ID] = NodePosition{X: LayoutShotX, Y: shotY}
		shotY += LayoutShotStepY
	}

	maxY := math.Max(assetY, shotY)
	composerY := math.Max(120, math.Round(maxY/2.0-150.0))
	layout.Positions["composer-main"] = NodePosition{X: LayoutComposerX, Y: composerY}

	return layout
}

// BuildGraphJSON 生成与 React Flow 画布完全兼容的 graph_json，便于旧版读取路径与前端同步渲染。
func BuildGraphJSON(proj *DramaProject, layout *LayoutData) string {
	if proj == nil {
		return ""
	}
	if layout == nil || len(layout.Positions) == 0 {
		layout = BuildAutoLayout(proj)
	}

	type rfNode struct {
		ID       string                 `json:"id"`
		Type     string                 `json:"type"`
		Position NodePosition           `json:"position"`
		Data     map[string]interface{} `json:"data"`
	}
	type rfEdge struct {
		ID       string                 `json:"id"`
		Source   string                 `json:"source"`
		Target   string                 `json:"target"`
		Animated bool                   `json:"animated,omitempty"`
		Style    map[string]interface{} `json:"style,omitempty"`
	}

	posOf := func(id string, fallback NodePosition) NodePosition {
		if p, ok := layout.Positions[id]; ok {
			return p
		}
		return fallback
	}

	nodes := make([]rfNode, 0, 2+len(proj.Characters)+len(proj.Scenes)+len(proj.Props)+len(proj.Shots))
	edges := make([]rfEdge, 0, len(proj.Characters)+len(proj.Scenes)+len(proj.Props)+len(proj.Shots)*3)

	scriptNodeID := "script-main"
	nodes = append(nodes, rfNode{
		ID:       scriptNodeID,
		Type:     "script",
		Position: posOf(scriptNodeID, NodePosition{X: LayoutScriptX, Y: 120}),
		Data: map[string]interface{}{
			"kind":                "script",
			"title":               proj.Script.Title,
			"genre":               proj.Script.Genre,
			"aspectRatio":         proj.Script.AspectRatio,
			"stylePreset":         proj.Script.Style,
			"styleSnapshot":       proj.Script.StyleSnapshot,
			"negativePrompt":      proj.Script.NegativePrompt,
			"outline":             proj.Script.Outline,
			"routingPolicy":       proj.Script.RoutingPolicy,
			"lockedImageProvider": proj.Script.LockedImageProvider,
			"lockedImageModel":    proj.Script.LockedImageModel,
			"lockedVideoProvider": proj.Script.LockedVideoProvider,
			"lockedVideoModel":    proj.Script.LockedVideoModel,
			"status":              "ready",
		},
	})

	charNodeMap := make(map[string]string, len(proj.Characters))
	for i, ch := range proj.Characters {
		nid := "char-node-" + ch.ID
		charNodeMap[ch.ID] = nid
		portraitURL := ""
		if ch.Portrait != "" {
			if a, ok := proj.Assets[ch.Portrait]; ok {
				portraitURL = a.URL
			}
		}
		nodes = append(nodes, rfNode{
			ID:       nid,
			Type:     "character",
			Position: posOf(nid, NodePosition{X: LayoutAssetX, Y: 40 + float64(i)*LayoutAssetStepY}),
			Data: map[string]interface{}{
				"kind":            "character",
				"charId":          ch.ID,
				"name":            ch.Name,
				"role":            ch.Role,
				"avatarColor":     ch.AvatarColor,
				"vaultAssetId":    ch.VaultAssetID,
				"silentOnly":      ch.SilentOnly,
				"appearanceBible": ch.AppearanceBible,
				"portraitPrompt":  ch.PortraitPrompt,
				"portraitUrl":     portraitURL,
				"voiceEngine":     ch.Voice.Engine,
				"voiceId":         ch.Voice.ID,
				"voiceName":       ch.Voice.Name,
				"voiceStrict":     ch.Voice.Strict,
				"speed":           ch.Voice.Speed,
				"pitch":           ch.Voice.Pitch,
				"status":          "idle",
			},
		})
		edges = append(edges, rfEdge{
			ID:     "edge-" + scriptNodeID + "-" + nid,
			Source: scriptNodeID,
			Target: nid,
			Style:  map[string]interface{}{"stroke": "#6366f1", "strokeWidth": 1.5},
		})
	}

	sceneNodeMap := make(map[string]string, len(proj.Scenes))
	for i, sc := range proj.Scenes {
		nid := "scene-node-" + sc.ID
		sceneNodeMap[sc.ID] = nid
		imgURL := ""
		if sc.Anchor != "" {
			if a, ok := proj.Assets[sc.Anchor]; ok {
				imgURL = a.URL
			}
		}
		nodes = append(nodes, rfNode{
			ID:       nid,
			Type:     "scene",
			Position: posOf(nid, NodePosition{X: LayoutAssetX, Y: 40 + float64(len(proj.Characters)+i)*LayoutAssetStepY}),
			Data: map[string]interface{}{
				"kind":              "scene",
				"sceneId":           sc.ID,
				"name":              sc.Name,
				"vaultAssetId":      sc.VaultAssetID,
				"environmentPrompt": sc.Environment,
				"lightingStyle":     sc.Lighting,
				"lightingVariant":   sc.LightingVariant,
				"visualAnchors":     sc.VisualAnchors,
				"imageUrl":          imgURL,
				"status":            "idle",
			},
		})
		edges = append(edges, rfEdge{
			ID:     "edge-" + scriptNodeID + "-" + nid,
			Source: scriptNodeID,
			Target: nid,
			Style:  map[string]interface{}{"stroke": "#0ea5e9", "strokeWidth": 1.5},
		})
	}

	propNodeMap := make(map[string]string, len(proj.Props))
	for i, pr := range proj.Props {
		nid := "prop-node-" + pr.ID
		propNodeMap[pr.ID] = nid
		imgURL := ""
		if pr.Anchor != "" {
			if a, ok := proj.Assets[pr.Anchor]; ok {
				imgURL = a.URL
			}
		}
		nodes = append(nodes, rfNode{
			ID:       nid,
			Type:     "prop",
			Position: posOf(nid, NodePosition{X: LayoutAssetX, Y: 40 + float64(len(proj.Characters)+len(proj.Scenes)+i)*LayoutAssetStepY}),
			Data: map[string]interface{}{
				"kind":           "prop",
				"propId":         pr.ID,
				"name":           pr.Name,
				"vaultAssetId":   pr.VaultAssetID,
				"visualPrompt":   pr.VisualPrompt,
				"scaleNote":      pr.ScaleNote,
				"stateVariants":  pr.StateVariants,
				"continuityLock": pr.ContinuityLock,
				"imageUrl":       imgURL,
				"status":         "idle",
			},
		})
		edges = append(edges, rfEdge{
			ID:     "edge-" + scriptNodeID + "-" + nid,
			Source: scriptNodeID,
			Target: nid,
			Style:  map[string]interface{}{"stroke": "#f97316", "strokeWidth": 1.5},
		})
	}

	shots := make([]ShotSpec, len(proj.Shots))
	copy(shots, proj.Shots)
	sort.Slice(shots, func(i, j int) bool { return shots[i].Index < shots[j].Index })

	composerNodeID := "composer-main"
	prevShotNodeID := ""
	for i, sh := range shots {
		nid := "shot-node-" + sh.ID
		trans := strings.TrimSpace(sh.Transition)
		if trans == "" {
			if sh.Index == 1 {
				trans = "cut"
			} else {
				trans = "crossfade"
			}
		}
		dur := sh.DurationSec
		if dur <= 0 {
			dur = 4.5
		}
		nodes = append(nodes, rfNode{
			ID:       nid,
			Type:     "shot",
			Position: posOf(nid, NodePosition{X: LayoutShotX, Y: 40 + float64(i)*LayoutShotStepY}),
			Data: map[string]interface{}{
				"kind":                 "shot",
				"shotId":               sh.ID,
				"index":                sh.Index,
				"speakerId":            sh.SpeakerID,
				"silentOnly":           sh.SilentOnly,
				"sceneId":              sh.SceneID,
				"characterIds":         sh.CharacterIDs,
				"onScreenCharacterIds": EffectiveOnScreenCharacterIDs(proj, sh),
				"propIds":              sh.PropIDs,
				"shotType":             sh.ShotType,
				"cameraMove":           sh.CameraMove,
				"dialogue":             sh.Dialogue,
				"dialogueLines":        sh.DialogueLines,
				"sceneAction":          sh.Action,
				"continuityNotes":      sh.ContinuityNotes,
				"transition":           trans,
				"estimatedDuration":    dur,
				"activeVersionId":      "ver-a",
				"versions": []map[string]interface{}{
					{
						"id":             "ver-a",
						"label":          "主版本",
						"keyframeStatus": "idle",
						"audioStatus":    "idle",
						"videoStatus":    "idle",
						"renderMode":     "ken_burns",
					},
				},
			},
		})
		linkedChars := make(map[string]bool)
		if spNode, ok := charNodeMap[sh.SpeakerID]; ok {
			linkedChars[sh.SpeakerID] = true
			edges = append(edges, rfEdge{
				ID:     "edge-" + spNode + "-" + nid,
				Source: spNode,
				Target: nid,
				Style:  map[string]interface{}{"stroke": "#8b5cf6", "strokeWidth": 1.5},
			})
		}
		for _, cid := range EffectiveOnScreenCharacterIDs(proj, sh) {
			if linkedChars[cid] {
				continue
			}
			if chNode, ok := charNodeMap[cid]; ok {
				linkedChars[cid] = true
				edges = append(edges, rfEdge{
					ID:     "edge-" + chNode + "-" + nid,
					Source: chNode,
					Target: nid,
					Style:  map[string]interface{}{"stroke": "#a855f7", "strokeWidth": 1.4, "strokeDasharray": "4 2"},
				})
			}
		}
		if scNode, ok := sceneNodeMap[sh.SceneID]; ok {
			edges = append(edges, rfEdge{
				ID:     "edge-" + scNode + "-" + nid,
				Source: scNode,
				Target: nid,
				Style:  map[string]interface{}{"stroke": "#06b6d4", "strokeWidth": 1.5, "strokeDasharray": "4 4"},
			})
		}
		for _, pid := range sh.PropIDs {
			if prNode, ok := propNodeMap[pid]; ok {
				edges = append(edges, rfEdge{
					ID:     "edge-" + prNode + "-" + nid,
					Source: prNode,
					Target: nid,
					Style:  map[string]interface{}{"stroke": "#f97316", "strokeWidth": 1.3, "strokeDasharray": "3 3"},
				})
			}
		}
		if prevShotNodeID != "" {
			edges = append(edges, rfEdge{
				ID:       "edge-seq-" + prevShotNodeID + "-" + nid,
				Source:   prevShotNodeID,
				Target:   nid,
				Animated: true,
				Style:    map[string]interface{}{"stroke": "#f59e0b", "strokeWidth": 1.8},
			})
		}
		edges = append(edges, rfEdge{
			ID:     "edge-" + nid + "-" + composerNodeID,
			Source: nid,
			Target: composerNodeID,
			Style:  map[string]interface{}{"stroke": "#10b981", "strokeWidth": 1.6},
		})
		prevShotNodeID = nid
	}

	nodes = append(nodes, rfNode{
		ID:       composerNodeID,
		Type:     "composer",
		Position: posOf(composerNodeID, NodePosition{X: LayoutComposerX, Y: 120}),
		Data: map[string]interface{}{
			"kind":           "composer",
			"title":          proj.Script.Title + " · 成片合流输出",
			"bgmVolume":      0.22,
			"showSubtitles":  true,
			"exportProgress": 0,
			"status":         "idle",
		},
	})

	payload := map[string]interface{}{
		"nodes":                    nodes,
		"edges":                    edges,
		"checkpointAfterCast":      layout.CheckpointAfterCast,
		"checkpointAfterKeyframes": layout.CheckpointAfterKeyframes,
	}
	b, _ := json.Marshal(payload)
	return string(b)
}
