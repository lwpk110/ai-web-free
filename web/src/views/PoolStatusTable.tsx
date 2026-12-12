import { useId } from "react";
import { ArrowRight } from "lucide-react";
import type { PoolStats, ProviderSummary } from "../api/client";

export function readPoolCounts(provider: ProviderSummary | undefined): PoolStats | undefined {
  const stats = provider?.stats;
  if (
    provider?.descriptor.status !== "enabled" || provider.stats_available === false ||
    !stats || !Number.isSafeInteger(stats.active) || !Number.isSafeInteger(stats.total) ||
    stats.active < 0 || stats.total < stats.active
  ) return undefined;
  return stats;
}

export function PoolStatusTable({ providers, failed }: {
  providers: ProviderSummary[] | undefined;
  failed: boolean;
}) {
  const heading = useId();
  const message = failed ? "号池状态读取失败"
    : !providers ? "正在读取号池状态"
    : providers.length === 0 ? "暂无已注册渠道" : null;

  return (
    <section aria-labelledby={heading} className="min-w-0 border-t z-border">
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 py-2">
        <h2 id={heading} className="text-sm font-semibold">各渠道号池状态</h2>
        <a href="#/pools" className="inline-flex min-h-8 items-center gap-1 rounded-md px-2 text-xs font-medium z-text-sec z-ghost-btn focus-visible:ring-2 focus-visible:ring-ring">
          管理号池 <ArrowRight size={13} aria-hidden="true" />
        </a>
      </div>
      {message ? (
        <p role="status" className={`border-y z-border px-2 py-3 text-xs ${failed ? "text-[var(--pill-warn-text)]" : "z-text-muted"}`}>
          {message}
        </p>
      ) : (
        <table aria-labelledby={heading} className="w-full table-fixed border-collapse text-xs z-surface">
          <thead className="z-muted z-text-muted">
            <tr>
              <th scope="col" className="px-2 py-1.5 text-left font-medium sm:px-3">渠道</th>
              <th scope="col" className="w-[30%] px-2 py-1.5 text-left font-medium sm:w-1/4 sm:px-3">状态</th>
              <th scope="col" className="w-[29%] px-2 py-1.5 text-right font-medium sm:w-1/5 sm:px-3">可用 / 总数</th>
            </tr>
          </thead>
          <tbody>
            {providers?.map((provider) => {
              const { descriptor } = provider;
              const stats = readPoolCounts(provider);
              const [label, warning] = descriptor.status === "planned" ? ["规划中", false]
                : descriptor.status === "disabled" ? ["已停用", false]
                : !stats ? ["读取失败", true]
                : stats.total === 0 ? ["空池", true]
                : stats.active === 0 ? ["无可用账号", true] : ["正常", false];
              return (
                <tr key={descriptor.id} className="border-b z-border">
                  <th scope="row" className="px-2 py-1.5 text-left font-medium [overflow-wrap:anywhere] sm:px-3">
                    {descriptor.name || descriptor.id}
                  </th>
                  <td className={`px-2 py-1.5 [overflow-wrap:anywhere] sm:px-3 ${warning ? "text-[var(--pill-warn-text)]" : "z-text-sec"}`}>
                    {label}
                  </td>
                  <td className="px-2 py-1.5 text-right font-mono-num tabular-nums [overflow-wrap:anywhere] sm:px-3">
                    {stats ? `${stats.active} / ${stats.total}` : <><span aria-hidden="true">&mdash;</span><span className="sr-only">无统计</span></>}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
    </section>
  );
}
