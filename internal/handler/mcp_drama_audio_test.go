package handler

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ai-web-free/internal/db"
	"ai-web-free/internal/drama"
	"ai-web-free/internal/mcp"
	"ai-web-free/internal/provider"
)

type dramaVoiceFixture struct {
	cloneOnlyVoicePlugin
	mu      sync.Mutex
	calls   []string
	broken  bool
	entered chan struct{}
	release chan struct{}
}

func (p *dramaVoiceFixture) SynthesizeStudioVoice(ctx context.Context, b provider.VoiceBinding, id, input string, _ float64) (provider.StudioVoiceAudio, error) {
	p.mu.Lock()
	p.calls = append(p.calls, id+"/"+input)
	fail := p.broken && input == "第三镜"
	entered, release := p.entered, p.release
	if input == "第一镜" {
		p.entered = nil
	}
	p.mu.Unlock()
	if input == "第一镜" && entered != nil {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return provider.StudioVoiceAudio{}, ctx.Err()
		}
	}
	if b.CredentialRef != "fixture-key" || fail {
		return provider.StudioVoiceAudio{}, studioVoiceErr(503, "voice_binding_unavailable", "测试音色绑定不可用")
	}
	return provider.StudioVoiceAudio{Data: dramaFixtureWAV(), MIME: "audio/wav"}, nil
}

