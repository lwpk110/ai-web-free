import { guessProviderForModel, isChatGPTModelId } from "./imageChannelModels.ts";

export { guessProviderForModel };

export type ModelCategory = "chat" | "image" | "audio" | "video";

export interface CatalogModel {
  id: string;
  category: ModelCategory;
  source: "upstream" | "builtin" | "custom";
  provider?: string;
  subtitle: string;
  tag: string;
}

export interface ProviderModelCatalog {
  providerId: string;
  providerName: string;
  status?: string;
  available?: boolean;
  activeAccounts?: number;
  imageCapable?: number;
  videoCapable?: number;
  unavailableReason?: string;
  imageUnavailableReason?: string;
  models: string[];
  chatModels: string[];
  imageModels: string[];
  audioModels: string[];
  videoModels: string[];
  updatedAt?: string;
}

export interface ModelsCatalogState {
  models: string[];
  catalog: CatalogModel[];
  chatModels: CatalogModel[];
  imageModels: CatalogModel[];
  audioModels: CatalogModel[];
  videoModels: CatalogModel[];
  providers: Record<string, ProviderModelCatalog>;
  customModels: string[];
  source: "live" | "cache" | "fallback" | "static";
  cachedAt: string;
  warning: string | null;
  loading: boolean;
  error: string | null;
}

export interface ProviderDescriptorInput {
  id: string;
  name?: string;
  status?: string;
  capabilities?: string[];
  supported_capabilities?: string[];
  featured_models?: string[];
  image_models?: string[];
  stats?: {
    active?: number;
    total?: number;
    image_limited?: number;
  };
  available?: boolean;
  chat_capable?: number;
  image_capable?: number;
  video_capable?: number;
  unavailable_reason?: string;
  image_unavailable_reason?: string;
}

export interface ModelsCatalogResponseInput {
  source?: "live" | "cache" | "fallback" | string;
  cached_at?: string;
  warning?: string;
  data?: Array<{ id?: string; source?: string }>;
}

// 纯展示元数据字典：仅用于为真实可用模型补充中文说明与标签，绝不用于凭空生成模型列表。
export const BUILTIN_MODEL_META: Record<
  string,
  { category: ModelCategory; subtitle: string; tag: string; provider?: string }
