# pyright: strict
"""路径沙箱 realpath 校验、符号链接逃逸检测、L2 敏感路径与 L3 安全红线规则。"""

from __future__ import annotations

import os
import sys
from collections.abc import Sequence
from pathlib import Path
from urllib.parse import urlparse

from .models import PathCheckResult, PermissionPolicy, RiskLevel, RiskMetadata

_L3_APP_BUNDLE_PREFIXES: tuple[str, ...] = (
    "com.1password.",
    "com.agilebits.onepassword",
    "2bua8c4s2c.com.1password",
    "com.bitwarden.",
    "com.apple.keychainaccess",
    "com.apple.passwords",
    "com.apple.systempreferences",
    "com.apple.systemsettings",
    "com.apple.securityagent",
    "com.apple.authorizationhost",
    "com.apple.localauthentication",
    "org.keepassxc.",
    "org.keepassx.",
    "com.dashlane.",
    "com.lastpass.",
    "in.sinew.enpass",
    "com.nordpass.",
    "me.proton.pass",
    "com.siber.roboform",
)

_L3_APP_NAMES: frozenset[str] = frozenset(
    {
        "1password",
        "1password 7",
        "1password 8",
        "bitwarden",
        "keychain access",
        "passwords",
        "keepassxc",
        "keepass",
        "dashlane",
        "lastpass",
        "enpass",
        "nordpass",
        "proton pass",
        "roboform",
        "system settings",
        "system preferences",
        "privacy & security",
        "securityagent",
    }
)

_L3_ORIGIN_HOSTS: frozenset[str] = frozenset(
    {
        "vault.bitwarden.com",
        "vault.bitwarden.eu",
        "my.1password.com",
        "start.1password.com",
        "app.1password.com",
        "lastpass.com",
        "www.lastpass.com",
        "app.dashlane.com",
        "pass.proton.me",
    }
)

_L3_BROWSER_INTERNAL_PREFIXES: tuple[str, ...] = (
    "chrome://settings/passwords",
    "chrome://password-manager",
    "edge://settings/passwords",
    "edge://wallet",
    "brave://settings/passwords",
    "about:logins",
)

_LOCALHOST_HOSTS: frozenset[str] = frozenset({"localhost", "127.0.0.1", "::1"})

_ELLO_DB_FILENAMES: frozenset[str] = frozenset({"ello.db", "ello.db-wal", "ello.db-shm", "ello.db-journal"})

_SSH_PRIVATE_EXACT: frozenset[str] = frozenset(
    {
        "authorized_keys",
        "authorized_keys2",
        "identity",
        "id_rsa",
        "id_dsa",
        "id_ecdsa",
        "id_ed25519",
        "id_ecdsa_sk",
        "id_ed25519_sk",
    }
)

_KEY_EXTS: frozenset[str] = frozenset({".pem", ".key", ".p12", ".pfx", ".kdbx", ".keychain", ".keychain-db"})


def is_localhost_origin(url_origin: str | None) -> bool:
    """严格判断 URL Origin 是否为本机开发回环地址（拒绝 localhost.evil.com 伪造）。"""
    if not url_origin:
        return False
    parsed = urlparse(url_origin.strip())
    if parsed.scheme.lower() not in {"http", "https"}:
        return False
    host = (parsed.hostname or "").lower()
    return host in _LOCALHOST_HOSTS


def check_l3_metadata(risk_meta: RiskMetadata) -> tuple[str, str] | None:
    """检查目标应用 Bundle ID、名称与 URL Origin 是否命中 L3 不可绕过安全红线。"""
    bundle = (risk_meta.app_bundle_id or "").strip().lower()
    if bundle and any(bundle == pref or bundle.startswith(pref) for pref in _L3_APP_BUNDLE_PREFIXES):
        return (
            "l3_protected_app_bundle",
            f"Hard-blocked L3 target app bundle '{risk_meta.app_bundle_id}' (vault/keychain/privacy settings).",
        )

    app_name = (risk_meta.app_name or "").strip().lower()
    if app_name and (
        app_name in _L3_APP_NAMES
        or any(token in app_name for token in ("1password", "bitwarden", "keepass", "keychain"))
    ):
        return (
            "l3_protected_app_name",
            f"Hard-blocked L3 target application '{risk_meta.app_name}' (vault/keychain/privacy settings).",
        )

    origin = (risk_meta.url_origin or "").strip()
    if not origin:
        return None
    lowered_origin = origin.lower()
    if any(lowered_origin.startswith(prefix) for prefix in _L3_BROWSER_INTERNAL_PREFIXES):
        return (
            "l3_browser_vault_url",
            f"Hard-blocked L3 browser credential settings URL '{origin}'.",
        )
    parsed = urlparse(origin)
    host = (parsed.hostname or "").lower()
    if host in _L3_ORIGIN_HOSTS or host.endswith(".1password.com") or host.endswith(".bitwarden.com"):
        return (
            "l3_vault_origin",
            f"Hard-blocked L3 credential manager origin '{origin}'.",
        )
    return None


