"""消息的 token 估算：compaction 与请求级工具输出裁剪共用。"""

import json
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
    JsonObject,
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
ENCRYPTED_REASONING_PLACEHOLDER_TOKENS = 64
"""加密推理密文不走 BPE 估算，改用固定占位避免高估。"""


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


def estimate_tool_schemas_tokens(tool_specs: Sequence[JsonObject]) -> int:
    """估算请求中携带的工具 schema 定义占用的固定 token 数。"""
    if not tool_specs:
        return 0
    return _count_text(json.dumps(list(tool_specs), separators=(",", ":"), ensure_ascii=False))


def estimate_tokens(
    messages: Sequence[Message],
    *,
    tool_specs: Sequence[JsonObject] = (),
    safety_factor: float = 1.0,
) -> int:
    """使用 tiktoken 估算消息与工具 schema 的 token 数，跳过密文 BPE 并按需应用安全系数。"""
    tokens = estimate_tool_schemas_tokens(tool_specs)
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
                if encrypted:
                    tokens += ENCRYPTED_REASONING_PLACEHOLDER_TOKENS
                tokens += sum(_count_text(part.text) for part in summary)
    if safety_factor > 1.0:
        return int(tokens * safety_factor)
    return tokens
