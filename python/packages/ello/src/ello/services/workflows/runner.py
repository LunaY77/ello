# pyright: strict
"""工作流单次执行管线：Trace 注入、`--precheck` 短路、Bot 调度、摘要投递与统一 Inbox 告警。"""

from __future__ import annotations

import asyncio
import time
from contextlib import ExitStack
from pathlib import Path
from typing import TYPE_CHECKING, Literal

from ello.core.database import Database
from ello.core.logging import log
from ello.models import (
    BotRow,
    WorkflowLastStatus,
    WorkflowRow,
)
from ello.services.inbox import InboxService
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.redaction import SecretRedactor
from ello.services.runs.ports import PRIORITY_WORKFLOW_MANUAL, PRIORITY_WORKFLOW_SCHEDULED
from ello.tracing.context import W3CTraceContext
from ello_agent.errors import ElloError

from .delivery import (
    dispatch_workflow_delivery,
    emit_workflow_run_global_event,
    open_workflow_trace_scope,
    record_workflow_inbox_failure,
    resolve_workflow_worktree_cwd,
    update_workflow_runtime_fields_and_broadcast,
)
from .models import QueuedTrigger, WorkflowRunView, run_to_view
from .ports import (
    DeliveryPort,
    WorkflowExecutionRequest,
    WorkflowRunExecutorPort,
)
from .precheck import PrecheckRunner, render_workflow_prompt
from .repository import WorkflowRepository, WorkflowRunRepository

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing

_BOUNDARY_ERRORS = (
    ElloError,
    RuntimeError,
    OSError,
    ValueError,
    TypeError,
    LookupError,
    TimeoutError,
)


