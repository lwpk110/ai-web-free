import React, { useMemo, useState } from "react";
import {
  AlertTriangle,
  Check,
  ExternalLink,
  Globe,
  RotateCcw,
  Search,
  Sparkles,
  X,
} from "lucide-react";
import { resetSingleProxyNode, type ProxyNodeStatus } from "../../api/client";
import {
  dispatchProxyUpdated,
  extractProxyHostPort,
  extractProxyPort,
  getEffectiveNodeRegion,
  getLatencyColorClass,
  getProxyDisplayName,
  getProxySourceLabel,
  getRegionInfo,
} from "../../lib/proxyDisplay";
import { formatRemainingCountdown } from "../ui";

export interface ProxyNodePickerProps {
  nodes: ProxyNodeStatus[];
  value: string;
  onChange: (proxyUrl: string) => void;
  disabled?: boolean;
  nowMs?: number;
  multiportEnabled?: boolean;
  multiportNodeCount?: number;
  singleNodeProtected?: boolean;
  compact?: boolean;
  onAfterReset?: () => void | Promise<void>;
}

type SortKey = "recommended" | "latency" | "port";

export const ProxyNodePicker: React.FC<ProxyNodePickerProps> = ({
  nodes,
  value,
  onChange,
  disabled = false,
  nowMs = Date.now(),
  multiportEnabled = false,
  multiportNodeCount = 0,
  singleNodeProtected = false,
  compact = false,
  onAfterReset,
}) => {
  const [search, setSearch] = useState("");
  const [regionFilter, setRegionFilter] = useState<string>("ALL");
  const [sortBy, setSortBy] = useState<SortKey>("recommended");
  const [resettingUrl, setResettingUrl] = useState<string | null>(null);

  // 仅当多端代理启用时才在号池选择器中暴露 clash_sub 节点
  const eligibleNodes = useMemo(() => {
    return nodes.filter((n) => {
      if (n.enabled === false || n.status === "disabled") return false;
      if (n.source === "clash_sub" && !multiportEnabled) return false;
      return true;
    });
  }, [nodes, multiportEnabled]);

  const regionPills = useMemo(() => {
    const counts = new Map<string, number>();
    let manualCount = 0;
    for (const n of eligibleNodes) {
      if (n.source !== "clash_sub") manualCount++;
      const r = getEffectiveNodeRegion(n) || "OTHER";
      counts.set(r, (counts.get(r) || 0) + 1);
    }
    const items: Array<{ key: string; label: string; count: number }> = [
      { key: "ALL", label: "全部", count: eligibleNodes.length },
    ];
    if (manualCount > 0 && eligibleNodes.some((n) => n.source === "clash_sub")) {
      items.push({ key: "MANUAL", label: "手动", count: manualCount });
    }
    const sortedRegions = Array.from(counts.entries()).sort((a, b) => b[1] - a[1]);
    for (const [code, count] of sortedRegions) {
      const info = getRegionInfo(code);
      items.push({
        key: code,
        label: info ? `${info.flag} ${info.code}` : code,
        count,
      });
    }
    return items;
  }, [eligibleNodes]);

  const filteredNodes = useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = eligibleNodes.filter((n) => {
      if (regionFilter === "MANUAL") {
        if (n.source === "clash_sub") return false;
      } else if (regionFilter !== "ALL") {
        const r = getEffectiveNodeRegion(n) || "OTHER";
        if (r !== regionFilter) return false;
      }
      if (!q) return true;
      const rCode = getEffectiveNodeRegion(n);
      const rInfo = getRegionInfo(rCode);
      const hay = [
        n.node_name || "",
        n.remark || "",
        n.url,
        rCode,
        rInfo?.name || "",
        String(extractProxyPort(n) || ""),
        n.exit_ip || "",
      ]
        .join(" ")
        .toLowerCase();
      return hay.includes(q);
    });

    return [...list].sort((a, b) => {
      const aHealthy = a.status === "active" ? 0 : 1;
      const bHealthy = b.status === "active" ? 0 : 1;
      if (aHealthy !== bHealthy) return aHealthy - bHealthy;

      if (sortBy === "latency") {
        const la = a.latency_ms > 0 ? a.latency_ms : 999999;
        const lb = b.latency_ms > 0 ? b.latency_ms : 999999;
        if (la !== lb) return la - lb;
      } else if (sortBy === "port") {
        const pa = extractProxyPort(a) || 999999;
        const pb = extractProxyPort(b) || 999999;
        if (pa !== pb) return pa - pb;
      } else {
        // recommended: 最少绑定优先 -> 低延迟优先
        if (a.bound_accounts !== b.bound_accounts) {
          return a.bound_accounts - b.bound_accounts;
        }
        const la = a.latency_ms > 0 ? a.latency_ms : 999999;
        const lb = b.latency_ms > 0 ? b.latency_ms : 999999;
        if (la !== lb) return la - lb;
      }
      return a.url.localeCompare(b.url);
    });
  }, [eligibleNodes, regionFilter, search, sortBy]);

  const handleQuickReset = async (e: React.MouseEvent, node: ProxyNodeStatus) => {
    e.stopPropagation();
    const targetId = node.id || node.url;
    setResettingUrl(node.url);
    try {
      await resetSingleProxyNode(targetId, false);
      dispatchProxyUpdated();
      if (onAfterReset) {
        await onAfterReset();
      }
    } catch {
      // ignore inline error; user can inspect in Proxy Center
    } finally {
      setResettingUrl(null);
    }
  };

  const isEmptyPool = eligibleNodes.length === 0;

  return (
    <div className="space-y-2 text-xs">
      {/* 搜索 + 排序栏 */}
      {eligibleNodes.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <div className="relative flex-1 min-w-[140px]">
            <Search
              size={12}
              className="absolute left-2.5 top-1/2 -translate-y-1/2 z-text-muted pointer-events-none"
            />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              disabled={disabled}
              placeholder="搜地区 / 节点名 / 端口..."
              className="w-full pl-7 pr-6 py-1.5 rounded-lg p-input text-xs"
            />
            {search && (
              <button
                type="button"
                onClick={() => setSearch("")}
                className="absolute right-2 top-1/2 -translate-y-1/2 z-text-muted hover:z-text cursor-pointer"
                aria-label="清空搜索"
              >
                <X size={11} />
              </button>
            )}
          </div>
          <select
            value={sortBy}
            onChange={(e) => setSortBy(e.target.value as SortKey)}
            disabled={disabled}
            aria-label="排序方式"
            className="px-2 py-1.5 rounded-lg p-input text-[11px] shrink-0"
          >
            <option value="recommended">空闲低延迟优先</option>
            <option value="latency">按延迟升序</option>
            <option value="port">按端口升序</option>
          </select>
        </div>
      )}

      {/* 地区快速筛选 Pill */}
      {regionPills.length > 2 && (
        <div className="flex flex-wrap gap-1">
          {regionPills.map((pill) => {
            const active = regionFilter === pill.key;
            return (
              <button
                key={pill.key}
                type="button"
                disabled={disabled}
                onClick={() => setRegionFilter(pill.key)}
                className={`px-2 py-0.5 rounded-lg border text-[11px] transition-colors cursor-pointer ${
                  active
                    ? "z-primary-btn border-transparent font-medium"
                    : "z-border z-surface z-text-sec hover:z-text"
                }`}
              >
                {pill.label}{" "}
                <span className="font-mono-num opacity-75">{pill.count}</span>
              </button>
            );
          })}
        </div>
      )}

      {/* 节点列表容器 */}
      <div
        className={`rounded-xl border z-border overflow-y-auto divide-y z-border ${
          compact ? "max-h-56" : "max-h-72"
        }`}
        style={{ background: "var(--bg-surface)" }}
      >
        {/* 仅当代理池为空时允许直连选项（决策 #4：代理池非空时隐藏直连避免报 400） */}
        {isEmptyPool && (
          <button
            type="button"
            disabled={disabled}
            onClick={() => onChange("")}
            className={`w-full px-3 py-2.5 text-left flex items-center justify-between gap-2 transition-colors cursor-pointer ${
              value === "" ? "bg-primary/8" : "z-row-hover"
            }`}
          >
            <div className="flex items-center gap-2 min-w-0">
              <Globe size={13} className="z-text-muted shrink-0" />
              <div className="min-w-0">
                <div className="font-medium z-text">直连出口（当前代理池为空）</div>
                <div className="text-[11px] z-text-muted">
                  暂无可用代理节点，可前往代理中心添加或开启多端代理
                </div>
              </div>
            </div>
            {value === "" && <Check size={14} className="text-primary shrink-0" />}
          </button>
        )}

        {!isEmptyPool && filteredNodes.length === 0 && (
          <div className="px-3 py-5 text-center z-text-muted text-[11px]">
            当前筛选条件下无匹配代理节点
          </div>
        )}

        {filteredNodes.map((node) => {
          const selected = value === node.url;
          const isCooling = node.status === "cooling";
          const canSelect = !isCooling || singleNodeProtected;
          const regionInfo = getRegionInfo(getEffectiveNodeRegion(node));
          const displayName = getProxyDisplayName(node);
          const port = extractProxyPort(node);
          const hostPort = extractProxyHostPort(node.url);
          const coolStr = isCooling
            ? formatRemainingCountdown(node.cooldown_until, nowMs)
            : "";

          return (
            <div
              key={node.id || node.url}
              onClick={() => {
                if (!disabled && canSelect) onChange(node.url);
              }}
              role="option"
              aria-selected={selected}
              className={`px-3 py-2 flex items-center justify-between gap-2 transition-colors ${
                !canSelect || disabled
                  ? "opacity-60 cursor-not-allowed"
                  : "cursor-pointer z-row-hover"
              } ${selected ? "bg-primary/10" : ""}`}
            >
              <div className="min-w-0 flex-1 space-y-0.5">
                <div className="flex items-center gap-1.5 min-w-0">
                  <span
                    className={
                      isCooling ? "status-dot-amber shrink-0" : "status-dot-green shrink-0"
                    }
                  />
                  {regionInfo && (
                    <span className="px-1.5 py-0.25 rounded border z-pill-info font-mono-num text-[10.5px] shrink-0">
                      {regionInfo.flag} {regionInfo.code}
                    </span>
                  )}
                  <span
                    className="font-medium z-text truncate"
                    title={displayName}
                  >
                    {displayName}
                  </span>
                  <span className="px-1.5 py-0.25 rounded border z-border text-[10px] z-text-muted shrink-0">
                    {getProxySourceLabel(node.source)}
                  </span>
                </div>

                <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[10.5px] font-mono-num z-text-muted pl-3">
                  <span>{port > 0 && node.source === "clash_sub" ? `端口 :${port}` : hostPort}</span>
                  {node.latency_ms > 0 && (
                    <span className={getLatencyColorClass(node.latency_ms)}>
                      {node.latency_ms}ms
                    </span>
                  )}
                  <span>已绑 {node.bound_accounts} 号</span>
                  {isCooling && (
                    <span className="text-amber-600 dark:text-amber-400">
                      熔断{coolStr ? ` ${coolStr}` : ""}
                      {singleNodeProtected ? " (单节点保护可用)" : ""}
                    </span>
                  )}
                </div>
              </div>

              <div className="flex items-center gap-1.5 shrink-0">
                {isCooling && (
                  <button
                    type="button"
                    disabled={resettingUrl === node.url}
                    onClick={(e) => void handleQuickReset(e, node)}
                    title="立即解除熔断并重新启用"
                    className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300 text-[10.5px] font-medium cursor-pointer hover:bg-amber-500/20"
                  >
                    <RotateCcw
                      size={10}
                      className={resettingUrl === node.url ? "animate-spin" : ""}
                    />
                    <span>解除熔断</span>
                  </button>
                )}
                {selected && (
                  <span className="w-5 h-5 rounded-full bg-primary text-primary-foreground flex items-center justify-center">
                    <Check size={11} />
                  </span>
                )}
              </div>
            </div>
          );
        })}
      </div>

      {/* 多端代理未启用时的清晰引导 */}
      {!multiportEnabled && (
        <div className="rounded-xl border border-sky-500/25 bg-sky-500/5 px-2.5 py-2 flex items-center justify-between gap-2 text-[11px]">
          <div className="flex items-center gap-1.5 z-text-sec min-w-0">
            <Sparkles size={12} className="text-sky-500 shrink-0" />
            <span className="truncate">
              {multiportNodeCount > 0
                ? `多端代理当前未启用（库内已有 ${multiportNodeCount} 个多端口节点），开启后可按地区选择独立端口`
                : "如需按美国/日本/新加坡等地区分配独立多端口，可前往代理中心启用多端代理"}
            </span>
          </div>
          <a
            href="#/network"
            className="inline-flex items-center gap-1 text-sky-600 dark:text-sky-400 font-medium shrink-0 hover:underline"
          >
            <span>代理中心</span>
            <ExternalLink size={10} />
          </a>
        </div>
      )}

      {/* 所有节点均熔断且非单节点保护时的提示 */}
      {!isEmptyPool &&
        !singleNodeProtected &&
        !eligibleNodes.some((n) => n.status === "active") && (
          <div className="rounded-xl border border-amber-500/30 bg-amber-500/10 px-2.5 py-2 flex items-center gap-1.5 text-[11px] text-amber-700 dark:text-amber-300">
            <AlertTriangle size={12} className="shrink-0" />
            <span>当前所有可用代理均处于熔断冷却，可点击上方节点右侧「解除熔断」立即恢复。</span>
          </div>
        )}
    </div>
  );
};
