# ADR-0026: 引入 `cut` 抽象组件层以接入外部剪辑 MCP（如 `agent-cut`）

| 字段 | 内容 |
| :--- | :--- |
| 状态 | Proposed |
| 日期 | 2026-12-08 |
| 关联决策 | 衔接 ADR-0014、ADR-0023、ADR-0024、ADR-0025 |
| 触发方式 | 架构设计提案（待评审拍板） |

---

## 1. 背景与目标 (Context & Problem Statement)

### 1.1 现状与痛点
当前 `ai-web-free` 短剧工坊已经打通了剧本拆解、定妆/场景/道具生图、TTS 配音与 I2V 视频生成的全套多模态素材生产链路，但在**素材生成之后的剪辑与成片渲染环节**仍存在明显断层与耦合问题：

1. **渲染链路与单一 Sidecar 强耦合**：
   - `GatewayDramaExecutor.RenderMP4`（`internal/handler/drama_executor.go`）直接硬编码向 `POST $RENDER_SERVICE_URL/render` 发送专有时间轴 JSON（对应 `services/render-sidecar/server.py`）。一旦需要切换至更专业的非编剪辑引擎或外部剪辑 MCP 服务，必须侵入修改 `internal/drama` 核心调度逻辑。
2. **缺乏交互式与可编程非编（NLE）能力**：
   - 现有 `TimelineSpec`（`internal/drama/timeline.go`）仅支持固定的 3 轨顺序拼接（主视频轨 + 对白音轨 + SRT 字幕），不支持多轨视频叠加、标题卡、片段分割/复制/自由落点（显式 `start` 与主轨空隙）、按稳定 ID 跟随的转场与休眠转场、字幕底框样式、原子批编辑与撤销重做，也无法支持「渲染前先规划预览、确认后再执行」的安全闸门。
   - 前端兜底合成器（`web/src/lib/dramaVideoComposer.ts`）受限于浏览器 `Canvas + MediaRecorder` 单线程与编码能力，不适合作为高质量多集短剧的主剪辑后端；而剪映草稿导出（`ExportJianyingDraftDir`）需用户手工切出到桌面剪映二次操作，无法实现自动化成片闭环。
3. **缺少出站 MCP Client 抽象**：
   - `internal/mcp` 当前仅实现了 **MCP Server**（向外部 Agent 与内置 Copilot 暴露 `ops_*`/`studio_*`/`drama_*` 工具），尚未具备作为 **MCP Client** 调用外部专业 MCP（例如本地 Rust 剪辑引擎 `agent-cut-mcp` 或未来云端剪辑 MCP）的标准传输层、媒体路径桥接与任务调度基础设施。

### 1.2 核心目标
1. 引入独立、纯 Go（`CGO_ENABLED=0`）的 **`cut` 抽象组件层（`internal/cut/`）**，作为 `ai-web-free` 与外部剪辑/渲染引擎之间的防腐层（Anti-Corruption Layer），彻底解耦短剧素材生产与具体剪辑后端实现。
2. 通过标准 **MCP 协议**优先适配 **`agent-cut`**（`crates/agent-cut-mcp`），同时兼容既有 `services/render-sidecar`、剪映草稿导出器及未来其他第三方剪辑 MCP，做到「换剪辑后端只换驱动配置，不改短剧业务代码」。
3. 与 ADR-0025 短剧无限画布深度集成，支持**单集 / 跨集 / 框选分镜一键送剪、素材更新局部重剪、成片自动回流画布与资产库**，并继续通过 `ai-web-free` 统一 MCP 向外部 AI 导演暴露标准剪辑工具（遵守 ADR-0024 单一入口原则）。

---

## 2. 决策方案 (Architectural Decision)

在后端新增 `internal/cut/` 抽象组件，建立四层解耦架构：

