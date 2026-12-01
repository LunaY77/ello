"""不可变的纯内核 AgentSpec、默认补全项与带宿主扩展属性的 AgentDefinition。"""

from typing import Any, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, field_validator

UNLIMITED = -1


def _validate_unique_names(names: tuple[str, ...] | None, label: str) -> tuple[str, ...] | None:
    if names is not None and (not all(names) or len(set(names)) != len(names)):
        raise ValueError(f"{label} names must be nonempty and unique")
    return names


class AgentDefaults(BaseModel):
    """补全 AgentSpec 中留空（None）的模型、工具与技能白名单字段。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    model: str = Field(default="primary", min_length=1)
    tools: tuple[str, ...] = ()
    allowed_skills: tuple[str, ...] | None = None

    @field_validator("tools")
    @classmethod
    def _unique_tools(cls, tools: tuple[str, ...]) -> tuple[str, ...]:
        checked = _validate_unique_names(tools, "Tool")
        return () if checked is None else checked

    @field_validator("allowed_skills")
    @classmethod
    def _unique_skills(cls, skills: tuple[str, ...] | None) -> tuple[str, ...] | None:
        return _validate_unique_names(skills, "Skill")


class AgentSpec(BaseModel):
    """纯内核 Agent 规格：身份、提示词、模型参数、工具集、技能白名单与运行预算。

    `model`、`tools` 与 `allowed_skills` 为 None 时可由 `AgentDefaults` 补全；
    `max_turns` 与 `max_runtime` 取 -1 表示不限制。不含任何宿主控制面字段。
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1)
    description: str = ""
    prompt: str = ""
    model: str | None = Field(default=None, min_length=1)
    model_settings: dict[str, Any] | None = None
    fast: bool = False
    tools: tuple[str, ...] | None = None
    allowed_skills: tuple[str, ...] | None = None
    max_turns: int = UNLIMITED
    max_runtime: float = Field(default=UNLIMITED, allow_inf_nan=False)

    @field_validator("tools")
    @classmethod
    def _unique_tools(cls, tools: tuple[str, ...] | None) -> tuple[str, ...] | None:
        return _validate_unique_names(tools, "Tool")

    @field_validator("allowed_skills")
    @classmethod
    def _unique_skills(cls, skills: tuple[str, ...] | None) -> tuple[str, ...] | None:
        return _validate_unique_names(skills, "Skill")

    @field_validator("max_turns", "max_runtime")
    @classmethod
    def _positive_or_unlimited(cls, value: float) -> float:
        if value != UNLIMITED and value <= 0:
            raise ValueError("Must be positive, or -1 for unlimited")
        return value

    def with_defaults(self, defaults: AgentDefaults) -> Self:
        """返回已补全可缺省字段的新规格。"""
        return type(self).model_validate(
            {
                **self.model_dump(),
                "model": self.model or defaults.model,
                "tools": defaults.tools if self.tools is None else self.tools,
                "allowed_skills": defaults.allowed_skills if self.allowed_skills is None else self.allowed_skills,
            }
        )


class AgentDefinition(AgentSpec):
    """带执行宿主扩展属性的 Agent 声明。"""

    harness: Literal["native", "claude-code", "antigravity"] = "native"
    boundary: Literal["workspace", "full"] = "workspace"
    grants: tuple[str, ...] = ()
    delegable: bool = True

    def to_spec(self) -> AgentSpec:
        """提取不含宿主字段的纯内核 AgentSpec。"""
        return AgentSpec.model_validate(self.model_dump(exclude={"harness", "boundary", "grants", "delegable"}))
