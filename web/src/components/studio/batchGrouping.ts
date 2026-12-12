/**
 * ADR-0027 公共工坊批次归组、胶片条工程合集折叠、防打断缓冲与 Hash 参数解析纯函数模块。
 * 严格保持无 React/DOM 依赖，方便直接被 Node 单元测试与图片/视频工坊共同复用。
 */

export interface ImageBatchItemInput {
  id: string;
  url: string;
  prompt: string;
  revisedPrompt?: string;
  model: string;
  size: string;
  mode?: "generations" | "edits";
  source?: string;
  projectId?: string;
  projectTitle?: string;
  roleName?: string;
  shotIndex?: number;
  batchId?: string;
  derivedFrom?: string[];
  createdAt: string;
  timestamp: number;
}

export interface StudioImageBatch<T extends ImageBatchItemInput = ImageBatchItemInput> {
  batchId: string;
  isLegacy: boolean;
  items: T[];
  coverItem: T;
  prompt: string;
  model: string;
  size: string;
  mode: "generations" | "edits";
  source: string;
  projectId?: string;
  projectTitle?: string;
  roleName?: string;
  shotIndex?: number;
  latestTimestamp: number;
  createdAt: string;
}

export interface GroupImageBatchesOptions {
  /** 无 batchId 的旧图片启发式归组相邻时间窗口，默认 20 秒（ADR-0027 决策 3 & §5.1） */
  heuristicWindowMs?: number;
  /** 单批启发式归组上限，默认 8 张 */
  maxBatchSize?: number;
}

export interface FilmstripBatchLike {
  batchId: string;
  prompt?: string;
  projectId?: string;
  projectTitle?: string;
  latestTimestamp: number;
  coverUrl: string;
  /** 本批次内包含的图片/版本封面列表（用于合集卡 2×2 拼图补齐） */
  itemCoverUrls?: string[];
  itemCount: number;
  /** 角标文案，如图片 "×4"、视频 "v×3" */
  badgeText?: string;
  hasFreshDot?: boolean;
}

export type FilmstripEntry<B extends FilmstripBatchLike = FilmstripBatchLike> =
  | {
      kind: "batch";
      id: string;
      batch: B;
      latestTimestamp: number;
      isUncollapsedFresh?: boolean;
    }
  | {
      kind: "collection";
      id: string;
      projectId: string;
      projectTitle: string;
      batches: B[];
      batchCount: number;
      totalItemCount: number;
      mosaicUrls: string[];
      latestTimestamp: number;
    };

export interface BuildFilmstripEntriesOptions {
  /** 胶片条展示上限，默认 30 批（ADR-0027 决策 4） */
  maxEntries?: number;
  /**
   * 防打断缓冲：当前页面刚生成的新批次 ID。
   * 即使归属某个工程，也先作为独立批次置顶在首位，切换批次或刷新后再收拢进工程合集卡。
   */
  uncollapsedBatchId?: string | null;
  /** 同一工程至少达到多少批时折叠为合集卡，默认 2（ADR-0027 决策 9：多批自动收拢） */
  minCollectionBatches?: number;
}

export interface ProjectCollectionRow<T extends ImageBatchItemInput = ImageBatchItemInput> {
  rowKey: string;
  rowType: "role" | "shot" | "ungrouped";
  label: string;
  roleName?: string;
  shotIndex?: number;
  items: Array<{
    item: T;
    batchId: string;
    tagLabel: string;
  }>;
}

export interface StudioHashParams {
  projectId?: string;
  seriesId?: string;
  episodeId?: string;
  shotId?: string;
  shotIndex?: number;
  roleName?: string;
  workId?: string;
  batchId?: string;
  prompt?: string;
  imageUrl?: string;
  audioUrl?: string;
  derivedFrom?: string;
}

export interface VideoChainTaskInput {
  task_id: string;
  provider?: string;
  model: string;
  prompt: string;
  image_url?: string;
  audio_url?: string;
  duration?: number;
  aspect_ratio?: string;
  resolution?: string;
  status: "PENDING" | "RUNNING" | "SUCCEEDED" | "FAILED";
  progress?: number;
  video_url?: string;
  local_url?: string;
  storage_url?: string;
  cover_path?: string;
  error_msg?: string;
  parent_task_id?: string;
  root_task_id?: string;
  revision?: number;
  project_id?: string;
  project_title?: string;
  role_name?: string;
  shot_index?: number;
  source?: string;
  batch_id?: string;
  derived_from?: string[];
  created_at: string;
  completed_at?: string;
}

