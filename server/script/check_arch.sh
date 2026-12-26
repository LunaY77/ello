#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SERVER_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
REPO_ROOT="$(cd "${SERVER_DIR}/.." && pwd)"

cd "${SERVER_DIR}"
go run ./cmd/archcheck
(cd "${REPO_ROOT}/cli" && go run ./tools/skillgen --check)
if command -v golangci-lint >/dev/null 2>&1; then
  FMT_DIFF="$(golangci-lint fmt --diff ./...)"
  if [[ -n "${FMT_DIFF}" ]]; then
    echo "${FMT_DIFF}"
    exit 1
  fi
  CLI_FMT_DIFF="$(cd "${REPO_ROOT}/cli" && golangci-lint fmt --diff ./...)"
  if [[ -n "${CLI_FMT_DIFF}" ]]; then
    echo "${CLI_FMT_DIFF}"
    exit 1
  fi
fi
