"""核对启动环境和进程组身份后回收已登记的委派进程。"""

import asyncio
import ctypes
import os
import shutil
import sys
from pathlib import Path

from loguru import logger

from ello_agent.environment import stop_process_group


def _darwin_env(pid: int) -> list[bytes] | None:
    # KERN_PROCARGS2：argc、程序路径、补零、argc 个 argv，然后才是环境。ps 的文本会混淆参数与环境。
    mib = (ctypes.c_int * 3)(1, 49, pid)
    buf = ctypes.create_string_buffer(os.sysconf("SC_ARG_MAX"))
    size = ctypes.c_size_t(len(buf))
    if ctypes.CDLL(None, use_errno=True).sysctl(mib, 3, buf, ctypes.byref(size), None, 0) != 0:
        errno = ctypes.get_errno()
        raise OSError(errno, os.strerror(errno))
    data = buf.raw[: size.value]
    argc = int.from_bytes(data[:4], sys.byteorder, signed=True)
    executable, _, args = data[4:].partition(b"\0")
    if not executable or not 0 < argc <= len(args):
        raise ValueError("无法解析进程参数")
    fields = args.lstrip(b"\0").split(b"\0", argc)
    if len(fields) != argc + 1:
        raise ValueError("进程参数不完整")
    tail = fields[-1]
    if not tail:
        # 平台签名的程序可能只返回到最后一个 argv 的终止符。单凭空列表不能认定是系统隐藏。
        flags = ctypes.c_uint32()
        if ctypes.CDLL(None).csops(pid, 0, ctypes.byref(flags), ctypes.sizeof(flags)) == 0 and flags.value & 0x4000000:
            return None  # CS_OPS_STATUS / CS_PLATFORM_BINARY
        raise ValueError("无法确认系统是否隐藏启动环境")
    # 即使环境为空，完整返回仍有结束空项，之后可能有 dyld 数据。
    entries = tail.split(b"\0")[:-1]
    if b"" not in entries:
        raise ValueError("启动环境不完整")
    return entries[: entries.index(b"")]


def _darwin_mismatch(pid: int, binary: str, path: str | None, run_id: str) -> str | None:
    env = _darwin_env(pid)
    if env is not None:
        return None if os.fsencode(f"ELLO_RUN_ID={run_id}") in env else "启动环境中的运行编号不符"
    target = shutil.which(binary, path=path)
    buf = ctypes.create_string_buffer(4096)
    if target and ctypes.CDLL("/usr/lib/libproc.dylib").proc_pidpath(pid, buf, len(buf)) > 0:
        if Path(os.fsdecode(buf.value)).resolve() == Path(target).resolve():
            return None
    return "系统隐藏启动环境，可执行文件路径无法确认或不符"


def _mismatch(pid: int, binary: str, path: str | None, run_id: str) -> str | None:
    if os.getpgid(pid) != pid or os.getsid(pid) != pid:
        return "不是独立进程组和会话的组长"
    if sys.platform == "darwin":
        return _darwin_mismatch(pid, binary, path, run_id)
    elif sys.platform.startswith("linux"):
        proc = Path(f"/proc/{pid}")
        env = (proc / "environ").read_bytes().split(b"\0")
        exe = os.fsencode(os.readlink(proc / "exe"))
    else:
        return "平台不支持读取启动环境"
    if os.fsencode(f"ELLO_RUN_ID={run_id}") not in env:
        return "启动环境不可见或运行编号不符"
    target = shutil.which(binary, path=path)
    if not target:
        return "找不到配置的委派命令"
    expected = Path(target).resolve()
    if expected != Path(os.fsdecode(exe)).resolve():
        if not expected.is_file():
            return "委派命令不是普通文件"
        # shebang 命令的可执行文件是解释器；身份由启动环境内的唯一运行编号确认。
        with expected.open("rb") as f:
            if f.read(2) != b"#!":
                return "可执行文件不符"
    return None


async def stop_orphan(pid: int | None, binary: str, *, path: str | None, run_id: str) -> None:
    """只终止能够确认属于本次运行的独立进程组。"""
    if not pid or pid <= 1:
        return
    try:
        reason = await asyncio.to_thread(_mismatch, pid, binary, path, run_id)
        if reason is None:
            await stop_process_group(pid, 10)
            return
    except ProcessLookupError:
        return
    except (OSError, ValueError) as e:
        reason = str(e)
    logger.warning("运行 {} 的 PID {} 未回收：{}", run_id, pid, reason)
