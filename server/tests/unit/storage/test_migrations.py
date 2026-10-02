"""迁移：空库升级到 head、与 schema 无差异、单一 head、重复执行、未知版本、两个进程同时迁移。"""

import sqlite3
import subprocess
import sys
from pathlib import Path

import pytest
from alembic.autogenerate import compare_metadata
from alembic.config import Config
from alembic.migration import MigrationContext
from alembic.script import ScriptDirectory
from sqlalchemy import create_engine

from ello_server.storage import migrate
from ello_server.storage.schema import metadata


def heads() -> tuple[str, ...]:
    config = Config()
    config.set_main_option("script_location", "ello_server.storage:migrations")
    return tuple(ScriptDirectory.from_config(config).get_heads())


def revision(path: Path) -> str:
    with sqlite3.connect(path) as connection:
        return connection.execute("SELECT version_num FROM alembic_version").fetchone()[0]


def test_empty_database_upgrades_to_the_single_head_matching_the_schema(tmp_path: Path) -> None:
    path = tmp_path / "new" / "state" / "ello.sqlite"
    migrate(path)
    assert heads() == (revision(path),)
    engine = create_engine(f"sqlite:///{path}")
    with engine.connect() as connection:
        assert compare_metadata(MigrationContext.configure(connection), metadata) == []
        assert connection.exec_driver_sql("PRAGMA journal_mode").scalar() == "wal"
    engine.dispose()


def test_second_migrate_is_a_no_op(db_path: Path) -> None:
    before = revision(db_path)
    migrate(db_path)
    assert revision(db_path) == before


def test_newer_database_is_rejected_with_its_path(db_path: Path) -> None:
    with sqlite3.connect(db_path) as connection:
        connection.execute("UPDATE alembic_version SET version_num = '9999'")
    with pytest.raises(ValueError, match="9999") as raised:
        migrate(db_path)
    assert str(raised.value).startswith(str(db_path))


def test_two_processes_migrate_at_once(tmp_path: Path) -> None:
    path = tmp_path / "state" / "ello.sqlite"
    code = "import sys; from pathlib import Path; from ello_server.storage import migrate; migrate(Path(sys.argv[1]))"
    processes = [subprocess.Popen([sys.executable, "-c", code, str(path)], stderr=subprocess.PIPE) for _ in range(2)]
    for process in processes:
        _, stderr = process.communicate(timeout=60)
        assert process.returncode == 0, stderr
    assert revision(path) == heads()[0]
