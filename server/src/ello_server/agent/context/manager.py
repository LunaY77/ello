"""追加式对话历史，以及每次模型请求的上下文视图。

TODO(compaction)：compact/restore 等 compaction 专项设计确定后再实现，届时 build 使用
checkpoint 加近期消息，原始历史保持不变。
"""

from collections.abc import Sequence

from pydantic_ai.messages import ModelMessage, ModelRequest, ModelResponse, SystemPromptPart

from .log import MessageLog
from .sources import ContextBuildRequest, MessageSource


class ContextManager:
    """保存 Agent 的完整历史；消息一旦追加就不再修改。

    有 MessageLog 时，每条新追加的消息同步写入日志；`history` 是恢复出的已持久化历史，不再写入。
    """

    def __init__(
        self,
        sources: Sequence[MessageSource] = (),
        *,
        log: MessageLog | None = None,
        history: Sequence[ModelMessage] = (),
    ) -> None:
        self._sources = tuple(sources)
        self._log = log
        self._history: list[ModelMessage] = list(history)

    @property
    def history(self) -> tuple[ModelMessage, ...]:
        """已追加的全部消息。"""
        return tuple(self._history)

    def append(self, message: ModelMessage) -> None:
        """在历史末尾追加一条完整消息，并写入 MessageLog。"""
        if self._log is not None:
            self._log.append(message)
        self._history.append(message)

    async def sync(self) -> None:
        """把已写入 MessageLog 的消息落盘；没有日志时什么也不做。"""
        if self._log is not None:
            await self._log.sync()

    async def build(self) -> list[ModelMessage]:
        """组装一次模型请求：合并后的系统指令、历史，再接上来源贡献的其他内容。"""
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
        return [*head, *self._history, *extra]
