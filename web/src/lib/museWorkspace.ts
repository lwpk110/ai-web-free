/**
 * ADR-0028 Muse 双场景旁聊隔离、标准化 Workspace 路径推导、文件分组与主聊容量纯函数模块。
 * 保持零 React / DOM 依赖，便于 MuseChatModal、VideoStudio、ShortDramaStudio 与 Node 单元测试共用。
 */

import type {
  MuseBindingsResponse,
  MuseChatSession,
  MuseChatVideo,
  MuseRolloverConfig,
  MuseSessionBinding,
  MuseWorkspaceFile,
  VideoTask,
} from "../api/client";

export type MuseScopeType = "drama_episode" | "studio_batch" | "studio_task";

export interface MuseScopeContext {
  scopeType?: MuseScopeType;
  scopeKey?: string;
  seriesId?: string;
  projectId?: string;
  projectTitle?: string;
  episodeId?: string;
  episodeNumber?: number;
  shotId?: string;
  shotIndex?: number;
  batchId?: string;
  rootTaskId?: string;
  taskId?: string;
  workspaceDir?: string;
  bindingId?: string;
  requiredVaultAssetIds?: string[];
  initialWorkspaceRefs?: string[];
  syncToDrama?: boolean;
}

export interface ResolvedMuseScope {
  scopeType: MuseScopeType;
  scopeKey: string;
  workspaceDir: string;
  sandboxDir: string;
  seriesId?: string;
  projectId?: string;
  projectTitle?: string;
  episodeId?: string;
  episodeNumber?: number;
  shotId?: string;
  shotIndex?: number;
  batchId?: string;
  rootTaskId?: string;
  displayLabel: string;
}

export interface MuseWorkspaceFileGroup {
  group: string;
  label: string;
  files: MuseWorkspaceFile[];
}

export interface MuseMasterCapacitySummary {
  usedMessages: number;
  maxMessages: number;
  usedShots: number;
  maxShots: number;
  lastSeq: number;
  maxSeq: number;
  percent: number;
  nearLimit: boolean;
  summaryText: string;
}

export interface MuseProtocolBadgeInfo {
  level: string;
  mode: string;
  label: string;
  isDegraded: boolean;
  tone: "emerald" | "amber" | "zinc";
  title: string;
}

/**
 * 与后端 provider.SanitizeMuseWorkspaceSegment 严格对齐：
 * 仅允许 [a-zA-Z0-9._-]，禁止连续 ".." 与路径穿越，最长 64 字符。
 */
export function sanitizeMuseWorkspaceSegment(raw: string | undefined, fallback: string): string {
  const trimmed = (raw || "").trim();
  if (!trimmed) return fallback;
  let out = "";
  let prevUnderscore = false;
  for (const ch of trimmed) {
    const allowed =
      (ch >= "a" && ch <= "z") ||
      (ch >= "A" && ch <= "Z") ||
      (ch >= "0" && ch <= "9") ||
      ch === "." ||
      ch === "_" ||
      ch === "-";
    if (allowed) {
      out += ch;
      prevUnderscore = false;
    } else if (!prevUnderscore) {
      out += "_";
      prevUnderscore = true;
    }
  }
  out = out.replace(/^[._-]+|[._-]+$/g, "");
  while (out.includes("..")) {
    out = out.replace(/\.\./g, "_");
  }
  out = out.replace(/^[._-]+|[._-]+$/g, "");
  if (out.length > 64) {
    out = out.slice(0, 64).replace(/[._-]+$/g, "");
  }
  return out || fallback;
}

