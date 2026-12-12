"""追加式对话历史，以及每次模型请求的上下文视图。

有 compaction checkpoint 时，视图为“摘要 + 近期原始消息”；裁剪水位之前的大工具结果在视图中截断，
模型不接受图片时图片换成占位文本。原始历史从不删除或改写。
"""

from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, cast

from ello_agent.errors import CompactionError
from ello_agent.images import omit_images
from ello_agent.messages import (
    BrowserPageRefPart,
    ComputerSnapshotRefPart,
    JsonObject,
    Message,
    is_snapshot_part,
    render_message_parts,
)

from .checkpoint import Checkpoint
from .ledger import WorkingLedger
from .log import MessageLog
from .pruning import prune_message, prune_snapshots
from .sources import ContextBuildRequest, MessageSource

if TYPE_CHECKING:
    from ello_agent.tools import ToolRound

    from .compaction import CompactionPolicy, Compactor, FileRole, SummaryRequest


class ContextManager:
    """保存 Agent 的完整历史、最新 checkpoint、确定性 WorkingLedger 和裁剪水位；消息一旦追加就不再修改。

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
        message_node_ids: Sequence[str] = (),
        image_input: bool = True,
        cwd: Path | None = None,
    ) -> None:
        self._sources = tuple(sources)
        self._log = log
        self._history: list[Message] = list(history)
        if message_node_ids:
            aligned = list(message_node_ids[: len(self._history)])
            if len(aligned) < len(self._history):
                aligned.extend("" for _ in range(len(self._history) - len(aligned)))
            self._message_node_ids: list[str] = aligned
        else:
            self._message_node_ids = [""] * len(self._history)
        self._checkpoint = checkpoint
        self._pruned_before = pruned_before
        self._view_changed_at = len(self._history) if checkpoint or pruned_before else 0
        self.image_input = image_input
        self._cwd = cwd
        self._compactor: Compactor | None = None
        self.ledger = WorkingLedger(
            read_files=checkpoint.read_files if checkpoint else (),
            modified_files=checkpoint.modified_files if checkpoint else (),
        )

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
        tool_specs: Sequence[JsonObject] = (),
    ) -> "Compactor":
        """在当前 ContextManager 下装配 Compactor。"""
        from .compaction import Compactor

        if cwd is not None:
            self._cwd = cwd
        self._compactor = Compactor(
            self,
            request,
            policy,
            threshold=threshold,
            cwd=cwd,
            file_roles=file_roles,
            tool_specs=tool_specs,
        )
        return self._compactor

    def record_tool_round(self, tool_round: "ToolRound") -> None:
        """把本轮真实工具执行结果写入确定性 WorkingLedger。"""
        self.ledger.record_tool_round(tool_round, cwd=self._cwd)

    def node_id_at(self, index: int) -> str | None:
        """返回历史索引 `index` 对应的真实 DAG `node_id`；崩溃修补合成项或无日志时返回 None。"""
        if not 0 <= index < len(self._history):
            return None
        if index < len(self._message_node_ids) and self._message_node_ids[index]:
            return self._message_node_ids[index]
        # 兼容未显式传入 message_node_ids 的场景：仅当活跃项数量与历史长度严格一致时才按索引回退
        log = self._log
        dag_index = getattr(log, "index", None)
        if dag_index is None:
            return None
        getter = getattr(dag_index, "active_item_node_ids", None)
        if not callable(getter):
            return None
        node_ids = getter()
        if isinstance(node_ids, Sequence):
            seq = cast(Sequence[object], node_ids)
            if len(seq) == len(self._history):
                candidate = seq[index]
                return candidate if isinstance(candidate, str) and candidate else None
        return None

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
        """在历史末尾追加一条完整消息，并写入 MessageLog 同步对齐 `node_id`。"""
        node_id = ""
        if self._log is not None:
            self._log.append(message)
            raw_id = getattr(self._log, "active_head_node_id", None) or getattr(self._log, "last_node_id", None)
            if isinstance(raw_id, str):
                node_id = raw_id
        self._history.append(message)
        self._message_node_ids.append(node_id)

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

    async def build(self, *, omit: int = 0, end: int | None = None) -> list[Message]:
        """组装一次模型请求：合并后的系统指令（一条 system 消息）、历史视图，再接上来源贡献的其他消息。

        `omit` 从视图的原始消息开头再省略若干条；`end` 用于压缩时仅截断到 `history[:cut]`，消除与保留原文的重叠。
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
        return [*head, *self._view(omit, end=end), *extra]

    def project_slice(self, start: int, stop: int) -> list[Message]:
        """对历史区间 `history[start:stop]` 应用裁剪、快照折叠、结构化块渲染与图片过滤管线。"""
        bounded_stop = min(stop, len(self._history))
        slice_history = self._history[:bounded_stop]
        latest_browser, latest_computer = _latest_snapshot_indices(slice_history, start)
        prune_end = min(self._pruned_before, bounded_stop)
        pruned = [prune_message(message) for message in slice_history[start:prune_end]]
        tail_start = max(start, prune_end)
        recent = [
            prune_snapshots(
                message,
                prune_browser=latest_browser is not None and index < latest_browser,
                prune_computer=latest_computer is not None and index < latest_computer,
            )
            for index, message in enumerate(slice_history[tail_start:bounded_stop], start=tail_start)
        ]
        rendered = [render_message_parts(message) for message in (*pruned, *recent)]
        return rendered if self.image_input else [omit_images(message) for message in rendered]

    def _view(self, omit: int, *, end: int | None = None) -> list[Message]:
        start = (self._checkpoint.first_kept if self._checkpoint else 0) + omit
        stop = len(self._history) if end is None else min(end, len(self._history))
        body = self.project_slice(start, stop)
        head = [render_message_parts(Message.user(self._checkpoint.render()))] if self._checkpoint else []
        if not self.image_input and head:
            head = [omit_images(message) for message in head]
        return [*head, *body]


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
