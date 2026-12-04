#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"

sha256_file() {
    local file="$1"
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$file" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$file" | awk '{print $1}'
    else
        echo ""
    fi
}

install_web_deps() {
    local web_dir="$1"
    local lock_file="$2"
    if [ -f "$lock_file" ]; then
        echo ">> [worktree-init] 执行 npm ci 安装前端依赖..."
        (cd "$web_dir" && npm ci)
    else
        echo ">> [worktree-init] 执行 npm install 安装前端依赖..."
        (cd "$web_dir" && npm install)
    fi
}

MAIN_WORKTREE=""
if COMMON_DIR="$(git -C "$ROOT_DIR" rev-parse --git-common-dir 2>/dev/null || true)" && [ -n "$COMMON_DIR" ]; then
    if [[ "$COMMON_DIR" != /* ]]; then
        COMMON_DIR="$ROOT_DIR/$COMMON_DIR"
    fi
    if [ -d "$COMMON_DIR" ]; then
        COMMON_ABS="$(cd "$COMMON_DIR" && pwd)"
        MAIN_WORKTREE="$(dirname "$COMMON_ABS")"
    fi
fi

IS_WORKTREE=0
if [ -n "$MAIN_WORKTREE" ] && [ "$MAIN_WORKTREE" != "$ROOT_DIR" ]; then
    IS_WORKTREE=1
fi

DATA_MODE="local (当前目录)"
case "${AI_WEB_FREE_ISOLATED:-}" in
    true|TRUE|1|yes|YES)
        DATA_MODE="isolated (纯净独立沙盒，不读取主仓 .env/data)"
        ;;
    *)
        if [ -n "${AI_WEB_FREE_HOME:-}" ]; then
            DATA_MODE="env_home (${AI_WEB_FREE_HOME})"
        elif [ "$IS_WORKTREE" -eq 1 ]; then
            if [ -f "$ROOT_DIR/.env" ]; then
                DATA_MODE="local (当前 worktree 存在独立 .env)"
            elif [ -f "$MAIN_WORKTREE/.env" ] || [ -f "$MAIN_WORKTREE/data/ai-web-free.db" ] || [ -d "$MAIN_WORKTREE/data/storage" ]; then
                DATA_MODE="worktree_fallback (自动复用主工作树: $MAIN_WORKTREE)"
            fi
        fi
        ;;
esac

echo ">> [worktree-init] WorkDir     : $ROOT_DIR"
if [ "$IS_WORKTREE" -eq 1 ]; then
    echo ">> [worktree-init] MainWorktree: $MAIN_WORKTREE"
fi
echo ">> [worktree-init] DataMode    : $DATA_MODE"

WEB_DIR="$ROOT_DIR/web"
NM_PATH="$WEB_DIR/node_modules"
LOCK_PATH="$WEB_DIR/package-lock.json"
HASH_MARKER="$WEB_DIR/.worktree-node-modules.lockhash"

if [ "$IS_WORKTREE" -eq 1 ]; then
    MAIN_NM_PATH="$MAIN_WORKTREE/web/node_modules"
    MAIN_LOCK_PATH="$MAIN_WORKTREE/web/package-lock.json"
    if [ -d "$MAIN_NM_PATH" ] && [ -f "$LOCK_PATH" ] && [ -f "$MAIN_LOCK_PATH" ]; then
        CUR_HASH="$(sha256_file "$LOCK_PATH")"
        MAIN_HASH="$(sha256_file "$MAIN_LOCK_PATH")"
        if [ -n "$CUR_HASH" ] && [ "$CUR_HASH" = "$MAIN_HASH" ]; then
            if [ ! -e "$NM_PATH" ] && [ ! -L "$NM_PATH" ]; then
                ln -s "$MAIN_NM_PATH" "$NM_PATH"
                printf '%s\n' "$CUR_HASH" > "$HASH_MARKER"
                echo ">> [worktree-init] package-lock.json 哈希一致 (${CUR_HASH:0:12})，已创建 Symlink 复用主工作树 web/node_modules"
            elif [ -L "$NM_PATH" ]; then
                printf '%s\n' "$CUR_HASH" > "$HASH_MARKER"
                echo ">> [worktree-init] 复用现有 web/node_modules Symlink（lock 哈希一致: ${CUR_HASH:0:12}）"
            else
                echo ">> [worktree-init] 当前 worktree 已存在独立 web/node_modules，保持原样"
            fi
            exit 0
        fi

        echo ">> [worktree-init] 检测到 package-lock.json 哈希不一致，切换为当前 worktree 独立安装"
        if [ -L "$NM_PATH" ]; then
            rm "$NM_PATH"
        fi
        rm -f "$HASH_MARKER"
        if [ ! -d "$NM_PATH" ]; then
            install_web_deps "$WEB_DIR" "$LOCK_PATH"
        fi
        exit 0
    fi
fi

if [ ! -d "$NM_PATH" ] && [ ! -L "$NM_PATH" ]; then
    install_web_deps "$WEB_DIR" "$LOCK_PATH"
else
    echo ">> [worktree-init] web/node_modules 已就绪"
fi
