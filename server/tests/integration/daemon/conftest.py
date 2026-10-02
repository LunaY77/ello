"""daemon 集成测试：短路径临时 ELLO_HOME、假 OpenAI 服务、真实进程；结束时杀掉残留进程并断言不存在。"""

import contextlib
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from collections.abc import Iterator
from dataclasses import dataclass, field
from pathlib import Path

import pytest

from ello_server.assembly import Paths
from ello_server.daemon import InstanceLock
from tests.integration.daemon.fake_openai import FakeOpenAI, fake_openai


@dataclass
class DaemonHome:
    """一个临时 ELLO_HOME 及其中启动过的进程。"""

    home: Path
    fake: FakeOpenAI
    processes: list[subprocess.Popen[str]] = field(default_factory=list)

    @property
    def paths(self) -> Paths:
        return Paths(self.home)

    def env(self) -> dict[str, str]:
        return {**os.environ, "ELLO_HOME": str(self.home)}

    def start(self, *args: str, timeout: float = 60) -> subprocess.CompletedProcess[str]:
        """运行启动器 `ello-server daemon`。"""
        return subprocess.run(
            [sys.executable, "-m", "ello_server", "daemon", *args],
            env=self.env(),
            capture_output=True,
            text=True,
            timeout=timeout,
        )

    def serve(self) -> subprocess.Popen[str]:
        """前台启动 `serve --profile local`。"""
        process = subprocess.Popen(
            [sys.executable, "-m", "ello_server", "serve", "--profile", "local"],
            env=self.env(),
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        self.processes.append(process)
        return process

    def pid(self) -> int:
        identity = InstanceLock.read_identity(self.paths.daemon_lock)
        assert identity is not None
        return identity.pid

    def wait_exit(self, pid: int, timeout: float = 20) -> None:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if not _alive(pid):
                return
            time.sleep(0.05)
        raise AssertionError(f"process {pid} is still alive")


def _alive(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    with contextlib.suppress(ChildProcessError):
        if os.waitpid(pid, os.WNOHANG)[0] == pid:
            return False
    return True


@pytest.fixture
def daemon_home() -> Iterator[DaemonHome]:
    home = Path(tempfile.mkdtemp(dir="/tmp", prefix="ello-d-"))
    with fake_openai() as fake:
        (home / "config.toml").write_text(fake.config())
        (home / "config.toml").chmod(0o600)
        built = DaemonHome(home, fake)
        try:
            yield built
        finally:
            identity = InstanceLock.read_identity(built.paths.daemon_lock)
            pids = {p.pid for p in built.processes} | ({identity.pid} if identity else set())
            for pid in pids:
                if _alive(pid):
                    with contextlib.suppress(ProcessLookupError):
                        os.kill(pid, signal.SIGKILL)
            for pid in pids:
                built.wait_exit(pid, timeout=5)
            shutil.rmtree(home, ignore_errors=True)
