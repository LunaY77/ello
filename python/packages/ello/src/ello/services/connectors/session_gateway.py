# pyright: strict
"""连接器路由层会话网关协议与默认仓储实现。"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Protocol

from pydantic import JsonValue

from ello.core.database import Database
from ello.core.logging import log
from ello.models import SessionPermissionMode

from .protocol import InboundAttachment
from .repository import ConnectorPeerLookup


class ConnectorSessionGateway(Protocol):
    """连接器路由层向会话控制面投递消息的单向抽象端口。"""

    async def create_session(
        self,
        *,
        bot_id: str,
        harness_id: str,
        title: str,
        permission_mode_override: SessionPermissionMode | None = None,
    ) -> str:
        """为目标 Bot 创建新的活跃会话并返回 `session_id`。"""
        ...

    async def send_message(
        self,
        *,
        session_id: str,
        bot_id: str,
        text: str,
        attachments: tuple[InboundAttachment, ...],
        metadata: Mapping[str, JsonValue],
    ) -> str:
        """向指定会话投递入站消息并返回运行或输入标识。"""
        ...


class RepositorySessionGateway:
    """基于内聚 `ConnectorPeerLookup` 的默认会话网关实现，零外部依赖且拒绝 `full_access` 提权。"""

    def __init__(self, db: Database) -> None:
        self._peers = ConnectorPeerLookup(db)

    async def create_session(
        self,
        *,
        bot_id: str,
        harness_id: str,
        title: str,
        permission_mode_override: SessionPermissionMode | None = None,
    ) -> str:
        """创建常规会话记录；强制阻断来自连接器通道的 `full_access` 覆写。"""
        safe_mode = None if permission_mode_override == "full_access" else permission_mode_override
        row = await self._peers.create_session(
            bot_id=bot_id,
            harness_id=harness_id,
            title=title,
            permission_mode_override=safe_mode,
        )
        return row.id

    async def send_message(
        self,
        *,
        session_id: str,
        bot_id: str,
        text: str,
        attachments: tuple[InboundAttachment, ...],
        metadata: Mapping[str, JsonValue],
    ) -> str:
        """将入站消息摘要记录到对应会话并返回 `session_id` 作为受理句柄。"""
        log.debug(
            "默认连接器会话网关已受理消息",
            event_name="connector_gateway_message_accepted",
            session_id=session_id,
            bot_id=bot_id,
            text_len=len(text),
            attachments=len(attachments),
        )
        return session_id


__all__ = [
    "ConnectorSessionGateway",
    "RepositorySessionGateway",
]
