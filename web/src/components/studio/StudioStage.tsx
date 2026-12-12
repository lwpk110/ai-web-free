import React from "react";
import { ChevronDown, ChevronUp, Loader2, Maximize2 } from "lucide-react";
import { StudioMoreMenu, type StudioMenuItem } from "./StudioMoreMenu";
import {
  parseAspectRatioTuple,
  resolveImageAspectRatioCss,
  resolveImageStageGridLayout,
} from "./batchGrouping";

export interface StudioStageAction {
  id: string;
  label: string;
  icon?: React.ReactNode;
  variant?: "primary" | "default";
  disabled?: boolean;
  title?: string;
  onClick?: () => void;
  href?: string;
  download?: string;
  target?: string;
}

export interface StudioStageProps {
  prompt?: string;
  metaSummary?: string;
  headerPrefix?: React.ReactNode;
  headerRightExtra?: React.ReactNode;
  isGenerating?: boolean;
  generatingAspectRatio?: string;
  generatingElapsedSec?: number;
  generatingStatusText?: string;
  generatingProgress?: number;
  stretchBody?: boolean;
  viewportClassName?: string;
  emptyState?: React.ReactNode;
  children?: React.ReactNode;
  primaryActions?: StudioStageAction[];
  moreMenuItems?: StudioMenuItem[];
  detailsOpen?: boolean;
  onToggleDetails?: () => void;
  detailsContent?: React.ReactNode;
  footerExtra?: React.ReactNode;
  className?: string;
}

export const StudioStage: React.FC<StudioStageProps> = ({
  prompt,
  metaSummary,
  headerPrefix,
  headerRightExtra,
  isGenerating = false,
  generatingAspectRatio = "1 / 1",
  generatingElapsedSec = 0,
  generatingStatusText,
  generatingProgress,
  stretchBody = false,
  viewportClassName,
  emptyState,
  children,
  primaryActions = [],
  moreMenuItems = [],
  detailsOpen = false,
  onToggleDetails,
  detailsContent,
  footerExtra,
  className = "",
}) => {
  const showFooter =
    !emptyState &&
    (primaryActions.length > 0 ||
      Boolean(onToggleDetails) ||
      moreMenuItems.length > 0 ||
      Boolean(footerExtra));

  const statusLine =
    generatingStatusText ||
    `正在生成 · 已用 ${generatingElapsedSec.toFixed(1)}s`;

  const hasProgress =
    typeof generatingProgress === "number" && Number.isFinite(generatingProgress);
  const clampedProgress = hasProgress
    ? Math.max(0, Math.min(100, generatingProgress!))
    : 0;
  const [genRatioW, genRatioH] = parseAspectRatioTuple(generatingAspectRatio);

  return (
    <div
      className={`p-card rounded-2xl flex flex-col flex-1 min-h-[260px] sm:min-h-[320px] overflow-hidden ${className}`}
    >
      {/* Stage Top Header */}
      {!emptyState && (
        <div className="px-3.5 py-2 border-b z-border flex flex-wrap sm:flex-nowrap items-center gap-x-2.5 gap-y-1.5 shrink-0 min-w-0">
          {headerPrefix && (
            <div className="shrink-0 max-w-full overflow-x-auto flex items-center gap-1">
              {headerPrefix}
            </div>
          )}
          <div
            className="flex-1 min-w-[120px] truncate text-xs font-medium z-text"
            title={prompt || ""}
          >
            {prompt || "未命名作品"}
          </div>
          {metaSummary && (
            <span className="shrink-0 text-[11px] z-text-muted font-mono-num whitespace-nowrap">
              {metaSummary}
            </span>
          )}
          {headerRightExtra && <div className="shrink-0 flex items-center">{headerRightExtra}</div>}
        </div>
      )}

      {/* Stage Main Viewport */}
      <div
        className={`flex-1 min-h-0 overflow-auto ${viewportClassName ?? "p-2.5 sm:p-3"} flex ${
          stretchBody
            ? "flex-col items-stretch justify-start"
            : "items-center justify-center"
        }`}
      >
        {isGenerating ? (
          <div
            className="w-full h-full min-h-[200px] sm:min-h-[260px] flex items-center justify-center p-1"
            style={{ containerType: "size" }}
          >
            <div
              className="studio-shimmer relative max-w-full max-h-full rounded-xl border z-border flex flex-col items-center justify-center gap-3 p-6 text-center overflow-hidden"
              style={{
                aspectRatio: `${genRatioW} / ${genRatioH}`,
                width: `min(100cqw, calc(100cqh * ${genRatioW} / ${genRatioH}))`,
              }}
            >
              <div className="w-10 h-10 rounded-xl z-surface/80 border z-border flex items-center justify-center shadow-xs">
                <Loader2 size={18} className="animate-spin text-indigo-500" />
              </div>
              <div className="space-y-1 max-w-[85%]">
                <div className="text-xs font-semibold z-text font-mono-num">
                  {statusLine}
                </div>
                {prompt && (
                  <p className="text-[11px] z-text-muted line-clamp-2 leading-relaxed">
                    {prompt}
                  </p>
                )}
              </div>
              <div className="w-3/5 max-w-[240px] h-1.5 rounded-full bg-black/10 dark:bg-white/10 overflow-hidden relative">
                {hasProgress ? (
                  <div
                    className="h-full rounded-full bg-indigo-500 transition-[width] duration-300"
                    style={{ width: `${clampedProgress}%` }}
                  />
                ) : (
                  <div className="studio-indeterminate-bar h-full w-1/3 rounded-full bg-indigo-500" />
                )}
              </div>
            </div>
          </div>
        ) : emptyState ? (
          <div className="w-full h-full flex items-center justify-center">
            {emptyState}
          </div>
        ) : (
          children
        )}
      </div>

      {/* Collapsible Details & Lineage */}
      {!emptyState && detailsOpen && detailsContent}

      {/* Stage Fixed Bottom Action Bar */}
      {showFooter && (
        <div className="px-3.5 py-2 border-t z-border flex flex-wrap items-center gap-2 shrink-0 relative">
          <div className="flex flex-wrap items-center gap-1.5">
            {primaryActions.map((act) => {
              const btnCls =
                act.variant === "primary"
                  ? "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg p-seg-active text-xs font-semibold cursor-pointer transition-opacity hover:opacity-90 disabled:opacity-45 disabled:cursor-not-allowed"
                  : "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border z-border z-surface z-ghost-btn text-xs font-medium cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed";

              if (act.href) {
                return (
                  <a
                    key={act.id}
                    href={act.href}
                    download={act.download}
                    target={act.target || "_blank"}
                    rel="noreferrer"
                    title={act.title}
                    className={btnCls}
                  >
                    {act.icon}
                    <span>{act.label}</span>
                  </a>
                );
              }

              return (
                <button
                  key={act.id}
                  type="button"
                  disabled={act.disabled}
                  onClick={act.onClick}
                  title={act.title}
                  className={btnCls}
                >
                  {act.icon}
                  <span>{act.label}</span>
                </button>
              );
            })}
          </div>

          <div className="flex-1 min-w-[8px]" />

          {footerExtra}

          <div className="flex items-center gap-1.5">
            {onToggleDetails && (
              <button
                type="button"
                onClick={onToggleDetails}
                aria-expanded={detailsOpen}
                className={`inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border text-xs font-medium cursor-pointer transition-colors ${
                  detailsOpen
                    ? "p-card-selected"
                    : "z-border z-surface z-ghost-btn"
                }`}
              >
                <span>详情</span>
                {detailsOpen ? <ChevronUp size={13} /> : <ChevronDown size={13} />}
              </button>
            )}
            {moreMenuItems.length > 0 && (
              <StudioMoreMenu items={moreMenuItems} disabled={isGenerating} />
            )}
          </div>
        </div>
      )}
    </div>
  );
};

