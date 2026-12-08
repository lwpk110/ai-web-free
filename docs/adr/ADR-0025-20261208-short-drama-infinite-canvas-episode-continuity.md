# ADR-0025: 短剧工坊升级为无限画布架构（支持逐集连续创作）

| 字段 | 内容 |
| :--- | :--- |
| 状态 | Proposed |
| 日期 | 2026-12-08 |
| 关联决策 | 衔接 ADR-0012、ADR-0021、ADR-0022、ADR-0023、ADR-0024、ADR-0026 |
| 触发方式 | 架构设计提案（待评审拍板） |

---

## 1. 背景与痛点 (Context & Problem Statement)

经过 ADR-0023 与 ADR-0024 的演进，`ai-web-free` 短剧工坊（`#/drama`）已具备基于 `@xyflow/react` 的可视化节点画布、纯 Go 并发 DAG 编排引擎（`internal/drama/engine.go`）、硬质量门（`internal/drama/validator.go`）、单渠道锁与 Asset Vault v2 双向绑定能力，单集短片的从剧本到成片闭环已经跑通。

但在真实**多集连续短剧生产**（如 10～60 集竖屏连续剧、小说逐章改编、日更连载创作）场景下，现有架构暴露出 5 类结构性瓶颈：

1. **工程模型与画布严格局限于“单集孤岛”**
   - 当前 `DramaProject`（`internal/drama/schema.go`）与 `DramaProjectRecord`（`internal/db/models.go`）以**单集**为唯一持久化与执行边界；`series_id`、`episode_number`、`collection_id` 仅是附加在单集 JSON 上的松散元标签，缺乏一等公民的「剧集（Series）」容器与跨集拓扑关系。
   - `BuildAutoLayout`（`internal/drama/layout.go`）采用固定四列扁平坐标系（`script-main` / `char-node-*` / `scene-node-*` / `prop-node-*` / `shot-node-*` / `composer-main`），前端 `useDramaCanvasStore`（`web/src/stores/dramaCanvasStore.ts`）同一时刻只能装载一个 `projectId`。创作者写完第 1 集后，必须切出画布新建独立工程，无法在同一张无限画布上鸟瞰整部剧的节奏走向与分集衔接。
2. **跨集资产复用退化为“手工复制 + 易漂移”**
   - 第 1 集打磨锁定好的主角定妆图、常驻场景锚点、核心叙事道具与音色配置，虽已支持写入 Asset Vault v2，但在新建第 2、3 集时仍需重复导入或拷贝 `CharacterSpec` / `SceneSpec` / `PropSpec` 副本。
   - 缺少「**剧集共享圣经（Series Bible） + 单集状态覆写（Episode State Delta）**」分层机制：无法区分“全剧永久设定”（如主角基础脸型与默认服化道）与“本集临时变体”（如第 3 集受伤战损妆、雨夜打光变体、玉佩碎裂态），导致修改基础设定无法受控同步，或误改历史集数引发不期望的连锁重跑。
3. **跨集剧情与视觉上下文断层**
   - `ComputeNodeInputHash`（`internal/drama/hash.go`）与 `findPrevShot` 仅在单个 `DramaProject.Shots` 内回溯上一镜头；第 N+1 集拆解剧本与生成第 1 镜时，系统既无法自动承接第 N 集的前情提要、结尾钩子（Cliffhanger）与角色状态变化，也无法一键将第 N 集末镜尾帧（`end_frame` / `keyframe`）作为第 N+1 集开场镜的视觉衔接参考。
   - 单渠道锁（`locked_image_provider` / `locked_image_model` / `locked_video_model`）与风格快照（`style_snapshot`）目前绑定在单集 `ScriptSpec` 中，跨集容易因新建工程配置不一致导致画风割裂。
4. **前端画布缺乏虚拟化与分级降载，难以承载多集大规模节点**
   - `ShortDramaStudio.tsx` 当前 `<ReactFlow>` 未启用 `onlyRenderVisibleElements`，未做按缩放比分级渲染（LOD），每个 `ShotNode` 直接挂载高分辨率 `<img>` 与媒体预览控件；单集 20 镜约 30 个节点，一旦扩展至 30 集（600～1,200+ 节点、1,500+ 条连线），DOM 数量、SVG 跨集长连线重绘与图片解码内存将迅速击穿浏览器流畅帧率。
