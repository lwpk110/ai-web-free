import { memo, useMemo, useRef, useState, type DragEvent } from "react";
import { useAui, useAuiState } from "@assistant-ui/react";
import {
  Archive,
  ArchiveRestore,
  ArrowDown,
  ArrowUp,
  Bot,
  ChevronDown,
  Download,
  Ellipsis,
  Folder,
  FolderPlus,
  MessageSquare,
  Pencil,
  Pin,
  Plus,
  Search,
  Star,
  Trash2,
  Upload,
} from "lucide-react";
import { exportServerConversationMarkdown, type ServerChatPreset } from "../../api/client";
import { moveThread, reorderFolders, timeGroup, timeGroups, type Organization } from "../../lib/chat/conversation";
import type { ChangePreferences } from "../../lib/chat/useModelPreferences";
import { ChatDialog } from "./ChatDialog";

interface SidebarProps {
  organization: Organization;
  activity: Map<string, Date>;
  change: ChangePreferences;
  presets?: ServerChatPreset[];
  selectAgent: (id: string) => void;
  switchThread: (id?: string) => void;
  dismiss: () => void;
  search: () => void;
  importJson: (file: File) => void;
}

type Menu = { thread: string } | { folder: string };
const threadType = "application/x-chat-thread";
const folderType = "application/x-chat-folder";

