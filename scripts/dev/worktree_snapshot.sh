#!/usr/bin/env bash
set -euo pipefail

FORCE=0
for arg in "$@"; do
    case "$arg" in
        --force|-f)
            FORCE=1
            ;;
    esac
done

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"

COMMON_DIR="$(git -C "$ROOT_DIR" rev-parse --git-common-dir 2>/dev/null || true)"
if [ -z "$COMMON_DIR" ]; then
    echo "❌ 未检测到有效的 Git 仓库，无法定位主 worktree" >&2
    exit 1
fi
if [[ "$COMMON_DIR" != /* ]]; then
    COMMON_DIR="$ROOT_DIR/$COMMON_DIR"
fi
MAIN_WORKTREE="$(dirname "$(cd "$COMMON_DIR" && pwd)")"

if [ "$ROOT_DIR" = "$MAIN_WORKTREE" ]; then
    echo "❌ 当前已位于主工作树 ($MAIN_WORKTREE)，无需生成 worktree 离线快照" >&2
    exit 1
fi

SRC_DB="$MAIN_WORKTREE/data/ai-web-free.db"
if [ ! -f "$SRC_DB" ]; then
    echo "❌ 主工作树不存在 SQLite 数据库: $SRC_DB" >&2
    exit 1
fi

DST_DATA_DIR="$ROOT_DIR/data"
DST_DB="$DST_DATA_DIR/ai-web-free.db"
DST_ENV="$ROOT_DIR/.env"

if [ -f "$DST_DB" ] && [ "$FORCE" -ne 1 ]; then
    echo "❌ 目标数据库已存在 ($DST_DB)。如需覆盖，请传入 --force" >&2
    exit 1
fi

mkdir -p "$DST_DATA_DIR"
for suffix in "" "-wal" "-shm"; do
    rm -f "${DST_DB}${suffix}"
    if [ -f "${SRC_DB}${suffix}" ]; then
        cp "${SRC_DB}${suffix}" "${DST_DB}${suffix}"
    fi
done

if [ -f "$DST_ENV" ]; then
    BAK_ENV="${DST_ENV}.bak.$(date +%Y%m%d%H%M%S)"
    mv "$DST_ENV" "$BAK_ENV"
    echo ">> [worktree-snapshot] 已备份原有 .env 至 $BAK_ENV"
fi

SRC_ENV="$MAIN_WORKTREE/.env"
{
    echo "# 由 scripts/dev/worktree_snapshot.sh 生成的本地离线隔离配置（安全屏蔽云端数据库与存储写凭证）"
    echo "# 来源主工作树: $MAIN_WORKTREE"
    echo ""
    if [ -f "$SRC_ENV" ]; then
        while IFS= read -r line || [ -n "$line" ]; do
            line="${line%$'\r'}"
            case "$line" in
                SERVER_HOST=*|SERVER_PORT=*|APP_PROFILE=*|ADMIN_TOKEN=*|GATEWAY_KEY_SECRET=*|STREAM_MODE=*|TOOL_CALLING_ENABLED=*)
                    printf '%s\n' "$line"
                    ;;
            esac
        done < "$SRC_ENV"
    fi
    echo ""
    echo "# 强制本地离线 SQLite，禁用云端同步与外网穿透"
    echo "DATABASE_URL=data/ai-web-free.db"
    echo "DB_MATERIALIZE_ENABLED=false"
    echo "DB_LOCAL_PATH=data/ai-web-free.db"
    echo "STORAGE_DIR=data/storage"
    echo "QINIU_ACCESS_KEY="
    echo "QINIU_SECRET_KEY="
    echo "CF_TUNNEL_TOKEN="
    echo "CLASH_SUB_URL="
} > "$DST_ENV"

echo ">> [worktree-snapshot] 已拷贝离线 SQLite 快照至 $DST_DB"
echo ">> [worktree-snapshot] 已生成安全离线配置文件 $DST_ENV（DataSource 将切换为 local，不会回退或写入云端）"
