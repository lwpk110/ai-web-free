import React, { Suspense, useLayoutEffect, useEffect, useMemo, useRef, useState } from "react";
import {
  Check,
  Copy,
  Film,
  Flame,
  FolderHeart,
  Globe,
  Image as ImageIcon,
  LayoutGrid,
  ListChecks,
  Loader2,
  Lock,
  Menu,
  Mic,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  Server,
  SlidersHorizontal,
  Sparkles,
  Sun,
  Terminal,
  Unlock,
  Video,
  X,
  Zap,
  KeyRound,
} from "lucide-react";
import {
  AdminUnauthorizedError,
  fetchAuthStatus,
  fetchOverview,
  setStoredAdminToken,
  type OverviewResponse,
} from "./api/client";
import {
  AdminLockOverlay,
  CommandPaletteModal,
  ErrorBoundary,
  ExportPoolModal,
  NAV_ITEMS,
  type RouteKey,
} from "./components/ui";
import { SidebarPoolPulse } from "./components/pool/SidebarPoolPulse";
import {
  aggregatePoolHealth,
  buildPoolsHash,
} from "./components/pool/poolChannelConfig";

const ViewLoadingFallback: React.FC = () => (
  <div className="flex-1 h-full min-h-[280px] flex items-center justify-center gap-2 text-xs z-text-muted">
    <Loader2 size={16} className="animate-spin text-primary" />
    <span>正在加载工作台模块...</span>
  </div>
);

// 路由模块就绪后立即挂载，让页面请求不必等待 Suspense 的再次展示间隔。
// 只保留已加载的组件，不缓存页面数据或失败结果。
function routeView<P extends object>(
  load: () => Promise<React.ComponentType<P>>,
  fallback: React.ReactNode = <ViewLoadingFallback />,
) {
  let cached: React.ComponentType<P> | undefined;
  let pending: Promise<React.ComponentType<P>> | undefined;
  const ensure = () => {
    if (cached) return Promise.resolve(cached);
    if (!pending) {
      pending = load().then(
        (component) => {
          cached = component;
          return component;
        },
        (err) => {
          pending = undefined;
          throw err;
        },
      );
    }
    return pending;
  };
  const RouteView = function RouteView(props: P) {
    const [View, setView] = useState(() => cached);
    const [error, setError] = useState<Error>();
    useLayoutEffect(() => {
      if (View) return;
      let active = true;
      ensure().then(component => {
        if (active) setView(() => component);
      }).catch(reason => {
        if (active) setError(reason instanceof Error ? reason : new Error(String(reason)));
      });
      return () => { active = false; };
    }, [View]);
    if (error) throw error;
    return View ? <View {...props} /> : fallback;
  };
  RouteView.preload = ensure;
  return RouteView;
}

const GenerativeWorkbench = routeView(() =>
  import("./views/GenerativeWorkbench").then((m) => m.GenerativeWorkbench)
);
const PromptChatAssistantHost = routeView(() =>
  import("./components/PromptChatAssistant").then((m) => m.PromptChatAssistantHost), null
);
const ImageStudio = routeView(() =>
  import("./views/ImageStudio").then((m) => m.ImageStudio)
);
const LogsView = routeView(() =>
  import("./views/LogsView").then((m) => m.LogsView)
);
const NetworkView = routeView(() =>
  import("./views/NetworkView").then((m) => m.NetworkView)
);
const GatewayView = routeView(() =>
  import("./views/GatewayView").then((m) => m.GatewayView)
);
const OpsLogsView = routeView(() =>
  import("./views/OpsLogsView").then((m) => m.OpsLogsView)
);
const SettingsView = routeView(() =>
  import("./views/SettingsView").then((m) => m.SettingsView)
);
const OverviewView = routeView(() =>
  import("./views/OverviewView").then((m) => m.OverviewView)
);
const PoolConsole = routeView(() =>
  import("./views/PoolConsole").then((m) => m.PoolConsole)
);
const ShortDramaStudio = routeView(() =>
  import("./views/ShortDramaStudio").then((m) => m.ShortDramaStudio)
);
const TTSStudio = routeView(() =>
  import("./views/TTSStudio").then((m) => m.TTSStudio)
);
const VideoStudio = routeView(() =>
  import("./views/VideoStudio").then((m) => m.VideoStudio)
);
const DealsView = routeView(() =>
  import("./views/DealsView").then((m) => m.DealsView)
);
const AssetsVaultView = routeView(() =>
  import("./views/AssetsVaultView").then((m) => m.AssetsVaultView)
);

