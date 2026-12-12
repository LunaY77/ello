# pyright: strict
"""Bot 文件夹分类域 ORM 模型：`bot_folders`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, Index, Integer, Text, text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base, RevisionMixin, TimestampMixin


class BotFolderRow(RevisionMixin, TimestampMixin, Base):
    """左侧栏 Bot 单层分类文件夹表（解散文件夹仅置空 `bots.folder_id`，绝不删除 Bot）。"""

    __tablename__ = "bot_folders"
    __table_args__ = (
        CheckConstraint("length(trim(name)) BETWEEN 1 AND 64", name="ck_bot_folders_name_length"),
        CheckConstraint("position >= 0", name="ck_bot_folders_position"),
        Index(
            "idx_bot_folders_position",
            text("position ASC"),
            text("created_at ASC"),
            text("id ASC"),
        ),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    position: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")


__all__ = ["BotFolderRow"]
