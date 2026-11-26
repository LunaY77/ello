#!/usr/bin/env bash
# 在动态空闲端口上运行前端 Playwright 冒烟测试（app-smoke），避免多 Worker 并行抢端口。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

if [[ -z "${ELLO_SMOKE_APP_PORT:-}" || -z "${ELLO_SMOKE_SHELL_PORT:-}" ]]; then
  ports=()
  while IFS= read -r p; do
    ports+=("$p")
  done < <(python3 "$SCRIPT_DIR/free-port.py" 2)
  export ELLO_SMOKE_APP_PORT="${ELLO_SMOKE_APP_PORT:-${ports[0]}}"
  export ELLO_SMOKE_SHELL_PORT="${ELLO_SMOKE_SHELL_PORT:-${ports[1]}}"
fi

cd "$REPO_ROOT"
exec pnpm --dir client --filter @ello/app e2e "$@"
