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
      return "Mihomo 多端";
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

export interface ProxyNodeAuxiliaryInfo {
  primaryName: string;
  hostPort: string;
  portLabel: string;
  addressSummary: string;
  visualState: ProxyVisualState;
  stateLabel: string;
  isMultiport: boolean;
}

/**
 * 统一构造节点「名称为主、端口/地址与状态为辅」的展示信息，供号池绑定选择器与代理中心复用。
 */
export function getProxyNodeAuxiliaryInfo(node: ProxyNodeStatus): ProxyNodeAuxiliaryInfo {
  const primaryName = getProxyDisplayName(node);
  const hostPort = extractProxyHostPort(node.url);
  const port = extractProxyPort(node);
  const portLabel = port > 0 ? `:${port}` : hostPort;
  const isMultiport = node.source === "clash_sub";
  const addressSummary =
    isMultiport && port > 0
      ? hostPort && hostPort !== `:${port}`
        ? `端口 :${port} · ${hostPort}`
        : `端口 :${port}`
      : hostPort || node.url;
  const visualState = getProxyVisualState(node);
  return {
    primaryName,
    hostPort,
    portLabel,
    addressSummary,
    visualState,
    stateLabel: PROXY_STATE_LABEL[visualState],
    isMultiport,
  };
}

export function getLatencyColorClass(latencyMs?: number): string {
  if (!latencyMs || latencyMs <= 0) return "z-text-muted";
  if (latencyMs < 400) return "text-emerald-600 dark:text-emerald-400";
  if (latencyMs < 1200) return "text-amber-600 dark:text-amber-400";
  return "text-red-600 dark:text-red-400";
}

/** 代理节点面向用户的 5 种视觉状态（与后端 NodeStatus.DisplayState 一一对应）。 */
export type ProxyVisualState = "disabled" | "cooling" | "failed" | "unchecked" | "healthy";

export const PROXY_STATE_LABEL: Record<ProxyVisualState, string> = {
  disabled: "已停用",
  cooling: "熔断冷却",
  failed: "测活异常",
  unchecked: "未检测",
  healthy: "在线可用",
};

/**
 * 派生节点的视觉状态。后端 status=active 只代表节点在调度池内（参与请求调度），
 * 并不代表连通性正常：只有「已启用、未熔断且最近一次测活通过」才显示为在线可用。
 */
export function getProxyVisualState(node: ProxyNodeStatus): ProxyVisualState {
  if (node.status === "disabled" || node.enabled === false) return "disabled";
  if (node.status === "cooling") return "cooling";
  if (node.health) {
    if (node.health === "healthy") return "healthy";
    if (node.health === "failed") return "failed";
    return "unchecked";
  }
  // 兼容未返回 health 字段的旧后端：有错误即异常；既无检测时间也无延迟视为未检测
  if (node.last_error) return "failed";
  if (!node.last_checked && !(node.latency_ms > 0)) return "unchecked";
  return "healthy";
}

/** 读取汇总中的「在线可用」节点数（旧后端无 healthy 字段时回退到调度口径 active）。 */
export function getSummaryHealthy(summary?: { healthy?: number; active: number }): number {
  return summary?.healthy ?? summary?.active ?? 0;
}

export type ProxyErrorKind = "" | "refused" | "dial_timeout" | "invalid_url" | "waf" | "upstream";

export interface ProxyErrorExplanation {
  kind: ProxyErrorKind;
  /** 面向用户的简明中文原因；无法归类时为空字符串 */
  hint: string;
}

/**
 * 将测活原始错误归类并给出中文原因提示。原始错误文本由调用方保留用于排障。
 * - refused：本地代理端口未监听（Mihomo / Clash 等代理服务未启动）——这是最容易被误读的一类错误
 */
export function explainProxyError(lastError?: string): ProxyErrorExplanation {
  const raw = (lastError || "").trim();
  const lower = raw.toLowerCase();
  if (!lower) return { kind: "", hint: "" };
  if (lower.includes("invalid proxy url")) {
    return { kind: "invalid_url", hint: "代理地址格式无效，请检查协议与主机端口" };
  }
  if (lower.includes("proxy dial failed")) {
    if (
      lower.includes("actively refused") ||
      lower.includes("connection refused") ||
      lower.includes("econnrefused")
    ) {
      return {
        kind: "refused",
        hint: "本地代理端口未监听，请确认 Mihomo 或对应代理服务已启动",
      };
    }
    if (lower.includes("timeout") || lower.includes("timed out") || lower.includes("did not properly respond")) {
      return { kind: "dial_timeout", hint: "代理端口连接超时，请确认代理服务地址与防火墙放行" };
    }
    return { kind: "dial_timeout", hint: "无法连接代理入口，请确认代理服务已启动且地址端口正确" };
  }
  if (lower.includes("waf") || lower.includes("cloudflare")) {
    return { kind: "waf", hint: "代理入口可达，但出口 IP 被 Cloudflare 风控拦截" };
  }
  if (lower.includes("upstream reachability failed")) {
    if (lower.includes(": eof") || lower.includes("unexpected eof")) {
      return {
        kind: "upstream",
        hint: "代理入口可达，但上游连接被中断（EOF）。若本机开启了 Clash Verge 等 TUN 代理，请重新同步或重启 Mihomo 以绑定物理出口网卡绕过嵌套代理",
      };
    }
    return { kind: "upstream", hint: "代理入口可达，但经该代理访问校验端点失败（出口不可用或网络受限）" };
  }
  return { kind: "", hint: "" };
}