def _is_link_or_junction(path: Path) -> bool:
    """判断路径是否为符号链接或 Windows NTFS 目录联接（Junction）。"""
    return os.path.islink(path) or (sys.platform == "win32" and path.is_junction())


def _is_relative_to(path: Path, root: Path) -> bool:
    """判断 `path` 是否与 `root` 相等或位于其子树内（Windows 下忽略盘符与路径大小写）。"""
    if sys.platform == "win32":
        norm_path = Path(os.path.normcase(str(path)))
        norm_root = Path(os.path.normcase(str(root)))
        return norm_path == norm_root or norm_root in norm_path.parents
    return path == root or root in path.parents


def _normalize_roots(policy: PermissionPolicy) -> tuple[tuple[Path, Path], ...]:
    """将策略中声明的允许根目录规范化为 `(lexical_root, real_root)` 对。"""
    pairs: list[tuple[Path, Path]] = []
    for root in policy.allowed_roots:
        raw_norm = Path(os.path.normpath(os.path.abspath(os.path.expanduser(str(root)))))
        real_root = Path(os.path.realpath(str(raw_norm)))
        pairs.append((raw_norm, real_root))
    return tuple(pairs)


def _effective_cwd(policy: PermissionPolicy, root_pairs: Sequence[tuple[Path, Path]]) -> tuple[Path, Path]:
    """解析路径校验使用的基准工作目录 `(raw_cwd, real_cwd)`。"""
    if policy.cwd is not None:
        raw_cwd = Path(os.path.normpath(os.path.abspath(os.path.expanduser(str(policy.cwd)))))
        return raw_cwd, Path(os.path.realpath(str(raw_cwd)))
    if root_pairs:
        return root_pairs[0]
    fallback = Path.cwd()
    return fallback, Path(os.path.realpath(str(fallback)))


def _anchor_paths(
    raw_path: str,
    raw_cwd: Path,
    real_cwd: Path,
    root_pairs: Sequence[tuple[Path, Path]],
) -> tuple[str, Path]:
    """返回未折叠的真实锚定路径（用于 realpath 忠实解析 symlink/..）与词法规范路径。"""
    expanded = os.path.expanduser(raw_path)
    if os.path.isabs(expanded):
        unnormalized = expanded
        lexical_raw = Path(os.path.normpath(expanded))
    else:
        unnormalized = os.path.join(str(real_cwd), expanded)
        lexical_raw = Path(os.path.normpath(os.path.join(str(raw_cwd), expanded)))

    # 将位于 raw_root 下的路径映射到对应的 real_root（消除 macOS /var -> /private/var 干扰）
    for raw_root, real_root in root_pairs:
        if _is_relative_to(lexical_raw, raw_root):
            rel = lexical_raw.relative_to(raw_root)
            return unnormalized, Path(os.path.normpath(os.path.join(str(real_root), str(rel))))

    if not os.path.isabs(expanded):
        return unnormalized, Path(os.path.normpath(os.path.join(str(real_cwd), expanded)))
    return unnormalized, lexical_raw


def _has_symlink_component_inside_root(lexical_mapped: Path, real_root: Path) -> bool:
    """检查路径在允许根目录内的各段是否包含符号链接或 Windows NTFS Junction。"""
    if not _is_relative_to(lexical_mapped, real_root):
        return False
    if sys.platform == "win32":
        rel = Path(os.path.normcase(str(lexical_mapped))).relative_to(Path(os.path.normcase(str(real_root))))
    else:
        rel = lexical_mapped.relative_to(real_root)
    cursor = real_root
    for part in rel.parts:
        cursor = cursor / part
        if _is_link_or_junction(cursor):
            return True
    return False


