"""验证按领域拆分的 ORM 模型注册与 `0001_initial` 基线迁移一致性。"""

from __future__ import annotations

import importlib.util
import re
import sqlite3
from pathlib import Path
from typing import Any

import pytest
import sqlalchemy as sa
from alembic import command
from alembic.autogenerate import compare_metadata
from alembic.config import Config as AlembicConfig
from alembic.runtime.migration import MigrationContext
from alembic.script import ScriptDirectory
from sqlalchemy import create_engine, event, text
from sqlalchemy.exc import IntegrityError

import ello.models as models_pkg
from ello.migrations import ALEMBIC_INI_PATH
from ello.models import (
    BROWSER_RESERVED_TABLES,
    CORE_BUSINESS_TABLES,
    RESERVED_TABLE_PREFIXES,
    SYSTEM_TABLES,
    TABLE_NAMES,
    Base,
)
from ello.models import bot as bot_models
from ello.models import bot_folder as bot_folder_models
from ello.models import browser as browser_models
from ello.models import connector as connector_models
from ello.models import device as device_models
from ello.models import enums as enums_mod
from ello.models import github as github_models
from ello.models import inbox as inbox_models
from ello.models import session as session_models
from ello.models import swarm as swarm_models
from ello.models import system as system_models
from ello.models import work_item as work_item_models
from ello.models import workflow as workflow_models
from ello.models import workspace as workspace_models


def _make_sqlite_engine(db_path: Path) -> sa.Engine:
    engine = create_engine(f"sqlite:///{db_path}")

    @event.listens_for(engine, "connect")
    def _set_fk_pragma(dbapi_conn: sqlite3.Connection, _record: Any) -> None:
        cursor = dbapi_conn.cursor()
        cursor.execute("PRAGMA foreign_keys = ON")
        cursor.close()

    return engine


def _inspect_sqlite_schema(conn: sa.Connection) -> dict[str, dict[str, Any]]:
    tables = sorted(
        str(row[0])
        for row in conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'")).all()
        if not str(row[0]).startswith("sqlite_") and str(row[0]) != "alembic_version"
    )
    snapshot: dict[str, dict[str, Any]] = {}
    for table in tables:
        columns = [
            (str(r[1]), str(r[2]).upper(), int(r[3]), r[4], int(r[5]))
            for r in conn.execute(text(f"PRAGMA table_info({table})")).all()
        ]
        fks = sorted(
            (str(r[2]), str(r[3]), str(r[4]), str(r[5]).upper(), str(r[6]).upper())
            for r in conn.execute(text(f"PRAGMA foreign_key_list({table})")).all()
        )
        named_indexes: dict[str, tuple[int, int, tuple[str, ...], str]] = {}
        unique_constraints: set[tuple[str, ...]] = set()
        for idx in conn.execute(text(f"PRAGMA index_list({table})")).all():
            idx_name = str(idx[1])
            is_unique = int(idx[2])
            origin = str(idx[3])
            is_partial = int(idx[4])
            idx_cols = tuple(
                str(c[2]) if c[2] is not None else "<expr>"
                for c in conn.execute(text(f"PRAGMA index_info({idx_name})")).all()
            )
            if origin == "u":
                unique_constraints.add(idx_cols)
            elif origin == "c":
                sql_row = conn.execute(
                    text("SELECT sql FROM sqlite_master WHERE type='index' AND name=:name"),
                    {"name": idx_name},
                ).scalar_one_or_none()
                normalized_sql = " ".join(str(sql_row or "").split())
                named_indexes[idx_name] = (is_unique, is_partial, idx_cols, normalized_sql)

        table_sql = str(
            conn.execute(
                text("SELECT sql FROM sqlite_master WHERE type='table' AND name=:name"),
                {"name": table},
            ).scalar_one()
        )
        check_constraints = sorted(
            " ".join(match.split())
            for match in re.findall(r"CONSTRAINT\s+\w+\s+CHECK\s*\([^)]+\)", table_sql, flags=re.IGNORECASE)
        )
        snapshot[table] = {
            "columns": columns,
            "fks": fks,
            "unique_constraints": sorted(unique_constraints),
            "check_constraints": check_constraints,
            "named_indexes": named_indexes,
            "has_autoincrement": "AUTOINCREMENT" in table_sql.upper(),
        }
    return snapshot


