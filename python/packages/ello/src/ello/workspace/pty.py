# pyright: strict
"""工作区真实 POSIX PTY 终端管理器：独立生命周期、128KB 环形回放、凭据过滤与进程组安全停机。"""

from __future__ import annotations

import asyncio
import contextlib
import errno
import fcntl
import os
import pty
import shutil
import signal
import struct
import termios
import time
from collections import deque
from collections.abc import Callable, Iterable, Mapping, Sequence
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import Literal, cast

import psutil
from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.errors import (
    HardBlockedL3Error,
    ResourceNotFoundError,
    ServerDrainingError,
)
from ello.core.lifespan import LifespanCoordinator
from ello.db.uow import utc
from ello.db.v2_schema import generate_id
from ello.realtime.hub import RealtimeHub
from ello.realtime.redaction import SecretRegistry
from ello.repositories.v2.projects import WorktreeRepository
from ello_agent.errors import ElloError, ErrorCode

DEFAULT_RING_BUFFER_BYTES = 128 * 1024
DEFAULT_COLS = 80
DEFAULT_ROWS = 24
MIN_COLS = 1
MAX_COLS = 1000
MIN_ROWS = 1
MAX_ROWS = 500
ID_PREFIX_TERMINAL = "term_"

_MAX_EXITED_SESSIONS = 32
_MAX_CMDLINE_CHARS = 512
_LOGIN_CAPABLE_SHELLS: frozenset[str] = frozenset({"zsh", "bash", "sh", "fish", "ksh", "dash"})

type PtyStatus = Literal["running", "exited"]
type TerminalSignalName = Literal[
    "SIGINT",
    "SIGTERM",
    "SIGHUP",
    "SIGQUIT",
    "SIGTSTP",
    "SIGCONT",
    "SIGKILL",
    "SIGWINCH",
]
type ClockFn = Callable[[], datetime]

_SIGNAL_MAP: dict[str, signal.Signals] = {
    "SIGINT": signal.SIGINT,
    "SIGTERM": signal.SIGTERM,
    "SIGHUP": signal.SIGHUP,
    "SIGQUIT": signal.SIGQUIT,
    "SIGTSTP": signal.SIGTSTP,
    "SIGCONT": signal.SIGCONT,
    "SIGKILL": signal.SIGKILL,
    "SIGWINCH": signal.SIGWINCH,
}

_FOREGROUND_JOB_SIGNALS: frozenset[signal.Signals] = frozenset(
    {
        signal.SIGINT,
        signal.SIGQUIT,
        signal.SIGTSTP,
        signal.SIGCONT,
        signal.SIGWINCH,
    }
)

ALLOWED_SIGNAL_NAMES: frozenset[str] = frozenset(_SIGNAL_MAP.keys())

# 需要剥离的精确敏感环境变量名（Ello 服务端认证令牌与连接器密钥）
_EXACT_BLOCKED_ENV_NAMES: frozenset[str] = frozenset(
    {
        "ELLO_API_TOKEN",
        "ELLO_AUTH_TOKEN",
        "ELLO_SERVER_TOKEN",
        "ELLO_TOKEN",
        "ELLO_BRIDGE_TOKEN",
        "ELLO_BRIDGE_URL",
        "ELLO_RUN_TOKEN",
        "ELLO_SECRET",
        "ELLO_SECRET_KEY",
        "ELLO_ENCRYPTION_KEY",
        "ELLO_MASTER_KEY",
        "ELLO_KEYRING_SECRET",
        "ELLO_STREAM_TICKET_SECRET",
        "ELLO_RUN_ID",
        "ELLO_SESSION_ID",
        "ELLO_BOT_ID",
        "ELLO_DISPATCH_ID",
        "LARK_APP_SECRET",
        "LARK_ENCRYPT_KEY",
        "LARK_VERIFICATION_TOKEN",
        "LARK_APP_TOKEN",
        "ONEBOT_ACCESS_TOKEN",
        "QQ_ONEBOT_TOKEN",
        "QQ_ACCESS_TOKEN",
        "CONNECTOR_SECRET",
        "CONNECTOR_TOKEN",
    }
)

_SCOPED_SECRET_PREFIXES: tuple[str, ...] = (
    "ELLO_",
    "LARK_",
    "ONEBOT_",
    "QQ_ONEBOT_",
    "CONNECTOR_",
)

_CONNECTOR_SECRET_SUFFIXES: tuple[str, ...] = (
    "_APP_SECRET",
    "_APP_TOKEN",
    "_ENCRYPT_KEY",
    "_VERIFICATION_TOKEN",
    "_TENANT_ACCESS_TOKEN",
)

_SENSITIVE_NAME_TOKENS: tuple[str, ...] = (
    "TOKEN",
    "SECRET",
    "KEY",
    "PASSWORD",
    "PASSWD",
    "CREDENTIAL",
    "AUTH",
    "COOKIE",
    "SIGNING",
    "PRIVATE",
)


