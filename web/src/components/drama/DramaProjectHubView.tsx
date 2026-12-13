import {
  AlertTriangle,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Clapperboard,
  Copy,
  Download,
  FileAudio,
  FileText,
  Film,
  FolderArchive,
  FolderKanban,
  History,
  Image as ImageIcon,
  Layers,
  Loader2,
  Lock,
  MapPin,
  Mic,
  Play,
  RefreshCw,
  Save,
  Sparkles,
  Trash2,
  Unlock,
  Upload,
  User,
  Video,
  Workflow,
} from "lucide-react";
import React, { useEffect, useMemo, useRef, useState } from "react";
import type {
  DramaAssetSchema,
  DramaNodeStateSchema,
  DramaProjectRecord,
  DramaProjectSchema,
  DramaRoutingPolicy,
  VoiceDescriptor,
} from "../../api/client";
import {
  getActiveShotBranch,
  STYLE_PRESETS,
  type CharacterNodeData,
  type ComposerNodeData,
  type DramaFlowNode,
  type PropNodeData,
  type SceneNodeData,
  type ScriptNodeData,
  type ShotNodeData,
} from "../../lib/dramaPresets";
import { toThumbImageUrl } from "../../lib/mediaUrl";

export type ProjectHubTab =
  | "overview"
  | "script"
  | "characters"
  | "scenes"
  | "shots"
  | "tts"
  | "videos"
  | "timeline";

interface DramaProjectHubViewProps {
  projectId: string;
  initialShotId?: string;
  projects: DramaProjectRecord[];
  backendProject: DramaProjectSchema | null;
  nodes: DramaFlowNode[];
  voices: VoiceDescriptor[];
  isRunning: boolean;
  isSaving: boolean;
  onLoadProject: (id: string) => Promise<void>;
  onDeleteProject: (id: string) => Promise<void>;
  onUpdateScriptNode: (patch: Partial<ScriptNodeData>) => void;
  onUpdateNodeData: <T extends Record<string, unknown>>(
    nodeId: string,
    updater: Partial<T> | ((prev: T) => T),
  ) => void;
  onPersistNow: () => Promise<void>;
  onRunBreakdown: () => Promise<void>;
  onContinue: () => void;
  onRetryNode: (nodeKey: string) => Promise<void>;
  onToggleLock: (nodeKey: string, locked: boolean) => Promise<void>;
  onSelectAssetVersion: (nodeKey: string, assetId: string) => Promise<void>;
  onPruneUnusedAssets: (deleteStorageFiles: boolean) => Promise<{
    removed_assets: number;
    deleted_files: string[];
    skipped_referenced_files: string[];
  }>;
  onReplaceNodeMedia: (nodeKey: string, file: File) => Promise<void>;
  onFocusNodeInCanvas: (nodeId: string) => void;
  onOpenPlayer: () => void;
  onExportZip: () => Promise<void>;
}

const TABS: Array<{ id: ProjectHubTab; label: string; icon: React.ReactNode }> = [
  { id: "overview", label: "工程总览", icon: <FolderKanban className="h-4 w-4" /> },
  { id: "script", label: "剧本与节拍", icon: <FileText className="h-4 w-4" /> },
  { id: "characters", label: "角色设定", icon: <User className="h-4 w-4" /> },
  { id: "scenes", label: "场景设定", icon: <MapPin className="h-4 w-4" /> },
  { id: "shots", label: "分镜与首帧", icon: <ImageIcon className="h-4 w-4" /> },
  { id: "tts", label: "配音 TTS", icon: <Mic className="h-4 w-4" /> },
  { id: "videos", label: "视频片段", icon: <Video className="h-4 w-4" /> },
  { id: "timeline", label: "时间线与导出", icon: <Film className="h-4 w-4" /> },
];

function statusBadge(st?: DramaNodeStateSchema, fallbackStatus?: string) {
  const s = st?.status || fallbackStatus || "pending";
  if (st?.locked) {
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-600 dark:text-amber-300">
        <Lock className="h-3 w-3" /> 已锁定
      </span>
    );
  }
  switch (s) {
    case "ready":
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] font-medium text-emerald-600 dark:text-emerald-300">
          <CheckCircle2 className="h-3 w-3" /> 已就绪
        </span>
      );
    case "degraded":
    case "ken_burns":
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-sky-500/15 px-2 py-0.5 text-[11px] font-medium text-sky-600 dark:text-sky-300">
          <Sparkles className="h-3 w-3" /> 动效降级
        </span>
      );
    case "running":
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-indigo-500/15 px-2 py-0.5 text-[11px] font-medium text-indigo-600 dark:text-indigo-300">
          <Loader2 className="h-3 w-3 animate-spin" /> 生成中
        </span>
      );
    case "stale":
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-orange-500/15 px-2 py-0.5 text-[11px] font-medium text-orange-600 dark:text-orange-300">
          <RefreshCw className="h-3 w-3" /> 待更新
        </span>
      );
    case "failed":
    case "error":
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-rose-500/15 px-2 py-0.5 text-[11px] font-medium text-rose-600 dark:text-rose-300">
          <AlertTriangle className="h-3 w-3" /> 失败
        </span>
      );
    default:
      return (
        <span className="inline-flex items-center gap-1 rounded-full bg-slate-500/15 px-2 py-0.5 text-[11px] font-medium text-[var(--text-muted)]">
          待生成
        </span>
      );
  }
}

function findMatchingAssets(
  assetsMap: Record<string, DramaAssetSchema> | undefined,
  kind: "image" | "audio" | "video",
  idHint: string,
  currentAssetId?: string,
  candidateIds?: string[],
): DramaAssetSchema[] {
  if (!assetsMap) return [];
  const allOfKind = Object.values(assetsMap).filter((a) => a.kind === kind && a.url &&
    (!a.shot_node_key || candidateIds?.includes(a.id) || a.id === currentAssetId));
  const direct = allOfKind.filter(
    (a) =>
      a.id === currentAssetId ||
      candidateIds?.includes(a.id) ||
      a.url.includes(`_${idHint}_`) ||
      a.url.includes(`/${idHint}_`) ||
      a.url.includes(`_${idHint}.`),
  );
  const list = direct.length > 0 || candidateIds ? direct : allOfKind;
  return list.sort((a, b) => {
    if (a.id === currentAssetId) return -1;
    if (b.id === currentAssetId) return 1;
    return (b.created_at || "").localeCompare(a.created_at || "");
  });
}

const MediaUploadButton: React.FC<{
  accept: string;
  label?: string;
  onFile: (file: File) => Promise<void>;
}> = ({ accept, label = "上传替换", onFile }) => {
  const inputRef = useRef<HTMLInputElement | null>(null);
  const [uploading, setUploading] = useState(false);

  return (
    <>
      <input
        ref={inputRef}
        type="file"
        accept={accept}
        className="hidden"
        onChange={(e) => {
          const f = e.target.files?.[0];
          e.target.value = "";
          if (!f) return;
          setUploading(true);
          void onFile(f).finally(() => setUploading(false));
        }}
      />
      <button
        type="button"
        disabled={uploading}
        onClick={() => inputRef.current?.click()}
        className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)] disabled:opacity-50"
      >
        {uploading ? <Loader2 className="h-3 w-3 animate-spin" /> : <Upload className="h-3 w-3" />}
        {label}
      </button>
    </>
  );
};

