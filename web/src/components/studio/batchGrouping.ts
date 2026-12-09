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
  shotIndex?: number;
  roleName?: string;
  workId?: string;
  batchId?: string;
  prompt?: string;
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

  return out;
}
