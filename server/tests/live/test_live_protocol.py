"""协议端到端验收：真实模型经 ProtocolServer 与内存 Peer 完成一个需要 read 与 edit 的任务。

仅在 ELLO_LIVE_TESTS=1 时运行。使用临时 ELLO_HOME，配置复制自 `~/.ello/config.toml`。
"""

import os
from collections.abc import AsyncIterator, Iterator
from pathlib import Path
from typing import Any

import pytest
from loguru import logger

from ello_server.agent.tools import BUILTIN_TOOLS, ToolRegistry
from ello_server.assembly import LOCAL, Assembly, Paths, build
from ello_server.config import ElloConfig
from ello_server.devtools.scenarios import Client as ProtocolClient
from ello_server.devtools.scenarios import MemoryPeer
from ello_server.engine import Engine
from ello_server.environment import Environment
from ello_server.protocol import ProtocolServer, ServerContext
from tests.live.test_live_print import PROFILE

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]


@pytest.fixture
def assembly(tmp_path: Path) -> Iterator[Assembly]:
    home = tmp_path / "home"
    home.mkdir()
    source = Paths.from_env().config.read_text()
    lines = [line for line in source.splitlines() if not line.startswith("primary_model")]
    (home / "config.toml").write_text(f'primary_model = "{PROFILE}"\n' + "\n".join(lines) + "\n")
    (home / "config.toml").chmod(0o600)
    yield build(LOCAL, Paths(home))
    logger.remove()


@pytest.fixture
async def client(assembly: Assembly) -> AsyncIterator[ProtocolClient]:
    engine = Engine(assembly.deps, assembly.state)

    async def config_for(environment: Environment | None) -> ElloConfig:
        return assembly.config if environment is None else await assembly.config_for(environment)

    context = ServerContext(
        engine=engine,
        state=assembly.state,
        store=assembly.deps.store,
        environment=assembly.deps.environment,
        config_for=config_for,
        user_dir=assembly.paths.home,
        tools=ToolRegistry(BUILTIN_TOOLS),
        default_agent=LOCAL.default_agent,
        default_cwd=None,
        daemon_id="live",
        ello_home=assembly.paths.home,
    )
    server = ProtocolServer(context)
    await server.start()
    peer = MemoryPeer()
    protocol = ProtocolClient(server.connect(peer), peer)
    await protocol.handshake()
    yield protocol
    await server.aclose()
    await engine.stop()
    await assembly.close()


async def test_a_read_and_edit_task_streams_to_completion(client: ProtocolClient, tmp_path: Path) -> None:
    work = tmp_path / "work"
    work.mkdir()
    (work / "greeting.py").write_text('def greet():\n    return "helo"\n')
    snapshot = (await client.call("session.create", {"cwd": str(work)}))["result"]
    session_id = snapshot["session_id"]
    await client.call(
        "session.input",
        {
            "session_id": session_id,
            "input_id": "fix",
            "content": "Read greeting.py and fix the typo in the returned string with the edit tool. Do nothing else.",
        },
    )

    def ended(event: dict[str, Any]) -> bool:
        body = event["body"]
        return body["type"] == "record" and body["record"]["kind"] == "run.ended"

    last = await client.until_event(ended, timeout=300)
    assert last["body"]["record"]["data"]["status"] == "completed"
    assert '"hello"' in (work / "greeting.py").read_text()
    usage = [e["body"]["usage"] for e in client.events(session_id) if e["body"]["type"] == "usage.changed"]
    assert usage and usage[-1]["total"]["input_tokens"] > 0
    called = {
        e["body"]["part"]["tool_call_id"] for e in client.events(session_id) if e["body"]["type"] == "tool.called"
    }
    page = (await client.call("session.read", {"session_id": session_id}))["result"]
    assert called and called <= set(page["displays"])
