#!/usr/bin/env python3
"""
Lightweight FFmpeg HTTP render sidecar for ai-web-free Short Drama Studio.
Zero third-party Python dependencies (Python 3 stdlib only).

Endpoints:
  GET  /health  -> service & ffmpeg readiness probe
  POST /render  -> render DramaTimeline JSON into normalized H.264 + AAC MP4 (-14 LUFS)
"""

from __future__ import annotations

import base64
import json
import os
import re
import shutil
import subprocess
import tempfile
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple


DEFAULT_PORT = int(os.environ.get("RENDER_SIDECAR_PORT") or os.environ.get("PORT") or "8090")
DEFAULT_FPS = 30
MAX_REQUEST_BYTES = 64 * 1024 * 1024


def aspect_ratio_to_resolution(aspect_ratio: str) -> Tuple[int, int]:
    ar = (aspect_ratio or "").strip()
    if ar == "16:9":
        return 1920, 1080
    if ar == "1:1":
        return 1080, 1080
    return 1080, 1920


def probe_ffmpeg_binary() -> Tuple[bool, str]:
    ffmpeg_bin = shutil.which("ffmpeg")
    if not ffmpeg_bin:
        return False, ""
    try:
        proc = subprocess.run(
            [ffmpeg_bin, "-version"],
            capture_output=True,
            text=True,
            timeout=5,
            check=False,
        )
        first_line = (proc.stdout or proc.stderr or "").splitlines()[0] if (proc.stdout or proc.stderr) else ""
        return proc.returncode == 0, first_line.strip()
    except Exception:
        return False, ""


def probe_has_audio_stream(media_path: str) -> bool:
    ffprobe_bin = shutil.which("ffprobe")
    if not ffprobe_bin:
        return False
    try:
        proc = subprocess.run(
            [
                ffprobe_bin,
                "-v",
                "error",
                "-select_streams",
                "a",
                "-show_entries",
                "stream=codec_type",
                "-of",
                "csv=p=0",
                media_path,
            ],
            capture_output=True,
            text=True,
            timeout=10,
            check=False,
        )
        return proc.returncode == 0 and bool((proc.stdout or "").strip())
    except Exception:
        return False


def decode_data_url(raw: str) -> Tuple[bytes, str]:
    rest = raw[len("data:") :]
    comma = rest.find(",")
    if comma <= 0:
        raise ValueError("malformed data URL")
    meta = rest[:comma]
    payload = rest[comma + 1 :]
    if ";base64" not in meta:
        raise ValueError("only base64 data URLs are supported")
    mime = meta.split(";", 1)[0].strip().lower()
    data = base64.b64decode(payload.strip())
    ext = ".bin"
    if "png" in mime:
        ext = ".png"
    elif "jpeg" in mime or "jpg" in mime:
        ext = ".jpg"
    elif "webp" in mime:
        ext = ".webp"
    elif "mp4" in mime:
        ext = ".mp4"
    elif "webm" in mime:
        ext = ".webm"
    elif "wav" in mime:
        ext = ".wav"
    elif "mpeg" in mime or "mp3" in mime:
        ext = ".mp3"
    elif "ogg" in mime:
        ext = ".ogg"
    return data, ext


def resolve_media_url(url: str, gateway_base_url: str = "") -> str:
    trimmed = (url or "").strip()
    if not trimmed:
        return ""
    if trimmed.startswith(("http://", "https://", "data:")):
        return trimmed
    if trimmed.startswith("/"):
        base = (gateway_base_url or os.environ.get("GATEWAY_BASE_URL") or "").strip().rstrip("/")
        if base:
            return base + trimmed
    return trimmed


