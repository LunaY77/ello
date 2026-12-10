# pyright: strict
"""统一游标分页编解码器（严格 Base64 validate=True，异常收口为领域 `InvalidRequestError`）。"""

from __future__ import annotations

import base64

from .errors import InvalidRequestError


def encode_cursor(*parts: object) -> str:
    """将键元组编码为 URL-safe Base64 游标字符串。"""
    raw = "|".join(str(part) for part in parts).encode("utf-8")
    return base64.urlsafe_b64encode(raw).decode("ascii")


def decode_cursor_parts(cursor: str | None, count: int) -> list[str] | None:
    """严格解码 Base64 游标并校验字段数量，非法时抛出 `InvalidRequestError`。"""
    if not cursor:
        return None
    try:
        # 严格校验 Base64 字符集与 UTF-8 编码，避免宽松解码吞掉客户端篡改或截断的脏游标
        raw_bytes = base64.b64decode(cursor, altchars=b"-_", validate=True)
        values = raw_bytes.decode("utf-8").split("|")
    except (ValueError, UnicodeDecodeError) as exc:
        raise InvalidRequestError("Invalid cursor") from exc
    if len(values) != count or any(not part for part in values):
        raise InvalidRequestError("Invalid cursor")
    return values


def decode_int_cursor(cursor: str | None) -> int | None:
    """解码单整数字段游标并校验非负。"""
    values = decode_cursor_parts(cursor, 1)
    if values is None:
        return None
    try:
        parsed = int(values[0])
    except ValueError as exc:
        raise InvalidRequestError("Invalid cursor") from exc
    if parsed < 0:
        raise InvalidRequestError("Invalid cursor")
    return parsed


def decode_pair_cursor(cursor: str | None) -> tuple[str, str] | None:
    """解码双字符串键游标（如 `updated_at|id` 或 `created_at|id`）。"""
    values = decode_cursor_parts(cursor, 2)
    if values is None:
        return None
    return (values[0], values[1])


__all__ = [
    "decode_cursor_parts",
    "decode_int_cursor",
    "decode_pair_cursor",
    "encode_cursor",
]
