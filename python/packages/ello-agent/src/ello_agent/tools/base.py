"""类型化工具：参数和输出由 pydantic 模型声明，schema、校验和展示都从工具定义派生。"""

import asyncio
from abc import ABC, abstractmethod
from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from pathlib import Path
from typing import TYPE_CHECKING, Any, ClassVar, Generic, Literal

from pydantic import BaseModel, ConfigDict, JsonValue, TypeAdapter
from typing_extensions import TypeVar

from ello_agent.environment import Environment
from ello_agent.errors import ToolError
from ello_agent.messages import Content, JsonObject
from ello_agent.tasks import TaskExecutor, TaskRegistry

from .file_state import FileReadState
from .shells import BackgroundShells, SessionShellState

if TYPE_CHECKING:
    from ello_agent.context.ledger import WorkingLedger
    from ello_agent.library import UserLibrary
    from ello_agent.secrets import SecretResolver

    from .builtin._search import WebSearchConfig

# Python 3.12 没有类型参数默认值语法，默认值由 typing_extensions.TypeVar 提供。
ArgsT = TypeVar("ArgsT", bound=BaseModel)
OutputT = TypeVar("OutputT", default=str)

type ToolContent = Content
"""模型看到的工具结果（tool 消息的 content）：文本，或文本与图片内容块的列表。"""


class ToolDisplay(BaseModel):
    """一个工具调用的通用展示：标题和一行参数摘要，没有专门渲染器的 Client 用它显示调用。"""

    model_config = ConfigDict(frozen=True, extra="forbid", json_schema_serialization_defaults_required=True)

    title: str
    summary: str = ""


class TaskAccepted(BaseModel):
    """后台工具被接受时 tool 消息 metadata 的固定形态。"""

    status: Literal["accepted"] = "accepted"
    task_id: str


@dataclass(frozen=True)
class ToolContext:
    """工具执行时可访问的 Agent 级依赖。

    `session_id` 是所属会话（无会话时为 None）；需要 Server 服务的工具在构造时持有服务，
    在 `call` 中用它确定目标会话。`library` 提供用户级 skill，None 时只有项目级。
    """

    agent_id: str
    task_registry: TaskRegistry
    file_state: FileReadState
    environment: Environment | None = None
    session_id: str | None = field(default=None, kw_only=True)
    library: "UserLibrary | None" = field(default=None, kw_only=True)
    web_search: "WebSearchConfig | None" = field(default=None, kw_only=True)
    shells: BackgroundShells = field(default_factory=BackgroundShells)
    shell_state: SessionShellState = field(default_factory=SessionShellState)
    call_id: str | None = field(default=None, kw_only=True)
    """本次调用的 tool_call_id；ToolScheduler 为每个调用设置，Agent 级的上下文中为 None。"""
    allowed_skills: tuple[str, ...] | None = field(default=None, kw_only=True)
    """允许加载的 skill 白名单；None 表示不限制。"""
    secret_resolver: "SecretResolver | None" = field(default=None, kw_only=True)
    """供需要解引用 SecretRef 的工具在最终执行点使用的凭据解析器。"""
    ledger: "WorkingLedger | None" = field(default=None, kw_only=True)
    """当前会话的确定性工作区账本（供 plan_update 等工具更新计划）。"""
    subagent_depth: int = field(default=0, kw_only=True)
    """当前所处的 Subagent 嵌套深度；顶层 Agent 为 0，默认最大深度为 1。"""
    subagent_semaphore: asyncio.Semaphore = field(default_factory=lambda: asyncio.Semaphore(3), kw_only=True)
    """单个父 Run 内并发 Subagent 数量上限信号量（默认 3）。"""
    subagent_runner: Callable[..., Awaitable[Any]] | None = field(default=None, kw_only=True)
    """由顶层 Agent 注入的进程内 Subagent 执行回调。"""

    @property
    def env(self) -> Environment:
        """工具所在 Agent 的执行环境。

        Raises:
            ToolError: Agent 创建时没有提供执行环境。
        """
        if self.environment is None:
            raise ToolError("This agent has no execution environment")
        return self.environment


