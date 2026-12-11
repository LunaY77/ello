# pyright: strict
"""Runs 与运行中 `run_queue_items` 表领域内聚数据访问仓储。"""

from __future__ import annotations

import json
from dataclasses import dataclass
from typing import Any

from sqlalchemy import func, select

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.models import AppSettingRow, RunQueueItemRow, RunRow
from ello.models.enums import (
    ID_PREFIX_RUN,
    ID_PREFIX_RUN_QUEUE,
    QueueDeliveryMode,
    QueueItemStatus,
    RunStatus,
    RunTriggerKind,
    generate_id,
)

INCOMPLETE_RUN_STATUSES: tuple[RunStatus, ...] = ("queued", "running", "waiting_for_user", "waiting_for_peer")
TERMINAL_RUN_STATUSES: frozenset[str] = frozenset({"completed", "failed", "cancelled", "interrupted"})


def _dumps_json(value: Any) -> str:
    """将结构化对象紧凑序列化为 UTF-8 JSON 字符串。"""
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


@dataclass(frozen=True, slots=True)
class InterruptedRunSnapshot:
    """重启恢复期间被原子标记为 `interrupted` 的遗留 Run 快照。"""

    run_id: str
    session_id: str
    bot_id: str
    harness_id: str
    previous_status: str


