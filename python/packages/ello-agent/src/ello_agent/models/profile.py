"""描述一个命名模型档案：协议、连接方式和默认请求参数，并映射为 LiteLLM 的 `acompletion` 参数。"""

import os
from typing import Any, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, SecretStr, model_validator

from ello_agent.errors import ModelConfigError

ReasoningEffort = Literal["off", "none", "minimal", "low", "medium", "high", "xhigh", "max"]
"""推理强度；`off` 表示不传 `reasoning_effort`（模型的默认行为），其余原样交给 LiteLLM。"""

# Anthropic 协议的 prompt cache：缓存 system 与最后一条消息，后者让多轮对话逐轮命中前缀。
_CACHE_POINTS = ({"location": "message", "role": "system"}, {"location": "message", "index": -1})


class ModelProfile(BaseModel):
    """`config.toml` 中 `[models.<name>]` 条目。

    `base_url` 包含 API 版本段（如 `.../anthropic/v1`、`.../openai/v1`）。`api_key`（明文）与
    `api_key_env`（环境变量名）二选一，都缺省时使用 LiteLLM 读取的 provider 默认环境变量。
    `endpoint = "responses"` 经 LiteLLM 的 Responses 桥接发送；`prompt_cache` 控制 Anthropic 协议档案是否
    开启 prompt cache；`image_input` 声明模型是否接受图片输入。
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

    def params(self) -> dict[str, Any]:
        """LiteLLM `acompletion` 的参数；LiteLLM 自身的重试关闭，重试由 RetryPolicy 负责。

        Raises:
            ModelConfigError: 档案声明的 api_key_env 未设置。
        """
        params: dict[str, Any] = {"model": self._litellm_model(), "num_retries": 0}
        headers = dict(self.http_headers)
        api_key = self._api_key()
        if self.protocol == "anthropic" and self.auth_scheme == "bearer" and api_key is not None:
            headers["Authorization"] = f"Bearer {api_key}"
        elif api_key is not None:
            params["api_key"] = api_key
        if self.base_url:
            params["api_base"] = self._api_base(self.base_url)
        if headers:
            params["extra_headers"] = headers
        if self.max_output_tokens is not None:
            params["max_tokens"] = self.max_output_tokens
        if self.reasoning_effort not in (None, "off"):
            params["reasoning_effort"] = self.reasoning_effort
            # 档案显式声明了推理强度：经代理或新上线的模型不在 LiteLLM 的模型表里，不让它因“不支持”拒绝。
            params["allowed_openai_params"] = ["reasoning_effort"]
        if self.protocol == "anthropic" and self.prompt_cache:
            params["cache_control_injection_points"] = [dict(point) for point in _CACHE_POINTS]
        return params

    def _litellm_model(self) -> str:
        if self.protocol == "anthropic":
            return f"anthropic/{self.api_model}"
        if self.endpoint == "responses":
            return f"openai/responses/{self.api_model}"
        return f"openai/{self.api_model}"

    def _api_base(self, base_url: str) -> str:
        # 档案的 base_url 与 OpenAI 约定一致，包含版本段；LiteLLM 会给 Anthropic 自行追加 /v1/messages。
        base = base_url.removesuffix("/")
        return base.removesuffix("/v1") if self.protocol == "anthropic" else base

    def _api_key(self) -> str | None:
        if self.api_key is not None:
            return self.api_key.get_secret_value()
        if self.api_key_env is None:
            return None
        if not (value := os.environ.get(self.api_key_env)):
            raise ModelConfigError(f"Environment variable {self.api_key_env} is not set")
        return value
