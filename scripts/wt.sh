#!/usr/bin/env bash
# 管理 ../worktrees/<name> 下的隔离开发 Worktree（支持 macOS APFS 写时复制秒级复用依赖）。
# 用法：
#   scripts/wt.sh create <branch> [base]
#   scripts/wt.sh clean <branch-or-dir>
#   scripts/wt.sh list
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
WT_BASE="$(cd "$REPO_ROOT/.." && pwd)/worktrees"

cmd="${1:-}"
case "$cmd" in
  create)
    branch="${2:?请指定分支名，例如 feat/12-qq-connector}"
    base="${3:-master}"
    dir_slug="${branch#*/}"
    dir_slug="${dir_slug//\//-}"
    target="$WT_BASE/$dir_slug"
    mkdir -p "$WT_BASE"
    git -C "$REPO_ROOT" worktree add -b "$branch" "$target" "$base"
    (cd "$target/python" && uv sync --locked --quiet)
    if [[ -d "$target/client" ]]; then
      pnpm --dir "$target/client" install --frozen-lockfile --prefer-offline >/dev/null
    fi
    echo "$target"
    ;;
  clean)
    arg="${2:?请指定分支名或 worktree 目录名}"
    dir_slug="${arg#*/}"
    dir_slug="${dir_slug//\//-}"
    target="$WT_BASE/$dir_slug"
    if [[ -d "$target" ]]; then
      git -C "$REPO_ROOT" worktree remove "$target"
    fi
    git -C "$REPO_ROOT" branch -d "$arg" 2>/dev/null || true
    ;;
  list)
    git -C "$REPO_ROOT" worktree list
    ;;
  *)
    echo "用法: scripts/wt.sh {create <branch> [base]|clean <branch-or-dir>|list}" >&2
    exit 2
    ;;
esac
