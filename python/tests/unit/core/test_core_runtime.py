"""AppRuntime 组合根、有序停机、异常聚合与 StreamTicketStore 单元测试。"""

from __future__ import annotations

import secrets
from dataclasses import FrozenInstanceError
from pathlib import Path

import pytest
from fastapi import FastAPI

from ello.assembly import (
    AppRuntime,
    Paths,
    RuntimeModules,
    RuntimeRegistries,
    RuntimeResources,
    RuntimeState,
    StreamTicketStore,
    build_runtime,
)
from ello.core.settings import ElloConfig
from ello.main import create_app, make_lifespan

_TEST_CONFIG = """
[models.roles]
primary = "flash"

[models.profiles.flash]
base_url = "https://example.invalid/v1"
api_model = "flash-model"
"""


def _make_runtime(tmp_path: Path, *, api_key_value: str | None = None) -> AppRuntime:
    home = tmp_path / "home"
    home.mkdir(parents=True, exist_ok=True)
    config_path = home / "config.toml"
    config_path.write_text(_TEST_CONFIG, encoding="utf-8")
    config_path.chmod(0o600)
    paths = Paths(home)
    config = ElloConfig.load(paths.config)
    bearer = api_key_value if api_key_value is not None else secrets.token_hex(8)
    return build_runtime(
        paths,
        config=config,
        api_token=bearer,
        configure_logs=False,
    )


async def test_app_runtime_frozen_groups_and_lifecycle_transitions(tmp_path: Path) -> None:
    runtime = _make_runtime(tmp_path)
    assert runtime.state is RuntimeState.CREATED
    assert runtime.ready is False
    assert isinstance(runtime.resources, RuntimeResources)
    assert isinstance(runtime.registries, RuntimeRegistries)
    assert isinstance(runtime.modules, RuntimeModules)

    with pytest.raises(FrozenInstanceError):
        runtime.resources.database = runtime.resources.database  # type: ignore[misc]
    with pytest.raises(FrozenInstanceError):
        runtime.registries.harness_registry = runtime.registries.harness_registry  # type: ignore[misc]
    with pytest.raises(FrozenInstanceError):
        runtime.modules.bot_registry = runtime.modules.bot_registry  # type: ignore[misc]

    report1 = await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    assert runtime.state is RuntimeState.READY
    assert runtime.ready is True
    assert runtime.is_started is True

    # 幂等重复 start 返回同一恢复报告
    report2 = await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    assert report2 is report1

    shutdown = await runtime.stop()
    assert runtime.state is RuntimeState.STOPPED
    assert runtime.ready is False
    assert shutdown.db_closed is True
    assert shutdown.remaining_tasks == 0
    assert shutdown.errors == ()


async def test_app_runtime_stop_aggregates_cleanup_failures_in_exception_group(tmp_path: Path) -> None:
    runtime = _make_runtime(tmp_path)
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)

    order: list[str] = []

    async def fail_first() -> None:
        order.append("first")
        raise RuntimeError("first subsystem failed")

    async def fail_second() -> None:
        order.append("second")
        raise ValueError("second subsystem failed")

    runtime.lifespan.register_subsystem("test_fail_first", fail_first, order=1)
    runtime.lifespan.register_subsystem("test_fail_second", fail_second, order=2)

    with pytest.raises(BaseExceptionGroup) as exc_info:
        await runtime.stop()

    assert order == ["first", "second"]
    assert runtime.state is RuntimeState.STOPPED
    sub_types = [type(exc) for exc in exc_info.value.exceptions]
    assert RuntimeError in sub_types
    assert ValueError in sub_types


async def test_app_runtime_start_failure_runs_cleanup_and_aggregates_errors(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    runtime = _make_runtime(tmp_path)

    async def broken_init() -> None:
        raise RuntimeError("db init boom")

    async def broken_close() -> None:
        raise OSError("cleanup boom")

    monkeypatch.setattr(runtime.resources.database, "init", broken_init)
    runtime.lifespan.register_subsystem("broken_cleanup", broken_close, order=1)

    with pytest.raises(BaseExceptionGroup) as exc_info:
        await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)

    assert runtime.state is RuntimeState.STOPPED
    assert len(exc_info.value.exceptions) == 2
    assert isinstance(exc_info.value.exceptions[0], RuntimeError)
    assert isinstance(exc_info.value.exceptions[1], BaseExceptionGroup)


