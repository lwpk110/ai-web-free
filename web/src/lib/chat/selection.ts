export type ChatSource = "session" | "agent" | "global" | "override" | "classifier" | "intent";

export interface ChatCatalogItem {
  id: string;
  display_name: string;
  provider: string;
  alias?: boolean;
  availability: "available" | "unknown" | "unavailable";
  reason: string;
  capabilities: { images: boolean; tools: boolean; context_tokens?: number };
}

export function resolveSelection(
  override?: string,
  session?: string,
  agent?: string,
  global = "auto",
) {
  const values = { override, session, agent, global };
  for (const source of ["override", "session", "agent", "global"] as const) {
    const model = values[source]?.trim();
    if (model) return { model, source, autoSwitchModel: model === "auto" };
  }
  return { model: "auto", source: "global" as const, autoSwitchModel: true };
}

export function eligibleChatModels(items: ChatCatalogItem[], images: boolean) {
  return items.filter((item) =>
    item.availability === "available" && (!images || item.capabilities.images)
  ).map((item) => item.id);
}

const reasons: Record<string, string> = {
  permission_unknown: "权限待确认",
  unsupported_channel: "主对话未接入",
  unsupported_model: "当前渠道不支持",
  no_account: "暂无可用账号",
  cooldown: "限流冷却中",
  model_cooldown: "模型冷却中",
};

export function chatModelLabel(item: ChatCatalogItem) {
  const reason = reasons[item.reason] || (item.availability === "unavailable" ? "不可用" : "");
  return [item.display_name || item.id, item.alias ? "别名" : "", reason].filter(Boolean).join(" · ");
}
