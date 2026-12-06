package drama

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

func formatSRTTime(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	totalMs := int(sec*1000 + 0.5)
	ms := totalMs % 1000
	totalSec := totalMs / 1000
	s := totalSec % 60
	m := (totalSec / 60) % 60
	h := totalSec / 3600
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms)
}

func aspectRatioCanvasSize(ar string) (int, int) {
	switch strings.TrimSpace(ar) {
	case "16:9":
		return 1920, 1080
	case "1:1":
		return 1080, 1080
	default:
		return 1080, 1920
	}
}

// AssembleTimeline 根据当前工程的分镜、视频/关键帧与配音产物组装结构化时间线、SRT 字幕与完整剪映草稿（含文本字幕轨与 draft_meta_info）。
func AssembleTimeline(proj *DramaProject) TimelineSpec {
	if proj == nil {
		return TimelineSpec{}
	}
	shots := make([]ShotSpec, len(proj.Shots))
	copy(shots, proj.Shots)
	sort.Slice(shots, func(i, j int) bool { return shots[i].Index < shots[j].Index })

	tracks := make([]TimelineTrackItem, 0, len(shots))
	var srtLines []string
	cursor := 0.0
	canvasW, canvasH := aspectRatioCanvasSize(proj.Script.AspectRatio)

	type jyTimerange struct {
		Start    int64 `json:"start"`
		Duration int64 `json:"duration"`
	}
	type jyMaterialVideo struct {
		ID           string `json:"id"`
		MaterialName string `json:"material_name,omitempty"`
		Path         string `json:"path"`
		Type         string `json:"type"`
		Width        int    `json:"width,omitempty"`
		Height       int    `json:"height,omitempty"`
		Duration     int64  `json:"duration"`
	}
	type jyMaterialAudio struct {
		ID       string `json:"id"`
		Name     string `json:"name,omitempty"`
		Path     string `json:"path"`
		Type     string `json:"type"`
		Duration int64  `json:"duration"`
	}
	type jyMaterialText struct {
		ID            string  `json:"id"`
		Type          string  `json:"type"`
		Content       string  `json:"content"`
		FontSize      float64 `json:"font_size"`
		TextColor     string  `json:"text_color"`
		BorderColor   string  `json:"border_color,omitempty"`
		Alignment     int     `json:"alignment"`
		RecognizeType int     `json:"recognize_type,omitempty"`
	}
	type jySegment struct {
		ID          string      `json:"id"`
		MaterialID  string      `json:"material_id"`
		TargetTimer jyTimerange `json:"target_timerange"`
		SourceTimer jyTimerange `json:"source_timerange"`
	}

	var jyVideos []jyMaterialVideo
	var jyAudios []jyMaterialAudio
	var jyTexts []jyMaterialText
	var jyVideoSegs []jySegment
	var jyAudioSegs []jySegment
	var jyTextSegs []jySegment

	type jyMetaMaterial struct {
		CreateTime int64  `json:"create_time"`
		Duration   int64  `json:"duration"`
		ExtraInfo  string `json:"extra_info"`
		FilePath   string `json:"file_Path"`
		ID         string `json:"id"`
		Metetype   string `json:"metetype"`
		Type       int    `json:"type"`
		Width      int    `json:"width,omitempty"`
		Height     int    `json:"height,omitempty"`
	}
	var metaMaterials []jyMetaMaterial
	nowUnix := time.Now().Unix()

	for idx, sh := range shots {
		dur := sh.DurationSec
		if sh.ActualAudioDuration > 0 {
			dur = sh.ActualAudioDuration
		}
		if dur < 1.5 {
			dur = 4.0
		}

		renderMode := "ken_burns"
		visualURL := ""
		videoAssetID := sh.Video
		if videoAssetID == "" {
			if st := proj.Nodes[VideoNodeKey(sh.ID)]; st != nil && st.Status == StatusReady && st.Output != "" {
				videoAssetID = st.Output
			}
		}
		if videoAssetID != "" {
			if a, ok := proj.Assets[videoAssetID]; ok && a.URL != "" {
				visualURL = a.URL
				renderMode = "video"
			}
		}
		if visualURL == "" && sh.Keyframe != "" {
			if a, ok := proj.Assets[sh.Keyframe]; ok && a.URL != "" {
				visualURL = a.URL
			}
		}
		audioURL := ""
		if sh.Audio != "" {
			if a, ok := proj.Assets[sh.Audio]; ok && a.URL != "" {
				audioURL = a.URL
			}
		}
		audioRoute := effectiveShotAudioRoute(proj, sh)

		startSec := cursor
		endSec := cursor + dur
		cursor = endSec

		tracks = append(tracks, TimelineTrackItem{
			ShotID:      sh.ID,
			Index:       sh.Index,
			StartSec:    startSec,
			EndSec:      endSec,
			DurationSec: dur,
			RenderMode:  renderMode,
			VisualURL:   visualURL,
			AudioURL:    audioURL,
			AudioRoute:  audioRoute,
			Dialogue:    sh.Dialogue,
			Transition:  sh.Transition,
			CameraMove:  sh.CameraMove,
		})

		usStart := int64(startSec * 1_000_000)
		usDur := int64(dur * 1_000_000)

		dialogue := strings.TrimSpace(sh.Dialogue)
		if dialogue != "" {
			srtLines = append(srtLines, fmt.Sprintf("%d\n%s --> %s\n%s\n",
				idx+1, formatSRTTime(startSec), formatSRTTime(endSec), dialogue))

			tmatID := "tmat_" + sh.ID
			textPayload, _ := json.Marshal(map[string]interface{}{
				"text": dialogue,
				"styles": []map[string]interface{}{
					{
						"fill": map[string]interface{}{"content": map[string]interface{}{"solid": map[string]interface{}{"color": []float64{1, 1, 1}}}},
						"size": 8.0,
						"range": []int{0, len([]rune(dialogue))},
					},
				},
			})
			jyTexts = append(jyTexts, jyMaterialText{
				ID:          tmatID,
				Type:        "subtitle",
				Content:     string(textPayload),
				FontSize:    8.0,
				TextColor:   "#FFFFFF",
				BorderColor: "#000000",
				Alignment:   1,
			})
			jyTextSegs = append(jyTextSegs, jySegment{
				ID:          "tseg_" + sh.ID,
				MaterialID:  tmatID,
				TargetTimer: jyTimerange{Start: usStart, Duration: usDur},
				SourceTimer: jyTimerange{Start: 0, Duration: usDur},
			})
		}

		if visualURL != "" {
			matID := "vmat_" + sh.ID
			matType := "photo"
			if renderMode == "video" {
				matType = "video"
			}
			jyVideos = append(jyVideos, jyMaterialVideo{
				ID:           matID,
				MaterialName: fmt.Sprintf("shot_%02d_%s", sh.Index, sh.ID),
				Path:         visualURL,
				Type:         matType,
				Width:        canvasW,
				Height:       canvasH,
				Duration:     usDur,
			})
			jyVideoSegs = append(jyVideoSegs, jySegment{
				ID:          "vseg_" + sh.ID,
				MaterialID:  matID,
				TargetTimer: jyTimerange{Start: usStart, Duration: usDur},
				SourceTimer: jyTimerange{Start: 0, Duration: usDur},
			})
			metaMaterials = append(metaMaterials, jyMetaMaterial{
				CreateTime: nowUnix,
				Duration:   usDur,
				ExtraInfo:  fmt.Sprintf("shot_%02d", sh.Index),
				FilePath:   visualURL,
				ID:         matID,
				Metetype:   matType,
				Type:       0,
				Width:      canvasW,
				Height:     canvasH,
			})
		}
		if audioURL != "" {
			matID := "amat_" + sh.ID
			jyAudios = append(jyAudios, jyMaterialAudio{
				ID:       matID,
				Name:     fmt.Sprintf("shot_%02d_tts.mp3", sh.Index),
				Path:     audioURL,
				Type:     "extract_music",
				Duration: usDur,
			})
			jyAudioSegs = append(jyAudioSegs, jySegment{
				ID:          "aseg_" + sh.ID,
				MaterialID:  matID,
				TargetTimer: jyTimerange{Start: usStart, Duration: usDur},
				SourceTimer: jyTimerange{Start: 0, Duration: usDur},
			})
			metaMaterials = append(metaMaterials, jyMetaMaterial{
				CreateTime: nowUnix,
				Duration:   usDur,
				ExtraInfo:  fmt.Sprintf("shot_%02d_tts.mp3", sh.Index),
				FilePath:   audioURL,
				ID:         matID,
				Metetype:   "music",
				Type:       1,
			})
		}
	}

	if jyVideos == nil {
		jyVideos = []jyMaterialVideo{}
	}
	if jyAudios == nil {
		jyAudios = []jyMaterialAudio{}
	}
	if jyTexts == nil {
		jyTexts = []jyMaterialText{}
	}
	if jyVideoSegs == nil {
		jyVideoSegs = []jySegment{}
	}
	if jyAudioSegs == nil {
		jyAudioSegs = []jySegment{}
	}
	if jyTextSegs == nil {
		jyTextSegs = []jySegment{}
	}
	if metaMaterials == nil {
		metaMaterials = []jyMetaMaterial{}
	}

	totalUs := int64(cursor * 1_000_000)
	draft := map[string]interface{}{
		"id":       proj.ID,
		"name":     proj.Script.Title,
		"fps":      30,
		"duration": totalUs,
		"canvas_config": map[string]interface{}{
			"width":  canvasW,
			"height": canvasH,
			"ratio":  proj.Script.AspectRatio,
		},
		"materials": map[string]interface{}{
			"videos": jyVideos,
			"audios": jyAudios,
			"texts":  jyTexts,
		},
		"tracks": []map[string]interface{}{
			{"id": "track-video-main", "type": "video", "segments": jyVideoSegs},
			{"id": "track-audio-dialogue", "type": "audio", "segments": jyAudioSegs},
			{"id": "track-text-subtitles", "type": "text", "segments": jyTextSegs},
		},
	}
	draftBytes, _ := json.Marshal(draft)

	draftMeta := map[string]interface{}{
		"draft_id":           proj.ID,
		"draft_name":         proj.Script.Title,
		"draft_fold_path":    "",
		"draft_root_path":    "",
		"tm_duration":        totalUs,
		"tm_draft_create":    nowUnix * 1_000_000,
		"tm_draft_modified":  nowUnix * 1_000_000,
		"draft_is_invisible": false,
		"draft_materials": []map[string]interface{}{
			{"type": 0, "value": metaMaterials},
		},
	}
	draftMetaBytes, _ := json.Marshal(draftMeta)

	return TimelineSpec{
		DurationSec:       cursor,
		Tracks:            tracks,
		SRT:               strings.Join(srtLines, "\n"),
		JianyingDraft:     draftBytes,
		JianyingDraftMeta: draftMetaBytes,
	}
}
