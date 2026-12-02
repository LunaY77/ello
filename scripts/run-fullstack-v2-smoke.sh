#!/usr/bin/env bash
# 真实 Python ControlPlaneV2 全栈冒烟测试（零模型 API 消耗、独立临时 ELLO_HOME、动态空闲端口）。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

if [[ -z "${ELLO_FULLSTACK_APP_PORT:-}" || -z "${ELLO_FULLSTACK_SHELL_PORT:-}" ]]; then
  ports=()
  while IFS= read -r p; do
    ports+=("$p")
  done < <(python3 "$SCRIPT_DIR/free-port.py" 2)
  export ELLO_FULLSTACK_APP_PORT="${ELLO_FULLSTACK_APP_PORT:-${ports[0]}}"
  export ELLO_FULLSTACK_SHELL_PORT="${ELLO_FULLSTACK_SHELL_PORT:-${ports[1]}}"
fi

cd "$REPO_ROOT"
exec pnpm --dir client --filter @ello/app exec playwright test --config=playwright.fullstack.config.ts "$@"
