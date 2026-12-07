import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  Check,
  CheckSquare,
  ClipboardPaste,
  Globe,
  Layers,
  Loader2,
  Pin,
  Sparkles,
  Square,
  Upload,
  Wand2,
  X,
} from "lucide-react";
import {
  aiParseAsset,
  createUserAsset,
  createUserAssetBundle,
  extractURLForAsset,
  fetchAssetAIModels,
  fetchURLToUserAsset,
  reversePromptFromImage,
  uploadUserAsset,
  type AssetAIModelInfo,
  type AssetCollection,
  type BundleAttachmentInput,
  type ExtractURLCandidateImage,
  type ReversePromptResponse,
  type UserAssetType,
} from "../api/client";
import {
  AssetTypeFormFields,
  createEmptyAssetDraft,
  defaultSubTypeForAssetType,
  draftStateToMetaJSON,
  extractVariablesFromText,
  type AssetDraftState,
  type GalleryItemDraft,
} from "./AssetTypeFormFields";
import { ASSET_TYPE_META } from "./AssetVaultPickerModal";

export const AUTO_REVERSE_STORAGE_KEY = "ai_web_free_asset_auto_reverse";
const VISION_MODEL_STORAGE_KEY = "ai_web_free_asset_vision_model";

export interface SmartIntakeInitialPayload {
  kind: "empty" | "files" | "text" | "url" | "upload_trigger";
  files?: File[];
  rawText?: string;
  rawHtml?: string;
  url?: string;
  defaultType?: UserAssetType;
}

export interface AssetSmartIntakeModalProps {
  open: boolean;
  onClose: () => void;
  collections: AssetCollection[];
  defaultCollectionId?: string;
  initialPayload?: SmartIntakeInitialPayload | null;
  onSaved: (message: string) => void;
}

const ALL_INTAKE_TYPES: UserAssetType[] = [
  "prompt",
  "image",
  "character",
  "scene",
  "prop",
  "video",
  "audio",
  "text",
  "file",
];

function fileToDataURL(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(typeof reader.result === "string" ? reader.result : "");
    reader.onerror = () => reject(reader.error || new Error("读取文件失败"));
    reader.readAsDataURL(file);
  });
}

function inferTypeFromFile(file: File): UserAssetType {
  const mt = (file.type || "").toLowerCase();
  const name = file.name.toLowerCase();
  if (mt.startsWith("image/") || /\.(png|jpe?g|webp|gif)$/.test(name)) return "image";
  if (mt.startsWith("video/") || /\.(mp4|webm|mov|m4v)$/.test(name)) return "video";
  if (mt.startsWith("audio/") || /\.(mp3|wav|ogg|m4a|flac)$/.test(name)) return "audio";
  if (mt.startsWith("text/") || /\.(txt|md|markdown)$/.test(name)) return "text";
  return "file";
}

function isLikelySingleURL(text: string): boolean {
  return /^https?:\/\/[^\s]+$/i.test(text.trim());
}

