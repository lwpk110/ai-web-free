import base64
import json
import math
import shutil
import struct
import subprocess
import tempfile
import threading
import unittest
import urllib.error
import urllib.request
from pathlib import Path
from unittest import mock

import sys

SIDECAR_DIR = Path(__file__).resolve().parent
if str(SIDECAR_DIR) not in sys.path:
    sys.path.insert(0, str(SIDECAR_DIR))

import server  # noqa: E402


def _make_minimal_png_data_url() -> str:
    # 1x1 dark blue PNG
    png_bytes = base64.b64decode(
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
    )
    return "data:image/png;base64," + base64.b64encode(png_bytes).decode("ascii")


def _make_minimal_wav_data_url(duration_sec: float = 0.5, sample_rate: int = 8000, silent: bool = False) -> str:
    num_samples = int(duration_sec * sample_rate)
    data_size = num_samples * 2
    header = struct.pack(
        "<4sI4s4sIHHIIHH4sI",
        b"RIFF",
        36 + data_size,
        b"WAVE",
        b"fmt ",
        16,
        1,  # PCM
        1,  # mono
        sample_rate,
        sample_rate * 2,
        2,
        16,
        b"data",
        data_size,
    )
    if silent:
        pcm = b"\x00\x00" * num_samples
    else:
        pcm = b"".join(
            struct.pack("<h", int(8000 * math.sin(2.0 * math.pi * 440.0 * i / sample_rate)))
            for i in range(num_samples)
        )
    wav_bytes = header + pcm
    return "data:audio/wav;base64," + base64.b64encode(wav_bytes).decode("ascii")


