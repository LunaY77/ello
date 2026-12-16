#!/usr/bin/env bash
# Build Ello's 3 physically decoupled Go binaries (ello-server, ello, ello-node)
# with CGO_ENABLED=0, -trimpath, and -ldflags="-s -w" (strictly NO UPX).
#
# Usage:
#   server/script/build.sh [options]
#
# Options:
#   --target <os/arch>   Target platform (repeatable): linux/amd64, darwin/amd64,
#                        darwin/arm64, windows/amd64. Defaults to host os/arch.
#   --all                Build all 4 standard targets (linux/amd64, darwin/amd64,
#                        darwin/arm64, windows/amd64).
#   --universal          Combine darwin/amd64 and darwin/arm64 via lipo (macOS only).
#   --winres             Invoke go-winres metadata embedding for windows/amd64 if
#                        go-winres and server/cmd/<bin>/winres/winres.json exist.
#   --stage-electron     Stage ONLY ello-server and ello (never ello-node) into
#                        client/packages/desktop-electron/resources/bin/<os>-<arch>/.
#   --out-dir <path>     Output root directory (default: <repo>/dist/bin).
#   --version <semver>   Inject main.Version via ldflags (default: 0.1.0).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SERVER_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
REPO_ROOT="$(cd "${SERVER_DIR}/.." && pwd)"
CLI_DIR="${REPO_ROOT}/cli"
OUT_ROOT="${REPO_ROOT}/dist/bin"
ELECTRON_BIN_ROOT="${REPO_ROOT}/client/packages/desktop-electron/resources/bin"
VERSION="${ELLO_BUILD_VERSION:-0.1.0}"

TARGETS=()
BUILD_ALL=0
BUILD_UNIVERSAL=0
USE_WINRES="${ELLO_USE_WINRES:-0}"
STAGE_ELECTRON=0

usage() {
  cat >&2 <<'EOF'
Usage: server/script/build.sh [--target <os/arch>]... [--all] [--universal] [--winres] [--stage-electron] [--out-dir <dir>] [--version <ver>]
Supported targets: linux/amd64, darwin/amd64, darwin/arm64, windows/amd64
EOF
  exit 2
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --target)
      [[ $# -ge 2 ]] || usage
      TARGETS+=("$2")
      shift 2
      ;;
    --all)
      BUILD_ALL=1
      shift
      ;;
    --universal)
      BUILD_UNIVERSAL=1
      shift
      ;;
    --winres)
      USE_WINRES=1
      shift
      ;;
    --stage-electron)
      STAGE_ELECTRON=1
      shift
      ;;
    --out-dir)
      [[ $# -ge 2 ]] || usage
      OUT_ROOT="$2"
      shift 2
      ;;
    --version)
      [[ $# -ge 2 ]] || usage
      VERSION="$2"
      shift 2
      ;;
    -h|--help)
      usage
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage
      ;;
  esac
done

if [[ "${BUILD_ALL}" -eq 1 ]]; then
  TARGETS=("linux/amd64" "darwin/amd64" "darwin/arm64" "windows/amd64")
elif [[ "${#TARGETS[@]}" -eq 0 ]]; then
  HOST_OS="$(go env GOOS)"
  HOST_ARCH="$(go env GOARCH)"
  TARGETS=("${HOST_OS}/${HOST_ARCH}")
fi

# Normalize OUT_ROOT to an absolute path before subshells cd into server/ or cli/.
mkdir -p "${OUT_ROOT}"
OUT_ROOT="$(cd "${OUT_ROOT}" && pwd)"

if [[ "${BUILD_UNIVERSAL}" -eq 1 ]]; then
  has_amd64=0
  has_arm64=0
  for t in "${TARGETS[@]}"; do
    [[ "$t" == "darwin/amd64" ]] && has_amd64=1
    [[ "$t" == "darwin/arm64" ]] && has_arm64=1
  done
  [[ "${has_amd64}" -eq 1 ]] || TARGETS+=("darwin/amd64")
  [[ "${has_arm64}" -eq 1 ]] || TARGETS+=("darwin/arm64")
fi

# Verify Electron platform directory naming matches process.platform-process.arch.
electron_platform_dir() {
  local goos="$1"
  local goarch="$2"
  local node_os="${goos}"
  local node_arch="${goarch}"
  case "${goos}" in
    windows) node_os="win32" ;;
    darwin)  node_os="darwin" ;;
    linux)   node_os="linux" ;;
  esac
  case "${goarch}" in
    amd64) node_arch="x64" ;;
    arm64) node_arch="arm64" ;;
  esac
  printf '%s-%s\n' "${node_os}" "${node_arch}"
}