```text
+------------------------------------------------------------------------------+
|  Entry Surfaces（统一入口层，遵守 ADR-0024）                                   |
|  - 短剧无限画布 UI (#/drama): 一键送剪 / 局部重剪 / 渲染预审确认 / 进度监控       |
|  - 管理端 HTTP API: /admin/api/v1/cut/* (含 SSE 作业进度流)                    |
|  - 统一 MCP Server (internal/mcp): cut_* 工具族 (供内外 Agent 编排调用)        |
+--------------------------------------+---------------------------------------+
                                       |
                                       v
+------------------------------------------------------------------------------+
|  Cut Abstraction Core (internal/cut)                                         |
|  +-----------------------+  +----------------------+  +-------------------+  |
|  | Canonical Cut IR      |  | DramaToCutCompiler   |  | CutService &      |  |
|  | Project/Timeline/     |  | & Partial Recut      |  | Async Job Runner  |  |
|  | Track/Clip/Transition |  | (source_shot_id 映射) |  | (Confirm Gate+SSE)|  |
|  +-----------------------+  +----------------------+  +-------------------+  |
|  +-----------------------+  +----------------------+  +-------------------+  |
|  | MediaStager           |  | Capability Router &  |  | CutDriver Registry|  |
|  | (URL <-> Local Path)  |  | Honest Fallback Chain|  | (热插拔剪辑驱动)   |  |
|  +-----------------------+  +----------------------+  +-------------------+  |
+------------------+------------------------+---------------------+------------+
                   |                        |                     |
                   v                        v                     v
      +-------------------------+  +------------------+  +---------------------+
      | MCP Cut Adapter         |  | RenderSidecar    |  | Draft / Browser     |
      | (stdio / StreamableHTTP)|  | Driver (已有)     |  | Fallback Exporter   |
      |  -> agent-cut-mcp       |  | RENDER_SERVICE_  |  | (剪映草稿 /          |
      |  -> 未来云端剪辑 MCP     |  | URL /render      |  |  Canvas 兜底)       |
      +-------------------------+  +------------------+  +---------------------+
```

---

## 3. 核心设计 (Detailed Design)

### 3.1 `cut` 抽象组件的职责边界与接口契约

#### 职责边界划分
| 模块 | 负责范围 | 明确不负责 |
| :--- | :--- | :--- |
| **`internal/drama`（创作生产域）** | 剧本拆解、剧集圣经、角色/场景/道具生图、TTS 配音、I2V 视频生成、短剧叙事质量门（`ValidateProject`） | 不拼接 FFmpeg 参数、不管理多轨时间线原子编辑、不直接持有外部剪辑 MCP 协议细节 |
| **`internal/cut`（剪辑抽象组件）** | 规范化时间线 IR（`CutTimeline`）、多轨非编操作、源分镜双向映射、媒体暂存与路径映射、两阶段渲染确认闸门、异步导出作业调度、能力协商与降级路由 | 不做 AI 生图/生视频/TTS、不内嵌 C/C++ 编解码器（保持 `CGO_ENABLED=0`）、不自动发布到外部平台 |
| **外部剪辑 MCP（如 `agent-cut-mcp`）** | 本地/远端媒体索引、时间线确定性校验、FFmpeg 命令行规划、实际音视频解码/混音/字幕烧录渲染与 `ffprobe` 成片探测 | 不感知 `ai-web-free` 账号池、剧集圣经或 SQLite/PG 数据库 |

#### 核心 Go 驱动接口契约（`internal/cut/driver.go`）
```go
type CutCapabilities struct {
    DriverID             string   `json:"driver_id"`              // e.g. "mcp:agent-cut", "http:render-sidecar"
    Transport            string   `json:"transport"`              // stdio | streamable_http | http_legacy | local_export
    AspectRatios         []string `json:"aspect_ratios"`          // agent-cut: ["9:16", "16:9"]
    SupportedTransitions []string `json:"supported_transitions"`  // cross-fade, fade-black, fade-white, wipe-left, wipe-right, dissolve
    SupportsMultiTrack   bool     `json:"supports_multi_track"`   // 多视频/音频/标题轨
    SupportsKenBurns     bool     `json:"supports_ken_burns"`     // 静态图动效支持度（用于能力路由）
    SupportsEditApply    bool     `json:"supports_edit_apply"`    // 是否支持原子批编辑
    SupportsAsyncRender  bool     `json:"supports_async_render"`  // 后端是否原生异步回报进度
    RequiresConfirmGate  bool     `json:"requires_confirm_gate"`  // agent-cut 为 true（强制先 plan 再 confirm=true）
    RequiresLocalFiles   bool     `json:"requires_local_files"`   // agent-cut 为 true（需 MediaStager 物化本地路径）
}

type CutDriver interface {
    ID() string
    Capabilities(ctx context.Context) (CutCapabilities, error)
    HealthCheck(ctx context.Context) error

    ValidateTimeline(ctx context.Context, tl *CutTimeline) (*ValidationResult, error)
    ReadSummary(ctx context.Context, tl *CutTimeline) (*TimelineSummary, error)
    ApplyEdits(ctx context.Context, tl *CutTimeline, ops []CutEditOp) (*EditApplyResult, error)
    PlanRender(ctx context.Context, tl *CutTimeline, req RenderPlanRequest) (*CutRenderPlan, error)
    ExecuteRender(ctx context.Context, tl *CutTimeline, req RenderExecuteRequest, onProgress ProgressFunc) (*RenderResult, error)

    // 可选媒体索引能力（如 agent-cut 的 add_media_root / add_media_file / search_media）
    IndexMedia(ctx context.Context, paths []string) (*MediaIndexResult, error)
    SearchMedia(ctx context.Context, query, kind string) ([]IndexedMediaItem, error)
}
```

