export type ChatSource = "session" | "agent" | "global" | "override" | "classifier" | "intent";

export type ChatModelKind = "image" | "audio" | "custom" | "legacy";

export interface ChatCatalogItem {
  id: string;
  display_name: string;
  provider: string;
  kind?: ChatModelKind;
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

export function eligibleChatModels(items: ChatCatalogItem[], images: boolean, tools = false) {
  return items.filter((item) =>
    !item.kind && item.availability === "available" && (!images || item.capabilities.images) && (!tools || item.capabilities.tools)
  ).map((item) => item.id);
}

const reasons: Record<string, string> = {
  model_not_allowed: "授权范围不允许",
  wrong_modality: "不支持对话",
  login_required: "需要登录账号",
  rate_limited: "请求受限",
  permission_unknown: "权限待确认",
  unsupported_channel: "主对话未接入",
  unsupported_model: "当前渠道不支持",
  no_account: "暂无可用账号",
  cooldown: "限流冷却中",
  model_cooldown: "模型冷却中",
  image_plan_required: "当前方案不含生图额度",
  image_quota_exhausted: "生图额度已用尽",
};

export function chatModelReason(item: ChatCatalogItem) {
  return reasons[item.reason] || item.reason || (item.availability === "unknown" ? "权限待确认" : "不可用");
}

export function chatModelLabel(item: ChatCatalogItem) {
  const reason = item.availability === "available" ? "" : chatModelReason(item);
  return [item.display_name || item.id, item.alias ? "别名" : "", reason].filter(Boolean).join(" · ");
}
