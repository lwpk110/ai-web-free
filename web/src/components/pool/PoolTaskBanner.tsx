import React, { useState } from "react";
import {
  AlertCircle,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Copy,
  KeyRound,
  Loader2,
  RefreshCw,
  ShieldCheck,
  X,
} from "lucide-react";
import type {
  AccountLoginHelperResponse,
  BulkActionTask,
  KamiLoginTask,
  KamiWorkerStats,
  ProbeTask,
} from "../../api/client";
import { formatElapsedSeconds } from "../ui";

export interface PoolTaskBannerProps {
  activeProvider: string;
  loginTask: KamiLoginTask | null;
  probeTask: ProbeTask | null;
  bulkTask: BulkActionTask | null;
  workerStats: KamiWorkerStats | null;
  nowMs: number;
  cancellingQueue: boolean;
  cancellingRenewQueue: boolean;
  cancellingBulkQueue: boolean;
  grokLoginHelper?: (AccountLoginHelperResponse & { fetchedAtMs: number }) | null;
  loadingGrokLoginHelper?: boolean;
  grokLoginHelperError?: string | null;
  grokHelperRemainingSeconds?: number;
  copiedId?: string | null;
  onRefreshGrokLoginHelper?: (accountId: string) => void;
  onCopyHelperText?: (key: string, text: string) => void;
  onCancelRemainingLogin: () => void;
  onCancelRenewQueue: () => void;
  onCancelRemainingBulk: () => void;
  onDismissTask: (kind: "login" | "probe" | "bulk", taskId?: string) => void;
}

