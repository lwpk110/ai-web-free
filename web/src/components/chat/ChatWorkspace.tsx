import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  ActionBarPrimitive,
  AssistantRuntimeProvider,
  AttachmentPrimitive,
  AuiIf,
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
  Activity,
  Bot,
  Check,
  ChevronDown,
  Clapperboard,
  Code2,
  Copy,
  Edit3,
  FileText,
  FolderHeart,
  Globe,
  ImagePlus,
  KeyRound,
  Layers,
  PanelLeftOpen,
  Paperclip,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  SendHorizontal,
  ShieldAlert,
  Sparkles,
  Square,
  Trash2,
  Wand2,
  Wrench,
  X,
} from "lucide-react";
import {
  deleteServerChatPreset,
  fetchServerChatPresets,
  fetchChatCatalog,
  importServerConversations,
  saveServerChatPreset,
  searchServerChat,
  type ServerChatPreset,
  type ServerSearchHit,
  type UserAsset,
} from "../../api/client";
import {
  AssetVaultPickerModal,
  QuickSaveAssetButton,
} from "../AssetVaultPickerModal";
import {
  ASSET_DISPATCH_EVENT,
  consumePendingAssetDispatch,
  type AssetDispatchPayload,
} from "../../lib/assetBridge";
import {
  CHAT_REMIX_EVENT,
  consumePendingChatRemix,
  type PendingChatRemix,
} from "../../lib/chatRemixBridge";
import { chatModelLabel, resolveSelection } from "../../lib/chat/selection";
import { createChatAttachmentAdapter } from "../../lib/chat/attachments";
import {
  createChatModelAdapter,
  type ChatMessageCustomMeta,
  type ChatRuntimeConfig,
} from "../../lib/chat/chatModelAdapter";
import { createBackendThreadListAdapter } from "../../lib/chat/threadAdapters";
import { dispatchDramaCanvas } from "../../lib/dramaCanvasBridge";
import {
  getGlobalAudioModels,
  getGlobalImageModels,
  useModelsCatalog,
} from "../../lib/models";
import { DEFAULT_CHAT_MODELS } from "../../lib/model-router";
import { OpenUITextPart } from "./OpenUITextPart";
import { ThreadSidebar } from "./ThreadSidebar";

const CHAT_MODEL_STORAGE_KEY = "ai_web_free_chat_model";

function getStoredChatModel(): string {
  try {
    return window.sessionStorage.getItem(CHAT_MODEL_STORAGE_KEY) || "auto";
  } catch {
    return "auto";
  }
}

