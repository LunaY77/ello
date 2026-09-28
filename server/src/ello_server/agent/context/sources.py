"""MessageSource：参与模型请求组装的上下文来源。"""

from collections.abc import Sequence
from dataclasses import dataclass
from typing import Protocol

from pydantic_ai.messages import ModelMessage, ModelRequestPart, SystemPromptPart

Contribution = ModelMessage | ModelRequestPart


@dataclass(frozen=True)
class ContextBuildRequest:
    """一次上下文构建时的历史位置。"""

    history_length: int


class MessageSource(Protocol):
    """贡献系统指令、消息片段或完整消息；如何合并由 ContextManager 决定。"""

    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]:
        """返回本次模型请求的贡献，不得修改历史。"""
        ...


@dataclass(frozen=True)
class SystemPromptSource:
    """每次请求都提供的固定系统指令。"""

    prompt: str

    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]:
        """提示词为空时不贡献任何内容。"""
        return (SystemPromptPart(self.prompt),) if self.prompt else ()
