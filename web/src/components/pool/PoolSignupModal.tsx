import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  Ban,
  Check,
  CircleCheck,
  CircleX,
  Clock,
  Copy,
  Eye,
  EyeOff,
  Loader2,
  Mail,
  MonitorPlay,
  RefreshCw,
  ShieldCheck,
  TriangleAlert,
  UserPlus,
  X,
} from "lucide-react";
import {
  cancelGuidedSignup,
  executeAccountAction,
  fetchGuidedSignupTask,
  GuidedSignupBusyError,
  startGuidedSignup,
  type AccountView,
  type GuidedSignupTask,
} from "../../api/client";
import {
  deriveGuidedSignupSteps,
  formatGuidedSignupCountdown,
  generateSignupPassword,
  GUIDED_SIGNUP_PHASES,
  GUIDED_SIGNUP_POLL_INTERVAL_MS,
  isGuidedSignupTaskActive,
  validateGuidedSignupInput,
  type GuidedSignupStepState,
  type GuidedSignupStepView,
} from "../../lib/guidedSignup";

export interface PoolSignupModalProps {
  open: boolean;
  providerId: string;
  providerName: string;
  /** 与渠道级「号池代理 / 本机直连」开关同源：注册页用哪个出口打开。 */
  useProxy: boolean;
  /** 同步切换号池代理 / 本机直连（与渠道运维菜单同源）。 */
  onChangeUseProxy?: (useProxy: boolean) => void;
  /** 代理池没有健康节点且当前选择使用代理时，不允许发起。 */
  proxyBlocked: boolean;
  existingAccounts?: AccountView[];
  /** 当前渠道最近一次注册任务（由控制台持有，关闭弹窗后仍可持续轮询）。 */
  task: GuidedSignupTask | null;
  onClose: () => void;
  onTaskChange: (task: GuidedSignupTask | null) => void;
  /** 任务进入终态时回调：控制台据此刷新号池表格并给出提示。 */
  onSettled: (task: GuidedSignupTask) => void | Promise<void>;
  onNotice: (notice: { type: "info" | "success" | "error"; text: string }) => void;
}

const ACCOUNT_STATUS_LABELS: Record<string, string> = {
  active: "就绪",
  pending: "待激活",
  standby: "待命",
  expired: "已过期",
  rate_limited: "冷却中",
  disabled: "已停用",
  banned: "已封禁",
};

const HUMAN_CHECKLIST = [
  "在弹出的 Chrome 窗口里继续完成注册。程序只会选中「使用邮箱注册」并填好邮箱，不会点击「注册」等提交按钮。",
  "查收并填写邮箱验证码。",
  "完成人机验证（Cloudflare 验证由你本人完成，程序不会代过）。",
  "如果页面要求设置密码，就用上面显示的密码；如果你自己另设了密码，注册完成后在下方填回来。",
  "注册完成、页面跳转到 grok.com 后，浏览器会自动关闭。",
];

function StepBadge({ state }: { state: GuidedSignupStepState }) {
  const base = "mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded-full border";
  switch (state) {
    case "done":
      return (
        <span className={`${base} border-emerald-500/40 bg-emerald-500/15 text-emerald-600 dark:text-emerald-300`}>
          <Check size={10} strokeWidth={3} />
        </span>
      );
    case "current":
      return (
        <span className={`${base} border-sky-500/40 bg-sky-500/15 text-sky-600 dark:text-sky-300`}>
          <Loader2 size={10} className="animate-spin" />
        </span>
      );
    case "attention":
      return (
        <span className={`${base} border-amber-500/40 bg-amber-500/15 text-amber-600 dark:text-amber-300`}>
          <TriangleAlert size={10} />
        </span>
      );
    case "failed":
      return (
        <span className={`${base} border-red-500/40 bg-red-500/15 text-red-600 dark:text-red-300`}>
          <X size={10} strokeWidth={3} />
        </span>
      );
    case "cancelled":
      return (
        <span className={`${base} z-border z-text-muted`}>
          <Ban size={10} />
        </span>
      );
    default:
      return <span className={`${base} z-border`} />;
  }
}

