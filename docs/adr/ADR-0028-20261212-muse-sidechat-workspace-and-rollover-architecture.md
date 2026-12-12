# ADR-0028: Meta Muse 双场景旁聊隔离、标准化 Workspace、跨账号懒同步与主聊自动 Rollover 架构

| 字段 | 内容 |
| :--- | :--- |
| 状态 | Accepted（PR 1 落地，PR 2–3 按序跟进） |
| 日期 | 2026-12-12 |
| 关联决策 | 衔接 ADR-0010（Muse Web 逆向与抗串号）、ADR-0021（单条短片锚定微调与版本链）、ADR-0022（统一资产库 v2）、ADR-0024（统一 MCP 与短剧内生闭环）、ADR-0025（短剧无限画布逐集创作）、ADR-0027（工坊舞台与四层作品血缘） |
| 适用范围 | 视频工坊（`#/video`）、短剧工坊（`#/drama`）、统一 MCP（`studio_video_tasks` / `drama_run` / `studio_asset_vault`）、Meta Muse Provider 与 `MuseChatModal` |
| 触发方式 | `/grill-me` 架构访谈收敛 + 仓库代码与协议层现状核查（分 3 期 PR 实施） |

---

## 1. 背景与痛点 (Context & Problem Statement)

随着 `ai-web-free` 在视频工坊与短剧工坊中高频使用 Meta Muse（`meta_muse`）产出分镜视频与数字人口型对白，当前实现虽然已通过 ADR-0010（动态 `VID-*` 防串号、协议级 Hook 拦截）与 ADR-0021（双段锚点上下文窗口、`parent_task_id/root_task_id/revision` 版本链）解决了基础串号与单片溯源问题，但在实际多集短剧与多轮抽卡微调场景中，底层**「单主聊 + 扁平目录」**模型已暴露出四类结构性痛点：

1. **超长线程膨胀与上下文漂移（`seq=684` 问题）**：
   - 核查 `internal/provider/meta_muse_provider.go`（`runCDPVideoGeneration` L2728–2737、`buildMuseVideoPromptWithOptions` L2524–2527）：当前所有自动视频生成任务均**硬编码导航至 `https://muse.ai/`（账号唯一的 Primary Chat 主会话）**，且提示词统一要求写入扁平工作空间 `"muse video"`。
   - 随着多任务持续灌入同一主聊，`chat_events` 序号迅速膨胀至 `seq=600+`。一方面 Muse 上游 LLM/Agent 的上下文窗口被大量历史废弃草稿、反复试错与无关镜头塞满，导致画面风格漂移、角色穿搭错乱与指令遵循度下降；另一方面 `FetchMuseChatAnchorContext` 不得不循环翻页拉取最多 240 条历史消息（`meta_muse_chat.go` L1808），并依赖复杂的正则启发式过滤器（`isMuseIndexOrSyncNoise`、`hasForeignMuseVid`、`hasForeignMusePathInText`）事后剔除噪音。
2. **多项目/多镜头串台与污染**：
   - 视频工坊手工出片、多轮 A/B 抽卡、以及不同短剧工程/集数/分镜全部混在同一主聊与 `"muse video"` 目录下。即便使用 ADR-0021 锚定前缀，仍存在误引相邻镜头文件、定稿与废弃试片混杂、以及每次微调污染整集上下文的问题。
3. **多账号号池切换导致 Workspace 物理割裂**：
   - `MetaMuseProvider.nextSession()`（`meta_muse_provider.go` L306–327）按轮询（Round-Robin）分配活跃账号；账号限流、失效或负载均衡换号时，新账号的 Muse 沙箱 `/workspace/` 内完全缺失上一账号生成的角色三视图、场景锚点图、对白音频与已定稿镜头。
   - 当前仅在 `MuseChatModal` 情形 B（原账号不可用）提供了前端人工下拉切换账号 + 附带单条本地原片/首帧图兜底（`muse_chat_handler.go` L295–308），缺乏**以统一资产库 v2（`user_assets`）为真源的跨账号自动按需懒同步机制**。
4. **短剧工坊与 MCP 缺少原生会话/目录隔离透传**：
   - `GatewayDramaExecutor.GenerateOrPollVideo`（`internal/handler/drama_executor.go` L1508–1521）仅向 `SubmitVideoTaskInternal` 透传了 `ProjectID`、`ProjectTitle`、`RoleName`、`ShotIndex`、`Source: "drama_canvas"`，未传递 `SeriesID`、`EpisodeNumber`、`Shot.ID` 或 Muse 会话/目录作用域。
   - 统一 MCP 工具 `studio_video_tasks`（`internal/handler/mcp_handler.go` L1087–1253）当前仅接收 `prompt/model/image_url/audio_url/duration/aspect_ratio/resolution`，不支持传入 `series_id` / `project_id` / `episode_id` / `shot_id` / `batch_id`，导致外部 Agent 驱动批量出片时无法自动隔离。
   - 前端 `ShortDramaStudio.tsx` 与 `DramaNodeInspector.tsx` 尚未直连 `MuseChatModal`（目前仅通过 `openInStudio("video", ...)` 跳出到视频工坊），无法在分镜节点上直接开启干净旁聊精修并一键回写镜头。

### 1.1 用户已确认的 5 项核心架构决策

| 编号 | 决策主题 | 已确认方案 |
| :--- | :--- | :--- |
| **D1** | **适用场景** | **视频工坊 + 短剧工坊双场景统一设计**：按项目/集/任务做会话隔离 + Workspace 沉淀可复用素材与成片。 |
| **D2** | **主聊 vs 旁聊分工** | 短剧按「集（episode）」、视频工坊按「批次或任务」建**轻量主聊**（仅存资产索引与定稿）；单条视频的多轮微调 / A-B 抽卡全部走**旁聊（Side Chat）**；定稿后将最终产物路径写回 Workspace，绝不污染主聊上下文。 |
| **D3** | **Workspace 目录与多账号同步** | 标准化路径 `sandbox://workspace/drama/{series_id}/{ep_id}/{refs,shots,finals}/` 与 `sandbox://workspace/studio/{batch_or_task}/`，配套精简 `manifest.md`（角色/场景/风格/已定稿清单）；资产真源为 `ai-web-free` 统一资产库 v2（`user_assets` / `studio_asset_vault`），多账号换号时按需懒同步缺失文件至目标账号 Workspace。 |
| **D4** | **生命周期与防膨胀** | 旁聊定稿即自动归档（再改则基于定稿文件起新的干净旁聊，仅载入定稿路径 + `manifest.md`）；主聊达到消息数/镜头数硬阈值自动滚动（Rollover）切新主聊，仅载入最新 `manifest.md` 索引，旧主聊只读归档。 |
| **D5** | **交互形态与 MCP 透出** | 底层默认自动编排（用户零心智负担）；`MuseChatModal` 顶部展示当前会话态（主聊/旁聊/已归档）、一键开干净旁聊、勾选引用 Workspace 文件；MCP 工具（`studio_video_tasks` / `drama_run` 等）原生透传 `series_id` / `project_id` / `shot_id` 自动隔离。 |

---

## 2. 现有代码与 Muse 协议能力盘点 (Codebase & Protocol Audit)

### 2.1 仓库关键模块现状核查

