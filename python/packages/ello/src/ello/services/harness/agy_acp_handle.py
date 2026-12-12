# pyright: strict
"""Antigravity 双轨运行句柄：`agy acp` 共享进程多路复用主轨与 `agy --print` 自动降级备轨。"""

from __future__ import annotations

import asyncio
import contextlib
from collections.abc import Mapping, Sequence
from dataclasses import replace
from pathlib import Path
from typing import TYPE_CHECKING, Any, cast

from pydantic import JsonValue

from ello.core.errors import DomainError, TosViolationError
from ello.core.logging import log
from ello.services.realtime import SessionEventType

from ._tracing_bridge import HarnessSpanBridge, to_bridge_run_status
from .agy_acp_pool import AgyAcpSessionLease, AgyAcpSharedServer
from .agy_acp_rpc import (
    ACP_OPTION_TIMEOUT_SECONDS,
    ACP_STOP_GRACE_SECONDS,
    AgyAcpEventRouter,
    AgyAcpHandshakeError,
    AgyAcpRpcError,
)
from .base import (
    HarnessAuthRequiredError,
    HarnessEvent,
    HarnessProcessError,
    HarnessRunHandle,
    HarnessRunRequest,
    HarnessRunResult,
    PermissionMode,
    RunInput,
    RunLifecycleState,
    RunTerminalStatus,
    redact_harness_event,
    render_run_inputs,
    resolve_w3c_trace_context,
)
from .changed_files import ChangedFilesTracker
from .multimodal import build_agy_acp_prompt_blocks
from .run_auth import (
    ELLO_AGY_SESSIONS_DIR_ENV,
    RunAuthPayload,
    is_safe_auth_file_id,
    resolve_run_auth_dir,
    unlink_run_auth_file,
    write_atomic_run_auth_file,
)
from .subprocess_base import SubprocessHarness
from .subprocess_exec import SubprocessStreamState

if TYPE_CHECKING:
    from .agy import AgyHarness


def _map_permission_to_acp_mode(mode: PermissionMode, *, terminal_enabled: bool = True) -> str:
    if mode == "ask":
        return "default"
    if mode == "accept_edits" or not terminal_enabled:
        return "accept-edits"
    return "auto"


def _find_config_option(
    config_options: Sequence[Mapping[str, Any]],
    *,
    category: str,
) -> Mapping[str, Any] | None:
    for item in config_options:
        if str(item.get("category") or item.get("id") or "") == category:
            return item
    return None


def _is_option_value_allowed(option: Mapping[str, Any], desired: str) -> bool:
    raw_opts = option.get("options")
    if not isinstance(raw_opts, Sequence):
        return True
    allowed: set[str] = set()
    for entry in cast(Sequence[object], raw_opts):
        if isinstance(entry, Mapping):
            val = str(cast(Mapping[str, Any], entry).get("value") or "").strip()
            if val:
                allowed.add(val)
    return not allowed or desired in allowed


def _compose_acp_user_prompt(request: HarnessRunRequest) -> str:
    parts: list[str] = []
    if request.handoff_pack is not None and request.handoff_pack.summary_markdown:
        parts.append(request.handoff_pack.summary_markdown)
    user_text = render_run_inputs(request.inputs)
    if user_text:
        parts.append(user_text)
    return "\n\n".join(parts)


