import React, { useEffect, useRef } from "react";
import { ArrowRight, Film, FolderKanban, Image as ImageIcon, Loader2 } from "lucide-react";

export interface StudioFilmstripInProgressItem {
  id: string;
  label: string;
  title?: string;
  aspect?: "square" | "video";
  coverUrl?: string;
  /** 0~100 进度百分比（传入时渲染环形进度圈） */
  progress?: number;
}

export interface StudioFilmstripTile {
  id: string;
  kind: "batch" | "collection";
  title: string;
  coverUrl?: string;
  mosaicUrls?: string[];
  badgeText?: string;
  topLeftBadge?: string;
  hasFreshDot?: boolean;
  aspect?: "square" | "video";
  isUncollapsedFresh?: boolean;
}

export interface StudioFilmstripProps {
  title?: string;
  batchCountLabel?: string;
  inProgressItems?: StudioFilmstripInProgressItem[];
  items: StudioFilmstripTile[];
  selectedId: string | null;
  onSelect: (id: string) => void;
  onOpenAllWorks: () => void;
  allWorksCount?: number;
  keyboardEnabled?: boolean;
  tileAspect?: "square" | "video";
  emptyHint?: string;
  className?: string;
}

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
  if (target.isContentEditable) return true;
  return Boolean(target.closest("[contenteditable='true']"));
}

