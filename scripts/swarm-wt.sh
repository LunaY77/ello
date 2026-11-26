#!/usr/bin/env bash
# 当从外层非 Git 目录打开 AGY 时，为 Swarm 并发 Worker 管理 ../wt/<name> 隔离 worktree。
# 用法：
#   scripts/swarm-wt.sh create <branch> [base]
#   scripts/swarm-wt.sh remove <branch>
#   scripts/swarm-wt.sh list
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
WT_BASE="$(cd "$REPO_ROOT/.." && pwd)/wt"

cmd="${1:-}"
case "$cmd" in
  create)
    branch="${2:?请指定分支名}"
    base="${3:-HEAD}"
    safe_dir="${branch//\//-}"
    target="$WT_BASE/$safe_dir"
    mkdir -p "$WT_BASE"
    git -C "$REPO_ROOT" worktree add -b "$branch" "$target" "$base"
    echo "$target"
    ;;
  remove)
    branch="${2:?请指定分支名}"
    safe_dir="${branch//\//-}"
    target="$WT_BASE/$safe_dir"
    git -C "$REPO_ROOT" worktree remove "$target"
    git -C "$REPO_ROOT" branch -d "$branch" 2>/dev/null || true
    ;;
  list)
    git -C "$REPO_ROOT" worktree list
    ;;
  *)
    echo "用法: scripts/swarm-wt.sh {create <branch> [base]|remove <branch>|list}" >&2
    exit 2
    ;;
esac
