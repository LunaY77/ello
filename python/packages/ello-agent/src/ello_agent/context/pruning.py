"""请求级工具输出与快照裁剪的纯函数：结构化 Header + 头 300 + 尾 1,200 字符、取消失败免疫与护缓存批量策略。

截断结果只取决于原始 content 与 metadata，与请求时刻、当前模型和水位位置无关；同一条消息一旦被裁剪，
之后每次请求中的字节都相同。
"""

from collections.abc import Sequence
from typing import cast

from ello_agent.messages import (
    BrowserPageRefPart,
    ComputerSnapshotRefPart,
    ContentPart,
    Message,
    is_image_part,
    is_snapshot_part,
    summarize_snapshot_part,
    text_part,
)

from .tokens import estimate_tokens

PRUNE_RESULT_CHARS = 2_000
PRUNE_HEAD_CHARS = 300
PRUNE_TAIL_CHARS = 1_200
PRUNED_IMAGE = "[Earlier image pruned. Read the file again if you need to see it.]"


def prune_snapshots(
    message: Message,
    *,
    prune_browser: bool = True,
    prune_computer: bool = True,
) -> Message:
    """将消息中指定的浏览器或桌面快照块压缩为单行摘要引用；不命中时原样返回。"""
    content = message.content
    if not isinstance(content, list):
        return message
    changed = False
    parts: list[ContentPart] = []
    for part in content:
        should_fold = (prune_browser and isinstance(part, BrowserPageRefPart) and is_snapshot_part(part)) or (
            prune_computer and isinstance(part, ComputerSnapshotRefPart) and is_snapshot_part(part)
        )
        if should_fold and isinstance(part, (BrowserPageRefPart, ComputerSnapshotRefPart)):
            parts.append(summarize_snapshot_part(part))
            changed = True
        else:
            parts.append(part)
    return message.with_content(parts) if changed else message


def prunable(message: Message) -> bool:
    """`prune_message` 是否会改变这条消息：含可裁剪快照，或任意工具结果（含失败输出）含图片/超长文本。"""
    content = message.content
    if isinstance(content, list) and message.role in ("tool", "user") and any(map(is_snapshot_part, content)):
        return True
    if message.role != "tool":
        return False
    if isinstance(content, list) and any(map(is_image_part, content)):
        return True
    return len(message.text) > PRUNE_RESULT_CHARS


def prune_message(message: Message) -> Message:
    """较早消息在视图中的样子：快照压缩为单行摘要；超长工具结果保留结构化 Header + 头 300 + 尾 1,200 字符。"""
    if not prunable(message):
        return message
    folded = prune_snapshots(message)
    if folded.role != "tool":
        return folded
    content = folded.content
    text = folded.text
    pruned = _pruned_text(text, outcome=folded.outcome, metadata=folded.metadata)
    if not isinstance(content, list):
        return folded.with_content(pruned)
    images = sum(map(is_image_part, content))
    if pruned != text:
        parts = [text_part(pruned), *(text_part(PRUNED_IMAGE) for _ in range(images))]
    else:
        parts = [text_part(PRUNED_IMAGE) if is_image_part(part) else part for part in content]
    return folded.with_content(parts)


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
    """水位从 old 前移到 new 时新裁剪的可裁剪消息个数；范围与 `prune_savings` 相同。"""
    return sum(map(prunable, history[max(start, old) : new]))


def _pruned_text(text: str, *, outcome: str | None, metadata: object) -> str:
    if len(text) <= PRUNE_RESULT_CHARS:
        return text
    total_lines = text.count("\n") + 1
    meta_parts = [f"outcome={outcome or 'unknown'}", f"lines={total_lines}", f"chars={len(text):,}"]
    if isinstance(metadata, dict):
        meta_dict = cast(dict[str, object], metadata)
        if isinstance(path := meta_dict.get("path"), str):
            meta_parts.append(f"path={path}")
        if isinstance(exit_code := meta_dict.get("exit_code"), int):
            meta_parts.append(f"exit_code={exit_code}")
    header = f"[Pruned tool output: {', '.join(meta_parts)}]"
    omitted = len(text) - PRUNE_HEAD_CHARS - PRUNE_TAIL_CHARS
    return (
        f"{header}\n"
        f"{text[:PRUNE_HEAD_CHARS]}\n"
        f"[... {omitted:,} middle chars omitted; kept first {PRUNE_HEAD_CHARS} and last {PRUNE_TAIL_CHARS} chars ...]\n"
        f"{text[-PRUNE_TAIL_CHARS:]}"
    )
