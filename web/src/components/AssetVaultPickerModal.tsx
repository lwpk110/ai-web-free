import React, { useEffect, useMemo, useState } from "react";
import { createPortal } from "react-dom";
import {
  BookmarkPlus,
  Check,
  ExternalLink,
  FileText,
  FolderOpen,
  Image as ImageIcon,
  Loader2,
  MapPin,
  Mic,
  Package,
  Paperclip,
  Pin,
  Search,
  Sparkles,
  Star,
  UserCircle2,
  Video,
  X,
} from "lucide-react";
import {
  createUserAsset,
  fetchUserAssets,
  recordUserAssetUse,
  type AssetCollection,
  type CreateUserAssetInput,
  type UserAsset,
  type UserAssetType,
} from "../api/client";
import { toThumbImageUrl } from "../lib/mediaUrl";

export const ASSET_TYPE_META: Record<
  UserAssetType,
  { label: string; icon: React.ComponentType<{ size?: number; className?: string }> }
> = {
  prompt: { label: "提示词", icon: Sparkles },
  image: { label: "图片", icon: ImageIcon },
  video: { label: "视频", icon: Video },
  audio: { label: "音频/音色", icon: Mic },
  character: { label: "角色设定", icon: UserCircle2 },
  scene: { label: "场景设定", icon: MapPin },
  prop: { label: "叙事道具", icon: Package },
  text: { label: "文本/脚本", icon: FileText },
  file: { label: "通用文件", icon: Paperclip },
};

export interface AssetVaultPickerModalProps {
  open: boolean;
  onClose: () => void;
  onSelect: (asset: UserAsset) => void;
  title?: string;
  allowedTypes?: UserAssetType[];
  defaultType?: UserAssetType | "all";
}

