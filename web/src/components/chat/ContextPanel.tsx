import { useMemo, useRef, useState } from "react";
import { useAuiState } from "@assistant-ui/react";
import { EyeOff, Pin, RotateCcw, TextQuote } from "lucide-react";
import { agentHistory } from "../../lib/chat/agents";
import { draftSummary, emptyRules, markContext, messageText, planContext, type ContextRules } from "../../lib/chat/contextPlan";
import type { ChatRuntimeConfig } from "../../lib/chat/chatModelAdapter";
import { ChatDialog } from "./ChatDialog";
import "./workbench.css";

export function ContextPanel({ config, apply, close }: {
  config: ChatRuntimeConfig;
  apply: (rules: ContextRules) => void;
  close: () => void;
}) {
  const [rules, setRules] = useState(config.contextRules || emptyRules);
  const [query, setQuery] = useState("");
  const [marked, setMarked] = useState(false);
  const [page, setPage] = useState(0);
  const editor = useRef<HTMLTextAreaElement>(null);
  const [notice, setNotice] = useState("");
  const branch = useAuiState(s => s.thread.messages);
  const scope = useMemo(() => agentHistory(branch, config.memory, true), [branch, config.memory]);
  const plan = useMemo(() => planContext(branch, config.memory, rules, true), [branch, config.memory, rules]);
  const sent = useMemo(() => new Set(plan.messages.map(m => m.id)), [plan]);
  const covered = useMemo(() => new Set(plan.summarized ? rules.summary?.ids : []), [plan.summarized, rules.summary?.ids]);
  const rows = useMemo(() => scope.map((m, index) => ({
    id: m.id, label: (m.role === "user" ? "我" : m.role === "system" ? "系统" : "助手") + " · " + (index + 1),
    text: messageText(m) || "附件或工具消息",
  })).reverse(), [scope]);
  const matches = useMemo(() => {
    const search = query.trim().toLowerCase();
    const ids = new Set([...rules.pinned, ...rules.excluded]);
    return rows.filter(m => (!marked || ids.has(m.id)) && (!search || m.text.toLowerCase().includes(search)));
  }, [query, rows, marked, rules.pinned, rules.excluded]);
  const last = Math.max(0, Math.ceil(matches.length / 24) - 1);
  const current = Math.min(page, last);
  const summary = rules.summary;
  function toggle(id: string, field: "pinned" | "excluded") {
    const next = markContext(rules, id, field);
    setNotice(summary && !next.summary ? "摘要来源已更改，旧摘要已移除。请重新生成或检查原文。" : "");
    setRules(next);
  }
  function confirm() {
    if (!summary) return apply(rules);
    const text = editor.current?.value.trim();
    if (text) apply({ ...rules, summary: { ...summary, text } });
    else {
      setNotice("请填写或移除摘要");
      editor.current?.focus();
    }
  }
  function summarize() {
    const next = draftSummary(scope, rules);
    setNotice(next.ids.length ? "" : "没有可摘录的纯文本消息");
    if (next.ids.length) setRules({ ...rules, summary: next });
  }
  return (
    <ChatDialog title="管理上下文" close={close} variant="workbench">
      <div className="work-stack">
        <div className="work-bar">
          <label>携带历史
            <select className="chat-field ml-2" aria-label="携带历史" value={rules.turns}
              onChange={e => setRules({ ...rules, turns: Number(e.target.value) })}>
              <option value={0}>全部可用轮次</option>
              {[2, 4, 8, 16].map(n => <option key={n} value={n}>最近 {n} 轮</option>)}
            </select>
          </label>
          <button className="work-btn" onClick={() => { setRules(emptyRules); setNotice(""); setMarked(false); }}>
            <RotateCcw size={14} />恢复默认
          </button>
        </div>
        <p className="work-note">
          当前分支 {branch.length} 条，Agent 允许 {scope.length} 条。固定可保留窗口外的消息，排除只影响发送。设置留在本页当前会话。
        </p>
        {scope.length > 0 ? <>
          <div className="work-bar">
            <input type="search" className="chat-field flex-1" aria-label="查找上下文" placeholder="查找消息正文"
              value={query} onChange={e => { setQuery(e.target.value); setPage(0); }} />
            <button className="work-btn" aria-pressed={marked} onClick={() => { setMarked(!marked); setPage(0); }}>只看标记</button>
          </div>
          <div className="context-list">
            {matches.slice(current * 24, (current + 1) * 24).map(row =>
              <div key={row.id} className="context-line">
                <div className="min-w-0">
                  <div className="work-note">{row.label} · {rules.excluded.includes(row.id) ? "已排除" :
                    covered.has(row.id) ? "已摘要" : sent.has(row.id) ? "将发送" : "窗口外"}</div>
                  <p className="truncate" title={row.text.slice(0, 800)}>{row.text.slice(0, 240)}</p>
                </div>
                <button title="固定原文" aria-label={"固定 " + row.label} className="work-btn"
                  aria-pressed={rules.pinned.includes(row.id)} onClick={() => toggle(row.id, "pinned")}><Pin size={15} /></button>
                <button title="排除消息" aria-label={"排除 " + row.label} className="work-btn"
                  aria-pressed={rules.excluded.includes(row.id)} onClick={() => toggle(row.id, "excluded")}><EyeOff size={15} /></button>
              </div>)}
            {!matches.length && <p className="work-note p-3">没有匹配的消息</p>}
          </div>
          {last > 0 && <div className="work-bar">
            <button disabled={!current} onClick={() => setPage(current - 1)}>较新</button>
            <span>{current + 1} / {last + 1}</span>
            <button disabled={current === last} onClick={() => setPage(current + 1)}>更早</button>
          </div>}
          {!summary && <div>
            <button className="work-btn" onClick={summarize}><TextQuote size={15} />生成本地摘要</button>
            <p className="work-note mt-1">从 Agent 允许的全部历史摘录首尾最多 12 条，包含窗口外消息。跳过已标记、附件和工具消息。可编辑后应用。</p>
          </div>}
        </> : <p className="work-note">当前没有可带入的历史，请检查 Agent 的记忆范围。</p>}
        {summary && <div>
          <div className="work-bar">
            <strong>{plan.summarized ? "将用摘要替代 " + summary.ids.length + " 条原文" : "摘要已暂停，来源不完整或内容为空"}</strong>
            <button className="work-btn" onClick={() => setRules({ ...rules, summary: undefined })}>移除摘要</button>
          </div>
          <textarea className="chat-field w-full mt-2" rows={4} aria-label="历史摘要" maxLength={4000}
            ref={editor} defaultValue={summary.text} />
          <p className="work-note">仅在当前分支和记忆范围内包含全部来源时生效。请核对摘录，避免遗漏重要内容。</p>
        </div>}
        {notice && <p role="status">{notice}</p>}
        <div className="work-bar work-foot">
          <span>下次发送 {plan.messages.length} 条历史{plan.summarized && "（含摘要）"}</span>
          <button className="work-btn primary" onClick={confirm}>应用上下文</button>
        </div>
      </div>
    </ChatDialog>
  );
}
