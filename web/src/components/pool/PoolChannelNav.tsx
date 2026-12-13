import React, { useMemo } from "react";
import type { ProviderSummary } from "../../api/client";
import { PoolChannelMark } from "./PoolChannelMark";
import {
  aggregatePoolHealth,
  CHANNEL_GROUPS,
  getChannelConfig,
  getChannelDisplayName,
  getProviderHealthDotClass,
  sortProviders,
} from "./poolChannelConfig";

export interface PoolChannelNavProps {
  providers: ProviderSummary[];
  activeProvider: string; // "all" or provider id
  onSelectProvider: (providerId: string) => void;
}

export const PoolChannelNav: React.FC<PoolChannelNavProps> = ({
  providers,
  activeProvider,
  onSelectProvider,
}) => {
  const sortedProviders = useMemo(() => sortProviders(providers), [providers]);
  const agg = useMemo(() => aggregatePoolHealth(providers), [providers]);

  const grouped = useMemo(() => {
    return CHANNEL_GROUPS.map((g) => ({
      ...g,
      items: sortedProviders.filter((p) => {
        if (p.descriptor.status === "disabled") return false;
        return getChannelConfig(p).group === g.key;
      }),
    })).filter((g) => g.items.length > 0);
  }, [sortedProviders]);

  const formatCount = (p: ProviderSummary) => {
    if (p.descriptor.status !== "enabled") return "Planned";
    const cfg = getChannelConfig(p);
    if (cfg.isBuiltinService && p.stats.total <= 1) {
      return p.stats.active > 0 ? "内置" : "未配";
    }
    return `${p.stats.active}/${p.stats.total}`;
  };

  return (
    <>
      {/* Narrow / Mobile Horizontal Scrollable Pill Strip (< lg) */}
      <div className="lg:hidden -mx-1 px-1 pb-2 overflow-x-auto">
        <div className="flex items-center gap-1.5 min-w-max">
          <button
            type="button"
            aria-pressed={activeProvider === "all"}
            onClick={() => onSelectProvider("all")}
            className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border text-xs whitespace-nowrap transition-colors cursor-pointer ${
              activeProvider === "all"
                ? "p-chip-active font-semibold"
                : "z-border z-surface z-text-sec z-ghost-btn"
            }`}
          >
            <PoolChannelMark channel="all" />
            <span>全池总览</span>
            <span className="font-mono-num text-[11px] opacity-85">
              {agg.activeAccounts}/{agg.totalAccounts}
            </span>
          </button>

          {sortedProviders
            .filter((p) => p.descriptor.status !== "disabled")
            .map((p) => {
              const active = activeProvider === p.descriptor.id;
              const cfg = getChannelConfig(p);
              return (
                <button
                  key={p.descriptor.id}
                  type="button"
                  aria-pressed={active}
                  onClick={() => onSelectProvider(p.descriptor.id)}
                  className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border text-xs whitespace-nowrap transition-colors cursor-pointer ${
                    active
                      ? "p-nav-active font-semibold"
                      : "z-border z-surface z-text-sec z-ghost-btn"
                  }`}
                >
                  <PoolChannelMark channel={p.descriptor.id} />
                  <span>{cfg.shortName}</span>
                  <span className="inline-flex items-center gap-1 font-mono-num text-[11px] z-text-muted">
                    {formatCount(p)}
                    {p.descriptor.status === "enabled" && (
                      <span aria-hidden="true" className={getProviderHealthDotClass(p)} />
                    )}
                  </span>
                </button>
              );
            })}
        </div>
      </div>

      {/* Desktop Master Rail (>= lg) */}
      <aside
        aria-label="号池渠道分组导航"
        className="hidden lg:flex flex-col w-[224px] shrink-0 p-card rounded-2xl p-2.5 self-start sticky top-4 max-h-[calc(100vh-96px)] overflow-y-auto select-none"
      >
        <button
          type="button"
          aria-pressed={activeProvider === "all"}
          onClick={() => onSelectProvider("all")}
          className={`w-full flex items-center justify-between gap-2 px-2.5 py-2 rounded-xl border text-xs transition-colors cursor-pointer ${
            activeProvider === "all"
              ? "p-nav-active font-semibold"
              : "border-transparent z-text-sec z-ghost-btn"
          }`}
        >
          <span className="flex items-center gap-2 min-w-0">
            <PoolChannelMark channel="all" />
            <span className="truncate">全池总览</span>
          </span>
          <span className="inline-flex items-center gap-1 font-mono-num text-[11px] z-text-muted shrink-0">
            {agg.activeAccounts}/{agg.totalAccounts}
            <span aria-hidden="true" className={agg.overallDotClass} />
          </span>
        </button>

        {grouped.map((g) => (
          <div key={g.key} className="mt-3 space-y-0.5">
            <div className="px-2.5 pb-1 text-[10.5px] font-semibold tracking-wide z-text-muted">
              {g.title}
            </div>
            {g.items.map((p) => {
              const active = activeProvider === p.descriptor.id;
              return (
                <button
                  key={p.descriptor.id}
                  type="button"
                  aria-pressed={active}
                  onClick={() => onSelectProvider(p.descriptor.id)}
                  className={`w-full flex items-center justify-between gap-2 px-2.5 py-2 rounded-xl border text-xs transition-colors cursor-pointer ${
                    active
                      ? "p-nav-active font-semibold"
                      : "border-transparent z-text-sec z-ghost-btn"
                  }`}
                >
                  <span className="flex items-center gap-2 min-w-0">
                    <PoolChannelMark channel={p.descriptor.id} />
                    <span className="truncate">{getChannelDisplayName(p)}</span>
                  </span>
                  <span className="inline-flex items-center gap-1 font-mono-num text-[11px] z-text-muted shrink-0">
                    {formatCount(p)}
                    {p.descriptor.status === "enabled" && (
                      <span aria-hidden="true" className={getProviderHealthDotClass(p)} />
                    )}
                  </span>
                </button>
              );
            })}
          </div>
        ))}

        {providers.length === 0 && (
          <div className="py-6 text-center text-[11px] z-text-muted">
            正在加载渠道列表...
          </div>
        )}
      </aside>
    </>
  );
};
