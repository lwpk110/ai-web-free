# ADR-0027: 图片/视频工坊舞台布局与作品血缘归类架构

| 字段 | 内容 |
| :--- | :--- |
| 状态 | Proposed |
| 日期 | 2026-12-08 |
| 关联决策 | 衔接 ADR-0005、ADR-0007、ADR-0011、ADR-0021、ADR-0022、ADR-0024、ADR-0025 |
| 交互视觉稿 | [ADR-0027-studio-lineage-mockup.html](./assets/ADR-0027-studio-lineage-mockup.html)（含图片/视频工坊舞台、胶片条、工程合集卡、失败抽屉、血缘链与「按工程」视图可交互原型） |
| 触发方式 | 架构设计提案（仅文档，待 owner 审阅后分 PR 实施） |

---

## 1. 背景与现状分析 (Context & Current State)

自 ADR-0011 统一全屏双栏工作台（左栏参数配置台 + 右栏主视口）与 ADR-0021 / ADR-0022 / ADR-0024 演进以来，图片工坊（`#/images`）、视频工坊（`#/video`）、语音工坊（`#/tts`）、短剧工坊（`#/drama`）与统一资产库 v2（`#/assets`）已形成完整创作闭环。但随着创作者高频出图、反复微调视频以及跨工坊为同一短剧工程协同生产，现有布局与数据组织暴露出显著的**视觉失焦**与**作品血缘割裂**问题：

### 1.1 图片工坊现状（`web/src/views/ImageStudio.tsx`）

1. **右侧双 Tab 割裂创作焦点**：右侧采用 `activeTab: "plaza" | "gallery"`（「提示词广场 / 我的作品库」）双 Tab；点击生成时自动切到「我的作品库」，导致灵感浏览与出图审阅争夺同一主视区。
2. **平铺卡片过度拥挤、抓不到当前重点**：作品库以平铺网格展示全部历史图片，单张卡片同时堆叠尺寸、耗时、创建时间、分类、来源、所属工程、角色/镜头、标签、两行 Prompt 以及约 9～10 个分散操作入口（下载、参考、Remix、发送到 Chat、发送到短剧画布、入库、复制、放大/新标签打开、收藏、删除）。产物累积后满屏信息噪音，创作者难以聚焦「刚刚生成的这一批」。
3. **无批次与派生血缘模型**：
   - 前端 IndexedDB 结构体 `StoredImageRecord`（`web/src/lib/storage.ts`，库名 `ai_web_free_studio_db`，当前 `DB_VERSION = 3`）、前端类型 `ServerGalleryWork`（`web/src/api/client.ts`）以及后端表 `db.GalleryWork`（`internal/db/models.go`）虽已具备 `project_id`、`project_title`、`role_name`、`shot_index`、`source`、`category`、`tags` 字段，但**缺少 `batch_id` 与 `derived_from`**。
   - `executeImageRequest` 对一次生图请求返回的多张图逐张调用 `persistSingleResult`（仅靠 `timestamp: Date.now() - idx` 区分顺序），在作品库中拆散为多张孤立卡片。

### 1.2 视频工坊现状（`web/src/views/VideoStudio.tsx`）

1. **右栏四段纵向堆叠，首屏利用率低**：右栏从上至下依次平铺「纯云端模式说明条 → 专业运镜风格提示词建议面板（运镜风格库）→ 活跃任务进度卡片 → 生成作品历史网格（含全部/已完成/排队中/已失败状态筛选与失败清理按钮）」。说明条与运镜面板长期占据首屏上方，实际作品与播放器被推至下方深处。
2. **血缘信息不完整**：
   - `db.VideoTaskRecord`（`internal/db/models.go`）与 `VideoTask`（`internal/handler/video_handler.go`、`web/src/api/client.ts`）已按 ADR-0021 具备 `parent_task_id` / `root_task_id` / `revision` 精修版本链，但**缺少 `project_id` / `role_name` / `shot_index` / `batch_id` / `derived_from`**。
   - 图生视频与口型同步任务仅以裸字符串保存 `image_url` / `audio_url`，无法结构化反查来源图片/配音作品，也无法按短剧工程归集视频产出。

### 1.3 语音工坊与资产库边界

