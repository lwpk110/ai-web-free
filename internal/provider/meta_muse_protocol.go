package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// MuseUpstreamMeta 记录 Muse 上游协议层返回的确定性关联元数据，用于持久化与抢救定位
type MuseUpstreamMeta struct {
	VidID             string `json:"vid_id,omitempty"`
	AccountEmail      string `json:"account_email,omitempty"`
	UpstreamSessionID string `json:"upstream_session_id,omitempty"`
	UpstreamMsgID     string `json:"upstream_msg_id,omitempty"`
	UpstreamSeq       int64  `json:"upstream_seq,omitempty"`
	UpstreamAssetPath string `json:"upstream_asset_path,omitempty"`
	UpstreamAssetURL  string `json:"upstream_asset_url,omitempty"`
	ExpectedBytes     int64  `json:"expected_bytes,omitempty"`
	UpstreamMeta      string `json:"upstream_meta,omitempty"`
	MuseBindingID     string `json:"muse_binding_id,omitempty"`
	MuseSessionRole   string `json:"muse_session_role,omitempty"`
	MuseWorkspaceDir  string `json:"muse_workspace_dir,omitempty"`
}

type museProtoVideoAsset struct {
	Source      string `json:"source"` // "presentation" | "resource"
	MsgID       string `json:"msg_id"`
	Seq         int64  `json:"seq"`
	SessionID   string `json:"session_id"`
	Path        string `json:"path"`
	Label       string `json:"label"`
	OriginalURL string `json:"original_url"`
	ByteLen     int64  `json:"byte_len"`
}

type museProtoMatchResult struct {
	Found             bool                 `json:"found"`
	Tier              string               `json:"tier"`
	Reason            string               `json:"reason,omitempty"`
	VIDTurnFound      bool                 `json:"vid_turn_found,omitempty"`
	VIDUserSeq        int64                `json:"vid_user_seq,omitempty"`
	VIDSessionID      string               `json:"vid_session_id,omitempty"`
	SavedMetaRejected bool                 `json:"saved_meta_rejected,omitempty"`
	BlobURL           string               `json:"blob_url"`
	Asset             *museProtoVideoAsset `json:"asset,omitempty"`
	MsgCount          int                  `json:"msg_count"`
	PresCount         int                  `json:"pres_count"`
	BlobCount         int                  `json:"blob_count"`
}

type museProtoResource struct {
	Kind        string `json:"kind"`
	Label       string `json:"label"`
	Path        string `json:"path"`
	OriginalURL string `json:"originalUrl"`
	ByteLen     int64  `json:"byteLen"`
}

type museProtoMessage struct {
	MsgID        string              `json:"msgId"`
	ReplyToMsgID string              `json:"replyToMsgId"`
	RootExecID   string              `json:"rootExecId"`
	Seq          int64               `json:"seq"`
	SessionID    string              `json:"sessionId"`
	Role         string              `json:"role"`
	EventName    string              `json:"eventName"`
	Text         string              `json:"text"`
	Resources    []museProtoResource `json:"resources"`
	Order        int64               `json:"order"`
	ObservedAtMs int64               `json:"observedAtMs"`
}

type museProtoPresentationVideo struct {
	Path        string `json:"path"`
	Label       string `json:"label"`
	OriginalURL string `json:"originalUrl"`
	ByteLen     int64  `json:"byteLen"`
}

type museProtoPresentation struct {
	MsgID        string                       `json:"msgId"`
	ReplyToMsgID string                       `json:"replyToMsgId"`
	Seq          int64                        `json:"seq"`
	SessionID    string                       `json:"sessionId"`
	FallbackText string                       `json:"fallbackText"`
	Videos       []museProtoPresentationVideo `json:"videos"`
	Order        int64                        `json:"order"`
	ObservedAtMs int64                        `json:"observedAtMs"`
}

type museProtoBlob struct {
	BlobURL string `json:"blobUrl"`
	Size    int64  `json:"size"`
	Type    string `json:"type"`
	Ts      int64  `json:"ts"`
}

type museProtoStateSnapshot struct {
	Messages      []museProtoMessage      `json:"messages"`
	Presentations []museProtoPresentation `json:"presentations"`
	Blobs         []museProtoBlob         `json:"blobs"`
	NextOrder     int64                   `json:"nextOrder"`
}

type museProtoBaseline struct {
	MaxSeq     int64
	SessionID  string
	SendTsMs   int64
	MaxOrder   int64
	MsgIDs     map[string]bool
	PresMsgIDs map[string]bool
	AssetPaths map[string]bool
	BlobURLs   map[string]bool
	BlobSizes  map[int64]bool
}

type museProtoMatchOpts struct {
	Mode             string // "generate" | "rescue"
	Prompt           string
	PromptPrefix     string
	ActiveSessionID  string
	Baseline         *museProtoBaseline
	IgnoredAssetKeys map[string]bool
}

