# ADR-0020: Git Worktree 运行态数据自动回退共享、内核级单实例锁与前端依赖秒级复用架构

<!-- grill-me-session: f845d8e3-dfc8-4ae2-8afe-881f2ebdc4d6 -->
<!-- grill-me-topic-hash: worktree0020 -->

| 字段 | 内容 |
| :--- | :--- |
| 状态 | Accepted |
| 日期 | 2026-12-05 |
| 来源会话 | `f845d8e3-dfc8-4ae2-8afe-881f2ebdc4d6` |
| 触发方式 | `/grill-me` 架构访谈归档 |

## 1. 背景与问题定义 (Context & Problem Statement)

- **原始 `/grill-me` 诉求**：当基于 `main` 切出新 Git Worktree（尤其是主仓在 `D:` 盘而 Orca 工作树在 `C:` 盘的跨盘场景）进行开发或启动调试时，`.env`、`data/`（SQLite、图像/视频缓存、审计日志）以及 `web/node_modules/` 等被 `.gitignore` 忽略的运行态资产不会自动带入，导致频繁遇到环境变量缺失、数据库与媒体缓存空置、前端重装耗时以及潜在多实例并发写冲突等问题。

## 2. 决策树访谈记录 (Decision Drivers & Grill-Me Q&A)

#### 决策分支 1（单选）：切 Worktree 后的本地运行态数据共享与隔离策略

> **已选决策**：统一共享持久化数据（`.env` + SQLite DB + 媒体缓存共用同一份），并支持环境变量一键切独立沙盒。

#### 决策分支 2（单选）：共享数据的物理位置与新 Worktree 发现机制

> **已选决策**：Go 运行时原生解析（优先 `AI_WEB_FREE_HOME`，其次当前目录已有数据，若为 Git linked worktree 且本地空白则自动回退到主 worktree 的 `.env` 与 `data/`），兼顾 Windows 跨盘兼容、无特权要求与 Docker/VPS 单目录生产环境。

#### 决策分支 3（单选）：前端依赖目录 `web/node_modules/` 处理策略

> **已选决策**：校验 `package-lock.json` SHA-256 哈希一致时，由启动脚本用跨盘 NTFS Junction（Windows）/ Symlink（Unix）秒级复用主 worktree 的 `web/node_modules`；锁文件变化时安全解绑并自动执行独立 `npm ci`。

#### 决策分支 4（单选）：多 Worktree 共享同一 `DataRoot` 时的并发冲突防护

> **已选决策**：数据目录级内核排他单实例锁（`<DataRoot>/data/.instance.lock`）。检测到另一活跃实例占用同一 `DataRoot` 时默认快速失败并提示占用进程的 PID / Worktree / 端口，引导停旧实例或切 `AI_WEB_FREE_ISOLATED=true` 沙盒（且支持 `AI_WEB_FREE_ALLOW_SHARED_WRITE=true` 强制放行）。

#### 决策分支 5（单选）：沙盒隔离模式数据初始化与云端防污染策略

> **已选决策**：默认纯净本地空库（不继承主 `.env`，彻底避免实验分支误写云端 Neon PG / 七牛云），并附带独立命令 `make worktree-snapshot` 按需从主 SQLite 拷贝一份带安全屏蔽 `.env` 的离线本地快照用于迁移测试。

## 3. 落地方案与影响范围 (Implementation Plan & Consequences)

详细架构规范见 [`openspec/specs/gateway/worktree-runtime-data.md`](../../openspec/specs/gateway/worktree-runtime-data.md)，核心落地包括：
1. `internal/config/runtime_paths.go` & `internal/config/config.go`：纯 Go 解析 `.git` + `commondir` 识别 linked worktree（区分 submodule），四级优先级 `DataRoot` 判定与全路径锚定 `ResolvePath` / `ApplyRuntimePaths`。
2. `internal/config/instance_lock.go` & `instance_lock_{windows,unix}.go`：基于 `golang.org/x/sys` 的零 CGO 内核级排他锁（Windows `LockFileEx` 高位哨兵锁、Unix `Flock`）。
3. `main.go`、`internal/bootstrap/`、`internal/db/`、`internal/handler/`、`internal/provider/`、`internal/storage/`、`scripts/ops/sync_qiniu.go`：全链路运行态路径统一锚定、启动实例锁接入及 `/admin/api/v1/system/status` 透出 `runtime_paths`。
4. `scripts/dev/worktree_init.{ps1,sh}`、`scripts/dev/worktree_snapshot.{ps1,sh}`、`scripts/dev/dev.{ps1,sh}`、`Makefile`、`.gitignore`：自动化前端 Junction 复用、`dev-sandbox` 纯净沙盒与安全离线快照生成。
