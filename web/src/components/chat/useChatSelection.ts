import { useCallback, useLayoutEffect, useMemo, useState, type RefObject } from "react";
import { useAui, useAuiState } from "@assistant-ui/react";
import type { ServerChatPreset } from "../../api/client";
import type { CatalogModel } from "../../lib/models";
import type { ChatRuntimeConfig } from "../../lib/chat/chatModelAdapter";
import { planContext } from "../../lib/chat/contextPlan";
import { agentPrompt } from "../../lib/chat/agents";
import { hasChatFiles, isReadableTextFile } from "../../lib/chat/attachments";
import {
  buildRows, checkSelection, consumeChoice, effectiveChoice, modelKey, withRecent,
  type ModelChoice, type PendingChoice,
} from "../../lib/chat/modelPreferences";
import { useModelPreferences } from "../../lib/chat/useModelPreferences";

export type PickerTarget = {
  anchor: HTMLElement;
  retry?: (choice: ModelChoice) => void;
  retryImages?: boolean;
};

export function useChatSelection(base: ChatRuntimeConfig, runtime: RefObject<ChatRuntimeConfig>,
  presets: ServerChatPreset[] | undefined, legacyCustom: string[], media: CatalogModel[], accessError?: string) {
  const aui = useAui();
  const threadId = useAuiState(s => s.threadListItem.id);
  const saved = useAuiState(s => s.threadListItem.custom);
  // assistant-ui 异步提交自定义元数据。连续切换模型和 Agent 时必须合并尚未反映到订阅的字段。
  const [writing, setWriting] = useState<{ threadId: string; fields: Record<string, unknown> }>();
  const custom = writing?.threadId === threadId ? writing.fields : saved;
  const { model, modelProvider: provider, presetId } = custom || {};
  const activePresetId = typeof presetId === "string" ? presetId : "";
  const activePreset = presets?.find(p => p.id === activePresetId);
  const { prefs, change, ready, temporary } = useModelPreferences(base.apiKey, legacyCustom);
  const [pending, setPending] = useState<Record<string, PendingChoice | undefined>>({});
  const [picker, setPicker] = useState<PickerTarget>();
  const [saveError, setSaveError] = useState("");
  const pendingKey = JSON.stringify([threadId, activePresetId]);
  const once = pending[pendingKey];

  useLayoutEffect(() => { setPicker(undefined); setSaveError(""); }, [threadId, activePresetId, base.apiKey]);
  useLayoutEffect(() => { setPending({}); }, [base.apiKey]);

  // 仅在分支末端变化时检查历史附件，打字和流式正文更新不扫描长会话。
  const tail = useAuiState(s => s.thread.messages.at(-1)?.id);
  const settings = activePreset?.settings;
  const memory = settings?.memory;
  const historyImages = useMemo(() => hasChatFiles(planContext(aui.thread().getState().messages, memory, base.contextRules, true).messages),
    [aui, threadId, tail, memory, base.contextRules]);
  const draftImages = useAuiState(s => s.composer.attachments.some(a => a.type === "image" ||
    (a.file ? !isReadableTextFile(a.file) : a.content?.some(p => p.type === "image" || p.type === "file"))));
  const legacy = prefs.agents[activePresetId];
  const requirements = settings ?? legacy;
  const rows = useMemo(
    () => accessError ? [] : buildRows(base.catalog, base.availableChatModels, prefs.custom, media),
    [accessError, base.catalog, base.availableChatModels, prefs.custom, media],
  );
  const unavailable = accessError || (!ready ? "正在读取模型偏好" : activePresetId && !activePreset
    ? (presets ? "角色预设不可用，请切换 Agent" : "正在读取角色预设") : undefined);
  const needs = useMemo(() => ({ images: !!requirements?.images, tools: !!requirements?.tools }), [requirements]);
  const policy = useMemo(() => ({ rows, prefs, needs, unavailable, requireAvailable: !!settings }), [rows, prefs, needs, unavailable, settings]);
  const pickerPolicy = { ...policy, needs: { ...needs, images: needs.images || (picker?.retry
    ? !!picker.retryImages : historyImages || draftImages) } };
  const session = typeof model === "string" && model ? { id: model, provider: typeof provider === "string" && provider || undefined } : undefined;
  const selection = effectiveChoice(once?.choice, session, activePreset?.default_model, prefs.defaultChoice,
    settings ? settings.provider : activePreset?.default_model === "auto" ? legacy?.autoProvider : undefined);
  const choice = { id: selection.model, provider: selection.provider };
  const checked = checkSelection(pickerPolicy, choice);

  const onSuccess = useCallback((used: ModelChoice, token?: string) => {
    if (token) setPending(prev => ({ ...prev, [pendingKey]: consumeChoice(prev[pendingKey], token) }));
    change(prev => withRecent(prev, modelKey(used)));
  }, [change, pendingKey]);
  const config = useMemo<ChatRuntimeConfig>(() => ({
    ...base, ...selection, policy, memory, routingScope: JSON.stringify([pendingKey, activePreset?.revision]), onceToken: once?.token, onSuccess,
    systemPrompt: activePreset?.system_prompt ? agentPrompt(activePreset) : base.systemPrompt,
  }), [base, selection.model, selection.provider, selection.source, selection.autoSwitchModel,
    policy, memory, pendingKey, once, onSuccess, activePreset]);

  useLayoutEffect(() => { runtime.current = config; }, [runtime, config]);

  function updateSession(fields: Record<string, unknown>) {
    const item = aui.threadListItem();
    setSaveError("");
    const next = { threadId, fields: { ...item.getState().custom, ...custom, ...fields } };
    setWriting(next);
    void Promise.resolve(item.updateCustom(next.fields)).catch(() => {
      if (aui.threadListItem().getState().id === threadId) setSaveError("会话设置保存失败，请重新选择");
    }).finally(() => setWriting(prev => prev === next ? undefined : prev));
  }
  function choose(next?: ModelChoice, onlyOnce?: boolean) {
    setPicker(undefined);
    if (picker?.retry) {
      if (next) picker.retry(next);
      return;
    }
    const value = onlyOnce && next ? { choice: next, token: crypto.getRandomValues(new Uint32Array(4)).join("-") } : undefined;
    setPending(prev => ({ ...prev, [pendingKey]: value }));
    if (!value) updateSession({ model: next?.id || "", modelProvider: next?.provider || "", inheritModel: !next });
  }
  function selectPreset(presetId: string) {
    if (activePresetId === presetId) return;
    setPending(prev => ({ ...prev, [pendingKey]: undefined }));
    updateSession({ presetId });
  }

  return { config, choice, conflict: checked.conflict, policy: pickerPolicy, activePresetId, activePreset,
    picker, setPicker, selectPreset, choose, change, temporary, once: !!once, saveError };
}
