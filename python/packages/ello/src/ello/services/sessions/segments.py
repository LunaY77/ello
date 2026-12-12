# pyright: strict
"""富文本 Composer 保序 `segments[]` 与结构化 `parts[]` 归一化编译器。"""

from __future__ import annotations

from collections.abc import Sequence
from dataclasses import dataclass
from typing import Any, cast

from pydantic import JsonValue, ValidationError

from ello.core.errors import InvalidUriError, ResourceNotFoundError
from ello.core.uris import project_file_uri, session_uri
from ello.models import SessionRow
from ello.services.bots.naming import validate_bot_name
from ello.services.bots.repository import BotRepository
from ello.services.runs.errors import SessionOperationError
from ello_agent.messages import coerce_part

from .models import (
    BotMentionSegment,
    ChatMentionSegment,
    CommandSegment,
    FileMentionSegment,
    ImageRefSegment,
    MessageSegment,
    ResolvedBotMention,
    ResolvedChatMention,
    ResolvedFileMention,
    TextSegment,
)


@dataclass(frozen=True, slots=True)
class CompiledMessagePayload:
    """编译后的保序消息文本、规范 ContentPart 与结构化提及索引。"""

    rendered_text: str
    full_text: str
    parts: tuple[dict[str, JsonValue], ...]
    serialized_segments: tuple[dict[str, JsonValue], ...]
    mentioned_bots: tuple[ResolvedBotMention, ...]
    file_mentions: tuple[ResolvedFileMention, ...]
    chat_mentions: tuple[ResolvedChatMention, ...]
    commands: tuple[str, ...]
    skills: tuple[str, ...]


async def _resolve_bot_segment(
    segment: BotMentionSegment,
    *,
    position: int,
    bot_repo: BotRepository,
) -> tuple[str, ResolvedBotMention, dict[str, JsonValue]]:
    bot_row = None
    if segment.bot_id is not None:
        bot_row = await bot_repo.get(segment.bot_id)
        if bot_row is None:
            raise ResourceNotFoundError(entity="bot", entity_id=segment.bot_id)
    elif segment.name is not None:
        normalized_name = validate_bot_name(segment.name)
        bot_row = await bot_repo.get_by_name(normalized_name)
        if bot_row is None:
            raise ResourceNotFoundError(entity="bot", entity_id=f"@{normalized_name}")
    if bot_row is None:
        raise SessionOperationError("INVALID_MESSAGE_PAYLOAD", "Bot mention segment could not be resolved.")
    resolved = ResolvedBotMention(position=position, bot_id=bot_row.id, name=bot_row.name)
    serialized: dict[str, JsonValue] = {
        "type": "bot",
        "bot_id": bot_row.id,
        "name": bot_row.name,
    }
    return f"@{bot_row.name}", resolved, serialized


def _compile_file_segment(
    segment: FileMentionSegment,
    *,
    position: int,
    default_project_id: str | None,
) -> tuple[str, ResolvedFileMention, dict[str, JsonValue]]:
    project_id = segment.project_id or default_project_id
    uri: str | None = None
    if project_id is not None:
        try:
            uri = project_file_uri(
                project_id,
                segment.path,
                start_line=segment.start_line,
                end_line=segment.end_line,
            )
        except InvalidUriError as exc:
            raise SessionOperationError("INVALID_MESSAGE_PAYLOAD", exc.message, http_status=400) from exc
    line_suffix = ""
    if segment.start_line is not None:
        line_suffix = f"#L{segment.start_line}"
        if segment.end_line is not None:
            line_suffix = f"{line_suffix}-L{segment.end_line}"
    resolved = ResolvedFileMention(
        position=position,
        path=segment.path,
        uri=uri,
        start_line=segment.start_line,
        end_line=segment.end_line,
    )
    serialized: dict[str, JsonValue] = {
        "type": "file",
        "path": segment.path,
        "project_id": project_id,
        "uri": uri,
        "start_line": segment.start_line,
        "end_line": segment.end_line,
    }
    return f"@{segment.path}{line_suffix}", resolved, serialized


