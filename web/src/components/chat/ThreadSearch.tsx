import { useEffect, useRef, useState } from "react";
import { useAui } from "@assistant-ui/react";
import { MessageSquare, Search } from "lucide-react";
import { fetchServerConversations, searchServerChat, type ServerSearchHit } from "../../api/client";
import { ChatDialog } from "./ChatDialog";

export function ThreadSearch({
  close,
  reference,
  locate,
}: {
  locate: (thread: string, message: string) => void;
  close: () => void;
  reference?: (hit: ServerSearchHit) => void;
}) {
  const aui = useAui();
  const [query, setQuery] = useState("");
  const [hits, setHits] = useState<ServerSearchHit[]>([]);
  const [error, setError] = useState("");
  const [searching, setSearching] = useState(false);
  const [retry, setRetry] = useState(0);
  const list = useRef<HTMLDivElement>(null);
  const q = query.trim();

  useEffect(() => {
    let cancelled = false;
    setError("");
    setHits([]);
    setSearching(!!q);
    if (!q) return;
    const timer = window.setTimeout(async () => {
      try {
        const [messages, titles] = await Promise.all([
          searchServerChat(q, 25),
          reference ? undefined : fetchServerConversations(1, 10, q),
        ]);
        if (cancelled) return;
        const snippets = messages.hits || [];
        const threads = (titles?.conversations || []).filter(
          (c) => !snippets.some((hit) => hit.conversation_id === c.id),
        );
        setHits([
          ...threads.map((c) => ({
            conversation_id: c.id,
            conversation_title: c.title,
            message_id: "",
            role: "",
            snippet: "",
            created_at: c.updated_at,
          })),
          ...snippets,
        ]);
      } catch {
        if (!cancelled) setError("搜索失败，请重试");
      } finally {
        if (!cancelled) setSearching(false);
      }
    }, 240);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [q, retry, !!reference]);

  function choose(hit: ServerSearchHit) {
    if (reference) reference(hit);
    else {
      locate(hit.conversation_id, hit.message_id);
      aui.threads().switchToThread(hit.conversation_id, { unarchive: false });
    }
    close();
  }

  return (
    <ChatDialog title={reference ? "引用历史片段" : "搜索会话"} close={close}>
      <div
        ref={list}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing || e.keyCode === 229 || !hits.length) return;
          const rows = Array.from(list.current!.querySelectorAll<HTMLButtonElement>("button[data-hit]"));
          const index = rows.indexOf(e.target as HTMLButtonElement);
          if (e.key === "Enter" && index < 0) {
            e.preventDefault();
            choose(hits[0]);
          }
          if (e.key === "ArrowDown" || e.key === "ArrowUp") {
            e.preventDefault();
            rows[e.key === "ArrowDown" ? (index + 1) % rows.length : index < 1 ? rows.length - 1 : index - 1]?.focus();
          }
        }}
      >
        <label className="flex items-center gap-2 chat-field">
          <Search size={16} />
          <input
            data-initial
            className="min-w-0 flex-1 outline-none"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={reference ? "搜索消息，点击引用所显示的片段" : "搜索会话标题或历史消息"}
          />
        </label>
        <div className="mt-2 max-h-[50dvh] overflow-y-auto">
          {error ? (
            <button className="chat-link" onClick={() => setRetry((v) => v + 1)}>
              {error}
            </button>
          ) : (
            !hits.length && (
              <p role="status" className="p-4 text-center z-text-sec">
                {searching
                  ? "正在搜索…"
                  : q
                    ? "没有匹配的结果"
                    : reference
                      ? "只引用选中的文字，不包含附件和其他消息。"
                      : "输入关键词以搜索所有历史消息"}
              </p>
            )
          )}
          {hits.map((hit) => (
            <button
              key={JSON.stringify([hit.conversation_id, hit.message_id])}
              data-hit
              onClick={() => choose(hit)}
              className="chat-link"
            >
              <MessageSquare size={15} />
              <span className="min-w-0">
                <strong className="block truncate">{hit.conversation_title}</strong>
                <span className="block z-text-sec break-all">{hit.snippet}</span>
              </span>
            </button>
          ))}
        </div>
      </div>
    </ChatDialog>
  );
}
