"""ContextManager 的上下文组装与 SteerQueue 的交付边界。"""

import asyncio
from collections.abc import Sequence
from unittest.mock import ANY

import pytest
from pydantic_ai.messages import ModelRequest, ModelResponse, SystemPromptPart, TextPart, UserPromptPart

from ello_server.agent.context import ContextBuildRequest, ContextManager, Contribution, SystemPromptSource
from ello_server.agent.queue import SteerQueue


class MemorySource:
    """贡献系统指令和一个额外片段的测试来源。"""

    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]:
        """返回固定贡献，并携带历史长度。"""
        return (SystemPromptPart("memory"), UserPromptPart(f"history={request.history_length}"))


async def test_build_merges_system_parts_and_keeps_history_append_only() -> None:
    context = ContextManager((SystemPromptSource("base"), SystemPromptSource(""), MemorySource()))
    context.append(ModelRequest.user_text_prompt("hi"))
    context.append(ModelResponse(parts=[TextPart("hello")]))

    messages = await context.build()

    system, *history, extra = messages
    assert system == ModelRequest(parts=[SystemPromptPart("base\n\nmemory", timestamp=ANY)], timestamp=ANY)
    assert history == list(context.history)
    assert extra == ModelRequest(parts=[UserPromptPart("history=2", timestamp=ANY)], timestamp=ANY)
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
    queue.shell_output("$ ls", item_id="shell:1", command="ls", exit_code=0)
    assert [item.content for item in queue.drain_all()] == ["f1", "done", "s1", "$ ls"]
    assert not queue.has_pending()


def test_shell_output_is_delivered_with_steer_but_does_not_continue_the_run() -> None:
    queue = SteerQueue()
    queue.shell_output("$ ls", item_id="shell:1", command="ls", exit_code=0)
    assert not queue.has_steer() and queue.has_pending()
    [item] = queue.drain_steer()
    assert (item.idempotency_id, item.shell) == ("shell:1", {"command": "ls", "exit_code": 0})


def test_withdraw_removes_user_inputs_and_frees_their_ids() -> None:
    queue = SteerQueue()
    queue.steer("s1", "a")
    queue.task_completion("job", "done")
    queue.follow_up("f1", "b")
    queue.shell_output("$ ls", item_id="shell:1", command="ls", exit_code=0)
    assert [item.idempotency_id for item in queue.withdraw()] == ["a", "b"]
    assert [item.content for item in queue.snapshot().pending] == ["done", "$ ls"]
    queue.steer("edited", "a")  # 撤回后同一 id 可以带新内容再次提交
    assert [item.content for item in queue.drain_steer()] == ["done", "$ ls", "edited"]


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
