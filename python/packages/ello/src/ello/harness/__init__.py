from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Literal, Protocol

from ello_agent import AgentDefinition, UsageTotals, UserInput


@dataclass(frozen=True)
class ExecutionBoundary:
    mode: Literal["workspace", "full"]
    cwd: Path                       # 运行的执行目录
    roots: tuple[Path, ...]         # workspace 时可读写的目录：工作区、cwd、grants；full 时为空，表示不限
    env: Mapping[str, str]          # 传给子进程的环境变量


type RawSink = Callable[[dict[str, object]], None]
"""收一行外部 Harness 的原始记录（已解析成 JSON 对象）；外壳只负责存，不解读。"""

type ModelSink = Callable[["ModelEvent"], None]
"""原生 Harness 用它把内核的模型事件（§4.7）交给外壳；外部 Harness 收到 None。"""


@dataclass(frozen=True)
class ModelEvent:
    kind: Literal["text", "reasoning", "retry", "end"]   # "retry"：内核正在重试这次模型请求；"end"：这次请求的输出已写入会话记录
    item_index: int = 0                                  # "retry"、"end" 时无意义
    text: str = ""                                       # "retry"、"end" 时为空


@dataclass(frozen=True)
class RunInput:
    input_id: str          # "event:<id>" 或 "resume:<run_id>"
    content: UserInput     # §3.3 渲染好的内容


@dataclass(frozen=True)
class HarnessRequest:
    run_id: str
    session_id: str                    # Ello 的会话 ID（sessions.id）
    harness_ref: str | None            # 续接用的引用；None 表示这个会话第一次运行
    definition: AgentDefinition
    cwd: Path
    boundary: "ExecutionBoundary"      # §6.3 解析好的执行边界
    inputs: Sequence[RunInput]         # 至少一条
    raw: RawSink | None                # 外部 Harness 用；原生 Harness 收到 None
    model: ModelSink | None            # 原生 Harness 用；外部 Harness 收到 None


@dataclass(frozen=True)
class HarnessResult:
    status: Literal["completed", "failed", "cancelled"]
    final_text: str | None             # 最后一条 assistant 文字；没有就是 None
    harness_ref: str | None            # 下次续接用的引用
    usage: UsageTotals
    error_code: str | None = None
    error_message: str | None = None


class HarnessRun(Protocol):
    async def steer(self, item: RunInput) -> bool:
        """在下一次模型请求前并入一条输入；不支持时返回 False，输入留到下一次运行。"""

    async def cancel(self) -> None:
        """请求取消；result() 随后以 cancelled 结束。重复调用无副作用。"""

    async def result(self) -> HarnessResult:
        """等运行结束。不抛异常：运行里的错误都变成 status=failed。"""


class Harness(Protocol):
    name: Literal["native", "claude-code"]

    async def start(self, request: HarnessRequest) -> HarnessRun: ...
