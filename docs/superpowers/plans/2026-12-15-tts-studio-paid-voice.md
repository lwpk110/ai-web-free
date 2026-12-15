# 录音工坊付费音色与界面实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 修复百炼音色创建、就绪查询、预览和合成，建立可接入其他付费 TTS 渠道的音色适配边界，并让录音工坊符合全站 Porcelain / Obsidian 体验。

**Architecture:** 在 `internal/provider` 定义 TTS 音色能力接口和百炼适配器，在数据库建立独立于爬取音色缓存的定制音色记录。录音工坊管理 API 通过生命周期服务创建、查询并合成定制音色，现有免费引擎沿用旧路由。前端按服务暴露的渠道能力展示合成、音色库和创建状态。

**Tech Stack:** Go、Gin、GORM、SQLite/PostgreSQL、React 19、TypeScript、Tailwind CSS 4、现有 admin API 与音频存储。

## Global Constraints

- 修改架构、UI 骨架或管理 API 契约前，先检查对应 `openspec/specs/` 规范并同步更新。
- 任何 `web/src/` 变更后，先执行 `cd web && npm run build`，再执行 Go 验证。
- Go 仍须满足 `CGO_ENABLED=0` 纯静态构建约束。
- 不在记录、响应或日志里保存或返回 API Key、完整参考音频、完整上游错误体。
- 免费 TTS 保持当前入口和回退契约。选中已绑定的付费定制音色时，只调用它绑定的渠道。
- MCP 短剧编排、角色跨集绑定、逐句补跑、字幕和口型对齐均属于第二期。
- 自动化任务和契约测试写入计划，在实施时执行。真实百炼调用仅在具备授权业务空间和获授权样本时开展。

---

## 实施前核对

