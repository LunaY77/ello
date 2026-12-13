# pyright: strict
"""多端配对与设备级可吊销 Token 域 ORM 模型：`paired_devices` 与 `pairing_sessions`。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, ForeignKey, Index, Text, UniqueConstraint
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base


class PairedDeviceRow(Base):
    """已配对设备表（主键前缀 `dev_`），仅存 HMAC-SHA256 哈希，严禁落盘明文 Device Token。"""

    __tablename__ = "paired_devices"
    __table_args__ = (
        CheckConstraint(
            "role IN ('ui_client', 'execution_node')",
            name="ck_paired_devices_role",
        ),
        CheckConstraint(
            "platform IN ('macos', 'windows', 'linux', 'android', 'web')",
            name="ck_paired_devices_platform",
        ),
        Index("idx_paired_devices_revoked_at", "revoked_at"),
        Index("idx_paired_devices_role_revoked", "role", "revoked_at"),
        Index("idx_paired_devices_host_id", "host_id"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    role: Mapped[str] = mapped_column(Text, nullable=False)
    scopes_json: Mapped[str] = mapped_column(Text, nullable=False, default="[]", server_default="[]")
    token_hash: Mapped[str] = mapped_column(Text, nullable=False)
    token_prefix: Mapped[str] = mapped_column(Text, nullable=False)
    platform: Mapped[str] = mapped_column(Text, nullable=False)
    public_key: Mapped[str | None] = mapped_column(Text, nullable=True)
    host_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    created_at: Mapped[str] = mapped_column(Text, nullable=False)
    last_seen_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    revoked_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    last_ip: Mapped[str | None] = mapped_column(Text, nullable=True)


class PairingSessionRow(Base):
    """一次性短链接配对会话表（主键前缀 `pair_`），仅存配对码 SHA-256 哈希并在 `BEGIN IMMEDIATE` 内单次消费。"""

    __tablename__ = "pairing_sessions"
    __table_args__ = (
        UniqueConstraint("code_hash", name="uq_pairing_sessions_code_hash"),
        CheckConstraint(
            "role IN ('ui_client', 'execution_node')",
            name="ck_pairing_sessions_role",
        ),
        CheckConstraint(
            "transport_hint IN ('direct', 'relay')",
            name="ck_pairing_sessions_transport_hint",
        ),
        Index("idx_pairing_sessions_expires_at", "expires_at"),
        Index("idx_pairing_sessions_consumed_at", "consumed_at"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    code_hash: Mapped[str] = mapped_column(Text, nullable=False)
    role: Mapped[str] = mapped_column(Text, nullable=False)
    label: Mapped[str | None] = mapped_column(Text, nullable=True)
    scopes_json: Mapped[str] = mapped_column(Text, nullable=False, default="[]", server_default="[]")
    transport_hint: Mapped[str] = mapped_column(Text, nullable=False, default="direct", server_default="direct")
    expires_at: Mapped[str] = mapped_column(Text, nullable=False)
    consumed_at: Mapped[str | None] = mapped_column(Text, nullable=True)
    consumed_by_device_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("paired_devices.id", ondelete="SET NULL"),
        nullable=True,
    )
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


__all__ = ["PairedDeviceRow", "PairingSessionRow"]
