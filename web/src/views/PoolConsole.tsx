import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Activity,
  AlertCircle,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Clock,
  Copy,
  Download,
  Eye,
  EyeOff,
  Loader2,
  LogIn,
  MessageSquare,
  Plus,
  RefreshCw,
  Search,
  ShieldCheck,
  Terminal,
  X,
  KeyRound,
  ExternalLink,
  Sparkles,
  Pencil,
  Trash2,
  Play,
  Pause,
  ShieldAlert,
  SlidersHorizontal,
} from "lucide-react";
import {
  cancelKamiLogin,
  cancelBulkActionTask,
  cleanBannedAccounts,
  dismissAdminTask,
  executeAccountAction,
  extractFromChromeCDP,
  bulkUpdateAccountProxy,
  bulkAccountAction,
  fetchAccountLoginHelper,
  fetchAccounts,
  fetchChromeProfiles,
  fetchOverview,
  fetchProxies,
  importAccounts,
  launchDebugChrome,
  loginKamiAccounts,
  parseGeminiProfileMeta,
  probeAllAccounts,
  updateAccountRemark,
  type AccountActionType,
  type AccountLoginHelperResponse,
  type AccountView,
  type BulkActionTask,
  type GeminiProfileMeta,
  type KamiWorkerStats,
  type KamiLoginTask,
  type LocalChromeProfile,
  type PoolStats,
  type ProbeTask,
  type ProviderSummary,
  type ProxyNodeStatus,
  fetchProviderChannels,
  type ProviderChannel,
} from "../api/client";
import {
  ActionMenu,
  formatElapsedSeconds,
  formatRelativeTimeAgo,
  formatRemainingCountdown,
  NoticeBanner,
  StatusBadge,
  TotpRingModal,
  type ActionMenuItem,
  type ActionMenuSection,
} from "../components/ui";
import { MuseChatModal } from "../components/MuseChatModal";
import { seedModelsCatalogFromSlugs } from "../lib/models";

const IMPORT_PLACEHOLDERS: Record<string, string> = {
  cookie:
    "每行一个账号凭据，支持纯 Cookie 内容：\ndatr=...; hatch_sess=...; ps_l=0\n\n或附带账号标识 / 代理 / 备注（---- 分隔）：\nuser@example.com----datr=...; hatch_sess=...\nuser@example.com----datr=...; hatch_sess=...----http://127.0.0.1:7890----主号1\n\n导入后将直接激活号池并持久化。",
  kami: "每行一条卡密，支持 ---- / | / 空格 / Tab 分隔，自动识别 邮箱、密码、2FA密钥、Access Token (eyJ...) 与 Refresh Token (rt_...)，不限字段顺序\n例如: user@example.com----MyPassword123----JBSWY3DPEHPK3PXP\n或带 at: user@example.com----eyJhbGci...----MyPassword123----JBSWY3DPEHPK3PXP",
  sub2api_json:
    '粘贴 Sub2API 标准导出 JSON（包含 "type": "sub2api-data" 与 "accounts" 数组）',
  access_token: "每行一条 Access Token (eyJ...)，可选携带 account_id",
  refresh_token: "每行一条 Refresh Token (rt_...)",
  session_token: "每行一条会话 Cookie (如 datr=...; ps_l=1) 或 NextAuth Session Token",
  free_uuid: "留空则按下方数量自动生成 UUID 访客设备，或每行粘贴一个 UUID",
};

const GROK_AUTO_PLACEHOLDER =
  "每行自动识别，可混合粘贴：\nuser@example.com|MyPassword123|JBSWY3DPEHPK3PXP\nuser@example.com----MyPassword123----JBSWY3DPEHPK3PXP\nuser@example.com----sso=...; sso-rw=...\nsso=...; sso-rw=...";

const GROK_KAMI_PLACEHOLDER =
  "每行一条 Grok 卡密：邮箱|密码|2FA密钥\nuser@example.com|MyPassword123|JBSWY3DPEHPK3PXP\n第三列也支持旧 JWT (eyJ...) 或旧 SSO Cookie；旧 JWT 仅导入为待命凭据，不会当作可用 SSO 或自动重登\n可选追加代理：user@example.com|MyPassword123|JBSWY3DPEHPK3PXP|http://proxy:port";

const GROK_COOKIE_PLACEHOLDER =
  "每行一条已有 SSO Cookie：sso=...; sso-rw=...\n也可附带邮箱标识：user@example.com----sso=...; sso-rw=...";

const GEMINI_COOKIE_PLACEHOLDER =
  "支持三种格式导入（自动识别）：\n1) Cookie-Editor JSON 数组：[{\"name\":\"__Secure-1PSID\",\"value\":\"...\",\"domain\":\".google.com\"}, ...]\n2) 完整 Cookie 请求头：__Secure-1PSID=...; __Secure-1PSIDTS=...; SID=...; SAPISID=...\n3) 四段式批量行：user@gmail.com----__Secure-1PSID=...; SID=...----http://127.0.0.1:7890----主号1";

function isPlaceholderWebEmail(email?: string): boolean {
  const clean = (email || "").trim().toLowerCase();
  return !clean || /^muse-\d+@meta\.local$/.test(clean) || /^gemini-\d+@google\.local$/.test(clean);
}