5. **整包全量持久化放大写冲突与延迟**
   - 当前每次节点拖拽或字段微调都会触发 `schedulePersist()`，经 `PUT /admin/api/v1/drama/projects/:id` 全量上传 `project` + `layout` + `graph_json` 三份 JSON 文本覆盖整行 `DramaProjectRecord`。在多集无限画布下，全量单行写入不仅带来显著带宽与 SQLite/PG 写放大，也会阻断多集并发执行（目前 `Engine.activeRuns` 锁粒度为单工程）与精准增量保存。

---

## 2. 决策方案 (Architectural Decision)

将短剧工坊从「**单集独立工程画布**」升级为「**剧集级无限画布（Series-Level Infinite Canvas）**」，原生支持 **逐集连续创作与无限延展（Episode-by-Episode Continuity）**，同时严格守住仓库核心工程约束：

- **零 CGO 与单二进制部署（`AGENTS.md`）**：全部后端模型、调度引擎、校验器与布局算法以纯 Go 实现，兼容现有 SQLite / PostgreSQL（GORM AutoMigrate）与内存兜底模式。
- **统一创作入口收敛（ADR-0024）**：画布操作、逐集延展与跨集资产同步同时通过管理台 UI（`#/drama`）与统一 MCP（`/admin/api/v1/mcp?scope=all&mode=full`）闭环，保持外部 AI 导演与前端创作者操作同一份领域事实源。
- **UI 边界隔离**：无限画布视图继续采用 React Flow + Tailwind/shadcn Zinc 设计体系，不向 `#/chat` 之外引入 `@openuidev/*`。
- **向后兼容**：既有单集 `DramaProject`（`schema_version: 1`）零破坏兼容，支持无缝原地升格为可逐集延展的剧集无限画布。

---

## 3. 核心设计 (Detailed Design)

### 3.1 画布空间组织与分集区域 / 节点拓扑

无限画布采用「**顶部/左侧剧集共享圣经带 + 水平无限延展的分集泳道（Episode Lanes）**」二维空间组织，彻底消除单集扁平 ID 冲突与视觉混乱：

```text
+======================================================================================+
| [Series Bible Strip] 剧集圣经与共享资产带（全局置顶可折叠 / 跨集锚点源）                |
|  [Series Meta & Channel Locks]  [Char A] [Char B]  [Scene 1] [Scene 2]  [Prop 1]     |
+======================================================================================+
          |  (虚拟引用徽章 Ref Pill，选中时高亮真实引用边，默认不画满屏长连线)
          v                                     v
+-------------------------------+     +-------------------+     +-------------------------------+
| Episode 01 Frame [ep_01]      |     | Handoff Bridge    |     | Episode 02 Frame [ep_02]      |
| (已完结 · 可折叠为紧凑胶囊)     |====>| 承接包 ep01->ep02 |====>| (创作中 · 展开态完整 DAG)      |
|                               |     | - 前情摘要         |     |                               |
| [Script EP1] -> [Ep Delta]    |     | - 钩子/悬念        |     | [Script EP2] -> [Ep Delta]    |
|      |                        |     | - 角色/道具状态    |     |      |                        |
|      v                        |     | - 尾帧视觉锚点     |     |      v                        |
| [Shot 1] -> [Shot 2] -> ...   |     +-------------------+     | [Shot 1*] -> [Shot 2] -> ...  |
|      |                        |                               |      |                        |
|      v                        |                               |      v                        |
| [Composer EP1] -> [Cut/MP4]   |                               | [Composer EP2] -> [Cut/MP4]   |
+-------------------------------+                               +-------------------------------+
                                                                               |
                                                                               v (点击「+ 延展下一集」)
                                                                      [+ Episode 03 Slot]
```

