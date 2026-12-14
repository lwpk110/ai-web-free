import { useLayoutEffect, useRef, useState } from "react";
import { ArrowDown, ArrowLeft, ArrowUp, Check, ChevronDown, Eye, EyeOff, RefreshCw, Search, Settings2, Sparkles, Star, X } from "lucide-react";
import { ChannelMark } from "../branding/ChannelMark";
import { chatModelReason } from "../../lib/chat/selection";
import {
  automatic, autoRouteHint, checkSelection, modelChoice, modelConflict, modelGroups, modelKey, modelName, orderedModels, strategies, type Strategy,
  type ModelChoice, type ModelPolicy, type ModelRow,
} from "../../lib/chat/modelPreferences";
import type { ChangePreferences } from "../../lib/chat/useModelPreferences";

export interface PickerProps {
  choice: ModelChoice;
  policy: ModelPolicy;
  change: ChangePreferences;
  temporary?: boolean;
  loading: boolean;
  error?: string;
  configureAccess?: () => void;
  checkedAt?: string;
  refresh: () => void;
  agent?: string;
  once: boolean;
  retry: boolean;
  choose: (choice?: ModelChoice, once?: boolean) => void;
  close: () => void;
  anchor: HTMLElement | null;
}

const control = "rounded-lg border z-border bg-[var(--bg-surface)] px-2.5 py-1.5 z-text hover:bg-[var(--bg-muted)]";
const icon = "inline-grid size-8 shrink-0 place-items-center rounded-lg hover:bg-[var(--bg-muted)] disabled:opacity-35";
const accent = "text-[var(--brand-primary)]";
const warning = "text-amber-700 dark:text-amber-400";
const toggle = (keys: string[], key: string) => keys.includes(key) ? keys.filter(k => k !== key) : [key, ...keys];

export function ModelTrigger({ choice, policy, once, open }: Pick<PickerProps, "policy" | "choice" | "once"> & {
  open: (anchor: HTMLElement) => void;
}) {
  const state = checkSelection(policy, choice);
  const label = state.automatic ? "智能路由" : state.row ? modelName(state.row, policy.prefs) : choice.id;
  return (
    <button type="button" onClick={e => open(e.currentTarget)} title={label} aria-haspopup="dialog"
      aria-label={`选择模型，${label}，${once ? "仅下一条" : "当前会话"}`}
      className={`${control} flex h-8 min-w-0 max-w-56 items-center gap-1.5 text-xs font-medium`}>
      {state.automatic ? <Sparkles size={15} className={`shrink-0 ${accent}`} /> : <ChannelMark channel={state.row?.provider || ""} />}
      <span className="truncate">{label}</span>
      {once && <span className={`shrink-0 text-[10px] ${accent}`}>下条</span>}
      <ChevronDown size={12} className="shrink-0" />
    </button>
  );
}

