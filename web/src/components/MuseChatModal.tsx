import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  Anchor,
  Check,
  CheckCircle2,
  ChevronUp,
  Clapperboard,
  Download,
  Eye,
  Film,
  History,
  Loader2,
  MessageSquare,
  RefreshCw,
  Send,
  Sparkles,
  X,
} from "lucide-react";
import {
  AccountView,
  MuseAnchorContextResponse,
  MuseChatConfirmResponse,
  MuseChatMessage,
  MuseChatSendTask,
  MuseChatSession,
  MuseChatVideo,
  VideoTask,
  closeMuseChatSession,
  confirmMuseChat,
  fetchAccounts,
  fetchMuseChatAnchorContext,
  fetchMuseChatMessages,
  getMuseChatTask,
  materializeMuseChatVideo,
  sendMuseChatMessage,
} from "../api/client";

interface MuseChatModalProps {
  account?: AccountView | null;
  anchorTask?: VideoTask | null;
  accounts?: AccountView[];
  onClose: () => void;
  onConfirmed?: (res: MuseChatConfirmResponse, account: AccountView) => void;
}

interface AnchorVersionCandidate {
  key: string;
  versionLabel: string;
  messageId: string;
  seq: number;
  path?: string;
  originalUrl?: string;
  localUrl?: string;
  byteLen?: number;
  prompt?: string;
  vidId?: string;
  belongsToActiveSession: boolean;
}

function isMuseAccountUsable(acc?: AccountView | null): acc is AccountView {
  if (!acc) return false;
  return acc.status === "active" || acc.status === "standby";
}

function matchMethodLabel(method?: string): string {
  switch (method) {
    case "asset_path":
      return "文件路径精准锚定";
    case "seq":
      return "消息序号精准锚定";
    case "msg_id":
      return "消息 ID 精准锚定";
    case "vid_id":
      return "VID 标识锚定";
    case "fuzzy_prompt_time":
      return "老数据 Prompt + 时间智能匹配";
    case "fallback_latest":
      return "未命中精确锚点，展示最新会话";
    default:
      return "锚点聚焦";
  }
}

