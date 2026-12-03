# pyright: strict
"""出站队列辅助函数：载荷解析、失败收件箱告警生成、实时广播与结果构造。"""

from __future__ import annotations

import json
from collections.abc import Mapping
from datetime import UTC, datetime
from typing import Any, cast

from ello.core.logging import log
from ello.models import OutboxItemRow, OutboxStatus
from ello.services.inbox import FailInboxPayload, InboxService
from ello.services.realtime.hub import RealtimeHub

from .errors import DeliveryError
from .models import OutboxDeliveryResult
from .outbox_repository import OutboxRepository


def parse_outbox_payload(raw: str) -> dict[str, Any]:
    """安全解析出站载荷 JSON。"""
    try:
        parsed: object = json.loads(raw)
    except ValueError:
        return {}
    if isinstance(parsed, dict):
        return cast(dict[str, Any], parsed)
    return {}


def parse_outbox_utc(raw: str | None) -> datetime | None:
    """解析可选 UTC ISO 8601 时间戳。"""
    if not raw:
        return None
    try:
        dt = datetime.fromisoformat(raw.replace("Z", "+00:00"))
    except ValueError:
        return None
    return dt if dt.tzinfo is not None else dt.replace(tzinfo=UTC)


async def ensure_fail_inbox_item(
    *,
    inbox: InboxService | None,
    repo: OutboxRepository,
    row: OutboxItemRow,
    payload: Mapping[str, Any],
    status: OutboxStatus,
    error: DeliveryError,
) -> str | None:
    """在出站消息进入终态失败时幂等创建统一收件箱告警条目。"""
    if inbox is None:
        return None
    existing_id = payload.get("inbox_item_id")
    if isinstance(existing_id, str) and existing_id:
        return existing_id
    raw_bot_id = payload.get("bot_id")
    bot_id = (
        raw_bot_id
        if isinstance(raw_bot_id, str) and raw_bot_id
        else await repo.resolve_bot_id(session_id=row.session_id, connector_id=row.connector_id)
    )
    if bot_id is None:
        log.warning(
            "出站失败无法解析 bot_id，跳过生成收件箱告警",
            event_name="outbox_fail_no_bot",
            outbox_id=row.id,
        )
        return None
    fail_payload = FailInboxPayload(
        failure_source="outbox",
        ref_id=row.id,
        connector_id=row.connector_id,
        error_code=error.error_code,
        error_message=error.message,
        retryable=(status == "uncertain" or error.retryable),
        priority="high",
        alert_type="generic",
    )
    item = await inbox.create_item(
        kind="fail",
        bot_id=bot_id,
        title=f"Connector delivery {status} ({row.connector_id})",
        summary=error.message[:200],
        payload=fail_payload,
        session_id=row.session_id,
        run_id=row.run_id,
    )
    return item.id


def broadcast_outbox_state(realtime: RealtimeHub | None, row: OutboxItemRow) -> None:
    """向全局实时总线广播出站条目最新状态。"""
    if realtime is None:
        return
    scope: dict[str, str] = {"connector_id": row.connector_id}
    if row.session_id:
        scope["session_id"] = row.session_id
    realtime.publish_global(
        "outbox",
        row.id,
        "updated",
        payload={
            "connector_id": row.connector_id,
            "peer_id": row.peer_id,
            "status": row.status,
            "attempts": row.attempts,
            "last_error": row.last_error,
        },
        scope=scope,
    )


def build_outbox_result(
    row: OutboxItemRow,
    chunks: list[str],
    sent_count: int,
    external_ids: list[str],
    payload: Mapping[str, Any],
) -> OutboxDeliveryResult:
    """构造单条出站消息的投递汇总结果。"""
    raw_inbox_id = payload.get("inbox_item_id")
    inbox_id = raw_inbox_id if isinstance(raw_inbox_id, str) and raw_inbox_id else None
    return OutboxDeliveryResult(
        outbox_id=row.id,
        connector_id=row.connector_id,
        peer_id=row.peer_id,
        status=cast(OutboxStatus, row.status),
        attempts=row.attempts,
        sent_chunks=sent_count,
        total_chunks=len(chunks),
        external_ids=tuple(external_ids),
        inbox_item_id=inbox_id,
        last_error=row.last_error,
    )


__all__ = [
    "broadcast_outbox_state",
    "build_outbox_result",
    "ensure_fail_inbox_item",
    "parse_outbox_payload",
    "parse_outbox_utc",
]
