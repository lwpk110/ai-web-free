package drama

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

func shotMediaAssetID(p *DramaProject, nodeKey, shotAssetID string) string {
	if p.Assets[shotAssetID].URL != "" {
		return shotAssetID
	}
	if st := p.Nodes[nodeKey]; st != nil && p.Assets[st.Output].URL != "" {
		return st.Output
	}
	return ""
}

func shotCandidateAssetID(runID string, index int) string {
	return fmt.Sprintf("asset_%s_candidate_%d", strings.TrimPrefix(runID, "run_"), index)
}

func (e *Engine) executeShotCandidateRun(ctx context.Context, state *activeRunState) {
	key := state.candidateNode
	e.appendRunLog(state, "info", key, "正在生成分镜候选，当前生效版本继续使用")
	err := e.runSingleNode(context.WithValue(ctx, shotCandidateContextKey{}, true), state, key, true)
	status, message := "completed", "候选已保存，可在工程资产中试听或预览后手动选用"
	summary := RunSummary{Total: 1, Ready: 1}
	if err != nil {
		status, message = "failed", "候选生成失败，保留当前生效版本："+err.Error()
		summary = RunSummary{Total: 1, Failed: 1}
	}
	state.logsMu.Lock()
	state.summary = summary
	state.logsMu.Unlock()
	e.finishRun(state, status, message, 0)
}

// saveShotCandidates runs under the project lock. Only history and asset records change.
func saveShotCandidates(p *DramaProject, state *activeRunState, primary AssetSpec, extra []AssetSpec, audioDuration float64) error {
	key := state.candidateNode
	shot, active, history, kind := p.ShotMediaSlot(key)
	if shot == nil {
		return fmt.Errorf("分镜已移除：%s", key)
	}
	node := p.Nodes[key]
	if node != nil && node.Locked {
		return fmt.Errorf("分镜素材已锁定")
	}
	if activeID := shotMediaAssetID(p, key, *active); activeID != "" && !slices.Contains(*history, activeID) {
		*history = append(*history, activeID)
		old := p.Assets[activeID]
		if kind == "audio" && old.AudioDurationSec == nil {
			audioSec, shotSec := shot.ActualAudioDuration, shot.DurationSec
			old.AudioDurationSec, old.ShotDurationSec = &audioSec, &shotSec
		}
		if kind == "video" && old.TaskID == "" && node != nil {
			old.TaskID = node.TaskID
		}
		p.Assets[activeID] = old
	}
	if kind == "audio" && audioDuration > 0 {
		primary.AudioDurationSec, primary.ShotDurationSec = &audioDuration, &audioDuration
	}
	if kind == "video" {
		primary.TaskID = state.candidateTaskID
	}
	for i, asset := range append([]AssetSpec{primary}, extra...) {
		if asset.URL == "" {
			continue
		}
		asset.ID = shotCandidateAssetID(state.runID, i)
		asset.ShotNodeKey = key
		asset.Kind = kind
		if asset.CreatedAt == "" {
			asset.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		}
		p.Assets[asset.ID] = asset
		*history = append(*history, asset.ID)
	}
	p.Revision++
	return nil
}
