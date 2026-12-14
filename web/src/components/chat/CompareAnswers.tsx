import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { useAui, useAuiState } from "@assistant-ui/react";
import { GitBranch, Square } from "lucide-react";
import { compareModels, compareQuestion, type Answer } from "../../lib/chat/compare";
import { modelChoice, modelKey, modelName, type ModelPolicy } from "../../lib/chat/modelPreferences";
import { ChatDialog } from "./ChatDialog";

const status = { running: "生成中", complete: "已完成", failed: "未完成，请稍后重试", stopped: "已停止" };

export function CompareAnswers({ id, question, policy, apiKey, close, refresh }: {
  id: string; question: string; policy: ModelPolicy; apiKey?: string; close: () => void; refresh: () => void;
}) {
  const aui = useAui();
  const busy = useAuiState(s => s.thread.isRunning || s.thread.isLoading);
  const rows = useMemo(() => compareModels(policy), [policy]);
  const [search, setSearch] = useState(["", ""]);
  const [selection, setSelection] = useState<string[]>([]);
  const keys = useMemo(() => [0, 1].map(i => selection[i] ?? (rows[i] ? modelKey(rows[i]) : "")), [rows, selection]);
  // 流式回答刷新时保留目录选项，避免每个分片重复渲染两份长列表。
  const options = useMemo(() => keys.map((key, i) => {
    const query = search[i].trim().toLowerCase();
    let count = 0;
    const choices = rows.flatMap(row => {
      const name = modelName(row, policy.prefs);
      const id = modelKey(row);
      const match = !query || [row.id, row.provider, name].some(text => text.toLowerCase().includes(query));
      if (match) count++;
      if (!match && key !== id) return [];
      return [<option key={id} value={id}>{policy.prefs.favorites.includes(id) ? "★ " : ""}{name} · {row.provider}</option>];
    });
    return { choices, count, query, valid: rows.some(row => modelKey(row) === key) };
  }), [rows, keys, search, policy.prefs]);
  const [answers, setAnswers] = useState<Record<number, Answer>>({});
  const [error, setError] = useState("");
  const [running, setRunning] = useState(false);
  const active = useRef<AbortController | null>(null);
  useLayoutEffect(() => () => {
    active.current?.abort();
    active.current = null;
  }, []);
  function validParent() {
    const state = aui.thread().getState();
    return !state.isRunning && !state.isLoading && state.messages.some(m => m.id === id && m.role === "user");
  }
  function adopt(answer: Answer) {
    if (!validParent() || answer.status !== "complete") return;
    aui.thread().append({
      role: "assistant", parentId: id, startRun: false, content: [{ type: "text", text: answer.text }],
      metadata: { custom: {
        model: answer.model, provider: answer.choice.provider, retryChoice: modelChoice(answer.choice), comparison: true,
      } },
    });
    close();
  }
  async function run() {
    if (active.current || !validParent()) return;
    const controller = new AbortController();
    active.current = controller;
    const timeout = window.setTimeout(() => controller.abort("timeout"), 120000);
    setRunning(true);
    setSelection(keys);
    setAnswers({});
    setError("");
    try {
      await compareQuestion(policy, keys, question, apiKey, controller.signal, (index, answer) => {
        if (active.current === controller) setAnswers(prev => ({ ...prev, [index]: answer }));
      });
    } catch {
      if (active.current === controller && !controller.signal.aborted) setError("授权或模型目录不可用，请刷新后重新选择。");
    } finally {
      window.clearTimeout(timeout);
      if (active.current === controller) {
        if (controller.signal.reason === "timeout") setError("对比超时，已保留收到的内容。");
        active.current = null;
        setRunning(false);
      }
    }
  }
  const valid = keys[0] !== keys[1] && options.every(o => o.valid);
  return (
    <ChatDialog variant="workbench" title="对比回答" close={close}>
      <div className="work-stack">
        <p className="work-question">{question}</p>
        <p className="work-note">只发送上方问题正文，每个模型请求一次，可能消耗额度。不会发送历史、Agent 指令和附件。采用后保留原回答，可切换分支继续。</p>
        <div className="compare-pair">
          {["左侧", "右侧"].map((side, i) => {
            const answer = answers[i];
            const column = options[i];
            return <section key={side}>
              {rows.length > 8 && <input type="search" className="chat-field w-full" disabled={running}
                aria-label={"搜索" + side + "模型"} placeholder="搜索模型或供应商" value={search[i]}
                onChange={e => setSearch(search.map((term, index) => index === i ? e.target.value : term))} />}
              <select className="chat-field w-full" aria-label={side + "模型"} disabled={running}
                value={column.valid ? keys[i] : ""} onChange={e => {
                  setSelection(keys.map((k, index) => index === i ? e.target.value : k));
                  setSearch(search.map((term, index) => index === i ? "" : term));
                  setAnswers({}); setError("");
                }}>
                <option value="" disabled>请选择模型</option>
                {column.choices}
              </select>
              {column.query && <span className="work-note">匹配 {column.count} 个模型，展开列表切换</span>}
              {answer && <>
                <div className="work-note break-all" role="status">{answer.model} · {status[answer.status]}</div>
                <div className="compare-text" tabIndex={0}>{answer.text}</div>
                <button className="work-btn" disabled={answer.status !== "complete" || busy || running}
                  onClick={() => adopt(answer)} aria-label={"采用" + side + "回答"}>
                  <GitBranch size={14} />采用为新分支
                </button>
              </>}
            </section>;
          })}
        </div>
        {error && <p role="alert">{error}</p>}
        <div className="work-bar work-foot">
          {running ? <span>关闭窗口会停止生成</span> :
            <button className="work-btn" onClick={() => { refresh(); setSearch(["", ""]); setSelection([]); setAnswers({}); setError(""); }}>刷新目录</button>}
          {busy ? <p>请等待当前会话生成结束</p> : !valid && <p className="work-note">需要两个不同的可用固定模型</p>}
          {running ? <button className="work-btn" onClick={() => active.current?.abort()}><Square size={12}/>停止对比</button>
            : <button className="work-btn primary" disabled={!valid || busy} onClick={run}>开始对比</button>}
        </div>
      </div>
    </ChatDialog>
  );
}
