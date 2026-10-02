"""daemon 端到端验收：启动器拉起 daemon，经 Unix socket 用真实模型完成一个写文件任务，drain 停止后进程退出。

仅在 ELLO_LIVE_TESTS=1 时运行。ELLO_HOME 为 /tmp 下的短路径临时目录，配置复制自 `~/.ello/config.toml`。
"""

import asyncio
import os
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Iterator
from pathlib import Path
from typing import Any

import pytest

from ello_server.assembly import Paths
from ello_server.daemon import InstanceLock
from tests.live.test_live_print import PROFILE
from tests.protocol_client import ProtocolClient

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]


@pytest.fixture
def home() -> Iterator[Path]:
    path = Path(tempfile.mkdtemp(dir="/tmp", prefix="ello-live-"))
    source = Paths.from_env().config.read_text()
    lines = [line for line in source.splitlines() if not line.startswith("primary_model")]
    (path / "config.toml").write_text(f'primary_model = "{PROFILE}"\n' + "\n".join(lines) + "\n")
    (path / "config.toml").chmod(0o600)
    yield path
    identity = InstanceLock.read_identity(Paths(path).daemon_lock)
    if identity is not None and not InstanceLock.is_free(Paths(path).daemon_lock):
        os.kill(identity.pid, 9)
    shutil.rmtree(path, ignore_errors=True)


async def test_a_write_task_through_the_daemon(home: Path) -> None:
    env = {**os.environ, "ELLO_HOME": str(home)}
    started = subprocess.run([sys.executable, "-m", "ello_server", "daemon"], env=env, capture_output=True, text=True)
    assert started.returncode == 0, started.stderr
    paths = Paths(home)
    repo = home / "repo"
    repo.mkdir()
    subprocess.run(["git", "init", "-q"], cwd=repo, check=True)
    client = await ProtocolClient.unix(paths.daemon_socket)
    snapshot = await client.request("session.create", {"cwd": str(repo)})
    session_id = snapshot["session_id"]
    await client.request(
        "session.input",
        {"session_id": session_id, "input_id": "w", "content": "Create hello.txt containing exactly: hi"},
    )

    def ended(event: dict[str, Any]) -> bool:
        body = event["body"]
        return body["type"] == "record" and body["record"]["kind"] == "run.ended"

    events = await client.events(session_id, until=ended, timeout=300)
    assert events[-1]["body"]["record"]["data"]["status"] == "completed"
    assert (repo / "hello.txt").read_text().strip() == "hi"
    seqs = [e["body"]["record"]["seq"] for e in events if e["body"]["type"] == "record"]
    assert seqs == list(range(snapshot["seq"] + 1, snapshot["seq"] + 1 + len(seqs)))
    tools = [e["body"]["part"]["tool_name"] for e in events if e["body"]["type"] == "tool.called"]
    assert "write" in tools
    usage = [e["body"]["usage"] for e in events if e["body"]["type"] == "usage.changed"]
    assert usage[-1]["total"]["input_tokens"] > 0
    other = await ProtocolClient.unix(paths.daemon_socket)
    replay = await other.request("session.read", {"session_id": session_id})
    seen = (await client.request("session.read", {"session_id": session_id, "before": snapshot["seq"] + 1}))["records"]
    seen += [e["body"]["record"] for e in events if e["body"]["type"] == "record"]
    assert replay["records"] == sorted({r["seq"]: r for r in seen}.values(), key=lambda r: r["seq"])
    pid = InstanceLock.read_identity(paths.daemon_lock).pid  # type: ignore[union-attr]
    assert await client.request("server.shutdown", {"mode": "drain"}) == {}
    assert await client.wait_closed() == 1001
    for _ in range(200):
        try:
            os.kill(pid, 0)
        except ProcessLookupError:
            break
        await asyncio.sleep(0.05)
    else:
        raise AssertionError("daemon did not exit")
    await other.close()