export const AssetSmartIntakeModal: React.FC<AssetSmartIntakeModalProps> = ({
  open,
  onClose,
  collections,
  defaultCollectionId = "",
  initialPayload,
  onSaved,
}) => {
  const [draft, setDraft] = useState<AssetDraftState>(() =>
    createEmptyAssetDraft("prompt", defaultCollectionId)
  );
  const [sourceTag, setSourceTag] = useState("manual");
  const [queuedFiles, setQueuedFiles] = useState<
    Array<{ id: string; file: File; previewUrl: string }>
  >([]);
  const [activeImageIndex, setActiveImageIndex] = useState(0);
  const [galleryItems, setGalleryItems] = useState<GalleryItemDraft[]>([]);

  // URL Extractor state
  const [urlInput, setUrlInput] = useState("");
  const [useBrowserFallback, setUseBrowserFallback] = useState(false);
  const [extractingUrl, setExtractingUrl] = useState(false);
  const [extractLayer, setExtractLayer] = useState<string>("");
  const [candidateImages, setCandidateImages] = useState<ExtractURLCandidateImage[]>([]);
  const [selectedCandidateUrls, setSelectedCandidateUrls] = useState<Record<string, boolean>>({});

  // AI Models, Parsing & Reverse Prompt state
  const [aiModels, setAiModels] = useState<AssetAIModelInfo[]>([]);
  const [selectedVisionModel, setSelectedVisionModel] = useState<string>(() => {
    try {
      return window.localStorage.getItem(VISION_MODEL_STORAGE_KEY) || "auto";
    } catch {
      return "auto";
    }
  });
  const [autoReverse, setAutoReverse] = useState<boolean>(() => {
    try {
      const saved = window.localStorage.getItem(AUTO_REVERSE_STORAGE_KEY);
      return saved === null ? true : saved === "true";
    } catch {
      return true;
    }
  });
  const [aiParsing, setAiParsing] = useState(false);
  const [aiStatusNote, setAiStatusNote] = useState<string>("");
  const [reversingPrompt, setReversingPrompt] = useState(false);
  const [reverseResult, setReverseResult] = useState<ReversePromptResponse | null>(null);

  const [saving, setSaving] = useState(false);
  const [errorMsg, setErrorMsg] = useState("");
  const [dragOver, setDragOver] = useState(false);

  const quickFileInputRef = useRef<HTMLInputElement | null>(null);
  const initializedRef = useRef(false);

  // Cleanup object URLs on unmount or reset
  const cleanupPreviews = useCallback(
    (items: Array<{ previewUrl: string }>) => {
      items.forEach((item) => {
        if (item.previewUrl.startsWith("blob:")) {
          URL.revokeObjectURL(item.previewUrl);
        }
      });
    },
    []
  );

  useEffect(() => {
    if (!open) {
      initializedRef.current = false;
      return;
    }
    fetchAssetAIModels()
      .then((res) => {
        setAiModels(res.models || []);
        if (
          res.default_vision_model &&
          (!selectedVisionModel || selectedVisionModel === "auto")
        ) {
          // keep "auto" or allow user override; auto already picks best
        }
      })
      .catch(() => {
        // ignore if pool not configured
      });
  }, [open, selectedVisionModel]);

  const handleToggleAutoReverse = (next: boolean) => {
    setAutoReverse(next);
    try {
      window.localStorage.setItem(AUTO_REVERSE_STORAGE_KEY, String(next));
    } catch {
      // ignore
    }
  };

  const handleChangeVisionModel = (model: string) => {
    setSelectedVisionModel(model);
    try {
      window.localStorage.setItem(VISION_MODEL_STORAGE_KEY, model);
    } catch {
      // ignore
    }
  };

  const applyAIDraftToForm = useCallback(
    (
      aiDraft: {
        type?: UserAssetType;
        sub_type?: string;
        title?: string;
        description?: string;
        content?: string;
        content_zh?: string;
        negative_prompt?: string;
        tags?: string[];
        variables?: Array<{ key: string; label: string; default_value: string }>;
        meta?: Record<string, unknown>;
      },
      extra?: { sourceUrl?: string }
    ) => {
      setDraft((prev) => {
        const nextType = aiDraft.type || prev.type;
        const nextMeta = { ...prev.meta, ...(aiDraft.meta || {}) };
        const str = (v: unknown) => (typeof v === "string" ? v : v != null ? String(v) : "");
        return {
          ...prev,
          type: nextType,
          sub_type: aiDraft.sub_type || defaultSubTypeForAssetType(nextType),
          title: aiDraft.title || prev.title,
          description: aiDraft.description || prev.description,
          content: aiDraft.content ?? prev.content,
          content_zh: aiDraft.content_zh ?? prev.content_zh,
          negative_prompt: aiDraft.negative_prompt ?? prev.negative_prompt,
          variables:
            aiDraft.variables && aiDraft.variables.length > 0
              ? aiDraft.variables
              : extractVariablesFromText(aiDraft.content || prev.content),
          tagsText:
            aiDraft.tags && aiDraft.tags.length > 0
              ? aiDraft.tags.join(", ")
              : prev.tagsText,
          source_url: extra?.sourceUrl || prev.source_url,
          meta: {
            ...nextMeta,
            model: str(nextMeta.model),
            size: str(nextMeta.size),
            mode: str(nextMeta.mode),
            quality: str(nextMeta.quality),
            camera_style: str(nextMeta.camera_style),
            duration: str(nextMeta.duration),
            aspect_ratio: str(nextMeta.aspect_ratio),
            appearance: str(nextMeta.appearance),
            personality: str(nextMeta.personality),
            voice_preference: str(nextMeta.voice_preference),
            fixed_prompt: str(nextMeta.fixed_prompt),
          },
        };
      });
    },
    []
  );

  const runReversePromptForFile = useCallback(
    async (file: File, modelOverride?: string) => {
      setReversingPrompt(true);
      setErrorMsg("");
      try {
        const res = await reversePromptFromImage({
          file,
          model: modelOverride || selectedVisionModel || "auto",
          focus: "image_generation",
        });
        setReverseResult(res);
        // 自动补充标题和建议尺寸（不覆盖用户已填内容）
        setDraft((prev) => ({
          ...prev,
          title: prev.title.trim() ? prev.title : res.title || prev.title,
          content: prev.content.trim() ? prev.content : res.prompt_en || prev.content,
          content_zh: prev.content_zh.trim() ? prev.content_zh : res.prompt_zh || prev.content_zh,
          negative_prompt: prev.negative_prompt.trim()
            ? prev.negative_prompt
            : res.negative_prompt || prev.negative_prompt,
          tagsText: prev.tagsText.trim()
            ? prev.tagsText
            : (res.tags || []).join(", "),
          variables:
            prev.variables.length > 0 ? prev.variables : res.variables || [],
          meta: {
            ...prev.meta,
            size: prev.meta.size || res.recommended_size || "",
            model: prev.meta.model || res.recommended_model || "",
          },
        }));
      } catch (err) {
        setAiStatusNote(
          err instanceof Error ? `看图反推提示: ${err.message}` : "看图反推未成功，可继续手动保存图片"
        );
      } finally {
        setReversingPrompt(false);
      }
    },
    [selectedVisionModel]
  );

  const runURLExtract = useCallback(
    async (targetUrl: string, browserFallback?: boolean) => {
      const clean = targetUrl.trim();
      if (!clean) return;
      setExtractingUrl(true);
      setErrorMsg("");
      setAiStatusNote("");
      try {
        const res = await extractURLForAsset({
          url: clean,
          use_browser_fallback: browserFallback ?? useBrowserFallback,
          ai_parse: true,
        });
        setExtractLayer(res.layer);
        setSourceTag("url_fetch");
        const imgs = res.candidate_images || [];
        setCandidateImages(imgs);
        const sel: Record<string, boolean> = {};
        if (imgs.length > 0 && imgs.length <= 4) {
          imgs.forEach((im) => {
            sel[im.url] = true;
          });
        } else if (imgs.length > 0) {
          sel[imgs[0].url] = true;
        }
        setSelectedCandidateUrls(sel);

        applyAIDraftToForm(res.draft, { sourceUrl: res.final_url || clean });
        if (res.layer === "direct_media" && res.draft.type !== "text") {
          setDraft((prev) => ({
            ...prev,
            url: res.final_url || clean,
            source_url: res.final_url || clean,
            mime_type: res.mime_type || prev.mime_type,
          }));
        }

        const notes: string[] = [];
        if (res.used_model) notes.push(`AI 模型 ${res.used_model} 已提炼表单`);
        if (res.browser_used) notes.push("已启用本机 Chrome SPA 动态渲染");
        if (res.warnings && res.warnings.length > 0) notes.push(res.warnings.join("；"));
        setAiStatusNote(notes.join(" · "));
      } catch (err) {
        setErrorMsg(err instanceof Error ? err.message : "URL 提取失败");
      } finally {
        setExtractingUrl(false);
      }
    },
    [applyAIDraftToForm, useBrowserFallback]
  );

  const runTextAIParse = useCallback(
    async (rawText: string, rawHtml = "") => {
      setAiParsing(true);
      setErrorMsg("");
      setAiStatusNote("");
      try {
        const res = await aiParseAsset({
          raw_text: rawText,
          raw_html: rawHtml,
          model: "auto",
        });
        setSourceTag("clipboard");
        applyAIDraftToForm(res.draft);
        if (res.candidate_images && res.candidate_images.length > 0) {
          setCandidateImages(res.candidate_images);
          const sel: Record<string, boolean> = {};
          res.candidate_images.forEach((im) => {
            sel[im.url] = true;
          });
          setSelectedCandidateUrls(sel);
        }
        if (res.warning) {
          setAiStatusNote(res.warning);
        } else if (res.used_model) {
          setAiStatusNote(`已由 ${res.used_model} 智能识别类型为「${ASSET_TYPE_META[res.draft.type]?.label || res.draft.type}」并填充表单`);
        }
      } catch (err) {
        setAiStatusNote(
          err instanceof Error ? `AI 解析降级: ${err.message}` : "已切换为手动填充"
        );
        setDraft((prev) => ({
          ...prev,
          content: rawText,
          title: prev.title || rawText.split("\n")[0].trim().slice(0, 36),
        }));
      } finally {
        setAiParsing(false);
      }
    },
    [applyAIDraftToForm]
  );

  const handleIngestFiles = useCallback(
    async (files: File[], source = "upload") => {
      if (files.length === 0) return;
      setErrorMsg("");
      setSourceTag(source);

      const imageFiles = files.filter((f) => inferTypeFromFile(f) === "image");
      const otherFiles = files.filter((f) => inferTypeFromFile(f) !== "image");

      // 如果当前已在提示词或角色卡模式，拖入/粘贴图片直接追加到关联画廊！
      if (
        imageFiles.length > 0 &&
        (draft.type === "prompt" || draft.type === "character") &&
        (draft.content.trim() !== "" || draft.title.trim() !== "" || galleryItems.length > 0)
      ) {
        const newGallery: GalleryItemDraft[] = [];
        for (let i = 0; i < imageFiles.length; i++) {
          const f = imageFiles[i];
          const dataUrl = await fileToDataURL(f);
          newGallery.push({
            id: `gal-${Date.now()}-${i}-${Math.random().toString(36).slice(2, 6)}`,
            previewUrl: dataUrl,
            dataUrl,
            file: f,
            title: f.name.replace(/\.[^.]+$/, "") || `附图 ${galleryItems.length + i + 1}`,
            isCover: galleryItems.length === 0 && i === 0,
            fileSize: f.size,
            mimeType: f.type,
          });
        }
        setGalleryItems((prev) => [...prev, ...newGallery]);
        setAiStatusNote(`已将 ${newGallery.length} 张图片挂载到当前${draft.type === "character" ? "角色设定" : "提示词"}关联画廊`);
        return;
      }

      if (imageFiles.length > 0) {
        const mapped = imageFiles.map((f, idx) => ({
          id: `file-${Date.now()}-${idx}`,
          file: f,
          previewUrl: URL.createObjectURL(f),
        }));
        setQueuedFiles((prev) => [...prev, ...mapped]);
        const firstName = imageFiles[0].name.replace(/\.[^.]+$/, "");
        setDraft((prev) => ({
          ...prev,
          type: "image",
          sub_type: prev.type === "image" ? prev.sub_type : "artwork",
          title: prev.title || firstName || "粘贴图片",
          file_size: imageFiles[0].size,
          mime_type: imageFiles[0].type,
        }));
        if (autoReverse && queuedFiles.length === 0) {
          void runReversePromptForFile(imageFiles[0]);
        }
        return;
      }

      if (otherFiles.length > 0) {
        const f = otherFiles[0];
        const inferred = inferTypeFromFile(f);
        const previewUrl = URL.createObjectURL(f);
        setQueuedFiles([{ id: `file-${Date.now()}`, file: f, previewUrl }]);
        const textBody =
          inferred === "text" && f.size <= 512 * 1024 ? await f.text() : "";
        setDraft((prev) => ({
          ...prev,
          type: inferred,
          sub_type: defaultSubTypeForAssetType(inferred),
          title: prev.title || f.name.replace(/\.[^.]+$/, "") || f.name,
          content: textBody || prev.content,
          url: inferred === "video" || inferred === "audio" ? previewUrl : prev.url,
          file_size: f.size,
          mime_type: f.type,
        }));
      }
    },
    [autoReverse, draft.content, draft.title, draft.type, galleryItems.length, queuedFiles.length, runReversePromptForFile]
  );

  // Initialize modal state whenever opened
  useEffect(() => {
    if (!open || initializedRef.current) return;
    initializedRef.current = true;

    const baseType = initialPayload?.defaultType || "prompt";
    setDraft(createEmptyAssetDraft(baseType, defaultCollectionId));
    setSourceTag("manual");
    setQueuedFiles((prev) => {
      cleanupPreviews(prev);
      return [];
    });
    setActiveImageIndex(0);
    setGalleryItems([]);
    setUrlInput("");
    setExtractLayer("");
    setCandidateImages([]);
    setSelectedCandidateUrls({});
    setAiStatusNote("");
    setReverseResult(null);
    setErrorMsg("");

    if (!initialPayload || initialPayload.kind === "empty") return;

    if (initialPayload.kind === "upload_trigger") {
      window.setTimeout(() => quickFileInputRef.current?.click(), 80);
      return;
    }

    if (initialPayload.kind === "files" && initialPayload.files?.length) {
      void handleIngestFiles(initialPayload.files, "clipboard");
      return;
    }

    if (initialPayload.kind === "url" && initialPayload.url) {
      setUrlInput(initialPayload.url);
      void runURLExtract(initialPayload.url);
      return;
    }

    if (initialPayload.kind === "text" && (initialPayload.rawText || initialPayload.rawHtml)) {
      const txt = (initialPayload.rawText || "").trim();
      if (isLikelySingleURL(txt)) {
        setUrlInput(txt);
        void runURLExtract(txt);
      } else {
        void runTextAIParse(txt, initialPayload.rawHtml || "");
      }
    }
  }, [
    open,
    initialPayload,
    defaultCollectionId,
    cleanupPreviews,
    handleIngestFiles,
    runURLExtract,
    runTextAIParse,
  ]);

  const handleModalPaste = async (e: React.ClipboardEvent) => {
    const target = e.target as HTMLElement | null;
    const isTextField =
      target &&
      (target.tagName === "INPUT" ||
        target.tagName === "TEXTAREA" ||
        target.isContentEditable);

    const items = e.clipboardData?.items;
    if (items) {
      const files: File[] = [];
      for (const item of Array.from(items)) {
        if (item.kind === "file") {
          const f = item.getAsFile();
          if (f) files.push(f);
        }
      }
      if (files.length > 0) {
        e.preventDefault();
        await handleIngestFiles(files, "clipboard");
        return;
      }
    }

    // 在非输入框区域粘贴文本/HTML/URL，触发智能识别
    if (!isTextField) {
      const text = e.clipboardData?.getData("text/plain")?.trim() || "";
      const html = e.clipboardData?.getData("text/html") || "";
      if (text || html) {
        e.preventDefault();
        if (isLikelySingleURL(text)) {
          setUrlInput(text);
          void runURLExtract(text);
        } else {
          void runTextAIParse(text, html);
        }
      }
    }
  };

  const handleAddGalleryFiles = async (files: FileList | File[]) => {
    const arr = Array.from(files).filter((f) => inferTypeFromFile(f) === "image");
    if (arr.length === 0) return;
    const next: GalleryItemDraft[] = [];
    for (let i = 0; i < arr.length; i++) {
      const f = arr[i];
      const dataUrl = await fileToDataURL(f);
      next.push({
        id: `gal-${Date.now()}-${i}-${Math.random().toString(36).slice(2, 6)}`,
        previewUrl: dataUrl,
        dataUrl,
        file: f,
        title: f.name.replace(/\.[^.]+$/, "") || `效果图 ${galleryItems.length + i + 1}`,
        isCover: galleryItems.length === 0 && i === 0,
        fileSize: f.size,
        mimeType: f.type,
      });
    }
    setGalleryItems((prev) => [...prev, ...next]);
  };

  const handleAttachSelectedCandidates = () => {
    const chosen = candidateImages.filter((im) => selectedCandidateUrls[im.url]);
    if (chosen.length === 0) return;
    setGalleryItems((prev) => {
      const existing = new Set(prev.map((g) => g.remoteUrl || g.previewUrl));
      const added: GalleryItemDraft[] = [];
      chosen.forEach((im, idx) => {
        if (existing.has(im.url)) return;
        added.push({
          id: `cand-${Date.now()}-${idx}`,
          previewUrl: im.url,
          remoteUrl: im.url,
          title: im.alt || `网页配图 ${prev.length + idx + 1}`,
          isCover: prev.length === 0 && added.length === 0,
        });
      });
      return [...prev, ...added];
    });
    setAiStatusNote(`已将 ${chosen.length} 张选中网页候选图挂载到关联画廊`);
  };

  const handleUpgradeImageToPromptBundle = async (res: ReversePromptResponse) => {
    const newGallery: GalleryItemDraft[] = [];
    for (let i = 0; i < queuedFiles.length; i++) {
      const qf = queuedFiles[i];
      const dataUrl = await fileToDataURL(qf.file);
      newGallery.push({
        id: `upg-${Date.now()}-${i}`,
        previewUrl: dataUrl,
        dataUrl,
        file: qf.file,
        title: res.title ? `${res.title} · 效果图 ${i + 1}` : qf.file.name,
        isCover: i === activeImageIndex || (activeImageIndex >= queuedFiles.length && i === 0),
        fileSize: qf.file.size,
        mimeType: qf.file.type,
      });
    }
    if (newGallery.length === 0 && draft.url) {
      newGallery.push({
        id: `upg-url-${Date.now()}`,
        previewUrl: draft.url,
        remoteUrl: draft.url,
        title: res.title ? `${res.title} · 效果图` : "效果图",
        isCover: true,
      });
    }
    setGalleryItems(newGallery);
    setDraft((prev) => ({
      ...prev,
      type: "prompt",
      sub_type: "image",
      title: res.title || prev.title,
      content: res.prompt_en || prev.content,
      content_zh: res.prompt_zh || prev.content_zh,
      negative_prompt: res.negative_prompt || prev.negative_prompt,
      variables: res.variables && res.variables.length > 0 ? res.variables : prev.variables,
      tagsText: (res.tags || []).join(", ") || prev.tagsText,
      meta: {
        ...prev.meta,
        model: res.recommended_model || prev.meta.model,
        size: res.recommended_size || prev.meta.size,
      },
    }));
    setAiStatusNote("已升级为「提示词 + 效果图」复合资产草稿，保存后将双向绑定入库！");
  };

  const imagePreviewUrls = useMemo(() => {
    if (queuedFiles.length > 0 && draft.type === "image") {
      return queuedFiles.map((q) => q.previewUrl);
    }
    if (draft.url && draft.type === "image") {
      return [draft.url];
    }
    const chosenCandidates = candidateImages
      .filter((c) => selectedCandidateUrls[c.url])
      .map((c) => c.url);
    return chosenCandidates;
  }, [queuedFiles, draft.type, draft.url, candidateImages, selectedCandidateUrls]);

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setErrorMsg("");
    setSaving(true);
    try {
      const tags = draft.tagsText
        .split(",")
        .map((t) => t.trim())
        .filter(Boolean);
      const varsJson =
        draft.variables.length > 0 ? JSON.stringify(draft.variables) : "[]";
      const metaJson = draftStateToMetaJSON(draft);
      const selectedCandidateList = candidateImages.filter(
        (im) => selectedCandidateUrls[im.url]
      );

      // Case 1: 复合资产（提示词 / 角色卡 / 场景 / 道具 + 关联效果图画廊或勾选的网页候选图）
      if (
        (draft.type === "prompt" || draft.type === "character" || draft.type === "scene" || draft.type === "prop") &&
        (galleryItems.length > 0 || selectedCandidateList.length > 0)
      ) {
        if (!draft.title.trim() && !draft.content.trim()) {
          throw new Error("请填写标题或正文内容");
        }
        const attachments: BundleAttachmentInput[] = galleryItems.map((g) => ({
          asset_id: g.assetId,
          data_url: g.dataUrl,
          remote_url: g.remoteUrl,
          title: g.title,
          is_cover: g.isCover,
          mime_type: g.mimeType,
        }));
        const existingUrls = new Set(galleryItems.map((g) => g.remoteUrl || g.previewUrl));
        selectedCandidateList.forEach((c, idx) => {
          if (existingUrls.has(c.url)) return;
          attachments.push({
            remote_url: c.url,
            title: c.alt || `${draft.title || "资产"} · 配图 ${idx + 1}`,
            is_cover: attachments.length === 0 && idx === 0,
          });
        });
        const bundleRes = await createUserAssetBundle({
          primary: {
            type: draft.type,
            sub_type: draft.sub_type,
            title:
              draft.title.trim() ||
              draft.content.trim().slice(0, 36) ||
              "未命名复合资产",
            description: draft.description.trim(),
            content: draft.content,
            content_zh: draft.content_zh,
            negative_prompt: draft.negative_prompt,
            variables_json: varsJson,
            meta_json: metaJson,
            collection_id: draft.collection_id,
            tags,
            is_pinned: draft.is_pinned,
            source: sourceTag,
            source_url: draft.source_url,
          },
          attachments,
        });
        onSaved(
          `复合资产「${bundleRes.asset.title}」已入库（新增附图 ${bundleRes.created_attachments} 张${
            bundleRes.deduplicated_attachments > 0
              ? `，去重 ${bundleRes.deduplicated_attachments} 张`
              : ""
          }）`
        );
        onClose();
        return;
      }

      // Case 2: 纯媒体文件队列上传（单张/多张图片、视频、音频、文档）
      if (queuedFiles.length > 0) {
        let created = 0;
        let dup = 0;
        for (let i = 0; i < queuedFiles.length; i++) {
          const qf = queuedFiles[i];
          const itemTitle =
            queuedFiles.length === 1
              ? draft.title.trim() || qf.file.name.replace(/\.[^.]+$/, "")
              : `${draft.title.trim() || "批量图片"} #${i + 1}`;
          const res = await uploadUserAsset({
            file: qf.file,
            type: draft.type,
            sub_type: draft.sub_type,
            title: itemTitle,
            description: draft.description.trim(),
            content: draft.content,
            content_zh: draft.content_zh,
            collection_id: draft.collection_id,
            tags,
            is_pinned: draft.is_pinned,
            source: sourceTag === "manual" ? "upload" : sourceTag,
          });
          // 如果有额外负向词/meta需要补充，更新一次
          if (draft.negative_prompt.trim() || metaJson) {
            await import("../api/client").then((m) =>
              m.updateUserAsset(res.asset.id, {
                negative_prompt: draft.negative_prompt,
                meta_json: metaJson,
              })
            );
          }
          if (res.deduplicated) dup++;
          else created++;
        }
        onSaved(
          `已入库 ${created} 项${dup > 0 ? `，SHA-256 去重复用 ${dup} 项` : ""}`
        );
        onClose();
        return;
      }

      // Case 3: 从 URL 提取的图片直链或选中的网页图片保存为独立图片资产
      if (
        (draft.type === "image" || draft.type === "video" || draft.type === "audio" || draft.type === "file") &&
        (draft.url || selectedCandidateList.length > 0)
      ) {
        const urls =
          selectedCandidateList.length > 0
            ? selectedCandidateList.map((c) => c.url)
            : [draft.url];
        let created = 0;
        let dup = 0;
        for (let i = 0; i < urls.length; i++) {
          const u = urls[i];
          const res = await fetchURLToUserAsset({
            url: u,
            type: draft.type,
            sub_type: draft.sub_type,
            title:
              urls.length === 1
                ? draft.title.trim()
                : `${draft.title.trim() || "网页抓取图片"} #${i + 1}`,
            description: draft.description.trim(),
            collection_id: draft.collection_id,
            tags,
            is_pinned: draft.is_pinned,
          });
          if (res.deduplicated) dup++;
          else created++;
        }
        onSaved(
          `URL 抓取入库完成：新增 ${created} 项${dup > 0 ? `，去重 ${dup} 项` : ""}`
        );
        onClose();
        return;
      }

      // Case 4: 结构化文本/提示词/角色卡单条入库
      if (!draft.title.trim() && !draft.content.trim() && !draft.url.trim()) {
        throw new Error("请填写标题、正文内容或上传媒体文件");
      }
      const res = await createUserAsset({
        type: draft.type,
        sub_type: draft.sub_type,
        title:
          draft.title.trim() ||
          draft.content.trim().slice(0, 36) ||
          "未命名资产",
        description: draft.description.trim(),
        content: draft.content,
        content_zh: draft.content_zh,
        negative_prompt: draft.negative_prompt,
        variables_json: varsJson,
        meta_json: metaJson,
        collection_id: draft.collection_id,
        tags,
        is_pinned: draft.is_pinned,
        source: sourceTag,
        source_url: draft.source_url,
        url: draft.url,
      });
      onSaved(
        res.deduplicated
          ? "内容与已有资产相同，已自动合并去重"
          : `已保存「${res.asset.title}」到资产库`
      );
      onClose();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "保存失败");
    } finally {
      setSaving(false);
    }
  };

  if (!open || typeof document === "undefined") return null;

  return createPortal(
    <div
      className="fixed inset-0 z-[130] flex items-center justify-center p-3 sm:p-5"
      onPaste={handleModalPaste}
      onDragOver={(e) => {
        e.preventDefault();
        setDragOver(true);
      }}
      onDragLeave={(e) => {
        if (e.currentTarget === e.target) setDragOver(false);
      }}
      onDrop={(e) => {
        e.preventDefault();
        setDragOver(false);
        if (e.dataTransfer.files?.length) {
          void handleIngestFiles(Array.from(e.dataTransfer.files), "upload");
        }
      }}
    >
      <div
        className="absolute inset-0 bg-black/50 backdrop-blur-[2px]"
        onClick={onClose}
      />
      <form
        onSubmit={handleSave}
        className={`relative flex w-full max-w-4xl max-h-[90vh] flex-col rounded-2xl border z-surface shadow-2xl overflow-hidden ${
          dragOver ? "border-indigo-500 ring-2 ring-indigo-500/30" : "z-border"
        }`}
      >
        {/* Header */}
        <div className="px-5 py-3.5 border-b z-border flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <div className="size-8 rounded-xl p-badge-indigo border flex items-center justify-center">
              <Sparkles size={15} />
            </div>
            <div>
              <h2 className="text-sm font-semibold z-text">
                统一智能收纳器 · Smart Intake
              </h2>
              <p className="text-[11px] z-text-muted">
                支持随时 <kbd className="px-1 rounded z-muted">Ctrl+V</kbd> 粘贴文本/图文/多图/URL、拖拽文件或 AI 深度反推入库
              </p>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => quickFileInputRef.current?.click()}
              className="inline-flex items-center gap-1 rounded-xl border z-border px-2.5 py-1.5 text-xs z-text hover:bg-muted cursor-pointer"
            >
              <Upload size={13} />
              <span>选择本地文件</span>
            </button>
            <input
              ref={quickFileInputRef}
              type="file"
              multiple
              className="hidden"
              onChange={(e) => {
                if (e.target.files?.length) {
                  void handleIngestFiles(Array.from(e.target.files), "upload");
                }
                e.target.value = "";
              }}
            />
            <button
              type="button"
              onClick={onClose}
              className="p-1.5 rounded-xl z-text-muted hover:bg-muted cursor-pointer"
              aria-label="关闭弹窗"
            >
              <X size={16} />
            </button>
          </div>
        </div>

        {/* Body */}
        <div className="flex-1 overflow-y-auto p-4 sm:p-5 space-y-4">
          {/* Smart URL & Paste Bar */}
          <div className="rounded-2xl border z-border p-3 z-muted/35 space-y-2.5">
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative flex-1 min-w-[220px]">
                <Globe
                  size={14}
                  className="absolute left-3 top-1/2 -translate-y-1/2 z-text-muted"
                />
                <input
                  type="url"
                  value={urlInput}
                  onChange={(e) => setUrlInput(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && urlInput.trim()) {
                      e.preventDefault();
                      void runURLExtract(urlInput);
                    }
                  }}
                  placeholder="粘贴或输入公开 URL（自动识别直链媒体 / 网页正文+配图 / SPA 动态页）..."
                  className="w-full rounded-xl p-input pl-8 pr-3 py-1.5 text-xs"
                />
              </div>
              <label className="inline-flex items-center gap-1.5 text-[11px] z-text-sec cursor-pointer">
                <input
                  type="checkbox"
                  checked={useBrowserFallback}
                  onChange={(e) => setUseBrowserFallback(e.target.checked)}
                />
                <span>Chrome SPA 兜底</span>
              </label>
              <button
                type="button"
                onClick={() => void runURLExtract(urlInput)}
                disabled={extractingUrl || !urlInput.trim()}
                className="inline-flex items-center gap-1.5 rounded-xl bg-zinc-900 dark:bg-zinc-100 text-white dark:text-zinc-900 px-3 py-1.5 text-xs font-medium hover:opacity-90 cursor-pointer disabled:opacity-45"
              >
                {extractingUrl ? (
                  <Loader2 size={13} className="animate-spin" />
                ) : (
                  <Wand2 size={13} />
                )}
                <span>{extractingUrl ? "提取中..." : "AI 提取网址"}</span>
              </button>
              {draft.content.trim() && (
                <button
                  type="button"
                  onClick={() => void runTextAIParse(draft.content)}
                  disabled={aiParsing}
                  className="inline-flex items-center gap-1 rounded-xl border z-border z-surface px-2.5 py-1.5 text-xs z-text hover:bg-muted cursor-pointer disabled:opacity-50"
                  title="用 AI 将当前正文拆分为中英双语、变量与参数"
                >
                  {aiParsing ? (
                    <Loader2 size={13} className="animate-spin" />
                  ) : (
                    <ClipboardPaste size={13} />
                  )}
                  <span>AI 文本解析</span>
                </button>
              )}
            </div>

            {(aiParsing || extractingUrl || aiStatusNote || extractLayer) && (
              <div className="flex flex-wrap items-center gap-2 text-[11px] z-text-sec">
                {extractLayer && (
                  <span className="rounded-md px-1.5 py-0.5 p-badge-indigo border font-medium">
                    {extractLayer === "direct_media"
                      ? "Layer 1 · 媒体直链"
                      : extractLayer === "browser_spa"
                        ? "Layer 3 · Chrome SPA 渲染"
                        : "Layer 2 · 静态网页解析"}
                  </span>
                )}
                {(aiParsing || extractingUrl) && (
                  <span className="inline-flex items-center gap-1 text-indigo-500">
                    <Loader2 size={12} className="animate-spin" />
                    <span>正在执行智能解析与候选图抽取...</span>
                  </span>
                )}
                {aiStatusNote && <span className="z-text-muted">{aiStatusNote}</span>}
              </div>
            )}

            {/* URL / HTML Candidate Images Grid */}
            {candidateImages.length > 0 && (
              <div className="pt-2 border-t z-border space-y-2">
                <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
                  <span className="font-medium z-text">
                    发现候选图片 ({candidateImages.length} 张) — 勾选后将一并入库或挂载到画廊
                  </span>
                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      onClick={() => {
                        const allSelected = candidateImages.every(
                          (c) => selectedCandidateUrls[c.url]
                        );
                        const next: Record<string, boolean> = {};
                        if (!allSelected) {
                          candidateImages.forEach((c) => {
                            next[c.url] = true;
                          });
                        }
                        setSelectedCandidateUrls(next);
                      }}
                      className="text-indigo-500 hover:underline cursor-pointer"
                    >
                      全选 / 取消
                    </button>
                    {(draft.type === "prompt" || draft.type === "character") && (
                      <button
                        type="button"
                        onClick={handleAttachSelectedCandidates}
                        className="rounded-lg border z-border z-surface px-2 py-0.5 font-medium z-text hover:bg-muted cursor-pointer"
                      >
                        加入下方画廊
                      </button>
                    )}
                  </div>
                </div>
                <div className="grid grid-cols-4 sm:grid-cols-6 gap-2 max-h-40 overflow-y-auto pr-1">
                  {candidateImages.map((img) => {
                    const checked = Boolean(selectedCandidateUrls[img.url]);
                    return (
                      <button
                        key={img.url}
                        type="button"
                        onClick={() =>
                          setSelectedCandidateUrls((prev) => ({
                            ...prev,
                            [img.url]: !prev[img.url],
                          }))
                        }
                        className={`relative aspect-square rounded-xl overflow-hidden border cursor-pointer transition ${
                          checked
                            ? "border-indigo-500 ring-2 ring-indigo-500/30"
                            : "z-border opacity-75 hover:opacity-100"
                        }`}
                      >
                        <img
                          src={img.url}
                          alt={img.alt || "候选图片"}
                          className="h-full w-full object-cover"
                          loading="lazy"
                        />
                        <span
                          className={`absolute top-1 right-1 rounded p-0.5 ${
                            checked
                              ? "bg-indigo-600 text-white"
                              : "bg-black/50 text-white/80"
                          }`}
                        >
                          {checked ? <CheckSquare size={11} /> : <Square size={11} />}
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>
            )}
          </div>

          {/* Type Selector Tabs */}
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-[11px] font-medium z-text-muted mr-1 flex items-center gap-1">
              <Layers size={12} />
              <span>资产类型:</span>
            </span>
            {ALL_INTAKE_TYPES.map((t) => {
              const meta = ASSET_TYPE_META[t];
              const Icon = meta.icon;
              const active = draft.type === t;
              return (
                <button
                  key={t}
                  type="button"
                  onClick={() =>
                    setDraft((prev) => ({
                      ...prev,
                      type: t,
                      sub_type:
                        prev.type === t ? prev.sub_type : defaultSubTypeForAssetType(t),
                    }))
                  }
                  className={`inline-flex items-center gap-1.5 rounded-xl px-3 py-1.5 text-xs border transition cursor-pointer ${
                    active
                      ? "p-chip-active font-semibold shadow-sm"
                      : "z-border z-surface z-text-sec hover:bg-muted"
                  }`}
                >
                  <Icon size={13} />
                  <span>{meta.label}</span>
                </button>
              );
            })}
          </div>

          {/* Type-Specific Form Schema */}
          <AssetTypeFormFields
            draft={draft}
            onChange={setDraft}
            collections={collections}
            galleryItems={galleryItems}
            onAddGalleryFiles={handleAddGalleryFiles}
            onRemoveGalleryItem={(id) =>
              setGalleryItems((prev) => prev.filter((g) => g.id !== id))
            }
            onSetCoverItem={(id) =>
              setGalleryItems((prev) =>
                prev.map((g) => ({ ...g, isCover: g.id === id }))
              )
            }
            imagePreviewUrls={imagePreviewUrls}
            activeImageIndex={activeImageIndex}
            onSelectImageIndex={setActiveImageIndex}
            aiModels={aiModels}
            selectedVisionModel={selectedVisionModel}
            onChangeVisionModel={handleChangeVisionModel}
            autoReverse={autoReverse}
            onToggleAutoReverse={handleToggleAutoReverse}
            reversingPrompt={reversingPrompt}
            reverseResult={reverseResult}
            onTriggerReversePrompt={() => {
              const targetFile = queuedFiles[activeImageIndex]?.file || queuedFiles[0]?.file;
              if (targetFile) {
                void runReversePromptForFile(targetFile);
                return;
              }
              const targetUrl = imagePreviewUrls[activeImageIndex] || draft.url;
              if (targetUrl) {
                setReversingPrompt(true);
                reversePromptFromImage({
                  image_url: targetUrl,
                  model: selectedVisionModel || "auto",
                  focus: "image_generation",
                })
                  .then((res) => setReverseResult(res))
                  .catch((err) =>
                    setErrorMsg(err instanceof Error ? err.message : "反推失败")
                  )
                  .finally(() => setReversingPrompt(false));
              }
            }}
            onApplyReverseToImage={(res) => {
              setDraft((prev) => ({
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
              }));
            }}
            onUpgradeToPromptBundle={(res) => {
              void handleUpgradeImageToPromptBundle(res);
            }}
          />

          {errorMsg && (
            <div className="rounded-xl border border-rose-500/40 bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-300">
              {errorMsg}
            </div>
          )}
        </div>

        {/* Footer */}
        <div className="px-5 py-3 border-t z-border flex flex-wrap items-center justify-between gap-2 z-surface">
          <label className="inline-flex items-center gap-2 text-xs z-text-sec cursor-pointer">
            <input
              type="checkbox"
              checked={draft.is_pinned}
              onChange={(e) => setDraft({ ...draft, is_pinned: e.target.checked })}
            />
            <Pin size={12} className="text-indigo-500" />
            <span>保存后立即置顶</span>
          </label>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="rounded-xl border z-border px-3.5 py-1.5 text-xs z-text-sec hover:bg-muted cursor-pointer"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={saving}
              className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 text-white px-4 py-1.5 text-xs font-medium hover:bg-indigo-500 cursor-pointer disabled:opacity-50"
            >
              {saving ? (
                <Loader2 size={13} className="animate-spin" />
              ) : (
                <Check size={13} />
              )}
              <span>
                {(draft.type === "prompt" || draft.type === "character" || draft.type === "scene" || draft.type === "prop") &&
                (galleryItems.length > 0 ||
                  Object.values(selectedCandidateUrls).some(Boolean))
                  ? "保存复合资产"
                  : "确认入库"}
              </span>
            </button>
          </div>
        </div>
      </form>
    </div>,
    document.body
  );
};
