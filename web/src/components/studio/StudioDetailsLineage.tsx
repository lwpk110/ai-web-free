import React, { useEffect, useState } from "react";
import { ArrowRight, Film, Image as ImageIcon, Loader2, Mic } from "lucide-react";
import {
  fetchWorkLineage,
  type WorkKind,
  type WorkLineageResponse,
  type WorkNode,
} from "../../api/client";
import { toThumbImageUrl } from "../../lib/mediaUrl";

export interface StudioMetadataEntry {
  label: string;
  value: string;
  mono?: boolean;
  title?: string;
}

export interface StudioDetailsLineageProps {
  open: boolean;
  metadata: StudioMetadataEntry[];
  workKind?: WorkKind;
  workId?: string;
  currentLabel?: string;
  currentThumbUrl?: string;
  fallbackProjectId?: string;
  fallbackProjectTitle?: string;
  fallbackRoleName?: string;
  fallbackShotIndex?: number;
  onOpenProject?: (projectId: string, projectTitle?: string) => void;
  onSelectNode?: (node: WorkNode) => void;
  extraContent?: React.ReactNode;
}

const LINEAGE_CACHE_TTL_MS = 30_000;
const lineageCache = new Map<string, { data: WorkLineageResponse; cachedAt: number }>();

function kindStudioLabel(kind: WorkKind): string {
  switch (kind) {
    case "image":
      return "图像工坊";
    case "video":
      return "视频工坊";
    case "audio":
      return "语音工坊";
  }
}

function defaultNavigateToNode(node: WorkNode): void {
  const params = new URLSearchParams();
  params.set("work", node.id);
  if (node.project_id) params.set("project", node.project_id);
  if (node.shot_index && node.shot_index > 0) params.set("shot", String(node.shot_index));
  if (node.role_name) params.set("role", node.role_name);
  const route = node.kind === "video" ? "video" : node.kind === "audio" ? "tts" : "image";
  window.location.hash = `#/${route}?${params.toString()}`;
}

function renderNodeThumb(node: WorkNode) {
  const thumb = node.kind === "video" ? node.thumb_url : node.thumb_url || node.url;
  if (node.kind === "audio") {
    return (
      <span className="w-5 h-5 rounded z-muted border z-border flex items-center justify-center shrink-0 z-text-muted">
        <Mic size={11} />
      </span>
    );
  }
  if (thumb) {
    return (
      <img
        src={toThumbImageUrl(thumb, 320)}
        alt={node.label || node.title || node.id}
        loading="lazy"
        decoding="async"
        className="w-5 h-5 rounded object-cover shrink-0 z-muted"
      />
    );
  }
  return (
    <span className="w-5 h-5 rounded z-muted border z-border flex items-center justify-center shrink-0 z-text-muted">
      {node.kind === "video" ? <Film size={11} /> : <ImageIcon size={11} />}
    </span>
  );
}

function formatNodeCaption(node: WorkNode): string {
  const base =
    node.label ||
    node.title ||
    (node.kind === "video"
      ? node.version_count && node.version_count > 1
        ? `视频 ×${node.version_count}`
        : `视频 v${node.revision || 1}`
      : node.kind === "audio"
        ? "配音"
        : "图片");
  const suffix = kindStudioLabel(node.kind);
  return `${base}（${suffix}）`;
}

