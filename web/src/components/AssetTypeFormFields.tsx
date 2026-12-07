import React, { useMemo, useState } from "react";
import {
  BrainCircuit,
  ChevronDown,
  ChevronRight,
  Crown,
  Eye,
  FileCode2,
  ImagePlus,
  Loader2,
  Plus,
  Sparkles,
  UploadCloud,
  Wand2,
  X,
} from "lucide-react";
import type {
  AssetAIModelInfo,
  AssetCollection,
  PromptVariable,
  ReversePromptResponse,
  UserAsset,
  UserAssetType,
} from "../api/client";

export interface GalleryItemDraft {
  id: string;
  previewUrl: string;
  dataUrl?: string;
  remoteUrl?: string;
  assetId?: string;
  file?: File;
  title: string;
  isCover: boolean;
  fileSize?: number;
  mimeType?: string;
}

export interface AssetDraftState {
  type: UserAssetType;
  sub_type: string;
  title: string;
  description: string;
  content: string;
  content_zh: string;
  negative_prompt: string;
  variables: PromptVariable[];
  collection_id: string;
  tagsText: string;
  is_pinned: boolean;
  cover_url: string;
  url: string;
  source_url: string;
  mime_type: string;
  file_size: number;
  // Type-specific structured meta
  meta: {
    model?: string;
    size?: string;
    mode?: string;
    quality?: string;
    camera_style?: string;
    duration?: string;
    aspect_ratio?: string;
    resolution?: string;
    temperature?: string;
    purpose?: string;
    gender?: string;
    locale?: string;
    style?: string;
    emotion?: string;
    voice_id?: string;
    appearance?: string;
    personality?: string;
    voice_preference?: string;
    fixed_prompt?: string;
    cover_frame_url?: string;
    visual_anchors?: string;
    lighting_variant?: string;
    state_variants?: string;
    scale_ref?: string;
    [key: string]: unknown;
  };
}

export function extractVariablesFromText(text: string): PromptVariable[] {
  const matches = text.match(/\[([^\[\]\n]{1,28})\]|\{\{([^\{\}\n]{1,28})\}\}/g) || [];
  const seen = new Set<string>();
  const out: PromptVariable[] = [];
  for (const raw of matches) {
    const key = raw.startsWith("{{")
      ? raw.slice(2, -2).trim()
      : raw.slice(1, -1).trim();
    if (!key || seen.has(key)) continue;
    seen.add(key);
    out.push({ key, label: key, default_value: key });
  }
  return out;
}

export function defaultSubTypeForAssetType(t: UserAssetType): string {
  switch (t) {
    case "prompt":
      return "image";
    case "image":
      return "artwork";
    case "video":
      return "clip";
    case "audio":
      return "voice_sample";
    case "character":
      return "role_card";
    case "scene":
      return "location";
    case "prop":
      return "narrative_prop";
    case "text":
      return "note";
    case "file":
      return "document";
  }
}

export function createEmptyAssetDraft(
  type: UserAssetType = "prompt",
  collectionId = ""
): AssetDraftState {
  return {
    type,
    sub_type: defaultSubTypeForAssetType(type),
    title: "",
    description: "",
    content: "",
    content_zh: "",
    negative_prompt: "",
    variables: [],
    collection_id: collectionId,
    tagsText: "",
    is_pinned: false,
    cover_url: "",
    url: "",
    source_url: "",
    mime_type: "",
    file_size: 0,
    meta: {},
  };
}

export function assetToDraftState(asset: UserAsset): AssetDraftState {
  let vars: PromptVariable[] = [];
  if (asset.variables_json) {
    try {
      const p = JSON.parse(asset.variables_json);
      if (Array.isArray(p)) vars = p;
    } catch {
      // ignore
    }
  }
  let parsedMeta: Record<string, unknown> = {};
  if (asset.meta_json) {
    try {
      const m = JSON.parse(asset.meta_json);
      if (m && typeof m === "object" && !Array.isArray(m)) {
        parsedMeta = m;
      }
    } catch {
      // ignore
    }
  }
  const str = (v: unknown) => (typeof v === "string" ? v : v != null ? String(v) : "");
  return {
    type: asset.type,
    sub_type: asset.sub_type || defaultSubTypeForAssetType(asset.type),
    title: asset.title || "",
    description: asset.description || "",
    content: asset.content || "",
    content_zh: asset.content_zh || str(parsedMeta.prompt_zh),
    negative_prompt: asset.negative_prompt || "",
    variables: vars,
    collection_id: asset.collection_id || "",
    tagsText: (asset.tags || []).join(", "),
    is_pinned: Boolean(asset.is_pinned),
    cover_url: asset.cover_url || "",
    url: asset.url || "",
    source_url: asset.source_url || "",
    mime_type: asset.mime_type || "",
    file_size: asset.file_size || 0,
    meta: {
      ...parsedMeta,
      model: str(parsedMeta.model),
      size: str(parsedMeta.size),
      mode: str(parsedMeta.mode),
      quality: str(parsedMeta.quality),
      camera_style: str(parsedMeta.camera_style),
      duration: str(parsedMeta.duration),
      aspect_ratio: str(parsedMeta.aspect_ratio),
      resolution: str(parsedMeta.resolution),
      temperature: str(parsedMeta.temperature),
      purpose: str(parsedMeta.purpose) || asset.sub_type || "",
      gender: str(parsedMeta.gender),
      locale: str(parsedMeta.locale),
      style: str(parsedMeta.style),
      emotion: str(parsedMeta.emotion),
      voice_id: str(parsedMeta.voice_id),
      appearance: str(parsedMeta.appearance),
      personality: str(parsedMeta.personality),
      voice_preference: str(parsedMeta.voice_preference),
      fixed_prompt: str(parsedMeta.fixed_prompt),
      cover_frame_url: str(parsedMeta.cover_frame_url),
      visual_anchors: Array.isArray(parsedMeta.visual_anchors)
        ? (parsedMeta.visual_anchors as string[]).join(", ")
        : str(parsedMeta.visual_anchors),
      lighting_variant: str(parsedMeta.lighting_variant),
      state_variants: str(parsedMeta.state_variants),
      scale_ref: str(parsedMeta.scale_ref),
    },
  };
}

export function draftStateToMetaJSON(draft: AssetDraftState): string {
  const cleaned: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(draft.meta || {})) {
    if (v !== undefined && v !== null && String(v).trim() !== "") {
      cleaned[k] = v;
    }
  }
  if (draft.content_zh.trim()) {
    cleaned.prompt_zh = draft.content_zh.trim();
  }
  return Object.keys(cleaned).length > 0 ? JSON.stringify(cleaned) : "";
}

