# pyright: strict
"""工作区检索模型、`rg --json` 解析与纯 Python 异步扫描辅助原语。"""

from __future__ import annotations

import asyncio
import base64
import contextlib
import json
import os
import re
import stat
from pathlib import Path
from typing import Any, Literal, cast

from pydantic import BaseModel, ConfigDict, Field

from ello.core.errors import ResourceNotFoundError
from ello.services.workspace.file_io import (
    DEFAULT_MAX_FILE_BYTES,
    contains_vcs_segment,
    detect_language,
    is_binary_sample,
)
from ello.services.workspace.gitignore import is_within_root

type SearchMode = Literal["names", "contents"]
type SearchEngine = Literal["rg", "python"]

DEFAULT_SEARCH_LIMIT = 100
MAX_SEARCH_LIMIT = 200
MAX_SEARCH_QUERY_LENGTH = 256
DEFAULT_MAX_CONCURRENT_SEARCHES = 8
DEFAULT_MAX_CONCURRENT_PER_WORKTREE = 2
DEFAULT_RG_MAX_COUNT = 200
DEFAULT_SEARCH_TIMEOUT_SECONDS = 15.0
DEFAULT_MAX_OUTPUT_BYTES = 4 * 1024 * 1024
DEFAULT_MAX_LINE_CHARS = 500
DEFAULT_MAX_SCANNED_FILES = 20_000

BINARY_SNIFF_BYTES = 8192
STREAM_READER_LIMIT = 1024 * 1024
VCS_DIR_NAMES: frozenset[str] = frozenset({".git", ".hg", ".svn", ".jj"})
RG_EXCLUDE_VCS: tuple[str, ...] = (
    "--glob",
    "!.git",
    "--glob",
    "!.hg",
    "--glob",
    "!.svn",
    "--glob",
    "!.jj",
)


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
    max_query_length: int = Field(default=MAX_SEARCH_QUERY_LENGTH, ge=1, le=1024)
    max_concurrent_searches: int = Field(default=DEFAULT_MAX_CONCURRENT_SEARCHES, ge=1, le=64)
    max_concurrent_per_worktree: int = Field(default=DEFAULT_MAX_CONCURRENT_PER_WORKTREE, ge=1, le=16)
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


def resolve_root_real_sync(root: Path) -> Path:
    """解析工作区根目录真实路径并校验其为有效目录。"""
    resolved_str = os.path.realpath(str(root))
    if not os.path.isdir(resolved_str):
        raise ResourceNotFoundError(entity="worktree_root", entity_id=str(root))
    return Path(resolved_str)


def normalize_rel_path(raw: str) -> str | None:
    """规范化搜索结果相对路径，过滤 NUL 字节与 `..` 段。"""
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


def filter_contained_paths_sync(root_real_str: str, rel_paths: list[str]) -> set[str]:
    """过滤出真实路径严格位于工作区根目录之内且不指向 VCS 目录的相对路径集合。"""
    valid: set[str] = set()
    for rel in rel_paths:
        if any(part.lower() in VCS_DIR_NAMES for part in rel.replace("\\", "/").split("/")):
            continue
        target_real = os.path.realpath(os.path.join(root_real_str, rel))
        if is_within_root(root_real_str, target_real) and not contains_vcs_segment(root_real_str, target_real):
            valid.add(rel)
    return valid


def compile_query_regex(query: str, *, case_sensitive: bool, whole_word: bool) -> re.Pattern[str]:
    """将固定字符串查询编译为支持大小写与全词边界的正则表达式。"""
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
    return stripped if len(stripped) <= max_chars else stripped[:max_chars]


def _parse_rg_submatches(raw_submatches: Any, line_bytes: bytes, line_text: str) -> list[SearchSubmatch]:
    if not isinstance(raw_submatches, list):
        return []
    submatches: list[SearchSubmatch] = []
    line_len = len(line_text)
    for raw_sub in cast(list[Any], raw_submatches):
        if not isinstance(raw_sub, dict):
            continue
        sub_map = cast(dict[str, Any], raw_sub)
        start = sub_map.get("start")
        end = sub_map.get("end")
        if not (isinstance(start, int) and isinstance(end, int) and start >= 0 and end >= start):
            continue
        char_start = min(_byte_offset_to_char_index(line_bytes, start), line_len)
        char_end = min(_byte_offset_to_char_index(line_bytes, end), line_len)
        submatches.append(
            SearchSubmatch(
                start=char_start,
                end=max(char_start, char_end),
                text=_rg_text(sub_map.get("match")),
            )
        )
    return submatches


def parse_rg_match_line(raw_line: bytes, *, max_line_chars: int) -> tuple[str, int, str, list[SearchSubmatch]] | None:
    """解析 `rg --json` 输出的单行 `match` JSON 事件。"""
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
    rel_path = normalize_rel_path(_rg_text(data_map.get("path")))
    line_num = data_map.get("line_number")
    if rel_path is None or not isinstance(line_num, int) or line_num < 1:
        return None

    lines_field = data_map.get("lines")
    line_bytes = _rg_bytes(lines_field)
    line_text = _clip_line(_rg_text(lines_field), max_line_chars)
    submatches = _parse_rg_submatches(data_map.get("submatches"), line_bytes, line_text)
    return rel_path, line_num, line_text, submatches


async def terminate_subprocess(proc: asyncio.subprocess.Process) -> None:
    """优雅终止并兜底强杀搜索子进程。"""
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


