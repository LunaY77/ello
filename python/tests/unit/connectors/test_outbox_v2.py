# pyright: strict
"""泛化 `OutboxV2` 分片投递、幂等去重、出站脱敏与 `uncertain`/`dead` 自动建 Inbox `fail` 测试。"""

from __future__ import annotations

from datetime import UTC, datetime, timedelta
from pathlib import Path

from ello.connectors.v2 import (
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    ConnectorConfig,
    ConnectorContext,
    ConnectorManager,
    CreateConnectorInput,
    DeliveryError,
    DeliveryReceipt,
    OutboundPayload,
    OutboxV2,
    OutboxV2Config,
    SecretStore,
    utc_now_iso,
)
from ello.db.v2_database import V2Database
from ello.realtime.hub import RealtimeHub
from ello.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from ello.repositories.v2.bots import BotRepository
from ello.repositories.v2.connectors import OutboxV2Repository
from ello.services.inbox_v2 import InboxService


class _StepClock:
    def __init__(self) -> None:
        self.current = datetime(2026, 12, 2, 3, 0, 0, tzinfo=UTC)

    def advance(self, seconds: float) -> None:
        self.current += timedelta(seconds=seconds)

    def __call__(self) -> datetime:
        self.current += timedelta(milliseconds=1)
        return self.current


class _ProgrammableAdapter:
    kind = "prog_im"

    def __init__(
        self,
        config: ConnectorConfig,
        secrets: SecretStore,
        *,
        chunk_limit: int = 20,
        dedupe_window: timedelta | None = None,
        scripted_errors: list[DeliveryError | None] | None = None,
    ) -> None:
        self.config = config
        self.secrets = secrets
        self.chunk_limit = chunk_limit
        self.dedupe_window = dedupe_window
        self.scripted_errors = list(scripted_errors or [])
        self.sent: list[tuple[str, OutboundPayload]] = []

    async def connect(self, ctx: ConnectorContext) -> None:
        return None

    async def disconnect(self) -> None:
        return None

    async def health(self) -> AdapterHealth:
        return AdapterHealth(state="connected", ready=True, checked_at=utc_now_iso())

    async def send(self, peer_id: str, payload: OutboundPayload) -> DeliveryReceipt:
        if self.scripted_errors:
            planned = self.scripted_errors.pop(0)
            if planned is not None:
                raise planned
        self.sent.append((peer_id, payload))
        return DeliveryReceipt(external_message_id=f"ext_{len(self.sent)}")

    async def probe(self) -> AdapterProbeResult:
        return AdapterProbeResult(ok=True, kind=self.kind, latency_ms=1)


class _ProgrammableFactory:
    kind = "prog_im"

    def __init__(
        self,
        *,
        chunk_limit: int = 20,
        dedupe_window: timedelta | None = None,
        scripted_errors: list[DeliveryError | None] | None = None,
    ) -> None:
        self.chunk_limit = chunk_limit
        self.dedupe_window = dedupe_window
        self.scripted_errors = scripted_errors or []
        self.instances: list[_ProgrammableAdapter] = []

    def create(self, config: ConnectorConfig, secrets: SecretStore) -> _ProgrammableAdapter:
        adapter = _ProgrammableAdapter(
            config,
            secrets,
            chunk_limit=self.chunk_limit,
            dedupe_window=self.dedupe_window,
            scripted_errors=self.scripted_errors,
        )
        self.instances.append(adapter)
        return adapter


async def test_outbox_chunking_idempotency_and_secret_redaction(tmp_path: Path) -> None:
    """验证分片投递、`idem_key` 去重与出站 `SecretRedactor` 脱敏。"""
    db = V2Database(tmp_path, _StepClock())
    registry = AdapterRegistry()
    factory = _ProgrammableFactory(chunk_limit=24)
    registry.register(factory)
    secret_reg = InMemorySecretRegistry(["my-super-secret-token-77"])
    redactor = SecretRedactor(registry=secret_reg)

    try:
        await db.init()
        manager = ConnectorManager(db, registry, redactor=redactor)
        outbox = OutboxV2(db, manager, redactor=redactor)

        conn = await manager.create_connector(CreateConnectorInput(kind="prog_im", name="Outbox IM"))
        await manager.start(conn.id)

        raw_text = "Line 1 with my-super-secret-token-77\nLine 2 with Bearer abcdef1234567890\nLine 3 clean"
        row1 = await outbox.enqueue(
            connector_id=conn.id,
            peer_id="peer_alice",
            text=raw_text,
            idem_key="idem:chunk:1",
            kind="proactive",
        )
        # 相同 idem_key 幂等去重
        row2 = await outbox.enqueue(
            connector_id=conn.id,
            peer_id="peer_alice",
            text="different text ignored",
            idem_key="idem:chunk:1",
            kind="proactive",
        )
        assert row1.id == row2.id
        assert "my-super-secret-token-77" not in row1.payload_json
        assert "abcdef1234567890" not in row1.payload_json

        result = await outbox.deliver_item(row1.id)
        assert result.status == "sent"
        assert result.total_chunks >= 2
        assert result.sent_chunks == result.total_chunks
        adapter = factory.instances[-1]
        assert len(adapter.sent) == result.total_chunks
        assert all(peer == "peer_alice" for peer, _ in adapter.sent)
        joined_sent = "".join(p.text for _, p in adapter.sent)
        assert "my-super-secret-token-77" not in joined_sent
        assert "abcdef1234567890" not in joined_sent
        assert "[REDACTED]" in joined_sent
        assert adapter.sent[0][1].idem_key == "idem:chunk:1"
        assert adapter.sent[1][1].idem_key == "idem:chunk:1#1"

        await manager.close()
    finally:
        await db.close()


