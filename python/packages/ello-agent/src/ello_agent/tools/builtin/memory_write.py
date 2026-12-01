"""memory_write 工具：创建一条记忆，或以当前 revision 整体覆盖一条已有记忆。"""

from pathlib import Path
from typing import Literal

from pydantic import BaseModel, Field

from ello_agent.errors import MemoryConflictError, ToolError
from ello_agent.memory import MemoryChange, MemoryType, TopicDraft
from ello_agent.memory.model import TopicBody, TopicDescription, TopicName

from ..base import Tool, ToolContext, ToolDisplay
from ._memory import current_project, find, hidden, memory_store


class MemoryWriteArgs(BaseModel):
    """memory_write 参数；字段规则与 topic 文件相同，违反时模型收到修正提示。"""

    name: TopicName = Field(description='Lowercase words joined by hyphens, for example "commit-prefix"')
    description: TopicDescription = Field(description="One line shown in the memory index")
    type: MemoryType
    body: TopicBody = Field(description="Full text of the memory")
    scope: Literal["global", "project"] = Field(
        default="global", description='"project" to limit the memory to the current project, "global" otherwise'
    )
    expected_revision: str | None = Field(
        default=None, description="Revision from memory_read when updating; omit when creating"
    )


class MemoryWriteOutput(MemoryChange):
    """已提交的修改；`unchanged` 表示写入的内容与当前文件相同。"""

    unchanged: bool = False


class MemoryWriteTool(Tool[MemoryWriteArgs, MemoryWriteOutput]):
    """写入一条记忆；revision 在 store 的锁内比较，并发修改时恰好一方成功。"""

    name = "memory_write"
    description = (
        "Save a memory that will help you in future sessions with this user, or update one. "
        "Memories are for facts that stay useful across conversations:\n"
        "- user: who the user is, their role, expertise and how they like to communicate.\n"
        '- feedback: corrections and explicit preferences about how to work, such as "always use English commit '
        'messages". Include a "**Why:**" line and a "**How to apply:**" line in the body.\n'
        "- project: goals, constraints and deadlines of ongoing work that are not visible in the code. "
        'Include "**Why:**" and "**How to apply:**" lines.\n'
        "- reference: where to find external information, such as dashboards, documents or issue trackers.\n"
        "Do not save what can be read from the code, git history or project instructions, temporary state of the "
        "current task, guesses, or secrets such as tokens and passwords. Convert relative dates to absolute dates.\n"
        "Before creating a memory, check the index in the system prompt; update an existing memory instead of "
        "creating a near-duplicate. To update, call memory_read first and pass its revision as expected_revision; "
        'the body you write replaces the old body entirely. Use scope "project" for conventions that only apply '
        'to the current repository, and "global" for facts that hold everywhere. '
        "When the user asks you to remember something, save it right away."
    )
    args_type = MemoryWriteArgs
    output_type = MemoryWriteOutput

    async def call(self, args: MemoryWriteArgs, ctx: ToolContext) -> MemoryWriteOutput:
        """确定 project 后写入；冲突、已满时抛出对应的记忆错误。"""
        store = memory_store(ctx)
        project = await current_project(ctx)
        listed = await store.list()
        existing_maintenance = "auto"
        if args.expected_revision is not None:
            if hidden(listed, args.name, project):
                raise MemoryConflictError(f"Memory {args.name} no longer exists.")
            existing = find(listed, args.name, project)
            if existing is not None:
                existing_maintenance = existing.maintenance
            if project is None and existing is not None:
                scoped = existing.project  # 没有项目根时保留原有限定
            else:
                scoped = _scoped(args.scope, project)
        else:
            if hidden(listed, args.name, project):
                raise MemoryConflictError(
                    f"A memory named {args.name} already exists in another project. Choose a different name."
                )
            scoped = _scoped(args.scope, project)
        draft = TopicDraft(
            name=args.name,
            description=args.description,
            type=args.type,
            body=args.body,
            project=scoped,
            maintenance=existing_maintenance,
        )
        change = await store.write(draft, expected_revision=args.expected_revision)
        unchanged = change.operation == "updated" and change.revision == args.expected_revision
        return MemoryWriteOutput(**change.model_dump(), unchanged=unchanged)

    def to_content(self, output: MemoryWriteOutput) -> str:
        """一行结果：Created、Updated 或 unchanged。"""
        if output.unchanged:
            return f"Memory {output.name} is unchanged (rev {output.revision})."
        verb = "Created" if output.operation == "created" else "Updated"
        return f"{verb} memory {output.name} (rev {output.revision})."

    def display(self, args: MemoryWriteArgs, cwd: Path | None) -> ToolDisplay:
        """记忆名称。"""
        return ToolDisplay(title="Write memory", summary=args.name)

    def result_summary(self, output: MemoryWriteOutput) -> str:
        """created 或 updated 加名称。"""
        return f"{output.operation} {output.name}"


def _scoped(scope: Literal["global", "project"], project: Path | None) -> Path | None:
    if scope == "global":
        return None
    if project is None:
        raise ToolError('This agent has no project; use scope "global".')
    return project
