# pyright: strict
"""工作台控制协议编排服务（`WorkbenchStageService`）：`ello space` 原语、真实探活、原子铺场与 ACK 协调。

架构与安全红线（RFC-1D §1.1, §1.2, §4.1 + Wave 1 R2 减法红线）：
1. 严禁使用已删除的 `ello-preview://` 协议或 `'preview'` `SpaceTabKind`；
   本地 `.html` 经边界与 `O_NOFOLLOW` 校验后以 `file://` URL 发往右分屏内置浏览器（`tab_kind="browser"`）；
2. 严格 `WorkbenchCallerScope` Fail-Closed：仅允许操纵当前 `(bot_id, session_id, worktree_id)`，
   跨 Bot/跨会话越权一律抛 403；
3. 真实探活（`--wait-port` 本机 TCP、`--wait-http` HTTP 2xx/3xx、`--wait-pattern` PTY 输出正则）与进程提前崩溃
   监听并发执行，崩溃立即中断并附带最后 40 行脱敏日志；
4. `stage` 为原子复合原语（起服务 -> 探活 -> 右分屏开内置浏览器），任一步失败自动按 PGID 回滚清场。
"""

from __future__ import annotations

import asyncio
import contextlib
import os
import re
import time
from collections import OrderedDict
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Final, Literal
from urllib.parse import urlparse
from uuid import uuid4

import httpx
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.database import Database
from ello.core.logging import log
from ello.models import BotRow, SessionRow, WorktreeRow
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.redaction import SecretRedactor
from ello.services.realtime.session_bus import HarnessId, SessionEventType
from ello.services.workspace._paths import strip_windows_extended_prefix
from ello.services.workspace.pty import PtyManager, build_shell_command_args, resolve_shell_sync
from ello.services.workspace.pty.models import PtyStreamItem

from .errors import (
    WorkbenchError,
    WorkbenchPathForbiddenError,
    WorkbenchProbeFailedError,
    WorkbenchScopeForbiddenError,
)
from .lease_manager import LeaseCleanupReport, LeaseLevel, WorkbenchLeaseManager, WorkbenchLeaseView
from .visual_scratch import (
    VisualScratchService,
    assert_safe_local_ref_syntax,
    file_url_to_local_path,
    is_path_within_root_normcase,
    read_confined_regular_file_sync,
    relative_parts_under_root_normcase,
    relative_probe_exists_or_reparse_sync,
)

type SpaceSplitTarget = Literal["right", "current"]
type SpaceFileMode = Literal["preview", "source", "diff"]
type WorkbenchAckStatus = Literal["layout_applied", "ignored", "failed"]
type CommandAckDeliveryState = Literal["layout_applied", "ignored", "failed", "pending", "no_subscriber"]

_ANSI_ESCAPE_RE: Final[re.Pattern[str]] = re.compile(r"\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07")
_TAIL_ERROR_LINES: Final[int] = 40
_DEFAULT_ACK_WAIT_SECONDS: Final[float] = 1.5
_MAX_ACK_HISTORY: Final[int] = 512
_PROBE_POLL_INTERVAL_SECONDS: Final[float] = 0.1


def _strip_ansi(text: str) -> str:
    return _ANSI_ESCAPE_RE.sub("", text)


def _extract_tail_lines(
    raw_bytes: bytes,
    *,
    redactor: SecretRedactor | None = None,
    limit: int = _TAIL_ERROR_LINES,
) -> list[str]:
    decoded = raw_bytes.decode("utf-8", errors="replace")
    cleaned = _strip_ansi(decoded).replace("\r\n", "\n").replace("\r", "\n")
    if redactor is not None:
        cleaned = redactor.redact_text(cleaned)
    lines = [line.rstrip() for line in cleaned.splitlines() if line.strip()]
    return lines[-limit:]


@dataclass(frozen=True, slots=True)
class WorkbenchCallerScope:
    """从单 Run 临时令牌派生的不可变工作台调用方作用域（零反向依赖 `ello.api`）。"""

    run_id: str
    session_id: str
    bot_id: str
    project_id: str | None = None
    worktree_id: str | None = None
    harness: HarnessId = "native"


class WorkbenchAckRecord(BaseModel):
    """前端完成布局渲染后通过 `POST /v1/workbench/ack` 回发的确认记录。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    command_id: str = Field(min_length=1)
    status: WorkbenchAckStatus
    detail: str | None = None


class SpaceTerminalRunRequest(BaseModel):
    """`ello space terminal run` 请求契约。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    cmd: str = Field(min_length=1, max_length=8192)
    name: str | None = Field(default=None, max_length=120)
    reuse: bool = False
    wait_port: int | None = Field(default=None, ge=1, le=65535)
    wait_http: str | None = Field(default=None, max_length=2048)
    wait_pattern: str | None = Field(default=None, max_length=512)
    timeout: float = Field(default=30.0, gt=0.0, le=300.0)
    lease: LeaseLevel = "run"
    lease_id: str | None = None
    item_id: str | None = None
    focus: bool = False
    split: SpaceSplitTarget = "right"
    cwd: str | None = None
    bot_id: str | None = None
    session_id: str | None = None
    worktree_id: str | None = None


class SpaceTerminalRunResponse(BaseModel):
    """`ello space terminal run` 响应契约。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = True
    terminal_id: str
    pgid: int
    name: str
    reused: bool = False
    lease_id: str
    lease_level: LeaseLevel
    ready_ms: int = 0
    port: int | None = None
    http_status: int | None = None
    matched_pattern: str | None = None
    command_id: str | None = None
    ack_status: CommandAckDeliveryState = "no_subscriber"


class SpaceBrowserOpenRequest(BaseModel):
    """`ello space browser open` 请求契约（支持 `http(s)://` 与工作区/scratch 内本地 `.html`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    url: str = Field(min_length=1, max_length=4096)
    split: SpaceSplitTarget = "right"
    reuse_origin: bool = True
    focus: bool = True
    title: str | None = Field(default=None, max_length=200)
    lease_id: str | None = None
    summary: str | None = Field(default=None, max_length=300)
    bot_id: str | None = None
    session_id: str | None = None
    worktree_id: str | None = None


