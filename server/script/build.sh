#!/usr/bin/env bash
# Build Ello Go binaries with CGO_ENABLED=0, -trimpath, and full version/commit/build-time
# ldflags metadata injection (strictly NO UPX).
#
# Usage:
#   server/script/build.sh [options]
#
# Options:
#   --target <os/arch>     Target platform (repeatable): linux/amd64, linux/arm64,
#                          darwin/amd64, darwin/arm64, windows/amd64. Defaults to host os/arch.
#   --all                  Build all 5 supported targets (linux/amd64, linux/arm64,
#                          darwin/amd64, darwin/arm64, windows/amd64).
#   --dual-binary          Build strictly ello-server and ello (equivalent to --components server,cli).
#   --components <csv>     Comma-separated components to build (default: server,cli,node;
#                          release packaging uses server,cli).
#   --universal            Combine darwin/amd64 and darwin/arm64 via lipo (macOS only).
#   --stage-electron       Stage ello-server and ello into
#                          client/packages/desktop-electron/resources/bin/<os>-<arch>/.
#   --package-dir <dir>    Package dual-binary release archives (ello-server + ello, LICENSE,
#                          and OS service templates) into <dir>.
#   --out-dir <path>       Output root directory (default: <repo>/dist/bin).
#   --version <ver>        Inject Version via ldflags (default: $ELLO_BUILD_VERSION or 0.1.0).
#   --commit <sha>         Inject Commit via ldflags (default: $ELLO_BUILD_COMMIT or git short SHA).
#   --build-time <iso>     Inject BuildTime via ldflags (default: $ELLO_BUILD_TIME or UTC ISO-8601).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SERVER_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
REPO_ROOT="$(cd "${SERVER_DIR}/.." && pwd)"
CLI_DIR="${REPO_ROOT}/cli"
OUT_ROOT="${REPO_ROOT}/dist/bin"
PACKAGE_DIR=""
ELECTRON_BIN_ROOT="${REPO_ROOT}/client/packages/desktop-electron/resources/bin"

DEFAULT_COMMIT="$(git -C "${REPO_ROOT}" rev-parse --short=12 HEAD 2>/dev/null || printf 'dev')"
DEFAULT_BUILD_TIME="$(date -u +"%Y-%m-%dT%H:%M:%SZ" 2>/dev/null || printf 'unknown')"

VERSION="${ELLO_BUILD_VERSION:-0.1.0}"
COMMIT="${ELLO_BUILD_COMMIT:-${DEFAULT_COMMIT}}"
BUILD_TIME="${ELLO_BUILD_TIME:-${DEFAULT_BUILD_TIME}}"

TARGETS=()
BUILD_ALL=0
BUILD_UNIVERSAL=0
STAGE_ELECTRON=0
BUILD_SERVER=1
BUILD_CLI=1
BUILD_NODE=1

usage() {
  cat >&2 <<'EOF'
Usage: server/script/build.sh [--target <os/arch>]... [--all] [--dual-binary] [--components <csv>] [--universal] [--stage-electron] [--package-dir <dir>] [--out-dir <dir>] [--version <ver>] [--commit <sha>] [--build-time <iso>]
Supported targets: linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64
EOF
  exit 2
}

