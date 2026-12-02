# pyright: strict
"""泛化多联系人 × 多 Bot 入站路由管线（ChannelRouter）：白名单、@handle 提及、ACL、斜杠指令与收件箱审批回执。"""

from __future__ import annotations

import json
import re
from collections import OrderedDict
from collections.abc import Mapping
from typing import Literal, Protocol, cast

from loguru import logger
from pydantic import JsonValue

from ello.db.v2_database import V2Database
from ello.db.v2_models import BotRow, ConnectorRow, ConnectorWhitelistRow
from ello.db.v2_schema import SessionPermissionMode
from ello.repositories.v2.bots import BotRepository
from ello.repositories.v2.connectors import (
    ConnectorBotAclRepository,
    ConnectorRepository,
    ConnectorRouteRepository,
    ConnectorWhitelistRepository,
)
from ello.repositories.v2.sessions import SessionV2Repository
from ello.services.inbox_v2 import (
    BrowserWriteResolution,
    CmdResolution,
    ComputerForegroundResolution,
    InboxItemView,
    InboxResolution,
    InboxService,
    InboxServiceError,
)

from .compliance import (
    HarnessAuthModeResolver,
    assert_no_permission_escalation,
    enforce_inbound_routing_compliance,
    extract_owner_peer_id,
)
from .outbox import OutboxV2
from .protocol import InboundAttachment, InboundDispatchResult, InboundMessage

_MENTION_RE = re.compile(r"^@([a-z0-9][a-z0-9-]{1,23})(?:\s+(.*))?$", re.DOTALL)
_BOT_SWITCH_RE = re.compile(r"^/bot\s+@?([a-z0-9][a-z0-9-]{1,23})\s*$", re.IGNORECASE)
_NEW_CMD_RE = re.compile(r"^/new(?:\s+@?([a-z0-9][a-z0-9-]{1,23}))?\s*$", re.IGNORECASE)
_APPROVAL_RE = re.compile(
    r"^(?:/?)(approve|allow|deny|reject|同意|允许|拒绝)(?:\s+[#＃]?([A-Za-z0-9_-]+))?[。.!！]?$",
    re.IGNORECASE,
)

