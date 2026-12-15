package provider

import (
	"context"
	"errors"
)

const StudioVoiceIDPrefix = "studio_voice_"

type VoiceBinding struct {
	Model, Workspace, Endpoint, CredentialRef string
}

type StudioVoiceCapability struct {
	Provider     string   `json:"provider"`
	Label        string   `json:"label"`
	CloneModels  []string `json:"clone_models"`
	DesignModels []string `json:"design_models"`
	Available    bool     `json:"available"`
}

type StudioVoiceCreate struct {
	Kind, Name, Prompt, PreviewText, Audio, Correlation string
}

type StudioVoiceResult struct {
	ID, RequestID string
	Preview       []byte
	PreviewMIME   string
}

type StudioVoiceAudio struct {
	Data            []byte
	MIME, RequestID string
}

type StudioVoiceProvider interface {
	StudioVoiceCapability() StudioVoiceCapability
	BindStudioVoice(kind, model string) (VoiceBinding, error)
	CreateStudioVoice(context.Context, VoiceBinding, StudioVoiceCreate) (StudioVoiceResult, error)
	QueryStudioVoice(context.Context, VoiceBinding, string) (string, error)
	SynthesizeStudioVoice(context.Context, VoiceBinding, string, string, float64) (StudioVoiceAudio, error)
}

type StudioVoiceReconciler interface {
	FindStudioVoice(context.Context, VoiceBinding, StudioVoiceCreate) (string, error)
}

type StudioVoiceError struct {
	Code, Message, RequestID string
	Status                   int
}

func (e *StudioVoiceError) Error() string { return e.Message }

func StudioVoiceErrorDetails(err error) *StudioVoiceError {
	var known *StudioVoiceError
	if errors.As(err, &known) {
		return known
	}
	return &StudioVoiceError{Code: "voice_upstream_unavailable", Message: "音色渠道暂时不可用，请稍后检查渠道配置或重试", Status: 502}
}