> = {
  // --- 图像模型 ---
  "gpt-image-2.5": {
    category: "image",
    subtitle: "标准平衡文生图 / 参考编辑",
    tag: "标准",
    provider: "chatgpt",
  },
  "gpt-image-2.5-sunburst": {
    category: "image",
    subtitle: "高细节建筑、光影与摄影精绘",
    tag: "精绘",
    provider: "chatgpt",
  },
  "gpt-image-2.5-flare": {
    category: "image",
    subtitle: "极速低延迟出图，适合快速草稿",
    tag: "极速",
    provider: "chatgpt",
  },
  "gpt-image-2.6": {
    category: "image",
    subtitle: "最新预览图像档位",
    tag: "预览",
    provider: "chatgpt",
  },
  "gpt-image-2": {
    category: "image",
    subtitle: "GPT-Image v2 兼容映射",
    tag: "兼容",
    provider: "chatgpt",
  },
  "gpt-image-1": {
    category: "image",
    subtitle: "OpenAI 标准文生图兼容别名",
    tag: "兼容",
    provider: "chatgpt",
  },
  "dall-e-3": {
    category: "image",
    subtitle: "OpenAI 标准兼容自动映射",
    tag: "兼容",
    provider: "chatgpt",
  },
  "grok-2-image": {
    category: "image",
    subtitle: "xAI Aurora 原生文生图",
    tag: "生图",
    provider: "grok",
  },
  "flux-schnell": {
    category: "image",
    subtitle: "硅基流动 FLUX.1 极速生图",
    tag: "生图",
    provider: "siliconflow",
  },
  "black-forest-labs/flux.1-schnell": {
    category: "image",
    subtitle: "硅基流动 FLUX.1-schnell 原生生图",
    tag: "生图",
    provider: "siliconflow",
  },
  "wanx-v1": {
    category: "image",
    subtitle: "阿里云百炼通义万相文生图",
    tag: "生图",
    provider: "dashscope",
  },
  "jimeng-4.5": {
    category: "image",
    subtitle: "字节即梦 4.5 电影级质感生图",
    tag: "生图",
    provider: "jimeng",
  },
  "jimeng-3.0": {
    category: "image",
    subtitle: "字节即梦 3.0 均衡文生图",
    tag: "生图",
    provider: "jimeng",
  },

  // --- 视频模型 ---
  "thudm/cogvideox-5b": {
    category: "video",
    subtitle: "硅基流动 CogVideoX-5B 商业级视频生成",
    tag: "视频",
    provider: "siliconflow",
  },
  "thudm/cogvideox-2b": {
    category: "video",
    subtitle: "硅基流动 CogVideoX-2B 极速视频生成",
    tag: "视频",
    provider: "siliconflow",
  },
  "wan-video-v1": {
    category: "video",
    subtitle: "阿里云百炼通义万相 Wan2.1 视频生成",
    tag: "视频",
    provider: "dashscope",
  },
  "jimeng-video-2.0": {
    category: "video",
    subtitle: "字节即梦 2.0 电影级运镜视频",
    tag: "视频",
    provider: "jimeng",
  },
  "muse-video": {
    category: "video",
    subtitle: "Meta AI Muse 原生音画一体视频生成",
    tag: "视频",
    provider: "meta_muse",
  },
  "muse-talk": {
    category: "video",
    subtitle: "Meta MuseTalk 数字人口型同步视频",
    tag: "视频",
    provider: "meta_muse",
  },
  "meta-muse-1.0": {
    category: "video",
    subtitle: "Meta AI Muse 1.0 视频模型",
    tag: "视频",
    provider: "meta_muse",
  },
  "veo-3": {
    category: "video",
    subtitle: "Google Veo 3 旗舰视频生成",
    tag: "视频",
    provider: "gemini",
  },
  "veo-3-fast": {
    category: "video",
    subtitle: "Google Veo 3 Fast 极速视频生成",
    tag: "视频",
    provider: "gemini",
  },
  "veo-2": {
    category: "video",
    subtitle: "Google Veo 2 经典稳定视频生成",
    tag: "视频",
    provider: "gemini",
  },
  "veo-3-flow": {
    category: "video",
    subtitle: "Google Flow Veo 3 Labs 专线视频",
    tag: "视频",
    provider: "gemini",
  },
  "veo-2-flow": {
    category: "video",
    subtitle: "Google Flow Veo 2 Labs 专线视频",
    tag: "视频",
    provider: "gemini",
  },

  // --- 语音模型 ---
  "gpt-4o-mini-tts": {
    category: "audio",
    subtitle: "多音色高质量语音合成",
    tag: "语音",
    provider: "chatgpt",
  },
  "tts-1": {
    category: "audio",
    subtitle: "OpenAI TTS-1 语音合成别名",
    tag: "语音",
    provider: "chatgpt",
  },
  "tts-1-hd": {
    category: "audio",
    subtitle: "高精度 TTS-1-HD 合成别名",
    tag: "语音",
    provider: "chatgpt",
  },
  kokoro: {
    category: "audio",
    subtitle: "Kokoro 本地/自定义神经网络语音",
    tag: "语音",
    provider: "local_tts",
  },
  "gpt-4o-transcribe": {
    category: "audio",
    subtitle: "流式多语种语音识别",
    tag: "语音",
    provider: "chatgpt",
  },
  "whisper-1": {
    category: "audio",
    subtitle: "Whisper STT 语音转文字 / 翻译",
    tag: "语音",
    provider: "chatgpt",
  },
  "cosyvoice-v1": {
    category: "audio",
    subtitle: "CosyVoice 情感人声语音合成",
    tag: "语音",
    provider: "dashscope",
  },
  "cosyvoice-v3-flash": {
    category: "audio",
    subtitle: "CosyVoice v3 Flash 极速语音合成",
    tag: "语音",
    provider: "dashscope",
  },
  "funaudiollm/cosyvoice2-0.5b": {
    category: "audio",
    subtitle: "硅基流动 CosyVoice2-0.5B 情感语音",
    tag: "语音",
    provider: "siliconflow",
  },

  // --- 对话模型 (ChatGPT) ---
  "gpt-5-6": {
    category: "chat",
    subtitle: "默认旗舰对话与 Tool Calling",
    tag: "旗舰",
    provider: "chatgpt",
  },
  "gpt-5-3": {
    category: "chat",
    subtitle: "默认平衡对话模型",
    tag: "对话",
    provider: "chatgpt",
  },
  "gpt-5-3-instant": {
    category: "chat",
    subtitle: "低延迟即时对话",
    tag: "极速",
    provider: "chatgpt",
  },
  "gpt-5-6-mini": {
    category: "chat",
    subtitle: "轻量快速响应模型",
    tag: "轻量",
    provider: "chatgpt",
  },
  "gpt-5-mini": {
    category: "chat",
    subtitle: "经济轻量对话模型",
    tag: "轻量",
    provider: "chatgpt",
  },
  "gpt-6": {
    category: "chat",
    subtitle: "长程推理对话模型",
    tag: "推理",
    provider: "chatgpt",
  },
  "gpt-4o": {
    category: "chat",
    subtitle: "全能多模态对话兼容映射",
    tag: "对话",
    provider: "chatgpt",
  },
  "gpt-4o-mini": {
    category: "chat",
    subtitle: "高速兼容轻量映射",
    tag: "轻量",
    provider: "chatgpt",
  },
  research: {
    category: "chat",
    subtitle: "深度研究与综合分析",
    tag: "推理",
    provider: "chatgpt",
  },
  o1: {
    category: "chat",
    subtitle: "深度思考与复杂逻辑推理",
    tag: "推理",
    provider: "chatgpt",
  },
  "o3-mini": {
    category: "chat",
    subtitle: "极速高性价比推理模型",
    tag: "推理",
    provider: "chatgpt",
  },
  auto: {
    category: "chat",
    subtitle: "ChatGPT 上游自适应路由",
    tag: "自适应",
    provider: "chatgpt",
  },

  // --- 对话模型 (Grok) ---
  "grok-3": {
    category: "chat",
    subtitle: "xAI 旗舰长文本与高智能推理模型",
    tag: "旗舰",
    provider: "grok",
  },
  "grok-3-mini": {
    category: "chat",
    subtitle: "xAI 轻量快速思考对话模型",
    tag: "轻量",
    provider: "grok",
  },
  "grok-2": {
    category: "chat",
    subtitle: "xAI 均衡全能对话模型",
    tag: "对话",
    provider: "grok",
  },
  "grok-beta": {
    category: "chat",
    subtitle: "xAI 早期测试版模型",
    tag: "测试",
    provider: "grok",
  },

  // --- 其他扩展模型展示元信息 ---
  "qwen-plus": {
    category: "chat",
    subtitle: "阿里云百炼通义千问 Plus 对话模型",
    tag: "对话",
    provider: "dashscope",
  },
  "deepseek-ai/deepseek-r1-distill-qwen-7b": {
    category: "chat",
    subtitle: "硅基流动 DeepSeek-R1 蒸馏推理模型",
    tag: "推理",
    provider: "siliconflow",
  },
  "deepseek-chat": {
    category: "chat",
    subtitle: "DeepSeek-V3 高通用性对话",
    tag: "对话",
    provider: "deepseek",
  },
  "deepseek-reasoner": {
    category: "chat",
    subtitle: "DeepSeek-R1 深度长链推理",
    tag: "推理",
    provider: "deepseek",
  },
  "claude-3-7-sonnet": {
    category: "chat",
    subtitle: "Anthropic 混合推理旗舰",
    tag: "旗舰",
    provider: "claude",
  },
  "claude-3-5-sonnet": {
    category: "chat",
    subtitle: "Anthropic 高性能编码与综合模型",
    tag: "旗舰",
    provider: "claude",
  },
  "gemini-2.5-flash": {
    category: "chat",
    subtitle: "Google 极速低延迟多模态对话",
    tag: "极速",
    provider: "gemini",
  },
  "gemini-2.5-pro": {
    category: "chat",
    subtitle: "Google 旗舰深度长文本与推理",
    tag: "旗舰",
    provider: "gemini",
  },
  "gemini-3-flash": {
    category: "chat",
    subtitle: "Google Gemini 3 极速对话",
    tag: "极速",
    provider: "gemini",
  },
  "gemini-3-pro": {
    category: "chat",
    subtitle: "Google Gemini 3 旗舰推理",
    tag: "旗舰",
    provider: "gemini",
  },
  "gemini-2.5-flash-image": {
    category: "image",
    subtitle: "Google Nano Banana 快速生图与编辑",
    tag: "生图",
    provider: "gemini",
  },
  "gemini-3-pro-image": {
    category: "image",
    subtitle: "Google Nano Banana Pro 高精度生图与编辑",
    tag: "精绘",
    provider: "gemini",
  },
  "imagen-4": {
    category: "image",
    subtitle: "Google Imagen 4 高清图像生成",
    tag: "Imagen",
    provider: "gemini",
  },
  "imagen-3": {
    category: "image",
    subtitle: "Google Imagen 3 图像生成",
    tag: "Imagen",
    provider: "gemini",
  },
  "nano-banana": {
    category: "image",
    subtitle: "Google Gemini 原生图像编辑模型",
    tag: "生图",
    provider: "gemini",
  },
};

