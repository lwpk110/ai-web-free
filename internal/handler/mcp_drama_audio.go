package handler

import (
	"context"
	"strings"

	"ai-web-free/internal/db"
	"ai-web-free/internal/drama"
	"ai-web-free/internal/mcp"
)

type mcpDramaVoice struct {
	VoiceID  string `json:"voice_id"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Model    string `json:"model,omitempty"`
}

func (h *AudioHandler) listDramaVoices(ctx context.Context) (any, error) {
	voices := make([]mcpDramaVoice, 0)
	presets, _, _ := h.collectVoiceCatalog(ctx, true)
	seen := make(map[[2]string]bool)
	for _, v := range presets {
		engine := drama.NormalizeTTSEngine(v.Provider)
		key := [2]string{engine, v.ID}
		if seen[key] || !v.Available || !h.hasDramaPreset(engine, v.ID) ||
			(engine == "edge_tts" && h.getEdgeTTSProvider() == nil) {
			continue
		}
		seen[key] = true
		voices = append(voices, mcpDramaVoice{VoiceID: v.ID, Provider: engine, Name: v.Name, Kind: "preset"})
	}

	service := h.studioVoices()
	if service.db == nil {
		return nil, mcp.ErrorWithCode(mcp.CodeToolError, "voice_storage_unavailable：定制音色目录不可用")
	}
	var records []db.StudioVoiceRecord
	if err := service.db.WithContext(ctx).Where("scope = ? AND status = ?", studioAdminScope, "ready").
		Select("id", "provider", "name", "kind", "model").Order("created_at DESC, id").Find(&records).Error; err != nil {
		return nil, mcp.ErrorWithCode(mcp.CodeToolError, "voice_catalog_unavailable：无法读取定制音色目录")
	}
	for _, record := range records {
		if _, err := service.adapter(record.Provider); err != nil {
			continue
		}
		voices = append(voices, mcpDramaVoice{
			VoiceID: record.ID, Provider: record.Provider, Name: record.Name, Kind: record.Kind, Model: record.Model,
		})
	}
	return map[string]any{"voices": voices, "total": len(voices)}, nil
}

type mcpShotAudio struct {
	ShotID            string           `json:"shot_id"`
	NodeKey           string           `json:"node_key"`
	Status            drama.NodeStatus `json:"status"`
	ActiveAssetID     string           `json:"active_asset_id"`
	CandidateAssetIDs []string         `json:"candidate_asset_ids"`
	DurationSec       float64          `json:"duration_sec,omitempty"`
	ErrorCode         string           `json:"error_code,omitempty"`
	Error             string           `json:"error,omitempty"`
}

func dramaShotAudioView(proj *drama.DramaProject, shotIDs []string) (any, error) {
	results := make([]mcpShotAudio, 0, len(shotIDs))
	seen := make(map[string]bool)
	for _, id := range shotIDs {
		id = strings.TrimSpace(id)
		if seen[id] {
			continue
		}
		seen[id] = true
		nodeKey := drama.TTSNodeKey(id)
		shot, active, candidates, _ := proj.ShotMediaSlot(nodeKey)
		if shot == nil {
			return nil, mcp.ErrorWithCode(mcp.CodeInvalidParams, "未知分镜 %q", id)
		}
		result := mcpShotAudio{ShotID: id, NodeKey: nodeKey, Status: drama.StatusPending, CandidateAssetIDs: []string{}}
		validAsset := func(id string) bool {
			a, ok := proj.Assets[id]
			return ok && a.Kind == "audio" && a.URL != "" && (a.ShotNodeKey == "" || a.ShotNodeKey == nodeKey)
		}
		if st := proj.Nodes[nodeKey]; st != nil {
			result.Status = st.Status
			if st.Status == drama.StatusFailed {
				result.ErrorCode, result.Error = mcpDramaVoiceError(st.Error)
			}
			if validAsset(st.Output) {
				result.ActiveAssetID = st.Output
			}
		}
		if validAsset(*active) {
			result.ActiveAssetID = *active
		}
		if result.ActiveAssetID != "" {
			result.DurationSec = shot.ActualAudioDuration
			if a := proj.Assets[result.ActiveAssetID]; a.AudioDurationSec != nil {
				result.DurationSec = *a.AudioDurationSec
			}
		}
		inputHash := drama.ComputeNodeInputHash(proj, nodeKey)
		for _, assetID := range *candidates {
			if assetHash := proj.Assets[assetID].TTSInputHash; assetHash != "" && assetHash != inputHash {
				continue
			}
			if assetID != result.ActiveAssetID && validAsset(assetID) {
				result.CandidateAssetIDs = append(result.CandidateAssetIDs, assetID)
			}
		}
		results = append(results, result)
	}
	return map[string]any{"project_id": proj.ID, "revision": proj.Revision, "shots": results}, nil
}

func mcpDramaVoiceError(message string) (string, string) {
	code, _, _ := strings.Cut(message, "：")
	switch code {
	case "voice_not_found":
		return code, "找不到指定音色"
	case "voice_not_ready":
		return code, "定制音色尚未就绪"
	case "voice_channel_forbidden":
		return code, "工程未允许该配音渠道"
	case "voice_channel_mismatch":
		return code, "请求的渠道或音色与实际绑定不一致"
	case "voice_binding_unavailable":
		return code, "音色绑定凭据不可用"
	case "voice_channel_unavailable", "voice_upstream_unavailable":
		return code, "音色渠道暂时不可用"
	case "voice_asset_save_failed", "voice_history_save_failed", "voice_storage_unavailable":
		return code, "分镜音频保存或读取失败"
	case "voice_audio_format_unsupported":
		return code, "对白音频无法拼接，请检查渠道的音频格式"
	case "voice_audio_missing":
		return code, "渠道未返回有效音频"
	case "voice_invalid", "voice_input_invalid":
		return code, "分镜配音输入或音色设置无效"
	default:
		return "voice_synthesis_failed", "分镜配音失败"
	}
}
