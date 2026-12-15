package drama

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSentenceSubtitlesUseSelectedAudioAndMatchDraft(t *testing.T) {
	duration := 1.2
	project := &DramaProject{
		ID: "subtitles",
		Shots: []ShotSpec{
			{ID: "end", Index: 3, Dialogue: "All set.\r\n「走吧！」", DurationSec: 2, AudioRoute: "same_pass"},
			{ID: "intro", Index: 1, Action: "开门", DurationSec: 2},
			{ID: "middle", Index: 2, Dialogue: "等一下！温度是 3.5 度。", DurationSec: 4, Audio: "selected", SpeakerID: "a"},
		},
		Assets: map[string]AssetSpec{"selected": {Kind: "audio", URL: "/storage/audio/selected.wav", AudioDurationSec: &duration}},
	}
	tl := AssembleTimeline(project)
	wantTexts := []string{"等一下！", "温度是 3.5 度。", "All set.", "「走吧！」"}
	var texts []string
	for i, cue := range tl.Subtitles {
		texts = append(texts, cue.Text)
		if cue.EndMS <= cue.StartMS || (i > 0 && cue.StartMS < tl.Subtitles[i-1].EndMS) {
			t.Fatalf("字幕重叠或时长为零: %+v", tl.Subtitles)
		}
	}
	if !reflect.DeepEqual(texts, wantTexts) {
		t.Fatalf("逐句文本错误: %q", texts)
	}
	if tl.Subtitles[0].StartMS != 2000 || tl.Subtitles[1].EndMS != 3200 || tl.Subtitles[0].SpeakerID != "a" ||
		tl.Subtitles[2].StartMS != 6000 || tl.Subtitles[3].EndMS != 8000 {
		t.Fatalf("字幕超出对应配音或分镜时段: %+v", tl.Subtitles)
	}
	if !strings.HasPrefix(tl.SRT, "1\n00:00:02,000 --> ") || !strings.Contains(tl.SRT, "\n\n4\n") {
		t.Fatalf("SRT 编号错误: %s", tl.SRT)
	}

	var draft struct {
		Tracks []struct {
			Type     string
			Segments []struct {
				Target struct{ Start, Duration int64 } `json:"target_timerange"`
			}
		}
	}
	if err := json.Unmarshal(tl.JianyingDraft, &draft); err != nil {
		t.Fatal(err)
	}
	track := draft.Tracks[2]
	if track.Type != "text" || len(track.Segments) != len(tl.Subtitles) {
		t.Fatalf("剪映字幕轨与 SRT 不一致: %+v", track)
	}
	for i, seg := range track.Segments {
		cue := tl.Subtitles[i]
		if seg.Target.Start != cue.StartMS*1000 || seg.Target.Duration != (cue.EndMS-cue.StartMS)*1000 {
			t.Fatalf("剪映字幕和 SRT 时间不同: %+v / %+v", seg, cue)
		}
	}

	project.Timeline = tl
	hash := ComputeNodeInputHash(project, TimelineNodeKey())
	duration = 3
	if hash == ComputeNodeInputHash(project, TimelineNodeKey()) {
		t.Fatal("配音时长变化未更新装配节点输入")
	}
	export, err := ExportJianyingDraftDir(project, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Clean(export.SRTPath))
	if err != nil || export.SubtitleCount != 4 || !strings.Contains(string(raw), "00:00:05,000") {
		t.Fatalf("导出没有采用更新后的配音时长: %s (%v)", raw, err)
	}
}

func TestSubtitleCuesFitIntoMillisecondBoundaries(t *testing.T) {
	cues := shotSubtitleCues(ShotSpec{Dialogue: "一。二。三。四。"}, 1, 1.002, 0)
	if len(cues) != 2 || cues[0].StartMS != 1000 || cues[0].EndMS != 1001 ||
		cues[1].StartMS != 1001 || cues[1].EndMS != 1002 || cues[1].Text != "二。 三。 四。" {
		t.Fatalf("极短配音字幕时间错误: %+v", cues)
	}
}
