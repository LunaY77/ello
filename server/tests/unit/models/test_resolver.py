"""配置加载、模型档案映射与模型引用解析。"""

from pathlib import Path

import pytest
from anthropic import AsyncAnthropic
from pydantic import ValidationError
from pydantic_ai.models.anthropic import AnthropicModel
from pydantic_ai.models.openai import OpenAIChatModel, OpenAIResponsesModel

from ello_server.config import ElloConfig
from ello_server.errors import ModelConfigError
from ello_server.models import ModelProfile
from ello_server.models.resolver import CatalogResolver

CONFIG = """
primary_model: flash
workspace: {mount: /ignored}
models:
  flash:
    protocol: anthropic
    auth_scheme: bearer
    api_model: deepseek-v4.1-flash-official
    base_url: http://proxy.example/anthropic/v1
    api_key_env: TEST_KEY
    max_output_tokens: 8000
    reasoning_effort: max
    http_headers: {Venus-Sticky-Routing: token}
  gpt:
    protocol: openai
    endpoint: responses
    api_model: gpt-5.5
    api_key_env: TEST_KEY
  compat:
    protocol: openai
    endpoint: chat
    api_model: local
    base_url: http://localhost:8000/v1
model_retry:
  request_max_retries: 4
"""


@pytest.fixture
def config(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> ElloConfig:
    """写入并加载一份测试配置。"""
    monkeypatch.setenv("TEST_KEY", "secret")
    monkeypatch.setenv("OPENAI_API_KEY", "unused")
    path = tmp_path / "config.yaml"
    path.write_text(CONFIG, encoding="utf-8")
    return ElloConfig.load(path)


def test_config_reads_known_sections_and_ignores_others(config: ElloConfig) -> None:
    assert config.primary_model == "flash"
    assert set(config.models) == {"flash", "gpt", "compat"}
    assert config.model_retry.request_max_retries == 4
    assert config.model_retry.stream_max_retries == 3


def test_missing_file_is_empty_config(tmp_path: Path) -> None:
    assert ElloConfig.load(tmp_path / "missing.yaml") == ElloConfig()


def test_roles_must_reference_profiles() -> None:
    with pytest.raises(ValidationError):
        ElloConfig.model_validate({"primary_model": "missing"})


def test_profile_settings_map_to_pydantic_ai() -> None:
    profile = ModelProfile(protocol="anthropic", api_model="m", max_output_tokens=100, reasoning_effort="max")
    assert profile.settings() == {"max_tokens": 100, "thinking": "xhigh"}
    assert ModelProfile(protocol="openai", api_model="m", reasoning_effort="off").settings() == {"thinking": False}
    with pytest.raises(ValidationError):
        ModelProfile(protocol="anthropic", endpoint="chat", api_model="m")


def test_resolver_follows_role_profile_then_inference(config: ElloConfig) -> None:
    resolver = CatalogResolver(config)
    primary = resolver.resolve("primary")
    assert isinstance(primary.model, AnthropicModel)
    assert primary.model.model_name == "deepseek-v4.1-flash-official"
    assert primary.settings == {"max_tokens": 8000, "thinking": "xhigh"}
    assert resolver.resolve("flash") is primary
    assert isinstance(resolver.resolve("gpt").model, OpenAIResponsesModel)
    assert isinstance(resolver.resolve("compat").model, OpenAIChatModel)
    assert isinstance(resolver.resolve("openai-chat:gpt-4o").model, OpenAIChatModel)


def test_anthropic_client_uses_bearer_headers_and_no_sdk_retries(config: ElloConfig) -> None:
    model = CatalogResolver(config).resolve("flash").model
    assert isinstance(model, AnthropicModel)
    client = model.client
    assert isinstance(client, AsyncAnthropic)
    assert client.auth_token == "secret"
    assert client.max_retries == 0
    assert client.default_headers["Venus-Sticky-Routing"] == "token"
    assert str(client.base_url).rstrip("/") == "http://proxy.example/anthropic"


@pytest.mark.parametrize("ref", ["auxiliary", "unknown"])
def test_unresolvable_references_raise_config_error(config: ElloConfig, ref: str) -> None:
    with pytest.raises(ModelConfigError):
        CatalogResolver(config).resolve(ref)


def test_missing_api_key_is_config_error(config: ElloConfig, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("TEST_KEY")
    with pytest.raises(ModelConfigError, match="TEST_KEY"):
        CatalogResolver(config).resolve("flash")
