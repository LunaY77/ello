"""配置加载、模型档案映射与模型引用解析。"""

import re
from pathlib import Path

import pytest
from anthropic import AsyncAnthropic
from loguru import logger
from openai import AsyncOpenAI
from pydantic import SecretStr, ValidationError
from pydantic_ai.models.anthropic import AnthropicModel
from pydantic_ai.models.openai import OpenAIChatModel, OpenAIResponsesModel

from ello_server.config import ElloConfig
from ello_server.errors import ModelConfigError
from ello_server.models import ModelProfile
from ello_server.models.resolver import CatalogResolver

CONFIG = """
primary_model = "flash"

[model_retry]
request_max_retries = 4

[models.flash]
protocol = "anthropic"
auth_scheme = "bearer"
api_model = "deepseek-v4.1-flash-official"
base_url = "http://proxy.example/anthropic/v1"
api_key_env = "TEST_KEY"
context_window = 1000000
max_output_tokens = 8000
reasoning_effort = "max"
http_headers = { Venus-Sticky-Routing = "token" }

[models.gpt]
protocol = "openai"
endpoint = "responses"
api_model = "gpt-5.5"
api_key = "plain-secret"

[models.compat]
protocol = "openai"
endpoint = "chat"
api_model = "local"
base_url = "http://localhost:8000/v1"
"""


def write_config(tmp_path: Path, text: str, mode: int = 0o600) -> Path:
    """写入配置文件并设置权限。"""
    path = tmp_path / "config.toml"
    path.write_text(text, encoding="utf-8")
    path.chmod(mode)
    return path


@pytest.fixture
def config(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> ElloConfig:
    """写入并加载一份测试配置。"""
    monkeypatch.setenv("TEST_KEY", "secret")
    monkeypatch.setenv("OPENAI_API_KEY", "unused")
    return ElloConfig.load(write_config(tmp_path, CONFIG))


def test_config_reads_toml_sections(config: ElloConfig) -> None:
    assert config.primary_model == "flash"
    assert set(config.models) == {"flash", "gpt", "compat"}
    assert config.model_retry.request_max_retries == 4
    assert config.model_retry.stream_max_retries == 3


def test_missing_file_is_empty_config(tmp_path: Path) -> None:
    assert ElloConfig.load(tmp_path / "missing.toml") == ElloConfig()


@pytest.mark.parametrize(
    "text",
    [
        'workspace = "/ignored"',
        "[model_retry]\nattempts = 3",
        '[models.m]\nprotocol = "openai"\napi_model = "m"\nmax_output_token = 10',
    ],
)
def test_unknown_keys_are_rejected(tmp_path: Path, text: str) -> None:
    path = write_config(tmp_path, text)
    with pytest.raises(ValueError, match=f"^Invalid {re.escape(str(path))}:\n"):
        ElloConfig.load(path)


def test_invalid_toml_names_the_file(tmp_path: Path) -> None:
    path = write_config(tmp_path, "primary_model = ")
    with pytest.raises(ValueError, match=f"^Invalid {re.escape(str(path))}:\n"):
        ElloConfig.load(path)


def test_api_key_and_api_key_env_are_exclusive() -> None:
    with pytest.raises(ValidationError, match="either api_key or api_key_env"):
        ModelProfile(protocol="openai", api_model="m", api_key=SecretStr("k"), api_key_env="K")


def test_readable_config_logs_permission_warning(tmp_path: Path) -> None:
    records: list[str] = []
    handler = logger.add(records.append, level="WARNING", format="{message}")
    try:
        ElloConfig.load(write_config(tmp_path, "", mode=0o644))
        ElloConfig.load(write_config(tmp_path, "", mode=0o600))
    finally:
        logger.remove(handler)
    assert len(records) == 1 and "chmod 600" in records[0]


def test_roles_must_reference_profiles() -> None:
    with pytest.raises(ValidationError):
        ElloConfig.model_validate({"primary_model": "missing"})


def test_profile_settings_map_to_pydantic_ai() -> None:
    profile = ModelProfile(
        protocol="anthropic", api_model="m", max_output_tokens=100, reasoning_effort="max", prompt_cache=False
    )
    assert profile.settings() == {"max_tokens": 100, "thinking": "xhigh"}
    assert ModelProfile(protocol="openai", api_model="m", reasoning_effort="off").settings() == {"thinking": False}
    with pytest.raises(ValidationError):
        ModelProfile(protocol="anthropic", endpoint="chat", api_model="m")


def test_resolver_follows_role_profile_then_inference(config: ElloConfig) -> None:
    resolver = CatalogResolver(config.models, config.roles)
    primary = resolver.resolve("primary")
    assert isinstance(primary.model, AnthropicModel)
    assert primary.model.model_name == "deepseek-v4.1-flash-official"
    assert primary.settings == {
        "max_tokens": 8000,
        "thinking": "xhigh",
        "anthropic_cache_instructions": True,
        "anthropic_cache_tool_definitions": True,
        "anthropic_cache_messages": True,
    }
    assert primary.context_window == 1_000_000
    assert resolver.resolve("gpt").context_window is None
    assert resolver.resolve("flash") is primary
    assert isinstance(resolver.resolve("gpt").model, OpenAIResponsesModel)
    assert isinstance(resolver.resolve("compat").model, OpenAIChatModel)
    assert isinstance(resolver.resolve("openai-chat:gpt-4o").model, OpenAIChatModel)


def test_anthropic_client_uses_bearer_headers_and_no_sdk_retries(config: ElloConfig) -> None:
    model = CatalogResolver(config.models, config.roles).resolve("flash").model
    assert isinstance(model, AnthropicModel)
    client = model.client
    assert isinstance(client, AsyncAnthropic)
    assert client.auth_token == "secret"
    assert client.max_retries == 0
    assert client.default_headers["Venus-Sticky-Routing"] == "token"
    assert str(client.base_url).rstrip("/") == "http://proxy.example/anthropic"


def test_with_roles_shares_constructed_models(config: ElloConfig) -> None:
    base = CatalogResolver(config.models, config.roles)
    derived = base.with_roles({"primary": "gpt", "auxiliary": "flash"})
    assert isinstance(derived.resolve("primary").model, OpenAIResponsesModel)
    assert derived.resolve("auxiliary") is base.resolve("primary") is base.resolve("flash")
    assert base.resolve("gpt") is derived.resolve("primary")
    with pytest.raises(ModelConfigError):
        base.resolve("auxiliary")


@pytest.mark.parametrize("ref", ["auxiliary", "unknown"])
def test_unresolvable_references_raise_config_error(config: ElloConfig, ref: str) -> None:
    with pytest.raises(ModelConfigError):
        CatalogResolver(config.models, config.roles).resolve(ref)


def test_missing_api_key_is_config_error(config: ElloConfig, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("TEST_KEY")
    with pytest.raises(ModelConfigError, match="TEST_KEY"):
        CatalogResolver(config.models, config.roles).resolve("flash")


def test_plaintext_api_key_reaches_client(config: ElloConfig) -> None:
    model = CatalogResolver(config.models, config.roles).resolve("gpt").model
    assert isinstance(model, OpenAIResponsesModel) and isinstance(model.client, AsyncOpenAI)
    assert model.client.api_key == "plain-secret"


def test_prompt_cache_only_applies_to_anthropic() -> None:
    assert ModelProfile(protocol="openai", api_model="m").settings() == {}
    assert ModelProfile(protocol="anthropic", api_model="m").settings() == {
        "anthropic_cache_instructions": True,
        "anthropic_cache_tool_definitions": True,
        "anthropic_cache_messages": True,
    }
