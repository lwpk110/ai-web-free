package handler

import (
	"context"
	"net/http"
	"strings"

	"ai-web-free/internal/drama"
	"ai-web-free/internal/provider"
)

type dramaTTSError struct {
	detail *provider.StudioVoiceError
}

func (e dramaTTSError) Error() string { return e.detail.Code + "：" + e.detail.Message }

func (e dramaTTSError) Permanent() bool {
	switch e.detail.Code {
	case "voice_channel_unavailable", "voice_binding_unavailable", "voice_storage_unavailable":
		return true
	}
	return e.detail.Status < 500 && e.detail.Status != http.StatusTooManyRequests && e.detail.Status != http.StatusRequestTimeout
}

func dramaVoiceFailure(status int, code, message string) error {
	return dramaTTSError{studioVoiceErr(status, code, message)}
}

func (h *AudioHandler) synthesizeDramaTTS(ctx context.Context, in drama.TTSInput, allowed []string) (provider.StudioVoiceAudio, string, string, error) {
	var empty provider.StudioVoiceAudio
	if in.Text == "" {
		return empty, "", "", dramaVoiceFailure(400, "voice_input_invalid", "分镜对白和动作均为空")
	}
	switch in.Problem {
	case "voice_channel_forbidden":
		return empty, "", "", dramaVoiceFailure(403, in.Problem, "工程未允许选择的配音渠道")
	case "voice_invalid":
		return empty, "", "", dramaVoiceFailure(400, in.Problem, "请指定有效的直连配音渠道及音色")
	}

	if strings.HasPrefix(in.VoiceID, provider.StudioVoiceIDPrefix) {
		service := h.studioVoices()
		record, err := service.get(ctx, studioAdminScope, in.VoiceID)
		if err != nil {
			return empty, "", "", dramaTTSError{provider.StudioVoiceErrorDetails(err)}
		}
		channel := drama.NormalizeTTSEngine(record.Provider)
		if in.Engine != "" && channel != in.Engine {
			return empty, "", "", dramaVoiceFailure(400, "voice_channel_mismatch", "配置的配音渠道与定制音色绑定不一致")
		}
		if !drama.IsTTSProviderAllowed(allowed, channel) {
			return empty, "", "", dramaVoiceFailure(403, "voice_channel_forbidden", "工程未允许该定制音色渠道")
		}
		_, audio, err := service.synthesize(ctx, studioAdminScope, in.VoiceID, in.Text, in.Speed)
		if err != nil {
			return empty, "", "", dramaTTSError{provider.StudioVoiceErrorDetails(err)}
		}
		return audio, channel, in.VoiceID, nil
	}

	var data []byte
	var usedProvider, usedVoice string
	if in.Strict {
		if !h.hasDramaPreset(in.Engine, in.VoiceID) {
			return empty, "", "", dramaVoiceFailure(404, "voice_not_found", "指定渠道中找不到该预设音色")
		}
		var status int
		var err error
		data, usedProvider, usedVoice, status, err = h.synthesizeDirectEngineWithVoicePolicy(ctx, in.Engine, in.Text, in.VoiceID, "tts-1", in.Speed, true)
		if err != nil {
			if status == http.StatusUnprocessableEntity {
				return empty, "", "", dramaVoiceFailure(status, "voice_channel_mismatch", "指定的音色会被渠道映射为其他音色")
			}
			if status == http.StatusServiceUnavailable {
				return empty, "", "", dramaVoiceFailure(status, "voice_channel_unavailable", "锁定音色的渠道当前不可用")
			}
			return empty, "", "", dramaVoiceFailure(status, "voice_synthesis_failed", "锁定音色合成失败，请检查渠道或重试该分镜")
		}
		if usedProvider != in.Engine || !strings.EqualFold(usedVoice, in.VoiceID) {
			return empty, "", "", dramaVoiceFailure(400, "voice_channel_mismatch", "渠道实际使用的音色与锁定音色不一致")
		}
	} else {
		var err error
		data, usedProvider, usedVoice, err = h.SynthesizeSpeechDataWithPreferredProvider(ctx, in.Text, in.VoiceID, "tts-1", in.Engine, in.Speed)
		if err != nil {
			return empty, "", "", dramaVoiceFailure(502, "voice_synthesis_failed", "配音合成失败，请检查渠道或重试该分镜")
		}
	}
	if len(data) == 0 {
		return empty, "", "", dramaVoiceFailure(502, "voice_audio_missing", "渠道未返回有效音频")
	}
	mime := http.DetectContentType(data)
	switch mime {
	case "audio/wave":
		mime = "audio/wav"
	case "application/ogg":
		mime = "audio/ogg"
	}
	// 部分无 ID3 标签的 MP3 无法通过标准库探测。
	if !strings.HasPrefix(mime, "audio/") {
		mime = "audio/mpeg"
	}
	return provider.StudioVoiceAudio{Data: data, MIME: mime}, usedProvider, usedVoice, nil
}

func (h *AudioHandler) hasDramaPreset(engine, voiceID string) bool {
	var voices []provider.VoiceDescriptor
	switch engine {
	case "edge_tts":
		if edge := h.getEdgeTTSProvider(); edge != nil {
			voices = edge.VoiceDescriptors()
		} else {
			voices = provider.GetEdgeTTSVoiceDescriptors()
		}
	case "local_tts":
		if local := h.getLocalTTSProvider(); local != nil {
			voices = local.VoiceDescriptors()
		}
	case "dashscope":
		voices = provider.GetDashScopeVoices(true, "")
	case "siliconflow":
		voices = provider.GetSiliconFlowVoices(true, "")
	}
	for _, voice := range voices {
		if strings.EqualFold(voice.ID, voiceID) {
			return true
		}
	}
	return false
}

func audioRecordFormat(mime string) string {
	switch mime {
	case "audio/wave", "audio/wav", "audio/x-wav":
		return "wav"
	case "audio/ogg", "application/ogg":
		return "ogg"
	case "audio/flac", "audio/x-flac":
		return "flac"
	default:
		return "mp3"
	}
}