#### 核心拓扑规则
1. **分集分组容器（Episode Frame / Group Node）**：
   - 每集作为 React Flow 的父级 Group Node（`type: "episode_frame"`），拥有独立局部坐标系（子节点的 `position` 相对所属 Episode Frame 存储）。拖动整集容器即可整体移动该集所有节点，重排集序无需重算内部相对坐标。
   - 每集支持两种形态切换：
     - **展开态（Expanded）**：完整展示本集的剧本节点、本集资产覆写卡（Episode Delta）、分镜 DAG 链与本集合流/送剪节点（兼容现有 `DramaNodes`）。
     - **折叠态（Collapsed Capsule）**：压缩为单张信息密度高的分集胶囊卡（显示集号、标题、时长、进度环、质检红绿灯、关键帧缩略胶片条、快捷「运行/送剪/展开」按钮），使 30 集长剧在画布上清晰可览。
2. **分集作用域节点键（Namespaced Node Keys）**：
   - 剧集共享层节点键：`series/image.portrait:<char_id>`、`series/image.scene:<scene_id>`、`series/image.prop:<prop_id>`。
   - 单集作用域节点键：`ep:<ep_id>/script.analyze`、`ep:<ep_id>/image.keyframe:<shot_id>`、`ep:<ep_id>/tts.line:<shot_id>`、`ep:<ep_id>/video.clip:<shot_id>`、`ep:<ep_id>/timeline.assemble`、`ep:<ep_id>/cut.export`（当单集存在角色/场景/道具覆写时，使用 `ep:<ep_id>/image.portrait:<char_id>`）。
   - 单集兼容视图下可省略 `ep:<ep_id>/` 前缀或由路由层自动补齐，保证既有单集 API 与测试用例语义不变。
3. **跨集衔接桥接节点（Continuity Bridge Node）**：
   - 相邻分集 `EP(k)` 与 `EP(k+1)` 之间存在显式桥接节点 `bridge:<ep_k>-><ep_{k+1}>`，承载并可视化两集之间的叙事与视觉交接状态；创作者可直接点击桥接节点审阅/微调前情提要、勾选需要继承到下一集的尾帧与角色状态，再一键触发下一集剧本拆解。
4. **确定性多集自动排版（扩展 `internal/drama/layout.go`）**：
   - 新增 `BuildSeriesAutoLayout(series, episodes)`：Series Bible Strip 位于 `Y = 0` 水平带；各 Episode Frame 从 `Y = 340` 起按集序沿 X 轴等间距排布（展开态按分镜数动态计算包围盒宽度，折叠态占固定 `360px` 槽位，支持一键切换「全展开 / 仅展开当前集 / 全折叠总览」）。

---

### 3.2 跨集上下文与资产引用链

#### 1) 三层资产继承与覆写链
```text
Layer 1: Asset Vault v2 (#/assets)          ── 跨剧可复用的永久母版资产（vault_asset_id）
             │ (引用绑定 / 双向同步)
             ▼
Layer 2: Series Bible (剧集共享层)          ── 本剧统一风格锁、单渠道锁、常驻角色/场景/道具基准锚点与 LOCK-* 不可变条款
             │ (零拷贝继承 ref_id + pinned_hash)
             ▼
Layer 3: Episode Delta (单集局部覆写层)      ── 仅记录本集增量差异（新出场临时角色、受伤服装、夜景光影变体、损毁道具）
```

- **默认只读继承，按需局部覆写**：第 2 集引用第 1 集建立的主角 `char_hero` 时，只存储引用指针 `SeriesAssetRef{EntityID: "char_hero", PinRevision: 3, Overrides: nil}`，无需重复生成定妆图与音色配置。只有当剧情需要本集临时换装/受伤时，才在 `Overrides` 中填写局部 Delta（生成本集专属覆写立绘并关联同一 `vault_asset_id` 复合资产画廊）。
- **版本锁定与受控失效传播（Hash Barrier）**：
  - 修改 Series Bible 中某角色的基准定妆图时，仅向「未锁定且未冻结的活跃分集」传播 `stale` 标记；已标记 `episode.status == "locked" | "completed"` 或显式 `pin_revision` 的历史分集自动形成**指纹防火墙（Hash Barrier）**，绝不会因后续集数的微调意外破坏前面已审核交付的成片。
  - 若创作者确需将全局定妆修正回灌到历史集数，系统提供显式的「同步更新至指定分集」批量动作并预览受影响节点数。