const THEME_STORAGE_KEY = "ai_web_free_theme_mode";

function resolveInitialTheme(): "light" | "dark" {
  try {
    const saved = window.localStorage.getItem(THEME_STORAGE_KEY);
    if (saved === "dark" || saved === "light") return saved;
  } catch {
    // ignore storage errors
  }
  return "light";
}

function resolveRouteFromHash(): RouteKey {
  const h = window.location.hash.replace(/^#\/?/, "").toLowerCase();
  if (h.startsWith("pools")) return "pools";
  if (h.startsWith("gateway")) return "gateway";
  if (h.startsWith("network")) return "network";
  if (h.startsWith("deals")) return "deals";
  if (h.startsWith("ops-logs")) return "ops-logs";
  if (h.startsWith("settings")) return "settings";
  if (h.startsWith("logs")) return "logs";
  if (h.startsWith("chat")) return "chat";
  if (h.startsWith("image")) return "image";
  if (h.startsWith("tts")) return "tts";
  if (h.startsWith("video")) return "video";
  if (h.startsWith("drama") || h.startsWith("prototype")) return "drama";
  if (h.startsWith("assets")) return "assets";
  return "overview";
}

// 冷启动时仅提前拉取当前 URL 命中的单个路由模块与鉴权状态，不预加载其他模块。
let initialAuthCheck: ReturnType<typeof fetchAuthStatus> | null = null;
if (typeof window !== "undefined") {
  initialAuthCheck = fetchAuthStatus();
  initialAuthCheck.catch(() => {});
  const initialRoute = resolveRouteFromHash();
  const preloaders: Partial<Record<RouteKey, () => Promise<unknown>>> = {
    overview: OverviewView.preload,
    chat: GenerativeWorkbench.preload,
    drama: ShortDramaStudio.preload,
    image: ImageStudio.preload,
    pools: PoolConsole.preload,
    gateway: GatewayView.preload,
    network: NetworkView.preload,
    deals: DealsView.preload,
    logs: LogsView.preload,
    "ops-logs": OpsLogsView.preload,
    settings: SettingsView.preload,
    tts: TTSStudio.preload,
    video: VideoStudio.preload,
    assets: AssetsVaultView.preload,
  };
  void preloaders[initialRoute]?.().catch(() => {});
}

function renderNavIcon(id: RouteKey) {
  switch (id) {
    case "overview":
      return <LayoutGrid size={15} className="shrink-0" />;
    case "pools":
      return <Server size={15} className="shrink-0" />;
    case "gateway":
      return <KeyRound size={15} className="shrink-0" />;
    case "network":
      return <Globe size={15} className="shrink-0" />;
    case "deals":
      return <Flame size={15} className="shrink-0 text-orange-500" />;
    case "logs":
      return <ListChecks size={15} className="shrink-0" />;
    case "ops-logs":
      return <Terminal size={15} className="shrink-0" />;
    case "settings":
      return <SlidersHorizontal size={15} className="shrink-0" />;
    case "chat":
      return <Sparkles size={15} className="shrink-0" />;
    case "image":
      return <ImageIcon size={15} className="shrink-0" />;
    case "tts":
      return <Mic size={15} className="shrink-0" />;
    case "video":
      return <Video size={15} className="shrink-0" />;
    case "drama":
      return <Film size={15} className="shrink-0" />;
    case "assets":
      return <FolderHeart size={15} className="shrink-0" />;
  }
}

export const App: React.FC = () => {
  const [route, setRoute] = useState<RouteKey>(resolveRouteFromHash);
  const [themeMode, setThemeMode] = useState<"light" | "dark">(
    resolveInitialTheme
  );
  const [sidebarCollapsed, setSidebarCollapsed] = useState<boolean>(false);
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);

  const [overview, setOverview] = useState<OverviewResponse | null>(null);
  const [authRequired, setAuthRequired] = useState(false);
  const [adminLocked, setAdminLocked] = useState(false);

  const [showCmdPalette, setShowCmdPalette] = useState(false);
  const [exportProvider, setExportProvider] = useState<string | null>(null);
  const [copiedEndpoint, setCopiedEndpoint] = useState(false);
  const [probeTrigger, setProbeTrigger] = useState(0);

  useEffect(() => {
    document.documentElement.setAttribute("data-theme", themeMode);
    if (themeMode === "dark") {
      document.documentElement.classList.add("dark");
    } else {
      document.documentElement.classList.remove("dark");
    }
    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, themeMode);
    } catch {
      // ignore
    }
  }, [themeMode]);

  useEffect(() => {
    const onHash = () => {
      const next = resolveRouteFromHash();
      setRoute(next);
      setMobileMenuOpen(false);
    };
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setShowCmdPalette((prev) => !prev);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const healthRequest = useRef(0);
  const refreshHealth = async () => {
    const request = ++healthRequest.current;
    try {
      const pendingInitial = initialAuthCheck;
      initialAuthCheck = null;
      const auth = await (pendingInitial || fetchAuthStatus());
      if (request !== healthRequest.current) return;
      setAuthRequired(auth.auth_required);
      if (auth.auth_required && !auth.unlocked) {
        setAdminLocked(true);
        return;
      }
      setAdminLocked(false);
      // 总览页自行刷新并同步侧栏，避免启动、轮询和更新事件各拉取两次。
      if (resolveRouteFromHash() === "overview") return;
      const ov = await fetchOverview();
      if (request === healthRequest.current && resolveRouteFromHash() !== "overview") setOverview(ov);
    } catch (err) {
      if (err instanceof AdminUnauthorizedError) {
        setAdminLocked(true);
      }
    }
  };

  useEffect(() => {
    const onPoolUpdated = () => refreshHealth();
    const onUnauth = () => {
      healthRequest.current++;
      setAuthRequired(true);
      setAdminLocked(true);
    };
    window.addEventListener("pool-updated", onPoolUpdated);
    window.addEventListener("admin-unauthorized", onUnauth);
    return () => {
      window.removeEventListener("pool-updated", onPoolUpdated);
      window.removeEventListener("admin-unauthorized", onUnauth);
    };
  }, []);

  // 首次总览尚未返回就离开时，接手侧栏刷新，避免空等下一轮定时器。
  const onOverviewPage = route === "overview";
  useEffect(() => {
    if (!overview) void refreshHealth();
  }, [onOverviewPage]);

  const activeLoginTask =
    overview?.login_task &&
    (overview.login_task.status === "queued" ||
      overview.login_task.status === "running")
      ? overview.login_task
      : null;
  const activeProbeTask =
    overview?.probe_task && overview.probe_task.status === "running"
      ? overview.probe_task
      : null;
  const hasActiveOps = Boolean(
    activeLoginTask ||
      activeProbeTask ||
      overview?.kami_worker?.running ||
      (overview?.kami_worker?.queue_length ?? 0) > 0
  );

  useEffect(() => {
    const intervalMs = hasActiveOps ? 3000 : 30000;
    const timer = window.setInterval(refreshHealth, intervalMs);
    return () => window.clearInterval(timer);
  }, [hasActiveOps]);

  const navigate = (next: RouteKey) => {
    window.location.hash = `#/${next}`;
    setRoute(next);
    setMobileMenuOpen(false);
  };

  const navigateToPools = (providerId?: string) => {
    const targetHash = buildPoolsHash(providerId);
    if (window.location.hash !== targetHash) {
      window.location.hash = targetHash;
    } else {
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    }
    setRoute("pools");
    setMobileMenuOpen(false);
  };

  const handleCopyEndpoint = async () => {
    const endpoint = `${window.location.origin}/v1`;
    try {
      await navigator.clipboard.writeText(endpoint);
      setCopiedEndpoint(true);
      window.setTimeout(() => setCopiedEndpoint(false), 1600);
    } catch {
      // ignore
    }
  };

  const poolAgg = useMemo(
    () => aggregatePoolHealth(overview?.providers || []),
    [overview?.providers]
  );
  const proxySum = overview?.proxies_summary;

  const [chatKeepAlive, setChatKeepAlive] = useState(route === "chat");

  useEffect(() => {
    if (route === "chat" && !chatKeepAlive) {
      setChatKeepAlive(true);
    }
  }, [route, chatKeepAlive]);

  // 润色弹窗只在三个创作工坊有入口，首次进入后保持挂载以保存对话。
  const usesPromptChat = route === "image" || route === "video" || route === "tts";
  const [promptChatMounted, setPromptChatMounted] = useState(usesPromptChat);
  useEffect(() => {
    if (usesPromptChat) setPromptChatMounted(true);
  }, [usesPromptChat]);

  const currentNav =
    NAV_ITEMS.find((n) => n.id === route) || NAV_ITEMS[0];
  const fullEdge =
    route === "chat" || route === "image" || route === "drama" || route === "tts" || route === "video" || route === "assets";

  const portHint = window.location.port ? `:${window.location.port}/v1` : "/v1";

  const renderBadge = (id: RouteKey): string => {
    if (id === "pools" && overview) {
      return `${poolAgg.activeAccounts}/${poolAgg.totalAccounts}`;
    }
    if (id === "network" && proxySum && proxySum.total > 0) {
      // 侧栏徽标按测活口径显示「在线可用 / 总节点」，未检测与测活异常的节点不计入
      return `${proxySum.healthy ?? proxySum.active}/${proxySum.total}`;
    }
    if (id === "logs" && overview?.audit_summary) {
      return `${overview.audit_summary.buffered_count}`;
    }
    if (id === "chat") return "OpenUI";
    if (id === "image") return "IDB";
    if (id === "tts") return "剪映200+";
    if (id === "video") return "即梦/Wan";
    if (id === "drama") return "Studio";
    return "";
  };

  const sidebarContent = (collapsed: boolean) => (
    <div className="flex flex-col justify-between h-full">
      <div className="flex flex-col min-h-0 flex-1 overflow-hidden">
        {/* Brand Header */}
        <div
          className={`h-12 px-3 flex items-center ${
            collapsed ? "justify-center" : "justify-between"
          } shrink-0 border-b z-border`}
        >
          {collapsed ? (
            <button
              type="button"
              onClick={() => navigate("overview")}
              className="w-7 h-7 rounded-lg z-primary-btn flex items-center justify-center cursor-pointer"
              title="AI-Web-Free"
            >
              <Zap size={14} />
            </button>
          ) : (
            <button
              type="button"
              onClick={() => navigate("overview")}
              className="flex items-center gap-2.5 min-w-0 text-left cursor-pointer"
            >
              <div className="w-7 h-7 rounded-lg z-primary-btn flex items-center justify-center shrink-0">
                <Zap size={14} />
              </div>
              <div className="min-w-0">
                <div className="text-xs font-semibold tracking-tight truncate">
                  AI-Web-Free
                </div>
                <div className="font-mono-num text-xs z-text-muted truncate">
                  v{overview?.version || "2.6.0"}
                </div>
              </div>
            </button>
          )}

          {!collapsed && (
            <button
              type="button"
              onClick={() => setSidebarCollapsed(true)}
              title="折叠侧栏"
              className="hidden md:inline-flex p-1.5 rounded-lg z-ghost-btn z-text-muted cursor-pointer"
            >
              <PanelLeftClose size={14} />
            </button>
          )}

          <button
            type="button"
            onClick={() => setMobileMenuOpen(false)}
            className="md:hidden p-1.5 rounded-lg z-ghost-btn z-text-muted cursor-pointer"
            aria-label="关闭导航抽屉"
          >
            <X size={15} />
          </button>
        </div>

        {collapsed && (
          <div className="px-2 pt-2 hidden md:flex justify-center">
            <button
              type="button"
              onClick={() => setSidebarCollapsed(false)}
              title="展开侧栏"
              className="p-1.5 rounded-lg z-ghost-btn z-text-muted cursor-pointer"
            >
              <PanelLeftOpen size={14} />
            </button>
          </div>
        )}

        {/* Nav Groups */}
        <nav className="flex-1 overflow-y-auto px-2.5 py-3 space-y-4">
          {(["ops", "studio"] as const).map((groupKey) => (
            <div key={groupKey} className="space-y-1">
              {!collapsed && (
                <div className="px-2.5 pb-1 text-xs font-medium tracking-wide z-text-muted">
                  {groupKey === "ops" ? "观测与运维" : "模型操场"}
                </div>
              )}
              {NAV_ITEMS.filter((n) => n.group === groupKey).map((item) => {
                const active = route === item.id;
                const badge = renderBadge(item.id);
                return (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => navigate(item.id)}
                    title={collapsed ? item.label : undefined}
                    className={`w-full flex items-center ${
                      collapsed
                        ? "justify-center px-2"
                        : "justify-between px-2.5"
                    } py-2 rounded-xl text-xs transition-all cursor-pointer ${
                      active
                        ? "p-nav-active font-medium"
                        : "z-text-sec z-ghost-btn border border-transparent"
                    }`}
                  >
                    <span className="flex items-center gap-2.5 min-w-0">
                      {renderNavIcon(item.id)}
                      {!collapsed && (
                        <span className="truncate">{item.label}</span>
                      )}
                    </span>
                    {!collapsed && badge && (
                      <span
                        className={`font-mono-num text-xs px-1.5 py-0.25 rounded-md ${
                          active
                            ? "z-text border z-border z-surface"
                            : "z-text-muted z-muted"
                        }`}
                      >
                        {badge}
                      </span>
                    )}
                  </button>
                );
              })}
            </div>
          ))}
        </nav>
      </div>

      {/* Bottom Multi-Channel Pool Pulse Card + Popover */}
      <SidebarPoolPulse
        overview={overview}
        collapsed={collapsed}
        onNavigatePools={navigateToPools}
      />
    </div>
  );

  return (
    <div className="h-screen w-screen flex z-canvas z-text overflow-hidden relative">
      {/* ADMIN_TOKEN 安全锁弹窗 */}
      <AdminLockOverlay
        open={adminLocked}
        onUnlocked={() => {
          setAdminLocked(false);
          window.dispatchEvent(new Event("pool-updated"));
        }}
      />

      {/* 桌面端可折叠分组左侧栏 */}
      <aside
        className={`p-sidebar hidden md:flex flex-col ${
          sidebarCollapsed ? "w-14" : "w-60"
        } transition-[width] duration-150 shrink-0 overflow-hidden select-none`}
      >
        {sidebarContent(sidebarCollapsed)}
      </aside>

      {/* 移动端抽屉侧栏 */}
      {mobileMenuOpen && (
        <div
          className="md:hidden fixed inset-0 z-40 bg-black/50 backdrop-blur-[1px] flex"
          onClick={() => setMobileMenuOpen(false)}
        >
          <aside
            className="w-64 p-sidebar h-full"
            onClick={(e) => e.stopPropagation()}
          >
            {sidebarContent(false)}
          </aside>
        </div>
      )}

      {/* 右侧主工作区 */}
      <div className="flex-1 flex flex-col min-w-0 min-h-0">
        {/* 48px 半透明玻璃顶栏 */}
        <header className="p-topbar h-12 px-4 flex items-center justify-between gap-3 shrink-0 z-10 text-xs">
          <div className="flex items-center gap-2 min-w-0">
            <button
              type="button"
              onClick={() => setMobileMenuOpen(true)}
              className="md:hidden p-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
              aria-label="打开导航菜单"
            >
              <Menu size={15} />
            </button>
            <span className="z-text-muted hidden sm:inline">AI-Web-Free</span>
            <span className="z-text-muted hidden sm:inline">/</span>
            <span className="font-semibold truncate">{currentNav.label}</span>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            {overview?.server_health && (
              <button
                type="button"
                onClick={() => navigate("overview")}
                className="hidden lg:inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-mono-num cursor-pointer"
                title={`后台服务 ${overview.server_health.services_running}/${overview.server_health.services_total} 运行中 · ${overview.server_health.goroutines} goroutines · ${overview.server_health.mem_alloc_mb} MB`}
              >
                <span
                  className={
                    overview.server_health.status === "healthy"
                      ? "status-dot-green"
                      : overview.server_health.status === "degraded"
                        ? "status-dot-amber"
                        : "status-dot-red"
                  }
                />
                <span>
                  后台 {overview.server_health.services_running}/
                  {overview.server_health.services_total}
                </span>
              </button>
            )}

            <button
              type="button"
              onClick={() => setShowCmdPalette(true)}
              className="hidden sm:inline-flex items-center gap-2 px-2.5 py-1.5 rounded-xl border z-border z-surface z-text-muted z-ghost-btn cursor-pointer"
              title="快速命令面板 (Cmd/Ctrl + K)"
            >
              <Search size={13} />
              <span>快速跳转 / 命令...</span>
              <kbd className="font-mono-num text-xs px-1.5 rounded border z-border z-muted">
                ⌘K
              </kbd>
            </button>

            <button
              type="button"
              onClick={handleCopyEndpoint}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-mono-num cursor-pointer"
              title="复制 /v1 OpenAI 兼容接口地址"
            >
              <span className="status-dot-green" />
              <span>{portHint}</span>
              {copiedEndpoint ? <Check size={12} /> : <Copy size={12} />}
            </button>

            {authRequired && (
              <button
                type="button"
                onClick={() => {
                  healthRequest.current++;
                  setStoredAdminToken("");
                  setAdminLocked(true);
                }}
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                title="点击锁定控制台（清除当前会话 ADMIN_TOKEN）"
              >
                {adminLocked ? (
                  <Lock size={12} className="text-amber-500" />
                ) : (
                  <Unlock size={12} className="text-emerald-500" />
                )}
                <span className="hidden sm:inline">
                  {adminLocked ? "已锁定" : "已解锁"}
                </span>
              </button>
            )}

            <button
              type="button"
              onClick={() =>
                setThemeMode((m) => (m === "light" ? "dark" : "light"))
              }
              title={
                themeMode === "light"
                  ? "切换 Obsidian 暗色主题"
                  : "切换 Porcelain 浅色主题"
              }
              aria-label="切换主题"
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
            >
              {themeMode === "light" ? <Sun size={13} /> : <Moon size={13} />}
              <span className="hidden sm:inline">
                {themeMode === "light" ? "Porcelain" : "Obsidian"}
              </span>
            </button>
          </div>
        </header>

        {/* 主视口 */}
        <main
          className={`flex-1 min-h-0 ${
            fullEdge
              ? "flex flex-col overflow-hidden"
              : "overflow-y-auto p-4 sm:p-6"
          }`}
        >
          <ErrorBoundary>
            <Suspense fallback={<ViewLoadingFallback />}>
              {(chatKeepAlive || route === "chat") && (
                <div
                  className={
                    route === "chat"
                      ? "flex-1 flex flex-col min-h-0 h-full"
                      : "hidden"
                  }
                >
                  <ErrorBoundary>
                    <GenerativeWorkbench themeMode={themeMode} />
                  </ErrorBoundary>
                </div>
              )}
              {route !== "chat" &&
                (fullEdge ? (
                  route === "image" ? (
                    <ImageStudio />
                  ) : route === "tts" ? (
                    <TTSStudio />
                  ) : route === "video" ? (
                    <VideoStudio />
                  ) : route === "assets" ? (
                    <AssetsVaultView />
                  ) : (
                    <ShortDramaStudio />
                  )
                ) : (
                <div
                  className={
                    route === "deals" || route === "pools" || route === "network"
                      ? "mx-auto w-full min-w-0 max-w-[1600px]"
                      : "max-w-7xl mx-auto"
                  }
                >
                  {route === "overview" && (
                    <OverviewView
                      onOverview={setOverview}
                      onNavigate={navigate}
                      onNavigatePools={navigateToPools}
                      onOpenExport={() => setExportProvider("chatgpt")}
                    />
                  )}
                  {route === "pools" && (
                    <PoolConsole
                      onOpenExport={(prov) => setExportProvider(prov)}
                    />
                  )}
                  {route === "gateway" && <GatewayView />}
                  {route === "network" && (
                    <NetworkView autoProbeTrigger={probeTrigger} />
                  )}
                  {route === "deals" && <DealsView />}
                  {route === "logs" && <LogsView />}
                  {route === "ops-logs" && <OpsLogsView />}
                  {route === "settings" && <SettingsView />}
                </div>
              ))}
            </Suspense>
          </ErrorBoundary>
        </main>
      </div>

      {/* 全局 ⌘K 命令面板 */}
      <CommandPaletteModal
        open={showCmdPalette}
        onClose={() => setShowCmdPalette(false)}
        onNavigate={navigate}
        onProbeProxies={() => {
          navigate("network");
          setProbeTrigger((n) => n + 1);
        }}
        onToggleTheme={() =>
          setThemeMode((m) => (m === "light" ? "dark" : "light"))
        }
        onOpenExport={() => setExportProvider("chatgpt")}
      />

      {/* 通用导出弹窗 */}
      <ExportPoolModal
        open={exportProvider !== null}
        provider={exportProvider || "chatgpt"}
        onClose={() => setExportProvider(null)}
      />

      {(usesPromptChat || promptChatMounted) && (
        <ErrorBoundary>
          <PromptChatAssistantHost />
        </ErrorBoundary>
      )}
    </div>
  );
};
