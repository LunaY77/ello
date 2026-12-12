"""请求级工具输出裁剪：截断规则、水位选择、视图稳定性与触发先后。"""

import json

import pytest

from ello_agent.context import Checkpoint, CompactionPolicy, Compactor, ContextManager, estimate_tokens
from ello_agent.context.pruning import (
    PRUNED_IMAGE,
    choose_prune_mark,
    newly_pruned,
    prune_message,
    prune_savings,
)
from ello_agent.context.tokens import IMAGE_TOKENS
from ello_agent.errors import CompactionError
from ello_agent.events import AgentEvent, CompactionStarted, ContextCompacted, ContextPruned
from ello_agent.images import image_part
from ello_agent.messages import Content, InputTextPart, Message, text_part
from ello_agent.messages import ResponseUsage as Usage
from tests.support import output

PNG = image_part(b"\x89PNG\r\n\x1a\n" + b"\0" * 32, "image/png")
BIG = "line of tool output\n" * 500  # 10,000 字符


def user(text: str) -> Message:
    """一条用户消息。"""
    return Message.user(text)


def call(call_id: str) -> Message:
    """一条只含 read 调用的响应。"""
    arguments = json.dumps({"file_path": f"{call_id}.txt"})
    tool_call = {"call_id": call_id, "type": "function_call", **{"name": "read", "arguments": arguments}}
    return output(tool_call)


def result(call_id: str, content: Content = BIG, **fields: object) -> Message:
    """一条工具结果。"""
    return Message.tool(call_id, content, **fields)  # type: ignore[arg-type]


def answer(usage: int = 0) -> Message:
    """一条报告了 prompt_tokens 用量的文本响应。"""
    return output(
        "ok",
        usage=Usage(input_tokens=usage, output_tokens=0),
    )


def dump(messages: list[Message]) -> list[str]:
    """每条消息发给模型的 JSON。"""
    return [message.item.model_dump_json() for message in messages]


def session(rounds: int) -> list[Message]:
    """一条用户消息后跟 rounds 次大结果读取。"""
    history: list[Message] = [user("read everything")]
    for index in range(rounds):
        history += [call(f"c{index}"), result(f"c{index}")]
    return history


class Recorder:
    """收集事件与用量。"""

    def __init__(self) -> None:
        self.events: list[AgentEvent] = []

    def emit(self, event: AgentEvent) -> None:
        self.events.append(event)

    def record_response(self, response: Message) -> None:
        pass


class Summarizer:
    """记录摘要请求次数，返回固定摘要。"""

    def __init__(self) -> None:
        self.calls = 0

    async def __call__(self, messages: list[Message], recorder: object) -> Message:
        self.calls += 1
        return output("## Goal\nsummary")


class Log:
    """记录 MessageLog 写入；fail_prune 时 append_prune 抛出。"""

    def __init__(self, *, fail_prune: bool = False) -> None:
        self.calls: list[str] = []
        self.fail_prune = fail_prune

    def append(self, message: Message) -> None:
        self.calls.append("message")

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        self.calls.append("compaction")

    def append_prune(self, before: int) -> None:
        if self.fail_prune:
            raise OSError("disk full")
        self.calls.append(f"prune:{before}")

    async def sync(self) -> None:
        self.calls.append("sync")


def policy(**fields: object) -> CompactionPolicy:
    """小数额的裁剪策略：保留最近 3,000 token，至少省 1,000 token。"""
    defaults: dict[str, object] = {
        "prune_keep_recent_tokens": 3_000,
        "prune_min_tokens": 1_000,
        "keep_recent_tokens": 0,
    }
    return CompactionPolicy.model_validate({**defaults, **fields})


def compactor(context: ContextManager, summarizer: Summarizer, threshold: int, **fields: object) -> Compactor:
    """以给定阈值和策略构造 Compactor。"""
    return Compactor(context, summarizer, policy(**fields), threshold=threshold, cwd=None)


# 截断规则


def test_long_text_keeps_head_and_marker() -> None:
    message = Message.tool("c", BIG, metadata={"path": "a"})
    pruned = prune_message(message)
    assert isinstance(pruned.content, str)
    assert pruned.content.startswith("[Pruned tool output:")
    assert "path=a" in pruned.content
    assert BIG[:300] in pruned.content
    assert BIG[-1_200:] in pruned.content
    assert (pruned.tool_call_id, pruned.at, pruned.outcome, pruned.metadata) == (
        message.tool_call_id,
        message.at,
        message.outcome,
        message.metadata,
    )


