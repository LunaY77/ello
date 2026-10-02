"""本机 profile 的进程层：实例锁、run/ 与 socket 路径、停止请求，以及启动器 `ello-server daemon`。"""

from .lock import DaemonIdentity, InstanceLock, InstanceLockedError
from .paths import prepare_run_dir, prepare_socket_path
from .shutdown import SIGNAL_DRAIN_TIMEOUT, ShutdownController, ShutdownMode
from .start import main

__all__ = [
    "SIGNAL_DRAIN_TIMEOUT",
    "DaemonIdentity",
    "InstanceLock",
    "InstanceLockedError",
    "ShutdownController",
    "ShutdownMode",
    "main",
    "prepare_run_dir",
    "prepare_socket_path",
]
