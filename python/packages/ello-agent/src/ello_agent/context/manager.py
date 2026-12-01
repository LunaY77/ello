"""追加式对话历史，以及每次模型请求的上下文视图。

有 compaction checkpoint 时，视图为“摘要 + 近期原始消息”；裁剪水位之前的大工具结果在视图中截断，
模型不接受图片时图片换成占位文本。原始历史从不删除或改写。
"""

from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING

from ello_agent.errors import CompactionError
from ello_agent.images import omit_images
from ello_agent.messages import (
    BrowserPageRefPart,
    ComputerSnapshotRefPart,
    Message,
    is_snapshot_part,
    render_message_parts,
)

from .checkpoint import Checkpoint
from .log import MessageLog
from .pruning import prune_message, prune_snapshots
from .sources import ContextBuildRequest, MessageSource

if TYPE_CHECKING:
    from .compaction import CompactionPolicy, Compactor, FileRole, SummaryRequest


class ContextManager:
    """保存 Agent 的完整历史、最新 checkpoint 和裁剪水位；消息一旦追加就不再修改。

    有 MessageLog 时，每条新追加的消息、checkpoint 和水位前移同步写入日志；`history`、
    `checkpoint` 与 `pruned_before` 是恢复出的已持久化状态，不再写入。`image_input` 为 False
    时视图中的图片换成占位文本。
    """

    def __init__(
        self,
        sources: Sequence[MessageSource] = (),
        *,
        log: MessageLog | None = None,
        history: Sequence[Message] = (),
        checkpoint: Checkpoint | None = None,
        pruned_before: int = 0,
        image_input: bool = True,
    ) -> None:
        self._sources = tuple(sources)
        self._log = log
        self._history: list[Message] = list(history)
        self._checkpoint = checkpoint
        self._pruned_before = pruned_before
        self._view_changed_at = len(self._history) if checkpoint or pruned_before else 0
        self.image_input = image_input
        self._compactor: Compactor | None = None

    @property
    def compactor(self) -> "Compactor":
        """上下文归属的 Compactor；未装配时抛出 CompactionError。"""
        if self._compactor is None:
            raise CompactionError("Compactor is not configured on this ContextManager")
        return self._compactor

    def configure_compaction(
        self,
        request: "SummaryRequest",
        policy: "CompactionPolicy",
        *,
        threshold: int | None,
        cwd: Path | None,
        file_roles: Mapping[str, "FileRole"] | None = None,
    ) -> "Compactor":
        """在当前 ContextManager 下装配 Compactor。"""
        from .compaction import Compactor

        self._compactor = Compactor(self, request, policy, threshold=threshold, cwd=cwd, file_roles=file_roles)
        return self._compactor

    def retarget_compaction(self, threshold: int | None) -> None:
        """模型切换后更新自动压缩阈值。"""
        if self._compactor is not None:
            self._compactor.retarget(threshold)

    @property
    def history(self) -> tuple[Message, ...]:
        """已追加的全部消息。"""
        return tuple(self._history)

    @property
    def last_checkpoint(self) -> Checkpoint | None:
        """最新的 checkpoint；只有它影响视图。"""
        return self._checkpoint

    @property
    def pruned_before(self) -> int:
        """裁剪水位：历史索引小于它的消息中的工具结果在视图中被截断。"""
        return self._pruned_before

    @property
    def view_changed_at(self) -> int:
        """最近一次 checkpoint 或裁剪改变视图时的历史长度；此前的模型响应用量不再反映当前视图。"""
        return self._view_changed_at

    def append(self, message: Message) -> None:
        """在历史末尾追加一条完整消息，并写入 MessageLog。"""
        if self._log is not None:
            self._log.append(message)
        self._history.append(message)

    def checkpoint(self, checkpoint: Checkpoint) -> None:
        """保存 checkpoint 并写入 MessageLog；之后的视图使用摘要加近期原始消息。"""
        if self._log is not None:
            self._log.append_compaction(checkpoint)
        self._checkpoint = checkpoint
        self._view_changed_at = len(self._history)

    def prune(self, before: int) -> None:
        """把裁剪水位前移到 `before` 并写入 MessageLog。

        Raises:
            ValueError: `before` 不大于当前水位或超过历史长度。
        """
        if not self._pruned_before < before <= len(self._history):
            raise ValueError(f"Prune mark {before} must be in ({self._pruned_before}, {len(self._history)}]")
        if self._log is not None:
            self._log.append_prune(before)
        self._pruned_before = before
        self._view_changed_at = len(self._history)

    async def sync(self) -> None:
        """把已写入 MessageLog 的记录落盘；没有日志时什么也不做。"""
        if self._log is not None:
            await self._log.sync()

    async def build(self, *, omit: int = 0) -> list[Message]:
        """组装一次模型请求：合并后的系统指令（一条 system 消息）、历史视图，再接上来源贡献的其他消息。

        `omit` 从视图的原始消息开头再省略若干条，只用于摘要请求超限时的兜底重试。
        """
        request = ContextBuildRequest(len(self._history))
        system: list[str] = []
        extra: list[Message] = []
        for source in self._sources:
            for item in await source.contribute(request):
                if isinstance(item, str):
                    system.append(item)
                else:
                    extra.append(item)
        head = [Message.system("\n\n".join(system))] if system else []
        return [*head, *self._view(omit), *extra]

    def _view(self, omit: int) -> list[Message]:
        start = (self._checkpoint.first_kept if self._checkpoint else 0) + omit
        latest_browser, latest_computer = _latest_snapshot_indices(self._history, start)
        pruned = [prune_message(message) for message in self._history[start : self._pruned_before]]
        tail_start = max(start, self._pruned_before)
        recent = [
            prune_snapshots(
                message,
                prune_browser=latest_browser is not None and index < latest_browser,
                prune_computer=latest_computer is not None and index < latest_computer,
            )
            for index, message in enumerate(self._history[tail_start:], start=tail_start)
        ]
        head = [Message.user(self._checkpoint.render())] if self._checkpoint else []
        rendered = [render_message_parts(message) for message in (*head, *pruned, *recent)]
        return rendered if self.image_input else [omit_images(message) for message in rendered]


def _latest_snapshot_indices(history: Sequence[Message], start: int) -> tuple[int | None, int | None]:
    """定位活跃历史中最近一次浏览器快照与桌面快照所在下标，使更早快照自动折叠为单行摘要。"""
    latest_browser: int | None = None
    latest_computer: int | None = None
    for index in range(start, len(history)):
        content = history[index].content
        if not isinstance(content, list):
            continue
        for part in content:
            if isinstance(part, BrowserPageRefPart) and is_snapshot_part(part):
                latest_browser = index
            elif isinstance(part, ComputerSnapshotRefPart) and is_snapshot_part(part):
                latest_computer = index
    return latest_browser, latest_computer