| 模块路径 | 当前职责与核心符号 | 与本 ADR 相关的缺口 |
| :--- | :--- | :--- |
| `internal/provider/meta_muse_protocol.go` | `MuseUpstreamMeta`、`museProtoHookJS`（拦截 `JSON.parse` 下的 `chat_events`、`delta.message_*`、`delta.presentation`、`delta.tool_*`、`agent.status` 与 `URL.createObjectURL`）、PR #48 确定的发送前基线墙（`captureMuseProtoBaseline`/`isPostBaselineCandidate`）、纯 Go 严格 VID 轮次匹配引擎 `matchMuseProtoState` 与 `saved_meta` 一致性校验、Noise-FS 读取 `extractMuseVideoViaNoiseFS`（`fs.raw` + `/fs/read`）。 | 仅覆盖「读取与事件监听」；缺少目录列举、文件写入/删除及旁聊/线程创建归档的协议封装与降级链（且实施时**严禁绕过或弱化 PR #48 基线墙与严格 VID 轮次归属校验**）。 |
| `internal/provider/meta_muse_chat.go` | `MuseChatSession`（已定义 `is_primary`、`is_thread`、`archived`、`status`、`can_send_messages`）、`museChatTransport`、`cdpMuseChatTransport`、`callMuseNoiseRPC`（通过 `globalThis.__hatchEarlyGatewayRuntimeState.activeRuntime.getSnapshot().sendRequest`）、`buildMuseChatRoutePath`（`/` 或 `/thread/<id>`）、`normalizeMuseWorkspacePath`、三级视频缓存物化、双段锚点提取 `FetchMuseChatAnchorContext`。 | 1) `museChatTransport` 缺少 `CreateSession/SideChat`、`ArchiveSession`、`ListWorkspaceFiles`、`WriteWorkspaceFile`、`StatWorkspaceFile`；<br>2) `SendAndWait` 仍走 DOM `textarea` + `input[type="file"]` + 点击发送，且无法向新创建的旁聊注入 Workspace 文件引用。 |
| `internal/provider/meta_muse_provider.go` | `MetaMuseProvider`、`nextSession()`、`acquireSessionLock`、`SubmitVideoTaskWithOptions`、`buildMuseVideoPromptWithOptions`、`runCDPVideoGeneration`、`prepareMuseReferenceMediaFile`。 | 1) `runCDPVideoGeneration` 每次冷启新无头 Chrome 并写死导航 `https://muse.ai/`；<br>2) `buildMuseVideoPromptWithOptions` 写死 `"muse video"` 工作空间；<br>3) `nextSession()` 无账号亲和（Session Affinity）偏好，无法优先复用已有同集主聊/已同步资产的账号。 |
| `internal/provider/video_options.go` | `VideoSubmitOptions{AspectRatio, Resolution}`。 | 缺少隔离路由上下文（`ScopeKey`、`SeriesID`、`ProjectID`、`EpisodeID`、`ShotID`、`BatchID`、`SessionMode`、`WorkspaceDir`、`WorkspaceRefs`、`PreferredAccountID`）。 |
| `internal/handler/muse_chat_handler.go` & `router.go` | 暴露 8 个管理端路由：`/admin/api/v1/providers/:provider/accounts/:id/muse-chat/{sessions,messages,anchor-context,send,tasks/:taskID,video,confirm,close}`。 | 缺少旁聊创建/归档、主聊 Rollover 查询/触发、Workspace 文件列表/上传/同步接口；`MuseChatConfirm` 未联动旁聊自动归档与 Workspace `finals/` 回写。 |
| `internal/handler/video_handler.go` | `VideoGenerationRequest`、`VideoTask`、`SubmitVideoTaskInternal`、`executeVideoTask`、`RegisterConfirmedMuseVideoWithProvenance`、`EnsureVideoLocal`。 | `VideoGenerationRequest` 已有 `ProjectID/ShotIndex/BatchID`，但缺 `SeriesID/EpisodeID/ShotID/MuseSessionMode/WorkspaceRefs`；`executeVideoTask` 未向 `MetaMuseProvider` 透传作用域与资产同步信息。 |
| `internal/handler/drama_executor.go` & `internal/drama/schema.go` | `DramaProject` 已具备 `ID`、`SeriesID`、`EpisodeNumber`、`CollectionID`、`Characters/Scenes/Props`（含 `VaultAssetID`）、`Shots`（含 `ID`、`Index`、`Keyframe`、`Audio`、`Video`、`ReferenceAssetIDs`）。`GenerateOrPollVideo` 调用 `videoHandler.SubmitVideoTaskInternal`。 | `GenerateOrPollVideo` 未传递 `SeriesID`、`EpisodeNumber`、`Shot.ID` 及所需同步的参考资产清单；定稿视频未自动同步到集 `manifest.md` 与 `finals/`。 |
| `internal/handler/asset_vault_handler.go` & `asset_vault_mcp_helpers.go` | 管理 `db.UserAsset`（表 `user_assets`），已具备 SHA-256 `ContentHash` 去重、`FilePath`、`URL`、`StorageType`、`BlobData`、`CollectionID`、`SourceRefID` 与本地/分层七牛读取能力。 | 尚未提供面向 Muse Workspace 的按需读取与跨账号同步协调器（`MuseWorkspaceSyncer`）。 |
| `internal/handler/mcp_handler.go` | 注册 `studio_video_tasks`（L1087）、`drama_run`（L672）、`studio_asset_vault`（L1377）等工具。 | `studio_video_tasks` 缺少 `series_id/project_id/episode_id/shot_id/batch_id/muse_session_mode/workspace_refs` 入参；`drama_run` 未透出/绑定本集 Muse 会话与同步策略。 |
| `internal/db/models.go` & `internal/db/db.go` | 纯 Go 零 CGO GORM 模型与 `CoreModels()`（支持 SQLite / Postgres / MySQL 及 `SyncEngine`）。`VideoTaskRecord` 已含 `UpstreamSessionID/MsgID/Seq/AssetPath` 与 `ProjectID/ShotIndex/BatchID/ParentTaskID/RootTaskID/Revision`。 | 缺少会话绑定与 Rollover 链持久化表、账号 Workspace 资产同步缓存表、`manifest.md` 版本快照表；`VideoTaskRecord` 缺少 `series_id/episode_id/shot_id/muse_binding_id` 等字段。 |
| `web/src/components/MuseChatModal.tsx` & `VideoStudio.tsx` & `ShortDramaStudio.tsx` | `MuseChatModal` 支持锚点聚焦/完整会话切换、跨账号兜底、会话下拉框（显示 `[主对话]`/`[子线程]`/`(已归档)`）、版本候选切换、确认定稿。 | 缺少主聊/旁聊/归档状态栏、一键开干净旁聊、Workspace 文件树勾选引用；`ShortDramaStudio` / `DramaNodeInspector` 未集成 `MuseChatModal`。 |

---

### 2.2 Muse 上游协议能力矩阵：已证实 vs 待抓包验证

当前仓库中所有 Muse 协议交互均运行于无头 Chrome CDP 上下文的 **Noise-XX 加密网关运行时**（`globalThis.__hatchEarlyGatewayRuntimeState.activeRuntime.getSnapshot().sendRequest(method, params)`）以及页面路由 `https://muse.ai/`（主聊）与 `https://muse.ai/thread/<session_id>`（子线程/旁聊）。

| 能力域 | 协议动作 / 入口 | 当前状态 | 仓库实证位置 | 备注 / 待抓包验证项 |
| :--- | :--- | :--- | :--- | :--- |
| **会话列表** | `sessions.list` (`{include_peer_sidechats: true}`) | **已证实可用** | `meta_muse_chat.go:2890` | 返回 `sessions[]`，已观测字段：`session_id`, `title`, `snippet`, `is_primary`, `is_thread`, `archived`, `status`, `can_send_messages`, `unread_count`, `created_at_ms`, `updated_at_ms`。**注意：`include_peer_sidechats: true` 直接印证上游存在原生旁聊实体。** |
| **会话详情/状态** | `sessions.get` (`{id: sessionID}`) | **已证实可用** | `meta_muse_chat.go:3236` | 返回会话 `status`（`completed` / `idle` / `errored` / `interrupted` / 运行态）。 |
| **历史消息拉取** | `chat.history` (`{limit, transcript_mode: "messages", session_id?, before_seq?, after_seq?}`) | **已证实可用** | `meta_muse_chat.go:2938, 3179` | 支持向前翻页 `before_seq` 与增量轮询 `after_seq`，返回 `has_more` + `chat_events[]`。 |
| **路由隔离** | `https://muse.ai/` vs `https://muse.ai/thread/<session_id>` | **已证实可用** | `meta_muse_chat.go:2662` | 切换 `session_id` 时可通过页面导航或 `session_id` 参数定位对应会话上下文。 |
| **实时流监听** | `JSON.parse` Hook (`delta.message_start/text_append/message_done`, `delta.presentation`, `delta.tool_start/done`, `agent.status`) | **已证实可用** | `meta_muse_protocol.go:336-367` | 可精确捕获生成产物 `path`（如 `sandbox://workspace/...`）、`variants.original`、`byte_len`、`seq`、`message_id`。 |
| **Workspace 文件读取** | `fs.raw` (`{path}`) 与 `/fs/read` (`{path, offset, len}`) | **已证实可用** | `meta_muse_protocol.go:1506-1574`, `meta_muse_chat.go:3344-3375` | `normalizeMuseWorkspacePath` 将 `sandbox://workspace/...` 与 `/home/hatch/workspace/...` 归一为 `/workspace/...`；`fs.raw` 返回 `Blob`，`/fs/read` 返回分块 `data_base64` + `eof`。 |
| **消息发送与附件上传** | DOM `textarea` + `input[type="file"]` (`chromedp.SetUploadFiles`) + 点击发送按钮 | **已证实可用（DOM 方式）** | `meta_muse_chat.go:2995-3080`, `meta_muse_provider.go:2807-2920` | 稳定但偏重页面 DOM；未证实是否可直接走 Noise RPC `chat.send`。 |
| **旁聊 / 线程创建** | 候选 RPC：`sessions.create` / `threads.create` / `sidechats.create`；或页面「新建线程/旁聊」按钮触发 | **缺失 · 需抓包验证** | 未实现 | 需在 PR 1 启动前抓包确认真实 method 名、入参（`title`, `parent_session_id`, `kind/type`, `is_thread`）与返回 `session_id`；同步记录 DOM 按钮选择器作为降级兜底。 |
| **旁聊归档 / 重命名 / 删除** | 候选 RPC：`sessions.archive` / `sessions.update` / `sessions.close` / `sessions.delete` | **缺失 · 需抓包验证** | 未实现 | `sessions.list` 已返回 `archived: bool` 字段，表明上游存在归档态；需抓包确认归档/取消归档 RPC 与错误码。 |
| **Workspace 目录列举 & Stat** | 候选 RPC：`fs.list` / `/fs/list` / `fs.ls` / `fs.stat` / `/fs/stat` / `fs.tree` | **缺失 · 需抓包验证** | 未实现 | 已知存在 `fs.raw` 与 `/fs/read` 两种命名风格，需抓包浏览器文件侧栏展开 `/workspace` 时实际发出的 `sendRequest` method 与响应结构（name/path/is_dir/size/mtime）。 |
| **Workspace 写入 / Mkdir / 移动 / 删除** | 候选 RPC：`fs.write` / `/fs/write` / `fs.mkdir` / `fs.upload` / `fs.rename` / `fs.delete` | **缺失 · 需抓包验证** | 未实现 | 需确认是否支持二进制分块或 Base64 直写 `/workspace/...`，以及最大单文件/分片大小限制。若不可用，启用第 8 节 L3 降级策略。 |

