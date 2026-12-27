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

case "$REPO" in
  *..*)
    die "Invalid --repo '$REPO' (must match owner/repo without '..')"
    ;;
esac
if ! printf '%s' "$REPO" | grep -Eq '^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$'; then
  die "Invalid --repo '$REPO' (expected owner/name)"
fi

if [ -n "$TARGET_VERSION" ]; then
  case "$TARGET_VERSION" in
    *..*)
      die "Invalid --version '$TARGET_VERSION' (must not contain '..')"
      ;;
  esac
  if ! printf '%s' "$TARGET_VERSION" | grep -Eq '^[A-Za-z0-9._+-]+$'; then
    die "Invalid --version '$TARGET_VERSION' (allowed characters: A-Za-z0-9._+-)"
  fi
fi

INSTALL_CLI=0
INSTALL_SERVER=0
OLD_IFS="$IFS"
IFS=','
set -f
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
      set +f
      IFS="$OLD_IFS"
      die "Unsupported component '$comp' (valid components: cli, server)"
      ;;
  esac
done
set +f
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

API_ROOT="$(printf '%s' "$API_BASE" | sed 's:/*$::')"
case "$API_ROOT" in
  https://*)
    REQUIRE_HTTPS=1
    ;;
  http://127.0.0.1:*|http://127.0.0.1/*|http://127.0.0.1|http://localhost:*|http://localhost/*|http://localhost|http://\[::1\]:*|http://\[::1\]/*|http://\[::1\])
    REQUIRE_HTTPS=0
    ;;
  *)
    die "Refusing insecure API base URL '$API_ROOT' (must use https://; http:// is permitted only for loopback testing)"
    ;;
esac

assert_safe_url() {
  check_url="$1"
  if [ "$REQUIRE_HTTPS" -eq 1 ]; then
    case "$check_url" in
      https://*) ;;
      *) die "Refusing non-HTTPS URL '$check_url'" ;;
    esac
  else
    case "$check_url" in
      https://*|http://127.0.0.1:*|http://127.0.0.1/*|http://localhost:*|http://localhost/*|http://\[::1\]:*|http://\[::1\]/*) ;;
      *) die "Refusing non-HTTPS URL '$check_url'" ;;
    esac
  fi
}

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
  ELLO_WANT_ASSET="$asset_filename" awk '
    BEGIN { want = ENVIRON["ELLO_WANT_ASSET"] }
    { sub(/\r$/, "", $0) }
    /^[[:space:]]*#/ || NF < 2 { next }
    {
      hash = tolower($1)
      name = $2
      sub(/\r$/, "", name)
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
  assert_safe_url "$api_url"
  case "$api_url" in
    https://*)
      if [ -n "${GITHUB_TOKEN:-}" ]; then
        curl -fsSL --proto '=https' --tlsv1.2 \
          -H "Accept: application/vnd.github+json" \
          -H "Authorization: Bearer ${GITHUB_TOKEN}" \
          -H "User-Agent: ello-install-sh" \
          "$api_url" -o "$out_file"
      else
        curl -fsSL --proto '=https' --tlsv1.2 \
          -H "Accept: application/vnd.github+json" \
          -H "User-Agent: ello-install-sh" \
          "$api_url" -o "$out_file"
      fi
      ;;
    *)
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
      ;;
  esac
}

curl_download() {
  dl_url="$1"
  out_file="$2"
  assert_safe_url "$dl_url"
  case "$dl_url" in
    https://*)
      curl -fsSL --proto '=https' --tlsv1.2 -H "User-Agent: ello-install-sh" "$dl_url" -o "$out_file"
      ;;
    *)
      curl -fsSL -H "User-Agent: ello-install-sh" "$dl_url" -o "$out_file"
      ;;
  esac
}