export interface StudioVideoChain<T extends VideoChainTaskInput = VideoChainTaskInput> {
  chainKey: string;
  versions: T[];
  latestTask: T;
  versionCount: number;
  prompt: string;
  model: string;
  duration: number;
  aspectRatio?: string;
  resolution?: string;
  coverUrl: string;
  versionCoverUrls: string[];
  source: string;
  projectId?: string;
  projectTitle?: string;
  roleName?: string;
  shotIndex?: number;
  latestTimestamp: number;
  createdAt: string;
}

export interface PartitionedVideoTasks<T extends VideoChainTaskInput = VideoChainTaskInput> {
  inProgressTasks: T[];
  failedTasks: T[];
  succeededTasks: T[];
}

export interface VideoProjectCollectionRow<T extends VideoChainTaskInput = VideoChainTaskInput> {
  rowKey: string;
  rowType: "role" | "shot" | "ungrouped";
  label: string;
  roleName?: string;
  shotIndex?: number;
  chains: Array<{
    chain: StudioVideoChain<T>;
    tagLabel: string;
  }>;
}

const DEFAULT_HEURISTIC_WINDOW_MS = 20_000;
const DEFAULT_MAX_BATCH_SIZE = 8;
const DEFAULT_MAX_FILMSTRIP_ENTRIES = 30;
const DEFAULT_MIN_COLLECTION_BATCHES = 2;

export function generateBatchId(): string {
  try {
    if (typeof globalThis.crypto?.randomUUID === "function") {
      return `b_${globalThis.crypto.randomUUID().replace(/-/g, "").slice(0, 8)}`;
    }
  } catch {
    // ignore and fallback
  }
  const rand = Math.random().toString(36).slice(2, 10).padEnd(8, "0");
  return `b_${rand}`;
}

function normalizePromptKey(prompt: string): string {
  return (prompt || "").trim().replace(/\s+/g, " ");
}

function normalizeMode(mode?: string): "generations" | "edits" {
  return mode === "edits" ? "edits" : "generations";
}

function normalizeSource(source?: string): string {
  return (source || "").trim() || "image_studio";
}

function makeBatchFromItems<T extends ImageBatchItemInput>(
  batchId: string,
  isLegacy: boolean,
  rawItems: T[],
): StudioImageBatch<T> {
  const items = [...rawItems].sort((a, b) => (b.timestamp || 0) - (a.timestamp || 0));
  const cover = items[0];
  const projectItem = items.find((it) => Boolean(it.projectId?.trim()));
  const roleItem = items.find((it) => Boolean(it.roleName?.trim()));
  const shotItem = items.find((it) => typeof it.shotIndex === "number" && it.shotIndex > 0);

  return {
    batchId,
    isLegacy,
    items,
    coverItem: cover,
    prompt: cover.revisedPrompt || cover.prompt || "",
    model: cover.model || "",
    size: cover.size || "1024x1024",
    mode: normalizeMode(cover.mode),
    source: normalizeSource(cover.source),
    projectId: projectItem?.projectId?.trim() || undefined,
    projectTitle: projectItem?.projectTitle?.trim() || projectItem?.projectId?.trim() || undefined,
    roleName: roleItem?.roleName?.trim() || undefined,
    shotIndex: shotItem?.shotIndex,
    latestTimestamp: cover.timestamp || 0,
    createdAt: cover.createdAt || "",
  };
}

/**
 * 将平铺图片作品记录归组为批次：
 * 1. 携带显式 batchId 的记录直接按 batchId 精确归组；
 * 2. 缺失 batchId 的历史旧数据按「同 prompt + 同 model + 同 mode + 同 size + 同 projectId + 同 source + 相邻 ≤ 20s（单批上限 8 张）」启发式归组。
 */
