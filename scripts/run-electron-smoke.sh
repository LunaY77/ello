#!/usr/bin/env bash
# 真实 Electron 打包产物（file://.../app/dist/index.html）+ 真实 Python ello serve 一键冒烟门禁：
# - 零外部 LLM 费用，临时 ELLO_HOME + 临时 user-data-dir + 动态非 8765 端口；
# - 不启动 Vite DevServer，直接验证打包产物零白屏、零 ERR_FILE_NOT_FOUND、零 CORS、零 Keychain 弹窗、主进程代理直连；
# - 无论成败用 trap 彻底清理全部子进程与临时目录，不留孤儿进程。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

SMOKE_TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/ello-electron-smoke.XXXXXX")"
ELLO_HOME_DIR="$SMOKE_TMP_DIR/ello"
USER_HOME_DIR="$SMOKE_TMP_DIR/user"
USER_DATA_DIR="$SMOKE_TMP_DIR/electron-user-data"
SERVER_LOG="$SMOKE_TMP_DIR/ello-serve.log"
SERVER_PID=""

cleanup() {
  local exit_code=$?
  trap - EXIT INT TERM

  if [[ -n "$SERVER_PID" ]]; then
    # 终止整个 ello serve 进程组（uv run + python 子进程）
    if kill -0 "-$SERVER_PID" 2>/dev/null; then
      kill -TERM "-$SERVER_PID" 2>/dev/null || true
      local waited=0
      while kill -0 "-$SERVER_PID" 2>/dev/null && [[ $waited -lt 50 ]]; do
        sleep 0.1
        waited=$((waited + 1))
      done
      if kill -0 "-$SERVER_PID" 2>/dev/null; then
        kill -KILL "-$SERVER_PID" 2>/dev/null || true
      fi
    elif kill -0 "$SERVER_PID" 2>/dev/null; then
      kill -TERM "$SERVER_PID" 2>/dev/null || true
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

# 1. 分配动态非 8765 空闲端口，顺带验证 [api].port 自动发现
SHELL_PORT=""
for _ in 1 2 3 4 5; do
  candidate="$(python3 "$SCRIPT_DIR/free-port.py" 1)"
  if [[ "$candidate" != "8765" ]]; then
    SHELL_PORT="$candidate"
    break
  fi
done
if [[ -z "$SHELL_PORT" ]]; then
  echo "错误：无法分配非 8765 空闲端口" >&2
  exit 1
fi

# 2. 写入零外部模型调用的临时 config.toml（刻意不放行 CORS，强制验证主进程 DesktopApiProxy 绕过 CORS）
cat > "$ELLO_HOME_DIR/config.toml" <<EOF
[models.roles]
primary = "smoke"

[models.profiles.smoke]
api_model = "smoke-noop"
base_url = "http://127.0.0.1:9/v1"
api_key_env = "ELLO_SMOKE_DUMMY_KEY"
context_window = 128000

[api]
port = ${SHELL_PORT}
EOF
chmod 600 "$ELLO_HOME_DIR/config.toml"

# 3. 构建最新 @ello/desktop-electron 与 @ello/app 生产产物（绝不起 Vite DevServer）
cd "$REPO_ROOT"
pnpm --dir client --filter @ello/desktop-electron build
pnpm --dir client --filter @ello/app build

# 4. 在独立进程组启动真实 ello serve（保留宿主 uv 缓存路径避免重复下载）
UV_CACHE_DIR_RESOLVED="${UV_CACHE_DIR:-$(uv cache dir)}"
UV_PYTHON_DIR_RESOLVED="${UV_PYTHON_INSTALL_DIR:-$(uv python dir)}"

env \
  -u ELLO_API_TOKEN \
  -u ELLO_LIVE_API_KEY \
  -u OPENAI_API_KEY \
  -u ANTHROPIC_API_KEY \
  -u GEMINI_API_KEY \
  ELLO_HOME="$ELLO_HOME_DIR" \
  HOME="$USER_HOME_DIR" \
  UV_CACHE_DIR="$UV_CACHE_DIR_RESOLVED" \
  UV_PYTHON_INSTALL_DIR="$UV_PYTHON_DIR_RESOLVED" \
  ELLO_SMOKE_DUMMY_KEY="smoke-no-network-call" \
  python3 -c '
import os, sys
os.setsid()
os.execvp(sys.argv[1], sys.argv[1:])
' uv run --directory "$REPO_ROOT/python" ello serve \
  > /dev/null 2> "$SERVER_LOG" \
  < /dev/null &
SERVER_PID=$!

# 5. 等待 api.token 落盘且 /v1/health 返回 200
DEADLINE=$((SECONDS + 45))
READY=0
while [[ $SECONDS -lt $DEADLINE ]]; do
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    echo "错误：ello serve 提前退出，日志如下：" >&2
    cat "$SERVER_LOG" >&2 || true
    exit 1
  fi
  if [[ -f "$ELLO_HOME_DIR/run/api.token" ]]; then
    TOKEN="$(tr -d '\r\n' < "$ELLO_HOME_DIR/run/api.token")"
    if [[ -n "$TOKEN" ]] && curl -fsS -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:${SHELL_PORT}/v1/health" > /dev/null 2>&1; then
      READY=1
      break
    fi
  fi
  sleep 0.25
done

if [[ "$READY" -ne 1 ]]; then
  echo "错误：ello serve 在超时时间内未就绪（port=${SHELL_PORT}），日志如下：" >&2
  cat "$SERVER_LOG" >&2 || true
  exit 1
fi

# 6. 运行真 Electron 打包直启 Playwright 冒烟用例
export ELLO_ELECTRON_SMOKE_HOME="$ELLO_HOME_DIR"
export ELLO_ELECTRON_SMOKE_PORT="$SHELL_PORT"
export ELLO_ELECTRON_SMOKE_USER_DATA_DIR="$USER_DATA_DIR"

pnpm --dir client --filter @ello/app exec playwright test --config=playwright.electron.config.ts "$@"
