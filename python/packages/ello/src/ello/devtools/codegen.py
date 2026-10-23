"""从协议的方法表与通知表生成 JSON Schema，并录制 Python 方向的 fixtures。

uv run codegen          # 写入 api/schema/v1 与 api/fixtures/v1
uv run codegen --check  # 生成物与模型或 Engine 行为不一致时失败
"""

import argparse
import json
import shutil
import sys
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Any

from pydantic import TypeAdapter
from pydantic.json_schema import GenerateJsonSchema, JsonSchemaMode
from pydantic_core import core_schema

from ello.protocol import (
    HANDSHAKE,
    METHODS,
    NOTIFICATIONS,
    ErrorResponse,
    Notification,
    PrintResult,
    Request,
    Response,
    StreamHeader,
)
from ello_agent.skills import SkillLevel
from ello_agent.tasks import TaskStatus
from ello_agent.tools import BUILTIN_TOOLS
from ello_agent.tools.builtin import (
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
    UserInputResult,
    WriteOutput,
)

from .fixtures import record_sync

# 仓库根目录：python/packages/ello/src/ello/devtools/codegen.py 向上六级；只在源码检出中使用。
ROOT = Path(__file__).resolve().parents[6]
TYPESCRIPT_FIXTURES = "typescript"
"""api/fixtures/v1 下由 client codegen 写出的子目录，不参与 Python 侧的比较。"""


class RequiredDefaultsSchema(GenerateJsonSchema):
    """serialization 模式下模型字段全部必填：协议 JSON 总是完整序列化，判别字段在 TS 中因此可以收窄。

    TypedDict 字段（LiteLLM 的 Chat 消息）不在此列：它们按 dict 原样序列化，可选键确实可能缺省。
    """

    def field_is_required(
        self,
        field: core_schema.ModelField | core_schema.DataclassField | core_schema.TypedDictField,
        total: bool,
    ) -> bool:
        if self.mode == "serialization" and field["type"] != "typed-dict-field":
            return True
        return super().field_is_required(field, total)


def protocol_schema() -> dict[str, object]:
    """全部方法（params 为 validation、result 为 serialization）、通知、envelope 与 `ello -p` 的输出行。

    它们共享一份 `$defs`。
    """
    inputs: list[tuple[tuple[str, str], JsonSchemaMode, TypeAdapter[Any]]] = []
    methods = {"handshake": (TypeAdapter(HANDSHAKE[0]), TypeAdapter(HANDSHAKE[1]))}
    methods.update({name: (TypeAdapter(method.params), method.result) for name, method in METHODS.items()})
    for name, (params, result) in methods.items():
        inputs.append(((name, "params"), "validation", params))
        inputs.append(((name, "result"), "serialization", result))
    for name, adapter in NOTIFICATIONS.items():
        inputs.append(((name, "notification"), "serialization", adapter))
    envelope = {"request": Request, "response": Response, "error_response": ErrorResponse, "notification": Notification}
    for name, model in envelope.items():
        inputs.append(((name, "envelope"), "serialization", TypeAdapter(model)))
    stream_json = {"header": StreamHeader, "print_result": PrintResult}
    for name, model in stream_json.items():
        inputs.append(((name, "stream_json"), "serialization", TypeAdapter(model)))
    schemas, definitions = TypeAdapter.json_schemas(inputs, schema_generator=RequiredDefaultsSchema)

    def obj(properties: dict[str, object]) -> dict[str, object]:
        return {"type": "object", "properties": properties, "required": list(properties), "additionalProperties": False}

    return {
        "title": "ElloProtocol",
        **obj(
            {
                "methods": obj(
                    {
                        name: obj(
                            {
                                "params": schemas[(name, "params"), "validation"],
                                "result": schemas[(name, "result"), "serialization"],
                            }
                        )
                        for name in sorted(methods)
                    }
                ),
                "notifications": obj(
                    {name: schemas[(name, "notification"), "serialization"] for name in sorted(NOTIFICATIONS)}
                ),
                "envelope": obj({name: schemas[(name, "envelope"), "serialization"] for name in envelope}),
                "stream_json": obj({name: schemas[(name, "stream_json"), "serialization"] for name in stream_json}),
            }
        ),
        **definitions,
    }


def generate(root: Path) -> None:
    """把 schema 与 Python 方向的 fixtures 写入 root 下的 api 目录；TypeScript 方向的 fixtures 保持不变。"""
    _write(root / "api/schema/v1/protocol.schema.json", protocol_schema())
    _write(root / "api/schema/v1/tools.schema.json", tools_schema())
    fixtures = root / "api/fixtures/v1"
    for path in fixtures.glob("*"):
        if path.name != TYPESCRIPT_FIXTURES:
            shutil.rmtree(path) if path.is_dir() else path.unlink()
    for name, value in record_sync().items():
        if name.endswith(".jsonl"):
            target = fixtures / name
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text("".join(json.dumps(line, ensure_ascii=False, sort_keys=True) + "\n" for line in value))
        else:
            _write(fixtures / name, value)
    _write(fixtures / "tools.json", tools_sample())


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
        "request_user_input": (
            {"questions": [{"header": "Database", "question": "Which one?", "options": [{"label": "PostgreSQL"}]}]},
            UserInputResult(answers=[["PostgreSQL"]]),
        ),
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
    """在临时目录重新生成并与 root 比较，返回漂移的文件；TypeScript 方向的 fixtures 不参与比较。"""
    with TemporaryDirectory(prefix="ello-schema-") as temporary:
        staged = Path(temporary)
        generate(staged)
        drift: list[str] = []
        for category in ("schema", "fixtures"):
            expected, actual = staged / "api" / category / "v1", root / "api" / category / "v1"
            names = {_relative(p, expected) for p in expected.rglob("*") if p.is_file()}
            names |= {_relative(p, actual) for p in actual.rglob("*") if p.is_file()}
            for name in sorted(n for n in names if not n.startswith(f"{TYPESCRIPT_FIXTURES}/")):
                if not (expected / name).exists() or not (actual / name).exists():
                    drift.append(f"api/{category}/v1/{name}")
                elif (expected / name).read_bytes() != (actual / name).read_bytes():
                    drift.append(f"api/{category}/v1/{name}")
        return drift


def _relative(path: Path, base: Path) -> str:
    return path.relative_to(base).as_posix()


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
