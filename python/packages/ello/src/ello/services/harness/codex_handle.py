# pyright: strict
"""Codex 双轨运行句柄：`codex app-server` JSON-RPC 主轨与 `codex exec --json` 自动降级备轨。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
from asyncio.subprocess import PIPE
from collections.abc import Mapping
from dataclasses import replace
from pathlib import Path
from typing import TYPE_CHECKING, Any, cast

from pydantic import JsonValue

from ello.core.errors import DomainError
from ello.core.logging import log
from ello.services.realtime import SessionEventType
from ello_agent.environment import (
    WinJobObject,
    attach_process_to_job,
    process_group_spawn_kwargs,
    resolve_argv_executable,
    stop_process_group,
)

from ._tracing_bridge import HarnessSpanBridge, to_bridge_run_status
from .base import (
    HarnessEvent,
    HarnessProcessError,
    HarnessRunHandle,
    HarnessRunRequest,
    HarnessRunResult,
    RunInput,
    RunLifecycleState,
    RunTerminalStatus,
    redact_harness_event,
    render_run_inputs,
    resolve_w3c_trace_context,
)
from .changed_files import ChangedFilesTracker
from .codex_protocol import APPROVAL_METHODS, AppServerHandshakeError
from .codex_rpc import CodexAppServerEventRouter, handshake_and_start_codex_turn, read_json_line
from .multimodal import build_codex_user_inputs, stage_run_inputs_sync
from .run_auth import (
    ELLO_RUN_AUTH_FILE_ENV,
    RunAuthPayload,
    is_safe_auth_file_id,
    resolve_run_auth_dir,
    unlink_run_auth_file,
    write_atomic_run_auth_file,
)
from .subprocess_base import SubprocessHarness
from .subprocess_exec import (
    STDOUT_STREAM_LIMIT_BYTES,
    BoundedStderrBuffer,
    SubprocessStreamState,
    assert_no_prompt_cli_args,
)

if TYPE_CHECKING:
    from .codex import CodexHarness


class CodexDualTrackHandle:
    """Codex 双轨运行句柄：先尝试 `codex app-server` JSON-RPC，握手失败自动切换 `codex exec --json`。"""

    def __init__(
        self,
        harness: CodexHarness,
        request: HarnessRunRequest,
        *,
        prefer_app_server: bool = True,
    ) -> None:
        self._harness = harness
        self._request = request
        self._prefer_app_server = prefer_app_server
        self._auth_file_path: Path | None = None
        self._state: RunLifecycleState = "pending"
        self._cancelled = False
        self._proc: asyncio.subprocess.Process | None = None
        self._job: WinJobObject | None = None
        self._fallback_handle: HarnessRunHandle | None = None
        self._stdin_lock = asyncio.Lock()
        self._rpc_id = 0
        self._thread_id: str | None = request.harness_ref
        self._turn_id: str | None = None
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
        self._stderr_buf = BoundedStderrBuffer()
        self._run_redactor = harness.redactor_for_request(request)
        self._span_bridge = HarnessSpanBridge(
            harness="codex",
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
        self._router = CodexAppServerEventRouter(
            harness=harness,
            request=request,
            stream_state=self._stream_state,
            run_redactor=self._run_redactor,
            span_bridge=self._span_bridge,
            emit=self._emit,
            send_jsonrpc=self._send_jsonrpc,
        )
        self._stop_task: asyncio.Task[None] | None = None
        self._driver: asyncio.Task[HarnessRunResult] = asyncio.create_task(self._drive())

    @property
    def run_id(self) -> str:
        """当前运行 ID。"""
        return self._request.run_id

    @property
    def state(self) -> RunLifecycleState:
        """当前显式生命周期状态（`pending -> starting -> streaming -> closing`）。"""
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
                harness="codex",
                run_id=self._request.run_id,
                payload=payload,
            )
        )

    def _next_rpc_id(self) -> int:
        self._rpc_id += 1
        return self._rpc_id

    async def _send_jsonrpc(self, payload: Mapping[str, Any]) -> bool:
        proc = self._proc
        if proc is None or proc.stdin is None or proc.returncode is not None:
            return False
        raw = (json.dumps(payload, ensure_ascii=False) + "\n").encode("utf-8")
        async with self._stdin_lock:
            if proc.stdin.is_closing() or proc.returncode is not None:
                return False
            try:
                proc.stdin.write(raw)
                await proc.stdin.drain()
            except (BrokenPipeError, ConnectionResetError, OSError):
                return False
            return True

    async def steer(self, item: RunInput) -> bool:
        """主轨 `app-server` 运行中通过 JSON-RPC `turn/steer` 实时插话；降级轨返回 False。"""
        if self._fallback_handle is not None:
            return await self._fallback_handle.steer(item)
        if self._state != "streaming" or self._cancelled or self._proc is None:
            return False
        fallback_text = render_run_inputs((item,))
        input_blocks = await asyncio.to_thread(
            build_codex_user_inputs,
            (item,),
            fallback_prompt_text=fallback_text,
            session_id=self._request.session_id,
            ello_home=self._request.ello_home,
        )
        if not fallback_text and not input_blocks:
            return False
        return await self._send_jsonrpc(
            {
                "jsonrpc": "2.0",
                "id": self._next_rpc_id(),
                "method": "turn/steer",
                "params": {
                    "threadId": self._thread_id or self._request.session_id,
                    "expectedTurnId": self._turn_id or self._request.run_id,
                    "input": input_blocks,
                },
            }
        )

    async def _stop_proc(self) -> None:
        proc = self._proc
        if proc is None or proc.returncode is not None:
            return
        if self._stop_task is None:
            self._stop_task = asyncio.create_task(
                stop_process_group(proc.pid, self._harness.stop_grace_seconds, job_handle=self._job)
            )
        await asyncio.shield(self._stop_task)
        with contextlib.suppress(ProcessLookupError, OSError):
            await proc.wait()

    async def cancel(self) -> None:
        """任意状态立即取消运行并清理进程组，零阻塞死锁。"""
        if self._cancelled and self._driver.done():
            return
        self._cancelled = True
        self._transition("closing", reason="cancelled")
        if self._fallback_handle is not None:
            await self._fallback_handle.cancel()
        elif self._proc is not None and self._proc.returncode is None:
            await self._send_jsonrpc(
                {
                    "jsonrpc": "2.0",
                    "method": "turn/interrupt",
                    "params": {"threadId": self._thread_id or self._request.session_id},
                }
            )
            await self._stop_proc()
        if not self._driver.done():
            self._driver.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await self._driver

    async def wait(self) -> HarnessRunResult:
        """等待双轨运行到达终态。"""
        return await self._driver

    def _compose_prompt_text(self) -> str:
        return self._harness.compose_initial_prompt(self._request)

    async def _pump_app_server_stdout(self, stdout: asyncio.StreamReader) -> None:
        while (msg := await read_json_line(stdout)) is not None:
            if "method" in msg and "id" in msg and str(msg["method"]) in APPROVAL_METHODS:
                await self._router.handle_server_approval(msg)
                continue
            if "method" in msg:
                params_raw = msg.get("params")
                params: Mapping[str, Any] = (
                    cast(Mapping[str, Any], params_raw) if isinstance(params_raw, Mapping) else {}
                )
                if self._router.handle_notification(str(msg["method"]), params):
                    break
                continue
            self._capture_turn_id(msg)

    def _capture_turn_id(self, msg: Mapping[str, Any]) -> None:
        result_raw = msg.get("result")
        if not isinstance(result_raw, Mapping):
            return
        res_map = cast(Mapping[str, Any], result_raw)
        nested_turn = res_map.get("turn")
        nested_id = cast(Mapping[str, Any], nested_turn).get("id") if isinstance(nested_turn, Mapping) else None
        turn_id = res_map.get("turnId") or nested_id
        if isinstance(turn_id, str) and turn_id:
            self._turn_id = turn_id

    async def _prepare_run_auth_file(self) -> None:
        if not self._request.bridge_url or not self._request.run_token:
            return
        if not is_safe_auth_file_id(self._request.run_id):
            return
        auth_dir = resolve_run_auth_dir(
            self._request.ello_home,
            sub_dir="auth",
            env=self._request.boundary.env,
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
        expected_path = auth_dir / f"{self._request.run_id}.json"
        # 先预登记目标凭据路径，防止写入线程尚未返回时任务被取消导致终态清理遗漏
        self._auth_file_path = expected_path
        path = await asyncio.to_thread(write_atomic_run_auth_file, auth_dir, self._request.run_id, payload)
        self._auth_file_path = path
        base_env = dict(self._request.boundary.env) if self._request.boundary.env else dict(os.environ)
        base_env[ELLO_RUN_AUTH_FILE_ENV] = str(path)
        self._request = replace(self._request, boundary=replace(self._request.boundary, env=base_env))

    async def _spawn_app_server_proc(self) -> asyncio.subprocess.Process:
        env = self._harness.build_env(self._request, active_trace=self._span_bridge.trace_context)
        executable = self._harness.resolve_binary(env)
        argv = self._harness.build_app_server_argv(self._request, executable=executable)
        assert_no_prompt_cli_args(argv)
        launch_argv = resolve_argv_executable(argv, env=env)
        creating = asyncio.ensure_future(
            asyncio.create_subprocess_exec(
                *launch_argv,
                cwd=str(self._request.boundary.cwd),
                env=env,
                stdin=PIPE,
                stdout=PIPE,
                stderr=PIPE,
                **process_group_spawn_kwargs(),
                limit=STDOUT_STREAM_LIMIT_BYTES,
            )
        )
        try:
            proc = await asyncio.shield(creating)
        except asyncio.CancelledError:
            await _reap_cancelled_spawn(creating, self._harness.stop_grace_seconds)
            raise
        self._job = attach_process_to_job(proc.pid)
        return proc

    def _resolve_app_server_failure(self, returncode: int | None) -> BaseException | None:
        if self._stream_state.terminal_error is not None:
            return self._stream_state.terminal_error
        if self._cancelled or self._stream_state.turn_completed:
            return None
        stderr_text = self._run_redactor.redact_text(self._stderr_buf.text())
        if returncode is not None and returncode != 0:
            return self._harness.classify_process_error(returncode, stderr_text, self._request, self._stream_state)
        return HarnessProcessError(
            "codex app-server terminated unexpectedly before turn/completed.",
            harness="codex",
            details={
                "exit_code": returncode if returncode is not None else -1,
                "stderr_tail": stderr_text.strip()[-512:],
            },
        )

    async def _run_app_server(self) -> HarnessRunResult:
        proc = await self._spawn_app_server_proc()
        self._proc = proc
        stderr_task = asyncio.create_task(self._drain_stderr(proc.stderr)) if proc.stderr is not None else None
        returncode: int | None = None
        try:
            stdout, self._thread_id = await handshake_and_start_codex_turn(
                proc,
                request=self._request,
                prompt_text=self._compose_prompt_text(),
                current_thread_id=self._thread_id,
                timeout_seconds=self._harness.handshake_timeout_seconds,
                send_jsonrpc=self._send_jsonrpc,
                next_rpc_id=self._next_rpc_id,
                span_bridge=self._span_bridge,
                stream_state=self._stream_state,
                auth_file_path=self._auth_file_path,
            )
            self._transition("streaming")
            await self._pump_app_server_stdout(stdout)
            returncode = await self._shutdown_app_server_proc(proc, stderr_task)
        except AppServerHandshakeError:
            await self._stop_proc()
            raise
        finally:
            await _cancel_task_quietly(stderr_task)

        failure = self._resolve_app_server_failure(returncode)
        if failure is not None:
            self._router.emit_error_event(failure)
            raise failure
        return self._build_app_server_result(status="cancelled" if self._cancelled else "completed")

    async def _shutdown_app_server_proc(
        self,
        proc: asyncio.subprocess.Process,
        stderr_task: asyncio.Task[None] | None,
    ) -> int | None:
        if proc.stdin is not None and not proc.stdin.is_closing():
            with contextlib.suppress(OSError):
                proc.stdin.close()
        if not self._cancelled and proc.returncode is None:
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(proc.wait(), timeout=0.5)
        returncode = proc.returncode
        await self._stop_proc()
        if returncode is None:
            returncode = proc.returncode
        if stderr_task is not None:
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(stderr_task, timeout=1.0)
        return returncode

    async def _drain_stderr(self, stream: asyncio.StreamReader) -> None:
        while chunk := await stream.read(4096):
            self._stderr_buf.append(chunk)

    async def _run_exec_fallback(self) -> HarnessRunResult:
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

    async def _cleanup_active_tracks(self) -> None:
        if self._fallback_handle is not None and self._fallback_handle.state != "closing":
            await self._fallback_handle.cancel()
        if self._proc is not None and self._proc.returncode is None:
            await self._stop_proc()
        if self._job is not None:
            self._job.close()
            self._job = None

    async def _attempt_primary_track(self, timeout: float | None) -> HarnessRunResult | None:
        async with self._harness.concurrency_gate.acquire():
            if self._cancelled:
                return self._build_app_server_result(status="cancelled")
            self._transition("starting")
            return await self._run_app_server_with_fallback(timeout)

    async def _run_app_server_with_fallback(self, timeout: float | None) -> HarnessRunResult | None:
        try:
            if timeout is not None and timeout > 0:
                async with asyncio.timeout(timeout):
                    return await self._run_app_server()
            return await self._run_app_server()
        except (AppServerHandshakeError, OSError) as exc:
            if self._cancelled:
                return self._build_app_server_result(status="cancelled")
            log.warning("harness.codex.app_server_fallback", reason=str(exc))
            self._proc = None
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
                return self._build_app_server_result(status="cancelled")
            await self._prepare_run_auth_file()
            staged_inputs = await asyncio.to_thread(
                stage_run_inputs_sync,
                self._request.inputs,
                session_id=self._request.session_id,
                ello_home=self._request.ello_home,
            )
            self._request = replace(self._request, inputs=staged_inputs)
            primary = await self._attempt_primary_track(timeout) if self._prefer_app_server else None
            result = primary if primary is not None else await self._run_exec_fallback()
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
            await self._cleanup_active_tracks()
            self._span_bridge.finish_run(status="cancelled")
            return self._build_app_server_result(status="cancelled")
        except BaseException as exc:
            err_code = exc.code.value if isinstance(exc, DomainError) else type(exc).__name__
            self._span_bridge.finish_run(status="failed", error_type=err_code, error_message=str(exc))
            raise
        finally:
            auth_file = self._auth_file_path
            self._auth_file_path = None
            unlink_run_auth_file(auth_file)
            await self._cleanup_active_tracks()
            self._span_bridge.finish_run(status="cancelled")
            if self._state != "closing":
                self._transition("closing")
        return result

    async def _handle_timeout(self) -> HarnessRunResult:
        self._transition("closing", reason="timeout")
        await self._cleanup_active_tracks()
        self._span_bridge.finish_run(
            status="failed",
            error_type="RUN_TIMEOUT",
            error_message="Codex run timed out",
        )
        self._emit(
            HarnessEvent(
                event=SessionEventType.ERROR,
                session_id=self._request.session_id,
                harness="codex",
                run_id=self._request.run_id,
                payload={"code": "RUN_TIMEOUT", "message": "Codex run timed out"},
            )
        )
        return self._build_app_server_result(
            status="timeout",
            error_code="RUN_TIMEOUT",
            error_message="Codex run timed out",
        )

    def _build_app_server_result(
        self,
        *,
        status: RunTerminalStatus,
        error_code: str | None = None,
        error_message: str | None = None,
    ) -> HarnessRunResult:
        ref = self._stream_state.harness_ref
        return HarnessRunResult(
            run_id=self._request.run_id,
            session_id=self._request.session_id,
            harness="codex",
            status=status,
            output=self._run_redactor.redact_text(self._stream_state.output_text()),
            thinking=self._run_redactor.redact_text(self._stream_state.thinking_text()),
            harness_ref=ref,
            cli_resume_command=self._harness.cli_resume_command(ref),
            usage=self._stream_state.usage_snapshot(),
            context=self._stream_state.context,
            error_code=error_code,
            error_message=error_message,
            transport_mode="app_server",
            changed_files=self._stream_state.changed_files_snapshot(),
        )


async def _cancel_task_quietly(task: asyncio.Task[None] | None) -> None:
    if task is None or task.done():
        return
    task.cancel()
    with contextlib.suppress(asyncio.CancelledError):
        await task


async def _reap_cancelled_spawn(
    creating: asyncio.Future[asyncio.subprocess.Process],
    grace_seconds: float,
) -> None:
    with contextlib.suppress(OSError, ProcessLookupError, RuntimeError, asyncio.CancelledError):
        spawned = await creating
        await stop_process_group(spawned.pid, grace_seconds)
        await spawned.wait()


__all__ = ["CodexDualTrackHandle"]
