# 生产级专业 AI 对话工作台（Chat Studio）与插件化向量扩展设计规范

## 1. 概述与背景 (Overview & Objectives)

在当前版本中，AI-Web-Free 控制台的对话功能（`#/chat`，即 `GenerativeWorkbench.tsx`）主要扮演两重角色：
1. 智能运维 Copilot（处理 `/diagnose`、`/fix` 等平台根因诊断自愈指令）；
2. Thesys OpenUI 动态卡片 DSL 渲染器。

然而，现有实现仅将对话暂存在单一 `session_key="default"` 的全局槽位中，缺少会话列表与组织抽屉，不支持会话历史回溯、重命名、置顶、导入导出；消息级交互亦缺少重新生成、流式打断（Stop）、Token 消耗与联网引用来源展示。

本规范旨在将 `#/chat` 升级为对标业界顶尖产品（ChatGPT、Claude、TypingMind、Open WebUI）的**全功能、高生产力专业 AI 对话工作台（Chat Studio）**，并在**严格恪守系统零 CGO 与单二进制发布红线**的前提下，确立历史检索与向量数据库的工程边界。

---

## 2. 业界产品调研与关键架构权衡 (Benchmarking & Trade-offs)

### 2.1 业界优秀产品调研矩阵

| 标杆产品 | 核心架构特征 | 交互亮点 | 本项目采纳策略 |
| :--- | :--- | :--- | :--- |
| **ChatGPT / Claude.ai** | 云端微服务 + SSE 流式 + 会话树 | 按时间维度（今天/昨天/7天前）分组、中途随时中断生成、编辑上一轮提问、引用来源浮层 | 采纳其经典会话组织抽屉、消息中途打断、提问编辑与重新生成交互 |
| **Open WebUI** | Python FastAPI + SvelteKit + SQLite/Chroma | 会话管理抽屉、角色预设广场（Presets）、模型横向对比、多模态附件 | 采纳预设角色模板体系与侧边栏折叠抽屉，舍弃其重型 Python/Chroma 依赖 |
| **LibreChat** | Node.js + MongoDB + Redis + MeiliSearch + pgvector | 深度会话分支树（Forking）、插件系统、完整导入导出 | 采纳 Markdown/JSON 导入导出格式，避免其繁复的重型中间件矩阵 |
| **TypingMind** | Local-First 纯前端 + IndexedDB + 本地倒排索引 | 毫秒级极速响应、离线可用、按文件夹/标签分类、纯内存全文搜索 | 采纳 Local-First 理念与前端毫秒级倒排索引，与服务端 SQLite 组成双写镜像 |

### 2.2 中间件与向量数据库（LanceDB）选型剖析

针对是否引入 LanceDB、Redis 或外部向量数据库的重大疑问，规范确立以下准则：

1. **坚决排斥嵌入式 LanceDB（红线约束）**：
   - 本项目核心红线：`CGO_ENABLED=0` 纯静态编译，基于 `distroless/static-debian12:nonroot`。
   - LanceDB 底层为 Rust 开发，其 Go SDK 依赖 CGO / C-FFI 绑定。在纯静态编译模式下**无法构建**。
   - 强行引入 LanceDB 独立容器会极大增加用户部署门槛，违背单二进制极简私有化交付原则。
2. **全文检索（FTS）优先覆盖 99% 的核心诉求**：
   - 历史会话查找的核心场景为精准定位特定代码、报错、配置等字词（例如搜索包含“dockerfile”或“turnstile”的会话）。
   - 纯 Go SQLite 原生 FTS5 或前端 MiniSearch 倒排索引在**零外部中间件、零额外开销**下即可实现毫秒级高亮检索，性价比远超向量检索。
3. **插件化 VectorStore 适配器模式（可扩展但不强绑）**：
   - 后端抽象标准 `VectorStore` 驱动接口。
   - 默认启用 `memory` / `sqlite` 纯 Go 基础驱动（零 CGO，基于余弦相似度）。
   - 环境变量可选外接企业已有的 `qdrant` / `pgvector` / `milvus`（基于 HTTP REST 客户端通信，无 CGO 依赖），按需开启。

---

## 3. 系统架构与数据模型 (System Architecture & Models)