export interface AssetTypeFormFieldsProps {
  draft: AssetDraftState;
  onChange: (next: AssetDraftState) => void;
  collections: AssetCollection[];
  // Gallery attachments (used for prompt & character)
  galleryItems?: GalleryItemDraft[];
  onAddGalleryFiles?: (files: FileList | File[]) => void;
  onRemoveGalleryItem?: (id: string) => void;
  onSetCoverItem?: (id: string) => void;
  // Image preview / multi-image queue & reverse prompt
  imagePreviewUrls?: string[];
  activeImageIndex?: number;
  onSelectImageIndex?: (idx: number) => void;
  aiModels?: AssetAIModelInfo[];
  selectedVisionModel?: string;
  onChangeVisionModel?: (model: string) => void;
  autoReverse?: boolean;
  onToggleAutoReverse?: (next: boolean) => void;
  reversingPrompt?: boolean;
  reverseResult?: ReversePromptResponse | null;
  onTriggerReversePrompt?: () => void;
  onApplyReverseToImage?: (res: ReversePromptResponse) => void;
  onUpgradeToPromptBundle?: (res: ReversePromptResponse) => void;
  compact?: boolean;
}

export const AssetTypeFormFields: React.FC<AssetTypeFormFieldsProps> = ({
  draft,
  onChange,
  collections,
  galleryItems = [],
  onAddGalleryFiles,
  onRemoveGalleryItem,
  onSetCoverItem,
  imagePreviewUrls = [],
  activeImageIndex = 0,
  onSelectImageIndex,
  aiModels = [],
  selectedVisionModel = "",
  onChangeVisionModel,
  autoReverse = false,
  onToggleAutoReverse,
  reversingPrompt = false,
  reverseResult = null,
  onTriggerReversePrompt,
  onApplyReverseToImage,
  onUpgradeToPromptBundle,
  compact = false,
}) => {
  const [promptLangTab, setPromptLangTab] = useState<"split" | "en" | "zh">("split");
  const [textModeTab, setTextModeTab] = useState<"edit" | "preview">("edit");
  const [reasoningOpen, setReasoningOpen] = useState(false);
  const [newVarKey, setNewVarKey] = useState("");
  const galleryFileRef = React.useRef<HTMLInputElement | null>(null);

  const setMeta = (patch: Partial<AssetDraftState["meta"]>) => {
    onChange({
      ...draft,
      meta: { ...draft.meta, ...patch },
    });
  };

  const visionModels = useMemo(() => {
    const vis = aiModels.filter((m) => m.supports_vision);
    return vis.length > 0 ? vis : aiModels;
  }, [aiModels]);

  const syncVariablesFromPrompt = () => {
    const detected = extractVariablesFromText(
      draft.content + "\n" + draft.content_zh
    );
    const existingMap = new Map(draft.variables.map((v) => [v.key, v]));
    const merged = detected.map((d) => existingMap.get(d.key) || d);
    onChange({ ...draft, variables: merged });
  };

  const addCustomVariable = () => {
    const key = newVarKey.trim().replace(/[\[\]{}]/g, "");
    if (!key) return;
    if (draft.variables.some((v) => v.key === key)) {
      setNewVarKey("");
      return;
    }
    onChange({
      ...draft,
      variables: [...draft.variables, { key, label: key, default_value: key }],
    });
    setNewVarKey("");
  };

  const renderCommonTitleCollectionTags = (titlePlaceholder: string) => (
    <div className="space-y-2.5 text-xs">
      <div className={compact ? "space-y-2" : "grid grid-cols-1 sm:grid-cols-2 gap-2.5"}>
        <label className="block space-y-1">
          <span className="text-[11px] font-medium z-text-muted">资产标题</span>
          <input
            type="text"
            value={draft.title}
            onChange={(e) => onChange({ ...draft, title: e.target.value })}
            placeholder={titlePlaceholder}
            className="w-full rounded-xl p-input px-3 py-1.5 text-xs"
          />
        </label>
        <label className="block space-y-1">
          <span className="text-[11px] font-medium z-text-muted">所属合集</span>
          <select
            value={draft.collection_id}
            onChange={(e) => onChange({ ...draft, collection_id: e.target.value })}
            className="w-full rounded-xl p-input px-3 py-1.5 text-xs"
          >
            <option value="">未归档</option>
            {collections.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
        </label>
      </div>
      <div className={compact ? "space-y-2" : "grid grid-cols-1 sm:grid-cols-2 gap-2.5 items-center"}>
        <label className="block space-y-1">
          <span className="text-[11px] font-medium z-text-muted">标签（逗号分隔）</span>
          <input
            type="text"
            value={draft.tagsText}
            onChange={(e) => onChange({ ...draft, tagsText: e.target.value })}
            placeholder="赛博朋克, 胶片感, 人像"
            className="w-full rounded-xl p-input px-3 py-1.5 text-xs"
          />
        </label>
        <label className="block space-y-1">
          <span className="text-[11px] font-medium z-text-muted">简短备注 / 说明</span>
          <input
            type="text"
            value={draft.description}
            onChange={(e) => onChange({ ...draft, description: e.target.value })}
            placeholder="适用场景、出处或使用说明"
            className="w-full rounded-xl p-input px-3 py-1.5 text-xs"
          />
        </label>
      </div>
    </div>
  );

  const renderGalleryAttachmentZone = (heading: string, helper: string) => (
    <div className="rounded-2xl border z-border p-3 space-y-2.5 z-muted/30">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <div className="text-xs font-semibold z-text flex items-center gap-1.5">
            <ImagePlus size={14} className="text-indigo-500" />
            <span>{heading}</span>
            {galleryItems.length > 0 && (
              <span className="rounded-full px-1.5 py-0.5 text-[10px] p-badge-indigo border font-mono-num">
                {galleryItems.length} 张
              </span>
            )}
          </div>
          <p className="text-[11px] z-text-muted mt-0.5">{helper}</p>
        </div>
        {onAddGalleryFiles && (
          <>
            <button
              type="button"
              onClick={() => galleryFileRef.current?.click()}
              className="inline-flex items-center gap-1 rounded-xl border z-border z-surface px-2.5 py-1 text-[11px] font-medium z-text hover:bg-muted cursor-pointer"
            >
              <UploadCloud size={12} />
              <span>添加效果图</span>
            </button>
            <input
              ref={galleryFileRef}
              type="file"
              accept="image/*"
              multiple
              className="hidden"
              onChange={(e) => {
                if (e.target.files && e.target.files.length > 0) {
                  onAddGalleryFiles(e.target.files);
                }
                e.target.value = "";
              }}
            />
          </>
        )}
      </div>

      {galleryItems.length > 0 ? (
        <div className="grid grid-cols-3 sm:grid-cols-4 gap-2">
          {galleryItems.map((item) => (
            <div
              key={item.id}
              className={`group relative rounded-xl overflow-hidden border ${
                item.isCover ? "border-indigo-500 ring-2 ring-indigo-500/20" : "z-border"
              } z-surface`}
            >
              <div className="aspect-square w-full overflow-hidden z-muted">
                <img
                  src={item.previewUrl}
                  alt={item.title}
                  className="h-full w-full object-cover"
                />
              </div>
              {item.isCover && (
                <span className="absolute top-1 left-1 inline-flex items-center gap-0.5 rounded-md bg-indigo-600/90 text-white px-1.5 py-0.5 text-[9px] font-medium shadow">
                  <Crown size={9} />
                  <span>封面</span>
                </span>
              )}
              <div className="absolute inset-x-0 bottom-0 p-1 bg-gradient-to-t from-black/75 via-black/40 to-transparent flex items-center justify-between gap-1 opacity-0 group-hover:opacity-100 transition-opacity">
                {onSetCoverItem && !item.isCover ? (
                  <button
                    type="button"
                    onClick={() => onSetCoverItem(item.id)}
                    className="rounded px-1.5 py-0.5 text-[9px] bg-white/90 text-zinc-900 font-medium hover:bg-white cursor-pointer"
                  >
                    设为封面
                  </button>
                ) : (
                  <span className="text-[9px] text-white/80 px-1 truncate">{item.title}</span>
                )}
                {onRemoveGalleryItem && (
                  <button
                    type="button"
                    onClick={() => onRemoveGalleryItem(item.id)}
                    className="rounded p-0.5 bg-rose-600/90 text-white hover:bg-rose-500 cursor-pointer"
                    title="移除"
                  >
                    <X size={10} />
                  </button>
                )}
              </div>
            </div>
          ))}
        </div>
      ) : (
        onAddGalleryFiles && (
          <div
            onDragOver={(e) => e.preventDefault()}
            onDrop={(e) => {
              e.preventDefault();
              if (e.dataTransfer.files?.length) {
                onAddGalleryFiles(e.dataTransfer.files);
              }
            }}
            onClick={() => galleryFileRef.current?.click()}
            className="rounded-xl border border-dashed z-border py-4 px-3 text-center text-[11px] z-text-muted hover:border-indigo-500/50 hover:z-text cursor-pointer transition"
          >
            拖拽或点击上传效果图，也可以在弹窗内直接 <kbd className="px-1 py-0.5 rounded z-muted">Ctrl+V</kbd> 粘贴多张截图
          </div>
        )
      )}
    </div>
  );

  // ─── 1. PROMPT 专属表单 ───────────────────────────────────────────────────
  if (draft.type === "prompt") {
    const sub = draft.sub_type || "image";
    const subOptions = [
      { id: "image", label: "生图工坊" },
      { id: "video", label: "视频工坊" },
      { id: "chat_system", label: "对话系统" },
      { id: "drama", label: "短剧分镜" },
      { id: "general", label: "通用模板" },
    ];
    return (
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1">
            <span className="text-[11px] z-text-muted mr-1">适用工坊:</span>
            {subOptions.map((opt) => (
              <button
                key={opt.id}
                type="button"
                onClick={() => onChange({ ...draft, sub_type: opt.id })}
                className={`px-2.5 py-1 rounded-lg text-[11px] border cursor-pointer transition ${
                  sub === opt.id
                    ? "p-chip-active font-medium"
                    : "z-border z-text-sec hover:bg-muted"
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>
          <div className="inline-flex items-center rounded-lg border z-border p-0.5 z-surface text-[10px]">
            {(
              [
                { id: "split", label: "双语分栏" },
                { id: "en", label: "仅英文" },
                { id: "zh", label: "仅中文" },
              ] as const
            ).map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => setPromptLangTab(t.id)}
                className={`px-2 py-0.5 rounded-md cursor-pointer ${
                  promptLangTab === t.id ? "p-seg-active font-medium" : "z-text-muted"
                }`}
              >
                {t.label}
              </button>
            ))}
          </div>
        </div>

        {renderCommonTitleCollectionTags("如：赛博雨夜霓虹机甲精绘")}

        <div
          className={
            promptLangTab === "split" && !compact
              ? "grid grid-cols-1 md:grid-cols-2 gap-2.5"
              : "space-y-2.5"
          }
        >
          {(promptLangTab === "split" || promptLangTab === "en") && (
            <label className="block space-y-1 text-xs">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-medium z-text-muted">
                  英文正向提示词 (Prompt EN)
                </span>
                <button
                  type="button"
                  onClick={syncVariablesFromPrompt}
                  className="text-[10px] text-indigo-500 hover:underline cursor-pointer"
                >
                  识别 [变量] 槽位
                </button>
              </div>
              <textarea
                rows={compact ? 4 : 5}
                value={draft.content}
                onChange={(e) => onChange({ ...draft, content: e.target.value })}
                placeholder="Masterpiece, cinematic lighting, [subject] standing in neon rain..."
                className="w-full rounded-xl p-input px-3 py-2 text-xs font-mono-num"
              />
            </label>
          )}
          {(promptLangTab === "split" || promptLangTab === "zh") && (
            <label className="block space-y-1 text-xs">
              <span className="text-[11px] font-medium z-text-muted">
                中文提示词 / 语义对照 (Prompt ZH)
              </span>
              <textarea
                rows={compact ? 4 : 5}
                value={draft.content_zh}
                onChange={(e) => onChange({ ...draft, content_zh: e.target.value })}
                placeholder="电影感赛博霓虹雨夜，[subject] 站立在潮湿反光街道..."
                className="w-full rounded-xl p-input px-3 py-2 text-xs"
              />
            </label>
          )}
        </div>

        <label className="block space-y-1 text-xs">
          <span className="text-[11px] font-medium z-text-muted">负向提示词 (Negative Prompt)</span>
          <input
            type="text"
            value={draft.negative_prompt}
            onChange={(e) => onChange({ ...draft, negative_prompt: e.target.value })}
            placeholder="blurry, lowres, deformed, extra fingers, watermark..."
            className="w-full rounded-xl p-input px-3 py-1.5 text-xs font-mono-num"
          />
        </label>

        {/* Variable chips */}
        <div className="rounded-xl border z-border p-2.5 space-y-2 z-surface">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[11px] font-semibold z-text-sec">
              [变量] 槽位配置 ({draft.variables.length})
            </span>
            <div className="flex items-center gap-1">
              <input
                type="text"
                value={newVarKey}
                onChange={(e) => setNewVarKey(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    addCustomVariable();
                  }
                }}
                placeholder="新增变量名"
                className="w-24 rounded-lg p-input px-2 py-0.5 text-[11px]"
              />
              <button
                type="button"
                onClick={addCustomVariable}
                className="inline-flex items-center gap-0.5 rounded-lg border z-border px-2 py-0.5 text-[11px] z-text hover:bg-muted cursor-pointer"
              >
                <Plus size={11} />
                <span>添加</span>
              </button>
            </div>
          </div>
          {draft.variables.length > 0 ? (
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-1.5">
              {draft.variables.map((v, idx) => (
                <div
                  key={v.key}
                  className="flex items-center gap-1.5 rounded-lg border z-border px-2 py-1 z-muted/40 text-[11px]"
                >
                  <span className="rounded px-1.5 py-0.5 p-badge-indigo border font-mono-num shrink-0">
                    [{v.key}]
                  </span>
                  <input
                    type="text"
                    value={v.default_value}
                    onChange={(e) => {
                      const next = [...draft.variables];
                      next[idx] = { ...v, default_value: e.target.value };
                      onChange({ ...draft, variables: next });
                    }}
                    placeholder="默认值"
                    className="flex-1 min-w-0 bg-transparent outline-none z-text text-[11px]"
                  />
                  <button
                    type="button"
                    onClick={() =>
                      onChange({
                        ...draft,
                        variables: draft.variables.filter((_, i) => i !== idx),
                      })
                    }
                    className="z-text-muted hover:text-rose-500 cursor-pointer"
                  >
                    <X size={11} />
                  </button>
                </div>
              ))}
            </div>
          ) : (
            <p className="text-[10px] z-text-muted">
              在提示词中使用 <code className="px-1 rounded z-muted">[主体]</code> 或{" "}
              <code className="px-1 rounded z-muted">{"{{style}}"}</code> 后点击「识别变量槽位」即可自动参数化。
            </p>
          )}
        </div>

        {/* Scenario-specific parameters */}
        <div className="rounded-xl border z-border p-2.5 space-y-2">
          <div className="text-[11px] font-semibold z-text-sec">
            {sub === "video"
              ? "视频生成推荐参数"
              : sub === "chat_system" || sub === "drama"
                ? "对话 / 短剧模型参数"
                : "生图推荐参数"}
          </div>
          {sub === "video" ? (
            <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 text-xs">
              <input
                type="text"
                value={draft.meta.model || ""}
                onChange={(e) => setMeta({ model: e.target.value })}
                placeholder="推荐模型 (veo-3)"
                className="rounded-lg p-input px-2.5 py-1.5 text-xs"
              />
              <input
                type="text"
                value={draft.meta.camera_style || ""}
                onChange={(e) => setMeta({ camera_style: e.target.value })}
                placeholder="运镜 (推进/环绕)"
                className="rounded-lg p-input px-2.5 py-1.5 text-xs"
              />
              <input
                type="text"
                value={draft.meta.duration || ""}
                onChange={(e) => setMeta({ duration: e.target.value })}
                placeholder="时长 (5s / 8s)"
                className="rounded-lg p-input px-2.5 py-1.5 text-xs"
              />
              <input
                type="text"
                value={draft.meta.aspect_ratio || ""}
                onChange={(e) => setMeta({ aspect_ratio: e.target.value })}
                placeholder="宽高比 (16:9)"
                className="rounded-lg p-input px-2.5 py-1.5 text-xs"
              />
            </div>
          ) : sub === "chat_system" || sub === "drama" ? (
            <div className="grid grid-cols-2 gap-2 text-xs">
              <input
                type="text"
                value={draft.meta.model || ""}
                onChange={(e) => setMeta({ model: e.target.value })}
                placeholder="默认模型 (如 gpt-5 / gemini-2.5-pro)"
                className="rounded-lg p-input px-2.5 py-1.5 text-xs"
              />
              <input
                type="text"
                value={draft.meta.temperature || ""}
                onChange={(e) => setMeta({ temperature: e.target.value })}
                placeholder="温度 (如 0.7)"
                className="rounded-lg p-input px-2.5 py-1.5 text-xs"
              />
            </div>
          ) : (
            <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 text-xs">
              <input
                type="text"
                value={draft.meta.model || ""}
                onChange={(e) => setMeta({ model: e.target.value })}
                placeholder="模型 (flux-schnell)"
                className="rounded-lg p-input px-2.5 py-1.5 text-xs"
              />
              <input
                type="text"
                value={draft.meta.size || ""}
                onChange={(e) => setMeta({ size: e.target.value })}
                placeholder="画幅 (1024x1024)"
                className="rounded-lg p-input px-2.5 py-1.5 text-xs"
              />
              <select
                value={draft.meta.mode || ""}
                onChange={(e) => setMeta({ mode: e.target.value })}
                className="rounded-lg p-input px-2.5 py-1.5 text-xs"
              >
                <option value="">模式 (自动)</option>
                <option value="generations">文生图 (generations)</option>
                <option value="edits">图生图 (edits)</option>
              </select>
              <input
                type="text"
                value={draft.meta.quality || ""}
                onChange={(e) => setMeta({ quality: e.target.value })}
                placeholder="质量 (hd / standard)"
                className="rounded-lg p-input px-2.5 py-1.5 text-xs"
              />
            </div>
          )}
        </div>

        {renderGalleryAttachmentZone(
          "关联效果图画廊（复合资产绑定）",
          "挂载多张成图将同时以独立「图片」资产入库并建立双向关联，设为封面后在提示词卡片直接预览。"
        )}
      </div>
    );
  }

  // ─── 2. IMAGE 专属表单（含多模态高级推理反推面板） ─────────────────────────
  if (draft.type === "image") {
    const activePreview =
      imagePreviewUrls[activeImageIndex] || imagePreviewUrls[0] || draft.url;
    const purposeOptions = [
      { id: "artwork", label: "成品图" },
      { id: "style_ref", label: "风格参考" },
      { id: "composition_ref", label: "构图参考" },
      { id: "character_ref", label: "角色立绘" },
      { id: "scene_ref", label: "场景参考" },
      { id: "prop_ref", label: "道具参考" },
      { id: "material_ref", label: "材质参考" },
    ];
    return (
      <div className="space-y-3">
        {activePreview && (
          <div className="rounded-2xl border z-border z-muted/40 p-2 space-y-2">
            <div className="max-h-64 w-full rounded-xl overflow-hidden bg-black/5 dark:bg-black/30 flex items-center justify-center">
              <img
                src={activePreview}
                alt={draft.title || "图片预览"}
                className="max-h-64 w-auto object-contain"
              />
            </div>
            {imagePreviewUrls.length > 1 && (
              <div className="flex items-center gap-1.5 overflow-x-auto pb-1">
                {imagePreviewUrls.map((u, idx) => (
                  <button
                    key={u + idx}
                    type="button"
                    onClick={() => onSelectImageIndex?.(idx)}
                    className={`size-12 rounded-lg overflow-hidden border shrink-0 cursor-pointer ${
                      idx === activeImageIndex
                        ? "border-indigo-500 ring-2 ring-indigo-500/30"
                        : "z-border opacity-70 hover:opacity-100"
                    }`}
                  >
                    <img src={u} alt={`预览 ${idx + 1}`} className="h-full w-full object-cover" />
                  </button>
                ))}
              </div>
            )}
          </div>
        )}

        {/* AI 深度推理反推提示词面板 */}
        {onTriggerReversePrompt && (
          <div className="rounded-2xl border border-indigo-500/30 bg-indigo-500/[0.04] p-3 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-xs font-semibold z-text">
                <BrainCircuit size={15} className="text-indigo-500" />
                <span>AI 看图深度思考反推提示词</span>
              </div>
              {onToggleAutoReverse && (
                <label className="inline-flex items-center gap-1.5 text-[11px] z-text-sec cursor-pointer">
                  <input
                    type="checkbox"
                    checked={autoReverse}
                    onChange={(e) => onToggleAutoReverse(e.target.checked)}
                  />
                  <span>粘贴图片自动反推</span>
                </label>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <select
                value={selectedVisionModel}
                onChange={(e) => onChangeVisionModel?.(e.target.value)}
                className="flex-1 min-w-[180px] rounded-xl p-input px-2.5 py-1.5 text-xs"
                aria-label="选择视觉推理模型"
              >
                <option value="auto">自动择优（推荐视觉推理模型）</option>
                {visionModels.map((m) => (
                  <option key={`${m.provider}:${m.id}`} value={m.id}>
                    {m.label}
                    {m.supports_reasoning ? " [深度思考]" : ""}
                    {m.recommended ? " ★推荐" : ""}
                  </option>
                ))}
              </select>
              <button
                type="button"
                onClick={onTriggerReversePrompt}
                disabled={reversingPrompt || !activePreview}
                className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 text-white px-3 py-1.5 text-xs font-medium hover:bg-indigo-500 cursor-pointer disabled:opacity-50"
              >
                {reversingPrompt ? (
                  <Loader2 size={13} className="animate-spin" />
                ) : (
                  <Wand2 size={13} />
                )}
                <span>{reversingPrompt ? "深度推理解析中..." : "AI 看图反推"}</span>
              </button>
            </div>

            {reverseResult && (
              <div className="space-y-2 pt-1 border-t border-indigo-500/20 text-xs">
                <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
                  <span className="z-text-muted">
                    模型:{" "}
                    <strong className="z-text">
                      {reverseResult.used_provider} / {reverseResult.used_model}
                    </strong>
                    {reverseResult.recommended_size ? ` · 建议画幅 ${reverseResult.recommended_size}` : ""}
                  </span>
                  <div className="flex flex-wrap items-center gap-1.5">
                    {onApplyReverseToImage && (
                      <button
                        type="button"
                        onClick={() => onApplyReverseToImage(reverseResult)}
                        className="rounded-lg border z-border z-surface px-2 py-1 text-[11px] font-medium z-text hover:bg-muted cursor-pointer"
                      >
                        回填到当前图片
                      </button>
                    )}
                    {onUpgradeToPromptBundle && (
                      <button
                        type="button"
                        onClick={() => onUpgradeToPromptBundle(reverseResult)}
                        className="inline-flex items-center gap-1 rounded-lg bg-emerald-600 text-white px-2.5 py-1 text-[11px] font-medium hover:bg-emerald-500 cursor-pointer"
                      >
                        <Sparkles size={11} />
                        <span>转为「提示词 + 效果图」复合资产</span>
                      </button>
                    )}
                  </div>
                </div>

                {reverseResult.reasoning && (
                  <div className="rounded-xl border z-border z-surface overflow-hidden">
                    <button
                      type="button"
                      onClick={() => setReasoningOpen((v) => !v)}
                      className="w-full px-2.5 py-1.5 flex items-center justify-between text-[11px] font-medium z-text-sec hover:bg-muted/50 cursor-pointer"
                    >
                      <span className="flex items-center gap-1">
                        {reasoningOpen ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                        <span>深度思考过程 (Reasoning Trace)</span>
                      </span>
                      <span className="text-[10px] z-text-muted">
                        {reverseResult.reasoning.length} 字
                      </span>
                    </button>
                    {reasoningOpen && (
                      <div className="px-2.5 pb-2.5 text-[11px] z-text-muted whitespace-pre-wrap leading-relaxed border-t z-border pt-2 max-h-40 overflow-y-auto">
                        {reverseResult.reasoning}
                      </div>
                    )}
                  </div>
                )}

                <div className="rounded-xl border z-border z-surface p-2 space-y-1">
                  <div className="text-[11px] font-semibold z-text">{reverseResult.title}</div>
                  <p className="text-[11px] font-mono-num z-text-sec whitespace-pre-wrap">
                    {reverseResult.prompt_en}
                  </p>
                  {reverseResult.prompt_zh && (
                    <p className="text-[11px] z-text-muted whitespace-pre-wrap">
                      {reverseResult.prompt_zh}
                    </p>
                  )}
                </div>
              </div>
            )}
          </div>
        )}

        <div className="flex flex-wrap items-center gap-1">
          <span className="text-[11px] z-text-muted mr-1">图片用途:</span>
          {purposeOptions.map((opt) => (
            <button
              key={opt.id}
              type="button"
              onClick={() => {
                onChange({
                  ...draft,
                  sub_type: opt.id,
                  meta: { ...draft.meta, purpose: opt.id },
                });
              }}
              className={`px-2.5 py-1 rounded-lg text-[11px] border cursor-pointer ${
                (draft.meta.purpose || draft.sub_type) === opt.id
                  ? "p-chip-active font-medium"
                  : "z-border z-text-sec hover:bg-muted"
              }`}
            >
              {opt.label}
            </button>
          ))}
        </div>

        {renderCommonTitleCollectionTags("如：赛博霓虹少女参考立绘")}

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 text-xs">
          <label className="block space-y-1">
            <span className="text-[11px] font-medium z-text-muted">附带正向提示词 (Prompt)</span>
            <textarea
              rows={3}
              value={draft.content}
              onChange={(e) => onChange({ ...draft, content: e.target.value })}
              placeholder="关联生图提示词..."
              className="w-full rounded-xl p-input px-3 py-1.5 text-xs font-mono-num"
            />
          </label>
          <div className="space-y-2">
            <label className="block space-y-1">
              <span className="text-[11px] font-medium z-text-muted">负向提示词</span>
              <input
                type="text"
                value={draft.negative_prompt}
                onChange={(e) => onChange({ ...draft, negative_prompt: e.target.value })}
                placeholder="blurry, lowres..."
                className="w-full rounded-xl p-input px-3 py-1.5 text-xs font-mono-num"
              />
            </label>
            <label className="block space-y-1">
              <span className="text-[11px] font-medium z-text-muted">分辨率 / 尺寸元信息</span>
              <input
                type="text"
                value={draft.meta.resolution || draft.meta.size || ""}
                onChange={(e) => setMeta({ resolution: e.target.value, size: e.target.value })}
                placeholder="如 1024x1536"
                className="w-full rounded-xl p-input px-3 py-1.5 text-xs font-mono-num"
              />
            </label>
          </div>
        </div>
      </div>
    );
  }

  // ─── 3. VIDEO 专属表单 ───────────────────────────────────────────────────
  if (draft.type === "video") {
    return (
      <div className="space-y-3">
        {draft.url && (
          <video
            src={draft.url}
            poster={draft.meta.cover_frame_url || draft.cover_url || undefined}
            controls
            className="w-full max-h-56 rounded-2xl border z-border bg-black"
          />
        )}
        <div className="flex flex-wrap items-center gap-1">
          <span className="text-[11px] z-text-muted mr-1">片段分类:</span>
          {[
            { id: "clip", label: "成片片段" },
            { id: "b_roll", label: "空镜 / B-Roll" },
            { id: "motion", label: "运镜参考" },
          ].map((opt) => (
            <button
              key={opt.id}
              type="button"
              onClick={() => onChange({ ...draft, sub_type: opt.id })}
              className={`px-2.5 py-1 rounded-lg text-[11px] border cursor-pointer ${
                draft.sub_type === opt.id ? "p-chip-active font-medium" : "z-border z-text-sec"
              }`}
            >
              {opt.label}
            </button>
          ))}
        </div>
        {renderCommonTitleCollectionTags("如：航拍雪山日出推镜")}
        <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 text-xs">
          <input
            type="text"
            value={draft.meta.camera_style || ""}
            onChange={(e) => setMeta({ camera_style: e.target.value })}
            placeholder="运镜 (缓推/环绕)"
            className="rounded-xl p-input px-2.5 py-1.5"
          />
          <input
            type="text"
            value={draft.meta.duration || ""}
            onChange={(e) => setMeta({ duration: e.target.value })}
            placeholder="时长 (如 5s)"
            className="rounded-xl p-input px-2.5 py-1.5"
          />
          <input
            type="text"
            value={draft.meta.resolution || ""}
            onChange={(e) => setMeta({ resolution: e.target.value })}
            placeholder="分辨率 (1080p)"
            className="rounded-xl p-input px-2.5 py-1.5"
          />
          <input
            type="text"
            value={draft.meta.aspect_ratio || ""}
            onChange={(e) => setMeta({ aspect_ratio: e.target.value })}
            placeholder="比例 (16:9 / 9:16)"
            className="rounded-xl p-input px-2.5 py-1.5"
          />
        </div>
        <label className="block space-y-1 text-xs">
          <span className="text-[11px] font-medium z-text-muted">封面帧 URL（可选）</span>
          <input
            type="text"
            value={draft.meta.cover_frame_url || draft.cover_url || ""}
            onChange={(e) => {
              onChange({
                ...draft,
                cover_url: e.target.value,
                meta: { ...draft.meta, cover_frame_url: e.target.value },
              });
            }}
            placeholder="https://... 或 /storage/images/..."
            className="w-full rounded-xl p-input px-3 py-1.5 text-xs"
          />
        </label>
        <label className="block space-y-1 text-xs">
          <span className="text-[11px] font-medium z-text-muted">视频生成提示词</span>
          <textarea
            rows={3}
            value={draft.content}
            onChange={(e) => onChange({ ...draft, content: e.target.value })}
            placeholder="描述主体运动、运镜节奏与光线变化..."
            className="w-full rounded-xl p-input px-3 py-2 text-xs font-mono-num"
          />
        </label>
      </div>
    );
  }

  // ─── 4. AUDIO 专属表单 ───────────────────────────────────────────────────
  if (draft.type === "audio") {
    return (
      <div className="space-y-3">
        {draft.url && (
          <div className="rounded-2xl border z-border p-3 z-muted/40">
            <audio src={draft.url} controls className="w-full h-9" />
          </div>
        )}
        <div className="flex flex-wrap items-center gap-1">
          <span className="text-[11px] z-text-muted mr-1">音频类型:</span>
          {[
            { id: "voice_sample", label: "音色样音" },
            { id: "dubbing", label: "角色配音" },
            { id: "bgm", label: "背景音乐 / 音效" },
          ].map((opt) => (
            <button
              key={opt.id}
              type="button"
              onClick={() => onChange({ ...draft, sub_type: opt.id })}
              className={`px-2.5 py-1 rounded-lg text-[11px] border cursor-pointer ${
                draft.sub_type === opt.id ? "p-chip-active font-medium" : "z-border z-text-sec"
              }`}
            >
              {opt.label}
            </button>
          ))}
        </div>
        {renderCommonTitleCollectionTags("如：温柔知性女声旁白")}
        <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 text-xs">
          <input
            type="text"
            value={draft.meta.gender || ""}
            onChange={(e) => setMeta({ gender: e.target.value })}
            placeholder="性别 (女声 / 男声)"
            className="rounded-xl p-input px-2.5 py-1.5"
          />
          <input
            type="text"
            value={draft.meta.locale || ""}
            onChange={(e) => setMeta({ locale: e.target.value })}
            placeholder="语种 (zh-CN / en-US)"
            className="rounded-xl p-input px-2.5 py-1.5"
          />
          <input
            type="text"
            value={draft.meta.style || ""}
            onChange={(e) => setMeta({ style: e.target.value })}
            placeholder="风格 (叙事 / 播音)"
            className="rounded-xl p-input px-2.5 py-1.5"
          />
          <input
            type="text"
            value={draft.meta.emotion || ""}
            onChange={(e) => setMeta({ emotion: e.target.value })}
            placeholder="情绪 (沉稳 / 欢快)"
            className="rounded-xl p-input px-2.5 py-1.5"
          />
        </div>
        <label className="block space-y-1 text-xs">
          <span className="text-[11px] font-medium z-text-muted">参考台词文本 (Transcript)</span>
          <textarea
            rows={3}
            value={draft.content}
            onChange={(e) => onChange({ ...draft, content: e.target.value })}
            placeholder="输入试听或克隆所用的参考台词文本..."
            className="w-full rounded-xl p-input px-3 py-2 text-xs"
          />
        </label>
      </div>
    );
  }

  // ─── 5. CHARACTER 专属表单（含多视图立绘画廊） ────────────────────────────
  if (draft.type === "character") {
    return (
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-1">
          <span className="text-[11px] z-text-muted mr-1">设定类型:</span>
          {[
            { id: "role_card", label: "角色卡" },
            { id: "persona", label: "对话人格" },
          ].map((opt) => (
            <button
              key={opt.id}
              type="button"
              onClick={() => onChange({ ...draft, sub_type: opt.id })}
              className={`px-2.5 py-1 rounded-lg text-[11px] border cursor-pointer ${
                draft.sub_type === opt.id ? "p-chip-active font-medium" : "z-border z-text-sec"
              }`}
            >
              {opt.label}
            </button>
          ))}
        </div>
        {renderCommonTitleCollectionTags("角色姓名（如：林墨 / Kaelen）")}
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-2 text-xs">
          <label className="block space-y-1">
            <span className="text-[11px] font-medium z-text-muted">外貌特征</span>
            <input
              type="text"
              value={draft.meta.appearance || ""}
              onChange={(e) => setMeta({ appearance: e.target.value })}
              placeholder="银色短发、琥珀瞳、黑色风衣"
              className="w-full rounded-xl p-input px-2.5 py-1.5"
            />
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium z-text-muted">性格设定</span>
            <input
              type="text"
              value={draft.meta.personality || ""}
              onChange={(e) => setMeta({ personality: e.target.value })}
              placeholder="冷静克制、外冷内热"
              className="w-full rounded-xl p-input px-2.5 py-1.5"
            />
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium z-text-muted">声线偏好</span>
            <input
              type="text"
              value={draft.meta.voice_preference || ""}
              onChange={(e) => setMeta({ voice_preference: e.target.value })}
              placeholder="低沉磁性男中音"
              className="w-full rounded-xl p-input px-2.5 py-1.5"
            />
          </label>
        </div>
        <label className="block space-y-1 text-xs">
          <span className="text-[11px] font-medium z-text-muted">
            生图固定外貌提示词 (Fixed Prompt for Consistency)
          </span>
          <input
            type="text"
            value={draft.meta.fixed_prompt || ""}
            onChange={(e) => setMeta({ fixed_prompt: e.target.value })}
            placeholder="1girl, silver bob hair, amber eyes, black trench coat, anime cel shading..."
            className="w-full rounded-xl p-input px-3 py-1.5 text-xs font-mono-num"
          />
        </label>
        <label className="block space-y-1 text-xs">
          <span className="text-[11px] font-medium z-text-muted">背景故事与人设详述</span>
          <textarea
            rows={4}
            value={draft.content}
            onChange={(e) => onChange({ ...draft, content: e.target.value })}
            placeholder="输入角色身世、核心冲突、说话口癖或互动规则..."
            className="w-full rounded-xl p-input px-3 py-2 text-xs"
          />
        </label>
        {renderGalleryAttachmentZone(
          "角色多视图定妆照 / 立绘画廊",
          "支持上传正面/侧面/三视图或不同服饰立绘，设为封面后在角色卡片上展示。"
        )}
      </div>
    );
  }

  // ─── 5.5 SCENE 专属表单（场景锚点、光照变体与空景画廊） ─────────────────
  if (draft.type === "scene") {
    return (
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-1">
          <span className="text-[11px] z-text-muted mr-1">场景分类:</span>
          {[
            { id: "location", label: "通用场景" },
            { id: "interior", label: "室内建筑" },
            { id: "exterior", label: "室外大景" },
          ].map((opt) => (
            <button
              key={opt.id}
              type="button"
              onClick={() => onChange({ ...draft, sub_type: opt.id })}
              className={`px-2.5 py-1 rounded-lg text-[11px] border cursor-pointer ${
                draft.sub_type === opt.id ? "p-chip-active font-medium" : "z-border z-text-sec"
              }`}
            >
              {opt.label}
            </button>
          ))}
        </div>
        {renderCommonTitleCollectionTags("场景名称（如：太虚仙宫大殿 / 深夜走廊）")}
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-xs">
          <label className="block space-y-1">
            <span className="text-[11px] font-medium z-text-muted">空间视觉锚点（逗号分隔）</span>
            <input
              type="text"
              value={draft.meta.visual_anchors || ""}
              onChange={(e) => setMeta({ visual_anchors: e.target.value })}
              placeholder="蟠龙金柱, 白玉丹墀, 悬空纱幔"
              className="w-full rounded-xl p-input px-2.5 py-1.5"
            />
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium z-text-muted">光照与时辰变体</span>
            <input
              type="text"
              value={draft.meta.lighting_variant || ""}
              onChange={(e) => setMeta({ lighting_variant: e.target.value })}
              placeholder="晨曦金光 / 暴雨冷蓝夜光"
              className="w-full rounded-xl p-input px-2.5 py-1.5"
            />
          </label>
        </div>
        <label className="block space-y-1 text-xs">
          <span className="text-[11px] font-medium z-text-muted">场景环境与建筑陈设描述</span>
          <textarea
            rows={4}
            value={draft.content}
            onChange={(e) => onChange({ ...draft, content: e.target.value })}
            placeholder="描述空间结构、材质色调、天气氛围与不可变参照物..."
            className="w-full rounded-xl p-input px-3 py-2 text-xs"
          />
        </label>
        {renderGalleryAttachmentZone(
          "场景空景图与多角度光照参考画廊",
          "支持上传空景正视图、广角全景或昼夜光影变体，设为封面后一键导入短剧画布。"
        )}
      </div>
    );
  }

  // ─── 5.6 PROP 专属表单（叙事道具、状态变体与尺度参照） ──────────────────
  if (draft.type === "prop") {
    return (
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-1">
          <span className="text-[11px] z-text-muted mr-1">道具分类:</span>
          {[
            { id: "narrative_prop", label: "关键道具" },
            { id: "artifact", label: "法宝 / 器物" },
            { id: "costume", label: "服饰 / 配饰" },
          ].map((opt) => (
            <button
              key={opt.id}
              type="button"
              onClick={() => onChange({ ...draft, sub_type: opt.id })}
              className={`px-2.5 py-1 rounded-lg text-[11px] border cursor-pointer ${
                draft.sub_type === opt.id ? "p-chip-active font-medium" : "z-border z-text-sec"
              }`}
            >
              {opt.label}
            </button>
          ))}
        </div>
        {renderCommonTitleCollectionTags("道具名称（如：青霜古剑 / 龙纹玉佩）")}
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 text-xs">
          <label className="block space-y-1">
            <span className="text-[11px] font-medium z-text-muted">状态变体（完好/破损/激活）</span>
            <input
              type="text"
              value={draft.meta.state_variants || ""}
              onChange={(e) => setMeta({ state_variants: e.target.value })}
              placeholder="未出鞘 / 灵力蓝光激活 / 裂纹"
              className="w-full rounded-xl p-input px-2.5 py-1.5"
            />
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] font-medium z-text-muted">尺度与握持参照</span>
            <input
              type="text"
              value={draft.meta.scale_ref || ""}
              onChange={(e) => setMeta({ scale_ref: e.target.value })}
              placeholder="单手持握，长约 1.05 米"
              className="w-full rounded-xl p-input px-2.5 py-1.5"
            />
          </label>
        </div>
        <label className="block space-y-1 text-xs">
          <span className="text-[11px] font-medium z-text-muted">道具外观材质与叙事细节描述</span>
          <textarea
            rows={4}
            value={draft.content}
            onChange={(e) => onChange({ ...draft, content: e.target.value })}
            placeholder="描述器物材质、纹理刻字、配色锁定与剧情作用..."
            className="w-full rounded-xl p-input px-3 py-2 text-xs"
          />
        </label>
        {renderGalleryAttachmentZone(
          "道具白底图 / 多状态参考画廊",
          "支持上传道具白底三视图与激活态参考图，供分镜首帧直接引用。"
        )}
      </div>
    );
  }

  // ─── 6. TEXT 专属表单（Markdown 编辑/预览 + 场景分类） ────────────────────
  if (draft.type === "text") {
    return (
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1">
            <span className="text-[11px] z-text-muted mr-1">文稿分类:</span>
            {[
              { id: "script", label: "脚本" },
              { id: "worldview", label: "世界观" },
              { id: "outline", label: "大纲" },
              { id: "dialogue", label: "对白" },
              { id: "note", label: "笔记" },
            ].map((opt) => (
              <button
                key={opt.id}
                type="button"
                onClick={() => onChange({ ...draft, sub_type: opt.id })}
                className={`px-2.5 py-1 rounded-lg text-[11px] border cursor-pointer ${
                  draft.sub_type === opt.id ? "p-chip-active font-medium" : "z-border z-text-sec"
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>
          <div className="inline-flex items-center rounded-lg border z-border p-0.5 z-surface text-[10px]">
            <button
              type="button"
              onClick={() => setTextModeTab("edit")}
              className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-md cursor-pointer ${
                textModeTab === "edit" ? "p-seg-active font-medium" : "z-text-muted"
              }`}
            >
              <FileCode2 size={11} />
              <span>编辑</span>
            </button>
            <button
              type="button"
              onClick={() => setTextModeTab("preview")}
              className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-md cursor-pointer ${
                textModeTab === "preview" ? "p-seg-active font-medium" : "z-text-muted"
              }`}
            >
              <Eye size={11} />
              <span>预览</span>
            </button>
          </div>
        </div>
        {renderCommonTitleCollectionTags("如：第三幕雨夜巷战剧本")}
        {textModeTab === "edit" ? (
          <textarea
            rows={8}
            value={draft.content}
            onChange={(e) => onChange({ ...draft, content: e.target.value })}
            placeholder="支持 Markdown 格式编写世界观设定、分幕剧本或创作笔记..."
            className="w-full rounded-xl p-input px-3 py-2 text-xs font-mono-num"
          />
        ) : (
          <div className="rounded-xl border z-border p-3 z-muted/30 min-h-[160px] max-h-72 overflow-y-auto space-y-1.5 text-xs z-text">
            {(draft.content || "（暂无正文内容）").split("\n").map((line, i) => {
              if (line.startsWith("# ")) {
                return (
                  <h3 key={i} className="text-sm font-bold pt-1">
                    {line.slice(2)}
                  </h3>
                );
              }
              if (line.startsWith("## ")) {
                return (
                  <h4 key={i} className="text-xs font-semibold pt-1">
                    {line.slice(3)}
                  </h4>
                );
              }
              if (line.startsWith("- ") || line.startsWith("* ")) {
                return (
                  <div key={i} className="pl-3 before:content-['•'] before:mr-1.5">
                    {line.slice(2)}
                  </div>
                );
              }
              return (
                <p key={i} className="leading-relaxed whitespace-pre-wrap">
                  {line || "\u00A0"}
                </p>
              );
            })}
          </div>
        )}
      </div>
    );
  }

  // ─── 7. FILE 专属表单 ────────────────────────────────────────────────────
  return (
    <div className="space-y-3">
      {renderCommonTitleCollectionTags("如：角色设定参考手册.pdf")}
      <div className="rounded-xl border z-border p-3 z-muted/30 flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="space-y-0.5">
          <div className="font-medium z-text">
            {draft.mime_type || "通用文档 / 附件"}
          </div>
          <div className="text-[11px] z-text-muted font-mono-num">
            {draft.file_size > 0
              ? `大小: ${(draft.file_size / 1024).toFixed(1)} KB`
              : "支持拖放或上传 PDF / JSON / TXT / ZIP 等任意文件"}
          </div>
        </div>
        {draft.url && (
          <a
            href={draft.url}
            target="_blank"
            rel="noreferrer"
            className="rounded-lg border z-border z-surface px-2.5 py-1 text-[11px] text-indigo-500 hover:underline"
          >
            打开 / 下载文件
          </a>
        )}
      </div>
      <label className="block space-y-1 text-xs">
        <span className="text-[11px] font-medium z-text-muted">文档摘要 / 使用说明</span>
        <textarea
          rows={4}
          value={draft.content}
          onChange={(e) => onChange({ ...draft, content: e.target.value })}
          placeholder="记录文档关键摘要或检索关键词..."
          className="w-full rounded-xl p-input px-3 py-2 text-xs"
        />
      </label>
    </div>
  );
};
