"""工具执行所在的环境端口；本阶段只暴露执行目录。"""

from pathlib import Path
from typing import Protocol


class Environment(Protocol):
    """工具读取文件、运行命令时所在的执行环境。"""

    @property
    def cwd(self) -> Path:
        """执行目录。"""
        ...
