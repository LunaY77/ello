"""记忆文件的原子替换。"""

import os
import uuid
from pathlib import Path


def replace_memory_file(target: Path, content: bytes) -> None:
    """完整写入并同步后才替换目标；写入或替换失败时移除临时文件。"""
    tmp = target.parent / f".tmp-{uuid.uuid4().hex}"
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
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
        os.replace(tmp, target)
    except BaseException:
        tmp.unlink(missing_ok=True)
        raise