class WorkflowRunner:
    """执行单条已入队的工作流运行记录：负责追踪、前置检查、执行、投递和告警落库。"""

    def __init__(
        self,
        *,
        db: Database,
        wf_repo: WorkflowRepository,
        run_repo: WorkflowRunRepository,
        executor: WorkflowRunExecutorPort,
        inbox: InboxService,
        precheck: PrecheckRunner,
        redactor: SecretRedactor,
        realtime: RealtimeHub | None = None,
        delivery_port: DeliveryPort | None = None,
        tracing: Tracing | None = None,
        default_workspace_root: Path | None = None,
    ) -> None:
        self._db = db
        self._wf_repo = wf_repo
        self._run_repo = run_repo
        self._executor = executor
        self._inbox = inbox
        self._precheck = precheck
        self._redactor = redactor
        self._realtime = realtime
        self._delivery = delivery_port
        self._tracing = tracing
        self._default_workspace_root = default_workspace_root

    async def execute_run(self, trigger: QueuedTrigger) -> None:
        """执行单次工作流触发的完整管线（含追踪 Span 与异常收敛）。"""
        started = time.monotonic()
        wf = await self._wf_repo.get(trigger.workflow_id)
        if wf is None:
            return
        with ExitStack() as stack:
            wf_span, active_w3c = open_workflow_trace_scope(self._tracing, stack, wf, trigger)
            wf_status: Literal["completed", "failed", "cancelled"] = "completed"
            wf_err_type: str | None = None
            wf_err_msg: str | None = None
            try:
                wf_status, wf_err_type, wf_err_msg = await self._execute_stages(
                    wf=wf,
                    trigger=trigger,
                    started=started,
                    trace_context=active_w3c,
                )
            except asyncio.CancelledError:
                wf_status = "cancelled"
                raise
            except BaseException as exc:
                wf_status = "failed"
                wf_err_type = type(exc).__name__
                wf_err_msg = str(exc)
                raise
            finally:
                if wf_span is not None:
                    wf_span.finish(status=wf_status, error_type=wf_err_type, error_message=wf_err_msg)

    async def _execute_stages(
        self,
        *,
        wf: WorkflowRow,
        trigger: QueuedTrigger,
        started: float,
        trace_context: W3CTraceContext | None,
    ) -> tuple[Literal["completed", "failed", "cancelled"], str | None, str | None]:
        """依次执行目标 Bot 检查、`--precheck` 短路与主体运行/投递阶段。"""
        bot = await self._wf_repo.get_bot(wf.bot_id)
        if bot is None:
            err_msg = f"Target bot '{wf.bot_id}' no longer exists."
            await self.mark_run_failed(
                wf=wf,
                wfr_id=trigger.workflow_run_id,
                harness_id="native",
                error_code="BOT_NOT_FOUND",
                error_message=err_msg,
                duration_ms=int((time.monotonic() - started) * 1000),
            )
            return "failed", "BOT_NOT_FOUND", err_msg

        precheck_exit: int | None = None
        precheck_output: str | None = None
        if wf.precheck_cmd:
            passed, precheck_exit, precheck_output = await self._run_precheck_stage(
                wf=wf,
                bot=bot,
                wfr_id=trigger.workflow_run_id,
                started=started,
            )
            if not passed:
                return "completed", None, None

        run_ok = await self._run_bot_and_deliver_stage(
            wf=wf,
            bot=bot,
            trigger=trigger,
            precheck_exit=precheck_exit,
            precheck_output=precheck_output,
            started=started,
            trace_context=trace_context,
        )
        if not run_ok:
            return "failed", "WORKFLOW_RUN_FAILED", None
        return "completed", None, None

    async def _run_precheck_stage(
        self,
        *,
        wf: WorkflowRow,
        bot: BotRow,
        wfr_id: str,
        started: float,
    ) -> tuple[bool, int | None, str | None]:
        """执行零 Token `--precheck` 前置脚本并处理超时、报错或非零短路跳过。"""
        precheck_cmd = wf.precheck_cmd
        if not precheck_cmd:
            return True, None, None
        row = await self._run_repo.update_status(wfr_id, status="prechecking")
        self.emit_run_global(wf.bot_id, run_to_view(row), op="updated")

        cwd = await resolve_workflow_worktree_cwd(
            self._db, self._wf_repo, wf, default_workspace_root=self._default_workspace_root
        )
        result = await self._precheck.run(precheck_cmd, cwd=cwd, timeout_s=wf.precheck_timeout_s)
        duration_ms = max(result.duration_ms, int((time.monotonic() - started) * 1000))

        if result.timed_out or result.error is not None:
            code = "PRECHECK_TIMEOUT" if result.timed_out else "PRECHECK_ERROR"
            await self.mark_run_failed(
                wf=wf,
                wfr_id=wfr_id,
                harness_id=bot.default_harness_id,
                error_code=code,
                error_message=result.error or "Precheck execution failed.",
                duration_ms=duration_ms,
                precheck_exit=result.exit_code,
                precheck_output=result.output,
            )
            return False, result.exit_code, result.output

        if result.skipped:
            skipped_row = await self._run_repo.update_status(
                wfr_id,
                status="skipped_precheck",
                precheck_exit=result.exit_code,
                precheck_output=result.output,
                delivery_status="skipped",
                duration_ms=duration_ms,
            )
            await self.update_workflow_runtime_fields(
                wf.id,
                bot_id=wf.bot_id,
                last_run_id=wfr_id,
                last_status="skipped_precheck",
            )
            self.emit_run_global(wf.bot_id, run_to_view(skipped_row), op="updated")
            return False, result.exit_code, result.output

        return True, result.exit_code, result.output

    async def _run_bot_and_deliver_stage(
        self,
        *,
        wf: WorkflowRow,
        bot: BotRow,
        trigger: QueuedTrigger,
        precheck_exit: int | None,
        precheck_output: str | None,
        started: float,
        trace_context: W3CTraceContext | None = None,
    ) -> bool:
        """调用 `WorkflowRunExecutorPort` 执行主体任务并在完成后按策略投递结果摘要。"""
        wfr_id = trigger.workflow_run_id
        running_row = await self._run_repo.update_status(
            wfr_id,
            status="running",
            precheck_exit=precheck_exit,
            precheck_output=precheck_output,
        )
        await self.update_workflow_runtime_fields(wf.id, bot_id=wf.bot_id, last_run_id=wfr_id, last_status="running")
        self.emit_run_global(wf.bot_id, run_to_view(running_row), op="updated")

        bound_session_id: str | None = None
        bound_run_id: str | None = None

        async def _on_session_created(session_id: str, run_id: str | None) -> None:
            nonlocal bound_session_id, bound_run_id
            bound_session_id = session_id
            if run_id is not None:
                bound_run_id = run_id
            updated_row = await self._run_repo.update_status(
                wfr_id,
                status="running",
                session_id=session_id,
                run_id=run_id,
            )
            self.emit_run_global(wf.bot_id, run_to_view(updated_row), op="updated")

        rendered_prompt = render_workflow_prompt(
            trigger.override_prompt or wf.prompt,
            precheck_output=precheck_output,
            event_name=trigger.event_name,
            event_payload=trigger.event_payload or None,
        )
        priority = PRIORITY_WORKFLOW_MANUAL if trigger.trigger_source == "manual" else PRIORITY_WORKFLOW_SCHEDULED
        exec_req = WorkflowExecutionRequest(
            workflow_id=wf.id,
            workflow_run_id=wfr_id,
            bot_id=wf.bot_id,
            harness_id=bot.default_harness_id,
            prompt=rendered_prompt,
            trigger_source=trigger.trigger_source,
            priority=priority,
            workflow_name=wf.name,
            project_id=wf.project_id,
            worktree_id=wf.worktree_id,
            precheck_output=precheck_output,
            event_name=trigger.event_name,
            event_payload=trigger.event_payload,
            on_session_created=_on_session_created,
            traceparent=trace_context.traceparent if trace_context is not None else trigger.traceparent,
            tracestate=trace_context.tracestate if trace_context is not None else trigger.tracestate,
        )

        try:
            outcome = await self._executor.execute(exec_req)
        except asyncio.CancelledError:
            raise
        except _BOUNDARY_ERRORS as exc:
            log.exception(
                "工作流执行异常",
                event_name="workflow_execution_exception",
                workflow_id=wf.id,
                workflow_run_id=wfr_id,
            )
            await self.mark_run_failed(
                wf=wf,
                wfr_id=wfr_id,
                harness_id=bot.default_harness_id,
                error_code="WORKFLOW_EXECUTION_ERROR",
                error_message=str(exc) or exc.__class__.__name__,
                duration_ms=int((time.monotonic() - started) * 1000),
                session_id=bound_session_id,
                run_id=bound_run_id,
                precheck_exit=precheck_exit,
                precheck_output=precheck_output,
            )
            return False

        duration_ms = int((time.monotonic() - started) * 1000)
        final_session_id = outcome.session_id or bound_session_id
        final_run_id = outcome.run_id or bound_run_id
        if outcome.status != "completed":
            await self.mark_run_failed(
                wf=wf,
                wfr_id=wfr_id,
                harness_id=bot.default_harness_id,
                error_code=outcome.error_code or f"WORKFLOW_RUN_{outcome.status.upper()}",
                error_message=outcome.error_message or f"Workflow run ended with status '{outcome.status}'.",
                duration_ms=duration_ms,
                session_id=final_session_id,
                run_id=final_run_id,
                precheck_exit=precheck_exit,
                precheck_output=precheck_output,
            )
            return False

        delivery_status, delivery_error = await dispatch_workflow_delivery(
            delivery=self._delivery,
            inbox=self._inbox,
            redactor=self._redactor,
            wf=wf,
            bot=bot,
            wfr_id=wfr_id,
            outcome=outcome,
            session_id=final_session_id,
            run_id=final_run_id,
        )
        done_row = await self._run_repo.update_status(
            wfr_id,
            status="completed",
            session_id=final_session_id,
            run_id=final_run_id,
            precheck_exit=precheck_exit,
            precheck_output=precheck_output,
            delivery_status=delivery_status,
            duration_ms=duration_ms,
            error_message=delivery_error,
        )
        await self.update_workflow_runtime_fields(
            wf.id,
            bot_id=wf.bot_id,
            last_run_id=wfr_id,
            last_status="completed",
        )
        self.emit_run_global(wf.bot_id, run_to_view(done_row), op="updated")
        return True

    async def mark_run_failed(
        self,
        *,
        wf: WorkflowRow,
        wfr_id: str,
        harness_id: str,
        error_code: str,
        error_message: str,
        duration_ms: int,
        session_id: str | None = None,
        run_id: str | None = None,
        precheck_exit: int | None = None,
        precheck_output: str | None = None,
    ) -> None:
        """将运行记录标记为 `failed`、刷新工作流状态并写入 Inbox 失败告警。"""
        safe_msg = self._redactor.redact_text(error_message).strip() or "Workflow execution failed."
        failed_row = await self._run_repo.update_status(
            wfr_id,
            status="failed",
            session_id=session_id,
            run_id=run_id,
            precheck_exit=precheck_exit,
            precheck_output=precheck_output,
            delivery_status="skipped",
            duration_ms=duration_ms,
            error_message=safe_msg,
        )
        await self.update_workflow_runtime_fields(
            wf.id,
            bot_id=wf.bot_id,
            last_run_id=wfr_id,
            last_status="failed",
        )
        self.emit_run_global(wf.bot_id, run_to_view(failed_row), op="updated")
        await self.record_inbox_failure(
            bot_id=wf.bot_id,
            ref_id=wfr_id,
            title=f"Workflow '{wf.name}' failed",
            error_code=error_code,
            error_message=safe_msg,
            session_id=session_id,
            run_id=run_id,
            harness_id=harness_id,
            retryable=True,
        )

    async def record_inbox_failure(
        self,
        *,
        bot_id: str,
        ref_id: str,
        title: str,
        error_code: str,
        error_message: str,
        session_id: str | None = None,
        run_id: str | None = None,
        connector_id: str | None = None,
        harness_id: str | None = None,
        retryable: bool = True,
    ) -> None:
        """向统一收件箱写入脱敏后的工作流失败告警条目。"""
        await record_workflow_inbox_failure(
            self._inbox,
            self._redactor,
            bot_id=bot_id,
            ref_id=ref_id,
            title=title,
            error_code=error_code,
            error_message=error_message,
            session_id=session_id,
            run_id=run_id,
            connector_id=connector_id,
            harness_id=harness_id,
            retryable=retryable,
        )

    async def update_workflow_runtime_fields(
        self,
        workflow_id: str,
        *,
        bot_id: str,
        last_run_id: str | None = None,
        last_status: WorkflowLastStatus | None = None,
        next_fire_at: str | Literal["__UNSET__"] | None = "__UNSET__",
    ) -> None:
        """持久化工作流运行态字段并向实时通道广播增量更新。"""
        await update_workflow_runtime_fields_and_broadcast(
            self._wf_repo,
            self._realtime,
            workflow_id,
            bot_id=bot_id,
            last_run_id=last_run_id,
            last_status=last_status,
            next_fire_at=next_fire_at,
        )

    def emit_run_global(self, bot_id: str, view: WorkflowRunView, *, op: Literal["created", "updated"]) -> None:
        """向全局实时通道推送工作流单次执行视图变更。"""
        emit_workflow_run_global_event(self._realtime, bot_id, view, op=op)


__all__ = ["WorkflowRunner"]