def test_domain_models_register_all_29_tables_without_v2_symbols() -> None:
    """导入 `ello.models` 即自动注册全部 43 张表，且无任何 `v2` 命名残留。"""
    assert len(CORE_BUSINESS_TABLES) == 37
    assert len(BROWSER_RESERVED_TABLES) == 3
    assert len(SYSTEM_TABLES) == 3
    assert len(TABLE_NAMES) == 43
    assert set(Base.metadata.tables.keys()) == set(TABLE_NAMES)

    for table_name in TABLE_NAMES:
        assert not table_name.startswith(RESERVED_TABLE_PREFIXES)

    domain_expected: dict[Any, set[str]] = {
        bot_models: {"BotRow", "BotProjectRow", "MemoryTidyRunRow"},
        bot_folder_models: {"BotFolderRow"},
        session_models: {
            "SessionRow",
            "SessionNodeRow",
            "SessionRewindRow",
            "SessionHarnessThreadRow",
            "RunRow",
            "RunQueueItemRow",
        },
        workspace_models: {"ProjectRow", "WorktreeRow", "WorktreeLeaseRow", "RetiredWorktreeNameRow", "CodeCommentRow"},
        inbox_models: {"InboxItemRow"},
        connector_models: {
            "ConnectorRow",
            "ConnectorWhitelistRow",
            "ConnectorBotAclRow",
            "ConnectorRouteRow",
            "OutboxItemRow",
        },
        workflow_models: {"WorkflowRow", "WorkflowRunRow", "OnceWaitRow"},
        swarm_models: {
            "SwarmTaskRow",
            "SwarmDispatchRow",
            "VerificationReceiptRow",
            "SwarmTelemetrySummaryRow",
            "BotMessageRow",
            "MailboxDeliveryRow",
        },
        work_item_models: {"WorkItemRow", "WorkItemCommentRow", "WorkItemLinkRow", "ItemDependencyRow"},
        github_models: {"GitHubObjectSnapshotRow"},
        device_models: {"PairedDeviceRow", "PairingSessionRow"},
        browser_models: {"BrowserProfileRow", "BrowserTabRow", "PageAnnotationRow"},
        system_models: {"ChangeEventRow", "IdempotencyKeyRow", "AppSettingRow"},
    }
    all_rows: set[str] = set()
    for module, expected_names in domain_expected.items():
        assert set(module.__all__) == expected_names
        for name in expected_names:
            cls = getattr(module, name)
            assert issubclass(cls, Base)
            assert getattr(models_pkg, name) is cls
        all_rows |= expected_names
    assert len(all_rows) == 43

    for symbol in (*models_pkg.__all__, *enums_mod.__all__):
        assert "v2" not in symbol.lower(), f"Unexpected v2 symbol in ello.models: {symbol}"


def test_legacy_db_reexport_shims_removed() -> None:
    """确认 Wave 1 过渡垫片 `ello.db` 已彻底清理，所有模型统一归口 `ello.models`。"""
    assert importlib.util.find_spec("ello.db") is None
    assert Base is models_pkg.Base
    assert TABLE_NAMES == enums_mod.TABLE_NAMES
    assert RESERVED_TABLE_PREFIXES == enums_mod.RESERVED_TABLE_PREFIXES


