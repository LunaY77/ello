"""单调递增 Crockford Base32 ULID 与 v4 会话/节点/回退标识生成。"""

import re
import secrets
import threading
import time
from datetime import datetime

_ALPHABET = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
_TIME_MAX = (1 << 48) - 1
_RAND_MAX = (1 << 80) - 1
_V4_SESSION_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_-]{3,63}$")

_LOCK = threading.Lock()
_LAST_MS = -1
_LAST_RAND = 0


def _encode_base32(value: int, length: int) -> str:
    chars = ["0"] * length
    remaining = value
    for index in range(length - 1, -1, -1):
        chars[index] = _ALPHABET[remaining & 0x1F]
        remaining >>= 5
    return "".join(chars)


def new_ulid(at: datetime | None = None) -> str:
    """生成 26 位时间有序、同毫秒内单调递增的 Crockford Base32 ULID。"""
    global _LAST_MS, _LAST_RAND
    ms = int(at.timestamp() * 1000) if at is not None else time.time_ns() // 1_000_000
    if not 0 <= ms <= _TIME_MAX:
        raise ValueError(f"ULID timestamp out of 48-bit range: {ms}")
    with _LOCK:
        if ms <= _LAST_MS:
            ms = _LAST_MS
            _LAST_RAND += 1
            if _LAST_RAND > _RAND_MAX:
                ms += 1
                _LAST_MS = ms
                _LAST_RAND = secrets.randbits(80)
        else:
            _LAST_MS = ms
            _LAST_RAND = secrets.randbits(80)
        rand = _LAST_RAND
    return f"{_encode_base32(ms, 10)}{_encode_base32(rand, 16)}"


def new_v4_session_id(at: datetime | None = None) -> str:
    """生成带 `ses_` 前缀的 v4 会话 ID。"""
    return f"ses_{new_ulid(at)}"


def new_node_id(at: datetime | None = None) -> str:
    """生成带 `nd_` 前缀的 DAG 节点 ID。"""
    return f"nd_{new_ulid(at)}"


def new_rewind_id(at: datetime | None = None) -> str:
    """生成带 `rw_` 前缀的非破坏性回退 ID。"""
    return f"rw_{new_ulid(at)}"


def valid_v4_session_id(value: str) -> bool:
    """校验 v4 会话 ID（安全文件名字符，支持 `ses_<ULID>` 与 32 位十六进制）。"""
    return isinstance(value, str) and _V4_SESSION_ID_RE.fullmatch(value) is not None


__all__ = [
    "new_node_id",
    "new_rewind_id",
    "new_ulid",
    "new_v4_session_id",
    "valid_v4_session_id",
]
