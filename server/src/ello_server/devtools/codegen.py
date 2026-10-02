"""从 Python 协议模型生成 JSON Schema 和 Python 方向的合同样例。

uv run python tools/codegen.py          # 写入 api/schema/v1 与 api/fixtures/v1
uv run python tools/codegen.py --check  # 生成物与模型不一致时失败
"""

import argparse
import json
import sys
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Any

from pydantic import BaseModel, TypeAdapter
from pydantic.json_schema import JsonSchemaMode
from pydantic_ai.messages import PartDeltaEvent, TextPartDelta

from ello_server.agent.events import AgentResult, ModelStream, RunCompleted, RunFailed, RunStarted
from ello_server.agent.skills import SkillLevel
from ello_server.agent.tasks import TaskStatus
from ello_server.agent.tools import BUILTIN_TOOLS
from ello_server.agent.tools.builtin import (
    BashOutput,
    DiffHunk,
    EditOutput,
    GlobOutput,
    GrepContentOutput,
    GrepLine,
    ReadOutput,
    ShellOutput,
    SkillOutput,
    TaskState,
    TaskWaitOutput,
    WriteOutput,
)
from ello_server.errors import ModelProviderError
from ello_server.protocol import AgentEventMessage, Handshake, RunError, RunResult, RunStart, run_message

# 仓库根目录：server/src/ello_server/devtools/codegen.py 向上四级；只在源码检出中使用。
ROOT = Path(__file__).resolve().parents[4]
MODELS: dict[str, type[BaseModel]] = {
    "handshake": Handshake,
    "agent.run.start": RunStart,
    "agent.event": AgentEventMessage,
    "agent.run.result": RunResult,
    "agent.run.error": RunError,
}


def samples() -> dict[str, BaseModel]:
    """每种传输消息的一个 Python 样例，经由 run_message 从真实运行事件生成。"""
    delta = ModelStream(event=PartDeltaEvent(index=0, delta=TextPartDelta("hello")), run_id="run-test", sequence=2)
    return {
        "handshake": Handshake(
            server_version="0.1.0", daemon_id="daemon-test", capabilities=["agent.run"], ello_home="/tmp/ello-test"
        ),
        "agent.run.start": run_message(RunStarted(run_id="run-test", sequence=1), "assistant"),
        "agent.event": run_message(delta, "assistant"),
        "agent.run.result": run_message(
            RunCompleted(result=AgentResult("run-test", "hello", 1), run_id="run-test", sequence=4), "assistant"
        ),
        "agent.run.error": run_message(
            RunFailed(error=ModelProviderError(), run_id="run-test", sequence=4), "assistant"
        ),
    }


def generate(root: Path) -> None:
    """把 schema 与样例写入 root 下的 api 目录。"""
    for name, model in MODELS.items():
        _write(root / "api/schema/v1" / f"{name}.schema.json", model.model_json_schema(mode="serialization"))
    for name, sample in samples().items():
        _write(root / "api/fixtures/v1" / f"{name}.json", sample.model_dump(mode="json"))
    _write(root / "api/schema/v1/tools.schema.json", tools_schema())
    _write(root / "api/fixtures/v1/tools.json", tools_sample())


def tools_schema() -> dict[str, object]:
    """内置工具目录：每个工具的参数和输出 schema，共享一份 `$defs`；Client 按工具名收窄。"""
    inputs: list[tuple[tuple[str, str], JsonSchemaMode, TypeAdapter[Any]]] = []
    for tool in BUILTIN_TOOLS:
        inputs.append(((tool.name, "input"), "validation", TypeAdapter(tool.args_type)))
        inputs.append(((tool.name, "output"), "serialization", tool.output_adapter))
    schemas, definitions = TypeAdapter.json_schemas(inputs)
    tools = {
        tool.name: {
            "type": "object",
            "properties": {
                "input": schemas[(tool.name, "input"), "validation"],
                "output": schemas[(tool.name, "output"), "serialization"],
            },
            "required": ["input", "output"],
            "additionalProperties": False,
        }
        for tool in BUILTIN_TOOLS
    }
    return {
        "title": "BuiltinTools",
        "description": "内置工具的参数（ToolCallPart.args）与输出（ToolReturnPart.metadata），按工具名索引。",
        "type": "object",
        "properties": tools,
        "required": list(tools),
        "additionalProperties": False,
        **definitions,
    }