export function groupImageBatches<T extends ImageBatchItemInput>(
  items: T[],
  options?: GroupImageBatchesOptions,
): StudioImageBatch<T>[] {
  if (!Array.isArray(items) || items.length === 0) return [];

  const heuristicWindowMs = Math.max(
    0,
    options?.heuristicWindowMs ?? DEFAULT_HEURISTIC_WINDOW_MS,
  );
  const maxBatchSize = Math.max(
    1,
    options?.maxBatchSize ?? DEFAULT_MAX_BATCH_SIZE,
  );

  const explicitMap = new Map<string, T[]>();
  const legacyItems: T[] = [];

  for (const item of items) {
    const bid = (item.batchId || "").trim();
    if (bid) {
      const bucket = explicitMap.get(bid);
      if (bucket) {
        bucket.push(item);
      } else {
        explicitMap.set(bid, [item]);
      }
    } else {
      legacyItems.push(item);
    }
  }

  const batches: StudioImageBatch<T>[] = [];

  for (const [bid, group] of explicitMap.entries()) {
    batches.push(makeBatchFromItems(bid, false, group));
  }

  // 对无 batchId 的历史记录先按签名键分桶（避免不同模型/工程交错保存打断同批），桶内按时间降序做 ≤20s 窗口启发式归组
  const legacyBuckets = new Map<string, T[]>();
  for (const item of legacyItems) {
    const sigKey = [
      normalizePromptKey(item.prompt),
      (item.model || "").trim(),
      normalizeMode(item.mode),
      (item.size || "").trim(),
      (item.projectId || "").trim(),
      normalizeSource(item.source),
    ].join("\u001f");
    const bucket = legacyBuckets.get(sigKey);
    if (bucket) {
      bucket.push(item);
    } else {
      legacyBuckets.set(sigKey, [item]);
    }
  }

  for (const bucket of legacyBuckets.values()) {
    bucket.sort((a, b) => {
      const diff = (b.timestamp || 0) - (a.timestamp || 0);
      if (diff !== 0) return diff;
      return a.id.localeCompare(b.id);
    });

    let currentGroup: T[] = [];
    const flushLegacyGroup = () => {
      if (currentGroup.length === 0) return;
      const first = currentGroup[0];
      batches.push(makeBatchFromItems(`legacy:${first.id}`, true, currentGroup));
      currentGroup = [];
    };

    for (const item of bucket) {
      if (currentGroup.length === 0) {
        currentGroup.push(item);
        continue;
      }
      const prev = currentGroup[currentGroup.length - 1];
      const withinWindow = Math.abs((prev.timestamp || 0) - (item.timestamp || 0)) <= heuristicWindowMs;
      const underCap = currentGroup.length < maxBatchSize;
      if (withinWindow && underCap) {
        currentGroup.push(item);
      } else {
        flushLegacyGroup();
        currentGroup.push(item);
      }
    }
    flushLegacyGroup();
  }

  batches.sort((a, b) => {
    const diff = (b.latestTimestamp || 0) - (a.latestTimestamp || 0);
    if (diff !== 0) return diff;
    return a.batchId.localeCompare(b.batchId);
  });

  return batches;
}

/**
 * 构建横向胶片条条目列表：
 * - 支持防打断缓冲（uncollapsedBatchId 对应批次置顶且不折进合集）；
 * - 同一工程的多批作品自动折为 2×2 拼图「合集卡」，按该工程最近产出时间与其他独立批次统一降序排列；
 * - 裁剪到 maxEntries（默认 30）。
 */
export function buildFilmstripEntries<B extends FilmstripBatchLike>(
  batches: B[],
  options?: BuildFilmstripEntriesOptions,
): FilmstripEntry<B>[] {
  if (!Array.isArray(batches) || batches.length === 0) return [];

  const maxEntries = Math.max(1, options?.maxEntries ?? DEFAULT_MAX_FILMSTRIP_ENTRIES);
  const minCollectionBatches = Math.max(
    1,
    options?.minCollectionBatches ?? DEFAULT_MIN_COLLECTION_BATCHES,
  );
  const uncollapsedId = (options?.uncollapsedBatchId || "").trim();

  let pinnedFresh: B | null = null;
  const standalone: FilmstripEntry<B>[] = [];
  const projectBuckets = new Map<string, B[]>();

  for (const batch of batches) {
    if (uncollapsedId && batch.batchId === uncollapsedId && !pinnedFresh) {
      pinnedFresh = batch;
      continue;
    }

    const pid = (batch.projectId || "").trim();
    if (!pid) {
      standalone.push({
        kind: "batch",
        id: batch.batchId,
        batch,
        latestTimestamp: batch.latestTimestamp,
      });
    } else {
      const list = projectBuckets.get(pid);
      if (list) {
        list.push(batch);
      } else {
        projectBuckets.set(pid, [batch]);
      }
    }
  }

  for (const [projectId, projectBatches] of projectBuckets.entries()) {
    const sorted = [...projectBatches].sort(
      (a, b) => (b.latestTimestamp || 0) - (a.latestTimestamp || 0),
    );
    if (sorted.length < minCollectionBatches) {
      for (const b of sorted) {
        standalone.push({
          kind: "batch",
          id: b.batchId,
          batch: b,
          latestTimestamp: b.latestTimestamp,
        });
      }
      continue;
    }

    const mosaicUrls: string[] = [];
    const seenUrls = new Set<string>();
    const pushUrl = (u?: string) => {
      const clean = (u || "").trim();
      if (!clean || seenUrls.has(clean) || mosaicUrls.length >= 4) return;
      seenUrls.add(clean);
      mosaicUrls.push(clean);
    };

    // 优先从不同批次各取封面以增强拼图多样性
    for (const b of sorted) {
      pushUrl(b.coverUrl);
      if (mosaicUrls.length >= 4) break;
    }
    // 不足 4 张时从各批次内部其余图片补齐
    if (mosaicUrls.length < 4) {
      for (const b of sorted) {
        for (const u of b.itemCoverUrls || []) {
          pushUrl(u);
          if (mosaicUrls.length >= 4) break;
        }
        if (mosaicUrls.length >= 4) break;
      }
    }

    const totalItemCount = sorted.reduce((sum, b) => sum + Math.max(1, b.itemCount || 0), 0);
    const projectTitle =
      sorted.find((b) => Boolean(b.projectTitle?.trim()))?.projectTitle?.trim() || projectId;

    standalone.push({
      kind: "collection",
      id: `project:${projectId}`,
      projectId,
      projectTitle,
      batches: sorted,
      batchCount: sorted.length,
      totalItemCount,
      mosaicUrls,
      latestTimestamp: sorted[0]?.latestTimestamp || 0,
    });
  }

  standalone.sort((a, b) => {
    const diff = (b.latestTimestamp || 0) - (a.latestTimestamp || 0);
    if (diff !== 0) return diff;
    return a.id.localeCompare(b.id);
  });

  const result: FilmstripEntry<B>[] = [];
  if (pinnedFresh) {
    result.push({
      kind: "batch",
      id: pinnedFresh.batchId,
      batch: pinnedFresh,
      latestTimestamp: pinnedFresh.latestTimestamp,
      isUncollapsedFresh: true,
    });
  }

  for (const entry of standalone) {
    if (result.length >= maxEntries) break;
    result.push(entry);
  }

  return result;
}