_APPROVAL_ALLOW_WORDS: frozenset[str] = frozenset({"approve", "allow", "同意", "允许"})
_APPROVAL_KINDS: frozenset[str] = frozenset({"cmd", "browser_write", "computer_foreground"})
_MAX_PEER_PREFERENCES = 4096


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
    """基于 `SessionV2Repository` 的默认会话网关实现，零外部依赖且拒绝 `full_access` 提权。"""

    def __init__(self, db: V2Database) -> None:
        self._sessions = SessionV2Repository(db)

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
        row = await self._sessions.create(
            bot_id=bot_id,
            harness_id=harness_id,
            session_kind="project",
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
        logger.debug(
            "默认连接器会话网关已受理消息 session_id={} bot_id={} text_len={} attachments={}",
            session_id,
            bot_id,
            len(text),
            len(attachments),
        )
        return session_id


def _parse_config_json(raw: str) -> dict[str, JsonValue]:
    try:
        parsed: object = json.loads(raw)
    except ValueError:
        return {}
    if isinstance(parsed, dict):
        return cast(dict[str, JsonValue], parsed)
    return {}


def _build_approval_resolution(kind: str, decision: Literal["allow", "deny"]) -> InboxResolution | None:
    if kind == "cmd":
        return CmdResolution(decision=decision, remember_scope="once")
    if kind == "browser_write":
        return BrowserWriteResolution(decision=decision)
    if kind == "computer_foreground":
        return ComputerForegroundResolution(decision=decision)
    return None


class ChannelRouter:
    """通用 `(connector_id, peer_id)` 入站路由管线，统一执行白名单、ACL、合规门禁与会话分发。"""

    def __init__(
        self,
        db: V2Database,
        *,
        session_gateway: ConnectorSessionGateway | None = None,
        outbox: OutboxV2 | None = None,
        inbox: InboxService | None = None,
        auth_resolver: HarnessAuthModeResolver | None = None,
    ) -> None:
        self._db = db
        self._connectors = ConnectorRepository(db)
        self._whitelist = ConnectorWhitelistRepository(db)
        self._acl = ConnectorBotAclRepository(db)
        self._routes = ConnectorRouteRepository(db)
        self._bots = BotRepository(db)
        self._gateway: ConnectorSessionGateway = (
            session_gateway if session_gateway is not None else RepositorySessionGateway(db)
        )
        self._outbox = outbox
        self._inbox = inbox
        self._auth_resolver = auth_resolver
        self._peer_default_bots: OrderedDict[tuple[str, str], str] = OrderedDict()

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
            logger.info("忽略已停用或不存在连接器的入站消息 connector_id={}", message.connector_id)
            return InboundDispatchResult(
                action="dropped_disabled",
                connector_id=message.connector_id,
                peer_id=message.peer_id,
            )

        if not await self._whitelist.is_allowed(message.connector_id, message.peer_id):
            logger.info("拦截非白名单联系人消息 connector_id={} peer_id={}", message.connector_id, message.peer_id)
            return InboundDispatchResult(
                action="dropped_not_whitelisted",
                connector_id=message.connector_id,
                peer_id=message.peer_id,
            )

        connector_config = _parse_config_json(connector.config_json)
        whitelist = await self._whitelist.list_for_connector(connector.id)
        stripped = message.text.strip()

        approval_result = await self._try_handle_approval_reply(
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

    async def _try_handle_approval_reply(
        self,
        message: InboundMessage,
        stripped: str,
        connector: ConnectorRow,
        connector_config: Mapping[str, JsonValue],
        whitelist: list[ConnectorWhitelistRow],
    ) -> InboundDispatchResult | None:
        if self._inbox is None:
            return None
        match = _APPROVAL_RE.fullmatch(stripped)
        if match is None:
            return None
        decision: Literal["allow", "deny"] = "allow" if match.group(1).lower() in _APPROVAL_ALLOW_WORDS else "deny"
        explicit_id = match.group(2)

        target_item, ambiguity = await self._find_approval_target(message, explicit_id, connector)
        if ambiguity is not None:
            await self._reply_notice(
                message,
                f"Multiple pending inbox approvals found; reply with an item ID:\n{ambiguity}",
                suffix=f"approval-ambiguous:{message.message_id}",
            )
            return InboundDispatchResult(
                action="inbox_ambiguous",
                connector_id=message.connector_id,
                peer_id=message.peer_id,
                detail="multiple_pending_approvals",
            )
        if target_item is None:
            return None

        bot = await self._bots.get(target_item.bot_id)
        if bot is None:
            return None
        rejection = await self._authorize_bot_access(
            bot,
            connector=connector,
            message=message,
            connector_config=connector_config,
            whitelist=whitelist,
        )
        if rejection is not None:
            return rejection

        resolution = _build_approval_resolution(target_item.kind, decision)
        if resolution is None:
            return None

        try:
            await self._inbox.resolve(
                target_item.id,
                resolution,
                expected_args_hash=target_item.args_hash,
                decided_via=f"connector:{connector.id}",
            )
        except InboxServiceError as exc:
            await self._reply_notice(
                message,
                f"Inbox item {target_item.id} could not be resolved: {exc.message}",
                suffix=f"approval-err:{message.message_id}",
                bot_id=bot.id,
            )
            return InboundDispatchResult(
                action="inbox_resolved",
                connector_id=message.connector_id,
                peer_id=message.peer_id,
                bot_id=bot.id,
                inbox_item_id=target_item.id,
                detail=exc.error_code,
            )

        await self._reply_notice(
            message,
            f"Inbox item {target_item.id} resolved ({decision}).",
            suffix=f"approval-ok:{message.message_id}",
            bot_id=bot.id,
            session_id=target_item.session_id,
        )
        return InboundDispatchResult(
            action="inbox_resolved",
            connector_id=message.connector_id,
            peer_id=message.peer_id,
            bot_id=bot.id,
            session_id=target_item.session_id,
            inbox_item_id=target_item.id,
            detail=decision,
        )

    async def _find_approval_target(
        self,
        message: InboundMessage,
        explicit_id: str | None,
        connector: ConnectorRow,
    ) -> tuple[InboxItemView | None, str | None]:
        if self._inbox is None:
            return None, None
        if explicit_id is not None:
            item = await self._inbox.get_item(explicit_id)
            if item is not None and item.state == "pending" and item.kind in _APPROVAL_KINDS:
                return item, None
            return None, None

        active_bot_id = self._get_peer_preferred_bot(connector.id, message.peer_id) or connector.default_bot_id
        session_id: str | None = None
        if active_bot_id is not None:
            route = await self._routes.get(connector.id, message.peer_id, active_bot_id)
            if route is not None:
                session_id = route.active_session_id

        page = await self._inbox.list_items(
            state="pending",
            bot_id=active_bot_id if session_id is None else None,
            session_id=session_id,
            limit=10,
        )
        candidates = [item for item in page.items if item.kind in _APPROVAL_KINDS]
        if not candidates:
            return None, None
        if len(candidates) > 1:
            listing = "\n".join(f"- {item.id}: {item.title}" for item in candidates)
            return None, listing
        return candidates[0], None

    async def _handle_bot_switch(
        self,
        message: InboundMessage,
        handle: str,
        connector: ConnectorRow,
        connector_config: Mapping[str, JsonValue],
        whitelist: list[ConnectorWhitelistRow],
    ) -> InboundDispatchResult:
        bot = await self._bots.get_by_handle(handle.lower())
        if bot is None:
            return InboundDispatchResult(
                action="rejected_no_bot",
                connector_id=connector.id,
                peer_id=message.peer_id,
                detail=f"unknown_handle:{handle}",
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
            f"Default bot switched to @{bot.handle}.",
            suffix=f"bot-switch:{message.message_id}",
            bot_id=bot.id,
        )
        logger.info(
            "连接器联系人切换默认 Bot connector_id={} peer_id={} bot_id={} handle={}",
            connector.id,
            message.peer_id,
            bot.id,
            bot.handle,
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
        explicit_handle: str | None,
        connector: ConnectorRow,
        connector_config: Mapping[str, JsonValue],
        whitelist: list[ConnectorWhitelistRow],
    ) -> InboundDispatchResult:
        bot = await self._resolve_target_bot(connector, message.peer_id, explicit_handle)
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
            f"Started a new session with @{bot.handle}.",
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
        explicit_handle: str | None = None
        clean_text = message.text
        mention_match = _MENTION_RE.fullmatch(stripped)
        if mention_match is not None:
            explicit_handle = mention_match.group(1).lower()
            clean_text = (mention_match.group(2) or "").strip()

        bot = await self._resolve_target_bot(connector, message.peer_id, explicit_handle)
        if bot is None:
            return InboundDispatchResult(
                action="rejected_no_bot",
                connector_id=connector.id,
                peer_id=message.peer_id,
                detail=f"unknown_handle:{explicit_handle}" if explicit_handle else "no_default_bot",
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
        logger.info(
            "连接器入站消息已路由 connector_id={} peer_id={} bot_id={} session_id={}",
            connector.id,
            message.peer_id,
            bot.id,
            session_id,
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
        explicit_handle: str | None,
    ) -> BotRow | None:
        if explicit_handle is not None:
            return await self._bots.get_by_handle(explicit_handle.lower())
        preferred_id = self._get_peer_preferred_bot(connector.id, peer_id)
        target_id = preferred_id or connector.default_bot_id
        if target_id is None:
            return None
        return await self._bots.get(target_id)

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
            logger.warning(
                "连接器 Bot ACL 拒绝路由 connector_id={} peer_id={} bot_id={}",
                connector.id,
                message.peer_id,
                bot.id,
            )
            return InboundDispatchResult(
                action="rejected_bot_acl",
                connector_id=connector.id,
                peer_id=message.peer_id,
                bot_id=bot.id,
            )

        # 硬合规红线：个人订阅制 CLI 强锁 owner_only 单人单聊（违规直接抛出 ConnectorComplianceError）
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
                logger.warning(
                    "Bot owner_only 策略拒绝非 Owner 联系人 connector_id={} peer_id={} bot_id={}",
                    connector.id,
                    message.peer_id,
                    bot.id,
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
