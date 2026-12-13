# pyright: strict
"""工作区文件名与全文检索服务（优先 ripgrep `rg --json`，无 `rg` 时自动启用纯 Python 异步扫描）。"""

from __future__ import annotations

import asyncio
import shutil
import sys
import time
from collections import deque
from pathlib import Path
from weakref import WeakValueDictionary

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.services.workspace.errors import InvalidSearchQueryError, SearchTimeoutError
from ello.services.workspace.file_io import detect_language
from ello.services.workspace.gitignore import compute_ignored_paths
from ello.services.workspace.repository import WorktreeRepository
from ello.services.workspace.search_helpers import (
    DEFAULT_MAX_LINE_CHARS,
    DEFAULT_MAX_OUTPUT_BYTES,
    DEFAULT_MAX_SCANNED_FILES,
    DEFAULT_RG_MAX_COUNT,
    DEFAULT_SEARCH_LIMIT,
    DEFAULT_SEARCH_TIMEOUT_SECONDS,
    MAX_SEARCH_LIMIT,
    MAX_SEARCH_QUERY_LENGTH,
    RG_EXCLUDE_VCS,
    STREAM_READER_LIMIT,
    SearchEngine,
    SearchMatchItem,
    SearchMode,
    SearchResponse,
    SearchServiceConfig,
    SearchSubmatch,
    build_rg_content_argv,
    compile_query_regex,
    drain_rg_content_lines,
    drain_rg_file_lines,
    filter_contained_paths_sync,
    rank_name_match,
    resolve_root_real_sync,
    scan_dir_children_sync,
    search_file_contents_sync,
    terminate_subprocess,
)


