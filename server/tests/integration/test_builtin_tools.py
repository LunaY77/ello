"""内置工具经 Agent 公共 API 的闭环：模型 read → edit → bash，文件真实被修改。"""

from collections.abc import AsyncIterator
from pathlib import Path

from pydantic_ai.messages import ModelMessage, ModelRequest, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCalls

from ello_server.agent.events import RunCompleted, ToolFinished
from ello_server.environment import LocalEnvironment
from tests.support import make_agent, tool_call

STEPS = [
    ("read", '{"file_path": "calc.py"}'),
    ("edit", '{"file_path": "calc.py", "old_string": "a - b", "new_string": "a + b"}'),
    ("bash", '{"command": "python3 -c \\"import calc; print(calc.add(2, 3))\\""}'),
]


async def test_read_edit_bash_round_trip(tmp_path: Path) -> None:
    (tmp_path / "calc.py").write_text("def add(a, b):\n    return a - b\n")
    seen: list[str] = []

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
        assert {tool.name for tool in info.function_tools} == {"read", "edit", "bash"}
        last = messages[-1]
        if isinstance(last, ModelRequest):
            seen.extend(str(part.content) for part in last.parts if isinstance(part, ToolReturnPart))
        step = len(seen)
        if step < len(STEPS):
            yield tool_call(*STEPS[step], call_id=f"call-{step}")
        else:
            yield f"done: {seen[-1]}"

    agent = make_agent(model, environment=LocalEnvironment(tmp_path), tools=("read", "edit", "bash"))
    events = [event async for event in agent.stream("fix add")]

    assert (tmp_path / "calc.py").read_text() == "def add(a, b):\n    return a + b\n"
    finished = [event.part for event in events if isinstance(event, ToolFinished)]
    assert [part.outcome for part in finished if isinstance(part, ToolReturnPart)] == ["success"] * 3
    assert seen[0].startswith("     1\tdef add(a, b):")
    assert seen[1].startswith("Edited calc.py: replaced 1 occurrence.")
    terminal = events[-1]
    assert isinstance(terminal, RunCompleted) and terminal.result.output == "done: 5"