// museProtoHookJS 在浏览器 JS 运行时层拦截 Noise-XX 解密后的 JSON 事件与视频 Blob 分配：
// 记录 chat_events、delta.message_done、delta.presentation 及 video/* 的 URL.createObjectURL(size)。
const museProtoHookJS = `(() => {
	if (window.__museProtoState) return;
	const state = window.__museProtoState = {
		messages: [],
		presentations: [],
		blobs: [],
		seenMsgKeys: new Set(),
		seenPresKeys: new Set(),
		nextOrder: 0,
		lastActivityTs: 0,
		activeStreams: 0,
		activeTools: 0,
		agentActivityCode: '',
	};

	const parseMeta = (raw) => {
		if (!raw) return null;
		if (typeof raw === 'object') return raw;
		try { return JSON.parse(raw); } catch (_) { return null; }
	};

	const inferRole = (m, p, env) => {
		const direct = String(m.role || p.role || '').trim().toLowerCase();
		if (direct) return direct;
		const evName = String(m.event_name || p.event_name || env?.event || '').trim().toLowerCase();
		if (evName === 'message.user') return 'user';
		if (evName === 'message.assistant' || evName === 'presentation' || evName === 'delta.presentation') return 'assistant';
		return '';
	};

	const recordResources = (resList) => {
		if (!Array.isArray(resList)) return [];
		const out = [];
		for (const r of resList) {
			if (!r) continue;
			const meta = parseMeta(r.metadata);
			const kind = r.kind || meta?.kind || '';
			const mime = r.mime_type || meta?.mime_type || '';
			if (kind === 'video' || mime.startsWith('video/')) {
				out.push({
					kind: kind || 'video',
					label: r.label || '',
					path: meta?.path || r.uri || '',
					originalUrl: meta?.variants?.original || '',
					byteLen: Number(meta?.size_bytes || meta?.byte_len || 0),
				});
			}
		}
		return out;
	};

	const addMessage = (m, env) => {
		if (!m) return;
		const p = m.payload || m;
		const msgId = m.message_id || m.id || p.message_id || p.id || env?.message_id || env?.id || '';
		const seq = Number(m.seq ?? m.chat_event_seq ?? p.seq ?? p.chat_event_seq ?? env?.seq ?? env?.chat_event_seq ?? 0);
		const sessionId = m.session_id || p.session_id || m.chat_context?.chat_id || p.chat_context?.chat_id || env?.session_id || env?.chat_context?.chat_id || '';
		const eventName = m.event_name || p.event_name || env?.event || '';
		const role = inferRole(m, p, env);
		const replyToMsgId = m.reply_to_message_id || p.reply_to_message_id || env?.reply_to_message_id || '';
		const rootExecId = p.metadata?.root_message_execution_id || m.metadata?.root_message_execution_id || '';

		let text = m.display_text || p.display_text || p.content || '';
		if (!text && m.transcript && Array.isArray(m.transcript.messages)) {
			const parts = [];
			for (const tm of m.transcript.messages) {
				for (const c of (tm.content || [])) {
					if (c && c.text) parts.push(c.text);
				}
			}
			text = parts.join('\n');
		}
		const resources = recordResources(m.resources || p.resources);
		const textStr = String(text || '').slice(0, 1500);

		const key = msgId + ':' + seq;
		if (msgId) {
			const existing = state.messages.find(item => item.msgId === msgId && (item.seq === 0 || item.seq === seq));
			if (existing) {
				if (seq > 0 && existing.seq === 0) existing.seq = seq;
				if (!existing.sessionId && sessionId) existing.sessionId = sessionId;
				if (!existing.role && role) existing.role = role;
				if (!existing.eventName && eventName) existing.eventName = eventName;
				if (!existing.replyToMsgId && replyToMsgId) existing.replyToMsgId = replyToMsgId;
				if (!existing.text && textStr) existing.text = textStr;
				if ((!existing.resources || existing.resources.length === 0) && resources.length > 0) existing.resources = resources;
				state.seenMsgKeys.add(key);
				if (Array.isArray(m.presentations || p.presentations)) {
					for (const pr of (m.presentations || p.presentations)) addPresentation(pr, env);
				}
				return;
			}
		}
		if (state.seenMsgKeys.has(key)) return;
		state.seenMsgKeys.add(key);

		state.messages.push({
			msgId,
			replyToMsgId,
			rootExecId,
			seq,
			sessionId,
			role,
			eventName,
			text: textStr,
			resources,
			order: ++state.nextOrder,
			observedAtMs: Date.now(),
		});
		if (Array.isArray(m.presentations || p.presentations)) {
			for (const pr of (m.presentations || p.presentations)) addPresentation(pr, env);
		}
	};

	const addPresentation = (pr, env) => {
		if (!pr) return;
		const p = pr.payload || pr;
		const data = p.data || {};
		const videos = Array.isArray(data.videos) ? data.videos : [];
		if (videos.length === 0 && p.kind !== 'video') return;
		const msgId = pr.message_id || pr.id || p.message_id || p.id || env?.message_id || env?.id || '';
		const seq = Number(pr.seq ?? pr.chat_event_seq ?? p.seq ?? p.chat_event_seq ?? env?.seq ?? env?.chat_event_seq ?? 0);
		const sessionId = pr.session_id || p.session_id || pr.chat_context?.chat_id || p.chat_context?.chat_id || env?.session_id || env?.chat_context?.chat_id || '';
		const replyToMsgId = pr.reply_to_message_id || p.reply_to_message_id || env?.reply_to_message_id || '';
		const fallbackText = pr.fallback_text || p.fallback_text || data.fallback_text || '';
		const mappedVideos = videos.map(v => ({
			path: v.path || '',
			label: v.label || '',
			originalUrl: v.variants?.original || '',
			byteLen: Number(v.byte_len || 0),
		}));

		const key = msgId + ':' + seq + ':' + (p.id || pr.id || '');
		if (msgId) {
			const existing = state.presentations.find(item => item.msgId === msgId && (item.seq === 0 || item.seq === seq));
			if (existing) {
				if (seq > 0 && existing.seq === 0) existing.seq = seq;
				if (!existing.sessionId && sessionId) existing.sessionId = sessionId;
				if (!existing.replyToMsgId && replyToMsgId) existing.replyToMsgId = replyToMsgId;
				if (!existing.fallbackText && fallbackText) existing.fallbackText = fallbackText;
				if ((!existing.videos || existing.videos.length === 0) && mappedVideos.length > 0) existing.videos = mappedVideos;
				state.seenPresKeys.add(key);
				return;
			}
		}
		if (state.seenPresKeys.has(key)) return;
		state.seenPresKeys.add(key);

		state.presentations.push({
			msgId,
			replyToMsgId,
			seq,
			sessionId,
			fallbackText,
			videos: mappedVideos,
			order: ++state.nextOrder,
			observedAtMs: Date.now(),
		});
	};

	const origCreateObj = URL.createObjectURL.bind(URL);
	URL.createObjectURL = function(obj) {
		const res = origCreateObj(obj);
		try {
			if (obj && typeof obj.size === 'number' && String(obj.type || '').startsWith('video/')) {
				state.blobs.push({ blobUrl: res, size: obj.size, type: obj.type || '', blobObj: obj, ts: Date.now() });
				if (state.blobs.length > 30) {
					state.blobs.shift();
				}
			}
		} catch (_) {}
		return res;
	};

	window.__museReadVideoDataURL = function(targetUrl, expectedSize) {
		const readBlob = (b) => {
			if (!b || b.size < 100000) return Promise.resolve('too_small:' + (b ? b.size : 0));
			if (expectedSize > 0 && b.size < expectedSize) {
				return Promise.resolve('incomplete_blob:' + b.size + ':' + expectedSize);
			}
			return new Promise((resolve) => {
				const reader = new FileReader();
				reader.onloadend = () => resolve(reader.result || 'ERR:empty_reader');
				reader.onerror = () => resolve('ERR:reader_error');
				reader.readAsDataURL(b);
			});
		};
		for (let i = state.blobs.length - 1; i >= 0; i--) {
			const item = state.blobs[i];
			if (item && item.blobObj && (item.blobUrl === targetUrl || (expectedSize > 0 && item.size === expectedSize))) {
				return readBlob(item.blobObj);
			}
		}
		if (!targetUrl) return Promise.resolve('ERR:empty_target_url');
		return fetch(targetUrl).then(r => {
			if (!r.ok) return 'ERR:http_' + r.status;
			return r.blob().then(readBlob);
		}).catch(e => 'ERR:fetch_' + (e && e.message ? e.message : String(e)));
	};

	const origJSONParse = JSON.parse;
	JSON.parse = function(text, reviver) {
		const parsed = origJSONParse.call(this, text, reviver);
		try {
			if (parsed && typeof parsed === 'object') {
				if (parsed.ok === true && parsed.result && Array.isArray(parsed.result.chat_events)) {
					const envHint = { session_id: parsed.result.session_id || '' };
					for (const ev of parsed.result.chat_events) {
						if (ev.event_name === 'presentation' || ev.event_name === 'delta.presentation' || ev.payload?.kind === 'video' || ev.payload?.data?.videos) {
							addPresentation(ev, envHint);
						} else {
							addMessage(ev, envHint);
						}
					}
				} else if (parsed.event === 'delta.message_start') {
					state.lastActivityTs = Date.now();
					state.activeStreams = Math.max(0, state.activeStreams) + 1;
				} else if (parsed.event === 'delta.text_append') {
					state.lastActivityTs = Date.now();
				} else if (parsed.event === 'delta.message_done' && parsed.payload) {
					state.lastActivityTs = Date.now();
					state.activeStreams = Math.max(0, state.activeStreams - 1);
					addMessage(parsed.payload, parsed);
				} else if (parsed.event === 'delta.presentation' && parsed.payload) {
					state.lastActivityTs = Date.now();
					addPresentation(parsed.payload, parsed);
				} else if (parsed.event === 'delta.tool_start') {
					state.lastActivityTs = Date.now();
					state.activeTools = Math.max(0, state.activeTools) + 1;
				} else if (parsed.event === 'delta.tool_done') {
					state.lastActivityTs = Date.now();
					state.activeTools = Math.max(0, state.activeTools - 1);
				} else if (parsed.event === 'agent.status' && parsed.payload) {
					state.lastActivityTs = Date.now();
					state.agentActivityCode = String(parsed.payload.activity_code || '');
				}
			}
		} catch (_) {}
		return parsed;
	};
})();`

// installMuseProtoHook 在页面文档加载前注入协议级监听 Hook
func installMuseProtoHook(ctx context.Context) {
	_, _ = chromedp.Call(ctx, page.Enable, page.EnableParams{})
	_, _ = chromedp.Call(ctx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
		Source: museProtoHookJS,
	})
}

// ensureMuseProtoHook 幂等兜底确保当前页面已挂载协议监听状态
func ensureMuseProtoHook(ctx context.Context) {
	_, _ = chromedp.Run(ctx, chromedp.Evaluate[chromedp.Void](museProtoHookJS))
}

// readMuseProtoState 从页面读取 __museProtoState 的结构化快照（剥离不可序列化的 Blob 实例）。
func readMuseProtoState(ctx context.Context) (museProtoStateSnapshot, error) {
	const js = `(() => {
		const st = window.__museProtoState || { messages: [], presentations: [], blobs: [], nextOrder: 0 };
		return JSON.stringify({
			messages: Array.isArray(st.messages) ? st.messages : [],
			presentations: Array.isArray(st.presentations) ? st.presentations : [],
			blobs: Array.isArray(st.blobs) ? st.blobs.map(b => ({
				blobUrl: b && b.blobUrl ? String(b.blobUrl) : '',
				size: b && typeof b.size === 'number' ? b.size : 0,
				type: b && b.type ? String(b.type) : '',
				ts: b && typeof b.ts === 'number' ? b.ts : 0,
			})) : [],
			nextOrder: Number(st.nextOrder || 0),
		});
	})()`
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](js))
	if err != nil {
		return museProtoStateSnapshot{}, err
	}
	var snap museProtoStateSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return museProtoStateSnapshot{}, err
	}
	return snap, nil
}

