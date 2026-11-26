"""memory_read 工具：列出当前可见的记忆，或按名称读取一条记忆的正文与 revision。"""

from pathlib import Path
from typing import Literal

from pydantic import BaseModel, Field

from ello_agent.errors import MemoryNotFoundError
from ello_agent.memory import MemoryProblem, MemoryTopic

from ..base import Tool, ToolContext, ToolDisplay
from ._memory import current_project, memory_store


class MemoryReadArgs(BaseModel):
    """memory_read 参数。"""

    name: str | None = Field(
        default=None, description='Name of the memory to read, for example "commit-prefix". Omit to list all memories.'
    )


class MemoryReadOutput(BaseModel):
    """列表时为全部可见条目，单条时为一个条目与它的正文；正文只用于模型文本。"""

    kind: Literal["list", "topic"]
    topics: tuple[MemoryTopic, ...]
    problems: tuple[MemoryProblem, ...] = ()
    body: str | None = Field(default=None, exclude=True)


class MemoryReadTool(Tool[MemoryReadArgs, MemoryReadOutput]):
    """读取记忆目录的现状：每次调用都读磁盘，会话中由任何一方写入的记忆都能读到。"""

    name = "memory_read"
    description = (
        "Read your persistent memory. Without a name, list every memory visible in this project with its type, "
        "description, revision and last update. With a name, return that memory's full text and current revision. "
        "Read a memory before relying on its details, and always read it right before memory_write updates it "
        "or memory_delete removes it, so that you pass its current revision."
    )
    args_type = MemoryReadArgs
    output_type = MemoryReadOutput
    read_only = True
    concurrent_safe = True

    async def call(self, args: MemoryReadArgs, ctx: ToolContext) -> MemoryReadOutput:
        """列表或单条；名称不存在、限定到其他项目时抛 MemoryNotFoundError，无效文件抛 MemoryInvalidError。"""
        store = memory_store(ctx)
        project = await current_project(ctx)
        name = (args.name or "").strip()
        if not name:
            listed = await store.list(project)
            return MemoryReadOutput(kind="list", topics=listed.topics, problems=listed.problems)
        loaded = await store.read(name)
        if project is not None and loaded.topic.project not in (None, project):
            raise MemoryNotFoundError(
                f"Memory {name} does not exist. Call memory_read without a name to list memories."
            )
        return MemoryReadOutput(kind="topic", topics=(loaded.topic,), body=loaded.body)

    def to_content(self, output: MemoryReadOutput) -> str:
        """列表：计数行加条目行，有无效文件时末尾一行；单条：头部、描述，空一行后是正文。"""
        if output.kind == "topic":
            topic = output.topics[0]
            head = f"Memory {topic.name} ({topic.type}), rev {topic.revision}, updated {_date(topic)}, {_scope(topic)}"
            return f"{head}\nDescription: {topic.description}\n\n{output.body}"
        lines: list[str] = []
        if output.topics:
            count = len(output.topics)
            lines.append(f"{count} {'memory' if count == 1 else 'memories'}:")
            for topic in output.topics:
                only = ", this project only" if topic.project is not None else ""
                lines.append(
                    f"- {topic.name} ({topic.type}) rev {topic.revision}, updated {_date(topic)}{only}: "
                    f"{topic.description}"
                )
        else:
            lines.append("No memories yet.")
        if output.problems:
            skipped = "; ".join(f"{problem.file}: {problem.message}" for problem in output.problems)
            lines += ["", f"[Skipped invalid memory files: {skipped}]"]
        return "\n".join(lines)

    def display(self, args: MemoryReadArgs, cwd: Path | None) -> ToolDisplay:
        """记忆名称，或 list。"""
        return ToolDisplay(title="Memory", summary=(args.name or "").strip() or "list")

    def result_summary(self, output: MemoryReadOutput) -> str:
        """列表的条数，或读取的名称。"""
        if output.kind == "topic":
            return f"Read {output.topics[0].name}"
        count = len(output.topics)
        return f"{count} {'memory' if count == 1 else 'memories'}"


def _date(topic: MemoryTopic) -> str:
    return topic.updated_at.date().isoformat()


def _scope(topic: MemoryTopic) -> str:
    return "this project only" if topic.project is not None else "all projects"
