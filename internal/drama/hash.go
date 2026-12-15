package drama

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"ai-web-free/internal/provider"
)

func hashPayload(v interface{}) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

func findChar(proj *DramaProject, charID string) *CharacterSpec {
	for i := range proj.Characters {
		if proj.Characters[i].ID == charID {
			return &proj.Characters[i]
		}
	}
	return nil
}

func findScene(proj *DramaProject, sceneID string) *SceneSpec {
	for i := range proj.Scenes {
		if proj.Scenes[i].ID == sceneID {
			return &proj.Scenes[i]
		}
	}
	return nil
}

func findProp(proj *DramaProject, propID string) *PropSpec {
	for i := range proj.Props {
		if proj.Props[i].ID == propID {
			return &proj.Props[i]
		}
	}
	return nil
}

func findShot(proj *DramaProject, shotID string) *ShotSpec {
	for i := range proj.Shots {
		if proj.Shots[i].ID == shotID {
			return &proj.Shots[i]
		}
	}
	return nil
}

func findPrevShot(proj *DramaProject, cur ShotSpec) *ShotSpec {
	var best *ShotSpec
	for i := range proj.Shots {
		s := &proj.Shots[i]
		if s.Index < cur.Index {
			if best == nil || s.Index > best.Index {
				best = s
			}
		}
	}
	return best
}

func effectiveShotAudioRoute(proj *DramaProject, sh ShotSpec) string {
	if len(sh.DialogueLines) > 0 {
		return "separate"
	}
	route := strings.ToLower(strings.TrimSpace(sh.AudioRoute))
	if route == "same_pass" || route == "separate" {
		return route
	}
	if proj != nil {
		def := strings.ToLower(strings.TrimSpace(proj.Script.AudioRouteDefault))
		if def == "same_pass" || def == "separate" {
			return def
		}
	}
	return "separate"
}

func effectiveImageModelForHash(proj *DramaProject) string {
	if proj == nil {
		return ""
	}
	if ov := strings.TrimSpace(proj.Script.ImageModelOverride); ov != "" && !strings.EqualFold(ov, "auto") {
		return ov
	}
	if lk := strings.TrimSpace(proj.Script.LockedImageModel); lk != "" {
		return lk
	}
	return ""
}

func effectiveVideoModelForHash(proj *DramaProject) string {
	if proj == nil {
		return ""
	}
	if ov := strings.TrimSpace(proj.Script.VideoModelOverride); ov != "" && !strings.EqualFold(ov, "auto") {
		return ov
	}
	if lk := strings.TrimSpace(proj.Script.LockedVideoModel); lk != "" {
		return lk
	}
	return ""
}

