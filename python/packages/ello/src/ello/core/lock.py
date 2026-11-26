"""实例锁：同一 ELLO_HOME 同一时刻只有一个常驻进程；进程在整个生命周期内持有锁文件，文件内容是持有者的身份。"""

import fcntl
import os
import secrets
from datetime import UTC, datetime
from pathlib import Path
from typing import Self

from pydantic import AwareDatetime, BaseModel, ConfigDict, ValidationError


class LockHolder(BaseModel):
    """锁文件中的持有者身份；只在锁被持有时可信。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    pid: int
    instance_id: str
    started_at: AwareDatetime


class InstanceLockedError(Exception):
    """同一 ELLO_HOME 的实例锁已被另一个进程持有。"""

    def __init__(self, path: Path, identity: LockHolder | None) -> None:
        holder = f"pid {identity.pid}" if identity is not None else "unknown pid"
        super().__init__(f"another process holds {path} ({holder})")
        self.identity = identity


class InstanceLock:
    """常驻进程的实例锁：进程存活期间持有，进程退出（含 kill -9）时由内核释放。"""

    def __init__(self, fd: int, identity: LockHolder) -> None:
        self._fd: int | None = fd
        self.identity = identity

    @classmethod
    def acquire(cls, path: Path) -> Self:
        """以 O_RDWR|O_CREAT（0600）打开并 flock(LOCK_EX|LOCK_NB)，成功后把新身份写入文件。

        Raises:
            InstanceLockedError: 锁已被持有。
            OSError: 文件无法打开（例如 PermissionError），原样抛出。
        """
        fd = os.open(path, os.O_RDWR | os.O_CREAT, 0o600)
        try:
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                raise InstanceLockedError(path, cls.read_identity(path)) from None
            identity = LockHolder(pid=os.getpid(), instance_id=secrets.token_hex(16), started_at=datetime.now(UTC))
            # 截断后写入，不用临时文件加 rename：rename 会换掉被锁的 inode。
            os.ftruncate(fd, 0)
            os.pwrite(fd, (identity.model_dump_json() + "\n").encode(), 0)
            return cls(fd, identity)
        except BaseException:
            os.close(fd)
            raise

    @staticmethod
    def is_free(path: Path) -> bool:
        """以只读方式试探加锁并立即释放；文件不存在视为空闲。

        Raises:
            OSError: 文件存在但无法打开。
        """
        try:
            fd = os.open(path, os.O_RDONLY)
        except FileNotFoundError:
            return True
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return False
        else:
            fcntl.flock(fd, fcntl.LOCK_UN)
            return True
        finally:
            os.close(fd)

    @staticmethod
    def read_identity(path: Path) -> LockHolder | None:
        """读取锁文件内容；不存在、为空或无法解析时为 None。不判断锁是否被持有。"""
        try:
            return LockHolder.model_validate_json(path.read_bytes())
        except (OSError, ValidationError, ValueError):
            return None

    def release(self) -> None:
        """释放锁并关闭文件；不删除锁文件。幂等。"""
        if self._fd is not None:
            fd = self._fd
            self._fd = None
            try:
                fcntl.flock(fd, fcntl.LOCK_UN)
            finally:
                os.close(fd)
