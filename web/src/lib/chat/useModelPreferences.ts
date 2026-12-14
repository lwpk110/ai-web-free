import { useCallback, useEffect, useRef, useState } from "react";
import { getStoredAdminToken } from "../../api/client";
import { loadPreferences, parsePreferences, preferenceKey, type ModelPreferences } from "./modelPreferences";

const empty = parsePreferences(null);
export type ChangePreferences = (change: (prev: ModelPreferences) => ModelPreferences) => void;

export function useModelPreferences(apiKey: string | undefined, legacyCustom: string[]) {
  const admin = getStoredAdminToken();
  const authorization = apiKey?.trim() || "";
  const [current, setCurrent] = useState<{
    admin: string; authorization: string; key: string; prefs: ModelPreferences; temporary: boolean; changed?: boolean;
  }>();
  const legacyRef = useRef(legacyCustom);
  const active = current?.authorization === authorization && current.admin === admin ? current : undefined;

  useEffect(() => {
    let cancelled = false;
    const load = async () => {
      try {
        const key = await preferenceKey(location.pathname, admin, authorization);
        if (cancelled) return;
        const prefs = loadPreferences(localStorage, key, authorization ? undefined : {
          model: sessionStorage.getItem("ai_web_free_chat_model"), custom: legacyRef.current,
        });
        setCurrent({ admin, authorization, key, prefs, temporary: false });
      } catch {
        // 非安全上下文没有 Web Crypto，存储受限时也不能退回共享的默认键。
        if (!cancelled) setCurrent({ admin, authorization, key: "", prefs: empty, temporary: true });
      }
    };
    void load();
    return () => { cancelled = true; };
  }, [admin, authorization]);

  useEffect(() => {
    if (!active?.changed || active.temporary) return;
    try {
      localStorage.setItem(active.key, JSON.stringify(active.prefs));
    } catch {
      setCurrent(prev => prev === active ? { ...prev, temporary: true } : prev);
    }
  }, [active]);

  const change = useCallback<ChangePreferences>((update) => {
    // 已切换工作空间时，旧的流式回调不能改写新工作空间的最近使用。
    setCurrent(prev => prev && prev.admin === admin && prev.authorization === authorization
      ? { ...prev, changed: true, prefs: update(prev.prefs) } : prev);
  }, [authorization, admin]);
  return { prefs: active?.prefs ?? empty, change, ready: !!active, temporary: active?.temporary };
}