#### PR 1 前置实机抓包验证 Runbook（一次性、低成本）
在执行 PR 1 协议封装前，利用已有 `open_web`（`meta_muse_provider.go:1132`）打开已登录 Muse 账号的 Chrome DevTools Console，注入一段 15 行的非侵入式 `sendRequest` 探针（仅打印 method 名与参数键名，不记录 Cookie/凭据），依次人工点击「新建旁聊/线程 → 重命名 → 归档 → 打开右侧 Workspace 文件树 → 上传文件 → 移动/删除文件」，即可一次性锁定全部 Noise-XX RPC 方法名与 Schema，并固化到 `internal/provider/meta_muse_protocol_methods.go`。

---

## 3. 整体架构与双场景分工模型 (Architecture & Dual-Scenario Isolation)

### 3.1 统一作用域键（Scope Model）

视频工坊与短剧工坊共享同一套隔离原语，通过 `(scope_type, scope_key)` 唯一标识一个「主聊 + Workspace 根目录」隔离域：

| 场景 | `scope_type` | `scope_key` 规范 | 对应 Workspace 根目录 | 主聊职责 | 旁聊职责 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **短剧工坊（按集）** | `drama_episode` | `drama:{series_id}:{ep_id}` | `sandbox://workspace/drama/{series_id}/{ep_id}/` | 整集轻量主聊：仅存放本集资产索引（`manifest.md`）与各镜头定稿记录；达阈值自动 Rollover。 | 每个分镜（`shot_id`）的首次生成、A/B 抽卡、多轮口型/运镜精修均在独立旁聊进行；定稿后回写 `finals/` 并自动归档。 |
| **视频工坊（按批次）** | `studio_batch` | `studio:batch:{batch_id}` | `sandbox://workspace/studio/{batch_id}/` | 同一创作批次/精修链的轻量主聊：承载参考素材与当前最新定稿索引；达阈值自动 Rollover。 | 该批次下每次多轮微调 / 变体探索开独立旁聊；定稿回写 `finals/` 并归档。 |
| **视频工坊（单任务）** | `studio_task` | `studio:task:{root_task_id}` | `sandbox://workspace/studio/{root_task_id}/` | 无显式 `batch_id` / `project_id` 的独立视频任务，以 `root_task_id`（或首任务 `task_id`）自动归域。 | 点击「继续微调」时基于原片 + `manifest.md` 自动开启干净旁聊，定稿建立 `revision+1` 版本链并归档。 |

> **命名归一化规则**：
> - `series_id`：优先取 `DramaProject.SeriesID`；若单集工程未填写 `SeriesID`，自动回退为 `proj_{project_id}`。
> - `ep_id`：优先取 `fmt.Sprintf("ep%02d", proj.EpisodeNumber)`（当 `EpisodeNumber > 0`），否则取 `proj.ID`（或外部显式传入的 `episode_id`）。
> - 所有路径段均经过 `sanitizeMuseWorkspaceSegment` 清洗（仅允许 `[a-zA-Z0-9._-]`，长度 ≤ 64，严禁 `..`、`/`、`\` 与空白字符）。

### 3.2 端到端编排架构图

```mermaid
flowchart TD
    subgraph Entry["统一入口（ADR-0024 零旁路）"]
        UI_V["视频工坊 VideoStudio + MuseChatModal"]
        UI_D["短剧工坊 ShortDramaStudio + NodeInspector"]
        MCP["统一 MCP: studio_video_tasks / drama_run / studio_asset_vault"]
    end

    subgraph Orchestrator["Muse 会话与 Workspace 编排层 (internal/provider + internal/handler)"]
        Router["Scope 路由解析器<br/>drama:{series}/{ep} | studio:{batch_or_task}"]
        BindingMgr["主聊/旁聊生命周期管理器<br/>Master Binding + Auto Rollover + SideChat Archive"]
        Syncer["跨账号按需懒同步器<br/>MuseWorkspaceSyncer (SHA-256 差量同步)"]
        ManifestGen["manifest.md 生成与校验器"]
    end

    subgraph SoT["本地持久化真源 (零 CGO GORM SQLite/PG)"]
        Vault[("user_assets<br/>统一资产库 v2")]
        BindDB[("muse_session_bindings<br/>主聊/旁聊/Rollover 链")]
        SyncDB[("muse_workspace_sync_cache<br/>账号×资产同步缓存")]
        ManiDB[("muse_workspace_manifests<br/>manifest.md 快照")]
        VidDB[("video_task_records<br/>版本链与任务元数据")]
    end

    subgraph MuseLayer["Meta Muse 协议适配与降级层"]
        CapProbe["协议能力探测 (L1~L4 降级路由)"]
        NoiseRPC["Warm CDP + Noise-XX RPC<br/>sessions.* / chat.history / fs.*"]
        Fallback["优雅降级通道<br/>独立 Thread + DOM 上传 + 虚拟目录"]
    end

    UI_V & UI_D & MCP --> Router
    Router --> BindingMgr
    Router --> Syncer
    BindingMgr --> ManifestGen
    Syncer <--> Vault
    Syncer <--> SyncDB
    BindingMgr <--> BindDB
    ManifestGen <--> ManiDB
    BindingMgr --> VidDB
    BindingMgr & Syncer --> CapProbe
    CapProbe --> NoiseRPC
    CapProbe -. "API 不可用时无缝降级" .-> Fallback
```

---

## 4. 数据模型设计 (Zero-CGO Database Schema)

严格遵守 `AGENTS.md` 约束：**纯 Go 零 CGO（`glebarez/sqlite` / PostgreSQL / MySQL）**，所有新增模型注册进 `internal/db/db.go` 的 `CoreModels()`（`computeSchemaFingerprint` 自动识别结构变更并触发增量 `AutoMigrate`，同时兼容云端双向 `SyncEngine`）。

### 4.1 新增表 1：`muse_session_bindings`（主聊/旁聊绑定与 Rollover 链）

对应模型 `db.MuseSessionBindingRecord`（新增于 `internal/db/models.go`）：

```go
type MuseSessionBindingRecord struct {
	ID                string     `gorm:"primaryKey;size:64" json:"id"`                              // "msb_" + uuid[:12]
	ScopeType         string     `gorm:"size:32;not null;index:idx_msb_scope" json:"scope_type"`    // drama_episode | studio_batch | studio_task
	ScopeKey          string     `gorm:"size:192;not null;index:idx_msb_scope" json:"scope_key"`    // drama:{series}:{ep} | studio:{batch_or_task}
	SeriesID          string     `gorm:"size:64;index" json:"series_id,omitempty"`
	ProjectID         string     `gorm:"size:64;index" json:"project_id,omitempty"`
	EpisodeID         string     `gorm:"size:64;index" json:"episode_id,omitempty"`
	ShotID            string     `gorm:"size:64;index" json:"shot_id,omitempty"`                    // 旁聊专属：短剧分镜 ID
	BatchID           string     `gorm:"size:64;index" json:"batch_id,omitempty"`
	RootTaskID        string     `gorm:"size:64;index" json:"root_task_id,omitempty"`               // 视频工坊版本链根任务 ID

	Role              string     `gorm:"size:24;not null;index" json:"role"`                        // master | sidechat
	ProtocolMode      string     `gorm:"size:32;not null;default:'native_sidechat'" json:"protocol_mode"` // native_sidechat | degraded_thread | legacy_primary
	Status            string     `gorm:"size:24;not null;default:'active';index" json:"status"`     // active | archiving | archived | rolled_over | failed

	AccountID         string     `gorm:"size:128;not null;index:idx_msb_acct_sess" json:"account_id"`
	AccountEmail      string     `gorm:"size:128;index" json:"account_email,omitempty"`
	UpstreamSessionID string     `gorm:"size:128;index:idx_msb_acct_sess" json:"upstream_session_id"`
	Title             string     `gorm:"size:255" json:"title,omitempty"`
	WorkspaceDir      string     `gorm:"size:255;not null" json:"workspace_dir"`                    // /workspace/drama/{series}/{ep} 或 /workspace/studio/{batch}
	ManifestVersion   int        `gorm:"default:0" json:"manifest_version"`                         // 创建/最近同步时注入的 manifest 版本号

	// 主聊 Rollover 链 & 旁聊归属链
	MasterBindingID   string     `gorm:"size:64;index" json:"master_binding_id,omitempty"`          // 旁聊指向所属主聊 binding ID
	RootBindingID     string     `gorm:"size:64;index" json:"root_binding_id,omitempty"`            // Rollover 链首节点 ID
	PrevBindingID     string     `gorm:"size:64;index" json:"prev_binding_id,omitempty"`            // 上一代主聊 / 上一轮定稿旁聊
	NextBindingID     string     `gorm:"size:64;index" json:"next_binding_id,omitempty"`            // 滚动后的新一代主聊
	Generation        int        `gorm:"default:1" json:"generation"`                               // 主聊滚动代数（1, 2, 3...）或同镜头旁聊轮次

	// 防膨胀统计计数器
	MessageCount      int        `gorm:"default:0" json:"message_count"`
	ShotCount         int        `gorm:"default:0" json:"shot_count"`                               // 本代主聊承载/定稿的镜头数
	LastSeq           int64      `gorm:"default:0" json:"last_seq"`                                 // 上游最新 seq
	ConfirmedTaskID   string     `gorm:"size:64;index" json:"confirmed_task_id,omitempty"`          // 旁聊定稿关联的视频任务 ID
	ConfirmedPath     string     `gorm:"size:255" json:"confirmed_path,omitempty"`                  // 旁聊定稿写入 finals/ 的 workspace 路径
	ArchiveReason     string     `gorm:"size:128" json:"archive_reason,omitempty"`                  // confirmed | rollover_seq | rollover_msgs | rollover_shots | manual | account_switch
	MetaJSON          string     `gorm:"type:text" json:"meta_json,omitempty"`

	LastActivityAt    *time.Time `gorm:"index" json:"last_activity_at,omitempty"`
	ArchivedAt        *time.Time `json:"archived_at,omitempty"`
	CreatedAt         time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt         time.Time  `gorm:"index" json:"updated_at"`
}