// ComputeNodeInputHash 计算指定节点当前输入状态的确定性指纹。
// 注意：不包含画布 layout 坐标等纯 UI 字段。
func ComputeNodeInputHash(proj *DramaProject, nodeKey string) string {
	if proj == nil {
		return ""
	}
	switch {
	case strings.HasPrefix(nodeKey, "image.portrait:"):
		cid := strings.TrimPrefix(nodeKey, "image.portrait:")
		ch := findChar(proj, cid)
		if ch == nil {
			return ""
		}
		return hashPayload(struct {
			Style           string               `json:"style"`
			StyleSnapshot   string               `json:"style_snapshot"`
			NegativePrompt  string               `json:"negative_prompt"`
			Model           string               `json:"model"`
			Policy          string               `json:"policy"`
			Name            string               `json:"name"`
			Role            string               `json:"role"`
			Appearance      string               `json:"appearance"`
			ContinuityLocks []ContinuityLockSpec `json:"continuity_locks"`
			Prompt          string               `json:"prompt"`
		}{
			Style:           proj.Script.Style,
			StyleSnapshot:   proj.Script.StyleSnapshot,
			NegativePrompt:  proj.Script.NegativePrompt,
			Model:           effectiveImageModelForHash(proj),
			Policy:          proj.Script.RoutingPolicy,
			Name:            ch.Name,
			Role:            ch.Role,
			Appearance:      ch.AppearanceBible,
			ContinuityLocks: ch.ContinuityLocks,
			Prompt:          ch.PortraitPrompt,
		})

	case strings.HasPrefix(nodeKey, "image.scene:"):
		sid := strings.TrimPrefix(nodeKey, "image.scene:")
		sc := findScene(proj, sid)
		if sc == nil {
			return ""
		}
		return hashPayload(struct {
			Style           string   `json:"style"`
			StyleSnapshot   string   `json:"style_snapshot"`
			NegativePrompt  string   `json:"negative_prompt"`
			AspectRatio     string   `json:"aspect_ratio"`
			Model           string   `json:"model"`
			Policy          string   `json:"policy"`
			Name            string   `json:"name"`
			Environment     string   `json:"environment"`
			Lighting        string   `json:"lighting"`
			LightingVariant string   `json:"lighting_variant"`
			VisualAnchors   []string `json:"visual_anchors"`
		}{
			Style:           proj.Script.Style,
			StyleSnapshot:   proj.Script.StyleSnapshot,
			NegativePrompt:  proj.Script.NegativePrompt,
			AspectRatio:     proj.Script.AspectRatio,
			Model:           effectiveImageModelForHash(proj),
			Policy:          proj.Script.RoutingPolicy,
			Name:            sc.Name,
			Environment:     sc.Environment,
			Lighting:        sc.Lighting,
			LightingVariant: sc.LightingVariant,
			VisualAnchors:   sc.VisualAnchors,
		})

	case strings.HasPrefix(nodeKey, "image.prop:"):
		pid := strings.TrimPrefix(nodeKey, "image.prop:")
		pr := findProp(proj, pid)
		if pr == nil {
			return ""
		}
		return hashPayload(struct {
			Style          string   `json:"style"`
			StyleSnapshot  string   `json:"style_snapshot"`
			NegativePrompt string   `json:"negative_prompt"`
			Model          string   `json:"model"`
			Policy         string   `json:"policy"`
			Name           string   `json:"name"`
			VisualPrompt   string   `json:"visual_prompt"`
			ScaleNote      string   `json:"scale_note"`
			StateVariants  []string `json:"state_variants"`
			ContinuityLock string   `json:"continuity_lock"`
		}{
			Style:          proj.Script.Style,
			StyleSnapshot:  proj.Script.StyleSnapshot,
			NegativePrompt: proj.Script.NegativePrompt,
			Model:          effectiveImageModelForHash(proj),
			Policy:         proj.Script.RoutingPolicy,
			Name:           pr.Name,
			VisualPrompt:   pr.VisualPrompt,
			ScaleNote:      pr.ScaleNote,
			StateVariants:  pr.StateVariants,
			ContinuityLock: pr.ContinuityLock,
		})

	case strings.HasPrefix(nodeKey, "image.keyframe:"):
		shid := strings.TrimPrefix(nodeKey, "image.keyframe:")
		sh := findShot(proj, shid)
		if sh == nil {
			return ""
		}
		onScreenIDs := EffectiveOnScreenCharacterIDs(proj, *sh)
		type onScreenSnap struct {
			ID         string               `json:"id"`
			Appearance string               `json:"appearance"`
			Portrait   string               `json:"portrait"`
			Locks      []ContinuityLockSpec `json:"locks"`
			RefImages  CharacterRefImages   `json:"ref_images"`
		}
		var onScreenSnaps []onScreenSnap
		for _, cid := range onScreenIDs {
			if c := findChar(proj, cid); c != nil {
				onScreenSnaps = append(onScreenSnaps, onScreenSnap{
					ID:         c.ID,
					Appearance: c.Name + "|" + c.Role + "|" + c.AppearanceBible,
					Portrait:   c.Portrait,
					Locks:      c.ContinuityLocks,
					RefImages:  c.RefImages,
				})
			}
		}
		ch := findChar(proj, sh.SpeakerID)
		sc := findScene(proj, sh.SceneID)
		charAppearance := ""
		charPortraitAsset := ""
		var charLocks []ContinuityLockSpec
		var charRefs CharacterRefImages
		if ch != nil {
			charAppearance = ch.Name + "|" + ch.Role + "|" + ch.AppearanceBible
			charPortraitAsset = ch.Portrait
			charLocks = ch.ContinuityLocks
			charRefs = ch.RefImages
		}
		sceneDesc := ""
		sceneAnchorAsset := ""
		var sceneVisualAnchors []string
		if sc != nil {
			sceneDesc = sc.Name + "|" + sc.Environment + "|" + sc.Lighting + "|" + sc.LightingVariant
			sceneAnchorAsset = sc.Anchor
			sceneVisualAnchors = sc.VisualAnchors
		}
		prevKeyframeAsset := ""
		if sh.Continuous {
			if prev := findPrevShot(proj, *sh); prev != nil {
				prevKeyframeAsset = prev.Keyframe
			}
		}
		var propAnchors []string
		for _, pid := range sh.PropIDs {
			if pr := findProp(proj, pid); pr != nil {
				propAnchors = append(propAnchors, pr.ID+":"+pr.Anchor+":"+pr.ContinuityLock)
			}
		}
		return hashPayload(struct {
			Style                string               `json:"style"`
			StyleSnapshot        string               `json:"style_snapshot"`
			NegativePrompt       string               `json:"negative_prompt"`
			AspectRatio          string               `json:"aspect_ratio"`
			Model                string               `json:"model"`
			Policy               string               `json:"policy"`
			KeyframeCandidates   int                  `json:"keyframe_candidates"`
			Index                int                  `json:"index"`
			ShotType             string               `json:"shot_type"`
			CameraMove           string               `json:"camera_move"`
			Action               string               `json:"action"`
			BlockingNote         string               `json:"blocking_note"`
			ContinuityNotes      string               `json:"continuity_notes"`
			Continuous           bool                 `json:"continuous"`
			CharacterIDs         []string             `json:"character_ids"`
			OnScreenCharacterIDs []string             `json:"on_screen_character_ids"`
			OnScreenSnaps        interface{}          `json:"on_screen_snaps"`
			PropIDs              []string             `json:"prop_ids"`
			PropAnchors          []string             `json:"prop_anchors"`
			ReferenceAssetIDs    []string             `json:"reference_asset_ids"`
			CharAppearance       string               `json:"char_appearance"`
			CharLocks            []ContinuityLockSpec `json:"char_locks"`
			CharPortraitAsset    string               `json:"char_portrait_asset"`
			CharRefImages        CharacterRefImages   `json:"char_ref_images"`
			SceneDesc            string               `json:"scene_desc"`
			SceneVisualAnchors   []string             `json:"scene_visual_anchors"`
			SceneAnchorAsset     string               `json:"scene_anchor_asset"`
			PrevKeyframeAsset    string               `json:"prev_keyframe_asset"`
		}{
			Style:                proj.Script.Style,
			StyleSnapshot:        proj.Script.StyleSnapshot,
			NegativePrompt:       proj.Script.NegativePrompt,
			AspectRatio:          proj.Script.AspectRatio,
			Model:                effectiveImageModelForHash(proj),
			Policy:               proj.Script.RoutingPolicy,
			KeyframeCandidates:   proj.Script.KeyframeCandidates,
			Index:                sh.Index,
			ShotType:             sh.ShotType,
			CameraMove:           sh.CameraMove,
			Action:               sh.Action,
			BlockingNote:         sh.BlockingNote,
			ContinuityNotes:      sh.ContinuityNotes,
			Continuous:           sh.Continuous,
			CharacterIDs:         sh.CharacterIDs,
			OnScreenCharacterIDs: onScreenIDs,
			OnScreenSnaps:        onScreenSnaps,
			PropIDs:              sh.PropIDs,
			PropAnchors:          propAnchors,
			ReferenceAssetIDs:    sh.ReferenceAssetIDs,
			CharAppearance:       charAppearance,
			CharLocks:            charLocks,
			CharPortraitAsset:    charPortraitAsset,
			CharRefImages:        charRefs,
			SceneDesc:            sceneDesc,
			SceneVisualAnchors:   sceneVisualAnchors,
			SceneAnchorAsset:     sceneAnchorAsset,
			PrevKeyframeAsset:    prevKeyframeAsset,
		})

	case strings.HasPrefix(nodeKey, "tts.line:"):
		shid := strings.TrimPrefix(nodeKey, "tts.line:")
		sh := findShot(proj, shid)
		if sh == nil {
			return ""
		}
		if len(sh.DialogueLines) > 0 {
			return hashPayload(struct {
				Lines   []DialogueTTSInput
				Allowed []string
			}{ResolveDialogueTTSInputs(proj, *sh), normalizedTTSProviders(proj.Script.AllowedTTSProviders)})
		}
		in := ResolveTTSInput(proj, *sh, findChar(proj, sh.SpeakerID))
		// 定制渠道从音色记录解析，白名单由执行器验证，因此这里只纳入该配置的规范化内容。
		var allowed []string
		if strings.HasPrefix(in.VoiceID, provider.StudioVoiceIDPrefix) {
			allowed = normalizedTTSProviders(proj.Script.AllowedTTSProviders)
		}
		return hashPayload(struct {
			Input   TTSInput
			Allowed []string
		}{in, allowed})

	case nodeKey == "script.analyze":
		return hashPayload(struct {
			Outline string `json:"outline"`
			Genre   string `json:"genre"`
			Style   string `json:"style"`
		}{
			Outline: proj.Script.Outline,
			Genre:   proj.Script.Genre,
			Style:   proj.Script.Style,
		})

	case nodeKey == "script.highlights":
		return hashPayload(struct {
			Beats             []BeatSpec `json:"beats"`
			TargetDurationSec int        `json:"target_duration_sec"`
		}{
			Beats:             proj.Analysis.Beats,
			TargetDurationSec: proj.Script.TargetDurationSec,
		})

	case nodeKey == "bible.characters":
		return hashPayload(struct {
			Beats      []BeatSpec `json:"beats"`
			Highlights []string   `json:"highlights"`
			Style      string     `json:"style"`
		}{
			Beats:      proj.Analysis.Beats,
			Highlights: proj.Analysis.HighlightBeatIDs,
			Style:      proj.Script.Style,
		})

	case nodeKey == "bible.scenes", nodeKey == "bible.props":
		return hashPayload(struct {
			Beats      []BeatSpec `json:"beats"`
			Highlights []string   `json:"highlights"`
			Style      string     `json:"style"`
		}{
			Beats:      proj.Analysis.Beats,
			Highlights: proj.Analysis.HighlightBeatIDs,
			Style:      proj.Script.Style,
		})

	case nodeKey == "storyboard.shots":
		return hashPayload(struct {
			Beats             []BeatSpec      `json:"beats"`
			Highlights        []string        `json:"highlights"`
			Characters        []CharacterSpec `json:"characters"`
			Scenes            []SceneSpec     `json:"scenes"`
			Props             []PropSpec      `json:"props,omitempty"`
			TargetDurationSec int             `json:"target_duration_sec"`
		}{
			Beats:             proj.Analysis.Beats,
			Highlights:        proj.Analysis.HighlightBeatIDs,
			Characters:        proj.Characters,
			Scenes:            proj.Scenes,
			Props:             proj.Props,
			TargetDurationSec: proj.Script.TargetDurationSec,
		})

	case strings.HasPrefix(nodeKey, "video.clip:"):
		shid := strings.TrimPrefix(nodeKey, "video.clip:")
		sh := findShot(proj, shid)
		if sh == nil {
			return ""
		}
		keyframeURL := ""
		keyframeSHA := ""
		if sh.Keyframe != "" {
			if a, ok := proj.Assets[sh.Keyframe]; ok {
				keyframeURL = a.URL
				keyframeSHA = a.SHA256
			}
		}
		return hashPayload(struct {
			KeyframeAsset        string   `json:"keyframe"`
			KeyframeURL          string   `json:"keyframe_url"`
			KeyframeSHA256       string   `json:"keyframe_sha256"`
			EndFrameAsset        string   `json:"end_frame"`
			ReferenceAssetIDs    []string `json:"reference_asset_ids"`
			SpeakerID            string   `json:"speaker_id"`
			OnScreenCharacterIDs []string `json:"on_screen_character_ids"`
			IsTalking            bool     `json:"is_talking"`
			AudioAsset           string   `json:"audio"`
			AudioRoute           string   `json:"audio_route"`
			Action               string   `json:"action"`
			BlockingNote         string   `json:"blocking_note"`
			PolishedVideoPrompt  string   `json:"polished_video_prompt"`
			CameraMove           string   `json:"camera_move"`
			DurationSec          float64  `json:"duration_sec"`
			VideoModel           string   `json:"video_model"`
			Policy               string   `json:"policy"`
			AspectRatio          string   `json:"aspect_ratio"`
		}{
			KeyframeAsset:        sh.Keyframe,
			KeyframeURL:          keyframeURL,
			KeyframeSHA256:       keyframeSHA,
			EndFrameAsset:        sh.EndFrame,
			ReferenceAssetIDs:    sh.ReferenceAssetIDs,
			SpeakerID:            sh.SpeakerID,
			OnScreenCharacterIDs: EffectiveOnScreenCharacterIDs(proj, *sh),
			IsTalking:            IsTalkingShot(proj, *sh),
			AudioAsset:           sh.Audio,
			AudioRoute:           effectiveShotAudioRoute(proj, *sh),
			Action:               sh.Action,
			BlockingNote:         sh.BlockingNote,
			PolishedVideoPrompt:  sh.PolishedVideoPrompt,
			CameraMove:           sh.CameraMove,
			DurationSec:          sh.DurationSec,
			VideoModel:           effectiveVideoModelForHash(proj),
			Policy:               proj.Script.RoutingPolicy,
			AspectRatio:          proj.Script.AspectRatio,
		})

	case nodeKey == "timeline.assemble":
		type shotSnap struct {
			ID                  string            `json:"id"`
			Index               int               `json:"index"`
			Keyframe            string            `json:"keyframe"`
			Audio               string            `json:"audio"`
			Speaker             string            `json:"speaker"`
			ActualAudioDuration float64           `json:"actual_audio_duration"`
			AssetAudioDuration  *float64          `json:"asset_audio_duration,omitempty"`
			DialogueLines       []DialogueLine    `json:"dialogue_lines,omitempty"`
			DialogueSegments    []DialogueSegment `json:"dialogue_segments,omitempty"`
			AudioRoute          string            `json:"audio_route"`
			Video               string            `json:"video"`
			Dur                 float64           `json:"dur"`
			Dialogue            string            `json:"dialogue"`
			Trans               string            `json:"trans"`
		}
		snaps := make([]shotSnap, 0, len(proj.Shots))
		for _, sh := range proj.Shots {
			snaps = append(snaps, shotSnap{
				ID:                  sh.ID,
				Index:               sh.Index,
				Keyframe:            sh.Keyframe,
				Audio:               sh.Audio,
				Speaker:             sh.SpeakerID,
				ActualAudioDuration: sh.ActualAudioDuration,
				AssetAudioDuration:  proj.Assets[sh.Audio].AudioDurationSec,
				DialogueLines:       sh.DialogueLines,
				DialogueSegments:    proj.Assets[sh.Audio].DialogueSegments,
				AudioRoute:          effectiveShotAudioRoute(proj, sh),
				Video:               sh.Video,
				Dur:                 sh.DurationSec,
				Dialogue:            sh.Dialogue,
				Trans:               sh.Transition,
			})
		}
		sort.Slice(snaps, func(i, j int) bool { return snaps[i].Index < snaps[j].Index })
		return hashPayload(struct {
			SubtitleTimingVersion int        `json:"subtitle_timing_version"`
			Title                 string     `json:"title"`
			AspectRatio           string     `json:"aspect_ratio"`
			Shots                 []shotSnap `json:"shots"`
			BGM                   string     `json:"bgm"`
			BGMVol                float64    `json:"bgm_vol"`
			Subtitles             *bool      `json:"subtitles"`
		}{
			SubtitleTimingVersion: subtitleTimingVersion,
			Title:                 proj.Script.Title,
			AspectRatio:           proj.Script.AspectRatio,
			Shots:                 snaps,
			BGM:                   proj.Script.BGMURL,
			BGMVol:                proj.Script.BGMVolume,
			Subtitles:             proj.Script.ShowSubtitles,
		})

	case nodeKey == "render.mp4":
		return hashPayload(struct {
			DurationSec float64             `json:"duration_sec"`
			Tracks      []TimelineTrackItem `json:"tracks"`
			SRT         string              `json:"srt"`
			AspectRatio string              `json:"aspect_ratio"`
			BGM         string              `json:"bgm"`
			BGMVol      float64             `json:"bgm_vol"`
			Subtitles   *bool               `json:"subtitles"`
		}{
			DurationSec: proj.Timeline.DurationSec,
			Tracks:      proj.Timeline.Tracks,
			SRT:         proj.Timeline.SRT,
			AspectRatio: proj.Script.AspectRatio,
			BGM:         proj.Script.BGMURL,
			BGMVol:      proj.Script.BGMVolume,
			Subtitles:   proj.Script.ShowSubtitles,
		})

	default:
		return ""
	}
}

