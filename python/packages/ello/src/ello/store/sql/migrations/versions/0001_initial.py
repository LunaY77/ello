"""sessions、session_records 与 session_queue。"""

import sqlalchemy as sa
from alembic import op

revision = "0001"
down_revision = None
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.create_table(
        "sessions",
        sa.Column("id", sa.String(32), nullable=False),
        sa.Column("cwd", sa.Text(), nullable=False),
        sa.Column("agent", sa.Text(), nullable=False),
        sa.Column("title", sa.Text(), nullable=True),
        sa.Column("run_status", sa.String(16), nullable=True),
        sa.Column("usage", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.BigInteger(), nullable=False),
        sa.PrimaryKeyConstraint("id", name="pk_sessions"),
    )
    op.create_index("ix_sessions_updated", "sessions", [sa.text("updated_at DESC"), sa.text("id DESC")])
    op.create_index("ix_sessions_cwd_updated", "sessions", ["cwd", sa.text("updated_at DESC"), sa.text("id DESC")])
    op.create_table(
        "session_records",
        sa.Column("session_id", sa.String(32), nullable=False),
        sa.Column("seq", sa.Integer(), nullable=False),
        sa.Column("kind", sa.String(32), nullable=False),
        sa.Column("data", sa.Text(), nullable=False),
        sa.PrimaryKeyConstraint("session_id", "seq", name="pk_session_records"),
    )
    op.create_table(
        "session_queue",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("session_id", sa.String(32), nullable=False),
        sa.Column("input_id", sa.String(128), nullable=False),
        sa.Column("item", sa.Text(), nullable=False),
        sa.PrimaryKeyConstraint("id", name="pk_session_queue"),
    )
    op.create_index("uq_session_queue_session_id_input_id", "session_queue", ["session_id", "input_id"], unique=True)


def downgrade() -> None:
    op.drop_table("session_queue")
    op.drop_table("session_records")
    op.drop_index("ix_sessions_cwd_updated", table_name="sessions")
    op.drop_index("ix_sessions_updated", table_name="sessions")
    op.drop_table("sessions")
