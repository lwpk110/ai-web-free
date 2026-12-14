import { readOrganization, type Organization } from "./conversation.ts";
import { chatModelReason, eligibleChatModels, resolveSelection, type ChatCatalogItem } from "./selection.ts";

// 无渠道的 auto 表示系统路由。目录行始终绑定渠道，包括供应商自己的 auto。
export type ModelChoice = { id: string; provider?: string };
export type Requirements = { images: boolean; tools: boolean };
export type ModelRow = ChatCatalogItem & { ambiguous?: boolean };
export type ModelGroup = { label: string; rows: ModelRow[]; collapsedByDefault?: boolean };
export const strategies = { balanced: "均衡", speed: "极速", quality: "质量优先", quota: "额度优先" } as const;
export type Strategy = keyof typeof strategies;
export type ModelPreferences = {
  strategy: Strategy;
  qualityModel: string;
  quotaModel: string;
  organization: Organization;
  favorites: string[];
  recent: string[];
  hidden: string[];
  order: string[];
  excluded: string[];
  custom: string[];
  names: Record<string, string>;
  agents: Record<string, Requirements & { autoProvider?: string }>;
  defaultChoice: ModelChoice;
};

export const automatic: ModelChoice = { id: "auto" };
export const modelKey = (item: ModelChoice) => JSON.stringify([item.provider, item.id]);
export const modelChoice = ({ id, provider }: ModelChoice): ModelChoice => ({ id, provider });
export const modelName = (row: ModelRow, prefs: ModelPreferences) =>
  prefs.names[modelKey(row)]?.trim() || row.display_name || row.id;

export function effectiveChoice(once: ModelChoice | undefined, session: ModelChoice | undefined,
  agent: string | undefined, global: ModelChoice, agentProvider?: string) {
  const selection = resolveSelection(once?.id, session?.id, agent, global.id);
  const agentChoice = agent && agentProvider ? { id: agent, provider: agentProvider } : undefined;
  const choice = { override: once, session, agent: agentChoice, global }[selection.source];
  return { ...selection, provider: choice?.provider, autoSwitchModel: selection.autoSwitchModel && !choice?.provider };
}

function stringList(value: unknown): string[] {
  return Array.isArray(value) ? [...new Set(value.filter((v) => typeof v === "string" && v.trim()))] : [];
}

export function parsePreferences(raw: string | null): ModelPreferences {
  let data: Partial<ModelPreferences> = {};
  try { data = JSON.parse(raw || "{}") || {}; } catch { /* 损坏的偏好不影响输入和发送 */ }
  const choice = data.defaultChoice;
  return {
    strategy: data.strategy && Object.hasOwn(strategies, data.strategy) ? data.strategy : "balanced",
    qualityModel: typeof data.qualityModel === "string" ? data.qualityModel : "",
    quotaModel: typeof data.quotaModel === "string" ? data.quotaModel : "",
    organization: readOrganization(data.organization),
    favorites: stringList(data.favorites), recent: stringList(data.recent).slice(0, 6),
    hidden: stringList(data.hidden), order: stringList(data.order), excluded: stringList(data.excluded),
    custom: stringList(data.custom),
    names: Object.fromEntries(Object.entries(data.names ?? {}).filter(([, v]) => typeof v === "string")),
    agents: Object.fromEntries(Object.entries(data.agents ?? {}).filter(([, v]) =>
      typeof v?.images === "boolean" && typeof v?.tools === "boolean" && (!v.autoProvider || typeof v.autoProvider === "string"))),
    defaultChoice: typeof choice?.id === "string" && choice.id.trim() &&
      (!choice.provider || typeof choice.provider === "string") ? modelChoice(choice) : automatic,
  };
}

export async function preferenceKey(path: string, admin: string, authorization: string) {
  // 授权串包含可选的团队工作空间后缀。仅保存摘要，避免明文进入持久存储键。
  const bytes = new TextEncoder().encode(JSON.stringify([path, admin, authorization.trim()]));
  const hash = await crypto.subtle.digest("SHA-256", bytes);
  return "chat.models.v2." + Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, "0")).join("");
}