// captureMuseProtoBaseline 在发送新视频提示词前锁定页面历史基线（maxSeq、sessionID、已有消息/资产/Blob），
// 防止将发送前已存在的历史视频误判为本轮新产物。
func captureMuseProtoBaseline(ctx context.Context) *museProtoBaseline {
	snap, _ := readMuseProtoState(ctx)
	var rpcMsgs []MuseChatMessage
	rpcCtx, rpcCancel := context.WithTimeout(ctx, 5*time.Second)
	if raw, err := callMuseNoiseRPC(rpcCtx, ctx, "chat.history", map[string]any{
		"limit":           20,
		"transcript_mode": "messages",
	}); err == nil {
		if parsed, _, pErr := parseMuseChatHistoryJSON(raw); pErr == nil {
			rpcMsgs = parsed
		}
	}
	rpcCancel()
	return buildMuseProtoBaseline(snap, rpcMsgs, time.Now().UnixMilli())
}

// fetchMuseProtoHistoryAfterSeq 通过页面 Noise-XX 网关拉取指定 seq 之后的权威服务端消息。
func fetchMuseProtoHistoryAfterSeq(ctx context.Context, sessionID string, afterSeq int64, isPrimary bool) []MuseChatMessage {
	params := map[string]any{
		"limit":           40,
		"transcript_mode": "messages",
	}
	if afterSeq > 0 {
		params["after_seq"] = afterSeq
	}
	if !isPrimary && strings.TrimSpace(sessionID) != "" {
		params["session_id"] = strings.TrimSpace(sessionID)
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := callMuseNoiseRPC(rpcCtx, ctx, "chat.history", params)
	if err != nil {
		return nil
	}
	msgs, _, pErr := parseMuseChatHistoryJSON(raw)
	if pErr != nil {
		return nil
	}
	return msgs
}

// fetchMuseProtoRescueHistory 在抢救模式下通过 Noise-XX 网关向前回溯多页历史消息，
// 确保即使目标 VID 已滚出初始视口也能拿到完整的权威服务端对话流。
func fetchMuseProtoRescueHistory(ctx context.Context, sessionID string, isPrimary bool, targetVid string, maxPages int) []MuseChatMessage {
	if maxPages <= 0 {
		maxPages = 4
	}
	upperVid := strings.ToUpper(strings.TrimSpace(targetVid))
	var pages [][]MuseChatMessage
	var cursor int64
	for pageIdx := 0; pageIdx < maxPages; pageIdx++ {
		params := map[string]any{
			"limit":           80,
			"transcript_mode": "messages",
		}
		if !isPrimary && strings.TrimSpace(sessionID) != "" {
			params["session_id"] = strings.TrimSpace(sessionID)
		}
		if cursor > 0 {
			params["before_seq"] = cursor
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		raw, err := callMuseNoiseRPC(rpcCtx, ctx, "chat.history", params)
		cancel()
		if err != nil {
			break
		}
		msgs, hasMore, pErr := parseMuseChatHistoryJSON(raw)
		if pErr != nil || len(msgs) == 0 {
			break
		}
		pages = append(pages, msgs)
		if upperVid != "" {
			foundVid := false
			for _, m := range msgs {
				if strings.Contains(strings.ToUpper(m.Text), upperVid) {
					foundVid = true
					break
				}
			}
			if foundVid {
				break
			}
		}
		if !hasMore {
			break
		}
		var minSeq int64
		for _, m := range msgs {
			if m.Seq > 0 && (minSeq == 0 || m.Seq < minSeq) {
				minSeq = m.Seq
			}
		}
		if minSeq <= 1 || minSeq == cursor {
			break
		}
		cursor = minSeq
	}
	if len(pages) == 0 {
		return nil
	}
	return mergeAndLimitMuseChatMessages(pages, "", 0)
}

func buildMuseProtoBaseline(snap museProtoStateSnapshot, rpcMsgs []MuseChatMessage, sendTsMs int64) *museProtoBaseline {
	b := &museProtoBaseline{
		SendTsMs:   sendTsMs,
		MaxOrder:   snap.NextOrder,
		MsgIDs:     make(map[string]bool),
		PresMsgIDs: make(map[string]bool),
		AssetPaths: make(map[string]bool),
		BlobURLs:   make(map[string]bool),
		BlobSizes:  make(map[int64]bool),
	}

	var sessionSeq int64
	updateSession := func(sessID string, seq int64) {
		s := strings.TrimSpace(sessID)
		if s == "" {
			return
		}
		if b.SessionID == "" || seq >= sessionSeq {
			b.SessionID = s
			sessionSeq = seq
		}
	}

	addAssetPath := func(rawPath, rawURL string) {
		if np := strings.ToLower(normalizeMuseWorkspacePath(rawPath, rawURL)); np != "" {
			b.AssetPaths[np] = true
		}
	}

	for _, m := range snap.Messages {
		if m.Seq > b.MaxSeq {
			b.MaxSeq = m.Seq
		}
		if m.Order > b.MaxOrder {
			b.MaxOrder = m.Order
		}
		if id := strings.TrimSpace(m.MsgID); id != "" {
			b.MsgIDs[id] = true
		}
		updateSession(m.SessionID, m.Seq)
		for _, r := range m.Resources {
			addAssetPath(r.Path, r.OriginalURL)
			if r.ByteLen > 0 {
				b.BlobSizes[r.ByteLen] = true
			}
		}
	}
	for _, pr := range snap.Presentations {
		if pr.Seq > b.MaxSeq {
			b.MaxSeq = pr.Seq
		}
		if pr.Order > b.MaxOrder {
			b.MaxOrder = pr.Order
		}
		if id := strings.TrimSpace(pr.MsgID); id != "" {
			b.PresMsgIDs[id] = true
		}
		updateSession(pr.SessionID, pr.Seq)
		for _, v := range pr.Videos {
			addAssetPath(v.Path, v.OriginalURL)
			if v.ByteLen > 0 {
				b.BlobSizes[v.ByteLen] = true
			}
		}
	}
	for _, bl := range snap.Blobs {
		if u := strings.TrimSpace(bl.BlobURL); u != "" {
			b.BlobURLs[u] = true
		}
		if bl.Size > 0 {
			b.BlobSizes[bl.Size] = true
		}
	}
	for _, m := range rpcMsgs {
		if m.Seq > b.MaxSeq {
			b.MaxSeq = m.Seq
		}
		if id := strings.TrimSpace(m.MessageID); id != "" {
			b.MsgIDs[id] = true
			if len(m.Videos) > 0 {
				b.PresMsgIDs[id] = true
			}
		}
		updateSession(m.SessionID, m.Seq)
		for _, v := range m.Videos {
			addAssetPath(v.Path, v.OriginalURL)
			if v.ByteLen > 0 {
				b.BlobSizes[v.ByteLen] = true
			}
		}
	}
	return b
}

// mergeChatHistoryIntoProtoState 将 Noise-XX chat.history 返回的权威消息与页面快照融合，
// 升级同 msgId 但 seq=0 的临时条目，并补齐未通过页面 Hook 捕获的历史/增量事件。
func mergeChatHistoryIntoProtoState(st *museProtoStateSnapshot, msgs []MuseChatMessage) {
	if st == nil || len(msgs) == 0 {
		return
	}
	for _, m := range msgs {
		msgID := strings.TrimSpace(m.MessageID)
		role := normalizeMuseProtoRole(m.Role, m.EventName)
		resources := make([]museProtoResource, 0, len(m.Videos))
		presVideos := make([]museProtoPresentationVideo, 0, len(m.Videos))
		for _, v := range m.Videos {
			resources = append(resources, museProtoResource{
				Kind:        "video",
				Label:       v.Label,
				Path:        v.Path,
				OriginalURL: v.OriginalURL,
				ByteLen:     v.ByteLen,
			})
			presVideos = append(presVideos, museProtoPresentationVideo{
				Path:        v.Path,
				Label:       v.Label,
				OriginalURL: v.OriginalURL,
				ByteLen:     v.ByteLen,
			})
		}

		// 1) 合并到 st.Messages
		isPresOnly := m.EventName == "presentation" || m.EventName == "delta.presentation"
		if !isPresOnly {
			matchedIdx := -1
			for i := range st.Messages {
				cur := &st.Messages[i]
				if msgID != "" && cur.MsgID == msgID && (cur.Seq == 0 || cur.Seq == m.Seq || m.Seq == 0) {
					matchedIdx = i
					break
				}
				if msgID == "" && m.Seq > 0 && cur.Seq == m.Seq && cur.SessionID == m.SessionID && cur.Text == m.Text {
					matchedIdx = i
					break
				}
			}
			if matchedIdx >= 0 {
				cur := &st.Messages[matchedIdx]
				if m.Seq > 0 && cur.Seq == 0 {
					cur.Seq = m.Seq
				}
				if cur.SessionID == "" && m.SessionID != "" {
					cur.SessionID = m.SessionID
				}
				if cur.Role == "" && role != "" {
					cur.Role = role
				}
				if cur.EventName == "" && m.EventName != "" {
					cur.EventName = m.EventName
				}
				if cur.ReplyToMsgID == "" && m.ReplyToMessageID != "" {
					cur.ReplyToMsgID = m.ReplyToMessageID
				}
				if cur.Text == "" && m.Text != "" {
					cur.Text = m.Text
				}
				if len(cur.Resources) == 0 && len(resources) > 0 {
					cur.Resources = resources
				}
			} else {
				st.NextOrder++
				st.Messages = append(st.Messages, museProtoMessage{
					MsgID:        msgID,
					ReplyToMsgID: m.ReplyToMessageID,
					Seq:          m.Seq,
					SessionID:    m.SessionID,
					Role:         role,
					EventName:    m.EventName,
					Text:         m.Text,
					Resources:    resources,
					Order:        st.NextOrder,
					ObservedAtMs: m.CreatedAtMs,
				})
			}
		}

		// 2) 若含视频产物，同步合并到 st.Presentations
		if len(presVideos) > 0 {
			matchedPres := -1
			for i := range st.Presentations {
				cur := &st.Presentations[i]
				if msgID != "" && cur.MsgID == msgID && (cur.Seq == 0 || cur.Seq == m.Seq || m.Seq == 0) {
					matchedPres = i
					break
				}
				if m.Seq > 0 && cur.Seq == m.Seq && sessionsCompatible(cur.SessionID, m.SessionID) {
					matchedPres = i
					break
				}
			}
			if matchedPres >= 0 {
				cur := &st.Presentations[matchedPres]
				if m.Seq > 0 && cur.Seq == 0 {
					cur.Seq = m.Seq
				}
				if cur.SessionID == "" && m.SessionID != "" {
					cur.SessionID = m.SessionID
				}
				if cur.ReplyToMsgID == "" && m.ReplyToMessageID != "" {
					cur.ReplyToMsgID = m.ReplyToMessageID
				}
				if cur.FallbackText == "" && m.Text != "" {
					cur.FallbackText = m.Text
				}
				if len(cur.Videos) == 0 {
					cur.Videos = presVideos
				}
			} else {
				st.NextOrder++
				st.Presentations = append(st.Presentations, museProtoPresentation{
					MsgID:        msgID,
					ReplyToMsgID: m.ReplyToMessageID,
					Seq:          m.Seq,
					SessionID:    m.SessionID,
					FallbackText: m.Text,
					Videos:       presVideos,
					Order:        st.NextOrder,
					ObservedAtMs: m.CreatedAtMs,
				})
			}
		}
	}
}

func normalizeMuseProtoRole(role, eventName string) string {
	r := strings.ToLower(strings.TrimSpace(role))
	if r != "" {
		return r
	}
	switch strings.ToLower(strings.TrimSpace(eventName)) {
	case "message.user":
		return "user"
	case "message.assistant", "presentation", "delta.presentation":
		return "assistant"
	default:
		return ""
	}
}

func hasForeignVidInText(text, targetVid string) bool {
	if text == "" {
		return false
	}
	matches := museVidRegex.FindAllString(strings.ToUpper(text), -1)
	if len(matches) == 0 {
		return false
	}
	target := strings.ToUpper(strings.TrimSpace(targetVid))
	if target == "" {
		return true
	}
	for _, m := range matches {
		if m != target {
			return true
		}
	}
	return false
}

func sessionsCompatible(candSess, expectedSess string) bool {
	a := strings.TrimSpace(candSess)
	b := strings.TrimSpace(expectedSess)
	if a == "" || b == "" {
		return true
	}
	return a == b
}

func museAssetIgnoreKey(sessionID, msgID string, seq int64, rawPath, rawURL string) []string {
	var keys []string
	if np := strings.ToLower(normalizeMuseWorkspacePath(rawPath, rawURL)); np != "" {
		keys = append(keys, "path:"+np)
	}
	if id := strings.TrimSpace(msgID); id != "" {
		keys = append(keys, "msg:"+id)
	}
	if seq > 0 {
		keys = append(keys, fmt.Sprintf("seq:%s:%d", strings.TrimSpace(sessionID), seq))
	}
	return keys
}

func isMuseAssetIgnored(ignored map[string]bool, sessionID, msgID string, seq int64, rawPath, rawURL string) bool {
	if len(ignored) == 0 {
		return false
	}
	for _, k := range museAssetIgnoreKey(sessionID, msgID, seq, rawPath, rawURL) {
		if ignored[k] {
			return true
		}
	}
	return false
}

func isPostBaselineCandidate(mode string, baseline *museProtoBaseline, msgID string, seq, order, observedAtMs int64, rawPath, rawURL string) bool {
	if mode != "generate" || baseline == nil {
		return true
	}
	if seq > 0 && baseline.MaxSeq > 0 && seq <= baseline.MaxSeq {
		return false
	}
	if id := strings.TrimSpace(msgID); id != "" && (baseline.MsgIDs[id] || baseline.PresMsgIDs[id]) {
		return false
	}
	if seq == 0 {
		if order > 0 && baseline.MaxOrder > 0 && order <= baseline.MaxOrder {
			return false
		}
		if observedAtMs > 0 && baseline.SendTsMs > 0 && observedAtMs < baseline.SendTsMs {
			return false
		}
		if np := strings.ToLower(normalizeMuseWorkspacePath(rawPath, rawURL)); np != "" && baseline.AssetPaths[np] {
			return false
		}
	}
	return true
}

func findMuseProtoBlobBySize(blobs []museProtoBlob, byteLen int64, mode string, baseline *museProtoBaseline) string {
	if byteLen <= 0 {
		return ""
	}
	for i := len(blobs) - 1; i >= 0; i-- {
		b := blobs[i]
		if b.Size != byteLen || strings.TrimSpace(b.BlobURL) == "" {
			continue
		}
		if mode == "generate" && baseline != nil {
			if baseline.BlobURLs[strings.TrimSpace(b.BlobURL)] {
				continue
			}
			if b.Ts > 0 && baseline.SendTsMs > 0 && b.Ts < baseline.SendTsMs {
				continue
			}
		}
		return b.BlobURL
	}
	return ""
}

func promptMatchesMuseTurn(prompt, turnText string) bool {
	core := strings.ToLower(stripMusePromptWrapper(prompt))
	turn := strings.ToLower(stripMusePromptWrapper(turnText))
	if core == "" || turn == "" {
		return false
	}
	if len([]rune(core)) >= 6 && strings.Contains(turn, core) {
		return true
	}
	kws := extractPromptKeywords(core)
	hits := 0
	for _, kw := range kws {
		if kw != "" && strings.Contains(turn, strings.ToLower(kw)) {
			hits++
		}
	}
	if len(kws) <= 2 {
		return hits >= 1
	}
	return hits >= 2
}

// matchMuseProtoState 是纯 Go 确定性 Muse 协议资产匹配引擎，严格按以下规则防止串台：
//   - generate 模式：严禁使用 Tier 0/Tier 3，所有候选资产与触发消息必须严格越过发送前基线（seq > baseline.MaxSeq / order > baseline.MaxOrder），
//     并按 session_id + VID 所在用户消息的 [hitSeq+1, nextUserSeq) 轮次窗口隔离；
//   - rescue 模式：当存在 VID 时优先按 Tier 1 (presentation 内含 VID) 与 Tier 2 (VID 用户消息所在轮次窗口) 锚定；
//     若已定位到 VID 对话轮次但该轮次无视频，立刻停止并返回 vid_turn_has_no_video，绝不回退到可能被污染的 Tier 0 saved_meta 或其他轮次历史视频；
//     Tier 0 saved_meta 必须通过所属轮次的 VID/Prompt 一致性校验，已彻底移除无校验的 Tier 3 expected_bytes 盲配。
func matchMuseProtoState(st museProtoStateSnapshot, target MuseUpstreamMeta, opts museProtoMatchOpts) *museProtoMatchResult {
	mode := strings.TrimSpace(opts.Mode)
	if mode == "" {
		mode = "rescue"
	}
	vid := strings.ToUpper(strings.TrimSpace(target.VidID))
	activeSess := strings.TrimSpace(opts.ActiveSessionID)
	if activeSess == "" && opts.Baseline != nil {
		activeSess = strings.TrimSpace(opts.Baseline.SessionID)
	}

	baseRes := func() *museProtoMatchResult {
		return &museProtoMatchResult{
			Found:     false,
			Tier:      "none",
			MsgCount:  len(st.Messages),
			PresCount: len(st.Presentations),
			BlobCount: len(st.Blobs),
		}
	}

	buildMatch := func(tier, source, msgID string, seq int64, sessID, path, label, origURL string, byteLen int64, vidFound bool, vidUserSeq int64, vidSess string) *museProtoMatchResult {
		return &museProtoMatchResult{
			Found:        true,
			Tier:         tier,
			VIDTurnFound: vidFound,
			VIDUserSeq:   vidUserSeq,
			VIDSessionID: vidSess,
			BlobURL:      findMuseProtoBlobBySize(st.Blobs, byteLen, mode, opts.Baseline),
			Asset: &museProtoVideoAsset{
				Source:      source,
				MsgID:       msgID,
				Seq:         seq,
				SessionID:   sessID,
				Path:        path,
				Label:       label,
				OriginalURL: origURL,
				ByteLen:     byteLen,
			},
			MsgCount:  len(st.Messages),
			PresCount: len(st.Presentations),
			BlobCount: len(st.Blobs),
		}
	}

	// 辅助：查找指定 msgID 或 seq 对应的辅助文本，用于检测是否存在异片 VID
	msgTextByID := make(map[string]string, len(st.Messages))
	for _, m := range st.Messages {
		if id := strings.TrimSpace(m.MsgID); id != "" && m.Text != "" {
			msgTextByID[id] = m.Text
		}
	}

	// ── Tier 1: presentation 路径/标签/直链/fallbackText 直接显式包含本任务 VID（且不含其他 VID）──
	if vid != "" {
		for i := len(st.Presentations) - 1; i >= 0; i-- {
			pr := st.Presentations[i]
			if !sessionsCompatible(pr.SessionID, activeSess) {
				continue
			}
			for _, v := range pr.Videos {
				if isMuseAssetIgnored(opts.IgnoredAssetKeys, pr.SessionID, pr.MsgID, pr.Seq, v.Path, v.OriginalURL) {
					continue
				}
				if !isPostBaselineCandidate(mode, opts.Baseline, pr.MsgID, pr.Seq, pr.Order, pr.ObservedAtMs, v.Path, v.OriginalURL) {
					continue
				}
				hay := strings.ToUpper(v.Path + " " + v.Label + " " + v.OriginalURL + " " + pr.FallbackText)
				if strings.Contains(hay, vid) && !hasForeignVidInText(hay, vid) {
					return buildMatch("tier1_presentation_vid", "presentation", pr.MsgID, pr.Seq, pr.SessionID, v.Path, v.Label, v.OriginalURL, v.ByteLen, true, 0, pr.SessionID)
				}
			}
		}
	}

	// ── Tier 2: 定位包含 VID（仅当无 VID 时才在 rescue 模式下允许旧任务 promptPrefix）的消息轮次窗口 ──
	// 按权威顺序整理消息：seq > 0 在前按 seq 升序，seq == 0 在后按 arrival order 升序
	sortedMsgs := append([]museProtoMessage(nil), st.Messages...)
	sort.SliceStable(sortedMsgs, func(i, j int) bool {
		if (sortedMsgs[i].Seq > 0) != (sortedMsgs[j].Seq > 0) {
			return sortedMsgs[i].Seq > 0
		}
		if sortedMsgs[i].Seq != sortedMsgs[j].Seq {
			return sortedMsgs[i].Seq < sortedMsgs[j].Seq
		}
		return sortedMsgs[i].Order < sortedMsgs[j].Order
	})

	findHitMessage := func() (museProtoMessage, bool, bool) {
		if vid != "" {
			var bestUser *museProtoMessage
			var bestAssist *museProtoMessage
			for i := range sortedMsgs {
				m := sortedMsgs[i]
				if !sessionsCompatible(m.SessionID, activeSess) {
					continue
				}
				if mode == "generate" && !isPostBaselineCandidate(mode, opts.Baseline, m.MsgID, m.Seq, m.Order, m.ObservedAtMs, "", "") {
					continue
				}
				if !strings.Contains(strings.ToUpper(m.Text), vid) {
					continue
				}
				role := normalizeMuseProtoRole(m.Role, m.EventName)
				if role == "user" {
					if bestUser == nil ||
						(m.Seq > 0 && bestUser.Seq == 0) ||
						(m.Seq > bestUser.Seq) ||
						(m.Seq == bestUser.Seq && m.Order > bestUser.Order) {
						cp := m
						bestUser = &cp
					}
				} else if !hasForeignVidInText(m.Text, vid) {
					if bestAssist == nil ||
						(m.Seq > 0 && bestAssist.Seq == 0) ||
						(m.Seq > bestAssist.Seq) ||
						(m.Seq == bestAssist.Seq && m.Order > bestAssist.Order) {
						cp := m
						bestAssist = &cp
					}
				}
			}
			if bestUser != nil {
				return *bestUser, true, true
			}
			if bestAssist != nil {
				return *bestAssist, true, false
			}
			return museProtoMessage{}, false, false
		}
		return museProtoMessage{}, false, false
	}

	if hit, hitFound, hitIsUser := findHitMessage(); hitFound {
		turnSess := strings.TrimSpace(hit.SessionID)
		if turnSess == "" {
			turnSess = activeSess
		}

		// 检查消息是否开启了下一轮用户对话（role=user 或包含其他任务 VID）
		isNextTurnBoundary := func(m museProtoMessage) bool {
			if !sessionsCompatible(m.SessionID, turnSess) {
				return false
			}
			if normalizeMuseProtoRole(m.Role, m.EventName) == "user" {
				return true
			}
			if vid != "" && hasForeignVidInText(m.Text, vid) {
				return true
			}
			return false
		}

		// 1) 当 hit 具备服务端权威 seq > 0 时，严格在 (hit.Seq, nextUserSeq) 窗口内匹配
		if hit.Seq > 0 {
			nextUserSeq := int64(math.MaxInt64)
			for _, m := range sortedMsgs {
				if m.Seq > hit.Seq && isNextTurnBoundary(m) {
					if m.Seq < nextUserSeq {
						nextUserSeq = m.Seq
					}
				}
			}

			// 寻找是否有后续用户消息在 arrival order 上排在 hit 之后（用于约束 seq=0 实时 presentation）
			nextUserOrder := int64(math.MaxInt64)
			if hit.Order > 0 {
				for _, m := range sortedMsgs {
					if m.Order > hit.Order && m.MsgID != hit.MsgID && isNextTurnBoundary(m) {
						if m.Order < nextUserOrder {
							nextUserOrder = m.Order
						}
					}
				}
			}

			var presCand []museProtoPresentation
			for _, pr := range st.Presentations {
				if len(pr.Videos) == 0 {
					continue
				}
				if !sessionsCompatible(pr.SessionID, turnSess) {
					continue
				}
				if !isPostBaselineCandidate(mode, opts.Baseline, pr.MsgID, pr.Seq, pr.Order, pr.ObservedAtMs, pr.Videos[0].Path, pr.Videos[0].OriginalURL) {
					continue
				}
				if isMuseAssetIgnored(opts.IgnoredAssetKeys, pr.SessionID, pr.MsgID, pr.Seq, pr.Videos[0].Path, pr.Videos[0].OriginalURL) {
					continue
				}
				if hasForeignVidInText(pr.FallbackText+" "+pr.Videos[0].Path+" "+pr.Videos[0].Label+" "+msgTextByID[pr.MsgID], vid) {
					continue
				}

				inWindow := false
				if pr.Seq > 0 {
					if hitIsUser {
						inWindow = pr.Seq > hit.Seq && pr.Seq < nextUserSeq
					} else {
						// hit 是助手消息（仅当用户消息未加载时）：只允许同 seq/msgId、同 reply_to 或紧随其后且在 nextUserSeq 之前，绝不向前倒抓旧视频
						inWindow = (pr.Seq >= hit.Seq && pr.Seq < nextUserSeq) ||
							(pr.MsgID != "" && pr.MsgID == hit.MsgID) ||
							(pr.ReplyToMsgID != "" && hit.ReplyToMsgID != "" && pr.ReplyToMsgID == hit.ReplyToMsgID)
					}
				} else if mode == "generate" && opts.Baseline != nil && nextUserSeq == int64(math.MaxInt64) {
					// 实时 delta.presentation 尚未拿到服务端 seq：必须晚于 hit 且早于下一条用户消息，且严格越过基线
					inWindow = pr.Order > hit.Order && pr.Order < nextUserOrder
				} else if pr.ReplyToMsgID != "" && hit.MsgID != "" && pr.ReplyToMsgID == hit.MsgID {
					inWindow = true
				}
				if inWindow {
					presCand = append(presCand, pr)
				}
			}
			sort.SliceStable(presCand, func(i, j int) bool {
				if presCand[i].Seq != presCand[j].Seq {
					return presCand[i].Seq > presCand[j].Seq
				}
				return presCand[i].Order > presCand[j].Order
			})
			if len(presCand) > 0 {
				pr := presCand[0]
				v := pr.Videos[0]
				return buildMatch("tier2_turn_seq_presentation", "presentation", pr.MsgID, pr.Seq, pr.SessionID, v.Path, v.Label, v.OriginalURL, v.ByteLen, true, hit.Seq, turnSess)
			}

			// 其次检查同轮次窗口内的 assistant resources
			var resCand []museProtoMessage
			for _, m := range sortedMsgs {
				if len(m.Resources) == 0 {
					continue
				}
				if normalizeMuseProtoRole(m.Role, m.EventName) == "user" {
					continue
				}
				if !sessionsCompatible(m.SessionID, turnSess) {
					continue
				}
				if !isPostBaselineCandidate(mode, opts.Baseline, m.MsgID, m.Seq, m.Order, m.ObservedAtMs, m.Resources[0].Path, m.Resources[0].OriginalURL) {
					continue
				}
				if isMuseAssetIgnored(opts.IgnoredAssetKeys, m.SessionID, m.MsgID, m.Seq, m.Resources[0].Path, m.Resources[0].OriginalURL) {
					continue
				}
				if hasForeignVidInText(m.Text+" "+m.Resources[0].Path+" "+m.Resources[0].Label, vid) {
					continue
				}
				inWindow := false
				if m.Seq > 0 {
					if hitIsUser {
						inWindow = m.Seq > hit.Seq && m.Seq < nextUserSeq
					} else {
						inWindow = (m.Seq >= hit.Seq && m.Seq < nextUserSeq) ||
							(m.MsgID != "" && m.MsgID == hit.MsgID)
					}
				} else if mode == "generate" && opts.Baseline != nil && nextUserSeq == int64(math.MaxInt64) {
					inWindow = m.Order > hit.Order && m.Order < nextUserOrder
				}
				if inWindow {
					resCand = append(resCand, m)
				}
			}
			sort.SliceStable(resCand, func(i, j int) bool {
				if resCand[i].Seq != resCand[j].Seq {
					return resCand[i].Seq > resCand[j].Seq
				}
				return resCand[i].Order > resCand[j].Order
			})
			if len(resCand) > 0 {
				m := resCand[0]
				r := m.Resources[0]
				return buildMatch("tier2_turn_seq_resource", "resource", m.MsgID, m.Seq, m.SessionID, r.Path, r.Label, r.OriginalURL, r.ByteLen, true, hit.Seq, turnSess)
			}
		} else if mode == "generate" && opts.Baseline != nil {
			// 2) 当 generate 模式下刚发出的用户消息尚未分配服务端 seq (hit.Seq == 0)：
			// 绝对禁止拿 pr.Seq >= 0 去匹配历史消息！只允许严格越过 baseline 且 arrival order 晚于 hit 的新视频。
			nextUserOrder := int64(math.MaxInt64)
			for _, m := range sortedMsgs {
				if m.Order > hit.Order && m.MsgID != hit.MsgID && isNextTurnBoundary(m) {
					if m.Order < nextUserOrder {
						nextUserOrder = m.Order
					}
				}
			}
			var presCand []museProtoPresentation
			for _, pr := range st.Presentations {
				if len(pr.Videos) == 0 {
					continue
				}
				if !sessionsCompatible(pr.SessionID, turnSess) {
					continue
				}
				if !isPostBaselineCandidate(mode, opts.Baseline, pr.MsgID, pr.Seq, pr.Order, pr.ObservedAtMs, pr.Videos[0].Path, pr.Videos[0].OriginalURL) {
					continue
				}
				if isMuseAssetIgnored(opts.IgnoredAssetKeys, pr.SessionID, pr.MsgID, pr.Seq, pr.Videos[0].Path, pr.Videos[0].OriginalURL) {
					continue
				}
				if hasForeignVidInText(pr.FallbackText+" "+pr.Videos[0].Path+" "+pr.Videos[0].Label+" "+msgTextByID[pr.MsgID], vid) {
					continue
				}
				// 必须晚于 hit（按 order，或者带 reply_to 指向 hit，或者服务端 seq 严格大于 baseline.MaxSeq 且无更早历史干扰）
				afterHit := pr.Order > hit.Order && pr.Order < nextUserOrder
				if pr.ReplyToMsgID != "" && hit.MsgID != "" && pr.ReplyToMsgID == hit.MsgID {
					afterHit = true
				}
				if afterHit {
					presCand = append(presCand, pr)
				}
			}
			sort.SliceStable(presCand, func(i, j int) bool {
				if presCand[i].Seq != presCand[j].Seq {
					return presCand[i].Seq > presCand[j].Seq
				}
				return presCand[i].Order > presCand[j].Order
			})
			if len(presCand) > 0 {
				pr := presCand[0]
				v := pr.Videos[0]
				return buildMatch("tier2_turn_seq_presentation", "presentation", pr.MsgID, pr.Seq, pr.SessionID, v.Path, v.Label, v.OriginalURL, v.ByteLen, true, hit.Seq, turnSess)
			}

			var resCand []museProtoMessage
			for _, m := range sortedMsgs {
				if len(m.Resources) == 0 || normalizeMuseProtoRole(m.Role, m.EventName) == "user" {
					continue
				}
				if !sessionsCompatible(m.SessionID, turnSess) {
					continue
				}
				if !isPostBaselineCandidate(mode, opts.Baseline, m.MsgID, m.Seq, m.Order, m.ObservedAtMs, m.Resources[0].Path, m.Resources[0].OriginalURL) {
					continue
				}
				if isMuseAssetIgnored(opts.IgnoredAssetKeys, m.SessionID, m.MsgID, m.Seq, m.Resources[0].Path, m.Resources[0].OriginalURL) {
					continue
				}
				if hasForeignVidInText(m.Text+" "+m.Resources[0].Path+" "+m.Resources[0].Label, vid) {
					continue
				}
				if m.Order > hit.Order && m.Order < nextUserOrder {
					resCand = append(resCand, m)
				}
			}
			sort.SliceStable(resCand, func(i, j int) bool {
				if resCand[i].Seq != resCand[j].Seq {
					return resCand[i].Seq > resCand[j].Seq
				}
				return resCand[i].Order > resCand[j].Order
			})
			if len(resCand) > 0 {
				m := resCand[0]
				r := m.Resources[0]
				return buildMatch("tier2_turn_seq_resource", "resource", m.MsgID, m.Seq, m.SessionID, r.Path, r.Label, r.OriginalURL, r.ByteLen, true, hit.Seq, turnSess)
			}
		}

		// 已明确找到本任务 VID 所属轮次，但该轮次下没有视频产物：
		// 立即中止，绝不回退到可能被污染的 saved_meta 或其他轮次历史视频！
		out := baseRes()
		out.Reason = "vid_turn_has_no_video"
		out.VIDTurnFound = true
		out.VIDUserSeq = hit.Seq
		out.VIDSessionID = turnSess
		return out
	}

	// generate 模式只允许通过 VID / 基线后轮次匹配，绝不使用历史 saved_meta 或模糊前缀
	if mode == "generate" {
		out := baseRes()
		out.Reason = "awaiting_vid_turn"
		return out
	}

	// ── Tier 0 (仅 rescue 模式，且需严格一致性校验): 已落库的 upstream_asset_path / upstream_msg_id ──
	savedMetaRejected := false
	targetNormPath := strings.ToLower(normalizeMuseWorkspacePath(target.UpstreamAssetPath, target.UpstreamAssetURL))
	targetMsgID := strings.TrimSpace(target.UpstreamMsgID)
	if targetNormPath != "" || targetMsgID != "" {
		// 辅助函数：收集指定 presentation 所属轮次的完整上下文文本（紧邻前置用户消息 + 同轮助手文本 + presentation 文本）
		collectTurnContext := func(pr museProtoPresentation) (prevUser *museProtoMessage, turnText string) {
			var parts []string
			if pr.FallbackText != "" {
				parts = append(parts, pr.FallbackText)
			}
			if pr.MsgID != "" && msgTextByID[pr.MsgID] != "" {
				parts = append(parts, msgTextByID[pr.MsgID])
			}
			for _, v := range pr.Videos {
				parts = append(parts, v.Path, v.Label)
			}
			// 查找紧邻前置用户消息（优先 reply_to，其次同 session 最大 seq < pr.Seq）
			if pr.ReplyToMsgID != "" {
				for i := range sortedMsgs {
					if sortedMsgs[i].MsgID == pr.ReplyToMsgID && normalizeMuseProtoRole(sortedMsgs[i].Role, sortedMsgs[i].EventName) == "user" {
						cp := sortedMsgs[i]
						prevUser = &cp
						break
					}
				}
			}
			if prevUser == nil && pr.Seq > 0 {
				for i := len(sortedMsgs) - 1; i >= 0; i-- {
					m := sortedMsgs[i]
					if m.Seq > 0 && m.Seq < pr.Seq && sessionsCompatible(m.SessionID, pr.SessionID) && normalizeMuseProtoRole(m.Role, m.EventName) == "user" {
						cp := m
						prevUser = &cp
						break
					}
				}
			}
			if prevUser != nil {
				parts = append(parts, prevUser.Text)
				// 同轮次内其他助手消息（位于 prevUser.Seq 与下一个 user 之间）
				nextU := int64(math.MaxInt64)
				for _, m := range sortedMsgs {
					if m.Seq > prevUser.Seq && sessionsCompatible(m.SessionID, pr.SessionID) && normalizeMuseProtoRole(m.Role, m.EventName) == "user" {
						nextU = m.Seq
						break
					}
				}
				for _, m := range sortedMsgs {
					if m.Seq > prevUser.Seq && m.Seq < nextU && sessionsCompatible(m.SessionID, pr.SessionID) && normalizeMuseProtoRole(m.Role, m.EventName) != "user" {
						if m.Text != "" {
							parts = append(parts, m.Text)
						}
					}
				}
			}
			return prevUser, strings.Join(parts, "\n")
		}

		for i := len(st.Presentations) - 1; i >= 0; i-- {
			pr := st.Presentations[i]
			if !sessionsCompatible(pr.SessionID, target.UpstreamSessionID) {
				continue
			}
			for _, v := range pr.Videos {
				normCandPath := strings.ToLower(normalizeMuseWorkspacePath(v.Path, v.OriginalURL))
				pathMatch := targetNormPath != "" && normCandPath == targetNormPath
				msgMatch := targetMsgID != "" && pr.MsgID == targetMsgID
				if !pathMatch && !msgMatch {
					continue
				}
				if isMuseAssetIgnored(opts.IgnoredAssetKeys, pr.SessionID, pr.MsgID, pr.Seq, v.Path, v.OriginalURL) {
					continue
				}

				prevUser, turnText := collectTurnContext(pr)
				upperTurn := strings.ToUpper(turnText)

				// 严格校验 saved_meta 是否属于当前任务：
				if vid != "" {
					// 只要任务带有 VID，saved_meta 所属轮次必须显式包含该 VID 且不得含异片 VID，否则判定为历史污染元数据！
					if hasForeignVidInText(upperTurn, vid) || !strings.Contains(upperTurn, vid) {
						savedMetaRejected = true
						continue
					}
				} else {
					// 历史无 VID 任务：不得命中带任意 VID 的其他任务轮次，且有 Prompt 时需与前置用户消息一致
					if hasForeignVidInText(upperTurn, "") {
						savedMetaRejected = true
						continue
					}
					if strings.TrimSpace(opts.Prompt) != "" && prevUser != nil && !promptMatchesMuseTurn(opts.Prompt, turnText) {
						savedMetaRejected = true
						continue
					}
				}

				return buildMatch("tier0_saved_meta", "presentation", pr.MsgID, pr.Seq, pr.SessionID, v.Path, v.Label, v.OriginalURL, v.ByteLen, vid != "", 0, pr.SessionID)
			}
		}
	}

	// ── Legacy Rescue Fallback（仅当无 VID 的老任务时允许按完整提示词/前缀匹配对应轮次）──
	if vid == "" {
		prefix := strings.TrimSpace(opts.PromptPrefix)
		if prefix == "" && strings.TrimSpace(opts.Prompt) != "" {
			r := []rune(strings.TrimSpace(opts.Prompt))
			prefix = string(r[:min(14, len(r))])
		}
		if len([]rune(prefix)) >= 6 {
			hitIdx := -1
			for i := len(sortedMsgs) - 1; i >= 0; i-- {
				m := sortedMsgs[i]
				if normalizeMuseProtoRole(m.Role, m.EventName) != "user" {
					continue
				}
				// 跳过带 VID-* 的现代任务，避免老任务模糊前缀串到新任务
				if hasForeignVidInText(m.Text, "") {
					continue
				}
				if strings.Contains(m.Text, prefix) || (strings.TrimSpace(opts.Prompt) != "" && promptMatchesMuseTurn(opts.Prompt, m.Text)) {
					hitIdx = i
					break
				}
			}
			if hitIdx >= 0 && sortedMsgs[hitIdx].Seq > 0 {
				hit := sortedMsgs[hitIdx]
				nextUserSeq := int64(math.MaxInt64)
				for i := hitIdx + 1; i < len(sortedMsgs); i++ {
					m := sortedMsgs[i]
					if m.Seq > hit.Seq && sessionsCompatible(m.SessionID, hit.SessionID) && normalizeMuseProtoRole(m.Role, m.EventName) == "user" {
						nextUserSeq = m.Seq
						break
					}
				}
				var presCand []museProtoPresentation
				for _, pr := range st.Presentations {
					if len(pr.Videos) == 0 || pr.Seq <= hit.Seq || pr.Seq >= nextUserSeq {
						continue
					}
					if !sessionsCompatible(pr.SessionID, hit.SessionID) {
						continue
					}
					if hasForeignVidInText(pr.FallbackText+" "+pr.Videos[0].Path, "") {
						continue
					}
					presCand = append(presCand, pr)
				}
				sort.SliceStable(presCand, func(i, j int) bool { return presCand[i].Seq > presCand[j].Seq })
				if len(presCand) > 0 {
					pr := presCand[0]
					v := pr.Videos[0]
					return buildMatch("tier2_legacy_prompt_presentation", "presentation", pr.MsgID, pr.Seq, pr.SessionID, v.Path, v.Label, v.OriginalURL, v.ByteLen, false, hit.Seq, hit.SessionID)
				}
			}
		}
	}

	out := baseRes()
	out.SavedMetaRejected = savedMetaRejected
	if savedMetaRejected {
		out.Reason = "saved_meta_mismatch"
	} else {
		out.Reason = "not_found"
	}
	return out
}

// resolveMuseProtoVideo 兼容调用入口（默认按严格 rescue 模式解析）。
func resolveMuseProtoVideo(ctx context.Context, meta MuseUpstreamMeta, promptPrefix string) (*museProtoMatchResult, error) {
	return resolveMuseProtoVideoWithOpts(ctx, meta, museProtoMatchOpts{
		Mode:         "rescue",
		PromptPrefix: promptPrefix,
	}, nil)
}

// resolveMuseProtoVideoWithOpts 从浏览器协议状态与可选 Noise-XX chat.history 权威消息中按确定性规则匹配视频资产。
func resolveMuseProtoVideoWithOpts(ctx context.Context, meta MuseUpstreamMeta, opts museProtoMatchOpts, extraHistory []MuseChatMessage) (*museProtoMatchResult, error) {
	snap, err := readMuseProtoState(ctx)
	if err != nil {
		return nil, err
	}
	if len(extraHistory) > 0 {
		mergeChatHistoryIntoProtoState(&snap, extraHistory)
	}
	return matchMuseProtoState(snap, meta, opts), nil
}

// scrollToMuseProtoHint 将包含 VID / 文件名 / 提示词前缀的历史消息滚动至视口，触发懒加载视频水合 Blob
func scrollToMuseProtoHint(ctx context.Context, meta MuseUpstreamMeta, promptPrefix string) {
	hints := make([]string, 0, 4)
	if v := strings.TrimSpace(meta.VidID); v != "" {
		hints = append(hints, v)
	}
	if meta.UpstreamAssetPath != "" {
		parts := strings.Split(meta.UpstreamAssetPath, "/")
		if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
			hints = append(hints, last)
		}
	}
	if p := strings.TrimSpace(promptPrefix); p != "" {
		hints = append(hints, p)
	}
	hintsJSON, _ := json.Marshal(hints)
	js := fmt.Sprintf(`(() => {
		const hints = %s;
		for (const h of hints) {
			if (!h) continue;
			const nodes = Array.from(document.querySelectorAll('p, span, div')).filter(el => {
				if (el.closest('aside') || el.tagName === 'TEXTAREA' || el.closest('textarea')) return false;
				const t = (el.innerText || '').trim();
				return t.includes(h) && t.length < 2000 && !Array.from(el.children).some(c => (c.innerText || '').includes(h));
			});
			if (nodes.length > 0) {
				try { nodes[nodes.length - 1].scrollIntoView({ block: 'center' }); } catch (_) {}
				return true;
			}
		}
		return false;
	})()`, string(hintsJSON))
	_, _ = chromedp.Run(ctx, chromedp.Evaluate[bool](js))
}

// extractMuseVideoBase64 优先直接读取缓存的 Blob 对象（免疫 revokeObjectURL 与 CORS），否则回退 fetch(targetURL)
func extractMuseVideoBase64(ctx context.Context, targetURL string, expectedBytes int64) (string, error) {
	js := fmt.Sprintf(`(() => {
		const target = %q;
		const exp = %d;
		if (typeof window.__museReadVideoDataURL === 'function') {
			return window.__museReadVideoDataURL(target, exp);
		}
		if (!target) return Promise.resolve('ERR:empty_target_url');
		return fetch(target).then(r => r.blob()).then(b => {
			if (b.size < 100000) return 'too_small:' + b.size;
			return new Promise((resolve) => {
				const reader = new FileReader();
				reader.onloadend = () => resolve(reader.result || 'ERR:empty_reader');
				reader.onerror = () => resolve('ERR:reader_error');
				reader.readAsDataURL(b);
			});
		}).catch(e => 'ERR:fetch_' + (e && e.message ? e.message : String(e)));
	})()`, targetURL, expectedBytes)
	return chromedp.Run(ctx, chromedp.Evaluate[string](js, chromedp.EvalAwaitPromise))
}

// extractMuseVideoViaNoiseFS 通过浏览器内 Noise-XX 网关 (fs.raw / /fs/read) 或同源凭证 fetch 从沙箱直接拉取完整视频 DataURL。
func extractMuseVideoViaNoiseFS(ctx context.Context, assetPath, originalURL string, expectedBytes int64) (string, error) {
	normPath := normalizeMuseWorkspacePath(assetPath, originalURL)
	js := fmt.Sprintf(`(async () => {
		const origUrl = %q;
		const normPath = %q;
		const expBytes = %d;

		const blobToDataURL = (blob) => new Promise((resolve) => {
			if (!blob || blob.size < 10000) return resolve('ERR:too_small:' + (blob ? blob.size : 0));
			if (expBytes > 0 && blob.size < expBytes) {
				return resolve('incomplete_blob:' + blob.size + ':' + expBytes);
			}
			const reader = new FileReader();
			reader.onloadend = () => resolve(reader.result || 'ERR:empty_reader');
			reader.onerror = () => resolve('ERR:reader_error');
			reader.readAsDataURL(blob);
		});

		const rt = globalThis.__hatchEarlyGatewayRuntimeState && globalThis.__hatchEarlyGatewayRuntimeState.activeRuntime;
		const snap = rt && typeof rt.getSnapshot === 'function' ? rt.getSnapshot() : null;
		if (snap && typeof snap.sendRequest === 'function' && normPath) {
			try {
				if (!snap.isReady && typeof snap.ensureLiveConnection === 'function') {
					await snap.ensureLiveConnection();
				}
				const blob = await snap.sendRequest('fs.raw', { path: normPath });
				if (blob instanceof Blob && blob.size > 10000) {
					const typed = blob.type && blob.type.startsWith('video/') ? blob : new Blob([blob], { type: 'video/mp4' });
					const res = await blobToDataURL(typed);
					if (typeof res === 'string' && res.startsWith('data:')) return res;
				}
			} catch (_) {}

			try {
				const chunks = [];
				let offset = 0;
				let eof = false;
				while (!eof && offset < 128 * 1024 * 1024) {
					const part = await snap.sendRequest('/fs/read', { path: normPath, offset, len: 1048576 });
					if (!part || !part.data_base64) break;
					const binStr = atob(part.data_base64);
					const bytes = new Uint8Array(binStr.length);
					for (let i = 0; i < binStr.length; i++) bytes[i] = binStr.charCodeAt(i);
					chunks.push(bytes);
					offset += bytes.length;
					eof = Boolean(part.eof) || bytes.length === 0;
				}
				if (chunks.length > 0) {
					const res = await blobToDataURL(new Blob(chunks, { type: 'video/mp4' }));
					if (typeof res === 'string' && res.startsWith('data:')) return res;
				}
			} catch (_) {}
		}

		if (origUrl) {
			try {
				const r = await fetch(origUrl, { credentials: 'include' });
				if (r.ok) {
					return await blobToDataURL(await r.blob());
				}
				return 'ERR:http_' + r.status;
			} catch (e) {
				return 'ERR:fetch_' + (e && e.message ? e.message : String(e));
			}
		}
		return 'ERR:no_source';
	})()`, strings.TrimSpace(originalURL), normPath, expectedBytes)
	return chromedp.Run(ctx, chromedp.Evaluate[string](js, chromedp.EvalAwaitPromise))
}

func toMuseUpstreamMeta(res *museProtoMatchResult, vidID, accountEmail string) MuseUpstreamMeta {
	out := MuseUpstreamMeta{
		VidID:        vidID,
		AccountEmail: accountEmail,
	}
	if res == nil || res.Asset == nil {
		return out
	}
	out.UpstreamSessionID = res.Asset.SessionID
	out.UpstreamMsgID = res.Asset.MsgID
	out.UpstreamSeq = res.Asset.Seq
	out.UpstreamAssetPath = res.Asset.Path
	out.UpstreamAssetURL = res.Asset.OriginalURL
	out.ExpectedBytes = res.Asset.ByteLen
	extra, _ := json.Marshal(map[string]any{
		"match_tier": res.Tier,
		"source":     res.Asset.Source,
		"label":      res.Asset.Label,
	})
	out.UpstreamMeta = string(extra)
	return out
}