/**
 * 将某个工程在本工坊下的多个批次按「角色 / 镜头 / 未分组产出」分行，
 * 供点击胶片条工程合集卡后在舞台按行预览（ADR-0027 决策 9）。
 */
export function groupProjectCollectionRows<T extends ImageBatchItemInput>(
  batches: StudioImageBatch<T>[],
): ProjectCollectionRow<T>[] {
  const roleMap = new Map<string, ProjectCollectionRow<T>>();
  const shotMap = new Map<number, ProjectCollectionRow<T>>();
  const ungrouped: ProjectCollectionRow<T> = {
    rowKey: "ungrouped",
    rowType: "ungrouped",
    label: "未分组产出",
    items: [],
  };

  for (const batch of batches) {
    for (const item of batch.items) {
      const role = (item.roleName || batch.roleName || "").trim();
      const shot =
        typeof item.shotIndex === "number" && item.shotIndex > 0
          ? item.shotIndex
          : typeof batch.shotIndex === "number" && batch.shotIndex > 0
            ? batch.shotIndex
            : 0;
      const tagLabel =
        item.mode === "edits"
          ? "编辑"
          : shot > 0
            ? `镜头 #${shot}`
            : role
              ? "角色"
              : "生图";

      if (shot > 0) {
        let row = shotMap.get(shot);
        if (!row) {
          row = {
            rowKey: `shot:${shot}`,
            rowType: "shot",
            label: role ? `镜头 #${shot} · ${role}` : `镜头 #${shot}`,
            shotIndex: shot,
            roleName: role || undefined,
            items: [],
          };
          shotMap.set(shot, row);
        }
        row.items.push({ item, batchId: batch.batchId, tagLabel });
      } else if (role) {
        let row = roleMap.get(role);
        if (!row) {
          row = {
            rowKey: `role:${role}`,
            rowType: "role",
            label: `角色 · ${role}`,
            roleName: role,
            items: [],
          };
          roleMap.set(role, row);
        }
        row.items.push({ item, batchId: batch.batchId, tagLabel });
      } else {
        ungrouped.items.push({ item, batchId: batch.batchId, tagLabel });
      }
    }
  }

  const rows: ProjectCollectionRow<T>[] = [
    ...Array.from(roleMap.values()).sort((a, b) => a.label.localeCompare(b.label, "zh-CN")),
    ...Array.from(shotMap.entries())
      .sort(([a], [b]) => a - b)
      .map(([, row]) => row),
  ];

  if (ungrouped.items.length > 0) {
    rows.push(ungrouped);
  }

  return rows;
}

/**
 * 轻量相对时间格式化（用于舞台顶栏元数据摘要）。
 */
export function formatRelativeTime(timestamp: number, now = Date.now()): string {
  if (!timestamp || !Number.isFinite(timestamp)) return "";
  const diffMs = Math.max(0, now - timestamp);
  const diffSec = Math.floor(diffMs / 1000);
  if (diffSec < 60) return "刚刚";
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin} 分钟前`;

  const d = new Date(timestamp);
  const n = new Date(now);
  const sameDay =
    d.getFullYear() === n.getFullYear() &&
    d.getMonth() === n.getMonth() &&
    d.getDate() === n.getDate();
  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  if (sameDay) return `今天 ${hh}:${mm}`;

  const yesterday = new Date(n);
  yesterday.setDate(n.getDate() - 1);
  const isYesterday =
    d.getFullYear() === yesterday.getFullYear() &&
    d.getMonth() === yesterday.getMonth() &&
    d.getDate() === yesterday.getDate();
  if (isYesterday) return `昨天 ${hh}:${mm}`;

  const mo = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${mo}-${day}`;
}

