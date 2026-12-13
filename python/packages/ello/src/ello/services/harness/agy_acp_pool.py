# pyright: strict
"""Antigravity `agy acp` 共享进程多路复用池、按 `sessionId` 路由与 60s 空闲自动回收。"""

from __future__ import annotations

import asyncio
import hashlib
import json
from asyncio.subprocess import PIPE
from collections import deque
from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Final

from ello.core.logging import log
from ello_agent.environment import process_group_spawn_kwargs, resolve_argv_executable

from .agy_acp_rpc import (
    ACP_MAX_LINE_BYTES,
    ACP_SESSION_CLOSE_TIMEOUT_SECONDS,
    AgyAcpClient,
    AgyAcpHandshakeError,
    AgyInitializeInfo,
)
from .agy_guard import assert_not_toolless_proxy_argv, sanitize_agy_acp_env
from .models import RUN_SCOPED_ENV_NAMES, TRACE_ENV_NAMES
from .run_auth import ELLO_AGY_SESSIONS_DIR_ENV
from .security import prepend_ello_bin_to_path

DEFAULT_SHARED_SERVER_IDLE_SECONDS: Final[float] = 60.0
_MAX_EARLY_NOTIFICATIONS_PER_SESSION: Final[int] = 256
_MAX_BUFFERED_SESSIONS: Final[int] = 64
_SHARED_SERVER_STRIP_RUN_ENV: frozenset[str] = (
    (RUN_SCOPED_ENV_NAMES - frozenset({"ELLO_BRIDGE_URL"}))
    | TRACE_ENV_NAMES
    | frozenset({"ELLO_SWARM_ID", "ELLO_CHAT_SCRATCH_DIR"})
)

type SessionNotificationHandler = Callable[[str, Mapping[str, Any]], None]
type SessionRequestHandler = Callable[[Any, str, Mapping[str, Any]], Awaitable[None]]


@dataclass(frozen=True, slots=True)
class AgyAcpPoolKey:
    """共享进程池复用键：同一二进制、环境指纹、目录与登录版本共享常驻 `agy acp` 进程。"""

    binary_path: str
    binary_mtime_ns: int
    env_hash: str
    home_dir: str
    login_revision: int


@dataclass(slots=True)
class _SessionRoute:
    on_notification: SessionNotificationHandler
    on_server_request: SessionRequestHandler


def _compute_binary_mtime_ns(binary_path: str) -> int:
    try:
        return Path(binary_path).stat().st_mtime_ns
    except OSError:
        return 0


def _compute_env_hash(env: Mapping[str, str]) -> str:
    relevant = {
        k: v
        for k, v in sorted(env.items())
        if k
        in {
            "PATH",
            "HOME",
            "GEMINI_API_KEY",
            "AGY_ADC_AUTH",
            "AGY_CLI_DISABLE_AUTO_UPDATE",
            "ELLO_BRIDGE_URL",
            ELLO_AGY_SESSIONS_DIR_ENV,
        }
        or k.startswith(("AGY_", "GOOGLE_"))
    }
    raw = json.dumps(relevant, sort_keys=True, ensure_ascii=False).encode("utf-8")
    return hashlib.sha256(raw).hexdigest()[:16]


def build_shared_server_argv(
    executable: str,
    *,
    isolated_gemini_dir: Path | None = None,
) -> list[str]:
    """构造共享进程 `agy acp` 启动参数，严禁进程级 `--dangerously-skip-permissions` 与 `--mode`。"""
    argv = [executable, "acp"]
    if isolated_gemini_dir is not None:
        argv.extend(["--gemini-dir", str(isolated_gemini_dir)])
    assert_not_toolless_proxy_argv(argv)
    return argv


class AgyAcpSessionLease:
    """单个会话在共享 `agy acp` 进程上的活跃租约（支持独立路由与归还时 `session/close`）。"""

    def __init__(
        self,
        *,
        server: AgyAcpSharedServer,
        session_id: str,
        open_result: dict[str, Any],
    ) -> None:
        self._server = server
        self._session_id = session_id
        self._open_result = open_result
        self._released = False

    @property
    def server(self) -> AgyAcpSharedServer:
        return self._server

    @property
    def client(self) -> AgyAcpClient:
        return self._server.client

    @property
    def session_id(self) -> str:
        return self._session_id

    @property
    def open_result(self) -> dict[str, Any]:
        return self._open_result

    def bind_handlers(
        self,
        *,
        on_notification: SessionNotificationHandler,
        on_server_request: SessionRequestHandler,
    ) -> None:
        """绑定本会话的通知与服务端请求回调，并立即回放 `session/new` 竞态期缓冲的早期通知。"""
        self._server.register_route(self._session_id, on_notification, on_server_request)

    async def release(self, *, close_remote: bool = True) -> None:
        """幂等归还租约；默认发送 `session/close`（5s 超时）并通知进程池更新空闲计时器。"""
        if self._released:
            return
        self._released = True
        await self._server.release_session(self._session_id, close_remote=close_remote)


