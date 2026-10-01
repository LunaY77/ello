"""`ello-server exec`：参数解析、渲染、退出码，以及 Ctrl-C 取消后会话可恢复。"""

import asyncio
import io
import json
import os
import signal
from collections.abc import AsyncIterator
from pathlib import Path

import pytest
from pydantic_ai.messages import ModelMessage, RetryPromptPart, ToolReturnPart, UserPromptPart
from pydantic_ai.models.function import (
    AgentInfo,
    DeltaThinkingCalls,
    DeltaThinkingPart,
    DeltaToolCall,
    DeltaToolCalls,
    FunctionModel,
)

from ello_server.agent import AgentRuntime, BuiltinCatalog
from ello_server.agent.events import ToolFinished
from ello_server.agent.tools import ToolDisplay
from ello_server.cli import ExecArgs, parse_args, run_exec
from ello_server.cli.render import result_label, tool_label
from ello_server.environment import LocalEnvironment
from ello_server.models import StaticResolver
from ello_server.session import JsonlSessionStore, SessionDeps, fixed_runtime

type Chunk = str | DeltaToolCalls | DeltaThinkingCalls


def args(prompt: str, **overrides: object) -> ExecArgs:
    """缺省参数加覆盖项。"""
    fields: dict[str, object] = {"cwd": None, "resume": None, "agent": None, "model": None, "json": False}
    return ExecArgs(prompt, **(fields | overrides))  # type: ignore[arg-type]


def runtime(tmp_path: Path, model: object) -> SessionDeps:
    """以 FunctionModel 为模型、tmp_path/sessions 为会话存储的依赖。"""
    agent_runtime = AgentRuntime(model_resolver=StaticResolver(FunctionModel(stream_function=model)))  # type: ignore[arg-type]
    return SessionDeps(
        store=JsonlSessionStore(tmp_path / "sessions"),
        environment=LocalEnvironment,
        definitions=BuiltinCatalog(),
        runtime=fixed_runtime(agent_runtime),
    )


async def execute(exec_args: ExecArgs, deps: SessionDeps) -> tuple[int, str, str]:
    """运行 exec，返回退出码、stdout 和 stderr。"""
    out, err = io.StringIO(), io.StringIO()
    code = await run_exec(exec_args, deps, default_agent="ello", stdout=out, stderr=err)
    return code, out.getvalue(), err.getvalue()


# 参数


def test_parse_args() -> None:
    parsed = parse_args(["fix it", "--cwd", "/repo", "--agent", "a.md", "--model", "auxiliary", "--json"])
    assert parsed == ExecArgs("fix it", Path("/repo"), None, Path("a.md"), "auxiliary", True)
    assert parse_args(["x", "--resume", "abc"]).resume == "abc"


@pytest.mark.parametrize("argv", [[], ["x", "--resume", "abc", "--cwd", "/repo"], ["x", "--unknown"]])
def test_invalid_arguments_exit_2(argv: list[str], capsys: pytest.CaptureFixture[str]) -> None:
    with pytest.raises(SystemExit) as info:
        parse_args(argv)
    assert info.value.code == 2


# 渲染


def test_tool_labels_and_result_labels() -> None:
    assert tool_label(ToolDisplay(title="Read", summary="src/app.py · lines 3-12")) == "Read src/app.py · lines 3-12"
    assert tool_label(ToolDisplay(title="echo")) == "echo"
    assert len(tool_label(ToolDisplay(title="Grep", summary="a" * 300))) == 100
    ok = ToolReturnPart("bash", "boom\n[exit code: 1]", "c")
    assert result_label(ToolFinished(part=ok, summary="exit code 1")) == "exit code 1"
    assert result_label(ToolFinished(part=ToolReturnPart("echo", "x", "c"))) == "done"
    failed = ToolReturnPart("edit", {"code": "B2101", "message": "old_string not found"}, "c", outcome="failed")
    assert result_label(ToolFinished(part=failed)) == "failed: old_string not found"
    retry = RetryPromptPart("bad", tool_name="read", tool_call_id="c")
    assert result_label(ToolFinished(part=retry)).startswith("invalid call")