export function loadPreferences(store: Storage, key: string, legacy?: { model: string | null; custom: string[] }) {
  const raw = store.getItem(key);
  const prefs = parsePreferences(raw);
  // 旧值没有身份信息，只交给首次使用默认授权的工作空间，保留原键供旧版页面读取。
  const owner = "chat.models.v2.legacyOwner";
  if (raw === null && legacy && (!store.getItem(owner) || store.getItem(owner) === key)) {
    prefs.custom = stringList(legacy.custom);
    if (legacy.model?.trim()) prefs.defaultChoice = { id: legacy.model.trim() };
    store.setItem(owner, key);
    store.setItem(key, JSON.stringify(prefs));
  }
  return prefs;
}

export function withRecent(prefs: ModelPreferences, key: string) {
  return { ...prefs, recent: [key, ...prefs.recent.filter(k => k !== key)].slice(0, 6) };
}

export function orderedModels(rows: ModelRow[], order: string[]) {
  const rank = new Map(order.map((key, i) => [key, i]));
  return [...rows].sort((a, b) => (rank.get(modelKey(a)) ?? Infinity) - (rank.get(modelKey(b)) ?? Infinity));
}

export function buildRows(catalog: ChatCatalogItem[] | undefined, legacy: string[], custom: string[],
  media: { id: string; provider?: string; category: "image" | "audio" | "chat" | "video" }[]) {
  const channels = new Map<string, Set<string>>();
  for (const item of catalog || []) {
    const group = channels.get(item.id) ?? new Set<string>();
    group.add(item.provider);
    channels.set(item.id, group);
  }
  const rows: ModelRow[] = (catalog || []).map(item => ({
    ...item, ambiguous: (channels.get(item.id)?.size ?? 0) > 1,
  }));
  const seen = new Set(rows.map(row => row.id));
  function add(id: string, provider: string, kind: ModelRow["kind"]) {
    if (seen.has(id)) return;
    seen.add(id);
    rows.push({ id, display_name: id, provider, kind, reason: "permission_unknown",
      availability: "unknown", capabilities: { images: false, tools: false } });
  }
  if (!catalog) legacy.forEach(id => add(id, "旧版目录", "legacy"));
  for (const item of media) {
    if (item.category === "image" || item.category === "audio") {
      add(item.id, item.provider || "专用模型", item.category);
    }
  }
  custom.forEach(id => add(id, "自定义", "custom"));
  return rows;
}

export function modelConflict(row: ModelRow, needs: Requirements) {
  if (row.availability === "unavailable") return chatModelReason(row);
  // 现有请求只支持 ID，绝不把同 ID 的其他渠道冒充为所选渠道。
  if (row.ambiguous) return "渠道冲突，请使用独立别名";
  if (needs.images && !row.capabilities.images) return "需要图像或文件能力";
  if (needs.tools && !row.capabilities.tools) return "需要工具能力";
  return "";
}

export function automaticCandidates(rows: ModelRow[], prefs: ModelPreferences, needs: Requirements) {
  const blocked = new Set([...prefs.hidden, ...prefs.excluded]);
  const allowed = rows.filter(r => !r.kind && !blocked.has(modelKey(r)) && !modelConflict(r, needs));
  return eligibleChatModels(orderedModels(allowed, prefs.order), needs.images, needs.tools);
}

const SEARCH_SEPARATOR_RE = /[-_\s]+/g;
const LONG_TAIL_MODEL_RE = /^(grok-plugins-|imagine-agent-mode|imagine-video-|chatgpt_alpha_model_)/i;
const AVAILABILITY_RANK: Record<ModelRow["availability"], number> = { available: 0, unknown: 1, unavailable: 2 };

export function normalizeModelSearch(value: string) {
  return value.toLowerCase().replace(SEARCH_SEPARATOR_RE, "");
}

export function isLongTailModel(row: ModelRow) {
  return !row.kind && LONG_TAIL_MODEL_RE.test(row.id);
}

