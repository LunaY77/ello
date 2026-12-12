# pyright: strict
"""泛化多联系人 × 多 Bot 入站路由管线（ChannelRouter）：白名单、Bot 名称提及、ACL、斜杠指令与审批回执。"""

from __future__ import annotations

import re
from collections import OrderedDict
from collections.abc import Mapping

from pydantic import JsonValue

from ello.core.database import Database
from ello.core.logging import log
from ello.models import BotRow, ConnectorRow, ConnectorWhitelistRow
from ello.services.bots.naming import match_leading_bot_mention
from ello.services.inbox import InboxService

from .approval_handler import InboundApprovalHandler
from .compliance import (
    HarnessAuthModeResolver,
    assert_no_permission_escalation,
    enforce_inbound_routing_compliance,
    extract_owner_peer_id,
)
from .models import parse_config_json
from .outbox import ConnectorOutbox
from .protocol import InboundDispatchResult, InboundMessage
from .repository import (
    ConnectorBotAclRepository,
    ConnectorPeerLookup,
    ConnectorRepository,
    ConnectorRouteRepository,
    ConnectorWhitelistRepository,
)
from .session_gateway import ConnectorSessionGateway, RepositorySessionGateway

_BOT_SWITCH_RE = re.compile(r"^/bot[ \t\u00a0]+([^\r\n]+?)[ \t\u00a0]*$", re.IGNORECASE)
_NEW_CMD_RE = re.compile(r"^/new(?:[ \t\u00a0]+([^\r\n]+?))?[ \t\u00a0]*$", re.IGNORECASE)
_MAX_PEER_PREFERENCES = 4096


