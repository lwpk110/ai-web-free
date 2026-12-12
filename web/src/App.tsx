import React, { Suspense, lazy, useEffect, useState } from "react";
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

const GenerativeWorkbench = lazy(() =>
  import("./views/GenerativeWorkbench").then((m) => ({ default: m.GenerativeWorkbench }))
);
const PromptChatAssistantHost = lazy(() =>
  import("./components/PromptChatAssistant").then((m) => ({ default: m.PromptChatAssistantHost }))
);
const ImageStudio = lazy(() =>
  import("./views/ImageStudio").then((m) => ({ default: m.ImageStudio }))
);
const LogsView = lazy(() =>
  import("./views/LogsView").then((m) => ({ default: m.LogsView }))
);
const NetworkView = lazy(() =>
  import("./views/NetworkView").then((m) => ({ default: m.NetworkView }))
);
const GatewayView = lazy(() =>
  import("./views/GatewayView").then((m) => ({ default: m.GatewayView }))
);
const OpsLogsView = lazy(() =>
  import("./views/OpsLogsView").then((m) => ({ default: m.OpsLogsView }))
);
const SettingsView = lazy(() =>
  import("./views/SettingsView").then((m) => ({ default: m.SettingsView }))
);
const OverviewView = lazy(() =>
  import("./views/OverviewView").then((m) => ({ default: m.OverviewView }))
);
const PoolConsole = lazy(() =>
  import("./views/PoolConsole").then((m) => ({ default: m.PoolConsole }))
);
const ShortDramaStudio = lazy(() =>
  import("./views/ShortDramaStudio").then((m) => ({ default: m.ShortDramaStudio }))
);
const TTSStudio = lazy(() =>
  import("./views/TTSStudio").then((m) => ({ default: m.TTSStudio }))
);
const VideoStudio = lazy(() =>
  import("./views/VideoStudio").then((m) => ({ default: m.VideoStudio }))
);
const DealsView = lazy(() =>
  import("./views/DealsView").then((m) => ({ default: m.DealsView }))
);
const AssetsVaultView = lazy(() =>
  import("./views/AssetsVaultView").then((m) => ({ default: m.AssetsVaultView }))
);

