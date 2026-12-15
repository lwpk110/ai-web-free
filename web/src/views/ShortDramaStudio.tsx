import {
  Background,
  Controls,
  MiniMap,
  ReactFlow,
  ReactFlowProvider,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Clapperboard,
  Clock,
  Download,
  Film,
  FileAudio,
  FolderKanban,
  FolderHeart,
  FolderPlus,
  GitBranch,
  Globe,
  Image as ImageIcon,
  KeyRound,
  LayoutGrid,
  ListChecks,
  Loader2,
  Lock,
  MapPin,
  Maximize2,
  Mic,
  Minimize2,
  Network,
  PauseCircle,
  Play,
  RefreshCw,
  ScrollText,
  Settings2,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Terminal,
  Trash2,
  UserPlus,
  Workflow,
} from "lucide-react";
import React, { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  exportDramaJianyingDraft,
  fetchAccounts,
  fetchDramaProject,
  fetchUserAssetById,
  fetchVoices,
  getVideoTask,
  validateDramaProject,
  type AccountView,
  type DramaRoutingPolicy,
  type DramaValidationReport,
  type UserAsset,
  type VideoTask,
  type VoiceDescriptor,
} from "../api/client";
const MuseChatModal = lazy(() =>
  import("../components/MuseChatModal").then((m) => ({ default: m.MuseChatModal }))
);
import { resolveMuseScopeContext, type MuseScopeContext } from "../lib/museWorkspace";
const DramaAssetDrawerModal = lazy(() =>
  import("../components/drama/DramaAssetDrawerModal").then((m) => ({ default: m.DramaAssetDrawerModal }))
);
import {
  QuickSaveAssetButton,
} from "../components/AssetVaultPickerModal";
const AssetVaultPickerModal = lazy(() =>
  import("../components/AssetVaultPickerModal").then((m) => ({ default: m.AssetVaultPickerModal }))
);
import {
  ASSET_DISPATCH_EVENT,
  consumePendingAssetDispatch,
  parseAssetMeta,
  type AssetDispatchPayload,
} from "../lib/assetBridge";
import { DramaNodeInspector } from "../components/drama/DramaNodeInspector";
const DramaSettingsModal = lazy(() =>
  import("../components/drama/DramaSettingsModal").then((m) => ({ default: m.DramaSettingsModal }))
);
import { DRAMA_NODE_TYPES, DramaNodeActionsProvider } from "../components/drama/DramaNodes";
import { FlowingPulseEdge } from "../components/drama/FlowingPulseEdge";
import { CinematicTimeline, type TimelineShotItem } from "../components/drama/CinematicTimeline";
import { analyzeChronoBottlenecks, ChronoEventTracker } from "../components/drama/ChronoEventTracker";
const CloudKeyConfigModal = lazy(() =>
  import("../components/CloudKeyConfigModal").then((m) => ({ default: m.CloudKeyConfigModal }))
);
const DramaTimelinePlayerModal = lazy(() =>
  import("../components/drama/DramaTimelinePlayerModal").then((m) => ({ default: m.DramaTimelinePlayerModal }))
);
const DramaProjectHubView = lazy(() =>
  import("../components/drama/DramaProjectHubView").then((m) => ({ default: m.DramaProjectHubView }))
);
const DramaWizardView = lazy(() =>
  import("../components/drama/DramaWizardView").then((m) => ({ default: m.DramaWizardView }))
);
import { consumePendingDramaImports, DRAMA_IMPORT_EVENT, type DramaCanvasImportPayload } from "../lib/dramaCanvasBridge";
import {
  transcribeAudioImportToScript,
} from "../lib/dramaClientActions";
import {
  DRAMA_PRESETS,
  getActiveShotBranch,
  type CharacterNodeData,
  type ComposerNodeData,
  type DramaFlowNode,
  type PropNodeData,
  type SceneNodeData,
  type ScriptNodeData,
  type ShotNodeData,
} from "../lib/dramaPresets";
import {
  exportDramaBundleZip,
  exportDramaToSingleVideo,
  type ComposerShotItem,
} from "../lib/dramaVideoComposer";
import { useDramaCanvasStore } from "../stores/dramaCanvasStore";

const DRAMA_EDGE_TYPES = {
  flowingPulse: FlowingPulseEdge,
};

function downloadBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

function assertShotsReadyForExport(nodes: DramaFlowNode[]) {
  const shots = (nodes.filter((n) => n.type === "shot") as Array<DramaFlowNode & { data: ShotNodeData }>).sort(
    (a, b) => a.data.index - b.data.index,
  );
  const missingVisuals: number[] = [];
  const missingAudio: number[] = [];

  for (const shot of shots) {
    const branch = getActiveShotBranch(shot.data);
    const hasVideo = branch.videoStatus === "ready" && branch.renderMode === "video" && Boolean(branch.videoUrl);
    const hasKeyframe = branch.keyframeStatus === "ready" && Boolean(branch.imageUrl);
    if (!hasVideo && !hasKeyframe) missingVisuals.push(shot.data.index);
    if (shot.data.dialogue.trim() && (branch.audioStatus !== "ready" || !branch.audioUrl)) {
      missingAudio.push(shot.data.index);
    }
  }

  const issues = [
    missingVisuals.length > 0 ? `缺少有效画面：第 ${missingVisuals.join("、")} 镜` : "",
    missingAudio.length > 0 ? `缺少有效对白音轨：第 ${missingAudio.join("、")} 镜` : "",
  ].filter(Boolean);
  if (issues.length > 0) {
    throw new Error(`无法导出完整成片。${issues.join("；")}。请重试对应素材后再导出。`);
  }
}

