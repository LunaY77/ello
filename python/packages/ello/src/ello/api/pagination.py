"""统一游标分页编解码器（严格 Base64 validate=True）。"""

import base64

from .errors import Fault


def encode_cursor(*parts: object) -> str:
    """将键元组编码为 URL-safe Base64 游标字符串。"""
    raw = "|".join(str(part) for part in parts).encode()
    return base64.urlsafe_b64encode(raw).decode()


def decode_cursor_parts(cursor: str | None, count: int) -> list[str] | None:
    """严格解码 Base64 游标并校验字段数量，非法时抛出 400 Fault。"""
    if not cursor:
        return None
    try:
        values = base64.b64decode(cursor, altchars=b"-_", validate=True).decode().split("|")
    except ValueError as exc:
        raise Fault(400, "A0004", "Invalid cursor") from exc
    if len(values) != count:
        raise Fault(400, "A0004", "Invalid cursor")
    return values


def decode_int_cursor(cursor: str | None) -> int | None:
    """解码单整数字段游标并校验非负。"""
    values = decode_cursor_parts(cursor, 1)
    if values is None:
        return None
    try:
        parsed = int(values[0])
    except ValueError as exc:
        raise Fault(400, "A0004", "Invalid cursor") from exc
    if parsed < 0:
        raise Fault(400, "A0004", "Invalid cursor")
    return parsed


def decode_pair_cursor(cursor: str | None) -> tuple[str, str] | None:
    """解码双字符串键游标（如 updated_at|id 或 started_at|id）。"""
    values = decode_cursor_parts(cursor, 2)
    if values is None:
        return None
    return (values[0], values[1])