// ExpectedNodeKeys 返回当前工程所有应有的 DAG 节点键（按确定性顺序）。
func ExpectedNodeKeys(proj *DramaProject) []string {
	if proj == nil {
		return nil
	}
	var keys []string
	for _, c := range proj.Characters {
		if strings.TrimSpace(c.Role) == "旁白" {
			continue
		}
		keys = append(keys, PortraitNodeKey(c.ID))
	}
	for _, s := range proj.Scenes {
		keys = append(keys, SceneNodeKey(s.ID))
	}
	for _, pr := range proj.Props {
		keys = append(keys, PropNodeKey(pr.ID))
	}
	shots := make([]ShotSpec, len(proj.Shots))
	copy(shots, proj.Shots)
	sort.Slice(shots, func(i, j int) bool { return shots[i].Index < shots[j].Index })
	for _, sh := range shots {
		keys = append(keys, KeyframeNodeKey(sh.ID))
		if effectiveShotAudioRoute(proj, sh) != "same_pass" && sh.hasTTSContent() {
			keys = append(keys, TTSNodeKey(sh.ID))
		}
		keys = append(keys, VideoNodeKey(sh.ID))
	}
	if len(shots) > 0 {
		keys = append(keys, TimelineNodeKey())
	}
	return keys
}

// SyncNodeHashesAndStates 补齐缺失节点，并将输入已变化且未锁定的 ready/degraded 节点连带标为 stale。
// 当 initEmptyHashes 为 true（用于旧数据迁移）时，会把空 input_hash 的 ready 节点初始化为当前 hash。
func SyncNodeHashesAndStates(proj *DramaProject, initEmptyHashes bool) {
	if proj == nil {
		return
	}
	proj.EnsureMaps()
	keys := ExpectedNodeKeys(proj)
	for _, key := range keys {
		curHash := ComputeNodeInputHash(proj, key)
		st, ok := proj.Nodes[key]
		if !ok || st == nil {
			proj.Nodes[key] = &NodeState{
				Status:    StatusPending,
				InputHash: "",
			}
			continue
		}
		if st.Locked {
			continue
		}
		if (st.Status == StatusReady || st.Status == StatusDegraded) && st.InputHash == "" && initEmptyHashes {
			st.InputHash = curHash
			continue
		}
		if (st.Status == StatusReady || st.Status == StatusDegraded) && st.InputHash != curHash {
			st.Status = StatusStale
		}
	}
	// 配音尚未重算时，下游持有的资产 ID 未变，也需要等待新的配音产物。
	for _, shot := range proj.Shots {
		key := TTSNodeKey(shot.ID)
		tts := proj.Nodes[key]
		if tts == nil || tts.Locked || tts.Status != StatusStale || effectiveShotAudioRoute(proj, shot) == "same_pass" {
			continue
		}
		for _, downstream := range []string{VideoNodeKey(shot.ID), TimelineNodeKey(), RenderMP4NodeKey()} {
			if st := proj.Nodes[downstream]; st != nil && !st.Locked && (st.Status == StatusReady || st.Status == StatusDegraded) {
				st.Status = StatusStale
			}
		}
	}
}