#### 2) 跨集连续性交接包 (`EpisodeHandoff`)
每集在剧本拆解或定稿后自动生成（并允许创作者/Agent 手动编辑）结构化交接快照 `EpisodeHandoff`，写入 `ep(k).handoff_out` 并注入 `ep(k+1)` 的拆剧与首帧 Prompt 上下文：

```go
type EpisodeHandoff struct {
    FromEpisodeID     string                 `json:"from_episode_id"`
    RecapSummary      string                 `json:"recap_summary"`            // 100~200 字前情提要
    Cliffhanger       string                 `json:"cliffhanger"`              // 上集尾声悬念/待接冲突
    EndingSceneID     string                 `json:"ending_scene_id,omitempty"`
    EndingShotID      string                 `json:"ending_shot_id,omitempty"`
    EndingFrameAsset  string                 `json:"ending_frame_asset_id,omitempty"` // 上集末镜尾帧/首帧，供下集 Shot 1 视觉续接
    CharacterStates   []CharacterStateDelta  `json:"character_states,omitempty"`      // 伤势、情绪、服装、位置、关系变化
    PropStates        []PropStateDelta       `json:"prop_states,omitempty"`           // 道具归属与完好状态
    OpenPlotThreads   []string               `json:"open_plot_threads,omitempty"`     // 未回收伏笔清单
    InheritedLocks    []ContinuityLockSpec   `json:"inherited_locks,omitempty"`       // 必须延续的视觉连戏锁
}
```

- **逐集连续创作闭环**：创作者点击画布右侧「+ 延展第 N+1 集」或调用 MCP `drama_episode_append` 时，后端自动：
  1. 继承剧集级 `StyleSnapshot`、`NegativePrompt`、`LockedImageProvider/Model`、`LockedVideoProvider/Model` 与 `RoutingPolicy`；
  2. 绑定全部活跃 Series Bible 角色/场景/道具引用；
  3. 读取第 N 集的 `EpisodeHandoff` 作为 `ep(N+1)` 的输入上下文，参与 `ep:<id>/script.analyze` 与第 1 镜 `image.keyframe`（当 `continuous_from_prev_episode: true` 时自动挂入上集 `EndingFrameAsset`）的 `ComputeNodeInputHash` 计算；
  4. 复用 `ValidateProject` 并新增跨集质检维度（如检查 `silent_only` 跨集一致性、单渠道锁跨集漂移、未定义角色引用、前情钩子衔接缺失）。

---

### 3.3 视口虚拟化与大规模节点性能优化

面向 20～100 集、500～3,000+ 节点的极限画布规模，前端采用四层协同优化策略，确保平移缩放稳定保持 60fps、内存占用可控：

1. **视口驱动按需水合（Viewport-Driven Lazy Hydration）**
   - 打开剧集画布时，首次请求仅拉取轻量级骨架 `GET /admin/api/v1/drama/series/:sid/skeleton`（包含 Series Bible 摘要、所有分集的 `EpisodeFrame` 包围盒与紧凑元数据，单集体积 < 2KB，50 集总载荷 < 100KB）。
   - 维护视口相交观察器（Viewport AABB + 1 屏预加载缓冲）：只有处于视口内且处于「展开态」的分集才并发拉取其完整分镜与节点详情（`GET /admin/api/v1/drama/projects/:ep_id`）；滚出视口超过 LRU 阈值（默认保留最近活跃的 5 个展开分集）后释放其内部详细节点数组，回退为轻量占位盒，仅保留坐标与状态摘要。