async def test_main_make_lifespan_starts_and_stops_runtime_and_aggregates_failures(tmp_path: Path) -> None:
    runtime = _make_runtime(tmp_path)
    app = FastAPI()

    async with make_lifespan(runtime)(app):
        assert app.state.runtime is runtime
        assert runtime.state is RuntimeState.READY

    assert runtime.state is RuntimeState.STOPPED

    # 验证 body 异常与 stop 异常同时发生时聚合为 BaseExceptionGroup
    runtime2 = _make_runtime(tmp_path / "second")

    async def broken_subsystem() -> None:
        raise ValueError("stop boom")

    runtime2.lifespan.register_subsystem("stop_boom", broken_subsystem, order=1)
    app2 = FastAPI()

    with pytest.raises(BaseExceptionGroup) as exc_info:
        async with make_lifespan(runtime2)(app2):
            raise KeyError("body boom")

    assert len(exc_info.value.exceptions) == 2
    assert isinstance(exc_info.value.exceptions[0], KeyError)
    assert isinstance(exc_info.value.exceptions[1], BaseExceptionGroup)


async def test_create_app_binds_only_runtime_on_app_state(tmp_path: Path) -> None:
    bearer = secrets.token_hex(8)
    runtime = _make_runtime(tmp_path, api_key_value=bearer)
    app = create_app(runtime, bearer)
    assert app.state.runtime is runtime
    assert runtime.api_token_bytes == bearer.encode("utf-8")
    assert runtime.ws_token_verifier is not None
    assert not hasattr(app.state, "control_plane")
    assert not hasattr(app.state, "database")
    assert not hasattr(app.state, "token")
    await runtime.close()


async def test_configure_api_token_syncs_realtime_hub_ws_auth_and_rotation(tmp_path: Path) -> None:
    """回归校验：`configure_api_token` 同步刷新 `realtime_hub.ws` 默认令牌与校验器（含轮换场景）。"""
    from ello.services.realtime.ws import WebSocketAuthError

    class _StubWsTransport:
        def __init__(self) -> None:
            self.accepted = False
            self.closed_code: int | None = None

        async def accept(self, subprotocol: str | None = None) -> None:
            _ = subprotocol
            self.accepted = True

        async def send_text(self, data: str) -> None:
            _ = data

        async def send_bytes(self, data: bytes) -> None:
            _ = data

        async def receive_text(self) -> str:
            return ""

        async def receive_bytes(self) -> bytes:
            return b""

        async def close(self, code: int = 1000, reason: str | None = None) -> None:
            _ = reason
            self.closed_code = code

    runtime = _make_runtime(tmp_path)
    try:
        token_v1 = secrets.token_hex(8)
        runtime.configure_api_token(token_v1)

        # 未显式传 verifier 时走 WebSocketManager 默认校验器：应接受新 Bearer 与一次性票据
        tr_bearer = _StubWsTransport()
        conn1 = await runtime.resources.realtime_hub.ws.accept(
            tr_bearer, channel="host_bridge", presented_token=token_v1, enable_heartbeat=False
        )
        assert tr_bearer.accepted is True
        await runtime.resources.realtime_hub.ws.disconnect(conn1.connection_id)

        ticket, _ = runtime.resources.stream_tickets.issue()
        tr_ticket = _StubWsTransport()
        conn2 = await runtime.resources.realtime_hub.ws.accept(
            tr_ticket, channel="host_bridge", presented_token=ticket, enable_heartbeat=False
        )
        assert tr_ticket.accepted is True
        await runtime.resources.realtime_hub.ws.disconnect(conn2.connection_id)

        # 轮换令牌后，旧令牌必须立即被 WebSocketManager 拒绝，新令牌可正常通过
        token_v2 = secrets.token_hex(8)
        runtime.configure_api_token(token_v2)

        tr_old = _StubWsTransport()
        with pytest.raises(WebSocketAuthError):
            await runtime.resources.realtime_hub.ws.accept(
                tr_old, channel="host_bridge", presented_token=token_v1, enable_heartbeat=False
            )
        assert tr_old.accepted is False

        tr_new = _StubWsTransport()
        conn3 = await runtime.resources.realtime_hub.ws.accept(
            tr_new, channel="host_bridge", presented_token=token_v2, enable_heartbeat=False
        )
        assert tr_new.accepted is True
        await runtime.resources.realtime_hub.ws.disconnect(conn3.connection_id)
    finally:
        await runtime.close()


def test_stream_ticket_store_single_use_ttl_and_bounded_eviction() -> None:
    now = 100.0
    store = StreamTicketStore(ttl_sec=10.0, max_tickets=2, monotonic=lambda: now)

    t1, exp1 = store.issue()
    assert t1.startswith("stk_")
    assert exp1.endswith("Z")
    assert store.consume(t1) is True
    assert store.consume(t1) is False

    # 容量上限 2 时，签发 3 张会驱逐最早的一张
    a, _ = store.issue()
    b, _ = store.issue()
    c, _ = store.issue()
    assert store.consume(a) is False
    assert store.consume(b) is True

    # 超时后自动失效
    now = 111.0
    assert store.consume(c) is False
