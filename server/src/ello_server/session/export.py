"""export：把会话记录渲染为可读的 Markdown，或去掉 provider 内部元数据的 JSONL。"""

import dataclasses
from collections.abc import Sequence
from pathlib import Path
from typing import Literal

from pydantic_ai.messages import (
    BinaryContent,
    ImageUrl,
    ModelRequest,
    ModelRequestPart,
    ModelResponse,
    ModelResponsePart,
    RetryPromptPart,
    TextContent,
    TextPart,
    ThinkingPart,
    ToolCallPart,
    ToolReturnPart,
    UserContent,
    UserPromptPart,
)

from ello_server.agent.tools import ToolRegistry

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
        if isinstance(record, MessageRecord) and isinstance(record.data, ModelRequest):
            for part in record.data.parts:
                if isinstance(part, UserPromptPart):
                    speak("User", _user_text(part.content))
        elif isinstance(record, MessageRecord) and isinstance(record.data, ModelResponse):
            for part in record.data.parts:
                if isinstance(part, TextPart) and part.content.strip():
                    speak("Assistant", part.content)
                elif isinstance(part, ToolCallPart):
                    outcome = _outcome(tools, results.get(part.tool_call_id))
                    tool_line(f"- `{_clip(_call(tools, part, cwd))}` → {_clip(outcome)}")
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
    """把会话记录序列化为 JSONL，每行一条记录；去掉 provider 内部元数据（签名、provider 的 id 与细节）。"""
    lines: list[bytes] = []
    for record in records:
        if isinstance(record, MessageRecord):
            record = record.model_copy(update={"data": _strip(record.data)})
        lines.append(RECORD.dump_json(record, exclude_none=True))
    return b"".join(line + b"\n" for line in lines).decode()


def _results(records: Sequence[SessionRecord]) -> dict[str, ToolReturnPart | RetryPromptPart]:
    results: dict[str, ToolReturnPart | RetryPromptPart] = {}
    for record in records:
        if isinstance(record, MessageRecord) and isinstance(record.data, ModelRequest):
            for part in record.data.parts:
                if isinstance(part, ToolReturnPart | RetryPromptPart) and part.tool_call_id:
                    results[part.tool_call_id] = part
    return results


def _user_text(content: str | Sequence[UserContent]) -> str:
    if isinstance(content, str):
        return content
    pieces: list[str] = []
    for item in content:
        if isinstance(item, str):
            pieces.append(item)
        elif isinstance(item, TextContent):
            pieces.append(item.content)
        elif isinstance(item, BinaryContent):
            pieces.append(f"[image: {item.media_type}]")
        elif isinstance(item, ImageUrl):
            pieces.append(f"[image: {item.url}]")
    return "\n\n".join(pieces)


def _call(tools: ToolRegistry, part: ToolCallPart, cwd: Path) -> str:
    display = tools.describe_call(part, cwd)
    return f"{display.title} {display.summary}".strip()


def _outcome(tools: ToolRegistry, result: ToolReturnPart | RetryPromptPart | None) -> str:
    if result is None:
        return "no result"
    if isinstance(result, RetryPromptPart):
        return "invalid call"
    if result.outcome != "success":
        content = result.content
        message = content.get("message") if isinstance(content, dict) else content
        return f"failed: {message}"
    return tools.describe_result(result) or "done"


def _clip(text: str) -> str:
    flat = " ".join(str(text).split())
    return flat if len(flat) <= _LINE_MAX else flat[: _LINE_MAX - 1] + "…"


def _strip(message: ModelRequest | ModelResponse) -> ModelRequest | ModelResponse:
    if isinstance(message, ModelResponse):
        parts = [_strip_response_part(part) for part in message.parts]
        return dataclasses.replace(
            message, parts=parts, provider_details=None, provider_response_id=None, provider_url=None
        )
    return dataclasses.replace(message, parts=[_strip_request_part(part) for part in message.parts])


def _strip_response_part(part: ModelResponsePart) -> ModelResponsePart:
    if isinstance(part, ThinkingPart):
        return dataclasses.replace(part, id=None, provider_details=None, signature=None)
    if isinstance(part, TextPart | ToolCallPart):
        return dataclasses.replace(part, id=None, provider_details=None)
    return part


def _strip_request_part(part: ModelRequestPart) -> ModelRequestPart:
    if isinstance(part, UserPromptPart) and not isinstance(part.content, str):
        content = [
            dataclasses.replace(item, vendor_metadata=None) if isinstance(item, BinaryContent) else item
            for item in part.content
        ]
        return dataclasses.replace(part, content=content)
    return part