parse_components() {
  local raw="$1"
  BUILD_SERVER=0
  BUILD_CLI=0
  BUILD_NODE=0
  local IFS=','
  local items=()
  read -r -a items <<< "${raw}"
  if [[ "${#items[@]}" -eq 0 ]]; then
    echo "Empty --components list" >&2
    usage
  fi
  for item in "${items[@]}"; do
    case "${item}" in
      server|ello-server) BUILD_SERVER=1 ;;
      cli|ello)           BUILD_CLI=1 ;;
      node|ello-node)     BUILD_NODE=1 ;;
      *)
        echo "Unsupported component '${item}' in --components (expected server,cli)" >&2
        usage
        ;;
    esac
  done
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
    --dual-binary)
      BUILD_SERVER=1
      BUILD_CLI=1
      BUILD_NODE=0
      shift
      ;;
    --components)
      [[ $# -ge 2 ]] || usage
      parse_components "$2"
      shift 2
      ;;
    --universal)
      BUILD_UNIVERSAL=1
      shift
      ;;
    --stage-electron)
      STAGE_ELECTRON=1
      shift
      ;;
    --package-dir)
      [[ $# -ge 2 ]] || usage
      PACKAGE_DIR="$2"
      shift 2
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
    --commit)
      [[ $# -ge 2 ]] || usage
      COMMIT="$2"
      shift 2
      ;;
    --build-time)
      [[ $# -ge 2 ]] || usage
      BUILD_TIME="$2"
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

if [[ "${STAGE_ELECTRON}" -eq 1 || -n "${PACKAGE_DIR}" ]]; then
  if [[ "${BUILD_SERVER}" -ne 1 || "${BUILD_CLI}" -ne 1 ]]; then
    echo "--stage-electron and --package-dir require both server and cli components" >&2
    exit 2
  fi
fi

if [[ "${BUILD_ALL}" -eq 1 ]]; then
  TARGETS=("linux/amd64" "linux/arm64" "darwin/amd64" "darwin/arm64" "windows/amd64")
elif [[ "${#TARGETS[@]}" -eq 0 ]]; then
  HOST_OS="$(go env GOOS)"
  HOST_ARCH="$(go env GOARCH)"
  TARGETS=("${HOST_OS}/${HOST_ARCH}")
fi

# Normalize output directories to absolute paths before subshells cd into modules.
mkdir -p "${OUT_ROOT}"
OUT_ROOT="$(cd "${OUT_ROOT}" && pwd)"

if [[ -n "${PACKAGE_DIR}" ]]; then
  mkdir -p "${PACKAGE_DIR}"
  PACKAGE_DIR="$(cd "${PACKAGE_DIR}" && pwd)"
fi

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

ARCHIVE_VERSION="${VERSION#v}"
CLI_PKG="github.com/LunaY77/ello/cli/internal/commands"
SERVER_LDFLAGS="-s -w -X main.Version=${VERSION} -X main.Commit=${COMMIT} -X main.BuildTime=${BUILD_TIME}"
CLI_LDFLAGS="-s -w -X ${CLI_PKG}.Version=${VERSION} -X ${CLI_PKG}.Commit=${COMMIT} -X ${CLI_PKG}.BuildTime=${BUILD_TIME}"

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

create_zip_archive() {
  local src_dir="$1"
  local dest_zip="$2"
  rm -f "${dest_zip}"
  if command -v zip >/dev/null 2>&1; then
    (
      cd "${src_dir}"
      zip -q -r "${dest_zip}" .
    )
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "${src_dir}" "${dest_zip}" <<'PY'
import os
import sys
import zipfile

src_dir, dest_zip = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(dest_zip, "w", compression=zipfile.ZIP_DEFLATED) as zf:
    for root, _, files in os.walk(src_dir):
        for name in sorted(files):
            full = os.path.join(root, name)
            rel = os.path.relpath(full, src_dir)
            zf.write(full, rel)
PY
  else
    echo "[build.sh] zip or python3 is required to package Windows .zip archives" >&2
    exit 1
  fi
}

package_target_archive() {
  local goos="$1"
  local goarch="$2"
  local out_dir="$3"
  local ext="$4"

  local stage_tmp
  stage_tmp="$(mktemp -d "${PACKAGE_DIR}/.stage-${goos}-${goarch}.XXXXXX")"

  local archive_entries=("ello-server${ext}" "ello${ext}")
  cp -f "${out_dir}/ello-server${ext}" "${stage_tmp}/ello-server${ext}"
  cp -f "${out_dir}/ello${ext}" "${stage_tmp}/ello${ext}"
  if [[ "${goos}" != "windows" ]]; then
    chmod 0755 "${stage_tmp}/ello-server" "${stage_tmp}/ello"
  fi

  if [[ -f "${REPO_ROOT}/LICENSE" ]]; then
    cp -f "${REPO_ROOT}/LICENSE" "${stage_tmp}/LICENSE"
    archive_entries+=("LICENSE")
  fi

  case "${goos}" in
    linux)
      if [[ -f "${REPO_ROOT}/deploy/systemd/ello.service" ]]; then
        cp -f "${REPO_ROOT}/deploy/systemd/ello.service" "${stage_tmp}/ello.service"
        archive_entries+=("ello.service")
      fi
      ;;
    darwin)
      if [[ -f "${REPO_ROOT}/deploy/launchd/local.ello.serve.plist" ]]; then
        cp -f "${REPO_ROOT}/deploy/launchd/local.ello.serve.plist" "${stage_tmp}/local.ello.serve.plist"
        archive_entries+=("local.ello.serve.plist")
      fi
      ;;
  esac

  if [[ "${goos}" == "windows" ]]; then
    local archive_path="${PACKAGE_DIR}/ello-binaries_${ARCHIVE_VERSION}_${goos}_${goarch}.zip"
    create_zip_archive "${stage_tmp}" "${archive_path}"
    echo "[build.sh] Packaged ${archive_path}"
  else
    local archive_path="${PACKAGE_DIR}/ello-binaries_${ARCHIVE_VERSION}_${goos}_${goarch}.tar.gz"
    rm -f "${archive_path}"
    (
      cd "${stage_tmp}"
      COPYFILE_DISABLE=1 tar -czf "${archive_path}" "${archive_entries[@]}"
    )
    echo "[build.sh] Packaged ${archive_path}"
  fi

  rm -rf "${stage_tmp}"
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
  if [[ "${BUILD_NODE}" -eq 0 ]]; then
    rm -f "${out_dir}/ello-node${ext}"
  fi

  echo "[build.sh] Building ${goos}/${goarch} (version=${VERSION}, commit=${COMMIT}) -> ${out_dir}"

  if [[ "${BUILD_SERVER}" -eq 1 || "${BUILD_NODE}" -eq 1 ]]; then
    (
      cd "${SERVER_DIR}"
      if [[ "${BUILD_SERVER}" -eq 1 ]]; then
        CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" \
          go build -trimpath -ldflags="${SERVER_LDFLAGS}" -o "${out_dir}/ello-server${ext}" ./cmd/ello-server
      fi
      if [[ "${BUILD_NODE}" -eq 1 ]]; then
        CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" \
          go build -trimpath -ldflags="${SERVER_LDFLAGS}" -o "${out_dir}/ello-node${ext}" ./cmd/ello-node
      fi
    )
  fi

  if [[ "${BUILD_CLI}" -eq 1 ]]; then
    (
      cd "${CLI_DIR}"
      CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" \
        go build -trimpath -ldflags="${CLI_LDFLAGS}" -o "${out_dir}/ello${ext}" ./cmd/ello
    )
  fi

  if [[ "${goos}" != "windows" ]]; then
    [[ "${BUILD_SERVER}" -eq 1 ]] && chmod 0755 "${out_dir}/ello-server"
    [[ "${BUILD_CLI}" -eq 1 ]] && chmod 0755 "${out_dir}/ello"
    [[ "${BUILD_NODE}" -eq 1 ]] && chmod 0755 "${out_dir}/ello-node"
  fi

  if [[ "${STAGE_ELECTRON}" -eq 1 ]]; then
    local stage_subdir
    stage_subdir="$(electron_platform_dir "${goos}" "${goarch}")"
    local stage_dir="${ELECTRON_BIN_ROOT}/${stage_subdir}"
    mkdir -p "${stage_dir}"
    cp -f "${out_dir}/ello-server${ext}" "${stage_dir}/ello-server${ext}"
    cp -f "${out_dir}/ello${ext}" "${stage_dir}/ello${ext}"
    rm -f "${stage_dir}/ello-node" "${stage_dir}/ello-node.exe"
    if [[ "${goos}" != "windows" ]]; then
      chmod 0755 "${stage_dir}/ello-server" "${stage_dir}/ello"
    fi
    echo "[build.sh] Staged Electron binaries (ello-server, ello) -> ${stage_dir}"
  fi

  if [[ -n "${PACKAGE_DIR}" ]]; then
    package_target_archive "${goos}" "${goarch}" "${out_dir}" "${ext}"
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
  univ_bins=()
  [[ "${BUILD_SERVER}" -eq 1 ]] && univ_bins+=("ello-server")
  [[ "${BUILD_CLI}" -eq 1 ]] && univ_bins+=("ello")
  if [[ "${BUILD_NODE}" -eq 1 ]]; then
    univ_bins+=("ello-node")
  else
    rm -f "${univ_dir}/ello-node"
  fi
  for bin in "${univ_bins[@]}"; do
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
    chmod 0755 "${stage_univ}/ello-server" "${stage_univ}/ello"
    rm -f "${stage_univ}/ello-node"
    echo "[build.sh] Staged universal Electron binaries -> ${stage_univ}"
  fi
fi

echo "[build.sh] Completed successfully."