maybe_prepare_winres() {
  local pkg_dir="$1"
  local goarch="$2"
  if [[ "${USE_WINRES}" != "1" ]]; then
    return 0
  fi
  if [[ ! -f "${pkg_dir}/winres/winres.json" ]]; then
    return 0
  fi
  if ! command -v go-winres >/dev/null 2>&1; then
    echo "[build.sh] --winres requested but go-winres is not installed; skipping resource embedding for ${pkg_dir}" >&2
    return 0
  fi
  (cd "${pkg_dir}" && go-winres make --arch "${goarch}")
}

cleanup_winres_syso() {
  local pkg_dir="$1"
  rm -f "${pkg_dir}"/rsrc_windows_*.syso
}

build_target() {
  local target="$1"
  local goos="${target%%/*}"
  local goarch="${target#*/}"
  if [[ "${goos}" == "${goarch}" || -z "${goos}" || -z "${goarch}" ]]; then
    echo "Invalid target '${target}'; expected <os>/<arch>" >&2
    exit 2
  fi

  local ext=""
  if [[ "${goos}" == "windows" ]]; then
    ext=".exe"
  fi

  local out_dir="${OUT_ROOT}/${goos}-${goarch}"
  mkdir -p "${out_dir}"

  local ldflags="-s -w -X main.Version=${VERSION}"
  echo "[build.sh] Building ${goos}/${goarch} -> ${out_dir}"

  if [[ "${goos}" == "windows" ]]; then
    maybe_prepare_winres "${SERVER_DIR}/cmd/ello-server" "${goarch}"
    maybe_prepare_winres "${CLI_DIR}/cmd/ello" "${goarch}"
    maybe_prepare_winres "${SERVER_DIR}/cmd/ello-node" "${goarch}"
  fi

  (
    cd "${SERVER_DIR}"
    CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" \
      go build -trimpath -ldflags="${ldflags}" -o "${out_dir}/ello-server${ext}" ./cmd/ello-server
    CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" \
      go build -trimpath -ldflags="${ldflags}" -o "${out_dir}/ello-node${ext}" ./cmd/ello-node
  )

  (
    cd "${CLI_DIR}"
    CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" \
      go build -trimpath -ldflags="${ldflags}" -o "${out_dir}/ello${ext}" ./cmd/ello
  )

  if [[ "${goos}" == "windows" ]]; then
    cleanup_winres_syso "${SERVER_DIR}/cmd/ello-server"
    cleanup_winres_syso "${CLI_DIR}/cmd/ello"
    cleanup_winres_syso "${SERVER_DIR}/cmd/ello-node"
  fi

  if [[ "${STAGE_ELECTRON}" -eq 1 ]]; then
    local stage_subdir
    stage_subdir="$(electron_platform_dir "${goos}" "${goarch}")"
    local stage_dir="${ELECTRON_BIN_ROOT}/${stage_subdir}"
    mkdir -p "${stage_dir}"
    # Electron extraResources bundles ONLY ello-server and ello (never ello-node).
    cp -f "${out_dir}/ello-server${ext}" "${stage_dir}/ello-server${ext}"
    cp -f "${out_dir}/ello${ext}" "${stage_dir}/ello${ext}"
    rm -f "${stage_dir}/ello-node${ext}"
    echo "[build.sh] Staged Electron binaries (ello-server, ello) -> ${stage_dir}"
  fi
}

for target in "${TARGETS[@]}"; do
  build_target "${target}"
done

if [[ "${BUILD_UNIVERSAL}" -eq 1 ]]; then
  if ! command -v lipo >/dev/null 2>&1; then
    echo "[build.sh] --universal requires macOS lipo in PATH" >&2
    exit 1
  fi
  univ_dir="${OUT_ROOT}/darwin-universal"
  mkdir -p "${univ_dir}"
  for bin in ello-server ello ello-node; do
    lipo -create \
      "${OUT_ROOT}/darwin-amd64/${bin}" \
      "${OUT_ROOT}/darwin-arm64/${bin}" \
      -output "${univ_dir}/${bin}"
    chmod 0755 "${univ_dir}/${bin}"
  done
  echo "[build.sh] Created universal macOS binaries -> ${univ_dir}"
  if [[ "${STAGE_ELECTRON}" -eq 1 ]]; then
    stage_univ="${ELECTRON_BIN_ROOT}/darwin-universal"
    mkdir -p "${stage_univ}"
    cp -f "${univ_dir}/ello-server" "${stage_univ}/ello-server"
    cp -f "${univ_dir}/ello" "${stage_univ}/ello"
    rm -f "${stage_univ}/ello-node"
    echo "[build.sh] Staged universal Electron binaries -> ${stage_univ}"
  fi
fi

echo "[build.sh] Completed successfully."
