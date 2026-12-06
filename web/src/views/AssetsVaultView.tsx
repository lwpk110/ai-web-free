import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  BookmarkPlus,
  Check,
  ClipboardPaste,
  Copy,
  Download,
  ExternalLink,
  FileText,
  Film,
  FolderOpen,
  FolderPlus,
  Globe,
  Grid,
  Image as ImageIcon,
  List,
  Loader2,
  MessageSquare,
  Mic,
  Paperclip,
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
  UserCircle2,
  Video,
  X,
} from "lucide-react";
import {
  createAssetCollection,
  createUserAsset,
  deleteAssetCollection,
  deleteUserAsset,
  exportUserAssets,
  fetchURLToUserAsset,
  fetchUserAssets,
  importUserAssets,
  syncExistingToAssetVault,
  updateAssetCollection,
  updateUserAsset,
  uploadUserAsset,
  type AssetCollection,
  type PromptVariable,
  type UserAsset,
  type UserAssetType,
} from "../api/client";
import { ASSET_TYPE_META } from "../components/AssetVaultPickerModal";
import { triggerTextDownload } from "../components/ui";
import {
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
  "text",
  "file",
];

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function extractVariablePlaceholders(content: string): PromptVariable[] {
  const matches = content.match(/\[([^\[\]\n]{1,24})\]/g) || [];
  const seen = new Set<string>();
  const out: PromptVariable[] = [];
  for (const m of matches) {
    const key = m.slice(1, -1).trim();
    if (!key || seen.has(key)) continue;
    seen.add(key);
    out.push({ key, label: key, default_value: key });
  }
  return out;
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
  const [detailDraft, setDetailDraft] = useState<{
    title: string;
    sub_type: string;
    description: string;
    content: string;
    negative_prompt: string;
    variables_json: string;
    meta_json: string;
    collection_id: string;
    tagsText: string;
  } | null>(null);
  const [savingDetail, setSavingDetail] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  // Modals
  const [createModalOpen, setCreateModalOpen] = useState(false);
  const [createForm, setCreateForm] = useState({
    type: "prompt" as UserAssetType,
    sub_type: "image",
    title: "",
    description: "",
    content: "",
    negative_prompt: "",
    variables_json: "[]",
    meta_model: "",
    meta_size: "",
    meta_mode: "",
    collection_id: "",
    tagsText: "",
    is_pinned: false,
  });
  const [creating, setCreating] = useState(false);

  const [urlModalOpen, setUrlModalOpen] = useState(false);
  const [urlForm, setUrlForm] = useState({
    url: "",
    type: "auto",
    title: "",
    collection_id: "",
    tagsText: "",
  });
  const [fetchingUrl, setFetchingUrl] = useState(false);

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

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const importFileRef = useRef<HTMLInputElement | null>(null);

  const showToast = useCallback((kind: "ok" | "err", text: string) => {
    setToast({ kind, text });
    window.setTimeout(() => {
      setToast((cur) => (cur?.text === text ? null : cur));
    }, 3500);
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
  }, [selectedType, selectedCollection, selectedSource, onlyPinned, onlyFavorite, searchQuery, showToast]);

  useEffect(() => {
    const t = window.setTimeout(() => {
      void loadAssets();
    }, 100);
    return () => window.clearTimeout(t);
  }, [loadAssets]);

  useEffect(() => {
    if (!activeAsset) {
      setDetailDraft(null);
      return;
    }
    setDetailDraft({
      title: activeAsset.title,
      sub_type: activeAsset.sub_type || "",
      description: activeAsset.description || "",
      content: activeAsset.content || "",
      negative_prompt: activeAsset.negative_prompt || "",
      variables_json: activeAsset.variables_json || "",
      meta_json: activeAsset.meta_json || "",
      collection_id: activeAsset.collection_id || "",
      tagsText: (activeAsset.tags || []).join(", "),
    });
  }, [activeAsset]);

  const handleUploadFiles = useCallback(
    async (files: FileList | File[], source = "upload") => {
      const arr = Array.from(files);
      if (arr.length === 0) return;
      let okCount = 0;
      let dupCount = 0;
      for (const file of arr) {
        try {
          const res = await uploadUserAsset({
            file,
            collection_id:
              selectedCollection !== "all" && selectedCollection !== "__none__"
                ? selectedCollection
                : undefined,
            source,
          });
          if (res.deduplicated) dupCount++;
          else okCount++;
        } catch (err) {
          showToast("err", err instanceof Error ? err.message : `上传 ${file.name} 失败`);
        }
      }
      if (okCount > 0 || dupCount > 0) {
        showToast(
          "ok",
          `已入库 ${okCount} 项${dupCount > 0 ? `，SHA-256 去重复用 ${dupCount} 项` : ""}`
        );
        void loadAssets();
      }
    },
    [selectedCollection, loadAssets, showToast]
  );

  // Global Ctrl+V paste support on AssetsVaultView
  useEffect(() => {
    const onPaste = async (e: ClipboardEvent) => {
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
      const imageFiles: File[] = [];
      for (const item of Array.from(items)) {
        if (item.kind === "file") {
          const f = item.getAsFile();
          if (f) imageFiles.push(f);
        }
      }
      if (imageFiles.length > 0) {
        e.preventDefault();
        await handleUploadFiles(imageFiles, "clipboard");
        return;
      }
      const text = e.clipboardData?.getData("text/plain")?.trim();
      if (text) {
        e.preventDefault();
        try {
          const isURL = /^https?:\/\/\S+$/i.test(text);
          if (isURL) {
            setUrlForm((prev) => ({ ...prev, url: text }));
            setUrlModalOpen(true);
            return;
          }
          const firstLine = text.split("\n")[0].trim().slice(0, 42) || "剪贴板片段";
          const res = await createUserAsset({
            type: "prompt",
            sub_type: "general",
            title: firstLine,
            content: text,
            collection_id:
              selectedCollection !== "all" && selectedCollection !== "__none__"
                ? selectedCollection
                : undefined,
            source: "clipboard",
          });
          showToast("ok", res.deduplicated ? "剪贴板内容已在库中（SHA-256 去重）" : "已粘贴收藏到资产库");
          void loadAssets();
        } catch (err) {
          showToast("err", err instanceof Error ? err.message : "粘贴保存失败");
        }
      }
    };
    window.addEventListener("paste", onPaste);
    return () => window.removeEventListener("paste", onPaste);
  }, [handleUploadFiles, selectedCollection, loadAssets, showToast]);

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

  const handleDeleteAsset = async (asset: UserAsset, e?: React.MouseEvent) => {
    if (e) e.stopPropagation();
    try {
      await deleteUserAsset(asset.id);
      setAssets((prev) => prev.filter((a) => a.id !== asset.id));
      setTotal((t) => Math.max(0, t - 1));
      if (activeAsset?.id === asset.id) setActiveAsset(null);
      showToast("ok", `已删除「${asset.title}」`);
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "删除失败");
    }
  };

  const handleSaveDetail = async () => {
    if (!activeAsset || !detailDraft) return;
    setSavingDetail(true);
    try {
      const tags = detailDraft.tagsText
        .split(",")
        .map((t) => t.trim())
        .filter(Boolean);
      const updated = await updateUserAsset(activeAsset.id, {
        title: detailDraft.title,
        sub_type: detailDraft.sub_type,
        description: detailDraft.description,
        content: detailDraft.content,
        negative_prompt: detailDraft.negative_prompt,
        variables_json: detailDraft.variables_json,
        meta_json: detailDraft.meta_json,
        collection_id: detailDraft.collection_id,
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

  const handleCreateSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!createForm.title.trim() && !createForm.content.trim()) {
      showToast("err", "请填写标题或正文内容");
      return;
    }
    setCreating(true);
    try {
      const tags = createForm.tagsText
        .split(",")
        .map((t) => t.trim())
        .filter(Boolean);
      const metaObj: Record<string, string> = {};
      if (createForm.meta_model.trim()) metaObj.model = createForm.meta_model.trim();
      if (createForm.meta_size.trim()) metaObj.size = createForm.meta_size.trim();
      if (createForm.meta_mode.trim()) metaObj.mode = createForm.meta_mode.trim();

      let varsJson = createForm.variables_json.trim();
      if ((!varsJson || varsJson === "[]") && createForm.type === "prompt") {
        const extracted = extractVariablePlaceholders(createForm.content);
        if (extracted.length > 0) {
          varsJson = JSON.stringify(extracted);
        }
      }

      const res = await createUserAsset({
        type: createForm.type,
        sub_type: createForm.sub_type,
        title:
          createForm.title.trim() ||
          createForm.content.trim().slice(0, 36) ||
          "未命名资产",
        description: createForm.description.trim(),
        content: createForm.content,
        negative_prompt: createForm.negative_prompt,
        variables_json: varsJson,
        meta_json: Object.keys(metaObj).length > 0 ? JSON.stringify(metaObj) : "",
        collection_id: createForm.collection_id,
        tags,
        is_pinned: createForm.is_pinned,
        source: "manual",
      });
      setCreateModalOpen(false);
      setCreateForm({
        type: "prompt",
        sub_type: "image",
        title: "",
        description: "",
        content: "",
        negative_prompt: "",
        variables_json: "[]",
        meta_model: "",
        meta_size: "",
        meta_mode: "",
        collection_id: "",
        tagsText: "",
        is_pinned: false,
      });
      showToast("ok", res.deduplicated ? "内容与已有资产相同，已自动合并去重" : "资产已保存到资产库");
      void loadAssets();
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "创建失败");
    } finally {
      setCreating(false);
    }
  };

  const handleFetchUrlSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!urlForm.url.trim()) return;
    setFetchingUrl(true);
    try {
      const tags = urlForm.tagsText
        .split(",")
        .map((t) => t.trim())
        .filter(Boolean);
      const res = await fetchURLToUserAsset({
        url: urlForm.url.trim(),
        type: urlForm.type,
        title: urlForm.title.trim(),
        collection_id: urlForm.collection_id,
        tags,
      });
      setUrlModalOpen(false);
      setUrlForm({ url: "", type: "auto", title: "", collection_id: "", tagsText: "" });
      showToast("ok", res.deduplicated ? "远端资源与已有资产相同（SHA-256 去重）" : `已抓存「${res.asset.title}」`);
      void loadAssets();
    } catch (err) {
      showToast("err", err instanceof Error ? err.message : "URL 抓存失败");
    } finally {
      setFetchingUrl(false);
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
        collection_id: selectedCollection !== "all" && selectedCollection !== "__none__" ? selectedCollection : undefined,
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
        `导入完成：新增 ${res.imported} 条，去重 ${res.deduplicated} 条${res.failed > 0 ? `，失败 ${res.failed} 条` : ""}`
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
          void handleUploadFiles(e.dataTransfer.files, "upload");
        }
      }}
    >
      {/* Drag overlay */}
      {dragActive && (
        <div className="absolute inset-0 z-50 flex items-center justify-center bg-indigo-500/10 border-2 border-dashed border-indigo-500 backdrop-blur-[2px] pointer-events-none">
          <div className="p-card rounded-2xl px-6 py-4 flex items-center gap-3 shadow-xl">
            <UploadCloud size={22} className="text-indigo-500" />
            <span className="text-sm font-semibold z-text">松开鼠标立即上传到统一资产库（支持图片 / 视频 / 音频 / 文档）</span>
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
                placeholder="搜索提示词、角色、标签或内容... (支持 Ctrl+V 粘贴/拖拽)"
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
              onClick={() => setCreateModalOpen(true)}
              className="inline-flex items-center gap-1.5 rounded-xl px-3 py-1.5 text-xs font-medium bg-indigo-600 text-white hover:bg-indigo-500 cursor-pointer shadow-sm"
            >
              <Plus size={13} />
              <span>新建提示词/设定</span>
            </button>
            <button
              type="button"
              onClick={() => fileInputRef.current?.click()}
              className="inline-flex items-center gap-1.5 rounded-xl border z-border z-surface px-2.5 py-1.5 text-xs z-text hover:bg-muted cursor-pointer"
            >
              <Upload size={13} />
              <span>上传文件</span>
            </button>
            <input
              ref={fileInputRef}
              type="file"
              multiple
              className="hidden"
              onChange={(e) => {
                if (e.target.files) void handleUploadFiles(e.target.files, "upload");
                e.target.value = "";
              }}
            />
            <button
              type="button"
              onClick={() => setUrlModalOpen(true)}
              className="inline-flex items-center gap-1.5 rounded-xl border z-border z-surface px-2.5 py-1.5 text-xs z-text hover:bg-muted cursor-pointer"
            >
              <Globe size={13} />
              <span>URL 抓存</span>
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
                支持直接 <strong>Ctrl+V 粘贴文本/图片/URL</strong>、拖拽文件到此页面、
                点击「同步既有收藏」一键导入画廊与提示词广场收藏，或在任意创作工坊点击「⭐ 收藏入库」。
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
                  onClick={() => setCreateModalOpen(true)}
                  className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 text-white px-3 py-1.5 text-xs font-medium hover:bg-indigo-500 cursor-pointer"
                >
                  <Plus size={13} />
                  <span>新建第一条资产</span>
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
                    : asset.type === "character" && asset.url
                      ? toThumbImageUrl(asset.url, 480)
                      : "";
                const defaultTarget = resolveDefaultTargetForAsset(asset);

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
                          {asset.sub_type ? <span className="opacity-75">· {asset.sub_type}</span> : null}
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
                      <div className="h-36 w-full rounded-xl overflow-hidden z-muted border z-border">
                        <img
                          src={previewImg}
                          alt={asset.title}
                          className="h-full w-full object-cover"
                          loading="lazy"
                        />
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
                      {(asset.content || asset.description) && (
                        <p className="mt-1 text-[11px] z-text-muted line-clamp-3 whitespace-pre-wrap leading-relaxed">
                          {asset.content || asset.description}
                        </p>
                      )}
                    </div>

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
                            dispatchAssetToStudio(defaultTarget, asset);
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
                              onClick={(e) => handleDeleteAsset(asset, e)}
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
        <aside className="w-full lg:w-[400px] shrink-0 border-t lg:border-t-0 lg:border-l z-border z-surface flex flex-col min-h-0 overflow-hidden">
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
                onClick={() => handleDeleteAsset(activeAsset)}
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

          <div className="flex-1 overflow-y-auto p-4 space-y-3">
            {/* Media Preview */}
            {activeAsset.type === "image" && activeAsset.url && (
              <div className="rounded-xl overflow-hidden border z-border z-muted">
                <img
                  src={activeAsset.url}
                  alt={activeAsset.title}
                  className="w-full max-h-60 object-contain"
                />
              </div>
            )}
            {activeAsset.type === "video" && activeAsset.url && (
              <video
                src={activeAsset.url}
                controls
                className="w-full max-h-56 rounded-xl border z-border bg-black"
              />
            )}
            {activeAsset.type === "audio" && activeAsset.url && (
              <audio src={activeAsset.url} controls className="w-full" />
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
                    onClick={() => dispatchAssetToStudio(target, activeAsset)}
                    className="inline-flex items-center gap-1 rounded-lg border z-border z-surface px-2 py-1 text-[11px] z-text hover:border-indigo-500/50 cursor-pointer"
                  >
                    <TargetIcon size={11} />
                    <span>{label}</span>
                  </button>
                ))}
              </div>
            </div>

            {/* Editable Metadata */}
            <div className="space-y-2.5 text-xs">
              <label className="block space-y-1">
                <span className="text-[11px] z-text-muted">标题</span>
                <input
                  type="text"
                  value={detailDraft.title}
                  onChange={(e) => setDetailDraft({ ...detailDraft, title: e.target.value })}
                  className="w-full rounded-lg p-input px-2.5 py-1.5 text-xs"
                />
              </label>

              <div className="grid grid-cols-2 gap-2">
                <label className="block space-y-1">
                  <span className="text-[11px] z-text-muted">子场景</span>
                  <input
                    type="text"
                    value={detailDraft.sub_type}
                    onChange={(e) => setDetailDraft({ ...detailDraft, sub_type: e.target.value })}
                    placeholder="image / video / chat_system..."
                    className="w-full rounded-lg p-input px-2.5 py-1.5 text-xs"
                  />
                </label>
                <label className="block space-y-1">
                  <span className="text-[11px] z-text-muted">所属合集</span>
                  <select
                    value={detailDraft.collection_id}
                    onChange={(e) =>
                      setDetailDraft({ ...detailDraft, collection_id: e.target.value })
                    }
                    className="w-full rounded-lg p-input px-2.5 py-1.5 text-xs"
                  >
                    <option value="">未归档</option>
                    {collections.map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.name}
                      </option>
                    ))}
                  </select>
                </label>
              </div>

              <label className="block space-y-1">
                <span className="text-[11px] z-text-muted">标签（逗号分隔）</span>
                <input
                  type="text"
                  value={detailDraft.tagsText}
                  onChange={(e) => setDetailDraft({ ...detailDraft, tagsText: e.target.value })}
                  className="w-full rounded-lg p-input px-2.5 py-1.5 text-xs"
                />
              </label>

              <label className="block space-y-1">
                <span className="text-[11px] z-text-muted">描述 / 备注</span>
                <input
                  type="text"
                  value={detailDraft.description}
                  onChange={(e) => setDetailDraft({ ...detailDraft, description: e.target.value })}
                  className="w-full rounded-lg p-input px-2.5 py-1.5 text-xs"
                />
              </label>

              <label className="block space-y-1">
                <div className="flex items-center justify-between">
                  <span className="text-[11px] z-text-muted">正文 / 正向提示词 / 设定内容</span>
                  {detailDraft.content && (
                    <button
                      type="button"
                      onClick={() => void handleCopy("detail-content", detailDraft.content)}
                      className="text-[10px] text-indigo-500 hover:underline cursor-pointer"
                    >
                      {copiedKey === "detail-content" ? "已复制" : "复制"}
                    </button>
                  )}
                </div>
                <textarea
                  rows={5}
                  value={detailDraft.content}
                  onChange={(e) => setDetailDraft({ ...detailDraft, content: e.target.value })}
                  className="w-full rounded-lg p-input px-2.5 py-1.5 text-xs font-mono-num"
                />
              </label>

              {(activeAsset.type === "prompt" || detailDraft.negative_prompt) && (
                <label className="block space-y-1">
                  <span className="text-[11px] z-text-muted">负向提示词 (Negative Prompt)</span>
                  <textarea
                    rows={2}
                    value={detailDraft.negative_prompt}
                    onChange={(e) =>
                      setDetailDraft({ ...detailDraft, negative_prompt: e.target.value })
                    }
                    className="w-full rounded-lg p-input px-2.5 py-1.5 text-xs font-mono-num"
                  />
                </label>
              )}

              {activeVariables.length > 0 && (
                <div className="rounded-xl border z-border p-2.5 space-y-1.5">
                  <div className="text-[11px] font-medium z-text-sec">
                    变量槽位 ({activeVariables.length})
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
                <div className="rounded-xl border z-border p-2.5 space-y-1">
                  <div className="text-[11px] font-medium z-text-sec">推荐参数</div>
                  <div className="flex flex-wrap gap-1.5">
                    {Object.entries(activeMeta).map(([k, v]) =>
                      v ? (
                        <span
                          key={k}
                          className="rounded-md px-2 py-0.5 text-[10px] z-muted z-text-sec font-mono-num"
                        >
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

      {/* Create Prompt / Character / Text Modal */}
      {createModalOpen && (
        <div className="fixed inset-0 z-[130] flex items-center justify-center p-4">
          <div
            className="absolute inset-0 bg-black/45 backdrop-blur-[2px]"
            onClick={() => setCreateModalOpen(false)}
          />
          <form
            onSubmit={handleCreateSubmit}
            className="relative w-full max-w-xl rounded-2xl border z-border z-surface p-5 shadow-2xl space-y-3 max-h-[88vh] overflow-y-auto"
          >
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold z-text flex items-center gap-2">
                <BookmarkPlus size={16} className="text-indigo-500" />
                <span>新建创意资产</span>
              </h3>
              <button
                type="button"
                onClick={() => setCreateModalOpen(false)}
                className="p-1 rounded hover:bg-muted z-text-muted cursor-pointer"
              >
                <X size={16} />
              </button>
            </div>

            <div className="grid grid-cols-2 gap-2.5 text-xs">
              <label className="space-y-1">
                <span className="text-[11px] z-text-muted">资产类型</span>
                <select
                  value={createForm.type}
                  onChange={(e) =>
                    setCreateForm({
                      ...createForm,
                      type: e.target.value as UserAssetType,
                    })
                  }
                  className="w-full rounded-lg p-input px-2.5 py-1.5"
                >
                  <option value="prompt">提示词 (Prompt)</option>
                  <option value="character">角色设定卡 (Character)</option>
                  <option value="text">文本 / 脚本 (Text)</option>
                </select>
              </label>
              <label className="space-y-1">
                <span className="text-[11px] z-text-muted">适用子场景</span>
                <select
                  value={createForm.sub_type}
                  onChange={(e) => setCreateForm({ ...createForm, sub_type: e.target.value })}
                  className="w-full rounded-lg p-input px-2.5 py-1.5"
                >
                  <option value="image">生图 (image)</option>
                  <option value="video">视频 (video)</option>
                  <option value="chat_system">对话系统提示词 (chat_system)</option>
                  <option value="general">通用 (general)</option>
                </select>
              </label>
            </div>

            <div className="grid grid-cols-2 gap-2.5 text-xs">
              <label className="space-y-1">
                <span className="text-[11px] z-text-muted">标题</span>
                <input
                  type="text"
                  value={createForm.title}
                  onChange={(e) => setCreateForm({ ...createForm, title: e.target.value })}
                  placeholder="如：赛博雨夜人物精绘模板"
                  className="w-full rounded-lg p-input px-2.5 py-1.5"
                />
              </label>
              <label className="space-y-1">
                <span className="text-[11px] z-text-muted">所属合集</span>
                <select
                  value={createForm.collection_id}
                  onChange={(e) =>
                    setCreateForm({ ...createForm, collection_id: e.target.value })
                  }
                  className="w-full rounded-lg p-input px-2.5 py-1.5"
                >
                  <option value="">未归档</option>
                  {collections.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
                </select>
              </label>
            </div>

            <label className="block space-y-1 text-xs">
              <span className="text-[11px] z-text-muted">
                正文内容（提示词支持 `[变量名]` 占位符自动识别）
              </span>
              <textarea
                rows={4}
                value={createForm.content}
                onChange={(e) => setCreateForm({ ...createForm, content: e.target.value })}
                placeholder="输入提示词、角色设定或文本脚本..."
                className="w-full rounded-lg p-input px-2.5 py-1.5 font-mono-num"
              />
            </label>

            {createForm.type === "prompt" && (
              <>
                <label className="block space-y-1 text-xs">
                  <span className="text-[11px] z-text-muted">负向提示词 (可选)</span>
                  <input
                    type="text"
                    value={createForm.negative_prompt}
                    onChange={(e) =>
                      setCreateForm({ ...createForm, negative_prompt: e.target.value })
                    }
                    placeholder="blurry, lowres, deformed..."
                    className="w-full rounded-lg p-input px-2.5 py-1.5 font-mono-num"
                  />
                </label>
                <div className="grid grid-cols-3 gap-2 text-xs">
                  <input
                    type="text"
                    value={createForm.meta_model}
                    onChange={(e) => setCreateForm({ ...createForm, meta_model: e.target.value })}
                    placeholder="推荐模型 (如 flux-schnell)"
                    className="rounded-lg p-input px-2.5 py-1.5"
                  />
                  <input
                    type="text"
                    value={createForm.meta_size}
                    onChange={(e) => setCreateForm({ ...createForm, meta_size: e.target.value })}
                    placeholder="推荐画幅 (如 1024x1024)"
                    className="rounded-lg p-input px-2.5 py-1.5"
                  />
                  <input
                    type="text"
                    value={createForm.meta_mode}
                    onChange={(e) => setCreateForm({ ...createForm, meta_mode: e.target.value })}
                    placeholder="模式 (generations/edits)"
                    className="rounded-lg p-input px-2.5 py-1.5"
                  />
                </div>
              </>
            )}

            <div className="grid grid-cols-2 gap-2.5 text-xs items-center">
              <input
                type="text"
                value={createForm.tagsText}
                onChange={(e) => setCreateForm({ ...createForm, tagsText: e.target.value })}
                placeholder="标签，逗号分隔 (如 赛博, 人像)"
                className="rounded-lg p-input px-2.5 py-1.5"
              />
              <label className="inline-flex items-center gap-2 text-xs z-text-sec cursor-pointer">
                <input
                  type="checkbox"
                  checked={createForm.is_pinned}
                  onChange={(e) => setCreateForm({ ...createForm, is_pinned: e.target.checked })}
                />
                <span>保存后立即置顶</span>
              </label>
            </div>

            <div className="flex justify-end gap-2 pt-2">
              <button
                type="button"
                onClick={() => setCreateModalOpen(false)}
                className="rounded-xl border z-border px-3.5 py-1.5 text-xs z-text-sec hover:bg-muted cursor-pointer"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={creating}
                className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 text-white px-4 py-1.5 text-xs font-medium hover:bg-indigo-500 cursor-pointer disabled:opacity-50"
              >
                {creating && <Loader2 size={13} className="animate-spin" />}
                <span>保存入库</span>
              </button>
            </div>
          </form>
        </div>
      )}

      {/* URL Fetch Modal */}
      {urlModalOpen && (
        <div className="fixed inset-0 z-[130] flex items-center justify-center p-4">
          <div
            className="absolute inset-0 bg-black/45 backdrop-blur-[2px]"
            onClick={() => setUrlModalOpen(false)}
          />
          <form
            onSubmit={handleFetchUrlSubmit}
            className="relative w-full max-w-md rounded-2xl border z-border z-surface p-5 shadow-2xl space-y-3"
          >
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold z-text flex items-center gap-2">
                <Globe size={16} className="text-indigo-500" />
                <span>从公开 URL 安全抓存资产</span>
              </h3>
              <button
                type="button"
                onClick={() => setUrlModalOpen(false)}
                className="p-1 rounded hover:bg-muted z-text-muted cursor-pointer"
              >
                <X size={16} />
              </button>
            </div>
            <input
              type="url"
              required
              value={urlForm.url}
              onChange={(e) => setUrlForm({ ...urlForm, url: e.target.value })}
              placeholder="https://example.com/reference.png"
              className="w-full rounded-lg p-input px-3 py-2 text-xs"
            />
            <div className="grid grid-cols-2 gap-2 text-xs">
              <select
                value={urlForm.type}
                onChange={(e) => setUrlForm({ ...urlForm, type: e.target.value })}
                className="rounded-lg p-input px-2.5 py-1.5"
              >
                <option value="auto">自动识别类型</option>
                <option value="image">图片 (image)</option>
                <option value="video">视频 (video)</option>
                <option value="audio">音频 (audio)</option>
                <option value="file">通用文件 (file)</option>
              </select>
              <select
                value={urlForm.collection_id}
                onChange={(e) => setUrlForm({ ...urlForm, collection_id: e.target.value })}
                className="rounded-lg p-input px-2.5 py-1.5"
              >
                <option value="">未归档</option>
                {collections.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name}
                  </option>
                ))}
              </select>
            </div>
            <input
              type="text"
              value={urlForm.title}
              onChange={(e) => setUrlForm({ ...urlForm, title: e.target.value })}
              placeholder="自定义名称（留空则自动提取文件名）"
              className="w-full rounded-lg p-input px-3 py-1.5 text-xs"
            />
            <input
              type="text"
              value={urlForm.tagsText}
              onChange={(e) => setUrlForm({ ...urlForm, tagsText: e.target.value })}
              placeholder="标签，逗号分隔"
              className="w-full rounded-lg p-input px-3 py-1.5 text-xs"
            />
            <div className="flex justify-end gap-2 pt-1">
              <button
                type="button"
                onClick={() => setUrlModalOpen(false)}
                className="rounded-xl border z-border px-3 py-1.5 text-xs z-text-sec cursor-pointer"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={fetchingUrl}
                className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 text-white px-4 py-1.5 text-xs font-medium cursor-pointer disabled:opacity-50"
              >
                {fetchingUrl && <Loader2 size={13} className="animate-spin" />}
                <span>下载并入库</span>
              </button>
            </div>
          </form>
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
