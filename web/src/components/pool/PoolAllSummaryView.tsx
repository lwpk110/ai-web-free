import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  ArrowRight,
  CheckCircle2,
  Loader2,
  RefreshCw,
} from "lucide-react";
import {
  fetchAccounts,
  probeAllAccounts,
  type AccountView,
  type ProviderSummary,
} from "../../api/client";
import { ChannelMark } from "../branding/ChannelMark";
import { StatusBadge } from "../ui";
import {
  aggregatePoolHealth,
  CAPABILITY_META,
  getChannelConfig,
  getChannelDisplayName,
  getProviderCoolingCount,
  getProviderHealthDotClass,
  normalizeProviderCapabilities,
} from "./poolChannelConfig";

interface CrossChannelAbnormalItem {
  providerId: string;
  providerName: string;
  account: AccountView;
}

export interface PoolAllSummaryViewProps {
  providers: ProviderSummary[];
  nowMs: number;
  onSelectProvider: (providerId: string) => void;
  onRefreshAll: () => Promise<void>;
  onNotice: (notice: { type: "info" | "success" | "error"; text: string }) => void;
}

export const PoolAllSummaryView: React.FC<PoolAllSummaryViewProps> = ({
  providers,
  nowMs,
  onSelectProvider,
  onRefreshAll,
  onNotice,
}) => {
  const agg = useMemo(() => aggregatePoolHealth(providers), [providers]);
  const [abnormalItems, setAbnormalItems] = useState<CrossChannelAbnormalItem[]>([]);
  const [loadingAbnormal, setLoadingAbnormal] = useState(false);
  const [probingAllChannels, setProbingAllChannels] = useState(false);

  const loadCrossChannelAbnormal = useCallback(async () => {
    const targets = agg.configuredProviders.filter(
      (p) => !getChannelConfig(p).isBuiltinService || p.stats.active === 0
    );
    if (targets.length === 0) {
      setAbnormalItems([]);
      return;
    }
    setLoadingAbnormal(true);
    try {
      const results = await Promise.allSettled(
        targets.map(async (p) => {
          const res = await fetchAccounts(p.descriptor.id, "", "", "");
          return {
            providerId: p.descriptor.id,
            providerName: getChannelDisplayName(p),
            accounts: res.accounts || [],
          };
        })
      );
      const collected: CrossChannelAbnormalItem[] = [];
      for (const r of results) {
        if (r.status !== "fulfilled") continue;
        const { providerId, providerName, accounts } = r.value;
        for (const acc of accounts) {
          if (acc.status !== "active" || acc.image_limited) {
            collected.push({ providerId, providerName, account: acc });
          }
        }
      }
      // Prioritize rate_limited / image_limited / expired / pending / banned
      const rank: Record<string, number> = {
        rate_limited: 1,
        expired: 2,
        pending: 3,
        banned: 4,
        disabled: 5,
        standby: 6,
      };
      collected.sort((a, b) => {
        const ra = a.account.image_limited ? 0 : (rank[a.account.status] ?? 9);
        const rb = b.account.image_limited ? 0 : (rank[b.account.status] ?? 9);
        if (ra !== rb) return ra - rb;
        return a.providerId.localeCompare(b.providerId);
      });
      setAbnormalItems(collected);
    } finally {
      setLoadingAbnormal(false);
    }
  }, [agg.configuredProviders]);

  useEffect(() => {
    void loadCrossChannelAbnormal();
  }, [loadCrossChannelAbnormal]);

  const handleProbeAllChannels = async () => {
    const targets = agg.configuredProviders.filter(
      (p) => !getChannelConfig(p).isBuiltinService
    );
    if (targets.length === 0) {
      onNotice({ type: "info", text: "暂无可测活的已配置渠道" });
      return;
    }
    setProbingAllChannels(true);
    try {
      const settled = await Promise.allSettled(
        targets.map((p) => probeAllAccounts(p.descriptor.id, true))
      );
      const okCount = settled.filter((s) => s.status === "fulfilled").length;
      onNotice({
        type: okCount > 0 ? "success" : "error",
        text: `已向 ${okCount}/${targets.length} 个已配置渠道发起并发健康测活`,
      });
      await onRefreshAll();
      await loadCrossChannelAbnormal();
    } catch (e: any) {
      onNotice({
        type: "error",
        text: `全池测活触发失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setProbingAllChannels(false);
    }
  };

  return (
    <div className="space-y-4">
      {/* Header */}
      <div className="p-card rounded-2xl p-4 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-base font-semibold tracking-tight">
            全池总览与跨渠道异常巡检
          </h2>
          <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs z-text-sec font-mono-num">
            <span>
              覆盖 <strong className="z-text">{agg.configuredProviders.length}</strong> 个已接入渠道
            </span>
            <span>
              · 就绪{" "}
              <strong style={{ color: "var(--pill-success-text)" }}>
                {agg.activeAccounts}
              </strong>{" "}
              / {agg.totalAccounts} ({agg.healthPct}%)
            </span>
            <span>
              · 冷却{" "}
              <strong style={{ color: "var(--pill-warn-text)" }}>
                {agg.coolingAccounts}
              </strong>
            </span>
            <span>
              · 失效/封禁{" "}
              <strong style={{ color: "var(--pill-danger-text)" }}>
                {agg.badAccounts}
              </strong>
            </span>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2 text-xs">
          <button
            type="button"
            onClick={() => {
              void onRefreshAll();
              void loadCrossChannelAbnormal();
            }}
            disabled={loadingAbnormal}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
          >
            <RefreshCw size={12} className={loadingAbnormal ? "animate-spin" : ""} />
            <span>刷新全池</span>
          </button>
          <button
            type="button"
            onClick={() => void handleProbeAllChannels()}
            disabled={probingAllChannels}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
          >
            {probingAllChannels ? (
              <Loader2 size={12} className="animate-spin" />
            ) : (
              <Activity size={12} />
            )}
            <span>{probingAllChannels ? "测活派发中..." : "全渠道并发测活"}</span>
          </button>
        </div>
      </div>

      {/* Compact Multi-Channel Health Cards */}
      <div className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3 text-xs">
        {agg.enabledProviders.map((p) => {
          const cfg = getChannelConfig(p);
          const caps = normalizeProviderCapabilities(p);
          const cooling = getProviderCoolingCount(p.stats);
          const pct =
            p.stats.total > 0 ? Math.round((p.stats.active / p.stats.total) * 100) : 0;

          return (
            <button
              key={p.descriptor.id}
              type="button"
              onClick={() => onSelectProvider(p.descriptor.id)}
              className="p-card p-card-interactive rounded-xl p-3 text-left flex flex-col gap-2 cursor-pointer"
            >
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 font-semibold min-w-0">
                  <ChannelMark channel={p.descriptor.id} />
                  <span className="truncate">{getChannelDisplayName(p)}</span>
                </div>
                <span className="inline-flex items-center gap-1 font-mono-num font-semibold shrink-0">
                  {cfg.isBuiltinService && p.stats.total <= 1
                    ? p.stats.active > 0
                      ? "内置"
                      : "未配"
                    : `${p.stats.active}/${p.stats.total}`}
                  <span aria-hidden="true" className={getProviderHealthDotClass(p)} />
                </span>
              </div>
              <div className="flex flex-wrap items-center justify-between gap-1">
                <div className="flex flex-wrap gap-1">
                  {caps.map((cap) => (
                    <span
                      key={cap}
                      className={`px-1.5 py-0.25 rounded border text-[10px] font-medium ${CAPABILITY_META[cap].badgeClass}`}
                    >
                      {CAPABILITY_META[cap].label}
                    </span>
                  ))}
                </div>
                <span className="text-[11px] z-text-muted font-mono-num">
                  {p.stats.total > 0
                    ? `${pct}%${cooling > 0 ? ` · ${cooling}冷却` : ""}`
                    : "待配置 →"}
                </span>
              </div>
            </button>
          );
        })}
      </div>

      {/* Cross-Channel Abnormal / Pending Accounts Table */}
      <div className="p-card rounded-2xl overflow-hidden text-xs">
        <div className="px-4 py-3 border-b z-border flex flex-wrap items-center justify-between gap-2">
          <div className="font-semibold">
            跨渠道异常与待处理账号
            <span className="ml-2 font-mono-num text-[11px] z-text-muted font-normal">
              ({abnormalItems.length} 项)
            </span>
          </div>
          <span className="text-[11px] z-text-muted">
            点击任意行直达对应渠道号池处理
          </span>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr
                className="border-b z-border z-text-muted"
                style={{ background: "var(--bg-input)" }}
              >
                <th className="py-2.5 px-4 font-medium">所属渠道</th>
                <th className="py-2.5 px-3 font-medium">账号 / 备注</th>
                <th className="py-2.5 px-3 font-medium">状态</th>
                <th className="py-2.5 px-3 font-medium">诊断说明</th>
                <th className="py-2.5 px-4 font-medium text-right">快捷操作</th>
              </tr>
            </thead>
            <tbody className="divide-y z-border">
              {loadingAbnormal ? (
                <tr>
                  <td colSpan={5} className="py-10 text-center z-text-muted">
                    <span className="inline-flex items-center gap-2">
                      <Loader2 size={14} className="animate-spin" />
                      <span>正在巡检各渠道异常账号...</span>
                    </span>
                  </td>
                </tr>
              ) : abnormalItems.length === 0 ? (
                <tr>
                  <td colSpan={5} className="py-10 text-center z-text-muted">
                    <span className="inline-flex items-center gap-2" style={{ color: "var(--pill-success-text)" }}>
                      <CheckCircle2 size={15} />
                      <span>全渠道账号运行正常，当前无异常或待处理项</span>
                    </span>
                  </td>
                </tr>
              ) : (
                abnormalItems.slice(0, 80).map(({ providerId, providerName, account }) => {
                  const diag =
                    account.last_renew_error ||
                    account.last_error ||
                    account.last_action_summary ||
                    (account.image_limited
                      ? "生图额度冷却中，常规对话仍可用"
                      : account.status === "pending"
                        ? "等待完成登录或凭据激活"
                        : account.status === "banned"
                          ? "上游已封禁，建议执行清理"
                          : "需要前往渠道检查");

                  return (
                    <tr
                      key={`${providerId}:${account.id}`}
                      onClick={() => onSelectProvider(providerId)}
                      className="z-row-hover cursor-pointer"
                    >
                      <td className="py-2.5 px-4 whitespace-nowrap">
                        <span className="px-2 py-0.5 rounded-md border z-border z-muted font-medium text-[11px]">
                          {providerName}
                        </span>
                      </td>
                      <td className="py-2.5 px-3">
                        <div className="font-mono-num font-medium truncate max-w-[220px]">
                          {account.email || account.account_name || account.id}
                        </div>
                        {account.remark && (
                          <div className="text-[11px] z-text-muted truncate max-w-[220px] mt-0.5">
                            {account.remark}
                          </div>
                        )}
                      </td>
                      <td className="py-2.5 px-3 whitespace-nowrap">
                        <StatusBadge
                          status={account.status}
                          imageLimited={account.image_limited}
                          renewState={account.renew_state}
                          activeAction={account.active_action}
                          actionPhase={account.action_phase}
                          actionPhaseLabel={account.action_phase_label}
                          actionQueuePos={account.action_queue_pos}
                          actionStartedAt={account.action_started_at}
                          nowMs={nowMs}
                        />
                      </td>
                      <td
                        className="py-2.5 px-3 z-text-sec max-w-[300px] truncate"
                        title={diag}
                      >
                        {diag}
                      </td>
                      <td className="py-2.5 px-4 text-right whitespace-nowrap">
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            onSelectProvider(providerId);
                          }}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn font-medium cursor-pointer"
                        >
                          <span>去处理</span>
                          <ArrowRight size={11} />
                        </button>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
        {abnormalItems.length > 80 && (
          <div className="px-4 py-2 border-t z-border text-[11px] z-text-muted text-center">
            仅展示前 80 条异常记录，请点击左侧具体渠道查看完整列表
          </div>
        )}
      </div>
    </div>
  );
};
