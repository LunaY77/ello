"""Agent 运行事件：一次运行内按 sequence 排序的判别联合。

模型流事件原样携带 LiteLLM 的流式增量，工具事件携带 LiteLLM Chat 格式的工具调用与 tool 消息，
不定义平行的消息或流事件类型。事件由产生方构造，RunState.emit 负责填入 run_id 和 sequence。
"""

from collections.abc import Callable
from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Literal

from litellm import Usage

from ello_agent.errors import ElloError
from ello_agent.messages import JsonObject, Message, UsageTotals

if TYPE_CHECKING:
    from .tools.base import ToolDisplay
    from .tools.user_input import UserInputRequest, UserInputResponse


@dataclass(frozen=True)
class AgentResult:
    """一次成功运行的最终输出。"""

    run_id: str
    output: str
    turns: int
    usage: UsageTotals = field(default_factory=UsageTotals)


@dataclass(frozen=True, kw_only=True)
class _Event:
    run_id: str = ""
    sequence: int = 0


@dataclass(frozen=True, kw_only=True)
class RunStarted(_Event):
    """运行已开始。"""


@dataclass(frozen=True, kw_only=True)
class ModelStream(_Event):
    """模型流式响应的一个增量：LiteLLM `choices[0].delta` 的 dump（content、reasoning_content、tool_calls 等）。"""

    delta: JsonObject


@dataclass(frozen=True, kw_only=True)
class ModelRetrying(_Event):
    """本次模型请求失败并将重试；消费者应丢弃本次请求已收到的流式增量。"""

    attempt: int
    delay: float
    error: ElloError


@dataclass(frozen=True, kw_only=True)
class ToolCalled(_Event):
    """一个工具调用开始执行；`display` 是从参数算出的通用展示。"""

    call: JsonObject
    display: "ToolDisplay"


@dataclass(frozen=True, kw_only=True)
class ToolFinished(_Event):
    """一个工具调用已有结果（tool 消息）：完成、失败，或要求模型修正参数；`summary` 是成功结果的一行摘要。"""

    result: Message
    summary: str | None = None


@dataclass(frozen=True, kw_only=True)
class ContextPruned(_Event):
    """较早的大工具结果在请求视图中被裁剪；`pruned` 是新裁剪的结果个数，`tokens_after` 为估算值。"""

    tokens_before: int
    tokens_after: int
    pruned: int


type CompactionTrigger = Literal["auto", "reactive", "manual"]


@dataclass(frozen=True, kw_only=True)
class CompactionStarted(_Event):
    """开始压缩上下文。"""

    trigger: CompactionTrigger


@dataclass(frozen=True, kw_only=True)
class ContextCompacted(_Event):
    """上下文已压缩；`tokens_after` 是新视图的估算值。"""

    trigger: CompactionTrigger
    tokens_before: int
    tokens_after: int


@dataclass(frozen=True, kw_only=True)
class CompactionFailed(_Event):
    """本次压缩失败；`disabled` 表示该 Agent 已停止自动压缩。"""

    trigger: CompactionTrigger
    error: ElloError
    disabled: bool


@dataclass(frozen=True, kw_only=True)
class RunCompleted(_Event):
    """运行成功结束。"""

    result: AgentResult


@dataclass(frozen=True, kw_only=True)
class RunFailed(_Event):
    """运行因错误结束；`aborted_usage` 是流式中断、没有写出响应的那次请求中 provider 已报告的用量。"""

    error: ElloError
    aborted_usage: Usage | None = None


@dataclass(frozen=True, kw_only=True)
class RunCancelled(_Event):
    """运行被取消；`aborted_usage` 同 RunFailed。"""

    aborted_usage: Usage | None = None


@dataclass(frozen=True, kw_only=True)
class UserInputRequested(_Event):
    """工具开始等待用户回答；`request_id` 是该工具调用的 tool_call_id。"""

    request_id: str
    request: "UserInputRequest"


@dataclass(frozen=True, kw_only=True)
class UserInputResolved(_Event):
    """挂起的请求结束：被回答，或随运行取消；`response` 只在 answered 时有。"""

    request_id: str
    outcome: Literal["answered", "cancelled"]
    response: "UserInputResponse | None" = None


AgentEvent = (
    RunStarted
    | ModelStream
    | ModelRetrying
    | ToolCalled
    | ToolFinished
    | UserInputRequested
    | UserInputResolved
    | ContextPruned
    | CompactionStarted
    | ContextCompacted
    | CompactionFailed
    | RunCompleted
    | RunFailed
    | RunCancelled
)
TerminalEvent = RunCompleted | RunFailed | RunCancelled

type Emit = Callable[[AgentEvent], None]
