import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  AlertTriangle,
  AudioWaveform,
  BookmarkPlus,
  Camera,
  CheckCircle2,
  Clapperboard,
  Copy,
  Download,
  ExternalLink,
  Film,
  FolderHeart,
  FolderKanban,
  FolderOpen,
  GitBranch,
  Image as ImageIcon,
  KeyRound,
  Languages,
  Link2,
  Loader2,
  MessageSquare,
  MessageSquarePlus,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  RefreshCw,
  Repeat2,
  RotateCcw,
  Search,
  Sparkles,
  Trash2,
  Undo2,
  Upload,
  Volume2,
  Wand2,
  X,
} from "lucide-react";
import {
  clearFailedVideoTasks,
  createUserAsset,
  deleteVideoTask,
  expandVideoPrompt,
  fetchAccounts,
  fetchAudioHistory,
  fetchAuthStatus,
  fetchDramaProjects,
  fetchServerGallery,
  fetchVideoModels,
  fetchVideoTasks,
  getVideoTask,
  rescueVideoTask,
  submitVideo,
  type AccountView,
  type AudioHistoryItem,
  type DramaProjectRecord,
  type ServerGalleryWork,
  type UserAsset,
  type VideoModelInfo,
  type VideoPromptExpandResponse,
  type VideoTask,
  type WorkNode,
} from "../api/client";
import {
  ASSET_DISPATCH_EVENT,
  consumePendingAssetDispatch,
  dispatchAssetToStudio,
  parseAssetMeta,
  type AssetDispatchPayload,
} from "../lib/assetBridge";
import {
  AssetVaultPickerModal,
  QuickSaveAssetButton,
} from "../components/AssetVaultPickerModal";
import {
  VIDEO_CAMERA_CATEGORIES,
  VIDEO_CAMERA_PRESETS,
  type CameraCategory,
  type VideoCameraPreset,
} from "../data/videoCameraPresets";
import { CameraMotionPreview } from "../components/CameraMotionPreview";
import { dispatchDramaCanvas } from "../lib/dramaCanvasBridge";
import { toThumbImageUrl } from "../lib/mediaUrl";
import { PromptChatAssistant } from "../components/PromptChatAssistant";
import { CloudKeyConfigModal } from "../components/CloudKeyConfigModal";
import { VideoModelSelect } from "../components/studio/VideoModelSelect";
import { ChannelMark } from "../components/branding/ChannelMark";
import {
  partitionVideoModelGroups,
  resolvePreferredVideoModel,
} from "../lib/videoChannelModels";
import { MuseChatModal } from "../components/MuseChatModal";
import {
  formatMuseSessionRoleLabel,
  resolveMuseScopeContext,
  type MuseScopeContext,
} from "../lib/museWorkspace";
import {
  StudioAllWorksDrawer,
  StudioDetailsLineage,
  StudioFilmstrip,
  StudioStage,
  buildFilmstripEntries,
  detectNewlySettledVideoTasks,
  formatRelativeTime,
  generateBatchId,
  groupVideoChains,
  groupVideoProjectCollectionRows,
  parseStudioHashParams,
  partitionVideoTasks,
  resolveAspectRatioCss,
  resolveVideoAspectRatioCss,
  resolveVideoChainKey,
  resolveVideoTaskCoverUrl,
  resolveVideoTaskPlayableUrl,
  type AllWorksDrawerView,
  type FilmstripBatchLike,
  type StudioFilmstripInProgressItem,
  type StudioFilmstripTile,
  type StudioMenuItem,
  type StudioMetadataEntry,
  type StudioStageAction,
  type StudioVideoChain,
} from "../components/studio";

const IN_PROGRESS_PREFIX = "running:";

function inProgressTileId(taskId: string): string {
  return `${IN_PROGRESS_PREFIX}${taskId}`;
}

function parseInProgressTileId(id: string | null): string | null {
  if (!id || !id.startsWith(IN_PROGRESS_PREFIX)) return null;
  return id.slice(IN_PROGRESS_PREFIX.length) || null;
}

const VIDEO_SOURCE_LABELS: Record<string, string> = {
  video_studio: "视频工坊",
  drama_studio: "短剧画布",
  mcp: "MCP 创作",
  crawler: "网络采集",
};

function maskAccountEmail(email?: string): string {
  const raw = (email || "").trim();
  if (!raw) return "";
  const atIdx = raw.indexOf("@");
  if (atIdx <= 1) return raw;
  const local = raw.slice(0, atIdx);
  const domain = raw.slice(atIdx);
  const visible = local.slice(0, Math.min(2, local.length));
  return `${visible}***${domain}`;
}

function estimateRemainingSec(task: VideoTask): number {
  const progress = Math.max(0, Math.min(99, task.progress || 0));
  const baseTotal = Math.max(35, (task.duration || 5) * 14);
  return Math.max(5, Math.round(((100 - progress) / 100) * baseTotal));
}

function isMuseVideoTask(task: Pick<VideoTask, "provider" | "model">): boolean {
  return task.provider === "meta_muse" || (task.model || "").toLowerCase().includes("muse");
}

interface VideoFilmstripBatch extends FilmstripBatchLike {
  rawChain: StudioVideoChain<VideoTask>;
}

interface StudioToastState {
  id: string;
  kind: "success" | "error" | "info";
  text: string;
  actionLabel?: string;
  onAction?: () => void;
}

