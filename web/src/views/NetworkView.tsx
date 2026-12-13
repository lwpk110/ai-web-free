import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  formatMihomoDiagnostic,
  getMihomoStartControlState,
  mihomoStartupSignal,
  saveAndWaitForMihomo,
} from "../lib/mihomoStartup";
import {
  Activity,
  AlertTriangle,
  Check,
  Copy,
  Edit3,
  ExternalLink,
  FileCode2,
  Globe,
  Layers,
  Loader2,
  Pencil,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  Save,
  Search,
  Server,
  Settings2,
  Shield,
  ShieldCheck,
  Sparkles,
  Trash2,
  X,
  Zap,
} from "lucide-react";
import {
  createCustomProxyProfile,
  createProxyNode,
  deleteCustomProxyProfile,
  deleteProxyNode,
  fetchMihomoStatus,
  saveMihomoExecutablePath,
  selectMihomoDeployment,
  fetchProxies,
  probeProxies,
  probeSingleProxyNode,
  resetAllCoolingProxies,
  resetSingleProxyNode,
  switchProxyProfile,
  syncClashProxies,
  toggleMultiportProxies,
  updateProxies,
  updateProxyNode,
  updateSystemSettings,
  type ClashConfigSummary,
  type ClashSyncResult,
  type MihomoStatus,
  type MihomoLaunchStatus,
  type ProxyBreakerPolicy,
  type ProxyNodeStatus,
  type ProxyProfileSummary,
  type ProxySummary,
} from "../api/client";
import {
  formatClockTime,
  formatRemainingCountdown,
  NoticeBanner,
  StatusBadge,
} from "../components/ui";
import {
  describeMultiportRange,
  dispatchProxyUpdated,
  extractProxyHostPort,
  extractProxyPort,
  explainProxyError,
  getEffectiveNodeRegion,
  getLatencyColorClass,
  getProxyDisplayName,
  getProxySourceLabel,
  getProxyVisualState,
  getRegionInfo,
  getSummaryHealthy,
  isMihomoUnreachable,
  maskProxyURL,
  PROXY_STATE_LABEL,
  REGION_CATALOG,
  type ProxyVisualState,
} from "../lib/proxyDisplay";

type ProxyCenterTab = "nodes" | "multiport" | "policy";
/** 节点状态筛选（5 态互斥）；来源筛选独立组合，便于单独筛选手动节点或 Mihomo 同步节点并一键测活。 */
type NodeFilterKind =
  | "all"
  | "healthy"
  | "unchecked"
  | "failed"
  | "cooling"
  | "disabled";
type NodeSourceFilterKind = "all" | "manual" | "clash_sub";

const PROXY_STATE_BADGE_CLASS: Record<ProxyVisualState, { cls: string; dot: string }> = {
  healthy: { cls: "z-pill-success", dot: "status-dot-green" },
  failed: { cls: "z-pill-danger", dot: "status-dot-red" },
  cooling: { cls: "z-pill-danger", dot: "status-dot-red" },
  unchecked: { cls: "z-muted z-border z-text-muted", dot: "status-dot-muted" },
  disabled: { cls: "z-muted z-border z-text-muted", dot: "status-dot-muted" },
};

/**
 * 代理节点健康徽标。与通用 StatusBadge 不同：status=active 仅代表节点在调度池内，
 * 这里按「停用 / 熔断 / 测活异常 / 未检测 / 在线可用」5 态渲染，未检测与测活异常绝不显示为绿色在线。
 */
const ProxyHealthBadge: React.FC<{ state: ProxyVisualState }> = ({ state }) => {
  const spec = PROXY_STATE_BADGE_CLASS[state];
  return (
    <span
      className={`inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full border text-xs font-medium whitespace-nowrap ${spec.cls}`}
    >
      <span className={spec.dot} />
      <span>{PROXY_STATE_LABEL[state]}</span>
    </span>
  );
};

const PROFILE_PRESET_EXAMPLES: Record<
  string,
  { title: string; subtitle: string; example: string }
> = {
  home: {
    title: "家里开发环境 (home)",
    subtitle: "Windows 本地 Clash Verge 默认端口 127.0.0.1:10809",
    example: "http://127.0.0.1:10809",
  },
  office: {
    title: "公司办公环境 (office)",
    subtitle: "局域网共享代理 192.168.2.12:10809",
    example: "http://192.168.2.12:10809",
  },
  vps: {
    title: "生产 VPS 多端口池 (vps)",
    subtitle: "Mihomo listeners 多端口映射 127.0.0.1:20001..20040",
    example: "http://127.0.0.1:20001\nhttp://127.0.0.1:20002\nhttp://127.0.0.1:20003",
  },
};

const PROVIDER_LABELS: Record<string, string> = {
  chatgpt: "ChatGPT",
  grok: "Grok",
  gemini: "Gemini",
  meta_muse: "Muse",
};

