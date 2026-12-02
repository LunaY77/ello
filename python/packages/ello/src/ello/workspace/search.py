# pyright: strict
"""工作区文件名与全文检索服务（优先 ripgrep `rg --json`，无 `rg` 时自动启用纯 Python 异步扫描）。"""

from __future__ import annotations

import asyncio
import base64
import contextlib
import json
import os
import re
import shutil
import stat
from collections import deque
from pathlib import Path
from typing import Any, Literal, cast

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field

from ello.core.errors import ResourceNotFoundError
from ello.db import V2Database
from ello.repositories.v2 import WorktreeRepository
from ello.workspace.files import (
    DEFAULT_MAX_FILE_BYTES,
    WorkspaceDomainError,
    compute_ignored_paths,
    detect_language,
    is_binary_sample,
    is_within_root,
)

type SearchMode = Literal["names", "contents"]
type SearchEngine = Literal["rg", "python"]

DEFAULT_SEARCH_LIMIT = 100
MAX_SEARCH_LIMIT = 200
DEFAULT_RG_MAX_COUNT = 200
DEFAULT_SEARCH_TIMEOUT_SECONDS = 15.0
DEFAULT_MAX_OUTPUT_BYTES = 4 * 1024 * 1024
DEFAULT_MAX_LINE_CHARS = 500
DEFAULT_MAX_SCANNED_FILES = 20_000

_BINARY_SNIFF_BYTES = 8192
_STREAM_READER_LIMIT = 1024 * 1024
_VCS_DIR_NAMES: frozenset[str] = frozenset({".git", ".hg", ".svn", ".jj"})
_RG_EXCLUDE_VCS: tuple[str, ...] = (
    "--glob",
    "!.git",
    "--glob",
    "!.hg",
    "--glob",
    "!.svn",
    "--glob",
    "!.jj",
)


class SearchTimeoutError(WorkspaceDomainError):
    """工作区搜索超时错误。"""

    error_code = "SEARCH_TIMEOUT"
    http_status = 504
    retryable = True
    default_message = "Workspace search timed out."

    def __init__(self, *, timeout_seconds: float, message: str | None = None) -> None:
        super().__init__(
            message or f"Workspace search timed out after {timeout_seconds:.1f}s.",
            details={"timeout_seconds": timeout_seconds},
        )


class InvalidSearchQueryError(WorkspaceDomainError):
    """搜索查询参数非法（如超限 limit 或包含非法控制字符）。"""

    error_code = "INVALID_SEARCH_QUERY"
    http_status = 400
    retryable = False
    default_message = "Invalid workspace search parameters."

    def __init__(self, *, reason: str, message: str | None = None) -> None:
        super().__init__(message or reason, details={"reason": reason})


class SearchServiceConfig(BaseModel):
    """`SearchService` 不可变配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    default_limit: int = Field(default=DEFAULT_SEARCH_LIMIT, ge=1, le=MAX_SEARCH_LIMIT)
    max_limit: int = Field(default=MAX_SEARCH_LIMIT, ge=1, le=1000)
    max_count_per_file: int = Field(default=DEFAULT_RG_MAX_COUNT, ge=1, le=2000)
    timeout_seconds: float = Field(default=DEFAULT_SEARCH_TIMEOUT_SECONDS, gt=0)
    max_output_bytes: int = Field(default=DEFAULT_MAX_OUTPUT_BYTES, ge=4096)
    max_line_chars: int = Field(default=DEFAULT_MAX_LINE_CHARS, ge=32)
    max_file_bytes: int = Field(default=DEFAULT_MAX_FILE_BYTES, ge=1)
    max_scanned_files: int = Field(default=DEFAULT_MAX_SCANNED_FILES, ge=1)
    rg_executable: str | None = None


class SearchSubmatch(BaseModel):
    """行内命中区间。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    start: int = Field(ge=0)
    end: int = Field(ge=0)
    text: str


def _empty_submatches() -> list[SearchSubmatch]:
    return []


