"""Compaction 的纯逻辑：阈值、计量、切点、视图、摘要请求、文件清单、失败处理与超限识别。"""

import asyncio
import json
from pathlib import Path

import pytest
from litellm import Usage
from litellm import exceptions as litellm
from pydantic import ValidationError

from ello_agent.context import (
    Checkpoint,
    CompactionPolicy,
    Compactor,
    ContextManager,
    RunRecorder,
    SystemPromptSource,
    estimate_tokens,
)
from ello_agent.context.checkpoint import SUMMARY_PREAMBLE
from ello_agent.context.compaction import SUMMARY_INSTRUCTION, choose_cut, is_cut_point
from ello_agent.errors import CompactionError, ContextOverflowError, ErrorCode, ModelProviderError
from ello_agent.events import AgentEvent, CompactionFailed, CompactionStarted, ContextCompacted
from ello_agent.messages import JsonObject, Message
from ello_agent.models import classify_model_error, is_context_overflow
from ello_agent.models.retry import is_retryable

TEXT_40 = "x" * 40  # 10 个估算 token


def user(text: str) -> Message:
    """一条用户消息。"""
    return Message.user(text)


def tool_call(tool: str, call_id: str, **args: str) -> JsonObject:
    """一个工具调用。"""
    return {"id": call_id, "type": "function", "function": {"name": tool, "arguments": json.dumps(args)}}


def call(tool: str, call_id: str, **args: str) -> Message:
    """一条只含工具调用的响应。"""
    return Message(chat={"role": "assistant", "content": None, "tool_calls": [tool_call(tool, call_id, **args)]})


def result(tool: str, call_id: str, content: str = TEXT_40) -> Message:
    """一条工具结果。"""
    return Message.tool(call_id, content)


def usage(prompt: int = 0, completion: int = 0) -> Usage:
    """一次响应的用量。"""
    return Usage(prompt_tokens=prompt, completion_tokens=completion, total_tokens=prompt + completion)


def answer(text: str = TEXT_40, usage: Usage | None = None) -> Message:
    """一条文本响应。"""
    return Message(chat={"role": "assistant", "content": text}, usage=usage)


class Recorder:
    """收集事件与用量。"""

    def __init__(self) -> None:
        self.events: list[AgentEvent] = []
        self.responses: list[Message] = []

    def emit(self, event: AgentEvent) -> None:
        self.events.append(event)

    def record_response(self, response: Message) -> None:
        self.responses.append(response)


class Summarizer:
    """按顺序返回预设响应或抛出预设异常，并记录每次请求的消息。"""

    def __init__(self, *outcomes: Message | Exception) -> None:
        self.outcomes = list(outcomes)
        self.requests: list[list[Message]] = []

    async def __call__(self, messages: list[Message], recorder: RunRecorder) -> Message:
        self.requests.append(messages)
        outcome = self.outcomes.pop(0)
        if isinstance(outcome, Exception):
            raise outcome
        recorder.record_response(outcome)
        return outcome


def compactor(
    context: ContextManager,
    summarizer: Summarizer,
    *,
    keep: int = 0,
    threshold: int | None = 100,
    cwd: Path | None = None,
) -> Compactor:
    """以给定摘要请求构造 Compactor。"""
    return Compactor(context, summarizer, CompactionPolicy(keep_recent_tokens=keep), threshold=threshold, cwd=cwd)


def summary(text: str = "## Goal\nfix it") -> Message:
    """一条摘要响应。"""
    return Message(chat={"role": "assistant", "content": text})


# 阈值


@pytest.mark.parametrize(
    ("window", "max_tokens", "policy", "expected"),
    [
        (1_000_000, 64_000, CompactionPolicy(), 1_000_000 - 32_000 - 20_000),
        (128_000, None, CompactionPolicy(), 128_000 - 32_000 - 20_000),
        (128_000, 8_000, CompactionPolicy(), 128_000 - 8_000 - 20_000),
        (1_000_000, 64_000, CompactionPolicy(max_context_tokens=200_000), 200_000 - 32_000 - 20_000),
        (100_000, 4_000, CompactionPolicy(max_context_tokens=500_000, compact_buffer_tokens=0), 96_000),
        (None, 8_000, CompactionPolicy(max_context_tokens=50_000), None),
    ],
)
def test_threshold_formula(window: int | None, max_tokens: int | None, policy: CompactionPolicy, expected: int) -> None:
    assert policy.threshold(window, max_tokens) == expected


