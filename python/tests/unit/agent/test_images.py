"""图片输入：校验、模型能力、视图降级、队列输入、token 估算与下游失败。"""

from collections.abc import AsyncIterator, Sequence
from typing import Any, cast

import pytest

from ello_agent import AgentDefinition, AgentRuntime, create_agent
from ello_agent.context import ContextManager, estimate_tokens
from ello_agent.context.tokens import IMAGE_TOKENS
from ello_agent.errors import ErrorCode, ImageInputUnsupportedError, InvalidInputError
from ello_agent.events import RunFailed
from ello_agent.images import IMAGE_OMITTED, MAX_IMAGE_BYTES, image_part, sniff_image_type, validate_user_input
from ello_agent.messages import JsonObject, Message, coerce_part, text_part
from ello_agent.models import ScriptedCompletion, ScriptInfo, StaticResolver
from tests.support import png, status_error

PNG = image_part(png(), "image/png")
GIF = image_part(b"GIF89a", "image/gif")
TEXT = text_part("what is this?")


class Recording:
    """记录每次模型请求的消息，回答固定文本；`fail` 为真时返回 400。"""

    def __init__(self, *, fail: bool = False) -> None:
        self.requests: list[list[JsonObject]] = []
        self.fail = fail

    async def stream(self, messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
        self.requests.append(messages)
        if self.fail:
            raise status_error(400, "image not supported")
        yield "ok"


def agent(model: Recording, *, image_input: bool = True, history: Sequence[Message] = ()) -> Any:
    """以脚本模型装配的 Agent；`image_input` 声明模型是否接受图片。"""
    resolver = StaticResolver(ScriptedCompletion(model.stream).resolved(image_input=image_input))
    return create_agent(AgentDefinition(name="test", tools=()), AgentRuntime(model_resolver=resolver), history=history)


def user_contents(messages: Sequence[JsonObject | Message]) -> list[Any]:
    """消息中全部 user 消息的 content。"""
    result: list[Any] = []
    for message in messages:
        if isinstance(message, Message):
            if message.role == "user":
                result.append(message.content)
        elif message.get("role") == "user":
            content = message["content"]
            if isinstance(content, list):
                result.append([coerce_part(p) for p in cast(list[JsonObject], content)])
            else:
                result.append(content)
    return result


# 校验


@pytest.mark.parametrize(
    "user_input",
    [
        "",
        "text",
        [text_part("text")],
        [TEXT, PNG],
        [GIF],
    ],
)
def test_valid_inputs(user_input: Any) -> None:
    validate_user_input(user_input, image_input=True)


def test_image_size_boundary() -> None:
    validate_user_input([image_part(b"\0" * MAX_IMAGE_BYTES, "image/png")], image_input=True)
    with pytest.raises(InvalidInputError, match="item 0: image is 3932161 bytes"):
        validate_user_input([image_part(b"\0" * (MAX_IMAGE_BYTES + 1), "image/png")], image_input=True)


@pytest.mark.parametrize(
    ("item", "reason"),
    [
        ("plain string", "unsupported content str"),
        ({"type": "input_audio", "input_audio": {}}, "unsupported content type 'input_audio'"),
        ({"type": "input_text"}, "unsupported content type 'input_text'"),
        (image_part(b"%PDF", "application/pdf"), "unsupported media type 'application/pdf'"),
        ({"type": "input_image", "image_url": "data:image/png,raw"}, "image data URL must be base64 encoded"),
        ({"type": "input_image", "image_url": "ftp://x/a.png"}, "image must be an inline data URL"),
        ({"type": "input_image", "image_url": "https://x/picture"}, "image must be an inline data URL"),
        ({"type": "input_image", "image_url": "https://x/a.bmp"}, "image must be an inline data URL"),
    ],
)
def test_invalid_items_name_the_index_and_reason(item: object, reason: str) -> None:
    with pytest.raises(InvalidInputError, match=f"Input item 1: {reason}") as raised:
        validate_user_input([text_part("text"), item], image_input=True)  # type: ignore[list-item]
    assert raised.value.code == ErrorCode.INVALID_PARAMETER


def test_empty_sequence_is_invalid() -> None:
    with pytest.raises(InvalidInputError, match="empty sequence"):
        validate_user_input([], image_input=True)


def test_images_rejected_when_model_does_not_accept_them() -> None:
    validate_user_input("plain text", image_input=False)
    validate_user_input([text_part("plain"), TEXT], image_input=False)
    for image in (PNG, GIF):
        with pytest.raises(ImageInputUnsupportedError) as raised:
            validate_user_input([text_part("look"), image], image_input=False)
        assert raised.value.code == ErrorCode.IMAGE_INPUT_UNSUPPORTED == "B2010"


def test_format_errors_win_over_capability_errors() -> None:
    with pytest.raises(InvalidInputError):
        validate_user_input([PNG, {"type": "input_audio"}], image_input=False)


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
    content = [TEXT, PNG, GIF]
    await instance.run(content)
    assert user_contents(model.requests[0])[-1] == content
    assert user_contents(instance.context.history)[0] == content


async def test_string_and_single_text_list_are_equivalent_inputs() -> None:
    model = Recording()
    await agent(model).run("hello")
    await agent(model).run([text_part("hello")])
    assert [user_contents(r)[0] for r in model.requests] == [[text_part("hello")], [text_part("hello")]]


@pytest.mark.parametrize("image_input", [True, False])
async def test_rejected_input_leaves_no_trace(image_input: bool) -> None:
    model = Recording()
    instance = agent(model, image_input=image_input)
    bad: Sequence[Any] = [PNG] if not image_input else [{"type": "input_audio"}]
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
    await instance.steer([text_part("steer"), PNG], "s1")
    await instance.steer([text_part("steer"), PNG], "s1")
    await instance.run("go")
    await instance.follow_up([text_part("later"), GIF])
    await instance.run(None)
    contents = user_contents(instance.context.history)
    assert contents == [[text_part("go")], [text_part("steer"), PNG], [text_part("later"), GIF]]
    with pytest.raises(ValueError, match="Idempotency ID"):
        await instance.steer([text_part("steer"), image_part(png(3, 3), "image/png")], "s1")


async def test_provider_rejecting_images_fails_the_run() -> None:
    instance = agent(Recording(fail=True))
    events = [event async for event in instance.stream([text_part("look"), PNG])]
    assert isinstance(events[-1], RunFailed) and events[-1].error.code == ErrorCode.MODEL_PROVIDER_ERROR
    assert user_contents(instance.context.history)[0] == [text_part("look"), PNG]


# 视图降级


async def test_history_images_are_omitted_from_the_view_only() -> None:
    history = [
        Message.user([text_part("see"), PNG]),
        Message.tool("c", [text_part("Image a.png"), PNG]),
    ]
    downgraded = await ContextManager(history=history, image_input=False).build()
    assert [message.content for message in downgraded] == [
        [text_part("see"), text_part(IMAGE_OMITTED)],
        [text_part("Image a.png"), text_part(IMAGE_OMITTED)],
    ]
    assert await ContextManager(history=history).build() == history
    assert history[0].content == [text_part("see"), PNG]


async def test_switching_back_restores_images() -> None:
    model = Recording()
    history = [Message.user([text_part("see"), PNG])]
    await agent(model, image_input=False, history=history).run("next")
    assert user_contents(model.requests[-1])[0] == [text_part("see"), text_part(IMAGE_OMITTED)]
    await agent(model, history=history).run("again")
    assert user_contents(model.requests[-1])[0] == [text_part("see"), PNG]


# token 估算


def test_each_image_counts_a_fixed_number_of_tokens() -> None:
    text = "x" * 400
    text_tokens = estimate_tokens([Message.user(text)])
    messages = [Message.user([text_part(text), PNG, GIF]), Message.tool("c", [text_part(text), PNG])]
    assert estimate_tokens(messages) == 2 * text_tokens + 3 * IMAGE_TOKENS
