package drama

import (
	"strings"

	"ai-web-free/internal/provider"
)

// TTSInput 是配音执行和节点缓存共同使用的有效输入。
type TTSInput struct {
	Text, Engine, VoiceID, AudioRoute string
	Speed                             float64
	Strict                            bool
	Problem                           string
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