class PtyError(ElloError):
    """PTY 终端工作区基础设施领域异常基类，携带 HTTP 状态码与 v2 统一错误信封。"""

    code = ErrorCode.INVALID_PARAMETER
    error_code: str = "PTY_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "PTY operation failed."

    def __init__(
        self,
        message: str | None = None,
        *,
        details: dict[str, JsonValue] | None = None,
        retryable: bool | None = None,
    ) -> None:
        payload: dict[str, JsonValue] = dict(details) if details is not None else {}
        super().__init__(message or self.default_message, data=payload)
        self.details: dict[str, JsonValue] = payload
        if retryable is not None:
            self.retryable = retryable

    def to_envelope(self) -> dict[str, object]:
        """构造符合 v2 协议约定的统一错误信封。"""
        return {
            "error": {
                "code": self.error_code,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


class PtyInvalidCwdError(PtyError):
    """终端工作目录非法或不存在。"""

    error_code = "INVALID_CWD"
    http_status = 400
    default_message = "Requested terminal working directory is invalid."


class PtyInvalidShellError(PtyError):
    """请求的 Shell 可执行文件无效或不可执行。"""

    error_code = "INVALID_SHELL"
    http_status = 400
    default_message = "Requested terminal shell is invalid or not executable."


class PtyInvalidSignalError(PtyError):
    """请求的终端信号不受支持。"""

    error_code = "INVALID_SIGNAL"
    http_status = 400
    default_message = "Unsupported terminal signal."


class PtyLimitReachedError(PtyError):
    """工作区或全局活跃 PTY 终端数量已达上限。"""

    code = ErrorCode.SERVER_BUSY
    error_code = "PTY_LIMIT_REACHED"
    http_status = 429
    retryable = True
    default_message = "Maximum number of active terminals reached."


class PtyExitedError(PtyError):
    """目标 PTY 终端进程已退出，无法继续写入、调整尺寸或投递信号。"""

    error_code = "TERMINAL_EXITED"
    http_status = 409
    retryable = False
    default_message = "Terminal process has already exited."


class PtyConfig(BaseModel):
    """PTY 管理器不可变配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ring_buffer_bytes: int = Field(default=DEFAULT_RING_BUFFER_BYTES, ge=1024, le=4 * 1024 * 1024)
    max_terminals_per_worktree: int = Field(default=16, ge=1, le=128)
    max_total_terminals: int = Field(default=64, ge=1, le=512)
    default_cols: int = Field(default=DEFAULT_COLS, ge=MIN_COLS, le=MAX_COLS)
    default_rows: int = Field(default=DEFAULT_ROWS, ge=MIN_ROWS, le=MAX_ROWS)
    sighup_grace_sec: float = Field(default=0.5, gt=0)
    sigterm_grace_sec: float = Field(default=1.5, gt=0)
    sigkill_wait_sec: float = Field(default=1.0, gt=0)
    subscriber_queue_size: int = Field(default=256, ge=16)
    read_chunk_bytes: int = Field(default=8192, ge=256, le=65536)
    default_shell: str | None = None
    login_shell: bool = True
    term_env: str = Field(default="xterm-256color", min_length=1)


class ForegroundProcessInfo(BaseModel):
    """PTY 终端当前活跃前台子进程摘要。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    pid: int = Field(ge=1)
    name: str
    cmdline: str


class TerminalProcessMetadata(BaseModel):
    """PTY 终端进程组与活跃子进程探测元数据，供前端关闭确认守卫使用。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    shell_pid: int = Field(ge=1)
    pgid: int = Field(ge=1)
    foreground_pgid: int | None = Field(default=None, ge=1)
    has_active_foreground_process: bool = False
    active_process_count: int = Field(default=0, ge=0)
    foreground_process: ForegroundProcessInfo | None = None


class TerminalSnapshot(BaseModel):
    """单个 PTY 终端实例对外暴露的只读快照。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1)
    worktree_id: str = Field(min_length=1)
    cwd: str = Field(min_length=1)
    shell: str = Field(min_length=1)
    title: str
    cols: int = Field(ge=MIN_COLS, le=MAX_COLS)
    rows: int = Field(ge=MIN_ROWS, le=MAX_ROWS)
    status: PtyStatus
    pid: int = Field(ge=1)
    pgid: int = Field(ge=1)
    exit_code: int | None = None
    has_active_foreground_process: bool = False
    foreground_process: ForegroundProcessInfo | None = None
    active_process_count: int = Field(default=0, ge=0)
    attached_clients: int = Field(default=0, ge=0)
    created_at: str = Field(min_length=1)
    exited_at: str | None = None


@dataclass(frozen=True, slots=True)
class PtyStreamItem:
    """PTY 实时流输出帧或进程退出通知。"""

    kind: Literal["output", "exit"]
    data: bytes = b""
    exit_code: int | None = None


class ByteRingBuffer:
    """有界字节环形缓冲（默认 128KB），支持断线重连后无损边界回放。"""

    def __init__(self, max_bytes: int = DEFAULT_RING_BUFFER_BYTES) -> None:
        if max_bytes < 1:
            raise ValueError("max_bytes must be >= 1")
        self._max_bytes = max_bytes
        self._chunks: deque[bytes] = deque()
        self._size = 0
        self._total_written = 0

    @property
    def max_bytes(self) -> int:
        """缓冲区容量上限（字节）。"""
        return self._max_bytes

    @property
    def size(self) -> int:
        """当前保留的字节数。"""
        return self._size

    @property
    def total_written(self) -> int:
        """历史累计写入的总字节数。"""
        return self._total_written

    @property
    def truncated(self) -> bool:
        """是否已发生过尾部覆盖淘汰。"""
        return self._total_written > self._max_bytes

    def append(self, data: bytes) -> None:
        """向环形缓冲区尾部追加原始字节，超出上限时自动淘汰最旧字节。"""
        if not data:
            return
        self._total_written += len(data)
        if len(data) >= self._max_bytes:
            self._chunks.clear()
            kept = data[-self._max_bytes :]
            self._chunks.append(kept)
            self._size = len(kept)
            return

        self._chunks.append(data)
        self._size += len(data)
        excess = self._size - self._max_bytes
        while excess > 0 and self._chunks:
            head = self._chunks.popleft()
            if len(head) <= excess:
                excess -= len(head)
                self._size -= len(head)
            else:
                self._chunks.appendleft(head[excess:])
                self._size -= excess
                excess = 0

    def snapshot(self, *, align_utf8: bool = True) -> bytes:
        """返回当前缓冲区字节快照；若已发生淘汰且启用 UTF-8 对齐，则跳过首部残缺续字节。"""
        if not self._chunks:
            return b""
        raw = b"".join(self._chunks)
        if align_utf8 and self.truncated:
            return _trim_leading_utf8_continuations(raw)
        return raw

    def clear(self) -> None:
        """清空当前保留字节（保留累计统计）。"""
        self._chunks.clear()
        self._size = 0


def _trim_leading_utf8_continuations(data: bytes) -> bytes:
    """在环形截断边界处跳过最多 3 个孤立 UTF-8 续字节（0x80..0xBF），避免重放首字符乱码。"""
    skip = 0
    limit = min(3, len(data))
    while skip < limit and 0x80 <= data[skip] <= 0xBF:
        skip += 1
    return data[skip:] if skip else data


class CredentialFilter:
    """PTY 子进程环境变量凭据过滤器：剥离 Ello 服务端认证 Token 与连接器密钥。"""

    def __init__(
        self,
        *,
        secret_registry: SecretRegistry | None = None,
        extra_blocked_names: Iterable[str] = (),
        extra_blocked_prefixes: Iterable[str] = (),
        extra_blocked_values: Iterable[str] = (),
        min_value_length: int = 4,
    ) -> None:
        if min_value_length < 1:
            raise ValueError("min_value_length must be >= 1")
        self._secret_registry = secret_registry
        self._blocked_names = _EXACT_BLOCKED_ENV_NAMES | frozenset(
            name.strip().upper() for name in extra_blocked_names if name.strip()
        )
        self._blocked_prefixes = tuple(
            dict.fromkeys(
                [
                    *_SCOPED_SECRET_PREFIXES,
                    *(prefix.strip().upper() for prefix in extra_blocked_prefixes if prefix.strip()),
                ]
            )
        )
        self._extra_blocked_values = tuple(val for val in extra_blocked_values if len(val) >= min_value_length)
        self._min_value_length = min_value_length

    def _collect_blocked_values(self) -> tuple[str, ...]:
        registered: tuple[str, ...] = ()
        if self._secret_registry is not None:
            registered = tuple(val for val in self._secret_registry.get_secrets() if len(val) >= self._min_value_length)
        if not registered:
            return self._extra_blocked_values
        if not self._extra_blocked_values:
            return registered
        return (*registered, *self._extra_blocked_values)

    def is_blocked_name(self, key: str) -> bool:
        """判断指定环境变量名是否属于应剥离的 Ello 服务端凭据或连接器密钥。"""
        upper = key.strip().upper()
        if not upper:
            return True
        if upper in self._blocked_names:
            return True
        if upper.endswith(_CONNECTOR_SECRET_SUFFIXES):
            return True
        if any(upper.startswith(prefix) for prefix in self._blocked_prefixes):
            return any(marker in upper for marker in _SENSITIVE_NAME_TOKENS)
        return False

    def _is_safe_pair(self, key: str, value: str, blocked_values: tuple[str, ...]) -> bool:
        if "\x00" in key or "\x00" in value:
            return False
        if self.is_blocked_name(key):
            return False
        return not any(secret in value for secret in blocked_values)

    def sanitize_env(
        self,
        base_env: Mapping[str, str] | None = None,
        *,
        overrides: Mapping[str, str] | None = None,
        cwd: str | None = None,
        term: str = "xterm-256color",
    ) -> dict[str, str]:
        """构造剥离全部敏感凭据后的全新子进程环境变量字典（绝不修改原字典）。"""
        source: Mapping[str, str] = os.environ if base_env is None else base_env
        blocked_values = self._collect_blocked_values()
        cleaned: dict[str, str] = {
            key: value for key, value in source.items() if self._is_safe_pair(key, value, blocked_values)
        }
        if overrides is not None:
            cleaned.update(
                {key: value for key, value in overrides.items() if self._is_safe_pair(key, value, blocked_values)}
            )

        cleaned.pop("SHLVL", None)
        cleaned.setdefault("TERM", term)
        cleaned.setdefault("COLORTERM", "truecolor")
        if "LANG" not in cleaned and "LC_ALL" not in cleaned:
            cleaned["LANG"] = "en_US.UTF-8"
        if cwd is not None:
            cleaned["PWD"] = cwd
        return cleaned


def _validate_cwd_sync(worktree_root: str | Path, requested_cwd: str | None) -> Path:
    """在工作线程中执行 realpath 解析与严格前缀包含校验，阻断 `../` 与符号链接逃逸。"""
    root_text = str(worktree_root)
    if not root_text or "\x00" in root_text:
        raise PtyInvalidCwdError("Worktree root path is empty or contains null bytes.")

    root_real = Path(os.path.realpath(root_text))
    if not root_real.exists() or not root_real.is_dir():
        raise PtyInvalidCwdError(
            f"Worktree directory does not exist: {root_real}",
            details={"worktree_root": str(root_real)},
        )

    if requested_cwd is None or not requested_cwd.strip():
        return root_real

    if "\x00" in requested_cwd:
        raise PtyInvalidCwdError("Requested cwd contains null bytes.")

    raw_candidate = Path(requested_cwd).expanduser()
    candidate = raw_candidate if raw_candidate.is_absolute() else (root_real / raw_candidate)
    target_real = Path(os.path.realpath(candidate))

    try:
        common = os.path.commonpath([str(root_real), str(target_real)])
    except ValueError as exc:
        raise HardBlockedL3Error(
            "Requested terminal cwd escapes worktree boundary.",
            details={"worktree_root": str(root_real), "requested_cwd": requested_cwd},
        ) from exc

    if common != str(root_real):
        raise HardBlockedL3Error(
            "Requested terminal cwd escapes worktree boundary via traversal or symlink.",
            details={"worktree_root": str(root_real), "requested_cwd": requested_cwd},
        )

    if not target_real.exists() or not target_real.is_dir():
        raise PtyInvalidCwdError(
            f"Requested terminal cwd does not exist or is not a directory: {requested_cwd}",
            details={"requested_cwd": requested_cwd},
        )
    return target_real


def _resolve_shell_sync(requested_shell: str | None, config_default: str | None) -> str:
    """解析并校验待启动的 Shell 可执行路径。"""
    candidates: list[str] = []
    explicit = requested_shell is not None
    if requested_shell is not None:
        if not requested_shell.strip() or "\x00" in requested_shell:
            raise PtyInvalidShellError("Shell path must be non-empty and free of null bytes.")
        candidates.append(requested_shell.strip())
    else:
        if config_default:
            candidates.append(config_default.strip())
        env_shell = os.environ.get("SHELL", "").strip()
        if env_shell:
            candidates.append(env_shell)
        candidates.extend(["/bin/zsh", "/bin/bash", "/bin/sh"])

    for candidate in candidates:
        if "\x00" in candidate:
            continue
        found = shutil.which(candidate) if os.sep not in candidate else candidate
        if found and os.path.isfile(found) and os.access(found, os.X_OK):
            return os.path.realpath(found)
        if explicit:
            raise PtyInvalidShellError(
                f"Shell executable not found or not executable: {requested_shell}",
                details={"shell": requested_shell or ""},
            )
    raise PtyInvalidShellError("No usable POSIX shell executable found on host.")


def _build_shell_argv(shell_path: str, args: Sequence[str] | None, *, login_shell: bool) -> list[str]:
    if args is not None:
        for arg in args:
            if "\x00" in arg:
                raise PtyInvalidShellError("Shell arguments must not contain null bytes.")
        return [shell_path, *args]
    basename = os.path.basename(shell_path)
    if login_shell and basename in _LOGIN_CAPABLE_SHELLS:
        return [shell_path, "-l"]
    return [shell_path]


def _configure_pty_termios(slave_fd: int, cols: int, rows: int) -> None:
    """为新分配的 PTY 从设备配置交互式 termios 属性与初始窗口尺寸。"""
    with contextlib.suppress(termios.error, OSError):
        raw_attrs = cast(list[object], termios.tcgetattr(slave_fd))
        iflag = cast(int, raw_attrs[0]) | termios.ICRNL
        iutf8 = getattr(termios, "IUTF8", 0)
        if isinstance(iutf8, int) and iutf8:
            iflag |= iutf8
        oflag = cast(int, raw_attrs[1]) | termios.OPOST | termios.ONLCR
        lflag = cast(int, raw_attrs[3]) | termios.ICANON | termios.ECHO | termios.ECHOE | termios.ECHOK | termios.ISIG
        raw_attrs[0] = iflag
        raw_attrs[1] = oflag
        raw_attrs[3] = lflag
        termios.tcsetattr(slave_fd, termios.TCSANOW, cast(list[int | list[bytes | int]], raw_attrs))

    winsize = struct.pack("HHHH", rows, cols, 0, 0)
    fcntl.ioctl(slave_fd, termios.TIOCSWINSZ, winsize)


def _attach_controlling_tty() -> None:
    """子进程 preexec 钩子：在 start_new_session=True 建会话后将 stdin(fd 0) 设为控制终端。"""
    with contextlib.suppress(OSError):
        fcntl.ioctl(0, termios.TIOCSCTTY, 0)


def _format_cmdline(proc: psutil.Process, fallback_name: str) -> str:
    try:
        parts = proc.cmdline()
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return fallback_name
    joined = " ".join(part for part in parts if part).strip()
    if not joined:
        return fallback_name
    if len(joined) > _MAX_CMDLINE_CHARS:
        return joined[:_MAX_CMDLINE_CHARS]
    return joined


def _read_process_info(proc: psutil.Process) -> ForegroundProcessInfo | None:
    try:
        if proc.status() == psutil.STATUS_ZOMBIE:
            return None
        name = proc.name()
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return None
    return ForegroundProcessInfo(pid=proc.pid, name=name, cmdline=_format_cmdline(proc, name))


def _live_children_sync(shell_pid: int) -> list[psutil.Process] | None:
    try:
        shell_proc = psutil.Process(shell_pid)
        children = shell_proc.children(recursive=True)
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return None
    live: list[psutil.Process] = []
    for child in children:
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
            if child.status() != psutil.STATUS_ZOMBIE:
                live.append(child)
    return live


def _find_foreground_info(
    fg_pgid: int | None,
    shell_pgid: int,
    live_children: Sequence[psutil.Process],
) -> ForegroundProcessInfo | None:
    if fg_pgid is not None and fg_pgid != shell_pgid:
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
            info = _read_process_info(psutil.Process(fg_pgid))
            if info is not None:
                return info
        for child in live_children:
            with contextlib.suppress(ProcessLookupError, PermissionError, OSError):
                if os.getpgid(child.pid) == fg_pgid:
                    info = _read_process_info(child)
                    if info is not None:
                        return info

    for child in reversed(live_children):
        info = _read_process_info(child)
        if info is not None:
            return info
    return None


def _collect_process_metadata_sync(
    shell_pid: int,
    shell_pgid: int,
    fg_pgid: int | None,
) -> TerminalProcessMetadata:
    """在工作线程中采集 PTY Shell 的活跃子进程与前台进程组信息。"""
    live_children = _live_children_sync(shell_pid)
    if live_children is None:
        return TerminalProcessMetadata(
            shell_pid=shell_pid,
            pgid=shell_pgid,
            foreground_pgid=fg_pgid,
            has_active_foreground_process=False,
            active_process_count=0,
            foreground_process=None,
        )

    foreground_info = _find_foreground_info(fg_pgid, shell_pgid, live_children)
    has_active = bool(live_children) or (fg_pgid is not None and fg_pgid != shell_pgid and foreground_info is not None)
    active_count = len(live_children) if live_children else (1 if has_active else 0)

    return TerminalProcessMetadata(
        shell_pid=shell_pid,
        pgid=shell_pgid,
        foreground_pgid=fg_pgid,
        has_active_foreground_process=has_active,
        active_process_count=active_count,
        foreground_process=foreground_info,
    )


def _is_safe_target_pgid(candidate: int | None, own_pgid: int, own_pid: int) -> bool:
    return candidate is not None and candidate > 1 and candidate not in (own_pgid, own_pid)


def _collect_descendant_pgids(shell_pid: int, shell_pgid: int, own_pgid: int, own_pid: int) -> tuple[bool, set[int]]:
    pgids: set[int] = set()
    shell_alive = False
    try:
        shell_proc = psutil.Process(shell_pid)
        if shell_proc.status() != psutil.STATUS_ZOMBIE:
            shell_alive = True
            if _is_safe_target_pgid(shell_pgid, own_pgid, own_pid):
                pgids.add(shell_pgid)
        for child in shell_proc.children(recursive=True):
            with contextlib.suppress(
                psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, ProcessLookupError, OSError
            ):
                if child.status() != psutil.STATUS_ZOMBIE:
                    child_pgid = os.getpgid(child.pid)
                    if _is_safe_target_pgid(child_pgid, own_pgid, own_pid):
                        pgids.add(child_pgid)
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        pass
    return shell_alive, pgids


def _collect_session_sid_pgids(shell_pid: int, own_pgid: int, own_pid: int) -> set[int]:
    pgids: set[int] = set()
    for proc in psutil.process_iter():
        with contextlib.suppress(
            psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, ProcessLookupError, OSError
        ):
            pid = proc.pid
            if pid > 1 and pid != own_pid and os.getsid(pid) == shell_pid and proc.status() != psutil.STATUS_ZOMBIE:
                member_pgid = os.getpgid(pid)
                if _is_safe_target_pgid(member_pgid, own_pgid, own_pid):
                    pgids.add(member_pgid)
    return pgids


def _collect_session_pgids_sync(shell_pid: int, shell_pgid: int, fg_pgid: int | None) -> list[int]:
    """收集属于该 PTY 会话的所有安全可发信号进程组 ID（严格排除当前宿主机进程组）。"""
    own_pgid = os.getpgrp()
    own_pid = os.getpid()
    shell_alive, pgids = _collect_descendant_pgids(shell_pid, shell_pgid, own_pgid, own_pid)
    if _is_safe_target_pgid(fg_pgid, own_pgid, own_pid) and fg_pgid is not None:
        pgids.add(fg_pgid)
    pgids.update(_collect_session_sid_pgids(shell_pid, own_pgid, own_pid))
    if not shell_alive and not pgids:
        return []
    return sorted(pgids, key=lambda gid: (gid == shell_pgid, gid))


def _signal_pgids_sync(pgids: Sequence[int], sig: signal.Signals) -> None:
    own_pgid = os.getpgrp()
    own_pid = os.getpid()
    for pgid in pgids:
        if pgid <= 1 or pgid in (own_pgid, own_pid):
            continue
        with contextlib.suppress(ProcessLookupError, PermissionError, OSError):
            os.killpg(pgid, sig)


def _has_live_session_members_sync(shell_pid: int) -> bool:
    own_pid = os.getpid()
    try:
        proc = psutil.Process(shell_pid)
        if proc.status() != psutil.STATUS_ZOMBIE:
            return True
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        pass

    for proc in psutil.process_iter():
        try:
            if proc.pid <= 1 or proc.pid == own_pid:
                continue
            if os.getsid(proc.pid) == shell_pid and proc.status() != psutil.STATUS_ZOMBIE:
                return True
        except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, ProcessLookupError, OSError):
            continue
    return False


