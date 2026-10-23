"""图片输入：用户输入的类型与校验、图片格式识别，以及模型不接受图片时的视图降级。"""

import base64
import binascii
import mimetypes
from collections.abc import Sequence
from urllib.parse import urlsplit

from ello_agent.errors import ImageInputUnsupportedError, InvalidInputError

from .messages import ContentPart, JsonObject, Message, image_url, is_image_part, text_part

type UserInput = str | Sequence[ContentPart]
"""user 消息的 content：文本，或 LiteLLM 内容块（`text`、`image_url`）的序列。"""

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


def image_part(data: bytes, media_type: str) -> JsonObject:
    """把图片字节编码为 data URL 内容块。"""
    url = f"data:{media_type};base64,{base64.b64encode(data).decode()}"
    return {"type": "image_url", "image_url": {"url": url}}


def decode_data_url(url: str) -> tuple[str, bytes] | None:
    """解析 base64 data URL，返回 media type 与字节；不是合法的 base64 data URL 时返回 None。"""
    if not url.startswith("data:"):
        return None
    header, sep, payload = url[5:].partition(",")
    media_type, _, encoding = header.partition(";")
    if not sep or encoding != "base64":
        return None
    try:
        return media_type, base64.b64decode(payload, validate=True)
    except (binascii.Error, ValueError):
        return None


def validate_user_input(user_input: UserInput, *, image_input: bool) -> None:
    """校验用户输入的内容块类型、图片格式与体积；纯文本总是合法。

    Raises:
        InvalidInputError: 空序列、不支持的内容块、非法或超限的图片。
        ImageInputUnsupportedError: 输入含图片而当前模型不接受图片。
    """
    if isinstance(user_input, str):
        return
    if not user_input:
        raise InvalidInputError("User input must not be an empty sequence")
    for index, part in enumerate(user_input):
        _validate_part(index, part)
    if not image_input and any(map(is_image_part, user_input)):
        raise ImageInputUnsupportedError()


def _validate_part(index: int, part: object) -> None:
    if not isinstance(part, dict):
        raise InvalidInputError(f"Input item {index}: unsupported content {type(part).__name__}")
    match part.get("type"):
        case "text" if isinstance(part.get("text"), str):
            return
        case "image_url" if isinstance(part.get("image_url"), dict | str):
            _validate_image(index, image_url(part))
        case kind:
            raise InvalidInputError(f"Input item {index}: unsupported content type {kind!r}")


def _validate_image(index: int, url: object) -> None:
    if not isinstance(url, str):
        raise InvalidInputError(f"Input item {index}: image URL must be a string")
    if url.startswith("data:"):
        decoded = decode_data_url(url)
        if decoded is None:
            raise InvalidInputError(f"Input item {index}: image data URL must be base64 encoded")
        media_type, data = decoded
        if media_type not in IMAGE_MEDIA_TYPES:
            raise InvalidInputError(f"Input item {index}: unsupported media type {media_type!r}")
        if len(data) > MAX_IMAGE_BYTES:
            raise InvalidInputError(
                f"Input item {index}: image is {len(data)} bytes, larger than the 3.75 MB image limit"
            )
        return
    if not url.startswith(("http://", "https://")):
        raise InvalidInputError(f"Input item {index}: image URL must use http, https or a data URL")
    media_type = mimetypes.guess_type(urlsplit(url).path)[0]
    if media_type is None:
        raise InvalidInputError(f"Input item {index}: cannot infer the image type from the URL")
    if media_type not in IMAGE_MEDIA_TYPES:
        raise InvalidInputError(f"Input item {index}: unsupported media type {media_type!r}")


def omit_images(message: Message) -> Message:
    """把 user 与 tool 消息里的图片换成占位文本；不含图片的消息原样返回。"""
    content = message.chat.get("content")
    if message.role not in ("user", "tool") or not isinstance(content, list) or not any(map(is_image_part, content)):
        return message
    parts = [text_part(IMAGE_OMITTED) if is_image_part(part) else part for part in content]
    return message.with_chat({**message.chat, "content": parts})