1. **语音记录缺少工程与血缘字段**：`db.AudioGenerationRecord`（`internal/db/models.go`）与 `AudioHistoryItem`（`web/src/api/client.ts`）当前仅记录音色、文本、语速、时长与音频 URL，尚无 `project_id`、`role_name`、`shot_index`、`batch_id`、`derived_from`。
2. **资产库与工坊画廊边界保持不变**：统一资产库 v2（`web/src/views/AssetsVaultView.tsx`、`db.UserAsset` / `user_assets` 表，ADR-0022）定位为**跨项目可复用的精选母版资产库**（角色/场景/道具/提示词模板/参考素材），而工坊作品库（`gallery_works` / `video_task_records` / `audio_generation_records`）记录**创作过程与全量产出历史**。两套数据语义清晰，**本决策严格维持该边界，仅通过显式「存入资产库」动作桥接（保留 `source_ref_id`）**。

---

## 2. 已确定的架构决策 (Confirmed Decisions)

以下 12 条决策覆盖**工坊舞台布局（决策 1～6）**与**跨媒体作品血缘归类（决策 7～12）**，完整视觉与交互细节见交互视觉稿 [ADR-0027-studio-lineage-mockup.html](./assets/ADR-0027-studio-lineage-mockup.html)。

```text
+-----------------------+---------------------------------------------------------------------+
| 左栏 · 创作参数台       | 右栏 · 纯净创作视图（顶部状态栏 + 舞台 Stage + 横向胶片条 Filmstrip）    |
|                       |  [● 6 个账号就绪]                                    [⚠ 失败 N]     |
| 模型选择                |  +---------------------------------------------------------------+ |
| Prompt   [找灵感/运镜] |  | [v1][v2][v3]  单行 Prompt 摘要…                刚刚 · 4 张      | |
| +-------------------+ |  |                                                               | |
| | 提示词输入区        | |  |                【 舞台（当前选中批次主画幅）】                   | |
| +-------------------+ |  |      图片：1/2/4 张自适应网格 ｜ 视频：主播放器 / 骨架进度          | |
| [🎥 推镜 ✕] (已选chip) |  |                                                               | |
| 比例 / 时长            |  |  -----------------------------------------------------------  | |
| 归属工程（可选下拉）    |  |  [折叠详情：模型/尺寸/耗时/批次 + 血缘链 来源 ← 本作品 → 派生]   | |
| 参考图（拖拽 / 粘贴）   |  |  [主操作×3]                                  [详情 ▾] [更多 ⋯] | |
|                       |  +---------------------------------------------------------------+ |
| [      生 成      ]   |  最近作品 · 本工坊（最近 ~30 批）                        ← → 键切换  |
|                       |  [进行中] | [最新批] [批次×4] [工程合集卡 2×2 · 5批] ... [全部作品 →] |
+-----------------------+---------------------------------------------------------------------+
   ↳ 左抽屉：提示词广场 / 运镜库         右抽屉：全部作品（按时间 / 按工程血缘合集）｜ 失败任务抽屉 ↲
```

### 2.1 布局与交互决策（决策 1～6）

#### 决策 1：主视觉聚焦「当前选中的一批」（Stage 舞台）
- 右侧上方设立「舞台（Stage）」，默认呈现最新一批作品；点击下方胶片条任意条目即可将该批调上舞台审阅。
- 舞台承担日常预览、单张选中（多图批次内点选焦点图）、播放与主操作入口，**取代大部分传统灯箱（Lightbox）用途**（点击舞台画幅仍可按需触发全屏放大看细节）。

#### 决策 2：右侧只保留创作视图，灵感/运镜改为左栏抽屉
- 右侧移除图片工坊的双 Tab 切换与视频工坊常驻的运镜大面板，仅保留**创作视图（顶栏状态胶囊 + 舞台 + 胶片条）**。
- 图片工坊的「提示词广场」与视频工坊的「运镜风格库」改为从**左栏 Prompt 区右上角按钮**（「找灵感 ✦」/「运镜 🎥」）触发的左侧滑出抽屉（保留分类筛选与双语/模板联动能力）。
- 视频工坊在抽屉中选中运镜后，左栏 Prompt 输入框下方展示已选运镜 Chip（如 `🎥 推镜 ✕`），支持一键清除或配合「AI 扩写/润色」使用。
- 视频工坊顶部的「模式说明条」直接移除，必要引导信息收敛为左栏轻量提示（如未配置云端 Key 时的紧凑提示条）。

