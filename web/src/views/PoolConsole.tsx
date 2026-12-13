import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Activity,
  AlertTriangle,
  Dices,
  Download,
  KeyRound,
  Loader2,
  LogIn,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
  UserPlus,
} from "lucide-react";
import {
  bulkAccountAction,
  bulkUpdateAccountProxy,
  cancelBulkActionTask,
  cancelKamiLogin,
  cleanBannedAccounts,
  dismissAdminTask,
  executeAccountAction,
  fetchAccountLoginHelper,
  fetchAccounts,
  fetchOverview,
  fetchProxies,
  loginKamiAccounts,
  probeAllAccounts,
  subscribeGrokImageQuota,
  toggleMultiportProxies,
  updateAccountRemark,
  type AccountActionType,
  type AccountLoginHelperResponse,
  type AccountView,
  type BulkActionTask,
  type GrokImageQuota,
  type GuidedSignupTask,
  type KamiLoginTask,
  type KamiWorkerStats,
  type PoolStats,
  type ProbeTask,
  type ProviderSummary,
  type ProxyNodeStatus,
} from "../api/client";
import { NoticeBanner, TotpRingModal } from "../components/ui";
import { MuseChatModal } from "../components/MuseChatModal";
import { seedModelsCatalogFromSlugs } from "../lib/models";
import {
  dispatchProxyUpdated,
  formatAccountProxyDisplay,
  hasAccountProxyIssue,
} from "../lib/proxyDisplay";
import {
  buildPoolsHash,
  CAPABILITY_META,
  getChannelConfig,
  getChannelDisplayName,
  normalizeProviderCapabilities,
  parsePoolsHashProvider,
} from "../components/pool/poolChannelConfig";
import { ChannelMark } from "../components/branding/ChannelMark";
import { PoolChannelNav } from "../components/pool/PoolChannelNav";
import { PoolAllSummaryView } from "../components/pool/PoolAllSummaryView";
import { PoolTaskBanner } from "../components/pool/PoolTaskBanner";
import { PoolAccountTable } from "../components/pool/PoolAccountTable";
import { PoolAccountDrawer } from "../components/pool/PoolAccountDrawer";
import { PoolImportModal } from "../components/pool/PoolImportModal";
import { PoolSignupModal } from "../components/pool/PoolSignupModal";
import {
  BulkDeleteConfirmModal,
  BulkEditModal,
  CleanBannedModal,
  DeleteAccountModal,
  EditCookieModal,
  type BulkProxyAssignMode,
} from "../components/pool/PoolModals";

function resolveInitialProvider(): string {
  const fromHash = parsePoolsHashProvider();
  return fromHash || "chatgpt";
}

