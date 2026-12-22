#!/usr/bin/env bash
# 真实 Electron 打包产物（file://.../app/dist/index.html）+ 编译版 Go ello-server 一键冒烟门禁：
# - 零外部 LLM 费用，临时 ELLO_HOME + 临时 user-data-dir + 动态非 18421 端口；
# - 不启动 Vite DevServer，直接验证打包产物零白屏、零 ERR_FILE_NOT_FOUND、零 CORS、零 Keychain 弹窗、主进程代理直连；
# - 无论成败用 trap 精确按 PID 彻底清理子进程与临时目录，不留孤儿进程。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

SMOKE_TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/ello-electron-smoke.XXXXXX")"
ELLO_HOME_DIR="$SMOKE_TMP_DIR/ello"
USER_HOME_DIR="$SMOKE_TMP_DIR/user"
USER_DATA_DIR="$SMOKE_TMP_DIR/electron-user-data"
READY_FILE="$SMOKE_TMP_DIR/ready.json"
SERVER_LOG="$SMOKE_TMP_DIR/ello-server.log"
SERVER_PID=""

cleanup() {
  local exit_code=$?
  trap - EXIT INT TERM

  if [[ -n "$SERVER_PID" ]]; then
    if kill -0 "$SERVER_PID" 2>/dev/null; then
      kill -TERM "$SERVER_PID" 2>/dev/null || true
      local waited=0
      while kill -0 "$SERVER_PID" 2>/dev/null && [[ $waited -lt 50 ]]; do
        sleep 0.1
        waited=$((waited + 1))
      done
      if kill -0 "$SERVER_PID" 2>/dev/null; then
        kill -KILL "$SERVER_PID" 2>/dev/null || true
      fi
    fi
    wait "$SERVER_PID" 2>/dev/null || true
  fi

  if [[ -d "$SMOKE_TMP_DIR" ]]; then
    rm -rf "$SMOKE_TMP_DIR"
  fi
  exit "$exit_code"
}
trap cleanup EXIT INT TERM

mkdir -p "$ELLO_HOME_DIR" "$USER_HOME_DIR" "$USER_DATA_DIR"

# 1. 分配动态非 18421 空闲端口，顺带验证 [api].port 自动发现
SHELL_PORT=""
for _ in 1 2 3 4 5; do
  candidate="$(node "$SCRIPT_DIR/free-port.mjs" 1)"
  if [[ "$candidate" != "18421" ]]; then
    SHELL_PORT="$candidate"
    break
  fi
done
if [[ -z "$SHELL_PORT" ]]; then
  echo "错误：无法分配非 18421 空闲端口" >&2
  exit 1
fi

# 2. 写入临时 config.toml（记录非 18421 端口，刻意不放行 CORS，强制验证主进程 DesktopApiProxy 绕过 CORS）
cat > "$ELLO_HOME_DIR/config.toml" <<EOF
[api]
port = ${SHELL_PORT}
EOF
chmod 600 "$ELLO_HOME_DIR/config.toml"

# 3. 编译 Go ello-server 与构建最新 @ello/desktop-electron / @ello/app 生产产物（绝不起 Vite DevServer）
cd "$REPO_ROOT"
SERVER_BIN="${ELLO_SERVER_BIN:-}"
if [[ -z "$SERVER_BIN" || ! -x "$SERVER_BIN" ]]; then
  EXT=""
  if [[ "$(go env GOOS)" == "windows" ]]; then
    EXT=".exe"
  fi
  SERVER_BIN="$SMOKE_TMP_DIR/ello-server${EXT}"
  (cd "$REPO_ROOT/server" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$SERVER_BIN" ./cmd/ello-server)
fi

pnpm --dir client --filter @ello/desktop-electron build
pnpm --dir client --filter @ello/app build

# 4. 启动编译版 Go ello-server（隔离 ELLO_HOME 与 HOME/USERPROFILE）
env \
  -u ELLO_API_TOKEN \
  -u ELLO_LIVE_API_KEY \
  -u OPENAI_API_KEY \
  -u ANTHROPIC_API_KEY \
  -u GEMINI_API_KEY \
  ELLO_HOME="$ELLO_HOME_DIR" \
  HOME="$USER_HOME_DIR" \
  USERPROFILE="$USER_HOME_DIR" \
  "$SERVER_BIN" serve \
    --addr "127.0.0.1:${SHELL_PORT}" \
    --internal-addr "127.0.0.1:0" \
    --data-dir "$ELLO_HOME_DIR" \
    --ready-file "$READY_FILE" \
  > /dev/null 2> "$SERVER_LOG" \
  < /dev/null &
SERVER_PID=$!

# 5. 等待 ready-file 与 api.token 落盘且 /v1/health 返回 200
DEADLINE=$((SECONDS + 30))
READY=0
while [[ $SECONDS -lt $DEADLINE ]]; do
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    echo "错误：ello-server 提前退出，日志如下：" >&2
    cat "$SERVER_LOG" >&2 || true
    exit 1
  fi
  if [[ -f "$READY_FILE" && -f "$ELLO_HOME_DIR/api.token" ]]; then
    TOKEN="$(tr -d '\r\n' < "$ELLO_HOME_DIR/api.token")"
    if [[ -n "$TOKEN" ]] && curl -fsS -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:${SHELL_PORT}/v1/health" > /dev/null 2>&1; then
      READY=1
      break
    fi
  fi
  sleep 0.2
done

if [[ "$READY" -ne 1 ]]; then
  echo "错误：ello-server 在超时时间内未就绪（port=${SHELL_PORT}），日志如下：" >&2
  cat "$SERVER_LOG" >&2 || true
  exit 1
fi

# 6. 运行真 Electron 打包直启 Playwright 冒烟用例
export ELLO_ELECTRON_SMOKE_HOME="$ELLO_HOME_DIR"
export ELLO_ELECTRON_SMOKE_PORT="$SHELL_PORT"
export ELLO_ELECTRON_SMOKE_USER_DATA_DIR="$USER_DATA_DIR"

pnpm --dir client --filter @ello/app exec playwright test --config=playwright.electron.config.ts "$@"
