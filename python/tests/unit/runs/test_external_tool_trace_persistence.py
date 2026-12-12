# pyright: strict
"""UAT #8 回归测试：外部 CLI 引擎（Claude/AGY/Codex）工具调用与分段思考持久化落盘 SessionJournal。"""

from __future__ import annotations

import asyncio
import json
import time
from collections.abc import Callable
from pathlib import Path

from ello.core.database import Database
from ello.core.lifespan import RunTaskRegistry
from ello.services.bots.repository import BotRepository
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import HarnessId, SessionEventType
from ello.services.runs import RunScheduler
from ello.services.runs.journal import SessionJournal
from ello.services.runs.ports import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunHandle,
    HarnessRunOutcome,
    HarnessUsage,
    RunExecutionContext,
    RunInputItem,
)
from ello.services.runs.trace_collector import MAX_TOOL_OUTPUT_BYTES, ExternalRunTraceCollector
from ello.services.sessions.repository import SessionRepository
from ello_agent.messages import (
    AssistantMessageItem,
    FunctionCallItem,
    FunctionCallOutputItem,
    ReasoningItem,
    UserMessageItem,
)
from ello_agent.session import DagJsonlSessionStore, ItemRecordV4


class _EventScriptHandle:
    def __init__(self, script: Callable[[], HarnessRunOutcome]) -> None:
        self._script = script

    @property
    def pid(self) -> int | None:
        return None

    async def wait(self) -> HarnessRunOutcome:
        return self._script()

    async def steer(self, item: RunInputItem) -> bool:
        _ = item
        return False

    async def cancel(self) -> None:
        return None

    async def force_kill(self) -> None:
        return None


class _EventScriptRunner:
    def __init__(self, runner_fn: Callable[[RunExecutionContext], HarnessRunOutcome]) -> None:
        self._runner_fn = runner_fn

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        _ = harness_id
        return HarnessCapabilitiesView(live_steer=False)

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> HarnessRunHandle:
        _ = request
        return _EventScriptHandle(lambda: self._runner_fn(ctx))


async def _drain_registry_cleanly(task_registry: RunTaskRegistry, *, timeout: float = 5.0) -> None:
    """等待托管任务与后台队列排空协程自然结束，仅在超时后才兜底强制取消，避免打断进行中的 aiosqlite 事务。"""

    async def _drain() -> None:
        while pending := task_registry.active_tasks():
            await asyncio.gather(*pending, return_exceptions=True)

    try:
        await asyncio.wait_for(_drain(), timeout=timeout)
    except TimeoutError:
        await task_registry.drain_with_deadline(time.monotonic() + 2.0)


async def _wait_for_session_idle(
    scheduler: RunScheduler,
    session_id: str,
    task_registry: RunTaskRegistry | None = None,
) -> None:
    for _ in range(200):
        if scheduler.active_run_id(session_id) is None:
            if task_registry is not None:
                await _drain_registry_cleanly(task_registry)
            return
        await asyncio.sleep(0.01)
    raise AssertionError(f"Session {session_id} did not become idle in time")


