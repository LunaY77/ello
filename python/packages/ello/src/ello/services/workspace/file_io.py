# pyright: strict
"""工作区文件 I/O 原语：路径防逃逸解析、目录扫描与原子替换读写。"""

from __future__ import annotations

import os
import stat
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Literal

from pydantic import BaseModel, ConfigDict

from ello.core.errors import EtagConflictError, HardBlockedL3Error, ResourceNotFoundError
from ello.services.workspace.errors import (
    FileTooLargeError,
    InvalidWorkspacePathError,
    WorkspacePathKindError,
)
from ello.services.workspace.file_detect import (
    BINARY_SNIFF_BYTES,
    compute_etag,
    detect_language,
    hash_file_streaming,
    is_binary_sample,
)
from ello.services.workspace.gitignore import is_within_root

DEFAULT_MAX_FILE_BYTES = 2 * 1024 * 1024
DEFAULT_PREVIEW_BYTES = 64 * 1024
DEFAULT_TREE_DEPTH = 2
MAX_TREE_DEPTH = 10
DEFAULT_MAX_TREE_ENTRIES = 1000
MAX_TREE_ENTRIES = 5000

_VCS_DIR_NAMES: frozenset[str] = frozenset({".git", ".hg", ".svn", ".jj"})


class TreeNode(BaseModel):
    """工作区目录树节点（支持按 `depth` 懒加载展开）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str
    path: str
    kind: Literal["file", "dir"]
    size_bytes: int | None = None
    language: str | None = None
    ignored: bool = False
    has_children: bool = False
    children: list[TreeNode] | None = None


class TreeResponse(BaseModel):
    """`GET /v1/worktrees/{wid}/tree` 响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str | None = None
    path: str
    depth: int
    include_ignored: bool
    truncated: bool
    entries: list[TreeNode]


