"""sessions 与 session_queue。"""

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
        sa.Column("projected_seq", sa.Integer(), nullable=False),
        sa.Column("writer_open", sa.Boolean(), server_default=sa.false(), nullable=False),
        sa.PrimaryKeyConstraint("id", name="pk_sessions"),
    )
    op.create_index("ix_sessions_updated", "sessions", [sa.text("updated_at DESC"), sa.text("id DESC")])
    op.create_index("ix_sessions_cwd_updated", "sessions", ["cwd", sa.text("updated_at DESC"), sa.text("id DESC")])
    op.create_table(
        "session_queue",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("session_id", sa.String(32), nullable=False),
        sa.Column("input_id", sa.String(128), nullable=False),
        sa.Column("digest", sa.String(64), nullable=False),
        sa.Column("item", sa.Text(), nullable=True),
        sa.Column("delivered_seq", sa.Integer(), nullable=True),
        sa.ForeignKeyConstraint(
            ["session_id"], ["sessions.id"], name="fk_session_queue_session_id_sessions", ondelete="CASCADE"
        ),
        sa.PrimaryKeyConstraint("id", name="pk_session_queue"),
        sa.UniqueConstraint("session_id", "input_id", name="uq_session_queue_session_id_input_id"),
    )
    op.create_index(
        "ix_session_queue_pending",
        "session_queue",
        ["session_id", "id"],
        sqlite_where=sa.text("delivered_seq IS NULL"),
    )
