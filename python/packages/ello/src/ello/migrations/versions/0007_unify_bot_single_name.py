# pyright: strict
"""增量迁移：彻底取消 Bot `handle`/`display_name` 双字段，收敛单一 `name` 与全 Unicode 大小写不敏感唯一 `name_key`。

Revision ID: 0007_unify_bot_single_name
Revises: 0006_wave1_orchestration_verifier_telemetry
Create Date: 2026-12-12 00:00:00.000000
"""

from __future__ import annotations

import re
import unicodedata
from collections.abc import Generator, Sequence
from contextlib import contextmanager

import sqlalchemy as sa
from alembic import op

revision: str = "0007_unify_bot_single_name"
down_revision: str | Sequence[str] | None = "0006_wave1_orchestration_verifier_telemetry"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None

_FORBIDDEN_NAME_CHARS: frozenset[str] = frozenset({"@", "/", "\\", "`", "[", "]", "<", ">"})
_HORIZONTAL_WS_RE = re.compile(r"[ \t\u00a0]+")
_DOWNGRADE_HANDLE_CLEAN_RE = re.compile(r"[^a-z0-9-]+")
_DOWNGRADE_MULTI_DASH_RE = re.compile(r"-{2,}")


def _sanitize_migration_name(raw: str | None) -> str:
    if not raw:
        return ""
    normalized = unicodedata.normalize("NFC", raw).strip().lstrip("@")
    chars: list[str] = []
    for ch in normalized:
        if ch in (" ", "\t", "\u00a0"):
            chars.append(" ")
            continue
        category = unicodedata.category(ch)
        if ch in _FORBIDDEN_NAME_CHARS or ord(ch) < 32 or category.startswith("C") or category in ("Zl", "Zp"):
            chars.append("-")
            continue
        chars.append(ch)
    collapsed = _HORIZONTAL_WS_RE.sub(" ", "".join(chars)).strip(" ")
    return collapsed[:64].strip(" ")


def _disambiguate_migrated_name(
    *,
    bot_id: str,
    raw_display_name: str | None,
    raw_handle: str | None,
    used_keys: set[str],
) -> tuple[str, str]:
    cleaned_handle = _sanitize_migration_name(raw_handle) or _sanitize_migration_name(bot_id[-12:]) or "bot"
    base_name = _sanitize_migration_name(raw_display_name) or cleaned_handle

    candidate = base_name
    if candidate.casefold() in used_keys:
        candidate = f"{base_name[:44].rstrip()} ({cleaned_handle[:16]})"
    counter = 2
    while candidate.casefold() in used_keys:
        suffix = f" ({counter})"
        candidate = f"{base_name[: 64 - len(suffix)].rstrip()}{suffix}"
        counter += 1

    key = candidate.casefold()
    used_keys.add(key)
    return candidate, key


def _disambiguate_downgrade_handle(*, bot_id: str, raw_name: str | None, used_handles: set[str]) -> str:
    ascii_slug = _DOWNGRADE_HANDLE_CLEAN_RE.sub("-", (raw_name or "").lower()).strip("-")
    ascii_slug = _DOWNGRADE_MULTI_DASH_RE.sub("-", ascii_slug)
    if len(ascii_slug) < 2:
        suffix = _DOWNGRADE_HANDLE_CLEAN_RE.sub("", bot_id[-10:].lower()) or "01"
        ascii_slug = f"bot-{suffix}"
    base = ascii_slug[:24].rstrip("-")
    if len(base) < 2:
        base = "bot-01"

    candidate = base
    counter = 2
    while candidate in used_handles:
        tag = f"-{counter}"
        trimmed = base[: 24 - len(tag)].rstrip("-")
        if not trimmed:
            trimmed = "b"
        candidate = f"{trimmed}{tag}"
        counter += 1

    used_handles.add(candidate)
    return candidate


def _set_sqlite_foreign_keys(conn: sa.Connection, *, enabled: bool) -> None:
    target = 1 if enabled else 0
    word = "ON" if enabled else "OFF"
    conn.exec_driver_sql(f"PRAGMA foreign_keys = {word}")
    current = int(conn.exec_driver_sql("PRAGMA foreign_keys").scalar_one())
    if current == target:
        return
    conn.exec_driver_sql("COMMIT")
    conn.exec_driver_sql(f"PRAGMA foreign_keys = {word}")
    conn.exec_driver_sql("BEGIN")


@contextmanager
def _temporarily_disable_sqlite_foreign_keys(conn: sa.Connection) -> Generator[None]:
    if conn.dialect.name != "sqlite":
        yield
        return
    fk_was_on = bool(conn.exec_driver_sql("PRAGMA foreign_keys").scalar_one())
    if fk_was_on:
        _set_sqlite_foreign_keys(conn, enabled=False)
    try:
        yield
    finally:
        if fk_was_on:
            _set_sqlite_foreign_keys(conn, enabled=True)