export function belongsToProviderCatalog(id: string, providerId: string): boolean {
  const clean = id.trim();
  if (!clean) return false;
  const lower = clean.toLowerCase();
  const known = BUILTIN_MODEL_META[lower] || BUILTIN_MODEL_META[clean];
  if (providerId === "chatgpt") {
    if (known?.provider && known.provider !== "chatgpt") return false;
    return isChatGPTModelId(clean);
  }
  return true;
}

export function classifyModel(
  id: string,
  explicitSource?: "upstream" | "builtin" | "custom",
  provider?: string
): CatalogModel {
  const lower = id.trim().toLowerCase();
  const providerLower = (provider || "").trim().toLowerCase();
  const known = BUILTIN_MODEL_META[lower] || BUILTIN_MODEL_META[id];

  let category: ModelCategory = known?.category || "chat";
  if (providerLower === "edge_tts" || providerLower === "jianying" || providerLower === "local_tts") {
    category = "audio";
  } else if (providerLower === "meta_muse") {
    category = "video";
  } else if (!known) {
    if (
      lower.startsWith("veo-") ||
      lower.includes("cogvideo") ||
      lower.includes("wan-video") ||
      lower.includes("jimeng-video") ||
      lower.includes("muse-video") ||
      lower.includes("muse-talk") ||
      lower.includes("meta-muse")
    ) {
      category = "video";
    } else if (
      lower.includes("image") ||
      lower.includes("imagen") ||
      lower.includes("nano-banana") ||
      lower.includes("dall-e") ||
      lower.includes("dalle") ||
      lower.includes("flux") ||
      lower.includes("wanx") ||
      (lower.startsWith("jimeng") && !lower.includes("video"))
    ) {
      category = "image";
    } else if (
      lower.includes("tts") ||
      lower.includes("whisper") ||
      lower.includes("transcribe") ||
      lower.includes("audio") ||
      lower.includes("cosyvoice") ||
      lower.includes("kokoro") ||
      lower.endsWith("neural")
    ) {
      category = "audio";
    }
  }

  const resolvedSource = explicitSource || "builtin";
  const inferredProvider = known?.provider || guessProviderForModel(id);
  const resolvedProvider =
    providerLower === "chatgpt" && inferredProvider !== "chatgpt"
      ? inferredProvider
      : providerLower || inferredProvider;

  let subtitle = known?.subtitle;
  let tag = known?.tag;
  if (!subtitle) {
    if (resolvedSource === "custom") {
      subtitle = "用户自定义模型";
      tag = tag || "自定义";
    } else if (category === "video") {
      subtitle = "AI 视频生成模型";
      tag = tag || "视频";
    } else if (category === "image") {
      subtitle = "图像生成与编辑模型";
      tag = tag || "图像";
    } else if (category === "audio") {
      subtitle =
        resolvedProvider === "edge_tts"
          ? "微软 Edge-TTS 免密神经网络音色"
          : "语音合成 / 转录模型";
      tag = tag || "语音";
    } else if (
      lower.includes("thinking") ||
      lower.includes("reasoner") ||
      lower.includes("o1") ||
      lower.includes("o3") ||
      lower.includes("o4")
    ) {
      subtitle = "深度思考推理模型";
      tag = tag || "推理";
    } else if (lower.includes("research")) {
      subtitle = "深度研究与检索分析";
      tag = tag || "推理";
    } else {
      subtitle = `${resolvedProvider.toUpperCase()} 上游对话模型`;
      tag = tag || (lower.includes("mini") || lower.includes("nano") ? "轻量" : "对话");
    }
  }

  return {
    id,
    category,
    source: resolvedSource,
    provider: resolvedProvider,
    subtitle,
    tag: tag || "对话",
  };
}