func (MuseSessionBindingRecord) TableName() string { return "muse_session_bindings" }
```

**关键索引策略**：
- `idx_msb_scope(scope_type, scope_key)`：O(1) 查找某集/某批次的 `active` 主聊或全部旁聊列表；
- `idx_msb_acct_sess(account_id, upstream_session_id)`：从 Muse 上游会话反查本地业务作用域；
- 业务层软唯一约束：同一 `(scope_key, account_id, role='master', status='active')` 仅允许存在 1 条记录（写入在事务 + 作用域互斥锁内完成）。

### 4.2 新增表 2：`muse_workspace_sync_cache`（多账号 Workspace 懒同步缓存表）

对应模型 `db.MuseWorkspaceSyncCacheRecord`：

```go
type MuseWorkspaceSyncCacheRecord struct {
	ID             string     `gorm:"primaryKey;size:64" json:"id"`                                     // "mws_" + uuid[:12]
	AccountID      string     `gorm:"size:128;not null;uniqueIndex:idx_mws_acct_path" json:"account_id"`
	WorkspacePath  string     `gorm:"size:255;not null;uniqueIndex:idx_mws_acct_path" json:"workspace_path"` // 归一化 /workspace/...
	ScopeKey       string     `gorm:"size:192;index" json:"scope_key,omitempty"`
	VaultAssetID   string     `gorm:"size:64;index" json:"vault_asset_id,omitempty"`                    // 对应 user_assets.id（或视频任务 ID）
	SourceRefType  string     `gorm:"size:32;default:'vault_asset'" json:"source_ref_type"`             // vault_asset | video_task | gallery_work | manifest | inline
	SourceRefID    string     `gorm:"size:128;index" json:"source_ref_id,omitempty"`
	ContentHash    string     `gorm:"size:64;not null;index" json:"content_hash"`                       // SHA-256 hex，用于差量跳过判断
	FileSize       int64      `gorm:"default:0" json:"file_size"`
	MimeType       string     `gorm:"size:128" json:"mime_type,omitempty"`
	SyncMethod     string     `gorm:"size:32;default:'noise_fs_write'" json:"sync_method"`              // noise_fs_write | dom_upload | upstream_native
	Status         string     `gorm:"size:24;default:'synced';index" json:"status"`                     // pending | synced | stale | failed
	LastError      string     `gorm:"type:text" json:"last_error,omitempty"`
	LastVerifiedAt *time.Time `json:"last_verified_at,omitempty"`
	SyncedAt       *time.Time `json:"synced_at,omitempty"`
	CreatedAt      time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt      time.Time  `gorm:"index" json:"updated_at"`
}

func (MuseWorkspaceSyncCacheRecord) TableName() string { return "muse_workspace_sync_cache" }
```

### 4.3 新增表 3：`muse_workspace_manifests`（`manifest.md` 本地真源快照）

对应模型 `db.MuseWorkspaceManifestRecord`：

```go
type MuseWorkspaceManifestRecord struct {
	ScopeKey        string     `gorm:"primaryKey;size:192" json:"scope_key"`
	ScopeType       string     `gorm:"size:32;not null;index" json:"scope_type"`
	WorkspaceDir    string     `gorm:"size:255;not null" json:"workspace_dir"`
	ManifestPath    string     `gorm:"size:255;not null" json:"manifest_path"` // {workspace_dir}/manifest.md
	Version         int        `gorm:"default:1" json:"version"`
	ContentHash     string     `gorm:"size:64;not null" json:"content_hash"`
	ContentMD       string     `gorm:"type:text;not null" json:"content_md"`
	StructuredJSON  string     `gorm:"type:text" json:"structured_json,omitempty"` // 便于结构化增删定稿条目
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `gorm:"index" json:"updated_at"`
}

func (MuseWorkspaceManifestRecord) TableName() string { return "muse_workspace_manifests" }
```

### 4.4 既有模型增量扩展（完全向后兼容）

1. **`db.VideoTaskRecord`（`internal/db/models.go`）与 `VideoTask`（`internal/handler/video_handler.go`）** 新增可空字段：
   - `SeriesID string` (`gorm:"size:64;index"`)
   - `EpisodeID string` (`gorm:"size:64;index"`)
   - `ShotID string` (`gorm:"size:64;index"`)
   - `MuseBindingID string` (`gorm:"size:64;index"`)
   - `MuseSessionRole string` (`gorm:"size:24"`) — `master` | `sidechat` | `legacy`
   - `MuseWorkspaceDir string` (`gorm:"size:255"`)
2. **`provider.VideoSubmitOptions`（`internal/provider/video_options.go`）** 新增可选路由块：
   - `MuseRoute *MuseRouteOptions`（含 `ScopeType`, `ScopeKey`, `SeriesID`, `ProjectID`, `EpisodeID`, `ShotID`, `BatchID`, `SessionMode` (`auto` | `sidechat` | `master`), `WorkspaceDir`, `WorkspaceRefs []string`, `PreferredAccountID`, `RequiredVaultAssetIDs []string`）。其他视频供应商（SiliconFlow / DashScope / Jimeng / Gemini）完全忽略该字段，零侵入。

---

## 5. Workspace 目录规范与 `manifest.md` 模板

### 5.1 标准化目录树

在任意 Muse 账号的沙箱根路径 `/workspace`（对外 URI 均标准化为 `sandbox://workspace/...`，经 `normalizeMuseWorkspacePath` 双向映射）下，强制按以下层级组织文件，彻底替代旧版单一扁平目录 `"muse video"`：

```text
sandbox://workspace/
├── drama/
│   └── {series_id}/
│       └── {ep_id}/
│           ├── manifest.md                       # 本集精简索引（角色/场景/画风/已定稿清单，≤1.5KB）
│           ├── refs/                             # 从资产库 v2 懒同步过来的母版参考素材
│           │   ├── char_{char_id}_{shortHash}.png
│           │   ├── scene_{scene_id}_{shortHash}.png
│           │   ├── prop_{prop_id}_{shortHash}.png
│           │   └── audio_{shot_id}_{shortHash}.mp3
│           ├── shots/                            # 旁聊过程抽卡/微调草稿产物（可清理）
│           │   └── {shot_id}/
│           │       ├── kf_{shortHash}.png        # 本镜头首帧图
│           │       └── take_v{rev}_{vid_id}.mp4  # 过程候选片
│           └── finals/                           # 本集已确认定稿成片（主聊与下轮旁聊唯一引用源）
│               └── {shot_id}_final_v{rev}.mp4
└── studio/
    └── {batch_or_task}/
        ├── manifest.md                           # 本批次/任务精简索引
        ├── refs/                                 # 参考图/参考视频/参考音频
        ├── takes/                                # 旁聊过程试片
        └── finals/                               # 定稿视频（支持 v1, v2, ... 版本链）
            └── final_v{rev}_{task_id}.mp4
```

**路径规范关键约束**：
- **带短哈希文件名**：`refs/` 下所有从 `user_assets` 同步的文件均带 `ContentHash[:8]`，实现内容不可变寻址，杜绝同名覆盖导致的缓存陈旧。
- **单向定稿写入**：旁聊生成的中间试片落在 `shots/{shot_id}/` 或 `takes/`；只有当用户/流水线确认定稿时，才将最终版本复制/落盘至 `finals/` 并更新 `manifest.md`。
- **路径兼容**：`normalizeMuseWorkspacePath`（`meta_muse_chat.go:277`）保持对旧版 `/workspace/muse video/...` 历史记录的完全兼容。

### 5.2 精简 `manifest.md` 模板

`manifest.md` 是**主聊 Rollover 与干净旁聊冷启动的唯一上下文桥梁**，设计原则：**结构化、去冗余、硬上限 ≤ 1500 字符（约 400~600 tokens）**，只记录事实锚点与路径，不写入长段聊天流水。