function normalizeVideoKey(v: MuseChatVideo): string {
  const raw = (v.path || v.original_url || v.local_url || v.storage_url || v.label || "").trim();
  return raw.replace(/^sandbox:\/\//, "").replace(/^\/+/, "");
}

function getVideoPlayableURL(v?: MuseChatVideo | null): string {
  if (!v) return "";
  return (v.local_url || v.storage_url || "").trim();
}

function getVideoSourceBadge(
  v?: MuseChatVideo | null
): { label: string; className: string } | null {
  if (!v) return null;
  const playable = getVideoPlayableURL(v);
  if (!playable) return null;
  const src = (v.source || "").toLowerCase();
  if (src === "local") {
    return {
      label: "本地缓存",
      className:
        "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border-emerald-500/30",
    };
  }
  if (src === "qiniu") {
    return {
      label: "七牛云",
      className:
        "bg-sky-500/15 text-sky-700 dark:text-sky-300 border-sky-500/30",
    };
  }
  if (src === "muse") {
    return {
      label: "Muse",
      className:
        "bg-violet-500/15 text-violet-700 dark:text-violet-300 border-violet-500/30",
    };
  }
  if (playable.startsWith("/v1/videos/files/")) {
    return {
      label: "本地缓存",
      className:
        "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 border-emerald-500/30",
    };
  }
  if (v.storage_url) {
    return {
      label: "七牛云",
      className:
        "bg-sky-500/15 text-sky-700 dark:text-sky-300 border-sky-500/30",
    };
  }
  return null;
}

function formatBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return "";
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${bytes} B`;
}

function formatMessageTime(ms?: number): string {
  if (!ms || ms <= 0) return "";
  try {
    return new Date(ms).toLocaleString("zh-CN", {
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
  } catch {
    return "";
  }
}

function mergeMessagesUnique(
  existing: MuseChatMessage[],
  incoming: MuseChatMessage[]
): MuseChatMessage[] {
  const map = new Map<string, MuseChatMessage>();
  const keyOf = (m: MuseChatMessage) =>
    m.seq > 0 ? `seq:${m.seq}:${m.message_id}` : `id:${m.message_id}:${m.text}`;
  for (const m of existing) {
    map.set(keyOf(m), m);
  }
  for (const m of incoming) {
    map.set(keyOf(m), m);
  }
  return Array.from(map.values()).sort((a, b) => {
    if (a.seq !== b.seq) return a.seq - b.seq;
    return (a.created_at_ms || 0) - (b.created_at_ms || 0);
  });
}

export const MuseChatModal: React.FC<MuseChatModalProps> = ({
  account: initialAccount,
  anchorTask,
  accounts: providedAccounts,
  onClose,
  onConfirmed,
}) => {
  const isAnchorMode = Boolean(anchorTask);

  const [museAccounts, setMuseAccounts] = useState<AccountView[]>(providedAccounts || []);
  const [accountsLoaded, setAccountsLoaded] = useState<boolean>(
    Boolean(providedAccounts && providedAccounts.length > 0) || !anchorTask
  );

  // 解析原账号状态与跨账号兜底选择（情形 B）
  const origMatchedAccount = useMemo(() => {
    if (!anchorTask) return initialAccount || null;
    const target = (anchorTask.account_email || "").trim().toLowerCase();
    if (target) {
      const found = museAccounts.find(
        (a) =>
          (a.email && a.email.toLowerCase() === target) ||
          a.id.toLowerCase() === target
      );
      if (found) return found;
    }
    if (initialAccount) return initialAccount;
    return null;
  }, [anchorTask, initialAccount, museAccounts]);

  const activeFallbackAccounts = useMemo(
    () => museAccounts.filter((a) => isMuseAccountUsable(a)),
    [museAccounts]
  );

  const origAccountUnavailable = useMemo(() => {
    if (!anchorTask) return false;
    if (!accountsLoaded) return false;
    return !isMuseAccountUsable(origMatchedAccount);
  }, [anchorTask, accountsLoaded, origMatchedAccount]);

  const [fallbackAccountId, setFallbackAccountId] = useState<string>("");

  useEffect(() => {
    if (!origAccountUnavailable) return;
    if (
      fallbackAccountId &&
      activeFallbackAccounts.some((a) => a.id === fallbackAccountId)
    ) {
      return;
    }
    if (activeFallbackAccounts.length > 0) {
      setFallbackAccountId(activeFallbackAccounts[0].id);
    } else {
      setFallbackAccountId("");
    }
  }, [origAccountUnavailable, activeFallbackAccounts, fallbackAccountId]);

  const activeAccount: AccountView | null = useMemo(() => {
    if (!anchorTask) return initialAccount || null;
    if (!origAccountUnavailable && origMatchedAccount) {
      return origMatchedAccount;
    }
    if (fallbackAccountId) {
      return (
        activeFallbackAccounts.find((a) => a.id === fallbackAccountId) ||
        activeFallbackAccounts[0] ||
        null
      );
    }
    return activeFallbackAccounts[0] || origMatchedAccount || initialAccount || null;
  }, [
    anchorTask,
    initialAccount,
    origAccountUnavailable,
    origMatchedAccount,
    fallbackAccountId,
    activeFallbackAccounts,
  ]);

  const accountId = activeAccount?.id || "";

  useEffect(() => {
    if (providedAccounts && providedAccounts.length > 0) {
      setMuseAccounts(providedAccounts);
      setAccountsLoaded(true);
      return;
    }
    if (!anchorTask) return;
    let cancelled = false;
    void fetchAccounts("meta_muse")
      .then((res) => {
        if (!cancelled) {
          setMuseAccounts(res.accounts || []);
          setAccountsLoaded(true);
        }
      })
      .catch(() => {
        if (!cancelled) {
          setAccountsLoaded(true);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [anchorTask, providedAccounts]);

  const [contextMode, setContextMode] = useState<"anchor" | "full">(
    anchorTask ? "anchor" : "full"
  );
  const [afterLimit, setAfterLimit] = useState<number>(6);
  const [anchorMeta, setAnchorMeta] = useState<MuseAnchorContextResponse | null>(null);

  const initialCandidate = useMemo<AnchorVersionCandidate | null>(() => {
    if (!anchorTask) return null;
    const rev = anchorTask.revision && anchorTask.revision > 1 ? anchorTask.revision : 1;
    return {
      key: `orig:${anchorTask.task_id}`,
      versionLabel: rev > 1 ? `基准版 v${rev}` : "原片 v1",
      messageId: anchorTask.upstream_msg_id || "",
      seq: anchorTask.upstream_seq || 0,
      path: anchorTask.upstream_asset_path,
      originalUrl: anchorTask.upstream_asset_url,
      localUrl: anchorTask.local_url || anchorTask.storage_url || anchorTask.video_url,
      byteLen: anchorTask.expected_bytes,
      prompt: anchorTask.prompt,
      vidId: anchorTask.vid_id,
      belongsToActiveSession: !origAccountUnavailable,
    };
  }, [anchorTask, origAccountUnavailable]);

  const [anchorCandidates, setAnchorCandidates] = useState<AnchorVersionCandidate[]>(() =>
    initialCandidate ? [initialCandidate] : []
  );
  const [activeAnchorKey, setActiveAnchorKey] = useState<string>(
    initialCandidate ? initialCandidate.key : ""
  );

  useEffect(() => {
    if (!initialCandidate) return;
    setAnchorCandidates((prev) => {
      const existingIdx = prev.findIndex((c) => c.key === initialCandidate.key);
      if (existingIdx >= 0) {
        const next = [...prev];
        next[existingIdx] = {
          ...next[existingIdx],
          belongsToActiveSession: !origAccountUnavailable,
        };
        return next;
      }
      return [initialCandidate, ...prev];
    });
  }, [initialCandidate, origAccountUnavailable]);

  const activeAnchor = useMemo(() => {
    if (anchorCandidates.length === 0) return null;
    return (
      anchorCandidates.find((c) => c.key === activeAnchorKey) ||
      anchorCandidates[anchorCandidates.length - 1]
    );
  }, [anchorCandidates, activeAnchorKey]);

  const [sessions, setSessions] = useState<MuseChatSession[]>([]);
  const [selectedSessionId, setSelectedSessionId] = useState<string>(
    anchorTask?.upstream_session_id || ""
  );
  const [limitInput, setLimitInput] = useState<number>(20);
  const [messages, setMessages] = useState<MuseChatMessage[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [nextCursor, setNextCursor] = useState<number>(0);

  const [loadingMessages, setLoadingMessages] = useState(false);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [statusNotice, setStatusNotice] = useState<string | null>(null);

  const [promptInput, setPromptInput] = useState("");
  const [duration, setDuration] = useState<number>(anchorTask?.duration || 0);
  const [aspectRatio, setAspectRatio] = useState<string>(anchorTask?.aspect_ratio || "");
  const [resolution, setResolution] = useState<string>(anchorTask?.resolution || "");

  const [activeTask, setActiveTask] = useState<MuseChatSendTask | null>(null);
  const [sending, setSending] = useState(false);
  const [materializingKey, setMaterializingKey] = useState<string | null>(null);
  const [selectedVideo, setSelectedVideo] = useState<{
    messageId: string;
    seq?: number;
    video: MuseChatVideo;
  } | null>(() =>
    anchorTask && (anchorTask.local_url || anchorTask.storage_url || anchorTask.video_url)
      ? {
          messageId: anchorTask.upstream_msg_id || "",
          seq: anchorTask.upstream_seq || 0,
          video: {
            label: anchorTask.vid_id || "原片",
            path: anchorTask.upstream_asset_path,
            original_url: anchorTask.upstream_asset_url,
            local_url: anchorTask.local_url || anchorTask.storage_url || anchorTask.video_url,
            storage_url: anchorTask.storage_url,
            task_id: anchorTask.task_id,
            source: anchorTask.local_url ? "local" : anchorTask.storage_url ? "qiniu" : undefined,
            byte_len: anchorTask.expected_bytes,
          },
        }
      : null
  );
  const [confirming, setConfirming] = useState(false);
  const [closingSession, setClosingSession] = useState(false);

  const messagesEndRef = useRef<HTMLDivElement | null>(null);
  const pollTimerRef = useRef<number | null>(null);

  const stopPolling = useCallback(() => {
    if (pollTimerRef.current !== null) {
      window.clearInterval(pollTimerRef.current);
      pollTimerRef.current = null;
    }
  }, []);

  useEffect(() => {
    return () => stopPolling();
  }, [stopPolling]);

  const applySelectedLatestVideo = useCallback((msgs: MuseChatMessage[]) => {
    for (let i = msgs.length - 1; i >= 0; i--) {
      const m = msgs[i];
      if (m.videos && m.videos.length > 0) {
        const preferred =
          m.videos.find((v) => Boolean(getVideoPlayableURL(v))) || m.videos[m.videos.length - 1];
        setSelectedVideo({ messageId: m.message_id, seq: m.seq, video: preferred });
        return;
      }
    }
  }, []);

  const loadAnchorContext = useCallback(
    async (opts?: { sessionId?: string; afterLim?: number; targetAccountId?: string }) => {
      const targetAcc = opts?.targetAccountId ?? accountId;
      if (!targetAcc || !anchorTask) return;
      const targetAfter = Math.max(1, Math.min(50, opts?.afterLim ?? afterLimit));
      const targetSession =
        opts?.sessionId !== undefined ? opts.sessionId : selectedSessionId;
      setLoadingMessages(true);
      setErrorMsg(null);
      try {
        const res = await fetchMuseChatAnchorContext(targetAcc, {
          videoTaskId: anchorTask.task_id,
          sessionId: targetSession || anchorTask.upstream_session_id || undefined,
          vidId: anchorTask.vid_id,
          anchorMsgId: anchorTask.upstream_msg_id,
          anchorSeq: anchorTask.upstream_seq,
          anchorAssetPath: anchorTask.upstream_asset_path,
          anchorAssetUrl: anchorTask.upstream_asset_url,
          anchorPrompt: anchorTask.prompt,
          beforeCount: 1,
          afterLimit: targetAfter,
          includeSessions: true,
        });
        setAnchorMeta(res);
        if (Array.isArray(res.sessions) && res.sessions.length > 0) {
          setSessions(res.sessions);
        }
        if (res.session_id) {
          setSelectedSessionId(res.session_id);
        }
        setMessages(res.messages || []);
        setHasMore(res.has_more_before);
        setNextCursor(
          res.messages && res.messages.length > 0 ? res.messages[0].seq || 0 : 0
        );

        // 若服务端（含情形 A 模糊匹配）解析出更完整的锚点元数据，同步补齐到原片候选条目
        if (res.anchor_found) {
          setAnchorCandidates((prev) =>
            prev.map((c) => {
              if (c.key !== `orig:${anchorTask.task_id}`) return c;
              return {
                ...c,
                messageId: c.messageId || res.anchor_message_id || "",
                seq: c.seq || res.anchor_seq || 0,
                path: c.path || res.anchor_video?.path,
                originalUrl: c.originalUrl || res.anchor_video?.original_url,
                localUrl: c.localUrl || res.anchor_video?.local_url,
                byteLen: c.byteLen || res.anchor_video?.byte_len,
              };
            })
          );
          if (res.anchor_video && (!selectedVideo || !selectedVideo.video.path)) {
            setSelectedVideo((prev) => ({
              messageId: res.anchor_message_id || prev?.messageId || "",
              seq: res.anchor_seq || prev?.seq,
              video: {
                ...prev?.video,
                ...res.anchor_video,
                local_url: res.anchor_video?.local_url || prev?.video.local_url,
              },
            }));
          }
        }

        setStatusNotice(
          `已加载锚点上下文共 ${(res.messages || []).length} 条消息（${matchMethodLabel(res.match_method)}${
            res.filtered_noise_count > 0
              ? `，已过滤 ${res.filtered_noise_count} 条无关短片噪音`
              : ""
          }）`
        );
      } catch (e: any) {
        setErrorMsg(e?.message || "拉取 Muse 锚点上下文失败");
      } finally {
        setLoadingMessages(false);
      }
    },
    [accountId, anchorTask, afterLimit, selectedSessionId, selectedVideo]
  );

  const loadMessages = useCallback(
    async (opts?: {
      sessionId?: string;
      limit?: number;
      includeSessions?: boolean;
      targetAccountId?: string;
    }) => {
      const targetAcc = opts?.targetAccountId ?? accountId;
      if (!targetAcc) return;
      const targetLimit = Math.max(1, Math.min(200, opts?.limit ?? limitInput));
      const targetSession =
        opts?.sessionId !== undefined ? opts.sessionId : selectedSessionId;
      setLoadingMessages(true);
      setErrorMsg(null);
      try {
        const res = await fetchMuseChatMessages(targetAcc, {
          sessionId: targetSession || undefined,
          limit: targetLimit,
          includeSessions: opts?.includeSessions ?? true,
        });
        if (Array.isArray(res.sessions) && res.sessions.length > 0) {
          setSessions(res.sessions);
        }
        if (res.session_id) {
          setSelectedSessionId(res.session_id);
        }
        setMessages(res.messages || []);
        setHasMore(Boolean(res.has_more));
        setNextCursor(res.next_cursor || 0);
        setStatusNotice(
          `已拉取最近 ${(res.messages || []).length} 条完整会话消息${res.has_more ? "（仍有更早历史可加载）" : ""}`
        );
        if (!selectedVideo && res.messages && res.messages.length > 0) {
          applySelectedLatestVideo(res.messages);
        }
        window.setTimeout(() => {
          messagesEndRef.current?.scrollIntoView({ behavior: "smooth" });
        }, 60);
      } catch (e: any) {
        setErrorMsg(e?.message || "拉取 Muse Chat 消息失败");
      } finally {
        setLoadingMessages(false);
      }
    },
    [accountId, limitInput, selectedSessionId, selectedVideo, applySelectedLatestVideo]
  );

  useEffect(() => {
    if (!accountsLoaded) return;
    if (!accountId) return;
    if (anchorTask && !origAccountUnavailable && contextMode === "anchor") {
      void loadAnchorContext({ targetAccountId: accountId });
    } else if (anchorTask && origAccountUnavailable) {
      // 情形 B：跨账号兜底模式下加载新选定活跃账号的会话列表，不强行拉取原账号历史
      setMessages([]);
      setAnchorMeta(null);
      setSelectedSessionId("");
      setStatusNotice(
        `已切换至活跃账号 ${activeAccount?.email || activeAccount?.id}，可直接输入微调指令（发送时将自动附带本地原片作为参考素材）`
      );
      void loadMessages({ sessionId: "", limit: 10, includeSessions: true, targetAccountId: accountId });
    } else {
      void loadMessages({ sessionId: selectedSessionId || "", limit: 20, includeSessions: true, targetAccountId: accountId });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [accountId, accountsLoaded, origAccountUnavailable]);

  const handleLoadOlder = async () => {
    if (!accountId || !hasMore || nextCursor <= 0 || loadingOlder) return;
    setLoadingOlder(true);
    setErrorMsg(null);
    try {
      const res = await fetchMuseChatMessages(accountId, {
        sessionId: selectedSessionId || undefined,
        limit: Math.max(1, Math.min(200, limitInput)),
        beforeSeq: nextCursor,
        includeSessions: false,
      });
      setMessages((prev) => mergeMessagesUnique(res.messages || [], prev));
      setHasMore(Boolean(res.has_more));
      setNextCursor(res.next_cursor || 0);
    } catch (e: any) {
      setErrorMsg(e?.message || "加载更早历史消息失败");
    } finally {
      setLoadingOlder(false);
    }
  };

  const handleMaterializeVideo = async (messageId: string, seq: number | undefined, video: MuseChatVideo) => {
    if (!accountId) return;
    const key = normalizeVideoKey(video);
    setMaterializingKey(key);
    setErrorMsg(null);
    try {
      const res = await materializeMuseChatVideo(accountId, video, "meta_muse", {
        messageId,
        anchorTaskId: anchorTask?.task_id,
      });
      const updated = res.video;
      const updatedPlayable = getVideoPlayableURL(updated);
      setMessages((prev) =>
        prev.map((m) => {
          if (!m.videos || m.videos.length === 0) return m;
          return {
            ...m,
            videos: m.videos.map((v) =>
              normalizeVideoKey(v) === key ? { ...v, ...updated } : v
            ),
          };
        })
      );
      setSelectedVideo({ messageId, seq, video: updated });
      setAnchorCandidates((prev) =>
        prev.map((c) =>
          normalizeVideoKey({ path: c.path, original_url: c.originalUrl, local_url: c.localUrl }) === key
            ? { ...c, localUrl: updatedPlayable || c.localUrl, byteLen: updated.byte_len || c.byteLen }
            : c
        )
      );
    } catch (e: any) {
      setErrorMsg(e?.message || "加载视频预览失败");
    } finally {
      setMaterializingKey(null);
    }
  };

  const handleSelectAnchorCandidate = (cand: AnchorVersionCandidate) => {
    setActiveAnchorKey(cand.key);
    if (cand.localUrl || cand.path || cand.originalUrl) {
      setSelectedVideo({
        messageId: cand.messageId,
        seq: cand.seq,
        video: {
          label: cand.versionLabel,
          path: cand.path,
          original_url: cand.originalUrl,
          local_url: cand.localUrl,
          byte_len: cand.byteLen,
        },
      });
    }
  };

  const handleSendFollowup = async () => {
    const trimmed = promptInput.trim();
    if (!trimmed || sending || !accountId) return;
    setSending(true);
    setErrorMsg(null);
    setStatusNotice("正在发送调整指令到 Muse Chat...");
    stopPolling();

    const useCrossAccountMedia =
      Boolean(anchorTask) &&
      origAccountUnavailable &&
      (!activeAnchor || !activeAnchor.belongsToActiveSession);
    const refVideoUrl = useCrossAccountMedia
      ? activeAnchor?.localUrl || anchorTask?.local_url || anchorTask?.video_url
      : undefined;
    const refImageUrl = useCrossAccountMedia ? anchorTask?.image_url : undefined;

    try {
      const res = await sendMuseChatMessage(accountId, {
        session_id: selectedSessionId || undefined,
        prompt: trimmed,
        duration: duration > 0 ? duration : undefined,
        aspect_ratio: aspectRatio || undefined,
        resolution: resolution || undefined,
        video_url: refVideoUrl,
        image_url: refImageUrl,
        anchor_video_path: activeAnchor?.path || anchorTask?.upstream_asset_path,
        anchor_video_label: activeAnchor?.versionLabel || anchorTask?.vid_id,
        anchor_message_id: activeAnchor?.messageId || anchorTask?.upstream_msg_id,
        anchor_seq: activeAnchor?.seq || anchorTask?.upstream_seq,
        anchor_prompt: activeAnchor?.prompt || anchorTask?.prompt,
        anchor_vid_id: activeAnchor?.vidId || anchorTask?.vid_id,
        parent_task_id: anchorTask?.task_id,
        cross_account_ref: useCrossAccountMedia || undefined,
      });
      const task = res.task;
      setActiveTask(task);
      setPromptInput("");

      pollTimerRef.current = window.setInterval(async () => {
        try {
          const poll = await getMuseChatTask(accountId, task.task_id);
          const cur = poll.task;
          setActiveTask(cur);
          if (cur.new_messages && cur.new_messages.length > 0) {
            setMessages((prev) => mergeMessagesUnique(prev, cur.new_messages || []));
            window.setTimeout(() => {
              messagesEndRef.current?.scrollIntoView({ behavior: "smooth" });
            }, 40);
          }
          if (cur.status === "SUCCEEDED") {
            stopPolling();
            setSending(false);
            setStatusNotice(
              cur.videos && cur.videos.length > 0
                ? `本轮调整已出片（新增 ${cur.videos.length} 个视频），已自动切换锚点至最新版，可继续微调或点击「完成调整并确定」`
                : "本轮交互已完成回复，可继续输入或确认完成"
            );
            if (cur.new_messages && cur.new_messages.length > 0) {
              applySelectedLatestVideo(cur.new_messages);
              // 自动将本轮新生成的视频加入锚点候选链并跟进最新版
              const newCandidates: AnchorVersionCandidate[] = [];
              for (const m of cur.new_messages) {
                if (!m.videos || m.videos.length === 0) continue;
                for (const v of m.videos) {
                  const vKey = normalizeVideoKey(v) || `${m.message_id}-${m.seq}`;
                  newCandidates.push({
                    key: `cand:${vKey}:${m.seq || m.message_id}`,
                    versionLabel: "",
                    messageId: m.message_id,
                    seq: m.seq,
                    path: v.path,
                    originalUrl: v.original_url,
                    localUrl: v.local_url,
                    byteLen: v.byte_len,
                    prompt: trimmed,
                    belongsToActiveSession: true,
                  });
                }
              }
              if (newCandidates.length > 0) {
                let lastKey = "";
                setAnchorCandidates((prev) => {
                  const existingKeys = new Set(prev.map((x) => x.key));
                  const next = [...prev];
                  for (const nc of newCandidates) {
                    if (!existingKeys.has(nc.key)) {
                      const roundIdx = next.length;
                      next.push({
                        ...nc,
                        versionLabel: `微调候选 #${roundIdx}`,
                      });
                    }
                    lastKey = nc.key;
                  }
                  return next;
                });
                if (lastKey) {
                  setActiveAnchorKey(lastKey);
                }
              }
            }
          } else if (cur.status === "FAILED") {
            stopPolling();
            setSending(false);
            setErrorMsg(cur.error || "Muse Chat 本轮交互失败");
          }
        } catch (pollErr: any) {
          stopPolling();
          setSending(false);
          setErrorMsg(pollErr?.message || "轮询交互任务状态失败");
        }
      }, 2000);
    } catch (e: any) {
      setSending(false);
      setErrorMsg(e?.message || "发送消息失败");
    }
  };

  const handleConfirm = async () => {
    if (confirming || !accountId || !activeAccount) return;
    setConfirming(true);
    setErrorMsg(null);
    const chosenVideo = selectedVideo?.video || (activeAnchor
      ? {
          label: activeAnchor.versionLabel,
          path: activeAnchor.path,
          original_url: activeAnchor.originalUrl,
          local_url: activeAnchor.localUrl,
          byte_len: activeAnchor.byteLen,
        }
      : undefined);
    const chosenMsgId = selectedVideo?.messageId || activeAnchor?.messageId;
    const chosenSeq = selectedVideo?.seq || activeAnchor?.seq;

    try {
      const res = await confirmMuseChat(accountId, {
        session_id: selectedSessionId || undefined,
        message_id: chosenMsgId,
        upstream_seq: chosenSeq,
        video_path: chosenVideo?.path,
        original_url: chosenVideo?.original_url,
        local_url: chosenVideo?.local_url,
        label: chosenVideo?.label,
        byte_len: chosenVideo?.byte_len,
        prompt:
          messages
            .slice()
            .reverse()
            .find((m) => m.role === "user")?.text ||
          activeAnchor?.prompt ||
          chosenVideo?.label ||
          anchorTask?.prompt,
        parent_task_id: anchorTask?.task_id,
        root_task_id: anchorTask?.root_task_id || anchorTask?.task_id,
        duration: duration > 0 ? duration : anchorTask?.duration,
        aspect_ratio: aspectRatio || anchorTask?.aspect_ratio,
        resolution: resolution || anchorTask?.resolution,
        image_url: anchorTask?.image_url,
        audio_url: anchorTask?.audio_url,
        close_session: true,
      });
      stopPolling();
      onConfirmed?.(res, activeAccount);
      onClose();
    } catch (e: any) {
      setErrorMsg(e?.message || "确认完成调整失败");
    } finally {
      setConfirming(false);
    }
  };

  const handleCloseAndRelease = async () => {
    if (closingSession) return;
    setClosingSession(true);
    stopPolling();
    try {
      if (accountId) {
        await closeMuseChatSession(accountId);
      }
    } catch {
      // 忽略释放过程中的非关键错误，确保用户可关闭面板
    } finally {
      setClosingSession(false);
      onClose();
    }
  };

  const displayIdentity = useMemo(() => {
    if (!activeAccount) return anchorTask?.account_email || "未选择可用账号";
    if (activeAccount.account_name) {
      return `${activeAccount.account_name} (${activeAccount.email || activeAccount.id})`;
    }
    return activeAccount.email || activeAccount.id;
  }, [activeAccount, anchorTask]);

  const activeSessionObj = useMemo(
    () => sessions.find((s) => s.session_id === selectedSessionId) || null,
    [sessions, selectedSessionId]
  );

  return (
    <div
      className="fixed inset-0 z-50 bg-black/60 backdrop-blur-xs flex items-center justify-center p-3 sm:p-5"
      onClick={() => !sending && !confirming && onClose()}
    >
      <div
        className="p-surface z-text rounded-2xl w-full max-w-4xl h-[90vh] flex flex-col shadow-2xl overflow-hidden text-xs border z-border"
        onClick={(e) => e.stopPropagation()}
      >
        {/* 顶部栏：账号信息 + 会话选择 + 消息条数控制 */}
        <div className="px-5 py-3.5 border-b z-border flex flex-col gap-3 shrink-0 bg-zinc-500/5">
          <div className="flex items-center justify-between gap-3">
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <Clapperboard size={15} className="text-blue-500 shrink-0" />
                <h3 className="text-sm font-semibold truncate">
                  {isAnchorMode
                    ? "Muse Chat 单条视频锚定微调"
                    : "Muse Chat 视频交互与多轮调整"}
                </h3>
                {activeAccount?.remark && (
                  <span className="px-2 py-0.5 rounded-full text-[10px] bg-blue-500/15 text-blue-600 dark:text-blue-400 font-medium">
                    {activeAccount.remark}
                  </span>
                )}
                {isAnchorMode && (
                  <span className="px-2 py-0.5 rounded-full text-[10px] bg-emerald-500/15 text-emerald-600 dark:text-emerald-400 font-medium">
                    {anchorTask?.revision && anchorTask.revision > 1
                      ? `基于 v${anchorTask.revision}`
                      : "原片 v1"}
                  </span>
                )}
              </div>
              <p className="text-[11px] z-text-muted mt-0.5 truncate font-mono-num">
                账号：{displayIdentity}
                {activeAccount?.proxy ? ` · 代理：${activeAccount.proxy}` : activeAccount ? " · 直连" : ""}
              </p>
            </div>
            <button
              type="button"
              onClick={onClose}
              disabled={confirming}
              className="p-1.5 rounded-lg z-ghost-btn cursor-pointer shrink-0"
              aria-label="关闭窗口"
            >
              <X size={15} />
            </button>
          </div>

          {/* 情形 B：原账号失效 / 禁用 / 不存在时的显式提示与跨账号切换栏 */}
          {isAnchorMode && origAccountUnavailable && (
            <div className="rounded-xl border border-amber-500/40 bg-amber-500/10 p-2.5 flex flex-col sm:flex-row sm:items-center justify-between gap-2">
              <div className="flex items-start gap-2 min-w-0">
                <AlertTriangle size={14} className="text-amber-500 shrink-0 mt-0.5" />
                <div className="text-[11px] leading-relaxed">
                  <div className="font-semibold text-amber-700 dark:text-amber-300">
                    原生成账号「{anchorTask?.account_email || "未知账号"}」当前不可用
                    {origMatchedAccount ? `（状态：${origMatchedAccount.status}）` : "（账号已移除或不存在）"}
                  </div>
                  <div className="z-text-sec">
                    请选择另一个活跃 Meta Muse 账号续调，发送指令时将自动附带该视频的本地原片
                    {anchorTask?.image_url ? "及首帧参考图" : ""}作为参考素材。
                  </div>
                </div>
              </div>
              <div className="flex items-center gap-1.5 shrink-0">
                <span className="text-[11px] z-text-sec shrink-0">续调账号：</span>
                {activeFallbackAccounts.length === 0 ? (
                  <span className="text-[11px] text-rose-500 font-medium">暂无可用活跃账号</span>
                ) : (
                  <select
                    value={fallbackAccountId}
                    disabled={loadingMessages || sending}
                    onChange={(e) => setFallbackAccountId(e.target.value)}
                    className="px-2.5 py-1.5 rounded-lg border border-amber-500/40 bg-background text-xs focus:outline-none max-w-[220px]"
                  >
                    {activeFallbackAccounts.map((acc) => (
                      <option key={acc.id} value={acc.id}>
                        {acc.account_name ? `${acc.account_name} (${acc.email || acc.id})` : acc.email || acc.id}
                      </option>
                    ))}
                  </select>
                )}
              </div>
            </div>
          )}

          {/* 固定「@本条视频」锚点徽章 + 视频预览 + 候选版本切换 */}
          {isAnchorMode && activeAnchor && (
            <div className="rounded-xl border border-blue-500/30 bg-blue-500/5 p-2.5 flex flex-col gap-2">
              <div className="flex items-center gap-3 min-w-0">
                {activeAnchor.localUrl ? (
                  <video
                    src={activeAnchor.localUrl}
                    muted
                    playsInline
                    preload="metadata"
                    className="w-24 h-14 rounded-lg object-cover bg-black shrink-0 border z-border"
                  />
                ) : (
                  <div className="w-24 h-14 rounded-lg bg-black/20 flex items-center justify-center shrink-0 border z-border">
                    <Film size={16} className="z-text-muted" />
                  </div>
                )}
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-blue-600 text-white text-[10px] font-semibold">
                      <Anchor size={10} />
                      @本条视频
                    </span>
                    <span className="px-2 py-0.5 rounded-full bg-emerald-500/15 text-emerald-700 dark:text-emerald-300 text-[10px] font-medium">
                      {activeAnchor.versionLabel}
                    </span>
                    {activeAnchor.seq > 0 && (
                      <span className="px-1.5 py-0.5 rounded bg-zinc-500/15 text-[10px] font-mono-num">
                        #{activeAnchor.seq}
                      </span>
                    )}
                    {activeAnchor.path && (
                      <span
                        className="text-[10px] font-mono z-text-muted truncate max-w-[260px]"
                        title={activeAnchor.path}
                      >
                        {activeAnchor.path}
                      </span>
                    )}
                  </div>
                  <p className="text-[11px] z-text line-clamp-1" title={activeAnchor.prompt || anchorTask?.prompt}>
                    {activeAnchor.prompt || anchorTask?.prompt || "（无原提示词）"}
                  </p>
                </div>
              </div>

              {anchorCandidates.length > 1 && (
                <div className="flex flex-wrap items-center gap-1.5 pt-1 border-t border-blue-500/15">
                  <span className="text-[10px] z-text-muted shrink-0">锚点版本切换：</span>
                  {anchorCandidates.map((cand) => {
                    const isActive = cand.key === activeAnchor.key;
                    return (
                      <button
                        key={cand.key}
                        type="button"
                        disabled={sending || confirming}
                        onClick={() => handleSelectAnchorCandidate(cand)}
                        className={`px-2 py-0.5 rounded-full text-[10px] border cursor-pointer transition-colors ${
                          isActive
                            ? "border-blue-500 bg-blue-600 text-white font-medium"
                            : "z-border z-ghost-btn"
                        }`}
                      >
                        {cand.versionLabel}
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          )}

          {/* 会话选择与上下文视图切换栏 */}
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex items-center gap-1.5 flex-1 min-w-[210px]">
              <span className="text-[11px] z-text-sec shrink-0">Muse 会话：</span>
              <select
                value={selectedSessionId}
                disabled={loadingMessages || sending || !accountId}
                onChange={(e) => {
                  const nextId = e.target.value;
                  setSelectedSessionId(nextId);
                  setSelectedVideo(null);
                  if (isAnchorMode && !origAccountUnavailable && contextMode === "anchor") {
                    void loadAnchorContext({ sessionId: nextId, afterLim: afterLimit });
                  } else {
                    void loadMessages({
                      sessionId: nextId,
                      limit: limitInput,
                      includeSessions: false,
                    });
                  }
                }}
                className="flex-1 min-w-0 px-2.5 py-1.5 rounded-lg border z-border bg-transparent text-xs focus:outline-none"
              >
                {sessions.length === 0 ? (
                  <option value="">默认主对话 (Primary Chat)</option>
                ) : (
                  sessions.map((s) => (
                    <option key={s.session_id} value={s.session_id}>
                      {s.is_primary ? "[主对话] " : "[子线程] "}
                      {s.title || s.session_id.slice(0, 8)}
                      {s.archived ? " (已归档)" : ""}
                    </option>
                  ))
                )}
              </select>
            </div>

            {isAnchorMode && !origAccountUnavailable && (
              <div className="flex items-center gap-1.5">
                <button
                  type="button"
                  disabled={loadingMessages || sending}
                  onClick={() => {
                    const nextMode = contextMode === "anchor" ? "full" : "anchor";
                    setContextMode(nextMode);
                    if (nextMode === "full") {
                      void loadMessages({
                        sessionId: selectedSessionId,
                        limit: Math.max(20, limitInput),
                        includeSessions: false,
                      });
                    } else {
                      void loadAnchorContext({
                        sessionId: selectedSessionId,
                        afterLim: afterLimit,
                      });
                    }
                  }}
                  className={`inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border text-[11px] font-medium cursor-pointer transition-colors ${
                    contextMode === "full"
                      ? "border-blue-500/60 bg-blue-500/15 text-blue-600 dark:text-blue-400"
                      : "z-border z-ghost-btn"
                  }`}
                >
                  {contextMode === "anchor" ? (
                    <>
                      <Eye size={12} />
                      <span>查看完整会话</span>
                    </>
                  ) : (
                    <>
                      <Anchor size={12} />
                      <span>回到锚点聚焦视图</span>
                    </>
                  )}
                </button>

                {contextMode === "anchor" && (
                  <select
                    value={afterLimit}
                    disabled={loadingMessages || sending}
                    onChange={(e) => {
                      const nextLim = Number(e.target.value) || 6;
                      setAfterLimit(nextLim);
                      void loadAnchorContext({
                        sessionId: selectedSessionId,
                        afterLim: nextLim,
                      });
                    }}
                    title="后续微调窗口条数"
                    className="px-2 py-1.5 rounded-lg border z-border bg-transparent text-[11px] focus:outline-none"
                  >
                    <option value={6}>后续最新 6 条</option>
                    <option value={12}>后续最新 12 条</option>
                    <option value={24}>后续最新 24 条</option>
                  </select>
                )}
              </div>
            )}

            {(!isAnchorMode || contextMode === "full" || origAccountUnavailable) && (
              <div className="flex items-center gap-1.5">
                <label htmlFor="muse-chat-limit" className="text-[11px] z-text-sec shrink-0">
                  拉取条数：
                </label>
                <input
                  id="muse-chat-limit"
                  type="number"
                  min={1}
                  max={200}
                  value={limitInput}
                  onChange={(e) => setLimitInput(Math.max(1, Math.min(200, Number(e.target.value) || 20)))}
                  className="w-16 px-2 py-1.5 rounded-lg border z-border bg-transparent text-xs font-mono-num text-center focus:outline-none"
                />
                {[10, 20, 50, 100].map((preset) => (
                  <button
                    key={preset}
                    type="button"
                    disabled={loadingMessages || sending || !accountId}
                    onClick={() => {
                      setLimitInput(preset);
                      void loadMessages({
                        sessionId: selectedSessionId,
                        limit: preset,
                        includeSessions: false,
                      });
                    }}
                    className={`px-2 py-1 rounded-md text-[11px] border cursor-pointer transition-colors ${
                      limitInput === preset
                        ? "border-blue-500/60 bg-blue-500/15 text-blue-600 dark:text-blue-400 font-medium"
                        : "z-border z-ghost-btn"
                    }`}
                  >
                    {preset}
                  </button>
                ))}
              </div>
            )}

            <button
              type="button"
              disabled={loadingMessages || sending || !accountId}
              onClick={() => {
                if (isAnchorMode && !origAccountUnavailable && contextMode === "anchor") {
                  void loadAnchorContext({ sessionId: selectedSessionId, afterLim: afterLimit });
                } else {
                  void loadMessages({
                    sessionId: selectedSessionId,
                    limit: limitInput,
                    includeSessions: true,
                  });
                }
              }}
              className="inline-flex items-center gap-1 px-3 py-1.5 rounded-lg z-primary-btn text-xs font-medium cursor-pointer disabled:opacity-50"
            >
              {loadingMessages ? (
                <Loader2 size={12} className="animate-spin" />
              ) : (
                <RefreshCw size={12} />
              )}
              <span>{loadingMessages ? "拉取中..." : "刷新"}</span>
            </button>
          </div>

          {isAnchorMode && contextMode === "anchor" && anchorMeta && !origAccountUnavailable && (
            <div className="flex flex-wrap items-center justify-between gap-2 text-[10px] z-text-muted">
              <span className="inline-flex items-center gap-1">
                <History size={11} className="text-blue-500" />
                {anchorMeta.before_count <= 1
                  ? `精准锚定：触发指令 + 锚点视频 + 后续本片微调（最多 ${anchorMeta.after_limit} 条）`
                  : `双段窗口：锚点前 ${anchorMeta.before_count} 条 + 锚点消息 + 后续最新 ${anchorMeta.after_limit} 条`}
                {anchorMeta.filtered_noise_count > 0
                  ? `（已自动屏蔽 ${anchorMeta.filtered_noise_count} 条无关短片噪音）`
                  : ""}
              </span>
              <span className="px-1.5 py-0.5 rounded bg-zinc-500/10">
                {matchMethodLabel(anchorMeta.match_method)}
              </span>
            </div>
          )}

          {activeSessionObj?.snippet && (
            <div className="text-[11px] z-text-muted truncate">
              最近摘要：{activeSessionObj.snippet}
            </div>
          )}
        </div>

        {/* 提示与错误条 */}
        {(errorMsg || statusNotice) && (
          <div className="px-5 py-2 border-b z-border text-[11px] flex items-center justify-between gap-2 shrink-0">
            {errorMsg ? (
              <span className="text-rose-500 font-medium">{errorMsg}</span>
            ) : (
              <span className="z-text-sec">{statusNotice}</span>
            )}
            {activeTask && activeTask.status === "RUNNING" && (
              <span className="font-mono-num text-blue-500 shrink-0">
                {activeTask.progress}% · {activeTask.stage_label || "处理中"}
              </span>
            )}
          </div>
        )}

        {/* 消息流主体 */}
        <div className="flex-1 overflow-y-auto px-5 py-4 space-y-4">
          {hasMore && nextCursor > 0 && (
            <div className="flex justify-center">
              <button
                type="button"
                disabled={loadingOlder || loadingMessages}
                onClick={() => void handleLoadOlder()}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full border z-border z-ghost-btn text-[11px] cursor-pointer disabled:opacity-50"
              >
                {loadingOlder ? (
                  <Loader2 size={12} className="animate-spin" />
                ) : (
                  <ChevronUp size={12} />
                )}
                <span>{loadingOlder ? "加载更早消息中..." : "加载更早历史消息"}</span>
              </button>
            </div>
          )}

          {loadingMessages && messages.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-16 gap-2 z-text-muted">
              <Loader2 size={20} className="animate-spin text-blue-500" />
              <span>
                {isAnchorMode && contextMode === "anchor" && !origAccountUnavailable
                  ? "正在连接 Muse 网关并提取锚点上下文..."
                  : `正在连接 Muse 网关并拉取最近 ${limitInput} 条消息...`}
              </span>
            </div>
          ) : messages.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-16 gap-2 z-text-muted">
              <MessageSquare size={22} />
              <span>当前会话暂无消息，可在下方输入首条提示词开始视频生成。</span>
            </div>
          ) : (
            messages.map((msg) => {
              const isUser = msg.role === "user";
              const isAnchoredMsg =
                isAnchorMode &&
                anchorMeta?.anchor_found &&
                ((anchorMeta.anchor_message_id && msg.message_id === anchorMeta.anchor_message_id) ||
                  (anchorMeta.anchor_seq && anchorMeta.anchor_seq > 0 && msg.seq === anchorMeta.anchor_seq));
              return (
                <div
                  key={`${msg.seq}-${msg.message_id}`}
                  className={`flex flex-col ${isUser ? "items-end" : "items-start"}`}
                >
                  <div className="flex items-center gap-2 mb-1 text-[10px] z-text-muted px-1">
                    <span className="font-medium">
                      {isUser ? "用户" : "Muse AI"}
                    </span>
                    {isAnchoredMsg && (
                      <span className="inline-flex items-center gap-0.5 px-1.5 py-0.25 rounded-full bg-blue-600 text-white text-[9px] font-semibold">
                        <Anchor size={9} />
                        原片锚点
                      </span>
                    )}
                    {msg.seq > 0 && <span className="font-mono-num">#{msg.seq}</span>}
                    {msg.created_at_ms ? (
                      <span className="font-mono-num">
                        {formatMessageTime(msg.created_at_ms)}
                      </span>
                    ) : null}
                  </div>

                  <div
                    className={`max-w-[88%] rounded-2xl px-3.5 py-2.5 space-y-2.5 border ${
                      isAnchoredMsg
                        ? "bg-blue-500/10 border-blue-500/50 z-text ring-1 ring-blue-500/30"
                        : isUser
                        ? "bg-blue-500/10 border-blue-500/25 z-text"
                        : "bg-zinc-500/5 z-border z-text"
                    }`}
                  >
                    {msg.text && (
                      <div className="whitespace-pre-wrap break-words leading-relaxed text-xs">
                        {msg.text}
                      </div>
                    )}

                    {msg.videos && msg.videos.length > 0 && (
                      <div className="space-y-2 pt-1">
                        {msg.videos.map((vid, vIdx) => {
                          const vKey = normalizeVideoKey(vid);
                          const isMat = materializingKey === vKey;
                          const playableUrl = getVideoPlayableURL(vid);
                          const sourceBadge = getVideoSourceBadge(vid);
                          const isSelected =
                            selectedVideo &&
                            normalizeVideoKey(selectedVideo.video) === vKey;
                          return (
                            <div
                              key={`${vKey}-${vIdx}`}
                              className={`rounded-xl p-2.5 border space-y-2 ${
                                isSelected
                                  ? "border-emerald-500/60 bg-emerald-500/10"
                                  : "z-border bg-black/5 dark:bg-white/5"
                              }`}
                            >
                              <div className="flex items-center justify-between gap-2">
                                <div className="flex items-center gap-1.5 min-w-0">
                                  <Film size={13} className="text-blue-500 shrink-0" />
                                  <span className="font-medium truncate">
                                    {vid.label || vid.path?.split("/").pop() || "Muse 生成视频"}
                                  </span>
                                  {sourceBadge && (
                                    <span
                                      className={`px-1.5 py-0.25 rounded border text-[10px] font-medium shrink-0 ${sourceBadge.className}`}
                                    >
                                      {sourceBadge.label}
                                    </span>
                                  )}
                                  {vid.byte_len ? (
                                    <span className="text-[10px] z-text-muted font-mono-num shrink-0">
                                      ({formatBytes(vid.byte_len)})
                                    </span>
                                  ) : null}
                                </div>
                                <div className="flex items-center gap-1.5 shrink-0">
                                  {playableUrl ? (
                                    <>
                                      <button
                                        type="button"
                                        onClick={() => {
                                          setSelectedVideo({
                                            messageId: msg.message_id,
                                            seq: msg.seq,
                                            video: vid,
                                          });
                                          if (isAnchorMode) {
                                            const matched = anchorCandidates.find(
                                              (c) =>
                                                normalizeVideoKey({
                                                  path: c.path,
                                                  original_url: c.originalUrl,
                                                  local_url: c.localUrl,
                                                }) === vKey
                                            );
                                            if (matched) {
                                              setActiveAnchorKey(matched.key);
                                            }
                                          }
                                        }}
                                        className={`inline-flex items-center gap-1 px-2 py-1 rounded-md text-[11px] cursor-pointer ${
                                          isSelected
                                            ? "bg-emerald-600 text-white font-medium"
                                            : "border z-border z-ghost-btn"
                                        }`}
                                      >
                                        <Check size={11} />
                                        <span>{isSelected ? "已选定成片" : "选为成片"}</span>
                                      </button>
                                      <a
                                        href={playableUrl}
                                        download
                                        className="inline-flex items-center gap-1 px-2 py-1 rounded-md border z-border z-ghost-btn text-[11px]"
                                        title="下载 MP4 视频"
                                      >
                                        <Download size={11} />
                                      </a>
                                    </>
                                  ) : (
                                    <button
                                      type="button"
                                      disabled={isMat}
                                      onClick={() =>
                                        void handleMaterializeVideo(msg.message_id, msg.seq, vid)
                                      }
                                      className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md z-primary-btn text-[11px] cursor-pointer disabled:opacity-50"
                                    >
                                      {isMat ? (
                                        <Loader2 size={11} className="animate-spin" />
                                      ) : (
                                        <Sparkles size={11} />
                                      )}
                                      <span>{isMat ? "加载中..." : "加载并预览视频"}</span>
                                    </button>
                                  )}
                                </div>
                              </div>

                              {playableUrl && (
                                <video
                                  controls
                                  playsInline
                                  preload="metadata"
                                  src={playableUrl}
                                  className="w-full max-h-64 rounded-lg bg-black"
                                />
                              )}
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </div>
                </div>
              );
            })
          )}
          <div ref={messagesEndRef} />
        </div>

        {/* 底部交互输入区 + 确认完成栏 */}
        <div className="px-5 py-3.5 border-t z-border space-y-3 shrink-0 bg-zinc-500/5">
          {activeTask && activeTask.status === "RUNNING" && (
            <div className="w-full h-1.5 rounded-full bg-zinc-500/20 overflow-hidden">
              <div
                className="h-full bg-blue-500 transition-all duration-300"
                style={{ width: `${Math.max(8, activeTask.progress || 15)}%` }}
              />
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2 text-[11px]">
            <span className="z-text-sec">调整参数（可选）：</span>
            <select
              value={duration}
              disabled={sending}
              onChange={(e) => setDuration(Number(e.target.value))}
              className="px-2 py-1 rounded-lg border z-border bg-transparent focus:outline-none"
            >
              <option value={0}>时长：跟随对话</option>
              <option value={5}>5 秒</option>
              <option value={10}>10 秒</option>
            </select>
            <select
              value={aspectRatio}
              disabled={sending}
              onChange={(e) => setAspectRatio(e.target.value)}
              className="px-2 py-1 rounded-lg border z-border bg-transparent focus:outline-none"
            >
              <option value="">比例：跟随对话</option>
              <option value="16:9">16:9 横屏</option>
              <option value="9:16">9:16 竖屏</option>
              <option value="1:1">1:1 方形</option>
            </select>
            <select
              value={resolution}
              disabled={sending}
              onChange={(e) => setResolution(e.target.value)}
              className="px-2 py-1 rounded-lg border z-border bg-transparent focus:outline-none"
            >
              <option value="">分辨率：默认</option>
              <option value="720p">720p</option>
              <option value="1080p">1080p</option>
            </select>
          </div>

          <div className="flex items-end gap-2">
            <textarea
              rows={2}
              value={promptInput}
              disabled={sending || confirming}
              onChange={(e) => setPromptInput(e.target.value)}
              onKeyDown={(e) => {
                if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
                  e.preventDefault();
                  void handleSendFollowup();
                }
              }}
              placeholder="继续输入调整指令（如：把镜头拉近、人物微笑幅度小一点、背景色调再暗一些...），Ctrl+Enter 发送"
              className="flex-1 p-2.5 rounded-xl p-code-box text-xs resize-none focus:outline-none"
            />
            <button
              type="button"
              disabled={sending || confirming || !promptInput.trim() || !accountId}
              onClick={() => void handleSendFollowup()}
              className="inline-flex items-center gap-1.5 px-4 py-2.5 rounded-xl z-primary-btn text-xs font-medium cursor-pointer disabled:opacity-50 shrink-0"
            >
              {sending ? (
                <Loader2 size={13} className="animate-spin" />
              ) : (
                <Send size={13} />
              )}
              <span>{sending ? "生成调整中..." : "发送调整"}</span>
            </button>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 pt-2 border-t z-border">
            <div className="text-[11px] z-text-muted truncate max-w-md">
              {selectedVideo ? (
                <span className="text-emerald-600 dark:text-emerald-400 font-medium">
                  当前候选成片：
                  {selectedVideo.video.label ||
                    selectedVideo.video.path?.split("/").pop() ||
                    "已选视频"}
                </span>
              ) : (
                <span>可先拉取消息或发送多轮调整提示词，满意后点击右侧确认完成</span>
              )}
            </div>
            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={closingSession || confirming}
                onClick={() => void handleCloseAndRelease()}
                className="px-3 py-1.5 rounded-xl border z-border z-ghost-btn text-xs cursor-pointer disabled:opacity-50"
                title="关闭弹窗并释放该账号的后台无头浏览器会话"
              >
                {closingSession ? "关闭中..." : "关闭并释放会话"}
              </button>
              <button
                type="button"
                disabled={sending || confirming || !accountId}
                onClick={() => void handleConfirm()}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-emerald-600 hover:bg-emerald-700 text-white text-xs font-medium cursor-pointer disabled:opacity-50"
              >
                {confirming ? (
                  <Loader2 size={13} className="animate-spin" />
                ) : (
                  <CheckCircle2 size={13} />
                )}
                <span>{confirming ? "确认保存中..." : "完成调整并确定"}</span>
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
};
