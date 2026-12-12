import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  Anchor,
  Archive,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Clapperboard,
  Download,
  Eye,
  FileCode2,
  Film,
  FolderOpen,
  GitBranch,
  History,
  Loader2,
  Lock,
  MessageSquare,
  Plus,
  RefreshCw,
  RotateCw,
  Send,
  Sparkles,
  UploadCloud,
  X,
} from "lucide-react";
import {
  AccountView,
  MuseAnchorContextResponse,
  MuseBindingsResponse,
  MuseChatConfirmResponse,
  MuseChatMessage,
  MuseChatSendTask,
  MuseChatSession,
  MuseChatVideo,
  MuseSessionBinding,
  MuseWorkspaceFilesResponse,
  VideoTask,
  archiveMuseBinding,
  closeMuseChatSession,
  confirmMuseChat,
  createMuseSideChat,
  fetchAccounts,
  fetchMuseChatAnchorContext,
  fetchMuseChatBindings,
  fetchMuseChatMessages,
  fetchMuseWorkspaceFiles,
  getMuseChatTask,
  materializeMuseChatVideo,
  rolloverMuseBinding,
  sendMuseChatMessage,
  syncMuseWorkspaceAssets,
} from "../api/client";
import {
  type MuseScopeContext,
  computeMasterCapacity,
  describeMuseProtocolMode,
  groupMuseWorkspaceFiles,
  isMuseBindingReadOnly,
  resolveActiveMuseBinding,
  resolveMuseScopeContext,
  resolveMuseVideoPreviewUrl,
  toSandboxWorkspaceUri,
} from "../lib/museWorkspace";