export const StudioFilmstrip: React.FC<StudioFilmstripProps> = ({
  title = "最近作品 · 本工坊",
  batchCountLabel,
  inProgressItems = [],
  items,
  selectedId,
  onSelect,
  onOpenAllWorks,
  allWorksCount,
  keyboardEnabled = true,
  tileAspect = "square",
  emptyHint = "生成的作品将按批次出现在这里",
  className = "",
}) => {
  const tileRefs = useRef<Map<string, HTMLButtonElement>>(new Map());

  const navigableIds = React.useMemo(
    () => [
      ...inProgressItems.map((it) => it.id),
      ...items.map((it) => it.id),
    ],
    [inProgressItems, items],
  );

  // 键盘 ← / → 切换胶片条选中项（输入框聚焦或抽屉/弹窗打开时屏蔽）
  useEffect(() => {
    if (!keyboardEnabled || navigableIds.length <= 1) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      if (isEditableElement(event.target)) return;

      const idx = selectedId ? navigableIds.indexOf(selectedId) : -1;
      if (event.key === "ArrowRight") {
        const nextIdx = idx < 0 ? 0 : Math.min(navigableIds.length - 1, idx + 1);
        if (nextIdx !== idx) {
          event.preventDefault();
          onSelect(navigableIds[nextIdx]);
        }
      } else if (event.key === "ArrowLeft") {
        const nextIdx = idx < 0 ? 0 : Math.max(0, idx - 1);
        if (nextIdx !== idx) {
          event.preventDefault();
          onSelect(navigableIds[nextIdx]);
        }
      }
    };

    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [keyboardEnabled, navigableIds, selectedId, onSelect]);

  // 选中项变化时平滑滚动至视口内
  useEffect(() => {
    if (!selectedId) return;
    const el = tileRefs.current.get(selectedId);
    if (el && typeof el.scrollIntoView === "function") {
      el.scrollIntoView({ behavior: "smooth", inline: "nearest", block: "nearest" });
    }
  }, [selectedId]);

  const setTileRef = (id: string) => (el: HTMLButtonElement | null) => {
    if (el) {
      tileRefs.current.set(id, el);
    } else {
      tileRefs.current.delete(id);
    }
  };

  return (
    <div className={`shrink-0 pt-1 ${className}`}>
      <div className="flex items-center justify-between gap-2 mb-1.5 text-[11px] z-text-muted">
        <span className="truncate">
          {title}
          {batchCountLabel ? `（${batchCountLabel}）` : ""}
        </span>
        <span className="shrink-0 hidden sm:inline font-mono-num opacity-80">
          ← → 键切换
        </span>
      </div>

      <div className="flex items-center gap-2 overflow-x-auto pb-1.5 pt-0.5 px-0.5">
        {/* In-progress tiles (left section separated by hairline divider) */}
        {inProgressItems.map((prog) => {
          const isSelected = selectedId === prog.id;
          const isVideo = (prog.aspect || tileAspect) === "video";
          const sizeCls = isVideo ? "w-[96px] h-[58px]" : "w-[68px] h-[68px]";
          const hasRing = typeof prog.progress === "number" && Number.isFinite(prog.progress);
          const pct = hasRing ? Math.max(0, Math.min(100, Math.round(prog.progress!))) : 0;
          const radius = 14;
          const circumference = 2 * Math.PI * radius;
          const dashOffset = circumference * (1 - pct / 100);
          return (
            <button
              key={prog.id}
              ref={setTileRef(prog.id)}
              type="button"
              onClick={() => onSelect(prog.id)}
              title={prog.title || prog.label}
              className={`relative shrink-0 ${sizeCls} rounded-lg overflow-hidden z-muted border cursor-pointer transition-all ${
                isSelected
                  ? "ring-2 ring-indigo-500 ring-offset-1 ring-offset-[var(--bg-canvas)] border-indigo-500"
                  : "z-border hover:border-indigo-400/60"
              }`}
            >
              {prog.coverUrl ? (
                <img
                  src={prog.coverUrl}
                  alt={prog.title || prog.label}
                  className="w-full h-full object-cover opacity-50"
                />
              ) : (
                <div className="w-full h-full studio-shimmer" />
              )}
              <div className="absolute inset-0 bg-black/40 flex flex-col items-center justify-center gap-0.5 text-white text-[10px] font-mono-num font-semibold">
                {hasRing ? (
                  <div className="relative w-9 h-9 flex items-center justify-center">
                    <svg className="w-9 h-9 -rotate-90" viewBox="0 0 36 36" aria-hidden="true">
                      <circle
                        cx="18"
                        cy="18"
                        r={radius}
                        fill="none"
                        stroke="rgba(255,255,255,0.22)"
                        strokeWidth="2.5"
                      />
                      <circle
                        cx="18"
                        cy="18"
                        r={radius}
                        fill="none"
                        stroke="#818cf8"
                        strokeWidth="2.5"
                        strokeLinecap="round"
                        strokeDasharray={circumference}
                        strokeDashoffset={dashOffset}
                      />
                    </svg>
                    <span className="absolute text-[10px] leading-none">{prog.label}</span>
                  </div>
                ) : (
                  <>
                    <Loader2 size={13} className="animate-spin" />
                    <span>{prog.label}</span>
                  </>
                )}
              </div>
            </button>
          );
        })}

        {inProgressItems.length > 0 && items.length > 0 && (
          <div className="shrink-0 w-px h-10 bg-[var(--hairline-strong)] mx-0.5" />
        )}

        {/* History Batch & Collection Tiles */}
        {items.length === 0 && inProgressItems.length === 0 ? (
          <div
            className={`flex-1 min-w-[200px] ${
              tileAspect === "video" ? "h-[58px]" : "h-[68px]"
            } rounded-xl border border-dashed z-border z-surface/60 px-4 flex items-center justify-center text-[11px] z-text-muted`}
          >
            {emptyHint}
          </div>
        ) : (
          items.map((tile) => {
            const isSelected = selectedId === tile.id;
            if (tile.kind === "collection") {
              const cells = [0, 1, 2, 3].map((idx) => tile.mosaicUrls?.[idx] || "");
              const collSizeCls = tileAspect === "video" ? "w-[96px] h-[58px]" : "w-[84px] h-[68px]";
              return (
                <button
                  key={tile.id}
                  ref={setTileRef(tile.id)}
                  type="button"
                  onClick={() => onSelect(tile.id)}
                  title={`工程合集：${tile.title}（${tile.badgeText || ""}）`}
                  className={`relative shrink-0 ${collSizeCls} p-0.5 rounded-lg z-surface border grid grid-cols-2 grid-rows-2 gap-0.5 overflow-hidden cursor-pointer transition-all ${
                    isSelected
                      ? "ring-2 ring-indigo-500 ring-offset-1 ring-offset-[var(--bg-canvas)] border-indigo-500"
                      : "border-indigo-500/45 hover:border-indigo-500"
                  }`}
                >
                  {cells.map((src, idx) =>
                    src ? (
                      <img
                        key={`${tile.id}-cell-${idx}`}
                        src={src}
                        alt=""
                        loading="lazy"
                        decoding="async"
                        className="w-full h-full object-cover rounded-[4px] z-muted"
                      />
                    ) : (
                      <div
                        key={`${tile.id}-empty-${idx}`}
                        className="w-full h-full rounded-[4px] z-muted flex items-center justify-center opacity-50"
                      >
                        <FolderKanban size={10} className="z-text-muted" />
                      </div>
                    ),
                  )}
                  <span className="absolute left-1 top-1 px-1 py-0.25 rounded bg-black/65 backdrop-blur-xs text-white text-[9px] font-medium leading-tight">
                    {tile.topLeftBadge || "合集"}
                  </span>
                  {tile.badgeText && (
                    <span className="absolute right-1 bottom-1 px-1 py-0.25 rounded bg-indigo-600 text-white text-[9px] font-mono-num font-semibold leading-tight shadow-xs">
                      {tile.badgeText}
                    </span>
                  )}
                </button>
              );
            }

            const isVideoTile = (tile.aspect || tileAspect) === "video";
            const sizeCls = isVideoTile ? "w-[96px] h-[58px]" : "w-[68px] h-[68px]";
            return (
              <button
                key={tile.id}
                ref={setTileRef(tile.id)}
                type="button"
                onClick={() => onSelect(tile.id)}
                title={tile.title}
                className={`relative shrink-0 ${sizeCls} rounded-lg overflow-hidden z-muted border cursor-pointer transition-all ${
                  isSelected
                    ? "ring-2 ring-indigo-500 ring-offset-1 ring-offset-[var(--bg-canvas)] border-indigo-500"
                    : "z-border hover:border-indigo-400/60"
                }`}
              >
                {tile.coverUrl ? (
                  <img
                    src={tile.coverUrl}
                    alt={tile.title}
                    loading="lazy"
                    decoding="async"
                    className="w-full h-full object-cover"
                  />
                ) : isVideoTile ? (
                  <div className="w-full h-full bg-gradient-to-br from-zinc-800/85 to-zinc-950/90 text-zinc-200 flex flex-col items-center justify-center gap-0.5 px-1.5">
                    <Film size={14} className="opacity-80 shrink-0" />
                    <span className="text-[9px] leading-tight line-clamp-1 opacity-75 w-full text-center">
                      {tile.title}
                    </span>
                  </div>
                ) : (
                  <div className="w-full h-full flex items-center justify-center z-text-muted">
                    <ImageIcon size={16} />
                  </div>
                )}

                {tile.isUncollapsedFresh && (
                  <span
                    className="absolute left-1 top-1 px-1 py-0.25 rounded bg-indigo-600/90 text-white text-[9px] font-medium leading-tight"
                    title="刚生成的最新批次"
                  >
                    最新
                  </span>
                )}

                {tile.badgeText && (
                  <span className="absolute right-1 bottom-1 px-1 py-0.25 rounded bg-black/65 backdrop-blur-xs text-white text-[10px] font-mono-num font-medium leading-tight">
                    {tile.badgeText}
                  </span>
                )}

                {tile.hasFreshDot && (
                  <span
                    className="absolute top-1 right-1 w-2 h-2 rounded-full bg-amber-400 ring-2 ring-white dark:ring-zinc-900"
                    aria-label="新完成"
                  />
                )}
              </button>
            );
          })
        )}

        {/* Trailing "All Works ->" Entry Card */}
        <button
          type="button"
          onClick={onOpenAllWorks}
          className={`shrink-0 ${
            tileAspect === "video" ? "w-[80px] h-[58px]" : "w-[76px] h-[68px]"
          } rounded-lg border border-dashed z-border z-surface hover:border-indigo-500/60 hover:bg-indigo-500/5 text-indigo-600 dark:text-indigo-400 flex flex-col items-center justify-center gap-0.5 px-1.5 text-[11px] font-medium cursor-pointer transition-colors`}
          title="打开全部作品与按工程血缘合集抽屉"
        >
          <span className="inline-flex items-center gap-0.5">
            <span>全部作品</span>
            <ArrowRight size={11} />
          </span>
          {typeof allWorksCount === "number" && allWorksCount > 0 && (
            <span className="text-[10px] font-mono-num z-text-muted">
              {allWorksCount} 项
            </span>
          )}
        </button>
      </div>
    </div>
  );
};
