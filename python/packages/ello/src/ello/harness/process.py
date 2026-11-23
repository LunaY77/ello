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


async def stop_orphan(pid: int | None, binary: str, *, path: str | None, run_id: str) -> None:
    target = shutil.which(binary, path=path)
    if not pid or pid <= 1 or not target:
        return
    expected = Path(target).resolve()
    try:
        if _executable(pid) != expected or os.getpgid(pid) != pid or os.getsid(pid) != pid:
            return
        if sys.platform.startswith("linux"):
            # 重启后 PID、程序和进程组都可能相同；再核对子进程启动时注入的唯一运行标识。
            try:
                entries = Path(f"/proc/{pid}/environ").read_bytes().split(b"\0")
            except OSError:
                return
            if os.fsencode(f"ELLO_RUN_ID={run_id}") not in entries:
                return
        await stop_process_group(pid, 10)
    except ProcessLookupError:
        pass
