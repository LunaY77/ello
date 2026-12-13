"""跨平台非阻塞文件排他锁原语，供会话 JSONL / DAG v4 存储共用。

- POSIX：使用 `fcntl.flock(fd, LOCK_EX | LOCK_NB)` 顾问锁，随文件关闭或进程崩溃由内核自动释放。
- Windows：使用 `msvcrt.locking(fd, LK_NBLCK, 1)` 在高偏移哨兵字节（`0x4000_0000`）加 1 字节排他锁，
  既保证跨进程/同进程多句柄互斥且随进程崩溃自动释放，又不阻塞并发只读方读取 `[0, EOF)` 的真实内容，
  也不会扩张文件实际长度。
"""

import contextlib
import errno
import os
import sys
from pathlib import Path
from typing import BinaryIO, Final

if sys.platform == "win32":
    import msvcrt
else:
    import fcntl

# Windows 字节范围锁哨兵偏移（1 GiB）：落在正常文件数据区之外，避免强制锁阻塞并发读取 [0, EOF)。
_WIN_LOCK_OFFSET: Final[int] = 0x4000_0000
_LOCK_CONTENTION_ERRNOS: Final[frozenset[int]] = frozenset(
    {
        errno.EACCES,
        errno.EAGAIN,
        getattr(errno, "EDEADLOCK", errno.EDEADLK),
        errno.EDEADLK,
    }
)


def try_lock_fd(fd: int) -> bool:
    """尝试对文件描述符加非阻塞排他锁；成功返回 True，已被占用返回 False，其他 OS 错误原样抛出。"""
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


def unlock_fd(fd: int) -> None:
    """幂等释放由 `try_lock_fd` 获取的文件锁。"""
    if sys.platform != "win32":
        with contextlib.suppress(OSError):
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


def is_same_file_identity(file: BinaryIO, path: Path) -> bool:
    """校验已打开句柄仍指向磁盘上的同一文件实体（未被删除或替换）。"""
    fstat = os.fstat(file.fileno())
    try:
        pstat = path.stat()
    except FileNotFoundError:
        return False
    return fstat.st_nlink != 0 and (fstat.st_dev, fstat.st_ino) == (pstat.st_dev, pstat.st_ino)
