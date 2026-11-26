"""实例锁：独占、记录持有者、容忍残缺的锁文件。"""

import os
import stat
from pathlib import Path

import pytest

from ello.core.lock import InstanceLock, InstanceLockedError


def test_lock_is_exclusive_and_records_the_holder(tmp_path: Path) -> None:
    path = tmp_path / "serve.lock"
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
    assert again.identity.instance_id != lock.identity.instance_id
    again.release()


def test_read_identity_tolerates_missing_empty_and_partial_files(tmp_path: Path) -> None:
    path = tmp_path / "serve.lock"
    assert InstanceLock.read_identity(path) is None and InstanceLock.is_free(path)
    path.write_text("")
    assert InstanceLock.read_identity(path) is None
    path.write_text('{"pid": 12, "instance_id": "ab')
    assert InstanceLock.read_identity(path) is None
