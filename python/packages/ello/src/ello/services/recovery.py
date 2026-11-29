"""启动前从只读记录恢复控制面；不凭内存队列推断交付。"""

from datetime import timedelta

from loguru import logger

from ello.db import Run, utc
from ello.harness import HarnessResult
from ello.harness.process import stop_orphan
from ello.repositories import ChangeRepository, EventRepository, RunRepository, SessionRepository
from ello_agent import UsageTotals
from ello_agent.errors import SessionInvalidError
from ello_agent.messages import AssistantMessageItem
from ello_agent.session import MessageRecord, RunEndedRecord, SessionRecord

from .boundary import process_env
from .worker import Worker, external_binary, should_force_finish


async def recover(worker: Worker, maximum: int) -> None:
    """在启动阶段对账未结束的运行、退回未交付事件并清理过期变更流水。"""
    db = worker.db
    runs = RunRepository(db)
    events = EventRepository(db)
    sessions = SessionRepository(db)
    changes = ChangeRepository(db)

    path = process_env(db.home, worker.config, "workspace", known=worker.credentials).get("PATH", "")
    snapshots: list[tuple[Run, list[SessionRecord] | None]] = []
    for run in await runs.list_running():
        binary = external_binary(worker.config, run.harness, path)
        if binary is not None:
            await stop_orphan(
                run.harness_pid,
                binary,
                run_id=run.id,
                path=path,
            )
        try:
            records = await worker.records(run.session_id)
        except SessionInvalidError:
            records = None
        snapshots.append((run, records))

    resumes: list[tuple[str, str]] = []
    async with db.uow() as uow:
        await changes.prune_before(utc(db.clock() - timedelta(days=7)))
        for run, records in snapshots:
            rid, sid = run.id, run.session_id
            external = run.harness != "native"
            sess = await sessions.get(sid)
            ref = sess.harness_ref if external and sess is not None else sid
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
                await worker.finish(
                    sid,
                    rid,
                    result,
                    seen,
                    force=should_force_finish(result, records or (), rid, external=external),
                )
                continue

            await runs.mark_interrupted(rid)
            logger.warning("恢复中断运行 session_id={} run_id={} external={}", sid, rid, external)
            failed = False
            resume: str | None = None
            batch = await events.list_claimed_for_run(rid)
            unsafe = (
                external
                and (run.harness_pid is not None or bool(run.resumed_from))
                and (not ref or any(f"event:{e.id}" not in seen for e in batch))
            )
            for e in batch:
                delivered = f"event:{e.id}" in seen
                if delivered and not unsafe and run.attempt < maximum:
                    if resume is None:
                        resume = await worker.create_run(sid, run.attempt + 1, rid)
                        resumes.append((sid, resume))
                    await events.reassign_run(e.id, resume)
                    if e.kind == "owner.message":
                        await runs.set_attended(resume)
                else:
                    attempts = e.attempts + int(not delivered)
                    terminal = unsafe or records is None or delivered or attempts > maximum
                    failed |= terminal and e.kind != "delegation.task"
                    if terminal:
                        await worker.receipt(
                            e,
                            rid,
                            HarnessResult(
                                "failed",
                                None,
                                ref,
                                UsageTotals(),
                                "B2201",
                                "服务重启，分派无法续接，任务可能已部分执行",
                            ),
                        )
                    await events.update_status(
                        e.id,
                        status="failed" if terminal else "pending",
                        run_id=rid if terminal else None,
                        attempts=attempts,
                        error="恢复失败" if terminal else None,
                    )
            if failed:
                preferred = next((e.source for e in reversed(batch) if e.kind == "owner.message"), None)
                await worker.outbox.put(
                    session_id=sid,
                    run_id=rid,
                    channel=worker.outbox.default_channel(preferred=preferred),
                    kind="notice",
                    text="上次任务执行中断，未能完成。",
                    idem_key=f"notice:{rid}:interrupted",
                )
            uow.track("session", sid)
        await events.requeue_orphaned(maximum)
        if await runs.count_running_facade() > 1:
            raise ValueError("主助手通道存在多个待续跑任务")
    for sid, rid in resumes:
        await worker.launch(sid, rid, [], resume=True)
