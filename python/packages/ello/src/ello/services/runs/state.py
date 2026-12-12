# pyright: strict
"""运行调度内存状态模型与纯转换辅助函数。"""

from __future__ import annotations

import asyncio
import json
from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Any, Literal, cast

from pydantic import JsonValue

from ello.models import BotRow, RunQueueItemRow, SessionRow
from ello.services.realtime.session_bus import HARNESS_IDS, HarnessId
from ello.tracing.context import W3CTraceContext, get_current_trace_context, parse_traceparent
from ello_agent.messages import Message, UsageTotals

from .gate import SlotPermit
from .ports import HarnessRunHandle, HarnessRunOutcome, RunInputItem, RunLifecycleState, WaitSlotStatus
from .trace_collector import ExternalRunTraceCollector

if TYPE_CHECKING:
    from ello.tracing.harness import HarnessRunSpan

type HarnessSyncMode = Literal["delta", "delta_lca", "full_new", "full_rewind_fallback"]


def _empty_mtime_map() -> dict[str, int]:
    return {}


@dataclass(slots=True)
class ActiveRun:
    """运行中单次 Run 的进程内状态机、并发槽凭证与追踪上下文。"""

    run_id: str
    session_id: str
    bot_id: str
    harness_id: HarnessId
    priority: int
    is_background: bool
    phase: RunLifecycleState = RunLifecycleState.PENDING
    cancel_requested: bool = False
    drain_queue_on_exit: bool = True
    wait_status: WaitSlotStatus | None = None
    permit: SlotPermit | None = None
    handle: HarnessRunHandle | None = None
    task: asyncio.Task[None] | None = None
    expected_head_node_id: str | None = None
    initial_harness_ref_stale: bool = False
    initial_rewind_id: str | None = None
    track_consistency: bool = False
    parent_trace_context: W3CTraceContext | None = None
    trace_context: W3CTraceContext | None = None
    run_span: HarnessRunSpan | None = None
    swarm_id: str | None = None
    dispatch_id: str | None = None
    worktree_id: str | None = None
    wait_started_mono: float | None = None
    wait_event_id: str | None = None
    cache_break_reason: str | None = None
    effective_cwd: str | None = None
    scratch_baseline_mtimes: dict[str, int] = field(default_factory=_empty_mtime_map)
    external_trace: ExternalRunTraceCollector = field(default_factory=ExternalRunTraceCollector)
    lock: asyncio.Lock = field(default_factory=asyncio.Lock)


@dataclass(frozen=True, slots=True)
class HarnessSwitchPlan:
    """同会话切换 Harness 时的线程复用与交接上下文方案。"""

    next_harness: str
    native_ref: str | None
    handoff_context: str
    sync_mode: HarnessSyncMode
    outgoing_head_node_id: str | None
    reused_native_ref: bool
    lca_node_id: str | None = None


def as_harness_id(raw: str) -> HarnessId:
    """将字符串规范化为合法 `HarnessId`，未知值回落为 `native`。"""
    if raw in HARNESS_IDS:
        return cast("HarnessId", raw)
    return "native"


def parse_bool_setting(raw_json: str | None, *, default: bool) -> bool:
    """容错解析布尔型全局设置 JSON。"""
    if raw_json is None:
        return default
    try:
        parsed = json.loads(raw_json)
    except ValueError:
        return default
    return bool(parsed) if isinstance(parsed, bool) else default


def parse_follow_up_behavior(raw_json: str | None) -> Literal["steer", "queue"]:
    """容错解析运行中追问默认行为（默认 `steer`）。"""
    if raw_json is None:
        return "steer"
    try:
        parsed = json.loads(raw_json)
    except ValueError:
        return "steer"
    if parsed == "queue":
        return "queue"
    return "steer"


def build_user_message(item: RunInputItem, *, run_id: str) -> Message:
    """将入站 `RunInputItem` 构造为持久化至 DAG v4 的 `Message` 对象。"""
    parts: list[dict[str, Any]] = []
    if item.parts:
        parts.extend(dict(part) for part in item.parts)
    if not parts:
        parts.append({"type": "input_text", "text": item.text})
    metadata: dict[str, JsonValue] | None = None
    if item.segments or item.mentioned_bot_ids:
        metadata = {
            "segments": list(item.segments),
            "mentioned_bot_ids": list(item.mentioned_bot_ids),
        }
    message = Message.user(parts, input_id=item.input_id, run_id=run_id)
    meta_updates: dict[str, Any] = {}
    if metadata is not None:
        meta_updates["metadata"] = metadata
    if item.event is not None:
        meta_updates["event"] = dict(item.event)
    if not meta_updates:
        return message
    return message.model_copy(update={"meta": message.meta.model_copy(update=meta_updates)})


def to_usage_totals(outcome: HarnessRunOutcome) -> UsageTotals | None:
    """将 `HarnessRunOutcome.usage` 转换为内核 `UsageTotals`。"""
    if outcome.usage is None:
        return None
    return UsageTotals(
        requests=outcome.usage.requests,
        tool_calls=outcome.usage.tool_calls,
        prompt_tokens=outcome.usage.prompt_tokens,
        completion_tokens=outcome.usage.completion_tokens,
        cache_read_tokens=outcome.usage.cache_read_tokens,
        cache_write_tokens=outcome.usage.cache_write_tokens,
    )


def resolve_permission_mode(session_row: SessionRow, bot: BotRow | None) -> str:
    """按 Session 覆写 -> Bot 默认 -> `accept_edits` 优先级解析生效权限模式。"""
    if session_row.permission_mode_override:
        return session_row.permission_mode_override
    if bot is not None and bot.default_permission_mode != "inherit":
        return bot.default_permission_mode
    return "accept_edits"


def deserialize_queue_input(row: RunQueueItemRow) -> RunInputItem:
    """从 `run_queue_items.payload_json` 反序列化 `RunInputItem`。"""
    raw = json.loads(row.payload_json)
    if isinstance(raw, dict):
        return RunInputItem.model_validate(raw)
    return RunInputItem(input_id=row.input_id, text=str(raw))


def resolve_parent_trace_context(
    *,
    parent_context: W3CTraceContext | None,
    traceparent: str | None,
    tracestate: str | None,
) -> W3CTraceContext | None:
    """按显式上下文 -> W3C header -> 当前协程上下文顺序解析父 Trace Context。"""
    if parent_context is not None:
        return parent_context
    if traceparent:
        parsed = parse_traceparent(traceparent, tracestate=tracestate)
        if parsed is not None:
            return parsed
    return get_current_trace_context()


__all__ = [
    "ActiveRun",
    "HarnessSwitchPlan",
    "HarnessSyncMode",
    "as_harness_id",
    "build_user_message",
    "deserialize_queue_input",
    "parse_bool_setting",
    "parse_follow_up_behavior",
    "resolve_parent_trace_context",
    "resolve_permission_mode",
    "to_usage_totals",
]
