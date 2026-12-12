import { useId } from "react";
import { ArrowUpRight, ChevronDown, Layers } from "lucide-react";
import type { OverviewResponse, ProviderSummary } from "../api/client";

type PoolState = "available" | "depleted" | "empty" | "unavailable" | "planned" | "disabled";

function poolState({ descriptor, stats, stats_available }: ProviderSummary): PoolState {
  if (descriptor.status === "planned") return "planned";
  if (descriptor.status === "disabled") return "disabled";
  if (stats_available === false || !Number.isFinite(stats?.active) || !Number.isFinite(stats?.total)) {
    return "unavailable";
  }
  if (stats.total === 0) return "empty";
  return stats.active === 0 ? "depleted" : "available";
}

const poolStateLabel = {
  depleted: "无可用账号",
  empty: "空池",
  unavailable: "读取失败",
  planned: "规划中",
  disabled: "已停用",
};

const focusClass = "focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring";

type SidebarPoolOverviewProps = {
  collapsed: boolean;
  overview: OverviewResponse | null;
  loadState: "loading" | "ready" | "error" | "locked";
  onManage: () => void;
};

export function SidebarPoolOverview({ collapsed, overview, loadState, onManage }: SidebarPoolOverviewProps) {
  const headingId = useId();
  const pools = loadState === "ready"
    ? (overview?.providers ?? []).map((pool) => ({ ...pool, state: poolState(pool) }))
    : [];
  const available = pools.filter(({ state }) => state === "available").length;
  const depleted = pools.filter(({ state }) => state === "depleted").length;
  const empty = pools.filter(({ state }) => state === "empty").length;
  const unavailable = pools.filter(({ state }) => state === "unavailable").length;
  const alertText = [
    unavailable > 0 && `${unavailable} 个读取失败`,
    depleted > 0 && `${depleted} 个无可用`,
    empty > 0 && `${empty} 个空池`,
  ].filter(Boolean).join(" · ");

  const worker = overview?.kami_worker;
  const hasChatGPT = pools.some(({ descriptor }) => descriptor.id === "chatgpt" && descriptor.status === "enabled");
  let renewal: string | undefined;
  if (hasChatGPT && worker) {
    if (worker.queue_length > 0) renewal = `ChatGPT 续期队列 ${worker.queue_length}`;
    else if (worker.running) renewal = "ChatGPT 续期中";
  }

  let summary = `${available} 个渠道可用`;
  if (loadState === "loading") summary = "正在读取号池";
  else if (loadState === "locked") summary = "解锁后可查看号池";
  else if (loadState === "error") summary = "号池读取失败";
  else if (pools.length === 0) summary = "暂无已注册渠道";
  else if (available === 0 && unavailable > 0) summary = "暂无已确认可用渠道";

  if (collapsed) {
    const label = ["管理号池", summary, alertText, renewal].filter(Boolean).join(" · ");
    return (
      <div className="flex justify-center border-t z-border p-2 shrink-0">
        <a href="#/pools" onClick={onManage} title={label} aria-label={label}
          className={`relative inline-flex size-9 items-center justify-center rounded-lg z-ghost-btn z-text-sec ${focusClass}`}>
          <Layers size={16} aria-hidden="true" />
          {(alertText || loadState === "error") && (
            <span className="status-dot-amber absolute right-1 top-1" aria-hidden="true" />
          )}
        </a>
      </div>
    );
  }

  return (
    <section aria-labelledby={headingId} className="shrink-0 border-t z-border px-3 py-2">
      <div className="flex items-center justify-between gap-2">
        <h2 id={headingId} className="flex items-center gap-2 text-xs font-semibold">
          <Layers size={14} aria-hidden="true" className="z-text-muted" />
          号池概览
        </h2>
        <a href="#/pools" onClick={onManage} aria-label="管理号池"
          className={`inline-flex min-h-8 items-center gap-1 rounded-md px-2 text-xs z-ghost-btn z-text-sec ${focusClass}`}>
          管理 <ArrowUpRight size={12} aria-hidden="true" />
        </a>
      </div>
      <div role="status" className="space-y-1 px-1 pb-1 text-xs leading-4">
        <p className="font-medium z-text-sec">{summary}</p>
        {alertText && <p className="text-[var(--pill-warn-text)]">{alertText}</p>}
        {renewal && <p className="z-text-muted">{renewal}</p>}
      </div>
      {pools.length > 0 && (
        <details className="group/pools mt-1">
          <summary className={`flex min-h-8 cursor-pointer list-none items-center justify-between gap-2 rounded-md px-1 text-xs z-ghost-btn z-text-sec [&::-webkit-details-marker]:hidden ${focusClass}`}>
            全部渠道（{pools.length}）
            <ChevronDown size={14} aria-hidden="true" className="group-open/pools:rotate-180" />
          </summary>
          <div role="region" aria-label="各渠道可用账号和总数" tabIndex={0}
            className={`max-h-[min(16rem,30dvh)] overflow-y-auto overscroll-contain rounded-md border z-border z-surface ${focusClass}`}>
            <div className="sticky top-0 flex justify-between gap-2 border-b z-border z-surface px-2 py-1.5 text-xs z-text-muted" aria-hidden="true">
              <span>渠道</span>
              <span>可用 / 总数</span>
            </div>
            <ul className="px-2">
              {pools.map(({ descriptor, stats, state }) => {
                const hasCounts = state === "available" || state === "depleted" || state === "empty";
                return (
                  <li key={descriptor.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-start gap-2 border-b z-border py-1.5 text-xs leading-4 last:border-0">
                    <div className="min-w-0">
                      <span className="break-words z-text-sec">{descriptor.name || descriptor.id}</span>
                      {(state === "depleted" || state === "empty") && (
                        <span className="block z-text-muted">{poolStateLabel[state]}</span>
                      )}
                    </div>
                    {hasCounts ? (
                      <span className="text-right font-mono-num whitespace-nowrap tabular-nums z-text">
                        <span className="sr-only">可用 </span>{stats.active}<span aria-hidden="true"> / </span><span className="sr-only">，总数 </span>{stats.total}
                      </span>
                    ) : (
                      <span className={state === "unavailable" ? "text-[var(--pill-warn-text)]" : "z-text-muted"}>
                        {poolStateLabel[state]}
                      </span>
                    )}
                  </li>
                );
              })}
            </ul>
          </div>
        </details>
      )}
    </section>
  );
}