def _resolve_unnormalized_path(unnormalized: str, real_roots: Sequence[Path]) -> tuple[Path, bool]:
    """逐段解析未折叠路径中的符号链接与 Windows NTFS Junction，防止 `junction/..` 被词法提前消元绕过。"""
    if sys.platform != "win32":
        return Path(os.path.realpath(unnormalized)), False

    # Windows 的 ntpath.realpath 会先词法折叠 `..`，导致 `worktree/junction/../outside` 被错误折叠回 worktree；
    # 此处沿原始路径分段前进，遇到任意 symlink 或 NTFS Junction 先 realpath 展开后再处理后续 `..`。
    raw_path = Path(unnormalized)
    anchor = raw_path.anchor
    if not anchor:
        return Path(os.path.realpath(unnormalized)), False

    remainder = unnormalized[len(anchor) :]
    raw_parts = [seg for seg in remainder.replace("\\", "/").split("/") if seg and seg != "."]
    cursor = Path(anchor)
    traversed_link_in_root = False
    for part in raw_parts:
        if part == "..":
            cursor = cursor.parent
            continue
        parent_in_root = any(_is_relative_to(cursor, r) for r in real_roots)
        cursor = cursor / part
        if _is_link_or_junction(cursor):
            if parent_in_root:
                traversed_link_in_root = True
            cursor = Path(os.path.realpath(str(cursor)))
    return Path(os.path.realpath(str(cursor))), traversed_link_in_root


def _check_ello_db_path(resolved: Path, raw_path: str, policy: PermissionPolicy) -> tuple[str, str] | None:
    """拦截指向 Ello 控制面 SQLite 数据库文件的直接读写路径。"""
    lower_parts = tuple(part.lower() for part in resolved.parts)
    name_lower = resolved.name.lower()
    raw_lower = raw_path.lower()
    if any(marker in raw_lower for marker in ("$ello_home/ello.db", "${ello_home}/ello.db")):
        return ("l3_ello_db", f"Hard-blocked L3 access to Ello control-plane database '{raw_path}'.")
    ello_homes: list[Path] = []
    if policy.ello_home is not None:
        ello_homes.append(Path(os.path.realpath(os.path.expanduser(str(policy.ello_home)))))
    env_home = os.environ.get("ELLO_HOME")
    if env_home:
        ello_homes.append(Path(os.path.realpath(os.path.expanduser(env_home))))
    for home_dir in ello_homes:
        if resolved.parent == home_dir and name_lower in _ELLO_DB_FILENAMES:
            return ("l3_ello_db", f"Hard-blocked L3 access to Ello control-plane database '{raw_path}'.")
    if name_lower in _ELLO_DB_FILENAMES and any(part in {".ello", "ello_home"} for part in lower_parts):
        return ("l3_ello_db", f"Hard-blocked L3 access to Ello database '{raw_path}'.")
    return None


def _check_l3_protected_path(resolved: Path, raw_path: str, policy: PermissionPolicy) -> tuple[str, str] | None:
    """检查目标路径是否命中数据库、SSH/GPG 私钥或系统钥匙串等 L3 绝对红线。"""
    db_hit = _check_ello_db_path(resolved, raw_path, policy)
    if db_hit is not None:
        return db_hit

    lower_parts = tuple(part.lower() for part in resolved.parts)
    name_lower = resolved.name.lower()
    raw_lower = raw_path.lower()

    if (
        ".ssh" in lower_parts
        and not name_lower.endswith(".pub")
        and (
            name_lower in _SSH_PRIVATE_EXACT
            or name_lower.startswith("id_")
            or resolved.suffix.lower() in {".pem", ".key"}
        )
    ) or (
        "/.ssh/" in raw_lower
        and not raw_lower.endswith(".pub")
        and any(
            k in raw_lower for k in ("id_rsa", "id_ed25519", "id_ecdsa", "id_dsa", "authorized_keys", ".pem", ".key")
        )
    ):
        return ("l3_ssh_private_key", f"Hard-blocked L3 access to SSH private/auth key '{raw_path}'.")

    if ".gnupg" in lower_parts and (
        "private-keys-v1.d" in lower_parts
        or "openpgp-revocs.d" in lower_parts
        or name_lower.startswith("secring")
        or resolved.suffix.lower() in {".key", ".gpg", ".kbx"}
    ):
        return ("l3_gpg_private_key", f"Hard-blocked L3 access to GPG private key material '{raw_path}'.")

    path_str_lower = str(resolved).lower()
    if (
        "/library/keychains" in path_str_lower
        or "com.apple.tcc" in path_str_lower
        or "/.local/share/keyrings" in path_str_lower
        or "com.1password" in path_str_lower
        or "/bitwarden" in path_str_lower
        or "/keepassxc" in path_str_lower
        or resolved.suffix.lower() in {".kdbx", ".keychain", ".keychain-db"}
        or path_str_lower in {"/etc/shadow", "/etc/gshadow", "/etc/sudoers", "/private/etc/sudoers"}
    ):
        return ("l3_keychain_or_vault", f"Hard-blocked L3 access to OS keychain/privacy/vault path '{raw_path}'.")

    return None