@pytest.mark.parametrize("content", ["x" * 2_000, "short", [text_part("ok")]])
def test_small_results_are_unchanged(content: Content) -> None:
    message = Message.tool("c", content)
    assert prune_message(message) is message


def test_failed_results_and_other_roles_are_unchanged() -> None:
    # RFC-1B P1-2: 取消失败工具输出免疫（保尾裁剪），但非 tool 角色仍原样返回
    failed = Message.tool("c", "x" * 5_000, outcome="failed")
    pruned_failed = prune_message(failed)
    assert pruned_failed is not failed and "[Pruned tool output:" in pruned_failed.text
    long_user = user(BIG)
    assert prune_message(long_user) is long_user


def test_images_are_replaced_and_short_text_kept() -> None:
    url = {"type": "input_image", "image_url": "https://example.com/a.png"}
    message = Message.tool("c", [text_part("Image a.png (image/png, 40 bytes)"), PNG, url])
    pruned = prune_message(message)
    assert pruned is not message
    assert pruned.content == [
        text_part("Image a.png (image/png, 40 bytes)"),
        text_part(PRUNED_IMAGE),
        text_part(PRUNED_IMAGE),
    ]


def test_long_text_with_image_is_truncated_once() -> None:
    pruned = prune_message(Message.tool("c", [text_part(BIG), PNG])).content
    assert isinstance(pruned, list) and len(pruned) == 2
    assert (
        isinstance(pruned[0], InputTextPart)
        and pruned[0].text.startswith("[Pruned tool output:")
        and BIG[:300] in pruned[0].text
        and BIG[-1_200:] in pruned[0].text
    )
    assert pruned[1] == text_part(PRUNED_IMAGE)


def test_prune_message_is_pure() -> None:
    message = Message.tool("c", [text_part(BIG), PNG])
    assert dump([prune_message(message)]) == dump([prune_message(message)])
    assert message.content == [text_part(BIG), PNG]


# 水位与节省量


def test_mark_keeps_recent_tokens() -> None:
    history = session(4)  # 每个结果约 2,500 token
    mark = choose_prune_mark(history, start=0, keep_recent_tokens=3_000)
    assert estimate_tokens(history[mark:]) >= 3_000 > estimate_tokens(history[mark + 1 :])
    assert choose_prune_mark(history, start=0, keep_recent_tokens=10**9) == 0
    assert choose_prune_mark(history, start=3, keep_recent_tokens=10**9) == 3


def test_savings_count_only_the_new_window() -> None:
    history = session(3)
    total = prune_savings(history, start=0, old=0, new=len(history))
    first = prune_savings(history, start=0, old=0, new=3)
    assert total > first > 2_000
    # 节省量按整 token 计，分段求和可能差 1。
    assert abs(prune_savings(history, start=0, old=3, new=len(history)) - (total - first)) <= 1
    assert prune_savings(history, start=5, old=0, new=len(history)) == prune_savings(history, start=0, old=5, new=7)
    assert prune_savings(history, start=0, old=7, new=7) == 0
    assert newly_pruned(history, start=0, old=0, new=len(history)) == 3


def test_images_count_as_fixed_tokens() -> None:
    messages = [Message.user([text_part("look"), PNG]), Message.tool("c", [text_part("Image"), PNG])]
    assert estimate_tokens(messages) == (len("look") + len("Image")) // 4 + 2 * IMAGE_TOKENS


# 视图


async def test_view_prunes_only_before_the_mark_and_history_is_unchanged() -> None:
    history = session(3)
    context = ContextManager(history=history, pruned_before=4)
    view = await context.build()
    assert view[:4] != history[:4] and view[4:] == history[4:]
    assert context.history == tuple(history)
    assert view[2].role == "tool" and "[Pruned tool output:" in view[2].text


async def test_view_is_byte_stable_across_builds_appends_and_resume() -> None:
    history = session(3)
    context = ContextManager(history=history)
    context.prune(4)
    first = dump(await context.build())
    assert dump(await context.build()) == first
    context.append(answer())
    context.append(user("next"))
    assert dump(await context.build())[: len(first)] == first
    resumed = ContextManager(history=context.history, pruned_before=context.pruned_before)
    assert dump(await resumed.build()) == dump(await context.build())


