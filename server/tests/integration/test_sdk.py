"""SDK 嵌入：只 import 公共入口组装一个会话并跑完一轮，不经过装配根，不读取或写入用户目录。"""

import json
import subprocess
import sys
from collections.abc import AsyncIterator
from pathlib import Path

import pytest
from pydantic_ai.messages import ModelMessage
from pydantic_ai.models.function import AgentInfo, FunctionModel

from ello_server.agent import AgentRuntime, BuiltinCatalog
from ello_server.environment import LocalEnvironment
from ello_server.models import StaticResolver
from ello_server.session import JsonlSessionStore, Session, SessionDeps, SessionRecord, fixed_runtime

SENTINEL = "SENTINEL-USER-INSTRUCTIONS-7f3a"


def fake_home(root: Path) -> Path:
    """一个会让读取暴露出来的用户目录：非法的用户配置，带哨兵内容的用户级指令。"""
    ello = root / ".ello"
    ello.mkdir(parents=True)
    (ello / "config.toml").write_text("this is = not [valid toml")
    (ello / "AGENTS.md").write_text(SENTINEL)
    return root


def snapshot(root: Path) -> dict[str, bytes]:
    """root 下全部文件的内容。"""
    return {str(path.relative_to(root)): path.read_bytes() for path in sorted(root.rglob("*")) if path.is_file()}


async def embed(root: Path) -> tuple[str, list[SessionRecord], list[ModelMessage]]:
    """SDK 用法示例（session.md 的 SDK 嵌入）：在 root 下组装会话并跑一轮，返回回答、记录和模型收到的消息。"""
    seen: list[ModelMessage] = []

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        seen.extend(messages)
        yield "hello from ello"

    work = root / "work"
    work.mkdir(parents=True)
    runtime = AgentRuntime(model_resolver=StaticResolver(FunctionModel(stream_function=reply)))
    deps = SessionDeps(
        store=JsonlSessionStore(root / "sessions"),
        environment=LocalEnvironment,
        definitions=BuiltinCatalog(),
        runtime=fixed_runtime(runtime),
    )
    async with await Session.create(deps, cwd=work, agent="ello") as session:
        result = await session.run("hello")
    return result.output, await deps.store.read(session.id), seen


async def test_embed_a_session_without_user_directories(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    home = fake_home(tmp_path / "home")
    before = snapshot(home)
    monkeypatch.setenv("HOME", str(home))
    monkeypatch.setenv("ELLO_HOME", str(home / ".ello"))

    output, records, seen = await embed(tmp_path / "embed")

    assert output == "hello from ello"
    assert [record.kind for record in records] == ["session.created", "run.started", "message", "message", "run.ended"]
    assert seen and SENTINEL not in json.dumps([str(message) for message in seen])
    assert snapshot(home) == before


def test_embedding_does_not_import_config_or_assembly(tmp_path: Path) -> None:
    """全新进程中跑同一个示例：装配根和配置包都不会被导入。"""
    home = fake_home(tmp_path / "home")
    script = (
        "import asyncio, sys\n"
        "from pathlib import Path\n"
        "from tests.integration.test_sdk import embed\n"
        "asyncio.run(embed(Path(sys.argv[1])))\n"
        "print(sorted(m for m in ('ello_server.config', 'ello_server.assembly') if m in sys.modules))\n"
    )
    env = {"HOME": str(home), "ELLO_HOME": str(home / ".ello"), "PATH": "/usr/bin:/bin"}
    result = subprocess.run(
        [sys.executable, "-c", script, str(tmp_path / "embed")],
        cwd=Path(__file__).parents[2],
        env=env,
        capture_output=True,
        text=True,
        check=True,
    )
    assert result.stdout.strip() == "[]"
