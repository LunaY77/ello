"""只回收仍在执行配置中可执行文件的已登记进程。"""

import asyncio
import ctypes
import os
import shutil
import signal
import sys
from pathlib import Path


def _executable(pid: int) -> Path | None:
    if sys.platform == "darwin":
        buf = ctypes.create_string_buffer(4096)
        if ctypes.CDLL("/usr/lib/libproc.dylib").proc_pidpath(pid, buf, len(buf)) > 0:
            return Path(os.fsdecode(buf.value)).resolve()
    elif sys.platform.startswith("linux"):
        try:
            return Path(os.readlink(f"/proc/{pid}/exe")).resolve()
        except OSError:
            pass
    return None


async def stop_orphan(pid: int | None, binary: str, *, path: str | None) -> None:
    target = shutil.which(binary, path=path)
    if not pid or pid <= 1 or not target:
        return
    expected = Path(target).resolve()
    try:
        if _executable(pid) != expected:
            return
        os.kill(pid, signal.SIGTERM)
        async with asyncio.timeout(10):
            while _executable(pid) == expected:
                await asyncio.sleep(0.1)
    except TimeoutError:
        if _executable(pid) == expected:
            try:
                os.kill(pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
    except ProcessLookupError:
        pass
