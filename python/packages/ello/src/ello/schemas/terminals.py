# pyright: strict
"""工作区 PTY 终端与监听端口发现 HTTP DTO（`/v1/worktrees/{wid}/terminals`、`/v1/terminals/*`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, field_validator

from ello.services.workspace.ports import ListeningPort
from ello.services.workspace.pty import (
    ALLOWED_SIGNAL_NAMES,
    DEFAULT_COLS,
    DEFAULT_ROWS,
    MAX_COLS,
    MAX_ROWS,
    MIN_COLS,
    MIN_ROWS,
    TerminalSignalName,
    TerminalSnapshot,
)


class CreateTerminalRequest(BaseModel):
    """创建工作区 PTY 终端的严格请求体。"""

    model_config = ConfigDict(extra="forbid")

    cwd: str | None = None
    cols: int = Field(default=DEFAULT_COLS, ge=MIN_COLS, le=MAX_COLS)
    rows: int = Field(default=DEFAULT_ROWS, ge=MIN_ROWS, le=MAX_ROWS)
    shell: str | None = None
    title: str | None = Field(default=None, max_length=120)

    @field_validator("cwd", "shell")
    @classmethod
    def _reject_null_bytes(cls, value: str | None) -> str | None:
        if value is not None and "\x00" in value:
            raise ValueError("Path value must not contain null bytes.")
        return value

    @field_validator("title")
    @classmethod
    def _validate_title(cls, value: str | None) -> str | None:
        if value is None:
            return None
        stripped = value.strip()
        if not stripped:
            raise ValueError("title must not be blank.")
        return stripped


class ResizeTerminalRequest(BaseModel):
    """调整 PTY 终端行列尺寸的严格请求体。"""

    model_config = ConfigDict(extra="forbid")

    cols: int = Field(ge=MIN_COLS, le=MAX_COLS)
    rows: int = Field(ge=MIN_ROWS, le=MAX_ROWS)


class SignalTerminalRequest(BaseModel):
    """向 PTY 终端投递 POSIX 信号的严格请求体。"""

    model_config = ConfigDict(extra="forbid")

    signal: str = Field(min_length=1, max_length=32)

    @field_validator("signal")
    @classmethod
    def _validate_signal(cls, value: str) -> str:
        normalized = value.strip().upper()
        if normalized not in ALLOWED_SIGNAL_NAMES:
            allowed = ", ".join(sorted(ALLOWED_SIGNAL_NAMES))
            raise ValueError(f"Unsupported signal '{value}'. Allowed signals: {allowed}.")
        return normalized


class TerminalListResponse(BaseModel):
    """工作区 PTY 终端列表响应信封。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[TerminalSnapshot]
    next_cursor: str | None = None
    has_more: bool = False


class DeleteTerminalResponse(BaseModel):
    """终止并移除 PTY 终端的响应载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    deleted: bool = True
    terminal: TerminalSnapshot


class SignalTerminalResponse(BaseModel):
    """向 PTY 终端投递信号后的响应载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    signal: TerminalSignalName
    terminal: TerminalSnapshot


class ListeningPortListResponse(BaseModel):
    """工作区活跃监听 TCP 端口列表响应信封。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str
    items: list[ListeningPort]
    next_cursor: str | None = None
    has_more: bool = False


__all__ = [
    "CreateTerminalRequest",
    "DeleteTerminalResponse",
    "ListeningPort",
    "ListeningPortListResponse",
    "ResizeTerminalRequest",
    "SignalTerminalRequest",
    "SignalTerminalResponse",
    "TerminalListResponse",
    "TerminalSnapshot",
]
