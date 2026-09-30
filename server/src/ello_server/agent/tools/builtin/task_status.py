"""task_status 工具：读取后台任务的当前状态。"""

from pathlib import Path

from ..base import Tool, ToolContext, ToolDisplay
from ._tasks import TaskIdArgs, TaskState, owned_task, task_display


class TaskStatusTool(Tool[TaskIdArgs, TaskState]):
    """读取后台任务状态。"""

    name = "task_status"
    description = "Read the current status of a background task."
    args_type = TaskIdArgs
    output_type = TaskState
    read_only = True
    concurrent_safe = True

    async def call(self, args: TaskIdArgs, ctx: ToolContext) -> TaskState:
        """返回任务状态。"""
        task_id = owned_task(args.task_id, ctx)
        return TaskState(task_id=task_id, status=ctx.task_registry.status(task_id))

    def display(self, args: TaskIdArgs, cwd: Path | None) -> ToolDisplay:
        """任务 ID。"""
        return task_display("Task status", args)

    def result_summary(self, output: TaskState) -> str:
        """任务状态。"""
        return output.status.value
