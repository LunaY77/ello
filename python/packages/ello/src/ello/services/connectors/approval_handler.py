# pyright: strict
"""连接器入站审批文本解析与统一收件箱决议分发辅助。"""

from __future__ import annotations

import re
from collections.abc import Awaitable, Callable, Mapping
from typing import Literal

from pydantic import JsonValue

from ello.models import BotRow, ConnectorRow, ConnectorWhitelistRow
from ello.services.inbox import (
    BrowserWriteResolution,
    CmdResolution,
    ComputerForegroundResolution,
    InboxItemView,
    InboxResolution,
    InboxService,
    InboxServiceError,
)

from .protocol import InboundDispatchResult, InboundMessage
from .repository import ConnectorPeerLookup, ConnectorRouteRepository

_APPROVAL_RE = re.compile(
    r"^(?:/?)(approve|allow|deny|reject|同意|允许|拒绝)(?:\s+[#＃]?([A-Za-z0-9_-]+))?[。.!！]?$",
    re.IGNORECASE,
)
_APPROVAL_ALLOW_WORDS: frozenset[str] = frozenset({"approve", "allow", "同意", "允许"})
_APPROVAL_KINDS: frozenset[str] = frozenset({"cmd", "browser_write", "computer_foreground"})

type AuthorizeBotFn = Callable[
    [BotRow, ConnectorRow, InboundMessage, Mapping[str, JsonValue], list[ConnectorWhitelistRow]],
    Awaitable[InboundDispatchResult | None],
]
type ReplyNoticeFn = Callable[[InboundMessage, str, str, str | None, str | None], Awaitable[None]]
type PreferredBotFn = Callable[[str, str], str | None]


def _build_approval_resolution(kind: str, decision: Literal["allow", "deny"]) -> InboxResolution | None:
    """按收件箱条目类别构造对应审批决议载荷。"""
    if kind == "cmd":
        return CmdResolution(decision=decision, remember_scope="once")
    if kind == "browser_write":
        return BrowserWriteResolution(decision=decision)
    if kind == "computer_foreground":
        return ComputerForegroundResolution(decision=decision)
    return None


class InboundApprovalHandler:
    """处理连接器入站审批文本（如 `approve` / `deny`），定位唯一 pending 条目并提交收件箱决议。"""

    def __init__(
        self,
        *,
        inbox: InboxService | None,
        routes: ConnectorRouteRepository,
        peers: ConnectorPeerLookup,
        get_preferred_bot: PreferredBotFn,
        authorize_bot: AuthorizeBotFn,
        reply_notice: ReplyNoticeFn,
    ) -> None:
        self._inbox = inbox
        self._routes = routes
        self._peers = peers
        self._get_preferred_bot = get_preferred_bot
        self._authorize_bot = authorize_bot
        self._reply_notice = reply_notice

    async def try_handle(
        self,
        message: InboundMessage,
        stripped: str,
        connector: ConnectorRow,
        connector_config: Mapping[str, JsonValue],
        whitelist: list[ConnectorWhitelistRow],
    ) -> InboundDispatchResult | None:
        """若消息匹配审批口令且存在关联待审批项则执行决议，否则返回 `None` 交由常规路由处理。"""
        if self._inbox is None:
            return None
        match = _APPROVAL_RE.fullmatch(stripped)
        if match is None:
            return None
        decision: Literal["allow", "deny"] = "allow" if match.group(1).lower() in _APPROVAL_ALLOW_WORDS else "deny"
        explicit_id = match.group(2)

        target_item, ambiguity = await self._find_target(message, explicit_id, connector)
        if ambiguity is not None:
            await self._reply_notice(
                message,
                f"Multiple pending inbox approvals found; reply with an item ID:\n{ambiguity}",
                f"approval-ambiguous:{message.message_id}",
                None,
                None,
            )
            return InboundDispatchResult(
                action="inbox_ambiguous",
                connector_id=message.connector_id,
                peer_id=message.peer_id,
                detail="multiple_pending_approvals",
            )
        if target_item is None:
            return None

        bot = await self._peers.get_bot(target_item.bot_id)
        if bot is None:
            return None
        rejection = await self._authorize_bot(bot, connector, message, connector_config, whitelist)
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
                f"approval-err:{message.message_id}",
                bot.id,
                None,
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
            f"approval-ok:{message.message_id}",
            bot.id,
            target_item.session_id,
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

    async def _find_target(
        self,
        message: InboundMessage,
        explicit_id: str | None,
        connector: ConnectorRow,
    ) -> tuple[InboxItemView | None, str | None]:
        """定位显式指定或当前活跃会话下唯一的 pending 审批条目。"""
        if self._inbox is None:
            return None, None
        if explicit_id is not None:
            item = await self._inbox.get_item(explicit_id)
            if item is not None and item.state == "pending" and item.kind in _APPROVAL_KINDS:
                return item, None
            return None, None

        active_bot_id = self._get_preferred_bot(connector.id, message.peer_id) or connector.default_bot_id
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


__all__ = ["InboundApprovalHandler"]