```
+-----------------------------------------------------------------------------------------+
|                                    前端展现与交互层                                     |
|  [ 会话抽屉侧边栏 ]      [ 顶部模型/预设控制栏 ]      [ 消息流渲染区 (OpenUI / Markdown) ]  |
|  - 今天/昨天/7天前       - 模型切换 / 角色预设        - 编辑/重试/中途打断/复制/Token    |
|  - 置顶/重命名/删除      - 全局全文检索 (Ctrl+K)      - 联网搜索引用角标 (Citations)      |
+-----------------------------------------------------------------------------------------+
                                          | 双写镜像与离线缓存 (Hybrid Sync)
                                          v
+-----------------------------------------------------------------------------------------+
|                            前端存储：IndexedDB (Local-First)                            |
|                            - MiniSearch 纯前端内存倒排索引                              |
+-----------------------------------------------------------------------------------------+
                                          | RESTful 增量同步
                                          v
+-----------------------------------------------------------------------------------------+
|                              后端服务层 (/admin/api/v1/chat/*)                          |
|  - 会话 CRUD 调度        - 批量导入导出               - SQLite FTS5 全文搜索             |
+-----------------------------------------------------------------------------------------+
                                          |
                                          +-----------------------------------------------+
                                          v                                               v
              +---------------------------------------+       +---------------------------+
              | 核心持久化存储 (GORM 纯 Go 驱动)      |       | 可选插件: VectorStore     |
              | - conversations 表                    |       | - 默认: memory / sqlite   |
              | - chat_message_records 表             |       | - 可选外接: Qdrant REST   |
              | - chat_presets 表                     |       | - 可选外接: PGVector      |
              +---------------------------------------+       +---------------------------+
```

### 3.1 实体模型定义

```go
// Conversation 会话主表
type Conversation struct {
	ID            string    `gorm:"primaryKey;size:64" json:"id"`
	Title         string    `gorm:"size:255;index" json:"title"`
	Model         string    `gorm:"size:64" json:"model"`
	SystemPrompt  string    `gorm:"type:text" json:"system_prompt,omitempty"`
	PresetID      string    `gorm:"size:64;index" json:"preset_id,omitempty"`
	HeadMessageID string    `gorm:"size:64" json:"head_message_id,omitempty"`
	CustomJSON    string    `gorm:"type:text" json:"custom_json,omitempty"`
	IsPinned      bool      `gorm:"default:false;index" json:"is_pinned"`
	IsArchived    bool      `gorm:"default:false;index" json:"is_archived"`
	Tags          string    `gorm:"size:255" json:"tags,omitempty"`
	ClientIP      string    `gorm:"size:64" json:"client_ip,omitempty"`
	MessageCount  int       `gorm:"default:0" json:"message_count"`
	CreatedAt     time.Time `gorm:"index" json:"created_at"`
	UpdatedAt     time.Time `gorm:"index" json:"updated_at"`
}

// ChatMessageRecord 消息明细表（支持基于 ParentID 的分支树与多模态 Parts）
type ChatMessageRecord struct {
	ID              string    `gorm:"primaryKey;size:64" json:"id"`
	ConversationID  string    `gorm:"size:64;index;not null" json:"conversation_id"`
	ParentID        string    `gorm:"size:64;index" json:"parent_id,omitempty"`
	Role            string    `gorm:"size:32" json:"role"` // "user" | "assistant" | "system"
	Content         string    `gorm:"type:text" json:"content"`
	PartsJSON       string    `gorm:"type:text" json:"parts_json,omitempty"`
	AttachmentsJSON string    `gorm:"type:text" json:"attachments_json,omitempty"`
	MetadataJSON    string    `gorm:"type:text" json:"metadata_json,omitempty"`
	StatusJSON      string    `gorm:"type:text" json:"status_json,omitempty"`
	Model           string    `gorm:"size:64" json:"model,omitempty"`
	OpenUIMode      bool      `gorm:"default:false" json:"openui_mode"`
	Skill           string    `gorm:"size:32" json:"skill,omitempty"`
	TokensPrompt    int       `gorm:"default:0" json:"tokens_prompt,omitempty"`
	TokensComp      int       `gorm:"default:0" json:"tokens_comp,omitempty"`
	LatencyMs       int64     `gorm:"default:0" json:"latency_ms,omitempty"`
	Citations       string    `gorm:"type:text" json:"citations,omitempty"` // 存放引用来源 JSON
	CreatedAt       time.Time `gorm:"index" json:"created_at"`
}

// ChatPreset 角色与系统提示词预设表
type ChatPreset struct {
	ID           string    `gorm:"primaryKey;size:64" json:"id"`
	Name         string    `gorm:"size:128;not null" json:"name"`
	Description  string    `gorm:"size:255" json:"description"`
	Icon         string    `gorm:"size:64" json:"icon"`
	SystemPrompt string    `gorm:"type:text;not null" json:"system_prompt"`
	DefaultModel string    `gorm:"size:64" json:"default_model"`
	IsBuiltin    bool      `gorm:"default:false" json:"is_builtin"`
	SortOrder    int       `gorm:"default:0" json:"sort_order"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}