---

### 3.2 核心领域模型（Canonical Cut IR）

为避免直接暴露某一剪辑后端的 JSON 方言，同时确保与 `agent-cut`（`agent-cut-project: 1`，见其 `docs/TIMELINE.md`）无损双向映射，`internal/cut` 定义统一时间线中间表示（IR）：

1. **精确时间单位**：所有起止点与时长在内部以整型 **`Ticks`（`10_000_000 ticks = 1s`，即 0.1 微秒精度）** 计算与存储，对外序列化兼容十进制秒，彻底消除浮点累加漂移（直接对齐 `agent-cut-core` 的 `Tick` 模型）。
2. **核心实体结构**：
   - **`CutProject`**：剪辑工程根对象，记录 `ID`、`SourceKind`（`drama_episode | drama_series_range | drama_selection | standalone`）、`SeriesID`、`EpisodeIDs[]`、`PreferredDriverID`、`Revision`、`ActiveTimeline`、快照撤销栈 `History[]` 与源分镜映射表 `SourceBindings`（`shot_id -> clip_id`）。
   - **`CutTimeline`**：`SchemaVersion`、`Title`、`Aspect`（`9:16` / `16:9` / `1:1`）、`FPS`（默认 `30`）、`Tracks[]`、`Clips[]`、`Transitions[]`、`BGM`、`Subtitles[]`、`Style`（`gap_color`、`title_card_color`、`subtitle_bg_color`、`subtitle_bg_opacity`）与 `Extensions map[string]any`（透传未知扩展字段，永不静默丢弃）。
   - **`CutTrack`**：`ID`（`v1`/`a1`/`t1`）、`Kind`（`video` / `audio` / `title`）、`Name`、`Visible`、`Muted`。
   - **`CutClip`**：稳定 `ID`（如 `clip-1`）、`TrackID`、`AssetID`（指向 `CutAsset`）、`SourceEpisodeID`、`SourceShotID`、`DurationTicks`、`ExplicitStartTicks *int64`（可选显式落点，缺省为顺序摆放）、`TrimInTicks`/`TrimOutTicks`、`Caption`、`AudioRoute`（`same_pass | separate | muted`）、`MotionHint`（如 `ken_burns` 运镜提示）。
   - **`CutTransition`**：按稳定片段 ID 对寻址（`LeftClipID` / `RightClipID`）、`Type`（`cross-fade` / `fade-black` / `fade-white` / `wipe-left` / `wipe-right` / `dissolve`）、`DurationTicks`、`State`（`active` / `dormant`，片段移动或跨轨时自动休眠而非丢失，完全契合 `agent-cut` 的 ID 对转场语义）。
   - **`CutAsset`**：`AssetID`、`Kind`（`video|image|audio`）、`OriginURL`（`/v1/videos/files/...`、`/storage/...` 或远端 URL）、`VaultAssetID`、`SHA256`、`StagedLocalPath`、`DurationTicks`、`Width`/`Height`。
   - **`CutEditOp`**：声明式原子批编辑操作（覆盖片段增删移分复/落点、轨道管理、按边界或按 ID 对操作转场、字幕增删改平移、批量缩放、BGM 与画幅/底色样式设置，以及嵌套 `batch`）。
   - **`CutRenderPlan`**：由 `PlanRender` 返回，包含 `PlanID`、`PlanHash`、`TimelineRevision`、`DriverID`、`TotalDurationSec`、`Resolution`、`ClipSummaries[]`、`EngineCommandPreview`（如 `agent-cut` 返回的 FFmpeg argv 预览）与 `OutputTarget`。
   - **`CutExportJob`**：持久化异步作业记录（`JobID`、`CutProjectID`、`PlanID`、`DriverID`、`Status`：`planned → awaiting_confirm → queued → staging → rendering → probing → succeeded | failed | cancelled`、`Progress 0~100`、`StageMessage`、`ConfirmedBy`、`ConfirmedAt`、`OutputAssetID`、`OutputURL`、`ProbeMeta`、`Error`、`CreatedAt`、`FinishedAt`）。