export const AssetVaultPickerModal: React.FC<AssetVaultPickerModalProps> = ({
  open,
  onClose,
  onSelect,
  title = "从收藏与资产库引用",
  allowedTypes,
  defaultType = "all",
}) => {
  const [assets, setAssets] = useState<UserAsset[]>([]);
  const [collections, setCollections] = useState<AssetCollection[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [selectedType, setSelectedType] = useState<string>(defaultType);
  const [selectedCol, setSelectedCol] = useState<string>("all");

  useEffect(() => {
    if (open) {
      setSelectedType(defaultType);
    }
  }, [open, defaultType]);

  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setLoading(true);
    setError("");
    const timer = window.setTimeout(() => {
      fetchUserAssets({
        type: selectedType !== "all" ? selectedType : undefined,
        collection_id: selectedCol !== "all" ? selectedCol : undefined,
        q: query.trim() || undefined,
        pageSize: 60,
      })
        .then((res) => {
          if (cancelled) return;
          const raw = res.items || [];
          const filtered =
            allowedTypes && allowedTypes.length > 0 && selectedType === "all"
              ? raw.filter((item) => allowedTypes.includes(item.type))
              : raw;
          setAssets(filtered);
          setCollections(res.collections || []);
        })
        .catch((err) => {
          if (!cancelled) {
            setError(err instanceof Error ? err.message : "加载资产库失败");
          }
        })
        .finally(() => {
          if (!cancelled) setLoading(false);
        });
    }, 120);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [open, selectedType, selectedCol, query, allowedTypes]);

  const typeTabs = useMemo(() => {
    const base: UserAssetType[] =
      allowedTypes && allowedTypes.length > 0
        ? allowedTypes
        : ["prompt", "image", "video", "audio", "character", "scene", "prop", "text", "file"];
    return base;
  }, [allowedTypes]);

  if (!open || typeof document === "undefined") return null;

  const handleChoose = (item: UserAsset) => {
    if (item.id) {
      void recordUserAssetUse(item.id).catch(() => {});
    }
    onSelect(item);
    onClose();
  };

  return createPortal(
    <div className="fixed inset-0 z-[120] flex items-center justify-center p-4">
      <button
        type="button"
        aria-label="关闭资产库选择器"
        onClick={onClose}
        className="absolute inset-0 bg-black/45 backdrop-blur-[2px]"
      />
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        className="relative flex w-full max-w-4xl max-h-[84vh] flex-col rounded-2xl border z-border z-surface shadow-2xl overflow-hidden"
      >
        {/* Header */}
        <div className="flex items-center justify-between gap-3 border-b z-border px-4 py-3">
          <div className="flex items-center gap-2 min-w-0">
            <FolderOpen size={16} className="text-indigo-500 shrink-0" />
            <h2 className="text-sm font-semibold z-text truncate">{title}</h2>
          </div>
          <div className="flex items-center gap-2">
            <a
              href="#/assets"
              onClick={onClose}
              className="inline-flex items-center gap-1 rounded-lg border z-border px-2.5 py-1 text-[11px] z-text-muted hover:z-text"
            >
              <span>管理资产库</span>
              <ExternalLink size={11} />
            </a>
            <button
              type="button"
              onClick={onClose}
              className="rounded-lg p-1.5 z-text-muted hover:bg-muted cursor-pointer"
              aria-label="关闭"
            >
              <X size={16} />
            </button>
          </div>
        </div>

        {/* Filters */}
        <div className="flex flex-wrap items-center gap-2 border-b z-border px-4 py-2.5">
          <div className="relative flex-1 min-w-[200px]">
            <Search
              size={13}
              className="absolute left-2.5 top-1/2 -translate-y-1/2 z-text-muted"
            />
            <input
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="搜索标题、提示词、标签..."
              className="w-full rounded-lg p-input pl-8 pr-3 py-1.5 text-xs"
            />
          </div>
          <select
            value={selectedCol}
            onChange={(e) => setSelectedCol(e.target.value)}
            className="rounded-lg p-input px-2.5 py-1.5 text-xs max-w-[160px]"
            aria-label="按合集筛选"
          >
            <option value="all">全部合集</option>
            {collections.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
          <div className="flex flex-wrap items-center gap-1">
            <button
              type="button"
              onClick={() => setSelectedType("all")}
              className={`px-2.5 py-1 rounded-lg text-[11px] border transition cursor-pointer ${
                selectedType === "all"
                  ? "p-chip-active"
                  : "z-border z-text-muted hover:z-text"
              }`}
            >
              全部
            </button>
            {typeTabs.map((t) => {
              const meta = ASSET_TYPE_META[t];
              return (
                <button
                  key={t}
                  type="button"
                  onClick={() => setSelectedType(t)}
                  className={`px-2.5 py-1 rounded-lg text-[11px] border transition cursor-pointer ${
                    selectedType === t
                      ? "p-chip-active"
                      : "z-border z-text-muted hover:z-text"
                  }`}
                >
                  {meta.label}
                </button>
              );
            })}
          </div>
        </div>

        {/* Grid */}
        <div className="flex-1 overflow-y-auto p-4">
          {loading ? (
            <div className="flex items-center justify-center py-12 gap-2 text-xs z-text-muted">
              <Loader2 size={16} className="animate-spin text-indigo-500" />
              <span>正在检索资产库...</span>
            </div>
          ) : error ? (
            <div className="text-center py-12 text-xs text-rose-500">{error}</div>
          ) : assets.length === 0 ? (
            <div className="text-center py-12 space-y-2">
              <p className="text-xs z-text-muted">
                暂无匹配的收藏资产，可在各工坊点击「⭐ 收藏入库」或前往资产库新建。
              </p>
              <a
                href="#/assets"
                onClick={onClose}
                className="inline-flex items-center gap-1.5 rounded-lg border z-border px-3 py-1.5 text-xs z-text hover:bg-muted"
              >
                <FolderOpen size={13} />
                <span>打开收藏与资产库</span>
              </a>
            </div>
          ) : (
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
              {assets.map((item) => {
                const meta = ASSET_TYPE_META[item.type] || ASSET_TYPE_META.prompt;
                const Icon = meta.icon;
                const previewImg =
                  item.type === "image"
                    ? item.thumb_url || toThumbImageUrl(item.url || "", 480)
                    : item.cover_url
                      ? toThumbImageUrl(item.cover_url, 480)
                      : item.attachments?.[0]
                        ? item.attachments[0].thumb_url ||
                          toThumbImageUrl(item.attachments[0].url || "", 480)
                        : (item.type === "character" || item.type === "scene" || item.type === "prop") && item.url
                          ? toThumbImageUrl(item.url, 480)
                          : "";
                const attCount = item.attachment_count || item.attachments?.length || 0;
                return (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => handleChoose(item)}
                    className="group text-left p-card p-card-interactive rounded-xl p-3 flex flex-col gap-2 cursor-pointer"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <span className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[10px] font-medium p-badge-indigo border">
                        <Icon size={11} />
                        <span>{meta.label}</span>
                        {item.sub_type ? <span className="opacity-75">· {item.sub_type}</span> : null}
                      </span>
                      <div className="flex items-center gap-1 shrink-0">
                        {item.is_pinned && <Pin size={11} className="text-indigo-500" />}
                        {item.is_favorite && (
                          <Star size={11} className="text-amber-500 fill-amber-500" />
                        )}
                      </div>
                    </div>
                    {previewImg && (
                      <div className="relative h-28 w-full rounded-lg overflow-hidden z-muted border z-border">
                        <img
                          src={previewImg}
                          alt={item.title}
                          className="h-full w-full object-cover group-hover:scale-[1.02] transition-transform"
                          loading="lazy"
                        />
                        {attCount > 0 && (
                          <span className="absolute bottom-1 right-1 rounded bg-black/70 text-white px-1.5 py-0.5 text-[9px] font-medium">
                            +{attCount} 图
                          </span>
                        )}
                      </div>
                    )}
                    <div className="font-medium text-xs z-text line-clamp-1">
                      {item.title}
                    </div>
                    {(item.content || item.description) && (
                      <p className="text-[11px] z-text-muted line-clamp-2 whitespace-pre-wrap">
                        {item.content || item.description}
                      </p>
                    )}
                    {item.tags && item.tags.length > 0 && (
                      <div className="flex flex-wrap gap-1 mt-auto pt-1">
                        {item.tags.slice(0, 3).map((tag) => (
                          <span
                            key={tag}
                            className="rounded px-1.5 py-0.5 text-[10px] z-muted z-text-sec"
                          >
                            #{tag}
                          </span>
                        ))}
                      </div>
                    )}
                  </button>
                );
              })}
            </div>
          )}
        </div>
      </div>
    </div>,
    document.body
  );
};

