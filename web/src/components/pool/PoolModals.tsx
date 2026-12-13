import React, { useEffect, useMemo, useState } from "react";
import {
  Activity,
  Check,
  Dices,
  ExternalLink,
  Globe,
  Layers,
  Loader2,
  Pause,
  Pencil,
  Play,
  ShieldAlert,
  Shuffle,
  SlidersHorizontal,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";
import type {
  AccountActionType,
  AccountView,
  PoolStats,
  ProxyNodeStatus,
} from "../../api/client";
import { ProxyNodePicker } from "../proxy/ProxyNodePicker";
import {
  getEffectiveNodeRegion,
  getProxyDisplayName,
  getRegionInfo,
} from "../../lib/proxyDisplay";

export type BulkProxyAssignMode = "fixed" | "random_multiport" | "distribute";

export interface BulkEditModalProps {
  open: boolean;
  tab: "state" | "proxy" | "danger";
  selectedCount: number;
  supportsProxyBinding?: boolean;
  proxyNodes: ProxyNodeStatus[];
  activeProfile?: string;
  multiportEnabled?: boolean;
  multiportNodeCount?: number;
  multiportSourceProfile?: string;
  otherProfileMultiportCount?: number;
  enablingMultiport?: boolean;
  initialProxyMode?: BulkProxyAssignMode;
  singleNodeProtected?: boolean;
  nowMs?: number;
  bulkProxyUrl: string;
  updatingProxy: boolean;
  bulkOperatingAction: string | null;
  isPlannedProvider: boolean;
  onChangeTab: (tab: "state" | "proxy" | "danger") => void;
  onChangeProxyUrl: (url: string) => void;
  onBulkAction: (action: AccountActionType) => void;
  onBulkProxyUpdate: (options?: {
    mode?: BulkProxyAssignMode;
    regions?: string[];
  }) => void;
  onEnableMultiport?: () => Promise<void>;
  onRefreshProxies?: () => Promise<void>;
  onOpenBulkDelete: () => void;
  onClose: () => void;
}

export const BulkEditModal: React.FC<BulkEditModalProps> = ({
  open,
  tab,
  selectedCount,
  supportsProxyBinding = true,
  proxyNodes,
  activeProfile = "home",
  multiportEnabled = false,
  multiportNodeCount = 0,
  multiportSourceProfile = "",
  otherProfileMultiportCount = 0,
  enablingMultiport = false,
  initialProxyMode = "fixed",
  singleNodeProtected = false,
  nowMs = Date.now(),
  bulkProxyUrl,
  updatingProxy,
  bulkOperatingAction,
  isPlannedProvider,
  onChangeTab,
  onChangeProxyUrl,
  onBulkAction,
  onBulkProxyUpdate,
  onEnableMultiport,
  onRefreshProxies,
  onOpenBulkDelete,
  onClose,
}) => {
  const [assignMode, setAssignMode] = useState<BulkProxyAssignMode>(initialProxyMode);
  const [selectedRegions, setSelectedRegions] = useState<string[]>([]);

  useEffect(() => {
    if (open) {
      setAssignMode(initialProxyMode);
      setSelectedRegions([]);
    }
  }, [open, initialProxyMode]);

  const usableNodes = useMemo(() => {
    return proxyNodes.filter((n) => {
      if (n.enabled === false || n.status === "disabled") return false;
      if (n.source === "clash_sub" && !multiportEnabled) return false;
      return n.status === "active" || singleNodeProtected;
    });
  }, [proxyNodes, multiportEnabled, singleNodeProtected]);

  const usableMultiportNodes = useMemo(() => {
    return usableNodes.filter((n) => n.source === "clash_sub");
  }, [usableNodes]);

  const modePoolNodes = assignMode === "random_multiport" ? usableMultiportNodes : usableNodes;

  const availableRegionGroups = useMemo(() => {
    const map = new Map<string, number>();
    for (const n of modePoolNodes) {
      const code = getEffectiveNodeRegion(n) || "OTHER";
      map.set(code, (map.get(code) || 0) + 1);
    }
    return Array.from(map.entries())
      .map(([code, count]) => ({
        code,
        count,
        info: getRegionInfo(code),
      }))
      .sort((a, b) => b.count - a.count);
  }, [modePoolNodes]);

  const filteredModeCandidates = useMemo(() => {
    if (selectedRegions.length === 0) return modePoolNodes;
    const set = new Set(selectedRegions);
    return modePoolNodes.filter((n) => set.has(getEffectiveNodeRegion(n) || "OTHER"));
  }, [modePoolNodes, selectedRegions]);

  const distributeCandidateCount = filteredModeCandidates.length;
  const pendingMultiportCount = otherProfileMultiportCount || multiportNodeCount;

  const toggleRegion = (code: string) => {
    setSelectedRegions((prev) =>
      prev.includes(code) ? prev.filter((c) => c !== code) : [...prev, code]
    );
  };

  const handleChangeAssignMode = (nextMode: BulkProxyAssignMode) => {
    setAssignMode(nextMode);
    setSelectedRegions([]);
  };

  if (!open) return null;
  const busy = updatingProxy || Boolean(bulkOperatingAction);

  return (
    <div
      className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
      onClick={() => !busy && onClose()}
    >
      <div
        className="p-surface z-text rounded-2xl max-w-2xl w-full max-h-[90vh] overflow-y-auto p-5 shadow-2xl space-y-4 text-xs"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between pb-3 border-b z-border">
          <div>
            <h3 className="text-sm font-semibold flex items-center gap-1.5">
              <SlidersHorizontal size={15} />
              <span>批量编辑与管理账号</span>
            </h3>
            <p className="z-text-muted mt-0.5">
              已选择 {selectedCount} 个账号进行批量操作
            </p>
          </div>
          <button
            type="button"
            disabled={busy}
            onClick={onClose}
            className="p-1 rounded-lg border z-border z-ghost-btn cursor-pointer"
            aria-label="关闭批量编辑"
          >
            <X size={14} />
          </button>
        </div>

        <div className="flex border-b z-border gap-4 font-medium">
          {(
            [
              { k: "state", label: "状态与健康" },
              ...(supportsProxyBinding ? [{ k: "proxy" as const, label: "出口代理绑定" }] : []),
              { k: "danger", label: "清理与移除" },
            ] as const
          ).map((t) => (
            <button
              key={t.k}
              type="button"
              onClick={() => onChangeTab(t.k)}
              className={`pb-2 -mb-px border-b-2 cursor-pointer transition-colors ${
                tab === t.k
                  ? t.k === "danger"
                    ? "border-red-500 text-red-500"
                    : "border-current z-text"
                  : "border-transparent z-text-muted hover:z-text"
              }`}
            >
              {t.label}
            </button>
          ))}
        </div>

        {tab === "state" && (
          <div className="space-y-2.5 py-1">
            <div className="flex items-center justify-between p-3 rounded-xl border z-border">
              <div>
                <div className="font-medium flex items-center gap-1.5 text-emerald-600 dark:text-emerald-400">
                  <Play size={13} />
                  <span>批量启用所选账号</span>
                </div>
                <p className="z-text-muted text-[11px] mt-0.5">
                  清除冷却与限流标记，恢复选中的 {selectedCount} 个账号参与调度。
                </p>
              </div>
              <button
                type="button"
                disabled={busy}
                onClick={() => onBulkAction("enable")}
                className="px-3 py-1.5 rounded-lg border border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 font-medium cursor-pointer shrink-0 disabled:opacity-50"
              >
                {bulkOperatingAction === "enable" ? "启用中..." : "立即启用"}
              </button>
            </div>

            <div className="flex items-center justify-between p-3 rounded-xl border z-border">
              <div>
                <div className="font-medium flex items-center gap-1.5 text-amber-600 dark:text-amber-400">
                  <Pause size={13} />
                  <span>批量停用所选账号</span>
                </div>
                <p className="z-text-muted text-[11px] mt-0.5">
                  将所选账号标记为已停用，暂停分发请求。
                </p>
              </div>
              <button
                type="button"
                disabled={busy}
                onClick={() => onBulkAction("disable")}
                className="px-3 py-1.5 rounded-lg border border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400 font-medium cursor-pointer shrink-0 disabled:opacity-50"
              >
                {bulkOperatingAction === "disable" ? "停用中..." : "立即停用"}
              </button>
            </div>

            <div className="flex items-center justify-between p-3 rounded-xl border z-border">
              <div>
                <div className="font-medium flex items-center gap-1.5 text-blue-600 dark:text-blue-400">
                  <Activity size={13} />
                  <span>批量探测与测活</span>
                </div>
                <p className="z-text-muted text-[11px] mt-0.5">
                  向所选账号并发发起上游健康检测并同步模型。
                </p>
              </div>
              <button
                type="button"
                disabled={busy}
                onClick={() => onBulkAction("probe")}
                className="px-3 py-1.5 rounded-lg border border-blue-500/30 bg-blue-500/10 text-blue-600 dark:text-blue-400 font-medium cursor-pointer shrink-0 disabled:opacity-50"
              >
                {bulkOperatingAction === "probe" ? "测活中..." : "开始测活"}
              </button>
            </div>
          </div>
        )}

        {tab === "proxy" && supportsProxyBinding && (
          <div className="space-y-3 py-1">
            {/* 当前激活 Profile 与 Mihomo 多端节点连通状态条 */}
            <div className="rounded-xl border z-border px-3 py-2 flex flex-wrap items-center justify-between gap-2 text-[11px]" style={{ background: "var(--bg-input)" }}>
              <div className="flex flex-wrap items-center gap-2 min-w-0">
                <span className="inline-flex items-center gap-1 font-medium z-text">
                  <Layers size={12} className="z-text-muted shrink-0" />
                  <span>当前激活 Profile：</span>
                  <code className="px-1.5 py-0.25 rounded border z-pill-success font-mono-num">
                    {activeProfile}
                  </code>
                </span>
                <span className="z-text-muted">·</span>
                <span className="z-text-sec">
                  {usableMultiportNodes.length > 0 ? (
                    <>
                      Mihomo 多端可用{" "}
                      <strong className="font-mono-num z-text">{usableMultiportNodes.length}</strong>{" "}
                      节点
                      {multiportSourceProfile && multiportSourceProfile !== activeProfile
                        ? `（已从 ${multiportSourceProfile} 纳入）`
                        : ""}
                    </>
                  ) : !multiportEnabled && pendingMultiportCount > 0 ? (
                    <>
                      检测到{" "}
                      {multiportSourceProfile && multiportSourceProfile !== activeProfile
                        ? `[${multiportSourceProfile}] `
                        : ""}
                      已有 <strong className="font-mono-num z-text">{pendingMultiportCount}</strong>{" "}
                      个 Mihomo 节点（未纳入当前环境）
                    </>
                  ) : (
                    "暂无已同步的 Mihomo 多端节点"
                  )}
                </span>
              </div>
              {!multiportEnabled && pendingMultiportCount > 0 && onEnableMultiport ? (
                <button
                  type="button"
                  disabled={busy || enablingMultiport}
                  onClick={() => void onEnableMultiport()}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg z-primary-btn text-[11px] font-medium cursor-pointer disabled:opacity-50 shrink-0"
                >
                  {enablingMultiport ? (
                    <Loader2 size={11} className="animate-spin" />
                  ) : (
                    <Sparkles size={11} />
                  )}
                  <span>
                    {enablingMultiport
                      ? "纳入中..."
                      : `一键纳入 Mihomo 节点 (${pendingMultiportCount})`}
                  </span>
                </button>
              ) : (
                <a
                  href="#/network"
                  className="inline-flex items-center gap-1 text-sky-600 dark:text-sky-400 font-medium hover:underline shrink-0"
                >
                  <span>管理代理中心</span>
                  <ExternalLink size={10} />
                </a>
              )}
            </div>

            {/* 策略切换：指定同一节点 / 随机分配多端代理 IP / 按地区自动均分 */}
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
              <button
                type="button"
                disabled={busy}
                onClick={() => handleChangeAssignMode("fixed")}
                className={`p-2.5 rounded-xl border text-left transition-all cursor-pointer ${
                  assignMode === "fixed"
                    ? "border-primary bg-primary/8"
                    : "z-border z-surface hover:z-text"
                }`}
              >
                <div className="font-semibold flex items-center gap-1.5">
                  <Globe size={13} />
                  <span>指定同一代理节点</span>
                </div>
                <div className="text-[11px] z-text-muted mt-0.5">
                  将选中的 {selectedCount} 个账号统一绑定到同一个出口
                </div>
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => handleChangeAssignMode("random_multiport")}
                className={`p-2.5 rounded-xl border text-left transition-all cursor-pointer ${
                  assignMode === "random_multiport"
                    ? "border-primary bg-primary/8"
                    : "z-border z-surface hover:z-text"
                }`}
              >
                <div className="font-semibold flex items-center gap-1.5">
                  <Dices size={13} />
                  <span>随机分配多端代理 IP</span>
                </div>
                <div className="text-[11px] z-text-muted mt-0.5">
                  从 Mihomo 多端节点中随机分散绑定（{usableMultiportNodes.length} 个可用）
                </div>
              </button>
              <button
                type="button"
                disabled={busy || usableNodes.length === 0}
                onClick={() => handleChangeAssignMode("distribute")}
                className={`p-2.5 rounded-xl border text-left transition-all cursor-pointer disabled:opacity-50 ${
                  assignMode === "distribute"
                    ? "border-primary bg-primary/8"
                    : "z-border z-surface hover:z-text"
                }`}
              >
                <div className="font-semibold flex items-center gap-1.5">
                  <Shuffle size={13} />
                  <span>按地区自动均分</span>
                </div>
                <div className="text-[11px] z-text-muted mt-0.5">
                  最少绑定优先分散到全部可用端口，最大化防风控
                </div>
              </button>
            </div>

            {assignMode === "fixed" ? (
              <div className="space-y-1.5">
                <label className="font-medium z-text-sec block">
                  选择出口代理节点
                </label>
                <ProxyNodePicker
                  nodes={proxyNodes}
                  value={bulkProxyUrl}
                  onChange={onChangeProxyUrl}
                  disabled={busy}
                  nowMs={nowMs}
                  activeProfile={activeProfile}
                  multiportEnabled={multiportEnabled}
                  multiportNodeCount={multiportNodeCount}
                  multiportSourceProfile={multiportSourceProfile}
                  otherProfileMultiportCount={otherProfileMultiportCount}
                  enablingMultiport={enablingMultiport}
                  onEnableMultiport={onEnableMultiport}
                  singleNodeProtected={singleNodeProtected}
                  onAfterReset={onRefreshProxies}
                />
                <p className="z-text-muted text-[11px]">
                  新代理将立即应用到所选 {selectedCount} 个账号并重建底层客户端。
                </p>
              </div>
            ) : assignMode === "random_multiport" ? (
              <div className="space-y-2.5 rounded-xl border z-border p-3">
                {usableMultiportNodes.length === 0 ? (
                  <div className="rounded-lg border border-amber-500/30 bg-amber-500/8 px-3 py-2.5 space-y-2 text-[11px] text-amber-800 dark:text-amber-300">
                    <div>
                      {!multiportEnabled && pendingMultiportCount > 0
                        ? `当前运行环境 [${activeProfile}] 尚未开启多端代理，库内${
                            multiportSourceProfile && multiportSourceProfile !== activeProfile
                              ? ` [${multiportSourceProfile}] `
                              : ""
                          }已有 ${pendingMultiportCount} 个 Mihomo 多端节点可直接纳入。`
                        : `当前运行环境 [${activeProfile}] 暂无可用的 Mihomo 多端代理节点，请先前往代理中心同步机场订阅并启动 Mihomo。`}
                    </div>
                    <div className="flex flex-wrap items-center gap-2">
                      {!multiportEnabled && pendingMultiportCount > 0 && onEnableMultiport && (
                        <button
                          type="button"
                          disabled={busy || enablingMultiport}
                          onClick={() => void onEnableMultiport()}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg z-primary-btn text-[11px] font-medium cursor-pointer disabled:opacity-50"
                        >
                          {enablingMultiport && <Loader2 size={11} className="animate-spin" />}
                          <span>一键纳入 Mihomo 多端节点 ({pendingMultiportCount})</span>
                        </button>
                      )}
                      <a
                        href="#/network"
                        className="inline-flex items-center gap-1 underline font-medium"
                      >
                        <span>前往代理中心配置</span>
                        <ExternalLink size={10} />
                      </a>
                    </div>
                  </div>
                ) : (
                  <>
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-medium z-text-sec">
                        限定随机分配地区（不选则从全部 {usableMultiportNodes.length} 个 Mihomo 多端节点中随机分散）
                      </span>
                      {selectedRegions.length > 0 && (
                        <button
                          type="button"
                          onClick={() => setSelectedRegions([])}
                          className="text-[11px] text-primary hover:underline cursor-pointer"
                        >
                          清空地区限制
                        </button>
                      )}
                    </div>
                    <div className="flex flex-wrap gap-1.5">
                      {availableRegionGroups.map((g) => {
                        const checked = selectedRegions.includes(g.code);
                        return (
                          <button
                            key={g.code}
                            type="button"
                            onClick={() => toggleRegion(g.code)}
                            className={`px-2.5 py-1 rounded-lg border text-xs transition-colors cursor-pointer ${
                              checked
                                ? "z-primary-btn border-transparent font-medium"
                                : "z-border z-surface z-text-sec hover:z-text"
                            }`}
                          >
                            {g.info ? `${g.info.flag} ${g.info.name} (${g.code})` : g.code}{" "}
                            <span className="font-mono-num opacity-80">· {g.count} 节点</span>
                          </button>
                        );
                      })}
                    </div>
                    <div className="rounded-lg bg-sky-500/8 border border-sky-500/25 px-3 py-2 text-[11px] text-sky-700 dark:text-sky-300 space-y-1">
                      {distributeCandidateCount > 0 ? (
                        <>
                          <div>
                            将把所选 <strong>{selectedCount}</strong> 个账号随机洗牌分散绑定至{" "}
                            <strong>{distributeCandidateCount}</strong> 个 Mihomo 多端代理节点
                            {selectedCount <= distributeCandidateCount
                              ? "（账号数不超过节点数，每个账号分配独立出口 IP）"
                              : `（平均每节点约 ${Math.ceil(selectedCount / distributeCandidateCount)} 个账号）`}
                            。
                          </div>
                          <div className="z-text-muted truncate">
                            候选节点预览：
                            {filteredModeCandidates
                              .slice(0, 6)
                              .map((n) => getProxyDisplayName(n))
                              .join("、")}
                            {filteredModeCandidates.length > 6
                              ? ` 等 ${filteredModeCandidates.length} 个`
                              : ""}
                          </div>
                        </>
                      ) : (
                        <span>所选地区下暂无可用 Mihomo 多端节点，请调整地区选择。</span>
                      )}
                    </div>
                  </>
                )}
              </div>
            ) : (
              <div className="space-y-2.5 rounded-xl border z-border p-3">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-medium z-text-sec">
                    选择优先分配地区（不选则使用全部可用节点）
                  </span>
                  {selectedRegions.length > 0 && (
                    <button
                      type="button"
                      onClick={() => setSelectedRegions([])}
                      className="text-[11px] text-primary hover:underline cursor-pointer"
                    >
                      清空地区限制
                    </button>
                  )}
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {availableRegionGroups.map((g) => {
                    const checked = selectedRegions.includes(g.code);
                    return (
                      <button
                        key={g.code}
                        type="button"
                        onClick={() => toggleRegion(g.code)}
                        className={`px-2.5 py-1 rounded-lg border text-xs transition-colors cursor-pointer ${
                          checked
                            ? "z-primary-btn border-transparent font-medium"
                            : "z-border z-surface z-text-sec hover:z-text"
                        }`}
                      >
                        {g.info ? `${g.info.flag} ${g.info.name} (${g.code})` : g.code}{" "}
                        <span className="font-mono-num opacity-80">· {g.count} 节点</span>
                      </button>
                    );
                  })}
                </div>
                <div className="rounded-lg bg-emerald-500/8 border border-emerald-500/25 px-3 py-2 text-[11px] text-emerald-700 dark:text-emerald-300">
                  {distributeCandidateCount > 0 ? (
                    <>
                      将把所选 <strong>{selectedCount}</strong> 个账号按「当前绑定最少 + 延迟最低」均匀分配至{" "}
                      <strong>{distributeCandidateCount}</strong> 个健康代理节点（平均每节点约{" "}
                      <strong>{Math.ceil(selectedCount / distributeCandidateCount)}</strong> 个账号）。
                    </>
                  ) : (
                    <span>所选地区下暂无可用健康节点，请调整地区选择或先到代理中心解除熔断。</span>
                  )}
                </div>
              </div>
            )}

            <div className="flex justify-end pt-2">
              <button
                type="button"
                disabled={
                  busy ||
                  selectedCount === 0 ||
                  isPlannedProvider ||
                  (assignMode === "fixed"
                    ? bulkProxyUrl === "" && usableNodes.length > 0
                    : distributeCandidateCount === 0)
                }
                onClick={() =>
                  onBulkProxyUpdate(
                    assignMode === "fixed"
                      ? { mode: "fixed" }
                      : { mode: assignMode, regions: selectedRegions }
                  )
                }
                className="px-4 py-1.5 rounded-lg z-primary-btn font-medium cursor-pointer disabled:opacity-50"
              >
                {updatingProxy
                  ? "正在更新代理..."
                  : assignMode === "random_multiport"
                    ? `随机分配多端 IP 到 ${selectedCount} 个账号`
                    : assignMode === "distribute"
                      ? `按地区均分到 ${selectedCount} 个账号`
                      : "应用代理到所选账号"}
              </button>
            </div>
          </div>
        )}

        {tab === "danger" && (
          <div className="space-y-3 py-1">
            <div className="p-3.5 rounded-xl border border-red-500/30 bg-red-500/5 space-y-2.5">
              <div className="font-semibold text-red-600 dark:text-red-400 flex items-center gap-1.5">
                <ShieldAlert size={14} />
                <span>危险操作：彻底移除账号</span>
              </div>
              <p className="z-text-muted text-[11px] leading-relaxed">
                从号池与持久化数据库中永久删除所选的 {selectedCount} 个账号凭据与配置，移除后无法撤销。
              </p>
              <button
                type="button"
                onClick={() => {
                  onClose();
                  onOpenBulkDelete();
                }}
                className="px-3.5 py-1.5 rounded-lg bg-red-600 hover:bg-red-700 text-white font-medium cursor-pointer"
              >
                前往确认批量移除 ({selectedCount} 个)
              </button>
            </div>
          </div>
        )}

        <div className="flex justify-end pt-2 border-t z-border">
          <button
            type="button"
            disabled={busy}
            onClick={onClose}
            className="px-3.5 py-1.5 rounded-lg border z-border z-ghost-btn font-medium cursor-pointer"
          >
            关闭
          </button>
        </div>
      </div>
    </div>
  );
};