/**
 * 将画幅字符串（如 "1792x1024" / "1024x1792" / "1024x1024" / "16:9"）映射为合法 CSS aspect-ratio。
 */
export function resolveAspectRatioCss(size?: string): string {
  const raw = (size || "").trim().toLowerCase();
  if (!raw) return "1 / 1";
  if (raw === "1792x1024" || raw === "16:9" || raw === "16/9") return "16 / 9";
  if (raw === "1024x1792" || raw === "9:16" || raw === "9/16") return "9 / 16";
  if (raw === "1024x1024" || raw === "1:1" || raw === "1/1") return "1 / 1";
  const match = /^(\d+)\s*[x×:/]\s*(\d+)$/.exec(raw);
  if (match) {
    const w = Number(match[1]);
    const h = Number(match[2]);
    if (w > 0 && h > 0) return `${w} / ${h}`;
  }
  return "1 / 1";
}

/**
 * 将宽高比字符串解析为正数二元组 [width, height]，用于容器比例自适应计算。
 */
export function parseAspectRatioTuple(sizeOrCss?: string): [number, number] {
  const css = resolveAspectRatioCss(sizeOrCss);
  const match = /^(\d+(?:\.\d+)?)\s*\/\s*(\d+(?:\.\d+)?)$/.exec(css);
  if (match) {
    const w = Number(match[1]);
    const h = Number(match[2]);
    if (Number.isFinite(w) && Number.isFinite(h) && w > 0 && h > 0) {
      return [w, h];
    }
  }
  return [1, 1];
}

function formatPositiveDimensionsRatio(
  dims?: { width?: number; height?: number } | null,
): string | null {
  if (
    dims &&
    typeof dims.width === "number" &&
    typeof dims.height === "number" &&
    Number.isFinite(dims.width) &&
    Number.isFinite(dims.height) &&
    dims.width > 0 &&
    dims.height > 0
  ) {
    return `${dims.width} / ${dims.height}`;
  }
  return null;
}

/**
 * 解析图像作品的展示宽高比 CSS（优先实测自然尺寸，其次作品显式宽高、size 字符串，默认 1 / 1）。
 */
export function resolveImageAspectRatioCss(
  item?: {
    size?: string;
    width?: number;
    height?: number;
  } | null,
  measured?: { width?: number; height?: number } | null,
): string {
  const measuredRatio = formatPositiveDimensionsRatio(measured);
  if (measuredRatio) return measuredRatio;
  const itemRatio = formatPositiveDimensionsRatio(item);
  if (itemRatio) return itemRatio;
  if (item?.size?.trim()) {
    return resolveAspectRatioCss(item.size);
  }
  return "1 / 1";
}

export interface ImageStageGridLayout {
  columns: number;
  rows: number;
  isPortraitRow: boolean;
}

/**
 * 计算图像舞台网格的自适应行列布局：
 * - 1 张：1×1 占满可用舞台；
 * - 2 张：桌面 2 列并排；
 * - 3~4 张：全为竖图且容器宽度 >= 680px 时单行横排充分拉高，其余采用 2×2；
 * - 5+ 张：按容器宽度自适应 2~4 列。
 */
export function resolveImageStageGridLayout(options: {
  count: number;
  aspectRatios: string[];
  containerWidth: number;
}): ImageStageGridLayout {
  const { count, aspectRatios, containerWidth } = options;
  if (count <= 1) {
    return { columns: 1, rows: 1, isPortraitRow: false };
  }
  if (count === 2) {
    return { columns: 2, rows: 1, isPortraitRow: false };
  }
  if (count === 3 || count === 4) {
    const allPortrait =
      aspectRatios.length === count &&
      aspectRatios.every((css) => {
        const [w, h] = parseAspectRatioTuple(css);
        return w < h;
      });
    if (allPortrait && containerWidth >= 680) {
      return { columns: count, rows: 1, isPortraitRow: true };
    }
    return { columns: 2, rows: 2, isPortraitRow: false };
  }
  const columns = containerWidth >= 880 ? 4 : containerWidth >= 560 ? 3 : 2;
  return {
    columns,
    rows: Math.ceil(count / columns),
    isPortraitRow: false,
  };
}

/**
 * 解析视频任务的展示宽高比 CSS（优先实测媒体尺寸，其次任务宽高、aspect_ratio、resolution，默认 16 / 9）。
 */