```markdown
# Workspace Manifest · {scope_key} (v{version})
- Updated: {YYYY-MM-DD HH:mm:ss UTC}
- Scenario: drama_episode | studio_batch | studio_task
- Title: {project_title_or_batch_label}
- Aspect / Style: {aspect_ratio} | {style_snapshot_<=120chars}
- Continuity Locks: {compact_lock_phrases_<=200chars}

## 1. Visual & Audio Refs (Source: Asset Vault v2)
- [char] {角色名} (`{char_id}`): `sandbox://workspace/.../refs/char_xxx_a1b2c3d4.png` — {一句话核心特征}
- [scene] {场景名} (`{scene_id}`): `sandbox://workspace/.../refs/scene_xxx_e5f6g7h8.png` — {光影/环境要点}
- [prop] {道具名} (`{prop_id}`): `sandbox://workspace/.../refs/prop_xxx_99aabbcc.png`

## 2. Confirmed Finals
| Shot / Item | Rev | Task ID | Workspace Final Path | Duration | Note |
| :--- | :--- | :--- | :--- | :--- | :--- |
| shot-1 (第1镜) | v2 | vtask_abc123 | `sandbox://workspace/.../finals/shot-1_final_v2.mp4` | 5s | 已定稿·缓推近景 |
| shot-2 (第2镜) | v1 | vtask_def456 | `sandbox://workspace/.../finals/shot-2_final_v1.mp4` | 5s | 已定稿·对白口型 |

## 3. Rules
- 仅引用本清单与当前任务明确指定的 `sandbox://workspace/...` 文件，严禁复用历史废弃草稿。
- 过程试片输出至 `shots/` 或 `takes/`，定稿产物归档至 `finals/`。
```

**触发 `manifest.md` 刷新的 4 个时机**：
1. 作用域首次初始化（建集 / 建批次主聊）；
2. `DramaProject` 角色/场景/道具资产锚点更新或新增参考素材入 `refs/`；
3. 任意旁聊/视频任务定稿（`MuseChatConfirm` 或短剧 `video.clip:{shot}` 节点标记 `ready`），增量追加/替换「Confirmed Finals」对应行；
4. 主聊触发自动 Rollover 时，确保最新 `manifest.md`（`version` 递增）同步写入目标账号 Workspace 后再启动新主聊。

---

## 6. 旁聊生命周期状态机与主聊自动 Rollover 算法

### 6.1 旁聊（Side Chat）生命周期状态机

```mermaid
stateDiagram-v2
    [*] --> CREATED: 触发单镜头生成 / 点击继续微调 / 一键新旁聊
    CREATED --> ACTIVE: 绑定上游旁聊(L1)或降级Thread(L2)<br/>懒同步缺失 refs + 写入最新 manifest.md
    ACTIVE --> REFINING: 用户/流水线发送首轮或追问指令<br/>(仅引用 manifest.md + 本镜头/定稿路径)
    REFINING --> REFINING: 多轮微调 / A-B 抽卡<br/>(若本旁聊轮次 > 12 自动建议切新干净旁聊)
    REFINING --> CONFIRMED: 用户确认成片 / 短剧质检通过<br/>落盘本地 + 写回 Workspace finals/ + 更新 manifest.md
    CONFIRMED --> ARCHIVING: 触发自动归档 (MuseChatConfirm / Drama ready)
    ARCHIVING --> ARCHIVED: 上游 sessions.archive 成功(L1)<br/>或本地标记 archived 只读(L2)
    ACTIVE --> FAILED: 上游报错 / 账号失效
    REFINING --> FAILED: 连续超时 / 换号中止
    FAILED --> ARCHIVED: 换号重建新旁聊时归档旧记录
    ARCHIVED --> [*]: 定稿后若需再改 -> 新建干净旁聊(Gen+1)<br/>仅载入 finals/ 定稿路径 + manifest.md
```

**旁聊核心不变量（Invariants）**：
1. **定稿即归档**：`ConfirmMuseChat` 成功定稿并落盘 `finals/` 后，自动执行旁聊归档（`status = archived`、`archive_reason = confirmed`），并把定稿摘要（仅 1 行路径 + 任务 ID）同步更新至 `manifest.md`，**无需再向主聊灌入多轮试错过程**。
2. **定稿后再改 = 干净重启**：对已归档/已定稿的镜头再次点击「继续微调」或重试时，绝不重开旧旁聊，而是创建一个全新的干净旁聊（`generation = prev.generation + 1`, `prev_binding_id = prev.id`），初始上下文**仅挂载上一次定稿文件 `sandbox://workspace/.../finals/{shot}_final_v{k}.mp4`（及对应首帧图）+ 最新 `manifest.md`**，上下文长度恒定为 O(1)。
3. **单旁聊自身防膨胀**：若创作者在未定稿状态下于同一旁聊内持续抽卡超过阈值（默认 `sidechat_max_messages = 24` 或 `sidechat_max_turns = 10`），后端返回 `suggest_fresh_sidechat: true`，前端顶部弹出轻提示「当前微调轮次较多，建议基于当前最佳候选一键开干净旁聊」。

### 6.2 主聊（Master Chat）自动 Rollover 算法

主聊仅承载集/批次级资产初始化与定稿汇总，但长期连载或大批量任务仍可能累积历史事件。因此设计确定性自动 Rollover 算法，彻底杜绝 `seq=684` 问题。

#### 硬阈值配置（默认内建，可通过 `SystemSettingRecord` 覆盖）
| 配置键（`system_setting_records`） | 默认值 | 含义 |
| :--- | :--- | :--- |
| `muse.master_rollover.max_messages` | `40` | 单代主聊累计消息数硬上限 |
| `muse.master_rollover.max_seq` | `120` | 单代主聊上游 `last_seq` 硬上限（含工具调用/中间事件） |
| `muse.master_rollover.max_shots` | `12` | 单代主聊承载定稿镜头/任务数硬上限 |
| `muse.master_rollover.max_age_days` | `7` | 单代主聊最大存活天数（跨周连载自动换新） |
| `muse.sidechat.max_turns_hint` | `10` | 单旁聊建议切新旁聊的提醒轮次 |

#### Rollover 判定与执行伪代码
```go
func (m *MuseSessionManager) EnsureActiveMaster(ctx context.Context, scope MuseScope, acct *metaMuseSession) (*db.MuseSessionBindingRecord, error) {
    unlock := m.lockScope(scope.ScopeKey) // 作用域级互斥锁，防止并发重复 Rollover
    defer unlock()

    cur, err := m.findActiveMaster(scope.ScopeKey, acct.SessionID)
    if err == nil && cur != nil {
        // 同步最新统计（优先本地计数，定期或接近阈值 80% 时校正上游 last_seq）
        reason := evaluateRolloverReason(cur, m.rolloverCfg())
        if reason == "" {
            return cur, nil
        }
        return m.rolloverMasterLocked(ctx, scope, acct, cur, reason)
    }
    return m.createFreshMasterLocked(ctx, scope, acct, nil, "")
}

func (m *MuseSessionManager) rolloverMasterLocked(
    ctx context.Context,
    scope MuseScope,
    acct *metaMuseSession,
    oldMaster *db.MuseSessionBindingRecord,
    reason string,
) (*db.MuseSessionBindingRecord, error) {
    // 1. 生成/刷新最新 manifest.md（合并所有已定稿 finals 与资产库锚点）并写入目标账号 Workspace
    manifest, err := m.syncer.EnsureManifestSynced(ctx, scope, acct)
    if err != nil {
        return nil, err
    }

    // 2. 通过协议适配层创建新一代主聊（L1 原生会话 / L2 独立 Thread）
    newGen := oldMaster.Generation + 1
    title := fmt.Sprintf("[%s] %s · Master #%d", scope.ShortTag(), scope.DisplayTitle(), newGen)
    createdSess, protoMode, err := m.transport.CreateSessionWithFallback(ctx, acct, CreateMuseSessionReq{
        Kind:         "master",
        Title:        title,
        WorkspaceDir: scope.WorkspaceDir,
    })
    if err != nil {
        return nil, err
    }

    // 3. 向新主聊仅注入 1 条极简引导上下文（指向 manifest.md 路径 + 核心索引，不搬运旧聊天记录）
    //    注：可采用“首条业务消息延迟注入”策略，避免空主聊浪费额外一次 LLM 往返！
    newRec := &db.MuseSessionBindingRecord{
        ID:                newBindingID(),
        ScopeType:         scope.ScopeType,
        ScopeKey:          scope.ScopeKey,
        // ... series/project/episode/batch 字段 ...
        Role:              "master",
        ProtocolMode:      protoMode,
        Status:            "active",
        AccountID:         acct.SessionID,
        AccountEmail:      acct.Email,
        UpstreamSessionID: createdSess.SessionID,
        Title:             title,
        WorkspaceDir:      scope.WorkspaceDir,
        ManifestVersion:   manifest.Version,
        RootBindingID:     firstNonEmpty(oldMaster.RootBindingID, oldMaster.ID),
        PrevBindingID:     oldMaster.ID,
        Generation:        newGen,
    }

    // 4. 事务原子切换：写入新主聊 + 冻结旧主聊为 rolled_over（只读归档）+ 回填 NextBindingID
    if err := m.commitRolloverTx(oldMaster, newRec, reason); err != nil {
        return nil, err
    }

    // 5. 异步尽力归档旧上游会话（失败不阻塞主流程，仅记录审计日志）
    go m.bestEffortArchiveUpstream(acct, oldMaster)
    return newRec, nil
}
```

