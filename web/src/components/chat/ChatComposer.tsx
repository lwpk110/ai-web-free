import { useEffect, useRef, useState, type ReactNode } from "react";
import { AttachmentPrimitive, ComposerPrimitive, useAui, useAuiState } from "@assistant-ui/react";
import {
  ArrowUp,
  Bot,
  FileText,
  FolderHeart,
  Globe,
  ImagePlus,
  MessageSquare,
  Paperclip,
  Plus,
  RotateCcw,
  ShieldAlert,
  Slash,
  Sparkles,
  Square,
  Wrench,
  X,
} from "lucide-react";
import { commandAt } from "../../lib/chat/conversation";
import { isImageCommand } from "../../lib/model-router";
import type { ServerChatPreset } from "../../api/client";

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

const UserAttachmentChip: React.FC = () => {
  const att = useAuiState((s) => s.attachment);
  const previewSrc =
    att.type === "image" && att.content
      ? (att.content.find((p) => p.type === "image") as { image?: string } | undefined)?.image
      : undefined;

  return (
    <AttachmentPrimitive.Root className="inline-flex items-center gap-1.5 rounded-lg border z-border bg-[var(--bg-canvas)] px-2 py-1 text-xs">
      {previewSrc ? (
        <img src={previewSrc} alt={att.name} className="h-5 w-5 rounded object-cover shrink-0" />
      ) : (
        <FileText size={12} className="z-text-sec shrink-0" />
      )}
      <span
        title={att.content?.find((p) => p.type === "text")?.text || att.name}
        className="max-w-[160px] truncate z-text font-medium"
      >
        <AttachmentPrimitive.Name />
      </span>
      <AttachmentPrimitive.Remove
        aria-label={"移除 " + att.name}
        className="ml-0.5 rounded p-0.5 z-text-muted hover:text-rose-500 hover:bg-rose-500/10 cursor-pointer"
      >
        <X size={11} />
      </AttachmentPrimitive.Remove>
    </AttachmentPrimitive.Root>
  );
};

const COMPOSER_ATTACHMENT_COMPONENTS = {
  Attachment: UserAttachmentChip,
};

type Props = {
  selectors: ReactNode;
  conflict: string;
  loading: boolean;
  leaving: boolean;
  newThread: () => void;
  editingImage: boolean;
  presets?: ServerChatPreset[];
  openTemplates: () => void;
  openAssets: () => void;
  openHistory: () => void;
  citeAgent: (agent: ServerChatPreset) => void;
  stopStream: () => boolean;
  onSend: () => void;
};

type Suggestion = {
  label: string;
  detail?: string;
  icon: SlashSkillDef["icon"];
  run: () => void;
};

