"""导出所有 Agent 都可以选用的内置工具；每个工具一个模块，共享代码位于下划线开头的模块。"""

from ..base import AnyTool
from ._diff import DiffHunk
from ._search import (
    DeepSeekSearchConfig,
    DeepSeekSearchProvider,
    GoogleGroundingProvider,
    GoogleSearchConfig,
    ProviderUnavailableError,
    SearchProvider,
    SearchProviderName,
    SearchRecency,
    SearchSource,
    SearchSupport,
    WebSearchArgs,
    WebSearchConfig,
    WebSearchResult,
)
from ._tasks import TaskIdArgs, TaskState
from .bash import BashArgs, BashOutput, BashTool
from .bash_output import BashOutputArgs, BashOutputTool, ShellOutput
from .edit import EditArgs, EditOutput, EditTool
from .glob import GlobArgs, GlobOutput, GlobTool
from .grep import (
    GrepArgs,
    GrepContentOutput,
    GrepCount,
    GrepCountOutput,
    GrepFilesOutput,
    GrepLine,
    GrepOutput,
    GrepTool,
)
from .memory_delete import MemoryDeleteArgs, MemoryDeleteTool
from .memory_read import MemoryReadArgs, MemoryReadOutput, MemoryReadTool
from .memory_write import MemoryWriteArgs, MemoryWriteOutput, MemoryWriteTool
from .plan_update import PlanStepInput, PlanUpdateArgs, PlanUpdateOutput, PlanUpdateTool
from .read import ReadArgs, ReadOutput, ReadTool
from .skill import SkillArgs, SkillOutput, SkillTool
from .spawn_subagent import (
    MAX_SUBAGENT_CONCURRENCY,
    MAX_SUBAGENT_DEPTH,
    SUBAGENT_ROLE_PROMPTS,
    SUBAGENT_ROLE_TOOLS,
    SpawnSubagentArgs,
    SpawnSubagentOutput,
    SpawnSubagentTool,
    SubagentModelTier,
    SubagentRole,
)
from .task_cancel import TaskCancelTool
from .task_status import TaskStatusTool
from .task_wait import TaskWaitOutput, TaskWaitTool
from .web_search import WebSearchTool
from .write import WriteArgs, WriteOutput, WriteTool

BUILTIN_TOOLS: tuple[AnyTool, ...] = (
    ReadTool(),
    WriteTool(),
    EditTool(),
    GlobTool(),
    GrepTool(),
    BashTool(),
    BashOutputTool(),
    SkillTool(),
    MemoryReadTool(),
    MemoryWriteTool(),
    MemoryDeleteTool(),
    TaskStatusTool(),
    TaskWaitTool(),
    TaskCancelTool(),
    WebSearchTool(),
    PlanUpdateTool(),
    SpawnSubagentTool(),
)

__all__ = [
    "BUILTIN_TOOLS",
    "MAX_SUBAGENT_CONCURRENCY",
    "MAX_SUBAGENT_DEPTH",
    "SUBAGENT_ROLE_PROMPTS",
    "SUBAGENT_ROLE_TOOLS",
    "BashArgs",
    "BashOutput",
    "BashOutputArgs",
    "BashOutputTool",
    "BashTool",
    "DeepSeekSearchConfig",
    "DeepSeekSearchProvider",
    "DiffHunk",
    "EditArgs",
    "EditOutput",
    "EditTool",
    "GlobArgs",
    "GlobOutput",
    "GlobTool",
    "GoogleGroundingProvider",
    "GoogleSearchConfig",
    "GrepArgs",
    "GrepContentOutput",
    "GrepCount",
    "GrepCountOutput",
    "GrepFilesOutput",
    "GrepLine",
    "GrepOutput",
    "GrepTool",
    "MemoryDeleteArgs",
    "MemoryDeleteTool",
    "MemoryReadArgs",
    "MemoryReadOutput",
    "MemoryReadTool",
    "MemoryWriteArgs",
    "MemoryWriteOutput",
    "MemoryWriteTool",
    "PlanStepInput",
    "PlanUpdateArgs",
    "PlanUpdateOutput",
    "PlanUpdateTool",
    "ProviderUnavailableError",
    "ReadArgs",
    "ReadOutput",
    "ReadTool",
    "SearchProvider",
    "SearchProviderName",
    "SearchRecency",
    "SearchSource",
    "SearchSupport",
    "ShellOutput",
    "SkillArgs",
    "SkillOutput",
    "SkillTool",
    "SpawnSubagentArgs",
    "SpawnSubagentOutput",
    "SpawnSubagentTool",
    "SubagentModelTier",
    "SubagentRole",
    "TaskCancelTool",
    "TaskIdArgs",
    "TaskState",
    "TaskStatusTool",
    "TaskWaitOutput",
    "TaskWaitTool",
    "WebSearchArgs",
    "WebSearchConfig",
    "WebSearchResult",
    "WebSearchTool",
    "WriteArgs",
    "WriteOutput",
    "WriteTool",
]
