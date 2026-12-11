import React, { useEffect, useState } from "react";
import {
  ArrowLeft,
  ArrowRight,
  Download,
  ExternalLink,
  Film,
  FolderKanban,
  Image as ImageIcon,
  Loader2,
  Mic,
  RefreshCw,
  X,
} from "lucide-react";
import {
  fetchWorkProjectDetail,
  fetchWorkProjects,
  type WorkNode,
  type WorkProjectDetailResponse,
  type WorkProjectListResponse,
  type WorkProjectSummary,
} from "../../api/client";
import { toThumbImageUrl } from "../../lib/mediaUrl";
import { formatRelativeTime } from "./batchGrouping";

export type AllWorksDrawerView = "time" | "project";

export interface StudioAllWorksDrawerProps {
  open: boolean;
  onClose: () => void;
  title?: string;
  viewMode: AllWorksDrawerView;
  onViewModeChange: (mode: AllWorksDrawerView) => void;
  selectedProjectId: string | null;
  onSelectedProjectIdChange: (projectId: string | null) => void;
  headerActions?: React.ReactNode;
  renderTimeView: () => React.ReactNode;
  onOpenWorkInStudio?: (node: WorkNode) => void;
}

function defaultOpenWork(node: WorkNode) {
  const params = new URLSearchParams();
  params.set("work", node.id);
  if (node.project_id) params.set("project", node.project_id);
  if (node.shot_index && node.shot_index > 0) params.set("shot", String(node.shot_index));
  if (node.role_name) params.set("role", node.role_name);
  const route = node.kind === "video" ? "video" : node.kind === "audio" ? "tts" : "image";
  window.location.hash = `#/${route}?${params.toString()}`;
}

function formatSummaryTime(iso?: string): string {
  if (!iso) return "—";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return iso;
  return formatRelativeTime(ts);
}

function kindLabel(kind: WorkNode["kind"]): string {
  if (kind === "video") return "视频";
  if (kind === "audio") return "语音";
  return "图片";
}

function ProjectMosaicCover({ urls }: { urls: string[] }) {
  const slots = [urls[0] || "", urls[1] || "", urls[2] || ""];
  return (
    <div className="grid grid-cols-[2fr_1fr] grid-rows-2 gap-0.5 aspect-[16/10] z-muted overflow-hidden">
      {slots.map((src, idx) => (
        <div
          key={idx}
          className={`${idx === 0 ? "row-span-2" : ""} relative z-muted overflow-hidden flex items-center justify-center`}
        >
          {src ? (
            <img
              src={toThumbImageUrl(src, 320)}
              alt=""
              loading="lazy"
              decoding="async"
              className="w-full h-full object-cover"
            />
          ) : (
            <FolderKanban size={idx === 0 ? 18 : 13} className="z-text-muted opacity-35" />
          )}
        </div>
      ))}
    </div>
  );
}