export function ChatComposer({
  selectors,
  conflict,
  loading,
  leaving,
  newThread,
  editingImage,
  presets,
  openTemplates,
  openAssets,
  openHistory,
  citeAgent,
  onSend,
  stopStream,
}: Props) {
  const aui = useAui();
  const box = useRef<HTMLTextAreaElement>(null);
  const files = useRef<HTMLButtonElement>(null);
  const popup = useRef<HTMLDivElement>(null);
  const composing = useRef(false);
  const [match, setMatch] = useState<ReturnType<typeof commandAt>>();
  const [index, setIndex] = useState(0);
  const running = useAuiState((s) => s.thread.isRunning);
  const ready = useAuiState((s) => s.composer.canSend);
  const exempt = useAuiState((s) => {
    if (!conflict) return false;
    const text = s.composer.text.trim();
    return (editingImage && !text.startsWith("/")) || isImageCommand(text) || /^\/(crawl|voice|crawl-voice)\b/i.test(text);
  });
  const blocked = leaving || loading || (!!conflict && !exempt);
  const slash = match?.token.startsWith("/");
  const q = match?.token.slice(1).toLowerCase() || "";

  function detect(input: HTMLTextAreaElement) {
    if (composing.current) return;
    const next = input.selectionStart === input.selectionEnd ? commandAt(input.value, input.selectionStart) : undefined;
    setMatch((prev) => (prev?.token === next?.token && prev?.end === next?.end ? prev : next));
    setIndex(0);
  }
  function replace(value = "") {
    if (!match) return;
    const text = aui.composer().getState().text;
    aui.composer().setText(text.slice(0, match.start) + value + text.slice(match.end));
    setMatch(undefined);
    box.current?.focus();
    requestAnimationFrame(() => box.current?.setSelectionRange(match.start + value.length, match.start + value.length));
  }
  function open(token: string) {
    if (match?.token === token && match.start === match.end) {
      setMatch(undefined);
      box.current?.focus();
      return;
    }
    const cursor = box.current?.selectionStart || 0;
    box.current?.focus();
    setMatch({ token, start: match?.token.startsWith(token) ? match.start : cursor, end: cursor });
    setIndex(0);
  }

  const options: Suggestion[] = !match
    ? []
    : slash
      ? SLASH_SKILLS.filter((s) => s.command.slice(1).startsWith(q) || s.label.toLowerCase().includes(q)).map((s) => ({
          label: s.command + "  " + s.label,
          detail: s.description,
          icon: s.icon,
          run: () => {
            if (s.command === "/clear") {
              replace();
              newThread();
            } else {
              // 从菜单插入命令时保留已经写好的正文。
              const text = aui.composer().getState().text;
              if (text.slice(match.end).trim() || match.start) {
                aui.composer().setText(s.command + " " + text.slice(0, match.start) + text.slice(match.end));
                setMatch(undefined);
                box.current?.focus();
              } else replace(s.defaultPrompt);
            }
          },
        }))
      : [
          {
            label: "本地文件",
            icon: Paperclip,
            run: () => {
              replace();
              files.current?.click();
            },
          },
          {
            label: "提示词模板",
            icon: Sparkles,
            run: () => { replace(); openTemplates(); },
          },
          {
            label: "资产库",
            icon: FolderHeart,
            run: () => {
              replace();
              openAssets();
            },
          },
          {
            label: "历史会话片段",
            icon: MessageSquare,
            run: () => {
              replace();
              openHistory();
            },
          },
          ...(presets || []).map((agent) => ({
            label: "Agent · " + agent.name,
            detail: "引用名称与简介，不切换 Agent",
            icon: Bot,
            run: () => {
              replace();
              citeAgent(agent);
            },
          })),
        ].filter((o) => o.label.toLowerCase().includes(q));

  useEffect(() => {
    popup.current?.children[index]?.scrollIntoView({ block: "nearest" });
  }, [index, match]);
  return (
    <ComposerPrimitive.AttachmentDropzone>
      <ComposerPrimitive.Root
        className="chat-compose"
        onBlur={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget)) setMatch(undefined);
        }}
        onSubmit={(e) => {
          if (blocked || !ready || running || composing.current) {
            e.preventDefault();
            return;
          }
          setMatch(undefined);
          onSend();
        }}
      >
        {!!options.length && (
          <div
            ref={popup}
            className="chat-suggestions"
            id="chat-options"
            role="listbox"
            aria-label={slash ? "快捷命令" : "引用内容"}
          >
            {options.map(({ icon: Icon, label, detail, run }, i) => (
              <button
                type="button"
                role="option"
                id={"chat-option-" + i}
                aria-selected={index === i}
                key={i}
                className="chat-link"
                onMouseDown={(e) => e.preventDefault()}
                onClick={run}
              >
                <Icon size={16} />
                <span className="min-w-0">
                  <span className="block truncate">{label}</span>
                  {detail && <small className="block truncate z-text-sec">{detail}</small>}
                </span>
              </button>
            ))}
          </div>
        )}
        <div className="flex flex-wrap gap-1.5 empty:hidden max-h-[15dvh] overflow-y-auto">
          <ComposerPrimitive.Attachments components={COMPOSER_ATTACHMENT_COMPONENTS} />
        </div>
        <ComposerPrimitive.Input
          rows={1}
          disabled={leaving}
          cancelOnEscape={!running}
          maxRows={6}
          ref={box}
          aria-label="消息"
          placeholder="输入消息，/ 快捷命令，@ 引用内容"
          aria-controls={options.length ? "chat-options" : undefined}
          aria-activedescendant={options.length ? "chat-option-" + index : undefined}
          onCompositionStart={() => {
            composing.current = true;
            setMatch(undefined);
          }}
          onCompositionEnd={(e) => {
            composing.current = false;
            detect(e.currentTarget);
          }}
          onChange={(e) => detect(e.currentTarget)}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing || composing.current || e.keyCode === 229) return;
            if (e.key === "Escape" && running && !options.length) {
              e.preventDefault();
              if (!stopStream()) aui.composer().cancel();
              return;
            }
            if (!options.length || e.shiftKey || e.altKey || e.metaKey || e.ctrlKey) return;
            if (e.key === "ArrowDown" || e.key === "ArrowUp") {
              e.preventDefault();
              setIndex((i) => (i + (e.key === "ArrowDown" ? 1 : -1) + options.length) % options.length);
            } else if (e.key === "Enter") {
              e.preventDefault();
              options[index]?.run();
            } else if (e.key === "Escape" || e.key === "ArrowLeft" || e.key === "ArrowRight") {
              setMatch(undefined);
            }
          }}
          onClick={(e) => detect(e.currentTarget)}
          onKeyUp={(e) => {
            if (["Home", "End", "ArrowLeft", "ArrowRight"].includes(e.key)) detect(e.currentTarget);
          }}
        />
        <div className="chat-tools">
          <button
            type="button"
            className="chat-icon"
            aria-label="添加引用"
            title="引用文件、模板、资产、会话或 Agent"
            onClick={() => open("@")}
          >
            <Plus size={19} />
          </button>
          <ComposerPrimitive.AddAttachment ref={files} className="chat-icon chat-wide" aria-label="添加附件" title="添加附件">
            <Paperclip size={16} />
          </ComposerPrimitive.AddAttachment>
          <button type="button" className="chat-icon chat-wide" aria-label="快捷命令" onClick={() => open("/")}>
            <Slash size={15} />
          </button>
          {selectors}
          {running ? (
            <ComposerPrimitive.Cancel
              onClick={(e) => {
                if (stopStream()) e.preventDefault();
              }}
              className="chat-send bg-rose-600"
              aria-label="停止生成"
            >
              <Square size={14} fill="currentColor" />
            </ComposerPrimitive.Cancel>
          ) : (
            <button
              type="submit"
              className="chat-send"
              aria-label="发送"
              title={loading ? "正在加载消息" : blocked ? conflict : "发送"}
              disabled={!ready || blocked}
            >
              <ArrowUp size={20} />
            </button>
          )}
        </div>
      </ComposerPrimitive.Root>
    </ComposerPrimitive.AttachmentDropzone>
  );
}
