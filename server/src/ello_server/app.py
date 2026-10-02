"""进程入口：按子命令分派给 exec、serve 与启动器。"""

import sys

from ello_server import __version__


def main() -> None:
    """`exec` 执行一轮输入；`serve` 运行 Server；`daemon` 确保本机 daemon 在运行；其他情况打印用法。"""
    # 按需导入：启动器不加载协议层与传输层，冷启动更快。
    command, argv = sys.argv[1:2], sys.argv[2:]
    if command == ["exec"]:
        from ello_server.cli import main as exec_main

        sys.exit(exec_main(argv))
    if command == ["serve"]:
        from ello_server.cli.serve import serve_main

        sys.exit(serve_main(argv))
    if command == ["daemon"]:
        from ello_server.daemon import main as daemon_main

        sys.exit(daemon_main(argv))
    print(f"ello-server {__version__}\nusage: ello-server exec|serve|daemon ...", file=sys.stderr)
    sys.exit(2)