export function resolveVideoAspectRatioCss(
  task?:
    | (Pick<VideoChainTaskInput, "aspect_ratio" | "resolution"> & {
        width?: number;
        height?: number;
      })
    | null,
  measured?: { width?: number; height?: number } | null,
): string {
  const measuredRatio = formatPositiveDimensionsRatio(measured);
  if (measuredRatio) return measuredRatio;
  const taskRatio = formatPositiveDimensionsRatio(task);
  if (taskRatio) return taskRatio;
  if (task?.aspect_ratio?.trim()) {
    return resolveAspectRatioCss(task.aspect_ratio);
  }
  if (task?.resolution?.trim()) {
    return resolveAspectRatioCss(task.resolution);
  }
  return "16 / 9";
}

/**
 * 解析工坊 Hash 路由上的血缘/上下文参数（如 #/image?project=p1&shot=2&role=林月&work=img-1）。
 */
export function parseStudioHashParams(hash: string): StudioHashParams {
  const raw = (hash || "").trim();
  const qIdx = raw.indexOf("?");
  if (qIdx === -1) return {};
  const params = new URLSearchParams(raw.slice(qIdx + 1));
  const out: StudioHashParams = {};

  const project = (params.get("project") || params.get("project_id") || "").trim();
  if (project) out.projectId = project;

  const series = (params.get("series") || params.get("series_id") || "").trim();
  if (series) out.seriesId = series;

  const episode = (params.get("episode") || params.get("episode_id") || "").trim();
  if (episode) out.episodeId = episode;

  const shotId = (params.get("shot_id") || "").trim();
  if (shotId) out.shotId = shotId;

  const shotRaw = (params.get("shot") || params.get("shot_index") || "").trim();
  if (shotRaw) {
    const parsed = Number.parseInt(shotRaw, 10);
    if (Number.isFinite(parsed) && parsed > 0) {
      out.shotIndex = parsed;
    }
  }

  const role = (params.get("role") || params.get("role_name") || "").trim();
  if (role) out.roleName = role;

  const work = (params.get("work") || params.get("work_id") || "").trim();
  if (work) out.workId = work;

  const batch = (params.get("batch") || params.get("batch_id") || "").trim();
  if (batch) out.batchId = batch;

  const prompt = (params.get("prompt") || "").trim();
  if (prompt) out.prompt = prompt;

  const imageUrl = (params.get("image") || params.get("image_url") || "").trim();
  if (imageUrl) out.imageUrl = imageUrl;

  const audioUrl = (params.get("audio") || params.get("audio_url") || "").trim();
  if (audioUrl) out.audioUrl = audioUrl;

  const derivedFrom = (params.get("derived_from") || "").trim();
  if (derivedFrom) out.derivedFrom = derivedFrom;

  return out;
}

function parseIsoTimestamp(iso?: string): number {
  if (!iso) return 0;
  const ts = Date.parse(iso);
  return Number.isFinite(ts) ? ts : 0;
}

/**
 * 解析视频任务的缩略图封面 URL（优先使用服务端生成的 cover_path，其次使用 I2V 首帧 image_url）。
 * 严禁回退到 MP4 播放地址，保证胶片条与工程合集卡不出现破图或挂载多个 <video>。
 */
export function resolveVideoTaskCoverUrl(task?: Pick<VideoChainTaskInput, "cover_path" | "image_url"> | null): string {
  if (!task) return "";
  const cover = (task.cover_path || "").trim();
  if (
    cover.startsWith("/storage/") ||
    cover.startsWith("/v1/") ||
    cover.startsWith("http://") ||
    cover.startsWith("https://") ||
    cover.startsWith("data:image/")
  ) {
    return cover;
  }
  const img = (task.image_url || "").trim();
  if (img) return img;
  return "";
}

/**
 * 解析视频任务的最佳可播放地址（本地持久化文件优先，其次对象存储，最后上游链接）。
 */
export function resolveVideoTaskPlayableUrl(
  task?: Pick<VideoChainTaskInput, "local_url" | "storage_url" | "video_url"> | null,
): string {
  if (!task) return "";
  return (task.local_url || task.storage_url || task.video_url || "").trim();
}

/**
 * 将视频任务列表按运行状态分流为三类（ADR-0027 决策 6）：
 * - inProgressTasks: PENDING / RUNNING（渲染在胶片条左侧「进行中」分区）
 * - failedTasks: FAILED（不进入胶片条，收敛至顶栏红色「⚠ 失败 N」抽屉）
 * - succeededTasks: SUCCEEDED（按精修链归组进入胶片条主区）
 */
