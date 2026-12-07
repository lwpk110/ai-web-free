# Git Worktree 运行态数据共享、实例锁与前端依赖复用规范

## 1. 设计背景与目标 (Context & Goals)

在本地使用 Git Worktree（例如主工作树位于 `D:/workspace/github/ai-web-free`，临时任务工作树位于 `C:/Users/.../weakfish`）进行并行功能开发与联调时，所有被 `.gitignore` 忽略的本地运行态资产（`.env`、`data/ai-web-free.db`、`data/storage/`、`data/videos/`、`web/node_modules/` 等）默认不会随工作树自动带入。

本规范确立以下工程机制，使任意新切出的 worktree **零手动拷贝、跨盘无缝、并发安全、按需可隔离**：
1. **Go 运行时原生 `DataRoot` 解析**（零软链、零权限依赖，兼容容器/VPS 单目录部署）。
2. **数据目录级零 CGO 内核排他锁**（防范多 worktree 跨端口双开写坏 SQLite / `sync_outbox`）。
3. **跨盘前端 `web/node_modules` 秒级复用**（锁文件哈希校验 + Windows NTFS Junction / Unix Symlink）。
4. **纯净沙盒与按需离线快照工具链**（`make dev-sandbox`、`make worktree-snapshot`）。

---

## 2. 运行态数据根解析优先级 (`internal/config/runtime_paths.go`)

服务及 CLI（`backup` / `restore` / `scripts/ops/sync_qiniu.go`）启动时由纯 Go 解析器 `ResolveRuntimePaths()` 确定 `DataRoot` 与 `DataSource`：

| 优先级 | 条件 | `DataRoot` | `DataSource` | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| 1 | `AI_WEB_FREE_ISOLATED=true` | 当前工作目录 | `isolated` | 纯净独立沙盒，**不加载主工作树 `.env`**，避免实验分支误写云端 Neon PG / 七牛云 |
| 2 | `AI_WEB_FREE_HOME=<path>` | 指定路径（相对路径相对 cwd 解析） | `env_home` | 统一外置本地数据根目录（如 `~/.ai-web-free`） |
| 3 | 非 linked worktree，或当前 worktree 自身存在独立 `.env` | 当前工作目录 | `local` | 保持主工作树、Docker、VPS 及快照隔离目录的 100% 兼容性 |
| 4 | linked worktree 且本地无 `.env`，且主 worktree 存在 `.env` / `data/ai-web-free.db` / `data/storage` | 主 worktree 根目录 | `worktree_fallback` | 自动无感复用主工作树全套本地环境与缓存 |

### 2.1 Git Linked Worktree 纯 Go 识别边界

- 仅读取当前目录 `.git` 标记文件（存在且为普通文件而非目录）中的 `gitdir:` 路径；
- 必须同时校验 `<gitdir>/commondir` 存在且指向 `<mainWorktree>/.git`，从而可靠区分 **Git Worktree** 与 **Git Submodule**（后者无 `commondir`）；
- 运行于无 `.git` 的 `distroless` 生产容器或云主机时直接命中优先级 3（`local`），零外部命令调用。

### 2.2 路径锚定范围 (`RuntimePaths.ResolvePath`)

- 保留原样不改写：`:memory:`、`file:...`、含 `://` 或 `@tcp(` 的远程 DSN、以及绝对路径；
- 以下相对路径统一锚定至 `DataRoot`：
  - `.env`、`DATABASE_URL`、`DB_LOCAL_PATH`、`STORAGE_DIR`、`AUDIT_LOG_FILE`、`PROMPT_PLAZA_FILE`、`DEBUG_TOOL_LOG`；
  - `data/videos/`（[video_handler.go](../../../internal/handler/video_handler.go)、[meta_muse_provider.go](../../../internal/provider/meta_muse_provider.go)、[tiered_storage.go](../../../internal/storage/tiered_storage.go)）；
  - 历史根路径凭据文件（`access_tokens.txt`、`refresh_tokens.txt`、`session_tokens.txt`、`free_tokens.txt`、`kami_accounts.txt`、`proxies.txt`、`account_proxies.txt`、`banned_accounts.txt`、`disabled_accounts.txt`、`grok_accounts.txt`）。
- 必须在 `config.Load()` 之后通过 `cfg.ApplyRuntimePaths(rp)` 锚定（并在数据库系统配置热加载后再次锚定），保持 `config.Load()` 默认返回字符串不变。

---

## 3. 零 CGO 内核级单实例锁 (`internal/config/instance_lock*.go`)

- 锁文件位置：`<DataRoot>/data/.instance.lock`（已加入 `.gitignore`）。
- 实现方式（零 CGO，进程崩溃或强杀时内核自动释放，无僵尸锁）：
  - **Windows**：`golang.org/x/sys/windows` `LockFileEx` 非阻塞排他锁（在偏移量 `0x7FFFFFF0` 加 1 字节哨兵锁，保证竞争方仍可无阻塞读取文件开头的 JSON 占用信息）。
  - **Unix/Linux/macOS**：`golang.org/x/sys/unix` `Flock(LOCK_EX | LOCK_NB)`。
- 锁文件内容：JSON 记录 `pid`、`worktree`、`data_root`、`port`、`started_at`。
- 冲突策略：
  - 默认快速失败并提示占用进程信息，建议停旧实例（`make stop`）或切 `AI_WEB_FREE_ISOLATED=true`（`make dev-sandbox`）；
  - 应急放行：设置 `AI_WEB_FREE_ALLOW_SHARED_WRITE=true` 时跳过排他锁校验并打印告警日志。

---

## 4. 健康监控可观测性 (`/admin/api/v1/system/status`)

- `ServerStatusReport.runtime_paths` 返回 `{work_dir, data_root, main_worktree, source, is_worktree, lock_file}`；
- `storage_engine` 子系统的 `meta` 与 `detail` 在 `worktree_fallback` / `isolated` / `env_home` 模式下显式标注 `data_root` 与 `data_source`。

---

## 5. 开发脚本与工作流 (`scripts/dev/` & `Makefile`)

1. **`make worktree-init`**（`scripts/dev/worktree_init.{ps1,sh}`，`make dev` 自动前置调用）：
   - 打印当前 `WorkDir`、`MainWorktree` 与 `DataMode`；
   - 对比当前与主工作树 `web/package-lock.json` SHA-256：一致且主工作树已有 `web/node_modules` 时，Windows 创建 NTFS Junction、Unix 创建 Symlink 秒级复用；锁文件变更时仅安全解绑联接点（Windows 使用 `[System.IO.Directory]::Delete($path, $false)`）后独立执行 `npm ci`。
2. **`make dev-sandbox`**：以 `AI_WEB_FREE_ISOLATED=true` 启动纯空库独立沙盒。
3. **`make worktree-snapshot`**：按需从主工作树拷贝 `data/ai-web-free.db`（含 WAL/SHM）至当前 worktree，并生成屏蔽 `DATABASE_URL`（改为本地 SQLite）、`DB_MATERIALIZE_ENABLED=false`、七牛云与 Cloudflare Tunnel 写凭证的安全离线 `.env`。
