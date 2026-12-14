import type { PoolStats, ProviderSummary } from "../../api/client";

export type ChannelGroupKey = "web" | "apikey" | "builtin" | "planned";
export type CapabilityCategory = "chat" | "image" | "video" | "audio";

export interface ChannelGroupSpec {
  key: ChannelGroupKey;
  title: string;
}

export const CHANNEL_GROUPS: ChannelGroupSpec[] = [
  { key: "web", title: "Web / Cookie 号池" },
  { key: "apikey", title: "API Key 渠道" },
  { key: "builtin", title: "内置免费服务" },
  { key: "planned", title: "架构预留渠道" },
];

export const CAPABILITY_META: Record<
  CapabilityCategory,
  { label: string; badgeClass: string }
> = {
  chat: {
    label: "对话",
    badgeClass:
      "bg-indigo-500/12 text-indigo-700 dark:text-indigo-300 border-indigo-500/25",
  },
  image: {
    label: "生图",
    badgeClass:
      "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 border-emerald-500/25",
  },
  video: {
    label: "视频",
    badgeClass:
      "bg-purple-500/12 text-purple-700 dark:text-purple-300 border-purple-500/25",
  },
  audio: {
    label: "语音",
    badgeClass:
      "bg-sky-500/12 text-sky-700 dark:text-sky-300 border-sky-500/25",
  },
};

export interface ChannelConfig {
  id: string;
  shortName: string;
  displayName?: string;
  group: ChannelGroupKey;
  groupLabel: string;
  priority: number;
  coreCandidate?: boolean;
  primaryActionLabel: string;
  supportsImport: boolean;
  supportsProxyBinding?: boolean;
  supportsKamiBatchLogin?: boolean;
  supportsOAuthWizard?: boolean;
  /** 是否存在独立的生图冷却状态（如 ChatGPT / Gemini / 即梦） */
  supportsImageCooldown?: boolean;
  /** 人工在环的引导式注册：程序只打开官方注册页并预填邮箱，验证由本人完成。 */
  supportsGuidedSignup?: boolean;
  isBuiltinService?: boolean;
  defaultCaps?: CapabilityCategory[];
}

const GROUP_LABEL_MAP: Record<ChannelGroupKey, string> = {
  web: "Web / Cookie 号池",
  apikey: "API Key 渠道",
  builtin: "内置免费服务",
  planned: "架构预留渠道",
};