export const ThreadSidebar = memo(function ThreadSidebar({
  organization,
  activity,
  change,
  presets,
  selectAgent,
  switchThread,
  dismiss,
  search,
  importJson,
}: SidebarProps) {
  const aui = useAui();
  const input = useRef<HTMLInputElement>(null);
  const items = useAuiState((s) => s.threads.threadItems);
  const active = useAuiState((s) => s.threads.mainThreadId);
  const loading = useAuiState((s) => s.threads.isLoading || s.threads.isLoadingMore);
  const failed = useAuiState((s) => !!s.threads.loadError);
  const more = useAuiState((s) => s.threads.hasMore);
  const [mode, setMode] = useState<"all" | "stars" | "archive">("all");
  const [menu, setMenu] = useState<Menu>();
  const [error, setError] = useState("");
  const [closed, setClosed] = useState<string[]>([]);
  const { folders, starred, recentAgents } = organization;
  const update = (fn: (o: Organization) => Organization) => change((p) => ({ ...p, organization: fn(p.organization) }));

  const groups = useMemo(() => {
    const pinned: (typeof items)[number][] = [];
    const dated = new Map(timeGroups.map((label) => [label, [] as (typeof items)[number][]]));
    const regular = items.filter((i) => i.remoteId && i.status === "regular");
    const byId = new Map(regular.map((i) => [i.remoteId, i]));
    const filed = new Set(folders.flatMap((f) => f.threads));
    const visible =
      mode === "archive"
        ? items.filter((i) => i.status === "archived")
        : mode === "stars"
          ? regular.filter((i) => starred.includes(i.remoteId!))
          : regular;
    const latest = (item: (typeof items)[number]) => activity.get(item.id) ?? item.lastMessageAt;
    visible.sort((a, b) => (latest(b)?.getTime() || 0) - (latest(a)?.getTime() || 0));
    for (const item of visible) {
      if (mode === "all" && item.custom?.isPinned) pinned.push(item);
      if (mode === "all" && (filed.has(item.remoteId!) || item.custom?.isPinned)) continue;
      dated.get(timeGroup(latest(item)))!.push(item);
    }
    return { pinned, dated, byId, visible };
  }, [items, mode, folders, starred, activity]);

  const selected = menu && "thread" in menu ? items.find((i) => i.id === menu.thread) : undefined;
  const folderIndex = menu && "folder" in menu ? folders.findIndex((f) => f.id === menu.folder) : -1;
  const selectedFolder = folders[folderIndex];
  const selectedId = selected?.remoteId;
  const favorite = !!selectedId && starred.includes(selectedId);
  const recent = recentAgents.flatMap((id) => presets?.filter((p) => p.id === id) || []);
  const close = () => setMenu(undefined);
  const move = (thread: string, target: string) => {
    update((o) => ({ ...o, folders: moveThread(o.folders, thread, target) }));
    setClosed((list) => list.filter((id) => id !== target));
    close();
  };
  const order = (from: string, to: string) => {
    update((o) => ({ ...o, folders: reorderFolders(o.folders, from, to) }));
    close();
  };

  function dropTarget(target: string) {
    return {
      onDragOver(e: DragEvent) {
        const types = e.dataTransfer.types;
        if (!types.includes(threadType) && !(target && types.includes(folderType))) return;
        e.preventDefault();
        e.currentTarget.classList.add("drop-target");
      },
      onDragLeave(e: DragEvent) {
        e.currentTarget.classList.remove("drop-target");
      },
      onDrop(e: DragEvent) {
        e.currentTarget.classList.remove("drop-target");
        const thread = e.dataTransfer.getData(threadType);
        const folder = e.dataTransfer.getData(folderType);
        if (thread && groups.byId.has(thread)) move(thread, target);
        if (folder && target) order(folder, target);
      },
    };
  }

  function act(task: () => Promise<void> | void) {
    setError("");
    close();
    void Promise.resolve()
      .then(task)
      .catch(() => setError("操作失败，请重试"));
  }

  function row(item: (typeof items)[number]) {
    const title = item.title || "新建对话";
    const archived = item.status === "archived";
    return (
      <div
        key={item.id}
        className="chat-thread"
        data-active={item.id === active}
        draggable={!archived}
        onDragStart={(e) => e.dataTransfer.setData(threadType, item.remoteId!)}
      >
        <button
          className="chat-link flex-1 min-w-0"
          title={title}
          onClick={() => {
            if (archived) {
              setMenu({ thread: item.id });
              return;
            }
            switchThread(item.id);
            dismiss();
          }}
        >
          {item.custom?.isPinned ? <Pin size={14} /> : <MessageSquare size={14} />}
          <span className="truncate">{title}</span>
          {starred.includes(item.remoteId!) && <Star size={12} fill="currentColor" />}
        </button>
        <button className="chat-icon" aria-label={"管理会话 " + title} onClick={() => setMenu({ thread: item.id })}>
          <Ellipsis size={16} />
        </button>
      </div>
    );
  }

  const item = selected && aui.threads().item({ id: selected.id });
  return (
    <aside className="chat-sidebar" aria-label="会话列表">
      <button
        className="chat-primary"
        onClick={() => {
          setMode("all");
          switchThread();
          dismiss();
        }}
      >
        <Plus size={17} />
        新对话
      </button>
      <button className="chat-link mt-2" aria-label="搜索会话" title="全文搜索 (Ctrl+Shift+F)" onClick={search}>
        <Search size={15} />
        搜索会话<kbd className="ml-auto text-[11px]">⇧ Ctrl F</kbd>
      </button>
      <div className="chat-tabs">
        <button aria-pressed={mode === "all"} onClick={() => setMode("all")}>
          全部
        </button>
        <button aria-pressed={mode === "stars"} onClick={() => setMode("stars")}>
          <Star size={13} />
          收藏
        </button>
        <button aria-pressed={mode === "archive"} onClick={() => setMode("archive")}>
          <Archive size={13} />
          归档
        </button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        {error && <p role="alert">{error}</p>}
        {mode === "all" && (
          <>
            {!!recent.length && <h3>最近使用的 Agent</h3>}
            {recent.map((p) => (
              <button
                key={p.id}
                className="chat-link"
                onClick={() => {
                  selectAgent(p.id);
                  dismiss();
                }}
              >
                <Bot size={15} />
                <span className="truncate">{p.name}</span>
              </button>
            ))}
            {!!groups.pinned.length && (
              <>
                <h3>置顶</h3>
                {groups.pinned.map(row)}
              </>
            )}
            <div className="flex items-center mt-2">
              <span className="chat-label flex-1">项目文件夹</span>
              <button className="chat-icon" aria-label="新建文件夹" onClick={() => setMenu({ folder: "" })}>
                <FolderPlus size={15} />
              </button>
            </div>
            {folders.map((f) => {
              const entries = f.threads.flatMap((id) => groups.byId.get(id) || []);
              const expanded = !closed.includes(f.id);
              return (
                <div key={f.id}>
                  <div className="chat-thread" {...dropTarget(f.id)}>
                    <button
                      draggable
                      onDragStart={(e) => e.dataTransfer.setData(folderType, f.id)}
                      aria-expanded={expanded}
                      className="chat-link flex-1 min-w-0"
                      onClick={() => setClosed((prev) => (expanded ? [...prev, f.id] : prev.filter((id) => id !== f.id)))}
                    >
                      <Folder size={15} />
                      <span className="truncate">{f.name}</span>
                      <small>{entries.length}</small>
                      <ChevronDown size={12} className={expanded ? "" : "-rotate-90"} />
                    </button>
                    <button className="chat-icon" aria-label={"管理文件夹 " + f.name} onClick={() => setMenu({ folder: f.id })}>
                      <Ellipsis size={15} />
                    </button>
                  </div>
                  {expanded && <div className="pl-3">{entries.map(row)}</div>}
                </div>
              );
            })}
            {!!folders.length && (
              <div className="chat-label py-2" {...dropTarget("")}>
                拖到此处移出项目
              </div>
            )}
          </>
        )}
        {Array.from(
          groups.dated,
          ([label, rows]) =>
            !!rows.length && (
              <section key={label}>
                <h3>{label}</h3>
                {rows.map(row)}
              </section>
            ),
        )}
        {loading ? (
          <p role="status">正在加载会话…</p>
        ) : failed ? (
          <button className="chat-link" onClick={() => act(() => aui.threads().reload())}>
            加载失败，点击重试
          </button>
        ) : (
          !groups.visible.length && <p>暂无{mode === "archive" ? "归档" : mode === "stars" ? "收藏" : "历史"}会话</p>
        )}
        {more && !loading && (
          <button className="chat-link" onClick={() => act(() => aui.threads().loadMore())}>
            加载更多会话
          </button>
        )}
      </div>
      <button className="chat-link mt-2" onClick={() => input.current?.click()}>
        <Upload size={14} />
        导入 JSON
      </button>
      <input
        ref={input}
        type="file"
        accept=".json,application/json"
        hidden
        onChange={(e) => {
          const file = e.target.files?.[0];
          if (file) importJson(file);
          e.target.value = "";
        }}
      />

      {menu && "folder" in menu && (
        <ChatDialog title={selectedFolder ? "管理文件夹" : "新建文件夹"} close={close} variant="compact">
          <form
            className="flex gap-2 mb-2"
            onSubmit={(e) => {
              e.preventDefault();
              const name = String(new FormData(e.currentTarget).get("name")).trim();
              if (!name) return;
              const id = selectedFolder?.id || crypto.getRandomValues(new Uint32Array(3)).join("-");
              update((o) => ({
                ...o,
                folders: selectedFolder
                  ? o.folders.map((f) => (f.id === id ? { ...f, name } : f))
                  : [...o.folders, { id, name, threads: [] }],
              }));
              close();
            }}
          >
            <input
              className="chat-field flex-1"
              data-initial
              name="name"
              required
              pattern=".*\S.*"
              maxLength={60}
              aria-label="文件夹名称"
              defaultValue={selectedFolder?.name}
            />
            <button className="chat-primary">保存</button>
          </form>
          {selectedFolder && (
            <>
              <button
                className="chat-link"
                disabled={!folderIndex}
                onClick={() => order(selectedFolder.id, folders[folderIndex - 1].id)}
              >
                <ArrowUp size={15} />
                上移
              </button>
              <button
                className="chat-link"
                disabled={folderIndex === folders.length - 1}
                onClick={() => order(selectedFolder.id, folders[folderIndex + 1].id)}
              >
                <ArrowDown size={15} />
                下移
              </button>
              <button
                className="chat-link"
                onClick={() => {
                  update((o) => ({ ...o, folders: o.folders.filter((f) => f.id !== selectedFolder.id) }));
                  close();
                }}
              >
                <Trash2 size={15} />
                移除文件夹，保留会话
              </button>
            </>
          )}
        </ChatDialog>
      )}

      {item && selected && selectedId && (
        <ChatDialog title={selected.title || "管理会话"} close={close} variant="compact">
          <form
            className="flex gap-2 mb-2"
            onSubmit={(e) => {
              e.preventDefault();
              const title = String(new FormData(e.currentTarget).get("title")).trim();
              if (title) act(() => item.rename(title));
            }}
          >
            <input
              data-initial
              name="title"
              className="chat-field flex-1"
              required
              pattern=".*\S.*"
              aria-label="会话标题"
              defaultValue={selected.title}
              maxLength={255}
            />
            <button className="chat-icon" aria-label="保存标题">
              <Pencil size={15} />
            </button>
          </form>
          <button
            className="chat-link"
            onClick={() => act(() => item.updateCustom({ ...item.getState().custom, isPinned: !selected.custom?.isPinned }))}
          >
            <Pin size={15} />
            {selected.custom?.isPinned ? "取消置顶" : "置顶"}
          </button>
          <button
            className="chat-link"
            onClick={() => {
              update((o) => ({
                ...o,
                starred: favorite ? o.starred.filter((id) => id !== selectedId) : [selectedId, ...o.starred],
              }));
              close();
            }}
          >
            <Star size={15} />
            {favorite ? "取消收藏" : "收藏会话"}
          </button>
          <label className="chat-link">
            <Folder size={15} />
            移至
            <select
              className="chat-field flex-1"
              aria-label="移至文件夹"
              value={folders.find((f) => f.threads.includes(selectedId))?.id || ""}
              onChange={(e) => move(selectedId, e.target.value)}
            >
              <option value="">未分组</option>
              {folders.map((f) => (
                <option key={f.id} value={f.id}>
                  {f.name}
                </option>
              ))}
            </select>
          </label>
          {selected.status === "archived" ? (
            <button
              className="chat-link"
              onClick={() =>
                act(async () => {
                  await item.unarchive();
                  setMode("all");
                })
              }
            >
              <ArchiveRestore size={15} />
              恢复会话
            </button>
          ) : (
            <button className="chat-link" disabled={selected.isRunning} onClick={() => act(() => item.archive())}>
              <Archive size={15} />
              归档会话
            </button>
          )}
          <button
            className="chat-link"
            onClick={() =>
              act(async () => {
                const md = await exportServerConversationMarkdown(selectedId);
                const link = document.createElement("a");
                link.href = URL.createObjectURL(new Blob([md], { type: "text/markdown;charset=utf-8" }));
                link.download = (selected.title || selectedId).replace(/[^\w\u4e00-\u9fa5-]+/g, "_") + ".md";
                link.click();
                URL.revokeObjectURL(link.href);
              })
            }
          >
            <Download size={15} />
            导出 Markdown
          </button>
          <button
            className="chat-link text-rose-600"
            disabled={selected.isRunning}
            onClick={() => {
              if (window.confirm("永久删除此会话及所有分支？"))
                act(async () => {
                  await item.delete();
                  update((o) => ({
                    ...o,
                    folders: moveThread(o.folders, selectedId, ""),
                    starred: o.starred.filter((id) => id !== selectedId),
                  }));
                });
            }}
          >
            <Trash2 size={15} />
            删除会话
          </button>
        </ChatDialog>
      )}
    </aside>
  );
});