class Tool(ABC, Generic[ArgsT, OutputT]):
    """一个模型可调用的工具。

    子类声明 `name`、`description`、`args_type` 并实现 `call`；其余成员都有默认值。
    `call` 返回类型化输出：`to_content(output)` 是模型看到的内容（文本，或文本与图片），输出的 JSON 写入
    tool 消息的 `metadata` 供 Client 渲染；业务失败抛出 `ToolError`。

    - `output_type` 与泛型参数 `OutputT` 一致，默认 `str`；文本输出不写 metadata。
      输出模型中标记 `exclude=True` 的字段只用于生成模型文本，不写入 metadata；
    - `display` 与 `result_summary` 是通用展示，分别从参数和 metadata 重算，因此
      `result_summary` 只能使用会写入 metadata 的字段；
    - `read_only` 且 `concurrent_safe` 的连续调用会并发执行，其余调用串行；
    - `start` 按调用决定执行模式：返回 None 时阻塞执行 `call`，返回任务体时作为后台任务运行，
      模型立即收到 task_id；默认由 `execution_mode` 决定；
      后台任务体必须返回文本，因为任务完成通知只承载文本；
    - `timeout` 为单次调用期限（秒），None 表示不限制。
    """

    name: ClassVar[str]
    description: ClassVar[str]
    args_type: type[ArgsT]
    output_type: ClassVar[Any] = str
    output_adapter: ClassVar[TypeAdapter[Any]]
    read_only: ClassVar[bool] = False
    concurrent_safe: ClassVar[bool] = False
    execution_mode: ClassVar[Literal["blocking", "background"]] = "blocking"
    task_kind: ClassVar[Literal["tool", "agent"]] = "tool"
    timeout: ClassVar[float | None] = None

    def __init_subclass__(cls, **kwargs: Any) -> None:
        super().__init_subclass__(**kwargs)
        cls.output_adapter = TypeAdapter(cls.output_type)

    @abstractmethod
    async def call(self, args: ArgsT, ctx: ToolContext) -> OutputT:
        """执行工具并返回输出。"""

    async def start(self, args: ArgsT, ctx: ToolContext, task_id: str) -> TaskExecutor | None:
        """决定本次调用的执行模式：None 表示阻塞执行 `call`，否则返回以 task_id 提交的后台任务体。

        默认 `blocking` 返回 None，`background` 返回运行 `call` 并转换为模型文本的任务体。
        需要在接受前完成准备（例如启动进程）的工具覆盖它；这里抛出的 `ToolError` 成为调用结果，
        不创建任务。不受 `timeout` 约束。
        """
        if self.execution_mode == "blocking":
            return None

        async def work() -> str:
            content = self.to_content(await self.call(args, ctx))
            if not isinstance(content, str):
                raise TypeError(f"Background tool {self.name} must return text content")
            return content

        return work

    def to_content(self, output: OutputT) -> ToolContent:
        """模型看到的工具结果；默认为文本原样或输出的 JSON。"""
        return output if isinstance(output, str) else self.output_adapter.dump_json(output).decode()

    def metadata(self, output: OutputT) -> JsonValue:
        """写入 tool 消息 metadata 的输出；文本输出与内容相同，不重复保存。"""
        return None if isinstance(output, str) else self.output_adapter.dump_python(output, mode="json")

    def display(self, args: ArgsT, cwd: Path | None) -> ToolDisplay:
        """调用的通用展示；`cwd` 是执行目录，用于把路径显示为相对路径。"""
        return ToolDisplay(title=self.name)

    def result_summary(self, output: OutputT) -> str | None:
        """成功结果的一行摘要。"""
        return None

    @property
    def parallel(self) -> bool:
        """是否可以与相邻的同类调用并发执行。"""
        return self.read_only and self.concurrent_safe and self.execution_mode == "blocking"

    def definition(self) -> JsonObject:
        """模型请求中声明的工具：Responses的函数工具。"""
        return {
            "type": "function",
            "name": self.name,
            "description": self.description,
            "parameters": self.args_type.model_json_schema(),
        }


type AnyTool = Tool[Any, Any]