@pytest.mark.parametrize("fields", [{"max_context_tokens": 0}, {"keep_recent_tokens": -1}, {"unknown": 1}])
def test_policy_validation(fields: dict[str, int]) -> None:
    with pytest.raises(ValidationError):
        CompactionPolicy.model_validate(fields)


# 计量


async def test_used_tokens_is_usage_plus_estimate_of_later_messages() -> None:
    context = ContextManager(history=[user("q"), answer(usage=usage(500, 20))])
    context.append(result("read", "c1", "y" * 400))
    assert await compactor(context, Summarizer()).used_tokens() == 520 + 100


async def test_without_a_response_the_whole_view_is_estimated() -> None:
    context = ContextManager([SystemPromptSource("s" * 400)], history=[user("u" * 400)])
    assert await compactor(context, Summarizer()).used_tokens() == 200


async def test_after_compaction_old_usage_no_longer_counts() -> None:
    context = ContextManager(history=[user(TEXT_40), answer(usage=usage(9_000))])
    await compactor(context, Summarizer(summary("s" * 40))).compact("manual", Recorder())
    measured = await compactor(context, Summarizer()).used_tokens()
    assert measured == estimate_tokens(await context.build()) < 9_000


# 切点


def test_cut_points_never_split_tool_calls_from_results() -> None:
    history = [user("a"), call("read", "1"), result("read", "1"), answer(), user("b")]
    assert [is_cut_point(history, i) for i in range(len(history) + 1)] == [True, True, False, True, True, True]
    retry = [user("a"), call("read", "1"), Message.tool("1", "bad", outcome="retry")]
    assert not is_cut_point(retry, 2)


def test_cut_keeps_recent_budget_on_legal_boundary() -> None:
    history = [user(TEXT_40), call("read", "1"), result("read", "1"), call("read", "2"), result("read", "2"), answer()]
    # 从末尾累计：answer 10、result 10 → 达到 20 的候选是 index 4（工具结果），向前找到 3。
    assert choose_cut(history, 0, 20) == 3
    assert choose_cut(history, 0, 0) == 6


def test_one_user_message_followed_by_many_tool_calls() -> None:
    history: list[Message] = [user("task")]
    for i in range(50):
        history += [call("bash", str(i)), result("bash", str(i))]
    cut = choose_cut(history, 0, 100)
    assert cut is not None and history[cut].role == "assistant"
    assert 0 < cut < len(history) and estimate_tokens(history[cut:]) >= 100


def test_cut_searches_forward_and_falls_back_to_everything() -> None:
    history = [user(TEXT_40), call("read", "1"), result("read", "1" * 400)]
    # 候选落在 index 2（工具结果）；向前的合法切点 1 满足，保留调用与结果。
    assert choose_cut(history, 0, 50) == 1
    # 候选之前只剩 first_kept，没有合法切点时向后找：只有末尾可用，全部压缩。
    assert choose_cut(history, 1, 50) == 3


def test_nothing_to_compact() -> None:
    history = [user("a"), answer()]
    assert choose_cut(history, 2, 0) is None
    assert choose_cut([], 0, 0) is None


# 视图


async def test_view_uses_summary_and_carries_the_current_user_request() -> None:
    history = [user("old"), answer(), user("current task"), call("read", "1"), result("read", "1"), answer("done")]
    context = ContextManager([SystemPromptSource("rules")], history=history)
    context.checkpoint(Checkpoint("S", 3, ("a.py",), ("b.py",), 900))
    view = await context.build()
    assert view[0].chat == {"role": "system", "content": "rules"}
    assert [message.text for message in view[1:3]] == [
        f"{SUMMARY_PREAMBLE}\n\nS\n\n## Files\nRead:\n- a.py\nModified:\n- b.py",
        "current task",
    ]
    assert view[3:] == history[3:]
    assert context.history == tuple(history)


async def test_view_does_not_duplicate_user_request_that_is_kept() -> None:
    history = [user("old"), answer(), user("new"), answer()]
    context = ContextManager(history=history, checkpoint=Checkpoint("S", 2, (), (), 1))
    view = await context.build()
    assert view[0].role == "user" and view[0].text.startswith(SUMMARY_PREAMBLE)
    assert view[1:] == history[2:]


async def test_second_compaction_view_uses_only_latest_checkpoint() -> None:
    history = [user("a"), answer(), user("b"), answer(), user("c"), answer()]
    context = ContextManager(history=history, checkpoint=Checkpoint("first", 2, (), (), 1))
    context.checkpoint(Checkpoint("second", 4, (), (), 1))
    view = await context.build()
    text = view[0].text
    assert "second" in text and "first" not in text
    assert view[1:] == history[4:]


