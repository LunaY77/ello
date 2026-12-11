"""core/database.py 引擎、EventBus、models/migrations 直连绑定单元测试。"""

from __future__ import annotations

import importlib.util
from pathlib import Path

import pytest
from sqlalchemy import text

from ello.core.database import (
    ALEMBIC_INI_PATH,
    ChangeEvent,
    Database,
    EventBus,
    SlowTransactionError,
    UnitOfWork,
    run_alembic_upgrade,
)
from ello.migrations import ALEMBIC_INI_PATH as MIGRATIONS_INI_PATH
from ello.models.base import Base as ModelsBase


def test_core_database_exports_and_legacy_db_shim_removed() -> None:
    assert importlib.util.find_spec("ello.db") is None
    assert Database is not None
    assert UnitOfWork is not None
    assert EventBus is not None
    assert ChangeEvent is not None
    assert SlowTransactionError is not None
    assert callable(run_alembic_upgrade)


def test_core_database_decoupled_from_models_and_binds_migrations_ini() -> None:
    assert ModelsBase is not None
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
            assert rev == "0006_wave1_orchestration_verifier_telemetry"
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
