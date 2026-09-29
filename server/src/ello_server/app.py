"""进程入口：`ello-server exec` 分派给 cli；daemon transport 尚未实现。"""

import sys

from ello_server import __version__
from ello_server.cli import main as exec_main


def main() -> None:
    """`exec` 子命令执行一轮输入；其他情况打印版本。

    TODO(phase-3)：daemon 启动与 transport。
    """
    if sys.argv[1:2] == ["exec"]:
        sys.exit(exec_main(sys.argv[2:]))
    print(f'ello-server {__version__}: use `ello-server exec "<prompt>"`; daemon transport not implemented')
