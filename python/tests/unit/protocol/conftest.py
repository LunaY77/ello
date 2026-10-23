"""协议测试的 fixture：真实 Engine 与 ProtocolServer，脚本模型由测试控制。"""

from collections.abc import AsyncIterator, Callable
from pathlib import Path

import pytest

from ello.devtools.scenarios import Rig, rig
from ello_agent.errors import ModelConfigError
from ello_agent.messages import JsonObject
from ello_agent.models import ResolvedModel, ScriptedCompletion, ScriptInfo

type Reply = Callable[[list[JsonObject], ScriptInfo], AsyncIterator[str | JsonObject]]


class Models:
    """primary 的回复由测试替换；auxiliary 未配置。"""

    def __init__(self) -> None:
        async def answer(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
            yield "done"

        self.reply: Reply = answer

    def resolve(self, ref: str) -> ResolvedModel:
        if ref != "primary":
            raise ModelConfigError(f"Model {ref} is not configured")

        async def stream(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
            async for chunk in self.reply(messages, info):
                yield chunk

        return ScriptedCompletion(stream).resolved()


@pytest.fixture
def models() -> Models:
    return Models()


@pytest.fixture
async def server(tmp_path: Path, models: Models) -> AsyncIterator[Rig]:
    async with rig(tmp_path, models) as built:
        yield built
