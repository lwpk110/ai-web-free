import { AdminUnauthorizedError, ChatRequestError, streamChatCompletion } from "../../api/client.ts";
import { modelKey, type ModelPolicy, type ModelRow, type Strategy } from "./modelPreferences.ts";
import type { ChatSource } from "./selection.ts";

export const tasks = {
  general: "日常对话", code: "编程与推理", long: "长文", image: "视觉", tools: "工具",
  creative: "创作", research: "研究",
} as const;
type Task = keyof typeof tasks;

export const outcomes = {
  running: "等待响应", done: "完成", canceled: "已取消", interrupted: "输出中断",
  timeout: "首字超时", limit: "请求受限", busy: "暂不可用", permission: "权限不足",
  context: "超出上下文", capability: "能力不符", failed: "请求失败",
} as const;
type Outcome = keyof typeof outcomes;

export type RouteAttempt = {
  model: string;
  requestId?: string;
  firstMs?: number;
  elapsedMs: number;
  outcome: Outcome;
};
export type RouteRecord = {
  task: Task;
  strategy: Strategy | "fixed";
  source: ChatSource;
  reason: string;
  candidates: number;
  attempts: RouteAttempt[];
  reported?: string;
};

export function taskFor(text: string, images: boolean, tools: boolean, historyLength: number): Task {
  if (images) return "image";
  if (tools) return "tools";
  if (/深度研究|调研|研究报告|deep research/i.test(text)) return "research";
  if (text.length > 6000 || historyLength > 24000 || /长文|整篇|全文总结|长篇/.test(text)) return "long";
  if (/代码|算法|编程|调试|推导|证明|推理|重构|```|\b(?:debug|sql|typescript|python|javascript|rust|golang|code)\b/i.test(text)) return "code";
  if (/文案|剧本|分镜|创作|润色|小说|提示词|配音稿|prompt/i.test(text)) return "creative";
  return "general";
}

// 当前 ChatSession 独有，切换工作空间时销毁。只使用当前分支携带的消息 ID，
// 不把导入的历史元数据当作可信性能指标，也不保存任何用户输入。
type Sample = { scope: string; task: Task; strategy: Strategy; attempts: RouteAttempt[] };
export class BranchSamples {
  private readonly data = new Map<string, Sample>();
  save(id: string | undefined, scope: string, record: RouteRecord) {
    if (!id || record.strategy === "fixed") return;
    this.data.set(id, { scope, task: record.task, strategy: record.strategy, attempts: record.attempts });
    if (this.data.size > 128) this.data.delete(this.data.keys().next().value!);
  }
  recent(scope: string, messages: readonly { id: string }[]) {
    const matches: Sample[] = [];
    for (let i = messages.length - 1; i >= 0 && matches.length < 24; i--) {
      const item = this.data.get(messages[i].id);
      if (item?.scope === scope) matches.push(item);
    }
    return matches;
  }
}

export function planModels(policy: ModelPolicy, candidates: string[], task: Task, history: Sample[]) {
  // 先按授权、能力、去歧义及偏好得到的候选排序。评分绝不增加候选。
  const { strategy, qualityModel, quotaModel } = policy.prefs;
  const rows = new Map(policy.rows.map(r => [r.id, r]));
  const pool = candidates.map(id => rows.get(id)).filter((row): row is ModelRow => !!row);
  const recent = history.filter(h => h.task === task);
  const last = recent.find(h => h.strategy === strategy)?.attempts.at(-1);
  const measurements = new Map<string, { first: number[]; failures: number }>();
  for (const { attempts } of recent) for (const a of attempts) {
    if (a.outcome === "canceled") continue;
    const stats = measurements.get(a.model) ?? { first: [], failures: 0 };
    if (a.outcome === "done" && a.firstMs !== undefined) stats.first.push(a.firstMs);
    else stats.failures++;
    measurements.set(a.model, stats);
  }
  const useQuality = strategy === "quality" || (strategy === "balanced" && (task === "code" || task === "creative"));
  const prefer = strategy === "quota" ? quotaModel : useQuality ? qualityModel : "";
  const measured = pool.filter(r => (measurements.get(r.id)?.first.length ?? 0) >= 2);
  const compareSpeed = strategy === "speed" && measured.length >= 2;
  const longest = task === "long" ? Math.max(...pool.map(r => r.capabilities.context_tokens || 0), 0) : 0;
  const ranked = pool.map(row => {
    const stats = measurements.get(row.id);
    const ok = stats?.first.length ?? 0;
    const total = ok + (stats?.failures ?? 0);
    const keep = last?.outcome === "done" && last.model === row.id;
    const reasons: string[] = [];
    let score = 0;
    if (prefer && modelKey(row) === prefer) {
      score += 60;
      reasons.push(strategy === "quota" ? "你指定的额度首选" : "你指定的质量首选");
    }
    if (longest && row.capabilities.context_tokens === longest) {
      score += 80;
      reasons.push("目录声明的较大上下文");
    }
    if (compareSpeed && stats && ok >= 2) {
      const mean = stats.first.reduce((sum, n) => sum + n, 0) / ok;
      score += 40 / (1 + mean / 1000);
      reasons.push(`同类首字均值 ${Math.round(mean)} ms（${ok} 次）`);
    }
    if (total >= 3 && stats?.failures) {
      score -= (1 - ok / total) * 50;
      reasons.push(`近期同类完成 ${ok}/${total}`);
    }
    if (keep && !compareSpeed) {
      score += 15;
      reasons.push("沿用当前分支的模型");
    }
    if (row.id === "research" && task !== "research") score -= 200;
    return { row, score, reasons };
  }).sort((a, b) => b.score - a.score);
  const primary = ranked[0];
  const reasons = primary?.reasons || [];
  if (strategy === "speed" && !compareSpeed) reasons.push("首字样本不足");
  if ((strategy === "quality" || strategy === "quota") && !pool.some(r => modelKey(r) === prefer)) {
    reasons.push("策略首选未设置或不可用");
  }
  if (!primary || primary.score === 0) reasons.push("按候选顺序");
  // 自动恢复不跨渠道，不把普通聊天升级为专用研究请求。
  const models = ranked.filter(({ row }) => row.provider === primary.row.provider &&
    (row.id === primary.row.id || (row.id !== "research" && primary.row.id !== "research"))).map(x => x.row.id);
  return { models, reason: reasons.join(" · ") || "按候选顺序" };
}

function outcomeFor(error: unknown, partial: boolean): Outcome {
  if (partial) return "interrupted";
  if (error instanceof AdminUnauthorizedError) return "permission";
  if (!(error instanceof ChatRequestError)) return "failed";
  if (error.status === 401 || error.status === 403 || error.code === "permission_unknown") return "permission";
  if (error.status === 429) return "limit";
  if (error.code === "first_token_timeout") return "timeout";
  if (error.code === "context_exceeded") return "context";
  if (["images_unsupported", "tools_unsupported", "wrong_modality", "unsupported_model", "unsupported_channel"].includes(error.code)) return "capability";
  return error.status >= 500 ? "busy" : "failed";
}

function safeToRetry(error: unknown): error is ChatRequestError {
  return error instanceof ChatRequestError && error.retryable && (
    (error.status === 429 && error.code === "model_cooldown") ||
    (error.status === 503 && error.code === "no_account") ||
    (error.status === 504 && error.code === "first_token_timeout") ||
    ([500, 502, 503, 504].includes(error.status) && error.code === "upstream_error")
  );
}

function waitForRetry(ms: number, signal: AbortSignal) {
  signal.throwIfAborted();
  return new Promise<void>((resolve, reject) => {
    const abort = () => { clearTimeout(timer); reject(signal.reason); };
    const timer = setTimeout(() => {
      signal.removeEventListener("abort", abort);
      resolve();
    }, ms);
    signal.addEventListener("abort", abort, { once: true });
  });
}

function publicId(id: string) {
  return /^[\w./-]{1,96}$/.test(id) && !/^(sk-|eyj|sso)|token/i.test(id) ? id : undefined;
}

type SendOptions = Pick<Parameters<typeof streamChatCompletion>[0], "apiKey" | "messages" | "onDelta" | "onPromptTokens"> & {
  signal: AbortSignal;
  record: RouteRecord;
  models: string[];
  allowNext?: (model: string) => boolean;
  budgetMs?: number;
};

export async function sendRoutedChat(options: SendOptions) {
  const { signal, record, messages, apiKey, budgetMs = 120000 } = options;
  const enabled = record.strategy !== "fixed" && options.models.length > 1 &&
    messages.every(m => typeof m.content === "string" && ["user", "assistant", "system"].includes(m.role));
  const models = [...new Set(options.models)].slice(0, enabled ? 3 : 1);
  const deadline = performance.now() + budgetMs;
  for (const model of models) {
    signal.throwIfAborted();
    if (record.attempts.length && options.allowNext && !options.allowNext(model)) break;
    const start = performance.now();
    const remaining = deadline - start;
    if (remaining <= 0) break;
    const attempt: RouteAttempt = { model, elapsedMs: 0, outcome: "running" };
    record.attempts.push(attempt);
    const reader = new AbortController();
    const abort = () => reader.abort();
    signal.addEventListener("abort", abort, { once: true });
    // 首字前共用总预算，正文开始后正常长输出不受影响。浏览器自己的超时不证明可安全重放。
    const timer = enabled ? setTimeout(abort, remaining) : undefined;
    try {
      const result = await streamChatCompletion({
        apiKey, model, messages, signal: reader.signal, openuiMode: false,
        mode: record.strategy === "fixed" ? "fixed" : "auto", source: record.source, singleAttempt: enabled,
        onRequestId: id => { attempt.requestId = publicId(id); },
        onModel: id => { record.reported = publicId(id); },
        onPromptTokens: options.onPromptTokens,
        onDelta: (delta, text) => {
          clearTimeout(timer);
          attempt.firstMs ??= Math.round(performance.now() - start);
          options.onDelta(delta, text);
        },
      });
      signal.throwIfAborted();
      attempt.outcome = "done";
      return result;
    } catch (error) {
      attempt.outcome = signal.aborted ? "canceled" : reader.signal.aborted ? "timeout" :
        outcomeFor(error, attempt.firstMs !== undefined);
      if (!enabled || reader.signal.aborted || attempt.firstMs !== undefined || !safeToRetry(error) ||
          record.attempts.length >= models.length) throw error;
      const wait = error.retryAfterMs;
      if (!Number.isFinite(wait) || performance.now() + wait >= deadline) throw error;
      if (wait > 0) {
        try {
          await waitForRetry(wait, signal);
        } catch (reason) {
          attempt.outcome = "canceled";
          throw reason;
        }
      }
    } finally {
      clearTimeout(timer);
      signal.removeEventListener("abort", abort);
      attempt.elapsedMs = Math.round(performance.now() - start);
    }
  }
  throw new Error("没有可用模型或已超出等待时间。");
}
