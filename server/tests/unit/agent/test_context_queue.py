"""ContextManager 的上下文组装与 SteerQueue 的交付边界。"""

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
    assert [item.content for item in queue.drain_follow_up()] == ["f1"]


def test_idempotency_id_returns_original_receipt() -> None:
    queue = SteerQueue()
    first = queue.steer("s", "id-1")
    assert queue.steer("s", "id-1") == first
    assert len(queue.snapshot().pending) == 1
    with pytest.raises(ValueError):
        queue.steer("different", "id-1")
    assert queue.task_completion("job", "done") == queue.task_completion("job", "done")