async def test_human_output_streams_answer_to_stdout_and_progress_to_stderr(tmp_path: Path) -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        if len(messages) == 2:
            yield {0: DeltaThinkingPart(content="hmm")}
            yield {1: DeltaToolCall(name="bash", json_args='{"command": "echo hi"}', tool_call_id="c1")}
        else:
            yield "all "
            yield "done"

    work = tmp_path / "work"
    work.mkdir()
    code, out, err = await execute(args("go", cwd=work), runtime(tmp_path, model))
    assert (code, out) == (0, "all done\n")
    lines = err.splitlines()
    assert lines[:3] == ["[thinking]", "● Bash echo hi", "  ⎿ exit code 0"]
    assert lines[-1].startswith("session ") and " · 2 turns · " in lines[-1]


async def test_json_output_is_one_protocol_message_per_line(tmp_path: Path) -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        yield "ok"

    work = tmp_path / "work"
    work.mkdir()
    code, out, err = await execute(args("go", cwd=work, json=True), runtime(tmp_path, model))
    kinds = [json.loads(line)["kind"] for line in out.splitlines()]
    assert code == 0 and kinds[0] == "agent.run.start" and kinds[-1] == "agent.run.result"
    assert set(kinds[1:-1]) == {"agent.event"}
    assert err.startswith("session ")


# 退出码


async def test_run_failure_exits_1(tmp_path: Path) -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        raise RuntimeError("bug")
        yield ""

    work = tmp_path / "work"
    work.mkdir()
    code, _, err = await execute(args("go", cwd=work), runtime(tmp_path, model))
    assert code == 1 and "error A0001: Internal server error" in err


async def test_setup_errors_exit_2(tmp_path: Path) -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        yield "ok"

    deps = runtime(tmp_path, model)
    for exec_args in (
        args("x", cwd=tmp_path / "missing"),
        args("x", resume="0123abcd"),
        args("x", agent=tmp_path / "missing.md"),
    ):
        code, _, err = await execute(exec_args, deps)
        assert code == 2 and err.startswith("error: ")


async def test_locked_session_exits_2_with_the_error_code(tmp_path: Path) -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        yield "ok"

    work = tmp_path / "work"
    work.mkdir()
    deps = runtime(tmp_path, model)
    code, _, err = await execute(args("first", cwd=work), deps)
    session_id = err.splitlines()[-1].split()[1]
    writer, _ = await deps.store.open(session_id)
    try:
        code, _, err = await execute(args("again", resume=session_id), deps)
    finally:
        await writer.close()
    assert code == 2 and err == "error: Session is in use by another writer (SESSION_LOCKED, B2009)\n"


async def test_yaml_syntax_error_in_agent_file_exits_2(tmp_path: Path) -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        yield "ok"

    bad = tmp_path / "bad.md"
    bad.write_text("---\nname: a\ntools: [read\n---\nbody")
    work = tmp_path / "work"
    work.mkdir()
    code, _, err = await execute(args("x", cwd=work, agent=bad), runtime(tmp_path, model))
    assert code == 2 and err.startswith(f"error: {bad}: invalid YAML frontmatter: ")
    assert "Traceback" not in err


async def test_ctrl_c_cancels_and_the_session_can_be_resumed(tmp_path: Path) -> None:
    started = asyncio.Event()

    async def slow(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        started.set()
        await asyncio.sleep(30)
        yield "never"

    work = tmp_path / "work"
    work.mkdir()
    task = asyncio.create_task(execute(args("long task", cwd=work), runtime(tmp_path, slow)))
    await started.wait()
    os.kill(os.getpid(), signal.SIGINT)
    code, _, err = await task
    assert code == 130 and "[cancelled]" in err
    session_id = err.splitlines()[-1].removeprefix("session ")

    seen: list[str] = []

    async def fast(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        seen.extend(str(p.content) for m in messages for p in m.parts if isinstance(p, UserPromptPart))
        yield "resumed"

    code, out, _ = await execute(args("continue", resume=session_id), runtime(tmp_path, fast))
    assert (code, out) == (0, "resumed\n")
    assert seen == ["long task", "continue"]
    records = await JsonlSessionStore(tmp_path / "sessions").read(session_id)
    assert [record.data.status for record in records if record.kind == "run.ended"] == ["cancelled", "completed"]  # type: ignore[union-attr]