2. **React Flow 虚拟化与三级缩放 LOD（Level of Detail）**
   - `<ReactFlow>` 强制启用 `onlyRenderVisibleElements={true}`，仅挂载当前视口内可见的节点与边 DOM。
   - 根据当前画布 `zoom` 划分 3 个渲染层级（通过 Context/Selector 订阅离散枚举 `lodTier`，避免缩放连续像素变化触发全树重渲染）：
     - **Tier 0 宏观鸟瞰（`zoom < 0.35`）**：节点降级为纯色块 + 集号/镜号标签 + 状态圆点，隐藏所有缩略图、按钮、句柄与次要边，适合在 50 集画布中快速定位跳转。
     - **Tier 1 中观编排（`0.35 <= zoom < 0.75`）**：渲染紧凑卡片、低分辨率缩略图（`toThumbImageUrl`）与主干流程边。
     - **Tier 2 微观精修（`zoom >= 0.75`）**：渲染完整分镜信息、候选用图切换条、音色徽章与快捷操作栏。
3. **媒体解码预算与“防意大利面条连线”策略**
   - **媒体解码池上限**：同屏最多允许 1～2 个活跃 `<video>` 播放器（仅选中或悬停预览时挂载 `<video>`），其余所有分镜节点统一渲染静态海报图（`<img>` + `loading="lazy"` + `decoding="async"`），防止上百个视频解码器拖垮 GPU 进程。
   - **跨集资产引用去连线化**：共享角色/场景/道具被多集几十个分镜引用时，默认**不绘制**跨越多个 Episode Frame 的长距离 SVG 贝塞尔连线，而是在分镜卡片上渲染带颜色编码的「资产引用徽章（Ref Pill）」；仅当用户选中某个 Series 资产或开启「显示引用拓扑」时，按需渲染与该资产关联的高亮引用边。
4. **Zustand 状态切片隔离**
   - 将当前庞大的单体 `dramaCanvasStore.ts`（1,374 行）拆分为四个低耦合 Slice：
     - `seriesMetaStore`（剧集元数据、Series Bible、分集索引表）；
     - `episodeDataMap`（按 `episodeId` 分片存储的分镜/资产/节点状态，单集更新只触发对应分集内组件重渲染）；
     - `canvasViewportStore`（React Flow 节点坐标、折叠态、选区、`lodTier`）；
     - `runStreamStore`（按 `episodeId` 索引的并发 DAG SSE 事件流，批量 `requestAnimationFrame` 节流合帧更新）。

---

### 3.4 数据模型与持久化 / 增量保存

为避免单行 `ProjectJSON` 随集数线性膨胀至数十 MB，后端采用「**剧集主表 + 分集独立表 + 增量补丁协议**」的分层持久化模型（100% 兼容 SQLite 与 PostgreSQL，零 CGO）：

#### 1) 数据库表结构演进（`internal/db/models.go`）
- **新增 `DramaSeriesRecord` 表**：
  - `ID`（PK）、`Title`、`Genre`、`AspectRatio`、`StylePreset`、`RoutingPolicy`、`CollectionID`（关联 Asset Vault v2 集合）、`SchemaVersion`、`Revision`（乐观锁）；
  - `BibleJSON`：存放剧集级共享配置（`StyleSnapshot`、`NegativePrompt`、`LockedImage/VideoProvider & Model`、共享 `Characters`/`Scenes`/`Props` 与其 `VaultAssetID`）；
  - `CanvasLayoutJSON`：存放剧集级无限画布布局（Series Bible 位置、每个分集的 `EpisodeFrame{x, y, w, h, collapsed}` 与全局视口记忆 `viewport: {x, y, zoom}`）；
  - `EpisodeOrderJSON`：有序分集 ID 列表，支持拖拽调集序；
  - `EpisodeCount`、`TotalDurationSec`、`Status`、`CreatedAt`、`UpdatedAt`。
- **扩展既有 `DramaProjectRecord` 表（作为分集实体复用，零迁移成本）**：
  - 新增索引列：`SeriesID`（`gorm:"size:64;index"`）、`EpisodeNumber`（`gorm:"index"`）、`EpisodeStatus`（`draft|in_progress|locked|completed`）；
  - 新增轻量化交接列：`HandoffInJSON`、`HandoffOutJSON`、`SummaryJSON`（供 `/series/:sid/skeleton` 秒级聚合，无需反序列化庞大的 `ProjectJSON`）；
  - `ProjectJSON` 与 `LayoutJSON` 仅保存本集局部数据（分镜、本集 Delta、本集局部节点相对坐标与状态），单行体积恒定可控。
