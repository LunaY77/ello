# pyright: strict
"""增量迁移：移除多 Bot 群聊三张表，新增轻量 `bot_folders` 表与 `bots.(folder_id, folder_position)`。

Revision ID: 0008_bot_folders_replace_bot_groups
Revises: 0007_unify_bot_single_name
Create Date: 2026-12-12 00:00:00.000000
"""

from __future__ import annotations

from collections.abc import Generator, Sequence
from contextlib import contextmanager

import sqlalchemy as sa
from alembic import op

revision: str = "0008_bot_folders_replace_bot_groups"
down_revision: str | Sequence[str] | None = "0007_unify_bot_single_name"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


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
    """删除群聊三张表并新增 `bot_folders` 表与 `bots.(folder_id, folder_position)` 列。"""
    if op.get_context().as_sql:
        op.execute("DROP TABLE IF EXISTS bot_group_messages")
        op.execute("DROP TABLE IF EXISTS bot_group_members")
        op.execute("DROP TABLE IF EXISTS bot_groups")
        op.execute(
            "CREATE TABLE bot_folders ("
            "id TEXT PRIMARY KEY, "
            "name TEXT NOT NULL CONSTRAINT ck_bot_folders_name_length CHECK (length(trim(name)) BETWEEN 1 AND 64), "
            "position INTEGER NOT NULL DEFAULT 0 CONSTRAINT ck_bot_folders_position CHECK (position >= 0), "
            "revision INTEGER NOT NULL DEFAULT 1, "
            "created_at TEXT NOT NULL, "
            "updated_at TEXT NOT NULL"
            ")"
        )
        op.execute("CREATE INDEX idx_bot_folders_position ON bot_folders (position ASC, created_at ASC, id ASC)")
        op.execute("ALTER TABLE bots ADD COLUMN folder_id TEXT NULL REFERENCES bot_folders(id) ON DELETE SET NULL")
        op.execute(
            "ALTER TABLE bots ADD COLUMN folder_position INTEGER NOT NULL DEFAULT 0 "
            "CONSTRAINT ck_bots_folder_position CHECK (folder_position >= 0)"
        )
        op.execute("CREATE INDEX idx_bots_folder ON bots (folder_id, folder_position ASC)")
        return

    # 1. 按外键依赖逆序删除群聊三张表及其索引
    op.drop_index("idx_bot_group_messages_group_created", table_name="bot_group_messages")
    op.drop_table("bot_group_messages")
    op.drop_index("idx_bot_group_members_bot", table_name="bot_group_members")
    op.drop_index("idx_bot_group_members_group_pos", table_name="bot_group_members")
    op.drop_table("bot_group_members")
    op.drop_index("idx_bot_groups_activity", table_name="bot_groups")
    op.drop_table("bot_groups")

    # 2. 新建轻量单层 bot_folders 表
    op.create_table(
        "bot_folders",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("name", sa.Text(), nullable=False),
        sa.Column("position", sa.Integer(), server_default="0", nullable=False),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint("length(trim(name)) BETWEEN 1 AND 64", name="ck_bot_folders_name_length"),
        sa.CheckConstraint("position >= 0", name="ck_bot_folders_position"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_bot_folders_position",
        "bot_folders",
        [sa.text("position ASC"), sa.text("created_at ASC"), sa.text("id ASC")],
        unique=False,
    )

    # 3. 通过 SQLite batch rebuild 扩展 bots 表，确保外键 ON DELETE SET NULL、约束与列序同 ORM 元数据严格一致
    conn = op.get_bind()
    with (
        _temporarily_disable_sqlite_foreign_keys(conn),
        op.batch_alter_table("bots", recreate="always") as batch_op,
    ):
        batch_op.add_column(
            sa.Column("folder_id", sa.Text(), nullable=True),
            insert_after="soul_revision",
            insert_before="revision",
        )
        batch_op.add_column(
            sa.Column("folder_position", sa.Integer(), server_default="0", nullable=False),
            insert_after="folder_id",
            insert_before="revision",
        )
        batch_op.create_foreign_key(
            "fk_bots_folder_id_bot_folders",
            "bot_folders",
            ["folder_id"],
            ["id"],
            ondelete="SET NULL",
        )
        batch_op.create_check_constraint("ck_bots_folder_position", "folder_position >= 0")

    op.create_index("idx_bots_folder", "bots", ["folder_id", sa.text("folder_position ASC")], unique=False)


def downgrade() -> None:
    """回滚 `bot_folders` 与 `bots.(folder_id, folder_position)`，并恢复群聊三张表结构。"""
    if op.get_context().as_sql:
        op.execute("DROP INDEX IF EXISTS idx_bots_folder")
        op.execute("ALTER TABLE bots DROP COLUMN folder_position")
        op.execute("ALTER TABLE bots DROP COLUMN folder_id")
        op.execute("DROP INDEX IF EXISTS idx_bot_folders_position")
        op.execute("DROP TABLE IF EXISTS bot_folders")
    else:
        # 1. 移除 bots 表中的文件夹外键列与索引
        op.drop_index("idx_bots_folder", table_name="bots")
        conn = op.get_bind()
        with (
            _temporarily_disable_sqlite_foreign_keys(conn),
            op.batch_alter_table("bots", recreate="always") as batch_op,
        ):
            batch_op.drop_constraint("fk_bots_folder_id_bot_folders", type_="foreignkey")
            batch_op.drop_constraint("ck_bots_folder_position", type_="check")
            batch_op.drop_column("folder_position")
            batch_op.drop_column("folder_id")

        # 2. 删除 bot_folders 表
        op.drop_index("idx_bot_folders_position", table_name="bot_folders")
        op.drop_table("bot_folders")

    # 3. 恢复 0004 群聊三张空表（在线与离线 --sql 共用，确保 upgrade/downgrade 严格对称可逆）
    op.create_table(
        "bot_groups",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("name", sa.Text(), nullable=False),
        sa.Column("reply_policy_kind", sa.Text(), server_default="bot", nullable=False),
        sa.Column("reply_policy_bot_id", sa.Text(), nullable=True),
        sa.Column("muted", sa.Integer(), server_default="0", nullable=False),
        sa.Column("unread", sa.Integer(), server_default="0", nullable=False),
        sa.Column("last_message_at", sa.Text(), nullable=True),
        sa.Column("revision", sa.Integer(), server_default="1", nullable=False),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint(
            "reply_policy_kind IN ('bot', 'all', 'mentioned_only')",
            name="ck_bot_groups_reply_policy_kind",
        ),
        sa.CheckConstraint("muted IN (0, 1)", name="ck_bot_groups_muted"),
        sa.CheckConstraint("unread IN (0, 1)", name="ck_bot_groups_unread"),
        sa.ForeignKeyConstraint(["reply_policy_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_bot_groups_activity",
        "bot_groups",
        [sa.text("last_message_at DESC"), sa.text("updated_at DESC"), sa.text("id DESC")],
        unique=False,
    )

    op.create_table(
        "bot_group_members",
        sa.Column("group_id", sa.Text(), nullable=False),
        sa.Column("bot_id", sa.Text(), nullable=False),
        sa.Column("position", sa.Integer(), server_default="0", nullable=False),
        sa.Column("joined_at", sa.Text(), nullable=False),
        sa.CheckConstraint("position >= 0", name="ck_bot_group_members_position"),
        sa.ForeignKeyConstraint(["group_id"], ["bot_groups.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["bot_id"], ["bots.id"], ondelete="CASCADE"),
        sa.PrimaryKeyConstraint("group_id", "bot_id"),
    )
    op.create_index(
        "idx_bot_group_members_group_pos",
        "bot_group_members",
        ["group_id", sa.text("position ASC"), sa.text("joined_at ASC")],
        unique=False,
    )
    op.create_index(
        "idx_bot_group_members_bot",
        "bot_group_members",
        ["bot_id"],
        unique=False,
    )

    op.create_table(
        "bot_group_messages",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("group_id", sa.Text(), nullable=False),
        sa.Column("sender_kind", sa.Text(), nullable=False),
        sa.Column("sender_bot_id", sa.Text(), nullable=True),
        sa.Column("sender_name", sa.Text(), nullable=False),
        sa.Column("content", sa.Text(), nullable=False),
        sa.Column("reply_policy_json", sa.Text(), nullable=True),
        sa.Column("mentioned_bot_ids_json", sa.Text(), server_default="[]", nullable=False),
        sa.Column("status", sa.Text(), server_default="completed", nullable=False),
        sa.Column("error_message", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.CheckConstraint("sender_kind IN ('user', 'bot')", name="ck_bot_group_messages_sender_kind"),
        sa.CheckConstraint(
            "status IN ('pending', 'streaming', 'completed', 'failed')",
            name="ck_bot_group_messages_status",
        ),
        sa.ForeignKeyConstraint(["group_id"], ["bot_groups.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["sender_bot_id"], ["bots.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_bot_group_messages_group_created",
        "bot_group_messages",
        ["group_id", sa.text("created_at ASC"), sa.text("id ASC")],
        unique=False,
    )