**工程亮点**：
- **零空转开销**：新建主聊采用「延迟引导（Lazy Bootstrap）」——只有当主聊真正需要发送消息时，才在首条指令前附加最新 `manifest.md` 索引；而在大多数短剧场景中，主聊本身只需持有 `WorkspaceDir` + `manifest.md` + 归属关系，实际生成与微调都在旁聊完成，极大节省上游额度与时间。
- **双阈值触发**：既在每次写入前检查（Pre-flight Check），也在旁聊定稿回写计数递增后检查，保证 `last_seq` 永远被压制在安全区间（< 120）内。

---

## 7. 资产库 v2 跨账号按需懒同步机制 (Cross-Account Lazy Sync)

### 7.1 单一真源原则

- **唯一真源（Single Source of Truth）**：本地/云端 `ai-web-free` 统一资产库 v2（`db.UserAsset` / `user_assets` 表，配合 `TieredStorageEngine` 本地磁盘 + 七牛云 L2）。
- **Muse 账号沙箱定位**：每个 Muse 账号的 `/workspace/` 仅被视为**易失性的远端执行缓存（Ephemeral Compute Cache）**。账号随时可能限流、封禁或轮换，系统绝不假设某个素材只存在于特定 Muse 账号内。

### 7.2 账号亲和 + 按需懒同步流程

```mermaid
sequenceDiagram
    participant Caller as VideoHandler / DramaExecutor / MCP
    participant Pool as MetaMuseProvider (Affinity Picker)
    participant Syncer as MuseWorkspaceSyncer
    participant DB as SQLite/PG (user_assets + sync_cache)
    participant Muse as 目标账号 Muse Workspace

    Caller->>Pool: 提交任务 (scope_key, required_assets[], preferred_account_id?)
    Pool->>DB: 查询该 scope_key 最近活跃且健康的绑定账号
    alt 原绑定账号活跃且未冷却
        Pool-->>Caller: 命中账号亲和 (Account A)
    else 原账号限流/失效/并发忙碌
        Pool-->>Caller: 轮询挑选健康替代账号 (Account B)
    end

    Caller->>Syncer: EnsureAssetsSynced(Account, scope, required_assets + manifest.md)
    Syncer->>DB: 解析每个资产的 ContentHash(SHA-256) 与本地/七牛二进制
    Syncer->>DB: 批量查 muse_workspace_sync_cache WHERE account_id=? AND workspace_path IN (?)
    loop 仅处理缺失或 ContentHash 不一致的文件
        alt 账号支持 L1 Noise fs.write
            Syncer->>Muse: fs.mkdir(parentDir) + fs.write(workspacePath, bytes)
            Syncer->>DB: UPSERT sync_cache (status='synced', method='noise_fs_write')
        else 降级 L3（fs.write 不可用）
            Syncer-->>Caller: 返回待随消息 DOM 上传的本地临时文件列表 + 目标落盘路径指令
            Note over Syncer,DB: 随首条旁聊消息完成上传后，标记 status='synced', method='dom_upload'
        end
    end
    Syncer-->>Caller: 返回所有已就绪的 sandbox://workspace/... 引用路径清单
```

### 7.3 关键边界与优化
1. **账号亲和调度（Soft Affinity）**：为 `MetaMuseProvider` 增加 `pickSessionWithAffinity(scopeKey, preferredAccountID)`——优先复用该 `scope_key` 已建立主聊且处于 `active`、未冷却的账号，把跨账号同步频率降至最低；一旦该账号限流、报错或被禁用，立即无缝切换至下一个活跃账号并触发按需懒同步。
2. **仅同步「当前镜头/任务实际需要」的文件（Lazy, Not Eager）**：换号时绝不全量同步整部剧的几十个文件，只同步：
   - 本集 `manifest.md`（≤ 1.5KB）；
   - 当前镜头直接引用的素材（首帧图 `shot.Keyframe`、出场角色锚点图 `Character.VaultAssetID`、当前场景图 `Scene.VaultAssetID`、关键道具图 `Prop.VaultAssetID`、对白音频 `shot.Audio`、或续调时的上版定稿视频）。
3. **并发去重（Singleflight）与校验**：同一 `(account_id, workspace_path)` 并发同步通过内存 `singleflight` 合并；当检测到上游返回「文件不存在」（沙箱重置或过期）时，自动将该行 `sync_cache` 置为 `stale` 并重试一次重传。
4. **单文件大小与零 CGO 约束**：二进制读取直接复用 `AssetVaultHandler` / `VideoHandler.EnsureVideoLocal` / `storage.StorageEngine`，单文件限制沿用 `maxAssetUploadBytes`（50MB，视频 64MB），分片写入通过浏览器内 Noise-XX 通道分块（1MB/chunk）防止 OOM。

---

## 8. 协议降级策略 (Graceful Degradation Matrix)

由于 Meta Muse 属于逆向 Web 网关，其 Noise-XX 内部 RPC 方法可能随账号灰度或官方前端更新发生变化。因此，本架构将**业务模型与协议实现彻底解耦**，通过运行期能力探测器 `MuseProtocolCapabilities` 实现 **L1 → L2 → L3 → L4 四级无损降级**：

| 降级层级 | 适用条件（探测结果） | 旁聊实现方式 | Workspace 读写实现 | 架构一致性保证 |
| :--- | :--- | :--- | :--- | :--- |
| **L1 · 全原生协议模式**（目标态） | `sidechat_create` + `session_archive` + `fs.list` + `fs.write` 均探测成功 | 直接调用原生旁聊 RPC 创建/列举/归档，URL 导航 `/thread/<id>` | Noise-XX `fs.list` / `fs.write` / `fs.raw` 直读写标准化目录 | 100% 最佳体验与零 Token 同步开销。 |
| **L2 · 独立轻量 Thread 降级模式**（关键兜底） | 旁聊原生创建/归档 RPC 不可用，但 `/thread/<id>` 或新建普通线程可用 | **优雅降级为「独立轻量 Thread + 同目录 Workspace 引用」**：通过 `sessions.create` 或 CDP 点击「新建对话/Thread」创建干净独立线程，记录 `protocol_mode="degraded_thread"`；归档时在本地 `muse_session_bindings` 标记 `status="archived"`（后续永不复用），上游尽力归档但不强依赖。 | 同 L1（若 `fs.*` 可用）或配合 L3 | **业务语义、目录规范、`manifest.md`、Rollover 与 UI 状态完全一致！** 对用户与 MCP 调用方完全透明。 |
| **L3 · DOM 上传 + 虚拟目录降级模式** | Noise `fs.write` 或 `fs.list` 不可用（仅保留已证实的 `fs.raw` / `/fs/read`） | 同 L1 或 L2 | **写降级**：沿用现有已证实的 `chromedp.SetUploadFiles('input[type="file"]')` 随旁聊首条消息上传缺失参考文件，并在首轮系统提示要求 Agent 将定稿写入 `sandbox://workspace/.../finals/`；<br>**列举降级**：合并本地 `muse_workspace_sync_cache` + `muse_workspace_manifests` + `chat.history` 中解析的 `resources/videos` 生成虚拟 Workspace 文件树。 | 仍保证跨账号可用、目录隔离、前端可勾选引用已知 Workspace 文件。 |
| **L4 · 兼容旧主聊兜底模式** | 某账号禁止新建任何子线程（仅允许 Primary Chat） | 退化为 `protocol_mode="legacy_primary"`，继续复用 ADR-0021 双段锚点窗口 + `VID-*` 过滤与结构化引用前缀。 | 同 L3 | 100% 向后兼容历史数据，绝不因上游改版导致全量不可用。 |

**能力探测与缓存机制**：
- 每个账号首次建立 Warm CDP 会话时，轻量探测支持的 RPC 能力并将结果缓存在内存（TTL 30 分钟，且支持按错误特征即时降级，如返回 `unknown method` / `404` / `not_supported` 时自动降级并记录审计事件 `audit.Entry`）。
- 为避免频繁探测触发风控，探测仅在真实业务需要执行该动作时**按需惰性触发（Lazy Probe）**，绝不在后台轮询刷未知 RPC。

---

## 9. API、MCP 契约与前端交互设计

### 9.1 新增 / 扩展管理端 REST API（`internal/handler/muse_chat_handler.go` & `router.go`）

在现有 `/admin/api/v1/providers/:provider/accounts/:id/muse-chat/*` 路由族下增量扩展（完全兼容既有 8 个端点）：