- **并发 DAG 执行粒度（`internal/drama/engine.go`）**：
  - `Engine.activeRuns` 继续按分集 `projectID` 独立加锁，天然支持「第 1 集渲染视频的同时，第 2 集正在拆解剧本或生成首帧」的多集并行生产，同时在 Series 级别提供全局并发预算池（避免多集同时抢占生图/视频号池）。

#### 2) 增量保存与通信协议
| 变更场景 | 旧方案痛点 | 新方案增量协议 |
| :--- | :--- | :--- |
| 拖拽节点 / 折叠分集 / 移动视口 | 全量 `PUT` 上传整个 `project` + `layout` + `graph_json` | `PATCH /admin/api/v1/drama/series/:sid/layout` 与 `PATCH /admin/api/v1/drama/projects/:id/layout`，仅提交变更坐标 Delta（`< 1KB`），500ms 节流合并 |
| 修改剧本/分镜/资产属性 | 全量覆盖易丢并发修改 | 复用 RFC 6902 `PATCH /admin/api/v1/drama/projects/:id`（携带 `If-Match: <revision>` 乐观锁），新增 `PATCH /admin/api/v1/drama/series/:sid/bible` |
| 逐集延展新建下一集 | 手工复制新建独立工程 | `POST /admin/api/v1/drama/series/:sid/episodes`（自动注入上一集 `EpisodeHandoff` 与共享圣经引用） |
| 浏览器离线缓存 | IndexedDB v1 整张图单 key 覆盖 | 升级 IndexedDB `aiwf_drama_canvas_v2` 为 `series_meta`、`episodes`、`layout_deltas` 三仓，按分集粒度脏标记落盘 |

#### 3) 统一 MCP 工具扩展（衔接 ADR-0024）
在 `internal/handler/mcp_extended_tools.go` 新增剧集无限画布工具族（均纳入 `?scope=all&mode=full` 与 `?scope=drama`）：
- `drama_series_create`：创建剧集容器及初始 Series Bible（可绑定既有 Asset Vault v2 集合）。
- `drama_series_get`：返回剧集骨架、共享圣经、各集摘要与跨集衔接链状态。
- `drama_episode_append`：基于指定上一集的 `EpisodeHandoff` 在无限画布末端自动创建并衔接下一集（支持传入本集梗概/章节文本）。
- `drama_series_sync_bible`：将剧集共享资产变更按策略同步至指定未锁定分集（支持 `dry_run: true` 预览受影响节点）。

---

### 3.5 向后兼容与迁移策略

1. **零破坏读取既有单集工程**：
   - 数据库现有无 `SeriesID` 的 `DramaProjectRecord` 无需强制跑批迁移；访问 `#/drama?project=<id>` 或旧 API `GET /admin/api/v1/drama/projects/:id` 时完全保持兼容。
   - 前端打开无 `SeriesID` 的旧工程时，自动将其包装为「隐式单集画布（Implicit 1-Episode Canvas）」，UI 与旧版无感衔接。
2. **原地懒升格（Lazy Promotion）**：
   - 当创作者在旧单集画布中首次点击「延展下一集（+ Episode 2）」时，后端在一个事务内自动：
     1. 以当前工程的 `Script` 风格锁、单渠道锁、角色/场景/道具提取创建 `DramaSeriesRecord`；
     2. 回填原工程的 `SeriesID`、`EpisodeNumber = 1` 与初始 `HandoffOutJSON`（原 `project_id`、所有 `Assets` URL、已锁定节点与修订号 100% 保留）；
     3. 在画布右侧创建第 2 集并建立衔接桥接节点。
3. **双视图平滑过渡**：
   - 保留现有 `canvas` / `wizard` / `project` 三模式切换（`DramaProjectHubView` 升级支持顶部「分集切换条」+「剧集圣经页签」），避免老用户与自动化脚本路径失效。
4. **Schema 版本兼容**：
   - `DramaProject` 保持对 `schema_version: 1` 的完全读兼容，新增字段（`episode_handoff_in`、`series_refs`、`overrides`）全部采用可选 `omitempty` 字段（升格为 `schema_version: 2` 时提供无损双读适配器）。

