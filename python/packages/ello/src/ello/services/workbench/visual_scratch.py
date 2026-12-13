# pyright: strict
"""会话隔离临时目录（`ELLO_CHAT_SCRATCH_DIR`）与 `::ello-visual` 零逃逸读取服务。

核心安全不变量（RFC-1D §2.2 & §4.1）：
1. 每个会话独享 `0700` 目录 `<ELLO_HOME>/chat-scratch/<sha256(session_id)[:32]>/`；
2. 裸 HTML 文件名严格校验 Unicode 字母数字起始 + `*.html`、长度 <= 180，拒绝 `..`、路径分隔符与 Windows 保留名；
3. 磁盘读取逐级使用 `O_RDONLY | O_NOFOLLOW` + `(dev, ino)` 核对与 `realpath` 边界校验，严防 Symlink 逃逸与 TOCTOU 替换；
4. HTML 体积硬上限 512 KiB；单张本地图片硬上限 8 MiB、单页内联图片总预算 16 MiB（最多 32 张），按真实魔法字节嗅探 MIME。
"""

from __future__ import annotations

import asyncio
import base64
import errno
import hashlib
import os
import re
import stat
import unicodedata
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Final
from urllib import request as _urllib_request
from urllib.parse import unquote, urlparse

from pydantic import BaseModel, ConfigDict, Field

from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.services.workspace._paths import (
    has_ntfs_ads_syntax,
    is_windows_drive_relative_path,
    is_windows_root_relative_path,
    strip_windows_extended_prefix,
)

from .errors import (
    VisualPayloadTooLargeError,
    VisualUnsupportedMediaError,
    VisualValidationError,
    WorkbenchPathForbiddenError,
)

ELLO_CHAT_SCRATCH_DIR_ENV: Final[str] = "ELLO_CHAT_SCRATCH_DIR"
VISUAL_MAX_HTML_BYTES: Final[int] = 512 * 1024
VISUAL_MAX_IMAGE_BYTES: Final[int] = 8 * 1024 * 1024
VISUAL_MAX_PAGE_IMAGES_BYTES: Final[int] = 16 * 1024 * 1024
VISUAL_MAX_PAGE_IMAGES_COUNT: Final[int] = 32
VISUAL_MAX_FILENAME_LEN: Final[int] = 180

_WINDOWS_RESERVED_RE: Final[re.Pattern[str]] = re.compile(
    r"^(con|prn|aux|nul|com[1-9]|lpt[1-9])(?:\.|$)",
    re.IGNORECASE,
)
_IMG_SRC_RE: Final[re.Pattern[str]] = re.compile(
    r"""(<img\b[^>]*?\bsrc\s*=\s*)(?:"([^"]+)"|'([^']+)')""",
    re.IGNORECASE,
)


