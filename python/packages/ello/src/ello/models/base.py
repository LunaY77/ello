# pyright: strict
"""Ello 控制面 SQLAlchemy 2.0 ORM 基类与公共列混入。"""

from __future__ import annotations

from sqlalchemy import Integer, Text
from sqlalchemy.orm import DeclarativeBase, Mapped, mapped_column


class Base(DeclarativeBase):
    """控制面全部持久化 ORM 表的声明式基类。"""


class RevisionMixin:
    """乐观锁版本号混入列（固定排在表尾时间戳之前）。"""

    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1", sort_order=99)


class TimestampMixin:
    """ISO-8601 UTC 创建与更新时间戳混入列（固定排在表尾）。"""

    created_at: Mapped[str] = mapped_column(Text, nullable=False, sort_order=100)
    updated_at: Mapped[str] = mapped_column(Text, nullable=False, sort_order=101)


__all__ = ["Base", "RevisionMixin", "TimestampMixin"]
