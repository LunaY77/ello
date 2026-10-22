"""task_wait 工具：等待后台任务结束。"""

from pathlib import Path

from ..base import Tool, ToolContext, ToolDisplay
from ._tasks import TaskIdArgs, TaskState, owned_task, task_display


class TaskWaitOutput(TaskState):
    """任务终态和结果正文；没有正文时为 None。"""

    content: str | None


class TaskWaitTool(Tool[TaskIdArgs, TaskWaitOutput]):
    """等待后台任务结束。"""

    name = "task_wait"
    description = "Wait until a background task finishes and return its result."
    args_type = TaskIdArgs
    output_type = TaskWaitOutput
    read_only = True
    concurrent_safe = True

    async def call(self, args: TaskIdArgs, ctx: ToolContext) -> TaskWaitOutput:
        """返回任务终态和结果正文。"""
        result = await ctx.task_registry.wait(owned_task(args.task_id, ctx))
        return TaskWaitOutput(task_id=result.ref.task_id, status=result.status, content=result.content)

    def display(self, args: TaskIdArgs, cwd: Path | None) -> ToolDisplay:
        """任务 ID。"""
        return task_display("Wait for task", args)

    def result_summary(self, output: TaskWaitOutput) -> str:
        """任务终态。"""
        return output.status.value
