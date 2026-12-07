# 统一用户收藏与创意资产库（User Asset Vault · `#/assets`）设计规范

## 1. 设计目标与工程约束

本规范定义 `ai-web-free` 的统一「用户收藏与创意资产库（`#/assets`）」模块，解决当前各创作工坊（图像、视频、语音、短剧、对话工作台）收藏与资产分散、易随工坊历史清理丢失、且无法跨工坊直接复用的问题。

### 1.1 核心工程约束
1. **严格零 CGO 与纯静态编译（`CGO_ENABLED=0`）**：
   - 基于 `internal/db`（GORM + 纯 Go SQLite/PostgreSQL/MySQL）新增持久化表 `asset_collections` 与 `user_assets`，并在 `db == nil` 时提供线程安全的纯内存兜底，绝不依赖本地必须可写磁盘或 CGO 驱动。
   - 同步接入 `internal/db/db.go` (`CoreModels`)、`internal/db/sync_types.go` (`DefaultSyncTables`)、`internal/db/materialize_pg_to_sqlite.go` 与 `internal/db/migrate_sqlite_to_pg.go`，保证离线物化与云端双向同步一致。
2. **非破坏性兼容既有表与工坊历史**：
   - 完整保留现有 `GalleryWork`、`PromptFavorite`、`VideoTaskRecord`、`CustomVoiceModelRecord` 不变，清理工坊历史记录不会删除已收藏转存入 `user_assets` 的资产。
   - 提供幂等 `POST /admin/api/v1/assets/sync-existing` 接口与前端「从既有收藏/作品同步转存」入口，支持按 `source_ref_id` 与 `content_hash` 去重转存。
3. **二进制存储与 SHA-256 内容去重**：
   - 复用现有 `storage.StorageEngine`（`SaveInCategory`：`images` / `videos` / `audio` / `files`，支持本地/七牛分级/内存兜底，并在写入失败或无存储引擎时退回 `BlobData`）。
   - 对上传、剪贴板粘贴、URL 安全抓存或文本/提示词内容计算 **SHA-256 (`content_hash`)**，同一资产内容重复入库时自动命中去重并返回既有记录（可选更新收藏/置顶状态或关联新合集）。
   - URL 抓存严格复用 `provider.ValidatePublicMediaURL` SSRF 防护（默认拦截回环/私网/内网域名，测试可通过显式选项注入）。
4. **双层前端作用域约束**：
   - `#/assets`（`AssetsVaultView.tsx`）严格遵循 Tailwind CSS + Porcelain / Obsidian 精工设计语言，**严禁在 `#/chat` 之外引入 `@openuidev/react-*`**。
   - AI Copilot 仅在 `#/chat` 对话链路与统一 MCP 注册表内通过 `studio_asset_vault` 工具及 `/assets` 技能联动查询与保存资产。

---

## 2. 全能创意资产类型与数据模型

### 2.1 资产类型矩阵 (`UserAsset.Type`)

| 类型 (`type`) | 子类型 (`sub_type` 示例) | 核心字段与结构 | 主要目标工坊联动 |
| :--- | :--- | :--- | :--- |
| `prompt` | `image` / `video` / `chat_system` / `general` | `content`（正向提示词）、`negative_prompt`、`variables_json`（兼容 `PromptPlaza` 的 `[变量]` 槽位）、`meta_json`（`model` / `size` / `mode` / `provider` / `camera_style`） | `#/image`、`#/video`、`#/chat`、`#/drama` |
| `image` | `reference` / `portrait` / `scene` / `scene_ref` / `prop_ref` / `storyboard` | 二进制托管路径 `url` + 缩略图 `thumb_url`（`?w=480`）、`mime_type`、`file_size` | `#/image`（参考图编辑）、`#/video`（首帧图生视频）、`#/drama`、`#/chat` |
| `video` | `clip` / `b_roll` / `motion` | 视频文件 `url`、`mime_type`、`meta_json`（`duration` / `aspect_ratio` / `model`） | `#/video`、`#/drama` |
| `audio` | `voice_sample` / `dubbing` / `bgm` | 音频文件 `url`、`mime_type`、`meta_json`（`voice_id` / `transcript` / `locale` / `gender`） | `#/tts`（音色克隆/试听）、`#/video`（音视频参考）、`#/drama` |
| `character` | `persona` / `role_card` | `content`（角色小传/设定）、`cover_url` / `attachments`（多视图定妆图）、`meta_json`（`voice_id` / `appearance` / `personality` / `ref_images`） | `#/drama`、`#/chat`、`#/image` |
| `scene` | `location` / `interior` / `exterior` | `content`（空间环境建筑陈设）、`cover_url` / `attachments`（空景参考图组）、`meta_json`（`visual_anchors` / `lighting_variant`） | `#/drama`、`#/image`、`#/chat` |
| `prop` | `narrative_prop` / `artifact` / `costume` | `content`（道具材质与叙事细节）、`cover_url` / `attachments`（白底图/状态图组）、`meta_json`（`state_variants` / `scale_ref`） | `#/drama`、`#/image`、`#/chat` |
| `text` | `script` / `dialogue` / `snippet` | `content`（脚本文本/旁白/长文案） | `#/tts`、`#/drama`、`#/chat` |
| `file` | `document` / `reference` / `data` | 上传文件 `url`、`file_path`、`mime_type`、`file_size` | `#/chat`、通用下载预览 |

