# ADR-0024: 统一 MCP 创作入口收敛、图生图防回显修复与短剧工坊 100% 内生闭环

- **状态**: Accepted
- **日期**: 2026-12-07
- **决策人**: 主人（通过 `/grill-me` 架构收敛决策）

## 1. 背景与痛点

1. **创作链路割裂与画廊不可见**：此前外部 Agent/工作流脚本曾绕过统一管理台与 MCP 直接调用 `/v1/images/edits` 等 OpenAI 兼容接口或维护独立 `drama-pipeline` 脚本目录，导致产物停留在本地临时文件或仅存在于脚本上下文，无法自动出现在控制台画廊（`#/images`）、资产库 v2（`#/assets`）与短剧工坊（`#/drama`）中，且存在多套重复实现与脚本漂移风险。
2. **图生图参考图回显 Bug**：在 `internal/chatgpt/images.go`（`CollectImageResults` / `collectImageResultsFromValue`）中，`/v1/images/edits` 与内部图生图请求上传的参考图 `asset_pointer` / `file_id` 会回显在 SSE 消息体的 `user` / `input_message` 节点上。当 `n=1` 时收集逻辑未排除输入参考图且未限定角色边界，容易优先采集上传原图作为 `data[0]` 返回。
3. **短剧质检、画布编排与资产联动缺口**：关键品质规则（单渠道锁、时长节奏、哑角不可开口红线、三视图参考风险、连续性锁）、关键叙事道具 `props`、确定性画布自动排版及剪映草稿目录生成此前缺乏纯 Go 内生实现。

## 2. 关键架构决策

1. **单一闭环约束**：严禁绕开 `ai-web-free` 统一 MCP 与内置工作台直接调用 `/v1/*` 开展应用级创作，也不再维护外部 `drama-pipeline` 脚本；所有工具通过统一 MCP（默认 `?scope=all&mode=full`）与后端内部服务（`SaveWorkInternal`、`SyncDramaAnchorToVault`、`internal/drama`）闭环。
2. **图生图参考图严格隔离（`internal/chatgpt/images.go`）**：
   - 新增 `CollectImageResultsWithExcluded` 与 `PollImageResultsWithExcluded`，预扫描并排除请求上传的参考图 `file_id` / `asset_pointer` 集合及 `user` / `system` / `input_message` 消息节点，只收集 `assistant` / `tool` 角色产出的新图像。
3. **统一 MCP 工具补全（`internal/handler/mcp_extended_tools.go` & `main.go`）**：
   - 新增 `studio_image_generate`、`studio_image_edit`（产物自动落库 `gallery_works`）；
   - 升级 `studio_asset_vault` 支持 `scene`/`prop`/`local_path`/`image_base64`/`gallery_work_id`/`sub_images` 与 `bind_to_drama`；
   - 新增 `drama_create_project`、`drama_validate_project`、`drama_select_asset`、`drama_retry_node`、`drama_export_jianying`，扩展 `drama_lock_node` 支持加锁/解锁；`mcp-stdio` 默认连接 `?scope=all&mode=full`。
4. **纯 Go 零 CGO 内生短剧工坊增强（`internal/drama/` & `web/src/`）**：
   - 扩展 `DramaProject`（`series_id`、`episode_number`、`collection_id`、`outline`、`props`、`character.silent_only`、`shot.character_ids`/`prop_ids`/`hook_note`、`asset.vault_asset_id`），保持对 v1 JSON 工程完全向后兼容；
   - 新增 `ValidateProject` 硬质量门引擎（5 类确定性规则，包含哑角开口 ERROR 阻断）、`BuildAutoLayout` / `BuildGraphJSON` 自动画布编排器与 `ExportJianyingDraftDir` 服务端剪映草稿输出；
   - `drama_executor.go` 与画廊/资产库双向打通：定妆/场景/道具/分镜自动入库 `gallery_works`，角色/场景/道具锚点自动同步 Asset Vault v2 并回写 `vault_asset_id`；
   - 前端支持 `#/drama?project=<id>` 直达、`PropCanvasNode` 节点渲染与检视器、质检门弹窗及扩展画廊分类筛选。

## 3. 后果与影响范围

- **受影响后端模块**：`main.go`、`internal/chatgpt/images.go`、`internal/drama/{schema,hash,engine,validator,layout,timeline}.go`、`internal/handler/{gallery_handler,asset_vault_handler,asset_vault_mcp_helpers,drama_executor,drama_handler,image_handler,mcp_handler,mcp_extended_tools,router}.go`。
- **受影响前端模块**：`web/src/{api/client.ts,lib/dramaPresets.ts,components/drama/DramaNodes.tsx,components/drama/DramaNodeInspector.tsx,stores/dramaCanvasStore.ts,views/ShortDramaStudio.tsx,views/ImageStudio.tsx}`。
- **兼容性**：严格保持 `CGO_ENABLED=0` 纯静态编译与既有 v1 `DramaProject` JSON 零破坏迁移。
