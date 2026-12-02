# pyright: strict
"""泛化出站可靠投递队列（OutboxV2）：分片、幂等去重、脱敏与失败自动入统一收件箱。"""

from __future__ import annotations

import json
from collections.abc import Mapping
from datetime import UTC, datetime, timedelta
from typing import Any, Protocol, cast

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.errors import ResourceNotFoundError
from ello.db.v2_database import V2Database
from ello.db.v2_models import ConnectorRow, OutboxItemRow, SessionRow
from ello.db.v2_schema import OutboxKind, OutboxStatus
from ello.realtime.hub import RealtimeHub
from ello.realtime.redaction import SecretRedactor
from ello.repositories.v2.connectors import OutboxV2Repository
from ello.services.inbox_v2 import FailInboxPayload, InboxService

from .errors import DeliveryError
from .protocol import ConnectorAdapter, OutboundPayload, split_paragraphs

_DEFAULT_CHUNK_LIMIT = 4000


class OutboxAdapterLookup(Protocol):
    """按 `connector_id` 获取活跃或可用连接器适配器的只读查找端口。"""

    def get_adapter(self, connector_id: str) -> ConnectorAdapter | None:
        """返回目标连接器对应的适配器实例；未运行时返回 `None`。"""
        ...


class OutboxV2Config(BaseModel):
    """泛化出站投递队列配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    max_attempts: int = Field(default=3, ge=1, le=20)
    backoff_seconds: tuple[float, ...] = (1.0, 5.0, 15.0)
    default_chunk_limit: int = Field(default=_DEFAULT_CHUNK_LIMIT, ge=1)


class OutboxDeliveryResult(BaseModel):
    """单条出站记录一次投递尝试后的结构化结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    outbox_id: str
    connector_id: str
    peer_id: str
    status: OutboxStatus
    attempts: int
    sent_chunks: int
    total_chunks: int
    external_ids: tuple[str, ...] = ()
    inbox_item_id: str | None = None
    last_error: str | None = None


def _parse_payload(raw: str) -> dict[str, Any]:
    try:
        parsed: object = json.loads(raw)
    except ValueError:
        return {}
    if isinstance(parsed, dict):
        return cast(dict[str, Any], parsed)
    return {}


def _parse_utc(raw: str | None) -> datetime | None:
    if not raw:
        return None
    try:
        dt = datetime.fromisoformat(raw.replace("Z", "+00:00"))
    except ValueError:
        return None
    return dt if dt.tzinfo is not None else dt.replace(tzinfo=UTC)


def _format_utc(dt: datetime) -> str:
    return dt.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


