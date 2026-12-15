import React, { Suspense, createContext, lazy, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import {
  ActionBarPrimitive,
  AssistantRuntimeProvider,
  AttachmentPrimitive,
  BranchPickerPrimitive,
  ComposerPrimitive,
  MessagePrimitive,
  ThreadPrimitive,
  useAui,
  useAuiState,
  useLocalRuntime,
  useRemoteThreadListRuntime,
  type TextMessagePartProps,
  type ToolCallMessagePartProps,
} from "@assistant-ui/react";
import {
  Bot,
  Check,
  ChevronDown,
  Clapperboard,
  Columns2,
  Layers3,
  Code2,
  Copy,
  Edit3,
  FileText,
  FolderHeart,
  Info,
  PanelLeftClose,
  PanelLeftOpen,
  RefreshCw,
  Search,
  Sparkles,
  SquarePen,
  X,
} from "lucide-react";
import {
  ChatCatalogError,
  fetchServerChatPresets,
  fetchChatCatalog,
  importServerConversations,
  getStoredAdminToken,
  subscribeAdminIdentity,
  type ServerChatPreset,
  type UserAsset,
} from "../../api/client";
import { AssetVaultPickerModal, QuickSaveAssetButton } from "../AssetVaultPickerModal";
import { ASSET_DISPATCH_EVENT, consumePendingAssetDispatch, type AssetDispatchPayload } from "../../lib/assetBridge";
import { CHAT_REMIX_EVENT, consumePendingChatRemix, type PendingChatRemix } from "../../lib/chatRemixBridge";
import { resolveSelection } from "../../lib/chat/selection";
import { ChatModelPicker, ModelTrigger } from "./ChatModelPicker";
import { useChatSelection, type PickerTarget } from "./useChatSelection";
import { createChatAttachmentAdapter, hasChatFiles } from "../../lib/chat/attachments";
import { createChatModelAdapter, type ChatMessageCustomMeta, type ChatRuntimeConfig } from "../../lib/chat/chatModelAdapter";
import { createBackendThreadListAdapter } from "../../lib/chat/threadAdapters";
const CompareAnswers = lazy(() =>
  import("./CompareAnswers").then((m) => ({ default: m.CompareAnswers }))
);
const StudioPanel = lazy(() =>
  import("./CreationPanel").then((m) => ({ default: m.StudioPanel }))
);
const TemplatePanel = lazy(() =>
  import("./CreationPanel").then((m) => ({ default: m.TemplatePanel }))
);
const ContextPanel = lazy(() =>
  import("./ContextPanel").then((m) => ({ default: m.ContextPanel }))
);
import { getGlobalAudioModels, getGlobalImageModels, useModelsCatalog, type CatalogModel } from "../../lib/models";
import { containsOpenUIDSL } from "../MarkdownContent";
import { OpenUITextPart } from "./OpenUITextPart";
import { ThreadSidebar } from "./ThreadSidebar";
import { AgentPicker } from "./AgentPicker";
const AgentStudio = lazy(() =>
  import("./AgentStudio").then((m) => ({ default: m.AgentStudio }))
);
import { messageText, planContext, type ContextRules } from "../../lib/chat/contextPlan";
import { ChatDialog } from "./ChatDialog";
import { ChatComposer } from "./ChatComposer";
import { TextStreams } from "../../lib/chat/textStream";
import { HistoryWindow } from "./HistoryWindow";
import type { HistoryAnchor } from "../../lib/chat/historyLayout";
import { ThreadSearch } from "./ThreadSearch";
import { textReference } from "../../lib/chat/conversation";
import { checkSelection, isCatalogBlocked, strategies } from "../../lib/chat/modelPreferences";
import { ChatRouteDetails } from "./ChatRouteDetails";
import "./chat.css";

function formatDuration(ms?: number): string {
  if (!ms || ms <= 0) return "";
  if (ms < 1000) return `${ms}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

const MessageAttachmentPreview: React.FC = () => {
  const att = useAuiState((s) => s.attachment);
  const imagePart = att.content?.find((p): p is { type: "image"; image: string } => p.type === "image");
  if (imagePart?.image) {
    return (
      <AttachmentPrimitive.Root className="overflow-hidden rounded-xl border z-border bg-[var(--bg-surface)] shadow-2xs max-w-[240px]">
        <img src={imagePart.image} alt={att.name} className="max-h-44 w-auto object-contain" />
      </AttachmentPrimitive.Root>
    );
  }
  return (
    <AttachmentPrimitive.Root className="inline-flex items-center max-w-full break-all gap-1.5 rounded-lg border z-border bg-[var(--bg-surface)] px-2.5 py-1 text-xs z-text-sec">
      <FileText size={12} className="z-text-muted shrink-0" />
      <AttachmentPrimitive.Name />
    </AttachmentPrimitive.Root>
  );
};

const USER_MESSAGE_ATTACHMENT_COMPONENTS = {
  Attachment: MessageAttachmentPreview,
};

const UserMessageTextPart: React.FC<TextMessagePartProps> = ({ text }) => <span>{text}</span>;

const USER_MESSAGE_PARTS_COMPONENTS = {
  Text: UserMessageTextPart,
};

function MessageBranches() {
  return (
    <BranchPickerPrimitive.Root
      hideWhenSingleBranch
      className="inline-flex items-center gap-1 rounded-md border z-border bg-[var(--bg-surface)] px-1.5 mr-1"
    >
      <BranchPickerPrimitive.Previous aria-label="上一分支" className="px-2 disabled:opacity-30">
        ‹
      </BranchPickerPrimitive.Previous>
      <span className="font-mono-num text-[11px]">
        <BranchPickerPrimitive.Number /> / <BranchPickerPrimitive.Count />
      </span>
      <BranchPickerPrimitive.Next aria-label="下一分支" className="px-2 disabled:opacity-30">
        ›
      </BranchPickerPrimitive.Next>
    </BranchPickerPrimitive.Root>
  );
}

const UserMessageRow: React.FC = React.memo(() => {
  const { openPanel } = useContext(ChatMessageViewContext);
  const msg = useAuiState(s => s.message);
  const question = useMemo(() => messageText(msg).trim(), [msg]);
  return (
    <MessagePrimitive.Root className="group flex w-full max-w-[820px] flex-col items-end py-2 mx-auto">
      <div className="flex flex-col items-end gap-1.5 max-w-[88%]">
        <MessagePrimitive.Attachments components={USER_MESSAGE_ATTACHMENT_COMPONENTS} />
        <div className="chat-bubble">
          <MessagePrimitive.Parts components={USER_MESSAGE_PARTS_COMPONENTS} />
        </div>
      </div>

      <div className="chat-actions mt-1 flex flex-wrap justify-end items-center gap-1 opacity-0 group-hover:opacity-100 transition-opacity">
        <MessageBranches />
        <ActionBarPrimitive.Root className="flex items-center gap-1 text-[11px] z-text-muted">
          <ActionBarPrimitive.Copy className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--bg-muted)] hover:z-text cursor-pointer">
            <Copy size={11} />
            <span>复制</span>
          </ActionBarPrimitive.Copy>
          <ActionBarPrimitive.Edit className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--bg-muted)] hover:z-text cursor-pointer">
            <Edit3 size={11} />
            <span>编辑并分叉</span>
          </ActionBarPrimitive.Edit>
          {question && <button type="button" className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--bg-muted)]"
            onClick={() => openPanel({ kind: "compare", id: msg.id, question })}>
            <Columns2 size={12} />对比回答
          </button>}
        </ActionBarPrimitive.Root>
      </div>
    </MessagePrimitive.Root>
  );
});

const EditUserComposer: React.FC = React.memo(() => {
  return (
    <MessagePrimitive.Root className="flex w-full max-w-[820px] flex-col items-end py-2 mx-auto">
      <ComposerPrimitive.Root className="w-full max-w-[78ch] rounded-2xl border z-border-strong p-surface p-3 space-y-2.5">
        <ComposerPrimitive.Input
          autoFocus
          className="w-full resize-none bg-transparent text-sm z-text outline-none min-h-[60px]"
        />
        <div className="flex items-center justify-end gap-2">
          <ComposerPrimitive.Cancel className="rounded-lg border z-border px-3 py-1 text-xs z-text-sec hover:bg-[var(--bg-muted)] cursor-pointer">
            取消
          </ComposerPrimitive.Cancel>
          <ComposerPrimitive.Send className="rounded-lg z-primary-btn px-3 py-1 text-xs font-medium cursor-pointer">
            保存并分叉重新生成
          </ComposerPrimitive.Send>
        </div>
      </ComposerPrimitive.Root>
    </MessagePrimitive.Root>
  );
});

type WorkPanel = { kind: "compare"; id: string; question: string } | { kind: "context" } |
  { kind: "template"; asset?: UserAsset } | { kind: "studio"; text: string };

interface ChatMessageViewContextValue {
  openPanel: (panel: WorkPanel) => void;
  rules?: ContextRules;
  themeMode: "light" | "dark";
  openPicker: (target: PickerTarget) => void;
  memory?: ChatRuntimeConfig["memory"];
}

const ChatMessageViewContext = createContext<ChatMessageViewContextValue>({
  themeMode: "dark",
  openPicker: () => {},
  openPanel: () => {},
});

interface AssistantMessagePartsContextValue {
  themeMode: "light" | "dark";
  showSource: boolean;
  isRunning: boolean;
}

const AssistantMessagePartsContext = createContext<AssistantMessagePartsContextValue>({
  themeMode: "dark",
  showSource: false,
  isRunning: false,
});

const AssistantTextPart: React.FC<TextMessagePartProps> = (partProps) => {
  const { themeMode, showSource } = useContext(AssistantMessagePartsContext);
  return <OpenUITextPart {...partProps} themeMode={themeMode} showSource={showSource} />;
};

const AssistantEmptyPart: React.FC = () => {
  const { isRunning } = useContext(AssistantMessagePartsContext);
  if (!isRunning) return null;
  return (
    <div className="flex items-center gap-2 text-xs z-text-muted py-1">
      <span className="h-2 w-2 rounded-full bg-emerald-500 animate-pulse" />
      <span>正在连接网关推理引擎...</span>
    </div>
  );
};

const AssistantToolFallbackPart: React.FC<ToolCallMessagePartProps> = ({ toolName, status }) => (
  <div className="my-1 inline-flex items-center gap-2 rounded-lg border z-border bg-[var(--bg-surface)] px-2.5 py-1 text-xs z-text-sec">
    <span className={`h-1.5 w-1.5 rounded-full ${status.type === "running" ? "animate-ping bg-sky-500" : "bg-emerald-500"}`} />
    <span>{status.type === "running" ? `正在检索数据 (${toolName})...` : `数据已就绪 (${toolName})`}</span>
  </div>
);

const ASSISTANT_MESSAGE_PARTS_COMPONENTS = {
  Text: AssistantTextPart,
  Empty: AssistantEmptyPart,
  tools: {
    Fallback: AssistantToolFallbackPart,
  },
};

const AssistantMessageRow: React.FC = React.memo(() => {
  const { themeMode, openPicker, openPanel, memory, rules } = useContext(ChatMessageViewContext);
  const aui = useAui();
  const msg = useAuiState((s) => s.message);
  const isLast = useAuiState((s) => s.message.isLast);
  const [showSource, setShowSource] = useState(false);
  const [copied, setCopied] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);

  const isRunning = msg.status?.type === "running";
  const partsContextValue = useMemo<AssistantMessagePartsContextValue>(
    () => ({ themeMode, showSource, isRunning }),
    [themeMode, showSource, isRunning],
  );
  const customMeta = ((msg.metadata as { custom?: ChatMessageCustomMeta } | undefined)?.custom || {}) as ChatMessageCustomMeta;

  const plainText = messageText(msg);

  const hasOpenUI = !customMeta.comparison && containsOpenUIDSL(plainText);
  const errorOnly = msg.status?.type === "incomplete" && msg.status.reason === "error" && msg.status.error === plainText;

  const formattedTime = formatDuration(customMeta.latencyMs);

  const handleCopy = async () => {
    try {
      setCopyFailed(false);
      await navigator.clipboard.writeText(plainText);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      setCopyFailed(true);
    }
  };

  return (
    <MessagePrimitive.Root className="group flex w-full max-w-[820px] flex-col py-2.5 mx-auto">
      <div className="w-full space-y-2.5">
        <div className="flex items-center justify-between gap-2 text-[11px] z-text-muted">
          <div className="flex items-center gap-2">
            <span className="chat-avatar">
              <Bot size={16} className={isRunning ? "animate-pulse" : ""} />
            </span>
            <span className="break-all text-[13px] font-medium z-text-sec">
              {customMeta.model || "Copilot"}
              {customMeta.provider && " · " + customMeta.provider}
            </span>
            {customMeta.comparison && <span>对比回答 · 仅问题正文</span>}
            {customMeta.isOfflineFallback && (
              <span className="rounded-md border z-pill-warn px-1.5 py-0.5 text-[10px] font-medium">离线诊断兜底</span>
            )}
            {formattedTime && <span className="font-mono-num opacity-75">· {formattedTime}</span>}
          </div>
          {isRunning && (
            <span className="inline-flex items-center gap-1.5 text-[11px] z-text-sec">
              <span className="h-1.5 w-1.5 rounded-full bg-emerald-500 animate-ping" />
              <span>生成中</span>
            </span>
          )}
        </div>

        <div className="sm:pl-9 space-y-2.5">
          {customMeta.comparison ? <div className="whitespace-pre-wrap break-words">{plainText}</div> : !errorOnly && (
            <AssistantMessagePartsContext.Provider value={partsContextValue}>
              <MessagePrimitive.Parts components={ASSISTANT_MESSAGE_PARTS_COMPONENTS} />
            </AssistantMessagePartsContext.Provider>
          )}
          {!isRunning && customMeta.routing && <ChatRouteDetails record={customMeta.routing} />}
          {copyFailed && (
            <p role="alert" className="text-xs z-text-sec">
              无法写入剪贴板，请选中文本复制。
            </p>
          )}

          {msg.status?.type === "incomplete" && msg.status.reason !== "error" && (
            <p className="text-xs z-text-sec">已停止生成，可以重试或换模型。</p>
          )}
          {msg.status?.type === "incomplete" && msg.status.reason === "error" && (
            <div className="max-w-[78ch] rounded-xl border z-pill-danger px-3 py-2 text-xs">
              请求执行中断：
              {typeof msg.status.error === "string" ? msg.status.error : "上游响应异常，可点击下方重试或切换模型"}
            </div>
          )}

          <div
            className={`chat-actions flex flex-wrap items-center justify-between gap-2 pt-1 text-[11px] z-text-muted transition-opacity ${
              isLast ? "opacity-100" : "opacity-0 group-hover:opacity-100"
            }`}
          >
            <div className="flex flex-wrap items-center gap-1">
              <MessageBranches />
              <button
                type="button"
                onClick={handleCopy}
                className="inline-flex items-center gap-1 px-2 py-1 rounded-md hover:bg-[var(--bg-muted)] hover:z-text transition cursor-pointer"
                disabled={!plainText}
                title="复制全文"
              >
                {copied ? (
                  <>
                    <Check size={12} className="text-emerald-500" />
                    <span className="text-emerald-600 dark:text-emerald-400 font-medium">已复制</span>
                  </>
                ) : (
                  <>
                    <Copy size={12} />
                    <span>复制</span>
                  </>
                )}
              </button>

              {!isRunning && (
                <>
                  <button
                    type="button"
                    className="inline-flex items-center gap-1 px-2 py-1 rounded-md hover:bg-[var(--bg-muted)] cursor-pointer"
                    onClick={() =>
                      aui.message().reload({
                        runConfig: {
                          custom: {
                            overrideChoice:
                              customMeta.retryChoice ||
                              (customMeta.model && !customMeta.isOfflineFallback
                                ? { id: customMeta.model, provider: customMeta.provider }
                                : undefined),
                            retryToken: customMeta.onceToken,
                          },
                        },
                      })
                    }
                  >
                    <RefreshCw size={12} />
                    重试
                  </button>
                  <button
                    type="button"
                    className="inline-flex items-center gap-1 px-2 py-1 rounded-md hover:bg-[var(--bg-muted)] cursor-pointer"
                    onClick={(e) =>
                      openPicker({
                        anchor: e.currentTarget,
                        retryImages: hasChatFiles(planContext(aui.thread().getState().messages.slice(0, msg.index), memory, rules).messages),
                        retry: (choice) => aui.message().reload({ runConfig: { custom: { overrideChoice: choice } } }),
                      })
                    }
                  >
                    换模型
                    <ChevronDown size={11} />
                  </button>
                </>
              )}

              {!isRunning && !errorOnly && plainText.trim().length > 0 && (
                <>
                  <QuickSaveAssetButton
                    label="收藏"
                    savedLabel="已存"
                    buildPayload={() => ({
                      type: "prompt",
                      sub_type: "general",
                      title:
                        plainText
                          .trim()
                          .split("\n")[0]
                          .replace(/^#+\s*/, "")
                          .slice(0, 36) || "Copilot 回答",
                      content: plainText.trim(),
                      source: "chat",
                    })}
                  />
                  <button
                    type="button"
                    onClick={() => openPanel({ kind: "studio", text: plainText })}
                    className="inline-flex items-center gap-1 px-2 py-1 rounded-md hover:bg-[var(--bg-muted)] hover:z-text transition cursor-pointer"
                    title="编辑并送到图像、视频、语音或短剧工坊"
                  >
                    <Clapperboard size={12} />
                    <span>送到工坊</span>
                  </button>
                </>
              )}
            </div>

            {hasOpenUI && (
              <button
                type="button"
                data-chat-persist={showSource || undefined}
                onClick={() => setShowSource((v) => !v)}
                className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border z-border bg-[var(--bg-surface)] hover:bg-[var(--bg-muted)] hover:z-text transition cursor-pointer"
              >
                <Code2 size={12} />
                <span>{showSource ? "渲染视图" : "DSL 源码"}</span>
              </button>
            )}
          </div>
        </div>
      </div>
    </MessagePrimitive.Root>
  );
});

const THREAD_MESSAGE_COMPONENTS = {
  UserMessage: UserMessageRow,
  EditComposer: EditUserComposer,
  AssistantMessage: AssistantMessageRow,
};

function useNarrowScreen() {
  const [narrow, setNarrow] = useState(() => window.matchMedia("(max-width: 960px)").matches);
  useEffect(() => {
    const media = window.matchMedia("(max-width: 960px)");
    const update = () => setNarrow(media.matches);
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, []);
  return narrow;
}

function ContextUsage({ limit }: { limit?: number }) {
  const count = useAuiState((s) => s.thread.messages.length);
  const tokens = useAuiState((s) => s.thread.messages.at(-1)?.metadata?.custom?.promptTokens);
  return (
    <div className="space-y-1">
      <p>当前分支共 {count} 条消息</p>
      {typeof tokens === "number" && tokens > 0 && <p>上次请求输入 {tokens.toLocaleString()} tokens</p>}
      {!!limit && limit > 0 && <p>所选模型上下文上限 {limit.toLocaleString()} tokens</p>}
    </div>
  );
}

const promptTypes: UserAsset["type"][] = ["prompt"];
const assetTypes: UserAsset["type"][] = ["prompt", "image", "character", "scene", "prop", "text", "file"];

interface ChatWorkspaceInnerProps {
  streams: TextStreams;
  themeMode: "light" | "dark";
  historyErrors: Set<string>;
  config: ChatRuntimeConfig;
  onUpdateConfig: (updater: (prev: ChatRuntimeConfig) => ChatRuntimeConfig) => void;
  customModels: string[];
  media: CatalogModel[];
  runtimeConfig: React.RefObject<ChatRuntimeConfig>;
  catalogState: { loading: boolean; error?: string; accessDenied?: boolean; checkedAt?: string };
  refresh: () => void;
}

const ChatWorkspaceInner: React.FC<ChatWorkspaceInnerProps> = ({
  themeMode,
  streams,
  config: base,
  historyErrors,
  onUpdateConfig,
  customModels,
  media,
  runtimeConfig,
  catalogState,
  refresh,
}) => {
  const aui = useAui();

  const root = useRef<HTMLDivElement>(null);
  const narrow = useNarrowScreen();
  const [drawer, setDrawer] = useState(false);
  const threadId = useAuiState((s) => s.threadListItem.id);
  const remoteId = useAuiState((s) => s.threadListItem.remoteId);
  const title = useAuiState((s) => s.threadListItem.title) || "新对话";
  const failed = !!remoteId && historyErrors.has(remoteId);
  const loadingHistory = useAuiState((s) => s.thread.isLoading);
  const switchError = useAuiState((s) => s.threads.switchError);
  const switchingFailed = !!switchError;
  const [leaving, setLeaving] = useState<string>();
  React.useLayoutEffect(() => { setLeaving(undefined); }, [threadId, switchError]);
  const switchThread = useCallback((id?: string, search = false) => {
    // 列表先响应点击，目标会话异步挂载。这段时间不能把新文字写到仍可见的旧草稿。
    const list = aui.threads();
    const current = list.getState();
    const same = id ? id === threadId || id === remoteId : current.newThreadId === current.mainThreadId;
    setLeaving(same ? undefined : threadId);
    if (id) list.switchToThread(id, search ? { unarchive: false } : undefined);
    else list.switchToNewThread();
  }, [aui, remoteId, threadId]);
  const [notice, setNotice] = useState("");
  const positions = useRef(new Map<string, HistoryAnchor>());
  const [target, setTarget] = useState<{ thread: string; message: string }>();
  const [fullThread, setFullThread] = useState<string>();
  useEffect(() => setFullThread(undefined), [threadId]);
  const located = useCallback((found: boolean) => {
    setTarget(undefined);
    if (!found) setNotice("无法定位该消息，请确认分支存在且已停止生成");
  }, []);
  const [details, setDetails] = useState(false);
  const [agentMenu, setAgentMenu] = useState(false);
  const [searchMode, setSearchMode] = useState<"search" | "reference">();
  const [activity, setActivity] = useState(new Map<string, Date>());
  useEffect(
    () =>
      aui.on({ scope: "*", event: "thread.runStart" }, ({ threadId }) => {
        const now = new Date();
        setActivity((prev) => new Map(prev).set(threadId, now));
      }),
    [aui],
  );

  const [panel, setPanel] = useState<WorkPanel>();
  const [templateVault, setTemplateVault] = useState(false);
  const [contexts, setContexts] = useState(new Map<string, ContextRules>());
  const rules = contexts.get(threadId);
  const generating = useAuiState(s => s.thread.isRunning);
  React.useLayoutEffect(() => { setPanel(undefined); setTemplateVault(false); }, [threadId]);
  // 资产库传来的系统提示只影响目标会话。切换到自带提示的 Agent 时保留原选择。
  const [prompts, setPrompts] = useState(new Map<string, UserAsset>());
  const prompt = prompts.get(threadId);
  const scoped = useMemo(
    () => ({ ...base, contextRules: rules, systemPrompt: prompt ? prompt.content || prompt.description : base.systemPrompt }),
    [base, prompt, rules],
  );
  const [presets, setPresets] = useState<ServerChatPreset[]>();
  const [presetLoadFailed, setPresetLoadFailed] = useState(false);
  const [presetLoad, setPresetLoad] = useState(0);
  const catalogBlocked = isCatalogBlocked(scoped.catalog, catalogState.error, catalogState.accessDenied);
  const {
    config,
    choice,
    conflict,
    policy,
    activePresetId,
    activePreset,
    picker,
    setPicker,
    change,
    selectPreset: handleSelectPreset,
    choose,
    temporary,
    once,
    saveError,
  } = useChatSelection(
    scoped,
    runtimeConfig,
    presets,
    customModels,
    catalogBlocked ? [] : media,
    catalogState.accessDenied ? catalogState.error : undefined,
  );
  const configureAccess = catalogState.accessDenied ? () => {
    setPicker(undefined);
    setDetails(true);
  } : undefined;
  const [showPresetModal, setShowPresetModal] = useState(false);
  const [vaultPickerOpen, setVaultPickerOpen] = useState(false);
  const [remixes, setRemixes] = useState(new Map<string, PendingChatRemix>());
  const pendingRemix = remixes.get(threadId);
  const setRemix = useCallback(
    (value?: PendingChatRemix) => {
      setRemixes((prev) => {
        const next = new Map(prev);
        if (value) next.set(threadId, value);
        else next.delete(threadId);
        return next;
      });
    },
    [threadId],
  );
  const { organization } = policy.prefs;
  const sidebarOpen = narrow ? drawer : !organization.collapsed;
  const model = checkSelection(policy, choice);

  function selectAgent(id: string) {
    handleSelectPreset(id);
    if (id)
      change((p) => ({
        ...p,
        organization: {
          ...p.organization,
          recentAgents: [id, ...p.organization.recentAgents.filter((v) => v !== id)].slice(0, 4),
        },
      }));
    setAgentMenu(false);
  }

  const cite = useCallback(
    (kind: string, name: string, text: string) => {
      const attachment = textReference(kind, name, text);
      if (!attachment) {
        setNotice("此项没有可引用的文字");
        return;
      }
      void aui
        .composer()
        .addAttachment(attachment)
        .catch(() => setNotice("添加引用失败，请重试"));
    },
    [aui],
  );

  const applyUserAssetToChat = useCallback(
    (asset: UserAsset) => {
      if (asset.type === "prompt" && asset.sub_type === "chat_system" && (asset.content || asset.description)) {
        setPrompts((prev) => new Map(prev).set(threadId, asset));
      } else if (asset.type === "image" && asset.url) {
        void aui
          .composer()
          .addAttachment({
            type: "image",
            contentType: asset.mime_type || "image/*",
            name: asset.title || "参考图",
            content: [{ type: "image", image: asset.url }],
          })
          .catch(() => setNotice("添加图片失败，请重试"));
      } else {
        cite("资产", asset.title, asset.content || asset.description || "");
      }
    },
    [aui, cite, threadId],
  );

  useEffect(() => {
    const pendingVault = consumePendingAssetDispatch("chat");
    if (pendingVault?.asset) {
      applyUserAssetToChat(pendingVault.asset);
    }
    const onVaultDispatch = (ev: Event) => {
      const payload = (ev as CustomEvent<AssetDispatchPayload>).detail;
      if (payload?.target === "chat" && payload.asset) {
        consumePendingAssetDispatch("chat");
        applyUserAssetToChat(payload.asset);
      }
    };
    window.addEventListener(ASSET_DISPATCH_EVENT, onVaultDispatch);
    return () => window.removeEventListener(ASSET_DISPATCH_EVENT, onVaultDispatch);
  }, [applyUserAssetToChat]);

  useEffect(() => {
    let current = true;
    setPresetLoadFailed(false);
    setPresets(undefined);
    fetchServerChatPresets()
      .then((list) => { if (current) setPresets(list); })
      .catch(() => {
        if (current) {
          setPresetLoadFailed(true);
          setPresets([]);
        }
      });
    return () => { current = false; };
  }, [presetLoad]);

  useEffect(() => {
    const initial = consumePendingChatRemix();
    if (initial) setRemix(initial);
    const onRemix = (e: Event) => {
      const detail = (e as CustomEvent<PendingChatRemix>).detail;
      consumePendingChatRemix();
      if (detail) setRemix(detail);
    };
    window.addEventListener(CHAT_REMIX_EVENT, onRemix);
    return () => window.removeEventListener(CHAT_REMIX_EVENT, onRemix);
  }, [setRemix]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((vaultPickerOpen || templateVault) && e.key === "Escape" && !e.isComposing) {
        setVaultPickerOpen(false);
        setTemplateVault(false);
        return;
      }
      if (
        e.defaultPrevented ||
        e.isComposing ||
        !root.current?.getClientRects().length ||
        document.querySelector("dialog[open]") ||
        vaultPickerOpen || templateVault
      )
        return;
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "f" && !e.shiftKey) {
        // 交给浏览器原生查找，同时把未挂载的历史加入可查找范围。
        setFullThread(threadId);
      }
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "f" && e.shiftKey) {
        e.preventDefault();
        setSearchMode("search");
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [vaultPickerOpen, templateVault, threadId]);

  useEffect(() => {
    const viewport = window.visualViewport;
    const resize = () => {
      const node = root.current;
      if (!node || !viewport) return;
      const height = viewport.height + viewport.offsetTop - node.getBoundingClientRect().top;
      node.style.maxHeight = narrow && viewport.scale === 1 && height > 0 ? height + "px" : "";
    };
    resize();
    viewport?.addEventListener("resize", resize);
    viewport?.addEventListener("scroll", resize);
    return () => {
      viewport?.removeEventListener("resize", resize);
      viewport?.removeEventListener("scroll", resize);
    };
  }, [narrow]);

  useEffect(() => {
    // 主路由会保留 Chat 组件，切走时主动退出浏览器顶层弹窗。
    const closeOverlays = () => {
      if (location.hash.startsWith("#/chat")) return;
      setPicker(undefined);
      setSearchMode(undefined);
      setDrawer(false);
      setAgentMenu(false);
      setShowPresetModal(false);
      setVaultPickerOpen(false);
      setDetails(false);
      setPanel(undefined);
      setTemplateVault(false);
    };
    window.addEventListener("hashchange", closeOverlays);
    return () => window.removeEventListener("hashchange", closeOverlays);
  }, [setPicker]);

  React.useLayoutEffect(() => {
    aui.composer().setRunConfig({
      custom: { snapshot: () => config, remixImageUrl: pendingRemix?.imageUrl, remixMode: "edit" },
    });
  }, [aui, config, pendingRemix, threadId]);

  const handleImportJson = useCallback(
    async (file: File) => {
      try {
        const text = await file.text();
        const parsed = JSON.parse(text);
        const conversations = Array.isArray(parsed) ? parsed : parsed.conversations || [parsed];
        await importServerConversations({ conversations });
        await aui.threads().reload();
      } catch {
        setNotice("导入失败，请检查 JSON 会话文件");
      }
    },
    [aui],
  );

  const sidebar = (
    <ThreadSidebar
      activity={activity}
      organization={organization}
      change={change}
      presets={presets}
      selectAgent={selectAgent}
      switchThread={switchThread}
      dismiss={() => setDrawer(false)}
      importJson={handleImportJson}
      search={() => {
        setDrawer(false);
        setSearchMode("search");
      }}
    />
  );

  // 目录刷新、收藏和临时选模不改变消息上下文，避免逐条渲染历史记录。
  const messageViewContextValue = useMemo(() => ({
    themeMode, openPicker: setPicker, openPanel: setPanel, memory: config.memory, rules,
  }), [themeMode, setPicker, config.memory, rules]);

  return (
    <div ref={root} className="chat-studio">
      {sidebarOpen &&
        (narrow ? (
          <ChatDialog title="会话" variant="drawer" close={() => setDrawer(false)}>
            {sidebar}
          </ChatDialog>
        ) : (
          sidebar
        ))}
      <main className="flex flex-1 flex-col min-w-0 h-full relative">
        <header className="chat-header">
          <button
            className="chat-icon"
            aria-expanded={sidebarOpen}
            onClick={() =>
              narrow
                ? setDrawer(!drawer)
                : change((p) => ({ ...p, organization: { ...p.organization, collapsed: sidebarOpen } }))
            }
            title={sidebarOpen ? "收起会话列表" : "展开会话列表"}
          >
            {sidebarOpen ? <PanelLeftClose size={17} /> : <PanelLeftOpen size={17} />}
          </button>
          <h1 className="flex-1 truncate font-medium" title={title}>
            {title}
          </h1>
          {fullThread === threadId && (
            <button className="text-xs z-text-sec" onClick={() => setFullThread(undefined)}>
              恢复按需显示
            </button>
          )}
          {!sidebarOpen && (
            <>
              <button className="chat-icon" aria-label="搜索会话" onClick={() => setSearchMode("search")}>
                <Search size={16} />
              </button>
              <button className="chat-icon" aria-label="新对话" onClick={() => switchThread()}>
                <SquarePen size={16} />
              </button>
            </>
          )}
          <button className="chat-icon" aria-label="管理上下文" title="管理上下文" aria-pressed={!!rules}
            disabled={generating || loadingHistory || failed || !!leaving} onClick={() => setPanel({ kind: "context" })}>
            <Layers3 size={17} />
          </button>
          <button className="chat-icon" aria-label="对话详情" title="对话详情" onClick={() => setDetails(true)}>
            <Info size={17} />
          </button>
        </header>

        {picker && (
          <ChatModelPicker
            choice={choice}
            policy={policy}
            change={change}
            temporary={temporary}
            loading={catalogState.loading}
            error={catalogState.error}
            checkedAt={catalogState.checkedAt}
            configureAccess={configureAccess}
            refresh={refresh}
            anchor={picker.anchor}
            once={once}
            retry={!!picker.retry}
            agent={activePreset && !activePreset.is_builtin && !activePreset.settings ? activePreset.id : undefined}
            close={() => setPicker(undefined)}
            choose={choose}
          />
        )}

        {(saveError || catalogState.error || (!catalogState.loading && conflict)) && (
          <div
            role="status"
            className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b z-border px-4 py-2 text-xs text-[var(--pill-warn-text)]"
          >
            <span>{catalogState.error || saveError || conflict}</span>
            {configureAccess ? (
              <button className="font-medium underline underline-offset-4" onClick={configureAccess}>
                配置授权
              </button>
            ) : !catalogState.error && (
              <button className="underline" onClick={(e) => setPicker({ anchor: e.currentTarget })}>
                选择模型
              </button>
            )}
            {catalogState.error && (
              <button className="underline underline-offset-4" disabled={catalogState.loading} onClick={refresh}>
                重试
              </button>
            )}
          </div>
        )}
        {(notice || switchingFailed) && (
          <div className="chat-warning" role="alert">
            {notice || "会话打开失败，请从列表重新选择"}
            {notice && (
              <button className="chat-icon" aria-label="关闭通知" onClick={() => setNotice("")}>
                <X size={14} />
              </button>
            )}
          </div>
        )}
        <ThreadPrimitive.Root className="flex flex-1 flex-col min-h-0 relative">
          <ThreadPrimitive.ViewportProvider>
            <div className="chat-log" tabIndex={0} role="region" aria-label="消息记录">
              {loadingHistory ? (
                <div className="chat-welcome" role="status">
                  正在加载消息…
                </div>
              ) : failed ? (
                <div className="chat-welcome" role="alert">
                  <h2>历史消息加载失败</h2>
                  <button
                    className="chat-primary"
                    onClick={() =>
                      void aui
                        .threads()
                        .reloadMainThread()
                        .catch(() => setNotice("重新加载失败"))
                    }
                  >
                    重新加载
                  </button>
                </div>
              ) : (
                <ThreadPrimitive.Empty>
                  <div className="chat-welcome">
                    <span className="chat-mark">
                      <Sparkles size={26} />
                    </span>
                    <h2>今天想聊些什么？</h2>
                    <p>和 {activePreset?.name || "Copilot"} 一起分析问题、整理资料或构思新作品。</p>
                    <div className="flex items-center gap-2">
                      <button onClick={() => setVaultPickerOpen(true)}>
                        <FolderHeart size={15} />
                        引用资产
                      </button>
                      <button onClick={() => setSearchMode("reference")}>
                        <Search size={15} />
                        引用历史
                      </button>
                    </div>
                  </div>
                </ThreadPrimitive.Empty>
              )}

              <ChatMessageViewContext.Provider value={messageViewContextValue}>
                <HistoryWindow
                  key={threadId}
                  threadId={threadId}
                  positions={positions.current}
                  full={fullThread === threadId}
                  target={target?.thread === remoteId ? target?.message : undefined}
                  onLocated={located}
                  components={THREAD_MESSAGE_COMPONENTS}
                />
              </ChatMessageViewContext.Provider>
            </div>
          </ThreadPrimitive.ViewportProvider>

          {!failed && (
            <div className="chat-dock">
              {prompt && (
                <div className="chat-remix">
                  <span className="truncate flex-1">
                    系统提示 · {prompt.title}
                    {activePreset?.system_prompt && "（当前 Agent 已覆盖）"}
                  </span>
                  <button
                    className="chat-icon"
                    aria-label="移除系统提示"
                    onClick={() =>
                      setPrompts((prev) => {
                        const next = new Map(prev);
                        next.delete(threadId);
                        return next;
                      })
                    }
                  >
                    <X size={15} />
                  </button>
                </div>
              )}
              {pendingRemix && (
                <div className="chat-remix">
                  <img src={pendingRemix.imageUrl} alt="参考图" className="size-9 object-cover rounded" />
                  <span className="truncate flex-1">修图重绘 · {pendingRemix.prompt}</span>
                  <button
                    onClick={() => {
                      void aui
                        .composer()
                        .addAttachment({
                          type: "image",
                          contentType: "image/*",
                          name: "参考图",
                          content: [{ type: "image", image: pendingRemix.imageUrl }],
                        })
                        .then(() => setRemix())
                        .catch(() => setNotice("添加图片失败"));
                    }}
                  >
                    改为带图对话
                  </button>
                  <button className="chat-icon" aria-label="移除参考图" onClick={() => setRemix()}>
                    <X size={15} />
                  </button>
                </div>
              )}
              <ChatComposer
                stopStream={() => streams.stop(aui.thread().getState().messages.at(-1)?.id)}
                key={threadId}
                presets={presets}
                conflict={conflict}
                loading={loadingHistory}
                leaving={leaving === threadId}
                newThread={switchThread}
                editingImage={!!pendingRemix}
                openTemplates={() => setPanel({ kind: "template" })}
                openAssets={() => setVaultPickerOpen(true)}
                openHistory={() => setSearchMode("reference")}
                citeAgent={(p) => cite("Agent", p.name, p.description || p.name)}
                onSend={() => {
                  if (pendingRemix) setRemix();
                }}
                selectors={
                  <>
                    <button
                      type="button"
                      className="chat-agent"
                      aria-label="选择 Agent"
                      title={activePreset?.name || "选择 Agent"}
                      onClick={() => setAgentMenu(true)}
                    >
                      <Bot size={16} />
                      <span className="truncate">{activePreset?.name || (activePresetId ? "不可用" : "Copilot")}</span>
                      <ChevronDown size={12} />
                    </button>
                    <ModelTrigger choice={choice} policy={policy} once={once} open={(anchor) => setPicker({ anchor })} />
                  </>
                }
              />
              <div className="chat-source">
                <span>
                  {once
                    ? "仅下一条"
                    : config.source === "session"
                      ? "会话设置"
                      : config.source === "agent"
                        ? "Agent 默认"
                        : "全局默认"}
                  {" · "}
                  {model.automatic ? "智能路由 · " + strategies[policy.prefs.strategy] : choice.id === "auto" ? "供应商 auto" : "固定模型"}
                </span>
                {(once || config.source === "session") && <button onClick={() => choose()}>恢复 Agent 默认</button>}
                {rules && <button disabled={generating} onClick={() => setPanel({ kind: "context" })}>自定义上下文</button>}
                {temporary && <span>偏好仅在本页生效</span>}
              </div>
            </div>
          )}
        </ThreadPrimitive.Root>
      </main>

      {panel?.kind === "context" && (
        <Suspense fallback={null}>
          <ContextPanel config={config} close={() => setPanel(undefined)}
            apply={next => {
              setContexts(prev => {
                const copy = new Map(prev);
                if (next.summary || next.turns || next.pinned.length || next.excluded.length) copy.set(threadId, next);
                else copy.delete(threadId);
                return copy;
              });
              setPanel(undefined);
            }} />
        </Suspense>
      )}
      {panel?.kind === "compare" && config.policy && (
        <Suspense fallback={null}>
          <CompareAnswers id={panel.id} question={panel.question}
            policy={config.policy} apiKey={config.apiKey} refresh={refresh} close={() => setPanel(undefined)} />
        </Suspense>
      )}
      {panel?.kind === "studio" && (
        <Suspense fallback={null}>
          <StudioPanel initial={panel.text} close={() => setPanel(undefined)} />
        </Suspense>
      )}
      {panel?.kind === "template" && (
        <Suspense fallback={null}>
          <TemplatePanel asset={panel.asset} openVault={() => {
            setPanel(undefined);
            setTemplateVault(true);
          }} close={() => setPanel(undefined)} />
        </Suspense>
      )}
      {templateVault && <AssetVaultPickerModal allowedTypes={promptTypes} defaultType="prompt" open
        title="选择提示词模板" onClose={() => setTemplateVault(false)}
        onSelect={asset => setPanel({ kind: "template", asset })} />}

      {searchMode && (
        <ThreadSearch
          locate={(thread, message) => {
            setTarget(message ? { thread, message } : undefined);
            switchThread(thread, true);
          }}
          close={() => setSearchMode(undefined)}
          reference={searchMode === "reference" ? (hit) => cite("会话", hit.conversation_title, hit.snippet) : undefined}
        />
      )}

      {agentMenu && (
        <AgentPicker
          presets={presets}
          activeId={activePresetId}
          failed={presetLoadFailed}
          retry={() => setPresetLoad(n => n + 1)}
          choose={selectAgent}
          close={() => setAgentMenu(false)}
          manage={() => {
            setAgentMenu(false);
            setShowPresetModal(true);
          }}
        />
      )}

      {details && (
        <ChatDialog title="对话详情" close={() => setDetails(false)} variant="details">
          <div className="space-y-5">
            <h3 className="break-all font-medium text-base">{title}</h3>
            <label className="flex gap-2 items-center">
              <input
                type="checkbox"
                checked={fullThread === threadId}
                onChange={(e) => setFullThread(e.target.checked ? threadId : undefined)}
              />
              展开全部消息，便于浏览器查找和跨段复制（长会话较慢）
            </label>
            <ContextUsage limit={model.automatic ? undefined : model.row?.capabilities.context_tokens} />
            <div className="space-y-1 break-all">
              <p>Agent · {activePreset?.name || (activePresetId ? "预设不可用" : "OpenUI Copilot")}</p>
              <p>
                下一条 ·{" "}
                {model.automatic ? "智能路由" : [choice.id, choice.provider || model.row?.provider].filter(Boolean).join(" · ")}
              </p>
              {!model.automatic && model.row?.capabilities.tools && <p>目录标记为支持工具调用</p>}
            </div>
            <label className="flex gap-2 items-center">
              <input
                type="checkbox"
                checked={config.openuiMode}
                onChange={() => onUpdateConfig((prev) => ({ ...prev, openuiMode: !prev.openuiMode }))}
              />
              优先使用 OpenUI 交互卡片
            </label>
            <form
              className="space-y-2"
              onSubmit={(e) => {
                e.preventDefault();
                const apiKey = String(new FormData(e.currentTarget).get("key") || "").trim();
                if (apiKey !== (config.apiKey || "")) {
                  if (!window.confirm("切换授权会关闭当前页面的所有对话草稿和附件。确认切换？")) return;
                  onUpdateConfig((prev) => ({ ...prev, apiKey, catalog: [], availableChatModels: [] }));
                } else {
                  refresh();
                }
                setDetails(false);
              }}
            >
              <label>
                网关 API Key
                <input
                  type="password"
                  name="key"
                  data-initial={catalogState.accessDenied || undefined}
                  aria-describedby="chat-gateway-hint"
                  autoComplete="off"
                  defaultValue={config.apiKey}
                  className="chat-field w-full mt-2"
                />
              </label>
              <p id="chat-gateway-hint" className="text-xs leading-relaxed z-text-sec">
                {catalogState.accessDenied ? catalogState.error : "留空默认通过管理台直连账号池；填写网关 API Key（sk-gw-*）可按指定分组权限调用。"}
                {" "}仅在当前页面使用，刷新后需重新填写。
                {" "}<a className="underline underline-offset-4" href="#/gateway" target="_blank" rel="noopener noreferrer">管理网关密钥</a>
              </p>
              <button className="chat-primary mt-2">应用授权</button>
            </form>
          </div>
        </ChatDialog>
      )}

      {showPresetModal && (
        <Suspense fallback={null}>
          <AgentStudio
            key={threadId}
            presets={presets || []}
            active={activePreset}
            policy={{ ...policy, unavailable: catalogState.error }}
            apiKey={config.apiKey}
            refresh={refresh}
            close={() => setShowPresetModal(false)}
            onChange={setPresets}
            onUse={(id) => {
              if (threadId === aui.threadListItem().getState().id) selectAgent(id);
              setShowPresetModal(false);
            }}
          />
        </Suspense>
      )}
      <AssetVaultPickerModal
        allowedTypes={assetTypes}
        open={vaultPickerOpen}
        onClose={() => setVaultPickerOpen(false)}
        onSelect={applyUserAssetToChat}
        title="从资产库引用提示词、角色设定或参考图"
      />
    </div>
  );
};

export interface ChatWorkspaceProps {
  themeMode?: "light" | "dark";
}

export const ChatWorkspace: React.FC<ChatWorkspaceProps> = ({ themeMode = "dark" }) => {
  const admin = React.useSyncExternalStore(subscribeAdminIdentity, getStoredAdminToken);
  const identity = useIdentityKey(admin);
  return <ChatAccount key={identity} themeMode={themeMode} />;
};

// 组件键不包含明文授权。管理员变化时连同网关设置一起重置。
function useIdentityKey(identity?: string) {
  return useMemo(() => crypto.getRandomValues(new Uint32Array(4)).join("-"), [identity]);
}

function ChatAccount({ themeMode }: Required<ChatWorkspaceProps>) {
  const { imageModels, audioModels, customModels } = useModelsCatalog({ autoLoad: true });
  const [catalogState, setCatalogState] = useState<ChatWorkspaceInnerProps["catalogState"]>({ loading: true });
  const [refreshId, setRefreshId] = useState(0);

  const [config, setConfig] = useState<ChatRuntimeConfig>(() => ({
    ...resolveSelection(),
    openuiMode: true,
    catalog: [],
    availableChatModels: [],
    availableImageModels: getGlobalImageModels().map((m) => m.id),
    availableAudioModels: getGlobalAudioModels().map((m) => m.id),
  }));

  const media = useMemo(() => {
    const fallbackAudio = audioModels.filter((m) => m.source !== "custom");
    // 填写自定义网关 API Key 时严格以服务端授权目录为准，避免静态本地生图模型越权展示。
    if (config.apiKey?.trim() && config.catalog) {
      return fallbackAudio;
    }
    return [...imageModels, ...audioModels].filter((m) => m.source !== "custom");
  }, [config.apiKey, config.catalog, imageModels, audioModels]);

  const availableImageModels = useMemo(() => {
    const catalogImages = (config.catalog || []).filter((m) => m.kind === "image").map((m) => m.id);
    if (config.apiKey?.trim() && config.catalog) {
      return Array.from(new Set(catalogImages));
    }
    return Array.from(new Set([...catalogImages, ...imageModels.map((m) => m.id)]));
  }, [config.apiKey, config.catalog, imageModels]);

  const availableAudioModels = useMemo(() => {
    return audioModels.map((m) => m.id);
  }, [audioModels]);

  useEffect(() => {
    setConfig((prev) => ({
      ...prev,
      availableImageModels,
      availableAudioModels,
    }));
  }, [availableImageModels.join(","), availableAudioModels.join(",")]);

  useEffect(() => {
    setCatalogState((prev) => prev.accessDenied ? { ...prev, loading: true } : { loading: true });
    const controller = new AbortController();
    let generation = 0;
    let accessDenied = false;
    const refresh = async () => {
      // 已拒绝的授权等待显式重试或切换，避免每次切回页面都重复发送失败请求。
      if (accessDenied) return;
      const current = ++generation;
      try {
        const catalog = await fetchChatCatalog(config.apiKey, controller.signal);
        if (controller.signal.aborted || generation !== current) return;
        setCatalogState({ loading: false, checkedAt: new Date().toLocaleTimeString("zh-CN", { hour12: false }) });
        setConfig((prev) => ({
          ...prev,
          catalog,
          availableChatModels: catalog?.filter((m) => !m.kind).map((m) => m.id) ?? [],
        }));
      } catch (err) {
        if (!controller.signal.aborted && generation === current) {
          accessDenied = err instanceof ChatCatalogError && err.accessDenied;
          if (accessDenied) {
            setConfig((prev) => ({ ...prev, catalog: [], availableChatModels: [] }));
          }
          const error = err instanceof ChatCatalogError ? err.message
            : err instanceof SyntaxError ? "模型目录返回格式异常，请检查网关地址"
            : "无法连接模型目录，请检查网络后重试";
          setCatalogState({ loading: false, error, accessDenied });
        }
      }
    };
    const timer = config.apiKey ? window.setTimeout(refresh, 350) : undefined;
    if (!config.apiKey) void refresh();
    window.addEventListener("focus", refresh);
    window.addEventListener("pool-updated", refresh);
    const interval = window.setInterval(() => {
      if (document.visibilityState === "visible") void refresh();
    }, 60_000);
    return () => {
      controller.abort();
      if (timer !== undefined) window.clearTimeout(timer);
      window.removeEventListener("focus", refresh);
      window.removeEventListener("pool-updated", refresh);
      window.clearInterval(interval);
    };
  }, [config.apiKey, refreshId]);

  const session = useIdentityKey(config.apiKey);
  return (
    <ChatSession
      key={session}
      themeMode={themeMode}
      config={config}
      onUpdateConfig={setConfig}
      customModels={customModels}
      media={media}
      refresh={() => setRefreshId((v) => v + 1)}
      catalogState={catalogState}
    />
  );
}

function ChatSession(props: Omit<ChatWorkspaceInnerProps, "runtimeConfig" | "historyErrors" | "streams">) {
  const configRef = useRef(props.config);
  const [streams] = useState(() => new TextStreams());
  useEffect(() => () => streams.stopAll(), [streams]);
  const chatModelAdapter = useMemo(() => createChatModelAdapter(() => configRef.current, streams), [streams]);
  const attachmentAdapter = useMemo(() => createChatAttachmentAdapter(() => configRef.current.apiKey), []);
  const [historyErrors, setHistoryErrors] = useState(new Set<string>());
  const threadListAdapter = useMemo(
    () =>
      createBackendThreadListAdapter({
        onHistoryLoad: (id, ok) =>
          setHistoryErrors((prev) => {
            if (prev.has(id) === !ok) return prev;
            const next = new Set(prev);
            if (ok) next.delete(id);
            else next.add(id);
            return next;
          }),
        getDefaultModel: () => configRef.current.policy?.prefs.defaultChoice.id || "auto",
      }),
    [],
  );

  const useLocalChatRuntime = useCallback(
    () =>
      useLocalRuntime(chatModelAdapter, {
        adapters: {
          attachments: attachmentAdapter,
        },
      }),
    [chatModelAdapter, attachmentAdapter],
  );

  const runtime = useRemoteThreadListRuntime({
    runtimeHook: useLocalChatRuntime,
    adapter: threadListAdapter,
  });

  return (
    <AssistantRuntimeProvider runtime={runtime}>
      <ChatWorkspaceInner {...props} streams={streams} historyErrors={historyErrors} runtimeConfig={configRef} />
    </AssistantRuntimeProvider>
  );
}
