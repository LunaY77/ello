# pyright: strict
"""远端执行产物安全流式落盘存储（`$ELLO_HOME/artifacts/remote/`）与 256 KB 分层策略校验。

安全红线：
- 严格校验 `host_id` 为安全单段标识符，拒绝路径穿越（`..`/`/`/`\\`）、Windows 驱动器相对路径、
  扩展前缀（`\\\\?\\` / `\\\\.\\`）、NTFS ADS（`:stream` / `::$DATA`）及尾部点/空格；
- 所有目录层级通过 `os.lstat` + `FILE_ATTRIBUTE_REPARSE_POINT` 校验，拒绝符号链接与 NTFS Junction 逃逸；
- 按块流式写入同目录临时文件并实时累加字节数与 SHA-256，超出 50 MB 上限立即中断并删除残留临时文件，
  杜绝整包读入内存导致 OOM；
- 最终以服务端生成的安全 `hart_<hex>` 文件名原子 `os.replace` 落盘，绝不信任客户端文件名。
"""

from __future__ import annotations

import base64
import contextlib
import hashlib
import os
import re
import stat
import sys
import tempfile
import time
from collections.abc import AsyncIterable
from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

from ello.core.errors import InvalidRequestError, PayloadTooLargeError
from ello.core.logging import log

from .models import (
    DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
    DEFAULT_MAX_UPLOAD_ARTIFACT_BYTES,
    HostExecArtifactRef,
)

_FILE_ATTRIBUTE_REPARSE_POINT = 0x0400
_SAFE_HOST_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")
_SAFE_MIME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]{0,63}/[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]{0,63}$")
_WINDOWS_RESERVED_NAMES = frozenset(
    {
        "con",
        "prn",
        "aux",
        "nul",
        *(f"com{i}" for i in range(1, 10)),
        *(f"lpt{i}" for i in range(1, 10)),
    }
)


def validate_safe_host_id(host_id: str) -> str:
    """严格校验 `host_id` 为跨平台安全单段目录标识符，杜绝路径穿越、NTFS ADS 与保留设备名。"""
    if not host_id or host_id != host_id.strip():
        raise InvalidRequestError("Invalid host_id format.")
    if host_id.startswith(("\\\\?\\", "\\\\.\\", "/", "\\")):
        raise InvalidRequestError("Invalid host_id format.")
    if ".." in host_id or "/" in host_id or "\\" in host_id or ":" in host_id or "\x00" in host_id:
        raise InvalidRequestError("Invalid host_id format.")
    if host_id.endswith((".", " ")):
        raise InvalidRequestError("Invalid host_id format.")
    if _SAFE_HOST_ID_RE.fullmatch(host_id) is None:
        raise InvalidRequestError("Invalid host_id format.")
    stem = host_id.split(".", 1)[0].lower()
    if stem in _WINDOWS_RESERVED_NAMES:
        raise InvalidRequestError("Invalid host_id format.")
    return host_id


def normalize_artifact_mime_type(raw_content_type: str | None) -> str:
    """提取并归一化 HTTP `Content-Type` 中的 MIME 类型（剥离 `; charset=...` 参数）。"""
    if not raw_content_type:
        return "application/octet-stream"
    base = raw_content_type.split(";", 1)[0].strip().lower()
    if _SAFE_MIME_RE.fullmatch(base) is None:
        return "application/octet-stream"
    return base


def should_inline_artifact(
    size_bytes: int,
    *,
    max_inline_bytes: int = DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
) -> bool:
    """判定产物是否应走 JSON-RPC 内联策略（`<= 256 KB`），超大产物必须走 HTTP 上传。"""
    if size_bytes < 0:
        raise ValueError("size_bytes must be non-negative.")
    return size_bytes <= max_inline_bytes


def build_inline_artifact_ref(
    *,
    name: str,
    data: bytes,
    mime_type: str = "application/octet-stream",
    max_inline_bytes: int = DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
) -> HostExecArtifactRef:
    """将 `<= max_inline_bytes` 的小产物封装为带 SHA-256 的内联 `HostExecArtifactRef`。"""
    if not should_inline_artifact(len(data), max_inline_bytes=max_inline_bytes):
        raise ValueError(
            f"Artifact '{name}' ({len(data)} bytes) exceeds inline limit ({max_inline_bytes} bytes); "
            "upload via POST /v1/hosts/{host_id}/artifacts instead."
        )
    return HostExecArtifactRef(
        name=name,
        mime_type=normalize_artifact_mime_type(mime_type),
        size_bytes=len(data),
        inline_base64=base64.b64encode(data).decode("ascii"),
        sha256=hashlib.sha256(data).hexdigest(),
    )


def _assert_not_reparse_or_symlink(path: Path) -> None:
    """通过 `os.lstat` 拒绝符号链接与 Windows NTFS Directory Junction / Reparse Point。"""
    try:
        st = os.lstat(path)
    except FileNotFoundError:
        return
    file_attrs = getattr(st, "st_file_attributes", 0)
    if file_attrs & _FILE_ATTRIBUTE_REPARSE_POINT:
        raise InvalidRequestError(f"Artifact storage path must not be a reparse point or junction: {path.name}")
    if stat.S_ISLNK(st.st_mode):
        raise InvalidRequestError(f"Artifact storage path must not be a symlink: {path.name}")


