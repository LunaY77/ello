# pyright: strict
"""WorkflowEngine 抽象执行与投递端口协议，以及基于 Wave 1 `RunScheduler` 与 `OutboxV2Repository` 的默认适配器。"""

from __future__ import annotations

import asyncio
import json
from collections.abc import Awaitable, Callable, Mapping
from dataclasses import dataclass, field
from typing import Literal, Protocol, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.db.v2_database import V2Database
from ello.db.v2_schema import (
    ID_PREFIX_WORKFLOW_RUN,
    WorkflowDeliveryPolicy,
    WorkflowRunSource,
    generate_id,
)
from ello.realtime.session_bus import HARNESS_IDS, HarnessId
from ello.repositories.v2.connectors import OutboxV2Repository
from ello.repositories.v2.projects import ProjectRepository, WorktreeRepository
from ello.repositories.v2.runs import RunV2Repository
from ello.repositories.v2.sessions import SessionV2Repository
from ello.services.runs.journal import SessionJournal
from ello.services.runs.ports import (
    PRIORITY_WORKFLOW_MANUAL,
    PRIORITY_WORKFLOW_SCHEDULED,
    RunInputItem,
)
from ello.services.runs.scheduler import RunScheduler
from ello_agent.messages import AssistantMessageItem, OutputTextPart
from ello_agent.session import ItemRecordV4

type SessionBindCallback = Callable[[str, str | None], Awaitable[None]]


def _empty_json_map() -> dict[str, JsonValue]:
    return {}


@dataclass(frozen=True, slots=True)
class WorkflowExecutionRequest:
    """传递给 `WorkflowRunExecutorPort.execute` 的单次 Bot Run 执行上下文。"""

    workflow_id: str
    workflow_run_id: str
    bot_id: str
    harness_id: str
    prompt: str
    trigger_source: WorkflowRunSource
    priority: int
    project_id: str | None = None
    worktree_id: str | None = None
    precheck_output: str | None = None
    event_name: str | None = None
    event_payload: Mapping[str, JsonValue] = field(default_factory=_empty_json_map)
    on_session_created: SessionBindCallback | None = None
    traceparent: str | None = None
    tracestate: str | None = None


class WorkflowExecutionOutcome(BaseModel):
    """Bot Run 执行结束后的规范化结果，驱动 `delivery_policy` 投递或 Inbox 失败告警。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    status: Literal["completed", "failed", "cancelled"]
    session_id: str | None = None
    run_id: str | None = None
    summary: str = ""
    is_alert: bool = False
    tokens_used: int = Field(default=0, ge=0)
    error_code: str | None = None
    error_message: str | None = None


class WorkflowRunExecutorPort(Protocol):
    """执行通过 `--precheck` 后的 Bot Run 的抽象端口协议。"""

    async def execute(self, request: WorkflowExecutionRequest) -> WorkflowExecutionOutcome:
        """创建或复用工作流会话并执行 Bot Run，返回规范化执行结果。"""
        ...


@dataclass(frozen=True, slots=True)
class WorkflowDeliveryRequest:
    """传递给 `DeliveryPort.deliver` 的工作流摘要投递请求。"""

    workflow_id: str
    workflow_run_id: str
    bot_id: str
    connector_id: str
    peer_id: str
    summary: str
    idem_key: str
    session_id: str | None = None
    run_id: str | None = None
    is_alert: bool = False


class WorkflowDeliveryResult(BaseModel):
    """投递端口返回的规范化投递结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    delivered: bool
    outbox_item_id: str | None = None
    error_code: str | None = None
    error_message: str | None = None
    retryable: bool = True


class DeliveryPort(Protocol):
    """工作流完成后将结果摘要自动投递至目标连接器/联系人的抽象端口协议。"""

    async def deliver(self, request: WorkflowDeliveryRequest) -> WorkflowDeliveryResult:
        """投递工作流摘要并返回投递状态。"""
        ...


def should_deliver_summary(
    policy: WorkflowDeliveryPolicy,
    *,
    summary: str,
    is_alert: bool,
    target_connector_id: str | None,
    target_peer_id: str | None,
) -> bool:
    """依据 `delivery_policy` 与目标配置判断是否需要调用 `DeliveryPort` 投递摘要。"""
    if policy == "never":
        return False
    if not target_connector_id or not target_peer_id:
        return False
    if policy == "always":
        return True
    stripped = summary.strip()
    if policy == "on_non_empty":
        return bool(stripped)
    # on_alert
    if is_alert:
        return True
    upper = stripped.upper()
    return upper.startswith(("[ALERT]", "ALERT:", "⚠️", "CRITICAL:")) or "[ALERT]" in upper


class OutboxDeliveryAdapter:
    """基于 v2 `outbox_items` 表的默认工作流投递适配器（零连接器硬编码）。"""

    def __init__(self, db: V2Database) -> None:
        self._outbox = OutboxV2Repository(db)

    async def deliver(self, request: WorkflowDeliveryRequest) -> WorkflowDeliveryResult:
        """将工作流摘要幂等写入 `outbox_items(kind='workflow')`。"""
        row = await self._outbox.enqueue(
            connector_id=request.connector_id,
            peer_id=request.peer_id,
            kind="workflow",
            idem_key=request.idem_key,
            payload={
                "workflow_id": request.workflow_id,
                "workflow_run_id": request.workflow_run_id,
                "bot_id": request.bot_id,
                "summary": request.summary,
                "is_alert": request.is_alert,
            },
            session_id=request.session_id,
            run_id=request.run_id,
        )
        return WorkflowDeliveryResult(delivered=True, outbox_item_id=row.id)