export function sanitizeProviderCatalogEntry(
  pid: string,
  entry: ProviderModelCatalog
): ProviderModelCatalog {
  const seen = new Set<string>();
  const cleanModels: string[] = [];
  for (const raw of entry.models || []) {
    const id = typeof raw === "string" ? raw.trim() : "";
    if (!id || seen.has(id) || !belongsToProviderCatalog(id, pid)) continue;
    seen.add(id);
    cleanModels.push(id);
  }
  const classified = cleanModels.map((id) => classifyModel(id, "builtin", pid));
  return {
    ...entry,
    models: cleanModels,
    chatModels: classified.filter((m) => m.category === "chat").map((m) => m.id),
    imageModels: classified.filter((m) => m.category === "image").map((m) => m.id),
    audioModels: classified.filter((m) => m.category === "audio").map((m) => m.id),
    videoModels: classified.filter((m) => m.category === "video").map((m) => m.id),
  };
}

export function reassembleCatalogState(
  providers: Record<string, ProviderModelCatalog>,
  customModels: string[],
  source: "live" | "cache" | "fallback" | "static",
  cachedAt = "",
  warning: string | null = null,
  loading = false,
  error: string | null = null,
  upstreamModelIds?: Set<string>
): ModelsCatalogState {
  const seen = new Set<string>();
  const catalog: CatalogModel[] = [];

  for (const pid of Object.keys(providers)) {
    const p = providers[pid];
    if (!p) continue;
    if (p.status && p.status !== "enabled") continue;
    if (p.available === false) continue;
    for (const id of p.models || []) {
      const clean = id.trim();
      if (!clean || seen.has(clean)) continue;
      seen.add(clean);
      const modelSource = upstreamModelIds?.has(clean) ? "upstream" : "builtin";
      catalog.push(classifyModel(clean, modelSource, pid));
    }
  }

  for (const id of customModels) {
    const clean = id.trim();
    if (!clean || seen.has(clean)) continue;
    seen.add(clean);
    catalog.push(classifyModel(clean, "custom", "custom"));
  }

  return {
    models: catalog.map((m) => m.id),
    catalog,
    chatModels: catalog.filter((m) => m.category === "chat"),
    imageModels: catalog.filter((m) => m.category === "image"),
    audioModels: catalog.filter((m) => m.category === "audio"),
    videoModels: catalog.filter((m) => m.category === "video"),
    providers,
    customModels,
    source,
    cachedAt: cachedAt || new Date().toISOString(),
    warning,
    loading,
    error,
  };
}