# Emit every non-draft matching "<asset_name>\t<browser_download_url>" from a GitHub
# Release object or Release list JSON, independent of JSON key ordering.
extract_all_asset_matches() {
  json_file="$1"
  asset_regex="$2"
  if command -v jq >/dev/null 2>&1; then
    jq -r --arg pat "$asset_regex" '
      (if type == "array" then . else [.] end)
      | map(select((.draft // false) == false))
      | .[] | (.assets // [])[]
      | select((.name // "") | test($pat))
      | select((.browser_download_url // "") != "")
      | "\(.name)\t\(.browser_download_url)"
    ' "$json_file"
    return 0
  fi
  if command -v python3 >/dev/null 2>&1; then
    ELLO_ASSET_REGEX="$asset_regex" python3 -c '
import json, os, re, sys
pat = re.compile(os.environ["ELLO_ASSET_REGEX"])
with open(sys.argv[1], "r", encoding="utf-8") as fh:
    data = json.load(fh)
rels = data if isinstance(data, list) else [data]
for rel in rels:
    if not isinstance(rel, dict) or rel.get("draft"):
        continue
    for asset in rel.get("assets") or []:
        if not isinstance(asset, dict):
            continue
        name = asset.get("name") or ""
        url = asset.get("browser_download_url") or ""
        if name and url and pat.search(name):
            print(f"{name}\t{url}")
' "$json_file"
    return 0
  fi
  # Pure POSIX awk fallback:
  # - Passes regex via ENVIRON so BSD awk never double-unescapes backslashes.
  # - Tracks brace depth across string-aware tokenization: release objects live at depth 1,
  #   asset objects at depth 2, and nested uploader objects at depth 3.
  # - Buffers both "name" and "browser_download_url" until the closing "}" of each asset
  #   and buffers matches until the closing "}" of each release so key ordering (e.g.
  #   browser_download_url before name, or draft after assets) never affects extraction.
  ELLO_ASSET_REGEX="$asset_regex" awk '
    BEGIN {
      pat = ENVIRON["ELLO_ASSET_REGEX"]
      depth = 0
      in_str = 0
      esc = 0
      cur_str = ""
      expect_val = 0
      bare_val = ""
      rel_draft = 0
      rel_buf_n = 0
    }
    function commit_bare() {
      if (expect_val && bare_val != "") {
        if (depth == 1 && key_at[1] == "draft" && bare_val == "true") {
          rel_draft = 1
        }
        expect_val = 0
        key_at[depth] = ""
        bare_val = ""
      }
    }
    {
      line = $0
      n = length(line)
      for (i = 1; i <= n; i++) {
        c = substr(line, i, 1)
        if (in_str) {
          if (esc) {
            cur_str = cur_str c
            esc = 0
          } else if (c == "\\") {
            esc = 1
          } else if (c == "\"") {
            in_str = 0
            if (expect_val) {
              if (depth == 2) {
                if (key_at[2] == "name") {
                  obj_name[2] = cur_str
                } else if (key_at[2] == "browser_download_url") {
                  obj_url[2] = cur_str
                }
              }
              expect_val = 0
              key_at[depth] = ""
            } else {
              last_str[depth] = cur_str
            }
            cur_str = ""
          } else {
            cur_str = cur_str c
          }
          continue
        }

        if (c == "\"") {
          in_str = 1
          esc = 0
          cur_str = ""
          bare_val = ""
          continue
        }
        if (c == ":") {
          key_at[depth] = last_str[depth]
          expect_val = 1
          bare_val = ""
          continue
        }
        if (c == "{") {
          expect_val = 0
          bare_val = ""
          depth++
          key_at[depth] = ""
          last_str[depth] = ""
          obj_name[depth] = ""
          obj_url[depth] = ""
          if (depth == 1) {
            rel_draft = 0
            rel_buf_n = 0
          }
          continue
        }
        if (c == "}") {
          commit_bare()
          if (depth == 2) {
            if (obj_name[2] != "" && obj_url[2] != "" && obj_name[2] ~ pat) {
              rel_buf[++rel_buf_n] = obj_name[2] "\t" obj_url[2]
            }
          } else if (depth == 1) {
            if (!rel_draft) {
              for (k = 1; k <= rel_buf_n; k++) {
                print rel_buf[k]
              }
            }
            rel_draft = 0
            rel_buf_n = 0
          }
          key_at[depth] = ""
          last_str[depth] = ""
          obj_name[depth] = ""
          obj_url[depth] = ""
          if (depth > 0) depth--
          continue
        }
        if (c == "," || c == "]") {
          commit_bare()
          expect_val = 0
          bare_val = ""
          continue
        }
        if (c == "[") {
          expect_val = 0
          bare_val = ""
          continue
        }
        if (expect_val && c !~ /[ \t\r\n]/) {
          bare_val = bare_val c
        }
      }
    }
  ' "$json_file"
}

# Pick the single "<asset_name>\t<url>" line with the highest SemVer 2.0.0 version
# using pure POSIX awk (works identically with or without jq/python3).
pick_highest_semver_match() {
  matches_file="$1"
  target_os="$2"
  target_arch="$3"
  ELLO_SUFFIX="_${target_os}_${target_arch}.tar.gz" awk -F '\t' '
    BEGIN {
      suffix = ENVIRON["ELLO_SUFFIX"]
      has_best = 0
      best_line = ""
      best_ver = ""
    }
    function extract_ver(asset_name,   v, suf_len) {
      v = asset_name
      sub(/^ello-binaries_/, "", v)
      suf_len = length(suffix)
      if (length(v) > suf_len && substr(v, length(v) - suf_len + 1) == suffix) {
        v = substr(v, 1, length(v) - suf_len)
      }
      sub(/^[vV]/, "", v)
      sub(/\+.*$/, "", v)
      return v
    }
    function parse_semver(raw, out,   dash, core, pre, n, parts) {
      out["valid"] = 0
      out["maj"] = 0
      out["min"] = 0
      out["pat"] = 0
      out["pre"] = ""
      if (raw == "") return 0
      dash = index(raw, "-")
      if (dash > 0) {
        core = substr(raw, 1, dash - 1)
        pre = substr(raw, dash + 1)
        if (pre == "") return 0
      } else {
        core = raw
        pre = ""
      }
      n = split(core, parts, ".")
      if (n != 3) return 0
      if (parts[1] !~ /^[0-9]+$/ || parts[2] !~ /^[0-9]+$/ || parts[3] !~ /^[0-9]+$/) return 0
      out["valid"] = 1
      out["maj"] = parts[1] + 0
      out["min"] = parts[2] + 0
      out["pat"] = parts[3] + 0
      out["pre"] = pre
      return 1
    }
    function cmp_semver(va, vb,   pa, pb, na, nb, a_ids, b_ids, lim, i, ai, bi, a_num, b_num) {
      parse_semver(va, pa)
      parse_semver(vb, pb)
      if (!pa["valid"] && !pb["valid"]) return (va < vb ? -1 : (va > vb ? 1 : 0))
      if (!pa["valid"]) return -1
      if (!pb["valid"]) return 1
      if (pa["maj"] != pb["maj"]) return (pa["maj"] < pb["maj"] ? -1 : 1)
      if (pa["min"] != pb["min"]) return (pa["min"] < pb["min"] ? -1 : 1)
      if (pa["pat"] != pb["pat"]) return (pa["pat"] < pb["pat"] ? -1 : 1)
      if (pa["pre"] == pb["pre"]) return 0
      if (pa["pre"] == "") return 1
      if (pb["pre"] == "") return -1
      na = split(pa["pre"], a_ids, ".")
      nb = split(pb["pre"], b_ids, ".")
      lim = (na < nb ? na : nb)
      for (i = 1; i <= lim; i++) {
        ai = a_ids[i]
        bi = b_ids[i]
        if (ai == bi) continue
        a_num = (ai ~ /^[0-9]+$/)
        b_num = (bi ~ /^[0-9]+$/)
        if (a_num && b_num) return ((ai + 0) < (bi + 0) ? -1 : 1)
        if (a_num && !b_num) return -1
        if (!a_num && b_num) return 1
        return (ai < bi ? -1 : 1)
      }
      if (na == nb) return 0
      return (na < nb ? -1 : 1)
    }
    NF >= 2 {
      ver = extract_ver($1)
      if (!has_best || cmp_semver(best_ver, ver) < 0) {
        has_best = 1
        best_line = $0
        best_ver = ver
      }
    }
    END {
      if (has_best) print best_line
    }
  ' "$matches_file"
}

TMP_WORK="$(mktemp -d "${TMPDIR:-/tmp}/ello-install.XXXXXX")"
ACTIVE_BIN_TMP=""
BACKUP_APP=""
TARGET_APP=""
DESKTOP_SWAP_COMMITTED=1

restore_desktop_backup() {
  if [ "$DESKTOP_SWAP_COMMITTED" -eq 0 ] && [ -n "$BACKUP_APP" ] && [ -d "$BACKUP_APP" ] && [ -n "$TARGET_APP" ]; then
    rm -rf "$TARGET_APP" 2>/dev/null || true
    mv "$BACKUP_APP" "$TARGET_APP" 2>/dev/null || true
    BACKUP_APP=""
    DESKTOP_SWAP_COMMITTED=1
    log_err "Restored previous macOS desktop bundle at ${TARGET_APP}"
  fi
}

cleanup() {
  if [ -n "$ACTIVE_BIN_TMP" ]; then
    rm -f "$ACTIVE_BIN_TMP" 2>/dev/null || true
    ACTIVE_BIN_TMP=""
  fi
  restore_desktop_backup
  rm -rf "$TMP_WORK"
}
trap cleanup EXIT INT TERM

RELEASE_JSON="${TMP_WORK}/release.json"
NIGHTLY_JSON="${TMP_WORK}/nightly.json"
CANDIDATES_FILE="${TMP_WORK}/candidates.tsv"
: > "$CANDIDATES_FILE"
ASSET_PATTERN="^ello-binaries_.*_${OS}_${ARCH}\\.tar\\.gz$"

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
  extract_all_asset_matches "$RELEASE_JSON" "$ASSET_PATTERN" > "$CANDIDATES_FILE"
  BIN_MATCH="$(pick_highest_semver_match "$CANDIDATES_FILE" "$OS" "$ARCH")"
elif [ "$USE_PRE" -eq 1 ]; then
  log_info "Resolving latest pre-release / nightly from ${REPO}..."
  curl_api "${API_ROOT}/repos/${REPO}/releases?per_page=20" "$RELEASE_JSON" \
    || die "Failed to query releases from ${API_ROOT}/repos/${REPO}/releases"
  extract_all_asset_matches "$RELEASE_JSON" "$ASSET_PATTERN" >> "$CANDIDATES_FILE"
  # Also probe /releases/tags/nightly explicitly so the rolling nightly release is always included
  # in SemVer 2.0.0 selection regardless of release array ordering or pagination.
  if curl_api "${API_ROOT}/repos/${REPO}/releases/tags/nightly" "$NIGHTLY_JSON" 2>/dev/null; then
    extract_all_asset_matches "$NIGHTLY_JSON" "$ASSET_PATTERN" >> "$CANDIDATES_FILE"
  fi
  BIN_MATCH="$(pick_highest_semver_match "$CANDIDATES_FILE" "$OS" "$ARCH")"
else
  log_info "Resolving latest stable release from ${REPO}..."
  curl_api "${API_ROOT}/repos/${REPO}/releases/latest" "$RELEASE_JSON" \
    || die "Failed to query latest stable release (pass --pre if only pre-releases are published)"
  extract_all_asset_matches "$RELEASE_JSON" "$ASSET_PATTERN" > "$CANDIDATES_FILE"
  BIN_MATCH="$(pick_highest_semver_match "$CANDIDATES_FILE" "$OS" "$ARCH")"
fi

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
    [ ! -d "$dst_bin" ] || die "Target path '${dst_bin}' is a directory; refusing to overwrite"
    ACTIVE_BIN_TMP="$dst_tmp"
    cp -f "$src_bin" "$dst_tmp"
    chmod 0755 "$dst_tmp"
    mv -f "$dst_tmp" "$dst_bin"
    ACTIVE_BIN_TMP=""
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

  if [ -e "$TARGET_APP" ]; then
    BACKUP_APP="${DESKTOP_APP_DIR}/.Ello.app.bak.$$"
    rm -rf "$BACKUP_APP"
    mv "$TARGET_APP" "$BACKUP_APP"
    DESKTOP_SWAP_COMMITTED=0
  fi

  if ! mv "${DESKTOP_STAGE}/Ello.app" "$TARGET_APP"; then
    restore_desktop_backup
    die "Failed to move Ello.app into ${DESKTOP_APP_DIR}"
  fi

  if command -v xattr >/dev/null 2>&1; then
    xattr -rd com.apple.quarantine "$TARGET_APP" 2>/dev/null || true
  fi
  if command -v codesign >/dev/null 2>&1; then
    if ! codesign --verify --deep --strict "$TARGET_APP" >/dev/null 2>&1; then
      if ! codesign --force --deep -s - "$TARGET_APP"; then
        restore_desktop_backup
        die "Ad-hoc codesign failed for ${TARGET_APP}"
      fi
    fi
  fi

  DESKTOP_SWAP_COMMITTED=1
  if [ -n "$BACKUP_APP" ] && [ -e "$BACKUP_APP" ]; then
    rm -rf "$BACKUP_APP"
    BACKUP_APP=""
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