---

### 3.3 与短剧工坊无限画布（ADR-0025）的集成方式

1. **三种粒度一键送剪（Send to Cut）**
   - **单集送剪**：点击某集 `EpisodeFrame` 或其 `ComposerNode` 上的「发送到剪辑」，将整集分镜编译为 `CutProject`。
   - **多集合集送剪**：在无限画布勾选连续多集（如 EP01～EP03），自动在集与集之间插入可配置标题卡（`title` 轨）或黑场转场（`fade-black`），合成连贯多集精剪版。
   - **画布框选送剪**：创作者在无限画布上框选任意连续或离散分镜节点（如仅高潮冲突的 5 个镜头），一键送剪用于快速出预告片或高光切片。
2. **`DramaToCutCompiler` 自动轨道映射规则**
   - 主视频轨 `v1`：按分镜顺序摆放视频片段（无视频时放入分镜高清首帧图片，附带 `MotionHint: ken_burns`）。
   - 对白音频轨 `a1`：对 `audio_route == "separate"` 且有 TTS 音频的分镜，按主轨窗口精确 `ExplicitStartTicks` 落点至 `a1`（对应 `agent-cut` 音频轨的 `adelay` + `amix` 混音语义）；`same_pass` 分镜保留原视频内嵌声轨。
   - 字幕与标题轨：将分镜 `dialogue` 精确映射为 `subtitles[]`（自动对齐真实物理音频时长，复用 `audio_duration.go` 成果，并校验不越界总时长）；集标题与章节卡落入 `t1` 标题轨。
   - BGM 与转场：映射 `Script.BGMURL` / `BGMVolume` 与分镜 `transition`（自动映射 `crossfade -> cross-fade` 并钳制时长短于相邻两片）。
3. **局部重剪与无损回流（Partial Re-cut & Round-Trip）**
   - 当创作者在无限画布重生成了第 2 集第 5 镜的视频或微调了配音台词，触发「同步更新至剪辑工程」时，`CutService` 通过 `SourceBindings[shot_id]` 精准定位 `CutClip`，自动生成原子 `CutEditOp` 补丁替换素材与时长（必要时联动平移后续字幕），**完好保留创作者在剪辑工程中手工添加的转场、叠加轨、标题卡与字幕底色样式**。
   - 渲染完成后，新成片自动：
     1. 经 `StorageEngine.SaveInCategory("videos", ...)` 入库生成标准同源 URL；
     2. 回写到对应分集的 `TimelineSpec.RenderedMP4` 与画布 `ComposerNode`（支持版本链历史对比，延续 ADR-0021 思路）；
     3. 自动归档至 `gallery_works` 并可选入库 Asset Vault v2（标记 `series:` / `ep:` / `cut_driver:` 标签）。
4. **统一 MCP 工具暴露（`internal/handler/mcp_extended_tools.go`）**
   - 新增 `cut_*` 工具族并注册进 `internal/mcp/Registry`（归属 `ScopeDrama` / `ScopeAll`）：
     - `cut_list_drivers`（查看可用剪辑后端与能力矩阵）
     - `cut_create_from_drama`（从单集/多集/分镜子集编译生成 `CutProject`）
     - `cut_read_timeline`（紧凑摘要，省 Agent 上下文 Token）
     - `cut_edit_apply`（原子批编辑时间线）
     - `cut_plan_render`（生成分镜清单与渲染计划，进入 `awaiting_confirm`）
     - `cut_confirm_and_render`（显式 `confirm: true` 触发异步渲染作业，返回 `job_id`）
     - `cut_get_job`（查询异步剪辑导出进度与成片路径）

