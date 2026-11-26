"""memory_delete 工具：以当前 revision 删除一条记忆。"""

from pathlib import Path

from loguru import logger
from pydantic import BaseModel, Field

from ello_agent.errors import MemoryInvalidError, MemoryNotFoundError
from ello_agent.memory import MemoryChange, MemoryStore

from ..base import Tool, ToolContext, ToolDisplay
from ._memory import current_project, memory_store


class MemoryDeleteArgs(BaseModel):
    """memory_delete 参数。"""

    name: str = Field(min_length=1, description="Name of the memory to delete")
    expected_revision: str = Field(min_length=1, description="Revision from memory_read")


class MemoryDeleteTool(Tool[MemoryDeleteArgs, MemoryChange]):
    """删除一条记忆（含无效文件）；限定到其他项目的视为不存在。"""

    name = "memory_delete"
    description = (
        "Delete a memory that is wrong, outdated or no longer useful, or that the user asked you to forget. "
        "Call memory_read first and pass the memory's current revision as expected_revision. "
        "To correct a memory, prefer memory_write over deleting and recreating it."
    )
    args_type = MemoryDeleteArgs
    output_type = MemoryChange

    async def call(self, args: MemoryDeleteArgs, ctx: ToolContext) -> MemoryChange:
        """删除；不存在时抛 MemoryNotFoundError，revision 不一致时抛 MemoryConflictError。"""
        store = memory_store(ctx)
        name = args.name.strip()
        project = await current_project(ctx)
        if project is not None:
            await _ensure_visible(store, name, project)
        return await store.delete(name, expected_revision=args.expected_revision)

    def to_content(self, output: MemoryChange) -> str:
        """一行结果。"""
        return f"Deleted memory {output.name}."

    def display(self, args: MemoryDeleteArgs, cwd: Path | None) -> ToolDisplay:
        """记忆名称。"""
        return ToolDisplay(title="Delete memory", summary=args.name.strip())

    def result_summary(self, output: MemoryChange) -> str:
        """deleted 加名称。"""
        return f"deleted {output.name}"


async def _ensure_visible(store: MemoryStore, name: str, project: Path) -> None:
    try:
        loaded = await store.read(name)
    except MemoryInvalidError as exc:
        logger.debug("Allowing delete of invalid memory {}: {}", name, exc)
        return
    if loaded.topic.project not in (None, project):
        raise MemoryNotFoundError(f"Memory {name} does not exist.")