export interface BulkDeleteConfirmModalProps {
  open: boolean;
  selectedAccounts: AccountView[];
  deleting: boolean;
  onConfirm: () => void;
  onClose: () => void;
}

export const BulkDeleteConfirmModal: React.FC<BulkDeleteConfirmModalProps> = ({
  open,
  selectedAccounts,
  deleting,
  onConfirm,
  onClose,
}) => {
  if (!open) return null;
  const count = selectedAccounts.length;
  return (
    <div
      className="fixed inset-0 z-50 bg-black/60 backdrop-blur-xs flex items-center justify-center p-4"
      onClick={() => !deleting && onClose()}
    >
      <div
        className="p-surface z-text rounded-2xl max-w-md w-full p-5 shadow-2xl space-y-4 text-xs border border-red-500/30"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center gap-3">
          <div className="w-10 h-10 rounded-full bg-red-500/10 text-red-600 dark:text-red-400 flex items-center justify-center shrink-0 border border-red-500/20">
            <Trash2 size={18} />
          </div>
          <div>
            <h3 className="text-sm font-semibold text-red-600 dark:text-red-400">
              确认批量永久移除账号
            </h3>
            <p className="z-text-muted text-[11px] mt-0.5">
              已选择 <span className="font-semibold text-red-500">{count}</span>{" "}
              个账号，此操作不可撤销
            </p>
          </div>
        </div>

        <div className="max-h-36 overflow-y-auto rounded-xl border z-border p-2 divide-y z-border font-mono-num text-[11px]">
          {selectedAccounts.slice(0, 10).map((acc) => (
            <div key={acc.id} className="py-1 px-1 flex items-center justify-between">
              <span className="truncate max-w-[240px]">{acc.email || acc.id}</span>
              <span className="text-[10px] z-text-muted uppercase">{acc.status}</span>
            </div>
          ))}
          {count > 10 && (
            <div className="py-1 text-center z-text-muted italic text-[10px]">
              ...以及其余 {count - 10} 个账号
            </div>
          )}
        </div>

        <div className="flex justify-end gap-2 pt-2 border-t z-border">
          <button
            type="button"
            disabled={deleting}
            onClick={onClose}
            className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn font-medium cursor-pointer"
          >
            取消
          </button>
          <button
            type="button"
            disabled={deleting}
            onClick={onConfirm}
            className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-red-600 hover:bg-red-700 text-white font-medium cursor-pointer disabled:opacity-50"
          >
            {deleting ? (
              <>
                <Loader2 size={13} className="animate-spin" />
                <span>移除中...</span>
              </>
            ) : (
              <>
                <Trash2 size={13} />
                <span>确认移除 ({count})</span>
              </>
            )}
          </button>
        </div>
      </div>
    </div>
  );
};

