"""消息的 token 估算：compaction 与请求级工具输出裁剪共用。"""

from collections.abc import Sequence
from functools import lru_cache

import tiktoken
from loguru import logger

from ello_agent.messages import (
    AssistantMessageItem,
    Content,
    FunctionCallItem,
    FunctionCallOutputItem,
    InputImagePart,
    InputTextPart,
    Message,
    OutputTextPart,
    ReasoningItem,
    RefusalPart,
    SystemMessageItem,
    UserMessageItem,
    render_content_part,
)

IMAGE_TOKENS = 2_000
"""每张图片固定计入的 token 数；按 base64 字符数估算会把一张截图算成数十万 token。"""


@lru_cache(maxsize=1)
def _get_encoding() -> tiktoken.Encoding | None:
    try:
        return tiktoken.get_encoding("cl100k_base")
    except Exception as exc:  # noqa: BLE001
        logger.warning("Failed to load tiktoken encoding; falling back to heuristic estimator: {}", exc)
        return None


def _count_text(text: str) -> int:
    if not text:
        return 0
    if (encoding := _get_encoding()) is not None:
        return len(encoding.encode(text, disallowed_special=()))
    # 离线降级：CJK 字符按约 1.5 字/token，ASCII 按 4 字符/token 估算。
    ascii_chars = sum(1 for ch in text if ord(ch) < 128)
    non_ascii = len(text) - ascii_chars
    return max(1, ascii_chars // 4 + (non_ascii * 2) // 3)


def _count_content(content: Content) -> int:
    if isinstance(content, str):
        return _count_text(content)
    tokens = 0
    for raw_part in content:
        for part in render_content_part(raw_part):
            match part:
                case InputTextPart(text=text) | OutputTextPart(text=text):
                    tokens += _count_text(text)
                case RefusalPart(refusal=refusal):
                    tokens += _count_text(refusal)
                case InputImagePart():
                    tokens += IMAGE_TOKENS
                case _:
                    pass
    return tokens


def estimate_tokens(messages: Sequence[Message]) -> int:
    """使用 tiktoken 估算消息的 token 数，每张图片另计 IMAGE_TOKENS。"""
    tokens = 0
    for message in messages:
        match message.item:
            case UserMessageItem(content=content) | AssistantMessageItem(content=content):
                tokens += _count_content(content)
            case SystemMessageItem(content=content):
                tokens += _count_text(content)
            case FunctionCallOutputItem(output=output):
                tokens += _count_content(output)
            case FunctionCallItem(name=name, arguments=arguments):
                tokens += _count_text(name) + _count_text(arguments)
            case ReasoningItem(summary=summary, encrypted_content=encrypted):
                tokens += _count_text(encrypted or "")
                tokens += sum(_count_text(part.text) for part in summary)
    return tokens