async def test_outbox_dead_and_uncertain_create_inbox_fail_items(tmp_path: Path) -> None:
    """验证出站投递进入 `dead` 与 `uncertain` 终态时自动创建统一 `inbox_items(kind='fail')`。"""
    clock = _StepClock()
    db = V2Database(tmp_path, clock)
    hub = RealtimeHub()
    registry = AdapterRegistry()
    factory = _ProgrammableFactory(
        chunk_limit=200,
        dedupe_window=None,
        scripted_errors=[
            DeliveryError("rejected", retryable=False, error_code="PEER_BLOCKED", message="Peer refused message"),
            DeliveryError("unknown", retryable=False, error_code="UPSTREAM_TIMEOUT", message="Upstream read timed out"),
        ],
    )
    registry.register(factory)

    try:
        await db.init()
        bots = BotRepository(db)
        bot = await bots.create(handle="ops-bot", display_name="Ops Bot", default_harness_id="native")
        inbox = InboxService(db, hub=hub)
        manager = ConnectorManager(db, registry, realtime=hub)
        outbox = OutboxV2(
            db,
            manager,
            config=OutboxV2Config(max_attempts=2, backoff_seconds=(1.0,)),
            inbox=inbox,
            realtime=hub,
        )

        conn = await manager.create_connector(
            CreateConnectorInput(kind="prog_im", name="Alert IM", default_bot_id=bot.id)
        )
        await manager.start(conn.id)

        # Case 1: 非可重试拒绝 -> dead + Inbox fail item
        dead_row = await outbox.enqueue(
            connector_id=conn.id,
            peer_id="peer_x",
            text="Deployment finished",
            idem_key="idem:dead:1",
            kind="proactive",
            bot_id=bot.id,
        )
        dead_res = await outbox.deliver_item(dead_row.id)
        assert dead_res.status == "dead"
        assert dead_res.inbox_item_id is not None
        dead_inbox = await inbox.get_item(dead_res.inbox_item_id)
        assert dead_inbox is not None
        assert dead_inbox.kind == "fail"
        assert dead_inbox.payload["failure_source"] == "outbox"
        assert dead_inbox.payload["ref_id"] == dead_row.id
        assert dead_inbox.payload["connector_id"] == conn.id
        assert dead_inbox.payload["error_code"] == "PEER_BLOCKED"

        # Case 2: 结果不确定 (unknown) -> uncertain + Inbox fail item
        uncertain_row = await outbox.enqueue(
            connector_id=conn.id,
            peer_id="peer_x",
            text="Incident summary",
            idem_key="idem:uncertain:1",
            kind="proactive",
            bot_id=bot.id,
        )
        uncertain_res = await outbox.deliver_item(uncertain_row.id)
        assert uncertain_res.status == "uncertain"
        assert uncertain_res.inbox_item_id is not None
        uncertain_inbox = await inbox.get_item(uncertain_res.inbox_item_id)
        assert uncertain_inbox is not None
        assert uncertain_inbox.kind == "fail"
        assert uncertain_inbox.payload["error_code"] == "UPSTREAM_TIMEOUT"
        assert uncertain_inbox.payload["retryable"] is True

        # Case 3: 人工 retry_item 重置后可成功投递
        await outbox.retry_item(uncertain_row.id)
        retried_res = await outbox.deliver_item(uncertain_row.id)
        assert retried_res.status == "sent"
        outbox_repo = OutboxV2Repository(db)
        stored = await outbox_repo.get(uncertain_row.id)
        assert stored is not None
        assert stored.status == "sent"

        await manager.close()
    finally:
        await hub.close()
        await db.close()
