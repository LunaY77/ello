# pyright: strict
"""工作区路径安全边界校验与 Git 引用/路径参数校验原语。"""

from __future__ import annotations

import contextlib
import ctypes
import os
import re
import string
import sys
from collections.abc import Sequence
from pathlib import Path

from ello.services.workspace.errors import InvalidWorkspacePathError, PathAccessDeniedError

_REF_CONTROL_RE = re.compile(r"[\x00-\x1f\x7f\s]")
_FILE_ATTRIBUTE_REPARSE_POINT: int = int(getattr(os.stat_result, "FILE_ATTRIBUTE_REPARSE_POINT", 0x400))


def strip_windows_extended_prefix(path_str: str) -> str:
    """剥离 Windows 扩展设备路径前缀（`\\\\?\\UNC\\`、`\\\\?\\`、`\\\\.\\`）以便跨格式安全比对。"""
    if len(path_str) >= 8 and path_str[:4] in ("\\\\?\\", "//?/") and path_str[4:8].upper() in ("UNC\\", "UNC/"):
        return "\\\\" + path_str[8:]
    if len(path_str) >= 4 and path_str[:4] in ("\\\\?\\", "\\\\.\\", "//?/", "//./"):
        return path_str[4:]
    return path_str


def is_windows_drive_relative_path(raw_path: str) -> bool:
    """判断路径是否为 Windows 驱动器相对路径（如 `C:foo`、`E:README.md`、`C:`）。"""
    stripped = strip_windows_extended_prefix(raw_path)
    return (
        len(stripped) >= 2
        and stripped[0].isalpha()
        and stripped[1] == ":"
        and (len(stripped) == 2 or stripped[2] not in ("/", "\\"))
    )


def is_windows_root_relative_path(raw_path: str) -> bool:
    """判断路径在 Windows 下是否为无盘符根相对路径（以单 `/` 或 `\\` 开头而非 UNC `\\\\`）。"""
    return os.name == "nt" and bool(raw_path) and raw_path[0] in ("/", "\\") and not raw_path.startswith(("\\\\", "//"))


def has_ntfs_ads_syntax(raw_path: str) -> bool:
    """检测路径是否包含 Windows NTFS 备用数据流（ADS）冒号语法（如 `file:stream`、`::$DATA`）。"""
    stripped = strip_windows_extended_prefix(raw_path)
    if len(stripped) >= 3 and stripped[0].isalpha() and stripped[1] == ":" and stripped[2] in ("/", "\\"):
        return ":" in stripped[2:]
    return ":" in stripped


def is_stat_symlink_or_reparse(st: os.stat_result) -> bool:
    """判断 `os.lstat` 结果是否为符号链接或 Windows NTFS Reparse Point / Directory Junction。"""
    import stat as _stat

    if _stat.S_ISLNK(st.st_mode):
        return True
    file_attrs = int(getattr(st, "st_file_attributes", 0))
    reparse_flag = int(getattr(_stat, "FILE_ATTRIBUTE_REPARSE_POINT", _FILE_ATTRIBUTE_REPARSE_POINT))
    return bool(file_attrs & reparse_flag)


def _enumerate_windows_drive_roots() -> list[str]:
    """枚举当前 Windows 主机实际挂载的本地盘符根目录（如 `C:\\`、`D:\\`、`E:\\`）。"""
    mask = 0
    with contextlib.suppress(AttributeError, OSError):
        windll = getattr(ctypes, "windll", None)
        if windll is not None:
            mask = int(windll.kernel32.GetLogicalDrives())

    candidates: list[str] = []
    for idx, letter in enumerate(string.ascii_uppercase):
        if mask and not (mask & (1 << idx)):
            continue
        drive = f"{letter}:\\"
        if os.path.isdir(drive):
            candidates.append(drive)
    return candidates


def _append_unique_root(roots: list[str], seen: set[str], candidate: str) -> None:
    real_candidate = os.path.realpath(candidate)
    norm_key = os.path.normcase(real_candidate)
    if real_candidate and norm_key not in seen:
        seen.add(norm_key)
        roots.append(real_candidate)