- 开发开始时先执行 `git fetch origin main`，在独立开发分支从 `origin/main` 开始。规格与计划分别以本地文档提交为依据。
- 规格见 [录音工坊一期设计](../specs/2026-12-15-tts-studio-dashscope-design.md)。百炼报文对照 [音色复刻 HTTP API](https://help.aliyun.com/zh/model-studio/voice-cloning-user-guide) 和 [音色设计 API](https://help.aliyun.com/zh/model-studio/voice-design-api-references)。分别以支持创建和实际合成的模型白名单取交集。能力响应按配置的地域和业务空间过滤，不通过有 Key 推断模型都可用。
- 定制音色的预览首次由用户点击触发。设计优先使用创建响应内的预览，缺少预览或存储失败时仍保存已创建的上游 ID，单独显示预览不可用。克隆在就绪后首次试听时按需生成，先提示可能产生费用，通过持久化预览状态阻止并发重复合成。后续试听复用已存资产。状态查询无付费合成副作用。
- 为一次创建保存可用于上游查询的相关标识，如适配器生成并持久化的短随机前缀。百炼仅在同一业务空间搜索匹配前缀，并核对创建类型、模型及记录时间。只有唯一且可信的结果才写回。进程中断造成的无上游 ID 悬挂记录到期后转为待确认。身份及幂等键建立联合唯一约束。音色 ID、状态和预览接口都查询当前身份有权使用的范围。
- 旧爬取音色保留。管理端通过同范围的上游查询确认既有归属和模型后建立稳定别名。未能确认的历史付费音色显示「待重新关联」，页面引导选择归属后核验。系统音色和免费音色照常使用。回归验证录音工坊现有历史、资产库保存和向短剧派发入口。
- 百炼克隆支持受控 multipart 文件和公开音频 URL。本地文件校验体积、格式和目标模型限制后，由适配器封装为有界的 Base64 Data URI，禁止落日志。URL 按已批准的渠道规则交上游，应用侧如需取回须复用安全 URL 校验和网络边界。显示名称与上游 prefix 分离，按目标 API 的 ASCII 字母数字与长度约束生成 prefix。
- 使用 `npx tsc --noEmit` 做独立类型检查。Vite 构建还要执行 `npm run build`，在运行全量 Go 测试之前完成。

## 文件结构与职责

| 文件 | 职责 |
| --- | --- |
| `internal/provider/tts_voice.go` | 定义创建请求、能力、就绪状态、定制音色 Provider 接口和可注册目录 |
| `internal/provider/dashscope_provider.go` | 实现百炼业务空间端点、音色定制协议、就绪状态查询和绑定模型的语音合成 |
| `internal/provider/dashscope_voice_test.go` | 用 httptest 固定百炼请求字段、响应解码、状态和错误契约 |
| `internal/db/models.go` | 定义录音工坊定制音色持久化记录 |
| `internal/db/db.go`、`internal/db/materialize_pg_to_sqlite.go` | 注册定制音色模型并覆盖 PostgreSQL 到 SQLite 的物化快照 |
| `internal/provider/tts_voice_store.go` | 将 DB 记录转换为领域音色并实现幂等创建状态更新与检索 |
| `internal/provider/tts_voice_store_test.go` | 验证幂等键、内容冲突、状态更新、列表过滤和存储往返 |
| `internal/handler/tts_voice_service.go` | 组合渠道注册、记录存储、业务空间凭据范围、音频存储和状态查询 |
| `internal/handler/tts_voice_service_test.go` | 验证生命周期、重试、凭据范围和状态错误映射 |
| `internal/handler/audio_handler.go` | 注入音色服务，保留既有免费 TTS 和兼容接口 |
| `internal/handler/tts_voice_handler.go` | 提供录音工坊定制音色目录、创建、状态刷新和定向合成管理 API |
| `internal/handler/router.go` | 只将新录音工坊管理 API 挂到已有管理鉴权组 |
| `internal/handler/tts_voice_handler_test.go` | 验证 JSON 合约、鉴权挂载、失败状态及不得跨渠道回退 |
| `web/src/api/client.ts` | 声明定制音色 API 类型和请求函数 |
| `web/src/views/TTSStudio.tsx` | 用统一合成页和音色库呈现免费音色、付费音色生命周期和状态 |
| `web/src/views/ttsStudio.css` | 收纳录音工坊本地布局与窄屏规则，消费全站主题令牌 |
| `web/src/styles.css` | 仅在组件无法通过现有令牌表达时增加全局可复用令牌 |
| `docs/short-drama-studio-guide.md` | 更新录音工坊和现有短剧调用兼容说明，不扩展 MCP 功能 |
| `openspec/specs/ui/design-plan.md` | 若 UI 交互超出现有主题规则，补充录音工坊主题约束 |

## 稳定接口约定

新增 Provider 契约应保持渠道专属 API 参数封装在适配器内。第一版接口建议如下，类型由实现时放入 `internal/provider/tts_voice.go`。

```go
type TTSVoiceCapability string

const (
    TTSVoiceClone TTSVoiceCapability = "clone"
    TTSVoiceDesign TTSVoiceCapability = "design"
)

type TTSVoiceStatus string

type TTSVoiceBinding struct {
    Model         string
    Region        string
    WorkspaceID   string
    CredentialRef string
}

type TTSVoiceCreateRequest struct {
    IdempotencyKey string
    Kind           TTSVoiceCapability
    Name           string
    AudioURL       string
    AudioBytes     []byte
    AudioMIME      string
    VoicePrompt    string
    PreviewText    string
    CorrelationID  string
    LanguageHints  []string
}

type TTSVoiceCreateResult struct {
    ProviderVoiceID string
    PreviewAudio    []byte
    PreviewMIME     string
    Status          TTSVoiceStatus
    RequestID       string
}

type TTSVoiceSynthesisResult struct {
    Audio     []byte
    MIME      string
    RequestID string
}

type TTSVoiceProvider interface {
    ID() string
    Capabilities(ctx context.Context, credentialRef string) (map[TTSVoiceCapability][]string, error)
    CreateVoice(ctx context.Context, binding TTSVoiceBinding, request TTSVoiceCreateRequest) (TTSVoiceCreateResult, error)
    GetVoice(ctx context.Context, binding TTSVoiceBinding, voiceID string) (TTSVoiceStatus, error)
    SynthesizeVoice(ctx context.Context, binding TTSVoiceBinding, voiceID string, text string, speed float64) (TTSVoiceSynthesisResult, error)
}
```

`TTSVoiceStatus` 使用 `creating`、`ready`、`failed` 和 `unknown`。持久记录保存稳定内部 ID、渠道 ID、供应商音色 ID、创建类型、名称、模型、地区、业务空间 ID、非密钥的凭据范围引用、状态、错误码、预览资产引用、幂等键、请求内容摘要和时间戳。密钥不写入该表。百炼优先使用原凭据引用。轮换只允许明确配置且账号归属、地域、业务空间、目标模型权限均一致的凭据。其他渠道适配器定义自己的凭据范围引用，并仅在相同已配置范围内轮换。

按能力拒绝克隆或设计。另定义可选的 `TTSVoiceReconciler.FindCreatedVoice(ctx context.Context, binding TTSVoiceBinding, correlationID string) (string, error)`。只有支持可信查询的适配器实现该接口。

HTTP JSON 使用 `voice_id` 表示内部音色 ID。客户端提交 `Idempotency-Key`。服务对同一个键和相同摘要返回既有记录，同一个键配不同摘要返回 409。超时且无法确认上游是否成功时返回和保存 `unknown`，只查询状态，不自动创建第二次。

---

### Task 1: 定义付费音色 Provider 契约

**Files:**
- Create `internal/provider/tts_voice.go`
- Test `internal/provider/tts_voice_test.go`（若目录惯例允许注册表契约测试集中在 provider 包）
- Modify `internal/provider/plugin.go`，将音色能力作为现有注册插件的可选接口

**Interfaces:**
- Produces `TTSVoiceProvider`、`TTSVoiceCapability`、`TTSVoiceCreateRequest`、`TTSVoiceCreateResult` 和 `TTSVoiceStatus`，定义如上。
- 消费者通过稳定 Provider ID 找适配器，不直接断言具体的 `*DashScopeProvider` 类型。

- [ ] **Step 1: 写能力契约测试** 注册一个仅支持克隆的测试 Provider，断言目录只暴露克隆和其模型，未实现的方法返回明确的不支持错误。
- [ ] **Step 2: 运行契约测试** 执行 `go test ./internal/provider -run 'TestTTSVoice' -count=1`，先确认测试因接口或注册目录缺失而失败。
- [ ] **Step 3: 添加能力与状态类型** 按稳定接口约定新增类型，并校验状态值只能是 `creating`、`ready`、`failed` 或 `unknown`。
- [ ] **Step 4: 添加音色 Provider 注册目录** 用现有 `Registry.Get` 查找，筛选实现 `TTSVoiceProvider` 的插件。能力目录按渠道 ID 排序。
- [ ] **Step 5: 重跑契约测试** 执行 `go test ./internal/provider -run 'TestTTSVoice' -count=1`，确认能力清单及重复注册测试通过。
- [ ] **Step 6: 提交接口切片** 使用 Conventional Commit 英文前缀与中文描述，例如 `feat: 定义付费音色渠道能力接口`。

### Task 2: 修复并覆盖百炼音色 API 协议

**Files:**
- Modify `internal/provider/dashscope_provider.go`
- Create `internal/provider/dashscope_voice_test.go`

**Interfaces:**
- DashScope 实现 `TTSVoiceProvider`，ID 为 `dashscope`。
- `CreateVoice` 按请求类型创建音色，`GetVoice` 通过上游音色 ID 查询状态，`SynthesizeVoice` 使用明确传入的目标模型。
- HTTP Client 与 base URL 继续支持测试注入，不在生产代码中放入测试域名。

- [ ] **Step 1: 写 create 请求测试** httptest 校验设计请求通过业务空间 API base URL 调用音色定制端点，JSON 包含 `model=voice-enrollment`、`input.action=create_voice`、`input.target_model`、`input.voice_prompt`、`input.preview_text` 和 `input.prefix`。克隆请求校验 `input.audio` 与目标模型。Key 和 workspace header 只从匹配配置中选择。
- [ ] **Step 2: 验证失败** 执行 `go test ./internal/provider -run 'TestDashScopeVoice' -count=1`，确认旧端点、字段或解析使测试失败。
- [ ] **Step 3: 写就绪轮询契约测试** 上游先返回 `DEPLOYING` 再返回 `OK`，验证 `query_voice` 使用 `voice-enrollment` 与相同业务空间。失败状态映射至明确的 Provider 错误，不把完整响应传播到日志。
- [ ] **Step 4: 写预览解析测试** 验证音色设计返回的 `preview_audio.data` 按官方格式解码为音频字节，MIME 随音频格式返回。缺失或格式错误时返回可诊断错误。
- [ ] **Step 5: 实现百炼适配器** 创建、查询、设计试听以及合成全部通过统一接口。模型使用创建记录中的值，不再仅凭 voice ID 前缀推断。对于业务空间 base URL，以该空间的官方 endpoint 构造服务地址。
- [ ] **Step 6: 修正请求错误边界** 区分认证或权限、余额或额度、限流、上游参数错误和暂时不可用。响应日志仅记录渠道、状态码及上游 request ID。
- [ ] **Step 7: 重跑适配器契约测试** 执行 `go test ./internal/provider -run 'TestDashScopeVoice' -count=1`，确认设计、克隆、查询、预览及错误映射通过。
- [ ] **Step 8: 提交百炼适配器切片** 使用 `feat: 修复百炼定制音色创建与状态查询`。

### Task 3: 持久化定制音色生命周期

**Files:**
- Modify `internal/db/models.go`
- Modify `internal/db/db.go`
- Modify `internal/db/materialize_pg_to_sqlite.go`
- Create `internal/provider/tts_voice_store.go`
- Create `internal/provider/tts_voice_store_test.go`

**Interfaces:**
- `TTSVoiceStore.CreateOrGet(ctx, record) (record, created, error)`
- `TTSVoiceStore.Get(ctx, internalVoiceID) (record, error)`
- `TTSVoiceStore.List(ctx, filter) ([]record, error)`
- `TTSVoiceStore.UpdateStatus(ctx, internalVoiceID, status, providerVoiceID, previewAssetURL, safeErrorCode) error`

- [ ] **Step 1: 写内存 SQLite 生命周期测试** 覆盖创建、使用临时 SQLite 文件关闭并重新打开后读取、状态更新、列表过滤和记录字段没有密钥。
- [ ] **Step 2: 写幂等冲突测试** 同一幂等键和请求摘要返回同一记录，同一幂等键和不同摘要产生冲突。并发创建由唯一约束保证仅一条记录。
- [ ] **Step 3: 运行存储测试确认失败** 执行 `go test ./internal/provider -run 'TestTTSVoiceStore' -count=1`。
- [ ] **Step 4: 新增独立数据库模型** 新增 `TTSVoiceRecord`，不要扩大 `CustomVoiceModelRecord` 的爬取音色语义。字段和状态遵守接口约定，授权范围与幂等键加联合唯一索引，供应商及 workspace/model 加查询索引。
- [ ] **Step 5: 注册自动迁移** 将 `TTSVoiceRecord` 放入 `db.InitDB` 和 SQLite 到 PostgreSQL 材料化迁移模型列表。验证两类数据库迁移可见性，不更改既有记录内容。
- [ ] **Step 6: 实现 Store** 使用事务创建或读取幂等记录，摘要冲突返回明确错误，更新状态只更新生命周期字段。
- [ ] **Step 7: 运行定向测试** 执行 `go test ./internal/provider -run 'TestTTSVoiceStore' -count=1` 和 `go test ./internal/db -run 'TestInitDBMemoryAndAutoMigrate|TestAutoMigrateSQLiteToPostgres' -count=1`。
- [ ] **Step 8: 提交持久层切片** 使用 `feat: 持久化录音工坊定制音色`。

### Task 4: 增加音色生命周期服务

**Files:**
- Create `internal/handler/tts_voice_service.go`
- Create `internal/handler/tts_voice_service_test.go`
- Modify `internal/provider/dashscope_provider.go`（若需要暴露安全凭据范围解析方法）

**Interfaces:**
- `TTSVoiceService.Create(ctx, scope, request) (VoiceRecord, error)`
- `TTSVoiceService.Get(ctx, scope, internalVoiceID) (VoiceRecord, error)`
- `TTSVoiceService.List(ctx, scope, filter) ([]VoiceRecord, error)`
- `TTSVoiceService.Refresh(ctx, scope, internalVoiceID) (VoiceRecord, error)`
- `TTSVoiceService.Synthesize(ctx, scope, internalVoiceID, text, speed) (AudioResult, error)`
- `scope` 必须从当前已鉴权请求的管理或网关上下文构造，不能由客户端任意传入。

- [ ] **Step 1: 写创建与幂等服务测试** 注入 fake Provider 和内存 DB。验证记录先以 `creating` 持久化，上游成功写入 Provider ID 后可继续查询，重放相同请求不再次创建。
- [ ] **Step 2: 写 unknown 恢复测试** 模拟上游创建成功但调用超时。验证记录为 `unknown`，后续只调用查询，不重复创建。无法凭信息唯一确定上游记录时保持 `unknown`。
- [ ] **Step 3: 写凭据范围测试** 业务空间及模型不匹配的 Key 不可被用来查询或合成。相同业务空间和模型的现有 Key 可按适配器规则轮换，记录只含非密钥引用。
- [ ] **Step 4: 写状态与错误测试** 上游 `DEPLOYING` 返回 `creating`，`OK` 返回 `ready`，不可重试的上游错误返回 `failed` 和安全错误码。
- [ ] **Step 5: 验证服务测试先失败** 执行 `go test ./internal/handler -run 'TestTTSVoiceService' -count=1`。
- [ ] **Step 6: 实现服务与注入构造** 由 handler runtime 提供 DB、StorageEngine 和注册目录。仅对音色设计的预览字节及用户主动触发的克隆样音做一次性保存。目录与状态查询不触发付费合成。
- [ ] **Step 7: 保证重试和错误安全** 为预览生成记录稳定 ID，重复刷新复用已存在预览。超时或调用方取消时保留可查询状态。清理错误字符串，只保留显示代码与 request ID。
- [ ] **Step 8: 运行服务测试** 执行 `go test ./internal/handler -run 'TestTTSVoiceService' -count=1`。
- [ ] **Step 9: 提交生命周期服务** 使用 `feat: 管理定制音色创建与就绪生命周期`。

### Task 5: 暴露录音工坊管理 API 并保持合成兼容

**Files:**
- Create `internal/handler/tts_voice_handler.go`
- Create `internal/handler/tts_voice_handler_test.go`
- Modify `internal/handler/audio_handler.go`
- Modify `internal/handler/router.go`

**Interfaces:**
- `GET /admin/api/v1/audio/custom-voices/capabilities`
- `GET /admin/api/v1/audio/custom-voices`
- `POST /admin/api/v1/audio/custom-voices`
- `GET /admin/api/v1/audio/custom-voices/:id`
- `POST /admin/api/v1/audio/custom-voices/:id/refresh`
- `POST /admin/api/v1/audio/custom-voices/:id/preview`，返回或生成受鉴权的预览资产
- `GET /admin/api/v1/audio/custom-voices/:id/preview`，只读已存文件
- `POST /admin/api/v1/audio/custom-voices/:id/speech`
- 创建 JSON 明确区分 `kind`、`provider`、`model` 和 kind 专属输入。外部成功响应给内部 `voice_id`、`status`、展示信息及预览资产 URL。
- 旧管理端创建入口保留成功响应字段 `voice_id`，委派给同一个音色服务并返回稳定内部 ID。短剧画布透传该 ID。授权的旧消费方可通过已校验的别名使用供应商 ID。公网 API 沿用已有鉴权，不能读取管理端专属音色，也不能以传入音色 ID 获得其授权。旧管理端无幂等键的调用维持请求级标识，新增前端及现有可升级调用方显式生成稳定键。

- [ ] **Step 1: 写 handler 请求响应测试** 验证能力列表、克隆/设计校验、缺少幂等键、重复创建、unknown 刷新和付费合成响应。测试只调用 admin router，不访问真实百炼。
- [ ] **Step 2: 写定向合成隔离测试** fake provider 创建绑定音色，定向 speech 只命中同一 Provider 和模型。Provider 错误不调用 Edge、硅基流动或其他 fallback。
- [ ] **Step 3: 运行 handler 测试确认失败** 执行 `go test ./internal/handler -run 'TestTTSVoiceHandler' -count=1`。
- [ ] **Step 4: 建立明确管理端路由** 将新 endpoint 注册到 `adminGroup`。不要把管理路由暴露在公共 `/v1` 授权组。请求 scope 从中间件上下文获取。
- [ ] **Step 5: 将音色服务注入 AudioHandler** 新建 setter 或在 runtime 组装处注入，不在处理函数中动态创建 DB 或 Provider。
- [ ] **Step 6: 增加 handler 输入验证** 克隆校验样本形式、大小及 HTTP URL。远程 URL 需要沿用仓库对外请求安全策略，拒绝私网、loopback、link-local 及非 HTTP(S)，防止服务端请求伪造。设计校验 prompt、预览文本和支持模型。
- [ ] **Step 7: 兼容旧 TTS 入口** 对内部定制 ID 查询绑定记录，按记录模型和 Provider 合成。短剧后端的共享合成方法也识别内部 ID，并校验项目可使用的录音工坊范围。现有免费音色、provider 参数和 allow fallback 保持原样。只有定制音色记录明确标记为未知供应商时才返回重新关联状态。
- [ ] **Step 8: 运行 API 和免费 TTS 回归** 执行 `go test ./internal/handler -run 'TestTTSVoiceHandler|TestTTSStrictNoSilentCoveFallbackAndDistinctRouting|TestTTS' -count=1`。
- [ ] **Step 9: 提交管理 API 切片** 使用 `feat: 增加录音工坊定制音色管理接口`。

### Task 6: 实现合成和音色库 UI/UX

**Files:**
- Modify `web/src/api/client.ts`
- Modify `web/src/views/TTSStudio.tsx`
- Create `web/src/views/ttsStudio.css`
- Modify `web/src/styles.css`（仅当已有主题 token 不足时）
- Inspect `web/src/components/CloudKeyConfigModal.tsx` 和音频播放器约定后复用现有控件

**Interfaces:**
- 前端的 `TTSVoiceRecord` 与管理 API 字段一一对应，内部 `voice_id` 不直接替换成供应商 voice ID。
- `fetchTTSVoiceCapabilities`、`fetchCustomVoices`、`createCustomVoice`、`refreshCustomVoice`、`requestCustomVoicePreview` 和 `synthesizeCustomVoice` 封装所有新 endpoint。

- [ ] **Step 1: 定义 API 类型和调用函数** 精确表示渠道能力、音色来源、`creating | ready | failed | unknown | relink_required` 状态、模型、预览 URL 和安全错误代码。失败时从 JSON error 解析用户可读消息。
- [ ] **Step 2: 构建合成工作区** 让选择音色、试听、输入台词和生成位于同一主视图。切换音色不得清除输入。免费音色继续通过旧 `synthesizeSpeechWithMeta`。
- [ ] **Step 3: 构建音色库** 增加系统和自定义分组、搜索、可用状态、来源渠道标记、试听和一键带入合成。对 `creating` 与 `unknown` 使用可读状态文案和手动刷新。
- [ ] **Step 4: 收敛创建表单** 以「新建音色」入口读取 capability list，按渠道显示克隆或设计。提交带一次性幂等键。创建失败保留输入，未知状态不显示成功或再次创建按钮。
- [ ] **Step 5: 接入预览与样音** 返回已存预览资产 URL 时直接用现有播放器。不自动生成第二份付费样音，不在目录列表时合成。
- [ ] **Step 6: 统一视觉主题** 复用 `web/src/styles.css` 的 Porcelain / Obsidian CSS variables、`p-card` 与 `z-*` 中性色类。移除作为主操作或选中态的独立绿色色阶。绿色只作可用/成功状态，并同时显示文案。样式限定在 `ttsStudio.css`。
- [ ] **Step 7: 完成窄屏与键盘交互** 合成页和音色库可在窄视口内滚动。Dialog 恢复焦点、支持 Escape 和可见关闭按钮。音色状态颜色具有文本或图标描述。输入、选中、试听和提交能通过键盘完成。
- [ ] **Step 8: 构建前端** 执行 `cd web && npx tsc --noEmit && npm run build`，确认 TypeScript 检查及 Vite 构建通过。
- [ ] **Step 9: 提交 UI 切片** 使用 `feat: 重构录音工坊音色库与合成体验`。

### Task 7: 扩展适配验证并完成集成验收

**Files:**
- Create `internal/provider/tts_voice_fake_test.go`（或在已有测试中内嵌 fake）
- Modify `internal/handler/multimodal_handler_test.go`
- Modify `internal/handler/mcp_unified_integration_test.go`（仅验证既有短剧调用未受影响，不增短剧工具）
- Modify `docs/short-drama-studio-guide.md`
- Modify `openspec/specs/ui/design-plan.md`（仅当 Task 6 实际新增全局主题规则时）

**Interfaces:**
- 一个测试 Provider 仅实现克隆，展示其接口和 UI 能力由注册结果驱动。
- 短剧调用仍通过既有音频服务和管理 MCP 保持兼容。一期不向 `studio_audio` 增加音色创建操作，也不改短剧 DAG、台词 schema 或 MCP 参数。

- [ ] **Step 1: 接入仅克隆测试 Provider** 验证新增付费渠道只要实现统一 Provider 接口即可出现在能力目录。无需更改 handler 或 UI 专有百炼分支。
- [ ] **Step 2: 运行扩展测试** 执行 `go test ./internal/provider ./internal/handler -run 'TestTTSVoice|TestDashScopeVoice' -count=1`。
- [ ] **Step 3: 回归现有免费功能** 执行 `go test ./internal/handler -run 'TestListVoicesEndpoint|TestTTSStrictNoSilentCoveFallbackAndDistinctRouting|TestPullLocalVoicesAndCachedPreview' -count=1`。
- [ ] **Step 4: 验证短剧 API 兼容** 执行 `go test ./internal/handler -run 'Test.*Drama.*TTS|Test.*UnifiedMCP' -count=1`。若现有测试命名不同，先用 `rg '^func Test' internal/handler internal/drama` 找匹配的现有用例，不新增二期行为。
- [ ] **Step 5: 运行前端既有测试并检查主题** 执行 `cd web && npm test`。在浏览器分别选择浅色和暗色，逐步验证免费合成、付费创建、离开后刷新、查询准备中、试听、用于新台词合成及失败后恢复。检查窄屏溢出和键盘操作。
- [ ] **Step 6: 条件允许时做真实百炼验收** 在获授权样本和可用业务空间分别创建一条克隆和设计音色，刷新后使用内部 ID 合成不同文本。核对 model、workspace 和状态。不能访问付费账号时，以完整契约 fake 测试标记线上验收待环境条件满足。
- [ ] **Step 7: 更新用户文档** 说明录音工坊定制音色生命周期、刷新与待确认状态。短剧指南注明现有直连 TTS 可继续使用兼容音色 ID，未来 MCP 配音扩展仍属于后续阶段。
- [ ] **Step 8: 运行仓库规定的完整构建门禁** 执行 `cd web && npm run build`、`go test ./...`、`CGO_ENABLED=0 go build -o /tmp/ai-web-free-tts .`。不保存生成二进制到仓库。
- [ ] **Step 9: 检查差异并提交集成结果** 执行 `git diff --check`、`git status --short`，确认无密钥、音频样本和 dist 误改。提交集成和文档变更。

## 执行顺序

按 Task 1 到 Task 7 顺序执行。Task 2 与 Task 3 共享 Provider 类型，先完成 Task 1。Task 4 依赖两者。Task 5 依赖生命周期服务。Task 6 在 Task 5 的 API 验证通过后接入。Task 7 做扩展性和端到端验收。

## 规格覆盖自审

| 批准规格要求 | 覆盖任务 |
| --- | --- |
| 百炼克隆和设计遵循官方业务空间及 `voice-enrollment` 契约 | Task 2 |
| 定制音色 ready 状态轮询和预览字节保存 | Task 2、Task 4 |
| 音色可刷新恢复并在模型/空间绑定下合成 | Task 3、Task 4、Task 5 |
| 幂等、上游超时未知状态和错误原因 | Task 3、Task 4、Task 5 |
| 不记录密钥，按同业务空间和模型选择凭据 | Task 3、Task 4、Task 5 |
| 其他付费渠道按能力插入，验证仅克隆渠道 | Task 1、Task 7 |
| 免费 TTS 路由和回退兼容 | Task 5、Task 7 |
| Porcelain / Obsidian、桌面、窄屏、键盘和状态交互 | Task 6、Task 7 |
| 短剧 MCP 保留二期，现有消费兼容 | Global Constraints、Task 5、Task 7 |
| 文档、Go、前端构建和 CGO 约束 | Task 7 |

`TTSVoiceStatus` 名称在所有接口和 API 映射中保持一致。持久化记录状态可用 `creating`、`ready`、`failed`、`unknown`，前端的 `relink_required` 由服务根据旧记录匹配结果推导，不作为供应商生命周期状态存入 DB。实施前如仓库当前代码调整了上述文件行号，按符号定位检查，不依赖行号。
