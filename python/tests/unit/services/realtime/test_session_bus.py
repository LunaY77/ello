"""通道二 SessionEventBus 单元测试：四大 Harness 全事件、背压驱逐、心跳、SSE 线格式与脱敏。"""

from __future__ import annotations

import asyncio
import json
from datetime import UTC, datetime

import pytest
from pydantic import ValidationError

from ello.services.realtime import (
    HARNESS_IDS,
    REDACTED,
    BrowserAgentCursorPayload,
    BrowserHandoffRequiredPayload,
    HarnessId,
    InMemorySecretRegistry,
    SecretRedactor,
    SessionEventBus,
    SessionEventType,
    SessionResyncEvent,
    SessionStreamEvent,
    format_sse_event,
    format_sse_heartbeat,
)


def _fixed_clock() -> datetime:
    return datetime(2026, 12, 1, 6, 0, 0, 500000, tzinfo=UTC)


async def test_session_bus_all_four_harnesses_and_all_fourteen_events() -> None:
    """验证四大 Harness 与全部 14 种规范事件信封及 A2 `browser_tab_id` 约束。"""
    assert set(HARNESS_IDS) == {"native", "claude", "codex", "agy"}
    expected_types = {
        "run.state",
        "text.delta",
        "thinking.delta",
        "tool.started",
        "tool.delta",
        "tool.finished",
        "approval.requested",
        "approval.resolved",
        "context.updated",
        "subagent.started",
        "subagent.progress",
        "subagent.completed",
        "queue.updated",
        "browser.agent_cursor",
        "browser.handoff_required",
        "workbench.command",
        "suggestion.generated",
        "system.notice",
        "error",
    }
    assert {item.value for item in SessionEventType} == expected_types

    bus = SessionEventBus(clock=_fixed_clock)
    harnesses: tuple[HarnessId, ...] = ("native", "claude", "codex", "agy")

    for index, event_type in enumerate(SessionEventType):
        harness = harnesses[index % len(harnesses)]
        if event_type == SessionEventType.BROWSER_AGENT_CURSOR:
            ev = bus.publish_browser_agent_cursor(
                "sess_all",
                BrowserAgentCursorPayload(browser_tab_id="btab_1", x=120.0, y=240.0, action="click"),
                harness=harness,
                run_id="run_1",
            )
        elif event_type == SessionEventType.BROWSER_HANDOFF_REQUIRED:
            ev = bus.publish_browser_handoff_required(
                "sess_all",
                BrowserHandoffRequiredPayload(
                    browser_tab_id="btab_1",
                    reason="passkey",
                    origin="https://github.com",
                    inbox_item_id="inb_1",
                ),
                harness=harness,
                run_id="run_1",
            )
        else:
            ev = bus.publish(
                "sess_all",
                event_type,
                harness=harness,
                run_id="run_1",
                payload={"idx": index},
            )
        assert ev.seq == index + 1
        assert ev.event == event_type
        assert ev.harness == harness
        assert ev.at == "2026-12-01T06:00:00.500Z"

    # A2 约束：禁止在 browser.handoff_required 中使用 browser_page_id
    with pytest.raises(ValidationError):
        BrowserHandoffRequiredPayload.model_validate(
            {"browser_page_id": "btab_bad", "reason": "login", "origin": "https://x.test"}
        )
    with pytest.raises(ValidationError):
        bus.publish(
            "sess_all",
            SessionEventType.BROWSER_HANDOFF_REQUIRED,
            harness="native",
            payload={"browser_page_id": "btab_bad", "reason": "login", "origin": "https://x.test"},
        )

    bus.close()


async def test_session_bus_isolation_replay_and_lru_eviction() -> None:
    """验证跨会话隔离、会话内 Last-Event-ID 重放/缺口 resync 以及空闲会话 LRU 上界。"""
    bus = SessionEventBus(max_replay=3, max_sessions=2, clock=_fixed_clock)

    for idx in range(1, 6):
        bus.publish("sess_a", SessionEventType.TEXT_DELTA, harness="claude", payload={"delta": f"t{idx}"})
    bus.publish("sess_b", SessionEventType.TEXT_DELTA, harness="codex", payload={"delta": "other"})

    # sess_a 环形窗口保留 3, 4, 5；cursor=2 恰好命中连续起点 3
    async with bus.subscribe("sess_a", last_event_id=2) as sub_ok:
        items = [await sub_ok.next_item(), await sub_ok.next_item(), await sub_ok.next_item()]
        assert [it.seq for it in items if isinstance(it, SessionStreamEvent)] == [3, 4, 5]

        # cursor=1 跌出窗口 -> resync_required
        async with bus.subscribe("sess_a", last_event_id=1) as sub_gap:
            gap = await sub_gap.next_item()
            assert isinstance(gap, SessionResyncEvent)
            assert gap.reason == "cursor_evicted"
            assert gap.session_id == "sess_a"

        # 新增 sess_c 触发 LRU：sess_a 有活跃订阅不被淘汰，空闲的 sess_b 被淘汰
        bus.publish("sess_c", SessionEventType.RUN_STATE, harness="agy", payload={"state": "running"})
        assert bus.session_count == 2
        assert bus.latest_seq("sess_a") == 5
        assert bus.latest_seq("sess_b") == 0
        assert bus.latest_seq("sess_c") == 1

    bus.close()