def upgrade() -> None:
    """将存量 `bots.(handle, display_name)` 清洗消歧迁移至单一 `(name, name_key)` 并移除旧列。"""
    if op.get_context().as_sql:
        op.execute("ALTER TABLE bots ADD COLUMN name TEXT NOT NULL DEFAULT ''")
        op.execute("ALTER TABLE bots ADD COLUMN name_key TEXT NOT NULL DEFAULT ''")
        op.execute("ALTER TABLE bots DROP COLUMN handle")
        op.execute("ALTER TABLE bots DROP COLUMN display_name")
        op.execute("CREATE UNIQUE INDEX uq_bots_name_key ON bots (name_key)")
        return

    conn = op.get_bind()
    existing_rows = conn.execute(
        sa.text("SELECT id, handle, display_name FROM bots ORDER BY created_at ASC, id ASC")
    ).all()

    used_keys: set[str] = set()
    migrated: list[dict[str, str]] = []
    for row in existing_rows:
        bot_id = str(row[0])
        raw_handle = str(row[1]) if row[1] is not None else ""
        raw_display = str(row[2]) if row[2] is not None else ""
        name, name_key = _disambiguate_migrated_name(
            bot_id=bot_id,
            raw_display_name=raw_display,
            raw_handle=raw_handle,
            used_keys=used_keys,
        )
        migrated.append({"bot_id": bot_id, "name": name, "name_key": name_key})

    with _temporarily_disable_sqlite_foreign_keys(conn):
        with op.batch_alter_table("bots", recreate="always") as batch_op:
            batch_op.add_column(
                sa.Column("name", sa.Text(), nullable=True),
                insert_after="id",
                insert_before="role",
            )
            batch_op.add_column(
                sa.Column("name_key", sa.Text(), nullable=True),
                insert_after="name",
                insert_before="role",
            )
            batch_op.drop_column("handle")
            batch_op.drop_column("display_name")

        if migrated:
            conn.execute(
                sa.text("UPDATE bots SET name = :name, name_key = :name_key WHERE id = :bot_id"),
                migrated,
            )

        with op.batch_alter_table("bots", recreate="always") as batch_op:
            batch_op.alter_column("name", existing_type=sa.Text(), nullable=False)
            batch_op.alter_column("name_key", existing_type=sa.Text(), nullable=False)
            batch_op.create_unique_constraint("uq_bots_name_key", ["name_key"])


def downgrade() -> None:
    """回滚 `bots` 表至 `(handle, display_name)` 双列结构。"""
    if op.get_context().as_sql:
        op.execute("DROP INDEX IF EXISTS uq_bots_name_key")
        op.execute("ALTER TABLE bots ADD COLUMN handle TEXT NOT NULL DEFAULT ''")
        op.execute("ALTER TABLE bots ADD COLUMN display_name TEXT NOT NULL DEFAULT ''")
        op.execute("ALTER TABLE bots DROP COLUMN name")
        op.execute("ALTER TABLE bots DROP COLUMN name_key")
        return

    conn = op.get_bind()
    existing_rows = conn.execute(sa.text("SELECT id, name FROM bots ORDER BY created_at ASC, id ASC")).all()

    used_handles: set[str] = set()
    restored: list[dict[str, str]] = []
    for row in existing_rows:
        bot_id = str(row[0])
        raw_name = str(row[1]) if row[1] is not None else bot_id
        handle = _disambiguate_downgrade_handle(bot_id=bot_id, raw_name=raw_name, used_handles=used_handles)
        restored.append({"bot_id": bot_id, "handle": handle, "display_name": raw_name})

    with _temporarily_disable_sqlite_foreign_keys(conn):
        with op.batch_alter_table("bots", recreate="always") as batch_op:
            batch_op.drop_constraint("uq_bots_name_key", type_="unique")
            batch_op.add_column(
                sa.Column("handle", sa.Text(), nullable=True),
                insert_after="id",
                insert_before="role",
            )
            batch_op.add_column(
                sa.Column("display_name", sa.Text(), nullable=True),
                insert_after="handle",
                insert_before="role",
            )
            batch_op.drop_column("name")
            batch_op.drop_column("name_key")

        if restored:
            conn.execute(
                sa.text("UPDATE bots SET handle = :handle, display_name = :display_name WHERE id = :bot_id"),
                restored,
            )

        with op.batch_alter_table("bots", recreate="always") as batch_op:
            batch_op.alter_column("handle", existing_type=sa.Text(), nullable=False)
            batch_op.alter_column("display_name", existing_type=sa.Text(), nullable=False)
            batch_op.create_unique_constraint("uq_bots_handle", ["handle"])
