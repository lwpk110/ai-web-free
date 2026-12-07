# Drama Render Sidecar (`services/render-sidecar`)

为 `ai-web-free` 短剧工坊提供独立、零 Python 三方依赖的 HTTP FFmpeg 成片渲染服务（对应环境变量 `RENDER_SERVICE_URL`）。

## 接口契约

- `GET /health`：检测 `ffmpeg` 可用性与版本，返回 `{ "status": "ok", "ffmpeg_available": true, ... }`
- `POST /render`：接收 `GatewayDramaExecutor.RenderMP4` 发送的时间轴 JSON，完成：
  1. 分镜视频/静帧（Ken Burns 动效）下载与 `data:` URI 解码
  2. 目标画幅统一缩放裁剪（`9:16` `1080x1920`、`16:9` `1920x1080`、`1:1` `1080x1080`）与 `30fps` 帧率对齐
  3. 原声保留与独立 TTS/BGM 混音（`same_pass` 保留原声；有独立 TTS 时自动屏蔽原声避免重音）
  4. `-14 LUFS` 响度标准化（`loudnorm=I=-14:TP=-1.5:LRA=11`）
  5. 可选 SRT 字幕烧录
  6. 输出 H.264 + AAC `.mp4`（`-movflags +faststart`）

## 启动方式

```bash
# 通过 Docker Compose render profile 启动
docker compose --profile render up -d --build

# 或本地直接运行（需本机 PATH 含 ffmpeg）
python3 services/render-sidecar/server.py
```
