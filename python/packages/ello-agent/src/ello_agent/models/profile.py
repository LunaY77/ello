"""描述一个命名模型档案：协议、连接方式和默认请求设置。"""

from typing import Literal, Self, cast

from pydantic import BaseModel, ConfigDict, Field, SecretStr, model_validator
from pydantic_ai.settings import ModelSettings, ThinkingLevel

ReasoningEffort = Literal["off", "none", "minimal", "low", "medium", "high", "xhigh", "max"]

# pydantic_ai 的统一 thinking 字段最高到 xhigh；更高的档位只能通过 provider 专属设置表达。
_THINKING: dict[ReasoningEffort, ThinkingLevel] = {
    "off": False,
    "none": False,
    "minimal": "minimal",
    "low": "low",
    "medium": "medium",
    "high": "high",
    "xhigh": "xhigh",
    "max": "xhigh",
}


# AnthropicModelSettings 的缓存开关；以字符串给出，本模块不导入 provider 模型。
_ANTHROPIC_CACHE = ("anthropic_cache_instructions", "anthropic_cache_tool_definitions", "anthropic_cache_messages")


class ModelProfile(BaseModel):
    """`config.toml` 中 `[models.<name>]` 条目。

    `base_url` 包含 API 版本段（如 `.../anthropic/v1`、`.../openai/v1`）。`api_key`（明文）与
    `api_key_env`（环境变量名）二选一，都缺省时使用 provider SDK 的默认环境变量。
    `prompt_cache` 控制 Anthropic 协议档案是否开启 prompt cache；`image_input` 声明模型是否接受图片输入。
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    protocol: Literal["anthropic", "openai"]
    endpoint: Literal["responses", "chat"] | None = None
    api_model: str = Field(min_length=1)
    base_url: str | None = None
    api_key: SecretStr | None = None
    api_key_env: str | None = None
    auth_scheme: Literal["x-api-key", "bearer"] = "x-api-key"
    http_headers: dict[str, str] = Field(default_factory=dict)
    context_window: int | None = Field(default=None, gt=0)
    max_output_tokens: int | None = Field(default=None, gt=0)
    reasoning_effort: ReasoningEffort | None = None
    prompt_cache: bool = True
    image_input: bool = True

    @model_validator(mode="after")
    def _check_protocol_fields(self) -> Self:
        if self.protocol == "anthropic" and self.endpoint is not None:
            raise ValueError("endpoint only applies to the openai protocol")
        if self.protocol == "openai" and self.auth_scheme != "x-api-key":
            raise ValueError("auth_scheme only applies to the anthropic protocol")
        if self.api_key is not None and self.api_key_env is not None:
            raise ValueError("Set either api_key or api_key_env, not both")
        return self

    def settings(self) -> ModelSettings:
        """把档案中的调用限制和缓存开关映射为 pydantic_ai 请求设置。"""
        settings: dict[str, object] = {}
        if self.max_output_tokens is not None:
            settings["max_tokens"] = self.max_output_tokens
        if self.reasoning_effort is not None:
            settings["thinking"] = _THINKING[self.reasoning_effort]
        if self.protocol == "anthropic" and self.prompt_cache:
            settings |= dict.fromkeys(_ANTHROPIC_CACHE, True)
        return cast(ModelSettings, settings)
