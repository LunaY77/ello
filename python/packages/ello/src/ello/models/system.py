# pyright: strict
"""系统域 ORM 模型：`change_events`、`idempotency_keys` 与 `app_settings`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, Index, Integer, Text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base


class ChangeEventRow(Base):
    """全局增量变更流水表（`entity` 为开放 TEXT，原生放行 `kb`/`canvas` 等领域）。"""

    __tablename__ = "change_events"
    __table_args__ = (
        CheckConstraint(
            "action IN ('created', 'updated', 'deleted', 'state_changed')",
            name="ck_change_events_action",
        ),
        {"sqlite_autoincrement": True},
    )

    seq: Mapped[int] = mapped_column(Integer, primary_key=True, autoincrement=True)
    entity: Mapped[str] = mapped_column(Text, nullable=False)
    action: Mapped[str] = mapped_column(Text, nullable=False)
    entity_id: Mapped[str] = mapped_column(Text, nullable=False)
    scope_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    revision: Mapped[int | None] = mapped_column(Integer, nullable=True)
    patch_json: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class IdempotencyKeyRow(Base):
    """写接口幂等键缓存表（默认 24h TTL）。"""

    __tablename__ = "idempotency_keys"
    __table_args__ = (Index("idx_idempotency_keys_expires", "expires_at"),)

    idem_key: Mapped[str] = mapped_column(Text, primary_key=True)
    method: Mapped[str] = mapped_column(Text, nullable=False)
    route: Mapped[str] = mapped_column(Text, nullable=False)
    request_hash: Mapped[str] = mapped_column(Text, nullable=False)
    status_code: Mapped[int] = mapped_column(Integer, nullable=False)
    response_json: Mapped[str] = mapped_column(Text, nullable=False)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    expires_at: Mapped[str] = mapped_column(Text, nullable=False)


class AppSettingRow(Base):
    """全局控制面动态配置键值表。"""

    __tablename__ = "app_settings"

    key: Mapped[str] = mapped_column(Text, primary_key=True)
    value_json: Mapped[str] = mapped_column(Text, nullable=False)
    revision: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


__all__ = ["AppSettingRow", "ChangeEventRow", "IdempotencyKeyRow"]
