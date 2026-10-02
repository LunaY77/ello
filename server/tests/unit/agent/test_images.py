"""图片输入：校验、模型能力、视图降级、队列输入、token 估算与下游失败。"""

from collections.abc import AsyncIterator, Sequence
from typing import Any

import pytest
from pydantic_ai.exceptions import ModelHTTPError
from pydantic_ai.messages import (
    AudioUrl,
    BinaryContent,
    CachePoint,
    DocumentUrl,
    ImageUrl,
    ModelMessage,
    ModelRequest,
    TextContent,
    ToolReturnPart,
    UserContent,
    UserPromptPart,
)
from pydantic_ai.models.function import AgentInfo, FunctionModel

from ello_server.agent import AgentDefinition, AgentRuntime, create_agent
from ello_server.agent.context import ContextManager, estimate_tokens
from ello_server.agent.context.tokens import IMAGE_TOKENS
from ello_server.agent.events import RunFailed
from ello_server.agent.images import IMAGE_OMITTED, MAX_IMAGE_BYTES, sniff_image_type, validate_user_input
from ello_server.errors import ErrorCode, ImageInputUnsupportedError, InvalidInputError
from ello_server.models import StaticResolver
from tests.support import png

PNG = BinaryContent(png(), media_type="image/png")
URL = ImageUrl("https://example.com/cat.png")


