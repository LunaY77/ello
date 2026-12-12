# pyright: strict
"""Bot 域 ORM 模型：`bots`、`bot_projects` 与 `memory_tidy_runs`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, ForeignKey, Index, Integer, Text, UniqueConstraint, text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base, RevisionMixin, TimestampMixin


class BotRow(RevisionMixin, TimestampMixin, Base):
    """一等数字同事主体表（不可变 ULID `id` + 唯一 `name` / Unicode casefold `name_key`）。"""

    __tablename__ = "bots"
    __table_args__ = (
        UniqueConstraint("name_key", name="uq_bots_name_key"),
        CheckConstraint(
            "default_permission_mode IN ('inherit', 'ask', 'accept_edits', 'smart_auto', 'full_access')",
            name="ck_bots_default_permission_mode",
        ),
        CheckConstraint("computer_target IN ('local', 'cloud')", name="ck_bots_computer_target"),
        CheckConstraint(
            "who_can_ask IN ('owner_only', 'whitelist', 'any_connector_peer')",
            name="ck_bots_who_can_ask",
        ),
        CheckConstraint("folder_position >= 0", name="ck_bots_folder_position"),
        Index("idx_bots_folder", "folder_id", text("folder_position ASC")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    name_key: Mapped[str] = mapped_column(Text, nullable=False)
    role: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    icon: Mapped[str] = mapped_column(Text, nullable=False, default="code", server_default="code")
    color: Mapped[str] = mapped_column(Text, nullable=False, default="indigo", server_default="indigo")
    avatar_ref: Mapped[str | None] = mapped_column(Text, nullable=True)
    enabled: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    paused: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    muted: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    archived_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    default_harness_id: Mapped[str] = mapped_column(Text, nullable=False, default="native", server_default="native")
    default_model: Mapped[str | None] = mapped_column(Text, nullable=True)
    fallback_model: Mapped[str | None] = mapped_column(Text, nullable=True)
    default_effort: Mapped[str] = mapped_column(Text, nullable=False, default="medium", server_default="medium")
    default_fast: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    default_permission_mode: Mapped[str] = mapped_column(
        Text,
        nullable=False,
        default="inherit",
        server_default="inherit",
    )
    computer_target: Mapped[str] = mapped_column(Text, nullable=False, default="local", server_default="local")
    who_can_ask: Mapped[str] = mapped_column(Text, nullable=False, default="owner_only", server_default="owner_only")
    tools_config_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    allowed_skills_json: Mapped[str] = mapped_column(Text, nullable=False, default="[]", server_default="[]")
    patrol_config_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    mem_tidy_config_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    notify_prefs_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    soul_revision: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    folder_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bot_folders.id", ondelete="SET NULL"),
        nullable=True,
    )
    folder_position: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")


class BotProjectRow(Base):
    """Bot 与 Project 的多对多授权关联表。"""

    __tablename__ = "bot_projects"
    __table_args__ = (CheckConstraint("access_role IN ('member', 'readonly')", name="ck_bot_projects_access_role"),)

    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), primary_key=True)
    project_id: Mapped[str] = mapped_column(Text, ForeignKey("projects.id", ondelete="CASCADE"), primary_key=True)
    access_role: Mapped[str] = mapped_column(Text, nullable=False, default="member", server_default="member")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class MemoryTidyRunRow(Base):
    """记忆自动整理与一键撤回审计表。"""

    __tablename__ = "memory_tidy_runs"
    __table_args__ = (
        CheckConstraint(
            "status IN ('running', 'completed', 'failed', 'undone')",
            name="ck_memory_tidy_runs_status",
        ),
        Index("idx_memory_tidy_bot", "bot_id", text("created_at DESC")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), nullable=False)
    session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    status: Mapped[str] = mapped_column(Text, nullable=False)
    snapshot_dir: Mapped[str] = mapped_column(Text, nullable=False)
    sessions_scanned: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    changes_count: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    diff_summary_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    duration_ms: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    undone_at: Mapped[str | None] = mapped_column(Text, nullable=True)


__all__ = ["BotProjectRow", "BotRow", "MemoryTidyRunRow"]
