package drama

import (
	"strings"
	"testing"
)

func buildValidTestProject() *DramaProject {
	return &DramaProject{
		ID:            "proj-valid-1",
		SchemaVersion: 1,
		Revision:      1,
		SeriesID:      "changsheng-jinian-v01",
		EpisodeNumber: 1,
		CollectionID:  "col-series-1",
		Outline: &OutlineSpec{
			NovelSource:       "长生纪年 第一卷",
			ChapterRange:      "Ch.1-Ch.3",
			HookSummary:       "雨夜断桥，哑女苏晚晴以血画符拦下玄铁马车",
			TargetDurationSec: 120,
		},
		Script: ScriptSpec{
			Title:             "第一集 · 雨夜断桥",
			Genre:             "国漫仙侠",
			AspectRatio:       "9:16",
			Style:             "国风3D暗黑写实",
			TargetDurationSec: 120,
			LockedImageModel:  "gemini-2.5-flash-image",
			LockedVideoModel:  "veo-3-fast",
		},
		Characters: []CharacterSpec{
			{
				ID:              "char-su",
				Name:            "苏晚晴",
				Role:            "女主（哑女）",
				SilentOnly:      true,
				AppearanceBible: "素白麻衣，左腕缠旧红绳，清冷倔强",
				ContinuityLocks: []ContinuityLockSpec{
					{LockID: "LOCK-SU-ROPE", Scope: "wrist", Phrase: "faded red cord on left wrist"},
				},
			},
			{
				ID:              "char-gu",
				Name:            "顾长生",
				Role:            "男主",
				AppearanceBible: "玄青长袍，佩古剑，眼神冷冽",
				ContinuityLocks: []ContinuityLockSpec{
					{LockID: "LOCK-GU-ROBE", Scope: "outfit", Phrase: "dark cyan robe with silver embroidery"},
				},
			},
		},
		Scenes: []SceneSpec{
			{
				ID:          "scene-bridge",
				Name:        "雨夜断桥",
				Environment: "残破青石拱桥，暴雨如注，桥下湍急墨色江水",
				Lighting:    "冷蓝月光与灯笼暖橙逆光",
			},
		},
		Props: []PropSpec{
			{
				ID:             "prop-jade",
				Name:           "残缺青铜玉佩",
				VisualPrompt:   "半块裂纹古玉佩，边缘刻有篆文",
				ScaleNote:      "掌心大小",
				ContinuityLock: "LOCK-JADE-CRACK",
			},
		},
		Shots: []ShotSpec{
			{
				ID:           "shot-1",
				Index:        1,
				SceneID:      "scene-bridge",
				SpeakerID:    "char-gu",
				CharacterIDs: []string{"char-su", "char-gu"},
				PropIDs:      []string{"prop-jade"},
				ShotType:     "特写",
				CameraMove:   "Push In",
				Action:       "暴雨骤然倾泻，苏晚晴默默举起残缺玉佩拦在马车前，眼神决绝不发一言",
				Dialogue:     "让开，否则生死不论。",
				HookNote:     "冷开场强冲突：雨夜血玉拦车",
				DurationSec:  55,
			},
			{
				ID:           "shot-2",
				Index:        2,
				SceneID:      "scene-bridge",
				SpeakerID:    "char-su",
				CharacterIDs: []string{"char-su"},
				PropIDs:      []string{"prop-jade"},
				ShotType:     "近景",
				CameraMove:   "Static",
				Action:       "苏晚晴紧咬嘴唇不说话，指尖在掌心写出一个救字",
				Dialogue:     "（OS）哪怕拼尽性命，也要护住这半块玉佩。",
				DurationSec:  60,
			},
		},
		Assets: map[string]AssetSpec{},
		Nodes:  map[string]*NodeState{},
	}
}

func TestValidateProjectPassesCleanly(t *testing.T) {
	proj := buildValidTestProject()
	rep := ValidateProject(proj)
	if !rep.Passed {
		t.Fatalf("expected valid project to pass, got errors=%+v", rep.Errors)
	}
	if len(rep.Warnings) != 0 {
		t.Fatalf("expected 0 warnings for clean project, got warnings=%+v", rep.Warnings)
	}
	if !rep.Metrics.OpeningHookPresent || rep.Metrics.SilentCharCount != 1 || rep.Metrics.PropCount != 1 {
		t.Fatalf("unexpected metrics: %+v", rep.Metrics)
	}
}