class AgyDualTrackHandle:
    """Antigravity 双轨运行句柄：优先复用 `agy acp` 共享进程，握手失败自动降级 `--print` 轨。"""

    def __init__(self, harness: AgyHarness, request: HarnessRunRequest) -> None:
        self._harness = harness
        self._request = request
        self._state: RunLifecycleState = "pending"
        self._cancelled = False
        self._auth_file_path: Path | None = None
        self._poisoned_session = False
        self._supports_image_prompt = True
        self._lease: AgyAcpSessionLease | None = None
        self._fallback_handle: HarnessRunHandle | None = None
        self._active_prompt_task: asyncio.Task[dict[str, Any]] | None = None
        self._steer_tasks: set[asyncio.Task[dict[str, Any]]] = set()
        exclude_roots = tuple(
            root
            for root in (
                request.chat_scratch_dir,
                request.ello_home / "chat-scratch" if request.ello_home is not None else None,
            )
            if root is not None
        )
        self._stream_state = SubprocessStreamState(
            harness_ref=request.harness_ref,
            changed_files=ChangedFilesTracker(exclude_roots=exclude_roots),
        )
        self._run_redactor = harness.redactor_for_request(request)
        self._span_bridge = HarnessSpanBridge(
            harness="agy",
            run_id=request.run_id,
            session_id=request.session_id,
            bot_id=request.bot_id,
            model=request.model,
            swarm_id=request.swarm_id,
            dispatch_id=request.dispatch_id,
            worktree_id=request.worktree_id,
            input_text=render_run_inputs(request.inputs) or None,
            parent_context=resolve_w3c_trace_context(request),
            borrowed_run_span=request.run_span,
            tracing=harness.tracing,
        )
        self._router = AgyAcpEventRouter(
            request=request,
            stream_state=self._stream_state,
            run_redactor=self._run_redactor,
            span_bridge=self._span_bridge,
            emit=self._emit,
            respond=self._respond_server_request,
            default_context_window=harness.default_context_window,
        )
        self._driver: asyncio.Task[HarnessRunResult] = asyncio.create_task(self._drive())

    @property
    def run_id(self) -> str:
        return self._request.run_id

    @property
    def state(self) -> RunLifecycleState:
        if self._fallback_handle is not None:
            return self._fallback_handle.state
        return self._state

    def _emit(self, event: HarnessEvent) -> None:
        sink = self._request.event_sink
        if sink is not None:
            sink.emit(redact_harness_event(event, self._run_redactor))

    def _transition(self, target: RunLifecycleState, *, reason: str | None = None) -> None:
        if self._state == target:
            return
        self._state = target
        payload: dict[str, JsonValue] = {"state": target}
        if reason is not None:
            payload["reason"] = reason
        self._emit(
            HarnessEvent(
                event=SessionEventType.RUN_STATE,
                session_id=self._request.session_id,
                harness="agy",
                run_id=self._request.run_id,
                payload=payload,
            )
        )

    async def _respond_server_request(
        self,
        rpc_id: Any,
        result: Mapping[str, Any] | None,
        error: Mapping[str, Any] | None,
    ) -> bool:
        lease = self._lease
        if lease is None:
            return False
        return await lease.client.respond(rpc_id, result=result, error=error)

    async def _handle_server_request(self, rpc_id: Any, method: str, params: Mapping[str, Any]) -> None:
        if method == "session/request_permission":
            await self._router.handle_permission_request(rpc_id, params)
            return
        await self._respond_server_request(
            rpc_id,
            None,
            {"code": -32601, "message": f"Unsupported ACP server request: {method}"},
        )

    async def steer(self, item: RunInput) -> bool:
        """原生并发 Live Steer：在活跃 `session/prompt` 未结束时直接发送并发 `session/prompt`。"""
        if self._fallback_handle is not None:
            return await self._fallback_handle.steer(item)
        lease = self._lease
        if self._state != "streaming" or self._cancelled or lease is None:
            return False
        prompt_blocks = await asyncio.to_thread(
            build_agy_acp_prompt_blocks,
            (item,),
            supports_image=self._supports_image_prompt,
            session_id=self._request.session_id,
            ello_home=self._request.ello_home,
        )
        if not prompt_blocks:
            return False
        task = asyncio.create_task(
            lease.client.request(
                "session/prompt",
                {
                    "sessionId": lease.session_id,
                    "prompt": prompt_blocks,
                },
                fallback_model=self._request.fallback_model,
            ),
            name=f"agy-acp-steer-{self._request.run_id}",
        )
        self._steer_tasks.add(task)
        task.add_done_callback(self._on_steer_done)
        return True

    def _on_steer_done(self, task: asyncio.Task[dict[str, Any]]) -> None:
        self._steer_tasks.discard(task)
        if not task.cancelled():
            exc = task.exception()
            if exc is not None:
                log.warning("harness.agy.acp_steer_error", run_id=self._request.run_id, error=str(exc))

    async def cancel(self) -> None:
        """撤回挂起审批、发 `session/cancel` 通知并给 4s 宽限期收尾，零阻塞死锁。"""
        if self._cancelled and self._driver.done():
            return
        self._cancelled = True
        self._transition("closing", reason="cancelled")
        self._router.cancel_pending_approvals()

        if self._fallback_handle is not None:
            await self._fallback_handle.cancel()
        elif self._lease is not None:
            with contextlib.suppress(OSError, RuntimeError):
                await self._lease.client.notify("session/cancel", {"sessionId": self._lease.session_id})
            prompt_task = self._active_prompt_task
            if prompt_task is not None and not prompt_task.done():
                with contextlib.suppress(TimeoutError, asyncio.CancelledError, Exception):
                    await asyncio.wait_for(asyncio.shield(prompt_task), timeout=ACP_STOP_GRACE_SECONDS)
                if not prompt_task.done():
                    prompt_task.cancel()

        for steer_task in list(self._steer_tasks):
            if not steer_task.done():
                steer_task.cancel()

        if not self._driver.done():
            self._driver.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await self._driver

    async def wait(self) -> HarnessRunResult:
        return await self._driver

    async def _open_or_resume_lease(self, server: AgyAcpSharedServer) -> AgyAcpSessionLease:
        extra_dirs = [str(root) for root in self._request.boundary.roots if root != self._request.boundary.cwd]
        system_prompt = self._request.agent_spec.prompt.strip() or None
        if self._request.harness_ref:
            try:
                return await server.resume_session(
                    session_id=self._request.harness_ref,
                    cwd=self._request.boundary.cwd,
                )
            except AgyAcpRpcError as exc:
                if not exc.is_poisoned_session:
                    raise
                log.warning(
                    "harness.agy.poisoned_session_replaced",
                    session_id=self._request.session_id,
                    old_ref=self._request.harness_ref,
                    reason=str(exc),
                )
                self._poisoned_session = False
        return await server.open_new_session(
            cwd=self._request.boundary.cwd,
            system_prompt=system_prompt,
            additional_directories=extra_dirs,
        )

    async def _apply_session_config(self, lease: AgyAcpSessionLease) -> None:
        raw_opts = lease.open_result.get("configOptions")
        config_options: list[Mapping[str, Any]] = (
            [cast(Mapping[str, Any], item) for item in cast(Sequence[object], raw_opts) if isinstance(item, Mapping)]
            if isinstance(raw_opts, Sequence)
            else []
        )

        desired_pairs: list[tuple[str, str | None]] = [
            ("model", self._request.model),
            ("thought_level", self._request.effort),
            (
                "mode",
                _map_permission_to_acp_mode(
                    self._request.permission_mode,
                    terminal_enabled=self._request.tools_policy.terminal,
                ),
            ),
        ]
        for category, desired in desired_pairs:
            if not desired:
                continue
            option = _find_config_option(config_options, category=category)
            if option is not None:
                current = str(option.get("currentValue") or "")
                if current == desired:
                    continue
                if not _is_option_value_allowed(option, desired):
                    log.debug(
                        "harness.agy.acp_config_option_skipped_unsupported",
                        category=category,
                        desired=desired,
                    )
                    continue
                option_id = str(option.get("id") or category)
                await lease.client.request(
                    "session/set_config_option",
                    {"sessionId": lease.session_id, "configId": option_id, "value": desired},
                    timeout=ACP_OPTION_TIMEOUT_SECONDS,
                    fallback_model=self._request.fallback_model,
                )
            elif category == "model":
                with contextlib.suppress(AgyAcpRpcError):
                    await lease.client.request(
                        "session/set_model",
                        {"sessionId": lease.session_id, "modelId": desired},
                        timeout=ACP_OPTION_TIMEOUT_SECONDS,
                        fallback_model=self._request.fallback_model,
                    )

    async def _cancel_steer_tasks(self) -> None:
        for steer_task in list(self._steer_tasks):
            if not steer_task.done():
                steer_task.cancel()
        if self._steer_tasks:
            await asyncio.gather(*list(self._steer_tasks), return_exceptions=True)

    async def _release_lease_shielded(self, lease: AgyAcpSessionLease | None) -> None:
        self._lease = None
        if lease is not None:
            with contextlib.suppress(asyncio.CancelledError):
                await asyncio.shield(lease.release(close_remote=True))

    async def _write_session_auth_file(self, env: Mapping[str, str], provider_session_id: str) -> Path | None:
        """为当前 ACP 会话原子写入桥接凭据文件，并在写入前预登记路径以防取消残留。"""
        if not self._request.bridge_url or not self._request.run_token:
            return None
        if not is_safe_auth_file_id(provider_session_id):
            return None
        raw_dir = env.get(ELLO_AGY_SESSIONS_DIR_ENV, "").strip()
        target_dir = (
            Path(raw_dir) if raw_dir else resolve_run_auth_dir(self._request.ello_home, sub_dir="agy-sessions", env=env)
        )
        trace_ctx = self._span_bridge.trace_context
        payload = RunAuthPayload(
            bridge_url=self._request.bridge_url,
            run_token=self._request.run_token,
            run_id=self._request.run_id,
            session_id=self._request.session_id,
            bot_id=self._request.bot_id,
            dispatch_id=self._request.dispatch_id,
            traceparent=trace_ctx.traceparent if trace_ctx is not None else None,
            tracestate=trace_ctx.tracestate if trace_ctx is not None else None,
        )
        # 预登记目标凭据路径，避免写盘期间收到 CancelledError 时跳过清理
        self._auth_file_path = target_dir / f"{provider_session_id}.json"
        written = await asyncio.to_thread(write_atomic_run_auth_file, target_dir, provider_session_id, payload)
        self._auth_file_path = written
        return written

    async def _run_acp_primary(self) -> HarnessRunResult:
        env = self._harness.build_env(self._request, active_trace=self._span_bridge.trace_context)
        executable = self._harness.resolve_binary(env)
        lease: AgyAcpSessionLease | None = None
        try:
            server = await self._harness.acp_pool.acquire_server(
                executable=executable,
                env=env,
                isolated_gemini_dir=self._harness.isolated_gemini_dir,
            )
            self._supports_image_prompt = server.initialize_info.supports_image_prompt
            lease = await self._open_or_resume_lease(server)
            self._lease = lease
            self._stream_state.harness_ref = lease.session_id
            await self._write_session_auth_file(env, lease.session_id)
            lease.bind_handlers(
                on_notification=self._router.handle_notification,
                on_server_request=self._handle_server_request,
            )
            await self._apply_session_config(lease)
            prompt_summary = _compose_acp_user_prompt(self._request)
            handoff_md = (
                self._request.handoff_pack.summary_markdown
                if self._request.handoff_pack is not None and self._request.handoff_pack.summary_markdown
                else None
            )
            prompt_blocks = await asyncio.to_thread(
                build_agy_acp_prompt_blocks,
                self._request.inputs,
                handoff_markdown=handoff_md,
                supports_image=self._supports_image_prompt,
                session_id=self._request.session_id,
                ello_home=self._request.ello_home,
            )
            self._span_bridge.start_turn_llm(model=self._request.model, input_payload=prompt_summary)
            self._transition("streaming")
            self._active_prompt_task = asyncio.create_task(
                lease.client.request(
                    "session/prompt",
                    {
                        "sessionId": lease.session_id,
                        "prompt": prompt_blocks,
                    },
                    fallback_model=self._request.fallback_model,
                ),
                name=f"agy-acp-prompt-{self._request.run_id}",
            )
            await self._active_prompt_task
            if self._steer_tasks:
                await asyncio.gather(*list(self._steer_tasks), return_exceptions=True)
            self._stream_state.turn_completed = True
        except AgyAcpRpcError as exc:
            if exc.is_poisoned_session:
                self._poisoned_session = True
            self._router.emit_error_event(exc)
            raise
        except HarnessAuthRequiredError as exc:
            self._harness.on_auth_required()
            self._router.emit_error_event(exc)
            raise
        except TosViolationError as exc:
            await self._harness.on_run_error(exc, self._request, self._stream_state)
            self._router.emit_error_event(exc)
            raise
        finally:
            auth_file = self._auth_file_path
            self._auth_file_path = None
            unlink_run_auth_file(auth_file)
            self._router.cancel_pending_approvals()
            await self._cancel_steer_tasks()
            await self._release_lease_shielded(lease)

        if self._router.poisoned_detected:
            self._poisoned_session = True
        return self._build_acp_result(status="cancelled" if self._cancelled else "completed")

    async def _run_print_fallback(self) -> HarnessRunResult:
        if not self._request.tools_policy.terminal:
            err = HarnessProcessError(
                "Antigravity ACP unavailable; --print fallback is disabled when terminal tool is turned off.",
                harness="agy",
            )
            self._router.emit_error_event(err)
            raise err
        fallback_req = (
            replace(self._request, run_span=self._span_bridge.run_span)
            if self._span_bridge.run_span is not None and self._request.run_span is None
            else self._request
        )
        handle = await SubprocessHarness.start(self._harness, fallback_req)
        self._fallback_handle = handle
        if self._cancelled:
            await handle.cancel()
        return await handle.wait()

    async def _attempt_primary_track(self, timeout: float | None) -> HarnessRunResult | None:
        async with self._harness.concurrency_gate.acquire():
            if self._cancelled:
                return self._build_acp_result(status="cancelled")
            self._transition("starting")
            try:
                if timeout is not None and timeout > 0:
                    async with asyncio.timeout(timeout):
                        return await self._run_acp_primary()
                return await self._run_acp_primary()
            except (AgyAcpHandshakeError, OSError) as exc:
                if self._cancelled:
                    return self._build_acp_result(status="cancelled")
                log.warning("harness.agy.acp_fallback_to_print", reason=str(exc))
                return None

    async def _drive(self) -> HarnessRunResult:
        timeout = (
            self._request.timeout_seconds
            if self._request.timeout_seconds is not None
            else self._harness.default_timeout_seconds
        )
        try:
            if self._cancelled:
                self._transition("closing", reason="cancelled")
                self._span_bridge.finish_run(status="cancelled")
                return self._build_acp_result(status="cancelled")
            primary = await self._attempt_primary_track(timeout)
            result = primary if primary is not None else await self._run_print_fallback()
            self._span_bridge.finish_run(
                status=to_bridge_run_status(result.status),
                output=result.output or None,
                error_type=result.error_code,
                error_message=result.error_message,
            )
            self._transition("closing", reason=result.status)
        except TimeoutError:
            return await self._handle_timeout()
        except asyncio.CancelledError:
            self._cancelled = True
            self._transition("closing", reason="cancelled")
            await self._cleanup_tracks()
            self._span_bridge.finish_run(status="cancelled")
            return self._build_acp_result(status="cancelled")
        except BaseException as exc:
            err_code = exc.public_code if isinstance(exc, DomainError) else type(exc).__name__
            self._span_bridge.finish_run(status="failed", error_type=err_code, error_message=str(exc))
            raise
        finally:
            await self._cleanup_tracks()
            self._span_bridge.finish_run(status="cancelled")
            if self._state != "closing":
                self._transition("closing")
        return result

    async def _cleanup_tracks(self) -> None:
        self._router.cancel_pending_approvals()
        for steer_task in list(self._steer_tasks):
            if not steer_task.done():
                steer_task.cancel()
        if self._steer_tasks:
            await asyncio.gather(*list(self._steer_tasks), return_exceptions=True)
        if self._fallback_handle is not None and self._fallback_handle.state != "closing":
            await self._fallback_handle.cancel()
        if self._lease is not None:
            lease = self._lease
            self._lease = None
            with contextlib.suppress(asyncio.CancelledError):
                await asyncio.shield(lease.release(close_remote=True))

    async def _handle_timeout(self) -> HarnessRunResult:
        self._transition("closing", reason="timeout")
        if self._lease is not None:
            with contextlib.suppress(OSError, RuntimeError):
                await self._lease.client.notify("session/cancel", {"sessionId": self._lease.session_id})
        await self._cleanup_tracks()
        self._span_bridge.finish_run(status="failed", error_type="RUN_TIMEOUT", error_message="AGY ACP run timed out")
        self._emit(
            HarnessEvent(
                event=SessionEventType.ERROR,
                session_id=self._request.session_id,
                harness="agy",
                run_id=self._request.run_id,
                payload={"code": "RUN_TIMEOUT", "harness_id": "agy", "message": "AGY ACP run timed out"},
            )
        )
        return self._build_acp_result(
            status="timeout",
            error_code="RUN_TIMEOUT",
            error_message="AGY ACP run timed out",
        )

    def _build_acp_result(
        self,
        *,
        status: RunTerminalStatus,
        error_code: str | None = None,
        error_message: str | None = None,
    ) -> HarnessRunResult:
        ref = None if self._poisoned_session else self._stream_state.harness_ref
        return HarnessRunResult(
            run_id=self._request.run_id,
            session_id=self._request.session_id,
            harness="agy",
            status=status,
            output=self._run_redactor.redact_text(self._stream_state.output_text()),
            thinking=self._run_redactor.redact_text(self._stream_state.thinking_text()),
            harness_ref=ref,
            cli_resume_command=self._harness.cli_resume_command(ref),
            usage=self._stream_state.usage_snapshot(),
            context=self._stream_state.context,
            error_code=error_code,
            error_message=error_message,
            transport_mode="acp",
            changed_files=self._stream_state.changed_files_snapshot(),
        )


__all__ = ["AgyDualTrackHandle"]
