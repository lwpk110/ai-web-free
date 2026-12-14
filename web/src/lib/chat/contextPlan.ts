import type { ThreadMessage } from "@assistant-ui/react";
import type { ChatAgentSettings } from "../../api/client.ts";
import { agentHistory } from "./agents.ts";

export type ContextRules = {
  pinned: string[];
  excluded: string[];
  turns: number;
  summary?: { ids: string[]; text: string };
};
export const emptyRules: ContextRules = { pinned: [], excluded: [], turns: 0 };

export function messageText(message: ThreadMessage) {
  return message.content.flatMap(part => part.type === "text" ? [part.text] : []).join("\n");
}

export function markContext(rules: ContextRules, id: string, field: "pinned" | "excluded") {
  const next = {
    ...rules,
    pinned: rules.pinned.filter(key => key !== id),
    excluded: rules.excluded.filter(key => key !== id),
  };
  if (!rules[field].includes(id)) next[field].push(id);
  // 摘要里可能含被排除的原文，改变其来源时必须重新确认。
  if (rules.summary?.ids.includes(id)) delete next.summary;
  return next;
}

// 先应用 Agent 记忆上限，再计算本会话的窗口。固定只能越过用户设定的窗口。
export function planContext(branch: readonly ThreadMessage[], memory?: ChatAgentSettings["memory"],
  rules: ContextRules = emptyRules, composing = false) {
  const scope = agentHistory(branch, memory, composing);
  if (!rules.turns && !rules.excluded.length && !rules.pinned.length && !rules.summary) {
    return { messages: scope, summarized: false };
  }
  const current = composing || scope.at(-1)?.role !== "user" ? undefined : scope.at(-1);
  const history = current ? scope.slice(0, -1) : scope;
  const pinned = new Set(rules.pinned);
  const excluded = new Set(rules.excluded);
  const source = new Set(rules.summary?.ids);
  const summaryText = rules.summary?.text.trim() || "";
  // 不跨分支或读取超出记忆范围的摘要。重试时原问题始终是当前用户输入。
  const summarized = !!summaryText && source.size > 0 &&
    history.filter(m => source.has(m.id) && !excluded.has(m.id) && !pinned.has(m.id)).length === source.size;
  let start = 0;
  if (rules.turns) {
    let count = 0;
    for (let i = history.length - 1; i >= 0; i--) {
      if (history[i].role === "user" && ++count === rules.turns) { start = i; break; }
    }
  }
  const messages: ThreadMessage[] = [];
  let inserted = false;
  history.forEach((m, i) => {
    if (excluded.has(m.id)) return;
    if (summarized && source.has(m.id)) {
      if (!inserted) {
        // 仅向模型发送用户确认的文本，避免把摘要当作系统指令或写回原会话。
        messages.push({
          id: "summary:" + m.id, role: "user", createdAt: m.createdAt, metadata: { custom: {} }, attachments: [],
          content: [{ type: "text", text: "【用户提供的历史摘要】\n" + summaryText }],
        });
        inserted = true;
      }
    } else if (i >= start || pinned.has(m.id)) messages.push(m);
  });
  if (current) messages.push(current);
  return { messages, summarized };
}

// 摘录只在用户点击时生成，保留前后的关键句供编辑，附件和工具结果不进入摘要。
export function draftSummary(scope: readonly ThreadMessage[], rules: ContextRules) {
  const skip = new Set([...rules.pinned, ...rules.excluded]);
  const rows = scope.filter(m => !skip.has(m.id) && m.role !== "system" &&
    (m.role !== "user" || !m.attachments?.length) && m.content.every(p => p.type === "text") &&
    (m.role !== "assistant" || m.status.type === "complete") && messageText(m).trim());
  const sample = rows.length > 12 ? [...rows.slice(0, 2), ...rows.slice(-10)] : rows;
  const text = sample.map(m => {
    const line = messageText(m).slice(0, 240).replace(/\s+/g, " ");
    return (m.role === "user" ? "提问" : "回复") + " · " + (line.length > 140 ? line.slice(0, 140) + "…" : line);
  }).join("\n");
  return { ids: rows.map(m => m.id), text };
}
