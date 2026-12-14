import { useEffect, useRef, useState, type Dispatch, type SetStateAction } from "react";
import { ArrowUpRight, Copy, Download, History, Play, Plus, RotateCcw, Sparkles, Square, Trash2, Upload } from "lucide-react";
import {
  deleteServerChatPreset, fetchPresetVersions, fetchServerChatPresets, PresetConflictError, saveServerChatPreset,
  type ChatAgentSettings, type ChatPresetRevision, type ServerChatPreset,
} from "../../api/client";
import {
  agentDraft, agentError, agentRoute, agentTemplates, exportAgent, importAgent, runAgentDraft, type AgentDraft,
} from "../../lib/chat/agents";
import { modelKey, modelName, strategies, type ModelPolicy } from "../../lib/chat/modelPreferences";
import { ChatDialog } from "./ChatDialog";
import "./agents.css";

type Props = {
  presets: ServerChatPreset[];
  active?: ServerChatPreset;
  policy: ModelPolicy;
  apiKey?: string;
  refresh: () => void;
  close: () => void;
  onChange: Dispatch<SetStateAction<ServerChatPreset[] | undefined>>;
  onUse: (id: string) => void;
};

function AgentModels({ draft, policy, edit }: { draft: AgentDraft; policy: ModelPolicy; edit: (fields: Partial<AgentDraft>) => void }) {
  const { settings, default_model: id } = draft;
  const rows = policy.rows.filter(r => !r.kind);
  const selected = id && (id !== "auto" || settings.provider)
    ? rows.find(r => r.id === id && (settings.provider ? r.provider === settings.provider : !r.ambiguous)) : undefined;
  const value = selected ? modelKey(selected) : !id ? "inherit" : id === "auto" && !settings.provider ? "auto" : "missing";
  function choose(key: string) {
    const row = rows.find(r => modelKey(r) === key);
    edit({ default_model: row?.id ?? (key === "auto" ? "auto" : ""), settings: { ...settings, provider: row?.provider } });
  }
  return <>
    <label className="agent-field">默认模型
      <select value={value} onChange={e => choose(e.target.value)}>
        <option value="auto">智能路由 · {strategies[policy.prefs.strategy]}</option>
        <option value="inherit">跟随全局默认</option>
        {value === "missing" && <option value="missing" disabled>{id} · {settings.provider || "目录中不可用"}</option>}
        {rows.map(row => {
          const key = modelKey(row);
          const problem = row.availability !== "available" || row.ambiguous;
          return <option key={key} value={key} disabled={problem}>
            {modelName(row, policy.prefs)} · {row.provider}{problem ? "（不可用）" : ""}
          </option>;
        })}
      </select>
    </label>
    <div className="agent-line">
      <b>必需能力</b>
      {(["images", "tools"] as const).map(cap => <label key={cap} className="agent-check">
        <input type="checkbox" checked={settings[cap]} onChange={e => edit({ settings: { ...settings, [cap]: e.target.checked } })} />
        {cap === "images" ? "图像理解" : "工具调用"}
      </label>)}
    </div>
    <small>只筛选兼容的模型，不授予工具权限。会话指定的模型仍优先。</small>
  </>;
}