def _ensure_safe_directory(root: Path, relative_parts: tuple[str, ...]) -> Path:
    """逐级校验并创建产物存储子目录，防止任意中间目录被替换为符号链接或 NTFS Junction。"""
    _assert_not_reparse_or_symlink(root)
    root.mkdir(parents=True, exist_ok=True)
    _assert_not_reparse_or_symlink(root)
    resolved_root = root.resolve(strict=True)

    current = root
    for part in relative_parts:
        current = current / part
        _assert_not_reparse_or_symlink(current)
        current.mkdir(exist_ok=True)
        _assert_not_reparse_or_symlink(current)

    resolved_target = current.resolve(strict=True)
    if not resolved_target.is_relative_to(resolved_root):
        raise InvalidRequestError("Artifact storage path escaped remote artifacts root.")
    return resolved_target


def _replace_atomic(src: str, dst: Path) -> None:
    if sys.platform != "win32":
        os.replace(src, dst)
        return
    for attempt in range(5):
        try:
            os.replace(src, dst)
        except PermissionError:
            if attempt == 4:
                raise
            time.sleep(0.05 * (attempt + 1))
        else:
            return


@dataclass(frozen=True, slots=True)
class StoredHostArtifact:
    """落盘完成后的远端执行产物元数据。"""

    artifact_id: str
    host_id: str
    sha256: str
    size_bytes: int
    mime_type: str
    path: Path


class HostArtifactStore:
    """基于 `$ELLO_HOME/artifacts/remote/` 的安全流式产物存储。"""

    def __init__(
        self,
        remote_root: Path,
        *,
        max_bytes: int = DEFAULT_MAX_UPLOAD_ARTIFACT_BYTES,
    ) -> None:
        if max_bytes < 1:
            raise ValueError("max_bytes must be >= 1")
        self._remote_root = remote_root
        self._max_bytes = max_bytes

    @property
    def remote_root(self) -> Path:
        """远端产物存储根目录（通常为 `$ELLO_HOME/artifacts/remote/`）。"""
        return self._remote_root

    @property
    def max_bytes(self) -> int:
        """单个产物允许上传的最大字节数（默认 50 MB）。"""
        return self._max_bytes

    async def save_stream(
        self,
        *,
        host_id: str,
        chunks: AsyncIterable[bytes],
        mime_type: str | None = None,
        max_bytes: int | None = None,
    ) -> StoredHostArtifact:
        """边接收字节流边计算 SHA-256 并安全落盘；超出 `max_bytes` 时立即中止并清理临时文件。"""
        safe_host_id = validate_safe_host_id(host_id)
        effective_max = self._max_bytes if max_bytes is None else max_bytes
        if effective_max < 1:
            raise ValueError("max_bytes must be >= 1")
        normalized_mime = normalize_artifact_mime_type(mime_type)
        host_dir = _ensure_safe_directory(self._remote_root, (safe_host_id,))

        artifact_id = f"hart_{uuid4().hex}"
        target_path = host_dir / f"{artifact_id}.bin"
        hasher = hashlib.sha256()
        total_bytes = 0
        tmp_name: str | None = None

        try:
            with tempfile.NamedTemporaryFile(
                dir=host_dir,
                prefix=f".{artifact_id}.",
                suffix=".part",
                delete=False,
            ) as tmp:
                tmp_name = tmp.name
                async for chunk in chunks:
                    if not chunk:
                        continue
                    total_bytes += len(chunk)
                    if total_bytes > effective_max:
                        raise PayloadTooLargeError(
                            f"Host artifact exceeds maximum allowed size ({effective_max} bytes).",
                            details={"max_bytes": effective_max, "host_id": safe_host_id},
                        )
                    hasher.update(chunk)
                    tmp.write(chunk)
                tmp.flush()
                os.fsync(tmp.fileno())

            _assert_not_reparse_or_symlink(target_path)
            _replace_atomic(tmp_name, target_path)
            tmp_name = None
        finally:
            if tmp_name is not None:
                with contextlib.suppress(OSError):
                    os.unlink(tmp_name)

        digest = hasher.hexdigest()
        log.info(
            "远端执行节点产物已流式落盘",
            event_name="host_artifact_uploaded",
            host_id=safe_host_id,
            artifact_id=artifact_id,
            size_bytes=total_bytes,
            mime_type=normalized_mime,
        )
        return StoredHostArtifact(
            artifact_id=artifact_id,
            host_id=safe_host_id,
            sha256=digest,
            size_bytes=total_bytes,
            mime_type=normalized_mime,
            path=target_path,
        )


__all__ = [
    "HostArtifactStore",
    "StoredHostArtifact",
    "build_inline_artifact_ref",
    "normalize_artifact_mime_type",
    "should_inline_artifact",
    "validate_safe_host_id",
]
