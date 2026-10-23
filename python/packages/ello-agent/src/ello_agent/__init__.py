"""Ello Agent 框架的公共入口：一个 agent 在一个会话里怎么跑。

事件类型所在的 `ello_agent.events` 与 `ello_agent.tools` 也是公开模块。
"""

import os
import warnings

# 先于任何 litellm 导入：模型价格表用包内副本，导入时不联网。
os.environ.setdefault("LITELLM_LOCAL_MODEL_COST_MAP", "true")

import litellm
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
from .messages import ChatMessage, Message, ShellRun, UsageTotals
from .queue import QueueReceipt
from .runtime import AgentRuntime, EventSink
from .tasks import TaskRegistry
from .tools import AnyTool, Tool, ToolContext, ToolDisplay

__all__ = [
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
    "ChatMessage",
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
    "ShellRun",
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
# LiteLLM 默认向 stdout 打印调试提示（provider 列表等）；嵌入方的输出不应被它污染。
litellm.suppress_debug_info = True
# LiteLLM 自身的成功日志回调对 Responses 桥接的 usage 调用 model_dump 时发出序列化警告，响应不受影响。
warnings.filterwarnings(
    "ignore", message=r"(?s)Pydantic serializer warnings:.*Expected `ResponseAPIUsage`", category=UserWarning
)
