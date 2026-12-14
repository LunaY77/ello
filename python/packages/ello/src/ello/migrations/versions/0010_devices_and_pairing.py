# pyright: strict
"""增量迁移：新增多端配对与设备级可吊销 Token 表 `paired_devices` 和 `pairing_sessions`。

Revision ID: 0010_devices_and_pairing
Revises: 0009_github_connector_snapshots
Create Date: 2026-12-13 00:00:00.000000
"""

from __future__ import annotations

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0010_devices_and_pairing"
down_revision: str | Sequence[str] | None = "0009_github_connector_snapshots"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    """新建 `paired_devices` 与 `pairing_sessions` 表及其约束与索引。"""
    if op.get_context().as_sql:
        op.execute(
            "CREATE TABLE paired_devices ("
            "id TEXT PRIMARY KEY, "
            "name TEXT NOT NULL, "
            "role TEXT NOT NULL "
            "CONSTRAINT ck_paired_devices_role CHECK (role IN ('ui_client', 'execution_node')), "
            "scopes_json TEXT NOT NULL DEFAULT '[]', "
            "token_hash TEXT NOT NULL, "
            "token_prefix TEXT NOT NULL, "
            "platform TEXT NOT NULL "
            "CONSTRAINT ck_paired_devices_platform "
            "CHECK (platform IN ('macos', 'windows', 'linux', 'android', 'web')), "
            "public_key TEXT, "
            "host_id TEXT, "
            "created_at TEXT NOT NULL, "
            "last_seen_at TEXT, "
            "revoked_at TEXT, "
            "last_ip TEXT"
            ")"
        )
        op.execute("CREATE INDEX idx_paired_devices_revoked_at ON paired_devices (revoked_at)")
        op.execute("CREATE INDEX idx_paired_devices_role_revoked ON paired_devices (role, revoked_at)")
        op.execute("CREATE INDEX idx_paired_devices_host_id ON paired_devices (host_id)")

        op.execute(
            "CREATE TABLE pairing_sessions ("
            "id TEXT PRIMARY KEY, "
            "code_hash TEXT NOT NULL, "
            "role TEXT NOT NULL "
            "CONSTRAINT ck_pairing_sessions_role CHECK (role IN ('ui_client', 'execution_node')), "
            "label TEXT, "
            "scopes_json TEXT NOT NULL DEFAULT '[]', "
            "transport_hint TEXT NOT NULL DEFAULT 'direct' "
            "CONSTRAINT ck_pairing_sessions_transport_hint CHECK (transport_hint IN ('direct', 'relay')), "
            "expires_at TEXT NOT NULL, "
            "consumed_at TEXT, "
            "consumed_by_device_id TEXT REFERENCES paired_devices(id) ON DELETE SET NULL, "
            "created_at TEXT NOT NULL, "
            "CONSTRAINT uq_pairing_sessions_code_hash UNIQUE (code_hash)"
            ")"
        )
        op.execute("CREATE INDEX idx_pairing_sessions_expires_at ON pairing_sessions (expires_at)")
        op.execute("CREATE INDEX idx_pairing_sessions_consumed_at ON pairing_sessions (consumed_at)")
        return

    op.create_table(
        "paired_devices",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("name", sa.Text(), nullable=False),
        sa.Column("role", sa.Text(), nullable=False),
        sa.Column("scopes_json", sa.Text(), server_default="[]", nullable=False),
        sa.Column("token_hash", sa.Text(), nullable=False),
        sa.Column("token_prefix", sa.Text(), nullable=False),
        sa.Column("platform", sa.Text(), nullable=False),
        sa.Column("public_key", sa.Text(), nullable=True),
        sa.Column("host_id", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.Column("last_seen_at", sa.Text(), nullable=True),
        sa.Column("revoked_at", sa.Text(), nullable=True),
        sa.Column("last_ip", sa.Text(), nullable=True),
        sa.CheckConstraint("role IN ('ui_client', 'execution_node')", name="ck_paired_devices_role"),
        sa.CheckConstraint(
            "platform IN ('macos', 'windows', 'linux', 'android', 'web')",
            name="ck_paired_devices_platform",
        ),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("idx_paired_devices_revoked_at", "paired_devices", ["revoked_at"])
    op.create_index("idx_paired_devices_role_revoked", "paired_devices", ["role", "revoked_at"])
    op.create_index("idx_paired_devices_host_id", "paired_devices", ["host_id"])

    op.create_table(
        "pairing_sessions",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("code_hash", sa.Text(), nullable=False),
        sa.Column("role", sa.Text(), nullable=False),
        sa.Column("label", sa.Text(), nullable=True),
        sa.Column("scopes_json", sa.Text(), server_default="[]", nullable=False),
        sa.Column("transport_hint", sa.Text(), server_default="direct", nullable=False),
        sa.Column("expires_at", sa.Text(), nullable=False),
        sa.Column("consumed_at", sa.Text(), nullable=True),
        sa.Column("consumed_by_device_id", sa.Text(), nullable=True),
        sa.Column("created_at", sa.Text(), nullable=False),
        sa.CheckConstraint("role IN ('ui_client', 'execution_node')", name="ck_pairing_sessions_role"),
        sa.CheckConstraint("transport_hint IN ('direct', 'relay')", name="ck_pairing_sessions_transport_hint"),
        sa.ForeignKeyConstraint(["consumed_by_device_id"], ["paired_devices.id"], ondelete="SET NULL"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("code_hash", name="uq_pairing_sessions_code_hash"),
    )
    op.create_index("idx_pairing_sessions_expires_at", "pairing_sessions", ["expires_at"])
    op.create_index("idx_pairing_sessions_consumed_at", "pairing_sessions", ["consumed_at"])


def downgrade() -> None:
    """回滚删除 `pairing_sessions` 与 `paired_devices` 表及其索引。"""
    if op.get_context().as_sql:
        op.execute("DROP INDEX IF EXISTS idx_pairing_sessions_consumed_at")
        op.execute("DROP INDEX IF EXISTS idx_pairing_sessions_expires_at")
        op.execute("DROP TABLE IF EXISTS pairing_sessions")
        op.execute("DROP INDEX IF EXISTS idx_paired_devices_host_id")
        op.execute("DROP INDEX IF EXISTS idx_paired_devices_role_revoked")
        op.execute("DROP INDEX IF EXISTS idx_paired_devices_revoked_at")
        op.execute("DROP TABLE IF EXISTS paired_devices")
        return

    op.drop_index("idx_pairing_sessions_consumed_at", table_name="pairing_sessions")
    op.drop_index("idx_pairing_sessions_expires_at", table_name="pairing_sessions")
    op.drop_table("pairing_sessions")

    op.drop_index("idx_paired_devices_host_id", table_name="paired_devices")
    op.drop_index("idx_paired_devices_role_revoked", table_name="paired_devices")
    op.drop_index("idx_paired_devices_revoked_at", table_name="paired_devices")
    op.drop_table("paired_devices")