function matchesModelQuery(row: ModelRow, prefs: ModelPreferences, rawQuery: string) {
  if (!rawQuery) return true;
  const compactQuery = normalizeModelSearch(rawQuery);
  const fields = [
    row.id,
    row.display_name,
    modelName(row, prefs),
    row.provider,
    row.alias ? "别名" : "",
    row.kind === "image" ? "生图 图像" : row.kind === "audio" ? "语音" : "",
  ];
  return fields.some(value => {
    if (!value) return false;
    const lower = value.toLowerCase();
    return lower.includes(rawQuery) || (compactQuery !== "" && normalizeModelSearch(lower).includes(compactQuery));
  });
}

function sortImageRows(rows: ModelRow[], order: string[]) {
  const rank = new Map(order.map((key, i) => [key, i]));
  return [...rows].sort((a, b) => {
    const ra = rank.get(modelKey(a));
    const rb = rank.get(modelKey(b));
    if (ra !== undefined || rb !== undefined) {
      return (ra ?? Infinity) - (rb ?? Infinity);
    }
    return (AVAILABILITY_RANK[a.availability] ?? 2) - (AVAILABILITY_RANK[b.availability] ?? 2);
  });
}

function splitNonRecommendedGroups(matches: ModelRow[], order: string[], fallbackLabel: string, collapseLongTail: boolean): ModelGroup[] {
  if (matches.length === 0) return [{ label: fallbackLabel, rows: [] }];
  const chatRows: ModelRow[] = [];
  const imageRows: ModelRow[] = [];
  const audioRows: ModelRow[] = [];
  const longTailRows: ModelRow[] = [];
  for (const row of matches) {
    if (row.kind === "image") imageRows.push(row);
    else if (row.kind === "audio") audioRows.push(row);
    else if (isLongTailModel(row)) longTailRows.push(row);
    else chatRows.push(row);
  }
  const groups: ModelGroup[] = [];
  if (chatRows.length) groups.push({ label: "对话模型", rows: chatRows });
  if (imageRows.length) groups.push({ label: "生图模型", rows: sortImageRows(imageRows, order) });
  if (audioRows.length) groups.push({ label: "语音模型", rows: audioRows });
  if (longTailRows.length) groups.push({ label: "扩展与实验模型", rows: longTailRows, collapsedByDefault: collapseLongTail });
  if (groups.length === 1 && !groups[0].collapsedByDefault && fallbackLabel !== "全部") {
    return [{ label: fallbackLabel, rows: groups[0].rows }];
  }
  return groups;
}

