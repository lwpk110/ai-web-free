import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Check,
  CheckCircle2,
  ChevronUp,
  Clapperboard,
  Download,
  Film,
  Loader2,
  MessageSquare,
  RefreshCw,
  Send,
  Sparkles,
  X,
} from "lucide-react";
import {
  AccountView,
  MuseChatConfirmResponse,
  MuseChatMessage,
  MuseChatSendTask,
  MuseChatSession,
  MuseChatVideo,
  closeMuseChatSession,
  confirmMuseChat,
  fetchMuseChatMessages,
  getMuseChatTask,
  materializeMuseChatVideo,
  sendMuseChatMessage,
} from "../api/client";

interface MuseChatModalProps {
  account: AccountView;
  onClose: () => void;
  onConfirmed?: (res: MuseChatConfirmResponse, account: AccountView) => void;
}

function normalizeVideoKey(v: MuseChatVideo): string {
  const raw = (v.path || v.original_url || v.local_url || v.label || "").trim();
  return raw.replace(/^sandbox:\/\//, "").replace(/^\/+/, "");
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
  account,
  onClose,
  onConfirmed,
}) => {
  const [sessions, setSessions] = useState<MuseChatSession[]>([]);
  const [selectedSessionId, setSelectedSessionId] = useState<string>("");
  const [limitInput, setLimitInput] = useState<number>(20);
  const [messages, setMessages] = useState<MuseChatMessage[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [nextCursor, setNextCursor] = useState<number>(0);

  const [loadingMessages, setLoadingMessages] = useState(false);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [statusNotice, setStatusNotice] = useState<string | null>(null);

  const [promptInput, setPromptInput] = useState("");
  const [duration, setDuration] = useState<number>(0);
  const [aspectRatio, setAspectRatio] = useState<string>("");
  const [resolution, setResolution] = useState<string>("");

  const [activeTask, setActiveTask] = useState<MuseChatSendTask | null>(null);
  const [sending, setSending] = useState(false);
  const [materializingKey, setMaterializingKey] = useState<string | null>(null);
  const [selectedVideo, setSelectedVideo] = useState<{
    messageId: string;
    video: MuseChatVideo;
  } | null>(null);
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
          m.videos.find((v) => Boolean(v.local_url)) || m.videos[m.videos.length - 1];
        setSelectedVideo({ messageId: m.message_id, video: preferred });
        return;
      }
    }
  }, []);

  const loadMessages = useCallback(
    async (opts?: { sessionId?: string; limit?: number; includeSessions?: boolean }) => {
      const targetLimit = Math.max(1, Math.min(200, opts?.limit ?? limitInput));
      const targetSession =
        opts?.sessionId !== undefined ? opts.sessionId : selectedSessionId;
      setLoadingMessages(true);
      setErrorMsg(null);
      try {
        const res = await fetchMuseChatMessages(account.id, {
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
          `已拉取最近 ${(res.messages || []).length} 条消息${res.has_more ? "（仍有更早历史可加载）" : ""}`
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
    [account.id, limitInput, selectedSessionId, selectedVideo, applySelectedLatestVideo]
  );

  useEffect(() => {
    void loadMessages({ sessionId: "", limit: 20, includeSessions: true });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [account.id]);

  const handleLoadOlder = async () => {
    if (!hasMore || nextCursor <= 0 || loadingOlder) return;
    setLoadingOlder(true);
    setErrorMsg(null);
    try {
      const res = await fetchMuseChatMessages(account.id, {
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

  const handleMaterializeVideo = async (messageId: string, video: MuseChatVideo) => {
    const key = normalizeVideoKey(video);
    setMaterializingKey(key);
    setErrorMsg(null);
    try {
      const res = await materializeMuseChatVideo(account.id, video);
      const updated = res.video;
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
      setSelectedVideo({ messageId, video: updated });
    } catch (e: any) {
      setErrorMsg(e?.message || "加载视频预览失败");
    } finally {
      setMaterializingKey(null);
    }
  };

  const handleSendFollowup = async () => {
    const trimmed = promptInput.trim();
    if (!trimmed || sending) return;
    setSending(true);
    setErrorMsg(null);
    setStatusNotice("正在发送调整指令到 Muse Chat...");
    stopPolling();

    try {
      const res = await sendMuseChatMessage(account.id, {
        session_id: selectedSessionId || undefined,
        prompt: trimmed,
        duration: duration > 0 ? duration : undefined,
        aspect_ratio: aspectRatio || undefined,
        resolution: resolution || undefined,
      });
      const task = res.task;
      setActiveTask(task);
      setPromptInput("");

      pollTimerRef.current = window.setInterval(async () => {
        try {
          const poll = await getMuseChatTask(account.id, task.task_id);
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
                ? `本轮调整已出片（新增 ${cur.videos.length} 个视频），可预览后继续调整或点击「完成调整并确定」`
                : "本轮交互已完成回复，可继续输入或确认完成"
            );
            if (cur.new_messages && cur.new_messages.length > 0) {
              applySelectedLatestVideo(cur.new_messages);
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
    if (confirming) return;
    setConfirming(true);
    setErrorMsg(null);
    try {
      const res = await confirmMuseChat(account.id, {
        session_id: selectedSessionId || undefined,
        message_id: selectedVideo?.messageId,
        video_path: selectedVideo?.video.path,
        original_url: selectedVideo?.video.original_url,
        local_url: selectedVideo?.video.local_url,
        label: selectedVideo?.video.label,
        byte_len: selectedVideo?.video.byte_len,
        prompt:
          messages
            .slice()
            .reverse()
            .find((m) => m.role === "user")?.text || selectedVideo?.video.label,
        close_session: true,
      });
      stopPolling();
      onConfirmed?.(res, account);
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
      await closeMuseChatSession(account.id);
    } catch {
      // 忽略释放过程中的非关键错误，确保用户可关闭面板
    } finally {
      setClosingSession(false);
      onClose();
    }
  };

  const displayIdentity = useMemo(() => {
    if (account.account_name) {
      return `${account.account_name} (${account.email || account.id})`;
    }
    return account.email || account.id;
  }, [account]);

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
                  Muse Chat 视频交互与多轮调整
                </h3>
                {account.remark && (
                  <span className="px-2 py-0.5 rounded-full text-[10px] bg-blue-500/15 text-blue-600 dark:text-blue-400 font-medium">
                    {account.remark}
                  </span>
                )}
              </div>
              <p className="text-[11px] z-text-muted mt-0.5 truncate font-mono-num">
                账号：{displayIdentity}
                {account.proxy ? ` · 代理：${account.proxy}` : " · 直连"}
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

          {/* 会话选择与拉取条数控制栏 */}
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex items-center gap-1.5 flex-1 min-w-[210px]">
              <span className="text-[11px] z-text-sec shrink-0">Muse 会话：</span>
              <select
                value={selectedSessionId}
                disabled={loadingMessages || sending}
                onChange={(e) => {
                  const nextId = e.target.value;
                  setSelectedSessionId(nextId);
                  setSelectedVideo(null);
                  void loadMessages({
                    sessionId: nextId,
                    limit: limitInput,
                    includeSessions: false,
                  });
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
                  disabled={loadingMessages || sending}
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
              <button
                type="button"
                disabled={loadingMessages || sending}
                onClick={() =>
                  void loadMessages({
                    sessionId: selectedSessionId,
                    limit: limitInput,
                    includeSessions: true,
                  })
                }
                className="inline-flex items-center gap-1 px-3 py-1.5 rounded-lg z-primary-btn text-xs font-medium cursor-pointer disabled:opacity-50"
              >
                {loadingMessages ? (
                  <Loader2 size={12} className="animate-spin" />
                ) : (
                  <RefreshCw size={12} />
                )}
                <span>{loadingMessages ? "拉取中..." : "拉取消息"}</span>
              </button>
            </div>
          </div>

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
              <span>正在连接 Muse 网关并拉取最近 {limitInput} 条消息...</span>
            </div>
          ) : messages.length === 0 ? (
            <div className="flex flex-col items-center justify-center py-16 gap-2 z-text-muted">
              <MessageSquare size={22} />
              <span>当前会话暂无消息，可在下方输入首条提示词开始视频生成。</span>
            </div>
          ) : (
            messages.map((msg) => {
              const isUser = msg.role === "user";
              return (
                <div
                  key={`${msg.seq}-${msg.message_id}`}
                  className={`flex flex-col ${isUser ? "items-end" : "items-start"}`}
                >
                  <div className="flex items-center gap-2 mb-1 text-[10px] z-text-muted px-1">
                    <span className="font-medium">
                      {isUser ? "用户" : "Muse AI"}
                    </span>
                    {msg.seq > 0 && <span className="font-mono-num">#{msg.seq}</span>}
                    {msg.created_at_ms ? (
                      <span className="font-mono-num">
                        {formatMessageTime(msg.created_at_ms)}
                      </span>
                    ) : null}
                  </div>

                  <div
                    className={`max-w-[88%] rounded-2xl px-3.5 py-2.5 space-y-2.5 border ${
                      isUser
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
                                  {vid.byte_len ? (
                                    <span className="text-[10px] z-text-muted font-mono-num shrink-0">
                                      ({formatBytes(vid.byte_len)})
                                    </span>
                                  ) : null}
                                </div>
                                <div className="flex items-center gap-1.5 shrink-0">
                                  {vid.local_url ? (
                                    <>
                                      <button
                                        type="button"
                                        onClick={() =>
                                          setSelectedVideo({
                                            messageId: msg.message_id,
                                            video: vid,
                                          })
                                        }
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
                                        href={vid.local_url}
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
                                        void handleMaterializeVideo(msg.message_id, vid)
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

                              {vid.local_url && (
                                <video
                                  controls
                                  playsInline
                                  preload="metadata"
                                  src={vid.local_url}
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
              disabled={sending || confirming || !promptInput.trim()}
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
                disabled={sending || confirming}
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
