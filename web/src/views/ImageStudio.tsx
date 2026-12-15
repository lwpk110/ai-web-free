import React, { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  BookmarkPlus,
  Check,
  ChevronLeft,
  ChevronRight,
  Clapperboard,
  Copy,
  Database,
  Dices,
  Download,
  ExternalLink,
  Flame,
  FolderHeart,
  FolderKanban,
  GitCompare,
  Globe,
  Heart,
  Image as ImageIcon,
  KeyRound,
  Layers,
  Link2,
  Loader2,
  Maximize2,
  MessageSquarePlus,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  RefreshCw,
  Repeat2,
  Search,
  SlidersHorizontal,
  Sparkles,
  Star,
  ThumbsUp,
  Trash2,
  UploadCloud,
  Wand2,
  X,
  ZoomIn,
  ZoomOut,
} from "lucide-react";
import {
  createUserAsset,
  editImageWithReferences,
  expandImagePrompt,
  fetchDramaProjects,
  fetchPromptPlaza,
  fetchProviderDescriptors,
  generateImage,
  triggerPromptPlazaSync,
  type DramaProjectRecord,
  type PromptPlazaItem,
  type PromptSyncStatus,
  type PromptVariable,
  type ProviderDescriptor,
  type UserAsset,
  type WorkNode,
} from "../api/client";
import { NoticeBanner } from "../components/ui";
import { PromptChatAssistant } from "../components/PromptChatAssistant";
const CloudKeyConfigModal = lazy(() =>
  import("../components/CloudKeyConfigModal").then((m) => ({ default: m.CloudKeyConfigModal }))
);
import { ChannelMark } from "../components/branding/ChannelMark";
import {
  QuickSaveAssetButton,
} from "../components/AssetVaultPickerModal";
const AssetVaultPickerModal = lazy(() =>
  import("../components/AssetVaultPickerModal").then((m) => ({ default: m.AssetVaultPickerModal }))
);
import {
  buildFilmstripEntries,
  formatRelativeTime,
  generateBatchId,
  groupImageBatches,
  groupProjectCollectionRows,
  parseStudioHashParams,
  resolveAspectRatioCss,
  resolveImageAspectRatioCss,
  StudioDetailsLineage,
  StudioFilmstrip,
  StudioImageStageGrid,
  StudioStage,
  type AllWorksDrawerView,
  type FilmstripBatchLike,
  type StudioFilmstripTile,
  type StudioImageBatch,
  type StudioMenuItem,
  type StudioMetadataEntry,
  type StudioStageAction,
} from "../components/studio";
const StudioAllWorksDrawer = lazy(() =>
  import("../components/studio/StudioAllWorksDrawer").then((m) => ({ default: m.StudioAllWorksDrawer }))
);
import {
  ASSET_DISPATCH_EVENT,
  consumePendingAssetDispatch,
  parseAssetMeta,
  parseAssetVariables,
  type AssetDispatchPayload,
} from "../lib/assetBridge";
import { dispatchChatRemix } from "../lib/chatRemixBridge";
import { dispatchDramaCanvas } from "../lib/dramaCanvasBridge";
import {
  extractClipboardImageFiles,
  isModalContextActive,
  MAX_IMAGE_REFERENCE_FILES,
  mergeReferenceFiles,
  resolvePasteReferenceOutcome,
  resolveReferenceUploadNotice,
  supportsImageReferenceEdits,
} from "../lib/imageReferencePaste";
import {
  buildChatGPTImageModelCards,
  buildImageChannels,
  buildUnavailableImageChannels,
  isChatGPTImageModelId,
  providerSupportsImageGeneration,
} from "../lib/imageChannelModels";
import { toThumbImageUrl } from "../lib/mediaUrl";
import { useModelsCatalog } from "../lib/models";
import {
  base64ToBlob,
  clearUnifiedImages,
  dataUrlToBlob,
  deleteUnifiedImage,
  loadUnifiedFavoritePromptIds,
  loadUnifiedImages,
  saveUnifiedImage,
  toggleUnifiedFavorite,
  toggleUnifiedFavoritePromptId,
  updateUnifiedImageMetadata,
  type HydratedImageItem,
  type StoredImageRecord,
} from "../lib/storage";

const GENERATING_STAGE_ID = "__generating__";

const MODEL_CARDS = [
  {
    id: "gpt-image-2.5-sunburst",
    desc: "高细节建筑、光影与摄影精绘",
    tag: "精绘",
  },
  {
    id: "gpt-image-2.5-flare",
    desc: "极速低延迟出图，适合快速草稿",
    tag: "极速",
  },
  {
    id: "gpt-image-2.5",
    desc: "标准平衡文生图与图生图编辑",
    tag: "标准",
  },
  {
    id: "gpt-image-2.6",
    desc: "最新预览图像档位",
    tag: "预览",
  },
  {
    id: "gpt-image-1",
    desc: "OpenAI 标准文生图兼容别名",
    tag: "兼容",
  },
  {
    id: "dall-e-3",
    desc: "OpenAI 标准兼容自动映射",
    tag: "兼容",
  },
  {
    id: "grok-2-image",
    desc: "xAI Aurora 原生文生图",
    tag: "生图",
  },
  {
    id: "flux-schnell",
    desc: "硅基流动 FLUX.1 极速生图",
    tag: "永久免费",
  },
  {
    id: "wanx-v1",
    desc: "阿里云百炼通义万相高质量生图",
    tag: "万相免费",
  },
  {
    id: "jimeng-4.5",
    desc: "字节即梦 4.5 电影级质感生图",
    tag: "每日积分",
  },
  {
    id: "gemini-2.5-flash-image",
    desc: "Google Gemini Nano Banana 快速生图与多图参考编辑",
    tag: "Gemini生图",
  },
  {
    id: "gemini-3-pro-image",
    desc: "Google Gemini 3 Pro Nano Banana 高精细节生图编辑",
    tag: "Gemini旗舰",
  },
  {
    id: "imagen-4",
    desc: "Google Imagen 4 / Labs Whisk 高清摄影质感",
    tag: "Imagen 4",
  },
  {
    id: "imagen-3",
    desc: "Google Imagen 3 均衡生图与创意排版",
    tag: "Imagen 3",
  },
  {
    id: "nano-banana",
    desc: "Google Gemini 原生图像生成与参考编辑",
    tag: "Nano Banana",
  },
];

const ASPECT_OPTIONS = [
  {
    value: "1024x1024",
    label: "1:1",
    sub: "1024×1024",
    rect: { x: 4, y: 4, w: 12, h: 12 },
  },
  {
    value: "1792x1024",
    label: "16:9",
    sub: "1792×1024",
    rect: { x: 2, y: 5, w: 16, h: 10 },
  },
  {
    value: "1024x1792",
    label: "9:16",
    sub: "1024×1792",
    rect: { x: 5, y: 2, w: 10, h: 16 },
  },
];

const GALLERY_CATEGORIES = [
  { value: "all", label: "全部作品" },
  { value: "short-drama", label: "短剧创作" },
  { value: "character_portrait", label: "角色设定" },
  { value: "scene_anchor", label: "场景设定" },
  { value: "prop", label: "核心道具" },
  { value: "storyboard_frame", label: "分镜首帧" },
  { value: "reference", label: "参考素材" },
  { value: "general", label: "通用生图" },
] as const;

const GALLERY_SOURCE_LABELS: Record<string, string> = {
  image_studio: "图像工坊",
  drama_canvas: "短剧画布",
  mcp: "MCP 统一创作",
  mcp_drama: "MCP 短剧",
  crawler: "网络采集",
  imported: "导入素材",
};

function normalizeGalleryFilterCategory(category?: string): string {
  switch (category || "general") {
    case "character":
      return "character_portrait";
    case "scene":
      return "scene_anchor";
    case "storyboard":
      return "storyboard_frame";
    default:
      return category || "general";
  }
}

function galleryCategoryLabel(category?: string): string {
  const normalized = normalizeGalleryFilterCategory(category);
  return GALLERY_CATEGORIES.find((item) => item.value === normalized)?.label || "通用生图";
}

const PROMPT_TOOLBAR_BTN_CLS =
  "inline-flex h-7 shrink-0 items-center justify-center gap-1 whitespace-nowrap rounded-lg border z-border z-canvas z-ghost-btn px-2 py-1 text-[11px] font-medium z-text-sec cursor-pointer disabled:opacity-45";

const FALLBACK_PRESETS = [
  {
    label: "短剧霸总定妆",
    prompt:
      "Vertical 9:16 Chinese modern drama male CEO portrait in bespoke matte black suit inside a glass penthouses overlooking night city skyline, dramatic rim lighting, 85mm cinema photography",
  },
  {
    label: "古装仙侠女主",
    prompt:
      "Vertical 9:16 dignified ancient Chinese heroine in embroidered crimson and gold hanfu standing on an ancient wooden balcony, flowing hair, volumetric golden mist, ultra-detailed film frame",
  },
  {
    label: "民国悬疑雨夜",
    prompt:
      "Vertical 9:16 moody 1930s Shanghai mansion street at rainy midnight, vintage streetlamp reflections on wet cobblestones, teal and warm tungsten noir lighting, 35mm cinema still",
  },
  {
    label: "云端玻璃温室",
    prompt:
      "A futuristic glass greenhouse floating in the clouds at golden hour, ultra-detailed architectural photography, soft volumetric light",
  },
  {
    label: "钛金属合成器",
    prompt:
      "Minimalist matte titanium desktop audio synthesizer with warm amber OLED readout, studio product photography, softbox lighting",
  },
  {
    label: "京都水彩茶屋",
    prompt:
      "A peaceful Kyoto wooden tea house beside a misty bamboo stream at dawn, delicate watercolor and ink illustration",
  },
];

const PLAZA_CATEGORIES = [
  "全部",
  "⭐ 我的收藏",
  "摄影写实",
  "3D 与微缩",
  "海报与文字排版",
  "插画与二次元",
  "产品与 UI",
  "参考图编辑",
] as const;

const SOURCE_OPTIONS = [
  { value: "all", label: "全部来源" },
  { value: "civitai", label: "Civitai 热榜" },
  { value: "lexica", label: "Lexica 灵感" },
  { value: "huggingface", label: "HF 数据集" },
  { value: "reddit", label: "Reddit 热帖" },
  { value: "ai_search", label: "AI 趋势" },
  { value: "seed", label: "精选模板" },
];

const SOURCE_LABELS: Record<string, string> = {
  seed: "精选模板",
  civitai: "Civitai",
  lexica: "Lexica",
  reddit: "Reddit",
  huggingface: "HF 数据集",
  ai_search: "AI 趋势",
};

interface CategoryVisualTheme {
  gradient: string;
  accent: string;
  badge: string;
}

const CATEGORY_THEMES: Record<string, CategoryVisualTheme> = {
  摄影写实: {
    gradient:
      "linear-gradient(135deg, rgba(15,23,42,0.92) 0%, rgba(51,65,85,0.88) 55%, rgba(180,83,9,0.72) 100%)",
    accent: "rgba(251,191,36,0.28)",
    badge: "35mm · OPTICS",
  },
  "3D 与微缩": {
    gradient:
      "linear-gradient(135deg, rgba(30,27,75,0.94) 0%, rgba(49,46,129,0.86) 55%, rgba(8,145,178,0.76) 100%)",
    accent: "rgba(34,211,238,0.28)",
    badge: "OCTANE · 3D",
  },
  海报与文字排版: {
    gradient:
      "linear-gradient(135deg, rgba(127,29,29,0.92) 0%, rgba(153,27,27,0.86) 52%, rgba(217,119,6,0.74) 100%)",
    accent: "rgba(253,224,71,0.26)",
    badge: "SWISS · TYPE",
  },
  插画与二次元: {
    gradient:
      "linear-gradient(135deg, rgba(6,78,59,0.92) 0%, rgba(15,118,110,0.86) 55%, rgba(59,130,246,0.72) 100%)",
    accent: "rgba(110,231,183,0.26)",
    badge: "WATERCOLOR · CEL",
  },
  "产品与 UI": {
    gradient:
      "linear-gradient(135deg, rgba(24,24,27,0.94) 0%, rgba(39,39,42,0.88) 58%, rgba(37,99,235,0.72) 100%)",
    accent: "rgba(96,165,250,0.28)",
    badge: "INDUSTRIAL · UI",
  },
  参考图编辑: {
    gradient:
      "linear-gradient(135deg, rgba(76,29,149,0.92) 0%, rgba(109,40,217,0.86) 55%, rgba(219,39,119,0.72) 100%)",
    accent: "rgba(244,114,182,0.28)",
    badge: "IMG2IMG · EDIT",
  },
};

interface ActiveTemplateState {
  title: string;
  template: string;
  variables: PromptVariable[];
  values: Record<string, string>;
}

interface ImageFilmstripBatch extends FilmstripBatchLike {
  rawBatch: StudioImageBatch<HydratedImageItem>;
}

function renderTemplatePrompt(
  template: string,
  variables: PromptVariable[],
  values: Record<string, string>
): string {
  let out = template;
  for (const v of variables) {
    const val = (values[v.key] ?? v.default_value ?? "").trim();
    const token = `[${v.key}]`;
    if (val) {
      out = out.split(token).join(val);
    }
  }
  return out;
}

function formatSizeBadge(size: string): string {
  const found = ASPECT_OPTIONS.find((a) => a.value === size);
  return found ? found.label : "1:1";
}

function formatSyncTimestamp(iso?: string): string {
  if (!iso) return "尚未同步";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return iso;
  return new Date(ts).toLocaleTimeString("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

interface PlazaPromptCardProps {
  item: PromptPlazaItem;
  isFavorite: boolean;
  onToggleFavorite: (id: string) => void;
  onApply: (item: PromptPlazaItem, lang: "en" | "zh") => void;
  onQuickGenerate: (item: PromptPlazaItem, lang: "en" | "zh") => void;
}

const PlazaPromptCard: React.FC<PlazaPromptCardProps> = ({
  item,
  isFavorite,
  onToggleFavorite,
  onApply,
  onQuickGenerate,
}) => {
  const [lang, setLang] = useState<"en" | "zh">("en");
  const [imgFailed, setImgFailed] = useState(false);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    setImgFailed(false);
  }, [item.preview_url]);

  const theme =
    CATEGORY_THEMES[item.category] || CATEGORY_THEMES["摄影写实"];
  const activePrompt =
    lang === "zh" ? item.prompt_zh || item.prompt_en : item.prompt_en;
  const previewText = useMemo(
    () =>
      item.variables && item.variables.length > 0
        ? renderTemplatePrompt(activePrompt, item.variables, {})
        : activePrompt,
    [activePrompt, item.variables]
  );

  const showRealImage = Boolean(item.preview_url) && !imgFailed;
  const sourceLabel = SOURCE_LABELS[item.source] || item.source;
  const isEdits = item.recommended_mode === "edits";

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(previewText);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1400);
    } catch {
      // ignore clipboard errors
    }
  };

  return (
    <div className="p-card p-card-interactive rounded-xl overflow-hidden flex flex-col group">
      {/* Visual Preview Header */}
      <div className="relative h-32 overflow-hidden z-muted">
        {showRealImage ? (
          <img
            src={item.preview_url}
            alt={item.title_zh}
            loading="lazy"
            onError={() => setImgFailed(true)}
            className="w-full h-full object-cover transition-transform duration-300 group-hover:scale-[1.03]"
          />
        ) : (
          <div
            className="w-full h-full relative flex flex-col justify-between p-3 text-white select-none"
            style={{ background: theme.gradient }}
          >
            <svg
              className="absolute inset-0 w-full h-full opacity-25 pointer-events-none"
              viewBox="0 0 320 160"
              preserveAspectRatio="none"
              aria-hidden="true"
            >
              <circle cx="268" cy="34" r="56" fill={theme.accent} />
              <circle
                cx="48"
                cy="142"
                r="44"
                stroke="rgba(255,255,255,0.28)"
                strokeWidth="1.2"
                fill="none"
              />
              <path
                d="M0 120 Q90 85 170 118 T320 96"
                stroke="rgba(255,255,255,0.2)"
                strokeWidth="1.2"
                fill="none"
              />
            </svg>
            <div />
            <div className="relative z-10 flex items-end justify-between gap-2 pb-9">
              <div className="min-w-0">
                <div className="text-[10px] font-mono-num tracking-widest uppercase text-white/75">
                  {theme.badge}
                </div>
                <div className="text-sm font-semibold truncate text-white drop-shadow-xs mt-0.5">
                  {item.title_zh}
                </div>
              </div>
            </div>
          </div>
        )}

        {/* Top Badges */}
        <div className="absolute inset-x-0 top-0 p-2.5 flex items-center justify-between gap-2 bg-gradient-to-b from-black/55 to-transparent">
          <div className="flex items-center gap-1.5 min-w-0">
            <span className="px-2 py-0.5 rounded-md bg-black/60 backdrop-blur-xs text-white font-medium truncate">
              {sourceLabel}
            </span>
            <span className="px-1.5 py-0.5 rounded-md bg-black/50 backdrop-blur-xs text-white/90 font-mono-num">
              {formatSizeBadge(item.recommended_size)}
            </span>
          </div>
          <button
            type="button"
            onClick={() => onToggleFavorite(item.id)}
            className="p-1.5 rounded-lg bg-black/55 hover:bg-black/75 text-white cursor-pointer transition-colors"
            title={isFavorite ? "取消收藏" : "加入收藏"}
          >
            <Star
              size={13}
              className={isFavorite ? "text-amber-400 fill-amber-400" : "text-white"}
            />
          </button>
        </div>

        {/* Bottom Metadata Strip */}
        <div className="absolute inset-x-0 bottom-0 px-2.5 py-2 flex items-center justify-between gap-2 bg-gradient-to-t from-black/70 via-black/35 to-transparent text-white">
          <span
            className={`px-2 py-0.5 rounded-md text-[11px] font-medium whitespace-nowrap shrink-0 ${
              isEdits ? "bg-violet-500/80" : "bg-emerald-500/75"
            }`}
          >
            {isEdits ? "垫图编辑" : "文生图"}
          </span>
          <div className="flex items-center gap-1.5 shrink-0 font-mono-num text-[11px] text-white/95">
            {item.stats?.hearts > 0 && (
              <span className="inline-flex items-center gap-1">
                <Heart size={11} className="fill-rose-400 text-rose-400" />
                {item.stats.hearts}
              </span>
            )}
            {item.stats?.likes > 0 && (
              <span className="inline-flex items-center gap-1">
                <ThumbsUp size={11} />
                {item.stats.likes}
              </span>
            )}
            <span className="px-1.5 py-0.5 rounded bg-white/15 font-semibold">
              {item.stats?.score?.toFixed(1) ?? "90.0"}
            </span>
          </div>
        </div>
      </div>

      {/* Card Body */}
      <div className="p-2.5 flex-1 flex flex-col justify-between gap-2">
        <div className="space-y-1.5">
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <h3 className="text-xs font-semibold leading-snug truncate">
                {item.title_zh}
              </h3>
              <div className="flex items-center gap-1.5 mt-0.5 flex-wrap">
                <span className="px-1.5 py-0.25 rounded border z-border z-canvas z-text-muted text-[10px]">
                  {item.category}
                </span>
                <span className="font-mono-num text-[10px] z-text-muted truncate max-w-[130px]">
                  {item.recommended_model}
                </span>
              </div>
            </div>

            <div className="flex items-center gap-1 shrink-0">
              <button
                type="button"
                onClick={() => setLang((prev) => (prev === "en" ? "zh" : "en"))}
                className="px-1.5 py-0.5 rounded-md border z-border z-canvas z-ghost-btn font-mono-num text-[10px] cursor-pointer"
                title="切换中/英文 Prompt 预览与填入"
              >
                {lang === "en" ? "EN" : "中"}
              </button>
              <button
                type="button"
                onClick={handleCopy}
                className="p-1 rounded-md border z-border z-canvas z-ghost-btn cursor-pointer"
                title="复制完整提示词"
              >
                {copied ? <Check size={11} /> : <Copy size={11} />}
              </button>
            </div>
          </div>

          <p className="z-text-sec leading-relaxed line-clamp-2 text-[11px]">
            {previewText}
          </p>

          {item.variables && item.variables.length > 0 && (
            <div className="flex items-center gap-1 flex-wrap">
              <span className="text-[10px] z-text-muted">可调槽位:</span>
              {item.variables.slice(0, 3).map((v) => (
                <span
                  key={v.key}
                  className="px-1.5 py-0.25 rounded-md z-muted z-text-sec font-mono-num text-[10px]"
                >
                  [{v.key}]
                </span>
              ))}
            </div>
          )}
        </div>

        {/* Actions */}
        <div className="flex items-center gap-1.5 pt-1.5 border-t z-border">
          <button
            type="button"
            onClick={() => onApply(item, lang)}
            className="flex-1 inline-flex items-center justify-center gap-1 py-1.5 rounded-lg border z-border z-canvas z-ghost-btn text-[11px] font-medium cursor-pointer"
            title="同步推荐模式、模型、画幅与变量槽位到左侧参数台"
          >
            <SlidersHorizontal size={11} />
            <span>做同款</span>
          </button>
          <button
            type="button"
            onClick={() => onQuickGenerate(item, lang)}
            className="flex-1 inline-flex items-center justify-center gap-1 py-1.5 rounded-lg z-primary-btn text-[11px] font-medium cursor-pointer"
            title={
              isEdits
                ? "同步编辑参数并前往上传参考图"
                : "同步全套参数并直接生成图像"
            }
          >
            <Wand2 size={11} />
            <span>{isEdits ? "去垫图" : "立即生成"}</span>
          </button>
        </div>
      </div>
    </div>
  );
};