function formatDuration(ms?: number): string {
  if (!ms || ms <= 0) return "";
  if (ms < 1000) return `${ms}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

interface SlashSkillDef {
  command: string;
  label: string;
  description: string;
  defaultPrompt: string;
  icon: React.ComponentType<{ size?: number; className?: string }>;
}

const SLASH_SKILLS: SlashSkillDef[] = [
  {
    command: "/diagnose",
    label: "诊断平台",
    description: "采集号池/代理/卡密/审计实时遥测，输出 5 类根因分析与诊断卡",
    defaultPrompt:
      "/diagnose 请结合实时平台遥测数据，全面诊断当前号池熔断、账号封禁、403 WAF 拦截、401 过期、429 限流及代理异常的根因，并附带诊断卡片。",
    icon: ShieldAlert,
  },
  {
    command: "/fix",
    label: "修复方案",
    description: "分析可恢复故障并挂载一站式自愈与确认清理工作台",
    defaultPrompt:
      "/fix 请分析当前平台故障并给出分层修复方案（优先安全自愈：切换健康代理、续期过期账号、停用封禁或补充匿名 UUID），并生成一键修复面板。",
    icon: Wrench,
  },
  {
    command: "/openui",
    label: "OpenUI 卡片",
    description: "以纯 Thesys OpenUI Lang 流式构建交互式仪表盘与图表",
    defaultPrompt:
      "/openui 请使用 OpenUI Lang 生成一份包含 CardHeader、PoolOverviewCard、AccountDiagnosticTable 与维护建议 Callout 的号池交互大盘。",
    icon: Sparkles,
  },
  {
    command: "/image",
    label: "AI 图像生成",
    description: "调用图像生成模型（支持 /image [模型] 提示词，缺省 auto 自动选择）",
    defaultPrompt: "/image 一个赛博朋克风格的微缩发光水晶立方体，棚拍微距，8k 高清",
    icon: ImagePlus,
  },
  {
    command: "/voice",
    label: "音色爬虫克隆",
    description: "先查本地系统音色库，未命中则搜索或爬取指定网页音频缓存到本地克隆入库",
    defaultPrompt: "/voice 霸总低沉男声 短剧配音",
    icon: Globe,
  },
  {
    command: "/crawl",
    label: "全工坊素材爬虫",
    description: "从网络/指定 URL 搜索并缓存音色、参考图或视频素材写入系统库供各工坊复用",
    defaultPrompt: "/crawl 古风仙侠女主立绘 参考图",
    icon: Globe,
  },
  {
    command: "/assets",
    label: "资产库检索/保存",
    description: "检索收藏的提示词/图片/设定，或让 Copilot 直接将当前产物保存到 #/assets",
    defaultPrompt: "/assets ",
    icon: FolderHeart,
  },
  {
    command: "/clear",
    label: "新建对话",
    description: "开启一个全新分支会话线程",
    defaultPrompt: "",
    icon: RotateCcw,
  },
];

const STARTER_PROMPTS = [
  {
    icon: Activity,
    label: "诊断全平台为什么异常/熔断",
    prompt:
      "/diagnose 请检查当前所有账号与代理状态，说明导致不可用、封禁或 403/401 的真实根因与修复建议。",
  },
  {
    icon: Wrench,
    label: "生成自愈与代理恢复面板",
    prompt: "/fix 帮我诊断当前损坏代理和过期账号，并展示一键自愈与账号诊断表格。",
  },
  {
    icon: Globe,
    label: "搜集短剧音色/素材入库",
    prompt: "/voice 霸总低沉男声",
  },
  {
    icon: ImagePlus,
    label: "快捷生图 (/image)",
    prompt: "/image 一个赛博朋克风格的微缩发光水晶立方体，棚拍微距，8k 高清",
  },
  {
    icon: Layers,
    label: "多供应商 Failover 矩阵",
    prompt:
      "/openui 请使用 OpenUI Lang 的 Tabs、Table 与 Callout 组件生成一份多供应商（ChatGPT Web、Claude、Gemini）能力对比矩阵与无损 Failover 策略说明。",
  },
];

const QUICK_DOCK_CHIPS = [
  { label: "/diagnose 诊断", prompt: SLASH_SKILLS[0].defaultPrompt },
  { label: "/fix 自愈", prompt: SLASH_SKILLS[1].defaultPrompt },
  { label: "/image 生图", prompt: "/image " },
  { label: "/voice 音色", prompt: "/voice " },
];

const UserAttachmentChip: React.FC = () => {
  const att = useAuiState((s) => s.attachment);
  const previewSrc =
    att.type === "image" && att.content
      ? (att.content.find((p) => p.type === "image") as { image?: string } | undefined)
          ?.image
      : undefined;

  return (
    <AttachmentPrimitive.Root className="inline-flex items-center gap-1.5 rounded-lg border z-border bg-[var(--bg-canvas)] px-2 py-1 text-xs">
      {previewSrc ? (
        <img
          src={previewSrc}
          alt={att.name}
          className="h-5 w-5 rounded object-cover shrink-0"
        />
      ) : (
        <FileText size={12} className="z-text-sec shrink-0" />
      )}
      <span className="max-w-[160px] truncate z-text font-medium">
        <AttachmentPrimitive.Name />
      </span>
      <AttachmentPrimitive.Remove className="ml-0.5 rounded p-0.5 z-text-muted hover:text-rose-500 hover:bg-rose-500/10 cursor-pointer">
        <X size={11} />
      </AttachmentPrimitive.Remove>
    </AttachmentPrimitive.Root>
  );
};

const MessageAttachmentPreview: React.FC = () => {
  const att = useAuiState((s) => s.attachment);
  const imagePart = att.content?.find(
    (p): p is { type: "image"; image: string } => p.type === "image"
  );
  if (imagePart?.image) {
    return (
      <AttachmentPrimitive.Root className="overflow-hidden rounded-xl border z-border bg-[var(--bg-surface)] shadow-2xs max-w-[240px]">
        <img
          src={imagePart.image}
          alt={att.name}
          className="max-h-44 w-auto object-contain"
        />
      </AttachmentPrimitive.Root>
    );
  }
  return (
    <AttachmentPrimitive.Root className="inline-flex items-center gap-1.5 rounded-lg border z-border bg-[var(--bg-surface)] px-2.5 py-1 text-[11px] z-text-sec">
      <FileText size={12} className="z-text-muted shrink-0" />
      <AttachmentPrimitive.Name />
    </AttachmentPrimitive.Root>
  );
};

const USER_MESSAGE_ATTACHMENT_COMPONENTS = {
  Attachment: MessageAttachmentPreview,
};

const UserMessageTextPart: React.FC<TextMessagePartProps> = ({ text }) => (
  <span>{text}</span>
);

const USER_MESSAGE_PARTS_COMPONENTS = {
  Text: UserMessageTextPart,
};

const COMPOSER_ATTACHMENT_COMPONENTS = {
  Attachment: UserAttachmentChip,
};

const UserMessageRow: React.FC = React.memo(() => {
  return (
    <MessagePrimitive.Root className="group flex w-full max-w-5xl flex-col items-end py-2 mx-auto">
      <div className="flex flex-col items-end gap-1.5 max-w-[78ch]">
        <MessagePrimitive.Attachments
          components={USER_MESSAGE_ATTACHMENT_COMPONENTS}
        />
        <div className="rounded-2xl rounded-tr-sm border z-border bg-[var(--bg-muted)] z-text px-4 py-2.5 text-[13.5px] leading-relaxed whitespace-pre-wrap break-words shadow-2xs">
          <MessagePrimitive.Parts
            components={USER_MESSAGE_PARTS_COMPONENTS}
          />
        </div>
      </div>

      <div className="mt-1 flex items-center gap-1 opacity-0 group-hover:opacity-100 transition-opacity">
        <ActionBarPrimitive.Root className="flex items-center gap-1 text-[11px] z-text-muted">
          <ActionBarPrimitive.Copy className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--bg-muted)] hover:z-text cursor-pointer">
            <Copy size={11} />
            <span>复制</span>
          </ActionBarPrimitive.Copy>
          <ActionBarPrimitive.Edit className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--bg-muted)] hover:z-text cursor-pointer">
            <Edit3 size={11} />
            <span>编辑并分叉</span>
          </ActionBarPrimitive.Edit>
        </ActionBarPrimitive.Root>
      </div>
    </MessagePrimitive.Root>
  );
});

const EditUserComposer: React.FC = React.memo(() => {
  return (
    <MessagePrimitive.Root className="flex w-full max-w-5xl flex-col items-end py-2 mx-auto">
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

interface ChatMessageViewContextValue {
  themeMode: "light" | "dark";
  availableModels: string[];
}

const ChatMessageViewContext = createContext<ChatMessageViewContextValue>({
  themeMode: "dark",
  availableModels: [],
});

interface AssistantMessagePartsContextValue {
  themeMode: "light" | "dark";
  showSource: boolean;
  isRunning: boolean;
}

const AssistantMessagePartsContext =
  createContext<AssistantMessagePartsContextValue>({
    themeMode: "dark",
    showSource: false,
    isRunning: false,
  });

const AssistantTextPart: React.FC<TextMessagePartProps> = (partProps) => {
  const { themeMode, showSource } = useContext(AssistantMessagePartsContext);
  return (
    <OpenUITextPart
      {...partProps}
      themeMode={themeMode}
      showSource={showSource}
    />
  );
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

const AssistantToolFallbackPart: React.FC<ToolCallMessagePartProps> = ({
  toolName,
  status,
}) => (
  <div className="my-1 inline-flex items-center gap-2 rounded-lg border z-border bg-[var(--bg-surface)] px-2.5 py-1 text-xs z-text-sec">
    <span
      className={`h-1.5 w-1.5 rounded-full ${
        status.type === "running"
          ? "animate-ping bg-sky-500"
          : "bg-emerald-500"
      }`}
    />
    <span>
      {status.type === "running"
        ? `正在检索数据 (${toolName})...`
        : `数据已就绪 (${toolName})`}
    </span>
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
  const { themeMode, availableModels } = useContext(ChatMessageViewContext);
  const aui = useAui();
  const msg = useAuiState((s) => s.message);
  const isLast = useAuiState((s) => s.message.isLast);
  const [showSource, setShowSource] = useState(false);
  const [showModelPicker, setShowModelPicker] = useState(false);
  const [copied, setCopied] = useState(false);

  const isRunning = msg.status?.type === "running";
  const partsContextValue = useMemo<AssistantMessagePartsContextValue>(
    () => ({ themeMode, showSource, isRunning }),
    [themeMode, showSource, isRunning]
  );
  const customMeta = ((msg.metadata as { custom?: ChatMessageCustomMeta } | undefined)
    ?.custom || {}) as ChatMessageCustomMeta;

  const plainText = msg.content
    .filter((p): p is { type: "text"; text: string } => p.type === "text")
    .map((p) => p.text)
    .join("\n");

  const hasOpenUI =
    Boolean(customMeta.openuiMode) ||
    plainText.includes("```openui") ||
    /^\s*root\s*=\s*[A-Z]/m.test(plainText);

  const formattedTime = formatDuration(customMeta.latencyMs);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(plainText);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // ignore
    }
  };

  return (
    <MessagePrimitive.Root className="group flex w-full max-w-5xl flex-col py-2.5 mx-auto">
      {/* 去套娃布局：助手消息采用无框流式正文 + 独立 OpenUI 画板卡片 */}
      <div className="w-full space-y-2.5">
        <div className="flex items-center justify-between gap-2 text-[11px] z-text-muted">
          <div className="flex items-center gap-2">
            <span className="inline-flex h-5 w-5 items-center justify-center rounded-md border z-border bg-[var(--bg-surface)] z-text shadow-2xs">
              <Bot size={12} className={isRunning ? "animate-pulse" : ""} />
            </span>
            <span className="font-mono font-medium z-text-sec">
              {customMeta.model || "Copilot"}
            </span>
            {customMeta.isOfflineFallback && (
              <span className="rounded-md border z-pill-warn px-1.5 py-0.5 text-[10px] font-medium">
                离线诊断兜底
              </span>
            )}
            {formattedTime && (
              <span className="font-mono-num opacity-75">· {formattedTime}</span>
            )}
          </div>
          {isRunning && (
            <span className="inline-flex items-center gap-1.5 text-[11px] z-text-sec">
              <span className="h-1.5 w-1.5 rounded-full bg-emerald-500 animate-ping" />
              <span>生成中</span>
            </span>
          )}
        </div>

        <div className="pl-7 space-y-2.5">
          <AssistantMessagePartsContext.Provider value={partsContextValue}>
            <MessagePrimitive.Parts
              components={ASSISTANT_MESSAGE_PARTS_COMPONENTS}
            />
          </AssistantMessagePartsContext.Provider>

          {msg.status?.type === "incomplete" && msg.status.reason === "error" && (
            <div className="max-w-[78ch] rounded-xl border z-pill-danger px-3 py-2 text-xs">
              请求执行中断：
              {typeof msg.status.error === "string"
                ? msg.status.error
                : "上游响应异常，可点击下方重试或切换模型"}
            </div>
          )}

          {/* 末条消息常驻操作栏，历史消息悬停静默显现 */}
          <div
            className={`flex flex-wrap items-center justify-between gap-2 pt-1 text-[11px] z-text-muted transition-opacity ${
              isLast || showModelPicker
                ? "opacity-100"
                : "opacity-0 group-hover:opacity-100"
            }`}
          >
            <div className="flex flex-wrap items-center gap-1">
              <BranchPickerPrimitive.Root
                hideWhenSingleBranch
                className="inline-flex items-center gap-1 rounded-md border z-border bg-[var(--bg-surface)] px-1.5 py-0.5 mr-1"
              >
                <BranchPickerPrimitive.Previous className="px-1 hover:z-text disabled:opacity-30 cursor-pointer">
                  ‹
                </BranchPickerPrimitive.Previous>
                <span className="font-mono-num text-[11px]">
                  <BranchPickerPrimitive.Number /> / <BranchPickerPrimitive.Count />
                </span>
                <BranchPickerPrimitive.Next className="px-1 hover:z-text disabled:opacity-30 cursor-pointer">
                  ›
                </BranchPickerPrimitive.Next>
              </BranchPickerPrimitive.Root>

              <button
                type="button"
                onClick={handleCopy}
                className="inline-flex items-center gap-1 px-2 py-1 rounded-md hover:bg-[var(--bg-muted)] hover:z-text transition cursor-pointer"
                title="复制全文"
              >
                {copied ? (
                  <>
                    <Check size={12} className="text-emerald-500" />
                    <span className="text-emerald-600 dark:text-emerald-400 font-medium">
                      已复制
                    </span>
                  </>
                ) : (
                  <>
                    <Copy size={12} />
                    <span>复制</span>
                  </>
                )}
              </button>

              {!isRunning && (
                <ActionBarPrimitive.Reload className="inline-flex items-center gap-1 px-2 py-1 rounded-md hover:bg-[var(--bg-muted)] hover:z-text transition cursor-pointer">
                  <RefreshCw size={12} />
                  <span>重试</span>
                </ActionBarPrimitive.Reload>
              )}

              {!isRunning && (
                <div className="relative">
                  <button
                    type="button"
                    onClick={() => setShowModelPicker((v) => !v)}
                    className="inline-flex items-center gap-1 px-2 py-1 rounded-md hover:bg-[var(--bg-muted)] hover:z-text transition cursor-pointer"
                    title="切换其他模型生成新分支"
                  >
                    <span>换模型</span>
                    <ChevronDown size={11} />
                  </button>
                  {showModelPicker && (
                    <div className="absolute left-0 bottom-full mb-1 z-30 w-52 max-h-60 overflow-y-auto rounded-xl border z-border bg-[var(--bg-surface)] shadow-xl p-1">
                      {availableModels.map((m) => (
                        <button
                          key={m}
                          type="button"
                          onClick={() => {
                            setShowModelPicker(false);
                            aui.message().reload({
                              runConfig: { custom: { overrideModel: m } },
                            });
                          }}
                          className="w-full text-left px-2.5 py-1.5 rounded-lg text-xs hover:bg-[var(--bg-muted)] z-text truncate cursor-pointer"
                        >
                          {m}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              )}

              {!isRunning && plainText.trim().length > 0 && (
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
                    onClick={() =>
                      dispatchDramaCanvas({
                        type: "script",
                        title:
                          plainText.trim().split("\n")[0].slice(0, 22) ||
                          "对话工坊剧本",
                        text: plainText,
                        sourceView: "chat",
                      })
                    }
                    className="inline-flex items-center gap-1 px-2 py-1 rounded-md hover:bg-[var(--bg-muted)] hover:z-text transition cursor-pointer"
                    title="将此段对话推送到短剧无限画布剧本节点"
                  >
                    <Clapperboard size={12} />
                    <span>推至短剧</span>
                  </button>
                </>
              )}
            </div>

            {hasOpenUI && (
              <button
                type="button"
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

const selectSlashQuery = (s: { composer: { text: string } }): string => {
  const trimmed = s.composer.text.trim();
  if (!trimmed.startsWith("/") || trimmed.includes(" ")) return "";
  return trimmed.toLowerCase();
};

const selectThreadNotRunning = (s: { thread: { isRunning: boolean } }): boolean =>
  !s.thread.isRunning;

const selectThreadRunning = (s: { thread: { isRunning: boolean } }): boolean =>
  s.thread.isRunning;

const SlashCommandPopover: React.FC = React.memo(() => {
  const aui = useAui();
  const slashQuery = useAuiState(selectSlashQuery);

  const filteredSlashSkills = useMemo(() => {
    if (!slashQuery) return [];
    return SLASH_SKILLS.filter((s) => s.command.startsWith(slashQuery));
  }, [slashQuery]);

  if (filteredSlashSkills.length === 0) return null;

  return (
    <div className="absolute bottom-full left-0 right-0 mb-2 z-20 rounded-xl border z-border p-surface p-1.5 space-y-0.5">
      {filteredSlashSkills.map((sk) => {
        const Icon = sk.icon;
        return (
          <button
            key={sk.command}
            type="button"
            onClick={() => {
              if (sk.command === "/clear") {
                aui.composer().setText("");
                aui.threads().switchToNewThread();
              } else {
                aui.composer().setText(sk.defaultPrompt);
              }
            }}
            className="w-full flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-left hover:bg-[var(--bg-surface-hover)] transition cursor-pointer"
          >
            <Icon size={14} className="z-text-sec shrink-0" />
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2 text-xs font-medium z-text">
                <span className="font-mono">{sk.command}</span>
                <span>{sk.label}</span>
              </div>
              <div className="text-[11px] z-text-muted truncate">
                {sk.description}
              </div>
            </div>
          </button>
        );
      })}
    </div>
  );
});

const SUGGESTED_MODELS = [
  "gpt-4o",
  "gpt-4o-mini",
  "gpt-5-6",
  "gpt-5-mini",
  "o3-mini",
  "o1",
  "deepseek-chat",
  "deepseek-reasoner",
  "claude-3-7-sonnet",
  "gemini-2.5-flash",
  "gemini-2.5-pro",
  "gemini-3-flash",
  "gemini-3-pro",
  "grok-3",
  "auto",
];

interface ChatWorkspaceInnerProps {
  themeMode: "light" | "dark";
  config: ChatRuntimeConfig;
  onUpdateConfig: (updater: (prev: ChatRuntimeConfig) => ChatRuntimeConfig) => void;
  customModels: string[];
  onAddCustomModel: (model: string) => void;
  onRemoveCustomModel: (model: string) => void;
}

const ChatWorkspaceInner: React.FC<ChatWorkspaceInnerProps> = ({
  themeMode,
  config,
  onUpdateConfig,
  customModels,
  onAddCustomModel,
  onRemoveCustomModel,
}) => {
  const aui = useAui();

  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [presets, setPresets] = useState<ServerChatPreset[]>([]);
  const threadId = useAuiState((s) => s.threadListItem.id);
  const sessionModel = useAuiState((s) => s.threadListItem.custom?.model);
  const presetId = useAuiState((s) => s.threadListItem.custom?.presetId);
  const activePresetId = typeof presetId === "string" ? presetId : "";
  const activePreset = presets.find((p) => p.id === activePresetId);
  const selectModel = (model: string) => {
    const item = aui.threadListItem();
    item.updateCustom({ ...item.getState().custom, model });
  };
  useEffect(() => {
    const selection = resolveSelection(undefined, typeof sessionModel === "string" ? sessionModel : undefined,
      activePreset?.default_model, getStoredChatModel());
    onUpdateConfig((prev) => ({ ...prev, ...selection, systemPrompt: activePreset?.system_prompt }));
  }, [threadId, sessionModel, activePresetId, activePreset, onUpdateConfig]);
  const [showPresetModal, setShowPresetModal] = useState(false);
  const [newPresetName, setNewPresetName] = useState("");
  const [newPresetPrompt, setNewPresetPrompt] = useState("");
  const [showApiKeyBar, setShowApiKeyBar] = useState(false);

  const [showCustomModelModal, setShowCustomModelModal] = useState(false);
  const [customModelInput, setCustomModelInput] = useState("");

  const [showSearchModal, setShowSearchModal] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const [searchHits, setSearchHits] = useState<ServerSearchHit[]>([]);
  const [searching, setSearching] = useState(false);

  const [pendingRemix, setPendingRemix] = useState<PendingChatRemix | null>(null);
  const [remixMode, setRemixMode] = useState<"edit" | "chat">("edit");
  const [vaultPickerOpen, setVaultPickerOpen] = useState(false);

  const applyUserAssetToChat = React.useCallback(
    (asset: UserAsset) => {
      if (asset.type === "prompt" && asset.sub_type === "chat_system") {
        onUpdateConfig((prev) => ({
          ...prev,
          systemPrompt: asset.content || asset.description || prev.systemPrompt,
        }));
        return;
      }
      if (asset.type === "image" && asset.url) {
        setPendingRemix({
          id: asset.id,
          imageUrl: asset.url,
          prompt: asset.content || asset.title,
        });
        setRemixMode("chat");
        if (asset.content) {
          aui.composer().setText(asset.content);
        }
        return;
      }
      const textVal = (asset.content || asset.description || "").trim();
      if (textVal) {
        aui.composer().setText(textVal);
      }
    },
    [aui, onUpdateConfig]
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
    fetchServerChatPresets()
      .then((list) => setPresets(list))
      .catch(() => {});
  }, []);

  useEffect(() => {
    const initial = consumePendingChatRemix();
    if (initial) {
      setPendingRemix(initial);
      setRemixMode("edit");
    }
    const onRemix = (e: Event) => {
      const detail = (e as CustomEvent<PendingChatRemix>).detail;
      if (detail) {
        setPendingRemix(detail);
        setRemixMode("edit");
      }
    };
    window.addEventListener(CHAT_REMIX_EVENT, onRemix);
    return () => window.removeEventListener(CHAT_REMIX_EVENT, onRemix);
  }, []);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "f" && e.shiftKey) {
        e.preventDefault();
        setShowSearchModal(true);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  useEffect(() => {
    aui.composer().setRunConfig({
      custom: pendingRemix
        ? { remixImageUrl: pendingRemix.imageUrl, remixMode }
        : undefined,
    });
  }, [aui, pendingRemix, remixMode]);

  useEffect(() => {
    if (!showSearchModal) return;
    const q = searchQuery.trim();
    if (!q) {
      setSearchHits([]);
      return;
    }
    let cancelled = false;
    setSearching(true);
    const timer = window.setTimeout(() => {
      searchServerChat(q, 20)
        .then((res) => {
          if (!cancelled) setSearchHits(res.hits || []);
        })
        .catch(() => {
          if (!cancelled) setSearchHits([]);
        })
        .finally(() => {
          if (!cancelled) setSearching(false);
        });
    }, 220);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [searchQuery, showSearchModal]);

  const handleSelectPreset = (presetId: string) => {
    const item = aui.threadListItem();
    item.updateCustom({ ...item.getState().custom, presetId });
  };

  const handleSaveCustomPreset = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newPresetName.trim() || !newPresetPrompt.trim()) return;
    try {
      const saved = await saveServerChatPreset({
        name: newPresetName.trim(),
        system_prompt: newPresetPrompt.trim(),
        default_model: config.model,
      });
      setPresets((prev) => [...prev, saved]);
      handleSelectPreset(saved.id);
      setNewPresetName("");
      setNewPresetPrompt("");
      setShowPresetModal(false);
    } catch {
      // ignore
    }
  };

  const handleImportJson = useCallback(
    async (file: File) => {
      try {
        const text = await file.text();
        const parsed = JSON.parse(text);
        const conversations = Array.isArray(parsed)
          ? parsed
          : parsed.conversations || [parsed];
        await importServerConversations({ conversations });
        await aui.threads().reload();
      } catch {
        // ignore invalid file
      }
    },
    [aui]
  );

  const handleCloseMobileSidebar = useCallback(() => {
    setSidebarOpen(false);
  }, []);

  const handleOpenSearchModal = useCallback(() => {
    setShowSearchModal(true);
  }, []);

  const handleImportJsonFile = useCallback(
    (file: File) => {
      void handleImportJson(file);
    },
    [handleImportJson]
  );

  const handleQuickPrompt = (prompt: string) => {
    if (!prompt.trim()) return;
    if (prompt.trim() === "/clear") {
      aui.threads().switchToNewThread();
      return;
    }
    if (prompt.endsWith(" ")) {
      aui.composer().setText(prompt);
      return;
    }
    aui.thread().append({
      role: "user",
      content: [{ type: "text", text: prompt }],
    });
  };

  const handleSaveCustomModel = (e?: React.FormEvent) => {
    if (e) e.preventDefault();
    const trimmed = customModelInput.trim();
    if (!trimmed) return;
    onAddCustomModel(trimmed);
    selectModel(trimmed);
    setCustomModelInput("");
    setShowCustomModelModal(false);
  };

  const chatModelsList = config.availableChatModels;
  const extraModels = customModels.filter((id) => !chatModelsList.includes(id));

  const isOrphanModel = useMemo(() => {
    const cur = config.model;
    if (!cur) return false;
    return (
      !chatModelsList.includes(cur) &&
      !customModels.includes(cur) &&
      !config.availableImageModels.includes(cur) &&
      !config.availableAudioModels.includes(cur)
    );
  }, [
    config.model,
    chatModelsList,
    customModels,
    config.availableImageModels,
    config.availableAudioModels,
  ]);

  const allRetryModels = useMemo(() => {
    const set = new Set([
      ...config.availableChatModels,
      ...customModels,
      ...config.availableImageModels,
      ...config.availableAudioModels,
    ]);
    return Array.from(set).filter((id) =>
      !config.catalog?.some((m) => m.id === id && m.availability === "unavailable")
    );
  }, [
    config.catalog,
    config.availableChatModels,
    customModels,
    config.availableImageModels,
    config.availableAudioModels,
  ]);

  const messageViewContextValue = useMemo<ChatMessageViewContextValue>(
    () => ({
      themeMode,
      availableModels: allRetryModels,
    }),
    [themeMode, allRetryModels]
  );

  return (
    <div className="flex h-full w-full overflow-hidden bg-[var(--bg-canvas)]">
      <ThreadSidebar
        open={sidebarOpen}
        onCloseMobile={handleCloseMobileSidebar}
        onOpenSearch={handleOpenSearchModal}
        onImportJson={handleImportJsonFile}
      />

      <main className="flex flex-1 flex-col min-w-0 h-full bg-[var(--bg-canvas)] relative">
        {/* 统一极简顶栏 */}
        <header className="h-11 shrink-0 flex items-center justify-between gap-2 p-topbar px-3">
          <div className="flex items-center gap-1.5 min-w-0">
            <button
              type="button"
              onClick={() => setSidebarOpen((v) => !v)}
              className="h-7.5 w-7.5 inline-flex items-center justify-center rounded-lg border z-border z-surface z-ghost-btn z-text-sec cursor-pointer"
              title={sidebarOpen ? "收起会话列表" : "展开会话列表"}
            >
              <PanelLeftOpen size={13} />
            </button>

            <div className="flex items-center gap-1">
              <select
                value={config.model}
                onChange={(e) => {
                  const next = e.target.value;
                  if (next === "__custom__") {
                    setShowCustomModelModal(true);
                    return;
                  }
                  selectModel(next);
                }}
                className="h-7.5 rounded-lg border z-border bg-[var(--bg-surface)] px-2.5 text-xs font-medium z-text outline-none max-w-[175px] cursor-pointer"
                title="选择主推理模型"
              >
                {isOrphanModel && (
                  <optgroup label="📍 当前模型">
                    <option value={config.model}>{config.model}</option>
                  </optgroup>
                )}
                <optgroup label="💬 对话模型 (Chat)">
                  {chatModelsList.map((m) => {
                    const item = config.catalog?.find((entry) => entry.id === m);
                    return <option key={m} value={m} disabled={item?.availability === "unavailable"}>
                      {item ? chatModelLabel(item) : m}
                    </option>;
                  })}
                </optgroup>
                {extraModels.length > 0 && (
                  <optgroup label="✨ 自定义模型 (Custom)">
                    {extraModels.map((m) => (
                      <option key={m} value={m}>
                        {m}
                      </option>
                    ))}
                  </optgroup>
                )}
                <optgroup label="🎨 生图模型 (Image)">
                  {config.availableImageModels.map((m) => (
                    <option key={m} value={m}>
                      🎨 {m}
                    </option>
                  ))}
                </optgroup>
                <optgroup label="🔊 语音模型 (Audio)">
                  {config.availableAudioModels.map((m) => (
                    <option key={m} value={m}>
                      🔊 {m}
                    </option>
                  ))}
                </optgroup>
                <option value="__custom__">➕ 添加自定义模型...</option>
              </select>

              <button
                type="button"
                onClick={() => setShowCustomModelModal(true)}
                className="h-7.5 w-7.5 inline-flex items-center justify-center rounded-lg border z-border z-surface z-ghost-btn z-text-sec cursor-pointer"
                title="添加/管理自定义对话模型"
              >
                <Plus size={12} />
              </button>
            </div>

            <select
              value={activePresetId}
              onChange={(e) => handleSelectPreset(e.target.value)}
              className="h-7.5 rounded-lg border z-border bg-[var(--bg-surface)] px-2.5 text-xs z-text-sec outline-none max-w-[165px] cursor-pointer"
              title="选择角色预设"
            >
              <option value="">默认 OpenUI Copilot</option>
              {presets.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>

            <button
              type="button"
              onClick={() => setShowPresetModal(true)}
              className="h-7.5 inline-flex items-center gap-1 rounded-lg border z-border z-surface z-ghost-btn px-2 text-[11px] z-text-sec cursor-pointer"
              title="新建/管理角色预设"
            >
              <Plus size={11} />
              <span className="hidden sm:inline">预设</span>
            </button>
          </div>

          <div className="flex items-center gap-1.5">
            <button
              type="button"
              onClick={() => {
                if (!config.autoSwitchModel) selectModel("auto");
                else {
                  const fixed = config.availableChatModels.find((id) => id !== "auto" &&
                    (!config.catalog || config.catalog.some((m) => m.id === id && m.availability === "available")));
                  if (fixed) selectModel(fixed);
                }
              }}
              aria-pressed={config.autoSwitchModel}
              className={`h-7.5 inline-flex items-center gap-1.5 rounded-lg border px-2.5 text-[11px] font-medium transition cursor-pointer ${
                config.autoSwitchModel
                  ? "z-pill-info"
                  : "z-border z-surface z-text-muted hover:bg-[var(--bg-muted)]"
              }`}
              title={config.autoSwitchModel ? "自动识别意图，选择具体模型可固定" : "已固定模型，点击恢复自动路由"}
            >
              <Wand2 size={12} />
              <span className="hidden sm:inline">{config.autoSwitchModel ? "智能路由" : "已固定"}</span>
            </button>

            <button
              type="button"
              onClick={() =>
                onUpdateConfig((prev) => ({ ...prev, openuiMode: !prev.openuiMode }))
              }
              className={`h-7.5 inline-flex items-center gap-1.5 rounded-lg border px-2.5 text-[11px] font-medium transition cursor-pointer ${
                config.openuiMode
                  ? "z-pill-success"
                  : "z-border z-surface z-text-muted hover:bg-[var(--bg-muted)]"
              }`}
              title="开启后优先注入 X-OpenUI-Lang: true 生成交互看板"
            >
              <Sparkles size={12} />
              <span className="hidden sm:inline">OpenUI 看板</span>
            </button>

            <button
              type="button"
              onClick={() => setShowApiKeyBar((v) => !v)}
              className={`h-7.5 w-7.5 inline-flex items-center justify-center rounded-lg border transition cursor-pointer ${
                config.apiKey
                  ? "z-pill-info"
                  : "z-border z-surface z-ghost-btn z-text-muted"
              }`}
              title="可选 Bearer API Key"
            >
              <KeyRound size={13} />
            </button>
          </div>
        </header>

        {showApiKeyBar && (
          <div className="flex items-center gap-2 border-b z-border bg-[var(--bg-surface)] px-4 py-1.5 text-xs">
            <span className="z-text-sec shrink-0">Gateway Bearer Key (可选):</span>
            <input
              type="password"
              value={config.apiKey || ""}
              onChange={(e) =>
                onUpdateConfig((prev) => ({ ...prev, apiKey: e.target.value, catalog: [], availableChatModels: [] }))
              }
              placeholder="若服务端配置了 AUTHORIZATION，可在此填入密钥"
              className="flex-1 rounded-md border z-border bg-[var(--bg-input)] px-2.5 py-1 text-xs z-text outline-none"
            />
          </div>
        )}

        {/* 主消息流视口 */}
        <ThreadPrimitive.Root className="flex flex-1 flex-col min-h-0 relative">
          <ThreadPrimitive.Viewport className="flex-1 overflow-y-auto px-4 sm:px-8 pt-5 pb-6 space-y-1">
            <ThreadPrimitive.Empty>
              <div className="mx-auto max-w-4xl py-8 space-y-5">
                <div className="rounded-2xl p-card p-6 space-y-4">
                  <div className="flex items-center gap-3">
                    <span className="inline-flex h-9 w-9 items-center justify-center rounded-xl border z-border bg-[var(--bg-canvas)] z-text shadow-2xs">
                      <Sparkles size={17} />
                    </span>
                    <div>
                      <h2 className="text-sm font-semibold z-text">
                        AI-Web-Free Copilot · 分支工作台与 OpenUI
                      </h2>
                      <p className="text-xs z-text-muted mt-0.5">
                        支持分支时间旅行、历史编辑分叉、CSV/JSON/截图上传生成交互看板与实时号池自愈
                      </p>
                    </div>
                  </div>

                  <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
                    {STARTER_PROMPTS.map((sp) => {
                      const Icon = sp.icon;
                      return (
                        <button
                          key={sp.label}
                          type="button"
                          onClick={() => handleQuickPrompt(sp.prompt)}
                          className="flex items-center gap-2.5 rounded-xl p-card p-card-interactive px-3.5 py-3 text-left text-xs font-medium z-text cursor-pointer"
                        >
                          <Icon size={14} className="z-text-sec shrink-0" />
                          <span className="truncate">{sp.label}</span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              </div>
            </ThreadPrimitive.Empty>

            <ChatMessageViewContext.Provider value={messageViewContextValue}>
              <ThreadPrimitive.Messages
                components={THREAD_MESSAGE_COMPONENTS}
              />
            </ChatMessageViewContext.Provider>

            <ThreadPrimitive.ScrollToBottom className="sticky bottom-3 mx-auto flex items-center justify-center rounded-full border z-border p-surface px-3 py-1 text-xs z-text-sec hover:z-text cursor-pointer">
              ↓ 回到最新
            </ThreadPrimitive.ScrollToBottom>
          </ThreadPrimitive.Viewport>

          {/* 悬浮输入坞 (Floating Composer Dock) */}
          <div className="shrink-0 bg-gradient-to-t from-[var(--bg-canvas)] via-[var(--bg-canvas)]/95 to-transparent px-4 sm:px-8 pt-2 pb-3.5">
            <div className="mx-auto max-w-4xl space-y-2 relative">
              {pendingRemix && (
                <div className="flex items-center justify-between gap-2 rounded-xl border z-pill-info px-3 py-2 text-xs">
                  <div className="flex items-center gap-2.5 min-w-0">
                    <img
                      src={pendingRemix.imageUrl}
                      alt="Remix 参考图"
                      className="h-9 w-9 rounded-lg object-cover border z-border shrink-0"
                    />
                    <div className="min-w-0">
                      <div className="font-medium z-text truncate">
                        已挂载参考图 ({pendingRemix.model || "image"})
                      </div>
                      <div className="text-[11px] z-text-muted truncate">
                        {pendingRemix.prompt || "输入修改指令即可直接重绘或对话"}
                      </div>
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    <button
                      type="button"
                      onClick={() =>
                        setRemixMode((m) => (m === "edit" ? "chat" : "edit"))
                      }
                      className="rounded-lg border z-border bg-[var(--bg-surface)] px-2 py-1 text-[11px] font-medium z-text cursor-pointer"
                    >
                      {remixMode === "edit" ? "模式: 修图重绘" : "模式: 带图对话"}
                    </button>
                    <button
                      type="button"
                      onClick={() => setPendingRemix(null)}
                      className="p-1 rounded hover:bg-[var(--bg-muted)] z-text-muted cursor-pointer"
                    >
                      <X size={13} />
                    </button>
                  </div>
                </div>
              )}

              <SlashCommandPopover />

              <ComposerPrimitive.AttachmentDropzone className="rounded-2xl">
                <ComposerPrimitive.Root
                  onSubmit={() => {
                    if (pendingRemix) {
                      window.setTimeout(() => setPendingRemix(null), 150);
                    }
                  }}
                  className="flex flex-col gap-2 rounded-2xl p-surface p-3 focus-within:border-[var(--hairline-strong)] transition"
                >
                  <div className="flex flex-wrap gap-1.5 empty:hidden">
                    <ComposerPrimitive.Attachments
                      components={COMPOSER_ATTACHMENT_COMPONENTS}
                    />
                  </div>

                  <ComposerPrimitive.Input
                    rows={1}
                    maxRows={6}
                    placeholder="输入消息，输入 / 呼出技能，或拖拽 CSV / JSON / 截图生成 OpenUI 看板..."
                    className="w-full resize-none bg-transparent px-1 py-0.5 text-[13.5px] z-text outline-none placeholder:z-text-muted"
                  />

                  <div className="flex items-center justify-between gap-2 pt-1 border-t z-border">
                    <div className="flex flex-wrap items-center gap-1">
                      <ComposerPrimitive.AddAttachment
                        className="h-7 inline-flex items-center gap-1 rounded-lg border z-border bg-[var(--bg-canvas)] px-2 text-[11px] font-medium z-text-sec hover:bg-[var(--bg-muted)] hover:z-text transition cursor-pointer"
                        title="上传 CSV / JSON / 代码 / 图片 / PDF"
                      >
                        <Paperclip size={12} />
                        <span>附件</span>
                      </ComposerPrimitive.AddAttachment>
                      <button
                        type="button"
                        onClick={() => setVaultPickerOpen(true)}
                        className="h-7 inline-flex items-center gap-1 rounded-lg border z-border bg-[var(--bg-canvas)] px-2 text-[11px] font-medium z-text-sec hover:bg-[var(--bg-muted)] hover:z-text transition cursor-pointer"
                        title="从收藏与资产库引用提示词、角色设定或参考图"
                      >
                        <FolderHeart size={12} className="text-indigo-500" />
                        <span>资产库</span>
                      </button>
                      {QUICK_DOCK_CHIPS.map((chip) => (
                        <button
                          key={chip.label}
                          type="button"
                          onClick={() => handleQuickPrompt(chip.prompt)}
                          className="hidden sm:inline-flex h-7 items-center rounded-lg px-2 text-[11px] z-text-muted hover:bg-[var(--bg-muted)] hover:z-text transition cursor-pointer"
                        >
                          {chip.label}
                        </button>
                      ))}
                    </div>

                    <div className="flex items-center gap-1.5">
                      <AuiIf condition={selectThreadNotRunning}>
                        <ComposerPrimitive.Send
                          className="h-7.5 inline-flex items-center gap-1.5 rounded-lg z-primary-btn px-3 text-xs font-medium transition cursor-pointer"
                        >
                          <SendHorizontal size={13} />
                          <span>发送</span>
                        </ComposerPrimitive.Send>
                      </AuiIf>
                      <AuiIf condition={selectThreadRunning}>
                        <ComposerPrimitive.Cancel className="h-7.5 inline-flex items-center gap-1.5 rounded-lg bg-rose-600 hover:bg-rose-700 text-white px-3 text-xs font-medium transition cursor-pointer">
                          <Square size={12} />
                          <span>停止</span>
                        </ComposerPrimitive.Cancel>
                      </AuiIf>
                    </div>
                  </div>
                </ComposerPrimitive.Root>
              </ComposerPrimitive.AttachmentDropzone>
            </div>
          </div>
        </ThreadPrimitive.Root>
      </main>

      {/* 全文检索模态框 */}
      {showSearchModal && (
        <div
          className="fixed inset-0 z-50 flex items-start justify-center bg-black/50 backdrop-blur-xs pt-20 p-4"
          onClick={() => setShowSearchModal(false)}
        >
          <div
            className="w-full max-w-lg rounded-2xl p-surface shadow-2xl overflow-hidden"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center gap-2 border-b z-border px-3.5 py-2.5">
              <Search size={15} className="z-text-muted" />
              <input
                autoFocus
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder="搜索所有历史会话内容..."
                className="flex-1 bg-transparent text-sm z-text outline-none"
              />
              <button
                type="button"
                onClick={() => setShowSearchModal(false)}
                className="p-1 rounded hover:bg-[var(--bg-muted)] z-text-muted"
              >
                <X size={14} />
              </button>
            </div>
            <div className="max-h-80 overflow-y-auto p-2 space-y-1">
              {searching ? (
                <div className="py-6 text-center text-xs z-text-muted">检索中...</div>
              ) : searchHits.length === 0 ? (
                <div className="py-6 text-center text-xs z-text-muted">
                  {searchQuery.trim() ? "未找到匹配的历史消息" : "输入关键词以检索跨会话消息"}
                </div>
              ) : (
                searchHits.map((hit) => (
                  <button
                    key={`${hit.conversation_id}-${hit.message_id}`}
                    type="button"
                    onClick={() => {
                      aui.threads().switchToThread(hit.conversation_id);
                      setShowSearchModal(false);
                    }}
                    className="w-full text-left rounded-xl px-3 py-2 hover:bg-[var(--bg-surface-hover)] transition space-y-0.5 cursor-pointer"
                  >
                    <div className="flex items-center justify-between text-xs font-medium z-text">
                      <span className="truncate">{hit.conversation_title}</span>
                      <span className="text-[10px] z-text-muted shrink-0 ml-2">
                        {hit.role}
                      </span>
                    </div>
                    <p className="text-[11px] z-text-muted line-clamp-2">{hit.snippet}</p>
                  </button>
                ))
              )}
            </div>
          </div>
        </div>
      )}

      {/* 角色预设管理模态框 */}
      {showPresetModal && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 backdrop-blur-xs p-4"
          onClick={() => setShowPresetModal(false)}
        >
          <div
            className="w-full max-w-md rounded-2xl p-surface shadow-2xl p-4 space-y-4"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold z-text">新建自定义角色预设</h3>
              <button
                type="button"
                onClick={() => setShowPresetModal(false)}
                className="p-1 rounded hover:bg-[var(--bg-muted)] z-text-muted"
              >
                <X size={14} />
              </button>
            </div>
            <form onSubmit={handleSaveCustomPreset} className="space-y-3">
              <input
                value={newPresetName}
                onChange={(e) => setNewPresetName(e.target.value)}
                placeholder="预设名称（如：SQL 性能优化专家）"
                className="w-full rounded-xl border z-border bg-[var(--bg-input)] px-3 py-2 text-xs z-text outline-none"
              />
              <textarea
                value={newPresetPrompt}
                onChange={(e) => setNewPresetPrompt(e.target.value)}
                rows={4}
                placeholder="系统提示词 (System Prompt)..."
                className="w-full rounded-xl border z-border bg-[var(--bg-input)] px-3 py-2 text-xs z-text outline-none resize-y"
              />
              <div className="flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setShowPresetModal(false)}
                  className="rounded-xl border z-border px-3 py-1.5 text-xs z-text-sec hover:bg-[var(--bg-muted)]"
                >
                  取消
                </button>
                <button
                  type="submit"
                  className="rounded-xl z-primary-btn px-3.5 py-1.5 text-xs font-medium cursor-pointer"
                >
                  保存并启用
                </button>
              </div>
            </form>

            {presets.some((p) => !p.is_builtin) && (
              <div className="border-t z-border pt-3 space-y-1.5">
                <div className="text-[11px] font-medium z-text-muted">已保存的自定义预设</div>
                {presets
                  .filter((p) => !p.is_builtin)
                  .map((p) => (
                    <div
                      key={p.id}
                      className="flex items-center justify-between text-xs rounded-lg px-2 py-1 bg-[var(--bg-muted)]/60"
                    >
                      <span className="truncate">{p.name}</span>
                      <button
                        type="button"
                        onClick={() => {
                          void deleteServerChatPreset(p.id).then(() =>
                            setPresets((prev) => prev.filter((item) => item.id !== p.id))
                          );
                        }}
                        className="text-rose-500 hover:bg-rose-500/10 p-1 rounded cursor-pointer"
                      >
                        <Trash2 size={12} />
                      </button>
                    </div>
                  ))}
              </div>
            )}
          </div>
        </div>
      )}

      {/* 自定义模型管理模态框 */}
      {showCustomModelModal && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 backdrop-blur-xs p-4"
          onClick={() => setShowCustomModelModal(false)}
        >
          <div
            className="w-full max-w-md rounded-2xl p-surface shadow-2xl p-4 space-y-4"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between">
              <div>
                <h3 className="text-sm font-semibold z-text">添加 / 切换自定义模型</h3>
                <p className="text-[11px] z-text-muted mt-0.5">
                  输入任何上游支持或反代映射的模型名称
                </p>
              </div>
              <button
                type="button"
                onClick={() => setShowCustomModelModal(false)}
                className="p-1 rounded hover:bg-[var(--bg-muted)] z-text-muted cursor-pointer"
              >
                <X size={14} />
              </button>
            </div>

            {/* 快速推荐标签 */}
            <div>
              <div className="text-[11px] font-medium z-text-sec mb-1.5">常用模型快捷填入:</div>
              <div className="flex flex-wrap gap-1.5">
                {SUGGESTED_MODELS.map((sm) => (
                  <button
                    key={sm}
                    type="button"
                    onClick={() => setCustomModelInput(sm)}
                    className="px-2 py-0.5 rounded-md border z-border bg-[var(--bg-muted)]/50 hover:bg-[var(--bg-muted)] text-[11px] font-mono z-text-sec hover:z-text transition cursor-pointer"
                  >
                    {sm}
                  </button>
                ))}
              </div>
            </div>

            <form onSubmit={handleSaveCustomModel} className="space-y-3">
              <div>
                <input
                  value={customModelInput}
                  onChange={(e) => setCustomModelInput(e.target.value)}
                  placeholder="输入模型 ID，如 gpt-4o, claude-3-7-sonnet..."
                  className="w-full rounded-xl border z-border bg-[var(--bg-input)] px-3 py-2 text-xs font-mono z-text outline-none focus:border-blue-500"
                  autoFocus
                />
              </div>
              <div className="flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setShowCustomModelModal(false)}
                  className="rounded-xl border z-border px-3 py-1.5 text-xs z-text-sec hover:bg-[var(--bg-muted)] cursor-pointer"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={!customModelInput.trim()}
                  className="rounded-xl z-primary-btn px-3.5 py-1.5 text-xs font-medium cursor-pointer disabled:opacity-50"
                >
                  确定并使用
                </button>
              </div>
            </form>

            {customModels.length > 0 && (
              <div className="border-t z-border pt-3 space-y-1.5">
                <div className="text-[11px] font-medium z-text-muted">已保存的自定义模型</div>
                <div className="max-h-40 overflow-y-auto space-y-1 pr-1">
                  {customModels.map((cm) => (
                    <div
                      key={cm}
                      className="flex items-center justify-between text-xs rounded-lg px-2.5 py-1.5 bg-[var(--bg-muted)]/60 hover:bg-[var(--bg-muted)] transition"
                    >
                      <button
                        type="button"
                        onClick={() => {
                          selectModel(cm);
                          setShowCustomModelModal(false);
                        }}
                        className={`truncate font-mono text-left flex-1 cursor-pointer ${
                          config.model === cm ? "font-semibold text-blue-500" : "z-text"
                        }`}
                        title="点击选用此模型"
                      >
                        {cm} {config.model === cm && "✓ (当前)"}
                      </button>
                      <button
                        type="button"
                        onClick={() => onRemoveCustomModel(cm)}
                        className="text-rose-500 hover:bg-rose-500/10 p-1 rounded cursor-pointer ml-2"
                        title="删除此模型"
                      >
                        <Trash2 size={12} />
                      </button>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        </div>
      )}
      <AssetVaultPickerModal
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
  const {
    imageModels,
    audioModels,
    customModels,
    addCustomModel,
    removeCustomModel,
  } = useModelsCatalog({ autoLoad: false });

  const availableImageModels = useMemo(() => {
    return imageModels.map((m) => m.id);
  }, [imageModels]);

  const availableAudioModels = useMemo(() => {
    return audioModels.map((m) => m.id);
  }, [audioModels]);

  const [config, setConfig] = useState<ChatRuntimeConfig>(() => ({
    ...resolveSelection(undefined, undefined, undefined, getStoredChatModel()),
    openuiMode: true,
    catalog: [],
    availableChatModels: [],
    availableImageModels: getGlobalImageModels().map((m) => m.id),
    availableAudioModels: getGlobalAudioModels().map((m) => m.id),
  }));

  useEffect(() => {
    setConfig((prev) => ({
      ...prev,
      availableImageModels,
      availableAudioModels,
    }));
  }, [
    availableImageModels.join(","),
    availableAudioModels.join(","),
  ]);

  useEffect(() => {
    const controller = new AbortController();
    let generation = 0;
    const refresh = async () => {
      const current = ++generation;
      try {
        const catalog = await fetchChatCatalog(config.apiKey, controller.signal);
        if (controller.signal.aborted || generation !== current) return;
        setConfig((prev) => ({ ...prev, catalog, availableChatModels: catalog?.map((m) => m.id) ?? DEFAULT_CHAT_MODELS }));
      } catch {
        if (!controller.signal.aborted && generation === current) setConfig((prev) => ({ ...prev, catalog: [], availableChatModels: [] }));
      }
    };
    const timer = window.setTimeout(refresh, config.apiKey ? 350 : 0);
    window.addEventListener("focus", refresh);
    const interval = window.setInterval(() => {
      if (document.visibilityState === "visible") void refresh();
    }, 60_000);
    return () => {
      controller.abort();
      window.clearTimeout(timer);
      window.removeEventListener("focus", refresh);
      window.clearInterval(interval);
    };
  }, [config.apiKey]);

  const configRef = useRef(config);
  configRef.current = config;

  const chatModelAdapter = useMemo(
    () => createChatModelAdapter(() => configRef.current),
    []
  );
  const attachmentAdapter = useMemo(
    () => createChatAttachmentAdapter(() => configRef.current.apiKey),
    []
  );
  const threadListAdapter = useMemo(
    () =>
      createBackendThreadListAdapter({
        getDefaultModel: () => configRef.current.model,
      }),
    []
  );

  const useLocalChatRuntime = useCallback(
    () =>
      useLocalRuntime(chatModelAdapter, {
        adapters: {
          attachments: attachmentAdapter,
        },
      }),
    [chatModelAdapter, attachmentAdapter]
  );

  const runtime = useRemoteThreadListRuntime({
    runtimeHook: useLocalChatRuntime,
    adapter: threadListAdapter,
  });

  return (
    <AssistantRuntimeProvider runtime={runtime}>
      <ChatWorkspaceInner
        themeMode={themeMode}
        config={config}
        onUpdateConfig={setConfig}
        customModels={customModels}
        onAddCustomModel={addCustomModel}
        onRemoveCustomModel={removeCustomModel}
      />
    </AssistantRuntimeProvider>
  );
};
