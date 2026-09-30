"""同一 Agent 内文件工具共享的读取状态。"""

from datetime import datetime
from pathlib import Path

from ello_server.environment import EntryInfo
from ello_server.errors import ToolError


class FileReadState:
    """记录 read 过的文件及其修改时间，防止模型基于过期内容覆盖文件。"""

    def __init__(self) -> None:
        self._seen: dict[Path, datetime] = {}

    def record(self, info: EntryInfo) -> None:
        """记录文件当前的修改时间；read、write、edit 成功后调用。"""
        self._seen[info.path] = info.modified_time

    def check(self, info: EntryInfo, display: str) -> None:
        """要求文件读取过且之后未被修改。

        Raises:
            ToolError: 文件没有读取过，或读取后已被修改。
        """
        seen = self._seen.get(info.path)
        if seen is None:
            raise ToolError(f"{display} exists but has not been read. Read it first before overwriting.")
        if seen != info.modified_time:
            raise ToolError(f"{display} has been modified since it was last read. Read it again before overwriting.")
