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

from ello.core.errors import (
    ConflictError,
    EtagConflictError,
    HardBlockedL3Error,
    InvalidRequestError,
    ResourceNotFoundError,
)
from ello.services.workspace._paths import is_stat_symlink_or_reparse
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
MAX_DELETE_NODES = 2000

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
    """`GET / PUT / POST /v1/worktrees/{wid}/files` 响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str
    language: str
    etag: str
    size_bytes: int
    is_binary: bool
    truncated: bool
    content: str | None


class DirectoryCreateResponse(BaseModel):
    """`POST /v1/worktrees/{wid}/dirs` 响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str
    kind: Literal["dir"] = "dir"


class RenamePathResponse(BaseModel):
    """`POST /v1/worktrees/{wid}/files/rename` 响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    src_path: str
    dst_path: str
    kind: Literal["file", "dir", "symlink"]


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


def _assert_no_vcs_segment(segments: list[str], raw_path: str) -> None:
    for segment in segments:
        if segment.lower() in _VCS_DIR_NAMES:
            raise HardBlockedL3Error(
                f"Access to VCS metadata directory '{segment}' is forbidden.",
                details={"path": raw_path, "segment": segment},
            )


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
    _assert_no_vcs_segment(segments, raw_path)
    return segments


def resolve_contained_path(root: Path | str, raw_rel_path: str, *, allow_root: bool = False) -> ContainedPath:
    """将工作区相对路径解析为规范路径，硬阻断 `../`、逃逸软链与 `.git`/`.hg`/`.svn`/`.jj` 访问。"""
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
        rel_resolved = os.path.relpath(resolved_str, root_real_str)
        if rel_resolved != ".":
            resolved_parts = rel_resolved.replace("\\", "/").split("/")
            _assert_no_vcs_segment(resolved_parts, raw_rel_path)

    return ContainedPath(
        root_real=Path(root_real_str),
        logical=Path(current),
        resolved=Path(resolved_str),
        rel_posix="/".join(segments),
    )


def contains_vcs_segment(root_real_str: str, resolved_str: str) -> bool:
    """判断 `resolved_str` 相对 `root_real_str` 的路径段是否包含 `.git`/`.hg`/`.svn`/`.jj`（忽略大小写）。"""
    rel = os.path.relpath(resolved_str, root_real_str)
    if rel == ".":
        return False
    return any(part.lower() in _VCS_DIR_NAMES for part in rel.replace("\\", "/").split("/"))


def _build_raw_dir_entry(root_str: str, base_rel: str, dirent: os.DirEntry[str]) -> RawDirEntry | None:
    name = dirent.name
    if name.lower() in _VCS_DIR_NAMES:
        return None
    resolved_str = os.path.realpath(dirent.path)
    if not is_within_root(root_str, resolved_str) or contains_vcs_segment(root_str, resolved_str):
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


def _resolve_logical_target_without_following_leaf(root: Path | str, raw_rel_path: str) -> tuple[Path, Path, str]:
    """校验父目录安全边界与末段文件名（不跟随末段软链），用于安全删除与重命名。"""
    root_real_str = os.path.realpath(str(root))
    if not os.path.isdir(root_real_str):
        raise ResourceNotFoundError(entity="worktree_root", entity_id=str(root))
    segments = _validate_relative_segments(raw_rel_path, allow_root=False)
    if not segments:
        raise HardBlockedL3Error("Worktree root path cannot be modified or deleted.", details={"path": raw_rel_path})

    parent_rel = "/".join(segments[:-1])
    parent_contained = resolve_contained_path(root_real_str, parent_rel, allow_root=True)
    leaf = segments[-1]
    logical_target = parent_contained.resolved / leaf
    return Path(root_real_str), logical_target, "/".join(segments)


def create_file_sync(
    root: Path,
    raw_rel_path: str,
    content: str,
    *,
    create_parents: bool,
    max_file_bytes: int,
) -> FileContentResponse:
    """安全新建单文件（阻断 VCS 与越界，目标已存在时返回 409）。"""
    contained = resolve_contained_path(root, raw_rel_path, allow_root=False)
    payload = content.encode("utf-8")
    if len(payload) > max_file_bytes:
        raise FileTooLargeError(path=contained.rel_posix, size_bytes=len(payload), max_bytes=max_file_bytes)

    if os.path.lexists(contained.logical) or contained.resolved.exists():
        raise ConflictError(
            f"Path '{contained.rel_posix}' already exists.",
            details={"path": contained.rel_posix},
        )

    parent_dir = contained.resolved.parent
    if not parent_dir.exists():
        if not create_parents:
            raise ResourceNotFoundError(entity="directory", entity_id=str(contained.rel_posix.rsplit("/", 1)[0]))
        parent_dir.mkdir(parents=True, exist_ok=True)
    elif not parent_dir.is_dir():
        raise WorkspacePathKindError(path=contained.rel_posix, expected="dir", actual="file")

    parent_real = Path(os.path.realpath(str(parent_dir)))
    if not is_within_root(str(contained.root_real), str(parent_real)):
        raise HardBlockedL3Error(
            "Target parent directory escapes worktree root.",
            details={"path": contained.rel_posix},
        )

    _atomic_write_bytes(contained.resolved, payload, existing_mode=None)
    return FileContentResponse(
        path=contained.rel_posix,
        language=detect_language(contained.rel_posix, is_binary=False),
        etag=compute_etag(payload),
        size_bytes=len(payload),
        is_binary=False,
        truncated=False,
        content=content,
    )


def create_dir_sync(
    root: Path,
    raw_rel_path: str,
    *,
    parents: bool = True,
) -> DirectoryCreateResponse:
    """安全新建目录（阻断 VCS 与越界，已存在返回 409）。"""
    contained = resolve_contained_path(root, raw_rel_path, allow_root=False)
    if os.path.lexists(contained.logical) or contained.resolved.exists():
        raise ConflictError(
            f"Path '{contained.rel_posix}' already exists.",
            details={"path": contained.rel_posix},
        )
    parent_dir = contained.resolved.parent
    if not parent_dir.exists() and not parents:
        raise ResourceNotFoundError(entity="directory", entity_id=str(contained.rel_posix.rsplit("/", 1)[0]))
    try:
        contained.resolved.mkdir(parents=parents, exist_ok=False)
    except NotADirectoryError as exc:
        raise WorkspacePathKindError(path=contained.rel_posix, expected="dir", actual="file") from exc
    except FileExistsError as exc:
        if os.path.lexists(contained.resolved) or os.path.lexists(contained.logical):
            raise ConflictError(
                f"Path '{contained.rel_posix}' already exists.",
                details={"path": contained.rel_posix},
            ) from exc
        raise WorkspacePathKindError(path=contained.rel_posix, expected="dir", actual="file") from exc
    return DirectoryCreateResponse(path=contained.rel_posix, kind="dir")


def _validate_rename_destination(dst_logical: Path, dst_posix: str, *, overwrite: bool) -> None:
    dst_parent = dst_logical.parent
    if not dst_parent.is_dir():
        raise ResourceNotFoundError(entity="directory", entity_id=str(dst_posix.rsplit("/", 1)[0]))
    try:
        dst_lstat = os.lstat(dst_logical)
    except FileNotFoundError:
        return
    if not overwrite:
        raise ConflictError(
            f"Destination path '{dst_posix}' already exists.",
            details={"dst_path": dst_posix},
        )
    if stat.S_ISDIR(dst_lstat.st_mode):
        raise ConflictError(
            f"Cannot overwrite existing directory '{dst_posix}'.",
            details={"dst_path": dst_posix},
        )


def _kind_from_lstat(mode: int) -> Literal["file", "dir", "symlink"]:
    if stat.S_ISLNK(mode):
        return "symlink"
    if stat.S_ISDIR(mode):
        return "dir"
    return "file"


def rename_path_sync(
    root: Path,
    src_rel_path: str,
    dst_rel_path: str,
    *,
    overwrite: bool = False,
) -> RenamePathResponse:
    """双向边界与 VCS 校验后重命名/移动文件或目录（目标为软链时只替换软链自身，绝不跟随覆写）。"""
    _, src_logical, src_posix = _resolve_logical_target_without_following_leaf(root, src_rel_path)
    _, dst_logical, dst_posix = _resolve_logical_target_without_following_leaf(root, dst_rel_path)
    if src_posix == dst_posix:
        raise InvalidWorkspacePathError(path=dst_rel_path, reason="Source and destination paths must differ.")
    if dst_posix.startswith(f"{src_posix}/"):
        raise InvalidWorkspacePathError(path=dst_rel_path, reason="Cannot move a directory into itself.")

    try:
        src_lstat = os.lstat(src_logical)
    except FileNotFoundError as exc:
        raise ResourceNotFoundError(entity="path", entity_id=src_posix) from exc

    if not stat.S_ISLNK(src_lstat.st_mode):
        resolve_contained_path(root, src_rel_path, allow_root=False)
    _validate_rename_destination(dst_logical, dst_posix, overwrite=overwrite)
    os.replace(src_logical, dst_logical)
    return RenamePathResponse(
        src_path=src_posix,
        dst_path=dst_posix,
        kind=_kind_from_lstat(src_lstat.st_mode),
    )


def _collect_dir_tree_no_follow(target_dir: Path, *, max_nodes: int) -> tuple[list[Path], list[Path]]:
    """不跟随软链收集待删文件/软链与目录列表，超出节点上限立即报错拒绝删除。"""
    files_to_unlink: list[Path] = []
    dirs_to_rmdir: list[Path] = [target_dir]
    stack: list[Path] = [target_dir]
    total_nodes = 1

    while stack:
        current = stack.pop()
        with os.scandir(current) as it:
            for entry in it:
                total_nodes += 1
                if total_nodes > max_nodes:
                    raise InvalidRequestError(
                        f"Recursive delete exceeds safety limit of {max_nodes} nodes.",
                        details={"max_delete_nodes": max_nodes},
                    )
                entry_path = Path(entry.path)
                is_reparse = entry.is_symlink() or is_stat_symlink_or_reparse(entry.stat(follow_symlinks=False))
                if entry.is_symlink() or not entry.is_dir(follow_symlinks=False):
                    files_to_unlink.append(entry_path)
                elif is_reparse:
                    # Windows NTFS Directory Junction 仅删除连接点本身，绝不递归跟随删除外部目标
                    dirs_to_rmdir.append(entry_path)
                else:
                    dirs_to_rmdir.append(entry_path)
                    stack.append(entry_path)
    return files_to_unlink, dirs_to_rmdir


def _delete_regular_file_sync(target: Path, rel_posix: str, *, expected_etag: str | None) -> None:
    if expected_etag is None or not expected_etag.strip():
        raise InvalidRequestError(
            "expected_etag is required when deleting a file.",
            details={"path": rel_posix},
        )
    current_etag = hash_file_streaming(target)
    if current_etag != expected_etag:
        raise EtagConflictError(
            path=rel_posix,
            expected_etag=expected_etag,
            current_etag=current_etag,
        )
    os.unlink(target)


def _delete_directory_sync(target: Path, rel_posix: str, *, recursive: bool, max_delete_nodes: int) -> None:
    with os.scandir(target) as it:
        has_entries = next(it, None) is not None
    if has_entries and not recursive:
        raise ConflictError(
            f"Directory '{rel_posix}' is not empty; pass recursive=true to delete.",
            details={"path": rel_posix},
        )
    if not has_entries:
        os.rmdir(target)
        return
    files_to_unlink, dirs_to_rmdir = _collect_dir_tree_no_follow(target, max_nodes=max_delete_nodes)
    for file_path in files_to_unlink:
        os.unlink(file_path)
    for dir_path in reversed(dirs_to_rmdir):
        os.rmdir(dir_path)


def delete_path_sync(
    root: Path,
    raw_rel_path: str,
    *,
    recursive: bool = False,
    expected_etag: str | None = None,
    max_delete_nodes: int = MAX_DELETE_NODES,
) -> None:
    """安全删除文件、软链或目录：禁删根目录、软链只 unlink 自身、单文件强验 ETag、递归删限节点数。"""
    _, logical_target, rel_posix = _resolve_logical_target_without_following_leaf(root, raw_rel_path)
    if not rel_posix:
        raise HardBlockedL3Error("Deleting worktree root is forbidden.", details={"path": raw_rel_path})

    try:
        lst = os.lstat(logical_target)
    except FileNotFoundError as exc:
        raise ResourceNotFoundError(entity="path", entity_id=rel_posix) from exc

    if stat.S_ISLNK(lst.st_mode) or is_stat_symlink_or_reparse(lst):
        if stat.S_ISDIR(lst.st_mode) and not stat.S_ISLNK(lst.st_mode):
            # Windows NTFS Directory Junction / 目录挂载点仅删除连接点本身，绝不追删真实目标目录
            os.rmdir(logical_target)
        else:
            os.unlink(logical_target)
        return

    contained = resolve_contained_path(root, raw_rel_path, allow_root=False)
    if stat.S_ISREG(lst.st_mode):
        _delete_regular_file_sync(contained.resolved, rel_posix, expected_etag=expected_etag)
        return
    if stat.S_ISDIR(lst.st_mode):
        _delete_directory_sync(contained.resolved, rel_posix, recursive=recursive, max_delete_nodes=max_delete_nodes)
        return

    raise WorkspacePathKindError(path=rel_posix, expected="file_or_dir", actual="special")


__all__ = [
    "DEFAULT_MAX_FILE_BYTES",
    "DEFAULT_MAX_TREE_ENTRIES",
    "DEFAULT_PREVIEW_BYTES",
    "DEFAULT_TREE_DEPTH",
    "MAX_DELETE_NODES",
    "MAX_TREE_DEPTH",
    "MAX_TREE_ENTRIES",
    "ContainedPath",
    "DirectoryCreateResponse",
    "FileContentResponse",
    "RawDirEntry",
    "RenamePathResponse",
    "TreeNode",
    "TreeResponse",
    "compute_etag",
    "contains_vcs_segment",
    "create_dir_sync",
    "create_file_sync",
    "delete_path_sync",
    "detect_language",
    "is_binary_sample",
    "read_file_sync",
    "rename_path_sync",
    "resolve_contained_path",
    "scan_dir_entries_sync",
    "write_file_sync",
]