export function normalizeMuseWorkspaceDir(rawDir?: string): string {
  const trimmed = (rawDir || "").trim();
  if (!trimmed) return "";
  let norm = trimmed.replace(/^sandbox:\/\//i, "/");
  if (!norm.startsWith("/")) {
    norm = `/${norm}`;
  }
  norm = norm.replace(/^\/home\/hatch\/workspace(?=\/|$)/i, "/workspace");
  norm = norm.replace(/\/+$/, "");
  if (!norm.startsWith("/workspace/")) {
    return "";
  }
  const segs = norm
    .slice("/workspace/".length)
    .split("/")
    .filter((s) => s.trim() !== "");
  if (segs.length === 0) return "";
  const cleaned: string[] = [];
  for (const seg of segs) {
    if (seg === "." || seg === "..") return "";
    cleaned.push(sanitizeMuseWorkspaceSegment(seg, "item"));
  }
  return `/workspace/${cleaned.join("/")}`;
}

export function toSandboxWorkspaceUri(rawPath?: string): string {
  const trimmed = (rawPath || "").trim();
  if (!trimmed) return "";
  if (trimmed.toLowerCase().startsWith("sandbox://")) {
    return trimmed;
  }
  const stripped = trimmed.replace(/^\/+/, "");
  if (!stripped) return "";
  return `sandbox://${stripped}`;
}

export function formatEpisodeSegment(episodeNumber?: number, projectId?: string, explicitEpisodeId?: string): string {
  const explicit = (explicitEpisodeId || "").trim();
  if (explicit) return sanitizeMuseWorkspaceSegment(explicit, "ep01");
  if (typeof episodeNumber === "number" && episodeNumber > 0) {
    return `ep${String(Math.floor(episodeNumber)).padStart(2, "0")}`;
  }
  if ((projectId || "").trim()) {
    return sanitizeMuseWorkspaceSegment(projectId, "ep01");
  }
  return "ep01";
}

/**
 * 合并显式 scopeContext 与 anchorTask 信息，解析出与后端 ResolveMuseScope 一致的隔离作用域。
 * 若两者都缺乏足够标识，则返回 null（保持自由对话模式）。
 */
export function resolveMuseScopeContext(
  scopeContext?: MuseScopeContext | null,
  anchorTask?: VideoTask | null,
): ResolvedMuseScope | null {
  const rawScopeKey = (scopeContext?.scopeKey || "").trim();
  const seriesRaw = (scopeContext?.seriesId || anchorTask?.series_id || "").trim();
  const projectId = (scopeContext?.projectId || anchorTask?.project_id || "").trim();
  const projectTitle = (scopeContext?.projectTitle || anchorTask?.project_title || "").trim();
  const episodeRaw = (scopeContext?.episodeId || anchorTask?.episode_id || "").trim();
  const episodeNumber = scopeContext?.episodeNumber;
  const shotId = (scopeContext?.shotId || anchorTask?.shot_id || "").trim();
  const shotIndex = scopeContext?.shotIndex || anchorTask?.shot_index;
  const batchId = (scopeContext?.batchId || anchorTask?.batch_id || "").trim();
  const rootTaskId = (
    scopeContext?.rootTaskId ||
    anchorTask?.root_task_id ||
    scopeContext?.taskId ||
    anchorTask?.task_id ||
    ""
  ).trim();
  const explicitWorkspaceDir = normalizeMuseWorkspaceDir(
    scopeContext?.workspaceDir || anchorTask?.muse_workspace_dir,
  );

  const hasAnySignal = Boolean(
    rawScopeKey ||
      scopeContext?.scopeType ||
      seriesRaw ||
      projectId ||
      episodeRaw ||
      (episodeNumber && episodeNumber > 0) ||
      batchId ||
      rootTaskId ||
      explicitWorkspaceDir,
  );
  if (!hasAnySignal) return null;

  let scopeType: MuseScopeType | undefined = scopeContext?.scopeType;
  if (!scopeType) {
    if (rawScopeKey.startsWith("drama:")) {
      scopeType = "drama_episode";
    } else if (rawScopeKey.startsWith("studio:batch:")) {
      scopeType = "studio_batch";
    } else if (rawScopeKey.startsWith("studio:task:")) {
      scopeType = "studio_task";
    } else if (seriesRaw || projectId || episodeRaw || (episodeNumber && episodeNumber > 0)) {
      scopeType = "drama_episode";
    } else if (batchId) {
      scopeType = "studio_batch";
    } else {
      scopeType = "studio_task";
    }
  }

  if (scopeType === "drama_episode") {
    let sRaw = seriesRaw;
    let eRaw = episodeRaw;
    if ((!sRaw || !eRaw) && rawScopeKey.startsWith("drama:")) {
      const parts = rawScopeKey.slice("drama:".length).split(":");
      if (!sRaw && parts[0]) sRaw = parts[0];
      if (!eRaw && parts[1]) eRaw = parts[1];
    }
    if (!sRaw) {
      sRaw = projectId ? `proj_${projectId}` : "default_series";
    }
    const seriesSeg = sanitizeMuseWorkspaceSegment(sRaw, "series");
    const epSeg = formatEpisodeSegment(episodeNumber, projectId, eRaw);
    const scopeKey = `drama:${seriesSeg}:${epSeg}`;
    const workspaceDir = explicitWorkspaceDir || `/workspace/drama/${seriesSeg}/${epSeg}`;
    const titlePrefix = projectTitle || seriesSeg;
    const shotSuffix =
      shotIndex && shotIndex > 0
        ? ` · 第${shotIndex}镜`
        : shotId
          ? ` · ${shotId}`
          : "";
    return {
      scopeType,
      scopeKey,
      workspaceDir,
      sandboxDir: toSandboxWorkspaceUri(workspaceDir),
      seriesId: seriesSeg,
      projectId: projectId || undefined,
      projectTitle: projectTitle || undefined,
      episodeId: epSeg,
      episodeNumber: episodeNumber && episodeNumber > 0 ? episodeNumber : undefined,
      shotId: shotId || undefined,
      shotIndex: shotIndex && shotIndex > 0 ? shotIndex : undefined,
      batchId: batchId || undefined,
      rootTaskId: rootTaskId || undefined,
      displayLabel: `${titlePrefix} (${epSeg}${shotSuffix})`,
    };
  }

  if (scopeType === "studio_batch") {
    let bRaw = batchId;
    if (!bRaw && rawScopeKey.startsWith("studio:batch:")) {
      bRaw = rawScopeKey.slice("studio:batch:".length);
    }
    const batchSeg = sanitizeMuseWorkspaceSegment(bRaw || rootTaskId, "default_batch");
    const scopeKey = `studio:batch:${batchSeg}`;
    const workspaceDir = explicitWorkspaceDir || `/workspace/studio/${batchSeg}`;
    return {
      scopeType,
      scopeKey,
      workspaceDir,
      sandboxDir: toSandboxWorkspaceUri(workspaceDir),
      projectId: projectId || undefined,
      projectTitle: projectTitle || undefined,
      batchId: batchSeg,
      rootTaskId: rootTaskId || undefined,
      displayLabel: `批次 ${batchSeg}`,
    };
  }

  let tRaw = rootTaskId;
  if (!tRaw && rawScopeKey.startsWith("studio:task:")) {
    tRaw = rawScopeKey.slice("studio:task:".length);
  }
  const taskSeg = sanitizeMuseWorkspaceSegment(tRaw, "default_task");
  const scopeKey = `studio:task:${taskSeg}`;
  const workspaceDir = explicitWorkspaceDir || `/workspace/studio/${taskSeg}`;
  return {
    scopeType: "studio_task",
    scopeKey,
    workspaceDir,
    sandboxDir: toSandboxWorkspaceUri(workspaceDir),
    projectId: projectId || undefined,
    projectTitle: projectTitle || undefined,
    rootTaskId: taskSeg,
    displayLabel: `任务 ${taskSeg.slice(0, 14)}`,
  };
}

const WORKSPACE_GROUP_ORDER: Array<{ key: string; label: string }> = [
  { key: "manifest", label: "清单索引 (manifest.md)" },
  { key: "refs", label: "参考素材 (refs/)" },
  { key: "finals", label: "已定稿成片 (finals/)" },
  { key: "shots", label: "分镜过程试片 (shots/)" },
  { key: "takes", label: "微调过程试片 (takes/)" },
  { key: "other", label: "其他文件" },
];

export function groupMuseWorkspaceFiles(files: MuseWorkspaceFile[]): MuseWorkspaceFileGroup[] {
  const buckets = new Map<string, MuseWorkspaceFile[]>();
  for (const f of files || []) {
    if (!f || f.is_dir) continue;
    const rawGroup = (f.group || "").trim().toLowerCase();
    const key = WORKSPACE_GROUP_ORDER.some((g) => g.key === rawGroup) ? rawGroup : "other";
    const list = buckets.get(key) || [];
    list.push(f);
    buckets.set(key, list);
  }
  const groups: MuseWorkspaceFileGroup[] = [];
  for (const spec of WORKSPACE_GROUP_ORDER) {
    const items = buckets.get(spec.key);
    if (items && items.length > 0) {
      groups.push({ group: spec.key, label: spec.label, files: items });
    }
  }
  return groups;
}

export function resolveActiveMuseBinding(
  data: MuseBindingsResponse | null | undefined,
  opts: {
    selectedSessionId?: string;
    preferredBindingId?: string;
    shotId?: string;
    strictSessionMatch?: boolean;
  } = {},
): MuseSessionBinding | null {
  if (!data) return null;
  const all: MuseSessionBinding[] = [];
  if (data.master) all.push(data.master);
  for (const s of data.sidechats || []) all.push(s);
  for (const r of data.rollover_chain || []) {
    if (!all.some((x) => x.id === r.id)) all.push(r);
  }

  const prefId = (opts.preferredBindingId || "").trim();
  if (prefId) {
    const byId = all.find((b) => b.id === prefId);
    if (byId) return byId;
  }

  const sessId = (opts.selectedSessionId || "").trim();
  if (sessId) {
    const bySession = all.find((b) => b.upstream_session_id === sessId);
    if (bySession) return bySession;
    if (opts.strictSessionMatch) return null;
  }

  const shotId = (opts.shotId || "").trim();
  if (shotId) {
    const activeShotSidechat = (data.sidechats || []).find(
      (s) => s.shot_id === shotId && s.status === "active",
    );
    if (activeShotSidechat) return activeShotSidechat;
    const latestShotSidechat = (data.sidechats || []).find((s) => s.shot_id === shotId);
    if (latestShotSidechat) return latestShotSidechat;
  }

  const activeSidechat = (data.sidechats || []).find((s) => s.status === "active");
  if (activeSidechat) return activeSidechat;

  if (data.master) return data.master;
  return all[0] || null;
}

export function isMuseBindingReadOnly(
  binding?: MuseSessionBinding | null,
  session?: MuseChatSession | null,
): boolean {
  if (binding) {
    const st = (binding.status || "").toLowerCase();
    if (st === "archived" || st === "rolled_over" || st === "archiving") {
      return true;
    }
  }
  if (session) {
    if (session.archived) return true;
    if (session.can_send_messages === false) return true;
  }
  return false;
}

export function computeMasterCapacity(
  master?: MuseSessionBinding | null,
  cfg?: MuseRolloverConfig | null,
): MuseMasterCapacitySummary | null {
  if (!master || master.role !== "master") return null;
  const maxMessages = cfg?.max_messages && cfg.max_messages > 0 ? cfg.max_messages : 40;
  const maxShots = cfg?.max_shots && cfg.max_shots > 0 ? cfg.max_shots : 12;
  const maxSeq = cfg?.max_seq && cfg.max_seq > 0 ? cfg.max_seq : 120;

  const usedMessages = Math.max(0, master.message_count || 0);
  const usedShots = Math.max(0, master.shot_count || 0);
  const lastSeq = Math.max(0, master.last_seq || 0);

  const ratios = [
    usedMessages / maxMessages,
    usedShots / maxShots,
    lastSeq / maxSeq,
  ];
  const peak = Math.max(...ratios, 0);
  const percent = Math.min(100, Math.round(peak * 100));
  const nearLimit = peak >= 0.75;

  const parts = [`${usedMessages}/${maxMessages} 条`];
  if (usedShots > 0 || master.scope_type === "drama_episode") {
    parts.push(`${usedShots}/${maxShots} 镜`);
  }
  if (lastSeq > 0) {
    parts.push(`seq ${lastSeq}/${maxSeq}`);
  }
  parts.push("自动滚动");

  return {
    usedMessages,
    maxMessages,
    usedShots,
    maxShots,
    lastSeq,
    maxSeq,
    percent,
    nearLimit,
    summaryText: parts.join(" · "),
  };
}

export function describeMuseProtocolMode(
  protocolMode?: string,
  protocolLevel?: string,
): MuseProtocolBadgeInfo {
  const mode = (protocolMode || "").trim().toLowerCase();
  const level = (protocolLevel || "").trim().toUpperCase();

  if (level === "L4" || mode === "legacy_primary") {
    return {
      level: "L4",
      mode: mode || "legacy_primary",
      label: "L4 兼容主聊",
      isDegraded: true,
      tone: "amber",
      title: "上游不支持创建子线程，已自动回退至兼容主聊 + 锚点过滤模式",
    };
  }
  if (level === "L3") {
    return {
      level: "L3",
      mode: mode || "degraded_thread",
      label: mode === "degraded_thread" ? "L3 独立线程·DOM上传" : "L3 DOM上传/虚拟目录",
      isDegraded: true,
      tone: "amber",
      title: "Noise FS 写/列举不可用，已自动降级为 DOM 上传与本地虚拟目录树",
    };
  }
  if (level === "L2" || mode === "degraded_thread") {
    return {
      level: "L2",
      mode: mode || "degraded_thread",
      label: "独立线程模式",
      isDegraded: true,
      tone: "amber",
      title: "已自动降级为独立轻量 Thread + 标准化 Workspace 目录引用，业务语义完全一致",
    };
  }
  return {
    level: level || "L1",
    mode: mode || "native_sidechat",
    label: "L1 原生旁聊",
    isDegraded: false,
    tone: "emerald",
    title: "原生旁聊与 Noise-FS Workspace 全能力就绪",
  };
}

/**
 * 严格保持既有三级视频预览优先级：本地缓存 (local_url) → 七牛云 (storage_url) → Muse 远程（需物化）。
 */
export function resolveMuseVideoPreviewUrl(video?: MuseChatVideo | null): {
  playableUrl: string;
  tier: "local" | "qiniu" | "muse" | "unmaterialized";
} {
  if (!video) return { playableUrl: "", tier: "unmaterialized" };
  const local = (video.local_url || "").trim();
  if (local) {
    if (video.source === "qiniu" && !local.startsWith("/v1/videos/files/")) {
      return { playableUrl: local, tier: "qiniu" };
    }
    if (video.source === "muse" && !local.startsWith("/v1/videos/files/")) {
      return { playableUrl: local, tier: "muse" };
    }
    return { playableUrl: local, tier: "local" };
  }
  const qiniu = (video.storage_url || "").trim();
  if (qiniu) {
    return { playableUrl: qiniu, tier: "qiniu" };
  }
  return { playableUrl: "", tier: "unmaterialized" };
}

/**
 * 格式化短剧/视频工坊中已绑定 Muse 会话的角色文案。
 */
export function formatMuseSessionRoleLabel(role?: string): string {
  switch ((role || "").trim().toLowerCase()) {
    case "sidechat":
      return "旁聊隔离";
    case "master":
      return "轻主聊";
    case "legacy":
      return "兼容主聊";
    default:
      return "";
  }
}