func TestValidateProjectBlocksSilentCharacterSpeakingAndLipCues(t *testing.T) {
	proj := buildValidTestProject()
	// 1. 哑角直接输出非 OS 台词 -> 必须 ERROR 拦截
	proj.Shots[1].Dialogue = "求求你救救我！"
	rep := ValidateProject(proj)
	if rep.Passed {
		t.Fatalf("expected validation to fail when silent_only character speaks")
	}
	foundSpeakErr := false
	for _, e := range rep.Errors {
		if e.Code == "SILENT_CHARACTER_SPEAKING" {
			foundSpeakErr = true
		}
	}
	if !foundSpeakErr {
		t.Fatalf("expected SILENT_CHARACTER_SPEAKING error, got %+v", rep.Errors)
	}

	// 2. 清空台词，但动作包含“开口说话”口型词 -> 同样 ERROR 拦截
	proj.Shots[1].Dialogue = ""
	proj.Shots[1].Action = "苏晚晴突然张嘴说话并大喊求救"
	rep2 := ValidateProject(proj)
	if rep2.Passed {
		t.Fatalf("expected validation to fail on silent character lip-sync cue")
	}
	foundLipErr := false
	for _, e := range rep2.Errors {
		if e.Code == "SILENT_CHARACTER_LIP_CUE" {
			foundLipErr = true
		}
	}
	if !foundLipErr {
		t.Fatalf("expected SILENT_CHARACTER_LIP_CUE error, got %+v", rep2.Errors)
	}
}

func TestValidateProjectChecksMissingRefsUnlockedModelsAndThreeViewWarning(t *testing.T) {
	proj := buildValidTestProject()
	proj.Script.LockedImageModel = ""
	proj.Script.LockedVideoModel = ""
	proj.Shots[0].SceneID = "missing-scene"
	proj.Shots[0].PropIDs = []string{"missing-prop"}
	proj.Shots[0].PolishedVideoPrompt = "character turnaround three-view sheet walking"
	proj.Shots[0].Dialogue = "这是一句非常非常长长到离谱一定会超过三十五个汉字上限而且按语速肯定读不完的超长台词啊哈哈哈哈"
	proj.Shots[0].DurationSec = 4

	rep := ValidateProject(proj)
	if rep.Passed {
		t.Fatalf("expected validation to fail on missing scene/prop refs")
	}

	errCodes := map[string]bool{}
	for _, e := range rep.Errors {
		errCodes[e.Code] = true
	}
	if !errCodes["MISSING_SCENE_REF"] || !errCodes["MISSING_PROP_REF"] {
		t.Fatalf("missing expected ref errors, got %+v", rep.Errors)
	}

	warnCodes := map[string]bool{}
	for _, w := range rep.Warnings {
		warnCodes[w.Code] = true
	}
	for _, expected := range []string{"MODEL_IMAGE_UNLOCKED", "MODEL_VIDEO_UNLOCKED", "THREE_VIEW_REF_RISK", "DIALOGUE_TOO_LONG", "DIALOGUE_EXCEEDS_SHOT_DURATION"} {
		if !warnCodes[expected] {
			t.Fatalf("expected warning %s, got %+v", expected, rep.Warnings)
		}
	}
}

func TestValidateProjectDetectsDuplicateIDsAndDurationRange(t *testing.T) {
	proj := buildValidTestProject()
	proj.Characters = append(proj.Characters, CharacterSpec{
		ID:              "char-su",
		Name:            "重复ID",
		AppearanceBible: "test",
	})
	proj.Script.TargetDurationSec = 0
	proj.Outline.TargetDurationSec = 0
	proj.Shots[0].DurationSec = 5
	proj.Shots[1].DurationSec = 5

	rep := ValidateProject(proj)
	if rep.Passed {
		t.Fatalf("expected duplicate character id error")
	}
	hasDup := false
	for _, e := range rep.Errors {
		if e.Code == "DUPLICATE_CHARACTER_ID" {
			hasDup = true
		}
	}
	if !hasDup {
		t.Fatalf("expected DUPLICATE_CHARACTER_ID, got %+v", rep.Errors)
	}
	hasDurWarn := false
	for _, w := range rep.Warnings {
		if w.Code == "DURATION_OUT_OF_DEFAULT_RANGE" && strings.Contains(w.Message, "90–150s") {
			hasDurWarn = true
		}
	}
	if !hasDurWarn {
		t.Fatalf("expected DURATION_OUT_OF_DEFAULT_RANGE warning, got %+v", rep.Warnings)
	}
}
