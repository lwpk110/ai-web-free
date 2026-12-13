import React, { useMemo } from "react";
import {
  Activity,
  AlertTriangle,
  Check,
  Clock,
  Copy,
  ExternalLink,
  Globe,
  KeyRound,
  Loader2,
  LogIn,
  MessageSquare,
  Pause,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  ShieldCheck,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";
import {
  parseGeminiProfileMeta,
  type AccountActionType,
  type AccountView,
  type GeminiProfileMeta,
  type ProxyNodeStatus,
} from "../../api/client";
import { formatAccountProxyDisplay } from "../../lib/proxyDisplay";
import {
  ActionMenu,
  formatRelativeTimeAgo,
  formatRemainingCountdown,
  StatusBadge,
  type ActionMenuItem,
  type ActionMenuSection,
} from "../ui";
import { getChannelConfig } from "./poolChannelConfig";

export function isPlaceholderWebEmail(email?: string): boolean {
  const clean = (email || "").trim().toLowerCase();
  return (
    !clean ||
    /^muse-\d+@meta\.local$/.test(clean) ||
    /^gemini-\d+@google\.local$/.test(clean)
  );
}

export function getAccountPrimaryIdentity(
  acc: AccountView,
  providerId: string
): string {
  const isWebCookie = providerId === "meta_muse" || providerId === "gemini";
  if (isWebCookie && isPlaceholderWebEmail(acc.email) && acc.account_name) {
    return acc.account_name;
  }
  return acc.email || acc.chatgpt_account_id || acc.id;
}

export function getAvatarInitial(acc: AccountView): string {
  const src = (
    acc.account_name ||
    acc.email ||
    acc.chatgpt_account_id ||
    acc.id ||
    "A"
  ).trim();
  const ch = src.charAt(0).toUpperCase();
  return /[A-Z0-9\u4e00-\u9fa5]/.test(ch) ? ch : "A";
}

function getTtlBar(days?: number): { pct: number; color: string } {
  if (days === undefined) return { pct: 100, color: "var(--text-muted)" };
  if (days <= 0) return { pct: 4, color: "#ef4444" };
  if (days < 2.5) {
    return {
      pct: Math.max(12, Math.min(100, (days / 10) * 100)),
      color: "#f59e0b",
    };
  }
  return {
    pct: Math.max(18, Math.min(100, (days / 10) * 100)),
    color: "#10b981",
  };
}

function formatProxyShort(proxy?: string): string {
  if (!proxy) return "直连";
  try {
    return new URL(proxy).host || proxy;
  } catch {
    return proxy.replace(/^https?:\/\//, "").slice(0, 22);
  }
}

export interface PoolAccountTableProps {
  activeProvider: string;
  accounts: AccountView[];
  proxyNodes?: ProxyNodeStatus[];
  allProxyNodes?: ProxyNodeStatus[];
  multiportEnabled?: boolean;
  totalPoolCount: number;
  loading: boolean;
  hasActiveFilters: boolean;
  nowMs: number;
  selectedAccountIds: Set<string>;
  selectedQueuedCount: number;
  selectedHasKami: boolean;
  allVisibleSelected: boolean;
  actionLoadingKey: string | null;
  openMenuAccountId: string | null;
  copiedId: string | null;
  editingRemarkId: string | null;
  editingRemarkValue: string;
  savingRemarkId: string | null;
  remarkError: string | null;
  bulkOperatingAction: string | null;
  loggingInKami: boolean;
  updatingProxy: boolean;
  cancellingSelected: boolean;
  loginTaskActive: boolean;
  proxyUnavailable: boolean;
  /** Grok 生图额度行内胶囊按需开关（仅存在可用额度或付费号时开启） */
  showGrokImageQuota?: boolean;
  onToggleSelectAll: () => void;
  onToggleSelect: (id: string) => void;
  onClearSelection: () => void;
  onRowClick: (acc: AccountView) => void;
  onCopyText: (key: string, text: string) => void;
  onOpenEditRemark: (acc: AccountView) => void;
  onChangeRemarkValue: (val: string) => void;
  onSaveRemark: (acc: AccountView) => void;
  onCancelEditRemark: () => void;
  onAction: (acc: AccountView, action: AccountActionType) => void;
  onCancelQueuedAccount: (acc: AccountView) => void;
  onOpenEditCookie: (acc: AccountView) => void;
  onOpenWebAuthForAccount: (acc: AccountView) => void;
  onOpenMuseChat: (acc: AccountView) => void;
  onRequestDelete: (acc: AccountView) => void;
  onMenuOpenChange: (accountId: string, isOpen: boolean) => void;
  onOpenImport: () => void;
  onResetFilters: () => void;
  // Bulk floating bar callbacks
  onBulkAction: (action: AccountActionType) => void;
  onLoginSelectedKami: () => void;
  onCancelSelectedQueued: () => void;
  onOpenBulkProxy: () => void;
  onOpenBulkDelete: () => void;
}

export const PoolAccountTable: React.FC<PoolAccountTableProps> = ({
  activeProvider,
  accounts,
  proxyNodes = [],
  allProxyNodes,
  multiportEnabled = false,
  totalPoolCount,
  loading,
  hasActiveFilters,
  nowMs,
  selectedAccountIds,
  selectedQueuedCount,
  selectedHasKami,
  allVisibleSelected,
  actionLoadingKey,
  openMenuAccountId,
  copiedId,
  editingRemarkId,
  editingRemarkValue,
  savingRemarkId,
  remarkError,
  bulkOperatingAction,
  loggingInKami,
  updatingProxy,
  cancellingSelected,
  loginTaskActive,
  proxyUnavailable,
  showGrokImageQuota = false,
  onToggleSelectAll,
  onToggleSelect,
  onClearSelection,
  onRowClick,
  onCopyText,
  onOpenEditRemark,
  onChangeRemarkValue,
  onSaveRemark,
  onCancelEditRemark,
  onAction,
  onCancelQueuedAccount,
  onOpenEditCookie,
  onOpenWebAuthForAccount,
  onOpenMuseChat,
  onRequestDelete,
  onMenuOpenChange,
  onOpenImport,
  onResetFilters,
  onBulkAction,
  onLoginSelectedKami,
  onCancelSelectedQueued,
  onOpenBulkProxy,
  onOpenBulkDelete,
}) => {
  const channelCfg = getChannelConfig(activeProvider);
  const selectedCount = selectedAccountIds.size;
  const isWebCookieProvider =
    activeProvider === "meta_muse" || activeProvider === "gemini";

  const activeProxyMap = useMemo(() => {
    const m = new Map<string, ProxyNodeStatus>();
    for (const n of proxyNodes) m.set(n.url, n);
    return m;
  }, [proxyNodes]);

  const allProxyMap = useMemo(() => {
    const m = new Map<string, ProxyNodeStatus>();
    for (const n of allProxyNodes || proxyNodes) m.set(n.url, n);
    return m;
  }, [allProxyNodes, proxyNodes]);

  const renderChannelMetricCell = (acc: AccountView, isBanned: boolean) => {
    const pDisp = formatAccountProxyDisplay(
      acc.proxy,
      activeProxyMap,
      allProxyMap,
      multiportEnabled
    );
    const proxyShort = pDisp.isDirect ? "直连" : pDisp.shortLabel;
    const proxyBadge = (
      <span
        className={`inline-flex items-center gap-1 truncate max-w-[140px] ${
          pDisp.isInactiveOrRemoved || pDisp.isCooling || pDisp.isProbeFailed
            ? "text-amber-700 dark:text-amber-300 font-medium"
            : "z-text-muted"
        }`}
        title={pDisp.fullTitle}
      >
        {(pDisp.isInactiveOrRemoved || pDisp.isCooling || pDisp.isProbeFailed) && (
          <AlertTriangle size={10} className="shrink-0" />
        )}
        <span className="truncate">{proxyShort}</span>
      </span>
    );
    const proxyWarningBanner =
      pDisp.warningText && !pDisp.isDirect ? (
        <div
          className="text-[10px] px-1.5 py-0.25 rounded border border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300 truncate max-w-[185px]"
          title={pDisp.fullTitle}
        >
          {pDisp.warningText}
        </div>
      ) : null;

    if (activeProvider === "gemini") {
      const meta: GeminiProfileMeta | null = parseGeminiProfileMeta(
        acc.profile_meta
      );
      return (
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-1">
            {acc.plan_type && (
              <span className="px-1.5 py-0.25 rounded border border-blue-500/30 bg-blue-500/10 text-blue-600 dark:text-blue-400 font-mono-num text-[10.5px]">
                {acc.plan_type}
              </span>
            )}
            {meta && (
              <>
                <span
                  className={`px-1.5 py-0.25 rounded text-[10px] font-mono-num border ${
                    meta.has_1psid
                      ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
                      : "border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400"
                  }`}
                >
                  {meta.has_1psid ? "1PSID ✓" : "缺 1PSID"}
                </span>
                {meta.flow_access && (
                  <span className="px-1.5 py-0.25 rounded text-[10px] font-mono-num border border-purple-500/30 bg-purple-500/10 text-purple-600 dark:text-purple-400">
                    Flow ✓
                  </span>
                )}
                {meta.profile_dir_exists && (
                  <span className="px-1.5 py-0.25 rounded text-[10px] font-mono-num border border-cyan-500/30 bg-cyan-500/10 text-cyan-600 dark:text-cyan-400">
                    Profile
                  </span>
                )}
              </>
            )}
          </div>
          <div className="text-[11px] font-mono-num flex items-center gap-1 truncate max-w-[190px]">
            {proxyBadge}
            {acc.last_checked && (
              <span className="z-text-muted shrink-0">
                · {formatRelativeTimeAgo(acc.last_checked, nowMs) || "刚刚"}同步
              </span>
            )}
          </div>
          {proxyWarningBanner}
        </div>
      );
    }

    if (activeProvider === "meta_muse") {
      return (
        <div className="space-y-0.5">
          <div className="font-mono-num text-[11.5px] z-text-sec truncate max-w-[180px]">
            {acc.external_user_id ? `UID ${acc.external_user_id}` : "Web 会话"}
          </div>
          <div className="text-[11px] font-mono-num flex items-center gap-1 truncate max-w-[190px]">
            {proxyBadge}
            <span className="z-text-muted shrink-0">
              {acc.last_checked
                ? `· ${formatRelativeTimeAgo(acc.last_checked, nowMs) || "刚刚"}同步`
                : "· 持久 Cookie"}
            </span>
          </div>
          {proxyWarningBanner}
        </div>
      );
    }

    if (channelCfg.group === "apikey") {
      return (
        <div className="space-y-0.5">
          <div className="font-mono-num text-[11.5px] z-text-sec truncate max-w-[180px]">
            {acc.models_count
              ? `${acc.models_count} 可用模型`
              : acc.plan_type || "API Key 就绪"}
          </div>
          <div className="text-[11px] font-mono-num z-text-muted truncate max-w-[180px]">
            {channelCfg.supportsProxyBinding ? proxyBadge : "直连 API"}
            {acc.token_preview ? ` · ${acc.token_preview}` : ""}
          </div>
        </div>
      );
    }

    if (channelCfg.isBuiltinService) {
      return (
        <div className="space-y-0.5">
          <div className="font-mono-num text-[11.5px] z-text-sec">免鉴权内置服务</div>
          <div className="text-[11px] z-text-muted">开箱即用 · 本机直连</div>
        </div>
      );
    }

    // ChatGPT / Grok / Jimeng: TTL bar + readable proxy + credentials indicator
    const ttlBar = getTtlBar(acc.remaining_days);
    return (
      <div className="space-y-1 max-w-[190px]">
        <div className="flex items-center justify-between gap-2 font-mono-num text-[11px]">
          <span className="z-text-sec shrink-0">
            {acc.remaining_days !== undefined
              ? `TTL ${acc.remaining_days.toFixed(1)} 天`
              : acc.has_kami_credentials
                ? "卡密凭据"
                : acc.type === "cookie" || acc.type === "sso_cookie"
                  ? "SSO 会话"
                  : "免登会话"}
          </span>
          {channelCfg.supportsProxyBinding && proxyBadge}
        </div>
        {proxyWarningBanner}
        {acc.remaining_days !== undefined && (
          <div className="h-1 w-full rounded-full overflow-hidden z-muted">
            <div
              className="h-full rounded-full"
              style={{
                width: `${ttlBar.pct}%`,
                background: isBanned ? "var(--text-muted)" : ttlBar.color,
              }}
            />
          </div>
        )}
      </div>
    );
  };

  return (
    <div className="relative">
      <div className={selectedCount > 0 ? "pb-20" : undefined}>
        <div className="p-card rounded-2xl overflow-hidden">
          <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse text-xs">
            <thead>
              <tr
                className="border-b z-border z-text-muted"
                style={{ background: "var(--bg-input)" }}
              >
                <th className="py-2.5 px-3 w-9 text-center">
                  <input
                    type="checkbox"
                    checked={allVisibleSelected}
                    onChange={onToggleSelectAll}
                    disabled={accounts.length === 0}
                    aria-label="全量选择当前筛选账号"
                  />
                </th>
                <th className="py-2.5 px-3 font-medium">账号标识 / 备注</th>
                <th className="py-2.5 px-3 font-medium">状态与能力</th>
                <th className="py-2.5 px-3 font-medium">渠道关键指标</th>
                <th className="py-2.5 px-3 font-medium whitespace-nowrap">调用统计</th>
                <th className="py-2.5 px-4 font-medium text-right whitespace-nowrap">
                  操作
                </th>
              </tr>
            </thead>
            <tbody className="divide-y z-border">
              {loading && accounts.length === 0 ? (
                <tr>
                  <td colSpan={6} className="py-12 text-center z-text-muted">
                    <span className="inline-flex items-center gap-2">
                      <Loader2 size={15} className="animate-spin" />
                      <span>正在加载账号列表...</span>
                    </span>
                  </td>
                </tr>
              ) : accounts.length === 0 ? (
                <tr>
                  <td colSpan={6} className="py-12 text-center">
                    {totalPoolCount === 0 && !hasActiveFilters ? (
                      <div className="space-y-2.5">
                        <div className="z-text-sec font-medium">
                          当前渠道号池为空（0 个账号）
                        </div>
                        <div className="text-[11px] z-text-muted">
                          {channelCfg.supportsImport
                            ? "导入凭据或通过授权向导即可激活此渠道号池"
                            : "该内置服务无需手动导入账号，直接发起探测即可检查连通性"}
                        </div>
                        {channelCfg.supportsImport && (
                          <button
                            type="button"
                            onClick={onOpenImport}
                            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer"
                          >
                            <Plus size={13} />
                            <span>立即导入账号</span>
                          </button>
                        )}
                      </div>
                    ) : (
                      <div className="space-y-2">
                        <div className="z-text-muted">
                          当前搜索或筛选条件下无匹配账号
                        </div>
                        <button
                          type="button"
                          onClick={onResetFilters}
                          className="inline-flex items-center gap-1 px-3 py-1 rounded-lg border z-border z-surface z-ghost-btn font-medium cursor-pointer"
                        >
                          <RotateCcw size={12} />
                          <span>重置筛选条件</span>
                        </button>
                      </div>
                    )}
                  </td>
                </tr>
              ) : (
                accounts.map((acc) => {
                  const fullCool = formatRemainingCountdown(acc.cooldown_until, nowMs);
                  const imgCool = formatRemainingCountdown(
                    acc.image_cooldown_until,
                    nowMs
                  );
                  const renewCool = formatRemainingCountdown(
                    acc.renew_cooldown_until,
                    nowMs
                  );
                  const errTip = acc.last_renew_error || acc.last_error;
                  const lastSummary =
                    !acc.active_action && acc.last_action_summary
                      ? `${
                          formatRelativeTimeAgo(acc.last_action_at, nowMs)
                            ? `${formatRelativeTimeAgo(acc.last_action_at, nowMs)} · `
                            : ""
                        }${acc.last_action_summary}`
                      : "";
                  const showErrTip = errTip
                    ? !lastSummary ||
                      !acc.last_action_summary?.includes(errTip.slice(0, 24))
                    : false;

                  const isLocalBusy =
                    actionLoadingKey?.startsWith(`${acc.id}:`) ?? false;
                  const liveAction =
                    acc.active_action ||
                    (acc.renew_state === "running" || acc.renew_state === "queued"
                      ? "renew"
                      : "");
                  const isRowQueued =
                    liveAction !== "" &&
                    (acc.action_phase === "queued" ||
                      (!acc.active_action && acc.renew_state === "queued"));
                  const isQueueCancellable =
                    isRowQueued &&
                    (acc.active_action === "login" ||
                      acc.active_action === "renew" ||
                      acc.renew_state === "queued");
                  const isRowBusy = Boolean(liveAction) || isLocalBusy;
                  const isProbing =
                    acc.active_action === "probe" ||
                    actionLoadingKey === `${acc.id}:probe`;
                  const isLogging =
                    acc.active_action === "login" ||
                    acc.active_action === "renew" ||
                    acc.renew_state === "running" ||
                    acc.renew_state === "queued" ||
                    actionLoadingKey === `${acc.id}:login`;
                  const isRefreshing =
                    acc.active_action === "refresh" ||
                    actionLoadingKey === `${acc.id}:refresh`;
                  const isQuotaRefreshing = actionLoadingKey === `${acc.id}:refresh_quota`;
                  const isSyncingProfile =
                    actionLoadingKey === `${acc.id}:sync_profile`;
                  const isBanned = acc.status === "banned";
                  const selected = selectedAccountIds.has(acc.id);
                  const primaryIdentity = getAccountPrimaryIdentity(
                    acc,
                    activeProvider
                  );
                  const canEditCookie =
                    acc.type === "cookie" ||
                    acc.type === "sso_cookie" ||
                    acc.type === "local_profile" ||
                    activeProvider === "grok" ||
                    activeProvider === "meta_muse" ||
                    activeProvider === "gemini";
                  const canRefreshToken = Boolean(
                    acc.has_refresh_token || acc.has_session_token
                  );

                  // Determine 1 primary button per row
                  let primaryButton: React.ReactNode;
                  if (isQueueCancellable) {
                    primaryButton = (
                      <button
                        type="button"
                        disabled={actionLoadingKey === `${acc.id}:cancel`}
                        onClick={() => onCancelQueuedAccount(acc)}
                        className="px-2.5 py-1 rounded-lg border z-border z-surface hover:underline cursor-pointer disabled:opacity-50 font-medium text-[11.5px]"
                        style={{ color: "var(--pill-warn-text)" }}
                        title="从等待队列移除该账号"
                      >
                        {actionLoadingKey === `${acc.id}:cancel`
                          ? "取消中..."
                          : `取消排队${acc.action_queue_pos ? ` #${acc.action_queue_pos}` : ""}`}
                      </button>
                    );
                  } else if (activeProvider === "meta_muse") {
                    primaryButton = (
                      <button
                        type="button"
                        onClick={() => onOpenMuseChat(acc)}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn font-medium cursor-pointer text-[11.5px]"
                        title="打开 Muse 对话调优"
                      >
                        <MessageSquare size={11} />
                        <span>对话调优</span>
                      </button>
                    );
                  } else if (activeProvider === "gemini") {
                    primaryButton = (
                      <button
                        type="button"
                        disabled={isSyncingProfile}
                        onClick={() => onAction(acc, "sync_profile")}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-55 text-[11.5px]"
                        title="同步 Gemini 资料、Flow 权限与 PSIDTS"
                      >
                        <RefreshCw
                          size={11}
                          className={isSyncingProfile ? "animate-spin" : ""}
                        />
                        <span>{isSyncingProfile ? "同步中" : "同步资料"}</span>
                      </button>
                    );
                  } else if (
                    !isWebCookieProvider &&
                    acc.has_kami_credentials &&
                    (acc.status === "expired" || acc.status === "pending")
                  ) {
                    primaryButton = (
                      <button
                        type="button"
                        disabled={isLogging}
                        onClick={() => onAction(acc, "login")}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-60 text-[11.5px]"
                        title="执行卡密重登激活"
                      >
                        {isLogging ? (
                          <Loader2 size={11} className="animate-spin" />
                        ) : (
                          <LogIn size={11} />
                        )}
                        <span>{isLogging ? "重登中" : "重登"}</span>
                      </button>
                    );
                  } else {
                    primaryButton = (
                      <button
                        type="button"
                        disabled={isProbing || isLogging}
                        onClick={() => onAction(acc, "probe")}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-60 text-[11.5px]"
                        title="探测账号连通性"
                      >
                        {isProbing && <Loader2 size={11} className="animate-spin" />}
                        <span>
                          {isProbing ? "测活中" : channelCfg.primaryActionLabel}
                        </span>
                      </button>
                    );
                  }

                  // Build clean secondary overflow menu sections
                  const inspectItems: ActionMenuItem[] = [
                    {
                      key: "drawer",
                      label: "查看详情 / 凭据",
                      icon: <ShieldCheck size={12} />,
                      onClick: () => onRowClick(acc),
                    },
                    {
                      key: "edit_remark",
                      label: "编辑备注",
                      icon: <Pencil size={12} />,
                      onClick: () => onOpenEditRemark(acc),
                    },
                  ];
                  if (activeProvider === "grok") {
                    inspectItems.push({
                      key: "refresh_quota",
                      label: isQuotaRefreshing ? "刷新额度中..." : "刷新生图额度",
                      icon: isQuotaRefreshing ? <Loader2 size={12} className="animate-spin" /> : <RefreshCw size={12} />,
                      disabled: isQuotaRefreshing,
                      loading: isQuotaRefreshing,
                      onClick: () => onAction(acc, "refresh_quota"),
                    });
                  }
                  if (activeProvider === "meta_muse" || activeProvider === "gemini") {
                    inspectItems.push({
                      key: "probe",
                      label: isProbing ? "测活中..." : "健康测活",
                      icon: <Activity size={12} />,
                      disabled: isProbing,
                      loading: isProbing,
                      onClick: () => onAction(acc, "probe"),
                    });
                  }

                  const credItems: ActionMenuItem[] = [];
                  if (isWebCookieProvider) {
                    credItems.push({
                      key: "web_auth",
                      label: "Web 授权更新",
                      icon: <KeyRound size={12} />,
                      onClick: () => onOpenWebAuthForAccount(acc),
                    });
                  }
                  if (canEditCookie) {
                    credItems.push({
                      key: "edit_cookie",
                      label: "编辑 Cookie",
                      icon: <Pencil size={12} />,
                      onClick: () => onOpenEditCookie(acc),
                    });
                  }
                  if (activeProvider === "meta_muse") {
                    const openingWeb = actionLoadingKey === `${acc.id}:open_web`;
                    const syncingChrome =
                      actionLoadingKey === `${acc.id}:sync_chrome`;
                    credItems.push(
                      {
                        key: "open_web",
                        label: openingWeb ? "正在打开..." : "打开 Muse 网页",
                        icon: <ExternalLink size={12} />,
                        disabled: openingWeb,
                        loading: openingWeb,
                        onClick: () => onAction(acc, "open_web"),
                      },
                      {
                        key: "sync_profile",
                        label: isSyncingProfile ? "同步资料中..." : "同步资料",
                        icon: <RefreshCw size={12} />,
                        disabled: isSyncingProfile,
                        loading: isSyncingProfile,
                        onClick: () => onAction(acc, "sync_profile"),
                      },
                      {
                        key: "sync_chrome",
                        label: syncingChrome ? "从本机同步中..." : "从本机 Chrome 同步",
                        icon: <Sparkles size={12} />,
                        disabled: syncingChrome,
                        loading: syncingChrome,
                        onClick: () => onAction(acc, "sync_chrome"),
                      }
                    );
                  }
                  if (activeProvider === "gemini") {
                    const openingWeb = actionLoadingKey === `${acc.id}:open_web`;
                    const openingFlow = actionLoadingKey === `${acc.id}:open_flow`;
                    const syncingChrome =
                      actionLoadingKey === `${acc.id}:sync_chrome`;
                    credItems.push(
                      {
                        key: "open_web",
                        label: openingWeb ? "正在打开..." : "打开 Gemini 网页",
                        icon: <ExternalLink size={12} />,
                        disabled: openingWeb,
                        loading: openingWeb,
                        onClick: () => onAction(acc, "open_web"),
                      },
                      {
                        key: "open_flow",
                        label: openingFlow ? "正在打开..." : "打开 Labs Flow",
                        icon: <ExternalLink size={12} />,
                        disabled: openingFlow,
                        loading: openingFlow,
                        onClick: () => onAction(acc, "open_flow"),
                      },
                      {
                        key: "sync_chrome",
                        label: syncingChrome ? "同步中..." : "从调试端口同步",
                        icon: <Sparkles size={12} />,
                        disabled: syncingChrome,
                        loading: syncingChrome,
                        onClick: () => onAction(acc, "sync_chrome"),
                      }
                    );
                  }
                  if (!isWebCookieProvider && acc.has_kami_credentials) {
                    if (acc.status !== "expired" && acc.status !== "pending") {
                      credItems.push({
                        key: "login",
                        label: isLogging ? "重登中..." : "卡密重登",
                        icon: <LogIn size={12} />,
                        disabled: isLogging,
                        loading: isLogging,
                        onClick: () => onAction(acc, "login"),
                      });
                    }
                    if (acc.has_totp_secret) {
                      const loadingTotp = actionLoadingKey === `${acc.id}:totp`;
                      credItems.push({
                        key: "totp",
                        label: loadingTotp ? "获取 2FA 中..." : "2FA 动态码",
                        icon: <KeyRound size={12} />,
                        disabled: loadingTotp,
                        loading: loadingTotp,
                        onClick: () => onAction(acc, "totp"),
                      });
                    }
                  }
                  if (canRefreshToken) {
                    credItems.push({
                      key: "refresh",
                      label: isRefreshing ? "续期中..." : "刷新续期",
                      icon: <RefreshCw size={12} />,
                      disabled: isRefreshing || isLogging,
                      loading: isRefreshing,
                      onClick: () => onAction(acc, "refresh"),
                    });
                  }

                  const lifecycleItems: ActionMenuItem[] = [];
                  const togglingDisable =
                    actionLoadingKey === `${acc.id}:enable` ||
                    actionLoadingKey === `${acc.id}:disable`;
                  lifecycleItems.push({
                    key: acc.status === "disabled" ? "enable" : "disable",
                    label: acc.status === "disabled" ? "启用账号" : "停用账号",
                    icon:
                      acc.status === "disabled" ? (
                        <Play size={12} />
                      ) : (
                        <Pause size={12} />
                      ),
                    disabled: togglingDisable,
                    loading: togglingDisable,
                    onClick: () =>
                      onAction(
                        acc,
                        acc.status === "disabled" ? "enable" : "disable"
                      ),
                  });
                  if (acc.status === "active" || acc.status === "standby") {
                    const togglingStandby =
                      actionLoadingKey === `${acc.id}:standby` ||
                      actionLoadingKey === `${acc.id}:activate`;
                    lifecycleItems.push({
                      key: acc.status === "standby" ? "activate" : "standby",
                      label: acc.status === "standby" ? "激活回池" : "转为待命",
                      icon:
                        acc.status === "standby" ? (
                          <Play size={12} />
                        ) : (
                          <Clock size={12} />
                        ),
                      disabled: togglingStandby,
                      loading: togglingStandby,
                      onClick: () =>
                        onAction(
                          acc,
                          acc.status === "standby" ? "activate" : "standby"
                        ),
                    });
                  }

                  const menuSections: ActionMenuSection[] = [
                    { key: "inspect", items: inspectItems },
                    { key: "cred", items: credItems },
                    { key: "lifecycle", items: lifecycleItems },
                    {
                      key: "danger",
                      items: [
                        {
                          key: "delete",
                          label: "移除账号",
                          icon: <Trash2 size={12} />,
                          danger: true,
                          onClick: () => onRequestDelete(acc),
                        },
                      ],
                    },
                  ];

                  const isMenuBusy = menuSections.some((sec) =>
                    sec.items.some((it) => it.loading)
                  );

                  return (
                    <tr
                      key={acc.id}
                      onClick={() => onRowClick(acc)}
                      className={`z-row-hover group cursor-pointer transition-colors ${
                        selected ? "bg-indigo-500/8" : ""
                      } ${isBanned ? "opacity-60" : ""}`}
                    >
                      {/* Col 1: Checkbox */}
                      <td
                        className="py-2.5 px-3 text-center"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <input
                          type="checkbox"
                          aria-label={`选择 ${primaryIdentity}`}
                          checked={selected}
                          disabled={loggingInKami || updatingProxy}
                          onChange={() => onToggleSelect(acc.id)}
                        />
                      </td>

                      {/* Col 2: Identity + Inline Remark Edit */}
                      <td className="py-2.5 px-3 max-w-[300px]">
                        <div className="flex items-center gap-2.5">
                          <div
                            className="w-7 h-7 rounded-lg flex items-center justify-center font-mono-num font-semibold shrink-0 text-xs"
                            style={{
                              background: "var(--bg-muted)",
                              border: "1px solid var(--hairline)",
                            }}
                          >
                            {getAvatarInitial(acc)}
                          </div>
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-1.5">
                              <span
                                className="font-mono-num font-medium truncate max-w-[200px]"
                                title={primaryIdentity}
                              >
                                {primaryIdentity}
                              </span>
                              <span className="px-1.5 py-0.25 rounded border z-border z-muted font-mono-num uppercase text-[10px] shrink-0">
                                {acc.type}
                              </span>
                              <button
                                type="button"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  onCopyText(acc.id, primaryIdentity);
                                }}
                                className="p-0.5 rounded z-text-muted hover-reveal cursor-pointer shrink-0"
                                title="复制账号标识"
                              >
                                {copiedId === acc.id ? (
                                  <Check size={11} />
                                ) : (
                                  <Copy size={11} />
                                )}
                              </button>
                            </div>

                            {/* Inline Quick Remark */}
                            <div
                              className="mt-0.5"
                              onClick={(e) => e.stopPropagation()}
                            >
                              {editingRemarkId === acc.id ? (
                                <div className="space-y-1 max-w-[240px]">
                                  <div className="flex items-center gap-1">
                                    <input
                                      type="text"
                                      autoFocus
                                      maxLength={500}
                                      value={editingRemarkValue}
                                      onChange={(e) =>
                                        onChangeRemarkValue(e.target.value)
                                      }
                                      onKeyDown={(e) => {
                                        if (e.key === "Enter") {
                                          e.preventDefault();
                                          onSaveRemark(acc);
                                        } else if (e.key === "Escape") {
                                          e.preventDefault();
                                          onCancelEditRemark();
                                        }
                                      }}
                                      disabled={savingRemarkId === acc.id}
                                      placeholder="输入备注（Enter 保存）"
                                      className="w-full px-2 py-0.5 rounded-md p-input text-[11px] focus:outline-none"
                                    />
                                    <button
                                      type="button"
                                      disabled={savingRemarkId === acc.id}
                                      onClick={() => onSaveRemark(acc)}
                                      className="p-1 rounded-md z-primary-btn cursor-pointer disabled:opacity-50 shrink-0"
                                      title="保存 (Enter)"
                                    >
                                      {savingRemarkId === acc.id ? (
                                        <Loader2 size={10} className="animate-spin" />
                                      ) : (
                                        <Check size={10} />
                                      )}
                                    </button>
                                    <button
                                      type="button"
                                      disabled={savingRemarkId === acc.id}
                                      onClick={onCancelEditRemark}
                                      className="p-1 rounded-md border z-border z-ghost-btn cursor-pointer shrink-0"
                                      title="取消 (Esc)"
                                    >
                                      <X size={10} />
                                    </button>
                                  </div>
                                  {remarkError && (
                                    <div className="text-[10.5px] text-rose-500 truncate">
                                      {remarkError}
                                    </div>
                                  )}
                                </div>
                              ) : (
                                <div className="flex items-center gap-1.5 text-[11px] z-text-muted">
                                  <button
                                    type="button"
                                    onClick={() => onOpenEditRemark(acc)}
                                    className="inline-flex items-center gap-1 max-w-[175px] rounded px-1 py-0.25 -ml-1 hover:bg-zinc-500/10 transition-colors cursor-pointer"
                                    title={
                                      acc.remark
                                        ? `${acc.remark}（点击行内编辑）`
                                        : "点击添加备注"
                                    }
                                  >
                                    <span
                                      className={`truncate ${
                                        acc.remark
                                          ? "px-1.5 rounded z-muted z-text-sec"
                                          : "italic opacity-75"
                                      }`}
                                    >
                                      {acc.remark || "添加备注"}
                                    </span>
                                    <Pencil
                                      size={10}
                                      className="shrink-0 opacity-0 group-hover:opacity-75 transition-opacity"
                                    />
                                  </button>
                                  {acc.token_preview && (
                                    <span className="font-mono-num opacity-65 truncate max-w-[85px] hidden xl:inline">
                                      {acc.token_preview}
                                    </span>
                                  )}
                                </div>
                              )}
                            </div>
                          </div>
                        </div>
                      </td>

                      {/* Col 3: Status & Cooldowns */}
                      <td className="py-2.5 px-3">
                        <div className="flex items-center gap-2 flex-wrap">
                          <StatusBadge
                            status={acc.status}
                            imageLimited={acc.image_limited}
                            renewState={acc.renew_state}
                            activeAction={acc.active_action}
                            actionPhase={acc.action_phase}
                            actionPhaseLabel={acc.action_phase_label}
                            actionQueuePos={acc.action_queue_pos}
                            actionStartedAt={acc.action_started_at}
                            nowMs={nowMs}
                          />
                        {(fullCool || imgCool || renewCool) && (
                          <div className="font-mono-num text-[11px] z-text-muted mt-1">
                            {fullCool ? `全局 ${fullCool} ` : ""}
                            {imgCool ? `生图 ${imgCool} ` : ""}
                            {renewCool ? `退避 ${renewCool}` : ""}
                          </div>
                        )}
                        {activeProvider === "grok" && showGrokImageQuota && (() => {
                          const cooling = Date.parse(acc.image_quota_cooldown_until ?? "") > nowMs;
                          const status = acc.image_quota_probe_failed
                            ? "探测失败"
                            : cooling
                            ? "冷却中"
                            : acc.image_quota_available === undefined
                              ? acc.image_quota_checked_at ? "待复查" : "未探测"
                              : acc.image_quota_available ? "可用" : "无额度";
                          const tone = status === "可用" ? "success" : status === "无额度" ? "danger" : status === "冷却中" || status === "探测失败" ? "warn" : "muted";
                          const details = [
                            typeof acc.image_quota_remaining === "number" ? `剩余次数：${acc.image_quota_remaining}` : "剩余次数：未知",
                            acc.image_quota_reset_at ? `重置时间${acc.image_quota_reset_estimated ? "（估算）" : ""}：${new Date(acc.image_quota_reset_at).toLocaleString()}` : "重置时间：未知",
                            `原因：${acc.image_quota_reason || "无"}`,
                            acc.image_quota_checked_at ? `上次确认：${new Date(acc.image_quota_checked_at).toLocaleString()}` : "上次确认：无",
                            acc.image_quota_cooldown_until ? `冷却截止：${new Date(acc.image_quota_cooldown_until).toLocaleString()}` : "冷却截止：无",
                          ].join("\n");
                          return (
                            <div>
                              <span title={details} className="inline-flex items-center rounded-full border px-2 py-0.5 text-[10.5px] font-medium cursor-help" style={{
                                color: tone === "success" ? "var(--pill-success-text)" : tone === "danger" ? "var(--pill-danger-text)" : tone === "warn" ? "var(--pill-warn-text)" : "var(--text-muted)",
                                borderColor: tone === "success" ? "var(--pill-success-border, var(--border))" : tone === "danger" ? "var(--pill-danger-border, var(--border))" : tone === "warn" ? "var(--pill-warn-border, var(--border))" : "var(--border)",
                                background: tone === "success" ? "var(--pill-success-bg, transparent)" : tone === "danger" ? "var(--pill-danger-bg, transparent)" : tone === "warn" ? "var(--pill-warn-bg, transparent)" : "transparent",
                              }}>
                                生图 {status}{!acc.image_quota_probe_failed && typeof acc.image_quota_remaining === "number" ? ` · ${acc.image_quota_remaining}` : ""}
                              </span>
                            </div>
                          );
                        })()}
                        </div>
                        {lastSummary && (
                          <div
                            className="mt-0.5 text-[11px] max-w-[210px] truncate"
                            style={{
                              color: isBanned
                                ? "var(--text-muted)"
                                : acc.last_action_ok
                                  ? "var(--pill-success-text)"
                                  : "var(--pill-danger-text)",
                            }}
                            title={lastSummary}
                          >
                            {lastSummary}
                          </div>
                        )}
                        {showErrTip && errTip && (
                          <div
                            className="mt-0.5 text-[11px] max-w-[210px] truncate"
                            style={{
                              color: isBanned
                                ? "var(--text-muted)"
                                : "var(--pill-danger-text)",
                            }}
                            title={errTip}
                          >
                            {errTip}
                          </div>
                        )}
                      </td>

                      {/* Col 4: Channel-Specific Key Metrics */}
                      <td className="py-2.5 px-3">
                        {renderChannelMetricCell(acc, isBanned)}
                      </td>

                      {/* Col 5: Call Stats */}
                      <td className="py-2.5 px-3 font-mono-num whitespace-nowrap z-text-sec">
                        <span>{acc.total_calls ?? 0}</span>
                        <span className="z-text-muted"> / </span>
                        <span
                          style={
                            (acc.failed_calls ?? 0) > 0
                              ? { color: "var(--pill-danger-text)" }
                              : undefined
                          }
                        >
                          {acc.failed_calls ?? 0} 败
                        </span>
                      </td>

                      {/* Col 6: 1 Primary Action + Overflow Menu */}
                      <td
                        className="py-2.5 px-4 text-right whitespace-nowrap"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <div
                          className={`inline-flex items-center justify-end gap-1.5 ${
                            isRowBusy || openMenuAccountId === acc.id
                              ? ""
                              : ""
                          }`}
                        >
                          {primaryButton}
                          <ActionMenu
                            sections={menuSections}
                            triggerLabel=""
                            busy={isMenuBusy}
                            ariaLabel={`更多操作 (${primaryIdentity})`}
                            onOpenChange={(isOpen) =>
                              onMenuOpenChange(acc.id, isOpen)
                            }
                          />
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>
      </div>

      {/* Floating Bulk Action Bar (visible when >= 1 row selected) */}
      {selectedCount > 0 && (() => {
        const bulkBusy = Boolean(bulkOperatingAction) || updatingProxy || loggingInKami;
        const dockSecondaryBtnClass =
          "inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-white/10 text-zinc-100 border border-white/15 hover:bg-white/20 font-medium transition-colors cursor-pointer disabled:opacity-50";
        const bulkMoreSections: ActionMenuSection[] = [
          {
            key: "lifecycle",
            items: [
              {
                key: "enable",
                label: bulkOperatingAction === "enable" ? "启用中..." : "启用所选",
                icon: <Play size={12} />,
                disabled: bulkBusy,
                loading: bulkOperatingAction === "enable",
                onClick: () => onBulkAction("enable"),
              },
              {
                key: "disable",
                label: bulkOperatingAction === "disable" ? "停用中..." : "停用所选",
                icon: <Pause size={12} />,
                disabled: bulkBusy,
                loading: bulkOperatingAction === "disable",
                onClick: () => onBulkAction("disable"),
              },
            ],
          },
          {
            key: "danger",
            items: [
              {
                key: "delete",
                label: `删除所选 (${selectedCount})`,
                icon: <Trash2 size={12} />,
                danger: true,
                disabled: bulkBusy,
                onClick: onOpenBulkDelete,
              },
            ],
          },
        ];

        return (
          <div
            role="region"
            aria-label="批量操作栏"
            className="sticky bottom-3 z-30 -mt-16 flex justify-center pointer-events-none"
          >
            <div className="pool-bulk-dock-enter pointer-events-auto flex flex-wrap items-center gap-1.5 px-3 py-1.5 rounded-2xl bg-zinc-900/95 dark:bg-zinc-800/95 text-zinc-100 backdrop-blur-md border border-white/15 dark:border-white/20 shadow-2xl shadow-black/30 dark:shadow-black/50 text-xs">
              <span className="inline-flex items-center gap-1.5 pl-0.5 pr-2.5 border-r border-white/15 font-medium text-zinc-200 whitespace-nowrap">
                <span>已选</span>
                <span className="inline-flex items-center justify-center min-w-[1.5rem] bg-emerald-500 text-emerald-950 font-mono-num font-bold rounded-full px-2 py-0.5 leading-tight ring-2 ring-emerald-500/25">
                  {selectedCount}
                </span>
                <span className="text-zinc-300">个</span>
              </span>

              <button
                type="button"
                onClick={() => onBulkAction("probe")}
                disabled={bulkBusy}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-white text-zinc-950 hover:bg-zinc-200 font-semibold border border-white transition-colors cursor-pointer disabled:opacity-50"
              >
                <Activity
                  size={12}
                  className={bulkOperatingAction === "probe" ? "animate-spin" : ""}
                />
                <span>{bulkOperatingAction === "probe" ? "测活中..." : "测活"}</span>
              </button>

              {selectedHasKami && (
                <button
                  type="button"
                  onClick={onLoginSelectedKami}
                  disabled={bulkBusy || proxyUnavailable}
                  className={dockSecondaryBtnClass}
                >
                  <LogIn size={12} />
                  <span>
                    {loggingInKami
                      ? "提交中..."
                      : loginTaskActive
                        ? "追加重登"
                        : "重登"}
                  </span>
                </button>
              )}

              {selectedQueuedCount > 0 && (
                <button
                  type="button"
                  onClick={onCancelSelectedQueued}
                  disabled={cancellingSelected || loggingInKami || Boolean(bulkOperatingAction)}
                  className={dockSecondaryBtnClass}
                >
                  <span>
                    {cancellingSelected
                      ? "取消中..."
                      : `取消排队 (${selectedQueuedCount})`}
                  </span>
                </button>
              )}

              {channelCfg.supportsProxyBinding && (
                <button
                  type="button"
                  onClick={onOpenBulkProxy}
                  disabled={bulkBusy}
                  className={dockSecondaryBtnClass}
                >
                  <Globe size={12} />
                  <span>改代理</span>
                </button>
              )}

              <ActionMenu
                sections={bulkMoreSections}
                triggerLabel="更多"
                triggerIcon={null}
                showChevron
                preferredPlacement="top"
                menuTone="dark"
                ariaLabel="更多批量操作"
                busy={
                  bulkOperatingAction === "enable" ||
                  bulkOperatingAction === "disable"
                }
                disabled={bulkBusy}
                triggerClassName="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-white/10 text-zinc-100 border border-white/15 hover:bg-white/20 font-medium transition-colors cursor-pointer"
                triggerOpenClassName="bg-white/20 border-white/25 text-white"
              />

              <span
                aria-hidden="true"
                className="h-4 w-px mx-0.5 bg-white/15"
              />

              <button
                type="button"
                onClick={onClearSelection}
                disabled={bulkBusy}
                aria-label="取消选择"
                title="取消选择 (Esc)"
                className="inline-flex items-center gap-1.5 px-1.5 py-1 rounded-lg text-zinc-300 hover:text-white hover:bg-white/10 transition-colors cursor-pointer disabled:opacity-50"
              >
                <X size={13} />
                <kbd className="bg-white/10 text-zinc-300 border border-white/15 font-mono-num text-[10px] leading-none px-1 py-0.5 rounded">
                  Esc
                </kbd>
              </button>
            </div>
          </div>
        );
      })()}
    </div>
  );
};