def test_alembic_discovers_single_initial_revision() -> None:
    """迁移目录具备线性基线链 `0001_initial -> 0002_be_wave1_schema -> 0003_be_wave2_work_items` 且单一 head。"""
    assert ALEMBIC_INI_PATH.is_file()
    cfg = AlembicConfig(str(ALEMBIC_INI_PATH))
    script = ScriptDirectory.from_config(cfg)
    assert script.get_heads() == ["0010_devices_and_pairing"]
    rev0 = script.get_revision("0001_initial")
    assert rev0 is not None
    assert rev0.down_revision is None
    rev1 = script.get_revision("0002_be_wave1_schema")
    assert rev1 is not None
    assert rev1.down_revision == "0001_initial"
    rev2 = script.get_revision("0003_be_wave2_work_items")
    assert rev2 is not None
    assert rev2.down_revision == "0002_be_wave1_schema"
    rev3 = script.get_revision("0004_be_wave3_bot_groups")
    assert rev3 is not None
    assert rev3.down_revision == "0003_be_wave2_work_items"
    rev4 = script.get_revision("0005_wave0_swarm_orchestration_bleeding")
    assert rev4 is not None
    assert rev4.down_revision == "0004_be_wave3_bot_groups"
    rev5 = script.get_revision("0006_wave1_orchestration_verifier_telemetry")
    assert rev5 is not None
    assert rev5.down_revision == "0005_wave0_swarm_orchestration_bleeding"
    rev6 = script.get_revision("0007_unify_bot_single_name")
    assert rev6 is not None
    assert rev6.down_revision == "0006_wave1_orchestration_verifier_telemetry"
    rev7 = script.get_revision("0008_bot_folders_replace_bot_groups")
    assert rev7 is not None
    assert rev7.down_revision == "0007_unify_bot_single_name"
    rev8 = script.get_revision("0009_github_connector_snapshots")
    assert rev8 is not None
    assert rev8.down_revision == "0008_bot_folders_replace_bot_groups"
    rev9 = script.get_revision("0010_devices_and_pairing")
    assert rev9 is not None
    assert rev9.down_revision == "0009_github_connector_snapshots"


def test_0001_initial_matches_orm_metadata_completely(tmp_path: Path) -> None:
    """`alembic upgrade head` 建出的表结构（列、默认值、外键、索引与约束）与 `Base.metadata.create_all()` 一致。"""
    alembic_db = tmp_path / "alembic.sqlite3"
    orm_db = tmp_path / "orm.sqlite3"

    alembic_engine = _make_sqlite_engine(alembic_db)
    orm_engine = _make_sqlite_engine(orm_db)
    try:
        with alembic_engine.begin() as conn:
            cfg = AlembicConfig(str(ALEMBIC_INI_PATH))
            cfg.attributes["connection"] = conn
            command.upgrade(cfg, "head")

        with orm_engine.begin() as conn:
            Base.metadata.create_all(conn)

        with alembic_engine.connect() as alembic_conn, orm_engine.connect() as orm_conn:
            alembic_schema = _inspect_sqlite_schema(alembic_conn)
            orm_schema = _inspect_sqlite_schema(orm_conn)

            assert set(alembic_schema.keys()) == set(TABLE_NAMES)
            assert set(orm_schema.keys()) == set(TABLE_NAMES)

            for table_name in sorted(TABLE_NAMES):
                assert alembic_schema[table_name]["columns"] == orm_schema[table_name]["columns"], (
                    f"Column mismatch in {table_name}"
                )
                assert alembic_schema[table_name]["fks"] == orm_schema[table_name]["fks"], (
                    f"Foreign key mismatch in {table_name}"
                )
                assert (
                    alembic_schema[table_name]["unique_constraints"] == orm_schema[table_name]["unique_constraints"]
                ), f"Unique constraint mismatch in {table_name}"
                assert alembic_schema[table_name]["check_constraints"] == orm_schema[table_name]["check_constraints"], (
                    f"Check constraint mismatch in {table_name}"
                )
                assert alembic_schema[table_name]["named_indexes"] == orm_schema[table_name]["named_indexes"], (
                    f"Index mismatch in {table_name}"
                )
                assert alembic_schema[table_name]["has_autoincrement"] == orm_schema[table_name]["has_autoincrement"], (
                    f"Autoincrement mismatch in {table_name}"
                )

            # Alembic autogenerate 对比：除 SQLite 无法精确反射的 TextClause 排序表达式索引外应零差异，
            # 且与 Base.metadata.create_all() 建出的库具有完全一致的反射签名。
            alembic_diffs = compare_metadata(MigrationContext.configure(alembic_conn), Base.metadata)
            orm_diffs = compare_metadata(MigrationContext.configure(orm_conn), Base.metadata)
            non_index_diffs: list[object] = [
                diff
                for diff in alembic_diffs
                if not isinstance(diff, tuple) or diff[0] not in {"add_index", "remove_index"}
            ]
            assert non_index_diffs == [], f"Unexpected schema diffs: {non_index_diffs}"
            assert [(d[0], d[1].name) for d in alembic_diffs] == [(d[0], d[1].name) for d in orm_diffs]
    finally:
        alembic_engine.dispose()
        orm_engine.dispose()


