"""扩展 sessions.harness 约束以支持 antigravity 外部 Harness。

Revision ID: 0002_antigravity_harness
Revises: 0001_initial
Create Date: 2026-11-28 00:00:00.000000
"""

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0002_antigravity_harness"
down_revision: str | Sequence[str] | None = "0001_initial"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    with op.batch_alter_table("sessions", recreate="always") as batch_op:
        batch_op.drop_index("sessions_updated")
        batch_op.drop_constraint("ck_sessions_harness", type_="check")
        batch_op.create_check_constraint(
            "ck_sessions_harness",
            "harness IN ('native', 'claude-code', 'antigravity')",
        )
    op.create_index("sessions_updated", "sessions", [sa.text("updated_at DESC")])


def downgrade() -> None:
    with op.batch_alter_table("sessions", recreate="always") as batch_op:
        batch_op.drop_index("sessions_updated")
        batch_op.drop_constraint("ck_sessions_harness", type_="check")
        batch_op.create_check_constraint(
            "ck_sessions_harness",
            "harness IN ('native', 'claude-code')",
        )
    op.create_index("sessions_updated", "sessions", [sa.text("updated_at DESC")])
