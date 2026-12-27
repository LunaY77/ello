#!/bin/sh
# POSIX-compatible installer for Ello dual binaries (ello + ello-server)
# and optional macOS Ello.app desktop bundle with SHA-256 verification.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/LunaY77/ello/master/scripts/install.sh | sh
#   sh scripts/install.sh [--pre] [--version vX.Y.Z] [--dir <path>] [--components cli,server] [--with-desktop]
set -eu

REPO="${ELLO_GITHUB_REPO:-LunaY77/ello}"
API_BASE="${ELLO_INSTALL_API_BASE:-https://api.github.com}"
INSTALL_DIR="${ELLO_INSTALL_DIR:-${HOME}/.local/bin}"
DESKTOP_APP_DIR="${ELLO_DESKTOP_APP_DIR:-/Applications}"
USE_PRE=0
TARGET_VERSION=""
COMPONENTS="cli,server"
WITH_DESKTOP=0

usage() {
  cat <<'EOF'
Ello Installer (macOS & Linux)

Usage:
  install.sh [options]

Options:
  --pre                   Install the latest pre-release / nightly build
  --version <vX.Y.Z>      Install a specific release version or tag
  --dir <path>            Target directory for binaries (default: ~/.local/bin or $ELLO_INSTALL_DIR)
  --components <list>     Comma-separated components: cli,server (default: cli,server)
  --with-desktop          On macOS, also download and install Ello.app into /Applications
  --repo <owner/name>     GitHub repository (default: LunaY77/ello)
  -h, --help              Show this help message
EOF
}

log_info() {
  printf '[ello-install] %s\n' "$*"
}

log_err() {
  printf '[ello-install] ERROR: %s\n' "$*" >&2
}

die() {
  log_err "$*"
  exit 1
}

while [ $# -gt 0 ]; do
  case "$1" in
    --pre)
      USE_PRE=1
      shift
      ;;
    --version)
      [ $# -ge 2 ] || die "--version requires a value"
      TARGET_VERSION="$2"
      shift 2
      ;;
    --dir)
      [ $# -ge 2 ] || die "--dir requires a directory path"
      INSTALL_DIR="$2"
      shift 2
      ;;
    --components)
      [ $# -ge 2 ] || die "--components requires a comma-separated list (cli,server)"
      COMPONENTS="$2"
      shift 2
      ;;
    --with-desktop)
      WITH_DESKTOP=1
      shift
      ;;
    --repo)
      [ $# -ge 2 ] || die "--repo requires owner/name"
      REPO="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      die "Unknown option: $1 (run with --help for usage)"
      ;;
  esac
done

INSTALL_CLI=0
INSTALL_SERVER=0
OLD_IFS="$IFS"
IFS=','
for comp in $COMPONENTS; do
  case "$comp" in
    cli|ello)
      INSTALL_CLI=1
      ;;
    server|ello-server)
      INSTALL_SERVER=1
      ;;
    "")
      ;;
    *)
      IFS="$OLD_IFS"
      die "Unsupported component '$comp' (valid components: cli, server)"
      ;;
  esac
done
IFS="$OLD_IFS"

if [ "$INSTALL_CLI" -eq 0 ] && [ "$INSTALL_SERVER" -eq 0 ] && [ "$WITH_DESKTOP" -eq 0 ]; then
  die "No components selected to install"
fi

UNAME_S="$(uname -s)"
case "$UNAME_S" in
  Darwin)
    OS="darwin"
    ;;
  Linux)
    OS="linux"
    ;;
  *)
    die "Unsupported operating system '$UNAME_S' (use scripts/install.ps1 on Windows)"
    ;;
esac

if [ "$WITH_DESKTOP" -eq 1 ] && [ "$OS" != "darwin" ]; then
  die "--with-desktop in install.sh is supported on macOS only"
fi

UNAME_M="$(uname -m)"
case "$UNAME_M" in
  x86_64|amd64)
    ARCH="amd64"
    DESKTOP_ARCH="x64"
    ;;
  arm64|aarch64)
    ARCH="arm64"
    DESKTOP_ARCH="arm64"
    ;;
  *)
    die "Unsupported CPU architecture '$UNAME_M' (supported: amd64, arm64)"
    ;;
esac

command -v curl >/dev/null 2>&1 || die "'curl' is required to download Ello releases"
command -v tar >/dev/null 2>&1 || die "'tar' is required to extract Ello release archives"

compute_sha256() {
  target_file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$target_file" | awk '{print tolower($1)}'
    return 0
  fi
  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$target_file" | awk '{print tolower($1)}'
    return 0
  fi
  if command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$target_file" | awk '{print tolower($NF)}'
    return 0
  fi
  die "Neither 'sha256sum', 'shasum', nor 'openssl' was found for SHA-256 verification"
}

