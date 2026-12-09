# pyright: strict
"""多 Bot 群聊域 ORM 模型：`bot_groups`、`bot_group_members` 与 `bot_group_messages`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, ForeignKey, Index, Integer, Text, text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base, RevisionMixin, TimestampMixin


class BotGroupRow(RevisionMixin, TimestampMixin, Base):
    """多 Bot 群聊主表（含回复路由策略、静音与未读态）。"""

    __tablename__ = "bot_groups"
    __table_args__ = (
        CheckConstraint(
            "reply_policy_kind IN ('bot', 'all', 'mentioned_only')",
            name="ck_bot_groups_reply_policy_kind",
        ),
        CheckConstraint("muted IN (0, 1)", name="ck_bot_groups_muted"),
        CheckConstraint("unread IN (0, 1)", name="ck_bot_groups_unread"),
        Index(
            "idx_bot_groups_activity",
            text("last_message_at DESC"),
            text("updated_at DESC"),
            text("id DESC"),
        ),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    reply_policy_kind: Mapped[str] = mapped_column(
        Text,
        nullable=False,
        default="bot",
        server_default="bot",
    )
    reply_policy_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    muted: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    unread: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    last_message_at: Mapped[str | None] = mapped_column(Text, nullable=True)


class BotGroupMemberRow(Base):
    """群成员有序关联表（删群级联清成员，绝不删除 Bot 本身）。"""

    __tablename__ = "bot_group_members"
    __table_args__ = (
        CheckConstraint("position >= 0", name="ck_bot_group_members_position"),
        Index("idx_bot_group_members_group_pos", "group_id", text("position ASC"), text("joined_at ASC")),
        Index("idx_bot_group_members_bot", "bot_id"),
    )

    group_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("bot_groups.id", ondelete="CASCADE"),
        primary_key=True,
    )
    bot_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="CASCADE"),
        primary_key=True,
    )
    position: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    joined_at: Mapped[str] = mapped_column(Text, nullable=False)


class BotGroupMessageRow(Base):
    """群消息持久化表（按 `(created_at ASC, id ASC)` 稳定排序）。"""

    __tablename__ = "bot_group_messages"
    __table_args__ = (
        CheckConstraint("sender_kind IN ('user', 'bot')", name="ck_bot_group_messages_sender_kind"),
        CheckConstraint(
            "status IN ('pending', 'streaming', 'completed', 'failed')",
            name="ck_bot_group_messages_status",
        ),
        Index(
            "idx_bot_group_messages_group_created",
            "group_id",
            text("created_at ASC"),
            text("id ASC"),
        ),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    group_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("bot_groups.id", ondelete="CASCADE"),
        nullable=False,
    )
    sender_kind: Mapped[str] = mapped_column(Text, nullable=False)
    sender_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    sender_name: Mapped[str] = mapped_column(Text, nullable=False)
    content: Mapped[str] = mapped_column(Text, nullable=False)
    reply_policy_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    mentioned_bot_ids_json: Mapped[str] = mapped_column(Text, nullable=False, default="[]", server_default="[]")
    status: Mapped[str] = mapped_column(Text, nullable=False, default="completed", server_default="completed")
    error_message: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


__all__ = [
    "BotGroupMemberRow",
    "BotGroupMessageRow",
    "BotGroupRow",
]
