# pyright: strict
"""工作区文件树懒加载、强 ETag 原子读写、路径防逃逸与 `.gitignore` 过滤服务。"""

from __future__ import annotations

import asyncio
import codecs
import hashlib
import os
import re
import shutil
import stat
import tempfile
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Literal
from weakref import WeakValueDictionary

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.errors import (
    DomainError,
    EtagConflictError,
    HardBlockedL3Error,
    ResourceNotFoundError,
)
from ello.db import V2Database
from ello.repositories.v2 import WorktreeRepository

ETagConflictError = EtagConflictError

DEFAULT_MAX_FILE_BYTES = 2 * 1024 * 1024
DEFAULT_PREVIEW_BYTES = 64 * 1024
DEFAULT_TREE_DEPTH = 2
MAX_TREE_DEPTH = 10
DEFAULT_MAX_TREE_ENTRIES = 1000
MAX_TREE_ENTRIES = 5000

_BINARY_SNIFF_BYTES = 8192
_BINARY_CONTROL_RATIO_THRESHOLD = 0.30
_HASH_CHUNK_BYTES = 64 * 1024
_GIT_IGNORE_TIMEOUT_SECONDS = 10.0
_VCS_DIR_NAMES: frozenset[str] = frozenset({".git", ".hg", ".svn", ".jj"})
_ALLOWED_CONTROL_BYTES: frozenset[int] = frozenset({8, 9, 10, 12, 13, 27})

_FILENAME_LANGUAGE_MAP: dict[str, str] = {
    "dockerfile": "dockerfile",
    "makefile": "makefile",
    "gnumakefile": "makefile",
    "cmakelists.txt": "cmake",
    "justfile": "just",
    "gemfile": "ruby",
    "rakefile": "ruby",
    "podfile": "ruby",
    "vagrantfile": "ruby",
    "jenkinsfile": "groovy",
    "procfile": "procfile",
    ".gitignore": "gitignore",
    ".dockerignore": "dockerignore",
    ".editorconfig": "ini",
    ".env": "dotenv",
    ".bashrc": "shell",
    ".zshrc": "shell",
    ".profile": "shell",
    "cargo.lock": "toml",
    "uv.lock": "toml",
}

_EXTENSION_LANGUAGE_MAP: dict[str, str] = {
    ".py": "python",
    ".pyi": "python",
    ".pyw": "python",
    ".ts": "typescript",
    ".mts": "typescript",
    ".cts": "typescript",
    ".tsx": "tsx",
    ".js": "javascript",
    ".mjs": "javascript",
    ".cjs": "javascript",
    ".jsx": "jsx",
    ".rs": "rust",
    ".go": "go",
    ".java": "java",
    ".kt": "kotlin",
    ".kts": "kotlin",
    ".swift": "swift",
    ".c": "c",
    ".h": "c",
    ".cc": "cpp",
    ".cpp": "cpp",
    ".cxx": "cpp",
    ".hpp": "cpp",
    ".hh": "cpp",
    ".cs": "csharp",
    ".rb": "ruby",
    ".php": "php",
    ".html": "html",
    ".htm": "html",
    ".css": "css",
    ".scss": "scss",
    ".sass": "sass",
    ".less": "less",
    ".json": "json",
    ".jsonc": "jsonc",
    ".jsonl": "jsonl",
    ".yaml": "yaml",
    ".yml": "yaml",
    ".toml": "toml",
    ".xml": "xml",
    ".svg": "xml",
    ".sql": "sql",
    ".graphql": "graphql",
    ".gql": "graphql",
    ".md": "markdown",
    ".mdx": "mdx",
    ".rst": "rst",
    ".txt": "plaintext",
    ".sh": "shell",
    ".bash": "shell",
    ".zsh": "shell",
    ".fish": "fish",
    ".ps1": "powershell",
    ".bat": "batch",
    ".cmd": "batch",
    ".ini": "ini",
    ".cfg": "ini",
    ".conf": "ini",
    ".env": "dotenv",
    ".proto": "protobuf",
    ".tf": "terraform",
    ".tfvars": "terraform",
    ".hcl": "hcl",
    ".vue": "vue",
    ".svelte": "svelte",
    ".astro": "astro",
    ".zig": "zig",
    ".ex": "elixir",
    ".exs": "elixir",
    ".erl": "erlang",
    ".hs": "haskell",
    ".lua": "lua",
    ".r": "r",
    ".scala": "scala",
    ".dart": "dart",
    ".pl": "perl",
    ".pm": "perl",
    ".clj": "clojure",
    ".cljs": "clojure",
    ".ml": "ocaml",
    ".mli": "ocaml",
    ".nim": "nim",
    ".nix": "nix",
    ".csv": "csv",
    ".tsv": "tsv",
    ".diff": "diff",
    ".patch": "diff",
}


