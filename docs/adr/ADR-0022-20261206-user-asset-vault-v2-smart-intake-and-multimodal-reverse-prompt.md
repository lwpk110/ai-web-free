# ADR-0021: 统一资产库 v2：智能收纳器、复合资产画廊、分层 URL 提取与多模态视觉推理反推

<!-- grill-me-session: user-asset-vault-v2 -->
<!-- grill-me-topic-hash: vaultv20021 -->

| 字段 | 内容 |
| :--- | :--- |
| 状态 | Accepted |
| 日期 | 2026-12-06 |
| 来源会话 | `user-asset-vault-v2` |
| 触发方式 | 架构演进与需求收敛归档 |

## 1. 背景与问题定义 (Context & Problem Statement)

`#/assets` v1 实现了零 CGO 多类型持久化、SHA-256 去重与跨工坊桥接，但实际高频创作收藏中存在 4 类关键痛点：
1. **入口割裂**：新建表单、文件上传、URL 抓存分散在三个孤立弹窗中，`Ctrl+V` 直接盲存导致缺乏预处理与结构化编辑。
2. **孤立资产模型**：一段提示词或角色卡无法与对应的一批效果图/立绘绑定并设封面，无法既在提示词中浏览画廊又在图片库中单独复用参考图。
3. **表单同质化**：7 类资产（`prompt` / `image` / `video` / `audio` / `character` / `text` / `file`）共用相似输入框，缺少双语分栏、变量槽位、角色设定、Markdown 预览等专属表单。
4. **缺少智能分析**：粘贴网页 URL 或图片后无法自动识别网页正文/候选大图、无法用多模态深度推理模型看图反推提示词。

## 2. 核心架构决策 (Architectural Decisions)

1. **复合资产与双向关联模型（`UserAsset` 扩展字段）**：
   - 在 `internal/db/models.go` 的 `UserAsset` 新增 `content_zh`、`parent_asset_id`、`group_id`、`cover_url`（GORM AutoMigrate 与 `NewTypedSyncTable` 自动兼容 SQLite/PG 双向同步与纯内存兜底）。
   - 子效果图同时作为独立 `image` 资产入库（`parent_asset_id = parent.ID`、`source = "bundle_attachment"`），列表与详情查询统一返回 `attachments` / `attachment_count` 与 `parent_asset` 双向摘要。
   - 删除主资产默认仅解除子资产关联（`delete_children=false`），同时提供连带删除选项（`?delete_children=true`）。
2. **分层智能 URL 抓取器 (`POST /admin/api/v1/assets/extract-url`)**：
   - **Layer 1**：直链媒体/文档快速识别，直接返回类型与文件名。
   - **Layer 2**：复用代理池抓取静态 HTML，使用 `goquery` 解析标题、OpenGraph、JSON-LD、正文文本与过滤后的高质量候选图片列表；全程实施 `ValidatePublicMediaURL` SSRF 校验（含重定向检查）。
   - **Layer 3**：检测 JS SPA 占位或显式开启 `use_browser_fallback` 时，探测本机 Chrome/Chromium 复用 `chromedp` 渲染提取（无 Chrome 时优雅降级返回 Layer 2 结果）。
3. **多模态视觉推理看图反推 (`POST /admin/api/v1/assets/reverse-prompt`)**：
   - 通过 `GET /admin/api/v1/assets/ai-models` 探测活跃号池模型能力并优先推荐支持视觉与深度思考的模型（Gemini 2.5/3 Pro、ChatGPT GPT-5/o3/o4-mini/4o、DashScope Qwen-VL、SiliconFlow VL）。
   - 统一提取原生思考链（`ThinkingText` / `reasoning_content`）与 `<thinking>` 标签推理过程，返回结构化双语提示词、负向词、变量槽位与推荐参数，前端支持一键回填或升级为「提示词 + 效果图」复合资产。
4. **统一智能收纳弹窗与全类型差异化表单**：
   - `AssetSmartIntakeModal.tsx` + `AssetTypeFormFields.tsx` 收敛全局 `Ctrl+V`、拖拽、URL 提取与 AI 文本解析，严格遵循 Tailwind CSS + Porcelain/Obsidian 设计语言，不向 `#/chat` 之外引入 `@openuidev/*`。

## 3. 影响范围 (Consequences)

- 详细规范见 [`openspec/specs/storage/user-asset-vault.md`](../../openspec/specs/storage/user-asset-vault.md)。
- 后端：`internal/db/models.go`、`internal/provider/{gemini_protocol,dashscope_provider,siliconflow_provider}.go`、`internal/handler/{asset_vault_handler,asset_vault_ai,router,asset_vault_handler_test}.go`。
- 前端：`web/src/api/client.ts`、`web/src/lib/assetBridge.ts`、`web/src/components/{AssetTypeFormFields,AssetSmartIntakeModal,AssetVaultPickerModal}.tsx`、`web/src/views/{AssetsVaultView,ImageStudio}.tsx`。
