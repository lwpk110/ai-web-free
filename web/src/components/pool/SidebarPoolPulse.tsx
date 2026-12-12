import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ArrowUpRight, Loader2 } from "lucide-react";
import type { OverviewResponse } from "../../api/client";
import {
  aggregatePoolHealth,
  CAPABILITY_META,
  getChannelConfig,
  getChannelDisplayName,
  getProviderCoolingCount,
  getProviderHealthDotClass,
  normalizeProviderCapabilities,
} from "./poolChannelConfig";

export interface SidebarPoolPulseProps {
  overview: OverviewResponse | null;
  collapsed: boolean;
  onNavigatePools: (providerId?: string) => void;
}

export const SidebarPoolPulse: React.FC<SidebarPoolPulseProps> = ({
  overview,
  collapsed,
  onNavigatePools,
}) => {
  const [popoverOpen, setPopoverOpen] = useState(false);
  const [pinned, setPinned] = useState(false);
  const [coords, setCoords] = useState<{ left: number; bottom: number; maxHeight: number }>({
    left: 248,
    bottom: 12,
    maxHeight: 420,
  });

  const cardRef = useRef<HTMLButtonElement | null>(null);
  const popoverRef = useRef<HTMLDivElement | null>(null);
  const closeTimerRef = useRef<number | null>(null);

  const agg = useMemo(
    () => aggregatePoolHealth(overview?.providers || []),
    [overview?.providers]
  );

  const activeLoginTask =
    overview?.login_task &&
    (overview.login_task.status === "queued" || overview.login_task.status === "running")
      ? overview.login_task
      : null;
  const activeProbeTask =
    overview?.probe_task && overview.probe_task.status === "running"
      ? overview.probe_task
      : null;
  const activeBulkTask =
    overview?.bulk_task && overview.bulk_task.status === "running"
      ? overview.bulk_task
      : null;
  const workerRunning = Boolean(overview?.kami_worker?.running);
  const workerQueueLen = overview?.kami_worker?.queue_length ?? 0;
  const hasLiveTask = Boolean(
    activeLoginTask || activeProbeTask || activeBulkTask || workerRunning || workerQueueLen > 0
  );

  const liveTaskLabel = useMemo(() => {
    if (activeLoginTask) {
      return `重登 ${activeLoginTask.completed}/${activeLoginTask.total}${
        activeLoginTask.current_phase_label ? ` · ${activeLoginTask.current_phase_label}` : ""
      }`;
    }
    if (activeProbeTask) {
      return `测活 ${activeProbeTask.probed}/${activeProbeTask.total} · 进行中`;
    }
    if (activeBulkTask) {
      return `${activeBulkTask.action_label || "批量"} ${activeBulkTask.completed}/${activeBulkTask.total}`;
    }
    if (workerRunning) {
      return overview?.kami_worker?.running_phase_label || "自动续期中";
    }
    if (workerQueueLen > 0) {
      return `续期队列 · ${workerQueueLen} 排队`;
    }
    return `活跃 ${agg.readyChannelsCount} 渠道 · ${agg.coolingAccounts} 冷却`;
  }, [
    activeLoginTask,
    activeProbeTask,
    activeBulkTask,
    workerRunning,
    workerQueueLen,
    overview?.kami_worker?.running_phase_label,
    agg.readyChannelsCount,
    agg.coolingAccounts,
  ]);

  const clearCloseTimer = () => {
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  };

  const scheduleHoverClose = () => {
    if (pinned) return;
    clearCloseTimer();
    closeTimerRef.current = window.setTimeout(() => {
      setPopoverOpen(false);
    }, 180);
  };

  const updatePopoverCoords = useCallback(() => {
    const el = cardRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const popWidth = 316;
    const margin = 10;
    const fitsRight = rect.right + 10 + popWidth <= window.innerWidth - margin;

    if (fitsRight) {
      const bottom = Math.max(margin, window.innerHeight - rect.bottom);
      setCoords({
        left: rect.right + 10,
        bottom,
        maxHeight: Math.min(460, window.innerHeight - bottom - margin),
      });
    } else {
      // Mobile / narrow viewport: dock above the card inside viewport bounds
      const left = Math.max(margin, Math.min(rect.left, window.innerWidth - popWidth - margin));
      const bottom = Math.max(margin, window.innerHeight - rect.top + 8);
      setCoords({
        left,
        bottom,
        maxHeight: Math.min(380, window.innerHeight - bottom - margin),
      });
    }
  }, []);

  useLayoutEffect(() => {
    if (!popoverOpen) return;
    updatePopoverCoords();
  }, [popoverOpen, updatePopoverCoords]);

  useEffect(() => {
    if (collapsed) {
      setPopoverOpen(false);
      setPinned(false);
    }
  }, [collapsed]);

  useEffect(() => {
    if (!popoverOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      const target = e.target as Node | null;
      if (
        (cardRef.current && cardRef.current.contains(target)) ||
        (popoverRef.current && popoverRef.current.contains(target))
      ) {
        return;
      }
      setPopoverOpen(false);
      setPinned(false);
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setPopoverOpen(false);
        setPinned(false);
      }
    };
    const onResize = () => updatePopoverCoords();

    document.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("resize", onResize);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("resize", onResize);
    };
  }, [popoverOpen, updatePopoverCoords]);

  useEffect(() => () => clearCloseTimer(), []);

  const handleJump = (providerId?: string) => {
    setPopoverOpen(false);
    setPinned(false);
    onNavigatePools(providerId);
  };

  if (collapsed) {
    return (
      <div className="p-2.5 shrink-0 border-t z-border">
        <button
          type="button"
          onClick={() => onNavigatePools()}
          title={
            overview
              ? `全渠道号池 ${agg.activeAccounts}/${agg.totalAccounts} 就绪 (${agg.healthPct}%) · 点击查看号池管理`
              : "连接网关中..."
          }
          className="w-full rounded-xl p-surface p-2 flex items-center justify-center cursor-pointer hover:border-emerald-500/40 transition-colors"
        >
          <span className={overview ? agg.overallDotClass : "status-dot-amber"} />
        </button>
      </div>
    );
  }

  const popoverProviders = [...agg.configuredProviders, ...agg.unconfiguredProviders];

  return (
    <div className="p-2.5 shrink-0 border-t z-border">
      <button
        ref={cardRef}
        type="button"
        aria-expanded={popoverOpen}
        aria-haspopup="dialog"
        onMouseEnter={() => {
          clearCloseTimer();
          setPopoverOpen(true);
        }}
        onMouseLeave={scheduleHoverClose}
        onClick={() => {
          clearCloseTimer();
          if (popoverOpen && pinned) {
            setPopoverOpen(false);
            setPinned(false);
          } else {
            setPopoverOpen(true);
            setPinned(true);
          }
        }}
        title="点击或悬停展开全渠道健康明细"
        className={`w-full rounded-xl p-surface p-2.5 text-left cursor-pointer transition-all ${
          popoverOpen
            ? "border-emerald-500/45 ring-1 ring-emerald-500/20"
            : "hover:border-emerald-500/35"
        }`}
      >
        {/* Top Summary Row */}
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2 min-w-0">
            <span className={overview ? agg.overallDotClass : "status-dot-amber"} />
            <span className="text-xs font-semibold font-mono-num truncate">
              {overview
                ? `${agg.activeAccounts} / ${agg.totalAccounts} 号池就绪`
                : "连接网关中..."}
            </span>
          </div>
          {overview && (
            <span
              className="font-mono-num text-[11px] font-semibold shrink-0"
              style={{
                color:
                  agg.healthPct >= 50
                    ? "var(--pill-success-text)"
                    : agg.activeAccounts > 0
                      ? "var(--pill-warn-text)"
                      : "var(--pill-danger-text)",
              }}
            >
              {agg.healthPct}%
            </span>
          )}
        </div>

        {/* 3-Segment Health Bar */}
        <div
          className="mt-2 h-1.5 w-full rounded-full overflow-hidden flex gap-px z-muted"
          title={`就绪 ${agg.activeAccounts} · 冷却/限流 ${agg.coolingAccounts} · 失效/封禁 ${agg.badAccounts}`}
        >
          {agg.greenBarPct > 0 && (
            <div
              className="h-full transition-all duration-300"
              style={{ width: `${agg.greenBarPct}%`, background: "#10b981" }}
            />
          )}
          {agg.amberBarPct > 0 && (
            <div
              className="h-full transition-all duration-300"
              style={{ width: `${agg.amberBarPct}%`, background: "#f59e0b" }}
            />
          )}
          {agg.redBarPct > 0 && (
            <div
              className="h-full transition-all duration-300 opacity-80"
              style={{ width: `${agg.redBarPct}%`, background: "#ef4444" }}
            />
          )}
        </div>

        {/* 4 Core High-Frequency Channel Mini Pills */}
        {agg.corePillProviders.length > 0 && (
          <div className="mt-2 grid grid-cols-2 gap-1">
            {agg.corePillProviders.map((p) => {
              const cfg = getChannelConfig(p);
              const dotCls = getProviderHealthDotClass(p);
              return (
                <div
                  key={p.descriptor.id}
                  className="flex items-center justify-between gap-1 px-1.5 py-0.5 rounded-md border z-border text-[10.5px] z-text-sec"
                  style={{ background: "var(--bg-input)" }}
                >
                  <span className="flex items-center gap-1 min-w-0">
                    <span className={dotCls} style={{ width: 6, height: 6 }} />
                    <span className="truncate">{cfg.shortName}</span>
                  </span>
                  <span className="font-mono-num shrink-0 z-text">
                    {cfg.isBuiltinService && p.stats.total <= 1
                      ? p.stats.active > 0
                        ? "就绪"
                        : "未配"
                      : `${p.stats.active}/${p.stats.total}`}
                  </span>
                </div>
              );
            })}
          </div>
        )}

        {/* Footer Live Task or Channel Count */}
        <div className="mt-2 flex items-center justify-between gap-1 text-[11px] z-text-muted">
          <span
            className={`truncate flex items-center gap-1 ${
              hasLiveTask ? "font-medium" : ""
            }`}
            style={hasLiveTask ? { color: "var(--pill-info-text)" } : undefined}
          >
            {hasLiveTask && <Loader2 size={10} className="animate-spin shrink-0" />}
            <span className="truncate">{liveTaskLabel}</span>
          </span>
          <span className="font-mono-num shrink-0 inline-flex items-center gap-0.5">
            <span>{agg.configuredProviders.length} 渠道</span>
            <ArrowUpRight size={10} />
          </span>
        </div>
      </button>

      {/* Portal Popover: All Registered Channels Health Detail */}
      {popoverOpen &&
        typeof document !== "undefined" &&
        createPortal(
          <div
            ref={popoverRef}
            role="dialog"
            aria-label="全渠道号池健康明细"
            onMouseEnter={clearCloseTimer}
            onMouseLeave={scheduleHoverClose}
            style={{
              left: `${coords.left}px`,
              bottom: `${coords.bottom}px`,
              maxHeight: `${coords.maxHeight}px`,
            }}
            className="fixed z-50 w-[316px] rounded-2xl p-surface z-text shadow-2xl border z-border-strong flex flex-col overflow-hidden text-xs"
          >
            <div className="px-3.5 py-2.5 border-b z-border flex items-center justify-between gap-2 shrink-0">
              <div className="min-w-0">
                <div className="font-semibold text-xs">全渠道号池健康明细</div>
                <div className="text-[11px] z-text-muted">
                  点击任意渠道直达对应号池
                </div>
              </div>
              <button
                type="button"
                onClick={() => handleJump("all")}
                className="px-2 py-1 rounded-lg border z-border z-ghost-btn text-[11px] font-medium shrink-0 cursor-pointer"
                style={{ color: "var(--accent-indigo)" }}
              >
                全池总览 →
              </button>
            </div>

            <div className="overflow-y-auto p-2 space-y-0.5 flex-1">
              {popoverProviders.length === 0 ? (
                <div className="py-6 text-center z-text-muted text-[11px]">
                  暂未检测到已启用渠道
                </div>
              ) : (
                popoverProviders.map((p) => {
                  const cfg = getChannelConfig(p);
                  const caps = normalizeProviderCapabilities(p);
                  const cooling = getProviderCoolingCount(p.stats);
                  const pct =
                    p.stats.total > 0
                      ? Math.round((p.stats.active / p.stats.total) * 100)
                      : 0;
                  const dotCls = getProviderHealthDotClass(p);
                  const pctColor =
                    p.stats.total === 0
                      ? "var(--text-muted)"
                      : pct >= 50
                        ? "var(--pill-success-text)"
                        : pct > 0
                          ? "var(--pill-warn-text)"
                          : "var(--pill-danger-text)";

                  return (
                    <button
                      key={p.descriptor.id}
                      type="button"
                      onClick={() => handleJump(p.descriptor.id)}
                      className="w-full px-2.5 py-2 rounded-xl z-row-hover flex items-center justify-between gap-2 text-left cursor-pointer"
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                          <span className={dotCls} />
                          <span className="font-medium truncate">
                            {getChannelDisplayName(p)}
                          </span>
                        </div>
                        <div className="mt-0.5 pl-3.5 flex flex-wrap items-center gap-1 text-[10.5px] z-text-muted">
                          <span>
                            {caps.map((c) => CAPABILITY_META[c].label).join(" · ") ||
                              cfg.groupLabel}
                          </span>
                          {cooling > 0 && (
                            <span style={{ color: "var(--pill-warn-text)" }}>
                              · {cooling} 冷却
                            </span>
                          )}
                        </div>
                      </div>
                      <div className="text-right font-mono-num shrink-0">
                        <div className="font-semibold text-xs">
                          {cfg.isBuiltinService && p.stats.total <= 1
                            ? p.stats.active > 0
                              ? "内置就绪"
                              : "未配置"
                            : `${p.stats.active}/${p.stats.total}`}
                        </div>
                        <div className="text-[10.5px]" style={{ color: pctColor }}>
                          {p.stats.total > 0 ? `${pct}%` : "0 账号"}
                        </div>
                      </div>
                    </button>
                  );
                })
              )}
            </div>
          </div>,
          document.body
        )}
    </div>
  );
};
