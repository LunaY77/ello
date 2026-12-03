"""通道一 GlobalEventBus 单元测试：单调 seq、Last-Event-ID 续传、resync_required、背压与心跳。"""

from __future__ import annotations

import asyncio
import json
from datetime import UTC, datetime

import pytest
from pydantic import ValidationError

from ello.services.realtime import (
    KNOWN_GLOBAL_ENTITIES,
    REDACTED,
    RESERVED_V3_ENTITIES,
    BrowserTabUpdatedPayload,
    DesignAnnotationsChangedPayload,
    GlobalDeltaEvent,
    GlobalEventBus,
    InMemorySecretRegistry,
    ResyncRequiredEvent,
    SecretRedactor,
)


def _fixed_clock() -> datetime:
    return datetime(2026, 12, 1, 5, 45, 14, 123000, tzinfo=UTC)


async def test_global_bus_monotonic_seq_entities_and_a2_browser_design_events() -> None:
    """验证单调 seq、UTC 毫秒时间戳、开放 entity（含 kb/canvas）以及 A2 强制 `browser_tab_id`。"""
    bus = GlobalEventBus(clock=_fixed_clock)

    assert "browser" in KNOWN_GLOBAL_ENTITIES
    assert "design" in KNOWN_GLOBAL_ENTITIES
    assert set(RESERVED_V3_ENTITIES) == {"kb", "canvas"}

    ev1 = bus.publish("session", "sess_01", "created", revision=1, payload={"title": "Init"})
    second_ev = bus.publish("kb", "kb_doc_01", "updated", revision=2, payload={"uri": "ello://kb/personal/a.md"})
    ev3 = bus.publish("canvas", "canv_01", "deleted", revision=3)
    ev4 = bus.publish("future_custom_domain", "ent_99", "created")

    assert [ev1.seq, second_ev.seq, ev3.seq, ev4.seq] == [1, 2, 3, 4]
    assert ev1.at == "2026-12-01T05:45:14.123Z"

    tab_ev = bus.publish_browser_tab_updated(
        BrowserTabUpdatedPayload(
            browser_tab_id="btab_01",
            session_id="sess_01",
            url="http://localhost:5173",
            title="Ello App",
        ),
        revision=5,
    )
    assert tab_ev.event == "browser.tab_updated"
    assert tab_ev.entity == "browser"
    assert tab_ev.entity_id == "btab_01"
    assert tab_ev.payload["browser_tab_id"] == "btab_01"
    assert "browser_page_id" not in tab_ev.payload
    assert tab_ev.scope["session_id"] == "sess_01"

    design_ev = bus.publish_design_annotations_changed(
        DesignAnnotationsChangedPayload(
            session_id="sess_01",
            browser_tab_id="btab_01",
            annotation_ids=("pann_1", "pann_2"),
            draft_count=2,
        ),
        revision=6,
    )
    assert design_ev.event == "design.annotations_changed"
    assert design_ev.entity == "design"
    assert design_ev.entity_id == "sess_01"
    assert design_ev.payload["draft_count"] == 2

    # 强制拒绝 A2 废弃字段 browser_page_id
    with pytest.raises(ValidationError):
        BrowserTabUpdatedPayload.model_validate({"browser_page_id": "btab_bad", "url": "http://localhost"})
    with pytest.raises(ValidationError):
        bus.publish(
            "browser",
            "btab_bad",
            "updated",
            event="browser.tab_updated",
            payload={"browser_page_id": "btab_bad"},
        )

    # 非单调显式 seq 被拒绝
    with pytest.raises(ValueError, match="strictly monotonic"):
        bus.publish("bot", "bot_01", "updated", seq=tab_ev.seq)

    bus.close()


