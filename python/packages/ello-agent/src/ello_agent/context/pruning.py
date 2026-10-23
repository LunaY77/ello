"""请求级工具输出裁剪的纯函数：单个工具结果的截断规则、水位选择与节省量（ADR-0026）。

截断结果只取决于原始 content，与请求时刻、当前模型和水位位置无关；同一条消息一旦被裁剪，
之后每次请求中的字节都相同。
"""

from collections.abc import Sequence

from ello_agent.messages import Message, is_image_part, text_part

from .tokens import estimate_tokens

PRUNE_RESULT_CHARS = 2_000
PRUNE_HEAD_CHARS = 1_000
PRUNED_IMAGE = "[Earlier image pruned. Read the file again if you need to see it.]"


def prunable(message: Message) -> bool:
    """`prune_message` 是否会改变这条消息：成功的工具结果含图片，或文本超过 PRUNE_RESULT_CHARS。"""
    if message.role != "tool" or message.outcome != "success":
        return False
    content = message.chat.get("content")
    if isinstance(content, list) and any(map(is_image_part, content)):
        return True
    return len(message.text) > PRUNE_RESULT_CHARS


def prune_message(message: Message) -> Message:
    """较早工具结果在视图中的样子：失败结果、短文本原样返回；长文本保留开头，图片换成占位文本。"""
    if not prunable(message):
        return message
    content = message.chat.get("content")
    text = message.text
    pruned = _pruned_text(text)
    if not isinstance(content, list):
        return message.with_chat({**message.chat, "content": pruned})
    images = sum(map(is_image_part, content))
    if pruned != text:
        parts = [text_part(pruned), *(text_part(PRUNED_IMAGE) for _ in range(images))]
    else:
        parts = [text_part(PRUNED_IMAGE) if is_image_part(part) else part for part in content]
    return message.with_chat({**message.chat, "content": parts})


def choose_prune_mark(history: Sequence[Message], *, start: int, keep_recent_tokens: int) -> int:
    """候选水位：从末尾向前累计估算 token，达到 keep_recent_tokens 处的索引；到 start 仍未达到时返回 start。"""
    index, kept = len(history), 0
    while index > start and kept < keep_recent_tokens:
        index -= 1
        kept += estimate_tokens(history[index : index + 1])
    return index if kept >= keep_recent_tokens else start


def prune_savings(history: Sequence[Message], *, start: int, old: int, new: int) -> int:
    """水位从 old 前移到 new 能省下的估算 token；只计入视图中的消息 `history[max(start, old):new]`。"""
    window = history[max(start, old) : new]
    return estimate_tokens(window) - estimate_tokens([prune_message(message) for message in window])


def newly_pruned(history: Sequence[Message], *, start: int, old: int, new: int) -> int:
    """水位从 old 前移到 new 时新裁剪的工具结果个数；范围与 `prune_savings` 相同。"""
    return sum(map(prunable, history[max(start, old) : new]))


def _pruned_text(text: str) -> str:
    if len(text) <= PRUNE_RESULT_CHARS:
        return text
    return (
        f"{text[:PRUNE_HEAD_CHARS]}\n[Earlier tool output pruned: showing the first {PRUNE_HEAD_CHARS:,} of "
        f"{len(text):,} characters. Run the tool again if you need the rest.]"
    )