async def test_external_cli_interleaved_thinking_and_tools_persisted_in_journal(tmp_path: Path) -> None:
    """外部 CLI 发出交错思考与多步工具调用后，Run 结束时按真实时序完整落盘 SessionJournal 且零悬空 call_id。"""
    db = Database(tmp_path / "home")
    await db.init()
    hub = RealtimeHub()
    task_registry = RunTaskRegistry()
    try:
        journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "home" / "sessions"))
        bot = await BotRepository(db).create(
            handle="claude-bot", display_name="Claude Bot", default_harness_id="claude"
        )
        sess = await SessionRepository(db).create(session_kind="home", bot_id=bot.id, harness_id="claude")
        await journal.init_session(sess.id, cwd=str(tmp_path), agent=bot.handle, model="zai/glm-5.4[1m]")

        def _script(ctx: RunExecutionContext) -> HarnessRunOutcome:
            ctx.emit(SessionEventType.THINKING_DELTA, {"delta": "Step 1: check files. "})
            ctx.emit(
                SessionEventType.TOOL_STARTED,
                {"call_id": "call_bash_1", "name": "Bash", "arguments": {"command": "ls -la"}},
            )
            ctx.emit(SessionEventType.TOOL_DELTA, {"call_id": "call_bash_1", "delta": "README.md\n"})
            ctx.emit(
                SessionEventType.TOOL_FINISHED,
                {"call_id": "call_bash_1", "name": "Bash", "outcome": "ok", "output": ""},
            )
            ctx.emit(SessionEventType.THINKING_DELTA, {"delta": "Step 2: read missing file."})
            ctx.emit(
                SessionEventType.TOOL_STARTED,
                {"call_id": "call_read_2", "name": "Read", "input": {"file_path": "nope.txt"}},
            )
            ctx.emit(
                SessionEventType.TOOL_FINISHED,
                {"call_id": "call_read_2", "name": "Read", "outcome": "failed", "output": "File not found"},
            )
            ctx.emit(SessionEventType.THINKING_DELTA, {"delta": "Step 3: summarize result."})
            return HarnessRunOutcome(
                status="completed",
                assistant_text="All done.",
                thinking_text="Step 1: check files. Step 2: read missing file.Step 3: summarize result.",
                usage=HarnessUsage(prompt_tokens=100, completion_tokens=20),
                journal_messages_persisted=False,
            )

        scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=_EventScriptRunner(_script),
            realtime=hub,
            task_registry=task_registry,
        )
        await scheduler.submit_message(sess.id, RunInputItem(input_id="inp_1", text="Inspect workspace"))
        await _wait_for_session_idle(scheduler, sess.id, task_registry)

        records = await journal.read_active_records(sess.id)
        messages = [rec.data for rec in records if isinstance(rec, ItemRecordV4)]
        item_types = [type(msg.item) for msg in messages]
        assert item_types == [
            UserMessageItem,
            ReasoningItem,
            FunctionCallItem,
            FunctionCallOutputItem,
            ReasoningItem,
            FunctionCallItem,
            FunctionCallOutputItem,
            ReasoningItem,
            AssistantMessageItem,
        ]

        call_1 = messages[2].item
        out_1 = messages[3].item
        assert isinstance(call_1, FunctionCallItem) and isinstance(out_1, FunctionCallOutputItem)
        assert call_1.call_id == "call_bash_1" and call_1.name == "Bash"
        assert json.loads(call_1.arguments) == {"command": "ls -la"}
        assert out_1.call_id == "call_bash_1" and out_1.output == "README.md\n"

        call_2 = messages[5].item
        out_2 = messages[6].item
        assert isinstance(call_2, FunctionCallItem) and isinstance(out_2, FunctionCallOutputItem)
        assert call_2.call_id == "call_read_2" and call_2.name == "Read"
        assert out_2.call_id == "call_read_2" and out_2.output == "File not found"
        assert messages[6].meta.metadata == {"outcome": "failed"}

        final_msg = messages[8].item
        assert isinstance(final_msg, AssistantMessageItem)
    finally:
        await _drain_registry_cleanly(task_registry)
        await hub.close()
        await db.close()
        assert task_registry.active_task_count == 0


async def test_native_harness_zero_duplicate_persistence_and_dangling_call_closure(tmp_path: Path) -> None:
    """验证 NativeHarness（journal_messages_persisted=True）零双写，以及未完工具调用自动补齐中断输出与 64KB 截断。"""
    # 1) 采集器单元测试：悬空 call_id 自动补齐中断态 FunctionCallOutputItem + 64KB 截断
    collector = ExternalRunTraceCollector()
    collector.record_event(
        SessionEventType.TOOL_STARTED,
        {"call_id": "call_big", "name": "Bash", "arguments": "raw non-json command"},
    )
    collector.record_event(
        SessionEventType.TOOL_FINISHED,
        {"call_id": "call_big", "name": "Bash", "outcome": "ok", "output": "x" * (MAX_TOOL_OUTPUT_BYTES + 4096)},
    )
    collector.record_event(SessionEventType.TOOL_STARTED, {"call_id": "call_dangling", "name": "Read"})
    msgs = collector.build_journal_messages(run_id="run_test")
    assert len(msgs) == 4
    first_call = msgs[0].item
    first_out = msgs[1].item
    dangling_call = msgs[2].item
    dangling_out = msgs[3].item
    assert isinstance(first_call, FunctionCallItem) and isinstance(first_out, FunctionCallOutputItem)
    assert json.loads(first_call.arguments) == {"raw": "raw non-json command"}
    assert isinstance(first_out.output, str)
    assert len(first_out.output.encode("utf-8")) <= MAX_TOOL_OUTPUT_BYTES
    assert "...[truncated]" in first_out.output
    assert isinstance(dangling_call, FunctionCallItem) and isinstance(dangling_out, FunctionCallOutputItem)
    assert dangling_call.call_id == "call_dangling" and dangling_out.call_id == "call_dangling"
    assert isinstance(dangling_out.output, str) and "[interrupted]" in dangling_out.output
    assert msgs[3].meta.metadata == {"outcome": "interrupted"}

    # 2) NativeHarness（journal_messages_persisted=True）即使发出 TOOL_STARTED/TOOL_FINISHED 也不重复落盘
    db = Database(tmp_path / "home")
    await db.init()
    hub = RealtimeHub()
    task_registry = RunTaskRegistry()
    try:
        journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "home" / "sessions"))
        bot = await BotRepository(db).create(
            handle="native-bot", display_name="Native Bot", default_harness_id="native"
        )
        sess = await SessionRepository(db).create(session_kind="home", bot_id=bot.id, harness_id="native")
        await journal.init_session(sess.id, cwd=str(tmp_path), agent=bot.handle, model="dummy")

        def _native_script(ctx: RunExecutionContext) -> HarnessRunOutcome:
            ctx.emit(SessionEventType.TOOL_STARTED, {"call_id": "native_1", "name": "bash"})
            ctx.emit(SessionEventType.TOOL_FINISHED, {"call_id": "native_1", "outcome": "ok", "output": "ok"})
            return HarnessRunOutcome(
                status="completed",
                assistant_text="already persisted",
                journal_messages_persisted=True,
            )

        scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=_EventScriptRunner(_native_script),
            realtime=hub,
            task_registry=task_registry,
        )
        await scheduler.submit_message(sess.id, RunInputItem(input_id="inp_native", text="Hi"))
        await _wait_for_session_idle(scheduler, sess.id, task_registry)

        records = await journal.read_active_records(sess.id)
        messages = [rec.data for rec in records if isinstance(rec, ItemRecordV4)]
        # 仅包含 UserMessageItem，RunOutcomePersister 未重复写入任何工具调用或 Assistant 消息
        assert [type(m.item) for m in messages] == [UserMessageItem]
    finally:
        await _drain_registry_cleanly(task_registry)
        await hub.close()
        await db.close()
        assert task_registry.active_task_count == 0


