"""后台任务的查询、等待和取消工具；只能操作当前 Agent 自己的任务。"""

from pydantic import BaseModel, Field

from ello_server.errors import ToolError

from ..base import Tool, ToolContext, ToolOutput


class TaskIdArgs(BaseModel):
    """指定一个后台任务。"""

    task_id: str = Field(description="ID returned when the background task was accepted")


def _owned_task(args: TaskIdArgs, ctx: ToolContext) -> str:
    try:
        ref = ctx.task_registry.reference(args.task_id)
    except KeyError:
        raise ToolError(f"Task {args.task_id} not found") from None
    if ref.owner_agent_id != ctx.agent_id:
        raise ToolError(f"Task {args.task_id} belongs to another agent")
    return ref.task_id


class TaskStatusTool(Tool[TaskIdArgs]):
    """读取后台任务状态。"""

    name = "task_status"
    description = "Read the current status of a background task."
    args_type = TaskIdArgs
    read_only = True
    concurrent_safe = True

    async def call(self, args: TaskIdArgs, ctx: ToolContext) -> ToolOutput:
        """返回任务状态。"""
        task_id = _owned_task(args, ctx)
        return {"task_id": task_id, "status": ctx.task_registry.status(task_id).value}


class TaskWaitTool(Tool[TaskIdArgs]):
    """等待后台任务结束。"""

    name = "task_wait"
    description = "Wait until a background task finishes and return its result."
    args_type = TaskIdArgs
    read_only = True
    concurrent_safe = True

    async def call(self, args: TaskIdArgs, ctx: ToolContext) -> ToolOutput:
        """返回任务终态和结果正文。"""
        result = await ctx.task_registry.wait(_owned_task(args, ctx))
        return {"task_id": result.ref.task_id, "status": result.status.value, "content": result.content}


class TaskCancelTool(Tool[TaskIdArgs]):
    """请求取消后台任务。"""

    name = "task_cancel"
    description = "Request cancellation of a background task. Side effects already made are not undone."
    args_type = TaskIdArgs

    async def call(self, args: TaskIdArgs, ctx: ToolContext) -> ToolOutput:
        """返回取消请求后的任务状态。"""
        task_id = _owned_task(args, ctx)
        return {"task_id": task_id, "status": ctx.task_registry.cancel(task_id).value}


TASK_TOOLS: tuple[Tool[TaskIdArgs], ...] = (TaskStatusTool(), TaskWaitTool(), TaskCancelTool())