| Method & Path | 职责 | 关键参数 / 响应 |
| :--- | :--- | :--- |
| `GET .../muse-chat/bindings` | 查询作用域（`scope_key` / `project_id` / `series_id` / `shot_id`）对应的主聊、Rollover 历史链与旁聊列表 | Query: `scope_key`, `project_id`, `series_id`, `episode_id`, `shot_id`, `include_archived` → 返回 `{master, rollover_chain[], sidechats[], protocol_mode}` |
| `POST .../muse-chat/sidechats` | 一键创建干净旁聊（支持基于某定稿视频 / 镜头 / 勾选的 Workspace 文件初始化） | Body: `{scope_type, scope_key, series_id?, project_id?, episode_id?, shot_id?, batch_id?, parent_task_id?, title?, workspace_refs[], seed_video_path?, force_new: true}` → 返回 `{binding, session, synced_files[], manifest_version}` |
| `POST .../muse-chat/bindings/:bindingID/archive` | 手动归档指定旁聊或主聊 | Body: `{reason?}` → 触发上游归档（或 L2 本地只读归档）并返回更新后的 binding |
| `POST .../muse-chat/bindings/:bindingID/rollover` | 手动触发主聊 Rollover（正常由系统自动触发，此接口供运维/调试与 UI 显式操作） | 返回 `{old_binding, new_binding, manifest_version}` |
| `GET .../muse-chat/workspace/files` | 列举当前作用域 Workspace 标准化目录下的文件（支持按 `refs` / `shots` / `finals` 分组及同步态标识） | Query: `scope_key` 或 `workspace_dir` → 返回 `{workspace_dir, source: "noise_fs"|"virtual_cache", manifest_version, files: [{path, name, group, size, synced, vault_asset_id?, local_url?}]}` |
| `POST .../muse-chat/workspace/sync` | 显式触发指定资产/清单同步至目标账号 Workspace | Body: `{scope_key, vault_asset_ids[], include_manifest: true}` → 返回 `{synced[], skipped[], fallback_uploads[]}` |
| `POST .../muse-chat/send`（扩展） | 新增可选字段：`binding_id`, `scope_key`, `workspace_refs []string`, `auto_create_sidechat bool` | 自动在发送前完成缺失 `workspace_refs` 懒同步并在 Prompt 中注入标准化 `sandbox://workspace/...` 引用清单；响应更新 `binding` 计数 |
| `POST .../muse-chat/confirm`（扩展） | 新增可选字段：`binding_id`, `scope_key`, `write_back_final bool`（默认 `true`）, `archive_sidechat bool`（默认 `true`） | 定稿后：1) 入库 `VideoTaskRecord` 版本链；2) 同步至 Workspace `finals/`；3) 更新 `manifest.md`；4) 自动归档当前旁聊；5) 检查主聊 Rollover 阈值；6) 若来自短剧 `project_id + shot_id`，可选同步回写对应分镜视频节点 |

### 9.2 统一 MCP 工具透传升级（`internal/handler/mcp_handler.go`）

1. **`studio_video_tasks`（`action="generate"` / `"list"` / 新增 `"muse_session"`）**：
   - `generate` 新增可选入参（全部向后兼容）：
     - `series_id` (`string`)：短剧系列 ID
     - `project_id` (`string`)：短剧工程 ID
     - `episode_id` (`string`)：集数标识（如 `ep01`）
     - `shot_id` (`string`)：分镜 ID（传入后若路由到 `meta_muse` 自动为该镜头开/复用活跃旁聊）
     - `batch_id` (`string`)：视频工坊批次 ID
     - `muse_session_mode` (`enum: ["auto", "sidechat", "master"]`, default `"auto"`)
     - `workspace_refs` (`string[]`)：显式引用 Workspace 路径或 `vault:<asset_id>`，系统自动懒同步
   - 返回体中的 `task` 携带 `muse_binding_id`、`muse_session_role`、`muse_workspace_dir`、`upstream_session_id`，外部 Agent 可直接基于返回句柄追问或查询。
   - 新增辅助 action `list` 支持按 `project_id` / `series_id` / `shot_id` / `batch_id` 过滤。
2. **`drama_run`（`internal/handler/mcp_handler.go:672`）**：
   - 自动读取 `DramaProject` 的 `SeriesID`、`EpisodeNumber`、`ID` 与每个 `ShotSpec.ID`，零配置推导 `drama:{series_id}:{ep_id}` 作用域；
   - 可选新增 `muse_session_policy`（`"auto_isolated"` 默认 | `"legacy_primary"` 紧急回退开关），在 `GatewayDramaExecutor.GenerateOrPollVideo` 中自动透传 `SeriesID`、`EpisodeID`、`ShotID` 与当前镜头依赖的 `VaultAssetIDs`（角色/场景/道具/首帧/音频），并自动确保主聊存在、每镜头独立旁聊出片、质检通过后自动回写 `finals/` + `manifest.md` + 归档旁聊。
3. **`studio_asset_vault`（`internal/handler/mcp_handler.go:1377`）**：
   - 保持现有资产真源 CRUD 契约不变，在 `get` / `list` 响应的 `meta` 中可按需附带 `muse_synced_accounts_count`（或通过 `sync_to_muse_workspace` 动作预热指定作用域资产）。

### 9.3 前端轻量 UI 升级（零心智负担原则）

底层默认**全自动编排**（正常点「生成」或跑短剧 DAG，用户完全不需要关心主聊/旁聊切换）；仅在需要精细干预时，于三个触点透出轻量控制：

1. **`web/src/components/MuseChatModal.tsx`**：
   - **顶部会话态状态条**：展示当前绑定胶囊——`[主聊 · Gen #2]`（蓝）/ `[旁聊 · Shot #3]`（紫）/ `[已归档 · 只读]`（灰），并附带协议降级提示（若处于 `degraded_thread` 则以小标签 `独立线程模式` 展示）与主聊容量条（如 `18/40 条 · 自动滚动`）。
   - **一键「新开干净旁聊」按钮**：位于顶部会话栏右侧；点击后基于当前选定成片（或定稿视频）+ 最新 `manifest.md` 秒开干净旁聊，彻底摆脱历史杂讯。当打开已归档会话时，输入框上方提示「当前旁聊已定稿归档（只读），点击『基于定稿开新旁聊』继续微调」。
   - **「引用 Workspace 文件」轻抽屉/勾选栏**：位于输入框上方可折叠胶囊（`📁 Workspace 引用 (已选 N)`），按 `refs / shots / finals / manifest.md` 分组展示当前作用域文件，支持一键勾选引用（自动拼入 `workspace_refs`），并显示每个文件在当前账号的同步态（`已同步` / `发送时自动懒同步`）。
2. **`web/src/views/VideoStudio.tsx`**：
   - 视频工坊卡片/舞台「精修」入口打开 `MuseChatModal` 时，自动带入 `batch_id` / `root_task_id` / `project_id` 作用域；如果该视频已有已归档旁聊，默认引导进入基于定稿的新干净旁聊。
3. **`web/src/views/ShortDramaStudio.tsx` & `web/src/components/drama/DramaNodeInspector.tsx`**：
   - 分镜节点检查器（`DramaNodeInspector.tsx`）的视频区除保留「去视频工坊打开」外，新增「**Muse 旁聊精修**」按钮（当视频通道为 `meta_muse` 或已有 Muse 成片时高亮显示），直接在画布内弹出绑定 `drama:{series_id}:{ep_id}` + `shot_id` 的 `MuseChatModal`；定稿后自动将新视频写回该分镜节点（`video.clip:{shot_id}`）与集 `finals/`，无需离开短剧画布。

---

## 10. 三期 PR 拆分计划与验收标准 (Phased Rollout Plan)

严格遵循 `AGENTS.md` 构建验证顺序（前端改动先 `cd web && npm run build`，再 `go test ./...` 与 `CGO_ENABLED=0 go build`），分 3 个可独立合并、独立验收、向后兼容的 PR 推进：

### PR 1：Muse 协议层扩展、DB 模型、主聊自动 Rollover 与旁聊生命周期管理

- **前置门禁**：执行第 2.2 节「实机抓包验证 Runbook」，确认当前 Muse Web 的 `sessions.create` / `sidechats.*` / `sessions.archive` / `fs.list` / `fs.write` 真实 method 名与响应结构（若某项上游不存在，直接落入第 8 节 L2/L3 降级实现）。
- **核心交付**：
  1. **数据层**：
     - `internal/db/models.go`：新增 `MuseSessionBindingRecord`、`MuseWorkspaceSyncCacheRecord`、`MuseWorkspaceManifestRecord`；扩展 `VideoTaskRecord` 增量字段（`series_id`, `episode_id`, `shot_id`, `muse_binding_id`, `muse_session_role`, `muse_workspace_dir`）。
     - `internal/db/db.go`：将 3 张新表注册进 `CoreModels()`。
  2. **协议与降级传输层**：
     - `internal/provider/meta_muse_protocol.go` & 新增 `internal/provider/meta_muse_workspace.go`：扩展 `museChatTransport` 接口（`CreateSession`, `ArchiveSession`, `ListWorkspaceFiles`, `WriteWorkspaceFile`, `StatWorkspaceFile`）与 `MuseProtocolCapabilities` 惰性探测 + L1/L2/L3/L4 优雅降级封装。
     - `internal/provider/meta_muse_chat.go`：重构 `cdpMuseChatTransport` 支持 Warm CDP 会话复用与 `/thread/<id>` 路由直达；支持 `workspace_refs` 结构化引用注入。
     - `internal/provider/meta_muse_provider.go` & `internal/provider/video_options.go`：扩展 `VideoSubmitOptions.MuseRoute`；`runCDPVideoGeneration` 不再写死 `https://muse.ai/` 与 `"muse video"`，改为通过 `MuseSessionManager` 路由到对应旁聊与标准化 `WorkspaceDir`（无 `MuseRoute` 时平滑走 `studio:task:{taskID}` 或兼容老模式）；新增账号亲和选择 `pickSessionWithAffinity`。
  3. **生命周期与 Rollover 引擎**：
     - 新增 `internal/provider/meta_muse_lifecycle.go`：实现 `MuseSessionManager`（Scope 归一化与路径安全清洗、`EnsureActiveMaster` + 阈值自动 Rollover 链、`CreateCleanSideChat`、`ConfirmAndArchiveSideChat`、单旁聊轮次超限提示）。
  4. **管理端接口基础层**：
     - `internal/handler/muse_chat_handler.go` & `internal/handler/router.go`：暴露 `GET .../bindings`、`POST .../sidechats`、`POST .../bindings/:bindingID/archive`、`POST .../bindings/:bindingID/rollover`、`GET .../workspace/files`，并在 `MuseChatConfirm` 联动旁聊自动归档。
