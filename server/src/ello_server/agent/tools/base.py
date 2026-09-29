"""类型化工具：参数由 pydantic 模型声明，schema 与校验都从模型派生。"""

from abc import ABC, abstractmethod
from dataclasses import dataclass
from typing import TYPE_CHECKING, Any, ClassVar, Literal

from pydantic import BaseModel, JsonValue
from pydantic_ai.tools import ToolDefinition

from ello_server.agent.tasks import TaskRegistry
from ello_server.environment import Environment

if TYPE_CHECKING:
    from .builtin.files import FileReadState

type ToolOutput = JsonValue


@dataclass(frozen=True)
class ToolContext:
    """工具执行时可用的 Agent 身份和依赖；`file_state` 由同一 Agent 的全部工具共享。"""

    agent_id: str
    task_registry: TaskRegistry
    file_state: "FileReadState"
    environment: Environment | None = None


class Tool[ArgsT: BaseModel](ABC):
    """一个模型可调用的工具。

    子类声明 `name`、`description`、`args_type` 并实现 `call`。`call` 只返回内容，
    与模型调用的配对由 ToolScheduler 完成；业务失败抛出 `ToolError`。

    - `read_only` 且 `concurrent_safe` 的连续调用会并发执行，其余调用串行；
    - `execution_mode = "background"` 时 `call` 作为后台任务运行，模型立即收到 task_id；
    - `timeout` 为单次调用期限（秒），None 表示不限制。
    """

    name: ClassVar[str]
    description: ClassVar[str]
    args_type: type[ArgsT]
    read_only: ClassVar[bool] = False
    concurrent_safe: ClassVar[bool] = False
    execution_mode: ClassVar[Literal["blocking", "background"]] = "blocking"
    timeout: ClassVar[float | None] = None

    @abstractmethod
    async def call(self, args: ArgsT, ctx: ToolContext) -> ToolOutput:
        """执行工具并返回模型可读的结果。"""

    @property
    def parallel(self) -> bool:
        """是否可以与相邻的同类调用并发执行。"""
        return self.read_only and self.concurrent_safe and self.execution_mode == "blocking"

    def definition(self) -> ToolDefinition:
        """模型请求中声明的工具定义。"""
        return ToolDefinition(
            name=self.name, description=self.description, parameters_json_schema=self.args_type.model_json_schema()
        )


type AnyTool = Tool[Any]