async def test_session_bus_slow_consumer_eviction_does_not_block_siblings() -> None:
    """同一会话下慢订阅者满队列后被确定性驱逐，不影响发布方和同会话健康订阅者。"""
    bus = SessionEventBus(subscriber_queue_size=2, clock=_fixed_clock)
    fast_seqs: list[int] = []
    ready = asyncio.Event()

    async def _fast_consumer() -> None:
        async with bus.subscribe("sess_hot") as sub:
            ready.set()
            async for item in sub:
                assert isinstance(item, SessionStreamEvent)
                fast_seqs.append(item.seq)
                if item.seq == 12:
                    break

    fast_task = asyncio.create_task(_fast_consumer())
    await ready.wait()

    async with bus.subscribe("sess_hot") as slow_sub:
        assert bus.subscriber_count("sess_hot") == 2
        for idx in range(1, 13):
            bus.publish(
                "sess_hot",
                SessionEventType.TOOL_DELTA,
                harness="native",
                run_id="run_fast",
                payload={"chunk": f"line-{idx}"},
            )
            await asyncio.sleep(0)

        await asyncio.wait_for(fast_task, timeout=2.0)
        assert fast_seqs == list(range(1, 13))
        assert slow_sub.evicted is True
        assert slow_sub.disconnect_reason == "slow_consumer"
        assert bus.subscriber_count("sess_hot") == 0

        # 慢订阅者读取立即干净终止，不阻塞
        remaining = [item async for item in slow_sub]
        assert remaining == []

    bus.close()


async def test_session_bus_sse_wire_format_heartbeat_redaction_and_close() -> None:
    """验证单会话 SSE `id:`/`event:`/`data:` 格式、心跳帧、脱敏与优雅关闭无残留任务。"""
    registry = InMemorySecretRegistry(["session_live_secret_88"])
    redactor = SecretRedactor(registry=registry)
    bus = SessionEventBus(heartbeat_interval=0.03, redactor=redactor, clock=_fixed_clock)

    async def _reader() -> list[str]:
        return [frame async for frame in bus.stream_sse("sess_stream")]

    task = asyncio.create_task(_reader())
    await asyncio.sleep(0.05)

    bus.publish(
        "sess_stream",
        SessionEventType.TOOL_FINISHED,
        harness="agy",
        run_id="run_9",
        payload={
            "output": "Authorization: Bearer leak_token_999\nsecret=session_live_secret_88",
            "url": "https://api.test/cb?api_key=leak_query_777&ok=true",
        },
    )
    await asyncio.sleep(0.02)
    bus.close()
    frames = await asyncio.wait_for(task, timeout=1.0)

    assert any(frame == ": ping\n\n" for frame in frames)
    event_frames = [f for f in frames if f.startswith("id: 1\nevent: tool.finished\n")]
    assert len(event_frames) == 1
    wire = event_frames[0]
    assert wire.endswith("\n\n")
    assert "leak_token_999" not in wire
    assert "session_live_secret_88" not in wire
    assert "leak_query_777" not in wire
    assert REDACTED in wire

    data_line = next(line for line in wire.splitlines() if line.startswith("data: "))
    body = json.loads(data_line.removeprefix("data: "))
    assert body["harness"] == "agy"
    assert body["run_id"] == "run_9"
    assert body["session_id"] == "sess_stream"
    assert bus.total_subscriber_count == 0


async def test_session_bus_clear_session_and_sse_framing_guards() -> None:
    """验证 `clear_session()` 立即断开活跃订阅、多行 SSE 规范分帧及 CRLF 注入拦截。"""
    bus = SessionEventBus(clock=_fixed_clock)
    bus.publish("sess_clear", SessionEventType.RUN_STATE, harness="native", payload={"state": "running"})

    async with bus.subscribe("sess_clear") as sub:
        assert bus.subscriber_count("sess_clear") == 1
        bus.clear_session("sess_clear")
        assert bus.subscriber_count("sess_clear") == 0
        assert bus.latest_seq("sess_clear") == 0
        assert await sub.next_item() is None
        assert sub.disconnect_reason == "session_cleared"

    multiline = format_sse_event("text.delta", "line1\nline2\r\nline3", event_id=9, retry_ms=3000)
    assert multiline == "id: 9\nevent: text.delta\nretry: 3000\ndata: line1\ndata: line2\ndata: line3\n\n"
    assert format_sse_heartbeat() == ": ping\n\n"

    with pytest.raises(ValueError, match="CR or LF"):
        format_sse_event("bad\nevent", "ok")
    with pytest.raises(ValueError, match="CR or LF"):
        format_sse_event("ok", "ok", event_id="1\r\nInjected: yes")

    bus.close()


async def test_session_bus_failed_publish_does_not_create_channel_or_evict_idle() -> None:
    """校验失败的会话发布不创建空通道、不递增序号，也不触发空闲会话误淘汰。"""
    bus = SessionEventBus(max_replay=8, max_sessions=1, clock=_fixed_clock)
    bus.publish("sess_keep", SessionEventType.RUN_STATE, harness="native", payload={"state": "running"})
    assert bus.session_count == 1
    assert bus.latest_seq("sess_keep") == 1

    with pytest.raises(ValidationError):
        bus.publish(
            "sess_bad",
            SessionEventType.BROWSER_HANDOFF_REQUIRED,
            harness="claude",
            payload={"browser_page_id": "btab_bad", "reason": "login", "origin": "https://x.test"},
        )

    assert bus.session_count == 1
    assert bus.latest_seq("sess_bad") == 0
    assert bus.latest_seq("sess_keep") == 1

    with pytest.raises(ValidationError):
        bus.publish(
            "sess_keep",
            SessionEventType.BROWSER_AGENT_CURSOR,
            harness="claude",
            payload={"browser_page_id": "btab_bad"},
        )
    assert bus.latest_seq("sess_keep") == 1
    bus.close()