export interface StudioImageGridItem {
  id: string;
  url: string;
  prompt: string;
  size?: string;
  width?: number;
  height?: number;
}

export interface StudioImageStageGridProps<T extends StudioImageGridItem = StudioImageGridItem> {
  items: T[];
  selectedIndex: number;
  onSelectIndex: (index: number) => void;
  onOpenLightbox: (item: T) => void;
  onImageDimensionsMeasured?: (
    item: T,
    dims: { width: number; height: number },
  ) => void;
}

/**
 * 舞台自适应图片网格：
 * - 1 张：按图片实测/预设宽高比铺满当前舞台可用视口空间；
 * - 2 张：桌面端左右并排最大化展示，移动端自动单列堆叠；
 * - 3~4 张：全竖图且舞台较宽时单行横排拉满高度，其余采用自适应 2×2；
 * - 5+ 张：按容器宽度自适应 2~4 列并支持舞台内平滑滚动。
 * 单张点击直接打开灯箱；多张点击切换当前焦点（再次点击已选焦点或右上角放大镜打开灯箱）。
 */
export function StudioImageStageGrid<T extends StudioImageGridItem>({
  items,
  selectedIndex,
  onSelectIndex,
  onOpenLightbox,
  onImageDimensionsMeasured,
}: StudioImageStageGridProps<T>) {
  const containerRef = React.useRef<HTMLDivElement | null>(null);
  const [containerWidth, setContainerWidth] = React.useState(0);
  const [measuredDims, setMeasuredDims] = React.useState<
    Record<string, { url: string; width: number; height: number }>
  >({});

  React.useEffect(() => {
    const el = containerRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const updateWidth = (nextWidth: number) => {
      const rounded = Math.round(nextWidth);
      setContainerWidth((prev) => (prev === rounded ? prev : rounded));
    };
    updateWidth(el.clientWidth);
    const observer = new ResizeObserver((entries) => {
      const entry = entries[0];
      if (entry) updateWidth(entry.contentRect.width);
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [items.length]);

  const count = items.length;
  const aspectRatios = React.useMemo(
    () =>
      items.map((item) => {
        const measured = measuredDims[item.id];
        return resolveImageAspectRatioCss(
          item,
          measured && measured.url === item.url ? measured : null,
        );
      }),
    [items, measuredDims],
  );

  const layout = React.useMemo(
    () =>
      resolveImageStageGridLayout({
        count,
        aspectRatios,
        containerWidth,
      }),
    [count, aspectRatios, containerWidth],
  );

  if (count === 0) return null;

  const renderCard = (item: T, idx: number) => {
    const isSelected = idx === selectedIndex;
    const aspectCss = aspectRatios[idx] || "1 / 1";
    const [ratioW, ratioH] = parseAspectRatioTuple(aspectCss);

    const cardStyle: React.CSSProperties =
      count === 1
        ? {
            aspectRatio: `${ratioW} / ${ratioH}`,
            width: `min(100cqw, calc(100cqh * ${ratioW} / ${ratioH}))`,
          }
        : layout.rows === 1
          ? {
              aspectRatio: `${ratioW} / ${ratioH}`,
              width: `min(100%, calc(max(180px, 100cqh) * ${ratioW} / ${ratioH}))`,
            }
          : count <= 4
            ? {
                aspectRatio: `${ratioW} / ${ratioH}`,
                width: `min(100%, calc(max(130px, (100cqh - 10px) / 2) * ${ratioW} / ${ratioH}))`,
              }
            : {
                aspectRatio: `${ratioW} / ${ratioH}`,
                width: `min(100%, calc(max(150px, (100cqh - 10px) / 2) * ${ratioW} / ${ratioH}))`,
              };

    return (
      <div
        key={item.id}
        role="button"
        tabIndex={0}
        data-aspect-ratio={aspectCss}
        onClick={() => {
          if (count === 1 || isSelected) {
            onOpenLightbox(item);
          } else {
            onSelectIndex(idx);
          }
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            if (count === 1 || isSelected) {
              onOpenLightbox(item);
            } else {
              onSelectIndex(idx);
            }
          }
        }}
        style={cardStyle}
        className={`group relative max-w-full max-h-full rounded-xl overflow-hidden z-muted border transition-all cursor-zoom-in ${
          count > 1 && isSelected
            ? "ring-2 ring-indigo-500 border-indigo-500/80 shadow-md"
            : count > 1
              ? "z-border hover:border-indigo-400/60 opacity-90 hover:opacity-100"
              : "z-border shadow-sm"
        }`}
      >
        <img
          src={item.url}
          alt={item.prompt}
          decoding="async"
          onLoad={(e) => {
            const nw = e.currentTarget.naturalWidth;
            const nh = e.currentTarget.naturalHeight;
            if (nw > 0 && nh > 0) {
              setMeasuredDims((prev) => {
                const existing = prev[item.id];
                if (
                  existing &&
                  existing.url === item.url &&
                  existing.width === nw &&
                  existing.height === nh
                ) {
                  return prev;
                }
                return {
                  ...prev,
                  [item.id]: { url: item.url, width: nw, height: nh },
                };
              });
              onImageDimensionsMeasured?.(item, { width: nw, height: nh });
            }
          }}
          className="w-full h-full object-contain bg-black/[0.03] dark:bg-white/[0.03]"
        />

        {/* Multi-image index badge */}
        {count > 1 && (
          <span
            className={`absolute left-2 top-2 px-1.5 py-0.5 rounded-md text-[10px] font-mono-num font-semibold backdrop-blur-xs ${
              isSelected
                ? "bg-indigo-600/90 text-white"
                : "bg-black/55 text-white/90"
            }`}
          >
            {idx + 1}/{count}
          </span>
        )}

        {/* Quick Lightbox zoom button */}
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onSelectIndex(idx);
            onOpenLightbox(item);
          }}
          className="absolute right-2 top-2 p-1.5 rounded-lg bg-black/55 hover:bg-black/80 text-white opacity-80 sm:opacity-0 sm:group-hover:opacity-100 focus:opacity-100 transition-opacity cursor-pointer"
          title="放大检视原图与详情"
          aria-label="放大检视原图"
        >
          <Maximize2 size={12} />
        </button>
      </div>
    );
  };

  if (count === 1) {
    return (
      <div
        ref={containerRef}
        className="w-full h-full min-h-[200px] sm:min-h-[260px] flex items-center justify-center"
        style={{ containerType: "size" }}
      >
        {renderCard(items[0], 0)}
      </div>
    );
  }

  return (
    <div
      ref={containerRef}
      className="w-full h-full min-h-[200px] sm:min-h-[260px] flex flex-col items-center overflow-auto"
      style={{ containerType: "size" }}
    >
      <div
        className={
          count === 2
            ? "my-auto grid grid-cols-1 sm:grid-cols-2 gap-2.5 sm:gap-3 w-full place-items-center"
            : count >= 5 && containerWidth === 0
              ? "my-auto grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-4 gap-2.5 w-full place-items-center"
              : "my-auto grid gap-2.5 w-full place-items-center"
        }
        style={
          count === 2 || (count >= 5 && containerWidth === 0)
            ? undefined
            : {
                gridTemplateColumns: `repeat(${layout.columns}, minmax(0, 1fr))`,
              }
        }
      >
        {items.map((item, idx) => renderCard(item, idx))}
      </div>
    </div>
  );
}
