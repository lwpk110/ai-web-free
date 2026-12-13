import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ExternalLink, Loader2, RefreshCw, ShieldCheck } from "lucide-react";
import {
  fetchAccountModelPermissions,
  updateAccountModelPermissions,
  type ModelPermission,
} from "../../api/client";
import { DASHSCOPE_WORKSPACE_MODELS_URL } from "../DashscopeApiKeyGuide";

const MAX_BATCH = 20;

interface Props {
  accountId: string;
  onNotice: (notice: { type: "info" | "success" | "error"; text: string }) => void;
}

export const DashscopeModelPermissionsPanel: React.FC<Props> = ({ accountId, onNotice }) => {
  const [scope, setScope] = useState<"AUTHORIZED" | "AUTHORIZABLE">("AUTHORIZED");
  const [search, setSearch] = useState("");
  const [appliedSearch, setAppliedSearch] = useState("");
  const [items, setItems] = useState<ModelPermission[]>([]);
  const [total, setTotal] = useState(0);
  const [workspaceId, setWorkspaceId] = useState("");
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [draft, setDraft] = useState<Record<string, boolean>>({});

  const load = useCallback(
    async (queryOverride?: string) => {
      const q = (queryOverride !== undefined ? queryOverride : search).trim();
      setLoading(true);
      setError("");
      try {
        const page = await fetchAccountModelPermissions("dashscope", accountId, scope, q);
        setItems(page.permissions || []);
        setTotal(page.total || 0);
        setWorkspaceId(page.workspace_id || "");
        setAppliedSearch(q);
        setDraft({});
      } catch (e) {
        setItems([]);
        setTotal(0);
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        setLoading(false);
      }
    },
    [accountId, scope, search]
  );

  const prevAccountIdRef = useRef(accountId);

  useEffect(() => {
    if (prevAccountIdRef.current !== accountId) {
      prevAccountIdRef.current = accountId;
      setSearch("");
      setAppliedSearch("");
      void load("");
      return;
    }
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [accountId, scope]);

  const changes = useMemo(
    () =>
      items
        .filter((m) => m.model in draft && draft[m.model] !== m.inference)
        .map((m) => ({ model: m.model, inference: draft[m.model] })),
    [items, draft]
  );

  const handleSave = async () => {
    if (changes.length === 0) return;
    if (changes.length > MAX_BATCH) {
      onNotice({ type: "error", text: `单次最多变更 ${MAX_BATCH} 个模型，请分批保存` });
      return;
    }
    setSaving(true);
    try {
      const res = await updateAccountModelPermissions("dashscope", accountId, changes);
      onNotice({ type: "success", text: res.message || "模型权限已更新" });
      await load();
    } catch (e) {
      onNotice({ type: "error", text: e instanceof Error ? e.message : String(e) });
    } finally {
      setSaving(false);
    }
  };

  return (
    <div
      className="rounded-xl p-3 space-y-2"
      style={{ background: "var(--bg-input)", border: "1px solid var(--hairline)" }}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="text-[11px] font-medium z-text-muted flex items-center gap-1.5">
          <ShieldCheck size={12} />
          <span>模型调用权限{workspaceId ? `（业务空间 ${workspaceId}）` : "（当前 Key 所属业务空间）"}</span>
        </div>
        <a
          href={DASHSCOPE_WORKSPACE_MODELS_URL}
          target="_blank"
          rel="noopener noreferrer"
          className="inline-flex items-center gap-1 text-[11px] text-blue-500 hover:underline"
        >
          <span>控制台管理</span>
          <ExternalLink size={10} />
        </a>
      </div>

      <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
        {(
          [
            { k: "AUTHORIZED", label: "已启用" },
            { k: "AUTHORIZABLE", label: "全部可授权" },
          ] as const
        ).map((opt) => (
          <button
            key={opt.k}
            type="button"
            onClick={() => setScope(opt.k)}
            className={`px-2 py-0.5 rounded-lg border cursor-pointer ${
              scope === opt.k ? "p-chip-active font-medium" : "z-border z-surface z-ghost-btn"
            }`}
          >
            {opt.label}
          </button>
        ))}
        <input
          type="text"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") void load();
          }}
          placeholder="按模型名搜索，回车查询"
          className="flex-1 min-w-[120px] px-2 py-0.5 rounded-lg p-input text-[11px] focus:outline-none"
        />
        <button
          type="button"
          disabled={loading}
          onClick={() => void load()}
          className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border z-border z-surface z-ghost-btn cursor-pointer disabled:opacity-50"
        >
          <RefreshCw size={10} className={loading ? "animate-spin" : ""} />
          <span>刷新</span>
        </button>
      </div>

      {error ? (
        <div className="text-[11px] leading-relaxed space-y-1">
          <div className="break-words" style={{ color: "var(--pill-danger-text)" }}>
            {error}
          </div>
          <div className="z-text-muted">
            若当前 Key 无权修改，或对应默认业务空间（默认空间可直接调用全部模型），可前往百炼控制台「业务空间管理 → 模型列表」由超级管理员通过「模型调用」开关管理。
          </div>
        </div>
      ) : loading && items.length === 0 ? (
        <div className="flex items-center gap-1.5 text-[11px] z-text-muted">
          <Loader2 size={11} className="animate-spin" />
          <span>正在查询...</span>
        </div>
      ) : items.length === 0 ? (
        <div className="text-[11px] z-text-muted leading-relaxed">
          {scope === "AUTHORIZED"
            ? appliedSearch
              ? "没有匹配的已启用模型，可清空搜索词或切换到「全部可授权」查看。"
              : "当前业务空间暂无单独授权记录。若为默认业务空间，可直接调用全部模型；若为子业务空间，请切换到「全部可授权」勾选开通。"
            : "没有匹配的可授权模型。"}
        </div>
      ) : (
        <>
          <div className="text-[11px] z-text-muted font-mono-num">
            共 {total} 个{total > items.length ? `，显示前 ${items.length} 个，可搜索缩小范围` : ""}
          </div>
          <div className="max-h-56 overflow-y-auto space-y-0.5 pr-1">
            {items.map((m) => {
              const checked = m.model in draft ? draft[m.model] : m.inference;
              return (
                <label
                  key={m.model}
                  className="flex items-center gap-2 px-1.5 py-1 rounded-lg text-[11.5px] cursor-pointer hover:bg-black/5 dark:hover:bg-white/5"
                >
                  <input
                    type="checkbox"
                    checked={checked}
                    disabled={saving}
                    onChange={(e) => setDraft((d) => ({ ...d, [m.model]: e.target.checked }))}
                  />
                  <span className="font-mono-num z-text">{m.model}</span>
                  {m.name && m.name !== m.model && (
                    <span className="z-text-muted truncate">{m.name}</span>
                  )}
                </label>
              );
            })}
          </div>
          <div className="flex items-center justify-end gap-2 pt-1">
            {changes.length > 0 && (
              <span className="text-[11px] z-text-muted">待保存 {changes.length} 项</span>
            )}
            <button
              type="button"
              disabled={saving || changes.length === 0}
              onClick={() => void handleSave()}
              className="inline-flex items-center gap-1 px-3 py-1 rounded-lg z-primary-btn text-[11px] font-medium cursor-pointer disabled:opacity-50"
            >
              {saving && <Loader2 size={10} className="animate-spin" />}
              <span>保存权限变更</span>
            </button>
          </div>
        </>
      )}
    </div>
  );
};
