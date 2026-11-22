"""自动标题：输入文本的选取、规范化，以及经 auxiliary 模型生成。"""

from collections.abc import AsyncIterator

import pytest

from ello.title import generate_title, normalize_title, title_text
from ello_agent import AgentRuntime
from ello_agent.errors import ModelConfigError
from ello_agent.images import image_part
from ello_agent.messages import JsonObject, Message
from ello_agent.models import ScriptInfo
from tests.support import Models, Reply, png


def answer(text: str) -> Reply:
    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
        yield text

    return reply


def test_title_text_joins_user_text_and_skips_images() -> None:
    messages = [
        Message.user("  fix the login  "),
        Message(chat={"role": "assistant", "content": "ok"}),
        Message.user([image_part(png(2, 2), "image/png")]),
        Message.user("x" * 2000),
    ]
    text = title_text(messages)
    assert text.startswith("fix the login  \n\nxxx") and len(text) == 1000  # 只去掉整体的首尾空白
    assert title_text([Message.user([image_part(png(2, 2), "image/png")])]) == ""


def test_normalize_title_strips_quotes_and_collapses_whitespace() -> None:
    assert normalize_title('  "Fix   login\nform"  ') == "Fix login form"
    assert normalize_title("`  `") == ""
    assert len(normalize_title("word " * 40)) <= 80


async def test_generate_title_asks_the_auxiliary_model() -> None:
    models = Models(replies={"auxiliary": answer('  "Fix   login"  ')})
    title = await generate_title(AgentRuntime(model_resolver=models), "The login form rejects valid passwords")
    assert title == "Fix login"
    assert models.calls == [("auxiliary", ["The login form rejects valid passwords"])]


async def test_generate_title_without_an_auxiliary_model_raises() -> None:
    with pytest.raises(ModelConfigError):
        await generate_title(AgentRuntime(model_resolver=Models()), "anything")


async def test_an_empty_model_title_is_an_error() -> None:
    models = Models(replies={"auxiliary": answer(' "" ')})
    with pytest.raises(ValueError, match="empty title"):
        await generate_title(AgentRuntime(model_resolver=models), "anything")
