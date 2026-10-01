"""项目层配置：白名单、按键合并、角色只能引用用户层档案，错误指向项目配置路径。"""

import re

import pytest

from ello_server.config import ElloConfig

ORIGIN = "/repo/.ello/config.toml"

USER = ElloConfig.model_validate(
    {
        "primary_model": "flash",
        "models": {
            "flash": {"protocol": "anthropic", "api_model": "f", "api_key": "secret"},
            "pro": {"protocol": "anthropic", "api_model": "p", "api_key": "secret"},
        },
        "context": {"keep_recent_tokens": 1000, "compact_buffer_tokens": 500},
        "model_retry": {"request_max_retries": 5},
    }
)


def test_roles_map_role_names_to_profiles() -> None:
    assert USER.roles == {"primary": "flash", "auxiliary": None}


def test_project_overrides_roles_and_merges_sections_by_key() -> None:
    effective = USER.with_project(
        'primary_model = "pro"\nauxiliary_model = "flash"\n[context]\nkeep_recent_tokens = 42\n'
        "[model_retry]\nstream_max_retries = 1\n",
        origin=ORIGIN,
    )
    assert effective.roles == {"primary": "pro", "auxiliary": "flash"}
    assert (effective.context.keep_recent_tokens, effective.context.compact_buffer_tokens) == (42, 500)
    assert (effective.model_retry.request_max_retries, effective.model_retry.stream_max_retries) == (5, 1)
    assert effective.models == USER.models


def test_empty_project_file_is_the_user_config() -> None:
    assert USER.with_project("", origin=ORIGIN) == USER


def test_project_may_set_a_role_the_user_layer_left_unset() -> None:
    user = USER.model_copy(update={"primary_model": None})
    assert user.with_project('primary_model = "pro"', origin=ORIGIN).primary_model == "pro"


@pytest.mark.parametrize(
    ("text", "detail"),
    [
        ('[models.x]\nprotocol = "openai"\napi_model = "m"', "models"),
        ('api_key = "stolen"', "api_key"),
        ("unknown = 1", "unknown"),
        ("[context]\nbogus = 1", "bogus"),
        ('primary_model = "anthropic:claude"', "unknown profile"),
        ('primary_model = "missing"', "unknown profile"),
        ("primary_model = ", ""),
    ],
)
def test_invalid_project_config_names_the_project_file(text: str, detail: str) -> None:
    with pytest.raises(ValueError, match=f"^Invalid {re.escape(ORIGIN)}:\n") as info:
        USER.with_project(text, origin=ORIGIN)
    assert detail in str(info.value)


def test_forbidden_keys_list_the_allowed_keys() -> None:
    with pytest.raises(ValueError, match="allowed: auxiliary_model, context, model_retry, primary_model"):
        USER.with_project('[models.x]\nprotocol = "openai"\napi_model = "m"', origin=ORIGIN)