class SpaceBrowserOpenResponse(BaseModel):
    """`ello space browser open` 响应契约。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = True
    command_id: str
    url: str
    pane: Literal["primary", "secondary"]
    tab_kind: Literal["browser"] = "browser"
    reuse_origin: bool
    lease_id: str | None = None
    ack_status: CommandAckDeliveryState = "no_subscriber"


class SpaceFileOpenRequest(BaseModel):
    """`ello space file open` 请求契约。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1, max_length=4096)
    line: int | None = Field(default=None, ge=1)
    mode: SpaceFileMode | None = None
    split: SpaceSplitTarget = "right"
    focus: bool = True
    title: str | None = Field(default=None, max_length=200)
    bot_id: str | None = None
    session_id: str | None = None
    worktree_id: str | None = None


class SpaceFileOpenResponse(BaseModel):
    """`ello space file open` 响应契约。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = True
    command_id: str
    tab_kind: Literal["file", "browser"]
    pane: Literal["primary", "secondary"]
    file_path: str | None = None
    url: str | None = None
    line: int | None = None
    view_mode: SpaceFileMode | None = None
    ack_status: CommandAckDeliveryState = "no_subscriber"


class SpaceStageRequest(BaseModel):
    """`ello space stage` 一键原子铺场请求契约（起服务 -> 探活 -> 右分屏内置浏览器）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    cmd: str = Field(min_length=1, max_length=8192)
    name: str | None = Field(default=None, max_length=120)
    reuse: bool = False
    wait_port: int | None = Field(default=None, ge=1, le=65535)
    wait_http: str | None = Field(default=None, max_length=2048)
    wait_pattern: str | None = Field(default=None, max_length=512)
    url: str | None = Field(default=None, max_length=4096)
    timeout: float = Field(default=30.0, gt=0.0, le=300.0)
    lease: LeaseLevel = "run"
    item_id: str | None = None
    split: SpaceSplitTarget = "right"
    reuse_origin: bool = True
    focus: bool = True
    title: str | None = Field(default=None, max_length=200)
    summary: str | None = Field(default=None, max_length=300)
    cwd: str | None = None
    bot_id: str | None = None
    session_id: str | None = None
    worktree_id: str | None = None


class SpaceStageResponse(BaseModel):
    """`ello space stage` 响应契约。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = True
    terminal_id: str
    pgid: int
    lease_id: str
    lease_level: LeaseLevel
    url: str
    pane: Literal["primary", "secondary"]
    ready_ms: int
    reused_terminal: bool = False
    terminal_command_id: str | None = None
    browser_command_id: str
    ack_status: CommandAckDeliveryState = "no_subscriber"


class SpaceListResponse(BaseModel):
    """`ello space list` 响应契约。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = True
    bot_id: str
    session_id: str
    worktree_id: str | None = None
    leases: tuple[WorkbenchLeaseView, ...] = ()


class SpaceCleanupRequest(BaseModel):
    """`ello space cleanup` 请求契约。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    lease_id: str | None = None
    all_owned: bool = False
    bot_id: str | None = None
    session_id: str | None = None


class SpaceCleanupResponse(BaseModel):
    """`ello space cleanup` 响应契约。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool = True
    report: LeaseCleanupReport


@dataclass(frozen=True, slots=True)
class _ProbeOutcome:
    ready_ms: int
    port: int | None = None
    http_status: int | None = None
    matched_pattern: str | None = None


def _pane_for_split(split: SpaceSplitTarget) -> Literal["primary", "secondary"]:
    return "secondary" if split == "right" else "primary"


def _resolve_probe_http_url(wait_http: str | None, wait_port: int | None) -> str | None:
    if not wait_http or not wait_http.strip():
        return None
    raw = wait_http.strip()
    if raw.startswith(("http://", "https://")):
        return raw
    if raw.startswith("/"):
        if wait_port is None:
            raise WorkbenchError("Relative --wait-http path requires --wait-port.", http_status=422)
        return f"http://127.0.0.1:{wait_port}{raw}"
    raise WorkbenchError(
        f"Invalid --wait-http value '{wait_http}': expected http(s)://... or leading '/' path.",
        http_status=422,
    )


async def _probe_tcp_port(port: int) -> bool:
    for host in ("127.0.0.1", "::1"):
        try:
            _reader, writer = await asyncio.wait_for(asyncio.open_connection(host, port), timeout=0.4)
        except (OSError, TimeoutError):
            continue
        writer.close()
        with contextlib.suppress(Exception):
            await writer.wait_closed()
        return True
    return False


async def _probe_http_endpoint(client: httpx.AsyncClient, url: str) -> int | None:
    try:
        resp = await client.get(url, timeout=1.0)
    except (httpx.HTTPError, OSError):
        return None
    if 200 <= resp.status_code < 400:
        return resp.status_code
    return None


def _match_confined_absolute(
    candidate: Path,
    real_roots: Sequence[Path],
    raw_path: str,
) -> tuple[Path, tuple[str, ...]]:
    stripped = strip_windows_extended_prefix(str(candidate))
    if any(seg == ".." for seg in stripped.replace("\\", "/").split("/")):
        raise WorkbenchPathForbiddenError(
            f"Absolute path must not contain parent traversal segments: {raw_path!r}",
            details={"path": raw_path},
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
        f"Path escapes authorized workspace or session scratch boundary: {raw_path!r}",
        details={"path": raw_path},
    )


def _match_confined_relative(
    cleaned: str,
    real_roots: Sequence[Path],
    raw_path: str,
) -> tuple[Path, tuple[str, ...]]:
    norm_rel = Path(cleaned.replace("\\", "/"))
    parts = tuple(p for p in norm_rel.parts if p not in ("", "."))
    if not parts or any(p == ".." or ":" in p for p in parts):
        raise WorkbenchPathForbiddenError(
            f"Relative path escapes workspace boundary: {raw_path!r}",
            details={"path": raw_path},
        )
    for root_real in real_roots:
        if relative_probe_exists_or_reparse_sync(root_real, parts):
            return root_real, parts
    return real_roots[0], parts


