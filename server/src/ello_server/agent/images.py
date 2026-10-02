"""图片输入：用户输入的类型与校验、图片格式识别，以及模型不接受图片时的视图降级。"""

from collections.abc import Sequence
from dataclasses import replace

from pydantic_ai.messages import (
    BinaryContent,
    ImageUrl,
    ModelMessage,
    ModelRequest,
    TextContent,
    ToolReturnPart,
    UserContent,
    UserPromptPart,
)

from ello_server.errors import ImageInputUnsupportedError, InvalidInputError

type UserInput = str | Sequence[UserContent]
"""Pydantic AI 原生 `UserPromptPart.content` 的类型：文本，或文本与图片的序列。"""

MAX_IMAGE_BYTES = 3_932_160
"""单张图片的字节上限（3.75 MB）：base64 编码后恰好是 Anthropic 的 5 MB 上限。"""

IMAGE_MEDIA_TYPES = frozenset({"image/png", "image/jpeg", "image/gif", "image/webp"})
IMAGE_OMITTED = "[image omitted: the current model does not accept images]"

_SIGNATURES = (
    (b"\x89PNG\r\n\x1a\n", "image/png"),
    (b"\xff\xd8\xff", "image/jpeg"),
    (b"GIF87a", "image/gif"),
    (b"GIF89a", "image/gif"),
)


def sniff_image_type(data: bytes) -> str | None:
    """按文件头识别 PNG、JPEG、GIF、WebP，返回 media type；不是这四种图片时返回 None。"""
    for signature, media_type in _SIGNATURES:
        if data.startswith(signature):
            return media_type
    if data[:4] == b"RIFF" and data[8:12] == b"WEBP":
        return "image/webp"
    return None


def is_image(item: object) -> bool:
    """是否为模型内容中的图片（`BinaryContent` 或 `ImageUrl`）。"""
    return isinstance(item, BinaryContent | ImageUrl)


def validate_user_input(user_input: UserInput, *, image_input: bool) -> None:
    """校验用户输入的元素类型、图片格式与体积；纯文本总是合法。

    Raises:
        InvalidInputError: 空序列、不支持的元素、非法或超限的图片。
        ImageInputUnsupportedError: 输入含图片而当前模型不接受图片。
    """
    if isinstance(user_input, str):
        return
    if not user_input:
        raise InvalidInputError("User input must not be an empty sequence")
    for index, item in enumerate(user_input):
        _validate_item(index, item)
    if not image_input and any(is_image(item) for item in user_input):
        raise ImageInputUnsupportedError()


def _validate_item(index: int, item: object) -> None:
    match item:
        case str() | TextContent():
            return
        case BinaryContent():
            if item.media_type not in IMAGE_MEDIA_TYPES:
                raise InvalidInputError(f"Input item {index}: unsupported media type {item.media_type!r}")
            if len(item.data) > MAX_IMAGE_BYTES:
                raise InvalidInputError(
                    f"Input item {index}: image is {len(item.data)} bytes, larger than the 3.75 MB image limit"
                )
        case ImageUrl():
            if not item.url.startswith(("http://", "https://")):
                raise InvalidInputError(f"Input item {index}: image URL must use http or https")
            try:
                media_type = item.media_type
            except ValueError:
                raise InvalidInputError(f"Input item {index}: cannot infer the image type from the URL") from None
            if media_type not in IMAGE_MEDIA_TYPES:
                raise InvalidInputError(f"Input item {index}: unsupported media type {media_type!r}")
        case _:
            raise InvalidInputError(f"Input item {index}: unsupported content {type(item).__name__}")


def omit_images(message: ModelMessage) -> ModelMessage:
    """把请求中用户输入与工具结果里的图片换成占位文本；不含图片的消息原样返回。"""
    if not isinstance(message, ModelRequest) or not any(map(_has_image, message.parts)):
        return message
    return replace(message, parts=[_omit_part_images(part) for part in message.parts])


def _has_image(part: object) -> bool:
    match part:
        case UserPromptPart(content=content) if not isinstance(content, str):
            return any(map(is_image, content))
        case ToolReturnPart():
            return bool(part.files)
        case _:
            return False


def _omit_part_images[PartT](part: PartT) -> PartT:
    match part:
        case UserPromptPart(content=content) if not isinstance(content, str):
            return replace(part, content=[IMAGE_OMITTED if is_image(item) else item for item in content])
        case ToolReturnPart() if part.files:
            return replace(part, content=[IMAGE_OMITTED if is_image(item) else item for item in part.content_items()])
        case _:
            return part
