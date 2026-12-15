package drama

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func formatSRTTime(totalMs int64) string {
	totalMs = max(0, totalMs)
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
	sort.SliceStable(shots, func(i, j int) bool { return shots[i].Index < shots[j].Index })

	tracks := make([]TimelineTrackItem, 0, len(shots))
	var subtitles []SubtitleCue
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

	for _, sh := range shots {
		dur := sh.DurationSec
		if sh.ActualAudioDuration > 0 {
			dur = sh.ActualAudioDuration
		}
		if dur < 1.5 && (dur <= 0 || len(proj.Assets[sh.Audio].DialogueSegments) == 0) {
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
		var spokenSec float64
		if sh.Audio != "" {
			if a, ok := proj.Assets[sh.Audio]; ok && a.URL != "" {
				audioURL = a.URL
				if effectiveShotAudioRoute(proj, sh) == "separate" {
					spokenSec = sh.ActualAudioDuration
					if a.AudioDurationSec != nil && *a.AudioDurationSec > 0 {
						spokenSec = *a.AudioDurationSec
					}
				}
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
			Dialogue:    sh.dialogueText(),
			Transition:  sh.Transition,
			CameraMove:  sh.CameraMove,
		})

		usStart := int64(startSec * 1_000_000)
		usDur := int64(dur * 1_000_000)

		segments := proj.Assets[sh.Audio].DialogueSegments
		cues := shotSubtitleCues(sh, startSec, endSec, spokenSec)
		if len(sh.DialogueLines) > 0 || (audioRoute == "separate" && len(segments) > 0) {
			cues = structuredSubtitleCues(sh, startSec, endSec, spokenSec, segments)
		}
		for i, cue := range cues {
			subtitles = append(subtitles, cue)
			dialogue := cue.Text
			textID := fmt.Sprintf("%s_%d", sh.ID, i+1)
			tmatID := "tmat_" + textID
			textDur := (cue.EndMS - cue.StartMS) * 1000
			textPayload, _ := json.Marshal(map[string]interface{}{
				"text": dialogue,
				"styles": []map[string]interface{}{
					{
						"fill":  map[string]interface{}{"content": map[string]interface{}{"solid": map[string]interface{}{"color": []float64{1, 1, 1}}}},
						"size":  8.0,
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
				ID:          "tseg_" + textID,
				MaterialID:  tmatID,
				TargetTimer: jyTimerange{Start: cue.StartMS * 1000, Duration: textDur},
				SourceTimer: jyTimerange{Start: 0, Duration: textDur},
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
			ext := "mp3"
			if len(segments) > 0 {
				ext = "wav"
			}
			matID := "amat_" + sh.ID
			jyAudios = append(jyAudios, jyMaterialAudio{
				ID:       matID,
				Name:     fmt.Sprintf("shot_%02d_tts.%s", sh.Index, ext),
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
				ExtraInfo:  fmt.Sprintf("shot_%02d_tts.%s", sh.Index, ext),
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
		DurationSec:           cursor,
		Tracks:                tracks,
		SRT:                   subtitlesSRT(subtitles),
		Subtitles:             subtitles,
		SubtitleTimingVersion: subtitleTimingVersion,
		JianyingDraft:         draftBytes,
		JianyingDraftMeta:     draftMetaBytes,
	}
}

// JianyingExportResult 描述剪映草稿目录导出的结构化结果与校验摘要。
type JianyingExportResult struct {
	ProjectID        string  `json:"project_id"`
	Title            string  `json:"title"`
	OutputDir        string  `json:"output_dir"`
	DraftContentPath string  `json:"draft_content_path"`
	DraftMetaPath    string  `json:"draft_meta_path"`
	SRTPath          string  `json:"srt_path,omitempty"`
	DurationSec      float64 `json:"duration_sec"`
	ShotCount        int     `json:"shot_count"`
	TrackCount       int     `json:"track_count"`
	SubtitleCount    int     `json:"subtitle_count"`
	VideoMaterialCnt int     `json:"video_materials"`
	AudioMaterialCnt int     `json:"audio_materials"`
}

func prettyJSONBytes(raw json.RawMessage) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		return raw, nil
	}
	return buf.Bytes(), nil
}

// ExportJianyingDraftDir 将短剧工程的时间线与字幕轨导出为本地剪映草稿目录（draft_content.json + draft_meta_info.json + subtitles.srt）。
func ExportJianyingDraftDir(proj *DramaProject, outputDir string) (*JianyingExportResult, error) {
	if proj == nil {
		return nil, fmt.Errorf("project is nil")
	}
	dir := strings.TrimSpace(outputDir)
	if dir == "" {
		return nil, fmt.Errorf("output_dir is required")
	}
	absDir, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return nil, fmt.Errorf("resolve output_dir: %w", err)
	}
	if mkErr := os.MkdirAll(absDir, 0755); mkErr != nil {
		return nil, fmt.Errorf("create jianying draft dir: %w", mkErr)
	}

	tl := proj.Timeline
	if len(proj.Shots) > 0 || len(tl.JianyingDraft) == 0 || len(tl.JianyingDraftMeta) == 0 {
		tl = AssembleTimeline(proj)
	}

	var draftMap map[string]interface{}
	if err := json.Unmarshal(tl.JianyingDraft, &draftMap); err != nil {
		return nil, fmt.Errorf("invalid jianying draft json: %w", err)
	}
	var metaMap map[string]interface{}
	if err := json.Unmarshal(tl.JianyingDraftMeta, &metaMap); err != nil {
		return nil, fmt.Errorf("invalid jianying meta json: %w", err)
	}
	metaMap["draft_fold_path"] = absDir
	metaMap["draft_root_path"] = filepath.Dir(absDir)
	updatedMetaRaw, _ := json.Marshal(metaMap)

	draftPretty, _ := prettyJSONBytes(tl.JianyingDraft)
	metaPretty, _ := prettyJSONBytes(updatedMetaRaw)

	draftPath := filepath.Join(absDir, "draft_content.json")
	if err := os.WriteFile(draftPath, draftPretty, 0644); err != nil {
		return nil, fmt.Errorf("write draft_content.json: %w", err)
	}
	metaPath := filepath.Join(absDir, "draft_meta_info.json")
	if err := os.WriteFile(metaPath, metaPretty, 0644); err != nil {
		return nil, fmt.Errorf("write draft_meta_info.json: %w", err)
	}

	srtPath := ""
	if strings.TrimSpace(tl.SRT) != "" {
		srtPath = filepath.Join(absDir, "subtitles.srt")
		if err := os.WriteFile(srtPath, []byte(tl.SRT), 0644); err != nil {
			return nil, fmt.Errorf("write subtitles.srt: %w", err)
		}
	}

	trackCount := 0
	if tracks, ok := draftMap["tracks"].([]interface{}); ok {
		trackCount = len(tracks)
	}
	subtitleCount, videoMatCnt, audioMatCnt := 0, 0, 0
	if mats, ok := draftMap["materials"].(map[string]interface{}); ok {
		if texts, ok := mats["texts"].([]interface{}); ok {
			subtitleCount = len(texts)
		}
		if vids, ok := mats["videos"].([]interface{}); ok {
			videoMatCnt = len(vids)
		}
		if auds, ok := mats["audios"].([]interface{}); ok {
			audioMatCnt = len(auds)
		}
	}

	return &JianyingExportResult{
		ProjectID:        proj.ID,
		Title:            proj.Script.Title,
		OutputDir:        absDir,
		DraftContentPath: draftPath,
		DraftMetaPath:    metaPath,
		SRTPath:          srtPath,
		DurationSec:      tl.DurationSec,
		ShotCount:        len(proj.Shots),
		TrackCount:       trackCount,
		SubtitleCount:    subtitleCount,
		VideoMaterialCnt: videoMatCnt,
		AudioMaterialCnt: audioMatCnt,
	}, nil
}
