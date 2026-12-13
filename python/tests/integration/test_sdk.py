"""SDK 嵌入：只 import 公共入口组装一个会话并跑完一轮，不经过装配根，不读取或写入用户目录。"""

import json
import os
import subprocess
import sys
from collections.abc import AsyncIterator
from pathlib import Path

import pytest

from ello_agent import AgentDefinition, AgentRuntime
from ello_agent.environment import LocalEnvironment
from ello_agent.messages import JsonObject
from ello_agent.models import ScriptedCompletion, ScriptInfo, StaticResolver
from ello_agent.session import JsonlSessionStore, Session, SessionDeps, SessionRecord, fixed_runtime


class Catalog:
    def load(self, ref: str) -> AgentDefinition:
        return AgentDefinition(name=ref, tools=())


SENTINEL = "SENTINEL-USER-INSTRUCTIONS-7f3a"


def fake_home(root: Path) -> Path:
    """一个会让读取暴露出来的用户目录：非法的用户配置，带哨兵内容的用户级指令。"""
    ello = root / ".ello"
    ello.mkdir(parents=True)
    (ello / "config.toml").write_text("this is = not [valid toml")
    (ello / "AGENTS.md").write_text(SENTINEL)
    return root


def snapshot(root: Path) -> dict[str, bytes | None]:
    """root 下全部条目：文件为内容，目录为 None。新建空目录也会被发现。"""
    return {str(p.relative_to(root)): p.read_bytes() if p.is_file() else None for p in sorted(root.rglob("*"))}


async def embed(root: Path) -> tuple[str, list[SessionRecord], list[JsonObject]]:
    """SDK 用法示例（session.md 的 SDK 嵌入）：在 root 下组装会话并跑一轮，返回回答、记录和模型收到的消息。"""
    seen: list[JsonObject] = []

    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
        seen.extend(messages)
        yield "hello from ello"

    work = root / "work"
    work.mkdir(parents=True)
    runtime = AgentRuntime(model_resolver=StaticResolver(ScriptedCompletion(reply).resolved()))
    deps = SessionDeps(
        store=JsonlSessionStore(root / "sessions"),
        environment=LocalEnvironment,
        definitions=Catalog(),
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
    assert [record.kind for record in records] == ["session.created", "run.started", "item", "item", "run.ended"]
    assert seen and SENTINEL not in json.dumps(seen)
    assert snapshot(home) == before


def test_embedding_does_not_import_config_or_assembly(tmp_path: Path) -> None:
    """全新进程中跑同一个示例：装配根和配置包都不会被导入。"""
    home = fake_home(tmp_path / "home")
    script = (
        "import asyncio, sys\n"
        "from pathlib import Path\n"
        "from tests.integration.test_sdk import embed\n"
        "asyncio.run(embed(Path(sys.argv[1])))\n"
        "print(sorted(m for m in ('ello.config', 'ello.assembly') if m in sys.modules))\n"
    )
    env = {"HOME": str(home), "ELLO_HOME": str(home / ".ello"), "PATH": "/usr/bin:/bin"}
    if sys.platform == "win32":
        # Windows 子进程初始化 asyncio / Winsock / tempfile 需要最小系统环境变量与 USERPROFILE。
        env["USERPROFILE"] = str(home)
        for key in ("SYSTEMROOT", "COMSPEC", "TEMP", "TMP"):
            if key in os.environ:
                env[key] = os.environ[key]
    result = subprocess.run(  # noqa: S603  # 测试子进程执行受控 Python 脚本
        [sys.executable, "-c", script, str(tmp_path / "embed")],
        cwd=Path(__file__).parents[2],
        env=env,
        capture_output=True,
        text=True,
        check=True,
    )
    assert result.stdout.strip() == "[]"