def test_0001_initial_downgrade_and_reupgrade_roundtrip(tmp_path: Path) -> None:
    """全新 SQLite 可完整执行 `upgrade head -> downgrade base -> upgrade head` 且幂等。"""
    db_path = tmp_path / "roundtrip.sqlite3"
    engine = _make_sqlite_engine(db_path)
    try:
        with engine.begin() as conn:
            cfg = AlembicConfig(str(ALEMBIC_INI_PATH))
            cfg.attributes["connection"] = conn

            command.upgrade(cfg, "head")
            rev = conn.execute(text("SELECT version_num FROM alembic_version")).scalar_one()
            assert rev == "0010_devices_and_pairing"
            tables_up = {
                str(r[0])
                for r in conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'")).all()
                if not str(r[0]).startswith("sqlite_")
            }
            assert tables_up - {"alembic_version"} == set(TABLE_NAMES)

            command.downgrade(cfg, "base")
            tables_down = {
                str(r[0])
                for r in conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'")).all()
                if not str(r[0]).startswith("sqlite_")
            }
            assert tables_down == {"alembic_version"}
            remaining_indexes = [
                str(r[0])
                for r in conn.execute(
                    text("SELECT name FROM sqlite_master WHERE type='index' AND sql IS NOT NULL")
                ).all()
            ]
            assert remaining_indexes == []

            command.upgrade(cfg, "head")
            command.upgrade(cfg, "head")  # 幂等
            tables_reup = {
                str(r[0])
                for r in conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'")).all()
                if not str(r[0]).startswith("sqlite_")
            }
            assert tables_reup - {"alembic_version"} == set(TABLE_NAMES)
    finally:
        engine.dispose()


def test_0001_initial_async_online_and_offline_modes(
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
) -> None:
    """验证 `migrations/env.py` 的离线 SQL 输出模式与异步在线引擎迁移模式均可正常工作。"""
    offline_cfg = AlembicConfig(str(ALEMBIC_INI_PATH))
    offline_cfg.set_main_option("sqlalchemy.url", "sqlite+aiosqlite:///:memory:")
    command.upgrade(offline_cfg, "head", sql=True)
    rendered_sql = capsys.readouterr().out
    assert "CREATE TABLE bots" in rendered_sql
    assert "CREATE TABLE bot_messages" in rendered_sql
    assert "0001_initial" in rendered_sql

    async_db = tmp_path / "async_online.sqlite3"
    online_cfg = AlembicConfig(str(ALEMBIC_INI_PATH))
    online_cfg.set_main_option("sqlalchemy.url", f"sqlite+aiosqlite:///{async_db}")
    command.upgrade(online_cfg, "head")

    engine = _make_sqlite_engine(async_db)
    try:
        with engine.connect() as conn:
            tables = {
                str(r[0])
                for r in conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'")).all()
                if not str(r[0]).startswith("sqlite_")
            }
            assert tables - {"alembic_version"} == set(TABLE_NAMES)
    finally:
        engine.dispose()


