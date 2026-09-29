"""追加式对话历史，以及每次模型请求的上下文视图。

有 compaction checkpoint 时，视图为“摘要 + 近期原始消息”；原始历史从不删除或改写。
"""

from collections.abc import Sequence

from pydantic_ai.messages import (
    ModelMessage,
    ModelRequest,
    ModelRequestPart,
    ModelResponse,
    SystemPromptPart,
    UserPromptPart,
)

from .checkpoint import Checkpoint
from .log import MessageLog
from .sources import ContextBuildRequest, MessageSource


class ContextManager:
    """保存 Agent 的完整历史和最新 checkpoint；消息一旦追加就不再修改。

    有 MessageLog 时，每条新追加的消息和 checkpoint 同步写入日志；`history` 与 `checkpoint`
    是恢复出的已持久化状态，不再写入。
    """

    def __init__(
        self,
        sources: Sequence[MessageSource] = (),
        *,
        log: MessageLog | None = None,
        history: Sequence[ModelMessage] = (),
        checkpoint: Checkpoint | None = None,
    ) -> None:
        self._sources = tuple(sources)
        self._log = log
        self._history: list[ModelMessage] = list(history)
        self._checkpoint = checkpoint
        self._compacted_at = len(self._history) if checkpoint else 0

    @property
    def history(self) -> tuple[ModelMessage, ...]:
        """已追加的全部消息。"""
        return tuple(self._history)

    @property
    def last_checkpoint(self) -> Checkpoint | None:
        """最新的 checkpoint；只有它影响视图。"""
        return self._checkpoint

    @property
    def compacted_at(self) -> int:
        """最新 checkpoint 生效时的历史长度；此前的模型响应用量不再反映当前视图。"""
        return self._compacted_at

    def append(self, message: ModelMessage) -> None:
        """在历史末尾追加一条完整消息，并写入 MessageLog。"""
        if self._log is not None:
            self._log.append(message)
        self._history.append(message)

    def checkpoint(self, checkpoint: Checkpoint) -> None:
        """保存 checkpoint 并写入 MessageLog；之后的视图使用摘要加近期原始消息。"""
        if self._log is not None:
            self._log.append_compaction(checkpoint)
        self._checkpoint = checkpoint
        self._compacted_at = len(self._history)

    async def sync(self) -> None:
        """把已写入 MessageLog 的记录落盘；没有日志时什么也不做。"""
        if self._log is not None:
            await self._log.sync()

    async def build(self, *, omit: int = 0) -> list[ModelMessage]:
        """组装一次模型请求：合并后的系统指令、历史视图，再接上来源贡献的其他内容。

        `omit` 从视图的原始消息开头再省略若干条，只用于摘要请求超限时的兜底重试。
        """
        request = ContextBuildRequest(len(self._history))
        system: list[str] = []
        extra: list[ModelMessage] = []
        for source in self._sources:
            for item in await source.contribute(request):
                if isinstance(item, SystemPromptPart):
                    system.append(item.content)
                elif isinstance(item, (ModelRequest, ModelResponse)):
                    extra.append(item)
                else:
                    extra.append(ModelRequest(parts=[item]))
        head = [ModelRequest(parts=[SystemPromptPart("\n\n".join(system))])] if system else []
        return [*head, *self._view(omit), *extra]

    def _view(self, omit: int) -> list[ModelMessage]:
        start = (self._checkpoint.first_kept if self._checkpoint else 0) + omit
        kept = self._history[start:]
        parts: list[ModelRequestPart] = [UserPromptPart(self._checkpoint.render())] if self._checkpoint else []
        if start and not any(_user_parts(message) for message in kept):
            # 切点落在一轮中间时，本轮的用户原话被压缩掉了；放回视图，但不写入历史。
            parts += next((p for m in reversed(self._history[:start]) if (p := _user_parts(m))), [])
        return [ModelRequest(parts=parts), *kept] if parts else kept


def _user_parts(message: ModelMessage) -> list[ModelRequestPart]:
    if not isinstance(message, ModelRequest):
        return []
    return [part for part in message.parts if isinstance(part, UserPromptPart)]