def _wait_session_gone_sync(shell_pid: int, timeout: float) -> bool:
    deadline = time.monotonic() + timeout
    while True:
        if not _has_live_session_members_sync(shell_pid):
            return True
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return False
        time.sleep(min(remaining, 0.03))


def normalize_signal_name(raw_signal: str) -> tuple[TerminalSignalName, signal.Signals]:
    """规范化并校验允许投递给 PTY 终端的 POSIX 信号名。"""
    normalized = raw_signal.strip().upper()
    if normalized not in _SIGNAL_MAP:
        raise PtyInvalidSignalError(
            f"Unsupported terminal signal '{raw_signal}'. Allowed: {', '.join(sorted(ALLOWED_SIGNAL_NAMES))}.",
            details={"signal": raw_signal},
        )
    return cast(TerminalSignalName, normalized), _SIGNAL_MAP[normalized]


class PtySubscription:
    """单个客户端挂载到 PTY 终端的订阅句柄：携带原子 128KB 回放快照与实时输出队列。"""

    def __init__(
        self,
        session: PtySession,
        queue: asyncio.Queue[PtyStreamItem],
        *,
        replay_bytes: bytes,
        exited: bool,
        exit_code: int | None,
    ) -> None:
        self._session = session
        self.queue = queue
        self.replay_bytes = replay_bytes
        self.exited = exited
        self.exit_code = exit_code
        self._closed = False

    def close(self) -> None:
        """幂等注销订阅队列；绝不终止底层 PTY 进程。"""
        if self._closed:
            return
        self._closed = True
        self._session.unsubscribe(self.queue)


