package drama

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"ai-web-free/internal/provider"
)

// TTSInput 是配音执行和节点缓存共同使用的有效输入。
type TTSInput struct {
	Text, Engine, VoiceID, AudioRoute string
	Speed                             float64
	Strict                            bool
	Problem                           string
}

type DialogueTTSInput struct {
	SpeakerID string
	Input     TTSInput
}

func (shot ShotSpec) hasTTSContent() bool {
	return len(shot.DialogueLines) > 0 || strings.TrimSpace(shot.Dialogue) != "" || strings.TrimSpace(shot.Action) != ""
}

func normalizedTTSProviders(raw []string) []string {
	var result []string
	for _, id := range raw {
		if id = NormalizeTTSEngine(id); id != "" {
			result = append(result, id)
		}
	}
	slices.Sort(result)
	return slices.Compact(result)
}

func ResolveDialogueTTSInputs(proj *DramaProject, shot ShotSpec) []DialogueTTSInput {
	inputs := make([]DialogueTTSInput, 0, len(shot.DialogueLines))
	for _, line := range shot.DialogueLines {
		lineShot := ShotSpec{Dialogue: line.Text, AudioRoute: "separate"}
		speakerID := strings.TrimSpace(line.SpeakerID)
		input := ResolveTTSInput(proj, lineShot, findChar(proj, speakerID))
		inputs = append(inputs, DialogueTTSInput{SpeakerID: speakerID, Input: input})
	}
	return inputs
}

// ValidateDialogueLines 在补丁写入及合成前检查对白，避免部分句子产生无效调用。
func ValidateDialogueLines(proj *DramaProject, shot ShotSpec) error {
	if len(shot.DialogueLines) == 0 {
		return nil
	}
	if len(shot.DialogueLines) > 12 {
		return fmt.Errorf("分镜 %s 最多允许 12 段对白", shot.ID)
	}
	if strings.EqualFold(strings.TrimSpace(shot.AudioRoute), "same_pass") {
		return fmt.Errorf("分镜 %s 的结构化对白需要独立配音，请设置 audio_route 为 separate", shot.ID)
	}
	for i, line := range shot.DialogueLines {
		speakerID, text := strings.TrimSpace(line.SpeakerID), strings.TrimSpace(line.Text)
		speaker := findChar(proj, speakerID)
		if speakerID == "" || speaker == nil {
			return fmt.Errorf("分镜 %s 第 %d 段对白的角色不存在", shot.ID, i+1)
		}
		if text == "" || utf8.RuneCountInString(text) > 300 {
			return fmt.Errorf("分镜 %s 第 %d 段对白须包含 1 至 300 个字符", shot.ID, i+1)
		}
		if (shot.SilentOnly || speaker.SilentOnly) && !isInnerMonologueOrOS(text) && !IsNarratorCharacter(speaker) {
			return fmt.Errorf("分镜 %s 第 %d 段对白违反 silent_only 设置", shot.ID, i+1)
		}
	}
	return nil
}

func (shot ShotSpec) dialogueText() string {
	if len(shot.DialogueLines) == 0 {
		return shot.Dialogue
	}
	lines := make([]string, 0, len(shot.DialogueLines))
	for _, line := range shot.DialogueLines {
		lines = append(lines, strings.TrimSpace(line.Text))
	}
	return strings.Join(lines, "\n")
}

func NormalizeTTSEngine(raw string) string {
	switch id := strings.ToLower(strings.TrimSpace(raw)); id {
	case "edge", "edge-tts":
		return "edge_tts"
	case "local", "kokoro":
		return "local_tts"
	case "aliyun", "bailian":
		return "dashscope"
	case "sf":
		return "siliconflow"
	case "openai":
		return "chatgpt"
	default:
		return id
	}
}

func IsPresetTTSEngine(id string) bool {
	switch id {
	case "edge_tts", "local_tts", "dashscope", "siliconflow":
		return true
	default:
		return false
	}
}

func IsTTSProviderAllowed(allowed []string, engine string) bool {
	for _, id := range allowed {
		if NormalizeTTSEngine(id) == engine {
			return true
		}
	}
	return len(allowed) == 0
}

func ResolveTTSInput(proj *DramaProject, shot ShotSpec, speaker *CharacterSpec) TTSInput {
	in := TTSInput{Text: strings.TrimSpace(shot.Dialogue), AudioRoute: effectiveShotAudioRoute(proj, shot), Speed: 1}
	if in.Text == "" {
		in.Text = strings.TrimSpace(shot.Action)
	}
	var voice VoiceSpec
	if speaker != nil {
		voice = speaker.Voice
	}
	in.Engine, in.VoiceID = NormalizeTTSEngine(voice.Engine), strings.TrimSpace(voice.ID)
	if voice.Speed > 0 {
		in.Speed = voice.Speed
	}
	allowed := proj.Script.AllowedTTSProviders
	if voice.Strict || strings.HasPrefix(in.VoiceID, provider.StudioVoiceIDPrefix) {
		in.Strict = true
		if !strings.HasPrefix(in.VoiceID, provider.StudioVoiceIDPrefix) {
			switch {
			case in.VoiceID == "" || !IsPresetTTSEngine(in.Engine):
				in.Problem = "voice_invalid"
			case !IsTTSProviderAllowed(allowed, in.Engine):
				in.Problem = "voice_channel_forbidden"
			}
		}
		return in
	}
	defaultEngine := legacyTTSEngine(proj.Script.DefaultTTSEngine)
	defaultVoice := strings.TrimSpace(proj.Script.DefaultTTSVoiceID)
	in.Engine = legacyTTSEngine(in.Engine)
	if in.Engine == "" {
		in.Engine, in.VoiceID = defaultEngine, defaultVoice
	}
	if in.VoiceID == "" && (in.Engine == "" || in.Engine == defaultEngine) {
		in.VoiceID = defaultVoice
	}
	if strings.HasPrefix(in.VoiceID, provider.StudioVoiceIDPrefix) {
		in.Strict = true
		return in
	}
	if in.Engine == "" {
		in.Engine = "edge_tts"
	}
	if !IsTTSProviderAllowed(allowed, in.Engine) {
		if defaultEngine != "" && IsTTSProviderAllowed(allowed, defaultEngine) {
			in.Engine, in.VoiceID = defaultEngine, defaultVoice
		} else {
			in.Engine, in.VoiceID = "", ""
			for _, candidate := range allowed {
				if id := NormalizeTTSEngine(candidate); IsPresetTTSEngine(id) {
					in.Engine = id
					break
				}
			}
			if in.Engine == "" {
				in.Problem = "voice_channel_forbidden"
			}
		}
	}
	if in.VoiceID == "" {
		in.VoiceID = "zh-CN-YunxiNeural"
	}
	return in
}

func legacyTTSEngine(raw string) string {
	id := NormalizeTTSEngine(raw)
	if IsPresetTTSEngine(id) || id == "chatgpt" {
		return id
	}
	return ""
}
