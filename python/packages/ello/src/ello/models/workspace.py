# pyright: strict
"""工作区域 ORM 模型：`projects`、`worktrees` 与 `code_comments`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, ForeignKey, Index, Integer, Text, text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base, RevisionMixin, TimestampMixin


class ProjectRow(RevisionMixin, TimestampMixin, Base):
    """受管根项目表（支持递归发现嵌套 Git 子仓清单）。"""

    __tablename__ = "projects"

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    root_path: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    host_id: Mapped[str] = mapped_column(Text, nullable=False, default="local", server_default="local")
    is_git_repo: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    nested_repos_json: Mapped[str] = mapped_column(Text, nullable=False, default="[]", server_default="[]")
    default_branch: Mapped[str | None] = mapped_column(Text, nullable=True)
    repo_remote: Mapped[str | None] = mapped_column(Text, nullable=True)
    git_provider: Mapped[str | None] = mapped_column(Text, nullable=True)
    default_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    archived_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    gh_account_json: Mapped[str | None] = mapped_column(Text, nullable=True, sort_order=102)


class WorktreeRow(RevisionMixin, TimestampMixin, Base):
    """Project 下的一等研发 Worktree 表（支持嵌套子仓路径与 Bot 归属去重）。"""

    __tablename__ = "worktrees"
    __table_args__ = (
        CheckConstraint(
            "kanban_status IN ('todo', 'in_progress', 'in_review', 'done')",
            name="ck_worktrees_kanban_status",
        ),
        CheckConstraint("sleep_state IN ('active', 'sleeping')", name="ck_worktrees_sleep_state"),
        Index("idx_worktrees_project", "project_id", text("updated_at DESC")),
        Index("idx_worktrees_owner_bot", "owner_bot_id", sqlite_where=text("owner_bot_id IS NOT NULL")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    project_id: Mapped[str] = mapped_column(Text, ForeignKey("projects.id", ondelete="CASCADE"), nullable=False)
    repo_rel_path: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    path: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    branch: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    base_branch: Mapped[str | None] = mapped_column(Text, nullable=True)
    is_primary: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    owner_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    parent_worktree_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("worktrees.id", ondelete="SET NULL"),
        nullable=True,
    )
    display_name: Mapped[str | None] = mapped_column(Text, nullable=True)
    emoji: Mapped[str | None] = mapped_column(Text, nullable=True)
    kanban_status: Mapped[str] = mapped_column(
        Text,
        nullable=False,
        default="in_progress",
        server_default="in_progress",
    )
    sleep_state: Mapped[str] = mapped_column(Text, nullable=False, default="active", server_default="active")
    notes_md: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    linked_refs_json: Mapped[str] = mapped_column(Text, nullable=False, default="[]", server_default="[]")


class CodeCommentRow(RevisionMixin, TimestampMixin, Base):
    """行级代码审阅批注表。"""

    __tablename__ = "code_comments"
    __table_args__ = (
        CheckConstraint("side IN ('file', 'new', 'old')", name="ck_code_comments_side"),
        CheckConstraint("status IN ('open', 'sent', 'resolved')", name="ck_code_comments_status"),
        Index("idx_code_comments_session", "session_id", "status"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id", ondelete="CASCADE"), nullable=False)
    project_id: Mapped[str] = mapped_column(Text, ForeignKey("projects.id", ondelete="CASCADE"), nullable=False)
    worktree_id: Mapped[str] = mapped_column(Text, ForeignKey("worktrees.id", ondelete="CASCADE"), nullable=False)
    file_path: Mapped[str] = mapped_column(Text, nullable=False)
    commit_sha: Mapped[str | None] = mapped_column(Text, nullable=True)
    start_line: Mapped[int] = mapped_column(Integer, nullable=False)
    end_line: Mapped[int] = mapped_column(Integer, nullable=False)
    side: Mapped[str] = mapped_column(Text, nullable=False, default="file", server_default="file")
    body: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="open", server_default="open")


class WorktreeLeaseRow(Base):
    """Git Worktree 租约表（`exclusive` 写租约互斥，`shared_readonly` 支持多持有者）。"""

    __tablename__ = "worktree_leases"
    __table_args__ = (
        CheckConstraint("mode IN ('exclusive', 'shared_readonly')", name="ck_worktree_leases_mode"),
        Index(
            "idx_worktree_leases_exclusive",
            "worktree_id",
            unique=True,
            sqlite_where=text("mode = 'exclusive'"),
        ),
        Index(
            "idx_worktree_leases_dispatch",
            "holder_dispatch_id",
            sqlite_where=text("holder_dispatch_id IS NOT NULL"),
        ),
        Index(
            "idx_worktree_leases_session",
            "holder_session_id",
            sqlite_where=text("holder_session_id IS NOT NULL"),
        ),
    )

    worktree_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("worktrees.id", ondelete="CASCADE"),
        primary_key=True,
    )
    holder_key: Mapped[str] = mapped_column(Text, primary_key=True)
    holder_dispatch_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("swarm_dispatches.id", ondelete="SET NULL"),
        nullable=True,
    )
    holder_session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    mode: Mapped[str] = mapped_column(Text, nullable=False, default="exclusive", server_default="exclusive")
    acquired_at: Mapped[str] = mapped_column(Text, nullable=False)
    expires_at: Mapped[str | None] = mapped_column(Text, nullable=True)


class RetiredWorktreeNameRow(Base):
    """已删除 Worktree 目录 basename 永久避让表（防止外部 CLI 按 cwd 误继承历史会话）。"""

    __tablename__ = "retired_worktree_names"

    project_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("projects.id", ondelete="CASCADE"),
        primary_key=True,
    )
    dir_basename: Mapped[str] = mapped_column(Text, primary_key=True)
    retired_at: Mapped[str] = mapped_column(Text, nullable=False)


__all__ = ["CodeCommentRow", "ProjectRow", "RetiredWorktreeNameRow", "WorktreeLeaseRow", "WorktreeRow"]