export interface QuickSaveAssetButtonProps {
  buildPayload: () => CreateUserAssetInput | null;
  label?: string;
  savedLabel?: string;
  className?: string;
  idleClassName?: string;
  size?: "xs" | "sm";
  onSaved?: (asset: UserAsset, deduplicated: boolean) => void;
}

export const QuickSaveAssetButton: React.FC<QuickSaveAssetButtonProps> = ({
  buildPayload,
  label = "收藏入库",
  savedLabel = "已入库",
  className = "",
  idleClassName,
  size = "xs",
  onSaved,
}) => {
  const [saving, setSaving] = useState(false);
  const [status, setStatus] = useState<"idle" | "saved" | "dup" | "err">("idle");

  const handleSave = async (e: React.MouseEvent) => {
    e.stopPropagation();
    if (saving) return;
    const payload = buildPayload();
    if (!payload) return;
    setSaving(true);
    try {
      const res = await createUserAsset(payload);
      setStatus(res.deduplicated ? "dup" : "saved");
      onSaved?.(res.asset, res.deduplicated);
      window.setTimeout(() => setStatus("idle"), 2200);
    } catch {
      setStatus("err");
      window.setTimeout(() => setStatus("idle"), 2200);
    } finally {
      setSaving(false);
    }
  };

  const pad = size === "sm" ? "px-2.5 py-1.5 text-xs" : "px-2 py-1 text-[11px]";
  const shapeCls = /\brounded-/.test(className) ? "" : "rounded-md";
  const idleTone =
    idleClassName || "z-surface z-text-muted hover:z-text hover:bg-muted";

  return (
    <button
      type="button"
      onClick={handleSave}
      disabled={saving}
      title="保存到统一收藏与资产库 (#/assets)"
      className={`inline-flex shrink-0 items-center justify-center gap-1 whitespace-nowrap ${shapeCls} border z-border font-medium transition cursor-pointer disabled:opacity-50 ${
        status === "saved" || status === "dup"
          ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
          : status === "err"
            ? "border-rose-500/40 bg-rose-500/10 text-rose-600"
            : idleTone
      } ${pad} ${className}`}
    >
      {saving ? (
        <Loader2 size={12} className="animate-spin" />
      ) : status === "saved" || status === "dup" ? (
        <Check size={12} />
      ) : (
        <BookmarkPlus size={12} />
      )}
      <span>
        {status === "saved"
          ? savedLabel
          : status === "dup"
            ? "已在库中"
            : status === "err"
              ? "保存失败"
              : label}
      </span>
    </button>
  );
};
