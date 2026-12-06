# ADR-0021: 视频工坊单条 Muse 短片锚定微调与版本链架构

<!-- grill-me-session: ee580c19-7645-418a-bbfb-5b0cc35dd2ee:0 -->
<!-- grill-me-topic-hash: museanchor21 -->

| 字段 | 内容 |
| :--- | :--- |
| 状态 | Accepted |
| 日期 | 2026-12-06 |
| 来源会话 | `ee580c19-7645-418a-bbfb-5b0cc35dd2ee` |
| 触发方式 | `/grill-me` 架构访谈归档 |

## 1. 背景与问题定义 (Context & Problem Statement)

- **原始 `/grill-me` 诉求**：在 `ai-web-free` 视频工坊中，同一 Meta Muse 账号常在同一主对话或子线程内连续生成多条短片。直接打开全局 Muse Chat 会话时，用户需要自行翻找历史消息，且后续追问微调容易误改同会话其他视频；同时历史老记录可能缺少 `upstream_seq` / `upstream_asset_path` 或原账号已不可用，定稿回写也缺乏与原片之间的溯源版本链。

## 2. 决策树访谈记录 (Decision Drivers & Grill-Me Q&A)

#### 决策分支 1（单选）：视频锚定机制

> **已选决策**：自动结构化锚定。在视频工坊 `meta_muse` 卡片提供「继续微调」按钮，打开聚焦锚定模式的 `MuseChatModal` 并自动绑定 `account_email`、`upstream_session_id`、`upstream_msg_id`、`upstream_seq`、`upstream_asset_path`；顶部展示固定「@本条视频」徽章与候选版本切换；后端 `MuseChatSendRequest` 扩展锚点字段并在 `buildMuseFollowupPromptWithAnchor` 中自动注入精准单行结构化引用上下文，出新片后锚点自动跟进最新版并允许随时切回原片或任意历史候选版。

#### 决策分支 2（单选）：上下文消息提取策略

> **已选决策**：锚点聚焦双段窗口。新增 `GET /admin/api/v1/providers/:provider/accounts/:id/muse-chat/anchor-context` 接口，基于 `upstream_seq`（及路径/ID/VID）自动提取「锚点前 2~3 条消息 + 锚点视频消息本身 + 该片后续微调产生的最新 N 条（默认 6 条，可配置）」，并自动过滤无关 `VID-*` 与其他锚点短片噪音；前端提供「查看完整会话 / 回到锚点聚焦视图」开关。

#### 决策分支 3（单选）：定稿回写与版本链

> **已选决策**：基于 `parent_task_id` / `root_task_id` / `revision` 建立非覆盖式版本溯源链。扩展 `db.VideoTaskRecord` 与 `VideoTask` 并兼容纯 Go 零 CGO SQLite `AutoMigrate`；`MuseChatConfirm` -> `RegisterConfirmedMuseVideoWithProvenance` 透传父任务信息，定稿后保留原片不覆盖、生成新 `VideoTask` 置顶入库；视频工坊卡片展示「微调 v2 / v3」版本徽章与原片对比弹窗，支持连续二次微调。

#### 决策分支 4（单选）：边界与老数据分级兜底

> **已选决策**：分级兜底策略。情形 A（原账号活跃但老记录缺失 `upstream_seq` / `upstream_asset_path`）：拉取锚定上下文时按原 Prompt 关键词与创建时间在 `chat.history` 中自动模糊匹配定位最相关视频消息（`fuzzy_prompt_time`）。情形 B（原账号已失效 / 被禁用 / 不存在）：前端弹窗显式告警并提供活跃 `meta_muse` 账号下拉选择，发送微调指令时自动附带本地原片（`/v1/videos/files/...`）或首帧参考图作为参考素材发起跨账号续调。

## 3. 已收敛的架构决策摘要 (Confirmed Decisions Summary)

- **决策 1**：视频锚定机制 → **结构化锚点绑定 + 固定「@本条视频」徽章与版本切换 + `buildMuseFollowupPromptWithAnchor` 精准引用注入**
- **决策 2**：上下文提取策略 → **锚点前 2~3 条 + 锚点本身 + 后续最新 N 条（默认 6 条）双段窗口 + 无关短片噪音过滤 + 完整会话切换开关**
- **决策 3**：定稿回写与版本链 → **`parent_task_id` / `root_task_id` / `revision` 溯源链，保留原片不覆盖并置顶新版本**
- **决策 4**：边界与老数据兜底 → **情形 A 按 Prompt+时间模糊匹配；情形 B 显式切换活跃账号并自动附带本地原片/首帧图续调**

## 4. 落地方案与影响范围 (Implementation Plan & Consequences)

1. `internal/db/models.go`、`internal/handler/video_handler.go`：扩展 `VideoTaskRecord` 与 `VideoTask` 的 `parent_task_id`、`root_task_id`、`revision` 字段，新增 `RegisterConfirmedMuseVideoWithProvenance` 确保定稿保留原片不覆盖并建立版本链。
2. `internal/provider/meta_muse_chat.go`、`internal/provider/meta_muse_provider.go`：新增 `FetchMuseChatAnchorContext`、双段窗口与噪音过滤、`findMuseAnchorIndex`（含情形 A 模糊匹配）、`buildMuseFollowupPromptWithAnchor` 结构化注入，以及 `prepareMuseReferenceMediaFile` 对 `/v1/videos/files/...` 与 `/storage/...` 的本地媒体解析支持。
3. `internal/handler/muse_chat_handler.go`、`internal/handler/router.go`：新增 `GET .../muse-chat/anchor-context` 接口，并在 `MuseChatSendMessage` 与 `MuseChatConfirm` 中补齐跨账号参考原片解析与版本链透传。
4. `web/src/api/client.ts`、`web/src/components/MuseChatModal.tsx`、`web/src/views/VideoStudio.tsx`：视频工坊 `meta_muse` 卡片新增「继续微调」与版本溯源对比弹窗，`MuseChatModal` 支持聚焦锚定模式、候选版本切换、完整会话开关及情形 B 跨账号切换。
