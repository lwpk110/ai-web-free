import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  ArrowUpRight,
  Check,
  ClipboardPaste,
  Copy,
  Crown,
  Download,
  ExternalLink,
  Film,
  FolderOpen,
  FolderPlus,
  Globe,
  Grid,
  Image as ImageIcon,
  Images,
  Link2,
  List,
  Loader2,
  MessageSquare,
  Mic,
  Pencil,
  Pin,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Star,
  Trash2,
  Upload,
  UploadCloud,
  Video,
  X,
} from "lucide-react";
import {
  createAssetCollection,
  createUserAssetBundle,
  deleteAssetCollection,
  deleteUserAsset,
  exportUserAssets,
  fetchAssetAIModels,
  fetchUserAssetById,
  fetchUserAssets,
  importUserAssets,
  reversePromptFromImage,
  syncExistingToAssetVault,
  updateAssetCollection,
  updateUserAsset,
  uploadUserAsset,
  type AssetAIModelInfo,
  type AssetCollection,
  type ReversePromptResponse,
  type UserAsset,
  type UserAssetType,
} from "../api/client";
import {
  AssetSmartIntakeModal,
  type SmartIntakeInitialPayload,
} from "../components/AssetSmartIntakeModal";
import {
  AssetTypeFormFields,
  assetToDraftState,
  draftStateToMetaJSON,
  type AssetDraftState,
  type GalleryItemDraft,
} from "../components/AssetTypeFormFields";
import { ASSET_TYPE_META } from "../components/AssetVaultPickerModal";
import { triggerTextDownload } from "../components/ui";
import {
  buildAssetFromParentSummary,
  dispatchAssetToStudio,
  parseAssetMeta,
  parseAssetVariables,
  resolveDefaultTargetForAsset,
  type AssetDispatchTarget,
} from "../lib/assetBridge";
import { toThumbImageUrl } from "../lib/mediaUrl";

const SOURCE_LABELS: Record<string, string> = {
  all: "全部来源",
  manual: "手动创建",
  upload: "本地上传",
  clipboard: "剪贴板粘贴",
  url_fetch: "URL 抓存",
  bundle_attachment: "复合资产附图",
  image_studio: "图像工坊",
  video_studio: "视频工坊",
  tts_studio: "语音工坊",
  drama_studio: "短剧工坊",
  chat: "AI Copilot",
  copilot: "Copilot 代存",
  prompt_plaza: "提示词广场",
  gallery: "图像画廊",
  import: "批量导入",
};

