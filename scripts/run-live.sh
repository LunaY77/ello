#!/usr/bin/env bash
# 黑盒执行 Ello live 测试：自动跨 worktree/share 寻址 .env.live、分配独立空闲端口、脱敏输出。
# 用法：
#   scripts/run-live.sh app-live [playwright 参数...]
#   scripts/run-live.sh go-e2e [playwright 参数...]
set -euo pipefail

usage() {
  echo "用法: scripts/run-live.sh {app-live|go-e2e} [args...]" >&2
  exit 2
}

[[ $# -ge 1 ]] || usage
MODE="$1"
shift

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

find_env_file() {
  if [[ -f "$REPO_ROOT/.env.live" ]]; then
    printf '%s\n' "$REPO_ROOT/.env.live"
    return 0
  fi
  local common_dir
  if common_dir="$(git -C "$REPO_ROOT" rev-parse --git-common-dir 2>/dev/null)"; then
    if [[ "$common_dir" != /* ]]; then
      common_dir="$(cd "$REPO_ROOT/$common_dir" && pwd)"
    fi
    local main_root
    main_root="$(cd "$common_dir/.." && pwd)"
    if [[ -f "$main_root/.env.live" ]]; then
      printf '%s\n' "$main_root/.env.live"
      return 0
    fi
  fi
  return 1
}

if ENV_FILE="$(find_env_file)"; then
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line#"${line%%[![:space:]]*}"}"
    [[ -z "$line" || "$line" == \#* ]] && continue
    [[ "$line" == export\ * ]] && line="${line#export }"
    [[ "$line" == *=* ]] || continue
    key="${line%%=*}"
    key="${key%"${key##*[![:space:]]}"}"
    val="${line#*=}"
    val="${val#"${val%%[![:space:]]*}"}"
    val="${val%"${val##*[![:space:]]}"}"
    if [[ "$val" == \"*\" && "$val" == *\" ]]; then
      val="${val:1:${#val}-2}"
    elif [[ "$val" == \'*\' && "$val" == *\' ]]; then
      val="${val:1:${#val}-2}"
    fi
    if [[ -z "${!key+x}" ]]; then
      export "$key=$val"
    fi
  done < "$ENV_FILE"
fi

if [[ -z "${ELLO_LIVE_API_KEY:-}" && -n "${ELLO_LIVE_API_KEY_ENV:-}" ]]; then
  indirect_name="${ELLO_LIVE_API_KEY_ENV}"
  if [[ -n "${!indirect_name:-}" ]]; then
    export ELLO_LIVE_API_KEY="${!indirect_name}"
  fi
fi

if [[ -z "${ELLO_LIVE_API_KEY:-}" && -n "${ELLO_LIVE_KEY:-}" ]]; then
  export ELLO_LIVE_API_KEY="$ELLO_LIVE_KEY"
fi
if [[ -z "${ELLO_LIVE_KEY:-}" && -n "${ELLO_LIVE_API_KEY:-}" ]]; then
  export ELLO_LIVE_KEY="$ELLO_LIVE_API_KEY"
fi

redact_stream() {
  node -e '
const keys = [
  process.env.ELLO_LIVE_API_KEY || "",
  process.env.GEMINI_API_KEY || "",
  process.env.DEEPSEEK_API_KEY || "",
  process.env.OPENAI_API_KEY || "",
  process.env.ANTHROPIC_API_KEY || "",
].filter((k) => k.length >= 6);
const skRe = /sk-[A-Za-z0-9_-]+/g;
const aizaRe = /AIza[A-Za-z0-9_-]+/g;
process.stdin.setEncoding("utf8");
process.stdin.on("data", (chunk) => {
  let out = chunk.replace(skRe, "sk-***").replace(aizaRe, "AIza***");
  for (const key of keys) {
    out = out.split(key).join("***");
  }
  process.stdout.write(out);
});
'
}

cd "$REPO_ROOT"

case "$MODE" in
  app-live)
    if [[ -z "${ELLO_LIVE_API_KEY:-}" ]]; then
      echo "错误：未找到 live test 凭据。请检查 .env.live 或环境变量 ELLO_LIVE_API_KEY / ELLO_LIVE_API_KEY_ENV。" >&2
      exit 2
    fi
    if [[ -z "${ELLO_LIVE_APP_PORT:-}" || -z "${ELLO_LIVE_SHELL_PORT:-}" ]]; then
      ports=()
      while IFS= read -r p; do
        ports+=("$p")
      done < <(node "$SCRIPT_DIR/free-port.mjs" 2)
      export ELLO_LIVE_APP_PORT="${ELLO_LIVE_APP_PORT:-${ports[0]}}"
      export ELLO_LIVE_SHELL_PORT="${ELLO_LIVE_SHELL_PORT:-${ports[1]}}"
    fi
    pnpm --dir client --filter @ello/app e2e:live "$@" 2>&1 | redact_stream
    ;;
  go-e2e)
    if [[ -z "${ELLO_GO_E2E_APP_PORT:-}" ]]; then
      export ELLO_GO_E2E_APP_PORT="$(node "$SCRIPT_DIR/free-port.mjs" 1)"
    fi
    pnpm --dir client --filter @ello/app exec playwright test --config playwright.go-server.config.ts "$@" 2>&1 | redact_stream
    ;;
  *)
    usage
    ;;
esac
