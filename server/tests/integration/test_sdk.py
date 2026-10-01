"""SDK 嵌入：只 import 公共入口组装一个会话并跑完一轮，不经过装配根，不读取或写入用户目录。"""

from collections.abc import AsyncIterator
from pathlib import Path

import pytest
from pydantic_ai.messages import ModelMessage
from pydantic_ai.models.function import AgentInfo, FunctionModel

from ello_server.agent import AgentRuntime, BuiltinCatalog
from ello_server.environment import LocalEnvironment
from ello_server.models import StaticResolver
from ello_server.session import JsonlSessionStore, Session, SessionDeps, fixed_runtime


async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
    """固定回答。"""
    yield "hello from ello"


async def test_embed_a_session_without_user_directories(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    home = tmp_path / "home"
    home.mkdir()
    monkeypatch.setenv("HOME", str(home))
    monkeypatch.setenv("ELLO_HOME", str(home / ".ello"))
    work = tmp_path / "work"
    work.mkdir()

    runtime = AgentRuntime(model_resolver=StaticResolver(FunctionModel(stream_function=reply)))
    deps = SessionDeps(
        store=JsonlSessionStore(tmp_path / "sessions"),
        environment=LocalEnvironment,
        definitions=BuiltinCatalog(),
        runtime=fixed_runtime(runtime),
    )
    async with await Session.create(deps, cwd=work, agent="ello") as session:
        result = await session.run("hello")
    records = await deps.store.read(session.id)

    assert result.output == "hello from ello"
    assert [record.kind for record in records] == ["session.created", "run.started", "message", "message", "run.ended"]
    assert list(home.iterdir()) == []
