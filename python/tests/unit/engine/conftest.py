"""Engine 测试的 fixture：真实 JSONL 会话存储与文件输入队列，脚本模型由测试控制。"""

from collections.abc import AsyncIterator
from pathlib import Path

import pytest

from ello.runtime import Engine
from ello.store import file_stores
from ello_agent import AgentRuntime, TaskRegistry
from ello_agent.environment import LocalEnvironment
from ello_agent.session import SessionDeps, fixed_runtime
from tests.support import EchoTool
from tests.unit.engine.helpers import Catalog, Harness, Models


@pytest.fixture
async def harness(tmp_path: Path) -> AsyncIterator[Harness]:
    stores = file_stores(tmp_path / "sessions", tmp_path / "state" / "queue")
    models = Models()
    registry = TaskRegistry()
    runtime = AgentRuntime(model_resolver=models, task_registry=registry, tools=(EchoTool(),))
    deps = SessionDeps(
        store=stores.sessions,
        environment=LocalEnvironment,
        definitions=Catalog(),
        runtime=fixed_runtime(runtime),
    )
    workdir = tmp_path / "work"
    workdir.mkdir()
    harness = Harness(tmp_path, models, stores, deps, registry, Engine(deps, stores.queue), workdir)
    yield harness
    await harness.engine.stop()