async def test_global_bus_last_event_id_exact_replay_and_live_handoff() -> None:
    """`Last-Event-ID` 命中环形缓冲时按序精确补发，并无重复、无遗漏衔接到实时事件。"""
    bus = GlobalEventBus(max_replay=10, clock=_fixed_clock)
    for idx in range(1, 6):
        bus.publish("session", f"sess_{idx}", "updated", revision=idx)

    async with bus.subscribe(last_event_id="2") as sub:
        # 在尚未消费完重放前继续发布实时事件，验证零重复零丢帧
        bus.publish("session", "sess_6", "updated", revision=6)
        bus.publish("session", "sess_7", "updated", revision=7)

        received: list[int] = []
        for _ in range(5):
            item = await sub.next_item()
            assert isinstance(item, GlobalDeltaEvent)
            received.append(item.seq)

    assert received == [3, 4, 5, 6, 7]
    assert bus.subscriber_count == 0
    bus.close()


async def test_global_bus_resync_required_on_gap_ahead_and_invalid_cursor() -> None:
    """游标落后环形窗口、超前于服务端或格式非法时均下发显式 `resync_required` 事件。"""
    bus = GlobalEventBus(max_replay=3, clock=_fixed_clock)
    for idx in range(1, 7):
        bus.publish("bot", f"bot_{idx}", "updated", revision=idx)

    # 环形缓冲仅保留 seq 4, 5, 6
    assert bus.oldest_available_seq == 4
    assert bus.latest_seq == 6

    # cursor=2 跌出窗口（缺少 seq 3）-> resync_required(cursor_evicted)
    async with bus.subscribe(last_event_id=2) as sub_gap:
        first = await sub_gap.next_item()
        assert isinstance(first, ResyncRequiredEvent)
        assert first.event == "resync_required"
        assert first.reason == "cursor_evicted"
        assert first.requested_seq == 2
        assert first.oldest_available_seq == 4
        assert first.latest_seq == 6
        sse = first.to_sse()
        assert "event: resync_required\n" in sse
        assert "id:" not in sse

        # resync 之后仍可无缝接收后续实时事件
        bus.publish("bot", "bot_7", "created", revision=1)
        live = await sub_gap.next_item()
        assert isinstance(live, GlobalDeltaEvent)
        assert live.seq == 7

    # 发布 seq=7 后环形缓冲滑动为 [5, 6, 7]：cursor=3 缺 seq=4，cursor=4 恰好紧贴起点 5
    _, evicted_3 = bus.replay_since(3)
    assert evicted_3 is True
    replayed, needs_resync = bus.replay_since(4)
    assert needs_resync is False
    assert [ev.seq for ev in replayed] == [5, 6, 7]
    limited, _ = bus.replay_since(4, limit=2)
    assert [ev.seq for ev in limited] == [5, 6]

    # cursor=99 超前 -> resync_required(cursor_ahead)
    async with bus.subscribe(last_event_id=99) as sub_ahead:
        ahead = await sub_ahead.next_item()
        assert isinstance(ahead, ResyncRequiredEvent)
        assert ahead.reason == "cursor_ahead"
        assert ahead.requested_seq == 99

    # 非法游标 -> resync_required(invalid_cursor)
    async with bus.subscribe(last_event_id="not-a-number") as sub_bad:
        bad = await sub_bad.next_item()
        assert isinstance(bad, ResyncRequiredEvent)
        assert bad.reason == "invalid_cursor"

    bus.close()