export interface CleanBannedModalProps {
  open: boolean;
  activeProvider: string;
  stats: PoolStats | null;
  previewAccounts: AccountView[];
  loadingPreview: boolean;
  cleaning: boolean;
  clearRestrictions: boolean;
  onChangeClearRestrictions: (v: boolean) => void;
  onConfirm: () => void;
  onClose: () => void;
}

export const CleanBannedModal: React.FC<CleanBannedModalProps> = ({
  open,
  activeProvider,
  stats,
  previewAccounts,
  loadingPreview,
  cleaning,
  clearRestrictions,
  onChangeClearRestrictions,
  onConfirm,
  onClose,
}) => {
  if (!open) return null;
  const bannedCount = stats?.banned ?? previewAccounts.length;
  return (
    <div
      className="fixed inset-0 z-50 bg-black/60 backdrop-blur-xs flex items-center justify-center p-4"
      onClick={() => !cleaning && onClose()}
    >
      <div
        className="p-surface z-text rounded-2xl max-w-md w-full p-5 shadow-2xl space-y-4 text-xs border border-red-500/30"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center gap-3">
          <div className="w-10 h-10 rounded-full bg-red-500/10 text-red-600 dark:text-red-400 flex items-center justify-center shrink-0 border border-red-500/20">
            <Trash2 size={18} />
          </div>
          <div>
            <h3 className="text-sm font-semibold text-red-600 dark:text-red-400">
              一键清理封号数据
            </h3>
            <p className="z-text-muted text-[11px] mt-0.5">
              当前渠道（{activeProvider}）共有{" "}
              <span className="font-semibold text-red-500">{bannedCount}</span>{" "}
              个已封禁账号，清理后不可撤销
            </p>
          </div>
        </div>

        <div className="p-3 rounded-xl bg-red-500/5 border border-red-500/15 text-red-700 dark:text-red-300 text-[11px] leading-relaxed space-y-1">
          <div>将彻底删除以下关联数据（并通过同步引擎对齐远端库）：</div>
          <ul className="list-disc pl-4 space-y-0.5">
            <li>内存号池与数据库账号表 (pool_account_records)</li>
            <li>粘性代理映射与运行态 (account_profile_proxies / runtime_states)</li>
            {clearRestrictions && (
              <li>封禁黑名单记录 (account_restriction_records / banned_accounts.txt)</li>
            )}
          </ul>
        </div>

        <label className="flex items-start gap-2 cursor-pointer select-none px-1">
          <input
            type="checkbox"
            checked={clearRestrictions}
            onChange={(e) => onChangeClearRestrictions(e.target.checked)}
            disabled={cleaning}
            className="mt-0.5"
          />
          <span className="text-[11px] z-text-sec leading-relaxed">
            同步清理封禁黑名单记录（取消勾选则保留黑名单，以防误重新导入同邮箱）
          </span>
        </label>

        <div className="space-y-1.5">
          <div className="font-medium z-text-muted text-[11px]">待清理封禁账号预览：</div>
          <div className="max-h-36 overflow-y-auto rounded-xl border z-border p-2 divide-y z-border font-mono-num text-[11px]">
            {loadingPreview ? (
              <div className="py-2 text-center z-text-muted">加载中...</div>
            ) : previewAccounts.length === 0 ? (
              <div className="py-2 text-center z-text-muted">
                将按数据库 status=banned 扫描清理
              </div>
            ) : (
              <>
                {previewAccounts.slice(0, 10).map((acc) => (
                  <div
                    key={acc.id}
                    className="py-1 px-1 flex items-center justify-between gap-2"
                  >
                    <span className="truncate max-w-[220px]">{acc.email || acc.id}</span>
                    <span
                      className="text-[10px] text-red-500 truncate max-w-[140px]"
                      title={acc.last_error || "banned"}
                    >
                      {acc.last_error || "banned"}
                    </span>
                  </div>
                ))}
                {previewAccounts.length > 10 && (
                  <div className="py-1 text-center z-text-muted italic text-[10px]">
                    ...以及其余 {previewAccounts.length - 10} 个封禁账号
                  </div>
                )}
              </>
            )}
          </div>
        </div>

        <div className="flex justify-end gap-2 pt-2 border-t z-border">
          <button
            type="button"
            disabled={cleaning}
            onClick={onClose}
            className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn font-medium cursor-pointer"
          >
            取消
          </button>
          <button
            type="button"
            disabled={cleaning}
            onClick={onConfirm}
            className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-red-600 hover:bg-red-700 text-white font-medium cursor-pointer disabled:opacity-50"
          >
            {cleaning ? (
              <>
                <Loader2 size={13} className="animate-spin" />
                <span>清理中...</span>
              </>
            ) : (
              <>
                <Trash2 size={13} />
                <span>确认清理 ({bannedCount})</span>
              </>
            )}
          </button>
        </div>
      </div>
    </div>
  );
};

