"""按进程被杀的切点构造记录和库，再打开新的外壳。"""

import asyncio

import pytest

from ello_agent import Message
from ello_agent.messages import ItemMeta
from ello_agent.session import RunEndedData, RunStartedData, SessionHeader
from tests.test_shell import setup


@pytest.mark.parametrize(
    "cut",
    [
        "missing",
        "empty",
        "partial",
        "header",
        "started",
        "delivered",
        "completed",
        "failed",
        "cancelled",
        "resumed_without_start",
        "exhausted",
        "poison",
        "invalid",
        "orphan",
    ],
)
async def test_restart_at_cut(tmp_path, cut):
    a = setup(tmp_path)
    sid = a.inbox.create_session("测试恢复")
    eid = a.inbox.write("app", "external", "owner.message", sid, {"text": "做事"})
    sql = a.db.sql
    with a.db.transaction():
        rid = a.worker.create_run(sid, attempt=2 if cut == "exhausted" else 0)
        a.worker.claim(sid, rid)
        if cut == "orphan":
            sql.execute("UPDATE runs SET status='interrupted' WHERE id=?", (rid,))
        if cut == "poison":
            sql.execute("UPDATE events SET attempts=2 WHERE id=?", (eid,))
    at = a.db.clock()
    if cut not in ("missing", "orphan", "poison"):
        writer = await a.assembly.sessions.create(
            SessionHeader(id=sid, created_at=at, cwd=str(tmp_path / "workspace"), agent="ello", model="primary")
        )
        if cut not in ("header", "partial", "empty", "invalid"):
            writer.write(RunStartedData(run_id=rid, at=at))
            if cut != "started":
                writer.append(Message.user("做事", input_id=f"event:{eid}", run_id=rid))
            if cut in ("completed", "failed", "cancelled"):
                if cut == "completed":
                    writer.append(
                        Message(
                            item={
                                "type": "message",
                                "role": "assistant",
                                "content": [{"type": "output_text", "text": "做完了"}],
                            },
                            meta=ItemMeta(run_id=rid),
                        )
                    )
                writer.write(
                    RunEndedData(
                        run_id=rid,
                        at=at,
                        status="completed" if cut == "completed" else "cancelled" if cut == "cancelled" else "failed",
                    )
                )
        await writer.close()
        path = next((tmp_path / "sessions").rglob("*.jsonl"))
        if cut == "empty":
            path.write_bytes(b"")
        if cut == "partial":
            path.write_bytes(b'{"seq":0')
        if cut == "invalid":
            path.write_bytes(b"{}\n")
    if cut == "resumed_without_start":
        with a.db.transaction():
            sql.execute("UPDATE runs SET status='interrupted' WHERE id=?", (rid,))
            rid = a.worker.create_run(sid, 1, rid)
            sql.execute("UPDATE events SET run_id=? WHERE id=?", (rid, eid))
    sql.close()
    b = setup(tmp_path)
    await b.start()
    try:
        sql = b.db.sql
        if cut in ("delivered", "resumed_without_start"):
            async with asyncio.timeout(4):
                while sql.execute("SELECT status FROM events").fetchone()[0] != "done":
                    await b.db.changed.wait()
            restored = sql.execute("SELECT attempt,resumed_from FROM runs WHERE status='completed'").fetchone()
            assert restored["resumed_from"] == rid and restored["attempt"] == (
                2 if cut == "resumed_without_start" else 1
            )
            records = await b.worker.records(sid)
            ids = [r.data.input_id for r in records if r.kind == "item" and r.data.input_id]
            assert ids[0] == f"event:{eid}" and len(ids) == 2 and ids[1].startswith("resume:")
        elif cut in ("completed", "cancelled", "failed"):
            assert sql.execute("SELECT status FROM runs").fetchone()[0] == cut
            assert sql.execute("SELECT status FROM events").fetchone()[0] == ("failed" if cut == "failed" else "done")
            assert [r[0] for r in sql.execute("SELECT kind FROM outbox")] == {
                "completed": ["reply"],
                "cancelled": [],
                "failed": ["notice"],
            }[cut]
        elif cut in ("exhausted", "poison", "invalid"):
            assert sql.execute("SELECT status FROM events").fetchone()[0] == "failed"
            assert sql.execute("SELECT kind FROM outbox").fetchone()[0] == "notice"
        else:
            assert tuple(sql.execute("SELECT status,attempts,run_id FROM events").fetchone()) == ("pending", 1, None)
    finally:
        await b.close()