### 2.2 表结构 (`AssetCollection` & `UserAsset`)

- **`asset_collections` (`AssetCollection`)**：
  - `id` (`varchar(64)`, PK)
  - `name` (`varchar(128)`, not null, index)
  - `description` (`text`)
  - `color` (`varchar(32)`, default `'zinc'`)
  - `icon` (`varchar(64)`, default `'folder'`)
  - `sort_order` (`int`, default `0`)
  - `created_at` / `updated_at`
- **`user_assets` (`UserAsset`)**：
  - `id` (`varchar(64)`, PK)
  - `type` (`varchar(32)`, not null, index)
  - `sub_type` (`varchar(48)`, index)
  - `title` (`varchar(255)`, not null, index)
  - `description` (`text`)
  - `content` (`text`) — 主正文（Prompt 类型下优先存放英文正向提示词）
  - `content_zh` (`text`) — 中文提示词 / 双语对照正文
  - `negative_prompt` (`text`)
  - `variables_json` (`text`)
  - `meta_json` (`text`)
  - `collection_id` (`varchar(64)`, index)
  - `parent_asset_id` (`varchar(64)`, index) — 复合资产父节点 ID（例如效果图关联所属 `prompt` / `character`）
  - `group_id` (`varchar(64)`, index) — 复合资产分组 ID
  - `cover_url` (`text`) — 主资产封面图 URL（用于 `prompt` / `character` 卡片封面与轮播首选）
  - `tags` (`text`, JSON string array)
  - `is_pinned` (`bool`, index)
  - `is_favorite` (`bool`, index)
  - `source` (`varchar(64)`, index)
  - `source_ref_id` (`varchar(128)`, index)
  - `source_url` (`text`)
  - `storage_type` (`varchar(32)`)
  - `file_path` (`varchar(255)`)
  - `url` (`text`)
  - `thumb_url` (`text`)
  - `blob_data` (`blob`, `json:"-"`)
  - `file_size` (`bigint`)
  - `mime_type` (`varchar(128)`)
  - `content_hash` (`varchar(64)`, index)
  - `use_count` (`bigint`)
  - `last_used_at` (`*datetime`)
  - `created_at` / `updated_at`

---

## 3. 后端 API 契约

### 3.1 管理端路由（受 `AdminAuthorization` 保护）
- **合集 CRUD**：
  - `GET /admin/api/v1/asset-collections`：列出全部合集及每合集资产计数。
  - `POST /admin/api/v1/asset-collections`：创建合集。
  - `PUT /admin/api/v1/asset-collections/:id`：编辑合集名称、描述、颜色、图标与排序。
  - `DELETE /admin/api/v1/asset-collections/:id`：删除合集，并将所属资产 `collection_id` 置空（不删除资产本体）。