def default_browse_roots() -> tuple[str, ...]:
    """返回默认允许浏览的本机根目录集合（用户 `$HOME` 与系统挂载卷/Windows 可用盘符）。"""
    roots: list[str] = []
    seen: set[str] = set()
    _append_unique_root(roots, seen, os.path.expanduser("~"))

    if sys.platform == "win32":
        for drive in _enumerate_windows_drive_roots():
            _append_unique_root(roots, seen, drive)
        return tuple(roots)

    volume_candidates = ("/Volumes",) if sys.platform == "darwin" else ("/mnt", "/media")
    for candidate in volume_candidates:
        if os.path.isdir(candidate):
            _append_unique_root(roots, seen, candidate)
    return tuple(roots)


def normalize_allowed_roots(roots: Sequence[str | Path] | None) -> tuple[str, ...]:
    """将允许根目录列表规范化为去重后的 `realpath` 元组（按 `os.path.normcase` 去重）。"""
    if roots is None:
        return default_browse_roots()
    normalized: list[str] = []
    seen: set[str] = set()
    for root in roots:
        raw = str(root)
        reject_null_bytes(raw, label="allowed_browse_root")
        _append_unique_root(normalized, seen, os.path.expanduser(raw))
    return tuple(normalized)


def is_within_roots(real_path: str, allowed_roots: Sequence[str]) -> bool:
    """判断规范路径 `real_path` 是否位于任意允许根目录下（剥离 `\\\\?\\` 前缀且忽略盘符大小写）。"""
    target_norm = os.path.normcase(strip_windows_extended_prefix(real_path))
    for root in allowed_roots:
        root_norm = os.path.normcase(strip_windows_extended_prefix(root))
        try:
            if os.path.commonpath([root_norm, target_norm]) == root_norm:
                return True
        except ValueError:
            continue
    return False


def reject_null_bytes(raw: str, *, label: str = "path") -> None:
    """拒绝含 NUL 空字节的输入字符串。"""
    if "\x00" in raw:
        raise InvalidWorkspacePathError(
            f"Invalid {label}: null byte is forbidden.",
            details={"field": label},
        )


def validate_single_name(name: str, *, label: str = "name") -> str:
    """校验单个目录或分支片段名称（不含路径分隔符、空字节或 `.`/`..`）。"""
    reject_null_bytes(name, label=label)
    cleaned = name.strip()
    if not cleaned or cleaned in {".", ".."}:
        raise InvalidWorkspacePathError(
            f"Invalid {label}: must be a non-empty single path segment.",
            details={"field": label},
        )
    if "/" in cleaned or "\\" in cleaned:
        raise InvalidWorkspacePathError(
            f"Invalid {label}: path separators are not allowed.",
            details={"field": label},
        )
    if cleaned.startswith("-"):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: leading hyphen is not allowed.",
            details={"field": label},
        )
    return cleaned


def resolve_browse_path_sync(raw_path: str | None, allowed_roots: Sequence[str]) -> str:
    """展开 `~` 并通过 `os.path.realpath` 规范化浏览路径，拒绝越界与符号链接逃逸。"""
    if not allowed_roots:
        raise PathAccessDeniedError("No browse roots are configured.")
    if raw_path is None or not raw_path.strip():
        home_real = os.path.realpath(os.path.expanduser("~"))
        return home_real if is_within_roots(home_real, allowed_roots) else allowed_roots[0]

    reject_null_bytes(raw_path, label="path")
    stripped = raw_path.strip()
    if is_windows_drive_relative_path(stripped) or is_windows_root_relative_path(stripped):
        raise PathAccessDeniedError(
            "Drive-relative or root-relative path is forbidden.",
            details={"path": stripped},
        )
    if has_ntfs_ads_syntax(stripped):
        raise PathAccessDeniedError(
            "NTFS alternate data stream path syntax is forbidden.",
            details={"path": stripped},
        )
    if not (stripped.startswith("~") or os.path.isabs(stripped)):
        raise InvalidWorkspacePathError(
            "Browse path must be absolute or start with '~'.",
            details={"path": stripped},
        )
    real = os.path.realpath(os.path.expanduser(stripped))
    if not is_within_roots(real, allowed_roots):
        raise PathAccessDeniedError(
            "Requested path is outside allowed browse roots.",
            details={"path": stripped},
        )
    return real


