# 赛道 1 · 生产级号池运维与高可用闭环规范

## 1. 设计目标与约束

- **零 CGO / 纯静态二进制约束**：全部存储、审计、定时调度、浏览器重登均在纯 Go + `chromedp` 体系下实现，不引入 CGO 或外部数据库服务，确保 `CGO_ENABLED=0`（`Dockerfile` 多阶段 `distroless/static-debian12:nonroot`）无缝构建。
- **粘性防风控优先**：单账号维持独立 TLS 指纹（`bogdanfinn/tls-client`）与固定代理绑定，仅当代理节点不可达或号池异常时触发容灾切换。
- **禁止代理故障时静默直连**：只有存在健康替代节点时才迁移绑定；全部节点不可用时保留原绑定并让上游请求失败，等待管理员恢复或更换代理。

---

## 2. 核心子系统设计

### Grok 生图额度推送

- 额度探测使用 `POST /rest/media/imagine/quota_info` 和 JSON `{}`。读取首个非 null 生图产品，优先级 `imagePro` → `image_pro` → `image`。`nextAvailableAt` 优先；仅有 `windowSizeSeconds` 时，用观察时间估算重置并在账号快照、SSE 和界面标为估算。可用且没有计数时，剩余次数为未知，不标为耗尽。

- 管理端通过 GET /admin/api/v1/providers/grok/pool/image-quota/events 接收 SSE。首次连接和断线重连都会收到全量额度快照，额度变更时由服务端发送更新。
- 探测失败不代表无额度，不覆盖上次确认的额度或冷却。账号快照与 SSE 使用 `image_quota_probe_failed` 和 `image_quota_reason` 标记失败；管理台同时汇总刷新失败原因。诊断只发布固定分类及 HTTP 状态，不透传上游正文、凭据或代理地址；没有明确凭据错误的 HTTP 401/403 不判定为凭据失效。
- 服务端启动后探测额度，每分钟检查到期账号，常规探测间隔为 30 分钟。手动探测和生图请求识别到的额度限制也触发推送。额度冷却与已有账号状态共同参与 Grok 生图调度。

### 2.1 分级冷却与全链路 Failover 状态机
- **账号冷却字段**（`internal/accounts/account.go`）：
  - `CooldownUntil`：全能力 429 冷却截至时间；当状态为 `StatusRateLimited` 且到期后，后台巡检自动恢复为 `StatusActive`。
  - `ImageCooldownUntil`：仅针对生图/编辑/变体配额触发限流时的局部冷却期（不阻塞该账号继续服务纯文本对话）。
- **请求级自动切换（`internal/handler/`）与 5 类根因分类**：
  - 在 `/v1/chat/completions`、`/v1/images/generations`、`/v1/images/edits`、`/v1/images/variations`、`/v1/audio/*` **尚未向下游写出响应首包前**，及管理端测活/卡密自动续期失败处理中，按 `chatgpt.ClassifyAccountErrorReason` 执行精确状态迁移：
    1. **永久封禁/停用**（命中 `account_deactivated` / `account_suspended` / `permanently banned`，优先于 HTTP 401/403 判定）：调用 `MarkBanned` 将账号置为 `StatusBanned`、记录 `/internal/account-banned` 审计事件并**禁止入队** `KamiRenewWorker` 避免无效重登；
    2. **上游 `403` / Cloudflare / Sentinel / Turnstile WAF 拦截**：调用 `RecordProxyBlock`（仅施加短冷却，**保留令牌有效状态不置 `StatusExpired`**）并上报 `ProxyPool.ReportFailure` 计入连续失败计数，熔断后自动迁移绑定代理并重试；
    3. **上游 `401 Unauthorized`（非封禁）**：标记账号 `StatusExpired` 并入卡密自动续期队列（若具备卡密凭据），切换下一可用账号重试；
    4. **上游 `429` 或生图频次受限**：调用 `ReportRateLimit` 进入全能力或生图局部冷却，切换下一可用账号重试；
    5. **代理传输错误（非业务 HTTP 错误）**：上报代理故障并在断路器跳闸时重绑健康代理后重试。
  - 最多尝试 **3 个账号**（可避开临时外部 Token），完整 Failover 轨迹写入审计日志。