export function modelGroups(rows: ModelRow[], prefs: ModelPreferences, query: string,
  provider: string, filter: string, manage: boolean): ModelGroup[] {
  const q = query.trim().toLowerCase();
  const matches = orderedModels(rows, prefs.order).filter(row => {
    const key = modelKey(row);
    if (!manage && prefs.hidden.includes(key)) return false;
    if (provider && provider !== row.provider) return false;
    if (filter === "收藏" && !prefs.favorites.includes(key)) return false;
    if (filter === "生图" && row.kind !== "image") return false;
    if (filter === "识图" && (row.kind || !row.capabilities.images)) return false;
    if (filter === "图像" && row.kind !== "image" && !row.capabilities.images) return false;
    if (filter === "工具" && !row.capabilities.tools) return false;
    return matchesModelQuery(row, prefs, q);
  });
  if (q) return [{ label: "搜索结果", rows: matches }];
  if (filter === "图像") {
    const imageRows = matches.filter(r => r.kind === "image");
    const visionRows = matches.filter(r => r.kind !== "image" && r.capabilities.images);
    const out: ModelGroup[] = [];
    if (imageRows.length) out.push({ label: "生图模型", rows: manage ? imageRows : sortImageRows(imageRows, prefs.order) });
    if (visionRows.length) out.push({ label: "支持识图/传图", rows: visionRows });
    return out.length ? out : [{ label: "图像", rows: [] }];
  }
  if (manage) return [{ label: filter, rows: matches }];
  if (filter === "生图") {
    return [{ label: "生图模型", rows: sortImageRows(matches, prefs.order) }];
  }
  if (filter === "识图") {
    return [{ label: "支持识图/传图", rows: matches }];
  }
  if (filter === "全部" || provider) {
    return splitNonRecommendedGroups(matches, prefs.order, provider ? filter : "全部", false);
  }
  if (filter !== "推荐") return [{ label: filter, rows: matches }];
  const rest = new Map(matches.map(row => [modelKey(row), row]));
  const take = (keys: string[]) => keys.flatMap(key => {
    const row = rest.get(key);
    rest.delete(key);
    return row ? [row] : [];
  });
  const favorites = take(prefs.favorites);
  const recent = take(prefs.recent);
  const remaining = [...rest.values()];
  const chatRows: ModelRow[] = [];
  const imageRows: ModelRow[] = [];
  const audioRows: ModelRow[] = [];
  const longTailRows: ModelRow[] = [];
  for (const row of remaining) {
    if (row.kind === "image") imageRows.push(row);
    else if (row.kind === "audio") audioRows.push(row);
    else if (isLongTailModel(row)) longTailRows.push(row);
    else chatRows.push(row);
  }
  const groups: ModelGroup[] = [
    { label: "收藏", rows: favorites },
    { label: "最近使用", rows: recent },
  ];
  const hasSecondary = imageRows.length > 0 || audioRows.length > 0 || longTailRows.length > 0;
  if (chatRows.length || !hasSecondary) {
    groups.push({ label: hasSecondary ? "对话模型" : "其他模型", rows: chatRows });
  }
  if (imageRows.length) {
    groups.push({ label: "生图模型", rows: sortImageRows(imageRows, prefs.order) });
  }
  if (audioRows.length) {
    groups.push({ label: "语音模型", rows: audioRows });
  }
  if (longTailRows.length) {
    groups.push({ label: "扩展与实验模型", rows: longTailRows, collapsedByDefault: true });
  }
  return groups;
}

export type ModelPolicy = {
  rows: ModelRow[];
  prefs: ModelPreferences;
  needs: Requirements;
  unavailable?: string;
  requireAvailable?: boolean;
};

export function checkSelection(policy: ModelPolicy, choice: ModelChoice) {
  const { rows, needs, prefs } = policy;
  const candidates = automaticCandidates(rows, prefs, needs);
  const placeholder = !policy.requireAvailable && (choice.provider === "自定义" || choice.provider === "旧版目录");
  const row = rows.find(r => r.id === choice.id && (!choice.provider || placeholder || choice.provider === r.provider));
  const automatic = choice.id === "auto" && !choice.provider;
  let conflict = policy.unavailable || "";
  if (!conflict && automatic && !candidates.length) {
    conflict = "没有符合条件的自动候选，请调整候选范围或手动选模";
  } else if (!conflict && !automatic) {
    if (row) conflict = modelConflict(row, needs);
    else if (choice.provider || needs.images || needs.tools) conflict = "目录中找不到符合要求的模型，请更换模型";
    if (!conflict && policy.requireAvailable && (!row || row.availability !== "available" || row.kind)) {
      conflict = "无法确认模型权限，请刷新目录或更换模型";
    }
  }
  return { candidates, conflict, row, automatic };
}

export function autoRouteHint(autoConflict: string, error: string | undefined, candidateCount: number) {
  if (!autoConflict) return `由系统按意图选择 · ${candidateCount} 个对话候选`;
  if (error && autoConflict === error) return "目录暂未就绪，恢复后可自动选择";
  return autoConflict;
}

export function isCatalogBlocked(catalog: ChatCatalogItem[] | undefined, error?: string, accessDenied?: boolean) {
  return !!accessDenied || (!!error && (!catalog || catalog.length === 0));
}

export type PendingChoice = { choice: ModelChoice; token: string };
export function consumeChoice(pending: PendingChoice | undefined, completedToken?: string) {
  return pending && pending.token === completedToken ? undefined : pending;
}
