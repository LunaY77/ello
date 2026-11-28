"""主助手通道和分派通道的领取、执行及按持久记录对账。"""

import asyncio
import contextlib
import json
import time
from collections.abc import Sequence
from datetime import datetime, tzinfo
from pathlib import Path
from typing import Literal

from loguru import logger

from ello.core.settings import ElloConfig
from ello.db import Database, Event, Session
from ello.harness import Harness, HarnessRequest, HarnessResult, HarnessRun, RunInput
from ello.harness.antigravity import resolve_antigravity_bin
from ello.harness.process import stop_orphan
from ello.repositories import ApprovalRepository, EventRepository, RunRepository, SessionRepository
from ello_agent import UsageTotals
from ello_agent.errors import ElloError, SessionInvalidError, SessionNotFoundError
from ello_agent.session import MessageRecord, SessionDeps, SessionRecord

from .boundary import CredentialFilter, process_env, resolve_boundary
from .inbox import Inbox, render
from .outbox import Outbox
from .streams import Drafts
from .title import generate_title


def external_binary(config: ElloConfig, harness: str, path: str | None) -> str | None:
    """按外部 Harness 类型返回用于孤儿进程核验的可执行文件路径。"""
    if harness == "claude-code":
        return config.harness.claude_code.bin
    if harness == "antigravity":
        return resolve_antigravity_bin(config.harness.antigravity.bin, path)
    return None


def should_force_finish(
    result: HarnessResult,
    records: Sequence[SessionRecord],
    rid: str,
    *,
    external: bool,
) -> bool:
    """判断是否应跳过输入记录对账，直接强制结算本次运行的已领取事件。"""
    if external:
        return True
    if result.error_code != "A0004":
        return False
    return not any(isinstance(r, MessageRecord) and r.data.meta.run_id == rid and r.data.input_id for r in records)


