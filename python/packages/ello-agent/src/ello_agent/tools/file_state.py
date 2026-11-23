"""同一 Agent 内文件工具共享的读取状态。"""

from datetime import datetime
from pathlib import Path

from ello_agent.environment import EntryInfo
from ello_agent.errors import ToolError


class FileReadState:
    """记录 read 过的文件及其修改时间，防止模型基于过期内容覆盖文件。"""

    def __init__(self, versions: dict[str, str] | None = None) -> None:
        self._seen = {Path(path): datetime.fromisoformat(stamp) for path, stamp in (versions or {}).items()}

    def snapshot(self, path: Path) -> dict[str, str]:
        """仅导出目标文件最后读取的版本，不重新读取文件。"""
        version = self._seen.get(path)
        return {str(path): version.isoformat()} if version else {}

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
