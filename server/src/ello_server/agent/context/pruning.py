"""请求级工具输出裁剪的纯函数：单个工具结果的截断规则、水位选择与节省量（ADR-0026）。

截断结果只取决于原始 content，与请求时刻、当前模型和水位位置无关；同一条消息一旦被裁剪，
之后每次请求中的字节都相同。
"""

from collections.abc import Sequence
from dataclasses import replace

from pydantic_ai.messages import ModelMessage, ModelRequest, ToolReturnPart

from ello_server.agent.images import is_image

from .tokens import estimate_tokens

PRUNE_RESULT_CHARS = 2_000
PRUNE_HEAD_CHARS = 1_000
PRUNED_IMAGE = "[Earlier image pruned. Read the file again if you need to see it.]"


def prune_part(part: ToolReturnPart) -> ToolReturnPart:
    """较早工具结果在视图中的样子：失败结果、短文本原样返回；长文本保留开头，图片换成占位文本。"""
    if not prunable(part):
        return part
    text = _pruned_text(part.model_response_str())
    if not part.files:
        return replace(part, content=text)
    items = [PRUNED_IMAGE if is_image(item) else item for item in part.content_items(mode="str")]
    if text != part.model_response_str():
        items = [text, *(item for item in items if item == PRUNED_IMAGE)]
    return replace(part, content=items)


def prunable(part: ToolReturnPart) -> bool:
    """`prune_part` 是否会改变这个结果。"""
    if part.outcome != "success":
        return False
    return bool(part.files) or len(part.model_response_str()) > PRUNE_RESULT_CHARS


def prune_message(message: ModelMessage) -> ModelMessage:
    """对请求中的每个工具结果应用 `prune_part`；没有可裁剪结果的消息原样返回。"""
    if not isinstance(message, ModelRequest) or not any(_prunable_parts(message)):
        return message
    return replace(message, parts=[prune_part(p) if isinstance(p, ToolReturnPart) else p for p in message.parts])


def choose_prune_mark(history: Sequence[ModelMessage], *, start: int, keep_recent_tokens: int) -> int:
    """候选水位：从末尾向前累计估算 token，达到 keep_recent_tokens 处的索引；到 start 仍未达到时返回 start。"""
    index, kept = len(history), 0
    while index > start and kept < keep_recent_tokens:
        index -= 1
        kept += estimate_tokens(history[index : index + 1])
    return index if kept >= keep_recent_tokens else start


def prune_savings(history: Sequence[ModelMessage], *, start: int, old: int, new: int) -> int:
    """水位从 old 前移到 new 能省下的估算 token；只计入视图中的消息 `history[max(start, old):new]`。"""
    window = history[max(start, old) : new]
    return estimate_tokens(window) - estimate_tokens([prune_message(message) for message in window])


def newly_pruned(history: Sequence[ModelMessage], *, start: int, old: int, new: int) -> int:
    """水位从 old 前移到 new 时新裁剪的工具结果个数；范围与 `prune_savings` 相同。"""
    return sum(len(_prunable_parts(message)) for message in history[max(start, old) : new])


def _prunable_parts(message: ModelMessage) -> list[ToolReturnPart]:
    if not isinstance(message, ModelRequest):
        return []
    return [part for part in message.parts if isinstance(part, ToolReturnPart) and prunable(part)]


def _pruned_text(text: str) -> str:
    if len(text) <= PRUNE_RESULT_CHARS:
        return text
    return (
        f"{text[:PRUNE_HEAD_CHARS]}\n[Earlier tool output pruned: showing the first {PRUNE_HEAD_CHARS:,} of "
        f"{len(text):,} characters. Run the tool again if you need the rest.]"
    )
