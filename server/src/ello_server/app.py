"""进程入口；daemon transport 尚未实现。"""

from ello_server import __version__


def main() -> None:
    """打印版本；daemon 与 transport 属于后续阶段。"""
    print(f"ello-server {__version__}: agent runtime available, daemon transport not implemented")