const KNOWN_CHANNELS: Record<string, Omit<ChannelConfig, "id" | "groupLabel">> = {
  chatgpt: {
    shortName: "GPT",
    displayName: "ChatGPT",
    group: "web",
    priority: 1,
    coreCandidate: true,
    primaryActionLabel: "测活",
    supportsImport: true,
    supportsProxyBinding: true,
    supportsKamiBatchLogin: true,
    supportsImageCooldown: true,
    defaultCaps: ["chat", "image", "audio"],
  },
  grok: {
    shortName: "Grok",
    displayName: "Grok (xAI)",
    group: "web",
    priority: 2,
    coreCandidate: true,
    primaryActionLabel: "测活",
    supportsImport: true,
    supportsProxyBinding: true,
    supportsKamiBatchLogin: true,
    supportsGuidedSignup: true,
    defaultCaps: ["chat", "image"],
  },
  gemini: {
    shortName: "Gemini",
    displayName: "Gemini Web",
    group: "web",
    priority: 3,
    coreCandidate: true,
    primaryActionLabel: "同步资料",
    supportsImport: true,
    supportsProxyBinding: true,
    supportsOAuthWizard: true,
    supportsImageCooldown: true,
    defaultCaps: ["chat", "image", "video"],
  },
  meta_muse: {
    shortName: "Muse",
    displayName: "Meta AI Muse",
    group: "web",
    priority: 4,
    coreCandidate: true,
    primaryActionLabel: "对话调优",
    supportsImport: true,
    supportsProxyBinding: true,
    supportsOAuthWizard: true,
    defaultCaps: ["image", "video"],
  },
  jimeng: {
    shortName: "即梦",
    displayName: "即梦 (Jimeng)",
    group: "web",
    priority: 5,
    primaryActionLabel: "测活",
    supportsImport: true,
    supportsImageCooldown: true,
    defaultCaps: ["image", "video"],
  },
  dashscope: {
    shortName: "百炼",
    displayName: "阿里云百炼",
    group: "apikey",
    priority: 6,
    primaryActionLabel: "校验 Key",
    supportsImport: true,
    defaultCaps: ["chat", "image", "video", "audio"],
  },
  siliconflow: {
    shortName: "硅基",
    displayName: "硅基流动",
    group: "apikey",
    priority: 7,
    primaryActionLabel: "校验 Key",
    supportsImport: true,
    defaultCaps: ["chat", "image", "video", "audio"],
  },
  edge_tts: {
    shortName: "EdgeTTS",
    displayName: "Edge TTS",
    group: "builtin",
    priority: 8,
    primaryActionLabel: "测活",
    supportsImport: false,
    isBuiltinService: true,
    defaultCaps: ["audio"],
  },
  local_tts: {
    shortName: "自定义TTS",
    displayName: "自定义 / 云端 TTS",
    group: "builtin",
    priority: 9,
    primaryActionLabel: "测活",
    supportsImport: false,
    isBuiltinService: true,
    defaultCaps: ["audio"],
  },
  jianying: {
    shortName: "剪映TTS",
    displayName: "剪映语音 (已退役)",
    group: "builtin",
    priority: 20,
    primaryActionLabel: "测活",
    supportsImport: false,
    isBuiltinService: true,
    defaultCaps: ["audio"],
  },
  claude: {
    shortName: "Claude",
    group: "planned",
    priority: 30,
    primaryActionLabel: "测活",
    supportsImport: false,
    defaultCaps: ["chat"],
  },
  deepseek: {
    shortName: "DeepSeek",
    group: "planned",
    priority: 31,
    primaryActionLabel: "测活",
    supportsImport: false,
    defaultCaps: ["chat"],
  },
};