```

---

## 4. 后端 API 规范与端点契约

所有 API 归属于 `/admin/api/v1/chat/*`，由 `ADMIN_TOKEN` 鉴权保护：

1. **`GET /admin/api/v1/chat/conversations`**
   - 查询参数：`page` (默认 1), `limit` (默认 30), `q` (标题检索), `archived` (布尔值，默认 false)。
   - 返回格式：`{ "conversations": [...], "total": 120, "page": 1, "limit": 30 }`。
   - 排序规则：`is_pinned DESC, updated_at DESC`。

2. **`POST /admin/api/v1/chat/conversations`**
   - 载荷参数：`{ "title"?: string, "model"?: string, "system_prompt"?: string, "preset_id"?: string }`。
   - 行为：生成 UUID，初始化会话元数据，返回创建成功的 `Conversation` 对象。

3. **`GET /admin/api/v1/chat/conversations/:id`**
   - 返回指定会话元数据及全量消息列表：`{ "conversation": {...}, "messages": [...] }`。

4. **`PATCH /admin/api/v1/chat/conversations/:id`**
   - 支持动态更新标题、切换模型、修改预设、修改置顶状态（`is_pinned`）或归档状态（`is_archived`）。

5. **`DELETE /admin/api/v1/chat/conversations/:id`**
   - 级联物理删除会话及关联的所有 `ChatMessageRecord`。

6. **`POST /admin/api/v1/chat/conversations/:id/messages`** 与 **`POST /admin/api/v1/chat/conversations/:id/messages/append`**
   - 全量覆盖或单节点幂等增量写入（Upsert），支持 `parentId`、`partsJson`、`attachmentsJson`、`metadataJson`、`statusJson` 与 `move_head` 同步更新 `Conversation.HeadMessageID`、`MessageCount` 与 `UpdatedAt`。

7. **`GET /admin/api/v1/chat/search`**
   - 查询参数：`q=关键词`。
   - 行为：基于 SQLite FTS5 或 LIKE 索引跨全量历史消息检索，返回命中的会话摘要及关键词高亮匹配片段（Snippets）。

8. **`GET /admin/api/v1/chat/presets` & `POST /admin/api/v1/chat/presets`**
   - 角色预设的列表拉取与自定义预设保存。

9. **`POST /admin/api/v1/chat/conversations/export` & `import`**
   - 导出为标准 Markdown（含时间戳、角色与对话文本）或 JSON 归档文件；支持一键导入恢复。

---

## 5. 前端交互与组件增强规范

### 5.1 会话抽屉侧栏 (Conversation Drawer)
- **多维度时间分组**：
  - 置顶会话（Pinned，常驻置顶区带 📌 徽章）
  - 今天（Today）
  - 昨天（Yesterday）
  - 过去 7 天（Previous 7 Days）
  - 更早历史（Older）
- **会话快捷菜单**：
  - 双击标题或点击编辑图标原地重命名
  - 快捷切换置顶/取消置顶
  - 单条删除与清空会话

### 5.2 消息流高频交互体系
- **上一轮提问编辑（Edit & Retry）**：
  - 鼠标悬浮在用户气泡时浮现「编辑」按钮。
  - 点击后提问文本直接回填至输入框，用户修改后重新发送，系统自动截断该轮以后的历史并启动流式生成。
- **重新生成（Regenerate）与模型热切**：
  - 助手消息底部提供「重新生成」与下拉「使用其他模型重新生成」按钮。
- **流式即时中断（Stop Generating）**：
  - 流式 SSE 传输中，输入框右侧发送按钮动态变更为红色停止方块。
  - 点击即时触发 `AbortController.abort()`，前端保留已生成的文字并保存至当前快照。
- **消息元数据与指标 Badges**：
  - 助手回答底部展示小号灰色文本：`850ms · 320 tokens · model: gpt-4o`。
  - 联网搜索时展示 `🔍 引用了 3 个网页来源` 折叠面板，展开可点击查看标题与外部链接。
- **平台诊断 Copilot 与 OpenUI 无缝嵌入**：
  - 保留 `/diagnose`、`/fix` 快捷命令补全。
  - 会话中生成的 OpenUI DSL 组件保持交互能力与自愈按钮。

### 5.3 离线优先双写同步 (Hybrid Sync)
- 前端通过 IndexedDB（`ai_web_free_studio_db`）本地维护 `conversations` 与 `chat_messages`。
- 用户操作（新建会话、输入消息、重命名）优先在本地 IndexedDB 生效并立即触发 React 状态重渲染（0 毫秒卡顿）。
- 后台通过微任务异步向 `/admin/api/v1/chat/*` 增量推送变更；离线或网络故障时打上本地脏标记，恢复后自动合并同步。

---

## 6. 验证与约束符合性 (Verification & Constraints)

1. **严格零 CGO**：全套方案基于纯 Go GORM + 纯 Go SQLite（`glebarez/sqlite`），无任何外部动态链接依赖。
2. **前后端构建一致性**：
   - 前端代码修改后执行：`cd web && npm ci && npx tsc --noEmit && npm run build`。
   - Go 后端验证：`go test ./...`。
   - 静态构建验证：`CGO_ENABLED=0 go build -o ai-web-free .`。

## 7. 主 Chat 选模与消息状态（Chat 2.0 第一期）

主对话工作台通过 `ChatWorkspace` 读取会话的 `model`、`preset_id` 和 `custom_json`。本次「换模型」优先于会话设置，会话优先于 Agent 预设的 `default_model`，最后读取已有的浏览器默认值。没有任何设置时使用 `auto`。旧会话的非空模型继续生效。新会话在没有显式选择时记录 `inheritModel`，防止把继承值固化成会话设置。切换模型不订阅、替换或清空输入草稿。

- 选择具体模型会固定本次或会话的模型，跳过语义分类。显式技能命令及图像、语音工作台保留各自入口。
- 自动模式保留已有意图判断。只把可用且符合附件要求的对话模型交给分类器。上游的 `auto` 代表 ChatGPT 自适应，工作台的「智能路由」还负责语义判断。初次选择完成后不再跨模型重试。
- 主对话只在当前组件中保存 `GET /v1/models?chat_catalog=1` 的结果，授权变化即清空并取消旧请求。重新聚焦和页面可见时定期刷新。第二阶段选择器可复用 `ChatCatalogItem`、`eligibleChatModels`、`chatModelLabel` 和 `resolveSelection`，无需再按名称推断渠道或冷却。
- 消息元数据保留 `requestId` 和选中模型。收到 `[DONE]` 可立即结束读取，旧服务的有效 `finish_reason` 允许随后出现 usage 和正常 EOF。部分输出后的错误、无终态断流和取消均保留已收到的文本并标记未完成。离线诊断只能作为失败后的补充说明。

## 8. 主 Chat 模型选择与管理（Chat 2.0 第二期）

- 顶栏打开模型选择器，桌面锚定按钮，窄屏使用底部弹层。打开时聚焦搜索，方向键移动到可选项，Enter 选择，Escape 关闭并归还焦点。推荐页依次显示智能路由、收藏、最近成功使用和其他模型。同一渠道与 ID 只展示一次。搜索覆盖 ID、目录名称、个人显示名、别名标记和渠道，不展开服务端隐藏的别名目标。
- 选择范围分为「仅下一条」和「本会话」。临时选择只留在当前页面，按会话与 Agent 隔离，切换 Agent 或授权时清除。请求成功后只消费该请求捕获的临时选择。失败、取消和旧请求回调不消费新选择。重试沿用该条回复的执行请求，换模型重试不改写会话或下一条。消息保留响应报告的模型和目录渠道，响应缺少型号时保留实际发送的 ID，不推断上游自适应的内部型号。
- 会话固化原始 `model` 和 `custom_json.modelProvider`。无渠道的 `auto` 沿用系统路由，目录中的供应商 `auto` 使用固定模式。恢复 Agent 默认清除会话覆盖及临时值。新建自定义 Agent 的供应商自动模式和所需能力暂随浏览器偏好保存。能力约束只筛选模型，不创建工具或授予权限。
- 目录行复用现有品牌标识和可用性原因。未知权限可手动使用，自动对话候选只包含明确可用、未隐藏且未排除的合格项。没有候选时保留输入并提示修正，禁止退回任意对话模型。图片与二进制文件使用图像能力约束，内联文本附件按文本处理。显式技能命令和已有图像、语音入口仍独立执行。当前协议只按模型 ID 路由，若目录出现同 ID 多渠道，只能展示和管理，需使用独立别名后才能指定。
- 管理页允许收藏、单项及整渠道显隐、排序、显示名、默认值、自定义 ID、自动对话候选及当前自定义 Agent 图像和工具需求设置。手动校验只重新读取现有对话目录，不附带消息、附件或提示词，不发起上游推理。旧版目录与自定义项在无法验证权限时显示未知。
- 个人偏好使用当前浏览器源下的 `chat.models.v2.*`，键取部署路径、管理授权与网关授权（含团队工作空间后缀）的 SHA-256 摘要。只有首次使用默认网关授权的空间迁移旧全局默认和自定义模型。未提供身份的同源访客共享同一匿名空间。浏览器禁用存储或缺少 Web Crypto 时退化为内存并提示。会话仍遵循现有服务端权限，不把个人收藏、显示名或授权写入会话。

## 9. 主 Chat 布局与会话操作（Chat 2.0 第三期）

本节描述主对话已交付的交互，取代前文的顶栏选模布局。保留全局品牌、导航、主题和命令面板。其他工作台继续使用自己的对话组件。

- **主题**。新对话和发送按钮随全局 `--brand-primary`、`--brand-fg` 切换。侧栏、消息气泡、模型选择器与输入框沿用全局明暗主题，成功、告警、停止生成等状态保留语义色。
- **目录授权**。对齐图像/视频/语音工坊的管理台直连模式（PR #24）：未填写自定义网关 API Key 时，主对话目录、流式对话与二进制文件上传默认走 `/admin/api/v1/chat/{models,completions,files}`（遵循 `ADMIN_TOKEN` 校验并通过 `stripAdminAuthorizationHeader` 剥离管理台 Bearer 头后直接消费实时账号池）；在“对话详情”显式填写网关 API Key（`sk-gw-*` 等）后切走 `/v1/{models?chat_catalog=1,chat/completions,files}` 按对应分组授权校验。目录返回 401/403 时区分管理台未解锁与网关密钥未通过验证，清除失效目录、隐藏未授权的静态媒体占位行并暂停自动刷新，避免在选择器内重复渲染同一条错误文案，用户可手动重试或通过「配置授权」直达详情的网关 API Key 输入框。密钥仅在当前页面内存中使用。其他请求异常保留重试入口，不回显原始响应。
- **阅读与操作**。消息区与输入框共享最大 820px 宽度，正文约 15.5px、行高 1.75。旧消息展示对应响应的模型和渠道。用户与助手消息都能切换分支，编辑和重试沿用原有会话树。只在内容包含 OpenUI DSL 时显示源码入口。历史加载失败时显示重新加载，避免将空白误认为没有历史。
- **会话组织**。桌面侧栏可折叠，宽度不超过 960px 时改用抽屉。列表按原接口分别分页读取普通和归档会话，每页各至多 100 条。标题、置顶、归档与恢复沿用服务端操作，新建仍由首条提问生成标题。时间分组按本地日历计算，当前页面发起的新一轮对话立即更新排序。置顶区保留项目内会话的入口。菜单可以改名、移动、导出 Markdown、归档或删除，删除需确认。支持导入 JSON。
- **个人偏好**。复用第 8 节工作空间键，在 `organization` 中保存侧栏折叠状态、收藏的会话 ID、项目文件夹及其会话 ID 和最近选择的四个 Agent ID。文件夹可改名、拖拽排序或通过菜单上下移动。拖放会话到文件夹或选择「移至」均可分组，移除文件夹保留会话。这些偏好只在当前浏览器生效。服务端历史仍使用原有管理授权边界。切换管理身份或网关授权时重建对话运行时，网关授权需显式应用，切换前提示临时草稿会关闭。
- **检索与输入**。`Ctrl/Cmd+K` 保留给应用。主 Chat 可见且无弹窗时，`Ctrl/Cmd+Shift+F` 打开全文检索。标题和历史消息通过已有接口查询，输入停止 240ms 后发起，忽略过期结果。方向键、Enter 和 Escape 支持选择与关闭，输入法组合时不触发提交。草稿和附件由当前会话运行时托管，刷新页面不持久化未发送内容。普通输入仅检查光标附近的命令片段。OpenUI 分支卡片通过消息索引读取下一条消息。
- **引用与命令**。保留所有原有斜杠技能。输入 `@` 或点加号可选择本地文件、资产、历史片段或 Agent。历史引用仅包含用户选中的可见片段和标题，Agent 引用只发送名称及简介，切换 Agent 需使用独立选择器。引用可在发送前移除。资产库的对话系统提示与重绘参考图只绑定到对应会话，Agent 自带系统提示时优先使用。带图对话使用真实图片附件，参与图像能力校验。
- **模型与详情**。在输入框底部切换 Agent 和模型，复用第二期选择器、管理页、临时覆盖与恢复规则。显式区分智能路由和供应商 auto。详情面板提供 OpenUI 偏好与可选网关授权，工具能力仅按目录标记展示。没有独立协议参数的联网、思考等操作不提供开关。有真实值时分别展示上次请求的 `usage.prompt_tokens` 与固定模型的 `capabilities.context_tokens`，不按字数估算占用或剩余量。
- 本期未修改后端与数据库契约。历史消息虚拟化、复杂 Agent 编辑与试运行、路由评分、工作流联动留待后续阶段。

## 10. 主 Chat 长会话与流式渲染（Chat 2.0 第四期）

- 主对话保留 assistant-ui 的完整分支树、编辑器、附件和模型上下文。超过 40 条的分支按可视区及上下各 640px 挂载，消息行按会话和持久 ID 标识。正在生成的消息、焦点、选区、编辑器、灯箱、已交互卡片和工具查询等需要保持状态的行可以超出窗口。普通滚动不主动请求更多历史。
- 消息区域只有一套跟随逻辑。初次进入显示底部。上翻后以顶部消息 ID 和像素偏移为锚点，内容重排、上方插入或高度变化时恢复位置。回到底部继续跟随。当前工作空间至多保留 24 个会话的阅读位置，切换身份或刷新页面时释放。视口与已挂载消息的高度由 ResizeObserver 跟踪。
- 应用搜索定位命中消息。必要时进入对应分支，运行中禁止自动跨分支。浏览器原生查找需要 DOM，页面收到 Ctrl/Cmd+F 时展开当前分支，保留浏览器默认行为。使用浏览器菜单、跨段选择或读屏时也可在对话详情手动展开，顶栏可恢复按需显示。没有 ResizeObserver 时使用全量布局。
- 正文按已闭合的 Markdown 和 OpenUI 片段复用，围栏、列表与跨行结构保守处理。只合并用于渲染的流式快照。首包与结束不等待下一批，出错、取消和无结束标记的 EOF 保留已收到的正文与未完成状态。工具和输入仍受原有分支状态约束。
- 服务端会话详情按时间与 ID 返回整棵树，发送时客户端构建当前分支的完整请求。直接按时间分页会切断父子关系并遗漏模型上下文。本期不改服务端存储、权限或协议。若后续引入分页，应同时提供完整分支上下文与跨页分支定位能力，并兼容旧版全量接口。

复测方式和已知限制见 [长会话浏览器对照](../../../docs/chat-history-performance.md)。

## 11. 主 Chat 智能路由（Chat 2.0 第五期）

本节更新第 7 节的意图判断与自动恢复规则。保留本次、会话、Agent、全局的优先级。供应商 auto 和固定选择均跳过智能选模。斜杠指令、用户点名的候选和明确的媒体生成意图保留原有专用入口。常规文本使用本地规则识别任务，去掉每轮对话前额外的模型分类请求。需要根据上文提取图像或朗读内容时仍可能调用获准的对话候选。

### 选模策略

只对第 8 节筛选后的对话候选排序，未知授权、能力不符、隐藏、排除、渠道歧义及不可用项不会被评分补回。长文优先考虑目录声明的较大上下文，实际预算仍由服务端校验。模型选择器内可设置当前工作空间的浏览器偏好，按原有命名空间保存。

- 均衡优先沿用当前分支中同类问题上次成功的模型，编程与创作可参考用户的质量首选。
- 极速在至少两个候选各有两次同类成功记录后比较首字均值。所有策略在三次同类尝试后考虑完成率。记录按当前工作空间、会话与 Agent 隔离，只采信本页在当前分支实际发送的请求。最多保留 128 条记录，取当前分支最近 24 条，刷新页面后释放。
- 质量优先和额度优先使用用户各自指定的首选。目录没有实时额度或质量评分，首选未设置或不合格时使用可用候选顺序及已有的分支记录。

### 恢复与显示

仅允许自动纯文本对话在同一渠道切换。浏览器最多选择三个不同候选，含初次请求。首字前共用 120 秒，包含退避时间。已有输出时取消该计时，不影响正常长回复。每次切换前重新检查身份、会话、Agent 与实时目录中的候选资格。服务端须满足[恢复许可条件](../gateway/pool-resilience-and-ops.md)。除明确的模型级冷却外，普通 429 不触发自动换模。用户取消、工具、附件、固定选择、浏览器本地超时、已开始的流均不自动重放。错误和停止保留收到的内容。用户手动重试仍沿用该条回复最后实际请求的模型。

路由详情随回复保存，按需展开来源、任务、策略、依据、请求型号、诊断 ID、首字与总耗时、状态和响应报告的型号。未提供型号时明确显示缺失，不推断供应商内部型号。详情不保存消息正文、附件、账户、授权、原始错误或内部日志。

在 `web` 目录构建后使用 `node scripts/chatRouting.bench.mjs` 复测本地选模和合成故障。用 `python3 scripts/chatRouting.browser.py` 回归桌面、手机视口与双主题，可指定 `CHROME_PATH` 和 `--shots`。测试使用拦截请求和合成模型。

## 12. 自定义 Agent 与独立试运行

本节更新第 8 节的角色偏好。输入框的 Agent 选择器支持按名称、简介及模型搜索，角色分为自定义与内置两组。点击「新建或管理 Agent」进入工作台。桌面并排显示配置和试运行，窄屏可来回切换并保留草稿。

- **创建与编辑**。可从空白、内置模板、文案编辑、视觉策划、会议助理、已有副本或导入文件开始。内置角色只允许保存副本。AI 辅助只发送用户填写的任务描述和固定生成说明，须手动采用结果。选择「保存」不会切换角色。编辑当前角色从下一次发送生效。选择「保存并使用」沿用已有会话模型覆盖。
- **选模**。支持跟随全局、智能路由和指定渠道的固定模型，供应商 auto 保留固定语义。已升级的角色要求授权目录明确可用，且满足图像、工具要求。能力选项只约束选模，不授予工具权限。网关仍按本次请求授权检查。切换版本后使用新的会话路由统计范围。
- **试运行**。先按当前授权重新获取目录，独立发送角色指令、角色参考资料与一个文本问题。可取消，最长 120 秒。不包含会话记录或附件，不执行快捷命令、工具或 OpenUI 操作，不写入正式会话，不消费下一条模型选择。AI 辅助和试运行均可能消耗上游额度。
- **资料与记忆**。可附加 8000 字以内的纯文本资料，管理端及保存的旧版本可见。对话记忆限定在当前分支，可选择全部、最近四个用户轮次（含本轮）或仅本次。主会话在检查历史附件、提取上下文与请求推理前应用范围，保留原始会话内容。试运行始终独立。
- **版本与持久化**。现有 `chat_presets` 表追加 `revision`（默认 1）、`settings` 与 `versions` 两个 JSON 文本列。旧行的配置为空，继续读取当前浏览器的渠道和能力偏好。首次在工作台保存后由服务端配置接管。原有管理端授权适用，角色并非浏览器私有数据。
- **接口**。`GET /admin/api/v1/chat/presets` 返回当前版本与配置，不返回历史。`POST` 新建时不传 ID，更新传原 ID 和当前版本号。配置包含 `provider`、`images`、`tools`、`memory`（`branch`、`recent`、`single`）与可选 `knowledge`。内置角色更新返回 403，角色已删除返回 404，版本冲突返回 409。旧客户端仍可维护未升级的角色。`GET /admin/api/v1/chat/presets/:id/versions` 按新到旧返回最近十个历史快照。恢复仅填充草稿，再次保存后生成新版本。删除同时移除该角色的历史。
- **导入导出**。`chat-agent/v1` JSON 可携带名称、简介、指令、模型和配置，导出时由用户选择是否带参考资料。导入也支持旧预设对象，最大 512 KB，只读取这些可编辑字段，不继承 ID、授权、历史和内置标记。导入后需确认保存。

在 `web` 下执行 `npm test`，构建后使用 `python3 scripts/chatAgents.browser.py` 验证桌面和手机视口双主题的创建、恢复、试运行与导出。可传入 `--shots` 保存截图，测试拦截全部网络请求。

## 13. 回答对比、上下文与工坊联动

### 对比和分支

在有正文的用户消息下选「对比回答」，选择两个不同的固定模型。默认按收藏、最近和其余候选排序，超过八个候选可按模型或供应商搜索。隐藏、不可用、渠道冲突、能力不符、授权未知和 auto 均不参与。开始时重新读取当前授权目录，两边都可用后并行请求，每边一次，可能消耗两份额度。仅发送面板展示的问题正文，忽略消息附件、会话历史、Agent 指令、工具、OpenUI 和快捷命令。保持正式会话的选模和草稿。

两路独立展示实际返回的型号、进度和纯文本。关闭窗口、切换会话或超过 120 秒会中止未完成的请求。单侧失败不覆盖另一侧。只有完整回答可采用。采用时使用 assistant-ui 的 `parentId` 和 `startRun: false` 将回答写成原问题下的另一条分支，仅写一次，保留原分支。普通重试仍按正式会话的规则请求，可能带入历史。

### 上下文

顶栏「管理上下文」提供搜索、分页、固定、排除、轮次窗口和可编辑的本地摘要。面板按每页 24 条展示，避免为长会话重新挂载全量消息。选择「应用上下文」后仅在本页当前会话生效。刷新或切换授权清空设置。此处的操作不删除、不改写服务端消息，历史导出、全文搜索和原有分支结构保持不变。

1. 先取当前分支，再应用 Agent 记忆上限。窗口可保留全部或最近 2、4、8、16 个历史轮次。固定只越过窗口，排除移除该消息及其附件。正在提问或重试的问题始终保留。
2. 摘要候选为 Agent 允许的未标记纯文本历史，包含窗口外消息，跳过附件、工具、系统和未完成消息。浏览器从开头两条、末尾十条各取最多 140 个字符，用户检查编辑后再以用户身份的摘要替代全部候选原文。面板明确显示替代条数，不额外请求模型。
3. 任一来源离开当前分支或超出 Agent 记忆时暂停摘要，按当前窗口处理可见历史。重新标记来源会清除旧摘要。预检、重试换模、历史附件能力判断、上下文提取和正式请求共用相同筛选逻辑。

### 模板和创作工坊

输入框的「添加引用 → 提示词模板」提供会议纪要、方案评估、视觉概念和分镜脚本，也可载入资产库的提示词与默认变量。支持最多 12 个不同的方括号字段，未填写的字段保留。仅追加到草稿，不自动发送或更换 Agent。已有的「资产库」入口仍可引用图片、角色、场景和资料。

从助手消息选择「送到工坊」可编辑文本，并通过现有资产桥接交给图像、视频或语音工坊的输入框。临时草稿没有资产 ID，不创建收藏或计入资产使用次数。短剧使用既有剧本导入事件与画布待导入队列。跳转时不自动提交媒体生成任务。

在 `web` 运行 `npm test`，构建后运行 `python3 scripts/chatWorkbench.browser.py`。支持 `--dist` 和 `--shots`。脚本使用合成数据验证桌面与手机视口、明暗主题、授权目录下的选模、部分失败、分支父节点、实际请求上下文、模板填充和工坊草稿交接。
