"""记忆文件的原子替换。"""

import os
import sys
import time
import uuid
from pathlib import Path


def _replace_atomic(src: Path, dst: Path) -> None:
    if sys.platform != "win32":
        os.replace(src, dst)
        return
    for attempt in range(5):
        try:
            os.replace(src, dst)
        except PermissionError:
            if attempt == 4:
                raise
            time.sleep(0.05 * (attempt + 1))
        else:
            return


def replace_memory_file(target: Path, content: bytes) -> None:
    """完整写入并同步后才替换目标；写入或替换失败时移除临时文件。"""
    tmp = target.parent / f".tmp-{uuid.uuid4().hex}"
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_BINARY", 0)
    fd = os.open(tmp, flags, 0o600)
    try:
        try:
            remaining = memoryview(content)
            while remaining:
                written = os.write(fd, remaining)
                if written == 0:
                    raise OSError("Incomplete memory file write")
                remaining = remaining[written:]
            os.fsync(fd)
        finally:
            os.close(fd)
        _replace_atomic(tmp, target)
    except BaseException:
        tmp.unlink(missing_ok=True)
        raise
