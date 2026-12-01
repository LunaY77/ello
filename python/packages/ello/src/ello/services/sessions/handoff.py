# pyright: strict
"""跨 Harness Handoff Pack（D3）与 `btw` 旁路回并摘要编译器（剥离私有推理加密块）。"""

from __future__ import annotations

from collections.abc import Sequence

from ello.core.uris import session_uri
from ello_agent.messages import (
    AssistantMessageItem,
    FunctionCallItem,
    FunctionCallOutputItem,
    ReasoningItem,
    UserMessageItem,
    content_text,
)
from ello_agent.session import ItemRecordV4, SessionRecordV4, SystemNoticeRecordV4

from .models import HandoffStrategy, SideChatMergeMode

_RECENT_TURNS_LIMIT = 6
_SNIPPET_MAX_CHARS = 400


def _truncate(text: str, limit: int = _SNIPPET_MAX_CHARS) -> str:
    cleaned = text.strip()
    if len(cleaned) <= limit:
        return cleaned
    return f"{cleaned[: limit - 1].rstrip()}…"


def _project_item_turn(record: ItemRecordV4) -> tuple[str, str] | None:
    item = record.data.item
    if isinstance(item, ReasoningItem):
        return None
    if isinstance(item, UserMessageItem):
        text = content_text(item.content).strip()
        return ("user", text) if text else None
    if isinstance(item, AssistantMessageItem):
        text = content_text(item.content).strip()
        return ("assistant", text) if text else None
    if isinstance(item, FunctionCallItem):
        return ("tool_call", f"{item.name}({_truncate(item.arguments, 160)})")
    if isinstance(item, FunctionCallOutputItem):
        return ("tool_result", _truncate(content_text(item.output), 200))
    return None


def _project_portable_turns(records: Sequence[SessionRecordV4]) -> list[tuple[str, str]]:
    """投影跨引擎可移植对话轮次，严格剥离厂商私有 `ReasoningItem` 与加密推理块。"""
    turns: list[tuple[str, str]] = []
    for record in records:
        if isinstance(record, ItemRecordV4):
            projected = _project_item_turn(record)
            if projected is not None:
                turns.append(projected)
        elif isinstance(record, SystemNoticeRecordV4) and record.data.text.strip():
            turns.append(("notice", record.data.text.strip()))
    return turns


def compile_handoff_pack(
    records: Sequence[SessionRecordV4],
    *,
    strategy: HandoffStrategy,
    source_session_id: str,
    forked_at_node_id: str | None = None,
) -> str:
    """按 D3 三档策略编译跨 Harness 结构化交接包，彻底规避跨厂商脏历史与加密块污染。"""
    source_uri = session_uri(source_session_id, forked_at_node_id)
    turns = _project_portable_turns(records)
    header = [
        f"## Handoff Pack ({strategy})",
        f"- Source: `{source_uri}`",
        f"- Portable turns projected: {len(turns)}",
    ]
    if not turns:
        return "\n".join([*header, "- Status: Source session has no prior dialogue turns."])

    if strategy == "latest_status":
        user_turns = [text for role, text in turns if role == "user"]
        assistant_turns = [text for role, text in turns if role == "assistant"]
        lines = [*header]
        if user_turns:
            lines.append(f"- Initial goal: {_truncate(user_turns[0])}")
            if len(user_turns) > 1:
                lines.append(f"- Latest user request: {_truncate(user_turns[-1])}")
        if assistant_turns:
            for idx, reply in enumerate(assistant_turns[-2:], start=1):
                lines.append(f"- Recent conclusion #{idx}: {_truncate(reply)}")
        return "\n".join(lines)

    if strategy == "recent_turns":
        selected = turns[-_RECENT_TURNS_LIMIT:]
        body = [f"### [{role}]\n{_truncate(text, 1200)}" for role, text in selected]
        return "\n\n".join(["\n".join(header), *body])

    # full_transcript（已剥离 ReasoningItem / encrypted_content）
    body = [f"### [{role}]\n{text}" for role, text in turns]
    return "\n\n".join(["\n".join(header), *body])


def compile_side_chat_merge(
    side_records: Sequence[SessionRecordV4],
    *,
    side_session_id: str,
    prefix_node_count: int,
    mode: SideChatMergeMode,
    conclusion: str | None = None,
) -> tuple[str, int]:
    """将 `btw` 旁路新增探索轮次编译为可尾部追加到主会话的结构化结论（保主会话 KV Cache）。"""
    side_uri = session_uri(side_session_id)
    tail_records = list(side_records[prefix_node_count:]) if prefix_node_count >= 0 else list(side_records)
    turns = _project_portable_turns(tail_records)
    dialogue_turns = [(role, text) for role, text in turns if role in ("user", "assistant")]
    turns_merged = len(dialogue_turns)

    if conclusion is not None and conclusion.strip():
        body = f"## Side Chat Conclusion (`{side_uri}`)\n{conclusion.strip()}"
        return body, turns_merged

    if not dialogue_turns:
        return f"## Side Chat Merged (`{side_uri}`)\nNo additional exploration turns recorded.", 0

    if mode == "verbatim_tail":
        rendered = [f"- **{role}**: {text}" for role, text in dialogue_turns]
        return "\n".join([f"## Side Chat Transcript (`{side_uri}`)", *rendered]), turns_merged

    # summary 模式：提取旁路核心提问与最终结论
    questions = [text for role, text in dialogue_turns if role == "user"]
    answers = [text for role, text in dialogue_turns if role == "assistant"]
    lines = [f"## Side Chat Conclusion (`{side_uri}`)"]
    if questions:
        lines.append(f"- Question: {_truncate(questions[0])}")
    if answers:
        lines.append(f"- Conclusion: {_truncate(answers[-1], 800)}")
    else:
        lines.append(f"- Notes: {_truncate(questions[-1], 800)}")
    return "\n".join(lines), turns_merged


__all__ = ["compile_handoff_pack", "compile_side_chat_merge"]