const ViewLoadingFallback: React.FC = () => (
  <div className="flex-1 h-full min-h-[280px] flex items-center justify-center gap-2 text-xs z-text-muted">
    <Loader2 size={16} className="animate-spin text-primary" />
    <span>正在加载工作台模块...</span>
  </div>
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
  const [overviewLoadState, setOverviewLoadState] = useState<"loading" | "ready" | "error">("loading");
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

  const refreshHealth = async () => {
    try {
      const auth = await fetchAuthStatus();
      setAuthRequired(auth.auth_required);
      if (auth.auth_required && !auth.unlocked) {
        setAdminLocked(true);
        return;
      }
      setAdminLocked(false);
      const ov = await fetchOverview();
      setOverview(ov);
      setOverviewLoadState("ready");
    } catch (err) {
      setOverview(null);
      setOverviewLoadState("error");
      if (err instanceof AdminUnauthorizedError) {
        setAdminLocked(true);
      }
    }
  };

  useEffect(() => {
    refreshHealth();
    const onPoolUpdated = () => refreshHealth();
    const onUnauth = () => {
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

  const queueLen = overview?.kami_worker?.queue_length ?? 0;
  const proxySum = overview?.proxies_summary;

  const [chatKeepAlive, setChatKeepAlive] = useState(route === "chat");

  useEffect(() => {
    if (route === "chat" && !chatKeepAlive) {
      setChatKeepAlive(true);
    }
  }, [route, chatKeepAlive]);

  const currentNav =
    NAV_ITEMS.find((n) => n.id === route) || NAV_ITEMS[0];
  const fullEdge =
    route === "chat" || route === "image" || route === "drama" || route === "tts" || route === "video" || route === "assets";

  const portHint = window.location.port ? `:${window.location.port}/v1` : "/v1";

  const renderBadge = (id: RouteKey): string => {
    if (id === "network" && proxySum && proxySum.total > 0) {
      return `${proxySum.active}/${proxySum.total}`;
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

      {/* Multi-provider pool overview */}
      <div className="p-2.5 shrink-0 border-t z-border">
        <button
          type="button"
          onClick={() => navigate("pools")}
          title="打开号池与供应商管理"
          aria-label="号池概览，打开号池与供应商管理"
          className={`w-full max-h-[34vh] overflow-y-auto rounded-xl p-surface cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2 ${
            collapsed
              ? "p-2 flex items-center justify-center"
              : "p-2.5 text-left"
          }`}
        >
          {collapsed ? (
            <span className="flex items-center justify-center" aria-hidden="true">
              <span className={overviewLoadState === "ready" ? "status-dot-green" : "status-dot-amber"} />
            </span>
          ) : (
            <div className="space-y-1">
              <div className="flex items-center justify-between gap-2 pb-1">
                <span className="text-xs font-medium">号池概览</span>
                {overviewLoadState === "loading" ? (
                  <span className="text-xs z-text-muted">读取中…</span>
                ) : overviewLoadState === "error" ? (
                  <span className="text-xs z-text-muted">读取失败</span>
                ) : null}
              </div>
              {overviewLoadState === "loading" && (
                <div className="text-xs z-text-muted">正在读取渠道汇总</div>
              )}
              {overviewLoadState === "error" && (
                <div className="text-xs z-text-muted">暂时无法读取号池数据</div>
              )}
              {overviewLoadState === "ready" && overview?.providers.length === 0 && (
                <div className="text-xs z-text-muted">暂无已注册渠道</div>
              )}
              {overviewLoadState === "ready" && overview?.providers.map((item) => {
                const { descriptor, stats } = item;
                const isPlanned = descriptor.status !== "enabled";
                const hasCounts =
                  item.stats_available !== false &&
                  typeof stats?.active === "number" &&
                  typeof stats?.total === "number";
                const poolStatus = isPlanned
                  ? "规划中"
                  : !hasCounts
                    ? "读取失败"
                    : stats.total === 0
                      ? "空池"
                      : `${stats.active} / ${stats.total}`;
                const showRenewal = descriptor.id === "chatgpt" && (
                  queueLen > 0 || overview.kami_worker?.running
                );

                return (
                  <div
                    key={descriptor.id}
                    className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-2 min-h-5 text-xs"
                    aria-label={`${descriptor.name}号池 ${poolStatus}`}
                  >
                    <span className="truncate z-text-sec">{descriptor.name || descriptor.id}</span>
                    <span className="flex items-center gap-1.5 justify-end">
                      <span className={`font-mono-num tabular-nums ${
                        hasCounts && stats?.total > 0 && stats.active === 0
                          ? "text-amber-600 dark:text-amber-400"
                          : "z-text-muted"
                      }`}>
                        {poolStatus}
                      </span>
                      {showRenewal && (
                        <span className="shrink-0 z-text-muted">
                          {queueLen > 0 ? `续期 ${queueLen}` : "续期中"}
                        </span>
                      )}
                    </span>
                  </div>
                );
              })}
            </div>
          )}
        </button>
      </div>
    </div>
  );

  return (
    <div className="h-screen w-screen flex z-canvas z-text overflow-hidden relative">
      {/* ADMIN_TOKEN 安全锁弹窗 */}
      <AdminLockOverlay
        open={adminLocked}
        onUnlocked={() => {
          setAdminLocked(false);
          refreshHealth();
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
                  <GenerativeWorkbench themeMode={themeMode} />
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
                <div className={route === "deals" ? "mx-auto w-full min-w-0 max-w-[1600px]" : "max-w-7xl mx-auto"}>
                  {route === "overview" && (
                    <OverviewView
                      onNavigate={navigate}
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

      <Suspense fallback={null}>
        <PromptChatAssistantHost />
      </Suspense>
    </div>
  );
};
