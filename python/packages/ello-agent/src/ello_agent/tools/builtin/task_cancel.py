"""task_cancel 工具：请求取消后台任务。"""

from pathlib import Path

from ..base import Tool, ToolContext, ToolDisplay
from ._tasks import TaskIdArgs, TaskState, owned_task, task_display


class TaskCancelTool(Tool[TaskIdArgs, TaskState]):
    """请求取消后台任务。"""

    name = "task_cancel"
    description = "Request cancellation of a background task. Side effects already made are not undone."
    args_type = TaskIdArgs
    output_type = TaskState

    async def call(self, args: TaskIdArgs, ctx: ToolContext) -> TaskState:
        """返回取消请求后的任务状态。"""
        task_id = owned_task(args.task_id, ctx)
        return TaskState(task_id=task_id, status=ctx.task_registry.cancel(task_id))

    def display(self, args: TaskIdArgs, cwd: Path | None) -> ToolDisplay:
        """任务 ID。"""
        return task_display("Cancel task", args)

    def result_summary(self, output: TaskState) -> str:
        """取消请求后的任务状态。"""
        return output.status.value
