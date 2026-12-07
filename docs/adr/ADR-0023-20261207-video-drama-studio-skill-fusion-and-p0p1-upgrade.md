# ADR-0023: 视频/短剧工坊 Skill 融合与 P0+P1 架构升级

<!-- grill-me-session: video-drama-studio-skill-fusion -->
<!-- grill-me-topic-hash: dramap0p10023 -->

| 字段 | 内容 |
| :--- | :--- |
| 状态 | Accepted |
| 日期 | 2026-12-07 |
| 来源会话 | `video-drama-studio-skill-fusion` |
| 触发方式 | `/grill-me` 架构访谈收敛归档 |

## 1. 背景与问题定义 (Context & Problem Statement)

`ai-web-free` 已具备基于 React Flow 的短剧无限画布（`#/drama`）、后端并发 DAG 调度器（`internal/drama/`）与统一资产库 v2（`#/assets`），但在实际从一句话梗概一键生成连贯短片并交付成片时，存在两类阻塞级断层：

1. **P0（不能真正一键成片）**：
   - `docker-compose.yml` 中的 `render` profile 仅指向裸 `linuxserver/ffmpeg:latest` 镜像，缺少响应 `RENDER_SERVICE_URL/render` 的 HTTP 渲染服务实现；
   - `GenerateTTS` 仅按字数估算配音时长，未解析生成音频字节流的真实物理时长，导致音画与字幕节奏漂移；
   - `VideoHandler` 提交即梦（Jimeng）视频任务后未查询上游真实状态就直接静态拼接 URL 标 `SUCCEEDED`；
   - 前端浏览器端兜底合成器（`dramaVideoComposer.ts`）无条件 `vid.muted = true` 丢弃视频原生声轨，且 `crossfade` 转场回绘 `prepared[idx-1].img` 导致闪回静态首帧；
   - 剪映草稿导出缺少文本字幕轨（`materials.texts`）与 `draft_meta_info.json`。
2. **P1（跨镜头画风/人脸漂移、资产与检查点断层）**：
   - `pickImageModel` / `pickVideoModel` 在 `auto` 模式下每次调用随机抽取供应商与模型，导致同一部短剧角色画风/脸型跨镜头跳变；
   - `DramaProject` Schema 缺少风格快照、负向词、单渠道锁、连戏锁（`LOCK-*`）、多角度单帧参考图（避免将拼合三视图喂给视频模型）、音画路由（`same_pass` / `separate`）、多抽卡候选首帧与走位调度（`blocking_note`）；
   - 前端「定妆后暂停」/「首帧后暂停」检查点开关未透传 `until` 参数至后端 DAG；
   - 资产库 v2 缺少 `scene` 与 `prop` 一等类型，且短剧画布导入复合资产时仅取 `asset.url` 导致 `cover_url` 与多视图 `attachments` 丢失。

## 2. 六轮 `/grill-me` 核心收敛决策 (Decisions)

| 轮次 | 决策主题 | 收敛结论 |
| :--- | :--- | :--- |
| **Q1** | Skill 与软件定位边界 | **双轨协同**：外部 Agent（Claude/Codex）作为 AI 导演编排层通过 MCP/API 自由编排，软件内置闭环 UI 与一键流水线服务普通创作者一键出片。 |
| **Q2** | 领域 Schema 与工作流模型 | **分段双契约 + 桥接**：向后兼容 `schema_version: 1` 扩展 `DramaProject`（`StyleSnapshot`、`NegativePrompt`、`Locked*`、`ContinuityLocks`、`RefImages`、`VisualAnchors`、`AudioRoute`、`KeyframeCandidates`、`BlockingNote`），保持无损读取与 `input_hash` 精确失效传播。 |
| **Q3** | 多渠道路由与一致性锁定 | **`ai-web-free` 单渠道锁定 + Seedance/H3 多方言兼容**：废弃随机抽模型，在工程首次生图/生视频时按 `RoutingPolicy` 与参考图编辑能力确定性锁定唯一渠道并回写工程；图生视频遵循 `LOCK-*` 条件豁免避免重复堆砌静态服装词。 |
| **Q4** | 音画合成与交付链路 | **混合声轨 + FFmpeg Render Sidecar + 完整剪映草稿**：`services/render-sidecar/` 实现零外部重依赖 HTTP FFmpeg 服务（缩放裁剪、Ken Burns、原声/TTS/BGM 混音、`-14 LUFS` 响度标准化、SRT 烧录）；纯 Go 解析 MP3/WAV/OGG 物理时长；修复前端 `crossfade` 末帧快照与原生音轨混音；补齐剪映文本字幕轨与 `draft_meta_info.json`。 |
| **Q5** | 检查点闸门与资产库绑定 | **5 闸门精益卡点 + 资产库 v2 强绑定**：打通前端「定妆后暂停 / 首帧后暂停」至后端 `until` 参数与审核锁定继续流程；资产库新增 `scene` / `prop` 一等类型及 `scene_ref` / `prop_ref` 标签，导入复合资产保留 `vault_asset_id` 与多视图 `cover_url` / `attachments` 并支持一键同步回库。 |
| **Q6** | 试跑验证基准 | **9:16 国漫/古风 3D 前 3 集试跑基准**：面向竖屏短剧主场景验证从剧本拆解、单渠道锁、多抽卡首帧、真实音频时长对齐到成片 MP4/剪映草稿交付全链路。 |

## 3. 实施与影响范围 (Implementation & Consequences)

- **合规边界**：严格维持 `CGO_ENABLED=0` 纯静态编译；`ffmpeg` 仅位于独立可选 `services/render-sidecar` 服务；`@openuidev/*` 仍严格收敛在 `#/chat`。
- **Render Sidecar**：`services/render-sidecar/{server.py,Dockerfile,test_server.py}`、`docker-compose.yml`、`scripts/tests/test_render_sidecar.py`。
- **后端 Go 核心**：
  - `internal/drama/{audio_duration.go,schema.go,hash.go,timeline.go,engine.go}` 及新增单测；
  - `internal/provider/jimeng_provider.go` & `internal/handler/video_handler.go` 真实轮询状态机；
  - `internal/handler/{drama_executor.go,drama_handler.go,asset_vault_handler.go,asset_vault_ai.go}` 与 `internal/db/models.go`。
- **前端 React / TypeScript**：
  - `web/src/lib/{dramaVideoComposer.ts,dramaPresets.ts,dramaCanvasBridge.ts,assetBridge.ts}`；
  - `web/src/stores/dramaCanvasStore.ts`、`web/src/api/client.ts`；
  - `web/src/views/{ShortDramaStudio.tsx,AssetsVaultView.tsx}`、`web/src/components/{AssetTypeFormFields.tsx,AssetSmartIntakeModal.tsx,AssetVaultPickerModal.tsx,drama/DramaNodeInspector.tsx}`。
- **规范同步**：[`openspec/specs/workflow/short-drama-studio.md`](../../openspec/specs/workflow/short-drama-studio.md)、[`openspec/specs/storage/user-asset-vault.md`](../../openspec/specs/storage/user-asset-vault.md)。