def _resolve_confined_path_sync(
    raw_path: str,
    allowed_roots: Sequence[Path],
    *,
    require_html: bool = False,
) -> tuple[Path, Path]:
    """在授权根目录集合内校验目标文件（禁止符号链接/Junction 穿透、驱动器相对路径、ADS 与目录逃逸）。"""
    cleaned = raw_path.strip()
    if not cleaned or "\x00" in cleaned:
        raise WorkbenchPathForbiddenError("Target path must not be empty or contain null bytes.")
    if cleaned.lower().startswith("file://"):
        try:
            cleaned = file_url_to_local_path(cleaned)
        except ValueError as exc:
            raise WorkbenchPathForbiddenError(str(exc)) from exc

    # 触盘前统一拦截驱动器相对路径、Windows 无盘符根相对路径与 NTFS ADS，消除 403/404 Oracle
    assert_safe_local_ref_syntax(cleaned, raw_path)

    real_roots = [Path(os.path.realpath(r)) for r in allowed_roots if r.exists()]
    if not real_roots:
        raise WorkbenchPathForbiddenError("No authorized workspace or scratch root is available.")

    candidate = Path(strip_windows_extended_prefix(cleaned))
    if candidate.is_absolute():
        matched_root, rel_parts = _match_confined_absolute(candidate, real_roots, raw_path)
    else:
        matched_root, rel_parts = _match_confined_relative(cleaned, real_roots, raw_path)

    # 使用 O_RDONLY | O_NOFOLLOW + (dev, ino) 复核，彻底阻断中间目录或目标文件符号链接逃逸
    _raw, _rev, resolved = read_confined_regular_file_sync(
        matched_root,
        rel_parts,
        max_bytes=16 * 1024 * 1024,
        entity_label="workspace_file",
    )
    if require_html and resolved.suffix.lower() not in (".html", ".htm"):
        raise WorkbenchPathForbiddenError(
            f"Local browser open only permits .html/.htm files inside authorized workspace: {raw_path!r}",
            details={"path": raw_path},
        )
    return matched_root, resolved


def _is_path_inside_root_sync(target: Path, root: Path) -> bool:
    """判断 `target` 是否位于 `root`（含相等）之内（经 `realpath` + `normcase` 兼容符号链接与 Windows 盘符大小写）。"""
    target_real = os.path.realpath(target)
    root_real = os.path.realpath(root)
    return is_path_within_root_normcase(root_real, target_real)


def _assert_browser_local_html_allowed_sync(
    resolved: Path,
    *,
    ello_home: Path,
    scratch_dir: Path,
    worktree_id: str | None,
) -> None:
    """对齐 Electron `WindowManager.isForbiddenLocalRoot` 边界，阻断 `ELLO_HOME`/`chat-scratch` 的 `file://` 导航。

    Electron 桌面端出于凭据隔离安全策略，硬拦截 `ELLO_HOME`（含 `chat-scratch` 与 Bot Home Workspace）
    以及 `~/.ello` 下的本地 `file://` 加载；服务端在此提前返回 422 与自纠错引导，避免向桌面下发必然报
    `ERR_NAVIGATION_FAILED` 的无效命令。
    """
    if _is_path_inside_root_sync(resolved, scratch_dir):
        raise WorkbenchError(
            (
                "Local file:// browser open is not allowed inside ELLO_CHAT_SCRATCH_DIR "
                "(blocked by Electron desktop security). "
                f'Embed scratch HTML inline in your reply with ::ello-visual{{file="{resolved.name}" title="..."}} '
                "or write the page into a bound project worktree / serve it via `ello space stage`."
            ),
            http_status=422,
            error_code="WORKBENCH_LOCAL_BROWSER_PATH_UNSUPPORTED",
            details={
                "path": str(resolved),
                "reason": "scratch_dir_forbidden_for_file_browser",
                "suggested_directive": f'::ello-visual{{file="{resolved.name}" title="{resolved.stem}"}}',
            },
        )

    forbidden_homes: list[Path] = [ello_home, Path.home() / ".ello"]
    env_ello_home = os.environ.get("ELLO_HOME", "").strip()
    if env_ello_home:
        forbidden_homes.append(Path(env_ello_home))

    in_ello_home = any(_is_path_inside_root_sync(resolved, home_root) for home_root in forbidden_homes)
    if worktree_id is None or in_ello_home:
        raise WorkbenchError(
            (
                "Local file:// browser open requires an .html file inside a bound project worktree outside ELLO_HOME "
                "(Electron blocks file:// navigation under ELLO_HOME and bot home workspaces). "
                'Use `ello space stage --cmd "python3 -m http.server <port>" --wait-port <port> '
                '--url "http://127.0.0.1:<port>/"` to preview over loopback HTTP, write into a bound project worktree, '
                "or embed inline with ::ello-visual."
            ),
            http_status=422,
            error_code="WORKBENCH_LOCAL_BROWSER_PATH_UNSUPPORTED",
            details={
                "path": str(resolved),
                "reason": "ello_home_or_unbound_worktree_forbidden_for_file_browser",
                "worktree_id": worktree_id,
            },
        )


def _resolve_existing_dir_sync(raw_path: str) -> Path | None:
    resolved = Path(raw_path).expanduser().resolve()
    return resolved if resolved.is_dir() else None


def _resolve_path_sync(raw_path: str) -> Path:
    return Path(raw_path).expanduser().resolve()


def _relative_or_absolute_sync(resolved: Path, wt_root: Path) -> str:
    ws_real = Path(os.path.realpath(wt_root))
    parts = relative_parts_under_root_normcase(resolved, ws_real)
    if parts:
        return "/".join(parts)
    return str(resolved)


def _assert_explicit_scope_ids(
    caller: WorkbenchCallerScope,
    *,
    requested_bot_id: str | None,
    requested_session_id: str | None,
) -> None:
    if requested_bot_id is not None and requested_bot_id.strip() and requested_bot_id.strip() != caller.bot_id:
        raise WorkbenchScopeForbiddenError(
            f"Cannot control bot '{requested_bot_id}' from run scope bound to bot '{caller.bot_id}'.",
            details={"requested_bot_id": requested_bot_id, "caller_bot_id": caller.bot_id},
        )
    if (
        requested_session_id is not None
        and requested_session_id.strip()
        and requested_session_id.strip() != caller.session_id
    ):
        raise WorkbenchScopeForbiddenError(
            f"Cannot control session '{requested_session_id}' from run scope bound to '{caller.session_id}'.",
            details={"requested_session_id": requested_session_id, "caller_session_id": caller.session_id},
        )


