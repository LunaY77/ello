# pyright: strict
"""会话/运行级 `0600` 原子凭据文件写入、权限校验读取与终态清理。"""

from __future__ import annotations

import contextlib
import os
import re
import stat
import sys
import tempfile
import time
from collections.abc import Mapping
from pathlib import Path
from typing import Final, Literal

from pydantic import BaseModel, ConfigDict, Field

ELLO_RUN_AUTH_FILE_ENV: Final[str] = "ELLO_RUN_AUTH_FILE"
ELLO_AGY_SESSIONS_DIR_ENV: Final[str] = "ELLO_AGY_SESSIONS_DIR"
SAFE_AUTH_FILE_ID_RE: Final[re.Pattern[str]] = re.compile(r"^[A-Za-z0-9._-]{1,128}$")


class RunAuthFileError(ValueError):
    """凭据文件缺失、路径非法、权限超过 0600 或 JSON 格式损坏。"""


class RunAuthPayload(BaseModel):
    """单次 Run 或单 ACP 会话落盘的桥接凭据载荷。"""

    model_config = ConfigDict(frozen=True, extra="ignore")

    bridge_url: str = Field(min_length=1)
    run_token: str = Field(min_length=1)
    run_id: str = Field(min_length=1)
    session_id: str = Field(min_length=1)
    bot_id: str = Field(min_length=1)
    dispatch_id: str | None = None
    traceparent: str | None = None
    tracestate: str | None = None


def is_safe_auth_file_id(file_id: str) -> bool:
    """校验会话或运行 ID 仅含安全字符，拒绝任何路径穿越。"""
    return bool(file_id) and SAFE_AUTH_FILE_ID_RE.fullmatch(file_id) is not None


def _current_user_tag() -> str:
    """返回跨平台凭据临时目录用户隔离标签（POSIX 用 UID，Windows 用安全用户名）。"""
    if sys.platform != "win32":
        return str(os.getuid())
    raw = os.environ.get("USERNAME") or os.environ.get("USER") or "user"
    return re.sub(r"[^A-Za-z0-9._-]+", "_", raw) or "user"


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


def resolve_run_auth_dir(
    ello_home: Path | None,
    *,
    sub_dir: Literal["auth", "agy-sessions"],
    env: Mapping[str, str] | None = None,
) -> Path:
    """解析受控运行凭据目录；无显式 `ello_home` 时回退进程私有临时目录，绝不污染 `~/.ello`。"""
    if ello_home is not None:
        run_root = ello_home.expanduser().resolve() / "run"
    elif env is not None and env.get("ELLO_HOME", "").strip():
        run_root = Path(env["ELLO_HOME"].strip()).expanduser().resolve() / "run"
    elif os.environ.get("ELLO_HOME", "").strip():
        run_root = Path(os.environ["ELLO_HOME"].strip()).expanduser().resolve() / "run"
    else:
        run_root = Path(tempfile.gettempdir()).resolve() / f"ello-harness-run-{_current_user_tag()}-{os.getpid()}"
    return run_root / sub_dir


def write_atomic_run_auth_file(directory: Path, file_id: str, payload: RunAuthPayload) -> Path:
    """在 `0700` 目录下以 `0600` 临时文件 + `os.replace` 原子写入凭据 JSON。"""
    if not is_safe_auth_file_id(file_id):
        raise RunAuthFileError(f"Unsafe auth file identifier: {file_id!r}")
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    if os.name == "posix":
        os.chmod(directory, 0o700)
    target = directory / f"{file_id}.json"
    serialized = (payload.model_dump_json(exclude_none=True) + "\n").encode("utf-8")
    tmp_path: str | None = None
    try:
        with tempfile.NamedTemporaryFile(
            dir=directory,
            prefix=f".{file_id}.",
            suffix=".tmp",
            delete=False,
        ) as tmp:
            tmp_path = tmp.name
            tmp.write(serialized)
            tmp.flush()
            os.fsync(tmp.fileno())
        if os.name == "posix":
            os.chmod(tmp_path, 0o600)
        _replace_atomic(tmp_path, target)
        tmp_path = None
    finally:
        if tmp_path is not None:
            Path(tmp_path).unlink(missing_ok=True)
    return target


def unlink_run_auth_file(path: Path | None) -> None:
    """幂等删除单次运行或会话凭据文件。"""
    if path is not None:
        with contextlib.suppress(OSError):
            os.unlink(path)


def read_verified_run_auth_file(path: Path) -> RunAuthPayload:
    """对凭据文件执行 `lstat` 常规文件校验（POSIX 下追加同 UID 与 `0600` 权限硬校验）后解析载荷。"""
    try:
        st = os.lstat(path)
    except OSError as exc:
        raise RunAuthFileError(f"Run credential file unavailable: {path}") from exc
    if not stat.S_ISREG(st.st_mode):
        raise RunAuthFileError(f"Run credential path is not a regular file: {path}")
    if sys.platform != "win32":
        if st.st_uid != os.getuid():
            raise RunAuthFileError(f"Run credential file owner mismatch: {path}")
        if (st.st_mode & 0o077) != 0:
            raise RunAuthFileError(f"Run credential file permissions must be 0600: {path}")
    try:
        raw_bytes = path.read_bytes()
        return RunAuthPayload.model_validate_json(raw_bytes)
    except Exception as exc:
        raise RunAuthFileError(f"Invalid run credential JSON in {path}: {exc}") from exc


__all__ = [
    "ELLO_AGY_SESSIONS_DIR_ENV",
    "ELLO_RUN_AUTH_FILE_ENV",
    "SAFE_AUTH_FILE_ID_RE",
    "RunAuthFileError",
    "RunAuthPayload",
    "is_safe_auth_file_id",
    "read_verified_run_auth_file",
    "resolve_run_auth_dir",
    "unlink_run_auth_file",
    "write_atomic_run_auth_file",
]