def _compile_chat_segment(
    segment: ChatMentionSegment,
    *,
    position: int,
) -> tuple[str, ResolvedChatMention, dict[str, JsonValue]]:
    try:
        uri = session_uri(segment.session_id, segment.node_id)
    except InvalidUriError as exc:
        raise SessionOperationError("INVALID_MESSAGE_PAYLOAD", exc.message, http_status=400) from exc
    resolved = ResolvedChatMention(
        position=position,
        session_id=segment.session_id,
        node_id=segment.node_id,
        uri=uri,
        title=segment.title,
    )
    node_suffix = f"#{segment.node_id}" if segment.node_id else ""
    serialized: dict[str, JsonValue] = {
        "type": "chat",
        "session_id": segment.session_id,
        "node_id": segment.node_id,
        "uri": uri,
        "title": segment.title,
    }
    return f"@chat:{segment.session_id}{node_suffix}", resolved, serialized


def _validate_structured_parts(parts: Sequence[dict[str, JsonValue]]) -> list[dict[str, JsonValue]]:
    normalized: list[dict[str, JsonValue]] = []
    for raw_part in parts:
        try:
            coerced = coerce_part(cast("dict[str, Any]", dict(raw_part)))
        except (ValidationError, ValueError, TypeError) as exc:
            raise SessionOperationError(
                "INVALID_MESSAGE_PAYLOAD",
                f"Invalid structured ContentPart: {exc}",
                http_status=400,
            ) from exc
        dumped = coerced.model_dump(mode="json", exclude_none=True)
        normalized.append(cast("dict[str, JsonValue]", dumped))
    return normalized


@dataclass(slots=True)
class _SegmentAccumulator:
    text_pieces: list[str]
    serialized_segments: list[dict[str, JsonValue]]
    mentioned_bots: list[ResolvedBotMention]
    file_mentions: list[ResolvedFileMention]
    chat_mentions: list[ResolvedChatMention]
    commands: list[str]
    skills: list[str]
    image_ref_indices: list[int]


async def _append_segment(
    acc: _SegmentAccumulator,
    segment: MessageSegment,
    *,
    position: int,
    default_project_id: str | None,
    bot_repo: BotRepository,
) -> None:
    if isinstance(segment, TextSegment):
        acc.text_pieces.append(segment.text)
        acc.serialized_segments.append({"type": "text", "text": segment.text})
        return
    if isinstance(segment, BotMentionSegment):
        token, resolved_bot, dumped = await _resolve_bot_segment(segment, position=position, bot_repo=bot_repo)
        acc.text_pieces.append(token)
        acc.mentioned_bots.append(resolved_bot)
        acc.serialized_segments.append(dumped)
        return
    if isinstance(segment, FileMentionSegment):
        token, resolved_file, dumped = _compile_file_segment(
            segment,
            position=position,
            default_project_id=default_project_id,
        )
        acc.text_pieces.append(token)
        acc.file_mentions.append(resolved_file)
        acc.serialized_segments.append(dumped)
        return
    if isinstance(segment, ChatMentionSegment):
        token, resolved_chat, dumped = _compile_chat_segment(segment, position=position)
        acc.text_pieces.append(token)
        acc.chat_mentions.append(resolved_chat)
        acc.serialized_segments.append(dumped)
        return
    if isinstance(segment, CommandSegment):
        cmd_name = segment.name.lstrip("/").strip()
        if not cmd_name:
            raise SessionOperationError("INVALID_MESSAGE_PAYLOAD", "Command segment name must not be empty.")
        acc.commands.append(cmd_name)
        acc.text_pieces.append(f"/{cmd_name} {segment.args}".rstrip())
        acc.serialized_segments.append({"type": "cmd", "name": cmd_name, "args": segment.args})
        return
    if isinstance(segment, ImageRefSegment):
        acc.image_ref_indices.append(segment.index)
        acc.text_pieces.append(f"[Image #{segment.index}]")
        acc.serialized_segments.append(
            {
                "type": "image_ref",
                "index": segment.index,
                "attachment_id": segment.attachment_id,
            }
        )
        return
    raw_skill = segment.name.strip()
    if raw_skill.startswith("/skill:"):
        raw_skill = raw_skill[len("/skill:") :]
    skill_name = raw_skill.lstrip("$/").strip()
    if not skill_name:
        raise SessionOperationError("INVALID_MESSAGE_PAYLOAD", "Skill segment name must not be empty.")
    acc.skills.append(skill_name)
    acc.text_pieces.append(f"${skill_name}")
    acc.serialized_segments.append({"type": "skill", "name": skill_name, "source": segment.source})