#### 决策 3：批次模型（Batch）与旧数据启发式归组
- **图片批次**：为 IndexedDB `StoredImageRecord` 与服务端 `GalleryWork` 新增 `batch_id` 字段；同一次生成/编辑请求产出的全部图片（`n = 1 / 2 / 4` 等）共享同一 `batch_id`，在舞台按张数自适应排版（1 张居中大图、2 张并排、3～4 张 2×2 网格，点击切换当前选定图以驱动主操作）。
- **旧图片启发式归组**：对于历史缺失 `batch_id` 的图片记录，采用确定性启发式规则归组——将时间排序后相邻且满足「**同 `prompt` + 同 `model` + 同 `mode` + 创建时间间隔 ≤ 20 秒**（且单批上限 8 张）」的记录归为同一虚拟批次（`legacy:<first_id>`），保证老数据在舞台与胶片条中自然成组，且不破坏原记录 ID。
- **视频批次**：视频的「一批」直接映射为**一条精修版本链**，分组键为 `chain_key = root_task_id || task_id`。同一精修链在胶片条中仅占 1 格（以最新版封面展示并标 `v×N`），上舞台后在舞台顶栏提供 `v1 / v2 / v3` 版本切换按钮；「与上一版对比」收敛在同链版本之间触发，复用现有 ADR-0021 双屏对比视图。

#### 决策 4：舞台下方横向胶片条（Filmstrip）与「全部作品」抽屉
- 舞台下方固定展示横向胶片条，**仅展示本工坊生成的作品**（图片工坊过滤 `source === "image_studio"`，视频工坊展示本工坊创建的视频链；外部/短剧批量生成的作品不直接灌入胶片条，防止冲淡手工创作焦点）。
- 胶片条展示最近约 **30 批**，每格展示封面缩略图 + 右下角数量/版本角标（图片 `×N`、视频 `v×N`），支持键盘 `←` / `→` 方向键快速切换（当焦点位于 `input` / `textarea` / `select` 或抽屉打开时屏蔽快捷键）。
- 胶片条末尾放置「**全部作品 →**」入口卡片，点击打开工坊内右侧抽屉，完整复用现有搜索、分类、来源、工程、仅收藏筛选与平铺网格，并在该抽屉内切换「按时间 / 按工程（血缘合集）」双视图。

#### 决策 5：操作分层与元信息降噪
- **主操作（舞台底栏左侧，严格控制在 3 个）**：
  - 图片工坊：`Remix`、`作为参考`、`下载`。
  - 视频工坊：`精修`（Meta Muse 锚定微调 / 续调）、`复用参数`、`下载`。
  - 当舞台聚焦某「工程合集卡」时，主操作切换为：`打开完整合集`、`继续为该工程创作`。
- **次级操作（统一收进舞台底栏「更多 ⋯」弹出菜单）**：
  - 发送到 Chat、发送到短剧画布、存入资产库、复制 Prompt / 链接、新标签页打开、与上一版对比（仅视频存在多版本时显示）、分隔线 + 危险操作「删除」（含二次确认/删单张或整批提示）。
- **元信息收敛（舞台底栏「详情 ▾ / ▴」折叠面板）**：
  - 舞台顶栏默认仅显示单行截断 Prompt 与轻量摘要（相对时间、张数或时长/比例），移除卡片上的多行标签堆砌。
  - 展开「详情」面板后以紧凑网格呈现完整元数据（模型、尺寸/分辨率、耗时、分类、来源、标签、批次 ID / 任务 ID / 父任务 ID、账号脱敏、存储类型），并在面板底部固定呈现血缘链（见决策 11）。

#### 决策 6：生成中状态、并发反馈与失败任务隔离
- **图片工坊（串行单次生成）**：
  - 维持一次一个生成，不做并发队列（保持与当前号池生图节流一致）。
  - 点击生成后，舞台原地切换为按目标比例渲染的骨架屏占位 + 实时已用时（如 `正在生成 · 已用 8.2s`）与进度动画，胶片条最左端出现对应运行占位格；完成后在舞台原地无缝替换为结果批次，上一批自然滑入胶片条首位。
