"""不可变的 Agent 声明，以及创建上下文提供的缺省值。"""

from typing import Any, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, field_validator

UNLIMITED = -1


def _validate_unique_tools(tools: tuple[str, ...] | None) -> tuple[str, ...] | None:
    if tools is not None and (not all(tools) or len(set(tools)) != len(tools)):
        raise ValueError("Tool names must be nonempty and unique")
    return tools


class AgentDefaults(BaseModel):
    """补全 AgentDefinition 中留空（None）的字段。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    model: str = Field(default="primary", min_length=1)
    tools: tuple[str, ...] = ()

    @field_validator("tools")
    @classmethod
    def _unique_tools(cls, tools: tuple[str, ...]) -> tuple[str, ...]:
        checked = _validate_unique_tools(tools)
        return () if checked is None else checked


class AgentDefinition(BaseModel):
    """Agent 的身份、提示词、模型、工具和运行预算。

    `model` 与 `tools` 为 None 时由 AgentDefaults 补全；`max_turns` 与 `max_runtime`
    取 -1 表示不限制。

    TODO(M1): 按定义限定可用的 skill；目前选择 `skill` 工具即可使用全部 skill。
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1)
    harness: Literal["native", "claude-code", "antigravity"] = "native"
    boundary: Literal["workspace", "full"] = "workspace"
    grants: tuple[str, ...] = ()
    delegable: bool = True
    description: str = ""
    prompt: str = ""
    model: str | None = Field(default=None, min_length=1)
    model_settings: dict[str, Any] | None = None
    tools: tuple[str, ...] | None = None
    max_turns: int = UNLIMITED
    max_runtime: float = Field(default=UNLIMITED, allow_inf_nan=False)

    @field_validator("tools")
    @classmethod
    def _unique_tools(cls, tools: tuple[str, ...] | None) -> tuple[str, ...] | None:
        return _validate_unique_tools(tools)

    @field_validator("max_turns", "max_runtime")
    @classmethod
    def _positive_or_unlimited(cls, value: float) -> float:
        if value != UNLIMITED and value <= 0:
            raise ValueError("Must be positive, or -1 for unlimited")
        return value

    def with_defaults(self, defaults: AgentDefaults) -> Self:
        """返回所有可补全字段都已确定的定义。"""
        return type(self).model_validate(
            {
                **self.model_dump(),
                "model": self.model or defaults.model,
                "tools": defaults.tools if self.tools is None else self.tools,
            }
        )
