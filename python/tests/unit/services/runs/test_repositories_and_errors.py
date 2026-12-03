# pyright: strict
"""Wave 2A 领域内聚仓储与统一 `DomainError` 异常层级单元测试。"""

from __future__ import annotations

from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest

from ello.core.database import Database
from ello.core.errors import DomainError, IdempotencyConflictError, RevisionConflictError
from ello.models import ProjectRow
from ello.services.bots import (
    BotArchivedError,
    BotDeletePolicyError,
    BotHandleConflictError,
    BotProjectRepository,
    BotRepository,
    BotServiceError,
    InvalidBotCursorError,
    InvalidBotHandleError,
)
from ello.services.memory import (
    InvalidMemoryCursorError,
    InvalidMemoryTopicError,
    InvalidPathSegmentError,
    MemoryError,
    MemoryTidyRunRepository,
    SnapshotNotFoundError,
    SymlinkNotAllowedError,
    TidyRunStateError,
)
from ello.services.runs import (
    RunQueueRepository,
    RunRepository,
    SessionOperationError,
)
from ello.services.sessions import (
    IdempotencyKeyRepository,
    SessionHarnessThreadRepository,
    SessionNodeRepository,
    SessionRepository,
    SessionRewindRepository,
)


class _StepClock:
    def __init__(self) -> None:
        self._now = datetime(2026, 12, 3, 12, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        current = self._now
        self._now = current + timedelta(seconds=1)
        return current


def test_all_domain_errors_inherit_domain_error_and_produce_envelopes() -> None:
    """所有四个领域的自定义异常均继承 `DomainError` 并序列化稳定错误信封。"""
    instances: list[DomainError] = [
        BotServiceError("bot err"),
        InvalidBotHandleError("bad handle"),
        BotHandleConflictError(handle="dup-bot"),
        BotDeletePolicyError("policy err"),
        BotArchivedError("archived"),
        InvalidBotCursorError("bad cursor"),
        MemoryError("mem err"),
        InvalidPathSegmentError("bad seg"),
        SymlinkNotAllowedError("symlink"),
        InvalidMemoryTopicError("bad topic"),
        TidyRunStateError("tidy state"),
        SnapshotNotFoundError("no snap"),
        InvalidMemoryCursorError("bad mem cursor"),
        SessionOperationError("INVALID_CURSOR", "bad sess cursor", http_status=400),
    ]
    for exc in instances:
        assert isinstance(exc, DomainError)
        env = exc.to_envelope()
        assert env["error"]["code"] == exc.public_code
        assert env["error"]["message"] == exc.message
        assert isinstance(env["error"]["retryable"], bool)
        assert isinstance(env["error"]["details"], dict)


async def test_domain_repositories_roundtrip(tmp_path: Path) -> None:
    """验证内聚迁入的 Bots、Memory、Sessions 与 Runs 仓储基本 CRUD 与乐观锁语义。"""
    db = Database(tmp_path, _StepClock(), strict_slow_tx=True)
    await db.init()
    try:
        bot_repo = BotRepository(db)
        bot_proj_repo = BotProjectRepository(db)
        tidy_repo = MemoryTidyRunRepository(db)
        sess_repo = SessionRepository(db)
        node_repo = SessionNodeRepository(db)
        rewind_repo = SessionRewindRepository(db)
        thread_repo = SessionHarnessThreadRepository(db)
        idem_repo = IdempotencyKeyRepository(db)
        run_repo = RunRepository(db)
        queue_repo = RunQueueRepository(db)

        bot = await bot_repo.create(handle="alpha-bot", display_name="Alpha")
        updated_bot = await bot_repo.update(bot.id, expected_revision=1, display_name="Alpha 2")
        assert updated_bot.revision == 2
        with pytest.raises(RevisionConflictError):
            await bot_repo.update(bot.id, expected_revision=1, display_name="Stale")

        async with db.uow() as uow:
            uow.session.add(
                ProjectRow(
                    id="proj_test_1",
                    name="demo",
                    root_path=str(tmp_path / "repo"),
                    host_id="local",
                    is_git_repo=0,
                    nested_repos_json="[]",
                    revision=1,
                    created_at=db.now(),
                    updated_at=db.now(),
                )
            )
        await bot_proj_repo.grant(bot.id, "proj_test_1", access_role="member")
        assert await bot_proj_repo.is_authorized(bot.id, "proj_test_1") is True
        assert await bot_proj_repo.revoke(bot.id, "proj_test_1") is True

        tidy = await tidy_repo.create(bot_id=bot.id, snapshot_dir="bots/x/snapshots/t1")
        finished = await tidy_repo.finish(
            tidy.id,
            status="completed",
            sessions_scanned=2,
            changes_count=1,
            diff_summary={"adds": ["ello://bots/a/memory/t"]},
            duration_ms=15,
        )
        assert finished.status == "completed"
        undone = await tidy_repo.mark_undone(tidy.id)
        assert undone.status == "undone"

        sess = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="native", title="Work")
        node = await node_repo.append(
            session_id=sess.id,
            seq=1,
            kind="item",
            byte_offset=0,
            byte_length=42,
            role="user",
        )
        assert (await node_repo.get(node.node_id)) is not None

        rewind = await rewind_repo.create(
            session_id=sess.id,
            prev_head_node_id=node.node_id,
            new_head_node_id=None,
            discarded_count=1,
        )
        assert (await rewind_repo.mark_restored(rewind.rewind_id)).restored_at is not None

        thread = await thread_repo.upsert(sess.id, "codex", native_ref="thr_1", synced_up_to_node_id=node.node_id)
        assert thread.native_ref == "thr_1"
        assert await thread_repo.delete(sess.id, "codex") is True

        await idem_repo.insert(
            idem_key="idem-1",
            method="POST",
            route="/v1/sessions",
            request_hash="abc",
            status_code=201,
            response={"id": sess.id},
        )
        hit = await idem_repo.lookup(idem_key="idem-1", method="POST", route="/v1/sessions", request_hash="abc")
        assert hit is not None
        with pytest.raises(IdempotencyConflictError):
            await idem_repo.lookup(idem_key="idem-1", method="POST", route="/v1/sessions", request_hash="other")

        run = await run_repo.create(session_id=sess.id, bot_id=bot.id, harness_id="native", trigger_kind="user")
        assert (await run_repo.get_active_for_session(sess.id)) is not None
        qitem = await queue_repo.enqueue(session_id=sess.id, input_id="inp_1", payload={"text": "hi"})
        promoted = await queue_repo.promote(qitem.id)
        assert promoted.delivery_mode == "steer"
        interrupted = await run_repo.interrupt_incomplete_runs()
        assert len(interrupted) == 1 and interrupted[0].run_id == run.id
    finally:
        await db.close()