interface MuseChatModalProps {
  account?: AccountView | null;
  anchorTask?: VideoTask | null;
  accounts?: AccountView[];
  scopeContext?: MuseScopeContext | null;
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
  return resolveMuseVideoPreviewUrl(v).playableUrl;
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
  scopeContext,
  onClose,
  onConfirmed,
}) => {
  const isAnchorMode = Boolean(anchorTask);
  const resolvedScope = useMemo(
    () => resolveMuseScopeContext(scopeContext, anchorTask),
    [scopeContext, anchorTask]
  );
  const isDramaSyncTarget = Boolean(
    scopeContext?.syncToDrama && resolvedScope?.projectId && resolvedScope?.shotId
  );

  const [museAccounts, setMuseAccounts] = useState<AccountView[]>(providedAccounts || []);
  const [accountsLoaded, setAccountsLoaded] = useState<boolean>(
    Boolean(providedAccounts && providedAccounts.length > 0) || Boolean(initialAccount && !anchorTask)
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
    // 无原始 Muse 账号/会话绑定（如短剧画布直接精修非 Muse 成片或本地片段）时，直接选用当前可用 Muse 账号
    if (!target && !anchorTask.upstream_session_id) {
      return museAccounts.find((a) => isMuseAccountUsable(a)) || museAccounts[0] || null;
    }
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
    if (!anchorTask) {
      if (initialAccount) return initialAccount;
      if (fallbackAccountId) {
        return (
          activeFallbackAccounts.find((a) => a.id === fallbackAccountId) ||
          activeFallbackAccounts[0] ||
          null
        );
      }
      return activeFallbackAccounts[0] || museAccounts[0] || null;
    }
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
    museAccounts,
  ]);

  const accountId = activeAccount?.id || "";

  useEffect(() => {
    if (providedAccounts && providedAccounts.length > 0) {
      setMuseAccounts(providedAccounts);
      setAccountsLoaded(true);
      return;
    }
    if (!anchorTask && initialAccount) return;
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
  }, [anchorTask, initialAccount, providedAccounts]);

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

  // ADR-0028: 主聊/旁聊绑定态、Rollover 容量、干净旁聊与 Workspace 文件勾选引用
  const [bindingsData, setBindingsData] = useState<MuseBindingsResponse | null>(null);
  const [loadingBindings, setLoadingBindings] = useState(false);
  const [activeBindingId, setActiveBindingId] = useState<string>(
    scopeContext?.bindingId || anchorTask?.muse_binding_id || ""
  );
  const [creatingSideChat, setCreatingSideChat] = useState(false);
  const [archivingBinding, setArchivingBinding] = useState(false);
  const [rollingOverMaster, setRollingOverMaster] = useState(false);
  const [suggestFreshSideChat, setSuggestFreshSideChat] = useState(false);
  const [archiveSideChatOnConfirm, setArchiveSideChatOnConfirm] = useState(true);

  const [workspaceData, setWorkspaceData] = useState<MuseWorkspaceFilesResponse | null>(null);
  const [loadingWorkspace, setLoadingWorkspace] = useState(false);
  const [syncingWorkspace, setSyncingWorkspace] = useState(false);
  const [workspaceDrawerOpen, setWorkspaceDrawerOpen] = useState(false);
  const [selectedWorkspaceRefs, setSelectedWorkspaceRefs] = useState<string[]>(
    () => scopeContext?.initialWorkspaceRefs?.filter((r) => Boolean(r && r.trim())) || []
  );

  const messagesEndRef = useRef<HTMLDivElement | null>(null);
  const pollTimerRef = useRef<number | null>(null);

  const loadBindings = useCallback(
    async (opts?: {
      targetAccountId?: string;
      silent?: boolean;
      preferredBindingId?: string;
      selectedSessionId?: string;
    }) => {
      const targetAcc = opts?.targetAccountId ?? accountId;
      if (!targetAcc || !resolvedScope) return null;
      if (!opts?.silent) setLoadingBindings(true);
      try {
        const res = await fetchMuseChatBindings(targetAcc, {
          scopeKey: resolvedScope.scopeKey,
          scopeType: resolvedScope.scopeType,
          seriesId: resolvedScope.seriesId,
          projectId: resolvedScope.projectId,
          episodeId: resolvedScope.episodeId,
          shotId: resolvedScope.shotId,
          batchId: resolvedScope.batchId,
          rootTaskId: resolvedScope.rootTaskId,
          includeArchived: true,
        });
        setBindingsData(res);
        const targetPrefId =
          opts?.preferredBindingId !== undefined ? opts.preferredBindingId : activeBindingId;
        const targetSessId =
          opts?.selectedSessionId !== undefined ? opts.selectedSessionId : selectedSessionId;
        const matched = resolveActiveMuseBinding(res, {
          selectedSessionId: targetSessId,
          preferredBindingId: targetPrefId,
          shotId: resolvedScope.shotId,
          strictSessionMatch: Boolean(targetSessId && !targetPrefId),
        });
        if (matched) {
          setActiveBindingId(matched.id);
          if (
            matched.role === "sidechat" &&
            matched.status === "active" &&
            res.rollover_config
          ) {
            const maxMsgs =
              res.rollover_config.sidechat_max_messages_hint ||
              (res.rollover_config.sidechat_max_turns_hint
                ? res.rollover_config.sidechat_max_turns_hint * 2
                : 24);
            setSuggestFreshSideChat(maxMsgs > 0 && matched.message_count >= maxMsgs);
          } else {
            setSuggestFreshSideChat(false);
          }
        } else if (opts?.preferredBindingId === "" || (targetSessId && !targetPrefId)) {
          setActiveBindingId("");
          setSuggestFreshSideChat(false);
        }
        return { data: res, matched };
      } catch {
        return null;
      } finally {
        if (!opts?.silent) setLoadingBindings(false);
      }
    },
    [accountId, resolvedScope, selectedSessionId, activeBindingId]
  );

  const loadWorkspaceFiles = useCallback(
    async (opts?: { targetAccountId?: string; workspaceDir?: string; silent?: boolean }) => {
      const targetAcc = opts?.targetAccountId ?? accountId;
      if (!targetAcc) return null;
      const wsDir = opts?.workspaceDir || bindingsData?.workspace_dir || resolvedScope?.workspaceDir;
      const sKey = bindingsData?.scope_key || resolvedScope?.scopeKey;
      if (!wsDir && !sKey) return null;
      if (!opts?.silent) setLoadingWorkspace(true);
      try {
        const res = await fetchMuseWorkspaceFiles(targetAcc, {
          scopeKey: sKey,
          workspaceDir: wsDir,
        });
        setWorkspaceData(res);
        return res;
      } catch {
        return null;
      } finally {
        if (!opts?.silent) setLoadingWorkspace(false);
      }
    },
    [accountId, bindingsData?.scope_key, bindingsData?.workspace_dir, resolvedScope]
  );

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
    let cancelled = false;

    const init = async () => {
      if (resolvedScope) {
        void loadWorkspaceFiles({ targetAccountId: accountId });
      }
      if (anchorTask && origAccountUnavailable) {
        if (resolvedScope) {
          void loadBindings({ targetAccountId: accountId });
        }
        // 情形 B：跨账号兜底模式下加载新选定活跃账号的会话列表，不强行拉取原账号历史
        setMessages([]);
        setAnchorMeta(null);
        setSelectedSessionId("");
        setStatusNotice(
          `已切换至活跃账号 ${activeAccount?.email || activeAccount?.id}，可直接输入微调指令（发送时将自动附带本地原片作为参考素材）`
        );
        void loadMessages({ sessionId: "", limit: 10, includeSessions: true, targetAccountId: accountId });
        return;
      }

      let boundSessionId = selectedSessionId;
      if (resolvedScope && !anchorTask?.upstream_session_id) {
        const bindRes = await loadBindings({ targetAccountId: accountId });
        if (cancelled) return;
        const matchedSessId = bindRes?.matched?.upstream_session_id || "";
        if (matchedSessId) {
          boundSessionId = matchedSessId;
          setSelectedSessionId(matchedSessId);
        } else if (scopeContext?.syncToDrama || resolvedScope.shotId) {
          // 短剧分镜尚无已绑定旁聊时，严禁拉取账号无关主聊污染上下文；留空等待首条指令自动创建干净旁聊
          setSelectedSessionId("");
          setMessages([]);
          setAnchorMeta(null);
          setStatusNotice(
            "当前分镜尚无绑定旁聊，发送首条指令将自动创建独立干净旁聊，或点击上方「新开干净旁聊」提前初始化"
          );
          return;
        }
      } else if (resolvedScope) {
        void loadBindings({ targetAccountId: accountId });
      }

      if (anchorTask && contextMode === "anchor" && (anchorTask.upstream_session_id || anchorTask.upstream_asset_path || anchorTask.upstream_msg_id || anchorTask.vid_id || boundSessionId)) {
        void loadAnchorContext({
          sessionId: boundSessionId || anchorTask.upstream_session_id || undefined,
          targetAccountId: accountId,
        });
      } else {
        void loadMessages({
          sessionId: boundSessionId || "",
          limit: 20,
          includeSessions: true,
          targetAccountId: accountId,
        });
      }
    };

    void init();
    return () => {
      cancelled = true;
    };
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

  const activeSessionObj = useMemo(
    () => sessions.find((s) => s.session_id === selectedSessionId) || null,
    [sessions, selectedSessionId]
  );

  const activeBinding = useMemo<MuseSessionBinding | null>(
    () =>
      resolveActiveMuseBinding(bindingsData, {
        selectedSessionId,
        preferredBindingId: activeBindingId,
        shotId: resolvedScope?.shotId,
        strictSessionMatch: Boolean(selectedSessionId && !activeBindingId),
      }),
    [bindingsData, selectedSessionId, activeBindingId, resolvedScope?.shotId]
  );

  const isReadOnlyBinding = useMemo(
    () => isMuseBindingReadOnly(activeBinding, activeSessionObj),
    [activeBinding, activeSessionObj]
  );

  const masterCapacity = useMemo(
    () => computeMasterCapacity(bindingsData?.master, bindingsData?.rollover_config),
    [bindingsData?.master, bindingsData?.rollover_config]
  );

  const protocolBadge = useMemo(
    () =>
      describeMuseProtocolMode(
        activeBinding?.protocol_mode || bindingsData?.protocol_mode,
        bindingsData?.protocol_level || workspaceData?.protocol_level
      ),
    [
      activeBinding?.protocol_mode,
      bindingsData?.protocol_mode,
      bindingsData?.protocol_level,
      workspaceData?.protocol_level,
    ]
  );

  const workspaceGroups = useMemo(
    () => groupMuseWorkspaceFiles(workspaceData?.files || []),
    [workspaceData?.files]
  );

  const toggleWorkspaceRef = useCallback((refUri: string) => {
    const clean = refUri.trim();
    if (!clean) return;
    setSelectedWorkspaceRefs((prev) =>
      prev.includes(clean) ? prev.filter((item) => item !== clean) : [...prev, clean]
    );
  }, []);

  const handleSyncWorkspace = useCallback(async () => {
    if (!accountId || syncingWorkspace) return;
    const scopeKey = bindingsData?.scope_key || resolvedScope?.scopeKey;
    const workspaceDir = bindingsData?.workspace_dir || resolvedScope?.workspaceDir;
    if (!scopeKey && !workspaceDir) {
      setErrorMsg("当前会话未绑定隔离作用域，无法触发 Workspace 同步");
      return;
    }
    setSyncingWorkspace(true);
    setErrorMsg(null);
    try {
      const res = await syncMuseWorkspaceAssets(accountId, {
        scope_type: resolvedScope?.scopeType,
        scope_key: scopeKey,
        series_id: resolvedScope?.seriesId,
        project_id: resolvedScope?.projectId,
        project_title: resolvedScope?.projectTitle,
        episode_id: resolvedScope?.episodeId,
        episode_number: resolvedScope?.episodeNumber,
        batch_id: resolvedScope?.batchId,
        root_task_id: resolvedScope?.rootTaskId,
        workspace_dir: workspaceDir,
        vault_asset_ids: scopeContext?.requiredVaultAssetIds,
        workspace_refs: selectedWorkspaceRefs.length > 0 ? selectedWorkspaceRefs : undefined,
        include_manifest: true,
      });
      const syncedCnt = (res.synced || []).length;
      const skippedCnt = (res.skipped || []).length;
      const fbCnt = (res.fallback_uploads || []).length;
      setStatusNotice(
        `Workspace 同步完成：新增 ${syncedCnt} 项，命中缓存 ${skippedCnt} 项${
          fbCnt > 0 ? `，待随消息 DOM 上传 ${fbCnt} 项` : ""
        }${res.manifest_version ? `（manifest v${res.manifest_version}）` : ""}`
      );
      await loadWorkspaceFiles({ targetAccountId: accountId, workspaceDir: res.workspace_dir, silent: true });
      await loadBindings({ targetAccountId: accountId, silent: true });
    } catch (e: any) {
      setErrorMsg(e?.message || "按需同步 Workspace 素材失败");
    } finally {
      setSyncingWorkspace(false);
    }
  }, [
    accountId,
    syncingWorkspace,
    bindingsData?.scope_key,
    bindingsData?.workspace_dir,
    resolvedScope,
    scopeContext?.requiredVaultAssetIds,
    selectedWorkspaceRefs,
    loadWorkspaceFiles,
    loadBindings,
  ]);

  const handleCreateCleanSideChat = useCallback(
    async (forceNew = true) => {
      if (!accountId || creatingSideChat) return;
      setCreatingSideChat(true);
      setErrorMsg(null);
      setStatusNotice("正在创建干净旁聊并准备 manifest.md 与参考素材...");
      try {
        const seedPath =
          activeBinding?.confirmed_path ||
          selectedVideo?.video.path ||
          activeAnchor?.path ||
          anchorTask?.upstream_asset_path ||
          undefined;
        const res = await createMuseSideChat(accountId, {
          scope_type: resolvedScope?.scopeType || (anchorTask ? "studio_task" : "studio_batch"),
          scope_key: resolvedScope?.scopeKey,
          series_id: resolvedScope?.seriesId,
          project_id: resolvedScope?.projectId,
          project_title: resolvedScope?.projectTitle,
          episode_id: resolvedScope?.episodeId,
          episode_number: resolvedScope?.episodeNumber,
          shot_id: resolvedScope?.shotId,
          batch_id: resolvedScope?.batchId,
          root_task_id: resolvedScope?.rootTaskId || anchorTask?.root_task_id || anchorTask?.task_id,
          parent_task_id: anchorTask?.task_id,
          workspace_dir: resolvedScope?.workspaceDir || bindingsData?.workspace_dir,
          workspace_refs: selectedWorkspaceRefs.length > 0 ? selectedWorkspaceRefs : undefined,
          required_vault_asset_ids: scopeContext?.requiredVaultAssetIds,
          seed_video_path: seedPath,
          force_new: forceNew,
        });
        const newBinding = res.binding;
        const newSessionId = res.session?.session_id || newBinding?.upstream_session_id || "";
        if (newBinding?.id) {
          setActiveBindingId(newBinding.id);
        }
        if (newSessionId) {
          setSelectedSessionId(newSessionId);
          setSessions((prev) => {
            if (prev.some((s) => s.session_id === newSessionId)) return prev;
            return [
              res.session || {
                session_id: newSessionId,
                title: newBinding?.title || `干净旁聊 Gen #${newBinding?.generation || 1}`,
                is_primary: false,
                is_thread: true,
                can_send_messages: true,
              },
              ...prev,
            ];
          });
        }
        setSuggestFreshSideChat(Boolean(res.suggest_fresh_sidechat));
        if (Array.isArray(res.seed_workspace_refs) && res.seed_workspace_refs.length > 0) {
          setSelectedWorkspaceRefs((prev) => {
            const merged = new Set(prev);
            for (const ref of res.seed_workspace_refs || []) {
              if (ref && ref.trim()) merged.add(ref.trim());
            }
            return Array.from(merged);
          });
        }
        setContextMode("full");
        setMessages([]);
        setAnchorMeta(null);
        setHasMore(false);
        setNextCursor(0);
        setStatusNotice(
          `已开启干净旁聊 Gen #${newBinding?.generation || 1}${
            res.manifest_version ? ` · manifest v${res.manifest_version}` : ""
          }${
            res.seed_workspace_refs?.length
              ? ` · 已载入 ${res.seed_workspace_refs.length} 项定稿/清单引用`
              : ""
          }`
        );
        await Promise.all([
          loadBindings({
            targetAccountId: accountId,
            preferredBindingId: newBinding?.id || "",
            selectedSessionId: newSessionId,
            silent: true,
          }),
          loadWorkspaceFiles({
            targetAccountId: accountId,
            workspaceDir: newBinding?.workspace_dir,
            silent: true,
          }),
        ]);
      } catch (e: any) {
        setErrorMsg(e?.message || "创建干净旁聊失败");
      } finally {
        setCreatingSideChat(false);
      }
    },
    [
      accountId,
      creatingSideChat,
      activeBinding?.confirmed_path,
      selectedVideo?.video.path,
      activeAnchor?.path,
      anchorTask,
      resolvedScope,
      bindingsData?.workspace_dir,
      selectedWorkspaceRefs,
      scopeContext?.requiredVaultAssetIds,
      loadBindings,
      loadWorkspaceFiles,
    ]
  );

  const handleArchiveCurrentBinding = useCallback(async () => {
    if (!accountId || !activeBinding || archivingBinding || activeBinding.status !== "active") return;
    setArchivingBinding(true);
    setErrorMsg(null);
    try {
      const res = await archiveMuseBinding(accountId, activeBinding.id, "manual");
      setStatusNotice(
        `已归档当前${res.binding.role === "master" ? "主聊" : "旁聊"}（Gen #${res.binding.generation || 1}）${
          res.upstream_archived ? "并同步归档上游会话" : "（本地标记只读归档）"
        }`
      );
      await loadBindings({ targetAccountId: accountId, silent: true });
    } catch (e: any) {
      setErrorMsg(e?.message || "归档会话失败");
    } finally {
      setArchivingBinding(false);
    }
  }, [accountId, activeBinding, archivingBinding, loadBindings]);

  const handleRolloverMaster = useCallback(async () => {
    const master = bindingsData?.master;
    if (!accountId || !master || rollingOverMaster || master.status !== "active") return;
    setRollingOverMaster(true);
    setErrorMsg(null);
    try {
      const res = await rolloverMuseBinding(accountId, master.id, "manual");
      setStatusNotice(
        `主聊已滚动至 Gen #${res.new_binding.generation}（manifest v${res.manifest_version}），旧主聊已只读归档`
      );
      if (activeBinding?.id === master.id && res.new_binding.upstream_session_id) {
        setActiveBindingId(res.new_binding.id);
        setSelectedSessionId(res.new_binding.upstream_session_id);
      }
      await Promise.all([
        loadBindings({
          targetAccountId: accountId,
          preferredBindingId: activeBinding?.id === master.id ? res.new_binding.id : activeBindingId,
          selectedSessionId:
            activeBinding?.id === master.id
              ? res.new_binding.upstream_session_id
              : selectedSessionId,
          silent: true,
        }),
        loadWorkspaceFiles({ targetAccountId: accountId, silent: true }),
      ]);
    } catch (e: any) {
      setErrorMsg(e?.message || "手动滚动主聊失败");
    } finally {
      setRollingOverMaster(false);
    }
  }, [
    accountId,
    bindingsData?.master,
    rollingOverMaster,
    activeBinding?.id,
    activeBindingId,
    selectedSessionId,
    loadBindings,
    loadWorkspaceFiles,
  ]);

  const handleSelectBinding = useCallback(
    (binding: MuseSessionBinding) => {
      setActiveBindingId(binding.id);
      const sessId = binding.upstream_session_id || "";
      setSelectedSessionId(sessId);
      setSelectedVideo(null);
      if (binding.role === "sidechat" && binding.status === "active" && bindingsData?.rollover_config) {
        const maxMsgs =
          bindingsData.rollover_config.sidechat_max_messages_hint ||
          (bindingsData.rollover_config.sidechat_max_turns_hint
            ? bindingsData.rollover_config.sidechat_max_turns_hint * 2
            : 24);
        setSuggestFreshSideChat(maxMsgs > 0 && binding.message_count >= maxMsgs);
      } else {
        setSuggestFreshSideChat(false);
      }
      if (sessId) {
        setSessions((prev) => {
          if (prev.some((s) => s.session_id === sessId)) return prev;
          return [
            {
              session_id: sessId,
              title: binding.title || `${binding.role === "master" ? "主聊" : "旁聊"} Gen #${binding.generation}`,
              is_primary: binding.role === "master",
              is_thread: binding.role !== "master",
              archived: binding.status === "archived" || binding.status === "rolled_over",
              can_send_messages: binding.status === "active",
            },
            ...prev,
          ];
        });
      }
      if (isAnchorMode && !origAccountUnavailable && contextMode === "anchor" && binding.upstream_session_id === anchorTask?.upstream_session_id) {
        void loadAnchorContext({ sessionId: sessId, afterLim: afterLimit });
      } else {
        setContextMode("full");
        void loadMessages({ sessionId: sessId, limit: limitInput, includeSessions: false });
      }
    },
    [
      isAnchorMode,
      origAccountUnavailable,
      contextMode,
      anchorTask?.upstream_session_id,
      afterLimit,
      limitInput,
      loadAnchorContext,
      loadMessages,
    ]
  );

  const handleSendFollowup = async () => {
    const trimmed = promptInput.trim();
    if (!trimmed || sending || !accountId) return;
    if (isReadOnlyBinding) {
      setErrorMsg("当前会话已归档（只读），请点击「基于定稿开新旁聊」创建干净旁聊后继续微调。");
      return;
    }
    setSending(true);
    setErrorMsg(null);
    setStatusNotice("正在发送调整指令到 Muse Chat...");
    stopPolling();

    const useCrossAccountMedia = Boolean(
      anchorTask &&
        (origAccountUnavailable ||
          (!anchorTask.account_email && !anchorTask.upstream_session_id && !anchorTask.upstream_asset_path)) &&
        (!activeAnchor || !activeAnchor.belongsToActiveSession || !activeAnchor.path)
    );
    const refVideoUrl = useCrossAccountMedia
      ? activeAnchor?.localUrl || anchorTask?.local_url || anchorTask?.video_url
      : undefined;
    const refImageUrl = useCrossAccountMedia ? anchorTask?.image_url : undefined;
    const effectiveBinding =
      activeBinding &&
      activeBinding.status === "active" &&
      (!selectedSessionId ||
        !activeBinding.upstream_session_id ||
        activeBinding.upstream_session_id === selectedSessionId)
        ? activeBinding
        : null;
    const effectiveSessionId =
      selectedSessionId || effectiveBinding?.upstream_session_id || undefined;
    const shouldAutoCreateSideChat = Boolean(
      resolvedScope && !effectiveSessionId && !effectiveBinding
    );

    try {
      const res = await sendMuseChatMessage(accountId, {
        session_id: effectiveSessionId,
        binding_id: effectiveBinding?.id,
        scope_key: resolvedScope?.scopeKey,
        series_id: resolvedScope?.seriesId,
        project_id: resolvedScope?.projectId,
        episode_id: resolvedScope?.episodeId,
        shot_id: resolvedScope?.shotId,
        batch_id: resolvedScope?.batchId,
        workspace_dir: resolvedScope?.workspaceDir || bindingsData?.workspace_dir,
        workspace_refs: selectedWorkspaceRefs.length > 0 ? selectedWorkspaceRefs : undefined,
        required_vault_asset_ids:
          scopeContext?.requiredVaultAssetIds && scopeContext.requiredVaultAssetIds.length > 0
            ? scopeContext.requiredVaultAssetIds
            : undefined,
        auto_create_sidechat: shouldAutoCreateSideChat || undefined,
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
      if (task.binding_id) setActiveBindingId(task.binding_id);
      if (task.session_id) setSelectedSessionId(task.session_id);

      pollTimerRef.current = window.setInterval(async () => {
        try {
          const poll = await getMuseChatTask(accountId, task.task_id);
          const cur = poll.task;
          setActiveTask(cur);
          if (cur.binding_id) setActiveBindingId(cur.binding_id);
          if (cur.session_id) setSelectedSessionId((prev) => prev || cur.session_id || "");
          if (cur.suggest_fresh_sidechat) setSuggestFreshSideChat(true);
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
                ? `本轮调整已出片（新增 ${cur.videos.length} 个视频），已自动切换锚点至最新版，可继续微调或点击「${
                    isDramaSyncTarget ? "定稿、回写分镜并归档" : "定稿并归档旁聊"
                  }」`
                : "本轮交互已完成回复，可继续输入或确认完成"
            );
            if (resolvedScope) {
              void loadBindings({
                targetAccountId: accountId,
                preferredBindingId: cur.binding_id || task.binding_id || activeBindingId,
                selectedSessionId: cur.session_id || task.session_id || effectiveSessionId || "",
                silent: true,
              });
              void loadWorkspaceFiles({ targetAccountId: accountId, silent: true });
            }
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
        binding_id: activeBinding?.id || undefined,
        scope_key: resolvedScope?.scopeKey,
        series_id: resolvedScope?.seriesId,
        project_id: resolvedScope?.projectId,
        episode_id: resolvedScope?.episodeId,
        shot_id: resolvedScope?.shotId,
        batch_id: resolvedScope?.batchId,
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
        root_task_id:
          resolvedScope?.rootTaskId || anchorTask?.root_task_id || anchorTask?.task_id,
        duration: duration > 0 ? duration : anchorTask?.duration,
        aspect_ratio: aspectRatio || anchorTask?.aspect_ratio,
        resolution: resolution || anchorTask?.resolution,
        image_url: anchorTask?.image_url,
        audio_url: anchorTask?.audio_url,
        close_session: true,
        write_back_final: true,
        archive_sidechat: archiveSideChatOnConfirm,
        sync_to_drama: isDramaSyncTarget || undefined,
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

          {/* ADR-0028 轻量会话绑定状态条（主聊/旁聊/归档态、Gen 代数、降级提示、一键新旁聊与归档） */}
          {(resolvedScope || activeBinding || bindingsData) && (
            <div className="rounded-xl border z-border bg-background/60 px-3 py-2 flex flex-col gap-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                  {activeBinding ? (
                    activeBinding.status === "archived" || activeBinding.status === "rolled_over" ? (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-zinc-500/20 text-zinc-700 dark:text-zinc-300 border border-zinc-500/30 text-[10px] font-semibold">
                        <Lock size={10} />
                        {activeBinding.status === "rolled_over"
                          ? `旧主聊 · Gen #${activeBinding.generation || 1} · 只读`
                          : `已归档 · 只读${activeBinding.generation > 1 ? ` · Gen #${activeBinding.generation}` : ""}`}
                      </span>
                    ) : activeBinding.role === "sidechat" ? (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-violet-500/15 text-violet-700 dark:text-violet-300 border border-violet-500/35 text-[10px] font-semibold">
                        <GitBranch size={10} />
                        旁聊
                        {resolvedScope?.shotIndex
                          ? ` · Shot #${resolvedScope.shotIndex}`
                          : activeBinding.shot_id
                            ? ` · ${activeBinding.shot_id}`
                            : ""}
                        {` · Gen #${activeBinding.generation || 1}`}
                      </span>
                    ) : (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-blue-500/15 text-blue-700 dark:text-blue-300 border border-blue-500/35 text-[10px] font-semibold">
                        <MessageSquare size={10} />
                        {`主聊 · Gen #${activeBinding.generation || 1}`}
                      </span>
                    )
                  ) : (
                    <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-indigo-500/10 text-indigo-700 dark:text-indigo-300 border border-indigo-500/30 text-[10px] font-medium">
                      <GitBranch size={10} />
                      自动旁聊隔离
                    </span>
                  )}

                  {(bindingsData?.scope_key || resolvedScope?.scopeKey) && (
                    <span
                      className="px-1.5 py-0.5 rounded bg-zinc-500/10 font-mono text-[10px] z-text-sec truncate max-w-[220px]"
                      title={`隔离作用域：${bindingsData?.scope_key || resolvedScope?.scopeKey}\nWorkspace：${toSandboxWorkspaceUri(bindingsData?.workspace_dir || resolvedScope?.workspaceDir)}`}
                    >
                      {bindingsData?.scope_key || resolvedScope?.scopeKey}
                    </span>
                  )}

                  {(bindingsData?.manifest_version || activeBinding?.manifest_version || workspaceData?.manifest_version || 0) > 0 && (
                    <span className="px-1.5 py-0.5 rounded bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 border border-emerald-500/25 font-mono-num text-[10px]">
                      manifest v{bindingsData?.manifest_version || activeBinding?.manifest_version || workspaceData?.manifest_version}
                    </span>
                  )}

                  {protocolBadge.isDegraded ? (
                    <span
                      title={protocolBadge.title}
                      className="px-1.5 py-0.5 rounded bg-amber-500/15 text-amber-700 dark:text-amber-300 border border-amber-500/30 text-[10px] font-medium"
                    >
                      {protocolBadge.label}
                    </span>
                  ) : (
                    <span
                      title={protocolBadge.title}
                      className="px-1.5 py-0.5 rounded bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 text-[10px]"
                    >
                      {protocolBadge.label}
                    </span>
                  )}

                  {activeBinding?.role === "sidechat" && (
                    <span className="text-[10px] z-text-muted font-mono-num">
                      消息 {activeBinding.message_count || 0} 条
                      {activeBinding.last_seq > 0 ? ` · seq #${activeBinding.last_seq}` : ""}
                    </span>
                  )}

                  {masterCapacity && (
                    <div
                      className="inline-flex items-center gap-1.5 text-[10px] z-text-muted"
                      title={`主聊防膨胀容量：消息 ${masterCapacity.usedMessages}/${masterCapacity.maxMessages}，镜头 ${masterCapacity.usedShots}/${masterCapacity.maxShots}，seq ${masterCapacity.lastSeq}/${masterCapacity.maxSeq}`}
                    >
                      <span className="font-mono-num">{masterCapacity.summaryText}</span>
                      <span className="w-12 h-1.5 rounded-full bg-zinc-500/20 overflow-hidden inline-block">
                        <span
                          className={`block h-full transition-all ${
                            masterCapacity.nearLimit ? "bg-amber-500" : "bg-blue-500"
                          }`}
                          style={{ width: `${Math.max(6, masterCapacity.percent)}%` }}
                        />
                      </span>
                      {bindingsData?.master && bindingsData.master.status === "active" && masterCapacity.percent >= 50 && (
                        <button
                          type="button"
                          disabled={rollingOverMaster || sending}
                          onClick={() => void handleRolloverMaster()}
                          className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded border z-border z-ghost-btn text-[10px] cursor-pointer disabled:opacity-50"
                          title="立即滚动到新一代主聊（旧主聊只读归档，仅继承 manifest.md）"
                        >
                          {rollingOverMaster ? <Loader2 size={9} className="animate-spin" /> : <RotateCw size={9} />}
                          <span>滚动主聊</span>
                        </button>
                      )}
                    </div>
                  )}

                  {loadingBindings && (
                    <Loader2 size={11} className="animate-spin z-text-muted" />
                  )}
                </div>

                <div className="flex items-center gap-1.5 shrink-0">
                  {activeBinding && activeBinding.role === "sidechat" && activeBinding.status === "active" && (
                    <button
                      type="button"
                      disabled={archivingBinding || sending || confirming || !accountId}
                      onClick={() => void handleArchiveCurrentBinding()}
                      className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border z-border z-ghost-btn text-[11px] z-text-sec cursor-pointer disabled:opacity-50"
                      title="手动归档当前旁聊为只读状态"
                    >
                      {archivingBinding ? (
                        <Loader2 size={11} className="animate-spin" />
                      ) : (
                        <Archive size={11} />
                      )}
                      <span>归档旁聊</span>
                    </button>
                  )}
                  <button
                    type="button"
                    disabled={creatingSideChat || sending || confirming || !accountId}
                    onClick={() => void handleCreateCleanSideChat(true)}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-violet-500/45 bg-violet-500/15 hover:bg-violet-500/25 text-violet-700 dark:text-violet-300 text-[11px] font-medium cursor-pointer disabled:opacity-50 transition-colors"
                    title="基于当前成片与最新 manifest.md 开启全新干净旁聊（Gen+1），零历史噪音"
                  >
                    {creatingSideChat ? (
                      <Loader2 size={11} className="animate-spin" />
                    ) : (
                      <Plus size={11} />
                    )}
                    <span>{creatingSideChat ? "开启中..." : "新开干净旁聊"}</span>
                  </button>
                </div>
              </div>

              {/* 同作用域轻量绑定切换胶囊（仅当存在主聊/多个旁聊时展示） */}
              {bindingsData &&
                ((bindingsData.master ? 1 : 0) + (bindingsData.sidechats?.length || 0) > 1) && (
                  <div className="flex flex-wrap items-center gap-1 pt-1 border-t border-dashed z-border">
                    <span className="text-[10px] z-text-muted mr-0.5">作用域会话：</span>
                    {bindingsData.master && (
                      <button
                        type="button"
                        disabled={loadingMessages || sending}
                        onClick={() => handleSelectBinding(bindingsData.master!)}
                        className={`px-2 py-0.5 rounded-full text-[10px] border cursor-pointer transition-colors ${
                          activeBinding?.id === bindingsData.master.id
                            ? "border-blue-500 bg-blue-500/15 text-blue-700 dark:text-blue-300 font-medium"
                            : "z-border z-ghost-btn z-text-muted"
                        }`}
                      >
                        主聊 Gen#{bindingsData.master.generation || 1}
                      </button>
                    )}
                    {(bindingsData.sidechats || []).slice(0, 6).map((sc) => {
                      const isCur = activeBinding?.id === sc.id;
                      const isArch = sc.status === "archived" || sc.status === "rolled_over";
                      return (
                        <button
                          key={sc.id}
                          type="button"
                          disabled={loadingMessages || sending}
                          onClick={() => handleSelectBinding(sc)}
                          className={`px-2 py-0.5 rounded-full text-[10px] border cursor-pointer transition-colors ${
                            isCur
                              ? isArch
                                ? "border-zinc-500 bg-zinc-500/20 z-text font-medium"
                                : "border-violet-500 bg-violet-500/15 text-violet-700 dark:text-violet-300 font-medium"
                              : "z-border z-ghost-btn z-text-muted"
                          }`}
                          title={sc.title || sc.id}
                        >
                          旁聊{sc.shot_id ? ` ${sc.shot_id}` : ""} #{sc.generation || 1}
                          {isArch ? " (已归档)" : ""}
                        </button>
                      );
                    })}
                  </div>
                )}
            </div>
          )}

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
                  const matchedForSession = resolveActiveMuseBinding(bindingsData, {
                    selectedSessionId: nextId,
                    strictSessionMatch: true,
                  });
                  setActiveBindingId(matchedForSession?.id || "");
                  setSuggestFreshSideChat(false);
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

        {/* 底部交互输入区 + Workspace 引用面板 + 确认完成栏 */}
        <div className="px-5 py-3 border-t z-border space-y-2.5 shrink-0 bg-zinc-500/5">
          {activeTask && activeTask.status === "RUNNING" && (
            <div className="w-full h-1.5 rounded-full bg-zinc-500/20 overflow-hidden">
              <div
                className="h-full bg-blue-500 transition-all duration-300"
                style={{ width: `${Math.max(8, activeTask.progress || 15)}%` }}
              />
            </div>
          )}

          {/* 已归档旁聊只读提示栏 */}
          {isReadOnlyBinding && (
            <div className="rounded-xl border border-zinc-500/35 bg-zinc-500/10 px-3 py-2 flex flex-wrap items-center justify-between gap-2 text-[11px]">
              <div className="flex items-center gap-1.5 z-text-sec min-w-0">
                <Lock size={12} className="z-text-muted shrink-0" />
                <span>
                  当前{activeBinding?.role === "master" ? "主聊已滚动" : "旁聊已定稿归档"}（只读），点击「基于定稿开新旁聊」仅载入定稿路径 + manifest.md 继续微调。
                </span>
              </div>
              <button
                type="button"
                disabled={creatingSideChat || !accountId}
                onClick={() => void handleCreateCleanSideChat(true)}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-violet-600 hover:bg-violet-700 text-white text-[11px] font-medium cursor-pointer disabled:opacity-50 shrink-0"
              >
                {creatingSideChat ? <Loader2 size={11} className="animate-spin" /> : <Plus size={11} />}
                <span>基于定稿开新旁聊</span>
              </button>
            </div>
          )}

          {/* 单旁聊轮次较多建议换新轻提示 */}
          {!isReadOnlyBinding && suggestFreshSideChat && (
            <div className="rounded-xl border border-amber-500/35 bg-amber-500/10 px-3 py-1.5 flex flex-wrap items-center justify-between gap-2 text-[11px]">
              <span className="text-amber-700 dark:text-amber-300">
                当前旁聊微调轮次较多，建议基于当前最佳候选一键开干净旁聊以防画风漂移。
              </span>
              <button
                type="button"
                disabled={creatingSideChat || sending || !accountId}
                onClick={() => void handleCreateCleanSideChat(true)}
                className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg bg-amber-600 hover:bg-amber-700 text-white text-[10px] font-medium cursor-pointer disabled:opacity-50 shrink-0"
              >
                <Plus size={10} />
                <span>一键开干净旁聊</span>
              </button>
            </div>
          )}

          {/* 可折叠 Workspace 文件勾选引用栏 */}
          {accountId && (resolvedScope || workspaceData) && (
            <div className="rounded-xl border z-border bg-background/60 overflow-hidden">
              <div className="px-2.5 py-1.5 flex flex-wrap items-center justify-between gap-2 text-[11px]">
                <button
                  type="button"
                  onClick={() => {
                    const nextOpen = !workspaceDrawerOpen;
                    setWorkspaceDrawerOpen(nextOpen);
                    if (nextOpen && !workspaceData && !loadingWorkspace) {
                      void loadWorkspaceFiles();
                    }
                  }}
                  className="inline-flex items-center gap-1.5 font-medium z-text cursor-pointer hover:opacity-80 min-w-0"
                >
                  <FolderOpen size={12} className="text-indigo-500 shrink-0" />
                  <span>Workspace 引用</span>
                  <span className="px-1.5 py-0.25 rounded-full bg-indigo-500/15 text-indigo-700 dark:text-indigo-300 text-[10px] font-mono-num">
                    已选 {selectedWorkspaceRefs.length}
                  </span>
                  {workspaceData && (
                    <span className="text-[10px] z-text-muted font-mono-num">
                      · {workspaceData.files.filter((f) => !f.is_dir).length} 文件
                    </span>
                  )}
                  {workspaceData?.source && (
                    <span className="px-1.5 py-0.25 rounded bg-zinc-500/10 text-[10px] z-text-muted">
                      {workspaceData.source === "noise_fs" ? "Noise-FS" : "虚拟目录"}
                    </span>
                  )}
                  {workspaceDrawerOpen ? <ChevronDown size={12} /> : <ChevronUp size={12} />}
                </button>

                <div className="flex items-center gap-1.5 min-w-0">
                  <span
                    className="hidden sm:inline font-mono text-[10px] z-text-muted truncate max-w-[240px]"
                    title={workspaceData?.sandbox_dir || resolvedScope?.sandboxDir}
                  >
                    {workspaceData?.sandbox_dir || resolvedScope?.sandboxDir || ""}
                  </span>
                  <button
                    type="button"
                    disabled={loadingWorkspace}
                    onClick={() => void loadWorkspaceFiles()}
                    className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border z-border z-ghost-btn text-[10px] z-text-sec cursor-pointer disabled:opacity-50"
                    title="刷新 Workspace 文件列表"
                  >
                    {loadingWorkspace ? (
                      <Loader2 size={10} className="animate-spin" />
                    ) : (
                      <RefreshCw size={10} />
                    )}
                    <span>刷新</span>
                  </button>
                  <button
                    type="button"
                    disabled={syncingWorkspace || sending}
                    onClick={() => void handleSyncWorkspace()}
                    className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-indigo-500/35 bg-indigo-500/10 hover:bg-indigo-500/20 text-indigo-700 dark:text-indigo-300 text-[10px] font-medium cursor-pointer disabled:opacity-50"
                    title="按需懒同步资产库关联素材与 manifest.md 到当前账号 Workspace"
                  >
                    {syncingWorkspace ? (
                      <Loader2 size={10} className="animate-spin" />
                    ) : (
                      <UploadCloud size={10} />
                    )}
                    <span>{syncingWorkspace ? "同步中..." : "按需同步"}</span>
                  </button>
                </div>
              </div>

              {workspaceDrawerOpen && (
                <div className="border-t z-border px-2.5 py-2 max-h-40 overflow-y-auto space-y-2 bg-zinc-500/5">
                  {loadingWorkspace && !workspaceData ? (
                    <div className="flex items-center justify-center py-4 gap-1.5 text-[11px] z-text-muted">
                      <Loader2 size={12} className="animate-spin" />
                      <span>正在加载 Workspace 文件清单...</span>
                    </div>
                  ) : workspaceGroups.length === 0 ? (
                    <div className="py-3 text-center text-[11px] z-text-muted">
                      当前作用域暂无可引用文件，点击「按需同步」可生成 manifest.md 并同步参考素材。
                    </div>
                  ) : (
                    workspaceGroups.map((grp) => (
                      <div key={grp.group} className="space-y-1">
                        <div className="text-[10px] font-semibold z-text-muted uppercase tracking-wide flex items-center gap-1">
                          <FileCode2 size={10} />
                          <span>{grp.label}</span>
                        </div>
                        <div className="grid grid-cols-1 sm:grid-cols-2 gap-1">
                          {grp.files.map((file) => {
                            const refUri = file.sandbox_uri || toSandboxWorkspaceUri(file.path);
                            const checked = selectedWorkspaceRefs.includes(refUri);
                            return (
                              <label
                                key={refUri}
                                title={refUri}
                                className={`flex items-center justify-between gap-2 px-2 py-1 rounded-lg border text-[11px] cursor-pointer transition-colors ${
                                  checked
                                    ? "border-indigo-500/50 bg-indigo-500/10"
                                    : "z-border hover:bg-zinc-500/10"
                                }`}
                              >
                                <div className="flex items-center gap-1.5 min-w-0">
                                  <input
                                    type="checkbox"
                                    checked={checked}
                                    onChange={() => toggleWorkspaceRef(refUri)}
                                    className="rounded accent-indigo-600 shrink-0"
                                  />
                                  <span className="truncate font-mono text-[10px] z-text">
                                    {file.name}
                                  </span>
                                </div>
                                <div className="flex items-center gap-1 shrink-0">
                                  {file.size ? (
                                    <span className="text-[9px] z-text-muted font-mono-num">
                                      {formatBytes(file.size)}
                                    </span>
                                  ) : null}
                                  <span
                                    className={`px-1.5 py-0.2 rounded text-[9px] font-medium ${
                                      file.synced
                                        ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                                        : "bg-amber-500/15 text-amber-700 dark:text-amber-300"
                                    }`}
                                  >
                                    {file.synced ? "已同步" : "发送时自动懒同步"}
                                  </span>
                                </div>
                              </label>
                            );
                          })}
                        </div>
                      </div>
                    ))
                  )}

                  {selectedWorkspaceRefs.length > 0 && (
                    <div className="pt-1.5 border-t border-dashed z-border flex items-center justify-between text-[10px] z-text-muted">
                      <span>已勾选 {selectedWorkspaceRefs.length} 项，将在本轮发送与新开旁聊时自动注入引用</span>
                      <button
                        type="button"
                        onClick={() => setSelectedWorkspaceRefs([])}
                        className="text-rose-500 hover:underline cursor-pointer"
                      >
                        清空已选
                      </button>
                    </div>
                  )}
                </div>
              )}
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2 text-[11px]">
            <span className="z-text-sec">调整参数（可选）：</span>
            <select
              value={duration}
              disabled={sending || isReadOnlyBinding}
              onChange={(e) => setDuration(Number(e.target.value))}
              className="px-2 py-1 rounded-lg border z-border bg-transparent focus:outline-none"
            >
              <option value={0}>时长：跟随对话</option>
              <option value={5}>5 秒</option>
              <option value={10}>10 秒</option>
            </select>
            <select
              value={aspectRatio}
              disabled={sending || isReadOnlyBinding}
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
              disabled={sending || isReadOnlyBinding}
              onChange={(e) => setResolution(e.target.value)}
              className="px-2 py-1 rounded-lg border z-border bg-transparent focus:outline-none"
            >
              <option value="">分辨率：默认</option>
              <option value="720p">720p</option>
              <option value="1080p">1080p</option>
            </select>
            {selectedWorkspaceRefs.length > 0 && (
              <span className="px-2 py-0.5 rounded-full bg-indigo-500/10 text-indigo-600 dark:text-indigo-400 text-[10px]">
                将附带 {selectedWorkspaceRefs.length} 个 Workspace 文件引用
              </span>
            )}
          </div>

          <div className="flex items-end gap-2">
            <textarea
              rows={2}
              value={promptInput}
              disabled={sending || confirming || isReadOnlyBinding}
              onChange={(e) => setPromptInput(e.target.value)}
              onKeyDown={(e) => {
                if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
                  e.preventDefault();
                  void handleSendFollowup();
                }
              }}
              placeholder={
                isReadOnlyBinding
                  ? "当前会话已归档只读，请先点击上方「基于定稿开新旁聊」..."
                  : "继续输入调整指令（如：把镜头拉近、人物微笑幅度小一点、背景色调再暗一些...），Ctrl+Enter 发送"
              }
              className="flex-1 p-2.5 rounded-xl p-code-box text-xs resize-none focus:outline-none disabled:opacity-60"
            />
            <button
              type="button"
              disabled={sending || confirming || isReadOnlyBinding || !promptInput.trim() || !accountId}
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
            <div className="flex flex-wrap items-center gap-2.5 min-w-0 max-w-md">
              <div className="text-[11px] z-text-muted truncate">
                {selectedVideo ? (
                  <span className="text-emerald-600 dark:text-emerald-400 font-medium">
                    当前候选成片：
                    {selectedVideo.video.label ||
                      selectedVideo.video.path?.split("/").pop() ||
                      "已选视频"}
                  </span>
                ) : (
                  <span>可先拉取消息或发送多轮调整提示词，满意后点击右侧定稿</span>
                )}
              </div>
              {(resolvedScope || activeBinding?.role === "sidechat") && (
                <label className="inline-flex items-center gap-1 text-[10px] z-text-muted cursor-pointer select-none shrink-0">
                  <input
                    type="checkbox"
                    checked={archiveSideChatOnConfirm}
                    onChange={(e) => setArchiveSideChatOnConfirm(e.target.checked)}
                    className="rounded accent-emerald-600"
                  />
                  <span>定稿后自动归档旁聊</span>
                </label>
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
                <span>
                  {confirming
                    ? "定稿保存中..."
                    : isDramaSyncTarget
                      ? archiveSideChatOnConfirm
                        ? "定稿回写分镜并归档"
                        : "定稿并回写分镜"
                      : resolvedScope || activeBinding?.role === "sidechat"
                        ? archiveSideChatOnConfirm
                          ? "定稿并归档旁聊"
                          : "完成调整并定稿"
                        : "完成调整并确定"}
                </span>
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
};
