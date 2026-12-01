"""Ello Agent 框架的公共入口：一个 agent 在一个会话里怎么跑。

事件类型所在的 `ello_agent.events` 与 `ello_agent.tools` 也是公开模块。
"""

from loguru import logger

from .api import Agent, AgentConfig, AgentResult, create_agent, final_result
from .context import (
    Checkpoint,
    CompactionPolicy,
    ContextBuildRequest,
    Contribution,
    MessageLog,
    MessageSource,
    git_root,
)
from .definition import AgentDefaults, AgentDefinition, AgentSpec, load_agent_definition, load_agent_spec
from .events import AgentEvent, CompactionTrigger
from .images import UserInput
from .library import DirectoryLibrary, Instructions, UserLibrary
from .messages import Message, SourceCitation, UsageTotals
from .queue import QueueReceipt
from .runtime import AgentRuntime, EventSink
from .secrets import ResolvedSecret, SecretRef, SecretResolver
from .session.store import new_session_id
from .skills import SkillLoader
from .tasks import TaskRegistry
from .tools import AnyTool, Tool, ToolContext, ToolDisplay

__all__ = [
    "Agent",
    "AgentConfig",
    "AgentDefaults",
    "AgentDefinition",
    "AgentEvent",
    "AgentResult",
    "AgentRuntime",
    "AgentSpec",
    "AnyTool",
    "Checkpoint",
    "CompactionPolicy",
    "CompactionTrigger",
    "ContextBuildRequest",
    "Contribution",
    "DirectoryLibrary",
    "EventSink",
    "Instructions",
    "Message",
    "MessageLog",
    "MessageSource",
    "QueueReceipt",
    "ResolvedSecret",
    "SecretRef",
    "SecretResolver",
    "SkillLoader",
    "SourceCitation",
    "TaskRegistry",
    "Tool",
    "ToolContext",
    "ToolDisplay",
    "UsageTotals",
    "UserInput",
    "UserLibrary",
    "create_agent",
    "final_result",
    "git_root",
    "load_agent_definition",
    "load_agent_spec",
    "new_session_id",
]

__version__ = "0.1.0"

# 库导入时不输出日志；宿主的装配根 build 时再 enable。
logger.disable("ello_agent")
