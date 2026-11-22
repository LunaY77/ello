"""`[memory]`：默认值、校验与抽取模型的缺省角色。"""

import pytest

from ello.config import ElloConfig, MemoryPolicy

PROFILE = {"api_model": "m", "base_url": "https://example.test/v1", "api_key_env": "K"}


def test_defaults() -> None:
    policy = ElloConfig().memory
    assert (policy.enabled, policy.extract, policy.extract_idle_minutes) == (True, True, 10)
    assert (policy.extract_max_window_tokens, policy.extract_max_turns) == (40000, 8)


def test_memory_model_prefers_explicit_then_auxiliary_then_primary() -> None:
    assert ElloConfig().memory_model == "auxiliary"
    with_aux = ElloConfig.model_validate(
        {"models": {"profiles": {"small": PROFILE}, "roles": {"primary": "small", "auxiliary": "small"}}}
    )
    assert with_aux.memory_model == "auxiliary"
    explicit = ElloConfig.model_validate(
        {"models": {"profiles": {"small": PROFILE}, "roles": {"primary": "small"}}, "memory": {"model": "small"}}
    )
    assert explicit.memory_model == "small"


@pytest.mark.parametrize(
    "fields", [{"extract_idle_minutes": 0}, {"extract_max_window_tokens": 10}, {"extract_max_turns": 0}, {"x": 1}]
)
def test_invalid_values_are_rejected(fields: dict[str, object]) -> None:
    with pytest.raises(ValueError):
        MemoryPolicy.model_validate(fields)