class AgyAcpSharedServer:
    """单进程常驻 `agy acp` 复用实例，按 `params.sessionId` 路由事件并管理空闲回收。"""

    def __init__(
        self,
        *,
        key: AgyAcpPoolKey,
        client: AgyAcpClient,
        init_info: AgyInitializeInfo,
        idle_timeout_seconds: float,
        on_idle_evict: Callable[[AgyAcpPoolKey, AgyAcpSharedServer], Awaitable[None]],
    ) -> None:
        self._key = key
        self._client = client
        self._init_info = init_info
        self._idle_timeout_seconds = idle_timeout_seconds
        self._on_idle_evict = on_idle_evict
        self._routes: dict[str, _SessionRoute] = {}
        self._early_buffer: dict[str, deque[tuple[str, Mapping[str, Any]]]] = {}
        self._active_sessions: set[str] = set()
        self._idle_task: asyncio.Task[None] | None = None
        self._closed = False
        self._client.set_handlers(
            on_notification=self._route_notification,
            on_server_request=self._route_server_request,
        )

    @property
    def key(self) -> AgyAcpPoolKey:
        return self._key

    @property
    def client(self) -> AgyAcpClient:
        return self._client

    @property
    def initialize_info(self) -> AgyInitializeInfo:
        return self._init_info

    @property
    def is_alive(self) -> bool:
        return not self._closed and self._client.is_alive

    @property
    def active_lease_count(self) -> int:
        return len(self._active_sessions)

    def cancel_idle_evict(self) -> None:
        """在共享进程池即将复用本进程前立刻取消空闲回收定时器，消除并发竞态。"""
        self._cancel_idle_timer()

    def _cancel_idle_timer(self) -> None:
        if self._idle_task is not None and not self._idle_task.done():
            self._idle_task.cancel()
        self._idle_task = None

    def _schedule_idle_timer(self) -> None:
        if self._closed or self._active_sessions or self._idle_timeout_seconds <= 0:
            return
        self._cancel_idle_timer()
        self._idle_task = asyncio.create_task(self._idle_evict_after_delay(), name="agy-acp-idle-evict")

    async def _idle_evict_after_delay(self) -> None:
        try:
            await asyncio.sleep(self._idle_timeout_seconds)
        except asyncio.CancelledError:
            return
        if self._active_sessions or self._closed:
            return
        log.info("harness.agy.shared_server_idle_evict", pid=self._client.pid, idle_s=self._idle_timeout_seconds)
        await self._on_idle_evict(self._key, self)

    def _extract_session_id(self, params: Mapping[str, Any]) -> str | None:
        sid = params.get("sessionId") or params.get("session_id")
        if isinstance(sid, str) and sid.strip():
            return sid.strip()
        return None

    def _route_notification(self, method: str, params: Mapping[str, Any]) -> None:
        sid = self._extract_session_id(params)
        if sid is None:
            return
        route = self._routes.get(sid)
        if route is not None:
            route.on_notification(method, params)
            return
        # session/new 竞态期缓冲早期通知（有界容量防泄漏）
        if sid not in self._early_buffer and len(self._early_buffer) >= _MAX_BUFFERED_SESSIONS:
            oldest_key = next(iter(self._early_buffer))
            self._early_buffer.pop(oldest_key, None)
        buf = self._early_buffer.setdefault(sid, deque(maxlen=_MAX_EARLY_NOTIFICATIONS_PER_SESSION))
        buf.append((method, params))

    async def _route_server_request(self, rpc_id: Any, method: str, params: Mapping[str, Any]) -> None:
        sid = self._extract_session_id(params)
        route = self._routes.get(sid) if sid is not None else None
        if route is not None:
            await route.on_server_request(rpc_id, method, params)
            return
        await self._client.respond(
            rpc_id,
            error={"code": -32602, "message": f"No active route for sessionId={sid!r}"},
        )

    def register_route(
        self,
        session_id: str,
        on_notification: SessionNotificationHandler,
        on_server_request: SessionRequestHandler,
    ) -> None:
        """注册会话路由并立即回放竞态期缓冲的早期通知。"""
        self._routes[session_id] = _SessionRoute(
            on_notification=on_notification,
            on_server_request=on_server_request,
        )
        buffered = self._early_buffer.pop(session_id, None)
        if buffered:
            for method, params in buffered:
                on_notification(method, params)

    async def open_new_session(
        self,
        *,
        cwd: Path,
        system_prompt: str | None = None,
        mcp_servers: Sequence[Mapping[str, Any]] = (),
        additional_directories: Sequence[str] = (),
        timeout: float = 30.0,
    ) -> AgyAcpSessionLease:
        """在共享进程上创建新会话（`session/new`），通过 `_meta.antigravity.systemPrompt.append` 注入上下文。"""
        self._cancel_idle_timer()
        params: dict[str, Any] = {
            "cwd": str(cwd),
            "mcpServers": [dict(srv) for srv in mcp_servers],
        }
        if additional_directories:
            params["additionalDirectories"] = list(additional_directories)
        if system_prompt and system_prompt.strip():
            params["_meta"] = {"antigravity": {"systemPrompt": {"append": system_prompt.strip()}}}
        try:
            result = await self._client.request("session/new", params, timeout=timeout)
        except BaseException:
            if not self._active_sessions:
                self._schedule_idle_timer()
            raise
        sid = str(result.get("sessionId") or "").strip()
        if not sid:
            if not self._active_sessions:
                self._schedule_idle_timer()
            raise AgyAcpHandshakeError("agy acp session/new returned empty sessionId")
        self._active_sessions.add(sid)
        return AgyAcpSessionLease(server=self, session_id=sid, open_result=result)

    async def resume_session(
        self,
        *,
        session_id: str,
        cwd: Path,
        mcp_servers: Sequence[Mapping[str, Any]] = (),
        timeout: float = 30.0,
    ) -> AgyAcpSessionLease:
        """在共享进程上恢复既有会话：优先 `session/resume`，不支持时降级 `session/load`。"""
        self._cancel_idle_timer()
        params: dict[str, Any] = {
            "sessionId": session_id,
            "cwd": str(cwd),
            "mcpServers": [dict(srv) for srv in mcp_servers],
        }
        method = "session/resume" if self._init_info.supports_resume else "session/load"
        try:
            result = await self._client.request(method, params, timeout=timeout)
        except BaseException:
            if not self._active_sessions:
                self._schedule_idle_timer()
            raise
        resolved_sid = str(result.get("sessionId") or session_id).strip()
        self._active_sessions.add(resolved_sid)
        return AgyAcpSessionLease(server=self, session_id=resolved_sid, open_result=result)

    async def release_session(self, session_id: str, *, close_remote: bool = True) -> None:
        """注销会话路由、可选发送 `session/close`（5s 超时）并视活跃租约数触发空闲回收计时器。"""
        self._routes.pop(session_id, None)
        self._early_buffer.pop(session_id, None)
        self._active_sessions.discard(session_id)
        if close_remote and self.is_alive:
            try:
                await self._client.request(
                    "session/close",
                    {"sessionId": session_id},
                    timeout=ACP_SESSION_CLOSE_TIMEOUT_SECONDS,
                )
            except (TimeoutError, OSError, Exception) as exc:  # noqa: BLE001
                log.debug("harness.agy.session_close_ignored", session_id=session_id, error=str(exc))
        self._schedule_idle_timer()

    async def aclose(self) -> None:
        """幂等关闭共享进程并取消空闲定时器。"""
        if self._closed:
            return
        self._closed = True
        self._cancel_idle_timer()
        self._routes.clear()
        self._early_buffer.clear()
        self._active_sessions.clear()
        await self._client.aclose()