def fetch_media_to_file(
    raw_url: str,
    dest_dir: Path,
    stem: str,
    default_ext: str,
    gateway_base_url: str = "",
) -> Optional[Path]:
    resolved = resolve_media_url(raw_url, gateway_base_url)
    if not resolved:
        return None

    if resolved.startswith("data:"):
        data, ext = decode_data_url(resolved)
        out = dest_dir / f"{stem}{ext if ext != '.bin' else default_ext}"
        out.write_bytes(data)
        return out

    if resolved.startswith(("http://", "https://")):
        parsed = urllib.parse.urlparse(resolved)
        ext = Path(parsed.path).suffix or default_ext
        out = dest_dir / f"{stem}{ext}"
        req = urllib.request.Request(
            resolved,
            headers={"User-Agent": "ai-web-free-render-sidecar/1.0"},
        )
        with urllib.request.urlopen(req, timeout=60) as resp:
            data = resp.read()
        if not data:
            raise ValueError(f"empty media response from {resolved}")
        out.write_bytes(data)
        return out

    # Local path (allowed only if file exists and ALLOW_LOCAL_PATHS=true or inside temp)
    p = Path(resolved)
    if p.exists() and p.is_file():
        allow_local = os.environ.get("ALLOW_LOCAL_PATHS", "true").lower() in ("1", "true", "yes")
        if allow_local:
            ext = p.suffix or default_ext
            out = dest_dir / f"{stem}{ext}"
            shutil.copyfile(p, out)
            return out

    raise ValueError(f"cannot resolve media URL: {raw_url}")


def build_ken_burns_filter(width: int, height: int, duration: float, fps: int, index: int, camera_move: str = "") -> str:
    frames = max(1, int(round(duration * fps)))
    move_lower = (camera_move or "").lower()
    zoom_in = (index % 2 == 0)
    if "pull" in move_lower or "后拉" in move_lower:
        zoom_in = False
    elif "push" in move_lower or "缓推" in move_lower:
        zoom_in = True

    if zoom_in:
        z_expr = "min(zoom+0.0008,1.12)"
    else:
        z_expr = f"max(1.12-on*{0.12/frames:.6f},1.0)"

    x_expr = "iw/2-(iw/zoom/2)"
    if "pan" in move_lower or "横移" in move_lower:
        x_expr = f"(iw-iw/zoom)*on/{frames}"

    return (
        f"scale={width*2}:{height*2}:force_original_aspect_ratio=increase,"
        f"crop={width*2}:{height*2},"
        f"zoompan=z='{z_expr}':x='{x_expr}':y='ih/2-(ih/zoom/2)':d={frames}:s={width}x{height}:fps={fps},"
        f"setsar=1,format=yuv420p"
    )


def build_video_scale_filter(width: int, height: int, fps: int) -> str:
    return (
        f"fps={fps},"
        f"scale={width}:{height}:force_original_aspect_ratio=increase,"
        f"crop={width}:{height},"
        f"setsar=1,format=yuv420p"
    )


def escape_ffmpeg_subtitle_path(path: Path) -> str:
    # FFmpeg filtergraph requires escaping backslashes, colons, and single quotes
    s = str(path.resolve()).replace("\\", "/")
    s = s.replace(":", "\\:")
    s = s.replace("'", "\\'")
    return s


def build_segment_ffmpeg_cmd(
    *,
    ffmpeg_bin: str,
    visual_path: Optional[Path],
    audio_path: Optional[Path],
    output_path: Path,
    render_mode: str,
    duration: float,
    width: int,
    height: int,
    fps: int,
    index: int,
    camera_move: str = "",
    audio_route: str = "",
    in_sec: float = 0.0,
    video_has_audio: bool = False,
) -> List[str]:
    dur = max(0.5, float(duration or 4.0))
    cmd: List[str] = [ffmpeg_bin, "-y"]

    is_video = render_mode == "video" and visual_path is not None and visual_path.suffix.lower() in (
        ".mp4",
        ".webm",
        ".mov",
        ".mkv",
    )

    if visual_path is None:
        # Fallback solid dark slate frame if visual missing
        cmd.extend(["-f", "lavfi", "-i", f"color=c=0x09090b:s={width}x{height}:r={fps}:d={dur:.3f}"])
        v_filter = "setsar=1,format=yuv420p"
    elif is_video:
        if in_sec > 0:
            cmd.extend(["-ss", f"{in_sec:.3f}"])
        cmd.extend(["-stream_loop", "-1", "-i", str(visual_path)])
        v_filter = build_video_scale_filter(width, height, fps)
    else:
        cmd.extend(["-loop", "1", "-i", str(visual_path)])
        v_filter = build_ken_burns_filter(width, height, dur, fps, index, camera_move)

    use_separate_audio = audio_path is not None and audio_route != "same_pass"
    use_video_audio = is_video and video_has_audio and (audio_route == "same_pass" or audio_path is None)

    if use_separate_audio:
        cmd.extend(["-i", str(audio_path)])
        filter_complex = (
            f"[0:v]{v_filter}[vout];"
            f"[1:a]aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo,apad,atrim=0:{dur:.3f}[aout]"
        )
        cmd.extend(["-filter_complex", filter_complex, "-map", "[vout]", "-map", "[aout]"])
    elif use_video_audio:
        filter_complex = (
            f"[0:v]{v_filter}[vout];"
            f"[0:a]aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo,apad,atrim=0:{dur:.3f}[aout]"
        )
        cmd.extend(["-filter_complex", filter_complex, "-map", "[vout]", "-map", "[aout]"])
    else:
        cmd.extend(["-f", "lavfi", "-i", f"anullsrc=r=48000:cl=stereo:d={dur:.3f}"])
        filter_complex = f"[0:v]{v_filter}[vout];[1:a]atrim=0:{dur:.3f}[aout]"
        cmd.extend(["-filter_complex", filter_complex, "-map", "[vout]", "-map", "[aout]"])

    cmd.extend(
        [
            "-t",
            f"{dur:.3f}",
            "-c:v",
            "libx264",
            "-preset",
            "veryfast",
            "-crf",
            "20",
            "-pix_fmt",
            "yuv420p",
            "-c:a",
            "aac",
            "-b:a",
            "192k",
            "-ar",
            "48000",
            "-ac",
            "2",
            str(output_path),
        ]
    )
    return cmd