class FileContentResponse(BaseModel):
    """`GET / PUT /v1/worktrees/{wid}/files/content` 响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str
    language: str
    etag: str
    size_bytes: int
    is_binary: bool
    truncated: bool
    content: str | None


@dataclass(frozen=True, slots=True)
class ContainedPath:
    """经过 `os.path.realpath` 严格边界校验的工作区路径。"""

    root_real: Path
    logical: Path
    resolved: Path
    rel_posix: str


@dataclass(frozen=True, slots=True)
class RawDirEntry:
    """目录扫描出的单条原始条目元数据。"""

    name: str
    rel_posix: str
    logical_path: Path
    resolved_path: Path
    is_dir: bool
    size_bytes: int | None


def _validate_relative_segments(raw_path: str, *, allow_root: bool) -> list[str]:
    if "\x00" in raw_path:
        raise HardBlockedL3Error("Workspace path contains a NUL byte.", details={"path": raw_path})
    if "\\" in raw_path:
        raise InvalidWorkspacePathError(path=raw_path, reason="Backslashes are not allowed.")
    if raw_path.startswith("/"):
        raise HardBlockedL3Error("Absolute workspace paths are forbidden.", details={"path": raw_path})

    cleaned = raw_path.rstrip("/") if allow_root else raw_path
    if cleaned in ("", "."):
        if allow_root:
            return []
        raise InvalidWorkspacePathError(path=raw_path, reason="File path must not be empty.")
    if cleaned.endswith("/"):
        raise InvalidWorkspacePathError(path=raw_path, reason="File path must not end with '/'.")

    segments = cleaned.split("/")
    for segment in segments:
        if segment == "..":
            raise HardBlockedL3Error(
                "Parent directory traversal ('..') is forbidden.",
                details={"path": raw_path},
            )
        if segment in ("", "."):
            raise InvalidWorkspacePathError(
                path=raw_path,
                reason="Path must not contain empty or '.' segments.",
            )
    return segments


def resolve_contained_path(root: Path | str, raw_rel_path: str, *, allow_root: bool = False) -> ContainedPath:
    """将工作区相对路径解析为规范路径，拦截 `../`、悬空逃逸软链与中间软链跳出。"""
    root_real_str = os.path.realpath(str(root))
    if not os.path.isdir(root_real_str):
        raise ResourceNotFoundError(entity="worktree_root", entity_id=str(root))

    segments = _validate_relative_segments(raw_rel_path, allow_root=allow_root)
    if not segments:
        root_real_path = Path(root_real_str)
        return ContainedPath(
            root_real=root_real_path,
            logical=root_real_path,
            resolved=root_real_path,
            rel_posix="",
        )

    current = root_real_str
    resolved_str = root_real_str
    for segment in segments:
        current = os.path.join(current, segment)
        resolved_str = os.path.realpath(current)
        if not is_within_root(root_real_str, resolved_str):
            raise HardBlockedL3Error("Path escapes worktree root boundary.", details={"path": raw_rel_path})

    return ContainedPath(
        root_real=Path(root_real_str),
        logical=Path(current),
        resolved=Path(resolved_str),
        rel_posix="/".join(segments),
    )


def _build_raw_dir_entry(root_str: str, base_rel: str, dirent: os.DirEntry[str]) -> RawDirEntry | None:
    name = dirent.name
    if name in _VCS_DIR_NAMES:
        return None
    resolved_str = os.path.realpath(dirent.path)
    if not is_within_root(root_str, resolved_str):
        return None
    try:
        st = os.stat(resolved_str)
    except OSError:
        return None
    is_dir = stat.S_ISDIR(st.st_mode)
    if not is_dir and not stat.S_ISREG(st.st_mode):
        return None
    rel_posix = f"{base_rel}/{name}" if base_rel else name
    return RawDirEntry(
        name=name,
        rel_posix=rel_posix,
        logical_path=Path(dirent.path),
        resolved_path=Path(resolved_str),
        is_dir=is_dir,
        size_bytes=None if is_dir else st.st_size,
    )


def scan_dir_entries_sync(root_real: Path, target_dir: Path, base_rel: str) -> list[RawDirEntry]:
    """扫描目录直接子项，过滤 VCS 目录与越界软链并按目录优先排序。"""
    root_str = str(root_real)
    entries: list[RawDirEntry] = []
    with os.scandir(target_dir) as iterator:
        for dirent in iterator:
            entry = _build_raw_dir_entry(root_str, base_rel, dirent)
            if entry is not None:
                entries.append(entry)
    entries.sort(key=lambda item: (0 if item.is_dir else 1, item.name.lower(), item.name))
    return entries


def _read_truncated_preview(contained: ContainedPath, size_bytes: int, preview_bytes: int) -> FileContentResponse:
    with contained.resolved.open("rb") as handle:
        preview_raw = handle.read(preview_bytes)
    is_bin = is_binary_sample(preview_raw[:BINARY_SNIFF_BYTES], is_partial=True)
    content_preview = None if is_bin else preview_raw.decode("utf-8", errors="replace")
    return FileContentResponse(
        path=contained.rel_posix,
        language=detect_language(contained.rel_posix, is_binary=is_bin),
        etag="",
        size_bytes=size_bytes,
        is_binary=is_bin,
        truncated=True,
        content=content_preview,
    )


def read_file_sync(
    root: Path,
    raw_rel_path: str,
    *,
    max_file_bytes: int,
    preview_bytes: int,
    allow_truncated: bool,
) -> FileContentResponse:
    """安全读取单文件并计算强 ETag 与二进制标记。"""
    contained = resolve_contained_path(root, raw_rel_path, allow_root=False)
    try:
        st = os.stat(contained.resolved)
    except FileNotFoundError as exc:
        raise ResourceNotFoundError(entity="file", entity_id=contained.rel_posix) from exc
    except OSError as exc:
        raise InvalidWorkspacePathError(path=contained.rel_posix, reason=exc.strerror or str(exc)) from exc

    if stat.S_ISDIR(st.st_mode):
        raise WorkspacePathKindError(path=contained.rel_posix, expected="file", actual="dir")
    if not stat.S_ISREG(st.st_mode):
        raise WorkspacePathKindError(path=contained.rel_posix, expected="file", actual="special")

    size_bytes = st.st_size
    if size_bytes > max_file_bytes:
        if not allow_truncated:
            raise FileTooLargeError(path=contained.rel_posix, size_bytes=size_bytes, max_bytes=max_file_bytes)
        return _read_truncated_preview(contained, size_bytes, preview_bytes)

    with contained.resolved.open("rb") as handle:
        raw_bytes = handle.read(max_file_bytes + 1)
    if len(raw_bytes) > max_file_bytes:
        raise FileTooLargeError(path=contained.rel_posix, size_bytes=len(raw_bytes), max_bytes=max_file_bytes)

    etag = compute_etag(raw_bytes)
    is_bin = is_binary_sample(raw_bytes[:BINARY_SNIFF_BYTES], is_partial=len(raw_bytes) > BINARY_SNIFF_BYTES)
    text_content: str | None = None
    if not is_bin:
        try:
            text_content = raw_bytes.decode("utf-8")
        except UnicodeDecodeError:
            is_bin = True

    return FileContentResponse(
        path=contained.rel_posix,
        language=detect_language(contained.rel_posix, is_binary=is_bin),
        etag=etag,
        size_bytes=len(raw_bytes),
        is_binary=is_bin,
        truncated=False,
        content=text_content,
    )


def _atomic_write_bytes(target_path: Path, payload: bytes, *, existing_mode: int | None) -> None:
    tmp_path: str | None = None
    try:
        with tempfile.NamedTemporaryFile(
            mode="wb",
            dir=target_path.parent,
            prefix=".ello-tmp-",
            delete=False,
        ) as tmp_file:
            tmp_path = tmp_file.name
            tmp_file.write(payload)
            tmp_file.flush()
            os.fsync(tmp_file.fileno())
        if existing_mode is not None:
            os.chmod(tmp_path, stat.S_IMODE(existing_mode))
        os.replace(tmp_path, target_path)
        tmp_path = None
    finally:
        if tmp_path is not None:
            Path(tmp_path).unlink(missing_ok=True)


def write_file_sync(
    root: Path,
    raw_rel_path: str,
    content: str,
    *,
    expected_etag: str,
    max_file_bytes: int,
) -> FileContentResponse:
    """校验强 ETag 并通过临时文件 + `os.replace` 原子写入文件。"""
    contained = resolve_contained_path(root, raw_rel_path, allow_root=False)
    payload = content.encode("utf-8")
    if len(payload) > max_file_bytes:
        raise FileTooLargeError(path=contained.rel_posix, size_bytes=len(payload), max_bytes=max_file_bytes)

    parent_real = Path(os.path.realpath(str(contained.resolved.parent)))
    if not is_within_root(str(contained.root_real), str(parent_real)):
        raise HardBlockedL3Error(
            "Target parent directory escapes worktree root boundary.",
            details={"path": contained.rel_posix},
        )

    existing_mode: int | None = None
    if contained.resolved.exists():
        st = os.stat(contained.resolved)
        if stat.S_ISDIR(st.st_mode):
            raise WorkspacePathKindError(path=contained.rel_posix, expected="file", actual="dir")
        if not stat.S_ISREG(st.st_mode):
            raise WorkspacePathKindError(path=contained.rel_posix, expected="file", actual="special")
        existing_mode = st.st_mode
        current_etag = hash_file_streaming(contained.resolved)
        if current_etag != expected_etag:
            raise EtagConflictError(
                path=contained.rel_posix,
                expected_etag=expected_etag,
                current_etag=current_etag,
            )
    else:
        if expected_etag != "":
            raise ResourceNotFoundError(entity="file", entity_id=contained.rel_posix)
        if not parent_real.is_dir():
            raise ResourceNotFoundError(entity="directory", entity_id=str(contained.rel_posix.rsplit("/", 1)[0]))

    _atomic_write_bytes(contained.resolved, payload, existing_mode=existing_mode)
    return FileContentResponse(
        path=contained.rel_posix,
        language=detect_language(contained.rel_posix, is_binary=False),
        etag=compute_etag(payload),
        size_bytes=len(payload),
        is_binary=False,
        truncated=False,
        content=content,
    )


__all__ = [
    "DEFAULT_MAX_FILE_BYTES",
    "DEFAULT_MAX_TREE_ENTRIES",
    "DEFAULT_PREVIEW_BYTES",
    "DEFAULT_TREE_DEPTH",
    "MAX_TREE_DEPTH",
    "MAX_TREE_ENTRIES",
    "ContainedPath",
    "FileContentResponse",
    "RawDirEntry",
    "TreeNode",
    "TreeResponse",
    "compute_etag",
    "detect_language",
    "is_binary_sample",
    "read_file_sync",
    "resolve_contained_path",
    "scan_dir_entries_sync",
    "write_file_sync",
]
