"""AgentRuntime：创建 Agent 时显式装配的依赖；Agent 不从全局状态读取任何依赖。"""

from collections.abc import Iterable
from dataclasses import dataclass, field
from types import TracebackType
from typing import TYPE_CHECKING, Protocol, Self

from ello_agent.models import ModelClientPool, ModelResolver, RetryPolicy

from .context import CompactionPolicy
from .definition import AgentDefaults
from .events import AgentEvent
from .secrets import SecretResolver
from .tasks import TaskRegistry
from .tools import BUILTIN_TOOLS, AnyTool, ToolGate, ToolRegistry
from .tools.builtin._search import WebSearchConfig

if TYPE_CHECKING:
    from .library import UserLibrary


class EventSink(Protocol):
    """按发布顺序接收运行事件，用于 trace 和轨迹采集。"""

    def emit(self, event: AgentEvent) -> None:
        """记录一个事件；不得阻塞或抛出异常。"""
        ...


@dataclass(frozen=True)
class AgentRuntime:
    """可被多个 Agent 共享的进程级依赖：模型解析、共享连接池、任务注册表、工具目录与观测 sink。

    `tools` 是可供 `AgentSpec.tools` 选择的工具目录；内置工具总是可选。`library` 提供用户级指令与
    用户级 skill，None 时只有项目级。执行环境、会话级 MessageSource 等依赖由 `create_agent` 参数传入。
    """

    model_resolver: ModelResolver
    client_pool: ModelClientPool = field(default_factory=ModelClientPool)
    task_registry: TaskRegistry = field(default_factory=TaskRegistry)
    tools: tuple[AnyTool, ...] = ()
    event_sinks: tuple[EventSink, ...] = ()
    defaults: AgentDefaults = field(default_factory=AgentDefaults)
    retry: RetryPolicy = field(default_factory=RetryPolicy)
    compaction: CompactionPolicy = field(default_factory=CompactionPolicy)
    library: "UserLibrary | None" = None
    web_search: WebSearchConfig = field(default_factory=WebSearchConfig)
    tool_gate: ToolGate | None = None
    secret_resolver: SecretResolver | None = None

    def tool_names(self) -> tuple[str, ...]:
        """返回本次装配目录中全部可用工具名称（含内置工具）。"""
        return tuple(dict.fromkeys(tool.name for tool in (*self.tools, *BUILTIN_TOOLS)))

    def select_tools(self, names: Iterable[str]) -> ToolRegistry:
        """从本次装配的目录中选择角色可用的工具。"""
        return ToolRegistry((*self.tools, *BUILTIN_TOOLS)).select(names)

    async def aclose(self) -> None:
        """释放运行时持有的模型解析器与共享模型连接池，保证无连接泄漏。"""
        try:
            await self.model_resolver.aclose()
        finally:
            await self.client_pool.aclose()

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self, exc_type: type[BaseException] | None, exc: BaseException | None, traceback: TracebackType | None
    ) -> None:
        await self.aclose()
