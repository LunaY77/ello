"""多 Bot 群聊回复策略回退与消息路由优先级纯函数单元测试。"""

from __future__ import annotations

from ello.models import BotRow
from ello.services.bot_groups import (
    GroupReplyPolicyAll,
    GroupReplyPolicyBot,
    GroupReplyPolicyMentionedOnly,
    extract_mentioned_handles,
    resolve_default_reply_policy,
    resolve_effective_reply_policy,
    resolve_group_responders,
)


def _bot(
    bot_id: str,
    handle: str,
    *,
    enabled: bool = True,
    archived_at: str | None = None,
) -> BotRow:
    return BotRow(
        id=bot_id,
        handle=handle,
        display_name=handle.title(),
        enabled=int(enabled),
        archived_at=archived_at,
        revision=1,
        created_at="2026-12-09T00:00:00Z",
        updated_at="2026-12-09T00:00:00Z",
    )


def test_default_and_effective_reply_policy_fallbacks() -> None:
    lead = _bot("bot_lead", "lead")
    be = _bot("bot_be", "backend")
    disabled = _bot("bot_off", "disabled", enabled=False)
    archived = _bot("bot_arc", "archived", archived_at="2026-12-09T00:00:00Z")

    assert resolve_default_reply_policy([lead, be]) == GroupReplyPolicyBot(bot_id="bot_lead")
    assert resolve_default_reply_policy([disabled, be]) == GroupReplyPolicyBot(bot_id="bot_be")
    assert resolve_default_reply_policy([disabled, archived]) == GroupReplyPolicyMentionedOnly()

    # 目标 Bot 被移出群 -> 自动回退首位有效成员
    assert resolve_effective_reply_policy(GroupReplyPolicyBot(bot_id="bot_lead"), [be]) == GroupReplyPolicyBot(
        bot_id="bot_be"
    )
    # 目标 Bot 被禁用 -> 自动回退首位有效成员
    assert resolve_effective_reply_policy(GroupReplyPolicyBot(bot_id="bot_off"), [disabled, be]) == GroupReplyPolicyBot(
        bot_id="bot_be"
    )
    # 全部成员不可用 -> 自动回退 mentioned_only
    assert (
        resolve_effective_reply_policy(GroupReplyPolicyBot(bot_id="bot_off"), [disabled, archived])
        == GroupReplyPolicyMentionedOnly()
    )
    # all 与 mentioned_only 保持原策略
    assert resolve_effective_reply_policy(GroupReplyPolicyAll(), [lead, be]) == GroupReplyPolicyAll()
    assert (
        resolve_effective_reply_policy(GroupReplyPolicyMentionedOnly(), [lead, be]) == GroupReplyPolicyMentionedOnly()
    )


def test_extract_mentioned_handles_ignores_email_and_dedupes() -> None:
    text = "Hi @Backend, please sync with @frontend-dev and @backend; ignore user@backend.com"
    assert extract_mentioned_handles(text) == ("backend", "frontend-dev")


def test_resolve_group_responders_priority() -> None:
    lead = _bot("bot_lead", "lead")
    be = _bot("bot_be", "backend")
    fe = _bot("bot_fe", "frontend")
    off = _bot("bot_off", "offline", enabled=False)
    members = [lead, be, fe, off]

    # 1. mentioned_only 无提及 -> 空列表
    responders, mentioned = resolve_group_responders(
        content="Just a note for everyone",
        members=members,
        effective_policy=GroupReplyPolicyMentionedOnly(),
    )
    assert responders == ()
    assert mentioned == ()

    # 2. mentioned_only 有 @handle -> 覆盖策略，仅被提及的有效 Bot 响应
    responders, mentioned = resolve_group_responders(
        content="Hey @Backend and @offline, check this",
        members=members,
        effective_policy=GroupReplyPolicyMentionedOnly(),
    )
    assert [b.id for b in responders] == ["bot_be"]
    assert mentioned == ("bot_be",)

    # 3. 显式 mentioned_bot_ids 与正文 @handle 合并去重保序，且覆盖 bot 单选策略
    responders, mentioned = resolve_group_responders(
        content="Please collaborate @frontend",
        members=members,
        effective_policy=GroupReplyPolicyBot(bot_id="bot_lead"),
        explicit_mentioned_bot_ids=("bot_be", "bot_be", "bot_off"),
    )
    assert [b.id for b in responders] == ["bot_be", "bot_fe"]
    assert mentioned == ("bot_be", "bot_fe")

    # 4. bot 单选策略无提及 -> 仅指定 Bot 响应
    responders, mentioned = resolve_group_responders(
        content="Status update please",
        members=members,
        effective_policy=GroupReplyPolicyBot(bot_id="bot_be"),
    )
    assert [b.id for b in responders] == ["bot_be"]
    assert mentioned == ()

    # 5. all 策略无提及 -> 全部有效成员按顺序响应（跳过禁用 Bot）
    responders, mentioned = resolve_group_responders(
        content="Standup time!",
        members=members,
        effective_policy=GroupReplyPolicyAll(),
    )
    assert [b.id for b in responders] == ["bot_lead", "bot_be", "bot_fe"]
    assert mentioned == ()