def test_0001_initial_enforces_consolidated_constraints(tmp_path: Path) -> None:
    """验证合并后的 `runs` 状态约束、单会话活跃唯一索引以及 `session_harness_threads` 级联删除均生效。"""
    db_path = tmp_path / "constraints.sqlite3"
    engine = _make_sqlite_engine(db_path)
    ts = "2026-12-03T00:00:00Z"
    try:
        with engine.begin() as conn:
            cfg = AlembicConfig(str(ALEMBIC_INI_PATH))
            cfg.attributes["connection"] = conn
            command.upgrade(cfg, "head")

            conn.execute(
                text(
                    "INSERT INTO bots (id, name, name_key, created_at, updated_at) "
                    "VALUES ('bot_1', 'Coder', 'coder', :ts, :ts)"
                ),
                {"ts": ts},
            )
            conn.execute(
                text(
                    "INSERT INTO sessions (id, session_kind, bot_id, harness_id, created_at, updated_at) "
                    "VALUES ('sess_1', 'home', 'bot_1', 'native', :ts, :ts)"
                ),
                {"ts": ts},
            )
            conn.execute(
                text(
                    "INSERT INTO session_harness_threads (session_id, harness_id, native_ref, updated_at) "
                    "VALUES ('sess_1', 'claude', 'thr_1', :ts)"
                ),
                {"ts": ts},
            )
            conn.execute(
                text(
                    "INSERT INTO runs (id, session_id, bot_id, harness_id, status, trigger_kind, created_at) "
                    "VALUES ('run_1', 'sess_1', 'bot_1', 'native', 'waiting_for_peer', 'mailbox_wake', :ts)"
                ),
                {"ts": ts},
            )

            with pytest.raises(IntegrityError), conn.begin_nested():
                conn.execute(
                    text(
                        "INSERT INTO runs (id, session_id, bot_id, harness_id, status, trigger_kind, created_at) "
                        "VALUES ('run_2', 'sess_1', 'bot_1', 'native', 'running', 'user', :ts)"
                    ),
                    {"ts": ts},
                )

            with pytest.raises(IntegrityError), conn.begin_nested():
                conn.execute(
                    text(
                        "INSERT INTO runs (id, session_id, bot_id, harness_id, status, trigger_kind, created_at) "
                        "VALUES ('run_bad', 'sess_1', 'bot_1', 'native', 'invalid_state', 'user', :ts)"
                    ),
                    {"ts": ts},
                )

            conn.execute(text("DELETE FROM sessions WHERE id = 'sess_1'"))
            remaining_threads = conn.execute(text("SELECT COUNT(*) FROM session_harness_threads")).scalar_one()
            assert remaining_threads == 0
    finally:
        engine.dispose()


def test_0008_upgrade_downgrade_and_on_delete_set_null(tmp_path: Path) -> None:
    """验证 0008 迁移删除旧群聊表、保留既有 Bot，并由 SQLite `ON DELETE SET NULL` 保障删文件夹零删 Bot。"""
    db_path = tmp_path / "m0008.sqlite3"
    engine = _make_sqlite_engine(db_path)
    ts = "2026-12-12T00:00:00Z"
    try:
        with engine.begin() as conn:
            cfg = AlembicConfig(str(ALEMBIC_INI_PATH))
            cfg.attributes["connection"] = conn

            command.upgrade(cfg, "0007_unify_bot_single_name")
            conn.execute(
                text(
                    "INSERT INTO bots (id, name, name_key, created_at, updated_at) "
                    "VALUES ('bot_keep', 'Lead', 'lead', :ts, :ts)"
                ),
                {"ts": ts},
            )
            conn.execute(
                text("INSERT INTO bot_groups (id, name, created_at, updated_at) VALUES ('bgrp_1', 'Old', :ts, :ts)"),
                {"ts": ts},
            )
            conn.execute(
                text(
                    "INSERT INTO bot_group_members (group_id, bot_id, position, joined_at) "
                    "VALUES ('bgrp_1', 'bot_keep', 0, :ts)"
                ),
                {"ts": ts},
            )

            command.upgrade(cfg, "0008_bot_folders_replace_bot_groups")
            tables_after = {
                str(r[0])
                for r in conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'")).all()
                if not str(r[0]).startswith("sqlite_")
            }
            assert "bot_groups" not in tables_after
            assert "bot_group_members" not in tables_after
            assert "bot_group_messages" not in tables_after
            assert "bot_folders" in tables_after

            bot_row = conn.execute(text("SELECT id, folder_id, folder_position FROM bots WHERE id = 'bot_keep'")).one()
            assert bot_row == ("bot_keep", None, 0)

            conn.execute(
                text(
                    "INSERT INTO bot_folders (id, name, position, created_at, updated_at) "
                    "VALUES ('bfld_1', 'Core', 0, :ts, :ts)"
                ),
                {"ts": ts},
            )
            conn.execute(text("UPDATE bots SET folder_id = 'bfld_1', folder_position = 2 WHERE id = 'bot_keep'"))

            # 数据库约束级验证：直接 DELETE bot_folders 只将 bots.folder_id 置空，绝不删除 Bot
            conn.execute(text("DELETE FROM bot_folders WHERE id = 'bfld_1'"))
            after_delete = conn.execute(text("SELECT id, folder_id FROM bots WHERE id = 'bot_keep'")).one()
            assert after_delete == ("bot_keep", None)

            # 可逆降级与再升级验证
            command.downgrade(cfg, "0007_unify_bot_single_name")
            tables_down = {
                str(r[0])
                for r in conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'")).all()
                if not str(r[0]).startswith("sqlite_")
            }
            assert "bot_folders" not in tables_down
            assert {"bot_groups", "bot_group_members", "bot_group_messages"} <= tables_down
            assert conn.execute(text("SELECT COUNT(*) FROM bots WHERE id = 'bot_keep'")).scalar_one() == 1

            command.upgrade(cfg, "head")
            assert conn.execute(text("SELECT COUNT(*) FROM bots WHERE id = 'bot_keep'")).scalar_one() == 1
    finally:
        engine.dispose()


