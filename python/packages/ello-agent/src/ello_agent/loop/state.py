"""单次运行的局部状态：预算、用量、工具重试计数和事件出口。"""

import asyncio
from collections import Counter
from collections.abc import Sequence
from dataclasses import dataclass, field, replace
from uuid import uuid4

from ello_agent.definition import UNLIMITED
from ello_agent.errors import ToolRetryExhaustedError
from ello_agent.events import AgentEvent, AgentResult
from ello_agent.images import UserInput
from ello_agent.messages import Message, UsageTotals
from ello_agent.runtime import EventSink
from ello_agent.tools import ToolRound, call_name

MAX_TOOL_RETRIES = 3


@dataclass
class RunState:
    """一次 AgentRun 的状态；只在该运行的 producer task 内修改。`user_input` 为 None 时运行从队列开始。"""

    user_input: UserInput | None
    max_turns: int = UNLIMITED
    sinks: Sequence[EventSink] = ()
    run_id: str = field(default_factory=lambda: uuid4().hex)
    turns: int = 0
    usage: UsageTotals = field(default_factory=UsageTotals)
    events: asyncio.Queue[AgentEvent | None] = field(default_factory=asyncio.Queue)
    _sequence: int = 0
    _tool_retries: Counter[str] = field(default_factory=Counter)

    def emit(self, event: AgentEvent) -> None:
        """为事件编号并发布给 stream 消费者和全部 sink。"""
        self._sequence += 1
        event = replace(event, run_id=self.run_id, sequence=self._sequence)
        for sink in self.sinks:
            sink.emit(event)
        self.events.put_nowait(event)

    def close(self) -> None:
        """通知 stream 消费者不会再有事件。"""
        self.events.put_nowait(None)

    def next_turn(self) -> bool:
        """占用一轮模型请求；预算用尽时返回 False。"""
        if self.max_turns != UNLIMITED and self.turns >= self.max_turns:
            return False
        self.turns += 1
        return True

    def record_response(self, response: Message) -> None:
        """累计一次模型请求（一条 assistant 消息）的用量。"""
        if response.usage is not None:
            self.usage = self.usage.add(response.usage, requests=1)

    def record_tool_round(self, tool_round: ToolRound) -> None:
        """统计各工具的连续无效调用。

        Raises:
            ToolRetryExhaustedError: 某个工具连续无效调用超过 MAX_TOOL_RETRIES 次。
        """
        for call, result in zip(tool_round.calls, tool_round.results(), strict=True):
            name = call_name(call)
            if result.outcome == "retry":
                self._tool_retries[name] += 1
            else:
                self._tool_retries.pop(name, None)
                self.usage = self.usage.add(tool_calls=1)
        if any(count > MAX_TOOL_RETRIES for count in self._tool_retries.values()):
            raise ToolRetryExhaustedError()

    def result(self, response: Sequence[Message]) -> AgentResult:
        """以最后一次模型响应的文本作为运行结果。"""
        return AgentResult(self.run_id, "".join(item.text for item in response), self.turns, self.usage)
