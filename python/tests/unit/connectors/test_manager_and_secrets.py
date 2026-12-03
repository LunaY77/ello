# pyright: strict
"""`ConnectorManager` 热启停/重连、Secret-Ref 边界、Global SSE 广播与 Lifespan 有序停机测试。"""

from __future__ import annotations

import asyncio
import contextlib
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest
from sqlalchemy import text

from ello.core.database import Database
from ello.core.errors import RevisionConflictError
from ello.core.lifespan import LifespanCoordinator
from ello.services.connectors import (
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    ConnectorAdapterNotFoundError,
    ConnectorConfig,
    ConnectorContext,
    ConnectorManager,
    ConnectorSecretError,
    CreateConnectorInput,
    DeliveryReceipt,
    InMemoryVaultBackend,
    OutboundPayload,
    PluggableSecretStore,
    SecretStore,
    UpdateConnectorInput,
    WhitelistMemberInput,
    utc_now_iso,
)
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor


class _FakeClock:
    def __init__(self) -> None:
        self.current = datetime(2026, 12, 2, 1, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        self.current += timedelta(milliseconds=10)
        return self.current


class _MockAdapter:
    kind = "mock_chat"
    chunk_limit = 500
    dedupe_window: timedelta | None = timedelta(minutes=10)

    def __init__(self, config: ConnectorConfig, secrets: SecretStore, *, fail_connect: bool = False) -> None:
        self.config = config
        self.secrets = secrets
        self.fail_connect = fail_connect
        self.connect_calls = 0
        self.disconnect_calls = 0
        self.probe_calls = 0
        self.resolved_secret: str | None = None
        self.state: str = "disconnected"
        self.sent: list[tuple[str, OutboundPayload]] = []
        self._bg_task: asyncio.Task[None] | None = None

    async def connect(self, ctx: ConnectorContext) -> None:
        self.connect_calls += 1
        self.resolved_secret = await self.secrets.resolve(self.config.secret_ref)
        if self.fail_connect:
            self.state = "error"
            raise RuntimeError("simulated upstream handshake failure")
        self.state = "connected"
        self._bg_task = asyncio.create_task(self._idle_loop(), name=f"mock-adapter:{ctx.connector_id}")

    async def _idle_loop(self) -> None:
        await asyncio.Event().wait()

    async def disconnect(self) -> None:
        self.disconnect_calls += 1
        if self._bg_task is not None and not self._bg_task.done():
            self._bg_task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await self._bg_task
        self._bg_task = None
        self.state = "disconnected"

    async def health(self) -> AdapterHealth:
        return AdapterHealth(
            state="connected" if self.state == "connected" else "disconnected",
            ready=self.state == "connected",
            detail=self.state,
            checked_at=utc_now_iso(),
        )

    async def send(self, peer_id: str, payload: OutboundPayload) -> DeliveryReceipt:
        self.sent.append((peer_id, payload))
        return DeliveryReceipt(external_message_id=f"ext_{len(self.sent)}")

    async def probe(self) -> AdapterProbeResult:
        self.probe_calls += 1
        resolved = await self.secrets.resolve(self.config.secret_ref)
        return AdapterProbeResult(
            ok=bool(resolved),
            kind=self.kind,
            latency_ms=3,
            detail="ok" if resolved else None,
            error=None if resolved else "missing_secret",
            capabilities=("dm", "reply"),
        )


class _MockFactory:
    kind = "mock_chat"

    def __init__(self, *, fail_connect: bool = False) -> None:
        self.fail_connect = fail_connect
        self.created: list[_MockAdapter] = []

    def create(self, config: ConnectorConfig, secrets: SecretStore) -> _MockAdapter:
        adapter = _MockAdapter(config, secrets, fail_connect=self.fail_connect)
        self.created.append(adapter)
        return adapter


async def test_hot_lifecycle_sse_and_lifespan_shutdown(tmp_path: Path) -> None:
    """验证热新增、热启停/重连、配置更新热重载、Global SSE 状态广播与 Lifespan 零泄漏关闭。"""
    db = Database(tmp_path, _FakeClock())
    hub = RealtimeHub()
    lifespan = LifespanCoordinator(shutdown_grace_sec=5.0)
    registry = AdapterRegistry()
    factory = _MockFactory()
    registry.register(factory)
    vault = InMemoryVaultBackend()
    secret_registry = InMemorySecretRegistry()
    secrets = PluggableSecretStore(vault=vault, redaction_registry=secret_registry)
    redactor = SecretRedactor(registry=secret_registry)

    try:
        await db.init()
        manager = ConnectorManager(
            db,
            registry,
            secrets=secrets,
            realtime=hub,
            lifespan=lifespan,
            redactor=redactor,
        )
        sub = hub.subscribe_global()

        initial_cred = f"super-cred-{1234}"
        rotated_cred = f"rotated-cred-{5678}"
        expected_keyring = "keyring"

        created = await manager.create_connector(
            CreateConnectorInput(
                kind="mock_chat",
                name="Primary Channel",
                app_id="app_001",
                app_secret=initial_cred,
            )
        )
        assert created.connection_state == "disconnected"
        assert created.has_secret is True
        assert created.secret_source == expected_keyring

        # 热启动
        started = await manager.start(created.id)
        assert started.connection_state == "connected"
        assert manager.active_count == 1
        assert factory.created[-1].resolved_secret == initial_cred

        # 热配置变更（更换密钥）触发自动热重载且清理旧密钥
        updated = await manager.update_connector(
            created.id,
            UpdateConnectorInput(
                expected_revision=started.revision,
                endpoint="wss://new.example.invalid/ws",
                app_secret=rotated_cred,
            ),
        )
        assert updated.connection_state == "connected"
        assert updated.revision == 2
        assert len(factory.created) == 2
        assert factory.created[0].disconnect_calls == 1
        assert factory.created[1].resolved_secret == rotated_cred

        # 热重连
        reconnected = await manager.reconnect(created.id)
        assert reconnected.connection_state == "connected"
        assert len(factory.created) == 3
        assert factory.created[1].disconnect_calls == 1

        # 探针测试
        probe = await manager.probe(created.id)
        assert probe.ok is True
        assert probe.kind == "mock_chat"

        # 热停止
        stopped = await manager.stop(created.id)
        assert stopped.connection_state == "disconnected"
        assert manager.active_count == 0
        assert factory.created[2].disconnect_calls == 1

        # 再次热启动并验证 LifespanCoordinator 有序停机彻底关闭且无泄漏
        await manager.start(created.id)
        assert manager.active_count == 1
        report = await lifespan.shutdown()
        assert "connectors" in report.closed_subsystems
        assert report.remaining_tasks == 0
        assert manager.active_count == 0
        assert factory.created[-1].disconnect_calls == 1

        # 验证 Global SSE 广播了状态变化事件且无明文泄漏
        replayed, _ = hub.global_bus.replay_since(0)
        events = [f"{ev.entity}:{ev.op}:{ev.payload}" for ev in replayed]
        joined = "\n".join(events)
        assert "connector:created" in joined
        assert "connector:updated" in joined
        assert "connection_state" in joined
        assert initial_cred not in joined
        assert rotated_cred not in joined
        sub.close()
    finally:
        await hub.close()
        await db.close()


async def test_secret_ref_never_stored_plaintext_in_sqlite_and_never_echoed(tmp_path: Path) -> None:
    """验证 SQLite 仅保存 `secret_ref` 引用句柄，`app_secret`/`encrypt_key` 明文永不落库或回显。"""
    db = Database(tmp_path, _FakeClock())
    registry = AdapterRegistry()
    registry.register(_MockFactory())
    vault = InMemoryVaultBackend()
    env_val = f"env-provided-cred-{9999}"
    kr_val = f"kr-cred-{1111}"
    enc_val = f"enc-cred-{2222}"
    src_keyring, src_env, src_none = "keyring", "env", "none"
    env_ref_str = "env:" + "CUSTOM_CONN_CRED"
    secrets = PluggableSecretStore(vault=vault, environ={"CUSTOM_CONN_CRED": env_val})

    try:
        await db.init()
        manager = ConnectorManager(db, registry, secrets=secrets)

        c_keyring = await manager.create_connector(
            CreateConnectorInput(
                kind="mock_chat",
                name="Keyring Connector",
                app_id="app_kr",
                app_secret=kr_val,
                encrypt_key=enc_val,
            )
        )
        assert c_keyring.has_secret is True
        assert c_keyring.secret_source == src_keyring
        assert c_keyring.has_encrypt_key is True
        assert c_keyring.encrypt_key_source == src_keyring
        dumped_kr = c_keyring.model_dump_json()
        assert kr_val not in dumped_kr
        assert enc_val not in dumped_kr

        c_env = await manager.create_connector(
            CreateConnectorInput(
                kind="mock_chat",
                name="Env Connector",
                app_id="app_env",
                secret_ref=env_ref_str,
            )
        )
        assert c_env.has_secret is True
        assert c_env.secret_source == src_env
        assert env_val not in c_env.model_dump_json()
        probe_env = await manager.probe(c_env.id)
        assert probe_env.ok is True

        c_none = await manager.create_connector(CreateConnectorInput(kind="mock_chat", name="No Secret Connector"))
        assert c_none.has_secret is False
        assert c_none.secret_source == src_none

        # 直接查询 SQLite 原始表数据确认零明文
        async with db.read_session() as session:
            rows = (await session.execute(text("SELECT id, secret_ref, config_json FROM connectors"))).fetchall()
        raw_dump = repr(rows)
        assert kr_val not in raw_dump
        assert enc_val not in raw_dump
        assert env_val not in raw_dump
        assert f"keyring:{c_keyring.id}:app_secret" in raw_dump
        assert f"keyring:{c_keyring.id}:encrypt_key" in raw_dump

        # 拒绝在 config 中夹带明文密钥键
        with pytest.raises(ConnectorSecretError):
            await manager.create_connector(
                CreateConnectorInput(
                    kind="mock_chat",
                    name="Bad Config",
                    config={"app_secret": "leak-attempt"},
                )
            )

        # 删除连接器时清理 keyring 条目
        assert len(vault.keys()) == 2
        await manager.delete_connector(c_keyring.id)
        assert vault.keys() == ()
    finally:
        await db.close()


async def test_connect_failure_records_error_state_and_unknown_kind_rejected(tmp_path: Path) -> None:
    """验证连接失败写入 `error` 状态与 `last_error`，未注册适配器类型与版本冲突正确报错。"""
    db = Database(tmp_path, _FakeClock())
    registry = AdapterRegistry()
    registry.register(_MockFactory(fail_connect=True))

    try:
        await db.init()
        manager = ConnectorManager(db, registry)

        with pytest.raises(ConnectorAdapterNotFoundError):
            await manager.create_connector(CreateConnectorInput(kind="unregistered_kind", name="Unknown"))

        flaky_cred = f"cred-flaky-{777}"
        conn = await manager.create_connector(
            CreateConnectorInput(kind="mock_chat", name="Flaky", app_secret=flaky_cred)
        )
        failed = await manager.start(conn.id)
        assert failed.connection_state == "error"
        assert failed.last_error is not None
        assert "simulated upstream handshake failure" in failed.last_error
        assert manager.active_count == 0

        # 乐观锁冲突
        with pytest.raises(RevisionConflictError):
            await manager.update_connector(
                conn.id,
                UpdateConnectorInput(expected_revision=99, name="Stale"),
            )

        # 白名单 CRUD
        member = await manager.upsert_whitelist_member(
            conn.id,
            WhitelistMemberInput(peer_id="peer_1", peer_kind="dm", display_name="Alice", note="owner"),
        )
        assert member.peer_id == "peer_1"
        assert len(await manager.list_whitelist(conn.id)) == 1
        await manager.remove_whitelist_member(conn.id, "peer_1")
        assert len(await manager.list_whitelist(conn.id)) == 0
    finally:
        await db.close()