export interface EditCookieModalProps {
  account: AccountView | null;
  activeProvider: string;
  cookieValue: string;
  loading: boolean;
  saving: boolean;
  onChangeValue: (val: string) => void;
  onSave: () => void;
  onClose: () => void;
}

export const EditCookieModal: React.FC<EditCookieModalProps> = ({
  account,
  activeProvider,
  cookieValue,
  loading,
  saving,
  onChangeValue,
  onSave,
  onClose,
}) => {
  if (!account) return null;
  return (
    <div
      className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
      onClick={() => !saving && onClose()}
    >
      <div
        className="p-surface z-text rounded-2xl max-w-xl w-full max-h-[90vh] overflow-y-auto p-5 shadow-2xl space-y-4 text-xs"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between pb-3 border-b z-border">
          <div>
            <h3 className="text-sm font-semibold flex items-center gap-2">
              <Pencil size={14} className="text-emerald-500" />
              <span>编辑 Cookie 凭据</span>
            </h3>
            <p className="text-[11px] z-text-muted mt-0.5 font-mono-num">
              账号：{account.email || account.id}
            </p>
          </div>
          <button
            type="button"
            disabled={saving}
            onClick={onClose}
            className="p-1.5 rounded-lg z-ghost-btn cursor-pointer"
            aria-label="关闭"
          >
            <X size={14} />
          </button>
        </div>

        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <label className="font-medium z-text-sec">完整 Cookie 字符串</label>
            <span className="font-mono-num text-[11px] z-text-muted">
              长度：{cookieValue.trim().length} 字符
            </span>
          </div>
          {loading ? (
            <div className="flex items-center justify-center py-10 z-text-muted gap-2">
              <Loader2 size={14} className="animate-spin" />
              <span>正在加载当前 Cookie...</span>
            </div>
          ) : (
            <textarea
              rows={7}
              value={cookieValue}
              onChange={(e) => onChangeValue(e.target.value)}
              placeholder={
                activeProvider === "grok"
                  ? "粘贴 sso=...; sso-rw=... 或 JWT Token"
                  : activeProvider === "gemini"
                    ? "粘贴 Cookie-Editor JSON 数组或 __Secure-1PSID=...;"
                    : "粘贴包含 hatch_sess= 的完整 Cookie 字符串"
              }
              className="w-full p-2.5 rounded-xl p-code-box font-mono-num text-xs resize-y focus:outline-none"
            />
          )}
          <p className="text-[11px] z-text-muted">
            保存后会立即更新该账号凭据并将其状态重置为 active。
          </p>
        </div>

        <div className="flex justify-end gap-2 pt-2 border-t z-border">
          <button
            type="button"
            disabled={saving}
            onClick={onClose}
            className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn cursor-pointer"
          >
            取消
          </button>
          <button
            type="button"
            disabled={saving || loading || !cookieValue.trim()}
            onClick={onSave}
            className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
          >
            {saving ? (
              <Loader2 size={12} className="animate-spin" />
            ) : (
              <Check size={12} />
            )}
            <span>{saving ? "保存中..." : "保存并激活"}</span>
          </button>
        </div>
      </div>
    </div>
  );
};

export interface DeleteAccountModalProps {
  account: AccountView | null;
  onConfirm: (acc: AccountView) => void;
  onClose: () => void;
}

export const DeleteAccountModal: React.FC<DeleteAccountModalProps> = ({
  account,
  onConfirm,
  onClose,
}) => {
  if (!account) return null;
  return (
    <div
      className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="p-surface z-text rounded-2xl max-w-sm w-full p-5 shadow-2xl space-y-3 text-xs"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-sm font-semibold">确认移出账号？</h3>
        <p className="z-text-muted leading-relaxed">
          即将从运行时号池移除账号{" "}
          <span className="font-mono-num font-semibold z-text">
            {account.email || account.id}
          </span>
          ，确定继续吗？
        </p>
        <div className="flex justify-end gap-2 pt-2">
          <button
            type="button"
            onClick={onClose}
            className="px-3 py-1.5 rounded-xl border z-border z-ghost-btn cursor-pointer"
          >
            取消
          </button>
          <button
            type="button"
            onClick={() => onConfirm(account)}
            className="px-3.5 py-1.5 rounded-xl bg-rose-600 hover:bg-rose-700 text-white font-medium cursor-pointer"
          >
            确认移除
          </button>
        </div>
      </div>
    </div>
  );
};
