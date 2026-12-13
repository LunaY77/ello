"""实例锁：独占、记录持有者、容忍残缺的锁文件。"""

import os
import stat
import subprocess
import sys
from pathlib import Path

import pytest

from ello.core.lock import InstanceLock, InstanceLockedError


def test_lock_is_exclusive_and_records_the_holder(tmp_path: Path) -> None:
    path = tmp_path / "serve.lock"
    lock = InstanceLock.acquire(path)
    if os.name == "posix":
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
    assert again.identity.instance_id != lock.identity.instance_id
    again.release()


def test_lock_is_exclusive_across_processes_and_readable_while_locked(tmp_path: Path) -> None:
    """跨进程验证实例锁互斥且另一进程在持锁期间仍可读出持有者 PID（覆盖 Windows 高偏移锁）。"""
    path = tmp_path / "cross_proc.lock"
    lock = InstanceLock.acquire(path)
    probe_code = (
        "from pathlib import Path\n"
        "import sys\n"
        "from ello.core.lock import InstanceLock, InstanceLockedError\n"
        "p = Path(sys.argv[1])\n"
        "assert not InstanceLock.is_free(p)\n"
        "ident = InstanceLock.read_identity(p)\n"
        "assert ident is not None and ident.pid == int(sys.argv[2])\n"
        "try:\n"
        "    InstanceLock.acquire(p)\n"
        "except InstanceLockedError as exc:\n"
        "    assert exc.identity is not None and exc.identity.pid == int(sys.argv[2])\n"
        "else:\n"
        "    raise AssertionError('expected InstanceLockedError')\n"
    )
    try:
        res = subprocess.run(  # noqa: S603  # 受控测试子进程校验跨进程文件锁
            [sys.executable, "-c", probe_code, str(path), str(os.getpid())],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=15,
            check=False,
        )
        assert res.returncode == 0, f"stderr={res.stderr}"
    finally:
        lock.release()
    assert InstanceLock.is_free(path)


def test_read_identity_tolerates_missing_empty_and_partial_files(tmp_path: Path) -> None:
    path = tmp_path / "serve.lock"
    assert InstanceLock.read_identity(path) is None and InstanceLock.is_free(path)
    path.write_text("")
    assert InstanceLock.read_identity(path) is None
    path.write_text('{"pid": 12, "instance_id": "ab')
    assert InstanceLock.read_identity(path) is None
