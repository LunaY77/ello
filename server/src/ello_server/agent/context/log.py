"""MessageLog 端口：Agent 追加进历史的每条消息的持久化出口（ADR-0020）。"""

from typing import Protocol

from pydantic_ai.messages import ModelMessage

from .checkpoint import Checkpoint


class MessageLog(Protocol):
    """追加式消息日志；具体实现由 Session 提供。"""

    def append(self, message: ModelMessage) -> None:
        """同步写入一条消息并 flush；失败直接抛出。"""
        ...

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        """同步写入一个 compaction checkpoint 并 flush；失败直接抛出。"""
        ...

    def append_prune(self, before: int) -> None:
        """同步写入一次裁剪水位前移并 flush；失败直接抛出。"""
        ...

    async def sync(self) -> None:
        """把已写入的数据 fsync 到磁盘。"""
        ...
