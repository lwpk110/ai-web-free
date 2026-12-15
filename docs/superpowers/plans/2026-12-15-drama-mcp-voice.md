# 短剧 MCP 配音实施计划

目标是通过统一 MCP 按角色锁定音色、按分镜配音、按资产 ID 查询与选用，以及补跑单个分镜。

实施沿用现有 Go 短剧 DAG、SQLite 工程状态和一期音色服务。由当前会话直接实施。工程兼容旧版 JSON，使用现有统一 MCP 入口，保持纯 Go 构建。

- [x] 在 `internal/drama/tts.go` 实现 `ResolveTTSInput`。让执行器与 TTS 节点哈希使用同一份有效输入。用三个分镜回归角色和项目默认音色的影响范围。
- [x] 在 `internal/handler/drama_tts.go` 增加锁定合成。定制音色由已保存的渠道绑定合成，预设音色只调用指定引擎。统一约束与故障类型，保留实际音频格式。
- [x] 扩充 `internal/handler/mcp_handler.go` 和 `internal/handler/mcp_drama_audio.go`。给 `studio_audio.list_voices` 增加 `purpose: "drama"`，给 `drama_get_project` 增加 `tts_shot_ids`，复用已有 revision、运行、重试和选用接口。
- [x] 在 `internal/drama/engine.go` 保存 TTS 素材的输入指纹。写入前重新读取工程，拦截已变更输入的结果，处理资产锁及候选。
- [x] 使用隔离 SQLite 与模拟渠道验证三个分镜、严格失败、单镜补跑和候选选用。同步 `openspec/specs/workflow/short-drama-studio.md`，执行 `go test ./...` 和纯 Go 构建。