- **视频工坊（异步多任务并发）**：
  - 提交任务后，舞台立即聚焦该新任务（展示排队/运行状态、进度百分比与预计剩余耗时）。
  - 胶片条最左端独立划出「进行中」分区（通过竖向分隔线与已完成作品隔开），每格缩略图叠加实时进度百分比。
  - 其他后台进行中任务完成时，**不抢占当前舞台**，仅在右上角弹出带「查看」快捷按钮的 Toast 通知，并在胶片条对应条目右上角点亮新完成亮点圆点（点击查看后消除）。
  - **失败任务不进入胶片条**：所有 `FAILED` 状态视频任务统一收进右栏顶栏右侧的红色胶囊「`⚠ 失败 N`」，点击打开右侧「失败任务」抽屉，支持单条「救援（Rescue）」「重试」「删除」以及顶部「全部重试」「清理全部失败」。

---

### 2.2 作品血缘归类决策（决策 7～12）

#### 决策 7：确立四层作品血缘模型
所有工坊与短剧产出统一映射到清晰的四层层级，避免扁平目录与过度复杂图谱：

```text
Level 1: 工程（DramaProject / project_id）
  └── Level 2: 镜头 / 角色（role_name / shot_index）
        └── Level 3: 批次（图片 batch_id / 视频精修链 root_task_id / 语音 batch_id）
              └── Level 4: 版本（图片批次内单张 / 视频 revision v1→v2→v3）
```

#### 决策 8：复用既有短剧工程概念 + 跨工坊上下文自动带入
- 「工程」直接复用现有短剧工程（`DramaProjectRecord` / `project_id`），**不新建抽象的通用项目表或概念**，避免与短剧工坊、Asset Vault `AssetCollection` 产生双轨心智冲突，同时天然兼容 ADR-0025 后续的剧集（Series）/分集演进。
- 图片工坊与视频工坊左栏新增「**归属工程（可选）**」下拉选择器，默认选项为「不归属工程」，选项从 `GET /admin/api/v1/drama/projects` 加载。
- 从短剧画布（`#/drama`）跳转到图片/视频工坊（如 `#/images?project=<id>&shot=<n>&role=<name>` 或 `#/video?project=<id>&shot=<n>&role=<name>`）时，工坊自动解析参数预选归属工程、镜头号与角色名（并可附带参考图），生成产物自动携带该归属元数据入库。

#### 决策 9：胶片条中的工程「合集卡」折叠与防打断缓冲
- 胶片条内归属于同一工程的多批本工坊作品，自动收拢为一张「**合集卡**」：2×2 拼图封面、高亮边框、左上角「合集」角标、右下角「`N 批`」计数。
- 合集卡在胶片条中的位置按**该工程在本工坊的最近产出时间**与其他独立批次统一降序排列。
- **防打断缓冲规则**：创作者在当前页面刚生成的新一批作品（即便已选择归属工程），先作为独立批次置顶展示在胶片条首位并直接上舞台检视，直到用户主动切换其他批次或刷新页面后再收拢进对应工程的合集卡，避免「刚出图就瞬间被折进合集找不到」。
- 点击胶片条中的合集卡将其调上舞台时，舞台按该工程下的「角色 / 镜头」分行预览本工坊产出，底部主操作提供「打开完整合集」与「继续为该工程创作」（自动锁定左栏归属工程）。
- 未归属工程的作品保持按单个批次独立展示，不受折叠影响。

#### 决策 10：跨媒体完整合集（「全部作品」抽屉 →「按工程」视图）
- 「全部作品」抽屉顶部提供视图切换芯片：**「按时间」**（原有平铺搜索/筛选网格）与**「按工程（血缘合集）」**。
- 「按工程」视图聚合**跨工坊、跨来源（工坊手创 + 短剧画布 + MCP 等）、跨媒体（图片 + 视频 + 语音）**的全部作品：
  1. **工程总览网格**：每张工程合集卡采用不对称 3 格拼图封面 + 工程标题 + `🖼 图 / 🎬 视 / 🎵 音` 三类计数 + 最近更新时间；末尾固定提供「未归属工程」聚合桶。
  2. **工程明细视图**：点开任一工程后进入双栏视图——
     - 左侧按「角色（如 `角色 · 林月`）」与「镜头（如 `镜头 #1 · 桥上相遇`、`镜头 #2 · 雨中回眸`）」分行，未指定角色/镜头的归入「未分组产出」行；每行是一条横向迷你胶片流，按生产管线从左到右串联并用 `→` 指示派生方向（`定妆图 / 三视图 / 分镜图 → 视频 v1 / v2 → 配音`）。
     - 右侧为粘性预览面板，点击任意小胶片节点即刻预览对应图片/视频/音频，并提供「**在工坊打开**」（跳转对应工坊并将该批调上舞台）与「下载」操作。

