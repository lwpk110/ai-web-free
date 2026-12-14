import type { VideoModelInfo } from "../api/client";

export interface VideoProviderGroup {
  channel: string;
  label: string;
  available: boolean;
  models: VideoModelInfo[];
}

const VIDEO_PROVIDER_LABELS: Record<string, string> = {
  meta_muse: "Meta AI Muse (原生音视频协同 · 逆向号池)",
  siliconflow: "智谱 / 硅基流动 CogVideoX (官方SLA · 免费额度)",
  dashscope: "阿里云百炼 通义万相 Wanx (API Key)",
  jimeng: "字节即梦 AI (Seedance · 电影级)",
  gemini: "Google Gemini / Flow (Veo 2 / Veo 3)",
};

const VIDEO_PROVIDER_ORDER = ["meta_muse", "siliconflow", "dashscope", "jimeng", "gemini"];

export function getVideoProviderLabel(providerId: string): string {
  return VIDEO_PROVIDER_LABELS[providerId] || providerId;
}

export function partitionVideoModelGroups(models: VideoModelInfo[]): {
  availableGroups: VideoProviderGroup[];
  unavailableGroups: VideoProviderGroup[];
  availableModels: VideoModelInfo[];
  unavailableModels: VideoModelInfo[];
} {
  const byProvider = new Map<string, VideoModelInfo[]>();
  for (const item of models || []) {
    if (!item?.id || !item?.provider) continue;
    const list = byProvider.get(item.provider) || [];
    list.push(item);
    byProvider.set(item.provider, list);
  }

  const sortedProviders = Array.from(byProvider.keys()).sort((a, b) => {
    const ai = VIDEO_PROVIDER_ORDER.indexOf(a);
    const bi = VIDEO_PROVIDER_ORDER.indexOf(b);
    if (ai >= 0 && bi >= 0) return ai - bi;
    if (ai >= 0) return -1;
    if (bi >= 0) return 1;
    return a.localeCompare(b);
  });

  const availableGroups: VideoProviderGroup[] = [];
  const unavailableGroups: VideoProviderGroup[] = [];
  const availableModels: VideoModelInfo[] = [];
  const unavailableModels: VideoModelInfo[] = [];

  for (const channel of sortedProviders) {
    const items = byProvider.get(channel) || [];
    const ready = items.filter((m) => m.available === true);
    const unready = items.filter((m) => m.available !== true);
    const label = getVideoProviderLabel(channel);

    if (ready.length > 0) {
      availableGroups.push({ channel, label, available: true, models: ready });
      availableModels.push(...ready);
    }
    if (unready.length > 0) {
      unavailableGroups.push({ channel, label, available: false, models: unready });
      unavailableModels.push(...unready);
    }
  }

  return {
    availableGroups,
    unavailableGroups,
    availableModels,
    unavailableModels,
  };
}

export function resolvePreferredVideoModel(
  currentModel: string,
  models: VideoModelInfo[]
): string {
  const trimmed = currentModel.trim();
  const available = (models || []).filter((m) => m.available === true);
  if (trimmed && available.some((m) => m.id === trimmed)) {
    return trimmed;
  }
  if (available.length > 0) {
    return available[0].id;
  }
  return "";
}
