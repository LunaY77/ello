"""门面道的领取、运行及按持久记录对账。"""

import asyncio
import json
import sqlite3
from datetime import datetime, tzinfo
from pathlib import Path
from uuid import uuid4

from ello_agent import UsageTotals
from ello_agent.errors import ElloError, SessionInvalidError, SessionNotFoundError
from ello_agent.session import MessageRecord, SessionDeps, SessionRecord

from .db import Database
from .harness import ExecutionBoundary, Harness, HarnessRequest, HarnessResult, HarnessRun, RunInput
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
        harness: Harness,
        deps: SessionDeps,
        drafts: Drafts,
        merge: float,
        zone: tzinfo,
        boundary: ExecutionBoundary,
    ):
        self.db, self.inbox, self.outbox, self.harness, self.deps = db, inbox, outbox, harness, deps
        self.drafts, self.merge, self.zone, self.boundary = drafts, merge, zone, boundary
        self.active: tuple[str, str, HarnessRun, asyncio.Task[HarnessResult]] | None = None
        self.cancel_on_start: set[str] = set()
        self.titles: set[asyncio.Task] = set()
        self.stopping = False

    async def cancel(self, rid: str) -> bool:
        if self.active and self.active[1] == rid:
            if self.active[3].done():
                return False
            await self.active[2].cancel()
        else:
            # 领取已提交，但原生会话可能还在加载记录。
            self.cancel_on_start.add(rid)
        return True

    async def records(self, sid: str) -> list[SessionRecord]:
        try:
            return list(await self.deps.store.read(sid))
        except SessionNotFoundError:
            return []

    def create_run(self, sid: str, attempt: int = 0, previous: str | None = None) -> str:
        rid = uuid4().hex
        self.db.sql.execute(
            "INSERT INTO runs(id,session_id,agent,harness,started_at,attempt,resumed_from) "
            "VALUES(?,?,'ello','native',utc_now(),?,?)",
            (rid, sid, attempt, previous),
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

    async def input(self, row: sqlite3.Row) -> RunInput:
        content = await asyncio.to_thread(render, row, self.db.home, self.db.clock(), self.zone)
        return RunInput(f"event:{row['id']}", content)

    async def launch(self, sid: str, rid: str, rows: list[sqlite3.Row], *, resume: bool = False) -> None:
        session = self.db.sql.execute("SELECT * FROM sessions WHERE id=?", (sid,)).fetchone()
        try:
            inputs = (
                [
                    RunInput(
                        f"resume:{rid}",
                        "上一次运行被进程重启打断，标为可能已执行的工具调用请先检查实际状态，再继续完成原来的事。",
                    )
                ]
                if resume
                else [await self.input(row) for row in rows]
            )
            definition = self.deps.definitions.load(session["agent"])
            definition = definition.model_copy(
                update={
                    "prompt": definition.prompt + '\n事件头里 reply="not_expected" 时，'
                    "你的最终回答没有人会看到；需要告诉主人的事用 send_message，没有就什么都不发。"
                }
            )
            req = HarnessRequest(
                rid,
                sid,
                session["harness_ref"],
                definition,
                Path(session["cwd"]),
                self.boundary,
                inputs,
                None,
                lambda e: self.drafts.publish(sid, rid, e),
            )
            handle = await self.harness.start(req)
        except Exception as exc:
            self.cancel_on_start.discard(rid)
            code, msg = (
                (exc.code.value, exc.default_message) if isinstance(exc, ElloError) else ("A0001", "Internal error")
            )
            self.finish(sid, rid, HarnessResult("failed", None, None, UsageTotals(), code, msg), set(), force=True)
            return
        task = asyncio.create_task(handle.result())
        self.active = sid, rid, handle, task
        task.add_done_callback(lambda _: self.inbox.wake.set())
        if rid in self.cancel_on_start:
            self.cancel_on_start.remove(rid)
            await handle.cancel()

    def finish(
        self, sid: str, rid: str, result: HarnessResult, delivered: set[str | None], *, force: bool = False
    ) -> None:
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
                if seen and row["kind"] == "owner.message":
                    replies[row["source"]] = json.loads(row["payload"]).get("reply_to")
            sql.execute(
                "UPDATE runs SET status=?,attended=?,error_code=?,error_message=?,usage=?,ended_at=utc_now() "
                "WHERE id=?",
                (
                    result.status,
                    bool(replies),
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
        env = self.deps.environment(self.boundary.cwd)
        try:
            title = await generate_title(await self.deps.runtime(env), text[:1000])
            with self.db.transaction() as sql:
                sql.execute(
                    "UPDATE sessions SET title=?,updated_at=utc_now() WHERE id=? AND title IS NULL", (title, sid)
                )
        except Exception:
            pass
        finally:
            await env.aclose()

    async def tick(self) -> float:
        if self.active:
            sid, rid, handle, task = self.active
            if not task.done():
                if not self.stopping:
                    for row in self.claim(sid, rid):
                        try:
                            await handle.steer(await self.input(row))
                        except (ValueError, OSError, ElloError):
                            # 未写进记录的输入统一在收尾退回，由下一次运行单独处理。
                            continue
                return 1
            result = task.result()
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
                    force=result.error_code == "A0004"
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
            self.active = None
        if self.stopping:
            return 1
        sql = self.db.sql
        first = sql.execute(
            "SELECT e.* FROM events e JOIN sessions s ON s.id=e.session_id WHERE e.status='pending' "
            "AND s.agent='ello' ORDER BY e.id LIMIT 1"
        ).fetchone()
        if not first:
            return 1
        if first["kind"] == "owner.message":
            remaining = self.merge - (self.db.clock() - datetime.fromisoformat(first["created_at"])).total_seconds()
            if remaining > 0:
                return min(1, remaining)
        sid = first["session_id"]
        with self.db.transaction():
            rid = self.create_run(sid)
            rows = self.claim(sid, rid)
        await self.launch(sid, rid, rows)
        return 0

    async def run(self) -> None:
        while not self.stopping or self.active:
            self.inbox.wake.clear()
            delay = await self.tick()
            if delay and (not self.stopping or self.active):
                try:
                    await asyncio.wait_for(self.inbox.wake.wait(), delay)
                except TimeoutError:
                    pass