#### 决策 11：舞台「详情」底部的可视化血缘链
- 展开舞台「详情」面板后，底部展示一行可交互血缘链：
  - 左侧显示归属路径：`工程：<工程名> › 镜头 #<N> / 角色 <名>`，其中**工程名可点击直接跳转打开「全部作品 → 按工程 → 该工程明细」**。
  - 右侧展示有向血缘节点：`[上游来源节点] → [本作品（高亮）] → [下游派生节点]`（例如图片展示 `角色定妆图 → 本作品 → 视频 ×2（视频工坊）`；视频展示 `参考图（图像工坊） → 本视频 v2 → ♪ 配音（语音工坊）`）。
  - 任意上游/下游节点均可点击跳转至对应工坊并定位该作品上舞台（同工坊原地切换舞台，跨工坊带参数 hash 跳转）。

#### 决策 12：统一血缘数据模型、只读聚合接口与一次性旧数据迁移
1. **三类媒体表统一血缘字段**（`internal/db/models.go`，严格零 CGO、兼容 SQLite 与 PostgreSQL GORM `AutoMigrate`）：

   | 模型 / 表 | 已有字段 | 本次新增字段 |
   | :--- | :--- | :--- |
   | `GalleryWork` (`gallery_works`) | `project_id`, `project_title`, `role_name`, `shot_index`, `source` | `batch_id` (`size:64;index`), `derived_from` (`serializer:json;type:text`, `[]string`) |
   | `VideoTaskRecord` (`video_task_records`) & `VideoTask` | `parent_task_id`, `root_task_id`, `revision`, `image_url`, `audio_url` | `project_id` (`size:64;index`), `project_title` (`size:255`), `role_name` (`size:128;index`), `shot_index` (`default:0;index`), `source` (`size:48;default:'video_studio';index`), `batch_id` (`size:64;index`), `derived_from` (`serializer:json;type:text`, `[]string`) |
   | `AudioGenerationRecord` (`audio_generation_records`) | `voice_id`, `provider`, `input_text`, `audio_url` | `project_id` (`size:64;index`), `project_title` (`size:255`), `role_name` (`size:128;index`), `shot_index` (`default:0;index`), `source` (`size:48;default:'tts_studio';index`), `batch_id` (`size:64;index`), `derived_from` (`serializer:json;type:text`, `[]string`) |
   | 前端 IndexedDB `StoredImageRecord` (`ai_web_free_studio_db`) | `projectId`, `projectTitle`, `roleName`, `shotIndex`, `source` | `batchId?: string`, `derivedFrom?: string[]`（升级至 `DB_VERSION = 4`，新增 `by_batch_id` / `by_project_id` 索引） |

   - **`derived_from` 元素编码规范**：采用带媒体前缀的紧凑引用 ID（如 `img:<gallery_work_id>`、`vid:<task_id>`、`aud:<audio_record_id>`，同时兼容解析无前缀裸 ID 按表匹配），明确表达跨媒体输入来源（图生图参考图、图生视频首帧图、MuseTalk 口型同步的底图与驱动语音等）。
   - **写入契约**：
     - `POST /admin/api/v1/gallery`（`SaveWorkRequest`）与 `drama_executor.go` 的 `SaveWorkInternal` 接收并透传 `batch_id`、`derived_from`；
     - `POST /admin/api/v1/videos/generations` 与 `VideoHandler.Generations`（含 `drama_executor.go` 调用路径）接收可选 `project_id`、`project_title`、`role_name`、`shot_index`、`source`、`batch_id`、`derived_from`，并在存在 `image_url` / `audio_url` 且未显式传 `derived_from` 时自动反查补全来源 ID；
     - `POST /admin/api/v1/audio/speech` 与 `AudioHandler.recordAudioHistory`（含短剧配音调用路径）接收可选血缘字段并持久化（本次**不修改 `TTSStudio.tsx` UI**）。