---

### 3.4 MCP 适配层设计（以 `agent-cut` 为首个参考适配器）

#### 1) 纯 Go MCP Client 与双传输模式（`internal/cut/mcpclient/`）
`ai-web-free` 需同时支持「本地开发机/桌面运行」与「Docker `distroless` 纯静态无 shell 容器运行」，因此 MCP Client 传输层抽象为两种零 CGO 实现：

- **Mode 1：`stdio` 子进程模式**（本地部署直连 `agent-cut-mcp`）
  - 通过配置 `CUT_MCP_COMMAND`（如 `/usr/local/bin/agent-cut-mcp`）启动受管子进程，执行标准 MCP `initialize` / `tools/list` / `tools/call` JSON-RPC 2.0 通信。
  - 内置进程池/守护器：空闲自动保活、异常退出退避重启、单次请求级超时与进程退出清理。
- **Mode 2：`streamable-http` / `sse` 远端模式**（生产 Docker / 云端部署推荐）
  - 通过配置 `CUT_MCP_URL`（及可选 `CUT_MCP_TOKEN`）经 HTTP/SSE 连接独立运行的剪辑 MCP Sidecar 容器（例如在 `docker-compose.yml` 新增可选 `agent-cut` profile，容器内封装 `agent-cut-mcp` + `ffmpeg` + 轻量 HTTP-to-stdio MCP 桥接器），**完全不破坏 `ai-web-free` 主镜像的 `gcr.io/distroless/static-debian12:nonroot` 零 CGO 约束**。

#### 2) `agent-cut` 八工具精确契约映射

| `CutDriver` 方法 | `agent-cut-mcp` 工具 | 适配层转换要点 |
| :--- | :--- | :--- |
| `ValidateTimeline` | `validate_timeline` | 将 `CutTimeline` 编译为 `agent-cut-project: 1` JSON 字符串传入 `timeline_json`；保留未知字段 |
| `ReadSummary` | `timeline_read` | 透传紧凑摘要；注意对带显式 `start` 的多轨时间线结合本地 `track_windows` 校验起止窗口 |
| `ApplyEdits` | `edit_apply` | 将 `[]CutEditOp` 映射为 `agent-cut` 的 36 种 `Command` 数组并执行原子批处理，整批失败时原时间线不变；将返回的 `timeline_json` 同步回 `CutProject` 并递增 `Revision` |
| `PlanRender` | `plan_render` | 先执行 `MediaStager` 将所有 `CutAsset` 映射为可达本地路径，再调用 `plan_render(timeline_json, output)` 返回分镜表与 FFmpeg 参数预览，缓存 `PlanHash` |
| `ExecuteRender` | `render` | **严格遵守两阶段确认门**：校验 `req.Confirmed == true` 且 `req.PlanHash` 匹配后，向 `agent-cut-mcp` 发送 `render(timeline_json, output, confirm=true)`；解析其返回的 `ffprobe` 校验结果并入库 |
| `IndexMedia` / `SearchMedia` | `add_media_root` / `add_media_file` / `search_media` | 按需将 `<DataRoot>/data/cut_staging/` 或受控本地资产目录注册至 `agent-cut` 的 `MediaLibrary` |

#### 3) 同步 / 异步任务调度与进度回传
- `agent-cut-mcp` 当前的 `render` 工具是**同步阻塞调用**（运行本地 `ffmpeg` 直至 `ffprobe` 校验完成），没有内置任务队列与流式进度推送。
- 因此由 `CutService` 统一提供**持久化异步作业层（`CutExportJobRecord`）**：
  - 提交渲染立即返回 `202 Accepted` + `job_id`；后台有界 Worker Pool（默认 `CUT_MAX_CONCURRENT_RENDERS=2`）执行阶段化管线：`staging (0→25%)` → `validating (25→30%)` → `planning (30→35%)` → `rendering (35→90%)` → `ingesting & probing (90→100%)`；
  - 通过 `GET /admin/api/v1/cut/jobs/:job_id/events`（SSE）实时向前端推送状态与耗时心跳；
  - 若未来 `agent-cut` 或其他云端剪辑 MCP 实现 MCP `notifications/progress` 或异步 `job_id` 轮询，适配层自动将上游真实百分比透传至 `ProgressFunc`，上层 UI 与 API 零改动。