export const PoolTaskBanner: React.FC<PoolTaskBannerProps> = ({
  activeProvider,
  loginTask,
  probeTask,
  bulkTask,
  workerStats,
  nowMs,
  cancellingQueue,
  cancellingRenewQueue,
  cancellingBulkQueue,
  grokLoginHelper,
  loadingGrokLoginHelper,
  grokLoginHelperError,
  grokHelperRemainingSeconds = 0,
  copiedId,
  onRefreshGrokLoginHelper,
  onCopyHelperText,
  onCancelRemainingLogin,
  onCancelRenewQueue,
  onCancelRemainingBulk,
  onDismissTask,
}) => {
  const [expanded, setExpanded] = useState(false);

  const visibleLogin = loginTask && !loginTask.dismissed ? loginTask : null;
  const visibleProbe = probeTask && !probeTask.dismissed ? probeTask : null;
  const visibleBulk = bulkTask && !bulkTask.dismissed ? bulkTask : null;
  const visibleWorker =
    workerStats && (workerStats.running || workerStats.queue_length > 0)
      ? workerStats
      : null;

  if (!visibleLogin && !visibleProbe && !visibleBulk && !visibleWorker) {
    return null;
  }

  const loginActive = Boolean(
    visibleLogin && (visibleLogin.status === "queued" || visibleLogin.status === "running")
  );
  const probeActive = Boolean(visibleProbe && visibleProbe.status === "running");
  const bulkActive = Boolean(visibleBulk && visibleBulk.status === "running");
  const anyRunning = Boolean(loginActive || probeActive || bulkActive || visibleWorker);
  const anyFailed = Boolean(
    (visibleLogin && visibleLogin.failed > 0) ||
      (visibleProbe && visibleProbe.failed > 0) ||
      (visibleBulk && visibleBulk.failed > 0)
  );

  // Build concise single-line summary parts
  const summaryParts: string[] = [];
  if (visibleLogin) {
    summaryParts.push(
      loginActive
        ? `重登 ${visibleLogin.completed}/${visibleLogin.total}${
            (visibleLogin.queued_account_ids?.length ?? 0) > 0
              ? ` (${visibleLogin.queued_account_ids!.length} 排队)`
              : ""
          }`
        : `重登已完成 ${visibleLogin.success}/${visibleLogin.total}`
    );
  }
  if (visibleProbe) {
    summaryParts.push(
      probeActive
        ? `测活 ${visibleProbe.probed}/${visibleProbe.total}`
        : `测活已完成 ${visibleProbe.passed}/${visibleProbe.total}`
    );
  }
  if (visibleBulk) {
    const lbl = visibleBulk.action_label || visibleBulk.action || "批量操作";
    summaryParts.push(
      bulkActive
        ? `${lbl} ${visibleBulk.completed}/${visibleBulk.total}`
        : `${lbl}已完成 ${visibleBulk.success}/${visibleBulk.total}`
    );
  }
  if (visibleWorker) {
    summaryParts.push(
      `自动续期队列 ${visibleWorker.queue_length} 排队${
        visibleWorker.running && visibleWorker.running_email
          ? ` (${visibleWorker.running_email})`
          : ""
      }`
    );
  }

  // Primary progress ratio for compact collapsed progress bar
  let progressVal = 0;
  let progressMax = 1;
  if (loginActive && visibleLogin) {
    progressVal = visibleLogin.completed;
    progressMax = Math.max(visibleLogin.total, 1);
  } else if (probeActive && visibleProbe) {
    progressVal = visibleProbe.probed;
    progressMax = Math.max(visibleProbe.total, 1);
  } else if (bulkActive && visibleBulk) {
    progressVal = visibleBulk.completed;
    progressMax = Math.max(visibleBulk.total, 1);
  } else if (visibleLogin) {
    progressVal = visibleLogin.completed;
    progressMax = Math.max(visibleLogin.total, 1);
  } else if (visibleProbe) {
    progressVal = visibleProbe.probed;
    progressMax = Math.max(visibleProbe.total, 1);
  } else if (visibleBulk) {
    progressVal = visibleBulk.completed;
    progressMax = Math.max(visibleBulk.total, 1);
  }

  const progressPct = Math.min(100, Math.round((progressVal / progressMax) * 100));

  return (
    <div
      className="rounded-xl px-3.5 py-2.5 text-xs border transition-colors"
      style={{
        background: anyRunning
          ? "var(--pill-info-bg)"
          : anyFailed
            ? "var(--pill-warn-bg)"
            : "var(--pill-success-bg)",
        borderColor: anyRunning
          ? "var(--pill-info-border)"
          : anyFailed
            ? "var(--pill-warn-border)"
            : "var(--pill-success-border)",
      }}
      role="status"
      aria-live="polite"
    >
      {/* Collapsed Top Row */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0 flex-1">
          {anyRunning ? (
            <Loader2
              size={14}
              className="animate-spin shrink-0"
              style={{ color: "var(--pill-info-text)" }}
            />
          ) : anyFailed ? (
            <AlertCircle
              size={14}
              className="shrink-0"
              style={{ color: "var(--pill-warn-text)" }}
            />
          ) : (
            <CheckCircle2
              size={14}
              className="shrink-0"
              style={{ color: "var(--pill-success-text)" }}
            />
          )}
          <span className="font-semibold shrink-0">
            {anyRunning ? "后台任务运行中：" : "后台任务战报："}
          </span>
          <span className="font-mono-num truncate z-text">
            {summaryParts.join(" · ")}
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-1.5 shrink-0">
          {loginActive &&
            visibleLogin &&
            (visibleLogin.queued_account_ids?.length ?? 0) > 0 && (
              <button
                type="button"
                disabled={cancellingQueue}
                onClick={onCancelRemainingLogin}
                className="px-2 py-0.5 rounded-lg border z-border z-surface hover:underline cursor-pointer disabled:opacity-50 font-medium"
                style={{ color: "var(--pill-danger-text)" }}
              >
                {cancellingQueue
                  ? "取消中..."
                  : `取消重登排队 (${visibleLogin.queued_account_ids!.length})`}
              </button>
            )}
          {visibleWorker && visibleWorker.queue_length > 0 && (
            <button
              type="button"
              disabled={cancellingRenewQueue}
              onClick={onCancelRenewQueue}
              className="px-2 py-0.5 rounded-lg border z-border z-surface hover:underline cursor-pointer disabled:opacity-50 font-medium"
              style={{ color: "var(--pill-danger-text)" }}
            >
              {cancellingRenewQueue
                ? "取消中..."
                : `取消续期排队 (${visibleWorker.queue_length})`}
            </button>
          )}
          {bulkActive &&
            visibleBulk &&
            (visibleBulk.queued_account_ids?.length ?? 0) > 0 && (
              <button
                type="button"
                disabled={cancellingBulkQueue}
                onClick={onCancelRemainingBulk}
                className="px-2 py-0.5 rounded-lg border z-border z-surface hover:underline cursor-pointer disabled:opacity-50 font-medium"
                style={{ color: "var(--pill-danger-text)" }}
              >
                {cancellingBulkQueue
                  ? "取消中..."
                  : `取消批量排队 (${visibleBulk.queued_account_ids!.length})`}
              </button>
            )}

          <button
            type="button"
            onClick={() => setExpanded((v) => !v)}
            className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer"
          >
            <span>{expanded ? "收起明细" : "展开明细"}</span>
            {expanded ? <ChevronUp size={12} /> : <ChevronDown size={12} />}
          </button>

          {!anyRunning && (
            <button
              type="button"
              onClick={() => {
                if (visibleLogin) onDismissTask("login", visibleLogin.id);
                if (visibleProbe) onDismissTask("probe", visibleProbe.id);
                if (visibleBulk) onDismissTask("bulk", visibleBulk.id);
              }}
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer"
              aria-label="关闭全部战报"
            >
              <X size={12} />
              <span>关闭</span>
            </button>
          )}
        </div>
      </div>

      {/* Compact progress bar when a counted task exists */}
      {(visibleLogin || visibleProbe || visibleBulk) && (
        <div className="mt-2 h-1 w-full rounded-full overflow-hidden bg-black/10 dark:bg-white/10">
          <div
            className="h-full rounded-full transition-all duration-300"
            style={{
              width: `${progressPct}%`,
              background: anyRunning ? "#38bdf8" : anyFailed ? "#f59e0b" : "#10b981",
            }}
          />
        </div>
      )}

      {/* Grok Native Chrome Login Credential Helper (PR #43) */}
      {activeProvider === "grok" &&
        loginActive &&
        visibleLogin?.current_account_id && (
          <div className="mt-2.5 rounded-lg border border-blue-500/25 bg-blue-500/8 px-3 py-2 space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-[11px] text-blue-800 dark:text-blue-200 leading-relaxed">
                原生 Chrome 窗口已打开，请在浏览器完成{" "}
                <code className="px-1 py-0.5 rounded z-muted font-mono">
                  accounts.x.ai
                </code>{" "}
                登录与验证；进入{" "}
                <code className="px-1 py-0.5 rounded z-muted font-mono">
                  grok.com
                </code>{" "}
                后自动提取 SSO Cookie。
              </span>
              {onRefreshGrokLoginHelper && (
                <button
                  type="button"
                  disabled={loadingGrokLoginHelper}
                  onClick={() =>
                    onRefreshGrokLoginHelper(visibleLogin.current_account_id!)
                  }
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-surface z-ghost-btn text-[11px] cursor-pointer disabled:opacity-50 shrink-0"
                  title="刷新当前账号的 6 位 TOTP 动态码"
                >
                  <RefreshCw
                    size={11}
                    className={loadingGrokLoginHelper ? "animate-spin" : ""}
                  />
                  <span>刷新辅助信息</span>
                </button>
              )}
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
              ) : grokLoginHelper && onCopyHelperText ? (
                <>
                  {grokLoginHelper.email && (
                    <button
                      type="button"
                      onClick={() =>
                        onCopyHelperText("grok_helper_email", grokLoginHelper.email)
                      }
                      className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn text-[11px] font-medium cursor-pointer"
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
                        onCopyHelperText(
                          "grok_helper_password",
                          grokLoginHelper.password || ""
                        )
                      }
                      className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn text-[11px] font-medium cursor-pointer"
                    >
                      {copiedId === "grok_helper_password" ? (
                        <Check size={11} className="text-emerald-600" />
                      ) : (
                        <KeyRound size={11} />
                      )}
                      <span>
                        {copiedId === "grok_helper_password"
                          ? "已复制密码"
                          : "复制密码"}
                      </span>
                    </button>
                  )}
                  {grokLoginHelper.totp_code && (
                    <button
                      type="button"
                      onClick={() =>
                        onCopyHelperText(
                          "grok_helper_totp",
                          grokLoginHelper.totp_code || ""
                        )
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

      {/* Expanded Details Section */}
      {expanded && (
        <div className="mt-3 pt-3 border-t z-border space-y-3">
          {/* Login Task Details */}
          {visibleLogin && (
            <div className="p-card rounded-xl p-3 space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2 min-w-0">
                  <span className="font-semibold">
                    {loginActive
                      ? `卡密 / SSO 重登任务 (${visibleLogin.completed}/${visibleLogin.total})`
                      : `重登任务已完成 (${visibleLogin.total} 个账号)`}
                  </span>
                  {loginActive && (
                    <span className="font-mono-num z-text-sec truncate">
                      {visibleLogin.current_email
                        ? `${visibleLogin.current_email} · ${
                            visibleLogin.current_phase_label ||
                            visibleLogin.current_phase ||
                            "执行中"
                          }${
                            formatElapsedSeconds(visibleLogin.current_started_at, nowMs)
                              ? ` (${formatElapsedSeconds(visibleLogin.current_started_at, nowMs)})`
                              : ""
                          }`
                        : visibleLogin.current_phase === "cooldown_wait"
                          ? `${visibleLogin.current_phase_label || "等待账号间隔"}${
                              formatElapsedSeconds(visibleLogin.current_started_at, nowMs)
                                ? ` (${formatElapsedSeconds(visibleLogin.current_started_at, nowMs)})`
                                : ""
                            }`
                          : "准备队列中"}
                    </span>
                  )}
                </div>
                <div className="flex items-center gap-2 font-mono-num z-text-muted">
                  <span>
                    {visibleLogin.success} 成功 · {visibleLogin.failed} 失败
                    {visibleLogin.cancelled ? ` · ${visibleLogin.cancelled} 取消` : ""}
                  </span>
                  {!loginActive && (
                    <button
                      type="button"
                      onClick={() => onDismissTask("login", visibleLogin.id)}
                      className="px-1.5 py-0.5 rounded border z-border z-ghost-btn cursor-pointer"
                    >
                      关闭战报
                    </button>
                  )}
                </div>
              </div>
              {(visibleLogin.results?.length ?? 0) > 0 && (
                <div className="max-h-40 overflow-y-auto space-y-1 pt-1 border-t z-border">
                  {visibleLogin.results.map((item, idx) => (
                    <div
                      key={`${item.account_id}-${idx}`}
                      className="flex flex-wrap items-center justify-between gap-2 py-1 px-2 rounded-lg"
                      style={{ background: "var(--bg-input)" }}
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        <span
                          className={`px-1.5 py-0.25 rounded-full border text-[10.5px] font-medium shrink-0 ${
                            item.ok
                              ? "z-pill-success"
                              : item.cancelled
                                ? "z-pill-warn"
                                : "z-pill-danger"
                          }`}
                        >
                          {item.ok ? "成功" : item.cancelled ? "已取消" : "失败"}
                        </span>
                        <span className="font-mono-num truncate max-w-[240px]">
                          {item.email || item.account_id}
                        </span>
                      </div>
                      {item.error && (
                        <span
                          className="font-mono-num truncate max-w-[380px]"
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

          {/* Probe Task Details */}
          {visibleProbe && (
            <div className="p-card rounded-xl p-3 space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-semibold">
                  {probeActive
                    ? `全池并发测活 (${visibleProbe.probed}/${visibleProbe.total})`
                    : `全池测活已完成 (${visibleProbe.probed}/${visibleProbe.total})`}
                </span>
                <div className="flex items-center gap-2 font-mono-num z-text-muted">
                  <span>
                    正常 {visibleProbe.passed} · 异常 {visibleProbe.failed}
                  </span>
                  {!probeActive && (
                    <button
                      type="button"
                      onClick={() => onDismissTask("probe", visibleProbe.id)}
                      className="px-1.5 py-0.5 rounded border z-border z-ghost-btn cursor-pointer"
                    >
                      关闭战报
                    </button>
                  )}
                </div>
              </div>
              {(visibleProbe.results?.length ?? 0) > 0 && (
                <div className="max-h-40 overflow-y-auto space-y-1 pt-1 border-t z-border">
                  {visibleProbe.results!.map((item, idx) => (
                    <div
                      key={`${item.id || "probe"}-${idx}`}
                      className="flex flex-wrap items-center justify-between gap-2 py-1 px-2 rounded-lg"
                      style={{ background: "var(--bg-input)" }}
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        <span
                          className={`px-1.5 py-0.25 rounded-full border text-[10.5px] font-medium shrink-0 ${
                            item.ok ? "z-pill-success" : "z-pill-danger"
                          }`}
                        >
                          {item.ok ? "正常" : "异常"}
                        </span>
                        <span className="font-mono-num truncate max-w-[240px]">
                          {item.email || item.id}
                        </span>
                      </div>
                      <span
                        className="font-mono-num truncate max-w-[380px]"
                        style={{
                          color: item.ok
                            ? "var(--text-muted)"
                            : "var(--pill-danger-text)",
                        }}
                        title={item.error || ""}
                      >
                        {item.ok ? `${item.latency_ms ?? 0}ms` : item.error || "探测失败"}
                      </span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}

          {/* Bulk Action Task Details */}
          {visibleBulk && (
            <div className="p-card rounded-xl p-3 space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2 min-w-0">
                  <span className="font-semibold">
                    {visibleBulk.action_label || visibleBulk.action || "批量操作"} (
                    {visibleBulk.completed}/{visibleBulk.total})
                  </span>
                  {bulkActive && (
                    <span className="font-mono-num z-text-sec truncate">
                      {visibleBulk.current_email || visibleBulk.current_account_id
                        ? `${visibleBulk.current_email || visibleBulk.current_account_id} · ${
                            visibleBulk.current_phase_label || "执行中"
                          }${
                            formatElapsedSeconds(visibleBulk.current_started_at, nowMs)
                              ? ` (${formatElapsedSeconds(visibleBulk.current_started_at, nowMs)})`
                              : ""
                          }`
                        : "正在分派队列..."}
                    </span>
                  )}
                </div>
                <div className="flex items-center gap-2 font-mono-num z-text-muted">
                  <span>
                    {visibleBulk.success} 成功 · {visibleBulk.failed} 失败
                    {visibleBulk.cancelled ? ` · ${visibleBulk.cancelled} 取消` : ""}
                  </span>
                  {!bulkActive && (
                    <button
                      type="button"
                      onClick={() => onDismissTask("bulk", visibleBulk.id)}
                      className="px-1.5 py-0.5 rounded border z-border z-ghost-btn cursor-pointer"
                    >
                      关闭战报
                    </button>
                  )}
                </div>
              </div>
              {(visibleBulk.results?.length ?? 0) > 0 && (
                <div className="max-h-40 overflow-y-auto space-y-1 pt-1 border-t z-border">
                  {visibleBulk.results.map((item, idx) => (
                    <div
                      key={`${item.id || "bulk"}-${idx}`}
                      className="flex flex-wrap items-center justify-between gap-2 py-1 px-2 rounded-lg"
                      style={{ background: "var(--bg-input)" }}
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        <span
                          className={`px-1.5 py-0.25 rounded-full border text-[10.5px] font-medium shrink-0 ${
                            item.ok ? "z-pill-success" : "z-pill-danger"
                          }`}
                        >
                          {item.ok ? "成功" : "失败"}
                        </span>
                        <span className="font-mono-num truncate max-w-[240px]">
                          {item.email || item.id}
                        </span>
                      </div>
                      {(item.message || item.error) && (
                        <span
                          className="font-mono-num truncate max-w-[380px]"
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

          {/* Auto Renewal Serial Worker Details */}
          {visibleWorker && (
            <div className="p-card rounded-xl p-3 flex flex-wrap items-center justify-between gap-2">
              <div className="space-y-0.5">
                <div className="font-semibold">
                  卡密自动续期队列（{visibleWorker.queue_length} 排队）
                </div>
                <div className="z-text-muted font-mono-num">
                  {visibleWorker.running && visibleWorker.running_email
                    ? `当前处理：${visibleWorker.running_email}${
                        visibleWorker.running_phase_label
                          ? ` · ${visibleWorker.running_phase_label}`
                          : ""
                      }`
                    : "等待串行调度"}
                  {" · "}累计成功 {visibleWorker.total_succeeded} / 失败{" "}
                  {visibleWorker.total_failed}
                </div>
              </div>
              {visibleWorker.queue_length > 0 && (
                <button
                  type="button"
                  disabled={cancellingRenewQueue}
                  onClick={onCancelRenewQueue}
                  className="px-2.5 py-1 rounded-lg border z-border z-ghost-btn font-medium cursor-pointer disabled:opacity-50"
                  style={{ color: "var(--pill-danger-text)" }}
                >
                  {cancellingRenewQueue ? "取消中..." : "取消自动续期排队"}
                </button>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
};
