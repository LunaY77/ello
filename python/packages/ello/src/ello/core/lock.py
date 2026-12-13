"""实例锁：同一 ELLO_HOME 同一时刻只有一个常驻进程；进程在整个生命周期内持有锁文件，文件内容是持有者的身份。

- POSIX：通过 `fcntl.flock(LOCK_EX | LOCK_NB)` 持锁，`os.pwrite` 覆写身份 JSON；
- Windows：通过 `msvcrt.locking(LK_NBLCK)` 在高偏移哨兵字节持锁，`os.lseek + os.write` 覆写身份 JSON，
  允许并发只读进程正常读取锁文件中的持有者 PID 与实例 ID，进程崩溃时由内核自动释放。
"""

import contextlib
import errno
import os
import secrets
import sys
from datetime import UTC, datetime
from pathlib import Path
from typing import Final, Self

from pydantic import AwareDatetime, BaseModel, ConfigDict, ValidationError

if sys.platform == "win32":
    import msvcrt
else:
    import fcntl

_WIN_LOCK_OFFSET: Final[int] = 0x4000_0000
_LOCK_CONTENTION_ERRNOS: Final[frozenset[int]] = frozenset(
    {
        errno.EACCES,
        errno.EAGAIN,
        getattr(errno, "EDEADLOCK", errno.EDEADLK),
        errno.EDEADLK,
    }
)


def _try_lock_fd(fd: int) -> bool:
    """跨平台非阻塞排他加锁；成功返回 True，锁已被占用返回 False。"""
    if sys.platform != "win32":
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return False
        return True

    saved_pos = os.lseek(fd, 0, os.SEEK_CUR)
    try:
        os.lseek(fd, _WIN_LOCK_OFFSET, os.SEEK_SET)
        try:
            msvcrt.locking(fd, msvcrt.LK_NBLCK, 1)
        except (BlockingIOError, PermissionError):
            return False
        except OSError as exc:
            if exc.errno in _LOCK_CONTENTION_ERRNOS:
                return False
            raise
        return True
    finally:
        with contextlib.suppress(OSError):
            os.lseek(fd, saved_pos, os.SEEK_SET)


def _unlock_fd(fd: int) -> None:
    """幂等释放文件描述符上的排他锁。"""
    if sys.platform != "win32":
        fcntl.flock(fd, fcntl.LOCK_UN)
        return
    with contextlib.suppress(OSError):
        saved_pos = os.lseek(fd, 0, os.SEEK_CUR)
        try:
            os.lseek(fd, _WIN_LOCK_OFFSET, os.SEEK_SET)
            msvcrt.locking(fd, msvcrt.LK_UNLCK, 1)
        finally:
            with contextlib.suppress(OSError):
                os.lseek(fd, saved_pos, os.SEEK_SET)


def _write_at_zero(fd: int, payload: bytes) -> None:
    """在不替换文件 inode 的前提下截断并从偏移 0 写入身份载荷。"""
    os.ftruncate(fd, 0)
    if sys.platform != "win32":
        os.pwrite(fd, payload, 0)
        return
    os.lseek(fd, 0, os.SEEK_SET)
    view = memoryview(payload)
    written = 0
    while written < len(view):
        written += os.write(fd, view[written:])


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


def _acquire_fd_lock(fd: int, path: Path) -> None:
    if not _try_lock_fd(fd):
        raise InstanceLockedError(path, InstanceLock.read_identity(path))


class InstanceLock:
    """常驻进程的实例锁：进程存活期间持有，进程退出（含强杀）时由内核释放。"""

    def __init__(self, fd: int, identity: LockHolder) -> None:
        self._fd: int | None = fd
        self.identity = identity

    @classmethod
    def acquire(cls, path: Path) -> Self:
        """以 O_RDWR|O_CREAT（0600）打开并加非阻塞排他锁，成功后把新身份写入文件。

        Raises:
            InstanceLockedError: 锁已被持有。
            OSError: 文件无法打开（例如 PermissionError），原样抛出。
        """
        flags = os.O_RDWR | os.O_CREAT | getattr(os, "O_BINARY", 0)
        fd = os.open(path, flags, 0o600)
        try:
            _acquire_fd_lock(fd, path)
            identity = LockHolder(pid=os.getpid(), instance_id=secrets.token_hex(16), started_at=datetime.now(UTC))
            # 截断后写入，不用临时文件加 rename：rename 会换掉被锁的文件实体。
            _write_at_zero(fd, (identity.model_dump_json() + "\n").encode("utf-8"))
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
        flags = os.O_RDONLY | getattr(os, "O_BINARY", 0)
        try:
            fd = os.open(path, flags)
        except FileNotFoundError:
            return True
        try:
            if not _try_lock_fd(fd):
                return False
            _unlock_fd(fd)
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
                _unlock_fd(fd)
            finally:
                os.close(fd)
