"""跨端点共用的控制面 DTO 序列化辅助函数。"""

from collections.abc import Sequence
from typing import Any

from ello.db import OutboxPart, OutboxRow, Timer
from ello.services.shell import Shell


def serialize_outbox(row: OutboxRow, parts: Sequence[OutboxPart], *, include_session: bool = False) -> dict[str, Any]:
    """统一将 OutboxRow 与 OutboxPart 序列化为响应字典。"""
    item: dict[str, Any] = {
        "id": row.id,
        "kind": row.kind,
        "channel": row.channel,
        "text": row.text,
        "status": row.status,
        "not_before": row.not_before,
        "attempts": row.attempts,
        "error": row.error,
        "created_at": row.created_at,
        "sent_at": row.sent_at,
        "run_id": row.run_id,
        "parts": [
            {"part": part.part, "status": part.status, "sending_at": part.sending_at, "sent_at": part.sent_at}
            for part in parts
        ],
    }
    if include_session:
        item["session_id"] = row.session_id
    return item


def serialize_timer(row: Timer, shell: Shell) -> dict[str, Any]:
    """将 Timer ORM 模型序列化为带本地触发时间的响应字典。"""
    return {
        "id": row.id,
        "kind": row.kind,
        "name": row.name,
        "prompt": row.prompt,
        "cron": row.cron,
        "timezone": row.timezone,
        "next_fire_at": row.next_fire_at,
        "status": row.status,
        "created_by": row.created_by,
        "session_id": row.session_id,
        "last_fired_at": row.last_fired_at,
        "skipped": row.skipped,
        "created_at": row.created_at,
        "next_fire_local": shell.timers.local(row),
    }