export function ChatModelPicker(props: PickerProps) {
  const { policy, choice, change, choose, close, anchor, retry } = props;
  const { rows, prefs, needs } = policy;
  const agent = props.agent;
  const [manage, setManage] = useState(false);
  const [once, setOnce] = useState(props.once);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState("推荐");
  const [provider, setProvider] = useState("");
  const [expanded, setExpanded] = useState("");
  const [openedGroups, setOpenedGroups] = useState<Record<string, boolean>>({});
  const [custom, setCustom] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const groups = modelGroups(rows, prefs, query, provider, filter, manage);
  const providers = [...new Set(rows.map(row => row.provider))];
  const current = checkSelection(policy, choice);
  const showAuto = !manage && !provider && ["推荐", "全部"].includes(filter) &&
    "自动选择 智能路由 系统 auto".includes(query.trim().toLowerCase());
  const channelRows = rows.filter(row => row.provider === provider);
  const channelHidden = channelRows.every(row => prefs.hidden.includes(modelKey(row)));
  const order = orderedModels(rows, prefs.order).map(modelKey);
  const positions = new Map(order.map((key, i) => [key, i]));
  const autoConflict = checkSelection(policy, automatic).conflict;
  const autoHint = autoRouteHint(autoConflict, props.error, current.candidates.length);
  const preferred = prefs.strategy === "quality" ? "qualityModel" : prefs.strategy === "quota" ? "quotaModel" : undefined;
  function reset(managing = manage) {
    setManage(managing);
    setQuery("");
    setFilter(managing ? "全部" : "推荐");
    setProvider("");
    setExpanded("");
    setOpenedGroups({});
    search.current?.focus();
  }

  useLayoutEffect(() => {
    const el = dialog.current!;
    const place = () => {
      const bounds = anchor?.getBoundingClientRect();
      const mobile = window.innerWidth < 640;
      el.style.left = mobile ? "0" : Math.max(10, Math.min(bounds?.left ?? 10, window.innerWidth - el.offsetWidth - 12)) + "px";
      const viewport = window.visualViewport;
      const top = viewport?.offsetTop ?? 0;
      const height = viewport?.height ?? window.innerHeight;
      el.style.maxHeight = Math.max(0, height - 12) + "px";
      const bottom = top + height - el.offsetHeight;
      const above = (bounds?.top ?? 0) - el.offsetHeight - 6;
      const below = (bounds?.bottom ?? 0) + 6;
      const y = below <= bottom - 10 ? below : above >= top + 10 ? above : bottom - 10;
      el.style.top = (mobile ? bottom : Math.max(top + 6, y)) + "px";
    };
    el.showModal();
    place();
    window.addEventListener("resize", place);
    window.visualViewport?.addEventListener("resize", place);
    window.visualViewport?.addEventListener("scroll", place);
    return () => {
      window.removeEventListener("resize", place);
      window.visualViewport?.removeEventListener("resize", place);
      window.visualViewport?.removeEventListener("scroll", place);
      el.close();
      anchor?.focus({ preventScroll: true });
    };
  }, [anchor]);

  useLayoutEffect(() => {
    search.current?.focus();
  }, [manage]);
  useLayoutEffect(() => { list.current?.scrollTo(0, 0); }, [query, filter, provider, manage]);

  function move(key: string, by: number) {
    const i = positions.get(key)!;
    [order[i], order[i + by]] = [order[i + by], order[i]];
    change(prev => ({ ...prev, order }));
  }

  function renderRow(row: ModelRow) {
    const key = modelKey(row);
    const name = modelName(row, prefs);
    const favorite = prefs.favorites.includes(key);
    const hidden = prefs.hidden.includes(key);
    const selected = !current.automatic && current.row === row;
    const conflict = modelConflict(row, needs);
    const status = conflict ? "不可用 · " + conflict : (row.availability === "available" ? "可用" : "未知 · " + chatModelReason(row));
    const caps = [row.kind === "image" ? "生图" : row.kind === "audio" ? "语音" : "对话",
      row.capabilities.images && "识图", row.capabilities.tools && "工具", row.alias && "别名"].filter(Boolean).join(" · ");
    const isDefault = modelKey(prefs.defaultChoice) === key ||
      (!prefs.defaultChoice.provider && prefs.defaultChoice.id === row.id && row.id !== "auto");
    const index = positions.get(key)!;
    return (
      <div key={key} className={`mb-1 rounded-xl border ${selected ? "border-[var(--border-strong)] bg-[var(--bg-muted)]" : "border-transparent hover:bg-[var(--bg-muted)]"}`}>
        <div className="flex items-center gap-0.5 pr-1">
          <button type="button" data-pick="" disabled={!manage && !!conflict}
            aria-expanded={manage ? expanded === key : undefined} aria-pressed={manage ? undefined : selected}
            onClick={() => manage ? setExpanded(expanded === key ? "" : key) : choose(modelChoice(row), once)}
            className="flex min-w-0 flex-1 items-center gap-2.5 rounded-xl px-2.5 py-2 text-left disabled:cursor-not-allowed">
            <ChannelMark channel={row.provider} />
            <span className="min-w-0 flex-1">
              <span className="flex items-center gap-1 font-medium">
                <span className="truncate" title={name}>{name}</span>
                {selected && <Check size={14} className={`shrink-0 ${accent}`} />}
                {isDefault && <span className={`shrink-0 text-[10px] ${accent}`}>默认</span>}
              </span>
              <span className="mt-0.5 block truncate text-[11px] z-text-sec" title={row.id}>
                {row.provider} · {name !== row.id && row.id + " · "}{caps}
              </span>
            </span>
            <span className={`max-w-[32%] text-right text-[11px] ${conflict ? warning : row.availability === "available" ? accent : "z-text-sec"}`}>{status}</span>
            {manage && <ChevronDown size={13} className={expanded === key ? "rotate-180" : ""} />}
          </button>
          <button type="button" className={`${icon} ${favorite ? "text-amber-500" : "z-text-muted"}`}
            aria-label={`${favorite ? "取消收藏" : "收藏"} ${name} · ${row.provider}`} aria-pressed={favorite}
            onClick={() => change(p => ({ ...p, favorites: toggle(p.favorites, key) }))}>
            <Star size={16} fill={favorite ? "currentColor" : "none"} />
          </button>
          {manage && <button type="button" className={icon} aria-label={`${hidden ? "显示" : "隐藏"} ${name}`}
            onClick={() => change(p => ({ ...p, hidden: toggle(p.hidden, key) }))}>
            {hidden ? <EyeOff size={16} className="z-text-muted" /> : <Eye size={16} />}
          </button>}
        </div>
        {manage && expanded === key && (
          <div className="mx-2 space-y-2 border-t z-border px-1 py-3">
            <p className="break-all z-text-sec">{row.provider} · {row.id} · {row.availability === "available" ? "可用" : chatModelReason(row)}
              {row.capabilities.context_tokens ? ` · 上下文 ${row.capabilities.context_tokens} tokens` : ""}
            </p>
            <label className="flex items-center gap-2">显示名
              <input className={`${control} min-w-0 flex-1`} placeholder={row.display_name || row.id} maxLength={80}
                value={prefs.names[key] ?? ""} onChange={e => {
                  const value = e.target.value;
                  change(p => ({ ...p, names: { ...p.names, [key]: value } }));
                }} />
            </label>
            <div className="flex flex-wrap items-center gap-2">
              <button className={control + " disabled:opacity-60"} disabled={!!conflict || isDefault} onClick={() => change(p => ({ ...p, defaultChoice: modelChoice(row) }))}>
                {isDefault ? "已设为默认" : "设为默认"}
              </button>
              <button className={icon} aria-label="上移" disabled={index === 0} onClick={() => move(key, -1)}><ArrowUp size={15} /></button>
              <button className={icon} aria-label="下移" disabled={index === order.length - 1} onClick={() => move(key, 1)}><ArrowDown size={15} /></button>
              {!row.kind && <label className="flex items-center gap-1.5"><input type="checkbox" checked={!prefs.excluded.includes(key)}
                onChange={() => change(p => ({ ...p, excluded: toggle(p.excluded, key) }))} />参与自动选择</label>}
              {prefs.custom.includes(row.id) && <button className="text-rose-500"
                onClick={() => change(p => ({ ...p, custom: p.custom.filter(id => id !== row.id) }))}>移除自定义项</button>}
            </div>
          </div>
        )}
      </div>
    );
  }

  return (
    <dialog ref={dialog} aria-label={manage ? "模型管理" : "选择模型"} onCancel={close}
      onClick={e => { if (e.target === e.currentTarget) close(); }}
      onKeyDown={e => {
        if (e.nativeEvent.isComposing || !["ArrowDown", "ArrowUp", "Enter"].includes(e.key)) return;
        const picks = Array.from(dialog.current!.querySelectorAll<HTMLButtonElement>("[data-pick]:enabled"));
        const index = picks.indexOf(e.target as HTMLButtonElement);
        if (!picks.length || (index < 0 && e.target !== search.current)) return;
        if (e.key === "Enter") { if (index < 0) { e.preventDefault(); picks[0].click(); } return; }
        e.preventDefault();
        picks[e.key === "ArrowDown" ? (index + 1) % picks.length : (index <= 0 ? picks.length : index) - 1].focus();
      }}
      className="fixed inset-auto bottom-0 m-0 h-[min(660px,92dvh)] max-h-none w-full max-w-none overflow-hidden rounded-t-2xl border z-border bg-[var(--bg-surface)] p-0 text-xs z-text shadow-2xl backdrop:bg-black/20 sm:w-[510px] sm:rounded-2xl sm:backdrop:bg-transparent [&_button:enabled]:cursor-pointer [&_button:focus-visible]:outline-2 [&_button:focus-visible]:outline-[var(--ring-focus)]">
      <div className="flex h-full flex-col">
        <div className="space-y-3 border-b z-border px-4 pt-3 pb-2.5">
          <div className="flex items-center gap-2">
            {manage && <button className={icon} aria-label="返回选择模型" onClick={() => reset(false)}><ArrowLeft size={16} /></button>}
            <h2 className="flex-1 text-sm font-semibold">{manage ? "模型管理" : retry ? "换模型重试" : "选择模型"}</h2>
            {!manage && <button className="inline-flex items-center gap-1.5 z-text-sec" onClick={() => reset(true)}>
              <Settings2 size={15} />模型管理</button>}
            <button className={icon} aria-label="关闭" onClick={close}><X size={16} /></button>
          </div>
          <div className="flex gap-2">
            <label className="flex min-w-0 flex-1 items-center gap-2 rounded-lg border z-border bg-[var(--bg-input)] px-2.5 focus-within:border-[var(--ring-focus)]">
              <Search size={14} className="shrink-0 z-text-muted" />
              <input ref={search} type="search" value={query} onChange={e => setQuery(e.target.value)} aria-label="搜索模型"
                placeholder="名称、ID、别名或渠道（如 image2.5）" className="h-9 min-w-0 flex-1 bg-transparent outline-none" />
            </label>
            {!manage && !retry && <select aria-label="选择范围" className={control} value={once ? "once" : "session"} onChange={e => setOnce(e.target.value === "once")}>
              <option value="session">本会话</option><option value="once">仅下一条</option>
            </select>}
          </div>
          <div className="flex flex-wrap items-center gap-1">
            {(manage ? ["全部", "生图", "识图", "工具", "收藏"] : ["推荐", "全部", "生图", "识图", "工具", "收藏"]).map(f =>
              <button key={f} aria-pressed={filter === f} className={`rounded-lg px-2 py-1.5 ${filter === f ? "bg-[var(--bg-muted)] font-medium " + accent : "z-text-sec hover:bg-[var(--bg-muted)]"}`} onClick={() => setFilter(f)}>{f}</button>)}
            <select aria-label="筛选渠道" value={provider} onChange={e => setProvider(e.target.value)} className={`${control} ml-auto max-w-32`}>
              <option value="">全部渠道</option>{providers.map(p => <option key={p}>{p}</option>)}
            </select>
          </div>
          {manage && provider && <button className={accent} onClick={() => {
            const keys = channelRows.map(modelKey);
            change(p => ({ ...p, hidden: channelHidden ? p.hidden.filter(k => !keys.includes(k)) : [...new Set([...p.hidden, ...keys])] }));
          }}>{channelHidden ? "显示" : "隐藏"}该渠道全部模型（{channelRows.length}）</button>}
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2.5 py-2" ref={list}>
          {props.error && <p role="alert" className={`flex flex-wrap gap-2 p-2 ${warning}`}>
            <span>{props.error}</span>
            {props.configureAccess && <button className="underline" onClick={props.configureAccess}>配置授权</button>}
            <button className="underline" disabled={props.loading} onClick={props.refresh}>重试</button>
          </p>}
          {props.loading && <p role="status" className="p-2 z-text-sec">正在校验模型目录…</p>}
          {manage && !query && !provider && filter === "全部" && <div className="mb-2 space-y-2.5 rounded-xl bg-[var(--bg-muted)] p-3">
            <div className="flex flex-wrap justify-between gap-2">
              <span className="break-all">默认 · {prefs.defaultChoice.provider || prefs.defaultChoice.id !== "auto" ? prefs.defaultChoice.id + " " + (prefs.defaultChoice.provider || "") : "智能路由"}</span>
              <button className={accent} disabled={!prefs.defaultChoice.provider && prefs.defaultChoice.id === "auto"} onClick={() => change(p => ({ ...p, defaultChoice: automatic }))}>默认使用智能路由</button>
            </div>
            <p className="z-text-sec">隐藏对话模型会将其移出自动候选，已固定的选择仍保留。展开模型可更改显示名、顺序和默认值。</p>
            {agent && <div className="flex flex-wrap items-center gap-3">
              <span>当前 Agent 需要</span>
              {(["images", "tools"] as const).map(cap => <label key={cap} className="flex items-center gap-1">
                <input type="checkbox" checked={!!prefs.agents[agent]?.[cap]} onChange={() => {
                  change(p => {
                    const current = p.agents[agent] || { images: false, tools: false };
                    return { ...p, agents: { ...p.agents, [agent]: { ...current, [cap]: !current[cap] } } };
                  });
                }} />{cap === "images" ? "识图/附件" : "工具"}
              </label>)}
            </div>}
            <form className="flex gap-2" onSubmit={e => {
              e.preventDefault();
              const id = custom.trim();
              if (!id) return;
              if (!rows.some(r => r.id === id)) change(p => ({ ...p, custom: [id, ...p.custom] }));
              setQuery(id); setCustom("");
            }}>
              <input className={`${control} min-w-0 flex-1`} placeholder="自定义模型 ID" value={custom} onChange={e => setCustom(e.target.value)} />
              <button className={control} disabled={!custom.trim()}>添加或查看</button>
            </form>
          </div>}
          {showAuto && <div className="mb-1 rounded-xl bg-[var(--bg-muted)] p-1">
            <button type="button" data-pick="" aria-pressed={current.automatic} disabled={!!autoConflict}
              className="flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left hover:bg-[var(--bg-surface)]"
              onClick={() => choose(automatic, once)}>
              <Sparkles size={20} className={`shrink-0 ${accent}`} />
              <span className="flex-1"><b className="font-semibold">智能路由</b>
                <span className={`mt-0.5 block text-[11px] ${autoConflict ? warning : "z-text-sec"}`}>{autoHint}</span>
              </span>
              {current.automatic && <Check size={16} className={accent} />}
            </button>
            <div className="mx-2 mb-2 mt-1 space-y-2">
              <div className="grid grid-cols-4 gap-0.5 rounded-lg border z-border p-0.5" role="group" aria-label="自动路由策略">
                {Object.entries(strategies).map(([key, title]) =>
                  <button key={key} type="button" aria-pressed={prefs.strategy === key}
                    className={`min-h-8 rounded-md text-[12px] ${prefs.strategy === key ? "bg-[var(--bg-surface)] font-medium shadow-sm " + accent : "z-text-sec hover:bg-[var(--bg-surface)]"}`}
                    onClick={() => change(p => ({ ...p, strategy: key as Strategy }))}>{title}</button>)}
              </div>
              {preferred && <label className="flex items-center gap-2">
                <span className="shrink-0">{preferred === "qualityModel" ? "质量首选" : "额度首选"}</span>
                <select value={prefs[preferred]} className={control + " min-w-0 flex-1"}
                  onChange={e => {
                    const value = e.target.value;
                    change(p => ({ ...p, [preferred]: value }));
                  }}>
                  <option value="">按候选顺序</option>
                  {rows.filter(r => current.candidates.includes(r.id)).map(r =>
                    <option key={modelKey(r)} value={modelKey(r)}>{modelName(r, prefs)} · {r.provider}</option>)}
                </select>
              </label>}
              <p className="text-[11px] leading-relaxed z-text-sec">
                {prefs.strategy === "balanced" ? "同类问题优先沿用当前分支的模型，编程与创作参考质量首选。" :
                  prefs.strategy === "speed" ? "按本页当前分支的首字耗时选择，样本不足时沿用原顺序。" :
                  prefs.strategy === "quality" ? "优先使用你指定的模型，长文会同时考虑上下文容量。" :
                  "目录未提供实时额度。可指定希望优先消耗额度的模型。"}
                {" "}自动恢复仅限同一渠道的纯文本请求。
              </p>
            </div>
          </div>}
          {groups.map(group => {
            if (!group.rows.length) return null;
            const collapsed = !!group.collapsedByDefault && !openedGroups[group.label];
            return (
              <section key={group.label}>
                {group.collapsedByDefault ? (
                  <button
                    type="button"
                    aria-expanded={!collapsed}
                    onClick={() => setOpenedGroups(prev => ({ ...prev, [group.label]: !prev[group.label] }))}
                    className="flex w-full items-center justify-between rounded-lg px-2.5 pt-2 pb-1 text-[11px] font-medium z-text-muted hover:bg-[var(--bg-muted)] hover:z-text"
                  >
                    <span>{group.label} · {group.rows.length}</span>
                    <span className="inline-flex items-center gap-1">
                      <span>{collapsed ? "展开" : "收起"}</span>
                      <ChevronDown size={12} className={collapsed ? "" : "rotate-180"} />
                    </span>
                  </button>
                ) : (
                  <h3 className="px-2.5 pt-2 pb-1 text-[11px] font-medium z-text-muted">{group.label} · {group.rows.length}</h3>
                )}
                {!collapsed && group.rows.map(renderRow)}
              </section>
            );
          })}
          {!showAuto && !props.loading && groups.every(g => !g.rows.length) && <div className="space-y-3 py-12 text-center z-text-sec">
            <p>没有匹配的模型</p><button className={accent} onClick={() => reset()}>清除筛选</button>
          </div>}
        </div>
        <div className="flex flex-wrap items-center justify-between gap-2 border-t z-border px-4 py-3 text-[11px] z-text-sec">
          {manage ? <>
            <span>仅刷新目录，不发送消息或产生推理费用{props.checkedAt && " · " + props.checkedAt}</span>
            <button className={`inline-flex items-center gap-1 ${accent}`} disabled={props.loading} onClick={props.refresh}><RefreshCw size={13} />校验可用性</button>
            {props.temporary && <span className={warning}>当前浏览器只能临时保存偏好</span>}
          </> : <>
            <span>{retry ? "只重试此回复" : "固定后不会自动换模型"}</span>
            {!retry && <button className={accent} onClick={() => choose()}>恢复 Agent 默认</button>}
          </>}
        </div>
      </div>
    </dialog>
  );
}