2. **新增只读作品聚合与血缘查询接口**（挂载于 `/admin/api/v1/*`，受 `AdminAuthorization` 保护）：
   - `GET /admin/api/v1/works/projects`：按工程返回跨媒体合集摘要列表（`project_id`、`project_title`、`cover_urls` 最多 3 张拼图封面、`image_count`、`video_count`、`audio_count`、`latest_at`），按 `latest_at` 降序排列，并附带 `unassigned`（未归属工程）统计桶。
   - `GET /admin/api/v1/works/projects/:project_id`：返回指定工程的跨媒体血缘明细，按「角色（`role_name`）」与「镜头（`shot_index`）」分组为有序 `rows`，每行内按 `image（定妆/场景/分镜）→ video（按 root_task_id 折叠版本链）→ audio（配音）` 顺序返回轻量作品节点（含缩略图 URL、标签、版本数、来源、创建时间与 `derived_from`）。
   - `GET /admin/api/v1/works/:kind/:id/lineage`（`kind ∈ {image, video, audio}`）：返回单作品的所属工程/角色/镜头、直接上游来源列表 `sources`（由 `derived_from` 与 `parent_task_id` 解析）以及直接下游派生列表 `derivatives`（反向匹配 `derived_from` 与 `parent_task_id`），供舞台「详情」底部的血缘链渲染。

3. **旧数据一次性幂等迁移（One-Time Backfill）**：
   - 在 `internal/db` 初始化阶段执行一次幂等迁移（通过 `schema_meta` 表写入 `key = "work_lineage_backfill_v1"` 标记，已执行则直接跳过，避免重复扫描远程 PG）：
     1. **图片 URL 索引构建**：读取既有 `gallery_works` 的 `id`、`url`、`file_path`、`project_id`、`project_title`、`role_name`、`shot_index`，对 URL 去除域名与查询串（如 `?w=480`）后按归一化路径与文件名建内存映射表；对 `audio_generation_records` 同理建表。
     2. **视频 `derived_from` 反查补全**：遍历 `derived_from` 为空且存在 `image_url` 或 `audio_url` 的历史 `video_task_records`，用归一化路径反查匹配对应的 `img:<id>` / `aud:<id>` 写入 `derived_from`。
     3. **视频 `project_id` 向上继承**：若历史视频记录 `project_id` 为空，但反查到的来源图拥有非空 `project_id`，则自动继承该来源图的 `project_id`、`project_title`、`role_name`、`shot_index`（已有值不覆盖）；若视频属于精修链（`root_task_id` 非空），同时将根任务的 `project_id` / `role_name` / `shot_index` 向下同步给同链子版本。
     4. **历史图片批次策略**：旧图片不在数据库强行改写不可逆 `batch_id`（或在显式开关下仅对无歧义记录回填），读取与前端展示层统一套用确定性启发式归组函数，保留未来调优窗口参数的空间。

4. **变更范围边界**：
   - 语音工坊（`web/src/views/TTSStudio.tsx`）：本次仅打通后端与接口血缘字段写入，**不改 UI**。
   - 短剧工坊（`web/src/views/ShortDramaStudio.tsx`）：**不动**既有画布结构，仅在需要从节点跳转工坊时透传 URL hash 工程/镜头参数。
   - 资产库 v2（`web/src/views/AssetsVaultView.tsx`）：**不动**既有数据模型与页面定位。

---

## 3. 分阶段实施计划 (Phased Implementation Plan)

本 ADR 自身以纯文档 PR 提交，获批后拆分为 **3 个独立、可验证、可回滚的 PR** 依次落地：