class SessionVisualResponse(BaseModel):
    """`GET /v1/sessions/{sid}/visuals/{filename}` 返回契约，与前端 `SessionVisualPayload` 严格对齐。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    filename: str = Field(min_length=1)
    html: str
    revision: str = Field(min_length=1)
    has_local_images: bool = False
    local_images: dict[str, str] = Field(default_factory=dict)


@dataclass(frozen=True, slots=True)
class SafeImageReadResult:
    """经魔法字节嗅探与防逃逸校验后的本地图片字节与真实 MIME 类型。"""

    content: bytes
    media_type: str
    revision: str
    resolved_path: Path


def session_scratch_dir(ello_home: Path, session_id: str) -> Path:
    """计算指定会话对应的隔离临时目录路径 `<ELLO_HOME>/chat-scratch/<sha256(sid)[:32]>`。"""
    cleaned = session_id.strip()
    if not cleaned:
        raise VisualValidationError("Session ID must not be empty.")
    digest = hashlib.sha256(cleaned.encode("utf-8")).hexdigest()[:32]
    return ello_home.expanduser().resolve() / "chat-scratch" / digest


def ensure_session_scratch_dir_sync(ello_home: Path, session_id: str) -> Path:
    """幂等创建并加固（`0700`）指定会话的 `ELLO_CHAT_SCRATCH_DIR`。"""
    chat_root = ello_home.expanduser().resolve() / "chat-scratch"
    chat_root.mkdir(mode=0o700, parents=True, exist_ok=True)
    os.chmod(chat_root, 0o700)
    target = session_scratch_dir(ello_home, session_id)
    target.mkdir(mode=0o700, parents=True, exist_ok=True)
    os.chmod(target, 0o700)
    return target


async def ensure_session_scratch_dir(ello_home: Path, session_id: str) -> Path:
    """异步幂等创建并加固（`0700`）会话隔离临时目录。"""
    return await asyncio.to_thread(ensure_session_scratch_dir_sync, ello_home, session_id)


def _is_unicode_letter_or_number(ch: str) -> bool:
    cat = unicodedata.category(ch)
    return bool(cat) and cat[0] in ("L", "N")


def _is_allowed_filename_body_char(ch: str) -> bool:
    if ch in (".", "_", "-"):
        return True
    cat = unicodedata.category(ch)
    return bool(cat) and cat[0] in ("L", "M", "N")


def validate_visual_filename(raw_filename: str) -> str:
    """严格校验 `::ello-visual` 裸 `.html` 文件名，与前端 `validateElloVisualFilename` 100% 一致。"""
    trimmed = raw_filename.strip()
    if not trimmed or len(trimmed) > VISUAL_MAX_FILENAME_LEN:
        raise VisualValidationError(f"Invalid visual filename length: {raw_filename!r}")
    if "\x00" in trimmed or ".." in trimmed or "/" in trimmed or "\\" in trimmed or not trimmed.endswith(".html"):
        raise VisualValidationError(f"Visual filename must be a bare .html filename: {raw_filename!r}")
    if _WINDOWS_RESERVED_RE.match(trimmed):
        raise VisualValidationError(f"Visual filename uses a reserved name: {raw_filename!r}")
    stem = trimmed[: -len(".html")]
    if not stem or not _is_unicode_letter_or_number(stem[0]):
        raise VisualValidationError(f"Visual filename must start with a letter or digit: {raw_filename!r}")
    if not all(_is_allowed_filename_body_char(ch) for ch in stem[1:]):
        raise VisualValidationError(f"Visual filename contains disallowed characters: {raw_filename!r}")
    return trimmed


def sniff_image_mime(data: bytes) -> str | None:
    """依据文件头魔法字节嗅探真实图片 MIME 类型（绝不信任文件扩展名）。"""
    if len(data) < 4:
        return None
    if data.startswith(b"\x89PNG\r\n\x1a\n"):
        return "image/png"
    if data.startswith(b"\xff\xd8\xff"):
        return "image/jpeg"
    if data.startswith((b"GIF87a", b"GIF89a")):
        return "image/gif"
    if len(data) >= 12 and data[:4] == b"RIFF" and data[8:12] == b"WEBP":
        return "image/webp"
    if data.startswith(b"BM"):
        return "image/bmp"
    if data.startswith(b"\x00\x00\x01\x00"):
        return "image/x-icon"
    if len(data) >= 12 and data[4:8] == b"ftyp" and data[8:12] in (b"avif", b"avis", b"mif1"):
        return "image/avif"
    return None


_FILE_ATTRIBUTE_REPARSE_POINT: Final[int] = int(getattr(stat, "FILE_ATTRIBUTE_REPARSE_POINT", 0x400))
_url2pathname: Final[Callable[[str], str]] = _urllib_request.url2pathname  # pyright: ignore[reportDeprecated]
_WIN_URL_DRIVE_PREFIX_RE: Final[re.Pattern[str]] = re.compile(r"^/[A-Za-z][:|](?:/|$)")


def _validate_remote_file_url_host(netloc: str, raw_path: str, local_path: str) -> str:
    """校验显式允许 UNC 时的远程主机名与路径前缀，杜绝 `file://server/C:/...` 拼接出 `\\\\serverC:\\...`。"""
    if (
        netloc in (".", "..")
        or any(ch in netloc for ch in ("/", "\\", ":", "\x00"))
        or any(ch.isspace() for ch in netloc)
    ):
        raise ValueError(f"Malformed file:// host: {netloc!r}")
    if _WIN_URL_DRIVE_PREFIX_RE.match(raw_path) or ":" in local_path:
        raise ValueError("Malformed file:// URL combining remote host with Windows drive letter or ADS colon.")
    expected_prefix = "\\" if os.name == "nt" else "/"
    if not local_path.startswith(expected_prefix):
        raise ValueError(f"Malformed UNC file:// path: {raw_path!r}")
    return f"\\\\{netloc}{local_path}" if os.name == "nt" else f"//{netloc}{local_path}"


def file_url_to_local_path(raw_url: str, *, allow_remote_host: bool = False) -> str:
    """将 `file://` URL 严格单次解码为本机文件路径（兼容 `file:///C:/...`，默认拒绝非本地主机）。

    设计说明：
    - `urllib.request.url2pathname` 内部已执行一次百分号解码，因此绝不预先对 `parsed.path` 调用 `unquote`，
      防止 `a%2520b.png` 被双重解码为 `a b.png` 或 `%252e%252e` 被双重解码为 `..`；
    - 默认拒绝非空且非 `localhost` 的远程主机（防止 SMB 外连及 `file://server/C:/...` 拼接畸形 UNC）。
    """
    if "\x00" in raw_url:
        raise ValueError("URL must not contain null bytes.")
    parsed = urlparse(raw_url)
    if parsed.scheme.lower() != "file":
        raise ValueError(f"Unsupported URL scheme: {parsed.scheme!r}")
    netloc = unquote(parsed.netloc)
    raw_path = parsed.path
    # 兼容 Windows 下误拼成双斜杠 `file://C:/foo` 的容错输入（raw_path 保持未解码，仅经 url2pathname 单次解码）
    if os.name == "nt" and len(netloc) == 2 and netloc[1] == ":" and netloc[0].isalpha():
        return _url2pathname(f"/{netloc}{raw_path}")
    local_path = _url2pathname(raw_path)
    if netloc and netloc.lower() != "localhost":
        if not allow_remote_host:
            raise ValueError(f"Non-local file:// host is forbidden: {netloc!r}")
        return _validate_remote_file_url_host(netloc, raw_path, local_path)
    return local_path


def assert_safe_local_ref_syntax(cleaned: str, raw_ref: str) -> None:
    """触盘前阻断 Windows 驱动器相对路径、无盘符根相对路径与 NTFS 备用数据流（消除 403/404 Oracle）。"""
    if (
        is_windows_drive_relative_path(cleaned)
        or is_windows_root_relative_path(cleaned)
        or has_ntfs_ads_syntax(cleaned)
    ):
        raise WorkbenchPathForbiddenError(
            f"Path uses forbidden drive-relative, root-relative, or NTFS ADS syntax: {raw_ref!r}",
            details={"path": raw_ref},
        )


def is_path_within_root_normcase(root_real: Path | str, target_real: Path | str) -> bool:
    """剥离 `\\\\?\\` 扩展前缀并经 `os.path.normcase` 规整后用 `os.path.commonpath` 严格判断路径边界。"""
    root_norm = os.path.normcase(strip_windows_extended_prefix(str(root_real)))
    target_norm = os.path.normcase(strip_windows_extended_prefix(str(target_real)))
    try:
        return os.path.commonpath([root_norm, target_norm]) == root_norm
    except ValueError:
        return False


def relative_parts_under_root_normcase(candidate: Path, root_real: Path) -> tuple[str, ...] | None:
    """在剥离 `\\\\?\\` 前缀并兼容 Windows 盘符大小写差异的前提下提取安全相对路径段。"""
    cand_stripped = strip_windows_extended_prefix(str(candidate))
    root_stripped = strip_windows_extended_prefix(str(root_real))
    if not is_path_within_root_normcase(root_stripped, cand_stripped):
        return None
    try:
        rel = os.path.relpath(cand_stripped, root_stripped)
    except ValueError:
        return None
    if rel in ("", "."):
        return ()
    parts = tuple(p for p in rel.replace("\\", "/").split("/") if p not in ("", "."))
    if any(p == ".." for p in parts):
        return None
    return parts


def _is_symlink_or_reparse_point(st: os.stat_result) -> bool:
    if stat.S_ISLNK(st.st_mode):
        return True
    file_attrs = int(getattr(st, "st_file_attributes", 0))
    return bool(file_attrs & _FILE_ATTRIBUTE_REPARSE_POINT)


def is_symlink_or_reparse_point_path(path: Path) -> bool:
    """经 `os.lstat` 检测路径是否为符号链接或 Windows NTFS Reparse Point / Directory Junction。"""
    try:
        st = os.lstat(path)
    except OSError:
        return False
    return _is_symlink_or_reparse_point(st)


def relative_probe_exists_or_reparse_sync(root_real: Path, relative_parts: Sequence[str]) -> bool:
    """逐段 `lstat` 探测目标或其任意中间段是否为现有实体/软链/NTFS Junction（含悬空 Junction）。"""
    cursor = root_real
    last_idx = len(relative_parts) - 1
    for idx, seg in enumerate(relative_parts):
        cursor = cursor / seg
        try:
            st = os.lstat(cursor)
        except OSError:
            return False
        if _is_symlink_or_reparse_point(st):
            return True
        if idx == last_idx:
            return True
    return False


def _open_directory_nofollow(root: Path, segments: Sequence[str]) -> int:
    """从受信任根目录逐段以 `O_RDONLY | O_DIRECTORY | O_NOFOLLOW` 打开目标父目录，阻断任意中间符号链接。"""
    dir_flags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0)
    nofollow_flag = getattr(os, "O_NOFOLLOW", 0)
    cur_fd = os.open(root, dir_flags)
    try:
        for seg in segments:
            next_fd = os.open(seg, dir_flags | nofollow_flag, dir_fd=cur_fd)
            os.close(cur_fd)
            cur_fd = next_fd
    except BaseException:
        os.close(cur_fd)
        raise
    return cur_fd


def _read_bounded_fd_sync(file_fd: int, *, max_bytes: int) -> bytes:
    """从已打开文件描述符有界读取字节，超过 `max_bytes` 立即抛 413。"""
    chunks: list[bytes] = []
    total = 0
    while True:
        chunk = os.read(file_fd, min(65536, max_bytes - total + 1))
        if not chunk:
            return b"".join(chunks)
        total += len(chunk)
        if total > max_bytes:
            raise VisualPayloadTooLargeError(
                f"File exceeds {max_bytes} byte safety limit.",
                details={"max_bytes": max_bytes},
            )
        chunks.append(chunk)


def _validate_relative_segments(relative_parts: Sequence[str]) -> None:
    if not relative_parts:
        raise VisualValidationError("Relative path must not be empty.")
    for seg in relative_parts:
        if not seg or seg in (".", "..") or "/" in seg or "\\" in seg or "\x00" in seg or ":" in seg:
            raise WorkbenchPathForbiddenError(f"Unsafe path segment rejected: {seg!r}")


def _verify_fd_and_lstat_inode(file_fd: int, target_path: Path, root_real: Path, *, max_bytes: int) -> Path:
    """校验已打开 fd 为常规文件、与 `lstat` 同 `(dev, ino)`、未逃逸根目录且体积未超上限。"""
    fd_stat = os.fstat(file_fd)
    if not stat.S_ISREG(fd_stat.st_mode):
        raise WorkbenchPathForbiddenError("Target path is not a regular file.")

    path_stat = os.lstat(target_path)
    if _is_symlink_or_reparse_point(path_stat) or not stat.S_ISREG(path_stat.st_mode):
        raise WorkbenchPathForbiddenError("Target path is a symbolic link or non-regular file.")
    if (fd_stat.st_dev, fd_stat.st_ino) != (path_stat.st_dev, path_stat.st_ino):
        raise WorkbenchPathForbiddenError("TOCTOU inode mismatch detected while reading file.")

    target_real = Path(os.path.realpath(target_path))
    if not is_path_within_root_normcase(root_real, target_real):
        raise WorkbenchPathForbiddenError("Resolved file path escapes allowed root directory.")

    if fd_stat.st_size > max_bytes:
        raise VisualPayloadTooLargeError(
            f"File exceeds {max_bytes} byte safety limit ({fd_stat.st_size} bytes).",
            details={"max_bytes": max_bytes, "size_bytes": fd_stat.st_size},
        )
    return target_real


def _path_has_symlink_component_sync(root_real: Path, relative_parts: Sequence[str]) -> bool:
    """复判路径各级组件是否包含符号链接或 Windows Reparse Point。"""
    cursor = root_real
    for seg in relative_parts:
        cursor = cursor / seg
        try:
            st = os.lstat(cursor)
        except OSError:
            return False
        if _is_symlink_or_reparse_point(st):
            return True
    return False


def _walk_confined_segments_no_dirfd_sync(
    root_real: Path,
    relative_parts: Sequence[str],
    *,
    entity_label: str,
) -> Path:
    """在无 `dir_fd` 平台逐段执行 `lstat`，阻断任意中间目录或末段文件的符号链接与 Reparse Point。"""
    rel_display = "/".join(relative_parts)
    cursor = root_real
    last_idx = len(relative_parts) - 1
    for idx, seg in enumerate(relative_parts):
        cursor = cursor / seg
        try:
            st = os.lstat(cursor)
        except (FileNotFoundError, NotADirectoryError) as exc:
            raise ResourceNotFoundError(entity=entity_label, entity_id=rel_display) from exc
        except PermissionError as exc:
            raise WorkbenchPathForbiddenError(
                "Permission denied while inspecting confined path.",
                details={"path": rel_display},
            ) from exc

        if _is_symlink_or_reparse_point(st):
            raise WorkbenchPathForbiddenError(
                "Refused to follow symbolic link or reparse point.",
                details={"path": rel_display},
            )
        if idx < last_idx and not stat.S_ISDIR(st.st_mode):
            raise ResourceNotFoundError(entity=entity_label, entity_id=rel_display)
        if idx == last_idx and not stat.S_ISREG(st.st_mode):
            raise WorkbenchPathForbiddenError(
                "Target path is not a regular file.",
                details={"path": rel_display},
            )

    if not is_path_within_root_normcase(root_real, Path(os.path.realpath(cursor))):
        raise WorkbenchPathForbiddenError("Resolved file path escapes allowed root directory.")
    return cursor


def _read_confined_regular_file_no_dirfd_sync(
    root_real: Path,
    relative_parts: Sequence[str],
    *,
    max_bytes: int,
    entity_label: str,
) -> tuple[bytes, str, Path]:
    """不支持 `dir_fd` 的平台（Windows）防逃逸读取实现：逐段 `lstat` 防软链/Junction + `O_BINARY` + inode 复核。"""
    cursor = _walk_confined_segments_no_dirfd_sync(root_real, relative_parts, entity_label=entity_label)
    binary_flag = int(getattr(os, "O_BINARY", 0))
    file_fd: int | None = None
    try:
        file_fd = os.open(cursor, os.O_RDONLY | binary_flag)
        target_real = _verify_fd_and_lstat_inode(file_fd, cursor, root_real, max_bytes=max_bytes)
        raw_bytes = _read_bounded_fd_sync(file_fd, max_bytes=max_bytes)
    except OSError as exc:
        if exc.errno in (errno.EACCES, errno.EPERM):
            raise WorkbenchPathForbiddenError(
                "Refused to access unauthorized path.",
                details={"path": "/".join(relative_parts)},
            ) from exc
        if exc.errno in (errno.ENOENT, errno.ENOTDIR):
            raise ResourceNotFoundError(entity=entity_label, entity_id="/".join(relative_parts)) from exc
        raise
    else:
        return raw_bytes, hashlib.sha256(raw_bytes).hexdigest(), target_real
    finally:
        if file_fd is not None:
            os.close(file_fd)


def read_confined_regular_file_sync(
    root: Path,
    relative_parts: Sequence[str],
    *,
    max_bytes: int,
    entity_label: str = "visual",
) -> tuple[bytes, str, Path]:
    """在 `root` 边界内经防符号链接逃逸 + `(dev, ino)` 核对安全读取常规文件（兼容 POSIX `dir_fd` 与 Windows）。

    防线设计：
    1. 拒绝任意空段、`.`、`..` 或空字节；
    2. POSIX 逐目录段经 `dir_fd` + `O_NOFOLLOW` 打开，Windows 逐段 `lstat` 拦截符号链接与 NTFS Reparse Point；
    3. POSIX 携带 `O_NONBLOCK` 防止命名管道（FIFO）阻塞线程池，Windows 携带 `O_BINARY` 防止 `0x1A` 提前截断二进制图片；
    4. 对已打开 `fd` 执行 `os.fstat(fd)` 与目标路径 `os.lstat` 的 `(st_dev, st_ino)` 双重比对，阻断 TOCTOU 替换；
    5. `os.path.realpath` + `os.path.normcase` 二次确认落于 `realpath(root)` 之内；
    6. 读取最多 `max_bytes + 1` 字节，超限即抛 413 `VisualPayloadTooLargeError`。
    """
    _validate_relative_segments(relative_parts)
    root_real = Path(os.path.realpath(root))
    if not root_real.is_dir():
        raise ResourceNotFoundError(entity=entity_label, entity_id="/".join(relative_parts))

    if os.open not in os.supports_dir_fd:
        return _read_confined_regular_file_no_dirfd_sync(
            root_real,
            relative_parts,
            max_bytes=max_bytes,
            entity_label=entity_label,
        )

    target_path = root_real.joinpath(*relative_parts)
    parent_fd: int | None = None
    file_fd: int | None = None
    nofollow_flag = getattr(os, "O_NOFOLLOW", 0)
    nonblock_flag = getattr(os, "O_NONBLOCK", 0)
    try:
        parent_fd = _open_directory_nofollow(root_real, relative_parts[:-1])
        file_fd = os.open(relative_parts[-1], os.O_RDONLY | nofollow_flag | nonblock_flag, dir_fd=parent_fd)
        target_real = _verify_fd_and_lstat_inode(file_fd, target_path, root_real, max_bytes=max_bytes)
        raw_bytes = _read_bounded_fd_sync(file_fd, max_bytes=max_bytes)
    except OSError as exc:
        if exc.errno in (errno.ELOOP, errno.EACCES, errno.EPERM):
            raise WorkbenchPathForbiddenError(
                "Refused to follow symbolic link or unauthorized path.",
                details={"path": "/".join(relative_parts)},
            ) from exc
        if exc.errno == errno.ENOTDIR and _path_has_symlink_component_sync(root_real, relative_parts):
            raise WorkbenchPathForbiddenError(
                "Refused to traverse symbolic link directory.",
                details={"path": "/".join(relative_parts)},
            ) from exc
        if exc.errno in (errno.ENOENT, errno.ENOTDIR):
            raise ResourceNotFoundError(entity=entity_label, entity_id="/".join(relative_parts)) from exc
        raise
    else:
        return raw_bytes, hashlib.sha256(raw_bytes).hexdigest(), target_real
    finally:
        if file_fd is not None:
            os.close(file_fd)
        if parent_fd is not None:
            os.close(parent_fd)


def _match_absolute_path_under_roots(
    candidate: Path, real_roots: Sequence[Path], raw_ref: str
) -> tuple[Path, tuple[str, ...]]:
    """剥离扩展前缀后按大小写规整词法前缀匹配根目录，拒绝绝对路径内 `..` 折叠绕过。"""
    stripped = strip_windows_extended_prefix(str(candidate))
    if any(seg == ".." for seg in stripped.replace("\\", "/").split("/")):
        raise WorkbenchPathForbiddenError(
            "Absolute image path must not contain parent traversal segments.",
            details={"path": raw_ref},
        )
    raw_abs = Path(os.path.normpath(stripped))
    for root_real in real_roots:
        parts = relative_parts_under_root_normcase(raw_abs, root_real)
        if parts:
            return root_real, parts

    parent_real = Path(os.path.realpath(raw_abs.parent))
    for root_real in real_roots:
        parent_parts = relative_parts_under_root_normcase(parent_real, root_real)
        if parent_parts is None:
            continue
        parts = tuple(p for p in (*parent_parts, raw_abs.name) if p not in ("", "."))
        if parts and not any(p == ".." for p in parts):
            return root_real, parts

    raise WorkbenchPathForbiddenError(
        "Image path escapes authorized session scratch and workspace boundaries.",
        details={"path": raw_ref},
    )


def _normalize_image_ref_to_root_and_parts(
    raw_ref: str,
    allowed_roots: Sequence[Path],
) -> tuple[Path, tuple[str, ...]]:
    """将本地图片引用（相对路径、绝对路径或 `file://` URL）解析并收敛到首个合法根目录下。"""
    cleaned = raw_ref.strip()
    if not cleaned or "\x00" in cleaned:
        raise VisualValidationError("Image path must not be empty.")
    if cleaned.lower().startswith("file://"):
        try:
            cleaned = file_url_to_local_path(cleaned)
        except ValueError as exc:
            raise WorkbenchPathForbiddenError(
                f"Unsafe or forbidden file:// image URL: {raw_ref!r}",
                details={"path": raw_ref},
            ) from exc

    # 触盘前统一拦截驱动器相对路径、Windows 无盘符根相对路径与 NTFS ADS，消除 403/404 Oracle
    assert_safe_local_ref_syntax(cleaned, raw_ref)

    real_roots = [Path(os.path.realpath(r)) for r in allowed_roots if r.exists()]
    if not real_roots:
        raise ResourceNotFoundError(entity="visual_image", entity_id=raw_ref)

    candidate = Path(strip_windows_extended_prefix(cleaned))
    if candidate.is_absolute():
        return _match_absolute_path_under_roots(candidate, real_roots, raw_ref)

    norm_rel = Path(cleaned.replace("\\", "/"))
    raw_parts = tuple(p for p in norm_rel.parts if p not in ("", "."))
    if not raw_parts or any(p == ".." or ":" in p for p in raw_parts):
        raise WorkbenchPathForbiddenError(
            "Relative image path must stay within authorized root.",
            details={"path": raw_ref},
        )
    for root_real in real_roots:
        if relative_probe_exists_or_reparse_sync(root_real, raw_parts):
            return root_real, raw_parts
    return real_roots[0], raw_parts


def _is_local_img_src(src: str) -> bool:
    lower = src.strip().lower()
    return bool(lower) and not lower.startswith(("http://", "https://", "data:", "blob:", "//", "#"))


def read_visual_image_sync(
    raw_path: str,
    allowed_roots: Sequence[Path],
    *,
    max_bytes: int = VISUAL_MAX_IMAGE_BYTES,
) -> SafeImageReadResult:
    """安全读取单张本地图片并按魔法字节嗅探真实 MIME（单图 <= 8 MiB）。"""
    root_real, parts = _normalize_image_ref_to_root_and_parts(raw_path, allowed_roots)
    data, revision, resolved = read_confined_regular_file_sync(
        root_real,
        parts,
        max_bytes=max_bytes,
        entity_label="visual_image",
    )
    mime = sniff_image_mime(data)
    if mime is None:
        raise VisualUnsupportedMediaError(
            f"Unsupported or unrecognized image magic bytes for '{raw_path}'.",
            details={"path": raw_path},
        )
    return SafeImageReadResult(content=data, media_type=mime, revision=revision, resolved_path=resolved)


def _hydrate_local_images_sync(
    html: str,
    allowed_roots: Sequence[Path],
) -> tuple[str, dict[str, str], str]:
    """扫描 `<img src="...">` 中的本地图片，按预算内联为 `data:` URI 并返回附加哈希。"""
    hydrated_map: dict[str, str] = {}
    total_bytes = 0
    digest = hashlib.sha256()

    def _replace(match: re.Match[str]) -> str:
        nonlocal total_bytes
        prefix = match.group(1)
        double_quoted = match.group(2)
        single_quoted = match.group(3)
        raw_src = double_quoted if double_quoted is not None else (single_quoted or "")
        quote = '"' if double_quoted is not None else "'"
        if not _is_local_img_src(raw_src):
            return match.group(0)
        if raw_src in hydrated_map:
            return f"{prefix}{quote}{hydrated_map[raw_src]}{quote}"
        if len(hydrated_map) >= VISUAL_MAX_PAGE_IMAGES_COUNT:
            raise VisualPayloadTooLargeError(
                f"Visual card exceeds maximum {VISUAL_MAX_PAGE_IMAGES_COUNT} embedded local images.",
                details={"max_images": VISUAL_MAX_PAGE_IMAGES_COUNT},
            )
        img = read_visual_image_sync(raw_src, allowed_roots, max_bytes=VISUAL_MAX_IMAGE_BYTES)
        total_bytes += len(img.content)
        if total_bytes > VISUAL_MAX_PAGE_IMAGES_BYTES:
            raise VisualPayloadTooLargeError(
                f"Visual card local images exceed {VISUAL_MAX_PAGE_IMAGES_BYTES} byte page budget.",
                details={"max_page_bytes": VISUAL_MAX_PAGE_IMAGES_BYTES, "total_bytes": total_bytes},
            )
        b64 = base64.b64encode(img.content).decode("ascii")
        data_uri = f"data:{img.media_type};base64,{b64}"
        hydrated_map[raw_src] = data_uri
        digest.update(raw_src.encode("utf-8"))
        digest.update(img.revision.encode("ascii"))
        return f"{prefix}{quote}{data_uri}{quote}"

    hydrated_html = _IMG_SRC_RE.sub(_replace, html)
    return hydrated_html, hydrated_map, digest.hexdigest()


class VisualScratchService:
    """会话隔离视觉卡（`::ello-visual`）安全读写与本地图片内联水合服务。"""

    def __init__(self, ello_home: Path) -> None:
        self._ello_home = ello_home.expanduser().resolve()

    @property
    def ello_home(self) -> Path:
        """当前运行时 `ELLO_HOME` 根目录。"""
        return self._ello_home

    def scratch_dir_for(self, session_id: str) -> Path:
        """返回指定会话的隔离临时目录路径（不主动落盘创建）。"""
        return session_scratch_dir(self._ello_home, session_id)

    async def ensure_scratch_dir(self, session_id: str) -> Path:
        """异步确保会话隔离目录存在且权限为 `0700`。"""
        return await ensure_session_scratch_dir(self._ello_home, session_id)

    async def snapshot_scratch_mtimes(self, session_id: str) -> dict[str, int]:
        """采集会话隔离目录当前文件 `{rel_path: mtime_ns}` 快照，供 Run 结束采集新增产物。"""
        scratch = self.scratch_dir_for(session_id)
        return await asyncio.to_thread(snapshot_dir_mtimes_sync, scratch)

    async def read_visual_html(
        self,
        session_id: str,
        filename: str,
        *,
        workspace_roots: Sequence[Path] = (),
    ) -> SessionVisualResponse:
        """读取并校验会话隔离目录内的 `.html` 视觉卡，按需内联本地图片并返回稳定 `sha256 revision`。"""
        clean_name = validate_visual_filename(filename)
        scratch = self.scratch_dir_for(session_id)
        allowed_roots = (scratch, *workspace_roots)

        def _load() -> SessionVisualResponse:
            raw_bytes, html_rev, _resolved = read_confined_regular_file_sync(
                scratch,
                (clean_name,),
                max_bytes=VISUAL_MAX_HTML_BYTES,
                entity_label="session_visual",
            )
            try:
                html_text = raw_bytes.decode("utf-8")
            except UnicodeDecodeError as exc:
                raise VisualValidationError("Visual HTML file must be valid UTF-8 text.") from exc

            hydrated_html, local_images, img_digest = _hydrate_local_images_sync(html_text, allowed_roots)
            combined_rev = (
                hashlib.sha256(f"{html_rev}:{img_digest}".encode("ascii")).hexdigest() if local_images else html_rev
            )
            return SessionVisualResponse(
                filename=clean_name,
                html=hydrated_html,
                revision=combined_rev,
                has_local_images=bool(local_images),
                local_images=local_images,
            )

        result = await asyncio.to_thread(_load)
        log.debug(
            "已安全读取会话视觉卡",
            event_name="workbench_visual_read",
            session_id=session_id,
            filename=clean_name,
            has_local_images=result.has_local_images,
            local_image_count=len(result.local_images),
        )
        return result

    async def read_visual_image(
        self,
        session_id: str,
        raw_path: str,
        *,
        workspace_roots: Sequence[Path] = (),
    ) -> SafeImageReadResult:
        """安全读取会话隔离目录或工作区内的单张本地图片（魔数嗅探 MIME，上限 8 MiB）。"""
        scratch = self.scratch_dir_for(session_id)
        allowed_roots = (scratch, *workspace_roots)
        return await asyncio.to_thread(read_visual_image_sync, raw_path, allowed_roots)


def _should_descend_snapshot_dir(
    child_path: Path,
    root_real: Path,
    visited_inodes: set[tuple[int, int]],
    visited_real_paths: set[str],
) -> bool:
    """判断快照遍历是否允许进入子目录：拦截符号链接、Windows NTFS Junction、越界目录与成环目录。"""
    try:
        st = os.lstat(child_path)
    except OSError:
        return False
    if _is_symlink_or_reparse_point(st) or not stat.S_ISDIR(st.st_mode):
        return False
    child_real = os.path.realpath(child_path)
    if not is_path_within_root_normcase(root_real, child_real):
        return False
    norm_real = os.path.normcase(strip_windows_extended_prefix(child_real))
    if norm_real in visited_real_paths:
        return False
    inode_key = (st.st_dev, st.st_ino)
    if st.st_ino != 0 and inode_key in visited_inodes:
        return False
    visited_real_paths.add(norm_real)
    if st.st_ino != 0:
        visited_inodes.add(inode_key)
    return True


def snapshot_dir_mtimes_sync(root: Path) -> dict[str, int]:
    """扫描目录常规文件（严格跳过符号链接、Windows NTFS Junction 与成环目录），返回相对路径到 `st_mtime_ns` 的映射。"""
    if not root.is_dir():
        return {}
    result: dict[str, int] = {}
    root_real = Path(os.path.realpath(root))
    visited_inodes: set[tuple[int, int]] = set()
    visited_real_paths: set[str] = {os.path.normcase(strip_windows_extended_prefix(str(root_real)))}
    try:
        root_st = os.lstat(root_real)
        if root_st.st_ino != 0:
            visited_inodes.add((root_st.st_dev, root_st.st_ino))
    except OSError:
        return {}

    for dirpath, dirnames, filenames in os.walk(root_real, followlinks=False):
        cur_dir = Path(dirpath)
        # 严禁递归进入隐藏目录、符号链接、Windows NTFS Directory Junction 或成环目录
        dirnames[:] = [
            d
            for d in dirnames
            if not d.startswith(".")
            and _should_descend_snapshot_dir(cur_dir / d, root_real, visited_inodes, visited_real_paths)
        ]
        for fname in filenames:
            if fname.startswith("."):
                continue
            full = cur_dir / fname
            try:
                st = os.lstat(full)
            except OSError:
                continue
            if _is_symlink_or_reparse_point(st) or not stat.S_ISREG(st.st_mode):
                continue
            rel = str(full.relative_to(root_real)).replace(os.sep, "/")
            result[rel] = st.st_mtime_ns
    return result


__all__ = [
    "ELLO_CHAT_SCRATCH_DIR_ENV",
    "VISUAL_MAX_FILENAME_LEN",
    "VISUAL_MAX_HTML_BYTES",
    "VISUAL_MAX_IMAGE_BYTES",
    "VISUAL_MAX_PAGE_IMAGES_BYTES",
    "VISUAL_MAX_PAGE_IMAGES_COUNT",
    "SafeImageReadResult",
    "SessionVisualResponse",
    "VisualScratchService",
    "assert_safe_local_ref_syntax",
    "ensure_session_scratch_dir",
    "ensure_session_scratch_dir_sync",
    "file_url_to_local_path",
    "is_path_within_root_normcase",
    "is_symlink_or_reparse_point_path",
    "read_confined_regular_file_sync",
    "read_visual_image_sync",
    "relative_parts_under_root_normcase",
    "relative_probe_exists_or_reparse_sync",
    "session_scratch_dir",
    "snapshot_dir_mtimes_sync",
    "sniff_image_mime",
    "validate_visual_filename",
]