export const StudioAllWorksDrawer: React.FC<StudioAllWorksDrawerProps> = ({
  open,
  onClose,
  title = "全部作品",
  viewMode,
  onViewModeChange,
  selectedProjectId,
  onSelectedProjectIdChange,
  headerActions,
  renderTimeView,
  onOpenWorkInStudio,
}) => {
  const [projectsRes, setProjectsRes] = useState<WorkProjectListResponse | null>(null);
  const [projectsLoading, setProjectsLoading] = useState(false);
  const [projectsError, setProjectsError] = useState<string | null>(null);

  const [projectDetail, setProjectDetail] = useState<WorkProjectDetailResponse | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState<string | null>(null);
  const [previewNode, setPreviewNode] = useState<WorkNode | null>(null);

  // Escape key closes drawer
  useEffect(() => {
    if (!open) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, onClose]);

  const loadProjects = React.useCallback(async () => {
    setProjectsLoading(true);
    setProjectsError(null);
    try {
      const res = await fetchWorkProjects();
      setProjectsRes(res);
    } catch (err: unknown) {
      setProjectsError(err instanceof Error ? err.message : "加载工程血缘合集失败");
    } finally {
      setProjectsLoading(false);
    }
  }, []);

  // Load cross-media projects when switching to project view
  useEffect(() => {
    if (!open || viewMode !== "project") return;
    void loadProjects();
  }, [open, viewMode, loadProjects]);

  // Load project detail when a project is opened
  useEffect(() => {
    if (!open || viewMode !== "project" || !selectedProjectId) {
      setProjectDetail(null);
      setPreviewNode(null);
      setDetailError(null);
      return;
    }

    let cancelled = false;
    setDetailLoading(true);
    setDetailError(null);
    setProjectDetail(null);
    setPreviewNode(null);

    fetchWorkProjectDetail(selectedProjectId)
      .then((res) => {
        if (cancelled) return;
        setProjectDetail(res);
        const firstNode = res.rows.find((r) => r.items.length > 0)?.items[0] || null;
        setPreviewNode(firstNode);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setDetailError(err instanceof Error ? err.message : "加载工程血缘明细失败");
        }
      })
      .finally(() => {
        if (!cancelled) setDetailLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [open, viewMode, selectedProjectId]);

  if (!open) return null;

  const projectCards: WorkProjectSummary[] = projectsRes
    ? [
        ...(projectsRes.projects || []),
        ...(projectsRes.unassigned && projectsRes.unassigned.total_count > 0
          ? [projectsRes.unassigned]
          : []),
      ]
    : [];

  const handleOpenWork = (node: WorkNode) => {
    if (onOpenWorkInStudio) {
      onOpenWorkInStudio(node);
    } else {
      defaultOpenWork(node);
      onClose();
    }
  };

  return (
    <div
      className="fixed inset-0 z-40 bg-black/45 backdrop-blur-[1px] flex justify-end"
      onClick={onClose}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
        className="w-full max-w-[780px] h-full p-surface border-l z-border shadow-2xl flex flex-col overflow-hidden text-xs"
      >
        {/* Drawer Header */}
        <div className="px-4 py-3 border-b z-border flex items-center justify-between gap-2 shrink-0">
          <div className="flex items-center gap-2 min-w-0">
            <h3 className="text-sm font-semibold truncate">{title}</h3>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            {headerActions}
            <button
              type="button"
              onClick={onClose}
              className="p-1.5 rounded-lg border z-border z-canvas z-ghost-btn cursor-pointer"
              aria-label="关闭全部作品抽屉"
            >
              <X size={14} />
            </button>
          </div>
        </div>

        {/* View Switcher Toolbar */}
        <div className="px-4 py-2.5 border-b z-border flex flex-wrap items-center gap-2 shrink-0">
          <div className="p-surface p-0.5 rounded-xl inline-flex items-center gap-0.5">
            <button
              type="button"
              onClick={() => {
                onViewModeChange("time");
                onSelectedProjectIdChange(null);
              }}
              className={`px-3 py-1 rounded-lg cursor-pointer transition-all ${
                viewMode === "time"
                  ? "p-seg-active font-semibold"
                  : "z-text-muted z-ghost-btn"
              }`}
            >
              按时间
            </button>
            <button
              type="button"
              onClick={() => onViewModeChange("project")}
              className={`px-3 py-1 rounded-lg cursor-pointer transition-all ${
                viewMode === "project"
                  ? "p-seg-active font-semibold"
                  : "z-text-muted z-ghost-btn"
              }`}
            >
              按工程（血缘合集）
            </button>
          </div>

          <span className="ml-auto text-[11px] z-text-muted hidden sm:inline">
            {viewMode === "project"
              ? "合集跨工坊、跨来源：图片 + 视频 + 语音"
              : "点击任意作品可调上舞台审阅"}
          </span>

          {viewMode === "project" && !selectedProjectId && (
            <button
              type="button"
              onClick={() => void loadProjects()}
              disabled={projectsLoading}
              className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border z-border z-canvas z-ghost-btn text-[11px] cursor-pointer disabled:opacity-50"
            >
              <RefreshCw size={11} className={projectsLoading ? "animate-spin" : ""} />
              <span>刷新</span>
            </button>
          )}
        </div>

        {/* Drawer Scroll Body */}
        <div className="flex-1 min-h-0 overflow-y-auto p-4">
          {viewMode === "time" ? (
            renderTimeView()
          ) : !selectedProjectId ? (
            // Project Overview Grid
            <div className="space-y-3">
              {projectsLoading && !projectsRes ? (
                <div className="p-card rounded-xl p-10 flex flex-col items-center justify-center gap-2 z-text-muted">
                  <Loader2 size={18} className="animate-spin text-indigo-500" />
                  <span>正在聚合跨媒体工程合集...</span>
                </div>
              ) : projectsError ? (
                <div className="p-card rounded-xl p-6 text-center space-y-2">
                  <div className="font-medium" style={{ color: "var(--pill-danger-text)" }}>
                    {projectsError}
                  </div>
                  <button
                    type="button"
                    onClick={() => void loadProjects()}
                    className="px-3 py-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
                  >
                    重试加载
                  </button>
                </div>
              ) : projectCards.length === 0 ? (
                <div className="p-card rounded-xl p-10 text-center space-y-1.5 z-text-muted">
                  <FolderKanban size={20} className="mx-auto opacity-60" />
                  <div className="font-medium z-text">暂无工程作品合集</div>
                  <div>在左栏选择「归属工程」后生成图片，或在短剧画布生成素材，将自动按工程聚合于此。</div>
                </div>
              ) : (
                <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                  {projectCards.map((proj) => (
                    <button
                      key={proj.project_id}
                      type="button"
                      onClick={() => onSelectedProjectIdChange(proj.project_id)}
                      className="p-card p-card-interactive rounded-xl overflow-hidden text-left cursor-pointer flex flex-col"
                    >
                      <ProjectMosaicCover urls={proj.cover_urls || []} />
                      <div className="p-2.5 space-y-1.5">
                        <div className="font-semibold truncate z-text">
                          {proj.project_title || proj.project_id}
                        </div>
                        <div className="flex items-center gap-2.5 text-[11px] z-text-muted font-mono-num">
                          <span className="inline-flex items-center gap-1" title="图片数">
                            <ImageIcon size={11} />
                            {proj.image_count}
                          </span>
                          <span className="inline-flex items-center gap-1" title="视频数">
                            <Film size={11} />
                            {proj.video_count}
                          </span>
                          <span className="inline-flex items-center gap-1" title="配音数">
                            <Mic size={11} />
                            {proj.audio_count}
                          </span>
                          <span className="ml-auto text-[10px]">
                            {formatSummaryTime(proj.latest_at)}
                          </span>
                        </div>
                      </div>
                    </button>
                  ))}
                </div>
              )}
            </div>
          ) : (
            // Project Detail Dual-Column View
            <div className="space-y-3">
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={() => onSelectedProjectIdChange(null)}
                  className="inline-flex items-center gap-1 text-indigo-600 dark:text-indigo-400 hover:underline font-medium cursor-pointer"
                >
                  <ArrowLeft size={12} />
                  <span>全部工程</span>
                </button>
                <span className="z-text-muted">·</span>
                <span className="font-semibold z-text truncate">
                  {projectDetail?.project_title || selectedProjectId}
                </span>
                {projectDetail && (
                  <span className="ml-auto inline-flex items-center gap-2.5 text-[11px] z-text-muted font-mono-num">
                    <span>图 {projectDetail.image_count}</span>
                    <span>视 {projectDetail.video_count}</span>
                    <span>音 {projectDetail.audio_count}</span>
                  </span>
                )}
              </div>

              {detailLoading ? (
                <div className="p-card rounded-xl p-10 flex flex-col items-center justify-center gap-2 z-text-muted">
                  <Loader2 size={18} className="animate-spin text-indigo-500" />
                  <span>正在加载工程血缘管线...</span>
                </div>
              ) : detailError ? (
                <div className="p-card rounded-xl p-6 text-center z-text-muted">
                  {detailError}
                </div>
              ) : !projectDetail || projectDetail.rows.length === 0 ? (
                <div className="p-card rounded-xl p-8 text-center z-text-muted">
                  该工程下暂无可展示的跨媒体产出。
                </div>
              ) : (
                <div className="grid grid-cols-1 md:grid-cols-[1fr_230px] gap-3 items-start">
                  {/* Left Rows: Role & Shot Pipelines */}
                  <div className="space-y-2.5 min-w-0">
                    {projectDetail.rows.map((row) => (
                      <div key={row.row_key} className="p-card rounded-xl p-2.5 space-y-2">
                        <div className="flex items-center justify-between gap-2 text-[11px] z-text-muted">
                          <span className="font-medium z-text-sec truncate">{row.label}</span>
                          <span className="font-mono-num shrink-0">{row.items.length} 项</span>
                        </div>
                        <div className="flex items-center gap-1.5 overflow-x-auto pb-1">
                          {row.items.map((node, idx) => {
                            const active =
                              previewNode?.kind === node.kind && previewNode?.id === node.id;
                            const thumb = node.thumb_url || node.url;
                            return (
                              <React.Fragment key={node.ref || `${node.kind}:${node.id}`}>
                                {idx > 0 && (
                                  <ArrowRight
                                    size={11}
                                    className="z-text-muted opacity-60 shrink-0"
                                  />
                                )}
                                <button
                                  type="button"
                                  onClick={() => setPreviewNode(node)}
                                  title={node.prompt || node.title || node.label || node.id}
                                  className={`relative shrink-0 rounded-lg overflow-hidden border cursor-pointer transition-all ${
                                    node.kind === "video"
                                      ? "w-[82px] h-[48px]"
                                      : node.kind === "audio"
                                        ? "w-[64px] h-[34px] z-muted flex items-center justify-center gap-1 px-1.5"
                                        : "w-[56px] h-[56px]"
                                  } ${
                                    active
                                      ? "ring-2 ring-indigo-500 border-indigo-500"
                                      : "z-border hover:border-indigo-400/60"
                                  }`}
                                >
                                  {node.kind === "audio" ? (
                                    <span className="inline-flex items-center gap-1 text-[10px] z-text-sec truncate">
                                      <Mic size={10} />
                                      <span>{node.label || "配音"}</span>
                                    </span>
                                  ) : thumb ? (
                                    <>
                                      <img
                                        src={toThumbImageUrl(thumb, 320)}
                                        alt=""
                                        loading="lazy"
                                        decoding="async"
                                        className="w-full h-full object-cover z-muted"
                                      />
                                      <span className="absolute left-0.5 bottom-0.5 px-1 py-0.25 rounded bg-black/65 text-white text-[9px] leading-tight">
                                        {node.kind === "video"
                                          ? node.version_count && node.version_count > 1
                                            ? `v×${node.version_count}`
                                            : `v${node.revision || 1}`
                                          : node.label || "图"}
                                      </span>
                                    </>
                                  ) : (
                                    <span className="w-full h-full z-muted flex items-center justify-center z-text-muted">
                                      {node.kind === "video" ? (
                                        <Film size={14} />
                                      ) : (
                                        <ImageIcon size={14} />
                                      )}
                                    </span>
                                  )}
                                </button>
                              </React.Fragment>
                            );
                          })}
                        </div>
                      </div>
                    ))}
                  </div>

                  {/* Right Sticky Preview Panel */}
                  <div className="p-card rounded-xl p-3 space-y-2.5 md:sticky md:top-0">
                    {previewNode ? (
                      <>
                        <div
                          className="rounded-lg overflow-hidden z-muted border z-border flex items-center justify-center"
                          style={{
                            aspectRatio:
                              previewNode.kind === "video"
                                ? "16 / 9"
                                : previewNode.kind === "audio"
                                  ? "16 / 7"
                                  : "1 / 1",
                          }}
                        >
                          {previewNode.kind === "audio" ? (
                            previewNode.url ? (
                              <audio controls src={previewNode.url} className="w-full px-2" />
                            ) : (
                              <Mic size={20} className="z-text-muted" />
                            )
                          ) : previewNode.kind === "video" && previewNode.url ? (
                            <video
                              src={previewNode.url}
                              poster={previewNode.thumb_url}
                              controls
                              playsInline
                              className="w-full h-full object-contain bg-black"
                            />
                          ) : previewNode.url || previewNode.thumb_url ? (
                            <img
                              src={toThumbImageUrl(previewNode.url || previewNode.thumb_url, 480)}
                              alt={previewNode.prompt || previewNode.id}
                              className="w-full h-full object-cover"
                            />
                          ) : (
                            <ImageIcon size={20} className="z-text-muted" />
                          )}
                        </div>

                        <div className="space-y-1">
                          <div className="font-semibold z-text line-clamp-2">
                            {previewNode.label || previewNode.title || previewNode.id}
                          </div>
                          <div className="text-[11px] z-text-muted">
                            {kindLabel(previewNode.kind)}
                            {previewNode.model ? ` · ${previewNode.model}` : ""}
                          </div>
                          {previewNode.prompt && (
                            <p className="text-[11px] z-text-sec line-clamp-3 leading-relaxed">
                              {previewNode.prompt}
                            </p>
                          )}
                        </div>

                        <div className="flex flex-wrap items-center gap-1.5 pt-1">
                          <button
                            type="button"
                            onClick={() => handleOpenWork(previewNode)}
                            className="flex-1 inline-flex items-center justify-center gap-1 px-2.5 py-1.5 rounded-lg p-seg-active font-medium cursor-pointer"
                          >
                            <ExternalLink size={11} />
                            <span>在工坊打开</span>
                          </button>
                          {previewNode.url && (
                            <a
                              href={previewNode.url}
                              download
                              target="_blank"
                              rel="noreferrer"
                              className="inline-flex items-center justify-center gap-1 px-2.5 py-1.5 rounded-lg border z-border z-surface z-ghost-btn font-medium"
                              title="下载作品"
                            >
                              <Download size={11} />
                              <span>下载</span>
                            </a>
                          )}
                        </div>
                      </>
                    ) : (
                      <div className="py-8 text-center z-text-muted">
                        点击左侧任意节点预览详情
                      </div>
                    )}
                  </div>
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
};
