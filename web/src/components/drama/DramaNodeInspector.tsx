import {
  ArrowDown,
  ArrowUp,
  Copy,
  ExternalLink,
  Film,
  Image as ImageIcon,
  Layers,
  MessageSquare,
  Mic,
  Play,
  RefreshCw,
  ScrollText,
  Sparkles,
  Trash2,
  Upload,
  Video,
  Wand2,
} from "lucide-react";
import React, { useState } from "react";
import {
  cacheDramaMedia,
  createUserAssetBundle,
  updateUserAsset,
  type DramaCapabilities,
  type VoiceDescriptor,
} from "../../api/client";
import { cloneVoiceForCharacter, designVoiceForCharacter } from "../../lib/dramaClientActions";
import {
  BUILTIN_VOICE_OPTIONS,
  CAMERA_MOTIONS,
  getActiveShotBranch,
  STYLE_PRESETS,
  type AudioImportNodeData,
  type CharacterNodeData,
  type ComposerNodeData,
  type DramaFlowNode,
  type SceneNodeData,
  type ScriptNodeData,
  type ShotNodeData,
} from "../../lib/dramaPresets";
import { toThumbImageUrl } from "../../lib/mediaUrl";
import { resolveMuseScopeContext } from "../../lib/museWorkspace";
import { useDramaCanvasStore } from "../../stores/dramaCanvasStore";

interface DramaNodeInspectorProps {
  selectedNode: DramaFlowNode | undefined;
  capabilities: DramaCapabilities | null;
  voices: VoiceDescriptor[];
  museAvailable?: boolean;
  onRunBreakdown: () => void;
  hasShots: boolean;
  onOpenShotAssets: (shotId: string) => void;
  onGenerateCharacter: (nodeId: string) => void;
  onGenerateScene: (nodeId: string) => void;
  onGenerateShotAudio: (nodeId: string) => void;
  onGenerateShotKeyframe: (nodeId: string) => void;
  onGenerateShotVideo: (nodeId: string) => void;
  onOpenMuseRefine?: (nodeId: string) => void;
  onTranscribeAudio: (nodeId: string) => void;
  onOpenPlayer: () => void;
  onExportVideo: () => void;
  onExportZip: () => void;
}

function fileToDataUrl(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onloadend = () => resolve(String(r.result || ""));
    r.onerror = () => reject(r.error);
    r.readAsDataURL(file);
  });
}

