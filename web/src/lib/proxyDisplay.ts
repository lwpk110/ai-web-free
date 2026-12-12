import type { ProxyNodeStatus } from "../api/client";

export interface RegionInfo {
  code: string;
  flag: string;
  name: string;
}

export const REGION_CATALOG: RegionInfo[] = [
  { code: "US", flag: "🇺🇸", name: "美国" },
  { code: "JP", flag: "🇯🇵", name: "日本" },
  { code: "SG", flag: "🇸🇬", name: "新加坡" },
  { code: "TW", flag: "🇹🇼", name: "台湾" },
  { code: "KR", flag: "🇰🇷", name: "韩国" },
  { code: "UK", flag: "🇬🇧", name: "英国" },
  { code: "DE", flag: "🇩🇪", name: "德国" },
  { code: "NL", flag: "🇳🇱", name: "荷兰" },
  { code: "CA", flag: "🇨🇦", name: "加拿大" },
  { code: "AU", flag: "🇦🇺", name: "澳大利亚" },
  { code: "FR", flag: "🇫🇷", name: "法国" },
  { code: "HK", flag: "🇭🇰", name: "香港" },
  { code: "MO", flag: "🇲🇴", name: "澳门" },
  { code: "CN", flag: "🇨🇳", name: "中国" },
  { code: "RU", flag: "🇷🇺", name: "俄罗斯" },
  { code: "OTHER", flag: "🌐", name: "其他" },
];

const REGION_MAP = new Map<string, RegionInfo>(
  REGION_CATALOG.map((r) => [r.code, r])
);

export function normalizeRegionCode(code?: string): string {
  const clean = (code || "").trim().toUpperCase();
  if (!clean) return "";
  if (clean === "GB") return "UK";
  return clean;
}

export function getRegionInfo(code?: string): RegionInfo | null {
  const norm = normalizeRegionCode(code);
  if (!norm) return null;
  const known = REGION_MAP.get(norm);
  if (known) return known;
  return { code: norm, flag: "🌐", name: norm };
}

export function getEffectiveNodeRegion(node: ProxyNodeStatus): string {
  return normalizeRegionCode(node.region || node.detected_region || "");
}

export function maskProxyURL(raw?: string): string {
  const clean = (raw || "").trim();
  if (!clean) return "";
  try {
    const u = new URL(clean);
    const auth = u.username || u.password ? "***@" : "";
    return `${u.protocol}//${auth}${u.host}`;
  } catch {
    return clean;
  }
}

export function extractProxyHostPort(raw?: string): string {
  const clean = (raw || "").trim();
  if (!clean) return "";
  try {
    return new URL(clean).host || clean;
  } catch {
    return clean.replace(/^[a-z0-9+.-]+:\/\//i, "");
  }
}

export function extractProxyPort(node: ProxyNodeStatus): number {
  if (node.port && node.port > 0) return node.port;
  try {
    const p = Number(new URL(node.url).port);
    return Number.isFinite(p) && p > 0 ? p : 0;
  } catch {
    return 0;
  }
}

export function getProxySourceLabel(source?: string): string {
  switch (source) {
    case "clash_sub":
      return "多端";
    case "env_seed":
      return "全局";
    default:
      return "手动";
  }
}

export function getProxyDisplayName(node: ProxyNodeStatus): string {
  if (node.node_name && node.node_name.trim()) {
    return node.node_name.trim();
  }
  if (node.remark && node.remark.trim()) {
    return node.remark.trim();
  }
  const hostPort = extractProxyHostPort(node.url);
  return hostPort || node.url;
}

export function getLatencyColorClass(latencyMs?: number): string {
  if (!latencyMs || latencyMs <= 0) return "z-text-muted";
  if (latencyMs < 400) return "text-emerald-600 dark:text-emerald-400";
  if (latencyMs < 1200) return "text-amber-600 dark:text-amber-400";
  return "text-red-600 dark:text-red-400";
}

export interface AccountProxyDisplayInfo {
  isDirect: boolean;
  shortLabel: string;
  fullTitle: string;
  regionFlag: string;
  regionCode: string;
  nodeName: string;
  portLabel: string;
  isCooling: boolean;
  isInactiveOrRemoved: boolean;
  warningText?: string;
  latencyMs: number;
  searchHaystack: string;
}

export function formatAccountProxyDisplay(
  proxyUrl: string | undefined,
  activeNodeMap: Map<string, ProxyNodeStatus>,
  allNodeMap?: Map<string, ProxyNodeStatus>,
  multiportEnabled?: boolean
): AccountProxyDisplayInfo {
  const clean = (proxyUrl || "").trim();
  if (!clean) {
    return {
      isDirect: true,
      shortLabel: "直连",
      fullTitle: "直连出口（未绑定代理）",
      regionFlag: "",
      regionCode: "",
      nodeName: "",
      portLabel: "",
      isCooling: false,
      isInactiveOrRemoved: false,
      latencyMs: 0,
      searchHaystack: "直连 direct",
    };
  }

  const activeNode = activeNodeMap.get(clean);
  const dbNode = activeNode || allNodeMap?.get(clean);
  const hostPort = extractProxyHostPort(clean);
  const port = dbNode ? extractProxyPort(dbNode) : 0;
  const portLabel = port > 0 ? `:${port}` : hostPort;

  const regionCode = dbNode ? getEffectiveNodeRegion(dbNode) : "";
  const regionInfo = getRegionInfo(regionCode);
  const nodeName = dbNode?.node_name?.trim() || dbNode?.remark?.trim() || "";

  let isInactiveOrRemoved = false;
  let warningText: string | undefined;
  if (!activeNode) {
    isInactiveOrRemoved = true;
    if (dbNode?.source === "clash_sub" && multiportEnabled === false) {
      warningText = "所属多端代理已停用";
    } else if (dbNode && dbNode.enabled === false) {
      warningText = "绑定代理已停用";
    } else if (activeNodeMap.size > 0) {
      warningText = "节点不在当前运行池";
    }
  }
  const isCooling = activeNode?.status === "cooling";
  if (isCooling && !warningText) {
    warningText = "代理熔断冷却中";
  }

  let shortLabel = hostPort;
  if (regionInfo) {
    shortLabel = port > 0 ? `${regionInfo.flag} ${regionInfo.code} :${port}` : `${regionInfo.flag} ${regionInfo.code}`;
  } else if (nodeName) {
    shortLabel = nodeName.slice(0, 14);
  }

  const fullParts = [
    regionInfo ? `${regionInfo.flag} ${regionInfo.name} (${regionInfo.code})` : "",
    nodeName,
    maskProxyURL(clean),
    activeNode?.latency_ms ? `${activeNode.latency_ms}ms` : "",
    warningText || "",
  ].filter(Boolean);

  const searchHaystack = [
    clean,
    hostPort,
    port > 0 ? String(port) : "",
    nodeName,
    regionCode,
    regionInfo?.name || "",
    dbNode?.remark || "",
  ]
    .join(" ")
    .toLowerCase();

  return {
    isDirect: false,
    shortLabel,
    fullTitle: fullParts.join(" · "),
    regionFlag: regionInfo?.flag || "",
    regionCode,
    nodeName,
    portLabel,
    isCooling,
    isInactiveOrRemoved,
    warningText,
    latencyMs: activeNode?.latency_ms || dbNode?.latency_ms || 0,
    searchHaystack,
  };
}

export function dispatchProxyUpdated(): void {
  window.dispatchEvent(new Event("proxy-updated"));
  window.dispatchEvent(new Event("pool-updated"));
}