def _merge_text_and_parts(
    rendered_text: str,
    normalized_parts: list[dict[str, JsonValue]],
    *,
    only_image_ref_segments: bool = False,
) -> tuple[str, str, list[dict[str, JsonValue]]]:
    has_client_text_part = any(part.get("type") == "input_text" for part in normalized_parts)
    if not has_client_text_part and rendered_text and not (only_image_ref_segments and normalized_parts):
        normalized_parts.insert(0, {"type": "input_text", "text": rendered_text})
    text_fragments = [
        str(part["text"])
        for part in normalized_parts
        if part.get("type") == "input_text" and isinstance(part.get("text"), str)
    ]
    full_text = "\n\n".join(text_fragments) if text_fragments else rendered_text
    effective_rendered = rendered_text if rendered_text else full_text
    return effective_rendered, full_text, normalized_parts


async def compile_message_payload(
    *,
    segments: Sequence[MessageSegment] | None,
    parts: Sequence[dict[str, JsonValue]] | None,
    session_row: SessionRow,
    bot_repo: BotRepository,
) -> CompiledMessagePayload:
    """将保序 `segments[]` 与结构化 `parts[]` 编译为内核标准消息载荷，严守出现顺序。"""
    acc = _SegmentAccumulator(
        text_pieces=[],
        serialized_segments=[],
        mentioned_bots=[],
        file_mentions=[],
        chat_mentions=[],
        commands=[],
        skills=[],
        image_ref_indices=[],
    )
    for position, segment in enumerate(segments or ()):
        await _append_segment(
            acc,
            segment,
            position=position,
            default_project_id=session_row.project_id,
            bot_repo=bot_repo,
        )

    normalized_parts = _validate_structured_parts(parts or ())
    if acc.image_ref_indices:
        image_part_count = sum(1 for part in normalized_parts if part.get("type") == "input_image")
        for ref_index in acc.image_ref_indices:
            if ref_index > image_part_count:
                raise SessionOperationError(
                    "INVALID_MESSAGE_PAYLOAD",
                    f"ImageRefSegment index {ref_index} exceeds input_image count ({image_part_count}) in parts.",
                    http_status=400,
                )
    raw_segments = tuple(segments or ())
    only_image_refs = bool(raw_segments) and all(isinstance(seg, ImageRefSegment) for seg in raw_segments)
    rendered_text, full_text, normalized_parts = _merge_text_and_parts(
        "".join(acc.text_pieces),
        normalized_parts,
        only_image_ref_segments=only_image_refs,
    )
    if not normalized_parts:
        raise SessionOperationError("INVALID_MESSAGE_PAYLOAD", "Message payload contains no text or structured parts.")

    return CompiledMessagePayload(
        rendered_text=rendered_text,
        full_text=full_text,
        parts=tuple(normalized_parts),
        serialized_segments=tuple(acc.serialized_segments),
        mentioned_bots=tuple(acc.mentioned_bots),
        file_mentions=tuple(acc.file_mentions),
        chat_mentions=tuple(acc.chat_mentions),
        commands=tuple(acc.commands),
        skills=tuple(acc.skills),
    )


__all__ = ["CompiledMessagePayload", "compile_message_payload"]