export const PoolConsole: React.FC<{
  onOpenExport: (provider: string) => void;
}> = ({ onOpenExport }) => {
  const [providers, setProviders] = useState<ProviderSummary[]>([]);
  const [activeProvider, setActiveProvider] = useState<string>(resolveInitialProvider);
  const [stats, setStats] = useState<PoolStats | null>(null);
  const [listedAccounts, setAccounts] = useState<AccountView[]>([]);
  const [grokQuotas, setGrokQuotas] = useState<Map<string, GrokImageQuota> | null>(null);
  const accounts = useMemo(() => {
    if (activeProvider !== "grok" || !grokQuotas) return listedAccounts;
    return listedAccounts.map((account) => {
      const quota = grokQuotas.get(account.id);
      if (!quota) return account;
      return {
        ...account,
        image_quota_available: quota.image_quota_available,
        image_quota_remaining: quota.image_quota_remaining,
        image_quota_reset_at: quota.image_quota_reset_at,
        image_quota_reset_estimated: quota.image_quota_reset_estimated,
        image_quota_checked_at: quota.image_quota_checked_at,
        image_quota_reason: quota.image_quota_reason,
        image_quota_probe_failed: quota.image_quota_probe_failed,
        image_quota_cooldown_until: quota.image_quota_cooldown_until,
      };
    });
  }, [activeProvider, grokQuotas, listedAccounts]);
  const [workerStats, setWorkerStats] = useState<KamiWorkerStats | null>(null);

  const [statusFilter, setStatusFilter] = useState("");
  const [typeFilter, setTypeFilter] = useState("");
  const [search, setSearch] = useState("");
  const [loading, setLoading] = useState(false);

  const [probingAll, setProbingAll] = useState(false);
  const [loggingInKami, setLoggingInKami] = useState(false);
  const [cancellingQueue, setCancellingQueue] = useState(false);
  const [cancellingRenewQueue, setCancellingRenewQueue] = useState(false);
  const [cancellingSelected, setCancellingSelected] = useState(false);
  const [cancellingBulkQueue, setCancellingBulkQueue] = useState(false);

  const [loginTask, setLoginTask] = useState<KamiLoginTask | null>(null);
  const [probeTask, setProbeTask] = useState<ProbeTask | null>(null);
  const [bulkTask, setBulkTask] = useState<BulkActionTask | null>(null);
  const trackedLoginIdRef = useRef<string | null>(null);
  const trackedProbeIdRef = useRef<string | null>(null);
  const trackedBulkIdRef = useRef<string | null>(null);

  const [headlessLogin, setHeadlessLogin] = useState(false);
  const [grokUseProxy, setGrokUseProxy] = useState(false);
  const [grokLoginHelper, setGrokLoginHelper] = useState<
    (AccountLoginHelperResponse & { fetchedAtMs: number }) | null
  >(null);
  const [loadingGrokLoginHelper, setLoadingGrokLoginHelper] = useState(false);
  const [grokLoginHelperError, setGrokLoginHelperError] = useState<string | null>(
    null
  );
  const [allProxyNodes, setAllProxyNodes] = useState<ProxyNodeStatus[]>([]);
  const [activeProxyProfile, setActiveProxyProfile] = useState<string>("home");
  const [multiportEnabled, setMultiportEnabled] = useState<boolean>(false);
  const [multiportNodeCount, setMultiportNodeCount] = useState<number>(0);
  const [multiportSourceProfile, setMultiportSourceProfile] = useState<string>("");
  const [otherProfileMultiportCount, setOtherProfileMultiportCount] = useState<number>(0);
  const [enablingMultiport, setEnablingMultiport] = useState<boolean>(false);
  const [singleNodeProtected, setSingleNodeProtected] = useState<boolean>(false);
  const [bulkProxyUrl, setBulkProxyUrl] = useState("");
  const [bulkInitialProxyMode, setBulkInitialProxyMode] =
    useState<BulkProxyAssignMode>("fixed");
  const [updatingProxy, setUpdatingProxy] = useState(false);

  const [selectedAccountIds, setSelectedAccountIds] = useState<Set<string>>(
    () => new Set()
  );
  const [actionLoadingKey, setActionLoadingKey] = useState<string | null>(null);
  const [refreshingAllGrokQuotas, setRefreshingAllGrokQuotas] = useState(false);
  const [openMenuAccountId, setOpenMenuAccountId] = useState<string | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [notice, setNotice] = useState<{
    type: "info" | "success" | "error";
    text: string;
  } | null>(null);

  // Drawer & Modals state
  const [drawerAccountId, setDrawerAccountId] = useState<string | null>(null);
  const [showImport, setShowImport] = useState(false);
  const [importInitialMode, setImportInitialMode] = useState<
    "batch" | "wizard" | "chrome"
  >("batch");
  const [importTargetAccount, setImportTargetAccount] =
    useState<AccountView | null>(null);

  // 引导式注册：控制台持有最近一次任务，弹窗关闭后仍可持续轮询并在收尾时刷新号池
  const [showSignup, setShowSignup] = useState(false);
  const [signupTask, setSignupTask] = useState<GuidedSignupTask | null>(null);

  const [showBulkEdit, setShowBulkEdit] = useState(false);
  const [bulkEditTab, setBulkEditTab] = useState<"state" | "proxy" | "danger">(
    "state"
  );
  const [bulkOperatingAction, setBulkOperatingAction] = useState<string | null>(
    null
  );
  const [showBulkDeleteConfirm, setShowBulkDeleteConfirm] = useState(false);

  const [showCleanBannedConfirm, setShowCleanBannedConfirm] = useState(false);
  const [cleaningBanned, setCleaningBanned] = useState(false);
  const [clearBannedRestrictions, setClearBannedRestrictions] = useState(true);
  const [bannedPreviewAccounts, setBannedPreviewAccounts] = useState<
    AccountView[]
  >([]);
  const [loadingBannedPreview, setLoadingBannedPreview] = useState(false);

  const [editingCookieAccount, setEditingCookieAccount] =
    useState<AccountView | null>(null);
  const [editCookieValue, setEditCookieValue] = useState("");
  const [loadingEditCookie, setLoadingEditCookie] = useState(false);
  const [savingEditCookie, setSavingEditCookie] = useState(false);

  const [editingRemarkId, setEditingRemarkId] = useState<string | null>(null);
  const [editingRemarkValue, setEditingRemarkValue] = useState("");
  const [savingRemarkId, setSavingRemarkId] = useState<string | null>(null);
  const [remarkError, setRemarkError] = useState<string | null>(null);

  const [totpInfo, setTotpInfo] = useState<{
    accountId: string;
    email: string;
    code: string;
    remainingSeconds: number;
  } | null>(null);
  const [copiedTotp, setCopiedTotp] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<AccountView | null>(null);
  const [museChatAccount, setMuseChatAccount] = useState<AccountView | null>(
    null
  );

  // Sync URL hash -> activeProvider on external navigation / hashchange
  useEffect(() => {
    const syncFromHash = () => {
      const target = parsePoolsHashProvider();
      if (target) {
        setActiveProvider((prev) => (prev === target ? prev : target));
      }
    };
    window.addEventListener("hashchange", syncFromHash);
    return () => window.removeEventListener("hashchange", syncFromHash);
  }, []);

  const handleSelectProvider = useCallback((nextId: string) => {
    setActiveProvider(nextId);
    setStatusFilter("");
    setTypeFilter("");
    setSearch("");
    setSelectedAccountIds(new Set());
    setDrawerAccountId(null);
    setEditingRemarkId(null);
    const targetHash = buildPoolsHash(nextId);
    if (window.location.hash !== targetHash) {
      window.history.replaceState(null, "", targetHash);
    }
  }, []);

  const activeProviderSummary = useMemo(
    () => providers.find((p) => p.descriptor.id === activeProvider) || null,
    [providers, activeProvider]
  );

  const activeChannelCfg = useMemo(
    () =>
      activeProviderSummary
        ? getChannelConfig(activeProviderSummary)
        : getChannelConfig(activeProvider),
    [activeProviderSummary, activeProvider]
  );

  const activeProviderDisplayName = activeProviderSummary
    ? getChannelDisplayName(activeProviderSummary)
    : activeChannelCfg.displayName || activeProvider;

  const activeProviderCaps = useMemo(
    () =>
      activeProviderSummary
        ? normalizeProviderCapabilities(activeProviderSummary)
        : [],
    [activeProviderSummary]
  );

  const drawerAccount = useMemo(
    () =>
      drawerAccountId
        ? accounts.find((a) => a.id === drawerAccountId) || null
        : null,
    [accounts, drawerAccountId]
  );

  // Task sync & completion toast handler (preserves PR #41 semantics)
  const applySyncedTasks = useCallback(
    (
      nextLoginTask?: KamiLoginTask | null,
      nextProbeTask?: ProbeTask | null,
      nextWorker?: KamiWorkerStats | null,
      nextBulkTask?: BulkActionTask | null
    ) => {
      if (nextWorker !== undefined) {
        setWorkerStats(nextWorker || null);
      }
      if (nextLoginTask !== undefined) {
        setLoginTask(nextLoginTask || null);
        if (nextLoginTask) {
          if (
            nextLoginTask.status === "queued" ||
            nextLoginTask.status === "running"
          ) {
            trackedLoginIdRef.current = nextLoginTask.id;
          } else if (
            nextLoginTask.status === "completed" &&
            trackedLoginIdRef.current === nextLoginTask.id
          ) {
            trackedLoginIdRef.current = null;
            const failures = (nextLoginTask.results || []).filter(
              (item) => !item.ok && !item.cancelled
            );
            const examples = failures
              .slice(0, 3)
              .map(
                (item) =>
                  `${item.email || item.account_id}: ${item.error || "登录失败"}`
              );
            const cancelPart = nextLoginTask.cancelled
              ? `，${nextLoginTask.cancelled} 已取消`
              : "";
            setNotice({
              type: nextLoginTask.failed > 0 ? "info" : "success",
              text: `后台登录任务完成：${nextLoginTask.success} 成功，${nextLoginTask.failed} 失败${cancelPart}${
                examples.length
                  ? `；${examples.join("；")}${
                      failures.length > examples.length
                        ? `；另有 ${failures.length - examples.length} 项失败`
                        : ""
                    }`
                  : ""
              }`,
            });
            setSelectedAccountIds(new Set());
          }
        }
      }
      if (nextProbeTask !== undefined) {
        setProbeTask(nextProbeTask || null);
        if (nextProbeTask) {
          if (nextProbeTask.status === "running") {
            trackedProbeIdRef.current = nextProbeTask.id;
          } else if (
            nextProbeTask.status === "completed" &&
            trackedProbeIdRef.current === nextProbeTask.id
          ) {
            trackedProbeIdRef.current = null;
            setNotice({
              type: nextProbeTask.failed > 0 ? "info" : "success",
              text: `全池测活完成：共探测 ${nextProbeTask.probed} 个账号，正常 ${nextProbeTask.passed} 个，异常 ${nextProbeTask.failed} 个`,
            });
          }
        }
      }
      if (nextBulkTask !== undefined) {
        setBulkTask(nextBulkTask || null);
        if (nextBulkTask) {
          if (nextBulkTask.status === "running") {
            trackedBulkIdRef.current = nextBulkTask.id;
          } else if (
            (nextBulkTask.status === "completed" ||
              nextBulkTask.status === "cancelled") &&
            trackedBulkIdRef.current === nextBulkTask.id
          ) {
            trackedBulkIdRef.current = null;
            const actionName =
              nextBulkTask.action_label || nextBulkTask.action || "批量操作";
            const cancelPart = nextBulkTask.cancelled
              ? `，${nextBulkTask.cancelled} 已取消`
              : "";
            setNotice({
              type: nextBulkTask.failed > 0 ? "info" : "success",
              text: `${actionName}完成：${nextBulkTask.success} 成功，${nextBulkTask.failed} 失败${cancelPart}（共 ${nextBulkTask.total} 个账号）`,
            });
            setSelectedAccountIds(new Set());
          }
        }
      }
    },
    []
  );

  // Main data loader (strictly provider-scoped per PR #41)
  const loadData = useCallback(
    async (silent = false) => {
      if (!silent) setLoading(true);
      try {
        const ov = await fetchOverview();
        setProviders(ov.providers || []);

        if (activeProvider === "all") {
          setStats(null);
          setAccounts([]);
          applySyncedTasks(null, null, null, null);
          window.dispatchEvent(new Event("pool-updated"));
          return;
        }

        const targetSummary = (ov.providers || []).find(
          (p) => p.descriptor.id === activeProvider
        );
        const isChatGPT = activeProvider === "chatgpt";
        const scopedBulkTask = (
          nextTask?: BulkActionTask | null
        ): BulkActionTask | null => {
          if (!nextTask) return null;
          if (nextTask.provider && nextTask.provider !== activeProvider) {
            return null;
          }
          return nextTask;
        };

        if (targetSummary?.descriptor.status === "enabled") {
          const backendStatus =
            statusFilter === "image_limited" ||
            statusFilter === "renewing" ||
            statusFilter === "proxy_issue"
              ? ""
              : statusFilter;
          const accRes = await fetchAccounts(
            activeProvider,
            backendStatus,
            typeFilter,
            ""
          );
          setStats(accRes.stats);
          setAccounts(accRes.accounts || []);
          applySyncedTasks(
            isChatGPT
              ? accRes.login_task === undefined
                ? ov.login_task
                : accRes.login_task
              : accRes.login_task ?? null,
            isChatGPT
              ? accRes.probe_task === undefined
                ? ov.probe_task
                : accRes.probe_task
              : accRes.probe_task ?? null,
            isChatGPT ? accRes.kami_worker ?? ov.kami_worker ?? null : null,
            scopedBulkTask(
              accRes.bulk_task === undefined ? ov.bulk_task : accRes.bulk_task
            )
          );
        } else {
          setStats(targetSummary?.stats || null);
          setAccounts([]);
          applySyncedTasks(null, null, null, null);
        }
        window.dispatchEvent(new Event("pool-updated"));
      } catch (e: any) {
        if (!silent) {
          setNotice({
            type: "error",
            text: `加载数据失败: ${e?.message || "未知错误"}`,
          });
        }
      } finally {
        if (!silent) setLoading(false);
      }
    },
    [activeProvider, statusFilter, typeFilter, applySyncedTasks]
  );

  useEffect(() => {
    void loadData(false);
  }, [loadData]);

  useEffect(() => {
    setSelectedAccountIds(new Set());
  }, [activeProvider, statusFilter, typeFilter]);

  // Reset provider-scoped tasks whenever switching channel (PR #41)
  useEffect(() => {
    trackedLoginIdRef.current = null;
    trackedProbeIdRef.current = null;
    trackedBulkIdRef.current = null;
    setLoginTask(null);
    setProbeTask(null);
    setWorkerStats(null);
    setBulkTask(null);
    setTypeFilter("");
  }, [activeProvider]);

  const refreshProxies = useCallback(async () => {
    try {
      const res = await fetchProxies(undefined, { includeAll: true });
      const mpOn = Boolean(res.multiport_enabled);
      const list = res.nodes || [];
      setAllProxyNodes(list);
      setActiveProxyProfile(res.active_profile || "home");
      setMultiportEnabled(mpOn);
      setMultiportNodeCount(res.multiport_node_count ?? 0);
      setMultiportSourceProfile(res.multiport_source_profile || "");
      setOtherProfileMultiportCount(res.other_profile_multiport_count ?? 0);
      setSingleNodeProtected(Boolean(res.single_node_protected));
      const eligible = list.filter(
        (n) =>
          n.enabled !== false &&
          n.status !== "disabled" &&
          (n.source !== "clash_sub" || mpOn)
      );
      setBulkProxyUrl((current) => {
        if (current && eligible.some((n) => n.url === current)) {
          return current;
        }
        return eligible.find((node) => node.status === "active")?.url || eligible[0]?.url || "";
      });
    } catch {
      // ignore
    }
  }, []);

  const handleEnableMultiportInActiveProfile = useCallback(async () => {
    setEnablingMultiport(true);
    try {
      const res = await toggleMultiportProxies({
        profile: activeProxyProfile || "home",
        enabled: true,
        migrate_strategy: "fallback_manual",
      });
      await refreshProxies();
      dispatchProxyUpdated();
      const mihomoWarn =
        res.mihomo_status && !res.mihomo_status.reachable
          ? "（提示：本机 Mihomo Controller 暂不可达，请确认 Mihomo 已启动）"
          : "";
      setNotice({
        type: mihomoWarn ? "info" : "success",
        text: `已将 Mihomo 多端代理纳入当前运行环境 [${res.profile}]${mihomoWarn}`,
      });
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `纳入 Mihomo 多端节点失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setEnablingMultiport(false);
    }
  }, [activeProxyProfile, refreshProxies]);

  useEffect(() => {
    void refreshProxies();
    const onProxyUpdated = () => {
      void refreshProxies();
      void loadData(true);
    };
    window.addEventListener("proxy-updated", onProxyUpdated);
    return () => {
      window.removeEventListener("proxy-updated", onProxyUpdated);
    };
  }, [refreshProxies, loadData]);

  const proxyNodes = useMemo(
    () =>
      allProxyNodes.filter(
        (n) =>
          n.enabled !== false &&
          n.status !== "disabled" &&
          (n.source !== "clash_sub" || multiportEnabled)
      ),
    [allProxyNodes, multiportEnabled]
  );

  const activeProxyMap = useMemo(() => {
    const m = new Map<string, ProxyNodeStatus>();
    for (const n of proxyNodes) m.set(n.url, n);
    return m;
  }, [proxyNodes]);

  const allProxyMap = useMemo(() => {
    const m = new Map<string, ProxyNodeStatus>();
    for (const n of allProxyNodes) m.set(n.url, n);
    return m;
  }, [allProxyNodes]);

  const hasActiveOperations = useMemo(() => {
    const loginBusy = Boolean(
      loginTask &&
        (loginTask.status === "queued" || loginTask.status === "running")
    );
    const probeBusy = Boolean(probeTask && probeTask.status === "running");
    const workerBusy = Boolean(
      workerStats && (workerStats.running || workerStats.queue_length > 0)
    );
    const rowBusy = accounts.some(
      (acc) =>
        Boolean(acc.active_action) ||
        acc.renew_state === "running" ||
        acc.renew_state === "queued"
    );
    const bulkBusy = Boolean(bulkTask && bulkTask.status === "running");
    return loginBusy || probeBusy || workerBusy || rowBusy || bulkBusy;
  }, [loginTask, probeTask, bulkTask, workerStats, accounts]);

  useEffect(() => {
    if (!hasActiveOperations) return;
    let cancelled = false;
    let timer = 0;
    const tick = async () => {
      await loadData(true);
      if (!cancelled) {
        timer = window.setTimeout(tick, 1200);
      }
    };
    timer = window.setTimeout(tick, 1200);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [hasActiveOperations, loadData]);

  useEffect(() => {
    const timer = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  useEffect(() => {
    setGrokQuotas(null);
    if (activeProvider !== "grok") return;
    return subscribeGrokImageQuota((snapshot) => {
      setGrokQuotas(new Map(snapshot.map((quota) => [quota.id, quota])));
    });
  }, [activeProvider]);

  // TOTP auto-refresh countdown
  useEffect(() => {
    if (!totpInfo) return;
    const timer = window.setInterval(() => {
      setTotpInfo((prev) => {
        if (!prev) return null;
        if (prev.remainingSeconds <= 1) {
          executeAccountAction(activeProvider, prev.accountId, "totp")
            .then((res) => {
              if (res.result?.totp_code) {
                setTotpInfo({
                  accountId: prev.accountId,
                  email: res.result.email || prev.email,
                  code: res.result.totp_code,
                  remainingSeconds: res.result.remaining_seconds ?? 30,
                });
              }
            })
            .catch(() => {});
          return { ...prev, remainingSeconds: 0 };
        }
        return { ...prev, remainingSeconds: prev.remainingSeconds - 1 };
      });
    }, 1000);
    return () => window.clearInterval(timer);
  }, [totpInfo !== null, activeProvider]);

  const proxyIssueAccounts = useMemo(() => {
    if (!activeChannelCfg.supportsProxyBinding) return [];
    return accounts.filter((a) =>
      hasAccountProxyIssue(a.proxy, activeProxyMap, allProxyMap, multiportEnabled).hasIssue
    );
  }, [
    accounts,
    activeChannelCfg.supportsProxyBinding,
    activeProxyMap,
    allProxyMap,
    multiportEnabled,
  ]);

  const usableMultiportCount = useMemo(
    () =>
      proxyNodes.filter(
        (n) =>
          n.source === "clash_sub" &&
          n.enabled !== false &&
          n.status !== "disabled" &&
          (n.status === "active" || singleNodeProtected)
      ).length,
    [proxyNodes, singleNodeProtected]
  );

  const filteredAccounts = useMemo(() => {
    const q = search.trim().toLowerCase();
    return accounts.filter((a) => {
      if (statusFilter === "image_limited" && !a.image_limited) return false;
      if (
        statusFilter === "renewing" &&
        !a.active_action &&
        a.renew_state !== "queued" &&
        a.renew_state !== "running"
      ) {
        return false;
      }
      if (
        statusFilter === "proxy_issue" &&
        !hasAccountProxyIssue(a.proxy, activeProxyMap, allProxyMap, multiportEnabled).hasIssue
      ) {
        return false;
      }
      if (!q) return true;
      const proxyHay = formatAccountProxyDisplay(
        a.proxy,
        activeProxyMap,
        allProxyMap,
        multiportEnabled
      ).searchHaystack;
      return (
        a.id.toLowerCase().includes(q) ||
        (a.email || "").toLowerCase().includes(q) ||
        (a.account_name || "").toLowerCase().includes(q) ||
        (a.external_user_id || "").toLowerCase().includes(q) ||
        (a.remark || "").toLowerCase().includes(q) ||
        (a.chatgpt_account_id || "").toLowerCase().includes(q) ||
        (a.proxy || "").toLowerCase().includes(q) ||
        proxyHay.includes(q)
      );
    });
  }, [accounts, search, statusFilter, activeProxyMap, allProxyMap, multiportEnabled]);

  const selectedAccountsList = useMemo(
    () => accounts.filter((acc) => selectedAccountIds.has(acc.id)),
    [accounts, selectedAccountIds]
  );

  const selectedQueuedAccounts = useMemo(
    () =>
      selectedAccountsList.filter((acc) => {
        const isQueued =
          acc.action_phase === "queued" ||
          (!acc.active_action && acc.renew_state === "queued");
        return (
          isQueued &&
          (acc.active_action === "login" ||
            acc.active_action === "renew" ||
            acc.renew_state === "queued")
        );
      }),
    [selectedAccountsList]
  );

  const selectedHasKami = useMemo(
    () => selectedAccountsList.some((acc) => acc.has_kami_credentials),
    [selectedAccountsList]
  );

  const loginTaskActive = Boolean(
    loginTask && (loginTask.status === "queued" || loginTask.status === "running")
  );
  const currentGrokLoginAccountId =
    activeProvider === "grok" && loginTaskActive
      ? (loginTask?.current_account_id || "").trim()
      : "";

  const loadGrokLoginHelper = useCallback(async (accountId: string) => {
    const trimmed = accountId.trim();
    if (!trimmed) {
      setGrokLoginHelper(null);
      setGrokLoginHelperError(null);
      return;
    }
    setLoadingGrokLoginHelper(true);
    setGrokLoginHelperError(null);
    try {
      const res = await fetchAccountLoginHelper("grok", trimmed);
      setGrokLoginHelper({ ...res, fetchedAtMs: Date.now() });
    } catch (e: any) {
      setGrokLoginHelper(null);
      setGrokLoginHelperError(e?.message || "读取登录辅助凭据失败");
    } finally {
      setLoadingGrokLoginHelper(false);
    }
  }, []);

  useEffect(() => {
    if (!currentGrokLoginAccountId) {
      setGrokLoginHelper(null);
      setGrokLoginHelperError(null);
      return;
    }
    void loadGrokLoginHelper(currentGrokLoginAccountId);
  }, [currentGrokLoginAccountId, loadGrokLoginHelper]);

  const grokHelperRemainingSeconds = useMemo(() => {
    if (
      !grokLoginHelper ||
      typeof grokLoginHelper.totp_remaining_seconds !== "number"
    ) {
      return 0;
    }
    const elapsed = Math.floor((nowMs - grokLoginHelper.fetchedAtMs) / 1000);
    return Math.max(0, grokLoginHelper.totp_remaining_seconds - elapsed);
  }, [grokLoginHelper, nowMs]);

  useEffect(() => {
    if (
      currentGrokLoginAccountId &&
      grokLoginHelper &&
      grokLoginHelper.id === currentGrokLoginAccountId &&
      grokLoginHelper.has_totp &&
      grokHelperRemainingSeconds <= 0 &&
      !loadingGrokLoginHelper
    ) {
      void loadGrokLoginHelper(currentGrokLoginAccountId);
    }
  }, [
    currentGrokLoginAccountId,
    grokLoginHelper,
    grokHelperRemainingSeconds,
    loadingGrokLoginHelper,
    loadGrokLoginHelper,
  ]);

  const probeTaskActive = Boolean(probeTask && probeTask.status === "running");
  const proxyUnavailable =
    proxyNodes.length > 0 &&
    !singleNodeProtected &&
    !proxyNodes.some((node) => node.status === "active");
  const effectiveProxyBlocked =
    proxyUnavailable && !(activeProvider === "grok" && !grokUseProxy);
  const allVisibleSelected =
    filteredAccounts.length > 0 &&
    filteredAccounts.every((acc) => selectedAccountIds.has(acc.id));

  const grokQuotaSummary = useMemo(() => {
    if (activeProvider !== "grok") return null;
    const cooling = (account: AccountView) =>
      Date.parse(account.image_quota_cooldown_until ?? "") > nowMs;
    const usable = accounts.filter(
      (account) => account.image_quota_available === true && !cooling(account)
    ).length;
    const noQuota = accounts.filter(
      (account) => account.image_quota_available === false && !cooling(account)
    ).length;
    const coolingCount = accounts.filter(cooling).length;
    const unprobed = accounts.filter(
      (account) => account.image_quota_available === undefined && !account.image_quota_checked_at && !cooling(account)
    ).length;
    return { usable, total: accounts.length, noQuota, cooling: coolingCount, unprobed };
  }, [activeProvider, accounts, nowMs]);

  const isPlannedProvider =
    Boolean(activeProviderSummary) &&
    activeProviderSummary?.descriptor.status !== "enabled";

  // Handlers
  const handleCopyText = async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedId(key);
      window.setTimeout(() => setCopiedId(null), 1500);
    } catch {
      // ignore
    }
  };

  const handleAction = async (acc: AccountView, action: AccountActionType) => {
    setActionLoadingKey(`${acc.id}:${action}`);
    try {
      const res = await executeAccountAction(
        activeProvider,
        acc.id,
        action,
        action === "login"
          ? activeProvider === "grok"
            ? { headless: false, useProxy: grokUseProxy }
            : { headless: headlessLogin }
          : undefined
      );
      if (action === "totp" && res.result?.totp_code) {
        setTotpInfo({
          accountId: acc.id,
          email: res.result.email || acc.email || acc.id,
          code: res.result.totp_code,
          remainingSeconds: res.result.remaining_seconds ?? 30,
        });
        setCopiedTotp(false);
      } else if (action === "login" && res.result?.task) {
        trackedLoginIdRef.current = res.result.task.id;
        setLoginTask(res.result.task);
        setNotice({
          type: "info",
          text:
            res.result?.message ||
            `账号 ${acc.email || acc.id} 已加入后台重登队列`,
        });
      } else {
        if (
          action === "probe" &&
          res.result?.ok &&
          Array.isArray(res.result?.models) &&
          res.result.models.length > 0
        ) {
          seedModelsCatalogFromSlugs(res.result.models);
        }
        const msg =
          res.result?.message ||
          (action === "probe"
            ? res.result?.ok
              ? `账号 ${acc.email || acc.id} 测活通过 (${res.result?.latency_ms ?? 0}ms)`
              : `账号 ${acc.email || acc.id} 测活异常: ${res.result?.error || "未知错误"}`
            : res.result?.ok === false
              ? res.result?.error || `操作 ${action} 失败`
              : `操作 ${action} 执行成功`);
        setNotice({
          type:
            (action === "probe" ||
              action === "sync_profile" ||
              action === "open_web" ||
              action === "open_flow") &&
            res.result?.ok === false
              ? "error"
              : "success",
          text: msg,
        });
      }
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `操作失败: ${e?.message || "未知错误"}`,
      });
      if (action === "refresh_quota") await loadData(true);
    } finally {
      setActionLoadingKey(null);
    }
  };

  const handleRefreshAllGrokQuotas = async () => {
    const grokAccounts = accounts.filter((account) => account.status !== "disabled");
    setRefreshingAllGrokQuotas(true);
    let available = 0;
    let unavailable = 0;
    let failed = 0;
    const reasons = new Map<string, number>();
    for (const account of grokAccounts) {
      setActionLoadingKey(`${account.id}:refresh_quota`);
      try {
        const { result } = await executeAccountAction("grok", account.id, "refresh_quota");
        if (typeof result?.available !== "boolean") throw new Error("未返回额度结果");
        if (result.available) available += 1;
        else unavailable += 1;
      } catch (error) {
        failed += 1;
        const reason = error instanceof Error ? error.message : "未知错误";
        reasons.set(reason, (reasons.get(reason) ?? 0) + 1);
      }
    }
    setActionLoadingKey(null);
    setRefreshingAllGrokQuotas(false);
    setNotice({
      type: failed ? "info" : "success",
      text: `额度刷新 ${available + unavailable}/${grokAccounts.length} 成功（可用 ${available}，无额度 ${unavailable}）${failed ? `；失败 ${failed}：${Array.from(reasons, ([reason, count]) => `${reason} × ${count}`).join("；")}` : ""}`,
    });
    await loadData(true);
  };

  const handleProbeAll = async () => {
    setProbingAll(true);
    setNotice({ type: "info", text: "正在创建全池并发测活任务..." });
    try {
      const res = await probeAllAccounts(activeProvider, true);
      if (res.task) {
        trackedProbeIdRef.current = res.task.id;
        setProbeTask(res.task);
        setNotice({
          type:
            res.task.status === "running"
              ? "info"
              : res.task.failed > 0
                ? "info"
                : "success",
          text:
            res.task.status === "running"
              ? `全池测活已启动：共 ${res.task.total} 个账号`
              : `全池测活完成：正常 ${res.task.passed}，异常 ${res.task.failed}`,
        });
      } else {
        setNotice({
          type: res.failed > 0 ? "info" : "success",
          text: `全池测活完成：共探测 ${res.probed} 个账号，正常 ${res.passed} 个，异常 ${res.failed} 个`,
        });
      }
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `全池测活失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setProbingAll(false);
    }
  };

  const handleLoginKami = async () => {
    setLoggingInKami(true);
    try {
      const res = await loginKamiAccounts(
        activeProvider,
        activeProvider === "grok" ? false : headlessLogin,
        false,
        [],
        activeProvider === "grok" ? { useProxy: grokUseProxy } : undefined
      );
      trackedLoginIdRef.current = res.task.id;
      setLoginTask(res.task);
      setNotice({
        type: "info",
        text: `后台登录队列已更新：共 ${res.task.total} 个账号`,
      });
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `批量登录失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setLoggingInKami(false);
    }
  };

  const handleLoginSelectedKami = async () => {
    const ids = [...selectedAccountIds];
    if (!ids.length) return;
    setLoggingInKami(true);
    try {
      const res = await loginKamiAccounts(
        activeProvider,
        activeProvider === "grok" ? false : headlessLogin,
        false,
        ids,
        activeProvider === "grok" ? { useProxy: grokUseProxy } : undefined
      );
      trackedLoginIdRef.current = res.task.id;
      setLoginTask(res.task);
      setSelectedAccountIds(new Set());
      setNotice({
        type: "info",
        text: `已提交 ${ids.length} 个账号至后台重登队列（任务总计 ${res.task.total} 个）`,
      });
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `批量重登失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setLoggingInKami(false);
    }
  };

  const handleCancelQueuedAccount = async (acc: AccountView) => {
    setActionLoadingKey(`${acc.id}:cancel`);
    const isRenewQueued =
      acc.active_action === "renew" ||
      (!acc.active_action && acc.renew_state === "queued");
    try {
      const res = await cancelKamiLogin(
        activeProvider,
        isRenewQueued
          ? { account_id: acc.id, queue: "renew" }
          : {
              task_id: acc.action_task_id || loginTask?.id,
              account_id: acc.id,
              queue: "login",
            }
      );
      if (res.task !== undefined) setLoginTask(res.task || null);
      setNotice({ type: "info", text: `已取消 ${acc.email || acc.id} 的排队等待` });
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `取消排队失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setActionLoadingKey(null);
    }
  };

  const handleCancelRemainingLogin = async () => {
    if (!loginTask) return;
    setCancellingQueue(true);
    try {
      const res = await cancelKamiLogin(activeProvider, {
        task_id: loginTask.id,
        cancel_all: true,
      });
      if (res.task !== undefined) setLoginTask(res.task || null);
      setNotice({
        type: "info",
        text: `已取消剩余 ${res.cancelled} 个排队账号`,
      });
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `取消剩余排队失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setCancellingQueue(false);
    }
  };

  const handleCancelRenewQueue = async () => {
    if (!workerStats || workerStats.queue_length <= 0) return;
    setCancellingRenewQueue(true);
    try {
      const res = await cancelKamiLogin(activeProvider, {
        cancel_all: true,
        queue: "renew",
      });
      setNotice({
        type: "info",
        text: `已取消剩余 ${res.cancelled} 个自动续期排队账号`,
      });
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `取消自动续期排队失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setCancellingRenewQueue(false);
    }
  };

  const handleCancelSelectedQueued = async () => {
    if (!selectedQueuedAccounts.length) return;
    setCancellingSelected(true);
    try {
      const res = await cancelKamiLogin(activeProvider, {
        account_ids: selectedQueuedAccounts.map((acc) => acc.id),
      });
      if (res.task !== undefined) setLoginTask(res.task || null);
      setSelectedAccountIds(new Set());
      setNotice({
        type: "info",
        text: `已批量取消 ${res.cancelled} 个账号的排队等待`,
      });
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `批量取消排队失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setCancellingSelected(false);
    }
  };

  const handleCancelRemainingBulk = async () => {
    if (!bulkTask) return;
    setCancellingBulkQueue(true);
    try {
      await cancelBulkActionTask(activeProvider, bulkTask.id);
      setNotice({ type: "info", text: "已取消批量操作的后续排队。" });
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `取消批量排队失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setCancellingBulkQueue(false);
    }
  };

  const handleDismissTask = async (
    kind: "login" | "probe" | "bulk",
    taskId?: string
  ) => {
    try {
      await dismissAdminTask(activeProvider, { kind, task_id: taskId });
      if (kind === "login") setLoginTask(null);
      else if (kind === "probe") setProbeTask(null);
      else setBulkTask(null);
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `关闭战报失败: ${e?.message || "未知错误"}`,
      });
    }
  };

  const handleBulkAction = async (action: AccountActionType) => {
    const ids = [...selectedAccountIds];
    if (!ids.length) return;
    setBulkOperatingAction(action);
    const labels: Record<string, string> = {
      delete: "批量移除",
      disable: "批量停用",
      enable: "批量启用",
      probe: "批量测活",
      standby: "批量待命",
      activate: "批量激活",
      refresh: "批量续期",
    };
    const lbl = labels[action] || action;
    try {
      try {
        const res = await bulkAccountAction(activeProvider, ids, action, {
          async: true,
        });
        if (res.task) {
          trackedBulkIdRef.current = res.task.id;
          setBulkTask(res.task);
          setNotice({
            type: "info",
            text: `已提交后台${lbl}任务（共 ${res.task.total} 个账号）。`,
          });
        } else if (res.result) {
          setNotice({
            type: res.result.failed > 0 ? "info" : "success",
            text: `${lbl}完成：成功 ${res.result.success}/${ids.length} 个账号`,
          });
        }
      } catch (bulkErr: any) {
        if (
          bulkErr?.status === 404 ||
          String(bulkErr?.message).includes("404") ||
          String(bulkErr?.message).includes("not found")
        ) {
          const results = await Promise.allSettled(
            ids.map((id) => executeAccountAction(activeProvider, id, action))
          );
          const okCount = results.filter((r) => r.status === "fulfilled").length;
          setNotice({
            type: okCount === ids.length ? "success" : "info",
            text: `${lbl}完成：成功 ${okCount}/${ids.length} 个账号`,
          });
        } else {
          throw bulkErr;
        }
      }
      if (action === "delete") setShowBulkDeleteConfirm(false);
      setShowBulkEdit(false);
      setSelectedAccountIds(new Set());
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `${lbl}失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setBulkOperatingAction(null);
    }
  };

  const handleBulkProxyUpdate = async (options?: {
    mode?: BulkProxyAssignMode;
    regions?: string[];
  }) => {
    const ids = [...selectedAccountIds];
    if (!ids.length) return;
    setUpdatingProxy(true);
    try {
      const res = await bulkUpdateAccountProxy(
        activeProvider,
        ids,
        bulkProxyUrl,
        options
      );
      const uniqueUsed = res.result.unique_proxies_used;
      setNotice({
        type: res.result.failed > 0 ? "info" : "success",
        text:
          options?.mode === "random_multiport"
            ? `随机分配多端代理 IP 完成：${res.result.updated}/${res.result.total} 个账号已随机分散绑定${
                uniqueUsed ? `至 ${uniqueUsed} 个 Mihomo 节点` : ""
              }并重建客户端`
            : options?.mode === "distribute"
              ? `按地区自动均分代理完成：${res.result.updated}/${res.result.total} 个账号已分配并重建客户端`
              : `代理更新完成：${res.result.updated}/${res.result.total} 个账号已重建客户端`,
      });
      setShowBulkEdit(false);
      setSelectedAccountIds(new Set());
      await loadData(false);
      await refreshProxies();
      dispatchProxyUpdated();
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `批量代理更新失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setUpdatingProxy(false);
    }
  };

  const handleQuickRebindProxyIssues = () => {
    if (proxyIssueAccounts.length === 0) return;
    setSelectedAccountIds(new Set(proxyIssueAccounts.map((acc) => acc.id)));
    setBulkInitialProxyMode(usableMultiportCount > 0 ? "random_multiport" : "distribute");
    setBulkEditTab("proxy");
    setShowBulkEdit(true);
    void refreshProxies();
  };

  const handleOpenCleanBannedModal = async () => {
    setShowCleanBannedConfirm(true);
    const localBanned = accounts.filter((a) => a.status === "banned");
    if (statusFilter === "" || statusFilter === "banned") {
      setBannedPreviewAccounts(localBanned);
      return;
    }
    setLoadingBannedPreview(true);
    try {
      const res = await fetchAccounts(activeProvider, "banned", "", "");
      setBannedPreviewAccounts(res.accounts || []);
    } catch {
      setBannedPreviewAccounts(localBanned);
    } finally {
      setLoadingBannedPreview(false);
    }
  };

  const handleCleanBannedConfirm = async () => {
    setCleaningBanned(true);
    try {
      const res = await cleanBannedAccounts(activeProvider, {
        confirm: true,
        clearRestrictions: clearBannedRestrictions,
      });
      setShowCleanBannedConfirm(false);
      setSelectedAccountIds(new Set());
      setNotice({
        type: "success",
        text: res.summary || "已清理封禁账号及关联数据",
      });
      await loadData(false);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `清理封号数据失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setCleaningBanned(false);
    }
  };

  const handleOpenEditCookie = async (acc: AccountView) => {
    setEditingCookieAccount(acc);
    setEditCookieValue("");
    setLoadingEditCookie(true);
    try {
      const res = await executeAccountAction(activeProvider, acc.id, "get_cookie");
      if (res.result?.cookie) setEditCookieValue(res.result.cookie);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `读取当前 Cookie 失败: ${e?.message || "请直接粘贴新 Cookie"}`,
      });
    } finally {
      setLoadingEditCookie(false);
    }
  };

  const handleSaveEditCookie = async () => {
    if (!editingCookieAccount) return;
    const trimmed = editCookieValue.trim();
    if (!trimmed) {
      setNotice({ type: "error", text: "Cookie 内容不能为空" });
      return;
    }
    if (activeProvider === "meta_muse" && !trimmed.includes("hatch_sess=")) {
      setNotice({
        type: "error",
        text: "Meta Muse Cookie 缺少核心 HttpOnly 字段 hatch_sess。",
      });
      return;
    }
    if (
      activeProvider === "grok" &&
      !trimmed.includes("sso=") &&
      !trimmed.includes("sso-rw=") &&
      !trimmed.startsWith("eyJ")
    ) {
      setNotice({
        type: "error",
        text: "Grok Cookie 需包含 sso= / sso-rw= 或 JWT token。",
      });
      return;
    }
    setSavingEditCookie(true);
    try {
      const res = await executeAccountAction(
        activeProvider,
        editingCookieAccount.id,
        "update_cookie",
        { cookie: trimmed }
      );
      setEditingCookieAccount(null);
      setEditCookieValue("");
      setNotice({
        type: "success",
        text:
          res.result?.message ||
          `已更新 ${editingCookieAccount.email || editingCookieAccount.id} 的 Cookie`,
      });
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `保存 Cookie 失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setSavingEditCookie(false);
    }
  };

  const handleSaveRemark = async (acc: AccountView) => {
    const trimmed = editingRemarkValue.trim();
    setSavingRemarkId(acc.id);
    setRemarkError(null);
    try {
      await updateAccountRemark(activeProvider, acc.id, trimmed);
      setAccounts((prev) =>
        prev.map((item) =>
          item.id === acc.id ? { ...item, remark: trimmed } : item
        )
      );
      setEditingRemarkId(null);
      setEditingRemarkValue("");
      setNotice({
        type: "success",
        text: trimmed
          ? `已更新 ${acc.account_name || acc.email || acc.id} 的备注`
          : `已清空 ${acc.account_name || acc.email || acc.id} 的备注`,
      });
    } catch (e: any) {
      const msg = e?.message || "未知错误";
      setRemarkError(msg);
      setNotice({ type: "error", text: `保存备注失败: ${msg}` });
    } finally {
      setSavingRemarkId(null);
    }
  };

  const openImportModal = (
    mode: "batch" | "wizard" | "chrome" = "batch",
    target: AccountView | null = null
  ) => {
    setImportInitialMode(mode);
    setImportTargetAccount(target);
    setShowImport(true);
  };

  const signupTaskActive = Boolean(
    signupTask &&
      (signupTask.status === "running" || signupTask.status === "cancelling")
  );

  const handleSignupSettled = useCallback(
    async (settled: GuidedSignupTask) => {
      if (settled.status === "completed") {
        setNotice({
          type: settled.probe && !settled.probe.ok ? "info" : "success",
          text:
            settled.probe && !settled.probe.ok
              ? `${settled.email} 注册完成并已入池，但测活未通过：${settled.probe.message || settled.account_status || "未知原因"}`
              : `${settled.email} 注册完成，账号 ${settled.account_id || ""} 已入池并测活通过`,
        });
      } else if (settled.status === "failed") {
        setNotice({
          type: "error",
          text: `${settled.email} 注册失败：${settled.error || "未知原因"}`,
        });
      } else {
        setNotice({
          type: "info",
          text: `${settled.email} 的注册已取消，未写入账号`,
        });
      }
      await loadData(true);
    },
    [loadData]
  );

  return (
    <div className="space-y-4">
      {notice && (
        <NoticeBanner
          type={notice.type}
          text={notice.text}
          onClose={() => setNotice(null)}
        />
      )}

      {/* Master-Detail Layout */}
      <div className="flex flex-col lg:flex-row gap-4 items-stretch lg:items-start min-w-0">
        {/* Left Grouped Channel Navigation */}
        <PoolChannelNav
          providers={providers}
          activeProvider={activeProvider}
          onSelectProvider={handleSelectProvider}
        />

        {/* Right Workspace */}
        <div className="flex-1 min-w-0 space-y-3.5">
          {activeProvider === "all" ? (
            <PoolAllSummaryView
              providers={providers}
              nowMs={nowMs}
              onSelectProvider={handleSelectProvider}
              onRefreshAll={() => loadData(false)}
              onNotice={setNotice}
            />
          ) : (
            <>
              {grokQuotaSummary && (
                <div className="p-card rounded-xl px-3.5 py-2.5 flex flex-wrap items-center justify-between gap-2 text-xs">
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                    <span className="font-semibold">Grok 可生图账号 {grokQuotaSummary.usable} / {grokQuotaSummary.total}</span>
                    <span className="z-text-sec">无额度 {grokQuotaSummary.noQuota}</span>
                    <span className="z-text-sec">冷却中 {grokQuotaSummary.cooling}</span>
                    <span className="z-text-sec">未探测 {grokQuotaSummary.unprobed}</span>
                  </div>
                  <button
                    type="button"
                    onClick={() => void handleRefreshAllGrokQuotas()}
                    disabled={refreshingAllGrokQuotas || grokQuotaSummary.total === 0}
                    className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer disabled:opacity-55"
                  >
                    <RefreshCw size={12} className={refreshingAllGrokQuotas ? "animate-spin" : ""} />
                    {refreshingAllGrokQuotas ? "刷新中" : "刷新全部额度"}
                  </button>
                </div>
              )}
              {/* Channel Workspace Header */}
              <div className="p-card rounded-2xl p-4 flex flex-wrap items-center justify-between gap-3">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <ChannelMark channel={activeProvider} />
                    <h1 className="text-base font-semibold tracking-tight">
                      {activeProviderDisplayName}
                    </h1>
                    {activeProviderCaps.map((cap) => (
                      <span
                        key={cap}
                        className={`px-1.5 py-0.25 rounded-md border text-[10.5px] font-medium ${CAPABILITY_META[cap].badgeClass}`}
                      >
                        {CAPABILITY_META[cap].label}
                      </span>
                    ))}
                  </div>
                  {stats ? (
                    <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs z-text-sec font-mono-num">
                      <span>
                        就绪{" "}
                        <strong style={{ color: "var(--pill-success-text)" }}>
                          {stats.active}
                        </strong>{" "}
                        / {stats.total}
                        {(stats.standby ?? 0) > 0 && (
                          <span className="ml-1.5 z-text-muted">
                            (待命 {stats.standby})
                          </span>
                        )}
                      </span>
                      <span>
                        · 冷却{" "}
                        <strong style={{ color: "var(--pill-warn-text)" }}>
                          {(stats.rate_limited ?? 0) + (stats.image_limited ?? 0)}
                        </strong>
                      </span>
                      <span>
                        · 过期/待激活{" "}
                        <strong style={{ color: "var(--pill-danger-text)" }}>
                          {(stats.expired ?? 0) + (stats.pending ?? 0)}
                        </strong>
                      </span>
                      {(stats.banned ?? 0) > 0 && (
                        <span>
                          · 封禁{" "}
                          <strong style={{ color: "var(--pill-danger-text)" }}>
                            {stats.banned}
                          </strong>
                        </span>
                      )}
                      <span>
                        · 累计调用 {stats.total_calls ?? 0} ({stats.failed_calls ?? 0} 败)
                      </span>
                    </div>
                  ) : (
                    <p className="mt-1 text-xs z-text-muted">
                      {activeProviderSummary?.descriptor.description ||
                        "渠道账号池与运行态运维管理"}
                    </p>
                  )}
                </div>

                {/* Primary Workspace Actions */}
                <div className="flex flex-wrap items-center gap-2 text-xs">
                  {activeChannelCfg.supportsImport && !isPlannedProvider && (
                    <button
                      type="button"
                      onClick={() =>
                        openImportModal(
                          activeProvider === "gemini"
                            ? "chrome"
                            : activeProvider === "meta_muse"
                              ? "wizard"
                              : "batch",
                          null
                        )
                      }
                      className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer"
                    >
                      <Plus size={13} />
                      <span>导入账号</span>
                    </button>
                  )}

                  {activeChannelCfg.supportsGuidedSignup && !isPlannedProvider && (
                    <button
                      type="button"
                      onClick={() => setShowSignup(true)}
                      className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-violet-500/30 bg-violet-500/10 text-violet-700 dark:text-violet-300 font-medium cursor-pointer hover:bg-violet-500/15"
                      title="人工在环的引导式注册：打开官方注册页并预填邮箱，人机验证与邮箱验证由你本人完成"
                    >
                      <UserPlus size={12} />
                      <span>{signupTaskActive ? "注册中…" : "注册账号"}</span>
                    </button>
                  )}

                  {activeChannelCfg.supportsOAuthWizard && !isPlannedProvider && (
                    <button
                      type="button"
                      onClick={() => openImportModal("wizard", null)}
                      className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-blue-500/30 bg-blue-500/10 text-blue-600 dark:text-blue-400 font-medium cursor-pointer hover:bg-blue-500/15"
                    >
                      <KeyRound size={12} />
                      <span>Web 授权</span>
                    </button>
                  )}

                  <button
                    type="button"
                    onClick={() => void handleProbeAll()}
                    disabled={probingAll || probeTaskActive || isPlannedProvider}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
                  >
                    {probingAll || probeTaskActive ? (
                      <Loader2 size={12} className="animate-spin" />
                    ) : (
                      <Activity size={12} />
                    )}
                    <span>
                      {probeTaskActive && probeTask
                        ? `测活中 (${probeTask.probed}/${probeTask.total})`
                        : "全量测活"}
                    </span>
                  </button>

                  {activeChannelCfg.supportsKamiBatchLogin && !isPlannedProvider && (
                    <>
                      <button
                        type="button"
                        onClick={() => void handleLoginKami()}
                        disabled={loggingInKami || effectiveProxyBlocked}
                        className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
                      >
                        <LogIn size={12} />
                        <span>
                          {loggingInKami
                            ? "提交中..."
                            : loginTaskActive
                              ? "追加待激活"
                              : "批量重登"}
                        </span>
                      </button>
                      {activeProvider === "grok" ? (
                        <>
                          <label
                            className="inline-flex items-center gap-1.5 px-2.5 py-1.5 border z-border rounded-xl z-text-sec cursor-pointer select-none"
                            title="勾选后使用号池/账号绑定代理启动原生 Chrome；取消勾选则跟随本机系统网络直连"
                          >
                            <input
                              type="checkbox"
                              checked={grokUseProxy}
                              onChange={(e) => setGrokUseProxy(e.target.checked)}
                              disabled={loggingInKami || updatingProxy}
                            />
                            <span>{grokUseProxy ? "号池代理" : "本机直连"}</span>
                          </label>
                          <button
                            type="button"
                            onClick={() => openImportModal("chrome", null)}
                            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-medium cursor-pointer hover:bg-emerald-500/15"
                            title="从本机 Chrome 调试端口或 Profile 提取 Grok SSO Cookie"
                          >
                            <Sparkles size={12} />
                            <span>Chrome 提取</span>
                          </button>
                        </>
                      ) : (
                        <label className="inline-flex items-center gap-1.5 px-2.5 py-1.5 border z-border rounded-xl z-text-sec cursor-pointer select-none">
                          <input
                            type="checkbox"
                            checked={headlessLogin}
                            onChange={(e) => setHeadlessLogin(e.target.checked)}
                            disabled={loggingInKami || updatingProxy}
                          />
                          <span>无头</span>
                        </label>
                      )}
                    </>
                  )}

                  {!isPlannedProvider && (stats?.banned ?? 0) > 0 && (
                    <button
                      type="button"
                      onClick={() => void handleOpenCleanBannedModal()}
                      disabled={cleaningBanned}
                      className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-red-500/30 bg-red-500/8 text-red-600 dark:text-red-400 hover:bg-red-500/15 font-medium cursor-pointer disabled:opacity-50"
                    >
                      <Trash2 size={12} />
                      <span>清理封禁 ({stats?.banned})</span>
                    </button>
                  )}

                  {!isPlannedProvider && !activeChannelCfg.isBuiltinService && (
                    <button
                      type="button"
                      onClick={() => onOpenExport(activeProvider)}
                      className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer"
                    >
                      <Download size={12} />
                      <span>导出</span>
                    </button>
                  )}
                </div>
              </div>

              {effectiveProxyBlocked && activeChannelCfg.supportsKamiBatchLogin && (
                <div
                  className="rounded-xl border border-amber-500/35 bg-amber-500/10 px-3.5 py-2 text-xs text-amber-700 dark:text-amber-300"
                  role="status"
                >
                  当前代理池没有健康节点，批量登录已暂停。请先在代理页测活或更新代理列表。
                </div>
              )}

              {/* Unified Collapsible Top Background Task Banner */}
              <PoolTaskBanner
                activeProvider={activeProvider}
                loginTask={loginTask}
                probeTask={probeTask}
                bulkTask={bulkTask}
                workerStats={workerStats}
                nowMs={nowMs}
                cancellingQueue={cancellingQueue}
                cancellingRenewQueue={cancellingRenewQueue}
                cancellingBulkQueue={cancellingBulkQueue}
                grokLoginHelper={grokLoginHelper}
                loadingGrokLoginHelper={loadingGrokLoginHelper}
                grokLoginHelperError={grokLoginHelperError}
                grokHelperRemainingSeconds={grokHelperRemainingSeconds}
                copiedId={copiedId}
                onRefreshGrokLoginHelper={(id) => void loadGrokLoginHelper(id)}
                onCopyHelperText={(k, t) => void handleCopyText(k, t)}
                onCancelRemainingLogin={() => void handleCancelRemainingLogin()}
                onCancelRenewQueue={() => void handleCancelRenewQueue()}
                onCancelRemainingBulk={() => void handleCancelRemainingBulk()}
                onDismissTask={(kind, id) => void handleDismissTask(kind, id)}
              />

              {isPlannedProvider && activeProviderSummary ? (
                <div className="p-card rounded-2xl p-6 text-xs space-y-2">
                  <div className="flex items-center gap-2">
                    <span className="text-sm font-semibold">
                      {activeProviderSummary.descriptor.name}
                    </span>
                    <span className="px-2 py-0.5 rounded-full border z-pill-info">
                      架构预留槽位 (Planned)
                    </span>
                  </div>
                  <p className="z-text-muted leading-relaxed">
                    {activeProviderSummary.descriptor.description}
                  </p>
                </div>
              ) : (
                <>
                  {/* Compact Filter & Search Toolbar */}
                  <div className="flex flex-wrap items-center justify-between gap-2.5 text-xs">
                    <div className="flex flex-wrap items-center gap-1.5">
                      {[
                        { k: "", label: "全部" },
                        { k: "active", label: "就绪" },
                        { k: "image_limited", label: "生图冷却" },
                        { k: "rate_limited", label: "全局429" },
                        { k: "renewing", label: "续期中" },
                        { k: "expired", label: "过期" },
                        { k: "pending", label: "待激活" },
                        { k: "standby", label: "待命" },
                        {
                          k: "banned",
                          label:
                            (stats?.banned ?? 0) > 0
                              ? `封禁 (${stats?.banned})`
                              : "封禁",
                        },
                        { k: "disabled", label: "停用" },
                        ...(activeChannelCfg.supportsProxyBinding
                          ? [
                              {
                                k: "proxy_issue",
                                label:
                                  proxyIssueAccounts.length > 0
                                    ? `代理失效/未绑定 (${proxyIssueAccounts.length})`
                                    : "代理失效/未绑定",
                              },
                            ]
                          : []),
                      ].map((opt) => (
                        <button
                          key={opt.k}
                          type="button"
                          onClick={() => setStatusFilter(opt.k)}
                          className={`px-2.5 py-1 rounded-lg border transition-colors cursor-pointer ${
                            statusFilter === opt.k
                              ? "p-chip-active font-medium"
                              : opt.k === "proxy_issue" && proxyIssueAccounts.length > 0
                                ? "border-amber-500/35 bg-amber-500/8 text-amber-700 dark:text-amber-300 hover:bg-amber-500/15"
                                : "z-border z-surface z-text-sec z-ghost-btn"
                          }`}
                        >
                          {opt.label}
                        </button>
                      ))}
                      {activeChannelCfg.supportsProxyBinding &&
                        proxyIssueAccounts.length > 0 && (
                          <button
                            type="button"
                            onClick={handleQuickRebindProxyIssues}
                            disabled={updatingProxy}
                            title="一键全选代理失效或未绑定账号，并直接进入随机/均分重绑"
                            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300 hover:bg-sky-500/20 font-medium cursor-pointer disabled:opacity-50"
                          >
                            {usableMultiportCount > 0 ? (
                              <Dices size={11} />
                            ) : (
                              <AlertTriangle size={11} />
                            )}
                            <span>
                              快捷重绑 ({proxyIssueAccounts.length})
                            </span>
                          </button>
                        )}
                    </div>

                    <div className="flex items-center gap-2">
                      <div className="relative">
                        <Search
                          size={13}
                          className="absolute left-2.5 top-2 z-text-muted pointer-events-none"
                        />
                        <input
                          type="text"
                          value={search}
                          onChange={(e) => setSearch(e.target.value)}
                          placeholder="搜索邮箱 / 备注 / 代理..."
                          className="pl-8 pr-3 py-1.5 rounded-xl p-input w-52 text-xs"
                        />
                      </div>
                      <span className="z-text-muted font-mono-num hidden sm:inline">
                        {filteredAccounts.length} 项
                      </span>
                      <button
                        type="button"
                        onClick={() => void loadData(false)}
                        disabled={loading}
                        className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                        title="刷新账号列表"
                      >
                        <RefreshCw
                          size={12}
                          className={loading ? "animate-spin" : ""}
                        />
                      </button>
                    </div>
                  </div>

                  {/* Unified 6-Column Account Table + Floating Bulk Action Bar */}
                  <PoolAccountTable
                    activeProvider={activeProvider}
                    accounts={filteredAccounts}
                    proxyNodes={proxyNodes}
                    allProxyNodes={allProxyNodes}
                    multiportEnabled={multiportEnabled}
                    totalPoolCount={stats?.total ?? accounts.length}
                    loading={loading}
                    hasActiveFilters={Boolean(
                      statusFilter || typeFilter || search.trim()
                    )}
                    nowMs={nowMs}
                    selectedAccountIds={selectedAccountIds}
                    selectedQueuedCount={selectedQueuedAccounts.length}
                    selectedHasKami={selectedHasKami}
                    allVisibleSelected={allVisibleSelected}
                    actionLoadingKey={actionLoadingKey}
                    openMenuAccountId={openMenuAccountId}
                    copiedId={copiedId}
                    editingRemarkId={editingRemarkId}
                    editingRemarkValue={editingRemarkValue}
                    savingRemarkId={savingRemarkId}
                    remarkError={remarkError}
                    bulkOperatingAction={bulkOperatingAction}
                    loggingInKami={loggingInKami}
                    updatingProxy={updatingProxy}
                    cancellingSelected={cancellingSelected}
                    loginTaskActive={loginTaskActive}
                    proxyUnavailable={effectiveProxyBlocked}
                    onToggleSelectAll={() => {
                      setSelectedAccountIds((curr) => {
                        const next = new Set(curr);
                        if (allVisibleSelected) {
                          filteredAccounts.forEach((a) => next.delete(a.id));
                        } else {
                          filteredAccounts.forEach((a) => next.add(a.id));
                        }
                        return next;
                      });
                    }}
                    onToggleSelect={(id) => {
                      setSelectedAccountIds((curr) => {
                        const next = new Set(curr);
                        if (next.has(id)) next.delete(id);
                        else next.add(id);
                        return next;
                      });
                    }}
                    onClearSelection={() => setSelectedAccountIds(new Set())}
                    onRowClick={(acc) => setDrawerAccountId(acc.id)}
                    onCopyText={(k, t) => void handleCopyText(k, t)}
                    onOpenEditRemark={(acc) => {
                      setEditingRemarkId(acc.id);
                      setEditingRemarkValue(acc.remark || "");
                      setRemarkError(null);
                    }}
                    onChangeRemarkValue={setEditingRemarkValue}
                    onSaveRemark={(acc) => void handleSaveRemark(acc)}
                    onCancelEditRemark={() => {
                      if (savingRemarkId) return;
                      setEditingRemarkId(null);
                      setEditingRemarkValue("");
                      setRemarkError(null);
                    }}
                    onAction={(acc, act) => void handleAction(acc, act)}
                    onCancelQueuedAccount={(acc) =>
                      void handleCancelQueuedAccount(acc)
                    }
                    onOpenEditCookie={(acc) => void handleOpenEditCookie(acc)}
                    onOpenWebAuthForAccount={(acc) =>
                      openImportModal("wizard", acc)
                    }
                    onOpenMuseChat={(acc) => setMuseChatAccount(acc)}
                    onRequestDelete={(acc) => setDeleteTarget(acc)}
                    onMenuOpenChange={(accId, isOpen) =>
                      setOpenMenuAccountId((prev) =>
                        isOpen ? accId : prev === accId ? null : prev
                      )
                    }
                    onOpenImport={() =>
                      openImportModal(
                        activeProvider === "gemini"
                          ? "chrome"
                          : activeProvider === "meta_muse"
                            ? "wizard"
                            : "batch",
                        null
                      )
                    }
                    onResetFilters={() => {
                      setStatusFilter("");
                      setTypeFilter("");
                      setSearch("");
                    }}
                    onBulkAction={(act) => void handleBulkAction(act)}
                    onLoginSelectedKami={() => void handleLoginSelectedKami()}
                    onCancelSelectedQueued={() =>
                      void handleCancelSelectedQueued()
                    }
                    onOpenBulkProxy={() => {
                      setBulkInitialProxyMode("fixed");
                      setBulkEditTab("proxy");
                      setShowBulkEdit(true);
                      void refreshProxies();
                    }}
                    onOpenBulkEdit={() => {
                      setBulkInitialProxyMode("fixed");
                      setBulkEditTab("state");
                      setShowBulkEdit(true);
                      void refreshProxies();
                    }}
                    onOpenBulkDelete={() => setShowBulkDeleteConfirm(true)}
                  />
                </>
              )}
            </>
          )}
        </div>
      </div>

      {/* Right Slide-Over Account Detail Drawer */}
      <PoolAccountDrawer
        account={drawerAccount}
        providerId={activeProvider}
        providerName={activeProviderDisplayName}
        proxyNodes={proxyNodes}
        allProxyNodes={allProxyNodes}
        activeProfile={activeProxyProfile}
        multiportEnabled={multiportEnabled}
        multiportNodeCount={multiportNodeCount}
        multiportSourceProfile={multiportSourceProfile}
        otherProfileMultiportCount={otherProfileMultiportCount}
        enablingMultiport={enablingMultiport}
        onEnableMultiport={handleEnableMultiportInActiveProfile}
        singleNodeProtected={singleNodeProtected}
        nowMs={nowMs}
        actionLoadingKey={actionLoadingKey}
        onClose={() => setDrawerAccountId(null)}
        onAction={(acc, act) => void handleAction(acc, act)}
        onCancelQueuedAccount={(acc) => void handleCancelQueuedAccount(acc)}
        onOpenEditCookie={(acc) => void handleOpenEditCookie(acc)}
        onOpenWebAuthForAccount={(acc) => openImportModal("wizard", acc)}
        onOpenMuseChat={(acc) => setMuseChatAccount(acc)}
        onRequestDelete={(acc) => setDeleteTarget(acc)}
        onAccountUpdated={async () => {
          await loadData(true);
          await refreshProxies();
        }}
        onRefreshProxies={refreshProxies}
        onNotice={setNotice}
      />

      {/* Adaptive Unified Import Modal */}
      <PoolImportModal
        open={showImport}
        providerId={activeProvider}
        providerName={activeProviderDisplayName}
        headlessLogin={headlessLogin}
        initialMode={importInitialMode}
        targetAccount={importTargetAccount}
        existingAccounts={accounts}
        onClose={() => {
          setShowImport(false);
          setImportTargetAccount(null);
        }}
        onImported={async (nextTask) => {
          if (nextTask) {
            trackedLoginIdRef.current = nextTask.id;
            setLoginTask(nextTask);
          }
          await loadData(false);
        }}
        onNotice={setNotice}
      />

      {/* Human-in-the-loop Guided Signup (Grok) */}
      <PoolSignupModal
        open={showSignup}
        providerId={activeProvider}
        providerName={activeProviderDisplayName}
        useProxy={grokUseProxy}
        proxyBlocked={effectiveProxyBlocked}
        existingAccounts={accounts}
        task={signupTask}
        onClose={() => setShowSignup(false)}
        onTaskChange={setSignupTask}
        onSettled={handleSignupSettled}
        onNotice={setNotice}
      />

      {/* Bulk Edit / Delete / Clean Banned / Edit Cookie / Delete Modals */}
      <BulkEditModal
        open={showBulkEdit}
        tab={bulkEditTab}
        selectedCount={selectedAccountIds.size}
        supportsProxyBinding={Boolean(activeChannelCfg.supportsProxyBinding)}
        proxyNodes={proxyNodes}
        activeProfile={activeProxyProfile}
        multiportEnabled={multiportEnabled}
        multiportNodeCount={multiportNodeCount}
        multiportSourceProfile={multiportSourceProfile}
        otherProfileMultiportCount={otherProfileMultiportCount}
        enablingMultiport={enablingMultiport}
        initialProxyMode={bulkInitialProxyMode}
        singleNodeProtected={singleNodeProtected}
        nowMs={nowMs}
        bulkProxyUrl={bulkProxyUrl}
        updatingProxy={updatingProxy}
        bulkOperatingAction={bulkOperatingAction}
        isPlannedProvider={isPlannedProvider}
        onChangeTab={setBulkEditTab}
        onChangeProxyUrl={setBulkProxyUrl}
        onBulkAction={(act) => void handleBulkAction(act)}
        onBulkProxyUpdate={(opts) => void handleBulkProxyUpdate(opts)}
        onEnableMultiport={handleEnableMultiportInActiveProfile}
        onRefreshProxies={refreshProxies}
        onOpenBulkDelete={() => setShowBulkDeleteConfirm(true)}
        onClose={() => setShowBulkEdit(false)}
      />

      <BulkDeleteConfirmModal
        open={showBulkDeleteConfirm}
        selectedAccounts={selectedAccountsList}
        deleting={bulkOperatingAction === "delete"}
        onConfirm={() => void handleBulkAction("delete")}
        onClose={() => setShowBulkDeleteConfirm(false)}
      />

      <CleanBannedModal
        open={showCleanBannedConfirm}
        activeProvider={activeProvider}
        stats={stats}
        previewAccounts={bannedPreviewAccounts}
        loadingPreview={loadingBannedPreview}
        cleaning={cleaningBanned}
        clearRestrictions={clearBannedRestrictions}
        onChangeClearRestrictions={setClearBannedRestrictions}
        onConfirm={() => void handleCleanBannedConfirm()}
        onClose={() => setShowCleanBannedConfirm(false)}
      />

      <EditCookieModal
        account={editingCookieAccount}
        activeProvider={activeProvider}
        cookieValue={editCookieValue}
        loading={loadingEditCookie}
        saving={savingEditCookie}
        onChangeValue={setEditCookieValue}
        onSave={() => void handleSaveEditCookie()}
        onClose={() => setEditingCookieAccount(null)}
      />

      <DeleteAccountModal
        account={deleteTarget}
        onConfirm={(target) => {
          setDeleteTarget(null);
          if (drawerAccountId === target.id) setDrawerAccountId(null);
          void handleAction(target, "delete");
        }}
        onClose={() => setDeleteTarget(null)}
      />

      {/* Animated SVG Ring 2FA TOTP Modal */}
      <TotpRingModal
        info={totpInfo}
        copied={copiedTotp}
        onCopy={async () => {
          if (!totpInfo) return;
          await navigator.clipboard.writeText(totpInfo.code);
          setCopiedTotp(true);
          window.setTimeout(() => setCopiedTotp(false), 1500);
        }}
        onClose={() => setTotpInfo(null)}
      />

      {/* Muse Chat Multi-turn Video Tuning Modal */}
      {museChatAccount && (
        <MuseChatModal
          account={museChatAccount}
          onClose={() => setMuseChatAccount(null)}
          onConfirmed={(res, acc) => {
            const vidUrl = res.result?.video?.local_url;
            setNotice({
              type: "success",
              text: vidUrl
                ? `${res.result.message}（账号：${acc.email || acc.id}，视频地址：${vidUrl}${
                    res.registered_task_id
                      ? `，已同步至视频库 ${res.registered_task_id}`
                      : ""
                  }）`
                : `${res.result.message}（账号：${acc.email || acc.id}）`,
            });
            void loadData(true);
          }}
        />
      )}
    </div>
  );
};
