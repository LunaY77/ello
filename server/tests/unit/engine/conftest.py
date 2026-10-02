"""Engine 测试的 fixture：真实 JSONL 会话存储与 SQLite 投影（实现 InputQueue），FunctionModel 由测试控制。"""

from collections.abc import AsyncIterator
from pathlib import Path

import pytest

from ello_server.agent import AgentRuntime, TaskRegistry
from ello_server.engine import Engine
from ello_server.environment import LocalEnvironment
from ello_server.session import JsonlSessionStore, SessionDeps, fixed_runtime
from ello_server.storage import Database, ProjectedSessionStore, SqliteStateRepository, migrate
from tests.support import EchoTool
from tests.unit.engine.helpers import Catalog, Harness, Models


@pytest.fixture
async def harness(tmp_path: Path) -> AsyncIterator[Harness]:
    db_path = tmp_path / "state" / "ello.sqlite"
    migrate(db_path)
    database = Database.open(db_path)
    repository = SqliteStateRepository(database)
    models = Models()
    registry = TaskRegistry()
    runtime = AgentRuntime(model_resolver=models, task_registry=registry, tools=(EchoTool(),))
    deps = SessionDeps(
        store=ProjectedSessionStore(JsonlSessionStore(tmp_path / "sessions"), repository),
        environment=LocalEnvironment,
        definitions=Catalog(),
        runtime=fixed_runtime(runtime),
    )
    workdir = tmp_path / "work"
    workdir.mkdir()
    harness = Harness(tmp_path, models, database, repository, deps, registry, Engine(deps, repository), workdir)
    yield harness
    await harness.engine.stop()
    await database.dispose()