def _assert_worktree_scope_id(effective_wt_id: str | None, requested_worktree_id: str | None) -> None:
    req_wt = requested_worktree_id.strip() if requested_worktree_id else ""
    if not req_wt:
        return
    if effective_wt_id is None:
        raise WorkbenchScopeForbiddenError(
            f"Run scope is not bound to worktree '{req_wt}'.",
            details={"requested_worktree_id": req_wt},
        )
    if req_wt != effective_wt_id:
        raise WorkbenchScopeForbiddenError(
            f"Cannot control worktree '{req_wt}' from scope bound to '{effective_wt_id}'.",
            details={"requested_worktree_id": req_wt, "bound_worktree_id": effective_wt_id},
        )


@dataclass(slots=True)
class _ProbeTracker:
    """单次就绪探测的累积缓冲与多条件就绪状态机。"""

    terminal_id: str
    wait_port: int | None
    wait_http_url: str | None
    wait_pattern: re.Pattern[str] | None
    redactor: SecretRedactor | None
    accumulated: bytearray
    port_ready: bool = False
    http_ready: bool = False
    pattern_ready: bool = False
    http_status: int | None = None
    matched_pattern: str | None = None

    def __post_init__(self) -> None:
        self.port_ready = self.wait_port is None
        self.http_ready = self.wait_http_url is None
        self.pattern_ready = self.wait_pattern is None
        if self.wait_pattern is not None and self.accumulated:
            self._match_pattern()

    @property
    def is_ready(self) -> bool:
        return self.port_ready and self.http_ready and self.pattern_ready

    def _match_pattern(self) -> None:
        if self.pattern_ready or self.wait_pattern is None:
            return
        text = _strip_ansi(self.accumulated.decode("utf-8", errors="replace"))
        matched = self.wait_pattern.search(text)
        if matched is not None:
            self.pattern_ready = True
            self.matched_pattern = matched.group(0)

    def raise_premature_exit(self, exit_code: int | None, *, fallback_bytes: bytes | None = None) -> None:
        raw = fallback_bytes if fallback_bytes else bytes(self.accumulated)
        tail = _extract_tail_lines(raw, redactor=self.redactor)
        raise WorkbenchProbeFailedError(
            f"Process exited prematurely (exit_code={exit_code}) before readiness probe succeeded.",
            details={
                "terminal_id": self.terminal_id,
                "exit_code": exit_code,
                "tail_lines": list(tail),
                "tail_output": "\n".join(tail),
            },
        )

    def consume_item(self, item: PtyStreamItem) -> None:
        if item.kind == "output" and item.data:
            self.accumulated.extend(item.data)
            self._match_pattern()
        elif item.kind == "exit":
            self.raise_premature_exit(item.exit_code)

    def drain_queue(self, queue: asyncio.Queue[PtyStreamItem]) -> None:
        while True:
            try:
                item = queue.get_nowait()
            except asyncio.QueueEmpty:
                return
            self.consume_item(item)