lookup_expected_sha256() {
  sums_file="$1"
  asset_filename="$2"
  awk -v want="$asset_filename" '
    /^[[:space:]]*#/ || NF < 2 { next }
    {
      hash = tolower($1)
      name = $2
      sub(/^\*/, "", name)
      sub(/^\.\//, "", name)
      n = split(name, parts, "/")
      base = parts[n]
      if (name == want || base == want) {
        print hash
        exit 0
      }
    }
  ' "$sums_file"
}

verify_file_sha256() {
  file_path="$1"
  asset_filename="$2"
  sums_file="$3"
  expected="$(lookup_expected_sha256 "$sums_file" "$asset_filename")"
  [ -n "$expected" ] || die "SHA256SUMS.txt does not contain an entry for '$asset_filename'"
  actual="$(compute_sha256 "$file_path")"
  if [ "$actual" != "$expected" ]; then
    die "SHA-256 mismatch for '$asset_filename': expected $expected, got $actual"
  fi
  log_info "Verified SHA-256 ($asset_filename): $actual"
}

curl_api() {
  api_url="$1"
  out_file="$2"
  if [ -n "${GITHUB_TOKEN:-}" ]; then
    curl -fsSL \
      -H "Accept: application/vnd.github+json" \
      -H "Authorization: Bearer ${GITHUB_TOKEN}" \
      -H "User-Agent: ello-install-sh" \
      "$api_url" -o "$out_file"
  else
    curl -fsSL \
      -H "Accept: application/vnd.github+json" \
      -H "User-Agent: ello-install-sh" \
      "$api_url" -o "$out_file"
  fi
}

curl_download() {
  dl_url="$1"
  out_file="$2"
  curl -fsSL -H "User-Agent: ello-install-sh" "$dl_url" -o "$out_file"
}

extract_asset_url() {
  json_file="$1"
  asset_regex="$2"
  # Flatten JSON onto lines per string field so POSIX awk can pair name and browser_download_url reliably.
  tr '{},' '\n\n\n' < "$json_file" | awk -v pat="$asset_regex" '
    /"draft"[[:space:]]*:[[:space:]]*true/ { in_draft = 1 }
    /"tag_name"[[:space:]]*:/ { in_draft = 0 }
    /"name"[[:space:]]*:/ {
      line = $0
      sub(/^.*"name"[[:space:]]*:[[:space:]]*"/, "", line)
      sub(/".*$/, "", line)
      cur_name = line
    }
    /"browser_download_url"[[:space:]]*:/ {
      if (!in_draft && cur_name ~ pat) {
        url = $0
        sub(/^.*"browser_download_url"[[:space:]]*:[[:space:]]*"/, "", url)
        sub(/".*$/, "", url)
        print cur_name "\t" url
        exit 0
      }
    }
  '
}

TMP_WORK="$(mktemp -d "${TMPDIR:-/tmp}/ello-install.XXXXXX")"
cleanup() {
  rm -rf "$TMP_WORK"
}
trap cleanup EXIT INT TERM

RELEASE_JSON="${TMP_WORK}/release.json"
API_ROOT="$(printf '%s' "$API_BASE" | sed 's:/*$::')"

if [ -n "$TARGET_VERSION" ]; then
  case "$TARGET_VERSION" in
    nightly|v*)
      TAG_CANDIDATE="$TARGET_VERSION"
      ;;
    *)
      TAG_CANDIDATE="v${TARGET_VERSION}"
      ;;
  esac
  log_info "Resolving release ${TAG_CANDIDATE} from ${REPO}..."
  if ! curl_api "${API_ROOT}/repos/${REPO}/releases/tags/${TAG_CANDIDATE}" "$RELEASE_JSON" 2>/dev/null; then
    curl_api "${API_ROOT}/repos/${REPO}/releases/tags/${TARGET_VERSION}" "$RELEASE_JSON" \
      || die "Could not find release '${TARGET_VERSION}' in ${REPO}"
  fi
elif [ "$USE_PRE" -eq 1 ]; then
  log_info "Resolving latest pre-release / nightly from ${REPO}..."
  curl_api "${API_ROOT}/repos/${REPO}/releases?per_page=20" "$RELEASE_JSON" \
    || die "Failed to query releases from ${API_ROOT}/repos/${REPO}/releases"
else
  log_info "Resolving latest stable release from ${REPO}..."
  curl_api "${API_ROOT}/repos/${REPO}/releases/latest" "$RELEASE_JSON" \
    || die "Failed to query latest stable release (pass --pre if only pre-releases are published)"
fi

BIN_MATCH="$(extract_asset_url "$RELEASE_JSON" "^ello-binaries_.*_${OS}_${ARCH}\\.tar\\.gz$")"
[ -n "$BIN_MATCH" ] || die "No binary archive matching ello-binaries_*_${OS}_${ARCH}.tar.gz found in release"

BIN_ASSET_NAME="$(printf '%s' "$BIN_MATCH" | awk -F '\t' '{print $1}')"
BIN_ASSET_URL="$(printf '%s' "$BIN_MATCH" | awk -F '\t' '{print $2}')"
RESOLVED_VER="$(printf '%s' "$BIN_ASSET_NAME" | sed "s/^ello-binaries_//; s/_${OS}_${ARCH}\\.tar\\.gz$//")"

# Locate SHA256SUMS.txt in the same release block (matching the same download directory prefix).
RELEASE_DL_PREFIX="$(printf '%s' "$BIN_ASSET_URL" | sed 's:/[^/]*$::')"
SUMS_URL="${RELEASE_DL_PREFIX}/SHA256SUMS.txt"
SUMS_FILE="${TMP_WORK}/SHA256SUMS.txt"

log_info "Downloading SHA256SUMS.txt for version ${RESOLVED_VER}..."
curl_download "$SUMS_URL" "$SUMS_FILE" || die "Failed to download ${SUMS_URL}"

if [ "$INSTALL_CLI" -eq 1 ] || [ "$INSTALL_SERVER" -eq 1 ]; then
  ARCHIVE_FILE="${TMP_WORK}/${BIN_ASSET_NAME}"
  log_info "Downloading ${BIN_ASSET_NAME}..."
  curl_download "$BIN_ASSET_URL" "$ARCHIVE_FILE" || die "Failed to download ${BIN_ASSET_URL}"
  verify_file_sha256 "$ARCHIVE_FILE" "$BIN_ASSET_NAME" "$SUMS_FILE"

  EXTRACT_DIR="${TMP_WORK}/extracted"
  mkdir -p "$EXTRACT_DIR"
  tar -xzf "$ARCHIVE_FILE" -C "$EXTRACT_DIR"

  mkdir -p "$INSTALL_DIR"

  install_one_binary() {
    bin_name="$1"
    src_bin="${EXTRACT_DIR}/${bin_name}"
    [ -f "$src_bin" ] || die "Archive ${BIN_ASSET_NAME} did not contain '${bin_name}'"
    [ ! -L "$src_bin" ] || die "Refusing symbolic link '${bin_name}' in archive"
    dst_tmp="${INSTALL_DIR}/.${bin_name}.tmp.$$"
    dst_bin="${INSTALL_DIR}/${bin_name}"
    cp -f "$src_bin" "$dst_tmp"
    chmod 0755 "$dst_tmp"
    mv -f "$dst_tmp" "$dst_bin"
    log_info "Installed ${dst_bin}"
  }

  [ "$INSTALL_CLI" -eq 1 ] && install_one_binary "ello"
  [ "$INSTALL_SERVER" -eq 1 ] && install_one_binary "ello-server"
fi

if [ "$WITH_DESKTOP" -eq 1 ]; then
  DESKTOP_ASSET_NAME="Ello-${RESOLVED_VER}-${DESKTOP_ARCH}.zip"
  DESKTOP_URL="${RELEASE_DL_PREFIX}/${DESKTOP_ASSET_NAME}"
  DESKTOP_ZIP="${TMP_WORK}/${DESKTOP_ASSET_NAME}"

  log_info "Downloading macOS desktop bundle ${DESKTOP_ASSET_NAME}..."
  curl_download "$DESKTOP_URL" "$DESKTOP_ZIP" || die "Failed to download ${DESKTOP_URL}"
  verify_file_sha256 "$DESKTOP_ZIP" "$DESKTOP_ASSET_NAME" "$SUMS_FILE"

  DESKTOP_STAGE="${TMP_WORK}/desktop-app"
  mkdir -p "$DESKTOP_STAGE"
  if command -v ditto >/dev/null 2>&1; then
    ditto -x -k "$DESKTOP_ZIP" "$DESKTOP_STAGE"
  elif command -v unzip >/dev/null 2>&1; then
    unzip -q "$DESKTOP_ZIP" -d "$DESKTOP_STAGE"
  else
    die "'ditto' or 'unzip' is required to extract ${DESKTOP_ASSET_NAME}"
  fi

  [ -d "${DESKTOP_STAGE}/Ello.app" ] || die "${DESKTOP_ASSET_NAME} did not contain Ello.app"
  mkdir -p "$DESKTOP_APP_DIR"
  TARGET_APP="${DESKTOP_APP_DIR}/Ello.app"
  rm -rf "$TARGET_APP"
  mv "${DESKTOP_STAGE}/Ello.app" "$TARGET_APP"

  if command -v xattr >/dev/null 2>&1; then
    xattr -rd com.apple.quarantine "$TARGET_APP" 2>/dev/null || true
  fi
  if command -v codesign >/dev/null 2>&1; then
    if ! codesign -dv "$TARGET_APP" 2>&1 | grep -q "Authority=Developer ID Application"; then
      codesign --force --deep -s - "$TARGET_APP"
    fi
  fi
  log_info "Installed macOS desktop app at ${TARGET_APP}"
fi

if [ "$INSTALL_CLI" -eq 1 ] || [ "$INSTALL_SERVER" -eq 1 ]; then
  case ":${PATH:-}:" in
    *":${INSTALL_DIR}:"*)
      log_info "Ello ${RESOLVED_VER} is ready (${INSTALL_DIR} is already in PATH)."
      ;;
    *)
      log_info "Ello ${RESOLVED_VER} installed to ${INSTALL_DIR}."
      log_info "Add ${INSTALL_DIR} to your PATH to invoke 'ello' directly:"
      printf '  export PATH="%s:$PATH"\n' "$INSTALL_DIR"
      ;;
  esac
fi