class AgyAcpSharedServerPool:
    """进程内 `agy acp` 共享进程池：按环境指纹复用、支持登录态切换淘汰与停机优雅清理。"""

    def __init__(
        self,
        *,
        handshake_timeout_seconds: float = 10.0,
        idle_timeout_seconds: float = DEFAULT_SHARED_SERVER_IDLE_SECONDS,
        stop_grace_seconds: float = 4.0,
    ) -> None:
        self._handshake_timeout_seconds = handshake_timeout_seconds
        self._idle_timeout_seconds = idle_timeout_seconds
        self._stop_grace_seconds = stop_grace_seconds
        self._servers: dict[AgyAcpPoolKey, AgyAcpSharedServer] = {}
        self._lock = asyncio.Lock()
        self._login_revision = 0
        self._closed = False

    @property
    def login_revision(self) -> int:
        return self._login_revision

    @property
    def active_server_count(self) -> int:
        return sum(1 for srv in self._servers.values() if srv.is_alive)

    def _build_key(
        self,
        *,
        executable: str,
        env: Mapping[str, str],
        home_dir: Path,
    ) -> AgyAcpPoolKey:
        return AgyAcpPoolKey(
            binary_path=executable,
            binary_mtime_ns=_compute_binary_mtime_ns(executable),
            env_hash=_compute_env_hash(env),
            home_dir=str(home_dir),
            login_revision=self._login_revision,
        )

    async def acquire_server(
        self,
        *,
        executable: str,
        env: Mapping[str, str],
        isolated_gemini_dir: Path | None = None,
    ) -> AgyAcpSharedServer:
        """获取或懒启动匹配的常驻 `agy acp` 共享进程，并完成 `initialize` 硬校验。"""
        cleaned_env = sanitize_agy_acp_env(env, isolated_auth=isolated_gemini_dir is not None)
        cleaned_env["PATH"] = prepend_ello_bin_to_path(cleaned_env.get("PATH"))
        for run_key in _SHARED_SERVER_STRIP_RUN_ENV:
            cleaned_env.pop(run_key, None)
        home_dir = isolated_gemini_dir if isolated_gemini_dir is not None else Path.home()
        key = self._build_key(executable=executable, env=cleaned_env, home_dir=home_dir)

        async with self._lock:
            existing = self._servers.get(key)
            if existing is not None and existing.is_alive:
                existing.cancel_idle_evict()
                return existing
            if existing is not None:
                self._servers.pop(key, None)
                await existing.aclose()

            argv = build_shared_server_argv(executable, isolated_gemini_dir=isolated_gemini_dir)
            launch_argv = resolve_argv_executable(argv, env=cleaned_env)
            cwd_str = str(home_dir if home_dir.is_dir() else Path.cwd())
            proc = await asyncio.create_subprocess_exec(
                *launch_argv,
                cwd=cwd_str,
                env=cleaned_env,
                stdin=PIPE,
                stdout=PIPE,
                stderr=PIPE,
                **process_group_spawn_kwargs(),
                limit=ACP_MAX_LINE_BYTES,
            )
            client = AgyAcpClient(proc, stop_grace_seconds=self._stop_grace_seconds)
            try:
                init_info = await client.initialize(timeout=self._handshake_timeout_seconds)
            except BaseException:
                await client.aclose()
                raise

            server = AgyAcpSharedServer(
                key=key,
                client=client,
                init_info=init_info,
                idle_timeout_seconds=self._idle_timeout_seconds,
                on_idle_evict=self._handle_idle_evict,
            )
            self._servers[key] = server
            log.info(
                "harness.agy.shared_server_started",
                pid=client.pid,
                server_version=init_info.server_version,
                login_revision=self._login_revision,
            )
            return server

    async def _handle_idle_evict(self, key: AgyAcpPoolKey, server: AgyAcpSharedServer) -> None:
        async with self._lock:
            current = self._servers.get(key)
            if current is server and server.active_lease_count == 0:
                self._servers.pop(key, None)
            else:
                return
        await server.aclose()

    async def evict_all(self, *, bump_login_revision: bool = False) -> int:
        """淘汰并关闭池内全部共享进程（例如登录态变化或认证失败后重置）。"""
        async with self._lock:
            if bump_login_revision:
                self._login_revision += 1
            to_close = list(self._servers.values())
            self._servers.clear()
        for server in to_close:
            await server.aclose()
        return len(to_close)

    async def aclose(self) -> None:
        """停机优雅清理所有常驻 `agy acp` 进程。"""
        if self._closed:
            return
        self._closed = True
        await self.evict_all(bump_login_revision=False)


__all__ = [
    "DEFAULT_SHARED_SERVER_IDLE_SECONDS",
    "AgyAcpPoolKey",
    "AgyAcpSessionLease",
    "AgyAcpSharedServer",
    "AgyAcpSharedServerPool",
    "build_shared_server_argv",
]