class PtySession:
    """独立于 HTTP/WebSocket 客户端生命周期的单个真实 POSIX PTY 终端实例。"""

    def __init__(
        self,
        *,
        terminal_id: str,
        worktree_id: str,
        cwd: str,
        shell: str,
        title: str,
        cols: int,
        rows: int,
        master_fd: int,
        proc: asyncio.subprocess.Process,
        config: PtyConfig,
        created_at: str,
        clock: ClockFn,
        on_exit: Callable[[PtySession], None] | None = None,
    ) -> None:
        self.id = terminal_id
        self.worktree_id = worktree_id
        self.cwd = cwd
        self.shell = shell
        self.title = title
        self.created_at = created_at

        self._cols = cols
        self._rows = rows
        self._master_fd: int | None = master_fd
        self._proc = proc
        self._pid = proc.pid
        self._pgid = proc.pid
        self._config = config
        self._clock = clock
        self._on_exit = on_exit

        self._status: PtyStatus = "running"
        self._exit_code: int | None = None
        self._exited_at: str | None = None

        self._loop = asyncio.get_running_loop()
        self._ring = ByteRingBuffer(max_bytes=config.ring_buffer_bytes)
        self._subscribers: set[asyncio.Queue[PtyStreamItem]] = set()
        self._write_lock = asyncio.Lock()
        self._writable_waiter: asyncio.Future[None] | None = None
        self._unregister_lifespan: Callable[[], None] | None = None
        self._terminate_task: asyncio.Task[None] | None = None
        self._reader_attached = False

        self._loop.add_reader(master_fd, self._on_master_readable)
        self._reader_attached = True
        self._supervisor_task: asyncio.Task[None] = asyncio.create_task(
            self._supervise_exit(),
            name=f"pty-supervise:{terminal_id}",
        )

    @property
    def cols(self) -> int:
        """当前终端列宽。"""
        return self._cols

    @property
    def rows(self) -> int:
        """当前终端行数。"""
        return self._rows

    @property
    def status(self) -> PtyStatus:
        """当前终端运行状态（running / exited）。"""
        return self._status

    @property
    def pid(self) -> int:
        """PTY 主 Shell 进程 PID。"""
        return self._pid

    @property
    def pgid(self) -> int:
        """PTY 初始进程组 PGID（即独立会话组长 PID）。"""
        return self._pgid

    @property
    def exit_code(self) -> int | None:
        """进程退出码（运行中时为 None）。"""
        return self._exit_code

    @property
    def exited_at(self) -> str | None:
        """进程退出时间（UTC 毫秒 ISO 8601）。"""
        return self._exited_at

    @property
    def attached_client_count(self) -> int:
        """当前挂载的活跃 WebSocket/流订阅客户端数量。"""
        return len(self._subscribers)

    @property
    def ring_buffer(self) -> ByteRingBuffer:
        """底层 128KB 环形字节缓冲区。"""
        return self._ring

    def bind_lifespan_unregister(self, unregister: Callable[[], None]) -> None:
        """绑定 LifespanCoordinator 的幂等注销回调。"""
        self._unregister_lifespan = unregister
        if self._status == "exited":
            self._call_unregister_lifespan()

    def _call_unregister_lifespan(self) -> None:
        cb = self._unregister_lifespan
        self._unregister_lifespan = None
        if cb is not None:
            cb()

    def _read_fg_pgid_nowait(self) -> int | None:
        fd = self._master_fd
        if fd is None or self._status == "exited":
            return None
        try:
            fg = os.tcgetpgrp(fd)
        except OSError:
            return None
        return fg if fg > 0 else None

    def _on_master_readable(self) -> None:
        fd = self._master_fd
        if fd is None:
            return
        try:
            chunk = os.read(fd, self._config.read_chunk_bytes)
        except BlockingIOError:
            return
        except OSError as exc:
            if exc.errno in (errno.EIO, errno.EBADF):
                self._detach_reader()
                return
            logger.debug("读取 PTY {} master fd 异常: {}", self.id, exc)
            self._detach_reader()
            return

        if not chunk:
            self._detach_reader()
            return
        self._publish_output(chunk)

    def _drain_master_nonblocking(self) -> None:
        fd = self._master_fd
        if fd is None:
            return
        for _ in range(32):
            try:
                chunk = os.read(fd, self._config.read_chunk_bytes)
            except BlockingIOError:
                return
            except OSError:
                return
            if not chunk:
                return
            self._publish_output(chunk)

    def _publish_output(self, chunk: bytes) -> None:
        self._ring.append(chunk)
        item = PtyStreamItem(kind="output", data=chunk)
        for queue in tuple(self._subscribers):
            if queue.full():
                with contextlib.suppress(asyncio.QueueEmpty):
                    queue.get_nowait()
            with contextlib.suppress(asyncio.QueueFull):
                queue.put_nowait(item)

    def _publish_exit(self, exit_code: int | None) -> None:
        item = PtyStreamItem(kind="exit", exit_code=exit_code)
        for queue in tuple(self._subscribers):
            if queue.full():
                with contextlib.suppress(asyncio.QueueEmpty):
                    queue.get_nowait()
            with contextlib.suppress(asyncio.QueueFull):
                queue.put_nowait(item)

    def _detach_reader(self) -> None:
        fd = self._master_fd
        if fd is not None and self._reader_attached:
            self._reader_attached = False
            with contextlib.suppress(ValueError, RuntimeError):
                self._loop.remove_reader(fd)

    def _wake_writer(self, exc: BaseException | None = None) -> None:
        waiter = self._writable_waiter
        self._writable_waiter = None
        if waiter is not None and not waiter.done():
            if exc is not None:
                waiter.set_exception(exc)
            else:
                waiter.set_result(None)

    def _close_master_fd(self) -> None:
        fd = self._master_fd
        if fd is None:
            return
        self._detach_reader()
        with contextlib.suppress(ValueError, RuntimeError):
            self._loop.remove_writer(fd)
        self._master_fd = None
        self._wake_writer(PtyExitedError())
        with contextlib.suppress(OSError):
            os.close(fd)

    async def _supervise_exit(self) -> None:
        try:
            returncode = await self._proc.wait()
        except asyncio.CancelledError:
            self._close_master_fd()
            self._call_unregister_lifespan()
            raise

        self._drain_master_nonblocking()
        # 若 Shell 退出后会话中仍有残留孤儿进程（例如后台 sleep & 占用 slave fd），精准按 PGID 清理。
        if await asyncio.to_thread(_has_live_session_members_sync, self._pid):
            pgids = await asyncio.to_thread(_collect_session_pgids_sync, self._pid, self._pgid, None)
            if pgids:
                await asyncio.to_thread(_signal_pgids_sync, pgids, signal.SIGHUP)
                if not await asyncio.to_thread(_wait_session_gone_sync, self._pid, 0.2):
                    pgids = await asyncio.to_thread(_collect_session_pgids_sync, self._pid, self._pgid, None)
                    await asyncio.to_thread(_signal_pgids_sync, pgids, signal.SIGKILL)
                    await asyncio.to_thread(_wait_session_gone_sync, self._pid, 0.5)

        self._drain_master_nonblocking()
        self._status = "exited"
        self._exit_code = returncode
        self._exited_at = utc(self._clock())
        self._close_master_fd()
        self._call_unregister_lifespan()
        self._publish_exit(returncode)
        if self._on_exit is not None:
            self._on_exit(self)
        logger.debug("PTY 终端退出 id={} pid={} code={}", self.id, self._pid, returncode)

    def subscribe(self) -> PtySubscription:
        """原子获取 128KB 环形缓冲快照并挂载实时输出队列，保证重放与实时流零丢字节、零重复。"""
        replay = self._ring.snapshot(align_utf8=True)
        queue: asyncio.Queue[PtyStreamItem] = asyncio.Queue(maxsize=self._config.subscriber_queue_size)
        exited = self._status == "exited"
        if not exited:
            self._subscribers.add(queue)
        return PtySubscription(
            self,
            queue,
            replay_bytes=replay,
            exited=exited,
            exit_code=self._exit_code,
        )

    def unsubscribe(self, queue: asyncio.Queue[PtyStreamItem]) -> None:
        """注销单个订阅队列（客户端断连绝不销毁 PTY）。"""
        self._subscribers.discard(queue)

    async def write(self, data: bytes | str) -> None:
        """异步向 PTY master fd 写入原始字节或 UTF-8 文本，支持非阻塞背压且绝不阻塞事件循环。"""
        payload = data.encode("utf-8") if isinstance(data, str) else data
        if not payload:
            return
        async with self._write_lock:
            view = memoryview(payload)
            offset = 0
            while offset < len(view):
                fd = self._master_fd
                if fd is None or self._status == "exited":
                    raise PtyExitedError()
                try:
                    written = os.write(fd, view[offset:])
                except BlockingIOError:
                    await self._wait_writable(fd)
                    continue
                except OSError as exc:
                    raise PtyExitedError() from exc
                if written <= 0:
                    raise PtyExitedError()
                offset += written

    async def _wait_writable(self, fd: int) -> None:
        if self._master_fd != fd or self._status == "exited":
            raise PtyExitedError()
        waiter: asyncio.Future[None] = self._loop.create_future()
        self._writable_waiter = waiter

        def _on_writable() -> None:
            self._wake_writer()

        self._loop.add_writer(fd, _on_writable)
        try:
            await waiter
        finally:
            with contextlib.suppress(ValueError, RuntimeError):
                self._loop.remove_writer(fd)
            if self._writable_waiter is waiter:
                self._writable_waiter = None

    async def resize(self, cols: int, rows: int) -> None:
        """通过 `TIOCSWINSZ` 实时更新 PTY 窗口尺寸并触发内核 `SIGWINCH`。"""
        if not (MIN_COLS <= cols <= MAX_COLS):
            raise PtyError(f"cols must be between {MIN_COLS} and {MAX_COLS}", details={"cols": cols})
        if not (MIN_ROWS <= rows <= MAX_ROWS):
            raise PtyError(f"rows must be between {MIN_ROWS} and {MAX_ROWS}", details={"rows": rows})
        fd = self._master_fd
        if fd is None or self._status == "exited":
            raise PtyExitedError()
        winsize = struct.pack("HHHH", rows, cols, 0, 0)
        try:
            fcntl.ioctl(fd, termios.TIOCSWINSZ, winsize)
        except OSError as exc:
            raise PtyExitedError() from exc
        self._cols = cols
        self._rows = rows

    async def send_signal(self, raw_signal: str) -> TerminalSignalName:
        """向 PTY 前台作业进程组或会话进程组精准投递 POSIX 信号。"""
        sig_name, sig = normalize_signal_name(raw_signal)
        if self._status == "exited" or self._master_fd is None:
            raise PtyExitedError()
        fg_pgid = self._read_fg_pgid_nowait()
        if sig in _FOREGROUND_JOB_SIGNALS:
            target = fg_pgid if fg_pgid is not None else self._pgid
            await asyncio.to_thread(_signal_pgids_sync, [target], sig)
            return sig_name

        pgids = await asyncio.to_thread(_collect_session_pgids_sync, self._pid, self._pgid, fg_pgid)
        if not pgids:
            pgids = [self._pgid]
        await asyncio.to_thread(_signal_pgids_sync, pgids, sig)
        return sig_name

    async def inspect_process_metadata(self) -> TerminalProcessMetadata:
        """异步探测当前 PTY 的前台作业进程与活跃子进程元数据。"""
        if self._status == "exited" or self._master_fd is None:
            return TerminalProcessMetadata(
                shell_pid=self._pid,
                pgid=self._pgid,
                foreground_pgid=None,
                has_active_foreground_process=False,
                active_process_count=0,
                foreground_process=None,
            )
        fg_pgid = self._read_fg_pgid_nowait()
        return await asyncio.to_thread(_collect_process_metadata_sync, self._pid, self._pgid, fg_pgid)

    async def snapshot(self) -> TerminalSnapshot:
        """构建包含活跃子进程元数据的完整终端快照。"""
        proc_meta = await self.inspect_process_metadata()
        return self.snapshot_with_metadata(proc_meta)

    def snapshot_with_metadata(self, proc_meta: TerminalProcessMetadata) -> TerminalSnapshot:
        """使用已采集的进程元数据同步构建终端快照。"""
        return TerminalSnapshot(
            id=self.id,
            worktree_id=self.worktree_id,
            cwd=self.cwd,
            shell=self.shell,
            title=self.title,
            cols=self._cols,
            rows=self._rows,
            status=self._status,
            pid=self._pid,
            pgid=self._pgid,
            exit_code=self._exit_code,
            has_active_foreground_process=proc_meta.has_active_foreground_process,
            foreground_process=proc_meta.foreground_process,
            active_process_count=proc_meta.active_process_count,
            attached_clients=len(self._subscribers),
            created_at=self.created_at,
            exited_at=self._exited_at,
        )

    async def terminate_gracefully(self) -> None:
        """幂等执行 `SIGHUP -> SIGTERM -> SIGKILL` 进程组阶梯停机，确保零孤儿进程与零 FD 泄漏。"""
        if self._status == "exited" and self._supervisor_task.done():
            self._close_master_fd()
            self._call_unregister_lifespan()
            return
        if self._terminate_task is None:
            self._terminate_task = asyncio.create_task(
                self._run_graceful_shutdown(),
                name=f"pty-terminate:{self.id}",
            )
        await asyncio.shield(self._terminate_task)

    async def _run_graceful_shutdown(self) -> None:
        if self._status == "running" or not self._supervisor_task.done():
            await self._signal_escalation_stage(signal.SIGHUP, self._config.sighup_grace_sec)
            if not self._supervisor_task.done() or await asyncio.to_thread(_has_live_session_members_sync, self._pid):
                await self._signal_escalation_stage(signal.SIGTERM, self._config.sigterm_grace_sec)
            if not self._supervisor_task.done() or await asyncio.to_thread(_has_live_session_members_sync, self._pid):
                await self._signal_escalation_stage(signal.SIGKILL, self._config.sigkill_wait_sec)
        self._close_master_fd()
        if not self._supervisor_task.done():
            try:
                await asyncio.wait_for(self._supervisor_task, timeout=self._config.sigkill_wait_sec)
            except TimeoutError:
                self._supervisor_task.cancel()
                with contextlib.suppress(asyncio.CancelledError):
                    await self._supervisor_task
        self._call_unregister_lifespan()

    async def _signal_escalation_stage(self, sig: signal.Signals, grace_sec: float) -> None:
        fg_pgid = self._read_fg_pgid_nowait()
        pgids = await asyncio.to_thread(_collect_session_pgids_sync, self._pid, self._pgid, fg_pgid)
        if pgids:
            await asyncio.to_thread(_signal_pgids_sync, pgids, sig)
        if not self._supervisor_task.done():
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(asyncio.shield(self._supervisor_task), timeout=grace_sec)
        if self._supervisor_task.done():
            await asyncio.to_thread(_wait_session_gone_sync, self._pid, min(0.2, grace_sec))

    async def force_kill(self) -> None:
        """立即对 PTY 会话内全部进程组发送 `SIGKILL` 并关闭 master fd（供停机宽限期超时升级调用）。"""
        term_task = self._terminate_task
        if term_task is not None and not term_task.done():
            term_task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await term_task
        fg_pgid = self._read_fg_pgid_nowait()
        pgids = await asyncio.to_thread(_collect_session_pgids_sync, self._pid, self._pgid, fg_pgid)
        if pgids:
            await asyncio.to_thread(_signal_pgids_sync, pgids, signal.SIGKILL)
        self._close_master_fd()
        await asyncio.to_thread(_wait_session_gone_sync, self._pid, self._config.sigkill_wait_sec)
        if not self._supervisor_task.done():
            try:
                await asyncio.wait_for(self._supervisor_task, timeout=self._config.sigkill_wait_sec)
            except TimeoutError:
                self._supervisor_task.cancel()
                with contextlib.suppress(asyncio.CancelledError):
                    await self._supervisor_task
        self._call_unregister_lifespan()

    async def wait_exited(self) -> int | None:
        """等待底层 PTY 进程结束并返回退出码。"""
        await asyncio.shield(self._supervisor_task)
        return self._exit_code