class Recording:
    """记录每次模型请求的消息，回答固定文本；`fail` 为真时对含图片的请求返回 400。"""

    def __init__(self, *, fail: bool = False) -> None:
        self.requests: list[list[ModelMessage]] = []
        self.fail = fail

    async def stream(self, messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        self.requests.append(messages)
        if self.fail:
            raise ModelHTTPError(400, "test", "image not supported")
        yield "ok"


def agent(model: Recording, *, image_input: bool = True) -> Any:
    """以 FunctionModel 装配的 Agent；`image_input` 声明模型是否接受图片。"""
    resolver = StaticResolver(FunctionModel(stream_function=model.stream), image_input=image_input)
    return create_agent(AgentDefinition(name="test", tools=()), AgentRuntime(model_resolver=resolver))


def user_parts(messages: Sequence[ModelMessage]) -> list[UserPromptPart]:
    """请求中的全部用户输入 part。"""
    return [p for m in messages if isinstance(m, ModelRequest) for p in m.parts if isinstance(p, UserPromptPart)]


# 校验


@pytest.mark.parametrize(
    "user_input",
    ["", "text", ["text"], [TextContent("t"), PNG], [URL], [ImageUrl("http://x/a", media_type="image/webp")]],
)
def test_valid_inputs(user_input: str | list[UserContent]) -> None:
    validate_user_input(user_input, image_input=True)


def test_image_size_boundary() -> None:
    validate_user_input([BinaryContent(b"\0" * MAX_IMAGE_BYTES, media_type="image/png")], image_input=True)
    with pytest.raises(InvalidInputError, match="item 0: image is 3932161 bytes"):
        validate_user_input([BinaryContent(b"\0" * (MAX_IMAGE_BYTES + 1), media_type="image/png")], image_input=True)


@pytest.mark.parametrize(
    ("item", "reason"),
    [
        (AudioUrl("https://x/a.mp3"), "unsupported content AudioUrl"),
        (DocumentUrl("https://x/a.pdf"), "unsupported content DocumentUrl"),
        (CachePoint(), "unsupported content CachePoint"),
        (BinaryContent(b"%PDF", media_type="application/pdf"), "unsupported media type 'application/pdf'"),
        (ImageUrl("ftp://x/a.png"), "image URL must use http or https"),
        (ImageUrl("https://x/picture"), "cannot infer the image type"),
        (ImageUrl("https://x/a.bmp", media_type="image/bmp"), "unsupported media type 'image/bmp'"),
    ],
)
def test_invalid_items_name_the_index_and_reason(item: object, reason: str) -> None:
    with pytest.raises(InvalidInputError, match=f"Input item 1: {reason}") as raised:
        validate_user_input(["text", item], image_input=True)  # type: ignore[list-item]
    assert raised.value.code == ErrorCode.INVALID_PARAMETER


def test_empty_sequence_is_invalid() -> None:
    with pytest.raises(InvalidInputError, match="empty sequence"):
        validate_user_input([], image_input=True)


def test_images_rejected_when_model_does_not_accept_them() -> None:
    validate_user_input("plain text", image_input=False)
    validate_user_input(["plain", TextContent("t")], image_input=False)
    for image in (PNG, URL):
        with pytest.raises(ImageInputUnsupportedError) as raised:
            validate_user_input(["look", image], image_input=False)
        assert raised.value.code == ErrorCode.IMAGE_INPUT_UNSUPPORTED == "B2010"


def test_format_errors_win_over_capability_errors() -> None:
    with pytest.raises(InvalidInputError):
        validate_user_input([PNG, AudioUrl("https://x/a.mp3")], image_input=False)


@pytest.mark.parametrize(
    ("data", "expected"),
    [
        (png(), "image/png"),
        (b"\xff\xd8\xff\xdb", "image/jpeg"),
        (b"GIF87a...", "image/gif"),
        (b"GIF89a...", "image/gif"),
        (b"RIFF\0\0\0\0WEBPVP8 ", "image/webp"),
        (b"RIFF\0\0\0\0WAVEfmt ", None),
        (b"BM\0\0", None),
        (b"<svg/>", None),
        (b"", None),
    ],
)
def test_sniff_image_type(data: bytes, expected: str | None) -> None:
    assert sniff_image_type(data) == expected


# Agent 入口


async def test_image_input_reaches_the_model_and_history() -> None:
    model = Recording()
    instance = agent(model)
    content = ["what is this?", PNG, URL]
    await instance.run(content)
    assert user_parts(model.requests[0])[-1].content == content
    assert user_parts(instance.context.history)[0].content == content


async def test_string_and_single_text_list_are_equivalent_inputs() -> None:
    model = Recording()
    await agent(model).run("hello")
    await agent(model).run(["hello"])
    assert [user_parts(r)[0].content for r in model.requests] == ["hello", ["hello"]]


@pytest.mark.parametrize("image_input", [True, False])
async def test_rejected_input_leaves_no_trace(image_input: bool) -> None:
    model = Recording()
    instance = agent(model, image_input=image_input)
    bad: list[UserContent] = [PNG] if not image_input else [AudioUrl("https://x/a.mp3")]
    error = ImageInputUnsupportedError if not image_input else InvalidInputError
    for submit in (instance.run, instance.steer, instance.follow_up):
        with pytest.raises(error):
            await submit(bad)
    with pytest.raises(error):
        await anext(instance.stream(bad))
    assert instance.context.history == () and (await instance.queue_state()).pending == () and model.requests == []


async def test_steer_and_follow_up_carry_images() -> None:
    model = Recording()
    instance = agent(model)
    await instance.steer(["steer", PNG], "s1")
    await instance.steer(["steer", PNG], "s1")
    await instance.run("go")
    await instance.follow_up(["later", URL])
    await instance.run(None)
    contents = [part.content for part in user_parts(instance.context.history)]
    assert contents == ["go", ["steer", PNG], ["later", URL]]
    with pytest.raises(ValueError, match="Idempotency ID"):
        await instance.steer(["steer", BinaryContent(png(3, 3), media_type="image/png")], "s1")


async def test_provider_rejecting_images_fails_the_run() -> None:
    instance = agent(Recording(fail=True))
    events = [event async for event in instance.stream(["look", PNG])]
    assert isinstance(events[-1], RunFailed) and events[-1].error.code == ErrorCode.MODEL_PROVIDER_ERROR
    assert user_parts(instance.context.history)[0].content == ["look", PNG]


# 视图降级


async def test_history_images_are_omitted_from_the_view_only() -> None:
    history: list[ModelMessage] = [
        ModelRequest(parts=[UserPromptPart(["see", PNG])]),
        ModelRequest(parts=[ToolReturnPart("read", ["Image a.png", PNG], "c")]),
    ]
    downgraded = await ContextManager(history=history, image_input=False).build()
    assert [p.content for m in downgraded for p in m.parts if isinstance(p, UserPromptPart | ToolReturnPart)] == [
        ["see", IMAGE_OMITTED],
        ["Image a.png", IMAGE_OMITTED],
    ]
    assert await ContextManager(history=history).build() == history
    first = history[0].parts[0]
    assert isinstance(first, UserPromptPart) and first.content == ["see", PNG]


async def test_switching_back_restores_images() -> None:
    model = Recording()
    text_only = agent(model, image_input=False)
    history = [ModelRequest(parts=[UserPromptPart(["see", PNG])])]
    resolver = StaticResolver(FunctionModel(stream_function=model.stream), image_input=False)
    resumed = create_agent(AgentDefinition(name="t", tools=()), AgentRuntime(model_resolver=resolver), history=history)
    await resumed.run("next")
    assert user_parts(model.requests[-1])[0].content == ["see", IMAGE_OMITTED]
    assert text_only.context.history == ()
    restored = create_agent(
        AgentDefinition(name="t", tools=()),
        AgentRuntime(model_resolver=StaticResolver(FunctionModel(stream_function=model.stream))),
        history=history,
    )
    await restored.run("again")
    assert user_parts(model.requests[-1])[0].content == ["see", PNG]


# token 估算


def test_each_image_counts_a_fixed_number_of_tokens() -> None:
    text = "x" * 400
    messages: list[ModelMessage] = [
        ModelRequest(parts=[UserPromptPart([text, PNG, URL])]),
        ModelRequest(parts=[ToolReturnPart("read", [text, PNG], "c")]),
    ]
    assert estimate_tokens(messages) == 200 + 3 * IMAGE_TOKENS
