# pyright: strict
"""浏览器域 ORM 模型：`browser_profiles`、`browser_tabs` 与 `page_annotations`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, ForeignKey, Index, Integer, Text, text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base, RevisionMixin, TimestampMixin


class BrowserProfileRow(Base):
    """浏览器隔离分区 Profile 表。"""

    __tablename__ = "browser_profiles"
    __table_args__ = (
        CheckConstraint("scope_kind IN ('global', 'project', 'bot')", name="ck_browser_profiles_scope_kind"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    scope_kind: Mapped[str] = mapped_column(Text, nullable=False)
    owner_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    partition_key: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class BrowserTabRow(Base):
    """内嵌与无头浏览器标签页元数据表（ID 前缀 `btab_`）。"""

    __tablename__ = "browser_tabs"
    __table_args__ = (
        CheckConstraint("host_kind IN ('desktop', 'headless')", name="ck_browser_tabs_host_kind"),
        Index("idx_browser_tabs_session", "session_id", text("last_active_at DESC")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="CASCADE"),
        nullable=True,
    )
    project_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("projects.id", ondelete="SET NULL"),
        nullable=True,
    )
    profile_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("browser_profiles.id", ondelete="CASCADE"),
        nullable=False,
    )
    url: Mapped[str] = mapped_column(Text, nullable=False, default="about:blank", server_default="about:blank")
    title: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    host_kind: Mapped[str] = mapped_column(Text, nullable=False, default="desktop", server_default="desktop")
    is_pinned: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    last_active_at: Mapped[str] = mapped_column(Text, nullable=False)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class PageAnnotationRow(RevisionMixin, TimestampMixin, Base):
    """页面批注与 Design Mode 反馈表（使用 `browser_tab_id` 与 `payload_json.anchor` 子键约定）。"""

    __tablename__ = "page_annotations"
    __table_args__ = (
        CheckConstraint("intent IN ('change', 'question')", name="ck_page_annotations_intent"),
        CheckConstraint("priority IN ('low', 'normal', 'high')", name="ck_page_annotations_priority"),
        CheckConstraint("status IN ('draft', 'sent', 'resolved')", name="ck_page_annotations_status"),
        Index("idx_page_annotations_session", "session_id", "status"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    session_id: Mapped[str] = mapped_column(Text, ForeignKey("sessions.id", ondelete="CASCADE"), nullable=False)
    browser_tab_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("browser_tabs.id", ondelete="SET NULL"),
        nullable=True,
    )
    intent: Mapped[str] = mapped_column(Text, nullable=False, default="change", server_default="change")
    priority: Mapped[str] = mapped_column(Text, nullable=False, default="normal", server_default="normal")
    payload_json: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="draft", server_default="draft")


__all__ = ["BrowserProfileRow", "BrowserTabRow", "PageAnnotationRow"]