class PtyManager:
    """工作区真 PTY 终端生命周期管理器，支持多实例分屏、Worktree 休眠回收与 LifespanCoordinator 对接。"""

    def __init__(
        self,
        *,
        worktree_repo: WorktreeRepository | None = None,
        config: PtyConfig | None = None,
        credential_filter: CredentialFilter | None = None,
        realtime_hub: RealtimeHub | None = None,
        lifespan: LifespanCoordinator | None = None,
        clock: ClockFn | None = None,
    ) -> None:
        self._worktree_repo = worktree_repo
        self._config = config or PtyConfig()
        self._credential_filter = credential_filter or CredentialFilter(
            secret_registry=realtime_hub.redactor.registry if realtime_hub is not None else None
        )
        self._realtime_hub = realtime_hub
        self._lifespan = lifespan
        self._clock: ClockFn = clock if clock is not None else (lambda: datetime.now(UTC))

        self._sessions: dict[str, PtySession] = {}
        self._pending_total = 0
        self._pending_by_worktree: dict[str, int] = {}
        self._closing = False

    @property
    def config(self) -> PtyConfig:
        """当前 PTY 管理器配置。"""
        return self._config

    @property
    def active_count(self) -> int:
        """当前运行中的 PTY 终端总数。"""
        return sum(1 for session in self._sessions.values() if session.status == "running")

    @property
    def is_draining(self) -> bool:
        """PTY 管理器或关联的 LifespanCoordinator 是否已进入停机排水状态。"""
        return self._closing or (self._lifespan is not None and self._lifespan.is_draining)

    def _assert_accepting(self) -> None:
        if self._closing:
            raise ServerDrainingError()
        if self._lifespan is not None:
            self._lifespan.assert_accepting()

    async def _resolve_worktree_root(self, worktree_id: str, worktree_path: str | Path | None) -> Path:
        if worktree_path is not None:
            return Path(worktree_path)
        if self._worktree_repo is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        row = await self._worktree_repo.get(worktree_id)
        if row is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        return Path(row.path)

    def _reserve_capacity(self, worktree_id: str) -> None:
        running_total = self.active_count + self._pending_total
        if running_total >= self._config.max_total_terminals:
            raise PtyLimitReachedError(
                f"Global active terminal limit reached ({self._config.max_total_terminals}).",
                details={"max_total_terminals": self._config.max_total_terminals},
            )
        running_wt = sum(
            1 for sess in self._sessions.values() if sess.worktree_id == worktree_id and sess.status == "running"
        ) + self._pending_by_worktree.get(worktree_id, 0)
        if running_wt >= self._config.max_terminals_per_worktree:
            raise PtyLimitReachedError(
                f"Worktree '{worktree_id}' active terminal limit reached ({self._config.max_terminals_per_worktree}).",
                details={
                    "worktree_id": worktree_id,
                    "max_terminals_per_worktree": self._config.max_terminals_per_worktree,
                },
            )
        self._pending_total += 1
        self._pending_by_worktree[worktree_id] = self._pending_by_worktree.get(worktree_id, 0) + 1

    def _release_capacity(self, worktree_id: str) -> None:
        self._pending_total = max(0, self._pending_total - 1)
        remaining = self._pending_by_worktree.get(worktree_id, 0) - 1
        if remaining > 0:
            self._pending_by_worktree[worktree_id] = remaining
        else:
            self._pending_by_worktree.pop(worktree_id, None)

    def _prune_exited_sessions(self) -> None:
        exited = [sess for sess in self._sessions.values() if sess.status == "exited"]
        overflow = len(exited) - _MAX_EXITED_SESSIONS
        if overflow <= 0:
            return
        exited.sort(key=lambda sess: sess.exited_at or sess.created_at)
        for sess in exited[:overflow]:
            self._sessions.pop(sess.id, None)

    def _emit_global_event(
        self,
        op: Literal["created", "updated", "deleted"],
        session: PtySession,
        *,
        extra: Mapping[str, JsonValue] | None = None,
    ) -> None:
        if self._realtime_hub is None or self._realtime_hub.is_closed:
            return
        payload: dict[str, JsonValue] = {
            "worktree_id": session.worktree_id,
            "status": session.status,
            "pid": session.pid,
            "cols": session.cols,
            "rows": session.rows,
            "exit_code": session.exit_code,
        }
        if extra is not None:
            payload.update(extra)
        self._realtime_hub.publish_global(
            "terminal",
            session.id,
            op,
            scope={"worktree_id": session.worktree_id},
            payload=payload,
        )

    def _handle_session_exited(self, session: PtySession) -> None:
        self._emit_global_event("updated", session)
        self._prune_exited_sessions()

    async def create_terminal(
        self,
        worktree_id: str,
        *,
        cwd: str | None = None,
        worktree_path: str | Path | None = None,
        cols: int | None = None,
        rows: int | None = None,
        shell: str | None = None,
        args: Sequence[str] | None = None,
        title: str | None = None,
        env: Mapping[str, str] | None = None,
    ) -> TerminalSnapshot:
        """在指定 Worktree 下创建并启动真实 POSIX PTY 终端（经严格 realpath 与凭据过滤）。"""
        self._assert_accepting()

        eff_cols = self._config.default_cols if cols is None else cols
        eff_rows = self._config.default_rows if rows is None else rows
        if not (MIN_COLS <= eff_cols <= MAX_COLS):
            raise PtyError(f"cols must be between {MIN_COLS} and {MAX_COLS}", details={"cols": eff_cols})
        if not (MIN_ROWS <= eff_rows <= MAX_ROWS):
            raise PtyError(f"rows must be between {MIN_ROWS} and {MAX_ROWS}", details={"rows": eff_rows})

        self._reserve_capacity(worktree_id)
        try:
            worktree_root = await self._resolve_worktree_root(worktree_id, worktree_path)
            resolved_cwd = await asyncio.to_thread(_validate_cwd_sync, worktree_root, cwd)
            resolved_shell = await asyncio.to_thread(_resolve_shell_sync, shell, self._config.default_shell)
            argv = _build_shell_argv(resolved_shell, args, login_shell=self._config.login_shell)

            sanitized_env = self._credential_filter.sanitize_env(
                overrides=env,
                cwd=str(resolved_cwd),
                term=self._config.term_env,
            )
            self._assert_accepting()

            session = await self._spawn_pty_session(
                worktree_id=worktree_id,
                cwd=str(resolved_cwd),
                shell=resolved_shell,
                argv=argv,
                title=(title.strip() if title and title.strip() else os.path.basename(resolved_shell)),
                cols=eff_cols,
                rows=eff_rows,
                env=sanitized_env,
            )
            self._sessions[session.id] = session
        finally:
            self._release_capacity(worktree_id)
        self._emit_global_event("created", session)
        return await session.snapshot()

    async def _spawn_pty_session(
        self,
        *,
        worktree_id: str,
        cwd: str,
        shell: str,
        argv: Sequence[str],
        title: str,
        cols: int,
        rows: int,
        env: Mapping[str, str],
    ) -> PtySession:
        master_fd: int | None = None
        slave_fd: int | None = None
        proc: asyncio.subprocess.Process | None = None
        try:
            master_fd, slave_fd = pty.openpty()
            _configure_pty_termios(slave_fd, cols, rows)
            os.set_blocking(master_fd, False)

            spawn_coro = asyncio.create_subprocess_exec(
                *argv,
                stdin=slave_fd,
                stdout=slave_fd,
                stderr=slave_fd,
                cwd=cwd,
                env=dict(env),
                start_new_session=True,
                preexec_fn=_attach_controlling_tty,
            )
            spawn_task = asyncio.ensure_future(spawn_coro)
            try:
                spawned_proc = await asyncio.shield(spawn_task)
            except asyncio.CancelledError:
                with contextlib.suppress(OSError, asyncio.CancelledError):
                    leaked_proc = await spawn_task
                    await asyncio.to_thread(_signal_pgids_sync, [leaked_proc.pid], signal.SIGKILL)
                    await leaked_proc.wait()
                raise
            proc = spawned_proc

            # 父进程立即关闭 slave_fd，确保子进程退出时 master_fd 正常收到 EOF。
            os.close(slave_fd)
            slave_fd = None

            terminal_id = generate_id(ID_PREFIX_TERMINAL)
            session = PtySession(
                terminal_id=terminal_id,
                worktree_id=worktree_id,
                cwd=cwd,
                shell=shell,
                title=title,
                cols=cols,
                rows=rows,
                master_fd=master_fd,
                proc=spawned_proc,
                config=self._config,
                created_at=utc(self._clock()),
                clock=self._clock,
                on_exit=self._handle_session_exited,
            )
            master_fd = None

            if self._lifespan is not None:
                try:
                    unregister = self._lifespan.registry.register_pty_group(
                        terminal_id,
                        on_graceful_stop=session.terminate_gracefully,
                        on_force_kill=session.force_kill,
                    )
                except ServerDrainingError:
                    await session.terminate_gracefully()
                    raise
                session.bind_lifespan_unregister(unregister)

            logger.info(
                "已启动 PTY 终端 id={} worktree={} pid={} shell={}",
                terminal_id,
                worktree_id,
                spawned_proc.pid,
                shell,
            )
        except BaseException:
            if slave_fd is not None:
                with contextlib.suppress(OSError):
                    os.close(slave_fd)
            if master_fd is not None:
                with contextlib.suppress(OSError):
                    os.close(master_fd)
            if proc is not None and proc.returncode is None:
                with contextlib.suppress(OSError):
                    os.killpg(proc.pid, signal.SIGKILL)
                with contextlib.suppress(OSError, asyncio.CancelledError):
                    await proc.wait()
            raise
        else:
            return session

    def get_session(self, terminal_id: str) -> PtySession:
        """按终端 ID 获取内存中的 PtySession，不存在时抛出 404 ResourceNotFoundError。"""
        session = self._sessions.get(terminal_id)
        if session is None:
            raise ResourceNotFoundError(entity="terminal", entity_id=terminal_id)
        return session

    async def get_terminal(self, terminal_id: str) -> TerminalSnapshot:
        """查询单个 PTY 终端快照（含实时活跃前台子进程元数据）。"""
        session = self.get_session(terminal_id)
        return await session.snapshot()

    async def list_terminals(
        self,
        worktree_id: str,
        *,
        include_exited: bool = False,
    ) -> list[TerminalSnapshot]:
        """列举指定 Worktree 下的 PTY 终端列表及活跃子进程元数据。"""
        if self._worktree_repo is not None:
            row = await self._worktree_repo.get(worktree_id)
            if row is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)

        matching = [
            session
            for session in self._sessions.values()
            if session.worktree_id == worktree_id and (include_exited or session.status == "running")
        ]
        matching.sort(key=lambda sess: (sess.created_at, sess.id))
        if not matching:
            return []
        snapshots = await asyncio.gather(*(session.snapshot() for session in matching))
        return list(snapshots)

    async def resize_terminal(self, terminal_id: str, *, cols: int, rows: int) -> TerminalSnapshot:
        """调整指定 PTY 终端尺寸并返回最新快照。"""
        session = self.get_session(terminal_id)
        await session.resize(cols, rows)
        return await session.snapshot()

    async def send_signal(self, terminal_id: str, signal_name: str) -> tuple[TerminalSignalName, TerminalSnapshot]:
        """向指定 PTY 终端发送 POSIX 信号并返回规范信号名与最新快照。"""
        session = self.get_session(terminal_id)
        delivered = await session.send_signal(signal_name)
        return delivered, await session.snapshot()

    async def delete_terminal(self, terminal_id: str) -> TerminalSnapshot:
        """优雅终止（SIGHUP -> SIGTERM -> SIGKILL）指定 PTY 进程组并从管理器移除。"""
        session = self.get_session(terminal_id)
        await session.terminate_gracefully()
        self._sessions.pop(terminal_id, None)
        self._emit_global_event("deleted", session)
        return await session.snapshot()

    async def sleep_worktree(self, worktree_id: str) -> int:
        """在 Worktree 休眠时优雅终止其名下全部 PTY 进程组并返回回收数量。"""
        targets = [session for session in list(self._sessions.values()) if session.worktree_id == worktree_id]
        if not targets:
            return 0
        await asyncio.gather(*(session.terminate_gracefully() for session in targets))
        for session in targets:
            self._sessions.pop(session.id, None)
            self._emit_global_event("deleted", session)
        return len(targets)

    def get_worktree_root_pids(self, worktree_id: str) -> list[tuple[str | None, int]]:
        """返回指定 Worktree 当前运行中 PTY 终端的 `(terminal_id, shell_pid)` 列表，供端口发现使用。"""
        return [
            (session.id, session.pid)
            for session in self._sessions.values()
            if session.worktree_id == worktree_id and session.status == "running"
        ]

    async def close(self) -> None:
        """幂等关闭全部活跃 PTY 终端进程组并确保零泄漏任务与文件描述符。"""
        self._closing = True
        sessions = list(self._sessions.values())
        self._sessions.clear()
        if sessions:
            await asyncio.gather(*(session.terminate_gracefully() for session in sessions), return_exceptions=True)

    async def __aenter__(self) -> PtyManager:
        return self

    async def __aexit__(
        self,
        _exc_type: type[BaseException] | None,
        _exc_val: BaseException | None,
        _exc_tb: object,
    ) -> None:
        await self.close()


__all__ = [
    "ALLOWED_SIGNAL_NAMES",
    "DEFAULT_COLS",
    "DEFAULT_RING_BUFFER_BYTES",
    "DEFAULT_ROWS",
    "ID_PREFIX_TERMINAL",
    "MAX_COLS",
    "MAX_ROWS",
    "MIN_COLS",
    "MIN_ROWS",
    "ByteRingBuffer",
    "CredentialFilter",
    "ForegroundProcessInfo",
    "PtyConfig",
    "PtyError",
    "PtyExitedError",
    "PtyInvalidCwdError",
    "PtyInvalidShellError",
    "PtyInvalidSignalError",
    "PtyLimitReachedError",
    "PtyManager",
    "PtySession",
    "PtyStatus",
    "PtyStreamItem",
    "PtySubscription",
    "TerminalProcessMetadata",
    "TerminalSignalName",
    "TerminalSnapshot",
    "normalize_signal_name",
]
