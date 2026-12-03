# pyright: strict
"""连接器合规与权限红线门禁：个人订阅制 CLI 强锁 `owner_only` 及入站 `full_access` 硬阻断。"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from typing import Protocol

from pydantic import JsonValue

from ello.core.logging import log
from ello.models import BotRow, ConnectorWhitelistRow
from ello.services.harness.base import AuthMode

from .errors import ConnectorComplianceError, ConnectorPermissionEscalationError
from .protocol import PeerKind

PERSONAL_SUBSCRIPTION_CLI_HARNESSES: frozenset[str] = frozenset({"agy", "claude", "codex"})
_VERIFIED_COMMERCIAL_AUTH_MODES: frozenset[AuthMode] = frozenset({"api_key", "enterprise_adc"})


class HarnessAuthModeResolver(Protocol):
    """查询目标 Harness 当前认证模式的只读协议（仅读配置元数据，绝不碰凭据内容）。"""

    async def resolve_auth_mode(self, harness_id: str) -> AuthMode:
        """返回指定 `harness_id` 的认证模式。"""
        ...


class StaticHarnessAuthResolver:
    """静态认证模式映射实现，适用于测试或配置注入场景。"""

    def __init__(self, modes: Mapping[str, AuthMode] | None = None) -> None:
        self._modes: dict[str, AuthMode] = dict(modes) if modes is not None else {}

    async def resolve_auth_mode(self, harness_id: str) -> AuthMode:
        """按预设映射返回认证模式；`native` 默认 `api_key`，外部 CLI 默认 `personal_subscription`。"""
        if harness_id in self._modes:
            return self._modes[harness_id]
        if harness_id == "native":
            return "api_key"
        if harness_id in PERSONAL_SUBSCRIPTION_CLI_HARNESSES:
            return "personal_subscription"
        return "unknown"


async def resolve_effective_auth_mode(
    harness_id: str,
    resolver: HarnessAuthModeResolver | None = None,
) -> AuthMode:
    """解析目标 Harness 的有效认证模式（fail-closed：未知的外部 CLI 视作个人订阅）。"""
    normalized = harness_id.strip().lower()
    if normalized == "native":
        return "api_key"
    if resolver is not None:
        return await resolver.resolve_auth_mode(normalized)
    if normalized in PERSONAL_SUBSCRIPTION_CLI_HARNESSES:
        return "personal_subscription"
    return "unknown"


def is_personal_subscription_cli(harness_id: str, auth_mode: AuthMode | None = None) -> bool:
    """判断指定 Harness 是否属于受个人订阅条款约束的外部 CLI 引擎。"""
    normalized = harness_id.strip().lower()
    if normalized not in PERSONAL_SUBSCRIPTION_CLI_HARNESSES:
        return False
    return auth_mode not in _VERIFIED_COMMERCIAL_AUTH_MODES


def extract_owner_peer_id(
    config: Mapping[str, JsonValue],
    whitelist: Sequence[ConnectorWhitelistRow] = (),
) -> str | None:
    """从连接器配置或唯一单聊白名单中解析该连接器的 Owner 标识。"""
    raw = config.get("owner_peer_id")
    if isinstance(raw, str) and raw.strip():
        return raw.strip()
    if len(whitelist) == 1 and whitelist[0].peer_kind == "dm":
        return whitelist[0].peer_id
    return None


async def enforce_bot_binding_compliance(
    bot: BotRow,
    *,
    connector_config: Mapping[str, JsonValue],
    whitelist: Sequence[ConnectorWhitelistRow],
    auth_resolver: HarnessAuthModeResolver | None = None,
) -> None:
    """校验将 Bot 绑定到连接器（默认 Bot 或 Bot ACL）是否满足个人订阅制 CLI 合规门禁。"""
    auth_mode = await resolve_effective_auth_mode(bot.default_harness_id, auth_resolver)
    if not is_personal_subscription_cli(bot.default_harness_id, auth_mode):
        return

    if bot.who_can_ask != "owner_only":
        log.warning(
            "连接器合规门禁拦截：个人订阅 CLI Bot 必须锁定 owner_only",
            event_name="connector_compliance_blocked",
            bot_id=bot.id,
            harness_id=bot.default_harness_id,
            who_can_ask=bot.who_can_ask,
            reason="who_can_ask_must_be_owner_only",
        )
        raise ConnectorComplianceError(
            bot_id=bot.id,
            harness_id=bot.default_harness_id,
            reason="who_can_ask_must_be_owner_only",
            who_can_ask=bot.who_can_ask,
        )

    for member in whitelist:
        if member.peer_kind != "dm":
            log.warning(
                "连接器合规门禁拦截：个人订阅 CLI 禁止群聊或公共白名单",
                event_name="connector_compliance_blocked",
                bot_id=bot.id,
                harness_id=bot.default_harness_id,
                peer_kind=member.peer_kind,
                reason="group_or_public_peer_forbidden",
            )
            raise ConnectorComplianceError(
                bot_id=bot.id,
                harness_id=bot.default_harness_id,
                reason="group_or_public_peer_forbidden",
                who_can_ask=bot.who_can_ask,
                peer_kind=member.peer_kind,
            )

    owner_peer = extract_owner_peer_id(connector_config, whitelist)
    non_owner_peers = [m.peer_id for m in whitelist if owner_peer is None or m.peer_id != owner_peer]
    if len(whitelist) > 1 or (owner_peer is not None and non_owner_peers):
        log.warning(
            "连接器合规门禁拦截：个人订阅 CLI 禁止多人共享白名单",
            event_name="connector_compliance_blocked",
            bot_id=bot.id,
            harness_id=bot.default_harness_id,
            whitelist_count=len(whitelist),
            reason="multi_user_sharing_forbidden",
        )
        raise ConnectorComplianceError(
            bot_id=bot.id,
            harness_id=bot.default_harness_id,
            reason="multi_user_sharing_forbidden",
            who_can_ask=bot.who_can_ask,
        )


async def enforce_whitelist_addition_compliance(
    *,
    peer_id: str,
    peer_kind: PeerKind,
    existing_whitelist: Sequence[ConnectorWhitelistRow],
    connector_config: Mapping[str, JsonValue],
    bound_bots: Sequence[BotRow],
    auth_resolver: HarnessAuthModeResolver | None = None,
) -> None:
    """在连接器新增或更新白名单成员前，校验所有已绑定个人订阅制 CLI Bot 的合规门禁。"""
    for bot in bound_bots:
        auth_mode = await resolve_effective_auth_mode(bot.default_harness_id, auth_resolver)
        if not is_personal_subscription_cli(bot.default_harness_id, auth_mode):
            continue
        if peer_kind != "dm":
            raise ConnectorComplianceError(
                bot_id=bot.id,
                harness_id=bot.default_harness_id,
                reason="group_or_public_peer_forbidden",
                who_can_ask=bot.who_can_ask,
                peer_kind=peer_kind,
            )
        owner_peer = extract_owner_peer_id(connector_config, existing_whitelist)
        other_peers = {row.peer_id for row in existing_whitelist if row.peer_id != peer_id}
        if other_peers or (owner_peer is not None and peer_id != owner_peer):
            raise ConnectorComplianceError(
                bot_id=bot.id,
                harness_id=bot.default_harness_id,
                reason="multi_user_sharing_forbidden",
                who_can_ask=bot.who_can_ask,
                peer_kind=peer_kind,
            )


async def enforce_inbound_routing_compliance(
    bot: BotRow,
    *,
    peer_id: str,
    peer_kind: PeerKind,
    connector_config: Mapping[str, JsonValue],
    whitelist: Sequence[ConnectorWhitelistRow],
    auth_resolver: HarnessAuthModeResolver | None = None,
) -> None:
    """在入站消息路由至目标 Bot 前再次强制校验个人订阅制 CLI 的 `owner_only` 单人单聊门禁。"""
    auth_mode = await resolve_effective_auth_mode(bot.default_harness_id, auth_resolver)
    if not is_personal_subscription_cli(bot.default_harness_id, auth_mode):
        return

    if bot.who_can_ask != "owner_only":
        raise ConnectorComplianceError(
            bot_id=bot.id,
            harness_id=bot.default_harness_id,
            reason="who_can_ask_must_be_owner_only",
            who_can_ask=bot.who_can_ask,
            peer_kind=peer_kind,
        )
    if peer_kind != "dm":
        raise ConnectorComplianceError(
            bot_id=bot.id,
            harness_id=bot.default_harness_id,
            reason="group_or_public_peer_forbidden",
            who_can_ask=bot.who_can_ask,
            peer_kind=peer_kind,
        )
    owner_peer = extract_owner_peer_id(connector_config, whitelist)
    if owner_peer is None or peer_id != owner_peer:
        raise ConnectorComplianceError(
            bot_id=bot.id,
            harness_id=bot.default_harness_id,
            reason="non_owner_peer_forbidden",
            who_can_ask=bot.who_can_ask,
            peer_kind=peer_kind,
        )


def assert_no_permission_escalation(
    *,
    connector_id: str,
    peer_id: str,
    metadata: Mapping[str, JsonValue],
) -> None:
    """阻断外部 IM 入站载荷以任何形式将 `permission_mode_override` 提权为 `full_access`。"""
    for key in ("permission_mode_override", "permission_mode"):
        raw = metadata.get(key)
        if isinstance(raw, str) and raw.strip().lower() == "full_access":
            log.warning(
                "安全门禁拦截入站提权请求",
                event_name="connector_permission_escalation_blocked",
                connector_id=connector_id,
                peer_id=peer_id,
                key=key,
                value=raw,
            )
            raise ConnectorPermissionEscalationError(
                connector_id=connector_id,
                peer_id=peer_id,
                requested_mode=raw,
            )


__all__ = [
    "PERSONAL_SUBSCRIPTION_CLI_HARNESSES",
    "HarnessAuthModeResolver",
    "StaticHarnessAuthResolver",
    "assert_no_permission_escalation",
    "enforce_bot_binding_compliance",
    "enforce_inbound_routing_compliance",
    "enforce_whitelist_addition_compliance",
    "extract_owner_peer_id",
    "is_personal_subscription_cli",
    "resolve_effective_auth_mode",
]