/** Mihomo Controller 已检测且不可达（未启动）。未检测或可达时返回 false。 */
export function isMihomoUnreachable(status?: { reachable: boolean } | null): boolean {
  return Boolean(status) && status?.reachable === false;
}

/** 归纳多端口节点的本地监听范围，例如 `127.0.0.1:20001..20020`；端口无法解析时返回空字符串。 */
export function describeMultiportRange(nodes: ProxyNodeStatus[]): string {
  let host = "";
  let min = 0;
  let max = 0;
  for (const node of nodes) {
    const port = extractProxyPort(node);
    if (port <= 0) continue;
    if (!host) {
      try {
        host = new URL(node.url).hostname;
      } catch {
        host = "";
      }
    }
    min = min > 0 ? Math.min(min, port) : port;
    max = Math.max(max, port);
  }
  if (!host || max <= 0) return "";
  return min === max ? `${host}:${min}` : `${host}:${min}..${max}`;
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
  isProbeFailed: boolean;
  isInactiveOrRemoved: boolean;
  hasProxyIssue: boolean;
  issueReason: "" | "unbound" | "inactive" | "cooling" | "failed";
  warningText?: string;
  latencyMs: number;
  searchHaystack: string;
}

export function hasAccountProxyIssue(
  proxyUrl: string | undefined,
  activeNodeMap: Map<string, ProxyNodeStatus>,
  allNodeMap?: Map<string, ProxyNodeStatus>,
  multiportEnabled?: boolean
): { hasIssue: boolean; reason: "" | "unbound" | "inactive" | "cooling" | "failed" } {
  const info = formatAccountProxyDisplay(proxyUrl, activeNodeMap, allNodeMap, multiportEnabled);
  return {
    hasIssue: info.hasProxyIssue,
    reason: info.issueReason,
  };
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
      isProbeFailed: false,
      isInactiveOrRemoved: false,
      hasProxyIssue: true,
      issueReason: "unbound",
      latencyMs: 0,
      searchHaystack: "直连 direct 未绑定",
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
  const visualState = activeNode ? getProxyVisualState(activeNode) : undefined;
  const isCooling = activeNode?.status === "cooling";
  const isProbeFailed = visualState === "failed";
  if (isCooling && !warningText) {
    warningText = "代理熔断冷却中";
  } else if (isProbeFailed && !warningText) {
    warningText = "代理测活异常";
  }

  const issueReason: "" | "unbound" | "inactive" | "cooling" | "failed" = isInactiveOrRemoved
    ? "inactive"
    : isCooling
      ? "cooling"
      : isProbeFailed
        ? "failed"
        : "";
  const hasProxyIssue = issueReason !== "";

  // 优先展示节点名称（如「美国1」），其次展示地区+端口，最后回退到 host:port
  let shortLabel = hostPort;
  if (nodeName) {
    const needsFlag = Boolean(regionInfo?.flag && !nodeName.includes(regionInfo.flag));
    shortLabel = needsFlag && regionInfo ? `${regionInfo.flag} ${nodeName}` : nodeName;
  } else if (regionInfo) {
    shortLabel = port > 0 ? `${regionInfo.flag} ${regionInfo.code} :${port}` : `${regionInfo.flag} ${regionInfo.code}`;
  }

  const fullParts = [
    nodeName,
    regionInfo ? `${regionInfo.flag} ${regionInfo.name} (${regionInfo.code})` : "",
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
    warningText || "",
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
    isProbeFailed,
    isInactiveOrRemoved,
    hasProxyIssue,
    issueReason,
    warningText,
    latencyMs: activeNode?.latency_ms || dbNode?.latency_ms || 0,
    searchHaystack,
  };
}

export function dispatchProxyUpdated(): void {
  window.dispatchEvent(new Event("proxy-updated"));
  window.dispatchEvent(new Event("pool-updated"));
}