# 摘要请求


async def test_summary_request_appends_instruction_to_the_current_view() -> None:
    history = [user("task"), call("read", "1"), result("read", "1"), answer()]
    context = ContextManager([SystemPromptSource("rules")], history=history)
    summarizer = Summarizer(summary())
    event = await compactor(context, summarizer).compact("manual", Recorder(), "focus on tests")
    [request] = summarizer.requests
    assert request[0].text == "rules" and request[1:-1] == history
    assert request[-1].text == SUMMARY_INSTRUCTION + "\n\nAdditional focus from the user: focus on tests"
    assert isinstance(event, ContextCompacted) and event.trigger == "manual"
    assert context.last_checkpoint is not None and context.last_checkpoint.first_kept == 4


async def test_iterative_summary_request_contains_previous_summary() -> None:
    history = [user("a"), answer(), user("b"), answer()]
    context = ContextManager(history=history, checkpoint=Checkpoint("previous summary", 2, (), (), 1))
    summarizer = Summarizer(summary())
    await compactor(context, summarizer).compact("auto", Recorder())
    assert "previous summary" in summarizer.requests[0][0].text


async def test_tool_calls_in_summary_response_are_dropped() -> None:
    context = ContextManager(history=[user("a"), answer()])
    calls = [tool_call("read", "z", file_path="x")]
    mixed = Message(chat={"role": "assistant", "content": "real summary", "tool_calls": calls})
    await compactor(context, Summarizer(mixed)).compact("manual", Recorder())
    assert context.last_checkpoint is not None and context.last_checkpoint.summary == "real summary"
    only_tools = Message(chat={"role": "assistant", "content": None, "tool_calls": calls})
    context2 = ContextManager(history=[user("a"), answer()])
    with pytest.raises(CompactionError, match="empty summary"):
        await compactor(context2, Summarizer(only_tools)).compact("manual", Recorder())
    assert context2.last_checkpoint is None


async def test_file_lists_are_generated_merged_and_inherited(tmp_path: Path) -> None:
    history = [
        user("task"),
        call("read", "1", file_path="a.py"),
        result("read", "1"),
        call("read", "2", file_path=str(tmp_path / "b.py")),
        result("read", "2"),
        call("edit", "3", file_path="b.py"),
        result("edit", "3"),
        call("bash", "4", command="ls"),
        result("bash", "4"),
        answer(),
        user("more"),
        call("write", "5", file_path="/elsewhere/c.py"),
        result("write", "5"),
        call("read", "6", file_path="d.py"),
        result("read", "6"),
        answer(),
    ]
    context = ContextManager(history=history[:10])
    await compactor(context, Summarizer(summary()), cwd=tmp_path).compact("manual", Recorder())
    first = context.last_checkpoint
    assert first is not None and (first.read_files, first.modified_files) == (("a.py",), ("b.py",))
    for message in history[10:]:
        context.append(message)
    await compactor(context, Summarizer(summary()), cwd=tmp_path).compact("manual", Recorder())
    second = context.last_checkpoint
    assert second is not None
    assert (second.read_files, second.modified_files) == (("a.py", "d.py"), ("b.py", "/elsewhere/c.py"))
    assert "## Files" not in second.summary


# 失败处理


async def test_summary_overflow_drops_oldest_groups_and_retries() -> None:
    history = [user("task")]
    for i in range(8):
        history += [call("bash", str(i)), result("bash", str(i), "z" * 4_000)]
    context = ContextManager(history=history)
    summarizer = Summarizer(ContextOverflowError(), summary())
    await compactor(context, summarizer, threshold=5_000).compact("auto", Recorder())
    first, second = summarizer.requests
    assert len(second) < len(first)
    kept = second[1:-1]
    assert kept[0].role == "assistant"  # 从消息组边界开始，工具结果不会失去调用
    assert second[0].text == "task"  # 被丢弃区间中的用户原话仍被携带


async def test_checkpoint_usage_sums_every_summary_response() -> None:
    history = [user("task")]
    for i in range(8):
        history += [call("bash", str(i)), result("bash", str(i), "z" * 4_000)]
    context = ContextManager(history=history)
    first = Message(chat={"role": "assistant", "content": "## Goal\nfix it"}, usage=usage(30, 4))
    summarizer = Summarizer(first)
    await compactor(context, summarizer, threshold=5_000).compact("auto", Recorder())
    checkpoint = context.last_checkpoint
    assert checkpoint is not None
    assert (checkpoint.usage.prompt_tokens, checkpoint.usage.completion_tokens, checkpoint.usage.requests) == (30, 4, 1)