function getAvatarInitial(acc: AccountView): string {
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

function proxyOptionLabel(node: ProxyNodeStatus, index: number): string {
  let endpoint = `代理节点 ${index + 1}`;
  try {
    endpoint = new URL(node.url).host || endpoint;
  } catch {
    // Keep credentials out of the option label when the URL is malformed.
  }
  return `${endpoint} · ${node.status === "active" ? "可用" : "冷却"} · ${node.bound_accounts} 个账号`;
}

function getTtlBar(days?: number): { pct: number; color: string } {
  if (days === undefined) return { pct: 100, color: "var(--text-muted)" };
  if (days <= 0) return { pct: 4, color: "#ef4444" };
  if (days < 2.5)
    return {
      pct: Math.max(12, Math.min(100, (days / 10) * 100)),
      color: "#f59e0b",
    };
  return {
    pct: Math.max(18, Math.min(100, (days / 10) * 100)),
    color: "#10b981",
  };
}

export const PoolConsole: React.FC<{
  onOpenExport: (provider: string) => void;
}> = ({ onOpenExport }) => {
  const [providers, setProviders] = useState<ProviderSummary[]>([]);
  const [activeProvider, setActiveProvider] = useState("chatgpt");
  const [stats, setStats] = useState<PoolStats | null>(null);
  const [accounts, setAccounts] = useState<AccountView[]>([]);
  const [workerStats, setWorkerStats] = useState<KamiWorkerStats | null>(null);
  const [dbChannels, setDbChannels] = useState<ProviderChannel[]>([]);

  const [statusFilter, setStatusFilter] = useState("");
  const [typeFilter, setTypeFilter] = useState("");
  const [search, setSearch] = useState("");
  const [loading, setLoading] = useState(false);
  const [probingAll, setProbingAll] = useState(false);
  const [loggingInKami, setLoggingInKami] = useState(false);
  const [cancellingQueue, setCancellingQueue] = useState(false);
  const [cancellingRenewQueue, setCancellingRenewQueue] = useState(false);
  const [cancellingSelected, setCancellingSelected] = useState(false);
  const [loginTask, setLoginTask] = useState<KamiLoginTask | null>(null);
  const [probeTask, setProbeTask] = useState<ProbeTask | null>(null);
  const [bulkTask, setBulkTask] = useState<BulkActionTask | null>(null);
  const [expandLoginDetails, setExpandLoginDetails] = useState(false);
  const [expandProbeDetails, setExpandProbeDetails] = useState(false);
  const [expandBulkDetails, setExpandBulkDetails] = useState(false);
  const [cancellingBulkQueue, setCancellingBulkQueue] = useState(false);
  const trackedLoginIdRef = useRef<string | null>(null);
  const trackedProbeIdRef = useRef<string | null>(null);
  const trackedBulkIdRef = useRef<string | null>(null);
  const [updatingProxy, setUpdatingProxy] = useState(false);
  const [headlessLogin, setHeadlessLogin] = useState(false);
  const [grokUseProxy, setGrokUseProxy] = useState(false);
  const [showGrokChromeExtract, setShowGrokChromeExtract] = useState(false);
  const [grokExtractTargetId, setGrokExtractTargetId] = useState("");
  const [grokLoginHelper, setGrokLoginHelper] = useState<
    (AccountLoginHelperResponse & { fetchedAtMs: number }) | null
  >(null);
  const [loadingGrokLoginHelper, setLoadingGrokLoginHelper] = useState(false);
  const [grokLoginHelperError, setGrokLoginHelperError] = useState<string | null>(null);
  const [proxyNodes, setProxyNodes] = useState<ProxyNodeStatus[]>([]);
  const [bulkProxyUrl, setBulkProxyUrl] = useState("");
  const [selectedAccountIds, setSelectedAccountIds] = useState<Set<string>>(
    () => new Set()
  );
  const [actionLoadingKey, setActionLoadingKey] = useState<string | null>(null);
  const [openMenuAccountId, setOpenMenuAccountId] = useState<string | null>(
    null
  );
  const [notice, setNotice] = useState<{
    type: "info" | "success" | "error";
    text: string;
  } | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());

  const [showImport, setShowImport] = useState(false);
  const [showBulkEdit, setShowBulkEdit] = useState(false);
  const [bulkOperatingAction, setBulkOperatingAction] = useState<string | null>(null);
  const [showBulkDeleteConfirm, setShowBulkDeleteConfirm] = useState(false);
  const [showCleanBannedConfirm, setShowCleanBannedConfirm] = useState(false);
  const [cleaningBanned, setCleaningBanned] = useState(false);
  const [clearBannedRestrictions, setClearBannedRestrictions] = useState(true);
  const [bannedPreviewAccounts, setBannedPreviewAccounts] = useState<AccountView[]>([]);
  const [loadingBannedPreview, setLoadingBannedPreview] = useState(false);
  const [bulkEditTab, setBulkEditTab] = useState<"state" | "proxy" | "danger">("state");
  const [showOAuthGuide, setShowOAuthGuide] = useState(false);
  const [oauthTargetAccountId, setOauthTargetAccountId] = useState("");
  const [oauthTargetEmail, setOauthTargetEmail] = useState("");
  const [oauthAccountName, setOauthAccountName] = useState("");
  const [oauthExternalUserId, setOauthExternalUserId] = useState("");
  const [oauthProfileMeta, setOauthProfileMeta] = useState("");
  const [oauthRemarkInput, setOauthRemarkInput] = useState("");
  const [oauthCookieInput, setOauthCookieInput] = useState("");
  const [oauthSubmitting, setOauthSubmitting] = useState(false);
  const [extractingChrome, setExtractingChrome] = useState(false);
  const [browserLoggingIn, setBrowserLoggingIn] = useState(false);
  const [chromeDebugUrl, setChromeDebugUrl] = useState("http://127.0.0.1:9222");
  const [chromeProfiles, setChromeProfiles] = useState<LocalChromeProfile[]>([]);
  const [chromeLaunchCommand, setChromeLaunchCommand] = useState("");
  const [chromeLaunchPowerShellCommand, setChromeLaunchPowerShellCommand] = useState("");
  const [loadingChromeProfiles, setLoadingChromeProfiles] = useState(false);
  const [launchingDebugChrome, setLaunchingDebugChrome] = useState(false);
  const [showManualDebugCommands, setShowManualDebugCommands] = useState(false);
  const [cdpDebugLaunchNote, setCdpDebugLaunchNote] = useState<string | null>(null);
  const [extractingCdpKey, setExtractingCdpKey] = useState<string | null>(null);
  const [cdpExtractError, setCdpExtractError] = useState<{
    error: string;
    hint?: string;
    launchCommand?: string;
    launchCommandPowerShell?: string;
  } | null>(null);
  const [authInfoAccount, setAuthInfoAccount] = useState<AccountView | null>(null);
  const [revealedAuthSecrets, setRevealedAuthSecrets] = useState<{
    cookie: string;
    cookieEditorJson: string;
  } | null>(null);
  const [loadingAuthSecrets, setLoadingAuthSecrets] = useState(false);
  const [authSecretsVisible, setAuthSecretsVisible] = useState(false);
  const [authCopiedKind, setAuthCopiedKind] = useState<string | null>(null);
  const [editingCookieAccount, setEditingCookieAccount] = useState<AccountView | null>(null);
  const [editCookieValue, setEditCookieValue] = useState("");
  const [loadingEditCookie, setLoadingEditCookie] = useState(false);
  const [savingEditCookie, setSavingEditCookie] = useState(false);
  const [editingRemarkId, setEditingRemarkId] = useState<string | null>(null);
  const [editingRemarkValue, setEditingRemarkValue] = useState("");
  const [savingRemarkId, setSavingRemarkId] = useState<string | null>(null);
  const [remarkError, setRemarkError] = useState<string | null>(null);
  const [importFormat, setImportFormat] = useState("kami");
  const [importText, setImportText] = useState("");
  const [importRemark, setImportRemark] = useState("");
  const [generateCount, setGenerateCount] = useState(10);
  const [importing, setImporting] = useState(false);
  const importCredentialCount = importText
    .split(/\r?\n/)
    .filter((line) => line.trim().length > 0).length;

  const [totpInfo, setTotpInfo] = useState<{
    accountId: string;
    email: string;
    code: string;
    remainingSeconds: number;
  } | null>(null);
  const [copiedTotp, setCopiedTotp] = useState(false);

  const [deleteTarget, setDeleteTarget] = useState<AccountView | null>(null);
  const [museChatAccount, setMuseChatAccount] = useState<AccountView | null>(null);

  const activeProviderSummary = useMemo(
    () => providers.find((p) => p.descriptor.id === activeProvider) || null,
    [providers, activeProvider]
  );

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
              text: `后台登录任务完成：${nextLoginTask.success} 成功，${nextLoginTask.failed} 失败${cancelPart}${examples.length ? `；${examples.join("；")}${failures.length > examples.length ? `；另有 ${failures.length - examples.length} 项失败` : ""}` : ""}`,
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
            (nextBulkTask.status === "completed" || nextBulkTask.status === "cancelled") &&
            trackedBulkIdRef.current === nextBulkTask.id
          ) {
            trackedBulkIdRef.current = null;
            const actionName = nextBulkTask.action_label || nextBulkTask.action || "批量操作";
            const cancelPart = nextBulkTask.cancelled ? `，${nextBulkTask.cancelled} 已取消` : "";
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

  const loadData = useCallback(
    async (silent = false) => {
      if (!silent) {
        setLoading(true);
      }
      try {
        const ov = await fetchOverview();
        setProviders(ov.providers || []);
        fetchProviderChannels().then((r) => setDbChannels(r.channels || [])).catch(() => {});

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
            statusFilter === "image_limited" || statusFilter === "renewing"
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
        if (!silent) {
          setLoading(false);
        }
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

  useEffect(() => {
    trackedLoginIdRef.current = null;
    trackedProbeIdRef.current = null;
    trackedBulkIdRef.current = null;
    setLoginTask(null);
    setProbeTask(null);
    setWorkerStats(null);
    setBulkTask(null);
    setExpandLoginDetails(false);
    setExpandProbeDetails(false);
    setExpandBulkDetails(false);
  }, [activeProvider]);

  useEffect(() => {
    setTypeFilter("");
    setImportFormat(
      activeProvider === "grok"
        ? "auto"
        : activeProvider === "meta_muse" || activeProvider === "gemini"
          ? "cookie"
          : "kami"
    );
  }, [activeProvider]);

  const loadLocalChromeProfiles = useCallback(async () => {
    if (activeProvider !== "gemini" && activeProvider !== "grok") return;
    setLoadingChromeProfiles(true);
    try {
      const res = await fetchChromeProfiles(activeProvider);
      setChromeProfiles(res.profiles || []);
      if (res.launch_command) {
        setChromeLaunchCommand(res.launch_command);
      }
      if (res.launch_command_powershell) {
        setChromeLaunchPowerShellCommand(res.launch_command_powershell);
      }
    } catch {
      // ignore non-fatal scan failure
    } finally {
      setLoadingChromeProfiles(false);
    }
  }, [activeProvider]);

  useEffect(() => {
    if (
      (showOAuthGuide && activeProvider === "gemini") ||
      (showGrokChromeExtract && activeProvider === "grok")
    ) {
      setCdpExtractError(null);
      setCdpDebugLaunchNote(null);
      setShowManualDebugCommands(false);
      void loadLocalChromeProfiles();
    }
  }, [showOAuthGuide, showGrokChromeExtract, activeProvider, loadLocalChromeProfiles]);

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
    let cancelled = false;
    fetchProxies()
      .then((res) => {
        if (cancelled) return;
        setProxyNodes(res.nodes || []);
        setBulkProxyUrl(
          (current) =>
            current ||
            res.nodes.find((node) => node.status === "active")?.url ||
            ""
        );
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, []);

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
        return {
          ...prev,
          remainingSeconds: prev.remainingSeconds - 1,
        };
      });
    }, 1000);
    return () => window.clearInterval(timer);
  }, [totpInfo !== null, activeProvider]);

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
      if (!q) return true;
      return (
        a.id.toLowerCase().includes(q) ||
        (a.email || "").toLowerCase().includes(q) ||
        (a.account_name || "").toLowerCase().includes(q) ||
        (a.external_user_id || "").toLowerCase().includes(q) ||
        (a.remark || "").toLowerCase().includes(q) ||
        (a.chatgpt_account_id || "").toLowerCase().includes(q) ||
        (a.proxy || "").toLowerCase().includes(q)
      );
    });
  }, [accounts, search, statusFilter]);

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
              ? `账号 ${acc.email || acc.id} 测活通过 (${res.result?.latency_ms ?? 0}ms, 可用模型 ${res.result?.models_count ?? 0} 个)`
              : `账号 ${acc.email || acc.id} 测活异常: ${res.result?.error || "未知错误"}`
            : res.result?.ok === false
              ? res.result?.error || `操作 ${action} 失败`
              : `操作 ${action} 执行成功`);
        setNotice({
          type:
            (action === "probe" || action === "sync_profile" || action === "open_web" || action === "open_flow") && res.result?.ok === false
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
    } finally {
      setActionLoadingKey(null);
    }
  };

  const handleProbeAll = async () => {
    setProbingAll(true);
    setNotice({ type: "info", text: "正在创建全池并发测活任务..." });
    try {
      const res = await probeAllAccounts(activeProvider, true);
      if (res.task) {
        trackedProbeIdRef.current = res.task.id;
        setProbeTask(res.task);
        if (res.task.status === "running") {
          setNotice({
            type: "info",
            text: `全池测活已启动：共 ${res.task.total} 个账号，实时进度将在上方与列表回显`,
          });
        } else {
          setNotice({
            type: res.task.failed > 0 ? "info" : "success",
            text: `全池测活完成：共探测 ${res.task.probed} 个账号，正常 ${res.task.passed} 个，异常 ${res.task.failed} 个`,
          });
        }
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
    setNotice({
      type: "info",
      text: "正在创建待激活账号后台登录任务...",
    });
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
        text: `后台登录任务已更新：当前队列共 ${res.task.total} 个账号`,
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

  const handleCancelQueuedAccount = async (acc: AccountView) => {
    setActionLoadingKey(`${acc.id}:cancel`);
    const isRenewQueued =
      acc.active_action === "renew" ||
      (!acc.active_action && acc.renew_state === "queued");
    try {
      const res = await cancelKamiLogin(
        activeProvider,
        isRenewQueued
          ? {
              account_id: acc.id,
              queue: "renew",
            }
          : {
              task_id: acc.action_task_id || loginTask?.id,
              account_id: acc.id,
              queue: "login",
            }
      );
      if (res.task !== undefined) {
        setLoginTask(res.task || null);
      }
      setNotice({
        type: "info",
        text: `已取消 ${acc.email || acc.id} 的排队等待`,
      });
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

  const handleCancelRemainingLogin = async () => {
    if (!loginTask) return;
    setCancellingQueue(true);
    try {
      const res = await cancelKamiLogin(activeProvider, {
        task_id: loginTask.id,
        cancel_all: true,
      });
      if (res.task !== undefined) {
        setLoginTask(res.task || null);
      }
      setNotice({
        type: "info",
        text: `已取消剩余 ${res.cancelled} 个排队账号，当前执行中的账号完成后任务结束`,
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

  const handleCancelRemainingBulk = async () => {
    if (!bulkTask) return;
    setCancellingBulkQueue(true);
    try {
      await cancelBulkActionTask(activeProvider, bulkTask.id);
      setNotice({
        type: "info",
        text: "已成功取消批量操作的后续排队。",
      });
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `取消排队失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setCancellingBulkQueue(false);
    }
  };

  const handleDismissTask = async (kind: "login" | "probe" | "bulk", taskId?: string) => {
    try {
      await dismissAdminTask(activeProvider, { kind, task_id: taskId });
      if (kind === "login") {
        setLoginTask(null);
        setExpandLoginDetails(false);
      } else if (kind === "probe") {
        setProbeTask(null);
        setExpandProbeDetails(false);
      } else {
        setBulkTask(null);
        setExpandBulkDetails(false);
      }
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `关闭战报失败: ${e?.message || "未知错误"}`,
      });
    }
  };

  const eligibleVisibleAccounts = filteredAccounts.filter(
    (acc) => acc.has_kami_credentials && acc.status !== "disabled"
  );
  const selectedCount = selectedAccountIds.size;
  const selectedQueuedAccounts = useMemo(
    () =>
      accounts.filter((acc) => {
        if (!selectedAccountIds.has(acc.id)) return false;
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
    [accounts, selectedAccountIds]
  );
  const selectedAccountsList = useMemo(
    () => accounts.filter((acc) => selectedAccountIds.has(acc.id)),
    [accounts, selectedAccountIds]
  );
  const disabledSelectedCount = useMemo(
    () => selectedAccountsList.filter((acc) => acc.status === "disabled").length,
    [selectedAccountsList]
  );
  const activeSelectedCount = useMemo(
    () => selectedAccountsList.filter((acc) => acc.status === "active").length,
    [selectedAccountsList]
  );
  const loginTaskActive = Boolean(
    loginTask && (loginTask.status === "queued" || loginTask.status === "running")
  );
  const currentGrokLoginAccountId =
    activeProvider === "grok" && loginTaskActive
      ? (loginTask?.current_account_id || "").trim()
      : "";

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
  const bulkTaskActive = Boolean(bulkTask && bulkTask.status === "running");
  const proxyUnavailable =
    proxyNodes.length > 0 && !proxyNodes.some((node) => node.status === "active");
  const allVisibleSelected =
    filteredAccounts.length > 0 &&
    filteredAccounts.every((acc) => selectedAccountIds.has(acc.id));

  const toggleAccountSelection = (id: string) => {
    if (selectedAccountIds.has(id)) {
      setSelectedAccountIds((current) => {
        const next = new Set(current);
        next.delete(id);
        return next;
      });
      return;
    }
    setSelectedAccountIds((current) => new Set(current).add(id));
  };

  const selectVisibleKamiAccounts = () => {
    const next = new Set(selectedAccountIds);
    for (const acc of eligibleVisibleAccounts.filter((item) => item.status !== "active")) {
      next.add(acc.id);
    }
    setSelectedAccountIds(next);
  };

  const selectVisibleAccounts = () => {
    const next = new Set(selectedAccountIds);
    for (const acc of filteredAccounts) {
      next.add(acc.id);
    }
    setSelectedAccountIds(next);
  };

  const toggleVisibleSelection = () => {
    setSelectedAccountIds((current) => {
      const next = new Set(current);
      if (allVisibleSelected) {
        filteredAccounts.forEach((acc) => next.delete(acc.id));
      } else {
        filteredAccounts.forEach((acc) => next.add(acc.id));
      }
      return next;
    });
  };

  const handleLoginSelectedKami = async () => {
    const ids = [...selectedAccountIds];
    if (!ids.length) return;
    setLoggingInKami(true);
    setNotice({
      type: "info",
      text: loginTaskActive
        ? `正在将 ${ids.length} 个账号追加至运行中的重登队列...`
        : `正在为 ${ids.length} 个账号创建后台登录任务，账号间间隔 10 秒...`,
    });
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
        text: `后台登录队列已更新：任务总计 ${res.task.total} 个账号。`,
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

  const handleCancelSelectedQueued = async () => {
    if (!selectedQueuedAccounts.length) return;
    setCancellingSelected(true);
    try {
      const res = await cancelKamiLogin(activeProvider, {
        account_ids: selectedQueuedAccounts.map((acc) => acc.id),
      });
      if (res.task !== undefined) {
        setLoginTask(res.task || null);
      }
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

  const handleBulkProxyUpdate = async () => {
    const ids = [...selectedAccountIds];
    if (!ids.length) return;
    setUpdatingProxy(true);
    try {
      const res = await bulkUpdateAccountProxy(activeProvider, ids, bulkProxyUrl);
      const failures = res.result.results
        .filter((item) => !item.ok)
        .map((item) => `${item.email || item.id}: ${item.error || "更新失败"}`);
      setNotice({
        type: res.result.failed > 0 ? "info" : "success",
        text: `代理更新完成：${res.result.updated}/${res.result.total} 个账号已重建客户端${failures.length ? `；${failures.join("；")}` : ""}`,
      });
      setShowBulkEdit(false);
      await loadData();
      const proxyRes = await fetchProxies();
      setProxyNodes(proxyRes.nodes || []);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `批量代理更新失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setUpdatingProxy(false);
    }
  };

  const handleBulkAction = async (action: AccountActionType) => {
    const ids = [...selectedAccountIds];
    if (!ids.length) return;
    setBulkOperatingAction(action);
    const actionLabels: Record<string, string> = {
      delete: "批量移除",
      disable: "批量停用",
      enable: "批量启用",
      probe: "批量测试",
      standby: "批量转待命",
      activate: "批量激活",
      refresh: "批量刷新",
    };
    const actionLabel = actionLabels[action] || action;
    try {
      let successCount = 0;
      let failedCount = 0;
      const failures: string[] = [];

      try {
        // 显式以异步后台任务模式执行，立即返回任务并在后台异步推进，离开页面也绝不丢失状态
        const res = await bulkAccountAction(activeProvider, ids, action, { async: true });
        if (res.task) {
          trackedBulkIdRef.current = res.task.id;
          setBulkTask(res.task);
          setNotice({
            type: "info",
            text: `已提交后台${actionLabel}任务（共 ${res.task.total} 个账号），已在上方进度面板实时回显。`,
          });
        } else if (res.result) {
          successCount = res.result.success;
          failedCount = res.result.failed;
          res.result.results
            .filter((item) => !item.ok)
            .forEach((item) => failures.push(`${item.id}: ${item.error || "失败"}`));
          setNotice({
            type: failedCount > 0 ? (successCount > 0 ? "info" : "error") : "success",
            text: `${actionLabel}完成：成功 ${successCount}/${ids.length} 个账号${
              failures.length
                ? `（失败项：${failures.slice(0, 3).join("；")}${failures.length > 3 ? " 等" : ""}）`
                : ""
            }`,
          });
        }
      } catch (bulkErr: any) {
        // 若后端尚未重启或为旧版本 (404 Not Found)，平滑回退到并发客户端逐个执行
        if (
          bulkErr?.status === 404 ||
          String(bulkErr?.message).includes("404") ||
          String(bulkErr?.message).includes("not found")
        ) {
          const results = await Promise.allSettled(
            ids.map((id) => executeAccountAction(activeProvider, id, action))
          );
          results.forEach((r, idx) => {
            if (r.status === "fulfilled") {
              successCount++;
            } else {
              failedCount++;
              failures.push(`${ids[idx]}: ${r.reason?.message || "失败"}`);
            }
          });
          setNotice({
            type: failedCount > 0 ? (successCount > 0 ? "info" : "error") : "success",
            text: `${actionLabel}完成：成功 ${successCount}/${ids.length} 个账号${
              failures.length
                ? `（失败项：${failures.slice(0, 3).join("；")}${failures.length > 3 ? " 等" : ""}）`
                : ""
            }`,
          });
        } else {
          throw bulkErr;
        }
      }

      if (action === "delete") {
        setShowBulkDeleteConfirm(false);
      }
      setShowBulkEdit(false);
      setSelectedAccountIds(new Set());
      await loadData(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `${actionLabel}失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setBulkOperatingAction(null);
    }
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

  const handleImportSubmit = async () => {
    const trimmed = importText.trim();
    if (importFormat !== "free_uuid" && !trimmed) {
      setNotice({ type: "error", text: "请粘贴要导入的账号凭据内容" });
      return;
    }
    setImporting(true);
    try {
      const res = await importAccounts({
        provider: activeProvider,
        credentialType: importFormat,
        rawText: trimmed,
        persist: true,
        autoLogin:
          activeProvider === "grok" &&
          (importFormat === "auto" || importFormat === "kami"),
        headless: headlessLogin,
        generateCount:
          importFormat === "free_uuid" && !trimmed ? generateCount : 0,
        remark: importRemark.trim() || undefined,
      });
      const r = res.result;
      const extraMsg = r.messages?.length ? `（${r.messages.join("；")}）` : "";
      let importNotice: { type: "info" | "success" | "error"; text: string } = {
        type: r.failed > 0 && r.added === 0 ? ("error" as const) : ("success" as const),
        text: `导入完成：新增 ${r.added} 个，跳过重复 ${r.skipped} 个，失败 ${r.failed} 个${extraMsg}`,
      };

      setShowImport(false);
      setImportText("");
      setImportRemark("");

      if (r.login_task) {
        trackedLoginIdRef.current = r.login_task.id;
        setLoginTask(r.login_task);
        importNotice = {
          type: "info",
          text: `导入完成并已创建无头 SSO 提取任务（队列 ${r.login_task.total} 个账号）。`,
        };
      }

      setNotice(importNotice);
      await loadData();
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `导入失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setImporting(false);
    }
  };

  const handleOAuthSubmit = async () => {
    const trimmed = oauthCookieInput.trim();
    if (!trimmed) {
      setNotice({ type: "error", text: "请粘贴登录成功后的完整 Cookie 内容" });
      return;
    }
    if (activeProvider === "meta_muse" && !trimmed.includes("hatch_sess=")) {
      setNotice({
        type: "error",
        text: "Cookie 缺少核心 HttpOnly 鉴权字段 hatch_sess（在 Console 执行 document.cookie 会丢失该字段）。请使用「启动授权浏览器登录」、Cookie-Editor 导出 Header String，或从 F12 -> Network 请求头复制完整 Cookie。",
      });
      return;
    }
    if (
      activeProvider === "gemini" &&
      !trimmed.startsWith("[") &&
      !trimmed.startsWith("{") &&
      !trimmed.includes("__Secure-1PSID=") &&
      !(trimmed.includes("SID=") && trimmed.includes("SAPISID=")) &&
      !trimmed.includes("next-auth.session-token=")
    ) {
      setNotice({
        type: "error",
        text: "Google Cookie 缺少核心鉴权字段（需包含 __Secure-1PSID、SID+SAPISID、next-auth.session-token 或 Cookie-Editor JSON 数组）。请使用「启动授权浏览器登录」或 Cookie-Editor 导出。",
      });
      return;
    }
    setOauthSubmitting(true);
    try {
      let normalizedInput = trimmed;
      if (trimmed.startsWith("[") || trimmed.startsWith("{")) {
        try {
          normalizedInput = JSON.stringify(JSON.parse(trimmed));
        } catch {
          // Keep original text for backend validation error details
        }
      }
      const payload = oauthTargetEmail ? `${oauthTargetEmail}----${normalizedInput}` : normalizedInput;
      await importAccounts({
        provider: activeProvider,
        credentialType: "cookie",
        rawText: payload,
        persist: true,
        autoLogin: false,
        headless: true,
        targetId: oauthTargetAccountId || undefined,
        accountName: oauthAccountName.trim() || undefined,
        externalUserId: oauthExternalUserId.trim() || undefined,
        profileMeta: oauthProfileMeta.trim() || undefined,
        remark: oauthRemarkInput.trim() || undefined,
      });
      setShowOAuthGuide(false);
      setOauthTargetAccountId("");
      setOauthTargetEmail("");
      setOauthAccountName("");
      setOauthExternalUserId("");
      setOauthProfileMeta("");
      setOauthRemarkInput("");
      setOauthCookieInput("");
      setNotice({
        type: "success",
        text: `🎉 OAuth2 / 网页授权成功！已为 ${oauthAccountName || oauthTargetEmail || "账号"} 录入完整凭据并点亮为 active 状态`,
      });
      await loadData();
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `授权凭据提交失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setOauthSubmitting(false);
    }
  };

  const handleExtractLocalChromeCookie = async () => {
    setExtractingChrome(true);
    try {
      const res = await executeAccountAction("meta_muse", "current", "extract_chrome");
      if (res.result?.ok && res.result.cookie) {
        setOauthCookieInput(res.result.cookie);
        try {
          await navigator.clipboard.writeText(res.result.cookie);
        } catch {
          // 剪贴板权限受限时忽略，输入框已自动填入
        }
        setNotice({
          type: "success",
          text: `🎉 成功从本机 Chrome 提取到 ${res.result.count || ""} 个真实 Cookie，已自动填入并复制到剪贴板！点击下方确认即可激活。`,
        });
      } else {
        setNotice({
          type: "error",
          text: res.result?.error || "未在本地 Chrome 中找到已登录的 muse.ai 凭据，请使用「启动授权浏览器」或从 Network 请求头复制 Cookie",
        });
      }
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `读取本地 Chrome 失败: ${e?.message || "请使用「启动授权浏览器」或从 Network 请求头手动复制"}`,
      });
    } finally {
      setExtractingChrome(false);
    }
  };

  const handleBrowserLoginMuseCookie = async () => {
    const targetProvider = activeProvider === "gemini" ? "gemini" : "meta_muse";
    setBrowserLoggingIn(true);
    setNotice({
      type: "info",
      text:
        targetProvider === "gemini"
          ? "正在启动独立持久化 Chrome Profile 打开 gemini.google.com，请在弹出窗口中登录 Google（可顺带访问 labs.google/fx 激活 Flow）..."
          : "正在启动内置授权浏览器并打开 muse.ai，请在弹出的浏览器窗口中完成登录...",
    });
    try {
      const res = await executeAccountAction(
        targetProvider,
        oauthTargetAccountId || "current",
        "browser_login"
      );
      if (res.result?.ok && res.result.cookie) {
        setOauthCookieInput(res.result.cookie);
        if (res.result.target_id && !oauthTargetAccountId) {
          setOauthTargetAccountId(res.result.target_id);
        }
        if (
          res.result.email &&
          (!oauthTargetEmail ||
            isPlaceholderWebEmail(oauthTargetEmail) ||
            oauthTargetEmail === oauthTargetAccountId)
        ) {
          setOauthTargetEmail(res.result.email);
        }
        if (res.result.account_name) {
          setOauthAccountName(res.result.account_name);
        }
        if (res.result.external_user_id) {
          setOauthExternalUserId(res.result.external_user_id);
        }
        if (res.result.profile_meta) {
          setOauthProfileMeta(res.result.profile_meta);
        }
        try {
          await navigator.clipboard.writeText(res.result.cookie);
        } catch {
          // 剪贴板权限受限时忽略
        }
        const capturedDesc = [
          res.result.account_name,
          res.result.email,
          res.result.external_user_id ? `UID ${res.result.external_user_id}` : "",
        ]
          .filter(Boolean)
          .join(" · ");
        setNotice({
          type: "success",
          text: capturedDesc
            ? `🎉 已通过授权浏览器捕获 ${res.result.count || ""} 个会话 Cookie，并识别账号：${capturedDesc}`
            : `🎉 已通过授权浏览器捕获 ${res.result.count || ""} 个真实会话 Cookie（含 HttpOnly），已自动填入并复制到剪贴板！`,
        });
      } else {
        setNotice({
          type: "error",
          text: res.result?.error || "浏览器授权登录未获取到 Cookie，请重试或手动从 F12 Network 复制",
        });
      }
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `启动授权浏览器失败: ${e?.message || "请手动从 F12 Network 复制 Cookie"}`,
      });
    } finally {
      setBrowserLoggingIn(false);
    }
  };

  const handleOpenAuthInfo = (acc: AccountView) => {
    setAuthInfoAccount(acc);
    setRevealedAuthSecrets(null);
    setAuthSecretsVisible(false);
    setAuthCopiedKind(null);
  };

  const fetchAccountSecretsOnDemand = async (acc: AccountView) => {
    if (revealedAuthSecrets) {
      return revealedAuthSecrets;
    }
    setLoadingAuthSecrets(true);
    try {
      const res = await executeAccountAction(activeProvider, acc.id, "get_cookie");
      const next = {
        cookie: res.result?.cookie || "",
        cookieEditorJson: res.result?.cookie_editor_json || "[]",
      };
      setRevealedAuthSecrets(next);
      return next;
    } finally {
      setLoadingAuthSecrets(false);
    }
  };

  const handleToggleRevealAuthSecrets = async () => {
    if (!authInfoAccount) return;
    if (authSecretsVisible) {
      setAuthSecretsVisible(false);
      return;
    }
    try {
      await fetchAccountSecretsOnDemand(authInfoAccount);
      setAuthSecretsVisible(true);
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `获取明文认证凭据失败: ${e?.message || "未知错误"}`,
      });
    }
  };

  const handleCopyAuthSecret = async (kind: "header" | "json") => {
    if (!authInfoAccount) return;
    try {
      const secrets = await fetchAccountSecretsOnDemand(authInfoAccount);
      const text = kind === "json" ? secrets.cookieEditorJson : secrets.cookie;
      if (!text) {
        setNotice({ type: "error", text: "当前账号无可用 Cookie 内容" });
        return;
      }
      await navigator.clipboard.writeText(text);
      setAuthCopiedKind(kind);
      window.setTimeout(() => setAuthCopiedKind(null), 1600);
      setNotice({
        type: "success",
        text:
          kind === "json"
            ? "已复制 Cookie-Editor JSON 数组到剪贴板"
            : "已复制完整 Cookie Header 字符串到剪贴板",
      });
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `复制凭据失败: ${e?.message || "未知错误"}`,
      });
    }
  };

  const handleLaunchDebugChrome = async (
    targetProvider: "gemini" | "grok" = "gemini"
  ) => {
    setLaunchingDebugChrome(true);
    setCdpExtractError(null);
    setCdpDebugLaunchNote(null);
    try {
      const res = await launchDebugChrome(targetProvider, {
        target_id:
          targetProvider === "grok"
            ? grokExtractTargetId || undefined
            : oauthTargetAccountId || undefined,
      });
      if (res.result?.ok) {
        if (res.result.debug_url) {
          setChromeDebugUrl(res.result.debug_url);
        }
        setCdpDebugLaunchNote(
          res.result.message ||
            (targetProvider === "grok"
              ? "已就绪独立调试浏览器窗口，请在该窗口登录 grok.com 后点击「连接调试端口并提取 SSO」"
              : "已就绪独立调试浏览器窗口，请在该窗口登录 gemini.google.com 后点击「连接调试端口并入池」")
        );
      } else {
        setShowManualDebugCommands(true);
        setCdpExtractError({
          error: res.result?.error || "后台拉起调试浏览器失败",
          hint: res.result?.hint,
          launchCommand: res.result?.launch_command || chromeLaunchCommand,
          launchCommandPowerShell:
            res.result?.launch_command_powershell || chromeLaunchPowerShellCommand,
        });
      }
    } catch (e: any) {
      setShowManualDebugCommands(true);
      setCdpExtractError({
        error: e?.message || "后台拉起调试浏览器失败",
        launchCommand: chromeLaunchCommand,
        launchCommandPowerShell: chromeLaunchPowerShellCommand,
      });
    } finally {
      setLaunchingDebugChrome(false);
    }
  };

  const renderChromeDebugCommandBox = (
    keyPrefix: string,
    cmdText?: string,
    psText?: string
  ) => {
    const cmdVal = (cmdText || "").trim();
    const psVal = (psText || "").trim();
    if (!cmdVal && !psVal) return null;
    return (
      <div className="space-y-2 pt-1">
        <div className="px-2.5 py-1.5 rounded-lg border border-amber-500/35 bg-amber-500/10 text-amber-800 dark:text-amber-200 text-[11px] font-medium leading-relaxed">
          ⚠️ 请在 PowerShell / CMD / Win+R 运行框执行，切勿粘贴到 Chrome 浏览器地址栏
        </div>
        {psVal && (
          <div className="space-y-1">
            <div className="flex items-center justify-between gap-2 text-[11px] z-text-muted">
              <span>Windows PowerShell（使用 &amp; 调用）：</span>
              <button
                type="button"
                onClick={() => void handleCopyText(`${keyPrefix}_ps`, psVal)}
                className="inline-flex items-center gap-1 text-blue-600 dark:text-blue-400 hover:underline cursor-pointer shrink-0 font-medium"
              >
                {copiedId === `${keyPrefix}_ps` ? <Check size={11} /> : <Copy size={11} />}
                <span>
                  {copiedId === `${keyPrefix}_ps` ? "已复制 PowerShell 命令" : "复制 PowerShell 命令"}
                </span>
              </button>
            </div>
            <pre className="p-2 rounded-lg p-code-box font-mono-num text-[10.5px] overflow-x-auto whitespace-pre-wrap break-all">
              {psVal}
            </pre>
          </div>
        )}
        {cmdVal && (
          <div className="space-y-1">
            <div className="flex items-center justify-between gap-2 text-[11px] z-text-muted">
              <span>CMD 命令提示符 / Win+R 运行框：</span>
              <button
                type="button"
                onClick={() => void handleCopyText(`${keyPrefix}_cmd`, cmdVal)}
                className="inline-flex items-center gap-1 text-blue-600 dark:text-blue-400 hover:underline cursor-pointer shrink-0 font-medium"
              >
                {copiedId === `${keyPrefix}_cmd` ? <Check size={11} /> : <Copy size={11} />}
                <span>
                  {copiedId === `${keyPrefix}_cmd` ? "已复制 CMD / Win+R 命令" : "复制 CMD / Win+R 命令"}
                </span>
              </button>
            </div>
            <pre className="p-2 rounded-lg p-code-box font-mono-num text-[10.5px] overflow-x-auto whitespace-pre-wrap break-all">
              {cmdVal}
            </pre>
          </div>
        )}
      </div>
    );
  };

  const handleExtractGeminiCDP = async (opts: {
    key: string;
    debugUrl?: string;
    profile?: LocalChromeProfile;
  }) => {
    setExtractingCdpKey(opts.key);
    setCdpExtractError(null);
    try {
      const res = await extractFromChromeCDP("gemini", {
        debug_url: opts.debugUrl,
        browser: opts.profile?.browser,
        user_data_dir: opts.profile?.user_data_dir,
        profile_dir: opts.profile?.profile_dir,
        target_id: oauthTargetAccountId || undefined,
        remark: oauthRemarkInput.trim() || undefined,
      });
      if (res.result?.ok) {
        setShowOAuthGuide(false);
        setOauthTargetAccountId("");
        setOauthTargetEmail("");
        setOauthAccountName("");
        setOauthExternalUserId("");
        setOauthProfileMeta("");
        setOauthRemarkInput("");
        setOauthCookieInput("");
        setNotice({
          type: "success",
          text:
            res.result.message ||
            `成功从本机 Chrome 提取并激活 ${res.result.email || res.result.id || "Gemini 账号"}`,
        });
        await loadData(false);
      } else {
        setCdpExtractError({
          error: res.result?.error || "提取 Chrome 认证信息失败",
          hint: res.result?.hint,
          launchCommand: res.result?.launch_command || chromeLaunchCommand,
          launchCommandPowerShell:
            res.result?.launch_command_powershell || chromeLaunchPowerShellCommand,
        });
      }
    } catch (e: any) {
      setCdpExtractError({
        error: e?.message || "连接本机 Chrome 失败",
        launchCommand: chromeLaunchCommand,
        launchCommandPowerShell: chromeLaunchPowerShellCommand,
      });
    } finally {
      setExtractingCdpKey(null);
    }
  };

  const handleExtractGrokChrome = async (opts: {
    key: string;
    debugUrl?: string;
    profile?: LocalChromeProfile;
  }) => {
    setExtractingCdpKey(opts.key);
    setCdpExtractError(null);
    try {
      const res = await extractFromChromeCDP("grok", {
        debug_url: opts.debugUrl,
        browser: opts.profile?.browser,
        user_data_dir: opts.profile?.user_data_dir,
        profile_dir: opts.profile?.profile_dir,
        account_id: grokExtractTargetId || undefined,
      });
      if (res.result?.ok) {
        setShowGrokChromeExtract(false);
        setGrokExtractTargetId("");
        setNotice({
          type: "success",
          text:
            res.result.message ||
            `成功从本机 Chrome 提取 Grok SSO Cookie（${res.result.email || res.result.id || "Grok 账号"}）`,
        });
        await loadData(false);
      } else {
        setCdpExtractError({
          error: res.result?.error || "提取 Grok Chrome SSO Cookie 失败",
          hint: res.result?.hint,
          launchCommand: res.result?.launch_command || chromeLaunchCommand,
          launchCommandPowerShell:
            res.result?.launch_command_powershell || chromeLaunchPowerShellCommand,
        });
      }
    } catch (e: any) {
      setCdpExtractError({
        error: e?.message || "连接本机 Chrome 失败",
        launchCommand: chromeLaunchCommand,
        launchCommandPowerShell: chromeLaunchPowerShellCommand,
      });
    } finally {
      setExtractingCdpKey(null);
    }
  };

  const handleOpenEditCookie = async (acc: AccountView) => {
    setEditingCookieAccount(acc);
    setEditCookieValue("");
    setLoadingEditCookie(true);
    try {
      const res = await executeAccountAction(activeProvider, acc.id, "get_cookie");
      if (res.result?.cookie) {
        setEditCookieValue(res.result.cookie);
      }
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `读取当前 Cookie 失败: ${e?.message || "请直接粘贴新的完整 Cookie"}`,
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
        text: "Cookie 缺少核心 HttpOnly 鉴权字段 hatch_sess（在 Console 执行 document.cookie 会丢失该字段）。请从 F12 -> Network 请求头或 Cookie-Editor 导出完整 Cookie。",
      });
      return;
    }
    if (
      activeProvider === "gemini" &&
      !trimmed.startsWith("[") &&
      !trimmed.startsWith("{") &&
      !trimmed.includes("__Secure-1PSID=") &&
      !(trimmed.includes("SID=") && trimmed.includes("SAPISID=")) &&
      !trimmed.includes("next-auth.session-token=")
    ) {
      setNotice({
        type: "error",
        text: "Google Cookie 需包含 __Secure-1PSID、SID+SAPISID、next-auth.session-token 或 Cookie-Editor JSON 数组。",
      });
      return;
    }
    if (activeProvider === "grok" && !trimmed.includes("sso=") && !trimmed.includes("sso-rw=") && !trimmed.startsWith("eyJ")) {
      setNotice({
        type: "error",
        text: "Grok Cookie 需包含 sso= 或 sso-rw= 鉴权字段（或直接粘贴 JWT token）。",
      });
      return;
    }
    setSavingEditCookie(true);
    try {
      const res = await executeAccountAction(activeProvider, editingCookieAccount.id, "update_cookie", {
        cookie: trimmed,
      });
      setEditingCookieAccount(null);
      setEditCookieValue("");
      setNotice({
        type: "success",
        text: res.result?.message || `已更新 ${editingCookieAccount.email || editingCookieAccount.id} 的 Cookie 凭据`,
      });
      await loadData();
    } catch (e: any) {
      setNotice({
        type: "error",
        text: `保存 Cookie 失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setSavingEditCookie(false);
    }
  };

  const handleOpenEditRemark = (acc: AccountView) => {
    setEditingRemarkId(acc.id);
    setEditingRemarkValue(acc.remark || "");
    setRemarkError(null);
  };

  const handleCancelEditRemark = () => {
    if (savingRemarkId) return;
    setEditingRemarkId(null);
    setEditingRemarkValue("");
    setRemarkError(null);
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
      setNotice({
        type: "error",
        text: `保存备注失败: ${msg}`,
      });
    } finally {
      setSavingRemarkId(null);
    }
  };

  const isPlannedProvider =
    activeProviderSummary && activeProviderSummary.descriptor.status !== "enabled";

  return (
    <div className="space-y-4">
      {/* Header */}
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">
            号池与供应商管理
          </h1>
          <p className="text-xs z-text-muted mt-1">
            分级隔离全局 429 与生图专池冷却、粘性代理指纹绑定、实时 2FA TOTP 与 Sub2API 脱敏导出。
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2 text-xs">
          <button
            type="button"
            onClick={handleProbeAll}
            disabled={probingAll || probeTaskActive || Boolean(isPlannedProvider)}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
          >
            {probingAll || probeTaskActive ? (
              <Loader2 size={13} className="animate-spin" />
            ) : (
              <Activity size={13} />
            )}
            <span>
              {probeTaskActive && probeTask
                ? `测活中 (${probeTask.probed}/${probeTask.total})`
                : probingAll
                  ? "启动测活..."
                  : "全池测活"}
            </span>
          </button>
          {activeProvider !== "meta_muse" && activeProvider !== "gemini" && (
            <>
              <button
                type="button"
                onClick={handleLoginKami}
                disabled={
                  loggingInKami ||
                  (proxyUnavailable && !(activeProvider === "grok" && !grokUseProxy)) ||
                  Boolean(isPlannedProvider)
                }
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
              >
                <LogIn size={13} />
                <span>
                  {loggingInKami
                    ? "提交中..."
                    : loginTaskActive
                      ? "追加待激活到队列"
                      : "待激活批量登录"}
                </span>
              </button>
              {activeProvider === "grok" ? (
                <>
                  <label
                    className="inline-flex items-center gap-1.5 px-2.5 py-1.5 border z-border rounded-xl z-text-sec cursor-pointer select-none"
                    title="勾选后使用号池/账号绑定代理启动原生 Chrome；取消勾选则跟随本机系统网络直连（代理触发 Cloudflare 403 时建议直连）"
                  >
                    <input
                      type="checkbox"
                      checked={grokUseProxy}
                      onChange={(e) => setGrokUseProxy(e.target.checked)}
                      disabled={loggingInKami || updatingProxy}
                    />
                    <span>{grokUseProxy ? "使用号池代理" : "跟随本机网络直连"}</span>
                  </label>
                  <button
                    type="button"
                    onClick={() => {
                      setGrokExtractTargetId("");
                      setCdpExtractError(null);
                      setCdpDebugLaunchNote(null);
                      setShowManualDebugCommands(false);
                      setShowGrokChromeExtract(true);
                    }}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-medium cursor-pointer hover:bg-emerald-500/20 transition-colors"
                    title="从本机已登录 grok.com 的 Chrome 调试端口或 Profile 提取 sso / sso-rw Cookie"
                  >
                    <Sparkles size={13} />
                    <span>从本机 Chrome 提取</span>
                  </button>
                </>
              ) : (
                <label className="inline-flex items-center gap-1.5 px-2 py-1.5 border z-border rounded-xl z-text-sec">
                  <input
                    type="checkbox"
                    checked={headlessLogin}
                    onChange={(e) => setHeadlessLogin(e.target.checked)}
                    disabled={loggingInKami || updatingProxy}
                  />
                  无头模式
                </label>
              )}
            </>
          )}
          <button
            type="button"
            onClick={() => onOpenExport(activeProvider)}
            disabled={Boolean(isPlannedProvider)}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer"
          >
            <Download size={13} />
            <span>导出号池</span>
          </button>
          {!isPlannedProvider && (
            <button
              type="button"
              onClick={() => void handleOpenCleanBannedModal()}
              disabled={cleaningBanned || (stats?.banned ?? 0) === 0}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-red-500/30 bg-red-500/5 text-red-600 dark:text-red-400 hover:bg-red-500/10 font-medium cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed transition-colors"
              title={
                (stats?.banned ?? 0) > 0
                  ? `一键清理 ${stats?.banned} 个封禁账号及其关联数据`
                  : "当前无封禁账号可清理"
              }
            >
              {cleaningBanned ? (
                <Loader2 size={13} className="animate-spin" />
              ) : (
                <Trash2 size={13} />
              )}
              <span>
                {cleaningBanned
                  ? "清理中..."
                  : `清理封号 (${stats?.banned ?? 0})`}
              </span>
            </button>
          )}
          {(activeProvider === "meta_muse" || activeProvider === "gemini") && (
            <button
              type="button"
              onClick={() => {
                setOauthTargetAccountId("");
                setOauthTargetEmail("");
                setOauthAccountName("");
                setOauthExternalUserId("");
                setOauthProfileMeta("");
                setOauthRemarkInput("");
                setOauthCookieInput("");
                setShowOAuthGuide(true);
              }}
              className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl border border-blue-500/30 bg-blue-500/10 text-blue-600 dark:text-blue-400 font-medium cursor-pointer hover:bg-blue-500/20 transition-colors"
              title="打开网页完成认证，回填 Cookie 激活号池"
            >
              <KeyRound size={13} />
              <span>Web 授权向导</span>
            </button>
          )}
          <button
            type="button"
            onClick={() => {
              if (activeProvider === "grok") {
                setImportFormat("auto");
              } else if (activeProvider === "meta_muse" || activeProvider === "gemini") {
                setImportFormat("cookie");
              } else if (importFormat === "cookie") {
                setImportFormat("kami");
              }
              setShowImport(true);
            }}
            disabled={Boolean(isPlannedProvider)}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer"
          >
            <Plus size={13} />
            <span>
              {activeProvider === "grok"
                ? "导入 Grok 卡密 / SSO"
                : activeProvider === "meta_muse" || activeProvider === "gemini"
                  ? "导入 Cookie 凭据"
                  : "导入卡密 / JSON"}
            </span>
          </button>
        </div>
      </div>

      {proxyUnavailable && !(activeProvider === "grok" && !grokUseProxy) && (
        <div className="border-l-2 border-amber-500 px-3 py-2 text-xs text-amber-800" role="status">
          当前代理池没有健康节点，批量登录已暂停。请先测活代理或更新代理列表。
        </div>
      )}

      {/* 数据库录入多模态免密与公共渠道池概览 */}
      {dbChannels.length > 0 && (
        <div className="p-card rounded-2xl border z-border p-4 shadow-xs space-y-3">
          <div className="flex flex-col sm:flex-row items-start sm:items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <span className="w-2 h-2 rounded-full bg-emerald-500 animate-pulse" />
              <h3 className="text-xs font-semibold z-text">号池数据库录入的多模态渠道 (免登录 & 免费池)</h3>
              <span className="px-2 py-0.2 rounded-full text-[10px] bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 font-mono">
                {dbChannels.filter((c) => c.status === "active").length} 活跃可用 / 共 {dbChannels.length} 渠道
              </span>
            </div>
            <span className="text-[11px] z-text-muted">
              免密逆向已开箱即用；如需真实云端超大算力可随时提供 Free 账号/Key
            </span>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-2.5">
            {dbChannels.map((ch) => (
              <div
                key={ch.id}
                onClick={() => {
                  if (providers.some((p) => p.descriptor.id === ch.provider_id)) {
                    setActiveProvider(ch.provider_id);
                  }
                }}
                className={`p-3 rounded-xl border z-border transition-all cursor-pointer ${
                  ch.status === "active"
                    ? "bg-emerald-500/5 hover:border-emerald-500/40"
                    : "bg-muted/20 hover:border-primary/30"
                }`}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs font-medium z-text truncate">{ch.channel_name}</span>
                  <span
                    className={`px-1.5 py-0.2 text-[10px] rounded font-mono ${
                      ch.status === "active"
                        ? "bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
                        : "bg-amber-500/10 text-amber-600 dark:text-amber-400"
                    }`}
                  >
                    {ch.status === "active" ? "免密可用" : "待配置Free账号"}
                  </span>
                </div>
                <p className="text-[11px] z-text-muted mt-1 line-clamp-2 leading-relaxed">
                  {ch.description}
                </p>
                <div className="flex items-center justify-between mt-2 pt-1.5 border-t z-border text-[10px] z-text-muted font-mono">
                  <span>{ch.provider_id}</span>
                  <span className="capitalize">{ch.auth_type.replace("_", " ")}</span>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Provider Tabs + Kami Queue */}
      <div className="flex flex-wrap items-center justify-between gap-3 border-b z-border text-xs">
        <div className="flex flex-wrap items-center gap-4">
          {providers.map((p) => {
            const active = p.descriptor.id === activeProvider;
            const enabled = p.descriptor.status === "enabled";
            return (
              <button
                key={p.descriptor.id}
                type="button"
                onClick={() => setActiveProvider(p.descriptor.id)}
                className={`pb-2.5 border-b-2 transition-colors inline-flex items-center gap-1.5 cursor-pointer ${
                  active
                    ? "border-current font-semibold z-text"
                    : "border-transparent z-text-muted hover:opacity-80"
                }`}
              >
                <span>{p.descriptor.name}</span>
                <span className="font-mono-num px-1.5 py-0.25 rounded-md z-muted">
                  {enabled ? p.stats.total : "Planned"}
                </span>
              </button>
            );
          })}
          {providers.length === 0 && (
            <button
              type="button"
              className="pb-2.5 border-b-2 border-current font-semibold"
            >
              ChatGPT Web
            </button>
          )}
        </div>

        {workerStats && (workerStats.running || workerStats.queue_length > 0) && (
          <div className="mb-1.5 inline-flex items-center gap-2 px-2.5 py-1 rounded-full border z-pill-info font-mono-num">
            {workerStats.running && (
              <Loader2 size={11} className="animate-spin shrink-0" />
            )}
            <span>
              自动续期队列：{workerStats.queue_length} 排队
              {workerStats.running && workerStats.running_email
                ? ` · ${workerStats.running_email}${workerStats.running_phase_label ? ` (${workerStats.running_phase_label})` : ""}`
                : ""}
            </span>
            {workerStats.queue_length > 0 && (
              <button
                type="button"
                disabled={cancellingRenewQueue}
                onClick={handleCancelRenewQueue}
                className="ml-1 px-1.5 py-0.5 rounded border z-border hover:underline cursor-pointer disabled:opacity-50"
                style={{ color: "var(--pill-danger-text)" }}
                title="取消自动续期等待队列中的所有账号"
              >
                {cancellingRenewQueue ? "取消中..." : "取消排队"}
              </button>
            )}
          </div>
        )}
      </div>

      {/* 渠道标签体系徽章 */}
      {activeProviderSummary?.descriptor.tags && activeProviderSummary.descriptor.tags.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 py-1 text-xs">
          <span className="z-text-muted font-medium text-[11px]">渠道特性：</span>
          {activeProviderSummary.descriptor.tags.map((t) => (
            <span
              key={t.key}
              title={t.tooltip}
              className={`px-2 py-0.5 rounded-full text-[11px] font-medium border ${
                t.variant === "success"
                  ? "bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border-emerald-500/20"
                  : t.variant === "purple"
                  ? "bg-purple-500/10 text-purple-600 dark:text-purple-400 border-purple-500/20"
                  : t.variant === "warning"
                  ? "bg-amber-500/10 text-amber-600 dark:text-amber-400 border-amber-500/20"
                  : t.variant === "cyan"
                  ? "bg-cyan-500/10 text-cyan-600 dark:text-cyan-400 border-cyan-500/20"
                  : "bg-muted z-text-muted border-border"
              }`}
            >
              {t.label}
            </span>
          ))}
          <span className="z-text-muted text-[11px] ml-1">
            · {activeProviderSummary.descriptor.description}
          </span>
        </div>
      )}

      {notice && (
        <NoticeBanner
          type={notice.type}
          text={notice.text}
          onClose={() => setNotice(null)}
        />
      )}

      {loginTask && !loginTask.dismissed && (
        <div
          className="p-card rounded-xl px-3.5 py-3 space-y-2.5 text-xs"
          role="status"
          aria-live="polite"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 min-w-0">
              {loginTaskActive ? (
                <Loader2 size={14} className="animate-spin shrink-0" style={{ color: "var(--pill-info-text)" }} />
              ) : loginTask.failed > 0 ? (
                <AlertCircle size={14} className="shrink-0" style={{ color: "var(--pill-warn-text)" }} />
              ) : (
                <CheckCircle2 size={14} className="shrink-0" style={{ color: "var(--pill-success-text)" }} />
              )}
              <span className="font-medium">
                {loginTaskActive
                  ? `后台重登任务：${loginTask.completed}/${loginTask.total}`
                  : `重登任务已完成：${loginTask.total} 个账号`}
              </span>
              {loginTaskActive && (
                <span className="font-mono-num z-text-sec truncate">
                  {loginTask.current_email
                    ? `${loginTask.current_email} · ${loginTask.current_phase_label || loginTask.current_phase || "执行中"}${formatElapsedSeconds(loginTask.current_started_at, nowMs) ? ` (${formatElapsedSeconds(loginTask.current_started_at, nowMs)})` : ""}`
                    : loginTask.current_phase === "cooldown_wait"
                      ? `${loginTask.current_phase_label || "等待账号间隔"}${formatElapsedSeconds(loginTask.current_started_at, nowMs) ? ` (${formatElapsedSeconds(loginTask.current_started_at, nowMs)})` : ""}`
                      : "准备队列中"}
                </span>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2 shrink-0">
              <span className="z-text-muted font-mono-num">
                {`${loginTask.success} 成功 · ${loginTask.failed} 失败${loginTask.cancelled ? ` · ${loginTask.cancelled} 已取消` : ""}${(loginTask.queued_account_ids?.length ?? 0) > 0 ? ` · ${loginTask.queued_account_ids!.length} 排队` : ""}`}
              </span>
              {loginTaskActive && (loginTask.queued_account_ids?.length ?? 0) > 0 && (
                <button
                  type="button"
                  disabled={cancellingQueue}
                  onClick={handleCancelRemainingLogin}
                  className="px-2 py-0.5 rounded-lg border z-border hover:underline cursor-pointer disabled:opacity-50"
                  style={{ color: "var(--pill-danger-text)" }}
                >
                  {cancellingQueue
                    ? "取消中..."
                    : `取消剩余排队 (${loginTask.queued_account_ids!.length})`}
                </button>
              )}
              {(loginTask.results?.length ?? 0) > 0 && (
                <button
                  type="button"
                  onClick={() => setExpandLoginDetails((v) => !v)}
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
                >
                  <span>
                    {expandLoginDetails
                      ? "收起明细"
                      : `展开明细 (${loginTask.results.length})`}
                  </span>
                  {expandLoginDetails ? (
                    <ChevronUp size={12} />
                  ) : (
                    <ChevronDown size={12} />
                  )}
                </button>
              )}
              {!loginTaskActive && (
                <button
                  type="button"
                  onClick={() => handleDismissTask("login", loginTask.id)}
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
                  aria-label="关闭重登战报"
                >
                  <X size={12} />
                  <span>关闭战报</span>
                </button>
              )}
            </div>
          </div>

          <progress
            className="w-full h-1.5 accent-emerald-600"
            max={Math.max(loginTask.total, 1)}
            value={loginTask.completed}
            aria-label="批量登录进度"
          />

          {activeProvider === "grok" && loginTaskActive && loginTask.current_account_id && (
            <div className="rounded-lg border border-blue-500/25 bg-blue-500/8 px-3 py-2 space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[11px] text-blue-800 dark:text-blue-200 leading-relaxed">
                  原生 Chrome 窗口已打开，请在浏览器中完成 <code className="px-1 py-0.5 rounded bg-background/60 font-mono">accounts.x.ai</code> 登录与验证；跳转进入 <code className="px-1 py-0.5 rounded bg-background/60 font-mono">grok.com</code> 后系统将自动提取 SSO Cookie。
                </span>
                <button
                  type="button"
                  disabled={loadingGrokLoginHelper}
                  onClick={() => void loadGrokLoginHelper(loginTask.current_account_id!)}
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-surface z-ghost-btn text-[11px] cursor-pointer disabled:opacity-50 shrink-0"
                  title="刷新当前账号的 6 位 TOTP 动态码"
                >
                  <RefreshCw size={11} className={loadingGrokLoginHelper ? "animate-spin" : ""} />
                  <span>刷新辅助信息</span>
                </button>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {loadingGrokLoginHelper && !grokLoginHelper ? (
                  <span className="inline-flex items-center gap-1.5 text-[11px] z-text-muted">
                    <Loader2 size={11} className="animate-spin" />
                    <span>正在加载当前账号快捷复制凭据...</span>
                  </span>
                ) : grokLoginHelperError ? (
                  <span className="text-[11px] text-amber-700 dark:text-amber-300">
                    {grokLoginHelperError}
                  </span>
                ) : grokLoginHelper ? (
                  <>
                    {grokLoginHelper.email && (
                      <button
                        type="button"
                        onClick={() =>
                          void handleCopyText("grok_helper_email", grokLoginHelper.email)
                        }
                        className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border z-border z-surface hover:bg-muted/60 text-[11px] font-medium cursor-pointer"
                      >
                        {copiedId === "grok_helper_email" ? (
                          <Check size={11} className="text-emerald-600" />
                        ) : (
                          <Copy size={11} />
                        )}
                        <span>
                          {copiedId === "grok_helper_email"
                            ? "已复制邮箱"
                            : `复制邮箱 (${grokLoginHelper.email})`}
                        </span>
                      </button>
                    )}
                    {grokLoginHelper.password && (
                      <button
                        type="button"
                        onClick={() =>
                          void handleCopyText("grok_helper_password", grokLoginHelper.password || "")
                        }
                        className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border z-border z-surface hover:bg-muted/60 text-[11px] font-medium cursor-pointer"
                      >
                        {copiedId === "grok_helper_password" ? (
                          <Check size={11} className="text-emerald-600" />
                        ) : (
                          <KeyRound size={11} />
                        )}
                        <span>
                          {copiedId === "grok_helper_password" ? "已复制密码" : "复制密码"}
                        </span>
                      </button>
                    )}
                    {grokLoginHelper.totp_code && (
                      <button
                        type="button"
                        onClick={() =>
                          void handleCopyText("grok_helper_totp", grokLoginHelper.totp_code || "")
                        }
                        className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 hover:bg-emerald-500/20 text-[11px] font-mono-num font-semibold cursor-pointer"
                      >
                        {copiedId === "grok_helper_totp" ? (
                          <Check size={11} />
                        ) : (
                          <ShieldCheck size={11} />
                        )}
                        <span>
                          {copiedId === "grok_helper_totp"
                            ? `已复制 2FA (${grokLoginHelper.totp_code})`
                            : `复制 2FA: ${grokLoginHelper.totp_code} (${grokHelperRemainingSeconds}s)`}
                        </span>
                      </button>
                    )}
                  </>
                ) : null}
              </div>
            </div>
          )}

          {expandLoginDetails && (loginTask.results?.length ?? 0) > 0 && (
            <div className="max-h-44 overflow-y-auto border-t z-border pt-2 space-y-1">
              {loginTask.results.map((item, idx) => (
                <div
                  key={`${item.account_id}-${idx}`}
                  className="flex flex-wrap items-center justify-between gap-2 py-1 px-2 rounded-lg"
                  style={{ background: "var(--bg-input)" }}
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <span
                      className={`px-1.5 py-0.25 rounded-full border text-[11px] font-medium shrink-0 ${
                        item.ok
                          ? "z-pill-success"
                          : item.cancelled
                            ? "z-pill-warn"
                            : "z-pill-danger"
                      }`}
                    >
                      {item.ok ? "成功" : item.cancelled ? "已取消" : "失败"}
                    </span>
                    <span className="font-mono-num truncate max-w-[260px]">
                      {item.email || item.account_id}
                    </span>
                  </div>
                  {item.error && (
                    <span
                      className="font-mono-num truncate max-w-[420px]"
                      style={{
                        color: item.cancelled
                          ? "var(--pill-warn-text)"
                          : "var(--pill-danger-text)",
                      }}
                      title={item.error}
                    >
                      {item.error}
                    </span>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {probeTask && !probeTask.dismissed && (
        <div
          className="p-card rounded-xl px-3.5 py-3 space-y-2.5 text-xs"
          role="status"
          aria-live="polite"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 min-w-0">
              {probeTaskActive ? (
                <Loader2 size={14} className="animate-spin shrink-0" style={{ color: "var(--pill-info-text)" }} />
              ) : probeTask.failed > 0 ? (
                <AlertCircle size={14} className="shrink-0" style={{ color: "var(--pill-warn-text)" }} />
              ) : (
                <CheckCircle2 size={14} className="shrink-0" style={{ color: "var(--pill-success-text)" }} />
              )}
              <span className="font-medium">
                {probeTaskActive
                  ? `全池测活进行中：${probeTask.probed}/${probeTask.total}`
                  : `全池测活已完成：共探测 ${probeTask.probed}/${probeTask.total} 个账号`}
              </span>
            </div>

            <div className="flex flex-wrap items-center gap-2 shrink-0">
              <span className="z-text-muted font-mono-num">
                {`正常 ${probeTask.passed} · 异常 ${probeTask.failed}`}
              </span>
              {(probeTask.results?.length ?? 0) > 0 && (
                <button
                  type="button"
                  onClick={() => setExpandProbeDetails((v) => !v)}
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
                >
                  <span>
                    {expandProbeDetails
                      ? "收起明细"
                      : `展开明细 (${probeTask.results!.length})`}
                  </span>
                  {expandProbeDetails ? (
                    <ChevronUp size={12} />
                  ) : (
                    <ChevronDown size={12} />
                  )}
                </button>
              )}
              {!probeTaskActive && (
                <button
                  type="button"
                  onClick={() => handleDismissTask("probe", probeTask.id)}
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
                  aria-label="关闭测活战报"
                >
                  <X size={12} />
                  <span>关闭战报</span>
                </button>
              )}
            </div>
          </div>

          <progress
            className="w-full h-1.5 accent-emerald-600"
            max={Math.max(probeTask.total, 1)}
            value={probeTask.probed}
            aria-label="全池测活进度"
          />

          {expandProbeDetails && (probeTask.results?.length ?? 0) > 0 && (
            <div className="max-h-44 overflow-y-auto border-t z-border pt-2 space-y-1">
              {probeTask.results!.map((item, idx) => (
                <div
                  key={`${item.id || "probe"}-${idx}`}
                  className="flex flex-wrap items-center justify-between gap-2 py-1 px-2 rounded-lg"
                  style={{ background: "var(--bg-input)" }}
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <span
                      className={`px-1.5 py-0.25 rounded-full border text-[11px] font-medium shrink-0 ${
                        item.ok ? "z-pill-success" : "z-pill-danger"
                      }`}
                    >
                      {item.ok ? "正常" : "异常"}
                    </span>
                    <span className="font-mono-num truncate max-w-[260px]">
                      {item.email || item.id}
                    </span>
                  </div>
                  <span
                    className="font-mono-num truncate max-w-[420px]"
                    style={{
                      color: item.ok
                        ? "var(--text-muted)"
                        : "var(--pill-danger-text)",
                    }}
                    title={item.error || ""}
                  >
                    {item.ok
                      ? `${item.latency_ms ?? 0}ms`
                      : item.error || "探测失败"}
                  </span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {bulkTask && !bulkTask.dismissed && (
        <div
          className="p-card rounded-xl px-3.5 py-3 space-y-2.5 text-xs"
          role="status"
          aria-live="polite"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 min-w-0">
              {bulkTaskActive ? (
                <Loader2 size={14} className="animate-spin shrink-0" style={{ color: "var(--pill-info-text)" }} />
              ) : bulkTask.failed > 0 ? (
                <AlertCircle size={14} className="shrink-0" style={{ color: "var(--pill-warn-text)" }} />
              ) : (
                <CheckCircle2 size={14} className="shrink-0" style={{ color: "var(--pill-success-text)" }} />
              )}
              <span className="font-medium">
                {bulkTaskActive
                  ? `${bulkTask.action_label || bulkTask.action || "批量操作"}进行中：${bulkTask.completed}/${bulkTask.total}`
                  : `${bulkTask.action_label || bulkTask.action || "批量操作"}已完成：共处理 ${bulkTask.completed}/${bulkTask.total} 个账号`}
              </span>
              {bulkTaskActive && (
                <span className="font-mono-num z-text-sec truncate">
                  {bulkTask.current_email || bulkTask.current_account_id
                    ? `${bulkTask.current_email || bulkTask.current_account_id} · ${bulkTask.current_phase_label || "执行中"}${formatElapsedSeconds(bulkTask.current_started_at, nowMs) ? ` (${formatElapsedSeconds(bulkTask.current_started_at, nowMs)})` : ""}`
                    : "正在分派队列..."}
                </span>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2 shrink-0">
              <span className="z-text-muted font-mono-num">
                {`${bulkTask.success} 成功 · ${bulkTask.failed} 失败${bulkTask.cancelled ? ` · ${bulkTask.cancelled} 已取消` : ""}${(bulkTask.queued_account_ids?.length ?? 0) > 0 ? ` · ${bulkTask.queued_account_ids!.length} 排队` : ""}`}
              </span>
              {bulkTaskActive && (bulkTask.queued_account_ids?.length ?? 0) > 0 && (
                <button
                  type="button"
                  disabled={cancellingBulkQueue}
                  onClick={handleCancelRemainingBulk}
                  className="px-2 py-0.5 rounded-lg border z-border hover:underline cursor-pointer disabled:opacity-50"
                  style={{ color: "var(--pill-danger-text)" }}
                >
                  {cancellingBulkQueue
                    ? "取消中..."
                    : `取消剩余排队 (${bulkTask.queued_account_ids!.length})`}
                </button>
              )}
              {(bulkTask.results?.length ?? 0) > 0 && (
                <button
                  type="button"
                  onClick={() => setExpandBulkDetails((v) => !v)}
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
                >
                  <span>
                    {expandBulkDetails
                      ? "收起明细"
                      : `展开明细 (${bulkTask.results.length})`}
                  </span>
                  {expandBulkDetails ? (
                    <ChevronUp size={12} />
                  ) : (
                    <ChevronDown size={12} />
                  )}
                </button>
              )}
              {!bulkTaskActive && (
                <button
                  type="button"
                  onClick={() => handleDismissTask("bulk", bulkTask.id)}
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
                  aria-label="关闭批量操作战报"
                >
                  <X size={12} />
                  <span>关闭战报</span>
                </button>
              )}
            </div>
          </div>

          <progress
            className="w-full h-1.5 accent-emerald-600"
            max={Math.max(bulkTask.total, 1)}
            value={bulkTask.completed}
            aria-label="批量操作进度"
          />

          {expandBulkDetails && (bulkTask.results?.length ?? 0) > 0 && (
            <div className="max-h-44 overflow-y-auto border-t z-border pt-2 space-y-1">
              {bulkTask.results.map((item, idx) => (
                <div
                  key={`${item.id || "bulk"}-${idx}`}
                  className="flex flex-wrap items-center justify-between gap-2 py-1 px-2 rounded-lg"
                  style={{ background: "var(--bg-input)" }}
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <span
                      className={`px-1.5 py-0.25 rounded-full border text-[11px] font-medium shrink-0 ${
                        item.ok ? "z-pill-success" : "z-pill-danger"
                      }`}
                    >
                      {item.ok ? "成功" : "失败"}
                    </span>
                    <span className="font-mono-num truncate max-w-[260px]">
                      {item.email || item.id}
                    </span>
                  </div>
                  {(item.message || item.error) && (
                    <span
                      className="font-mono-num truncate max-w-[420px]"
                      style={{
                        color: item.ok
                          ? "var(--text-muted)"
                          : "var(--pill-danger-text)",
                      }}
                      title={item.error || item.message || ""}
                    >
                      {item.error || item.message}
                    </span>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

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
          {/* Condensed KPI Strip */}
          {stats && (
            <div className="grid grid-cols-2 sm:grid-cols-5 gap-2.5 text-xs">
              <div className="p-card rounded-xl px-3.5 py-2.5">
                <div className="z-text-muted">可用 / 总容量</div>
                <div className="text-base font-semibold font-mono-num mt-0.5">
                  {stats.active} / {stats.total}
                  {(stats.standby ?? 0) > 0 && (
                    <span className="ml-1.5 text-xs font-normal z-text-muted">
                      待命 {stats.standby}
                    </span>
                  )}
                </div>
              </div>
              <div className="p-card rounded-xl px-3.5 py-2.5">
                <div className="z-text-muted">仅生图冷却</div>
                <div className="text-base font-semibold font-mono-num mt-0.5">
                  {stats.image_limited ?? 0}
                </div>
              </div>
              <div className="p-card rounded-xl px-3.5 py-2.5">
                <div className="z-text-muted">全局 429 冷却</div>
                <div className="text-base font-semibold font-mono-num mt-0.5">
                  {stats.rate_limited}
                </div>
              </div>
              <div className="p-card rounded-xl px-3.5 py-2.5">
                <div className="z-text-muted">待激活 / 过期</div>
                <div className="text-base font-semibold font-mono-num mt-0.5">
                  {stats.pending + stats.expired}
                </div>
              </div>
              <div className="p-card rounded-xl px-3.5 py-2.5">
                <div className="z-text-muted">累计调用 / 失败</div>
                <div className="text-base font-semibold font-mono-num mt-0.5">
                  {stats.total_calls} / {stats.failed_calls}
                </div>
              </div>
            </div>
          )}

          {/* Filter & Search Bar */}
          <div className="flex flex-wrap items-center justify-between gap-2.5 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <div className="p-surface p-1 rounded-xl inline-flex flex-wrap gap-0.5">
                {[
                  { k: "", label: "全部" },
                  { k: "active", label: "在线" },
                  { k: "image_limited", label: "生图冷却" },
                  { k: "rate_limited", label: "全局429" },
                  { k: "renewing", label: "续期队列" },
                  { k: "expired", label: "已过期" },
                  { k: "pending", label: "待激活" },
                  { k: "standby", label: "待命" },
                  {
                    k: "banned",
                    label:
                      (stats?.banned ?? 0) > 0
                        ? `已封禁 (${stats?.banned})`
                        : "已封禁",
                  },
                  { k: "disabled", label: "已停用" },
                ].map((opt) => (
                  <button
                    key={opt.k}
                    type="button"
                    onClick={() => setStatusFilter(opt.k)}
                    className={`px-2.5 py-1 rounded-lg cursor-pointer transition-colors ${
                      statusFilter === opt.k
                        ? "z-primary-btn font-medium"
                        : "z-text-muted z-ghost-btn"
                    }`}
                  >
                    {opt.label}
                  </button>
                ))}
              </div>

              <div className="p-surface p-1 rounded-xl inline-flex gap-0.5">
                {(activeProvider === "gemini"
                  ? [
                      { k: "", label: "全部类型" },
                      { k: "cookie", label: "Cookie" },
                      { k: "local_profile", label: "本地 Profile" },
                    ]
                  : [
                      { k: "", label: "全部类型" },
                      { k: "free", label: "Free" },
                      { k: "noauth", label: "NoAuth" },
                      { k: "puid", label: "PUID" },
                    ]
                ).map((t) => (
                  <button
                    key={t.k}
                    type="button"
                    onClick={() => setTypeFilter(t.k)}
                    className={`px-2 py-1 rounded-lg cursor-pointer transition-colors ${
                      typeFilter === t.k
                        ? "z-primary-btn font-medium"
                        : "z-text-muted z-ghost-btn"
                    }`}
                  >
                    {t.label}
                  </button>
                ))}
              </div>

              <button
                type="button"
                onClick={selectVisibleKamiAccounts}
                disabled={
                  eligibleVisibleAccounts.every((item) => item.status === "active")
                }
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer disabled:opacity-50"
              >
                选择待激活账号
              </button>
              <button
                type="button"
                onClick={selectVisibleAccounts}
                disabled={filteredAccounts.length === 0}
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer disabled:opacity-50"
              >
                全量选择
              </button>
              {selectedCount > 0 && (
                <>
                  <span className="z-text-muted">已选 {selectedCount}</span>
                  <button
                    type="button"
                    onClick={() => setSelectedAccountIds(new Set())}
                    disabled={loggingInKami || updatingProxy}
                    className="px-2 py-1.5 rounded-xl z-text-muted z-ghost-btn cursor-pointer"
                  >
                    清除选择
                  </button>
                </>
              )}
            </div>

            <div className="flex items-center gap-2">
              <div className="relative">
                <Search
                  size={13}
                  className="absolute left-3 top-2.5 z-text-muted pointer-events-none"
                />
                <input
                  type="text"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder="搜索邮箱 / 身份 / 备注 / 代理..."
                  className="pl-8 pr-3 py-1.5 rounded-xl p-input w-56"
                />
              </div>

              <span className="z-text-muted font-mono-num hidden sm:inline">
                {filteredAccounts.length} 个
              </span>

              <button
                type="button"
                onClick={() => void loadData(false)}
                disabled={loading}
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
              >
                <RefreshCw
                  size={12}
                  className={loading ? "animate-spin" : ""}
                />
                <span>刷新</span>
              </button>
            </div>
          </div>

          {selectedCount > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2.5 p-card rounded-xl px-3.5 py-2.5 text-xs shadow-sm border border-blue-500/20 bg-blue-500/5 transition-all">
              <div className="flex items-center gap-2">
                <span className="inline-flex items-center gap-1.5 font-medium z-text">
                  <span className="w-2 h-2 rounded-full bg-blue-500 animate-pulse" />
                  已选择 <strong className="font-mono-num text-sm text-blue-600 dark:text-blue-400">{selectedCount}</strong> 个账号
                </span>
                {(activeSelectedCount > 0 || disabledSelectedCount > 0) && (
                  <span className="z-text-muted text-[11px] hidden sm:inline">
                    ({activeSelectedCount} 在线 · {disabledSelectedCount} 停用)
                  </span>
                )}
                <button
                  type="button"
                  onClick={() => setSelectedAccountIds(new Set())}
                  disabled={Boolean(bulkOperatingAction) || loggingInKami || updatingProxy}
                  className="text-[11px] z-text-muted hover:z-text underline cursor-pointer ml-1"
                >
                  清除已选
                </button>
              </div>

              <div className="flex flex-wrap items-center gap-2">
                {selectedQueuedAccounts.length > 0 && (
                  <button
                    type="button"
                    onClick={handleCancelSelectedQueued}
                    disabled={cancellingSelected || loggingInKami || updatingProxy || Boolean(bulkOperatingAction)}
                    className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
                    style={{ color: "var(--pill-danger-text)" }}
                  >
                    <span>
                      {cancellingSelected
                        ? "取消中..."
                        : `批量取消排队 (${selectedQueuedAccounts.length})`}
                    </span>
                  </button>
                )}

                {/* 批量测活 */}
                <button
                  type="button"
                  onClick={() => handleBulkAction("probe")}
                  disabled={Boolean(bulkOperatingAction) || updatingProxy || loggingInKami || Boolean(isPlannedProvider)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50 text-blue-600 dark:text-blue-400 hover:bg-blue-500/10"
                  title="批量健康检测与可用模型测活"
                >
                  <Activity size={12} className={bulkOperatingAction === "probe" ? "animate-spin" : ""} />
                  <span>{bulkOperatingAction === "probe" ? "测活中..." : "批量测试"}</span>
                </button>

                {/* 批量启用 */}
                <button
                  type="button"
                  onClick={() => handleBulkAction("enable")}
                  disabled={Boolean(bulkOperatingAction) || updatingProxy || loggingInKami || Boolean(isPlannedProvider)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50 text-emerald-600 dark:text-emerald-400 hover:bg-emerald-500/10"
                  title="将选中的账号批量恢复为在线活跃状态"
                >
                  <Play size={12} className={bulkOperatingAction === "enable" ? "animate-spin" : ""} />
                  <span>{bulkOperatingAction === "enable" ? "启用中..." : "批量启用"}</span>
                </button>

                {/* 批量停用 */}
                <button
                  type="button"
                  onClick={() => handleBulkAction("disable")}
                  disabled={Boolean(bulkOperatingAction) || updatingProxy || loggingInKami || Boolean(isPlannedProvider)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50 text-amber-600 dark:text-amber-400 hover:bg-amber-500/10"
                  title="将选中的账号批量停用，暂停调度"
                >
                  <Pause size={12} className={bulkOperatingAction === "disable" ? "animate-spin" : ""} />
                  <span>{bulkOperatingAction === "disable" ? "停用中..." : "批量停用"}</span>
                </button>

                {/* 更多批量编辑中心 */}
                <button
                  type="button"
                  onClick={() => {
                    setBulkEditTab("state");
                    setShowBulkEdit(true);
                  }}
                  disabled={Boolean(bulkOperatingAction) || updatingProxy || loggingInKami || Boolean(isPlannedProvider)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
                >
                  <SlidersHorizontal size={12} />
                  <span>批量编辑...</span>
                </button>

                {/* 卡密批量登录（若支持） */}
                {selectedAccountsList.some((acc) => acc.has_kami_credentials) && (
                  <button
                    type="button"
                    onClick={handleLoginSelectedKami}
                    disabled={
                      loggingInKami ||
                      updatingProxy ||
                      Boolean(bulkOperatingAction) ||
                      proxyUnavailable ||
                      Boolean(isPlannedProvider) ||
                      selectedCount === 0
                    }
                    className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
                  >
                    <LogIn size={13} />
                    <span>
                      {loggingInKami
                        ? "提交中..."
                        : loginTaskActive
                          ? "追加到重登队列"
                          : "批量重登"}
                    </span>
                  </button>
                )}

                {/* 批量永久移除（危险操作） */}
                <button
                  type="button"
                  onClick={() => setShowBulkDeleteConfirm(true)}
                  disabled={Boolean(bulkOperatingAction) || updatingProxy || loggingInKami || Boolean(isPlannedProvider)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400 hover:bg-red-500/20 font-medium cursor-pointer disabled:opacity-50 transition-colors"
                  title="彻底从号池中移除选中的账号"
                >
                  <Trash2 size={12} className={bulkOperatingAction === "delete" ? "animate-spin" : ""} />
                  <span>批量移除</span>
                </button>
              </div>
            </div>
          )}

          {/* Linear / Supabase Style Precision Account Table */}
          <div className="p-card rounded-2xl overflow-hidden">
            <div className="overflow-x-auto">
              <table className="w-full text-left border-collapse text-xs">
                <thead>
                  <tr
                    className="border-b z-border z-text-muted"
                    style={{ background: "var(--bg-input)" }}
                  >
                    <th className="py-3 px-2 w-9 text-center">
                      <input
                        type="checkbox"
                        checked={allVisibleSelected}
                        onChange={toggleVisibleSelection}
                        disabled={filteredAccounts.length === 0}
                        aria-label="全量选择当前筛选账号"
                      />
                    </th>
                    <th className="py-3 px-4 font-medium">账号邮箱 / 身份</th>
                    <th className="py-3 px-3 font-medium">分级健康状态</th>
                    <th className="py-3 px-3 font-medium">粘性出口代理</th>
                    <th className="py-3 px-3 font-medium">Token 剩余寿命</th>
                    <th className="py-3 px-3 font-medium">调用 / 失败</th>
                    <th className="py-3 px-3 font-medium">备注</th>
                    <th className="py-3 px-4 font-medium text-right">
                      快捷操作
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y z-border">
                  {filteredAccounts.map((acc) => {
                    const fullCool = formatRemainingCountdown(
                      acc.cooldown_until,
                      nowMs
                    );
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
                        ? `${formatRelativeTimeAgo(acc.last_action_at, nowMs) ? `${formatRelativeTimeAgo(acc.last_action_at, nowMs)} · ` : ""}${acc.last_action_summary}`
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
                    const isBanned = acc.status === "banned";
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
                    const isWebCookieProvider =
                      activeProvider === "meta_muse" || activeProvider === "gemini";
                    const showPrimaryWebAuth = isWebCookieProvider;
                    const showPrimaryKami =
                      !isWebCookieProvider &&
                      Boolean(acc.has_kami_credentials);
                    const showPrimaryRefresh =
                      !isWebCookieProvider &&
                      !acc.has_kami_credentials &&
                      canRefreshToken;
                    const showPrimaryEditCookie =
                      activeProvider === "grok" &&
                      !acc.has_kami_credentials &&
                      !canRefreshToken &&
                      canEditCookie;

                    const credentialMenuItems: ActionMenuItem[] = [];
                    if (canEditCookie && !showPrimaryEditCookie) {
                      credentialMenuItems.push({
                        key: "edit_cookie",
                        label: "编辑 Cookie",
                        icon: <Pencil size={12} />,
                        onClick: () => handleOpenEditCookie(acc),
                        title: "查看并手动编辑该账号的 Cookie 凭据",
                      });
                    }
                    if (activeProvider === "meta_muse") {
                      const openingWeb =
                        actionLoadingKey === `${acc.id}:open_web`;
                      const syncingProfile =
                        actionLoadingKey === `${acc.id}:sync_profile`;
                      const syncingChrome =
                        actionLoadingKey === `${acc.id}:sync_chrome`;
                      credentialMenuItems.push(
                        {
                          key: "muse_chat",
                          label: "Muse 对话调优",
                          icon: <MessageSquare size={12} />,
                          onClick: () => setMuseChatAccount(acc),
                          title: "拉取该账号的 Muse Chat 历史消息并多轮发送提示词调整视频生成",
                        },
                        {
                          key: "open_web",
                          label: openingWeb ? "正在打开..." : "打开网页",
                          icon: <ExternalLink size={12} />,
                          disabled: openingWeb,
                          loading: openingWeb,
                          onClick: () => handleAction(acc, "open_web"),
                          title: "使用该账号现有 Cookie 与绑定代理在 Chrome 中打开 muse.ai",
                        },
                        {
                          key: "sync_profile",
                          label: syncingProfile ? "同步资料中..." : "同步资料",
                          icon: <RefreshCw size={12} />,
                          disabled: syncingProfile,
                          loading: syncingProfile,
                          onClick: () => handleAction(acc, "sync_profile"),
                          title: "使用当前 Cookie 无头同步该账号的昵称/邮箱/UID",
                        },
                        {
                          key: "sync_chrome",
                          label: syncingChrome ? "从本机同步中..." : "从本机同步",
                          icon: <Sparkles size={12} />,
                          disabled: syncingChrome,
                          loading: syncingChrome,
                          onClick: () => handleAction(acc, "sync_chrome"),
                          title: "从本机已登录 Chrome 自动提取并同步更新凭据",
                        }
                      );
                    }
                    if (activeProvider === "gemini") {
                      const openingWeb = actionLoadingKey === `${acc.id}:open_web`;
                      const openingFlow = actionLoadingKey === `${acc.id}:open_flow`;
                      const syncingProfile = actionLoadingKey === `${acc.id}:sync_profile`;
                      const syncingChrome = actionLoadingKey === `${acc.id}:sync_chrome`;
                      credentialMenuItems.push(
                        {
                          key: "auth_info",
                          label: "认证信息详情",
                          icon: <ShieldCheck size={12} />,
                          onClick: () => handleOpenAuthInfo(acc),
                          title: "查看脱敏凭据体检、Flow/Profile 状态，或按需显露与复制 Cookie",
                        },
                        {
                          key: "open_web",
                          label: openingWeb ? "正在打开..." : "打开 Gemini 网页",
                          icon: <ExternalLink size={12} />,
                          disabled: openingWeb,
                          loading: openingWeb,
                          onClick: () => handleAction(acc, "open_web"),
                          title: "使用持久化 Chrome Profile 与粘性代理打开 gemini.google.com",
                        },
                        {
                          key: "open_flow",
                          label: openingFlow ? "正在打开..." : "打开 Labs Flow",
                          icon: <ExternalLink size={12} />,
                          disabled: openingFlow,
                          loading: openingFlow,
                          onClick: () => handleAction(acc, "open_flow"),
                          title: "使用持久化 Chrome Profile 打开 labs.google/fx/tools/flow",
                        },
                        {
                          key: "sync_profile",
                          label: syncingProfile ? "同步中..." : "同步资料与 Flow",
                          icon: <RefreshCw size={12} />,
                          disabled: syncingProfile,
                          loading: syncingProfile,
                          onClick: () => handleAction(acc, "sync_profile"),
                          title: "校验 Gemini Tier / Flow 权限并轮换 __Secure-1PSIDTS",
                        },
                        {
                          key: "sync_chrome",
                          label: syncingChrome ? "从调试端口同步..." : "从本机同步",
                          icon: <Sparkles size={12} />,
                          disabled: syncingChrome,
                          loading: syncingChrome,
                          onClick: () => handleAction(acc, "sync_chrome"),
                          title: "连接本机 Chrome 调试端口 (127.0.0.1:9222) 同步最新 Google Cookie",
                        }
                      );
                    }
                    if (
                      !isWebCookieProvider &&
                      acc.has_kami_credentials &&
                      acc.has_totp_secret
                    ) {
                      const loadingTotp =
                        actionLoadingKey === `${acc.id}:totp`;
                      credentialMenuItems.push({
                        key: "totp",
                        label: loadingTotp ? "获取 2FA 中..." : "2FA 动态码",
                        icon: <KeyRound size={12} />,
                        disabled: loadingTotp,
                        loading: loadingTotp,
                        onClick: () => handleAction(acc, "totp"),
                        title: "获取实时 6 位 2FA 动态码",
                      });
                    }
                    if (canRefreshToken && !showPrimaryRefresh) {
                      credentialMenuItems.push({
                        key: "refresh",
                        label: isRefreshing ? "续期中..." : "续期",
                        icon: <RefreshCw size={12} />,
                        disabled: isRefreshing || isLogging,
                        loading: isRefreshing,
                        onClick: () => handleAction(acc, "refresh"),
                        title: "立即刷新会话或 Token 有效期",
                      });
                    }

                    const lifecycleMenuItems: ActionMenuItem[] = [];
                    const togglingDisable =
                      actionLoadingKey === `${acc.id}:enable` ||
                      actionLoadingKey === `${acc.id}:disable`;
                    lifecycleMenuItems.push({
                      key: acc.status === "disabled" ? "enable" : "disable",
                      label: acc.status === "disabled" ? "启用" : "停用",
                      icon:
                        acc.status === "disabled" ? (
                          <Play size={12} />
                        ) : (
                          <Pause size={12} />
                        ),
                      disabled: togglingDisable,
                      loading: togglingDisable,
                      onClick: () =>
                        handleAction(
                          acc,
                          acc.status === "disabled" ? "enable" : "disable"
                        ),
                      title:
                        acc.status === "disabled"
                          ? "恢复该账号参与调度"
                          : "停用该账号，暂停调度",
                    });
                    if (acc.status === "active" || acc.status === "standby") {
                      const togglingStandby =
                        actionLoadingKey === `${acc.id}:standby` ||
                        actionLoadingKey === `${acc.id}:activate`;
                      lifecycleMenuItems.push({
                        key: acc.status === "standby" ? "activate" : "standby",
                        label: acc.status === "standby" ? "激活" : "待命",
                        icon:
                          acc.status === "standby" ? (
                            <Play size={12} />
                          ) : (
                            <Clock size={12} />
                          ),
                        disabled: togglingStandby,
                        loading: togglingStandby,
                        onClick: () =>
                          handleAction(
                            acc,
                            acc.status === "standby" ? "activate" : "standby"
                          ),
                        title: "待命账号不参与调度、续期与连接占用",
                      });
                    }

                    const menuSections: ActionMenuSection[] = [
                      { key: "credentials", items: credentialMenuItems },
                      { key: "lifecycle", items: lifecycleMenuItems },
                      {
                        key: "danger",
                        items: [
                          {
                            key: "delete",
                            label: "移除",
                            icon: <Trash2 size={12} />,
                            danger: true,
                            onClick: () => setDeleteTarget(acc),
                            title: "从号池移除该账号",
                          },
                        ],
                      },
                    ];

                    const isMenuBusy = menuSections.some((section) =>
                      section.items.some((item) => item.loading)
                    );
                    const ttlBar = getTtlBar(acc.remaining_days);
                    const geminiMeta: GeminiProfileMeta | null =
                      activeProvider === "gemini"
                        ? parseGeminiProfileMeta(acc.profile_meta)
                        : null;
                    const primaryIdentity =
                      isWebCookieProvider &&
                      isPlaceholderWebEmail(acc.email) &&
                      acc.account_name
                        ? acc.account_name
                        : acc.email || acc.chatgpt_account_id || acc.id;
                    const subMeta = [
                      acc.account_name && acc.account_name !== primaryIdentity
                        ? acc.account_name
                        : "",
                      acc.external_user_id ? `UID ${acc.external_user_id}` : "",
                      acc.token_preview || "",
                      acc.tls_profile ? `TLS ${acc.tls_profile}` : "",
                    ]
                      .filter(Boolean)
                      .join(" · ");

                    return (
                      <tr
                        key={acc.id}
                        className={`z-row-hover group ${
                          isBanned
                            ? "opacity-60 bg-zinc-500/5 text-zinc-400 dark:text-zinc-500"
                            : ""
                        }`}
                      >
                        <td className="py-3 px-2 text-center">
                          <input
                            type="checkbox"
                            aria-label={`选择 ${acc.email || acc.id} 进行重新登录`}
                            checked={selectedAccountIds.has(acc.id)}
                            disabled={loggingInKami || updatingProxy}
                            onChange={() => toggleAccountSelection(acc.id)}
                          />
                        </td>
                        <td className="py-3 px-4">
                          <div className="flex items-center gap-2.5">
                            <div
                              className="w-7 h-7 rounded-full flex items-center justify-center font-mono-num font-semibold shrink-0"
                              style={{
                                background: "var(--bg-muted)",
                                border: "1px solid var(--hairline)",
                                opacity: isBanned ? 0.6 : 1,
                              }}
                            >
                              {getAvatarInitial(acc)}
                            </div>
                            <div className="min-w-0">
                              <div className="flex items-center gap-1.5">
                                <span
                                  className={`font-mono-num font-medium truncate max-w-[230px] ${
                                    isBanned
                                      ? "text-zinc-400 dark:text-zinc-500"
                                      : ""
                                  }`}
                                >
                                  {primaryIdentity}
                                </span>
                                <span className="px-1.5 py-0.25 rounded-md border z-border z-muted font-mono-num uppercase text-[11px]">
                                  {acc.type}
                                </span>
                                {activeProvider === "gemini" && acc.plan_type && (
                                  <span className="px-1.5 py-0.25 rounded-md border border-blue-500/30 bg-blue-500/10 text-blue-600 dark:text-blue-400 font-mono-num text-[11px]">
                                    {acc.plan_type}
                                  </span>
                                )}
                                <button
                                  type="button"
                                  onClick={() =>
                                    handleCopyText(
                                      acc.id,
                                      primaryIdentity
                                    )
                                  }
                                  className="p-0.5 rounded z-text-muted hover-reveal cursor-pointer"
                                  title="复制账号标识"
                                >
                                  {copiedId === acc.id ? (
                                    <Check size={12} />
                                  ) : (
                                    <Copy size={12} />
                                  )}
                                </button>
                              </div>
                              {subMeta && (
                                <div className="font-mono-num z-text-muted mt-0.5 truncate max-w-[260px]">
                                  {subMeta}
                                </div>
                              )}
                              {geminiMeta && (
                                <div className="flex flex-wrap items-center gap-1 mt-1">
                                  <span
                                    className={`px-1.5 py-0.25 rounded text-[10px] font-mono-num border ${
                                      geminiMeta.has_1psid
                                        ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
                                        : "border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400"
                                    }`}
                                    title="__Secure-1PSID 状态"
                                  >
                                    {geminiMeta.has_1psid ? "1PSID ✓" : "缺 1PSID"}
                                  </span>
                                  <span
                                    className={`px-1.5 py-0.25 rounded text-[10px] font-mono-num border ${
                                      geminiMeta.snlm0e_ready
                                        ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
                                        : "border-zinc-500/20 z-muted z-text-muted"
                                    }`}
                                    title="SNlM0e 会话令牌就绪状态"
                                  >
                                    {geminiMeta.snlm0e_ready ? "SNlM0e ✓" : "SNlM0e 待测"}
                                  </span>
                                  {geminiMeta.flow_access && (
                                    <span
                                      className="px-1.5 py-0.25 rounded text-[10px] font-mono-num border border-purple-500/30 bg-purple-500/10 text-purple-600 dark:text-purple-400"
                                      title="Labs Flow / Veo 已开通"
                                    >
                                      Flow ✓{geminiMeta.flow_credits ? ` (${geminiMeta.flow_credits})` : ""}
                                    </span>
                                  )}
                                  {geminiMeta.profile_dir_exists && (
                                    <span
                                      className="px-1.5 py-0.25 rounded text-[10px] font-mono-num border border-cyan-500/30 bg-cyan-500/10 text-cyan-600 dark:text-cyan-400"
                                      title={geminiMeta.profile_dir || "本地持久化 Profile 已就绪"}
                                    >
                                      Profile 就绪
                                    </span>
                                  )}
                                </div>
                              )}
                            </div>
                          </div>
                        </td>

                        <td className="py-3 px-3">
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
                            <div className="font-mono-num z-text-muted mt-1">
                              {fullCool ? `全局恢复 ${fullCool} ` : ""}
                              {imgCool ? `生图恢复 ${imgCool} ` : ""}
                              {renewCool ? `重登退避 ${renewCool}` : ""}
                            </div>
                          )}
                          {lastSummary && (
                            <div
                              className="mt-1 max-w-[240px] truncate"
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
                          {showErrTip && (
                            <div
                              className="mt-1 max-w-[240px] truncate"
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

                        <td className="py-3 px-3 font-mono-num z-text-sec max-w-[180px] truncate">
                          {acc.proxy || "直连出口"}
                        </td>

                        <td className="py-3 px-3">
                          {isWebCookieProvider ? (
                            <div className="space-y-0.5">
                              <div className="font-mono-num z-text-sec">
                                {activeProvider === "gemini" ? "持久 Profile" : "Web 会话"}
                              </div>
                              <div className="text-[11px] z-text-muted">
                                {acc.last_checked
                                  ? `${formatRelativeTimeAgo(acc.last_checked, nowMs) || "刚刚"}同步`
                                  : "持久 Cookie"}
                              </div>
                            </div>
                          ) : (
                            <div className="w-24 space-y-1">
                              <div className="font-mono-num">
                                {acc.remaining_days !== undefined
                                  ? `${acc.remaining_days.toFixed(1)} 天`
                                  : "免登会话"}
                              </div>
                              <div className="h-1 w-full rounded-full overflow-hidden z-muted">
                                <div
                                  className="h-full rounded-full"
                                  style={{
                                    width: `${ttlBar.pct}%`,
                                    background: isBanned
                                      ? "var(--text-muted)"
                                      : ttlBar.color,
                                  }}
                                />
                              </div>
                            </div>
                          )}
                        </td>

                        <td className="py-3 px-3 font-mono-num whitespace-nowrap z-text-sec">
                          {acc.total_calls ?? 0} / {acc.failed_calls ?? 0}
                        </td>

                        <td className="py-3 px-3 max-w-[220px]">
                          {editingRemarkId === acc.id ? (
                            <div className="space-y-1 min-w-[170px]">
                              <div className="flex items-center gap-1">
                                <input
                                  type="text"
                                  autoFocus
                                  maxLength={500}
                                  value={editingRemarkValue}
                                  onChange={(e) => setEditingRemarkValue(e.target.value)}
                                  onKeyDown={(e) => {
                                    if (e.key === "Enter") {
                                      e.preventDefault();
                                      void handleSaveRemark(acc);
                                    } else if (e.key === "Escape") {
                                      e.preventDefault();
                                      handleCancelEditRemark();
                                    }
                                  }}
                                  disabled={savingRemarkId === acc.id}
                                  placeholder="输入备注（留空清空）"
                                  className="w-full px-2 py-1 rounded-lg p-input text-xs focus:outline-none"
                                />
                                <button
                                  type="button"
                                  disabled={savingRemarkId === acc.id}
                                  onClick={() => void handleSaveRemark(acc)}
                                  className="p-1 rounded-lg z-primary-btn cursor-pointer disabled:opacity-50 shrink-0"
                                  title="保存备注 (Enter)"
                                >
                                  {savingRemarkId === acc.id ? (
                                    <Loader2 size={11} className="animate-spin" />
                                  ) : (
                                    <Check size={11} />
                                  )}
                                </button>
                                <button
                                  type="button"
                                  disabled={savingRemarkId === acc.id}
                                  onClick={handleCancelEditRemark}
                                  className="p-1 rounded-lg border z-border z-ghost-btn cursor-pointer disabled:opacity-50 shrink-0"
                                  title="取消 (Esc)"
                                >
                                  <X size={11} />
                                </button>
                              </div>
                              {remarkError && (
                                <div className="text-[11px] text-rose-500 truncate" title={remarkError}>
                                  {remarkError}
                                </div>
                              )}
                            </div>
                          ) : (
                            <button
                              type="button"
                              onClick={() => handleOpenEditRemark(acc)}
                              className="group/remark inline-flex items-center gap-1.5 max-w-full text-left cursor-pointer rounded px-1.5 py-0.5 -mx-1.5 hover:bg-zinc-500/10 transition-colors"
                              title={acc.remark ? `${acc.remark}（点击编辑备注）` : "点击添加备注"}
                            >
                              <span
                                className={`truncate max-w-[160px] ${
                                  acc.remark ? "z-text-sec" : "z-text-muted italic"
                                }`}
                              >
                                {acc.remark || "添加备注"}
                              </span>
                              <Pencil
                                size={11}
                                className={`shrink-0 z-text-muted ${
                                  acc.remark ? "opacity-60 group-hover/remark:opacity-100" : "hover-reveal"
                                }`}
                              />
                            </button>
                          )}
                        </td>

                        <td className="py-3 px-4 text-right whitespace-nowrap">
                          <div
                            className={`inline-flex items-center gap-2.5 ${
                              isRowBusy || openMenuAccountId === acc.id
                                ? ""
                                : "hover-reveal"
                            }`}
                          >
                            <button
                              type="button"
                              disabled={isProbing || isLogging}
                              onClick={() => handleAction(acc, "probe")}
                              className="z-text-sec hover:underline cursor-pointer disabled:opacity-60 inline-flex items-center gap-1"
                            >
                              {isProbing && (
                                <Loader2 size={11} className="animate-spin" />
                              )}
                              <span>{isProbing ? "测活中" : "测活"}</span>
                            </button>
                            {activeProvider === "gemini" && (
                              <button
                                type="button"
                                onClick={() => handleOpenAuthInfo(acc)}
                                className="hover:underline cursor-pointer font-medium text-emerald-600 dark:text-emerald-400 inline-flex items-center gap-0.5 text-xs"
                                title="查看认证信息、Cookie 键体检与按需显露/复制"
                              >
                                <ShieldCheck size={11} />
                                <span>认证信息</span>
                              </button>
                            )}
                            {showPrimaryWebAuth && (
                              <button
                                type="button"
                                onClick={() => {
                                  setOauthTargetAccountId(acc.id);
                                  setOauthTargetEmail(acc.email || acc.id);
                                  setOauthAccountName(acc.account_name || "");
                                  setOauthExternalUserId(
                                    acc.external_user_id || ""
                                  );
                                  setOauthProfileMeta(acc.profile_meta || "");
                                  setOauthRemarkInput(acc.remark || "");
                                  setOauthCookieInput("");
                                  setShowOAuthGuide(true);
                                }}
                                className="hover:underline cursor-pointer font-medium text-blue-500 inline-flex items-center gap-0.5 text-xs"
                                title="打开网页授权向导，为该账号录入最新 Cookie"
                              >
                                <KeyRound size={11} />
                                <span>Web授权</span>
                              </button>
                            )}
                            {activeProvider === "meta_muse" && (
                              <button
                                type="button"
                                onClick={() => setMuseChatAccount(acc)}
                                className="hover:underline cursor-pointer font-medium text-emerald-600 dark:text-emerald-400 inline-flex items-center gap-1 text-xs"
                                title="拉取 Muse Chat 历史消息并继续发送指令调整视频生成"
                              >
                                <MessageSquare size={11} />
                                <span>对话调优</span>
                              </button>
                            )}
                            {showPrimaryKami &&
                              (isQueueCancellable ? (
                                <button
                                  type="button"
                                  disabled={
                                    actionLoadingKey === `${acc.id}:cancel`
                                  }
                                  onClick={() =>
                                    handleCancelQueuedAccount(acc)
                                  }
                                  className="hover:underline cursor-pointer disabled:opacity-50 font-medium"
                                  style={{ color: "var(--pill-warn-text)" }}
                                  title="从等待队列移除该账号"
                                >
                                  {actionLoadingKey === `${acc.id}:cancel`
                                    ? "取消中..."
                                    : `取消排队${acc.action_queue_pos ? ` #${acc.action_queue_pos}` : ""}`}
                                </button>
                              ) : (
                                <button
                                  type="button"
                                  disabled={isLogging}
                                  onClick={() => handleAction(acc, "login")}
                                  className="z-text-sec hover:underline cursor-pointer disabled:opacity-75 inline-flex items-center gap-1"
                                  style={
                                    isLogging
                                      ? { color: "var(--pill-info-text)" }
                                      : undefined
                                  }
                                >
                                  {isLogging && (
                                    <Loader2
                                      size={11}
                                      className="animate-spin"
                                    />
                                  )}
                                  <span>
                                    {isLogging
                                      ? acc.action_phase_label
                                        ? `重登 · ${acc.action_phase_label}`
                                        : "重登中..."
                                      : "重登"}
                                  </span>
                                </button>
                              ))}
                            {showPrimaryRefresh && (
                              <button
                                type="button"
                                disabled={isRefreshing || isLogging}
                                onClick={() => handleAction(acc, "refresh")}
                                className="z-text-sec hover:underline cursor-pointer disabled:opacity-60 inline-flex items-center gap-1"
                              >
                                {isRefreshing && (
                                  <Loader2
                                    size={11}
                                    className="animate-spin"
                                  />
                                )}
                                <span>{isRefreshing ? "续期中" : "续期"}</span>
                              </button>
                            )}
                            {showPrimaryEditCookie && (
                              <button
                                type="button"
                                onClick={() => handleOpenEditCookie(acc)}
                                className="hover:underline cursor-pointer font-medium text-emerald-600 dark:text-emerald-400 inline-flex items-center gap-0.5 text-xs"
                                title="查看并手动编辑该账号的 Cookie 凭据"
                              >
                                <Pencil size={11} />
                                <span>编辑 Cookie</span>
                              </button>
                            )}
                            <ActionMenu
                              sections={menuSections}
                              busy={isMenuBusy}
                              ariaLabel={`更多操作 (${primaryIdentity})`}
                              onOpenChange={(isOpen) =>
                                setOpenMenuAccountId((prev) =>
                                  isOpen
                                    ? acc.id
                                    : prev === acc.id
                                      ? null
                                      : prev
                                )
                              }
                            />
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                  {filteredAccounts.length === 0 && (
                    <tr>
                      <td
                        colSpan={8}
                        className="py-10 text-center z-text-muted"
                      >
                        当前号池无匹配账号，可点击右上角「导入卡密 / JSON」添加账号。
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}

      {/* 批量导入弹窗 */}
      {showImport && (
        <div
          className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !importing && setShowImport(false)}
        >
          <div
            className="p-surface z-text rounded-2xl max-w-lg w-full max-h-[90vh] overflow-y-auto p-5 shadow-2xl space-y-4 text-xs"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between pb-3 border-b z-border">
              <div>
                <h3 className="text-sm font-semibold">
                  {activeProvider === "grok"
                    ? "导入 xAI Grok 凭据"
                    : activeProvider === "meta_muse"
                      ? "导入 Meta AI Muse 凭据"
                      : activeProvider === "gemini"
                        ? "导入 Google Gemini & Flow 凭据"
                        : "导入账号到号池"}
                </h3>
                <p className="z-text-muted mt-0.5">
                  {activeProvider === "grok"
                    ? "支持邮箱|密码|2FA 卡密自动提取 SSO，也支持直接导入已有 SSO Cookie。"
                    : activeProvider === "meta_muse"
                      ? "支持批量粘贴 muse.ai 会话 Cookie，或使用 Web 授权向导一键提取。"
                      : activeProvider === "gemini"
                        ? "支持 Cookie-Editor JSON 数组、完整 Cookie 请求头或四段式批量导入，也可用独立持久化浏览器登录。"
                        : "支持 ChatGPT 卡密（email----pwd----totp）、Sub2API JSON、JWT Token 等格式。"}
                </p>
              </div>
              <button
                type="button"
                onClick={() => !importing && setShowImport(false)}
                className="p-1 rounded-lg border z-border z-ghost-btn cursor-pointer"
              >
                <X size={14} />
              </button>
            </div>

            {activeProvider === "meta_muse" || activeProvider === "gemini" ? (
              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <label className="font-medium z-text-sec block">凭据格式</label>
                  <button
                    type="button"
                    onClick={() => {
                      setShowImport(false);
                      setShowOAuthGuide(true);
                    }}
                    className="inline-flex items-center gap-1 text-[11px] text-blue-500 hover:underline cursor-pointer"
                  >
                    <KeyRound size={12} />
                    <span>
                      {activeProvider === "gemini"
                        ? "从本机 Chrome 导入 / Web 授权向导"
                        : "改用 Web 授权向导一键提取"}
                    </span>
                  </button>
                </div>
                <div className="p-2.5 rounded-xl border border-blue-500/20 bg-blue-500/5 text-xs text-blue-600 dark:text-blue-400">
                  {activeProvider === "gemini" ? (
                    <>当前供应商支持 <strong>Cookie-Editor JSON 数组</strong>、完整 <strong>Cookie 请求头</strong> 与四段式批量导入，并自动分配粘性代理。</>
                  ) : (
                    <>当前供应商仅支持 <strong>Cookie 会话凭据</strong>。已为您移除失效的卡密/账密自动登录方式。</>
                  )}
                </div>
              </div>
            ) : (
              <div className="space-y-1.5">
                <label className="font-medium z-text-sec block">凭据格式</label>
                <div className="grid grid-cols-2 sm:grid-cols-3 gap-1.5">
                  {(
                    activeProvider === "grok"
                      ? [
                          { k: "auto", label: "自动识别" },
                          { k: "kami", label: "Grok 卡密" },
                          { k: "cookie", label: "SSO Cookie" },
                        ]
                      : [
                          { k: "kami", label: "卡密账号" },
                          { k: "sub2api_json", label: "Sub2API JSON" },
                          { k: "access_token", label: "Access Token" },
                          { k: "refresh_token", label: "Refresh Token" },
                          { k: "session_token", label: "Session Token" },
                          { k: "free_uuid", label: "NoAuth UUID" },
                        ]
                  ).map((opt) => (
                    <button
                      key={opt.k}
                      type="button"
                      onClick={() => setImportFormat(opt.k)}
                      className={`px-2.5 py-1.5 rounded-xl border text-center cursor-pointer ${
                        importFormat === opt.k
                          ? "z-primary-btn border-transparent font-medium"
                          : "z-border z-surface z-ghost-btn"
                      }`}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>
            )}

            {importFormat === "free_uuid" && (
              <div className="space-y-1.5">
                <label className="font-medium z-text-sec block">
                  自动生成免登设备数量（下方文本留空时生效）
                </label>
                <input
                  type="number"
                  min={1}
                  max={200}
                  value={generateCount}
                  onChange={(e) => setGenerateCount(Number(e.target.value))}
                  className="w-32 px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
              </div>
            )}

            <div className="space-y-1.5">
              <label className="font-medium z-text-sec block">凭据内容</label>
              <span className="z-text-muted">
                {importFormat === "sub2api_json"
                  ? "支持完整 Sub2API 导出 JSON"
                  : importFormat === "free_uuid"
                    ? `已填写 ${importCredentialCount} 行 UUID`
                    : `已填写 ${importCredentialCount} 行凭据`}
              </span>
              <textarea
                rows={7}
                value={importText}
                onChange={(e) => setImportText(e.target.value)}
                placeholder={
                    activeProvider === "grok" && importFormat === "auto"
                      ? GROK_AUTO_PLACEHOLDER
                      : activeProvider === "grok" && importFormat === "kami"
                        ? GROK_KAMI_PLACEHOLDER
                        : activeProvider === "grok" && importFormat === "cookie"
                          ? GROK_COOKIE_PLACEHOLDER
                          : activeProvider === "gemini"
                            ? GEMINI_COOKIE_PLACEHOLDER
                            : IMPORT_PLACEHOLDERS[importFormat] || ""
                  }
                className="w-full p-3 rounded-xl p-code-box font-mono-num resize-y focus:outline-none"
              />
            </div>

            {(importFormat === "kami" || importFormat === "auto") &&
              activeProvider !== "meta_muse" &&
              activeProvider !== "gemini" && (
              <div className="px-3 py-2.5 rounded-lg border z-border z-muted">
                {activeProvider === "grok"
                  ? "自动识别卡密与已有 SSO Cookie；卡密会自动创建无头 SSO 提取任务，Cookie 直接激活。未识别行可在服务端开启 GROK_CREDENTIAL_LLM_ENABLED 后交给低成本 LLM 归一化（会发送原始凭据，默认关闭）；成功格式会脱敏沉淀到数据库，后续同格式离线命中。Linux 服务器需提供 CHROME_PATH 指向的 Chrome/Chromium。"
                  : "导入后可全量选择账号，使用后台批量登录任务；账号按序处理并动态更新状态。"}
              </div>
            )}
            {activeProvider === "grok" && importFormat === "cookie" && (
              <div className="px-3 py-2.5 rounded-lg border z-border z-muted">
                直接导入已有 sso / sso-rw Cookie 会立即激活；后续可在账号行使用「重登」从卡密重新提取。
              </div>
            )}
            {(activeProvider === "meta_muse" || activeProvider === "gemini") && (
              <>
                <div className="space-y-1.5">
                  <label className="font-medium z-text-sec block">
                    默认备注（可选，行内第四段 ----remark 优先级更高）
                  </label>
                  <input
                    type="text"
                    maxLength={500}
                    value={importRemark}
                    onChange={(e) => setImportRemark(e.target.value)}
                    placeholder="例如：主号 / 注册批次 A / 日常短剧测试"
                    className="w-full px-3 py-2 rounded-xl p-input text-xs focus:outline-none"
                  />
                </div>
                <div className="px-3 py-2.5 rounded-lg border border-blue-500/20 bg-blue-500/5 text-xs text-blue-600 dark:text-blue-400">
                  {activeProvider === "gemini" ? (
                    <>支持粘贴 Cookie-Editor JSON 数组、完整 Cookie 头，或使用 4 段式 <code className="px-1 py-0.5 rounded bg-muted font-mono">邮箱----Cookie----代理----备注</code> 批量导入。</>
                  ) : (
                    <>支持直接粘贴 Cookie（如 datr=...; hatch_sess=...），或使用 4 段式 <code className="px-1 py-0.5 rounded bg-muted font-mono">邮箱----Cookie----代理----备注</code> 批量导入。</>
                  )}
                </div>
              </>
            )}

            <div className="flex justify-end gap-2 pt-2 border-t z-border">
              <button
                type="button"
                disabled={importing}
                onClick={() => setShowImport(false)}
                className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn font-medium cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={importing}
                onClick={handleImportSubmit}
                className="px-4 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer"
              >
                {importing ? "正在导入处理..." : "确认导入并持久化"}
              </button>
            </div>
          </div>
        </div>
      )}

      {showBulkEdit && (
        <div
          className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !updatingProxy && !bulkOperatingAction && setShowBulkEdit(false)}
        >
          <div
            className="p-surface z-text rounded-xl max-w-lg w-full max-h-[90vh] overflow-y-auto p-5 shadow-2xl space-y-4 text-xs"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between pb-3 border-b z-border">
              <div>
                <h3 className="text-sm font-semibold flex items-center gap-1.5">
                  <SlidersHorizontal size={15} />
                  <span>批量编辑与管理账号</span>
                </h3>
                <p className="z-text-muted mt-0.5">已选择 {selectedCount} 个账号进行批量操作</p>
              </div>
              <button
                type="button"
                onClick={() => !updatingProxy && !bulkOperatingAction && setShowBulkEdit(false)}
                disabled={updatingProxy || Boolean(bulkOperatingAction)}
                className="p-1 rounded-lg border z-border z-ghost-btn cursor-pointer"
                aria-label="关闭批量编辑"
              >
                <X size={14} />
              </button>
            </div>

            {/* Tab 导航 */}
            <div className="flex border-b z-border gap-4 text-xs font-medium">
              <button
                type="button"
                onClick={() => setBulkEditTab("state")}
                className={`pb-2 -mb-px border-b-2 cursor-pointer transition-colors ${
                  bulkEditTab === "state"
                    ? "border-primary text-primary"
                    : "border-transparent z-text-muted hover:z-text"
                }`}
              >
                状态与健康
              </button>
              <button
                type="button"
                onClick={() => setBulkEditTab("proxy")}
                className={`pb-2 -mb-px border-b-2 cursor-pointer transition-colors ${
                  bulkEditTab === "proxy"
                    ? "border-primary text-primary"
                    : "border-transparent z-text-muted hover:z-text"
                }`}
              >
                出口代理绑定
              </button>
              <button
                type="button"
                onClick={() => setBulkEditTab("danger")}
                className={`pb-2 -mb-px border-b-2 cursor-pointer transition-colors ${
                  bulkEditTab === "danger"
                    ? "border-red-500 text-red-500"
                    : "border-transparent z-text-muted hover:text-red-500"
                }`}
              >
                清理与移除
              </button>
            </div>

            {/* Tab 1: 状态与健康 */}
            {bulkEditTab === "state" && (
              <div className="space-y-3 py-1">
                <div className="grid grid-cols-1 gap-2.5">
                  <div className="flex items-center justify-between p-3 rounded-xl border z-border bg-card">
                    <div>
                      <div className="font-medium flex items-center gap-1.5 text-emerald-600 dark:text-emerald-400">
                        <Play size={13} />
                        <span>批量启用所选账号</span>
                      </div>
                      <p className="z-text-muted text-[11px] mt-0.5">
                        清除冷却与限流标记，恢复选中的 {selectedCount} 个账号为活跃在线状态，参与路由轮询。
                      </p>
                    </div>
                    <button
                      type="button"
                      disabled={Boolean(bulkOperatingAction) || updatingProxy}
                      onClick={() => handleBulkAction("enable")}
                      className="px-3 py-1.5 rounded-lg border border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 hover:bg-emerald-500/20 font-medium cursor-pointer shrink-0 disabled:opacity-50"
                    >
                      {bulkOperatingAction === "enable" ? "启用中..." : "立即启用"}
                    </button>
                  </div>

                  <div className="flex items-center justify-between p-3 rounded-xl border z-border bg-card">
                    <div>
                      <div className="font-medium flex items-center gap-1.5 text-amber-600 dark:text-amber-400">
                        <Pause size={13} />
                        <span>批量停用所选账号</span>
                      </div>
                      <p className="z-text-muted text-[11px] mt-0.5">
                        将所选账号标记为已停用，网关将不再向其分发任何聊天、生图或音频请求。
                      </p>
                    </div>
                    <button
                      type="button"
                      disabled={Boolean(bulkOperatingAction) || updatingProxy}
                      onClick={() => handleBulkAction("disable")}
                      className="px-3 py-1.5 rounded-lg border border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400 hover:bg-amber-500/20 font-medium cursor-pointer shrink-0 disabled:opacity-50"
                    >
                      {bulkOperatingAction === "disable" ? "停用中..." : "立即停用"}
                    </button>
                  </div>

                  <div className="flex items-center justify-between p-3 rounded-xl border z-border bg-card">
                    <div>
                      <div className="font-medium flex items-center gap-1.5 text-blue-600 dark:text-blue-400">
                        <Activity size={13} />
                        <span>批量探测与测活</span>
                      </div>
                      <p className="z-text-muted text-[11px] mt-0.5">
                        向所选账号并发发起上游健康检测，探测连通性并同步可用模型列表。
                      </p>
                    </div>
                    <button
                      type="button"
                      disabled={Boolean(bulkOperatingAction) || updatingProxy}
                      onClick={() => handleBulkAction("probe")}
                      className="px-3 py-1.5 rounded-lg border border-blue-500/30 bg-blue-500/10 text-blue-600 dark:text-blue-400 hover:bg-blue-500/20 font-medium cursor-pointer shrink-0 disabled:opacity-50"
                    >
                      {bulkOperatingAction === "probe" ? "测活中..." : "开始测活"}
                    </button>
                  </div>
                </div>
              </div>
            )}

            {/* Tab 2: 网络与代理 */}
            {bulkEditTab === "proxy" && (
              <div className="space-y-3 py-1">
                <div className="space-y-1.5">
                  <label className="font-medium z-text-sec block" htmlFor="bulk-proxy">
                    选择出口代理节点
                  </label>
                  <select
                    id="bulk-proxy"
                    value={bulkProxyUrl}
                    onChange={(e) => setBulkProxyUrl(e.target.value)}
                    disabled={updatingProxy || Boolean(bulkOperatingAction)}
                    className="w-full px-3 py-2 rounded-lg p-input"
                  >
                    {proxyNodes.length === 0 ? (
                      <option value="">直连出口（未配置代理）</option>
                    ) : (
                      <option value="" disabled>选择健康代理</option>
                    )}
                    {proxyNodes.map((node, index) => (
                      <option key={node.url} value={node.url} disabled={node.status !== "active"}>
                        {proxyOptionLabel(node, index)}
                      </option>
                    ))}
                  </select>
                  <p className="z-text-muted text-[11px]">
                    新代理将立即应用到所选 {selectedCount} 个账号并重建底层客户端；服务重启后会按代理池重新初始化绑定。
                  </p>
                </div>

                {proxyNodes.length > 0 && !proxyNodes.some((node) => node.status === "active") && (
                  <p className="text-amber-700 dark:text-amber-400 text-xs">
                    当前没有健康代理节点，请先到代理管理页测活或更新代理池。
                  </p>
                )}

                <div className="flex justify-end pt-2">
                  <button
                    type="button"
                    disabled={
                      updatingProxy ||
                      Boolean(bulkOperatingAction) ||
                      selectedCount === 0 ||
                      Boolean(isPlannedProvider) ||
                      (proxyNodes.length > 0 && !bulkProxyUrl)
                    }
                    onClick={handleBulkProxyUpdate}
                    className="px-4 py-1.5 rounded-lg z-primary-btn font-medium cursor-pointer disabled:opacity-50"
                  >
                    {updatingProxy ? "正在更新代理..." : "应用代理到所选账号"}
                  </button>
                </div>
              </div>
            )}

            {/* Tab 3: 清理与移除 */}
            {bulkEditTab === "danger" && (
              <div className="space-y-3 py-1">
                <div className="p-3.5 rounded-xl border border-red-500/30 bg-red-500/5 space-y-2.5">
                  <div className="font-semibold text-red-600 dark:text-red-400 flex items-center gap-1.5">
                    <ShieldAlert size={14} />
                    <span>危险操作：彻底移除账号</span>
                  </div>
                  <p className="z-text-muted text-[11px] leading-relaxed">
                    从号池与持久化数据库中永久删除所选的 {selectedCount} 个账号凭据、会话历史与配置。移除后无法撤销，若需重新使用必须重新导入。
                  </p>
                  <button
                    type="button"
                    onClick={() => {
                      setShowBulkEdit(false);
                      setShowBulkDeleteConfirm(true);
                    }}
                    className="px-3.5 py-1.5 rounded-lg bg-red-600 hover:bg-red-700 text-white font-medium cursor-pointer"
                  >
                    前往确认批量移除 ({selectedCount} 个)
                  </button>
                </div>
              </div>
            )}

            <div className="flex justify-end gap-2 pt-3 border-t z-border">
              <button
                type="button"
                disabled={updatingProxy || Boolean(bulkOperatingAction)}
                onClick={() => setShowBulkEdit(false)}
                className="px-3.5 py-1.5 rounded-lg border z-border z-ghost-btn font-medium cursor-pointer"
              >
                关闭
              </button>
            </div>
          </div>
        </div>
      )}

      {/* 批量移除二次确认弹窗 */}
      {showBulkDeleteConfirm && (
        <div
          className="fixed inset-0 z-50 bg-black/60 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !bulkOperatingAction && setShowBulkDeleteConfirm(false)}
        >
          <div
            className="p-surface z-text rounded-2xl max-w-md w-full p-5 shadow-2xl space-y-4 text-xs border border-red-500/30"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center gap-3">
              <div className="w-10 h-10 rounded-full bg-red-500/10 text-red-600 dark:text-red-400 flex items-center justify-center shrink-0 border border-red-500/20">
                <Trash2 size={20} />
              </div>
              <div>
                <h3 className="text-sm font-semibold text-red-600 dark:text-red-400">
                  确认批量永久移除账号
                </h3>
                <p className="z-text-muted text-[11px] mt-0.5">
                  已选择 <span className="font-semibold text-red-500">{selectedCount}</span> 个账号，此操作不可撤销
                </p>
              </div>
            </div>

            <div className="p-3 rounded-xl bg-red-500/5 border border-red-500/15 text-red-700 dark:text-red-300 text-[11px] leading-relaxed">
              您即将从当前号池中永久移除以下选中的账号及其关联凭据，系统将从内存与数据库中彻底清理。
            </div>

            {/* 选中账号预览清单 */}
            <div className="space-y-1.5">
              <div className="font-medium z-text-muted text-[11px]">受影响账号预览：</div>
              <div className="max-h-36 overflow-y-auto rounded-xl border z-border bg-input/40 p-2 divide-y divide-border/40 font-mono text-[11px]">
                {selectedAccountsList.slice(0, 10).map((acc) => (
                  <div key={acc.id} className="py-1 px-1 flex items-center justify-between">
                    <span className="truncate max-w-[240px] text-foreground">{acc.email || acc.id}</span>
                    <span className="text-[10px] text-muted-foreground ml-2 uppercase">{acc.status}</span>
                  </div>
                ))}
                {selectedAccountsList.length > 10 && (
                  <div className="py-1 px-1 text-center text-muted-foreground italic text-[10px]">
                    ...以及其余 {selectedAccountsList.length - 10} 个账号
                  </div>
                )}
              </div>
            </div>

            <div className="flex justify-end gap-2.5 pt-3 border-t z-border">
              <button
                type="button"
                disabled={Boolean(bulkOperatingAction)}
                onClick={() => setShowBulkDeleteConfirm(false)}
                className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn font-medium cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={Boolean(bulkOperatingAction) || selectedCount === 0}
                onClick={() => handleBulkAction("delete")}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-red-600 hover:bg-red-700 text-white font-medium cursor-pointer disabled:opacity-50 transition-colors shadow-sm"
              >
                {bulkOperatingAction === "delete" ? (
                  <>
                    <Loader2 size={13} className="animate-spin" />
                    <span>正在移除...</span>
                  </>
                ) : (
                  <>
                    <Trash2 size={13} />
                    <span>确认移除 ({selectedCount})</span>
                  </>
                )}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* 一键清理封号数据确认弹窗 */}
      {showCleanBannedConfirm && (
        <div
          className="fixed inset-0 z-50 bg-black/60 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !cleaningBanned && setShowCleanBannedConfirm(false)}
        >
          <div
            className="p-surface z-text rounded-2xl max-w-md w-full p-5 shadow-2xl space-y-4 text-xs border border-red-500/30"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center gap-3">
              <div className="w-10 h-10 rounded-full bg-red-500/10 text-red-600 dark:text-red-400 flex items-center justify-center shrink-0 border border-red-500/20">
                <Trash2 size={20} />
              </div>
              <div>
                <h3 className="text-sm font-semibold text-red-600 dark:text-red-400">
                  一键清理封号数据
                </h3>
                <p className="z-text-muted text-[11px] mt-0.5">
                  当前供应商（{activeProvider}）共有{" "}
                  <span className="font-semibold text-red-500">
                    {stats?.banned ?? bannedPreviewAccounts.length}
                  </span>{" "}
                  个已封禁账号，清理后不可撤销
                </p>
              </div>
            </div>

            <div className="p-3 rounded-xl bg-red-500/5 border border-red-500/15 text-red-700 dark:text-red-300 text-[11px] leading-relaxed space-y-1">
              <div>将彻底删除以下关联数据（并通过同步引擎对齐远端库）：</div>
              <ul className="list-disc pl-4 space-y-0.5">
                <li>内存号池与数据库账号表 (pool_account_records)</li>
                <li>账号粘性代理映射 (account_profile_proxies) 与运行态 (account_runtime_states)</li>
                {clearBannedRestrictions && (
                  <li>封禁黑名单记录 (account_restriction_records / banned_accounts.txt)</li>
                )}
              </ul>
            </div>

            <label className="flex items-start gap-2 cursor-pointer select-none px-1">
              <input
                type="checkbox"
                checked={clearBannedRestrictions}
                onChange={(e) => setClearBannedRestrictions(e.target.checked)}
                disabled={cleaningBanned}
                className="mt-0.5"
              />
              <span className="text-[11px] z-text-sec leading-relaxed">
                同步清理封禁黑名单记录（取消勾选则会保留黑名单，以防日后误重新导入同邮箱）
              </span>
            </label>

            <div className="space-y-1.5">
              <div className="font-medium z-text-muted text-[11px]">
                待清理封禁账号预览：
              </div>
              <div className="max-h-36 overflow-y-auto rounded-xl border z-border bg-input/40 p-2 divide-y divide-border/40 font-mono text-[11px]">
                {loadingBannedPreview ? (
                  <div className="py-2 text-center z-text-muted">加载中...</div>
                ) : bannedPreviewAccounts.length === 0 ? (
                  <div className="py-2 text-center z-text-muted">
                    将按数据库 status=banned 扫描清理
                  </div>
                ) : (
                  <>
                    {bannedPreviewAccounts.slice(0, 10).map((acc) => (
                      <div
                        key={acc.id}
                        className="py-1 px-1 flex items-center justify-between gap-2"
                      >
                        <span className="truncate max-w-[240px] text-foreground">
                          {acc.email || acc.id}
                        </span>
                        <span
                          className="text-[10px] text-red-500 truncate max-w-[140px]"
                          title={acc.last_error || "banned"}
                        >
                          {acc.last_error || "banned"}
                        </span>
                      </div>
                    ))}
                    {bannedPreviewAccounts.length > 10 && (
                      <div className="py-1 px-1 text-center text-muted-foreground italic text-[10px]">
                        ...以及其余 {bannedPreviewAccounts.length - 10} 个封禁账号
                      </div>
                    )}
                  </>
                )}
              </div>
            </div>

            <div className="flex justify-end gap-2.5 pt-3 border-t z-border">
              <button
                type="button"
                disabled={cleaningBanned}
                onClick={() => setShowCleanBannedConfirm(false)}
                className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn font-medium cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={cleaningBanned}
                onClick={() => void handleCleanBannedConfirm()}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-red-600 hover:bg-red-700 text-white font-medium cursor-pointer disabled:opacity-50 transition-colors shadow-sm"
              >
                {cleaningBanned ? (
                  <>
                    <Loader2 size={13} className="animate-spin" />
                    <span>清理中...</span>
                  </>
                ) : (
                  <>
                    <Trash2 size={13} />
                    <span>
                      确认清理 ({stats?.banned ?? bannedPreviewAccounts.length})
                    </span>
                  </>
                )}
              </button>
            </div>
          </div>
        </div>
      )}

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

      {/* sub2api 风格的 OAuth2 / 网页授权向导弹窗 */}
      {showOAuthGuide && (
        <div
          className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !oauthSubmitting && setShowOAuthGuide(false)}
        >
          <div
            className="w-full max-w-lg p-card rounded-2xl border z-border shadow-2xl p-6 space-y-4 max-h-[90vh] overflow-y-auto"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between pb-3 border-b z-border">
              <div className="flex items-center gap-2">
                <div className="p-2 bg-blue-500/10 text-blue-500 rounded-lg">
                  <KeyRound size={18} />
                </div>
                <div>
                  <h3 className="font-semibold text-sm z-text">
                    {activeProvider === "gemini"
                      ? "Google Gemini & Flow 持久化授权助手"
                      : "Meta AI Muse Web 授权登录助手"}
                  </h3>
                  <p className="text-xs z-text-muted">
                    {activeProvider === "gemini"
                      ? "为每个账号创建独立持久化 Chrome Profile，自动捕获 HttpOnly Cookie 并支持 Flow Veo"
                      : "向 sub2api 架构对齐：浏览器完成认证，快速回传 Cookie 激活号池"}
                  </p>
                </div>
              </div>
              <button
                type="button"
                onClick={() => !oauthSubmitting && setShowOAuthGuide(false)}
                className="p-1 rounded-lg border z-border z-ghost-btn cursor-pointer"
              >
                <X size={14} />
              </button>
            </div>

            {/* 步骤向导 */}
            <div className="space-y-3 text-xs">
              {activeProvider === "gemini" && (
                <>
                  {/* 最简推荐：1 步一键启动授权浏览器登录（免终端、独立持久化 Profile） */}
                  <div className="p-3.5 rounded-xl border border-blue-500/30 bg-blue-500/8 space-y-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="font-semibold text-blue-700 dark:text-blue-300 flex items-center gap-1.5">
                        <LogIn size={14} />
                        <span>推荐首选（1 步免终端）：启动授权浏览器登录</span>
                      </div>
                      <button
                        type="button"
                        disabled={extractingChrome || browserLoggingIn || launchingDebugChrome}
                        onClick={handleBrowserLoginMuseCookie}
                        className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium cursor-pointer disabled:opacity-60 shrink-0"
                        title="由后端直接弹出带独立持久化 Profile 与粘性代理的 Chrome 窗口，登录后自动捕获完整 Cookie"
                      >
                        {browserLoggingIn ? (
                          <Loader2 size={12} className="animate-spin" />
                        ) : (
                          <LogIn size={12} />
                        )}
                        <span>{browserLoggingIn ? "等待浏览器登录..." : "启动授权浏览器登录"}</span>
                      </button>
                    </div>
                    <p className="z-text-muted leading-relaxed">
                      系统自动为该账号创建独立持久化 <code className="px-1 py-0.5 rounded bg-muted font-mono">user-data-dir</code> 并绑定粘性代理，您在弹出窗口登录 Google 后会自动捕获 <code className="px-1 py-0.5 rounded bg-muted font-mono">__Secure-1PSID</code> 等 HttpOnly Cookie，无需手动敲命令。
                    </p>
                  </div>

                  {/* 备选方式：连接本机 Chrome 远程调试端口提取 */}
                  <div className="p-3.5 rounded-xl border border-emerald-500/25 bg-emerald-500/5 space-y-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="font-semibold text-emerald-700 dark:text-emerald-300 flex items-center gap-1.5">
                        <Sparkles size={13} />
                        <span>备选方式：连接本机 Chrome 调试端口提取（绕过 v20 加密）</span>
                      </div>
                      <button
                        type="button"
                        disabled={loadingChromeProfiles}
                        onClick={() => void loadLocalChromeProfiles()}
                        className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-surface z-ghost-btn text-[11px] cursor-pointer disabled:opacity-50"
                      >
                        <RefreshCw size={11} className={loadingChromeProfiles ? "animate-spin" : ""} />
                        <span>重新扫描 Profile</span>
                      </button>
                    </div>

                    {/* 子区 1：一键拉起调试窗口 & 连接调试端口 */}
                    <div className="p-2.5 rounded-lg border z-border bg-background/70 space-y-2.5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="font-medium z-text flex items-center gap-1.5">
                          <Terminal size={12} className="text-emerald-600 dark:text-emerald-400" />
                          <span>1) 连接本机 Chrome 调试端口提取</span>
                        </div>
                        <button
                          type="button"
                          disabled={launchingDebugChrome || Boolean(extractingCdpKey)}
                          onClick={() => void handleLaunchDebugChrome()}
                          className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg bg-emerald-600/15 border border-emerald-500/40 text-emerald-700 dark:text-emerald-300 hover:bg-emerald-600/25 font-medium cursor-pointer disabled:opacity-50 shrink-0"
                        >
                          {launchingDebugChrome ? (
                            <Loader2 size={12} className="animate-spin" />
                          ) : (
                            <Play size={12} />
                          )}
                          <span>
                            {launchingDebugChrome ? "正在拉起窗口..." : "一键后台拉起调试浏览器"}
                          </span>
                        </button>
                      </div>

                      <p className="text-[11px] z-text-muted leading-relaxed">
                        Chrome 136+ 禁止在默认 <code className="px-1 py-0.5 rounded bg-muted font-mono">User Data</code> 目录直接开启 <code className="px-1 py-0.5 rounded bg-muted font-mono">--remote-debugging-port</code>，需使用独立隔离的 <code className="px-1 py-0.5 rounded bg-muted font-mono">--user-data-dir</code>。点击上方按钮可直接由后端拉起独立调试窗口，在新窗口登录 <code className="px-1 py-0.5 rounded bg-muted font-mono">gemini.google.com</code> 后再点击下方提取。
                      </p>

                      {cdpDebugLaunchNote && (
                        <div className="px-2.5 py-1.5 rounded-lg border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 text-[11px] leading-relaxed">
                          {cdpDebugLaunchNote}
                        </div>
                      )}

                      <div className="flex flex-wrap items-center gap-2">
                        <input
                          type="text"
                          value={chromeDebugUrl}
                          onChange={(e) => setChromeDebugUrl(e.target.value)}
                          placeholder="http://127.0.0.1:9222"
                          className="flex-1 min-w-[180px] px-2.5 py-1.5 rounded-lg p-code-box font-mono-num text-xs focus:outline-none"
                        />
                        <button
                          type="button"
                          disabled={Boolean(extractingCdpKey) || launchingDebugChrome}
                          onClick={() =>
                            void handleExtractGeminiCDP({
                              key: "debug_port",
                              debugUrl: chromeDebugUrl,
                            })
                          }
                          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-emerald-600 hover:bg-emerald-700 text-white font-medium cursor-pointer disabled:opacity-50 shrink-0"
                        >
                          {extractingCdpKey === "debug_port" ? (
                            <Loader2 size={12} className="animate-spin" />
                          ) : (
                            <Sparkles size={12} />
                          )}
                          <span>
                            {extractingCdpKey === "debug_port"
                              ? "正在提取..."
                              : "连接调试端口并入池"}
                          </span>
                        </button>
                      </div>

                      {(chromeLaunchCommand || chromeLaunchPowerShellCommand) && (
                        <div className="border-t z-border pt-2 space-y-1.5">
                          <button
                            type="button"
                            onClick={() => setShowManualDebugCommands((v) => !v)}
                            className="inline-flex items-center gap-1 text-[11px] z-text-sec hover:underline cursor-pointer font-medium"
                          >
                            {showManualDebugCommands ? <ChevronUp size={12} /> : <ChevronDown size={12} />}
                            <span>
                              {showManualDebugCommands
                                ? "收起手动终端启动命令（PowerShell / CMD）"
                                : "展开手动终端启动命令（如无法后台拉起时使用）"}
                            </span>
                          </button>
                          {showManualDebugCommands &&
                            renderChromeDebugCommandBox(
                              "chrome_manual",
                              chromeLaunchCommand,
                              chromeLaunchPowerShellCommand
                            )}
                        </div>
                      )}
                    </div>

                    {/* 子区 2：扫描本机 Chrome/Edge Profiles */}
                    <div className="p-2.5 rounded-lg border z-border bg-background/70 space-y-2">
                      <div className="font-medium z-text">
                        2) 扫描本机 Chrome / Edge Profiles（不解密磁盘 SQLite）
                      </div>
                      <p className="text-[11px] z-text-muted leading-relaxed">
                        注：Windows Chrome 136+ 会拦截默认 <code className="px-1 py-0.5 rounded bg-muted font-mono">User Data</code> 目录的远程调试端口（且运行中会锁定目录）；若当前 Profile 提取失败，请使用上方「启动授权浏览器登录」或「一键后台拉起调试浏览器」。
                      </p>
                      {loadingChromeProfiles ? (
                        <div className="flex items-center gap-1.5 z-text-muted py-1">
                          <Loader2 size={12} className="animate-spin" />
                          <span>正在扫描本机 Local State 配置目录...</span>
                        </div>
                      ) : chromeProfiles.length === 0 ? (
                        <div className="z-text-muted text-[11px]">
                          未在本机默认目录检测到 Chrome / Edge Profile，请使用上方「启动授权浏览器登录」或「一键后台拉起调试浏览器」。
                        </div>
                      ) : (
                        <div className="max-h-40 overflow-y-auto divide-y z-border rounded-lg border z-border">
                          {chromeProfiles.map((prof) => {
                            const rowKey = `prof:${prof.browser}:${prof.profile_dir}`;
                            const busy = extractingCdpKey === rowKey;
                            return (
                              <div
                                key={`${prof.user_data_dir}:${prof.profile_dir}`}
                                className="flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5 text-[11px]"
                              >
                                <div className="min-w-0 flex-1">
                                  <div className="flex items-center gap-1.5 font-medium z-text">
                                    <span className="truncate">
                                      {prof.display_name || prof.profile_dir}
                                    </span>
                                    <span className="px-1.5 py-0.25 rounded border z-border z-muted font-mono-num text-[10px]">
                                      {prof.browser_label} · {prof.profile_dir}
                                    </span>
                                    {prof.is_active && (
                                      <span className="px-1 py-0.25 rounded bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 text-[10px]">
                                        最近使用
                                      </span>
                                    )}
                                  </div>
                                  <div className="z-text-muted font-mono-num truncate">
                                    {prof.email || "未记录登录邮箱"}
                                  </div>
                                </div>
                                <button
                                  type="button"
                                  disabled={Boolean(extractingCdpKey)}
                                  onClick={() =>
                                    void handleExtractGeminiCDP({
                                      key: rowKey,
                                      profile: prof,
                                    })
                                  }
                                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 hover:bg-emerald-500/20 font-medium cursor-pointer disabled:opacity-50 shrink-0"
                                >
                                  {busy ? (
                                    <Loader2 size={11} className="animate-spin" />
                                  ) : (
                                    <LogIn size={11} />
                                  )}
                                  <span>{busy ? "提取中..." : "从此 Profile 提取"}</span>
                                </button>
                              </div>
                            );
                          })}
                        </div>
                      )}
                    </div>

                    {cdpExtractError && (
                      <div className="p-2.5 rounded-lg border border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-300 space-y-1.5 text-[11px]">
                        <div className="font-medium">{cdpExtractError.error}</div>
                        {cdpExtractError.hint && (
                          <div className="opacity-90 leading-relaxed">{cdpExtractError.hint}</div>
                        )}
                        {renderChromeDebugCommandBox(
                          "cdp_err",
                          cdpExtractError.launchCommand,
                          cdpExtractError.launchCommandPowerShell
                        )}
                      </div>
                    )}
                  </div>
                </>
              )}

              <div className="p-3 rounded-xl border border-blue-500/20 bg-blue-500/5 space-y-2">
                <div className="flex items-center justify-between font-medium text-blue-600 dark:text-blue-400">
                  <span>步骤 1：打开官方登录页面完成认证</span>
                  <a
                    href={activeProvider === "gemini" ? "https://gemini.google.com/app" : "https://muse.ai/"}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-blue-600 text-white hover:bg-blue-700 transition-colors"
                  >
                    <ExternalLink size={11} />
                    <span>{activeProvider === "gemini" ? "打开 gemini.google.com" : "打开 muse.ai 登录页"}</span>
                  </a>
                </div>
                <p className="z-text-muted">
                  在新打开的标签页中使用您的账号密码正常登录。如遇到滑块人机或邮箱验证码，直接在网页上手动完成即可。
                </p>
              </div>

              <div className="p-3 rounded-xl border z-border bg-muted/30 space-y-2">
                <div className="flex flex-wrap items-center justify-between gap-1.5 font-medium z-text">
                  <span>步骤 2：获取已登录会话 Cookie</span>
                  <div className="flex flex-wrap items-center gap-2.5">
                    {activeProvider === "meta_muse" && (
                      <button
                        type="button"
                        disabled={extractingChrome || browserLoggingIn}
                        onClick={handleExtractLocalChromeCookie}
                        className="inline-flex items-center gap-1 text-[11px] text-emerald-600 dark:text-emerald-400 font-medium hover:underline cursor-pointer disabled:opacity-60"
                        title="直接从本机 Chrome / Edge 数据库解密提取真实的 muse.ai Cookie 并填入下方"
                      >
                        {extractingChrome ? (
                          <Loader2 size={11} className="animate-spin" />
                        ) : (
                          <Sparkles size={11} />
                        )}
                        <span>{extractingChrome ? "正在读取..." : "从本机 Chrome 一键提取"}</span>
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={extractingChrome || browserLoggingIn}
                      onClick={handleBrowserLoginMuseCookie}
                      className="inline-flex items-center gap-1 text-[11px] text-primary font-medium hover:underline cursor-pointer disabled:opacity-60"
                      title="弹出受控浏览器窗口登录 muse.ai，登录完成后自动捕获完整真实 Cookie（含 HttpOnly）"
                    >
                      {browserLoggingIn ? (
                        <Loader2 size={11} className="animate-spin" />
                      ) : (
                        <LogIn size={11} />
                      )}
                      <span>{browserLoggingIn ? "等待浏览器登录..." : "启动授权浏览器登录"}</span>
                    </button>
                  </div>
                </div>
                <p className="z-text-muted">
                  {activeProvider === "gemini" ? (
                    <>
                      <strong className="z-text">推荐使用「启动授权浏览器登录」</strong>：系统会为该账号分配独立粘性代理与持久化 <code className="px-1 py-0.5 rounded bg-muted font-mono">user-data-dir</code>，自动捕获 <code className="px-1 py-0.5 rounded bg-muted font-mono">__Secure-1PSID</code>、<code className="px-1 py-0.5 rounded bg-muted font-mono">__Secure-1PSIDTS</code> 等 HttpOnly Cookie，重启免重登并支持 <code className="px-1 py-0.5 rounded bg-muted font-mono">labs.google/fx</code> reCAPTCHA。也可直接粘贴 Cookie-Editor 导出的 JSON 数组或 Header String。
                    </>
                  ) : (
                    <>
                      <strong className="z-text">请勿在 Console 执行 document.cookie</strong>（核心鉴权字段 <code className="px-1 py-0.5 rounded bg-muted font-mono">hatch_sess</code>、<code className="px-1 py-0.5 rounded bg-muted font-mono">hatch_gw</code> 受 <code className="px-1 py-0.5 rounded bg-muted font-mono">HttpOnly</code> 保护，JS 无法读取）。推荐使用「启动授权浏览器登录」自动捕获完整 Cookie；若手动获取，请在 <code className="px-1 py-0.5 rounded bg-muted font-mono">F12 → Network</code> 筛选 <code className="px-1 py-0.5 rounded bg-muted font-mono">Fetch/XHR</code> 或 <code className="px-1 py-0.5 rounded bg-muted font-mono">Doc</code>，刷新后点击任意 <code className="px-1 py-0.5 rounded bg-muted font-mono">muse.ai</code> 请求并复制 Request Headers 中的 <code className="px-1 py-0.5 rounded bg-muted font-mono">Cookie:</code> 整行值（或用 Cookie-Editor 插件 Export → Header String，完整长度约 7,000~8,000 字符）。
                    </>
                  )}
                </p>
              </div>

              {/* 目标账号与识别信息 */}
              <div className="space-y-1.5">
                <label className="font-medium z-text-sec block">
                  目标账号邮箱 / 身份标识
                </label>
                <input
                  type="text"
                  value={oauthTargetEmail}
                  onChange={(e) => setOauthTargetEmail(e.target.value)}
                  placeholder="例如：amyreed374923@outlook.com（留空则自动建新凭据）"
                  className="w-full px-3 py-2 rounded-xl p-code-box font-mono-num text-xs focus:outline-none"
                />
                {(oauthAccountName || oauthExternalUserId) && (
                  <div className="flex flex-wrap items-center gap-2 text-[11px] text-emerald-600 dark:text-emerald-400">
                    {oauthAccountName && <span>识别昵称：{oauthAccountName}</span>}
                    {oauthExternalUserId && (
                      <span className="font-mono-num">UID：{oauthExternalUserId}</span>
                    )}
                  </div>
                )}
              </div>

              {/* 账号备注（可选） */}
              <div className="space-y-1.5">
                <label className="font-medium z-text-sec block">
                  账号备注（可选）
                </label>
                <input
                  type="text"
                  maxLength={500}
                  value={oauthRemarkInput}
                  onChange={(e) => setOauthRemarkInput(e.target.value)}
                  placeholder="例如：Google 主号 / 备用测试号 / 注册日期"
                  className="w-full px-3 py-2 rounded-xl p-input text-xs focus:outline-none"
                />
              </div>

              {/* Cookie 粘贴框 */}
              <div className="space-y-1.5">
                <label className="font-medium z-text-sec block">
                  粘贴会话 Cookie 内容
                </label>
                <textarea
                  rows={4}
                  value={oauthCookieInput}
                  onChange={(e) => setOauthCookieInput(e.target.value)}
                  placeholder={
                    activeProvider === "gemini"
                      ? "粘贴 Cookie-Editor JSON 数组或完整 Cookie，例如：__Secure-1PSID=...; __Secure-1PSIDTS=...; SID=...; SAPISID=...;"
                      : "粘贴包含 hatch_sess 的完整 Cookie（约 7,000~8,000 字符），例如：hatch_sess=...; hatch_gw=...; hatch_vml=...; __Host-hatch_one_tap=...;"
                  }
                  className="w-full p-2.5 rounded-xl p-code-box font-mono-num text-xs resize-y focus:outline-none"
                />
              </div>
            </div>

            <div className="flex items-center justify-end gap-2 pt-2 border-t z-border">
              <button
                type="button"
                onClick={() => setShowOAuthGuide(false)}
                disabled={oauthSubmitting}
                className="px-3.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn text-xs cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                onClick={handleOAuthSubmit}
                disabled={oauthSubmitting || !oauthCookieInput.trim()}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl z-primary-btn text-xs font-medium cursor-pointer disabled:opacity-50"
              >
                {oauthSubmitting ? (
                  <>
                    <Loader2 size={12} className="animate-spin" />
                    <span>正在验真并保存...</span>
                  </>
                ) : (
                  <>
                    <Check size={12} />
                    <span>确认授权并激活</span>
                  </>
                )}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* 手动编辑 Cookie 弹窗 */}
      {editingCookieAccount && (
        <div
          className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !savingEditCookie && setEditingCookieAccount(null)}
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
                  账号：{editingCookieAccount.email || editingCookieAccount.id}
                </p>
              </div>
              <button
                type="button"
                onClick={() => !savingEditCookie && setEditingCookieAccount(null)}
                className="p-1.5 rounded-lg z-ghost-btn cursor-pointer"
                aria-label="关闭"
              >
                <X size={14} />
              </button>
            </div>

            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <label className="font-medium z-text-sec">
                  完整 Cookie 字符串
                </label>
                <div className="flex items-center gap-2 text-[11px]">
                  <span className="font-mono-num z-text-muted">
                    长度：{editCookieValue.trim().length} 字符
                  </span>
                  {activeProvider === "meta_muse" && (
                    <span
                      className={`px-1.5 py-0.5 rounded font-medium ${
                        editCookieValue.includes("hatch_sess=")
                          ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                          : "bg-amber-500/15 text-amber-600 dark:text-amber-400"
                      }`}
                    >
                      {editCookieValue.includes("hatch_sess=")
                        ? "已包含 hatch_sess"
                        : "缺少 hatch_sess"}
                    </span>
                  )}
                  {activeProvider === "gemini" && (
                    <span
                      className={`px-1.5 py-0.5 rounded font-medium ${
                        editCookieValue.includes("__Secure-1PSID=") ||
                        (editCookieValue.includes("SID=") && editCookieValue.includes("SAPISID=")) ||
                        editCookieValue.includes("next-auth.session-token=") ||
                        editCookieValue.trim().startsWith("[") ||
                        editCookieValue.trim().startsWith("{")
                          ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                          : "bg-amber-500/15 text-amber-600 dark:text-amber-400"
                      }`}
                    >
                      {editCookieValue.includes("__Secure-1PSID=") ||
                      (editCookieValue.includes("SID=") && editCookieValue.includes("SAPISID=")) ||
                      editCookieValue.includes("next-auth.session-token=") ||
                      editCookieValue.trim().startsWith("[") ||
                      editCookieValue.trim().startsWith("{")
                        ? "已包含 Google 凭据"
                        : "缺少核心 Google Cookie"}
                    </span>
                  )}
                  {activeProvider === "grok" && (
                    <span
                      className={`px-1.5 py-0.5 rounded font-medium ${
                        editCookieValue.includes("sso=") || editCookieValue.includes("sso-rw=") || editCookieValue.trim().startsWith("eyJ")
                          ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                          : "bg-amber-500/15 text-amber-600 dark:text-amber-400"
                      }`}
                    >
                      {editCookieValue.includes("sso=") || editCookieValue.includes("sso-rw=") || editCookieValue.trim().startsWith("eyJ")
                        ? "已包含 SSO 凭据"
                        : "缺少 sso 字段"}
                    </span>
                  )}
                </div>
              </div>
              {loadingEditCookie ? (
                <div className="flex items-center justify-center py-10 z-text-muted gap-2">
                  <Loader2 size={14} className="animate-spin" />
                  <span>正在加载当前 Cookie...</span>
                </div>
              ) : (
                <textarea
                  rows={7}
                  value={editCookieValue}
                  onChange={(e) => setEditCookieValue(e.target.value)}
                  placeholder={
                    activeProvider === "grok"
                      ? "粘贴从浏览器 grok.com 提取的完整 Cookie（例如：sso=eyJ...; sso-rw=eyJ...）或单独的 JWT Token"
                      : activeProvider === "gemini"
                        ? "粘贴 Cookie-Editor JSON 数组或完整 Google Cookie（例如：__Secure-1PSID=...; __Secure-1PSIDTS=...; SID=...; SAPISID=...;）"
                        : "粘贴或修改完整的 Cookie 字符串（例如：hatch_sess=...; hatch_gw=...;）"
                  }
                  className="w-full p-2.5 rounded-xl p-code-box font-mono-num text-xs resize-y focus:outline-none"
                />
              )}
              <p className="text-[11px] z-text-muted">
                保存后会立即更新该账号凭据并将其状态重置为 <code className="px-1 py-0.5 rounded bg-muted font-mono">active</code>。
              </p>
            </div>

            <div className="flex items-center justify-end gap-2 pt-2 border-t z-border">
              <button
                type="button"
                onClick={() => setEditingCookieAccount(null)}
                disabled={savingEditCookie}
                className="px-3.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn text-xs cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                onClick={handleSaveEditCookie}
                disabled={savingEditCookie || loadingEditCookie || !editCookieValue.trim()}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl z-primary-btn text-xs font-medium cursor-pointer disabled:opacity-50"
              >
                {savingEditCookie ? (
                  <>
                    <Loader2 size={12} className="animate-spin" />
                    <span>保存中...</span>
                  </>
                ) : (
                  <>
                    <Check size={12} />
                    <span>保存并激活</span>
                  </>
                )}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Gemini 已登录账号认证信息详情弹窗（默认脱敏，点击显露/复制才按需调用 get_cookie） */}
      {authInfoAccount && (() => {
        const liveAuthAcc =
          accounts.find((item) => item.id === authInfoAccount.id) || authInfoAccount;
        const meta = parseGeminiProfileMeta(liveAuthAcc.profile_meta);
        const cookieChecks = [
          { label: "__Secure-1PSID", ok: Boolean(meta?.has_1psid), required: true },
          { label: "__Secure-1PSIDTS", ok: Boolean(meta?.has_1psidts), required: false },
          { label: "__Secure-1PSIDCC", ok: Boolean(meta?.has_1psidcc), required: false },
          { label: "SID", ok: Boolean(meta?.has_sid), required: false },
          { label: "SAPISID", ok: Boolean(meta?.has_sapisid), required: false },
          { label: "labs.google session", ok: Boolean(meta?.has_labs_session), required: false },
        ];
        return (
          <div
            className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
            onClick={() => setAuthInfoAccount(null)}
          >
            <div
              className="p-surface z-text rounded-2xl max-w-2xl w-full max-h-[90vh] overflow-y-auto p-5 shadow-2xl space-y-4 text-xs"
              onClick={(e) => e.stopPropagation()}
            >
              <div className="flex items-start justify-between gap-3 pb-3 border-b z-border">
                <div className="flex items-center gap-2.5 min-w-0">
                  <div className="p-2 rounded-xl bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 shrink-0">
                    <ShieldCheck size={18} />
                  </div>
                  <div className="min-w-0">
                    <h3 className="text-sm font-semibold truncate">
                      Gemini 账号认证信息 · {liveAuthAcc.email || liveAuthAcc.id}
                    </h3>
                    <p className="text-[11px] z-text-muted font-mono-num truncate">
                      ID: {liveAuthAcc.id} · 类型: {liveAuthAcc.type} · 状态: {liveAuthAcc.status}
                    </p>
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => setAuthInfoAccount(null)}
                  className="p-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
                  aria-label="关闭认证信息弹窗"
                >
                  <X size={14} />
                </button>
              </div>

              {/* 基础身份与套餐能力 */}
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                <div className="p-3 rounded-xl border z-border bg-muted/20 space-y-1.5">
                  <div className="font-semibold z-text-sec">账号与订阅状态</div>
                  <div className="flex justify-between gap-2">
                    <span className="z-text-muted">邮箱 / 昵称</span>
                    <span className="font-mono-num text-right truncate">
                      {liveAuthAcc.email || "-"}
                      {liveAuthAcc.account_name ? ` (${liveAuthAcc.account_name})` : ""}
                    </span>
                  </div>
                  <div className="flex justify-between gap-2">
                    <span className="z-text-muted">套餐 Tier / Plan</span>
                    <span className="font-mono-num">
                      {meta?.tier || "free"} · {liveAuthAcc.plan_type || "gemini_free"}
                    </span>
                  </div>
                  <div className="flex justify-between gap-2">
                    <span className="z-text-muted">Labs Flow / Veo</span>
                    <span className={meta?.flow_access ? "text-emerald-600 dark:text-emerald-400 font-medium" : "z-text-muted"}>
                      {meta?.flow_access
                        ? `已开通${meta.flow_credits ? ` · ${meta.flow_credits} credits` : ""}`
                        : "未检测到 Flow 权限"}
                    </span>
                  </div>
                  <div className="flex justify-between gap-2">
                    <span className="z-text-muted">导入来源</span>
                    <span className="font-mono-num">{meta?.source || "manual"}</span>
                  </div>
                </div>

                <div className="p-3 rounded-xl border z-border bg-muted/20 space-y-1.5">
                  <div className="font-semibold z-text-sec">运行态与粘性隔离</div>
                  <div className="flex justify-between gap-2">
                    <span className="z-text-muted">粘性代理 / TLS</span>
                    <span className="font-mono-num truncate max-w-[200px]" title={liveAuthAcc.proxy || "直连"}>
                      {liveAuthAcc.proxy || "直连"} · {meta?.tls_profile || liveAuthAcc.tls_profile || "-"}
                    </span>
                  </div>
                  <div className="flex justify-between gap-2">
                    <span className="z-text-muted">SNlM0e / BL / FSID</span>
                    <span className="font-mono-num">
                      {meta?.snlm0e_ready ? "SNlM0e ✓" : "SNlM0e ✗"} ·{" "}
                      {meta?.bl_present ? "BL ✓" : "BL ✗"} ·{" "}
                      {meta?.fsid_present ? "FSID ✓" : "FSID ✗"}
                    </span>
                  </div>
                  <div className="flex justify-between gap-2">
                    <span className="z-text-muted">PSIDTS 上次轮换</span>
                    <span className="font-mono-num">
                      {meta?.psidts_rotated_at
                        ? formatRelativeTimeAgo(meta.psidts_rotated_at, nowMs) || meta.psidts_rotated_at
                        : "尚未轮换"}
                    </span>
                  </div>
                  <div className="flex justify-between gap-2">
                    <span className="z-text-muted">持久化 Profile 目录</span>
                    <span
                      className={`font-mono-num truncate max-w-[200px] ${
                        meta?.profile_dir_exists
                          ? "text-emerald-600 dark:text-emerald-400"
                          : "z-text-muted"
                      }`}
                      title={meta?.profile_dir || "未创建本地 Profile 目录"}
                    >
                      {meta?.profile_dir_exists ? "磁盘就绪" : "未创建"}
                      {meta?.profile_dir ? ` (${meta.profile_dir})` : ""}
                    </span>
                  </div>
                </div>
              </div>

              {/* 关键 Cookie 键体检矩阵 */}
              <div className="p-3 rounded-xl border z-border space-y-2">
                <div className="flex items-center justify-between">
                  <span className="font-semibold z-text-sec">Google 关键鉴权 Cookie 体检清单</span>
                  <span className="text-[11px] z-text-muted font-mono-num">
                    {cookieChecks.filter((c) => c.ok).length}/{cookieChecks.length} 项就绪
                  </span>
                </div>
                <div className="grid grid-cols-2 sm:grid-cols-3 gap-2">
                  {cookieChecks.map((item) => (
                    <div
                      key={item.label}
                      className={`flex items-center justify-between px-2.5 py-1.5 rounded-lg border font-mono-num text-[11px] ${
                        item.ok
                          ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                          : item.required
                            ? "border-rose-500/30 bg-rose-500/10 text-rose-600 dark:text-rose-400"
                            : "z-border z-muted z-text-muted"
                      }`}
                    >
                      <span className="truncate">{item.label}</span>
                      <span className="shrink-0 ml-1">{item.ok ? "✓" : "✗"}</span>
                    </div>
                  ))}
                </div>
              </div>

              {/* 默认脱敏凭据预览 + 按需显露/复制 */}
              <div className="p-3 rounded-xl border z-border space-y-2.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <div className="font-semibold z-text-sec">凭据预览与按需导出</div>
                    <div className="text-[11px] z-text-muted">
                      默认仅展示脱敏摘要，点击下方按钮才会通过管理员鉴权接口按需拉取明文 Cookie。
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      disabled={loadingAuthSecrets}
                      onClick={() => void handleToggleRevealAuthSecrets()}
                      className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border z-border z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
                    >
                      {loadingAuthSecrets ? (
                        <Loader2 size={12} className="animate-spin" />
                      ) : authSecretsVisible ? (
                        <EyeOff size={12} />
                      ) : (
                        <Eye size={12} />
                      )}
                      <span>{authSecretsVisible ? "隐藏明文" : "显露明文 Cookie"}</span>
                    </button>
                    <button
                      type="button"
                      disabled={loadingAuthSecrets}
                      onClick={() => void handleCopyAuthSecret("header")}
                      className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border z-border z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
                    >
                      {authCopiedKind === "header" ? <Check size={12} /> : <Copy size={12} />}
                      <span>{authCopiedKind === "header" ? "已复制 Header" : "复制 Cookie Header"}</span>
                    </button>
                    <button
                      type="button"
                      disabled={loadingAuthSecrets}
                      onClick={() => void handleCopyAuthSecret("json")}
                      className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-blue-500/30 bg-blue-500/10 text-blue-600 dark:text-blue-400 hover:bg-blue-500/20 font-medium cursor-pointer disabled:opacity-50"
                    >
                      {authCopiedKind === "json" ? <Check size={12} /> : <Copy size={12} />}
                      <span>{authCopiedKind === "json" ? "已复制 JSON" : "复制 Cookie-Editor JSON"}</span>
                    </button>
                  </div>
                </div>

                {authSecretsVisible && revealedAuthSecrets ? (
                  <pre className="p-2.5 rounded-xl p-code-box font-mono-num text-[11px] max-h-40 overflow-auto whitespace-pre-wrap break-all">
                    {revealedAuthSecrets.cookie || "（空 Cookie）"}
                  </pre>
                ) : (
                  <div className="px-3 py-2 rounded-xl p-code-box font-mono-num text-[11px] z-text-muted">
                    脱敏摘要：{liveAuthAcc.token_preview || "（未配置 Cookie）"}
                  </div>
                )}
              </div>

              {/* 快捷联动操作 */}
              <div className="flex flex-wrap items-center justify-between gap-2 pt-2 border-t z-border">
                <div className="flex flex-wrap items-center gap-2">
                  <button
                    type="button"
                    disabled={actionLoadingKey === `${liveAuthAcc.id}:sync_profile`}
                    onClick={() => void handleAction(liveAuthAcc, "sync_profile")}
                    className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer disabled:opacity-50"
                  >
                    <RefreshCw
                      size={12}
                      className={actionLoadingKey === `${liveAuthAcc.id}:sync_profile` ? "animate-spin" : ""}
                    />
                    <span>同步资料与 Flow</span>
                  </button>
                  <button
                    type="button"
                    disabled={actionLoadingKey === `${liveAuthAcc.id}:open_web`}
                    onClick={() => void handleAction(liveAuthAcc, "open_web")}
                    className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer disabled:opacity-50"
                  >
                    <ExternalLink size={12} />
                    <span>打开 Gemini 网页</span>
                  </button>
                  <button
                    type="button"
                    disabled={actionLoadingKey === `${liveAuthAcc.id}:open_flow`}
                    onClick={() => void handleAction(liveAuthAcc, "open_flow")}
                    className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer disabled:opacity-50"
                  >
                    <ExternalLink size={12} />
                    <span>打开 Labs Flow</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      const target = liveAuthAcc;
                      setAuthInfoAccount(null);
                      void handleOpenEditCookie(target);
                    }}
                    className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
                  >
                    <Pencil size={12} />
                    <span>更新 Cookie</span>
                  </button>
                </div>
                <button
                  type="button"
                  onClick={() => setAuthInfoAccount(null)}
                  className="px-3.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer"
                >
                  关闭
                </button>
              </div>
            </div>
          </div>
        );
      })()}

      {/* Grok 本机 Chrome SSO Cookie 提取弹窗 */}
      {showGrokChromeExtract && activeProvider === "grok" && (
        <div
          className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !extractingCdpKey && setShowGrokChromeExtract(false)}
        >
          <div
            className="w-full max-w-lg p-card rounded-2xl border z-border shadow-2xl p-6 space-y-4 max-h-[90vh] overflow-y-auto text-xs"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between pb-3 border-b z-border">
              <div className="flex items-center gap-2">
                <div className="p-2 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 rounded-lg">
                  <Sparkles size={18} />
                </div>
                <div>
                  <h3 className="font-semibold text-sm z-text">
                    从本机 Chrome 提取 Grok SSO Cookie
                  </h3>
                  <p className="text-xs z-text-muted">
                    连接已登录 grok.com 的原生 Chrome 调试端口或配置文件，直接提取 sso / sso-rw 并入池
                  </p>
                </div>
              </div>
              <button
                type="button"
                onClick={() => !extractingCdpKey && setShowGrokChromeExtract(false)}
                className="p-1 rounded-lg border z-border z-ghost-btn cursor-pointer"
              >
                <X size={14} />
              </button>
            </div>

            <div className="space-y-1.5">
              <label className="block font-medium z-text">
                绑定目标账号（可选）
              </label>
              <select
                value={grokExtractTargetId}
                onChange={(e) => setGrokExtractTargetId(e.target.value)}
                className="w-full px-2.5 py-1.5 rounded-lg p-code-box text-xs focus:outline-none"
              >
                <option value="">自动新建 / 按 Cookie 匹配入池</option>
                {accounts.map((acc) => (
                  <option key={acc.id} value={acc.id}>
                    {acc.email || acc.id} ({acc.status})
                  </option>
                ))}
              </select>
            </div>

            <div className="p-3.5 rounded-xl border border-emerald-500/25 bg-emerald-500/5 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="font-semibold text-emerald-700 dark:text-emerald-300 flex items-center gap-1.5">
                  <Terminal size={13} />
                  <span>1) 连接本机 Chrome 调试端口提取</span>
                </div>
                <button
                  type="button"
                  disabled={launchingDebugChrome || Boolean(extractingCdpKey)}
                  onClick={() => void handleLaunchDebugChrome("grok")}
                  className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg bg-emerald-600/15 border border-emerald-500/40 text-emerald-700 dark:text-emerald-300 hover:bg-emerald-600/25 font-medium cursor-pointer disabled:opacity-50 shrink-0"
                >
                  {launchingDebugChrome ? (
                    <Loader2 size={12} className="animate-spin" />
                  ) : (
                    <Play size={12} />
                  )}
                  <span>
                    {launchingDebugChrome ? "正在拉起窗口..." : "一键后台拉起调试浏览器"}
                  </span>
                </button>
              </div>

              <p className="text-[11px] z-text-muted leading-relaxed">
                在独立调试 Chrome 窗口正常打开并登录 <code className="px-1 py-0.5 rounded bg-muted font-mono">grok.com</code>，完成后点击下方按钮一次性提取 <code className="px-1 py-0.5 rounded bg-muted font-mono">sso</code> / <code className="px-1 py-0.5 rounded bg-muted font-mono">sso-rw</code> Cookie，不会影响当前浏览器标签页。
              </p>

              {cdpDebugLaunchNote && (
                <div className="px-2.5 py-1.5 rounded-lg border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 text-[11px] leading-relaxed">
                  {cdpDebugLaunchNote}
                </div>
              )}

              <div className="flex flex-wrap items-center gap-2">
                <input
                  type="text"
                  value={chromeDebugUrl}
                  onChange={(e) => setChromeDebugUrl(e.target.value)}
                  placeholder="http://127.0.0.1:9222"
                  className="flex-1 min-w-[180px] px-2.5 py-1.5 rounded-lg p-code-box font-mono-num text-xs focus:outline-none"
                />
                <button
                  type="button"
                  disabled={Boolean(extractingCdpKey) || launchingDebugChrome}
                  onClick={() =>
                    void handleExtractGrokChrome({
                      key: "grok_debug_port",
                      debugUrl: chromeDebugUrl,
                    })
                  }
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-emerald-600 hover:bg-emerald-700 text-white font-medium cursor-pointer disabled:opacity-50 shrink-0"
                >
                  {extractingCdpKey === "grok_debug_port" ? (
                    <Loader2 size={12} className="animate-spin" />
                  ) : (
                    <Sparkles size={12} />
                  )}
                  <span>
                    {extractingCdpKey === "grok_debug_port"
                      ? "正在提取..."
                      : "连接调试端口并提取 SSO"}
                  </span>
                </button>
              </div>

              {(chromeLaunchCommand || chromeLaunchPowerShellCommand) && (
                <div className="border-t z-border pt-2 space-y-1.5">
                  <button
                    type="button"
                    onClick={() => setShowManualDebugCommands((v) => !v)}
                    className="inline-flex items-center gap-1 text-[11px] z-text-sec hover:underline cursor-pointer font-medium"
                  >
                    {showManualDebugCommands ? <ChevronUp size={12} /> : <ChevronDown size={12} />}
                    <span>
                      {showManualDebugCommands
                        ? "收起手动终端启动命令（PowerShell / CMD）"
                        : "展开手动终端启动命令（如无法后台拉起时使用）"}
                    </span>
                  </button>
                  {showManualDebugCommands &&
                    renderChromeDebugCommandBox(
                      "grok_chrome_manual",
                      chromeLaunchCommand,
                      chromeLaunchPowerShellCommand
                    )}
                </div>
              )}
            </div>

            <div className="p-3 rounded-xl border z-border bg-background/70 space-y-2">
              <div className="flex items-center justify-between gap-2">
                <div className="font-medium z-text">
                  2) 扫描本机 Chrome / Edge Profiles
                </div>
                <button
                  type="button"
                  disabled={loadingChromeProfiles}
                  onClick={() => void loadLocalChromeProfiles()}
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-surface z-ghost-btn text-[11px] cursor-pointer disabled:opacity-50"
                >
                  <RefreshCw size={11} className={loadingChromeProfiles ? "animate-spin" : ""} />
                  <span>重新扫描</span>
                </button>
              </div>
              {loadingChromeProfiles ? (
                <div className="flex items-center gap-1.5 z-text-muted py-1">
                  <Loader2 size={12} className="animate-spin" />
                  <span>正在扫描本机 Local State 配置目录...</span>
                </div>
              ) : chromeProfiles.length === 0 ? (
                <div className="z-text-muted text-[11px]">
                  未在本机默认目录检测到 Chrome / Edge Profile，请使用上方「一键后台拉起调试浏览器」。
                </div>
              ) : (
                <div className="max-h-40 overflow-y-auto divide-y z-border rounded-lg border z-border">
                  {chromeProfiles.map((prof) => {
                    const rowKey = `grok_prof:${prof.browser}:${prof.profile_dir}`;
                    const busy = extractingCdpKey === rowKey;
                    return (
                      <div
                        key={`${prof.user_data_dir}:${prof.profile_dir}`}
                        className="flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5 text-[11px]"
                      >
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5 font-medium z-text">
                            <span className="truncate">
                              {prof.display_name || prof.profile_dir}
                            </span>
                            <span className="px-1.5 py-0.25 rounded border z-border z-muted font-mono-num text-[10px]">
                              {prof.browser_label} · {prof.profile_dir}
                            </span>
                          </div>
                          <div className="z-text-muted font-mono-num truncate">
                            {prof.email || "未记录登录邮箱"}
                          </div>
                        </div>
                        <button
                          type="button"
                          disabled={Boolean(extractingCdpKey)}
                          onClick={() =>
                            void handleExtractGrokChrome({
                              key: rowKey,
                              profile: prof,
                            })
                          }
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 hover:bg-emerald-500/20 font-medium cursor-pointer disabled:opacity-50 shrink-0"
                        >
                          {busy ? (
                            <Loader2 size={11} className="animate-spin" />
                          ) : (
                            <LogIn size={11} />
                          )}
                          <span>{busy ? "提取中..." : "从此 Profile 提取"}</span>
                        </button>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>

            {cdpExtractError && (
              <div className="p-2.5 rounded-lg border border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-300 space-y-1.5 text-[11px]">
                <div className="font-medium">{cdpExtractError.error}</div>
                {cdpExtractError.hint && (
                  <div className="opacity-90 leading-relaxed">{cdpExtractError.hint}</div>
                )}
                {renderChromeDebugCommandBox(
                  "grok_cdp_err",
                  cdpExtractError.launchCommand,
                  cdpExtractError.launchCommandPowerShell
                )}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Delete Confirmation Modal */}
      {deleteTarget && (
        <div
          className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => setDeleteTarget(null)}
        >
          <div
            className="p-surface z-text rounded-2xl max-w-sm w-full max-h-[90vh] overflow-y-auto p-5 shadow-2xl space-y-3 text-xs"
            onClick={(e) => e.stopPropagation()}
          >
            <h3 className="text-sm font-semibold">确认移出账号？</h3>
            <p className="z-text-muted leading-relaxed">
              即将从运行时号池移除账号{" "}
              <span className="font-mono-num font-semibold z-text">
                {deleteTarget.email || deleteTarget.id}
              </span>
              ，确定继续吗？
            </p>
            <div className="flex justify-end gap-2 pt-2">
              <button
                type="button"
                onClick={() => setDeleteTarget(null)}
                className="px-3 py-1.5 rounded-xl border z-border z-ghost-btn cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                onClick={async () => {
                  const target = deleteTarget;
                  setDeleteTarget(null);
                  await handleAction(target, "delete");
                }}
                className="px-3.5 py-1.5 rounded-xl bg-rose-600 text-white font-medium cursor-pointer"
              >
                确认移除
              </button>
            </div>
          </div>
        </div>
      )}

      {museChatAccount && (
        <MuseChatModal
          account={museChatAccount}
          onClose={() => setMuseChatAccount(null)}
          onConfirmed={(res, acc) => {
            const vidUrl = res.result?.video?.local_url;
            setNotice({
              type: "success",
              text: vidUrl
                ? `${res.result.message}（账号：${acc.email || acc.id}，视频地址：${vidUrl}${res.registered_task_id ? `，已同步至视频库 ${res.registered_task_id}` : ""}）`
                : `${res.result.message}（账号：${acc.email || acc.id}）`,
            });
            void loadData(true);
          }}
        />
      )}
    </div>
  );
};