def build_final_assembly_cmd(
    *,
    ffmpeg_bin: str,
    concat_list_path: Path,
    output_path: Path,
    bgm_path: Optional[Path] = None,
    bgm_volume: float = 0.22,
    srt_path: Optional[Path] = None,
    loudnorm: bool = True,
) -> List[str]:
    cmd: List[str] = [ffmpeg_bin, "-y", "-f", "concat", "-safe", "0", "-i", str(concat_list_path)]

    has_bgm = bgm_path is not None
    if has_bgm:
        cmd.extend(["-stream_loop", "-1", "-i", str(bgm_path)])

    v_chain = "[0:v]"
    v_label = "0:v"
    filter_parts: List[str] = []

    if srt_path is not None:
        esc = escape_ffmpeg_subtitle_path(srt_path)
        filter_parts.append(
            f"[0:v]subtitles='{esc}':force_style='FontSize=20,PrimaryColour=&H00FFFFFF,OutlineColour=&H00000000,Outline=2,MarginV=48'[vsub]"
        )
        v_label = "[vsub]"

    if has_bgm:
        vol = max(0.0, min(1.0, float(bgm_volume if bgm_volume is not None else 0.22)))
        filter_parts.append(
            f"[1:a]aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo,volume={vol:.3f}[bgm]"
        )
        filter_parts.append(
            "[0:a][bgm]amix=inputs=2:duration=first:dropout_transition=2:normalize=0[amixed]"
        )
        a_src = "[amixed]"
    else:
        a_src = "[0:a]"

    if loudnorm:
        filter_parts.append(
            f"{a_src}loudnorm=I=-14:TP=-1.5:LRA=11,aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo[aout]"
        )
        a_label = "[aout]"
    else:
        a_label = "0:a" if a_src == "[0:a]" else a_src

    if filter_parts:
        cmd.extend(["-filter_complex", ";".join(filter_parts)])
        if srt_path is not None:
            cmd.extend(["-map", v_label])
        else:
            cmd.extend(["-map", "0:v"])
        cmd.extend(["-map", a_label])
    else:
        cmd.extend(["-map", "0:v", "-map", "0:a"])

    cmd.extend(
        [
            "-c:v",
            "libx264",
            "-preset",
            "veryfast",
            "-crf",
            "20",
            "-pix_fmt",
            "yuv420p",
            "-c:a",
            "aac",
            "-b:a",
            "192k",
            "-ar",
            "48000",
            "-ac",
            "2",
            "-movflags",
            "+faststart",
            str(output_path),
        ]
    )
    return cmd