export function partitionVideoTasks<T extends VideoChainTaskInput>(
  tasks: T[],
): PartitionedVideoTasks<T> {
  const inProgressTasks: T[] = [];
  const failedTasks: T[] = [];
  const succeededTasks: T[] = [];

  if (!Array.isArray(tasks) || tasks.length === 0) {
    return { inProgressTasks, failedTasks, succeededTasks };
  }

  for (const task of tasks) {
    if (task.status === "FAILED") {
      failedTasks.push(task);
    } else if (task.status === "PENDING" || task.status === "RUNNING") {
      inProgressTasks.push(task);
    } else {
      succeededTasks.push(task);
    }
  }

  const sortDesc = (a: T, b: T) => {
    const diff = parseIsoTimestamp(b.created_at) - parseIsoTimestamp(a.created_at);
    if (diff !== 0) return diff;
    return a.task_id.localeCompare(b.task_id);
  };

  inProgressTasks.sort(sortDesc);
  failedTasks.sort(sortDesc);
  succeededTasks.sort(sortDesc);

  return { inProgressTasks, failedTasks, succeededTasks };
}

/**
 * 解析视频精修链根键（root_task_id 优先；若缺省则沿 parent_task_id 向上回溯并带防环保护）。
 */
export function resolveVideoChainKey<T extends Pick<VideoChainTaskInput, "task_id" | "root_task_id" | "parent_task_id">>(
  task: T,
  taskMap?: ReadonlyMap<string, T>,
): string {
  const explicitRoot = (task.root_task_id || "").trim();
  if (explicitRoot) return explicitRoot;

  let curr: T | undefined = task;
  const visited = new Set<string>([task.task_id]);
  while (curr && curr.parent_task_id) {
    const parentId: string = curr.parent_task_id.trim();
    if (!parentId || visited.has(parentId)) break;
    visited.add(parentId);
    const parent: T | undefined = taskMap?.get(parentId);
    if (!parent) {
      return parentId;
    }
    const parentRoot = (parent.root_task_id || "").trim();
    if (parentRoot) return parentRoot;
    curr = parent;
  }
  return curr?.task_id || task.task_id;
}

/**
 * 将已完成的视频任务按精修链（root_task_id / parent_task_id）归组（ADR-0027 决策 3）：
 * - 同一精修链算作「一批」，versions 按版本号升序排列（v1 → v2 → v3）；
 * - 封面与标题取最新成功版本，元数据（project_id / role_name / shot_index / source）在链内向上/向下补全；
 * - 链列表按最新产出时间降序排列。
 */
export function groupVideoChains<T extends VideoChainTaskInput>(
  tasks: T[],
  options?: { allTasksForRootLookup?: T[] },
): StudioVideoChain<T>[] {
  if (!Array.isArray(tasks) || tasks.length === 0) return [];

  const lookupPool = options?.allTasksForRootLookup || tasks;
  const taskMap = new Map<string, T>();
  for (const t of lookupPool) {
    if (t.task_id) taskMap.set(t.task_id, t);
  }
  for (const t of tasks) {
    if (t.task_id && !taskMap.has(t.task_id)) taskMap.set(t.task_id, t);
  }

  const buckets = new Map<string, T[]>();
  for (const task of tasks) {
    const key = resolveVideoChainKey(task, taskMap);
    const list = buckets.get(key);
    if (list) {
      list.push(task);
    } else {
      buckets.set(key, [task]);
    }
  }

  const chains: StudioVideoChain<T>[] = [];
  for (const [chainKey, rawList] of buckets.entries()) {
    const versions = [...rawList].sort((a, b) => {
      const ra = a.revision && a.revision > 0 ? a.revision : a.parent_task_id ? 2 : 1;
      const rb = b.revision && b.revision > 0 ? b.revision : b.parent_task_id ? 2 : 1;
      if (ra !== rb) return ra - rb;
      const ta = parseIsoTimestamp(a.created_at);
      const tb = parseIsoTimestamp(b.created_at);
      if (ta !== tb) return ta - tb;
      return a.task_id.localeCompare(b.task_id);
    });

    const latestTask = versions[versions.length - 1];
    // 反向查找（优先采用最新版本的工程/角色/镜头归属，缺省则向根版本继承）
    const revVersions = [...versions].reverse();
    const projectItem = revVersions.find((v) => Boolean(v.project_id?.trim()));
    const roleItem = revVersions.find((v) => Boolean(v.role_name?.trim()));
    const shotItem = revVersions.find((v) => typeof v.shot_index === "number" && v.shot_index > 0);
    const sourceItem = revVersions.find((v) => Boolean(v.source?.trim()));

    const versionCoverUrls: string[] = [];
    const seenCovers = new Set<string>();
    for (const v of revVersions) {
      const u = resolveVideoTaskCoverUrl(v);
      if (u && !seenCovers.has(u)) {
        seenCovers.add(u);
        versionCoverUrls.push(u);
      }
    }

    const latestTs = Math.max(
      ...versions.map((v) => Math.max(parseIsoTimestamp(v.completed_at), parseIsoTimestamp(v.created_at))),
    );

    chains.push({
      chainKey,
      versions,
      latestTask,
      versionCount: versions.length,
      prompt: latestTask.prompt || versions[0]?.prompt || "",
      model: latestTask.model || "",
      duration: latestTask.duration || 5,
      aspectRatio: latestTask.aspect_ratio || undefined,
      resolution: latestTask.resolution || undefined,
      coverUrl: versionCoverUrls[0] || "",
      versionCoverUrls,
      source: (sourceItem?.source || "").trim() || "video_studio",
      projectId: projectItem?.project_id?.trim() || undefined,
      projectTitle:
        projectItem?.project_title?.trim() || projectItem?.project_id?.trim() || undefined,
      roleName: roleItem?.role_name?.trim() || undefined,
      shotIndex: shotItem?.shot_index,
      latestTimestamp: latestTs,
      createdAt: latestTask.completed_at || latestTask.created_at || "",
    });
  }

  chains.sort((a, b) => {
    const diff = (b.latestTimestamp || 0) - (a.latestTimestamp || 0);
    if (diff !== 0) return diff;
    return a.chainKey.localeCompare(b.chainKey);
  });

  return chains;
}