const AssetHistoryPanel: React.FC<{
  nodeKey: string;
  kind: "image" | "audio" | "video";
  currentAssetId?: string;
  candidates: DramaAssetSchema[];
  disabled?: boolean;
  initiallyOpen?: boolean;
  onSelect: (nodeKey: string, assetId: string) => Promise<void>;
}> = ({ nodeKey, kind, currentAssetId, candidates, disabled, initiallyOpen, onSelect }) => {
  const [open, setOpen] = useState(Boolean(initiallyOpen));
  const [switchingId, setSwitchingId] = useState<string | null>(null);
  const [error, setError] = useState<string>();
  if (candidates.length === 0) return null;

  return (
    <div className="mt-2 border-t border-[var(--border-default)] pt-2">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="inline-flex items-center gap-1 text-[11px] text-[var(--text-muted)] hover:text-[var(--text-primary)]"
      >
        <History className="h-3 w-3" />
        历史/候选版本 ({candidates.length})
        {open ? <ChevronUp className="h-3 w-3" /> : <ChevronDown className="h-3 w-3" />}
      </button>
      {open && (
        <div className="mt-2 space-y-1.5 max-h-56 overflow-y-auto pr-1">
          {error && <div role="alert" className="text-xs text-rose-500">{error}</div>}
          {candidates.map((asset) => {
            const isCurrent = asset.id === currentAssetId;
            return (
              <div
                key={asset.id}
                className={`flex items-center justify-between gap-2 rounded-lg border px-2.5 py-1.5 text-[11px] ${
                  isCurrent
                    ? "border-emerald-500/40 bg-emerald-500/5"
                    : "border-[var(--border-default)] bg-[var(--bg-canvas)]"
                }`}
              >
                <div className="flex min-w-0 flex-1 items-center gap-2">
                  {kind === "image" && (
                    <img
                      src={toThumbImageUrl(asset.url, 320)}
                      alt={asset.id}
                      className="h-9 w-9 shrink-0 rounded object-cover border border-[var(--border-default)]"
                    />
                  )}
                  {kind === "audio" && (
                    <audio controls preload="none" src={asset.url} className="h-7 w-44 shrink-0" />
                  )}
                  {kind === "video" && (
                    <video preload="metadata" src={asset.url} className="h-9 w-14 shrink-0 rounded object-cover bg-black" />
                  )}
                  <div className="min-w-0">
                    <div className="truncate font-mono text-[10px] text-[var(--text-primary)]">
                      {asset.id} {asset.model ? `· ${asset.model}` : ""}
                    </div>
                    <div className="truncate text-[10px] text-[var(--text-muted)]">
                      {asset.created_at ? new Date(asset.created_at).toLocaleString() : asset.url}
                    </div>
                  </div>
                </div>
                {isCurrent ? (
                  <span className="shrink-0 rounded bg-emerald-500/15 px-2 py-0.5 text-[10px] font-medium text-emerald-600 dark:text-emerald-300">
                    当前生效
                  </span>
                ) : (
                  <button
                    type="button"
                    disabled={disabled || switchingId !== null}
                    onClick={() => {
                      setError(undefined);
                      setSwitchingId(asset.id);
                      void onSelect(nodeKey, asset.id)
                        .catch((err) => setError(err instanceof Error ? err.message : String(err)))
                        .finally(() => setSwitchingId(null));
                    }}
                    className="shrink-0 rounded border border-indigo-500/40 bg-indigo-500/10 px-2 py-0.5 text-[10px] font-medium text-indigo-600 hover:bg-indigo-500/20 dark:text-indigo-300 disabled:opacity-50"
                  >
                    {switchingId === asset.id ? "切换中..." : "设为当前"}
                  </button>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
};

export const DramaProjectHubView: React.FC<DramaProjectHubViewProps> = ({
  projectId,
  initialShotId,
  projects,
  backendProject,
  nodes,
  voices,
  isRunning,
  isSaving,
  onLoadProject,
  onDeleteProject,
  onUpdateScriptNode,
  onUpdateNodeData,
  onPersistNow,
  onRunBreakdown,
  onContinue,
  onRetryNode,
  onToggleLock,
  onSelectAssetVersion,
  onPruneUnusedAssets,
  onReplaceNodeMedia,
  onFocusNodeInCanvas,
  onOpenPlayer,
  onExportZip,
}) => {
  const [activeTab, setActiveTab] = useState<ProjectHubTab>(initialShotId ? "shots" : "overview");
  const [targetId, setTargetId] = useState<string>();
  const [deleteStorageFiles, setDeleteStorageFiles] = useState(false);
  const [pruning, setPruning] = useState(false);
  const [pruneReport, setPruneReport] = useState<{
    removed_assets: number;
    deleted_files: string[];
    skipped_referenced_files: string[];
  } | null>(null);
  const [copiedSRT, setCopiedSRT] = useState(false);
  const [confirmDeleteProjId, setConfirmDeleteProjId] = useState<string | null>(null);

  const scriptNode = useMemo(
    () => nodes.find((n) => n.type === "script") as (DramaFlowNode & { data: ScriptNodeData }) | undefined,
    [nodes],
  );
  const composerNode = useMemo(
    () => nodes.find((n) => n.type === "composer") as (DramaFlowNode & { data: ComposerNodeData }) | undefined,
    [nodes],
  );
  const charNodes = useMemo(
    () => nodes.filter((n) => n.type === "character") as Array<DramaFlowNode & { data: CharacterNodeData }>,
    [nodes],
  );
  const sceneNodes = useMemo(
    () => nodes.filter((n) => n.type === "scene") as Array<DramaFlowNode & { data: SceneNodeData }>,
    [nodes],
  );
  const shotNodes = useMemo(
    () =>
      (nodes.filter((n) => n.type === "shot") as Array<DramaFlowNode & { data: ShotNodeData }>).sort(
        (a, b) => a.data.index - b.data.index,
      ),
    [nodes],
  );

  const backendNodes = backendProject?.nodes || {};
  const assetsMap = backendProject?.assets || {};

  useEffect(() => {
    const mediaTab = activeTab === "shots" || activeTab === "tts" || activeTab === "videos";
    const id = targetId || (mediaTab && initialShotId
      ? shotNodes.find((node) => node.data.shotId === initialShotId)?.id : undefined);
    if (id) document.getElementById(`project-${activeTab}-${id}`)?.scrollIntoView({ block: "start" });
  }, [activeTab, initialShotId, shotNodes, targetId]);

  const propNodes = nodes.filter((n) => n.type === "prop") as Array<DramaFlowNode & { data: PropNodeData }>;

  const stageSummary = useMemo(() => {
    const nonNarratorChars = charNodes.filter((c) => c.data.role !== "旁白");
    const portraitsReady = nonNarratorChars.filter((c) => Boolean(c.data.portraitUrl)).length;
    const scenesReady = sceneNodes.filter((s) => Boolean(s.data.imageUrl)).length;
    const keyframesReady = shotNodes.filter((s) => Boolean(getActiveShotBranch(s.data).imageUrl)).length;
    const ttsReady = shotNodes.filter((s) => Boolean(getActiveShotBranch(s.data).audioUrl)).length;
    const videosReal = shotNodes.filter((s) => {
      const br = getActiveShotBranch(s.data);
      return br.renderMode === "video" && Boolean(br.videoUrl);
    }).length;
    const totalAssets = Object.keys(assetsMap).length;
    const activeIds = new Set<string>();
    backendProject?.characters.forEach((c) => c.portrait && activeIds.add(c.portrait));
    backendProject?.scenes.forEach((s) => s.anchor && activeIds.add(s.anchor));
    backendProject?.props?.forEach((p) => p.anchor && activeIds.add(p.anchor));
    backendProject?.shots.forEach((sh) => {
      if (sh.keyframe) activeIds.add(sh.keyframe);
      if (sh.audio) activeIds.add(sh.audio);
      if (sh.video) activeIds.add(sh.video);
      for (const id of [...(sh.candidate_keyframes || []), ...(sh.candidate_audio || []), ...(sh.candidate_videos || [])]) activeIds.add(id);
    });
    Object.values(backendNodes).forEach((st) => {
      if (st?.output && (st.status === "ready" || st.status === "degraded")) activeIds.add(st.output);
    });
    const unusedAssets = Object.keys(assetsMap).filter((id) => !activeIds.has(id)).length;
    const totalDuration = shotNodes.reduce(
      (sum, s) => sum + (s.data.actualAudioDuration || s.data.estimatedDuration || 4),
      0,
    );
    return {
      portraitsReady,
      portraitsTotal: nonNarratorChars.length,
      scenesReady,
      scenesTotal: sceneNodes.length,
      keyframesReady,
      shotsTotal: shotNodes.length,
      ttsReady,
      videosReal,
      totalAssets,
      unusedAssets,
      totalDuration,
      timelineReady: (backendProject?.timeline?.tracks?.length || 0) > 0,
    };
  }, [assetsMap, backendNodes, backendProject, charNodes, sceneNodes, shotNodes]);

  const stages: Array<{ label: string; tab: ProjectHubTab | "props"; ids: string[] }> = [
    { label: "分镜", tab: "script", ids: shotNodes.length ? [] : ["script-main"] },
    { label: "角色立绘", tab: "characters", ids: charNodes.filter(({ data }) => !data.portraitUrl && !data.silentOnly &&
      !["旁白", "narrator"].includes(data.role.trim().toLowerCase()) && !data.name.includes("旁白")).map(({ id }) => id) },
    { label: "场景锚点", tab: "scenes", ids: sceneNodes.filter(({ data }) => !data.imageUrl).map(({ id }) => id) },
    { label: "道具锚点", tab: "props", ids: propNodes.filter(({ data }) => !data.imageUrl).map(({ id }) => id) },
    { label: "分镜首帧", tab: "shots", ids: shotNodes.filter(({ data }) => !getActiveShotBranch(data).imageUrl).map(({ id }) => id) },
    { label: "配音", tab: "tts", ids: shotNodes.filter(({ data }) => !getActiveShotBranch(data).audioUrl &&
      (data.audioRoute || backendProject?.script.audio_route_default) !== "same_pass" &&
      (data.dialogue.trim() || data.sceneAction.trim())).map(({ id }) => id) },
    { label: "视频片段", tab: "videos", ids: shotNodes.filter(({ data }) => !getActiveShotBranch(data).videoUrl).map(({ id }) => id) },
    { label: "时间线", tab: "timeline", ids: shotNodes.length && !stageSummary.timelineReady ? ["timeline"] : [] },
  ];
  const missing = stages.filter(({ ids }) => ids.length);

  const next = missing[0];
  const showMissing = (item: typeof missing[number]) => {
    if (item.tab === "props") {
      onFocusNodeInCanvas(item.ids[0]);
    } else {
      setTargetId(item.ids[0]);
      setActiveTab(item.tab);
    }
  };

  const handlePrune = async () => {
    setPruning(true);
    try {
      const res = await onPruneUnusedAssets(deleteStorageFiles);
      setPruneReport(res);
    } finally {
      setPruning(false);
    }
  };

  const timelineTracks = (backendProject?.timeline?.tracks || []) as Array<Record<string, unknown>>;
  const timelineSRT = backendProject?.timeline?.srt || "";
  const jianyingDraft = backendProject?.timeline?.jianying_draft;

  const downloadTextFile = (content: string, filename: string, mime = "text/plain;charset=utf-8") => {
    const blob = new Blob([content], { type: mime });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 5000);
  };

  return (
    <div className="flex flex-1 min-h-0 overflow-hidden bg-[var(--bg-canvas)] text-[var(--text-primary)]">
      {/* 左侧工程资产分栏导航 */}
      <aside className="w-52 shrink-0 border-r border-[var(--border-default)] bg-[var(--bg-surface)] p-3 flex flex-col justify-between overflow-y-auto">
        <div className="space-y-1">
          <div className="px-2 pb-1.5 text-[11px] font-semibold uppercase tracking-wide text-[var(--text-muted)]">
            工程资产分栏
          </div>
          {TABS.map((tab) => {
            const active = activeTab === tab.id;
            const badge =
              tab.id === "characters"
                ? `${charNodes.length}`
                : tab.id === "scenes"
                  ? `${sceneNodes.length}`
                  : tab.id === "shots"
                    ? `${shotNodes.length}`
                    : tab.id === "tts"
                      ? `${stageSummary.ttsReady}/${shotNodes.length}`
                      : tab.id === "videos"
                        ? `${stageSummary.videosReal}/${shotNodes.length}`
                        : tab.id === "overview" && stageSummary.unusedAssets > 0
                          ? `${stageSummary.unusedAssets} 冗余`
                          : "";
            return (
              <button
                key={tab.id}
                type="button"
                onClick={() => { setTargetId(undefined); setActiveTab(tab.id); }}
                className={`w-full flex items-center justify-between gap-2 rounded-xl px-2.5 py-2 text-xs transition ${
                  active
                    ? "bg-indigo-600/12 font-semibold text-indigo-600 dark:text-indigo-300 border border-indigo-500/30"
                    : "text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] border border-transparent"
                }`}
              >
                <span className="flex items-center gap-2 truncate">
                  {tab.icon}
                  <span className="truncate">{tab.label}</span>
                </span>
                {badge && (
                  <span className="rounded-md bg-[var(--bg-muted)] px-1.5 py-0.5 text-[10px] font-mono text-[var(--text-muted)]">
                    {badge}
                  </span>
                )}
              </button>
            );
          })}
        </div>

        <div className="mt-4 space-y-2 border-t border-[var(--border-default)] pt-3 text-[11px]">
          <button
            type="button"
            onClick={() => void onPersistNow()}
            disabled={isSaving}
            className="flex w-full items-center justify-center gap-1.5 rounded-lg border border-[var(--border-default)] px-2.5 py-1.5 font-medium hover:bg-[var(--bg-surface-hover)] disabled:opacity-50"
          >
            {isSaving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
            立即保存工程
          </button>
          <button
            type="button"
            onClick={() => void onExportZip()}
            className="flex w-full items-center justify-center gap-1.5 rounded-lg bg-indigo-600 px-2.5 py-1.5 font-medium text-white hover:bg-indigo-500"
          >
            <FolderArchive className="h-3.5 w-3.5" />
            打包 7 目录 ZIP
          </button>
        </div>
      </aside>

      {/* 右侧工程工作区 */}
      <main className="flex-1 min-w-0 overflow-y-auto p-5 space-y-5">
        {activeTab === "overview" && (
          <div className="space-y-5 max-w-6xl">
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4">
              <div>
                <div className="flex items-center gap-2">
                  <h2 className="text-base font-semibold">{scriptNode?.data.title || projectId}</h2>
                  <span className="rounded-md bg-[var(--bg-muted)] px-2 py-0.5 font-mono text-[11px] text-[var(--text-muted)]">
                    {projectId} · rev {backendProject?.revision ?? 1}
                  </span>
                </div>
                <p className="mt-1 text-xs text-[var(--text-muted)] line-clamp-2">
                  {scriptNode?.data.outline || "暂无剧本梗概"}
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={() => onFocusNodeInCanvas("script-main")}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border-default)] px-3 py-1.5 text-xs hover:bg-[var(--bg-surface-hover)]"
                >
                  <Workflow className="h-3.5 w-3.5 text-indigo-500" />
                  进入无限画布
                </button>
                <button
                  type="button"
                  onClick={onOpenPlayer}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border-default)] px-3 py-1.5 text-xs hover:bg-[var(--bg-surface-hover)]"
                >
                  <Play className="h-3.5 w-3.5 text-emerald-500" />
                  时间线监视器
                </button>
                <button
                  type="button"
                  onClick={() => void onExportZip()}
                  className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
                >
                  <FolderArchive className="h-3.5 w-3.5" />
                  一键导出工程包 ZIP
                </button>
              </div>
            </div>

            <section aria-label="下一步" className="space-y-3 rounded-2xl border border-indigo-500/30 bg-[var(--bg-surface)] p-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <h3 className="text-sm font-semibold">下一步 · {next ? `补全${next.label}` : "检查工程产物"}</h3>
                  <p className="mt-1 text-xs text-[var(--text-muted)]">
                    {shotNodes.length ? `已拆解 ${shotNodes.length} 镜。` : "请先拆解剧本。"}
                  </p>
                </div>
                {shotNodes.length > 0 && (
                  <button type="button" disabled={isRunning} onClick={onContinue}
                    className="inline-flex items-center gap-1 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50">
                    <Play className="h-3.5 w-3.5" /> 继续制作
                  </button>
                )}
              </div>
              {missing.length > 0 && <div className="flex flex-wrap gap-2">
                {missing.map((item) => (
                  <button key={item.tab} type="button" onClick={() => showMissing(item)}
                    className="rounded-lg border border-[var(--border-default)] px-2.5 py-1.5 text-xs hover:border-indigo-500/50">
                    {item.label}缺 {item.ids.length} 项 →
                  </button>
                ))}
              </div>}
            </section>

            {/* 6 维健康度卡片 */}
            <div className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-6">
              {[
                { label: "角色立绘", val: `${stageSummary.portraitsReady}/${stageSummary.portraitsTotal}`, tab: "characters" as ProjectHubTab },
                { label: "场景锚点", val: `${stageSummary.scenesReady}/${stageSummary.scenesTotal}`, tab: "scenes" as ProjectHubTab },
                { label: "分镜首帧", val: `${stageSummary.keyframesReady}/${stageSummary.shotsTotal}`, tab: "shots" as ProjectHubTab },
                { label: "配音 TTS", val: `${stageSummary.ttsReady}/${stageSummary.shotsTotal}`, tab: "tts" as ProjectHubTab },
                { label: "实拍视频", val: `${stageSummary.videosReal}/${stageSummary.shotsTotal}`, tab: "videos" as ProjectHubTab },
                { label: "时间线装配", val: stageSummary.timelineReady ? `${stageSummary.totalDuration.toFixed(1)}s` : "未装配", tab: "timeline" as ProjectHubTab },
              ].map((stat) => (
                <button
                  key={stat.label}
                  type="button"
                  onClick={() => setActiveTab(stat.tab)}
                  className="rounded-xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-3 text-left transition hover:border-indigo-500/40"
                >
                  <div className="text-[11px] text-[var(--text-muted)]">{stat.label}</div>
                  <div className="mt-1 text-lg font-semibold font-mono">{stat.val}</div>
                </button>
              ))}
            </div>

            {/* 冗余历史物料安全清理面板 */}
            <div className="rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div>
                  <h3 className="text-sm font-semibold flex items-center gap-1.5">
                    <Layers className="h-4 w-4 text-amber-500" />
                    物料版本归档与冗余清理
                  </h3>
                  <p className="mt-0.5 text-xs text-[var(--text-muted)]">
                    当前工程共记录 <span className="font-mono font-semibold">{stageSummary.totalAssets}</span> 份资产，其中{" "}
                    <span className="font-mono font-semibold text-amber-600 dark:text-amber-400">
                      {stageSummary.unusedAssets}
                    </span>{" "}
                    份暂无素材引用。
                  </p>
                </div>
                <div className="flex flex-wrap items-center gap-3">
                  <label className="inline-flex items-center gap-1.5 text-xs text-[var(--text-secondary)]">
                    <input
                      type="checkbox"
                      checked={deleteStorageFiles}
                      onChange={(e) => setDeleteStorageFiles(e.target.checked)}
                    />
                    深度清理孤立文件（校验跨工程/图库无引用后再删除底层 /storage 文件）
                  </label>
                  <button
                    type="button"
                    disabled={pruning || stageSummary.unusedAssets === 0}
                    onClick={() => void handlePrune()}
                    className="inline-flex items-center gap-1.5 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-1.5 text-xs font-medium text-amber-700 hover:bg-amber-500/20 dark:text-amber-300 disabled:opacity-40"
                  >
                    {pruning ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
                    清理冗余物料
                  </button>
                </div>
              </div>
              {pruneReport && (
                <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300">
                  已清理 {pruneReport.removed_assets} 条工程历史资产记录；删除孤立磁盘文件 {pruneReport.deleted_files.length} 个；跳过仍被跨工程/图库引用的文件 {pruneReport.skipped_referenced_files.length} 个。
                </div>
              )}
            </div>

            {/* 多工程切换与管理区 */}
            <div className="rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 space-y-3">
              <div className="flex items-center justify-between">
                <h3 className="text-sm font-semibold">全部短剧工程 ({projects.length})</h3>
                <span className="text-[11px] text-[var(--text-muted)]">支持在此集中切换、检视进度与安全清理无用工程</span>
              </div>
              <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                {projects.map((p) => {
                  const isCurrent = p.id === projectId;
                  return (
                    <div
                      key={p.id}
                      className={`rounded-xl border p-3.5 flex flex-col justify-between gap-2.5 ${
                        isCurrent
                          ? "border-indigo-500/50 bg-indigo-500/5"
                          : "border-[var(--border-default)] bg-[var(--bg-canvas)]"
                      }`}
                    >
                      <div>
                        <div className="flex items-center justify-between gap-2">
                          <span className="truncate text-sm font-semibold">{p.title || p.id}</span>
                          {isCurrent && (
                            <span className="shrink-0 rounded-full bg-indigo-600/15 px-2 py-0.5 text-[10px] font-semibold text-indigo-600 dark:text-indigo-300">
                              当前工程
                            </span>
                          )}
                        </div>
                        <div className="mt-1 flex flex-wrap items-center gap-2 text-[11px] text-[var(--text-muted)] font-mono">
                          <span>{p.id}</span>
                          <span>· {p.shot_count ?? 0} 镜</span>
                          {typeof p.total_nodes === "number" && p.total_nodes > 0 && (
                            <span>· 节点 {p.ready_nodes ?? 0}/{p.total_nodes}</span>
                          )}
                          {typeof p.asset_count === "number" && (
                            <span>· 物料 {p.asset_count}</span>
                          )}
                          {p.has_timeline && <span className="text-emerald-600 dark:text-emerald-400">· 已有时间线</span>}
                        </div>
                        <p className="mt-1.5 line-clamp-2 text-xs text-[var(--text-secondary)]">{p.outline}</p>
                      </div>
                      <div className="flex items-center justify-between gap-2 pt-1 border-t border-[var(--border-default)]">
                        <span className="text-[10px] text-[var(--text-muted)]">
                          {p.updated_at ? new Date(p.updated_at).toLocaleString() : ""}
                        </span>
                        <div className="flex items-center gap-1.5">
                          {!isCurrent && (
                            <button
                              type="button"
                              onClick={() => void onLoadProject(p.id)}
                              className="rounded-lg border border-indigo-500/40 bg-indigo-500/10 px-2.5 py-1 text-[11px] font-medium text-indigo-600 hover:bg-indigo-500/20 dark:text-indigo-300"
                            >
                              切换进入
                            </button>
                          )}
                          {confirmDeleteProjId === p.id ? (
                            <div className="flex items-center gap-1">
                              <button
                                type="button"
                                onClick={() => {
                                  setConfirmDeleteProjId(null);
                                  void onDeleteProject(p.id);
                                }}
                                className="rounded-lg bg-rose-600 px-2 py-1 text-[11px] font-medium text-white hover:bg-rose-500"
                              >
                                确认删除
                              </button>
                              <button
                                type="button"
                                onClick={() => setConfirmDeleteProjId(null)}
                                className="rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px]"
                              >
                                取消
                              </button>
                            </div>
                          ) : (
                            <button
                              type="button"
                              onClick={() => setConfirmDeleteProjId(p.id)}
                              className="rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] text-rose-500 hover:bg-rose-500/10"
                            >
                              删除
                            </button>
                          )}
                        </div>
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>
          </div>
        )}

        {activeTab === "script" && scriptNode && (
          <div className="max-w-5xl space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-base font-semibold">剧本设定与故事节拍</h2>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  disabled={isRunning}
                  onClick={() => void onRunBreakdown()}
                  className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
                >
                  <Sparkles className="h-3.5 w-3.5" />
                  {shotNodes.length ? "重新拆解剧本" : "AI 自动拆解剧本"}
                </button>
                <button
                  type="button"
                  onClick={() => onFocusNodeInCanvas(scriptNode.id)}
                  className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-3 py-1.5 text-xs hover:bg-[var(--bg-surface-hover)]"
                >
                  <Workflow className="h-3.5 w-3.5" /> 定位画布
                </button>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-4 rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 md:grid-cols-2">
              <label className="space-y-1 text-xs">
                <span className="font-medium text-[var(--text-muted)]">剧名</span>
                <input
                  value={scriptNode.data.title}
                  onChange={(e) => onUpdateScriptNode({ title: e.target.value })}
                  className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-3 py-2 text-xs"
                />
              </label>
              <label className="space-y-1 text-xs">
                <span className="font-medium text-[var(--text-muted)]">题材类型</span>
                <input
                  value={scriptNode.data.genre}
                  onChange={(e) => onUpdateScriptNode({ genre: e.target.value })}
                  className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-3 py-2 text-xs"
                />
              </label>
              <label className="space-y-1 text-xs">
                <span className="font-medium text-[var(--text-muted)]">目标画幅</span>
                <select
                  value={scriptNode.data.aspectRatio}
                  onChange={(e) => onUpdateScriptNode({ aspectRatio: e.target.value as ScriptNodeData["aspectRatio"] })}
                  className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-3 py-2 text-xs"
                >
                  <option value="9:16">9:16 竖屏短剧</option>
                  <option value="16:9">16:9 横屏影视</option>
                  <option value="1:1">1:1 方形短片</option>
                </select>
              </label>
              <label className="space-y-1 text-xs">
                <span className="font-medium text-[var(--text-muted)]">路由策略</span>
                <select
                  value={scriptNode.data.routingPolicy}
                  onChange={(e) => onUpdateScriptNode({ routingPolicy: e.target.value as DramaRoutingPolicy })}
                  className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-3 py-2 text-xs"
                >
                  <option value="free_first">免费优先 (free_first)</option>
                  <option value="quality_first">质量优先 (quality_first)</option>
                  <option value="fast">极速出片 (fast)</option>
                </select>
              </label>
              <label className="space-y-1 text-xs md:col-span-2">
                <span className="font-medium text-[var(--text-muted)]">统一视觉画风锁定</span>
                <select
                  value={STYLE_PRESETS.includes(scriptNode.data.stylePreset) ? scriptNode.data.stylePreset : ""}
                  onChange={(e) => e.target.value && onUpdateScriptNode({ stylePreset: e.target.value })}
                  className="mb-1.5 w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-3 py-1.5 text-xs"
                >
                  <option value="">自定义画风描述...</option>
                  {STYLE_PRESETS.map((st) => (
                    <option key={st} value={st}>{st}</option>
                  ))}
                </select>
                <input
                  value={scriptNode.data.stylePreset}
                  onChange={(e) => onUpdateScriptNode({ stylePreset: e.target.value })}
                  className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-3 py-2 text-xs"
                />
              </label>
              <label className="space-y-1 text-xs md:col-span-2">
                <span className="font-medium text-[var(--text-muted)]">故事梗概 / 剧本正文</span>
                <textarea
                  rows={5}
                  value={scriptNode.data.outline}
                  onChange={(e) => onUpdateScriptNode({ outline: e.target.value })}
                  className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-3 py-2 text-xs leading-relaxed"
                />
              </label>
              {composerNode && (
                <div className="md:col-span-2 flex flex-wrap items-center gap-4 border-t border-[var(--border-default)] pt-3 text-xs">
                  <label className="flex items-center gap-2 flex-1 min-w-[220px]">
                    <span className="text-[var(--text-muted)] shrink-0">BGM 地址</span>
                    <input
                      value={composerNode.data.bgmUrl || ""}
                      onChange={(e) => onUpdateNodeData<ComposerNodeData>(composerNode.id, { bgmUrl: e.target.value })}
                      placeholder="/storage/audio/bgm.mp3"
                      className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5 text-xs"
                    />
                  </label>
                  <label className="flex items-center gap-2">
                    <span className="text-[var(--text-muted)]">BGM 音量</span>
                    <input
                      type="number"
                      step="0.05"
                      min="0"
                      max="1"
                      value={composerNode.data.bgmVolume}
                      onChange={(e) => onUpdateNodeData<ComposerNodeData>(composerNode.id, { bgmVolume: Number(e.target.value) })}
                      className="w-20 rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5 text-xs"
                    />
                  </label>
                  <label className="inline-flex items-center gap-1.5">
                    <input
                      type="checkbox"
                      checked={composerNode.data.showSubtitles}
                      onChange={(e) => onUpdateNodeData<ComposerNodeData>(composerNode.id, { showSubtitles: e.target.checked })}
                    />
                    烧录底部台词字幕
                  </label>
                </div>
              )}
            </div>

            {backendProject?.analysis?.beats && backendProject.analysis.beats.length > 0 && (
              <div className="rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 space-y-2.5">
                <h3 className="text-sm font-semibold">AI 拆解故事节拍 ({backendProject.analysis.beats.length})</h3>
                <div className="grid grid-cols-1 gap-2.5 md:grid-cols-2">
                  {backendProject.analysis.beats.map((b) => {
                    const isHighlight = backendProject.analysis?.highlight_beat_ids?.includes(b.id);
                    return (
                      <div key={b.id} className="rounded-xl border border-[var(--border-default)] bg-[var(--bg-canvas)] p-3 text-xs space-y-1">
                        <div className="flex items-center justify-between">
                          <span className="font-mono font-semibold">{b.id}</span>
                          {isHighlight && (
                            <span className="rounded-full bg-amber-500/15 px-2 py-0.5 text-[10px] font-medium text-amber-600 dark:text-amber-300">
                              高光节拍
                            </span>
                          )}
                        </div>
                        <p className="text-[var(--text-primary)]">{b.summary}</p>
                        {b.conflict && <p className="text-[11px] text-[var(--text-muted)]">冲突：{b.conflict}</p>}
                      </div>
                    );
                  })}
                </div>
              </div>
            )}
          </div>
        )}

        {activeTab === "characters" && (
          <div className="max-w-6xl space-y-4">
            <h2 className="text-base font-semibold">角色设定与定妆立绘 ({charNodes.length})</h2>
            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              {charNodes.map((node) => {
                const d = node.data;
                const nodeKey = `image.portrait:${d.charId}`;
                const st = backendNodes[nodeKey];
                const charObj = backendProject?.characters.find((c) => c.id === d.charId);
                const currentAssetId = charObj?.portrait || st?.output;
                const candidates = findMatchingAssets(assetsMap, "image", d.charId, currentAssetId);
                return (
                  <div key={node.id} id={`project-characters-${node.id}`} className="rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 space-y-3">
                    <div className="flex gap-3">
                      <div className="h-32 w-24 shrink-0 overflow-hidden rounded-xl border border-[var(--border-default)] bg-[var(--bg-canvas)] flex items-center justify-center">
                        {d.portraitUrl ? (
                          <img src={toThumbImageUrl(d.portraitUrl, 480)} alt={d.name} className="h-full w-full object-cover" />
                        ) : (
                          <User className="h-8 w-8 text-[var(--text-muted)] opacity-40" />
                        )}
                      </div>
                      <div className="min-w-0 flex-1 space-y-2">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-2">
                            <input
                              value={d.name}
                              onChange={(e) => onUpdateNodeData<CharacterNodeData>(node.id, { name: e.target.value })}
                              className="w-28 rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1 text-xs font-semibold"
                            />
                            <input
                              value={d.role}
                              onChange={(e) => onUpdateNodeData<CharacterNodeData>(node.id, { role: e.target.value })}
                              className="w-20 rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1 text-xs"
                            />
                          </div>
                          {statusBadge(st, d.status)}
                        </div>
                        <textarea
                          rows={3}
                          value={d.appearanceBible}
                          onChange={(e) => onUpdateNodeData<CharacterNodeData>(node.id, { appearanceBible: e.target.value })}
                          placeholder="外貌、发型、服饰与道具圣经..."
                          className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5 text-[11px]"
                        />
                        <div className="flex flex-wrap items-center gap-2 text-[11px]">
                          <select
                            value={d.voiceId}
                            onChange={(e) => {
                              const found = voices.find((v) => v.id === e.target.value);
                              onUpdateNodeData<CharacterNodeData>(node.id, {
                                voiceId: e.target.value,
                                voiceName: found ? found.name : e.target.value,
                              });
                            }}
                            className="max-w-[210px] rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1 text-[11px]"
                          >
                            {!voices.some((v) => v.id === d.voiceId) && (
                              <option value={d.voiceId}>{d.voiceName || d.voiceId}</option>
                            )}
                            {voices.map((v) => (
                              <option key={v.id} value={v.id}>{v.name}</option>
                            ))}
                          </select>
                          <label className="inline-flex items-center gap-1 text-[var(--text-muted)]">
                            语速
                            <input
                              type="number"
                              step="0.1"
                              min="0.5"
                              max="2"
                              value={d.speed}
                              onChange={(e) => onUpdateNodeData<CharacterNodeData>(node.id, { speed: Number(e.target.value) || 1 })}
                              className="w-14 rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-1.5 py-1 text-[11px]"
                            />
                          </label>
                        </div>
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5 pt-1">
                      <button
                        type="button"
                        disabled={isRunning || d.role === "旁白"}
                        onClick={() => void onRetryNode(nodeKey)}
                        className="inline-flex items-center gap-1 rounded-lg bg-indigo-600/15 px-2.5 py-1 text-[11px] font-medium text-indigo-600 hover:bg-indigo-600/25 dark:text-indigo-300 disabled:opacity-40"
                      >
                        <RefreshCw className="h-3 w-3" /> {d.role === "旁白" ? "旁白无需立绘" : "生成/重绘"}
                      </button>
                      <button
                        type="button"
                        onClick={() => void onToggleLock(nodeKey, !st?.locked)}
                        className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                      >
                        {st?.locked ? <Unlock className="h-3 w-3" /> : <Lock className="h-3 w-3" />}
                        {st?.locked ? "解锁" : "锁定"}
                      </button>
                      <MediaUploadButton accept="image/*" onFile={(f) => onReplaceNodeMedia(nodeKey, f)} />
                      <button
                        type="button"
                        onClick={() => onFocusNodeInCanvas(node.id)}
                        className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                      >
                        <Workflow className="h-3 w-3" /> 定位画布
                      </button>
                    </div>

                    <AssetHistoryPanel
                      nodeKey={nodeKey}
                      kind="image"
                      currentAssetId={currentAssetId}
                      candidates={candidates}
                      onSelect={onSelectAssetVersion}
                    />
                  </div>
                );
              })}
            </div>
          </div>
        )}

        {activeTab === "scenes" && (
          <div className="max-w-6xl space-y-4">
            <h2 className="text-base font-semibold">场景环境与锚点设定 ({sceneNodes.length})</h2>
            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              {sceneNodes.map((node) => {
                const d = node.data;
                const nodeKey = `image.scene:${d.sceneId}`;
                const st = backendNodes[nodeKey];
                const scObj = backendProject?.scenes.find((s) => s.id === d.sceneId);
                const currentAssetId = scObj?.anchor || st?.output;
                const candidates = findMatchingAssets(assetsMap, "image", d.sceneId, currentAssetId);
                return (
                  <div key={node.id} id={`project-scenes-${node.id}`} className="rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 space-y-3">
                    <div className="flex gap-3">
                      <div className="h-32 w-24 shrink-0 overflow-hidden rounded-xl border border-[var(--border-default)] bg-[var(--bg-canvas)] flex items-center justify-center">
                        {d.imageUrl ? (
                          <img src={toThumbImageUrl(d.imageUrl, 480)} alt={d.name} className="h-full w-full object-cover" />
                        ) : (
                          <MapPin className="h-8 w-8 text-[var(--text-muted)] opacity-40" />
                        )}
                      </div>
                      <div className="min-w-0 flex-1 space-y-2">
                        <div className="flex items-center justify-between gap-2">
                          <input
                            value={d.name}
                            onChange={(e) => onUpdateNodeData<SceneNodeData>(node.id, { name: e.target.value })}
                            className="flex-1 rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1 text-xs font-semibold"
                          />
                          {statusBadge(st, d.status)}
                        </div>
                        <textarea
                          rows={3}
                          value={d.environmentPrompt}
                          onChange={(e) => onUpdateNodeData<SceneNodeData>(node.id, { environmentPrompt: e.target.value })}
                          placeholder="环境建筑陈设与天气细节..."
                          className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5 text-[11px]"
                        />
                        <input
                          value={d.lightingStyle}
                          onChange={(e) => onUpdateNodeData<SceneNodeData>(node.id, { lightingStyle: e.target.value })}
                          placeholder="光影色调"
                          className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1 text-[11px]"
                        />
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5">
                      <button
                        type="button"
                        disabled={isRunning}
                        onClick={() => void onRetryNode(nodeKey)}
                        className="inline-flex items-center gap-1 rounded-lg bg-sky-600/15 px-2.5 py-1 text-[11px] font-medium text-sky-600 hover:bg-sky-600/25 dark:text-sky-300 disabled:opacity-40"
                      >
                        <RefreshCw className="h-3 w-3" /> 生成/重绘
                      </button>
                      <button
                        type="button"
                        onClick={() => void onToggleLock(nodeKey, !st?.locked)}
                        className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                      >
                        {st?.locked ? <Unlock className="h-3 w-3" /> : <Lock className="h-3 w-3" />}
                        {st?.locked ? "解锁" : "锁定"}
                      </button>
                      <MediaUploadButton accept="image/*" onFile={(f) => onReplaceNodeMedia(nodeKey, f)} />
                      <button
                        type="button"
                        onClick={() => onFocusNodeInCanvas(node.id)}
                        className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                      >
                        <Workflow className="h-3 w-3" /> 定位画布
                      </button>
                    </div>

                    <AssetHistoryPanel
                      nodeKey={nodeKey}
                      kind="image"
                      currentAssetId={currentAssetId}
                      candidates={candidates}
                      onSelect={onSelectAssetVersion}
                    />
                  </div>
                );
              })}
            </div>
          </div>
        )}

        {activeTab === "shots" && (
          <div className="max-w-6xl space-y-4">
            <h2 className="text-base font-semibold">分镜脚本与关键帧 ({shotNodes.length})</h2>
            <div className="space-y-3">
              {shotNodes.map((node) => {
                const d = node.data;
                const br = getActiveShotBranch(d);
                const nodeKey = `image.keyframe:${d.shotId}`;
                const st = backendNodes[nodeKey];
                const shObj = backendProject?.shots.find((s) => s.id === d.shotId);
                const currentAssetId = shObj?.keyframe || st?.output;
                const candidates = findMatchingAssets(assetsMap, "image", d.shotId, currentAssetId, shObj?.candidate_keyframes || []);

                return (
                  <div key={node.id} id={`project-shots-${node.id}`} className="rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 space-y-3">
                    <div className="flex flex-col gap-4 md:flex-row">
                      <div className="h-44 w-28 shrink-0 overflow-hidden rounded-xl border border-[var(--border-default)] bg-[var(--bg-canvas)] flex items-center justify-center">
                        {br.imageUrl ? (
                          <img src={toThumbImageUrl(br.imageUrl, 480)} alt={`第${d.index}镜`} className="h-full w-full object-cover" />
                        ) : (
                          <ImageIcon className="h-8 w-8 text-[var(--text-muted)] opacity-40" />
                        )}
                      </div>
                      <div className="min-w-0 flex-1 space-y-2">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex flex-wrap items-center gap-2 text-xs">
                            <span className="rounded-md bg-amber-500/15 px-2 py-0.5 font-semibold text-amber-600 dark:text-amber-300">
                              第 {d.index} 镜 ({d.shotId})
                            </span>
                            <select
                              value={d.speakerId}
                              onChange={(e) => onUpdateNodeData<ShotNodeData>(node.id, { speakerId: e.target.value })}
                              className="rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1 text-xs"
                            >
                              {charNodes.map((c) => (
                                <option key={c.data.charId} value={c.data.charId}>{c.data.name}</option>
                              ))}
                            </select>
                            <select
                              value={d.sceneId || ""}
                              onChange={(e) => onUpdateNodeData<ShotNodeData>(node.id, { sceneId: e.target.value })}
                              className="rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1 text-xs"
                            >
                              <option value="">不绑定场景</option>
                              {sceneNodes.map((s) => (
                                <option key={s.data.sceneId} value={s.data.sceneId}>{s.data.name}</option>
                              ))}
                            </select>
                            <input
                              value={d.shotType}
                              onChange={(e) => onUpdateNodeData<ShotNodeData>(node.id, { shotType: e.target.value })}
                              className="w-20 rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1 text-xs"
                            />
                            <input
                              value={d.cameraMove}
                              onChange={(e) => onUpdateNodeData<ShotNodeData>(node.id, { cameraMove: e.target.value })}
                              className="w-40 rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1 text-xs"
                            />
                          </div>
                          {statusBadge(st, br.keyframeStatus)}
                        </div>
                        <textarea
                          rows={2}
                          value={d.dialogue}
                          onChange={(e) => onUpdateNodeData<ShotNodeData>(node.id, { dialogue: e.target.value })}
                          placeholder="角色台词或旁白..."
                          className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5 text-xs"
                        />
                        <textarea
                          rows={2}
                          value={d.sceneAction}
                          onChange={(e) => onUpdateNodeData<ShotNodeData>(node.id, { sceneAction: e.target.value })}
                          placeholder="画面动作与构图提示词..."
                          className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5 text-[11px]"
                        />
                        <div className="flex flex-wrap items-center gap-1.5">
                          <button
                            type="button"
                            disabled={isRunning || st?.locked}
                            onClick={() => void onRetryNode(nodeKey)}
                            className="inline-flex items-center gap-1 rounded-lg bg-amber-600/15 px-2.5 py-1 text-[11px] font-medium text-amber-700 hover:bg-amber-600/25 dark:text-amber-300 disabled:opacity-40"
                          >
                            <RefreshCw className="h-3 w-3" /> {br.imageUrl ? "生成候选" : "生成首帧"}
                          </button>
                          <button
                            type="button"
                            onClick={() => void onToggleLock(nodeKey, !st?.locked)}
                            className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                          >
                            {st?.locked ? <Unlock className="h-3 w-3" /> : <Lock className="h-3 w-3" />}
                            {st?.locked ? "解锁" : "锁定"}
                          </button>
                          <MediaUploadButton accept="image/*" onFile={(f) => onReplaceNodeMedia(nodeKey, f)} />
                          <button
                            type="button"
                            onClick={() => onFocusNodeInCanvas(node.id)}
                            className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                          >
                            <Workflow className="h-3 w-3" /> 定位画布
                          </button>
                        </div>
                      </div>
                    </div>

                    <AssetHistoryPanel
                      nodeKey={nodeKey}
                      kind="image"
                      currentAssetId={currentAssetId}
                      candidates={candidates}
                      disabled={isRunning || st?.locked}
                      initiallyOpen={initialShotId === d.shotId}
                      onSelect={onSelectAssetVersion}
                    />
                  </div>
                );
              })}
            </div>
          </div>
        )}

        {activeTab === "tts" && (
          <div className="max-w-6xl space-y-4">
            <h2 className="text-base font-semibold">分镜对白配音 (TTS) ({shotNodes.length})</h2>
            <div className="space-y-3">
              {shotNodes.map((node) => {
                const d = node.data;
                const br = getActiveShotBranch(d);
                const nodeKey = `tts.line:${d.shotId}`;
                const st = backendNodes[nodeKey];
                const shObj = backendProject?.shots.find((s) => s.id === d.shotId);
                const speaker = charNodes.find((c) => c.data.charId === d.speakerId)?.data;
                const currentAssetId = shObj?.audio || st?.output;
                const candidates = findMatchingAssets(assetsMap, "audio", d.shotId, currentAssetId, shObj?.candidate_audio || []);
                const dur = d.actualAudioDuration || d.estimatedDuration || 4;

                return (
                  <div key={node.id} id={`project-tts-${node.id}`} className="rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 space-y-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-2 text-xs">
                        <span className="rounded-md bg-teal-500/15 px-2 py-0.5 font-semibold text-teal-600 dark:text-teal-300">
                          第 {d.index} 镜 · {speaker?.name || d.speakerId}
                        </span>
                        <span className="text-[11px] text-[var(--text-muted)]">
                          {speaker?.voiceName || speaker?.voiceId || "edge-tts"} · {dur.toFixed(1)}s
                        </span>
                      </div>
                      {statusBadge(st, br.audioStatus)}
                    </div>

                    <textarea
                      rows={2}
                      value={d.dialogue}
                      onChange={(e) => onUpdateNodeData<ShotNodeData>(node.id, { dialogue: e.target.value })}
                      className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5 text-xs"
                    />

                    <div className="flex flex-wrap items-center justify-between gap-3">
                      {br.audioUrl ? (
                        <audio controls preload="metadata" src={br.audioUrl} className="h-8 max-w-full flex-1 min-w-[220px]" />
                      ) : (
                        <div className="flex items-center gap-1.5 text-xs text-[var(--text-muted)]">
                          <FileAudio className="h-4 w-4" /> 尚未合成配音
                        </div>
                      )}
                      <div className="flex flex-wrap items-center gap-1.5">
                        <button
                          type="button"
                          disabled={isRunning || st?.locked}
                          onClick={() => void onRetryNode(nodeKey)}
                          className="inline-flex items-center gap-1 rounded-lg bg-teal-600/15 px-2.5 py-1 text-[11px] font-medium text-teal-700 hover:bg-teal-600/25 dark:text-teal-300 disabled:opacity-40"
                        >
                          <RefreshCw className="h-3 w-3" /> {br.audioUrl ? "生成候选" : "生成配音"}
                        </button>
                        <button
                          type="button"
                          onClick={() => void onToggleLock(nodeKey, !st?.locked)}
                          className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                        >
                          {st?.locked ? <Unlock className="h-3 w-3" /> : <Lock className="h-3 w-3" />}
                          {st?.locked ? "解锁" : "锁定"}
                        </button>
                        <MediaUploadButton accept="audio/*" onFile={(f) => onReplaceNodeMedia(nodeKey, f)} />
                        {br.audioUrl && (
                          <a
                            href={br.audioUrl}
                            download={`${d.shotId}_tts.mp3`}
                            className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                          >
                            <Download className="h-3 w-3" /> 下载
                          </a>
                        )}
                        <button
                          type="button"
                          onClick={() => onFocusNodeInCanvas(node.id)}
                          className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                        >
                          <Workflow className="h-3 w-3" /> 画布
                        </button>
                      </div>
                    </div>

                    <AssetHistoryPanel
                      nodeKey={nodeKey}
                      kind="audio"
                      currentAssetId={currentAssetId}
                      candidates={candidates}
                      disabled={isRunning || st?.locked}
                      initiallyOpen={initialShotId === d.shotId}
                      onSelect={onSelectAssetVersion}
                    />
                  </div>
                );
              })}
            </div>
          </div>
        )}

        {activeTab === "videos" && (
          <div className="max-w-6xl space-y-4">
            <h2 className="text-base font-semibold">分镜视频片段与运镜合成 ({shotNodes.length})</h2>
            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              {shotNodes.map((node) => {
                const d = node.data;
                const br = getActiveShotBranch(d);
                const nodeKey = `video.clip:${d.shotId}`;
                const st = backendNodes[nodeKey];
                const shObj = backendProject?.shots.find((s) => s.id === d.shotId);
                const currentAssetId = shObj?.video || st?.output;
                const candidates = findMatchingAssets(assetsMap, "video", d.shotId, currentAssetId, shObj?.candidate_videos || []);

                return (
                  <div key={node.id} id={`project-videos-${node.id}`} className="rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 space-y-3">
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2 text-xs">
                        <span className="rounded-md bg-violet-500/15 px-2 py-0.5 font-semibold text-violet-600 dark:text-violet-300">
                          第 {d.index} 镜
                        </span>
                        <span className="font-mono text-[11px] text-[var(--text-muted)]">
                          {br.renderMode === "video" && br.videoUrl ? br.modelUsed || "video" : "ken_burns"}
                        </span>
                      </div>
                      {statusBadge(st, br.videoStatus)}
                    </div>

                    <div className="overflow-hidden rounded-xl border border-[var(--border-default)] bg-black aspect-video flex items-center justify-center">
                      {br.renderMode === "video" && br.videoUrl ? (
                        <video controls preload="metadata" poster={br.imageUrl} src={br.videoUrl} className="h-full w-full object-contain" />
                      ) : br.imageUrl ? (
                        <div className="relative h-full w-full">
                          <img src={toThumbImageUrl(br.imageUrl, 720)} alt={`第${d.index}镜`} className="h-full w-full object-cover opacity-80" />
                          <span className="absolute bottom-2 right-2 rounded bg-black/70 px-2 py-0.5 text-[10px] text-white">
                            Ken Burns 关键帧运镜
                          </span>
                        </div>
                      ) : (
                        <Clapperboard className="h-8 w-8 text-white/30" />
                      )}
                    </div>

                    {(st?.status_note || st?.task_id) && (
                      <div className="text-[11px] text-[var(--text-muted)]">
                        {st?.task_id && <span className="mr-2 font-mono">task: {st.task_id}</span>}
                        {st?.status_note}
                      </div>
                    )}

                    <div className="flex flex-wrap items-center gap-1.5">
                      <button
                        type="button"
                        disabled={isRunning || st?.locked}
                        onClick={() => void onRetryNode(nodeKey)}
                        className="inline-flex items-center gap-1 rounded-lg bg-violet-600/15 px-2.5 py-1 text-[11px] font-medium text-violet-600 hover:bg-violet-600/25 dark:text-violet-300 disabled:opacity-40"
                      >
                        <RefreshCw className="h-3 w-3" /> {br.videoUrl ? "生成候选" : "生成视频"}
                      </button>
                      <button
                        type="button"
                        onClick={() => void onToggleLock(nodeKey, !st?.locked)}
                        className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                      >
                        {st?.locked ? <Unlock className="h-3 w-3" /> : <Lock className="h-3 w-3" />}
                        {st?.locked ? "解锁" : "锁定"}
                      </button>
                      <MediaUploadButton accept="video/*" onFile={(f) => onReplaceNodeMedia(nodeKey, f)} />
                      {br.renderMode === "video" && br.videoUrl && (
                        <a
                          href={br.videoUrl}
                          download={`${d.shotId}_video.mp4`}
                          className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                        >
                          <Download className="h-3 w-3" /> 下载 MP4
                        </a>
                      )}
                      <button
                        type="button"
                        onClick={() => onFocusNodeInCanvas(node.id)}
                        className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)]"
                      >
                        <Workflow className="h-3 w-3" /> 画布
                      </button>
                    </div>

                    <AssetHistoryPanel
                      nodeKey={nodeKey}
                      kind="video"
                      currentAssetId={currentAssetId}
                      candidates={candidates}
                      disabled={isRunning || st?.locked}
                      initiallyOpen={initialShotId === d.shotId}
                      onSelect={onSelectAssetVersion}
                    />
                  </div>
                );
              })}
            </div>
          </div>
        )}

        {activeTab === "timeline" && (
          <div className="max-w-6xl space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <h2 className="text-base font-semibold">时间线装配、字幕与剪映草稿导出</h2>
                <p className="text-xs text-[var(--text-muted)]">
                  共 {timelineTracks.length} 轨 · 总时长 {(backendProject?.timeline?.duration_sec || stageSummary.totalDuration).toFixed(1)}s
                </p>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  disabled={isRunning}
                  onClick={() => void onRetryNode("timeline.assemble")}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border-default)] px-3 py-1.5 text-xs hover:bg-[var(--bg-surface-hover)] disabled:opacity-50"
                >
                  <RefreshCw className="h-3.5 w-3.5" /> 重算时间线
                </button>
                <button
                  type="button"
                  onClick={onOpenPlayer}
                  className="inline-flex items-center gap-1.5 rounded-lg bg-emerald-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-500"
                >
                  <Play className="h-3.5 w-3.5" /> 打开监视器 / 合成成片
                </button>
                <button
                  type="button"
                  onClick={() => void onExportZip()}
                  className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
                >
                  <FolderArchive className="h-3.5 w-3.5" /> 导出全套 ZIP
                </button>
              </div>
            </div>

            <div className="overflow-x-auto rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)]">
              <table className="w-full text-left text-xs">
                <thead className="border-b border-[var(--border-default)] bg-[var(--bg-elevated)] text-[11px] text-[var(--text-muted)]">
                  <tr>
                    <th className="px-3 py-2.5">镜号</th>
                    <th className="px-3 py-2.5">起止时间</th>
                    <th className="px-3 py-2.5">渲染模式</th>
                    <th className="px-3 py-2.5">画面资源</th>
                    <th className="px-3 py-2.5">配音资源</th>
                    <th className="px-3 py-2.5">台词</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-default)]">
                  {timelineTracks.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="px-4 py-8 text-center text-[var(--text-muted)]">
                        时间线尚未装配，点击右上角「重算时间线」即可基于当前物料自动装配。
                      </td>
                    </tr>
                  ) : (
                    timelineTracks.map((tr, idx) => (
                      <tr key={String(tr.shot_id || idx)} className="hover:bg-[var(--bg-surface-hover)]">
                        <td className="px-3 py-2.5 font-mono font-semibold">#{String(tr.index ?? idx + 1)}</td>
                        <td className="px-3 py-2.5 font-mono text-[11px]">
                          {Number(tr.start_sec || 0).toFixed(1)}s → {Number(tr.end_sec || 0).toFixed(1)}s
                        </td>
                        <td className="px-3 py-2.5">
                          <span
                            className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${
                              tr.render_mode === "video"
                                ? "bg-violet-500/15 text-violet-600 dark:text-violet-300"
                                : "bg-sky-500/15 text-sky-600 dark:text-sky-300"
                            }`}
                          >
                            {String(tr.render_mode || "ken_burns")}
                          </span>
                        </td>
                        <td className="px-3 py-2.5 font-mono text-[11px] max-w-[220px] truncate">
                          {tr.visual_url ? (
                            <a href={String(tr.visual_url)} target="_blank" rel="noreferrer" className="text-indigo-500 hover:underline">
                              {String(tr.visual_url)}
                            </a>
                          ) : (
                            <span className="text-rose-500">缺失</span>
                          )}
                        </td>
                        <td className="px-3 py-2.5 font-mono text-[11px] max-w-[220px] truncate">
                          {tr.audio_url ? (
                            <a href={String(tr.audio_url)} target="_blank" rel="noreferrer" className="text-teal-500 hover:underline">
                              {String(tr.audio_url)}
                            </a>
                          ) : (
                            <span className="text-[var(--text-muted)]">无</span>
                          )}
                        </td>
                        <td className="px-3 py-2.5 max-w-xs truncate">{String(tr.dialogue || "")}</td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>

            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              <div className="rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 space-y-2.5">
                <div className="flex items-center justify-between">
                  <h3 className="text-sm font-semibold">SRT 字幕文件</h3>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      disabled={!timelineSRT}
                      onClick={() => {
                        void navigator.clipboard.writeText(timelineSRT);
                        setCopiedSRT(true);
                        window.setTimeout(() => setCopiedSRT(false), 1500);
                      }}
                      className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2.5 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40"
                    >
                      {copiedSRT ? <Check className="h-3 w-3 text-emerald-500" /> : <Copy className="h-3 w-3" />}
                      {copiedSRT ? "已复制" : "复制 SRT"}
                    </button>
                    <button
                      type="button"
                      disabled={!timelineSRT}
                      onClick={() => downloadTextFile(timelineSRT, `${projectId}.srt`)}
                      className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2.5 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40"
                    >
                      <Download className="h-3 w-3" /> 下载 .srt
                    </button>
                  </div>
                </div>
                <textarea
                  readOnly
                  rows={9}
                  value={timelineSRT || "（时间线装配后将自动生成标准 SRT 字幕）"}
                  className="w-full rounded-xl border border-[var(--border-default)] bg-[var(--bg-canvas)] p-3 font-mono text-[11px] leading-relaxed"
                />
              </div>

              <div className="rounded-2xl border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 space-y-2.5">
                <div className="flex items-center justify-between">
                  <h3 className="text-sm font-semibold">剪映草稿工程 (draft_content.json)</h3>
                  <button
                    type="button"
                    disabled={!jianyingDraft}
                    onClick={() =>
                      downloadTextFile(
                        JSON.stringify(jianyingDraft, null, 2),
                        `${projectId}_jianying_draft.json`,
                        "application/json;charset=utf-8",
                      )
                    }
                    className="inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2.5 py-1 text-[11px] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40"
                  >
                    <Download className="h-3 w-3" /> 下载草稿 JSON
                  </button>
                </div>
                <textarea
                  readOnly
                  rows={9}
                  value={
                    jianyingDraft
                      ? JSON.stringify(jianyingDraft, null, 2)
                      : "（时间线装配后将自动生成剪映多轨草稿 JSON）"
                  }
                  className="w-full rounded-xl border border-[var(--border-default)] bg-[var(--bg-canvas)] p-3 font-mono text-[11px] leading-relaxed"
                />
              </div>
            </div>
          </div>
        )}
      </main>
    </div>
  );
};
