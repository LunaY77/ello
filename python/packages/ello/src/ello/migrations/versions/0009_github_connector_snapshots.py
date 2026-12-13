# pyright: strict
"""增量迁移：扩展 `projects.gh_account_json` 并新建 `github_object_snapshots` 实时快照表。

Revision ID: 0009_github_connector_snapshots
Revises: 0008_bot_folders_replace_bot_groups
Create Date: 2026-12-13 00:00:00.000000
"""

from __future__ import annotations

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0009_github_connector_snapshots"
down_revision: str | Sequence[str] | None = "0008_bot_folders_replace_bot_groups"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    """为 `projects` 添加 `gh_account_json` 可选列，并新建 `github_object_snapshots` 表及索引。"""
    if op.get_context().as_sql:
        op.execute("ALTER TABLE projects ADD COLUMN gh_account_json TEXT")
        op.execute(
            "CREATE TABLE github_object_snapshots ("
            "id TEXT PRIMARY KEY, "
            "host TEXT NOT NULL DEFAULT 'github.com', "
            "owner TEXT NOT NULL, "
            "repo TEXT NOT NULL, "
            "kind TEXT NOT NULL DEFAULT 'pr' "
            "CONSTRAINT ck_github_object_snapshots_kind CHECK (kind IN ('pr', 'issue')), "
            "number INTEGER NOT NULL "
            "CONSTRAINT ck_github_object_snapshots_number CHECK (number >= 1), "
            "title TEXT NOT NULL DEFAULT '', "
            "url TEXT NOT NULL DEFAULT '', "
            "state TEXT NOT NULL DEFAULT 'open' "
            "CONSTRAINT ck_github_object_snapshots_state CHECK (state IN ('draft', 'open', 'merged', 'closed')), "
            "mergeable TEXT NOT NULL DEFAULT 'unknown' "
            "CONSTRAINT ck_github_object_snapshots_mergeable "
            "CHECK (mergeable IN ('mergeable', 'conflicted', 'unknown')), "
            "ci_status TEXT NOT NULL DEFAULT 'pending' "
            "CONSTRAINT ck_github_object_snapshots_ci_status "
            "CHECK (ci_status IN ('passed', 'failed', 'pending', 'neutral')), "
            "ci_summary TEXT NOT NULL DEFAULT '', "
            "unresolved_threads INTEGER NOT NULL DEFAULT 0 "
            "CONSTRAINT ck_github_object_snapshots_unresolved CHECK (unresolved_threads >= 0), "
            "head_sha TEXT, "
            "base_branch TEXT, "
            "etag TEXT, "
            "synced_at TEXT NOT NULL, "
            "updated_at TEXT NOT NULL, "
            "CONSTRAINT uq_github_object_snapshots_ref UNIQUE (host, owner, repo, kind, number)"
            ")"
        )
        op.execute("CREATE INDEX idx_github_snapshots_repo_number ON github_object_snapshots (owner, repo, number)")
        op.execute("CREATE INDEX idx_github_snapshots_synced_at ON github_object_snapshots (synced_at)")
        return

    op.add_column("projects", sa.Column("gh_account_json", sa.Text(), nullable=True))

    op.create_table(
        "github_object_snapshots",
        sa.Column("id", sa.Text(), nullable=False),
        sa.Column("host", sa.Text(), server_default="github.com", nullable=False),
        sa.Column("owner", sa.Text(), nullable=False),
        sa.Column("repo", sa.Text(), nullable=False),
        sa.Column("kind", sa.Text(), server_default="pr", nullable=False),
        sa.Column("number", sa.Integer(), nullable=False),
        sa.Column("title", sa.Text(), server_default="", nullable=False),
        sa.Column("url", sa.Text(), server_default="", nullable=False),
        sa.Column("state", sa.Text(), server_default="open", nullable=False),
        sa.Column("mergeable", sa.Text(), server_default="unknown", nullable=False),
        sa.Column("ci_status", sa.Text(), server_default="pending", nullable=False),
        sa.Column("ci_summary", sa.Text(), server_default="", nullable=False),
        sa.Column("unresolved_threads", sa.Integer(), server_default="0", nullable=False),
        sa.Column("head_sha", sa.Text(), nullable=True),
        sa.Column("base_branch", sa.Text(), nullable=True),
        sa.Column("etag", sa.Text(), nullable=True),
        sa.Column("synced_at", sa.Text(), nullable=False),
        sa.Column("updated_at", sa.Text(), nullable=False),
        sa.CheckConstraint("kind IN ('pr', 'issue')", name="ck_github_object_snapshots_kind"),
        sa.CheckConstraint("state IN ('draft', 'open', 'merged', 'closed')", name="ck_github_object_snapshots_state"),
        sa.CheckConstraint(
            "mergeable IN ('mergeable', 'conflicted', 'unknown')",
            name="ck_github_object_snapshots_mergeable",
        ),
        sa.CheckConstraint(
            "ci_status IN ('passed', 'failed', 'pending', 'neutral')",
            name="ck_github_object_snapshots_ci_status",
        ),
        sa.CheckConstraint("number >= 1", name="ck_github_object_snapshots_number"),
        sa.CheckConstraint("unresolved_threads >= 0", name="ck_github_object_snapshots_unresolved"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("host", "owner", "repo", "kind", "number", name="uq_github_object_snapshots_ref"),
    )
    op.create_index("idx_github_snapshots_repo_number", "github_object_snapshots", ["owner", "repo", "number"])
    op.create_index("idx_github_snapshots_synced_at", "github_object_snapshots", ["synced_at"])


def downgrade() -> None:
    """回滚 `github_object_snapshots` 表并移除 `projects.gh_account_json` 列。"""
    if op.get_context().as_sql:
        op.execute("DROP INDEX IF EXISTS idx_github_snapshots_synced_at")
        op.execute("DROP INDEX IF EXISTS idx_github_snapshots_repo_number")
        op.execute("DROP TABLE IF EXISTS github_object_snapshots")
        op.execute("ALTER TABLE projects DROP COLUMN gh_account_json")
        return

    op.drop_index("idx_github_snapshots_synced_at", table_name="github_object_snapshots")
    op.drop_index("idx_github_snapshots_repo_number", table_name="github_object_snapshots")
    op.drop_table("github_object_snapshots")

    with op.batch_alter_table("projects") as batch_op:
        batch_op.drop_column("gh_account_json")