async def test_global_bus_multi_subscriber_and_slow_consumer_isolation() -> None:
    """慢消费者背压触发确定性驱逐并收到 resync_required，绝不阻塞发布方或健康订阅者。"""
    bus = GlobalEventBus(max_replay=32, subscriber_queue_size=3, clock=_fixed_clock)

    fast_received: list[int] = []

    async def _fast_reader(sub_ready: asyncio.Event) -> None:
        async with bus.subscribe() as fast_sub:
            sub_ready.set()
            async for item in fast_sub:
                assert isinstance(item, GlobalDeltaEvent)
                fast_received.append(item.seq)
                if item.seq == 10:
                    break

    ready = asyncio.Event()
    fast_task = asyncio.create_task(_fast_reader(ready))
    await ready.wait()

    async with bus.subscribe() as slow_sub:
        assert bus.subscriber_count == 2
        for idx in range(1, 11):
            bus.publish("run", f"run_{idx}", "updated", revision=idx)
            await asyncio.sleep(0)

        # 慢消费者已被确定性驱逐，健康订阅者照常收全 10 条
        await asyncio.wait_for(fast_task, timeout=2.0)
        assert fast_received == list(range(1, 11))
        assert slow_sub.evicted is True
        assert slow_sub.disconnect_reason == "slow_consumer"
        assert bus.subscriber_count == 0

        # 慢消费者再次读取立即收到 resync_required 后干净结束，不挂死
        tail = [item async for item in slow_sub]
        assert len(tail) == 1
        assert isinstance(tail[0], ResyncRequiredEvent)
        assert tail[0].reason == "slow_consumer"

    bus.close()


async def test_global_bus_sse_heartbeat_redaction_and_graceful_close() -> None:
    """验证全局 SSE 线格式、脱敏、周期心跳及 `close()` 立即唤醒退出。"""
    registry = InMemorySecretRegistry(["global_dyn_secret_42"])
    redactor = SecretRedactor(registry=registry)
    bus = GlobalEventBus(heartbeat_interval=0.03, redactor=redactor, clock=_fixed_clock)

    async def _consume() -> list[str]:
        return [frame async for frame in bus.stream_sse()]

    consumer = asyncio.create_task(_consume())
    await asyncio.sleep(0.05)

    bus.publish(
        "connector",
        "conn_1",
        "updated",
        revision=2,
        payload={
            "webhook": "https://hooks.example.com/in?token=secret_query_val&ok=1",
            "note": "contains global_dyn_secret_42",
        },
    )
    await asyncio.sleep(0.02)
    bus.close()
    frames = await asyncio.wait_for(consumer, timeout=1.0)

    assert any(frame == ": ping\n\n" for frame in frames)
    data_frames = [f for f in frames if f.startswith("id: 1\n")]
    assert len(data_frames) == 1
    assert "secret_query_val" not in data_frames[0]
    assert "global_dyn_secret_42" not in data_frames[0]
    assert REDACTED in data_frames[0]

    data_line = next(line for line in data_frames[0].splitlines() if line.startswith("data: "))
    parsed = json.loads(data_line.removeprefix("data: "))
    assert parsed["seq"] == 1
    assert parsed["entity"] == "connector"
    assert parsed["op"] == "updated"


async def test_global_bus_failed_publish_does_not_corrupt_seq_or_ring() -> None:
    """校验失败的发布不递增 latest_seq、不制造幽灵序号空洞，不误触发 resync_required。"""
    bus = GlobalEventBus(max_replay=8, clock=_fixed_clock)

    with pytest.raises(ValidationError):
        bus.publish(
            "browser",
            "btab_bad",
            "updated",
            event="browser.tab_updated",
            payload={"browser_page_id": "btab_bad"},
        )

    assert bus.latest_seq == 0
    assert bus.oldest_available_seq is None

    ok = bus.publish("session", "sess_ok", "created", revision=1)
    assert ok.seq == 1
    assert bus.latest_seq == 1

    # 首条失败后继续发布，游标 0 仍可精确重放 seq=1，不会误发 resync_required
    async with bus.subscribe(last_event_id=0) as sub:
        first = await sub.next_item()
        assert isinstance(first, GlobalDeltaEvent)
        assert first.seq == 1

    # 已有事件后再次非法发布也不递增 latest_seq
    with pytest.raises(ValidationError):
        bus.publish("browser", "btab_bad2", "updated", payload={"browser_page_id": "btab_bad2"})
    assert bus.latest_seq == 1
    bus.close()
