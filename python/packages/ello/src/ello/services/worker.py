"""门面道和委派道的领取、运行及按持久记录对账。"""

import asyncio
import json
import sqlite3
from datetime import datetime, tzinfo
from pathlib import Path
from typing import Literal
from uuid import uuid4

from loguru import logger

from ello.core.settings import ElloConfig
from ello.db import Database
from ello.harness import Harness, HarnessRequest, HarnessResult, HarnessRun, RunInput
from ello_agent import UsageTotals
from ello_agent.errors import ElloError, SessionInvalidError, SessionNotFoundError
from ello_agent.session import MessageRecord, SessionDeps, SessionRecord

from .boundary import CredentialFilter, resolve_boundary
from .inbox import Inbox, render
from .outbox import Outbox
from .streams import Drafts
from .title import generate_title


class Worker:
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
    ):
        self.db, self.inbox, self.outbox, self.harnesses, self.deps = db, inbox, outbox, harnesses, deps
        self.drafts, self.merge, self.zone, self.config = drafts, merge, zone, config
        self.credentials = credentials
        self.running: dict[str, tuple[str, str, HarnessRun, asyncio.Task[HarnessResult]]] = {}
        self.cancel_on_start: set[str] = set()
        self.titles: set[asyncio.Task] = set()
        self.stopping = False

    async def cancel_session(self, sid: str, *, clear_pending: bool = False) -> Literal["running", "queued"] | None:
        cleared = False
        with self.db.transaction() as sql:
            if clear_pending:
                pending = sql.execute("SELECT * FROM events WHERE session_id=? AND status='pending'", (sid,)).fetchall()
                for e in pending:
                    sql.execute("UPDATE events SET status='done',updated_at=utc_now() WHERE id=?", (e["id"],))
                    self.receipt(e, f"pending:{e['id']}", HarnessResult("cancelled", None, None, UsageTotals()))
                if pending:
                    self.db.notify("session", sid)
                    cleared = True
            row = sql.execute("SELECT id FROM runs WHERE status='running' AND session_id=?", (sid,)).fetchone()
        if row and await self.cancel(row[0]):
            return "running"
        return "queued" if cleared else None

    async def cancel(self, rid: str) -> bool:
        for _, current, handle, task in self.running.values():
            if current == rid:
                if task.done():
                    return False
                await handle.cancel()
                return True
        self.cancel_on_start.add(rid)
        return True

    async def stop_external(self) -> None:
        """在关服宽限期可能强退原生运行前，先确保外部进程组已经结束。"""
        rows = self.db.sql.execute("SELECT id FROM runs WHERE status='running' AND harness!='native'").fetchall()
        for row in rows:
            await self.cancel(row[0])
        while self.db.sql.execute("SELECT 1 FROM runs WHERE status='running' AND harness!='native'").fetchone():
            await asyncio.sleep(0.01)

    async def records(self, sid: str) -> list[SessionRecord]:
        try:
            return list(await self.deps.store.read(sid))
        except SessionNotFoundError:
            return []

    def create_run(self, sid: str, attempt: int = 0, previous: str | None = None) -> str:
        rid = uuid4().hex
        self.db.sql.execute(
            "INSERT INTO runs(id,session_id,agent,harness,started_at,attempt,resumed_from) "
            "SELECT ?,id,agent,harness,utc_now(),?,? FROM sessions WHERE id=?",
            (rid, attempt, previous, sid),
        )
        return rid

    def claim(self, sid: str, rid: str) -> list[sqlite3.Row]:
        with self.db.transaction() as sql:
            rows = sql.execute(
                "SELECT * FROM events WHERE session_id=? AND status='pending' ORDER BY id", (sid,)
            ).fetchall()
            if rows:
                sql.execute(
                    "UPDATE events SET status='claimed',run_id=?,updated_at=utc_now() "
                    "WHERE session_id=? AND status='pending'",
                    (rid, sid),
                )
                if any(r["kind"] == "owner.message" for r in rows):
                    sql.execute("UPDATE runs SET attended=1 WHERE id=?", (rid,))
                self.db.notify("session", sid)
            return rows

    async def input(self, row: sqlite3.Row, *, external: bool = False) -> RunInput:
        approval = None
        if row["kind"] == "approval.answered":
            approval = self.db.sql.execute(
                "SELECT status,result FROM approvals WHERE id=?", (json.loads(row["payload"])["approval_id"],)
            ).fetchone()
        content = await asyncio.to_thread(
            render, row, self.db.home, self.db.clock(), self.zone, image_paths=external, approval=approval
        )
        return RunInput(f"event:{row['id']}", content)

    def request(self, session: sqlite3.Row, rid: str, inputs: list[RunInput]) -> HarnessRequest:
        sid = session["id"]
        definition = self.deps.definitions.load(session["agent"])
        if definition.harness != session["harness"]:
            raise ValueError("会话的 Harness 已改变")
        boundary = resolve_boundary(self.db.home, self.config, definition, Path(session["cwd"]), known=self.credentials)
        return HarnessRequest(
            rid,
            sid,
            session["harness_ref"],
            definition,
            Path(session["cwd"]),
            boundary,
            inputs,
            None,
            (lambda e: self.drafts.publish(sid, rid, e)) if definition.harness == "native" else None,
        )

    async def launch(self, sid: str, rid: str, rows: list[sqlite3.Row], *, resume: bool = False) -> None:
        session = self.db.sql.execute("SELECT * FROM sessions WHERE id=?", (sid,)).fetchone()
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
                    else [await self.input(row, external=session["harness"] != "native") for row in rows]
                )
                req = self.request(session, rid, inputs)
                logger.info(
                    "开始运行 harness={} agent={} resume={}",
                    req.definition.harness,
                    req.definition.name,
                    resume,
                )
                handle = await self.harnesses[req.definition.harness].start(req)
            except Exception as exc:
                logger.exception("启动运行失败: {}", type(exc).__name__)
                self.cancel_on_start.discard(rid)
                code, msg = (
                    (exc.code.value, exc.default_message) if isinstance(exc, ElloError) else ("A0001", "Internal error")
                )
                self.finish(sid, rid, HarnessResult("failed", None, None, UsageTotals(), code, msg), set(), force=True)
                return
        task = asyncio.create_task(handle.result())
        self.running[sid] = sid, rid, handle, task
        task.add_done_callback(lambda _: self.inbox.wake.set())
        if rid in self.cancel_on_start:
            self.cancel_on_start.remove(rid)
            await handle.cancel()

    def receipt(self, event: sqlite3.Row, rid: str, result: HarnessResult) -> None:
        if event["kind"] != "delegation.task":
            return
        payload = json.loads(event["payload"])
        sid = event["session_id"]
        agent = self.db.sql.execute("SELECT agent FROM sessions WHERE id=?", (sid,)).fetchone()[0]
        text = result.final_text or ""
        limit = self.config.delegation.result_max_chars
        if len(text) > limit:
            text = text[:limit] + "（已截断，完整内容见子会话）"
        first = self.db.sql.execute(
            "SELECT min(id) FROM events WHERE kind='delegation.task' AND run_id=?", (rid,)
        ).fetchone()[0]
        key = f"done:{rid}" if first in (event["id"], None) else f"done:{rid}:{event['id']}"
        self.inbox.write(
            "delegation",
            key,
            "delegation.done",
            payload["parent_session_id"],
            dict(
                child_session_id=sid,
                call_id=payload["call_id"],
                agent=agent,
                status=result.status,
                final_text=text,
                error=result.error_message,
            ),
        )

    def finish(
        self, sid: str, rid: str, result: HarnessResult, delivered: set[str | None], *, force: bool = False
    ) -> None:
        with logger.contextualize(session_id=sid, run_id=rid):
            logger.info("结束运行 status={} error_code={}", result.status, result.error_code)
        with self.db.transaction() as sql:
            replies = {}
            for row in sql.execute(
                "SELECT * FROM events WHERE run_id=? AND status='claimed' ORDER BY id", (rid,)
            ).fetchall():
                seen = force or f"event:{row['id']}" in delivered
                status = ("failed" if result.status == "failed" else "done") if seen else "pending"
                sql.execute(
                    "UPDATE events SET status=?,run_id=?,error=?,updated_at=utc_now() WHERE id=?",
                    (status, rid if seen else None, result.error_code if status == "failed" else None, row["id"]),
                )
                if seen:
                    self.receipt(row, rid, result)
                if seen and row["kind"] == "owner.message":
                    replies[row["source"]] = json.loads(row["payload"]).get("reply_to")
            sql.execute(
                "UPDATE runs SET status=?,error_code=?,error_message=?,usage=?,ended_at=utc_now() WHERE id=?",
                (
                    result.status,
                    result.error_code,
                    result.error_message,
                    result.usage.model_dump_json(),
                    rid,
                ),
            )
            sql.execute(
                "UPDATE sessions SET harness_ref=coalesce(?,harness_ref),updated_at=utc_now() WHERE id=?",
                (result.harness_ref, sid),
            )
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
                self.outbox.put(
                    session_id=sid, run_id=rid, channel=channel, reply_to=reply_to, kind=kind, text=text, idem_key=key
                )

    async def _title(self, sid: str, text: str) -> None:
        env = self.deps.environment(self.db.home / "workspace")
        try:
            title = await generate_title(await self.deps.runtime(env), text[:1000])
            with self.db.transaction() as sql:
                sql.execute(
                    "UPDATE sessions SET title=?,updated_at=utc_now() WHERE id=? AND title IS NULL", (title, sid)
                )
        except Exception:
            logger.warning("会话 {} 自动标题生成失败", sid)
        finally:
            await env.aclose()

    async def tick(self) -> float:
        for sid, rid, handle, task in list(self.running.values()):
            if not task.done():
                if (
                    not self.stopping
                    and self.db.sql.execute("SELECT harness FROM sessions WHERE id=?", (sid,)).fetchone()[0] == "native"
                ):
                    for row in self.claim(sid, rid):
                        try:
                            await handle.steer(await self.input(row))
                        except (ValueError, OSError, ElloError):
                            # 未写进记录的输入统一在收尾退回，由下一次运行单独处理。
                            continue
                continue
            try:
                result = task.result()
            except Exception:
                logger.exception("运行任务异常结束 (session_id={}, run_id={})", sid, rid)
                result = HarnessResult("failed", None, None, UsageTotals(), "A0001", "运行结果未能持久化")
            try:
                records = await self.records(sid)
            except SessionInvalidError:
                self.finish(
                    sid,
                    rid,
                    HarnessResult("failed", None, None, UsageTotals(), "B2007", "会话记录损坏"),
                    set(),
                    force=True,
                )
            else:
                seen = {r.data.input_id for r in records if isinstance(r, MessageRecord)}
                self.finish(
                    sid,
                    rid,
                    result,
                    seen,
                    force=bool(
                        self.db.sql.execute("SELECT 1 FROM runs WHERE id=? AND harness!='native'", (rid,)).fetchone()
                    )
                    or result.error_code == "A0004"
                    and not any(
                        isinstance(r, MessageRecord) and r.data.meta.run_id == rid and r.data.input_id for r in records
                    ),
                )
                row = self.db.sql.execute("SELECT title FROM sessions WHERE id=?", (sid,)).fetchone()
                if row[0] is None and result.status == "completed":
                    first = self.db.sql.execute(
                        "SELECT payload FROM events WHERE session_id=? AND kind='owner.message' ORDER BY id LIMIT 1",
                        (sid,),
                    ).fetchone()
                    if first:
                        job = asyncio.create_task(self._title(sid, json.loads(first[0])["text"]))
                        self.titles.add(job)
                        job.add_done_callback(self.titles.discard)
            del self.running[sid]
        if self.stopping:
            return 1
        sql = self.db.sql
        available = (
            self.config.delegation.max_parallel
            - sql.execute("SELECT count(*) FROM runs WHERE status='running' AND agent!='ello'").fetchone()[0]
        )
        facade = not sql.execute("SELECT 1 FROM runs WHERE status='running' AND agent='ello'").fetchone()
        firsts = sql.execute(
            "SELECT e.*, s.parent_id FROM events e JOIN sessions s ON s.id=e.session_id WHERE e.id "
            "IN (SELECT min(id) FROM events WHERE status='pending' GROUP BY session_id) AND NOT "
            "EXISTS (SELECT 1 FROM runs r WHERE r.session_id=s.id AND r.status='running') ORDER BY "
            "e.id"
        ).fetchall()
        delay = 1.0
        for first in firsts:
            if self.stopping:
                break
            child = first["parent_id"] is not None
            if child and available <= 0 or not child and not facade:
                continue
            if not child:
                facade = False
            if first["kind"] == "owner.message":
                remaining = self.merge - (self.db.clock() - datetime.fromisoformat(first["created_at"])).total_seconds()
                if remaining > 0:
                    delay = min(delay, remaining)
                    continue
            sid = first["session_id"]
            with self.db.transaction():
                rows = sql.execute("SELECT 1 FROM events WHERE session_id=? AND status='pending'", (sid,)).fetchone()
                if not rows:
                    continue
                rid = self.create_run(sid)
                claimed = self.claim(sid, rid)
            await self.launch(sid, rid, claimed)
            if child:
                available -= 1
            delay = 0.0
        return delay

    async def run(self) -> None:
        while not self.stopping or self.running:
            self.inbox.wake.clear()
            delay = await self.tick()
            if delay and (not self.stopping or self.running):
                try:
                    await asyncio.wait_for(self.inbox.wake.wait(), delay)
                except TimeoutError:
                    pass
