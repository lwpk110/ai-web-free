import { useState } from "react";
import { ChevronDown, Route } from "lucide-react";
import { strategies } from "../../lib/chat/modelPreferences";
import { tasks, outcomes, type RouteRecord } from "../../lib/chat/smartRouting";

const sources = {
  override: "本次指定", session: "会话设置", agent: "Agent 默认", global: "全局默认",
  classifier: "分类器", intent: "指定意图",
};

export function ChatRouteDetails({ record }: { record: RouteRecord }) {
  const [open, setOpen] = useState(false);
  // 导入的会话可能来自其他客户端。跳过不完整的记录，旧消息仍能阅读。
  if (!Array.isArray(record.attempts) || !record.attempts.length || record.attempts.length > 3 ||
    !Object.hasOwn(tasks, record.task) || !Object.hasOwn(sources, record.source) ||
    (record.strategy !== "fixed" && !Object.hasOwn(strategies, record.strategy)) ||
    typeof record.reason !== "string" || !Number.isInteger(record.candidates) ||
    record.attempts.some(a => !a || typeof a.model !== "string" || !Object.hasOwn(outcomes, a.outcome) ||
      !Number.isFinite(a.elapsedMs) || (a.firstMs != null && !Number.isFinite(a.firstMs)))) return null;
  const fixed = record.strategy === "fixed";
  const strategy = record.strategy === "fixed" ? "固定模型" : strategies[record.strategy];
  return (
    <div className="text-[12px] leading-relaxed text-[var(--chat-dim)]">
      <button type="button" aria-expanded={open} onClick={() => setOpen(v => !v)}
        className="inline-flex min-h-7 items-center gap-1.5 rounded-md hover:text-[var(--chat-accent)]">
        <Route size={14} /> 路由详情
        {record.attempts.length > 1 && <span className="text-[var(--chat-accent)]">· 已切换 {record.attempts.length - 1} 次</span>}
        <ChevronDown size={13} className={open ? "rotate-180" : ""} />
      </button>
      {open && <div className="mt-1 max-w-[36rem] space-y-2 rounded-xl border border-[var(--chat-line)] bg-[var(--chat-side)] p-3">
        <p className="font-medium text-[var(--chat-ink)]">
          {sources[record.source]} · {strategy} · {tasks[record.task]}{!fixed && ` · ${record.candidates} 个候选`}
        </p>
        <p className="break-words">{record.reason}</p>
        <ol className="space-y-2 border-y border-[var(--chat-line)] py-2">
          {record.attempts.map((a, i) => <li key={i}>
            <div className="flex flex-wrap items-baseline gap-x-2">
              <span className="break-all font-medium text-[var(--chat-ink)]">{i + 1}. 请求 {a.model}</span>
              <span className="ml-auto">{outcomes[a.outcome]}</span>
              {a.firstMs != null && <span>首字 {a.firstMs} ms</span>}
              <span>用时 {a.elapsedMs} ms</span>
            </div>
            {typeof a.requestId === "string" && <div className="break-all text-[11px]">诊断 ID · {a.requestId}</div>}
          </li>)}
        </ol>
        <p className="break-all">响应报告 · {typeof record.reported === "string" ? record.reported : "未提供型号"}</p>
      </div>}
    </div>
  );
}
