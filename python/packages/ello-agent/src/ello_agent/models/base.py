"""Agent 依赖的模型解析端口：解析结果是 LiteLLM 的请求参数，加上发起请求的 completion 函数。"""

from collections.abc import Awaitable, Callable, Mapping
from dataclasses import dataclass, field, replace
from typing import Any, Protocol, Self

import litellm

type Completion = Callable[..., Awaitable[Any]]
"""与 `litellm.acompletion` 同签名的函数：也可以是 `litellm.Router().acompletion` 或测试替身。"""


@dataclass(frozen=True)
class ResolvedModel:
    """可直接发起请求的模型：`acompletion` 的参数（至少含 `model`）、上下文窗口与是否接受图片。

    `params` 不含 `messages`、`tools`、`stream`，它们由 Agent 在每次请求时给出。`context_window`
    为 None 表示档案没有声明窗口大小。
    """

    params: Mapping[str, Any]
    context_window: int | None = None
    image_input: bool = True
    completion: Completion = field(default=litellm.acompletion)

    @property
    def name(self) -> str:
        """LiteLLM 模型名（`provider/model`）。"""
        return str(self.params["model"])

    def with_params(self, *overrides: Mapping[str, Any] | None) -> Self:
        """在请求参数上依次叠加覆盖（定义、会话）；值为 None 的键表示删去该参数。"""
        params = dict(self.params)
        for override in overrides:
            for key, value in (override or {}).items():
                if value is None:
                    params.pop(key, None)
                else:
                    params[key] = value
        return replace(self, params=params)


class ModelResolver(Protocol):
    """把 AgentDefinition.model 中的引用解析为具体模型。"""

    def resolve(self, ref: str) -> ResolvedModel:
        """解析角色名、档案名或 LiteLLM 模型名（`provider/model`）。

        Raises:
            ModelConfigError: 引用无法解析或档案配置不完整。
        """
        ...


@dataclass(frozen=True)
class StaticResolver:
    """总是返回同一个模型；用于测试和嵌入式调用方。"""

    model: ResolvedModel

    def resolve(self, ref: str) -> ResolvedModel:
        """忽略引用，返回固定模型。"""
        return self.model
