"""Ello Agent 框架的公共入口：一个 agent 在一个会话里怎么跑。

事件类型所在的 `ello_agent.events` 与 `ello_agent.tools` 也是公开模块。
"""

from loguru import logger

from .api import Agent, AgentResult, create_agent, final_result
from .context import (
    Checkpoint,
    CompactionPolicy,
    ContextBuildRequest,
    Contribution,
    MessageLog,
    MessageSource,
    git_root,
)
from .definition import AgentDefaults, AgentDefinition, BuiltinCatalog, load_agent_definition, load_builtin_definition
from .events import AgentEvent, CompactionTrigger
from .images import UserInput
from .library import DirectoryLibrary, Instructions, UserLibrary
from .messages import Message, UsageTotals
from .queue import QueueReceipt
from .runtime import AgentRuntime, EventSink
from .session.store import new_session_id
from .tasks import TaskRegistry
from .tools import AnyTool, Tool, ToolContext, ToolDisplay

__all__ = [
    "new_session_id",
    "Agent",
    "AgentDefaults",
    "AgentDefinition",
    "AgentEvent",
    "CompactionTrigger",
    "DirectoryLibrary",
    "AgentResult",
    "AgentRuntime",
    "AnyTool",
    "BuiltinCatalog",
    "Checkpoint",
    "CompactionPolicy",
    "ContextBuildRequest",
    "Contribution",
    "EventSink",
    "Instructions",
    "Message",
    "MessageLog",
    "MessageSource",
    "QueueReceipt",
    "TaskRegistry",
    "Tool",
    "ToolContext",
    "ToolDisplay",
    "UsageTotals",
    "UserLibrary",
    "UserInput",
    "create_agent",
    "final_result",
    "git_root",
    "load_agent_definition",
    "load_builtin_definition",
]

__version__ = "0.1.0"

# 库导入时不输出日志；宿主的装配根 build 时再 enable。
logger.disable("ello_agent")
