"""AgentRuntime：创建 Agent 时显式装配的依赖；Agent 不从全局状态读取任何依赖。"""

from collections.abc import Iterable
from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Protocol

from ello_agent.models import ModelResolver, RetryPolicy

from .context import CompactionPolicy
from .definition import AgentDefaults
from .events import AgentEvent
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
    """可被多个 Agent 共享的进程级依赖：模型解析、任务注册表、可选工具目录与观测 sink。

    `tools` 是可供 AgentDefinition.tools 选择的工具目录；内置工具总是可选。`library` 提供用户级指令与
    用户级 skill，None 时只有项目级。执行环境、会话级 MessageSource 等依赖由 create_agent 的参数传入。
    """

    model_resolver: ModelResolver
    task_registry: TaskRegistry = field(default_factory=TaskRegistry)
    tools: tuple[AnyTool, ...] = ()
    event_sinks: tuple[EventSink, ...] = ()
    defaults: AgentDefaults = field(default_factory=AgentDefaults)
    retry: RetryPolicy = field(default_factory=RetryPolicy)
    compaction: CompactionPolicy = field(default_factory=CompactionPolicy)
    library: "UserLibrary | None" = None
    web_search: WebSearchConfig = field(default_factory=WebSearchConfig)
    tool_gate: ToolGate | None = None

    def select_tools(self, names: Iterable[str]) -> ToolRegistry:
        """从本次装配的目录中选择角色可用的工具。"""
        return ToolRegistry((*self.tools, *BUILTIN_TOOLS)).select(names)

    async def aclose(self) -> None:
        """释放运行时持有的模型连接池等资源。"""
        await self.model_resolver.aclose()