class SchedulerWorkflowExecutor:
    """将 `WorkflowEngine` 对接至 Wave 1 `RunScheduler` 与 `SessionJournal` 的默认执行适配器。"""

    def __init__(
        self,
        *,
        db: V2Database,
        scheduler: RunScheduler,
        journal: SessionJournal | None = None,
        summary_reader: Callable[[str], Awaitable[str]] | None = None,
        poll_interval_s: float = 0.05,
    ) -> None:
        self._db = db
        self._scheduler = scheduler
        self._journal = journal
        self._summary_reader = summary_reader
        self._sessions = SessionV2Repository(db)
        self._runs = RunV2Repository(db)
        self._projects = ProjectRepository(db)
        self._worktrees = WorktreeRepository(db)
        self._poll_interval_s = max(0.01, poll_interval_s)

    @staticmethod
    def _extract_tokens(usage_json: str | None) -> int:
        if not usage_json:
            return 0
        try:
            loaded = json.loads(usage_json)
        except ValueError:
            return 0
        if not isinstance(loaded, dict):
            return 0
        data = cast(dict[str, object], loaded)
        prompt_t = data.get("prompt_tokens", 0)
        comp_t = data.get("completion_tokens", 0)
        return (int(prompt_t) if isinstance(prompt_t, int) else 0) + (int(comp_t) if isinstance(comp_t, int) else 0)

    async def _resolve_cwd(self, request: WorkflowExecutionRequest) -> str:
        if request.worktree_id is not None:
            wt = await self._worktrees.get(request.worktree_id)
            if wt is not None:
                return wt.path
        if request.project_id is not None:
            proj = await self._projects.get(request.project_id)
            if proj is not None:
                return proj.root_path
        return str(self._db.home / "bots" / request.bot_id / "workspace")

    async def _read_summary(self, session_id: str) -> str:
        if self._summary_reader is not None:
            return await self._summary_reader(session_id)
        if self._journal is None:
            return ""
        records = await self._journal.read_active_records(session_id)
        for rec in reversed(records):
            if isinstance(rec, ItemRecordV4) and isinstance(rec.data.item, AssistantMessageItem):
                texts = [part.text for part in rec.data.item.content if isinstance(part, OutputTextPart)]
                if texts:
                    return "\n".join(texts).strip()
        return ""

    async def execute(self, request: WorkflowExecutionRequest) -> WorkflowExecutionOutcome:
        """为工作流新建 `session_kind='workflow'` 会话，经 `RunScheduler` 调度并等待终态。"""
        harness = cast(HarnessId, request.harness_id) if request.harness_id in HARNESS_IDS else "native"
        session_row = await self._sessions.create(
            session_kind="workflow",
            bot_id=request.bot_id,
            harness_id=harness,
            project_id=request.project_id,
            worktree_id=request.worktree_id,
            title=f"Workflow {request.workflow_id}",
        )
        if self._journal is not None:
            cwd = await self._resolve_cwd(request)
            await self._journal.init_session(
                session_row.id,
                cwd=cwd,
                agent=request.bot_id,
                model=harness,
            )
        if request.on_session_created is not None:
            await request.on_session_created(session_row.id, None)

        priority = PRIORITY_WORKFLOW_MANUAL if request.trigger_source == "manual" else PRIORITY_WORKFLOW_SCHEDULED
        submission = await self._scheduler.submit_message(
            session_row.id,
            RunInputItem(
                input_id=generate_id(ID_PREFIX_WORKFLOW_RUN),
                text=request.prompt,
                source_kind="workflow",
            ),
            delivery_mode="queue",
            trigger_kind="workflow",
            priority=priority,
            traceparent=request.traceparent,
            tracestate=request.tracestate,
        )
        run_id = submission.run_id
        if run_id is not None and request.on_session_created is not None:
            await request.on_session_created(session_row.id, run_id)

        if run_id is None:
            return WorkflowExecutionOutcome(
                status="failed",
                session_id=session_row.id,
                error_code="WORKFLOW_RUN_NOT_STARTED",
                error_message="RunScheduler did not allocate a run_id for the workflow session.",
            )

        return await self._await_run_terminal(session_row.id, run_id)

    async def _await_run_terminal(self, session_id: str, run_id: str) -> WorkflowExecutionOutcome:
        while True:
            run_row = await self._runs.get(run_id)
            if run_row is None:
                return WorkflowExecutionOutcome(
                    status="failed",
                    session_id=session_id,
                    run_id=run_id,
                    error_code="WORKFLOW_RUN_MISSING",
                    error_message=f"Run '{run_id}' disappeared before completion.",
                )
            if run_row.status == "completed":
                summary = await self._read_summary(session_id)
                return WorkflowExecutionOutcome(
                    status="completed",
                    session_id=session_id,
                    run_id=run_id,
                    summary=summary,
                    tokens_used=self._extract_tokens(run_row.usage_json),
                )
            if run_row.status in {"failed", "cancelled", "interrupted"}:
                terminal: Literal["failed", "cancelled"] = "cancelled" if run_row.status == "cancelled" else "failed"
                return WorkflowExecutionOutcome(
                    status=terminal,
                    session_id=session_id,
                    run_id=run_id,
                    tokens_used=self._extract_tokens(run_row.usage_json),
                    error_code=run_row.error_code or "WORKFLOW_RUN_FAILED",
                    error_message=run_row.error_message or f"Workflow run ended with status '{run_row.status}'.",
                )
            await asyncio.sleep(self._poll_interval_s)


__all__ = [
    "DeliveryPort",
    "OutboxDeliveryAdapter",
    "SchedulerWorkflowExecutor",
    "SessionBindCallback",
    "WorkflowDeliveryRequest",
    "WorkflowDeliveryResult",
    "WorkflowExecutionOutcome",
    "WorkflowExecutionRequest",
    "WorkflowRunExecutorPort",
    "should_deliver_summary",
]
