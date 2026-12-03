"""core/database.py 引擎、EventBus、models/migrations 直连绑定与 v2_database shim 单元测试。"""

from __future__ import annotations

from pathlib import Path

import pytest
from sqlalchemy import text

from ello.core.database import (
    ALEMBIC_INI_PATH,
    Base,
    ChangeEvent,
    Database,
    EventBus,
    SlowTransactionError,
    UnitOfWork,
    run_alembic_upgrade,
)
from ello.db import v2_database
from ello.migrations import ALEMBIC_INI_PATH as MIGRATIONS_INI_PATH
from ello.models.base import Base as ModelsBase


def test_v2_database_shim_reexports_identical_core_types() -> None:
    assert v2_database.V2Database is Database
    assert v2_database.V2UnitOfWork is UnitOfWork
    assert v2_database.V2EventBus is EventBus
    assert v2_database.V2ChangeEvent is ChangeEvent
    assert v2_database.SlowTransactionError is SlowTransactionError
    assert v2_database._run_v2_alembic_upgrade is run_alembic_upgrade


def test_core_database_binds_directly_to_models_base_and_migrations_ini() -> None:
    assert Base is ModelsBase
    assert ALEMBIC_INI_PATH == MIGRATIONS_INI_PATH
    assert ALEMBIC_INI_PATH.is_file()
    assert ALEMBIC_INI_PATH.parts[-2:] == ("migrations", "alembic.ini")


async def test_database_uow_event_bus_and_slow_tx_guard(tmp_path: Path) -> None:
    ticks = iter([10.0, 10.25])
    slow_recorded: list[float] = []
    db = Database(
        tmp_path,
        slow_tx_threshold_ms=50.0,
        strict_slow_tx=True,
        on_slow_tx=slow_recorded.append,
        monotonic=lambda: next(ticks),
    )
    try:
        await db.init()
        with db.event_bus.subscribe() as queue:
            with pytest.raises(SlowTransactionError) as exc_info:
                async with db.uow() as uow:
                    uow.track("bot", "created", "bot_1", scope={"bot_id": "bot_1"}, revision=1, patch={"ok": True})

            assert exc_info.value.duration_ms >= 200.0
            assert db.slow_tx_count == 1
            assert len(slow_recorded) == 1

            event = queue.get_nowait()
            assert event.entity == "bot"
            assert event.action == "created"
            assert event.entity_id == "bot_1"
            assert event.seq >= 1

        async with db.read_session() as session:
            count = (await session.execute(text("SELECT COUNT(*) FROM change_events"))).scalar_one()
            assert count == 1
            rev = (await session.execute(text("SELECT version_num FROM alembic_version"))).scalar_one()
            assert rev == "0001_initial"
    finally:
        await db.close()


async def test_event_bus_drops_oldest_when_queue_full() -> None:
    bus = EventBus()
    with bus.subscribe() as queue:
        events = [
            ChangeEvent(
                seq=idx,
                entity="session",
                action="updated",
                entity_id=f"sess_{idx}",
                scope={},
                revision=idx,
                patch=None,
                created_at="2026-01-01T00:00:00.000Z",
            )
            for idx in range(1, 520)
        ]
        bus.publish(events)
        first = queue.get_nowait()
        assert first.seq > 1
