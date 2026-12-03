"""统一 RealtimeHub 门面集成与资源生命周期（零任务泄漏）单元测试。"""

from __future__ import annotations

import asyncio
import json

import ello.services.realtime as realtime_pkg
from ello.services.realtime import (
    REDACTED,
    BrowserAgentCursorPayload,
    BrowserHandoffRequiredPayload,
    BrowserTabUpdatedPayload,
    DesignAnnotationsChangedPayload,
    InMemorySecretRegistry,
    RealtimeHub,
    RealtimeHubConfig,
    SessionEventType,
    WebSocketConfig,
)
from tests.unit.services.realtime._fakes import FakeWebSocketTransport


async def test_realtime_hub_end_to_end_three_channels_redaction_and_zero_leaked_tasks() -> None:
    """端到端覆盖三通道发布/订阅、动态凭据脱敏与 `close()` 后零游离任务回收。"""
    baseline_tasks = set(asyncio.all_tasks())
    secret_registry = InMemorySecretRegistry(["hub_secret_998877"])
    ws_cred = "hub_ws_" + "credential_42"

    config = RealtimeHubConfig(
        global_replay_size=64,
        session_replay_size=64,
        sse_heartbeat_interval=0.05,
        redact_sse=True,
        ws=WebSocketConfig(ping_interval=10.0, pong_timeout=5.0, idle_timeout=60.0),
    )

    global_frames: list[str] = []
    session_frames: list[str] = []

    async with RealtimeHub(config=config, secret_registry=secret_registry, ws_token=ws_cred) as hub:
        global_ready = asyncio.Event()
        session_ready = asyncio.Event()

        async def _consume_global() -> list[str]:
            stream = hub.stream_global_sse()
            global_ready.set()
            return [frame async for frame in stream]

        async def _consume_session() -> list[str]:
            stream = hub.stream_session_sse("sess_hub")
            session_ready.set()
            return [frame async for frame in stream]

        g_task = asyncio.create_task(_consume_global())
        s_task = asyncio.create_task(_consume_session())
        await global_ready.wait()
        await session_ready.wait()
        await asyncio.sleep(0)

        ws_transport = FakeWebSocketTransport()
        conn = await hub.ws.accept(
            ws_transport,
            channel="host_bridge",
            presented_token=ws_cred,
            metadata={"host_id": "desktop_mac_1"},
            enable_heartbeat=True,
        )

        stats = hub.stats()
        assert stats.global_subscribers == 1
        assert stats.session_subscribers == 1
        assert stats.ws_connections == 1
        assert stats.ws_heartbeat_tasks == 1
        assert stats.closed is False

        # 通道一：Global Delta + browser.tab_updated + design.annotations_changed
        hub.publish_global(
            "session",
            "sess_hub",
            "updated",
            revision=2,
            payload={"note": "url=https://x.test?access_token=tok_leak&k=1 hub_secret_998877"},
        )
        hub.publish_browser_tab_updated(
            BrowserTabUpdatedPayload(browser_tab_id="btab_hub_1", session_id="sess_hub", url="http://localhost:3000")
        )
        hub.publish_design_annotations_changed(
            DesignAnnotationsChangedPayload(session_id="sess_hub", browser_tab_id="btab_hub_1", draft_count=1)
        )

        # 通道二：Session SSE + browser.agent_cursor + browser.handoff_required
        hub.publish_session(
            "sess_hub",
            SessionEventType.TEXT_DELTA,
            harness="claude",
            run_id="run_hub",
            payload={"delta": "Bearer leaked_in_session hub_secret_998877"},
        )
        hub.publish_browser_agent_cursor(
            "sess_hub",
            BrowserAgentCursorPayload(browser_tab_id="btab_hub_1", x=10.0, y=20.0),
            harness="claude",
            run_id="run_hub",
        )
        hub.publish_browser_handoff_required(
            "sess_hub",
            BrowserHandoffRequiredPayload(
                browser_tab_id="btab_hub_1",
                reason="captcha",
                origin="https://auth.example.com",
            ),
            harness="claude",
            run_id="run_hub",
        )

        # 脱敏门面快捷方法
        redacted_tool = hub.redact_tool_output("bash", "secret=hub_secret_998877")
        assert "hub_secret_998877" not in redacted_tool
        assert REDACTED in redacted_tool

        # 等待帧到达消费者
        await asyncio.sleep(0.03)
        assert conn.is_closed is False

        # 退出 async with 触发 hub.close()，验证幂等关闭
        await hub.close()
        await hub.close()
        global_frames, session_frames = await asyncio.wait_for(asyncio.gather(g_task, s_task), timeout=1.0)

        final_stats = hub.stats()
        assert final_stats.closed is True
        assert final_stats.global_subscribers == 0
        assert final_stats.session_subscribers == 0
        assert final_stats.ws_connections == 0
        assert final_stats.ws_heartbeat_tasks == 0

    await asyncio.sleep(0)
    assert set(asyncio.all_tasks()) == baseline_tasks

    # 校验所有 SSE 输出均无凭据泄漏
    global_joined = "".join(global_frames)
    session_joined = "".join(session_frames)
    assert "tok_leak" not in global_joined
    assert "hub_secret_998877" not in global_joined
    assert "event: browser.tab_updated\n" in global_joined
    assert "event: design.annotations_changed\n" in global_joined

    assert "leaked_in_session" not in session_joined
    assert "hub_secret_998877" not in session_joined
    assert "event: browser.agent_cursor\n" in session_joined
    assert "event: browser.handoff_required\n" in session_joined

    # 验证 browser.handoff_required 载荷严格携带 browser_tab_id
    handoff_frame = next(f for f in session_frames if "event: browser.handoff_required\n" in f)
    handoff_data = next(line for line in handoff_frame.splitlines() if line.startswith("data: "))
    handoff_obj = json.loads(handoff_data.removeprefix("data: "))
    assert handoff_obj["payload"]["browser_tab_id"] == "btab_hub_1"
    assert "browser_page_id" not in handoff_obj["payload"]


def test_realtime_package_exports_are_clean_and_public_only() -> None:
    """确认 `ello.services.realtime.__init__` 仅导出预期公共符号，且无私有内部模块符号泄漏。"""
    exported = set(realtime_pkg.__all__)
    assert "RealtimeHub" in exported
    assert "GlobalEventBus" in exported
    assert "SessionEventBus" in exported
    assert "WebSocketManager" in exported
    assert "JsonRpcCorrelator" in exported
    assert "SecretRedactor" in exported
    assert "redact_tool_output" in exported
    assert all(not name.startswith("_") for name in exported)
    for name in exported:
        assert hasattr(realtime_pkg, name)
