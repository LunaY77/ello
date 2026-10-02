"""启动器与本机 serve 的真实进程行为：启动与幂等、并发、停止模式、信号、恢复、参数与权限错误。"""

import asyncio
import os
import signal
import stat
import subprocess
import time
from concurrent.futures import ThreadPoolExecutor
from typing import Any

import pytest

from ello_server.daemon import InstanceLock
from tests.integration.daemon.conftest import DaemonHome
from tests.integration.daemon.fake_openai import Reply
from tests.protocol_client import ProtocolClient, RpcError


def run_ended(event: dict[str, Any]) -> bool:
    body = event["body"]
    return body["type"] == "record" and body["record"]["kind"] == "run.ended"


async def connect(home: DaemonHome) -> ProtocolClient:
    return await ProtocolClient.unix(home.paths.daemon_socket)


async def busy_session(home: DaemonHome, client: ProtocolClient) -> str:
    """开始一次会挂在模型请求上的运行，返回会话 ID。"""
    home.fake.script.append(Reply(hold=True))
    work = home.home / "work"
    work.mkdir(exist_ok=True)
    session_id = (await client.request("session.create", {"cwd": str(work)}))["session_id"]
    await client.request("session.input", {"session_id": session_id, "input_id": "a", "content": "go"})
    await asyncio.to_thread(home.fake.held.wait, 20)
    return session_id


async def test_start_is_idempotent_and_the_daemon_outlives_clients(daemon_home: DaemonHome) -> None:
    first = daemon_home.start()
    assert first.returncode == 0, first.stderr
    pid = daemon_home.pid()
    assert first.stdout.strip() == f"daemon started (pid {pid})"
    paths = daemon_home.paths
    assert stat.S_IMODE(paths.daemon_socket.stat().st_mode) == 0o600
    assert stat.S_IMODE(paths.run.stat().st_mode) == 0o700
    second = daemon_home.start()
    assert (second.returncode, second.stdout.strip()) == (0, f"daemon running (pid {pid})")
    client = await connect(daemon_home)
    identity = InstanceLock.read_identity(paths.daemon_lock)
    assert client.handshake_result is not None and identity is not None
    assert client.handshake_result["daemon_id"] == identity.daemon_id
    assert client.handshake_result["ello_home"] == os.path.realpath(daemon_home.home)
    work = daemon_home.home / "work"
    work.mkdir()
    session_id = (await client.request("session.create", {"cwd": str(work)}))["session_id"]
    await client.close()
    again = await connect(daemon_home)
    assert (await again.request("session.subscribe", {"session_id": session_id}))["session_id"] == session_id
    await again.close()
    os.kill(pid, signal.SIGTERM)
    daemon_home.wait_exit(pid)
    assert not paths.daemon_socket.exists() and InstanceLock.is_free(paths.daemon_lock)


async def test_concurrent_starters_produce_one_daemon(daemon_home: DaemonHome) -> None:
    with ThreadPoolExecutor(5) as pool:
        results = list(pool.map(lambda _: daemon_home.start(), range(5)))
    assert [r.returncode for r in results] == [0] * 5, [r.stderr for r in results]
    pids = {r.stdout.strip().rsplit(" ", 1)[-1].rstrip(")") for r in results}
    assert pids == {str(daemon_home.pid())}
    assert sum("started" in r.stdout for r in results) == 1
    # 落败的 serve 在读配置之前以退出码 3 结束，只留下一行说明。
    log = daemon_home.paths.daemon_stderr.read_text()
    assert all(line.startswith("error: another daemon holds") for line in log.splitlines() if "error" in line)


async def test_shutdown_reject_drain_and_force(daemon_home: DaemonHome) -> None:
    assert daemon_home.start().returncode == 0
    pid = daemon_home.pid()
    client = await connect(daemon_home)
    session_id = await busy_session(daemon_home, client)
    with pytest.raises(RpcError) as raised:
        await client.request("server.shutdown")
    assert raised.value.code == "B2012" and raised.value.data["sessions"][0]["session_id"] == session_id
    assert await client.request("server.shutdown", {"mode": "drain"}) == {}
    with pytest.raises(RpcError) as draining:
        await client.request("session.create", {"cwd": str(daemon_home.home)})
    assert draining.value.code == "B2011"
    daemon_home.fake.release()
    events = await client.events(session_id, until=run_ended)
    assert events[-1]["body"]["record"]["data"]["status"] == "completed"
    assert await client.wait_closed() == 1001
    daemon_home.wait_exit(pid)


async def test_force_interrupts_the_run(daemon_home: DaemonHome) -> None:
    assert daemon_home.start().returncode == 0
    pid = daemon_home.pid()
    client = await connect(daemon_home)
    session_id = await busy_session(daemon_home, client)
    assert await client.request("server.shutdown", {"mode": "force"}) == {}
    events = await client.events(session_id, until=run_ended)
    assert events[-1]["body"]["record"]["data"]["status"] == "cancelled"
    daemon_home.wait_exit(pid)


