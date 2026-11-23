"""只回收仍在执行配置中可执行文件的已登记进程。"""

import ctypes
import os
import shutil
import sys
from pathlib import Path

from ello_agent.environment import stop_process_group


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
        if _executable(pid) == expected and os.getpgid(pid) == pid and os.getsid(pid) == pid:
            await stop_process_group(pid, 10)
    except ProcessLookupError:
        pass
