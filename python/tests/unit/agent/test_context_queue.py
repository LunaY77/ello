"""ContextManager 的上下文组装与 SteerQueue 的交付边界。"""

import asyncio
from collections.abc import Sequence

import pytest

from ello_agent.context import ContextBuildRequest, ContextManager, Contribution, SystemPromptSource
from ello_agent.messages import Message
from ello_agent.queue import SteerQueue
from tests.support import output


class MemorySource:
    """贡献系统指令和一个额外片段的测试来源。"""

    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]:
        """返回固定贡献，并携带历史长度。"""
        return ("memory", Message.user(f"history={request.history_length}"))


async def test_build_merges_system_parts_and_keeps_history_append_only() -> None:
    context = ContextManager((SystemPromptSource("base"), SystemPromptSource(""), MemorySource()))
    context.append(Message.user("hi"))
    context.append(output("hello"))

    messages = await context.build()

    system, *history, extra = messages
    assert system.item.model_dump() == {"type": "message", "role": "system", "content": "base\n\nmemory"}
    assert history == list(context.history)
    assert extra.item == Message.user("history=2").item
    assert len(context.history) == 2


def test_steer_and_follow_up_drain_separately_in_order() -> None:
    queue = SteerQueue()
    queue.steer("s1")
    queue.follow_up("f1")
    queue.task_completion("job", "done")
    assert queue.has_steer()
    assert [item.content for item in queue.drain_steer()] == ["s1", "done"]
    assert not queue.has_steer()
    assert [item.content for item in queue.snapshot().pending] == ["f1"]
    assert [item.content for item in queue.drain_all()] == ["f1"]


def test_drain_all_keeps_the_order_of_every_kind() -> None:
    queue = SteerQueue()
    queue.follow_up("f1")
    queue.task_completion("job", "done")
    queue.steer("s1")
    assert [item.content for item in queue.drain_all()] == ["f1", "done", "s1"]
    assert not queue.has_pending()


def test_withdraw_removes_user_inputs_and_frees_their_ids() -> None:
    queue = SteerQueue()
    queue.steer("s1", "a")
    queue.task_completion("job", "done")
    queue.follow_up("f1", "b")
    assert [item.idempotency_id for item in queue.withdraw()] == ["a", "b"]
    assert [item.content for item in queue.snapshot().pending] == ["done"]
    queue.steer("edited", "a")  # 撤回后同一 id 可以带新内容再次提交
    assert [item.content for item in queue.drain_steer()] == ["done", "edited"]


def test_closed_queue_drops_task_completions() -> None:
    queue = SteerQueue()
    queue.close()
    assert queue.task_completion("job", "done") is None
    assert not queue.has_pending()


async def test_wait_nonempty_returns_once_an_item_arrives() -> None:
    queue = SteerQueue()
    waiter = asyncio.create_task(queue.wait_nonempty())
    await asyncio.sleep(0)
    assert not waiter.done()
    queue.follow_up("f1")
    await asyncio.wait_for(waiter, 1)
    assert queue.has_pending()  # 等待不取出队列项
    await asyncio.wait_for(queue.wait_nonempty(), 1)


def test_idempotency_id_returns_original_receipt() -> None:
    queue = SteerQueue()
    first = queue.steer("s", "id-1")
    assert queue.steer("s", "id-1") == first
    assert len(queue.snapshot().pending) == 1
    with pytest.raises(ValueError):
        queue.steer("different", "id-1")
    assert queue.task_completion("job", "done") == queue.task_completion("job", "done")


def test_steer_queue_unkeyed_not_retained_and_bounded_lru() -> None:
    queue = SteerQueue(max_accepted=2)
    queue.steer("unkeyed-1")
    queue.steer("unkeyed-2")
    assert len(queue._accepted) == 0  # pyright: ignore[reportPrivateUsage]

    r1 = queue.steer("one", idempotency_id="k1")
    assert queue.steer("one", idempotency_id="k1") == r1
    queue.steer("two", idempotency_id="k2")
    queue.steer("three", idempotency_id="k3")
    assert len(queue._accepted) == 2  # pyright: ignore[reportPrivateUsage]
    assert (False, "k1") not in queue._accepted  # pyright: ignore[reportPrivateUsage]


def test_steer_queue_task_namespace_isolated_from_user_input() -> None:
    queue = SteerQueue()
    queue.steer("user message", idempotency_id="task:job-1")
    receipt = queue.task_completion("job-1", "task finished")
    assert receipt is not None
    items = queue.drain_all()
    assert len(items) == 2
    assert items[0].kind == "steer" and items[1].kind == "task_completion"