- **资产 CRUD 与采集/同步/备份**：
  - `GET /admin/api/v1/assets`：多维分页检索（`type`、`sub_type`、`collection_id`、`parent_asset_id`、`group_id`、`source`、`tag`、`pinned`、`favorite`、`q`、`page`、`page_size`），返回 `items`（含复合资产 `attachments` / `attachment_count` 与子资产 `parent_asset` 双向摘要）、`total`、`type_counts`、`collections`。
  - `GET /admin/api/v1/assets/:id`：获取单条资产详情（含 `attachments` 与 `parent_asset` 关联摘要）。
  - `POST /admin/api/v1/assets`：创建结构化资产（如 `prompt` / `character` / `text` 或带 `b64_json` / `data_url` 的媒体资产），自动计算 SHA-256 并去重。
  - `POST /admin/api/v1/assets/bundle`：一次创建复合资产（「主提示词/角色卡 + 一批效果图/上传文件/远程候选图」），并发通过 SSRF 校验下载远程候选图经 `StorageEngine` 落盘与 SHA-256 去重，以 `parent_asset_id = primary.ID`、`source = "bundle_attachment"` 建库并回写主资产 `cover_url`。
  - `PUT /admin/api/v1/assets/:id`：更新资产元数据、双语提示词、变量槽位、参数、合集、`cover_url`、`parent_asset_id`、标签、`is_pinned`、`is_favorite`。
  - `POST /admin/api/v1/assets/:id/use`：记录引用次数（`use_count++`、`last_used_at`）。
  - `DELETE /admin/api/v1/assets/:id`：删除资产（同时清理无其他引用的物理存储对象）；默认仅解除子资产 `parent_asset_id` 关联而保留独立图片，传入 `?delete_children=true` 时连带删除子资产。
  - `POST /admin/api/v1/assets/upload`：支持 `multipart/form-data`（字段 `file`、`type`、`sub_type`、`title`、`collection_id`、`parent_asset_id`、`group_id`、`tags` 等）上传任意图片/视频/音频/文本/文件并完成存储与去重。
  - `POST /admin/api/v1/assets/fetch-url`：执行 SSRF 安全校验后抓取远端 URL 并落库存储与去重。
  - `GET /admin/api/v1/assets/ai-models`：探测当前网关号池内已启用且健康的文本解析与多模态视觉推理模型（按视觉与思考能力排序推荐默认模型，标注 `supports_vision` 与 `supports_reasoning`）。
  - `POST /admin/api/v1/assets/ai-parse`：将剪贴板纯文本、富文本 HTML（含内联或外链图片）或混排内容交由可用 LLM 提炼为结构化草稿（`type`、`sub_type`、`title`、`content`、`content_zh`、`negative_prompt`、`variables`、`tags`、`meta`），号池不可用时自动降级为本地启发式规则解析。
  - `POST /admin/api/v1/assets/extract-url`：分层智能 URL 抓取与表单预填（SSRF 校验 + 重定向检查；Layer 1 媒体直链快速识别；Layer 2 代理池静态 HTML 元数据/OpenGraph/JSON-LD/正文与高质候选图抽取；Layer 3 可选本机 Chrome/Chromium SPA 动态渲染兜底；结合 AI 结构化提炼草稿与 `candidate_images[]`）。
  - `POST /admin/api/v1/assets/reverse-prompt`：支持 `multipart/form-data` 或 JSON（`image_data_url` / `b64_json` / `asset_id` / `image_url`），路由到选定或自动择优的高级多模态推理模型（Gemini Web Thinking/Pro、ChatGPT Vision/Thinking、DashScope Qwen-VL、SiliconFlow VL），返回可折叠思考链 `reasoning` 与双语提示词、负向词、变量槽位及推荐参数。
  - `POST /admin/api/v1/assets/sync-existing`：扫描既有 `GalleryWork`（收藏或全部可选）、`PromptFavorite`（联动 `PromptPlaza`）、`VideoTaskRecord`（成功作品）、`CustomVoiceModelRecord`（克隆音色），幂等转存至 `user_assets`。
  - `GET /admin/api/v1/assets/export?format=json|markdown`：导出资产包为结构化 JSON 或 Markdown（含 YAML/区块元信息、双语正负向提示词、变量槽位与媒体引用）。
  - `POST /admin/api/v1/assets/import`：支持 JSON 资产包或 Markdown 提示词文档批量导入，自动 SHA-256 去重。
  - `GET|HEAD /admin/api/v1/assets/:id/content`：统一读取资产二进制内容（优先本地磁盘/分层存储，退回 `BlobData`），支持 HTTP Range。

### 3.2 对外 `/v1` 与静态路由
- 受 `GatewayKeyAuth` + `LegacyAuthorization` 保护：
  - `GET /v1/assets`
  - `POST /v1/assets`
  - `POST /v1/assets/bundle`
  - `GET /v1/assets/ai-models`
  - `POST /v1/assets/ai-parse`
  - `POST /v1/assets/extract-url`
  - `POST /v1/assets/reverse-prompt`
  - `GET /v1/assets/:id`
  - `PUT /v1/assets/:id`
  - `DELETE /v1/assets/:id`
  - `POST /v1/assets/upload`
  - `POST /v1/assets/fetch-url`