def tools_sample() -> dict[str, object]:
    """每个内置工具的一组参数与输出，由真实的参数和输出模型序列化得到。"""
    patch = [
        DiffHunk(old_start=2, old_lines=1, new_start=2, new_lines=1, lines=["-    return a - b", "+    return a + b"])
    ]
    examples: dict[str, tuple[dict[str, object], object]] = {
        "read": (
            {"file_path": "calc.py"},
            ReadOutput(path="calc.py", start_line=1, num_lines=2, total_lines=2, size=36),
        ),
        "write": (
            {"file_path": "calc.py", "content": "x = 1\n"},
            WriteOutput(path="calc.py", created=False, num_lines=1, patch=patch),
        ),
        "edit": (
            {"file_path": "calc.py", "old_string": "a - b", "new_string": "a + b"},
            EditOutput(path="calc.py", replacements=1, patch=patch),
        ),
        "glob": ({"pattern": "*.py"}, GlobOutput(paths=["calc.py"], total=1)),
        "grep": (
            {"pattern": "return", "output_mode": "content", "-C": 1},
            GrepContentOutput(
                lines=[GrepLine(path="calc.py", line=2, text="    return a + b", is_match=True)], total=1, offset=0
            ),
        ),
        "bash": ({"command": "pytest -q"}, BashOutput(stdout="1 passed\n", stderr="", exit_code=0)),
        "skill": (
            {"skill": "commit-message"},
            SkillOutput(level=SkillLevel.PROJECT, directory=".ello/skills/commit-message", body="Use [fixture]."),
        ),
        "bash_output": ({"task_id": "t1", "timeout": 5}, ShellOutput(task_id="t1", output="ready\n", exit_code=None)),
        "task_status": ({"task_id": "t1"}, TaskState(task_id="t1", status=TaskStatus.RUNNING)),
        "task_wait": ({"task_id": "t1"}, TaskWaitOutput(task_id="t1", status=TaskStatus.COMPLETED, content="done")),
        "task_cancel": ({"task_id": "t1"}, TaskState(task_id="t1", status=TaskStatus.CANCEL_REQUESTED)),
    }
    tools = {tool.name: tool for tool in BUILTIN_TOOLS}
    return {
        name: {
            "input": tools[name]
            .args_type.model_validate(args)
            .model_dump(mode="json", by_alias=True, exclude_defaults=True),
            "output": tools[name].metadata(output),
        }
        for name, (args, output) in examples.items()
    }


def check(root: Path) -> list[str]:
    """在临时目录重新生成并与 root 比较，返回漂移的文件；TypeScript 生成的样例不参与比较。"""
    with TemporaryDirectory(prefix="ello-schema-") as temporary:
        staged = Path(temporary)
        generate(staged)
        drift: list[str] = []
        for category in ("schema", "fixtures"):
            expected, actual = staged / "api" / category / "v1", root / "api" / category / "v1"
            names = {p.name for p in expected.glob("*.json")} | {
                p.name for p in actual.glob("*.json") if not p.name.endswith(".typescript.json")
            }
            for name in sorted(names):
                if not (expected / name).exists() or not (actual / name).exists():
                    drift.append(f"api/{category}/v1/{name}")
                elif (expected / name).read_bytes() != (actual / name).read_bytes():
                    drift.append(f"api/{category}/v1/{name}")
        return drift


def _write(path: Path, data: object) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data, ensure_ascii=False, sort_keys=True, indent=2) + "\n", encoding="utf-8")


def main() -> None:
    """命令行入口。"""
    parser = argparse.ArgumentParser()
    parser.add_argument("--check", action="store_true")
    if not parser.parse_args().check:
        generate(ROOT)
    elif drift := check(ROOT):
        sys.exit("Generated protocol files are out of date; run `make schema`:\n  " + "\n  ".join(drift))


if __name__ == "__main__":
    main()
