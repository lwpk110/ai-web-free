import React, { useEffect, useMemo, useState } from "react";
import {
  Activity,
  AlertTriangle,
  Check,
  Clock,
  Copy,
  ExternalLink,
  Eye,
  EyeOff,
  Globe,
  KeyRound,
  Loader2,
  LogIn,
  MessageSquare,
  Pause,
  Pencil,
  Play,
  RefreshCw,
  ShieldCheck,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";
import {
  bulkUpdateAccountProxy,
  executeAccountAction,
  parseGeminiProfileMeta,
  updateAccountRemark,
  type AccountActionType,
  type AccountView,
  type ProxyNodeStatus,
} from "../../api/client";
import {
  formatRelativeTimeAgo,
  formatRemainingCountdown,
  StatusBadge,
} from "../ui";
import { getAccountPrimaryIdentity, getAvatarInitial } from "./PoolAccountTable";
import { getChannelConfig } from "./poolChannelConfig";
import { ProxyNodePicker } from "../proxy/ProxyNodePicker";
import { DashscopeModelPermissionsPanel } from "./DashscopeModelPermissionsPanel";
import {
  dispatchProxyUpdated,
  formatAccountProxyDisplay,
} from "../../lib/proxyDisplay";

export interface PoolAccountDrawerProps {
  account: AccountView | null;
  providerId: string;
  providerName: string;
  proxyNodes: ProxyNodeStatus[];
  allProxyNodes?: ProxyNodeStatus[];
  activeProfile?: string;
  multiportEnabled?: boolean;
  multiportNodeCount?: number;
  multiportSourceProfile?: string;
  otherProfileMultiportCount?: number;
  enablingMultiport?: boolean;
  onEnableMultiport?: () => Promise<void>;
  singleNodeProtected?: boolean;
  nowMs: number;
  actionLoadingKey: string | null;
  onClose: () => void;
  onAction: (acc: AccountView, action: AccountActionType) => void;
  onCancelQueuedAccount: (acc: AccountView) => void;
  onOpenEditCookie: (acc: AccountView) => void;
  onOpenWebAuthForAccount: (acc: AccountView) => void;
  onOpenMuseChat: (acc: AccountView) => void;
  onRequestDelete: (acc: AccountView) => void;
  onAccountUpdated: () => Promise<void>;
  onRefreshProxies?: () => Promise<void>;
  onNotice: (notice: { type: "info" | "success" | "error"; text: string }) => void;
}

export const PoolAccountDrawer: React.FC<PoolAccountDrawerProps> = ({
  account,
  providerId,
  providerName,
  proxyNodes,
  allProxyNodes,
  activeProfile = "home",
  multiportEnabled = false,
  multiportNodeCount = 0,
  multiportSourceProfile = "",
  otherProfileMultiportCount = 0,
  enablingMultiport = false,
  onEnableMultiport,
  singleNodeProtected = false,
  nowMs,
  actionLoadingKey,
  onClose,
  onAction,
  onCancelQueuedAccount,
  onOpenEditCookie,
  onOpenWebAuthForAccount,
  onOpenMuseChat,
  onRequestDelete,
  onAccountUpdated,
  onRefreshProxies,
  onNotice,
}) => {
  const [remarkDraft, setRemarkDraft] = useState("");
  const [savingRemark, setSavingRemark] = useState(false);

  const [proxyDraft, setProxyDraft] = useState("");
  const [savingProxy, setSavingProxy] = useState(false);

  const [secrets, setSecrets] = useState<{
    cookie: string;
    cookieEditorJson: string;
  } | null>(null);
  const [secretsVisible, setSecretsVisible] = useState(false);
  const [loadingSecrets, setLoadingSecrets] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  useEffect(() => {
    if (!account) return;
    setRemarkDraft(account.remark || "");
    setProxyDraft(account.proxy || "");
    setSecrets(null);
    setSecretsVisible(false);
    setCopiedKey(null);
  }, [account?.id]);

  useEffect(() => {
    if (!account) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [account, onClose]);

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

  if (!account) return null;

  const channelCfg = getChannelConfig(providerId);
  const supportsProxyBinding = Boolean(channelCfg.supportsProxyBinding);
  const currentProxyDisplay = formatAccountProxyDisplay(
    account.proxy,
    activeProxyMap,
    allProxyMap,
    multiportEnabled
  );
  const primaryIdentity = getAccountPrimaryIdentity(account, providerId);
  const isGemini = providerId === "gemini";
  const isMuse = providerId === "meta_muse";
  const isWebCookie = isGemini || isMuse;
  const canFetchCookie =
    isWebCookie ||
    providerId === "grok" ||
    account.type === "cookie" ||
    account.type === "sso_cookie" ||
    account.type === "local_profile";
  const geminiMeta = isGemini ? parseGeminiProfileMeta(account.profile_meta) : null;

  const fullCool = formatRemainingCountdown(account.cooldown_until, nowMs);
  const imgCool = formatRemainingCountdown(account.image_cooldown_until, nowMs);
  const renewCool = formatRemainingCountdown(account.renew_cooldown_until, nowMs);

  const liveAction =
    account.active_action ||
    (account.renew_state === "running" || account.renew_state === "queued"
      ? "renew"
      : "");
  const isRowQueued =
    liveAction !== "" &&
    (account.action_phase === "queued" ||
      (!account.active_action && account.renew_state === "queued"));
  const isQueueCancellable =
    isRowQueued &&
    (account.active_action === "login" ||
      account.active_action === "renew" ||
      account.renew_state === "queued");

  const copyText = async (key: string, text: string, successMsg: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey(null), 1500);
      onNotice({ type: "success", text: successMsg });
    } catch {
      onNotice({ type: "error", text: "复制失败，请检查剪贴板权限" });
    }
  };

  const fetchSecretsOnDemand = async () => {
    if (secrets) return secrets;
    setLoadingSecrets(true);
    try {
      const res = await executeAccountAction(providerId, account.id, "get_cookie");
      const next = {
        cookie: res.result?.cookie || "",
        cookieEditorJson: res.result?.cookie_editor_json || "[]",
      };
      setSecrets(next);
      return next;
    } finally {
      setLoadingSecrets(false);
    }
  };

  const handleToggleReveal = async () => {
    if (secretsVisible) {
      setSecretsVisible(false);
      return;
    }
    try {
      await fetchSecretsOnDemand();
      setSecretsVisible(true);
    } catch (e: any) {
      onNotice({
        type: "error",
        text: `获取明文凭据失败: ${e?.message || "未知错误"}`,
      });
    }
  };

  const handleCopyCookie = async (kind: "header" | "json") => {
    try {
      const data = await fetchSecretsOnDemand();
      const text = kind === "json" ? data.cookieEditorJson : data.cookie;
      if (!text) {
        onNotice({ type: "error", text: "当前账号无可用 Cookie 凭据" });
        return;
      }
      await copyText(
        kind,
        text,
        kind === "json"
          ? "已复制 Cookie-Editor JSON 到剪贴板"
          : "已复制完整 Cookie Header 到剪贴板"
      );
    } catch (e: any) {
      onNotice({
        type: "error",
        text: `复制凭据失败: ${e?.message || "未知错误"}`,
      });
    }
  };

  const handleSaveRemark = async () => {
    setSavingRemark(true);
    try {
      await updateAccountRemark(providerId, account.id, remarkDraft.trim());
      onNotice({ type: "success", text: "账号备注已更新" });
      await onAccountUpdated();
    } catch (e: any) {
      onNotice({
        type: "error",
        text: `保存备注失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setSavingRemark(false);
    }
  };

  const handleSaveProxy = async () => {
    setSavingProxy(true);
    try {
      await bulkUpdateAccountProxy(providerId, [account.id], proxyDraft);
      onNotice({ type: "success", text: "出口代理已更新并重建客户端" });
      await onAccountUpdated();
    } catch (e: any) {
      onNotice({
        type: "error",
        text: `更新代理失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setSavingProxy(false);
    }
  };

  const cookieChecks = geminiMeta
    ? [
        { label: "__Secure-1PSID", ok: Boolean(geminiMeta.has_1psid), required: true },
        { label: "__Secure-1PSIDTS", ok: Boolean(geminiMeta.has_1psidts), required: false },
        { label: "__Secure-1PSIDCC", ok: Boolean(geminiMeta.has_1psidcc), required: false },
        { label: "SID", ok: Boolean(geminiMeta.has_sid), required: false },
        { label: "SAPISID", ok: Boolean(geminiMeta.has_sapisid), required: false },
        { label: "labs.google", ok: Boolean(geminiMeta.has_labs_session), required: false },
      ]
    : [];

  return (
    <div
      className="fixed inset-0 z-50 bg-black/45 backdrop-blur-[1px] flex justify-end"
      onClick={onClose}
    >
      <aside
        role="dialog"
        aria-label="账号详情抽屉"
        onClick={(e) => e.stopPropagation()}
        className="w-full max-w-[430px] h-full p-surface z-text border-l z-border-strong shadow-2xl flex flex-col overflow-hidden text-xs"
      >
        {/* Drawer Header */}
        <div className="px-4 py-3.5 border-b z-border flex items-start justify-between gap-3 shrink-0">
          <div className="flex items-center gap-2.5 min-w-0">
            <div
              className="w-9 h-9 rounded-xl flex items-center justify-center font-mono-num font-semibold text-sm shrink-0"
              style={{
                background: "var(--bg-muted)",
                border: "1px solid var(--hairline)",
              }}
            >
              {getAvatarInitial(account)}
            </div>
            <div className="min-w-0">
              <h3 className="text-sm font-semibold font-mono-num truncate">
                {primaryIdentity}
              </h3>
              <div className="text-[11px] z-text-muted truncate mt-0.5">
                {providerName} · {account.type.toUpperCase()}
                {account.plan_type ? ` · ${account.plan_type}` : ""}
              </div>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer shrink-0"
            aria-label="关闭账号详情"
          >
            <X size={14} />
          </button>
        </div>

        {/* Drawer Scroll Body */}
        <div className="flex-1 overflow-y-auto p-4 space-y-3.5">
          {/* Status & Stats */}
          <div
            className="rounded-xl p-3 space-y-2"
            style={{
              background: "var(--bg-input)",
              border: "1px solid var(--hairline)",
            }}
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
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
              <span className="font-mono-num z-text-sec">
                调用 {account.total_calls ?? 0} / 失败 {account.failed_calls ?? 0}
              </span>
            </div>

            <div className="grid grid-cols-2 gap-2 pt-1 text-[11px] z-text-muted font-mono-num">
              <div>
                最近使用：
                <span className="z-text">
                  {account.last_used
                    ? formatRelativeTimeAgo(account.last_used, nowMs) || "刚刚"
                    : "尚无记录"}
                </span>
              </div>
              <div>
                最近探测：
                <span className="z-text">
                  {account.last_checked
                    ? formatRelativeTimeAgo(account.last_checked, nowMs) || "刚刚"
                    : "未探测"}
                </span>
              </div>
              {account.remaining_days !== undefined && (
                <div>
                  Token 寿命：
                  <span className="z-text">{account.remaining_days.toFixed(1)} 天</span>
                </div>
              )}
              {account.tls_profile && (
                <div className="truncate" title={account.tls_profile}>
                  TLS 指纹：<span className="z-text">{account.tls_profile}</span>
                </div>
              )}
            </div>

            {(fullCool || imgCool || renewCool) && (
              <div className="pt-1 border-t z-border font-mono-num text-[11px] flex flex-wrap gap-2">
                {fullCool && (
                  <span style={{ color: "var(--pill-danger-text)" }}>
                    全局冷却恢复：{fullCool}
                  </span>
                )}
                {imgCool && (
                  <span style={{ color: "var(--pill-warn-text)" }}>
                    生图冷却恢复：{imgCool}
                  </span>
                )}
                {renewCool && (
                  <span style={{ color: "var(--pill-warn-text)" }}>
                    重登退避：{renewCool}
                  </span>
                )}
              </div>
            )}
          </div>

          {/* Inline Remark Editor */}
          <div
            className="rounded-xl p-3 space-y-2"
            style={{
              background: "var(--bg-input)",
              border: "1px solid var(--hairline)",
            }}
          >
            <div className="text-[11px] font-medium z-text-muted">账号备注</div>
            <div className="flex items-center gap-1.5">
              <input
                type="text"
                maxLength={500}
                value={remarkDraft}
                onChange={(e) => setRemarkDraft(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    void handleSaveRemark();
                  }
                }}
                placeholder="例如：主力生图 #1 / 短剧专用号"
                className="flex-1 px-2.5 py-1.5 rounded-lg p-input text-xs focus:outline-none"
              />
              <button
                type="button"
                disabled={savingRemark || remarkDraft.trim() === (account.remark || "")}
                onClick={() => void handleSaveRemark()}
                className="px-3 py-1.5 rounded-lg z-primary-btn font-medium cursor-pointer disabled:opacity-45 shrink-0"
              >
                {savingRemark ? "保存中..." : "保存"}
              </button>
            </div>
          </div>

          {/* Masked Credentials + On-Demand Reveal/Copy + 2FA TOTP */}
          <div
            className="rounded-xl p-3 space-y-2.5"
            style={{
              background: "var(--bg-input)",
              border: "1px solid var(--hairline)",
            }}
          >
            <div className="flex items-center justify-between gap-2">
              <span className="text-[11px] font-medium z-text-muted">
                凭据密文与 2FA
              </span>
              <span className="font-mono-num text-[10.5px] z-text-muted">
                ID: {account.id.slice(0, 14)}
              </span>
            </div>

            {secretsVisible && secrets ? (
              <pre className="p-2 rounded-lg p-code-box font-mono-num text-[10.5px] max-h-36 overflow-auto whitespace-pre-wrap break-all">
                {secrets.cookie || "（无 Cookie 内容）"}
              </pre>
            ) : (
              <div className="px-2.5 py-1.5 rounded-lg p-code-box font-mono-num text-[11px] break-all z-text-sec">
                {account.token_preview || "（脱敏凭据或无需凭据）"}
              </div>
            )}

            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                onClick={() =>
                  void copyText("identity", primaryIdentity, "已复制账号标识")
                }
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer"
              >
                {copiedKey === "identity" ? <Check size={11} /> : <Copy size={11} />}
                <span>复制标识</span>
              </button>

              {canFetchCookie && (
                <>
                  <button
                    type="button"
                    disabled={loadingSecrets}
                    onClick={() => void handleToggleReveal()}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer disabled:opacity-50"
                  >
                    {loadingSecrets ? (
                      <Loader2 size={11} className="animate-spin" />
                    ) : secretsVisible ? (
                      <EyeOff size={11} />
                    ) : (
                      <Eye size={11} />
                    )}
                    <span>{secretsVisible ? "隐藏明文" : "显露 Cookie"}</span>
                  </button>
                  <button
                    type="button"
                    disabled={loadingSecrets}
                    onClick={() => void handleCopyCookie("header")}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer disabled:opacity-50"
                  >
                    {copiedKey === "header" ? <Check size={11} /> : <Copy size={11} />}
                    <span>复制 Header</span>
                  </button>
                  {isGemini && (
                    <button
                      type="button"
                      disabled={loadingSecrets}
                      onClick={() => void handleCopyCookie("json")}
                      className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer disabled:opacity-50"
                    >
                      {copiedKey === "json" ? <Check size={11} /> : <Copy size={11} />}
                      <span>复制 JSON</span>
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => onOpenEditCookie(account)}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <Pencil size={11} />
                    <span>编辑 Cookie</span>
                  </button>
                </>
              )}

              {!isWebCookie && account.has_kami_credentials && account.has_totp_secret && (
                <button
                  type="button"
                  disabled={actionLoadingKey === `${account.id}:totp`}
                  onClick={() => onAction(account, "totp")}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-indigo-500/35 bg-indigo-500/10 text-indigo-600 dark:text-indigo-300 font-medium cursor-pointer disabled:opacity-50"
                >
                  <KeyRound size={11} />
                  <span>获取 2FA 动态码</span>
                </button>
              )}
            </div>
          </div>

          {/* Sticky Proxy Binding Editor (仅对支持代理绑定的渠道展示) */}
          {supportsProxyBinding && (
            <div
              className="rounded-xl p-3 space-y-2.5"
              style={{
                background: "var(--bg-input)",
                border: "1px solid var(--hairline)",
              }}
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[11px] font-medium z-text-muted flex items-center gap-1">
                  <Globe size={11} />
                  <span>粘性出口代理绑定</span>
                </span>
                <span
                  className="font-mono-num text-[10.5px] z-text-sec truncate max-w-[240px]"
                  title={currentProxyDisplay.fullTitle}
                >
                  当前：{currentProxyDisplay.shortLabel}
                  {currentProxyDisplay.nodeName && !currentProxyDisplay.shortLabel.includes(currentProxyDisplay.nodeName)
                    ? ` (${currentProxyDisplay.nodeName.slice(0, 14)})`
                    : ""}
                </span>
              </div>

              {currentProxyDisplay.warningText && (
                <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-700 dark:text-amber-300 flex items-center gap-1.5">
                  <AlertTriangle size={12} className="shrink-0" />
                  <span>
                    {currentProxyDisplay.warningText}，建议切换至下方健康节点或前往代理中心恢复。
                  </span>
                </div>
              )}

              <ProxyNodePicker
                nodes={proxyNodes}
                value={proxyDraft}
                onChange={setProxyDraft}
                disabled={savingProxy}
                nowMs={nowMs}
                activeProfile={activeProfile}
                multiportEnabled={multiportEnabled}
                multiportNodeCount={multiportNodeCount}
                multiportSourceProfile={multiportSourceProfile}
                otherProfileMultiportCount={otherProfileMultiportCount}
                enablingMultiport={enablingMultiport}
                onEnableMultiport={onEnableMultiport}
                singleNodeProtected={singleNodeProtected}
                compact
                onAfterReset={async () => {
                  if (onRefreshProxies) await onRefreshProxies();
                }}
              />

              <div className="flex items-center justify-end gap-2 pt-0.5">
                <button
                  type="button"
                  disabled={
                    savingProxy ||
                    proxyDraft === (account.proxy || "") ||
                    (proxyDraft === "" && proxyNodes.length > 0)
                  }
                  onClick={() => {
                    void handleSaveProxy().then(() => dispatchProxyUpdated());
                  }}
                  className="px-3.5 py-1.5 rounded-lg z-primary-btn font-medium cursor-pointer disabled:opacity-45 shrink-0"
                >
                  {savingProxy ? "切换中..." : "应用代理"}
                </button>
              </div>
            </div>
          )}

          {/* Channel-Specific Diagnostics (Gemini / Muse / Recent Errors) */}
          {isGemini && geminiMeta && (
            <div
              className="rounded-xl p-3 space-y-2"
              style={{
                background: "var(--bg-input)",
                border: "1px solid var(--hairline)",
              }}
            >
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-medium z-text-muted flex items-center gap-1">
                  <ShieldCheck size={12} />
                  <span>Gemini Profile & Cookie 体检</span>
                </span>
                <span className="font-mono-num text-[10.5px] z-text-muted">
                  {geminiMeta.tier || "free"} ·{" "}
                  {geminiMeta.flow_access
                    ? `Flow ✓${geminiMeta.flow_credits ? ` (${geminiMeta.flow_credits})` : ""}`
                    : "Flow 未开通"}
                </span>
              </div>
              <div className="grid grid-cols-2 gap-1.5">
                {cookieChecks.map((chk) => (
                  <div
                    key={chk.label}
                    className={`flex items-center justify-between px-2 py-1 rounded-lg border font-mono-num text-[10.5px] ${
                      chk.ok
                        ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                        : chk.required
                          ? "border-rose-500/30 bg-rose-500/10 text-rose-600 dark:text-rose-400"
                          : "z-border z-muted z-text-muted"
                    }`}
                  >
                    <span className="truncate">{chk.label}</span>
                    <span>{chk.ok ? "✓" : "✗"}</span>
                  </div>
                ))}
              </div>
              <div className="text-[11px] font-mono-num z-text-muted space-y-0.5">
                <div>
                  SNlM0e {geminiMeta.snlm0e_ready ? "✓" : "✗"} · BL{" "}
                  {geminiMeta.bl_present ? "✓" : "✗"} · FSID{" "}
                  {geminiMeta.fsid_present ? "✓" : "✗"}
                </div>
                {geminiMeta.profile_dir && (
                  <div className="truncate" title={geminiMeta.profile_dir}>
                    Profile：{geminiMeta.profile_dir_exists ? "就绪" : "未创建"} (
                    {geminiMeta.profile_dir})
                  </div>
                )}
              </div>
            </div>
          )}

          {isMuse && (
            <div
              className="rounded-xl p-3 space-y-1.5"
              style={{
                background: "var(--bg-input)",
                border: "1px solid var(--hairline)",
              }}
            >
              <div className="text-[11px] font-medium z-text-muted">
                Meta AI Muse 身份信息
              </div>
              <div className="font-mono-num text-[11px] space-y-1">
                <div>真实邮箱：{account.email || "待同步"}</div>
                {account.account_name && <div>账号昵称：{account.account_name}</div>}
                {account.external_user_id && (
                  <div>External UID：{account.external_user_id}</div>
                )}
              </div>
            </div>
          )}

          {(account.last_error ||
            account.last_renew_error ||
            account.last_action_summary) && (
            <div
              className="rounded-xl p-3 space-y-1.5"
              style={{
                background: "var(--bg-input)",
                border: "1px solid var(--hairline)",
              }}
            >
              <div className="text-[11px] font-medium z-text-muted">
                最近诊断与运维记录
              </div>
              {account.last_action_summary && (
                <div
                  className="text-[11.5px] break-words"
                  style={{
                    color: account.last_action_ok
                      ? "var(--pill-success-text)"
                      : "var(--pill-warn-text)",
                  }}
                >
                  {account.last_action_summary}
                </div>
              )}
              {(account.last_renew_error || account.last_error) && (
                <div
                  className="text-[11px] font-mono-num break-words"
                  style={{ color: "var(--pill-danger-text)" }}
                >
                  {account.last_renew_error || account.last_error}
                </div>
              )}
            </div>
          )}

          {providerId === "dashscope" && (
            <DashscopeModelPermissionsPanel accountId={account.id} onNotice={onNotice} />
          )}

          {/* Channel-Specific & Lifecycle Action Grid */}
          <div className="space-y-2 pt-1">
            <div className="text-[11px] font-medium z-text-muted">快捷运维操作</div>
            <div className="flex flex-wrap gap-2">
              <button
                type="button"
                disabled={actionLoadingKey === `${account.id}:probe`}
                onClick={() => onAction(account, "probe")}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
              >
                <Activity
                  size={12}
                  className={
                    actionLoadingKey === `${account.id}:probe` ? "animate-spin" : ""
                  }
                />
                <span>健康测活</span>
              </button>

              {isMuse && (
                <>
                  <button
                    type="button"
                    onClick={() => onOpenMuseChat(account)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 font-medium cursor-pointer"
                  >
                    <MessageSquare size={12} />
                    <span>Muse 对话调优</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => onOpenWebAuthForAccount(account)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <KeyRound size={12} />
                    <span>Web 授权</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => onAction(account, "open_web")}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <ExternalLink size={12} />
                    <span>打开网页</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => onAction(account, "sync_profile")}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <RefreshCw size={12} />
                    <span>同步资料</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => onAction(account, "sync_chrome")}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <Sparkles size={12} />
                    <span>从本机同步</span>
                  </button>
                </>
              )}

              {isGemini && (
                <>
                  <button
                    type="button"
                    onClick={() => onOpenWebAuthForAccount(account)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-400 font-medium cursor-pointer"
                  >
                    <KeyRound size={12} />
                    <span>Web 授权</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => onAction(account, "sync_profile")}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <RefreshCw size={12} />
                    <span>同步资料与 Flow</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => onAction(account, "open_web")}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <ExternalLink size={12} />
                    <span>打开 Gemini</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => onAction(account, "open_flow")}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <ExternalLink size={12} />
                    <span>打开 Flow</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => onAction(account, "sync_chrome")}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <Sparkles size={12} />
                    <span>从调试端口同步</span>
                  </button>
                </>
              )}

              {!isWebCookie && account.has_kami_credentials && (
                isQueueCancellable ? (
                  <button
                    type="button"
                    onClick={() => onCancelQueuedAccount(account)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer"
                    style={{ color: "var(--pill-warn-text)" }}
                  >
                    <span>取消重登排队</span>
                  </button>
                ) : (
                  <button
                    type="button"
                    onClick={() => onAction(account, "login")}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <LogIn size={12} />
                    <span>卡密重登</span>
                  </button>
                )
              )}

              {(account.has_refresh_token || account.has_session_token) && (
                <button
                  type="button"
                  onClick={() => onAction(account, "refresh")}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                >
                  <RefreshCw size={12} />
                  <span>刷新续期</span>
                </button>
              )}

              <button
                type="button"
                onClick={() =>
                  onAction(
                    account,
                    account.status === "disabled" ? "enable" : "disable"
                  )
                }
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
              >
                {account.status === "disabled" ? (
                  <Play size={12} />
                ) : (
                  <Pause size={12} />
                )}
                <span>{account.status === "disabled" ? "启用账号" : "停用账号"}</span>
              </button>

              {(account.status === "active" || account.status === "standby") && (
                <button
                  type="button"
                  onClick={() =>
                    onAction(
                      account,
                      account.status === "standby" ? "activate" : "standby"
                    )
                  }
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn cursor-pointer"
                >
                  <Clock size={12} />
                  <span>{account.status === "standby" ? "激活回池" : "转为待命"}</span>
                </button>
              )}

              <button
                type="button"
                onClick={() => onRequestDelete(account)}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-red-500/35 bg-red-500/10 text-red-600 dark:text-red-400 hover:bg-red-500/20 font-medium cursor-pointer"
              >
                <Trash2 size={12} />
                <span>移除账号</span>
              </button>
            </div>
          </div>
        </div>
      </aside>
    </div>
  );
};