def probe_audio_has_signal(ffmpeg_bin: str, concat_list_path: Path) -> bool:
    """Return False if concatenated audio is pure digital silence (avoids loudnorm NaN on -inf LUFS)."""
    try:
        proc = subprocess.run(
            [
                ffmpeg_bin,
                "-v",
                "info",
                "-f",
                "concat",
                "-safe",
                "0",
                "-i",
                str(concat_list_path),
                "-vn",
                "-af",
                "volumedetect",
                "-f",
                "null",
                "-",
            ],
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        m = re.search(r"max_volume:\s*([-\d.]+)\s*dB", proc.stderr or "")
        if not m:
            return False
        return float(m.group(1)) > -70.0
    except Exception:
        return False


def render_project_to_mp4(payload: Dict[str, Any], work_dir: Path) -> Path:
    ffmpeg_bin = shutil.which("ffmpeg")
    if not ffmpeg_bin:
        raise RuntimeError("ffmpeg binary not found in PATH")

    timeline = payload.get("timeline") or {}
    tracks = timeline.get("tracks") or []
    if not isinstance(tracks, list) or len(tracks) == 0:
        raise ValueError("timeline.tracks is required and must be non-empty")

    aspect_ratio = str(payload.get("aspect_ratio") or "9:16")
    width, height = aspect_ratio_to_resolution(aspect_ratio)
    fps = int(payload.get("fps") or DEFAULT_FPS)
    gateway_base_url = str(payload.get("gateway_base_url") or "")

    # Optional per-shot overrides from payload.shots
    shot_meta_map: Dict[str, Dict[str, Any]] = {}
    for sh in payload.get("shots") or []:
        if isinstance(sh, dict) and sh.get("id"):
            shot_meta_map[str(sh["id"])] = sh

    media_dir = work_dir / "media"
    seg_dir = work_dir / "segments"
    media_dir.mkdir(parents=True, exist_ok=True)
    seg_dir.mkdir(parents=True, exist_ok=True)

    segment_paths: List[Path] = []
    for i, tr in enumerate(tracks):
        shot_id = str(tr.get("shot_id") or f"shot_{i+1}")
        sh_meta = shot_meta_map.get(shot_id, {})
        render_mode = str(tr.get("render_mode") or "ken_burns")
        dur = float(tr.get("duration_sec") or sh_meta.get("duration_sec") or 4.0)
        visual_url = str(tr.get("visual_url") or "")
        audio_url = str(tr.get("audio_url") or "")
        camera_move = str(tr.get("camera_move") or sh_meta.get("camera_move") or "")
        audio_route = str(tr.get("audio_route") or sh_meta.get("audio_route") or "")
        in_sec = float(tr.get("in_sec") or 0.0)

        vis_ext = ".mp4" if render_mode == "video" else ".png"
        visual_path = fetch_media_to_file(visual_url, media_dir, f"vis_{i:03d}", vis_ext, gateway_base_url) if visual_url else None
        audio_path = fetch_media_to_file(audio_url, media_dir, f"aud_{i:03d}", ".mp3", gateway_base_url) if audio_url else None

        has_vid_audio = False
        if visual_path is not None and render_mode == "video":
            has_vid_audio = probe_has_audio_stream(str(visual_path))

        seg_out = seg_dir / f"seg_{i:03d}.mp4"
        cmd = build_segment_ffmpeg_cmd(
            ffmpeg_bin=ffmpeg_bin,
            visual_path=visual_path,
            audio_path=audio_path,
            output_path=seg_out,
            render_mode=render_mode,
            duration=dur,
            width=width,
            height=height,
            fps=fps,
            index=i,
            camera_move=camera_move,
            audio_route=audio_route,
            in_sec=in_sec,
            video_has_audio=has_vid_audio,
        )
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=180, check=False)
        if proc.returncode != 0:
            raise RuntimeError(f"ffmpeg segment {i} failed: {proc.stderr[-600:]}")
        segment_paths.append(seg_out)

    concat_list = work_dir / "concat.txt"
    concat_lines = []
    for sp in segment_paths:
        safe_p = str(sp.resolve()).replace("\\", "/").replace("'", "'\\''")
        concat_lines.append(f"file '{safe_p}'")
    concat_list.write_text("\n".join(concat_lines) + "\n", encoding="utf-8")

    bgm_url = str(payload.get("bgm_url") or "")
    bgm_path = fetch_media_to_file(bgm_url, media_dir, "bgm", ".mp3", gateway_base_url) if bgm_url else None
    bgm_vol = payload.get("bgm_volume", 0.22)

    srt_text = str(timeline.get("srt") or "").strip()
    show_subtitles = payload.get("show_subtitles", True)
    srt_path: Optional[Path] = None
    if show_subtitles and srt_text:
        srt_path = work_dir / "subtitles.srt"
        srt_path.write_text(srt_text, encoding="utf-8")

    use_loudnorm = bool(bgm_path) or probe_audio_has_signal(ffmpeg_bin, concat_list)
    final_mp4 = work_dir / "final_output.mp4"
    final_cmd = build_final_assembly_cmd(
        ffmpeg_bin=ffmpeg_bin,
        concat_list_path=concat_list,
        output_path=final_mp4,
        bgm_path=bgm_path,
        bgm_volume=float(bgm_vol if bgm_vol is not None else 0.22),
        srt_path=srt_path,
        loudnorm=use_loudnorm,
    )
    proc = subprocess.run(final_cmd, capture_output=True, text=True, timeout=300, check=False)
    if proc.returncode != 0:
        raise RuntimeError(f"ffmpeg final assembly failed: {proc.stderr[-800:]}")
    if not final_mp4.exists() or final_mp4.stat().st_size == 0:
        raise RuntimeError("ffmpeg produced empty output MP4")
    return final_mp4


class RenderSidecarHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, format: str, *args: Any) -> None:
        # Structured minimal logging
        print(f"[render-sidecar] {self.address_string()} - {format % args}")

    def _send_json(self, code: int, body: Dict[str, Any]) -> None:
        raw = json.dumps(body, ensure_ascii=False).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self) -> None:
        parsed = urllib.parse.urlparse(self.path)
        if parsed.path in ("/health", "/healthz"):
            ok, ver = probe_ffmpeg_binary()
            self._send_json(
                200 if ok else 503,
                {
                    "status": "ok" if ok else "degraded",
                    "service": "render-sidecar",
                    "ffmpeg_available": ok,
                    "ffmpeg_version": ver,
                    "port": DEFAULT_PORT,
                },
            )
            return
        self._send_json(404, {"error": "not found"})

    def do_POST(self) -> None:
        parsed = urllib.parse.urlparse(self.path)
        if parsed.path != "/render":
            self._send_json(404, {"error": "not found"})
            return

        try:
            length = int(self.headers.get("Content-Length") or "0")
        except ValueError:
            self._send_json(400, {"error": "invalid Content-Length"})
            return
        if length <= 0 or length > MAX_REQUEST_BYTES:
            self._send_json(400, {"error": f"request body size out of range (0, {MAX_REQUEST_BYTES}]"})
            return

        raw_body = self.rfile.read(length)
        try:
            payload = json.loads(raw_body.decode("utf-8"))
        except Exception as exc:
            self._send_json(400, {"error": f"invalid JSON payload: {exc}"})
            return

        if not isinstance(payload, dict):
            self._send_json(400, {"error": "JSON payload must be an object"})
            return

        timeline = payload.get("timeline")
        if not isinstance(timeline, dict) or not timeline.get("tracks"):
            self._send_json(400, {"error": "timeline.tracks must be a non-empty array"})
            return

        with tempfile.TemporaryDirectory(prefix="drama_render_") as tmp:
            try:
                mp4_path = render_project_to_mp4(payload, Path(tmp))
                mp4_bytes = mp4_path.read_bytes()
            except ValueError as exc:
                self._send_json(400, {"error": str(exc)})
                return
            except Exception as exc:
                self._send_json(500, {"error": str(exc)})
                return

        self.send_response(200)
        self.send_header("Content-Type", "video/mp4")
        self.send_header("Content-Length", str(len(mp4_bytes)))
        self.send_header("X-Render-Sidecar", "ffmpeg-h264-aac-loudnorm")
        self.end_headers()
        self.wfile.write(mp4_bytes)


def create_server(host: str = "0.0.0.0", port: int = DEFAULT_PORT) -> ThreadingHTTPServer:
    return ThreadingHTTPServer((host, port), RenderSidecarHandler)


def main() -> None:
    host = os.environ.get("RENDER_SIDECAR_HOST", "0.0.0.0")
    port = int(os.environ.get("RENDER_SIDECAR_PORT") or os.environ.get("PORT") or str(DEFAULT_PORT))
    srv = create_server(host, port)
    print(f"[render-sidecar] Listening on http://{host}:{port}")
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        srv.server_close()


if __name__ == "__main__":
    main()