### 2.2 卡密账号后台串行自动续期 Worker
- **调度逻辑**：
  - 定期健康检查与 `401` 失效反馈共同触发：识别包含 `Email + Password + TOTPSecret` 且无 `RefreshToken`/`SessionToken` 的卡密账号，当 `StatusExpired` 或距离 `ExpiresAt < 24h`（主动提前续期）且冷却时间到期时入队。
  - 单消费者串行执行（同时最多启动 **1 个** 无头 `chromedp` 实例），避免多浏览器并发触发内存峰值与集中风控。
  - 连续失败采用指数退避（`5m → 30m → 2h`）；成功提取 Token 后同步更新 JWT 元数据、`StatusActive` 并原子回写 `access_tokens.txt`。
- **可观测接口与账号级运行时状态回现**：
  - `KamiRenewWorker.Stats()` 聚合进 `GET /admin/api/v1/overview` 与 `GET /admin/api/v1/providers/:provider/accounts` 的 `kami_worker` 字段（包含 `running_account_id`、`running_phase`、`running_phase_label`、`running_started_at`、`queued_account_ids`）。
  - `Account` / `AccountSnapshot` 维护纯内存线程安全运行时动作状态（`active_action`、`action_phase`、`action_phase_label`、`action_queue_pos`、`action_task_id`、`action_started_at`）及最近一次完成摘要（`last_action`、`last_action_ok`、`last_action_summary`、`last_action_at`），页面刷新（`F5`）与路由切换时自动恢复。

### 2.3 代理池节点健康矩阵与自动漂移
- **状态追踪**（`internal/proxy/pool.go`）：
  - 记录每个节点 `LatencyMs`、`Status`（`active` / `cooling`）、`ConsecutiveErrors`、`TotalFailures`、`LastChecked`、`LastError`、`CooldownUntil`。
  - 连续传输失败达到 `3` 次时将节点置为 `cooling`（默认 `5m`），并自动将绑定该节点的账号迁移到健康代理后重建 `Account.Client`。
- **管理端 API**：
  - `GET /admin/api/v1/proxies`：返回节点健康快照（含每节点当前绑定账号数）。
  - `POST /admin/api/v1/proxies/probe`：并发探测代理列表连通性与延迟并返回结果。
  - `POST /admin/api/v1/proxies`：更新代理池（支持持久化 `proxies.txt`）并自动校准失效绑定账号。
  - `POST /admin/api/v1/providers/:provider/accounts/bulk-proxy`：将选中账号统一绑定到健康代理并原子重建各自的 TLS Client；代理池已有节点时禁止把批量激活目标设为直连。绑定在当前运行期生效，重启后按代理池重新初始化。
  - `POST /admin/api/v1/providers/:provider/accounts/kami-login` 与单账号 `POST /admin/api/v1/providers/:provider/accounts/:id/action`（`action: "login"`, 可选 `headless`）：均以单消费者串行队列异步运行；若已有重登任务正在运行，新触发的单账号或批量账号会自动去重并追加至当前任务等待队列（更新 `queued_account_ids` 与 `action_queue_pos`）。
  - **细粒度执行阶段实时回显**：`chromedp` 登录流程实时上报阶段（`queued` → `checking_proxy` → `launch_browser` → `open_login` → `enter_email` → `enter_password` → `enter_totp` / `waiting_challenge` → `wait_session_token`，多账号间隔为可中断 `cooldown_wait`），通过 `GET /admin/api/v1/overview`、`GET /admin/api/v1/providers/:provider/accounts` 内联 `login_task` 与 `GET .../accounts/kami-login/tasks/:taskID` 返回；登录成功时同步清理残留冷却与 `LastRenewError`。
  - `POST /admin/api/v1/providers/:provider/accounts/kami-login/cancel`：支持按 `account_id` 取消单个等待账号或设置 `cancel_all: true` 取消全部剩余排队账号（正在执行中的账号不可中止，其余队列立即释放并记录取消原因）。
  - `POST /admin/api/v1/providers/:provider/pool/probe-all?async=true` 与 `POST /admin/api/v1/providers/:provider/tasks/dismiss`：支持全池测活异步执行与 `probe_task` 进度回显，以及在重登/测活完成后保留可展开战报直到管理员手动关闭（`dismissed=true`）。
  - 启动浏览器前先探测代理；仅经健康代理登录，代理池无健康节点时逐账号失败并保留原绑定，禁止退化为直连。任务串行运行，多账号之间等待可取消 `10s` 间隔；成功 Token 立即回写，失败结果进入审计日志。任务状态保存在内存中，服务重启后任务历史清空。

