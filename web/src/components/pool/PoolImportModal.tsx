import React, { useCallback, useEffect, useState } from "react";
import {
  Check,
  ChevronDown,
  ChevronUp,
  Copy,
  ExternalLink,
  KeyRound,
  Loader2,
  LogIn,
  Play,
  RefreshCw,
  Sparkles,
  Terminal,
  X,
} from "lucide-react";
import {
  executeAccountAction,
  extractFromChromeCDP,
  fetchChromeProfiles,
  importAccounts,
  launchDebugChrome,
  type AccountView,
  type KamiLoginTask,
  type LocalChromeProfile,
} from "../../api/client";
import { getChannelConfig } from "./poolChannelConfig";
import { isPlaceholderWebEmail } from "./PoolAccountTable";
import { DashscopeApiKeyGuide } from "../DashscopeApiKeyGuide";

const IMPORT_PLACEHOLDERS: Record<string, string> = {
  cookie:
    "每行一个账号凭据，支持纯 Cookie 内容：\ndatr=...; hatch_sess=...; ps_l=0\n\n或附带账号标识 / 代理 / 备注（---- 分隔）：\nuser@example.com----datr=...; hatch_sess=...\nuser@example.com----datr=...; hatch_sess=...----http://127.0.0.1:7890----主号1",
  kami: "每行一条卡密，支持 ---- / | / 空格 / Tab 分隔，自动识别 邮箱、密码、2FA密钥、Access Token (eyJ...) 与 Refresh Token (rt_...)，不限字段顺序\n例如: user@example.com----MyPassword123----JBSWY3DPEHPK3PXP",
  sub2api_json:
    '粘贴 Sub2API 标准导出 JSON（包含 "type": "sub2api-data" 与 "accounts" 数组）',
  access_token: "每行一条 Access Token (eyJ...)，可选携带 account_id",
  refresh_token: "每行一条 Refresh Token (rt_...)",
  session_token: "每行一条会话 Cookie 或 NextAuth Session Token",
  free_uuid: "留空则按下方数量自动生成 UUID 访客设备，或每行粘贴一个 UUID",
  api_key: "每行一条 API Key（如 sk-xxxxxxxxxxxxxxxxxxxx）\n导入后立即激活并参与调度",
};

const GROK_AUTO_PLACEHOLDER =
  "每行自动识别，可混合粘贴：\nuser@example.com|MyPassword123|JBSWY3DPEHPK3PXP\nuser@example.com----MyPassword123----JBSWY3DPEHPK3PXP\nuser@example.com----sso=...; sso-rw=...\nsso=...; sso-rw=...";

const GROK_KAMI_PLACEHOLDER =
  "每行一条 Grok 卡密：邮箱|密码|2FA密钥\nuser@example.com|MyPassword123|JBSWY3DPEHPK3PXP\n可选追加代理：user@example.com|MyPassword123|JBSWY3DPEHPK3PXP|http://proxy:port";

const GROK_COOKIE_PLACEHOLDER =
  "每行一条已有 SSO Cookie：sso=...; sso-rw=...\n也可附带邮箱标识：user@example.com----sso=...; sso-rw=...";

const GEMINI_COOKIE_PLACEHOLDER =
  '支持三种格式导入（自动识别）：\n1) Cookie-Editor JSON 数组：[{"name":"__Secure-1PSID","value":"...","domain":".google.com"}, ...]\n2) 完整 Cookie 请求头：__Secure-1PSID=...; __Secure-1PSIDTS=...; SID=...; SAPISID=...\n3) 四段式批量行：user@gmail.com----__Secure-1PSID=...; SID=...----http://127.0.0.1:7890----主号1';

const JIMENG_COOKIE_PLACEHOLDER =
  "每行一条即梦 sessionid 或完整 Cookie\n导入后立即激活即梦生图/视频号池";

export interface PoolImportModalProps {
  open: boolean;
  providerId: string;
  providerName: string;
  headlessLogin: boolean;
  initialMode?: "batch" | "wizard" | "chrome";
  targetAccount?: AccountView | null;
  existingAccounts?: AccountView[];
  onClose: () => void;
  onImported: (loginTask?: KamiLoginTask | null) => Promise<void>;
  onNotice: (notice: { type: "info" | "success" | "error"; text: string }) => void;
}