class WorkbenchStageService:
    """`ello space` 后端统一编排门面：Scope 校验、真实探活、原子铺场、Lease 托管与 ACK 协调。"""

    def __init__(
        self,
        *,
        db: Database,
        ello_home: Path,
        pty_manager: PtyManager,
        realtime_hub: RealtimeHub,
        lease_manager: WorkbenchLeaseManager,
        visual_scratch: VisualScratchService,
        redactor: SecretRedactor | None = None,
        ack_wait_seconds: float = _DEFAULT_ACK_WAIT_SECONDS,
    ) -> None:
        self._db = db
        self._ello_home = ello_home.expanduser().resolve()
        self._pty = pty_manager
        self._hub = realtime_hub
        self._leases = lease_manager
        self._scratch = visual_scratch
        self._redactor = redactor or realtime_hub.redactor
        self._ack_wait_seconds = ack_wait_seconds

        self._ack_waiters: dict[str, asyncio.Future[WorkbenchAckRecord]] = {}
        self._ack_history: OrderedDict[str, WorkbenchAckRecord] = OrderedDict()

    @property
    def lease_manager(self) -> WorkbenchLeaseManager:
        """关联的 4 级 PGID 租约管理器。"""
        return self._leases

    @property
    def visual_scratch(self) -> VisualScratchService:
        """关联的会话视觉卡隔离目录服务。"""
        return self._scratch

    async def resolve_session_workspace_roots(self, session_id: str) -> tuple[Path, ...]:
        """解析指定会话允许读取本地视觉卡图片的工作区根目录集合（不包含越权目录）。"""
        raw_candidates: list[str] = []
        async with self._db.read_session() as db_session:
            sess_row = await db_session.get(SessionRow, session_id)
            if sess_row is None:
                return ()
            if sess_row.worktree_id:
                wt_row = await db_session.get(WorktreeRow, sess_row.worktree_id)
                if wt_row is not None and wt_row.path:
                    raw_candidates.append(wt_row.path)
            raw_candidates.append(str(self._ello_home / "bots" / sess_row.bot_id / "workspace"))

        roots: list[Path] = []
        for candidate in raw_candidates:
            resolved = await asyncio.to_thread(_resolve_existing_dir_sync, candidate)
            if resolved is not None and resolved not in roots:
                roots.append(resolved)
        return tuple(roots)

    def record_ack(
        self,
        *,
        command_id: str,
        status: WorkbenchAckStatus,
        detail: str | None = None,
    ) -> WorkbenchAckRecord:
        """记录来自前端 `POST /v1/workbench/ack` 的布局生效回执并唤醒等待协程。"""
        cleaned_id = command_id.strip()
        record = WorkbenchAckRecord(command_id=cleaned_id, status=status, detail=detail)
        self._ack_history[cleaned_id] = record
        self._ack_history.move_to_end(cleaned_id)
        while len(self._ack_history) > _MAX_ACK_HISTORY:
            self._ack_history.popitem(last=False)

        waiter = self._ack_waiters.pop(cleaned_id, None)
        if waiter is not None and not waiter.done():
            waiter.set_result(record)
        return record

    async def _assert_caller_scope(
        self,
        caller: WorkbenchCallerScope,
        *,
        requested_bot_id: str | None = None,
        requested_session_id: str | None = None,
        requested_worktree_id: str | None = None,
    ) -> tuple[str | None, Path, str]:
        """Fail-Closed 校验调用方作用域并解析 `(worktree_id, workspace_root, bot_name)`。"""
        _assert_explicit_scope_ids(
            caller,
            requested_bot_id=requested_bot_id,
            requested_session_id=requested_session_id,
        )

        bot_name = caller.bot_id
        resolved_wt_id: str | None = caller.worktree_id
        raw_wt_path: str | None = None

        async with self._db.read_session() as db_session:
            sess_row = await db_session.get(SessionRow, caller.session_id)
            if sess_row is not None and sess_row.bot_id != caller.bot_id:
                raise WorkbenchScopeForbiddenError(
                    "Authenticated session does not belong to authenticated bot.",
                    details={"session_id": caller.session_id, "bot_id": caller.bot_id},
                )
            bot_row = await db_session.get(BotRow, caller.bot_id)
            if bot_row is not None and bot_row.name:
                bot_name = bot_row.name

            effective_wt_id = resolved_wt_id or (sess_row.worktree_id if sess_row is not None else None)
            _assert_worktree_scope_id(effective_wt_id, requested_worktree_id)

            if effective_wt_id is not None:
                wt_row = await db_session.get(WorktreeRow, effective_wt_id)
                if wt_row is not None and wt_row.path:
                    resolved_wt_id = wt_row.id
                    raw_wt_path = wt_row.path

        if raw_wt_path is not None:
            resolved_wt_path = await asyncio.to_thread(_resolve_path_sync, raw_wt_path)
        else:
            bot_ws_str = str(self._ello_home / "bots" / caller.bot_id / "workspace")
            resolved_wt_path = await asyncio.to_thread(_resolve_path_sync, bot_ws_str)
            await asyncio.to_thread(resolved_wt_path.mkdir, parents=True, exist_ok=True)
        return resolved_wt_id, resolved_wt_path, bot_name

    async def _emit_command_and_await_ack(
        self,
        caller: WorkbenchCallerScope,
        *,
        payload: dict[str, JsonValue],
    ) -> tuple[str, CommandAckDeliveryState]:
        command_id = str(payload.get("command_id") or f"cmd_{uuid4().hex[:12]}")
        payload["command_id"] = command_id
        payload.setdefault("bot_id", caller.bot_id)

        if self._hub.is_closed:
            return command_id, "no_subscriber"

        has_subscriber = self._hub.session_bus.subscriber_count(caller.session_id) > 0
        waiter: asyncio.Future[WorkbenchAckRecord] | None = None
        if has_subscriber and self._ack_wait_seconds > 0:
            loop = asyncio.get_running_loop()
            waiter = loop.create_future()
            self._ack_waiters[command_id] = waiter

        self._hub.publish_session(
            caller.session_id,
            SessionEventType.WORKBENCH_COMMAND,
            harness=caller.harness,
            run_id=caller.run_id,
            payload=payload,
        )

        if waiter is None:
            return command_id, "no_subscriber"

        existing = self._ack_history.get(command_id)
        if existing is not None:
            self._ack_waiters.pop(command_id, None)
            return command_id, existing.status

        try:
            ack = await asyncio.wait_for(waiter, timeout=self._ack_wait_seconds)
        except TimeoutError:
            self._ack_waiters.pop(command_id, None)
            return command_id, "pending"
        else:
            return command_id, ack.status

    async def _probe_network_step(self, tracker: _ProbeTracker, http_client: httpx.AsyncClient) -> None:
        if not tracker.port_ready and tracker.wait_port is not None:
            tracker.port_ready = await _probe_tcp_port(tracker.wait_port)
        if tracker.port_ready and not tracker.http_ready and tracker.wait_http_url is not None:
            status_code = await _probe_http_endpoint(http_client, tracker.wait_http_url)
            if status_code is not None:
                tracker.http_status = status_code
                tracker.http_ready = True

    def _raise_probe_timeout(
        self,
        tracker: _ProbeTracker,
        *,
        ring_bytes: bytes,
        timeout: float,
    ) -> None:
        tail = _extract_tail_lines(ring_bytes or bytes(tracker.accumulated), redactor=self._redactor)
        raise WorkbenchProbeFailedError(
            f"Readiness probe timed out after {timeout:.1f}s.",
            details={
                "terminal_id": tracker.terminal_id,
                "timeout_seconds": timeout,
                "wait_port": tracker.wait_port,
                "wait_http": tracker.wait_http_url,
                "port_ready": tracker.port_ready,
                "http_ready": tracker.http_ready,
                "pattern_ready": tracker.pattern_ready,
                "tail_lines": list(tail),
                "tail_output": "\n".join(tail),
            },
        )

    async def _wait_for_probes(
        self,
        *,
        terminal_id: str,
        wait_port: int | None,
        wait_http_url: str | None,
        wait_pattern: re.Pattern[str] | None,
        timeout: float,
    ) -> _ProbeOutcome:
        """并发执行真实 TCP/HTTP/PTY 正则探活并实时监听进程提前退出。"""
        start_mono = time.monotonic()
        if wait_port is None and wait_http_url is None and wait_pattern is None:
            return _ProbeOutcome(ready_ms=0)

        pty_session = self._pty.get_session(terminal_id)
        sub = pty_session.subscribe()
        deadline = start_mono + timeout
        tracker = _ProbeTracker(
            terminal_id=terminal_id,
            wait_port=wait_port,
            wait_http_url=wait_http_url,
            wait_pattern=wait_pattern,
            redactor=self._redactor,
            accumulated=bytearray(sub.replay_bytes),
        )

        try:
            async with httpx.AsyncClient(follow_redirects=False, trust_env=False) as http_client:
                while True:
                    tracker.drain_queue(sub.queue)
                    if pty_session.status == "exited" and not tracker.is_ready:
                        tracker.raise_premature_exit(
                            pty_session.exit_code,
                            fallback_bytes=pty_session.ring_buffer.snapshot(align_utf8=True),
                        )

                    await self._probe_network_step(tracker, http_client)
                    if tracker.is_ready:
                        elapsed_ms = max(0, int((time.monotonic() - start_mono) * 1000))
                        return _ProbeOutcome(
                            ready_ms=elapsed_ms,
                            port=wait_port,
                            http_status=tracker.http_status,
                            matched_pattern=tracker.matched_pattern,
                        )

                    remaining = deadline - time.monotonic()
                    if remaining <= 0:
                        self._raise_probe_timeout(
                            tracker,
                            ring_bytes=pty_session.ring_buffer.snapshot(align_utf8=True),
                            timeout=timeout,
                        )

                    with contextlib.suppress(TimeoutError):
                        next_item = await asyncio.wait_for(
                            sub.queue.get(),
                            timeout=min(_PROBE_POLL_INTERVAL_SECONDS, remaining),
                        )
                        tracker.consume_item(next_item)
        finally:
            sub.close()

    async def terminal_run(
        self,
        caller: WorkbenchCallerScope,
        req: SpaceTerminalRunRequest,
    ) -> SpaceTerminalRunResponse:
        """执行 `ello space terminal run`：按需复用同名终端或拉起受管 PTY，执行真实探活并推送工作台指令。"""
        wt_id, wt_root, bot_name = await self._assert_caller_scope(
            caller,
            requested_bot_id=req.bot_id,
            requested_session_id=req.session_id,
            requested_worktree_id=req.worktree_id,
        )
        wait_http_url = _resolve_probe_http_url(req.wait_http, req.wait_port)
        compiled_pattern: re.Pattern[str] | None = None
        if req.wait_pattern is not None:
            try:
                compiled_pattern = re.compile(req.wait_pattern)
            except re.error as exc:
                raise WorkbenchError(f"Invalid --wait-pattern regex: {exc}", http_status=422) from exc

        term_name = (req.name or "").strip() or req.cmd.strip().splitlines()[0][:40]
        pane = _pane_for_split(req.split)

        reused = False
        terminal_id: str
        pgid: int
        lease_view: WorkbenchLeaseView

        reusable = (
            await self._leases.find_reusable_terminal(
                bot_id=caller.bot_id,
                session_id=caller.session_id,
                name=term_name,
            )
            if req.reuse
            else None
        )
        if reusable is not None:
            reused = True
            reused_lease_id, terminal_id = reusable
            snap = await self._pty.get_terminal(terminal_id)
            pgid = snap.pgid
            lease_view = await self._leases.create_or_reuse_lease(
                level=req.lease,
                bot_id=caller.bot_id,
                session_id=caller.session_id,
                harness=caller.harness,
                run_id=caller.run_id,
                worktree_id=wt_id,
                item_id=req.item_id,
                lease_id=reused_lease_id,
            )
        else:
            lease_view = await self._leases.create_or_reuse_lease(
                level=req.lease,
                bot_id=caller.bot_id,
                session_id=caller.session_id,
                harness=caller.harness,
                run_id=caller.run_id,
                worktree_id=wt_id,
                item_id=req.item_id,
                lease_id=req.lease_id,
            )
            effective_wt_id = wt_id or f"botws_{caller.bot_id}"
            resolved_shell = await asyncio.to_thread(resolve_shell_sync, None, self._pty.config.default_shell)
            cmd_args = build_shell_command_args(resolved_shell, req.cmd)
            snap = await self._pty.create_terminal(
                effective_wt_id,
                cwd=req.cwd,
                worktree_path=wt_root,
                shell=resolved_shell,
                args=cmd_args,
                title=term_name,
            )
            terminal_id = snap.id
            pgid = snap.pgid
            await self._leases.attach_terminal(
                lease_view.lease_id,
                terminal_id=terminal_id,
                pgid=pgid,
                name=term_name,
                ports=(req.wait_port,) if req.wait_port is not None else (),
            )

        cmd_payload: dict[str, JsonValue] = {
            "action": "open_tab",
            "bot_id": caller.bot_id,
            "bot_name": bot_name,
            "tab_kind": "terminal",
            "pane": pane,
            "focus": req.focus,
            "terminal_id": terminal_id,
            "lease_id": lease_view.lease_id,
            "title": term_name,
        }
        command_id, ack_status = await self._emit_command_and_await_ack(caller, payload=cmd_payload)

        try:
            probe = await self._wait_for_probes(
                terminal_id=terminal_id,
                wait_port=req.wait_port,
                wait_http_url=wait_http_url,
                wait_pattern=compiled_pattern,
                timeout=req.timeout,
            )
        except WorkbenchProbeFailedError as exc:
            if not reused:
                report = await self._leases.reclaim_lease(
                    lease_view.lease_id,
                    caller_bot_id=caller.bot_id,
                    caller_session_id=caller.session_id,
                    reason="probe_failed_rollback",
                    emit_receipt=False,
                )
                details = dict(exc.details)
                details["rolled_back"] = True
                details["rollback_stopped_count"] = report.stopped_count
                details["rollback_failed_count"] = report.failed_count
                raise WorkbenchProbeFailedError(exc.message, details=details) from exc
            raise

        return SpaceTerminalRunResponse(
            terminal_id=terminal_id,
            pgid=pgid,
            name=term_name,
            reused=reused,
            lease_id=lease_view.lease_id,
            lease_level=lease_view.level,
            ready_ms=probe.ready_ms,
            port=probe.port,
            http_status=probe.http_status,
            matched_pattern=probe.matched_pattern,
            command_id=command_id,
            ack_status=ack_status,
        )

    def _validate_browser_url_sync(
        self,
        raw_url: str,
        *,
        worktree_id: str | None,
        wt_root: Path,
        scratch_dir: Path,
    ) -> str:
        """校验内置浏览器导航目标：支持 `http(s)://` 及绑定项目 Worktree（`ELLO_HOME` 外）本地 `.html`/`.htm`。"""
        trimmed = raw_url.strip()
        if not trimmed:
            raise WorkbenchError("Browser URL must not be empty.", http_status=422)
        parsed = urlparse(trimmed)
        scheme = parsed.scheme.lower()
        if scheme in ("http", "https"):
            if not parsed.netloc:
                raise WorkbenchError(f"Invalid HTTP(S) URL: {raw_url!r}", http_status=422)
            return trimmed
        if scheme == "ello-preview":
            raise WorkbenchError(
                "Legacy 'ello-preview://' scheme is removed; pass an http(s):// URL or a local .html path.",
                http_status=422,
            )
        # Windows 盘符绝对路径（如 `C:\foo\a.html`）会被 urlparse 解析出单字母 scheme，需排除
        is_win_drive_path = len(scheme) == 1 and len(trimmed) >= 2 and trimmed[1] == ":"
        if scheme and scheme != "file" and not is_win_drive_path:
            raise WorkbenchPathForbiddenError(
                (
                    f"Unsupported browser URL scheme '{scheme}'. "
                    "Only http(s) and bound-worktree local .html files are allowed."
                ),
                details={"url": raw_url, "scheme": scheme},
            )
        _root, resolved = _resolve_confined_path_sync(trimmed, (wt_root, scratch_dir), require_html=True)
        _assert_browser_local_html_allowed_sync(
            resolved,
            ello_home=self._ello_home,
            scratch_dir=scratch_dir,
            worktree_id=worktree_id,
        )
        return resolved.as_uri()

    async def browser_open(
        self,
        caller: WorkbenchCallerScope,
        req: SpaceBrowserOpenRequest,
    ) -> SpaceBrowserOpenResponse:
        """执行 `ello space browser open`：在当前 Bot Space 右分屏或当前栏打开内置浏览器（`tab_kind="browser"`）。"""
        wt_id, wt_root, bot_name = await self._assert_caller_scope(
            caller,
            requested_bot_id=req.bot_id,
            requested_session_id=req.session_id,
            requested_worktree_id=req.worktree_id,
        )
        scratch_dir = self._scratch.scratch_dir_for(caller.session_id)
        safe_url = await asyncio.to_thread(
            self._validate_browser_url_sync,
            req.url,
            worktree_id=wt_id,
            wt_root=wt_root,
            scratch_dir=scratch_dir,
        )
        pane = _pane_for_split(req.split)
        if req.lease_id is not None:
            # 校验传入 lease_id 归属同一 (bot_id, session_id)，防跨 Bot 越权挂载
            leases = await self._leases.list_leases(include_released=False)
            matching = next((item for item in leases if item.lease_id == req.lease_id), None)
            if matching is not None and (matching.bot_id != caller.bot_id or matching.session_id != caller.session_id):
                raise WorkbenchScopeForbiddenError(
                    f"Lease '{req.lease_id}' belongs to another bot/session scope.",
                    details={"lease_id": req.lease_id},
                )
            if matching is not None:
                await self._leases.attach_browser_tab(req.lease_id)

        cmd_payload: dict[str, JsonValue] = {
            "action": "open_tab",
            "bot_id": caller.bot_id,
            "bot_name": bot_name,
            "tab_kind": "browser",
            "pane": pane,
            "focus": req.focus,
            "url": safe_url,
            "reuse_origin": req.reuse_origin,
        }
        if req.lease_id is not None:
            cmd_payload["lease_id"] = req.lease_id
        if req.title:
            cmd_payload["title"] = req.title
        if req.summary:
            cmd_payload["summary"] = req.summary

        command_id, ack_status = await self._emit_command_and_await_ack(caller, payload=cmd_payload)
        return SpaceBrowserOpenResponse(
            command_id=command_id,
            url=safe_url,
            pane=pane,
            reuse_origin=req.reuse_origin,
            lease_id=req.lease_id,
            ack_status=ack_status,
        )

    async def file_open(
        self,
        caller: WorkbenchCallerScope,
        req: SpaceFileOpenRequest,
    ) -> SpaceFileOpenResponse:
        """执行 `ello space file open`：经路径防逃逸校验后在工作台打开源码/Diff/文档（无行号 HTML 直达内置浏览器）。"""
        wt_id, wt_root, bot_name = await self._assert_caller_scope(
            caller,
            requested_bot_id=req.bot_id,
            requested_session_id=req.session_id,
            requested_worktree_id=req.worktree_id,
        )
        scratch_dir = self._scratch.scratch_dir_for(caller.session_id)
        _matched_root, resolved = await asyncio.to_thread(
            _resolve_confined_path_sync,
            req.path,
            (wt_root, scratch_dir),
            require_html=False,
        )
        pane = _pane_for_split(req.split)
        is_html = resolved.suffix.lower() in (".html", ".htm")

        # Wave 1 R2 减法红线：严禁发出 tab_kind='preview' 或 ello-preview://；
        # 未指定行号且非 source/diff 模式的本地 .html 直接发往右分屏内置浏览器（file://），
        # 并严格拦截 ELLO_HOME / chat-scratch（返回 422 自纠错提示，与 Electron 桌面安全边界对齐）。
        if is_html and req.line is None and req.mode in (None, "preview"):
            await asyncio.to_thread(
                _assert_browser_local_html_allowed_sync,
                resolved,
                ello_home=self._ello_home,
                scratch_dir=scratch_dir,
                worktree_id=wt_id,
            )
            file_uri = resolved.as_uri()
            cmd_payload: dict[str, JsonValue] = {
                "action": "open_tab",
                "bot_id": caller.bot_id,
                "bot_name": bot_name,
                "tab_kind": "browser",
                "pane": pane,
                "focus": req.focus,
                "url": file_uri,
                "title": req.title or resolved.name,
            }
            command_id, ack_status = await self._emit_command_and_await_ack(caller, payload=cmd_payload)
            return SpaceFileOpenResponse(
                command_id=command_id,
                tab_kind="browser",
                pane=pane,
                url=file_uri,
                ack_status=ack_status,
            )

        display_path = await asyncio.to_thread(_relative_or_absolute_sync, resolved, wt_root)

        effective_mode: SpaceFileMode = (
            "source"
            if req.line is not None
            else (
                req.mode
                if req.mode is not None
                else ("preview" if resolved.suffix.lower() in (".md", ".mdx") else "source")
            )
        )
        cmd_payload = {
            "action": "open_tab",
            "bot_id": caller.bot_id,
            "bot_name": bot_name,
            "tab_kind": "file",
            "pane": pane,
            "focus": req.focus,
            "file_path": display_path,
            "view_mode": effective_mode,
            "title": req.title or resolved.name,
        }
        if req.line is not None:
            cmd_payload["line"] = req.line

        command_id, ack_status = await self._emit_command_and_await_ack(caller, payload=cmd_payload)
        return SpaceFileOpenResponse(
            command_id=command_id,
            tab_kind="file",
            pane=pane,
            file_path=display_path,
            line=req.line,
            view_mode=effective_mode,
            ack_status=ack_status,
        )

    async def stage(
        self,
        caller: WorkbenchCallerScope,
        req: SpaceStageRequest,
    ) -> SpaceStageResponse:
        """执行一键原子铺场 `ello space stage`：起服务 -> 真实探活 -> 右分屏开内置浏览器，任一步失败自动回滚杀 PGID。"""
        target_url = (req.url or "").strip()
        if not target_url:
            if req.wait_http and req.wait_http.strip().startswith(("http://", "https://")):
                target_url = req.wait_http.strip()
            elif req.wait_port is not None:
                suffix = req.wait_http.strip() if req.wait_http and req.wait_http.strip().startswith("/") else ""
                target_url = f"http://127.0.0.1:{req.wait_port}{suffix}"
            else:
                raise WorkbenchError(
                    "ello space stage requires --url or --wait-port (or full http(s):// --wait-http).",
                    http_status=422,
                )

        # 预先校验目标 URL，避免服务已启动后才因 URL 非法回滚
        wt_id, wt_root, _bot_name = await self._assert_caller_scope(
            caller,
            requested_bot_id=req.bot_id,
            requested_session_id=req.session_id,
            requested_worktree_id=req.worktree_id,
        )
        scratch_dir = self._scratch.scratch_dir_for(caller.session_id)
        validated_url = await asyncio.to_thread(
            self._validate_browser_url_sync,
            target_url,
            worktree_id=wt_id,
            wt_root=wt_root,
            scratch_dir=scratch_dir,
        )

        term_res = await self.terminal_run(
            caller,
            SpaceTerminalRunRequest(
                cmd=req.cmd,
                name=req.name,
                reuse=req.reuse,
                wait_port=req.wait_port,
                wait_http=req.wait_http,
                wait_pattern=req.wait_pattern,
                timeout=req.timeout,
                lease=req.lease,
                item_id=req.item_id,
                focus=False,
                split=req.split,
                cwd=req.cwd,
                bot_id=req.bot_id,
                session_id=req.session_id,
                worktree_id=req.worktree_id,
            ),
        )

        try:
            browser_res = await self.browser_open(
                caller,
                SpaceBrowserOpenRequest(
                    url=validated_url,
                    split=req.split,
                    reuse_origin=req.reuse_origin,
                    focus=req.focus,
                    title=req.title,
                    lease_id=term_res.lease_id,
                    summary=req.summary,
                    bot_id=req.bot_id,
                    session_id=req.session_id,
                    worktree_id=req.worktree_id,
                ),
            )
        except Exception as exc:
            # 原子回滚：浏览器打开失败时立即按 PGID 回收本步新拉起的进程，防止端口与僵尸进程泄漏
            if not term_res.reused:
                await self._leases.reclaim_lease(
                    term_res.lease_id,
                    caller_bot_id=caller.bot_id,
                    caller_session_id=caller.session_id,
                    reason="stage_browser_open_rollback",
                    emit_receipt=False,
                )
            log.warning(
                "ello space stage 浏览器打开阶段失败，已执行 PGID 回滚",
                event_name="workbench_stage_rollback",
                lease_id=term_res.lease_id,
                terminal_id=term_res.terminal_id,
                error=str(exc),
            )
            raise

        return SpaceStageResponse(
            terminal_id=term_res.terminal_id,
            pgid=term_res.pgid,
            lease_id=term_res.lease_id,
            lease_level=term_res.lease_level,
            url=browser_res.url,
            pane=browser_res.pane,
            ready_ms=term_res.ready_ms,
            reused_terminal=term_res.reused,
            terminal_command_id=term_res.command_id,
            browser_command_id=browser_res.command_id,
            ack_status=browser_res.ack_status,
        )

    async def list_space(
        self,
        caller: WorkbenchCallerScope,
        *,
        requested_bot_id: str | None = None,
        requested_session_id: str | None = None,
    ) -> SpaceListResponse:
        """列举当前 `(bot_id, session_id)` 作用域下的全部活跃租约与托管服务。"""
        wt_id, _wt_root, _bot_name = await self._assert_caller_scope(
            caller,
            requested_bot_id=requested_bot_id,
            requested_session_id=requested_session_id,
        )
        leases = await self._leases.list_leases(bot_id=caller.bot_id, session_id=caller.session_id)
        return SpaceListResponse(
            bot_id=caller.bot_id,
            session_id=caller.session_id,
            worktree_id=wt_id,
            leases=tuple(leases),
        )

    async def cleanup(
        self,
        caller: WorkbenchCallerScope,
        req: SpaceCleanupRequest,
    ) -> SpaceCleanupResponse:
        """按租约或当前归属范围精准回收 PGID 进程组，跨 Bot/跨会话越权一律返回 403。"""
        await self._assert_caller_scope(
            caller,
            requested_bot_id=req.bot_id,
            requested_session_id=req.session_id,
        )
        if req.lease_id:
            report = await self._leases.reclaim_lease(
                req.lease_id,
                caller_bot_id=caller.bot_id,
                caller_session_id=caller.session_id,
                reason="cli_cleanup_lease",
                emit_receipt=True,
            )
        elif req.all_owned:
            report = await self._leases.reclaim_all_owned(
                bot_id=caller.bot_id,
                session_id=caller.session_id,
                reason="cli_cleanup_all_owned",
            )
        else:
            raise WorkbenchError("Specify --lease <lease_id> or --all-owned.", http_status=422)
        return SpaceCleanupResponse(report=report)


__all__ = [
    "CommandAckDeliveryState",
    "SpaceBrowserOpenRequest",
    "SpaceBrowserOpenResponse",
    "SpaceCleanupRequest",
    "SpaceCleanupResponse",
    "SpaceFileMode",
    "SpaceFileOpenRequest",
    "SpaceFileOpenResponse",
    "SpaceListResponse",
    "SpaceSplitTarget",
    "SpaceStageRequest",
    "SpaceStageResponse",
    "SpaceTerminalRunRequest",
    "SpaceTerminalRunResponse",
    "WorkbenchAckRecord",
    "WorkbenchAckStatus",
    "WorkbenchCallerScope",
    "WorkbenchStageService",
]
