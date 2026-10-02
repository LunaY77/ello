"""实例锁、run/ 与 socket 路径的准备、ShutdownController（Engine 替身）。"""

import asyncio
import os
import socket
import stat
from pathlib import Path

import pytest

from ello_server.daemon import (
    InstanceLock,
    InstanceLockedError,
    ShutdownController,
    prepare_run_dir,
    prepare_socket_path,
)


def test_lock_is_exclusive_and_records_the_holder(tmp_path: Path) -> None:
    path = tmp_path / "daemon.lock"
    lock = InstanceLock.acquire(path)
    assert stat.S_IMODE(path.stat().st_mode) == 0o600
    assert InstanceLock.read_identity(path) == lock.identity and lock.identity.pid == os.getpid()
    assert not InstanceLock.is_free(path)
    with pytest.raises(InstanceLockedError) as raised:
        InstanceLock.acquire(path)
    assert raised.value.identity == lock.identity
    lock.release()
    lock.release()
    assert InstanceLock.is_free(path)
    again = InstanceLock.acquire(path)
    assert again.identity.daemon_id != lock.identity.daemon_id
    again.release()


def test_read_identity_tolerates_missing_empty_and_partial_files(tmp_path: Path) -> None:
    path = tmp_path / "daemon.lock"
    assert InstanceLock.read_identity(path) is None and InstanceLock.is_free(path)
    path.write_text("")
    assert InstanceLock.read_identity(path) is None
    path.write_text('{"pid": 12, "daemon_id": "ab')
    assert InstanceLock.read_identity(path) is None


def test_run_dir_is_created_private_and_tightened(tmp_path: Path) -> None:
    run = tmp_path / "home" / "run"
    prepare_run_dir(run)
    assert stat.S_IMODE(run.stat().st_mode) == 0o700
    run.chmod(0o755)
    prepare_run_dir(run)
    assert stat.S_IMODE(run.stat().st_mode) == 0o700


def test_run_dir_must_be_a_real_directory(tmp_path: Path) -> None:
    target = tmp_path / "elsewhere"
    target.mkdir()
    link = tmp_path / "run"
    link.symlink_to(target)
    with pytest.raises(PermissionError, match="symbolic link"):
        prepare_run_dir(link)
    file = tmp_path / "file-run"
    file.write_text("x")
    with pytest.raises(PermissionError, match="not a directory"):
        prepare_run_dir(file)


def test_socket_path_cleanup(tmp_path: Path) -> None:
    path = tmp_path / "s.sock"
    prepare_socket_path(path)  # 不存在：什么也不做
    leftover = socket.socket(socket.AF_UNIX)
    leftover.bind(str(path))
    leftover.close()
    prepare_socket_path(path)
    assert not path.exists()
    path.mkdir()
    with pytest.raises(FileExistsError, match="directory"):
        prepare_socket_path(path)
    assert path.is_dir()
    with pytest.raises(ValueError, match="bytes"):
        prepare_socket_path(tmp_path / ("x" * 120) / "daemon.sock")


class FakeEngine:
    def __init__(self) -> None:
        self.calls: list[str] = []
        self.release = asyncio.Event()

    async def drain(self, timeout: float | None) -> bool:
        self.calls.append(f"drain({timeout})")
        try:
            await self.release.wait()
        except asyncio.CancelledError:
            raise
        return "stop" not in self.calls

    async def stop(self) -> None:
        self.calls.append("stop")
        self.release.set()


async def test_drain_runs_to_completion() -> None:
    controller, engine = ShutdownController(), FakeEngine()
    controller.request("drain", timeout=3)
    controller.request("drain", timeout=9)  # 重复请求幂等
    running = asyncio.create_task(controller.run(engine))
    await asyncio.sleep(0)
    engine.release.set()
    assert await running == "drain" and engine.calls == ["drain(3)"]


async def test_force_during_drain_escalates() -> None:
    controller, engine = ShutdownController(), FakeEngine()
    running = asyncio.create_task(controller.run(engine))
    controller.request("drain")
    await asyncio.sleep(0.01)
    controller.request("force")
    assert await asyncio.wait_for(running, 1) == "force"
    assert engine.calls == ["drain(None)", "stop"]


async def test_force_first_stops_immediately() -> None:
    controller, engine = ShutdownController(), FakeEngine()
    controller.request("force")
    controller.request("drain")
    assert await controller.requested() == "force"
    assert await controller.run(engine) == "force" and engine.calls == ["stop"]
