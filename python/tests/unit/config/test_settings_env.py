"""验证统一 Settings、.env 分层优先级、校验错误保留与 FileResolver。"""

from __future__ import annotations

import json
import math
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello.core.connectors import ConnectorsConfig, FeishuConfig
from ello.core.settings import FileResolver, MemoryPolicy, Settings, resolve_env_ref
from ello_agent.errors import ModelConfigError


def test_settings_precedence_os_env_over_cwd_dotenv_over_home_dotenv_over_toml(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    home = tmp_path / "home"
    home.mkdir()
    (home / "config.toml").write_text(
        'timezone = "UTC"\n[api]\nhost = "127.0.0.1"\nport = 8100\n[logging]\nlevel = "WARNING"\n',
        encoding="utf-8",
    )
    (home / ".env").write_text("ELLO_API__PORT=8200\nELLO_LOGGING__LEVEL=ERROR\n", encoding="utf-8")
    cwd_env = tmp_path / ".env"
    cwd_env.write_text("ELLO_API__PORT=8300\nELLO_TIMEZONE=Asia/Tokyo\n", encoding="utf-8")

    monkeypatch.setenv("ELLO_API__PORT", "8400")
    monkeypatch.delenv("ELLO_LOGGING__LEVEL", raising=False)
    monkeypatch.delenv("ELLO_TIMEZONE", raising=False)

    cfg = Settings.load(home / "config.toml", cwd_env=cwd_env)
    assert cfg.api.port == 8400  # OS Env 胜出
    assert cfg.timezone == "Asia/Tokyo"  # .env 胜过 config.toml
    assert cfg.logging.level == "ERROR"  # $ELLO_HOME/.env 胜过 config.toml
    assert cfg.api.host == "127.0.0.1"  # config.toml 胜过默认值


def test_validation_error_preserves_real_message_and_scopes_model_hint(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("ELLO_API__PORT", raising=False)
    cfg_path = tmp_path / "config.toml"
    cfg_path.write_text("[api]\nport = 99999\n", encoding="utf-8")
    with pytest.raises(ValueError) as exc_info:
        Settings.load(cfg_path, cwd_env=None)
    msg = str(exc_info.value)
    assert "api.port" in msg
    assert "less than or equal to 65535" in msg
    assert "[models.profiles.<name>]" not in msg

    cfg_path.write_text('[models.roles]\nprimary = "missing"\n', encoding="utf-8")
    with pytest.raises(ValueError) as model_exc:
        Settings.load(cfg_path, cwd_env=None)
    assert "Unknown model in [models.roles]" in str(model_exc.value)
    assert "[models.profiles.<name>]" in str(model_exc.value)


@pytest.mark.parametrize("bad_value", [math.inf, -math.inf, math.nan])
def test_memory_policy_rejects_inf_and_nan_idle_minutes(bad_value: float) -> None:
    with pytest.raises(ValidationError):
        MemoryPolicy(extract_idle_minutes=bad_value)


def test_file_resolver_distinguishes_failure_causes_and_preserves_cause(tmp_path: Path) -> None:
    missing = FileResolver(tmp_path / "missing.json", None)
    with pytest.raises(ModelConfigError) as missing_exc:
        missing.resolve_sync("primary")
    assert "Cannot read model file" in missing_exc.value.message
    assert isinstance(missing_exc.value.__cause__, OSError)

    bad_json = tmp_path / "bad.json"
    bad_json.write_text("{not-json", encoding="utf-8")
    with pytest.raises(ModelConfigError) as json_exc:
        FileResolver(bad_json, None).resolve_sync("primary")
    assert "Invalid model file" in json_exc.value.message
    assert isinstance(json_exc.value.__cause__, ValueError)

    unknown = tmp_path / "models.json"
    unknown.write_text(
        json.dumps(
            {
                "default": "m1",
                "base_url": "https://api.example.com/v1",
                "api_key": "sk-test",
                "models": [{"id": "m1", "name": "M1", "context": 1000, "output": 100, "images": True, "efforts": []}],
            }
        ),
        encoding="utf-8",
    )
    with pytest.raises(ModelConfigError, match="Unknown model 'nope'"):
        FileResolver(unknown, None).resolve_sync("nope")


def test_resolve_env_ref() -> None:
    env = {"MY_VAR": "ou_123"}
    assert resolve_env_ref("${MY_VAR}", env) == "ou_123"
    assert resolve_env_ref("${MISSING}", env) == ""
    assert resolve_env_ref("ou_literal", env) == "ou_literal"


def test_connectors_config_loading_env_override_and_immutability(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    cfg_path = tmp_path / "config.toml"
    cfg_path.write_text(
        '[connectors.feishu]\nowner_open_ids = ["ou_owner"]\nchunk_chars = 1200\n',
        encoding="utf-8",
    )
    monkeypatch.setenv("ELLO_CONNECTORS__FEISHU__CHUNK_CHARS", "2400")

    cfg = Settings.load(cfg_path, cwd_env=None)
    assert cfg.connectors.feishu is not None
    assert cfg.connectors.feishu.owner_open_ids == ("ou_owner",)
    assert cfg.connectors.feishu.chunk_chars == 2400

    with pytest.raises(ValidationError):
        cfg.connectors.feishu.chunk_chars = 500  # type: ignore[misc]
    with pytest.raises(ValidationError):
        ConnectorsConfig.model_validate({"unknown": 1})
    with pytest.raises(ValidationError):
        FeishuConfig.model_validate({"owner_open_ids": ("ou_owner",), "unknown": 1})


def test_legacy_channels_section_rejected_with_migration_hint(tmp_path: Path) -> None:
    cfg_path = tmp_path / "config.toml"
    cfg_path.write_text('[channels.feishu]\nowner_open_ids = ["ou_owner"]\n', encoding="utf-8")

    with pytest.raises(ValueError, match=r"use \[connectors\] instead of channels"):
        Settings.load(cfg_path, cwd_env=None)
