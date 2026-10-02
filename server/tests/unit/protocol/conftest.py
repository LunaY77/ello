"""协议测试的 fixture：真实 Engine 与 ProtocolServer，FunctionModel 由测试控制。"""

from collections.abc import AsyncIterator, Callable
from pathlib import Path

import pytest
from pydantic_ai.messages import ModelMessage, ModelResponse, TextPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCalls, FunctionModel

from ello_server.devtools.scenarios import Rig, rig
from ello_server.errors import ModelConfigError
from ello_server.models import ResolvedModel

type Reply = Callable[[list[ModelMessage], AgentInfo], AsyncIterator[str | DeltaToolCalls]]


class Models:
    """primary 的回复由测试替换；auxiliary 未配置。"""

    def __init__(self) -> None:
        async def answer(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
            yield "done"

        self.reply: Reply = answer

    def resolve(self, ref: str) -> ResolvedModel:
        if ref != "primary":
            raise ModelConfigError(f"Model {ref} is not configured")

        async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
            async for chunk in self.reply(messages, info):
                yield chunk

        async def function(messages: list[ModelMessage], info: AgentInfo) -> ModelResponse:
            return ModelResponse(parts=[TextPart("title")])

        return ResolvedModel(FunctionModel(function=function, stream_function=stream))


@pytest.fixture
def models() -> Models:
    return Models()


@pytest.fixture
async def server(tmp_path: Path, models: Models) -> AsyncIterator[Rig]:
    async with rig(tmp_path, models) as built:
        yield built