class SearchService:
    """工作区文件名与全文检索服务，支持 `rg --json` 与纯 Python 异步扫描。"""

    def __init__(
        self,
        db: Database | None = None,
        *,
        worktree_repo: WorktreeRepository | None = None,
        config: SearchServiceConfig | None = None,
    ) -> None:
        self._worktree_repo = worktree_repo or (WorktreeRepository(db) if db is not None else None)
        self._config = config or SearchServiceConfig()
        self._global_semaphore = asyncio.Semaphore(self._config.max_concurrent_searches)
        self._worktree_semaphores: WeakValueDictionary[str, asyncio.Semaphore] = WeakValueDictionary()

    def _worktree_semaphore(self, key: str) -> asyncio.Semaphore:
        sem = self._worktree_semaphores.get(key)
        if sem is None:
            sem = asyncio.Semaphore(self._config.max_concurrent_per_worktree)
            self._worktree_semaphores[key] = sem
        return sem

    @property
    def config(self) -> SearchServiceConfig:
        """返回当前检索服务配置。"""
        return self._config

    def _resolve_rg_binary(self) -> str | None:
        configured = self._config.rg_executable
        if configured is not None:
            return configured or None
        found = shutil.which("rg")
        if found is not None:
            return found
        bundled = Path(sys.executable).parent / ("rg.exe" if sys.platform == "win32" else "rg")
        return str(bundled) if bundled.is_file() else None

    async def _resolve_worktree_root(self, worktree_id: str) -> Path:
        if self._worktree_repo is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        row = await self._worktree_repo.get(worktree_id)
        if row is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        return Path(row.path)

    async def search(
        self,
        worktree_id: str,
        *,
        mode: SearchMode,
        query: str,
        case_sensitive: bool = False,
        whole_word: bool = False,
        limit: int | None = None,
    ) -> SearchResponse:
        """按 `worktree_id` 执行文件名或全文检索。"""
        root = await self._resolve_worktree_root(worktree_id)
        response = await self.search_at(
            root,
            mode=mode,
            query=query,
            case_sensitive=case_sensitive,
            whole_word=whole_word,
            limit=limit,
        )
        return response.model_copy(update={"worktree_id": worktree_id})

    async def search_at(
        self,
        root: Path | str,
        *,
        mode: SearchMode,
        query: str,
        case_sensitive: bool = False,
        whole_word: bool = False,
        limit: int | None = None,
    ) -> SearchResponse:
        """在指定工作区根目录执行 `names` 或 `contents` 检索。"""
        if "\x00" in query:
            raise InvalidSearchQueryError(reason="Search query must not contain NUL bytes.")
        if len(query) > self._config.max_query_length:
            raise InvalidSearchQueryError(
                reason=f"Search query length must be <= {self._config.max_query_length}.",
            )
        effective_limit = self._config.default_limit if limit is None else limit
        if effective_limit < 1 or effective_limit > self._config.max_limit:
            raise InvalidSearchQueryError(
                reason=f"limit must be between 1 and {self._config.max_limit}.",
            )

        root_real = await asyncio.to_thread(resolve_root_real_sync, Path(root))
        if mode == "contents" and not query:
            return SearchResponse(
                mode=mode,
                query=query,
                case_sensitive=case_sensitive,
                whole_word=whole_word,
                limit=effective_limit,
                truncated=False,
                engine="rg" if self._resolve_rg_binary() else "python",
                items=[],
            )

        rg_bin = self._resolve_rg_binary()
        wt_sem = self._worktree_semaphore(str(root_real))
        async with self._global_semaphore, wt_sem:
            if mode == "names":
                items, truncated, engine = await self._search_names(
                    root_real,
                    query=query,
                    case_sensitive=case_sensitive,
                    whole_word=whole_word,
                    limit=effective_limit,
                    rg_bin=rg_bin,
                )
            else:
                items, truncated, engine = await self._search_contents(
                    root_real,
                    query=query,
                    case_sensitive=case_sensitive,
                    whole_word=whole_word,
                    limit=effective_limit,
                    rg_bin=rg_bin,
                )

        log.debug(
            "工作区检索完成",
            event_name="workspace_search_completed",
            root=str(root_real),
            mode=mode,
            engine=engine,
            hits=len(items),
            truncated=truncated,
        )
        return SearchResponse(
            mode=mode,
            query=query,
            case_sensitive=case_sensitive,
            whole_word=whole_word,
            limit=effective_limit,
            truncated=truncated,
            engine=engine,
            items=items,
        )

    def _enqueue_or_collect_children(
        self,
        children: list[tuple[str, Path, bool]],
        ignored_set: set[str],
        visited_dirs: set[str],
        queue: deque[tuple[Path, str]],
        files: list[tuple[str, Path]],
    ) -> bool:
        for rel_posix, resolved_path, is_dir in children:
            if rel_posix in ignored_set:
                continue
            if is_dir:
                dir_key = str(resolved_path)
                if dir_key not in visited_dirs:
                    visited_dirs.add(dir_key)
                    queue.append((resolved_path, rel_posix))
                continue
            files.append((rel_posix, resolved_path))
            if len(files) >= self._config.max_scanned_files:
                return True
        return False

    def _remaining_timeout(self, deadline: float) -> float:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise SearchTimeoutError(timeout_seconds=self._config.timeout_seconds)
        return remaining

    async def _collect_files_python(
        self,
        root_real: Path,
        *,
        deadline: float | None = None,
    ) -> tuple[list[tuple[str, Path]], bool]:
        effective_deadline = time.monotonic() + self._config.timeout_seconds if deadline is None else deadline
        root_str = str(root_real)
        visited_dirs: set[str] = {root_str}
        queue: deque[tuple[Path, str]] = deque([(root_real, "")])
        files: list[tuple[str, Path]] = []

        while queue:
            remaining = self._remaining_timeout(effective_deadline)
            current_dir, rel_dir = queue.popleft()
            try:
                children = await asyncio.wait_for(
                    asyncio.to_thread(scan_dir_children_sync, root_str, current_dir, rel_dir),
                    timeout=remaining,
                )
            except TimeoutError as exc:
                raise SearchTimeoutError(timeout_seconds=self._config.timeout_seconds) from exc
            if not children:
                continue
            remaining = self._remaining_timeout(effective_deadline)
            try:
                ignored_set = await asyncio.wait_for(
                    compute_ignored_paths(
                        root_real,
                        [(rel, is_dir) for rel, _, is_dir in children],
                    ),
                    timeout=remaining,
                )
            except TimeoutError as exc:
                raise SearchTimeoutError(timeout_seconds=self._config.timeout_seconds) from exc
            if self._enqueue_or_collect_children(children, ignored_set, visited_dirs, queue, files):
                return files, True
        return files, False

    async def _list_files_rg(self, root_real: Path, rg_bin: str) -> tuple[list[str], bool]:
        argv = [rg_bin, "--files", "--no-require-git", "--color=never", *RG_EXCLUDE_VCS, "."]
        proc = await asyncio.create_subprocess_exec(
            *argv,
            cwd=str(root_real),
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            limit=STREAM_READER_LIMIT,
        )
        paths: list[str] = []
        capped = False
        try:
            stdout_stream = proc.stdout
            if stdout_stream is None:
                return [], False
            paths, capped = await asyncio.wait_for(
                drain_rg_file_lines(
                    stdout_stream,
                    max_output_bytes=self._config.max_output_bytes,
                    max_scanned_files=self._config.max_scanned_files,
                ),
                timeout=self._config.timeout_seconds,
            )
            if not capped:
                await asyncio.wait_for(proc.wait(), timeout=self._config.timeout_seconds)
        except TimeoutError as exc:
            await terminate_subprocess(proc)
            raise SearchTimeoutError(timeout_seconds=self._config.timeout_seconds) from exc
        finally:
            await asyncio.shield(terminate_subprocess(proc))

        contained = await asyncio.to_thread(filter_contained_paths_sync, str(root_real), paths)
        return [rel for rel in paths if rel in contained], capped

    async def _search_names(
        self,
        root_real: Path,
        *,
        query: str,
        case_sensitive: bool,
        whole_word: bool,
        limit: int,
        rg_bin: str | None,
    ) -> tuple[list[SearchMatchItem], bool, SearchEngine]:
        engine: SearchEngine = "python"
        file_paths: list[str] = []
        scan_capped = False

        if rg_bin is not None:
            try:
                file_paths, scan_capped = await self._list_files_rg(root_real, rg_bin)
                engine = "rg"
            except (FileNotFoundError, OSError) as exc:
                log.warning(
                    "rg 文件名枚举失败，转用纯 Python 扫描",
                    event_name="workspace_search_rg_names_fallback",
                    root=str(root_real),
                    error=str(exc),
                )

        if engine == "python":
            collected, scan_capped = await self._collect_files_python(root_real)
            file_paths = [rel for rel, _ in collected]

        pattern = compile_query_regex(query, case_sensitive=case_sensitive, whole_word=whole_word) if query else None
        ranked: list[tuple[tuple[int, str], str]] = []
        for rel in file_paths:
            score = rank_name_match(rel, query, pattern)
            if score is not None:
                ranked.append((score, rel))
        ranked.sort(key=lambda item: item[0])

        truncated = scan_capped or len(ranked) > limit
        items = [SearchMatchItem(path=rel, kind="name", language=detect_language(rel)) for _, rel in ranked[:limit]]
        return items, truncated, engine

    async def _search_contents_rg(
        self,
        root_real: Path,
        rg_bin: str,
        *,
        query: str,
        case_sensitive: bool,
        whole_word: bool,
        limit: int,
    ) -> tuple[list[SearchMatchItem], bool]:
        argv = build_rg_content_argv(
            rg_bin,
            max_count_per_file=self._config.max_count_per_file,
            query=query,
            case_sensitive=case_sensitive,
            whole_word=whole_word,
        )
        proc = await asyncio.create_subprocess_exec(
            *argv,
            cwd=str(root_real),
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            limit=STREAM_READER_LIMIT,
        )
        raw_matches: list[tuple[str, int, str, list[SearchSubmatch]]] = []
        truncated = False
        collect_cap = limit + 32

        try:
            stdout_stream = proc.stdout
            if stdout_stream is None:
                return [], False
            raw_matches, truncated = await asyncio.wait_for(
                drain_rg_content_lines(
                    stdout_stream,
                    collect_cap=collect_cap,
                    max_output_bytes=self._config.max_output_bytes,
                    max_line_chars=self._config.max_line_chars,
                ),
                timeout=self._config.timeout_seconds,
            )
            if not truncated:
                await asyncio.wait_for(proc.wait(), timeout=self._config.timeout_seconds)
        except TimeoutError as exc:
            await terminate_subprocess(proc)
            raise SearchTimeoutError(timeout_seconds=self._config.timeout_seconds) from exc
        finally:
            await asyncio.shield(terminate_subprocess(proc))

        unique_paths = list({item[0] for item in raw_matches})
        contained = await asyncio.to_thread(filter_contained_paths_sync, str(root_real), unique_paths)
        filtered = [
            SearchMatchItem(
                path=rel,
                kind="content",
                language=detect_language(rel),
                line_number=line_num,
                line_text=line_text,
                submatches=submatches,
            )
            for rel, line_num, line_text, submatches in raw_matches
            if rel in contained
        ]
        if len(filtered) > limit:
            truncated = True
            filtered = filtered[:limit]
        return filtered, truncated

    async def _search_contents_python(
        self,
        root_real: Path,
        *,
        query: str,
        case_sensitive: bool,
        whole_word: bool,
        limit: int,
    ) -> tuple[list[SearchMatchItem], bool]:
        deadline = time.monotonic() + self._config.timeout_seconds
        pattern = compile_query_regex(query, case_sensitive=case_sensitive, whole_word=whole_word)
        files, scan_capped = await self._collect_files_python(root_real, deadline=deadline)
        items: list[SearchMatchItem] = []
        truncated = scan_capped

        for rel_path, resolved_path in files:
            remaining_timeout = self._remaining_timeout(deadline)
            remaining = limit + 1 - len(items)
            per_file_cap = min(self._config.max_count_per_file, remaining)
            try:
                file_hits = await asyncio.wait_for(
                    asyncio.to_thread(
                        search_file_contents_sync,
                        resolved_path,
                        rel_path,
                        pattern,
                        max_file_bytes=self._config.max_file_bytes,
                        max_matches=per_file_cap,
                        max_line_chars=self._config.max_line_chars,
                    ),
                    timeout=remaining_timeout,
                )
            except TimeoutError as exc:
                raise SearchTimeoutError(timeout_seconds=self._config.timeout_seconds) from exc
            if file_hits:
                items.extend(file_hits)
            if len(items) > limit:
                truncated = True
                items = items[:limit]
                break
        return items, truncated

    async def _try_search_contents_rg(
        self,
        root_real: Path,
        rg_bin: str,
        *,
        query: str,
        case_sensitive: bool,
        whole_word: bool,
        limit: int,
    ) -> tuple[list[SearchMatchItem], bool] | None:
        try:
            return await self._search_contents_rg(
                root_real,
                rg_bin,
                query=query,
                case_sensitive=case_sensitive,
                whole_word=whole_word,
                limit=limit,
            )
        except (FileNotFoundError, OSError) as exc:
            log.warning(
                "rg 全文检索启动失败，转用纯 Python 扫描",
                event_name="workspace_search_rg_contents_fallback",
                root=str(root_real),
                error=str(exc),
            )
            return None

    async def _search_contents(
        self,
        root_real: Path,
        *,
        query: str,
        case_sensitive: bool,
        whole_word: bool,
        limit: int,
        rg_bin: str | None,
    ) -> tuple[list[SearchMatchItem], bool, SearchEngine]:
        if rg_bin is not None:
            rg_result = await self._try_search_contents_rg(
                root_real,
                rg_bin,
                query=query,
                case_sensitive=case_sensitive,
                whole_word=whole_word,
                limit=limit,
            )
            if rg_result is not None:
                return rg_result[0], rg_result[1], "rg"

        items, truncated = await self._search_contents_python(
            root_real,
            query=query,
            case_sensitive=case_sensitive,
            whole_word=whole_word,
            limit=limit,
        )
        return items, truncated, "python"


__all__ = [
    "DEFAULT_MAX_LINE_CHARS",
    "DEFAULT_MAX_OUTPUT_BYTES",
    "DEFAULT_MAX_SCANNED_FILES",
    "DEFAULT_RG_MAX_COUNT",
    "DEFAULT_SEARCH_LIMIT",
    "DEFAULT_SEARCH_TIMEOUT_SECONDS",
    "MAX_SEARCH_LIMIT",
    "MAX_SEARCH_QUERY_LENGTH",
    "InvalidSearchQueryError",
    "SearchEngine",
    "SearchMatchItem",
    "SearchMode",
    "SearchResponse",
    "SearchService",
    "SearchServiceConfig",
    "SearchSubmatch",
    "SearchTimeoutError",
]
