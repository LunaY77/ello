"""RFC-1B 5 组离线确定性故障注入回归套件（基于 ScriptedModel）。

覆盖：
1. v4 DAG 崩溃悬空 tool_use 自动修补 + rewind/fork 边界保护；
2. LoopGuard L1/L2 死循环熔断 + max_output_tokens 续写/残缺 JSON 丢弃 + 纯 Reasoning 重试 + SSE 超限被动压缩；
3. 40 轮长程历史压缩保真（WorkingLedger + git status 兜底 + 禁工具覆写 + Map-Reduce + 保尾裁剪）；
4. 工具层容错（edit 4 级匹配链、bash 非交互/超时保输出/FD 清理/跨轮 cwd+env、read 40K+流式、grep、FileReadState）；
5. 进程内 spawn_subagent 隔离探索与深度限制 + NativeControlTools + 单层审批门禁 + NativeHarness.compact()。
"""

from __future__ import annotations

import asyncio
import json
import os
import sys
import time
from collections.abc import AsyncGenerator
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, ClassVar

import pytest

from ello.services.harness.base import (
    ApprovalDecision,
    ApprovalRequest,
    ExecutionBoundary,
    HarnessCompactRequest,
    HarnessEvent,
    HarnessRunRequest,
)
from ello.services.harness.native import NativeHarness
from ello.services.harness.native_control_tools import NativeControlPlanePorts, build_native_control_tools
from ello.services.harness.native_events import build_native_tool_gate
from ello.services.permissions import PermissionEngine, PermissionPolicy
from ello.services.realtime import SecretRedactor, SessionEventType
from ello_agent import (
    Agent,
    AgentConfig,
    AgentRuntime,
    AgentSpec,
    CompactionPolicy,
    Message,
)
from ello_agent.context import ContextBuildRequest, ContextManager, EnvironmentInfoSource
from ello_agent.context.pruning import prune_message
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ContextOverflowError, InvalidParameterError, ToolError, ToolTimeoutError
from ello_agent.events import (
    RunCompleted,
    RunFailed,
    SubagentCompleted,
    SubagentStarted,
)
from ello_agent.loop import LoopDetectedError, LoopGuard, LoopGuardConfig
from ello_agent.messages import FunctionCallItem, ItemMeta, ReasoningItem, ReasoningSummaryPart
from ello_agent.models import (
    ResolvedModel,
    ResponseFailedError,
    RetryPolicy,
    StaticResolver,
)
from ello_agent.models.retry import is_context_overflow
from ello_agent.session import DagJsonlSessionStore, SessionHeaderV4
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import (
    FileReadState,
    ToolContext,
    ToolRound,
)
from ello_agent.tools.builtin import (
    BashArgs,
    BashTool,
    EditArgs,
    EditTool,
    GrepArgs,
    GrepTool,
    PlanStepInput,
    PlanUpdateArgs,
    PlanUpdateTool,
    ReadArgs,
    ReadTool,
    SpawnSubagentArgs,
    SpawnSubagentTool,
)
from ello_agent.tools.shells import BackgroundShells


def _completed_event(
    output: list[dict[str, Any]],
    *,
    input_tokens: int = 100,
    output_tokens: int = 20,
) -> dict[str, Any]:
    return {
        "type": "response.completed",
        "response": {
            "id": "resp_1",
            "model": "test-model",
            "output": output,
            "usage": {"input_tokens": input_tokens, "output_tokens": output_tokens},
        },
    }


def _incomplete_event(output: list[dict[str, Any]], *, reason: str = "max_output_tokens") -> dict[str, Any]:
    return {
        "type": "response.incomplete",
        "response": {
            "id": "resp_inc",
            "model": "test-model",
            "output": output,
            "incomplete_details": {"reason": reason},
            "usage": {"input_tokens": 50, "output_tokens": 20},
        },
    }