async def test_view_with_checkpoint_prunes_from_first_kept() -> None:
    history = session(4)  # 5、7 是调用，6、8 是结果
    checkpoint = Checkpoint("summary", 5, (), (), 0)
    # 视图：摘要、被压缩掉的本轮用户原话，然后是 history[5:]。
    view = await ContextManager(history=history, checkpoint=checkpoint, pruned_before=7).build()
    assert view[1] == history[5] and view[2] != history[6] and view[3:] == history[7:]
    behind = await ContextManager(history=history, checkpoint=checkpoint, pruned_before=3).build()
    assert behind[1:] == history[5:]


def test_prune_rejects_marks_that_do_not_advance() -> None:
    context = ContextManager(history=session(2), pruned_before=2)
    for before in (2, 1, 6):
        with pytest.raises(ValueError):
            context.prune(before)


def test_prune_writes_the_log_before_moving_the_mark() -> None:
    log = Log(fail_prune=True)
    context = ContextManager(log=log, history=session(2))
    with pytest.raises(OSError):
        context.prune(3)
    assert context.pruned_before == 0 and context.view_changed_at == 0


# 触发与先后


async def test_prunes_without_compacting_when_enough() -> None:
    history = session(4)
    log = Log()
    context = ContextManager(log=log, history=[*history, answer(usage=11_000)])
    summarizer, recorder = Summarizer(), Recorder()
    await compactor(context, summarizer, threshold=9_000).maybe_compact(recorder)
    [event] = recorder.events
    assert isinstance(event, ContextPruned) and event.tokens_before == 11_000
    assert event.tokens_after <= 9_000 and event.pruned >= 2
    assert summarizer.calls == 0 and log.calls == [f"prune:{context.pruned_before}"]
    assert context.view_changed_at == len(context.history)


async def test_compacts_in_the_same_call_when_pruning_is_not_enough() -> None:
    context = ContextManager(history=[*session(4), answer(usage=11_000)])
    summarizer, recorder = Summarizer(), Recorder()
    await compactor(context, summarizer, threshold=1_000).maybe_compact(recorder)
    assert [type(event) for event in recorder.events][:2] == [ContextPruned, CompactionStarted]
    assert isinstance(recorder.events[-1], ContextCompacted) and summarizer.calls == 1


async def test_savings_below_minimum_skip_pruning() -> None:
    context = ContextManager(history=[*session(4), answer(usage=11_000)])
    recorder = Recorder()
    await compactor(context, Summarizer(), threshold=9_000, prune_min_tokens=10**6).maybe_compact(recorder)
    assert context.pruned_before == 0 and not any(isinstance(e, ContextPruned) for e in recorder.events)


async def test_disabled_pruning_behaves_as_before() -> None:
    context = ContextManager(history=[*session(4), answer(usage=11_000)])
    recorder = Recorder()
    await compactor(context, Summarizer(), threshold=9_000, prune_tool_output=False).maybe_compact(recorder)
    assert context.pruned_before == 0 and isinstance(recorder.events[0], CompactionStarted)


async def test_under_threshold_or_without_window_nothing_happens() -> None:
    for threshold in (20_000, None):
        context = ContextManager(history=[*session(4), answer(usage=11_000)])
        recorder = Recorder()
        await Compactor(context, Summarizer(), policy(), threshold=threshold, cwd=None).maybe_compact(recorder)
        assert context.pruned_before == 0 and recorder.events == []


async def test_failed_and_small_results_never_move_the_mark() -> None:
    # RFC-1B P1-2: 取消失败输出免疫，短结果仍不触发裁剪
    small_history: list[Message] = [user("go")]
    for index in range(6):
        small_history += [call(f"c{index}"), result(f"c{index}", "short err", outcome="failed")]
    context = ContextManager(history=[*small_history, answer(usage=50_000)])
    await compactor(context, Summarizer(), threshold=1_000).maybe_compact(Recorder())
    assert context.pruned_before == 0


async def test_tripped_breaker_stops_pruning_too() -> None:
    context = ContextManager()
    summarizer = Summarizer()
    tripped = compactor(context, summarizer, threshold=0)
    for _ in range(3):
        with pytest.raises(CompactionError):
            await tripped.compact("auto", Recorder())
    assert tripped.disabled
    context.append(answer(usage=11_000))
    for message in session(4):
        context.append(message)
    recorder = Recorder()
    await tripped.maybe_compact(recorder)
    assert recorder.events == [] and context.pruned_before == 0


async def test_used_tokens_rebases_after_pruning() -> None:
    context = ContextManager(history=[*session(4), answer(usage=11_000)])
    gate = compactor(context, Summarizer(), threshold=9_000)
    await gate.maybe_compact(Recorder())
    assert await gate.used_tokens() == estimate_tokens(await context.build())
