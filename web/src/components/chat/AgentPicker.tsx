import { useState } from "react";
import { Bot, Check, Plus, Search } from "lucide-react";
import type { ServerChatPreset } from "../../api/client";
import { ChatDialog } from "./ChatDialog";

type Props = {
  presets?: ServerChatPreset[];
  activeId: string;
  failed: boolean;
  retry: () => void;
  choose: (id: string) => void;
  close: () => void;
  manage: () => void;
};

export function AgentPicker({ presets, activeId, failed, retry, choose, close, manage }: Props) {
  const [query, setQuery] = useState("");
  const q = query.trim().toLowerCase();
  const matches = (presets || []).filter(p =>
    [p.name, p.description, p.default_model].some(value => value?.toLowerCase().includes(q)));
  const copilot = "openui copilot".includes(q);
  return <ChatDialog title="选择 Agent" close={close} variant="compact">
    <label className="flex items-center gap-2 rounded-lg border z-border px-3 py-2 mb-2">
      <Search size={15}/>
      <input type="search" aria-label="搜索角色" placeholder="搜索名称、简介或模型"
        className="min-w-0 flex-1 text-[13px]" value={query} onChange={e => setQuery(e.target.value)}/>
    </label>
    <div className="max-h-[48dvh] overflow-y-auto">
      {copilot && <button className="chat-link" aria-pressed={!activeId} onClick={() => choose("")}>
        <Bot size={16}/>OpenUI Copilot
      </button>}
      {failed ? <button className="chat-link" onClick={retry}>读取角色失败，点此重试</button>
        : !presets ? <p role="status">正在读取角色…</p>
        : !copilot && !matches.length && <p className="px-2 py-4 text-xs z-text-sec">没有匹配的角色</p>}
      {[false, true].map(builtin => {
        const group = matches.filter(p => !!p.is_builtin === builtin);
        return group.length > 0 && <section key={String(builtin)}>
          <h3 className="px-2 mt-3 mb-1 text-xs z-text-sec">{builtin ? "内置角色" : "我的角色"}</h3>
          {group.map(p => <button key={p.id} className="chat-link" aria-pressed={p.id === activeId} onClick={() => choose(p.id)}>
            <span className="agent-monogram">{Array.from(p.name)[0]}</span>
            <span className="min-w-0 flex-1">
              <span className="block truncate">{p.name}</span>
              <small className="block truncate">{p.description || p.default_model || "跟随全局默认"}</small>
            </span>
            {activeId === p.id && <Check size={14}/>}
          </button>)}
        </section>;
      })}
    </div>
    <button className="chat-link mt-2" onClick={manage} disabled={!presets || failed}>
      <Plus size={15}/>新建或管理 Agent
    </button>
  </ChatDialog>;
}