def _inspect_scan_dirent(
    root_real_str: str,
    rel_dir: str,
    dirent: os.DirEntry[str],
) -> tuple[str, Path, bool] | None:
    if dirent.name.lower() in VCS_DIR_NAMES:
        return None
    resolved_str = os.path.realpath(dirent.path)
    if not is_within_root(root_real_str, resolved_str) or contains_vcs_segment(root_real_str, resolved_str):
        return None
    try:
        st = os.stat(resolved_str)
    except OSError:
        return None
    is_dir = stat.S_ISDIR(st.st_mode)
    if not is_dir and not stat.S_ISREG(st.st_mode):
        return None
    rel_posix = f"{rel_dir}/{dirent.name}" if rel_dir else dirent.name
    return (rel_posix, Path(resolved_str), is_dir)


def scan_dir_children_sync(root_real_str: str, dir_path: Path, rel_dir: str) -> list[tuple[str, Path, bool]]:
    """扫描目录直接子项，过滤 VCS 目录与越界软链并按路径排序。"""
    try:
        with os.scandir(dir_path) as iterator:
            dirents = list(iterator)
    except OSError:
        return []
    entries: list[tuple[str, Path, bool]] = []
    for dirent in dirents:
        item = _inspect_scan_dirent(root_real_str, rel_dir, dirent)
        if item is not None:
            entries.append(item)
    entries.sort(key=lambda item: item[0].lower())
    return entries


def _read_searchable_text_sync(file_path: Path, max_file_bytes: int) -> str | None:
    try:
        st = os.stat(file_path)
    except OSError:
        return None
    if not stat.S_ISREG(st.st_mode) or st.st_size == 0 or st.st_size > max_file_bytes:
        return None
    try:
        raw_bytes = file_path.read_bytes()
    except OSError:
        return None
    if len(raw_bytes) > max_file_bytes:
        return None
    if is_binary_sample(raw_bytes[:BINARY_SNIFF_BYTES], is_partial=len(raw_bytes) > BINARY_SNIFF_BYTES):
        return None
    try:
        return raw_bytes.decode("utf-8")
    except UnicodeDecodeError:
        return None


def search_file_contents_sync(
    file_path: Path,
    rel_path: str,
    pattern: re.Pattern[str],
    *,
    max_file_bytes: int,
    max_matches: int,
    max_line_chars: int,
) -> list[SearchMatchItem]:
    """在单个 UTF-8 文本文件内执行正则行匹配并返回带子区间的命中列表。"""
    text = _read_searchable_text_sync(file_path, max_file_bytes)
    if text is None:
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


def rank_name_match(rel_path: str, query: str, pattern: re.Pattern[str] | None) -> tuple[int, str] | None:
    """对文件名匹配结果按精确、前缀、基名命中、路径命中四档排序打分。"""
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


def build_rg_content_argv(
    rg_bin: str,
    *,
    max_count_per_file: int,
    query: str,
    case_sensitive: bool,
    whole_word: bool,
) -> list[str]:
    """构造 `rg --json` 全文检索参数数组。"""
    argv = [
        rg_bin,
        "--json",
        "--no-require-git",
        "--max-count",
        str(max_count_per_file),
        "--fixed-strings",
        "--color=never",
        "--no-messages",
        "--case-sensitive" if case_sensitive else "--ignore-case",
    ]
    if whole_word:
        argv.append("--word-regexp")
    argv.extend([*RG_EXCLUDE_VCS, "--", query, "."])
    return argv


async def drain_rg_file_lines(
    stdout_stream: asyncio.StreamReader,
    *,
    max_output_bytes: int,
    max_scanned_files: int,
) -> tuple[list[str], bool]:
    """有界读取 `rg --files` 输出流并规范化路径。"""
    paths: list[str] = []
    bytes_read = 0
    while True:
        raw_line = await stdout_stream.readline()
        if not raw_line:
            return paths, False
        bytes_read += len(raw_line)
        if bytes_read > max_output_bytes:
            return paths, True
        rel = normalize_rel_path(raw_line.decode("utf-8", errors="replace").strip())
        if rel is None:
            continue
        paths.append(rel)
        if len(paths) >= max_scanned_files:
            return paths, True


async def drain_rg_content_lines(
    stdout_stream: asyncio.StreamReader,
    *,
    collect_cap: int,
    max_output_bytes: int,
    max_line_chars: int,
) -> tuple[list[tuple[str, int, str, list[SearchSubmatch]]], bool]:
    """有界读取 `rg --json` 内容匹配流。"""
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
        if bytes_read > max_output_bytes:
            return raw_matches, True
        parsed = parse_rg_match_line(raw_line, max_line_chars=max_line_chars)
        if parsed is None:
            continue
        raw_matches.append(parsed)
        if len(raw_matches) >= collect_cap:
            return raw_matches, True


__all__ = [
    "BINARY_SNIFF_BYTES",
    "DEFAULT_MAX_LINE_CHARS",
    "DEFAULT_MAX_OUTPUT_BYTES",
    "DEFAULT_MAX_SCANNED_FILES",
    "DEFAULT_RG_MAX_COUNT",
    "DEFAULT_SEARCH_LIMIT",
    "DEFAULT_SEARCH_TIMEOUT_SECONDS",
    "MAX_SEARCH_LIMIT",
    "RG_EXCLUDE_VCS",
    "STREAM_READER_LIMIT",
    "VCS_DIR_NAMES",
    "SearchEngine",
    "SearchMatchItem",
    "SearchMode",
    "SearchResponse",
    "SearchServiceConfig",
    "SearchSubmatch",
    "build_rg_content_argv",
    "compile_query_regex",
    "drain_rg_content_lines",
    "drain_rg_file_lines",
    "filter_contained_paths_sync",
    "normalize_rel_path",
    "parse_rg_match_line",
    "rank_name_match",
    "resolve_root_real_sync",
    "scan_dir_children_sync",
    "search_file_contents_sync",
    "terminate_subprocess",
]
