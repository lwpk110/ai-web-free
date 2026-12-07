package handler

import (
	"strings"
	"testing"

	"ai-web-free/internal/drama"
	"ai-web-free/internal/provider"
)

func TestDramaProjectSingleChannelLockNoDriftAcrossShots(t *testing.T) {
	reg := provider.NewRegistry()
	reg.Register(provider.NewSiliconFlowProvider([]string{"sk-sf-1"}, "https://api.siliconflow.cn/v1"))
	reg.Register(provider.NewDashScopeProvider([]string{"sk-ds-1"}, "https://dashscope.aliyuncs.com/api/v1"))
	reg.Register(provider.NewJimengProvider([]string{"jm-sess-1"}))

	vh := NewVideoHandler(reg, nil)
	exec := NewGatewayDramaExecutor(nil, nil, reg, nil, nil, nil, vh, nil)

	proj := &drama.DramaProject{
		ID:            "proj-lock-1",
		SchemaVersion: 1,
		Script: drama.ScriptSpec{
			Title:         "不漂移测试",
			RoutingPolicy: "free_first",
		},
		Shots: []drama.ShotSpec{
			{ID: "sh1", Index: 1, Dialogue: "第一镜"},
			{ID: "sh2", Index: 2, Dialogue: "第二镜"},
			{ID: "sh3", Index: 3, Dialogue: "第三镜"},
		},
	}

	changed, logs := exec.EnsureLockedChannels(proj)
	if !changed {
		t.Fatalf("expected initial EnsureLockedChannels to lock channels")
	}
	if len(logs) < 2 {
		t.Fatalf("expected channel lock logs for image & video, got %v", logs)
	}
	lockedImg := proj.Script.LockedImageModel
	lockedVid := proj.Script.LockedVideoModel
	if lockedImg == "" || lockedVid == "" {
		t.Fatalf("expected both locked image and video models, got img=%q vid=%q", lockedImg, lockedVid)
	}

	// Simulate 20 repeated picks across portraits, scenes, keyframes, and video clips -> must never drift!
	for i := 0; i < 20; i++ {
		if m := exec.pickImageModel(proj); m != lockedImg {
			t.Fatalf("image model drifted on call %d: got %q, want %q", i, m, lockedImg)
		}
		if v := exec.pickVideoModel(proj, true); v != lockedVid {
			t.Fatalf("video model drifted on call %d: got %q, want %q", i, v, lockedVid)
		}
	}

	// When locked provider is removed from AllowedImageProviders, EnsureLockedChannels emits warning and falls back cleanly.
	proj.Script.AllowedImageProviders = []string{"dashscope"}
	changed2, logs2 := exec.EnsureLockedChannels(proj)
	if !changed2 {
		t.Fatalf("expected re-lock when original locked provider disallowed")
	}
	if proj.Script.LockedImageProvider != "dashscope" || proj.Script.LockedImageModel != "wanx-v1" {
		t.Fatalf("expected fallback lock to dashscope/wanx-v1, got %s/%s", proj.Script.LockedImageProvider, proj.Script.LockedImageModel)
	}
	if len(logs2) == 0 || !strings.Contains(logs2[0], "告警降级") {
		t.Fatalf("expected warning log on fallback, got %v", logs2)
	}
}

func TestBuildVideoPromptLockConditionalExemption(t *testing.T) {
	proj := &drama.DramaProject{
		Script: drama.ScriptSpec{
			StyleSnapshot: "UE5 国风 3D 仙侠",
		},
		Characters: []drama.CharacterSpec{
			{
				ID:              "c1",
				Name:            "云汐",
				Role:            "女主",
				AppearanceBible: "青白色广袖长裙，白玉发簪",
				ContinuityLocks: []drama.ContinuityLockSpec{
					{LockID: "LOCK-HAIR", Phrase: "silver jade hairpin on left bun"},
				},
			},
		},
	}
	shot := drama.ShotSpec{
		ID:           "sh1",
		SpeakerID:    "c1",
		CameraMove:   "Push In",
		Action:       "转头望向远方",
		BlockingNote: "站立在廊桥右侧",
	}

	i2vPrompt := buildVideoPromptWithLockExemption(proj, shot, true)
	if strings.Contains(i2vPrompt, "青白色广袖长裙") || strings.Contains(i2vPrompt, "LOCK-HAIR") {
		t.Fatalf("I2V prompt should exempt static outfit/LOCK words when first frame attached, got: %s", i2vPrompt)
	}
	if !strings.Contains(i2vPrompt, "Push In") || !strings.Contains(i2vPrompt, "Blocking:") {
		t.Fatalf("I2V prompt missing motion/blocking cues: %s", i2vPrompt)
	}

	t2vPrompt := buildVideoPromptWithLockExemption(proj, shot, false)
	if !strings.Contains(t2vPrompt, "青白色广袖长裙") || !strings.Contains(t2vPrompt, "LOCK-HAIR") {
		t.Fatalf("T2V prompt should inject AppearanceBible and ContinuityLocks when no first frame, got: %s", t2vPrompt)
	}
}