class SearchMatchItem(BaseModel):
    """单条文件名或全文检索结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str
    kind: Literal["name", "content"]
    language: str
    line_number: int | None = None
    line_text: str | None = None
    submatches: list[SearchSubmatch] = Field(default_factory=_empty_submatches)


class SearchResponse(BaseModel):
    """`GET /v1/worktrees/{wid}/search` 响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str | None = None
    mode: SearchMode
    query: str
    case_sensitive: bool
    whole_word: bool
    limit: int
    truncated: bool
    engine: SearchEngine
    items: list[SearchMatchItem]


def _resolve_root_real_sync(root: Path) -> Path:
    resolved_str = os.path.realpath(str(root))
    if not os.path.isdir(resolved_str):
        raise ResourceNotFoundError(entity="worktree_root", entity_id=str(root))
    return Path(resolved_str)


def _normalize_rel_path(raw: str) -> str | None:
    cleaned = raw.replace("\\", "/")
    while cleaned.startswith("./"):
        cleaned = cleaned[2:]
    cleaned = cleaned.strip("/")
    if not cleaned or "\x00" in cleaned:
        return None
    parts = cleaned.split("/")
    if any(part in ("", ".", "..") for part in parts):
        return None
    return cleaned


def _filter_contained_paths_sync(root_real_str: str, rel_paths: list[str]) -> set[str]:
    valid: set[str] = set()
    for rel in rel_paths:
        target_real = os.path.realpath(os.path.join(root_real_str, rel))
        if is_within_root(root_real_str, target_real):
            valid.add(rel)
    return valid


def _compile_query_regex(query: str, *, case_sensitive: bool, whole_word: bool) -> re.Pattern[str]:
    escaped = re.escape(query)
    pattern = rf"(?<!\w){escaped}(?!\w)" if whole_word else escaped
    flags = 0 if case_sensitive else re.IGNORECASE
    return re.compile(pattern, flags)


def _rg_text(field: Any) -> str:
    if not isinstance(field, dict):
        return ""
    mapping = cast(dict[str, Any], field)
    text_val = mapping.get("text")
    if isinstance(text_val, str):
        return text_val
    bytes_val = mapping.get("bytes")
    if isinstance(bytes_val, str):
        return base64.b64decode(bytes_val).decode("utf-8", errors="replace")
    return ""


def _rg_bytes(field: Any) -> bytes:
    if not isinstance(field, dict):
        return b""
    mapping = cast(dict[str, Any], field)
    text_val = mapping.get("text")
    if isinstance(text_val, str):
        return text_val.encode("utf-8")
    bytes_val = mapping.get("bytes")
    if isinstance(bytes_val, str):
        return base64.b64decode(bytes_val)
    return b""


def _byte_offset_to_char_index(line_bytes: bytes, byte_offset: int) -> int:
    clamped = max(0, min(byte_offset, len(line_bytes)))
    return len(line_bytes[:clamped].decode("utf-8", errors="replace"))


def _clip_line(line: str, max_chars: int) -> str:
    stripped = line.rstrip("\r\n")
    if len(stripped) <= max_chars:
        return stripped
    return stripped[:max_chars]


def _parse_rg_match_line(raw_line: bytes, *, max_line_chars: int) -> tuple[str, int, str, list[SearchSubmatch]] | None:
    try:
        parsed = json.loads(raw_line)
    except ValueError:
        return None
    if not isinstance(parsed, dict):
        return None
    parsed_map = cast(dict[str, Any], parsed)
    if parsed_map.get("type") != "match":
        return None
    data = parsed_map.get("data")
    if not isinstance(data, dict):
        return None
    data_map = cast(dict[str, Any], data)
    rel_path = _normalize_rel_path(_rg_text(data_map.get("path")))
    line_num = data_map.get("line_number")
    if rel_path is None or not isinstance(line_num, int) or line_num < 1:
        return None

    lines_field = data_map.get("lines")
    line_bytes = _rg_bytes(lines_field)
    line_text = _clip_line(_rg_text(lines_field), max_line_chars)
    raw_submatches = data_map.get("submatches")
    submatches: list[SearchSubmatch] = []
    if isinstance(raw_submatches, list):
        for raw_sub in cast(list[Any], raw_submatches):
            if not isinstance(raw_sub, dict):
                continue
            sub_map = cast(dict[str, Any], raw_sub)
            start = sub_map.get("start")
            end = sub_map.get("end")
            if isinstance(start, int) and isinstance(end, int) and start >= 0 and end >= start:
                char_start = min(_byte_offset_to_char_index(line_bytes, start), len(line_text))
                char_end = min(_byte_offset_to_char_index(line_bytes, end), len(line_text))
                submatches.append(
                    SearchSubmatch(
                        start=char_start,
                        end=max(char_start, char_end),
                        text=_rg_text(sub_map.get("match")),
                    )
                )
    return rel_path, line_num, line_text, submatches