def test_0010_devices_and_pairing_upgrade_downgrade_and_constraints(tmp_path: Path) -> None:
    """验证 0010 迁移建表、唯一/枚举约束、外键 `ON DELETE SET NULL` 及可逆升降级。"""
    db_path = tmp_path / "m0010.sqlite3"
    engine = _make_sqlite_engine(db_path)
    ts = "2026-12-13T00:00:00Z"
    try:
        with engine.begin() as conn:
            cfg = AlembicConfig(str(ALEMBIC_INI_PATH))
            cfg.attributes["connection"] = conn

            command.upgrade(cfg, "0009_github_connector_snapshots")
            command.upgrade(cfg, "0010_devices_and_pairing")

            conn.execute(
                text(
                    "INSERT INTO paired_devices "
                    "(id, name, role, scopes_json, token_hash, token_prefix, platform, created_at) "
                    "VALUES ('dev_1', 'Mac', 'ui_client', '[]', 'hash1', '01JAAAAA', 'macos', :ts)"
                ),
                {"ts": ts},
            )
            conn.execute(
                text(
                    "INSERT INTO pairing_sessions "
                    "(id, code_hash, role, scopes_json, transport_hint, expires_at, "
                    "consumed_at, consumed_by_device_id, created_at) "
                    "VALUES ('pair_1', 'codehash1', 'ui_client', '[]', 'direct', :ts, :ts, 'dev_1', :ts)"
                ),
                {"ts": ts},
            )

            # 唯一 code_hash 约束
            with pytest.raises(IntegrityError), conn.begin_nested():
                conn.execute(
                    text(
                        "INSERT INTO pairing_sessions "
                        "(id, code_hash, role, scopes_json, transport_hint, expires_at, created_at) "
                        "VALUES ('pair_dup', 'codehash1', 'ui_client', '[]', 'direct', :ts, :ts)"
                    ),
                    {"ts": ts},
                )

            # 非法 role / platform / transport_hint 约束
            with pytest.raises(IntegrityError), conn.begin_nested():
                conn.execute(
                    text(
                        "INSERT INTO paired_devices "
                        "(id, name, role, scopes_json, token_hash, token_prefix, platform, created_at) "
                        "VALUES ('dev_bad', 'Bad', 'superadmin', '[]', 'h', 'p', 'macos', :ts)"
                    ),
                    {"ts": ts},
                )

            # 删除设备时 pairing_sessions.consumed_by_device_id 触发 ON DELETE SET NULL
            conn.execute(text("DELETE FROM paired_devices WHERE id = 'dev_1'"))
            consumed_by = conn.execute(
                text("SELECT consumed_by_device_id FROM pairing_sessions WHERE id = 'pair_1'")
            ).scalar_one()
            assert consumed_by is None

            # 降级回 0009 并再次升至 head
            command.downgrade(cfg, "0009_github_connector_snapshots")
            tables_down = {
                str(r[0])
                for r in conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'")).all()
                if not str(r[0]).startswith("sqlite_")
            }
            assert "paired_devices" not in tables_down
            assert "pairing_sessions" not in tables_down

            command.upgrade(cfg, "head")
            tables_up = {
                str(r[0])
                for r in conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'")).all()
                if not str(r[0]).startswith("sqlite_")
            }
            assert {"paired_devices", "pairing_sessions"} <= tables_up
    finally:
        engine.dispose()
