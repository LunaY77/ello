"""Responses 连接和默认请求参数。"""

import os
from typing import Any, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, HttpUrl, SecretStr, TypeAdapter, model_validator

from ello_agent.errors import ModelConfigError

ReasoningEffort = Literal["none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"]
_HTTP_URL = TypeAdapter(HttpUrl)


class ModelProfile(BaseModel):
    """一个命名模型配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid", hide_input_in_errors=True)
    api_model: str = Field(min_length=1)
    base_url: str
    api_key: SecretStr | None = None
    api_key_env: str | None = Field(default=None, min_length=1)
    http_headers: dict[str, str] = Field(default_factory=dict)
    context_window: int | None = Field(default=None, gt=0)
    max_output_tokens: int | None = Field(default=None, gt=0)
    reasoning_effort: ReasoningEffort | None = None
    image_input: bool = True

    @model_validator(mode="after")
    def _check(self) -> Self:
        _HTTP_URL.validate_python(self.base_url)
        if self.api_key is not None and self.api_key_env is not None:
            raise ValueError("Set either api_key or api_key_env, not both")
        return self

    def params(self) -> dict[str, Any]:
        """解析凭据并生成请求参数。"""
        result: dict[str, Any] = {"model": self.api_model, "base_url": self.base_url}
        if self.api_key_env:
            if not (key := os.getenv(self.api_key_env)):
                raise ModelConfigError(f"Missing environment variable {self.api_key_env}")
            result["api_key"] = key
        elif self.api_key:
            result["api_key"] = self.api_key.get_secret_value()
        if self.http_headers:
            result["extra_headers"] = dict(self.http_headers)
        if self.max_output_tokens is not None:
            result["max_output_tokens"] = self.max_output_tokens
        if self.reasoning_effort is not None:
            result["reasoning_effort"] = self.reasoning_effort
        return result
