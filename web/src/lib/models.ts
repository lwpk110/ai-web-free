import { useCallback, useEffect, useState } from "react";
import {
  fetchAdminModelsCatalog,
  fetchProviderDescriptors,
  getStoredAdminToken,
  subscribeAdminIdentity,
} from "../api/client";
import {
  belongsToProviderCatalog,
  buildModelsCatalogFromResponses,
  BUILTIN_MODEL_META,
  classifyModel,
  guessProviderForModel,
  reassembleCatalogState,
  sanitizeProviderCatalogEntry,
  type CatalogModel,
  type ModelCategory,
  type ModelsCatalogState,
  type ProviderModelCatalog,
} from "./modelsCatalogCore";

export {
  belongsToProviderCatalog,
  buildModelsCatalogFromResponses,
  BUILTIN_MODEL_META,
  classifyModel,
  guessProviderForModel,
  type CatalogModel,
  type ModelCategory,
  type ModelsCatalogState,
  type ProviderModelCatalog,
};

export const BUILTIN_IDS = new Set<string>([]);

// v3: 彻底移除静态基线注入，强制清理旧版 v2 脏缓存
const GLOBAL_CACHE_KEY = "ai_web_free_global_model_cache_v3";
const LEGACY_CACHE_KEY = "ai_web_free_global_model_cache_v2";
const CUSTOM_MODELS_STORAGE_KEY = "ai_web_free_custom_models";
const CACHE_TTL_MS = 10 * 60 * 1000; // 短缓存仅用于页面切换瞬时渲染，仍由服务端实时覆盖
const MODELS_UPDATED_EVENT = "models-catalog-updated";

function loadPersistedCustomModels(): string[] {
  try {
    const raw = window.localStorage.getItem(CUSTOM_MODELS_STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed)
      ? parsed.filter((id) => typeof id === "string" && id.trim())
      : [];
  } catch {
    return [];
  }
}

function savePersistedCustomModels(models: string[]) {
  try {
    window.localStorage.setItem(CUSTOM_MODELS_STORAGE_KEY, JSON.stringify(models));
  } catch {}
}

interface PersistedGlobalPayload {
  version: 3;
  savedAt: number;
  source: "live" | "cache" | "fallback";
  cachedAt: string;
  warning?: string | null;
  providers: Record<string, ProviderModelCatalog>;
  upstreamIds?: string[];
  customModels: string[];
}