- **验收标准（Definition of Done）**：
  - 单元测试（使用 Mock `museChatTransport`，零外网依赖）：
    - 覆盖主聊 `max_messages` / `max_seq` / `max_shots` / `max_age_days` 四类 Rollover 触发条件、并发单次 Rollover 互斥、`prev/next/root` 指针链完整性；
    - 覆盖旁聊 `ACTIVE -> CONFIRMED -> ARCHIVED` 自动归档，以及「定稿后再改必开新旁聊且只载入定稿路径 + `manifest.md`」；
    - 覆盖 L1→L2（独立 Thread 降级）、L2→L3（DOM 上传 + 虚拟目录降级）、L3→L4（老主聊兼容）全链路降级单测；
    - 覆盖纯 Go SQLite `AutoMigrate` 与老库无损升级单测。
  - 验证命令：`go test ./...` 与 `CGO_ENABLED=0 go build -o ai-web-free .` 全部通过。

---

### PR 2：资产库 v2 跨账号按需懒同步、`manifest.md` 自动维护、短剧工坊与 MCP 隔离透传

- **核心交付**：
  1. **资产懒同步与 `manifest.md` 引擎**：
     - 新增 `internal/handler/muse_workspace_sync.go`（或置入 `internal/provider/` 并通过接口注入资产读取器，避免循环依赖）：实现 `MuseWorkspaceSyncer`（查询 `user_assets` + `storage.StorageEngine`、SHA-256 差量比对 `muse_workspace_sync_cache`、账号切换按需同步缺失素材、`singleflight` 并发去重、L1 `fs.write` / L3 DOM 上传自动切换）。
     - 新增 `internal/handler/muse_manifest.go`：实现 `manifest.md` 结构化组装（≤ 1.5KB 预算截断保护）、版本号递增、写入 `muse_workspace_manifests` 与目标账号 Workspace。
     - `internal/handler/muse_chat_handler.go`：补齐 `POST .../workspace/sync` 及 `MuseChatSendMessage` 发送前自动懒同步 `workspace_refs`。
  2. **视频工坊与短剧工坊自动编排接入**：
     - `internal/handler/video_handler.go`：扩展 `VideoGenerationRequest`、`VideoTask`、`SubmitVideoTaskInternal`、`executeVideoTask`、`RegisterConfirmedMuseVideoWithProvenance`，透传 `series_id/episode_id/shot_id/batch_id/workspace_refs` 到 `MetaMuseProvider`，定稿自动回写 Workspace `finals/` 与 `manifest.md`。
     - `internal/handler/drama_executor.go`：`GenerateOrPollVideo` 自动从 `DramaProject` 提取 `SeriesID`、`EpisodeNumber`、`ID`、`ShotSpec.ID` 及当前镜头依赖资产（角色/场景/道具 `VaultAssetID`、首帧、对白音频）透传给 `VideoHandler`；单镜头视频就绪后自动触发 `finals/` 沉淀与 `manifest.md` 刷新。
  3. **统一 MCP 透传与集成测试**：
     - `internal/handler/mcp_handler.go`：扩展 `studio_video_tasks` Schema 与处理器支持 `series_id` / `project_id` / `episode_id` / `shot_id` / `batch_id` / `muse_session_mode` / `workspace_refs`；扩展 `drama_run` 透传 `muse_session_policy` 并在 `run` 摘要中返回本集主聊/Workspace 信息。
     - `internal/handler/mcp_video_integration_test.go` & `internal/handler/video_handler_drama_test.go`：补充端到端集成测试。
- **验收标准（Definition of Done）**：
  - 集成测试验证：
    - 同一短剧 2 个不同分镜并行/串行通过 `drama_run` 或 `studio_video_tasks` 触发时，自动共享同一集主聊与 `sandbox://workspace/drama/{series}/{ep}/`，但各自拥有独立旁聊且互不串台；
    - 模拟账号 A 限流/禁用后自动切换至账号 B，验证 `MuseWorkspaceSyncer` 仅同步当前镜头缺失文件（同 hash 文件二次调用 0 次重传），且 `manifest.md` 同步到账号 B；
    - 验证 `studio_video_tasks` 与 `drama_run` 在不传新字段时 100% 保持既有行为向后兼容。
  - 验证命令：`go test ./...` 与 `CGO_ENABLED=0 go build -o ai-web-free .` 全部通过。

---

### PR 3：`MuseChatModal` 与视频/短剧工坊轻量 UI 落地

- **核心交付**：
  1. **前端 API 客户端类型与方法**：
     - `web/src/api/client.ts`：新增 `MuseSessionBinding`、`MuseWorkspaceFile` 等 TypeScript 接口与 `fetchMuseChatBindings`、`createMuseSideChat`、`archiveMuseBinding`、`rolloverMuseBinding`、`fetchMuseWorkspaceFiles`、`syncMuseWorkspaceAssets` 方法；扩展 `sendMuseChatMessage`、`confirmMuseChat`、`VideoTask` 字段。
  2. **`MuseChatModal` 轻量会话态与 Workspace 引用 UI**：
     - `web/src/components/MuseChatModal.tsx`：
       - 顶部新增会话态徽章（主聊/旁聊/已归档/Rollover 代数/降级模式）；
       - 新增「一键开干净旁聊」按钮（支持基于当前候选或已定稿视频无缝冷启）；
       - 已归档旁聊切换为只读浏览态并给出「基于定稿开新旁聊」快捷操作；
       - 输入框上方新增可折叠「Workspace 文件勾选引用」面板（按 `manifest.md` / `refs` / `shots` / `finals` 分组，展示同步态）。
  3. **视频工坊与短剧工坊入口联动**：
     - `web/src/views/VideoStudio.tsx`：打开 `MuseChatModal` 时透传 `batch_id` / `root_task_id` / `project_id` 作用域，并在任务详情/版本链中展示所属会话态与 Workspace 目录摘要。
     - `web/src/views/ShortDramaStudio.tsx` & `web/src/components/drama/DramaNodeInspector.tsx`：为分镜视频节点新增「Muse 旁聊精修」直连入口，在短剧画布内直接拉起 `MuseChatModal`（绑定 `drama:{series_id}:{ep_id}` 与 `shot_id`），定稿后自动回写画布分镜节点视频 URL 与 `finals/` 清单。
- **验收标准（Definition of Done）**：
  - 遵循 `AGENTS.md` 约束 2 & 3：所有 UI 样式符合 Tailwind CSS + shadcn/ui Zinc 设计语言与浅/暗双色主题，OpenUI 不越界。
  - 完整构建与测试闭环：
    1. `cd web && npx tsc --noEmit && npm run build`（生成并校验 `web/dist` 与 `web/system-prompt.txt`）；
    2. `go test ./...`（含 `web/embed_test.go` 校验）；
    3. `CGO_ENABLED=0 go build -o ai-web-free .` 静态构建通过。

---

## 11. 风险与缓解措施 (Risks & Mitigations)

| 风险项 | 影响 | 缓解策略 |
| :--- | :--- | :--- |
| **Muse 上游前端/Noise RPC 变更** | 原生旁聊创建或 `fs.write` 突然报错 | 第 8 节 L1→L2→L3→L4 四级惰性探测与自动降级；单次方法报错即时回退并记录审计日志，不阻塞视频生成。 |
| **多账号并发换号引发重复上传** | 带宽浪费或同一文件并发写冲突 | `MuseWorkspaceSyncer` 内置按 `(account_id, workspace_path)` 的 `singleflight` 合并 + `ContentHash` 幂等跳过 + 账号级串行锁 `acquireSessionLock`。 |
| **Rollover 后旧主聊视频播放/抢救失效** | 历史任务的视频预览打不开 | Rollover 仅将旧主聊标记为 `rolled_over` 只读，不删除其 `UpstreamSessionID` 与本地/七牛缓存；现有三级视频解析（本地 → 七牛 → Muse）与 `RescueVideoTaskWithMeta` 仍按 `VideoTaskRecord.UpstreamSessionID` 精准定位旧会话。 |
| **历史老数据迁移兼容性** | 升级后已有视频任务/短剧项目缺少 `MuseSessionBindingRecord` | 所有新字段与表均为增量可空；未绑定的老任务继续自动走 ADR-0021 锚点聚焦模式，用户点击「新开干净旁聊」即可平滑迁移至新架构。 |
