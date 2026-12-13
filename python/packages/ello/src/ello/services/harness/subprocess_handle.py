# pyright: strict
"""外部 CLI 子进程运行句柄（显式状态机、Steer 与零死锁取消）。"""

from __future__ import annotations

import asyncio
import contextlib
import json
from asyncio.subprocess import PIPE
from typing import TYPE_CHECKING, Any, cast

from pydantic import JsonValue

from ello.core.errors import DomainError
from ello.core.logging import log
from ello.services.realtime import SessionEventType, redact_tool_output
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
from .subprocess_exec import (
    STDOUT_STREAM_LIMIT_BYTES,
    BoundedStderrBuffer,
    SubprocessStreamState,
    append_raw_line,
    assert_no_prompt_cli_args,
)

if TYPE_CHECKING:
    from .subprocess_base import SubprocessHarness


class SubprocessRunHandle:
    """外部 CLI 子进程运行句柄。

    状态机严格单调推进：`pending -> starting -> streaming -> closing`。
    取消在任意阶段均可立即生效，完全杜绝阻塞死锁。
    """

    def __init__(self, harness: SubprocessHarness, request: HarnessRunRequest) -> None:
        self._harness = harness
        self._request = request
        self._state: RunLifecycleState = "pending"
        self._cancelled = False
        self._proc: asyncio.subprocess.Process | None = None
        self._job: WinJobObject | None = None
        self._stdin_lock = asyncio.Lock()
        self._stdin_closed = False
        self._stop_task: asyncio.Task[None] | None = None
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
            harness=harness.id,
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
        self._driver: asyncio.Task[HarnessRunResult] = asyncio.create_task(self._drive())

    @property
    def run_id(self) -> str:
        """当前运行 ID。"""
        return self._request.run_id

    @property
    def state(self) -> RunLifecycleState:
        """当前显式生命周期状态。"""
        return self._state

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
                harness=self._harness.id,
                run_id=self._request.run_id,
                payload=payload,
            )
        )

    def _emit(self, event: HarnessEvent) -> None:
        sink = self._request.event_sink
        if sink is not None:
            sink.emit(redact_harness_event(event, self._run_redactor))

    async def _write_stdin(self, data: bytes) -> bool:
        proc = self._proc
        if proc is None or proc.stdin is None or self._stdin_closed or proc.returncode is not None:
            return False
        async with self._stdin_lock:
            if self._stdin_closed or proc.stdin.is_closing() or proc.returncode is not None:
                return False
            try:
                proc.stdin.write(data)
                await proc.stdin.drain()
            except (BrokenPipeError, ConnectionResetError, OSError):
                self._stdin_closed = True
                return False
            return True

    async def _close_stdin(self) -> None:
        proc = self._proc
        if proc is None or proc.stdin is None:
            return
        async with self._stdin_lock:
            if self._stdin_closed:
                return
            self._stdin_closed = True
            with contextlib.suppress(OSError):
                proc.stdin.close()

    async def steer(self, item: RunInput) -> bool:
        """在 `streaming` 阶段向保持开启的 `stdin` 管道实时注入 Steer 帧。"""
        if self._state != "streaming" or self._cancelled or self._stdin_closed:
            return False
        payload = self._harness.format_steer_message(item, self._request)
        if payload is None:
            return False
        return await self._write_stdin(payload)

    async def _stop_process_group_once(self) -> None:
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
        """在任意状态（含 `pending`/`starting`）立即取消运行并回收进程组，零阻塞死锁。"""
        if self._driver.done():
            return
        self._cancelled = True
        self._transition("closing", reason="cancelled")
        await self._close_stdin()
        if self._proc is not None and self._proc.returncode is None:
            await self._stop_process_group_once()
        if not self._driver.done():
            self._driver.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await self._driver

    async def wait(self) -> HarnessRunResult:
        """等待运行结束并返回规范化结果；若触发致命异常则向上抛出。"""
        return await self._driver

    def _compose_prompt_text(self) -> str:
        return self._harness.compose_initial_prompt(self._request)

    async def _spawn_process(self) -> asyncio.subprocess.Process:
        env = self._harness.build_env(self._request, active_trace=self._span_bridge.trace_context)
        executable = self._harness.resolve_binary(env)
        argv = self._harness.build_argv(self._request, executable=executable)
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

    async def _drain_stderr(self, stream: asyncio.StreamReader) -> None:
        while chunk := await stream.read(4096):
            self._stderr_buf.append(chunk)

    def _record_event_to_span(self, event: HarnessEvent) -> None:
        if event.event == SessionEventType.TEXT_DELTA:
            self._span_bridge.on_first_chunk("text")
            return
        if event.event == SessionEventType.THINKING_DELTA:
            self._span_bridge.on_first_chunk("reasoning")
            return
        if event.event == SessionEventType.TOOL_STARTED:
            call_id = str(event.payload.get("call_id") or "")
            tool_name = str(event.payload.get("name") or "tool")
            # 使用只读 peek 而非 pop：保留参数直至 TOOL_FINISHED，
            # 让 Claude / Codex 解析器在确认工具成功后能够回退计算文件变更补丁。
            arguments = self._stream_state.peek_tool_arguments(call_id)
            self._span_bridge.on_tool_started(call_id, tool_name, arguments=arguments)
            return
        if event.event == SessionEventType.TOOL_FINISHED:
            call_id = str(event.payload.get("call_id") or "")
            outcome = str(event.payload.get("outcome") or "success")
            self._stream_state.pop_tool_call(call_id)
            self._span_bridge.on_tool_finished(call_id, outcome=outcome, result=event.payload.get("output"))

    async def _handle_stdout_frame(self, frame: dict[str, Any]) -> bool:
        reply = await self._harness.handle_control_request(frame, self._request, self._stream_state)
        if reply is not None:
            await self._write_stdin(reply)
            return False
        events = self._harness.translate_ndjson_event(frame, self._request, self._stream_state)
        for event in events:
            self._record_event_to_span(event)
            self._emit(event)
        for usage in self._stream_state.drain_llm_usages():
            self._span_bridge.on_llm_usage(usage)
        if self._stream_state.terminal_error is not None:
            await self._close_stdin()
            return True
        if self._stream_state.turn_completed:
            await self._close_stdin()
        return False

    async def _consume_stdout(self, stream: asyncio.StreamReader) -> None:
        raw_path = self._request.raw_log_path
        while raw_line := await stream.readline():
            line = raw_line.decode("utf-8", errors="replace").strip()
            if not line:
                continue
            if raw_path is not None:
                safe_raw = self._run_redactor.redact_text(line)
                await asyncio.to_thread(append_raw_line, raw_path, safe_raw)
            parsed = self._parse_json_line(line)
            if parsed is not None and await self._handle_stdout_frame(parsed):
                break

    def _parse_json_line(self, line: str) -> dict[str, Any] | None:
        try:
            parsed: object = json.loads(line)
        except json.JSONDecodeError:
            log.debug(
                "harness.subprocess.non_json_line",
                harness=self._harness.id,
                preview=self._run_redactor.redact_text(line[:160]),
            )
            return None
        return cast(dict[str, Any], parsed) if isinstance(parsed, dict) else None

    def _build_result(
        self,
        status: RunTerminalStatus,
        *,
        error_code: str | None = None,
        error_message: str | None = None,
    ) -> HarnessRunResult:
        ref = self._stream_state.harness_ref
        safe_output = self._run_redactor.redact_text(self._stream_state.output_text())
        safe_thinking = self._run_redactor.redact_text(self._stream_state.thinking_text())
        raw_suggestion = self._stream_state.suggestion
        safe_suggestion = self._run_redactor.redact_text(raw_suggestion) if raw_suggestion is not None else None
        safe_error_message = self._run_redactor.redact_text(error_message) if error_message is not None else None
        return HarnessRunResult(
            run_id=self._request.run_id,
            session_id=self._request.session_id,
            harness=self._harness.id,
            status=status,
            output=safe_output,
            thinking=safe_thinking,
            harness_ref=ref,
            cli_resume_command=self._harness.cli_resume_command(ref),
            usage=self._stream_state.usage_snapshot(),
            context=self._stream_state.context,
            suggestion=safe_suggestion,
            error_code=error_code,
            error_message=safe_error_message,
            transport_mode=self._harness.transport_mode(),
            changed_files=self._stream_state.changed_files_snapshot(),
        )

    async def _collect_process_exit(
        self,
        proc: asyncio.subprocess.Process,
        stderr_task: asyncio.Task[None],
    ) -> int:
        if self._stream_state.terminal_error is not None:
            await self._close_stdin()
            await self._stop_process_group_once()
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(stderr_task, timeout=1.0)
            return proc.returncode if proc.returncode is not None else -1
        await stderr_task
        return await proc.wait()

    async def _execute_with_process(self, proc: asyncio.subprocess.Process) -> HarnessRunResult:
        prompt_text = self._compose_prompt_text()
        stdin_payload = self._harness.format_stdin_message(self._request, prompt_text)
        self._span_bridge.start_turn_llm(model=self._request.model, input_payload=prompt_text)
        await self._write_stdin(stdin_payload)
        if not self._harness.keep_stdin_open_for_turn(self._request):
            await self._close_stdin()

        self._transition("streaming")
        if proc.stdout is None or proc.stderr is None:
            raise HarnessProcessError("Subprocess pipes are unavailable", harness=self._harness.id)

        stderr_task = asyncio.create_task(self._drain_stderr(proc.stderr))
        try:
            await self._consume_stdout(proc.stdout)
            returncode = await self._collect_process_exit(proc, stderr_task)
        finally:
            await _cancel_task_quietly(stderr_task)

        return await self._finalize_process_outcome(returncode)

    async def _finalize_process_outcome(self, returncode: int) -> HarnessRunResult:
        if self._stream_state.terminal_error is not None:
            processed = await self._harness.on_run_error(
                self._stream_state.terminal_error, self._request, self._stream_state
            )
            self._emit_error_event(processed)
            raise processed
        if self._cancelled:
            return self._build_result("cancelled")
        if returncode != 0:
            safe_stderr = self._run_redactor.redact_text(self._stderr_buf.text())
            err = self._harness.classify_process_error(returncode, safe_stderr, self._request, self._stream_state)
            processed = await self._harness.on_run_error(err, self._request, self._stream_state)
            self._emit_error_event(processed)
            raise processed
        return self._build_result("completed")

    def _emit_error_event(self, error: BaseException) -> None:
        code = error.code.value if isinstance(error, DomainError) else type(error).__name__
        payload: dict[str, JsonValue] = {
            "code": code,
            "message": self._run_redactor.redact_text(str(error)),
        }
        if isinstance(error, DomainError) and error.details:
            payload["details"] = redact_tool_output("harness_error", error.details, redactor=self._run_redactor)
        self._emit(
            HarnessEvent(
                event=SessionEventType.ERROR,
                session_id=self._request.session_id,
                harness=self._harness.id,
                run_id=self._request.run_id,
                payload=payload,
            )
        )

    async def _run_inside_gate(self, timeout: float | None) -> HarnessRunResult:
        async with self._harness.concurrency_gate.acquire():
            if self._cancelled:
                self._transition("closing", reason="cancelled")
                self._span_bridge.finish_run(status="cancelled")
                return self._build_result("cancelled")
            self._transition("starting")
            self._proc = await self._spawn_process()
            if timeout is not None and timeout > 0:
                async with asyncio.timeout(timeout):
                    result = await self._execute_with_process(self._proc)
            else:
                result = await self._execute_with_process(self._proc)
            self._span_bridge.finish_run(
                status=to_bridge_run_status(result.status),
                output=result.output or None,
                error_type=result.error_code,
                error_message=result.error_message,
            )
            self._transition("closing", reason=result.status)
            return result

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
                return self._build_result("cancelled")
            return await self._run_inside_gate(timeout)
        except TimeoutError:
            return await self._handle_timeout()
        except asyncio.CancelledError:
            self._cancelled = True
            self._transition("closing", reason="cancelled")
            await self._stop_process_group_once()
            self._span_bridge.finish_run(status="cancelled")
            return self._build_result("cancelled")
        except OSError as exc:
            self._transition("closing", reason="failed")
            err = HarnessProcessError(
                f"Failed to launch {self._harness.id} subprocess: {exc}",
                harness=self._harness.id,
            )
            self._span_bridge.finish_run(status="failed", error_type=err.harness_code.value, error_message=err.message)
            self._emit_error_event(err)
            raise err from exc
        except BaseException as exc:
            err_code = exc.code.value if isinstance(exc, DomainError) else type(exc).__name__
            self._span_bridge.finish_run(status="failed", error_type=err_code, error_message=str(exc))
            raise
        finally:
            await self._cleanup_finally()

    async def _handle_timeout(self) -> HarnessRunResult:
        self._transition("closing", reason="timeout")
        await self._stop_process_group_once()
        self._span_bridge.finish_run(
            status="failed",
            error_type="RUN_TIMEOUT",
            error_message=f"{self._harness.id} run timed out",
        )
        self._emit(
            HarnessEvent(
                event=SessionEventType.ERROR,
                session_id=self._request.session_id,
                harness=self._harness.id,
                run_id=self._request.run_id,
                payload={"code": "RUN_TIMEOUT", "message": f"{self._harness.id} run timed out"},
            )
        )
        return self._build_result("timeout", error_code="RUN_TIMEOUT", error_message="Harness run timed out")

    async def _cleanup_finally(self) -> None:
        await self._close_stdin()
        if self._proc is not None and self._proc.returncode is None:
            await self._stop_process_group_once()
        if self._job is not None:
            self._job.close()
            self._job = None
        self._span_bridge.finish_run(status="cancelled")
        if self._state != "closing":
            self._transition("closing")


async def _cancel_task_quietly(task: asyncio.Task[None]) -> None:
    if task.done():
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


__all__ = ["SubprocessRunHandle"]
