# pyright: strict
"""确定性规范 JSON SHA-256 `args_hash` 计算与常量时间防篡改校验。"""

from __future__ import annotations

import hashlib
import hmac
import json
from collections.abc import Mapping
from typing import Any

from ello.db.v2_schema import InboxKind


def canonical_json_bytes(data: Any) -> bytes:
    """将任意 JSON 兼容结构序列化为确定性规范 UTF-8 字节串（键排序、无多余空白）。"""
    serialized = json.dumps(data, sort_keys=True, separators=(",", ":"), ensure_ascii=False)
    return serialized.encode("utf-8")


def compute_args_hash(kind: InboxKind, payload: Mapping[str, Any]) -> str:
    """基于 `(kind, payload)` 计算确定性 SHA-256 十六进制防篡改摘要。"""
    envelope: dict[str, Any] = {"kind": kind, "payload": dict(payload)}
    return hashlib.sha256(canonical_json_bytes(envelope)).hexdigest()


def verify_args_hash(expected: str | None, actual: str | None) -> bool:
    """使用常量时间比较校验两组 `args_hash` 是否完全一致。"""
    if not expected or not actual:
        return False
    return hmac.compare_digest(expected, actual)


__all__ = [
    "canonical_json_bytes",
    "compute_args_hash",
    "verify_args_hash",
]
