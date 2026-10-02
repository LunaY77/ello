"""定义 Agent 依赖的模型解析端口；本模块不导入任何 provider SDK。"""

from dataclasses import dataclass, field
from typing import Protocol

from pydantic_ai.models import Model
from pydantic_ai.settings import ModelSettings


@dataclass(frozen=True)
class ResolvedModel:
    """可直接发起请求的模型，以及来自模型档案的默认请求设置、上下文窗口和是否接受图片。

    `context_window` 为 None 表示档案没有声明窗口大小。
    """

    model: Model
    settings: ModelSettings = field(default_factory=ModelSettings)
    context_window: int | None = None
    image_input: bool = True


class ModelResolver(Protocol):
    """把 AgentDefinition.model 中的引用解析为具体模型。"""

    def resolve(self, ref: str) -> ResolvedModel:
        """解析角色名、档案名或 `provider:model`。

        Raises:
            ModelConfigError: 引用无法解析或档案配置不完整。
        """
        ...


@dataclass(frozen=True)
class StaticResolver:
    """总是返回同一个模型；用于测试和嵌入式调用方。"""

    model: Model
    settings: ModelSettings = field(default_factory=ModelSettings)
    context_window: int | None = None
    image_input: bool = True

    def resolve(self, ref: str) -> ResolvedModel:
        """忽略引用，返回固定模型。"""
        return ResolvedModel(self.model, self.settings, self.context_window, self.image_input)