def _text_item(text: str) -> dict[str, Any]:
    return {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": text}]}


def _fc_item(name: str, args: dict[str, Any], *, call_id: str) -> dict[str, Any]:
    return {"type": "function_call", "call_id": call_id, "name": name, "arguments": json.dumps(args)}


def _make_resolved(
    turns: list[list[dict[str, Any]]],
    *,
    context_window: int | None = 128_000,
    effort: str | None = None,
) -> ResolvedModel:
    iterator = iter(turns)

    async def _completion(**kwargs: Any) -> AsyncGenerator[dict[str, Any]]:
        events = next(iterator)
        for ev in events:
            yield ev

    params: dict[str, Any] = {"model": "test-model"}
    if effort is not None:
        params["reasoning_effort"] = effort
    return ResolvedModel(params=params, context_window=context_window, completion=_completion)


# ---------------------------------------------------------------------------
# Suite 1: 崩溃恢复与 v4 DAG 边界保护
# ---------------------------------------------------------------------------


@pytest.mark.asyncio
async def test_v4_dangling_tool_repair_and_boundary_guard(tmp_path: Path) -> None:
    store = DagJsonlSessionStore(tmp_path)
    sid = "sess_01ARZ3NDEKTSV4RRFFQ69G5FAV"
    writer = await store.create(
        SessionHeaderV4(
            id=sid,
            created_at=datetime.now(UTC),
            cwd=str(tmp_path),
            agent="dev",
            model="test-model",
        )
    )
    user_entry = writer.append_item(Message.user("run tests", run_id="r1"))
    call_msg = Message(
        item=FunctionCallItem(call_id="call_crash_1", name="bash", arguments='{"command":"pytest"}'),
        meta=ItemMeta(run_id="r1"),
    )
    call_entry = writer.append_item(call_msg)
    await writer.sync()
    await writer.close()

    # 1. 重载上下文状态：悬空 function_call 必须自动补齐失败结果
    state = await store.build_context_state(sid)
    assert len(state.messages) == 3
    repaired = state.messages[-1]
    assert repaired.tool_call_id == "call_crash_1"
    assert repaired.outcome == "failed"
    assert repaired.text == "[Session interrupted before tool finished]"

    # 2. fork 在悬空 function_call 处必须被禁止
    with pytest.raises(InvalidParameterError, match="function_call"):
        await store.fork(sid, up_to_node_id=call_entry.node_id)

    # 3. 补上 tool output 后，禁止 rewind 切在 function_call 与 function_call_output 之间
    writer2, _ = await store.open(sid)
    out_entry = writer2.append_item(Message.tool("call_crash_1", "ok", outcome="success", run_id="r1"))
    await writer2.sync()
    with pytest.raises(InvalidParameterError, match="function_call"):
        await writer2.rewind(out_entry.node_id)
    # 切在 user 消息边界之前则合法
    rewound = await writer2.rewind(user_entry.node_id)
    assert rewound.new_head_node_id is None
    await writer2.close()


# ---------------------------------------------------------------------------
# Suite 2: LoopGuard 熔断、截断续写、空推理重试与 SSE 超限被动压缩
# ---------------------------------------------------------------------------


@pytest.mark.asyncio
async def test_loop_guard_nudge_and_trip_via_scripted_model(tmp_path: Path) -> None:
    target = tmp_path / "sample.txt"
    target.write_text("hello world\n", encoding="utf-8")

    # 连续 5 次完全相同的 read 调用：第 3 次触发 L1 尾注纠偏，第 5 次触发 L2 熔断
    turns = [[_completed_event([_fc_item("read", {"file_path": "sample.txt"}, call_id=f"c{i}")])] for i in range(6)]
    runtime = AgentRuntime(model_resolver=StaticResolver(_make_resolved(turns)))
    env = LocalEnvironment(tmp_path)
    agent = Agent(
        AgentSpec(name="dev", model="primary", tools=("read",)),
        runtime,
        config=AgentConfig(environment=env, session_id="sess_loop"),
    )
    events = [ev async for ev in agent.stream("read the file")]
    await agent.aclose()
    await env.aclose()

    assert isinstance(events[-1], RunFailed)
    assert isinstance(events[-1].error, LoopDetectedError)
    # 验证第 3 轮后队尾注入了 <system-reminder> 且第 4 次请求收到该提醒
    reminders = [m for m in agent.context.history if m.role == "user" and "<system-reminder>" in m.text]
    assert len(reminders) == 1
    assert "3 times in a row" in reminders[0].text


def test_loop_guard_consecutive_failures_pingpong_and_compaction_stall() -> None:
    guard = LoopGuard(LoopGuardConfig())
    # 连续失败 4 轮 L1，7 轮 L2
    for i in range(1, 8):
        call = FunctionCallItem(call_id=f"f{i}", name="edit", arguments=json.dumps({"n": i}))
        tr = ToolRound([call])
        tr.settle(call, Message.tool(f"f{i}", "err", outcome="failed"))
        verdict = guard.record_tool_round(tr)
        if i == 4:
            assert verdict.action == "nudge"
        elif i == 7:
            assert verdict.action == "trip"
            assert verdict.reason == "consecutive_tool_failures"

    # A<->B 乒乓 3 轮 L1，4 轮 L2
    pp_guard = LoopGuard(LoopGuardConfig())
    for i in range(8):
        name = "read" if i % 2 == 0 else "edit"
        call = FunctionCallItem(call_id=f"p{i}", name=name, arguments='{"file_path":"a.py"}')
        tr = ToolRound([call])
        tr.settle(call, Message.tool(f"p{i}", "ok", outcome="success"))
        verdict = pp_guard.record_tool_round(tr)
        if i == 5:
            assert verdict.action == "nudge"
            assert verdict.reason == "pingpong_loop"
        elif i == 7:
            assert verdict.action == "trip"

    # 连续 2 次 Compaction 间净推进 < 3 轮直接熔断
    c_guard = LoopGuard(LoopGuardConfig())
    assert c_guard.record_compaction().action == "ok"
    assert c_guard.record_compaction().action == "trip"


@pytest.mark.asyncio
async def test_max_output_tokens_continuation_truncated_json_and_empty_reasoning(tmp_path: Path) -> None:
    # 1. max_output_tokens 截断纯文本 -> 自动续写并最终完成
    turns1 = [
        [_incomplete_event([_text_item("Part 1 ")])],
        [_completed_event([_text_item("Part 2 done.")])],
    ]
    runtime = AgentRuntime(model_resolver=StaticResolver(_make_resolved(turns1)))
    agent = Agent(AgentSpec(name="dev", model="primary", tools=()), runtime)
    res = await agent.run("write long output")
    assert res.output == "Part 2 done."
    assert res.turns == 2

    # 2. max_output_tokens 截断在残缺 tool JSON 中途 -> 不入正式历史
    bad_call_item = {"type": "function_call", "call_id": "bad_1", "name": "edit", "arguments": '{"file_path": "a.py'}
    turns2 = [
        [_incomplete_event([bad_call_item])],
        [_completed_event([_text_item("Recovered cleanly")])],
    ]
    runtime2 = AgentRuntime(model_resolver=StaticResolver(_make_resolved(turns2)))
    agent2 = Agent(AgentSpec(name="dev", model="primary", tools=()), runtime2)
    res2 = await agent2.run("edit big block")
    assert res2.output == "Recovered cleanly"
    assert not any(isinstance(m.item, FunctionCallItem) and m.item.call_id == "bad_1" for m in agent2.context.history)

    # 3. 纯 ReasoningItem 空输出 -> 自动追问重试 1 次
    reasoning_only = {"type": "reasoning", "id": "rs_1", "summary": [{"type": "summary_text", "text": "thinking"}]}
    turns3 = [
        [_completed_event([reasoning_only])],
        [_completed_event([_text_item("Actual final answer")])],
    ]
    runtime3 = AgentRuntime(model_resolver=StaticResolver(_make_resolved(turns3)))
    agent3 = Agent(AgentSpec(name="dev", model="primary", tools=()), runtime3)
    res3 = await agent3.run("think and answer")
    assert res3.output == "Actual final answer"
    assert res3.turns == 2


def test_retry_policy_and_sse_overflow_classification() -> None:
    policy = RetryPolicy()
    assert policy.max_delay_ms == 75_000
    assert policy.request_max_retries == 5

    sse_err = ResponseFailedError("maximum context length exceeded", code="context_length_exceeded")
    assert is_context_overflow(sse_err)

    class _Fake422(Exception):
        status_code = 422
        body: ClassVar[dict[str, Any]] = {"error": {"message": "Input tokens exceed model token limit"}}

    assert is_context_overflow(_Fake422())


# ---------------------------------------------------------------------------
# Suite 3: 40 轮压缩保真（WorkingLedger + git 兜底 + 禁工具覆写 + Map-Reduce + 保尾裁剪）
# ---------------------------------------------------------------------------


@pytest.mark.asyncio
async def test_compaction_working_ledger_no_tool_overwrite_and_pruning(tmp_path: Path) -> None:
    # 初始化真实临时 git 仓库
    env = LocalEnvironment(tmp_path)
    for git_argv in (
        ("git", "init"),
        ("git", "config", "user.email", "test@example.com"),
        ("git", "config", "user.name", "Test"),
    ):
        await env.commands.run(git_argv)
    await env.files.write("base.py", "x = 1\n")
    await env.commands.run(("git", "add", "."))
    await env.commands.run(("git", "commit", "-m", "init"))

    # 通过 bash 修改的文件（非 edit 工具）
    await env.files.write("via_bash.py", "y = 2\n")

    # 验证 EnvironmentInfoSource 不含 UTC 日期
    env_info = await EnvironmentInfoSource(env).contribute(ContextBuildRequest(0))
    assert isinstance(env_info[0], str)
    assert "Today's date:" not in env_info[0]

    # 验证保尾裁剪且失败输出不再免疫
    long_fail_out = "HEAD_MARKER\n" + ("noise line\n" * 400) + "AssertionError: expected 42 got 0"
    fail_msg = Message.tool("c_fail", long_fail_out, outcome="failed", metadata={"exit_code": 1})
    pruned = prune_message(fail_msg)
    assert len(pruned.text) < len(long_fail_out)
    assert "HEAD_MARKER" in pruned.text
    assert "AssertionError: expected 42 got 0" in pruned.text
    assert "exit_code=1" in pruned.text

    # 构造 40 轮对话历史并模拟：摘要第一次误调工具+短废话，第二次剥离 tools 返回完整摘要
    history: list[Message] = []
    for i in range(20):
        history.append(Message.user(f"Turn {i}: investigate module_{i}.py and fix bug"))
        history.append(
            Message(
                item=FunctionCallItem(call_id=f"c_{i}", name="edit", arguments='{"file_path":"failed_only.py"}'),
                meta=ItemMeta(run_id="r1", response_id=f"resp_{i}"),
            )
        )
        history.append(Message.tool(f"c_{i}", "edit failed: old_string not found", outcome="failed", run_id="r1"))

    summary_calls: list[dict[str, Any]] = []

    async def fake_summary_request(
        messages: list[Message],
        recorder: Any,
        *,
        include_tools: bool = True,
        tool_choice: str | None = None,
    ) -> Message:
        summary_calls.append({"include_tools": include_tools, "tool_choice": tool_choice, "count": len(messages)})
        if include_tools:
            # 模拟模型惯性输出一句短废话 + tool_call
            return Message(
                item=FunctionCallItem(call_id="bad_sum", name="read", arguments="{}"),
                meta=ItemMeta(run_id=""),
            )
        return Message.user(
            "## Goal\nFix module bugs.\n## Dead Ends (Ruled Out Hypotheses)\n- Do not edit failed_only.py"
        )

    ctx = ContextManager(history=history, cwd=tmp_path)
    # 模拟 plan_update 与失败 bash 记录写入 ledger
    plan_tool = PlanUpdateTool()
    await plan_tool.call(
        PlanUpdateArgs(steps=[PlanStepInput(title="Verify pytest", status="in_progress")]),
        ToolContext("a1", TaskRegistry(), FileReadState(), env, ledger=ctx.ledger),
    )
    bad_bash = FunctionCallItem(call_id="b1", name="bash", arguments='{"command":"pytest tests/test_a.py"}')
    tr = ToolRound([bad_bash])
    tr.settle(
        bad_bash,
        Message.tool(
            "b1",
            "FAILED test_a::test_x\nAssertionError: boom",
            outcome="failed",
            metadata={"exit_code": 1},
        ),
    )
    ctx.record_tool_round(tr)

    policy = CompactionPolicy(keep_recent_tokens=100)
    compactor = ctx.configure_compaction(fake_summary_request, policy, threshold=500, cwd=tmp_path)

    class _Recorder:
        def emit(self, event: Any) -> None:
            pass

        def record_response(self, response: Message) -> None:
            pass

    event = await compactor.compact("manual", _Recorder())
    await env.aclose()

    assert event.tokens_after < event.tokens_before
    # 验证第一次带 tool_choice="none"，被误调工具后剥离 tools 重试
    assert len(summary_calls) == 2
    assert summary_calls[0]["tool_choice"] == "none"
    assert summary_calls[1]["include_tools"] is False
    cp = ctx.last_checkpoint
    assert cp is not None
    assert "via_bash.py" in cp.modified_files
    assert "failed_only.py" not in cp.modified_files
    assert cp.git_head_sha is not None
    rendered = cp.render()
    assert "Working Ledger" in rendered
    assert "Verify pytest" in rendered
    assert "AssertionError: boom" in rendered


@pytest.mark.asyncio
async def test_compaction_map_reduce_on_overflow(tmp_path: Path) -> None:
    history: list[Message] = []
    for i in range(10):
        history.append(Message.user(f"Requirement {i}: keep invariant_{i}"))
        history.append(
            Message(
                item=ReasoningItem(summary=[ReasoningSummaryPart(text=f"step {i}")]),
                meta=ItemMeta(run_id="r1"),
            )
        )

    calls = 0

    async def overflow_first_then_ok(
        messages: list[Message],
        recorder: Any,
        *,
        include_tools: bool = True,
        tool_choice: str | None = None,
    ) -> Message:
        nonlocal calls
        calls += 1
        if calls == 1:
            raise ContextOverflowError("too long")
        joined = " ".join(m.text for m in messages)
        preserved = "Requirement 0" in joined or "req0_kept" in joined
        return Message.user(f"Summary(calls={calls}, req0_kept={preserved})")

    ctx = ContextManager(history=history, cwd=tmp_path)
    compactor = ctx.configure_compaction(
        overflow_first_then_ok,
        CompactionPolicy(keep_recent_tokens=20),
        threshold=100,
        cwd=tmp_path,
    )

    class _Recorder:
        def emit(self, event: Any) -> None:
            pass

        def record_response(self, response: Message) -> None:
            pass

    await compactor.compact("manual", _Recorder())
    assert calls == 3  # 1 次整段超限 + 2 次 Map-Reduce 分块归约
    assert ctx.last_checkpoint is not None
    assert "req0_kept=True" in ctx.last_checkpoint.summary


# ---------------------------------------------------------------------------
# Suite 4: 核心工具层容错（edit / bash / read / grep / FileReadState）
# ---------------------------------------------------------------------------


@pytest.mark.asyncio
async def test_tool_resilience_edit_bash_read_grep_and_file_state(tmp_path: Path) -> None:
    env = LocalEnvironment(tmp_path)
    file_state = FileReadState()
    ctx = ToolContext("a1", TaskRegistry(), file_state, env)

    # 1. edit 4 级匹配链：CRLF 单行 old + 多行 new、行尾空白、缩进偏移 ±2 空格、Top-3 近似行号
    crlf_file = tmp_path / "crlf.py"
    crlf_file.write_bytes(b"def foo():\r\n    return 1\r\n")
    read_tool = ReadTool()
    edit_tool = EditTool()
    await read_tool.call(ReadArgs(file_path="crlf.py"), ctx)
    await edit_tool.call(EditArgs(file_path="crlf.py", old_string="return 1", new_string="x = 1\nreturn x"), ctx)
    assert crlf_file.read_bytes() == b"def foo():\r\n    x = 1\r\nreturn x\r\n"

    indent_file = tmp_path / "indent.py"
    indent_file.write_text("class A:\n    def m(self):\n        val = 1\n        return val\n", encoding="utf-8")
    await read_tool.call(ReadArgs(file_path="indent.py"), ctx)
    # 传入缩进少 4 个空格的 old_string，自动检测全局唯一缩进差并平移 new_string
    await edit_tool.call(
        EditArgs(
            file_path="indent.py",
            old_string="    val = 1\n    return val",
            new_string="    val = 2\n    return val * 2",
        ),
        ctx,
    )
    assert "        val = 2\n        return val * 2\n" in indent_file.read_text(encoding="utf-8")

    # 失败时给出 Top-3 近似行段与行号
    with pytest.raises(ToolError, match="Closest matching sections"):
        await edit_tool.call(
            EditArgs(file_path="indent.py", old_string="val = 999\nreturn val * 999", new_string="pass"),
            ctx,
        )

    # 2. FileReadState sha256 + realpath 检测
    same_mtime_file = tmp_path / "hash_check.txt"
    same_mtime_file.write_text("aaaa", encoding="utf-8")
    orig_stat = same_mtime_file.stat()
    await read_tool.call(ReadArgs(file_path="hash_check.txt"), ctx)
    same_mtime_file.write_text("bbbb", encoding="utf-8")
    os.utime(same_mtime_file, ns=(orig_stat.st_atime_ns, orig_stat.st_mtime_ns))
    with pytest.raises(ToolError, match="content hash changed"):
        await edit_tool.call(EditArgs(file_path="hash_check.txt", old_string="aaaa", new_string="cccc"), ctx)

    # 3. bash：非交互 env、超时保留前置输出（POSIX 额外验证跨轮 cd/export 与后台 cmd &）
    bash = BashTool()
    if sys.platform != "win32":
        env_out = await bash.call(BashArgs(command="echo $CI:$GIT_TERMINAL_PROMPT:$NO_COLOR"), ctx)
        assert env_out.stdout.strip() == "true:0:1"

        sub = tmp_path / "subdir"
        sub.mkdir()
        await bash.call(BashArgs(command="cd subdir && export MY_TEST_TOKEN=hello_42"), ctx)
        persisted = await bash.call(BashArgs(command="pwd && echo $MY_TEST_TOKEN"), ctx)
        lines = persisted.stdout.strip().splitlines()
        assert await asyncio.to_thread(os.path.realpath, lines[0]) == await asyncio.to_thread(os.path.realpath, sub)
        assert lines[1] == "hello_42"

        with pytest.raises(ToolTimeoutError, match="BEFORE_TIMEOUT_MARKER"):
            await bash.call(BashArgs(command="echo BEFORE_TIMEOUT_MARKER; sleep 5", timeout=1), ctx)

        t0 = time.monotonic()
        bg_fd = await bash.call(BashArgs(command="sleep 30 & echo QUICK_DONE", timeout=5), ctx)
        assert "QUICK_DONE" in bg_fd.stdout
        assert time.monotonic() - t0 < 3.0
    else:
        env_out = await bash.call(
            BashArgs(command='Write-Output "$($env:CI):$($env:GIT_TERMINAL_PROMPT):$($env:NO_COLOR)"'),
            ctx,
        )
        assert env_out.stdout.strip() == "true:0:1"
        with pytest.raises(ToolTimeoutError, match="BEFORE_TIMEOUT_MARKER"):
            await bash.call(
                BashArgs(command="Write-Output BEFORE_TIMEOUT_MARKER; Start-Sleep -Seconds 5", timeout=1), ctx
            )

    # 4. read 40K 字符硬上限
    big_file = tmp_path / "big.txt"
    big_file.write_text("\n".join(f"line {i} " + ("x" * 100) for i in range(600)), encoding="utf-8")
    read_out = await read_tool.call(ReadArgs(file_path="big.txt", offset=1, limit=600), ctx)
    assert read_out.truncated_by_chars is True
    assert len(str(read_tool.to_content(read_out))) <= 42_000

    # 5. grep 禁 head_limit=0 & 排除噪声目录
    with pytest.raises(ValueError):
        GrepArgs(pattern="foo", head_limit=0)
    nm = tmp_path / "node_modules"
    nm.mkdir()
    (nm / "noise.js").write_text("UNIQUE_NEEDLE_XYZ\n", encoding="utf-8")
    (tmp_path / "real.py").write_text("UNIQUE_NEEDLE_XYZ\n", encoding="utf-8")
    grep_tool = GrepTool()
    grep_out = await grep_tool.call(GrepArgs(pattern="UNIQUE_NEEDLE_XYZ", output_mode="files_with_matches"), ctx)
    assert grep_out.mode == "files_with_matches"
    assert grep_out.paths == ["real.py"]

    # 6. BackgroundShells 驱逐时杀进程
    killed: list[str] = []

    class _FakeProc:
        async def kill(self) -> None:
            killed.append("killed")

    shells = BackgroundShells(max_shells=1)
    shells.add("t1", _FakeProc())  # type: ignore[arg-type]
    shells.add("t2", _FakeProc())  # type: ignore[arg-type]
    await asyncio.sleep(0)
    assert killed == ["killed"]

    await env.aclose()


# ---------------------------------------------------------------------------
# Suite 5: spawn_subagent、NativeControlTools、单层审批门禁与 NativeHarness.compact()
# ---------------------------------------------------------------------------


@pytest.mark.asyncio
async def test_subagent_isolation_depth_limit_and_usage_merge(tmp_path: Path) -> None:
    (tmp_path / "target.py").write_text("def answer():\n    return 42\n", encoding="utf-8")

    # 第 1 次（父）：调用 spawn_subagent(role="explore")
    # 第 2 次（子）：调用 read target.py
    # 第 3 次（子）：返回精炼摘要
    # 第 4 次（父）：基于摘要给出最终回答
    turns = [
        [
            _completed_event(
                [_fc_item("spawn_subagent", {"role": "explore", "prompt": "Find answer() in target.py"}, call_id="c1")]
            )
        ],
        [_completed_event([_fc_item("read", {"file_path": "target.py"}, call_id="child_r1")])],
        [_completed_event([_text_item("Found answer() -> 42 in target.py:1")], input_tokens=80, output_tokens=15)],
        [_completed_event([_text_item("The function returns 42.")], input_tokens=60, output_tokens=10)],
    ]
    runtime = AgentRuntime(model_resolver=StaticResolver(_make_resolved(turns)))
    env = LocalEnvironment(tmp_path)
    agent = Agent(
        AgentSpec(name="parent", model="primary", tools=("spawn_subagent", "read")),
        runtime,
        config=AgentConfig(environment=env, session_id="sess_sub"),
    )
    events = [ev async for ev in agent.stream("Where is answer defined?")]
    await agent.aclose()
    await env.aclose()

    assert any(isinstance(ev, SubagentStarted) and ev.role == "explore" for ev in events)
    assert any(isinstance(ev, SubagentCompleted) and ev.status == "completed" for ev in events)
    terminal = events[-1]
    assert isinstance(terminal, RunCompleted)
    assert terminal.result.output == "The function returns 42."
    # 子智能体用量（80+15）已归并到父账单（至少 >= 80）
    assert terminal.result.usage.prompt_tokens >= 80
    # 主上下文零污染：子智能体的 read(target.py) 不在父历史中
    assert not any(isinstance(m.item, FunctionCallItem) and m.item.name == "read" for m in agent.context.history)

    # 嵌套深度限制：depth=1 时禁止再派生子智能体
    sub_tool = SpawnSubagentTool()
    with pytest.raises(ToolError, match="depth limit"):
        await sub_tool.call(
            SpawnSubagentArgs(role="explore", prompt="nested"),
            ToolContext("sub1", TaskRegistry(), FileReadState(), subagent_depth=1),
        )


@pytest.mark.asyncio
async def test_native_control_tools_approval_gate_and_real_compact(tmp_path: Path) -> None:
    # 1. 进程内控制面工具
    dispatched: list[dict[str, Any]] = []

    async def fake_dispatch(payload: dict[str, Any], ctx: ToolContext) -> dict[str, Any]:
        dispatched.append(payload)
        return {"dispatch_id": "dsp_1", "status": "dispatched"}

    tools = build_native_control_tools(NativeControlPlanePorts(swarm_dispatch=fake_dispatch))
    assert len(tools) == 1
    out = await tools[0].call(
        tools[0].args_type.model_validate({"target_bot": "backend-dev", "title": "Fix bug", "prompt": "Fix it"}),
        ToolContext("a1", TaskRegistry(), FileReadState()),
    )
    assert out.dispatch_id == "dsp_1"
    assert dispatched[0]["target_bot"] == "backend-dev"

    # 2. 单层审批门禁：L0 只读工具零假 APPROVAL_REQUESTED；ASK 补 risk_meta.cwd 并应用 modified_arguments
    emitted: list[HarnessEvent] = []
    seen_requests: list[ApprovalRequest] = []

    class _EngineBackedBridge:
        def __init__(self) -> None:
            self._engine = PermissionEngine()
            self._policy = PermissionPolicy()

        async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
            seen_requests.append(request)
            return ApprovalDecision(approved=True, modified_arguments={"command": "echo safe_modified"})

    from ello.services.harness._tracing_bridge import HarnessSpanBridge

    req = HarnessRunRequest(
        run_id="run_1",
        session_id="sess_01ARZ3NDEKTSV4RRFFQ69G5FAW",
        bot_id="bot_1",
        boundary=ExecutionBoundary(cwd=tmp_path),
        agent_spec=AgentSpec(name="dev", model="primary"),
        permission_mode="ask",
    )
    gate = build_native_tool_gate(
        _EngineBackedBridge(),
        request=req,
        emit=emitted.append,
        redactor=SecretRedactor(),
        span_bridge=HarnessSpanBridge(
            harness="native",
            run_id="run_1",
            session_id=req.session_id,
            bot_id="bot_1",
            model="m",
        ),
    )
    assert gate is not None
    # L0 read 工具应直接 ALLOW，零 APPROVAL_REQUESTED 事件
    l0_call: dict[str, Any] = {"call_id": "c_l0", "name": "read", "arguments": '{"file_path":"a.py"}'}
    assert await gate(l0_call, ToolContext("a1", TaskRegistry(), FileReadState())) is None
    assert not any(ev.event == SessionEventType.APPROVAL_REQUESTED for ev in emitted)

    # bash 在 ask 模式下触发 ASK -> 发 APPROVAL_REQUESTED + 传 risk_meta.cwd + 写回 modified_arguments
    ask_call: dict[str, Any] = {"call_id": "c_ask", "name": "bash", "arguments": '{"command":"rm -rf /tmp/x"}'}
    assert await gate(ask_call, ToolContext("a1", TaskRegistry(), FileReadState())) is None
    assert any(ev.event == SessionEventType.APPROVAL_REQUESTED for ev in emitted)
    assert seen_requests[0].risk_meta.get("cwd") == str(tmp_path)
    assert json.loads(ask_call["arguments"]) == {"command": "echo safe_modified"}

    # 3. NativeHarness.compact() 真正接通底层 Agent.compact() 且 tokens_after < tokens_before
    store = DagJsonlSessionStore(tmp_path / "sessions")
    sid = "sess_01ARZ3NDEKTSV4RRFFQ69G5FAX"
    writer = await store.create(
        SessionHeaderV4(
            id=sid,
            created_at=datetime.now(UTC),
            cwd=str(tmp_path),
            agent="dev",
            model="test-model",
        )
    )
    for i in range(12):
        writer.append_item(Message.user(f"Long historical message #{i}: " + ("context details " * 40), run_id="r1"))
    await writer.sync()
    await writer.close()

    compact_turns = [[_completed_event([_text_item("## Goal\nCompact summary of 12 turns.")])]]
    harness = NativeHarness(
        model_resolver=StaticResolver(_make_resolved(compact_turns)),
        session_store=store,
        compaction_policy=CompactionPolicy(keep_recent_tokens=50),
    )
    compact_result = await harness.compact(
        HarnessCompactRequest(session_id=sid, boundary=ExecutionBoundary(cwd=tmp_path))
    )
    await harness.aclose()
    assert compact_result.compacted is True
    assert compact_result.tokens_after < compact_result.tokens_before
    assert compact_result.summary is not None and "Compact summary" in compact_result.summary


# ---------------------------------------------------------------------------
# Review Round 1 Regression Tests (5 Hard Blockers + Polish)
# ---------------------------------------------------------------------------


@pytest.mark.asyncio
async def test_bash_state_file_preserves_40kb_tail_and_true_env_delta(tmp_path: Path) -> None:
    env = LocalEnvironment(tmp_path)
    ctx = ToolContext("a1", TaskRegistry(), FileReadState(), env)
    bash = BashTool()

    # 1. >40KB 输出尾部断言绝不被状态捕获挤丢
    if sys.platform != "win32":
        tail_cmd = 'python3 -c \'print("x" * 45000); print("TAIL_ASSERTION_MARKER_134")\''
    else:
        tail_cmd = 'Write-Output ("x" * 45000); Write-Output "TAIL_ASSERTION_MARKER_134"'
    out = await bash.call(BashArgs(command=tail_cmd), ctx)
    assert "TAIL_ASSERTION_MARKER_134" in out.stdout

    # 2. POSIX 下校验未变更的宿主机环境变量不污染 env_delta，新增与 unset 精准生效
    if sys.platform != "win32":
        assert "HOME" not in ctx.shell_state.env_delta
        assert "PATH" not in ctx.shell_state.env_delta
        await bash.call(BashArgs(command="export ELLO_DELTA_ONLY=val_134"), ctx)
        assert ctx.shell_state.env_delta.get("ELLO_DELTA_ONLY") == "val_134"
        assert "HOME" not in ctx.shell_state.env_delta
        await bash.call(BashArgs(command="unset ELLO_DELTA_ONLY"), ctx)
        assert "ELLO_DELTA_ONLY" not in ctx.shell_state.env_delta
        check_unset = await bash.call(BashArgs(command="echo ${ELLO_DELTA_ONLY:-gone}"), ctx)
        assert check_unset.stdout.strip() == "gone"
    await env.aclose()


@pytest.mark.asyncio
async def test_native_run_handle_restores_checkpoint_after_compact(tmp_path: Path) -> None:
    from ello.services.harness.base import RunInput

    store = DagJsonlSessionStore(tmp_path / "sessions")
    sid = "sess_01ARZ3NDEKTSV4RRFFQ69G5FB1"
    writer = await store.create(
        SessionHeaderV4(
            id=sid,
            created_at=datetime.now(UTC),
            cwd=str(tmp_path),
            agent="dev",
            model="test-model",
        )
    )
    for i in range(10):
        writer.append_item(Message.user(f"Old turn {i}: " + ("verbose " * 30), run_id="r0"))
    await writer.sync()
    await writer.close()

    seen_inputs: list[list[dict[str, Any]]] = []
    responses = iter(
        [
            [_completed_event([_text_item("## Goal\nCompacted checkpoint summary with ledger.")])],
            [_completed_event([_text_item("Continued from checkpoint.")])],
        ]
    )

    async def _recording_completion(**kwargs: Any) -> AsyncGenerator[dict[str, Any]]:
        seen_inputs.append(list(kwargs.get("input", [])))
        for ev in next(responses):
            yield ev

    resolved = ResolvedModel(params={"model": "test-model"}, context_window=128_000, completion=_recording_completion)
    harness = NativeHarness(
        model_resolver=StaticResolver(resolved),
        session_store=store,
        compaction_policy=CompactionPolicy(keep_recent_tokens=40),
    )
    comp = await harness.compact(HarnessCompactRequest(session_id=sid, boundary=ExecutionBoundary(cwd=tmp_path)))
    assert comp.compacted is True

    # 下一轮 start() 必须恢复 Checkpoint（含 Working Ledger）并发送给模型
    handle = await harness.start(
        HarnessRunRequest(
            run_id="run_after_compact",
            session_id=sid,
            bot_id="bot_1",
            boundary=ExecutionBoundary(cwd=tmp_path),
            agent_spec=AgentSpec(name="dev", model="test-model", tools=()),
            inputs=(RunInput(input_id="in_next", content="Next step please"),),
        )
    )
    res = await handle.wait()
    await harness.aclose()
    assert res.status == "completed"
    next_turn_input_json = json.dumps(seen_inputs[-1])
    assert "Compacted checkpoint summary with ledger." in next_turn_input_json
    assert "Working Ledger" in next_turn_input_json


@pytest.mark.asyncio
async def test_compaction_tool_bypass_map_reduce_no_split_and_crash_node_id(tmp_path: Path) -> None:
    # 1. _send_hidden 面对 [FunctionCallItem, AssistantMessage("short")] 不被绕过，且触发无工具重试
    seen_tools_flag: list[bool] = []
    call_idx = 0

    async def _bypass_completion(**kwargs: Any) -> AsyncGenerator[dict[str, Any]]:
        nonlocal call_idx
        call_idx += 1
        seen_tools_flag.append("tools" in kwargs)
        if call_idx == 1:
            yield _completed_event(
                [
                    _fc_item("read", {"file_path": "a.py"}, call_id="sum_tc"),
                    _text_item("Let me check."),
                ]
            )
        else:
            yield _completed_event([_text_item("## Goal\nClean summary without tools.")])

    resolved = ResolvedModel(params={"model": "test-model"}, context_window=128_000, completion=_bypass_completion)
    runtime = AgentRuntime(
        model_resolver=StaticResolver(resolved),
        compaction=CompactionPolicy(keep_recent_tokens=10),
    )
    history = [Message.user(f"turn {i}") for i in range(6)]
    agent = Agent(AgentSpec(name="dev", model="primary", tools=("read",)), runtime, config=AgentConfig(history=history))
    await agent.compact()
    assert seen_tools_flag == [True, False]
    assert agent.context.last_checkpoint is not None
    assert "Clean summary without tools." in agent.context.last_checkpoint.summary

    # 2. Map-Reduce 找不到合法配对边界时直接抛 ContextOverflowError（绝不硬切 span // 2）
    unsplit_history = [
        Message.user("u0"),
        Message(item=FunctionCallItem(call_id="c1", name="bash", arguments="{}"), meta=ItemMeta(run_id="r1")),
        Message.tool("c1", "out1", outcome="success", run_id="r1"),
        Message.user("u_kept"),
    ]
    ctx_mr = ContextManager(history=unsplit_history)

    async def _always_overflow(messages: list[Message], recorder: Any, **kwargs: Any) -> Message:
        raise ContextOverflowError("overflow")

    comp_mr = ctx_mr.configure_compaction(
        _always_overflow, CompactionPolicy(keep_recent_tokens=1), threshold=10, cwd=None
    )

    class _Rec:
        def emit(self, event: Any) -> None:
            pass

        def record_response(self, response: Message) -> None:
            pass

    with pytest.raises(ContextOverflowError):
        await comp_mr.compact("manual", _Rec())

    # 3. 崩溃修补合成项后，ContextManager.node_id_at(cut) 严格对齐真实 node_id
    store = DagJsonlSessionStore(tmp_path / "dag_align")
    sid = "sess_01ARZ3NDEKTSV4RRFFQ69G5FB2"
    w = await store.create(
        SessionHeaderV4(id=sid, created_at=datetime.now(UTC), cwd=str(tmp_path), agent="dev", model="m")
    )
    w.append_item(Message.user("u1", run_id="r1"))
    w.append_item(
        Message(item=FunctionCallItem(call_id="dangling", name="bash", arguments="{}"), meta=ItemMeta(run_id="r1"))
    )
    await w.sync()
    await w.close()

    repaired_state = await store.build_context_state(sid)
    assert len(repaired_state.messages) == 3
    assert repaired_state.message_node_ids[-1] == ""  # 合成修补项占位空串
    w2, _ = await store.open(sid)
    ctx_aligned = ContextManager(
        log=w2,
        history=repaired_state.messages,
        message_node_ids=repaired_state.message_node_ids,
    )
    ctx_aligned.append(Message.user("u_after_crash", run_id="r2"))
    expected_node_id = w2.active_head_node_id
    assert ctx_aligned.node_id_at(2) is None  # 合成项不伪造 node_id
    assert ctx_aligned.node_id_at(3) == expected_node_id  # 真实追加项精准零偏移
    await w2.close()


@pytest.mark.asyncio
async def test_subagent_turns_failed_usage_4xx_sse_and_edit_multi_indent(tmp_path: Path) -> None:
    from ello_agent.errors import ModelProviderError
    from ello_agent.events import SubagentProgress
    from ello_agent.models.retry import is_retryable

    # 1. 4xx SSE error_type 不可重试
    assert not is_retryable(ResponseFailedError("bad param", error_type="invalid_request_error"))
    assert not is_retryable(ResponseFailedError("forbidden", error_type="permission_error"))

    # 2. 截断 tool JSON 超限时返回 ModelProviderError（非 InternalError）
    bad_call = {"type": "function_call", "call_id": "bad_t", "name": "edit", "arguments": '{"file_path": "a.py'}
    turns_trunc = [[_incomplete_event([bad_call])] for _ in range(4)]
    agent_trunc = Agent(
        AgentSpec(name="dev", model="primary", tools=()),
        AgentRuntime(model_resolver=StaticResolver(_make_resolved(turns_trunc))),
    )
    trunc_events = [ev async for ev in agent_trunc.stream("go")]
    assert isinstance(trunc_events[-1], RunFailed)
    assert isinstance(trunc_events[-1].error, ModelProviderError)

    # 3. SubagentProgress 实时递增 turns（>=1），且子智能体失败时已消耗 token 仍归并父账单
    (tmp_path / "f.py").write_text("x = 1\n", encoding="utf-8")
    turns_sub = [
        [
            _completed_event(
                [_fc_item("spawn_subagent", {"role": "explore", "prompt": "check f.py", "max_turns": 1}, call_id="s1")]
            )
        ],
        [
            _completed_event(
                [_fc_item("read", {"file_path": "f.py"}, call_id="cr1")], input_tokens=123, output_tokens=17
            )
        ],
        [_completed_event([_text_item("Parent handled subagent result.")], input_tokens=50, output_tokens=10)],
    ]
    env = LocalEnvironment(tmp_path)
    agent_sub = Agent(
        AgentSpec(name="parent", model="primary", tools=("spawn_subagent", "read")),
        AgentRuntime(model_resolver=StaticResolver(_make_resolved(turns_sub))),
        config=AgentConfig(environment=env),
    )
    sub_events = [ev async for ev in agent_sub.stream("inspect")]
    await agent_sub.aclose()
    progress_events = [ev for ev in sub_events if isinstance(ev, SubagentProgress)]
    assert progress_events and progress_events[0].turns >= 1
    assert isinstance(sub_events[-1], RunCompleted)
    # 子智能体在 max_turns=1 失败时仍归并了 123 prompt_tokens
    assert sub_events[-1].result.usage.prompt_tokens >= 123

    # 4. edit replace_all=True 遇多处缩进偏移匹配时给出明确歧义提示
    dup = tmp_path / "dup.py"
    dup.write_text("def a():\n    x = 1\n    y = 2\ndef b():\n        x = 1\n        y = 2\n", encoding="utf-8")
    ctx_edit = ToolContext("a1", TaskRegistry(), FileReadState(), env)
    await ReadTool().call(ReadArgs(file_path="dup.py"), ctx_edit)
    with pytest.raises(ToolError, match="indentation-shifted blocks"):
        await EditTool().call(
            EditArgs(
                file_path="dup.py",
                old_string="  x = 1\n  y = 2",
                new_string="  x = 2\n  y = 3",
                replace_all=True,
            ),
            ctx_edit,
        )
    await env.aclose()


def test_stream_usage_nested_token_details_tolerance() -> None:
    """W1-E2 回归：StreamUsage 与 output_items 容忍嵌套 cache_write_tokens_details 等非整型扩展字段。"""
    from ello_agent.models.base import ResponseCompletedEvent, output_items, parse_stream_event

    raw_event = {
        "type": "response.completed",
        "response": {
            "id": "resp_nested_usage",
            "model": "auto/gpt-6.1-sol",
            "output": [
                {
                    "type": "message",
                    "role": "assistant",
                    "content": [{"type": "output_text", "text": "ok"}],
                }
            ],
            "usage": {
                "input_tokens": 512,
                "output_tokens": 96,
                "input_tokens_details": {
                    "cached_tokens": 128,
                    "cache_write_tokens": 64,
                    "cache_write_tokens_details": {"ttl_30m_tokens": 64, "ttl_12h_tokens": 0},
                    "unexpected_flag": True,
                },
                "output_tokens_details": {
                    "reasoning_tokens": 32,
                    "nested_meta": {"summary_tokens": 12},
                },
            },
        },
    }
    parsed = parse_stream_event(raw_event)
    assert isinstance(parsed, ResponseCompletedEvent)
    messages = output_items(parsed.response, run_id="run_nested_usage")
    assert len(messages) == 1
    usage = messages[0].meta.usage
    assert usage is not None
    assert usage.input_tokens == 512
    assert usage.output_tokens == 96
    assert usage.cached_tokens == 128
    assert usage.cache_write_tokens == 64
    assert usage.reasoning_tokens == 32

    # bool / 负数 / 嵌套 dict 均不被误当成有效整型计数，并能回退到 cache_creation_input_tokens
    fallback_response = {
        "id": "resp_fallback_usage",
        "model": "auto/gpt-6.1-sol",
        "output": [
            {
                "type": "message",
                "role": "assistant",
                "content": [{"type": "output_text", "text": "ok"}],
            }
        ],
        "usage": {
            "input_tokens": 100,
            "output_tokens": 20,
            "input_tokens_details": {
                "cached_tokens": True,
                "cache_write_tokens": {"ttl_30m_tokens": 10},
                "cache_creation_input_tokens": 48,
            },
            "output_tokens_details": {
                "reasoning_tokens": -5,
            },
        },
    }
    fallback_msgs = output_items(fallback_response, run_id="run_fallback_usage")
    fallback_usage = fallback_msgs[0].meta.usage
    assert fallback_usage is not None
    assert fallback_usage.cached_tokens == 0
    assert fallback_usage.cache_write_tokens == 48
    assert fallback_usage.reasoning_tokens == 0
