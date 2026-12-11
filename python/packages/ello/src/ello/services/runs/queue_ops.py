# pyright: strict
"""运行中 Steer/Queue 消息投递、队列操控、队首消费与用户轮次入账辅助模块。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable

from ello.core.errors import DomainError, ResourceNotFoundError
from ello.core.logging import log
from ello.models import RunQueueItemRow, SessionRow
from ello.models.enums import ID_PREFIX_RUN, QueueDeliveryMode, RunTriggerKind, generate_id
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import HarnessId, SessionEventType
from ello.services.sessions.repository import SessionRepository
from ello_agent.session import NodeIndexEntry

from .errors import SessionOperationError
from .journal import SessionJournal
from .ports import (
    DeliveryMode,
    GitCheckpointPort,
    HarnessRunHandle,
    HarnessRunnerPort,
    RunInputItem,
    RunLifecycleState,
    RunSubmissionResult,
    SubmissionDisposition,
)
from .recovery import SETTING_FOLLOW_UP_BEHAVIOR
from .repository import RunQueueRepository, RunRepository
from .state import ActiveRun, as_harness_id, build_user_message, deserialize_queue_input, parse_follow_up_behavior

_STEER_DEGRADE_ERRORS = (DomainError, RuntimeError, OSError, ValueError, TimeoutError)


class RunQueueCoordinator:
    """负责运行中消息 Steer/Queue/Interrupt 决策、队列编辑/取消/提权与用户消息落盘。"""

    def __init__(
        self,
        *,
        journal: SessionJournal,
        runner: HarnessRunnerPort,
        realtime: RealtimeHub,
        session_repo: SessionRepository,
        run_repo: RunRepository,
        queue_repo: RunQueueRepository,
        cancel_active_run: Callable[[ActiveRun], Awaitable[None]],
        git_checkpoint: GitCheckpointPort | None = None,
    ) -> None:
        self._journal = journal
        self._runner = runner
        self._realtime = realtime
        self._session_repo = session_repo
        self._run_repo = run_repo
        self._queue_repo = queue_repo
        self._cancel_active_run = cancel_active_run
        self._git_checkpoint = git_checkpoint

    async def handle_mid_run_submission(
        self,
        session_row: SessionRow,
        active: ActiveRun,
        item: RunInputItem,
        *,
        delivery_mode: DeliveryMode,
        trigger_kind: RunTriggerKind = "user",
        priority: int = 100,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        not_before_at: str | None = None,
    ) -> RunSubmissionResult:
        """在会话已有活跃 Run 时按 `delivery_mode` 执行 Interrupt / Steer / Queue 投递并保留编排上下文。"""
        if delivery_mode == "interrupt":
            queued = await self._queue_repo.enqueue(
                session_id=session_row.id,
                input_id=item.input_id,
                payload=item.model_dump(mode="json"),
                delivery_mode="steer",
                status="queued",
                trigger_kind=trigger_kind,
                priority=priority,
                swarm_id=swarm_id,
                dispatch_id=dispatch_id,
                traceparent=traceparent,
                tracestate=tracestate,
                not_before_at=not_before_at,
            )
            promoted = await self._queue_repo.promote(queued.id)
            self.publish_queue_updated(session_row, promoted)
            active.drain_queue_on_exit = True
            await self._cancel_active_run(active)
            return RunSubmissionResult(
                disposition="interrupting",
                session_id=session_row.id,
                run_id=active.run_id,
                queue_item_id=promoted.id,
                delivery_mode="interrupt",
            )

        # 携带独立 dispatch_id 的任务投递严禁 steer 混入前一个 Run（否则 ELLO_RUN_TOKEN 身份串台触发 403）
        allow_steer = dispatch_id is None or dispatch_id == active.dispatch_id
        if allow_steer and await self.should_try_steer(active.harness_id, delivery_mode):
            queued = await self._queue_repo.enqueue(
                session_id=session_row.id,
                input_id=item.input_id,
                payload=item.model_dump(mode="json"),
                delivery_mode="steer",
                status="steering",
                trigger_kind=trigger_kind,
                priority=priority,
                swarm_id=swarm_id,
                dispatch_id=dispatch_id,
                traceparent=traceparent,
                tracestate=tracestate,
                not_before_at=not_before_at,
            )
            updated = await self.try_live_steer(session_row, active, queued, item)
            disposition: SubmissionDisposition = "steered" if updated.status == "injected" else "queued"
            return RunSubmissionResult(
                disposition=disposition,
                session_id=session_row.id,
                run_id=active.run_id,
                queue_item_id=updated.id,
                delivery_mode="steer" if disposition == "steered" else "queue",
            )

        stored_mode: QueueDeliveryMode = "queue" if delivery_mode == "queue" else "auto"
        queued = await self._queue_repo.enqueue(
            session_id=session_row.id,
            input_id=item.input_id,
            payload=item.model_dump(mode="json"),
            delivery_mode=stored_mode,
            status="queued",
            trigger_kind=trigger_kind,
            priority=priority,
            swarm_id=swarm_id,
            dispatch_id=dispatch_id,
            traceparent=traceparent,
            tracestate=tracestate,
            not_before_at=not_before_at,
        )
        self.publish_queue_updated(session_row, queued)
        return RunSubmissionResult(
            disposition="queued",
            session_id=session_row.id,
            run_id=active.run_id,
            queue_item_id=queued.id,
            delivery_mode="queue",
        )

    async def try_live_steer(
        self,
        session_row: SessionRow,
        active: ActiveRun,
        queue_row: RunQueueItemRow,
        item: RunInputItem,
    ) -> RunQueueItemRow:
        """向 `STREAMING` 阶段的活跃 Harness 尝试实时 Steer 注入，失败自动降级回 `queued`。"""
        handle: HarnessRunHandle | None = None
        async with active.lock:
            if active.phase == RunLifecycleState.STREAMING and not active.cancel_requested:
                handle = active.handle
        injected = False
        if handle is not None:
            try:
                injected = await handle.steer(item)
            except _STEER_DEGRADE_ERRORS:
                log.exception(
                    "实时 Steer 注入失败，自动降级为队列",
                    event_name="run_live_steer_degraded",
                    run_id=active.run_id,
                    queue_item_id=queue_row.id,
                )
                injected = False
        if injected:
            updated = await self._queue_repo.update_item(queue_row.id, status="injected")
            steered_entry = await self.append_user_turn_node(session_row, item, run_id=active.run_id)
            active.expected_head_node_id = steered_entry.node_id
        else:
            updated = await self._queue_repo.update_item(queue_row.id, status="queued")
        self.publish_queue_updated(session_row, updated)
        return updated

    async def update_item(
        self,
        session_row: SessionRow,
        queue_item_id: str,
        *,
        item: RunInputItem | None,
        delivery_mode: QueueDeliveryMode | None,
    ) -> RunQueueItemRow:
        """校验并更新处于 `queued` 状态的排队项。"""
        existing = await self._require_queue_item(session_row.id, queue_item_id)
        if existing.status != "queued":
            raise SessionOperationError(
                "INVALID_QUEUE_STATE",
                f"Queue item '{queue_item_id}' in status '{existing.status}' cannot be modified.",
                http_status=409,
            )
        payload = item.model_dump(mode="json") if item is not None else None
        updated = await self._queue_repo.update_item(
            queue_item_id,
            delivery_mode=delivery_mode,
            payload=payload,
        )
        self.publish_queue_updated(session_row, updated)
        return updated

    async def cancel_item(self, session_row: SessionRow, queue_item_id: str) -> RunQueueItemRow:
        """取消处于 `queued` 或 `steering` 状态的排队项。"""
        existing = await self._require_queue_item(session_row.id, queue_item_id)
        if existing.status not in ("queued", "steering"):
            raise SessionOperationError(
                "INVALID_QUEUE_STATE",
                f"Queue item '{queue_item_id}' in status '{existing.status}' cannot be cancelled.",
                http_status=409,
            )
        cancelled = await self._queue_repo.update_item(queue_item_id, status="cancelled")
        self.publish_queue_updated(session_row, cancelled)
        return cancelled

    async def promote_item(self, session_row: SessionRow, queue_item_id: str) -> tuple[RunQueueItemRow, RunInputItem]:
        """将排队项提权至队首并返回反序列化后的 `RunInputItem`。"""
        existing = await self._require_queue_item(session_row.id, queue_item_id)
        if existing.status != "queued":
            raise SessionOperationError(
                "INVALID_QUEUE_STATE",
                f"Queue item '{queue_item_id}' in status '{existing.status}' cannot be promoted.",
                http_status=409,
            )
        promoted = await self._queue_repo.promote(queue_item_id)
        return promoted, deserialize_queue_input(promoted)

    async def consume_queued_item_for_run(
        self,
        session_row: SessionRow,
        item_row: RunQueueItemRow,
    ) -> tuple[RunQueueItemRow, RunInputItem, str]:
        """消费队首消息并为其预分配新 `run_id` 与 DAG 用户轮次节点。"""
        consumed = await self._queue_repo.update_item(item_row.id, status="consumed")
        self.publish_queue_updated(session_row, consumed)
        next_input = deserialize_queue_input(consumed)
        run_id = generate_id(ID_PREFIX_RUN)
        await self.append_user_turn_node(session_row, next_input, run_id=run_id)
        return consumed, next_input, run_id

    async def append_user_turn_node(
        self,
        session_row: SessionRow,
        item: RunInputItem,
        *,
        run_id: str | None,
    ) -> NodeIndexEntry:
        """可选采集工作区 Git 检查点并将用户轮次消息写入 DAG v4 与 `session_nodes`。"""
        checkpoint_ref: str | None = None
        if session_row.worktree_id and self._git_checkpoint is not None:
            worktree = await self._session_repo.get_worktree(session_row.worktree_id)
            if worktree is not None:
                checkpoint_ref = await self._git_checkpoint.create_checkpoint(
                    worktree.path,
                    label=f"turn:{session_row.id}:{item.input_id}",
                )
        message = build_user_message(item, run_id=run_id or "")
        return await self._journal.append_message(
            session_row.id,
            message,
            reply_to_node_id=item.reply_to_node_id,
            git_checkpoint_ref=checkpoint_ref,
            source_kind=item.source_kind,
            source_connector_id=item.source_connector_id,
            input_id=item.input_id,
            run_id=run_id,
        )

    async def should_try_steer(self, harness_id: HarnessId, delivery_mode: DeliveryMode) -> bool:
        """结合请求投递模式、全局 `follow_up_behavior` 与 Harness 能力决定是否尝试实时 Steer。"""
        if delivery_mode == "queue":
            return False
        caps = self._runner.capabilities(harness_id)
        if delivery_mode == "steer":
            return caps.live_steer
        setting = await self._run_repo.get_app_setting(SETTING_FOLLOW_UP_BEHAVIOR)
        behavior = parse_follow_up_behavior(setting.value_json if setting is not None else None)
        return behavior == "steer" and caps.live_steer

    def publish_queue_updated(self, session_row: SessionRow, item: RunQueueItemRow) -> None:
        """向会话实时总线发布队列项状态变更事件。"""
        if self._realtime.is_closed:
            return
        self._realtime.publish_session(
            session_row.id,
            SessionEventType.QUEUE_UPDATED,
            harness=as_harness_id(session_row.harness_id),
            payload={
                "queue_item_id": item.id,
                "status": item.status,
                "delivery_mode": item.delivery_mode,
                "position": item.position,
            },
        )

    async def _require_queue_item(self, session_id: str, queue_item_id: str) -> RunQueueItemRow:
        """确认排队项存在且归属目标会话。"""
        row = await self._queue_repo.get(queue_item_id)
        if row is None or row.session_id != session_id:
            raise ResourceNotFoundError(entity="run_queue_item", entity_id=queue_item_id)
        return row


__all__ = ["RunQueueCoordinator"]
