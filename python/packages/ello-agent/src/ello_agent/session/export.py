"""export：把会话记录渲染为可读的 Markdown，或去掉 provider 内部元数据的 JSONL。"""

from collections.abc import Sequence
from pathlib import Path
from typing import Literal

from ello_agent.images import decode_data_url
from ello_agent.messages import JsonObject, Message, image_url, is_image_part
from ello_agent.tools import ToolRegistry, call_name

from .records import (
    RECORD,
    CompactionRecord,
    MessageRecord,
    RunEndedRecord,
    SessionHeader,
    SessionRecord,
    SessionUpdatedRecord,
    session_params,
)

type ExportFormat = Literal["markdown", "jsonl"]

EXPORT_MAX_BYTES = 64 * 1024 * 1024
"""导出内容的 UTF-8 字节数上限；协议层在返回前检查。"""

_LINE_MAX = 100


def export_markdown(records: Sequence[SessionRecord], *, tools: ToolRegistry) -> str:
    """把会话记录渲染为可读的 Markdown：对话文本、工具调用摘要和运行结果，不含 provider 元数据。"""
    header = records[0].data
    assert isinstance(header, SessionHeader)
    params = session_params(records)
    cwd = Path(header.cwd)
    blocks = [
        f"# {params.title or header.id}",
        "\n".join(
            [
                f"- Session: {header.id}",
                f"- Directory: {header.cwd}",
                f"- Agent: {header.agent}",
                f"- Model: {params.model}",
                f"- Created: {header.created_at.isoformat().replace('+00:00', 'Z')}",
            ]
        ),
    ]
    results = _results(records)
    role: str | None = None
    tool_block: list[str] | None = None
    model = header.model

    def heading(speaker: str) -> None:
        nonlocal role, tool_block
        if role != speaker:
            blocks.append(f"## {speaker}")
            role, tool_block = speaker, None

    def speak(speaker: str, text: str) -> None:
        nonlocal tool_block
        heading(speaker)
        blocks.append(text)
        tool_block = None

    def tool_line(line: str) -> None:
        nonlocal tool_block
        heading("Assistant")
        if tool_block is None:
            tool_block = []
            blocks.append("")
        tool_block.append(line)
        blocks[-1] = "\n".join(tool_block)

    def note(text: str) -> None:
        nonlocal role, tool_block
        blocks.append(text)
        role, tool_block = None, None

    for record in records[1:]:
        if isinstance(record, MessageRecord) and record.data.role == "user":
            speak("User", _user_text(record.data.chat.get("content")))
        elif isinstance(record, MessageRecord) and record.data.role == "assistant":
            if (text := record.data.text).strip():
                speak("Assistant", text)
            for call in record.data.tool_calls:
                outcome = _outcome(tools, call_name(call), results.get(call["id"]))
                tool_line(f"- `{_clip(_call(tools, call, cwd))}` → {_clip(outcome)}")
            # TODO(code-mode)：run_code 结果中的嵌套调用缩进两格逐行输出。
        elif isinstance(record, CompactionRecord):
            note("---\n*Earlier messages were compacted.*")
        elif isinstance(record, RunEndedRecord):
            ended = record.data
            if ended.status == "failed":
                code = ended.error_code.value if ended.error_code is not None else "unknown"
                note(f"> Run failed ({code}): {ended.error_message or ''}".rstrip())
            elif ended.status != "completed":
                note(f"> Run {ended.status}.")
        elif isinstance(record, SessionUpdatedRecord) and record.data.model != model:
            model = record.data.model
            note(f"*Model switched to {model}.*")
    return "\n\n".join(blocks) + "\n"


def export_jsonl(records: Sequence[SessionRecord]) -> str:
    """把会话记录序列化为 JSONL，每行一条记录；去掉 provider 内部元数据（thinking 签名、被加密的推理块）。"""
    lines: list[bytes] = []
    for record in records:
        if isinstance(record, MessageRecord):
            record = record.model_copy(update={"data": _strip(record.data)})
        lines.append(RECORD.dump_json(record, exclude_none=True))
    return b"".join(line + b"\n" for line in lines).decode()


def _results(records: Sequence[SessionRecord]) -> dict[str, Message]:
    return {
        call_id: record.data
        for record in records
        if isinstance(record, MessageRecord) and (call_id := record.data.tool_call_id)
    }


def _user_text(content: object) -> str:
    if isinstance(content, str):
        return content
    pieces: list[str] = []
    for part in content if isinstance(content, list) else ():
        if is_image_part(part):
            url = image_url(part)
            decoded = decode_data_url(url)
            pieces.append(f"[image: {decoded[0] if decoded else url}]")
        elif isinstance(part, dict) and part.get("type") == "text":
            pieces.append(part["text"])
    return "\n\n".join(pieces)


def _call(tools: ToolRegistry, call: JsonObject, cwd: Path) -> str:
    display = tools.describe_call(call, cwd)
    return f"{display.title} {display.summary}".strip()


def _outcome(tools: ToolRegistry, name: str, result: Message | None) -> str:
    if result is None:
        return "no result"
    if result.outcome == "retry":
        return "invalid call"
    if result.outcome == "failed":
        metadata = result.metadata
        message = metadata.get("message") if isinstance(metadata, dict) else None
        return f"failed: {message if message is not None else result.text}"
    return tools.describe_result(name, result) or "done"


def _clip(text: str) -> str:
    flat = " ".join(str(text).split())
    return flat if len(flat) <= _LINE_MAX else flat[: _LINE_MAX - 1] + "…"


def _strip(message: Message) -> Message:
    blocks = message.chat.get("thinking_blocks")
    if message.role != "assistant" or not blocks:
        return message
    kept = [{"type": "thinking", "thinking": b.get("thinking", "")} for b in blocks if b.get("type") == "thinking"]
    chat = {key: value for key, value in message.chat.items() if key != "thinking_blocks"}
    return message.with_chat({**chat, "thinking_blocks": kept} if kept else chat)