#### 4) 媒体路径 / URL 映射（`MediaStager`）
`ai-web-free` 资产以同源 URL（`/storage/images/...`、`/v1/videos/files/...`、`/storage/audio/...`）或云端 URL（如七牛云/上游直链）存储，而 `agent-cut` 严格要求本地文件路径。`MediaStager` 建立三层安全映射策略：

1. **同机零拷贝解析**：优先检查 `StorageEngine` 本地缓存目录，命中时直接硬链接或复用只读路径，避免重复下载。
2. **安全下载暂存**：对尚未落盘的远端 URL，复用现有 `ValidatePublicMediaURL`（SSRF 校验 + 重定向检查）下载至 `<DataRoot>/data/cut_staging/<job_id>/`（按 `SHA-256` 跨作业去重缓存，严禁 `..` 路径遍历与越界访问）。
3. **跨容器路径重写（Shared Volume Rewrite）**：在 Docker Compose Sidecar 模式下，通过 `CUT_STAGING_HOST_DIR` 与 `CUT_STAGING_REMOTE_DIR`（如 `/app/data/cut_staging -> /cut-data/staging`）自动完成路径前缀重写；对于不共享文件系统的远端云剪辑 MCP，可切换为短期签名 HTTP URL 传递模式（依据 `RequiresLocalFiles` 能力位自动决策）。
4. **生命周期清理**：成片入库 `StorageEngine` 后，按 TTL（默认 24 小时或容量上限）异步 GC 过期暂存文件，绝不污染原始资产。

#### 5) 错误降级与可观测性
- **能力探测与诚实降级链**：
  - 每次提交前先核对目标驱动的 `CutCapabilities`：
    - 若工程画幅为 `1:1`（`agent-cut` 当前仅支持 `9:16` / `16:9`），或全片为静态首帧且创作者开启「强需 Ken Burns 动效」，路由器提前告知能力差异并允许切换/自动降级至 `RenderSidecarDriver`（`services/render-sidecar`）；
    - 若 `agent-cut` 进程不可达、超时或未配置，按优先级降级为：`agent-cut MCP` → `RenderSidecar (RENDER_SERVICE_URL)` → `剪映草稿导出 / 浏览器 Canvas+MediaRecorder`，所有降级事件均标记 `degraded: true` 与精确诊断原因，不静默伪造成功。
- **可观测性与审计（接入 `internal/audit`）**：
  - 每次 MCP 剪辑调用记录结构化审计事件（`driver_id`、`tool_name`、`job_id`、`duration_ms`、`staged_bytes`、`clip_count`、`confirm_gate_passed`、`degraded`、`error_code`，路径脱敏）；
  - 扩展 `GET /admin/api/v1/drama/capabilities` 返回 `cut_drivers[]` 列表（含健康状态、传输方式、支持画幅与转场列表），供前端与 Agent 实时决策。

---

## 4. 备选方案对比、权衡与风险 (Alternatives, Trade-offs & Risks)

### 4.1 架构备选方案对比

| 维度 | 方案 A（推荐）：`internal/cut` 抽象层 + 多传输 MCP 适配层 | 方案 B：在 `internal/drama` 直接硬编码调用 `agent-cut-mcp` | 方案 C：继续扩写 `services/render-sidecar/server.py` 替代剪辑器 |
| :--- | :--- | :--- | :--- |
| **后端可替换性** | 高：可无缝并存 `agent-cut`、`render-sidecar`、剪映导出及未来云端剪辑 MCP | 低：业务代码与 `agent-cut` schema/工具名强绑定 | 中：受限于自研 Python 维护成本，重复造非编轮子 |
| **容器 / 零 CGO 兼容性** | 优秀：`stdio` + `streamable-http` 双模式兼顾本地桌面与 distroless 容器 | 差：强绑定本地 stdio 子进程，容器部署受阻 | 较好：独立 HTTP 容器 |
| **交互式非编能力** | 完整：复用 `agent-cut` 的 36 种原子编辑命令、Tick 精度、多轨与确认闸门 | 完整，但复用性差 | 弱：需从零重写多轨窗口、转场休眠与撤销引擎 |
| **工程复杂度** | 中：需实现 IR 编译器、精简 Go MCP Client 与 `MediaStager` | 低：初期代码量最少 | 高：长期维护复杂 FFmpeg Filtergraph 与测试矩阵 |