class Worker:
    """控制面运行调度器：负责双道并发、事件领取、运行时插话与按落盘记录对账。"""

    def __init__(
        self,
        db: Database,
        inbox: Inbox,
        outbox: Outbox,
        harnesses: dict[str, Harness],
        deps: SessionDeps,
        drafts: Drafts,
        merge: float,
        zone: tzinfo,
        config: ElloConfig,
        credentials: CredentialFilter,
    ) -> None:
        self.db, self.inbox, self.outbox, self.harnesses, self.deps = db, inbox, outbox, harnesses, deps
        self.drafts, self.merge, self.zone, self.config = drafts, merge, zone, config
        self.credentials = credentials
        self.sessions = SessionRepository(db)
        self.events = EventRepository(db)
        self.runs = RunRepository(db)
        self.approvals = ApprovalRepository(db)
        self.running: dict[str, tuple[str, str, HarnessRun, asyncio.Task[HarnessResult]]] = {}
        self.cancel_on_start: set[str] = set()
        self.titles: set[asyncio.Task[None]] = set()
        self.stopping = False

    async def cancel_session(self, sid: str, *, clear_pending: bool = False) -> Literal["running", "queued"] | None:
        """取消指定会话正在执行的任务或清空排队中的分派事件。"""
        cleared = False
        async with self.db.uow() as uow:
            if clear_pending:
                pending = await self.events.list_pending_for_session(sid)
                for e in pending:
                    await self.events.mark_done(e.id)
                    await self.receipt(e, f"pending:{e.id}", HarnessResult("cancelled", None, None, UsageTotals()))
                if pending:
                    uow.track("session", sid)
                    cleared = True
            row = await self.runs.get_running_for_session(sid)
        if row is not None and await self.cancel(row.id):
            return "running"
        return "queued" if cleared else None

    async def cancel(self, rid: str) -> bool:
        """请求取消指定运行。"""
        for _, current, handle, task in self.running.values():
            if current == rid:
                if task.done():
                    return False
                await handle.cancel()
                return True
        row = await self.runs.get(rid)
        if row is None or row.status != "running":
            return False
        self.cancel_on_start.add(rid)
        return True

    async def stop_external(self, timeout: float = 10.0) -> None:
        """在关服宽限期可能强退原生运行前，先确保外部进程组已经结束。"""
        rows = await self.runs.list_running_external()
        for row in rows:
            await self.cancel(row.id)
        deadline = time.monotonic() + timeout
        while await self.runs.has_running_external():
            if time.monotonic() >= deadline:
                remaining = await self.runs.list_running_external()
                logger.warning("等待 {} 个外部运行结束超时（{}s），执行强杀", len(remaining), timeout)
                path = process_env(self.db.home, self.config, "workspace", known=self.credentials).get("PATH", "")
                for row in remaining:
                    binary = external_binary(self.config, row.harness, path)
                    if row.harness_pid is not None and binary is not None:
                        await stop_orphan(
                            row.harness_pid,
                            binary,
                            run_id=row.id,
                            path=path,
                        )
                break
            await asyncio.sleep(0.01)

    async def records(self, sid: str) -> list[SessionRecord]:
        """读取会话持久化 JSONL 记录，会话不存在时返回空列表。"""
        try:
            return list(await self.deps.store.read(sid))
        except SessionNotFoundError:
            return []

    async def create_run(self, sid: str, attempt: int = 0, previous: str | None = None) -> str:
        """在工作单元事务内创建运行记录并返回运行 ID。"""
        async with self.db.uow():
            return await self.runs.create(sid, attempt=attempt, previous=previous)

    async def claim(self, sid: str, rid: str) -> list[Event]:
        """领取指定会话的全部待处理事件。"""
        return await self.events.claim_pending(sid, rid)

    async def input(self, row: Event, *, external: bool = False) -> RunInput:
        """将事件渲染为传给 Harness 的 RunInput。"""
        approval = None
        if row.kind == "approval.answered":
            approval = await self.approvals.get(json.loads(row.payload)["approval_id"])
        content = await asyncio.to_thread(
            render, row, self.db.home, self.db.clock(), self.zone, image_paths=external, approval=approval
        )
        return RunInput(f"event:{row.id}", content)

    def request(self, session: Session, rid: str, inputs: list[RunInput]) -> HarnessRequest:
        """构造 HarnessRequest 并解析执行边界。"""
        sid = session.id
        definition = self.deps.definitions.load(session.agent)
        if definition.harness != session.harness:
            raise ValueError("会话的 Harness 已改变")
        boundary = resolve_boundary(self.db.home, self.config, definition, Path(session.cwd), known=self.credentials)
        return HarnessRequest(
            rid,
            sid,
            session.harness_ref,
            definition,
            Path(session.cwd),
            boundary,
            inputs,
            None,
            (lambda e: self.drafts.publish(sid, rid, e)) if definition.harness == "native" else None,
        )

    async def launch(self, sid: str, rid: str, rows: list[Event], *, resume: bool = False) -> None:
        """启动指定运行并登记其后台异步任务。"""
        session = await self.sessions.get(sid)
        if session is None:
            raise ValueError(f"会话不存在: {sid}")
        with logger.contextualize(session_id=sid, run_id=rid):
            try:
                inputs = (
                    [
                        RunInput(
                            f"resume:{rid}",
                            "上一次运行被进程重启打断，标为可能已执行的工具调用请先检查实际状态，再继续完成原来的事。",
                        )
                    ]
                    if resume
                    else [await self.input(row, external=session.harness != "native") for row in rows]
                )
                req = self.request(session, rid, inputs)
                logger.info(
                    "开始运行 harness={} agent={} resume={}",
                    req.definition.harness,
                    req.definition.name,
                    resume,
                )
                handle = await self.harnesses[req.definition.harness].start(req)
            except Exception as exc:  # 启动失败统一收敛为 failed 终态并释放事件
                logger.exception("启动运行失败: {}", type(exc).__name__)
                self.cancel_on_start.discard(rid)
                code, msg = (
                    (exc.code.value, exc.default_message) if isinstance(exc, ElloError) else ("A0001", "Internal error")
                )
                await self.finish(
                    sid, rid, HarnessResult("failed", None, None, UsageTotals(), code, msg), set(), force=True
                )
                return
        task = asyncio.create_task(handle.result())
        self.running[sid] = sid, rid, handle, task
        task.add_done_callback(lambda _: self.inbox.wake.set())
        if rid in self.cancel_on_start:
            self.cancel_on_start.remove(rid)
            await handle.cancel()

    async def receipt(self, event: Event, rid: str, result: HarnessResult) -> None:
        """为已交付的 delegation.task 事件向父会话写入回执。"""
        if event.kind != "delegation.task":
            return
        payload = json.loads(event.payload)
        sid = event.session_id
        session = await self.sessions.get(sid)
        agent = session.agent if session is not None else ""
        text = result.final_text or ""
        limit = self.config.delegation.result_max_chars
        if len(text) > limit:
            text = text[:limit] + "（已截断，完整内容见子会话）"
        first = await self.events.first_delegation_event_id(rid)
        key = f"done:{rid}" if first in (event.id, None) else f"done:{rid}:{event.id}"
        await self.inbox.write(
            "delegation",
            key,
            "delegation.done",
            payload["parent_session_id"],
            {
                "child_session_id": sid,
                "call_id": payload["call_id"],
                "agent": agent,
                "status": result.status,
                "final_text": text,
                "error": result.error_message,
            },
        )

    async def finish(
        self, sid: str, rid: str, result: HarnessResult, delivered: set[str | None], *, force: bool = False
    ) -> None:
        """在单事务内完成任务终态、事件对账、分派回执与待发送队列写入。"""
        with logger.contextualize(session_id=sid, run_id=rid):
            logger.info("结束运行 status={} error_code={}", result.status, result.error_code)
        async with self.db.uow():
            replies: dict[str, str | None] = {}
            for row in await self.events.list_claimed_for_run(rid):
                seen = force or f"event:{row.id}" in delivered
                status = ("failed" if result.status == "failed" else "done") if seen else "pending"
                await self.events.update_status(
                    row.id,
                    status=status,
                    run_id=rid if seen else None,
                    error=result.error_code if status == "failed" else None,
                )
                if seen:
                    await self.receipt(row, rid, result)
                if seen and row.kind == "owner.message":
                    replies[row.source] = json.loads(row.payload).get("reply_to")
            await self.runs.mark_ended(
                rid,
                status=result.status,
                error_code=result.error_code,
                error_message=result.error_message,
                usage=result.usage.model_dump_json(),
            )
            await self.sessions.update_harness_ref(sid, result.harness_ref)
            for channel, reply_to in replies.items():
                if result.status == "completed" and result.final_text and result.final_text.strip():
                    kind, text, key = "reply", result.final_text, f"run:{rid}:reply:{channel}"
                elif result.status == "failed":
                    kind, text, key = (
                        "notice",
                        f"出错了：{result.error_message}（{result.error_code}）",
                        f"notice:{rid}:failed:{channel}",
                    )
                else:
                    continue
                await self.outbox.put(
                    session_id=sid, run_id=rid, channel=channel, reply_to=reply_to, kind=kind, text=text, idem_key=key
                )

    async def _title(self, sid: str, text: str) -> None:
        env = self.deps.environment(self.db.home / "workspace")
        try:
            title = await generate_title(await self.deps.runtime(env), text[:1000])
            await self.sessions.update_title(sid, title, only_if_null=True)
        except Exception:  # 后台自动标题失败不影响主流程
            logger.warning("会话 {} 自动标题生成失败", sid)
        finally:
            await env.aclose()

    async def _steer_running(self, sid: str, rid: str, handle: HarnessRun) -> None:
        sess = await self.sessions.get(sid)
        if self.stopping or sess is None or sess.harness != "native":
            return
        for row in await self.claim(sid, rid):
            try:
                await handle.steer(await self.input(row))
            except (ValueError, OSError, ElloError):
                # 未写进记录的输入统一在收尾退回，由下一次运行单独处理。
                continue

    async def _finish_completed_task(self, sid: str, rid: str, task: asyncio.Task[HarnessResult]) -> None:
        try:
            result = task.result()
        except Exception:
            logger.exception("运行任务异常结束 (session_id={}, run_id={})", sid, rid)
            result = HarnessResult("failed", None, None, UsageTotals(), "A0001", "运行结果未能持久化")
        try:
            records = await self.records(sid)
        except SessionInvalidError:
            await self.finish(
                sid,
                rid,
                HarnessResult("failed", None, None, UsageTotals(), "B2007", "会话记录损坏"),
                set(),
                force=True,
            )
            return
        seen = {r.data.input_id for r in records if isinstance(r, MessageRecord)}
        external = await self.runs.is_external(rid)
        force = should_force_finish(result, records, rid, external=external)
        await self.finish(sid, rid, result, seen, force=force)
        sess = await self.sessions.get(sid)
        if sess is not None and sess.title is None and result.status == "completed":
            first = await self.events.first_owner_message_text(sid)
            if first:
                job = asyncio.create_task(self._title(sid, json.loads(first)["text"]))
                self.titles.add(job)
                job.add_done_callback(self.titles.discard)

    async def _poll_running(self) -> None:
        for sid, rid, handle, task in list(self.running.values()):
            if not task.done():
                await self._steer_running(sid, rid, handle)
                continue
            await self._finish_completed_task(sid, rid, task)
            del self.running[sid]

    async def _schedule_pending(self) -> float:
        available = self.config.delegation.max_parallel - await self.runs.count_running_children()
        facade = await self.runs.count_running_facade() == 0
        firsts = await self.events.list_first_pending_with_parent()
        delay = 1.0
        for first, parent_id in firsts:
            if self.stopping:
                break
            child = parent_id is not None
            if (child and available <= 0) or (not child and not facade):
                continue
            if first.kind == "owner.message":
                remaining = self.merge - (self.db.clock() - datetime.fromisoformat(first.created_at)).total_seconds()
                if remaining > 0:
                    delay = min(delay, remaining)
                    continue
            sid = first.session_id
            async with self.db.uow():
                if not await self.events.has_pending_for_session(sid):
                    continue
                rid = await self.create_run(sid)
                claimed = await self.claim(sid, rid)
            await self.launch(sid, rid, claimed)
            if child:
                available -= 1
            else:
                facade = False
            delay = 0.0
        return delay

    async def tick(self) -> float:
        """执行一轮运行收尾、插话并入与新运行调度，返回建议下次等待秒数。"""
        await self._poll_running()
        if self.stopping:
            return 1.0
        return await self._schedule_pending()

    async def run(self) -> None:
        """Worker 常驻调度循环。"""
        while not self.stopping or self.running:
            self.inbox.wake.clear()
            delay = await self.tick()
            if delay and (not self.stopping or self.running):
                with contextlib.suppress(TimeoutError):
                    await asyncio.wait_for(self.inbox.wake.wait(), delay)
