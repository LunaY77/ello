"""消息的 token 估算：compaction 与请求级工具输出裁剪共用。"""

from collections.abc import Sequence

from pydantic_ai.messages import (
    ModelMessage,
    RetryPromptPart,
    SystemPromptPart,
    TextPart,
    ThinkingPart,
    ToolCallPart,
    ToolReturnPart,
    UserPromptPart,
)

from ello_server.agent.images import is_image

IMAGE_TOKENS = 2_000
"""每张图片固定计入的 token 数；按 base64 字符数估算会把一张截图算成数十万 token。"""

_CHARS_PER_TOKEN = 4


def estimate_tokens(messages: Sequence[ModelMessage]) -> int:
    """按字符数 ÷ 4 估算消息的 token 数，每张图片另计 IMAGE_TOKENS。"""
    parts = [part for message in messages for part in message.parts]
    return sum(map(_chars, parts)) // _CHARS_PER_TOKEN + sum(map(_images, parts)) * IMAGE_TOKENS


def _chars(part: object) -> int:
    match part:
        case SystemPromptPart() | TextPart() | ThinkingPart():
            return len(part.content)
        case UserPromptPart():
            return (
                len(part.content)
                if isinstance(part.content, str)
                else sum(len(item) for item in part.content if isinstance(item, str))
            )
        case ToolCallPart():
            return len(part.tool_name) + len(part.args_as_json_str())
        case ToolReturnPart():
            return len(part.model_response_str())
        case RetryPromptPart():
            return len(part.model_response())
        case _:
            return 0


def _images(part: object) -> int:
    match part:
        case UserPromptPart(content=content) if not isinstance(content, str):
            return sum(map(is_image, content))
        case ToolReturnPart():
            return sum(map(is_image, part.files))
        case _:
            return 0