export function VideoStudio(): React.JSX.Element {
  // ─── 左栏创作参数状态 ─────────────────────────────────────────────
  const [prompt, setPrompt] = useState<string>(
    "金色的落叶在秋风中缓缓飘落，阳光穿透薄雾照耀在古老小径上，4k高画质，电影级运镜缓慢向前推近",
  );
  const [imageUrl, setImageUrl] = useState<string>("");
  const [audioUrl, setAudioUrl] = useState<string>("");
  const [model, setModel] = useState<string>("");
  const [duration, setDuration] = useState<number>(5);
  const [modelsList, setModelsList] = useState<VideoModelInfo[]>([]);
  const [modelsLoading, setModelsLoading] = useState<boolean>(true);
  const [showUnavailableVideoChannels, setShowUnavailableVideoChannels] = useState<boolean>(false);

  // 归属工程与短剧镜头/角色上下文 + 血缘来源追踪（ADR-0027 决策 8 & 12 + ADR-0028 隔离透传）
  const [dramaProjects, setDramaProjects] = useState<DramaProjectRecord[]>([]);
  const [selectedProjectId, setSelectedProjectId] = useState<string>("");
  const [selectedSeriesId, setSelectedSeriesId] = useState<string>("");
  const [selectedEpisodeId, setSelectedEpisodeId] = useState<string>("");
  const [selectedShotId, setSelectedShotId] = useState<string>("");
  const [selectedRoleName, setSelectedRoleName] = useState<string>("");
  const [selectedShotIndex, setSelectedShotIndex] = useState<number>(0);
  const [museSessionMode, setMuseSessionMode] = useState<"auto" | "sidechat" | "master">("auto");
  const [museWorkspaceRefsInput, setMuseWorkspaceRefsInput] = useState<string>("");
  const [derivedImageRef, setDerivedImageRef] = useState<string>("");
  const [derivedAudioRef, setDerivedAudioRef] = useState<string>("");
  const [extraDerivedRefs, setExtraDerivedRefs] = useState<string[]>([]);
  // 非 Muse 模型的链式精修父任务上下文（点击主操作「精修」激活）
  const [refineParentTask, setRefineParentTask] = useState<VideoTask | null>(null);

  // ─── 任务池与舞台 / 胶片条状态 ────────────────────────────────────
  const [submitting, setSubmitting] = useState<boolean>(false);
  const [tasks, setTasks] = useState<VideoTask[]>([]);
  const [tasksLoaded, setTasksLoaded] = useState<boolean>(false);
  const [selectedEntryId, setSelectedEntryId] = useState<string | null>(null);
  const [pinnedChainKey, setPinnedChainKey] = useState<string | null>(null);
  const [selectedVersionByChain, setSelectedVersionByChain] = useState<Record<string, number>>({});
  const [uncollapsedChainKey, setUncollapsedChainKey] = useState<string | null>(null);
  const [unreadCompletedChainKeys, setUnreadCompletedChainKeys] = useState<Set<string>>(
    () => new Set(),
  );
  const [detailsOpen, setDetailsOpen] = useState<boolean>(false);

  // ─── 抽屉、弹窗与反馈状态 ─────────────────────────────────────────
  const [cameraDrawerOpen, setCameraDrawerOpen] = useState<boolean>(false);
  const [failedDrawerOpen, setFailedDrawerOpen] = useState<boolean>(false);
  const [allWorksDrawerOpen, setAllWorksDrawerOpen] = useState<boolean>(false);
  const [allWorksView, setAllWorksView] = useState<AllWorksDrawerView>("time");
  const [allWorksProjectId, setAllWorksProjectId] = useState<string | null>(null);

  // 「全部作品 → 按时间」筛选状态
  const [drawerSearch, setDrawerSearch] = useState<string>("");
  const [drawerSourceFilter, setDrawerSourceFilter] = useState<string>("all");
  const [drawerProjectFilter, setDrawerProjectFilter] = useState<string>("all");
  const [drawerVisibleLimit, setDrawerVisibleLimit] = useState<number>(24);

  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [rescuingId, setRescuingId] = useState<string | null>(null);
  const [retryingId, setRetryingId] = useState<string | null>(null);
  const [retryingAllFailed, setRetryingAllFailed] = useState<boolean>(false);
  const [clearingFailed, setClearingFailed] = useState<boolean>(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [toast, setToast] = useState<StudioToastState | null>(null);
  const [isAdmin, setIsAdmin] = useState<boolean>(true);
  const [cloudKeyModalOpen, setCloudKeyModalOpen] = useState<boolean>(false);
  const [vaultPickerOpen, setVaultPickerOpen] = useState<boolean>(false);
  const [refineAnchorTask, setRefineAnchorTask] = useState<VideoTask | null>(null);
  const [freeMuseAccount, setFreeMuseAccount] = useState<AccountView | null>(null);
  const [museAccounts, setMuseAccounts] = useState<AccountView[]>([]);
  const [comparePair, setComparePair] = useState<{ prev: VideoTask; curr: VideoTask } | null>(null);
  const [leftPanelCollapsed, setLeftPanelCollapsed] = useState<boolean>(false);
  const [loadedVideoMeta, setLoadedVideoMeta] = useState<{
    taskId: string;
    width: number;
    height: number;
  } | null>(null);

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const promptTextareaRef = useRef<HTMLTextAreaElement | null>(null);
  const prevTasksRef = useRef<VideoTask[]>([]);
  const selectedEntryIdRef = useRef<string | null>(null);
  const pendingHashFocusRef = useRef<{ workId?: string; batchId?: string } | null>(null);
  const toastTimerRef = useRef<number | null>(null);

  useEffect(() => {
    selectedEntryIdRef.current = selectedEntryId;
  }, [selectedEntryId]);

  const showToast = useCallback((next: Omit<StudioToastState, "id">, durationMs = 5000) => {
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current);
      toastTimerRef.current = null;
    }
    const id = `t_${Date.now()}`;
    setToast({ id, ...next });
    if (durationMs > 0) {
      toastTimerRef.current = window.setTimeout(() => {
        setToast((curr) => (curr?.id === id ? null : curr));
        toastTimerRef.current = null;
      }, durationMs);
    }
  }, []);

  useEffect(() => {
    return () => {
      if (toastTimerRef.current !== null) {
        window.clearTimeout(toastTimerRef.current);
      }
    };
  }, []);

  // ─── AI 扩写 / 润色与专业运镜风格状态 ──────────────────────────────
  const [enhancingAction, setEnhancingAction] = useState<"expand" | "polish" | null>(null);
  const [previousPrompt, setPreviousPrompt] = useState<string | null>(null);
  const [enhanceResult, setEnhanceResult] = useState<VideoPromptExpandResponse | null>(null);
  const [enhanceLang, setEnhanceLang] = useState<"zh" | "en">("zh");
  const [selectedCameraId, setSelectedCameraId] = useState<string | null>(null);
  const [hoveredCameraId, setHoveredCameraId] = useState<string | null>(null);
  const [cameraCategory, setCameraCategory] = useState<CameraCategory>("全部");

  // 本项目素材库选择器（图片 / 语音 / 视频）
  const [assetPickerOpen, setAssetPickerOpen] = useState<boolean>(false);
  const [assetPickerTab, setAssetPickerTab] = useState<"images" | "audio" | "videos">("images");
  const [assetLoading, setAssetLoading] = useState<boolean>(false);
  const [galleryAssets, setGalleryAssets] = useState<ServerGalleryWork[]>([]);
  const [audioAssets, setAudioAssets] = useState<AudioHistoryItem[]>([]);
  const assetLoadedAtRef = useRef<number>(0);

  // Muse 运镜演示视频本地缓存
  const [musePreviewUrls, setMusePreviewUrls] = useState<Record<string, string>>(() => {
    try {
      const saved = localStorage.getItem("ai_web_free_muse_camera_previews");
      return saved ? (JSON.parse(saved) as Record<string, string>) : {};
    } catch {
      return {};
    }
  });
  const [museGeneratingMap, setMuseGeneratingMap] = useState<Record<string, boolean>>({});
  const [museProgressMap, setMuseProgressMap] = useState<Record<string, number>>({});
  const [museErrorMap, setMuseErrorMap] = useState<Record<string, string | null>>({});
  const [pickingDemoForPresetId, setPickingDemoForPresetId] = useState<string | null>(null);
  const dismissedPreviewsRef = useRef<Set<string>>(
    (() => {
      try {
        const raw = localStorage.getItem("ai_web_free_dismissed_camera_previews");
        return new Set<string>(raw ? (JSON.parse(raw) as string[]) : []);
      } catch {
        return new Set<string>();
      }
    })(),
  );
  const taskCameraMapRef = useRef<Record<string, string>>({});

  // ─── Hash 路由上下文解析（短剧画布 / 血缘链跳转带参回填） ───────────
  const applyHashContext = useCallback(() => {
    const hash = window.location.hash || "";
    const normalized = hash.replace(/^#\/?/, "").toLowerCase();
    if (!normalized.startsWith("video")) return;
    const params = parseStudioHashParams(hash);
    if (params.projectId) {
      setSelectedProjectId(params.projectId);
    }
    if (params.seriesId !== undefined) {
      setSelectedSeriesId(params.seriesId);
    }
    if (params.episodeId !== undefined) {
      setSelectedEpisodeId(params.episodeId);
    }
    if (params.shotId !== undefined) {
      setSelectedShotId(params.shotId);
    }
    if (params.roleName !== undefined) {
      setSelectedRoleName(params.roleName);
    }
    if (params.shotIndex !== undefined) {
      setSelectedShotIndex(params.shotIndex);
    }
    if (params.prompt) {
      setPrompt(params.prompt);
    }
    if (params.imageUrl) {
      setImageUrl(params.imageUrl);
    }
    if (params.audioUrl) {
      setAudioUrl(params.audioUrl);
    }
    if (params.derivedFrom) {
      setExtraDerivedRefs(
        params.derivedFrom
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean),
      );
    }
    if (params.workId || params.batchId) {
      pendingHashFocusRef.current = {
        workId: params.workId,
        batchId: params.batchId,
      };
    }
  }, []);

  useEffect(() => {
    applyHashContext();
    window.addEventListener("hashchange", applyHashContext);
    return () => window.removeEventListener("hashchange", applyHashContext);
  }, [applyHashContext]);

  // ─── Escape 关闭左/右抽屉 ──────────────────────────────────────────
  useEffect(() => {
    if (!cameraDrawerOpen && !failedDrawerOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setCameraDrawerOpen(false);
        setFailedDrawerOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [cameraDrawerOpen, failedDrawerOpen]);

  const openMuseRefineModal = useCallback((task: VideoTask) => {
    setRefineAnchorTask(task);
    void fetchAccounts("meta_muse")
      .then((res) => setMuseAccounts(res.accounts || []))
      .catch(() => {});
  }, []);

  const openAssetPicker = async (tab: "images" | "audio" | "videos", force = false) => {
    setAssetPickerTab(tab);
    setAssetPickerOpen(true);
    const cacheFresh =
      !force &&
      assetLoadedAtRef.current > 0 &&
      Date.now() - assetLoadedAtRef.current < 30_000 &&
      (galleryAssets.length > 0 || audioAssets.length > 0);
    if (cacheFresh) return;
    setAssetLoading(true);
    try {
      const [galleryRes, audioRes] = await Promise.all([
        fetchServerGallery({ pageSize: 40 }).catch(() => ({ items: [] })),
        fetchAudioHistory().catch(() => ({ records: [] })),
      ]);
      setGalleryAssets(galleryRes.items || []);
      setAudioAssets(audioRes.records || []);
      assetLoadedAtRef.current = Date.now();
    } finally {
      setAssetLoading(false);
    }
  };

  const handleReuseVideoTask = useCallback(
    (t: VideoTask) => {
      if (t.prompt) setPrompt(t.prompt);
      if (t.model) setModel(t.model);
      if (t.duration) setDuration(t.duration);
      setImageUrl(t.image_url || "");
      setAudioUrl(t.audio_url || "");
      setDerivedImageRef("");
      setDerivedAudioRef("");
      if (t.derived_from && t.derived_from.length > 0) {
        setExtraDerivedRefs(t.derived_from);
      }
      if (t.project_id) {
        setSelectedProjectId(t.project_id);
      }
      if (t.role_name) {
        setSelectedRoleName(t.role_name);
      }
      if (t.shot_index && t.shot_index > 0) {
        setSelectedShotIndex(t.shot_index);
      }
      setRefineParentTask(null);
      setAssetPickerOpen(false);
      promptTextareaRef.current?.focus();
      showToast({ kind: "info", text: "已将视频参数回填至左栏，可微调后重新提交" }, 3000);
    },
    [showToast],
  );

  const handleStartRefineVideo = useCallback(
    (t: VideoTask) => {
      if (isMuseVideoTask(t)) {
        openMuseRefineModal(t);
        return;
      }
      // 非 Muse 模型：激活左栏链式精修模式，提交后沿用 parent_task_id / root_task_id 生成下一版本
      if (t.prompt) setPrompt(t.prompt);
      if (t.model) setModel(t.model);
      if (t.duration) setDuration(t.duration);
      setImageUrl(t.image_url || "");
      setAudioUrl(t.audio_url || "");
      if (t.project_id) setSelectedProjectId(t.project_id);
      if (t.role_name) setSelectedRoleName(t.role_name);
      if (t.shot_index && t.shot_index > 0) setSelectedShotIndex(t.shot_index);
      setRefineParentTask(t);
      promptTextareaRef.current?.focus();
      showToast(
        {
          kind: "info",
          text: `已进入基于 v${t.revision || 1} 的链式精修模式，修改提示词后提交即可生成下一版本`,
        },
        4000,
      );
    },
    [openMuseRefineModal, showToast],
  );

  const applyUserAssetToVideoStudio = useCallback(
    (asset: UserAsset) => {
      const meta = parseAssetMeta(asset);
      if (typeof meta.model === "string" && meta.model.trim()) {
        setModel(meta.model.trim());
      }
      if (typeof meta.duration === "number" && meta.duration > 0) {
        setDuration(meta.duration);
      }
      if (asset.type === "image" && asset.url) {
        setImageUrl(asset.url);
        if (asset.source_ref_id) {
          setDerivedImageRef(
            asset.source_ref_id.includes(":")
              ? asset.source_ref_id
              : `img:${asset.source_ref_id}`,
          );
        }
        if (asset.content && !prompt.trim()) setPrompt(asset.content);
        return;
      }
      if (asset.type === "audio" && asset.url) {
        setAudioUrl(asset.url);
        if (asset.source_ref_id) {
          setDerivedAudioRef(
            asset.source_ref_id.includes(":")
              ? asset.source_ref_id
              : `aud:${asset.source_ref_id}`,
          );
        }
        return;
      }
      if (typeof meta.image_url === "string" && meta.image_url) {
        setImageUrl(meta.image_url);
      }
      if (typeof meta.audio_url === "string" && meta.audio_url) {
        setAudioUrl(meta.audio_url);
      }
      const textVal = (asset.content || asset.description || "").trim();
      if (textVal) setPrompt(textVal);
    },
    [prompt],
  );

  useEffect(() => {
    const pending = consumePendingAssetDispatch("video");
    if (pending?.asset) {
      applyUserAssetToVideoStudio(pending.asset);
    }
    const onDispatch = (ev: Event) => {
      const payload = (ev as CustomEvent<AssetDispatchPayload>).detail;
      if (payload?.target === "video" && payload.asset) {
        consumePendingAssetDispatch("video");
        applyUserAssetToVideoStudio(payload.asset);
      }
    };
    window.addEventListener(ASSET_DISPATCH_EVENT, onDispatch);
    return () => window.removeEventListener(ASSET_DISPATCH_EVENT, onDispatch);
  }, [applyUserAssetToVideoStudio]);

  const selectedCameraPreset: VideoCameraPreset | undefined = VIDEO_CAMERA_PRESETS.find(
    (c) => c.id === selectedCameraId,
  );

  const filteredCameraPresets =
    cameraCategory === "全部"
      ? VIDEO_CAMERA_PRESETS
      : VIDEO_CAMERA_PRESETS.filter((c) => c.category === cameraCategory);

  const previewCameraPreset: VideoCameraPreset =
    VIDEO_CAMERA_PRESETS.find((c) => c.id === (hoveredCameraId || selectedCameraId)) ||
    filteredCameraPresets[0] ||
    VIDEO_CAMERA_PRESETS[0];

  const persistDismissedPreviews = () => {
    try {
      localStorage.setItem(
        "ai_web_free_dismissed_camera_previews",
        JSON.stringify(Array.from(dismissedPreviewsRef.current)),
      );
    } catch {
      // ignore storage quota
    }
  };

  const setPresetPreviewUrl = (presetId: string, videoUrl: string) => {
    dismissedPreviewsRef.current.delete(`${presetId}::${videoUrl}`);
    persistDismissedPreviews();
    setMusePreviewUrls((prev) => {
      const next = { ...prev, [presetId]: videoUrl };
      try {
        localStorage.setItem("ai_web_free_muse_camera_previews", JSON.stringify(next));
      } catch {
        // ignore storage quota
      }
      return next;
    });
  };

  const handleClearMusePreview = (preset: VideoCameraPreset) => {
    const oldUrl = musePreviewUrls[preset.id];
    if (oldUrl) {
      dismissedPreviewsRef.current.add(`${preset.id}::${oldUrl}`);
      persistDismissedPreviews();
    }
    setMusePreviewUrls((prev) => {
      if (!prev[preset.id]) return prev;
      const next = { ...prev };
      delete next[preset.id];
      try {
        localStorage.setItem("ai_web_free_muse_camera_previews", JSON.stringify(next));
      } catch {
        // ignore storage quota
      }
      return next;
    });
  };

  const handlePickVideoForPreview = (preset: VideoCameraPreset) => {
    setPickingDemoForPresetId(preset.id);
    void openAssetPicker("videos");
  };

  const matchPresetForTask = (t: VideoTask): string | null => {
    if (taskCameraMapRef.current[t.task_id]) {
      return taskCameraMapRef.current[t.task_id];
    }
    const p = (t.prompt || "").trim();
    if (!p) return null;
    for (const preset of VIDEO_CAMERA_PRESETS) {
      if (
        p === preset.musePrompt ||
        p === preset.examplePromptEn ||
        p === preset.examplePromptZh ||
        p.includes(preset.termEn) ||
        p.includes(preset.insertClauseEn) ||
        p.includes(preset.insertClauseZh)
      ) {
        return preset.id;
      }
    }
    return null;
  };

  const syncPreviewUrlsFromTasks = useCallback((taskList: VideoTask[]) => {
    const updates: Record<string, string> = {};
    for (const t of taskList) {
      if (t.status === "SUCCEEDED" && t.video_url) {
        const presetId = matchPresetForTask(t);
        if (
          presetId &&
          !updates[presetId] &&
          !dismissedPreviewsRef.current.has(`${presetId}::${t.video_url}`)
        ) {
          updates[presetId] = t.video_url;
        }
      }
    }
    if (Object.keys(updates).length === 0) return;
    setMusePreviewUrls((prev) => {
      let changed = false;
      const next = { ...prev };
      for (const [k, v] of Object.entries(updates)) {
        if (!next[k] || Object.values(taskCameraMapRef.current).includes(k)) {
          if (next[k] !== v) {
            next[k] = v;
            changed = true;
          }
        }
      }
      if (!changed) return prev;
      try {
        localStorage.setItem("ai_web_free_muse_camera_previews", JSON.stringify(next));
      } catch {
        // ignore storage quota
      }
      return next;
    });
  }, []);

  const loadModels = useCallback(async () => {
    setModelsLoading(true);
    try {
      const models = await fetchVideoModels();
      setModelsList(models || []);
      setModel((prev) => resolvePreferredVideoModel(prev, models || []));
    } catch {
      // ignore
    } finally {
      setModelsLoading(false);
    }
  }, []);

  // 拉取视频任务并检测后台任务完成/失败迁移（不抢占舞台）
  const loadTasks = useCallback(async () => {
    try {
      const res = await fetchVideoTasks();
      const list = res.tasks || [];
      const prev = prevTasksRef.current;

      if (prev.length > 0) {
        const { newlySucceeded, newlyFailed } = detectNewlySettledVideoTasks(prev, list);
        const taskMap = new Map(list.map((t) => [t.task_id, t]));
        const currentSel = selectedEntryIdRef.current;

        for (const doneTask of newlySucceeded) {
          const chainKey = resolveVideoChainKey(doneTask, taskMap);
          const watchingThisTask = currentSel === inProgressTileId(doneTask.task_id);
          if (watchingThisTask) {
            // 用户正在舞台盯看该任务 → 无缝切换至已完成精修链，且先保持不折进合集
            setPinnedChainKey(null);
            setSelectedEntryId(chainKey);
            setUncollapsedChainKey(chainKey);
            setSelectedVersionByChain((m) => {
              const next = { ...m };
              delete next[chainKey];
              return next;
            });
          } else {
            // 后台任务完成 → 不抢舞台！点亮未读亮点 + 弹带「查看」按钮的 Toast
            setUnreadCompletedChainKeys((prevSet) => {
              const next = new Set(prevSet);
              next.add(chainKey);
              return next;
            });
            const summary = (doneTask.prompt || doneTask.task_id).slice(0, 28);
            showToast(
              {
                kind: "success",
                text: `「${summary}」已完成`,
                actionLabel: "查看",
                onAction: () => {
                  setUnreadCompletedChainKeys((prevSet) => {
                    const next = new Set(prevSet);
                    next.delete(chainKey);
                    return next;
                  });
                  setPinnedChainKey(chainKey);
                  setSelectedEntryId(chainKey);
                  setSelectedVersionByChain((m) => {
                    const next = { ...m };
                    delete next[chainKey];
                    return next;
                  });
                  setToast(null);
                },
              },
              6000,
            );
          }
        }

        for (const failedTask of newlyFailed) {
          const watchingThisTask = currentSel === inProgressTileId(failedTask.task_id);
          if (watchingThisTask) {
            setSelectedEntryId(null);
          }
          const summary = (failedTask.prompt || failedTask.task_id).slice(0, 26);
          showToast(
            {
              kind: "error",
              text: `「${summary}」生成失败`,
              actionLabel: "查看失败",
              onAction: () => {
                setFailedDrawerOpen(true);
                setToast(null);
              },
            },
            6000,
          );
        }
      }

      prevTasksRef.current = list;
      setTasks(list);
      setTasksLoaded(true);
      syncPreviewUrlsFromTasks(list);
    } catch {
      setTasksLoaded(true);
    }
  }, [showToast, syncPreviewUrlsFromTasks]);

  useEffect(() => {
    void loadModels();
    void loadTasks();
    fetchAuthStatus()
      .then((s) => setIsAdmin(!s.auth_required || s.unlocked))
      .catch(() => setIsAdmin(true));
    fetchDramaProjects()
      .then((projects) => setDramaProjects(projects))
      .catch(() => {});
    fetchAccounts("meta_muse")
      .then((res) => setMuseAccounts(res.accounts || []))
      .catch(() => {});
  }, [loadModels, loadTasks]);

  // 存在排队/运行中任务时每 3 秒自动刷新进度
  const hasRunningTasks = useMemo(
    () => tasks.some((t) => t.status === "PENDING" || t.status === "RUNNING"),
    [tasks],
  );

  useEffect(() => {
    if (!hasRunningTasks) return;
    const timer = window.setInterval(() => {
      void loadTasks();
    }, 3000);
    return () => window.clearInterval(timer);
  }, [hasRunningTasks, loadTasks]);

  const runMusePreviewGeneration = async (preset: VideoCameraPreset, force = false) => {
    if ((!force && musePreviewUrls[preset.id]) || museGeneratingMap[preset.id]) return;
    setSelectedCameraId(preset.id);
    setMuseGeneratingMap((prev) => ({ ...prev, [preset.id]: true }));
    setMuseProgressMap((prev) => ({ ...prev, [preset.id]: 10 }));
    setMuseErrorMap((prev) => ({ ...prev, [preset.id]: null }));

    const liveActionPrompt = preset.musePrompt;

    try {
      const res = await submitVideo(liveActionPrompt, undefined, 5, "muse-video", undefined, {
        source: "video_studio",
      });
      const taskId = res.task_id;
      const pollTimer = window.setInterval(async () => {
        try {
          const latest = await getVideoTask(taskId);
          setMuseProgressMap((prev) => ({
            ...prev,
            [preset.id]: latest.progress ?? 50,
          }));
          if (latest.status === "SUCCEEDED" && latest.video_url) {
            window.clearInterval(pollTimer);
            setPresetPreviewUrl(preset.id, latest.video_url);
            setMuseGeneratingMap((prev) => ({ ...prev, [preset.id]: false }));
            void loadTasks();
          } else if (latest.status === "FAILED") {
            window.clearInterval(pollTimer);
            setMuseErrorMap((prev) => ({
              ...prev,
              [preset.id]: latest.error_msg || "Muse AI 生成失败",
            }));
            setMuseGeneratingMap((prev) => ({ ...prev, [preset.id]: false }));
            void loadTasks();
          }
        } catch (pollErr: unknown) {
          window.clearInterval(pollTimer);
          setMuseErrorMap((prev) => ({
            ...prev,
            [preset.id]: pollErr instanceof Error ? pollErr.message : "轮询 Muse 任务失败",
          }));
          setMuseGeneratingMap((prev) => ({ ...prev, [preset.id]: false }));
        }
      }, 2500);
    } catch (err: unknown) {
      setMuseErrorMap((prev) => ({
        ...prev,
        [preset.id]: err instanceof Error ? err.message : "提交 Muse 实拍任务失败",
      }));
      setMuseGeneratingMap((prev) => ({ ...prev, [preset.id]: false }));
    }
  };

  const handleGenerateMusePreview = (preset: VideoCameraPreset) =>
    void runMusePreviewGeneration(preset, false);

  const handleRegenerateMusePreview = (preset: VideoCameraPreset) =>
    void runMusePreviewGeneration(preset, true);

  const handleEnhancePrompt = async (action: "expand" | "polish") => {
    const raw = prompt.trim();
    if (!raw || enhancingAction) return;
    setEnhancingAction(action);
    setErrorMsg(null);
    setPreviousPrompt(prompt);
    try {
      const hasChinese = /[\u4e00-\u9fff]/.test(raw);
      const res = await expandVideoPrompt({
        prompt: raw,
        action,
        camera_style: selectedCameraPreset
          ? `${selectedCameraPreset.nameZh} (${selectedCameraPreset.termEn})`
          : undefined,
        model,
        duration,
        has_image: Boolean(imageUrl.trim()),
      });
      const defaultLang: "zh" | "en" = hasChinese ? "zh" : "en";
      setEnhanceResult(res);
      setEnhanceLang(defaultLang);
      setPrompt(defaultLang === "zh" ? res.prompt_zh : res.prompt_en);
    } catch (err: unknown) {
      setErrorMsg(
        err instanceof Error
          ? err.message
          : action === "polish"
            ? "AI 润色失败"
            : "AI 扩写失败",
      );
      setPreviousPrompt(null);
    } finally {
      setEnhancingAction(null);
    }
  };

  const handleSwitchEnhanceLang = (lang: "zh" | "en") => {
    if (!enhanceResult) return;
    setEnhanceLang(lang);
    setPrompt(lang === "zh" ? enhanceResult.prompt_zh : enhanceResult.prompt_en);
  };

  const handleUndoEnhance = () => {
    if (previousPrompt !== null) {
      setPrompt(previousPrompt);
      setPreviousPrompt(null);
      setEnhanceResult(null);
    }
  };

  const handleAppendCameraClause = (preset: VideoCameraPreset) => {
    const hasChinese = /[\u4e00-\u9fff]/.test(prompt) || !prompt.trim();
    const clause = hasChinese ? preset.insertClauseZh : preset.insertClauseEn;
    setSelectedCameraId(preset.id);
    setPrompt((prev) => {
      const trimmed = prev.trim();
      if (!trimmed) return clause;
      if (trimmed.includes(preset.termEn) || trimmed.includes(preset.nameZh)) return prev;
      return `${trimmed}${trimmed.endsWith("。") || trimmed.endsWith(".") ? " " : "，"}${clause}`;
    });
    setCameraDrawerOpen(false);
  };

  const handleApplyCameraExample = (preset: VideoCameraPreset) => {
    setSelectedCameraId(preset.id);
    setPreviousPrompt(prompt);
    setEnhanceResult({
      title_zh: preset.nameZh,
      camera_move: `${preset.termEn} / ${preset.nameZh}`,
      prompt_zh: preset.examplePromptZh,
      prompt_en: preset.examplePromptEn,
      action: "expand",
      source: "camera_preset",
    });
    setEnhanceLang("zh");
    setPrompt(preset.examplePromptZh);
    if (
      preset.recommendedModel &&
      modelsList.some((m) => m.id === preset.recommendedModel && m.available === true)
    ) {
      setModel(preset.recommendedModel);
    }
    setCameraDrawerOpen(false);
  };

  const readImageFileToDataURL = (file: File) => {
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") {
        setImageUrl(reader.result);
        setDerivedImageRef("");
      }
    };
    reader.readAsDataURL(file);
  };

  const handlePasteImage = (e: React.ClipboardEvent) => {
    const items = e.clipboardData?.items;
    if (!items) return;
    for (let i = 0; i < items.length; i++) {
      const item = items[i];
      if (item.type.startsWith("image/")) {
        const file = item.getAsFile();
        if (file) {
          e.preventDefault();
          readImageFileToDataURL(file);
          return;
        }
      }
    }
  };

  // ─── 归属工程下拉选项 ─────────────────────────────────────────────
  const projectOptions = useMemo(() => {
    const map = new Map<string, string>();
    for (const p of dramaProjects) {
      if (p.id) map.set(p.id, p.title || p.id);
    }
    for (const t of tasks) {
      if (t.project_id && !map.has(t.project_id)) {
        map.set(t.project_id, t.project_title || t.project_id);
      }
    }
    if (selectedProjectId && !map.has(selectedProjectId)) {
      map.set(selectedProjectId, selectedProjectId);
    }
    return Array.from(map.entries()).map(([id, title]) => ({ id, title }));
  }, [dramaProjects, tasks, selectedProjectId]);

  const selectedProjectTitle = useMemo(() => {
    if (!selectedProjectId) return "";
    return projectOptions.find((p) => p.id === selectedProjectId)?.title || selectedProjectId;
  }, [projectOptions, selectedProjectId]);

  // ─── 任务状态分流 & 精修链归组 & 胶片条折叠 ────────────────────────
  const { inProgressTasks, failedTasks, succeededTasks } = useMemo(
    () => partitionVideoTasks(tasks),
    [tasks],
  );

  // 全量视频精修链（含短剧画布/MCP等所有来源，用于「全部作品」与血缘定位上舞台）
  const allVideoChains = useMemo(
    () => groupVideoChains(succeededTasks, { allTasksForRootLookup: tasks }),
    [succeededTasks, tasks],
  );

  // 本工坊视频精修链（胶片条仅展示本工坊产出，兼容无 source 字段的早期记录）
  const studioVideoChains = useMemo(
    () => allVideoChains.filter((c) => !c.source || c.source === "video_studio"),
    [allVideoChains],
  );

  const filmstripEntries = useMemo(() => {
    const batchLikes: VideoFilmstripBatch[] = studioVideoChains.map((chain) => ({
      batchId: chain.chainKey,
      prompt: chain.prompt,
      projectId: chain.projectId,
      projectTitle: chain.projectTitle,
      latestTimestamp: chain.latestTimestamp,
      coverUrl: chain.coverUrl ? toThumbImageUrl(chain.coverUrl, 320) : "",
      itemCoverUrls: chain.versionCoverUrls.map((u) => toThumbImageUrl(u, 320)),
      itemCount: chain.versionCount,
      badgeText: chain.versionCount > 1 ? `v×${chain.versionCount}` : undefined,
      hasFreshDot: unreadCompletedChainKeys.has(chain.chainKey),
      rawChain: chain,
    }));
    return buildFilmstripEntries(batchLikes, {
      maxEntries: 30,
      uncollapsedBatchId: uncollapsedChainKey,
    });
  }, [studioVideoChains, unreadCompletedChainKeys, uncollapsedChainKey]);

  const filmstripInProgressItems: StudioFilmstripInProgressItem[] = useMemo(
    () =>
      inProgressTasks.map((t) => {
        const cover = resolveVideoTaskCoverUrl(t);
        const pct = Math.max(0, Math.min(99, Math.round(t.progress || 0)));
        return {
          id: inProgressTileId(t.task_id),
          label: `${pct}%`,
          progress: pct,
          title: `${t.status === "PENDING" ? "排队中" : "渲染中"} · ${t.prompt || t.task_id}`,
          aspect: "video",
          coverUrl: cover ? toThumbImageUrl(cover, 320) : undefined,
        };
      }),
    [inProgressTasks],
  );

  const filmstripTiles: StudioFilmstripTile[] = useMemo(
    () =>
      filmstripEntries.map((entry) => {
        if (entry.kind === "collection") {
          return {
            id: entry.id,
            kind: "collection",
            title: entry.projectTitle,
            mosaicUrls: entry.mosaicUrls,
            topLeftBadge: "合集",
            badgeText: `${entry.batchCount} 批`,
          };
        }
        return {
          id: entry.id,
          kind: "batch",
          title: entry.batch.prompt || "未命名视频",
          coverUrl: entry.batch.coverUrl || undefined,
          badgeText: entry.batch.badgeText,
          hasFreshDot: entry.batch.hasFreshDot,
          aspect: "video",
          isUncollapsedFresh: entry.isUncollapsedFresh,
        };
      }),
    [filmstripEntries],
  );

  // 将指定视频任务/精修链调上舞台（用于全部作品抽屉、合集卡点击、血缘链与 URL Hash 定位）
  const focusVideoWorkOnStage = useCallback(
    (target: { workId?: string; chainKey?: string }) => {
      // 1. 先检查是否正在进行中
      if (target.workId) {
        const running = inProgressTasks.find((t) => t.task_id === target.workId);
        if (running) {
          setPinnedChainKey(null);
          setSelectedEntryId(inProgressTileId(running.task_id));
          return true;
        }
      }

      // 2. 在全部已完成精修链中查找
      let foundChain: StudioVideoChain<VideoTask> | undefined;
      let targetVersionIdx = -1;

      if (target.workId) {
        foundChain = allVideoChains.find((c) =>
          c.versions.some((v) => v.task_id === target.workId),
        );
        if (foundChain) {
          targetVersionIdx = foundChain.versions.findIndex((v) => v.task_id === target.workId);
        }
      }
      if (!foundChain && target.chainKey) {
        foundChain = allVideoChains.find((c) => c.chainKey === target.chainKey);
      }

      if (!foundChain) return false;

      const directEntry = filmstripEntries.find(
        (e) => e.kind === "batch" && e.id === foundChain!.chainKey,
      );
      if (directEntry) {
        setPinnedChainKey(null);
        setSelectedEntryId(directEntry.id);
      } else {
        setPinnedChainKey(foundChain.chainKey);
        setSelectedEntryId(foundChain.chainKey);
      }

      setUnreadCompletedChainKeys((prev) => {
        if (!prev.has(foundChain!.chainKey)) return prev;
        const next = new Set(prev);
        next.delete(foundChain!.chainKey);
        return next;
      });

      if (targetVersionIdx >= 0) {
        setSelectedVersionByChain((prev) => ({
          ...prev,
          [foundChain!.chainKey]: targetVersionIdx,
        }));
      }

      return true;
    },
    [allVideoChains, filmstripEntries, inProgressTasks],
  );

  // 响应 URL hash 中的 work/batch 聚焦请求
  useEffect(() => {
    const pending = pendingHashFocusRef.current;
    if (!pending || !tasksLoaded) return;
    if (
      focusVideoWorkOnStage({
        workId: pending.workId,
        chainKey: pending.batchId,
      })
    ) {
      pendingHashFocusRef.current = null;
    }
  }, [tasksLoaded, allVideoChains, inProgressTasks, focusVideoWorkOnStage]);

  // ─── 解析当前舞台渲染对象 ─────────────────────────────────────────
  const selectedRunningTaskId = parseInProgressTileId(selectedEntryId);
  const activeInProgressTask: VideoTask | null = useMemo(() => {
    if (selectedRunningTaskId) {
      return inProgressTasks.find((t) => t.task_id === selectedRunningTaskId) || null;
    }
    // 没有任何选中且存在进行中任务、没有已完成链时，默认聚焦第一个进行中任务
    if (!selectedEntryId && !pinnedChainKey && filmstripEntries.length === 0 && inProgressTasks.length > 0) {
      return inProgressTasks[0];
    }
    return null;
  }, [selectedRunningTaskId, inProgressTasks, selectedEntryId, pinnedChainKey, filmstripEntries.length]);

  const resolvedFilmstripEntry = useMemo(() => {
    if (activeInProgressTask) return null;
    if (pinnedChainKey) {
      const direct = filmstripEntries.find(
        (e) => e.kind === "batch" && e.id === pinnedChainKey,
      );
      if (direct) return direct;
      return null;
    }
    if (selectedEntryId) {
      const hit = filmstripEntries.find((e) => e.id === selectedEntryId);
      if (hit) return hit;
    }
    return filmstripEntries[0] || null;
  }, [activeInProgressTask, pinnedChainKey, selectedEntryId, filmstripEntries]);

  const activeCollectionEntry =
    resolvedFilmstripEntry?.kind === "collection" ? resolvedFilmstripEntry : null;

  const pinnedChain = useMemo(() => {
    if (!pinnedChainKey) return null;
    return allVideoChains.find((c) => c.chainKey === pinnedChainKey) || null;
  }, [pinnedChainKey, allVideoChains]);

  const activeStageChain: StudioVideoChain<VideoTask> | null = useMemo(() => {
    if (activeInProgressTask || activeCollectionEntry) return null;
    if (pinnedChain) return pinnedChain;
    if (resolvedFilmstripEntry?.kind === "batch") {
      return resolvedFilmstripEntry.batch.rawChain;
    }
    return null;
  }, [activeInProgressTask, activeCollectionEntry, pinnedChain, resolvedFilmstripEntry]);

  const activeVersionIndex = useMemo(() => {
    if (!activeStageChain) return 0;
    const saved = selectedVersionByChain[activeStageChain.chainKey];
    if (typeof saved === "number" && saved >= 0 && saved < activeStageChain.versions.length) {
      return saved;
    }
    return Math.max(0, activeStageChain.versions.length - 1);
  }, [activeStageChain, selectedVersionByChain]);

  const activeStageVideo: VideoTask | null = activeStageChain
    ? activeStageChain.versions[activeVersionIndex] || activeStageChain.latestTask
    : null;

  const activePreviousVersion: VideoTask | null = useMemo(() => {
    if (!activeStageChain || !activeStageVideo || activeStageChain.versions.length < 2) {
      return null;
    }
    if (activeStageVideo.parent_task_id) {
      const parentInChain = activeStageChain.versions.find(
        (v) => v.task_id === activeStageVideo.parent_task_id,
      );
      if (parentInChain) return parentInChain;
    }
    if (activeVersionIndex > 0) {
      return activeStageChain.versions[activeVersionIndex - 1];
    }
    return null;
  }, [activeStageChain, activeStageVideo, activeVersionIndex]);

  const activeCollectionRows = useMemo(() => {
    if (!activeCollectionEntry) return [];
    const chains = activeCollectionEntry.batches.map((b) => b.rawChain);
    return groupVideoProjectCollectionRows(chains);
  }, [activeCollectionEntry]);

  const filmstripSelectedId = activeInProgressTask
    ? inProgressTileId(activeInProgressTask.task_id)
    : activeCollectionEntry
      ? activeCollectionEntry.id
      : activeStageChain
        ? activeStageChain.chainKey
        : null;

  const handleSelectFilmstripId = useCallback(
    (id: string) => {
      setPinnedChainKey(null);
      setSelectedEntryId(id);
      // 切换离开刚生成的未折叠批次时，释放防打断缓冲，使其按规则收拢进工程合集卡
      if (uncollapsedChainKey && id !== uncollapsedChainKey) {
        setUncollapsedChainKey(null);
      }
      // 点选清除未读新完成亮点
      setUnreadCompletedChainKeys((prev) => {
        if (!prev.has(id)) return prev;
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    },
    [uncollapsedChainKey],
  );

  // ─── 提交视频任务 / 重试 / 救援 / 删除 ────────────────────────────
  const buildCurrentDerivedFrom = useCallback((): string[] => {
    const refs: string[] = [];
    if (derivedImageRef.trim()) refs.push(derivedImageRef.trim());
    if (derivedAudioRef.trim()) refs.push(derivedAudioRef.trim());
    for (const r of extraDerivedRefs) {
      if (r.trim() && !refs.includes(r.trim())) refs.push(r.trim());
    }
    return refs;
  }, [derivedImageRef, derivedAudioRef, extraDerivedRefs]);

  const parsedMuseWorkspaceRefs = useMemo(
    () =>
      museWorkspaceRefsInput
        .split(/[\n,]+/)
        .map((s) => s.trim())
        .filter(Boolean),
    [museWorkspaceRefsInput],
  );

  const selectedDramaProjectRecord = useMemo(
    () => dramaProjects.find((p) => p.id === selectedProjectId) || null,
    [dramaProjects, selectedProjectId],
  );

  const isMuseModelSelected = useMemo(
    () => model.toLowerCase().includes("muse"),
    [model],
  );

  const previewMuseSubmitScope = useMemo(() => {
    const projSeries = selectedSeriesId || selectedDramaProjectRecord?.project?.series_id || "";
    const projEpNum = selectedDramaProjectRecord?.project?.episode_number;
    return resolveMuseScopeContext({
      projectId: selectedProjectId || undefined,
      projectTitle: selectedDramaProjectRecord?.title || undefined,
      seriesId: projSeries || undefined,
      episodeId: selectedEpisodeId || undefined,
      episodeNumber: projEpNum,
      shotId: selectedShotId || undefined,
      shotIndex: selectedShotIndex > 0 ? selectedShotIndex : undefined,
      rootTaskId: refineParentTask
        ? refineParentTask.root_task_id || refineParentTask.task_id
        : undefined,
      batchId: refineParentTask?.batch_id || undefined,
    });
  }, [
    selectedProjectId,
    selectedSeriesId,
    selectedEpisodeId,
    selectedShotId,
    selectedShotIndex,
    selectedDramaProjectRecord,
    refineParentTask,
  ]);

  const handleSubmit = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (!prompt.trim() && !imageUrl.trim()) return;
    if (submitting) return;
    if (!model.trim()) {
      setErrorMsg("当前暂无可用视频模型，请先前往号池控制台导入视频账号或配置云端 API Key。");
      return;
    }
    setSubmitting(true);
    setErrorMsg(null);

    const derivedFrom = buildCurrentDerivedFrom();
    const batchId = generateBatchId();
    const parentTaskId = refineParentTask?.task_id;
    const rootTaskId = refineParentTask
      ? refineParentTask.root_task_id || refineParentTask.task_id
      : undefined;
    const effectiveSeriesId =
      selectedSeriesId || selectedDramaProjectRecord?.project?.series_id || refineParentTask?.series_id || undefined;
    const effectiveEpisodeId = selectedEpisodeId || refineParentTask?.episode_id || undefined;
    const effectiveEpisodeNumber = selectedDramaProjectRecord?.project?.episode_number || undefined;
    const effectiveShotId = selectedShotId || refineParentTask?.shot_id || undefined;

    try {
      const res = await submitVideo(
        prompt,
        imageUrl || undefined,
        duration,
        model,
        audioUrl || undefined,
        {
          projectId: selectedProjectId || undefined,
          projectTitle: selectedProjectTitle || undefined,
          roleName: selectedRoleName || undefined,
          shotIndex: selectedShotIndex > 0 ? selectedShotIndex : undefined,
          source: "video_studio",
          batchId,
          derivedFrom: derivedFrom.length > 0 ? derivedFrom : undefined,
          parentTaskId,
          rootTaskId,
          seriesId: effectiveSeriesId,
          episodeId: effectiveEpisodeId,
          episodeNumber: effectiveEpisodeNumber,
          shotId: effectiveShotId,
          museSessionMode: isMuseModelSelected ? museSessionMode : undefined,
          workspaceRefs:
            isMuseModelSelected && parsedMuseWorkspaceRefs.length > 0
              ? parsedMuseWorkspaceRefs
              : undefined,
        },
      );
      if (selectedCameraId) {
        taskCameraMapRef.current[res.task_id] = selectedCameraId;
      }
      const initialTask: VideoTask = {
        task_id: res.task_id,
        provider: res.provider || "siliconflow",
        model,
        prompt,
        image_url: imageUrl || undefined,
        audio_url: audioUrl || undefined,
        duration,
        status: "PENDING",
        progress: 8,
        parent_task_id: parentTaskId,
        root_task_id: rootTaskId,
        revision: refineParentTask ? (refineParentTask.revision || 1) + 1 : 1,
        project_id: res.project_id || selectedProjectId || undefined,
        project_title: res.project_title || selectedProjectTitle || undefined,
        role_name: res.role_name || selectedRoleName || undefined,
        shot_index: res.shot_index || (selectedShotIndex > 0 ? selectedShotIndex : undefined),
        source: res.source || "video_studio",
        batch_id: res.batch_id || batchId,
        derived_from: res.derived_from || (derivedFrom.length > 0 ? derivedFrom : undefined),
        series_id: res.series_id || effectiveSeriesId,
        episode_id: res.episode_id || effectiveEpisodeId,
        shot_id: res.shot_id || effectiveShotId,
        muse_binding_id: res.muse_binding_id,
        muse_session_role: res.muse_session_role,
        muse_workspace_dir: res.muse_workspace_dir,
        created_at: new Date().toISOString(),
      };

      const nextList = [initialTask, ...tasks];
      prevTasksRef.current = nextList;
      setTasks(nextList);
      setRefineParentTask(null);
      // 提交新任务后，舞台自动聚焦该新任务
      setPinnedChainKey(null);
      setSelectedEntryId(inProgressTileId(initialTask.task_id));
      setUncollapsedChainKey(rootTaskId || initialTask.task_id);
    } catch (err: unknown) {
      setErrorMsg(err instanceof Error ? err.message : "提交视频生成失败");
    } finally {
      setSubmitting(false);
    }
  };

  const handleRetryFailedTask = async (task: VideoTask, focusStage = true) => {
    setRetryingId(task.task_id);
    setErrorMsg(null);
    try {
      const res = await submitVideo(
        task.prompt,
        task.image_url || undefined,
        task.duration || 5,
        task.model,
        task.audio_url || undefined,
        {
          aspectRatio: task.aspect_ratio || undefined,
          projectId: task.project_id || undefined,
          projectTitle: task.project_title || undefined,
          roleName: task.role_name || undefined,
          shotIndex: task.shot_index && task.shot_index > 0 ? task.shot_index : undefined,
          source: task.source || "video_studio",
          batchId: task.batch_id || generateBatchId(),
          derivedFrom: task.derived_from,
          parentTaskId: task.parent_task_id || undefined,
          rootTaskId: task.root_task_id || undefined,
          seriesId: task.series_id || undefined,
          episodeId: task.episode_id || undefined,
          shotId: task.shot_id || undefined,
          workspaceDir: task.muse_workspace_dir || undefined,
        },
      );
      if (focusStage) {
        setPinnedChainKey(null);
        setSelectedEntryId(inProgressTileId(res.task_id));
        setUncollapsedChainKey(task.root_task_id || res.task_id);
        setFailedDrawerOpen(false);
      }
      await loadTasks();
    } catch (err: unknown) {
      setErrorMsg(err instanceof Error ? err.message : "重试视频任务失败");
    } finally {
      setRetryingId(null);
    }
  };

  const handleRetryAllFailed = async () => {
    if (failedTasks.length === 0 || retryingAllFailed) return;
    setRetryingAllFailed(true);
    setErrorMsg(null);
    let okCount = 0;
    let firstNewId: string | null = null;
    try {
      for (const task of failedTasks) {
        try {
          const res = await submitVideo(
            task.prompt,
            task.image_url || undefined,
            task.duration || 5,
            task.model,
            task.audio_url || undefined,
            {
              aspectRatio: task.aspect_ratio || undefined,
              projectId: task.project_id || undefined,
              projectTitle: task.project_title || undefined,
              roleName: task.role_name || undefined,
              shotIndex: task.shot_index && task.shot_index > 0 ? task.shot_index : undefined,
              source: task.source || "video_studio",
              batchId: task.batch_id || generateBatchId(),
              derivedFrom: task.derived_from,
              parentTaskId: task.parent_task_id || undefined,
              rootTaskId: task.root_task_id || undefined,
              seriesId: task.series_id || undefined,
              episodeId: task.episode_id || undefined,
              shotId: task.shot_id || undefined,
              workspaceDir: task.muse_workspace_dir || undefined,
            },
          );
          okCount++;
          if (!firstNewId) firstNewId = res.task_id;
        } catch {
          // continue retrying remaining tasks
        }
      }
      await loadTasks();
      if (firstNewId) {
        setPinnedChainKey(null);
        setSelectedEntryId(inProgressTileId(firstNewId));
      }
      setFailedDrawerOpen(false);
      showToast({
        kind: okCount > 0 ? "success" : "error",
        text:
          okCount > 0
            ? `已重新提交 ${okCount}/${failedTasks.length} 条失败任务`
            : "批量重试失败，请检查上游模型凭据或网络",
      });
    } finally {
      setRetryingAllFailed(false);
    }
  };

  const handleRescueTask = async (task: VideoTask) => {
    setRescuingId(task.task_id);
    setErrorMsg(null);
    try {
      const res = await rescueVideoTask(task.task_id);
      await loadTasks();
      if (res.task) {
        if (res.task.status === "SUCCEEDED") {
          const ck = res.task.root_task_id || res.task.task_id;
          setPinnedChainKey(null);
          setSelectedEntryId(ck);
          setFailedDrawerOpen(false);
        } else if (res.task.status === "PENDING" || res.task.status === "RUNNING") {
          setPinnedChainKey(null);
          setSelectedEntryId(inProgressTileId(res.task.task_id));
          setFailedDrawerOpen(false);
        }
      }
      showToast({ kind: "success", text: res.message || "已触发 Muse 会话抢救拉取" });
    } catch (err: unknown) {
      setErrorMsg(err instanceof Error ? err.message : "救援拉取失败");
    } finally {
      setRescuingId(null);
    }
  };

  const handleDeleteSingleTask = async (task: VideoTask) => {
    setDeletingId(task.task_id);
    setErrorMsg(null);
    try {
      await deleteVideoTask(task.task_id);
      setTasks((prev) => {
        const next = prev.filter((item) => item.task_id !== task.task_id);
        prevTasksRef.current = next;
        return next;
      });
      if (selectedEntryId === inProgressTileId(task.task_id)) {
        setSelectedEntryId(null);
      }
    } catch (err: unknown) {
      setErrorMsg(err instanceof Error ? err.message : "删除视频记录失败");
    } finally {
      setDeletingId(null);
    }
  };

  const handleDeleteChain = async (chain: StudioVideoChain<VideoTask>) => {
    setDeletingId(chain.chainKey);
    setErrorMsg(null);
    try {
      for (const v of chain.versions) {
        await deleteVideoTask(v.task_id);
      }
      const deletedIds = new Set(chain.versions.map((v) => v.task_id));
      setTasks((prev) => {
        const next = prev.filter((item) => !deletedIds.has(item.task_id));
        prevTasksRef.current = next;
        return next;
      });
      if (pinnedChainKey === chain.chainKey) setPinnedChainKey(null);
      if (selectedEntryId === chain.chainKey) setSelectedEntryId(null);
      showToast({ kind: "info", text: `已删除精修链（共 ${chain.versionCount} 个版本）` }, 3000);
    } catch (err: unknown) {
      setErrorMsg(err instanceof Error ? err.message : "删除精修链失败");
    } finally {
      setDeletingId(null);
    }
  };

  const handleClearAllFailed = async () => {
    if (clearingFailed) return;
    setClearingFailed(true);
    setErrorMsg(null);
    try {
      const res = await clearFailedVideoTasks();
      await loadTasks();
      setFailedDrawerOpen(false);
      showToast({
        kind: "info",
        text: `已清理 ${res.deleted_count ?? failedTasks.length} 条失败记录`,
      });
    } catch (err: unknown) {
      setErrorMsg(err instanceof Error ? err.message : "清理失败任务出错");
    } finally {
      setClearingFailed(false);
    }
  };

  // ─── 次级操作：发往 Chat / 短剧 / 资产库 / 复制 ────────────────────
  const handleCopyText = useCallback(
    async (text: string, label: string) => {
      if (!text) return;
      try {
        await navigator.clipboard.writeText(text);
        showToast({ kind: "success", text: `已复制${label}` }, 2500);
      } catch {
        setErrorMsg(`复制${label}失败，请手动选中复制`);
      }
    },
    [showToast],
  );

  const handleSaveVideoToAssetVault = useCallback(
    async (task: VideoTask) => {
      try {
        const res = await createUserAsset({
          type: "video",
          sub_type: "clip",
          title: (task.prompt || task.task_id).slice(0, 40),
          content: task.prompt,
          url: resolveVideoTaskPlayableUrl(task),
          cover_url: resolveVideoTaskCoverUrl(task) || undefined,
          meta_json: JSON.stringify({
            model: task.model,
            provider: task.provider,
            duration: task.duration,
            image_url: task.image_url,
            audio_url: task.audio_url,
            project_id: task.project_id,
            root_task_id: task.root_task_id || task.task_id,
            revision: task.revision || 1,
          }),
          source: "video_studio",
          source_ref_id: task.task_id,
        });
        showToast({
          kind: "success",
          text: res.deduplicated ? "资产库中已存在该视频" : "已存入统一资产库 (#/assets)",
        });
      } catch (err: unknown) {
        setErrorMsg(err instanceof Error ? err.message : "存入资产库失败");
      }
    },
    [showToast],
  );

  const handleSendVideoToChat = useCallback((task: VideoTask) => {
    const playable = resolveVideoTaskPlayableUrl(task);
    const cover = resolveVideoTaskCoverUrl(task);
    const nowIso = new Date().toISOString();
    dispatchAssetToStudio(
      "chat",
      {
        id: "",
        type: "video",
        sub_type: "clip",
        title: (task.prompt || task.task_id).slice(0, 40),
        content: task.prompt
          ? `参考该视频镜头继续优化或延展分镜：${task.prompt}${playable ? `\n视频链接：${playable}` : ""}`
          : playable,
        url: playable,
        cover_url: cover || undefined,
        is_pinned: false,
        is_favorite: false,
        source: "video_studio",
        source_ref_id: task.task_id,
        file_size: task.file_size || task.expected_bytes || 0,
        use_count: 0,
        created_at: task.created_at || nowIso,
        updated_at: nowIso,
      },
      "prompt",
    );
  }, []);

  // ─── 血缘抽屉 & 跨工坊跳转 ────────────────────────────────────────
  const handleOpenProjectInDrawer = useCallback((projectId: string) => {
    setAllWorksView("project");
    setAllWorksProjectId(projectId);
    setAllWorksDrawerOpen(true);
  }, []);

  const handleOpenLineageOrDrawerNode = useCallback(
    (node: WorkNode) => {
      if (node.kind === "video") {
        const focused = focusVideoWorkOnStage({
          workId: node.id,
          chainKey: node.root_task_id || node.id,
        });
        if (focused) {
          setAllWorksDrawerOpen(false);
          return;
        }
        showToast({ kind: "info", text: "正在刷新视频列表以定位该作品..." }, 2500);
        pendingHashFocusRef.current = {
          workId: node.id,
          batchId: node.root_task_id || node.id,
        };
        setAllWorksDrawerOpen(false);
        void loadTasks();
        return;
      }

      const params = new URLSearchParams();
      params.set("work", node.id);
      if (node.project_id) params.set("project", node.project_id);
      if (node.shot_index && node.shot_index > 0) {
        params.set("shot", String(node.shot_index));
      }
      if (node.role_name) params.set("role", node.role_name);
      const route = node.kind === "audio" ? "tts" : "image";
      setAllWorksDrawerOpen(false);
      window.location.hash = `#/${route}?${params.toString()}`;
    },
    [focusVideoWorkOnStage, loadTasks, showToast],
  );

  // ─── 舞台顶部摘要、底部 3 主操作、更多菜单与详情元数据 ────────────
  const stageHeaderPrompt = activeInProgressTask
    ? activeInProgressTask.prompt || "（基于参考图生成）"
    : activeCollectionEntry
      ? activeCollectionEntry.projectTitle
      : activeStageVideo
        ? activeStageVideo.prompt || "（基于参考图生成）"
        : "";

  const stageHeaderMeta = useMemo(() => {
    if (activeInProgressTask) {
      const label = activeInProgressTask.status === "PENDING" ? "排队中" : "渲染中";
      return `${label} · ${Math.round(activeInProgressTask.progress || 0)}% · ${activeInProgressTask.duration || 5}s`;
    }
    if (activeCollectionEntry) {
      return `本工坊 ${activeCollectionEntry.batchCount} 条链 · ${activeCollectionEntry.totalItemCount} 个版本`;
    }
    if (activeStageVideo) {
      const ts = Date.parse(activeStageVideo.completed_at || activeStageVideo.created_at || "");
      const rel = Number.isFinite(ts) ? formatRelativeTime(ts) : "";
      const measuredDim =
        loadedVideoMeta?.taskId === activeStageVideo.task_id
          ? `${loadedVideoMeta.width}×${loadedVideoMeta.height}`
          : activeStageVideo.width && activeStageVideo.height
            ? `${activeStageVideo.width}×${activeStageVideo.height}`
            : "";
      const parts = [
        rel,
        `${Math.round(activeStageVideo.duration_sec || activeStageVideo.duration || 5)}s`,
        activeStageVideo.aspect_ratio || activeStageVideo.resolution || measuredDim || "16:9",
      ].filter(Boolean);
      return parts.join(" · ");
    }
    return "";
  }, [activeInProgressTask, activeCollectionEntry, activeStageVideo, loadedVideoMeta]);

  // 舞台底栏主操作（严格 3 个常驻：精修 / 复用参数 / 下载；合集卡 2 个）
  const stagePrimaryActions: StudioStageAction[] = useMemo(() => {
    if (activeInProgressTask) {
      const actions: StudioStageAction[] = [
        {
          id: "reuse-running",
          label: "复用参数",
          icon: <Repeat2 size={13} />,
          onClick: () => handleReuseVideoTask(activeInProgressTask),
        },
      ];
      if (isMuseVideoTask(activeInProgressTask) && activeInProgressTask.upstream_session_id) {
        actions.push({
          id: "view-muse-chat",
          label: "查看 Muse 会话",
          icon: <MessageSquare size={13} />,
          variant: "primary",
          title: "在 Muse Chat 中查看当前任务的实时对话与出片进度",
          onClick: () => openMuseRefineModal(activeInProgressTask),
        });
      }
      return actions;
    }
    if (activeCollectionEntry) {
      return [
        {
          id: "open-collection",
          label: "打开完整合集",
          icon: <FolderKanban size={13} />,
          variant: "primary",
          onClick: () => handleOpenProjectInDrawer(activeCollectionEntry.projectId),
        },
        {
          id: "continue-project",
          label: "继续为该工程创作",
          icon: <Plus size={13} />,
          onClick: () => {
            setSelectedProjectId(activeCollectionEntry.projectId);
            promptTextareaRef.current?.focus();
            showToast({
              kind: "success",
              text: `已锁定归属工程「${activeCollectionEntry.projectTitle}」，后续视频将自动归入该工程`,
            });
          },
        },
      ];
    }
    if (!activeStageVideo) return [];
    const playableUrl = resolveVideoTaskPlayableUrl(activeStageVideo);
    return [
      {
        id: "refine",
        label: isMuseVideoTask(activeStageVideo) ? "Muse 对话微调" : "精修",
        icon: isMuseVideoTask(activeStageVideo) ? (
          <MessageSquare size={13} />
        ) : (
          <Wand2 size={13} />
        ),
        variant: "primary",
        title: isMuseVideoTask(activeStageVideo)
          ? "打开 Muse 锚定微调对话，保留原片生成新版本"
          : "基于当前版本链式精修生成下一版本（自动保留版本链）",
        onClick: () => handleStartRefineVideo(activeStageVideo),
      },
      {
        id: "reuse",
        label: "复用参数",
        icon: <Repeat2 size={13} />,
        title: "将此视频的 Prompt、模型、时长与素材回填到左栏",
        onClick: () => handleReuseVideoTask(activeStageVideo),
      },
      {
        id: "download",
        label: "下载",
        icon: <Download size={13} />,
        title: "下载高清 MP4",
        href: playableUrl || undefined,
        download: `${activeStageVideo.task_id}.mp4`,
        disabled: !playableUrl,
      },
    ];
  }, [
    activeInProgressTask,
    activeCollectionEntry,
    activeStageVideo,
    handleReuseVideoTask,
    handleOpenProjectInDrawer,
    handleStartRefineVideo,
    openMuseRefineModal,
    showToast,
  ]);

  // 舞台「更多 ⋯」菜单项
  const stageMoreItems: StudioMenuItem[] = useMemo(() => {
    if (activeInProgressTask) {
      return [
        {
          id: "copy-prompt-running",
          label: "复制 Prompt",
          icon: <Copy size={13} />,
          onClick: () => void handleCopyText(activeInProgressTask.prompt || "", " Prompt"),
        },
        {
          id: "delete-running",
          label: "删除任务",
          icon: <Trash2 size={13} />,
          danger: true,
          dividerBefore: true,
          disabled: deletingId === activeInProgressTask.task_id,
          onClick: () => void handleDeleteSingleTask(activeInProgressTask),
        },
      ];
    }
    if (activeCollectionEntry || !activeStageVideo || !activeStageChain) {
      return [];
    }
    const playableUrl = resolveVideoTaskPlayableUrl(activeStageVideo);
    const items: StudioMenuItem[] = [];

    if (activePreviousVersion) {
      items.push({
        id: "compare-prev",
        label: `与上一版对比 (v${activePreviousVersion.revision || Math.max(1, activeVersionIndex)})`,
        icon: <GitBranch size={13} />,
        onClick: () =>
          setComparePair({ prev: activePreviousVersion, curr: activeStageVideo }),
      });
    }

    items.push(
      {
        id: "send-chat",
        label: "发送到 Chat",
        icon: <MessageSquarePlus size={13} />,
        onClick: () => handleSendVideoToChat(activeStageVideo),
      },
      {
        id: "send-drama",
        label: "发送到短剧画布",
        icon: <Clapperboard size={13} />,
        onClick: () =>
          dispatchDramaCanvas({
            id: activeStageVideo.task_id,
            type: "video",
            title: (activeStageVideo.prompt || "视频工坊镜头").slice(0, 20),
            prompt: activeStageVideo.prompt,
            videoUrl: playableUrl,
            imageUrl: activeStageVideo.image_url,
            audioUrl: activeStageVideo.audio_url,
            durationSec: activeStageVideo.duration,
            sourceView: "video",
          }),
      },
      {
        id: "save-vault",
        label: "存入资产库",
        icon: <BookmarkPlus size={13} />,
        onClick: () => void handleSaveVideoToAssetVault(activeStageVideo),
      },
      {
        id: "copy-prompt",
        label: "复制 Prompt",
        icon: <Copy size={13} />,
        onClick: () => void handleCopyText(activeStageVideo.prompt || "", " Prompt"),
      },
      {
        id: "copy-link",
        label: "复制视频链接",
        icon: <Link2 size={13} />,
        disabled: !playableUrl,
        onClick: () => void handleCopyText(playableUrl, "视频链接"),
      },
    );

    if (playableUrl) {
      items.push({
        id: "open-tab",
        label: "新标签页打开",
        icon: <ExternalLink size={13} />,
        href: playableUrl,
        target: "_blank",
      });
    }

    items.push({
      id: "delete-version",
      label: activeStageChain.versionCount > 1 ? `删除当前版本 (v${activeStageVideo.revision || activeVersionIndex + 1})` : "删除视频",
      icon: <Trash2 size={13} />,
      danger: true,
      dividerBefore: true,
      disabled: deletingId === activeStageVideo.task_id,
      onClick: () => void handleDeleteSingleTask(activeStageVideo),
    });

    if (activeStageChain.versionCount > 1) {
      items.push({
        id: "delete-chain",
        label: `删除整条精修链 (${activeStageChain.versionCount} 版)`,
        icon: <Trash2 size={13} />,
        danger: true,
        disabled: deletingId === activeStageChain.chainKey,
        onClick: () => void handleDeleteChain(activeStageChain),
      });
    }

    return items;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    activeInProgressTask,
    activeCollectionEntry,
    activeStageVideo,
    activeStageChain,
    activePreviousVersion,
    activeVersionIndex,
    deletingId,
  ]);

  // 舞台「详情 ▾」技术元数据网格
  const stageDetailsMetadata: StudioMetadataEntry[] = useMemo(() => {
    if (!activeStageVideo || !activeStageChain) return [];
    const list: StudioMetadataEntry[] = [
      { label: "模型", value: activeStageVideo.model || "—", mono: true },
      { label: "供应商", value: activeStageVideo.provider || "—", mono: true },
      {
        label: "时长",
        value: `${Math.round(activeStageVideo.duration_sec || activeStageVideo.duration || 5)}s`,
        mono: true,
      },
      {
        label: "画幅",
        value:
          activeStageVideo.width && activeStageVideo.height
            ? `${activeStageVideo.width}×${activeStageVideo.height}`
            : activeStageVideo.resolution || activeStageVideo.aspect_ratio || "16:9",
        mono: true,
      },
      {
        label: "版本",
        value: `v${activeStageVideo.revision || activeVersionIndex + 1} / 共 ${activeStageChain.versionCount} 版`,
        mono: true,
      },
      {
        label: "任务 ID",
        value: activeStageVideo.task_id,
        mono: true,
      },
    ];
    if (activeStageVideo.parent_task_id) {
      list.push({
        label: "父任务",
        value: activeStageVideo.parent_task_id,
        mono: true,
      });
    }
    if (activeStageVideo.account_email) {
      list.push({
        label: "账号",
        value: activeStageVideo.account_email,
        mono: true,
        title: activeStageVideo.account_email,
      });
    }
    if (activeStageVideo.vid_id) {
      list.push({
        label: "VID 标识",
        value: activeStageVideo.vid_id,
        mono: true,
      });
    }
    if (activeStageVideo.upstream_session_id) {
      list.push({
        label: "Muse 会话",
        value: activeStageVideo.upstream_session_id,
        mono: true,
        title: activeStageVideo.upstream_session_id,
      });
    }
    if (activeStageVideo.muse_session_role) {
      list.push({
        label: "会话隔离",
        value: formatMuseSessionRoleLabel(activeStageVideo.muse_session_role) || activeStageVideo.muse_session_role,
      });
    }
    if (activeStageVideo.muse_workspace_dir) {
      list.push({
        label: "Workspace",
        value: activeStageVideo.muse_workspace_dir,
        mono: true,
        title: `sandbox://${activeStageVideo.muse_workspace_dir.replace(/^\/+/, "")}`,
      });
    }
    if (activeStageVideo.muse_binding_id) {
      list.push({
        label: "绑定 ID",
        value: activeStageVideo.muse_binding_id,
        mono: true,
      });
    }
    if (activeStageVideo.upstream_seq && activeStageVideo.upstream_seq > 0) {
      list.push({
        label: "消息序号",
        value: `#${activeStageVideo.upstream_seq}`,
        mono: true,
      });
    }
    if (activeStageVideo.upstream_asset_path) {
      list.push({
        label: "上游路径",
        value: activeStageVideo.upstream_asset_path,
        mono: true,
        title: activeStageVideo.upstream_asset_path,
      });
    }
    const bytes = activeStageVideo.file_size || activeStageVideo.expected_bytes || 0;
    if (bytes > 0) {
      list.push({
        label: "大小",
        value: `${(bytes / (1024 * 1024)).toFixed(1)} MB`,
        mono: true,
      });
    }
    list.push({
      label: "来源",
      value:
        VIDEO_SOURCE_LABELS[activeStageVideo.source || "video_studio"] ||
        activeStageVideo.source ||
        "视频工坊",
    });
    list.push({
      label: "存储",
      value: activeStageVideo.local_url
        ? "本地磁盘"
        : activeStageVideo.storage_url
          ? "对象存储"
          : "上游链接",
    });
    return list;
  }, [activeStageVideo, activeStageChain, activeVersionIndex]);

  // ─── 「全部作品 → 按时间」视图渲染 ────────────────────────────────
  const drawerFilteredChains = useMemo(() => {
    const q = drawerSearch.trim().toLowerCase();
    return allVideoChains.filter((chain) => {
      if (drawerSourceFilter !== "all" && chain.source !== drawerSourceFilter) return false;
      if (drawerProjectFilter !== "all") {
        if (drawerProjectFilter === "__unassigned__") {
          if (chain.projectId) return false;
        } else if (chain.projectId !== drawerProjectFilter) {
          return false;
        }
      }
      if (!q) return true;
      return (
        chain.prompt.toLowerCase().includes(q) ||
        chain.model.toLowerCase().includes(q) ||
        (chain.projectTitle || "").toLowerCase().includes(q) ||
        (chain.roleName || "").toLowerCase().includes(q) ||
        chain.chainKey.toLowerCase().includes(q)
      );
    });
  }, [allVideoChains, drawerSearch, drawerSourceFilter, drawerProjectFilter]);

  const renderAllWorksTimeView = () => {
    const visible = drawerFilteredChains.slice(0, drawerVisibleLimit);
    return (
      <div className="space-y-3">
        {/* Filters */}
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative flex-1 min-w-[160px]">
            <Search
              size={13}
              className="absolute left-2.5 top-1/2 -translate-y-1/2 z-text-muted pointer-events-none"
            />
            <input
              type="text"
              value={drawerSearch}
              onChange={(e) => {
                setDrawerSearch(e.target.value);
                setDrawerVisibleLimit(24);
              }}
              placeholder="搜索提示词、工程、角色或模型..."
              className="w-full pl-8 pr-3 py-1.5 rounded-lg p-input text-xs"
            />
          </div>
          <select
            value={drawerSourceFilter}
            onChange={(e) => {
              setDrawerSourceFilter(e.target.value);
              setDrawerVisibleLimit(24);
            }}
            className="px-2.5 py-1.5 rounded-lg p-input text-xs"
          >
            <option value="all">全部来源</option>
            <option value="video_studio">视频工坊</option>
            <option value="drama_studio">短剧画布</option>
            <option value="mcp">MCP 创作</option>
            <option value="crawler">网络采集</option>
          </select>
          <select
            value={drawerProjectFilter}
            onChange={(e) => {
              setDrawerProjectFilter(e.target.value);
              setDrawerVisibleLimit(24);
            }}
            className="px-2.5 py-1.5 rounded-lg p-input text-xs max-w-[160px]"
          >
            <option value="all">全部工程</option>
            <option value="__unassigned__">未归属工程</option>
            {projectOptions.map((p) => (
              <option key={p.id} value={p.id}>
                {p.title}
              </option>
            ))}
          </select>
        </div>

        {visible.length === 0 ? (
          <div className="p-card rounded-xl p-10 text-center z-text-muted space-y-1.5">
            <Film size={20} className="mx-auto opacity-50" />
            <div>暂无符合条件的视频作品</div>
          </div>
        ) : (
          <>
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
              {visible.map((chain) => {
                const cover = chain.coverUrl ? toThumbImageUrl(chain.coverUrl, 480) : "";
                return (
                  <button
                    key={chain.chainKey}
                    type="button"
                    onClick={() => {
                      focusVideoWorkOnStage({
                        workId: chain.latestTask.task_id,
                        chainKey: chain.chainKey,
                      });
                      setAllWorksDrawerOpen(false);
                    }}
                    className="p-card p-card-interactive rounded-xl overflow-hidden text-left cursor-pointer flex flex-col"
                  >
                    <div className="relative aspect-video z-muted overflow-hidden flex items-center justify-center">
                      {cover ? (
                        <img
                          src={cover}
                          alt={chain.prompt}
                          loading="lazy"
                          decoding="async"
                          className="w-full h-full object-cover"
                        />
                      ) : (
                        <div className="w-full h-full bg-gradient-to-br from-zinc-800/85 to-zinc-950/90 flex items-center justify-center text-zinc-300">
                          <Film size={20} className="opacity-70" />
                        </div>
                      )}
                      {chain.versionCount > 1 && (
                        <span className="absolute right-1.5 bottom-1.5 px-1.5 py-0.5 rounded bg-black/70 text-white text-[10px] font-mono-num font-medium">
                          v×{chain.versionCount}
                        </span>
                      )}
                      <span className="absolute left-1.5 bottom-1.5 px-1.5 py-0.5 rounded bg-black/65 text-white text-[10px] font-mono-num">
                        {Math.round(chain.duration)}s
                      </span>
                      {chain.source && chain.source !== "video_studio" && (
                        <span className="absolute left-1.5 top-1.5 px-1.5 py-0.5 rounded bg-indigo-600/85 text-white text-[9px] font-medium">
                          {VIDEO_SOURCE_LABELS[chain.source] || chain.source}
                        </span>
                      )}
                    </div>
                    <div className="p-2.5 space-y-1">
                      <div className="font-medium z-text line-clamp-2 leading-snug">
                        {chain.prompt || "（图生视频）"}
                      </div>
                      <div className="flex items-center justify-between gap-1 text-[10px] z-text-muted font-mono-num">
                        <span className="truncate">{chain.model}</span>
                        <span className="shrink-0">
                          {formatRelativeTime(chain.latestTimestamp)}
                        </span>
                      </div>
                      {chain.projectTitle && (
                        <div className="text-[10px] text-indigo-600 dark:text-indigo-400 truncate">
                          工程：{chain.projectTitle}
                          {chain.shotIndex ? ` · 镜头 #${chain.shotIndex}` : ""}
                        </div>
                      )}
                    </div>
                  </button>
                );
              })}
            </div>

            {visible.length < drawerFilteredChains.length && (
              <button
                type="button"
                onClick={() => setDrawerVisibleLimit((n) => n + 24)}
                className="w-full py-2 text-xs font-medium z-text-muted hover:z-text border z-border z-surface z-ghost-btn rounded-xl cursor-pointer transition-colors"
              >
                加载更多（还有 {drawerFilteredChains.length - visible.length} 条）
              </button>
            )}
          </>
        )}
      </div>
    );
  };

  const { availableModels: availableVideoModels, unavailableGroups: unavailableVideoGroups } = useMemo(
    () => partitionVideoModelGroups(modelsList),
    [modelsList],
  );
  const currentModelMeta = modelsList.find((m) => m.id === model);
  const readyMuseAccounts = museAccounts.filter(
    (a) => a.status === "active" || a.status === "standby",
  );
  const readyMuseCount = readyMuseAccounts.length;
  const filmstripKeyboardEnabled =
    !cameraDrawerOpen &&
    !failedDrawerOpen &&
    !allWorksDrawerOpen &&
    !assetPickerOpen &&
    !cloudKeyModalOpen &&
    !vaultPickerOpen &&
    !refineAnchorTask &&
    !freeMuseAccount &&
    !comparePair;

  const stageVideoAspectCss = useMemo(
    () =>
      resolveVideoAspectRatioCss(
        activeStageVideo,
        activeStageVideo && loadedVideoMeta?.taskId === activeStageVideo.task_id
          ? loadedVideoMeta
          : null,
      ),
    [activeStageVideo, loadedVideoMeta],
  );

  return (
    <div
      className={`flex-1 grid grid-cols-1 ${
        leftPanelCollapsed
          ? "md:grid-cols-1"
          : "md:grid-cols-[316px_1fr] lg:grid-cols-[340px_1fr] xl:grid-cols-[360px_1fr]"
      } min-h-0 h-full overflow-y-auto md:overflow-hidden`}
    >
      {/* ─── 左栏：视频创作参数台 ──────────────────────────────────────── */}
      <form
        onSubmit={handleSubmit}
        className={`z-surface border-b md:border-b-0 md:border-r z-border flex flex-col min-h-0 max-h-[46vh] md:max-h-none md:h-full overflow-hidden ${
          leftPanelCollapsed ? "md:hidden" : ""
        }`}
      >
        {/* 左栏紧凑头部 */}
        <div className="px-3.5 py-2.5 border-b z-border flex items-center justify-between gap-2 shrink-0">
          <div className="flex items-center gap-2 min-w-0">
            <div className="p-1.5 bg-indigo-500/10 rounded-lg text-indigo-600 dark:text-indigo-400 shrink-0">
              <Film className="w-4 h-4" />
            </div>
            <div className="min-w-0">
              <h2 className="text-xs font-semibold z-text flex items-center gap-1.5 truncate">
                <span>视频工坊</span>
                {currentModelMeta?.tag && (
                  <span className="text-[10px] font-normal px-1.5 py-0.25 rounded bg-indigo-500/10 text-indigo-600 dark:text-indigo-400 shrink-0">
                    {currentModelMeta.tag}
                  </span>
                )}
              </h2>
              <p className="text-[10px] z-text-muted truncate">
                纯云端推理 · 可点右侧 Key 配置凭据
              </p>
            </div>
          </div>
          <div className="flex items-center gap-1.5 shrink-0">
            <button
              type="button"
              onClick={() => void openAssetPicker("images")}
              className="inline-flex items-center gap-1 px-2 py-1 text-[11px] font-medium rounded-lg border z-border z-canvas z-ghost-btn cursor-pointer"
              title="从项目画廊、语音库或历史视频引用素材"
            >
              <FolderOpen className="w-3 h-3 text-indigo-500" />
              <span>素材库</span>
            </button>
            <button
              type="button"
              onClick={() => setCloudKeyModalOpen(true)}
              className="inline-flex items-center gap-1 px-2 py-1 text-[11px] font-medium rounded-lg bg-amber-500/10 text-amber-700 dark:text-amber-400 border border-amber-500/25 hover:bg-amber-500/20 transition-colors cursor-pointer"
              title="配置硅基流动 / 灵积 / 即梦 / Muse 云端凭据"
            >
              <KeyRound className="w-3 h-3" />
              <span>Key</span>
            </button>
          </div>
        </div>

        {/* 左栏滚动配置区 */}
        <div className="flex-1 overflow-y-auto p-3.5 space-y-3.5 min-h-0 text-xs">
          {/* 链式精修模式提示条 */}
          {refineParentTask && (
            <div className="rounded-xl border border-indigo-500/40 bg-indigo-500/8 px-2.5 py-2 flex items-center justify-between gap-2 text-[11px]">
              <div className="flex items-center gap-1.5 min-w-0">
                <GitBranch className="w-3.5 h-3.5 text-indigo-500 shrink-0" />
                <span className="truncate z-text">
                  精修链模式：基于 <strong>v{refineParentTask.revision || 1}</strong> 生成下一版本
                </span>
              </div>
              <button
                type="button"
                onClick={() => setRefineParentTask(null)}
                className="p-0.5 rounded hover:bg-indigo-500/15 z-text-muted hover:z-text cursor-pointer shrink-0"
                title="退出精修链模式"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            </div>
          )}

          {/* 模型选择 */}
          <div className="space-y-1.5">
            <label htmlFor="video-studio-model" className="text-xs font-medium z-text-sec">
              视频模型
            </label>
            <VideoModelSelect
              id="video-studio-model"
              value={model}
              models={modelsList}
              loading={modelsLoading}
              onValueChange={setModel}
            />
            {currentModelMeta?.description && (
              <p className="text-[11px] z-text-muted leading-snug">
                {currentModelMeta.description}
              </p>
            )}
            {!modelsLoading && availableVideoModels.length === 0 && (
              <div className="rounded-xl border border-amber-500/30 bg-amber-500/5 px-2.5 py-2 text-[11px] space-y-1.5">
                <div className="font-medium text-amber-700 dark:text-amber-400">
                  暂无可用视频渠道
                </div>
                <div className="z-text-muted leading-snug">
                  请先在号池控制台导入 Meta Muse / Gemini / 即梦账号，或点击上方 Key 配置硅基流动 / 百炼 API Key。
                </div>
                <button
                  type="button"
                  onClick={() => {
                    window.location.hash = "#/pools";
                  }}
                  className="inline-flex items-center gap-1 rounded-lg border border-amber-500/35 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300 hover:bg-amber-500/20 cursor-pointer"
                >
                  <KeyRound className="w-3 h-3" />
                  <span>前往号池配置</span>
                </button>
              </div>
            )}
            {unavailableVideoGroups.length > 0 && (
              <div className="rounded-xl border z-border bg-[var(--bg-input)] overflow-hidden">
                <button
                  type="button"
                  onClick={() => setShowUnavailableVideoChannels((v) => !v)}
                  className="w-full flex items-center justify-between gap-2 px-2.5 py-1.5 text-[11px] z-text-muted hover:z-text cursor-pointer"
                  aria-expanded={showUnavailableVideoChannels}
                >
                  <span>未配置 / 暂无额度渠道 ({unavailableVideoGroups.length})</span>
                  <span>{showUnavailableVideoChannels ? "收起" : "展开"}</span>
                </button>
                {showUnavailableVideoChannels && (
                  <div className="border-t z-border divide-y divide-[var(--hairline)]">
                    {unavailableVideoGroups.map((group) => (
                      <div
                        key={group.channel}
                        className="px-2.5 py-2 flex items-start justify-between gap-2 text-[11px]"
                      >
                        <div className="flex items-start gap-2 min-w-0">
                          <ChannelMark channel={group.channel} />
                          <div className="min-w-0">
                            <div className="font-medium z-text truncate">{group.label}</div>
                            <div className="text-[10px] z-text-muted leading-snug mt-0.5">
                              包含 {group.models.length} 个模型 · 尚未配置有效凭据或账号
                            </div>
                          </div>
                        </div>
                        <button
                          type="button"
                          onClick={() => {
                            window.location.hash = `#/pools?provider=${encodeURIComponent(group.channel)}`;
                          }}
                          className="shrink-0 rounded-md border z-border z-surface z-ghost-btn px-2 py-0.5 text-[10px] font-medium z-text-sec hover:z-text cursor-pointer"
                        >
                          去号池配置
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>

          {/* Prompt + 运镜抽屉入口 + AI 工具 */}
          <div className="space-y-1.5">
            <div className="flex flex-wrap items-center justify-between gap-1.5">
              <label htmlFor="video-studio-prompt" className="font-medium z-text-sec">
                Prompt
              </label>
              <div className="flex flex-wrap items-center gap-1">
                <button
                  type="button"
                  onClick={() => setCameraDrawerOpen(true)}
                  className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border text-[11px] font-medium cursor-pointer transition-colors ${
                    selectedCameraPreset
                      ? "p-badge-indigo"
                      : "border-indigo-500/35 bg-indigo-500/8 text-indigo-600 dark:text-indigo-400 hover:bg-indigo-500/15"
                  }`}
                  title="打开专业运镜风格库与演示视频预览"
                >
                  <Camera className="w-3 h-3" />
                  <span>运镜 🎥</span>
                </button>
                <button
                  type="button"
                  onClick={() => void handleEnhancePrompt("expand")}
                  disabled={!prompt.trim() || enhancingAction !== null}
                  title="将简短想法扩写为电影级视频提示词"
                  className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md border z-border z-ghost-btn text-[11px] z-text disabled:opacity-45 cursor-pointer"
                >
                  {enhancingAction === "expand" ? (
                    <Loader2 className="w-3 h-3 animate-spin text-indigo-500" />
                  ) : (
                    <Sparkles className="w-3 h-3 text-amber-500" />
                  )}
                  <span>{enhancingAction === "expand" ? "扩写中" : "扩写"}</span>
                </button>
                <button
                  type="button"
                  onClick={() => void handleEnhancePrompt("polish")}
                  disabled={!prompt.trim() || enhancingAction !== null}
                  title="升级运镜术语与光影时间轴质感"
                  className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md border z-border z-ghost-btn text-[11px] z-text disabled:opacity-45 cursor-pointer"
                >
                  {enhancingAction === "polish" ? (
                    <Loader2 className="w-3 h-3 animate-spin text-indigo-500" />
                  ) : (
                    <Wand2 className="w-3 h-3 text-purple-500" />
                  )}
                  <span>{enhancingAction === "polish" ? "润色中" : "润色"}</span>
                </button>
                <PromptChatAssistant
                  studio="视频工坊"
                  targetLabel="视频画面描述"
                  targetKey="video:prompt"
                  value={prompt}
                  onApply={setPrompt}
                  context={`视频模型：${model}；时长：${duration} 秒${selectedCameraPreset ? `；运镜：${selectedCameraPreset.nameZh} (${selectedCameraPreset.termEn})` : ""}`}
                />
                <button
                  type="button"
                  onClick={() => setVaultPickerOpen(true)}
                  className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md border z-border z-ghost-btn text-[11px] z-text cursor-pointer"
                  title="从统一资产库引用提示词、参考图或配音"
                >
                  <FolderHeart className="w-3 h-3 text-indigo-500" />
                  <span>资产库</span>
                </button>
                <QuickSaveAssetButton
                  label="收藏"
                  savedLabel="已存"
                  buildPayload={() => {
                    const p = prompt.trim();
                    if (!p) return null;
                    return {
                      type: "prompt",
                      sub_type: "video",
                      title: p.slice(0, 36),
                      content: p,
                      meta_json: JSON.stringify({
                        model,
                        duration,
                        image_url: imageUrl || undefined,
                        audio_url: audioUrl || undefined,
                        camera_style: selectedCameraPreset?.nameZh,
                      }),
                      source: "video_studio",
                    };
                  }}
                />
              </div>
            </div>

            <textarea
              id="video-studio-prompt"
              ref={promptTextareaRef}
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              onPaste={handlePasteImage}
              placeholder="描述画面主体、运镜轨迹与光影变化（支持 Ctrl+V 粘贴参考图）..."
              rows={4}
              className="w-full text-xs rounded-xl p-input p-2.5 resize-none leading-relaxed z-text"
            />

            {/* 已选运镜 Chip（ADR-0027 决策 2：选中后显示在 Prompt 下方，可点击清除） */}
            {selectedCameraPreset && (
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="inline-flex items-center gap-1.5 pl-2.5 pr-1.5 py-0.5 rounded-full border p-badge-indigo text-[11px] font-medium">
                  <button
                    type="button"
                    onClick={() => setCameraDrawerOpen(true)}
                    className="inline-flex items-center gap-1 cursor-pointer hover:underline"
                    title="点击打开运镜库切换或预览"
                  >
                    <span>🎥</span>
                    <span>{selectedCameraPreset.nameZh}</span>
                    <span className="opacity-70 font-mono text-[10px]">
                      {selectedCameraPreset.termEn}
                    </span>
                  </button>
                  <button
                    type="button"
                    onClick={() => setSelectedCameraId(null)}
                    className="p-0.5 rounded-full hover:bg-indigo-500/20 cursor-pointer"
                    aria-label="清除已选运镜"
                    title="清除已选运镜"
                  >
                    <X className="w-3 h-3" />
                  </button>
                </span>
              </div>
            )}

            {enhanceResult && (
              <div className="flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg z-muted border z-border text-[11px]">
                <div className="flex items-center gap-1.5 min-w-0">
                  <span className="px-1.5 py-0.5 rounded bg-indigo-500/10 text-indigo-600 dark:text-indigo-400 font-medium shrink-0">
                    {enhanceResult.source === "ai_pool"
                      ? "号池 AI"
                      : enhanceResult.source === "camera_preset"
                        ? "运镜示例"
                        : "智能结构化"}
                  </span>
                  <span className="z-text-muted truncate" title={enhanceResult.camera_move}>
                    {enhanceResult.camera_move}
                  </span>
                </div>
                <div className="flex items-center gap-1.5 shrink-0">
                  <button
                    type="button"
                    onClick={() =>
                      handleSwitchEnhanceLang(enhanceLang === "zh" ? "en" : "zh")
                    }
                    className="inline-flex items-center gap-1 px-2 py-0.5 rounded border z-border z-surface z-ghost-btn z-text cursor-pointer"
                  >
                    <Languages className="w-3 h-3 text-blue-500" />
                    {enhanceLang === "zh" ? "英文版" : "中文版"}
                  </button>
                  {previousPrompt !== null && (
                    <button
                      type="button"
                      onClick={handleUndoEnhance}
                      className="inline-flex items-center gap-1 px-2 py-0.5 rounded border z-border z-surface z-ghost-btn z-text-muted hover:z-text cursor-pointer"
                    >
                      <Undo2 className="w-3 h-3" />
                      撤销
                    </button>
                  )}
                </div>
              </div>
            )}
          </div>

          {/* 时长 */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between text-xs">
              <label className="font-medium z-text-sec">时长</label>
              <span className="font-mono-num font-semibold text-indigo-600 dark:text-indigo-400">
                {duration}s
              </span>
            </div>
            <div className="p-surface p-0.5 rounded-xl grid grid-cols-5 gap-1 text-xs">
              {[3, 5, 8, 10, 15].map((sec) => (
                <button
                  key={sec}
                  type="button"
                  onClick={() => setDuration(sec)}
                  className={`py-1.5 rounded-lg transition-all cursor-pointer font-mono-num ${
                    duration === sec
                      ? "p-seg-active font-semibold"
                      : "z-ghost-btn z-text-muted"
                  }`}
                >
                  {sec}s
                </button>
              ))}
            </div>
            <div className="flex items-center gap-2.5 pt-0.5">
              <input
                type="range"
                min={1}
                max={30}
                step={1}
                value={Math.min(30, Math.max(1, duration))}
                onChange={(e) => setDuration(Number(e.target.value) || 5)}
                className="flex-1 accent-indigo-500 cursor-pointer"
              />
              <div className="flex items-center gap-1 shrink-0">
                <input
                  type="number"
                  min={1}
                  max={60}
                  value={duration}
                  onChange={(e) => {
                    const val = parseInt(e.target.value, 10);
                    if (!Number.isNaN(val)) {
                      setDuration(Math.min(60, Math.max(1, val)));
                    }
                  }}
                  className="w-14 text-xs text-center rounded-lg p-input py-1 px-1.5 z-text font-mono-num"
                />
                <span className="text-[11px] z-text-muted">秒</span>
              </div>
            </div>
          </div>

          {/* 归属工程（可选，复用现有短剧工程，ADR-0027 决策 8） */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <label htmlFor="video-studio-project-select" className="font-medium z-text-sec">
                归属工程（可选）
              </label>
              {selectedProjectId && (
                <button
                  type="button"
                  onClick={() => handleOpenProjectInDrawer(selectedProjectId)}
                  className="text-[11px] text-indigo-600 dark:text-indigo-400 hover:underline cursor-pointer"
                >
                  查看合集
                </button>
              )}
            </div>
            <select
              id="video-studio-project-select"
              value={selectedProjectId}
              onChange={(e) => {
                setSelectedProjectId(e.target.value);
                if (!e.target.value) {
                  setSelectedRoleName("");
                  setSelectedShotIndex(0);
                }
              }}
              className="w-full px-2.5 py-2 rounded-xl p-input text-xs z-text"
            >
              <option value="">不归属工程</option>
              {projectOptions.map((proj) => (
                <option key={proj.id} value={proj.id}>
                  {proj.title}
                </option>
              ))}
            </select>
            {(selectedRoleName || selectedShotIndex > 0) && (
              <div className="flex items-center gap-1.5 flex-wrap">
                <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full border p-badge-indigo text-[10px] font-medium">
                  <span>
                    {selectedRoleName ? `角色：${selectedRoleName}` : ""}
                    {selectedRoleName && selectedShotIndex > 0 ? " · " : ""}
                    {selectedShotIndex > 0 ? `镜头 #${selectedShotIndex}` : ""}
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setSelectedRoleName("");
                      setSelectedShotIndex(0);
                    }}
                    className="hover:opacity-75 cursor-pointer"
                    aria-label="清除镜头与角色上下文"
                  >
                    <X size={10} />
                  </button>
                </span>
              </div>
            )}
          </div>

          {/* 起始参考图（图生视频 + 自动记录 derived_from 血缘） */}
          <div className="space-y-1.5" onPaste={handlePasteImage}>
            <div className="flex items-center justify-between text-xs gap-1">
              <label className="font-medium z-text-sec flex items-center gap-1">
                <ImageIcon className="w-3.5 h-3.5 z-text-muted" />
                <span>起始参考图</span>
              </label>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() => void openAssetPicker("images")}
                  className="inline-flex items-center gap-1 text-[11px] text-indigo-600 dark:text-indigo-400 hover:underline cursor-pointer"
                >
                  <FolderOpen className="w-3 h-3" />
                  画廊
                </button>
                <button
                  type="button"
                  onClick={() => fileInputRef.current?.click()}
                  className="inline-flex items-center gap-1 text-[11px] z-text-sec hover:z-text hover:underline cursor-pointer"
                >
                  <Upload className="w-3 h-3" />
                  本地
                </button>
              </div>
              <input
                ref={fileInputRef}
                type="file"
                accept="image/*"
                className="hidden"
                onChange={(e) => {
                  const file = e.target.files?.[0];
                  if (file) readImageFileToDataURL(file);
                  e.target.value = "";
                }}
              />
            </div>
            <input
              type="text"
              value={imageUrl.startsWith("data:") ? "" : imageUrl}
              onChange={(e) => {
                setImageUrl(e.target.value);
                setDerivedImageRef("");
              }}
              onPaste={handlePasteImage}
              placeholder={
                imageUrl.startsWith("data:")
                  ? "已加载剪贴板/本地参考图（可继续粘贴替换）"
                  : "Ctrl+V 粘贴首帧截图，或输入图片 URL"
              }
              className="w-full text-xs rounded-xl p-input px-2.5 py-2 z-text"
            />
            {imageUrl.trim() && (
              <div className="rounded-xl border z-border z-canvas/60 p-2 flex items-center gap-2.5">
                <img
                  src={toThumbImageUrl(imageUrl, 320)}
                  alt="参考图预览"
                  className="w-12 h-12 object-cover rounded-lg border z-border shrink-0 bg-black/10"
                />
                <div className="flex-1 min-w-0 text-[11px] z-text-muted">
                  <p className="font-medium z-text truncate">
                    {imageUrl.startsWith("data:") ? "剪贴板 / 本地首帧参考图" : imageUrl}
                  </p>
                  <p className="truncate text-[10px]">
                    {derivedImageRef
                      ? `已关联来源血缘：${derivedImageRef}`
                      : "提交时作为图生视频首帧参考"}
                  </p>
                </div>
                <button
                  type="button"
                  onClick={() => {
                    setImageUrl("");
                    setDerivedImageRef("");
                  }}
                  title="移除参考图"
                  className="p-1 rounded-lg hover:bg-black/5 dark:hover:bg-white/10 z-text-muted cursor-pointer"
                >
                  <X className="w-3.5 h-3.5" />
                </button>
              </div>
            )}
          </div>

          {/* 音频 URL (MuseTalk 口型驱动) */}
          {(model.includes("talk") || model.includes("muse")) && (
            <div className="space-y-1.5">
              <div className="flex items-center justify-between text-xs">
                <label className="font-medium z-text-sec flex items-center gap-1">
                  <AudioWaveform className="w-3.5 h-3.5 text-purple-500" />
                  <span>配音音频 (口型驱动)</span>
                </label>
                <button
                  type="button"
                  onClick={() => void openAssetPicker("audio")}
                  className="inline-flex items-center gap-1 text-[11px] text-indigo-600 dark:text-indigo-400 hover:underline cursor-pointer"
                >
                  <FolderOpen className="w-3 h-3" />
                  语音库
                </button>
              </div>
              <input
                type="text"
                value={audioUrl}
                onChange={(e) => {
                  setAudioUrl(e.target.value);
                  setDerivedAudioRef("");
                }}
                placeholder="https://.../speech_line.mp3"
                className="w-full text-xs rounded-xl p-input px-2.5 py-2 z-text"
              />
              {derivedAudioRef && audioUrl && (
                <p className="text-[10px] z-text-muted">
                  已关联语音来源血缘：{derivedAudioRef}
                </p>
              )}
            </div>
          )}

          {/* ADR-0028: Meta Muse 轻量会话隔离与 Workspace 引用透传 */}
          {isMuseModelSelected && (
            <div className="rounded-xl border border-violet-500/30 bg-violet-500/5 p-2.5 space-y-2 text-[11px]">
              <div className="flex items-center justify-between gap-2">
                <span className="font-medium text-violet-700 dark:text-violet-300 inline-flex items-center gap-1">
                  <GitBranch className="w-3 h-3" />
                  <span>Muse 隔离域</span>
                </span>
                <select
                  value={museSessionMode}
                  onChange={(e) =>
                    setMuseSessionMode(e.target.value as "auto" | "sidechat" | "master")
                  }
                  className="px-1.5 py-0.5 rounded-md border z-border bg-transparent text-[10px] z-text focus:outline-none"
                  title="默认自动编排：按工程/批次建立轻主聊与独立旁聊"
                >
                  <option value="auto">自动隔离（推荐）</option>
                  <option value="sidechat">强制独立旁聊</option>
                  <option value="master">使用轻主聊</option>
                </select>
              </div>
              <div
                className="text-[10px] z-text-muted font-mono truncate"
                title={
                  previewMuseSubmitScope
                    ? `${previewMuseSubmitScope.scopeKey} -> ${previewMuseSubmitScope.sandboxDir}`
                    : "提交时按新批次自动分配 studio:batch:{batch_id}"
                }
              >
                {previewMuseSubmitScope
                  ? `${previewMuseSubmitScope.scopeKey}`
                  : "自动按本次批次隔离 (studio:batch:*)"}
              </div>
              <input
                type="text"
                value={museWorkspaceRefsInput}
                onChange={(e) => setMuseWorkspaceRefsInput(e.target.value)}
                placeholder="可选 Workspace 引用（sandbox://workspace/... 或 vault:id，逗号分隔）"
                className="w-full text-[10px] font-mono rounded-lg p-input px-2 py-1.5 z-text"
              />
            </div>
          )}
        </div>

        {/* 左栏底部固定提交按钮 */}
        <div className="p-3 border-t z-border z-surface shrink-0">
          <button
            type="submit"
            disabled={submitting || (!prompt.trim() && !imageUrl.trim())}
            className="w-full py-2.5 px-4 rounded-xl z-primary-btn font-semibold text-xs flex items-center justify-center gap-2 cursor-pointer"
          >
            {submitting ? (
              <>
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
                <span>正在提交任务...</span>
              </>
            ) : (
              <>
                <Film className="w-3.5 h-3.5" />
                <span>{refineParentTask ? "提交精修新版本" : "提交视频任务"}</span>
              </>
            )}
          </button>
        </div>
      </form>

      {/* ─── 右栏：纯净创作视图（顶部状态条 + 舞台 + 横向胶片条） ──────── */}
      <div className="relative flex-1 flex flex-col min-h-[520px] md:min-h-0 min-w-0 h-full overflow-hidden studio-grid-bg p-2 sm:p-3 gap-2">
        {/* 顶部状态胶囊栏 */}
        <div className="flex flex-wrap items-center justify-between gap-2 shrink-0 text-xs">
          <div className="flex flex-wrap items-center gap-2 min-w-0">
            <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full border z-border z-surface text-[11px] font-medium z-text">
              <span
                className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                  availableVideoModels.length > 0 ? "bg-emerald-500" : "bg-amber-500"
                }`}
              />
              <span>
                {modelsLoading
                  ? "正在检测视频模型..."
                  : availableVideoModels.length > 0
                    ? `${availableVideoModels.length} 个视频模型就绪`
                    : "暂无可用视频模型 · 请配置凭据"}
              </span>
            </span>

            {readyMuseCount > 0 && (
              <button
                type="button"
                onClick={() => setFreeMuseAccount(readyMuseAccounts[0])}
                className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full border border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-400 hover:bg-blue-500/15 text-[11px] font-medium cursor-pointer transition-colors"
                title="打开 Muse Chat 自由会话模式进行多轮对话与视频创作"
              >
                <MessageSquare size={11} />
                <span className="font-mono-num">{readyMuseCount} 个 Muse 账号</span>
              </button>
            )}

            {inProgressTasks.length > 0 && (
              <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full border p-badge-indigo text-[11px] font-medium font-mono-num">
                <Loader2 size={11} className="animate-spin" />
                <span>{inProgressTasks.length} 个进行中</span>
              </span>
            )}
          </div>

          <div className="flex items-center gap-2 shrink-0">
            {failedTasks.length > 0 && (
              <button
                type="button"
                onClick={() => setFailedDrawerOpen(true)}
                className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full border border-red-500/40 bg-red-500/10 text-red-600 dark:text-red-400 hover:bg-red-500/15 text-[11px] font-medium cursor-pointer transition-colors"
                title="查看并处理失败的视频任务（救援、重试或清理）"
              >
                <AlertTriangle size={12} />
                <span className="font-mono-num">失败 {failedTasks.length}</span>
              </button>
            )}

            <button
              type="button"
              onClick={() => setLeftPanelCollapsed((prev) => !prev)}
              className={`hidden md:inline-flex items-center gap-1 px-2.5 py-1 rounded-full border text-[11px] cursor-pointer transition-colors ${
                leftPanelCollapsed
                  ? "p-badge-indigo font-medium"
                  : "z-border z-surface z-ghost-btn z-text-muted"
              }`}
              title={
                leftPanelCollapsed
                  ? "恢复左侧参数配置栏"
                  : "收起左侧参数配置栏，扩大视频舞台显示面积"
              }
            >
              {leftPanelCollapsed ? <PanelLeftOpen size={11} /> : <PanelLeftClose size={11} />}
              <span>{leftPanelCollapsed ? "展开参数栏" : "扩大舞台"}</span>
            </button>

            <button
              type="button"
              onClick={() => {
                void loadTasks();
                void loadModels();
              }}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full border z-border z-surface z-ghost-btn text-[11px] z-text-muted cursor-pointer"
              title="刷新视频任务列表"
            >
              <RefreshCw size={11} />
              <span>刷新</span>
            </button>
          </div>
        </div>

        {/* 错误提示横幅 */}
        {errorMsg && (
          <div className="shrink-0 px-3 py-2 rounded-xl border border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400 text-xs flex items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 min-w-0">
              <AlertCircle size={14} className="shrink-0" />
              <span className="truncate">{errorMsg}</span>
            </div>
            <button
              type="button"
              onClick={() => setErrorMsg(null)}
              className="shrink-0 text-[11px] hover:underline cursor-pointer"
            >
              关闭
            </button>
          </div>
        )}

        {/* 非抢占完成/通知悬浮 Toast */}
        {toast && (
          <div
            role="status"
            className={`absolute right-4 top-13 z-30 max-w-sm rounded-xl px-3.5 py-2.5 shadow-xl border flex items-center gap-2.5 text-xs ${
              toast.kind === "error"
                ? "bg-red-950/95 text-red-100 border-red-500/40"
                : "bg-zinc-900/95 dark:bg-zinc-100/95 text-white dark:text-zinc-900 border-white/15 dark:border-black/10"
            }`}
          >
            {toast.kind === "success" ? (
              <CheckCircle2 size={14} className="text-emerald-400 dark:text-emerald-600 shrink-0" />
            ) : toast.kind === "error" ? (
              <AlertTriangle size={14} className="text-red-400 shrink-0" />
            ) : (
              <Sparkles size={14} className="text-indigo-400 dark:text-indigo-600 shrink-0" />
            )}
            <span className="flex-1 min-w-0 truncate">{toast.text}</span>
            {toast.actionLabel && toast.onAction && (
              <button
                type="button"
                onClick={toast.onAction}
                className="shrink-0 font-semibold text-indigo-300 dark:text-indigo-600 hover:underline cursor-pointer"
              >
                {toast.actionLabel}
              </button>
            )}
            <button
              type="button"
              onClick={() => setToast(null)}
              className="shrink-0 opacity-70 hover:opacity-100 cursor-pointer"
              aria-label="关闭通知"
            >
              <X size={12} />
            </button>
          </div>
        )}

        {/* ─── 主舞台 (StudioStage) ─────────────────────────────────── */}
        <StudioStage
          prompt={stageHeaderPrompt}
          metaSummary={stageHeaderMeta}
          headerPrefix={
            activeCollectionEntry ? (
              <span className="px-2 py-0.5 rounded-full border p-badge-indigo text-[10px] font-semibold">
                合集
              </span>
            ) : activeInProgressTask ? (
              <div className="flex items-center gap-1">
                <span className="px-2 py-0.5 rounded-full border p-badge-indigo text-[10px] font-semibold">
                  {activeInProgressTask.status === "PENDING" ? "排队中" : "渲染中"}
                </span>
                {isMuseVideoTask(activeInProgressTask) && (
                  <span className="px-2 py-0.5 rounded-full border border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-400 text-[10px] font-semibold">
                    Muse
                  </span>
                )}
              </div>
            ) : activeStageChain ? (
              <div className="flex items-center gap-1">
                {activeStageVideo && isMuseVideoTask(activeStageVideo) && (
                  <span className="px-2 py-0.5 rounded-full border border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-400 text-[10px] font-semibold">
                    Muse
                  </span>
                )}
                {activeStageVideo?.muse_session_role && (
                  <span
                    className={`px-2 py-0.5 rounded-full border text-[10px] font-medium ${
                      activeStageVideo.muse_session_role === "sidechat"
                        ? "border-violet-500/35 bg-violet-500/10 text-violet-700 dark:text-violet-300"
                        : "border-zinc-500/30 bg-zinc-500/10 z-text-sec"
                    }`}
                    title={
                      activeStageVideo.muse_workspace_dir
                        ? `Workspace: sandbox://${activeStageVideo.muse_workspace_dir.replace(/^\/+/, "")}`
                        : "Muse 隔离会话"
                    }
                  >
                    {formatMuseSessionRoleLabel(activeStageVideo.muse_session_role)}
                  </span>
                )}
                {activeStageChain.versions.map((ver, idx) => {
                  const isCurrent = idx === activeVersionIndex;
                  const label = `v${ver.revision || idx + 1}`;
                  return (
                    <button
                      key={ver.task_id}
                      type="button"
                      onClick={() =>
                        setSelectedVersionByChain((prev) => ({
                          ...prev,
                          [activeStageChain.chainKey]: idx,
                        }))
                      }
                      className={`px-2 py-0.5 rounded-md border text-[11px] font-mono-num cursor-pointer transition-colors ${
                        isCurrent
                          ? "p-badge-indigo font-semibold"
                          : "z-border z-surface z-text-muted z-ghost-btn"
                      }`}
                      title={`切换至版本 ${label}（${ver.task_id}）`}
                    >
                      {label}
                    </button>
                  );
                })}
                {pinnedChain && pinnedChain.source !== "video_studio" && (
                  <span className="px-2 py-0.5 rounded-full border z-border z-canvas text-[10px] z-text-muted ml-0.5">
                    {VIDEO_SOURCE_LABELS[pinnedChain.source] || pinnedChain.source}
                  </span>
                )}
              </div>
            ) : undefined
          }
          headerRightExtra={
            !activeInProgressTask &&
            !activeCollectionEntry &&
            activeStageVideo &&
            activePreviousVersion ? (
              <button
                type="button"
                onClick={() =>
                  setComparePair({ prev: activePreviousVersion, curr: activeStageVideo })
                }
                className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border z-border z-surface z-ghost-btn text-[11px] font-medium z-text-sec hover:z-text cursor-pointer"
                title={`对比上一版 v${activePreviousVersion.revision || Math.max(1, activeVersionIndex)}`}
              >
                <GitBranch size={11} />
                <span>
                  对比 v{activePreviousVersion.revision || Math.max(1, activeVersionIndex)}
                </span>
              </button>
            ) : undefined
          }
          isGenerating={Boolean(activeInProgressTask)}
          generatingAspectRatio={resolveVideoAspectRatioCss(activeInProgressTask)}
          generatingProgress={activeInProgressTask?.progress ?? 10}
          generatingStatusText={
            activeInProgressTask
              ? `${activeInProgressTask.status === "PENDING" ? "排队中" : "AI 渲染合成中"} · ${Math.round(activeInProgressTask.progress || 0)}% · 预计还需 ~${estimateRemainingSec(activeInProgressTask)}s`
              : undefined
          }
          stretchBody={Boolean(activeCollectionEntry)}
          viewportClassName={activeCollectionEntry ? "p-3" : "p-2 sm:p-2.5"}
          emptyState={
            !activeInProgressTask && !activeCollectionEntry && !activeStageVideo ? (
              <div className="flex flex-col items-center justify-center p-6 text-center gap-3 max-w-md text-xs">
                <div className="w-12 h-12 rounded-2xl z-muted border z-border flex items-center justify-center z-text-muted">
                  <Film size={22} />
                </div>
                <div className="text-sm font-semibold z-text">视频工坊舞台准备就绪</div>
                <div className="z-text-muted leading-relaxed">
                  在左侧输入画面描述或粘贴首帧参考图提交任务；精修版本将自动归组到同一条链，失败任务集中收纳至右上角，创作焦点始终保持清晰。
                </div>
                <button
                  type="button"
                  onClick={() => setCameraDrawerOpen(true)}
                  className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-xl p-seg-active font-medium cursor-pointer mt-1"
                >
                  <Camera size={13} />
                  <span>打开运镜风格库</span>
                </button>
              </div>
            ) : undefined
          }
          primaryActions={stagePrimaryActions}
          moreMenuItems={stageMoreItems}
          detailsOpen={
            detailsOpen &&
            Boolean(activeStageVideo) &&
            !activeCollectionEntry &&
            !activeInProgressTask
          }
          onToggleDetails={
            activeStageVideo && !activeCollectionEntry && !activeInProgressTask
              ? () => setDetailsOpen((prev) => !prev)
              : undefined
          }
          detailsContent={
            activeStageVideo && activeStageChain ? (
              <StudioDetailsLineage
                open={detailsOpen}
                metadata={stageDetailsMetadata}
                workKind="video"
                workId={activeStageVideo.task_id}
                currentLabel={`本视频 v${activeStageVideo.revision || activeVersionIndex + 1}`}
                currentThumbUrl={resolveVideoTaskCoverUrl(activeStageVideo) || undefined}
                fallbackProjectId={activeStageVideo.project_id || activeStageChain.projectId}
                fallbackProjectTitle={
                  activeStageVideo.project_title || activeStageChain.projectTitle
                }
                fallbackRoleName={activeStageVideo.role_name || activeStageChain.roleName}
                fallbackShotIndex={activeStageVideo.shot_index || activeStageChain.shotIndex}
                onOpenProject={(pid) => handleOpenProjectInDrawer(pid)}
                onSelectNode={handleOpenLineageOrDrawerNode}
              />
            ) : undefined
          }
        >
          {activeCollectionEntry ? (
            <div className="w-full space-y-2.5">
              {activeCollectionRows.map((row) => (
                <div
                  key={row.rowKey}
                  className="rounded-xl border z-border z-canvas/60 p-3 space-y-2"
                >
                  <div className="flex items-center justify-between gap-2 text-[11px] z-text-muted">
                    <span className="font-medium z-text-sec">{row.label}</span>
                    <span className="font-mono-num">本工坊 {row.chains.length} 条链</span>
                  </div>
                  <div className="flex items-center gap-2 overflow-x-auto pb-1">
                    {row.chains.map(({ chain, tagLabel }) => {
                      const cover = chain.coverUrl ? toThumbImageUrl(chain.coverUrl, 320) : "";
                      return (
                        <button
                          key={chain.chainKey}
                          type="button"
                          onClick={() =>
                            focusVideoWorkOnStage({
                              workId: chain.latestTask.task_id,
                              chainKey: chain.chainKey,
                            })
                          }
                          title={chain.prompt}
                          className="relative shrink-0 w-[128px] sm:w-[152px] aspect-video rounded-lg overflow-hidden border z-border hover:border-indigo-500 cursor-pointer group z-muted"
                        >
                          {cover ? (
                            <img
                              src={cover}
                              alt={chain.prompt}
                              loading="lazy"
                              decoding="async"
                              className="w-full h-full object-cover transition-transform duration-200 group-hover:scale-105"
                            />
                          ) : (
                            <div className="w-full h-full bg-gradient-to-br from-zinc-800/85 to-zinc-950/90 text-zinc-200 flex items-center justify-center">
                              <Film size={16} className="opacity-75" />
                            </div>
                          )}
                          <span className="absolute left-1 bottom-1 px-1 py-0.25 rounded bg-black/70 text-white text-[9px] font-mono-num leading-tight">
                            {tagLabel}
                          </span>
                          <span className="absolute right-1 bottom-1 px-1 py-0.25 rounded bg-black/65 text-white text-[9px] font-mono-num leading-tight">
                            {Math.round(chain.duration)}s
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              ))}
            </div>
          ) : activeStageVideo ? (
            <div className="w-full h-full min-h-[180px] sm:min-h-[240px] flex items-center justify-center">
              {resolveVideoTaskPlayableUrl(activeStageVideo) ? (
                <div
                  className="relative w-full h-full flex items-center justify-center rounded-xl bg-zinc-950 overflow-hidden shadow-sm border border-black/15 dark:border-white/10"
                  data-aspect-ratio={stageVideoAspectCss}
                >
                  <video
                    key={activeStageVideo.task_id}
                    src={resolveVideoTaskPlayableUrl(activeStageVideo)}
                    poster={resolveVideoTaskCoverUrl(activeStageVideo) || undefined}
                    controls
                    playsInline
                    preload="metadata"
                    onLoadedMetadata={(e) => {
                      const vw = e.currentTarget.videoWidth;
                      const vh = e.currentTarget.videoHeight;
                      if (vw > 0 && vh > 0) {
                        setLoadedVideoMeta({
                          taskId: activeStageVideo.task_id,
                          width: vw,
                          height: vh,
                        });
                      }
                    }}
                    className="w-full h-full object-contain outline-none"
                  />
                </div>
              ) : (
                <div className="w-full h-full min-h-[180px] rounded-xl border z-border z-muted flex flex-col items-center justify-center gap-2 text-xs z-text-muted">
                  <Film size={28} className="opacity-50" />
                  <span>当前视频暂无可播放地址</span>
                </div>
              )}
            </div>
          ) : null}
        </StudioStage>

        {/* ─── 底部横向胶片条 (StudioFilmstrip) ──────────────────────── */}
        <StudioFilmstrip
          title="最近作品 · 本工坊"
          tileAspect="video"
          batchCountLabel={
            studioVideoChains.length > 0
              ? `${Math.min(filmstripEntries.length, 30)} 项 · 共 ${studioVideoChains.length} 条链`
              : undefined
          }
          inProgressItems={filmstripInProgressItems}
          items={filmstripTiles}
          selectedId={filmstripSelectedId}
          onSelect={handleSelectFilmstripId}
          onOpenAllWorks={() => {
            setAllWorksView("time");
            setAllWorksProjectId(null);
            setAllWorksDrawerOpen(true);
          }}
          allWorksCount={allVideoChains.length}
          keyboardEnabled={filmstripKeyboardEnabled}
          emptyHint="生成的本工坊视频将按精修链出现在这里；点击右侧「全部作品 →」查看全量历史与按工程血缘合集"
        />
      </div>

      {/* ─── 左滑出抽屉：运镜风格库 (「运镜 🎥」) ─────────────────────── */}
      {cameraDrawerOpen && (
        <div
          className="fixed inset-0 z-40 bg-black/45 backdrop-blur-[1px] flex justify-start"
          onClick={() => setCameraDrawerOpen(false)}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label="运镜风格库"
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-[680px] h-full p-surface border-r z-border shadow-2xl flex flex-col overflow-hidden text-xs"
          >
            <div className="px-4 py-3 border-b z-border flex items-center justify-between gap-2 shrink-0">
              <div className="flex items-center gap-2 min-w-0">
                <Camera size={15} className="text-amber-500 shrink-0" />
                <h3 className="text-sm font-semibold z-text">运镜风格库</h3>
                <span className="font-mono-num text-[11px] z-text-muted">
                  ({VIDEO_CAMERA_PRESETS.length})
                </span>
              </div>
              <div className="flex items-center gap-2">
                {selectedCameraPreset && (
                  <button
                    type="button"
                    onClick={() => setSelectedCameraId(null)}
                    className="inline-flex items-center gap-1 text-[11px] px-2 py-0.5 rounded-full border p-badge-indigo hover:opacity-85 cursor-pointer"
                  >
                    已选：{selectedCameraPreset.nameZh}
                    <X className="w-3 h-3" />
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => setCameraDrawerOpen(false)}
                  className="p-1.5 rounded-lg border z-border z-canvas z-ghost-btn cursor-pointer"
                  aria-label="关闭运镜风格库"
                >
                  <X size={14} />
                </button>
              </div>
            </div>

            <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-3">
              {/* 分类筛选 */}
              <div className="flex flex-wrap items-center gap-1.5">
                {VIDEO_CAMERA_CATEGORIES.map((cat) => {
                  const active = cameraCategory === cat;
                  return (
                    <button
                      key={cat}
                      type="button"
                      onClick={() => setCameraCategory(cat)}
                      className={`text-[11px] px-2.5 py-1 rounded-full border transition-all cursor-pointer ${
                        active
                          ? "p-chip-active font-medium"
                          : "z-border z-canvas z-ghost-btn z-text-muted"
                      }`}
                    >
                      {cat}
                    </button>
                  );
                })}
              </div>

              {/* 实时动画 / Muse 实拍演示预览 */}
              <CameraMotionPreview
                preset={previewCameraPreset}
                museVideoUrl={musePreviewUrls[previewCameraPreset.id]}
                museGenerating={Boolean(museGeneratingMap[previewCameraPreset.id])}
                museProgress={museProgressMap[previewCameraPreset.id] || 0}
                museError={museErrorMap[previewCameraPreset.id] || null}
                canManageDemo={isAdmin}
                onGenerateMusePreview={handleGenerateMusePreview}
                onRegenerateMusePreview={handleRegenerateMusePreview}
                onPickVideoForPreview={handlePickVideoForPreview}
                onClearMusePreview={handleClearMusePreview}
                onAppendClause={handleAppendCameraClause}
                onApplyExample={handleApplyCameraExample}
              />

              {/* 运镜卡片网格 */}
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2">
                {filteredCameraPresets.map((preset) => {
                  const isSelected = selectedCameraId === preset.id;
                  return (
                    <div
                      key={preset.id}
                      onMouseEnter={() => setHoveredCameraId(preset.id)}
                      onMouseLeave={() => setHoveredCameraId(null)}
                      onClick={() =>
                        setSelectedCameraId((prev) => (prev === preset.id ? null : preset.id))
                      }
                      className={`group cursor-pointer rounded-xl border p-2.5 transition-all flex flex-col justify-between gap-2 ${
                        isSelected ? "p-card-selected" : "p-card p-card-interactive"
                      }`}
                    >
                      <div className="space-y-0.5">
                        <div className="flex items-center justify-between gap-1">
                          <span className="text-xs font-semibold z-text truncate flex items-center gap-1.5">
                            <span
                              className={
                                isSelected
                                  ? "status-dot-indigo"
                                  : "w-1.5 h-1.5 rounded-full border z-border shrink-0 opacity-60"
                              }
                            />
                            <span className="truncate">
                              {musePreviewUrls[preset.id] ? "🎬 " : ""}
                              {preset.nameZh}
                            </span>
                          </span>
                          <span
                            className={`text-[10px] px-1.5 py-0.5 rounded shrink-0 ${
                              isSelected ? "border p-badge-indigo" : "z-muted z-text-muted"
                            }`}
                          >
                            {isSelected ? "已选" : preset.category}
                          </span>
                        </div>
                        <div className="text-[10px] font-mono text-indigo-600 dark:text-indigo-400 truncate">
                          {preset.termEn}
                        </div>
                        <p className="text-[11px] z-text-muted line-clamp-2 leading-snug">
                          {preset.effectDesc}
                        </p>
                      </div>
                      <div className="flex items-center gap-1.5 pt-1.5 border-t z-border">
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            handleAppendCameraClause(preset);
                          }}
                          className="flex-1 inline-flex items-center justify-center gap-0.5 text-[10px] py-1 px-1.5 rounded border z-border z-ghost-btn z-text cursor-pointer"
                          title="选中此运镜并将运镜词追加到提示词末尾"
                        >
                          <Plus className="w-2.5 h-2.5" />
                          追加运镜
                        </button>
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            handleApplyCameraExample(preset);
                          }}
                          className="flex-1 inline-flex items-center justify-center gap-0.5 text-[10px] py-1 px-1.5 rounded bg-indigo-500/12 text-indigo-600 dark:text-indigo-400 hover:bg-indigo-500/20 font-medium cursor-pointer"
                          title="填入完整导演级双语示例并匹配推荐模型"
                        >
                          套用示例
                        </button>
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>
          </div>
        </div>
      )}

      {/* ─── 右滑出抽屉：失败任务 (「⚠ 失败 N」) ──────────────────────── */}
      {failedDrawerOpen && (
        <div
          className="fixed inset-0 z-40 bg-black/45 backdrop-blur-[1px] flex justify-end"
          onClick={() => setFailedDrawerOpen(false)}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label="失败任务"
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-[540px] h-full p-surface border-l z-border shadow-2xl flex flex-col overflow-hidden text-xs"
          >
            <div className="px-4 py-3 border-b z-border flex items-center justify-between gap-2 shrink-0">
              <div className="flex items-center gap-2 min-w-0">
                <AlertTriangle size={15} className="text-red-500 shrink-0" />
                <h3 className="text-sm font-semibold z-text">
                  失败任务 ({failedTasks.length})
                </h3>
              </div>
              <button
                type="button"
                onClick={() => setFailedDrawerOpen(false)}
                className="p-1.5 rounded-lg border z-border z-canvas z-ghost-btn cursor-pointer"
                aria-label="关闭失败任务抽屉"
              >
                <X size={14} />
              </button>
            </div>

            {failedTasks.length > 0 && (
              <div className="px-4 py-2.5 border-b z-border flex flex-wrap items-center gap-2 shrink-0">
                <button
                  type="button"
                  disabled={retryingAllFailed}
                  onClick={() => void handleRetryAllFailed()}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg p-seg-active font-medium cursor-pointer disabled:opacity-50"
                >
                  <RotateCcw size={12} className={retryingAllFailed ? "animate-spin" : ""} />
                  <span>{retryingAllFailed ? "批量重试中..." : "全部重试"}</span>
                </button>
                <button
                  type="button"
                  disabled={clearingFailed}
                  onClick={() => void handleClearAllFailed()}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-red-500/35 bg-red-500/10 text-red-600 dark:text-red-400 hover:bg-red-500/15 font-medium cursor-pointer disabled:opacity-50"
                >
                  <Trash2 size={12} />
                  <span>{clearingFailed ? "清理中..." : "清理全部失败"}</span>
                </button>
                <span className="ml-auto text-[11px] z-text-muted">
                  失败任务不占用胶片条
                </span>
              </div>
            )}

            <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-2.5">
              {failedTasks.length === 0 ? (
                <div className="p-card rounded-xl p-10 text-center z-text-muted space-y-1.5">
                  <CheckCircle2 size={20} className="mx-auto text-emerald-500 opacity-75" />
                  <div className="font-medium z-text">暂无失败任务</div>
                  <div>所有视频渲染记录均处于正常状态。</div>
                </div>
              ) : (
                failedTasks.map((t) => {
                  const cover = resolveVideoTaskCoverUrl(t);
                  const isMuse = isMuseVideoTask(t);
                  const ts = Date.parse(t.created_at || "");
                  return (
                    <div
                      key={t.task_id}
                      className="p-card rounded-xl p-3 flex flex-col gap-2.5"
                    >
                      <div className="flex items-start gap-2.5">
                        <div className="w-[72px] h-[42px] rounded-lg overflow-hidden z-muted border z-border shrink-0 flex items-center justify-center opacity-70">
                          {cover ? (
                            <img
                              src={toThumbImageUrl(cover, 320)}
                              alt=""
                              className="w-full h-full object-cover"
                            />
                          ) : (
                            <Film size={15} className="z-text-muted" />
                          )}
                        </div>
                        <div className="flex-1 min-w-0 space-y-1">
                          <div className="font-medium z-text line-clamp-2 leading-snug">
                            {t.prompt || "（基于参考图生成）"}
                          </div>
                          <div className="text-[11px] text-red-600 dark:text-red-400 font-mono break-all leading-snug">
                            {t.error_msg || "上游接口响应异常"}
                          </div>
                          <div className="flex flex-wrap items-center gap-2 text-[10px] z-text-muted font-mono-num">
                            <span>{t.model}</span>
                            <span>{t.duration}s</span>
                            {Number.isFinite(ts) && <span>{formatRelativeTime(ts)}</span>}
                            {t.vid_id && (
                              <span className="px-1.5 py-0.25 rounded bg-blue-500/10 text-blue-600 dark:text-blue-400">
                                {t.vid_id}
                              </span>
                            )}
                            {t.account_email && (
                              <span className="truncate max-w-[180px]" title={t.account_email}>
                                账号：{t.account_email}
                              </span>
                            )}
                            {t.project_title && (
                              <span className="text-indigo-500">工程：{t.project_title}</span>
                            )}
                          </div>
                        </div>
                      </div>

                      <div className="flex flex-wrap items-center justify-end gap-1.5 pt-2 border-t z-border">
                        {isMuse &&
                          (t.upstream_session_id ||
                            t.upstream_asset_path ||
                            t.upstream_asset_url ||
                            t.video_url ||
                            t.vid_id) && (
                            <button
                              type="button"
                              onClick={() => {
                                openMuseRefineModal(t);
                                setFailedDrawerOpen(false);
                              }}
                              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-blue-500/35 bg-blue-500/10 text-blue-600 dark:text-blue-400 hover:bg-blue-500/20 text-[11px] font-medium cursor-pointer"
                              title="打开 Muse 会话查看生成实况或人工介入继续微调"
                            >
                              <MessageSquare size={11} />
                              <span>打开 Muse 对话</span>
                            </button>
                          )}
                        {isMuse && (
                          <button
                            type="button"
                            disabled={rescuingId === t.task_id}
                            onClick={() => void handleRescueTask(t)}
                            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-amber-500/35 bg-amber-500/10 text-amber-700 dark:text-amber-400 hover:bg-amber-500/20 text-[11px] font-medium cursor-pointer disabled:opacity-50"
                            title="按账号与 VID 从 Muse 会话抢救拉取已出片视频"
                          >
                            <RefreshCw
                              size={11}
                              className={rescuingId === t.task_id ? "animate-spin" : ""}
                            />
                            <span>救援</span>
                          </button>
                        )}
                        <button
                          type="button"
                          disabled={retryingId === t.task_id}
                          onClick={() => void handleRetryFailedTask(t, true)}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border z-border z-surface z-ghost-btn text-[11px] font-medium z-text cursor-pointer disabled:opacity-50"
                        >
                          <RotateCcw
                            size={11}
                            className={retryingId === t.task_id ? "animate-spin" : ""}
                          />
                          <span>重试</span>
                        </button>
                        <button
                          type="button"
                          onClick={() => {
                            handleReuseVideoTask(t);
                            setFailedDrawerOpen(false);
                          }}
                          className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border z-border z-surface z-ghost-btn text-[11px] z-text-muted hover:z-text cursor-pointer"
                          title="将参数回填到左栏手动修改"
                        >
                          <Repeat2 size={11} />
                          <span>复用</span>
                        </button>
                        <button
                          type="button"
                          disabled={deletingId === t.task_id}
                          onClick={() => void handleDeleteSingleTask(t)}
                          className="inline-flex items-center gap-1 px-2 py-1 rounded-lg border z-border z-surface hover:bg-red-500/10 text-[11px] text-red-600 dark:text-red-400 cursor-pointer disabled:opacity-50"
                          title="删除此失败记录"
                        >
                          <Trash2 size={11} />
                          <span>删除</span>
                        </button>
                      </div>
                    </div>
                  );
                })
              )}
            </div>
          </div>
        </div>
      )}

      {/* ─── 右滑出抽屉：全部作品 & 跨媒体按工程血缘合集 ───────────────── */}
      <StudioAllWorksDrawer
        open={allWorksDrawerOpen}
        onClose={() => setAllWorksDrawerOpen(false)}
        title="全部作品"
        viewMode={allWorksView}
        onViewModeChange={setAllWorksView}
        selectedProjectId={allWorksProjectId}
        onSelectedProjectIdChange={setAllWorksProjectId}
        renderTimeView={renderAllWorksTimeView}
        onOpenWorkInStudio={handleOpenLineageOrDrawerNode}
        onOpenMuseRefine={(node) => {
          const matched = tasks.find((t) => t.task_id === node.id);
          const fallbackTask: VideoTask = matched || {
            task_id: node.id,
            provider: node.provider || "meta_muse",
            model: node.model || "muse-video",
            prompt: node.prompt || node.title || "",
            duration: node.duration || 5,
            status: "SUCCEEDED",
            progress: 100,
            video_url: node.url,
            local_url: node.url,
            project_id: node.project_id,
            project_title: node.project_title,
            role_name: node.role_name,
            shot_index: node.shot_index,
            source: node.source,
            root_task_id: node.root_task_id,
            parent_task_id: node.parent_task_id,
            revision: node.revision,
            created_at: node.created_at,
          };
          setAllWorksDrawerOpen(false);
          openMuseRefineModal(fallbackTask);
        }}
      />

      {/* ─── 本项目素材库选择弹窗（图片 / 语音 / 视频） ────────────────── */}
      {assetPickerOpen && (
        <div
          className="fixed inset-0 z-50 bg-black/60 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => setAssetPickerOpen(false)}
        >
          <div
            className="p-card rounded-2xl border z-border shadow-2xl max-w-4xl w-full max-h-[84vh] flex flex-col overflow-hidden"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="p-4 border-b z-border flex items-center justify-between gap-3">
              <div className="flex items-center gap-2">
                <FolderOpen className="w-4 h-4 text-indigo-500" />
                <h3 className="text-sm font-semibold z-text">选择本项目素材</h3>
              </div>
              <button
                type="button"
                onClick={() => setAssetPickerOpen(false)}
                className="p-1 rounded-lg z-ghost-btn z-text-muted hover:z-text cursor-pointer"
                aria-label="关闭素材库"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="px-4 pt-3 pb-2 border-b z-border flex items-center gap-2">
              {[
                { key: "images" as const, label: `🖼️ 项目图片 (${galleryAssets.length})` },
                { key: "audio" as const, label: `🔊 项目语音 (${audioAssets.length})` },
                { key: "videos" as const, label: `🎬 项目视频 (${succeededTasks.length})` },
              ].map((tab) => (
                <button
                  key={tab.key}
                  type="button"
                  onClick={() => setAssetPickerTab(tab.key)}
                  className={`px-3 py-1.5 rounded-lg text-xs font-medium transition-colors cursor-pointer ${
                    assetPickerTab === tab.key
                      ? "p-seg-active"
                      : "z-muted z-text-muted z-ghost-btn"
                  }`}
                >
                  {tab.label}
                </button>
              ))}
            </div>

            <div className="p-4 overflow-y-auto flex-1">
              {assetLoading ? (
                <div className="py-16 flex flex-col items-center justify-center gap-2 text-xs z-text-muted">
                  <Loader2 className="w-6 h-6 animate-spin text-indigo-500" />
                  <span>正在加载项目素材库...</span>
                </div>
              ) : assetPickerTab === "images" ? (
                galleryAssets.length === 0 ? (
                  <div className="py-14 text-center text-xs z-text-muted">
                    项目画廊暂无保存的图片，请先在「图像工坊」生成或保存作品。
                  </div>
                ) : (
                  <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-3">
                    {galleryAssets.map((img) => (
                      <div
                        key={img.id}
                        className="rounded-xl border z-border overflow-hidden flex flex-col justify-between z-canvas/40"
                      >
                        <img
                          src={toThumbImageUrl(img.url, 480)}
                          alt={img.prompt}
                          loading="lazy"
                          decoding="async"
                          className="w-full aspect-square object-cover bg-black/10"
                        />
                        <div className="p-2 space-y-1.5">
                          <p className="text-[11px] z-text line-clamp-2" title={img.prompt}>
                            {img.revised_prompt || img.prompt}
                          </p>
                          <div className="flex gap-1">
                            <button
                              type="button"
                              onClick={() => {
                                setImageUrl(img.url);
                                setDerivedImageRef(`img:${img.id}`);
                                if (img.project_id && !selectedProjectId) {
                                  setSelectedProjectId(img.project_id);
                                }
                                setAssetPickerOpen(false);
                              }}
                              className="flex-1 py-1 px-1.5 rounded bg-indigo-500/12 text-indigo-600 dark:text-indigo-400 hover:bg-indigo-500/20 text-[10px] font-medium cursor-pointer"
                            >
                              设为参考图
                            </button>
                            <button
                              type="button"
                              onClick={() => {
                                setImageUrl(img.url);
                                setDerivedImageRef(`img:${img.id}`);
                                if (img.revised_prompt || img.prompt) {
                                  setPrompt(img.revised_prompt || img.prompt);
                                }
                                if (img.project_id && !selectedProjectId) {
                                  setSelectedProjectId(img.project_id);
                                }
                                setAssetPickerOpen(false);
                              }}
                              className="py-1 px-1.5 rounded border z-border z-ghost-btn text-[10px] z-text cursor-pointer"
                              title="同时填入图片、Prompt 并关联血缘"
                            >
                              +词
                            </button>
                          </div>
                        </div>
                      </div>
                    ))}
                  </div>
                )
              ) : assetPickerTab === "audio" ? (
                audioAssets.length === 0 ? (
                  <div className="py-14 text-center text-xs z-text-muted">
                    暂无项目语音记录，请先在「配音工坊」生成语音。
                  </div>
                ) : (
                  <div className="space-y-2.5">
                    {audioAssets.map((rec) => (
                      <div
                        key={rec.id}
                        className="p-3 rounded-xl border z-border z-canvas/40 flex flex-col sm:flex-row sm:items-center justify-between gap-3"
                      >
                        <div className="flex-1 min-w-0 space-y-1.5">
                          <div className="flex items-center gap-2 text-[11px]">
                            <Volume2 className="w-3.5 h-3.5 text-purple-500 shrink-0" />
                            <span className="font-semibold z-text">
                              {rec.voice_name || rec.voice_id}
                            </span>
                            <span className="px-1.5 py-0.5 rounded z-muted z-text-muted font-mono text-[10px]">
                              {rec.provider} · {rec.format || "mp3"}
                            </span>
                          </div>
                          <p className="text-xs z-text-muted line-clamp-2">{rec.input_text}</p>
                          {rec.audio_url && (
                            <audio
                              src={rec.audio_url}
                              controls
                              preload="metadata"
                              className="h-8 w-full max-w-sm"
                            />
                          )}
                        </div>
                        <button
                          type="button"
                          onClick={() => {
                            setAudioUrl(rec.audio_url);
                            setDerivedAudioRef(`aud:${rec.id}`);
                            if (!model.includes("muse") && !model.includes("talk")) {
                              setModel("muse-talk");
                            }
                            setAssetPickerOpen(false);
                          }}
                          className="px-3 py-1.5 rounded-lg p-seg-active text-xs font-medium shrink-0 cursor-pointer"
                        >
                          选为配音音频
                        </button>
                      </div>
                    ))}
                  </div>
                )
              ) : succeededTasks.length === 0 ? (
                <div className="py-14 text-center text-xs z-text-muted">
                  暂无已完成的视频任务记录。
                </div>
              ) : (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  {succeededTasks.map((vt) => {
                    const playable = resolveVideoTaskPlayableUrl(vt);
                    const cover = resolveVideoTaskCoverUrl(vt);
                    return (
                      <div
                        key={vt.task_id}
                        className="p-3 rounded-xl border z-border z-canvas/40 flex flex-col justify-between gap-2"
                      >
                        <div className="relative aspect-video rounded-lg overflow-hidden z-muted flex items-center justify-center">
                          {cover ? (
                            <img
                              src={toThumbImageUrl(cover, 480)}
                              alt={vt.prompt}
                              className="w-full h-full object-cover"
                            />
                          ) : (
                            <Film size={20} className="z-text-muted opacity-60" />
                          )}
                        </div>
                        <div className="space-y-1">
                          <div className="flex items-center justify-between text-[11px] z-text-muted font-mono-num">
                            <span className="truncate">{vt.model}</span>
                            <span>{vt.duration}s</span>
                          </div>
                          <p className="text-xs z-text line-clamp-2">
                            {vt.prompt || "（图生视频任务）"}
                          </p>
                        </div>
                        <div className="flex items-center gap-1.5">
                          {isAdmin && playable && (
                            <button
                              type="button"
                              onClick={() => {
                                const targetId = pickingDemoForPresetId || previewCameraPreset.id;
                                setPresetPreviewUrl(targetId, playable);
                                setSelectedCameraId(targetId);
                                setPickingDemoForPresetId(null);
                                setAssetPickerOpen(false);
                              }}
                              className="flex-1 py-1.5 px-2 rounded-lg bg-purple-600 hover:bg-purple-500 text-white text-xs font-medium flex items-center justify-center gap-1 cursor-pointer"
                            >
                              <Film className="w-3.5 h-3.5" />
                              设为「
                              {VIDEO_CAMERA_PRESETS.find(
                                (c) => c.id === (pickingDemoForPresetId || previewCameraPreset.id),
                              )?.nameZh || "运镜"}
                              」示例
                            </button>
                          )}
                          <button
                            type="button"
                            onClick={() => {
                              setPickingDemoForPresetId(null);
                              handleReuseVideoTask(vt);
                            }}
                            className="flex-1 py-1.5 px-2 rounded-lg bg-indigo-500/12 text-indigo-600 dark:text-indigo-400 hover:bg-indigo-500/20 text-xs font-medium flex items-center justify-center gap-1 cursor-pointer"
                          >
                            <Repeat2 className="w-3.5 h-3.5" />
                            复用配方
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      <CloudKeyConfigModal
        open={cloudKeyModalOpen}
        onClose={() => setCloudKeyModalOpen(false)}
        initialProvider="siliconflow"
        allowedProviders={["siliconflow", "dashscope", "jimeng", "meta_muse"]}
        title="配置云端视频大模型 API Key（纯云端无显卡占用）"
        onSaved={() => {
          void loadModels();
          void loadTasks();
        }}
      />

      <AssetVaultPickerModal
        open={vaultPickerOpen}
        onClose={() => setVaultPickerOpen(false)}
        onSelect={applyUserAssetToVideoStudio}
        allowedTypes={["prompt", "image", "video", "audio", "character", "text"]}
        title="从资产库引用提示词、首帧参考图或配音"
      />

      {refineAnchorTask && (
        <MuseChatModal
          anchorTask={refineAnchorTask}
          accounts={museAccounts}
          scopeContext={
            {
              seriesId: refineAnchorTask.series_id || undefined,
              projectId: refineAnchorTask.project_id || undefined,
              projectTitle: refineAnchorTask.project_title || undefined,
              episodeId: refineAnchorTask.episode_id || undefined,
              shotId: refineAnchorTask.shot_id || undefined,
              shotIndex: refineAnchorTask.shot_index || undefined,
              batchId: refineAnchorTask.batch_id || undefined,
              rootTaskId: refineAnchorTask.root_task_id || refineAnchorTask.task_id,
              taskId: refineAnchorTask.task_id,
              workspaceDir: refineAnchorTask.muse_workspace_dir || undefined,
              bindingId: refineAnchorTask.muse_binding_id || undefined,
              initialWorkspaceRefs:
                parsedMuseWorkspaceRefs.length > 0 ? parsedMuseWorkspaceRefs : undefined,
            } satisfies MuseScopeContext
          }
          onClose={() => setRefineAnchorTask(null)}
          onConfirmed={async (res) => {
            await loadTasks();
            if (res.registered_task) {
              const reg = res.registered_task;
              const chainKey = reg.root_task_id || reg.task_id;
              const isCrossSource = Boolean(reg.source && reg.source !== "video_studio");
              setPinnedChainKey(isCrossSource ? chainKey : null);
              setSelectedEntryId(chainKey);
              setUncollapsedChainKey(chainKey);
              setSelectedVersionByChain((m) => {
                const next = { ...m };
                delete next[chainKey];
                return next;
              });
            }
          }}
        />
      )}

      {freeMuseAccount && !refineAnchorTask && (
        <MuseChatModal
          account={freeMuseAccount}
          accounts={museAccounts}
          scopeContext={
            previewMuseSubmitScope
              ? ({
                  scopeType: previewMuseSubmitScope.scopeType,
                  scopeKey: previewMuseSubmitScope.scopeKey,
                  seriesId: previewMuseSubmitScope.seriesId,
                  projectId: previewMuseSubmitScope.projectId,
                  projectTitle: previewMuseSubmitScope.projectTitle,
                  episodeId: previewMuseSubmitScope.episodeId,
                  episodeNumber: previewMuseSubmitScope.episodeNumber,
                  shotId: previewMuseSubmitScope.shotId,
                  shotIndex: previewMuseSubmitScope.shotIndex,
                  batchId: previewMuseSubmitScope.batchId,
                  rootTaskId: previewMuseSubmitScope.rootTaskId,
                  workspaceDir: previewMuseSubmitScope.workspaceDir,
                  initialWorkspaceRefs:
                    parsedMuseWorkspaceRefs.length > 0 ? parsedMuseWorkspaceRefs : undefined,
                } satisfies MuseScopeContext)
              : activeStageVideo
                ? ({
                    seriesId: activeStageVideo.series_id || undefined,
                    projectId: activeStageVideo.project_id || undefined,
                    projectTitle: activeStageVideo.project_title || undefined,
                    episodeId: activeStageVideo.episode_id || undefined,
                    shotId: activeStageVideo.shot_id || undefined,
                    shotIndex: activeStageVideo.shot_index || undefined,
                    batchId: activeStageVideo.batch_id || undefined,
                    rootTaskId: activeStageVideo.root_task_id || activeStageVideo.task_id,
                    workspaceDir: activeStageVideo.muse_workspace_dir || undefined,
                    initialWorkspaceRefs:
                      parsedMuseWorkspaceRefs.length > 0 ? parsedMuseWorkspaceRefs : undefined,
                  } satisfies MuseScopeContext)
                : null
          }
          onClose={() => setFreeMuseAccount(null)}
          onConfirmed={async (res) => {
            await loadTasks();
            if (res.registered_task) {
              const reg = res.registered_task;
              const chainKey = reg.root_task_id || reg.task_id;
              const isCrossSource = Boolean(reg.source && reg.source !== "video_studio");
              setPinnedChainKey(isCrossSource ? chainKey : null);
              setSelectedEntryId(chainKey);
              setUncollapsedChainKey(chainKey);
              setSelectedVersionByChain((m) => {
                const next = { ...m };
                delete next[chainKey];
                return next;
              });
            }
          }}
        />
      )}

      {/* ─── 同链版本双屏对比弹窗 ──────────────────────────────────── */}
      {comparePair && (
        <div
          className="fixed inset-0 z-50 bg-black/60 backdrop-blur-xs flex items-center justify-center p-4"
          onClick={() => setComparePair(null)}
        >
          <div
            className="p-card rounded-2xl border z-border shadow-2xl max-w-5xl w-full max-h-[90vh] flex flex-col overflow-hidden"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="px-5 py-3.5 border-b z-border flex items-center justify-between shrink-0">
              <div className="flex items-center gap-2">
                <GitBranch className="w-4 h-4 text-indigo-500" />
                <h3 className="text-sm font-semibold z-text">
                  精修版本对比（v{comparePair.prev.revision || 1} → v
                  {comparePair.curr.revision || 2}）
                </h3>
              </div>
              <button
                type="button"
                onClick={() => setComparePair(null)}
                className="p-1 rounded-lg z-ghost-btn z-text-muted hover:z-text cursor-pointer"
                aria-label="关闭对比弹窗"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="p-5 grid grid-cols-1 md:grid-cols-2 gap-4 overflow-y-auto flex-1 min-h-0">
              <div className="space-y-2 rounded-xl border z-border p-3 z-canvas/40">
                <div className="flex items-center justify-between text-xs">
                  <span className="font-semibold z-text">
                    上一版本 v{comparePair.prev.revision || 1}
                  </span>
                  <span className="font-mono text-[10px] z-text-muted">
                    {comparePair.prev.task_id}
                  </span>
                </div>
                {resolveVideoTaskPlayableUrl(comparePair.prev) && (
                  <video
                    src={resolveVideoTaskPlayableUrl(comparePair.prev)}
                    controls
                    preload="metadata"
                    style={{ aspectRatio: resolveVideoAspectRatioCss(comparePair.prev) }}
                    className="w-full max-h-[46vh] object-contain rounded-lg bg-black"
                  />
                )}
                <p className="text-xs z-text-sec leading-relaxed">
                  {comparePair.prev.prompt}
                </p>
              </div>
              <div className="space-y-2 rounded-xl border border-indigo-500/40 p-3 bg-indigo-500/5">
                <div className="flex items-center justify-between text-xs">
                  <span className="font-semibold text-indigo-600 dark:text-indigo-400">
                    当前版本 v{comparePair.curr.revision || 2}
                  </span>
                  <span className="font-mono text-[10px] z-text-muted">
                    {comparePair.curr.task_id}
                  </span>
                </div>
                {resolveVideoTaskPlayableUrl(comparePair.curr) && (
                  <video
                    src={resolveVideoTaskPlayableUrl(comparePair.curr)}
                    controls
                    preload="metadata"
                    style={{ aspectRatio: resolveVideoAspectRatioCss(comparePair.curr) }}
                    className="w-full max-h-[46vh] object-contain rounded-lg bg-black"
                  />
                )}
                <p className="text-xs z-text leading-relaxed">
                  {comparePair.curr.prompt}
                </p>
              </div>
            </div>
            <div className="px-5 py-3 border-t z-border flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setComparePair(null)}
                className="px-3 py-1.5 rounded-lg border z-border z-ghost-btn text-xs cursor-pointer"
              >
                关闭
              </button>
              <button
                type="button"
                onClick={() => {
                  const target = comparePair.curr;
                  setComparePair(null);
                  handleStartRefineVideo(target);
                }}
                className="inline-flex items-center gap-1 px-3 py-1.5 rounded-lg p-seg-active text-xs font-medium cursor-pointer"
              >
                <Wand2 className="w-3.5 h-3.5" />
                基于 v{comparePair.curr.revision || 2} 继续精修
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