| 阶段 | PR 主题 | 核心改动范围 | 验收标准 |
| :--- | :--- | :--- | :--- |
| **PR①** | 后端血缘字段 + 历史迁移补全 + 只读作品聚合接口 | `internal/db/models.go`、`internal/db/db.go`（AutoMigrate + `work_lineage_backfill_v1` 幂等迁移）；`internal/handler/{gallery_handler,video_handler,audio_handler,drama_executor,router}.go`；新增 `internal/handler/work_lineage_handler.go` 及对应 `*_test.go` | `CGO_ENABLED=0 go test ./...` 全绿；覆盖 SQLite 迁移幂等性、URL 反查补 `derived_from` & `project_id`、`/works/projects`、`/works/projects/:project_id`、`/works/:kind/:id/lineage` 单测；旧 API 100% 向后兼容 |
| **PR②** | 图片工坊舞台化 + 跨工坊公共组件库 | 新增 `web/src/components/studio/`（`StudioStage.tsx`、`StudioFilmstrip.tsx`、`StudioAllWorksDrawer.tsx`、`StudioMoreMenu.tsx`、`StudioDetailsLineage.tsx`、`batchGrouping.ts`）；更新 `web/src/api/client.ts`、`web/src/lib/storage.ts`（IndexedDB v4）；重构 `web/src/views/ImageStudio.tsx` | 舞台默认聚焦最新批次；左栏「找灵感」抽屉与「归属工程」下拉可用；多图批次合并 + 旧数据启发式归组；胶片条 ~30 批 + 工程合集卡 + 刚生成先单显规则 + `← →` 切换；骨架占位与主/次操作分层达标；`cd web && npx tsc --noEmit && npm run build && go test ./...` 全绿 |
| **PR③** | 视频工坊舞台化 + 「按工程」跨媒体血缘合集视图 | 重构 `web/src/views/VideoStudio.tsx`（复用 `web/src/components/studio/*`、左栏「运镜」抽屉与已选 chip、删/收模式说明条、精修链版本切换/对比、进行中分区 + 非抢占 Toast + 失败抽屉）；完善 `StudioAllWorksDrawer.tsx`「按工程（血缘合集）」总览与双栏明细 + 「在工坊打开」跳转；短剧画布节点跳工坊带参自动回填 | 视频精修链聚合为单格且舞台支持 `v1/v2/v3` 切换与版本对比；后台完成不抢舞台；失败任务收进失败抽屉可重试/救援/清理；「按工程」视图完整串联 图→视→音 血缘管线且支持血缘链双向点击跳转；前端构建与 Go 全量测试全绿 |

---

## 4. 备选方案与放弃理由 (Alternatives Considered & Rejected)

| 备选方案 | 核心思路 | 放弃理由 |
| :--- | :--- | :--- |
| **A. 保留右侧双 Tab（「提示词广场 / 我的作品库」）** | 维持现有 Tab 结构，仅精简图片卡片按钮 | 双 Tab 仍导致灵感查找与作品审阅互斥切换，且不能解决多张历史平铺失焦的问题；左栏「找灵感/运镜」抽屉既保持主舞台可见，又能让图片与视频工坊交互范式彻底统一 |
| **B. 历史作品改用紧凑网格（无舞台 + 胶片条）** | 去掉大卡片元信息，改用高密度瀑布流/紧凑网格 + 灯箱查看 | 紧凑网格适合「海量浏览」，但不适合「边改 Prompt 边审阅刚生成的这一批」的迭代创作心流；每次检视仍需频繁开关灯箱，操作路径更长 |
| **C. 采用竖向时间线布局（类似 Midjourney 竖向 Feed）** | 右侧做成按时间倒序的竖向批次流，上下滚动浏览 | 竖向滚动在单屏内只能同时看到 1～2 批，横向对比多批效率低，且对 16:9 宽屏视频和多图 2×2 网格空间利用率差；「上方大舞台 + 下方紧凑横向胶片条」在桌面宽屏工作台下主次最分明 |
| **D. 新建通用多对多血缘边表（`work_lineage_edges`）** | 引入独立的图边表记录任意 `(src_type, src_id, dst_type, dst_id, edge_type)` | 对当前轻量个人/小团队单二进制网关过度设计：增加额外的跨表写事务、删除级联维护与同步引擎（SQLite ↔ PG）表同步复杂度；单向 `derived_from` JSON 数组 + `project_id`/`role_name`/`shot_index` 即可完整覆盖 1 跳来源/派生查询与工程聚合，零额外表维护成本 |
| **E. 纯前端推断血缘关系（不改后端表与聚合接口）** | 前端拉取全量图片、视频、语音列表后在浏览器按 URL/时间拼接工程与派生关系 | 全量拉取三端历史数据存在明显带宽与内存瓶颈，换浏览器后与服务端分页不一致；且语音/视频未落库 `project_id` 时无法支撑显式手动归属工程，也不利于后续统一 MCP（ADR-0024）直接查询工程产出 |
| **F. 资产库统一收编工坊所有作品** | 把生图/视频/配音历史全部并入 `user_assets`（`#/assets`），取消独立作品画廊 | 违背 ADR-0022 的清晰职责分工：创作过程会产生大量试错废片与中间迭代版本，直接混入精选资产库会迅速污染可复用角色/场景/提示词母版；保留「工坊画廊（全量过程）→ 显式存入 → 资产库（精选母版）」漏斗是最健康的边界 |

---

## 5. 风险与缓解措施 (Risks & Mitigations)