async def test_sigterm_drains_with_a_deadline_and_a_second_signal_forces(daemon_home: DaemonHome) -> None:
    assert daemon_home.start().returncode == 0
    pid = daemon_home.pid()
    client = await connect(daemon_home)
    session_id = await busy_session(daemon_home, client)
    started = time.monotonic()
    os.kill(pid, signal.SIGTERM)
    await asyncio.sleep(0.3)  # 标准信号不排队：两次紧挨着发会合并成一次
    os.kill(pid, signal.SIGTERM)
    events = await client.events(session_id, until=run_ended)
    assert events[-1]["body"]["record"]["data"]["status"] == "cancelled"
    assert time.monotonic() - started < 4  # 第二次信号不等 5 秒的 drain 期限
    daemon_home.wait_exit(pid)


async def test_kill_9_recovers_and_does_not_replay_tools(daemon_home: DaemonHome) -> None:
    marker = daemon_home.home / "marker"
    daemon_home.fake.script += [
        Reply(tool=("bash", {"command": f"echo ran >> {marker}"})),
        Reply(hold=True),
    ]
    assert daemon_home.start().returncode == 0
    pid = daemon_home.pid()
    client = await connect(daemon_home)
    work = daemon_home.home / "work"
    work.mkdir()
    session_id = (await client.request("session.create", {"cwd": str(work)}))["session_id"]
    await client.request("session.input", {"session_id": session_id, "input_id": "a", "content": "run it"})
    await asyncio.to_thread(daemon_home.fake.held.wait, 20)
    await client.request(
        "session.input", {"session_id": session_id, "input_id": "b", "content": "later", "kind": "follow_up"}
    )
    os.kill(pid, signal.SIGKILL)
    daemon_home.wait_exit(pid)
    requests_before = len(daemon_home.fake.requests)
    assert daemon_home.start().returncode == 0
    fresh = await connect(daemon_home)
    # 新 daemon 启动时就打开有待交付输入的会话并交付它：等记录中出现第二个 run.ended。
    statuses: list[str] = []
    for _ in range(200):
        page = await fresh.request("session.read", {"session_id": session_id})
        statuses = [r["data"]["status"] for r in page["records"] if r["kind"] == "run.ended"]
        if len(statuses) >= 2:
            break
        await asyncio.sleep(0.05)
    assert statuses == ["interrupted", "completed"]
    assert marker.read_text() == "ran\n"
    assert len(daemon_home.fake.requests) == requests_before + 1  # 只交付了 follow_up，没有重放工具调用
    await fresh.close()


def test_bad_arguments_paths_and_config(daemon_home: DaemonHome) -> None:
    assert daemon_home.start("extra").returncode == 2
    socket_dir = daemon_home.paths.daemon_socket
    daemon_home.paths.run.mkdir(mode=0o700)
    socket_dir.mkdir()
    failed = daemon_home.start()
    assert failed.returncode == 1 and "not a socket" in failed.stderr and socket_dir.is_dir()
    socket_dir.rmdir()
    (daemon_home.home / "config.toml").write_text("primary_model = [")
    daemon_home.paths.daemon_stderr.write_text("")
    broken = daemon_home.start()
    assert broken.returncode == 1 and "config.toml" in broken.stderr and "log:" in broken.stderr


def test_a_long_home_is_rejected(daemon_home: DaemonHome, tmp_path: Any) -> None:
    long_home = daemon_home.home / ("x" * 90)
    long_home.mkdir()
    (long_home / "config.toml").write_text((daemon_home.home / "config.toml").read_text())
    result = subprocess.run(
        ["python", "-m", "ello_server", "daemon"],
        env={**daemon_home.env(), "ELLO_HOME": str(long_home)},
        capture_output=True,
        text=True,
        timeout=60,
    )
    assert result.returncode == 1 and "bytes" in result.stderr


@pytest.mark.skipif(os.geteuid() == 0, reason="root ignores permissions")
def test_run_dir_permissions(daemon_home: DaemonHome) -> None:
    run = daemon_home.paths.run
    run.mkdir(mode=0o755)
    run.chmod(0o755)
    assert daemon_home.start().returncode == 0
    assert stat.S_IMODE(run.stat().st_mode) == 0o700
    os.kill(daemon_home.pid(), signal.SIGTERM)
    daemon_home.wait_exit(daemon_home.pid())


def test_second_serve_exits_3(daemon_home: DaemonHome) -> None:
    assert daemon_home.start().returncode == 0
    second = daemon_home.serve()
    _, stderr = second.communicate(timeout=60)
    assert second.returncode == 3 and f"pid {daemon_home.pid()}" in stderr