export const NetworkView: React.FC<{
  autoProbeTrigger?: number;
}> = ({ autoProbeTrigger = 0 }) => {
  const [activeTab, setActiveTab] = useState<ProxyCenterTab>("nodes");
  const [summary, setSummary] = useState<ProxySummary>({
    total: 0,
    active: 0,
    cooling: 0,
    disabled: 0,
    healthy: 0,
    unchecked: 0,
    failed: 0,
  });
  const [activeProfile, setActiveProfile] = useState<string>("home");
  const [envProfile, setEnvProfile] = useState<string>("home");
  const [viewProfile, setViewProfile] = useState<string>("home");
  const [multiportEnabled, setMultiportEnabled] = useState<boolean>(false);
  const [multiportNodeCount, setMultiportNodeCount] = useState<number>(0);
  const [multiportSourceProfile, setMultiportSourceProfile] = useState<string>("");
  const [otherProfileMultiportCount, setOtherProfileMultiportCount] = useState<number>(0);
  const [singleNodeProtected, setSingleNodeProtected] = useState<boolean>(false);
  const [breakerPolicy, setBreakerPolicy] = useState<ProxyBreakerPolicy>({
    fail_threshold: 3,
    cooldown_sec: 60,
    backoff_enabled: true,
    max_cooldown_sec: 300,
    single_node_protect: true,
    probe_url: "https://chatgpt.com/cdn-cgi/trace",
    probe_timeout_sec: 6,
  });
  const [profiles, setProfiles] = useState<ProxyProfileSummary[]>([
    { profile: "home", label: "家里开发环境 (home)", total: 0, clash_count: 0, builtin: true },
    { profile: "office", label: "公司办公环境 (office)", total: 0, clash_count: 0, builtin: true },
    { profile: "vps", label: "生产 VPS 多端口 (vps)", total: 0, clash_count: 0, builtin: true },
  ]);

  const [nodes, setNodes] = useState<ProxyNodeStatus[]>([]);
  const [loading, setLoading] = useState<boolean>(false);
  const [probing, setProbing] = useState<boolean>(false);
  const [probingMihomoNodes, setProbingMihomoNodes] = useState<boolean>(false);
  const [enablingActiveMultiport, setEnablingActiveMultiport] = useState<boolean>(false);
  const [resettingAll, setResettingAll] = useState<boolean>(false);
  const [switchingProfile, setSwitchingProfile] = useState<boolean>(false);
  const [notice, setNotice] = useState<{
    type: "info" | "success" | "error";
    text: string;
  } | null>(null);

  // Node list filters & per-row states
  const [nodeFilter, setNodeFilter] = useState<NodeFilterKind>("all");
  const [sourceFilter, setSourceFilter] = useState<NodeSourceFilterKind>("all");
  const [regionFilter, setRegionFilter] = useState<string>("ALL");
  const [nodeSearch, setNodeSearch] = useState<string>("");
  const [probingNodeKey, setProbingNodeKey] = useState<string | null>(null);
  const [resettingNodeKey, setResettingNodeKey] = useState<string | null>(null);
  const clashTargetUserSelectedRef = useRef<boolean>(false);

  // Create Profile inline panel
  const [showCreateProfile, setShowCreateProfile] = useState<boolean>(false);
  const [newProfileName, setNewProfileName] = useState<string>("");
  const [creatingProfile, setCreatingProfile] = useState<boolean>(false);
  const [deletingProfile, setDeletingProfile] = useState<string | null>(null);

  // Create / Edit / Delete Node modals
  const [createNodeOpen, setCreateNodeOpen] = useState<boolean>(false);
  const [createForm, setCreateForm] = useState({
    url: "",
    node_name: "",
    region: "",
    remark: "",
    probe_now: true,
  });
  const [creatingNode, setCreatingNode] = useState<boolean>(false);

  const [editingNode, setEditingNode] = useState<ProxyNodeStatus | null>(null);
  const [editForm, setEditForm] = useState({
    url: "",
    node_name: "",
    region: "",
    remark: "",
    enabled: true,
    migrate_bound: true,
    probe_now: false,
  });
  const [savingNode, setSavingNode] = useState<boolean>(false);

  const [deletingNode, setDeletingNode] = useState<ProxyNodeStatus | null>(null);
  const [deleteMigrateBound, setDeleteMigrateBound] = useState<boolean>(true);
  const [confirmingDeleteNode, setConfirmingDeleteNode] = useState<boolean>(false);

  // Batch text editor modal
  const [batchEditorOpen, setBatchEditorOpen] = useState<boolean>(false);
  const [batchText, setBatchText] = useState<string>("");
  const [batchMode, setBatchMode] = useState<"replace" | "append">("replace");
  const [savingBatch, setSavingBatch] = useState<boolean>(false);

  // Multiport / Mihomo / Clash Sync states
  const [mihomoStatus, setMihomoStatus] = useState<MihomoStatus | null>(null);
  const [mihomoLaunch, setMihomoLaunch] = useState<MihomoLaunchStatus | null>(null);
  const [mihomoPathInput, setMihomoPathInput] = useState("");
  const mihomoPathEditedRef = useRef(false);
  const [startingMihomo, setStartingMihomo] = useState(false);
  const [selectingMihomo, setSelectingMihomo] = useState(false);
  const [mihomoStatusError, setMihomoStatusError] = useState("");
  const [mihomoAction, setMihomoAction] = useState<{ error?: boolean; text: string } | null>(null);
  const mihomoRequestInFlight = useRef(false);
  const mihomoUnmount = useRef<AbortController | null>(null);
  const mihomoStatusRef = useRef<MihomoStatus | null>(null);
  const [checkingMihomo, setCheckingMihomo] = useState<boolean>(false);
  const [togglingMultiport, setTogglingMultiport] = useState<boolean>(false);
  const [disableMultiportModalOpen, setDisableMultiportModalOpen] = useState<boolean>(false);
  const [disableMigrateStrategy, setDisableMigrateStrategy] = useState<"fallback_manual" | "keep_warning">("fallback_manual");

  const [clashConfig, setClashConfig] = useState<ClashConfigSummary | null>(null);
  const [subUrlInput, setSubUrlInput] = useState<string>("");
  const [rawSubInput, setRawSubInput] = useState<string>("");
  const [clashTargetProfile, setClashTargetProfile] = useState<string>("vps");
  const [clashListenHost, setClashListenHost] = useState<string>("127.0.0.1");
  const [clashStartPort, setClashStartPort] = useState<number>(20001);
  const [clashMaxPorts, setClashMaxPorts] = useState<number>(40);
  const [clashPriorityRegions, setClashPriorityRegions] = useState<string>("US,JP,SG,TW,KR,DE,UK,NL,CA,AU");
  const [clashExcludeRegex, setClashExcludeRegex] = useState<string>(
    "(?i)(剩余|流量|到期|官网|重置|群|套餐|网址|失联|维护|测试|CN|中国|HK|香港|MO|澳门|RU|俄罗斯|BY|白俄罗斯|IR|伊朗|KP|朝鲜)"
  );
  const [clashConfigPath, setClashConfigPath] = useState<string>("");
  const [clashMihomoAPI, setClashMihomoAPI] = useState<string>("http://127.0.0.1:9090");
  const [clashMihomoSecret, setClashMihomoSecret] = useState<string>("");
  const [clashSyncInterval, setClashSyncInterval] = useState<number>(12);
  const [clashReloadMihomo, setClashReloadMihomo] = useState<boolean>(true);
  const [clashActivateAfterSync, setClashActivateAfterSync] = useState<boolean>(false);
  const [clashEnableMultiport, setClashEnableMultiport] = useState<boolean>(true);
  const [clashSaveSettings, setClashSaveSettings] = useState<boolean>(true);
  const [syncingClash, setSyncingClash] = useState<boolean>(false);
  const [lastClashResult, setLastClashResult] = useState<ClashSyncResult | null>(null);
  const [showGeneratedYaml, setShowGeneratedYaml] = useState<boolean>(false);
  const [copiedYaml, setCopiedYaml] = useState<boolean>(false);

  // Breaker & Routing Policy form
  const [policyScope, setPolicyScope] = useState<string>("global");
  const [policyForm, setPolicyForm] = useState({
    fail_threshold: 3,
    cooldown_sec: 60,
    backoff_enabled: true,
    max_cooldown_sec: 300,
    single_node_protect: true,
    probe_url: "https://chatgpt.com/cdn-cgi/trace",
    probe_timeout_sec: 6,
    proxy_url: "",
  });
  const [savingPolicy, setSavingPolicy] = useState<boolean>(false);

  const [nowMs, setNowMs] = useState(() => Date.now());

  const clashNodesInView = useMemo(
    () => nodes.filter((n) => n.source === "clash_sub"),
    [nodes]
  );
  const manualNodesInView = useMemo(
    () => nodes.filter((n) => n.source !== "clash_sub" && n.enabled !== false),
    [nodes]
  );
  const clashBoundCountInView = useMemo(
    () => clashNodesInView.reduce((sum, n) => sum + (n.bound_accounts || 0), 0),
    [clashNodesInView]
  );

  const loadProxies = useCallback(async (targetViewProfile?: string) => {
    setLoading(true);
    try {
      const res = await fetchProxies(targetViewProfile, { includeAll: true });
      const actProf = res.active_profile || "home";
      const vProf = res.view_profile || targetViewProfile || actProf;
      setActiveProfile(actProf);
      setEnvProfile(res.env_profile || actProf);
      setViewProfile(vProf);
      setMultiportEnabled(Boolean(res.multiport_enabled));
      setMultiportNodeCount(res.multiport_node_count ?? 0);
      setMultiportSourceProfile(res.multiport_source_profile || "");
      setOtherProfileMultiportCount(res.other_profile_multiport_count ?? 0);
      setSingleNodeProtected(Boolean(res.single_node_protected));

      if (res.breaker_policy) {
        setBreakerPolicy(res.breaker_policy);
        setPolicyForm({
          fail_threshold: res.breaker_policy.fail_threshold ?? 3,
          cooldown_sec: res.breaker_policy.cooldown_sec ?? 60,
          backoff_enabled: res.breaker_policy.backoff_enabled ?? true,
          max_cooldown_sec: res.breaker_policy.max_cooldown_sec ?? 300,
          single_node_protect: res.breaker_policy.single_node_protect ?? true,
          probe_url: res.breaker_policy.probe_url || "https://chatgpt.com/cdn-cgi/trace",
          probe_timeout_sec: res.breaker_policy.probe_timeout_sec ?? 6,
          proxy_url: res.global_fallback_proxy || "",
        });
      }
      if (Array.isArray(res.profiles) && res.profiles.length > 0) {
        setProfiles(res.profiles);
      }
      if (res.clash_config) {
        setClashConfig(res.clash_config);
        // 仅在用户尚未手动切换查看/目标 Profile 时初始化同步目标，避免切换 Profile 后被强制覆盖回 vps
        if (!clashTargetUserSelectedRef.current) {
          setClashTargetProfile(
            targetViewProfile || res.clash_config.target_profile || vProf || actProf
          );
        }
        setClashListenHost(res.clash_config.listen_host || "127.0.0.1");
        setClashStartPort(res.clash_config.start_port || 20001);
        setClashMaxPorts(res.clash_config.max_ports || 40);
        if (res.clash_config.priority_regions) {
          setClashPriorityRegions(res.clash_config.priority_regions);
        }
        if (res.clash_config.exclude_regex) {
          setClashExcludeRegex(res.clash_config.exclude_regex);
        }
        if (res.clash_config.config_path) {
          setClashConfigPath(res.clash_config.config_path);
        }
        if (res.clash_config.mihomo_api_url) {
          setClashMihomoAPI(res.clash_config.mihomo_api_url);
        }
        if (typeof res.clash_config.sync_interval_hours === "number") {
          setClashSyncInterval(res.clash_config.sync_interval_hours);
        }
        if (res.clash_config.last_sync) {
          setLastClashResult(res.clash_config.last_sync);
        }
      }
      setSummary(res.summary || { total: 0, active: 0, cooling: 0, disabled: 0 });
      setNodes(res.nodes || []);
    } catch (err: any) {
      setNotice({
        type: "error",
        text: err?.message || "加载代理中心数据失败",
      });
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    mihomoUnmount.current = controller;
    return () => controller.abort();
  }, []);

  const applyMihomoStatus = useCallback((res: Awaited<ReturnType<typeof fetchMihomoStatus>>) => {
    mihomoStatusRef.current = res.mihomo;
    setMihomoStatus(res.mihomo);
    setMihomoLaunch(res.launch || null);
    if (!mihomoPathEditedRef.current) {
      const persistedPath = res.launch?.custom_path || res.launch?.executable || "";
      if (persistedPath) {
        setMihomoPathInput(persistedPath);
      }
    }
    setMihomoStatusError("");
  }, []);

  const refreshMihomo = useCallback(async () => {
    if (mihomoRequestInFlight.current) return;
    mihomoRequestInFlight.current = true;
    setCheckingMihomo(true);
    const unmount = mihomoUnmount.current?.signal;
    try {
      applyMihomoStatus(await fetchMihomoStatus(AbortSignal.any([AbortSignal.timeout(8_000), ...(unmount ? [unmount] : [])])));
    } catch (err) {
      if (!unmount?.aborted) setMihomoStatusError(err instanceof Error && err.name === "TimeoutError" ? "检测 Mihomo 状态超时" : `无法取得 Mihomo 状态：${err instanceof Error ? err.message : "未知错误"}`);
    } finally {
      mihomoRequestInFlight.current = false;
      setCheckingMihomo(false);
    }
  }, [applyMihomoStatus]);

  const launchMihomo = useCallback(async () => {
    if (mihomoRequestInFlight.current) return;
    mihomoRequestInFlight.current = true;
    setStartingMihomo(true);
    setMihomoStatusError("");
    const currentCandidates = mihomoLaunch?.candidates ?? [];
    const currentSelected = currentCandidates.find(({ id }) => id === mihomoLaunch?.selected_id);
    const trimmedInput = mihomoPathInput.trim();
    const needsSave =
      Boolean(trimmedInput) &&
      Boolean(mihomoLaunch?.can_select) &&
      (!currentSelected || currentSelected.path.toLowerCase() !== trimmedInput.toLowerCase());
    setMihomoAction({
      text: needsSave
        ? "正在保存可执行文件路径并启动 Mihomo，等待控制器就绪…"
        : "正在启动 Mihomo，等待控制器就绪…",
    });
    const deadline = mihomoStartupSignal();
    const unmount = mihomoUnmount.current?.signal;
    const signal = unmount ? AbortSignal.any([deadline, unmount]) : deadline;
    let shouldRefreshAfter = false;
    try {
      await saveAndWaitForMihomo({
        selectedDeployment: currentSelected,
        inputPath: mihomoPathInput,
        canSelect: Boolean(mihomoLaunch?.can_select),
        signal,
        onSaved: (savedLaunch) => {
          mihomoPathEditedRef.current = false;
          setMihomoLaunch(savedLaunch);
          if (savedLaunch.executable) {
            setMihomoPathInput(savedLaunch.executable);
          }
          setMihomoAction({ text: "路径已校验保存，正在启动 Mihomo 并等待控制器就绪…" });
        },
        onStatus: applyMihomoStatus,
      });
      setMihomoAction({ text: "Mihomo Controller 已启动并就绪" });
    } catch (err) {
      shouldRefreshAfter = true;
      if (!unmount?.aborted) {
        setMihomoAction({
          error: true,
          text: deadline.aborted
            ? "等待 Mihomo Controller 就绪超时，请检查配置或日志"
            : err instanceof Error
              ? err.message
              : "启动 Mihomo 失败",
        });
      }
    } finally {
      mihomoRequestInFlight.current = false;
      setStartingMihomo(false);
      if (shouldRefreshAfter && !unmount?.aborted) {
        await refreshMihomo();
      }
    }
  }, [applyMihomoStatus, mihomoLaunch, mihomoPathInput, refreshMihomo]);

  const saveMihomoDeployment = async (id: string) => {
    if (!id || mihomoRequestInFlight.current) return;
    mihomoRequestInFlight.current = true;
    setSelectingMihomo(true);
    setMihomoStatusError("");
    setMihomoAction({ text: "正在保存 Mihomo 部署…" });
    try {
      await selectMihomoDeployment(id);
      mihomoPathEditedRef.current = false;
      setMihomoAction({ text: "Mihomo 部署已保存" });
    } catch (err) {
      setMihomoAction({ error: true, text: err instanceof Error ? err.message : "保存 Mihomo 部署失败" });
    } finally {
      mihomoRequestInFlight.current = false;
      setSelectingMihomo(false);
      await refreshMihomo();
    }
  };

  const saveMihomoPath = async () => {
    const trimmed = mihomoPathInput.trim();
    if (!trimmed || mihomoRequestInFlight.current) return;
    mihomoRequestInFlight.current = true;
    setSelectingMihomo(true);
    setMihomoStatusError("");
    setMihomoAction({ text: "正在校验并保存 Mihomo 可执行文件路径…" });
    try {
      const res = await saveMihomoExecutablePath(trimmed);
      mihomoPathEditedRef.current = false;
      if (res.launch) {
        setMihomoLaunch(res.launch);
        if (res.launch.executable) {
          setMihomoPathInput(res.launch.executable);
        }
      }
      setMihomoAction({
        text: res.launch?.can_start
          ? "可执行文件路径已保存，可点击「一键启动 Mihomo」"
          : res.launch?.message || "可执行文件路径已保存",
      });
    } catch (err) {
      setMihomoAction({ error: true, text: err instanceof Error ? err.message : "保存 Mihomo 可执行文件路径失败" });
    } finally {
      mihomoRequestInFlight.current = false;
      setSelectingMihomo(false);
      await refreshMihomo();
    }
  };

  // 上一次判定 Mihomo 未运行时，在测活 / 切换等操作后重新检测，使用户启动 Mihomo 后提示条能自动消失
  const reconcileMihomoAfterAction = useCallback(() => {
    if (isMihomoUnreachable(mihomoStatusRef.current)) {
      void refreshMihomo();
    }
  }, [refreshMihomo]);

  // 其他页面派发 proxy-updated 时需刷新「当前正在查看」的 Profile；事件监听器只注册一次，
  // 因此通过 ref 读取最新的 viewProfile，避免闭包捕获初始值后把视图意外跳回启动时的 Profile。
  const viewProfileRef = useRef(viewProfile);
  viewProfileRef.current = viewProfile;

  useEffect(() => {
    void loadProxies();
    const onProxyUpdated = () => {
      void loadProxies(viewProfileRef.current);
    };
    window.addEventListener("proxy-updated", onProxyUpdated);
    return () => {
      window.removeEventListener("proxy-updated", onProxyUpdated);
    };
  }, []);

  // 多端代理页，或节点列表中存在 Clash 多端口节点时，自动检测一次 Mihomo Controller 是否在运行
  const shouldWatchMihomo =
    activeTab === "multiport" || (activeTab === "nodes" && clashNodesInView.length > 0);
  useEffect(() => {
    if (shouldWatchMihomo && !mihomoStatus) {
      void refreshMihomo();
    }
  }, [shouldWatchMihomo, mihomoStatus, refreshMihomo]);

  useEffect(() => {
    const timer = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  const handleProbeAll = async () => {
    setProbing(true);
    setNotice(null);
    try {
      const res = await probeProxies();
      // 汇总按测活口径陈述：只有 healthy 才是在线可用，未检测 / 测活异常 / 熔断分别列出
      const healthyCount = getSummaryHealthy(res.summary);
      const unhealthyParts = [
        res.summary.failed ? `测活异常 ${res.summary.failed}` : "",
        res.summary.cooling ? `熔断冷却 ${res.summary.cooling}` : "",
        res.summary.unchecked ? `未检测 ${res.summary.unchecked}` : "",
      ].filter(Boolean);
      setNotice({
        type: res.summary.cooling > 0 || (res.summary.failed ?? 0) > 0 ? "info" : "success",
        text: `探活完成：在线可用 ${healthyCount}/${res.summary.total} 个代理节点${
          unhealthyParts.length > 0 ? `（${unhealthyParts.join(" · ")}）` : ""
        }${(res.migrated ?? 0) > 0 ? `，已自动跨渠道漂移重绑 ${res.migrated ?? 0} 个账号` : ""}`,
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `代理探活失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setProbing(false);
      reconcileMihomoAfterAction();
    }
  };

  useEffect(() => {
    if (autoProbeTrigger > 0) {
      void handleProbeAll();
    }
  }, [autoProbeTrigger]);

  const handleResetAllCooling = async () => {
    setResettingAll(true);
    setNotice(null);
    try {
      const res = await resetAllCoolingProxies();
      setNotice({
        type: "success",
        text: `已一键解除 ${res.recovered} 个熔断节点的冷却状态并恢复可用`,
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `解除全部熔断失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setResettingAll(false);
    }
  };

  const handleProbeFilteredMihomo = async () => {
    const targetNodes =
      sourceFilter === "clash_sub"
        ? filteredNodes.filter((n) => n.source === "clash_sub" && n.enabled !== false)
        : clashNodesInView.filter((n) => n.enabled !== false);
    if (targetNodes.length === 0) {
      setNotice({
        type: "info",
        text: `当前 Profile [${viewProfile}] 下没有可测活的 Mihomo 多端节点`,
      });
      return;
    }
    setProbingMihomoNodes(true);
    setNotice(null);
    try {
      const hasNarrowFilter =
        sourceFilter === "clash_sub" &&
        (nodeFilter !== "all" || regionFilter !== "ALL" || Boolean(nodeSearch.trim()));
      const res = await probeProxies({
        profile: viewProfile,
        source: "clash_sub",
        ...(hasNarrowFilter
          ? { nodeIds: targetNodes.map((n) => n.id || n.url) }
          : {}),
      });
      const healthyCount = getSummaryHealthy(res.summary);
      const unhealthyParts = [
        res.summary.failed ? `测活异常 ${res.summary.failed}` : "",
        res.summary.cooling ? `熔断冷却 ${res.summary.cooling}` : "",
        res.summary.unchecked ? `未检测 ${res.summary.unchecked}` : "",
      ].filter(Boolean);
      setNotice({
        type: res.summary.cooling > 0 || (res.summary.failed ?? 0) > 0 ? "info" : "success",
        text: `Mihomo 多端节点测活完成：在线可用 ${healthyCount}/${res.probed ?? res.summary.total} 个${
          unhealthyParts.length > 0 ? `（${unhealthyParts.join(" · ")}）` : ""
        }`,
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `Mihomo 节点测活失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setProbingMihomoNodes(false);
      reconcileMihomoAfterAction();
    }
  };

  const handleIncludeMihomoInActiveProfile = async () => {
    setEnablingActiveMultiport(true);
    setNotice(null);
    try {
      const res = await toggleMultiportProxies({
        profile: activeProfile,
        enabled: true,
        migrate_strategy: "fallback_manual",
      });
      setNotice({
        type: "success",
        text: `已将 Mihomo 多端节点纳入当前激活 Profile [${res.profile}]，号池「出口代理绑定」弹窗现在可直接选择与随机分配`,
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `纳入当前运行环境失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setEnablingActiveMultiport(false);
    }
  };

  const handleSelectViewProfile = async (prof: string) => {
    clashTargetUserSelectedRef.current = true;
    setViewProfile(prof);
    setClashTargetProfile(prof);
    setRegionFilter("ALL");
    await loadProxies(prof);
  };

  const handleActivateProfile = async (prof: string) => {
    setSwitchingProfile(true);
    setNotice(null);
    try {
      const res = await switchProxyProfile(prof);
      setNotice({
        type: "success",
        text: `已热切换运行环境至 [${res.active_profile}]，联动热重载系统配置并迁移 ${res.migrated} 个号池账号`,
      });
      await loadProxies(res.active_profile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `切换运行 Profile 失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setSwitchingProfile(false);
    }
  };

  const handleCreateCustomProfile = async () => {
    const cleaned = newProfileName.trim().toLowerCase().replace(/[^a-z0-9_-]/g, "");
    if (!cleaned) {
      setNotice({
        type: "error",
        text: "请输入有效的 Profile 名称（仅支持小写字母、数字、下划线或短横线，例如 laptop、hk-vps）",
      });
      return;
    }
    setCreatingProfile(true);
    setNotice(null);
    try {
      const res = await createCustomProxyProfile(cleaned);
      setProfiles(res.profiles);
      setNewProfileName("");
      setShowCreateProfile(false);
      setNotice({
        type: "success",
        text: `已创建自定义环境 Profile [${res.profile}]`,
      });
      await handleSelectViewProfile(res.profile);
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `创建 Profile 失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setCreatingProfile(false);
    }
  };

  const handleDeleteProfile = async (prof: string) => {
    if (!window.confirm(`确定要删除自定义环境 Profile [${prof}] 及其节点记录吗？`)) {
      return;
    }
    setDeletingProfile(prof);
    setNotice(null);
    try {
      await deleteCustomProxyProfile(prof);
      setNotice({ type: "success", text: `已删除 Profile [${prof}]` });
      const nextView = viewProfile === prof ? activeProfile : viewProfile;
      await loadProxies(nextView);
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `删除 Profile 失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setDeletingProfile(null);
    }
  };

  const handleCreateNode = async () => {
    if (!createForm.url.trim()) {
      setNotice({ type: "error", text: "请输入代理地址（支持 http://、https://、socks5://、socks5h://）" });
      return;
    }
    setCreatingNode(true);
    setNotice(null);
    try {
      const res = await createProxyNode({
        profile: viewProfile,
        url: createForm.url.trim(),
        node_name: createForm.node_name.trim() || undefined,
        region: createForm.region.trim() || undefined,
        remark: createForm.remark.trim() || undefined,
        enabled: true,
        probe_now: createForm.probe_now,
      });
      setCreateNodeOpen(false);
      setCreateForm({ url: "", node_name: "", region: "", remark: "", probe_now: true });
      setNotice({
        type: res.probe_error ? "info" : "success",
        text: res.probe_error
          ? `节点 ${res.node.url} 已入库，但即时探活提示：${res.probe_error}`
          : `节点 ${res.node.node_name || res.node.url} 已添加至 [${viewProfile}]${
              res.probe?.exit_ip ? ` · 出口 IP ${res.probe.exit_ip} (${res.probe.detected_region || "已识别"})` : ""
            }`,
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `新增节点失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setCreatingNode(false);
    }
  };

  const openEditNodeModal = (node: ProxyNodeStatus) => {
    setEditingNode(node);
    setEditForm({
      url: node.url,
      node_name: node.node_name || "",
      region: node.region || "",
      remark: node.remark || "",
      enabled: node.enabled !== false,
      migrate_bound: true,
      probe_now: false,
    });
  };

  const handleSaveEditedNode = async () => {
    if (!editingNode) return;
    const nodeId = editingNode.id || editingNode.url;
    setSavingNode(true);
    setNotice(null);
    try {
      const res = await updateProxyNode(nodeId, {
        url: editForm.url.trim(),
        node_name: editForm.node_name.trim(),
        region: editForm.region.trim().toUpperCase(),
        remark: editForm.remark.trim(),
        enabled: editForm.enabled,
        migrate_bound: editForm.migrate_bound,
        probe_now: editForm.probe_now,
      });
      setEditingNode(null);
      setNotice({
        type: (res.migrated ?? 0) > 0 ? "info" : "success",
        text:
          (res.migrated ?? 0) > 0
            ? `节点已更新，已无损热迁移 ${res.migrated ?? 0} 个跨渠道绑定账号${
                res.probe_error ? `（探活提示：${res.probe_error}）` : ""
              }`
            : `节点 ${res.node.node_name || res.node.url} 已更新`,
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `保存节点失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setSavingNode(false);
    }
  };

  const handleConfirmDeleteNode = async () => {
    if (!deletingNode) return;
    const nodeId = deletingNode.id || deletingNode.url;
    setConfirmingDeleteNode(true);
    setNotice(null);
    try {
      const res = await deleteProxyNode(nodeId, deleteMigrateBound);
      setDeletingNode(null);
      setNotice({
        type: "success",
        text:
          res.migrated > 0
            ? `已删除节点，并将 ${res.migrated} 个跨渠道绑定账号迁移至剩余健康节点`
            : "已删除该代理节点",
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `删除节点失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setConfirmingDeleteNode(false);
    }
  };

  const handleProbeSingleNode = async (node: ProxyNodeStatus) => {
    const key = node.id || node.url;
    setProbingNodeKey(key);
    setNotice(null);
    try {
      const res = await probeSingleProxyNode(key, false);
      if (res.ok) {
        setNotice({
          type: "success",
          text: `节点探活通过 (${res.detail.latency_ms}ms)${
            res.detail.exit_ip ? ` · 出口 ${res.detail.exit_ip}` : ""
          }${res.detail.detected_region ? ` [${res.detail.detected_region}]` : ""}`,
        });
      } else {
        // 常见错误（如本地端口未监听）给出中文原因，原始错误保留在括号内便于排障
        const rawErr = res.error || "连接失败";
        const { hint } = explainProxyError(rawErr);
        setNotice({
          type: "error",
          text: `节点 ${getProxyDisplayName(node)} 测活异常：${
            hint ? `${hint}（原始错误：${rawErr}）` : rawErr
          }`,
        });
      }
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `单节点探活失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setProbingNodeKey(null);
      reconcileMihomoAfterAction();
    }
  };

  const handleResetSingleNode = async (node: ProxyNodeStatus) => {
    const key = node.id || node.url;
    setResettingNodeKey(key);
    setNotice(null);
    try {
      await resetSingleProxyNode(key, false);
      setNotice({
        type: "success",
        text: `已解除节点 ${getProxyDisplayName(node)} 的熔断/停用状态并重新加入调度（状态回到「未检测」，请重新测活确认连通性）`,
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `恢复节点失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setResettingNodeKey(null);
    }
  };

  const handleSaveBatchText = async () => {
    const lines = batchText
      .split("\n")
      .map((l) => l.trim())
      .filter((l) => l && !l.startsWith("#"));
    setSavingBatch(true);
    setNotice(null);
    try {
      const res = await updateProxies(lines, true, viewProfile, batchMode);
      setBatchEditorOpen(false);
      setNotice({
        type: "success",
        text: `已将 ${res.proxies_count} 条代理${batchMode === "append" ? "增量追加" : "覆盖保存"}至 [${res.profile}]${
          res.migrated ? `，跨渠道迁移 ${res.migrated} 个账号` : ""
        }`,
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `批量保存失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setSavingBatch(false);
    }
  };

  const handleToggleMultiportClick = async () => {
    if (multiportEnabled) {
      if (clashBoundCountInView > 0) {
        setDisableMigrateStrategy(manualNodesInView.length > 0 ? "fallback_manual" : "keep_warning");
        setDisableMultiportModalOpen(true);
        return;
      }
      await executeToggleMultiport(false, "fallback_manual");
    } else {
      await refreshMihomo();
      await executeToggleMultiport(true, "fallback_manual");
    }
  };

  const executeToggleMultiport = async (
    nextEnabled: boolean,
    strategy: "fallback_manual" | "keep_warning"
  ) => {
    setTogglingMultiport(true);
    setNotice(null);
    try {
      const res = await toggleMultiportProxies({
        profile: viewProfile,
        enabled: nextEnabled,
        migrate_strategy: strategy,
      });
      setDisableMultiportModalOpen(false);
      if (res.mihomo_status) {
        mihomoStatusRef.current = res.mihomo_status;
        setMihomoStatus(res.mihomo_status);
      }
      const mihomoWarn =
        nextEnabled && res.mihomo_status && !res.mihomo_status.reachable
          ? "（提示：本机 Mihomo Controller 暂不可达，请确认 Mihomo 已启动并监听对应端口）"
          : "";
      setNotice({
        type: mihomoWarn ? "info" : "success",
        text: nextEnabled
          ? `已开启 [${res.profile}] 多端代理开关${
              res.restored > 0 ? `，自动恢复 ${res.restored} 个账号原多端口粘性` : ""
            }${mihomoWarn}`
          : `已停用 [${res.profile}] 多端代理（DB 节点已保留）${
              res.migrated > 0
                ? `，已将 ${res.migrated} 个受影响账号自动迁移至健康手动代理`
                : res.affected_count > 0
                  ? `，${res.affected_count} 个账号保留原绑定并在号池标黄提示`
                  : ""
            }`,
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `切换多端代理开关失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setTogglingMultiport(false);
    }
  };

  const handleSyncClash = async () => {
    setSyncingClash(true);
    setNotice(null);
    try {
      const res = await syncClashProxies({
        sub_url: subUrlInput.trim() || undefined,
        raw_subscription: rawSubInput.trim() || undefined,
        target_profile: clashTargetProfile,
        listen_host: clashListenHost.trim() || "127.0.0.1",
        start_port: Number(clashStartPort) || 20001,
        max_ports: Number(clashMaxPorts) || 40,
        priority_regions: clashPriorityRegions.trim(),
        exclude_regex: clashExcludeRegex.trim(),
        config_path: clashConfigPath.trim() || undefined,
        mihomo_api_url: clashMihomoAPI.trim() || undefined,
        mihomo_api_secret: clashMihomoSecret.trim() || undefined,
        sync_interval_hours: Number(clashSyncInterval),
        write_config: true,
        reload_mihomo: clashReloadMihomo,
        activate_profile: clashActivateAfterSync,
        enable_multiport: clashEnableMultiport,
        save_settings: clashSaveSettings,
      });
      setLastClashResult(res.result);
      setNotice({
        type: res.result.reload_warning ? "info" : "success",
        text: `Clash 多端口同步完成：入库 ${res.result.mapped_count} 个节点 (${res.result.start_port}..${res.result.end_port}) 至 [${res.result.target_profile}]${
          clashSaveSettings ? "，参数已回写系统配置中心" : ""
        }${res.result.tun_bypass_notice ? `；${res.result.tun_bypass_notice}` : ""}${
          res.result.reload_warning ? `；Mihomo 重载提示：${res.result.reload_warning}` : ""
        }`,
      });
      await loadProxies(res.result.target_profile || viewProfile);
      void refreshMihomo();
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `Clash 订阅转换失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setSyncingClash(false);
    }
  };

  const handleSaveBreakerPolicy = async () => {
    setSavingPolicy(true);
    setNotice(null);
    try {
      await updateSystemSettings({
        scope: policyScope,
        values: {
          PROXY_BREAKER_FAIL_THRESHOLD: String(Math.max(1, Math.min(20, Number(policyForm.fail_threshold) || 3))),
          PROXY_BREAKER_COOLDOWN_SEC: String(Math.max(5, Math.min(3600, Number(policyForm.cooldown_sec) || 60))),
          PROXY_BREAKER_BACKOFF_ENABLED: policyForm.backoff_enabled ? "true" : "false",
          PROXY_BREAKER_MAX_COOLDOWN_SEC: String(Math.max(5, Math.min(7200, Number(policyForm.max_cooldown_sec) || 300))),
          PROXY_SINGLE_NODE_PROTECT: policyForm.single_node_protect ? "true" : "false",
          PROXY_PROBE_URL: policyForm.probe_url.trim() || "https://chatgpt.com/cdn-cgi/trace",
          PROXY_PROBE_TIMEOUT_SEC: String(Math.max(1, Math.min(30, Number(policyForm.probe_timeout_sec) || 6))),
          PROXY_URL: policyForm.proxy_url.trim(),
        },
      });
      setNotice({
        type: "success",
        text: `熔断与路由策略已保存至 [${policyScope}]（与系统配置中心单一数据源同步）并实时热重载生效`,
      });
      await loadProxies(viewProfile);
      dispatchProxyUpdated();
    } catch (err: any) {
      setNotice({
        type: "error",
        text: `保存熔断与路由策略失败: ${err?.message || "未知错误"}`,
      });
    } finally {
      setSavingPolicy(false);
    }
  };

  const handleCopyYaml = async () => {
    if (!lastClashResult?.generated_config) return;
    try {
      await navigator.clipboard.writeText(lastClashResult.generated_config);
      setCopiedYaml(true);
      window.setTimeout(() => setCopiedYaml(false), 1600);
    } catch {
      // ignore
    }
  };

  const regionPills = useMemo(() => {
    const counts = new Map<string, number>();
    for (const n of nodes) {
      const code = getEffectiveNodeRegion(n) || "OTHER";
      counts.set(code, (counts.get(code) || 0) + 1);
    }
    return Array.from(counts.entries())
      .map(([code, count]) => ({ code, count, info: getRegionInfo(code) }))
      .sort((a, b) => b.count - a.count);
  }, [nodes]);

  // 按视觉状态统计当前 Profile 节点分布（在线可用 / 未检测 / 测活异常 / 熔断 / 停用互斥）
  const stateCounts = useMemo(() => {
    const counts: Record<ProxyVisualState, number> = {
      disabled: 0,
      cooling: 0,
      failed: 0,
      unchecked: 0,
      healthy: 0,
    };
    for (const n of nodes) {
      counts[getProxyVisualState(n)] += 1;
    }
    return counts;
  }, [nodes]);

  const filteredNodes = useMemo(() => {
    const q = nodeSearch.trim().toLowerCase();
    return nodes.filter((n) => {
      if (sourceFilter === "manual" && n.source === "clash_sub") return false;
      if (sourceFilter === "clash_sub" && n.source !== "clash_sub") return false;
      switch (nodeFilter) {
        case "healthy":
        case "unchecked":
        case "failed":
        case "cooling":
          if (getProxyVisualState(n) !== nodeFilter) return false;
          break;
        case "disabled":
          if (getProxyVisualState(n) !== "disabled") return false;
          break;
        default:
          break;
      }

      if (regionFilter !== "ALL") {
        const rc = getEffectiveNodeRegion(n) || "OTHER";
        if (rc !== regionFilter) return false;
      }
      if (!q) return true;
      const rc = getEffectiveNodeRegion(n);
      const rInfo = getRegionInfo(rc);
      const hay = [
        n.node_name || "",
        n.remark || "",
        n.url,
        rc,
        rInfo?.name || "",
        n.exit_ip || "",
        String(extractProxyPort(n) || ""),
      ]
        .join(" ")
        .toLowerCase();
      return hay.includes(q);
    });
  }, [nodes, sourceFilter, nodeFilter, regionFilter, nodeSearch]);

  const filteredMihomoCount = useMemo(
    () =>
      (sourceFilter === "clash_sub" ? filteredNodes : clashNodesInView).filter(
        (n) => n.enabled !== false
      ).length,
    [sourceFilter, filteredNodes, clashNodesInView]
  );

  const totalBoundAcrossNodes = useMemo(
    () => nodes.reduce((sum, n) => sum + (n.bound_accounts || 0), 0),
    [nodes]
  );

  // 当前 Profile 含 Clash 多端口节点且 Mihomo Controller 已检测为不可达时，在节点列表上方给出明确提示
  const mihomoDown = clashNodesInView.length > 0 && isMihomoUnreachable(mihomoStatus);
  const multiportRange = describeMultiportRange(clashNodesInView);
  const mihomoBusy = checkingMihomo || startingMihomo || selectingMihomo;
  const mihomoCandidates = mihomoLaunch?.candidates ?? [];
  const selectedDeployment = mihomoCandidates.find(({ id }) => id === mihomoLaunch?.selected_id);
  const mihomoStartControl = getMihomoStartControlState({
    mihomoStatus,
    mihomoLaunch,
    selectedDeployment,
    mihomoPathInput,
    mihomoStatusError,
    checkingMihomo,
    startingMihomo,
    selectingMihomo,
  });
  const mihomoDiagnostic = formatMihomoDiagnostic(mihomoStatus?.error);

  return (
    <div className="space-y-4 pb-10">
      {/* 顶部标题与主操作 */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-xl font-semibold tracking-tight">代理中心</h1>
            <span className="px-2 py-0.5 rounded-full border z-pill-success font-mono-num text-xs">
              运行中: {activeProfile}
            </span>
            <span
              className={`px-2 py-0.5 rounded-full border text-xs font-medium ${
                multiportEnabled ? "z-pill-info" : "z-muted z-border z-text-muted"
              }`}
            >
              {multiportEnabled ? `多端代理已启用 (${multiportNodeCount})` : "多端代理未启用"}
            </span>
            {singleNodeProtected && (
              <span
                className="px-2 py-0.5 rounded-full border border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 text-xs font-medium inline-flex items-center gap-1"
                title="仅 1 个启用节点时仅施加 15s 软冷却，不锁死管理台与登录"
              >
                <ShieldCheck size={12} />
                <span>单节点保护中</span>
              </span>
            )}
          </div>
          <p className="text-xs z-text-muted mt-1">
            环境默认 <code className="font-mono-num">APP_PROFILE={envProfile}</code> · 熔断策略{" "}
            <span className="font-mono-num">
              {breakerPolicy.fail_threshold} 次失败 / {breakerPolicy.cooldown_sec}s 冷却
              {breakerPolicy.backoff_enabled ? ` (退避上限 ${breakerPolicy.max_cooldown_sec}s)` : ""}
            </span>{" "}
            · 跨渠道总绑定 <span className="font-mono-num">{totalBoundAcrossNodes}</span> 号
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2 text-xs">
          {summary.cooling > 0 && (
            <button
              type="button"
              disabled={resettingAll}
              onClick={() => void handleResetAllCooling()}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300 font-medium cursor-pointer hover:bg-amber-500/20 disabled:opacity-50"
            >
              <RotateCcw size={13} className={resettingAll ? "animate-spin" : ""} />
              <span>一键解除全部熔断 ({summary.cooling})</span>
            </button>
          )}
          <button
            type="button"
            onClick={() => {
              setCreateForm({ url: "", node_name: "", region: "", remark: "", probe_now: true });
              setCreateNodeOpen(true);
            }}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer"
          >
            <Plus size={13} />
            <span>新增节点</span>
          </button>
          <button
            type="button"
            onClick={() => void handleProbeAll()}
            disabled={probing}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
          >
            <Zap size={13} className={probing ? "animate-pulse" : ""} />
            <span>{probing ? "并发探活中..." : `并发探活 (${activeProfile})`}</span>
          </button>
        </div>
      </div>

      {notice && (
        <NoticeBanner
          type={notice.type}
          text={notice.text}
          onClose={() => setNotice(null)}
        />
      )}

      {/* Profile 隔离栏 */}
      <div className="p-card rounded-2xl p-3.5 space-y-3 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Layers size={14} />
            <span className="font-semibold text-sm">Runtime Profile 代理隔离库</span>
            <span className="z-text-muted">点击卡片预览各环境节点与多端开关状态</span>
          </div>
          <div className="flex items-center gap-2">
            {viewProfile !== activeProfile && (
              <button
                type="button"
                disabled={switchingProfile}
                onClick={() => void handleActivateProfile(viewProfile)}
                className="inline-flex items-center gap-1.5 px-3 py-1 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
              >
                <Server size={12} />
                <span>
                  {switchingProfile ? "正在热切换..." : `将 [${viewProfile}] 设为主运行环境`}
                </span>
              </button>
            )}
            <button
              type="button"
              onClick={() => setShowCreateProfile((v) => !v)}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer"
            >
              <Plus size={12} />
              <span>新建 Profile</span>
            </button>
          </div>
        </div>

        {showCreateProfile && (
          <div
            className="p-3 rounded-xl flex flex-wrap items-end gap-2.5"
            style={{ background: "var(--bg-input)", border: "1px solid var(--hairline)" }}
          >
            <div className="flex-1 min-w-[200px] space-y-1">
              <label className="z-text-sec block">Profile 名称（仅支持 a-z / 0-9 / _ / -）</label>
              <input
                type="text"
                value={newProfileName}
                onChange={(e) => setNewProfileName(e.target.value)}
                placeholder="例如 laptop、hk-vps、staging"
                className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
              />
            </div>
            <button
              type="button"
              onClick={() => setShowCreateProfile(false)}
              className="px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
            >
              取消
            </button>
            <button
              type="button"
              disabled={creatingProfile}
              onClick={() => void handleCreateCustomProfile()}
              className="inline-flex items-center gap-1 px-3.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
            >
              <Plus size={12} />
              <span>{creatingProfile ? "创建中..." : "创建并切换视图"}</span>
            </button>
          </div>
        )}

        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5">
          {profiles.map((item) => {
            const isSelected = viewProfile === item.profile;
            const isActive = activeProfile === item.profile;
            const presetMeta = PROFILE_PRESET_EXAMPLES[item.profile];
            const canDelete = !item.builtin && !isActive;
            return (
              <div
                key={item.profile}
                onClick={() => void handleSelectViewProfile(item.profile)}
                className={`p-3 rounded-xl cursor-pointer transition-all flex flex-col justify-between gap-1.5 ${
                  isSelected ? "ring-2 ring-zinc-900 dark:ring-zinc-200" : "z-row-hover"
                }`}
                style={{ background: "var(--bg-input)", border: "1px solid var(--hairline)" }}
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-1.5 font-semibold min-w-0">
                    <span className={isActive ? "status-dot-green shrink-0" : "status-dot-amber shrink-0"} />
                    <span className="truncate">{item.label}</span>
                  </div>
                  <div className="flex items-center gap-1 shrink-0">
                    {isActive && (
                      <span className="px-1.5 py-0.5 rounded-md border z-pill-success font-mono-num text-[10.5px]">
                        生效中
                      </span>
                    )}
                    {canDelete && (
                      <button
                        type="button"
                        disabled={deletingProfile === item.profile}
                        onClick={(e) => {
                          e.stopPropagation();
                          void handleDeleteProfile(item.profile);
                        }}
                        title={`删除自定义 Profile [${item.profile}]`}
                        className="p-1 rounded-md z-text-muted hover:text-rose-500 cursor-pointer"
                      >
                        <Trash2 size={11} />
                      </button>
                    )}
                  </div>
                </div>
                <div className="z-text-muted text-[11px] flex items-center justify-between gap-2">
                  <span className="truncate">{presetMeta?.subtitle || `自定义环境 (${item.profile})`}</span>
                  <span className="font-mono-num shrink-0">
                    {item.total} 节点{item.clash_count > 0 ? ` · 多端 ${item.clash_count}` : ""}
                  </span>
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {/* 3 Tab 导航 */}
      <div className="flex border-b z-border gap-6 text-sm">
        {(
          [
            {
              k: "nodes",
              label: "代理节点池",
              icon: <Globe size={15} />,
              badge: `${getSummaryHealthy(summary)}/${summary.total}`,
            },
            {
              k: "multiport",
              label: "多端代理 (Clash/Mihomo)",
              icon: <Sparkles size={15} />,
              badge: multiportEnabled ? "已启用" : "已关闭",
            },
            {
              k: "policy",
              label: "熔断与路由策略",
              icon: <Settings2 size={15} />,
              badge: `${breakerPolicy.fail_threshold}次/${breakerPolicy.cooldown_sec}s`,
            },
          ] as const
        ).map((t) => (
          <button
            key={t.k}
            type="button"
            onClick={() => setActiveTab(t.k)}
            title={
              t.k === "nodes"
                ? "在线可用节点 / 当前 Profile 全部节点（未检测与测活异常不计入在线可用）"
                : undefined
            }
            className={`pb-2.5 font-medium border-b-2 cursor-pointer transition-colors flex items-center gap-2 ${
              activeTab === t.k
                ? "border-current z-text"
                : "border-transparent z-text-muted hover:z-text"
            }`}
          >
            {t.icon}
            <span>{t.label}</span>
            <span className="px-1.5 py-0.2 rounded-full text-xs z-muted font-mono-num">
              {t.badge}
            </span>
          </button>
        ))}
      </div>

      {/* ─── TAB 1: 代理节点池 ──────────────────────────────────── */}
      {activeTab === "nodes" && (
        <div className="space-y-3 text-xs">
          {/* 当前运行 Profile 与 Mihomo 多端节点脱节提示/一键打通 */}
          {viewProfile !== activeProfile && clashNodesInView.length > 0 && (
            <div className="rounded-xl border border-sky-500/30 bg-sky-500/8 px-3.5 py-2.5 flex flex-wrap items-center justify-between gap-2 text-sky-800 dark:text-sky-200">
              <div className="min-w-0 flex-1 leading-relaxed">
                当前主运行环境为 <code className="font-mono-num font-semibold">[{activeProfile}]</code>，而这{" "}
                <strong>{clashNodesInView.length}</strong> 个 Mihomo 多端节点位于{" "}
                <code className="font-mono-num font-semibold">[{viewProfile}]</code>。
                若希望在号池「出口代理绑定」中直接看到并随机分配它们，可一键纳入当前环境或切换主运行环境。
              </div>
              <div className="flex flex-wrap items-center gap-2 shrink-0">
                <button
                  type="button"
                  disabled={enablingActiveMultiport}
                  onClick={() => void handleIncludeMihomoInActiveProfile()}
                  className="inline-flex items-center gap-1.5 px-3 py-1 rounded-lg z-primary-btn font-medium cursor-pointer disabled:opacity-50"
                >
                  {enablingActiveMultiport ? (
                    <Loader2 size={12} className="animate-spin" />
                  ) : (
                    <Sparkles size={12} />
                  )}
                  <span>纳入 [{activeProfile}] 可用绑定列表</span>
                </button>
                <button
                  type="button"
                  disabled={switchingProfile}
                  onClick={() => void handleActivateProfile(viewProfile)}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-sky-500/40 bg-sky-500/10 font-medium cursor-pointer hover:bg-sky-500/20 disabled:opacity-50"
                >
                  <Server size={11} />
                  <span>切换 [{viewProfile}] 为主环境</span>
                </button>
              </div>
            </div>
          )}

          {viewProfile === activeProfile &&
            !multiportEnabled &&
            otherProfileMultiportCount > 0 && (
              <div className="rounded-xl border border-sky-500/30 bg-sky-500/8 px-3.5 py-2.5 flex flex-wrap items-center justify-between gap-2 text-sky-800 dark:text-sky-200">
                <span>
                  当前运行环境 <code className="font-mono-num font-semibold">[{activeProfile}]</code> 尚未启用多端代理，检测到{" "}
                  <code className="font-mono-num font-semibold">[{multiportSourceProfile || "vps"}]</code> 已有{" "}
                  <strong>{otherProfileMultiportCount}</strong> 个已生成的 Mihomo 多端节点。
                </span>
                <button
                  type="button"
                  disabled={enablingActiveMultiport}
                  onClick={() => void handleIncludeMihomoInActiveProfile()}
                  className="inline-flex items-center gap-1.5 px-3 py-1 rounded-lg z-primary-btn font-medium cursor-pointer disabled:opacity-50"
                >
                  {enablingActiveMultiport ? (
                    <Loader2 size={12} className="animate-spin" />
                  ) : (
                    <Sparkles size={12} />
                  )}
                  <span>一键纳入 Mihomo 多端节点 ({otherProfileMultiportCount})</span>
                </button>
              </div>
            )}

          {/* 来源快速筛选 + 一键测活 Mihomo 节点 */}
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="z-text-muted text-[11px] mr-0.5">来源：</span>
              {(
                [
                  { k: "all", label: `全部来源 (${nodes.length})` },
                  {
                    k: "manual",
                    label: `手动节点 (${nodes.filter((n) => n.source !== "clash_sub").length})`,
                  },
                  {
                    k: "clash_sub",
                    label: `Mihomo 同步 (${clashNodesInView.length})`,
                  },
                ] as const
              ).map((pill) => (
                <button
                  key={pill.k}
                  type="button"
                  onClick={() => setSourceFilter(pill.k)}
                  className={`px-2.5 py-1 rounded-lg border transition-colors cursor-pointer ${
                    sourceFilter === pill.k
                      ? "z-primary-btn border-transparent font-medium"
                      : "z-border z-surface z-text-sec z-ghost-btn"
                  }`}
                >
                  {pill.label}
                </button>
              ))}
              {clashNodesInView.length > 0 && (
                <button
                  type="button"
                  disabled={probingMihomoNodes || filteredMihomoCount === 0}
                  onClick={() => void handleProbeFilteredMihomo()}
                  className="inline-flex items-center gap-1.5 px-3 py-1 rounded-lg border border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300 hover:bg-sky-500/20 font-medium cursor-pointer disabled:opacity-50"
                  title="仅对当前筛选范围内的 Mihomo 多端节点并发测活并回写健康态"
                >
                  <Activity
                    size={12}
                    className={probingMihomoNodes ? "animate-spin" : ""}
                  />
                  <span>
                    {probingMihomoNodes
                      ? "测活 Mihomo 中..."
                      : `一键测活 Mihomo 节点 (${filteredMihomoCount})`}
                  </span>
                </button>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <div className="relative">
                <Search size={13} className="absolute left-2.5 top-2 z-text-muted pointer-events-none" />
                <input
                  type="text"
                  value={nodeSearch}
                  onChange={(e) => setNodeSearch(e.target.value)}
                  placeholder="搜索节点名 / 地区 / IP / 端口..."
                  className="pl-8 pr-3 py-1.5 rounded-xl p-input w-56 text-xs"
                />
              </div>
              <button
                type="button"
                onClick={() => {
                  setBatchText(nodes.map((n) => n.url).join("\n"));
                  setBatchMode("replace");
                  setBatchEditorOpen((v) => !v);
                }}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer"
              >
                <Edit3 size={12} />
                <span>批量文本导入/编辑</span>
              </button>
              <button
                type="button"
                disabled={loading}
                onClick={() => void loadProxies(viewProfile)}
                className="p-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                title="刷新节点列表"
              >
                <RefreshCw size={13} className={loading ? "animate-spin" : ""} />
              </button>
            </div>
          </div>

          {/* 状态筛选栏 */}
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="z-text-muted text-[11px] mr-0.5">状态：</span>
            {(
              [
                { k: "all", label: `全部状态 (${nodes.length})` },
                { k: "healthy", label: `在线可用 (${stateCounts.healthy})` },
                { k: "unchecked", label: `未检测 (${stateCounts.unchecked})` },
                { k: "failed", label: `测活异常 (${stateCounts.failed})` },
                { k: "cooling", label: `熔断中 (${stateCounts.cooling})` },
                { k: "disabled", label: `已停用 (${stateCounts.disabled})` },
              ] as const
            ).map((pill) => (
              <button
                key={pill.k}
                type="button"
                onClick={() => setNodeFilter(pill.k)}
                className={`px-2.5 py-1 rounded-lg border transition-colors cursor-pointer ${
                  nodeFilter === pill.k
                    ? "p-chip-active font-medium"
                    : "z-border z-surface z-text-sec z-ghost-btn"
                }`}
              >
                {pill.label}
              </button>
            ))}
          </div>

          {/* 地区快速筛选 Pill */}
          {regionPills.length > 1 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                onClick={() => setRegionFilter("ALL")}
                className={`px-2 py-0.5 rounded-lg border text-[11px] cursor-pointer ${
                  regionFilter === "ALL" ? "z-primary-btn border-transparent font-medium" : "z-border z-surface z-text-sec"
                }`}
              >
                全部地区
              </button>
              {regionPills.map((rp) => (
                <button
                  key={rp.code}
                  type="button"
                  onClick={() => setRegionFilter(rp.code)}
                  className={`px-2 py-0.5 rounded-lg border text-[11px] cursor-pointer ${
                    regionFilter === rp.code
                      ? "z-primary-btn border-transparent font-medium"
                      : "z-border z-surface z-text-sec"
                  }`}
                >
                  {rp.info ? `${rp.info.flag} ${rp.info.code}` : rp.code}{" "}
                  <span className="font-mono-num opacity-75">{rp.count}</span>
                </button>
              ))}
            </div>
          )}

          {/* 批量文本编辑展开区 */}
          {batchEditorOpen && (
            <div className="p-card rounded-2xl p-4 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="font-semibold">
                  批量文本导入 / 编辑 Profile [{viewProfile}] 手动代理列表
                </div>
                <div className="flex items-center gap-2">
                  {PROFILE_PRESET_EXAMPLES[viewProfile] && (
                    <button
                      type="button"
                      onClick={() => setBatchText(PROFILE_PRESET_EXAMPLES[viewProfile].example)}
                      className="px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer"
                    >
                      填入 {viewProfile} 示例
                    </button>
                  )}
                  <select
                    value={batchMode}
                    onChange={(e) => setBatchMode(e.target.value as "replace" | "append")}
                    className="px-2.5 py-1 rounded-lg p-input"
                  >
                    <option value="replace">全量覆盖手动节点</option>
                    <option value="append">仅增量追加新节点</option>
                  </select>
                </div>
              </div>
              <textarea
                rows={4}
                value={batchText}
                onChange={(e) => setBatchText(e.target.value)}
                placeholder="每行一条代理地址，例如 http://127.0.0.1:10809 或 socks5://user:pass@1.2.3.4:1080"
                className="w-full p-3 rounded-xl p-code-box font-mono-num resize-y"
              />
              <div className="flex justify-end gap-2">
                <button
                  type="button"
                  onClick={() => setBatchEditorOpen(false)}
                  className="px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                >
                  取消
                </button>
                <button
                  type="button"
                  disabled={savingBatch}
                  onClick={() => void handleSaveBatchText()}
                  className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
                >
                  <Save size={12} />
                  <span>{savingBatch ? "保存中..." : "保存并同步运行池"}</span>
                </button>
              </div>
            </div>
          )}

          {/* 多端停用保留提示 */}
          {!multiportEnabled && multiportNodeCount > 0 && (
            <div className="rounded-xl border border-amber-500/30 bg-amber-500/8 px-3.5 py-2.5 flex flex-wrap items-center justify-between gap-2 text-amber-800 dark:text-amber-300">
              <span>
                当前 Profile [{viewProfile}] 存在 <strong>{multiportNodeCount}</strong> 个 Clash 多端口节点处于「已关闭」保留状态（不参与请求调度与号池选择）。
              </span>
              <button
                type="button"
                onClick={() => setActiveTab("multiport")}
                className="font-medium underline cursor-pointer"
              >
                前往「多端代理」开启
              </button>
            </div>
          )}

          {/* Mihomo 未运行提示：当前 Profile 含 Clash 多端口节点，但本机 Controller 不可达 */}
          {mihomoDown && (
            <div
              role="alert"
              className="rounded-xl border border-amber-500/30 bg-amber-500/8 px-3.5 py-2.5 flex flex-wrap items-start justify-between gap-2 text-amber-800 dark:text-amber-300"
            >
              <div className="flex items-start gap-2 min-w-0">
                <AlertTriangle size={14} className="shrink-0 mt-0.5" />
                <div className="space-y-1 min-w-0">
                  <div className="font-medium">Mihomo Controller 未运行：本地多端口代理监听未启动</div>
                  <div className="leading-relaxed">
                    Mihomo External Controller（<code className="font-mono-num">{mihomoStatus?.api_url || "http://127.0.0.1:9090"}</code>
                    ）当前不可达{multiportRange ? `，${multiportRange} 未在本地监听` : ""}。
                    此时对多端节点测活会直接报「连接被拒绝」，无法判断节点出口是否正常；本地调试请先启动 Mihomo
                    （加载已生成的 Mihomo 配置）后再测活。
                  </div>
                  {mihomoStatus?.error && (
                    <div className="text-[11px] font-mono-num opacity-80 break-all">{mihomoStatus.error}</div>
                  )}
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-2 shrink-0">
                <button
                  type="button"
                  disabled={mihomoBusy}
                  onClick={() => void refreshMihomo()}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-amber-500/40 bg-amber-500/10 font-medium cursor-pointer hover:bg-amber-500/20 disabled:opacity-50"
                >
                  <RefreshCw size={11} className={checkingMihomo ? "animate-spin" : ""} />
                  <span>重新检测</span>
                </button>
                <button
                  type="button"
                  onClick={() => setActiveTab("multiport")}
                  className="font-medium underline cursor-pointer"
                >
                  前往「多端代理」
                </button>
              </div>
            </div>
          )}

          {/* 全宽结构化节点表格 */}
          <div className="p-card rounded-2xl overflow-hidden">
            <div className="overflow-x-auto">
              <table className="w-full text-left border-collapse text-xs">
                <thead>
                  <tr className="border-b z-border z-text-muted" style={{ background: "var(--bg-input)" }}>
                    <th className="py-2.5 px-3.5 font-medium">节点名称 / 地区</th>
                    <th className="py-2.5 px-3 font-medium">代理入口与协议</th>
                    <th className="py-2.5 px-3 font-medium">出口 IP / 识别地区</th>
                    <th className="py-2.5 px-3 font-medium">健康状态与延迟</th>
                    <th className="py-2.5 px-3 font-medium">跨渠道绑定账号</th>
                    <th className="py-2.5 px-4 font-medium text-right">操作</th>
                  </tr>
                </thead>
                <tbody className="divide-y z-border">
                  {filteredNodes.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="py-12 text-center z-text-muted">
                        {nodes.length === 0 ? (
                          <div className="space-y-2">
                            <div>当前 Profile [{viewProfile}] 暂无代理节点</div>
                            <button
                              type="button"
                              onClick={() => setCreateNodeOpen(true)}
                              className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer"
                            >
                              <Plus size={13} />
                              <span>添加第一个代理节点</span>
                            </button>
                          </div>
                        ) : (
                          "当前筛选或搜索条件下无匹配节点"
                        )}
                      </td>
                    </tr>
                  ) : (
                    filteredNodes.map((node) => {
                      const key = node.id || node.url;
                      const regionInfo = getRegionInfo(getEffectiveNodeRegion(node));
                      const displayName = getProxyDisplayName(node);
                      const port = extractProxyPort(node);
                      const hostPort = extractProxyHostPort(node.url);
                      const coolStr =
                        node.status === "cooling"
                          ? formatRemainingCountdown(node.cooldown_until, nowMs)
                          : "";
                      const visualState = getProxyVisualState(node);
                      const isDisabledNode = visualState === "disabled";
                      const isCoolingNode = visualState === "cooling";
                      const errorExplain = explainProxyError(node.last_error);
                      const errorHasHint = !isDisabledNode && Boolean(errorExplain.hint);
                      const lastCheckedText = node.last_checked
                        ? `检测于 ${formatClockTime(node.last_checked)}`
                        : "尚未测活";
                      const provEntries = Object.entries(node.bound_by_provider || {}).filter(
                        ([, c]) => c > 0
                      );

                      return (
                        <tr
                          key={key}
                          className={`z-row-hover transition-colors ${isDisabledNode ? "opacity-65" : ""}`}
                        >
                          {/* 1. 节点名（主） / 地区 / 来源 */}
                          <td className="py-2.5 px-3.5 max-w-[280px]">
                            <div className="flex items-center gap-1.5 min-w-0">
                              <span className="font-semibold text-[12.5px] z-text truncate" title={displayName}>
                                {displayName}
                              </span>
                              {regionInfo && (
                                <span className="px-1.5 py-0.25 rounded border z-pill-info font-mono-num text-[10px] shrink-0">
                                  {regionInfo.flag} {regionInfo.code}
                                </span>
                              )}
                              <span
                                className={`px-1.5 py-0.25 rounded border text-[10px] shrink-0 ${
                                  node.source === "clash_sub"
                                    ? "border-sky-500/30 bg-sky-500/10 text-sky-700 dark:text-sky-300"
                                    : "z-border z-text-muted"
                                }`}
                              >
                                {getProxySourceLabel(node.source)}
                              </span>
                              {node.source === "clash_sub" &&
                                node.profile &&
                                node.profile !== viewProfile && (
                                  <span className="px-1.5 py-0.25 rounded border z-border text-[10px] font-mono-num z-text-muted shrink-0">
                                    {node.profile}
                                  </span>
                                )}
                            </div>
                            {node.remark && (
                              <div className="text-[11px] z-text-muted truncate mt-0.5" title={node.remark}>
                                备注：{node.remark}
                              </div>
                            )}
                          </td>

                          {/* 2. 代理入口 URL 与端口 */}
                          <td className="py-2.5 px-3 font-mono-num">
                            <div className="z-text-sec truncate max-w-[220px]" title={maskProxyURL(node.url)}>
                              {maskProxyURL(node.url)}
                            </div>
                            <div className="text-[11px] z-text-muted">
                              {(node.protocol || "http").toUpperCase()} ·{" "}
                              {port > 0 ? `端口 :${port}` : hostPort}
                            </div>
                          </td>

                          {/* 3. 出口 IP / 自动识别地区 */}
                          <td className="py-2.5 px-3 font-mono-num">
                            {node.exit_ip ? (
                              <div>
                                <div className="z-text">{node.exit_ip}</div>
                                {node.detected_region && (
                                  <div className="text-[11px] z-text-muted">
                                    Trace 归属：{node.detected_region}
                                  </div>
                                )}
                              </div>
                            ) : (
                              <span className="z-text-muted">待探活识别</span>
                            )}
                          </td>

                          {/* 4. 健康态 + 延迟 + 失败计数（状态徽标按 5 态渲染，未检测 / 测活异常不再显示为在线可用） */}
                          <td className="py-2.5 px-3">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <ProxyHealthBadge state={visualState} />
                              {visualState === "healthy" && node.latency_ms > 0 && (
                                <span
                                  className={`font-mono-num font-semibold ${getLatencyColorClass(node.latency_ms)}`}
                                >
                                  {node.latency_ms}ms
                                </span>
                              )}
                              {coolStr && (
                                <span className="font-mono-num text-[11px] text-amber-600 dark:text-amber-400">
                                  {coolStr}
                                </span>
                              )}
                            </div>
                            <div className="text-[11px] font-mono-num z-text-muted mt-0.5">
                              {/* 失败计数仅运行内存池节点有意义；其他 Profile / 停用节点的测活结果来自持久化记录 */}
                              {node.in_runtime_pool !== false
                                ? `连续失败 ${node.consecutive_errors} · 累计 ${node.total_failures}${
                                    node.waf_blocked ? " · WAF标记" : ""
                                  } · `
                                : node.waf_blocked
                                  ? "WAF标记 · "
                                  : ""}
                              {lastCheckedText}
                            </div>
                            {node.last_error && (
                              <div className="mt-1 max-w-[240px]">
                                {errorHasHint && (
                                  <div
                                    className="text-[11px] text-rose-600 dark:text-rose-400 leading-snug"
                                    title={node.last_error}
                                  >
                                    {errorExplain.hint}
                                  </div>
                                )}
                                <div
                                  className={`text-[10.5px] font-mono-num truncate ${
                                    errorHasHint || isDisabledNode ? "z-text-muted" : "text-rose-500 dark:text-rose-400"
                                  }`}
                                  title={node.last_error}
                                >
                                  {errorHasHint ? `原始错误：${node.last_error}` : node.last_error}
                                </div>
                              </div>
                            )}
                          </td>

                          {/* 5. 跨渠道绑定账号数 */}
                          <td className="py-2.5 px-3">
                            <div className="font-mono-num font-medium">
                              {node.bound_accounts} 个账号
                            </div>
                            {provEntries.length > 0 && (
                              <div className="flex flex-wrap gap-1 mt-0.5">
                                {provEntries.map(([pid, cnt]) => (
                                  <span
                                    key={pid}
                                    className="px-1.5 py-0.25 rounded border z-border text-[10px] z-text-muted font-mono-num"
                                  >
                                    {PROVIDER_LABELS[pid] || pid} {cnt}
                                  </span>
                                ))}
                              </div>
                            )}
                          </td>

                          {/* 6. 单节点操作 */}
                          <td className="py-2.5 px-4 text-right whitespace-nowrap">
                            <div className="inline-flex items-center justify-end gap-1.5">
                              <button
                                type="button"
                                disabled={probingNodeKey === key}
                                onClick={() => void handleProbeSingleNode(node)}
                                title="单节点测活并识别出口 IP"
                                className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer disabled:opacity-50"
                              >
                                <Activity
                                  size={11}
                                  className={probingNodeKey === key ? "animate-spin" : ""}
                                />
                                <span>测活</span>
                              </button>
                              {(isCoolingNode || isDisabledNode) && (
                                <button
                                  type="button"
                                  disabled={resettingNodeKey === key}
                                  onClick={() => void handleResetSingleNode(node)}
                                  title="立即解除熔断并重新启用"
                                  className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-300 font-medium cursor-pointer hover:bg-amber-500/20 disabled:opacity-50"
                                >
                                  <RotateCcw
                                    size={11}
                                    className={resettingNodeKey === key ? "animate-spin" : ""}
                                  />
                                  <span>{isDisabledNode ? "启用" : "解除熔断"}</span>
                                </button>
                              )}
                              <button
                                type="button"
                                onClick={() => openEditNodeModal(node)}
                                title="编辑节点 / 原地改 URL 热迁移"
                                className="p-1.5 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer"
                              >
                                <Pencil size={11} />
                              </button>
                              <button
                                type="button"
                                onClick={() => {
                                  setDeleteMigrateBound(true);
                                  setDeletingNode(node);
                                }}
                                title="删除该代理节点"
                                className="p-1.5 rounded-lg border border-rose-500/30 text-rose-500 hover:bg-rose-500/10 cursor-pointer"
                              >
                                <Trash2 size={11} />
                              </button>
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
      )}

      {/* ─── TAB 2: 多端代理 (CLASH / MIHOMO) ─────────────────────── */}
      {activeTab === "multiport" && (
        <div className="space-y-4 text-xs">
          {/* 多端代理独立开关 + Mihomo Controller 存活状态卡片 */}
          <div className="p-card rounded-2xl p-4 sm:p-5 space-y-4">
            <div className="flex flex-col lg:flex-row lg:items-center lg:justify-between gap-4">
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <Power
                    size={16}
                    className={multiportEnabled ? "text-emerald-500" : "z-text-muted"}
                  />
                  <h2 className="text-sm font-semibold">
                    Profile [{viewProfile}] 多端代理开关 (CLASH_MULTIPORT_ENABLED)
                  </h2>
                  <StatusBadge status={multiportEnabled ? "active" : "disabled"} />
                </div>
                <p className="z-text-muted leading-relaxed">
                  关闭后保留数据库内 {clashNodesInView.length} 个多端口节点元数据，仅移出运行池并在号池选择器隐藏；开启前自动探测本机 Mihomo Controller 存活状态。
                </p>
              </div>

              <div className="flex flex-wrap items-center gap-2 shrink-0">
                <button
                  type="button"
                  disabled={checkingMihomo}
                  onClick={() => void refreshMihomo()}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
                >
                  <RefreshCw size={12} className={checkingMihomo ? "animate-spin" : ""} />
                  <span>检测 Mihomo 状态</span>
                </button>
                <button
                  type="button"
                  disabled={togglingMultiport}
                  onClick={() => void handleToggleMultiportClick()}
                  className={`inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl font-medium cursor-pointer disabled:opacity-50 ${
                    multiportEnabled
                      ? "border border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300 hover:bg-amber-500/20"
                      : "z-primary-btn"
                  }`}
                >
                  {togglingMultiport ? (
                    <Loader2 size={13} className="animate-spin" />
                  ) : (
                    <Power size={13} />
                  )}
                  <span>
                    {multiportEnabled ? "停用多端代理" : "启用多端代理"}
                  </span>
                </button>
              </div>
            </div>

            {/* Mihomo 存活探测与独立启动控制台 */}
            <div
              className="rounded-xl p-4 space-y-3.5"
              style={{ background: "var(--bg-input)", border: "1px solid var(--hairline)" }}
            >
              {/* 顶部：Controller 状态、API 地址与多端统计 */}
              <div className="flex flex-col md:flex-row md:items-start md:justify-between gap-3">
                <div className="space-y-1.5 min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span
                      className={
                        mihomoStatus?.reachable
                          ? "status-dot-green shrink-0"
                          : startingMihomo || mihomoLaunch?.state === "starting"
                            ? "status-dot-amber shrink-0 animate-pulse"
                            : "status-dot-amber shrink-0"
                      }
                    />
                    <span className="font-semibold text-[13px] z-text">Mihomo External Controller</span>
                    <span
                      className={`inline-flex items-center px-2 py-0.5 rounded-full border text-[11px] font-medium ${
                        mihomoStatus?.reachable
                          ? "z-pill-success"
                          : startingMihomo || mihomoLaunch?.state === "starting"
                            ? "z-pill-info"
                            : mihomoStatus
                              ? "z-pill-warn"
                              : "z-muted z-border z-text-muted"
                      }`}
                    >
                      {mihomoStatus?.reachable
                        ? `运行中${mihomoStatus.version ? ` (${mihomoStatus.version})` : ""}`
                        : startingMihomo || mihomoLaunch?.state === "starting"
                          ? "启动中…"
                          : mihomoStatus
                            ? "未启动 / 不可达"
                            : "未检测"}
                    </span>
                    {mihomoStatus?.api_url && (
                      <code className="px-2 py-0.5 rounded-md border z-border z-surface font-mono-num text-[11px] z-text-sec">
                        {mihomoStatus.api_url}
                      </code>
                    )}
                  </div>

                  {/* 配置文件状态行 */}
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11.5px] z-text-muted pl-4">
                    {mihomoStatus ? (
                      <>
                        <FileCode2 size={12} className="shrink-0 opacity-75" />
                        {mihomoStatus.config_exists ? (
                          <>
                            <span className="font-medium text-emerald-700 dark:text-emerald-400">配置文件已就绪</span>
                            <code className="font-mono-num z-text-sec break-all">
                              {mihomoStatus.config_path}
                            </code>
                            {mihomoStatus.config_updated_at && (
                              <span className="shrink-0">
                                · 更新于 {formatClockTime(mihomoStatus.config_updated_at)}
                              </span>
                            )}
                          </>
                        ) : (
                          <>
                            <span className="font-medium text-amber-700 dark:text-amber-400">配置文件尚未生成</span>
                            {(mihomoStatus.config_path || clashConfigPath) && (
                              <code className="font-mono-num z-text-sec break-all">
                                {mihomoStatus.config_path || clashConfigPath}
                              </code>
                            )}
                            <span>· 请在下方拉取订阅生成配置</span>
                          </>
                        )}
                      </>
                    ) : (
                      <span>点击上方「检测 Mihomo 状态」校验本地控制器与配置文件</span>
                    )}
                  </div>

                  {/* 简洁的连接诊断（折叠展示原始错误，避免信息挤爆） */}
                  {!mihomoStatus?.reachable && mihomoDiagnostic && (
                    <div className="pl-4 flex flex-wrap items-center gap-1.5 text-[11px] z-text-muted">
                      <AlertTriangle size={12} className="shrink-0 text-amber-500" />
                      <span className="z-text-sec">{mihomoDiagnostic.summary}</span>
                      <span
                        className="font-mono-num opacity-75 truncate max-w-[420px]"
                        title={mihomoDiagnostic.detail}
                      >
                        ({mihomoDiagnostic.detail})
                      </span>
                    </div>
                  )}

                  {mihomoLaunch?.message && !mihomoLaunch.supported && (
                    <div className="pl-4 text-[11px] z-text-muted break-words" role="status">
                      {mihomoLaunch.message}
                    </div>
                  )}
                </div>

                {/* 右侧统计摘要 */}
                <div className="flex flex-wrap items-center gap-1.5 shrink-0 font-mono-num text-[11px]">
                  <span className="px-2 py-1 rounded-lg border z-border z-surface z-text-sec">
                    多端节点 <strong className="z-text">{clashNodesInView.length}</strong>
                  </span>
                  <span className="px-2 py-1 rounded-lg border z-border z-surface z-text-sec">
                    绑定账号 <strong className="z-text">{clashBoundCountInView}</strong>
                  </span>
                  <span className="px-2 py-1 rounded-lg border z-border z-surface z-text-sec">
                    手动备用 <strong className="z-text">{manualNodesInView.length}</strong>
                  </span>
                </div>
              </div>

              {/* 底部：Windows 本机 Mihomo 路径配置与一键启动区 */}
              {mihomoLaunch?.supported && (
                <div className="pt-3 border-t z-border space-y-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="space-y-0.5">
                      <div className="font-medium z-text">Windows 本机独立实例启动</div>
                      <div className="text-[11px] z-text-muted">
                        使用独立运行目录隔离拉起内核，仅监听配置的多端口与 Controller，不干扰桌面 Clash Verge。
                      </div>
                    </div>
                    {mihomoStartControl.isRunning && (
                      <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-xl border z-pill-success font-medium">
                        <Check size={12} />
                        <span>Controller 已运行</span>
                      </span>
                    )}
                  </div>

                  {/* 已发现 / 已保存候选下拉（仅当有多个候选时展示，或有候选时快速切换） */}
                  {mihomoCandidates.length > 0 && (
                    <div className="space-y-1">
                      <label htmlFor="mihomo-deployment-select" className="block text-[11.5px] font-medium z-text-sec">
                        已保存 / 自动发现的 Mihomo 部署
                      </label>
                      <select
                        id="mihomo-deployment-select"
                        className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num text-xs disabled:opacity-50 disabled:cursor-not-allowed"
                        value={selectedDeployment?.id ?? ""}
                        disabled={mihomoBusy || !!mihomoStatusError || !mihomoLaunch.can_select}
                        onChange={(event) => void saveMihomoDeployment(event.target.value)}
                      >
                        {!selectedDeployment && (
                          <option value="" disabled>
                            {mihomoLaunch.selected_id ? "已选部署不可用，请重新选择或更新下方路径" : "请选择要启动的部署"}
                          </option>
                        )}
                        {mihomoCandidates.map(({ id, path, source }) => (
                          <option key={id} value={id}>
                            {source === "custom" ? `[手动指定] ${path}` : `[自动发现] ${path}`}
                          </option>
                        ))}
                      </select>
                    </div>
                  )}

                  {/* 可执行文件路径输入 + 保存路径 + 一键启动操作行 */}
                  <div className="space-y-1.5">
                    <label htmlFor="mihomo-custom-path-input" className="block text-[11.5px] font-medium z-text-sec">
                      本机 Mihomo 可执行文件路径
                    </label>
                    <div className="flex flex-col sm:flex-row items-stretch sm:items-center gap-2">
                      <input
                        id="mihomo-custom-path-input"
                        type="text"
                        className="flex-1 min-w-0 px-3 py-1.5 rounded-xl p-input font-mono-num text-xs disabled:opacity-50 disabled:cursor-not-allowed"
                        value={mihomoPathInput}
                        placeholder="例如 D:\programs\clash verge\verge-mihomo.exe"
                        disabled={mihomoBusy || !!mihomoStatusError || !mihomoLaunch.can_select}
                        onChange={(event) => {
                          mihomoPathEditedRef.current = true;
                          setMihomoPathInput(event.target.value);
                        }}
                        onKeyDown={(event) => {
                          if (event.key === "Enter") {
                            event.preventDefault();
                            void saveMihomoPath();
                          }
                        }}
                      />
                      <div className="flex items-center gap-2 shrink-0">
                        <button
                          type="button"
                          className="inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed whitespace-nowrap"
                          disabled={
                            mihomoBusy ||
                            !!mihomoStatusError ||
                            !mihomoLaunch.can_select ||
                            !mihomoPathInput.trim()
                          }
                          onClick={() => void saveMihomoPath()}
                        >
                          {selectingMihomo ? <Loader2 size={12} className="animate-spin" /> : <Save size={12} />}
                          <span>保存路径</span>
                        </button>
                        {!mihomoStartControl.isRunning && (
                          <button
                            type="button"
                            className="inline-flex items-center justify-center gap-1.5 px-3.5 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed whitespace-nowrap"
                            onClick={() => void launchMihomo()}
                            disabled={mihomoStartControl.disabled}
                            aria-describedby={mihomoStartControl.reason ? "mihomo-start-reason" : undefined}
                            title={mihomoStartControl.reason || "使用隔离运行目录启动 Mihomo"}
                          >
                            {startingMihomo ? <Loader2 size={12} className="animate-spin" /> : <Power size={12} />}
                            <span>
                              {startingMihomo
                                ? "启动中..."
                                : mihomoStartControl.needsSaveBeforeStart
                                  ? "保存并一键启动"
                                  : "一键启动 Mihomo"}
                            </span>
                          </button>
                        )}
                      </div>
                    </div>
                    <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] z-text-muted">
                      <span>仅允许本机绝对路径常规文件：mihomo.exe / verge-mihomo.exe / verge-mihomo-alpha.exe</span>
                      {mihomoLaunch.working_dir && (
                        <span className="font-mono-num truncate max-w-full" title={mihomoLaunch.working_dir}>
                          运行目录：{mihomoLaunch.working_dir}
                        </span>
                      )}
                    </div>
                  </div>

                  {/* 状态 / 禁用原因 / 操作反馈提示条 */}
                  {!mihomoLaunch.can_select && mihomoLaunch.select_reason && !mihomoStartControl.isRunning && (
                    <div className="rounded-lg border border-amber-500/30 bg-amber-500/8 px-3 py-2 text-[11.5px] text-amber-800 dark:text-amber-300">
                      {mihomoLaunch.select_reason}
                    </div>
                  )}
                  {mihomoStartControl.reason && !mihomoStartControl.isRunning && !startingMihomo && !selectingMihomo && !checkingMihomo && (
                    <div
                      id="mihomo-start-reason"
                      className="rounded-lg border z-border z-surface px-3 py-2 text-[11.5px] z-text-sec flex items-center gap-2"
                    >
                      <AlertTriangle size={13} className="shrink-0 text-amber-500" />
                      <span className="break-words">{mihomoStartControl.reason}</span>
                    </div>
                  )}
                </div>
              )}

              {/* 状态错误与操作结果提示 */}
              {mihomoStatusError && (
                <div
                  role="alert"
                  className="rounded-lg border border-rose-500/35 bg-rose-500/10 px-3 py-2 text-[11.5px] text-rose-700 dark:text-rose-300 flex items-center gap-2"
                >
                  <AlertTriangle size={13} className="shrink-0" />
                  <span className="break-words">{mihomoStatusError}</span>
                </div>
              )}
              {mihomoAction && (
                <div
                  role={mihomoAction.error ? "alert" : "status"}
                  className={`rounded-lg border px-3 py-2 text-[11.5px] flex items-center gap-2 ${
                    mihomoAction.error
                      ? "border-rose-500/35 bg-rose-500/10 text-rose-700 dark:text-rose-300"
                      : mihomoStatus?.reachable && !startingMihomo
                        ? "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                        : "z-border z-surface z-text-sec"
                  }`}
                >
                  {mihomoAction.error ? (
                    <AlertTriangle size={13} className="shrink-0" />
                  ) : startingMihomo || selectingMihomo ? (
                    <Loader2 size={13} className="shrink-0 animate-spin" />
                  ) : (
                    <Check size={13} className="shrink-0 text-emerald-500" />
                  )}
                  <span className="break-words">{mihomoAction.text}</span>
                </div>
              )}
            </div>
          </div>

          {/* Clash 订阅转换面板 */}
          <div className="p-card rounded-2xl p-4 sm:p-5 space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <h2 className="text-sm font-semibold flex items-center gap-1.5">
                  <Sparkles size={15} />
                  <span>Clash Verge 机场订阅转 Mihomo 多端口代理池</span>
                </h2>
                <p className="z-text-muted mt-0.5">
                  自动拉取机场订阅、剔除伪节点与高风控地区，按{" "}
                  <code className="font-mono-num">US &gt; JP &gt; SG &gt; TW &gt; KR</code>{" "}
                  优先级映射独立本地端口写入数据库，并默认回写系统配置中心保持单源一致。
                </p>
              </div>
              {clashConfig?.sub_configured && (
                <span className="px-2.5 py-1 rounded-full border z-pill-success font-mono-num">
                  已配置订阅 ({clashConfig.sub_url_masked})
                </span>
              )}
            </div>

            <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
              <div className="md:col-span-2 space-y-1">
                <label className="font-medium z-text-sec block">
                  机场 Clash / Mihomo 订阅链接 (CLASH_SUB_URL，留空使用已保存配置)
                </label>
                <input
                  type="url"
                  value={subUrlInput}
                  onChange={(e) => setSubUrlInput(e.target.value)}
                  placeholder={
                    clashConfig?.sub_configured
                      ? `已配置 ${clashConfig.sub_url_masked}（可留空直接同步，或输入新链接覆盖）`
                      : "https://your-airport.example.com/api/v1/client/subscribe?token=..."
                  }
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
              </div>

              <div className="space-y-1">
                <label className="font-medium z-text-sec block">写入目标 Profile</label>
                <select
                  value={clashTargetProfile}
                  onChange={(e) => {
                    clashTargetUserSelectedRef.current = true;
                    setClashTargetProfile(e.target.value);
                  }}
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                >
                  {profiles.map((p) => (
                    <option key={p.profile} value={p.profile}>
                      {p.label}
                    </option>
                  ))}
                </select>
              </div>

              <div className="grid grid-cols-2 gap-2">
                <div className="space-y-1">
                  <label className="font-medium z-text-sec block">起始端口</label>
                  <input
                    type="number"
                    value={clashStartPort}
                    onChange={(e) => setClashStartPort(Number(e.target.value) || 20001)}
                    className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                  />
                </div>
                <div className="space-y-1">
                  <label className="font-medium z-text-sec block">最大节点数</label>
                  <input
                    type="number"
                    value={clashMaxPorts}
                    onChange={(e) => setClashMaxPorts(Number(e.target.value) || 40)}
                    className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                  />
                </div>
              </div>
            </div>

            <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">监听主机 (LISTEN_HOST)</label>
                <input
                  type="text"
                  value={clashListenHost}
                  onChange={(e) => setClashListenHost(e.target.value)}
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
              </div>
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">地区优先级 (逗号分隔)</label>
                <input
                  type="text"
                  value={clashPriorityRegions}
                  onChange={(e) => setClashPriorityRegions(e.target.value)}
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
              </div>
              <div className="md:col-span-2 space-y-1">
                <label className="font-medium z-text-sec block">
                  剔除伪节点与高风控地区正则 (CLASH_EXCLUDE_REGEX)
                </label>
                <input
                  type="text"
                  value={clashExcludeRegex}
                  onChange={(e) => setClashExcludeRegex(e.target.value)}
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
              </div>
            </div>

            <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">Mihomo 配置路径</label>
                <input
                  type="text"
                  value={clashConfigPath}
                  onChange={(e) => setClashConfigPath(e.target.value)}
                  placeholder="留空按系统默认（Windows: data/mihomo.yaml）"
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
              </div>
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">Mihomo Controller URL</label>
                <input
                  type="text"
                  value={clashMihomoAPI}
                  onChange={(e) => setClashMihomoAPI(e.target.value)}
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
              </div>
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">Controller Secret (可选)</label>
                <input
                  type="password"
                  value={clashMihomoSecret}
                  onChange={(e) => setClashMihomoSecret(e.target.value)}
                  placeholder={clashConfig?.mihomo_secret_configured ? "已配置（留空保持不变）" : "无密钥留空"}
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
              </div>
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">定时同步间隔 (小时, 0=禁用)</label>
                <input
                  type="number"
                  min={0}
                  value={clashSyncInterval}
                  onChange={(e) => setClashSyncInterval(Math.max(0, Number(e.target.value) || 0))}
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
              </div>
            </div>

            <details className="rounded-xl p-2.5 border z-border">
              <summary className="cursor-pointer font-medium z-text-sec">
                可选：直接粘贴 Clash YAML 或 Base64 订阅内容（离线转换/无需服务器直连机场订阅域名）
              </summary>
              <textarea
                rows={3}
                value={rawSubInput}
                onChange={(e) => setRawSubInput(e.target.value)}
                placeholder="在此粘贴 Clash YAML (含 proxies:) 或 Base64 节点列表（留空则通过上方订阅 URL 拉取）"
                className="w-full mt-2 p-2.5 rounded-xl p-code-box font-mono-num resize-y"
              />
            </details>

            <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
              <div className="flex flex-wrap items-center gap-4">
                <label className="inline-flex items-center gap-1.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={clashReloadMihomo}
                    onChange={(e) => setClashReloadMihomo(e.target.checked)}
                  />
                  <span>生成配置并热重载 Mihomo</span>
                </label>
                <label className="inline-flex items-center gap-1.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={clashEnableMultiport}
                    onChange={(e) => setClashEnableMultiport(e.target.checked)}
                  />
                  <span>同步后启用多端代理开关</span>
                </label>
                <label className="inline-flex items-center gap-1.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={clashActivateAfterSync}
                    onChange={(e) => setClashActivateAfterSync(e.target.checked)}
                  />
                  <span>立即设为主运行环境</span>
                </label>
                <label className="inline-flex items-center gap-1.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={clashSaveSettings}
                    onChange={(e) => setClashSaveSettings(e.target.checked)}
                  />
                  <span>默认回写系统配置中心 (推荐)</span>
                </label>
              </div>

              <div className="flex items-center gap-2">
                {lastClashResult?.generated_config && (
                  <button
                    type="button"
                    onClick={() => setShowGeneratedYaml((v) => !v)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer"
                  >
                    <FileCode2 size={13} />
                    <span>{showGeneratedYaml ? "隐藏 Mihomo YAML" : "预览 Mihomo YAML"}</span>
                  </button>
                )}
                <button
                  type="button"
                  disabled={syncingClash}
                  onClick={() => void handleSyncClash()}
                  className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
                >
                  <RefreshCw size={13} className={syncingClash ? "animate-spin" : ""} />
                  <span>{syncingClash ? "转换入库中..." : "一键拉取订阅 & 生成多端口"}</span>
                </button>
              </div>
            </div>

            {showGeneratedYaml && lastClashResult?.generated_config && (
              <div className="rounded-xl overflow-hidden p-code-box">
                <div className="px-3 py-2 border-b z-border flex items-center justify-between">
                  <span className="font-mono-num z-text-muted">
                    {lastClashResult.config_path || clashConfigPath} · 端口{" "}
                    {lastClashResult.start_port}..{lastClashResult.end_port} ({lastClashResult.mapped_count}{" "}
                    节点)
                  </span>
                  <button
                    type="button"
                    onClick={() => void handleCopyYaml()}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    {copiedYaml ? <Check size={12} /> : <Copy size={12} />}
                    <span>{copiedYaml ? "已复制" : "复制 YAML"}</span>
                  </button>
                </div>
                <pre className="p-3 font-mono-num text-xs max-h-60 overflow-auto m-0">
                  {lastClashResult.generated_config}
                </pre>
              </div>
            )}
          </div>
        </div>
      )}

      {/* ─── TAB 3: 熔断与路由策略 ───────────────────────────────── */}
      {activeTab === "policy" && (
        <div className="p-card rounded-2xl p-4 sm:p-5 space-y-5 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 className="text-sm font-semibold flex items-center gap-2">
                <Shield size={15} className="text-emerald-500" />
                <span>熔断策略、单节点保护与探活配置</span>
              </h2>
              <p className="z-text-muted mt-0.5">
                与「系统配置中心」共用同一份数据库参数（<code className="font-mono-num">system_setting_records</code>），保存后立即热重载生效。
              </p>
            </div>
            <div className="flex items-center gap-2">
              <select
                value={policyScope}
                onChange={(e) => setPolicyScope(e.target.value)}
                className="px-2.5 py-1.5 rounded-xl p-input font-mono-num"
              >
                <option value="global">写入 Scope: 全局默认 (global)</option>
                <option value={viewProfile}>写入 Scope: 当前环境 ({viewProfile})</option>
              </select>
              <a
                href="#/settings"
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium"
              >
                <span>系统配置中心 (.env 导入/Diff)</span>
                <ExternalLink size={11} />
              </a>
            </div>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
            <div className="space-y-1">
              <label className="font-medium z-text-sec block">
                连续失败熔断阈值 (PROXY_BREAKER_FAIL_THRESHOLD)
              </label>
              <input
                type="number"
                min={1}
                max={20}
                value={policyForm.fail_threshold}
                onChange={(e) =>
                  setPolicyForm((f) => ({ ...f, fail_threshold: Number(e.target.value) || 3 }))
                }
                className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
              />
              <p className="text-[11px] z-text-muted">推荐 3 次，冷却期内不再重复滑动续期</p>
            </div>

            <div className="space-y-1">
              <label className="font-medium z-text-sec block">
                基础冷却时长 秒 (PROXY_BREAKER_COOLDOWN_SEC)
              </label>
              <input
                type="number"
                min={5}
                max={3600}
                value={policyForm.cooldown_sec}
                onChange={(e) =>
                  setPolicyForm((f) => ({ ...f, cooldown_sec: Number(e.target.value) || 60 }))
                }
                className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
              />
              <p className="text-[11px] z-text-muted">默认 60s，期满自动恢复可用</p>
            </div>

            <div className="space-y-1">
              <label className="font-medium z-text-sec block">
                指数退避冷却上限 秒 (PROXY_BREAKER_MAX_COOLDOWN_SEC)
              </label>
              <input
                type="number"
                min={5}
                max={7200}
                value={policyForm.max_cooldown_sec}
                onChange={(e) =>
                  setPolicyForm((f) => ({ ...f, max_cooldown_sec: Number(e.target.value) || 300 }))
                }
                className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
              />
              <label className="inline-flex items-center gap-1.5 pt-1 cursor-pointer">
                <input
                  type="checkbox"
                  checked={policyForm.backoff_enabled}
                  onChange={(e) =>
                    setPolicyForm((f) => ({ ...f, backoff_enabled: e.target.checked }))
                  }
                />
                <span>开启连续熔断指数退避 (PROXY_BREAKER_BACKOFF_ENABLED)</span>
              </label>
            </div>

            <div className="space-y-1">
              <label className="font-medium z-text-sec block">
                探活校验端点 (PROXY_PROBE_URL)
              </label>
              <input
                type="url"
                value={policyForm.probe_url}
                onChange={(e) => setPolicyForm((f) => ({ ...f, probe_url: e.target.value }))}
                className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
              />
              <p className="text-[11px] z-text-muted">
                默认 Cloudflare Trace，测活时自动解析出口 <code className="font-mono-num">ip=</code> 与{" "}
                <code className="font-mono-num">loc=</code>
              </p>
            </div>

            <div className="space-y-1">
              <label className="font-medium z-text-sec block">
                单节点探活超时 秒 (PROXY_PROBE_TIMEOUT_SEC)
              </label>
              <input
                type="number"
                min={1}
                max={30}
                value={policyForm.probe_timeout_sec}
                onChange={(e) =>
                  setPolicyForm((f) => ({ ...f, probe_timeout_sec: Number(e.target.value) || 6 }))
                }
                className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
              />
            </div>

            <div className="space-y-1">
              <label className="font-medium z-text-sec block">
                全局兜底代理地址 (PROXY_URL，可选)
              </label>
              <input
                type="text"
                value={policyForm.proxy_url}
                onChange={(e) => setPolicyForm((f) => ({ ...f, proxy_url: e.target.value }))}
                placeholder="例如 http://127.0.0.1:7890（清空即热移除）"
                className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
              />
              <p className="text-[11px] z-text-muted">修改或清空时实时替换运行时旧种子代理</p>
            </div>
          </div>

          <div
            className="rounded-xl p-3 flex flex-wrap items-center justify-between gap-3"
            style={{ background: "var(--bg-input)", border: "1px solid var(--hairline)" }}
          >
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <input
                type="checkbox"
                checked={policyForm.single_node_protect}
                onChange={(e) =>
                  setPolicyForm((f) => ({ ...f, single_node_protect: e.target.checked }))
                }
              />
              <div>
                <div className="font-semibold">启用单节点保护模式 (PROXY_SINGLE_NODE_PROTECT)</div>
                <div className="text-[11px] z-text-muted">
                  当当前环境仅有 1 个启用代理节点时，WAF 403 不触发硬熔断，传输错误仅施加 15s 短软冷却且不锁死管理台绑定与卡密登录。
                </div>
              </div>
            </label>

            <button
              type="button"
              disabled={savingPolicy}
              onClick={() => void handleSaveBreakerPolicy()}
              className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
            >
              <Save size={13} />
              <span>{savingPolicy ? "保存热重载中..." : "保存策略并热重载"}</span>
            </button>
          </div>
        </div>
      )}

      {/* ─── 新增单节点弹窗 ──────────────────────────────────────── */}
      {createNodeOpen && (
        <div
          className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !creatingNode && setCreateNodeOpen(false)}
        >
          <div
            className="p-surface z-text rounded-2xl max-w-md w-full p-5 shadow-2xl space-y-4 text-xs"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between pb-2.5 border-b z-border">
              <h3 className="text-sm font-semibold">新增代理节点到 [{viewProfile}]</h3>
              <button
                type="button"
                disabled={creatingNode}
                onClick={() => setCreateNodeOpen(false)}
                className="p-1 rounded-lg border z-border z-ghost-btn cursor-pointer"
              >
                <X size={14} />
              </button>
            </div>
            <div className="space-y-3">
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">代理 URL *</label>
                <input
                  type="text"
                  value={createForm.url}
                  onChange={(e) => setCreateForm((f) => ({ ...f, url: e.target.value }))}
                  placeholder="http://127.0.0.1:10809 或 socks5://user:pass@host:1080"
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
              </div>
              <div className="grid grid-cols-2 gap-2.5">
                <div className="space-y-1">
                  <label className="font-medium z-text-sec block">节点名称</label>
                  <input
                    type="text"
                    value={createForm.node_name}
                    onChange={(e) => setCreateForm((f) => ({ ...f, node_name: e.target.value }))}
                    placeholder="例如 美国洛杉矶 #1"
                    className="w-full px-3 py-1.5 rounded-xl p-input"
                  />
                </div>
                <div className="space-y-1">
                  <label className="font-medium z-text-sec block">地区代码 (可自动识别)</label>
                  <select
                    value={createForm.region}
                    onChange={(e) => setCreateForm((f) => ({ ...f, region: e.target.value }))}
                    className="w-full px-3 py-1.5 rounded-xl p-input"
                  >
                    <option value="">自动识别</option>
                    {REGION_CATALOG.map((r) => (
                      <option key={r.code} value={r.code}>
                        {r.flag} {r.name} ({r.code})
                      </option>
                    ))}
                  </select>
                </div>
              </div>
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">备注</label>
                <input
                  type="text"
                  value={createForm.remark}
                  onChange={(e) => setCreateForm((f) => ({ ...f, remark: e.target.value }))}
                  placeholder="可选说明（如住宅 ISP / 仅限 Grok）"
                  className="w-full px-3 py-1.5 rounded-xl p-input"
                />
              </div>
              <label className="inline-flex items-center gap-1.5 cursor-pointer">
                <input
                  type="checkbox"
                  checked={createForm.probe_now}
                  onChange={(e) => setCreateForm((f) => ({ ...f, probe_now: e.target.checked }))}
                />
                <span>保存后立即测活并识别出口 IP / 地区</span>
              </label>
            </div>
            <div className="flex justify-end gap-2 pt-2 border-t z-border">
              <button
                type="button"
                disabled={creatingNode}
                onClick={() => setCreateNodeOpen(false)}
                className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={creatingNode}
                onClick={() => void handleCreateNode()}
                className="px-4 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
              >
                {creatingNode ? "提交中..." : "确认添加"}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* ─── 编辑单节点弹窗（支持 URL 原地热迁移） ──────────────────── */}
      {editingNode && (
        <div
          className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !savingNode && setEditingNode(null)}
        >
          <div
            className="p-surface z-text rounded-2xl max-w-md w-full p-5 shadow-2xl space-y-4 text-xs"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between pb-2.5 border-b z-border">
              <h3 className="text-sm font-semibold">编辑代理节点</h3>
              <button
                type="button"
                disabled={savingNode}
                onClick={() => setEditingNode(null)}
                className="p-1 rounded-lg border z-border z-ghost-btn cursor-pointer"
              >
                <X size={14} />
              </button>
            </div>
            <div className="space-y-3">
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">代理 URL</label>
                <input
                  type="text"
                  value={editForm.url}
                  onChange={(e) => setEditForm((f) => ({ ...f, url: e.target.value }))}
                  className="w-full px-3 py-1.5 rounded-xl p-input font-mono-num"
                />
                {editForm.url.trim() !== editingNode.url && editingNode.bound_accounts > 0 && (
                  <div className="text-[11px] text-sky-600 dark:text-sky-400">
                    修改 URL 后将自动把原绑定的 {editingNode.bound_accounts} 个跨渠道账号无损热迁移到新地址。
                  </div>
                )}
              </div>
              <div className="grid grid-cols-2 gap-2.5">
                <div className="space-y-1">
                  <label className="font-medium z-text-sec block">节点名称</label>
                  <input
                    type="text"
                    value={editForm.node_name}
                    onChange={(e) => setEditForm((f) => ({ ...f, node_name: e.target.value }))}
                    className="w-full px-3 py-1.5 rounded-xl p-input"
                  />
                </div>
                <div className="space-y-1">
                  <label className="font-medium z-text-sec block">地区代码</label>
                  <select
                    value={editForm.region}
                    onChange={(e) => setEditForm((f) => ({ ...f, region: e.target.value }))}
                    className="w-full px-3 py-1.5 rounded-xl p-input"
                  >
                    <option value="">自动 / 未指定</option>
                    {REGION_CATALOG.map((r) => (
                      <option key={r.code} value={r.code}>
                        {r.flag} {r.name} ({r.code})
                      </option>
                    ))}
                  </select>
                </div>
              </div>
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">备注</label>
                <input
                  type="text"
                  value={editForm.remark}
                  onChange={(e) => setEditForm((f) => ({ ...f, remark: e.target.value }))}
                  className="w-full px-3 py-1.5 rounded-xl p-input"
                />
              </div>
              <div className="space-y-1.5 pt-1">
                <label className="inline-flex items-center gap-1.5 cursor-pointer block">
                  <input
                    type="checkbox"
                    checked={editForm.enabled}
                    onChange={(e) => setEditForm((f) => ({ ...f, enabled: e.target.checked }))}
                  />
                  <span>启用该节点参与号池调度</span>
                </label>
                {!editForm.enabled && editingNode.enabled !== false && editingNode.bound_accounts > 0 && (
                  <label className="inline-flex items-center gap-1.5 cursor-pointer block pl-5 text-amber-700 dark:text-amber-300">
                    <input
                      type="checkbox"
                      checked={editForm.migrate_bound}
                      onChange={(e) =>
                        setEditForm((f) => ({ ...f, migrate_bound: e.target.checked }))
                      }
                    />
                    <span>停用同时将该节点上的 {editingNode.bound_accounts} 个账号迁移至其他健康节点</span>
                  </label>
                )}
                <label className="inline-flex items-center gap-1.5 cursor-pointer block">
                  <input
                    type="checkbox"
                    checked={editForm.probe_now}
                    onChange={(e) => setEditForm((f) => ({ ...f, probe_now: e.target.checked }))}
                  />
                  <span>保存后立即测活更新延迟与出口 IP</span>
                </label>
              </div>
            </div>
            <div className="flex justify-end gap-2 pt-2 border-t z-border">
              <button
                type="button"
                disabled={savingNode}
                onClick={() => setEditingNode(null)}
                className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={savingNode}
                onClick={() => void handleSaveEditedNode()}
                className="px-4 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
              >
                {savingNode ? "保存中..." : "保存更改"}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* ─── 删除节点确认弹窗 ────────────────────────────────────── */}
      {deletingNode && (
        <div
          className="fixed inset-0 z-50 bg-black/60 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !confirmingDeleteNode && setDeletingNode(null)}
        >
          <div
            className="p-surface z-text rounded-2xl max-w-md w-full p-5 shadow-2xl space-y-4 text-xs border border-rose-500/30"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center gap-2.5 text-rose-600 dark:text-rose-400">
              <Trash2 size={18} />
              <h3 className="text-sm font-semibold">确认删除代理节点</h3>
            </div>
            <p className="z-text-sec leading-relaxed">
              即将从 Profile [{deletingNode.profile || viewProfile}] 移除节点{" "}
              <code className="font-mono-num font-semibold">{getProxyDisplayName(deletingNode)}</code> (
              {maskProxyURL(deletingNode.url)})。
            </p>
            {deletingNode.bound_accounts > 0 && (
              <div className="rounded-xl border border-amber-500/30 bg-amber-500/10 p-3 space-y-2">
                <div className="font-medium text-amber-800 dark:text-amber-300">
                  当前有 {deletingNode.bound_accounts} 个跨渠道账号正在绑定此节点
                </div>
                <label className="inline-flex items-center gap-1.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={deleteMigrateBound}
                    onChange={(e) => setDeleteMigrateBound(e.target.checked)}
                  />
                  <span>删除后自动迁移至同环境剩余健康节点（推荐）</span>
                </label>
              </div>
            )}
            <div className="flex justify-end gap-2 pt-2 border-t z-border">
              <button
                type="button"
                disabled={confirmingDeleteNode}
                onClick={() => setDeletingNode(null)}
                className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={confirmingDeleteNode}
                onClick={() => void handleConfirmDeleteNode()}
                className="px-4 py-1.5 rounded-xl bg-rose-600 hover:bg-rose-700 text-white font-medium cursor-pointer disabled:opacity-50"
              >
                {confirmingDeleteNode ? "删除中..." : "确认删除"}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* ─── 停用多端代理受影响账号迁移确认弹窗（决策 #6） ─────────── */}
      {disableMultiportModalOpen && (
        <div
          className="fixed inset-0 z-50 bg-black/60 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => !togglingMultiport && setDisableMultiportModalOpen(false)}
        >
          <div
            className="p-surface z-text rounded-2xl max-w-md w-full p-5 shadow-2xl space-y-4 text-xs"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center gap-2.5 text-amber-600 dark:text-amber-400">
              <AlertTriangle size={18} />
              <h3 className="text-sm font-semibold">停用多端代理 · 绑定账号迁移确认</h3>
            </div>
            <p className="z-text-sec leading-relaxed">
              当前 Profile [{viewProfile}] 的多端口节点共绑定了{" "}
              <strong className="font-mono-num">{clashBoundCountInView}</strong> 个跨渠道账号。停用多端代理后，数据库中的多端口节点仍会完整保留以便日后恢复。
            </p>
            <div className="space-y-2">
              <label
                className={`block p-3 rounded-xl border cursor-pointer transition-colors ${
                  disableMigrateStrategy === "fallback_manual"
                    ? "border-primary bg-primary/8"
                    : "z-border z-surface"
                } ${manualNodesInView.length === 0 ? "opacity-55" : ""}`}
              >
                <div className="flex items-start gap-2">
                  <input
                    type="radio"
                    name="disable_strategy"
                    disabled={manualNodesInView.length === 0}
                    checked={disableMigrateStrategy === "fallback_manual"}
                    onChange={() => setDisableMigrateStrategy("fallback_manual")}
                    className="mt-0.5"
                  />
                  <div>
                    <div className="font-semibold">
                      自动迁移至当前 Profile 健康手动代理（推荐）
                    </div>
                    <div className="text-[11px] z-text-muted mt-0.5">
                      {manualNodesInView.length > 0
                        ? `将受影响账号平稳切换至当前可用的 ${manualNodesInView.length} 个手动代理节点，避免请求中断。`
                        : "当前 Profile 暂无可用的手动代理节点，请选择下方保留方案。"}
                    </div>
                  </div>
                </div>
              </label>

              <label
                className={`block p-3 rounded-xl border cursor-pointer transition-colors ${
                  disableMigrateStrategy === "keep_warning"
                    ? "border-primary bg-primary/8"
                    : "z-border z-surface"
                }`}
              >
                <div className="flex items-start gap-2">
                  <input
                    type="radio"
                    name="disable_strategy"
                    checked={disableMigrateStrategy === "keep_warning"}
                    onChange={() => setDisableMigrateStrategy("keep_warning")}
                    className="mt-0.5"
                  />
                  <div>
                    <div className="font-semibold">
                      保留原绑定记录（在号池标黄提示「所属多端代理已停用」）
                    </div>
                    <div className="text-[11px] z-text-muted mt-0.5">
                      保留账号原有多端口绑定关系，重新开启多端代理后可无缝恢复原有端口粘性。
                    </div>
                  </div>
                </div>
              </label>
            </div>
            <div className="flex justify-end gap-2 pt-2 border-t z-border">
              <button
                type="button"
                disabled={togglingMultiport}
                onClick={() => setDisableMultiportModalOpen(false)}
                className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={togglingMultiport}
                onClick={() => void executeToggleMultiport(false, disableMigrateStrategy)}
                className="px-4 py-1.5 rounded-xl bg-amber-600 hover:bg-amber-700 text-white font-medium cursor-pointer disabled:opacity-50"
              >
                {togglingMultiport ? "处理中..." : "确认停用多端代理"}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