def _check_l2_sensitive_worktree_path(resolved: Path, raw_path: str) -> tuple[str, str] | None:
    """检查工作区内的 `.git/hooks`、`.git/config`、`.env*` 与密钥证书文件。"""
    lower_parts = tuple(part.lower() for part in resolved.parts)
    name_lower = resolved.name.lower()

    for idx, part in enumerate(lower_parts):
        if part != ".git" or idx + 1 >= len(lower_parts):
            continue
        sub = lower_parts[idx + 1]
        if sub == "hooks":
            return (
                "l2_sensitive_git_hooks",
                f"Sensitive worktree path '{raw_path}' (.git/hooks) requires L2 approval.",
            )
        if sub == "config":
            return (
                "l2_sensitive_git_config",
                f"Sensitive worktree path '{raw_path}' (.git/config) requires L2 approval.",
            )

    if name_lower == ".env" or name_lower.startswith(".env.") or name_lower == ".envrc":
        return ("l2_sensitive_dotenv", f"Sensitive environment file '{raw_path}' (.env*) requires L2 approval.")

    if resolved.suffix.lower() in _KEY_EXTS:
        return ("l2_sensitive_key_file", f"Sensitive key/certificate file '{raw_path}' requires L2 approval.")

    return None


def inspect_path_sync(raw_path: str, policy: PermissionPolicy, *, is_write: bool) -> PathCheckResult:
    """同步校验单条路径的 realpath 边界、符号链接逃逸、L3 红线与 L2 敏感路径。"""
    if "\x00" in raw_path:
        return PathCheckResult(
            raw_path=raw_path,
            resolved_path="",
            within_allowed_roots=False,
            is_symlink_escape=False,
            risk_level=RiskLevel.L3,
            reason_code="l3_null_byte_path",
            reason="Null byte in path is forbidden.",
        )

    root_pairs = _normalize_roots(policy)
    real_roots = tuple(pair[1] for pair in root_pairs)
    raw_cwd, real_cwd = _effective_cwd(policy, root_pairs)
    unnormalized, lexical_mapped = _anchor_paths(raw_path, raw_cwd, real_cwd, root_pairs)
    resolved, traversed_link_in_root = _resolve_unnormalized_path(unnormalized, real_roots)

    l3_hit = _check_l3_protected_path(resolved, raw_path, policy)
    if l3_hit is not None:
        return PathCheckResult(
            raw_path=raw_path,
            resolved_path=str(resolved),
            within_allowed_roots=any(_is_relative_to(resolved, r) for r in real_roots),
            risk_level=RiskLevel.L3,
            reason_code=l3_hit[0],
            reason=l3_hit[1],
        )

    within_roots = True if not real_roots else any(_is_relative_to(resolved, r) for r in real_roots)

    if real_roots and not within_roots:
        lexical_in_root = next((r for r in real_roots if _is_relative_to(lexical_mapped, r)), None)
        symlink_escape = (
            traversed_link_in_root
            or lexical_in_root is not None
            or any(_has_symlink_component_inside_root(lexical_mapped, r) for r in real_roots)
        )
        if symlink_escape:
            return PathCheckResult(
                raw_path=raw_path,
                resolved_path=str(resolved),
                within_allowed_roots=False,
                is_symlink_escape=True,
                risk_level=RiskLevel.L3,
                reason_code="l3_symlink_escape",
                reason=f"Hard-blocked L3 symlink escape outside allowed roots: '{raw_path}' -> '{resolved}'.",
            )
        return PathCheckResult(
            raw_path=raw_path,
            resolved_path=str(resolved),
            within_allowed_roots=False,
            is_symlink_escape=False,
            risk_level=RiskLevel.L2,
            reason_code="l2_out_of_root",
            reason=f"Path '{raw_path}' resolves outside allowed workspace roots ('{resolved}').",
        )

    l2_hit = _check_l2_sensitive_worktree_path(resolved, raw_path)
    if l2_hit is not None:
        return PathCheckResult(
            raw_path=raw_path,
            resolved_path=str(resolved),
            within_allowed_roots=within_roots,
            risk_level=RiskLevel.L2,
            reason_code=l2_hit[0],
            reason=l2_hit[1],
        )

    return PathCheckResult(
        raw_path=raw_path,
        resolved_path=str(resolved),
        within_allowed_roots=within_roots,
        risk_level=RiskLevel.L1 if is_write else RiskLevel.L0,
        reason_code="workspace_write" if is_write else "workspace_read",
        reason="Path is contained within allowed workspace roots.",
    )


__all__ = [
    "check_l3_metadata",
    "inspect_path_sync",
    "is_localhost_origin",
]