def resolve_contained_path_sync(base_real: str, rel_path: str, *, label: str = "path") -> str:
    """将相对路径解析到 `base_real` 下并通过 `realpath` 严格阻断 `..`、驱动器相对路径、ADS 与符号链接逃逸。"""
    reject_null_bytes(rel_path, label=label)
    cleaned = rel_path.strip()
    if not cleaned or cleaned == ".":
        return base_real
    if is_windows_drive_relative_path(cleaned) or is_windows_root_relative_path(cleaned):
        raise PathAccessDeniedError(
            f"Drive-relative or root-relative path is forbidden in {label}.",
            details={"field": label, "path": cleaned},
        )
    if has_ntfs_ads_syntax(cleaned):
        raise PathAccessDeniedError(
            f"NTFS alternate data stream syntax is forbidden in {label}.",
            details={"field": label, "path": cleaned},
        )
    if cleaned.startswith("/") or cleaned.startswith("\\") or os.path.isabs(cleaned):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: must be a relative path.",
            details={"field": label, "path": cleaned},
        )
    parts = [part for part in cleaned.replace("\\", "/").split("/") if part]
    if any(part == ".." for part in parts):
        raise PathAccessDeniedError(
            f"Path traversal is forbidden in {label}.",
            details={"field": label, "path": cleaned},
        )
    resolved = os.path.realpath(os.path.join(base_real, *parts))
    if not is_within_roots(resolved, (base_real,)):
        raise PathAccessDeniedError(
            f"Resolved {label} escapes workspace boundary via symlink.",
            details={"field": label, "path": cleaned},
        )
    return resolved


def validate_git_ref_arg(value: str, *, label: str = "ref") -> str:
    """校验 Git 引用/分支/SHA 参数，杜绝以 `-` 开头的命令行选项注入。"""
    reject_null_bytes(value, label=label)
    cleaned = value.strip()
    if not cleaned:
        raise InvalidWorkspacePathError(f"Invalid {label}: must not be empty.", details={"field": label})
    if cleaned.startswith("-"):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: leading hyphen is forbidden.",
            details={"field": label},
        )
    if _REF_CONTROL_RE.search(cleaned):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: whitespace or control characters are forbidden.",
            details={"field": label},
        )
    if ".." in cleaned or "@{" in cleaned or cleaned.endswith("/") or cleaned.endswith(".lock"):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: malformed git reference.",
            details={"field": label},
        )
    return cleaned


def validate_git_pathspec(path: str, *, label: str = "path") -> str:
    """校验用于 Git diff/stage/unstage 的仓库内相对路径参数。"""
    reject_null_bytes(path, label=label)
    cleaned = path.strip().replace("\\", "/")
    if not cleaned:
        raise InvalidWorkspacePathError(f"Invalid {label}: must not be empty.", details={"field": label})
    if cleaned.startswith("/") or cleaned.startswith("-"):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: must be a relative path without leading hyphen.",
            details={"field": label, "path": cleaned},
        )
    parts = [p for p in cleaned.split("/") if p]
    if any(part in {".", ".."} for part in parts):
        raise PathAccessDeniedError(
            f"Path traversal is forbidden in {label}.",
            details={"field": label, "path": cleaned},
        )
    return "/".join(parts)


__all__ = [
    "default_browse_roots",
    "has_ntfs_ads_syntax",
    "is_stat_symlink_or_reparse",
    "is_windows_drive_relative_path",
    "is_windows_root_relative_path",
    "is_within_roots",
    "normalize_allowed_roots",
    "reject_null_bytes",
    "resolve_browse_path_sync",
    "resolve_contained_path_sync",
    "strip_windows_extended_prefix",
    "validate_git_pathspec",
    "validate_git_ref_arg",
    "validate_single_name",
]
