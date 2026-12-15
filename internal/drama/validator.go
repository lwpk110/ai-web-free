package drama

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type ValidationSeverity string

const (
	SeverityError   ValidationSeverity = "error"
	SeverityWarning ValidationSeverity = "warning"
)

type ValidationIssue struct {
	Code     string             `json:"code"`
	Severity ValidationSeverity `json:"severity"`
	NodeKey  string             `json:"node_key,omitempty"`
	ShotID   string             `json:"shot_id,omitempty"`
	Message  string             `json:"message"`
	Hint     string             `json:"hint,omitempty"`
}

type ValidationMetrics struct {
	TotalDurationSec   float64 `json:"total_duration_sec"`
	TargetDurationSec  int     `json:"target_duration_sec"`
	CharacterCount     int     `json:"character_count"`
	SceneCount         int     `json:"scene_count"`
	PropCount          int     `json:"prop_count"`
	ShotCount          int     `json:"shot_count"`
	SilentCharCount    int     `json:"silent_character_count"`
	MaxDialogueChars   int     `json:"max_dialogue_chars"`
	OpeningHookPresent bool    `json:"opening_hook_present"`
}

type ValidationReport struct {
	Passed   bool              `json:"passed"`
	Errors   []ValidationIssue `json:"errors"`
	Warnings []ValidationIssue `json:"warnings"`
	Metrics  ValidationMetrics `json:"metrics"`
}

