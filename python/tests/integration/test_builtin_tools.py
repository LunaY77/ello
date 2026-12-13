"""内置工具经 Agent 公共 API 的闭环：模型 read → edit → bash，文件真实被修改。"""

import json
import sys
from collections.abc import AsyncIterator
from pathlib import Path

from ello_agent.environment import LocalEnvironment
from ello_agent.events import RunCompleted, ToolFinished
from ello_agent.messages import JsonObject
from ello_agent.models import ScriptInfo
from tests.support import make_agent, tool_call


def _build_calc_command() -> str:
    if sys.platform == "win32":
        return f"& '{sys.executable}' -c 'import calc; print(calc.add(2, 3))'"
    import shlex

    return f'{shlex.quote(sys.executable)} -c "import calc; print(calc.add(2, 3))"'


STEPS = [
    ("read", '{"file_path": "calc.py"}'),
    ("edit", '{"file_path": "calc.py", "old_string": "a - b", "new_string": "a + b"}'),
    ("bash", json.dumps({"command": _build_calc_command()})),
]


async def test_read_edit_bash_round_trip(tmp_path: Path) -> None:
    (tmp_path / "calc.py").write_text("def add(a, b):\n    return a - b\n")
    seen: list[str] = []

    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
        assert {tool["name"] for tool in info.tools} == {"read", "edit", "bash"}
        last = messages[-1]
        if last.get("type") == "function_call_output":
            seen.append(last["output"])
        step = len(seen)
        if step < len(STEPS):
            yield tool_call(*STEPS[step], call_id=f"call-{step}")
        else:
            yield f"done: {seen[-1]}"

    agent = make_agent(model, environment=LocalEnvironment(tmp_path), tools=("read", "edit", "bash"))
    events = [event async for event in agent.stream("fix add")]

    assert (tmp_path / "calc.py").read_text() == "def add(a, b):\n    return a + b\n"
    finished = [event.result for event in events if isinstance(event, ToolFinished)]
    assert [result.outcome for result in finished] == ["success"] * 3
    assert seen[0].startswith("     1\tdef add(a, b):")
    assert seen[1].startswith("Edited calc.py: replaced 1 occurrence.")
    terminal = events[-1]
    assert isinstance(terminal, RunCompleted) and terminal.result.output == "done: 5"