export function AgentStudio({ presets, active, policy, apiKey, refresh, close, onChange, onUse }: Props) {
  function read(p?: ServerChatPreset) {
    return agentDraft(p, p && policy.prefs.agents[p.id]);
  }
  const [base, setBase] = useState(active);
  const [draft, setDraft] = useState(() => read(active));
  const [page, setPage] = useState<"role" | "data" | "history">("role");
  const [versions, setVersions] = useState<ChatPresetRevision[]>();
  const [assist, setAssist] = useState(false);
  const [testing, setTesting] = useState(false);
  const [question, setQuestion] = useState("");
  const [goal, setGoal] = useState("");
  const [output, setOutput] = useState("");
  const [reported, setReported] = useState("");
  const [error, setError] = useState("");
  const [warning, setWarning] = useState("");
  const [busy, setBusy] = useState<"save" | "load" | "run" | "">("");
  const [stale, setStale] = useState(false);
  const file = useRef<HTMLInputElement>(null);
  const controller = useRef<AbortController | null>(null);
  const body = useRef<HTMLDivElement>(null);
  const dirty = JSON.stringify(draft) !== JSON.stringify(read(base));
  const input = assist ? goal : question;
  const route = agentRoute(draft, policy, input);
  const invalid = agentError(draft);
  const locked = !!busy;

  useEffect(() => () => controller.current?.abort(), []);
  useEffect(() => { if (body.current) body.current.scrollTop = 0; }, [testing, page, base]);
  function clearOutput() {
    setReported("");
    setWarning("");
    setOutput("");
  }
  function edit(fields: Partial<AgentDraft>) {
    setDraft({ ...draft, ...fields });
    setError("");
    clearOutput();
  }
  function reset(p?: ServerChatPreset, data = read(p)) {
    setBase(p);
    setDraft(data);
    setPage("role");
    setAssist(false);
    setTesting(false);
    setGoal("");
    setQuestion("");
    setVersions(undefined);
    setStale(false);
    setError("");
    clearOutput();
  }
  function discard() {
    return !dirty || window.confirm("放弃尚未保存的角色修改？");
  }
  function requestClose() {
    if (busy === "save" || !discard()) return;
    controller.current?.abort();
    close();
  }
  function mode(next: boolean) {
    setTesting(true);
    if (assist !== next) clearOutput();
    setAssist(next);
  }
  function updateSettings(values: Partial<ChatAgentSettings>) {
    edit({ settings: { ...draft.settings, ...values } });
  }
  async function run() {
    if (locked || !input.trim()) return;
    const job = new AbortController();
    controller.current = job;
    setBusy("run");
    clearOutput();
    const timer = window.setTimeout(() => job.abort("timeout"), 120000);
    try {
      const result = await runAgentDraft(draft, policy, input, assist, apiKey, job.signal, setOutput);
      setOutput(result.text);
      setReported(result.model);
    } catch {
      setWarning(job.signal.aborted
        ? job.signal.reason === "timeout" ? "试运行超时，已停止" : "已停止"
        : "执行失败，请刷新模型目录并检查授权或网络。");
    } finally {
      clearTimeout(timer);
      controller.current = null;
      setBusy("");
    }
  }
  async function save(apply: boolean) {
    if (locked || invalid || route.error || stale) return;
    setBusy("save");
    setError("");
    try {
      const saved = await saveServerChatPreset({
        ...draft, id: base?.is_builtin ? undefined : base?.id, revision: base?.is_builtin ? undefined : base?.revision,
        icon: base?.icon || "", sort_order: base?.sort_order ?? 0,
      });
      onChange(list => base && !base.is_builtin ? list?.map(p => p.id === saved.id ? saved : p) : [...(list || []), saved]);
      reset(saved);
      if (apply) onUse(saved.id);
    } catch (e) {
      if (e instanceof PresetConflictError) {
        setStale(true);
        setError("角色已被修改或删除，可复制草稿或重新加载。");
      } else setError("保存失败，草稿已保留。请检查权限和配置。");
    } finally {
      setBusy("");
    }
  }
  async function reload() {
    if (!discard()) return;
    setBusy("load");
    try {
      const list = await fetchServerChatPresets();
      onChange(list);
      reset(list.find(p => p.id === base?.id));
    } catch { setError("重新加载失败，请检查网络和权限"); }
    finally { setBusy(""); }
  }
  async function remove() {
    if (!base || base.is_builtin || !window.confirm("删除「" + base.name + "」及其全部版本？相关会话需要重新选择角色。")) return;
    setBusy("save");
    try {
      await deleteServerChatPreset(base.id);
      onChange(list => list?.filter(p => p.id !== base.id));
      reset();
    } catch { setError("删除失败，请检查权限或重新加载"); }
    finally { setBusy(""); }
  }
  async function history() {
    if (!base || locked) return;
    setBusy("load");
    setError("");
    try {
      const data = await fetchPresetVersions(base.id);
      if (data.revision !== base.revision) {
        setStale(true);
        setError("角色已更新，请先重新加载。");
        return;
      }
      setVersions(data.versions);
      setPage("history");
    } catch { setError("未能读取历史版本，请稍后重试"); }
    finally { setBusy(""); }
  }
  async function loadFile(f: File) {
    if (!discard()) return;
    setBusy("load");
    try {
      if (f.size > 512 * 1024) throw new Error();
      reset(undefined, importAgent(await f.text()));
    } catch { setError("导入失败。请使用 512 KB 以内、含名称和角色指令的 Agent JSON。"); }
    finally { setBusy(""); }
  }
  function download() {
    const include = !!draft.settings.knowledge?.trim() && window.confirm("在导出文件中包含参考资料？取消将仅导出角色与设置。");
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([exportAgent(draft, include)], { type: "application/json" }));
    a.download = "chat-agent.json";
    a.click();
    window.setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  }
  return <ChatDialog title="Agent 工作台" variant="agents" close={requestClose}>
    <fieldset disabled={locked} className="agent-bar">
      <select data-initial aria-label="管理角色" value={base?.id || ""} onChange={e => {
        if (discard()) reset(presets.find(p => p.id === e.target.value));
      }}>
        <option value="">新建草稿</option>
        {[false, true].map(builtin => <optgroup key={String(builtin)} label={builtin ? "内置模板" : "我的角色"}>
          {presets.filter(p => !!p.is_builtin === builtin).map(p => <option key={p.id} value={p.id}>
            {p.name}{!p.is_builtin && p.revision ? " · v" + p.revision : ""}
          </option>)}
        </optgroup>)}
      </select>
      <button onClick={() => discard() && reset()}><Plus size={15}/>新建</button>
      <input ref={file} type="file" hidden accept=".json,application/json" onChange={e => {
        const f = e.target.files?.[0];
        e.target.value = "";
        if (f) void loadFile(f);
      }}/>
      <button onClick={() => file.current?.click()}><Upload size={15}/>导入</button>
      <button disabled={!!invalid} onClick={download}><Download size={15}/>导出</button>
      {base && <button aria-label="复制为新角色" title="复制为新角色" onClick={() => reset(undefined, { ...draft, name: draft.name.slice(0, 123) + " 副本" })}><Copy size={15}/></button>}
      {base && !base.is_builtin && <button aria-label="删除角色" title="删除角色" onClick={remove}><Trash2 size={15}/></button>}
      <button className="agent-switch" onClick={() => setTesting(!testing)}>
        {testing ? <><RotateCcw size={14}/>返回配置</> : <><Play size={14}/>试运行</>}
      </button>
    </fieldset>
    <div ref={body} className="agent-body" data-testing={testing}>
      <section className="agent-editor">
        <fieldset disabled={locked} className="agent-stack">
          <div className="chat-tabs">
            <button aria-pressed={page === "role"} onClick={() => setPage("role")}>角色配置</button>
            <button aria-pressed={page === "data"} onClick={() => setPage("data")}>资料与记忆</button>
            {base && !base.is_builtin && <button aria-pressed={page === "history"} onClick={history}><History size={13}/>历史版本</button>}
          </div>
          {page === "role" && <>
            {!base && <div className="agent-line agent-templates">
              <small>从模板开始</small>
              {agentTemplates.map(t => <button key={t.name} onClick={() => {
                if (discard()) reset(undefined, agentDraft({ ...t, default_model: "auto",
                  settings: { images: t.images, tools: false, memory: "branch" } }));
              }}>{t.name}</button>)}
            </div>}
            {base?.is_builtin && <small>内置模板只读，修改会保存为独立副本。</small>}
            <label className="agent-field">名称
              <input aria-label="角色名称" maxLength={128} placeholder="例如，分镜导演" value={draft.name} onChange={e => edit({ name: e.target.value })}/>
            </label>
            <label className="agent-field">简介
              <input maxLength={255} placeholder="用一句话说明这个角色适合做什么" value={draft.description} onChange={e => edit({ description: e.target.value })}/>
            </label>
            <div className="agent-field">
              <div className="agent-line"><label htmlFor="agent-rule">角色指令</label>
                <button className="agent-assist" onClick={() => mode(true)}><Sparkles size={14}/>AI 辅助</button>
              </div>
              <textarea id="agent-rule" rows={5} maxLength={32000} placeholder="希望它完成什么任务？怎样组织回答？" value={draft.system_prompt} onChange={e => edit({ system_prompt: e.target.value })}/>
            </div>
            <AgentModels draft={draft} policy={policy} edit={edit}/>
          </>}
          {page === "data" && <>
            <label className="agent-field">对话记忆
              <select value={draft.settings.memory} onChange={e => updateSettings({ memory: e.target.value as ChatAgentSettings["memory"] })}>
                <option value="branch">当前分支的全部对话</option>
                <option value="recent">最近四轮（含本轮）</option>
                <option value="single">仅本次提问</option>
              </select>
            </label>
            <small>只影响发送给模型的历史内容。保留原始会话，不读取其他分支。</small>
            <label className="agent-field">角色参考资料
              <textarea rows={9} maxLength={8000} value={draft.settings.knowledge || ""} placeholder="粘贴术语表、写作规范或项目背景，留空即不附加资料。" onChange={e => updateSettings({ knowledge: e.target.value })}/>
            </label>
            <small>资料将随角色和历史版本保存，管理端可见。使用该角色和试运行时会发给模型。请勿填写密钥或敏感信息。</small>
          </>}
          {page === "history" && <>
            <small>保留最近 10 个旧版本。恢复后可先试运行，保存时生成新版本。</small>
            {!versions?.length && <p>暂无旧版本</p>}
            {versions?.map(v => <div key={v.revision} className="agent-version">
              <div className="agent-line"><b>v{v.revision} · {v.name}</b>
                <button onClick={() => {
                  if (!discard()) return;
                  edit(agentDraft(v, base && policy.prefs.agents[base.id]));
                  setPage("role");
                }}><RotateCcw size={14}/>恢复到草稿</button>
              </div>
              <small>{v.updated_at && new Date(v.updated_at).toLocaleString("zh-CN")} · {v.default_model || "跟随全局"}</small>
              <p>{v.system_prompt}</p>
            </div>)}
          </>}
        </fieldset>
      </section>
      <aside className="agent-preview">
        <div className="chat-tabs">
          <button disabled={locked} aria-pressed={!assist} onClick={() => mode(false)}><Play size={14}/>试运行</button>
          <button disabled={locked} aria-pressed={assist} onClick={() => mode(true)}><Sparkles size={14}/>生成指令</button>
        </div>
        <div className="agent-route">
          {route.error ? <span className="agent-alert">{route.error}</span> : <>
            <b>{route.automatic ? "自动选择" : "固定使用"} · {route.model}</b>
            <small>{route.automatic ? route.reason : "使用角色设置，忽略会话覆盖"}</small>
          </>}
          <button className="chat-icon" aria-label="刷新目录" title="刷新目录" onClick={refresh} disabled={locked}><RotateCcw size={14}/></button>
        </div>
        <label className="agent-field">{assist ? "描述角色任务" : "测试问题"}
          <textarea disabled={locked} rows={4} maxLength={4000} value={input} onChange={e => {
            (assist ? setGoal : setQuestion)(e.target.value);
            clearOutput();
          }} placeholder={assist ? "例如，将口述笔记整理成项目周报" : "输入一条消息，看看它如何回答…"}/>
        </label>
        <small>{assist ? "只发送任务描述，不附带已有指令、资料和会话。" : "发送当前指令、参考资料和问题。只测试文本，不执行工具，不写入会话。"}将使用模型额度。</small>
        {busy === "run" ? <button className="agent-run" onClick={() => controller.current?.abort()}><Square size={13}/>停止</button> :
          <button disabled={locked || !input.trim() || !!route.error || (!assist && !!invalid)} className="agent-run" onClick={run}>
            <ArrowUpRight size={16}/>{assist ? "生成角色指令" : "开始试运行"}
          </button>}
        {!assist && invalid && input.trim() && <small>{invalid}</small>}
        {warning && <p className="agent-alert" role="alert">{warning}</p>}
        {(output || busy === "run") && <div className="agent-response" role="status">
          <b>{reported || (busy === "run" ? "正在生成…" : "部分内容")}</b>
          <p>{output}</p>
          {assist && reported && <button disabled={output.length > 32000} onClick={() => {
            edit({ system_prompt: output });
            setPage("role");
            setAssist(false);
            setTesting(false);
          }}>采用指令</button>}
        </div>}
      </aside>
    </div>
    {(error || route.error) && <div className="agent-alert agent-line" role="alert">
      {error || route.error}
      {stale && <button onClick={reload} disabled={locked}>重新加载</button>}
      {!error && <button onClick={refresh} disabled={locked}>刷新目录</button>}
    </div>}
    <fieldset disabled={locked} className="agent-foot">
      <small>{busy === "save" ? "正在提交…" : dirty ? "更改尚未保存" : base ? "已保存 · v" + (base.revision || 1) : "保存后可在会话中使用"}</small>
      <button disabled={!dirty} onClick={() => discard() && reset(base)}>重置</button>
      <button disabled={!!invalid || !!route.error || stale || (!dirty && !!base && !base.is_builtin)} onClick={() => save(false)}>{base?.is_builtin ? "保存副本" : "保存"}</button>
      <button className="chat-primary" disabled={!!invalid || !!route.error || stale} onClick={() => {
        if (base && !dirty) onUse(base.id);
        else void save(true);
      }}>{base && !dirty ? "使用角色" : "保存并使用"}</button>
    </fieldset>
  </ChatDialog>;
}
