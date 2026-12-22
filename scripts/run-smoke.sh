#!/usr/bin/env bash
# 在动态空闲端口上运行对接真实编译版 Go ello-server + 本地 MockOpenAIServer 的全量 Playwright E2E，避免多 Worktree 并行抢端口。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

if [[ -z "${ELLO_SMOKE_APP_PORT:-}" ]]; then
  export ELLO_SMOKE_APP_PORT="$(node "$SCRIPT_DIR/free-port.mjs" 1)"
fi

cd "$REPO_ROOT"
exec pnpm --dir client --filter @ello/app e2e "$@"
