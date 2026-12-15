import { useEffect, useRef, useState, type FormEvent } from "react";
import { createStudioVoice, type StudioVoice, type StudioVoiceChannel, type StudioVoiceKind } from "../../api/client";

export function StudioVoiceDialog({ channels, audioURL, onClose, onCreated, onConfigure, onReload }: {
  channels: StudioVoiceChannel[];
  audioURL: string;
  onClose: () => void;
  onCreated: (voice: StudioVoice) => void;
  onConfigure: () => void;
  onReload: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [provider, setProvider] = useState("");
  const [kind, setKind] = useState<StudioVoiceKind>(audioURL ? "clone" : "design");
  const [model, setModel] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [audio, setAudio] = useState(audioURL);
  const request = useRef<{ fingerprint: string; key: string; file: File | null }>(null);
  const channel = channels.find((c) => c.provider === provider) ?? channels.find((c) => c.available) ?? channels[0];
  const effectiveKind = kind === "design" && !channel?.design_models?.length ? "clone"
    : kind === "clone" && !channel?.clone_models?.length ? "design" : kind;
  const models = (effectiveKind === "clone" ? channel?.clone_models : channel?.design_models) ?? [];
  const effectiveModel = models.includes(model) ? model : models[0];
  useEffect(() => { dialog.current?.showModal(); }, []);

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!channel?.available || !effectiveModel || busy) return;
    const form = new FormData(e.currentTarget);
    const payload = {
      provider: channel.provider, model: effectiveModel, kind: effectiveKind,
      name: String(form.get("name") ?? ""), preview_text: String(form.get("preview_text") ?? ""),
      voice_prompt: String(form.get("voice_prompt") ?? ""), audio_url: effectiveKind === "clone" && !file ? audio.trim() : "",
    };
    const upload = effectiveKind === "clone" ? file : null;
    if (upload && upload.size > 8 * 1024 * 1024) { setError("参考音频最大为 8 MB"); return; }
    const fingerprint = JSON.stringify(payload);
    if (request.current?.fingerprint !== fingerprint || request.current?.file !== upload) {
      request.current = { fingerprint, key: crypto.randomUUID(), file: upload };
    }
    const { key } = request.current;
    let body: FormData | Record<string, string> = payload;
    if (upload) {
      body = new FormData();
      for (const [field, value] of Object.entries(payload)) body.append(field, value);
      body.append("audio", upload);
    }
    setBusy(true);
    setError("");
    try {
      const result = await createStudioVoice(body, key);
      onCreated(result);
      if (result.status === "failed") {
        setError(result.status_reason || "渠道未能创建音色，请检查配置或调整输入");
        request.current = null;
        return;
      }
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "创建请求失败，请使用同一表单重试");
    } finally {
      setBusy(false);
    }
  }

  return (
    <dialog ref={dialog} aria-labelledby="studio-voice-title"
      className="m-auto max-h-[85dvh] w-[min(34rem,calc(100%-2rem))] overflow-y-auto p-card rounded-2xl border z-border p-5 z-text backdrop:bg-black/55"
      onCancel={(event) => { event.preventDefault(); if (!busy) onClose(); }}>
      <form onSubmit={submit} className="space-y-4">
        <div className="flex items-center justify-between gap-3">
          <h2 id="studio-voice-title" className="text-base font-semibold">新建音色</h2>
          <button type="button" onClick={onClose} disabled={busy} className="z-ghost-btn rounded-lg px-3 py-1.5">关闭</button>
        </div>
        <p className="text-sm z-text-muted">创建音色和首次生成试听可能产生费用。完成后可在音色库查看进度。</p>
        {channels.length === 0 && <button type="button" className="z-ghost-btn rounded-lg px-3 py-2" onClick={onReload}>重新加载渠道</button>}
        {channel && <>
          <label className="block text-sm">渠道<select className="mt-1 p-input w-full rounded-lg p-2" value={channel.provider} onChange={(e) => { setProvider(e.target.value); setModel(""); }}>
            {channels.map((c) => <option key={c.provider} value={c.provider}>{c.label}{c.available ? "" : " · 待配置"}</option>)}
          </select></label>
          {!channel.available && <div className="rounded-xl p-surface p-3 text-sm" role="status">
            请先配置该渠道的凭据。
            {channel.provider === "dashscope" && <button type="button" className="z-ghost-btn ml-2 rounded-lg px-2 py-1" onClick={onConfigure}>配置百炼</button>}
          </div>}
          <label className="block text-sm">创建方式<select className="mt-1 p-input w-full rounded-lg p-2" value={effectiveKind} onChange={(e) => { setKind(e.target.value as StudioVoiceKind); setModel(""); }}>
            {!!channel.design_models?.length && <option value="design">音色设计</option>}
            {!!channel.clone_models?.length && <option value="clone">声音复刻</option>}
          </select></label>
          <label className="block text-sm">模型<select className="mt-1 p-input w-full rounded-lg p-2" value={effectiveModel ?? ""} onChange={(e) => setModel(e.target.value)}>
            {models.map((m) => <option key={m} value={m}>{m}</option>)}
          </select></label>
          <label className="block text-sm">音色名称<input name="name" maxLength={80} className="mt-1 p-input w-full rounded-lg p-2" /></label>
          {effectiveKind === "design" ? <label className="block text-sm">音色描述<textarea required name="voice_prompt" rows={3} maxLength={500} className="mt-1 p-input w-full rounded-lg p-2" /></label> : <>
            <label className="block text-sm">上传已获授权的参考音频<input type="file" accept=".wav,.mp3,.ogg,.flac" className="mt-1 block w-full text-sm" onChange={(e) => setFile(e.target.files?.[0] ?? null)} /></label>
            <label className="block text-sm">或使用公开音频直链<input type="url" value={audio} required={!file} disabled={!!file} onChange={(e) => setAudio(e.target.value)} className="mt-1 p-input w-full rounded-lg p-2" /></label>
          </>}
          <label className="block text-sm">试听台词<input name="preview_text" maxLength={100} className="mt-1 p-input w-full rounded-lg p-2" placeholder="留空时使用默认试听台词" /></label>
        </>}
        {error && <p role="alert" className="rounded-lg border z-pill-danger p-2 text-sm">{error}</p>}
        <button type="submit" disabled={!channel?.available || !effectiveModel || busy} className="z-primary-btn w-full rounded-xl px-4 py-2.5 text-sm disabled:opacity-50">
          {busy ? "正在提交…" : "创建音色"}
        </button>
      </form>
    </dialog>
  );
}