### 2.4 零 CGO 请求审计环形缓冲与可选 JSONL 落盘
- **组件**：`internal/audit/` 提供线程安全定长 `RingBuffer`（默认保留最近 `1000` 条记录），记录网关请求（时间、Method/Path、Model、命中账号、代理节点、耗时 `ms`、HTTP 状态、`failover_trace`、错误信息）与关键号池运维事件。
- **可选文件持久化**：当配置环境变量 `AUDIT_LOG_FILE`（可选配套 `AUDIT_LOG_MAX_MB`，默认 `10`）时按体积自动轮转写入 JSONL；未配置时不写盘，完全兼容只读 `distroless` 容器。
- **管理端 API**：`GET /admin/api/v1/logs?filter=all|failover|error&path=...&limit=100`

### 2.5 号池导出闭环与可选 `ADMIN_TOKEN` 鉴权
- **导出 API**：`GET /admin/api/v1/providers/:provider/export?format=sub2api_json|access_tokens|kami&include_secrets=false`
  - `sub2api_json` 默认脱敏 `extra.password` 与 `extra.totp_secret`，仅当 `include_secrets=true` 时导出完整明文。
- **管理端鉴权**（`ADMIN_TOKEN`）：
  - 若环境变量 `ADMIN_TOKEN` 非空，`/admin/api/v1/*`（`/admin/api/v1/auth/status` 除外）需携带 `Authorization: Bearer <ADMIN_TOKEN>` 或 `X-Admin-Token` 请求头。
  - 未配置 `ADMIN_TOKEN` 时保持本地零门槛直入体验。

---

### 2.6 全平台根因诊断与一键自愈 API
- **诊断聚合接口**：`GET /admin/api/v1/diagnostics`
  - 实时汇总账号池快照、代理健康矩阵、卡密串行续期队列及最近审计记录，输出健康评分（`0-100`）、总严重度（`healthy` / `degraded` / `critical`）、5 大根因分类（`banned` / `waf_proxy_block` / `token_expired` / `rate_limit` / `proxy_breaker`）、异常账号脱敏清单、熔断代理节点，以及可直接用于前端无大模型离线诊断展示的 `markdown_report`。
- **修复与自愈执行接口**：`POST /admin/api/v1/diagnostics/repair`
  - 支持安全自愈动作：`smart_heal`（恢复冷却 + 停用封禁 + 探测并迁移受损代理 + 刷新/重排队过期账号 + 当 `active == 0` 时应急注入 3 个匿名 UUID）、`rebind_proxies`、`renew_expired`、`probe_all`、`topup_free_uuid`、`disable_banned`。
  - 支持破坏性清理动作：`delete_banned`（从号池移除封禁账号并回写持久化文件），必须显式携带 `confirm: true` 才允许执行（否则返回 `400 Bad Request`）。

### 2.7 热池 / 待命池（按供应商与账号类型的活跃阈值）

