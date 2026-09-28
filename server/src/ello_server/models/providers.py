"""把模型档案或 `provider:model` 构造成 pydantic_ai Model；provider SDK 只在这里导入。

所有 SDK client 都关闭自带重试（`max_retries=0`），重试只由 RetryPolicy 负责一层。
"""

import os
from typing import Any

from anthropic import AsyncAnthropic
from openai import AsyncOpenAI
from pydantic_ai.models import Model, infer_model
from pydantic_ai.models.anthropic import AnthropicModel
from pydantic_ai.models.openai import OpenAIChatModel, OpenAIResponsesModel
from pydantic_ai.providers import Provider, infer_provider
from pydantic_ai.providers.anthropic import AnthropicProvider
from pydantic_ai.providers.openai import OpenAIProvider

from ello_server.errors import ModelConfigError

from .profile import ModelProfile


def build_model(profile: ModelProfile) -> Model:
    """按档案的协议和 endpoint 构造模型。

    Raises:
        ModelConfigError: 档案声明的 api_key_env 未设置。
    """
    api_key = _api_key(profile)
    if profile.protocol == "anthropic":
        bearer = profile.auth_scheme == "bearer"
        client = AsyncAnthropic(
            api_key=None if bearer else api_key,
            auth_token=api_key if bearer else None,
            base_url=_anthropic_base_url(profile.base_url),
            default_headers=profile.http_headers,
            max_retries=0,
        )
        return AnthropicModel(profile.api_model, provider=AnthropicProvider(anthropic_client=client))
    provider = OpenAIProvider(
        openai_client=AsyncOpenAI(
            api_key=api_key, base_url=profile.base_url, default_headers=profile.http_headers, max_retries=0
        )
    )
    if profile.endpoint == "chat":
        return OpenAIChatModel(profile.api_model, provider=provider)
    return OpenAIResponsesModel(profile.api_model, provider=provider)


def infer(ref: str) -> Model:
    """按 pydantic_ai 的 `provider:model` 约定构造模型，凭据来自 provider 默认环境变量。"""
    try:
        return infer_model(ref, provider_factory=_provider)
    except Exception as exc:
        raise ModelConfigError(f"Cannot build model {ref!r}: {exc}") from exc


def _provider(name: str) -> Provider[Any]:
    if name == "anthropic":
        return AnthropicProvider(anthropic_client=AsyncAnthropic(max_retries=0))
    if name == "openai":
        return OpenAIProvider(openai_client=AsyncOpenAI(max_retries=0))
    return infer_provider(name)


def _anthropic_base_url(base_url: str | None) -> str | None:
    # 档案的 base_url 与 OpenAI 约定一致，包含 API 版本段；Anthropic SDK 会自行追加 /v1/messages。
    return base_url.removesuffix("/").removesuffix("/v1") if base_url else None


def _api_key(profile: ModelProfile) -> str | None:
    if profile.api_key is not None:
        return profile.api_key.get_secret_value()
    if profile.api_key_env is None:
        return None
    if not (value := os.environ.get(profile.api_key_env)):
        raise ModelConfigError(f"Environment variable {profile.api_key_env} is not set")
    return value
