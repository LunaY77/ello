"""从 Python 协议模型生成 JSON Schema 和 Python 方向的合同样例。

uv run python tools/codegen.py          # 写入 api/schema/v1 与 api/fixtures/v1
uv run python tools/codegen.py --check  # 生成物与模型不一致时失败
"""

import argparse
import json
import sys
from pathlib import Path
from tempfile import TemporaryDirectory

from pydantic import BaseModel
from pydantic_ai.messages import PartDeltaEvent, TextPartDelta

from ello_server.agent.events import AgentResult, ModelStream, RunCompleted, RunFailed, RunStarted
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