export const ImageStudio: React.FC = () => {
  const {
    imageModels,
    getImageModels,
    source: modelsSource,
    loading: modelsLoading,
    refresh: refreshModels,
  } = useModelsCatalog();

  const [imageProviders, setImageProviders] = useState<ProviderDescriptor[]>([]);
  const [providersLoading, setProvidersLoading] = useState(true);
  const [showUnavailableChannels, setShowUnavailableChannels] = useState(false);

  const loadImageProviders = useCallback(async () => {
    setProvidersLoading(true);
    try {
      const providers = await fetchProviderDescriptors();
      setImageProviders(
        providers.filter(
          (provider) =>
            provider.status === "enabled" &&
            providerSupportsImageGeneration(provider)
        )
      );
    } catch {
      // Keep the last loaded channel list available if refresh fails.
    } finally {
      setProvidersLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadImageProviders();
    const onPoolUpdated = () => {
      void loadImageProviders();
    };
    window.addEventListener("pool-updated", onPoolUpdated);
    return () => window.removeEventListener("pool-updated", onPoolUpdated);
  }, [loadImageProviders]);

  const chatgptCatalogModels = useMemo(
    () => getImageModels("chatgpt"),
    [getImageModels]
  );

  const chatgptModelCards = useMemo(
    () =>
      buildChatGPTImageModelCards({
        catalogModels: chatgptCatalogModels,
        knownCards: MODEL_CARDS,
        allowFallback: false,
      }),
    [chatgptCatalogModels]
  );

  const imageChannels = useMemo(
    () =>
      buildImageChannels({
        providers: imageProviders,
        chatgptCatalogModels,
        allImageCatalogModels: imageModels,
        knownCards: MODEL_CARDS,
      }),
    [imageProviders, chatgptCatalogModels, imageModels]
  );

  const unavailableImageChannels = useMemo(
    () =>
      buildUnavailableImageChannels(
        imageProviders,
        new Set(imageChannels.map((channel) => channel.id))
      ),
    [imageProviders, imageChannels]
  );

  const [mode, setMode] = useState<"generations" | "edits">("generations");
  const [imageProviderId, setImageProviderId] = useState("");
  const [prompt, setPrompt] = useState(FALLBACK_PRESETS[0].prompt);
  const [model, setModel] = useState(() => chatgptModelCards[0]?.id || "");
  const [size, setSize] = useState("1024x1024");
  const [quality, setQuality] = useState("hd");
  const [files, setFiles] = useState<File[]>([]);
  const [filePreviews, setFilePreviews] = useState<string[]>([]);
  const [apiKey, setApiKey] = useState("");

  // 归属工程与短剧镜头/角色上下文（ADR-0027 决策 8）
  const [dramaProjects, setDramaProjects] = useState<DramaProjectRecord[]>([]);
  const [selectedProjectId, setSelectedProjectId] = useState<string>("");
  const [selectedRoleName, setSelectedRoleName] = useState<string>("");
  const [selectedShotIndex, setSelectedShotIndex] = useState<number>(0);

  useEffect(() => {
    if (imageChannels.length === 0) {
      if (!providersLoading) {
        setImageProviderId("");
        setModel("");
      }
      return;
    }
    const activeChannel = imageChannels.find((channel) => channel.id === imageProviderId);
    const channel = activeChannel || imageChannels[0];
    if (channel.id !== imageProviderId) setImageProviderId(channel.id);
    if (!supportsImageReferenceEdits(channel.id)) {
      setMode((prevMode) => (prevMode === "edits" ? "generations" : prevMode));
    }
    setModel((prev) =>
      channel.models.some((item) => item.id === prev)
        ? prev
        : channel.models.find((item) => item.id === "gpt-image-2.5-sunburst")?.id ||
          channel.models[0].id
    );
  }, [imageChannels, imageProviderId, providersLoading]);

  const activeImageChannel = imageChannels.find(
    (channel) => channel.id === imageProviderId
  );
  const activeModelCards = activeImageChannel?.models || [];
  const activeChannelCapableCount = useMemo(() => {
    if (activeImageChannel) {
      if (typeof activeImageChannel.image_capable === "number") {
        return activeImageChannel.image_capable;
      }
      if (activeImageChannel.stats && typeof activeImageChannel.stats.active === "number") {
        return Math.max(
          0,
          activeImageChannel.stats.active - (activeImageChannel.stats.image_limited ?? 0)
        );
      }
    }
    if (providersLoading) return null;
    return 0;
  }, [activeImageChannel, providersLoading]);

  // Generation & elapsed timer state
  const [loading, setLoading] = useState(false);
  const [generatingMeta, setGeneratingMeta] = useState<{
    prompt: string;
    size: string;
    model: string;
  } | null>(null);
  const [generatingElapsedSec, setGeneratingElapsedSec] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<{
    type: "info" | "success";
    text: string;
  } | null>(null);

  // Gallery data & AllWorksDrawer filter state
  const [results, setResults] = useState<HydratedImageItem[]>([]);
  const [galleryQuery, setGalleryQuery] = useState("");
  const [galleryCategory, setGalleryCategory] = useState<string>("all");
  const [gallerySource, setGallerySource] = useState<string>("all");
  const [galleryProject, setGalleryProject] = useState<string>("all");
  const [galleryFavoriteOnly, setGalleryFavoriteOnly] = useState(false);
  const [galleryVisibleLimit, setGalleryVisibleLimit] = useState(24);
  const [hydratedIdb, setHydratedIdb] = useState(false);

  // Stage & Filmstrip selection state (ADR-0027 决策 1、3、4、9)
  const [selectedEntryId, setSelectedEntryId] = useState<string | null>(null);
  const [pinnedStageBatchId, setPinnedStageBatchId] = useState<string | null>(null);
  const [uncollapsedBatchId, setUncollapsedBatchId] = useState<string | null>(null);
  const [selectedImageIdx, setSelectedImageIdx] = useState(0);
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [leftPanelCollapsed, setLeftPanelCollapsed] = useState<boolean>(false);
  const [loadedImageMeta, setLoadedImageMeta] = useState<{
    id: string;
    url: string;
    width: number;
    height: number;
  } | null>(null);
  const [comparePair, setComparePair] = useState<{
    prev: HydratedImageItem;
    curr: HydratedImageItem;
  } | null>(null);

  // Drawers & Modals state
  const [plazaDrawerOpen, setPlazaDrawerOpen] = useState(false);
  const [allWorksDrawerOpen, setAllWorksDrawerOpen] = useState(false);
  const [allWorksView, setAllWorksView] = useState<AllWorksDrawerView>("time");
  const [allWorksProjectId, setAllWorksProjectId] = useState<string | null>(null);

  const [lightboxItem, setLightboxItem] = useState<HydratedImageItem | null>(null);
  const [metadataCategoryDraft, setMetadataCategoryDraft] = useState("general");
  const [metadataTagsDraft, setMetadataTagsDraft] = useState("");
  const [lightboxZoom, setLightboxZoom] = useState<"fit" | "actual">("fit");
  const [lightboxNaturalSize, setLightboxNaturalSize] = useState<{
    width: number;
    height: number;
  } | null>(null);

  useEffect(() => {
    setLightboxZoom("fit");
    setLightboxNaturalSize(null);
    setMetadataCategoryDraft(lightboxItem?.category || "general");
    setMetadataTagsDraft((lightboxItem?.tags || []).join(", "));
  }, [lightboxItem?.id]);

  const [dragOver, setDragOver] = useState(false);

  // Prompt Plaza & AI Expansion State
  const [plazaItems, setPlazaItems] = useState<PromptPlazaItem[]>([]);
  const [plazaCategories, setPlazaCategories] = useState<Record<string, number>>({});
  const [plazaSources, setPlazaSources] = useState<Record<string, number>>({});
  const [syncStatus, setSyncStatus] = useState<PromptSyncStatus | null>(null);
  const [plazaLoading, setPlazaLoading] = useState(false);
  const [plazaSyncing, setPlazaSyncing] = useState(false);
  const [plazaCategory, setPlazaCategory] = useState<string>("全部");
  const [plazaSource, setPlazaSource] = useState<string>("all");
  const [plazaSort, setPlazaSort] = useState<"popular" | "latest">("popular");
  const [plazaQuery, setPlazaQuery] = useState<string>("");
  const [favoriteIds, setFavoriteIds] = useState<string[]>([]);
  const [expandingPrompt, setExpandingPrompt] = useState(false);
  const [cloudKeyModalOpen, setCloudKeyModalOpen] = useState(false);
  const [vaultPickerOpen, setVaultPickerOpen] = useState(false);
  const [activeTemplate, setActiveTemplate] = useState<ActiveTemplateState | null>(null);

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const promptTextareaRef = useRef<HTMLTextAreaElement | null>(null);
  const filesRef = useRef<File[]>(files);
  filesRef.current = files;
  /** 追踪每个图生图参考 File 对应的源作品引用（如 img:<id>），用于自动写入 derived_from 血缘 */
  const refSourceMapRef = useRef<WeakMap<File, string>>(new WeakMap());
  const objectUrlsRef = useRef<Set<string>>(new Set());
  const syncPollTimerRef = useRef<number | null>(null);
  const warmupTimerRef = useRef<number | null>(null);
  const didInitFilterRef = useRef(false);
  const pendingHashFocusRef = useRef<{ workId?: string; batchId?: string } | null>(null);
  const plazaFilterRef = useRef({
    source: plazaSource,
    sort: plazaSort,
    q: plazaQuery,
  });
  plazaFilterRef.current = {
    source: plazaSource,
    sort: plazaSort,
    q: plazaQuery,
  };

  // 生成计时器（每 100ms 刷新已用秒数）
  useEffect(() => {
    if (!loading) {
      setGeneratingElapsedSec(0);
      return;
    }
    const startedAt = performance.now();
    setGeneratingElapsedSec(0);
    const timer = window.setInterval(() => {
      setGeneratingElapsedSec((performance.now() - startedAt) / 1000);
    }, 100);
    return () => window.clearInterval(timer);
  }, [loading]);

  // Escape 关闭左侧提示词广场抽屉
  useEffect(() => {
    if (!plazaDrawerOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setPlazaDrawerOpen(false);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [plazaDrawerOpen]);

  const applyPlazaResponse = (res: {
    items?: PromptPlazaItem[];
    categories?: Record<string, number>;
    sources?: Record<string, number>;
    sync_status?: PromptSyncStatus | null;
  }) => {
    setPlazaItems(res.items || []);
    setPlazaCategories(res.categories || {});
    setPlazaSources(res.sources || res.sync_status?.source_counts || {});
    setSyncStatus(res.sync_status || null);
  };

  const startSyncPolling = (showNotice: boolean) => {
    setPlazaSyncing(true);
    if (syncPollTimerRef.current !== null) {
      return;
    }
    let polls = 0;
    syncPollTimerRef.current = window.setInterval(async () => {
      polls += 1;
      try {
        const latest = await fetchPromptPlaza(plazaFilterRef.current);
        applyPlazaResponse(latest);
        if (!latest.sync_status?.running || polls >= 16) {
          if (syncPollTimerRef.current !== null) {
            window.clearInterval(syncPollTimerRef.current);
            syncPollTimerRef.current = null;
          }
          setPlazaSyncing(false);
          if (showNotice && !latest.sync_status?.running) {
            setNotice({
              type: latest.sync_status?.last_error ? "info" : "success",
              text: latest.sync_status?.last_error
                ? `同步完成（部分外部源受限，已保留精选与可用条目）：${latest.sync_status.last_error}`
                : `已同步最新社区热榜与 AI 趋势，当前共收录 ${latest.sync_status?.total_count ?? latest.items.length} 条精选提示词`,
            });
          }
        }
      } catch {
        if (polls >= 16 && syncPollTimerRef.current !== null) {
          window.clearInterval(syncPollTimerRef.current);
          syncPollTimerRef.current = null;
          setPlazaSyncing(false);
        }
      }
    }, 1500);
  };

  const loadPlazaData = async (opts?: {
    source?: string;
    sort?: string;
    q?: string;
  }) => {
    setPlazaLoading(true);
    try {
      const res = await fetchPromptPlaza({
        source: opts?.source ?? plazaSource,
        sort: opts?.sort ?? plazaSort,
        q: opts?.q ?? plazaQuery,
      });
      applyPlazaResponse(res);
      if (res.sync_status?.running) {
        startSyncPolling(false);
      } else if (
        !res.sync_status?.last_synced_at &&
        warmupTimerRef.current === null
      ) {
        warmupTimerRef.current = window.setTimeout(() => {
          warmupTimerRef.current = null;
          void loadPlazaData(plazaFilterRef.current);
        }, 2500);
      }
    } catch (err: any) {
      setError(err?.message || "加载提示词广场失败");
    } finally {
      setPlazaLoading(false);
    }
  };

  // 解析短剧画布/跨工坊跳转带来的 Hash 参数（#/image?project=...&shot=...&role=...&work=...）
  const applyHashContext = useCallback(() => {
    const hash = window.location.hash || "";
    const normalized = hash.replace(/^#\/?/, "").toLowerCase();
    if (!normalized.startsWith("image")) return;
    const params = parseStudioHashParams(hash);
    if (params.projectId) {
      setSelectedProjectId(params.projectId);
    }
    if (params.roleName !== undefined) {
      setSelectedRoleName(params.roleName);
    }
    if (params.shotIndex !== undefined) {
      setSelectedShotIndex(params.shotIndex);
    }
    if (params.prompt) {
      setPrompt(params.prompt);
    }
    if (params.workId || params.batchId) {
      pendingHashFocusRef.current = {
        workId: params.workId,
        batchId: params.batchId,
      };
    }
  }, []);

  useEffect(() => {
    applyHashContext();
    window.addEventListener("hashchange", applyHashContext);
    return () => window.removeEventListener("hashchange", applyHashContext);
  }, [applyHashContext]);

  useEffect(() => {
    let alive = true;
    loadUnifiedImages()
      .then((items) => {
        if (!alive) {
          items.forEach((it) => {
            if (it.isObjectUrl) URL.revokeObjectURL(it.url);
          });
          return;
        }
        items.forEach((it) => {
          if (it.isObjectUrl) objectUrlsRef.current.add(it.url);
        });
        setResults(items);
        setHydratedIdb(true);
      })
      .catch(() => setHydratedIdb(true));

    loadUnifiedFavoritePromptIds().then((ids) => {
      if (!alive) return;
      setFavoriteIds(ids);
    });

    fetchDramaProjects()
      .then((projects) => {
        if (!alive) return;
        setDramaProjects(projects);
      })
      .catch(() => {});

    loadPlazaData();

    return () => {
      alive = false;
      objectUrlsRef.current.forEach((u) => URL.revokeObjectURL(u));
      objectUrlsRef.current.clear();
      if (syncPollTimerRef.current !== null) {
        window.clearInterval(syncPollTimerRef.current);
        syncPollTimerRef.current = null;
      }
      if (warmupTimerRef.current !== null) {
        window.clearTimeout(warmupTimerRef.current);
        warmupTimerRef.current = null;
      }
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    setGalleryVisibleLimit(24);
  }, [galleryCategory, gallerySource, galleryProject, galleryQuery, galleryFavoriteOnly]);

  useEffect(() => {
    if (!didInitFilterRef.current) {
      didInitFilterRef.current = true;
      return;
    }
    const timer = window.setTimeout(() => {
      loadPlazaData({ source: plazaSource, sort: plazaSort, q: plazaQuery });
    }, 200);
    return () => window.clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [plazaSource, plazaSort, plazaQuery]);

  useEffect(() => {
    const urls = files.map((f) => URL.createObjectURL(f));
    setFilePreviews(urls);
    return () => {
      urls.forEach((u) => URL.revokeObjectURL(u));
    };
  }, [files]);

  // 合并短剧工程下拉选项（短剧工程列表 + 已有画廊工程 + URL 传入工程）
  const projectOptions = useMemo(() => {
    const map = new Map<string, string>();
    for (const p of dramaProjects) {
      if (p.id) map.set(p.id, p.title || p.id);
    }
    for (const item of results) {
      if (item.projectId && !map.has(item.projectId)) {
        map.set(item.projectId, item.projectTitle || item.projectId);
      }
    }
    if (selectedProjectId && !map.has(selectedProjectId)) {
      map.set(selectedProjectId, selectedProjectId);
    }
    return Array.from(map.entries()).map(([id, title]) => ({ id, title }));
  }, [dramaProjects, results, selectedProjectId]);

  const selectedProjectTitle = useMemo(() => {
    if (!selectedProjectId) return "";
    return (
      projectOptions.find((p) => p.id === selectedProjectId)?.title ||
      selectedProjectId
    );
  }, [projectOptions, selectedProjectId]);

  // 全量图片批次（含短剧/MCP等所有来源，用于全部作品抽屉或血缘链定位上舞台）
  const allImageBatches = useMemo(() => groupImageBatches(results), [results]);

  // 本工坊图片批次（胶片条严格仅展示本工坊生成，兼容无 source 字段的早期本地记录）
  const studioOnlyItems = useMemo(
    () => results.filter((item) => !item.source || item.source === "image_studio"),
    [results]
  );

  const studioImageBatches = useMemo(
    () => groupImageBatches(studioOnlyItems),
    [studioOnlyItems]
  );

  const filmstripEntries = useMemo(() => {
    const batchLikes: ImageFilmstripBatch[] = studioImageBatches.map((b) => ({
      batchId: b.batchId,
      prompt: b.prompt,
      projectId: b.projectId,
      projectTitle: b.projectTitle,
      latestTimestamp: b.latestTimestamp,
      coverUrl: toThumbImageUrl(b.coverItem.url, 320),
      itemCoverUrls: b.items.map((it) => toThumbImageUrl(it.url, 320)),
      itemCount: b.items.length,
      badgeText: b.items.length > 1 ? `×${b.items.length}` : undefined,
      rawBatch: b,
    }));
    return buildFilmstripEntries(batchLikes, {
      maxEntries: 30,
      uncollapsedBatchId,
    });
  }, [studioImageBatches, uncollapsedBatchId]);

  const filmstripTiles: StudioFilmstripTile[] = useMemo(
    () =>
      filmstripEntries.map((entry) => {
        if (entry.kind === "collection") {
          return {
            id: entry.id,
            kind: "collection",
            title: entry.projectTitle,
            mosaicUrls: entry.mosaicUrls,
            topLeftBadge: "合集",
            badgeText: `${entry.batchCount} 批`,
          };
        }
        return {
          id: entry.id,
          kind: "batch",
          title: entry.batch.prompt || "未命名图片",
          coverUrl: entry.batch.coverUrl,
          badgeText: entry.batch.badgeText,
          aspect: "square",
          isUncollapsedFresh: entry.isUncollapsedFresh,
        };
      }),
    [filmstripEntries]
  );

  // 将指定作品调上舞台（用于全部作品抽屉、工程合集卡内部点选、血缘链节点点击与 URL hash 定位）
  const focusWorkOnStage = useCallback(
    (target: { workId?: string; batchId?: string }) => {
      let targetBatch: StudioImageBatch<HydratedImageItem> | undefined;
      let targetIdx = 0;

      if (target.workId) {
        targetBatch = allImageBatches.find((b) =>
          b.items.some((it) => it.id === target.workId)
        );
        if (targetBatch) {
          const foundIdx = targetBatch.items.findIndex((it) => it.id === target.workId);
          targetIdx = foundIdx >= 0 ? foundIdx : 0;
        }
      } else if (target.batchId) {
        targetBatch = allImageBatches.find((b) => b.batchId === target.batchId);
      }

      if (!targetBatch) return false;

      const directEntry = filmstripEntries.find(
        (e) => e.kind === "batch" && e.id === targetBatch!.batchId
      );
      if (directEntry) {
        setPinnedStageBatchId(null);
        setSelectedEntryId(directEntry.id);
      } else {
        setPinnedStageBatchId(targetBatch.batchId);
      }
      setSelectedImageIdx(targetIdx);
      return true;
    },
    [allImageBatches, filmstripEntries]
  );

  // 响应 URL hash 中的 work/batch 聚焦请求（等待 results 加载完成）
  useEffect(() => {
    const pending = pendingHashFocusRef.current;
    if (!pending || allImageBatches.length === 0) return;
    if (focusWorkOnStage(pending)) {
      pendingHashFocusRef.current = null;
    }
  }, [allImageBatches, focusWorkOnStage]);

  // 胶片条选中项兜底
  const resolvedSelectedEntry = useMemo(() => {
    if (selectedEntryId === GENERATING_STAGE_ID && loading) return null;
    if (selectedEntryId) {
      const exact = filmstripEntries.find((e) => e.id === selectedEntryId);
      if (exact) return exact;
    }
    return filmstripEntries[0] || null;
  }, [filmstripEntries, selectedEntryId, loading]);

  const pinnedBatch = useMemo(() => {
    if (!pinnedStageBatchId) return null;
    return allImageBatches.find((b) => b.batchId === pinnedStageBatchId) || null;
  }, [allImageBatches, pinnedStageBatchId]);

  const isViewingGenerating = loading && selectedEntryId === GENERATING_STAGE_ID;

  const activeCollectionEntry =
    !isViewingGenerating && !pinnedBatch && resolvedSelectedEntry?.kind === "collection"
      ? resolvedSelectedEntry
      : null;

  const activeStageBatch: StudioImageBatch<HydratedImageItem> | null = isViewingGenerating
    ? null
    : pinnedBatch
      ? pinnedBatch
      : resolvedSelectedEntry?.kind === "batch"
        ? resolvedSelectedEntry.batch.rawBatch
        : null;

  const safeSelectedImageIdx = activeStageBatch
    ? Math.min(Math.max(0, selectedImageIdx), activeStageBatch.items.length - 1)
    : 0;
  const activeStageItem: HydratedImageItem | null = activeStageBatch
    ? activeStageBatch.items[safeSelectedImageIdx] || activeStageBatch.coverItem
    : null;

  const collectionRows = useMemo(() => {
    if (!activeCollectionEntry) return [];
    return groupProjectCollectionRows(
      activeCollectionEntry.batches.map((b) => b.rawBatch)
    );
  }, [activeCollectionEntry]);

  // 灯箱与对比弹窗键盘快捷键（Escape 关闭，灯箱内 ← / → 切换同批图片）
  useEffect(() => {
    if (!lightboxItem && !comparePair) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        if (comparePair) {
          setComparePair(null);
        } else {
          setLightboxItem(null);
        }
        return;
      }
      if (!lightboxItem || !activeStageBatch || activeStageBatch.items.length <= 1) {
        return;
      }
      const target = e.target;
      if (
        target instanceof HTMLElement &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      const currentIdx = activeStageBatch.items.findIndex(
        (it) => it.id === lightboxItem.id
      );
      if (currentIdx === -1) return;
      if (e.key === "ArrowRight") {
        const nextIdx = (currentIdx + 1) % activeStageBatch.items.length;
        e.preventDefault();
        setSelectedImageIdx(nextIdx);
        setLightboxItem(activeStageBatch.items[nextIdx]);
      } else if (e.key === "ArrowLeft") {
        const prevIdx =
          (currentIdx - 1 + activeStageBatch.items.length) %
          activeStageBatch.items.length;
        e.preventDefault();
        setSelectedImageIdx(prevIdx);
        setLightboxItem(activeStageBatch.items[prevIdx]);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [lightboxItem, comparePair, activeStageBatch]);

  const handleSelectFilmstripId = useCallback(
    (id: string) => {
      setPinnedStageBatchId(null);
      if (id !== uncollapsedBatchId && id !== GENERATING_STAGE_ID) {
        // ADR-0027 决策 9：切换其他批次后，刚生成的新批次收拢进所属工程合集卡
        setUncollapsedBatchId(null);
      }
      setSelectedEntryId(id);
      setSelectedImageIdx(0);
    },
    [uncollapsedBatchId]
  );

  const appendFiles = useCallback(
    (
      incoming: FileList | File[],
      options?: { silentSuccess?: boolean; sourceWorkRefs?: Array<string | undefined> }
    ): number => {
      const incomingList = Array.from(incoming);
      if (options?.sourceWorkRefs) {
        incomingList.forEach((f, idx) => {
          const ref = options.sourceWorkRefs?.[idx];
          if (ref) refSourceMapRef.current.set(f, ref);
        });
      }
      const mergeResult = mergeReferenceFiles(
        filesRef.current,
        incomingList,
        MAX_IMAGE_REFERENCE_FILES
      );
      if (mergeResult.validCount === 0) return 0;

      if (mergeResult.addedCount > 0) {
        filesRef.current = mergeResult.nextFiles;
        setFiles(mergeResult.nextFiles);
      }

      const uploadNotice = resolveReferenceUploadNotice(mergeResult, "upload");
      if (
        uploadNotice &&
        (!options?.silentSuccess || uploadNotice.type !== "success")
      ) {
        setNotice(uploadNotice);
      }
      return mergeResult.addedCount;
    },
    []
  );

  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      if (
        isModalContextActive({
          cloudKeyModalOpen,
          vaultPickerOpen,
          hasLightboxItem: Boolean(lightboxItem || comparePair),
          target: e.target,
          hasDialogInDom: Boolean(
            document.querySelector('[role="dialog"], [aria-modal="true"]')
          ),
        })
      ) {
        return;
      }

      const pastedImages = extractClipboardImageFiles(e.clipboardData);
      if (pastedImages.length === 0) return;

      const outcome = resolvePasteReferenceOutcome({
        currentFiles: filesRef.current,
        pastedImages,
        imageProviderId,
        mode,
        maxCount: MAX_IMAGE_REFERENCE_FILES,
      });
      if (!outcome.handled) return;

      e.preventDefault();
      if (outcome.nextFiles !== filesRef.current) {
        filesRef.current = outcome.nextFiles;
        setFiles(outcome.nextFiles);
      }
      if (outcome.nextMode !== mode) {
        setMode(outcome.nextMode);
      }
      setError(null);
      setNotice(outcome.notice);
    };

    window.addEventListener("paste", onPaste);
    return () => window.removeEventListener("paste", onPaste);
  }, [cloudKeyModalOpen, vaultPickerOpen, lightboxItem, imageProviderId, mode]);

  const removeFileAt = (idx: number) => {
    setFiles((prev) => prev.filter((_, i) => i !== idx));
  };

  const persistSingleResult = async (
    item: { url?: string; b64_json?: string; revised_prompt?: string },
    idx: number,
    latencyMs: number,
    usedPrompt: string,
    usedModel: string,
    usedSize: string,
    usedMode: "generations" | "edits",
    lineageMeta: {
      batchId: string;
      projectId?: string;
      projectTitle?: string;
      roleName?: string;
      shotIndex?: number;
      derivedFrom?: string[];
    }
  ): Promise<HydratedImageItem | null> => {
    let blob: Blob | undefined;
    let remoteUrl: string | undefined;

    if (item.b64_json) {
      blob = base64ToBlob(item.b64_json) || undefined;
    } else if (item.url?.startsWith("data:")) {
      blob = dataUrlToBlob(item.url) || undefined;
    } else if (item.url) {
      remoteUrl = item.url;
      try {
        const resp = await fetch(item.url);
        if (resp.ok) {
          const fetched = await resp.blob();
          if (fetched.size > 0 && fetched.type.startsWith("image/")) {
            blob = fetched;
          }
        }
      } catch {
        // External signed URL without CORS still stored safely via remoteUrl
      }
    }

    if (!blob && !remoteUrl) return null;

    const record: StoredImageRecord = {
      id: `img-${Date.now()}-${idx}`,
      blob,
      remoteUrl,
      prompt: usedPrompt,
      revisedPrompt: item.revised_prompt,
      model: usedModel,
      size: usedSize,
      quality,
      mode: usedMode,
      category: lineageMeta.projectId ? "short-drama" : "general",
      source: "image_studio",
      projectId: lineageMeta.projectId || undefined,
      projectTitle: lineageMeta.projectTitle || undefined,
      roleName: lineageMeta.roleName || undefined,
      shotIndex: lineageMeta.shotIndex && lineageMeta.shotIndex > 0 ? lineageMeta.shotIndex : undefined,
      batchId: lineageMeta.batchId,
      derivedFrom:
        lineageMeta.derivedFrom && lineageMeta.derivedFrom.length > 0
          ? lineageMeta.derivedFrom
          : undefined,
      tags: ["图像工坊", usedMode === "edits" ? "参考图编辑" : "文生图"],
      latencyMs,
      createdAt: new Date().toLocaleTimeString("zh-CN", { hour12: false }),
      timestamp: Date.now() - idx,
    };

    const hydrated = await saveUnifiedImage(record, item.b64_json);
    if (hydrated?.isObjectUrl) {
      objectUrlsRef.current.add(hydrated.url);
    }
    return hydrated;
  };

  const executeImageRequest = async (override?: {
    prompt: string;
    model: string;
    size: string;
    mode: "generations" | "edits";
  }) => {
    const targetPrompt = (override?.prompt ?? prompt).trim();
    const targetModel = override?.model ?? model;
    const targetSize = override?.size ?? size;
    const targetMode = override?.mode ?? mode;

    if (!targetPrompt || loading) return;
    if (!targetModel) {
      setError("当前暂无可用生图渠道或模型，请先前往「号池控制台」导入具备生图额度的账号或配置 API Key。");
      return;
    }
    if (targetMode === "edits" && files.length === 0) {
      setError("请至少上传 1 张参考图像用于图生图编辑");
      return;
    }

    const batchId = generateBatchId();
    const derivedFrom =
      targetMode === "edits"
        ? Array.from(
            new Set(
              files
                .map((f) => refSourceMapRef.current.get(f))
                .filter((ref): ref is string => Boolean(ref))
            )
          )
        : [];

    setLoading(true);
    setGeneratingMeta({
      prompt: targetPrompt,
      size: targetSize,
      model: targetModel,
    });
    setPinnedStageBatchId(null);
    setSelectedEntryId(GENERATING_STAGE_ID);
    setSelectedImageIdx(0);
    setError(null);
    const started = performance.now();

    try {
      const res =
        targetMode === "edits"
          ? await editImageWithReferences({
              prompt: targetPrompt,
              model: targetModel,
              size: targetSize,
              files,
              apiKey: apiKey.trim() || undefined,
            })
          : await generateImage({
              prompt: targetPrompt,
              model: targetModel,
              size: targetSize,
              quality,
              apiKey: apiKey.trim() || undefined,
            });

      const latencyMs = Math.round(performance.now() - started);
      const lineageMeta = {
        batchId,
        projectId: selectedProjectId || undefined,
        projectTitle: selectedProjectTitle || undefined,
        roleName: selectedRoleName.trim() || undefined,
        shotIndex: selectedShotIndex > 0 ? selectedShotIndex : undefined,
        derivedFrom,
      };

      const saved = (
        await Promise.all(
          (res.data || []).map((item, idx) =>
            persistSingleResult(
              item,
              idx,
              latencyMs,
              targetPrompt,
              targetModel,
              targetSize,
              targetMode,
              lineageMeta
            )
          )
        )
      ).filter((x): x is HydratedImageItem => x !== null);

      if (saved.length === 0) {
        setError("未从响应中解析到图像数据");
        setSelectedEntryId(filmstripEntries[0]?.id ?? null);
      } else {
        const finalBatchId = saved[0].batchId || batchId;
        setResults((prev) => [...saved, ...prev]);
        // ADR-0027 决策 9：刚生成的一批先单独显示在首位并直接上舞台，切换批次或刷新后再收进合集
        setUncollapsedBatchId(finalBatchId);
        setPinnedStageBatchId(null);
        setSelectedEntryId(finalBatchId);
        setSelectedImageIdx(0);
      }
    } catch (err: any) {
      setError(err?.message || "图像生成失败");
      setSelectedEntryId(filmstripEntries[0]?.id ?? null);
    } finally {
      setLoading(false);
      setGeneratingMeta(null);
    }
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    await executeImageRequest();
  };

  const applyPlazaItem = (
    item: PromptPlazaItem,
    lang: "en" | "zh" = "en"
  ): {
    prompt: string;
    model: string;
    size: string;
    mode: "generations" | "edits";
  } => {
    const recommendedChannel = imageChannels.find((channel) =>
      channel.models.some((m) => m.id === item.recommended_model)
    );
    const targetChannelId = recommendedChannel?.id || imageProviderId;
    const nextMode: "generations" | "edits" =
      item.recommended_mode === "edits" && supportsImageReferenceEdits(targetChannelId)
        ? "edits"
        : "generations";
    const nextModel = recommendedChannel ? item.recommended_model : model;
    const nextSize = ASPECT_OPTIONS.some((a) => a.value === item.recommended_size)
      ? item.recommended_size
      : size;

    const template =
      lang === "zh" ? item.prompt_zh || item.prompt_en : item.prompt_en;
    const vars = item.variables || [];
    const initValues: Record<string, string> = {};
    for (const v of vars) {
      initValues[v.key] = v.default_value;
    }
    const rendered =
      vars.length > 0
        ? renderTemplatePrompt(template, vars, initValues)
        : template;

    setMode(nextMode);
    if (recommendedChannel) setImageProviderId(recommendedChannel.id);
    setModel(nextModel);
    setSize(nextSize);
    setPrompt(rendered);
    setError(null);

    if (vars.length > 0) {
      setActiveTemplate({
        title: item.title_zh,
        template,
        variables: vars,
        values: initValues,
      });
    } else {
      setActiveTemplate(null);
    }

    return {
      prompt: rendered,
      model: nextModel,
      size: nextSize,
      mode: nextMode,
    };
  };

  const handleApplyCard = (item: PromptPlazaItem, lang: "en" | "zh") => {
    const applied = applyPlazaItem(item, lang);
    setPlazaDrawerOpen(false);
    setNotice({
      type: "success",
      text: `已联动套用「${item.title_zh}」(${
        applied.mode === "edits" ? "参考图编辑" : "文生图"
      } · ${applied.model} · ${formatSizeBadge(applied.size)})`,
    });
  };

  const handleQuickGenerate = async (
    item: PromptPlazaItem,
    lang: "en" | "zh"
  ) => {
    const applied = applyPlazaItem(item, lang);
    setPlazaDrawerOpen(false);
    if (applied.mode === "edits" && files.length === 0) {
      setNotice({
        type: "info",
        text: `已切换至「参考图编辑」并套用「${item.title_zh}」，请先在左侧上传至少 1 张参考图后点击生成。`,
      });
      return;
    }
    await executeImageRequest(applied);
  };

  const handleExpandPrompt = async () => {
    const idea = prompt.trim();
    if (!idea || expandingPrompt) return;
    setExpandingPrompt(true);
    setError(null);
    try {
      const expanded = await expandImagePrompt({ idea, mode, size });
      const vars = expanded.variables || [];
      const initValues: Record<string, string> = {};
      for (const v of vars) {
        initValues[v.key] = v.default_value;
      }
      const rendered =
        vars.length > 0
          ? renderTemplatePrompt(expanded.prompt_en, vars, initValues)
          : expanded.prompt_en;

      setPrompt(rendered);
      const recommendedChannel = imageChannels.find((channel) =>
        channel.models.some((m) => m.id === expanded.recommended_model)
      );
      if (recommendedChannel) {
        setImageProviderId(recommendedChannel.id);
        setModel(expanded.recommended_model);
        if (!supportsImageReferenceEdits(recommendedChannel.id)) {
          setMode("generations");
        }
      }
      if (vars.length > 0) {
        setActiveTemplate({
          title: expanded.title_zh || "AI 魔法扩写",
          template: expanded.prompt_en,
          variables: vars,
          values: initValues,
        });
      } else {
        setActiveTemplate(null);
      }
      setNotice({
        type: "success",
        text:
          expanded.source === "ai_pool"
            ? `已通过本机号池 AI 扩写为「${expanded.title_zh}」，可在上方槽位微调细节`
            : `已智能结构化扩写为「${expanded.title_zh}」，可在上方槽位微调细节`,
      });
    } catch (err: any) {
      setError(err?.message || "AI 扩写失败");
    } finally {
      setExpandingPrompt(false);
    }
  };

  const handleRandomInspiration = () => {
    const pool = filteredPlazaItems.length > 0 ? filteredPlazaItems : plazaItems;
    if (pool.length === 0) return;
    const candidates = pool.filter((it) => it.prompt_en !== prompt);
    const list = candidates.length > 0 ? candidates : pool;
    const picked = list[Math.floor(Math.random() * list.length)];
    const applied = applyPlazaItem(picked, "en");
    setNotice({
      type: "info",
      text: `🎲 随机抽取灵感：「${picked.title_zh}」(${applied.model} · ${formatSizeBadge(applied.size)})`,
    });
  };

  const handleUpdateVariable = (key: string, nextVal: string) => {
    if (!activeTemplate) return;
    const nextValues = { ...activeTemplate.values, [key]: nextVal };
    setActiveTemplate({ ...activeTemplate, values: nextValues });
    setPrompt(
      renderTemplatePrompt(
        activeTemplate.template,
        activeTemplate.variables,
        nextValues
      )
    );
  };

  const handleSyncPlaza = async () => {
    if (plazaSyncing) return;
    setPlazaSyncing(true);
    setError(null);
    try {
      const res = await triggerPromptPlazaSync();
      setSyncStatus(res.sync_status);
      startSyncPolling(true);
    } catch (err: any) {
      setError(err?.message || "触发同步失败");
      setPlazaSyncing(false);
    }
  };

  const handleToggleFavorite = (id: string) => {
    toggleUnifiedFavoritePromptId(id).then(setFavoriteIds);
  };

  const handleToggleWorkFavorite = async (item: HydratedImageItem) => {
    const nextFav = await toggleUnifiedFavorite(item.id, item.isFavorite);
    setResults((prev) =>
      prev.map((x) => (x.id === item.id ? { ...x, isFavorite: nextFav } : x))
    );
    if (lightboxItem?.id === item.id) {
      setLightboxItem((prev) => (prev ? { ...prev, isFavorite: nextFav } : null));
    }
  };

  const handleUpdateGalleryMetadata = async (
    item: HydratedImageItem,
    metadata: { category?: string; tags?: string[] }
  ) => {
    try {
      const saved = await updateUnifiedImageMetadata(item.id, metadata);
      const patch = {
        category: saved.category || item.category || "general",
        tags: saved.tags || item.tags || [],
      };
      setResults((prev) => prev.map((x) => (x.id === item.id ? { ...x, ...patch } : x)));
      setLightboxItem((prev) => (prev?.id === item.id ? { ...prev, ...patch } : prev));
      setNotice({ type: "success", text: "作品归类已更新" });
    } catch (err: any) {
      setError(err?.message || "作品归类保存失败");
    }
  };

  const handleDeleteOne = async (item: HydratedImageItem) => {
    await deleteUnifiedImage(item.id);
    if (item.isObjectUrl) {
      URL.revokeObjectURL(item.url);
      objectUrlsRef.current.delete(item.url);
    }
    setResults((prev) => prev.filter((x) => x.id !== item.id));
    if (lightboxItem?.id === item.id) {
      setLightboxItem(null);
    }
    setNotice({ type: "info", text: "已删除该作品" });
  };

  const handleDeleteBatch = async (batch: StudioImageBatch<HydratedImageItem>) => {
    if (
      batch.items.length > 1 &&
      !window.confirm(`确认删除该批次下的全部 ${batch.items.length} 张图片？此操作不可撤销。`)
    ) {
      return;
    }
    const ids = new Set(batch.items.map((it) => it.id));
    await Promise.all(batch.items.map((it) => deleteUnifiedImage(it.id)));
    batch.items.forEach((it) => {
      if (it.isObjectUrl) {
        URL.revokeObjectURL(it.url);
        objectUrlsRef.current.delete(it.url);
      }
    });
    setResults((prev) => prev.filter((x) => !ids.has(x.id)));
    if (lightboxItem && ids.has(lightboxItem.id)) {
      setLightboxItem(null);
    }
    if (pinnedStageBatchId === batch.batchId) {
      setPinnedStageBatchId(null);
    }
    setNotice({ type: "info", text: `已删除整批共 ${batch.items.length} 张作品` });
  };

  const handleClearGallery = async () => {
    if (!window.confirm(`确认清空画廊中的全部 ${results.length} 项作品？此操作不可撤销。`)) {
      return;
    }
    await clearUnifiedImages();
    results.forEach((r) => {
      if (r.isObjectUrl) {
        URL.revokeObjectURL(r.url);
        objectUrlsRef.current.delete(r.url);
      }
    });
    setResults([]);
    setLightboxItem(null);
    setSelectedEntryId(null);
    setPinnedStageBatchId(null);
    setUncollapsedBatchId(null);
    setNotice({ type: "info", text: "已清空全部画廊作品" });
  };

  const handleCopyText = async (text: string, label: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setNotice({ type: "success", text: `已复制${label}` });
    } catch {
      setNotice({ type: "info", text: `复制${label}失败，请检查剪贴板权限` });
    }
  };

  const handleSaveToAssetVault = async (item: HydratedImageItem) => {
    try {
      const res = await createUserAsset({
        type: "image",
        sub_type: item.category || "reference",
        title: (item.revisedPrompt || item.prompt || item.id).slice(0, 40),
        description: item.revisedPrompt || "",
        content: item.prompt,
        url: item.remoteUrl || item.url,
        meta_json: JSON.stringify({
          model: item.model,
          size: item.size,
          mode: item.mode,
          project_id: item.projectId,
          batch_id: item.batchId,
        }),
        tags: item.tags,
        source: "image_studio",
        source_ref_id: item.id,
      });
      setNotice({
        type: "success",
        text: res.deduplicated
          ? "资产库中已存在该作品"
          : "已存入统一资产库 (#/assets)",
      });
    } catch (err: any) {
      setError(err?.message || "存入资产库失败");
    }
  };

  const handleRemix = (item: HydratedImageItem) => {
    setPrompt(item.revisedPrompt || item.prompt);
    const sourceChannel = imageChannels.find((channel) =>
      channel.models.some((m) => m.id === item.model)
    );
    if (sourceChannel) {
      setImageProviderId(sourceChannel.id);
      setModel(item.model);
      if (!supportsImageReferenceEdits(sourceChannel.id)) {
        setMode("generations");
      }
    }
    if (ASPECT_OPTIONS.some((a) => a.value === item.size)) {
      setSize(item.size);
    }
    if (item.projectId) {
      setSelectedProjectId(item.projectId);
    }
    setActiveTemplate(null);
    setLightboxItem(null);
    promptTextareaRef.current?.focus();
    setNotice({ type: "success", text: "已将作品参数与提示词回填至左栏，可微调后重新生成" });
  };

  const resolveItemImageUrl = async (item: HydratedImageItem): Promise<string> => {
    const raw = item.remoteUrl || item.url;
    if (raw.startsWith("blob:") && item.blob) {
      return await new Promise<string>((resolve) => {
        const reader = new FileReader();
        reader.onload = () =>
          resolve(typeof reader.result === "string" ? reader.result : item.url);
        reader.onerror = () => resolve(item.url);
        reader.readAsDataURL(item.blob!);
      });
    }
    return raw;
  };

  const handleSendToChatRemix = async (item: HydratedImageItem) => {
    const imageUrl = await resolveItemImageUrl(item);
    setLightboxItem(null);
    dispatchChatRemix({
      id: item.id,
      imageUrl,
      prompt: item.revisedPrompt || item.prompt,
      model: item.model,
      size: item.size,
      createdAt: item.createdAt,
    });
  };

  const handleSendToDramaCanvas = async (
    item: HydratedImageItem,
    role: "character" | "scene" | "image" = "image"
  ) => {
    const imageUrl = await resolveItemImageUrl(item);
    setLightboxItem(null);
    dispatchDramaCanvas({
      id: item.id,
      type: role,
      title: (item.revisedPrompt || item.prompt).slice(0, 18) || "图片工坊素材",
      prompt: item.revisedPrompt || item.prompt,
      imageUrl,
      sourceView: "image",
    });
  };

  const applyUserAssetToImageStudio = useCallback(
    async (asset: UserAsset, action?: string) => {
      const meta = parseAssetMeta(asset);
      const modelId = typeof meta.model === "string" ? meta.model : "";
      let effectiveProviderId = imageProviderId;
      if (modelId) {
        const ch = imageChannels.find((channel) =>
          channel.models.some((m) => m.id === modelId)
        );
        if (ch) {
          effectiveProviderId = ch.id;
          setImageProviderId(ch.id);
          setModel(modelId);
          if (!supportsImageReferenceEdits(ch.id)) {
            setMode("generations");
          }
        }
      }
      const sizeVal = typeof meta.size === "string" ? meta.size : "";
      if (ASPECT_OPTIONS.some((a) => a.value === sizeVal)) {
        setSize(sizeVal);
      }

      let addedCount = 0;
      if (asset.type === "image" && asset.url) {
        try {
          const res = await fetch(asset.url);
          if (res.ok) {
            const blob = await res.blob();
            const ext = blob.type.includes("jpeg")
              ? "jpg"
              : blob.type.includes("webp")
                ? "webp"
                : "png";
            const file = new File([blob], `${asset.id}.${ext}`, {
              type: blob.type || "image/png",
            });
            addedCount = appendFiles([file], {
              silentSuccess: true,
              sourceWorkRefs: [asset.source_ref_id ? `img:${asset.source_ref_id}` : undefined],
            });
            if (supportsImageReferenceEdits(effectiveProviderId)) {
              setMode("edits");
            }
          }
        } catch {
          // ignore fetch error
        }
        const promptSource = asset.parent_asset?.content || asset.content || "";
        if (promptSource && !prompt.trim()) {
          setPrompt(promptSource);
        }
        if (addedCount > 0) {
          setNotice({
            type: "success",
            text: `已从资产库加载参考图「${asset.title}」`,
          });
        }
        return;
      }

      const textVal = (asset.content || asset.description || "").trim();
      if (textVal) {
        const vars = parseAssetVariables(asset);
        if (vars.length > 0) {
          const initialVals: Record<string, string> = {};
          vars.forEach((v) => {
            initialVals[v.key] = v.default_value;
          });
          setActiveTemplate({
            title: asset.title,
            template: textVal,
            variables: vars,
            values: initialVals,
          });
          setPrompt(renderTemplatePrompt(textVal, vars, initialVals));
        } else {
          setActiveTemplate(null);
          setPrompt(textVal);
        }
      }
      const attachRefUrl =
        action === "bundle" ? asset.cover_url || asset.attachments?.[0]?.url || asset.url : "";
      if (attachRefUrl) {
        try {
          const res = await fetch(attachRefUrl);
          if (res.ok) {
            const blob = await res.blob();
            const ext = blob.type.includes("jpeg")
              ? "jpg"
              : blob.type.includes("webp")
                ? "webp"
                : "png";
            const file = new File([blob], `${asset.id}-ref.${ext}`, {
              type: blob.type || "image/png",
            });
            appendFiles([file], {
              sourceWorkRefs: [asset.source_ref_id ? `img:${asset.source_ref_id}` : undefined],
            });
            setMode("edits");
          }
        } catch {
          // ignore fetch error
        }
      } else if (meta.mode === "edits" || meta.mode === "generations") {
        setMode(meta.mode);
      }
      setNotice({
        type: "success",
        text: attachRefUrl
          ? `已从资产库引用「${asset.title}」及封面参考图`
          : `已从资产库引用「${asset.title}」`,
      });
    },
    [appendFiles, imageChannels, imageProviderId, prompt]
  );

  useEffect(() => {
    const pending = consumePendingAssetDispatch("image");
    if (pending?.asset) {
      void applyUserAssetToImageStudio(pending.asset, pending.action);
    }
    const onDispatch = (ev: Event) => {
      const payload = (ev as CustomEvent<AssetDispatchPayload>).detail;
      if (payload?.target === "image" && payload.asset) {
        consumePendingAssetDispatch("image");
        void applyUserAssetToImageStudio(payload.asset, payload.action);
      }
    };
    window.addEventListener(ASSET_DISPATCH_EVENT, onDispatch);
    return () => window.removeEventListener(ASSET_DISPATCH_EVENT, onDispatch);
  }, [applyUserAssetToImageStudio]);

  const handleUseAsReference = async (item: HydratedImageItem) => {
    try {
      let blob = item.blob;
      if (!blob) {
        const res = await fetch(item.url || item.remoteUrl || "");
        if (res.ok) blob = await res.blob();
      }
      if (!blob) {
        setNotice({ type: "info", text: "未能读取该图片字节，请下载后拖拽上传为参考图" });
        return;
      }
      const ext = blob.type.includes("jpeg")
        ? "jpg"
        : blob.type.includes("webp")
          ? "webp"
          : "png";
      const file = new File([blob], `${item.id}.${ext}`, {
        type: blob.type || "image/png",
      });
      const addedCount = appendFiles([file], {
        silentSuccess: true,
        sourceWorkRefs: [`img:${item.id}`],
      });
      if (supportsImageReferenceEdits(imageProviderId)) {
        setMode("edits");
      }
      if (!prompt.trim() && (item.revisedPrompt || item.prompt)) {
        setPrompt(item.revisedPrompt || item.prompt);
      }
      if (item.projectId && !selectedProjectId) {
        setSelectedProjectId(item.projectId);
      }
      if (addedCount > 0) {
        setNotice({
          type: "success",
          text: `已将「${(item.prompt || item.id).slice(0, 18)}」加载为参考图（自动建立血缘引用）`,
        });
      }
    } catch {
      setNotice({ type: "info", text: "加载参考图失败，请稍后重试" });
    }
  };

  const handleOpenProjectInDrawer = useCallback((projectId: string) => {
    setAllWorksView("project");
    setAllWorksProjectId(projectId);
    setAllWorksDrawerOpen(true);
  }, []);

  const handleOpenLineageOrDrawerNode = useCallback(
    (node: WorkNode) => {
      if (node.kind === "image") {
        const focused = focusWorkOnStage({ workId: node.id });
        if (focused) {
          setAllWorksDrawerOpen(false);
          return;
        }
        setNotice({
          type: "info",
          text: "该图片未在当前已加载画廊列表中，已尝试刷新...",
        });
        void loadUnifiedImages().then((items) => {
          setResults(items);
          pendingHashFocusRef.current = { workId: node.id };
          setAllWorksDrawerOpen(false);
        });
        return;
      }

      const params = new URLSearchParams();
      params.set("work", node.id);
      if (node.project_id) params.set("project", node.project_id);
      if (node.shot_index && node.shot_index > 0) {
        params.set("shot", String(node.shot_index));
      }
      if (node.role_name) params.set("role", node.role_name);
      const route = node.kind === "video" ? "video" : "tts";
      setAllWorksDrawerOpen(false);
      window.location.hash = `#/${route}?${params.toString()}`;
    },
    [focusWorkOnStage]
  );

  const filteredPlazaItems = useMemo(() => {
    if (plazaCategory === "全部") return plazaItems;
    if (plazaCategory === "⭐ 我的收藏") {
      const favSet = new Set(favoriteIds);
      return plazaItems.filter((it) => favSet.has(it.id));
    }
    return plazaItems.filter((it) => it.category === plazaCategory);
  }, [plazaItems, plazaCategory, favoriteIds]);

  const galleryProjects = useMemo(() => {
    const projects = new Map<string, string>();
    results.forEach((item) => {
      if (item.projectId) projects.set(item.projectId, item.projectTitle || item.projectId);
    });
    return [...projects.entries()].map(([id, title]) => ({ id, title }));
  }, [results]);

  const filteredGalleryResults = useMemo(() => {
    const q = galleryQuery.trim().toLocaleLowerCase();
    return results.filter((item) => {
      const tags = item.tags || [];
      if (galleryFavoriteOnly && !item.isFavorite) return false;
      if (
        galleryCategory !== "all" &&
        normalizeGalleryFilterCategory(item.category) !== galleryCategory
      ) {
        return false;
      }
      if (gallerySource !== "all" && (item.source || "image_studio") !== gallerySource) {
        return false;
      }
      if (galleryProject !== "all" && item.projectId !== galleryProject) return false;
      if (
        q &&
        ![
          item.prompt,
          item.revisedPrompt,
          item.projectTitle,
          item.roleName,
          item.model,
          item.category,
          item.source,
          item.shotIndex ? String(item.shotIndex) : undefined,
          ...tags,
        ]
          .filter(Boolean)
          .join(" ")
          .toLocaleLowerCase()
          .includes(q)
      ) {
        return false;
      }
      return true;
    });
  }, [
    results,
    galleryQuery,
    galleryCategory,
    gallerySource,
    galleryProject,
    galleryFavoriteOnly,
  ]);

  const topQuickCapsules = useMemo(() => plazaItems.slice(0, 3), [plazaItems]);

  // 构造舞台底部主操作（严格 3 个常驻；合集卡模式为 2 个）
  const stagePrimaryActions: StudioStageAction[] = useMemo(() => {
    if (isViewingGenerating) return [];
    if (activeCollectionEntry) {
      return [
        {
          id: "open-collection",
          label: "打开完整合集",
          icon: <FolderKanban size={13} />,
          variant: "primary",
          onClick: () => handleOpenProjectInDrawer(activeCollectionEntry.projectId),
        },
        {
          id: "continue-project",
          label: "继续为该工程创作",
          icon: <Plus size={13} />,
          onClick: () => {
            setSelectedProjectId(activeCollectionEntry.projectId);
            promptTextareaRef.current?.focus();
            setNotice({
              type: "success",
              text: `已锁定归属工程「${activeCollectionEntry.projectTitle}」，后续生图将自动归入该工程`,
            });
          },
        },
      ];
    }
    if (!activeStageItem) return [];
    return [
      {
        id: "remix",
        label: "Remix",
        icon: <Repeat2 size={13} />,
        variant: "primary",
        title: "复用该条 Prompt 与模型参数重新创作",
        onClick: () => handleRemix(activeStageItem),
      },
      {
        id: "reference",
        label: "作为参考",
        icon: <Layers size={13} />,
        title: "加载为左侧图生图参考底图（自动建立 derived_from 血缘）",
        onClick: () => void handleUseAsReference(activeStageItem),
      },
      {
        id: "download",
        label: "下载",
        icon: <Download size={13} />,
        title: "下载高清原图",
        href: activeStageItem.url,
        download: `${activeStageItem.id}.png`,
      },
    ];
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isViewingGenerating, activeCollectionEntry, activeStageItem, handleOpenProjectInDrawer]);

  const derivedFromParentItem = useMemo(() => {
    if (!activeStageItem?.derivedFrom || activeStageItem.derivedFrom.length === 0) {
      return null;
    }
    for (const ref of activeStageItem.derivedFrom) {
      const cleanId = ref.replace(/^img:/, "").trim();
      if (!cleanId) continue;
      const found = results.find((r) => r.id === cleanId);
      if (found) return found;
    }
    return null;
  }, [activeStageItem, results]);

  const activeStageMeasuredDim = useMemo(() => {
    if (
      activeStageItem &&
      loadedImageMeta &&
      loadedImageMeta.id === activeStageItem.id &&
      loadedImageMeta.url === activeStageItem.url
    ) {
      return `${loadedImageMeta.width}×${loadedImageMeta.height}`;
    }
    return activeStageItem?.size
      ? activeStageItem.size.replace("x", "×")
      : "";
  }, [activeStageItem, loadedImageMeta]);

  // 构造舞台「更多 ⋯」菜单项
  const stageMoreItems: StudioMenuItem[] = useMemo(() => {
    if (isViewingGenerating || activeCollectionEntry || !activeStageItem || !activeStageBatch) {
      return [];
    }
    const items: StudioMenuItem[] = [];
    if (derivedFromParentItem) {
      items.push({
        id: "compare-source",
        label: "与参考原图对比",
        icon: <GitCompare size={13} />,
        onClick: () =>
          setComparePair({ prev: derivedFromParentItem, curr: activeStageItem }),
      });
    }
    items.push(
      {
        id: "send-chat",
        label: "发送到 Chat",
        icon: <MessageSquarePlus size={13} />,
        onClick: () => void handleSendToChatRemix(activeStageItem),
      },
      {
        id: "send-drama",
        label: "发送到短剧画布",
        icon: <Clapperboard size={13} />,
        onClick: () => void handleSendToDramaCanvas(activeStageItem, "character"),
      },
      {
        id: "save-vault",
        label: "存入资产库",
        icon: <BookmarkPlus size={13} />,
        onClick: () => void handleSaveToAssetVault(activeStageItem),
      },
      {
        id: "copy-prompt",
        label: "复制 Prompt",
        icon: <Copy size={13} />,
        onClick: () =>
          void handleCopyText(
            activeStageItem.revisedPrompt || activeStageItem.prompt,
            " Prompt"
          ),
      },
      {
        id: "copy-link",
        label: "复制链接",
        icon: <Link2 size={13} />,
        onClick: () =>
          void handleCopyText(
            activeStageItem.remoteUrl || activeStageItem.url,
            "图片链接"
          ),
      },
      {
        id: "open-tab",
        label: "新标签页打开",
        icon: <ExternalLink size={13} />,
        href: activeStageItem.url,
        target: "_blank",
      },
      {
        id: "delete-one",
        label: activeStageBatch.items.length > 1 ? "删除当前图片" : "删除作品",
        icon: <Trash2 size={13} />,
        danger: true,
        dividerBefore: true,
        onClick: () => void handleDeleteOne(activeStageItem),
      }
    );

    if (activeStageBatch.items.length > 1) {
      items.push({
        id: "delete-batch",
        label: `删除整批 (${activeStageBatch.items.length} 张)`,
        icon: <Trash2 size={13} />,
        danger: true,
        onClick: () => void handleDeleteBatch(activeStageBatch),
      });
    }
    return items;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    isViewingGenerating,
    activeCollectionEntry,
    activeStageItem,
    activeStageBatch,
    derivedFromParentItem,
  ]);

  // 构造「详情」面板元数据项
  const stageDetailsMetadata: StudioMetadataEntry[] = useMemo(() => {
    if (!activeStageItem || !activeStageBatch) return [];
    const list: StudioMetadataEntry[] = [
      { label: "模型", value: activeStageItem.model || "—", mono: true },
      {
        label: "尺寸",
        value: activeStageMeasuredDim || "1024×1024",
        mono: true,
      },
      {
        label: "耗时",
        value: activeStageItem.latencyMs
          ? `${(activeStageItem.latencyMs / 1000).toFixed(1)}s`
          : "—",
        mono: true,
      },
      { label: "分类", value: galleryCategoryLabel(activeStageItem.category) },
      {
        label: "来源",
        value:
          GALLERY_SOURCE_LABELS[activeStageItem.source || "image_studio"] ||
          activeStageItem.source ||
          "图像工坊",
      },
      {
        label: "模式",
        value: activeStageItem.mode === "edits" ? "参考图编辑" : "文生图",
      },
      {
        label: "批次",
        value: activeStageBatch.batchId,
        mono: true,
      },
      {
        label: "存储",
        value:
          activeStageItem.storageType === "local"
            ? "本地磁盘"
            : activeStageItem.storageType === "s3"
              ? "对象存储"
              : activeStageItem.storageType === "blob"
                ? "数据库"
                : activeStageItem.isObjectUrl
                  ? "IndexedDB"
                  : activeStageItem.storageType || "持久化画廊",
      },
    ];
    if (activeStageItem.tags && activeStageItem.tags.length > 0) {
      list.push({ label: "标签", value: activeStageItem.tags.join(" · ") });
    }
    return list;
  }, [activeStageItem, activeStageBatch, activeStageMeasuredDim]);

  const filmstripSelectedId = isViewingGenerating
    ? GENERATING_STAGE_ID
    : pinnedBatch
      ? filmstripEntries.some((e) => e.id === pinnedBatch.batchId)
        ? pinnedBatch.batchId
        : null
      : resolvedSelectedEntry?.id ?? null;

  const filmstripKeyboardEnabled =
    !plazaDrawerOpen &&
    !allWorksDrawerOpen &&
    !lightboxItem &&
    !comparePair &&
    !cloudKeyModalOpen &&
    !vaultPickerOpen;

  const stageHeaderMeta = isViewingGenerating
    ? "生成中"
    : activeCollectionEntry
      ? `本工坊 ${activeCollectionEntry.batchCount} 批 · 图片 ${activeCollectionEntry.totalItemCount} 张`
      : activeStageBatch
        ? [
            formatRelativeTime(activeStageBatch.latestTimestamp) ||
              activeStageBatch.createdAt,
            `${activeStageBatch.items.length} 张`,
            activeStageMeasuredDim,
          ]
            .filter(Boolean)
            .join(" · ")
        : "";

  const stageHeaderPrompt = isViewingGenerating
    ? generatingMeta?.prompt || prompt || "新的生成"
    : activeCollectionEntry
      ? activeCollectionEntry.projectTitle
      : activeStageItem
        ? activeStageItem.revisedPrompt || activeStageItem.prompt
        : "";

  const renderAllWorksTimeView = () => (
    <div className="space-y-3">
      <div className="p-card rounded-xl p-3 space-y-2.5">
        <div className="flex flex-wrap items-center gap-1.5">
          {GALLERY_CATEGORIES.map((category) => {
            const count =
              category.value === "all"
                ? results.length
                : results.filter(
                    (item) => normalizeGalleryFilterCategory(item.category) === category.value
                  ).length;
            return (
              <button
                key={category.value}
                type="button"
                onClick={() => setGalleryCategory(category.value)}
                className={`px-2.5 py-1 rounded-full border text-[11px] transition-all cursor-pointer ${
                  galleryCategory === category.value
                    ? "p-chip-active font-medium"
                    : "z-border z-canvas z-text-sec z-ghost-btn"
                }`}
              >
                {category.label}{" "}
                <span className="font-mono-num opacity-75">{count}</span>
              </button>
            );
          })}
        </div>

        <div className="flex flex-wrap items-center gap-2 border-t z-border pt-2.5">
          <div className="relative flex-1 min-w-[160px]">
            <Search
              size={13}
              className="absolute left-2.5 top-1/2 -translate-y-1/2 z-text-muted pointer-events-none"
            />
            <input
              type="search"
              value={galleryQuery}
              onChange={(e) => setGalleryQuery(e.target.value)}
              placeholder="搜索提示词、工程、角色、标签或模型"
              aria-label="搜索作品集"
              className="w-full pl-8 pr-3 py-1.5 rounded-lg p-input text-xs"
            />
          </div>

          <select
            value={gallerySource}
            onChange={(e) => setGallerySource(e.target.value)}
            aria-label="按来源筛选作品"
            className="p-input rounded-lg px-2 py-1.5 text-xs"
          >
            <option value="all">全部来源</option>
            <option value="image_studio">图像工坊</option>
            <option value="drama_canvas">短剧画布</option>
            <option value="mcp">MCP 统一创作</option>
            <option value="crawler">网络采集</option>
            <option value="imported">导入素材</option>
          </select>

          {galleryProjects.length > 0 && (
            <select
              value={galleryProject}
              onChange={(e) => setGalleryProject(e.target.value)}
              aria-label="按短剧工程筛选作品"
              className="p-input rounded-lg px-2 py-1.5 text-xs max-w-44"
            >
              <option value="all">全部工程</option>
              {galleryProjects.map((project) => (
                <option key={project.id} value={project.id}>
                  {project.title}
                </option>
              ))}
            </select>
          )}

          <button
            type="button"
            onClick={() => setGalleryFavoriteOnly((v) => !v)}
            className={`inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border text-[11px] cursor-pointer transition-all ${
              galleryFavoriteOnly
                ? "p-chip-active font-medium"
                : "z-border z-canvas z-text-sec z-ghost-btn"
            }`}
          >
            <Star size={11} className={galleryFavoriteOnly ? "fill-current" : ""} />
            <span>仅收藏</span>
          </button>

          <span className="z-text-muted text-[11px] font-mono-num ml-auto">
            {filteredGalleryResults.length} / {results.length}
          </span>
        </div>
      </div>

      {filteredGalleryResults.length === 0 ? (
        <div className="p-card rounded-xl p-8 text-center z-text-muted">
          {results.length === 0
            ? "画廊中还没有作品，先生成一张图片吧。"
            : "没有符合当前筛选条件的作品。"}
        </div>
      ) : (
        <>
          <div className="grid grid-cols-2 sm:grid-cols-3 gap-2.5">
            {filteredGalleryResults.slice(0, galleryVisibleLimit).map((item) => (
              <div
                key={item.id}
                role="button"
                tabIndex={0}
                onClick={() => {
                  focusWorkOnStage({ workId: item.id });
                  setAllWorksDrawerOpen(false);
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    focusWorkOnStage({ workId: item.id });
                    setAllWorksDrawerOpen(false);
                  }
                }}
                className="p-card p-card-interactive rounded-xl overflow-hidden flex flex-col cursor-pointer group"
              >
                <div className="relative aspect-square z-muted overflow-hidden">
                  <img
                    src={toThumbImageUrl(item.url, 480)}
                    alt={item.prompt}
                    loading="lazy"
                    decoding="async"
                    className="w-full h-full object-cover transition-transform duration-300 group-hover:scale-[1.03]"
                  />
                  <div className="absolute inset-x-0 top-0 p-1.5 flex items-center justify-between gap-1 bg-gradient-to-b from-black/55 to-transparent">
                    <span className="px-1.5 py-0.5 rounded bg-black/55 text-white text-[10px] font-mono-num truncate max-w-[110px]">
                      {GALLERY_SOURCE_LABELS[item.source || "image_studio"] ||
                        item.source ||
                        "图像工坊"}
                    </span>
                    <div className="flex items-center gap-1">
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          void handleToggleWorkFavorite(item);
                        }}
                        className={`p-1 rounded bg-black/55 hover:bg-black/75 cursor-pointer ${
                          item.isFavorite ? "text-amber-400" : "text-white/85"
                        }`}
                        title={item.isFavorite ? "取消收藏" : "收藏"}
                      >
                        <Star
                          size={11}
                          className={item.isFavorite ? "fill-amber-400" : ""}
                        />
                      </button>
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          setLightboxItem(item);
                        }}
                        className="p-1 rounded bg-black/55 hover:bg-black/75 text-white cursor-pointer"
                        title="放大检视"
                      >
                        <Maximize2 size={11} />
                      </button>
                    </div>
                  </div>
                  {item.projectTitle && (
                    <span className="absolute left-1.5 bottom-1.5 px-1.5 py-0.5 rounded bg-indigo-600/85 text-white text-[9px] font-medium truncate max-w-[85%]">
                      {item.projectTitle}
                    </span>
                  )}
                </div>
                <div className="p-2 space-y-1">
                  <p className="text-[11px] z-text-sec line-clamp-1">
                    {item.revisedPrompt || item.prompt}
                  </p>
                  <div className="flex items-center justify-between gap-1 text-[10px] z-text-muted font-mono-num">
                    <span className="truncate">{item.model}</span>
                    <span className="shrink-0">
                      {formatRelativeTime(item.timestamp) || item.createdAt}
                    </span>
                  </div>
                </div>
              </div>
            ))}
          </div>

          {filteredGalleryResults.length > galleryVisibleLimit && (
            <div className="flex justify-center pt-1">
              <button
                type="button"
                onClick={() => setGalleryVisibleLimit((n) => n + 24)}
                className="px-4 py-1.5 rounded-xl border z-border z-surface z-ghost-btn text-xs font-medium cursor-pointer"
              >
                加载更多作品（剩余 {filteredGalleryResults.length - galleryVisibleLimit} 张）
              </button>
            </div>
          )}
        </>
      )}
    </div>
  );

  return (
    <div
      className={`flex-1 grid grid-cols-1 ${
        leftPanelCollapsed
          ? "md:grid-cols-1"
          : "md:grid-cols-[316px_1fr] lg:grid-cols-[340px_1fr] xl:grid-cols-[360px_1fr]"
      } min-h-0 h-full overflow-y-auto md:overflow-hidden relative`}
    >
      {/* Left Independent Parameter Studio Panel */}
      <form
        onSubmit={handleSubmit}
        className={`z-surface border-b md:border-b-0 md:border-r z-border flex flex-col min-h-0 max-h-[46vh] md:max-h-none md:h-full overflow-hidden ${
          leftPanelCollapsed ? "md:hidden" : ""
        }`}
      >
        {/* 左栏紧凑头部 */}
        <div className="px-3.5 py-2.5 border-b z-border flex items-center justify-between gap-2 shrink-0">
          <div className="flex items-center gap-2 min-w-0">
            <div className="p-1.5 bg-indigo-500/10 rounded-lg text-indigo-600 dark:text-indigo-400 shrink-0">
              <ImageIcon className="w-4 h-4" />
            </div>
            <div className="min-w-0">
              <h2 className="text-xs font-semibold z-text flex items-center gap-1.5 truncate">
                <span>图像工坊</span>
                {activeImageChannel?.name && (
                  <span className="text-[10px] font-normal px-1.5 py-0.25 rounded bg-indigo-500/10 text-indigo-600 dark:text-indigo-400 shrink-0 truncate max-w-[110px]">
                    {activeImageChannel.name}
                  </span>
                )}
              </h2>
              <p className="text-[10px] z-text-muted truncate">
                纯云端推理 · 429 自动隔离切号重绘
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={() => setCloudKeyModalOpen(true)}
            className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border border-amber-500/25 bg-amber-500/10 text-amber-700 dark:text-amber-400 hover:bg-amber-500/20 text-[11px] font-medium cursor-pointer shrink-0 transition-colors"
            title="纯云端推理（无需本地硬件），可随时配置 SILICONFLOW_API_KEY / DASHSCOPE_API_KEY / 字节即梦"
          >
            <KeyRound size={11} />
            <span>云端生图 Key</span>
          </button>
        </div>

        <div className="flex-1 overflow-y-auto p-3.5 space-y-3 min-h-0 text-xs">

          {/* Mode Toggle */}
          <div className="p-surface p-1 rounded-xl grid grid-cols-2 gap-1">
            <button
              type="button"
              onClick={() => {
                setMode("generations");
                setError(null);
              }}
              className={`inline-flex items-center justify-center gap-1.5 py-1.5 rounded-lg cursor-pointer transition-all ${
                mode === "generations"
                  ? "p-seg-active font-semibold"
                  : "z-text-muted z-ghost-btn"
              }`}
            >
              <Sparkles size={12} />
              <span>文生图</span>
            </button>
            <button
              type="button"
              onClick={() => {
                setMode("edits");
                setError(null);
              }}
              disabled={!supportsImageReferenceEdits(imageProviderId)}
              className={`inline-flex items-center justify-center gap-1.5 py-1.5 rounded-lg cursor-pointer transition-all ${
                mode === "edits"
                  ? "p-seg-active font-semibold"
                  : "z-text-muted z-ghost-btn"
              } ${!supportsImageReferenceEdits(imageProviderId) ? "opacity-45 cursor-not-allowed" : ""}`}
            >
              <Layers size={12} />
              <span>参考图编辑</span>
            </button>
          </div>

          {/* Dynamic Image Channels and Models */}
          <div className="space-y-1.5">
            <div id="image-studio-channel-label" className="font-medium z-text-sec block">生图渠道</div>
            {imageChannels.length > 0 ? (
              <div role="group" aria-labelledby="image-studio-channel-label" className="p-surface p-1 rounded-xl grid grid-cols-2 gap-1">
                {imageChannels.map((channel) => (
                  <button
                    key={channel.id}
                    type="button"
                    aria-pressed={imageProviderId === channel.id}
                    onClick={() => {
                      setImageProviderId(channel.id);
                      setModel(channel.models[0]?.id || "");
                      if (!supportsImageReferenceEdits(channel.id)) setMode("generations");
                      setError(null);
                    }}
                    className={`flex min-w-0 items-center gap-1.5 px-2 py-1.5 rounded-lg text-left cursor-pointer transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary ${
                      imageProviderId === channel.id
                        ? "p-seg-active font-semibold"
                        : "z-text-muted z-ghost-btn"
                    }`}
                    title={channel.description ? `${channel.name} (${channel.description})` : channel.name}
                  >
                    <ChannelMark channel={channel.id} />
                    <span className="min-w-0">
                      <span className="block wrap-anywhere">{channel.name}</span>
                      <span className="block text-[10px] font-normal opacity-75">
                        {channel.models.length} 个模型
                        {typeof channel.image_capable === "number" ? ` · ${channel.image_capable} 可用` : ""}
                      </span>
                    </span>
                  </button>
                ))}
              </div>
            ) : !providersLoading ? (
              <div className="rounded-xl border border-amber-500/30 bg-amber-500/5 px-3 py-2.5 text-[11px] space-y-2">
                <div className="font-medium text-amber-700 dark:text-amber-400">
                  暂无具备生图额度的可用渠道
                </div>
                <div className="z-text-muted leading-relaxed">
                  请先在号池控制台导入具备生图能力的账号（如 ChatGPT 登录账号、Gemini、Grok 付费账号）或配置云端 API Key。
                </div>
                <button
                  type="button"
                  onClick={() => {
                    window.location.hash = "#/pools";
                  }}
                  className="inline-flex items-center gap-1 rounded-lg border border-amber-500/35 bg-amber-500/10 px-2.5 py-1 text-[11px] font-medium text-amber-700 dark:text-amber-300 hover:bg-amber-500/20 cursor-pointer"
                >
                  <KeyRound size={12} />
                  <span>前往号池配置</span>
                </button>
              </div>
            ) : null}
            <div className="flex items-center justify-between gap-2">
              <label className="font-medium z-text-sec block">
                生图模型档位 ({activeModelCards.length})
              </label>
              <button
                type="button"
                disabled={modelsLoading || providersLoading}
                onClick={() => {
                  void (async () => {
                    try {
                      await refreshModels({
                        forceRefresh: true,
                        apiKey: apiKey.trim() || undefined,
                      });
                    } catch (err: any) {
                      setError(err?.message || "刷新模型目录失败");
                    } finally {
                      await loadImageProviders();
                    }
                  })();
                }}
                title={
                  modelsSource === "fallback"
                    ? "从网关重新拉取模型目录（当前暂无实时模型）"
                    : "重新拉取模型目录（当前已缓存复用）"
                }
                className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-canvas z-ghost-btn z-text-muted cursor-pointer"
              >
                <RefreshCw
                  size={11}
                  className={modelsLoading || providersLoading ? "animate-spin" : ""}
                />
                <span>{modelsLoading || providersLoading ? "拉取中" : "刷新"}</span>
              </button>
            </div>
            {activeModelCards.length > 0 && (
              <div className="space-y-1">
                {activeModelCards.map((m) => {
                  const active = model === m.id;
                  return (
                    <button
                      key={m.id}
                      type="button"
                      onClick={() => setModel(m.id)}
                      className={`w-full px-2.5 py-1.5 rounded-xl flex items-center justify-between gap-2 text-left cursor-pointer border transition-all ${
                        active
                          ? "p-card-selected"
                          : "z-border z-canvas z-ghost-btn z-text-sec"
                      }`}
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        <span
                          className={
                            active
                              ? "status-dot-indigo"
                              : "w-2 h-2 rounded-full border z-border shrink-0 opacity-60"
                          }
                        />
                        <div className="min-w-0">
                          <div className="font-mono-num font-medium truncate">
                            {m.id}
                          </div>
                          <div className="text-[11px] z-text-muted truncate mt-0.5">
                            {m.desc}
                          </div>
                        </div>
                      </div>
                      <span
                        className={`px-1.5 py-0.5 rounded-md border text-[10px] shrink-0 ${
                          active
                            ? "p-badge-indigo font-medium"
                            : "z-border z-muted z-text-muted"
                        }`}
                      >
                        {m.tag}
                      </span>
                    </button>
                  );
                })}
              </div>
            )}
            {unavailableImageChannels.length > 0 && (
              <div className="rounded-xl border z-border bg-[var(--bg-input)] overflow-hidden">
                <button
                  type="button"
                  onClick={() => setShowUnavailableChannels((v) => !v)}
                  className="w-full flex items-center justify-between gap-2 px-2.5 py-1.5 text-[11px] z-text-muted hover:z-text cursor-pointer"
                  aria-expanded={showUnavailableChannels}
                >
                  <span>未配置 / 暂无额度渠道 ({unavailableImageChannels.length})</span>
                  <ChevronRight
                    size={12}
                    className={`transition-transform ${showUnavailableChannels ? "rotate-90" : ""}`}
                  />
                </button>
                {showUnavailableChannels && (
                  <div className="border-t z-border divide-y divide-[var(--hairline)]">
                    {unavailableImageChannels.map((ch) => (
                      <div
                        key={ch.id}
                        className="px-2.5 py-2 flex items-start justify-between gap-2 text-[11px]"
                      >
                        <div className="flex items-start gap-2 min-w-0">
                          <ChannelMark channel={ch.id} />
                          <div className="min-w-0">
                            <div className="font-medium z-text truncate">{ch.name}</div>
                            <div className="text-[10px] z-text-muted leading-snug mt-0.5">
                              {ch.reason}
                            </div>
                          </div>
                        </div>
                        <button
                          type="button"
                          onClick={() => {
                            window.location.hash = `#/pools?provider=${encodeURIComponent(ch.id)}`;
                          }}
                          className="shrink-0 rounded-md border z-border z-surface z-ghost-btn px-2 py-0.5 text-[10px] font-medium z-text-sec hover:z-text cursor-pointer"
                        >
                          去号池配置
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>

          {/* Prompt + 找灵感 ✦ 抽屉入口 + AI Expand + Random + Interactive Variables */}
          <div className="space-y-2">
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <label className="font-medium z-text-sec">Prompt 提示词</label>
                <button
                  type="button"
                  onClick={() => setPlazaDrawerOpen(true)}
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border p-badge-indigo text-[11px] font-semibold cursor-pointer hover:opacity-90 transition-opacity"
                  title="打开提示词广场抽屉浏览热榜与模板"
                >
                  <span>找灵感 ✦</span>
                </button>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  onClick={handleExpandPrompt}
                  disabled={!prompt.trim() || expandingPrompt}
                  className={PROMPT_TOOLBAR_BTN_CLS}
                  title="调用本机号池将简短想法扩写为大师级生图提示词"
                >
                  {expandingPrompt ? (
                    <Loader2 size={12} className="animate-spin" />
                  ) : (
                    <Sparkles size={12} />
                  )}
                  <span>{expandingPrompt ? "扩写中..." : "AI 扩写"}</span>
                </button>
                <button
                  type="button"
                  onClick={handleRandomInspiration}
                  disabled={plazaItems.length === 0}
                  className={PROMPT_TOOLBAR_BTN_CLS}
                  title="从提示词广场随机抽取一条高分灵感"
                >
                  <Dices size={12} />
                  <span>随机灵感</span>
                </button>
                <PromptChatAssistant
                  studio="图像工坊"
                  targetLabel="图像 Prompt"
                  targetKey="image:prompt"
                  value={prompt}
                  onApply={setPrompt}
                  context={`生成模型：${model}`}
                  className={PROMPT_TOOLBAR_BTN_CLS}
                  iconSize={12}
                />
                <button
                  type="button"
                  onClick={() => setVaultPickerOpen(true)}
                  className={PROMPT_TOOLBAR_BTN_CLS}
                  title="从统一收藏与资产库引用提示词或参考图"
                >
                  <FolderHeart size={12} className="text-indigo-500" />
                  <span>资产库</span>
                </button>
                <QuickSaveAssetButton
                  label="收藏"
                  savedLabel="已存"
                  className="h-7 rounded-lg"
                  idleClassName="z-canvas z-ghost-btn z-text-sec"
                  buildPayload={() => {
                    const p = prompt.trim();
                    if (!p) return null;
                    return {
                      type: "prompt",
                      sub_type: "image",
                      title: p.slice(0, 36),
                      content: activeTemplate ? activeTemplate.template : p,
                      variables_json: activeTemplate
                        ? JSON.stringify(activeTemplate.variables)
                        : undefined,
                      meta_json: JSON.stringify({ model, size, mode }),
                      source: "image_studio",
                    };
                  }}
                />
              </div>
            </div>

            <div className="flex flex-wrap gap-1.5">
              {topQuickCapsules.length > 0
                ? topQuickCapsules.map((p) => (
                    <button
                      key={p.id}
                      type="button"
                      onClick={() => handleApplyCard(p, "en")}
                      className="px-2.5 py-1 rounded-full border z-border z-canvas z-ghost-btn whitespace-nowrap cursor-pointer text-[11px]"
                      title={`做同款：${p.title_zh}`}
                    >
                      {p.title_zh}
                    </button>
                  ))
                : FALLBACK_PRESETS.map((p) => (
                    <button
                      key={p.label}
                      type="button"
                      onClick={() => {
                        setActiveTemplate(null);
                        setPrompt(p.prompt);
                      }}
                      className="px-2.5 py-1 rounded-full border z-border z-canvas z-ghost-btn whitespace-nowrap cursor-pointer text-[11px]"
                    >
                      {p.label}
                    </button>
                  ))}
            </div>

            {/* Interactive Variable Slot Editor */}
            {activeTemplate && activeTemplate.variables.length > 0 && (
              <div className="p-card rounded-xl p-2.5 space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-medium z-text-sec text-[11px] truncate">
                    变量槽位填空 · {activeTemplate.title}
                  </span>
                  <button
                    type="button"
                    onClick={() => setActiveTemplate(null)}
                    className="p-0.5 rounded z-text-muted z-ghost-btn cursor-pointer"
                    title="收起变量槽位面板"
                  >
                    <X size={12} />
                  </button>
                </div>
                <div className="space-y-2">
                  {activeTemplate.variables.map((v) => {
                    const currentVal =
                      activeTemplate.values[v.key] ?? v.default_value;
                    return (
                      <div key={v.key} className="space-y-1">
                        <div className="flex items-center justify-between gap-1 text-[11px]">
                          <span className="z-text-muted">{v.label}</span>
                          <code className="font-mono-num z-text-sec">[{v.key}]</code>
                        </div>
                        <input
                          type="text"
                          value={currentVal}
                          onChange={(e) => handleUpdateVariable(v.key, e.target.value)}
                          className="w-full px-2.5 py-1 rounded-lg p-input text-[11px]"
                        />
                        {v.options && v.options.length > 0 && (
                          <div className="flex flex-wrap gap-1">
                            {v.options.map((opt) => {
                              const selected = currentVal === opt;
                              return (
                                <button
                                  key={opt}
                                  type="button"
                                  onClick={() => handleUpdateVariable(v.key, opt)}
                                  className={`px-2 py-0.5 rounded-md border text-[10px] cursor-pointer truncate max-w-full transition-all ${
                                    selected
                                      ? "p-chip-active font-medium"
                                      : "z-border z-canvas z-text-muted z-ghost-btn"
                                  }`}
                                  title={opt}
                                >
                                  {opt}
                                </button>
                              );
                            })}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            )}

            <textarea
              ref={promptTextareaRef}
              rows={4}
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              placeholder="输入简短创意点击「AI 扩写」，或点右上角「找灵感 ✦」挑模板..."
              className="w-full p-2.5 rounded-xl p-input resize-y"
            />
          </div>

          {/* SVG Aspect Ratio Wireframes */}
          <div className="space-y-1.5">
            <label className="font-medium z-text-sec block">画幅比例</label>
            <div className="grid grid-cols-3 gap-1.5">
              {ASPECT_OPTIONS.map((opt) => {
                const active = size === opt.value;
                return (
                  <button
                    key={opt.value}
                    type="button"
                    onClick={() => setSize(opt.value)}
                    className={`p-1.5 rounded-xl border flex flex-col items-center gap-1 cursor-pointer transition-all ${
                      active
                        ? "p-card-selected font-semibold text-indigo-600 dark:text-indigo-300"
                        : "z-border z-canvas z-text-sec z-ghost-btn"
                    }`}
                  >
                    <svg
                      width="20"
                      height="20"
                      viewBox="0 0 20 20"
                      fill="none"
                      aria-hidden="true"
                    >
                      <rect
                        x={opt.rect.x}
                        y={opt.rect.y}
                        width={opt.rect.w}
                        height={opt.rect.h}
                        rx="2"
                        stroke="currentColor"
                        strokeWidth="1.5"
                      />
                    </svg>
                    <span>{opt.label}</span>
                  </button>
                );
              })}
            </div>
          </div>

          {/* Quality Pills */}
          <div className="space-y-1.5">
            <label className="font-medium z-text-sec block">画质精度</label>
            <div className="p-surface p-1 rounded-xl grid grid-cols-2 gap-1">
              <button
                type="button"
                onClick={() => setQuality("hd")}
                className={`py-1.5 rounded-lg cursor-pointer transition-all ${
                  quality === "hd"
                    ? "p-seg-active font-semibold"
                    : "z-text-muted z-ghost-btn"
                }`}
              >
                HD 高精细度
              </button>
              <button
                type="button"
                onClick={() => setQuality("standard")}
                className={`py-1.5 rounded-lg cursor-pointer transition-all ${
                  quality === "standard"
                    ? "p-seg-active font-semibold"
                    : "z-text-muted z-ghost-btn"
                }`}
              >
                Standard 标准
              </button>
            </div>
          </div>

          {/* 归属工程（可选，复用现有短剧工程，ADR-0027 决策 8） */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <label htmlFor="image-studio-project-select" className="font-medium z-text-sec">
                归属工程（可选）
              </label>
              {selectedProjectId && (
                <button
                  type="button"
                  onClick={() => handleOpenProjectInDrawer(selectedProjectId)}
                  className="text-[11px] text-indigo-600 dark:text-indigo-400 hover:underline cursor-pointer"
                >
                  查看合集
                </button>
              )}
            </div>
            <select
              id="image-studio-project-select"
              value={selectedProjectId}
              onChange={(e) => {
                setSelectedProjectId(e.target.value);
                if (!e.target.value) {
                  setSelectedRoleName("");
                  setSelectedShotIndex(0);
                }
              }}
              className="w-full px-2.5 py-2 rounded-xl p-input text-xs"
            >
              <option value="">不归属工程</option>
              {projectOptions.map((proj) => (
                <option key={proj.id} value={proj.id}>
                  {proj.title}
                </option>
              ))}
            </select>
            {(selectedRoleName || selectedShotIndex > 0) && (
              <div className="flex items-center gap-1.5 flex-wrap">
                <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full border p-badge-indigo text-[10px] font-medium">
                  <span>
                    {selectedRoleName ? `角色：${selectedRoleName}` : ""}
                    {selectedRoleName && selectedShotIndex > 0 ? " · " : ""}
                    {selectedShotIndex > 0 ? `镜头 #${selectedShotIndex}` : ""}
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setSelectedRoleName("");
                      setSelectedShotIndex(0);
                    }}
                    className="hover:opacity-75 cursor-pointer"
                    aria-label="清除镜头与角色上下文"
                  >
                    <X size={10} />
                  </button>
                </span>
              </div>
            )}
          </div>

          {/* Reference Image Uploader for /edits */}
          {mode === "edits" && (
            <div className="space-y-2">
              <label className="font-medium z-text-sec block">
                参考图上传（最多 {MAX_IMAGE_REFERENCE_FILES} 张）
              </label>
              <input
                ref={fileInputRef}
                type="file"
                accept="image/*"
                multiple
                hidden
                onChange={(e) => {
                  if (e.target.files) appendFiles(e.target.files);
                  e.target.value = "";
                }}
              />
              <div
                onClick={() => fileInputRef.current?.click()}
                onDragOver={(e) => {
                  e.preventDefault();
                  setDragOver(true);
                }}
                onDragLeave={() => setDragOver(false)}
                onDrop={(e) => {
                  e.preventDefault();
                  setDragOver(false);
                  if (e.dataTransfer.files) appendFiles(e.dataTransfer.files);
                }}
                className={`border border-dashed rounded-xl p-3.5 text-center z-canvas cursor-pointer space-y-1 ${
                  dragOver ? "z-border-strong z-muted" : "z-border"
                }`}
              >
                <div className="flex justify-center z-text-muted">
                  <UploadCloud size={18} />
                </div>
                <div className="font-medium">点击、拖拽或 Ctrl+V 粘贴参考图至此处</div>
                <div className="z-text-muted">
                  支持 PNG / JPG / WebP · 最多 {MAX_IMAGE_REFERENCE_FILES} 张
                </div>
              </div>
              <a
                href="#/chat"
                className="w-full inline-flex items-center justify-center gap-1.5 py-1.5 rounded-xl border border-dashed z-border hover:bg-muted/50 text-primary text-[11px]"
              >
                <Globe size={12} />
                <span>前往 Chat 爬虫搜索/抓取人物立绘与场景参考图</span>
              </a>

              {filePreviews.length > 0 && (
                <div className="grid grid-cols-4 gap-1.5">
                  {filePreviews.map((src, i) => (
                    <div
                      key={src}
                      className="relative aspect-square rounded-lg border z-border overflow-hidden"
                    >
                      <img
                        src={src}
                        alt={`ref-${i}`}
                        className="w-full h-full object-cover"
                      />
                      <button
                        type="button"
                        onClick={() => removeFileAt(i)}
                        className="absolute top-1 right-1 p-0.5 rounded-full bg-black/75 text-white cursor-pointer"
                        aria-label="移除参考图"
                      >
                        <X size={10} />
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}

          <details className="z-text-muted">
            <summary className="cursor-pointer select-none py-1">
              高级鉴权配置（可选网关 API Key）
            </summary>
            <input
              type="password"
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
              placeholder="Bearer key（留空直连）"
              className="mt-1.5 w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
            />
          </details>
        </div>

        {/* Sticky Primary Submit Button */}
        <div className="p-3 border-t z-border z-surface shrink-0">
          <button
            type="submit"
            disabled={loading || !prompt.trim()}
            className="w-full py-2.5 rounded-xl z-primary-btn text-xs font-semibold inline-flex items-center justify-center gap-1.5 cursor-pointer"
          >
            {loading ? (
              <Loader2 size={14} className="animate-spin" />
            ) : (
              <Wand2 size={14} />
            )}
            <span className="font-mono-num">
              {loading
                ? `生成中… ${generatingElapsedSec.toFixed(1)}s`
                : mode === "edits"
                  ? "生成编辑图像"
                  : "开始生成图像"}
            </span>
          </button>
        </div>
      </form>

      {/* Right Pure Creation Workspace: Status Bar + Stage + Filmstrip */}
      <div className="relative flex-1 flex flex-col min-h-[540px] md:min-h-0 min-w-0 h-full overflow-hidden studio-grid-bg p-2 sm:p-3 gap-2 text-xs">
        {/* Top Status Bar */}
        <div className="flex flex-wrap items-center justify-between gap-2 shrink-0">
          <div className="flex flex-wrap items-center gap-1.5 sm:gap-2 min-w-0">
            <span
              className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full border text-[11px] font-medium ${
                (activeChannelCapableCount ?? 0) > 0
                  ? "z-pill-success"
                  : "z-pill-warn"
              }`}
            >
              <span
                className={
                  (activeChannelCapableCount ?? 0) > 0
                    ? "status-dot-green"
                    : "status-dot-amber"
                }
              />
              <span>
                {activeChannelCapableCount !== null
                  ? activeImageChannel
                    ? `${activeImageChannel.name} · ${activeChannelCapableCount} 个生图专线账号就绪`
                    : "暂无可用生图渠道 · 请先在号池配置"
                  : "正在检测生图池容量..."}
              </span>
            </span>

            {selectedProjectId && (
              <button
                type="button"
                onClick={() => handleOpenProjectInDrawer(selectedProjectId)}
                className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full border p-badge-indigo text-[11px] font-medium cursor-pointer hover:opacity-90"
                title="点击查看该工程完整跨媒体合集"
              >
                <FolderKanban size={11} />
                <span className="truncate max-w-[160px] sm:max-w-[200px]">
                  工程：{selectedProjectTitle}
                </span>
              </button>
            )}
          </div>

          <div className="flex items-center gap-1.5 sm:gap-2 shrink-0">
            <button
              type="button"
              onClick={() => setLeftPanelCollapsed((prev) => !prev)}
              className={`hidden md:inline-flex items-center gap-1 px-2.5 py-1 rounded-full border text-[11px] cursor-pointer transition-colors ${
                leftPanelCollapsed
                  ? "p-badge-indigo font-medium"
                  : "z-border z-surface z-ghost-btn z-text-muted"
              }`}
              title={
                leftPanelCollapsed
                  ? "恢复左侧参数配置栏"
                  : "收起左侧参数配置栏，扩大图像舞台显示面积"
              }
            >
              {leftPanelCollapsed ? (
                <PanelLeftOpen size={11} />
              ) : (
                <PanelLeftClose size={11} />
              )}
              <span>{leftPanelCollapsed ? "展开参数栏" : "扩大舞台"}</span>
            </button>

            <button
              type="button"
              onClick={() => {
                setAllWorksView("time");
                setAllWorksProjectId(null);
                setAllWorksDrawerOpen(true);
              }}
              className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full border z-pill-info text-[11px] font-mono-num cursor-pointer hover:opacity-90"
              title="打开全部作品与按工程合集抽屉"
            >
              <Database size={11} />
              <span>
                {hydratedIdb
                  ? `持久化画廊 ${results.length} 项`
                  : "读取画廊中..."}
              </span>
            </button>
          </div>
        </div>

        {error && (
          <div className="shrink-0">
            <NoticeBanner type="error" text={error} onClose={() => setError(null)} />
          </div>
        )}
        {notice && (
          <div className="shrink-0">
            <NoticeBanner
              type={notice.type}
              text={notice.text}
              onClose={() => setNotice(null)}
            />
          </div>
        )}

        {/* Main Stage */}
        <StudioStage
          prompt={stageHeaderPrompt}
          metaSummary={stageHeaderMeta}
          headerPrefix={
            activeCollectionEntry ? (
              <span className="px-2 py-0.5 rounded-full border p-badge-indigo text-[10px] font-semibold">
                合集
              </span>
            ) : pinnedBatch && pinnedBatch.source !== "image_studio" ? (
              <span className="px-2 py-0.5 rounded-full border z-border z-canvas text-[10px] z-text-muted">
                {GALLERY_SOURCE_LABELS[pinnedBatch.source] || pinnedBatch.source}
              </span>
            ) : undefined
          }
          headerRightExtra={
            activeStageItem && !isViewingGenerating && !activeCollectionEntry ? (
              <button
                type="button"
                onClick={() => void handleToggleWorkFavorite(activeStageItem)}
                className={`p-1 rounded-lg border z-border cursor-pointer transition-colors ${
                  activeStageItem.isFavorite
                    ? "text-amber-500 border-amber-400/40 bg-amber-400/10"
                    : "z-surface z-ghost-btn z-text-muted"
                }`}
                title={activeStageItem.isFavorite ? "取消收藏当前作品" : "标星收藏当前作品"}
              >
                <Star
                  size={13}
                  className={activeStageItem.isFavorite ? "fill-amber-400" : ""}
                />
              </button>
            ) : undefined
          }
          isGenerating={isViewingGenerating}
          generatingAspectRatio={resolveAspectRatioCss(generatingMeta?.size || size)}
          generatingElapsedSec={generatingElapsedSec}
          stretchBody={Boolean(activeCollectionEntry)}
          viewportClassName={activeCollectionEntry ? "p-3" : "p-2 sm:p-2.5"}
          emptyState={
            !isViewingGenerating && !activeCollectionEntry && !activeStageBatch ? (
              <div className="flex flex-col items-center justify-center p-6 text-center gap-3 max-w-md">
                <div className="w-12 h-12 rounded-2xl z-muted border z-border flex items-center justify-center z-text-muted">
                  <ImageIcon size={22} />
                </div>
                <div className="text-sm font-semibold">图像工坊舞台准备就绪</div>
                <div className="z-text-muted leading-relaxed">
                  在左侧输入 Prompt 开始创作，或打开「找灵感 ✦」从提示词广场一键做同款；每次生成的批次将聚焦在当前舞台，历史自动沉淀到下方胶片条。
                </div>
                <button
                  type="button"
                  onClick={() => setPlazaDrawerOpen(true)}
                  className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-xl p-seg-active font-medium cursor-pointer mt-1"
                >
                  <Flame size={13} />
                  <span>打开提示词广场找灵感</span>
                </button>
              </div>
            ) : undefined
          }
          primaryActions={stagePrimaryActions}
          moreMenuItems={stageMoreItems}
          footerExtra={
            derivedFromParentItem &&
            activeStageItem &&
            !isViewingGenerating &&
            !activeCollectionEntry ? (
              <button
                type="button"
                onClick={() =>
                  setComparePair({
                    prev: derivedFromParentItem,
                    curr: activeStageItem,
                  })
                }
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border z-border z-surface z-ghost-btn text-xs font-medium cursor-pointer"
                title="并排对比参考原图与当前编辑结果"
              >
                <GitCompare size={13} />
                <span>对比原图</span>
              </button>
            ) : undefined
          }
          detailsOpen={detailsOpen && Boolean(activeStageItem) && !activeCollectionEntry && !isViewingGenerating}
          onToggleDetails={
            activeStageItem && !activeCollectionEntry && !isViewingGenerating
              ? () => setDetailsOpen((prev) => !prev)
              : undefined
          }
          detailsContent={
            activeStageItem ? (
              <StudioDetailsLineage
                open={detailsOpen}
                metadata={stageDetailsMetadata}
                workKind="image"
                workId={activeStageItem.id}
                currentLabel="本作品"
                currentThumbUrl={activeStageItem.url}
                fallbackProjectId={activeStageItem.projectId}
                fallbackProjectTitle={activeStageItem.projectTitle}
                fallbackRoleName={activeStageItem.roleName}
                fallbackShotIndex={activeStageItem.shotIndex}
                onOpenProject={(pid) => handleOpenProjectInDrawer(pid)}
                onSelectNode={handleOpenLineageOrDrawerNode}
              />
            ) : undefined
          }
        >
          {activeCollectionEntry ? (
            <div className="w-full space-y-2.5">
              {collectionRows.map((row) => (
                <div
                  key={row.rowKey}
                  className="rounded-xl border z-border z-canvas/60 p-3 space-y-2"
                >
                  <div className="flex items-center justify-between gap-2 text-[11px] z-text-muted">
                    <span className="font-medium z-text-sec">{row.label}</span>
                    <span className="font-mono-num">本工坊 {row.items.length} 张</span>
                  </div>
                  <div className="flex items-center gap-2 overflow-x-auto pb-1">
                    {row.items.map(({ item, batchId, tagLabel }) => (
                      <button
                        key={item.id}
                        type="button"
                        onClick={() => {
                          focusWorkOnStage({ workId: item.id, batchId });
                        }}
                        title={item.revisedPrompt || item.prompt}
                        className="relative shrink-0 w-24 h-24 sm:w-28 sm:h-28 rounded-lg overflow-hidden border z-border hover:border-indigo-500 cursor-pointer group z-muted"
                      >
                        <img
                          src={toThumbImageUrl(item.url, 320)}
                          alt={item.prompt}
                          loading="lazy"
                          decoding="async"
                          className="w-full h-full object-cover transition-transform duration-200 group-hover:scale-105"
                        />
                        <span className="absolute left-1 bottom-1 px-1 py-0.25 rounded bg-black/65 text-white text-[9px] leading-tight">
                          {tagLabel}
                        </span>
                      </button>
                    ))}
                  </div>
                </div>
              ))}
            </div>
          ) : activeStageBatch ? (
            <StudioImageStageGrid
              items={activeStageBatch.items}
              selectedIndex={safeSelectedImageIdx}
              onSelectIndex={setSelectedImageIdx}
              onOpenLightbox={(item) => setLightboxItem(item)}
              onImageDimensionsMeasured={(item, dims) => {
                setLoadedImageMeta((prev) => {
                  if (
                    prev &&
                    prev.id === item.id &&
                    prev.url === item.url &&
                    prev.width === dims.width &&
                    prev.height === dims.height
                  ) {
                    return prev;
                  }
                  return {
                    id: item.id,
                    url: item.url,
                    width: dims.width,
                    height: dims.height,
                  };
                });
              }}
            />
          ) : null}
        </StudioStage>

        {/* Bottom Horizontal Filmstrip */}
        <StudioFilmstrip
          title="最近作品 · 本工坊"
          batchCountLabel={
            studioImageBatches.length > 0
              ? `${Math.min(filmstripEntries.length, 30)} 项 · 共 ${studioImageBatches.length} 批`
              : undefined
          }
          inProgressItems={
            loading
              ? [
                  {
                    id: GENERATING_STAGE_ID,
                    label: `${Math.max(1, Math.round(generatingElapsedSec))}s`,
                    title: generatingMeta?.prompt || "正在生成图像",
                    aspect: "square",
                  },
                ]
              : []
          }
          items={filmstripTiles}
          selectedId={filmstripSelectedId}
          onSelect={handleSelectFilmstripId}
          onOpenAllWorks={() => {
            setAllWorksView("time");
            setAllWorksProjectId(null);
            setAllWorksDrawerOpen(true);
          }}
          allWorksCount={results.length}
          keyboardEnabled={filmstripKeyboardEnabled}
          emptyHint="生成的本工坊图片将按批次出现在这里；点击右侧「全部作品 →」查看全量历史与工程合集"
        />
      </div>

      {/* Left Slide-Over Prompt Plaza Drawer (「找灵感 ✦」) */}
      {plazaDrawerOpen && (
        <div
          className="fixed inset-0 z-40 bg-black/45 backdrop-blur-[1px] flex justify-start"
          onClick={() => setPlazaDrawerOpen(false)}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label="提示词广场"
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-[680px] h-full p-surface border-r z-border shadow-2xl flex flex-col overflow-hidden text-xs"
          >
            <div className="px-4 py-3 border-b z-border flex flex-wrap items-center justify-between gap-2 shrink-0">
              <div className="flex items-center gap-2 min-w-0">
                <Flame size={15} className="text-indigo-500 shrink-0" />
                <h3 className="text-sm font-semibold">提示词广场</h3>
                <span className="font-mono-num text-[11px] z-text-muted">
                  ({plazaItems.length})
                </span>
              </div>

              <div className="flex items-center gap-2">
                {syncStatus && (syncStatus.active_sources?.length ?? 0) > 0 && (
                  <span
                    className="hidden sm:inline-flex items-center gap-1 px-2 py-0.5 rounded-full border z-pill-info font-mono-num text-[11px]"
                    title={`已激活拉取源：${syncStatus.active_sources?.join("、")}`}
                  >
                    已接入 {syncStatus.active_sources?.length} 源
                  </span>
                )}
                <span className="hidden md:inline z-text-muted font-mono-num text-[11px]">
                  同步：{formatSyncTimestamp(syncStatus?.last_synced_at)}
                </span>
                <button
                  type="button"
                  onClick={handleSyncPlaza}
                  disabled={plazaSyncing}
                  className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border z-border z-canvas z-ghost-btn font-medium cursor-pointer disabled:opacity-60"
                >
                  <RefreshCw size={12} className={plazaSyncing ? "animate-spin" : ""} />
                  <span>{plazaSyncing ? "采集中..." : "同步热榜"}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setPlazaDrawerOpen(false)}
                  className="p-1.5 rounded-lg border z-border z-canvas z-ghost-btn cursor-pointer"
                  aria-label="关闭提示词广场"
                >
                  <X size={14} />
                </button>
              </div>
            </div>

            <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-3">
              {/* Category & Source Filters */}
              <div className="p-card rounded-xl p-3 space-y-2.5">
                <div className="flex flex-wrap items-center gap-1.5">
                  {PLAZA_CATEGORIES.map((cat) => {
                    const active = plazaCategory === cat;
                    const count =
                      cat === "全部"
                        ? plazaCategories["all"] ?? plazaItems.length
                        : cat === "⭐ 我的收藏"
                          ? favoriteIds.length
                          : plazaCategories[cat] ?? 0;
                    return (
                      <button
                        key={cat}
                        type="button"
                        onClick={() => setPlazaCategory(cat)}
                        className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-full border cursor-pointer transition-all text-[11px] ${
                          active
                            ? "p-chip-active font-medium"
                            : "z-border z-canvas z-text-sec z-ghost-btn"
                        }`}
                      >
                        <span>{cat}</span>
                        <span className="font-mono-num opacity-75">{count}</span>
                      </button>
                    );
                  })}
                </div>

                <div className="flex flex-wrap items-center gap-1.5 pt-2 border-t z-border">
                  <span className="z-text-muted text-[11px] mr-0.5">拉取源:</span>
                  {SOURCE_OPTIONS.map((opt) => {
                    const active = plazaSource === opt.value;
                    const count =
                      opt.value === "all"
                        ? plazaSources["all"] ??
                          syncStatus?.total_count ??
                          plazaItems.length
                        : plazaSources[opt.value] ?? 0;
                    return (
                      <button
                        key={opt.value}
                        type="button"
                        onClick={() => setPlazaSource(opt.value)}
                        className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full border text-[11px] cursor-pointer transition-all ${
                          active
                            ? "p-chip-active font-medium"
                            : "z-border z-canvas z-text-sec z-ghost-btn"
                        } ${!active && opt.value !== "all" && count === 0 ? "opacity-60" : ""}`}
                      >
                        <span>{opt.label}</span>
                        <span className="font-mono-num opacity-75">{count}</span>
                      </button>
                    );
                  })}
                </div>

                <div className="flex flex-wrap items-center gap-2 pt-2 border-t z-border">
                  <div className="relative flex-1 min-w-[160px]">
                    <Search
                      size={13}
                      className="absolute left-2.5 top-1/2 -translate-y-1/2 z-text-muted pointer-events-none"
                    />
                    <input
                      type="text"
                      value={plazaQuery}
                      onChange={(e) => setPlazaQuery(e.target.value)}
                      placeholder="搜索主题、材质、风格关键词..."
                      className="w-full pl-8 pr-3 py-1.5 rounded-lg p-input"
                    />
                  </div>

                  <div className="p-surface p-0.5 rounded-xl inline-flex items-center gap-0.5">
                    <button
                      type="button"
                      onClick={() => setPlazaSort("popular")}
                      className={`px-2.5 py-1 rounded-lg cursor-pointer transition-all ${
                        plazaSort === "popular"
                          ? "p-seg-active font-medium"
                          : "z-text-muted z-ghost-btn"
                      }`}
                    >
                      热门度
                    </button>
                    <button
                      type="button"
                      onClick={() => setPlazaSort("latest")}
                      className={`px-2.5 py-1 rounded-lg cursor-pointer transition-all ${
                        plazaSort === "latest"
                          ? "p-seg-active font-medium"
                          : "z-text-muted z-ghost-btn"
                      }`}
                    >
                      最新
                    </button>
                  </div>
                </div>
              </div>

              {plazaLoading && plazaItems.length === 0 ? (
                <div className="p-card rounded-xl p-10 flex flex-col items-center justify-center gap-2 z-text-muted">
                  <Loader2 size={20} className="animate-spin" />
                  <span>正在加载热门提示词广场...</span>
                </div>
              ) : filteredPlazaItems.length === 0 ? (
                <div className="p-card rounded-xl p-10 flex flex-col items-center justify-center text-center gap-2">
                  <Star size={20} className="z-text-muted" />
                  <div className="text-sm font-semibold">暂无匹配的提示词</div>
                  <div className="z-text-muted max-w-md">
                    {plazaCategory === "⭐ 我的收藏"
                      ? "还没有收藏过提示词卡片，点击卡片右上角星标即可收藏到这里。"
                      : "尝试更换搜索关键词或切换分类筛选，也可以点击右上角「同步热榜」采集更多社区灵感。"}
                  </div>
                </div>
              ) : (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  {filteredPlazaItems.map((item) => (
                    <PlazaPromptCard
                      key={item.id}
                      item={item}
                      isFavorite={favoriteIds.includes(item.id)}
                      onToggleFavorite={handleToggleFavorite}
                      onApply={handleApplyCard}
                      onQuickGenerate={handleQuickGenerate}
                    />
                  ))}
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      {/* Right Slide-Over All Works & Project Lineage Drawer */}
      {allWorksDrawerOpen && (
        <Suspense fallback={null}>
          <StudioAllWorksDrawer
            open={allWorksDrawerOpen}
            onClose={() => setAllWorksDrawerOpen(false)}
            title="全部作品"
            viewMode={allWorksView}
            onViewModeChange={setAllWorksView}
            selectedProjectId={allWorksProjectId}
            onSelectedProjectIdChange={setAllWorksProjectId}
            headerActions={
              allWorksView === "time" && results.length > 0 ? (
                <button
                  type="button"
                  onClick={() => void handleClearGallery()}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-canvas z-ghost-btn text-[11px] cursor-pointer"
                  style={{ color: "var(--pill-danger-text)" }}
                  title="清空全部持久化画廊作品"
                >
                  <Trash2 size={11} />
                  <span>清空画廊</span>
                </button>
              ) : undefined
            }
            renderTimeView={renderAllWorksTimeView}
            onOpenWorkInStudio={handleOpenLineageOrDrawerNode}
          />
        </Suspense>
      )}

      {/* Split Metadata Lightbox Modal */}
      {lightboxItem && (
        <div
          role="dialog"
          aria-modal="true"
          aria-label="放大检视原图"
          className="fixed inset-0 z-50 bg-black/75 backdrop-blur-sm flex items-center justify-center p-2 sm:p-4"
          onClick={() => setLightboxItem(null)}
        >
          <div
            className="p-surface z-text rounded-2xl max-w-[1440px] w-[96vw] max-h-[92vh] md:h-[92vh] overflow-y-auto md:overflow-hidden shadow-2xl grid grid-cols-1 md:grid-cols-[1fr_320px] lg:grid-cols-[1fr_350px]"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="studio-grid-bg relative min-w-0 min-h-[260px] max-h-[54vh] md:max-h-none md:h-full overflow-auto p-2.5 sm:p-4 flex items-center justify-center">
              <div className="absolute top-3 left-3 z-10 flex items-center gap-1.5">
                <button
                  type="button"
                  onClick={() =>
                    setLightboxZoom((z) => (z === "fit" ? "actual" : "fit"))
                  }
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-black/65 hover:bg-black/80 text-white text-[11px] font-medium backdrop-blur-xs cursor-pointer transition"
                  title={
                    lightboxZoom === "fit"
                      ? "切换至 1:1 原始像素尺寸"
                      : "切换至适应窗口"
                  }
                >
                  {lightboxZoom === "fit" ? (
                    <>
                      <ZoomIn size={12} />
                      <span>1:1 原图</span>
                    </>
                  ) : (
                    <>
                      <ZoomOut size={12} />
                      <span>适应窗口</span>
                    </>
                  )}
                </button>
                <a
                  href={lightboxItem.url}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-black/65 hover:bg-black/80 text-white text-[11px] font-medium backdrop-blur-xs transition"
                  title="在新标签页打开原图"
                >
                  <ExternalLink size={12} />
                  <span>新标签打开</span>
                </a>
              </div>
              {activeStageBatch &&
                activeStageBatch.items.length > 1 &&
                (() => {
                  const batchIdx = activeStageBatch.items.findIndex(
                    (it) => it.id === lightboxItem.id
                  );
                  if (batchIdx === -1) return null;
                  const total = activeStageBatch.items.length;
                  const stepLightbox = (delta: number) => {
                    const nextIdx = (batchIdx + delta + total) % total;
                    setSelectedImageIdx(nextIdx);
                    setLightboxItem(activeStageBatch.items[nextIdx]);
                  };
                  return (
                    <>
                      <button
                        type="button"
                        onClick={() => stepLightbox(-1)}
                        className="absolute left-3 top-1/2 -translate-y-1/2 z-10 p-2 rounded-full bg-black/60 hover:bg-black/80 text-white backdrop-blur-xs cursor-pointer transition"
                        title="上一张 (←)"
                        aria-label="上一张"
                      >
                        <ChevronLeft size={16} />
                      </button>
                      <button
                        type="button"
                        onClick={() => stepLightbox(1)}
                        className="absolute right-3 top-1/2 -translate-y-1/2 z-10 p-2 rounded-full bg-black/60 hover:bg-black/80 text-white backdrop-blur-xs cursor-pointer transition"
                        title="下一张 (→)"
                        aria-label="下一张"
                      >
                        <ChevronRight size={16} />
                      </button>
                      <span className="absolute bottom-3 left-1/2 -translate-x-1/2 z-10 px-2.5 py-0.5 rounded-full bg-black/65 text-white text-[11px] font-mono-num backdrop-blur-xs">
                        {batchIdx + 1} / {total}
                      </span>
                    </>
                  );
                })()}
              <img
                src={lightboxItem.url}
                alt={lightboxItem.prompt}
                onLoad={(e) => {
                  const img = e.currentTarget;
                  if (img.naturalWidth > 0 && img.naturalHeight > 0) {
                    setLightboxNaturalSize({
                      width: img.naturalWidth,
                      height: img.naturalHeight,
                    });
                  }
                }}
                onClick={() =>
                  setLightboxZoom((z) => (z === "fit" ? "actual" : "fit"))
                }
                className={
                  lightboxZoom === "actual"
                    ? "max-w-none w-auto h-auto rounded-xl border z-border cursor-zoom-out m-auto"
                    : "max-w-full max-h-full w-auto h-auto object-contain rounded-xl border z-border cursor-zoom-in"
                }
              />
            </div>

            <div className="p-4 sm:p-5 flex flex-col justify-between gap-4 border-t md:border-t-0 md:border-l z-border text-xs md:h-full md:overflow-y-auto">
              <div className="space-y-4">
                <div className="flex items-start justify-between gap-2 pb-3 border-b z-border">
                  <div>
                    <div className="font-mono-num uppercase tracking-wider z-text-muted">
                      产物详情 · {lightboxItem.id}
                    </div>
                    <h3 className="text-sm font-semibold font-mono-num mt-0.5">
                      {lightboxItem.model}
                    </h3>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => handleToggleWorkFavorite(lightboxItem)}
                      className={`p-1.5 rounded-lg border z-border cursor-pointer transition ${
                        lightboxItem.isFavorite
                          ? "text-amber-400 border-amber-400/40 bg-amber-400/10"
                          : "z-ghost-btn"
                      }`}
                      title={lightboxItem.isFavorite ? "取消收藏" : "标星收藏"}
                    >
                      <Star
                        size={14}
                        className={lightboxItem.isFavorite ? "fill-amber-400" : ""}
                      />
                    </button>
                    <button
                      type="button"
                      onClick={() => setLightboxItem(null)}
                      className="p-1 rounded-lg border z-border z-ghost-btn cursor-pointer"
                      aria-label="关闭大图检视"
                    >
                      <X size={14} />
                    </button>
                  </div>
                </div>

                <div className="space-y-1.5">
                  <div className="z-text-muted font-medium">Prompt 提示词</div>
                  <div
                    className="p-3 rounded-xl z-text-sec leading-relaxed max-h-40 overflow-y-auto"
                    style={{
                      background: "var(--bg-input)",
                      border: "1px solid var(--hairline)",
                    }}
                  >
                    {lightboxItem.revisedPrompt || lightboxItem.prompt}
                  </div>
                </div>

                <div className="grid grid-cols-2 gap-2.5">
                  <div
                    className="p-2.5 rounded-xl"
                    style={{
                      background: "var(--bg-input)",
                      border: "1px solid var(--hairline)",
                    }}
                  >
                    <div className="z-text-muted">画幅分辨率</div>
                    <div className="font-mono-num font-semibold mt-0.5">
                      {lightboxNaturalSize
                        ? `${lightboxNaturalSize.width}×${lightboxNaturalSize.height}`
                        : lightboxItem.size.replace("x", "×")}
                    </div>
                  </div>
                  <div
                    className="p-2.5 rounded-xl"
                    style={{
                      background: "var(--bg-input)",
                      border: "1px solid var(--hairline)",
                    }}
                  >
                    <div className="z-text-muted">耗时 / 生成时间</div>
                    <div className="font-mono-num font-semibold mt-0.5">
                      {lightboxItem.latencyMs
                        ? `${(lightboxItem.latencyMs / 1000).toFixed(2)}s · `
                        : ""}
                      {lightboxItem.createdAt}
                    </div>
                  </div>
                </div>

                <div className="space-y-2.5 border-t z-border pt-3">
                  <div className="font-medium">作品归类</div>
                  <label className="block space-y-1">
                    <span className="z-text-muted">用途分类</span>
                    <select
                      value={metadataCategoryDraft}
                      onChange={(e) => setMetadataCategoryDraft(e.target.value)}
                      className="w-full p-input rounded-md px-2 py-1.5"
                    >
                      {GALLERY_CATEGORIES.filter((category) => category.value !== "all").map(
                        (category) => (
                          <option key={category.value} value={category.value}>
                            {category.label}
                          </option>
                        )
                      )}
                    </select>
                  </label>
                  <label className="block space-y-1">
                    <span className="z-text-muted">标签</span>
                    <input
                      value={metadataTagsDraft}
                      onChange={(e) => setMetadataTagsDraft(e.target.value)}
                      placeholder="用逗号分隔，例如：女主, 定妆, 古装"
                      className="w-full p-input rounded-md px-2 py-1.5"
                    />
                  </label>
                  {(lightboxItem.projectTitle ||
                    lightboxItem.roleName ||
                    lightboxItem.source) && (
                    <div className="grid grid-cols-2 gap-x-3 gap-y-1 text-[11px] z-text-muted">
                      <span>来源</span>
                      <span className="text-right">
                        {GALLERY_SOURCE_LABELS[lightboxItem.source || ""] ||
                          lightboxItem.source ||
                          "图像工坊"}
                      </span>
                      {lightboxItem.projectTitle && (
                        <>
                          <span>短剧工程</span>
                          <span
                            className="text-right truncate"
                            title={lightboxItem.projectTitle}
                          >
                            {lightboxItem.projectTitle}
                          </span>
                        </>
                      )}
                      {lightboxItem.roleName && (
                        <>
                          <span>角色 / 镜头</span>
                          <span
                            className="text-right truncate"
                            title={lightboxItem.roleName}
                          >
                            {lightboxItem.roleName}
                            {lightboxItem.shotIndex ? ` / #${lightboxItem.shotIndex}` : ""}
                          </span>
                        </>
                      )}
                    </div>
                  )}
                  <button
                    type="button"
                    onClick={() =>
                      void handleUpdateGalleryMetadata(lightboxItem, {
                        category: metadataCategoryDraft,
                        tags: metadataTagsDraft
                          .split(/[,，\n]/)
                          .map((tag) => tag.trim())
                          .filter(Boolean),
                      })
                    }
                    className="w-full inline-flex items-center justify-center gap-1.5 py-2 rounded-lg z-primary-btn font-medium cursor-pointer"
                  >
                    <Check size={13} />
                    <span>保存归类与标签</span>
                  </button>
                </div>
              </div>

              <div className="flex flex-wrap items-center gap-2 pt-3 border-t z-border">
                <button
                  type="button"
                  onClick={() => handleRemix(lightboxItem)}
                  className="flex-1 inline-flex items-center justify-center gap-1.5 py-2.5 px-3 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer"
                >
                  <Repeat2 size={13} />
                  <span>复用参数 Remix</span>
                </button>
                <button
                  type="button"
                  onClick={() => void handleSendToChatRemix(lightboxItem)}
                  className="flex-1 inline-flex items-center justify-center gap-1.5 py-2.5 px-3 rounded-xl border border-indigo-500/30 bg-indigo-500/10 text-indigo-600 dark:text-indigo-400 hover:bg-indigo-500/20 font-medium cursor-pointer transition"
                >
                  <MessageSquarePlus size={13} />
                  <span>加入 Chat Remix</span>
                </button>
                <button
                  type="button"
                  onClick={() => void handleSendToDramaCanvas(lightboxItem, "character")}
                  className="flex-1 inline-flex items-center justify-center gap-1.5 py-2.5 px-3 rounded-xl border border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400 hover:bg-amber-500/20 font-medium cursor-pointer transition"
                >
                  <Clapperboard size={13} />
                  <span>送入短剧画布</span>
                </button>
                <a
                  href={lightboxItem.url}
                  download={`${lightboxItem.id}.png`}
                  target="_blank"
                  rel="noreferrer"
                  className="w-full inline-flex items-center justify-center gap-1.5 py-2.5 rounded-xl z-primary-btn font-medium"
                >
                  <Download size={13} />
                  <span>下载 PNG 原图</span>
                </a>
              </div>
            </div>
          </div>
        </div>
      )}

      {/* Side-by-Side Reference vs Edited Comparison Modal */}
      {comparePair && (
        <div
          role="dialog"
          aria-modal="true"
          aria-label="参考原图与编辑结果对比"
          className="fixed inset-0 z-50 bg-black/75 backdrop-blur-sm flex items-center justify-center p-2 sm:p-4"
          onClick={() => setComparePair(null)}
        >
          <div
            className="p-card rounded-2xl border z-border shadow-2xl max-w-6xl w-[95vw] max-h-[92vh] flex flex-col overflow-hidden"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="px-5 py-3 border-b z-border flex items-center justify-between shrink-0">
              <div className="flex items-center gap-2">
                <GitCompare className="w-4 h-4 text-indigo-500" />
                <h3 className="text-sm font-semibold z-text">
                  参考原图与当前生成双屏对比
                </h3>
              </div>
              <button
                type="button"
                onClick={() => setComparePair(null)}
                className="p-1.5 rounded-lg z-ghost-btn z-text-muted hover:z-text cursor-pointer"
                aria-label="关闭对比弹窗"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="p-4 sm:p-5 grid grid-cols-1 md:grid-cols-2 gap-4 overflow-y-auto flex-1 min-h-0">
              <div className="space-y-2 rounded-xl border z-border p-3 z-canvas/40 flex flex-col">
                <div className="flex items-center justify-between text-xs">
                  <span className="font-semibold z-text">参考原图</span>
                  <span className="font-mono-num text-[11px] z-text-muted">
                    {comparePair.prev.model} · {comparePair.prev.size.replace("x", "×")}
                  </span>
                </div>
                <div className="flex-1 min-h-[200px] flex items-center justify-center rounded-lg overflow-hidden z-muted border z-border">
                  <img
                    src={comparePair.prev.url}
                    alt={comparePair.prev.prompt}
                    style={{
                      aspectRatio: resolveImageAspectRatioCss(comparePair.prev),
                    }}
                    className="w-full max-h-[54vh] object-contain"
                  />
                </div>
                <p className="text-xs z-text-sec leading-relaxed line-clamp-3">
                  {comparePair.prev.revisedPrompt || comparePair.prev.prompt}
                </p>
              </div>
              <div className="space-y-2 rounded-xl border border-indigo-500/40 p-3 bg-indigo-500/[0.03] flex flex-col">
                <div className="flex items-center justify-between text-xs">
                  <span className="font-semibold text-indigo-600 dark:text-indigo-400">
                    当前结果（派生）
                  </span>
                  <span className="font-mono-num text-[11px] z-text-muted">
                    {comparePair.curr.model} · {comparePair.curr.size.replace("x", "×")}
                  </span>
                </div>
                <div className="flex-1 min-h-[200px] flex items-center justify-center rounded-lg overflow-hidden z-muted border z-border">
                  <img
                    src={comparePair.curr.url}
                    alt={comparePair.curr.prompt}
                    style={{
                      aspectRatio: resolveImageAspectRatioCss(comparePair.curr),
                    }}
                    className="w-full max-h-[54vh] object-contain"
                  />
                </div>
                <p className="text-xs z-text leading-relaxed line-clamp-3">
                  {comparePair.curr.revisedPrompt || comparePair.curr.prompt}
                </p>
              </div>
            </div>
            <div className="px-5 py-3 border-t z-border flex items-center justify-end gap-2 shrink-0">
              <button
                type="button"
                onClick={() => {
                  const curr = comparePair.curr;
                  setComparePair(null);
                  void handleUseAsReference(curr);
                }}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg p-seg-active text-xs font-semibold cursor-pointer"
              >
                <Layers className="w-3.5 h-3.5" />
                <span>基于当前结果继续编辑</span>
              </button>
            </div>
          </div>
        </div>
      )}

      {cloudKeyModalOpen && (
        <Suspense fallback={null}>
          <CloudKeyConfigModal
            open={cloudKeyModalOpen}
            onClose={() => setCloudKeyModalOpen(false)}
            initialProvider="siliconflow"
            allowedProviders={["siliconflow", "dashscope", "jimeng"]}
            title="配置云端生图模型 API Key（纯云端无显卡部署）"
            onSaved={(_prov, msg) => {
              setNotice({ type: "success", text: msg });
            }}
          />
        </Suspense>
      )}

      {vaultPickerOpen && (
        <Suspense fallback={null}>
          <AssetVaultPickerModal
            open={vaultPickerOpen}
            onClose={() => setVaultPickerOpen(false)}
            onSelect={(asset) => void applyUserAssetToImageStudio(asset)}
            allowedTypes={["prompt", "image", "character", "text"]}
            title="从资产库引用提示词或参考图"
          />
        </Suspense>
      )}
    </div>
  );
};