/**
 * 将某个工程在本工坊下的视频精修链按「角色 / 镜头 / 未分组产出」分行，
 * 供点击视频胶片条工程合集卡后在舞台按行预览（ADR-0027 决策 9）。
 */
export function groupVideoProjectCollectionRows<T extends VideoChainTaskInput>(
  chains: StudioVideoChain<T>[],
): VideoProjectCollectionRow<T>[] {
  const roleMap = new Map<string, VideoProjectCollectionRow<T>>();
  const shotMap = new Map<number, VideoProjectCollectionRow<T>>();
  const ungrouped: VideoProjectCollectionRow<T> = {
    rowKey: "ungrouped",
    rowType: "ungrouped",
    label: "未分组产出",
    chains: [],
  };

  for (const chain of chains) {
    const role = (chain.roleName || "").trim();
    const shot = typeof chain.shotIndex === "number" && chain.shotIndex > 0 ? chain.shotIndex : 0;
    const tagLabel = chain.versionCount > 1 ? `v×${chain.versionCount}` : "v1";

    if (shot > 0) {
      let row = shotMap.get(shot);
      if (!row) {
        row = {
          rowKey: `shot:${shot}`,
          rowType: "shot",
          label: role ? `镜头 #${shot} · ${role}` : `镜头 #${shot}`,
          shotIndex: shot,
          roleName: role || undefined,
          chains: [],
        };
        shotMap.set(shot, row);
      }
      row.chains.push({ chain, tagLabel });
    } else if (role) {
      let row = roleMap.get(role);
      if (!row) {
        row = {
          rowKey: `role:${role}`,
          rowType: "role",
          label: `角色 · ${role}`,
          roleName: role,
          chains: [],
        };
        roleMap.set(role, row);
      }
      row.chains.push({ chain, tagLabel });
    } else {
      ungrouped.chains.push({ chain, tagLabel });
    }
  }

  const rows: VideoProjectCollectionRow<T>[] = [
    ...Array.from(roleMap.values()).sort((a, b) => a.label.localeCompare(b.label, "zh-CN")),
    ...Array.from(shotMap.entries())
      .sort(([a], [b]) => a - b)
      .map(([, row]) => row),
  ];

  if (ungrouped.chains.length > 0) {
    rows.push(ungrouped);
  }

  return rows;
}

/**
 * 对比前后两次轮询的视频任务列表，检测刚从排队/运行中进入终态（SUCCEEDED / FAILED）的任务，
 * 用于驱动「不抢舞台的 Toast 通知 + 胶片条未读亮点」。
 */
export function detectNewlySettledVideoTasks<T extends Pick<VideoChainTaskInput, "task_id" | "status">>(
  prevTasks: T[],
  nextTasks: T[],
): { newlySucceeded: T[]; newlyFailed: T[] } {
  const prevStatus = new Map<string, T["status"]>();
  for (const t of prevTasks) {
    prevStatus.set(t.task_id, t.status);
  }

  const newlySucceeded: T[] = [];
  const newlyFailed: T[] = [];

  for (const t of nextTasks) {
    const before = prevStatus.get(t.task_id);
    if (before === "PENDING" || before === "RUNNING") {
      if (t.status === "SUCCEEDED") {
        newlySucceeded.push(t);
      } else if (t.status === "FAILED") {
        newlyFailed.push(t);
      }
    }
  }

  return { newlySucceeded, newlyFailed };
}
