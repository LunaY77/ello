# pyright: strict
"""工作区文件树懒加载、强 ETag 原子读写、路径防逃逸与 `.gitignore` 过滤服务。"""

from __future__ import annotations

import asyncio
import os
from pathlib import Path
from weakref import WeakValueDictionary

from pydantic import BaseModel, ConfigDict, Field

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.services.workspace.errors import (
    ETagConflictError,
    FileTooLargeError,
    InvalidWorkspacePathError,
    WorkspaceDomainError,
    WorkspacePathKindError,
)
from ello.services.workspace.file_io import (
    DEFAULT_MAX_FILE_BYTES,
    DEFAULT_MAX_TREE_ENTRIES,
    DEFAULT_PREVIEW_BYTES,
    DEFAULT_TREE_DEPTH,
    MAX_DELETE_NODES,
    MAX_TREE_DEPTH,
    MAX_TREE_ENTRIES,
    ContainedPath,
    DirectoryCreateResponse,
    FileContentResponse,
    RawDirEntry,
    RenamePathResponse,
    TreeNode,
    TreeResponse,
    compute_etag,
    create_dir_sync,
    create_file_sync,
    delete_path_sync,
    detect_language,
    is_binary_sample,
    read_file_sync,
    rename_path_sync,
    resolve_contained_path,
    scan_dir_entries_sync,
    write_file_sync,
)
from ello.services.workspace.gitignore import (
    DEFAULT_GIT_IGNORE_TIMEOUT_SECONDS,
    compute_ignored_paths,
    is_within_root,
    match_local_gitignore,
)
from ello.services.workspace.repository import WorktreeRepository