async def _terminate_subprocess(proc: asyncio.subprocess.Process) -> None:
    if proc.returncode is not None:
        return
    with contextlib.suppress(ProcessLookupError):
        proc.terminate()
    try:
        await asyncio.wait_for(proc.wait(), timeout=1.0)
    except TimeoutError:
        with contextlib.suppress(ProcessLookupError):
            proc.kill()
        with contextlib.suppress(OSError):
            await proc.wait()


def _scan_dir_children_sync(root_real_str: str, dir_path: Path, rel_dir: str) -> list[tuple[str, Path, bool]]:
    entries: list[tuple[str, Path, bool]] = []
    try:
        with os.scandir(dir_path) as iterator:
            for dirent in iterator:
                if dirent.name in _VCS_DIR_NAMES:
                    continue
                resolved_str = os.path.realpath(dirent.path)
                if not is_within_root(root_real_str, resolved_str):
                    continue
                try:
                    st = os.stat(resolved_str)
                except OSError:
                    continue
                is_dir = stat.S_ISDIR(st.st_mode)
                if not is_dir and not stat.S_ISREG(st.st_mode):
                    continue
                rel_posix = f"{rel_dir}/{dirent.name}" if rel_dir else dirent.name
                entries.append((rel_posix, Path(resolved_str), is_dir))
    except OSError:
        return []
    entries.sort(key=lambda item: item[0].lower())
    return entries


def _search_file_contents_sync(
    file_path: Path,
    rel_path: str,
    pattern: re.Pattern[str],
    *,
    max_file_bytes: int,
    max_matches: int,
    max_line_chars: int,
) -> list[SearchMatchItem]:
    try:
        st = os.stat(file_path)
    except OSError:
        return []
    if not stat.S_ISREG(st.st_mode) or st.st_size == 0 or st.st_size > max_file_bytes:
        return []
    try:
        raw_bytes = file_path.read_bytes()
    except OSError:
        return []
    if len(raw_bytes) > max_file_bytes:
        return []
    if is_binary_sample(raw_bytes[:_BINARY_SNIFF_BYTES], is_partial=len(raw_bytes) > _BINARY_SNIFF_BYTES):
        return []
    try:
        text = raw_bytes.decode("utf-8")
    except UnicodeDecodeError:
        return []

    language = detect_language(rel_path)
    matches: list[SearchMatchItem] = []
    for line_idx, raw_line in enumerate(text.splitlines(), start=1):
        found = list(pattern.finditer(raw_line))
        if not found:
            continue
        clipped = _clip_line(raw_line, max_line_chars)
        submatches = [
            SearchSubmatch(
                start=min(m.start(), len(clipped)),
                end=min(m.end(), len(clipped)),
                text=m.group(0),
            )
            for m in found
        ]
        matches.append(
            SearchMatchItem(
                path=rel_path,
                kind="content",
                language=language,
                line_number=line_idx,
                line_text=clipped,
                submatches=submatches,
            )
        )
        if len(matches) >= max_matches:
            break
    return matches


def _rank_name_match(rel_path: str, query: str, pattern: re.Pattern[str] | None) -> tuple[int, str] | None:
    if pattern is None:
        return (2, rel_path.lower())
    basename = rel_path.rsplit("/", 1)[-1]
    base_match = pattern.search(basename)
    if base_match is not None:
        is_prefix = base_match.start() == 0
        is_exact = basename == query or basename.lower() == query.lower()
        rank = 0 if is_exact else (1 if is_prefix else 2)
        return (rank, rel_path.lower())
    if pattern.search(rel_path) is not None:
        return (3, rel_path.lower())
    return None