export const ShortDramaStudio: React.FC = () => {
  const {
    projectId,
    backendProject,
    activeRunId,
    runLogs,
    runSummary,
    runsHistory,
    selectedLogRunId,
    logPanelOpen,
    nodes,
    edges,
    selectedNodeId,
    viewMode,
    checkpointAfterCast,
    checkpointAfterKeyframes,
    pipelineState,
    pipelineStageText,
    pipelineStartedAt,
    lastActivityAt,
    capabilities,
    capabilitiesLoading,
    projects,
    isSaving,
    syncStatus,
    hydrating,
    initFromPersistence,
    refreshCapabilities,
    loadProject,
    createNewProject,
    removeProject,
    setSelectedNodeId,
    setViewMode,
    setLogPanelOpen,
    selectRunLogView,
    setCheckpointAfterCast,
    setCheckpointAfterKeyframes,
    onNodesChange,
    onEdgesChange,
    onConnect,
    autoLayout,
    updateNodeData,
    updateScriptNode,
    updateShotBranch,
    syncFromBackendProject,
    addNode,
    removeNode,
    switchShotVersionBranch,
    importCrossStudioAsset,
    persistNow,
    retrySingleNode,
    toggleNodeLock,
    selectAssetVersion,
    pruneUnusedAssets,
    replaceNodeMediaFromFile,
    focusNodeInCanvas,
  } = useDramaCanvasStore();

  const [voices, setVoices] = useState<VoiceDescriptor[]>([]);
  const [cloudKeyModalOpen, setCloudKeyModalOpen] = useState(false);
  const [settingsModalOpen, setSettingsModalOpen] = useState(false);
  const [vaultPickerOpen, setVaultPickerOpen] = useState(false);
  const [validationOpen, setValidationOpen] = useState(false);
  const [validationBusy, setValidationBusy] = useState(false);
  const [validationReport, setValidationReport] = useState<DramaValidationReport | null>(null);
  const [validationError, setValidationError] = useState<string | null>(null);
  const [jianyingMsg, setJianyingMsg] = useState<string | null>(null);
  const [assetDrawer, setAssetDrawer] = useState<"gallery" | "audio" | "prompts" | null>(null);
  const [playerOpen, setPlayerOpen] = useState(false);
  const [museAccounts, setMuseAccounts] = useState<AccountView[]>([]);
  const [museRefineTarget, setMuseRefineTarget] = useState<{
    shotNodeId: string;
    shotId: string;
    versionId: string;
    scopeContext: MuseScopeContext;
    anchorTask: VideoTask | null;
  } | null>(null);
  const [themeMode, setThemeMode] = useState<"light" | "dark">(() =>
    document.documentElement.dataset.theme === "dark" ? "dark" : "light",
  );
  const abortRef = useRef<AbortController | null>(null);
  const lastExportBlobRef = useRef<{ blob: Blob; ext: string } | null>(null);
  const [isCanvasMaximized, setIsCanvasMaximized] = useState(false);
  const [activityNow, setActivityNow] = useState(() => Date.now());

  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && isCanvasMaximized) {
        setIsCanvasMaximized(false);
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [isCanvasMaximized]);

  useEffect(() => {
    if (hydrating) return;
    const syncFromHash = async () => {
      const hash = window.location.hash;
      const [route, query] = hash.split("?", 2);
      if (!/^#\/(drama|prototype)\/?$/i.test(route)) return;
      const params = new URLSearchParams(query);
      const id = params.get("project")?.trim();
      const store = useDramaCanvasStore.getState();
      if (id && store.projectId !== id) await store.loadProject(id);
      if (hash !== window.location.hash) return;
      const requestedView = params.get("view");
      const { syncStatus } = useDramaCanvasStore.getState();
      setViewMode(requestedView === "wizard" ? "wizard" : requestedView === "project" ? "project"
        : requestedView === "canvas" || id || syncStatus === "unknown" ? "canvas" : "project");
    };
    void syncFromHash();
    window.addEventListener("hashchange", syncFromHash);
    return () => window.removeEventListener("hashchange", syncFromHash);
  }, [hydrating, setViewMode]);

  const [shotAssetsTarget, setShotAssetsTarget] = useState<string>();
  const [hubOverviewVersion, setHubOverviewVersion] = useState(0);
  const canvasFocusRequest = useRef<string | null>(null);
  const changeView = useCallback((mode: "canvas" | "wizard" | "project") => {
    const { projectId } = useDramaCanvasStore.getState();
    const params = new URLSearchParams({ project: projectId, view: mode });
    window.history.replaceState(null, "", `#/drama?${params}`);
    setViewMode(mode);
  }, [setViewMode]);

  const openProject = async (id: string) => {
    await loadProject(id);
    if (useDramaCanvasStore.getState().projectId === id) {
      setShotAssetsTarget(undefined);
      changeView("project");
    }
  };

  const openShotAssets = useCallback((shotId: string) => {
    setShotAssetsTarget(shotId);
    changeView("project");
  }, [changeView]);

  const applyUserAssetToDrama = useCallback(
    async (asset: UserAsset) => {
      let fullAsset = asset;
      if (
        (asset.type === "character" || asset.type === "scene" || asset.type === "prop") &&
        (!asset.attachments || asset.attachments.length === 0) &&
        asset.id
      ) {
        try {
          fullAsset = await fetchUserAssetById(asset.id);
        } catch {
          // fallback to summary asset
        }
      }

      const meta = parseAssetMeta(fullAsset);
      const attachmentUrls = (fullAsset.attachments || [])
        .map((att) => att.url)
        .filter((u): u is string => Boolean(u));
      const primaryImageUrl =
        fullAsset.cover_url ||
        attachmentUrls[0] ||
        fullAsset.url ||
        undefined;

      if (fullAsset.type === "character") {
        const refImages: NonNullable<DramaCanvasImportPayload["refImages"]> = {};
        if (primaryImageUrl) {
          refImages.anchor_full = primaryImageUrl;
        }
        for (const att of fullAsset.attachments || []) {
          if (!att.url) continue;
          const hint = `${att.sub_type || ""} ${att.title || ""}`.toLowerCase();
          if (!refImages.face_close && (hint.includes("face") || hint.includes("大头") || hint.includes("特写") || att.url !== primaryImageUrl)) {
            refImages.face_close = att.url;
          } else if (!refImages.side_view && (hint.includes("side") || hint.includes("侧"))) {
            refImages.side_view = att.url;
          } else if (!refImages.back_view && (hint.includes("back") || hint.includes("背"))) {
            refImages.back_view = att.url;
          }
        }
        const appearanceParts = [
          typeof meta.appearance === "string" ? meta.appearance : "",
          typeof meta.fixed_prompt === "string" ? meta.fixed_prompt : "",
          fullAsset.content || fullAsset.description || "",
        ].filter(Boolean);

        await importCrossStudioAsset({
          id: fullAsset.id,
          vaultAssetId: fullAsset.id,
          type: "character",
          title: fullAsset.title,
          sourceView: "drama",
          prompt: appearanceParts.join("；"),
          text: fullAsset.content || fullAsset.description,
          imageUrl: primaryImageUrl,
          refImages,
          voiceId: typeof meta.voice_id === "string" ? meta.voice_id : undefined,
          createdAt: Date.now(),
        });
        return;
      }

      if (fullAsset.type === "scene" || (fullAsset.type === "image" && fullAsset.sub_type === "scene_ref")) {
        const rawAnchors = meta.visual_anchors;
        const visualAnchors = Array.isArray(rawAnchors)
          ? rawAnchors.map((x) => String(x)).filter(Boolean)
          : typeof rawAnchors === "string"
            ? rawAnchors.split(",").map((s) => s.trim()).filter(Boolean)
            : [];
        attachmentUrls.forEach((u) => {
          if (u !== primaryImageUrl && !visualAnchors.includes(u)) {
            visualAnchors.push(u);
          }
        });
        const lightingVar = typeof meta.lighting_variant === "string" ? meta.lighting_variant : undefined;
        await importCrossStudioAsset({
          id: fullAsset.id,
          vaultAssetId: fullAsset.id,
          type: "scene",
          title: fullAsset.title,
          sourceView: "drama",
          prompt: fullAsset.content || fullAsset.description,
          text: fullAsset.content || fullAsset.description,
          imageUrl: primaryImageUrl,
          lightingStyle: lightingVar || (typeof meta.lighting === "string" ? meta.lighting : undefined),
          lightingVariant: lightingVar,
          visualAnchors,
          createdAt: Date.now(),
        });
        return;
      }

      if (fullAsset.type === "prop") {
        const propDesc = [
          fullAsset.title,
          fullAsset.content || fullAsset.description || "",
          typeof meta.state_variants === "string" ? `状态:${meta.state_variants}` : "",
          typeof meta.scale_ref === "string" ? `尺度:${meta.scale_ref}` : "",
        ]
          .filter(Boolean)
          .join(" · ");
        await importCrossStudioAsset({
          id: fullAsset.id,
          vaultAssetId: fullAsset.id,
          type: "image",
          title: fullAsset.title,
          sourceView: "drama",
          prompt: propDesc,
          text: propDesc,
          imageUrl: primaryImageUrl,
          createdAt: Date.now(),
        });
        return;
      }

      const mappedType: DramaCanvasImportPayload["type"] =
        fullAsset.type === "image"
          ? "image"
          : fullAsset.type === "audio"
            ? "audio"
            : fullAsset.type === "video"
              ? "video"
              : "script";
      await importCrossStudioAsset({
        id: fullAsset.id,
        vaultAssetId: fullAsset.id,
        type: mappedType,
        title: fullAsset.title,
        sourceView: "drama",
        prompt: fullAsset.content,
        text: fullAsset.content || fullAsset.description,
        imageUrl: fullAsset.type === "image" ? primaryImageUrl : undefined,
        audioUrl: fullAsset.type === "audio" ? fullAsset.url : undefined,
        videoUrl: fullAsset.type === "video" ? fullAsset.url : undefined,
        voiceId: typeof meta.voice_id === "string" ? meta.voice_id : undefined,
        createdAt: Date.now(),
      });
    },
    [importCrossStudioAsset]
  );

  // 初始化双写持久化、探测能力 + 导入跨工坊素材（活跃后台 Run 由 store 自动重连 SSE）
  useEffect(() => {
    void initFromPersistence().then(() => {
      const pending = consumePendingDramaImports();
      pending.forEach((p) => void importCrossStudioAsset(p));
      const pendingVault = consumePendingAssetDispatch("drama");
      if (pendingVault?.asset) {
        void applyUserAssetToDrama(pendingVault.asset);
      }
    });
    fetchVoices()
      .then((res) => setVoices(res.voices || []))
      .catch(() => {});

    const onImportEvent = (ev: Event) => {
      const detail = (ev as CustomEvent<DramaCanvasImportPayload>).detail;
      if (detail) {
        consumePendingDramaImports();
        void importCrossStudioAsset(detail);
      }
    };
    window.addEventListener(DRAMA_IMPORT_EVENT, onImportEvent);

    const onVaultDispatch = (ev: Event) => {
      const payload = (ev as CustomEvent<AssetDispatchPayload>).detail;
      if (payload?.target === "drama" && payload.asset) {
        consumePendingAssetDispatch("drama");
        void applyUserAssetToDrama(payload.asset);
      }
    };
    window.addEventListener(ASSET_DISPATCH_EVENT, onVaultDispatch);

    const observer = new MutationObserver(() => {
      setThemeMode(document.documentElement.dataset.theme === "dark" ? "dark" : "light");
    });
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });

    return () => {
      window.removeEventListener(DRAMA_IMPORT_EVENT, onImportEvent);
      window.removeEventListener(ASSET_DISPATCH_EVENT, onVaultDispatch);
      observer.disconnect();
      abortRef.current?.abort();
    };
  }, [initFromPersistence, importCrossStudioAsset, applyUserAssetToDrama]);

  const scriptNode = nodes.find((n) => n.type === "script") as (DramaFlowNode & { data: ScriptNodeData }) | undefined;
  const composerNode = nodes.find((n) => n.type === "composer") as
    | (DramaFlowNode & { data: ComposerNodeData })
    | undefined;
  const selectedNode = nodes.find((n) => n.id === selectedNodeId);

  const composerShots: ComposerShotItem[] = useMemo(() => {
    return (nodes.filter((n) => n.type === "shot") as Array<DramaFlowNode & { data: ShotNodeData }>)
      .sort((a, b) => a.data.index - b.data.index)
      .map((n) => {
        const br = getActiveShotBranch(n.data);
        return {
          id: n.id,
          index: n.data.index,
          title: `第 ${n.data.index} 镜`,
          dialogue: n.data.dialogue,
          visualPrompt: n.data.sceneAction,
          imageUrl: br.imageUrl,
          videoUrl: br.videoUrl,
          audioUrl: br.audioUrl,
          durationSec: Math.max(1.5, n.data.actualAudioDuration || n.data.estimatedDuration || 4.5),
          renderMode: br.renderMode,
          audioRoute: n.data.audioRoute || backendProject?.script.audio_route_default,
          transition: n.data.transition || "crossfade",
          cameraMotion: n.data.cameraMove,
        };
      });
  }, [backendProject?.script.audio_route_default, nodes]);

  const hasShots = nodes.some((node) => node.type === "shot");
  const handleRunBreakdown = useCallback(async () => {
    const store = useDramaCanvasStore.getState();
    if (store.hydrating || store.activeRunId || store.pipelineState === "running") return;
    if (store.nodes.some((node) => node.type === "shot") &&
      !window.confirm("重新拆解可能替换当前工程的角色、场景和分镜。确认重新拆解？")) return;
    try {
      await store.runBackendPipeline({
        targets: ["script.*", "bible.*", "storyboard.*"],
        force: ["script.*", "bible.*", "storyboard.*"],
      });
    } catch {
      // The store surfaces the failed request in the pipeline status.
    }
  }, []);

  const handleRunPipeline = useCallback((
    resumeFrom: "start" | "after_cast" | "after_keyframes" = "start",
  ) => {
    const storeState = useDramaCanvasStore.getState();
    const breakScript = resumeFrom === "start" && !storeState.nodes.some((node) => node.type === "shot");
    let until: string | undefined;
    if (resumeFrom === "start") {
      if (storeState.checkpointAfterCast) {
        until = "image.scene:*";
      } else if (storeState.checkpointAfterKeyframes) {
        until = "image.keyframe:*";
      }
    } else if (resumeFrom === "after_cast") {
      if (storeState.checkpointAfterKeyframes) {
        until = "image.keyframe:*";
      }
    }

    const runOpts: { targets?: string[]; until?: string } = {};
    if (breakScript) {
      runOpts.targets = ["*"];
    }
    if (until) {
      runOpts.until = until;
    }

    void storeState
      .runBackendPipeline(Object.keys(runOpts).length > 0 ? runOpts : undefined)
      .catch((err) => {
        useDramaCanvasStore
          .getState()
          .setPipelineState("error", err instanceof Error ? err.message : String(err));
      });
  }, []);

  const handleExportSingleVideo = useCallback(async () => {
    if (!composerNode || !scriptNode) return;
    try {
      assertShotsReadyForExport(nodes);
      updateNodeData<ComposerNodeData>(composerNode.id, {
        status: "running",
        exportProgress: 5,
        exportStageText: "正在初始化纯前端合流渲染器...",
        error: undefined,
      });
      const result = await exportDramaToSingleVideo({
        title: scriptNode.data.title,
        aspectRatio: scriptNode.data.aspectRatio,
        shots: composerShots,
        bgmUrl: composerNode.data.bgmUrl,
        bgmVolume: composerNode.data.bgmVolume,
        showSubtitles: composerNode.data.showSubtitles,
        onProgress: (pct, stage) => {
          updateNodeData<ComposerNodeData>(composerNode.id, {
            exportProgress: pct,
            exportStageText: stage,
          });
        },
      });
      lastExportBlobRef.current = { blob: result.blob, ext: result.ext };
      const url = URL.createObjectURL(result.blob);
      updateNodeData<ComposerNodeData>(composerNode.id, {
        status: "ready",
        exportProgress: 100,
        exportStageText: `渲染完成 (${result.durationSec.toFixed(1)}s)`,
        exportedVideoUrl: url,
        exportedExt: result.ext,
        exportedFilename: result.filename,
      });
      downloadBlob(result.blob, result.filename);
    } catch (err) {
      updateNodeData<ComposerNodeData>(composerNode.id, {
        status: "error",
        exportProgress: 0,
        error: err instanceof Error ? err.message : String(err),
      });
    }
  }, [composerNode, composerShots, nodes, scriptNode, updateNodeData]);

  const handleExportZip = useCallback(async () => {
    if (!composerNode || !scriptNode) return;
    try {
      assertShotsReadyForExport(nodes);
      updateNodeData<ComposerNodeData>(composerNode.id, {
        status: "running",
        exportProgress: 8,
        exportStageText: "正在汇集真实画面、语音与剪映草稿...",
        error: undefined,
      });
      const chars = (nodes.filter((n) => n.type === "character") as Array<DramaFlowNode & { data: CharacterNodeData }>).map(
        (c) => ({ id: c.data.charId, name: c.data.name, role: c.data.role, appearanceBible: c.data.appearanceBible, voiceName: c.data.voiceName, portraitUrl: c.data.portraitUrl }),
      );
      const scns = (nodes.filter((n) => n.type === "scene") as Array<DramaFlowNode & { data: SceneNodeData }>).map(
        (s) => ({ id: s.data.sceneId, name: s.data.name, environmentPrompt: s.data.environmentPrompt, lightingStyle: s.data.lightingStyle, imageUrl: s.data.imageUrl }),
      );
      const out = await exportDramaBundleZip({
        title: scriptNode.data.title,
        aspectRatio: scriptNode.data.aspectRatio,
        shots: composerShots,
        characters: chars,
        scenes: scns,
        scriptMeta: { genre: scriptNode.data.genre, stylePreset: scriptNode.data.stylePreset, outline: scriptNode.data.outline },
        projectSchema: backendProject,
        projectJson: JSON.stringify({ projectId, backendProject, nodes, edges }, null, 2),
        renderedVideo: lastExportBlobRef.current || undefined,
        onProgress: (pct, stage) => {
          updateNodeData<ComposerNodeData>(composerNode.id, {
            exportProgress: pct,
            exportStageText: stage,
          });
        },
      });
      updateNodeData<ComposerNodeData>(composerNode.id, {
        status: "ready",
        exportProgress: 100,
        exportStageText: `ZIP 工程归档就绪 (${out.filename})`,
      });
      downloadBlob(out.blob, out.filename);
    } catch (err) {
      updateNodeData<ComposerNodeData>(composerNode.id, {
        status: "error",
        exportProgress: 0,
        error: err instanceof Error ? err.message : String(err),
      });
    }
  }, [backendProject, composerNode, composerShots, edges, nodes, projectId, scriptNode, updateNodeData]);

  const canvasStats = useMemo(() => {
    const map = backendProject?.nodes || {};
    const vals = Object.values(map);
    let ready = 0;
    let running = 0;
    let stale = 0;
    let failed = 0;
    let locked = 0;
    let pending = 0;
    for (const v of vals) {
      if (v.locked) locked++;
      if (v.status === "ready" || v.status === "degraded") ready++;
      else if (v.status === "running") running++;
      else if (v.status === "stale") stale++;
      else if (v.status === "failed") failed++;
      else pending++;
    }
    return { total: vals.length, ready, running, stale, failed, locked, pending };
  }, [backendProject]);

  const [bottomDrawerMode, setBottomDrawerMode] = useState<"timeline" | "chrono" | "logs">("timeline");
  const [bottomDrawerCollapsed, setBottomDrawerCollapsed] = useState(false);
  const reactFlowInstanceRef = useRef<any>(null);

  const focusNodeByKey = useCallback((nodeKey?: string) => {
    if (!nodeKey) return;
    let target = nodes.find((n) => {
      if (n.type === "character") return n.data.charId === nodeKey || `image.portrait:${n.data.charId}` === nodeKey;
      if (n.type === "scene") return n.data.sceneId === nodeKey || `image.scene:${n.data.sceneId}` === nodeKey;
      if (n.type === "shot") {
        return (
          n.data.shotId === nodeKey ||
          `image.keyframe:${n.data.shotId}` === nodeKey ||
          `video.clip:${n.data.shotId}` === nodeKey ||
          `tts.line:${n.data.shotId}` === nodeKey ||
          `tts.speech:${n.data.shotId}` === nodeKey ||
          n.id === nodeKey
        );
      }
      if (n.type === "composer") return nodeKey.startsWith("timeline.") || nodeKey.startsWith("render.");
      if (n.type === "script") return nodeKey.startsWith("script.");
      return false;
    });

    if (!target) {
      const [, rawId] = nodeKey.split(":");
      if (rawId) {
        target = nodes.find((n) => {
          if (n.type === "character") return n.data.charId === rawId;
          if (n.type === "scene") return n.data.sceneId === rawId;
          if (n.type === "shot") return n.data.shotId === rawId;
          return false;
        });
      }
    }

    if (target) {
      setSelectedNodeId(target.id);
      if (reactFlowInstanceRef.current && target.position) {
        reactFlowInstanceRef.current.setCenter(target.position.x + 160, target.position.y + 100, {
          duration: 600,
          zoom: 1.05,
        });
      }
    }
  }, [nodes, setSelectedNodeId]);

  const isRunning = hydrating || pipelineState === "running" || Boolean(activeRunId) || canvasStats.running > 0;
  const isPaused = pipelineState === "paused_cast" || pipelineState === "paused_keyframes";
  const continuePipeline = useCallback(() => {
    const state = useDramaCanvasStore.getState().pipelineState;
    handleRunPipeline(state === "paused_cast" ? "after_cast" : state === "paused_keyframes" ? "after_keyframes" : "start");
  }, [handleRunPipeline]);

  useEffect(() => {
    if (!isRunning) return;
    setActivityNow(Date.now());
    const timer = window.setInterval(() => setActivityNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [isRunning]);

  const elapsedMs = pipelineStartedAt ? Math.max(0, activityNow - new Date(pipelineStartedAt).getTime()) : 0;
  const elapsedText = elapsedMs >= 3_600_000
    ? `${Math.floor(elapsedMs / 3_600_000)}h${Math.floor((elapsedMs % 3_600_000) / 60_000)}m`
    : elapsedMs >= 60_000
      ? `${Math.floor(elapsedMs / 60_000)}m${Math.floor((elapsedMs % 60_000) / 1000)}s`
      : `${Math.floor(elapsedMs / 1000)}s`;
  const idleSeconds = lastActivityAt ? Math.floor((activityNow - new Date(lastActivityAt).getTime()) / 1000) : 0;

  const timelineShots = useMemo<TimelineShotItem[]>(() => {
    const shotNodes = (nodes.filter((n) => n.type === "shot") as Array<DramaFlowNode & { data: ShotNodeData }>).sort(
      (a, b) => a.data.index - b.data.index,
    );
    return shotNodes.map((s) => {
      const active = getActiveShotBranch(s.data);
      return {
        id: s.id,
        index: s.data.index,
        title: `${s.data.shotType} · ${s.data.cameraMove.split(" ")[0]}`,
        durationSec: s.data.actualAudioDuration || s.data.estimatedDuration || 4,
        status: (s.data.status as any) || "pending",
        imageUrl: active.imageUrl,
        voiceoverText: s.data.voiceover ? String(s.data.voiceover) : undefined,
        speakerName: s.data.characterName ? String(s.data.characterName) : undefined,
      };
    });
  }, [nodes]);

  const styledEdges = useMemo(() => {
    return edges.map((e) => {
      let color = "#6366F1";
      if (e.source.includes("char")) color = "#A855F7";
      else if (e.source.includes("scene")) color = "#0EA5E9";
      else if (e.source.includes("shot")) color = "#F59E0B";

      return {
        ...e,
        type: "flowingPulse",
        data: {
          color,
          activePulse: isRunning,
          glow: true,
        },
      };
    });
  }, [edges, isRunning]);

  const chronoNodeStates = useMemo(() => {
    const map: Record<string, any> = {};
    const backendNodes = backendProject?.nodes || {};
    Object.entries(backendNodes).forEach(([k, v]) => {
      map[k] = {
        status: v.status,
        statusNote: v.status_note,
        error: v.error,
        attempts: v.attempts,
        updatedAt: v.updated_at,
      };
    });
    nodes.forEach((n) => {
      if (n.data.status === "error" && n.data.error) {
        map[n.id] = {
          status: "failed",
          error: n.data.error,
        };
      }
    });
    return map;
  }, [backendProject, nodes]);

  const bottleneckCount = useMemo(() => {
    return analyzeChronoBottlenecks(
      runLogs.map((l) => ({ timestamp: l.timestamp, level: l.level, nodeKey: l.node_key, message: l.message })),
      chronoNodeStates,
    ).length;
  }, [runLogs, chronoNodeStates]);

  const handleOpenMuseRefine = useCallback(
    async (shotNodeId: string) => {
      const state = useDramaCanvasStore.getState();
      const targetNode = state.nodes.find((n) => n.id === shotNodeId && n.type === "shot");
      if (!targetNode || targetNode.type !== "shot") return;
      const d = targetNode.data as ShotNodeData;
      const branch = getActiveShotBranch(d);
      const script = state.nodes.find((n) => n.type === "script") as
        | (DramaFlowNode & { data: ScriptNodeData })
        | undefined;

      // 收集本镜头关联角色、场景、道具在统一资产库 v2 中的 VaultAssetID，供跨账号懒同步使用
      const vaultAssetIds = new Set<string>();
      const charIdSet = new Set<string>([
        ...(d.speakerId ? [d.speakerId] : []),
        ...(d.characterIds || []),
      ]);
      for (const n of state.nodes) {
        if (n.type === "character") {
          const cd = n.data as CharacterNodeData;
          if (cd.vaultAssetId && (charIdSet.size === 0 || charIdSet.has(cd.charId))) {
            vaultAssetIds.add(cd.vaultAssetId);
          }
        } else if (n.type === "scene") {
          const sd = n.data as SceneNodeData;
          if (sd.vaultAssetId && (!d.sceneId || sd.sceneId === d.sceneId)) {
            vaultAssetIds.add(sd.vaultAssetId);
          }
        } else if (n.type === "prop") {
          const pd = n.data as PropNodeData;
          if (pd.vaultAssetId && d.propIds?.includes(pd.propId)) {
            vaultAssetIds.add(pd.vaultAssetId);
          }
        }
      }
      for (const refId of d.referenceAssetIds || []) {
        if (refId && refId.trim()) vaultAssetIds.add(refId.trim());
      }

      const scopeContext: MuseScopeContext = {
        scopeType: "drama_episode",
        seriesId: script?.data.seriesId || state.backendProject?.series_id || undefined,
        projectId: state.projectId,
        projectTitle: script?.data.title || state.backendProject?.script.title || undefined,
        episodeNumber: script?.data.episodeNumber || state.backendProject?.episode_number || undefined,
        shotId: d.shotId,
        shotIndex: d.index,
        requiredVaultAssetIds: vaultAssetIds.size > 0 ? Array.from(vaultAssetIds) : undefined,
        syncToDrama: true,
      };

      const [accountsRes, existingTask] = await Promise.all([
        fetchAccounts("meta_muse")
          .then((res) => res.accounts || [])
          .catch(() => museAccounts),
        branch.videoTaskId
          ? getVideoTask(branch.videoTaskId).catch(() => null)
          : Promise.resolve(null),
      ]);
      setMuseAccounts(accountsRes);

      const resolvedAnchor: VideoTask | null =
        existingTask ||
        (branch.videoUrl
          ? {
              task_id: branch.videoTaskId || `drama_${state.projectId}_${d.shotId}`,
              provider: "meta_muse",
              model: branch.modelUsed || "muse-video",
              prompt: d.polishedVideoPrompt || d.sceneAction || d.dialogue || `分镜 #${d.index}`,
              image_url: branch.imageUrl,
              audio_url: branch.audioUrl,
              duration: Math.max(4, Math.round(d.actualAudioDuration || d.estimatedDuration || 5)),
              aspect_ratio: script?.data.aspectRatio || "9:16",
              status: "SUCCEEDED",
              progress: 100,
              local_url: branch.videoUrl,
              video_url: branch.videoUrl,
              project_id: state.projectId,
              project_title: script?.data.title || state.backendProject?.script.title,
              series_id: scopeContext.seriesId,
              shot_id: d.shotId,
              shot_index: d.index,
              source: "drama_canvas",
              created_at: new Date().toISOString(),
            }
          : null);

      setMuseRefineTarget({
        shotNodeId: targetNode.id,
        shotId: d.shotId,
        versionId: branch.id,
        scopeContext,
        anchorTask: resolvedAnchor,
      });
    },
    [museAccounts],
  );

  const episodeMuseScope = useMemo(
    () =>
      resolveMuseScopeContext({
        scopeType: "drama_episode",
        seriesId: scriptNode?.data.seriesId || backendProject?.series_id,
        projectId,
        projectTitle: scriptNode?.data.title || backendProject?.script.title,
        episodeNumber: scriptNode?.data.episodeNumber || backendProject?.episode_number,
      }),
    [scriptNode?.data.seriesId, scriptNode?.data.title, scriptNode?.data.episodeNumber, backendProject?.series_id, backendProject?.script.title, backendProject?.episode_number, projectId],
  );

  const museVideoChannelAvailable = useMemo(
    () =>
      Boolean(
        capabilities?.video.providers?.meta_muse?.available ||
          museAccounts.some((a) => a.status === "active" || a.status === "standby"),
      ),
    [capabilities?.video.providers, museAccounts],
  );

  const nodeActionCallbacks = useMemo(
    () => ({
      isPipelineRunning: isRunning,
      onRunBreakdown: handleRunBreakdown,
      onRunPipeline: continuePipeline,
      hasShots,
      onGenerateCharacter: (id: string) => {
        const node = useDramaCanvasStore.getState().nodes.find((n) => n.id === id && n.type === "character");
        if (node?.type === "character") {
          void useDramaCanvasStore.getState().retrySingleNode(`image.portrait:${node.data.charId}`).catch(() => {});
        }
      },
      onGenerateScene: (id: string) => {
        const node = useDramaCanvasStore.getState().nodes.find((n) => n.id === id && n.type === "scene");
        if (node?.type === "scene") {
          void useDramaCanvasStore.getState().retrySingleNode(`image.scene:${node.data.sceneId}`).catch(() => {});
        }
      },
      onGenerateProp: (id: string) => {
        const node = useDramaCanvasStore.getState().nodes.find((n) => n.id === id && n.type === "prop");
        if (node?.type === "prop") {
          void useDramaCanvasStore.getState().retrySingleNode(`image.prop:${node.data.propId}`).catch(() => {});
        }
      },
      onGenerateShotAudio: (id: string) => {
        const node = useDramaCanvasStore.getState().nodes.find((n) => n.id === id && n.type === "shot");
        if (node?.type === "shot") {
          void useDramaCanvasStore.getState().retrySingleNode(`tts.line:${node.data.shotId}`).catch(() => {});
        }
      },
      onGenerateShotKeyframe: (id: string) => {
        const node = useDramaCanvasStore.getState().nodes.find((n) => n.id === id && n.type === "shot");
        if (node?.type === "shot") {
          void useDramaCanvasStore.getState().retrySingleNode(`image.keyframe:${node.data.shotId}`).catch(() => {});
        }
      },
      onGenerateShotVideo: (id: string) => {
        const node = useDramaCanvasStore.getState().nodes.find((n) => n.id === id && n.type === "shot");
        if (node?.type === "shot") {
          void useDramaCanvasStore.getState().retrySingleNode(`video.clip:${node.data.shotId}`).catch(() => {});
        }
      },
      onOpenShotAssets: openShotAssets,
      onSwitchShotBranch: (id: string, verId: string) => {
        switchShotVersionBranch(id, verId);
      },
      onTranscribeAudio: (id: string) => void transcribeAudioImportToScript(id).catch(() => {}),
      onOpenPlayer: () => setPlayerOpen(true),
      onExportVideo: () => void handleExportSingleVideo(),
      onExportZip: () => void handleExportZip(),
    }),
    [
      handleExportSingleVideo,
      handleExportZip,
      handleRunBreakdown,
      continuePipeline,
      hasShots,
      isRunning,
      openShotAssets,
      switchShotVersionBranch,
    ],
  );

  return (
    <DramaNodeActionsProvider value={nodeActionCallbacks}>
      <div
        className={`flex flex-col overflow-hidden bg-[var(--bg-canvas)] text-[var(--text-primary)] transition-all ${
          isCanvasMaximized ? "fixed inset-0 z-50 h-screen w-screen" : "h-full w-full flex-1 min-h-0"
        }`}
      >
        {/* 顶栏：工程管理 / 模式切换 / 检查点策略 / 一键启动 */}
        <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-[var(--border-default)] bg-[var(--bg-surface)] px-4 py-2.5">
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex items-center gap-1.5 rounded-lg bg-indigo-600/10 px-2.5 py-1 text-xs font-semibold text-indigo-600 dark:text-indigo-400">
              <Workflow className="h-4 w-4" />
              短剧工坊
            </div>

            <select
              value={projectId}
              disabled={hydrating}
              onChange={(e) => void openProject(e.target.value)}
              className="max-w-[180px] rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1 text-xs"
            >
              {!projects.some((p) => p.id === projectId) && (
                <option value={projectId}>{scriptNode?.data.title || "当前工程"}</option>
              )}
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.title} · {p.shot_count ?? 0}镜 · #{p.id.slice(-6)}
                </option>
              ))}
            </select>

            <button
              type="button"
              title="新建模板工程"
              disabled={hydrating}
              onClick={() => void createNewProject("悬疑反转").then(() => changeView("canvas"))}
              className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-xs hover:bg-[var(--bg-surface-hover)]"
            >
              <FolderPlus className="h-3.5 w-3.5" />
              新建
            </button>
            <button
              type="button"
              title="删除当前工程"
              onClick={() => void removeProject(projectId).then(() => changeView(useDramaCanvasStore.getState().viewMode))}
              className="inline-flex items-center rounded-lg border border-[var(--border-default)] p-1.5 text-rose-500 hover:bg-rose-500/10"
            >
              <Trash2 className="h-3.5 w-3.5" />
            </button>

            <span className="text-[11px] text-[var(--text-muted)]">
              {isSaving ? "正在同步..." : syncStatus === "synced" ? "云端+本地已保存" : syncStatus === "local" ? "仅本地保存" : "等待首次保存"}
            </span>
          </div>

          {/* 视图切换 + 检查点开关 */}
          <div className="flex flex-wrap items-center gap-2">
            <div className="inline-flex rounded-lg border border-[var(--border-default)] bg-[var(--bg-muted)] p-0.5 text-xs">
              <button
                type="button"
                onClick={() => changeView("canvas")}
                className={`inline-flex items-center gap-1 rounded-md px-2.5 py-1 font-medium transition ${
                  viewMode === "canvas" ? "bg-[var(--bg-surface)] shadow-sm text-indigo-600 dark:text-indigo-400" : ""
                }`}
              >
                <Network className="h-3.5 w-3.5" />
                无限画布
              </button>
              <button
                type="button"
                onClick={() => changeView("wizard")}
                className={`inline-flex items-center gap-1 rounded-md px-2.5 py-1 font-medium transition ${
                  viewMode === "wizard" ? "bg-[var(--bg-surface)] shadow-sm text-indigo-600 dark:text-indigo-400" : ""
                }`}
              >
                <ListChecks className="h-3.5 w-3.5" />
                5步分镜表
              </button>
              <button
                type="button"
                onClick={() => {
                  setShotAssetsTarget(undefined);
                  setHubOverviewVersion((version) => version + 1);
                  changeView("project");
                }}
                className={`inline-flex items-center gap-1 rounded-md px-2.5 py-1 font-medium transition ${
                  viewMode === "project" ? "bg-[var(--bg-surface)] shadow-sm text-indigo-600 dark:text-indigo-400" : ""
                }`}
              >
                <FolderKanban className="h-3.5 w-3.5" />
                工程总览
              </button>
            </div>

            {scriptNode && (
              <select
                value={scriptNode.data.routingPolicy}
                onChange={(e) => updateScriptNode({ routingPolicy: e.target.value as DramaRoutingPolicy })}
                className="rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1 text-xs"
              >
                <option value="free_first">路由：免费优先</option>
                <option value="quality_first">路由：质量优先</option>
                <option value="fast">路由：极速出片</option>
              </select>
            )}

            <label className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px]">
              <input
                type="checkbox"
                checked={checkpointAfterCast}
                onChange={(e) => setCheckpointAfterCast(e.target.checked)}
              />
              定妆后暂停
            </label>
            <label className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px]">
              <input
                type="checkbox"
                checked={checkpointAfterKeyframes}
                onChange={(e) => setCheckpointAfterKeyframes(e.target.checked)}
              />
              首帧后暂停
            </label>

            {viewMode === "canvas" && (
              <button
                type="button"
                onClick={autoLayout}
                className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2.5 py-1 text-xs hover:bg-[var(--bg-surface-hover)]"
              >
                <LayoutGrid className="h-3.5 w-3.5" />
                整理布局
              </button>
            )}

            <button
              type="button"
              onClick={() => setSettingsModalOpen(true)}
              className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2.5 py-1 text-xs hover:bg-[var(--bg-surface-hover)]"
              title="配置允许的生图/视频通道、并发数与自动降级策略"
            >
              <Settings2 className="h-3.5 w-3.5" />
              能力设置
            </button>

            <button
              type="button"
              onClick={() => setVaultPickerOpen(true)}
              className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2.5 py-1 text-xs hover:bg-[var(--bg-surface-hover)] cursor-pointer"
              title="从统一收藏与资产库导入角色设定、参考图、音色或剧本"
            >
              <FolderHeart className="h-3.5 w-3.5 text-indigo-500" />
              资产库
            </button>

            <QuickSaveAssetButton
              label="收藏节点"
              savedLabel="已入库"
              buildPayload={() => {
                if (selectedNode?.type === "character") {
                  const d = selectedNode.data as CharacterNodeData;
                  return {
                    type: "character",
                    sub_type: "role_card",
                    title: d.name || "短剧角色",
                    content: d.appearanceBible || "",
                    url: d.portraitUrl || "",
                    cover_url: d.portraitUrl || "",
                    meta_json: JSON.stringify({
                      voice_id: d.voiceId,
                      role_name: d.name,
                      appearance: d.appearanceBible,
                      ref_images: d.refImages,
                    }),
                    source: "drama_studio",
                    source_ref_id: d.vaultAssetId || selectedNode.id,
                  };
                }
                if (selectedNode?.type === "scene") {
                  const d = selectedNode.data as SceneNodeData;
                  return {
                    type: "scene",
                    sub_type: "location",
                    title: d.name || "短剧场景",
                    content: d.environmentPrompt || "",
                    url: d.imageUrl || "",
                    cover_url: d.imageUrl || "",
                    meta_json: JSON.stringify({
                      visual_anchors: d.visualAnchors,
                      lighting_variant: d.lightingVariant || d.lightingStyle,
                    }),
                    source: "drama_studio",
                    source_ref_id: d.vaultAssetId || selectedNode.id,
                  };
                }
                if (selectedNode?.type === "shot") {
                  const d = selectedNode.data as ShotNodeData;
                  const br = getActiveShotBranch(d);
                  return {
                    type: br.videoUrl ? "video" : br.imageUrl ? "image" : "prompt",
                    sub_type: "storyboard",
                    title: `分镜 #${d.index}`,
                    content: d.polishedVideoPrompt || d.sceneAction || d.dialogue || "",
                    url: br.videoUrl || br.imageUrl || "",
                    source: "drama_studio",
                    source_ref_id: selectedNode.id,
                  };
                }
                const title = scriptNode?.data.title || "短剧剧本";
                const outline = scriptNode?.data.outline || "";
                if (!outline.trim()) return null;
                return {
                  type: "text",
                  sub_type: "script",
                  title,
                  content: outline,
                  source: "drama_studio",
                  source_ref_id: projectId,
                };
              }}
            />

            {bottleneckCount > 0 && (
              <button
                type="button"
                onClick={() => {
                  setBottomDrawerMode("chrono");
                  setBottomDrawerCollapsed(false);
                }}
                className="inline-flex items-center gap-1.5 rounded-lg border border-rose-500/40 bg-rose-500/15 px-2.5 py-1 text-xs font-semibold text-rose-600 dark:text-rose-400 hover:bg-rose-500/25 transition animate-pulse"
                title="发现执行卡点，点击展开阻塞透视诊断"
              >
                <ShieldAlert className="h-3.5 w-3.5" />
                <span>{bottleneckCount} 处卡点阻断</span>
              </button>
            )}

            <button
              type="button"
              disabled={validationBusy}
              onClick={async () => {
                setValidationOpen(true);
                setValidationBusy(true);
                setValidationError(null);
                try {
                  const rep = await validateDramaProject(projectId);
                  setValidationReport(rep);
                } catch (err) {
                  setValidationError(err instanceof Error ? err.message : "质检请求失败");
                } finally {
                  setValidationBusy(false);
                }
              }}
              className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2.5 py-1 text-xs transition-colors hover:bg-[var(--bg-surface-hover)]"
              title="运行纯 Go 内生短剧质检硬门禁（时长、哑角、参考图、连续性）"
            >
              <ShieldCheck className="h-3.5 w-3.5 text-emerald-500" />
              质检门
            </button>

            <button
              type="button"
              onClick={() => {
                if (bottomDrawerMode === "timeline" && !bottomDrawerCollapsed) {
                  setBottomDrawerCollapsed(true);
                } else {
                  setBottomDrawerMode("timeline");
                  setBottomDrawerCollapsed(false);
                }
              }}
              className={`inline-flex items-center gap-1 rounded-lg border px-2.5 py-1 text-xs transition-colors ${
                bottomDrawerMode === "timeline" && !bottomDrawerCollapsed
                  ? "border-amber-500/50 bg-amber-500/10 text-amber-600 dark:text-amber-400 font-medium"
                  : "border-[var(--border-default)] hover:bg-[var(--bg-surface-hover)]"
              }`}
              title="切换/折叠影视剪辑多轨时间线"
            >
              <Film className="h-3.5 w-3.5 text-amber-500" />
              时间线
            </button>

            <button
              type="button"
              onClick={() => {
                if (bottomDrawerMode === "chrono" && !bottomDrawerCollapsed) {
                  setBottomDrawerCollapsed(true);
                } else {
                  setBottomDrawerMode("chrono");
                  setBottomDrawerCollapsed(false);
                }
              }}
              className={`inline-flex items-center gap-1 rounded-lg border px-2.5 py-1 text-xs transition-colors ${
                bottomDrawerMode === "chrono" && !bottomDrawerCollapsed
                  ? "border-indigo-500/50 bg-indigo-500/10 text-indigo-600 dark:text-indigo-400 font-medium"
                  : "border-[var(--border-default)] hover:bg-[var(--bg-surface-hover)]"
              }`}
              title="查看事件时光轴与卡点根因分析"
            >
              <Clock className="h-3.5 w-3.5 text-indigo-500" />
              时光轴
              {runLogs.length > 0 && (
                <span className="rounded-full bg-[var(--bg-elevated)] px-1.5 text-[10px] font-medium font-mono">
                  {runLogs.length}
                </span>
              )}
            </button>

            <button
              type="button"
              onClick={() => setIsCanvasMaximized(!isCanvasMaximized)}
              className={`inline-flex items-center gap-1 rounded-lg border px-2.5 py-1 text-xs transition-colors ${
                isCanvasMaximized
                  ? "border-indigo-500 bg-indigo-500/15 text-indigo-600 dark:text-indigo-400 font-semibold"
                  : "border-[var(--border-default)] hover:bg-[var(--bg-surface-hover)] text-[var(--text-default)]"
              }`}
              title={isCanvasMaximized ? "退出最大化 (Esc)" : "最大化画布 (Zen Mode)：收缩所有导航面板，只给用户画布操作"}
            >
              {isCanvasMaximized ? <Minimize2 className="h-3.5 w-3.5" /> : <Maximize2 className="h-3.5 w-3.5" />}
              <span>{isCanvasMaximized ? "还原" : "最大化画布"}</span>
            </button>

            {isRunning ? (
              <button
                type="button"
                disabled
                className="inline-flex cursor-not-allowed items-center gap-1.5 rounded-lg bg-indigo-600/80 px-3.5 py-1.5 text-xs font-medium text-white opacity-90"
                title="后台 DAG 流水线正在执行中，关闭页面也不会中断"
              >
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
                {runSummary && runSummary.total > 0
                  ? `后台生成中 (${runSummary.ready + runSummary.degraded}/${runSummary.total}) · ${elapsedText}`
                  : `后台生成中... · ${elapsedText}`}
              </button>
            ) : isPaused ? (
              <button
                type="button"
                onClick={() =>
                  handleRunPipeline(pipelineState === "paused_cast" ? "after_cast" : "after_keyframes")
                }
                className="inline-flex items-center gap-1.5 rounded-lg bg-amber-600 px-3.5 py-1.5 text-xs font-medium text-white hover:bg-amber-500"
              >
                <Play className="h-3.5 w-3.5" />
                检查点已确认 · 继续运行
              </button>
            ) : viewMode !== "project" || !hasShots ? (
              <button
                type="button"
                onClick={continuePipeline}
                className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
              >
                <Sparkles className="h-3.5 w-3.5" />
                {canvasStats.total > 0 && canvasStats.ready === canvasStats.total && canvasStats.failed === 0 && canvasStats.stale === 0
                  ? "全片已就绪 · 增量校验"
                  : canvasStats.failed > 0
                    ? `补跑失败节点 (${canvasStats.failed})`
                    : canvasStats.stale > 0
                      ? `更新失效节点 (${canvasStats.stale})`
                      : hasShots ? "继续制作" : "一键生成连贯短片"}
              </button>
            ) : null}
          </div>
        </div>

        {/* 能力矩阵 Preflight 检查条与实时进度状态 */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-default)] bg-[var(--bg-elevated)] px-4 py-1.5 text-[11px]">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-medium text-[var(--text-muted)]">平台算力实况：</span>
            <span
              title={capabilities?.llm.reason || "ChatGPT 对话拆本可用"}
              className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 ${
                capabilities?.llm.available ? "bg-emerald-500/10 text-emerald-600 dark:text-emerald-400" : "bg-amber-500/10 text-amber-600"
              }`}
            >
              {capabilities?.llm.available ? <CheckCircle2 className="h-3 w-3" /> : <AlertTriangle className="h-3 w-3" />}
              拆本 LLM ({capabilities?.llm.active ?? 0})
            </span>
            <span
              title={capabilities?.image.reason || "生图与参考图锁定能力"}
              className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 ${
                capabilities?.image.available ? "bg-emerald-500/10 text-emerald-600 dark:text-emerald-400" : "bg-rose-500/10 text-rose-500"
              }`}
            >
              {capabilities?.image.available ? <CheckCircle2 className="h-3 w-3" /> : <AlertTriangle className="h-3 w-3" />}
              生图 {capabilities?.image.edit_available ? "(支持多图参考锁脸)" : "(提示词锁定模式)"}
            </span>
            <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/10 px-2 py-0.5 text-emerald-600 dark:text-emerald-400">
              <CheckCircle2 className="h-3 w-3" />
              纯云端配音 Edge-TTS / CosyVoice
            </span>
            <button
              type="button"
              onClick={() => setCloudKeyModalOpen(true)}
              className="inline-flex items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-amber-700 dark:text-amber-400 hover:bg-amber-500/20"
              title="无本地硬件要求，点击配置硅基流动/阿里百炼/即梦/Meta Muse 云端 API Key"
            >
              <KeyRound className="h-3 w-3" />
              配置云端 API Key
            </button>
            <span
              title={capabilities?.video.reason || "真实视频大模型可用"}
              className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 ${
                capabilities?.video.available ? "bg-emerald-500/10 text-emerald-600 dark:text-emerald-400" : "bg-sky-500/10 text-sky-600 dark:text-sky-400"
              }`}
            >
              {capabilities?.video.available ? (
                <>
                  <CheckCircle2 className="h-3 w-3" />
                  视频生成 {capabilities.video.lipsync_available ? "(含数字人口型)" : "(文/图生视频)"}
                </>
              ) : (
                <>
                  <Clapperboard className="h-3 w-3" />
                  无视频模型凭据 · 自动 Ken Burns 运镜合成
                </>
              )}
            </span>
            {episodeMuseScope && (museVideoChannelAvailable || capabilities?.video.available) && (
              <span
                title={`ADR-0028 Muse 隔离目录：${episodeMuseScope.sandboxDir}（整集轻主聊 + 每分镜独立旁聊，定稿自动入 finals/）`}
                className="inline-flex items-center gap-1 rounded-full border border-violet-500/30 bg-violet-500/10 px-2 py-0.5 text-[10px] font-mono text-violet-700 dark:text-violet-300"
              >
                <GitBranch className="h-3 w-3 shrink-0" />
                <span>Muse 隔离: {episodeMuseScope.scopeKey}</span>
              </span>
            )}
            <button
              type="button"
              onClick={() => void refreshCapabilities()}
              disabled={capabilitiesLoading}
              className="inline-flex items-center gap-1 text-[var(--text-muted)] hover:text-[var(--text-primary)]"
            >
              <RefreshCw className={`h-3 w-3 ${capabilitiesLoading ? "animate-spin" : ""}`} />
              刷新
            </button>
          </div>

          <div className="flex flex-wrap items-center gap-2.5">
            {canvasStats.total > 0 && (() => {
              const pct = Math.round((canvasStats.ready / canvasStats.total) * 100);
              const allReady = canvasStats.ready === canvasStats.total && canvasStats.failed === 0 && canvasStats.running === 0 && canvasStats.stale === 0;
              if (isRunning || canvasStats.running > 0) {
                return (
                  <span className="inline-flex items-center gap-1.5 rounded-full border border-indigo-500/30 bg-indigo-500/10 px-2.5 py-0.5 text-[11px] font-semibold text-indigo-600 dark:text-indigo-400">
                    <Loader2 className="h-3 w-3 animate-spin" />
                    后台制作中 · {canvasStats.ready}/{canvasStats.total} ({pct}%) · 已运行 {elapsedText}
                  </span>
                );
              }
              if (allReady) {
                return (
                  <button
                    type="button"
                    onClick={() => setPlayerOpen(true)}
                    className="inline-flex items-center gap-1.5 rounded-full border border-emerald-500/40 bg-emerald-500/15 px-3 py-0.5 text-[11px] font-semibold text-emerald-700 hover:bg-emerald-500/25 dark:text-emerald-300"
                    title="所有节点均已就绪，点击打开时间线播放器预览或导出成片"
                  >
                    <CheckCircle2 className="h-3.5 w-3.5" />
                    已成片 · 全部就绪 ({canvasStats.ready}/{canvasStats.total}) · 点击播放预览
                  </button>
                );
              }
              if (canvasStats.failed > 0) {
                return (
                  <span className="inline-flex items-center gap-1.5 rounded-full border border-rose-500/30 bg-rose-500/10 px-2.5 py-0.5 text-[11px] font-semibold text-rose-600 dark:text-rose-400">
                    <AlertTriangle className="h-3 w-3" />
                    部分失败 · 就绪 {canvasStats.ready}/{canvasStats.total} · 失败 {canvasStats.failed}
                  </span>
                );
              }
              if (canvasStats.stale > 0) {
                return (
                  <span className="inline-flex items-center gap-1.5 rounded-full border border-orange-500/30 bg-orange-500/10 px-2.5 py-0.5 text-[11px] font-semibold text-orange-600 dark:text-orange-400">
                    <RefreshCw className="h-3 w-3" />
                    待更新 · {canvasStats.stale} 项需重算 ({canvasStats.ready}/{canvasStats.total})
                  </span>
                );
              }
              return (
                <span className="inline-flex items-center gap-1.5 rounded-full bg-slate-500/10 px-2.5 py-0.5 text-[11px] font-medium text-[var(--text-muted)]">
                  进度 {canvasStats.ready}/{canvasStats.total} ({pct}%)
                </span>
              );
            })()}
            {canvasStats.locked > 0 && (
              <span className="inline-flex items-center gap-0.5 rounded bg-slate-500/10 px-1.5 py-0.5 text-[10px] text-[var(--text-muted)]">
                <Lock className="h-2.5 w-2.5" /> 锁定 {canvasStats.locked}
              </span>
            )}
            {isRunning && idleSeconds >= 60 && (
              <span className="inline-flex items-center gap-1.5 rounded-full border border-amber-500/30 bg-amber-500/10 px-2.5 py-0.5 text-[11px] font-medium text-amber-600 dark:text-amber-400">
                <AlertTriangle className="h-3 w-3" />
                {idleSeconds / 60 >= 1 ? `${Math.floor(idleSeconds / 60)} 分钟` : `${idleSeconds} 秒`}无新事件
              </span>
            )}
            {pipelineStageText && (
              <div className="flex items-center gap-1.5 font-medium text-indigo-600 dark:text-indigo-400">
                {isRunning && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {isPaused && <PauseCircle className="h-3.5 w-3.5 text-amber-500" />}
                <span
                  className="max-w-xs truncate"
                  title={`运行 ${elapsedText} · 最近活动 ${idleSeconds} 秒前\n${pipelineStageText}`}
                >
                  {pipelineStageText}
                </span>
              </div>
            )}
          </div>
        </div>

        {/* 检查点暂停引导条（定妆后 / 首帧后） */}
        {isPaused && (
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-amber-500/30 bg-amber-500/10 px-4 py-2 text-xs text-amber-800 dark:text-amber-300">
            <div className="flex items-center gap-2">
              <PauseCircle className="h-4 w-4 shrink-0 text-amber-500" />
              <span className="font-semibold">
                {pipelineState === "paused_cast"
                  ? "检查点已暂停（定妆与场景锚点完成）"
                  : "检查点已暂停（分镜首帧生成完成）"}
              </span>
              <span className="text-[11px] opacity-85">
                请审核或微调右侧节点参数，满意后可锁定节点并继续运行后续阶段。
              </span>
            </div>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() =>
                  handleRunPipeline(pipelineState === "paused_cast" ? "after_cast" : "after_keyframes")
                }
                className="inline-flex items-center gap-1.5 rounded-lg bg-amber-600 px-3 py-1 text-xs font-semibold text-white hover:bg-amber-500 cursor-pointer"
              >
                <Play className="h-3.5 w-3.5" />
                审核锁定后继续下一步
              </button>
            </div>
          </div>
        )}

        {/* 主体区：无限画布三栏 vs 5步分镜列表视图 */}
        {hydrating ? (
          <div role="status" className="p-4 text-sm text-[var(--text-muted)]">正在加载短剧工程…</div>
        ) : viewMode === "project" ? (
          <Suspense fallback={<div role="status" className="p-4 text-sm text-[var(--text-muted)]">正在加载工程视图…</div>}>
            <DramaProjectHubView
            key={`${projectId}:${shotAssetsTarget || ""}:${hubOverviewVersion}`}
            projectId={projectId}
            initialShotId={shotAssetsTarget}
            projects={projects}
            backendProject={backendProject}
            nodes={nodes}
            voices={voices}
            isRunning={isRunning}
            isSaving={isSaving}
            onLoadProject={openProject}
            onDeleteProject={async (id) => {
              await removeProject(id);
            }}
            onUpdateScriptNode={updateScriptNode}
            onUpdateNodeData={updateNodeData}
            onPersistNow={() => persistNow()}
            onRunBreakdown={handleRunBreakdown}
            onContinue={continuePipeline}
            onRetryNode={(nodeKey) => retrySingleNode(nodeKey).catch(() => {})}
            onToggleLock={(nodeKey, locked) => toggleNodeLock(nodeKey, locked)}
            onSelectAssetVersion={(nodeKey, assetId) => selectAssetVersion(nodeKey, assetId)}
            onPruneUnusedAssets={(deleteStorageFiles) => pruneUnusedAssets(deleteStorageFiles)}
            onReplaceNodeMedia={(nodeKey, file) => replaceNodeMediaFromFile(nodeKey, file)}
            onFocusNodeInCanvas={(nodeId) => {
              canvasFocusRequest.current = nodeId;
              focusNodeInCanvas(nodeId);
              changeView("canvas");
            }}
            onOpenPlayer={() => setPlayerOpen(true)}
            onExportZip={() => handleExportZip()}
          />
          </Suspense>
        ) : viewMode === "wizard" ? (
          <Suspense fallback={<div role="status" className="p-4 text-sm text-[var(--text-muted)]">正在加载分镜向导…</div>}>
            <DramaWizardView
            nodes={nodes}
            hasShots={hasShots}
            updateNodeData={updateNodeData}
            updateScriptNode={updateScriptNode}
            addNode={(kind) => addNode(kind)}
            removeNode={removeNode}
            onSelectShot={(nodeId) => {
              setSelectedNodeId(nodeId);
              changeView("canvas");
            }}
            onRunBreakdown={handleRunBreakdown}
            onRunPipeline={continuePipeline}
            onGenerateCharacter={nodeActionCallbacks.onGenerateCharacter}
            onGenerateScene={nodeActionCallbacks.onGenerateScene}
            onGenerateShotAudio={nodeActionCallbacks.onGenerateShotAudio}
            onGenerateShotKeyframe={nodeActionCallbacks.onGenerateShotKeyframe}
            onGenerateShotVideo={nodeActionCallbacks.onGenerateShotVideo}
            onOpenPlayer={() => setPlayerOpen(true)}
            onExportVideo={() => void handleExportSingleVideo()}
            onExportZip={() => void handleExportZip()}
          />
          </Suspense>
        ) : (
          <div className="flex flex-1 overflow-hidden">
            {/* 左侧节点箱与全平台素材引入面板 (最大化时收缩) */}
            {!isCanvasMaximized && (
              <aside className="hidden w-60 shrink-0 flex-col gap-3 overflow-y-auto border-r border-[var(--border-default)] bg-[var(--bg-surface)] p-3 text-xs lg:flex">
              <div className="space-y-1.5">
                <div className="px-1 text-[11px] font-semibold uppercase tracking-wide text-[var(--text-muted)]">
                  画布节点添加
                </div>
                <button
                  type="button"
                  onClick={() => addNode("character")}
                  className="flex w-full items-center gap-2 rounded-lg border border-[var(--border-default)] px-2.5 py-2 text-left hover:bg-[var(--bg-surface-hover)]"
                >
                  <UserPlus className="h-3.5 w-3.5 text-violet-500" /> + 角色视觉/声线锚点
                </button>
                <button
                  type="button"
                  onClick={() => addNode("scene")}
                  className="flex w-full items-center gap-2 rounded-lg border border-[var(--border-default)] px-2.5 py-2 text-left hover:bg-[var(--bg-surface-hover)]"
                >
                  <MapPin className="h-3.5 w-3.5 text-sky-500" /> + 场景环境锚点
                </button>
                <button
                  type="button"
                  onClick={() => addNode("shot")}
                  className="flex w-full items-center gap-2 rounded-lg border border-[var(--border-default)] px-2.5 py-2 text-left hover:bg-[var(--bg-surface-hover)]"
                >
                  <Clapperboard className="h-3.5 w-3.5 text-amber-500" /> + 分镜镜头卡片
                </button>
                <button
                  type="button"
                  onClick={() => addNode("audioImport")}
                  className="flex w-full items-center gap-2 rounded-lg border border-[var(--border-default)] px-2.5 py-2 text-left hover:bg-[var(--bg-surface-hover)]"
                >
                  <FileAudio className="h-3.5 w-3.5 text-teal-500" /> + 音频 / Whisper 转写
                </button>
              </div>

              <div className="space-y-1.5 border-t border-[var(--border-default)] pt-3">
                <div className="px-1 text-[11px] font-semibold uppercase tracking-wide text-[var(--text-muted)]">
                  全平台能力联动导入
                </div>
                <button
                  type="button"
                  onClick={() => setAssetDrawer("gallery")}
                  className="flex w-full items-center gap-2 rounded-lg bg-[var(--bg-muted)] px-2.5 py-2 text-left hover:bg-[var(--bg-surface-hover)]"
                >
                  <ImageIcon className="h-3.5 w-3.5 text-indigo-500" /> 从图片工坊画廊导入
                </button>
                <button
                  type="button"
                  onClick={() => setAssetDrawer("audio")}
                  className="flex w-full items-center gap-2 rounded-lg bg-[var(--bg-muted)] px-2.5 py-2 text-left hover:bg-[var(--bg-surface-hover)]"
                >
                  <FileAudio className="h-3.5 w-3.5 text-teal-500" /> 从配音历史库导入
                </button>
                <button
                  type="button"
                  onClick={() => setAssetDrawer("prompts")}
                  className="flex w-full items-center gap-2 rounded-lg bg-[var(--bg-muted)] px-2.5 py-2 text-left hover:bg-[var(--bg-surface-hover)]"
                >
                  <Sparkles className="h-3.5 w-3.5 text-amber-500" /> 从提示词广场套用风格
                </button>
                <a
                  href="#/chat"
                  className="flex w-full items-center gap-2 rounded-lg border border-dashed border-[var(--border-default)] px-2.5 py-2 text-left text-primary hover:bg-[var(--bg-surface-hover)]"
                >
                  <Globe className="h-3.5 w-3.5" /> Chat 爬虫搜音色/图/视频入库
                </a>
              </div>

              <div className="space-y-1.5 border-t border-[var(--border-default)] pt-3">
                <div className="px-1 text-[11px] font-semibold uppercase tracking-wide text-[var(--text-muted)]">
                  预设模板快速开局
                </div>
                {Object.keys(DRAMA_PRESETS).map((key) => (
                  <button
                    key={key}
                    type="button"
                    onClick={() => void createNewProject(key)}
                    className="flex w-full items-center gap-2 rounded-lg border border-[var(--border-default)] px-2.5 py-1.5 text-left hover:bg-[var(--bg-surface-hover)]"
                  >
                    <ScrollText className="h-3.5 w-3.5 text-indigo-500" /> {key}模板
                  </button>
                ))}
              </div>
            </aside>
            )}

            {/* 中央 React Flow 无限画布 */}
            <div className="relative flex-1">
              {/* 最大化纯净画布微型悬浮退出胶囊 */}
              {isCanvasMaximized && (
                <div className="absolute top-3 right-3 z-40 flex items-center gap-2 rounded-xl bg-[var(--bg-surface)]/90 border border-[var(--border-default)] p-1.5 shadow-2xl backdrop-blur-md">
                  <div className="flex items-center gap-1.5 px-2 text-xs font-medium text-[var(--text-muted)]">
                    <span className="h-2 w-2 rounded-full bg-emerald-500 animate-pulse"></span>
                    <span>纯净画布模式 (Zen Mode)</span>
                    <span className="text-[10px] px-1.5 py-0.2 rounded bg-[var(--bg-elevated)] border border-[var(--border-default)] font-mono">
                      ESC 退出
                    </span>
                  </div>
                  <button
                    type="button"
                    onClick={() => setIsCanvasMaximized(false)}
                    className="inline-flex items-center gap-1 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white px-2.5 py-1 text-xs font-semibold shadow-md transition"
                    title="还原窗口并展开全部面板"
                  >
                    <Minimize2 className="h-3 w-3" />
                    <span>退出最大化</span>
                  </button>
                </div>
              )}
              <ReactFlowProvider>
                <ReactFlow
                  nodes={nodes}
                  edges={styledEdges}
                  nodeTypes={DRAMA_NODE_TYPES}
                  edgeTypes={DRAMA_EDGE_TYPES}
                  onInit={(instance) => {
                    reactFlowInstanceRef.current = instance;
                    const target = nodes.find((node) => node.id === canvasFocusRequest.current);
                    canvasFocusRequest.current = null;
                    if (target) {
                      void instance.setCenter(target.position.x + 160, target.position.y + 100, { zoom: 0.9 });
                    }
                  }}
                  onNodesChange={onNodesChange}
                  onEdgesChange={onEdgesChange}
                  onConnect={onConnect}
                  onNodeClick={(_, n) => setSelectedNodeId(n.id)}
                  colorMode={themeMode}
                  fitView={!canvasFocusRequest.current}
                  minZoom={0.25}
                  maxZoom={1.6}
                >
                  <Background gap={20} size={1} />
                  <Controls />
                  <MiniMap pannable zoomable />
                </ReactFlow>
              </ReactFlowProvider>
            </div>

            {/* 右侧节点属性精调面板 (在最大化全屏模式下自动收缩) */}
            {!isCanvasMaximized && (
              <aside className="w-80 shrink-0 overflow-y-auto border-l border-[var(--border-default)] bg-[var(--bg-surface)]">
                <DramaNodeInspector
                  selectedNode={selectedNode}
                  capabilities={capabilities}
                  voices={voices}
                  museAvailable={museVideoChannelAvailable}
                  onRunBreakdown={handleRunBreakdown}
                  hasShots={hasShots}
                  onOpenShotAssets={openShotAssets}
                  onGenerateCharacter={nodeActionCallbacks.onGenerateCharacter}
                  onGenerateScene={nodeActionCallbacks.onGenerateScene}
                  onGenerateShotAudio={nodeActionCallbacks.onGenerateShotAudio}
                  onGenerateShotKeyframe={nodeActionCallbacks.onGenerateShotKeyframe}
                  onGenerateShotVideo={nodeActionCallbacks.onGenerateShotVideo}
                  onOpenMuseRefine={(shotNodeId) => void handleOpenMuseRefine(shotNodeId)}
                  onTranscribeAudio={(id) => void transcribeAudioImportToScript(id).catch(() => {})}
                  onOpenPlayer={() => setPlayerOpen(true)}
                  onExportVideo={() => void handleExportSingleVideo()}
                  onExportZip={() => void handleExportZip()}
                />
              </aside>
            )}
          </div>
        )}

        {/* 底部专业影视双模底栏：影视多轨时间轴 + 事件时光轴卡点分析 (最大化时收缩) */}
        {!isCanvasMaximized && viewMode !== "project" && !bottomDrawerCollapsed && (
          <div className="flex shrink-0 flex-col border-t border-[var(--border-default)] bg-[var(--bg-surface)] text-xs shadow-2xl">
            {/* 底栏切换条 */}
            <div className="flex items-center justify-between border-b border-[var(--border-default)] bg-[var(--bg-elevated)] px-4 py-1">
              <div className="flex items-center gap-1">
                <button
                  type="button"
                  onClick={() => setBottomDrawerMode("timeline")}
                  className={`inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs transition ${
                    bottomDrawerMode === "timeline"
                      ? "bg-amber-500/15 font-semibold text-amber-600 dark:text-amber-400"
                      : "text-[var(--text-muted)] hover:text-[var(--text-default)]"
                  }`}
                >
                  <Film className="h-3.5 w-3.5" />
                  <span>影视多轨时间轴</span>
                  <span className="rounded bg-[var(--bg-surface)] px-1 py-0.2 text-[10px] font-mono text-[var(--text-muted)]">
                    {timelineShots.length} 镜头
                  </span>
                </button>

                <button
                  type="button"
                  onClick={() => setBottomDrawerMode("chrono")}
                  className={`inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs transition ${
                    bottomDrawerMode === "chrono"
                      ? "bg-indigo-500/15 font-semibold text-indigo-600 dark:text-indigo-400"
                      : "text-[var(--text-muted)] hover:text-[var(--text-default)]"
                  }`}
                >
                  <Clock className="h-3.5 w-3.5" />
                  <span>事件时光轴 & 卡点分析</span>
                  {bottleneckCount > 0 ? (
                    <span className="rounded-full bg-rose-500/20 px-1.5 py-0.2 text-[10px] font-bold text-rose-600 animate-pulse">
                      {bottleneckCount} 卡点
                    </span>
                  ) : runLogs.length > 0 ? (
                    <span className="rounded bg-[var(--bg-surface)] px-1 py-0.2 text-[10px] font-mono text-[var(--text-muted)]">
                      {runLogs.length}
                    </span>
                  ) : null}
                </button>

                <button
                  type="button"
                  onClick={() => setBottomDrawerMode("logs")}
                  className={`inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs transition ${
                    bottomDrawerMode === "logs"
                      ? "bg-slate-500/15 font-semibold text-slate-700 dark:text-slate-300"
                      : "text-[var(--text-muted)] hover:text-[var(--text-default)]"
                  }`}
                >
                  <Terminal className="h-3.5 w-3.5" />
                  <span>终端日志</span>
                </button>
              </div>

              <button
                type="button"
                onClick={() => setBottomDrawerCollapsed(true)}
                className="inline-flex items-center gap-1 rounded px-2 py-0.5 text-[11px] text-[var(--text-muted)] hover:bg-[var(--bg-surface-hover)]"
              >
                最小化收起 <ChevronDown className="h-3 w-3" />
              </button>
            </div>

            {/* 模式 1：影视剪辑多轨时间线 */}
            {bottomDrawerMode === "timeline" && (
              <CinematicTimeline
                shots={timelineShots}
                selectedShotId={selectedNodeId || undefined}
                onSelectShot={(shotId) => focusNodeByKey(shotId)}
                onOpenPreviewModal={() => setPlayerOpen(true)}
                onExportDraft={() => void handleExportZip()}
                isCollapsed={false}
                onToggleCollapse={() => setBottomDrawerCollapsed(true)}
              />
            )}

            {/* 模式 2：事件时光轴 & 阻塞卡点透视 */}
            {bottomDrawerMode === "chrono" && (
              <div className="h-72 shrink-0 overflow-hidden">
                <ChronoEventTracker
                  logs={runLogs.map((l) => ({
                    timestamp: l.timestamp,
                    level: (l.level as any) || "info",
                    nodeKey: l.node_key,
                    message: l.message,
                  }))}
                  nodeStates={chronoNodeStates}
                  onFocusNode={(key) => focusNodeByKey(key)}
                  onRetryNode={(key) => {
                    void useDramaCanvasStore.getState().retrySingleNode(key).catch(() => {});
                  }}
                  onClose={() => setBottomDrawerCollapsed(true)}
                  selectedLogRunId={selectedLogRunId || undefined}
                  runsHistory={runsHistory.map((r) => ({
                    id: r.id,
                    status: r.status,
                    createdAt: r.created_at || "",
                  }))}
                  onSelectRun={(runId) => void selectRunLogView(runId)}
                />
              </div>
            )}

            {/* 模式 3：原始控制台日志 */}
            {bottomDrawerMode === "logs" && (
              <div className="h-52 shrink-0 overflow-y-auto px-4 py-2 font-mono text-[11px] leading-relaxed">
                {runLogs.length === 0 ? (
                  <div className="flex h-full items-center justify-center text-[var(--text-muted)]">
                    暂无执行日志，点击「一键生成连贯短片」或任意节点操作即可实时追踪执行轨迹
                  </div>
                ) : (
                  <div className="space-y-1">
                    {runLogs.map((entry, idx) => {
                      const levelBadge =
                        entry.level === "error"
                          ? "bg-rose-500/15 text-rose-600 dark:text-rose-400"
                          : entry.level === "warn"
                            ? "bg-amber-500/15 text-amber-600 dark:text-amber-400"
                            : entry.level === "success"
                              ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                              : "bg-slate-500/10 text-[var(--text-muted)]";
                      const timeStr = entry.timestamp ? new Date(entry.timestamp).toLocaleTimeString() : "";
                      return (
                        <div key={`${entry.timestamp}-${idx}`} className="flex items-start gap-2">
                          <span className="shrink-0 text-[10px] text-[var(--text-muted)]">{timeStr}</span>
                          <span className={`shrink-0 rounded px-1.5 py-0.2 text-[10px] font-semibold uppercase ${levelBadge}`}>
                            {entry.level}
                          </span>
                          {entry.node_key && (
                            <button
                              type="button"
                              onClick={() => focusNodeByKey(entry.node_key)}
                              className="shrink-0 rounded bg-indigo-500/10 px-1.5 py-0.2 text-[10px] text-indigo-600 hover:underline dark:text-indigo-400"
                              title="点击定位画布节点"
                            >
                              {entry.node_key}
                            </button>
                          )}
                          <span className="break-all text-[var(--text-primary)]">{entry.message}</span>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            )}
          </div>
        )}

        {/* 当底栏折叠时的微型展开条 */}
        {!isCanvasMaximized && viewMode !== "project" && bottomDrawerCollapsed && (
          <div className="h-6 shrink-0 bg-[var(--bg-elevated)] border-t border-[var(--border-default)] px-4 flex items-center justify-between text-[11px] text-[var(--text-muted)] select-none">
            <div className="flex items-center gap-3">
              <span className="flex items-center gap-1 text-amber-500 font-medium">
                <Film className="h-3 w-3" /> 多轨时间线 ({timelineShots.length})
              </span>
              <span>·</span>
              <span className="flex items-center gap-1 text-indigo-500 font-medium">
                <Clock className="h-3 w-3" /> 时光轴追踪
              </span>
              {bottleneckCount > 0 && (
                <span className="text-rose-500 font-semibold flex items-center gap-1">
                  ● 发现 {bottleneckCount} 个卡点阻断
                </span>
              )}
            </div>
            <button
              type="button"
              onClick={() => setBottomDrawerCollapsed(false)}
              className="flex items-center gap-1 text-[var(--text-default)] hover:text-indigo-500"
            >
              展开底栏 <ChevronUp className="h-3 w-3" />
            </button>
          </div>
        )}

        {assetDrawer && (
          <Suspense fallback={null}>
            <DramaAssetDrawerModal openTab={assetDrawer} onClose={() => setAssetDrawer(null)} />
          </Suspense>
        )}

        {playerOpen && (
          <Suspense fallback={null}>
            <DramaTimelinePlayerModal
              open={playerOpen}
              onClose={() => setPlayerOpen(false)}
              title={scriptNode?.data.title || "短剧成片"}
              aspectRatio={scriptNode?.data.aspectRatio || "9:16"}
              shots={composerShots}
              bgmUrl={composerNode?.data.bgmUrl}
              bgmVolume={composerNode?.data.bgmVolume}
              showSubtitles={composerNode?.data.showSubtitles}
              exportedVideoUrl={composerNode?.data.exportedVideoUrl}
              exportedFilename={composerNode?.data.exportedFilename}
              exportProgress={composerNode?.data.exportProgress || 0}
              exportStageText={composerNode?.data.exportStageText}
              onExportVideo={handleExportSingleVideo}
              onExportZip={handleExportZip}
            />
          </Suspense>
        )}

        {cloudKeyModalOpen && (
          <Suspense fallback={null}>
            <CloudKeyConfigModal
              open={cloudKeyModalOpen}
              onClose={() => setCloudKeyModalOpen(false)}
              initialProvider="siliconflow"
              allowedProviders={["siliconflow", "dashscope", "jimeng", "meta_muse"]}
              title="配置短剧云端创作 API Key（纯云端推理）"
              onSaved={() => {
                void refreshCapabilities();
              }}
            />
          </Suspense>
        )}

        {settingsModalOpen && (
          <Suspense fallback={null}>
            <DramaSettingsModal
              open={settingsModalOpen}
              onClose={() => setSettingsModalOpen(false)}
              capabilities={capabilities}
              scriptData={scriptNode?.data}
              voices={voices}
              onSave={(patch) => {
                updateScriptNode(patch);
                void useDramaCanvasStore.getState().persistNow();
              }}
              onOpenCloudKeyModal={() => setCloudKeyModalOpen(true)}
            />
          </Suspense>
        )}

        {vaultPickerOpen && (
          <Suspense fallback={null}>
            <AssetVaultPickerModal
              open={vaultPickerOpen}
              onClose={() => setVaultPickerOpen(false)}
              onSelect={(asset) => void applyUserAssetToDrama(asset)}
              allowedTypes={["character", "scene", "prop", "image", "audio", "video", "text", "prompt"]}
              title="从资产库引用角色、场景、道具、剧本或素材到画布"
            />
          </Suspense>
        )}

        {museRefineTarget && (
          <Suspense fallback={null}>
            <MuseChatModal
            anchorTask={museRefineTarget.anchorTask}
            accounts={museAccounts}
            scopeContext={museRefineTarget.scopeContext}
            onClose={() => setMuseRefineTarget(null)}
            onConfirmed={async (res) => {
              const target = museRefineTarget;
              const reg = res.registered_task;
              const finalUrl =
                reg?.local_url ||
                res.result?.video?.local_url ||
                reg?.storage_url ||
                res.result?.video?.storage_url ||
                reg?.video_url ||
                "";
              if (finalUrl) {
                updateShotBranch(target.shotNodeId, target.versionId, {
                  videoUrl: finalUrl,
                  videoTaskId: reg?.task_id || res.registered_task_id || undefined,
                  modelUsed: reg?.model || "muse-video",
                  renderMode: "video",
                  videoStatus: "ready",
                  progress: 100,
                  statusNote: res.result?.archived_sidechat
                    ? "Muse 旁聊定稿已回写并归档"
                    : "Muse 旁聊定稿已回写",
                  error: undefined,
                });
              }
              if (projectId) {
                try {
                  const freshRec = await fetchDramaProject(projectId);
                  if (freshRec?.project) {
                    syncFromBackendProject(freshRec.project);
                  }
                } catch {
                  // 若服务端回拉失败，已通过本地 updateShotBranch 更新画布节点
                }
              }
            }}
          />
          </Suspense>
        )}

        {validationOpen && (
          <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
            <div className="w-full max-w-2xl rounded-xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 shadow-xl space-y-3">
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-2">
                  <ShieldCheck className={`h-4 w-4 ${validationReport?.passed ? "text-emerald-500" : "text-amber-500"}`} />
                  <span className="text-sm font-semibold">短剧质量硬门禁报告</span>
                  {validationReport && (
                    <span
                      className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${
                        validationReport.passed
                          ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                          : "bg-rose-500/15 text-rose-600 dark:text-rose-400"
                      }`}
                    >
                      {validationReport.passed ? "通过" : `阻断 (${validationReport.errors.length} 错误)`}
                    </span>
                  )}
                </div>
                <button
                  type="button"
                  onClick={() => setValidationOpen(false)}
                  className="rounded px-2 py-1 text-xs text-[var(--text-muted)] hover:bg-[var(--bg-surface-hover)]"
                >
                  关闭
                </button>
              </div>

              {validationBusy ? (
                <div className="py-6 text-center text-xs text-[var(--text-muted)]">正在执行规则校验...</div>
              ) : validationError ? (
                <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-500">{validationError}</div>
              ) : validationReport && (
                <div className="space-y-3 max-h-[65vh] overflow-y-auto text-xs">
                  <div className="grid grid-cols-3 gap-2 rounded-lg border border-[var(--border-default)] bg-[var(--bg-muted)] p-2.5 text-[11px]">
                    <div>分镜数: {validationReport.metrics.shot_count}</div>
                    <div>总时长: {validationReport.metrics.total_duration_sec.toFixed(1)}s</div>
                    <div>角色/场景/道具: {validationReport.metrics.character_count}/{validationReport.metrics.scene_count}/{validationReport.metrics.prop_count}</div>
                  </div>
                  {validationReport.errors.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="font-semibold text-rose-500">硬红线错误 ({validationReport.errors.length})</div>
                      {validationReport.errors.map((issue, idx) => (
                        <div key={idx} className="rounded-lg border border-rose-500/30 bg-rose-500/5 p-2">
                          <div className="font-medium text-rose-600 dark:text-rose-400">[{issue.code}] {issue.message}</div>
                          {issue.hint && <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">{issue.hint}</div>}
                        </div>
                      ))}
                    </div>
                  )}
                  {validationReport.warnings.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="font-semibold text-amber-500">优化建议 ({validationReport.warnings.length})</div>
                      {validationReport.warnings.map((issue, idx) => (
                        <div key={idx} className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-2">
                          <div className="font-medium text-amber-600 dark:text-amber-400">[{issue.code}] {issue.message}</div>
                          {issue.hint && <div className="mt-0.5 text-[11px] text-[var(--text-muted)]">{issue.hint}</div>}
                        </div>
                      ))}
                    </div>
                  )}
                  {validationReport.errors.length === 0 && validationReport.warnings.length === 0 && (
                    <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/5 p-3 text-emerald-600 dark:text-emerald-400">
                      所有质检条目全部通过，无阻断错误或告警。
                    </div>
                  )}
                </div>
              )}

              <div className="flex items-center justify-between border-t border-[var(--border-default)] pt-2.5 text-xs">
                <span className="truncate text-[11px] text-[var(--text-muted)]">{jianyingMsg || ""}</span>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={async () => {
                      setJianyingMsg("正在生成剪映草稿目录...");
                      try {
                        const res = await exportDramaJianyingDraft(projectId);
                        setJianyingMsg(`已导出: ${res.output_dir}`);
                      } catch (err) {
                        setJianyingMsg(err instanceof Error ? err.message : "导出失败");
                      }
                    }}
                    className="rounded-lg border border-[var(--border-default)] px-3 py-1.5 hover:bg-[var(--bg-surface-hover)]"
                  >
                    导出服务端剪映草稿
                  </button>
                  <button
                    type="button"
                    onClick={() => setValidationOpen(false)}
                    className="rounded-lg bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500"
                  >
                    完成
                  </button>
                </div>
              </div>
            </div>
          </div>
        )}
      </div>
    </DramaNodeActionsProvider>
  );
};
