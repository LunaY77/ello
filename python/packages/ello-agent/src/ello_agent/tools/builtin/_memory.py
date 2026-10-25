"""memory 工具共用：取得记忆目录、当前项目根，以及按项目根判断一条记忆是否可见。"""

from pathlib import Path

from ello_agent.errors import ToolError
from ello_agent.memory import MemoryList, MemoryStore, MemoryTopic, project_root

from ..base import ToolContext


def memory_store(ctx: ToolContext) -> MemoryStore:
    """Agent 的记忆目录。

    Raises:
        ToolError: Agent 没有用户级数据或用户没有记忆目录。
    """
    store = ctx.library.memory() if ctx.library is not None else None
    if store is None:
        raise ToolError("Memory is not available for this agent.")
    return store


async def current_project(ctx: ToolContext) -> Path | None:
    """当前项目根；Agent 没有执行环境（整理全部记忆的后台 Agent）时为 None，此时全部记忆可见。"""
    return await project_root(ctx.environment) if ctx.environment is not None else None


def find(listed: MemoryList, name: str, project: Path | None) -> MemoryTopic | None:
    """当前项目中可见的同名有效记忆；限定到其他项目的视为不存在。"""
    for topic in listed.topics:
        if topic.name == name:
            return topic if project is None or topic.project in (None, project) else None
    return None


def hidden(listed: MemoryList, name: str, project: Path | None) -> bool:
    """同名有效记忆存在、但限定到其他项目。"""
    return project is not None and any(t.name == name and t.project not in (None, project) for t in listed.topics)
