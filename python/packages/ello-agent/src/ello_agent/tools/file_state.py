"""同一 Agent 内文件工具共享的读取状态：按预解析 real_path 归一并同时校验 mtime 与 sha256（事件循环零同步 IO）。"""

import hashlib
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path

from ello_agent.environment import EntryInfo
from ello_agent.errors import ToolError


@dataclass(frozen=True)
class _FileFingerprint:
    modified_time: datetime
    sha256: str | None = None


def _key_for(info: EntryInfo) -> Path:
    return info.real_path if info.real_path is not None else info.path


def _digest_content(content: str | bytes | None) -> str | None:
    if content is None:
        return None
    raw = content.encode("utf-8") if isinstance(content, str) else content
    return hashlib.sha256(raw).hexdigest()


class FileReadState:
    """记录 read 过的文件及其修改时间与内容哈希，防止模型基于过期内容覆盖文件。"""

    def __init__(self, versions: dict[str, str] | None = None) -> None:
        self._seen: dict[Path, _FileFingerprint] = {
            Path(path): _FileFingerprint(datetime.fromisoformat(stamp)) for path, stamp in (versions or {}).items()
        }

    def snapshot(self, path: Path) -> dict[str, str]:
        """仅导出目标文件最后读取的版本，不执行同步文件 IO。"""
        version = self._seen.get(path)
        return {str(path): version.modified_time.isoformat()} if version else {}

    def record(self, info: EntryInfo, *, content: str | bytes | None = None) -> None:
        """记录文件当前的修改时间与内容 sha256；read、write、edit 成功后调用。"""
        fp = _FileFingerprint(modified_time=info.modified_time, sha256=_digest_content(content))
        key = _key_for(info)
        self._seen[key] = fp
        if info.path != key:
            self._seen[info.path] = fp

    def check(self, info: EntryInfo, display: str, *, content: str | bytes | None = None) -> None:
        """要求文件读取过且之后未被修改（校验预解析 real_path、mtime 与可选 sha256）。

        Raises:
            ToolError: 文件没有读取过，或读取后已被修改。
        """
        seen = self._seen.get(_key_for(info)) or self._seen.get(info.path)
        if seen is None:
            raise ToolError(f"{display} exists but has not been read. Read it first before overwriting.")
        if seen.modified_time != info.modified_time:
            raise ToolError(f"{display} has been modified since it was last read. Read it again before overwriting.")
        if seen.sha256 is not None and content is not None and seen.sha256 != _digest_content(content):
            raise ToolError(f"{display} content hash changed since it was last read. Read it again before overwriting.")
