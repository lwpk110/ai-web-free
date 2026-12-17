# grok2api 源码调研：账号、额度与生图

调研日期 2026-12-13。参考 `chenyme/grok2api` 的 `main` 固定于 [83e5579c6b637245744b6f9ba9ed7639925c7111](https://github.com/chenyme/grok2api/tree/83e5579c6b637245744b6f9ba9ed7639925c7111)（合入 v3.2.0）；本仓库基线 `ea04d7eb267af5527dc9c4051d4f60909d236fba`。这是静态源码对照，不是 xAI 公布的协议契约；未发请求到生产 Grok，也没有 0/17 的逐账号原始记录。下文的参考路径以 `backend/internal/` 为前缀，另有说明的除外。

## 1. 项目与号池

- **结构和存储**：Go 后端的账号、路由及额度恢复制定在 `application/{account,gateway,quotarecovery}`，Web 适配器在 `infra/provider/web`，出口在 `infra/egress`，管理 HTTP 在 `transport/http/account`；前端是仓库根 `frontend/`。`app/application.go` 组装 SQLite/PostgreSQL 关系存储和 memory/Redis 运行态；`infra/persistence/relational/account_repository.go` 持久化账号。Redis 运行态承担并发、粘性、锁等，不是取代关系库的凭据列表。Web 适配器从 `EncryptedAccessToken` 解密使用凭据。
- **账号类型与套餐**：`domain/account/account.go` 定义 Web/Build/Console 三种 provider；Web 套餐另有 `auto/basic/super/heavy`。`infra/provider/web/catalog.go` 规定模型能力、最低套餐和额度模式，例如 Lite 为 Basic、`fast`。`quota.go:inferWebTierFromQuota` 中 `auto` 总数 7/20、50、150 或 `fast` 总数 30、140、400 分别判 Basic、Super、Heavy；函数认识 `heavy` 模式正总量，完整同步并不主动探测该模式。矛盾取低，未知保持 Auto、按 Basic 权限路由；周额度不区分 Super/Heavy。数值是代码启发式，不是上游保证。
- **状态分层**：`domain/account/account.go` 的管理启用、鉴权 `Active/ReauthRequired`、失败计数/`CooldownUntil`、模型/出口阻塞、额度窗口是不同维度。`QuotaRecoveryStatusActive/Exhausted/Probing` 是另一个可租约认领的恢复状态机，并非所有 Web 429 都把账号改为 Probing。`application/account/service.go:MarkReauthRequired` 与 `application/gateway/selector.go:markSuccess/markFailure` 分别处理鉴权退池和短期健康。
- **导入**：`infra/provider/web/import.go:ParseImportedCredentials` 读取 JSON `accounts`（`sso_token`/`token`、`tier`、可选 `cloudflare_cookies`）或逐行纯文本。`sanitizeSSOToken` 清理 token，去重源键由 hash 派生。`transport/http/account/handler.go:readAccountImportDocuments` 读上传文档；导入成功不表示凭据已经验证可用。
- **选号**：`application/gateway/selector.go:AcquireForKey/acquire` 按调用方范围、排除集合、能力、冷却与额度过滤，认领账号并发槽，并可复用仍有资格的粘性账号。`selector_plan.go:candidateScoreBetter` 优先模型支持、已知正额度、已知窗口，然后考虑套餐顺序、优先级、在途数等，最后用剩余量、最近选择时间和 ID 决胜；未知窗口可作为候选但排在已知可用之后，并非纯轮询。账号选路与网络出口故障分别记账。

## 2. 额度接口及刷新

主要证据：[Web quota.go](https://github.com/chenyme/grok2api/blob/83e5579c6b637245744b6f9ba9ed7639925c7111/backend/internal/infra/provider/web/quota.go)、同目录 `quota_test.go`。路径相对于 Web `BaseURL`；各请求共用会话 Cookie、出口 UA 和同源 Origin。JSON 请求还走下节的公共请求头和可选签名逻辑。

| 代码与用途 | HTTP 合同 | 解析 |
| --- | --- | --- |
| `SyncQuotaMode`，对话模式 | `POST /rest/rate-limits`，`application/json`，`{"modelName":"auto"}` 或目标模式（完整同步为 `auto`、`fast`），Referer 为根路径。 | 顶层 `windowSizeSeconds/remainingQueries/totalQueries`；总数必须正值，剩余负值钳为 0，窗口缺失或非正默认 7200 秒。重置为观察时间加窗口，是估算。 |
| `SyncQuotaGroup` / `decodeImagineQuotaSnapshot`，媒体 | `POST /rest/media/imagine/quota_info`，`application/json`，body `{}`，Referer `/imagine`。 | 顶层要求有 `image/imagePro/imageEdit/video/video720p`，各值可为 `null`；对象有 `available`，并按情况有 `remainingQueries/windowSizeSeconds/nextAvailableAt`。`image` 不建独立窗（Lite 用 fast/weekly），另外四个产品独立建窗。不可用映射为零；可用且有有效窗口长度却无计数表示不建独立窗口，不等于耗尽。显式 `nextAvailableAt` 优先，否则用观察时间加窗口长度估算。媒体组原子更新，坏结构不抹掉上次快照。 |
| `syncWeeklyCredits` / `parseWeeklyCreditsResponse`，同一 Web 账号的付费周池 | `POST /grok_api_v2.GrokBuildBilling/GetGrokCreditsConfig`，`application/grpc-web+proto`，5 字节空消息帧；根路径 Referer，设 `x-grpc-web`、`x-user-agent` 并删除 `x-xai-request-id`。 | gRPC-Web 数据帧和 trailer 状态，再用 protobuf 读周额度配置、重置、使用量及分项；坏帧或非零 gRPC 状态不当作额度为零。付费周池覆盖 chat 窗口但保留媒体独立窗口。 |

`SyncQuota` 顺序请求 auto、fast、Imagine；明确 401/封禁提前失败，Imagine 或适用的权威周池失败时不返回会覆盖全量数据的残缺快照。已确认的付费账号在 chat 模式暂不可用时可查自身周池；未知或 Basic 不因此提权。

`transport/http/account/handler.go` 的管理批量入口调 `SyncAllWebQuotasWithProgress`。`application/gateway/image.go` 成功结算会 `QueueQuotaRefresh`，业务 429 调 `ReconcileWebRateLimit`。`application/account/service.go:RunQuotaRefresh/runQuotaRefreshRecovery` 按账号和模式或组归并队列，用固定 worker；恢复 tick 500 ms、共享队列 poll 1 s、重试退避 1 s 起到 1 min，这些不是逐账号 HTTP 轮询频率。`application/quotarecovery/service.go:runDue/runOne` 消费到期恢复事件。独立生产配置有无额外定时全表探测未核实。

## 3. 请求头、代理和 Cloudflare

`infra/provider/web/headers.go:buildHeaders/applyAppHeaders` 构造 Cookie、租约 UA、Accept/语言/压缩、`x-xai-request-id`、同源 Origin/Referer、缓存与 `Sec-Fetch-*` 头，不伪造 Sentry/Client Hints。`infra/egress/manager.go:BuildSSOCookie` 从 token 生成 `sso`、`sso-rw`，按配置附加经过过滤的 Cloudflare cookie。JSON 额度路径调用 `web/statsig.go:applySignedStatsig`，是否实际加头取决于适配器条件，未核实上游是否强制依赖它。

`infra/egress/manager.go:AcquireCredential/FeedbackForScope` 负责账号上下文的出口租约、节点与健康反馈；`infra/egress/tlsclient.go:newBrowserClient/browserProfile/dialWebSocket` 使用 `bogdanfinn/tls-client`、`fhttp` 和租约代理拨号。源码还有独立的 clearance 会话管理和可选 FlareSolverr（`infra/egress/flaresolverr.go`）；部分 403 延迟到适配器读完响应后再归因。这里只记录职责，不提供挑战绕过或指纹配置流程，也不建议移植。

## 4. 生图协议：当前快照不是两套等价文生图接口

证据：[Web image.go](https://github.com/chenyme/grok2api/blob/83e5579c6b637245744b6f9ba9ed7639925c7111/backend/internal/infra/provider/web/image.go)、[Web gateway.go](https://github.com/chenyme/grok2api/blob/83e5579c6b637245744b6f9ba9ed7639925c7111/backend/internal/infra/provider/web/gateway.go)。下文的函数默认在 `infra/provider/web/`。

1. **Imagine WS 文生图**：`GenerateImage` 对非 Lite 调 `generateWSImage/generateWSImageAttempt`，`imagineURL` 取 `/ws/imagine/listen`，握手用 Origin、Cookie、租约 UA。先发送 `imagineResetMessage`，再发送 `conversation.item.create` 的 `input_text`，含 `requestId/text` 和 `properties`（`aspect_ratio/enable_pro/num_generations`，另有 side-by-side 等开关）。`resolveImageAspectRatio/resolveImagineModel` 决定比例和数量限制。`imagineCollector.Accept/Done/Images` 按请求 ID 和图 ID 关联，`percentage_complete < 100` 是预览，最终产物需完成、未 moderated 且有 URL 或 blob。
2. **Lite 文生图**：`generateLiteImageURL` 用 `Drawing: ` 前缀，经 `chat.go:openChat` 到 `gateway.go:openGatewayChat/gatewayEndpoint` 的 `/ws/mgw/`；`gatewaySession/gatewayTurnEvents` 构造会话和 turn。`consumeUpstream` 优先取 image 事件，再尝试 Markdown 图片及有限捕获缓冲中的 URL；最终无图报错，流内用量限制与反机器人错误不会算成功。质量入口和 Lite 都是 WS，但协议与额度模式不同；Lite 不支持这个入口的下游流式输出。
3. **`conversations/new` 的图像链路是改图**：`editImageAttempt` 上传输入资产后 POST `/rest/app-chat/conversations/new`，Referer `/imagine`。`buildImageEditPayload` 设置 `modelName=imagine-image-edit`、`message`、`enableImageStreaming/enableSideBySide/sendFinalMetadata=true` 和 `mediaGenInput.imageToImage.{prompt,inputAssets,aspectRatio?}`。`parseImageEditStreamFrame/streamImageEdit` 识别进度、审核与资产 URL。`video.go` 也用此 URL，不代表 Lite 用它文生图。旧版是否曾用它文生图未核实；本仓库仍这样做，见下节。

**资产**：`downloadImage/downloadImageAttempt` 在需要字节时（例如 `b64_json`）用 WebAsset 租约带账号上下文 GET，检查 HTTP 状态和非空 Content-Type 是否为 `image/*`，限制 32 MiB；也可消费已有 blob 或返回 URL。帧级预览或审核判定不等于下载字节级的占位图过滤；未核实有无与本仓库 decoy dHash 等价的通用识别器。

## 5. 失败、轮转和冷却

| 信号 | 参考实现 |
| --- | --- |
| 401 | 额度适配器返回 `ErrUnauthorized`；`application/gateway/image.go` 对 SSO 401 调 `markSSOCredentialRejected`、释放并继续选路，鉴权状态可由 `application/account/service.go:MarkReauthRequired` 置为需重新登录，不是普通冷却。 |
| 明确封禁 403 | `infra/provider/account_block.go:IsDefinitiveAccountBlockBody/Text` 根据 `blocked-user` 或 `user is blocked` 识别，解析顶层/嵌套 JSON 错误，也检查非 JSON 文本。额度探测把明确封禁归为账号未授权。 |
| 其它 403 / Cloudflare | 非封禁的 Forbidden 与账号拒绝分开。`SyncQuotaMode` 可进行一次有条件的内部重试，`SyncQuotaGroup` 没有该循环；`generateWSImageAttempt/generateLiteImageURL` 将握手拒绝分类送入诊断。`application/gateway/image.go` 对 provider 标为出口 403 的首个失败可在预算内保留原号重试；不是所有 403 都换号或封号。 |
| 429 | `application/gateway/image.go` 解析 `Retry-After`，用 `ReconcileWebRateLimit` 核对相应额度模式；确认耗尽则更新窗口，失败或未确认则 `MarkFailure`，有预算才切换候选。流内 `usage_limit` 也可转成 429。 |
| 网络或 5xx 等 | `application/gateway/selector.go:markFailure` 区分短暂软隔离（基准 5 秒，不增加持久失败计数）与硬失败的有界指数冷却；考虑有界 `Retry-After`，401/402/403/429 可清理粘性映射。成功可清短期健康，不意味着封禁自动解除。 |

## 6. ai-web-free 对照及 0/17

| 维度 | 本仓库证据和差异 |
| --- | --- |
| 号池 | [grok_provider.go](../../internal/provider/grok_provider.go) 的 `AddAccounts/leaseGrokAccount` 管理号池、排除集、模型冷却和生图可用性。`grok_quota_events.go` 给账号附图像额度状态，Cookie 更新清除旧快照；未见探测链路按 Basic/Super/Heavy 调度不同产品窗口。无需为修探测复制数据库、Redis 或跨 provider 模型。 |
| 探测合同 | `RefreshImageQuota` 用 **GET**、无 body、Cookie 与固定 UA、根路径 Referer；参考实现是 **POST JSON `{}`**、`/imagine` Referer 和同源应用头。该本地探测不访问对话 `rate-limits` 或付费周池。先验证请求合同，不把周池引入第一阶段。 |
| schema 与频率 | `ParseGrokImageQuota` 遍历 map 选 `imagePro/image_pro/image` 第一个对象，多个同时存在无稳定优先级；只读 `remaining/remainingCount`、`resetAt/reset_at/nextResetAt` 等，没有识别参考字段 `remainingQueries/nextAvailableAt`。如果 `available` 存在仍可能成功解码，只是丢计数/重置。`grok_quota_events.go:RunImageQuotaRefresh/refreshDueImageQuotas` 每分钟扫描需要刷新的号、同号尝试间隔至少 5 分钟，另有 `ExecuteAccountActionWithLoginOpts` 人工刷新。 |
| 传输 | `createHTTPClient` 是标准 `net/http`，使用账号代理；`doRequestWithProxyFallback` 封装出口尝试。额度请求原样传 Cookie，不采用参考实现的租约传输和 SSO 重组。差异不等同于根因，不应引进挑战绕过。 |
| 文生图与资产 | `GenerateImageAsset` POST `conversations/new`，含 `modelName/modelMode`、`Generate an image: ` 前缀、`enableImageGeneration/enableImageStreaming/enableSideBySide`、`imageGenerationCount` 和 `returnImageBytes=false` 等。`parseGrokImageStreamWithBase` 解析帧及卡片；`downloadGrokImageAsset/validateGrokDownloadedImage` 做来源、类型及图像字节/占位图校验。不要把参考库改图 payload 当作可替代的文生图合同。 |
| 失败归因 | 本地 `RefreshImageQuota` 将 401/403 都写成 `available=false` 和“凭据失效”；其它非 2xx 返回状态错误。生图侧另由 `GenerateImageAsset/recordImageQuotaLimit` 处理生图失败与冷却。应区分鉴权、产品额度、出口与解析，不因探测失败改写全部账号健康。 |

**0/17 根因未核实。** 优先验证可解释全池失败的共同差异，而不是推断 17 个账号都失效：

- **方法/合同**：获授权的单账号、同一固定出口，对照 HTTP 状态与可解码结果；若相同条件下 GET 被拒而 POST 有正确产品数据，才可归因合同。404/405 是线索而非定论。
- **2xx 内容错误**：记录 Content-Type、受控 schema 键名和解析错误枚举；区分 HTML、错误 JSON 包装、缺字段、正确结构。若 `available` 可读，只缺计数，不能解释为请求全部失败。
- **会话/出口**：分开统计 401、明确封禁 403、通用 403/HTML、429、连接错误或超时。按出口聚合但不泄露代理或用户身份；多账号同出口同质失败只说明应检查共享依赖。没有生产样本，无法验证第三方适配器用同一批账号是否会成功。

## 7. 按优先级执行

1. **P0：建立诊断基线。** 按传输、HTTP、内容类型、解码、业务额度分层统计，区别“成功解码”“明确可用”“明确耗尽”“未知”。仅对获授权的测试账号验证；不保留 Cookie、代理凭据或原始 HTML。验收：再次出现 0/N 时能定位失败阶段。
2. **P0：验证后修正合同和解析。** 用 `httptest` 断言方法、body、Origin/Referer。用夹具覆盖双产品并存、`null`、无计数、真实零值、重置时间、错误 HTML/JSON；显式选择产品，失败保留上一份有效快照及现有并发版本保护。
3. **P1：拆分失败归因。** 明确未授权/封禁才需重认证；429 作用在相应产品窗；通用 403、网络和 schema 错误独立归因。验收：产品触顶或出口问题不伤整号，并保持代理粘性和首包前故障转移。
4. **P1：批量刷新限并发、去重和退避。** 覆盖多 worker、Cookie 改变时旧探测晚到、失败后保留有效快照的回归测试。
5. **P2：单独立 spec 再评估同一 Grok Web 通道的生图协议演进。** 离线覆盖达成帧、审核、预览、限流和资产校验；保留统一 MCP/工作台入口与零 CGO，不引入挑战绕过，也不建议降级到其他渠道。