**结论**：选择**方案 A**。`agent-cut` 已在 Rust 侧沉淀了严谨的 `Tick` 时间模型、ID 对休眠转场、原子批编辑与渲染确认门禁，通过 `internal/cut` 防腐层与 MCP Client 接入，既能零重复造轮子获得专业非编能力，又保持了 `ai-web-free` 自身架构的可插拔性与静态部署纯粹性。

### 4.2 权衡与潜在风险

1. **风险：时间线 IR 双重维护漂移（`CutTimeline` vs `agent-cut` Schema）**
   - *缓解*：建立黄金样例契约测试（Contract Tests），使用 `agent-cut-mcp` 的真实 `validate_timeline` / `edit_apply` / `plan_render` 响应校验序列化一致性；通过 `Extensions` 字段无损透传新增属性。
2. **风险：`stdio` 子进程并发与资源泄漏**
   - *缓解*：`agent-cut-mcp` 内部 `MediaLibrary` 持有 Mutex 且渲染调用会拉起 CPU 密集型 `ffmpeg`。适配层通过有界 Worker Pool 限制并发渲染数（默认 1～2），并为单次 `render` 设置硬超时与子进程组 `SIGKILL` 清理，防止僵尸 `ffmpeg` 进程耗尽宿主机 CPU/磁盘。
3. **风险：大体积视频素材反复拷贝造成磁盘膨胀**
   - *缓解*：`MediaStager` 对同机 `StorageEngine` 文件默认使用只读路径直连或硬链接；仅对远端 URL 落盘至按 SHA-256 去重的公共缓存池，并设容量上限与自动 LRU 清理。
4. **风险：两阶段确认门禁与“全自动一键出片”体验冲突**
   - *缓解*：默认遵循 `agent-cut` 安全哲学，在 UI 上展示「渲染计划确认卡（分镜表 + 时长 + 参数 + 输出目标）」由用户点击确认；同时在剧集设置或显式 MCP 参数中允许用户主动授权 `auto_confirm_render: true`（写审计日志），兼顾安全控制权与无人值守批处理需求。

---

## 5. 待用户拍板的关键决策点 (Open Questions for Decision)

1. **首期接入传输形态**：首期优先落地 **本地 `stdio` 直连 `agent-cut-mcp` 二进制**（零额外代理，最适合本地工作站/桌面），还是同步在 `docker-compose.yml` 提供 **`agent-cut` HTTP MCP Sidecar 容器**？建议「Phase 1 先落本地 `stdio` + `MediaStager`，Phase 2 补齐 `streamable-http` Sidecar」。
2. **渲染确认门禁默认策略**：在短剧工坊点击「导出成片」时，是否默认弹出「渲染计划预审弹窗（展示 `plan_render` 分镜与参数）→ 用户二次点击确认」；而在外部 Agent 通过 MCP 编排时，强制要求走 `cut_plan_render` → `cut_confirm_and_render(confirm=true)` 两步？
3. **静态分镜 Ken Burns 能力对齐方式**：当工程含 `ken_burns` 静态首帧而 `agent-cut` 暂不支持原生运镜缩放时，默认策略应选哪一项——(A) 路由至 `render-sidecar` 渲染以保留 Ken Burns 动效，还是 (B) 仍走 `agent-cut` 渲染为静态时长画面并在计划预审中提示用户？
4. **`agent-cut` 上游协同演进**：后续是否计划在 `agent-cut-mcp` 侧补充 `1:1` 画幅支持与 MCP `notifications/progress` 进度通知，从而让 `CutDriver` 直接透传 FFmpeg 真实渲染百分比？