export const DramaNodeInspector: React.FC<DramaNodeInspectorProps> = ({
  selectedNode,
  capabilities,
  voices,
  museAvailable,
  onRunBreakdown,
  hasShots,
  onOpenShotAssets,
  onGenerateCharacter,
  onGenerateScene,
  onGenerateShotAudio,
  onGenerateShotKeyframe,
  onGenerateShotVideo,
  onOpenMuseRefine,
  onTranscribeAudio,
  onOpenPlayer,
  onExportVideo,
  onExportZip,
}) => {
  const {
    projectId,
    backendProject,
    nodes,
    updateNodeData,
    removeNode,
    duplicateShotNode,
    moveShotOrder,
    switchShotVersionBranch,
  } = useDramaCanvasStore();

  const scriptNode = nodes.find((n) => n.type === "script") as
    | (DramaFlowNode & { data: ScriptNodeData })
    | undefined;

  const openInStudio = (
    target: "image" | "video",
    opts: {
      shotIndex?: number;
      shotId?: string;
      seriesId?: string;
      episodeId?: string;
      roleName?: string;
      prompt?: string;
      imageUrl?: string;
      audioUrl?: string;
      workId?: string;
    },
  ) => {
    const params = new URLSearchParams();
    if (projectId) params.set("project", projectId);
    if (opts.seriesId?.trim()) params.set("series", opts.seriesId.trim());
    if (opts.episodeId?.trim()) params.set("episode", opts.episodeId.trim());
    if (opts.shotId?.trim()) params.set("shot_id", opts.shotId.trim());
    if (opts.shotIndex && opts.shotIndex > 0) params.set("shot", String(opts.shotIndex));
    if (opts.roleName?.trim()) params.set("role", opts.roleName.trim());
    if (opts.prompt?.trim()) params.set("prompt", opts.prompt.trim().slice(0, 600));
    if (opts.imageUrl?.trim() && !opts.imageUrl.trim().startsWith("data:")) {
      params.set("image", opts.imageUrl.trim());
    }
    if (opts.audioUrl?.trim() && !opts.audioUrl.trim().startsWith("data:")) {
      params.set("audio", opts.audioUrl.trim());
    }
    if (opts.workId?.trim()) params.set("work", opts.workId.trim());
    const qs = params.toString();
    window.location.hash = qs ? `#/${target}?${qs}` : `#/${target}`;
  };

  const [voiceDesignOpen, setVoiceDesignOpen] = useState(false);
  const [voiceDesignPrompt, setVoiceDesignPrompt] = useState("成熟磁性低沉男性配音，富有戏剧张力");
  const [voiceBusy, setVoiceBusy] = useState(false);
  const [voiceMsg, setVoiceMsg] = useState<string | null>(null);
  const [vaultSyncBusy, setVaultSyncBusy] = useState(false);
  const [vaultSyncMsg, setVaultSyncMsg] = useState<string | null>(null);
  const [cloneTargetCharId, setCloneTargetCharId] = useState("");
  const imageProviders = Object.entries(capabilities?.image.providers || {}).sort((a, b) => a[0].localeCompare(b[0]));
  const videoProviders = Object.entries(capabilities?.video.providers || {}).sort((a, b) => a[0].localeCompare(b[0]));

  if (!selectedNode) {
    return (
      <div className="flex h-full flex-col items-center justify-center p-6 text-center text-xs text-[var(--text-muted)]">
        <ScrollText className="mb-2 h-8 w-8 opacity-40" />
        点击画布中的任意节点，即可在此微调提示词、音色、机位运镜、A/B 分支与局部重生成。
      </div>
    );
  }

  const characters = nodes.filter((n) => n.type === "character") as Array<DramaFlowNode & { data: CharacterNodeData }>;
  const scenes = nodes.filter((n) => n.type === "scene") as Array<DramaFlowNode & { data: SceneNodeData }>;
  const shots = (nodes.filter((n) => n.type === "shot") as Array<DramaFlowNode & { data: ShotNodeData }>).sort(
    (a, b) => a.data.index - b.data.index,
  );

  if (selectedNode.type === "script") {
    const d = selectedNode.data;
    return (
      <div className="space-y-3 p-4 text-xs">
        <div className="flex items-center justify-between">
          <span className="font-semibold text-sm">剧本总纲配置</span>
          <span className="rounded bg-indigo-500/10 px-2 py-0.5 text-[10px] text-indigo-500">源节点</span>
        </div>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">短剧剧名</span>
          <input
            type="text"
            value={d.title}
            onChange={(e) => updateNodeData<ScriptNodeData>(selectedNode.id, { title: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
          />
        </label>

        <div className="grid grid-cols-2 gap-2">
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">题材</span>
            <input
              type="text"
              value={d.genre}
              onChange={(e) => updateNodeData<ScriptNodeData>(selectedNode.id, { genre: e.target.value })}
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
            />
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">画幅比例</span>
            <select
              value={d.aspectRatio}
              onChange={(e) =>
                updateNodeData<ScriptNodeData>(selectedNode.id, {
                  aspectRatio: e.target.value as ScriptNodeData["aspectRatio"],
                })
              }
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
            >
              <option value="9:16">9:16 竖屏短剧</option>
              <option value="16:9">16:9 横屏影视</option>
              <option value="1:1">1:1 方形画幅</option>
            </select>
          </label>
        </div>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">全片视觉画风锁</span>
          <select
            value={STYLE_PRESETS.includes(d.stylePreset) ? d.stylePreset : "custom"}
            onChange={(e) => {
              if (e.target.value !== "custom") {
                updateNodeData<ScriptNodeData>(selectedNode.id, { stylePreset: e.target.value });
              }
            }}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
          >
            {STYLE_PRESETS.map((s) => (
              <option key={s} value={s}>
                {s.split(" (")[0]}
              </option>
            ))}
            {!STYLE_PRESETS.includes(d.stylePreset) && <option value="custom">自定义风格</option>}
          </select>
        </label>

        <div className="grid grid-cols-2 gap-2">
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">生图模型覆盖</span>
            <select
              value={d.imageModelOverride || ""}
              onChange={(e) => updateNodeData<ScriptNodeData>(selectedNode.id, { imageModelOverride: e.target.value || undefined })}
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
            >
              <option value="auto">auto · 从可用生图模型随机</option>
                {imageProviders.map((entry) => (
                  <optgroup key={entry[0]} label={entry[0] + (entry[1].available ? " · 可用" : " · 未配置")}>
                    {(entry[1].models || []).map((model) => (
                      <option key={model} value={model} disabled={!entry[1].available}>{model}</option>
                    ))}
                  </optgroup>
                ))}
                {imageProviders.length === 0 && <option value="flux-schnell">FLUX.1-schnell</option>}
              </select>
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">视频模型覆盖</span>
            <select
              value={d.videoModelOverride || ""}
              onChange={(e) => updateNodeData<ScriptNodeData>(selectedNode.id, { videoModelOverride: e.target.value || undefined })}
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
            >
              <option value="auto">auto · 从可用视频模型随机</option>
                {videoProviders.map((entry) => (
                  <optgroup key={entry[0]} label={entry[0] + (entry[1].available ? " · 可用" : " · 未配置")}>
                    {(entry[1].models || []).map((model) => (
                      <option key={model} value={model} disabled={!entry[1].available}>{model}</option>
                    ))}
                  </optgroup>
                ))}
                {videoProviders.length === 0 && <option value="muse-video">Meta Muse Video</option>}
              </select>
          </label>
        </div>

        <div className="grid grid-cols-2 gap-2">
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">全局负向提示词</span>
            <input
              type="text"
              value={d.negativePrompt || ""}
              onChange={(e) => updateNodeData<ScriptNodeData>(selectedNode.id, { negativePrompt: e.target.value })}
              placeholder="blurry, distorted face..."
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
            />
          </label>
          <div className="grid grid-cols-2 gap-1.5">
            <label className="block space-y-1">
              <span className="text-[11px] text-[var(--text-muted)]">默认音画路由</span>
              <select
                value={d.audioRouteDefault || "hybrid"}
                onChange={(e) => updateNodeData<ScriptNodeData>(selectedNode.id, { audioRouteDefault: e.target.value })}
                className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-1.5 py-1.5"
              >
                <option value="hybrid">hybrid 混合</option>
                <option value="separate">separate 配音</option>
                <option value="same_pass">same_pass 原声</option>
              </select>
            </label>
            <label className="block space-y-1">
              <span className="text-[11px] text-[var(--text-muted)]">首帧抽卡数</span>
              <select
                value={d.keyframeCandidates || 1}
                onChange={(e) => updateNodeData<ScriptNodeData>(selectedNode.id, { keyframeCandidates: Number(e.target.value) })}
                className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-1.5 py-1.5"
              >
                <option value={1}>1 张</option>
                <option value={2}>2 张</option>
                <option value={3}>3 张</option>
                <option value={4}>4 张</option>
              </select>
            </label>
          </div>
        </div>

        {(d.seriesId || d.episodeNumber || d.collectionId || d.outlineSpec?.novel_source) && (
          <div className="rounded-lg border border-indigo-500/30 bg-indigo-500/5 px-2.5 py-1.5 text-[10px] text-indigo-700 dark:text-indigo-300 space-y-0.5">
            <div className="font-semibold">
              剧集与合集归属 {d.seriesId ? `· ${d.seriesId}` : ""} {d.episodeNumber ? `· 第${d.episodeNumber}集` : ""}
            </div>
            {d.collectionId && <div>资产合集：{d.collectionId}</div>}
            {d.outlineSpec?.novel_source && <div>改编来源：{d.outlineSpec.novel_source} {d.outlineSpec.chapter_range ? `(${d.outlineSpec.chapter_range})` : ""}</div>}
          </div>
        )}

        {(d.lockedImageModel || d.lockedVideoModel) && (
          <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/5 px-2.5 py-1.5 text-[10px] text-emerald-700 dark:text-emerald-300 space-y-0.5">
            <div className="font-semibold">项目单渠道已锁定（防止跨镜头画风漂移）</div>
            {d.lockedImageModel && <div>生图：{d.lockedImageProvider || "auto"} / {d.lockedImageModel}</div>}
            {d.lockedVideoModel && <div>视频：{d.lockedVideoProvider || "auto"} / {d.lockedVideoModel}</div>}
          </div>
        )}

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">故事大纲 / 剧本梗概</span>
          <textarea
            rows={5}
            value={d.outline}
            onChange={(e) => updateNodeData<ScriptNodeData>(selectedNode.id, { outline: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] p-2.5 leading-relaxed"
          />
        </label>

        <button
          type="button"
          onClick={onRunBreakdown}
          disabled={d.status === "running"}
          className="w-full inline-flex items-center justify-center gap-1.5 rounded-lg bg-indigo-600 py-2 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
        >
          <Sparkles className="h-3.5 w-3.5" />
          {hasShots ? "重新拆解角色、场景与分镜" : "AI 导演自动拆解角色/场景与分镜"}
        </button>
      </div>
    );
  }

  if (selectedNode.type === "character") {
    const d = selectedNode.data;
    const mergedVoiceList = [
      ...voices
        .filter((v) => v.provider === "custom")
        .map((v) => ({
          id: v.id,
          name: `⭐ ${v.name} (系统克隆库${v.available === false ? " · 需云端Key复刻" : ""})`,
          engine: "edge-tts" as CharacterNodeData["voiceEngine"],
        })),
      ...BUILTIN_VOICE_OPTIONS,
      ...voices
        .filter((v) => v.provider !== "custom" && !BUILTIN_VOICE_OPTIONS.some((b) => b.id === v.id))
        .map((v) => ({
          id: v.id,
          name: `${v.name} (${v.provider === "siliconflow" ? "硅基CosyVoice2" : v.provider === "dashscope" ? "百炼CosyVoice" : v.provider})`,
          engine: (v.provider as CharacterNodeData["voiceEngine"]) || "edge-tts",
        })),
    ];

    return (
      <div className="space-y-3 p-4 text-xs">
        <div className="flex items-center justify-between">
          <span className="font-semibold text-sm">角色锚点属性</span>
          <button
            type="button"
            onClick={() => removeNode(selectedNode.id)}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-rose-500 hover:bg-rose-500/10"
          >
            <Trash2 className="h-3.5 w-3.5" />
            删除
          </button>
        </div>

        <div className="grid grid-cols-2 gap-2">
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">角色名</span>
            <input
              type="text"
              value={d.name}
              onChange={(e) => updateNodeData<CharacterNodeData>(selectedNode.id, { name: e.target.value })}
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
            />
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">剧组定位</span>
            <input
              type="text"
              value={d.role}
              onChange={(e) => updateNodeData<CharacterNodeData>(selectedNode.id, { role: e.target.value })}
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
            />
          </label>
        </div>

        <label className="flex items-center justify-between rounded-lg border border-[var(--border-default)] bg-[var(--bg-muted)] px-2.5 py-1.5 cursor-pointer">
          <div>
            <div className="text-[11px] font-medium">哑角红线（Silent Only）</div>
            <div className="text-[10px] text-[var(--text-muted)]">开启后质检门严禁该角色出现开口台词或说话口型</div>
          </div>
          <input
            type="checkbox"
            checked={Boolean(d.silentOnly)}
            onChange={(e) => updateNodeData<CharacterNodeData>(selectedNode.id, { silentOnly: e.target.checked })}
            className="h-4 w-4 accent-amber-600"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">外貌/穿搭视觉圣经（跨镜一致性基准）</span>
          <textarea
            rows={4}
            value={d.appearanceBible}
            onChange={(e) => updateNodeData<CharacterNodeData>(selectedNode.id, { appearanceBible: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] p-2 leading-relaxed"
          />
        </label>

        {d.portraitUrl && (
          <div className="overflow-hidden rounded-lg border border-[var(--border-default)] bg-black/20">
            <img src={toThumbImageUrl(d.portraitUrl, 720)} alt={d.name} decoding="async" className="max-h-52 w-full object-cover" />
          </div>
        )}

        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => onGenerateCharacter(selectedNode.id)}
            disabled={d.status === "running"}
            className="flex-1 inline-flex items-center justify-center gap-1 rounded-lg bg-violet-600 py-2 font-medium text-white hover:bg-violet-500 disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${d.status === "running" ? "animate-spin" : ""}`} />
            {d.portraitUrl ? "重绘定妆锚点图" : "生成定妆锚点图"}
          </button>
          <label className="cursor-pointer inline-flex items-center gap-1 rounded-lg border border-[var(--border-default)] px-2.5 py-2 hover:bg-[var(--bg-surface-hover)]">
            <Upload className="h-3.5 w-3.5" />
            上传
            <input
              type="file"
              accept="image/*"
              className="hidden"
              onChange={async (e) => {
                const f = e.target.files?.[0];
                if (!f) return;
                const dataUrl = await fileToDataUrl(f);
                const cached = await cacheDramaMedia({ data_url: dataUrl, category: "images" }).catch(() => ({
                  local_url: dataUrl,
                }));
                updateNodeData<CharacterNodeData>(selectedNode.id, { portraitUrl: cached.local_url, status: "ready" });
              }}
            />
          </label>
        </div>

        <button
          type="button"
          onClick={() =>
            openInStudio("image", {
              roleName: d.name,
              prompt: d.appearanceBible || d.name,
            })
          }
          className="w-full inline-flex items-center justify-center gap-1.5 rounded-lg border border-[var(--border-default)] py-1.5 text-[11px] font-medium text-indigo-600 dark:text-indigo-400 hover:bg-[var(--bg-surface-hover)] cursor-pointer"
          title="携带当前工程与角色上下文跳转到图像工坊精创"
        >
          <ExternalLink className="h-3 w-3" />
          <span>在图像工坊精创角色图</span>
        </button>

        <div className="flex items-center gap-2">
          <button
            type="button"
            disabled={vaultSyncBusy}
            onClick={async () => {
              setVaultSyncBusy(true);
              setVaultSyncMsg(null);
              try {
                const metaJson = JSON.stringify({
                  appearance: d.appearanceBible,
                  voice_id: d.voiceId,
                  role_name: d.name,
                  ref_images: d.refImages,
                });
                if (d.vaultAssetId) {
                  await updateUserAsset(d.vaultAssetId, {
                    title: d.name,
                    content: d.appearanceBible,
                    cover_url: d.portraitUrl || "",
                    meta_json: metaJson,
                  });
                  setVaultSyncMsg("已同步更新至资产库");
                } else {
                  const res = await createUserAssetBundle({
                    primary: {
                      type: "character",
                      sub_type: "role_card",
                      title: d.name,
                      content: d.appearanceBible,
                      cover_url: d.portraitUrl || "",
                      meta_json: metaJson,
                      source: "drama_studio",
                      source_ref_id: selectedNode.id,
                    },
                    attachments: d.portraitUrl
                      ? [{ type: "image", sub_type: "character_ref", title: `${d.name} 定妆照`, url: d.portraitUrl, is_cover: true }]
                      : [],
                  });
                  updateNodeData<CharacterNodeData>(selectedNode.id, { vaultAssetId: res.asset.id });
                  setVaultSyncMsg(`已入库 (${res.asset.id.slice(0, 10)})`);
                }
              } catch (err) {
                setVaultSyncMsg(err instanceof Error ? err.message : "同步失败");
              } finally {
                setVaultSyncBusy(false);
              }
            }}
            className="w-full inline-flex items-center justify-center gap-1 rounded-lg border border-indigo-500/40 bg-indigo-500/10 py-1.5 text-[11px] font-medium text-indigo-600 dark:text-indigo-300 hover:bg-indigo-500/20 disabled:opacity-50"
          >
            {d.vaultAssetId ? "同步角色更新回资产库 v2" : "存为资产库 v2 复合角色资产"}
          </button>
        </div>
        {vaultSyncMsg && <div className="text-[10px] text-emerald-600 dark:text-emerald-400">{vaultSyncMsg}</div>}

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">专属配音音色</span>
          <select
            value={d.voiceId}
            onChange={(e) => {
              const chosen = mergedVoiceList.find((v) => v.id === e.target.value);
              updateNodeData<CharacterNodeData>(selectedNode.id, {
                voiceId: e.target.value,
                voiceName: chosen?.name || e.target.value,
                voiceEngine: chosen?.engine || "edge-tts",
              });
            }}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
          >
            {mergedVoiceList.map((v) => (
              <option key={v.id} value={v.id}>
                {v.name}
              </option>
            ))}
          </select>
        </label>

        <div className="grid grid-cols-2 gap-2">
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">语速 ({d.speed}x)</span>
            <input
              type="range"
              min="0.7"
              max="1.5"
              step="0.05"
              value={d.speed}
              onChange={(e) => updateNodeData<CharacterNodeData>(selectedNode.id, { speed: Number(e.target.value) })}
              className="w-full"
            />
          </label>
          <div className="flex items-end">
            <button
              type="button"
              onClick={() => setVoiceDesignOpen((v) => !v)}
              className="w-full inline-flex items-center justify-center gap-1 rounded-lg border border-[var(--border-default)] py-1.5 hover:bg-[var(--bg-surface-hover)]"
            >
              <Wand2 className="h-3.5 w-3.5 text-amber-500" />
              CosyVoice 定制音色
            </button>
          </div>
        </div>

        {voiceDesignOpen && (
          <div className="space-y-2 rounded-lg border border-[var(--border-default)] bg-[var(--bg-muted)] p-2.5">
            <div className="text-[11px] font-medium">描述理想音色（需百炼 Key）</div>
            <textarea
              rows={2}
              value={voiceDesignPrompt}
              onChange={(e) => setVoiceDesignPrompt(e.target.value)}
              className="w-full rounded border border-[var(--border-default)] bg-[var(--bg-surface)] p-1.5"
            />
            {voiceMsg && <div className="text-[10px] text-amber-600">{voiceMsg}</div>}
            <button
              type="button"
              disabled={voiceBusy || !capabilities?.tts?.voice_design_available}
              onClick={async () => {
                setVoiceBusy(true);
                setVoiceMsg(null);
                try {
                  const vid = await designVoiceForCharacter(selectedNode.id, voiceDesignPrompt);
                  setVoiceMsg(`定制音色已绑定: ${vid}`);
                } catch (err) {
                  setVoiceMsg(err instanceof Error ? err.message : String(err));
                } finally {
                  setVoiceBusy(false);
                }
              }}
              className="w-full rounded bg-amber-600 py-1.5 text-white hover:bg-amber-500 disabled:opacity-50"
            >
              {capabilities?.tts?.voice_design_available ? "生成并绑定音色" : "请先配置百炼 Key"}
            </button>
          </div>
        )}
      </div>
    );
  }

  if (selectedNode.type === "scene") {
    const d = selectedNode.data;
    return (
      <div className="space-y-3 p-4 text-xs">
        <div className="flex items-center justify-between">
          <span className="font-semibold text-sm">场景环境锚点</span>
          <button
            type="button"
            onClick={() => removeNode(selectedNode.id)}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-rose-500 hover:bg-rose-500/10"
          >
            <Trash2 className="h-3.5 w-3.5" />
            删除
          </button>
        </div>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">场景名称</span>
          <input
            type="text"
            value={d.name}
            onChange={(e) => updateNodeData<SceneNodeData>(selectedNode.id, { name: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">空间布置与氛围描述</span>
          <textarea
            rows={4}
            value={d.environmentPrompt}
            onChange={(e) => updateNodeData<SceneNodeData>(selectedNode.id, { environmentPrompt: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] p-2 leading-relaxed"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">光影色调设定</span>
          <input
            type="text"
            value={d.lightingStyle}
            onChange={(e) => updateNodeData<SceneNodeData>(selectedNode.id, { lightingStyle: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
          />
        </label>

        {d.imageUrl && (
          <img src={toThumbImageUrl(d.imageUrl, 720)} alt={d.name} decoding="async" className="max-h-48 w-full rounded-lg border border-[var(--border-default)] object-cover" />
        )}

        <button
          type="button"
          onClick={() => onGenerateScene(selectedNode.id)}
          disabled={d.status === "running"}
          className="w-full inline-flex items-center justify-center gap-1.5 rounded-lg bg-sky-600 py-2 font-medium text-white hover:bg-sky-500 disabled:opacity-50"
        >
          <ImageIcon className="h-3.5 w-3.5" />
          {d.imageUrl ? "重绘空镜锚点图" : "生成空镜锚点图"}
        </button>

        <button
          type="button"
          onClick={() =>
            openInStudio("image", {
              roleName: d.name,
              prompt: d.environmentPrompt || d.name,
            })
          }
          className="w-full inline-flex items-center justify-center gap-1.5 rounded-lg border border-[var(--border-default)] py-1.5 text-[11px] font-medium text-indigo-600 dark:text-indigo-400 hover:bg-[var(--bg-surface-hover)] cursor-pointer"
          title="携带当前工程与场景上下文跳转到图像工坊精创"
        >
          <ExternalLink className="h-3 w-3" />
          <span>在图像工坊精创场景图</span>
        </button>

        <button
          type="button"
          disabled={vaultSyncBusy}
          onClick={async () => {
            setVaultSyncBusy(true);
            setVaultSyncMsg(null);
            try {
              const metaJson = JSON.stringify({
                visual_anchors: d.visualAnchors,
                lighting_variant: d.lightingVariant || d.lightingStyle,
              });
              if (d.vaultAssetId) {
                await updateUserAsset(d.vaultAssetId, {
                  title: d.name,
                  content: d.environmentPrompt,
                  cover_url: d.imageUrl || "",
                  meta_json: metaJson,
                });
                setVaultSyncMsg("已同步场景更新至资产库");
              } else {
                const res = await createUserAssetBundle({
                  primary: {
                    type: "scene",
                    sub_type: "location",
                    title: d.name,
                    content: d.environmentPrompt,
                    cover_url: d.imageUrl || "",
                    meta_json: metaJson,
                    source: "drama_studio",
                    source_ref_id: selectedNode.id,
                  },
                  attachments: d.imageUrl
                    ? [{ type: "image", sub_type: "scene_ref", title: `${d.name} 空景图`, url: d.imageUrl, is_cover: true }]
                    : [],
                });
                updateNodeData<SceneNodeData>(selectedNode.id, { vaultAssetId: res.asset.id });
                setVaultSyncMsg(`场景已入库 (${res.asset.id.slice(0, 10)})`);
              }
            } catch (err) {
              setVaultSyncMsg(err instanceof Error ? err.message : "同步失败");
            } finally {
              setVaultSyncBusy(false);
            }
          }}
          className="w-full inline-flex items-center justify-center gap-1 rounded-lg border border-indigo-500/40 bg-indigo-500/10 py-1.5 text-[11px] font-medium text-indigo-600 dark:text-indigo-300 hover:bg-indigo-500/20 disabled:opacity-50"
        >
          {d.vaultAssetId ? "同步场景更新回资产库 v2" : "存为资产库 v2 复合场景资产"}
        </button>
        {vaultSyncMsg && <div className="text-[10px] text-emerald-600 dark:text-emerald-400">{vaultSyncMsg}</div>}
      </div>
    );
  }

  if (selectedNode.type === "prop") {
    const d = selectedNode.data;
    return (
      <div className="space-y-3 p-4 text-xs">
        <div className="flex items-center justify-between">
          <span className="font-semibold text-sm">关键道具锚点</span>
          <button
            type="button"
            onClick={() => removeNode(selectedNode.id)}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-rose-500 hover:bg-rose-500/10"
          >
            <Trash2 className="h-3.5 w-3.5" />
            删除
          </button>
        </div>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">道具名称</span>
          <input
            type="text"
            value={d.name}
            onChange={(e) => updateNodeData<typeof d>(selectedNode.id, { name: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">视觉外观提示词</span>
          <textarea
            rows={3}
            value={d.visualPrompt}
            onChange={(e) => updateNodeData<typeof d>(selectedNode.id, { visualPrompt: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] p-2 leading-relaxed"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">尺度与材质约束 (Scale Note)</span>
          <input
            type="text"
            value={d.scaleNote || ""}
            onChange={(e) => updateNodeData<typeof d>(selectedNode.id, { scaleNote: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">跨镜连续性锁 (Continuity Lock)</span>
          <input
            type="text"
            value={d.continuityLock || ""}
            onChange={(e) => updateNodeData<typeof d>(selectedNode.id, { continuityLock: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
          />
        </label>

        {d.imageUrl && (
          <img src={toThumbImageUrl(d.imageUrl, 720)} alt={d.name} decoding="async" className="max-h-48 w-full rounded-lg border border-[var(--border-default)] object-cover" />
        )}

        <button
          type="button"
          onClick={() => {
            void useDramaCanvasStore.getState().retrySingleNode(`image.prop:${d.propId}`).catch(() => {});
          }}
          disabled={d.status === "running"}
          className="w-full inline-flex items-center justify-center gap-1.5 rounded-lg bg-orange-600 py-2 font-medium text-white hover:bg-orange-500 disabled:opacity-50"
        >
          <ImageIcon className="h-3.5 w-3.5" />
          {d.imageUrl ? "重绘道具锚点图" : "生成道具锚点图"}
        </button>

        <button
          type="button"
          disabled={vaultSyncBusy}
          onClick={async () => {
            setVaultSyncBusy(true);
            setVaultSyncMsg(null);
            try {
              const metaJson = JSON.stringify({
                scale_note: d.scaleNote,
                state_variants: d.stateVariants,
                continuity_lock: d.continuityLock,
              });
              if (d.vaultAssetId) {
                await updateUserAsset(d.vaultAssetId, {
                  title: d.name,
                  content: d.visualPrompt,
                  cover_url: d.imageUrl || "",
                  meta_json: metaJson,
                });
                setVaultSyncMsg("已同步道具更新至资产库");
              } else {
                const res = await createUserAssetBundle({
                  primary: {
                    type: "prop",
                    sub_type: "narrative_prop",
                    title: d.name,
                    content: d.visualPrompt,
                    cover_url: d.imageUrl || "",
                    meta_json: metaJson,
                    source: "drama_studio",
                    source_ref_id: selectedNode.id,
                  },
                  attachments: d.imageUrl
                    ? [{ type: "image", sub_type: "prop_ref", title: `${d.name} 道具锚点图`, url: d.imageUrl, is_cover: true }]
                    : [],
                });
                updateNodeData<typeof d>(selectedNode.id, { vaultAssetId: res.asset.id });
                setVaultSyncMsg(`道具已入库 (${res.asset.id.slice(0, 10)})`);
              }
            } catch (err) {
              setVaultSyncMsg(err instanceof Error ? err.message : "同步失败");
            } finally {
              setVaultSyncBusy(false);
            }
          }}
          className="w-full inline-flex items-center justify-center gap-1 rounded-lg border border-indigo-500/40 bg-indigo-500/10 py-1.5 text-[11px] font-medium text-indigo-600 dark:text-indigo-300 hover:bg-indigo-500/20 disabled:opacity-50"
        >
          {d.vaultAssetId ? "同步道具更新回资产库 v2" : "存为资产库 v2 道具资产"}
        </button>
        {vaultSyncMsg && <div className="text-[10px] text-emerald-600 dark:text-emerald-400">{vaultSyncMsg}</div>}
      </div>
    );
  }

  if (selectedNode.type === "shot") {
    const d = selectedNode.data;
    const branch = getActiveShotBranch(d);
    return (
      <div className="space-y-3 p-4 text-xs">
        <div className="flex items-center justify-between">
          <span className="font-semibold text-sm">第 #{d.index} 镜分镜属性</span>
          <div className="flex items-center gap-1">
            <button
              type="button"
              title="上移镜头"
              onClick={() => moveShotOrder(selectedNode.id, "up")}
              className="rounded p-1 hover:bg-[var(--bg-surface-hover)]"
            >
              <ArrowUp className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              title="下移镜头"
              onClick={() => moveShotOrder(selectedNode.id, "down")}
              className="rounded p-1 hover:bg-[var(--bg-surface-hover)]"
            >
              <ArrowDown className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              title="复制克隆镜头"
              onClick={() => duplicateShotNode(selectedNode.id)}
              className="rounded p-1 hover:bg-[var(--bg-surface-hover)]"
            >
              <Copy className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              title="删除镜头"
              onClick={() => removeNode(selectedNode.id)}
              className="rounded p-1 text-rose-500 hover:bg-rose-500/10"
            >
              <Trash2 className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>

        {d.versions.length > 1 && <div className="rounded-lg border border-[var(--border-default)] bg-[var(--bg-muted)] p-2">
          <div className="mb-1.5 flex items-center justify-between">
            <span className="text-[11px] font-medium">A/B 平行实验版本</span>
          </div>
          <div className="flex flex-wrap gap-1">
            {d.versions.map((ver) => (
              <button
                key={ver.id}
                type="button"
                onClick={() => switchShotVersionBranch(selectedNode.id, ver.id)}
                className={`rounded px-2 py-0.5 text-[11px] ${
                  ver.id === branch.id
                    ? "bg-amber-500 text-white font-medium"
                    : "bg-[var(--bg-surface)] text-[var(--text-secondary)]"
                }`}
              >
                {ver.label}
              </button>
            ))}
          </div>
        </div>}

        <div className="grid grid-cols-2 gap-2">
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">主讲/出场角色</span>
            <select
              value={d.speakerId}
              onChange={(e) => updateNodeData<ShotNodeData>(selectedNode.id, { speakerId: e.target.value })}
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
            >
              {characters.map((ch) => (
                <option key={ch.id} value={ch.data.charId}>
                  {ch.data.name}
                </option>
              ))}
            </select>
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">所在场景</span>
            <select
              value={d.sceneId || ""}
              onChange={(e) => updateNodeData<ShotNodeData>(selectedNode.id, { sceneId: e.target.value || undefined })}
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
            >
              <option value="">不限定场景</option>
              {scenes.map((sc) => (
                <option key={sc.id} value={sc.data.sceneId}>
                  {sc.data.name}
                </option>
              ))}
            </select>
          </label>
        </div>

        <div className="grid grid-cols-2 gap-2">
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">景别</span>
            <select
              value={d.shotType}
              onChange={(e) => updateNodeData<ShotNodeData>(selectedNode.id, { shotType: e.target.value })}
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
            >
              <option value="全景">全景</option>
              <option value="中景">中景</option>
              <option value="特写">特写</option>
              <option value="过肩">过肩</option>
            </select>
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">转场衔接</span>
            <select
              value={d.transition}
              onChange={(e) =>
                updateNodeData<ShotNodeData>(selectedNode.id, {
                  transition: e.target.value as ShotNodeData["transition"],
                })
              }
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
            >
              <option value="crossfade">叠化淡入 (Crossfade)</option>
              <option value="cut">硬切 (Cut)</option>
              <option value="dip_black">黑场过渡 (Dip Black)</option>
            </select>
          </label>
        </div>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">镜头运动</span>
          <select
            value={d.cameraMove}
            onChange={(e) => updateNodeData<ShotNodeData>(selectedNode.id, { cameraMove: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
          >
            {CAMERA_MOTIONS.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>
        </label>

        {d.dialogueLines?.length ? (
          <section className="space-y-1.5" aria-label="分镜对白">
            <h4 className="text-[11px] text-[var(--text-muted)]">分镜对白 · 通过 MCP 编辑</h4>
            <ol className="divide-y divide-[var(--border-default)] rounded-lg border border-[var(--border-default)] px-2">
              {d.dialogueLines.map((line, index) => {
                const speaker = nodes.find((node) => node.type === "character" && node.data.charId === line.speaker_id);
                return (
                  <li key={index} className="space-y-1 py-2">
                    <p className="text-[11px] text-[var(--text-muted)]">
                      {speaker?.type === "character" ? speaker.data.name : line.speaker_id}
                    </p>
                    <p className="whitespace-pre-wrap break-words">{line.text}</p>
                  </li>
                );
              })}
            </ol>
          </section>
        ) : (
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">台词 / 旁白（决定真实时长与字幕）</span>
            <textarea
              rows={2}
              value={d.dialogue}
              onChange={(e) => updateNodeData<ShotNodeData>(selectedNode.id, { dialogue: e.target.value })}
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] p-2"
            />
          </label>
        )}

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">画面动作与构图提示词</span>
          <textarea
            rows={3}
            value={d.sceneAction}
            onChange={(e) => updateNodeData<ShotNodeData>(selectedNode.id, { sceneAction: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] p-2"
          />
        </label>

        <div className="grid grid-cols-2 gap-2">
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">镜头声轨路由</span>
            <select
              value={d.dialogueLines?.length ? "separate" : d.audioRoute || ""}
              disabled={Boolean(d.dialogueLines?.length)}
              onChange={(e) => updateNodeData<ShotNodeData>(selectedNode.id, { audioRoute: e.target.value || undefined })}
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
            >
              <option value="">跟随工程默认</option>
              <option value="separate">separate（独立 TTS）</option>
              <option value="same_pass">same_pass（视频原生音画）</option>
            </select>
          </label>
          <label className="block space-y-1">
            <span className="text-[11px] text-[var(--text-muted)]">站位走位调度 (Blocking)</span>
            <input
              type="text"
              value={d.blockingNote || ""}
              onChange={(e) => updateNodeData<ShotNodeData>(selectedNode.id, { blockingNote: e.target.value })}
              placeholder="主角站左侧面向窗"
              className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2 py-1.5"
            />
          </label>
        </div>

        <label className="block space-y-1">
          <span className="text-[11px] text-[var(--text-muted)]">跨镜视觉承接备注</span>
          <input
            type="text"
            value={d.continuityNotes || ""}
            onChange={(e) => updateNodeData<ShotNodeData>(selectedNode.id, { continuityNotes: e.target.value })}
            placeholder="例如：延续上一镜角色黑风衣与桌上的合同"
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] px-2.5 py-1.5"
          />
        </label>

        {branch.audioUrl && (
          <audio src={branch.audioUrl} controls preload="metadata" className="h-8 w-full" />
        )}

        <div className="grid grid-cols-3 gap-1.5 pt-1">
          <button
            type="button"
            onClick={() => onGenerateShotAudio(selectedNode.id)}
            disabled={branch.audioLocked || branch.audioStatus === "running"}
            className="inline-flex items-center justify-center gap-1 rounded-lg border border-[var(--border-default)] py-1.5 font-medium hover:bg-[var(--bg-surface-hover)] disabled:opacity-50"
          >
            <Mic className="h-3.5 w-3.5 text-emerald-500" />
            {branch.audioUrl ? "配音候选" : "配音"}
          </button>
          <button
            type="button"
            onClick={() => onGenerateShotKeyframe(selectedNode.id)}
            disabled={branch.keyframeLocked || branch.keyframeStatus === "running"}
            className="inline-flex items-center justify-center gap-1 rounded-lg border border-[var(--border-default)] py-1.5 font-medium hover:bg-[var(--bg-surface-hover)] disabled:opacity-50"
          >
            <ImageIcon className="h-3.5 w-3.5 text-indigo-500" />
            {branch.imageUrl ? "首帧候选" : "首帧"}
          </button>
          <button
            type="button"
            onClick={() => onGenerateShotVideo(selectedNode.id)}
            disabled={branch.videoStatus === "running"}
            className="inline-flex items-center justify-center gap-1 rounded-lg bg-amber-600 py-1.5 font-medium text-white hover:bg-amber-500 disabled:opacity-50"
          >
            <Video className="h-3.5 w-3.5" />
            {branch.videoUrl ? "视频候选" : "出片"}
          </button>
        </div>

        <button type="button" onClick={() => onOpenShotAssets(d.shotId)}
          className="w-full rounded-lg border border-[var(--border-default)] py-1.5 hover:bg-[var(--bg-surface-hover)]">
          查看分镜素材版本
        </button>

        {(() => {
          const shotMuseScope = resolveMuseScopeContext({
            scopeType: "drama_episode",
            seriesId: scriptNode?.data.seriesId || backendProject?.series_id,
            projectId,
            projectTitle: scriptNode?.data.title || backendProject?.script.title,
            episodeNumber: scriptNode?.data.episodeNumber || backendProject?.episode_number,
            shotId: d.shotId,
            shotIndex: d.index,
          });
          const isMuseChannelPreferred = Boolean(
            museAvailable ||
              (branch.modelUsed || "").toLowerCase().includes("muse") ||
              (scriptNode?.data.lockedVideoProvider || "") === "meta_muse" ||
              (scriptNode?.data.videoModelOverride || "").toLowerCase().includes("muse") ||
              (scriptNode?.data.allowedVideoProviders || []).includes("meta_muse")
          );
          return (
            <>
              {onOpenMuseRefine && (
                <div className="space-y-1.5">
                  <button
                    type="button"
                    onClick={() => onOpenMuseRefine(selectedNode.id)}
                    className={`w-full inline-flex items-center justify-center gap-1.5 rounded-lg py-1.5 px-2.5 text-[11px] font-medium cursor-pointer transition-colors ${
                      isMuseChannelPreferred
                        ? "border border-violet-500/50 bg-violet-600 text-white hover:bg-violet-500 shadow-xs"
                        : "border border-violet-500/35 bg-violet-500/10 text-violet-700 dark:text-violet-300 hover:bg-violet-500/20"
                    }`}
                    title={
                      shotMuseScope
                        ? `在短剧画布内直接拉起 Muse 旁聊精修（作用域 ${shotMuseScope.scopeKey} / 镜头 ${d.shotId}），定稿自动回写本分镜`
                        : "在短剧画布内直接拉起 Muse 旁聊精修，定稿自动回写本分镜"
                    }
                  >
                    <MessageSquare className="h-3.5 w-3.5" />
                    <span>Muse 旁聊精修</span>
                    {branch.videoUrl ? (
                      <span className="px-1.5 py-0.2 rounded-full bg-white/15 text-[9px]">
                        基于当前片
                      </span>
                    ) : null}
                  </button>
                  {shotMuseScope && (
                    <div
                      className="flex items-center justify-between gap-1.5 rounded-md border border-[var(--border-default)] bg-[var(--bg-muted)] px-2 py-1 text-[10px] text-[var(--text-muted)]"
                      title={`Muse 隔离目录：${shotMuseScope.sandboxDir}`}
                    >
                      <span className="truncate font-mono">{shotMuseScope.scopeKey}</span>
                      <span className="shrink-0 font-mono text-violet-600 dark:text-violet-400">
                        {d.shotId}
                      </span>
                    </div>
                  )}
                </div>
              )}

              <div className="grid grid-cols-2 gap-1.5">
                <button
                  type="button"
                  onClick={() => {
                    const speakerNode = nodes.find(
                      (n) => n.type === "character" && (n.data as CharacterNodeData).charId === d.speakerId,
                    );
                    const speakerName = speakerNode ? (speakerNode.data as CharacterNodeData).name : undefined;
                    openInStudio("image", {
                      shotIndex: d.index,
                      roleName: speakerName,
                      prompt: d.sceneAction || d.dialogue,
                    });
                  }}
                  className="inline-flex items-center justify-center gap-1 rounded-lg border border-[var(--border-default)] py-1.5 text-[11px] font-medium text-indigo-600 dark:text-indigo-400 hover:bg-[var(--bg-surface-hover)] cursor-pointer"
                  title="携带当前工程与镜头号跳转到图像工坊"
                >
                  <ExternalLink className="h-3 w-3" />
                  <span>去图片工坊</span>
                </button>
                <button
                  type="button"
                  onClick={() => {
                    const speakerNode = nodes.find(
                      (n) => n.type === "character" && (n.data as CharacterNodeData).charId === d.speakerId,
                    );
                    const speakerName = speakerNode ? (speakerNode.data as CharacterNodeData).name : undefined;
                    openInStudio("video", {
                      seriesId: shotMuseScope?.seriesId,
                      episodeId: shotMuseScope?.episodeId,
                      shotId: d.shotId,
                      shotIndex: d.index,
                      roleName: speakerName,
                      prompt: d.polishedVideoPrompt || d.sceneAction || d.dialogue,
                      imageUrl: branch.imageUrl,
                      audioUrl: branch.audioUrl,
                      workId: branch.videoTaskId,
                    });
                  }}
                  className="inline-flex items-center justify-center gap-1 rounded-lg border border-[var(--border-default)] py-1.5 text-[11px] font-medium text-amber-600 dark:text-amber-400 hover:bg-[var(--bg-surface-hover)] cursor-pointer"
                  title="携带当前工程、隔离作用域、镜头号与首帧图跳转到视频工坊"
                >
                  <ExternalLink className="h-3 w-3" />
                  <span>去视频工坊</span>
                </button>
              </div>
            </>
          );
        })()}
      </div>
    );
  }

  if (selectedNode.type === "audioImport") {
    const d = selectedNode.data;
    return (
      <div className="space-y-3 p-4 text-xs">
        <div className="flex items-center justify-between">
          <span className="font-semibold text-sm">参考音频 / Whisper 转写</span>
          <button
            type="button"
            onClick={() => removeNode(selectedNode.id)}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-rose-500 hover:bg-rose-500/10"
          >
            <Trash2 className="h-3.5 w-3.5" />
            删除
          </button>
        </div>

        <label className="cursor-pointer flex items-center justify-center gap-1.5 rounded-lg border border-dashed border-[var(--border-strong)] py-3 hover:bg-[var(--bg-surface-hover)]">
          <Upload className="h-4 w-4 text-teal-500" />
          上传本地 MP3 / WAV / M4A
          <input
            type="file"
            accept="audio/*"
            className="hidden"
            onChange={async (e) => {
              const f = e.target.files?.[0];
              if (!f) return;
              const dataUrl = await fileToDataUrl(f);
              const cached = await cacheDramaMedia({ data_url: dataUrl, category: "audio" }).catch(() => ({
                local_url: dataUrl,
              }));
              updateNodeData<AudioImportNodeData>(selectedNode.id, {
                title: f.name,
                sourceAudioUrl: cached.local_url,
                status: "ready",
              });
            }}
          />
        </label>

        {d.sourceAudioUrl && <audio src={d.sourceAudioUrl} controls preload="metadata" className="h-8 w-full" />}

        <button
          type="button"
          onClick={() => onTranscribeAudio(selectedNode.id)}
          disabled={!d.sourceAudioUrl || d.status === "running"}
          className="w-full inline-flex items-center justify-center gap-1.5 rounded-lg bg-teal-600 py-2 font-medium text-white hover:bg-teal-500 disabled:opacity-50"
        >
          <Sparkles className="h-3.5 w-3.5" />
          Whisper 转写并写入剧本大纲
        </button>

        {d.transcript && (
          <textarea
            rows={4}
            value={d.transcript}
            onChange={(e) => updateNodeData<AudioImportNodeData>(selectedNode.id, { transcript: e.target.value })}
            className="w-full rounded-lg border border-[var(--border-default)] bg-[var(--bg-input)] p-2"
          />
        )}

        {characters.length > 0 && d.sourceAudioUrl && (
          <div className="space-y-1.5 rounded-lg border border-[var(--border-default)] bg-[var(--bg-muted)] p-2.5">
            <div className="text-[11px] font-medium">声音复刻绑定到角色（需百炼 Key）</div>
            <select
              value={cloneTargetCharId || characters[0].id}
              onChange={(e) => setCloneTargetCharId(e.target.value)}
              className="w-full rounded border border-[var(--border-default)] bg-[var(--bg-surface)] px-2 py-1"
            >
              {characters.map((ch) => (
                <option key={ch.id} value={ch.id}>
                  {ch.data.name}
                </option>
              ))}
            </select>
            <button
              type="button"
              disabled={!capabilities?.tts?.voice_clone_available}
              onClick={async () => {
                const targetId = cloneTargetCharId || characters[0].id;
                try {
                  await cloneVoiceForCharacter(targetId, d.sourceAudioUrl!, "drama");
                } catch {
                  /* error stored or handled */
                }
              }}
              className="w-full rounded bg-indigo-600 py-1.5 text-white disabled:opacity-50"
            >
              复刻音色并绑定角色
            </button>
          </div>
        )}
      </div>
    );
  }

  // Composer node inspector
  const comp = selectedNode.data as ComposerNodeData;
  return (
    <div className="space-y-3 p-4 text-xs">
      <div className="font-semibold text-sm">成片合流输出台</div>

      <div className="rounded-lg border border-[var(--border-default)] bg-[var(--bg-muted)] p-2.5 space-y-1">
        <div className="flex justify-between">
          <span className="text-[var(--text-muted)]">时间轴镜头数</span>
          <span className="font-semibold">{shots.length} 镜</span>
        </div>
        <div className="flex justify-between">
          <span className="text-[var(--text-muted)]">预估成片总长</span>
          <span className="font-mono font-semibold">
            {shots.reduce((sum, s) => sum + (s.data.actualAudioDuration || s.data.estimatedDuration), 0).toFixed(1)}s
          </span>
        </div>
      </div>

      <label className="flex items-center justify-between rounded-lg border border-[var(--border-default)] px-2.5 py-2">
        <span>硬烧录中文字幕</span>
        <input
          type="checkbox"
          checked={comp.showSubtitles}
          onChange={(e) => updateNodeData<ComposerNodeData>(selectedNode.id, { showSubtitles: e.target.checked })}
        />
      </label>

      <div className="space-y-1.5 rounded-lg border border-[var(--border-default)] p-2.5">
        <div className="flex items-center justify-between">
          <span className="text-[11px] text-[var(--text-muted)]">背景配乐 BGM ({Math.round(comp.bgmVolume * 100)}%)</span>
          <label className="cursor-pointer text-[11px] text-indigo-500 hover:underline">
            上传音乐
            <input
              type="file"
              accept="audio/*"
              className="hidden"
              onChange={async (e) => {
                const f = e.target.files?.[0];
                if (!f) return;
                const dataUrl = await fileToDataUrl(f);
                const cached = await cacheDramaMedia({ data_url: dataUrl, category: "audio" }).catch(() => ({
                  local_url: dataUrl,
                }));
                updateNodeData<ComposerNodeData>(selectedNode.id, { bgmUrl: cached.local_url });
              }}
            />
          </label>
        </div>
        <input
          type="range"
          min="0"
          max="0.8"
          step="0.02"
          value={comp.bgmVolume}
          onChange={(e) => updateNodeData<ComposerNodeData>(selectedNode.id, { bgmVolume: Number(e.target.value) })}
          className="w-full"
        />
        {comp.bgmUrl && <audio src={comp.bgmUrl} controls preload="metadata" className="h-8 w-full" />}
      </div>

      <button
        type="button"
        onClick={onOpenPlayer}
        className="w-full inline-flex items-center justify-center gap-1.5 rounded-lg bg-emerald-600 py-2 font-medium text-white hover:bg-emerald-500"
      >
        <Play className="h-3.5 w-3.5" />
        打开多轨同步预览器
      </button>
      <button
        type="button"
        onClick={onExportVideo}
        className="w-full inline-flex items-center justify-center gap-1.5 rounded-lg border border-[var(--border-default)] py-2 font-medium hover:bg-[var(--bg-surface-hover)]"
      >
        <Film className="h-3.5 w-3.5 text-emerald-500" />
        导出单文件完整成片
      </button>
      <button
        type="button"
        onClick={onExportZip}
        className="w-full inline-flex items-center justify-center gap-1.5 rounded-lg border border-[var(--border-default)] py-2 font-medium hover:bg-[var(--bg-surface-hover)]"
      >
        <Layers className="h-3.5 w-3.5 text-sky-500" />
        打包完整工程 ZIP（含剪映草稿）
      </button>
    </div>
  );
};