class RunRepository:
    """封装 `runs` 表的调度查询、状态迁移、FinOps 费用落库与重启中断恢复。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, run_id: str) -> RunRow | None:
        """按主键查询 Run。"""
        async with self.db.read_session() as session:
            return await session.get(RunRow, run_id)

    async def get_active_for_session(self, session_id: str) -> RunRow | None:
        """查询目标会话当前处于未终态的 Run。"""
        async with self.db.read_session() as session:
            stmt = (
                select(RunRow)
                .where(
                    RunRow.session_id == session_id,
                    RunRow.status.in_(INCOMPLETE_RUN_STATUSES),
                )
                .order_by(RunRow.created_at.desc(), RunRow.id.desc())
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list_by_session(self, session_id: str, *, limit: int = 50) -> list[RunRow]:
        """按创建时间倒序查询会话下的 Run 列表。"""
        async with self.db.read_session() as session:
            stmt = (
                select(RunRow)
                .where(RunRow.session_id == session_id)
                .order_by(RunRow.created_at.desc(), RunRow.id.desc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def list_queued(self, *, limit: int = 50) -> list[RunRow]:
        """按优先级降序与入队时间升序读取待调度队列。"""
        async with self.db.read_session() as session:
            stmt = (
                select(RunRow)
                .where(RunRow.status == "queued")
                .order_by(RunRow.priority.desc(), RunRow.created_at.asc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        session_id: str,
        bot_id: str,
        harness_id: str,
        trigger_kind: RunTriggerKind,
        status: RunStatus = "queued",
        priority: int = 100,
        run_id: str | None = None,
        harness_pid: int | None = None,
        trace_id: str | None = None,
        parent_span_id: str | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        timeout_seconds: float | None = None,
        infra_retry_count: int = 0,
    ) -> RunRow:
        """创建 Run 记录并登记 `run.created` 变更。"""
        now = self.db.now()
        rid = run_id or generate_id(ID_PREFIX_RUN)
        started_at = now if status == "running" else None
        async with self.db.uow() as uow:
            row = RunRow(
                id=rid,
                session_id=session_id,
                bot_id=bot_id,
                harness_id=harness_id,
                status=status,
                trigger_kind=trigger_kind,
                priority=priority,
                harness_pid=harness_pid,
                trace_id=trace_id,
                parent_span_id=parent_span_id,
                swarm_id=swarm_id,
                dispatch_id=dispatch_id,
                timeout_seconds=timeout_seconds,
                infra_retry_count=infra_retry_count,
                created_at=now,
                started_at=started_at,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "run",
                "created",
                rid,
                scope={"bot_id": bot_id, "session_id": session_id},
                patch={"status": status, "priority": priority},
            )
            return row

    async def update_status(
        self,
        run_id: str,
        *,
        status: RunStatus,
        harness_pid: int | None = None,
        usage: dict[str, Any] | None = None,
        cost_usd_est: float | None = None,
        cache_savings_usd_est: float | None = None,
        error_code: str | None = None,
        error_message: str | None = None,
    ) -> RunRow:
        """更新 Run 生命周期状态、PID、用量与错误信息。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(RunRow, run_id)
            if row is None:
                raise ResourceNotFoundError(entity="run", entity_id=run_id)
            row.status = status
            if status == "running" and row.started_at is None:
                row.started_at = now
            if status in TERMINAL_RUN_STATUSES:
                row.ended_at = now
            if harness_pid is not None:
                row.harness_pid = harness_pid
            if usage is not None:
                row.usage_json = _dumps_json(usage)
            if cost_usd_est is not None:
                row.cost_usd_est = cost_usd_est
            if cache_savings_usd_est is not None:
                row.cache_savings_usd_est = cache_savings_usd_est
            if error_code is not None:
                row.error_code = error_code
            if error_message is not None:
                row.error_message = error_message
            await uow.session.flush()
            uow.track(
                "run",
                "state_changed",
                run_id,
                scope={"bot_id": row.bot_id, "session_id": row.session_id},
                patch={"status": status},
            )
            return row

    async def update_trace_context(
        self,
        run_id: str,
        *,
        trace_id: str,
        parent_span_id: str | None = None,
    ) -> RunRow:
        """将活跃 `harness.run` Span 的真实 32-hex `trace_id` 与 `parent_span_id` 持久化回填到 `runs` 表。"""
        async with self.db.uow() as uow:
            row = await uow.session.get(RunRow, run_id)
            if row is None:
                raise ResourceNotFoundError(entity="run", entity_id=run_id)
            row.trace_id = trace_id
            row.parent_span_id = parent_span_id
            await uow.session.flush()
            return row

    async def interrupt_incomplete_runs(self) -> list[InterruptedRunSnapshot]:
        """服务重启恢复时原子将未终态 Run 标为 `interrupted`（含 `waiting_for_peer`）。"""
        now = self.db.now()
        snapshots: list[InterruptedRunSnapshot] = []
        async with self.db.uow() as uow:
            stmt = (
                select(RunRow)
                .where(RunRow.status.in_(INCOMPLETE_RUN_STATUSES))
                .order_by(RunRow.created_at.asc(), RunRow.id.asc())
            )
            rows = list((await uow.session.execute(stmt)).scalars().all())
            for row in rows:
                snapshots.append(
                    InterruptedRunSnapshot(
                        run_id=row.id,
                        session_id=row.session_id,
                        bot_id=row.bot_id,
                        harness_id=row.harness_id,
                        previous_status=row.status,
                    )
                )
                row.status = "interrupted"
                row.ended_at = now
                uow.track(
                    "run",
                    "state_changed",
                    row.id,
                    scope={"bot_id": row.bot_id, "session_id": row.session_id},
                    patch={"status": "interrupted"},
                )
            if rows:
                await uow.session.flush()
        return snapshots

    async def get_app_setting(self, key: str) -> AppSettingRow | None:
        """按配置键读取全局动态设置行。"""
        async with self.db.read_session() as session:
            return await session.get(AppSettingRow, key)

    async def mark_active_interrupted(self) -> int:
        """服务重启恢复时将全部未终态 Run 批量标记为 `interrupted`。"""
        return len(await self.interrupt_incomplete_runs())


