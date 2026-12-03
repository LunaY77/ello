# pyright: strict
"""收件箱域 ORM 模型：`inbox_items`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, ForeignKey, Index, Integer, Text, text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base


class InboxItemRow(Base):
    """统一人工介入收件箱表（覆盖 7 类待办：cmd/choice/fail/memory_candidate/browser_*/computer_*）。"""

    __tablename__ = "inbox_items"
    __table_args__ = (
        CheckConstraint(
            "kind IN ('cmd', 'choice', 'fail', 'memory_candidate', "
            "'browser_handoff', 'browser_write', 'computer_foreground')",
            name="ck_inbox_items_kind",
        ),
        CheckConstraint(
            "state IN ('pending', 'resolved', 'rejected', 'ignored', 'expired')",
            name="ck_inbox_items_state",
        ),
        Index("idx_inbox_state_created", "state", text("created_at DESC")),
        Index("idx_inbox_session_call", "session_id", "call_id", sqlite_where=text("call_id IS NOT NULL")),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    state: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), nullable=False)
    session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="CASCADE"),
        nullable=True,
    )
    run_id: Mapped[str | None] = mapped_column(Text, ForeignKey("runs.id", ondelete="SET NULL"), nullable=True)
    call_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    title: Mapped[str] = mapped_column(Text, nullable=False)
    summary: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    payload_json: Mapped[str] = mapped_column(Text, nullable=False)
    args_hash: Mapped[str | None] = mapped_column(Text, nullable=True)
    resolution_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    decided_via: Mapped[str | None] = mapped_column(Text, nullable=True)
    expires_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    resolved_at: Mapped[str | None] = mapped_column(Text, nullable=True)


__all__ = ["InboxItemRow"]