export const PoolImportModal: React.FC<PoolImportModalProps> = ({
  open,
  providerId,
  providerName,
  headlessLogin,
  initialMode = "batch",
  targetAccount = null,
  existingAccounts = [],
  onClose,
  onImported,
  onNotice,
}) => {
  const cfg = getChannelConfig(providerId);
  const isGemini = providerId === "gemini";
  const isMuse = providerId === "meta_muse";
  const isGrok = providerId === "grok";
  const isApiKey = cfg.group === "apikey";
  const isJimeng = providerId === "jimeng";

  // Top-level mode tab for Gemini / Muse (chrome sync / web auth wizard / batch cookie)
  const [webMode, setWebMode] = useState<"chrome" | "wizard" | "batch">(
    initialMode
  );

  // Batch import state
  const [importFormat, setImportFormat] = useState("kami");
  const [importText, setImportText] = useState("");
  const [importRemark, setImportRemark] = useState("");
  const [generateCount, setGenerateCount] = useState(10);
  const [importing, setImporting] = useState(false);

  // Web auth wizard state (Gemini & Muse)
  const [targetAccountId, setTargetAccountId] = useState("");
  const [targetEmail, setTargetEmail] = useState("");
  const [accountName, setAccountName] = useState("");
  const [externalUserId, setExternalUserId] = useState("");
  const [profileMeta, setProfileMeta] = useState("");
  const [oauthRemark, setOauthRemark] = useState("");
  const [oauthCookie, setOauthCookie] = useState("");
  const [oauthSubmitting, setOauthSubmitting] = useState(false);
  const [extractingChrome, setExtractingChrome] = useState(false);
  const [browserLoggingIn, setBrowserLoggingIn] = useState(false);

  // Gemini Chrome CDP sync state
  const [chromeDebugUrl, setChromeDebugUrl] = useState("http://127.0.0.1:9222");
  const [chromeProfiles, setChromeProfiles] = useState<LocalChromeProfile[]>([]);
  const [chromeLaunchCmd, setChromeLaunchCmd] = useState("");
  const [chromeLaunchPsCmd, setChromeLaunchPsCmd] = useState("");
  const [loadingProfiles, setLoadingProfiles] = useState(false);
  const [launchingDebugChrome, setLaunchingDebugChrome] = useState(false);
  const [showManualCmds, setShowManualCmds] = useState(false);
  const [cdpLaunchNote, setCdpLaunchNote] = useState<string | null>(null);
  const [extractingCdpKey, setExtractingCdpKey] = useState<string | null>(null);
  const [cdpError, setCdpError] = useState<{
    error: string;
    hint?: string;
    launchCommand?: string;
    launchCommandPowerShell?: string;
  } | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);

  const loadLocalChromeProfiles = useCallback(async () => {
    if (!isGemini && !isGrok) return;
    setLoadingProfiles(true);
    try {
      const res = await fetchChromeProfiles(isGrok ? "grok" : "gemini");
      setChromeProfiles(res.profiles || []);
      if (res.launch_command) setChromeLaunchCmd(res.launch_command);
      if (res.launch_command_powershell)
        setChromeLaunchPsCmd(res.launch_command_powershell);
    } catch {
      // ignore non-fatal scan error
    } finally {
      setLoadingProfiles(false);
    }
  }, [isGemini, isGrok]);

  useEffect(() => {
    if (!open) return;

    if (isGrok) setImportFormat("auto");
    else if (isGemini || isMuse || isJimeng) setImportFormat("cookie");
    else if (isApiKey) setImportFormat("api_key");
    else setImportFormat("kami");

    if (isGemini) {
      setWebMode(targetAccount ? "wizard" : initialMode);
      setCdpError(null);
      setCdpLaunchNote(null);
      setShowManualCmds(false);
      void loadLocalChromeProfiles();
    } else if (isGrok) {
      setWebMode(initialMode === "chrome" ? "chrome" : "batch");
      setCdpError(null);
      setCdpLaunchNote(null);
      setShowManualCmds(false);
      void loadLocalChromeProfiles();
    } else if (isMuse) {
      setWebMode(
        targetAccount
          ? "wizard"
          : initialMode === "chrome"
            ? "wizard"
            : initialMode
      );
    } else {
      setWebMode("batch");
    }

    setTargetAccountId(targetAccount?.id || "");
    setTargetEmail(targetAccount?.email || targetAccount?.id || "");
    setAccountName(targetAccount?.account_name || "");
    setExternalUserId(targetAccount?.external_user_id || "");
    setProfileMeta(targetAccount?.profile_meta || "");
    setOauthRemark(targetAccount?.remark || "");
    setOauthCookie("");
  }, [
    open,
    providerId,
    initialMode,
    targetAccount,
    isGrok,
    isGemini,
    isMuse,
    isJimeng,
    isApiKey,
    loadLocalChromeProfiles,
  ]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !importing && !oauthSubmitting) {
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, importing, oauthSubmitting, onClose]);

  if (!open) return null;

  const lineCount = importText
    .split(/\r?\n/)
    .filter((l) => l.trim().length > 0).length;

  const handleCopyCmd = async (key: string, val: string) => {
    try {
      await navigator.clipboard.writeText(val);
      setCopiedId(key);
      window.setTimeout(() => setCopiedId(null), 1500);
    } catch {
      // ignore
    }
  };

  const handleBatchSubmit = async () => {
    const trimmed = importText.trim();
    if (importFormat !== "free_uuid" && !trimmed) {
      onNotice({ type: "error", text: "请粘贴要导入的账号凭据内容" });
      return;
    }
    setImporting(true);
    try {
      const res = await importAccounts({
        provider: providerId,
        credentialType: importFormat,
        rawText: trimmed,
        persist: true,
        autoLogin:
          isGrok && (importFormat === "auto" || importFormat === "kami"),
        headless: headlessLogin,
        generateCount:
          importFormat === "free_uuid" && !trimmed ? generateCount : 0,
        remark: importRemark.trim() || undefined,
      });
      const r = res.result;
      const extraMsg = r.messages?.length ? `（${r.messages.join("；")}）` : "";
      setImportText("");
      setImportRemark("");
      onClose();

      if (r.login_task) {
        onNotice({
          type: "info",
          text: `导入完成并已创建无头 SSO 提取任务（队列 ${r.login_task.total} 个账号）。`,
        });
        await onImported(r.login_task);
      } else {
        onNotice({
          type: r.failed > 0 && r.added === 0 ? "error" : "success",
          text: `导入完成：新增 ${r.added} 个，跳过重复 ${r.skipped} 个，失败 ${r.failed} 个${extraMsg}`,
        });
        await onImported(null);
      }
    } catch (e: any) {
      onNotice({
        type: "error",
        text: `导入失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setImporting(false);
    }
  };

  const handleBrowserLogin = async () => {
    const targetProv = isGemini ? "gemini" : "meta_muse";
    setBrowserLoggingIn(true);
    onNotice({
      type: "info",
      text: isGemini
        ? "正在启动独立持久化 Chrome Profile 打开 gemini.google.com，请在弹出窗口中完成登录..."
        : "正在启动内置授权浏览器并打开 muse.ai，请在弹出窗口中完成登录...",
    });
    try {
      const res = await executeAccountAction(
        targetProv,
        targetAccountId || "current",
        "browser_login"
      );
      if (res.result?.ok && res.result.cookie) {
        setOauthCookie(res.result.cookie);
        if (res.result.target_id && !targetAccountId) {
          setTargetAccountId(res.result.target_id);
        }
        if (
          res.result.email &&
          (!targetEmail ||
            isPlaceholderWebEmail(targetEmail) ||
            targetEmail === targetAccountId)
        ) {
          setTargetEmail(res.result.email);
        }
        if (res.result.account_name) setAccountName(res.result.account_name);
        if (res.result.external_user_id)
          setExternalUserId(res.result.external_user_id);
        if (res.result.profile_meta) setProfileMeta(res.result.profile_meta);
        try {
          await navigator.clipboard.writeText(res.result.cookie);
        } catch {
          // ignore
        }
        const desc = [
          res.result.account_name,
          res.result.email,
          res.result.external_user_id ? `UID ${res.result.external_user_id}` : "",
        ]
          .filter(Boolean)
          .join(" · ");
        onNotice({
          type: "success",
          text: desc
            ? `已捕获 ${res.result.count || ""} 个会话 Cookie，并识别账号：${desc}`
            : `已捕获 ${res.result.count || ""} 个会话 Cookie（含 HttpOnly），已自动填入！`,
        });
      } else {
        onNotice({
          type: "error",
          text:
            res.result?.error ||
            "浏览器授权未获取到 Cookie，请重试或手动从 F12 Network 复制",
        });
      }
    } catch (e: any) {
      onNotice({
        type: "error",
        text: `启动授权浏览器失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setBrowserLoggingIn(false);
    }
  };

  const handleExtractMuseChrome = async () => {
    setExtractingChrome(true);
    try {
      const res = await executeAccountAction(
        "meta_muse",
        "current",
        "extract_chrome"
      );
      if (res.result?.ok && res.result.cookie) {
        setOauthCookie(res.result.cookie);
        onNotice({
          type: "success",
          text: `成功从本机 Chrome 提取 ${res.result.count || ""} 个 Muse Cookie，已自动填入！`,
        });
      } else {
        onNotice({
          type: "error",
          text:
            res.result?.error ||
            "未在本地 Chrome 找到已登录的 muse.ai 凭据，请使用「启动授权浏览器登录」",
        });
      }
    } catch (e: any) {
      onNotice({
        type: "error",
        text: `读取本机 Chrome 失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setExtractingChrome(false);
    }
  };

  const handleLaunchDebugChrome = async () => {
    const targetProv = isGrok ? "grok" : "gemini";
    setLaunchingDebugChrome(true);
    setCdpError(null);
    setCdpLaunchNote(null);
    try {
      const res = await launchDebugChrome(targetProv, {
        target_id: targetAccountId || undefined,
      });
      if (res.result?.ok) {
        if (res.result.debug_url) setChromeDebugUrl(res.result.debug_url);
        setCdpLaunchNote(
          res.result.message ||
            (isGrok
              ? "已就绪独立调试浏览器窗口，登录 grok.com 后点击「连接端口并提取 SSO」"
              : "已就绪独立调试浏览器窗口，登录 gemini.google.com 后点击「连接调试端口并入池」")
        );
      } else {
        setShowManualCmds(true);
        setCdpError({
          error: res.result?.error || "后台拉起调试浏览器失败",
          hint: res.result?.hint,
          launchCommand: res.result?.launch_command || chromeLaunchCmd,
          launchCommandPowerShell:
            res.result?.launch_command_powershell || chromeLaunchPsCmd,
        });
      }
    } catch (e: any) {
      setShowManualCmds(true);
      setCdpError({
        error: e?.message || "后台拉起调试浏览器失败",
        launchCommand: chromeLaunchCmd,
        launchCommandPowerShell: chromeLaunchPsCmd,
      });
    } finally {
      setLaunchingDebugChrome(false);
    }
  };

  const handleExtractChromeCDP = async (opts: {
    key: string;
    debugUrl?: string;
    profile?: LocalChromeProfile;
  }) => {
    const targetProv = isGrok ? "grok" : "gemini";
    setExtractingCdpKey(opts.key);
    setCdpError(null);
    try {
      const res = await extractFromChromeCDP(targetProv, {
        debug_url: opts.debugUrl,
        browser: opts.profile?.browser,
        user_data_dir: opts.profile?.user_data_dir,
        profile_dir: opts.profile?.profile_dir,
        target_id: isGemini ? targetAccountId || undefined : undefined,
        account_id: isGrok ? targetAccountId || undefined : undefined,
        remark: isGemini ? oauthRemark.trim() || undefined : undefined,
      });
      if (res.result?.ok) {
        onClose();
        onNotice({
          type: "success",
          text:
            res.result.message ||
            (isGrok
              ? `成功从本机 Chrome 提取 Grok SSO Cookie（${res.result.email || res.result.id || "Grok 账号"}）`
              : `成功从本机 Chrome 提取并激活 ${res.result.email || res.result.id || "Gemini 账号"}`),
        });
        await onImported(null);
      } else {
        setCdpError({
          error:
            res.result?.error ||
            (isGrok ? "提取 Grok Chrome SSO Cookie 失败" : "提取 Chrome 认证信息失败"),
          hint: res.result?.hint,
          launchCommand: res.result?.launch_command || chromeLaunchCmd,
          launchCommandPowerShell:
            res.result?.launch_command_powershell || chromeLaunchPsCmd,
        });
      }
    } catch (e: any) {
      setCdpError({
        error: e?.message || "连接本机 Chrome 失败",
        launchCommand: chromeLaunchCmd,
        launchCommandPowerShell: chromeLaunchPsCmd,
      });
    } finally {
      setExtractingCdpKey(null);
    }
  };

  const handleOAuthSubmit = async () => {
    const trimmed = oauthCookie.trim();
    if (!trimmed) {
      onNotice({ type: "error", text: "请粘贴登录成功后的完整 Cookie 内容" });
      return;
    }
    if (isMuse && !trimmed.includes("hatch_sess=")) {
      onNotice({
        type: "error",
        text: "Cookie 缺少核心 HttpOnly 鉴权字段 hatch_sess。请使用「启动授权浏览器登录」或从 F12 Network 请求头复制完整 Cookie。",
      });
      return;
    }
    if (
      isGemini &&
      !trimmed.startsWith("[") &&
      !trimmed.startsWith("{") &&
      !trimmed.includes("__Secure-1PSID=") &&
      !(trimmed.includes("SID=") && trimmed.includes("SAPISID=")) &&
      !trimmed.includes("next-auth.session-token=")
    ) {
      onNotice({
        type: "error",
        text: "Google Cookie 缺少核心鉴权字段（需包含 __Secure-1PSID、SID+SAPISID 或 Cookie-Editor JSON）。",
      });
      return;
    }

    setOauthSubmitting(true);
    try {
      let normalized = trimmed;
      if (trimmed.startsWith("[") || trimmed.startsWith("{")) {
        try {
          normalized = JSON.stringify(JSON.parse(trimmed));
        } catch {
          // keep original
        }
      }
      const payload = targetEmail ? `${targetEmail}----${normalized}` : normalized;
      await importAccounts({
        provider: providerId,
        credentialType: "cookie",
        rawText: payload,
        persist: true,
        autoLogin: false,
        headless: true,
        targetId: targetAccountId || undefined,
        accountName: accountName.trim() || undefined,
        externalUserId: externalUserId.trim() || undefined,
        profileMeta: profileMeta.trim() || undefined,
        remark: oauthRemark.trim() || undefined,
      });
      onClose();
      onNotice({
        type: "success",
        text: `授权成功！已为 ${accountName || targetEmail || "账号"} 录入完整凭据并激活。`,
      });
      await onImported(null);
    } catch (e: any) {
      onNotice({
        type: "error",
        text: `授权凭据提交失败: ${e?.message || "未知错误"}`,
      });
    } finally {
      setOauthSubmitting(false);
    }
  };

  const renderDebugCmdBox = (keyPrefix: string, cmd?: string, ps?: string) => {
    const cmdVal = (cmd || "").trim();
    const psVal = (ps || "").trim();
    if (!cmdVal && !psVal) return null;
    return (
      <div className="space-y-2 pt-1">
        <div className="px-2.5 py-1.5 rounded-lg border border-amber-500/35 bg-amber-500/10 text-amber-800 dark:text-amber-200 text-[11px]">
          请在 PowerShell / CMD / Win+R 执行，切勿粘贴到 Chrome 地址栏
        </div>
        {psVal && (
          <div className="space-y-1">
            <div className="flex items-center justify-between text-[11px] z-text-muted">
              <span>Windows PowerShell：</span>
              <button
                type="button"
                onClick={() => void handleCopyCmd(`${keyPrefix}_ps`, psVal)}
                className="inline-flex items-center gap-1 text-blue-500 hover:underline cursor-pointer"
              >
                {copiedId === `${keyPrefix}_ps` ? <Check size={11} /> : <Copy size={11} />}
                <span>{copiedId === `${keyPrefix}_ps` ? "已复制" : "复制"}</span>
              </button>
            </div>
            <pre className="p-2 rounded-lg p-code-box font-mono-num text-[10.5px] overflow-x-auto whitespace-pre-wrap break-all">
              {psVal}
            </pre>
          </div>
        )}
        {cmdVal && (
          <div className="space-y-1">
            <div className="flex items-center justify-between text-[11px] z-text-muted">
              <span>CMD / Win+R：</span>
              <button
                type="button"
                onClick={() => void handleCopyCmd(`${keyPrefix}_cmd`, cmdVal)}
                className="inline-flex items-center gap-1 text-blue-500 hover:underline cursor-pointer"
              >
                {copiedId === `${keyPrefix}_cmd` ? <Check size={11} /> : <Copy size={11} />}
                <span>{copiedId === `${keyPrefix}_cmd` ? "已复制" : "复制"}</span>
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

  const batchPlaceholder = isGrok
    ? importFormat === "auto"
      ? GROK_AUTO_PLACEHOLDER
      : importFormat === "kami"
        ? GROK_KAMI_PLACEHOLDER
        : GROK_COOKIE_PLACEHOLDER
    : isGemini
      ? GEMINI_COOKIE_PLACEHOLDER
      : isJimeng
        ? JIMENG_COOKIE_PLACEHOLDER
        : IMPORT_PLACEHOLDERS[importFormat] || "";

  return (
    <div
      className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
      onClick={() => !importing && !oauthSubmitting && onClose()}
    >
      <div
        className="p-surface z-text rounded-2xl max-w-xl w-full max-h-[90vh] overflow-y-auto p-5 shadow-2xl space-y-4 text-xs"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="flex items-center justify-between pb-3 border-b z-border">
          <div>
            <h3 className="text-sm font-semibold">
              导入 {providerName} 账号
            </h3>
            <p className="z-text-muted mt-0.5">
              {cfg.groupLabel} · 自适应凭据识别与持久化入池
            </p>
          </div>
          <button
            type="button"
            disabled={importing || oauthSubmitting}
            onClick={onClose}
            className="p-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
            aria-label="关闭导入弹窗"
          >
            <X size={14} />
          </button>
        </div>

        {/* Gemini / Muse / Grok Adaptive Mode Tabs */}
        {(isGemini || isMuse || isGrok) && (
          <div className="flex flex-wrap gap-1.5">
            {isGrok && (
              <>
                <button
                  type="button"
                  onClick={() => setWebMode("batch")}
                  className={`px-3 py-1.5 rounded-xl border font-medium cursor-pointer transition-colors ${
                    webMode === "batch"
                      ? "p-chip-active"
                      : "z-border z-surface z-text-sec z-ghost-btn"
                  }`}
                >
                  卡密 / SSO 批量导入
                </button>
                <button
                  type="button"
                  onClick={() => setWebMode("chrome")}
                  className={`px-3 py-1.5 rounded-xl border font-medium cursor-pointer transition-colors ${
                    webMode === "chrome"
                      ? "p-chip-active"
                      : "z-border z-surface z-text-sec z-ghost-btn"
                  }`}
                >
                  从本机 Chrome 提取 SSO
                </button>
              </>
            )}
            {isGemini && (
              <button
                type="button"
                onClick={() => setWebMode("chrome")}
                className={`px-3 py-1.5 rounded-xl border font-medium cursor-pointer transition-colors ${
                  webMode === "chrome"
                    ? "p-chip-active"
                    : "z-border z-surface z-text-sec z-ghost-btn"
                }`}
              >
                本机 Chrome 一键同步
              </button>
            )}
            {(isGemini || isMuse) && (
              <>
                <button
                  type="button"
                  onClick={() => setWebMode("wizard")}
                  className={`px-3 py-1.5 rounded-xl border font-medium cursor-pointer transition-colors ${
                    webMode === "wizard"
                      ? "p-chip-active"
                      : "z-border z-surface z-text-sec z-ghost-btn"
                  }`}
                >
                  {isMuse ? "Web 扫码 / 浏览器授权" : "Web 授权向导"}
                </button>
                <button
                  type="button"
                  onClick={() => setWebMode("batch")}
                  className={`px-3 py-1.5 rounded-xl border font-medium cursor-pointer transition-colors ${
                    webMode === "batch"
                      ? "p-chip-active"
                      : "z-border z-surface z-text-sec z-ghost-btn"
                  }`}
                >
                  Cookie 批量导入
                </button>
              </>
            )}
          </div>
        )}

        {/* MODE A: Gemini & Grok Chrome CDP One-Click Sync */}
        {(isGemini || isGrok) && webMode === "chrome" && (
          <div className="space-y-3">
            {isGrok && existingAccounts.length > 0 && (
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">
                  绑定目标 Grok 账号（可选）
                </label>
                <select
                  value={targetAccountId}
                  onChange={(e) => setTargetAccountId(e.target.value)}
                  className="w-full px-2.5 py-1.5 rounded-xl p-input text-xs focus:outline-none"
                >
                  <option value="">自动新建 / 按 Cookie 匹配入池</option>
                  {existingAccounts.map((acc) => (
                    <option key={acc.id} value={acc.id}>
                      {acc.email || acc.id} ({acc.status})
                    </option>
                  ))}
                </select>
              </div>
            )}

            {isGemini && (
              <div className="p-3.5 rounded-xl border border-blue-500/30 bg-blue-500/8 space-y-2">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="font-semibold text-blue-700 dark:text-blue-300 flex items-center gap-1.5">
                    <LogIn size={14} />
                    <span>推荐首选：独立持久化 Chrome 一键登录</span>
                  </div>
                  <button
                    type="button"
                    disabled={browserLoggingIn || launchingDebugChrome}
                    onClick={() => {
                      setWebMode("wizard");
                      void handleBrowserLogin();
                    }}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium cursor-pointer disabled:opacity-50"
                  >
                    <LogIn size={12} />
                    <span>启动授权浏览器</span>
                  </button>
                </div>
                <p className="z-text-muted leading-relaxed">
                  自动分配独立持久化 Profile 与粘性代理，登录后自动捕获{" "}
                  <code className="px-1 rounded z-muted">__Secure-1PSID</code> 等 HttpOnly Cookie。
                </p>
              </div>
            )}

            <div className="p-3.5 rounded-xl border border-emerald-500/25 bg-emerald-500/5 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="font-semibold text-emerald-700 dark:text-emerald-300 flex items-center gap-1.5">
                  <Terminal size={13} />
                  <span>
                    {isGrok
                      ? "连接本机 Chrome 调试端口提取 Grok SSO"
                      : "连接本机 Chrome 调试端口提取"}
                  </span>
                </div>
                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    disabled={launchingDebugChrome || Boolean(extractingCdpKey)}
                    onClick={() => void handleLaunchDebugChrome()}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-emerald-600/15 border border-emerald-500/40 text-emerald-700 dark:text-emerald-300 font-medium cursor-pointer disabled:opacity-50"
                  >
                    {launchingDebugChrome ? (
                      <Loader2 size={11} className="animate-spin" />
                    ) : (
                      <Play size={11} />
                    )}
                    <span>
                      {launchingDebugChrome ? "拉起中..." : "一键拉起调试窗口"}
                    </span>
                  </button>
                  <button
                    type="button"
                    disabled={loadingProfiles}
                    onClick={() => void loadLocalChromeProfiles()}
                    className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer"
                  >
                    <RefreshCw
                      size={11}
                      className={loadingProfiles ? "animate-spin" : ""}
                    />
                    <span>刷新</span>
                  </button>
                </div>
              </div>

              {cdpLaunchNote && (
                <div className="px-2.5 py-1.5 rounded-lg border border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 text-[11px]">
                  {cdpLaunchNote}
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
                    void handleExtractChromeCDP({
                      key: "debug_port",
                      debugUrl: chromeDebugUrl,
                    })
                  }
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-emerald-600 hover:bg-emerald-700 text-white font-medium cursor-pointer disabled:opacity-50"
                >
                  {extractingCdpKey === "debug_port" ? (
                    <Loader2 size={12} className="animate-spin" />
                  ) : (
                    <Sparkles size={12} />
                  )}
                  <span>
                    {extractingCdpKey === "debug_port"
                      ? "提取中..."
                      : isGrok
                        ? "连接端口并提取 SSO"
                        : "连接端口并入池"}
                  </span>
                </button>
              </div>

              {/* Local Chrome Profiles List */}
              {chromeProfiles.length > 0 && (
                <div className="max-h-36 overflow-y-auto divide-y z-border rounded-lg border z-border z-surface">
                  {chromeProfiles.map((prof) => {
                    const rowKey = `prof:${prof.browser}:${prof.profile_dir}`;
                    const busy = extractingCdpKey === rowKey;
                    return (
                      <div
                        key={`${prof.user_data_dir}:${prof.profile_dir}`}
                        className="flex items-center justify-between gap-2 px-2.5 py-1.5 text-[11px]"
                      >
                        <div className="min-w-0">
                          <div className="font-medium truncate">
                            {prof.display_name || prof.profile_dir} (
                            {prof.browser_label})
                          </div>
                          <div className="z-text-muted font-mono-num truncate">
                            {prof.email || "未记录邮箱"}
                          </div>
                        </div>
                        <button
                          type="button"
                          disabled={Boolean(extractingCdpKey)}
                          onClick={() =>
                            void handleExtractChromeCDP({
                              key: rowKey,
                              profile: prof,
                            })
                          }
                          className="px-2.5 py-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 font-medium cursor-pointer shrink-0 disabled:opacity-50"
                        >
                          {busy ? "提取中..." : "从此 Profile 提取"}
                        </button>
                      </div>
                    );
                  })}
                </div>
              )}

              {(chromeLaunchCmd || chromeLaunchPsCmd) && (
                <div>
                  <button
                    type="button"
                    onClick={() => setShowManualCmds((v) => !v)}
                    className="inline-flex items-center gap-1 text-[11px] z-text-sec hover:underline cursor-pointer"
                  >
                    {showManualCmds ? <ChevronUp size={12} /> : <ChevronDown size={12} />}
                    <span>
                      {showManualCmds ? "收起手动启动命令" : "展开手动终端启动命令"}
                    </span>
                  </button>
                  {showManualCmds &&
                    renderDebugCmdBox("manual", chromeLaunchCmd, chromeLaunchPsCmd)}
                </div>
              )}

              {cdpError && (
                <div className="p-2.5 rounded-lg border border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-300 space-y-1 text-[11px]">
                  <div className="font-medium">{cdpError.error}</div>
                  {cdpError.hint && <div>{cdpError.hint}</div>}
                  {renderDebugCmdBox(
                    "err",
                    cdpError.launchCommand,
                    cdpError.launchCommandPowerShell
                  )}
                </div>
              )}
            </div>
          </div>
        )}

        {/* MODE B: Web Auth Wizard (Gemini / Muse) */}
        {(isGemini || isMuse) && webMode === "wizard" && (
          <div className="space-y-3">
            <div className="p-3 rounded-xl border border-blue-500/25 bg-blue-500/5 space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-semibold text-blue-600 dark:text-blue-400 flex items-center gap-1.5">
                  <KeyRound size={13} />
                  <span>一键启动受控浏览器捕获真实 Cookie（含 HttpOnly）</span>
                </span>
                <div className="flex flex-wrap items-center gap-2">
                  {isMuse && (
                    <button
                      type="button"
                      disabled={extractingChrome || browserLoggingIn}
                      onClick={() => void handleExtractMuseChrome()}
                      className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-emerald-500/35 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 font-medium cursor-pointer disabled:opacity-50"
                    >
                      {extractingChrome ? (
                        <Loader2 size={11} className="animate-spin" />
                      ) : (
                        <Sparkles size={11} />
                      )}
                      <span>{extractingChrome ? "读取中..." : "从本机 Chrome 提取"}</span>
                    </button>
                  )}
                  <button
                    type="button"
                    disabled={extractingChrome || browserLoggingIn}
                    onClick={() => void handleBrowserLogin()}
                    className="inline-flex items-center gap-1 px-3 py-1 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium cursor-pointer disabled:opacity-50"
                  >
                    {browserLoggingIn ? (
                      <Loader2 size={11} className="animate-spin" />
                    ) : (
                      <LogIn size={11} />
                    )}
                    <span>
                      {browserLoggingIn ? "等待登录..." : "启动授权浏览器登录"}
                    </span>
                  </button>
                </div>
              </div>
              <div className="flex items-center justify-between gap-2 text-[11px] z-text-muted">
                <span>
                  登录完成后会自动识别邮箱/昵称/UID 并填充下方 Cookie，也可手动粘贴。
                </span>
                <a
                  href={isGemini ? "https://gemini.google.com/app" : "https://muse.ai/"}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1 text-blue-500 hover:underline shrink-0"
                >
                  <span>打开官网</span>
                  <ExternalLink size={10} />
                </a>
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">
                  目标账号邮箱 / 标识
                </label>
                <input
                  type="text"
                  value={targetEmail}
                  onChange={(e) => setTargetEmail(e.target.value)}
                  placeholder="留空则自动识别或新建"
                  className="w-full px-3 py-1.5 rounded-xl p-code-box font-mono-num text-xs focus:outline-none"
                />
              </div>
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">备注（可选）</label>
                <input
                  type="text"
                  maxLength={500}
                  value={oauthRemark}
                  onChange={(e) => setOauthRemark(e.target.value)}
                  placeholder="例如：主号 / 短剧主力"
                  className="w-full px-3 py-1.5 rounded-xl p-input text-xs focus:outline-none"
                />
              </div>
            </div>

            {(accountName || externalUserId) && (
              <div className="flex flex-wrap items-center gap-2 text-[11px] text-emerald-600 dark:text-emerald-400">
                {accountName && <span>识别昵称：{accountName}</span>}
                {externalUserId && (
                  <span className="font-mono-num">UID：{externalUserId}</span>
                )}
              </div>
            )}

            <div className="space-y-1">
              <label className="font-medium z-text-sec block">会话 Cookie 内容</label>
              <textarea
                rows={4}
                value={oauthCookie}
                onChange={(e) => setOauthCookie(e.target.value)}
                placeholder={
                  isGemini
                    ? "粘贴 Cookie-Editor JSON 或 __Secure-1PSID=...; __Secure-1PSIDTS=...;"
                    : "粘贴包含 hatch_sess= 的完整 Cookie..."
                }
                className="w-full p-2.5 rounded-xl p-code-box font-mono-num text-xs resize-y focus:outline-none"
              />
            </div>

            <div className="flex justify-end gap-2 pt-2 border-t z-border">
              <button
                type="button"
                disabled={oauthSubmitting}
                onClick={onClose}
                className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn font-medium cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={oauthSubmitting || !oauthCookie.trim()}
                onClick={() => void handleOAuthSubmit()}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
              >
                {oauthSubmitting ? (
                  <Loader2 size={12} className="animate-spin" />
                ) : (
                  <Check size={12} />
                )}
                <span>{oauthSubmitting ? "验真保存中..." : "确认授权并激活"}</span>
              </button>
            </div>
          </div>
        )}

        {/* MODE C: Standard Batch Import (ChatGPT / Grok / API Key / Jimeng / Gemini&Muse batch tab) */}
        {(!isGemini && !isMuse && !isGrok ? true : webMode === "batch") && (
          <div className="space-y-3">
            {providerId === "dashscope" && <DashscopeApiKeyGuide />}

            {/* Format selector for ChatGPT / Grok */}
            {(providerId === "chatgpt" || isGrok) && (
              <div className="space-y-1.5">
                <label className="font-medium z-text-sec block">凭据格式</label>
                <div className="grid grid-cols-2 sm:grid-cols-3 gap-1.5">
                  {(isGrok
                    ? [
                        { k: "auto", label: "自动混合识别" },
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
                      className={`px-2.5 py-1.5 rounded-xl border text-center cursor-pointer transition-colors ${
                        importFormat === opt.k
                          ? "p-chip-active font-medium"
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
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">
                  自动生成免登设备数量（下方留空时生效）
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
              <div className="flex items-center justify-between">
                <label className="font-medium z-text-sec">凭据内容</label>
                <span className="text-[11px] z-text-muted font-mono-num">
                  {importFormat === "sub2api_json"
                    ? "支持 Sub2API 完整 JSON"
                    : `已填写 ${lineCount} 行`}
                </span>
              </div>
              <textarea
                rows={7}
                value={importText}
                onChange={(e) => setImportText(e.target.value)}
                placeholder={batchPlaceholder}
                className="w-full p-3 rounded-xl p-code-box font-mono-num resize-y focus:outline-none"
              />
            </div>

            {(isMuse || isGemini) && (
              <div className="space-y-1">
                <label className="font-medium z-text-sec block">
                  默认备注（可选，行内第四段 ----remark 优先级更高）
                </label>
                <input
                  type="text"
                  maxLength={500}
                  value={importRemark}
                  onChange={(e) => setImportRemark(e.target.value)}
                  placeholder="例如：主号 / 注册批次 A"
                  className="w-full px-3 py-1.5 rounded-xl p-input text-xs focus:outline-none"
                />
              </div>
            )}

            {isGrok && (importFormat === "auto" || importFormat === "kami") && (
              <div className="px-3 py-2 rounded-xl border z-border z-muted text-[11px] z-text-sec leading-relaxed">
                自动识别卡密与已有 SSO Cookie；卡密将自动创建后台 SSO 提取任务，已有 Cookie 直接激活。
              </div>
            )}

            <div className="flex justify-end gap-2 pt-2 border-t z-border">
              <button
                type="button"
                disabled={importing}
                onClick={onClose}
                className="px-3.5 py-1.5 rounded-xl border z-border z-ghost-btn font-medium cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={importing}
                onClick={() => void handleBatchSubmit()}
                className="px-4 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
              >
                {importing ? "正在导入处理..." : "确认导入并持久化"}
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
};