- **目标**：免费账号数量远超实际需求时，仅让 N 个账号处于工作状态，其余保持 `standby`（凭据保留，不参与 `Acquire`、不触发续期、不预建 TLS Client）。
- **状态**：新增 `standby`。`Acquire` / `NeedsProactiveRenew` 自动跳过；`disabled` / `banned` 不会被激活。
- **阈值**（`internal/config/pool_policy.go`，优先级 `POOL_<PROVIDER>_<TYPE>_<KEY>` > `POOL_<PROVIDER>_<KEY>` > `POOL_<KEY>`）：
  `ACTIVE_TARGET`（0=关闭，保持历史行为）、`MIN_HEALTHY`（默认 target/2）、`MAX_ACTIVE`、`ROTATE_INTERVAL`、`ROTATE_RATIO`（默认 0.2）、`ACTIVATE_BATCH`（默认 5）。
  例：`POOL_CHATGPT_FREE_ACTIVE_TARGET=15`、`POOL_CHATGPT_FREE_ROTATE_INTERVAL=24h`。
- **调谐 `Pool.Rebalance()`**（启动时一次，之后每分钟）：
  1. 轮换：到期后把最久在热池的 `ROTATE_RATIO` 比例降级为待命（首次仅建立时间基线）。
  2. 收缩：工作中账号（active/pending/限流/可续期过期）超过目标时，优先降级限流者，其次最久者。
  3. 补位：`max(target-working, min_healthy-healthy)`，受 `MAX_ACTIVE`、`ACTIVATE_BATCH` 限制；优先 Token 有效、最久未用的待命账号；Token 已过期且可续期者置为 `expired` 交由健康巡检。
- **粘性约束不变**：账号与代理/指纹绑定不因进出热池改变；待命仅影响是否参与调度。
- **运维**：`POST /admin/api/v1/providers/:provider/pool/rebalance` 立即调谐；账号动作 `standby` / `activate` 手动切换；管理台支持「待命」筛选与按钮。
- **范围**：当前仅 ChatGPT 号池接入（其余供应商自行管理账号）；`PoolPolicy` 与 `Rebalance` 按账号类型工作，后续供应商可复用。

## 网关 API Key 与账号分组（文本模型网关 Phase 1）

- **身份**：每个 Agent 一把 `sk-gw-*` Key，绑定 1 个主分组，可选降级分组（主组无可用账号时回退）。非 `sk-gw-` 令牌沿用旧的全局 `Authorization` / 透传逻辑。
- **分组**：账号多对多。`account_ids` 非空则仅这些账号；否则按 `account_types`（free/puid/noauth，默认 free）筛选。含模型白名单 `model_allowlist` 与别名 `model_aliases`。
- **模型**：`/v1/models` 返回分组内账号缓存模型 ∩ 白名单 ∪ 别名；缓存为空时回退实时抓取并同样过滤。请求模型不在白名单/别名内返回 403 `model_not_allowed`。
- **限额**：每 Key `rpm` 与 `max_concurrent`（0 = 不限），超限 429；统计 total/failed/last_used。无 Token 计费。
- **存储**：GORM 表 `gateway_groups` / `gateway_keys`；Key 存 SHA-256 哈希（鉴权）+ AES-GCM 密文（可复制，密钥取 `GATEWAY_KEY_SECRET` 或 `ADMIN_TOKEN`）。
- **Admin API**：`/admin/api/v1/gateway/groups[/:id]`、`/gateway/keys[/:id]`、`GET /gateway/keys/:id/secret`。
- **范围**：Phase 1 仅 `/v1/chat/completions`、`/v1/responses`、`/v1/models`；图像/音频/视频沿用旧鉴权。

## 主对话模型目录与诊断（Chat 2.0 第一期）