export const StudioDetailsLineage: React.FC<StudioDetailsLineageProps> = ({
  open,
  metadata,
  workKind,
  workId,
  currentLabel = "本作品",
  currentThumbUrl,
  fallbackProjectId,
  fallbackProjectTitle,
  fallbackRoleName,
  fallbackShotIndex,
  onOpenProject,
  onSelectNode,
  extraContent,
}) => {
  const [lineage, setLineage] = useState<WorkLineageResponse | null>(null);
  const [loadingLineage, setLoadingLineage] = useState(false);

  useEffect(() => {
    if (!open || !workKind || !workId) return;
    const cacheKey = `${workKind}:${workId}`;
    const cached = lineageCache.get(cacheKey);
    if (cached && Date.now() - cached.cachedAt < LINEAGE_CACHE_TTL_MS) {
      setLineage(cached.data);
      setLoadingLineage(false);
      return;
    }

    let cancelled = false;
    setLoadingLineage(true);
    setLineage(null);

    fetchWorkLineage(workKind, workId)
      .then((res) => {
        if (cancelled) return;
        lineageCache.set(cacheKey, { data: res, cachedAt: Date.now() });
        setLineage(res);
      })
      .catch(() => {
        if (!cancelled) setLineage(null);
      })
      .finally(() => {
        if (!cancelled) setLoadingLineage(false);
      });

    return () => {
      cancelled = true;
    };
  }, [open, workKind, workId]);

  if (!open) return null;

  const projectId = lineage?.project_id || fallbackProjectId;
  const projectTitle = lineage?.project_title || fallbackProjectTitle || projectId;
  const roleName = lineage?.role_name || fallbackRoleName;
  const shotIndex =
    (lineage?.shot_index && lineage.shot_index > 0 ? lineage.shot_index : undefined) ||
    (fallbackShotIndex && fallbackShotIndex > 0 ? fallbackShotIndex : undefined);

  const sources = lineage?.sources || [];
  const derivatives = lineage?.derivatives || [];

  const handleNodeClick = (node: WorkNode) => {
    if (onSelectNode) {
      onSelectNode(node);
    } else {
      defaultNavigateToNode(node);
    }
  };

  return (
    <div className="px-3.5 pb-3 pt-2 border-t z-border z-canvas/60 text-[11px] space-y-2.5">
      {/* Technical Metadata Compact Grid */}
      {metadata.length > 0 && (
        <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-4 gap-x-4 gap-y-1.5">
          {metadata.map((entry) => (
            <div
              key={`${entry.label}-${entry.value}`}
              className="flex items-baseline gap-1.5 min-w-0"
              title={entry.title || `${entry.label}: ${entry.value}`}
            >
              <span className="z-text-muted shrink-0">{entry.label}</span>
              <span
                className={`z-text-sec truncate ${entry.mono ? "font-mono-num" : ""}`}
              >
                {entry.value}
              </span>
            </div>
          ))}
        </div>
      )}

      {extraContent}

      {/* Interactive Lineage Chain */}
      <div className="pt-2 border-t border-dashed z-border flex flex-wrap items-center gap-2">
        <span className="font-medium z-text-muted shrink-0">血缘</span>

        {projectId ? (
          <span className="inline-flex items-center gap-1 min-w-0">
            <span className="z-text-muted">工程：</span>
            <button
              type="button"
              onClick={() => onOpenProject?.(projectId, projectTitle)}
              className="font-semibold text-indigo-600 dark:text-indigo-400 hover:underline cursor-pointer truncate max-w-[160px]"
              title={`查看工程「${projectTitle}」跨媒体血缘合集`}
            >
              {projectTitle}
            </button>
            {roleName && (
              <>
                <span className="z-text-muted">›</span>
                <span className="z-text-sec truncate max-w-[110px]">角色 {roleName}</span>
              </>
            )}
            {shotIndex && (
              <>
                <span className="z-text-muted">›</span>
                <span className="z-text-sec font-mono-num">镜头 #{shotIndex}</span>
              </>
            )}
          </span>
        ) : (
          <span className="z-text-muted">未归属工程</span>
        )}

        <span className="z-text-muted opacity-40 select-none">|</span>

        {loadingLineage ? (
          <span className="inline-flex items-center gap-1 z-text-muted">
            <Loader2 size={11} className="animate-spin" />
            <span>查询上下游血缘中...</span>
          </span>
        ) : (
          <div className="flex flex-wrap items-center gap-1.5">
            {sources.length > 0 && (
              <>
                {sources.map((src) => (
                  <button
                    key={src.ref || `${src.kind}:${src.id}`}
                    type="button"
                    onClick={() => handleNodeClick(src)}
                    className="inline-flex items-center gap-1.5 pl-1 pr-2 py-0.5 rounded-lg border z-border z-surface z-ghost-btn z-text cursor-pointer max-w-[190px]"
                    title={`跳转到上游来源：${src.prompt || src.title || src.id}`}
                  >
                    {renderNodeThumb(src)}
                    <span className="truncate">{formatNodeCaption(src)}</span>
                  </button>
                ))}
                <ArrowRight size={11} className="z-text-muted shrink-0" />
              </>
            )}

            {/* Current work node (highlighted) */}
            <span className="inline-flex items-center gap-1.5 pl-1 pr-2 py-0.5 rounded-lg border border-indigo-500/50 bg-indigo-500/10 text-indigo-600 dark:text-indigo-300 font-semibold">
              {currentThumbUrl ? (
                <img
                  src={toThumbImageUrl(currentThumbUrl, 320)}
                  alt={currentLabel}
                  className="w-5 h-5 rounded object-cover shrink-0"
                />
              ) : (
                <span className="w-5 h-5 rounded bg-indigo-500/20 flex items-center justify-center shrink-0">
                  {workKind === "video" ? (
                    <Film size={11} />
                  ) : workKind === "audio" ? (
                    <Mic size={11} />
                  ) : (
                    <ImageIcon size={11} />
                  )}
                </span>
              )}
              <span>{currentLabel}</span>
            </span>

            {derivatives.length > 0 ? (
              <>
                <ArrowRight size={11} className="z-text-muted shrink-0" />
                {derivatives.map((dst) => (
                  <button
                    key={dst.ref || `${dst.kind}:${dst.id}`}
                    type="button"
                    onClick={() => handleNodeClick(dst)}
                    className="inline-flex items-center gap-1.5 pl-1 pr-2 py-0.5 rounded-lg border z-border z-surface z-ghost-btn z-text cursor-pointer max-w-[190px]"
                    title={`跳转到下游派生：${dst.prompt || dst.title || dst.id}`}
                  >
                    {renderNodeThumb(dst)}
                    <span className="truncate">{formatNodeCaption(dst)}</span>
                  </button>
                ))}
              </>
            ) : (
              sources.length === 0 && (
                <span className="z-text-muted ml-1">暂无上下游派生记录</span>
              )
            )}
          </div>
        )}
      </div>
    </div>
  );
};
