"""抽取窗口：从会话记录中选出游标之后的消息，渲染为抽取 Agent 的输入。"""

import json
from collections.abc import Sequence
from dataclasses import dataclass

from ello_agent.messages import Message, content_text, is_image_part
from ello_agent.session import MessageRecord, SessionRecord

MEMORY_TOOLS = frozenset({"memory_write", "memory_delete"})
_CLIP = 200
_CHARS_PER_TOKEN = 4


@dataclass(frozen=True)
class Window:
    """游标之后的消息；`end_seq` 是处理完之后的游标（最后一条记录的 seq + 1）。"""

    messages: tuple[Message, ...]
    end_seq: int
    wrote_memory: bool
    """窗口中模型已经成功修改过记忆：主 Agent 在处理记忆，后台抽取跳过这一段。"""


def select_window(records: Sequence[SessionRecord], extracted_seq: int) -> Window:
    """`seq >= extracted_seq` 的 message 记录。"""
    names: dict[str, str] = {}
    messages: list[Message] = []
    wrote = False
    for record in records:
        if not isinstance(record, MessageRecord):
            continue
        message = record.data
        for call in message.tool_calls:
            names[call.get("id", "")] = call.get("function", {}).get("name", "")
        if record.seq < extracted_seq:
            continue
        messages.append(message)
        if message.role == "tool" and message.outcome == "success":
            wrote = wrote or names.get(message.tool_call_id or "") in MEMORY_TOOLS
    return Window(messages=tuple(messages), end_seq=records[-1].seq + 1, wrote_memory=wrote)


def render_conversation(messages: Sequence[Message], max_tokens: int) -> str:
    """一行一个片段；超过 max_tokens（约 4 字符一个 token）时只保留最后一段：抽取关心用户最近说了什么。"""
    lines = [line for message in messages for line in _lines(message)]
    budget = max_tokens * _CHARS_PER_TOKEN
    kept: list[str] = []
    used = 0
    for line in reversed(lines):
        used += len(line) + 1
        if used > budget:
            break
        kept.append(line)
    if not kept and lines:
        kept.append(lines[-1][-budget:])
    return "\n".join(reversed(kept))


def extraction_input(index: str, conversation: str) -> str:
    """抽取 Agent 的用户消息：当前项目可见的记忆索引与渲染后的对话。"""
    return f"<memory-index>\n{index}\n</memory-index>\n\n<conversation>\n{conversation}\n</conversation>"


def _lines(message: Message) -> list[str]:
    match message.role:
        case "user":
            text = _with_images(message.chat.get("content"))
            if message.shell is not None:
                return [f"User ran: {message.shell.command} (exit {message.shell.exit_code})"]
            return [f"User: {text}"] if text else []
        case "assistant":
            found = [f"Assistant: {text}"] if (text := message.text.strip()) else []
            for call in message.tool_calls:
                function = call.get("function", {})
                found.append(f"Tool call: {function.get('name', '')}({_clip(_arguments(function))})")
            return found
        case "tool":
            return [f"Tool result: {_clip(_with_images(message.chat.get('content')))}"]
        case _:
            return []


def _with_images(content: object) -> str:
    if isinstance(content, list):
        parts = [part.get("text", "") if not is_image_part(part) else "[image]" for part in content]
        return "\n".join(part for part in parts if part).strip()
    return content_text(content).strip()


def _arguments(function: dict[str, object]) -> str:
    raw = function.get("arguments", "")
    return raw if isinstance(raw, str) else json.dumps(raw, ensure_ascii=False)


def _clip(text: str) -> str:
    flat = " ".join(text.split())
    return flat if len(flat) <= _CLIP else f"{flat[: _CLIP - 1]}…"
