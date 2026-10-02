"""run/ 目录与 socket 路径的准备。"""

import os
import stat
from pathlib import Path

MAX_SOCKET_PATH = 103
"""socket 路径编码后的字节上限：macOS 的 sun_path 为 104 字节，含结尾 NUL。"""


def prepare_run_dir(run: Path) -> None:
    """创建 run/（0700）；已存在时要求是当前用户拥有的真实目录，权限不是 0700 时改为 0700。

    Raises:
        PermissionError: run/ 是符号链接、不是目录、或属主不是当前有效用户；消息含路径与属主 uid。
    """
    run.parent.mkdir(parents=True, exist_ok=True)
    try:
        run.mkdir(mode=0o700)
    except FileExistsError:
        pass
    info = os.lstat(run)
    if stat.S_ISLNK(info.st_mode):
        raise PermissionError(f"{run} is a symbolic link; refusing to use it")
    if not stat.S_ISDIR(info.st_mode):
        raise PermissionError(f"{run} is not a directory")
    if info.st_uid != os.geteuid():
        raise PermissionError(f"{run} is owned by uid {info.st_uid}, not the current user (uid {os.geteuid()})")
    if stat.S_IMODE(info.st_mode) != 0o700:
        os.chmod(run, 0o700)


def prepare_socket_path(socket: Path) -> None:
    """在持有实例锁的前提下清理 socket 路径：残留的 socket 文件直接删除。

    Raises:
        ValueError: 路径编码后超过 103 字节；消息给出长度和建议。
        FileExistsError: 路径存在但不是 socket；不删除。
    """
    size = len(os.fsencode(socket))
    if size > MAX_SOCKET_PATH:
        raise ValueError(
            f"socket path {socket} is {size} bytes, longer than the {MAX_SOCKET_PATH}-byte limit; "
            "use a shorter ELLO_HOME"
        )
    try:
        info = os.lstat(socket)
    except FileNotFoundError:
        return
    if not stat.S_ISSOCK(info.st_mode):
        kind = "directory" if stat.S_ISDIR(info.st_mode) else "file"
        raise FileExistsError(f"{socket} exists and is a {kind}, not a socket; remove it and retry")
    socket.unlink()
