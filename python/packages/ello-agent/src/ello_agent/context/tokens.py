"""消息的 token 估算：compaction 与请求级工具输出裁剪共用。"""

from collections.abc import Iterable, Sequence

from ello_agent.messages import Message, is_image_part

IMAGE_TOKENS = 2_000
"""每张图片固定计入的 token 数；按 base64 字符数估算会把一张截图算成数十万 token。"""

_CHARS_PER_TOKEN = 4


def estimate_tokens(messages: Sequence[Message]) -> int:
    """按字符数 ÷ 4 估算消息的 token 数，每张图片另计 IMAGE_TOKENS。"""
    chars = images = 0
    for message in messages:
        chat = message.chat
        content = chat.get("content")
        if isinstance(content, str):
            chars += len(content)
        elif isinstance(content, list):
            chars += sum(len(part.get("text") or "") for part in _dicts(content))
            images += sum(map(is_image_part, content))
        chars += len(chat.get("reasoning_content") or "")
        chars += sum(len(block.get("thinking") or "") for block in _dicts(chat.get("thinking_blocks") or ()))
        for call in _dicts(chat.get("tool_calls") or ()):
            function = call.get("function") or {}
            chars += len(function.get("name") or "") + len(function.get("arguments") or "")
    return chars // _CHARS_PER_TOKEN + images * IMAGE_TOKENS


def _dicts(items: Iterable[object]) -> list[dict]:
    return [item for item in items if isinstance(item, dict)]
