export interface ImageModelCard {
  id: string;
  desc: string;
  tag: string;
}

export interface ImageCatalogEntry {
  id: string;
  category?: string;
  provider?: string;
  subtitle?: string;
  tag?: string;
}

export interface ImageProviderDescriptorLike {
  id: string;
  name: string;
  status?: string;
  description?: string;
  capabilities?: string[];
  image_models?: string[];
}

export interface ImageChannel extends ImageProviderDescriptorLike {
  models: ImageModelCard[];
}

const NON_CHATGPT_PREFIXES = [
  "gemini",
  "imagen",
  "nano-banana",
  "veo",
  "grok",
  "wanx",
  "wan-video",
  "flux",
  "black-forest-labs/",
  "jimeng",
  "muse",
  "meta-muse",
  "qwen",
  "deepseek",
  "claude",
  "cosyvoice",
  "thudm/",
  "funaudiollm/",
];

export function guessProviderForModel(id: string): string {
  const lower = id.toLowerCase().trim();
  if (lower.startsWith("grok")) return "grok";
  if (
    lower.startsWith("gemini") ||
    lower.startsWith("imagen") ||
    lower.startsWith("nano-banana") ||
    lower.startsWith("veo")
  ) {
    return "gemini";
  }
  if (
    lower.startsWith("flux") ||
    lower.startsWith("black-forest-labs/") ||
    lower.startsWith("funaudiollm/") ||
    lower.startsWith("deepseek-ai/")
  ) {
    return "siliconflow";
  }
  if (
    lower.startsWith("wanx") ||
    lower.startsWith("qwen") ||
    lower.startsWith("cosyvoice")
  ) {
    return "dashscope";
  }
  if (lower.startsWith("jimeng") && !lower.includes("video")) {
    return "jimeng";
  }
  if (lower.startsWith("muse") || lower.startsWith("meta-muse")) {
    return "meta_muse";
  }
  if (lower.startsWith("claude")) return "claude";
  if (lower.startsWith("deepseek")) return "deepseek";
  if (lower.startsWith("wan-video") || lower.includes("video")) return "video";
  return "chatgpt";
}

export function isChatGPTModelId(id: string): boolean {
  const lower = id.toLowerCase().trim();
  if (!lower) return false;
  if (NON_CHATGPT_PREFIXES.some((prefix) => lower.startsWith(prefix))) {
    return false;
  }
  return guessProviderForModel(lower) === "chatgpt";
}

export function isChatGPTImageModelId(id: string): boolean {
  const lower = id.toLowerCase().trim();
  if (!isChatGPTModelId(lower)) return false;
  return lower.startsWith("gpt-image-") || lower.startsWith("gpt-image") || lower.startsWith("dall-e");
}

export function buildChatGPTImageModelCards(params: {
  catalogModels: ImageCatalogEntry[];
  providerImageModels?: string[];
  fallbackCards: ImageModelCard[];
  knownCards?: ImageModelCard[];
}): ImageModelCard[] {
  const metaById = new Map<string, ImageModelCard>();

  for (const card of params.knownCards || []) {
    if (card?.id && isChatGPTModelId(card.id)) {
      metaById.set(card.id, card);
    }
  }
  for (const card of params.fallbackCards) {
    if (card?.id && isChatGPTModelId(card.id) && !metaById.has(card.id)) {
      metaById.set(card.id, card);
    }
  }
  for (const entry of params.catalogModels) {
    const id = entry.id?.trim();
    if (!id || !isChatGPTModelId(id)) continue;
    if (entry.provider && entry.provider !== "chatgpt") continue;
    if (entry.category && entry.category !== "image") continue;
    if (!metaById.has(id) || entry.subtitle || entry.tag) {
      const prev = metaById.get(id);
      metaById.set(id, {
        id,
        desc: entry.subtitle || prev?.desc || "ChatGPT 图像生成模型",
        tag: entry.tag || prev?.tag || "图像",
      });
    }
  }

  const seen = new Set<string>();
  const orderedIds: string[] = [];

  for (const entry of params.catalogModels) {
    const id = entry.id?.trim();
    if (!id || seen.has(id)) continue;
    if (entry.provider && entry.provider !== "chatgpt") continue;
    if (entry.category && entry.category !== "image") continue;
    if (!isChatGPTModelId(id)) continue;
    seen.add(id);
    orderedIds.push(id);
  }

  for (const rawId of params.providerImageModels || []) {
    const id = rawId?.trim();
    if (!id || seen.has(id)) continue;
    if (!isChatGPTModelId(id)) continue;
    seen.add(id);
    orderedIds.push(id);
  }

  if (orderedIds.length === 0) {
    return params.fallbackCards.filter((card) => isChatGPTImageModelId(card.id));
  }

  return orderedIds.map((id) => {
    const meta = metaById.get(id);
    return (
      meta || {
        id,
        desc: "ChatGPT 图像生成模型",
        tag: "图像",
      }
    );
  });
}

export function buildImageChannels(params: {
  providers: ImageProviderDescriptorLike[];
  chatgptCatalogModels: ImageCatalogEntry[];
  allImageCatalogModels?: ImageCatalogEntry[];
  fallbackChatGPTCards: ImageModelCard[];
  knownCards?: ImageModelCard[];
}): ImageChannel[] {
  const knownById = new Map<string, ImageModelCard>();
  for (const card of params.knownCards || []) {
    if (card?.id) knownById.set(card.id, card);
  }
  const catalogById = new Map<string, ImageCatalogEntry>();
  for (const item of params.allImageCatalogModels || []) {
    if (item?.id) catalogById.set(item.id, item);
  }

  return params.providers
    .map((provider) => {
      if (provider.id === "chatgpt") {
        return {
          ...provider,
          models: buildChatGPTImageModelCards({
            catalogModels: params.chatgptCatalogModels,
            providerImageModels: provider.image_models,
            fallbackCards: params.fallbackChatGPTCards,
            knownCards: params.knownCards,
          }),
        };
      }

      const seen = new Set<string>();
      const models: ImageModelCard[] = [];
      for (const rawId of provider.image_models || []) {
        const id = rawId?.trim();
        if (!id || seen.has(id)) continue;
        seen.add(id);
        const known = knownById.get(id);
        const cat = catalogById.get(id);
        models.push({
          id,
          desc: known?.desc || cat?.subtitle || `${provider.name} 生图模型`,
          tag: known?.tag || cat?.tag || "生图",
        });
      }

      return { ...provider, models };
    })
    .filter((provider) => provider.models.length > 0)
    .sort((a, b) => {
      if (a.id === "chatgpt") return -1;
      if (b.id === "chatgpt") return 1;
      return a.name.localeCompare(b.name);
    });
}
