"""启动前从只读记录恢复控制面；不凭内存队列推断交付。"""

from datetime import timedelta

from loguru import logger

from ello.db import utc
from ello.harness import HarnessResult
from ello.harness.process import stop_orphan
from ello_agent import UsageTotals
from ello_agent.errors import SessionInvalidError
from ello_agent.messages import AssistantMessageItem
from ello_agent.session import MessageRecord, RunEndedRecord

from .boundary import process_env
from .worker import Worker


async def recover(worker: Worker, maximum: int) -> None:
    db, sql = worker.db, worker.db.sql
    snapshots = []
    for run in sql.execute("SELECT * FROM runs WHERE status='running' ORDER BY started_at").fetchall():
        if run["harness"] == "claude-code":
            await stop_orphan(
                run["harness_pid"],
                worker.config.harness.claude_code.bin,
                run_id=run["id"],
                path=process_env(db.home, worker.config, "workspace", known=worker.credentials).get("PATH", ""),
            )
        try:
            records = await worker.records(run["session_id"])
        except SessionInvalidError:
            records = None
        snapshots.append((run, records))
    resumes = []
    with db.transaction():
        sql.execute("DELETE FROM changes WHERE at<?", (utc(db.clock() - timedelta(days=7)),))
        for run, records in snapshots:
            rid, sid = run["id"], run["session_id"]
            external = run["harness"] != "native"
            ref = sql.execute("SELECT harness_ref FROM sessions WHERE id=?", (sid,)).fetchone()[0] if external else sid
            messages = [r.data for r in records or [] if isinstance(r, MessageRecord)]
            seen = {m.input_id for m in messages}
            ended = next(
                (
                    r.data
                    for r in reversed(records or [])
                    if isinstance(r, RunEndedRecord) and r.data.run_id == rid and r.data.status != "interrupted"
                ),
                None,
            )
            if ended and ended.status != "interrupted":
                final = next(
                    (
                        m.text
                        for m in reversed(messages)
                        if m.meta.run_id == rid and isinstance(m.item, AssistantMessageItem)
                    ),
                    None,
                )
                result = HarnessResult(
                    ended.status,
                    final,
                    ref,
                    ended.usage or UsageTotals(),
                    ended.error_code.value if ended.error_code else None,
                    ended.error_message,
                )
                worker.finish(
                    sid,
                    rid,
                    result,
                    seen,
                    force=external
                    or result.error_code == "A0004"
                    and not any(m.meta.run_id == rid and m.input_id for m in messages),
                )
                continue
            sql.execute("UPDATE runs SET status='interrupted',ended_at=utc_now() WHERE id=?", (rid,))
            logger.warning("恢复中断运行 session_id={} run_id={} external={}", sid, rid, external)
            failed = False
            resume = None
            batch = sql.execute(
                "SELECT * FROM events WHERE status='claimed' AND run_id=? ORDER BY id", (rid,)
            ).fetchall()
            unsafe = (
                external
                and (run["harness_pid"] is not None or run["resumed_from"])
                and (not ref or any(f"event:{e['id']}" not in seen for e in batch))
            )
            for e in batch:
                delivered = f"event:{e['id']}" in seen
                if delivered and not unsafe and run["attempt"] < maximum:
                    if resume is None:
                        resume = worker.create_run(sid, run["attempt"] + 1, rid)
                        resumes.append((sid, resume))
                    sql.execute("UPDATE events SET run_id=?,updated_at=utc_now() WHERE id=?", (resume, e["id"]))
                    if e["kind"] == "owner.message":
                        sql.execute("UPDATE runs SET attended=1 WHERE id=?", (resume,))
                else:
                    attempts = e["attempts"] + int(not delivered)
                    terminal = unsafe or records is None or delivered or attempts > maximum
                    failed |= terminal and e["kind"] != "delegation.task"
                    if terminal:
                        worker.receipt(
                            e,
                            rid,
                            HarnessResult(
                                "failed",
                                None,
                                ref,
                                UsageTotals(),
                                "B2201",
                                "外壳重启，委派无法续接，任务可能已部分执行",
                            ),
                        )
                    sql.execute(
                        "UPDATE events SET status=?,run_id=?,attempts=?,updated_at=utc_now(),error=? WHERE id=?",
                        (
                            "failed" if terminal else "pending",
                            rid if terminal else None,
                            attempts,
                            "恢复失败" if terminal else None,
                            e["id"],
                        ),
                    )
            if failed:
                worker.outbox.put(
                    session_id=sid,
                    run_id=rid,
                    channel="feishu" if "feishu" in worker.outbox.senders else "app",
                    kind="notice",
                    text="上次的事做到一半被打断，没能完成。",
                    idem_key=f"notice:{rid}:interrupted",
                )
            db.notify("session", sid)
        sql.execute(
            "UPDATE events SET status=CASE WHEN attempts>=? THEN 'failed' ELSE 'pending' END,"
            "attempts=attempts+1,run_id=NULL,updated_at=utc_now() WHERE status='claimed' AND NOT EXISTS "
            "(SELECT 1 FROM runs WHERE runs.id=events.run_id AND runs.status='running')",
            (maximum,),
        )
        if sql.execute("SELECT count(*) FROM runs WHERE status='running' AND agent='ello'").fetchone()[0] > 1:
            raise ValueError("门面道存在多个待续跑运行")
    for sid, rid in resumes:
        await worker.launch(sid, rid, [], resume=True)
