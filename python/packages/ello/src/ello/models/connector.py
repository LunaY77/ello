# pyright: strict
"""连接器与出站队列域 ORM 模型（连接器配置、白名单、Bot 授权、会话路由与出站队列表）。"""

from __future__ import annotations

from sqlalchemy import CheckConstraint, ForeignKey, Index, Integer, Text
from sqlalchemy.orm import Mapped, mapped_column

from .base import Base, RevisionMixin, TimestampMixin


class ConnectorRow(RevisionMixin, TimestampMixin, Base):
    """可插拔外部连接器配置与运行态表（仅保存 secret_ref，绝不落盘明文凭据）。"""

    __tablename__ = "connectors"
    __table_args__ = (
        CheckConstraint(
            "transport_mode IS NULL OR transport_mode IN ('forward', 'reverse', 'websocket', 'polling')",
            name="ck_connectors_transport_mode",
        ),
        CheckConstraint(
            "connection_state IN ('connected', 'connecting', 'disconnected', 'error')",
            name="ck_connectors_connection_state",
        ),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    name: Mapped[str] = mapped_column(Text, nullable=False)
    mark: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    enabled: Mapped[int] = mapped_column(Integer, nullable=False, default=1, server_default="1")
    transport_mode: Mapped[str | None] = mapped_column(Text, nullable=True)
    endpoint: Mapped[str | None] = mapped_column(Text, nullable=True)
    app_id: Mapped[str | None] = mapped_column(Text, nullable=True)
    secret_ref: Mapped[str | None] = mapped_column(Text, nullable=True)
    config_json: Mapped[str] = mapped_column(Text, nullable=False, default="{}", server_default="{}")
    default_bot_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("bots.id", ondelete="SET NULL"),
        nullable=True,
    )
    connection_state: Mapped[str] = mapped_column(
        Text,
        nullable=False,
        default="disconnected",
        server_default="disconnected",
    )
    last_error: Mapped[str | None] = mapped_column(Text, nullable=True)
    last_connected_at: Mapped[str | None] = mapped_column(Text, nullable=True)


class ConnectorWhitelistRow(Base):
    """连接器结构化联系人白名单表。"""

    __tablename__ = "connector_whitelist"

    connector_id: Mapped[str] = mapped_column(Text, ForeignKey("connectors.id", ondelete="CASCADE"), primary_key=True)
    peer_id: Mapped[str] = mapped_column(Text, primary_key=True)
    peer_kind: Mapped[str] = mapped_column(Text, nullable=False, default="dm", server_default="dm")
    display_name: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    note: Mapped[str] = mapped_column(Text, nullable=False, default="", server_default="")
    created_at: Mapped[str] = mapped_column(Text, nullable=False)


class ConnectorBotAclRow(Base):
    """连接器允许路由访问的 Bot 权限表。"""

    __tablename__ = "connector_bot_acl"

    connector_id: Mapped[str] = mapped_column(Text, ForeignKey("connectors.id", ondelete="CASCADE"), primary_key=True)
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), primary_key=True)


class ConnectorRouteRow(Base):
    """连接器联系人与目标 Bot 的活跃会话路由表。"""

    __tablename__ = "connector_routes"

    connector_id: Mapped[str] = mapped_column(Text, ForeignKey("connectors.id", ondelete="CASCADE"), primary_key=True)
    peer_id: Mapped[str] = mapped_column(Text, primary_key=True)
    bot_id: Mapped[str] = mapped_column(Text, ForeignKey("bots.id", ondelete="CASCADE"), primary_key=True)
    active_session_id: Mapped[str] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="CASCADE"),
        nullable=False,
    )
    updated_at: Mapped[str] = mapped_column(Text, nullable=False)


class OutboxItemRow(TimestampMixin, Base):
    """泛化出站可靠投递队列表（按 connector_id + peer_id 投递）。"""

    __tablename__ = "outbox_items"
    __table_args__ = (
        CheckConstraint(
            "kind IN ('reply', 'proactive', 'inbox_prompt', 'workflow')",
            name="ck_outbox_items_kind",
        ),
        CheckConstraint(
            "status IN ('pending', 'sending', 'sent', 'uncertain', 'dead', 'cancelled')",
            name="ck_outbox_items_status",
        ),
        Index("idx_outbox_status_retry", "status", "next_retry_at"),
    )

    id: Mapped[str] = mapped_column(Text, primary_key=True)
    connector_id: Mapped[str] = mapped_column(Text, ForeignKey("connectors.id", ondelete="CASCADE"), nullable=False)
    peer_id: Mapped[str] = mapped_column(Text, nullable=False)
    session_id: Mapped[str | None] = mapped_column(
        Text,
        ForeignKey("sessions.id", ondelete="SET NULL"),
        nullable=True,
    )
    run_id: Mapped[str | None] = mapped_column(Text, ForeignKey("runs.id", ondelete="SET NULL"), nullable=True)
    kind: Mapped[str] = mapped_column(Text, nullable=False)
    idem_key: Mapped[str] = mapped_column(Text, nullable=False, unique=True)
    payload_json: Mapped[str] = mapped_column(Text, nullable=False)
    status: Mapped[str] = mapped_column(Text, nullable=False, default="pending", server_default="pending")
    attempts: Mapped[int] = mapped_column(Integer, nullable=False, default=0, server_default="0")
    last_error: Mapped[str | None] = mapped_column(Text, nullable=True)
    next_retry_at: Mapped[str | None] = mapped_column(Text, nullable=True)


__all__ = [
    "ConnectorBotAclRow",
    "ConnectorRouteRow",
    "ConnectorRow",
    "ConnectorWhitelistRow",
    "OutboxItemRow",
]