const ALL_TYPES: UserAssetType[] = [
  "prompt",
  "image",
  "video",
  "audio",
  "character",
  "scene",
  "prop",
  "text",
  "file",
];

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export const AssetsVaultView: React.FC = () => {
  const [assets, setAssets] = useState<UserAsset[]>([]);
  const [collections, setCollections] = useState<AssetCollection[]>([]);
  const [typeCounts, setTypeCounts] = useState<Record<string, number>>({});
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [toast, setToast] = useState<{ kind: "ok" | "err"; text: string } | null>(null);

  // Filters & view state
  const [selectedType, setSelectedType] = useState<string>("all");
  const [selectedCollection, setSelectedCollection] = useState<string>("all");
  const [selectedSource, setSelectedSource] = useState<string>("all");
  const [onlyPinned, setOnlyPinned] = useState(false);
  const [onlyFavorite, setOnlyFavorite] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const [viewMode, setViewMode] = useState<"grid" | "list">("grid");
  const [dragActive, setDragActive] = useState(false);

  // Active detail drawer
  const [activeAsset, setActiveAsset] = useState<UserAsset | null>(null);
  const [detailDraft, setDetailDraft] = useState<AssetDraftState | null>(null);
  const [activeGalleryIdx, setActiveGalleryIdx] = useState(0);
  const [savingDetail, setSavingDetail] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  // Detail reverse prompt state
  const [aiModels, setAiModels] = useState<AssetAIModelInfo[]>([]);
  const [detailVisionModel, setDetailVisionModel] = useState("auto");
  const [reversingDetail, setReversingDetail] = useState(false);
  const [detailReverseResult, setDetailReverseResult] =
    useState<ReversePromptResponse | null>(null);

  // Smart Intake Modal state
  const [intakeOpen, setIntakeOpen] = useState(false);
  const [intakePayload, setIntakePayload] = useState<SmartIntakeInitialPayload | null>(null);

  // Delete confirmation for composite assets with children
  const [deleteConfirmAsset, setDeleteConfirmAsset] = useState<UserAsset | null>(null);

  // Auxiliary modals (Collection / Sync / Import)
  const [collectionModalOpen, setCollectionModalOpen] = useState(false);
  const [editingCollection, setEditingCollection] = useState<AssetCollection | null>(null);
  const [colForm, setColForm] = useState({ name: "", description: "", color: "indigo" });
  const [savingCol, setSavingCol] = useState(false);

  const [importModalOpen, setImportModalOpen] = useState(false);
  const [importText, setImportText] = useState("");
  const [importing, setImporting] = useState(false);

  const [syncingExisting, setSyncingExisting] = useState(false);
  const [syncModalOpen, setSyncModalOpen] = useState(false);
  const [syncGalleryFavOnly, setSyncGalleryFavOnly] = useState(false);

  const importFileRef = React.useRef<HTMLInputElement | null>(null);

  const showToast = useCallback((kind: "ok" | "err", text: string) => {
    setToast({ kind, text });
    window.setTimeout(() => {
      setToast((cur) => (cur?.text === text ? null : cur));
    }, 3600);
  }, []);

  const loadAssets = useCallback(async () => {
    setLoading(true);
    try {
      const res = await fetchUserAssets({
        type: selectedType !== "all" ? selectedType : undefined,
        collection_id: selectedCollection !== "all" ? selectedCollection : undefined,
        source: selectedSource !== "all" ? selectedSource : undefined,
        pinned: onlyPinned || undefined,
        favorite: onlyFavorite || undefined,
        q: searchQuery.trim() || undefined,
        pageSize: 120,
      });
      setAssets(res.items || []);
      setTotal(res.total || 0);
      setTypeCounts(res.type_counts || {});
      setCollections(res.collections || []);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "加载资产库失败");
    } finally {
      setLoading(false);
    }
  }, [
    selectedType,
    selectedCollection,
    selectedSource,
    onlyPinned,
    onlyFavorite,
    searchQuery,
    showToast,
  ]);

  useEffect(() => {
    const t = window.setTimeout(() => {
      void loadAssets();
    }, 100);
    return () => window.clearTimeout(t);
  }, [loadAssets]);

  useEffect(() => {
    fetchAssetAIModels()
      .then((res) => setAiModels(res.models || []))
      .catch(() => {});
  }, []);

  useEffect(() => {
    if (!activeAsset) {
      setDetailDraft(null);
      setDetailReverseResult(null);
      setActiveGalleryIdx(0);
      return;
    }
    setDetailDraft(assetToDraftState(activeAsset));
    setDetailReverseResult(null);
    setActiveGalleryIdx(0);
  }, [activeAsset]);

  const openSmartIntake = useCallback((payload: SmartIntakeInitialPayload) => {
    setIntakePayload(payload);
    setIntakeOpen(true);
  }, []);

  // Global Ctrl+V paste support on AssetsVaultView -> opens Smart Intake Modal
  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      if (intakeOpen) return;
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.isContentEditable)
      ) {
        return;
      }
      const items = e.clipboardData?.items;
      if (!items) return;
      const files: File[] = [];
      for (const item of Array.from(items)) {
        if (item.kind === "file") {
          const f = item.getAsFile();
          if (f) files.push(f);
        }
      }
      if (files.length > 0) {
        e.preventDefault();
        openSmartIntake({ kind: "files", files });
        return;
      }
      const text = e.clipboardData?.getData("text/plain")?.trim() || "";
      const html = e.clipboardData?.getData("text/html") || "";
      if (text || html) {
        e.preventDefault();
        if (/^https?:\/\/\S+$/i.test(text)) {
          openSmartIntake({ kind: "url", url: text });
        } else {
          openSmartIntake({ kind: "text", rawText: text, rawHtml: html });
        }
      }
    };
    window.addEventListener("paste", onPaste);
    return () => window.removeEventListener("paste", onPaste);
  }, [intakeOpen, openSmartIntake]);

  const selectAssetById = useCallback(
    async (id: string) => {
      const local = assets.find((a) => a.id === id);
      if (local) {
        setActiveAsset(local);
        return;
      }
      try {
        const fetched = await fetchUserAssetById(id);
        setActiveAsset(fetched);
      } catch (err) {
        showToast("err", err instanceof Error ? err.message : "加载关联资产失败");
      }
    },
    [assets, showToast]
  );

  const handleToggleFlag = async (
    asset: UserAsset,
    field: "is_pinned" | "is_favorite",
    e?: React.MouseEvent
  ) => {
    if (e) e.stopPropagation();
    try {
      const updated = await updateUserAsset(asset.id, {
        [field]: !asset[field],
      });
      setAssets((prev) => prev.map((a) => (a.id === updated.id ? updated : a)));
      if (activeAsset?.id === updated.id) setActiveAsset(updated);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "更新状态失败");
    }
  };

  const performDeleteAsset = async (asset: UserAsset, deleteChildren: boolean) => {
    try {
      const res = await deleteUserAsset(asset.id, { deleteChildren });
      setDeleteConfirmAsset(null);
      if (activeAsset?.id === asset.id) setActiveAsset(null);
      showToast(
        "ok",
        deleteChildren && res.deleted_children
          ? `已删除「${asset.title}」及 ${res.deleted_children} 张关联附图`
          : res.unlinked_count
            ? `已删除「${asset.title}」（已保留 ${res.unlinked_count} 张关联图片）`
            : `已删除「${asset.title}」`
      );
      void loadAssets();
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "删除失败");
    }
  };

  const handleDeleteRequest = (asset: UserAsset, e?: React.MouseEvent) => {
    if (e) e.stopPropagation();
    if ((asset.attachment_count || 0) > 0) {
      setDeleteConfirmAsset(asset);
      return;
    }
    void performDeleteAsset(asset, false);
  };

  const handleSaveDetail = async () => {
    if (!activeAsset || !detailDraft) return;
    setSavingDetail(true);
    try {
      const tags = detailDraft.tagsText
        .split(",")
        .map((t) => t.trim())
        .filter(Boolean);
      const varsJson =
        detailDraft.variables.length > 0
          ? JSON.stringify(detailDraft.variables)
          : "[]";
      const metaJson = draftStateToMetaJSON(detailDraft);
      const updated = await updateUserAsset(activeAsset.id, {
        title: detailDraft.title,
        sub_type: detailDraft.sub_type,
        description: detailDraft.description,
        content: detailDraft.content,
        content_zh: detailDraft.content_zh,
        negative_prompt: detailDraft.negative_prompt,
        variables_json: varsJson,
        meta_json: metaJson,
        collection_id: detailDraft.collection_id,
        cover_url: detailDraft.cover_url,
        tags,
      });
      setAssets((prev) => prev.map((a) => (a.id === updated.id ? updated : a)));
      setActiveAsset(updated);
      showToast("ok", "资产详情已保存");
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "保存失败");
    } finally {
      setSavingDetail(false);
    }
  };

  const handleAddDetailGalleryFiles = async (files: FileList | File[]) => {
    if (!activeAsset) return;
    const arr = Array.from(files);
    if (arr.length === 0) return;
    let added = 0;
    for (const file of arr) {
      try {
        await uploadUserAsset({
          file,
          type: "image",
          sub_type: "reference",
          collection_id: activeAsset.collection_id,
          parent_asset_id: activeAsset.id,
          group_id: activeAsset.group_id,
          source: "bundle_attachment",
        });
        added++;
      } catch (err) {
        showToast("err", err instanceof Error ? err.message : `添加附图 ${file.name} 失败`);
      }
    }
    if (added > 0) {
      const refreshed = await fetchUserAssetById(activeAsset.id);
      setActiveAsset(refreshed);
      void loadAssets();
      showToast("ok", `已挂载 ${added} 张效果图`);
    }
  };

  const handleSetDetailCover = async (attUrl: string) => {
    if (!activeAsset || !attUrl) return;
    try {
      const updated = await updateUserAsset(activeAsset.id, { cover_url: attUrl });
      setActiveAsset(updated);
      setAssets((prev) => prev.map((a) => (a.id === updated.id ? updated : a)));
      showToast("ok", "已设为封面图");
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "设置封面失败");
    }
  };

  const handleDetachChild = async (childId: string) => {
    if (!activeAsset) return;
    try {
      await updateUserAsset(childId, { parent_asset_id: "" });
      const refreshed = await fetchUserAssetById(activeAsset.id);
      setActiveAsset(refreshed);
      void loadAssets();
      showToast("ok", "已解除与该附图的关联（图片保留在图片库中）");
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "解除关联失败");
    }
  };

  const handleDetailReversePrompt = async () => {
    if (!activeAsset) return;
    setReversingDetail(true);
    try {
      const res = await reversePromptFromImage({
        asset_id: activeAsset.id,
        model: detailVisionModel || "auto",
        focus: "image_generation",
      });
      setDetailReverseResult(res);
      showToast("ok", `已由 ${res.used_provider} / ${res.used_model} 完成深度反推`);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "看图反推失败");
    } finally {
      setReversingDetail(false);
    }
  };

  const handleUpgradeDetailImageToPromptBundle = async (res: ReversePromptResponse) => {
    if (!activeAsset) return;
    try {
      const bundleRes = await createUserAssetBundle({
        primary: {
          type: "prompt",
          sub_type: "image",
          title: res.title || `${activeAsset.title} · 反推提示词`,
          content: res.prompt_en,
          content_zh: res.prompt_zh,
          negative_prompt: res.negative_prompt,
          variables_json:
            res.variables && res.variables.length > 0
              ? JSON.stringify(res.variables)
              : "[]",
          meta_json: JSON.stringify({
            model: res.recommended_model || "",
            size: res.recommended_size || "",
            style_notes: res.style_notes || "",
          }),
          collection_id: activeAsset.collection_id,
          tags: res.tags || activeAsset.tags || [],
          source: "manual",
        },
        attachments: [
          {
            asset_id: activeAsset.id,
            is_cover: true,
          },
        ],
      });
      showToast("ok", `已创建复合提示词「${bundleRes.asset.title}」并关联此效果图`);
      await loadAssets();
      setActiveAsset(bundleRes.asset);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "创建复合资产失败");
    }
  };

  const handleSaveCollection = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!colForm.name.trim()) return;
    setSavingCol(true);
    try {
      if (editingCollection) {
        await updateAssetCollection(editingCollection.id, colForm);
        showToast("ok", "合集已更新");
      } else {
        await createAssetCollection(colForm);
        showToast("ok", "合集已创建");
      }
      setCollectionModalOpen(false);
      setEditingCollection(null);
      setColForm({ name: "", description: "", color: "indigo" });
      void loadAssets();
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "合集保存失败");
    } finally {
      setSavingCol(false);
    }
  };

  const handleDeleteCollection = async (col: AssetCollection) => {
    try {
      await deleteAssetCollection(col.id);
      if (selectedCollection === col.id) setSelectedCollection("all");
      showToast("ok", `已删除合集「${col.name}」（所属资产已保留）`);
      void loadAssets();
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "删除合集失败");
    }
  };

  const handleSyncExisting = async () => {
    setSyncingExisting(true);
    try {
      const res = await syncExistingToAssetVault({
        gallery_favorites_only: syncGalleryFavOnly,
      });
      setSyncModalOpen(false);
      showToast(
        "ok",
        `同步完成：新增转存 ${res.created} 条，跳过已存在 ${res.skipped} 条`
      );
      void loadAssets();
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "同步失败");
    } finally {
      setSyncingExisting(false);
    }
  };

  const handleExport = async (format: "json" | "markdown") => {
    try {
      const content = await exportUserAssets({
        format,
        collection_id:
          selectedCollection !== "all" && selectedCollection !== "__none__"
            ? selectedCollection
            : undefined,
        type: selectedType !== "all" ? selectedType : undefined,
      });
      triggerTextDownload(
        format === "json" ? "ai-web-free-assets.json" : "ai-web-free-assets.md",
        content,
        format === "json" ? "application/json;charset=utf-8" : "text/markdown;charset=utf-8"
      );
      showToast("ok", `已导出 ${format.toUpperCase()} 资产包`);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "导出失败");
    }
  };

  const handleImportSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const raw = importText.trim();
    if (!raw) return;
    setImporting(true);
    try {
      let res;
      if (raw.startsWith("{") || raw.startsWith("[")) {
        const parsed = JSON.parse(raw);
        if (Array.isArray(parsed)) {
          res = await importUserAssets({ format: "json", assets: parsed });
        } else {
          res = await importUserAssets({
            format: "json",
            collections: parsed.collections,
            assets: parsed.assets,
            markdown: parsed.markdown,
          });
        }
      } else {
        res = await importUserAssets({ format: "markdown", markdown: raw });
      }
      setImportModalOpen(false);
      setImportText("");
      showToast(
        "ok",
        `导入完成：新增 ${res.imported} 条，去重 ${res.deduplicated} 条${
          res.failed > 0 ? `，失败 ${res.failed} 条` : ""
        }`
      );
      void loadAssets();
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "导入解析失败");
    } finally {
      setImporting(false);
    }
  };

  const handleCopy = async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey(null), 1500);
    } catch {
      // ignore
    }
  };

  const collectionMap = useMemo(() => {
    const map = new Map<string, AssetCollection>();
    collections.forEach((c) => map.set(c.id, c));
    return map;
  }, [collections]);

  const activeVariables = useMemo(() => parseAssetVariables(activeAsset), [activeAsset]);
  const activeMeta = useMemo(() => parseAssetMeta(activeAsset), [activeAsset]);

  const detailGalleryDrafts: GalleryItemDraft[] = useMemo(() => {
    if (!activeAsset?.attachments?.length) return [];
    const cover = activeAsset.cover_url || "";
    return activeAsset.attachments.map((att, idx) => ({
      id: att.id,
      assetId: att.id,
      previewUrl: att.thumb_url || toThumbImageUrl(att.url || "", 480) || att.url || "",
      title: att.title,
      isCover:
        Boolean(att.is_cover) ||
        (cover !== "" && (att.url === cover || att.thumb_url === cover)) ||
        (cover === "" && idx === 0),
      fileSize: att.file_size,
      mimeType: att.mime_type,
    }));
  }, [activeAsset]);

  return (
    <div
      className="flex-1 flex flex-col lg:flex-row min-h-0 h-full overflow-hidden relative"
      onDragOver={(e) => {
        e.preventDefault();
        setDragActive(true);
      }}
      onDragLeave={(e) => {
        if (e.currentTarget === e.target) setDragActive(false);
      }}
      onDrop={(e) => {
        e.preventDefault();
        setDragActive(false);
        if (e.dataTransfer.files?.length) {
          openSmartIntake({
            kind: "files",
            files: Array.from(e.dataTransfer.files),
          });
        }
      }}
    >
      {/* Drag overlay */}
      {dragActive && (
        <div className="absolute inset-0 z-50 flex items-center justify-center bg-indigo-500/10 border-2 border-dashed border-indigo-500 backdrop-blur-[2px] pointer-events-none">
          <div className="p-card rounded-2xl px-6 py-4 flex items-center gap-3 shadow-xl">
            <UploadCloud size={22} className="text-indigo-500" />
            <span className="text-sm font-semibold z-text">
              松开鼠标立即打开智能收纳器（支持多图 / 视频 / 音频 / 文档）
            </span>
          </div>
        </div>
      )}

      {/* Toast */}
      {toast && (
        <div
          className={`fixed bottom-5 right-5 z-[140] px-4 py-2.5 rounded-xl border shadow-lg text-xs font-medium flex items-center gap-2 ${
            toast.kind === "ok"
              ? "bg-emerald-500/15 border-emerald-500/35 text-emerald-700 dark:text-emerald-300 z-surface"
              : "bg-rose-500/15 border-rose-500/35 text-rose-700 dark:text-rose-300 z-surface"
          }`}
        >
          <span>{toast.text}</span>
        </div>
      )}

      {/* Left Sidebar: Types & Collections */}
      <aside className="w-full lg:w-64 shrink-0 border-b lg:border-b-0 lg:border-r z-border p-sidebar flex flex-col overflow-y-auto">
        <div className="p-3 space-y-4">
          {/* Quick smart views */}
          <div className="space-y-1">
            <div className="px-2 text-[10px] font-semibold uppercase tracking-wider z-text-muted">
              快捷视图
            </div>
            <button
              type="button"
              onClick={() => {
                setSelectedType("all");
                setSelectedCollection("all");
                setOnlyPinned(false);
                setOnlyFavorite(false);
              }}
              className={`w-full flex items-center justify-between px-2.5 py-1.5 rounded-lg text-xs cursor-pointer ${
                selectedType === "all" &&
                selectedCollection === "all" &&
                !onlyPinned &&
                !onlyFavorite
                  ? "p-nav-active font-medium"
                  : "z-text-sec hover:bg-muted/60"
              }`}
            >
              <span className="flex items-center gap-2">
                <FolderOpen size={14} />
                <span>全部资产</span>
              </span>
              <span className="font-mono-num text-[11px] z-text-muted">
                {typeCounts.all ?? total}
              </span>
            </button>
            <button
              type="button"
              onClick={() => {
                setOnlyPinned((v) => !v);
                setOnlyFavorite(false);
              }}
              className={`w-full flex items-center justify-between px-2.5 py-1.5 rounded-lg text-xs cursor-pointer ${
                onlyPinned ? "p-nav-active font-medium" : "z-text-sec hover:bg-muted/60"
              }`}
            >
              <span className="flex items-center gap-2">
                <Pin size={14} className="text-indigo-500" />
                <span>置顶常用</span>
              </span>
            </button>
            <button
              type="button"
              onClick={() => {
                setOnlyFavorite((v) => !v);
                setOnlyPinned(false);
              }}
              className={`w-full flex items-center justify-between px-2.5 py-1.5 rounded-lg text-xs cursor-pointer ${
                onlyFavorite ? "p-nav-active font-medium" : "z-text-sec hover:bg-muted/60"
              }`}
            >
              <span className="flex items-center gap-2">
                <Star size={14} className="text-amber-500" />
                <span>星标收藏</span>
              </span>
            </button>
          </div>

          {/* Asset Types */}
          <div className="space-y-1">
            <div className="px-2 text-[10px] font-semibold uppercase tracking-wider z-text-muted">
              资产类型
            </div>
            {ALL_TYPES.map((t) => {
              const meta = ASSET_TYPE_META[t];
              const Icon = meta.icon;
              return (
                <button
                  key={t}
                  type="button"
                  onClick={() => setSelectedType((cur) => (cur === t ? "all" : t))}
                  className={`w-full flex items-center justify-between px-2.5 py-1.5 rounded-lg text-xs cursor-pointer ${
                    selectedType === t
                      ? "p-nav-active font-medium"
                      : "z-text-sec hover:bg-muted/60"
                  }`}
                >
                  <span className="flex items-center gap-2">
                    <Icon size={14} />
                    <span>{meta.label}</span>
                  </span>
                  <span className="font-mono-num text-[11px] z-text-muted">
                    {typeCounts[t] ?? 0}
                  </span>
                </button>
              );
            })}
          </div>

          {/* Collections */}
          <div className="space-y-1">
            <div className="px-2 flex items-center justify-between">
              <span className="text-[10px] font-semibold uppercase tracking-wider z-text-muted">
                灵感合集
              </span>
              <button
                type="button"
                onClick={() => {
                  setEditingCollection(null);
                  setColForm({ name: "", description: "", color: "indigo" });
                  setCollectionModalOpen(true);
                }}
                title="新建合集"
                className="p-1 rounded hover:bg-muted z-text-muted hover:z-text cursor-pointer"
              >
                <FolderPlus size={13} />
              </button>
            </div>
            <button
              type="button"
              onClick={() => setSelectedCollection("all")}
              className={`w-full flex items-center justify-between px-2.5 py-1.5 rounded-lg text-xs cursor-pointer ${
                selectedCollection === "all"
                  ? "p-nav-active font-medium"
                  : "z-text-sec hover:bg-muted/60"
              }`}
            >
              <span>全部合集</span>
            </button>
            <button
              type="button"
              onClick={() => setSelectedCollection("__none__")}
              className={`w-full flex items-center justify-between px-2.5 py-1.5 rounded-lg text-xs cursor-pointer ${
                selectedCollection === "__none__"
                  ? "p-nav-active font-medium"
                  : "z-text-sec hover:bg-muted/60"
              }`}
            >
              <span>未归档散装</span>
            </button>
            {collections.map((col) => (
              <div
                key={col.id}
                className={`group flex items-center justify-between px-2.5 py-1.5 rounded-lg text-xs ${
                  selectedCollection === col.id
                    ? "p-nav-active font-medium"
                    : "z-text-sec hover:bg-muted/60"
                }`}
              >
                <button
                  type="button"
                  onClick={() => setSelectedCollection(col.id)}
                  className="flex-1 text-left truncate cursor-pointer"
                >
                  {col.name}
                </button>
                <div className="flex items-center gap-1 shrink-0">
                  <span className="font-mono-num text-[11px] z-text-muted">
                    {col.asset_count ?? 0}
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setEditingCollection(col);
                      setColForm({
                        name: col.name,
                        description: col.description || "",
                        color: col.color || "indigo",
                      });
                      setCollectionModalOpen(true);
                    }}
                    className="opacity-0 group-hover:opacity-100 p-0.5 rounded hover:bg-muted cursor-pointer"
                    title="重命名合集"
                  >
                    <Pencil size={11} />
                  </button>
                  <button
                    type="button"
                    onClick={() => handleDeleteCollection(col)}
                    className="opacity-0 group-hover:opacity-100 p-0.5 rounded hover:text-rose-500 cursor-pointer"
                    title="删除合集"
                  >
                    <Trash2 size={11} />
                  </button>
                </div>
              </div>
            ))}
          </div>
        </div>
      </aside>

      {/* Main Content */}
      <div className="flex-1 flex flex-col min-w-0 min-h-0 overflow-hidden studio-grid-bg">
        {/* Top Action Bar */}
        <div className="border-b z-border z-surface px-4 py-3 flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex flex-wrap items-center gap-2 flex-1 min-w-[240px]">
            <div className="relative flex-1 max-w-sm min-w-[180px]">
              <Search
                size={14}
                className="absolute left-3 top-1/2 -translate-y-1/2 z-text-muted"
              />
              <input
                type="text"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder="搜索提示词、双语内容、角色、标签... (随时 Ctrl+V 智能收纳)"
                className="w-full rounded-xl p-input pl-8 pr-3 py-1.5 text-xs"
              />
            </div>
            <select
              value={selectedSource}
              onChange={(e) => setSelectedSource(e.target.value)}
              className="rounded-xl p-input px-2.5 py-1.5 text-xs"
              aria-label="按来源筛选"
            >
              {Object.entries(SOURCE_LABELS).map(([k, label]) => (
                <option key={k} value={k}>
                  {label}
                </option>
              ))}
            </select>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              onClick={() => openSmartIntake({ kind: "empty", defaultType: "prompt" })}
              className="inline-flex items-center gap-1.5 rounded-xl px-3 py-1.5 text-xs font-medium bg-indigo-600 text-white hover:bg-indigo-500 cursor-pointer shadow-sm"
            >
              <Sparkles size={13} />
              <span>智能收纳</span>
            </button>
            <button
              type="button"
              onClick={() => openSmartIntake({ kind: "upload_trigger" })}
              className="inline-flex items-center gap-1.5 rounded-xl border z-border z-surface px-2.5 py-1.5 text-xs z-text hover:bg-muted cursor-pointer"
            >
              <Upload size={13} />
              <span>上传文件</span>
            </button>
            <button
              type="button"
              onClick={() => openSmartIntake({ kind: "url", url: "" })}
              className="inline-flex items-center gap-1.5 rounded-xl border z-border z-surface px-2.5 py-1.5 text-xs z-text hover:bg-muted cursor-pointer"
            >
              <Globe size={13} />
              <span>URL 提取</span>
            </button>
            <button
              type="button"
              onClick={() => setSyncModalOpen(true)}
              className="inline-flex items-center gap-1.5 rounded-xl border z-border z-surface px-2.5 py-1.5 text-xs z-text hover:bg-muted cursor-pointer"
              title="从画廊、提示词广场收藏、视频工坊与音色库一键转存"
            >
              <RefreshCw size={13} />
              <span>同步既有收藏</span>
            </button>
            <div className="inline-flex items-center rounded-xl border z-border overflow-hidden">
              <button
                type="button"
                onClick={() => handleExport("json")}
                className="px-2.5 py-1.5 text-[11px] z-surface z-text-sec hover:bg-muted cursor-pointer border-r z-border"
                title="导出 JSON 资产包"
              >
                导出 JSON
              </button>
              <button
                type="button"
                onClick={() => handleExport("markdown")}
                className="px-2.5 py-1.5 text-[11px] z-surface z-text-sec hover:bg-muted cursor-pointer border-r z-border"
                title="导出 Markdown"
              >
                MD
              </button>
              <button
                type="button"
                onClick={() => setImportModalOpen(true)}
                className="px-2.5 py-1.5 text-[11px] z-surface z-text-sec hover:bg-muted cursor-pointer"
                title="导入 JSON / Markdown"
              >
                导入
              </button>
            </div>
            <div className="inline-flex items-center rounded-xl border z-border p-0.5 z-surface">
              <button
                type="button"
                onClick={() => setViewMode("grid")}
                className={`p-1.5 rounded-lg cursor-pointer ${
                  viewMode === "grid" ? "p-seg-active" : "z-text-muted"
                }`}
                aria-label="网格视图"
              >
                <Grid size={13} />
              </button>
              <button
                type="button"
                onClick={() => setViewMode("list")}
                className={`p-1.5 rounded-lg cursor-pointer ${
                  viewMode === "list" ? "p-seg-active" : "z-text-muted"
                }`}
                aria-label="列表视图"
              >
                <List size={13} />
              </button>
            </div>
          </div>
        </div>

        {/* Asset Grid / List */}
        <div className="flex-1 overflow-y-auto p-4">
          {loading ? (
            <div className="flex items-center justify-center py-20 gap-2 text-xs z-text-muted">
              <Loader2 size={18} className="animate-spin text-indigo-500" />
              <span>正在加载资产库...</span>
            </div>
          ) : assets.length === 0 ? (
            <div className="max-w-lg mx-auto my-12 p-card rounded-2xl p-8 text-center space-y-3">
              <div className="mx-auto size-11 rounded-2xl p-badge-indigo border flex items-center justify-center">
                <ClipboardPaste size={20} />
              </div>
              <h3 className="text-sm font-semibold z-text">暂无匹配的收藏资产</h3>
              <p className="text-xs z-text-muted leading-relaxed">
                在页面任意位置按下 <strong>Ctrl+V 粘贴文本/图片/网页/URL</strong>、拖拽文件到此页面，
                即可自动打开智能收纳器完成 AI 解析与入库；或点击「同步既有收藏」一键导入旧有数据。
              </p>
              <div className="flex flex-wrap items-center justify-center gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setSyncModalOpen(true)}
                  className="inline-flex items-center gap-1.5 rounded-xl border z-border px-3 py-1.5 text-xs z-text hover:bg-muted cursor-pointer"
                >
                  <RefreshCw size={13} />
                  <span>同步既有收藏</span>
                </button>
                <button
                  type="button"
                  onClick={() => openSmartIntake({ kind: "empty", defaultType: "prompt" })}
                  className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 text-white px-3 py-1.5 text-xs font-medium hover:bg-indigo-500 cursor-pointer"
                >
                  <Plus size={13} />
                  <span>打开智能收纳器</span>
                </button>
              </div>
            </div>
          ) : viewMode === "grid" ? (
            <div className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4 gap-3.5">
              {assets.map((asset) => {
                const meta = ASSET_TYPE_META[asset.type] || ASSET_TYPE_META.prompt;
                const Icon = meta.icon;
                const col = asset.collection_id ? collectionMap.get(asset.collection_id) : undefined;
                const isSelected = activeAsset?.id === asset.id;
                const previewImg =
                  asset.type === "image"
                    ? asset.thumb_url || toThumbImageUrl(asset.url || "", 480)
                    : asset.cover_url
                      ? toThumbImageUrl(asset.cover_url, 480)
                      : asset.attachments?.[0]
                        ? asset.attachments[0].thumb_url ||
                          toThumbImageUrl(asset.attachments[0].url || "", 480)
                        : (asset.type === "character" || asset.type === "scene" || asset.type === "prop") && asset.url
                          ? toThumbImageUrl(asset.url, 480)
                          : "";
                const defaultTarget = resolveDefaultTargetForAsset(asset);
                const attCount = asset.attachment_count || asset.attachments?.length || 0;

                return (
                  <div
                    key={asset.id}
                    onClick={() => setActiveAsset(asset)}
                    className={`group rounded-2xl p-3.5 flex flex-col gap-2.5 cursor-pointer ${
                      isSelected ? "p-card p-card-selected" : "p-card p-card-interactive"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-1.5 min-w-0">
                        <span className="inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-[10px] font-medium p-badge-indigo border shrink-0">
                          <Icon size={11} />
                          <span>{meta.label}</span>
                          {asset.sub_type ? (
                            <span className="opacity-75">· {asset.sub_type}</span>
                          ) : null}
                        </span>
                        {col && (
                          <span className="truncate rounded px-1.5 py-0.5 text-[10px] z-muted z-text-sec">
                            {col.name}
                          </span>
                        )}
                      </div>
                      <div className="flex items-center gap-1 shrink-0">
                        <button
                          type="button"
                          onClick={(e) => handleToggleFlag(asset, "is_pinned", e)}
                          title={asset.is_pinned ? "取消置顶" : "置顶"}
                          className={`p-1 rounded-md cursor-pointer ${
                            asset.is_pinned
                              ? "text-indigo-500"
                              : "z-text-muted opacity-50 group-hover:opacity-100"
                          }`}
                        >
                          <Pin size={12} />
                        </button>
                        <button
                          type="button"
                          onClick={(e) => handleToggleFlag(asset, "is_favorite", e)}
                          title={asset.is_favorite ? "取消星标" : "星标"}
                          className={`p-1 rounded-md cursor-pointer ${
                            asset.is_favorite
                              ? "text-amber-500"
                              : "z-text-muted opacity-50 group-hover:opacity-100"
                          }`}
                        >
                          <Star size={12} className={asset.is_favorite ? "fill-amber-500" : ""} />
                        </button>
                      </div>
                    </div>

                    {previewImg && (
                      <div className="relative h-36 w-full rounded-xl overflow-hidden z-muted border z-border">
                        <img
                          src={previewImg}
                          alt={asset.title}
                          className="h-full w-full object-cover"
                          loading="lazy"
                        />
                        {attCount > 0 && (
                          <span className="absolute bottom-1.5 right-1.5 inline-flex items-center gap-1 rounded-lg bg-black/70 text-white px-2 py-0.5 text-[10px] font-medium backdrop-blur-sm">
                            <Images size={10} />
                            <span>+{attCount} 图</span>
                          </span>
                        )}
                      </div>
                    )}

                    {asset.type === "video" && asset.url && (
                      <div className="h-36 w-full rounded-xl overflow-hidden bg-black/80 border z-border">
                        <video
                          src={asset.url}
                          controls
                          preload="metadata"
                          onClick={(e) => e.stopPropagation()}
                          className="h-full w-full object-contain"
                        />
                      </div>
                    )}

                    {asset.type === "audio" && asset.url && (
                      <div
                        className="rounded-xl p-2 z-muted border z-border"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <audio src={asset.url} controls preload="none" className="w-full h-8" />
                      </div>
                    )}

                    <div>
                      <h4 className="text-xs font-semibold z-text line-clamp-1">
                        {asset.title}
                      </h4>
                      {(asset.content || asset.content_zh || asset.description) && (
                        <p className="mt-1 text-[11px] z-text-muted line-clamp-3 whitespace-pre-wrap leading-relaxed">
                          {asset.content || asset.content_zh || asset.description}
                        </p>
                      )}
                    </div>

                    {asset.parent_asset && (
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          void selectAssetById(asset.parent_asset!.id);
                        }}
                        className="inline-flex items-center gap-1 self-start max-w-full rounded-lg border border-indigo-500/30 bg-indigo-500/5 px-2 py-0.5 text-[10px] text-indigo-600 dark:text-indigo-300 hover:bg-indigo-500/15 cursor-pointer"
                        title="查看所属提示词/设定"
                      >
                        <Link2 size={10} className="shrink-0" />
                        <span className="truncate">所属提示词: {asset.parent_asset.title}</span>
                      </button>
                    )}

                    {asset.tags && asset.tags.length > 0 && (
                      <div className="flex flex-wrap gap-1">
                        {asset.tags.slice(0, 4).map((t) => (
                          <span
                            key={t}
                            className="rounded-md px-1.5 py-0.5 text-[10px] z-muted z-text-sec"
                          >
                            #{t}
                          </span>
                        ))}
                      </div>
                    )}

                    <div className="mt-auto pt-2 border-t z-border flex items-center justify-between gap-2 text-[10px] z-text-muted">
                      <span className="truncate">
                        {SOURCE_LABELS[asset.source] || asset.source}
                        {asset.file_size > 0 ? ` · ${formatBytes(asset.file_size)}` : ""}
                        {asset.use_count > 0 ? ` · 引用 ${asset.use_count}` : ""}
                      </span>
                      <div className="flex items-center gap-1 shrink-0">
                        {asset.content && (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              void handleCopy(asset.id, asset.content || "");
                            }}
                            title="复制正文"
                            className="p-1 rounded hover:bg-muted z-text-sec cursor-pointer"
                          >
                            {copiedKey === asset.id ? <Check size={12} /> : <Copy size={12} />}
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            dispatchAssetToStudio(
                              defaultTarget,
                              asset,
                              attCount > 0 && defaultTarget === "image" ? "bundle" : "auto"
                            );
                          }}
                          className="inline-flex items-center gap-1 rounded-md px-2 py-0.5 font-medium p-badge-indigo border cursor-pointer"
                          title={`发送到 #/${defaultTarget}`}
                        >
                          <span>使用</span>
                          <ExternalLink size={10} />
                        </button>
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          ) : (
            <div className="p-card rounded-2xl overflow-hidden">
              <table className="w-full text-left border-collapse">
                <thead>
                  <tr className="border-b z-border text-[11px] z-text-muted">
                    <th className="py-2.5 px-3 font-medium">名称 / 内容</th>
                    <th className="py-2.5 px-3 font-medium w-28">类型</th>
                    <th className="py-2.5 px-3 font-medium w-28">合集</th>
                    <th className="py-2.5 px-3 font-medium w-24">来源</th>
                    <th className="py-2.5 px-3 font-medium w-36 text-right">操作</th>
                  </tr>
                </thead>
                <tbody className="divide-y z-border text-xs">
                  {assets.map((asset) => {
                    const meta = ASSET_TYPE_META[asset.type] || ASSET_TYPE_META.prompt;
                    const defaultTarget = resolveDefaultTargetForAsset(asset);
                    const col = asset.collection_id ? collectionMap.get(asset.collection_id) : undefined;
                    const attCount = asset.attachment_count || asset.attachments?.length || 0;
                    return (
                      <tr
                        key={asset.id}
                        onClick={() => setActiveAsset(asset)}
                        className="hover:bg-muted/40 cursor-pointer"
                      >
                        <td className="py-2.5 px-3">
                          <div className="font-medium z-text flex items-center gap-1.5">
                            {asset.is_pinned && <Pin size={11} className="text-indigo-500" />}
                            <span>{asset.title}</span>
                            {attCount > 0 && (
                              <span className="rounded px-1.5 py-0.5 text-[10px] p-badge-indigo border">
                                +{attCount} 图
                              </span>
                            )}
                            {asset.parent_asset && (
                              <span className="rounded px-1.5 py-0.5 text-[10px] z-muted z-text-sec">
                                关联: {asset.parent_asset.title}
                              </span>
                            )}
                          </div>
                          {asset.content && (
                            <div className="text-[11px] z-text-muted line-clamp-1 mt-0.5">
                              {asset.content}
                            </div>
                          )}
                        </td>
                        <td className="py-2.5 px-3">
                          <span className="rounded px-1.5 py-0.5 text-[10px] p-badge-indigo border">
                            {meta.label}
                          </span>
                        </td>
                        <td className="py-2.5 px-3 text-[11px] z-text-sec">
                          {col?.name || "--"}
                        </td>
                        <td className="py-2.5 px-3 text-[11px] z-text-muted">
                          {SOURCE_LABELS[asset.source] || asset.source}
                        </td>
                        <td className="py-2.5 px-3 text-right">
                          <div className="inline-flex items-center gap-1">
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                dispatchAssetToStudio(defaultTarget, asset);
                              }}
                              className="px-2 py-1 rounded-md text-[11px] p-badge-indigo border cursor-pointer"
                            >
                              发送到工坊
                            </button>
                            <button
                              type="button"
                              onClick={(e) => handleDeleteRequest(asset, e)}
                              className="p-1 rounded-md z-text-muted hover:text-rose-500 cursor-pointer"
                            >
                              <Trash2 size={13} />
                            </button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </div>

      {/* Right Detail Drawer */}
      {activeAsset && detailDraft && (
        <aside className="w-full lg:w-[460px] shrink-0 border-t lg:border-t-0 lg:border-l z-border z-surface flex flex-col min-h-0 overflow-hidden">
          <div className="px-4 py-3 border-b z-border flex items-center justify-between gap-2">
            <div className="flex items-center gap-2 min-w-0">
              <span className="rounded-md px-2 py-0.5 text-[10px] font-medium p-badge-indigo border">
                {(ASSET_TYPE_META[activeAsset.type] || ASSET_TYPE_META.prompt).label}
              </span>
              <span className="text-xs font-semibold z-text truncate">资产详情</span>
            </div>
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() => handleToggleFlag(activeAsset, "is_pinned")}
                className={`p-1.5 rounded-lg cursor-pointer ${
                  activeAsset.is_pinned ? "text-indigo-500 bg-indigo-500/10" : "z-text-muted hover:bg-muted"
                }`}
                title="置顶"
              >
                <Pin size={14} />
              </button>
              <button
                type="button"
                onClick={() => handleToggleFlag(activeAsset, "is_favorite")}
                className={`p-1.5 rounded-lg cursor-pointer ${
                  activeAsset.is_favorite ? "text-amber-500 bg-amber-500/10" : "z-text-muted hover:bg-muted"
                }`}
                title="星标"
              >
                <Star size={14} className={activeAsset.is_favorite ? "fill-amber-500" : ""} />
              </button>
              <button
                type="button"
                onClick={() => handleDeleteRequest(activeAsset)}
                className="p-1.5 rounded-lg z-text-muted hover:text-rose-500 hover:bg-muted cursor-pointer"
                title="删除资产"
              >
                <Trash2 size={14} />
              </button>
              <button
                type="button"
                onClick={() => setActiveAsset(null)}
                className="p-1.5 rounded-lg z-text-muted hover:bg-muted cursor-pointer"
                aria-label="关闭详情"
              >
                <X size={15} />
              </button>
            </div>
          </div>

          <div className="flex-1 overflow-y-auto p-4 space-y-3.5">
            {/* Bidirectional Parent Link for Child Image */}
            {activeAsset.parent_asset && (
              <div className="rounded-2xl border border-indigo-500/30 bg-indigo-500/[0.05] p-3 space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold text-indigo-600 dark:text-indigo-300">
                    <Link2 size={13} />
                    <span>所属提示词 / 角色设定</span>
                  </span>
                  <button
                    type="button"
                    onClick={() => void selectAssetById(activeAsset.parent_asset!.id)}
                    className="inline-flex items-center gap-0.5 text-[11px] text-indigo-500 hover:underline cursor-pointer"
                  >
                    <span>跳转查看</span>
                    <ArrowUpRight size={11} />
                  </button>
                </div>
                <div className="text-xs font-medium z-text">{activeAsset.parent_asset.title}</div>
                {activeAsset.parent_asset.content && (
                  <p className="text-[11px] z-text-muted line-clamp-3 font-mono-num">
                    {activeAsset.parent_asset.content}
                  </p>
                )}
                <button
                  type="button"
                  onClick={() =>
                    dispatchAssetToStudio(
                      "image",
                      buildAssetFromParentSummary(activeAsset.parent_asset!, activeAsset),
                      "bundle"
                    )
                  }
                  className="inline-flex items-center gap-1 rounded-lg bg-indigo-600 text-white px-2.5 py-1 text-[11px] font-medium hover:bg-indigo-500 cursor-pointer"
                >
                  <Sparkles size={11} />
                  <span>带提示词 + 此参考图发送到生图工坊</span>
                </button>
              </div>
            )}

            {/* Composite Gallery Carousel for Prompt / Character */}
            {activeAsset.attachments && activeAsset.attachments.length > 0 && (
              <div className="rounded-2xl border z-border p-2.5 space-y-2 z-muted/30">
                <div className="flex items-center justify-between text-[11px]">
                  <span className="font-semibold z-text flex items-center gap-1">
                    <Images size={13} className="text-indigo-500" />
                    <span>关联效果图画廊 ({activeAsset.attachments.length} 张)</span>
                  </span>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => {
                        const cur = activeAsset.attachments?.[activeGalleryIdx];
                        if (cur) void handleSetDetailCover(cur.thumb_url || cur.url || "");
                      }}
                      className="inline-flex items-center gap-0.5 text-indigo-500 hover:underline cursor-pointer"
                    >
                      <Crown size={11} />
                      <span>设为封面</span>
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        const cur = activeAsset.attachments?.[activeGalleryIdx];
                        if (cur) void selectAssetById(cur.id);
                      }}
                      className="inline-flex items-center gap-0.5 z-text-sec hover:z-text cursor-pointer"
                    >
                      <span>查看附图详情</span>
                      <ArrowUpRight size={11} />
                    </button>
                  </div>
                </div>
                {(() => {
                  const cur =
                    activeAsset.attachments?.[activeGalleryIdx] ||
                    activeAsset.attachments?.[0];
                  const curSrc = cur?.url || cur?.thumb_url || "";
                  return curSrc ? (
                    <div className="h-48 w-full rounded-xl overflow-hidden bg-black/5 dark:bg-black/30 border z-border flex items-center justify-center">
                      <img
                        src={curSrc}
                        alt={cur?.title || "附图预览"}
                        className="max-h-48 w-auto object-contain"
                      />
                    </div>
                  ) : null;
                })()}
                <div className="flex items-center gap-1.5 overflow-x-auto pb-1">
                  {activeAsset.attachments.map((att, idx) => (
                    <div key={att.id} className="relative shrink-0 group/thumb">
                      <button
                        type="button"
                        onClick={() => setActiveGalleryIdx(idx)}
                        className={`size-12 rounded-lg overflow-hidden border cursor-pointer ${
                          idx === activeGalleryIdx
                            ? "border-indigo-500 ring-2 ring-indigo-500/30"
                            : "z-border opacity-75 hover:opacity-100"
                        }`}
                      >
                        <img
                          src={att.thumb_url || toThumbImageUrl(att.url || "", 320) || att.url}
                          alt={att.title}
                          className="h-full w-full object-cover"
                        />
                      </button>
                      <button
                        type="button"
                        onClick={() => void handleDetachChild(att.id)}
                        title="解除此附图关联"
                        className="absolute -top-1 -right-1 hidden group-hover/thumb:flex size-4 items-center justify-center rounded-full bg-rose-600 text-white cursor-pointer"
                      >
                        <X size={9} />
                      </button>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {/* Cross-studio dispatch bar */}
            <div className="rounded-xl border z-border p-2.5 space-y-2 z-muted/40">
              <div className="text-[11px] font-medium z-text-sec">跨工坊一键复用</div>
              <div className="flex flex-wrap gap-1.5">
                {(
                  [
                    { target: "image", label: "生图工坊", icon: ImageIcon },
                    { target: "video", label: "视频工坊", icon: Video },
                    { target: "tts", label: "语音工坊", icon: Mic },
                    { target: "drama", label: "短剧工坊", icon: Film },
                    { target: "chat", label: "AI Copilot", icon: MessageSquare },
                  ] as Array<{
                    target: AssetDispatchTarget;
                    label: string;
                    icon: React.ComponentType<{ size?: number }>;
                  }>
                ).map(({ target, label, icon: TargetIcon }) => (
                  <button
                    key={target}
                    type="button"
                    onClick={() =>
                      dispatchAssetToStudio(
                        target,
                        activeAsset,
                        target === "image" &&
                          (activeAsset.cover_url || (activeAsset.attachments?.length || 0) > 0)
                          ? "bundle"
                          : "auto"
                      )
                    }
                    className="inline-flex items-center gap-1 rounded-lg border z-border z-surface px-2 py-1 text-[11px] z-text hover:border-indigo-500/50 cursor-pointer"
                  >
                    <TargetIcon size={11} />
                    <span>{label}</span>
                  </button>
                ))}
              </div>
            </div>

            {/* Type-Specific Form Fields */}
            <AssetTypeFormFields
              draft={detailDraft}
              onChange={setDetailDraft}
              collections={collections}
              compact
              galleryItems={detailGalleryDrafts}
              onAddGalleryFiles={
                activeAsset.type === "prompt" ||
                activeAsset.type === "character" ||
                activeAsset.type === "scene" ||
                activeAsset.type === "prop"
                  ? (files) => void handleAddDetailGalleryFiles(files)
                  : undefined
              }
              onRemoveGalleryItem={(id) => void handleDetachChild(id)}
              onSetCoverItem={(id) => {
                const found = activeAsset.attachments?.find((a) => a.id === id);
                if (found) void handleSetDetailCover(found.thumb_url || found.url || "");
              }}
              imagePreviewUrls={
                activeAsset.type === "image" && activeAsset.url ? [activeAsset.url] : []
              }
              aiModels={aiModels}
              selectedVisionModel={detailVisionModel}
              onChangeVisionModel={setDetailVisionModel}
              reversingPrompt={reversingDetail}
              reverseResult={detailReverseResult}
              onTriggerReversePrompt={
                activeAsset.type === "image"
                  ? () => void handleDetailReversePrompt()
                  : undefined
              }
              onApplyReverseToImage={(res) => {
                setDetailDraft((prev) =>
                  prev
                    ? {
                        ...prev,
                        title: res.title || prev.title,
                        content: res.prompt_en || prev.content,
                        content_zh: res.prompt_zh || prev.content_zh,
                        negative_prompt: res.negative_prompt || prev.negative_prompt,
                        variables: res.variables || prev.variables,
                        tagsText: (res.tags || []).join(", ") || prev.tagsText,
                        meta: {
                          ...prev.meta,
                          model: res.recommended_model || prev.meta.model,
                          size: res.recommended_size || prev.meta.size,
                        },
                      }
                    : prev
                );
              }}
              onUpgradeToPromptBundle={(res) =>
                void handleUpgradeDetailImageToPromptBundle(res)
              }
            />

            {activeVariables.length > 0 && (
              <div className="rounded-xl border z-border p-2.5 space-y-1.5">
                <div className="text-[11px] font-medium z-text-sec">
                  已入库变量槽位 ({activeVariables.length})
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {activeVariables.map((v) => (
                    <span
                      key={v.key}
                      className="rounded-md px-2 py-0.5 text-[10px] p-badge-indigo border"
                    >
                      [{v.key}] = {v.default_value || v.label}
                    </span>
                  ))}
                </div>
              </div>
            )}

            {Object.keys(activeMeta).length > 0 && (
              <div className="rounded-xl border z-border p-2.5 space-y-1 text-[10px] z-text-muted font-mono-num">
                <div className="text-[11px] font-medium z-text-sec font-sans">元信息摘要</div>
                <div className="flex flex-wrap gap-1.5">
                  {Object.entries(activeMeta).map(([k, v]) =>
                    v ? (
                      <span key={k} className="rounded-md px-2 py-0.5 z-muted z-text-sec">
                        {k}: {String(v)}
                      </span>
                    ) : null
                  )}
                </div>
              </div>
            )}

            <div className="rounded-xl border z-border p-2.5 space-y-1 text-[10px] z-text-muted font-mono-num">
              {activeAsset.url && (
                <div className="flex items-center justify-between gap-2">
                  <span className="truncate">URL: {activeAsset.url}</span>
                  <a
                    href={activeAsset.url}
                    target="_blank"
                    rel="noreferrer"
                    download
                    className="text-indigo-500 hover:underline shrink-0 inline-flex items-center gap-0.5"
                  >
                    <Download size={10} />
                    <span>下载</span>
                  </a>
                </div>
              )}
              {activeAsset.content_hash && (
                <div className="truncate">SHA-256: {activeAsset.content_hash}</div>
              )}
            </div>
          </div>

          <div className="px-4 py-3 border-t z-border flex items-center justify-end gap-2">
            <button
              type="button"
              onClick={handleSaveDetail}
              disabled={savingDetail}
              className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 text-white px-4 py-1.5 text-xs font-medium hover:bg-indigo-500 cursor-pointer disabled:opacity-50"
            >
              {savingDetail ? <Loader2 size={13} className="animate-spin" /> : <Check size={13} />}
              <span>保存修改</span>
            </button>
          </div>
        </aside>
      )}

      {/* Unified Smart Intake Modal */}
      <AssetSmartIntakeModal
        open={intakeOpen}
        onClose={() => setIntakeOpen(false)}
        collections={collections}
        defaultCollectionId={
          selectedCollection !== "all" && selectedCollection !== "__none__"
            ? selectedCollection
            : ""
        }
        initialPayload={intakePayload}
        onSaved={(msg) => {
          showToast("ok", msg);
          void loadAssets();
        }}
      />

      {/* Delete Composite Asset Confirmation */}
      {deleteConfirmAsset && (
        <div className="fixed inset-0 z-[135] flex items-center justify-center p-4">
          <div
            className="absolute inset-0 bg-black/45 backdrop-blur-[2px]"
            onClick={() => setDeleteConfirmAsset(null)}
          />
          <div className="relative w-full max-w-md rounded-2xl border z-border z-surface p-5 shadow-2xl space-y-3">
            <h3 className="text-sm font-semibold z-text">
              删除复合资产「{deleteConfirmAsset.title}」
            </h3>
            <p className="text-xs z-text-muted leading-relaxed">
              该资产当前关联了{" "}
              <strong className="z-text">{deleteConfirmAsset.attachment_count} 张效果图</strong>。
              请选择删除方式：
            </p>
            <div className="flex flex-col gap-2 pt-1">
              <button
                type="button"
                onClick={() => void performDeleteAsset(deleteConfirmAsset, false)}
                className="w-full rounded-xl border z-border px-3 py-2 text-xs font-medium z-text hover:bg-muted text-left cursor-pointer"
              >
                仅删除主提示词/设定，保留关联图片在「图片」库中（推荐）
              </button>
              <button
                type="button"
                onClick={() => void performDeleteAsset(deleteConfirmAsset, true)}
                className="w-full rounded-xl bg-rose-600 text-white px-3 py-2 text-xs font-medium hover:bg-rose-500 text-left cursor-pointer"
              >
                连带删除主资产及所有 {deleteConfirmAsset.attachment_count} 张关联附图
              </button>
              <button
                type="button"
                onClick={() => setDeleteConfirmAsset(null)}
                className="w-full rounded-xl px-3 py-1.5 text-xs z-text-muted hover:z-text cursor-pointer"
              >
                取消
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Collection Modal */}
      {collectionModalOpen && (
        <div className="fixed inset-0 z-[130] flex items-center justify-center p-4">
          <div
            className="absolute inset-0 bg-black/45 backdrop-blur-[2px]"
            onClick={() => setCollectionModalOpen(false)}
          />
          <form
            onSubmit={handleSaveCollection}
            className="relative w-full max-w-sm rounded-2xl border z-border z-surface p-5 shadow-2xl space-y-3"
          >
            <h3 className="text-sm font-semibold z-text">
              {editingCollection ? "编辑合集" : "新建合集"}
            </h3>
            <input
              type="text"
              required
              value={colForm.name}
              onChange={(e) => setColForm({ ...colForm, name: e.target.value })}
              placeholder="合集名称（如：短剧分镜参考、常用系统提示词）"
              className="w-full rounded-lg p-input px-3 py-2 text-xs"
            />
            <input
              type="text"
              value={colForm.description}
              onChange={(e) => setColForm({ ...colForm, description: e.target.value })}
              placeholder="描述（可选）"
              className="w-full rounded-lg p-input px-3 py-2 text-xs"
            />
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setCollectionModalOpen(false)}
                className="rounded-xl border z-border px-3 py-1.5 text-xs z-text-sec cursor-pointer"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={savingCol}
                className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 text-white px-4 py-1.5 text-xs font-medium cursor-pointer"
              >
                {savingCol && <Loader2 size={13} className="animate-spin" />}
                <span>保存</span>
              </button>
            </div>
          </form>
        </div>
      )}

      {/* Sync Existing Modal */}
      {syncModalOpen && (
        <div className="fixed inset-0 z-[130] flex items-center justify-center p-4">
          <div
            className="absolute inset-0 bg-black/45 backdrop-blur-[2px]"
            onClick={() => setSyncModalOpen(false)}
          />
          <div className="relative w-full max-w-md rounded-2xl border z-border z-surface p-5 shadow-2xl space-y-3">
            <h3 className="text-sm font-semibold z-text flex items-center gap-2">
              <RefreshCw size={15} className="text-indigo-500" />
              <span>从既有工坊历史一键同步转存</span>
            </h3>
            <p className="text-xs z-text-muted leading-relaxed">
              将会把已收藏的提示词广场模板、图像画廊作品、成功生成的视频片段以及自定义/克隆音色幂等转存到独立表{" "}
              <code className="px-1 rounded z-muted">user_assets</code> 中。后续清理工坊历史记录不会影响已入库资产。
            </p>
            <label className="flex items-center gap-2 text-xs z-text cursor-pointer">
              <input
                type="checkbox"
                checked={syncGalleryFavOnly}
                onChange={(e) => setSyncGalleryFavOnly(e.target.checked)}
              />
              <span>图像画廊仅同步已标星收藏（is_favorite）作品</span>
            </label>
            <div className="flex justify-end gap-2 pt-1">
              <button
                type="button"
                onClick={() => setSyncModalOpen(false)}
                className="rounded-xl border z-border px-3 py-1.5 text-xs z-text-sec cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                onClick={handleSyncExisting}
                disabled={syncingExisting}
                className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 text-white px-4 py-1.5 text-xs font-medium cursor-pointer disabled:opacity-50"
              >
                {syncingExisting && <Loader2 size={13} className="animate-spin" />}
                <span>开始同步转存</span>
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Import Modal */}
      {importModalOpen && (
        <div className="fixed inset-0 z-[130] flex items-center justify-center p-4">
          <div
            className="absolute inset-0 bg-black/45 backdrop-blur-[2px]"
            onClick={() => setImportModalOpen(false)}
          />
          <form
            onSubmit={handleImportSubmit}
            className="relative w-full max-w-lg rounded-2xl border z-border z-surface p-5 shadow-2xl space-y-3"
          >
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold z-text">批量导入 JSON / Markdown 资产包</h3>
              <button
                type="button"
                onClick={() => importFileRef.current?.click()}
                className="text-xs text-indigo-500 hover:underline cursor-pointer"
              >
                选择本地 .json / .md 文件
              </button>
              <input
                ref={importFileRef}
                type="file"
                accept=".json,.md,.markdown,.txt"
                className="hidden"
                onChange={async (e) => {
                  const f = e.target.files?.[0];
                  if (f) {
                    setImportText(await f.text());
                  }
                  e.target.value = "";
                }}
              />
            </div>
            <textarea
              rows={10}
              value={importText}
              onChange={(e) => setImportText(e.target.value)}
              placeholder="粘贴导出的 JSON 资产包或 Markdown 文档..."
              className="w-full rounded-lg p-input px-3 py-2 text-xs font-mono-num"
            />
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setImportModalOpen(false)}
                className="rounded-xl border z-border px-3 py-1.5 text-xs z-text-sec cursor-pointer"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={importing || !importText.trim()}
                className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 text-white px-4 py-1.5 text-xs font-medium cursor-pointer disabled:opacity-50"
              >
                {importing && <Loader2 size={13} className="animate-spin" />}
                <span>执行导入</span>
              </button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
};