class FileServiceConfig(BaseModel):
    """`FileService` 不可变配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    max_file_bytes: int = Field(default=DEFAULT_MAX_FILE_BYTES, ge=1)
    preview_bytes: int = Field(default=DEFAULT_PREVIEW_BYTES, ge=1)
    default_tree_depth: int = Field(default=DEFAULT_TREE_DEPTH, ge=1, le=MAX_TREE_DEPTH)
    max_tree_depth: int = Field(default=MAX_TREE_DEPTH, ge=1, le=20)
    default_max_tree_entries: int = Field(default=DEFAULT_MAX_TREE_ENTRIES, ge=1, le=MAX_TREE_ENTRIES)
    max_tree_entries: int = Field(default=MAX_TREE_ENTRIES, ge=1, le=20_000)
    git_ignore_timeout_seconds: float = Field(default=DEFAULT_GIT_IGNORE_TIMEOUT_SECONDS, gt=0)


class FileService:
    """工作区目录懒加载树与强 ETag 原子文件读写服务。"""

    def __init__(
        self,
        db: Database | None = None,
        *,
        worktree_repo: WorktreeRepository | None = None,
        config: FileServiceConfig | None = None,
    ) -> None:
        self._worktree_repo = worktree_repo or (WorktreeRepository(db) if db is not None else None)
        self._config = config or FileServiceConfig()
        self._write_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()

    @property
    def config(self) -> FileServiceConfig:
        """返回当前文件服务配置。"""
        return self._config

    def _lock_for_path(self, key: str) -> asyncio.Lock:
        lock = self._write_locks.get(key)
        if lock is None:
            lock = asyncio.Lock()
            self._write_locks[key] = lock
        return lock

    @staticmethod
    def canonical_lock_key(root: Path | str, raw_rel_path: str) -> str:
        """基于 `realpath(root)` 与规范逻辑相对路径生成跨 CRUD 入口统一的互斥锁键。"""
        root_real = os.path.realpath(str(root))
        rel_norm = "/".join(p for p in raw_rel_path.strip().replace("\\", "/").split("/") if p and p != ".")
        return f"{root_real}::{rel_norm}"

    async def _resolve_worktree_root(self, worktree_id: str) -> Path:
        if self._worktree_repo is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        row = await self._worktree_repo.get(worktree_id)
        if row is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        return Path(row.path)

    async def get_tree(
        self,
        worktree_id: str,
        *,
        path: str = "",
        depth: int | None = None,
        include_ignored: bool = False,
        max_entries: int | None = None,
    ) -> TreeResponse:
        """按 `worktree_id` 懒加载目录树（尊重 `.gitignore` 与路径边界）。"""
        root = await self._resolve_worktree_root(worktree_id)
        response = await self.get_tree_at(
            root,
            path=path,
            depth=depth,
            include_ignored=include_ignored,
            max_entries=max_entries,
        )
        return response.model_copy(update={"worktree_id": worktree_id})

    async def get_tree_at(
        self,
        root: Path | str,
        *,
        path: str = "",
        depth: int | None = None,
        include_ignored: bool = False,
        max_entries: int | None = None,
    ) -> TreeResponse:
        """在指定工作区根目录下按 `path` 与 `depth` 增量展开目录树。"""
        effective_depth = self._config.default_tree_depth if depth is None else depth
        if effective_depth < 1 or effective_depth > self._config.max_tree_depth:
            raise InvalidWorkspacePathError(
                path=path,
                reason=f"depth must be between 1 and {self._config.max_tree_depth}.",
            )
        effective_max = self._config.default_max_tree_entries if max_entries is None else max_entries
        if effective_max < 1 or effective_max > self._config.max_tree_entries:
            raise InvalidWorkspacePathError(
                path=path,
                reason=f"max_entries must be between 1 and {self._config.max_tree_entries}.",
            )

        contained = await asyncio.to_thread(resolve_contained_path, root, path, allow_root=True)
        await asyncio.to_thread(self._assert_directory_exists, contained)

        state: list[int | bool] = [0, False]
        entries = await self._build_tree_level(
            root_real=contained.root_real,
            dir_path=contained.resolved,
            base_rel=contained.rel_posix,
            remaining_depth=effective_depth,
            include_ignored=include_ignored,
            max_entries=effective_max,
            state=state,
            visited_dirs=frozenset({str(contained.resolved)}),
        )
        log.debug(
            "懒加载目录树完成",
            event_name="workspace_tree_loaded",
            root=str(contained.root_real),
            path=contained.rel_posix or ".",
            depth=effective_depth,
            count=state[0],
            truncated=state[1],
        )
        return TreeResponse(
            path=contained.rel_posix,
            depth=effective_depth,
            include_ignored=include_ignored,
            truncated=bool(state[1]),
            entries=entries,
        )

    @staticmethod
    def _assert_directory_exists(contained: ContainedPath) -> None:
        if not contained.resolved.exists():
            raise ResourceNotFoundError(entity="directory", entity_id=contained.rel_posix or ".")
        if not contained.resolved.is_dir():
            raise WorkspacePathKindError(
                path=contained.rel_posix or ".",
                expected="dir",
                actual="file",
            )

    async def _dir_has_visible_children(
        self,
        root_real: Path,
        entry: RawDirEntry,
        *,
        include_ignored: bool,
    ) -> bool:
        children = await asyncio.to_thread(scan_dir_entries_sync, root_real, entry.resolved_path, entry.rel_posix)
        if not children:
            return False
        if include_ignored:
            return True
        ignored_set = await compute_ignored_paths(
            root_real,
            [(child.rel_posix, child.is_dir) for child in children],
            timeout_seconds=self._config.git_ignore_timeout_seconds,
        )
        return any(child.rel_posix not in ignored_set for child in children)

    async def _build_tree_level(
        self,
        *,
        root_real: Path,
        dir_path: Path,
        base_rel: str,
        remaining_depth: int,
        include_ignored: bool,
        max_entries: int,
        state: list[int | bool],
        visited_dirs: frozenset[str],
    ) -> list[TreeNode]:
        raw_entries = await asyncio.to_thread(scan_dir_entries_sync, root_real, dir_path, base_rel)
        if not raw_entries:
            return []
        ignored_set = await compute_ignored_paths(
            root_real,
            [(entry.rel_posix, entry.is_dir) for entry in raw_entries],
            timeout_seconds=self._config.git_ignore_timeout_seconds,
        )

        nodes: list[TreeNode] = []
        for entry in raw_entries:
            is_ignored = entry.rel_posix in ignored_set
            if is_ignored and not include_ignored:
                continue
            if int(state[0]) >= max_entries:
                state[1] = True
                break
            state[0] = int(state[0]) + 1

            node = await self._build_tree_node(
                root_real=root_real,
                entry=entry,
                is_ignored=is_ignored,
                remaining_depth=remaining_depth,
                include_ignored=include_ignored,
                max_entries=max_entries,
                state=state,
                visited_dirs=visited_dirs,
            )
            nodes.append(node)
        return nodes

    async def _build_tree_node(
        self,
        *,
        root_real: Path,
        entry: RawDirEntry,
        is_ignored: bool,
        remaining_depth: int,
        include_ignored: bool,
        max_entries: int,
        state: list[int | bool],
        visited_dirs: frozenset[str],
    ) -> TreeNode:
        if not entry.is_dir:
            return TreeNode(
                name=entry.name,
                path=entry.rel_posix,
                kind="file",
                size_bytes=entry.size_bytes,
                language=detect_language(entry.rel_posix),
                ignored=is_ignored,
                has_children=False,
                children=None,
            )

        resolved_key = str(entry.resolved_path)
        if resolved_key in visited_dirs:
            return TreeNode(
                name=entry.name,
                path=entry.rel_posix,
                kind="dir",
                ignored=is_ignored,
                has_children=False,
                children=[],
            )
        if remaining_depth > 1:
            child_nodes = await self._build_tree_level(
                root_real=root_real,
                dir_path=entry.resolved_path,
                base_rel=entry.rel_posix,
                remaining_depth=remaining_depth - 1,
                include_ignored=include_ignored,
                max_entries=max_entries,
                state=state,
                visited_dirs=visited_dirs | {resolved_key},
            )
            return TreeNode(
                name=entry.name,
                path=entry.rel_posix,
                kind="dir",
                ignored=is_ignored,
                has_children=len(child_nodes) > 0,
                children=child_nodes,
            )
        has_kids = await self._dir_has_visible_children(
            root_real,
            entry,
            include_ignored=include_ignored,
        )
        return TreeNode(
            name=entry.name,
            path=entry.rel_posix,
            kind="dir",
            ignored=is_ignored,
            has_children=has_kids,
            children=None,
        )

    async def read_file(
        self,
        worktree_id: str,
        path: str,
        *,
        allow_truncated: bool = False,
    ) -> FileContentResponse:
        """按 `worktree_id` 安全读取单文件并计算强 ETag 与二进制标记。"""
        root = await self._resolve_worktree_root(worktree_id)
        return await self.read_file_at(root, path, allow_truncated=allow_truncated)

    async def read_file_at(
        self,
        root: Path | str,
        path: str,
        *,
        allow_truncated: bool = False,
    ) -> FileContentResponse:
        """在指定工作区根目录安全读取单文件（拦截逃逸、识别二进制、拒绝超 2MB 整读）。"""
        result = await asyncio.to_thread(
            read_file_sync,
            Path(root),
            path,
            max_file_bytes=self._config.max_file_bytes,
            preview_bytes=self._config.preview_bytes,
            allow_truncated=allow_truncated,
        )
        log.debug(
            "读取工作区文件",
            event_name="workspace_file_read",
            path=result.path,
            size=result.size_bytes,
            is_binary=result.is_binary,
            truncated=result.truncated,
        )
        return result

    async def write_file(
        self,
        worktree_id: str,
        path: str,
        content: str,
        *,
        expected_etag: str,
    ) -> FileContentResponse:
        """按 `worktree_id` 校验强 ETag 并原子替换写入单文件。"""
        root = await self._resolve_worktree_root(worktree_id)
        return await self.write_file_at(root, path, content, expected_etag=expected_etag)

    async def write_file_at(
        self,
        root: Path | str,
        path: str,
        content: str,
        *,
        expected_etag: str,
    ) -> FileContentResponse:
        """在指定工作区根目录校验 `expected_etag` 并执行临时文件 + `os.replace` 原子写入。"""
        lock_key = await asyncio.to_thread(self.canonical_lock_key, root, path)
        async with self._lock_for_path(lock_key):
            result = await asyncio.to_thread(
                write_file_sync,
                Path(root),
                path,
                content,
                expected_etag=expected_etag,
                max_file_bytes=self._config.max_file_bytes,
            )
        log.info(
            "原子写入工作区文件成功",
            event_name="workspace_file_written",
            path=result.path,
            size=result.size_bytes,
            etag=result.etag,
        )
        return result

    async def create_file(
        self,
        worktree_id: str,
        path: str,
        content: str = "",
        *,
        create_parents: bool = False,
    ) -> FileContentResponse:
        """按 `worktree_id` 安全新建文件（硬阻断 VCS 目录与路径逃逸）。"""
        root = await self._resolve_worktree_root(worktree_id)
        return await self.create_file_at(root, path, content, create_parents=create_parents)

    async def create_file_at(
        self,
        root: Path | str,
        path: str,
        content: str = "",
        *,
        create_parents: bool = False,
    ) -> FileContentResponse:
        """在指定工作区根目录安全新建单文件并持路径写锁原子写入。"""
        lock_key = await asyncio.to_thread(self.canonical_lock_key, root, path)
        async with self._lock_for_path(lock_key):
            result = await asyncio.to_thread(
                create_file_sync,
                Path(root),
                path,
                content,
                create_parents=create_parents,
                max_file_bytes=self._config.max_file_bytes,
            )
        log.info(
            "新建工作区文件成功",
            event_name="workspace_file_created",
            path=result.path,
            size=result.size_bytes,
        )
        return result

    async def create_dir(
        self,
        worktree_id: str,
        path: str,
        *,
        parents: bool = True,
    ) -> DirectoryCreateResponse:
        """按 `worktree_id` 安全新建目录（硬阻断 VCS 目录与路径逃逸）。"""
        root = await self._resolve_worktree_root(worktree_id)
        return await self.create_dir_at(root, path, parents=parents)

    async def create_dir_at(
        self,
        root: Path | str,
        path: str,
        *,
        parents: bool = True,
    ) -> DirectoryCreateResponse:
        """在指定工作区根目录安全新建目录。"""
        lock_key = await asyncio.to_thread(self.canonical_lock_key, root, path)
        async with self._lock_for_path(lock_key):
            result = await asyncio.to_thread(create_dir_sync, Path(root), path, parents=parents)
        log.info("新建工作区目录成功", event_name="workspace_dir_created", path=result.path)
        return result

    async def rename_path(
        self,
        worktree_id: str,
        src_path: str,
        dst_path: str,
        *,
        overwrite: bool = False,
    ) -> RenamePathResponse:
        """按 `worktree_id` 双向校验后重命名或移动文件/目录。"""
        root = await self._resolve_worktree_root(worktree_id)
        return await self.rename_path_at(root, src_path, dst_path, overwrite=overwrite)

    async def rename_path_at(
        self,
        root: Path | str,
        src_path: str,
        dst_path: str,
        *,
        overwrite: bool = False,
    ) -> RenamePathResponse:
        """按确定性锁顺序持双路径锁执行安全重命名。"""
        root_path = Path(root)
        src_key = await asyncio.to_thread(self.canonical_lock_key, root_path, src_path)
        dst_key = await asyncio.to_thread(self.canonical_lock_key, root_path, dst_path)
        lock_keys = sorted({src_key, dst_key})
        first_lock = self._lock_for_path(lock_keys[0])
        second_lock = self._lock_for_path(lock_keys[1]) if len(lock_keys) > 1 else None
        async with first_lock:
            if second_lock is not None:
                async with second_lock:
                    result = await asyncio.to_thread(
                        rename_path_sync,
                        root_path,
                        src_path,
                        dst_path,
                        overwrite=overwrite,
                    )
            else:
                result = await asyncio.to_thread(
                    rename_path_sync,
                    root_path,
                    src_path,
                    dst_path,
                    overwrite=overwrite,
                )
        log.info(
            "工作区路径重命名成功",
            event_name="workspace_path_renamed",
            src_path=result.src_path,
            dst_path=result.dst_path,
            kind=result.kind,
        )
        return result

    async def delete_path(
        self,
        worktree_id: str,
        path: str,
        *,
        recursive: bool = False,
        expected_etag: str | None = None,
    ) -> None:
        """按 `worktree_id` 安全删除文件、软链或目录。"""
        root = await self._resolve_worktree_root(worktree_id)
        await self.delete_path_at(root, path, recursive=recursive, expected_etag=expected_etag)

    async def delete_path_at(
        self,
        root: Path | str,
        path: str,
        *,
        recursive: bool = False,
        expected_etag: str | None = None,
        max_delete_nodes: int = MAX_DELETE_NODES,
    ) -> None:
        """持路径写锁执行安全删除（禁删根目录、软链只 unlink 自身、文件强制校验 ETag）。"""
        root_path = Path(root)
        lock_key = await asyncio.to_thread(self.canonical_lock_key, root_path, path)
        async with self._lock_for_path(lock_key):
            await asyncio.to_thread(
                delete_path_sync,
                root_path,
                path,
                recursive=recursive,
                expected_etag=expected_etag,
                max_delete_nodes=max_delete_nodes,
            )
        log.info(
            "工作区路径删除成功",
            event_name="workspace_path_deleted",
            path=path,
            recursive=recursive,
        )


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
    "ETagConflictError",
    "FileContentResponse",
    "FileService",
    "FileServiceConfig",
    "FileTooLargeError",
    "InvalidWorkspacePathError",
    "RenamePathResponse",
    "TreeNode",
    "TreeResponse",
    "WorkspaceDomainError",
    "WorkspacePathKindError",
    "compute_etag",
    "compute_ignored_paths",
    "detect_language",
    "is_binary_sample",
    "is_within_root",
    "match_local_gitignore",
    "resolve_contained_path",
]