class ChannelRouter:
    """通用 `(connector_id, peer_id)` 入站路由管线，统一执行白名单、ACL、合规门禁与会话分发。"""

    def __init__(
        self,
        db: Database,
        *,
        session_gateway: ConnectorSessionGateway | None = None,
        outbox: ConnectorOutbox | None = None,
        inbox: InboxService | None = None,
        auth_resolver: HarnessAuthModeResolver | None = None,
    ) -> None:
        self._db = db
        self._connectors = ConnectorRepository(db)
        self._whitelist = ConnectorWhitelistRepository(db)
        self._acl = ConnectorBotAclRepository(db)
        self._routes = ConnectorRouteRepository(db)
        self._peers = ConnectorPeerLookup(db)
        self._gateway: ConnectorSessionGateway = (
            session_gateway if session_gateway is not None else RepositorySessionGateway(db)
        )
        self._outbox = outbox
        self._auth_resolver = auth_resolver
        self._peer_default_bots: OrderedDict[tuple[str, str], str] = OrderedDict()
        self._approval_handler = InboundApprovalHandler(
            inbox=inbox,
            routes=self._routes,
            peers=self._peers,
            get_preferred_bot=self._get_peer_preferred_bot,
            authorize_bot=self._authorize_bot_for_approval,
            reply_notice=self._reply_notice_positional,
        )

    def _get_peer_preferred_bot(self, connector_id: str, peer_id: str) -> str | None:
        key = (connector_id, peer_id)
        bot_id = self._peer_default_bots.get(key)
        if bot_id is not None:
            self._peer_default_bots.move_to_end(key)
        return bot_id

    def _set_peer_preferred_bot(self, connector_id: str, peer_id: str, bot_id: str) -> None:
        key = (connector_id, peer_id)
        self._peer_default_bots[key] = bot_id
        self._peer_default_bots.move_to_end(key)
        while len(self._peer_default_bots) > _MAX_PEER_PREFERENCES:
            self._peer_default_bots.popitem(last=False)

    async def handle_inbound(self, message: InboundMessage) -> InboundDispatchResult:
        """执行完整入站安全校验并分发至审批决议、斜杠指令或目标 Bot 会话。"""
        assert_no_permission_escalation(
            connector_id=message.connector_id,
            peer_id=message.peer_id,
            metadata=message.metadata,
        )

        connector = await self._connectors.get(message.connector_id)
        if connector is None or not connector.enabled:
            log.info(
                "忽略已停用或不存在连接器的入站消息",
                event_name="connector_inbound_dropped_disabled",
                connector_id=message.connector_id,
            )
            return InboundDispatchResult(
                action="dropped_disabled",
                connector_id=message.connector_id,
                peer_id=message.peer_id,
            )

        if not await self._whitelist.is_allowed(message.connector_id, message.peer_id):
            log.info(
                "拦截非白名单联系人消息",
                event_name="connector_inbound_dropped_whitelist",
                connector_id=message.connector_id,
                peer_id=message.peer_id,
            )
            return InboundDispatchResult(
                action="dropped_not_whitelisted",
                connector_id=message.connector_id,
                peer_id=message.peer_id,
            )

        connector_config = parse_config_json(connector.config_json)
        whitelist = await self._whitelist.list_for_connector(connector.id)
        stripped = message.text.strip()

        approval_result = await self._approval_handler.try_handle(
            message, stripped, connector, connector_config, whitelist
        )
        if approval_result is not None:
            return approval_result

        bot_switch = _BOT_SWITCH_RE.fullmatch(stripped)
        if bot_switch is not None:
            return await self._handle_bot_switch(message, bot_switch.group(1), connector, connector_config, whitelist)

        new_cmd = _NEW_CMD_RE.fullmatch(stripped)
        if new_cmd is not None:
            return await self._handle_new_session_cmd(message, new_cmd.group(1), connector, connector_config, whitelist)

        return await self._dispatch_chat_message(message, stripped, connector, connector_config, whitelist)

    async def _handle_bot_switch(
        self,
        message: InboundMessage,
        bot_name: str,
        connector: ConnectorRow,
        connector_config: Mapping[str, JsonValue],
        whitelist: list[ConnectorWhitelistRow],
    ) -> InboundDispatchResult:
        bot = await self._peers.get_bot_by_name(bot_name)
        if bot is None:
            return InboundDispatchResult(
                action="rejected_no_bot",
                connector_id=connector.id,
                peer_id=message.peer_id,
                detail=f"unknown_bot:{bot_name}",
            )
        rejection = await self._authorize_bot_access(
            bot,
            connector=connector,
            message=message,
            connector_config=connector_config,
            whitelist=whitelist,
        )
        if rejection is not None:
            return rejection

        self._set_peer_preferred_bot(connector.id, message.peer_id, bot.id)
        await self._reply_notice(
            message,
            f"Default bot switched to {bot.name}.",
            suffix=f"bot-switch:{message.message_id}",
            bot_id=bot.id,
        )
        log.info(
            "连接器联系人切换默认 Bot",
            event_name="connector_peer_bot_switched",
            connector_id=connector.id,
            peer_id=message.peer_id,
            bot_id=bot.id,
            bot_name=bot.name,
        )
        return InboundDispatchResult(
            action="bot_switched",
            connector_id=connector.id,
            peer_id=message.peer_id,
            bot_id=bot.id,
        )

    async def _handle_new_session_cmd(
        self,
        message: InboundMessage,
        explicit_name: str | None,
        connector: ConnectorRow,
        connector_config: Mapping[str, JsonValue],
        whitelist: list[ConnectorWhitelistRow],
    ) -> InboundDispatchResult:
        bot = await self._resolve_target_bot(connector, message.peer_id, explicit_name)
        if bot is None:
            return InboundDispatchResult(
                action="rejected_no_bot",
                connector_id=connector.id,
                peer_id=message.peer_id,
            )
        rejection = await self._authorize_bot_access(
            bot,
            connector=connector,
            message=message,
            connector_config=connector_config,
            whitelist=whitelist,
        )
        if rejection is not None:
            return rejection

        session_id = await self._gateway.create_session(
            bot_id=bot.id,
            harness_id=bot.default_harness_id,
            title=f"{connector.name} ({message.peer_id})",
        )
        await self._routes.upsert(connector.id, message.peer_id, bot.id, session_id)
        await self._reply_notice(
            message,
            f"Started a new session with {bot.name}.",
            suffix=f"new-session:{message.message_id}",
            bot_id=bot.id,
            session_id=session_id,
        )
        return InboundDispatchResult(
            action="session_reset",
            connector_id=connector.id,
            peer_id=message.peer_id,
            bot_id=bot.id,
            session_id=session_id,
        )

    async def _dispatch_chat_message(
        self,
        message: InboundMessage,
        stripped: str,
        connector: ConnectorRow,
        connector_config: Mapping[str, JsonValue],
        whitelist: list[ConnectorWhitelistRow],
    ) -> InboundDispatchResult:
        bot: BotRow | None = None
        clean_text = message.text
        if stripped.startswith("@"):
            candidates = await self._peers.list_bots(include_archived=False)
            matched = match_leading_bot_mention(stripped, candidates)
            if matched is not None:
                bot, clean_text = matched
            else:
                unknown_token = stripped[1:].split(None, 1)[0] if len(stripped) > 1 else ""
                return InboundDispatchResult(
                    action="rejected_no_bot",
                    connector_id=connector.id,
                    peer_id=message.peer_id,
                    detail=f"unknown_bot:{unknown_token}",
                )
        else:
            bot = await self._resolve_target_bot(connector, message.peer_id, None)

        if bot is None:
            return InboundDispatchResult(
                action="rejected_no_bot",
                connector_id=connector.id,
                peer_id=message.peer_id,
                detail="no_default_bot",
            )

        rejection = await self._authorize_bot_access(
            bot,
            connector=connector,
            message=message,
            connector_config=connector_config,
            whitelist=whitelist,
        )
        if rejection is not None:
            return rejection

        route = await self._routes.get(connector.id, message.peer_id, bot.id)
        if route is not None:
            session_id = route.active_session_id
        else:
            session_id = await self._gateway.create_session(
                bot_id=bot.id,
                harness_id=bot.default_harness_id,
                title=f"{connector.name} ({message.peer_id})",
            )
            await self._routes.upsert(connector.id, message.peer_id, bot.id, session_id)

        safe_meta = self._sanitize_dispatch_metadata(message)
        run_id = await self._gateway.send_message(
            session_id=session_id,
            bot_id=bot.id,
            text=clean_text,
            attachments=message.attachments,
            metadata=safe_meta,
        )
        log.info(
            "连接器入站消息已路由",
            event_name="connector_inbound_dispatched",
            connector_id=connector.id,
            peer_id=message.peer_id,
            bot_id=bot.id,
            session_id=session_id,
        )
        return InboundDispatchResult(
            action="dispatched",
            connector_id=connector.id,
            peer_id=message.peer_id,
            bot_id=bot.id,
            session_id=session_id,
            run_id=run_id,
        )

    async def _resolve_target_bot(
        self,
        connector: ConnectorRow,
        peer_id: str,
        explicit_name: str | None,
    ) -> BotRow | None:
        if explicit_name is not None:
            return await self._peers.get_bot_by_name(explicit_name)
        preferred_id = self._get_peer_preferred_bot(connector.id, peer_id)
        target_id = preferred_id or connector.default_bot_id
        if target_id is None:
            return None
        return await self._peers.get_bot(target_id)

    async def _authorize_bot_for_approval(
        self,
        bot: BotRow,
        connector: ConnectorRow,
        message: InboundMessage,
        connector_config: Mapping[str, JsonValue],
        whitelist: list[ConnectorWhitelistRow],
    ) -> InboundDispatchResult | None:
        return await self._authorize_bot_access(
            bot,
            connector=connector,
            message=message,
            connector_config=connector_config,
            whitelist=whitelist,
        )

    async def _authorize_bot_access(
        self,
        bot: BotRow,
        *,
        connector: ConnectorRow,
        message: InboundMessage,
        connector_config: Mapping[str, JsonValue],
        whitelist: list[ConnectorWhitelistRow],
    ) -> InboundDispatchResult | None:
        if bot.archived_at is not None or not bot.enabled or bot.paused:
            return InboundDispatchResult(
                action="rejected_bot_unavailable",
                connector_id=connector.id,
                peer_id=message.peer_id,
                bot_id=bot.id,
            )

        if not await self._acl.is_allowed(connector.id, bot.id):
            log.warning(
                "连接器 Bot ACL 拒绝路由",
                event_name="connector_bot_acl_rejected",
                connector_id=connector.id,
                peer_id=message.peer_id,
                bot_id=bot.id,
            )
            return InboundDispatchResult(
                action="rejected_bot_acl",
                connector_id=connector.id,
                peer_id=message.peer_id,
                bot_id=bot.id,
            )

        await enforce_inbound_routing_compliance(
            bot,
            peer_id=message.peer_id,
            peer_kind=message.peer_kind,
            connector_config=connector_config,
            whitelist=whitelist,
            auth_resolver=self._auth_resolver,
        )

        if bot.who_can_ask == "owner_only":
            owner_peer = extract_owner_peer_id(connector_config, whitelist)
            if owner_peer is None or message.peer_id != owner_peer:
                log.warning(
                    "Bot owner_only 策略拒绝非 Owner 联系人",
                    event_name="connector_owner_only_rejected",
                    connector_id=connector.id,
                    peer_id=message.peer_id,
                    bot_id=bot.id,
                )
                return InboundDispatchResult(
                    action="rejected_who_can_ask",
                    connector_id=connector.id,
                    peer_id=message.peer_id,
                    bot_id=bot.id,
                    detail="owner_only",
                )
        return None

    @staticmethod
    def _sanitize_dispatch_metadata(message: InboundMessage) -> dict[str, JsonValue]:
        cleaned: dict[str, JsonValue] = {
            k: v for k, v in message.metadata.items() if k not in ("permission_mode_override", "permission_mode")
        }
        cleaned["connector_id"] = message.connector_id
        cleaned["peer_id"] = message.peer_id
        cleaned["peer_kind"] = message.peer_kind
        cleaned["message_id"] = message.message_id
        if message.reply_to_id is not None:
            cleaned["reply_to_id"] = message.reply_to_id
        return cleaned

    async def _reply_notice_positional(
        self,
        message: InboundMessage,
        text: str,
        suffix: str,
        bot_id: str | None,
        session_id: str | None,
    ) -> None:
        await self._reply_notice(message, text, suffix=suffix, bot_id=bot_id, session_id=session_id)

    async def _reply_notice(
        self,
        message: InboundMessage,
        text: str,
        *,
        suffix: str,
        bot_id: str | None = None,
        session_id: str | None = None,
    ) -> None:
        if self._outbox is None:
            return
        await self._outbox.enqueue(
            connector_id=message.connector_id,
            peer_id=message.peer_id,
            text=text,
            idem_key=f"conn:{message.connector_id}:{suffix}",
            kind="reply",
            reply_to=message.message_id,
            session_id=session_id,
            bot_id=bot_id,
        )


__all__ = [
    "ChannelRouter",
    "ConnectorSessionGateway",
    "RepositorySessionGateway",
]
