# pyright: strict
"""多 Bot 群聊回复策略回退与消息路由纯函数引擎。"""

from __future__ import annotations

from collections.abc import Sequence

from ello.models import BotRow
from ello.services.bots.naming import match_bot_mentions_longest

from .models import (
    GroupReplyPolicy,
    GroupReplyPolicyAll,
    GroupReplyPolicyBot,
    GroupReplyPolicyMentionedOnly,
)


def is_bot_active_responder(bot: BotRow) -> bool:
    """判断 Bot 当前是否处于可参与群聊回复的有效状态（已启用、未暂停且未归档）。"""
    return bool(bot.enabled) and not bool(bot.paused) and bot.archived_at is None


def bot_display_label(bot: BotRow) -> str:
    """提取 Bot 对外单一展示名 `name`。"""
    return bot.name.strip()


def resolve_default_reply_policy(members: Sequence[BotRow]) -> GroupReplyPolicy:
    """解析默认回复策略：优先首位有效成员，若无有效成员则回退 `mentioned_only`。"""
    for member in members:
        if is_bot_active_responder(member):
            return GroupReplyPolicyBot(bot_id=member.id)
    return GroupReplyPolicyMentionedOnly()


def resolve_effective_reply_policy(
    stored: GroupReplyPolicy | None,
    members: Sequence[BotRow],
) -> GroupReplyPolicy:
    """将存储策略归一化为当前有效策略；目标 Bot 移出群/禁用/归档时自动安全回退。"""
    if stored is None:
        return resolve_default_reply_policy(members)
    if stored.kind == "all":
        return GroupReplyPolicyAll()
    if stored.kind == "mentioned_only":
        return GroupReplyPolicyMentionedOnly()
    # 成员被移出群、暂停或归档时绝不保留失效 bot_id，立即安全降级为默认可用策略，
    # 防止用户发消息后因路由指向失效成员而静默无响应。
    for member in members:
        if member.id == stored.bot_id and is_bot_active_responder(member):
            return stored
    return resolve_default_reply_policy(members)


def resolve_group_responders(
    *,
    content: str,
    members: Sequence[BotRow],
    effective_policy: GroupReplyPolicy,
    explicit_mentioned_bot_ids: Sequence[str] = (),
) -> tuple[tuple[BotRow, ...], tuple[str, ...]]:
    """按优先级解析本次应回复的有序 Bot 列表与规范化提及 ID 列表。

    优先级：显式 `mentioned_bot_ids` + 正文 `@<bot.name>` 最长前缀提及 > 有效 `reply_policy`。
    """
    active_members = [member for member in members if is_bot_active_responder(member)]
    if not active_members:
        return (), ()

    active_by_id = {member.id: member for member in active_members}

    # 路由优先级不变量：显式提及（mentioned_bot_ids + 正文 @<bot.name>）永远高于群默认 reply_policy，
    # 且仅解析处于 active 状态的群成员，过滤跨群或已暂停/归档 Bot。
    mentioned: list[BotRow] = []
    seen_ids: set[str] = set()

    for bot_id in explicit_mentioned_bot_ids:
        bot = active_by_id.get(bot_id)
        if bot is not None and bot.id not in seen_ids:
            seen_ids.add(bot.id)
            mentioned.append(bot)

    for bot in match_bot_mentions_longest(content, active_members):
        if bot.id not in seen_ids:
            seen_ids.add(bot.id)
            mentioned.append(bot)

    mentioned_ids = tuple(bot.id for bot in mentioned)
    if mentioned:
        return tuple(mentioned), mentioned_ids

    if effective_policy.kind == "mentioned_only":
        return (), ()
    if effective_policy.kind == "all":
        return tuple(active_members), ()

    target = active_by_id.get(effective_policy.bot_id)
    if target is not None:
        return (target,), ()
    return (active_members[0],), ()


__all__ = [
    "bot_display_label",
    "is_bot_active_responder",
    "resolve_default_reply_policy",
    "resolve_effective_reply_policy",
    "resolve_group_responders",
]