function loadPersistedGlobalCache(): ModelsCatalogState | null {
  try {
    window.localStorage.removeItem(LEGACY_CACHE_KEY);
    const raw = window.localStorage.getItem(GLOBAL_CACHE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as PersistedGlobalPayload;
    if (
      !parsed ||
      parsed.version !== 3 ||
      typeof parsed.savedAt !== "number" ||
      Date.now() - parsed.savedAt > CACHE_TTL_MS ||
      !parsed.providers
    ) {
      return null;
    }
    const customModels = Array.isArray(parsed.customModels)
      ? parsed.customModels
      : loadPersistedCustomModels();
    const sanitizedProviders: Record<string, ProviderModelCatalog> = {};
    for (const [pid, entry] of Object.entries(parsed.providers)) {
      if (entry && typeof entry === "object" && entry.available !== false && (!entry.status || entry.status === "enabled")) {
        sanitizedProviders[pid] = sanitizeProviderCatalogEntry(pid, entry);
      }
    }
    const upstreamSet = Array.isArray(parsed.upstreamIds) ? new Set(parsed.upstreamIds) : undefined;
    return reassembleCatalogState(
      sanitizedProviders,
      customModels,
      "cache",
      parsed.cachedAt || new Date(parsed.savedAt).toISOString(),
      parsed.warning || null,
      false,
      null,
      upstreamSet
    );
  } catch {
    return null;
  }
}

function savePersistedGlobalCache(state: ModelsCatalogState) {
  try {
    const upstreamIds = state.catalog
      .filter((m) => m.source === "upstream")
      .map((m) => m.id);
    const payload: PersistedGlobalPayload = {
      version: 3,
      savedAt: Date.now(),
      source: state.source === "live" ? "live" : state.source === "fallback" ? "fallback" : "cache",
      cachedAt: state.cachedAt,
      warning: state.warning,
      providers: state.providers,
      upstreamIds,
      customModels: state.customModels,
    };
    window.localStorage.setItem(GLOBAL_CACHE_KEY, JSON.stringify(payload));
  } catch {}
}

function makeEmptyInitialState(): ModelsCatalogState {
  const customModels =
    typeof window !== "undefined" ? loadPersistedCustomModels() : [];
  return reassembleCatalogState(
    {},
    customModels,
    "static",
    new Date().toISOString(),
    null
  );
}

let currentState: ModelsCatalogState =
  (typeof window !== "undefined" ? loadPersistedGlobalCache() : null) ||
  makeEmptyInitialState();

let hasFetchedThisSession = false;
let lastFetchedToken = "";
let lastFetchedAt = 0;
let inFlightPromise: Promise<ModelsCatalogState> | null = null;
const SESSION_FRESH_MS = 10_000;

if (typeof window !== "undefined") {
  subscribeAdminIdentity(() => {
    hasFetchedThisSession = false;
    lastFetchedAt = 0;
  });
  if (typeof window.addEventListener === "function") {
    window.addEventListener("admin-unauthorized", () => {
      hasFetchedThisSession = false;
      lastFetchedAt = 0;
    });
  }
}

function notifyCatalogUpdated() {
  if (typeof window !== "undefined") {
    window.dispatchEvent(new CustomEvent(MODELS_UPDATED_EVENT));
  }
}

export function getModelsCatalogState(): ModelsCatalogState {
  return currentState;
}

export function getGlobalChatModels(providerId?: string): CatalogModel[] {
  if (!providerId) return currentState.chatModels;
  return currentState.chatModels.filter((m) => m.provider === providerId);
}

export function getGlobalImageModels(providerId?: string): CatalogModel[] {
  if (!providerId) return currentState.imageModels;
  return currentState.imageModels.filter((m) => m.provider === providerId);
}

export function getGlobalAudioModels(providerId?: string): CatalogModel[] {
  if (!providerId) return currentState.audioModels;
  return currentState.audioModels.filter((m) => m.provider === providerId);
}

export function getGlobalVideoModels(providerId?: string): CatalogModel[] {
  if (!providerId) return currentState.videoModels;
  return currentState.videoModels.filter((m) => m.provider === providerId);
}

export function getGlobalProviders(): Record<string, ProviderModelCatalog> {
  return currentState.providers;
}

export function addGlobalCustomModel(modelId: string): void {
  const trimmed = modelId.trim();
  if (!trimmed) return;
  const current = currentState.customModels || [];
  if (current.includes(trimmed)) return;
  const nextCustom = [trimmed, ...current];
  savePersistedCustomModels(nextCustom);
  const upstreamSet = new Set(
    currentState.catalog.filter((m) => m.source === "upstream").map((m) => m.id)
  );
  currentState = reassembleCatalogState(
    currentState.providers,
    nextCustom,
    currentState.source,
    currentState.cachedAt,
    currentState.warning,
    false,
    null,
    upstreamSet
  );
  savePersistedGlobalCache(currentState);
  notifyCatalogUpdated();
}

export function removeGlobalCustomModel(modelId: string): void {
  const trimmed = modelId.trim();
  if (!trimmed) return;
  const current = currentState.customModels || [];
  const nextCustom = current.filter((m) => m !== trimmed);
  savePersistedCustomModels(nextCustom);
  const upstreamSet = new Set(
    currentState.catalog.filter((m) => m.source === "upstream").map((m) => m.id)
  );
  currentState = reassembleCatalogState(
    currentState.providers,
    nextCustom,
    currentState.source,
    currentState.cachedAt,
    currentState.warning,
    false,
    null,
    upstreamSet
  );
  savePersistedGlobalCache(currentState);
  notifyCatalogUpdated();
}

/**
 * 拉取服务端实时供应商可用状态与模型目录，以服务端返回为唯一事实来源（不再注入静态基线）。
 */
export async function ensureModelsCatalog(options?: {
  forceRefresh?: boolean;
  apiKey?: string;
}): Promise<ModelsCatalogState> {
  const forceRefresh = Boolean(options?.forceRefresh);
  const apiKey = options?.apiKey?.trim() || "";
  const token = getStoredAdminToken();

  if (
    !forceRefresh &&
    !apiKey &&
    hasFetchedThisSession &&
    lastFetchedToken === token &&
    (currentState.source === "live" ||
      currentState.source === "cache" ||
      Date.now() - lastFetchedAt < SESSION_FRESH_MS)
  ) {
    return currentState;
  }

  if (inFlightPromise && !forceRefresh && !apiKey) {
    return inFlightPromise;
  }

  const run = (async () => {
    currentState = { ...currentState, loading: true, error: null };
    notifyCatalogUpdated();

    try {
      const [providersRes, modelsRes] = await Promise.allSettled([
        fetchProviderDescriptors(),
        fetchAdminModelsCatalog({
          refresh: forceRefresh,
          apiKey: apiKey || undefined,
        }),
      ]);

      const providers =
        providersRes.status === "fulfilled" && Array.isArray(providersRes.value)
          ? providersRes.value
          : null;
      const modelsResponse =
        modelsRes.status === "fulfilled" ? modelsRes.value : null;

      if (!providers && !modelsResponse) {
        const errMsg =
          (providersRes.status === "rejected" && providersRes.reason?.message) ||
          (modelsRes.status === "rejected" && modelsRes.reason?.message) ||
          "拉取供应商与模型目录失败";
        currentState = {
          ...currentState,
          loading: false,
          error: errMsg,
        };
      } else {
        hasFetchedThisSession = true;
        lastFetchedToken = token;
        lastFetchedAt = Date.now();
        currentState = buildModelsCatalogFromResponses({
          providers,
          modelsResponse,
          customModels: currentState.customModels,
        });
        savePersistedGlobalCache(currentState);
      }
    } catch (err: any) {
      currentState = {
        ...currentState,
        loading: false,
        error: err?.message || "拉取供应商与模型目录失败",
      };
    } finally {
      inFlightPromise = null;
      notifyCatalogUpdated();
    }

    return currentState;
  })();

  if (!apiKey) {
    inFlightPromise = run;
  }
  return run;
}

export function seedModelsCatalogFromSlugs(upstreamSlugs: string[]): void {
  if (!Array.isArray(upstreamSlugs) || upstreamSlugs.length === 0) return;
  const current = currentState;
  const providers = { ...current.providers };
  const cg = providers["chatgpt"] || {
    providerId: "chatgpt",
    providerName: "ChatGPT Web",
    status: "enabled",
    available: true,
    models: [],
    chatModels: [],
    imageModels: [],
    audioModels: [],
    videoModels: [],
    updatedAt: new Date().toISOString(),
  };
  const seen = new Set(cg.models.filter((id) => belongsToProviderCatalog(id, "chatgpt")));
  const nextModels = cg.models.filter((id) => belongsToProviderCatalog(id, "chatgpt"));
  const upstreamSet = new Set(
    current.catalog.filter((m) => m.source === "upstream").map((m) => m.id)
  );
  for (const slug of upstreamSlugs) {
    const s = slug.trim();
    if (s && belongsToProviderCatalog(s, "chatgpt")) {
      upstreamSet.add(s);
      if (!seen.has(s)) {
        seen.add(s);
        nextModels.push(s);
      }
    }
  }
  const classified = nextModels.map((id) =>
    classifyModel(id, upstreamSet.has(id) ? "upstream" : "builtin", "chatgpt")
  );
  providers["chatgpt"] = {
    ...cg,
    available: true,
    models: nextModels,
    chatModels: classified.filter((m) => m.category === "chat").map((m) => m.id),
    imageModels: classified.filter((m) => m.category === "image").map((m) => m.id),
    audioModels: classified.filter((m) => m.category === "audio").map((m) => m.id),
    videoModels: classified.filter((m) => m.category === "video").map((m) => m.id),
    updatedAt: new Date().toISOString(),
  };

  currentState = reassembleCatalogState(
    providers,
    current.customModels,
    "live",
    new Date().toISOString(),
    null,
    false,
    null,
    upstreamSet
  );
  savePersistedGlobalCache(currentState);
  notifyCatalogUpdated();
}

/**
 * 全局模型目录 Hook。返回服务端实时可用的多供应商模型目录，不含静态基线幻觉模型。
 */
export function useModelsCatalog(options?: { autoLoad?: boolean }) {
  const [state, setState] = useState<ModelsCatalogState>(() => currentState);
  const autoLoad = options?.autoLoad !== false;

  useEffect(() => {
    const sync = () => setState(currentState);
    const onPoolUpdated = () => {
      void ensureModelsCatalog({ forceRefresh: true });
    };
    window.addEventListener(MODELS_UPDATED_EVENT, sync);
    window.addEventListener("pool-updated", onPoolUpdated);
    if (autoLoad) {
      void ensureModelsCatalog();
    }
    return () => {
      window.removeEventListener(MODELS_UPDATED_EVENT, sync);
      window.removeEventListener("pool-updated", onPoolUpdated);
    };
  }, [autoLoad]);

  const refresh = useCallback(
    (opts?: { forceRefresh?: boolean; apiKey?: string }) =>
      ensureModelsCatalog({ forceRefresh: true, ...opts }),
    []
  );

  const getModelsByProvider = useCallback(
    (providerId: string): CatalogModel[] => {
      return state.catalog.filter((m) => m.provider === providerId);
    },
    [state.catalog]
  );

  const getChatModels = useCallback(
    (providerId?: string): CatalogModel[] => {
      if (!providerId) return state.chatModels;
      return state.chatModels.filter((m) => m.provider === providerId);
    },
    [state.chatModels]
  );

  const getImageModels = useCallback(
    (providerId?: string): CatalogModel[] => {
      if (!providerId) return state.imageModels;
      return state.imageModels.filter((m) => m.provider === providerId);
    },
    [state.imageModels]
  );

  const getAudioModels = useCallback(
    (providerId?: string): CatalogModel[] => {
      if (!providerId) return state.audioModels;
      return state.audioModels.filter((m) => m.provider === providerId);
    },
    [state.audioModels]
  );

  const getVideoModels = useCallback(
    (providerId?: string): CatalogModel[] => {
      if (!providerId) return state.videoModels;
      return state.videoModels.filter((m) => m.provider === providerId);
    },
    [state.videoModels]
  );

  return {
    ...state,
    refresh,
    getModelsByProvider,
    getChatModels,
    getImageModels,
    getAudioModels,
    getVideoModels,
    addCustomModel: addGlobalCustomModel,
    removeCustomModel: removeGlobalCustomModel,
  };
}

export const useGlobalModelCatalog = useModelsCatalog;
