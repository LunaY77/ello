"""core/database.py 引擎、EventBus、Wave 1B 路径探测与 v2_database shim 单元测试。"""

from __future__ import annotations

import importlib
import sys
from pathlib import Path
from types import ModuleType

import pytest
from sqlalchemy import text
from sqlalchemy.orm import DeclarativeBase

from ello.core.database import (
    ChangeEvent,
    Database,
    EventBus,
    SlowTransactionError,
    UnitOfWork,
    resolve_alembic_ini_path,
    resolve_orm_base,
    run_alembic_upgrade,
)
from ello.db import v2_database


def test_v2_database_shim_reexports_identical_core_types() -> None:
    assert v2_database.V2Database is Database
    assert v2_database.V2UnitOfWork is UnitOfWork
    assert v2_database.V2EventBus is EventBus
    assert v2_database.V2ChangeEvent is ChangeEvent
    assert v2_database.SlowTransactionError is SlowTransactionError
    assert v2_database._run_v2_alembic_upgrade is run_alembic_upgrade


def test_resolve_alembic_ini_path_prefers_migrations_and_falls_back(tmp_path: Path) -> None:
    db_ini = tmp_path / "db" / "v2_alembic.ini"
    db_ini.parent.mkdir(parents=True)
    db_ini.write_text("[alembic]\n", encoding="utf-8")

    # 仅存在 db/v2_alembic.ini 时平滑回退
    assert resolve_alembic_ini_path(package_root=tmp_path) == db_ini

    # 合入 migrations/alembic.ini 后优先使用新路径
    mig_ini = tmp_path / "migrations" / "alembic.ini"
    mig_ini.parent.mkdir(parents=True)
    mig_ini.write_text("[alembic]\n", encoding="utf-8")
    assert resolve_alembic_ini_path(package_root=tmp_path) == mig_ini

    # 两者均不存在时明确报错
    empty = tmp_path / "empty"
    empty.mkdir()
    with pytest.raises(FileNotFoundError):
        resolve_alembic_ini_path(package_root=empty)


def test_resolve_orm_base_prefers_ello_models_base_and_falls_back(monkeypatch: pytest.MonkeyPatch) -> None:
    # 当前仓库尚无 ello.models.base 时优雅回退到 V2Base
    fallback_base = resolve_orm_base()
    assert issubclass(fallback_base, DeclarativeBase)

    class _FakeBase(DeclarativeBase):
        pass

    fake_pkg = ModuleType("ello.models")
    fake_base_mod = ModuleType("ello.models.base")
    fake_base_mod.Base = _FakeBase  # type: ignore[attr-defined]
    monkeypatch.setitem(sys.modules, "ello.models", fake_pkg)
    monkeypatch.setitem(sys.modules, "ello.models.base", fake_base_mod)

    original_import = importlib.import_module

    def _patched_import(name: str, package: str | None = None) -> ModuleType:
        if name == "ello.models.base":
            return fake_base_mod
        return original_import(name, package)

    monkeypatch.setattr(importlib, "import_module", _patched_import)
    assert resolve_orm_base() is _FakeBase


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