class WorkspaceDomainError(DomainError):
    """工作区基础设施领域异常基类，复用 Ello v2 统一错误信封结构。"""

    error_code: str = "WORKSPACE_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Workspace operation failed."

    def to_envelope(self) -> dict[str, JsonValue]:
        """构造符合 v2 协议约定的统一错误信封。"""
        return {
            "error": {
                "code": self.error_code,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


class InvalidWorkspacePathError(WorkspaceDomainError):
    """工作区相对路径格式非法（如反斜杠、空路径或非法段）。"""

    error_code = "INVALID_WORKSPACE_PATH"
    http_status = 400
    retryable = False
    default_message = "Invalid workspace relative path."

    def __init__(self, *, path: str, reason: str, message: str | None = None) -> None:
        super().__init__(
            message or f"Invalid workspace path '{path}': {reason}",
            details={"path": path, "reason": reason},
        )


class WorkspacePathKindError(WorkspaceDomainError):
    """目标路径类型不匹配（例如以文件方式读取目录或以目录方式列举文件）。"""

    error_code = "INVALID_PATH_KIND"
    http_status = 400
    retryable = False
    default_message = "Target workspace path has an unexpected file type."

    def __init__(self, *, path: str, expected: str, actual: str, message: str | None = None) -> None:
        super().__init__(
            message or f"Workspace path '{path}' expected {expected}, got {actual}.",
            details={"path": path, "expected": expected, "actual": actual},
        )


class FileTooLargeError(WorkspaceDomainError):
    """文件体积超过单文件整读/整写上限（默认 2MB）。"""

    error_code = "FILE_TOO_LARGE"
    http_status = 413
    retryable = False
    default_message = "File exceeds the maximum allowed size for whole-file operations."

    def __init__(self, *, path: str, size_bytes: int, max_bytes: int, message: str | None = None) -> None:
        super().__init__(
            message or f"File '{path}' is {size_bytes} bytes, exceeding limit of {max_bytes} bytes.",
            details={"path": path, "size_bytes": size_bytes, "max_bytes": max_bytes},
        )


class FileServiceConfig(BaseModel):
    """`FileService` 不可变配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    max_file_bytes: int = Field(default=DEFAULT_MAX_FILE_BYTES, ge=1)
    preview_bytes: int = Field(default=DEFAULT_PREVIEW_BYTES, ge=1)
    default_tree_depth: int = Field(default=DEFAULT_TREE_DEPTH, ge=1, le=MAX_TREE_DEPTH)
    max_tree_depth: int = Field(default=MAX_TREE_DEPTH, ge=1, le=20)
    default_max_tree_entries: int = Field(default=DEFAULT_MAX_TREE_ENTRIES, ge=1, le=MAX_TREE_ENTRIES)
    max_tree_entries: int = Field(default=MAX_TREE_ENTRIES, ge=1, le=20_000)
    git_ignore_timeout_seconds: float = Field(default=_GIT_IGNORE_TIMEOUT_SECONDS, gt=0)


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
class _RawDirEntry:
    name: str
    rel_posix: str
    logical_path: Path
    resolved_path: Path
    is_dir: bool
    size_bytes: int | None


@dataclass(frozen=True, slots=True)
class _IgnoreRule:
    base_rel: str
    negated: bool
    dir_only: bool
    anchored: bool
    regex: re.Pattern[str]


def is_within_root(root_real: str, target_real: str) -> bool:
    """校验规范路径 `target_real` 是否严格位于 `root_real` 之内。"""
    try:
        return os.path.commonpath([root_real, target_real]) == root_real
    except ValueError:
        return False


def _validate_relative_segments(raw_path: str, *, allow_root: bool) -> list[str]:
    if "\x00" in raw_path:
        raise HardBlockedL3Error(
            "Workspace path contains a NUL byte.",
            details={"path": raw_path},
        )
    if "\\" in raw_path:
        raise InvalidWorkspacePathError(path=raw_path, reason="Backslashes are not allowed.")
    if raw_path.startswith("/"):
        raise HardBlockedL3Error(
            "Absolute workspace paths are forbidden.",
            details={"path": raw_path},
        )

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
            raise HardBlockedL3Error(
                "Path escapes worktree root boundary.",
                details={"path": raw_rel_path},
            )

    return ContainedPath(
        root_real=Path(root_real_str),
        logical=Path(current),
        resolved=Path(resolved_str),
        rel_posix="/".join(segments),
    )


def compute_etag(raw_bytes: bytes) -> str:
    """计算文件强 ETag：`sha256(bytes)[:16]`。"""
    return hashlib.sha256(raw_bytes).hexdigest()[:16]


def _hash_file_streaming(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        while chunk := handle.read(_HASH_CHUNK_BYTES):
            digest.update(chunk)
    return digest.hexdigest()[:16]


def is_binary_sample(sample: bytes, *, is_partial: bool = False) -> bool:
    """基于 NUL 字节、UTF-8 合法性与控制字节比例判断内容是否为二进制。"""
    if not sample:
        return False
    if b"\x00" in sample:
        return True
    decoder = codecs.getincrementaldecoder("utf-8")()
    try:
        decoder.decode(sample, final=not is_partial)
    except UnicodeDecodeError:
        return True

    control_count = sum(1 for byte in sample if (byte < 32 and byte not in _ALLOWED_CONTROL_BYTES) or byte == 127)
    return (control_count / len(sample)) > _BINARY_CONTROL_RATIO_THRESHOLD


def detect_language(rel_path: str, *, is_binary: bool = False) -> str:
    """根据文件名与扩展名推断开放语言标识符（纯 string，不限制为窄枚举）。"""
    if is_binary:
        return "binary"
    basename = rel_path.rsplit("/", 1)[-1]
    lower_name = basename.lower()
    if lower_name in _FILENAME_LANGUAGE_MAP:
        return _FILENAME_LANGUAGE_MAP[lower_name]
    if lower_name.startswith(".env."):
        return "dotenv"
    if lower_name.startswith("dockerfile."):
        return "dockerfile"

    suffix = Path(lower_name).suffix
    if suffix in _EXTENSION_LANGUAGE_MAP:
        return _EXTENSION_LANGUAGE_MAP[suffix]
    if suffix and len(suffix) <= 12:
        stem = suffix[1:]
        if stem.isalnum():
            return stem
    return "plaintext"


def _has_git_marker(root_real: Path) -> bool:
    return any((candidate / ".git").exists() for candidate in (root_real, *root_real.parents))


def _compile_gitignore_glob(pattern: str) -> re.Pattern[str]:
    parts: list[str] = ["^"]
    idx = 0
    length = len(pattern)
    while idx < length:
        char = pattern[idx]
        if char == "*":
            if idx + 1 < length and pattern[idx + 1] == "*":
                idx += 2
                if idx < length and pattern[idx] == "/":
                    parts.append("(?:.*/)?")
                    idx += 1
                else:
                    parts.append(".*")
            else:
                parts.append("[^/]*")
                idx += 1
        elif char == "?":
            parts.append("[^/]")
            idx += 1
        elif char == "[":
            end = pattern.find("]", idx + 1)
            if end == -1:
                parts.append(re.escape(char))
                idx += 1
            else:
                content = pattern[idx + 1 : end]
                if content.startswith("!"):
                    content = "^" + content[1:]
                parts.append(f"[{content}]")
                idx = end + 1
        else:
            parts.append(re.escape(char))
            idx += 1
    parts.append("$")
    return re.compile("".join(parts))


def _parse_gitignore_line(raw_line: str, base_rel: str) -> _IgnoreRule | None:
    line = raw_line.rstrip("\r\n")
    if not line or line.lstrip().startswith("#"):
        return None
    if line.startswith(r"\#") or line.startswith(r"\!"):
        line = line[1:]
    negated = line.startswith("!")
    if negated:
        line = line[1:]
    if not line:
        return None
    dir_only = line.endswith("/")
    if dir_only:
        line = line.rstrip("/")
    if not line:
        return None
    anchored = line.startswith("/") or "/" in line
    pattern = line.lstrip("/")
    return _IgnoreRule(
        base_rel=base_rel,
        negated=negated,
        dir_only=dir_only,
        anchored=anchored,
        regex=_compile_gitignore_glob(pattern),
    )


def _load_gitignore_rules_for_dir(root_real: Path, rel_dir: str) -> list[_IgnoreRule]:
    rules: list[_IgnoreRule] = []
    dir_chain: list[str] = [""]
    if rel_dir:
        prefix = ""
        for part in rel_dir.split("/"):
            prefix = f"{prefix}/{part}" if prefix else part
            dir_chain.append(prefix)

    for rel_prefix in dir_chain:
        ignore_file = (root_real / rel_prefix / ".gitignore") if rel_prefix else (root_real / ".gitignore")
        try:
            if not ignore_file.is_file():
                continue
            resolved_file = os.path.realpath(str(ignore_file))
            if not is_within_root(str(root_real), resolved_file):
                continue
            content = ignore_file.read_text(encoding="utf-8", errors="replace")
        except OSError:
            continue
        for line in content.splitlines():
            parsed = _parse_gitignore_line(line, rel_prefix)
            if parsed is not None:
                rules.append(parsed)
    return rules


def _match_rule(rule: _IgnoreRule, rel_posix: str, *, is_dir: bool) -> bool:
    if rule.dir_only and not is_dir:
        return False
    if rule.base_rel:
        prefix = f"{rule.base_rel}/"
        if not rel_posix.startswith(prefix):
            return False
        sub_path = rel_posix[len(prefix) :]
    else:
        sub_path = rel_posix

    if rule.anchored:
        return rule.regex.match(sub_path) is not None
    basename = sub_path.rsplit("/", 1)[-1]
    return rule.regex.match(basename) is not None or rule.regex.match(sub_path) is not None


def match_local_gitignore(
    root_real: Path,
    candidates: Sequence[tuple[str, bool]],
) -> set[str]:
    """在无 Git 仓库环境中使用纯 Python `.gitignore` 规则集判定被忽略路径。"""
    if not candidates:
        return set()
    rules_cache: dict[str, list[_IgnoreRule]] = {}
    ignored: set[str] = set()
    for rel_posix, is_dir in candidates:
        parent_rel = rel_posix.rsplit("/", 1)[0] if "/" in rel_posix else ""
        rules = rules_cache.get(parent_rel)
        if rules is None:
            rules = _load_gitignore_rules_for_dir(root_real, parent_rel)
            rules_cache[parent_rel] = rules

        is_ignored = False
        for rule in rules:
            if _match_rule(rule, rel_posix, is_dir=is_dir):
                is_ignored = not rule.negated
        if is_ignored:
            ignored.add(rel_posix)
    return ignored


async def compute_ignored_paths(
    root_real: Path,
    candidates: Sequence[tuple[str, bool]],
    *,
    timeout_seconds: float = _GIT_IGNORE_TIMEOUT_SECONDS,
) -> set[str]:
    """批量判定候选相对路径集合中受 `.gitignore` 忽略的路径集合。"""
    if not candidates:
        return set()

    git_bin = shutil.which("git")
    has_git = await asyncio.to_thread(_has_git_marker, root_real)
    if git_bin is None or not has_git:
        return await asyncio.to_thread(match_local_gitignore, root_real, candidates)

    payload = ("\x00".join(rel for rel, _ in candidates) + "\x00").encode("utf-8")
    proc: asyncio.subprocess.Process | None = None
    try:
        proc = await asyncio.create_subprocess_exec(
            git_bin,
            "-C",
            str(root_real),
            "check-ignore",
            "--stdin",
            "-z",
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )
        stdout, stderr = await asyncio.wait_for(proc.communicate(payload), timeout=timeout_seconds)
    except (TimeoutError, OSError) as exc:
        logger.warning("git check-ignore 执行异常，转用本地规则匹配 root={} err={}", root_real, exc)
        if proc is not None and proc.returncode is None:
            proc.kill()
            await proc.wait()
        return await asyncio.to_thread(match_local_gitignore, root_real, candidates)

    if proc.returncode not in (0, 1):
        err_text = stderr.decode("utf-8", errors="replace").strip()
        logger.debug("git check-ignore 返回码 {} ({})，转用本地规则匹配", proc.returncode, err_text)
        return await asyncio.to_thread(match_local_gitignore, root_real, candidates)

    ignored: set[str] = set()
    for raw_item in stdout.split(b"\x00"):
        if not raw_item:
            continue
        decoded = raw_item.decode("utf-8", errors="replace").rstrip("/")
        if decoded:
            ignored.add(decoded)
    return ignored


def _scan_dir_entries_sync(root_real: Path, target_dir: Path, base_rel: str) -> list[_RawDirEntry]:
    root_str = str(root_real)
    entries: list[_RawDirEntry] = []
    with os.scandir(target_dir) as iterator:
        for dirent in iterator:
            name = dirent.name
            if name in _VCS_DIR_NAMES:
                continue
            logical = Path(dirent.path)
            resolved_str = os.path.realpath(dirent.path)
            if not is_within_root(root_str, resolved_str):
                continue
            try:
                st = os.stat(resolved_str)
            except OSError:
                continue
            is_dir = stat.S_ISDIR(st.st_mode)
            if not is_dir and not stat.S_ISREG(st.st_mode):
                continue
            rel_posix = f"{base_rel}/{name}" if base_rel else name
            entries.append(
                _RawDirEntry(
                    name=name,
                    rel_posix=rel_posix,
                    logical_path=logical,
                    resolved_path=Path(resolved_str),
                    is_dir=is_dir,
                    size_bytes=None if is_dir else st.st_size,
                )
            )
    entries.sort(key=lambda item: (0 if item.is_dir else 1, item.name.lower(), item.name))
    return entries


def _read_file_sync(
    root: Path,
    raw_rel_path: str,
    *,
    max_file_bytes: int,
    preview_bytes: int,
    allow_truncated: bool,
) -> FileContentResponse:
    contained = resolve_contained_path(root, raw_rel_path, allow_root=False)
    try:
        st = os.stat(contained.resolved)
    except FileNotFoundError as exc:
        raise ResourceNotFoundError(entity="file", entity_id=contained.rel_posix) from exc
    except OSError as exc:
        raise InvalidWorkspacePathError(
            path=contained.rel_posix,
            reason=exc.strerror or str(exc),
        ) from exc

    if stat.S_ISDIR(st.st_mode):
        raise WorkspacePathKindError(path=contained.rel_posix, expected="file", actual="dir")
    if not stat.S_ISREG(st.st_mode):
        raise WorkspacePathKindError(path=contained.rel_posix, expected="file", actual="special")

    size_bytes = st.st_size
    if size_bytes > max_file_bytes:
        if not allow_truncated:
            raise FileTooLargeError(path=contained.rel_posix, size_bytes=size_bytes, max_bytes=max_file_bytes)
        with contained.resolved.open("rb") as handle:
            preview_raw = handle.read(preview_bytes)
        is_bin = is_binary_sample(preview_raw[:_BINARY_SNIFF_BYTES], is_partial=True)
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

    with contained.resolved.open("rb") as handle:
        raw_bytes = handle.read(max_file_bytes + 1)
    if len(raw_bytes) > max_file_bytes:
        raise FileTooLargeError(path=contained.rel_posix, size_bytes=len(raw_bytes), max_bytes=max_file_bytes)

    etag = compute_etag(raw_bytes)
    is_bin = is_binary_sample(raw_bytes[:_BINARY_SNIFF_BYTES], is_partial=len(raw_bytes) > _BINARY_SNIFF_BYTES)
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


def _write_file_sync(
    root: Path,
    raw_rel_path: str,
    content: str,
    *,
    expected_etag: str,
    max_file_bytes: int,
) -> FileContentResponse:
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
        current_etag = _hash_file_streaming(contained.resolved)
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
    new_etag = compute_etag(payload)
    return FileContentResponse(
        path=contained.rel_posix,
        language=detect_language(contained.rel_posix, is_binary=False),
        etag=new_etag,
        size_bytes=len(payload),
        is_binary=False,
        truncated=False,
        content=content,
    )


class FileService:
    """工作区目录懒加载树与强 ETag 原子文件读写服务。"""

    def __init__(
        self,
        db: V2Database | None = None,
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

        state: list[int | bool] = [0, False]  # [count, truncated]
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
        logger.debug(
            "懒加载目录树完成 root={} path={} depth={} count={} truncated={}",
            contained.root_real,
            contained.rel_posix or ".",
            effective_depth,
            state[0],
            state[1],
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
        entry: _RawDirEntry,
        *,
        include_ignored: bool,
    ) -> bool:
        children = await asyncio.to_thread(_scan_dir_entries_sync, root_real, entry.resolved_path, entry.rel_posix)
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
        raw_entries = await asyncio.to_thread(_scan_dir_entries_sync, root_real, dir_path, base_rel)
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
        entry: _RawDirEntry,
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
            _read_file_sync,
            Path(root),
            path,
            max_file_bytes=self._config.max_file_bytes,
            preview_bytes=self._config.preview_bytes,
            allow_truncated=allow_truncated,
        )
        logger.debug(
            "读取工作区文件 path={} size={} is_binary={} truncated={}",
            result.path,
            result.size_bytes,
            result.is_binary,
            result.truncated,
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
        contained = await asyncio.to_thread(resolve_contained_path, root, path, allow_root=False)
        lock_key = str(contained.resolved)
        async with self._lock_for_path(lock_key):
            result = await asyncio.to_thread(
                _write_file_sync,
                Path(root),
                path,
                content,
                expected_etag=expected_etag,
                max_file_bytes=self._config.max_file_bytes,
            )
        logger.info(
            "原子写入工作区文件成功 path={} size={} etag={}",
            result.path,
            result.size_bytes,
            result.etag,
        )
        return result


__all__ = [
    "DEFAULT_MAX_FILE_BYTES",
    "DEFAULT_MAX_TREE_ENTRIES",
    "DEFAULT_PREVIEW_BYTES",
    "DEFAULT_TREE_DEPTH",
    "MAX_TREE_DEPTH",
    "MAX_TREE_ENTRIES",
    "ContainedPath",
    "ETagConflictError",
    "FileContentResponse",
    "FileService",
    "FileServiceConfig",
    "FileTooLargeError",
    "InvalidWorkspacePathError",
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
