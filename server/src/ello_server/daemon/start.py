"""启动器 `ello-server daemon`：幂等地确保本机 daemon 在运行，失败时在 stderr 写出根因。"""

import os
import socket
import subprocess
import sys
import time
from collections.abc import Sequence
from pathlib import Path
from typing import IO

from ello_server.assembly import Paths

from .lock import InstanceLock
from .paths import prepare_run_dir

START_TIMEOUT = 20.0
"""从开始到 socket 可连接的期限（秒）。"""

POLL_INTERVAL = 0.05
STDERR_TAIL = 20
STDERR_LOG_LIMIT = 1024 * 1024
LOCKED_EXIT = 3
"""serve 因实例锁已被持有而退出的退出码。"""


class StartError(Exception):
    """启动失败；文案就是要打印的根因。"""


def main(argv: Sequence[str]) -> int:
    """`ello-server daemon` 的入口；返回退出码。"""
    if argv:
        print("usage: ello-server daemon", file=sys.stderr)
        return 2
    paths = Paths.from_env()
    try:
        message = ensure_running(paths)
    except StartError as exc:
        print(str(exc), file=sys.stderr)
        return 1
    except OSError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    print(message)
    return 0


def ensure_running(paths: Paths, *, timeout: float = START_TIMEOUT) -> str:
    """daemon 已在运行时立即返回；否则以脱离终端的方式启动 serve，等到 socket 可连接。

    Raises:
        StartError: 启动失败、锁被持有但 socket 不可连接、或期限内没有就绪。
        OSError: run/ 或锁文件不可用。
    """
    prepare_run_dir(paths.run)
    deadline = time.monotonic() + timeout
    while True:
        if _accepts(paths.daemon_socket):
            return f"daemon running (pid {_pid(paths)})"
        if not InstanceLock.is_free(paths.daemon_lock):
            if time.monotonic() > deadline:
                raise StartError(
                    f"daemon lock {paths.daemon_lock} is held by {_holder(paths)} but {paths.daemon_socket} "
                    f"does not accept connections after {timeout:g}s; see {paths.logs / 'ello.log'}"
                )
            time.sleep(POLL_INTERVAL)
            continue
        if (started := _spawn_and_wait(paths, deadline, timeout)) is not None:
            return started


def _spawn_and_wait(paths: Paths, deadline: float, timeout: float) -> str | None:
    """启动一个 serve；它取得锁并就绪时返回文案，因锁被占而退出时返回 None（回到循环）。"""
    log, start = _open_log(paths.daemon_stderr)
    with log:
        child = subprocess.Popen(
            [sys.executable, "-m", "ello_server", "serve", "--profile", "local"],
            start_new_session=True,
            stdin=subprocess.DEVNULL,
            stdout=log,
            stderr=log,
            cwd="/",
            close_fds=True,
            env={**os.environ, "ELLO_HOME": str(paths.home)},
        )
    while True:
        if _accepts(paths.daemon_socket):
            # 两个启动器同时 spawn 时，连上的可能是另一个启动器的子进程：以锁文件中的持有者为准。
            identity = InstanceLock.read_identity(paths.daemon_lock)
            if identity is not None and identity.pid != child.pid:
                return f"daemon running (pid {identity.pid})"
            return f"daemon started (pid {child.pid})"
        code = child.poll()
        if code == LOCKED_EXIT:
            return None
        if code is not None:
            reason = (
                f"daemon was killed by signal {-code} during startup"
                if code < 0
                else f"daemon exited with code {code} during startup"
            )
            raise StartError(_with_tail(reason, paths.daemon_stderr, start))
        if time.monotonic() > deadline:
            reason = f"daemon did not accept connections on {paths.daemon_socket} within {timeout:g}s (pid {child.pid})"
            raise StartError(_with_tail(reason, paths.daemon_stderr, start))
        time.sleep(POLL_INTERVAL)


def _accepts(path: Path) -> bool:
    probe = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    try:
        probe.connect(str(path))
    except OSError:
        return False
    else:
        return True
    finally:
        probe.close()


def _open_log(path: Path) -> tuple[IO[bytes], int]:
    path.parent.mkdir(parents=True, exist_ok=True)
    if path.exists() and path.stat().st_size > STDERR_LOG_LIMIT:
        path.write_bytes(b"")
    log = path.open("ab")
    return log, log.tell()


def _with_tail(reason: str, path: Path, start: int) -> str:
    try:
        with path.open("rb") as log:
            log.seek(start)
            written = log.read().decode(errors="replace")
    except OSError:
        written = ""
    tail = written.splitlines()[-STDERR_TAIL:]
    return "\n".join([reason, *tail, f"log: {path}"])


def _pid(paths: Paths) -> str:
    identity = InstanceLock.read_identity(paths.daemon_lock)
    return str(identity.pid) if identity is not None else "unknown"


def _holder(paths: Paths) -> str:
    identity = InstanceLock.read_identity(paths.daemon_lock)
    return f"pid {identity.pid}" if identity is not None else "unknown pid"
