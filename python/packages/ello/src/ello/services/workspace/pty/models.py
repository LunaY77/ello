# pyright: strict
"""PTY 终端领域异常、配置、状态快照模型与 128KB 有界字节环形缓冲。"""

from __future__ import annotations

import signal
from collections import deque
from collections.abc import Callable
from dataclasses import dataclass
from datetime import UTC, datetime
from typing import Literal, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.errors import DomainError

DEFAULT_RING_BUFFER_BYTES = 128 * 1024
DEFAULT_COLS = 80
DEFAULT_ROWS = 24
MIN_COLS = 1
MAX_COLS = 1000
MIN_ROWS = 1
MAX_ROWS = 500
ID_PREFIX_TERMINAL = "term_"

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

ALLOWED_SIGNAL_NAMES: frozenset[str] = frozenset(
    {
        "SIGINT",
        "SIGTERM",
        "SIGHUP",
        "SIGQUIT",
        "SIGTSTP",
        "SIGCONT",
        "SIGKILL",
        "SIGWINCH",
    }
)

FOREGROUND_JOB_SIGNAL_NAMES: frozenset[str] = frozenset(
    {
        "SIGINT",
        "SIGQUIT",
        "SIGTSTP",
        "SIGCONT",
        "SIGWINCH",
    }
)


def _build_platform_signal_map() -> dict[str, signal.Signals]:
    """按当前宿主平台动态构造可用信号表，避免在 Windows 上访问 POSIX 专有信号属性。"""
    mapping: dict[str, signal.Signals] = {}
    for name in ALLOWED_SIGNAL_NAMES:
        sig_obj: object = getattr(signal, name, None)
        if isinstance(sig_obj, signal.Signals):
            mapping[name] = sig_obj
    return mapping


SIGNAL_MAP: dict[str, signal.Signals] = _build_platform_signal_map()

FOREGROUND_JOB_SIGNALS: frozenset[signal.Signals] = frozenset(
    SIGNAL_MAP[name] for name in FOREGROUND_JOB_SIGNAL_NAMES if name in SIGNAL_MAP
)


def format_utc_iso(dt: datetime) -> str:
    """将时间对象格式化为 UTC 毫秒精度 ISO 8601 字符串。"""
    return dt.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


class PtyError(DomainError):
    """PTY 终端工作区基础设施领域异常基类，继承统一 `DomainError`。"""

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
        super().__init__(
            message or self.default_message,
            code=self.error_code,
            http_status=self.http_status,
            details=details,
            retryable=retryable,
        )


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


def _trim_leading_utf8_continuations(data: bytes) -> bytes:
    """在环形截断边界处跳过最多 3 个孤立 UTF-8 续字节（0x80..0xBF），避免重放首字符乱码。"""
    skip = 0
    limit = min(3, len(data))
    while skip < limit and 0x80 <= data[skip] <= 0xBF:
        skip += 1
    return data[skip:] if skip else data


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


def normalize_signal_name(raw_signal: str) -> tuple[TerminalSignalName, signal.Signals | None]:
    """规范化并校验允许投递给 PTY 终端的信号名；在 Windows 下无对应枚举时信号对象为 None。"""
    normalized = raw_signal.strip().upper()
    if normalized not in ALLOWED_SIGNAL_NAMES:
        raise PtyInvalidSignalError(
            f"Unsupported terminal signal '{raw_signal}'. Allowed: {', '.join(sorted(ALLOWED_SIGNAL_NAMES))}.",
            details={"signal": raw_signal},
        )
    return cast(TerminalSignalName, normalized), SIGNAL_MAP.get(normalized)


__all__ = [
    "ALLOWED_SIGNAL_NAMES",
    "DEFAULT_COLS",
    "DEFAULT_RING_BUFFER_BYTES",
    "DEFAULT_ROWS",
    "FOREGROUND_JOB_SIGNALS",
    "FOREGROUND_JOB_SIGNAL_NAMES",
    "ID_PREFIX_TERMINAL",
    "MAX_COLS",
    "MAX_ROWS",
    "MIN_COLS",
    "MIN_ROWS",
    "SIGNAL_MAP",
    "ByteRingBuffer",
    "ClockFn",
    "ForegroundProcessInfo",
    "PtyConfig",
    "PtyError",
    "PtyExitedError",
    "PtyInvalidCwdError",
    "PtyInvalidShellError",
    "PtyInvalidSignalError",
    "PtyLimitReachedError",
    "PtyStatus",
    "PtyStreamItem",
    "TerminalProcessMetadata",
    "TerminalSignalName",
    "TerminalSnapshot",
    "format_utc_iso",
    "normalize_signal_name",
]
