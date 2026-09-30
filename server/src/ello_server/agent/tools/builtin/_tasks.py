"""后台任务工具共用的参数、输出与归属检查。"""

from pydantic import BaseModel, Field

from ello_server.agent.tasks import TaskStatus
from ello_server.errors import ToolError

from ..base import ToolContext, ToolDisplay


class TaskIdArgs(BaseModel):
    """指定一个后台任务。"""

    task_id: str = Field(description="ID returned when the background task was accepted")


class TaskState(BaseModel):
    """任务的当前状态。"""

    task_id: str
    status: TaskStatus


def owned_task(task_id: str, ctx: ToolContext) -> str:
    """要求任务存在且属于当前 Agent，返回任务 ID。

    Raises:
        ToolError: 任务不存在或属于其他 Agent。
    """
    try:
        ref = ctx.task_registry.reference(task_id)
    except KeyError:
        raise ToolError(f"Task {task_id} not found") from None
    if ref.owner_agent_id != ctx.agent_id:
        raise ToolError(f"Task {task_id} belongs to another agent")
    return ref.task_id


def task_display(title: str, args: TaskIdArgs) -> ToolDisplay:
    """任务工具的调用展示：标题加任务 ID。"""
    return ToolDisplay(title=title, summary=args.task_id)