class OutboxV2:
    """泛化出站投递引擎：按 `(connector_id, peer_id)` 脱敏分片投递，并在 `uncertain`/`dead` 时建收件箱告警。"""

    def __init__(
        self,
        db: V2Database,
        adapter_lookup: OutboxAdapterLookup,
        *,
        config: OutboxV2Config | None = None,
        redactor: SecretRedactor | None = None,
        inbox: InboxService | None = None,
        realtime: RealtimeHub | None = None,
    ) -> None:
        self._db = db
        self._repo = OutboxV2Repository(db)
        self._adapter_lookup = adapter_lookup
        self._config = config or OutboxV2Config()
        self._redactor = redactor or SecretRedactor()
        self._inbox = inbox
        self._realtime = realtime

    @property
    def config(self) -> OutboxV2Config:
        """当前出站队列配置。"""
        return self._config

    async def enqueue(
        self,
        *,
        connector_id: str,
        peer_id: str,
        text: str,
        idem_key: str,
        kind: OutboxKind = "reply",
        reply_to: str | None = None,
        session_id: str | None = None,
        run_id: str | None = None,
        bot_id: str | None = None,
        metadata: Mapping[str, JsonValue] | None = None,
        next_retry_at: str | None = None,
    ) -> OutboxItemRow:
        """脱敏并按适配器上限分片后幂等入队出站消息。"""
        redacted_text = self._redactor.redact_text(text)
        raw_meta: dict[str, JsonValue] = dict(metadata) if metadata is not None else {}
        redacted_meta = self._redactor.redact_value(raw_meta)
        adapter = self._adapter_lookup.get_adapter(connector_id)
        chunk_limit = adapter.chunk_limit if adapter is not None else self._config.default_chunk_limit
        chunks = split_paragraphs(redacted_text, chunk_limit)
        payload: dict[str, Any] = {
            "text": redacted_text,
            "chunks": chunks,
            "sent_count": 0,
            "external_ids": [],
            "reply_to": reply_to,
            "bot_id": bot_id,
            "metadata": redacted_meta,
            "sending_at": None,
            "inbox_item_id": None,
        }
        row = await self._repo.enqueue(
            connector_id=connector_id,
            peer_id=peer_id,
            kind=kind,
            idem_key=idem_key,
            payload=payload,
            session_id=session_id,
            run_id=run_id,
            next_retry_at=next_retry_at,
        )
        logger.info(
            "出站消息已入队 outbox_id={} connector_id={} peer_id={} kind={} chunks={}",
            row.id,
            connector_id,
            peer_id,
            kind,
            len(chunks),
        )
        return row

    async def retry_item(self, outbox_id: str) -> OutboxItemRow:
        """将处于 `uncertain` 或 `dead` 的出站条目重置为待投递，供人工排障后重试。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            row = await uow.session.get(OutboxItemRow, outbox_id)
            if row is None:
                raise ResourceNotFoundError(entity="outbox_item", entity_id=outbox_id)
            payload = _parse_payload(row.payload_json)
            payload["sending_at"] = None
            row.payload_json = json.dumps(payload, ensure_ascii=False, separators=(",", ":"))
            row.status = "pending"
            row.attempts = 0
            row.last_error = None
            row.next_retry_at = now
            row.updated_at = now
            await uow.session.flush()
            uow.track("outbox", "state_changed", outbox_id, patch={"status": "pending"})
            self._broadcast_state(row)
            return row

    async def mark_cancelled(self, outbox_id: str) -> OutboxItemRow:
        """将出站条目人工结案为 `cancelled`。"""
        row = await self._repo.update_status(outbox_id, status="cancelled")
        self._broadcast_state(row)
        return row

    async def deliver_item(self, outbox_id: str) -> OutboxDeliveryResult:
        """按分片顺序投递指定出站条目，维护幂等防重发与失败转收件箱状态机。"""
        row = await self._repo.get(outbox_id)
        if row is None:
            raise ResourceNotFoundError(entity="outbox_item", entity_id=outbox_id)
        payload = _parse_payload(row.payload_json)
        chunks = self._extract_chunks(payload)
        sent_count = self._extract_sent_count(payload)
        external_ids = self._extract_external_ids(payload)

        if row.status in ("sent", "cancelled"):
            return self._build_result(row, chunks, sent_count, external_ids, payload)

        adapter = self._adapter_lookup.get_adapter(row.connector_id)
        if adapter is None:
            return await self._handle_missing_adapter(row, payload, chunks, sent_count, external_ids)

        if self._dedupe_window_expired(payload, adapter.dedupe_window):
            return await self._finalize_failure(
                row=row,
                payload=payload,
                chunks=chunks,
                sent_count=sent_count,
                external_ids=external_ids,
                status="uncertain",
                attempts=row.attempts + 1,
                error=DeliveryError(
                    "unknown",
                    retryable=False,
                    error_code="OUTBOX_DEDUPE_WINDOW_EXPIRED",
                    message="Delivery confirmation timed out beyond adapter dedupe window; manual check required.",
                ),
            )

        return await self._send_remaining_chunks(row, adapter, payload, chunks, sent_count, external_ids)

    async def drain_due(self, *, limit: int = 50) -> list[OutboxDeliveryResult]:
        """扫描到期待发送条目并依次执行投递。"""
        due_rows = await self._repo.list_due(limit=limit)
        return [await self.deliver_item(row.id) for row in due_rows]

    def _extract_chunks(self, payload: Mapping[str, Any]) -> list[str]:
        raw_chunks = payload.get("chunks")
        if isinstance(raw_chunks, list):
            chunks = [item for item in cast(list[object], raw_chunks) if isinstance(item, str)]
            if chunks:
                return chunks
        raw_text = payload.get("text")
        text = raw_text if isinstance(raw_text, str) else ""
        return split_paragraphs(text, self._config.default_chunk_limit)

    @staticmethod
    def _extract_sent_count(payload: Mapping[str, Any]) -> int:
        raw = payload.get("sent_count", 0)
        return raw if isinstance(raw, int) and raw >= 0 else 0

    @staticmethod
    def _extract_external_ids(payload: Mapping[str, Any]) -> list[str]:
        raw = payload.get("external_ids")
        if not isinstance(raw, list):
            return []
        return [item for item in cast(list[object], raw) if isinstance(item, str)]

    def _dedupe_window_expired(self, payload: Mapping[str, Any], dedupe_window: timedelta | None) -> bool:
        if dedupe_window is None:
            return False
        prior_at = _parse_utc(payload.get("sending_at") if isinstance(payload.get("sending_at"), str) else None)
        if prior_at is None:
            return False
        return (self._db.clock() - prior_at) > dedupe_window

    async def _handle_missing_adapter(
        self,
        row: OutboxItemRow,
        payload: dict[str, Any],
        chunks: list[str],
        sent_count: int,
        external_ids: list[str],
    ) -> OutboxDeliveryResult:
        attempts = row.attempts + 1
        err = DeliveryError(
            "rejected",
            retryable=True,
            error_code="CONNECTOR_OFFLINE",
            message=f"Connector '{row.connector_id}' is not connected.",
        )
        if attempts >= self._config.max_attempts:
            return await self._finalize_failure(
                row=row,
                payload=payload,
                chunks=chunks,
                sent_count=sent_count,
                external_ids=external_ids,
                status="dead",
                attempts=attempts,
                error=err,
            )
        return await self._schedule_retry(row, payload, chunks, sent_count, external_ids, attempts, err)

    async def _send_remaining_chunks(
        self,
        row: OutboxItemRow,
        adapter: ConnectorAdapter,
        payload: dict[str, Any],
        chunks: list[str],
        sent_count: int,
        external_ids: list[str],
    ) -> OutboxDeliveryResult:
        prior_sending = payload.get("sending_at") is not None
        reply_to = payload.get("reply_to") if isinstance(payload.get("reply_to"), str) else None
        raw_meta = payload.get("metadata")
        meta: dict[str, JsonValue] = cast(dict[str, JsonValue], raw_meta) if isinstance(raw_meta, dict) else {}

        for idx in range(sent_count, len(chunks)):
            chunk_text = self._redactor.redact_text(chunks[idx])
            chunk_idem = f"{row.idem_key}#{idx}" if idx > 0 else row.idem_key
            payload["sending_at"] = self._db.now()
            await self._persist_progress(row.id, status="sending", payload=payload)
            outbound = OutboundPayload(
                text=chunk_text,
                kind=cast(OutboxKind, row.kind),
                reply_to=reply_to,
                idem_key=chunk_idem,
                part_index=idx,
                part_total=len(chunks),
                metadata=meta,
            )
            try:
                receipt = await adapter.send(row.peer_id, outbound)
            except Exception as exc:  # noqa: BLE001  # 适配器发送异常统一收口为重试或 uncertain/dead 状态
                err = self._normalize_delivery_error(exc)
                return await self._classify_and_record_failure(
                    row=row,
                    adapter=adapter,
                    payload=payload,
                    chunks=chunks,
                    sent_count=sent_count,
                    external_ids=external_ids,
                    prior_sending=prior_sending,
                    error=err,
                )
            sent_count = idx + 1
            if receipt.external_message_id:
                external_ids.append(receipt.external_message_id)
            payload["sent_count"] = sent_count
            payload["external_ids"] = external_ids
            payload["sending_at"] = None
            prior_sending = False

        updated = await self._persist_progress(row.id, status="sent", payload=payload, last_error=None)
        self._broadcast_state(updated)
        logger.info(
            "出站消息投递完成 outbox_id={} connector_id={} peer_id={} chunks={}",
            row.id,
            row.connector_id,
            row.peer_id,
            len(chunks),
        )
        return self._build_result(updated, chunks, sent_count, external_ids, payload)

    def _normalize_delivery_error(self, exc: Exception) -> DeliveryError:
        if isinstance(exc, DeliveryError):
            safe_msg = self._redactor.redact_text(exc.message)
            return DeliveryError(
                exc.outcome,
                retryable=exc.retryable,
                error_code=exc.error_code,
                message=safe_msg,
            )
        safe_msg = self._redactor.redact_text(f"{type(exc).__name__}: {exc}")
        return DeliveryError("unknown", retryable=False, error_code="DELIVERY_EXCEPTION", message=safe_msg)

    async def _classify_and_record_failure(
        self,
        *,
        row: OutboxItemRow,
        adapter: ConnectorAdapter,
        payload: dict[str, Any],
        chunks: list[str],
        sent_count: int,
        external_ids: list[str],
        prior_sending: bool,
        error: DeliveryError,
    ) -> OutboxDeliveryResult:
        attempts = row.attempts + 1
        uncertain = prior_sending or error.outcome == "unknown"
        if uncertain:
            if adapter.dedupe_window is None or attempts >= self._config.max_attempts:
                return await self._finalize_failure(
                    row=row,
                    payload=payload,
                    chunks=chunks,
                    sent_count=sent_count,
                    external_ids=external_ids,
                    status="uncertain",
                    attempts=attempts,
                    error=error,
                )
            return await self._schedule_retry(
                row,
                payload,
                chunks,
                sent_count,
                external_ids,
                attempts,
                error,
                keep_sending_marker=True,
            )

        if not error.retryable or attempts >= self._config.max_attempts:
            return await self._finalize_failure(
                row=row,
                payload=payload,
                chunks=chunks,
                sent_count=sent_count,
                external_ids=external_ids,
                status="dead",
                attempts=attempts,
                error=error,
            )
        return await self._schedule_retry(row, payload, chunks, sent_count, external_ids, attempts, error)

    async def _schedule_retry(
        self,
        row: OutboxItemRow,
        payload: dict[str, Any],
        chunks: list[str],
        sent_count: int,
        external_ids: list[str],
        attempts: int,
        error: DeliveryError,
        *,
        keep_sending_marker: bool = False,
    ) -> OutboxDeliveryResult:
        delays = self._config.backoff_seconds or (1.0,)
        delay = delays[min(attempts - 1, len(delays) - 1)]
        next_retry = _format_utc(self._db.clock() + timedelta(seconds=delay))
        if not keep_sending_marker:
            payload["sending_at"] = None
        updated = await self._persist_progress(
            row.id,
            status="pending",
            payload=payload,
            attempts=attempts,
            last_error=error.message,
            next_retry_at=next_retry,
        )
        self._broadcast_state(updated)
        logger.warning(
            "出站消息投递失败待重试 outbox_id={} connector_id={} attempts={} next_retry={} err={}",
            row.id,
            row.connector_id,
            attempts,
            next_retry,
            error.error_code,
        )
        return self._build_result(updated, chunks, sent_count, external_ids, payload)

    async def _finalize_failure(
        self,
        *,
        row: OutboxItemRow,
        payload: dict[str, Any],
        chunks: list[str],
        sent_count: int,
        external_ids: list[str],
        status: OutboxStatus,
        attempts: int,
        error: DeliveryError,
    ) -> OutboxDeliveryResult:
        if status == "dead":
            payload["sending_at"] = None
        inbox_item_id = await self._ensure_fail_inbox_item(row, payload, status, error)
        if inbox_item_id is not None:
            payload["inbox_item_id"] = inbox_item_id
        updated = await self._persist_progress(
            row.id,
            status=status,
            payload=payload,
            attempts=attempts,
            last_error=error.message,
        )
        self._broadcast_state(updated)
        logger.error(
            "出站消息进入终态失败 outbox_id={} connector_id={} status={} attempts={} inbox_item_id={} err={}",
            row.id,
            row.connector_id,
            status,
            attempts,
            inbox_item_id,
            error.error_code,
        )
        return self._build_result(updated, chunks, sent_count, external_ids, payload)

    async def _ensure_fail_inbox_item(
        self,
        row: OutboxItemRow,
        payload: Mapping[str, Any],
        status: OutboxStatus,
        error: DeliveryError,
    ) -> str | None:
        if self._inbox is None:
            return None
        existing_id = payload.get("inbox_item_id")
        if isinstance(existing_id, str) and existing_id:
            return existing_id
        bot_id = await self._resolve_bot_id(row, payload)
        if bot_id is None:
            logger.warning("出站失败无法解析 bot_id，跳过生成收件箱告警 outbox_id={}", row.id)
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
        item = await self._inbox.create_item(
            kind="fail",
            bot_id=bot_id,
            title=f"Connector delivery {status} ({row.connector_id})",
            summary=error.message[:200],
            payload=fail_payload,
            session_id=row.session_id,
            run_id=row.run_id,
        )
        return item.id

    async def _resolve_bot_id(self, row: OutboxItemRow, payload: Mapping[str, Any]) -> str | None:
        raw_bot_id = payload.get("bot_id")
        if isinstance(raw_bot_id, str) and raw_bot_id:
            return raw_bot_id
        async with self._db.read_session() as session:
            if row.session_id:
                sess = await session.get(SessionRow, row.session_id)
                if sess is not None:
                    return sess.bot_id
            conn = await session.get(ConnectorRow, row.connector_id)
            if conn is not None and conn.default_bot_id:
                return conn.default_bot_id
        return None

    async def _persist_progress(
        self,
        outbox_id: str,
        *,
        status: OutboxStatus,
        payload: dict[str, Any],
        attempts: int | None = None,
        last_error: str | None = None,
        next_retry_at: str | None = None,
    ) -> OutboxItemRow:
        now = self._db.now()
        async with self._db.uow() as uow:
            row = await uow.session.get(OutboxItemRow, outbox_id)
            if row is None:
                raise ResourceNotFoundError(entity="outbox_item", entity_id=outbox_id)
            row.status = status
            row.payload_json = json.dumps(payload, ensure_ascii=False, separators=(",", ":"))
            if attempts is not None:
                row.attempts = attempts
            if last_error is not None or status == "sent":
                row.last_error = last_error
            if next_retry_at is not None:
                row.next_retry_at = next_retry_at
            row.updated_at = now
            await uow.session.flush()
            uow.track(
                "outbox", "state_changed", outbox_id, scope={"session_id": row.session_id}, patch={"status": status}
            )
            return row

    def _broadcast_state(self, row: OutboxItemRow) -> None:
        if self._realtime is None:
            return
        scope: dict[str, str] = {"connector_id": row.connector_id}
        if row.session_id:
            scope["session_id"] = row.session_id
        self._realtime.publish_global(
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

    @staticmethod
    def _build_result(
        row: OutboxItemRow,
        chunks: list[str],
        sent_count: int,
        external_ids: list[str],
        payload: Mapping[str, Any],
    ) -> OutboxDeliveryResult:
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
    "OutboxAdapterLookup",
    "OutboxDeliveryResult",
    "OutboxV2",
    "OutboxV2Config",
]
