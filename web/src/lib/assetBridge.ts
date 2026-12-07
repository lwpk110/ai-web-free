import {
  recordUserAssetUse,
  type AssetParentSummary,
  type PromptVariable,
  type UserAsset,
} from "../api/client";

export type AssetDispatchTarget = "image" | "video" | "tts" | "drama" | "chat";

export type AssetDispatchAction =
  | "auto"
  | "prompt"
  | "reference"
  | "bundle"
  | "system_prompt"
  | "voice"
  | "character"
  | "scene"
  | "prop"
  | "script";

export interface AssetDispatchPayload {
  target: AssetDispatchTarget;
  action: AssetDispatchAction;
  asset: UserAsset;
  dispatchedAt: number;
}

export const ASSET_DISPATCH_EVENT = "ai-web-free:asset-dispatch";
const STORAGE_PREFIX = "ai_web_free_asset_dispatch_";

export function parseAssetVariables(asset?: UserAsset | null): PromptVariable[] {
  if (!asset?.variables_json) return [];
  try {
    const parsed = JSON.parse(asset.variables_json);
    return Array.isArray(parsed) ? (parsed as PromptVariable[]) : [];
  } catch {
    return [];
  }
}

export function parseAssetMeta(asset?: UserAsset | null): Record<string, unknown> {
  if (!asset?.meta_json) return {};
  try {
    const parsed = JSON.parse(asset.meta_json);
    return parsed && typeof parsed === "object" && !Array.isArray(parsed)
      ? (parsed as Record<string, unknown>)
      : {};
  } catch {
    return {};
  }
}

export function resolveDefaultTargetForAsset(asset: UserAsset): AssetDispatchTarget {
  if (asset.type === "prompt") {
    switch (asset.sub_type) {
      case "video":
        return "video";
      case "chat_system":
        return "chat";
      default:
        return "image";
    }
  }
  if (asset.type === "image") return "image";
  if (asset.type === "video") return "video";
  if (asset.type === "audio") return "tts";
  if (asset.type === "character" || asset.type === "scene" || asset.type === "prop") return "drama";
  return "chat";
}

export function dispatchAssetToStudio(
  target: AssetDispatchTarget,
  asset: UserAsset,
  action: AssetDispatchAction = "auto",
  options?: { navigate?: boolean }
): void {
  const payload: AssetDispatchPayload = {
    target,
    action,
    asset,
    dispatchedAt: Date.now(),
  };

  try {
    window.sessionStorage.setItem(`${STORAGE_PREFIX}${target}`, JSON.stringify(payload));
  } catch {
    // ignore storage quota errors
  }

  window.dispatchEvent(
    new CustomEvent<AssetDispatchPayload>(ASSET_DISPATCH_EVENT, { detail: payload })
  );

  if (asset.id) {
    void recordUserAssetUse(asset.id).catch(() => {});
  }

  if (options?.navigate !== false) {
    window.location.hash = `#/${target}`;
  }
}

export function consumePendingAssetDispatch(
  target: AssetDispatchTarget
): AssetDispatchPayload | null {
  try {
    const key = `${STORAGE_PREFIX}${target}`;
    const raw = window.sessionStorage.getItem(key);
    if (!raw) return null;
    window.sessionStorage.removeItem(key);
    const parsed = JSON.parse(raw) as AssetDispatchPayload;
    if (parsed && parsed.target === target && parsed.asset) {
      return parsed;
    }
  } catch {
    // ignore parse errors
  }
  return null;
}

export function buildAssetFromParentSummary(
  parent: AssetParentSummary,
  childImage?: UserAsset
): UserAsset {
  return {
    id: parent.id,
    type: parent.type,
    sub_type: parent.sub_type,
    title: parent.title,
    content: parent.content,
    content_zh: parent.content_zh,
    negative_prompt: parent.negative_prompt,
    variables_json: parent.variables_json,
    meta_json: parent.meta_json,
    cover_url: childImage?.url || parent.cover_url,
    url: childImage?.url,
    is_pinned: false,
    is_favorite: true,
    source: "vault",
    file_size: childImage?.file_size || 0,
    use_count: 0,
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
  };
}