`GET /v1/models?chat_catalog=1` 沿用对话鉴权，返回带 `Cache-Control: private, no-store` 的列表。省略查询参数仍使用原 OpenAI 模型列表。目录只读取内存快照，不轮询账号，也不发起上游权限探测。每项包含 `id`、`display_name`、`provider`、可选的 `alias`、`capabilities`（`images`、`tools`、可选的 `context_tokens`）、`availability` 和 `reason`。

| 状态 | 决策依据与执行规则 |
| --- | --- |
| `available` | 当前范围有匹配且未冷却的候选，提交时仍须复核能力和授权 |
| `unknown` | 缺少型号缓存或透传权限未知。明确指定和旧客户端可提交，工作台自动选模排除 |
| `unavailable` | 没有可用账号、账号或型号冷却、渠道尚未接入等。拒绝请求并提供可操作原因 |

分组白名单和别名解析先于取号，空模型按 `auto` 校验。未获授权的条目不进入目录。型号缓存、会话状态和请求范围按账号与工作空间隔离。插件缺少分组授权映射时不借用全局账号。Grok 使用已有静态归属、动态目录、别名映射和型号冷却。Gemini 按实际支持的对话系列筛选。DashScope 的工作空间授权管理和内部 DAG 仍独立运行，主 Chat 将 `qwen-plus` 标记为 `unsupported_channel`，不依据管理接口 403 判断推理权限。

`POST /v1/chat/completions` 可带 `X-Chat-Source` 和 `X-Chat-Mode`（`auto` 或 `fixed`）。来源仅用于诊断，不授予权限。请求返回 `X-Request-ID`。管理员可在 `GET /admin/api/v1/logs?path=/v1/chat/completions` 按该 ID 查找记录。顶层 `model` 是期望值，`route` 包含选择来源、模式、选中值、实际发送的模型、渠道、可用性、按原因汇总的排除数、每次尝试的 HTTP 状态（0 表示无 HTTP 响应）、首字耗时和终态。上游自适应的实际发送值为 `auto`，无法据此推断其内部型号。未识别的模型标识使用 `[custom]`，不写正文、附件、密钥、账号、代理和原始异常。

`CHAT_CONTEXT_TOKENS` 为输入文本、工具提示和预留输出的总预算，默认 0 表示未声明窗口。预算不估算图片的视觉 token。`CHAT_FIRST_TOKEN_TIMEOUT` 默认 120 秒，0 关闭。超时返回 `first_token_timeout`。已写出 SSE 时用错误帧终止，禁止追加成功结束标记。取消不重试，已输出、带附件或工具的对话不重放。Grok 的 SSE 要求有效终止信号，兼容原生 NDJSON 在完整行之后正常关闭。协议缺少显式结束标志时无法区分正常 EOF 和恰好落在完整行边界的截断。

## 主对话恢复许可（Chat 2.0 第五期）

主对话发送 `X-Chat-Mode: auto` 和 `X-Chat-Recovery: single` 时由浏览器管理候选顺序。网关按每次实际请求重新检查目录、授权、模型、文件及上下文预算。单个候选的请求级尝试上限为 1，首字等待最多 40 秒。如已有更短的正值配置则沿用该值。每个候选有独立的请求 ID 与审计记录。固定模式和未发送新请求头的旧客户端沿用原有行为。该限制作用于模型尝试，协议准备工作和输出后的正常续写单独处理。

只在纯文本、无工具声明或历史工具执行记录、无文件和制品操作、未写响应且未收到首字的失败响应中允许新增 `error.retryable: true`。允许的情况为模型冷却、无可用候选、网关首字超时，以及已记录对应 HTTP 状态的 500、502、503 和 504 临时上游失败。读取到的 `Retry-After` 仅传递合法秒数或 HTTP 日期，格式异常时撤销恢复许可。普通限流、授权失败、上下文或能力冲突、用户取消、未确认 HTTP 状态的连接错误及流内错误均无恢复许可。旧版网关缺少该字段时客户端停止自动恢复。