class SearchService:
    """工作区文件名与全文检索服务，支持 `rg --json` 与纯 Python 异步扫描。"""

    def __init__(
        self,
        db: V2Database | None = None,
        *,
        worktree_repo: WorktreeRepository | None = None,
        config: SearchServiceConfig | None = None,
    ) -> None:
        self._worktree_repo = worktree_repo or (WorktreeRepository(db) if db is not None else None)
        self._config = config or SearchServiceConfig()

    @property
    def config(self) -> SearchServiceConfig:
        """返回当前检索服务配置。"""
        return self._config

    def _resolve_rg_binary(self) -> str | None:
        configured = self._config.rg_executable
        if configured is not None:
            return configured or None
        return shutil.which("rg")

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
        effective_limit = self._config.default_limit if limit is None else limit
        if effective_limit < 1 or effective_limit > self._config.max_limit:
            raise InvalidSearchQueryError(
                reason=f"limit must be between 1 and {self._config.max_limit}.",
            )

        root_real = await asyncio.to_thread(_resolve_root_real_sync, Path(root))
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

        logger.debug(
            "工作区检索完成 root={} mode={} engine={} hits={} truncated={}",
            root_real,
            mode,
            engine,
            len(items),
            truncated,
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

    async def _collect_files_python(self, root_real: Path) -> tuple[list[tuple[str, Path]], bool]:
        root_str = str(root_real)
        visited_dirs: set[str] = {root_str}
        queue: deque[tuple[Path, str]] = deque([(root_real, "")])
        files: list[tuple[str, Path]] = []
        capped = False

        while queue:
            current_dir, rel_dir = queue.popleft()
            children = await asyncio.to_thread(_scan_dir_children_sync, root_str, current_dir, rel_dir)
            if not children:
                continue
            ignored_set = await compute_ignored_paths(
                root_real,
                [(rel, is_dir) for rel, _, is_dir in children],
            )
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
                    capped = True
                    return files, capped
        return files, capped

    async def _list_files_rg(self, root_real: Path, rg_bin: str) -> tuple[list[str], bool]:
        argv = [rg_bin, "--files", "--no-require-git", "--color=never", *_RG_EXCLUDE_VCS, "."]
        proc = await asyncio.create_subprocess_exec(
            *argv,
            cwd=str(root_real),
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            limit=_STREAM_READER_LIMIT,
        )
        paths: list[str] = []
        capped = False
        try:
            stdout_stream = proc.stdout
            if stdout_stream is None:
                return [], False
            paths, capped = await asyncio.wait_for(
                self._drain_rg_file_lines(stdout_stream),
                timeout=self._config.timeout_seconds,
            )
            if not capped:
                await asyncio.wait_for(proc.wait(), timeout=self._config.timeout_seconds)
        except TimeoutError as exc:
            await _terminate_subprocess(proc)
            raise SearchTimeoutError(timeout_seconds=self._config.timeout_seconds) from exc
        finally:
            await asyncio.shield(_terminate_subprocess(proc))

        contained = await asyncio.to_thread(_filter_contained_paths_sync, str(root_real), paths)
        return [rel for rel in paths if rel in contained], capped

    async def _drain_rg_file_lines(self, stdout_stream: asyncio.StreamReader) -> tuple[list[str], bool]:
        paths: list[str] = []
        bytes_read = 0
        while True:
            raw_line = await stdout_stream.readline()
            if not raw_line:
                return paths, False
            bytes_read += len(raw_line)
            if bytes_read > self._config.max_output_bytes:
                return paths, True
            rel = _normalize_rel_path(raw_line.decode("utf-8", errors="replace").strip())
            if rel is None:
                continue
            paths.append(rel)
            if len(paths) >= self._config.max_scanned_files:
                return paths, True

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
                logger.warning("rg 文件名枚举失败，转用纯 Python 扫描 root={} err={}", root_real, exc)

        if engine == "python":
            collected, scan_capped = await self._collect_files_python(root_real)
            file_paths = [rel for rel, _ in collected]

        pattern = _compile_query_regex(query, case_sensitive=case_sensitive, whole_word=whole_word) if query else None
        ranked: list[tuple[tuple[int, str], str]] = []
        for rel in file_paths:
            score = _rank_name_match(rel, query, pattern)
            if score is not None:
                ranked.append((score, rel))
        ranked.sort(key=lambda item: item[0])

        truncated = scan_capped or len(ranked) > limit
        items = [
            SearchMatchItem(
                path=rel,
                kind="name",
                language=detect_language(rel),
            )
            for _, rel in ranked[:limit]
        ]
        return items, truncated, engine

    def _build_rg_content_argv(
        self,
        rg_bin: str,
        *,
        query: str,
        case_sensitive: bool,
        whole_word: bool,
    ) -> list[str]:
        argv = [
            rg_bin,
            "--json",
            "--no-require-git",
            "--max-count",
            str(self._config.max_count_per_file),
            "--fixed-strings",
            "--color=never",
            "--no-messages",
            "--case-sensitive" if case_sensitive else "--ignore-case",
        ]
        if whole_word:
            argv.append("--word-regexp")
        argv.extend([*_RG_EXCLUDE_VCS, "--", query, "."])
        return argv

    async def _drain_rg_content_lines(
        self,
        stdout_stream: asyncio.StreamReader,
        *,
        collect_cap: int,
    ) -> tuple[list[tuple[str, int, str, list[SearchSubmatch]]], bool]:
        raw_matches: list[tuple[str, int, str, list[SearchSubmatch]]] = []
        bytes_read = 0
        while True:
            try:
                raw_line = await stdout_stream.readline()
            except ValueError:
                return raw_matches, True
            if not raw_line:
                return raw_matches, False
            bytes_read += len(raw_line)
            if bytes_read > self._config.max_output_bytes:
                return raw_matches, True
            parsed = _parse_rg_match_line(raw_line, max_line_chars=self._config.max_line_chars)
            if parsed is None:
                continue
            raw_matches.append(parsed)
            if len(raw_matches) >= collect_cap:
                return raw_matches, True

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
        argv = self._build_rg_content_argv(
            rg_bin,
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
            limit=_STREAM_READER_LIMIT,
        )
        raw_matches: list[tuple[str, int, str, list[SearchSubmatch]]] = []
        truncated = False
        collect_cap = limit + 32

        try:
            stdout_stream = proc.stdout
            if stdout_stream is None:
                return [], False
            raw_matches, truncated = await asyncio.wait_for(
                self._drain_rg_content_lines(stdout_stream, collect_cap=collect_cap),
                timeout=self._config.timeout_seconds,
            )
            if not truncated:
                await asyncio.wait_for(proc.wait(), timeout=self._config.timeout_seconds)
        except TimeoutError as exc:
            await _terminate_subprocess(proc)
            raise SearchTimeoutError(timeout_seconds=self._config.timeout_seconds) from exc
        finally:
            await asyncio.shield(_terminate_subprocess(proc))

        unique_paths = list({item[0] for item in raw_matches})
        contained = await asyncio.to_thread(_filter_contained_paths_sync, str(root_real), unique_paths)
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
        pattern = _compile_query_regex(query, case_sensitive=case_sensitive, whole_word=whole_word)
        files, scan_capped = await self._collect_files_python(root_real)
        items: list[SearchMatchItem] = []
        truncated = scan_capped

        for rel_path, resolved_path in files:
            remaining = limit + 1 - len(items)
            per_file_cap = min(self._config.max_count_per_file, remaining)
            file_hits = await asyncio.to_thread(
                _search_file_contents_sync,
                resolved_path,
                rel_path,
                pattern,
                max_file_bytes=self._config.max_file_bytes,
                max_matches=per_file_cap,
                max_line_chars=self._config.max_line_chars,
            )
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
        result: tuple[list[SearchMatchItem], bool] | None = None
        try:
            result = await self._search_contents_rg(
                root_real,
                rg_bin,
                query=query,
                case_sensitive=case_sensitive,
                whole_word=whole_word,
                limit=limit,
            )
        except (FileNotFoundError, OSError) as exc:
            logger.warning("rg 全文检索启动失败，转用纯 Python 扫描 root={} err={}", root_real, exc)
        return result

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