### 5.1 旧数据启发式归组误判
- **风险**：历史图片无 `batch_id`，按「同 `prompt` + 同 `model` + 时间相邻（≤ 20 秒）」归组时，可能将用户手快连点两次的同 Prompt 单张请求误合并为一批，或将上游返回慢、单张落库耗时拉长的同批图误拆为两批。
- **缓解**：
  1. 严格限制启发式窗口（默认 20 秒、单批上限 8 张）并同时匹配 `prompt` + `model` + `mode` + `size`；
  2. 启发式归组仅作用于 `batch_id == ""` 的历史数据，不覆盖数据库原记录；所有新生成图片统一由前端/后端生成显式 `batch_id`（如 `b_<uuid8>`），彻底杜绝新数据歧义；
  3. 舞台内单张删除、设为参考、Remix 均针对**当前选中的单张图片 ID** 执行，即便启发式误合也不会造成误删或功能不可用。

### 5.2 IndexedDB Schema 迁移与本地/服务端一致性
- **风险**：`web/src/lib/storage.ts` 中 `ai_web_free_studio_db` 从 `DB_VERSION = 3` 升至 `4` 时，若用户同时打开多个浏览器标签页，可能触发 IndexedDB `onblocked` 超时回退（现有 `openStudioDB` 设有 1.5s 超时）；同时旧本地缓存与服务端画廊同步时可能出现同一张图缺 `batchId` 的情况。
- **缓解**：
  1. `onupgradeneeded` 仅执行增量 `createIndex`（对既有 `STORE_IMAGES` 添加 `by_batch_id` / `by_project_id` 索引），绝不清空或重建对象仓库；
  2. 在打开成功后监听 `db.onversionchange = () => db.close()`，避免后台旧标签页长期阻塞新版本升级；
  3. `loadUnifiedImages` 合并服务端与本地记录时，优先采用服务端的 `batch_id` / `project_id` / `derived_from` 元数据并静默回填 IndexedDB，保证多端切换一致。

### 5.3 大规模作品下的前端与查询性能
- **风险**：高频创作后，单个工程或历史画廊可能累积数百至上千张高分辨率 PNG 与几十条 MP4；若胶片条、工程拼图封面或「按工程」明细直接加载原图/视频元素，将造成内存飙升、滚动掉帧与带宽浪费。
- **缓解**：
  1. **缩略图强制降采样**：胶片条缩略图、合集 2×2 / 3 格拼图与「全部作品」网格统一使用现有服务端缩略图参数 `?w=320` / `?w=480`（`toThumbImageUrl`），仅舞台主画幅与放大查看加载高分辨率原图；
  2. **胶片条硬上限与懒加载**：胶片条默认仅渲染最近约 **30 批**，缩略图启用 `loading="lazy" decoding="async"`；历史全量浏览收敛至「全部作品」抽屉，抽屉内采用分页拉取（`page_size=50`）与可视区渲染控制（超过 120 项启用列表虚拟化或分段加载）；
  3. **视频解码与 ObjectURL 回收**：全页同一时刻仅舞台允许挂载 1 个活跃 `<video>` 播放器，胶片条与工程明细统一使用封面图（`cover_path` 或首帧占位），并在组件卸载/批次替换时严格释放 `URL.revokeObjectURL`；
  4. **后端查询索引化**：为 `project_id`、`batch_id`、`root_task_id`、`source` 建立数据库索引；`GET /admin/api/v1/works/projects` 与 `GET /admin/api/v1/works/:kind/:id/lineage` 均 `Omit("blob_data")` 避免大字段扫表。

### 5.4 历史 URL 反查漏匹配与工程约束合规
- **风险**：早期视频任务的 `image_url` 可能存为带域名的完整 URL、临时外部签名 URL 或带 `?w=480` 缩略图后缀，直接等值匹配会漏掉血缘回填。
- **缓解**：
  1. 一次性迁移对 URL 执行路径归一化（剥离协议/主机名、移除查询串与 `/storage/images/` 前缀提取规范文件名及 ID）；外部已过期签名 URL 无法匹配时安全跳过，不阻断启动；
  2. 全程遵守仓库工程约束：后端零 CGO（`CGO_ENABLED=0` 纯静态编译）、兼容 SQLite / PostgreSQL 与内存兜底模式；前端严格使用 Tailwind CSS + shadcn/ui Zinc 设计体系，不向 `#/chat` 之外引入 `@openuidev/*`。