class RenderSidecarProtocolTests(unittest.TestCase):
    def test_aspect_ratio_and_filter_builders(self):
        self.assertEqual(server.aspect_ratio_to_resolution("9:16"), (1080, 1920))
        self.assertEqual(server.aspect_ratio_to_resolution("16:9"), (1920, 1080))
        self.assertEqual(server.aspect_ratio_to_resolution("1:1"), (1080, 1080))

        seg_cmd = server.build_segment_ffmpeg_cmd(
            ffmpeg_bin="ffmpeg",
            visual_path=Path("/tmp/kf.png"),
            audio_path=Path("/tmp/tts.mp3"),
            output_path=Path("/tmp/out.mp4"),
            render_mode="ken_burns",
            duration=3.5,
            width=1080,
            height=1920,
            fps=30,
            index=0,
            camera_move="Push In",
        )
        joined = " ".join(seg_cmd)
        self.assertIn("zoompan=", joined)
        self.assertIn("1080x1920", joined)
        self.assertIn("libx264", joined)
        self.assertIn("aac", joined)

        final_cmd = server.build_final_assembly_cmd(
            ffmpeg_bin="ffmpeg",
            concat_list_path=Path("/tmp/concat.txt"),
            output_path=Path("/tmp/final.mp4"),
            bgm_path=Path("/tmp/bgm.mp3"),
            bgm_volume=0.2,
            srt_path=Path("/tmp/subtitles.srt"),
            loudnorm=True,
        )
        final_joined = " ".join(final_cmd)
        self.assertIn("loudnorm=I=-14:TP=-1.5:LRA=11", final_joined)
        self.assertIn("subtitles=", final_joined)
        self.assertIn("amix=inputs=2", final_joined)

    def test_same_pass_preserves_video_audio_stream(self):
        cmd = server.build_segment_ffmpeg_cmd(
            ffmpeg_bin="ffmpeg",
            visual_path=Path("/tmp/clip.mp4"),
            audio_path=None,
            output_path=Path("/tmp/seg.mp4"),
            render_mode="video",
            duration=4.0,
            width=1080,
            height=1920,
            fps=30,
            index=1,
            audio_route="same_pass",
            video_has_audio=True,
        )
        joined = " ".join(cmd)
        self.assertIn("[0:a]aresample=48000", joined)
        self.assertNotIn("anullsrc", joined)

    def test_http_health_and_mock_render_contract(self):
        srv = server.create_server("127.0.0.1", 0)
        port = srv.server_address[1]
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        try:
            with mock.patch.object(server, "probe_ffmpeg_binary", return_value=(True, "ffmpeg version 7.0")):
                with urllib.request.urlopen(f"http://127.0.0.1:{port}/health", timeout=5) as resp:
                    self.assertEqual(resp.status, 200)
                    health = json.loads(resp.read().decode("utf-8"))
                    self.assertTrue(health["ffmpeg_available"])
                    self.assertEqual(health["service"], "render-sidecar")

            # Empty tracks -> 400
            req_bad = urllib.request.Request(
                f"http://127.0.0.1:{port}/render",
                data=json.dumps({"project_id": "p1", "timeline": {"tracks": []}}).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            with self.assertRaises(urllib.error.HTTPError) as ctx:
                urllib.request.urlopen(req_bad, timeout=5)
            self.assertEqual(ctx.exception.code, 400)

            # Valid render with mocked render_project_to_mp4
            with tempfile.TemporaryDirectory() as td:
                fake_mp4 = Path(td) / "out.mp4"
                fake_mp4.write_bytes(b"\x00\x00\x00\x18ftypmp42MOCKMP4")
                with mock.patch.object(server, "render_project_to_mp4", return_value=fake_mp4):
                    req_ok = urllib.request.Request(
                        f"http://127.0.0.1:{port}/render",
                        data=json.dumps(
                            {
                                "project_id": "p1",
                                "aspect_ratio": "9:16",
                                "timeline": {
                                    "tracks": [
                                        {
                                            "shot_id": "sh1",
                                            "duration_sec": 2.0,
                                            "render_mode": "ken_burns",
                                            "visual_url": _make_minimal_png_data_url(),
                                        }
                                    ]
                                },
                            }
                        ).encode("utf-8"),
                        headers={"Content-Type": "application/json"},
                        method="POST",
                    )
                    with urllib.request.urlopen(req_ok, timeout=10) as resp:
                        self.assertEqual(resp.status, 200)
                        self.assertEqual(resp.headers.get("Content-Type"), "video/mp4")
                        self.assertTrue(resp.read().startswith(b"\x00\x00\x00\x18ftypmp42"))
        finally:
            srv.shutdown()
            srv.server_close()

    @unittest.skipUnless(shutil.which("ffmpeg") is not None, "ffmpeg not installed on host")
    def test_real_ffmpeg_smoke_render(self):
        payload = {
            "project_id": "smoke_1",
            "title": "Smoke Test",
            "aspect_ratio": "9:16",
            "show_subtitles": True,
            "timeline": {
                "srt": "1\n00:00:00,000 --> 00:00:00,800\nSmoke Test Line\n",
                "tracks": [
                    {
                        "shot_id": "sh1",
                        "index": 1,
                        "duration_sec": 1.0,
                        "render_mode": "ken_burns",
                        "visual_url": _make_minimal_png_data_url(),
                        "audio_url": _make_minimal_wav_data_url(0.6),
                        "camera_move": "Push In",
                    }
                ],
            },
        }
        with tempfile.TemporaryDirectory() as td:
            out_mp4 = server.render_project_to_mp4(payload, Path(td))
            self.assertTrue(out_mp4.exists())
            self.assertGreater(out_mp4.stat().st_size, 1024)
            # Verify valid mp4 container with ffprobe if present
            ffprobe_bin = shutil.which("ffprobe")
            if ffprobe_bin:
                proc = subprocess.run(
                    [ffprobe_bin, "-v", "error", "-show_entries", "format=format_name", "-of", "default=noprint_wrappers=1", str(out_mp4)],
                    capture_output=True,
                    text=True,
                    timeout=10,
                    check=False,
                )
                self.assertEqual(proc.returncode, 0)
                self.assertIn("mp4", proc.stdout.lower())


if __name__ == "__main__":
    unittest.main()
