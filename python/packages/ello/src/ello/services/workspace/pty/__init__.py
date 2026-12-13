# pyright: strict
"""工作区跨平台真实 PTY 终端（POSIX PTY / Windows ConPTY）管理子包统一导出。"""

from __future__ import annotations

from ello.services.workspace.pty.env_filter import (
    CredentialFilter,
    build_shell_command_args,
    resolve_shell_sync,
)
from ello.services.workspace.pty.manager import PtyManager
from ello.services.workspace.pty.models import (
    ALLOWED_SIGNAL_NAMES,
    DEFAULT_COLS,
    DEFAULT_RING_BUFFER_BYTES,
    DEFAULT_ROWS,
    ID_PREFIX_TERMINAL,
    MAX_COLS,
    MAX_ROWS,
    MIN_COLS,
    MIN_ROWS,
    ByteRingBuffer,
    ClockFn,
    ForegroundProcessInfo,
    PtyConfig,
    PtyError,
    PtyExitedError,
    PtyInvalidCwdError,
    PtyInvalidShellError,
    PtyInvalidSignalError,
    PtyLimitReachedError,
    PtyStatus,
    PtyStreamItem,
    TerminalProcessMetadata,
    TerminalSignalName,
    TerminalSnapshot,
    normalize_signal_name,
)
from ello.services.workspace.pty.session import PtySession, PtySubscription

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
    "ClockFn",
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
    "build_shell_command_args",
    "normalize_signal_name",
    "resolve_shell_sync",
]