- 静态资源分发（无鉴权读取，强缓存头 + Range 支持）：
  - `GET|HEAD /storage/files/:filename`
  - `GET|HEAD /v1/assets/:id/content`

---

## 4. MCP 与 AI Copilot 联动

- 在 `internal/handler/mcp_handler.go` 与 `internal/handler/mcp_extended_tools.go` 的 `studio` 作用域注册统一工具 **`studio_asset_vault`**：
  - `action` 支持：`list`、`search`、`get`、`create`、`fetch_url`、`update`、`delete`（需 `confirm=true`）、`list_collections`、`create_collection`。
  - 支持资产类型扩展为 `prompt`、`image`、`video`、`audio`、`character`、`scene`、`prop`、`text`、`file`，支持 `local_path`、`image_base64`、`gallery_work_id`、`sub_images` 多图附件挂载及 `bind_to_drama` 双向绑定。
  - 短剧执行器（`drama_executor.go`）与 `drama_select_asset` 自动调用 `SyncDramaAnchorToVault` 在 `user_assets` 创建或更新角色/场景/道具复合物料并回写 `vault_asset_id`。
  - 注册只读 Resource：`ai-web-free://studio/asset-vault` 与 `ai-web-free://studio/asset-collections`。
- 在 `#/chat` 工作台（`ChatWorkspace.tsx` + `chatModelAdapter.ts`）：
  - 新增 `/assets` 技能胶囊，支持自然语言检索收藏资产、按资产提示词/设定继续创作、以及将对话产物/提示词一键存入资产库。
  - Composer 工具栏提供「从资产库引用」按钮；消息操作栏提供「⭐ 收藏入库」按钮。

---

## 5. 前端导航、页面与跨工坊桥接

1. **导航与路由**：
   - `web/src/components/ui.tsx`：`RouteKey` 新增 `"assets"`，`NAV_ITEMS` 在 `group: "studio"` 下新增 `{ id: "assets", group: "studio", label: "收藏与资产库", hash: "#/assets", ... }`。
   - `web/src/App.tsx`：识别 `#/assets` 并懒加载渲染 `AssetsVaultView`。
2. **统一跨工坊桥接（`web/src/lib/assetBridge.ts`）**：
   - 定义 `AssetDispatchTarget = "image" | "video" | "tts" | "drama" | "chat"` 与事件 `ai-web-free:asset-dispatch`，使用 `sessionStorage` + `CustomEvent` 递送，支持跳转后消费与已挂载页面实时消费；支持 `action = "bundle"` 同时带入提示词模板与封面参考图。
   - 配套通用轻量弹窗组件（`web/src/components/AssetVaultPickerModal.tsx` 与 `QuickSaveAssetButton` / API），供 `ImageStudio`、`VideoStudio`、`TTSStudio`、`ShortDramaStudio`、`ChatWorkspace` 复用：
     - **⭐ 收藏入库**：保存当前提示词、参数、生成图片/视频/音频或角色设定到 `user_assets`。
     - **从资产库引用**：按目标工坊适配的资产类型过滤选择，一键填充提示词/变量/参考图/音色/角色设定/系统提示词。
3. **v2 智能收纳与全类型差异化表单（`AssetSmartIntakeModal.tsx` & `AssetTypeFormFields.tsx`）**：
   - 统一智能收纳弹窗取代割裂的新建/上传/URL抓存弹窗，页面全局 `Ctrl+V` 与文件拖拽自动拉起弹窗并按内容类型触发 AI 解析、3 层 URL 抓取或图片深度反推。
   - 全 9 类资产（`prompt`、`image`、`video`、`audio`、`character`、`scene`、`prop`、`text`、`file`）均渲染专属表单字段与交互面板（双语分栏、变量槽位编辑、效果画廊挂载与设封面、场景视觉锚点/光照变体、道具状态变体/尺度参照、可折叠视觉推理链 `Reasoning Trace`、Markdown 编辑/预览切换等）。
   - 短剧工坊双向强绑定：`ShortDramaStudio` 导入 `character` / `scene` / `prop` 复合资产时完整拉取 `cover_url` 与 `attachments` 映射为多视图 `ref_images` / `visual_anchors` 并保留 `vault_asset_id` 强引用，同时支持在节点检视器一键同步更新回资产库 v2。
   - 卡片与详情抽屉双向联动：`prompt` / `character` 显示封面与 `+N 图` 角标及画廊轮播；`image` 子资产显示所属父提示词快捷跳转与「带提示词发送到生图工坊」按钮。