async def test_summary_overflow_gives_up_after_three_retries() -> None:
    context = ContextManager(history=[user("a"), answer(), user("b"), answer()])
    summarizer = Summarizer(*(ContextOverflowError() for _ in range(4)))
    with pytest.raises(ContextOverflowError):
        await compactor(context, summarizer).compact("manual", Recorder())
    assert len(summarizer.requests) == 4 and context.last_checkpoint is None


async def test_auto_failures_disable_after_three_and_success_resets() -> None:
    context = ContextManager(history=[user(TEXT_40), answer(usage=usage(1_000))])
    summarizer = Summarizer(
        ModelProviderError(), ModelProviderError(), summary(), *(ModelProviderError() for _ in range(3))
    )
    target = compactor(context, summarizer, threshold=10)
    recorder = Recorder()
    for _ in range(2):
        await target.maybe_compact(recorder)
    assert not target.disabled
    await target.maybe_compact(recorder)  # 成功，重置计数
    context.append(user(TEXT_40))
    context.append(answer(usage=usage(1_000)))
    for _ in range(3):
        await target.maybe_compact(recorder)
    assert target.disabled
    await target.maybe_compact(recorder)
    assert not summarizer.outcomes and len(summarizer.requests) == 6
    failed = [event for event in recorder.events if isinstance(event, CompactionFailed)]
    assert [event.disabled for event in failed] == [False, False, False, False, True]
    assert [type(event) for event in recorder.events[:2]] == [CompactionStarted, CompactionFailed]


async def test_manual_failure_does_not_count_towards_auto_disable() -> None:
    context = ContextManager(history=[user("a"), answer()])
    target = compactor(context, Summarizer(*(ModelProviderError() for _ in range(3))))
    for _ in range(3):
        with pytest.raises(ModelProviderError):
            await target.compact("manual", Recorder())
    assert not target.disabled


async def test_below_threshold_or_without_window_does_nothing() -> None:
    context = ContextManager(history=[user("a"), answer(usage=usage(50))])
    await compactor(context, Summarizer(), threshold=100).maybe_compact(Recorder())
    await compactor(context, Summarizer(), threshold=None).maybe_compact(Recorder())
    assert context.last_checkpoint is None


async def test_nothing_to_compact_fails_with_compaction_error() -> None:
    context = ContextManager(history=[user("a"), answer()], checkpoint=Checkpoint("s", 2, (), (), 1))
    with pytest.raises(CompactionError, match="Nothing to compact") as info:
        await compactor(context, Summarizer()).compact("manual", Recorder())
    assert info.value.code == ErrorCode.COMPACTION_FAILED


async def test_cancellation_writes_no_checkpoint() -> None:
    started = asyncio.Event()

    async def slow(messages: list[Message], recorder: RunRecorder) -> Message:
        started.set()
        await asyncio.sleep(10)
        raise AssertionError

    context = ContextManager(history=[user("a"), answer()])
    task = asyncio.create_task(
        Compactor(context, slow, CompactionPolicy(), threshold=1, cwd=None).compact("manual", Recorder())
    )
    await started.wait()
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    assert context.last_checkpoint is None


# 超限识别


ANTHROPIC_BODY = {
    "type": "error",
    "error": {"type": "invalid_request_error", "message": "prompt is too long: 215000 tokens > 200000 maximum"},
}
OPENAI_BODY = {
    "error": {
        "message": (
            "This model's maximum context length is 128000 tokens. However, your messages resulted in 130000 tokens."
        ),
        "type": "invalid_request_error",
        "code": "context_length_exceeded",
    }
}


@pytest.mark.parametrize(
    "body", [ANTHROPIC_BODY, OPENAI_BODY, {"error": {"message": "Input is too long for requested model."}}]
)
def test_context_overflow_is_recognized(body: object) -> None:
    error = litellm.BadRequestError(json.dumps(body), "m", "openai")
    assert is_context_overflow(error) and not is_retryable(error)
    assert isinstance(classify_model_error(error), ContextOverflowError)
    assert is_context_overflow(litellm.APIError(413, "Request too large: too many tokens", "openai", "m"))


def test_other_client_errors_are_not_overflow() -> None:
    assert not is_context_overflow(litellm.BadRequestError("invalid tool schema", "m", "openai"))
    assert not is_context_overflow(litellm.InternalServerError("prompt is too long", "openai", "m"))
