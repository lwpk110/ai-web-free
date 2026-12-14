import { memo, useLayoutEffect, useMemo, useRef, useState, type ComponentProps } from "react";
import { ThreadPrimitive, useAui, useAuiState } from "@assistant-ui/react";
import { historyLayout, type HistoryAnchor } from "../../lib/chat/historyLayout";

type Props = {
  components: ComponentProps<typeof ThreadPrimitive.MessageByIndex>["components"];
  full: boolean;
  threadId: string;
  positions: Map<string, HistoryAnchor>;
  target?: string;
  onLocated: (found: boolean) => void;
};

function rowFor(node: Node | null) {
  return (node instanceof Element ? node : node?.parentElement)?.closest<HTMLElement>("[data-chat-id]");
}

export const HistoryWindow = memo(function HistoryWindow({
  components,
  full,
  threadId,
  positions,
  target,
  onLocated,
}: Props) {
  const aui = useAui();
  const count = useAuiState((s) => s.thread.messages.length);
  const first = useAuiState((s) => s.thread.messages[0]?.id);
  const head = useAuiState((s) => s.thread.messages.at(-1)?.id);
  const running = useAuiState((s) => s.thread.isRunning);
  const loading = useAuiState((s) => s.thread.isLoading);
  // 持久 ID 决定祖先路径。流式正文变化时不重建整条分支的索引。
  const ids = useMemo(
    () =>
      aui
        .thread()
        .getState()
        .messages.map((m) => m.id),
    [aui, count, first, head],
  );
  const anchor = useRef(positions.get(threadId));
  // 只带回锚点行的实测高度，否则超长回复中间的偏移会被估计高度截短。
  const [heights] = useState(() => {
    const saved = positions.get(threadId);
    return new Map<string, number>(saved ? [[saved.id, saved.height]] : []);
  });
  const [revision, measure] = useState(0);
  const layout = useMemo(() => historyLayout(ids, heights), [ids, revision]);
  const list = useRef<HTMLDivElement>(null);
  const lastTop = useRef(0);
  const previous = useRef<typeof layout | undefined>(undefined);
  const [following, follow] = useState(!anchor.current);
  const [range, setRange] = useState({ start: Math.max(0, count - 14), end: count });
  const [selected, setSelected] = useState<string[]>([]);
  const [active, setActive] = useState<string[]>([]);
  const virtual = !full && count > 40 && typeof ResizeObserver !== "undefined";

  useLayoutEffect(() => {
    if (count) for (const id of heights.keys()) if (!layout.indices.has(id)) heights.delete(id);
  }, [ids]);

  useLayoutEffect(() => {
    const root = list.current!;
    function selection() {
      const sel = document.getSelection();
      const a = rowFor(sel?.anchorNode ?? null);
      const b = rowFor(sel?.focusNode ?? null);
      if (!sel?.isCollapsed && a && b && root.contains(a) && root.contains(b)) {
        setSelected([a.dataset.chatId!, b.dataset.chatId!]);
      } else setSelected((old) => (old.length ? [] : old));
    }
    document.addEventListener("selectionchange", selection);
    return () => document.removeEventListener("selectionchange", selection);
  }, []);

  useLayoutEffect(() => {
    if (!count || loading || !target) return;
    if (layout.indices.has(target)) {
      anchor.current = layout.capture(layout.offsets[layout.indices.get(target)!]);
      onLocated(true);
      return;
    }
    const thread = aui.thread();
    if (!running && thread.export().messages.some((item) => item.message.id === target)) {
      thread.message({ index: 0 }).switchToBranch({ branchId: target });
    } else onLocated(false);
  }, [target, loading, ids, onLocated]);

  useLayoutEffect(() => {
    const root = list.current!;
    const el = root.parentElement!;
    let inset = parseFloat(getComputedStyle(el).paddingTop);
    let previousStart = -1;
    let previousEnd = -1;
    if (!count) return;
    const update = () => {
      if (!el.clientHeight) return;
      lastTop.current = el.scrollTop;
      const top = el.scrollTop - inset;
      const bottom = el.scrollHeight - el.scrollTop - el.clientHeight <= 3;
      anchor.current = bottom ? undefined : layout.capture(top);
      positions.delete(threadId);
      if (anchor.current) positions.set(threadId, anchor.current);
      if (positions.size > 24) positions.delete(positions.keys().next().value!);
      follow(bottom);
      const start = layout.at(top - 640);
      const end = layout.at(top + el.clientHeight + 640) + 1;
      if (previousStart === start && previousEnd === end) return;
      previousStart = start;
      previousEnd = end;
      // 输入框、灯箱与有状态卡片随交互结束释放。只在窗口边界变化时检查已挂载行。
      if (virtual) {
        const keep = new Set<string>();
        for (const item of root.querySelectorAll("textarea, [role=dialog], [data-chat-persist], :focus")) {
          const id = rowFor(item)?.dataset.chatId;
          if (id) keep.add(id);
        }
        setActive((old) => (old.length === keep.size && old.every((id) => keep.has(id)) ? old : [...keep]));
      }
      setRange((prev) => (prev.start === start && prev.end === end ? prev : { start, end }));
    };
    const restore = () => {
      if (!el.clientHeight) return;
      // 用户拖动滚动条/按 End 后，前一帧的高度更新可能先于 scroll 事件提交。
      // 此时按旧布局读取新位置，避免过期锚点把用户拉回原处。
      if (!target && previous.current && el.scrollTop !== lastTop.current) {
        anchor.current = el.scrollHeight - el.scrollTop - el.clientHeight <= 3
          ? undefined
          : previous.current.capture(el.scrollTop - inset);
      }
      previous.current = layout;
      el.scrollTop = anchor.current ? layout.restore(anchor.current) + inset : el.scrollHeight;
      update();
    };
    restore();
    // 写入 scrollTop 的异步事件可能晚于下一批文本布局，不能将新增高度误判为用户上翻。
    const onScroll = () => {
      if (el.scrollTop !== lastTop.current) update();
    };
    el.addEventListener("scroll", onScroll, { passive: true });
    const observer =
      typeof ResizeObserver === "undefined"
        ? undefined
        : new ResizeObserver(() => {
            inset = parseFloat(getComputedStyle(el).paddingTop);
            restore();
          });
    observer?.observe(el);
    return () => {
      el.removeEventListener("scroll", onScroll);
      observer?.disconnect();
    };
  }, [layout, full, target, threadId, positions, virtual]);

  const indices = new Set<number>();
  for (let i = virtual ? range.start : 0; i < (virtual ? Math.min(count, range.end) : count); i++) indices.add(i);
  if (running && count) indices.add(count - 1);
  for (const id of active) {
    const idx = id && layout.indices.get(id);
    if (typeof idx === "number") indices.add(idx);
  }
  const [a, b] = selected.map((id) => layout.indices.get(id));
  if (a !== undefined && b !== undefined) {
    for (let i = Math.min(a, b); i <= Math.max(a, b); i++) indices.add(i);
  }
  const rows = [...indices].sort((x, y) => x - y);

  useLayoutEffect(() => {
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver((entries) => {
      let changed = false;
      for (const entry of entries) {
        const id = (entry.target as HTMLElement).dataset.chatId!;
        const height = entry.contentRect.height;
        if ((height > 0 || entry.target.getClientRects().length > 0) && heights.get(id) !== height) {
          heights.set(id, height);
          changed = true;
        }
      }
      if (changed) measure((v) => v + 1);
    });
    for (const row of list.current!.children) observer.observe(row);
    return () => observer.disconnect();
  }, [ids, rows.join(",")]);

  function goToEnd() {
    const el = list.current!.parentElement!;
    anchor.current = undefined;
    el.scrollTop = el.scrollHeight;
    el.focus({ preventScroll: true });
  }

  // 保留正常文档流，图片刚完成解码、ResizeObserver 还未回调时相邻行也不会重叠。
  const last = rows.at(-1);
  const tail = last === undefined ? layout.total : layout.total - layout.offsets[last + 1];
  return (
    <>
      <div
        ref={list}
        style={virtual ? { display: "flow-root", paddingBottom: tail } : undefined}
        onClickCapture={(e) => {
          // 表单、动作结果及工具查询留在所属消息实例，滚出窗口再回来不能重新执行。
          (e.target as Element).closest(".openui-scope")?.setAttribute("data-chat-persist", "");
        }}
      >
        {rows.map((index, slot) => (
          <div
            key={ids[index]}
            data-chat-id={ids[index]}
            style={
              virtual
                ? { marginTop: layout.offsets[index] - (slot ? layout.offsets[rows[slot - 1] + 1] : 0) }
                : undefined
            }
          >
            <ThreadPrimitive.MessageByIndex index={index} components={components} />
          </div>
        ))}
      </div>
      <div className="chat-bottom-slot">
        <button type="button" className="chat-bottom" disabled={following} onClick={goToEnd}>
          ↓ 回到最新
        </button>
      </div>
    </>
  );
});
