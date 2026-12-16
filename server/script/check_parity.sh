#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SERVER_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

cd "${SERVER_DIR}"
go run ./cmd/paritycheck
go run ./cmd/archcheck
if command -v golangci-lint >/dev/null 2>&1; then
  FMT_DIFF="$(golangci-lint fmt --diff \
    ./biz/pack/... \
    ./biz/app/... \
    ./cmd/ello-server/... \
    ./biz/handler/agentbridge/... \
    ./biz/handler/auth/... \
    ./biz/handler/bot/... \
    ./biz/handler/harness/... \
    ./biz/handler/realtime/... \
    ./biz/handler/session/... \
    ./biz/handler/workspace/... \
    ./biz/handler/workspacert/... \
    ./biz/mw/... \
    ./biz/service/auth/... \
    ./biz/service/bot/... \
    ./biz/service/permission/... \
    ./biz/service/workspace/... \
    ./biz/service/workspacert/... \
    ./biz/dal \
    ./cmd/idlgen/... \
    ./cmd/archcheck/... \
    ./pkg/...)"
  if [[ -n "${FMT_DIFF}" ]]; then
    echo "${FMT_DIFF}"
    exit 1
  fi
fi