function SignupStepItem({ step }: { step: GuidedSignupStepView }) {
  const labelClass =
    step.state === "pending"
      ? "z-text-muted"
      : step.state === "failed"
        ? "text-red-600 dark:text-red-300"
        : step.state === "attention"
          ? "text-amber-700 dark:text-amber-300"
          : "font-medium";
  return (
    <li className="flex gap-2.5">
      <StepBadge state={step.state} />
      <div className="min-w-0 flex-1">
        <div className={labelClass}>{step.label}</div>
        {step.hint && (
          <div className={`${step.state === "pending" ? "z-text-muted" : "z-text-sec"} leading-relaxed`}>
            {step.hint}
          </div>
        )}
        {step.detail && (
          <div className="mt-1 break-words rounded-lg bg-black/5 px-2 py-1 leading-relaxed dark:bg-white/10">
            {step.detail}
          </div>
        )}
      </div>
    </li>
  );
}

export const PoolSignupModal: React.FC<PoolSignupModalProps> = ({
  open,
  providerId,
  providerName,
  useProxy,
  onChangeUseProxy,
  proxyBlocked,
  existingAccounts = [],
  task,
  onClose,
  onTaskChange,
  onSettled,
  onNotice,
}) => {
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState(() => generateSignupPassword());
  const [showPassword, setShowPassword] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [starting, setStarting] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());
  // 在注册页实际设置的密码：与提交时不同才需要写回号池。
  const [actualPassword, setActualPassword] = useState("");
  const [savingPassword, setSavingPassword] = useState(false);
  const [passwordSaved, setPasswordSaved] = useState(false);
  /** 本页发起的任务 ID：只有它才知道对应的密码，接续别处发起的任务时不展示密码。 */
  const [ownedTaskId, setOwnedTaskId] = useState<string | null>(null);
  const trackedTaskIdRef = useRef<string | null>(null);

  const taskActive = isGuidedSignupTaskActive(task);
  const taskSettled = Boolean(task) && !taskActive;
  const cancellingNow = task?.status === "cancelling";
  const steps = useMemo(() => deriveGuidedSignupSteps(task, nowMs), [task, nowMs]);
  const countdown = formatGuidedSignupCountdown(task?.expires_at, nowMs);
  const passwordOwned = Boolean(task) && ownedTaskId === task?.id;
  const proxyBlockedNow = useProxy && proxyBlocked;
  const existingAccount = existingAccounts.find(
    (account) => (account.email || "").trim().toLowerCase() === email.trim().toLowerCase()
  );

  const taskId = task?.id ?? "";
  const taskProvider = task?.provider || providerId;

  // 轮询进行中的任务；弹窗关闭后仍然继续，收尾时通知控制台刷新号池。
  useEffect(() => {
    if (!taskId || !taskActive) return;
    let stopped = false;
    let timer = 0;
    const tick = async () => {
      try {
        const res = await fetchGuidedSignupTask(taskProvider, taskId);
        if (!stopped && res.task) onTaskChange(res.task);
      } catch {
        // 单次轮询失败不打断任务：下一轮重试。
      } finally {
        if (!stopped) {
          timer = window.setTimeout(() => void tick(), GUIDED_SIGNUP_POLL_INTERVAL_MS);
        }
      }
    };
    timer = window.setTimeout(() => void tick(), GUIDED_SIGNUP_POLL_INTERVAL_MS);
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, [taskId, taskActive, taskProvider, onTaskChange]);

  useEffect(() => {
    if (!taskActive) return;
    const timer = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [taskActive]);

  useEffect(() => {
    if (!task) return;
    if (taskActive) {
      trackedTaskIdRef.current = task.id;
      return;
    }
    if (trackedTaskIdRef.current !== task.id) return;
    trackedTaskIdRef.current = null;
    void onSettled(task);
  }, [task, taskActive, onSettled]);

  const handleCopy = async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey(null), 1500);
    } catch {
      // 剪贴板不可用时忽略
    }
  };

  const handleStart = async () => {
    const trimmedEmail = email.trim();
    const validation = validateGuidedSignupInput({ email: trimmedEmail, password });
    if (validation) {
      setFormError(validation);
      return;
    }
    if (proxyBlockedNow) {
      setFormError("代理池没有健康节点，请改用本机直连或先修复代理");
      return;
    }
    setStarting(true);
    setFormError(null);
    try {
      const res = await startGuidedSignup(providerId, {
        email: trimmedEmail,
        password,
        useProxy,
      });
      setActualPassword("");
      setPasswordSaved(false);
      setOwnedTaskId(res.task.id);
      onTaskChange(res.task);
    } catch (e: any) {
      if (e instanceof GuidedSignupBusyError && e.task) {
        onTaskChange(e.task);
        onNotice({ type: "info", text: "已有一个注册任务在进行，已接上它的进度" });
      } else {
        setFormError(e?.message || "发起注册失败");
      }
    } finally {
      setStarting(false);
    }
  };

  const handleCancel = async () => {
    if (!task) return;
    setCancelling(true);
    try {
      const res = await cancelGuidedSignup(taskProvider, task.id);
      if (res.task) onTaskChange(res.task);
    } catch (e: any) {
      onNotice({ type: "error", text: `取消注册失败: ${e?.message || "未知错误"}` });
    } finally {
      setCancelling(false);
    }
  };

  const handleReset = () => {
    onTaskChange(null);
    setPassword(generateSignupPassword());
    setOwnedTaskId(null);
    setActualPassword("");
    setPasswordSaved(false);
    setShowPassword(false);
    setFormError(null);
  };

  const actualPasswordChanged = actualPassword.trim() !== "" && actualPassword !== password;
  const handleSaveActualPassword = async () => {
    if (!task?.account_id || !actualPasswordChanged) return;
    const validation = validateGuidedSignupInput({ email: task.email, password: actualPassword });
    if (validation) {
      onNotice({ type: "error", text: validation });
      return;
    }
    setSavingPassword(true);
    try {
      await executeAccountAction(taskProvider, task.account_id, "update_password", {
        password: actualPassword,
      });
      // 号池里现在是实际密码：界面展示与复制的也同步成它。
      setPassword(actualPassword);
      setActualPassword("");
      setPasswordSaved(true);
      onNotice({ type: "success", text: "已把实际设置的密码写回号池账号" });
    } catch (e: any) {
      onNotice({ type: "error", text: `写回密码失败: ${e?.message || "未知错误"}` });
    } finally {
      setSavingPassword(false);
    }
  };

  const copyButton = (key: string, text: string, label: string) => (
    <button
      type="button"
      onClick={() => void handleCopy(key, text)}
      className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer"
      aria-label={label}
      title={label}
    >
      {copiedKey === key ? <Check size={11} /> : <Copy size={11} />}
      <span>{copiedKey === key ? "已复制" : "复制"}</span>
    </button>
  );

  const renderCredentialRows = () => (
    <div className="p-3 rounded-xl border z-border space-y-2">
      <div className="flex items-center gap-2">
        <span className="w-8 shrink-0 z-text-muted">邮箱</span>
        <code className="flex-1 min-w-0 truncate px-2 py-1 rounded-lg z-muted font-mono-num">{task?.email}</code>
        {copyButton("signup-email", task?.email || "", "复制邮箱")}
      </div>
      <div className="flex items-center gap-2">
        <span className="w-8 shrink-0 z-text-muted">密码</span>
        <code className="flex-1 min-w-0 truncate px-2 py-1 rounded-lg z-muted font-mono-num">
          {passwordOwned ? (showPassword ? password : "•".repeat(12)) : "本页未发起，密码未在此显示"}
        </code>
        {passwordOwned && (
          <>
            <button
              type="button"
              onClick={() => setShowPassword((value) => !value)}
              className="p-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer"
              aria-label={showPassword ? "隐藏密码" : "显示密码"}
            >
              {showPassword ? <EyeOff size={12} /> : <Eye size={12} />}
            </button>
            {copyButton("signup-password", password, "复制密码")}
          </>
        )}
      </div>
    </div>
  );

  const renderForm = () => (
    <>
      <div className="p-3.5 rounded-xl border border-blue-500/25 bg-blue-500/8 space-y-1.5">
        <div className="font-semibold text-blue-700 dark:text-blue-300 flex items-center gap-1.5">
          <ShieldCheck size={13} />
          <span>程序只负责打开注册页和预填邮箱</span>
        </div>
        <p className="z-text-muted leading-relaxed">
          点击「开始注册」后会弹出一个可见的 Chrome 窗口并进入 x.ai 官方注册页。程序只会选中「使用邮箱注册」并把邮箱填进输入框；人机验证、邮箱验证码以及之后的每一步（包括点击「注册」提交）都由你本人在浏览器里完成，程序不会代过任何验证。
        </p>
      </div>

      <div className="space-y-1.5">
        <label className="font-medium z-text-sec block" htmlFor="pool-signup-email">
          你本人的邮箱
        </label>
        <div className="relative">
          <Mail size={13} className="absolute left-2.5 top-2 z-text-muted pointer-events-none" />
          <input
            id="pool-signup-email"
            type="email"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            placeholder="you@example.com"
            autoComplete="off"
            spellCheck={false}
            className="pl-8 pr-3 py-1.5 rounded-xl p-input w-full text-xs focus:outline-none"
          />
        </div>
        <p className="z-text-muted leading-relaxed">
          请使用你自己能正常收信的邮箱：验证码只会发到这里，程序不会读取任何邮箱。
        </p>
        {existingAccount && (
          <div className="rounded-lg border border-blue-500/25 bg-blue-500/8 px-2.5 py-1.5 text-blue-700 dark:text-blue-300">
            这个邮箱已在号池中（{existingAccount.id}）：完成后会更新该账号的密码与 Cookie，不会重复新建。
          </div>
        )}
      </div>

      <div className="space-y-1.5">
        <label className="font-medium z-text-sec block" htmlFor="pool-signup-password">
          登录密码
        </label>
        <div className="flex items-center gap-1.5">
          <div className="relative flex-1 min-w-0">
            <input
              id="pool-signup-password"
              type={showPassword ? "text" : "password"}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoComplete="new-password"
              spellCheck={false}
              className="pr-9 pl-3 py-1.5 rounded-xl p-input w-full font-mono-num text-xs focus:outline-none"
            />
            <button
              type="button"
              onClick={() => setShowPassword((value) => !value)}
              className="absolute right-1.5 top-1/2 -translate-y-1/2 p-1 rounded-lg z-ghost-btn cursor-pointer"
              aria-label={showPassword ? "隐藏密码" : "显示密码"}
            >
              {showPassword ? <EyeOff size={12} /> : <Eye size={12} />}
            </button>
          </div>
          {copyButton("signup-password", password, "复制密码")}
          <button
            type="button"
            onClick={() => setPassword(generateSignupPassword())}
            className="p-1.5 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer"
            title="重新生成密码"
            aria-label="重新生成密码"
          >
            <RefreshCw size={12} />
          </button>
        </div>
        <p className="z-text-muted leading-relaxed">
          已自动生成，可直接复制使用，也可以改填成你自己的密码。注册页若要求设置密码，请使用这里的密码；密码会随账号一起存入号池，供日后重登使用。
        </p>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border z-border px-3 py-2 text-[11px]">
        <div className="space-y-0.5">
          <div className="font-medium z-text-sec">浏览器出口</div>
          <div className="z-text-muted">与本渠道「运维 ▾」登录代理选项保持同步</div>
        </div>
        {onChangeUseProxy ? (
          <div
            role="group"
            aria-label="浏览器出口切换"
            className="inline-flex rounded-lg border z-border p-0.5 z-surface"
          >
            <button
              type="button"
              disabled={starting}
              aria-pressed={!useProxy}
              onClick={() => onChangeUseProxy(false)}
              className={`px-2.5 py-1 rounded-md font-medium transition-colors cursor-pointer disabled:opacity-50 ${
                !useProxy ? "p-chip-active" : "z-text-sec hover:z-text"
              }`}
            >
              本机直连
            </button>
            <button
              type="button"
              disabled={starting}
              aria-pressed={useProxy}
              onClick={() => onChangeUseProxy(true)}
              className={`px-2.5 py-1 rounded-md font-medium transition-colors cursor-pointer disabled:opacity-50 ${
                useProxy ? "p-chip-active" : "z-text-sec hover:z-text"
              }`}
            >
              号池代理
            </button>
          </div>
        ) : (
          <span className="px-2 py-0.5 rounded-lg border z-border font-medium">
            {useProxy ? "号池代理" : "本机直连"}
          </span>
        )}
      </div>
      {proxyBlockedNow && (
        <div
          className="rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-amber-700 dark:text-amber-300"
          role="alert"
        >
          代理池没有健康节点，无法通过号池代理打开注册页。请直接切换为「本机直连」，或前往代理页修复节点。
        </div>
      )}
      {formError && (
        <div
          className="rounded-lg border border-red-500/35 bg-red-500/10 px-3 py-2 text-red-600 dark:text-red-300"
          role="alert"
        >
          {formError}
        </div>
      )}

      <div className="flex items-center justify-end gap-2 pt-1">
        <button
          type="button"
          disabled={starting}
          onClick={onClose}
          className="px-4 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
        >
          取消
        </button>
        <button
          type="button"
          disabled={starting || proxyBlockedNow}
          onClick={() => void handleStart()}
          className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer disabled:opacity-50"
        >
          {starting ? <Loader2 size={13} className="animate-spin" /> : <UserPlus size={13} />}
          <span>{starting ? "正在启动浏览器..." : "开始注册"}</span>
        </button>
      </div>
    </>
  );

  // 只有过了宽限期仍未预填才提示本人手动输入（页面刚加载的几秒内预填还会发生）。
  const prefillNeedsAttention = steps.some(
    (step) => step.key === GUIDED_SIGNUP_PHASES.prefillEmail && step.state === "attention"
  );

  const renderProgress = () => (
    <>
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="text-sm font-semibold break-all">{task?.email}</div>
          <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px]">
            <span className="px-2 py-0.5 rounded-full border z-pill-info font-medium">
              {cancellingNow ? "正在取消…" : task?.phase_label || "进行中"}
            </span>
            <span className="z-text-muted">
              {task?.proxy_mode === "direct" ? "本机直连" : "号池代理"} · 最长等待{" "}
              {Math.max(1, Math.round((task?.timeout_seconds ?? 0) / 60))} 分钟
            </span>
          </div>
        </div>
        {!cancellingNow && countdown && (
          <span className="inline-flex items-center gap-1 font-mono-num z-text-sec shrink-0">
            <Clock size={12} />
            <span>剩余 {countdown}</span>
          </span>
        )}
      </div>

      <ol className="space-y-2.5">
        {steps.map((step) => (
          <SignupStepItem key={step.key} step={step} />
        ))}
      </ol>

      {!cancellingNow && prefillNeedsAttention && (
        <div
          className="rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-amber-700 dark:text-amber-300"
          role="status"
        >
          未能自动预填邮箱：请点「使用邮箱注册」后手动输入{" "}
          <code className="px-1 rounded z-muted">{task?.email}</code>。
        </div>
      )}

      {renderCredentialRows()}

      {!cancellingNow && (
        <div className="p-3.5 rounded-xl border border-blue-500/25 bg-blue-500/8 space-y-2">
          <div className="font-semibold text-blue-700 dark:text-blue-300 flex items-center gap-1.5">
            <MonitorPlay size={13} />
            <span>需要你本人完成</span>
          </div>
          <ul className="list-disc space-y-1 pl-4 z-text-sec leading-relaxed">
            {HUMAN_CHECKLIST.map((item) => (
              <li key={item}>{item}</li>
            ))}
          </ul>
        </div>
      )}

      <div className="flex items-center justify-end gap-2 pt-1">
        <button
          type="button"
          disabled={cancelling}
          onClick={onClose}
          className="px-4 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
          title="关闭后注册任务与浏览器窗口都会保留，可随时点「注册账号」查看进度"
        >
          关闭（后台继续）
        </button>
        <button
          type="button"
          disabled={cancelling || cancellingNow}
          onClick={() => void handleCancel()}
          className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl border border-red-500/30 bg-red-500/8 text-red-600 dark:text-red-400 hover:bg-red-500/15 font-medium cursor-pointer disabled:opacity-50"
        >
          {cancelling || cancellingNow ? <Loader2 size={12} className="animate-spin" /> : <X size={12} />}
          <span>{cancellingNow ? "正在关闭浏览器..." : "取消注册"}</span>
        </button>
      </div>
    </>
  );

  const renderResult = () => {
    if (task?.status === "completed") {
      const probe = task.probe;
      return (
        <>
          {renderCredentialRows()}
          <div className="p-3.5 rounded-xl border border-emerald-500/30 bg-emerald-500/8 space-y-2">
            <div className="flex items-center gap-1.5 font-semibold text-emerald-700 dark:text-emerald-300">
              <CircleCheck size={14} />
              <span>注册完成，账号已入池</span>
            </div>
            <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">
              <dt className="z-text-muted">账号</dt>
              <dd className="font-mono-num break-all">{task.account_id || "—"}</dd>
              <dt className="z-text-muted">邮箱</dt>
              <dd className="break-all">{task.email}</dd>
              <dt className="z-text-muted">状态</dt>
              <dd>
                {ACCOUNT_STATUS_LABELS[task.account_status || ""] || task.account_status || "—"}
                {task.probe ? ` · 测活${probe?.ok ? "通过" : "未通过"}${probe?.message ? `：${probe.message}` : ""}` : ""}
              </dd>
            </dl>
          </div>
          {probe && !probe.ok && (
            <div
              className="rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-amber-700 dark:text-amber-300"
              role="status"
            >
              {probe.status === "id_conflict"
                ? "账号已入池，但没有自动测活：号池里另一个账号与本账号的 ID 相同（邮箱 @ 前部分一致），按 ID 测活会作用到那个账号上。"
                : "账号已保留在号池，状态由测活结果决定；可以稍后在号池表格里重新测活。"}
            </div>
          )}

          <div className="space-y-1.5">
            <label className="font-medium z-text-sec block" htmlFor="pool-signup-actual-password">
              在注册页实际设置的密码
            </label>
            <div className="flex items-center gap-1.5">
              <input
                id="pool-signup-actual-password"
                type="password"
                value={actualPassword}
                onChange={(e) => {
                  setActualPassword(e.target.value);
                  setPasswordSaved(false);
                }}
                autoComplete="off"
                spellCheck={false}
                placeholder={passwordOwned ? "与上面显示的一致就不用填" : "此任务不是在本页发起的，无法核对原密码"}
                className="flex-1 min-w-0 px-3 py-1.5 rounded-xl p-input font-mono-num text-xs focus:outline-none disabled:opacity-55"
                disabled={!passwordOwned}
              />
              <button
                type="button"
                disabled={!passwordOwned || !actualPasswordChanged || savingPassword}
                onClick={() => void handleSaveActualPassword()}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
              >
                {savingPassword ? <Loader2 size={12} className="animate-spin" /> : passwordSaved ? <Check size={12} /> : null}
                <span>{passwordSaved ? "已写回" : "写回号池"}</span>
              </button>
            </div>
            <p className="z-text-muted leading-relaxed">
              {passwordOwned
                ? "如果你在浏览器里用的是另一个密码，把它填在这里并写回，日后的有头重登才会用对密码。"
                : "这次注册不是在本页发起的，这里看不到当时提交的密码；需要的话请到号池里核对。"}
            </p>
          </div>
        </>
      );
    }

    const failed = task?.status === "failed";
    return (
      <div
        className={`p-3.5 rounded-xl border space-y-1.5 ${
          failed ? "border-red-500/30 bg-red-500/8" : "z-border bg-black/5 dark:bg-white/5"
        }`}
        role="status"
      >
        <div
          className={`flex items-center gap-1.5 font-semibold ${
            failed ? "text-red-600 dark:text-red-300" : "z-text-sec"
          }`}
        >
          {failed ? <CircleX size={14} /> : <Ban size={14} />}
          <span>{failed ? "注册失败" : "已取消注册"}</span>
        </div>
        {task?.error && <p className="break-words leading-relaxed">原因：{task.error}</p>}
        <p className="z-text-muted leading-relaxed">
          {task?.browser_closed ? "浏览器已关闭，" : ""}没有向号池写入任何账号。
          {failed ? "你可以修正问题后再试一次。" : "需要的话可以重新发起。"}
        </p>
      </div>
    );
  };

  if (!open) return null;

  return (
    <div
      className="fixed inset-0 z-50 bg-black/55 backdrop-blur-xs flex items-center justify-center p-4"
      onClick={() => !starting && onClose()}
    >
      <div
        className="p-surface z-text rounded-2xl max-w-xl w-full max-h-[90vh] overflow-y-auto p-5 shadow-2xl space-y-4 text-xs"
        role="dialog"
        aria-modal="true"
        aria-label="注册账号"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-start justify-between gap-3 pb-3 border-b z-border">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold">注册 {providerName} 账号</h3>
            <p className="z-text-muted mt-0.5">人工在环的引导式注册 · 一次一个账号，由你本人发起</p>
          </div>
          <button
            type="button"
            disabled={starting}
            onClick={onClose}
            className="p-1.5 rounded-lg border z-border z-ghost-btn cursor-pointer disabled:opacity-50"
            aria-label="关闭注册弹窗"
          >
            <X size={14} />
          </button>
        </div>

        {!task ? renderForm() : taskActive ? renderProgress() : renderResult()}

        {taskSettled && (
          <div className="flex items-center justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={onClose}
              className="px-4 py-1.5 rounded-xl border z-border z-surface z-ghost-btn font-medium cursor-pointer"
            >
              关闭
            </button>
            <button
              type="button"
              onClick={handleReset}
              className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl z-primary-btn font-medium cursor-pointer"
            >
              <UserPlus size={13} />
              <span>再注册一个</span>
            </button>
          </div>
        )}
      </div>
    </div>
  );
};

export default PoolSignupModal;
