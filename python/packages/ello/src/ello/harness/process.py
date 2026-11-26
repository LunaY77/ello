"""核对启动环境和进程组身份后回收已登记的分派进程。"""

import asyncio
import os
import shutil
import sys
from pathlib import Path

import psutil
from loguru import logger

from ello_agent.environment import stop_process_group


def _verify_executable(proc: psutil.Process, binary: str, path: str | None) -> str | None:
    try:
        exe = proc.exe()
    except psutil.AccessDenied:
        return "无法读取进程可执行文件路径"
    target = shutil.which(binary, path=path)
    if not target:
        return "找不到配置的分派命令"
    expected = Path(target).resolve()
    if expected == Path(exe).resolve():
        return None
    if not expected.is_file():
        return "分派命令不是普通文件"
    # shebang 命令的可执行文件是解释器；身份由启动环境内的唯一运行编号确认。
    with expected.open("rb") as f:
        if f.read(2) != b"#!":
            return "可执行文件不符"
    return None


def _mismatch(pid: int, binary: str, path: str | None, run_id: str) -> tuple[str | None, float | None]:
    if os.getpgid(pid) != pid or os.getsid(pid) != pid:
        return "不是独立进程组和会话的组长", None
    proc = psutil.Process(pid)
    try:
        env = proc.environ()
    except psutil.AccessDenied:
        return "启动环境不可见，无法校验运行编号", None
    if env.get("ELLO_RUN_ID") != run_id:
        reason = "无法校验运行编号（启动环境为空或被系统隐藏）" if not env else "启动环境中的运行编号不符"
        return reason, None
    if sys.platform != "darwin":
        exe_reason = _verify_executable(proc, binary, path)
        if exe_reason is not None:
            return exe_reason, None
    return None, proc.create_time()


async def stop_orphan(pid: int | None, binary: str, *, path: str | None, run_id: str) -> None:
    """只终止能够确认属于本次运行的独立进程组。"""
    if not pid or pid <= 1:
        return
    try:
        reason, create_time = await asyncio.to_thread(_mismatch, pid, binary, path, run_id)
        if reason is None:
            logger.debug(
                "核验孤儿进程通过 (run_id={}, pid={}, create_time={})，开始回收进程组",
                run_id,
                pid,
                create_time,
            )
            await stop_process_group(pid, 10)
            return
    except (ProcessLookupError, psutil.NoSuchProcess):
        return
    except (OSError, ValueError, psutil.Error) as exc:
        reason = str(exc)
    logger.warning("运行 {} 的 PID {} 未回收：{}", run_id, pid, reason)