func dramaFixtureWAV() []byte {
	const rate = 8000
	data := make([]byte, 44+rate*2)
	copy(data[0:], "RIFF")
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	copy(data[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(data[16:], 16)
	binary.LittleEndian.PutUint16(data[20:], 1)
	binary.LittleEndian.PutUint16(data[22:], 1)
	binary.LittleEndian.PutUint32(data[24:], rate)
	binary.LittleEndian.PutUint32(data[28:], rate*2)
	binary.LittleEndian.PutUint16(data[32:], 2)
	binary.LittleEndian.PutUint16(data[34:], 16)
	copy(data[36:], "data")
	binary.LittleEndian.PutUint32(data[40:], rate*2)
	return data
}

func TestUnifiedMCPDramaDubbing(t *testing.T) {
	router, handler, _, _, _, dh := setupFullUnifiedMCPTestEnv(t)
	audio := handler.deps.Audio
	database := dh.db
	fixture := &dramaVoiceFixture{broken: true}
	audio.registry.Register(fixture)
	var localCalls atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"voices":["zf_xiaoxiao","zf_xiaoyi"]}`))
			return
		}
		localCalls.Add(1)
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(dramaFixtureWAV())
	}))
	defer local.Close()
	audio.registry.Register(provider.NewLocalTTSProvider(local.URL+"/v1", "", "tts-1"))

	const projectID = "test-short-drama-dubbing"
	const firstVoice = "studio_voice_first"
	const secondVoice = "studio_voice_second"
	for i, rec := range []db.StudioVoiceRecord{
		{ID: firstVoice, Scope: studioAdminScope, Status: "ready", CredentialRef: "fixture-key", UpstreamID: "upstream-fixture-first"},
		{ID: secondVoice, Scope: studioAdminScope, Status: "ready", CredentialRef: "fixture-key", UpstreamID: "upstream-fixture-second"},
		{ID: "studio_voice_pending", Scope: studioAdminScope, Status: "creating"},
		{ID: "studio_voice_private", Scope: "studio:other", Status: "ready"},
		{ID: "studio_voice_unregistered", Scope: studioAdminScope, Status: "ready", Provider: "absent"},
		{ID: "studio_voice_invalid_key", Scope: studioAdminScope, Status: "ready", CredentialRef: "invalid"},
	} {
		rec.Name, rec.Kind, rec.Model = rec.ID, "clone", "clone-test"
		if rec.Provider == "" {
			rec.Provider = "clone-only"
		}
		rec.RequestKey = rec.ID
		if err := database.Create(&rec).Error; err != nil {
			t.Fatalf("音色 %d 创建失败: %v", i, err)
		}
	}
	proj := &drama.DramaProject{
		ID: projectID, SchemaVersion: drama.CurrentSchemaVersion, Revision: 1,
		Script: drama.ScriptSpec{
			Title: "双角色测试", DefaultTTSEngine: "local_tts", DefaultTTSVoiceID: "zf_xiaoxiao",
			AllowedTTSProviders: []string{"local_tts", "clone-only"},
		},
		Characters: []drama.CharacterSpec{{ID: "a"}, {ID: "b"}},
		Shots: []drama.ShotSpec{
			{ID: "s1", Index: 1, SpeakerID: "a", Dialogue: "第一镜"},
			{ID: "s2", Index: 2, SpeakerID: "b", Dialogue: "第二镜。请进！"},
			{ID: "s3", Index: 3, SpeakerID: "a", Dialogue: "第三镜"},
		},
	}
	drama.SyncNodeHashesAndStates(proj, false)
	projectJSON, _ := json.Marshal(proj)
	if err := database.Create(&db.DramaProjectRecord{ID: projectID, ProjectJSON: string(projectJSON), Revision: proj.Revision}).Error; err != nil {
		t.Fatal(err)
	}

	seq := 0
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		seq++
		return callUnifiedMCPTool(t, router, seq, name, args)
	}
	shotIDs := []string{"s1", "s2", "s3"}
	view := func() (float64, []mcpShotAudio) {
		t.Helper()
		out := call("drama_get_project", map[string]any{"project_id": projectID, "tts_shot_ids": shotIDs})
		data, _ := json.Marshal(out["shots"])
		var shots []mcpShotAudio
		if err := json.Unmarshal(data, &shots); err != nil || len(shots) != 3 {
			t.Fatalf("分镜视图无效: %s (%v)", data, err)
		}
		if strings.Contains(string(data), "/storage/") || strings.Contains(string(data), "base64") {
			t.Fatalf("分镜视图泄露媒体内容: %s", data)
		}
		return out["revision"].(float64), shots
	}
	patch := func(path string, value any) {
		t.Helper()
		rev, _ := view()
		call("drama_patch_project", map[string]any{"project_id": projectID, "revision": rev, "ops": []map[string]any{
			{"op": "replace", "path": path, "value": value},
		}})
	}
	waitRun := func(out map[string]any, want string) {
		t.Helper()
		id := out["run"].(map[string]any)["id"].(string)
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			run := call("drama_get_run", map[string]any{"project_id": projectID, "run_id": id})
			switch run["status"] {
			case "running", "queued", "pending":
				time.Sleep(20 * time.Millisecond)
			default:
				if run["status"] != want {
					t.Fatalf("期望运行状态 %s，得到 %+v", want, run)
				}
				return
			}
		}
		t.Fatalf("运行 %s 未结束", id)
	}
	startRun := func(ids ...string) map[string]any {
		t.Helper()
		nodes := make([]string, 0, len(ids))
		for _, id := range ids {
			nodes = append(nodes, drama.TTSNodeKey(id))
		}
		return call("drama_run", map[string]any{"project_id": projectID, "targets": nodes})
	}
	retry := func(id string) {
		t.Helper()
		waitRun(call("drama_retry_node", map[string]any{"project_id": projectID, "node_key": drama.TTSNodeKey(id)}), "completed")
	}

	catalog := call("studio_audio", map[string]any{"action": "list_voices", "purpose": "drama"})
	catalogJSON, _ := json.Marshal(catalog)
	for _, value := range []string{firstVoice, secondVoice, "zf_xiaoxiao"} {
		if !strings.Contains(string(catalogJSON), value) {
			t.Fatalf("目录缺少音色 %s: %s", value, catalogJSON)
		}
	}
	for _, value := range []string{"studio_voice_private", "studio_voice_pending", "studio_voice_unregistered", "fixture-key", "upstream-fixture"} {
		if strings.Contains(string(catalogJSON), value) {
			t.Fatalf("目录包含不应出现的记录: %s", value)
		}
	}
	legacy := call("studio_audio", map[string]any{"action": "list_voices"})
	if _, ok := legacy["available_total"]; !ok {
		t.Fatalf("原有目录响应改变: %+v", legacy)
	}
	if _, err := handler.Registry().CallTool(context.Background(), mcp.CallContext{Scope: mcp.ScopeAll, Mode: mcp.ModeFull}, "drama_get_project", json.RawMessage(`{"project_id":"test-short-drama-dubbing","tts_shot_ids":["absent"]}`)); err == nil {
		t.Fatal("未知分镜被接受")
	}

	patch("/characters/0/voice", map[string]any{"id": firstVoice, "engine": "clone-only", "strict": true})
	waitRun(startRun(shotIDs...), "partial")
	_, before := view()
	if before[0].ActiveAssetID == "" || before[1].ActiveAssetID == "" || before[2].ActiveAssetID != "" ||
		before[2].ErrorCode != "voice_binding_unavailable" || localCalls.Load() != 1 {
		t.Fatalf("严格音色失败或首次资产登记错误: %+v，免费调用 %d", before, localCalls.Load())
	}
	subtitles := call("drama_get_project", map[string]any{"project_id": projectID, "subtitles_only": true})
	srt := subtitles["srt"].(string)
	if subtitles["timing"] != "estimated" || len(subtitles["subtitles"].([]any)) != 4 ||
		!strings.Contains(srt, "第二镜。") || !strings.Contains(srt, "请进！") {
		t.Fatalf("逐句字幕查询错误: %+v", subtitles)
	}
	if _, ok := subtitles["assets"]; ok {
		t.Fatal("简版字幕查询不应返回媒体资产")
	}

	fixture.mu.Lock()
	fixture.broken = false
	initialCalls := append([]string(nil), fixture.calls...)
	fixture.mu.Unlock()
	if len(initialCalls) != 2 {
		t.Fatalf("永久错误不应重试: %v", initialCalls)
	}
	retry("s3")
	_, after := view()
	if after[0].ActiveAssetID != before[0].ActiveAssetID || after[1].ActiveAssetID != before[1].ActiveAssetID || after[2].ActiveAssetID == "" {
		t.Fatalf("补跑影响范围错误: %+v", after)
	}
	fixture.mu.Lock()
	if len(fixture.calls) != 3 || fixture.calls[2] != "upstream-fixture-first/第三镜" {
		t.Errorf("补跑调用范围错误: %v", fixture.calls)
	}
	fixture.mu.Unlock()

	retry("s3")
	_, candidates := view()
	if candidates[2].ActiveAssetID != after[2].ActiveAssetID || len(candidates[2].CandidateAssetIDs) != 1 {
		t.Fatalf("候选不应覆盖生效素材: %+v", candidates[2])
	}
	newID := candidates[2].CandidateAssetIDs[0]
	call("drama_select_asset", map[string]any{"project_id": projectID, "node_key": drama.TTSNodeKey("s3"), "asset_id": newID})
	_, selected := view()
	if selected[2].ActiveAssetID != newID || selected[2].DurationSec != 1 {
		t.Fatalf("候选选用错误: %+v", selected[2])
	}

	patch("/script/default_tts_voice_id", "zf_xiaoyi")
	_, changedDefault := view()
	if changedDefault[0].Status != drama.StatusReady || changedDefault[1].Status != drama.StatusStale || changedDefault[2].Status != drama.StatusReady {
		t.Fatalf("项目默认音色失效范围错误: %+v", changedDefault)
	}
	waitRun(startRun(shotIDs...), "completed")
	_, afterDefault := view()
	if localCalls.Load() != 2 || afterDefault[0].ActiveAssetID != selected[0].ActiveAssetID ||
		afterDefault[1].ActiveAssetID == selected[1].ActiveAssetID || afterDefault[2].ActiveAssetID != selected[2].ActiveAssetID {
		t.Fatalf("项目默认音色重算范围错误: %+v", afterDefault)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	fixture.mu.Lock()
	fixture.entered, fixture.release = entered, release
	fixture.mu.Unlock()
	patch("/shots/0/dialogue", "   第一镜")
	running := call("drama_run", map[string]any{"project_id": projectID, "targets": []string{"tts.line:s1"}, "force": []string{"tts.line:s1"}})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("模拟渠道未收到请求")
	}
	patch("/characters/0/voice", map[string]any{"id": secondVoice, "strict": true})
	_, concurrent := view()
	if concurrent[2].Status != drama.StatusStale || concurrent[1].Status != drama.StatusReady {
		t.Fatalf("角色换音色失效范围错误: %+v", concurrent)
	}
	close(release)
	waitRun(running, "completed")
	_, final := view()
	if final[0].ActiveAssetID == afterDefault[0].ActiveAssetID || final[1].ActiveAssetID != afterDefault[1].ActiveAssetID ||
		final[2].ActiveAssetID != afterDefault[2].ActiveAssetID || final[0].Status != drama.StatusReady {
		t.Fatalf("并发改音色结果无效: %+v", final)
	}
	fixture.mu.Lock()
	tail := append([]string(nil), fixture.calls[len(fixture.calls)-2:]...)
	fixture.mu.Unlock()
	if !reflect.DeepEqual(tail, []string{"upstream-fixture-first/第一镜", "upstream-fixture-second/第一镜"}) {
		t.Fatalf("并发期间未按新绑定重算: %v", tail)
	}
	var history []db.AudioGenerationRecord
	if err := database.Where("project_id = ? AND voice_id = ?", projectID, secondVoice).Find(&history).Error; err != nil ||
		len(history) != 1 || history[0].ShotIndex != 1 || history[0].Format != "wav" || !strings.HasSuffix(history[0].AudioURL, ".wav") {
		t.Fatalf("配音历史未保留格式或归属: %+v (%v)", history, err)
	}

	// 白名单拒绝和未知预设在上游请求前失败。
	fixture.mu.Lock()
	beforeForbidden := len(fixture.calls)
	fixture.mu.Unlock()
	patch("/script/allowed_tts_providers", []string{"local_tts"})
	waitRun(startRun("s1"), "failed")
	_, forbidden := view()
	if forbidden[0].ErrorCode != "voice_channel_forbidden" || forbidden[0].ActiveAssetID != final[0].ActiveAssetID {
		t.Fatalf("白名单拒绝未保留原配音: %+v", forbidden[0])
	}
	fixture.mu.Lock()
	if len(fixture.calls) != beforeForbidden {
		t.Errorf("白名单拒绝仍调用了付费渠道: %v", fixture.calls)
	}
	fixture.mu.Unlock()

	patch("/characters/0/voice", map[string]any{"id": "不存在的预设", "engine": "local_tts", "strict": true})
	waitRun(startRun("s1"), "failed")
	_, unknownPreset := view()
	if unknownPreset[0].ErrorCode != "voice_not_found" || localCalls.Load() != 2 {
		t.Fatalf("未知预设触发了合成: %+v", unknownPreset[0])
	}

	// 同镜两名角色使用不同绑定，字幕切换点取自每段生效音频。
	patch("/script/allowed_tts_providers", []string{"local_tts", "clone-only"})
	patch("/characters/0/voice", map[string]any{"id": secondVoice, "strict": true})
	patch("/characters/1/voice", map[string]any{"id": firstVoice, "strict": true})
	lines := []drama.DialogueLine{{SpeakerID: "a", Text: "回答我。"}, {SpeakerID: "b", Text: "第二句！好。"}}
	revision, prior := view()
	setLines := func(op string, revision float64, lines []drama.DialogueLine) {
		t.Helper()
		call("drama_patch_project", map[string]any{"project_id": projectID, "revision": revision, "ops": []map[string]any{
			{"op": op, "path": "/shots/1/dialogue_lines", "value": lines},
		}})
	}
	setLines("add", revision, lines)
	waitRun(startRun("s2"), "completed")
	_, multi := view()
	if multi[1].Status != drama.StatusReady || multi[1].DurationSec != 2 || multi[1].ActiveAssetID == prior[1].ActiveAssetID ||
		multi[0].ActiveAssetID != prior[0].ActiveAssetID || multi[2].ActiveAssetID != prior[2].ActiveAssetID {
		t.Fatalf("多人配音的时长或重算范围错误: %+v", multi)
	}
	fixture.mu.Lock()
	tail = append([]string(nil), fixture.calls[len(fixture.calls)-2:]...)
	fixture.mu.Unlock()
	if !reflect.DeepEqual(tail, []string{"upstream-fixture-second/回答我。", "upstream-fixture-first/第二句！好。"}) {
		t.Fatalf("没有按顺序调用对应的角色音色: %v", tail)
	}
	getSecondShotCues := func() []drama.SubtitleCue {
		t.Helper()
		out := call("drama_get_project", map[string]any{"project_id": projectID, "subtitles_only": true})
		raw, _ := json.Marshal(out["subtitles"])
		var all []drama.SubtitleCue
		if err := json.Unmarshal(raw, &all); err != nil {
			t.Fatal(err)
		}
		var cues []drama.SubtitleCue
		for _, cue := range all {
			if cue.ShotID == "s2" {
				cues = append(cues, cue)
			}
		}
		return cues
	}
	cues := getSecondShotCues()
	if len(cues) != 3 || cues[0].SpeakerID != "a" || cues[1].SpeakerID != "b" || cues[2].SpeakerID != "b" ||
		cues[0].EndMS != cues[0].StartMS+1000 || cues[1].StartMS != cues[0].EndMS || cues[2].EndMS != cues[0].StartMS+2000 {
		t.Fatalf("同镜字幕顺序、归属或区间错误: %+v", cues)
	}

	revision, _ = view()
	lines[1].Text = "第三镜"
	setLines("replace", revision, lines)
	fixture.mu.Lock()
	fixture.broken = true
	fixture.mu.Unlock()
	waitRun(startRun("s2"), "failed")
	_, multiFailed := view()
	if multiFailed[1].ActiveAssetID != multi[1].ActiveAssetID || multiFailed[1].ErrorCode != "voice_binding_unavailable" ||
		!reflect.DeepEqual(cues, getSecondShotCues()) {
		t.Fatalf("后半段失败不应替换配音或字幕: %+v", multiFailed[1])
	}
	fixture.mu.Lock()
	fixture.broken = false
	fixture.mu.Unlock()
	retry("s2")
	_, multiCandidates := view()
	if len(multiCandidates[1].CandidateAssetIDs) != 1 || multiCandidates[1].ActiveAssetID != multi[1].ActiveAssetID {
		t.Fatalf("单镜重跑应只生成候选: %+v", multiCandidates[1])
	}
	call("drama_select_asset", map[string]any{"project_id": projectID, "node_key": drama.TTSNodeKey("s2"), "asset_id": multiCandidates[1].CandidateAssetIDs[0]})
	if newCues := getSecondShotCues(); len(newCues) != 2 || newCues[1].Text != "第三镜" || newCues[1].SpeakerID != "b" {
		t.Fatalf("切换候选后字幕未同步: %+v", newCues)
	}

}