---

## 4. 备选方案对比、权衡与风险 (Alternatives, Trade-offs & Risks)

### 4.1 架构备选方案对比

| 维度 | 方案 A（推荐）：剧集主表 + 分集独立表 + 视口按需水合无限画布 | 方案 B：将所有集数合并进单个超大 `DramaProject.ProjectJSON` | 方案 C：维持分集独立页面，仅在侧栏加「分集列表 Tab」切换 |
| :--- | :--- | :--- | :--- |
| **逐集连续创作体验** | 极佳：同屏鸟瞰多集拓扑、直连交接桥、一键延展与框选跨集送剪 | 极佳：同屏可视 | 较差：频繁切页打断叙事全局感，无法可视化跨集衔接与多集联合编排 |
| **大规模性能（50 集 / 1000+ 节点）** | 优秀：骨架秒开 + 视口懒水合 + 折叠胶囊 + 3 级 LOD | 差：单次读写数十 MB JSON，内存与序列化瓶颈明显 | 较好：每次只渲染单集 |
| **并发与增量保存** | 优秀：分集独立行锁与并发 DAG Run，坐标与领域补丁分离 | 差：全局大锁，第 1 集与第 2 集写冲突频繁 | 较好：天然分集隔离 |
| **向后兼容与改造成本** | 中等：复用 `DramaProjectRecord` 与既有 DAG/Patch 引擎，支持懒升格 | 高：破坏单集 API、Patch 路径与单集 MCP 契约 | 低：仅加列表分组 UI |

**结论**：选择**方案 A**。它既满足用户「在一张无限画布上逐集连续延展」的核心体验，又复用现有 `DramaProjectRecord`、RFC 6902 Patch 与分集 DAG 引擎，避开了单一大 JSON 带来的性能与并发灾难。

### 4.2 权衡与潜在风险

1. **风险：前端状态同步复杂度上升（Series Bible 与多集切片一致性）**
   - *缓解*：确立后端 `DramaSeriesRecord` + `DramaProjectRecord` 为唯一事实源；所有跨集引用更新均通过带 `revision` 乐观锁的后端接口驱动并返回变更摘要，前端仅消费确定性回包与 SSE 事件，杜绝前端自行推演双写分叉。
2. **风险：长剧画布浏览器内存泄漏（频繁展开/折叠分集后未释放 Blob/纹理）**
   - *缓解*：建立分集 LRU 卸载机制（默认最多同时保持 5 集展开详态）与同屏 `<video>` 解码槽位上限（≤ 2），图片强制走缩略图端点 `toThumbImageUrl`。
3. **风险：Series Bible 修改误伤已审核定稿的历史集数**
   - *缓解*：默认启用 Hash Barrier，凡状态为 `locked` / `completed` 或带 `pin_revision` 的分集默认免疫全局圣经变更，必须由创作者显式确认才会触发历史集回灌重算。
4. **风险：多集并发触发 DAG 导致免费号池/生图代理瞬时过载**
   - *缓解*：在 `internal/drama/engine.go` 引入剧集级共享信号量（Global Media Concurrency Budget），单集与多集共享同一上游生图/视频并发配额，并按画布当前聚焦分集优先调度。

---

## 5. 待用户拍板的关键决策点 (Open Questions for Decision)

1. **多集画布默认排布方向**：默认采用**水平向右逐集延展**（每集内部按左→右或上→下紧凑排布，契合时间线阅读直觉），还是**纵向向下逐集堆叠**（契合每集当前 4 列横向宽幅布局，减少超长横向滚动）？建议默认「**折叠态水平时间线排布 + 展开态支持一键切换紧凑纵排**」，待最终确认。
2. **展开分集并发水合上限**：建议默认同时展开最多 **3～5 集**（超出自动折叠最早打开的分集并释放详细节点内存），是否允许用户在高级设置中手动放开？
3. **跨集单渠道锁策略**：第 N+1 集是否**强制锁定**继承剧集级生图/视频模型（仅允许在 Series Bible 层统一切换），还是允许单集因特殊风格片段（如回忆杀黑白画风）做局部渠道覆写？