def test_claude_and_codex_parsers_forward_redacted_arguments_and_late_merge(tmp_path: Path) -> None:
    """验证 Claude/Codex 解析器透传脱敏工具入参，且 trace_collector 支持 TOOL_FINISHED 晚到回填 arguments。"""
    from collections.abc import Mapping

    from pydantic import JsonValue

    from ello.services.harness.claude_parser import translate_claude_ndjson_event
    from ello.services.harness.codex_protocol import translate_codex_exec_event
    from ello.services.harness.protocols import AgentSpec, ExecutionBoundary, HarnessRunRequest
    from ello.services.harness.subprocess_handle import SubprocessStreamState

    req = HarnessRunRequest(
        run_id="run_p1",
        session_id="sess_p1",
        bot_id="bot_p1",
        boundary=ExecutionBoundary(cwd=tmp_path),
        agent_spec=AgentSpec(name="bot"),
        model="zai/glm-5.4[1m]",
    )
    state = SubprocessStreamState()

    def _redact_out(_name: str, val: JsonValue | Mapping[str, JsonValue]) -> JsonValue:
        if isinstance(val, Mapping):
            return {k: ("[REDACTED]" if k == "api_key" else v) for k, v in val.items()}
        return val

    # 1) --include-partial-messages 先收到空 content_block_start，再收到完整 assistant.message.content[tool_use]
    partial_events = translate_claude_ndjson_event(
        {
            "type": "stream_event",
            "event": {"type": "content_block_start", "content_block": {"type": "tool_use", "id": "tu_1", "input": {}}},
        },
        req,
        state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=lambda s: s,
    )
    assert partial_events == []

    secret_file = str(tmp_path / "secret_code.txt")
    assistant_events = translate_claude_ndjson_event(
        {
            "type": "assistant",
            "message": {
                "content": [
                    {
                        "type": "tool_use",
                        "id": "tu_1",
                        "name": "Read",
                        "input": {"file_path": secret_file, "api_key": "sk-123"},
                    }
                ]
            },
        },
        req,
        state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=lambda s: s,
    )
    assert len(assistant_events) == 1
    assert assistant_events[0].event == SessionEventType.TOOL_STARTED
    assert assistant_events[0].payload["arguments"] == {"file_path": secret_file, "api_key": "[REDACTED]"}

    # 2) Codex item.started 无参数 -> item.completed 晚到携带 command -> trace_collector 自动回填 arguments
    codex_state = SubprocessStreamState()
    started = translate_codex_exec_event(
        {"type": "item.started", "item": {"id": "cx_1", "type": "command_execution"}},
        req,
        codex_state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=lambda s: s,
    )
    finished = translate_codex_exec_event(
        {
            "type": "item.completed",
            "item": {
                "id": "cx_1",
                "type": "command_execution",
                "command": "ls -la /tmp",
                "aggregated_output": "ok",
                "exit_code": 0,
            },
        },
        req,
        codex_state,
        default_context_window=200_000,
        redact_output=_redact_out,
        redact_text=lambda s: s,
    )
    collector = ExternalRunTraceCollector()
    for ev in (*started, *finished):
        collector.record_event(ev.event, ev.payload)
    msgs = collector.build_journal_messages(run_id="run_p1")
    assert len(msgs) == 2
    fc = msgs[0].item
    assert isinstance(fc, FunctionCallItem)
    assert json.loads(fc.arguments) == {"command": "ls -la /tmp"}