export function buildModelsCatalogFromResponses(params: {
  providers?: ProviderDescriptorInput[] | null;
  modelsResponse?: ModelsCatalogResponseInput | null;
  customModels?: string[];
  nowIso?: string;
}): ModelsCatalogState {
  const nowIso = params.nowIso || new Date().toISOString();
  const customModels = params.customModels || [];
  const providersMap: Record<string, ProviderModelCatalog> = {};
  const blockedProviders = new Set<string>();
  const upstreamIds = new Set<string>();

  if (Array.isArray(params.modelsResponse?.data)) {
    for (const item of params.modelsResponse.data) {
      const id = item?.id?.trim();
      if (id) upstreamIds.add(id);
    }
  }

  if (Array.isArray(params.providers)) {
    for (const p of params.providers) {
      if (!p || !p.id) continue;
      const pid = p.id.toLowerCase();
      const status = p.status || "enabled";
      if (status !== "enabled") {
        blockedProviders.add(pid);
        continue;
      }
      const activeAccounts = p.stats?.active;
      const isAvailable =
        typeof p.available === "boolean"
          ? p.available
          : typeof activeAccounts === "number"
            ? activeAccounts > 0
            : true;
      if (!isAvailable) {
        blockedProviders.add(pid);
        continue;
      }

      const imageCapable =
        typeof p.image_capable === "number"
          ? p.image_capable
          : (p.capabilities || []).includes("image_generation")
            ? (activeAccounts ?? 1)
            : 0;

      const rawModels: string[] = [
        ...(p.featured_models || []),
        ...(imageCapable > 0 ? p.image_models || [] : []),
      ];
      const uniqueModels = Array.from(new Set(rawModels.map((s) => s.trim()).filter(Boolean))).filter(
        (id) => belongsToProviderCatalog(id, pid)
      );
      const classified = uniqueModels.map((id) =>
        classifyModel(id, upstreamIds.has(id) ? "upstream" : "builtin", pid)
      );

      providersMap[pid] = {
        providerId: pid,
        providerName: p.name || pid,
        status,
        available: true,
        activeAccounts,
        imageCapable,
        videoCapable: p.video_capable,
        unavailableReason: p.unavailable_reason,
        imageUnavailableReason: p.image_unavailable_reason,
        models: uniqueModels,
        chatModels: classified.filter((m) => m.category === "chat").map((m) => m.id),
        imageModels: classified.filter((m) => m.category === "image").map((m) => m.id),
        audioModels: classified.filter((m) => m.category === "audio").map((m) => m.id),
        videoModels: classified.filter((m) => m.category === "video").map((m) => m.id),
        updatedAt: nowIso,
      };
    }
  }

  let upstreamWarning: string | null = null;
  let nextSource: "live" | "cache" | "fallback" | "static" = "live";
  let cachedAt = nowIso;

  if (params.modelsResponse) {
    upstreamWarning = params.modelsResponse.warning || null;
    if (params.modelsResponse.source === "cache") nextSource = "cache";
    else if (params.modelsResponse.source === "fallback") nextSource = "fallback";
    if (params.modelsResponse.cached_at) cachedAt = params.modelsResponse.cached_at;

    if (Array.isArray(params.modelsResponse.data) && params.modelsResponse.data.length > 0) {
      const knownModelProvider = new Map<string, string>();
      for (const [pid, pEntry] of Object.entries(providersMap)) {
        for (const mid of pEntry.models) {
          if (!knownModelProvider.has(mid)) {
            knownModelProvider.set(mid, pid);
          }
        }
      }
      for (const item of params.modelsResponse.data) {
        const id = item?.id?.trim();
        if (!id) continue;
        const pid = knownModelProvider.get(id) || guessProviderForModel(id);
        if (blockedProviders.has(pid)) continue;
        const targetP = providersMap[pid] || {
          providerId: pid,
          providerName: pid.toUpperCase(),
          status: "enabled",
          available: true,
          models: [],
          chatModels: [],
          imageModels: [],
          audioModels: [],
          videoModels: [],
          updatedAt: cachedAt,
        };
        providersMap[pid] = targetP;
        if (!targetP.models.includes(id) && belongsToProviderCatalog(id, pid)) {
          targetP.models = [id, ...targetP.models];
          const classified = classifyModel(id, "upstream", pid);
          if (classified.category === "chat" && !targetP.chatModels.includes(id)) {
            targetP.chatModels = [id, ...targetP.chatModels];
          } else if (classified.category === "image" && !targetP.imageModels.includes(id)) {
            targetP.imageModels = [id, ...targetP.imageModels];
          } else if (classified.category === "audio" && !targetP.audioModels.includes(id)) {
            targetP.audioModels = [id, ...targetP.audioModels];
          } else if (classified.category === "video" && !targetP.videoModels.includes(id)) {
            targetP.videoModels = [id, ...targetP.videoModels];
          }
        }
      }
    }
  }

  // 移除没有任何模型的空渠道条目
  for (const pid of Object.keys(providersMap)) {
    if ((providersMap[pid]?.models || []).length === 0) {
      delete providersMap[pid];
    }
  }

  return reassembleCatalogState(
    providersMap,
    customModels,
    nextSource,
    cachedAt,
    upstreamWarning,
    false,
    null,
    upstreamIds
  );
}