func isInnerMonologueOrOS(dialogue string) bool {
	lower := strings.ToLower(strings.TrimSpace(dialogue))
	if lower == "" {
		return true
	}
	markers := []string{"(os)", "（os）", "[os]", "【os】", "心声", "内心", "os：", "os:", "内心独白", "旁白"}
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func containsThreeViewSheetCue(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	cues := []string{
		"three-view", "three_view", "three view", "turnaround", "character sheet", "model sheet",
		"三视图", "设定板", "多视角拼图", "拼合三视图", "角色设定图表",
	}
	for _, c := range cues {
		if strings.Contains(lower, c) {
			return true
		}
	}
	return false
}

func containsSpeakingMouthCue(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	// 先剔除显式表示“不说话/闭口/沉默”的否定短语，避免误判
	negated := []string{
		"不说话", "未开口", "没有开口", "无法开口", "闭口", "闭嘴", "沉默", "哑口", "无声", "silent", "without speaking", "not speaking", "mouth closed",
	}
	cleaned := lower
	for _, n := range negated {
		cleaned = strings.ReplaceAll(cleaned, n, " ")
	}
	cues := []string{
		"开口说话", "张嘴说话", "开口", "张口", "大喊", "喊道", "呼喊", "低语", "倾诉", "诉说", "念出", "说出",
		"speaking", "speaks aloud", "mouth moving", "lip-sync", "lip sync", "talking aloud",
	}
	for _, c := range cues {
		if strings.Contains(cleaned, c) {
			return true
		}
	}
	return false
}

func countDialogueRunes(s string) int {
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

func maxSentenceDialogueRunes(s string) int {
	fields := strings.FieldsFunc(strings.TrimSpace(s), func(r rune) bool {
		switch r {
		case '。', '！', '？', '!', '?', '\n', '\r':
			return true
		}
		return false
	})
	maxLen := 0
	for _, f := range fields {
		if cnt := countDialogueRunes(f); cnt > maxLen {
			maxLen = cnt
		}
	}
	if maxLen == 0 {
		return countDialogueRunes(s)
	}
	return maxLen
}

func shotContainsOpeningHook(proj *DramaProject, sh ShotSpec, highlightSet map[string]bool) bool {
	if strings.TrimSpace(sh.HookNote) != "" {
		return true
	}
	if sh.BeatID != "" && highlightSet[sh.BeatID] {
		return true
	}
	joined := strings.ToLower(sh.Action + " " + sh.ContinuityNotes + " " + sh.Dialogue + " " + sh.ShotType)
	hookTokens := []string{
		"钩子", "冲突", "反转", "悬念", "危机", "骤然", "震惊", "质问", "巴掌", "跪下", "剑指", "血", "火光", "刺杀",
		"hook", "conflict", "cliffhanger", "shock", "confront", "reveal", "extreme close", "特写",
	}
	for _, tok := range hookTokens {
		if strings.Contains(joined, tok) {
			return true
		}
	}
	if proj != nil && len(proj.Analysis.Beats) > 0 && proj.Analysis.Beats[0].HookScore >= 0.7 {
		return true
	}
	return false
}

// ValidateProject 执行纯 Go（零 CGO）确定性短剧质量门校验，覆盖模型锁、资产完备性、节奏时长、台词与哑角红线、防穿帮检查。
func ValidateProject(proj *DramaProject) ValidationReport {
	report := ValidationReport{
		Errors:   []ValidationIssue{},
		Warnings: []ValidationIssue{},
	}
	addErr := func(issue ValidationIssue) {
		issue.Severity = SeverityError
		report.Errors = append(report.Errors, issue)
	}
	addWarn := func(issue ValidationIssue) {
		issue.Severity = SeverityWarning
		report.Warnings = append(report.Warnings, issue)
	}

	if proj == nil {
		addErr(ValidationIssue{
			Code:    "PROJECT_NIL",
			Message: "短剧工程对象为空",
		})
		return report
	}

	// 1. 模型锁检查
	imgLock := strings.TrimSpace(proj.Script.LockedImageModel)
	if imgLock == "" {
		ov := strings.TrimSpace(proj.Script.ImageModelOverride)
		if ov != "" && !strings.EqualFold(ov, "auto") {
			imgLock = ov
		}
	}
	if imgLock == "" {
		addWarn(ValidationIssue{
			Code:    "MODEL_IMAGE_UNLOCKED",
			Message: "未锁定生图模型（locked_image_model 为空），跨镜头可能出现画风漂移",
			Hint:    "建议在创建或执行前锁定单一 image 模型（如 gemini-2.5-flash-image 或 gpt-image-1）",
		})
	}
	vidLock := strings.TrimSpace(proj.Script.LockedVideoModel)
	if vidLock == "" {
		ov := strings.TrimSpace(proj.Script.VideoModelOverride)
		if ov != "" && !strings.EqualFold(ov, "auto") {
			vidLock = ov
		}
	}
	if vidLock == "" {
		addWarn(ValidationIssue{
			Code:    "MODEL_VIDEO_UNLOCKED",
			Message: "未锁定视频模型（locked_video_model 为空），跨镜运动质感可能不一致",
			Hint:    "建议在 script.locked_video_model 锁定单一视频模型（如 veo-3-fast / jimeng-video-2.0）",
		})
	}

	// 2. 资产规模与完整度检查
	charMap := make(map[string]CharacterSpec, len(proj.Characters))
	silentCharCount := 0
	for i, ch := range proj.Characters {
		cid := strings.TrimSpace(ch.ID)
		if cid == "" {
			addErr(ValidationIssue{
				Code:    "EMPTY_CHARACTER_ID",
				Message: fmt.Sprintf("第 %d 个角色缺少 id", i+1),
			})
			continue
		}
		if _, dup := charMap[cid]; dup {
			addErr(ValidationIssue{
				Code:    "DUPLICATE_CHARACTER_ID",
				NodeKey: PortraitNodeKey(cid),
				Message: fmt.Sprintf("角色 ID 重复：%s", cid),
			})
		} else {
			charMap[cid] = ch
		}
		if ch.SilentOnly {
			silentCharCount++
		}
		isNarrator := strings.TrimSpace(ch.Role) == "旁白"
		if !isNarrator && strings.TrimSpace(ch.AppearanceBible) == "" && strings.TrimSpace(ch.PortraitPrompt) == "" {
			addErr(ValidationIssue{
				Code:    "EMPTY_CHARACTER_PROMPT",
				NodeKey: PortraitNodeKey(cid),
				Message: fmt.Sprintf("角色 %s (%s) 外貌圣经 appearance_bible 与 portrait_prompt 均为空", ch.Name, cid),
			})
		}
		if !isNarrator && len(ch.ContinuityLocks) == 0 {
			addWarn(ValidationIssue{
				Code:    "MISSING_CONTINUITY_LOCKS",
				NodeKey: PortraitNodeKey(cid),
				Message: fmt.Sprintf("角色 %s (%s) 未配置 continuity_locks 连戏锁", ch.Name, cid),
				Hint:    "建议补充发饰/服装/瞳色等 LOCK-* 词条防止多镜漂移",
			})
		}
		for _, p := range ch.RefAssetPaths {
			if containsThreeViewSheetCue(p) {
				addWarn(ValidationIssue{
					Code:    "THREE_VIEW_REF_RISK",
					NodeKey: PortraitNodeKey(cid),
					Message: fmt.Sprintf("角色 %s 的 ref_asset_paths 包含疑似拼合三视图路径 %q，喂给视频模型前应拆分为单视角锚点", ch.Name, p),
				})
			}
		}
	}
	if len(proj.Characters) > 6 {
		addWarn(ValidationIssue{
			Code:    "ASSET_SCALE_CHARACTERS_HIGH",
			Message: fmt.Sprintf("单集角色数量较多（%d 个），建议控制在 2~6 个核心角色以保证人脸稳定性", len(proj.Characters)),
		})
	}

	sceneMap := make(map[string]SceneSpec, len(proj.Scenes))
	for i, sc := range proj.Scenes {
		sid := strings.TrimSpace(sc.ID)
		if sid == "" {
			addErr(ValidationIssue{
				Code:    "EMPTY_SCENE_ID",
				Message: fmt.Sprintf("第 %d 个场景缺少 id", i+1),
			})
			continue
		}
		if _, dup := sceneMap[sid]; dup {
			addErr(ValidationIssue{
				Code:    "DUPLICATE_SCENE_ID",
				NodeKey: SceneNodeKey(sid),
				Message: fmt.Sprintf("场景 ID 重复：%s", sid),
			})
		} else {
			sceneMap[sid] = sc
		}
		if strings.TrimSpace(sc.Environment) == "" {
			addErr(ValidationIssue{
				Code:    "EMPTY_SCENE_PROMPT",
				NodeKey: SceneNodeKey(sid),
				Message: fmt.Sprintf("场景 %s (%s) environment 描述为空", sc.Name, sid),
			})
		}
	}
	if len(proj.Scenes) > 6 {
		addWarn(ValidationIssue{
			Code:    "ASSET_SCALE_SCENES_HIGH",
			Message: fmt.Sprintf("单集场景数量较多（%d 个），建议核心场景控制在 1~6 个", len(proj.Scenes)),
		})
	}

	propMap := make(map[string]PropSpec, len(proj.Props))
	for i, pr := range proj.Props {
		pid := strings.TrimSpace(pr.ID)
		if pid == "" {
			addErr(ValidationIssue{
				Code:    "EMPTY_PROP_ID",
				Message: fmt.Sprintf("第 %d 个道具缺少 id", i+1),
			})
			continue
		}
		if _, dup := propMap[pid]; dup {
			addErr(ValidationIssue{
				Code:    "DUPLICATE_PROP_ID",
				NodeKey: PropNodeKey(pid),
				Message: fmt.Sprintf("道具 ID 重复：%s", pid),
			})
		} else {
			propMap[pid] = pr
		}
		if strings.TrimSpace(pr.VisualPrompt) == "" {
			addErr(ValidationIssue{
				Code:    "EMPTY_PROP_PROMPT",
				NodeKey: PropNodeKey(pid),
				Message: fmt.Sprintf("道具 %s (%s) visual_prompt 描述为空", pr.Name, pid),
			})
		}
	}
	if len(proj.Props) > 8 {
		addWarn(ValidationIssue{
			Code:    "ASSET_SCALE_PROPS_HIGH",
			Message: fmt.Sprintf("单集关键道具数量较多（%d 个），建议聚焦核心叙事道具", len(proj.Props)),
		})
	}

	// 3 & 4 & 5. 分镜检查（按 Index 排序确保确定性）
	shots := make([]ShotSpec, len(proj.Shots))
	copy(shots, proj.Shots)
	sort.Slice(shots, func(i, j int) bool { return shots[i].Index < shots[j].Index })

	highlightSet := make(map[string]bool, len(proj.Analysis.HighlightBeatIDs))
	for _, bid := range proj.Analysis.HighlightBeatIDs {
		if strings.TrimSpace(bid) != "" {
			highlightSet[bid] = true
		}
	}

	totalDur := 0.0
	maxDialogueChars := 0
	openingHookPresent := proj.Outline != nil && strings.TrimSpace(proj.Outline.HookSummary) != ""

	for i, sh := range shots {
		dur := sh.DurationSec
		if sh.ActualAudioDuration > 0 {
			dur = sh.ActualAudioDuration
		}
		if dur > 0 {
			totalDur += dur
		}
		if i < 3 && totalDur <= 15.0 && !openingHookPresent {
			if shotContainsOpeningHook(proj, sh, highlightSet) {
				openingHookPresent = true
			}
		}

		// 5. 引用完整性检查
		if strings.TrimSpace(sh.SceneID) != "" {
			if _, ok := sceneMap[sh.SceneID]; !ok {
				addErr(ValidationIssue{
					Code:    "MISSING_SCENE_REF",
					ShotID:  sh.ID,
					NodeKey: KeyframeNodeKey(sh.ID),
					Message: fmt.Sprintf("第 %d 镜 (%s) 引用了不存在的场景 ID：%s", sh.Index, sh.ID, sh.SceneID),
				})
			}
		}
		if err := ValidateDialogueLines(proj, sh); err != nil {
			addErr(ValidationIssue{Code: "INVALID_DIALOGUE_LINES", ShotID: sh.ID, NodeKey: TTSNodeKey(sh.ID), Message: err.Error()})
		}
		if len(sh.DialogueLines) == 0 && strings.TrimSpace(sh.SpeakerID) != "" {
			if _, ok := charMap[sh.SpeakerID]; !ok {
				addErr(ValidationIssue{
					Code:    "MISSING_SPEAKER_REF",
					ShotID:  sh.ID,
					NodeKey: KeyframeNodeKey(sh.ID),
					Message: fmt.Sprintf("第 %d 镜 (%s) 引用了不存在的说话人 ID：%s", sh.Index, sh.ID, sh.SpeakerID),
				})
			}
		}
		for _, cid := range sh.CharacterIDs {
			if _, ok := charMap[cid]; !ok {
				addErr(ValidationIssue{
					Code:    "MISSING_CHARACTER_REF",
					ShotID:  sh.ID,
					NodeKey: KeyframeNodeKey(sh.ID),
					Message: fmt.Sprintf("第 %d 镜 (%s) 引用了不存在的角色 ID：%s", sh.Index, sh.ID, cid),
				})
			}
		}
		for _, pid := range sh.PropIDs {
			if _, ok := propMap[pid]; !ok {
				addErr(ValidationIssue{
					Code:    "MISSING_PROP_REF",
					ShotID:  sh.ID,
					NodeKey: KeyframeNodeKey(sh.ID),
					Message: fmt.Sprintf("第 %d 镜 (%s) 引用了不存在的道具 ID：%s", sh.Index, sh.ID, pid),
				})
			}
		}

		// 4. 台词密度与哑角硬红线
		dialogueTrim := strings.TrimSpace(sh.dialogueText())
		if dialogueTrim != "" {
			totalRunes := countDialogueRunes(dialogueTrim)
			maxSent := maxSentenceDialogueRunes(dialogueTrim)
			if totalRunes > maxDialogueChars {
				maxDialogueChars = totalRunes
			}
			if maxSent > 35 {
				addWarn(ValidationIssue{
					Code:    "DIALOGUE_TOO_LONG",
					ShotID:  sh.ID,
					NodeKey: TTSNodeKey(sh.ID),
					Message: fmt.Sprintf("第 %d 镜 (%s) 单句对白 %d 字，超过 35 字上限", sh.Index, sh.ID, maxSent),
					Hint:    "建议拆分分镜或精简台词以匹配短视频节奏",
				})
			}
			if sh.DurationSec > 0 {
				estSec := float64(utf8.RuneCountInString(dialogueTrim)) / 4.2
				if estSec > sh.DurationSec+0.5 {
					addWarn(ValidationIssue{
						Code:    "DIALOGUE_EXCEEDS_SHOT_DURATION",
						ShotID:  sh.ID,
						NodeKey: TTSNodeKey(sh.ID),
						Message: fmt.Sprintf("第 %d 镜 (%s) 对白按 4.2 字/秒需约 %.1fs，超过分镜预设时长 %.1fs", sh.Index, sh.ID, estSec, sh.DurationSec),
						Hint:    "建议拉长该镜时长或精简台词",
					})
				}
			}
		}

		// 检查 silent_only 哑角红线
		if sp, ok := charMap[sh.SpeakerID]; len(sh.DialogueLines) == 0 && ok && sp.SilentOnly {
			if dialogueTrim != "" && !isInnerMonologueOrOS(dialogueTrim) {
				addErr(ValidationIssue{
					Code:    "SILENT_CHARACTER_SPEAKING",
					ShotID:  sh.ID,
					NodeKey: TTSNodeKey(sh.ID),
					Message: fmt.Sprintf("哑角硬红线拦截：角色 %s (%s) 已标记 silent_only=true，禁止在第 %d 镜 (%s) 作为开口说话人输出非心声台词 %q", sp.Name, sp.ID, sh.Index, sh.ID, dialogueTrim),
					Hint:    "请改为旁白/其他角色开口，或将台词显式标记为（OS）/心声并交由旁白音色配音",
				})
			}
		}
		// 检查 silent_only 角色参与的分镜中是否误含开口说话/口型词
		silentInvolved := false
		var silentChar CharacterSpec
		if sp, ok := charMap[sh.SpeakerID]; len(sh.DialogueLines) == 0 && ok && sp.SilentOnly {
			silentInvolved = true
			silentChar = sp
		} else {
			for _, cid := range sh.CharacterIDs {
				if ch, ok := charMap[cid]; ok && ch.SilentOnly {
					silentInvolved = true
					silentChar = ch
					break
				}
			}
		}
		if silentInvolved {
			combinedCueText := sh.Action + " " + sh.PolishedVideoPrompt + " " + sh.BlockingNote + " " + sh.ContinuityNotes
			if containsSpeakingMouthCue(combinedCueText) {
				addErr(ValidationIssue{
					Code:    "SILENT_CHARACTER_LIP_CUE",
					ShotID:  sh.ID,
					NodeKey: VideoNodeKey(sh.ID),
					Message: fmt.Sprintf("哑角硬红线拦截：角色 %s (%s) 已标记 silent_only=true，第 %d 镜 (%s) 画面动作/提示词不得包含开口说话口型描述", silentChar.Name, silentChar.ID, sh.Index, sh.ID),
					Hint:    "请替换为眼神、手语、肢体微表情或无声情绪表演",
				})
			}
		}

		// 5. 三视图污染与连戏提示检查
		if containsThreeViewSheetCue(sh.PolishedVideoPrompt) || containsThreeViewSheetCue(sh.Action) {
			addWarn(ValidationIssue{
				Code:    "THREE_VIEW_REF_RISK",
				ShotID:  sh.ID,
				NodeKey: VideoNodeKey(sh.ID),
				Message: fmt.Sprintf("第 %d 镜 (%s) 提示词出现三视图/设定板关键词，图生视频应仅喂入单视角锚点图", sh.Index, sh.ID),
			})
		}
		for _, refID := range sh.ReferenceAssetIDs {
			if containsThreeViewSheetCue(refID) {
				addWarn(ValidationIssue{
					Code:    "THREE_VIEW_REF_RISK",
					ShotID:  sh.ID,
					NodeKey: KeyframeNodeKey(sh.ID),
					Message: fmt.Sprintf("第 %d 镜 (%s) reference_asset_ids 含疑似三视图资源 %q，请先拆分为单视角锚点", sh.Index, sh.ID, refID),
				})
			} else if a, ok := proj.Assets[refID]; ok {
				if containsThreeViewSheetCue(a.URL + " " + a.Prompt) {
					addWarn(ValidationIssue{
						Code:    "THREE_VIEW_REF_RISK",
						ShotID:  sh.ID,
						NodeKey: KeyframeNodeKey(sh.ID),
						Message: fmt.Sprintf("第 %d 镜 (%s) 引用资产 %s 疑似为拼合三视图，图生视频前请先拆单视角", sh.Index, sh.ID, refID),
					})
				}
			}
		}
		if sh.Continuous && strings.TrimSpace(sh.ContinuityNotes) == "" {
			addWarn(ValidationIssue{
				Code:    "MISSING_CONTINUITY_NOTES",
				ShotID:  sh.ID,
				NodeKey: KeyframeNodeKey(sh.ID),
				Message: fmt.Sprintf("第 %d 镜 (%s) 标记了 continuous=true 但缺少 continuity_notes 衔接说明", sh.Index, sh.ID),
			})
		}
	}

	targetDur := proj.Script.TargetDurationSec
	if targetDur <= 0 && proj.Outline != nil {
		targetDur = proj.Outline.TargetDurationSec
	}
	if len(shots) > 0 {
		if targetDur > 0 {
			minDur := float64(targetDur) * 0.85
			maxDur := float64(targetDur) * 1.15
			if totalDur < minDur || totalDur > maxDur {
				addWarn(ValidationIssue{
					Code:    "DURATION_OUT_OF_TARGET",
					Message: fmt.Sprintf("总分镜时长 %.1fs 超出目标时长 %ds ±15%% 区间 [%.1fs, %.1fs]", totalDur, targetDur, minDur, maxDur),
				})
			}
		} else if totalDur < 90 || totalDur > 150 {
			addWarn(ValidationIssue{
				Code:    "DURATION_OUT_OF_DEFAULT_RANGE",
				Message: fmt.Sprintf("总分镜时长 %.1fs 未落在标准短剧单集推荐区间 90–150s 内", totalDur),
			})
		}
		if !openingHookPresent {
			addWarn(ValidationIssue{
				Code:    "OPENING_HOOK_MISSING",
				Message: "前 1–3 镜未检测到明确的冷开场强钩子标注或视觉冲突词",
				Hint:    "建议在 outline.hook_summary 或前 3 镜 hook_note/action 中强化悬念冲突钩子",
			})
		}
	}

	report.Metrics = ValidationMetrics{
		TotalDurationSec:   totalDur,
		TargetDurationSec:  targetDur,
		CharacterCount:     len(proj.Characters),
		SceneCount:         len(proj.Scenes),
		PropCount:          len(proj.Props),
		ShotCount:          len(proj.Shots),
		SilentCharCount:    silentCharCount,
		MaxDialogueChars:   maxDialogueChars,
		OpeningHookPresent: openingHookPresent,
	}
	report.Passed = len(report.Errors) == 0
	return report
}