export function getChannelConfig(summaryOrId: ProviderSummary | string): ChannelConfig {
  const id = typeof summaryOrId === "string" ? summaryOrId : summaryOrId.descriptor.id;
  const descriptor = typeof summaryOrId === "string" ? null : summaryOrId.descriptor;
  const known = KNOWN_CHANNELS[id];

  if (known) {
    const group: ChannelGroupKey =
      descriptor && descriptor.status === "planned" ? "planned" : known.group;
    return {
      id,
      ...known,
      group,
      groupLabel: GROUP_LABEL_MAP[group],
    };
  }

  let group: ChannelGroupKey = "web";
  if (descriptor?.status === "planned") {
    group = "planned";
  } else if (
    descriptor?.auth_type === "api_key" ||
    descriptor?.credential_formats?.includes("api_key")
  ) {
    group = "apikey";
  } else if (
    descriptor?.auth_type === "no_auth" ||
    descriptor?.credential_formats?.includes("none")
  ) {
    group = "builtin";
  }

  const rawName = descriptor?.name || id;
  const shortName = rawName.split(/[\s(（]/)[0]?.slice(0, 8) || id;

  return {
    id,
    shortName,
    displayName: rawName,
    group,
    groupLabel: GROUP_LABEL_MAP[group],
    priority: group === "planned" ? 99 : 50,
    primaryActionLabel: group === "apikey" ? "校验 Key" : "测活",
    supportsImport:
      descriptor?.status === "enabled" &&
      !(descriptor.credential_formats?.length === 1 && descriptor.credential_formats[0] === "none"),
    isBuiltinService: group === "builtin",
  };
}

export function getChannelDisplayName(summary: ProviderSummary): string {
  const cfg = getChannelConfig(summary);
  return cfg.displayName || summary.descriptor.name || summary.descriptor.id;
}

export function normalizeProviderCapabilities(summary: ProviderSummary): CapabilityCategory[] {
  const rawCaps =
    summary.descriptor.supported_capabilities?.length
      ? summary.descriptor.supported_capabilities
      : summary.descriptor.capabilities || [];
  const set = new Set<CapabilityCategory>();
  for (const raw of rawCaps) {
    const c = raw.toLowerCase();
    if (
      c === "chat" ||
      c.includes("completion") ||
      c.includes("response") ||
      c.includes("tool") ||
      c.includes("text")
    ) {
      set.add("chat");
    }
    if (c.includes("image") || c.includes("dalle") || c.includes("flux") || c.includes("wanx")) {
      set.add("image");
    }
    if (c.includes("video") || c.includes("veo") || c.includes("flow")) {
      set.add("video");
    }
    if (
      c.includes("tts") ||
      c.includes("stt") ||
      c.includes("audio") ||
      c.includes("voice") ||
      c.includes("speech")
    ) {
      set.add("audio");
    }
  }
  if (set.size === 0) {
    const fallback = KNOWN_CHANNELS[summary.descriptor.id]?.defaultCaps || [];
    fallback.forEach((c) => set.add(c));
  }
  const order: CapabilityCategory[] = ["chat", "image", "video", "audio"];
  return order.filter((c) => set.has(c));
}

export function getProviderCoolingCount(stats?: PoolStats | null): number {
  if (!stats) return 0;
  return (stats.rate_limited ?? 0) + (stats.image_limited ?? 0);
}

export function getProviderAbnormalCount(stats?: PoolStats | null): number {
  if (!stats) return 0;
  return (stats.expired ?? 0) + (stats.banned ?? 0) + (stats.pending ?? 0) + (stats.disabled ?? 0);
}

export function getProviderHealthDotClass(summary: ProviderSummary): string {
  if (summary.descriptor.status !== "enabled") return "status-dot-muted";
  const { active, total } = summary.stats;
  const cooling = getProviderCoolingCount(summary.stats);
  if (total === 0) return "status-dot-muted";
  if (active === 0) return "status-dot-red";
  const ratio = active / total;
  if (ratio < 0.35 || cooling > 0) return "status-dot-amber";
  return "status-dot-green";
}

export function isEnabledProvider(summary: ProviderSummary): boolean {
  return summary.descriptor.status === "enabled";
}

export function sortProviders(providers: ProviderSummary[]): ProviderSummary[] {
  return [...providers].sort((a, b) => {
    const ca = getChannelConfig(a);
    const cb = getChannelConfig(b);
    if (ca.priority !== cb.priority) return ca.priority - cb.priority;
    return a.descriptor.id.localeCompare(b.descriptor.id);
  });
}

export interface AggregatedPoolHealth {
  enabledProviders: ProviderSummary[];
  configuredProviders: ProviderSummary[];
  unconfiguredProviders: ProviderSummary[];
  plannedOrDisabledProviders: ProviderSummary[];
  corePillProviders: ProviderSummary[];
  totalAccounts: number;
  activeAccounts: number;
  coolingAccounts: number;
  expiredAccounts: number;
  bannedAccounts: number;
  pendingAccounts: number;
  badAccounts: number;
  readyChannelsCount: number;
  totalCalls: number;
  failedCalls: number;
  healthPct: number;
  greenBarPct: number;
  amberBarPct: number;
  redBarPct: number;
  overallDotClass: string;
  activeChatAccounts: number;
  activeImageAccounts: number;
  activeVideoAccounts: number;
  activeAudioAccounts: number;
}

export function aggregatePoolHealth(providers: ProviderSummary[]): AggregatedPoolHealth {
  const sorted = sortProviders(providers);
  const enabledProviders = sorted.filter((p) => p.descriptor.status === "enabled");
  const plannedOrDisabledProviders = sorted.filter((p) => p.descriptor.status !== "enabled");

  const configuredProviders = enabledProviders.filter((p) => p.stats.total > 0);
  const unconfiguredProviders = enabledProviders.filter((p) => p.stats.total === 0);

  let totalAccounts = 0;
  let activeAccounts = 0;
  let coolingAccounts = 0;
  let expiredAccounts = 0;
  let bannedAccounts = 0;
  let pendingAccounts = 0;
  let badAccounts = 0;
  let totalCalls = 0;
  let failedCalls = 0;
  let activeChatAccounts = 0;
  let activeImageAccounts = 0;
  let activeVideoAccounts = 0;
  let activeAudioAccounts = 0;

  for (const p of configuredProviders) {
    const s = p.stats;
    totalAccounts += s.total;
    activeAccounts += s.active;
    coolingAccounts += getProviderCoolingCount(s);
    expiredAccounts += s.expired ?? 0;
    bannedAccounts += s.banned ?? 0;
    pendingAccounts += s.pending ?? 0;
    badAccounts += (s.expired ?? 0) + (s.banned ?? 0) + (s.disabled ?? 0);
    totalCalls += s.total_calls ?? 0;
    failedCalls += s.failed_calls ?? 0;

    const caps = normalizeProviderCapabilities(p);
    if (caps.includes("chat")) activeChatAccounts += s.active;
    if (caps.includes("image")) {
      activeImageAccounts += Math.max(0, s.active - (s.image_limited ?? 0));
    }
    if (caps.includes("video")) activeVideoAccounts += s.active;
    if (caps.includes("audio")) activeAudioAccounts += s.active;
  }

  const readyChannelsCount = configuredProviders.filter((p) => p.stats.active > 0).length;
  const healthPct = totalAccounts > 0 ? Math.round((activeAccounts / totalAccounts) * 100) : 0;

  // Three-segment bar: green (ready active non-limited), amber (cooling/rate_limited), red (expired/banned/bad)
  const effectiveReady = Math.max(
    0,
    configuredProviders.reduce(
      (sum, p) => sum + Math.max(0, p.stats.active - (p.stats.image_limited ?? 0)),
      0
    )
  );
  const greenBarPct = totalAccounts > 0 ? Math.min(100, (effectiveReady / totalAccounts) * 100) : 0;
  const amberBarPct =
    totalAccounts > 0
      ? Math.min(Math.max(0, 100 - greenBarPct), (coolingAccounts / totalAccounts) * 100)
      : 0;
  const redBarPct =
    totalAccounts > 0
      ? Math.min(
          Math.max(0, 100 - greenBarPct - amberBarPct),
          (badAccounts / totalAccounts) * 100
        )
      : 0;

  // Pick top 4 core pills: prefer core candidates with accounts, then other configured, then remaining core candidates
  const coreWithAccounts = configuredProviders.filter((p) => getChannelConfig(p).coreCandidate);
  const otherConfigured = configuredProviders.filter((p) => !getChannelConfig(p).coreCandidate);
  const coreEmpty = unconfiguredProviders.filter((p) => getChannelConfig(p).coreCandidate);
  const corePillProviders = [...coreWithAccounts, ...otherConfigured, ...coreEmpty].slice(0, 4);

  const overallDotClass =
    totalAccounts === 0
      ? "status-dot-muted"
      : activeAccounts === 0
        ? "status-dot-red"
        : healthPct < 35 && coolingAccounts > 0
          ? "status-dot-amber"
          : "status-dot-green";

  return {
    enabledProviders,
    configuredProviders,
    unconfiguredProviders,
    plannedOrDisabledProviders,
    corePillProviders,
    totalAccounts,
    activeAccounts,
    coolingAccounts,
    expiredAccounts,
    bannedAccounts,
    pendingAccounts,
    badAccounts,
    readyChannelsCount,
    totalCalls,
    failedCalls,
    healthPct,
    greenBarPct,
    amberBarPct,
    redBarPct,
    overallDotClass,
    activeChatAccounts,
    activeImageAccounts,
    activeVideoAccounts,
    activeAudioAccounts,
  };
}

export function parsePoolsHashProvider(hashStr?: string): string {
  const raw = (hashStr ?? (typeof window !== "undefined" ? window.location.hash : "")).replace(
    /^#\/?/,
    ""
  );
  const qIdx = raw.indexOf("?");
  if (qIdx === -1) return "";
  const params = new URLSearchParams(raw.slice(qIdx + 1));
  return (params.get("provider") || "").trim();
}

export function buildPoolsHash(provider?: string): string {
  const clean = (provider || "").trim();
  if (!clean) return "#/pools";
  return `#/pools?provider=${encodeURIComponent(clean)}`;
}