class RunQueueRepository:
    """封装 `run_queue_items` 表的运行中 Steer/Queue 消息缓冲操作。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, item_id: str) -> RunQueueItemRow | None:
        """按主键查询排队项。"""
        async with self.db.read_session() as session:
            return await session.get(RunQueueItemRow, item_id)

    async def list_pending(self, session_id: str) -> list[RunQueueItemRow]:
        """按队列顺序返回会话当前处于 `queued` 或 `steering` 状态的项。"""
        async with self.db.read_session() as session:
            stmt = (
                select(RunQueueItemRow)
                .where(
                    RunQueueItemRow.session_id == session_id,
                    RunQueueItemRow.status.in_(("queued", "steering")),
                )
                .order_by(RunQueueItemRow.position.asc(), RunQueueItemRow.created_at.asc())
            )
            return list((await session.execute(stmt)).scalars().all())

    async def enqueue(
        self,
        *,
        session_id: str,
        input_id: str,
        payload: dict[str, Any] | list[Any],
        delivery_mode: QueueDeliveryMode = "auto",
        status: QueueItemStatus = "queued",
        item_id: str | None = None,
        trigger_kind: RunTriggerKind = "user",
        priority: int = 100,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        not_before_at: str | None = None,
    ) -> RunQueueItemRow:
        """在写事务内原子分配下一队列序号并写入排队消息（完整保留 Swarm/Dispatch/Trace 上下文）。"""
        now = self.db.now()
        qid = item_id or generate_id(ID_PREFIX_RUN_QUEUE)
        async with self.db.uow() as uow:
            max_pos = (
                await uow.session.execute(
                    select(func.coalesce(func.max(RunQueueItemRow.position), 0)).where(
                        RunQueueItemRow.session_id == session_id
                    )
                )
            ).scalar_one()
            row = RunQueueItemRow(
                id=qid,
                session_id=session_id,
                delivery_mode=delivery_mode,
                status=status,
                input_id=input_id,
                payload_json=_dumps_json(payload),
                position=int(max_pos) + 1,
                trigger_kind=trigger_kind,
                priority=priority,
                swarm_id=swarm_id,
                dispatch_id=dispatch_id,
                traceparent=traceparent,
                tracestate=tracestate,
                not_before_at=not_before_at,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "run_queue",
                "created",
                qid,
                scope={"session_id": session_id},
                patch={"status": status, "position": row.position},
            )
            return row

    async def update_item(
        self,
        item_id: str,
        *,
        status: QueueItemStatus | None = None,
        delivery_mode: QueueDeliveryMode | None = None,
        payload: dict[str, Any] | list[Any] | None = None,
        position: int | None = None,
    ) -> RunQueueItemRow:
        """更新排队消息内容、投递模式、位置或状态。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(RunQueueItemRow, item_id)
            if row is None:
                raise ResourceNotFoundError(entity="run_queue_item", entity_id=item_id)
            if status is not None:
                row.status = status
            if delivery_mode is not None:
                row.delivery_mode = delivery_mode
            if payload is not None:
                row.payload_json = _dumps_json(payload)
            if position is not None:
                row.position = position
            row.updated_at = now
            await uow.session.flush()
            uow.track(
                "run_queue",
                "updated",
                item_id,
                scope={"session_id": row.session_id},
                patch={"status": row.status, "position": row.position},
            )
            return row

    async def promote(self, item_id: str) -> RunQueueItemRow:
        """将指定排队项提前至队列最前（支持 `⇧⌘Enter` 立即发射）。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(RunQueueItemRow, item_id)
            if row is None:
                raise ResourceNotFoundError(entity="run_queue_item", entity_id=item_id)
            min_pos = (
                await uow.session.execute(
                    select(func.coalesce(func.min(RunQueueItemRow.position), 1)).where(
                        RunQueueItemRow.session_id == row.session_id
                    )
                )
            ).scalar_one()
            row.position = int(min_pos) - 1
            row.delivery_mode = "steer"
            row.updated_at = now
            await uow.session.flush()
            uow.track(
                "run_queue",
                "updated",
                item_id,
                scope={"session_id": row.session_id},
                patch={"position": row.position, "delivery_mode": "steer"},
            )
            return row

    async def cancel_pending_for_session(self, session_id: str) -> list[RunQueueItemRow]:
        """原子取消指定会话当前所有 `queued`/`steering` 状态的缓冲队列项。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            stmt = select(RunQueueItemRow).where(
                RunQueueItemRow.session_id == session_id,
                RunQueueItemRow.status.in_(("queued", "steering")),
            )
            rows = list((await uow.session.execute(stmt)).scalars().all())
            for row in rows:
                row.status = "cancelled"
                row.updated_at = now
                uow.track(
                    "run_queue",
                    "updated",
                    row.id,
                    scope={"session_id": session_id},
                    patch={"status": "cancelled"},
                )
            await uow.session.flush()
            return rows


__all__ = [
    "INCOMPLETE_RUN_STATUSES",
    "TERMINAL_RUN_STATUSES",
    "InterruptedRunSnapshot",
    "RunQueueRepository",
    "RunRepository",
]
