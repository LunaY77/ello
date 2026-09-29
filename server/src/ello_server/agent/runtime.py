"""AgentRuntime：创建 Agent 时显式装配的依赖；Agent 不从全局状态读取任何依赖。"""

from dataclasses import dataclass, field
from pathlib import Path
from typing import Protocol

from ello_server.models import ModelResolver, RetryPolicy

from .context import CompactionPolicy, MessageSource
from .definition import AgentDefaults
from .events import AgentEvent
from .tasks import TaskRegistry
from .tools import AnyTool


class EventSink(Protocol):
    """按发布顺序接收运行事件，用于 trace 和轨迹采集。"""

    def emit(self, event: AgentEvent) -> None:
        """记录一个事件；不得阻塞或抛出异常。"""
        ...


@dataclass(frozen=True)
class AgentRuntime:
    """可被多个 Agent 共享的 Engine 级依赖：模型解析、任务注册表、可选工具目录与观测 sink。

    `tools` 是可供 AgentDefinition.tools 选择的工具目录；内置工具总是可选。`home` 是
    `$ELLO_HOME`，用户级项目指令从这里读取，None 时不读取。执行环境等会话级依赖由
    create_agent 的参数传入。
    """

    model_resolver: ModelResolver
    task_registry: TaskRegistry = field(default_factory=TaskRegistry)
    tools: tuple[AnyTool, ...] = ()
    message_sources: tuple[MessageSource, ...] = ()
    event_sinks: tuple[EventSink, ...] = ()
    defaults: AgentDefaults = field(default_factory=AgentDefaults)
    retry: RetryPolicy = field(default_factory=RetryPolicy)
    compaction: CompactionPolicy = field(default_factory=CompactionPolicy)
    home: Path | None = None
