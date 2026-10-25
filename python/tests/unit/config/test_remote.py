"""`[remote]` 配置：远端监听的地址、workspace、TLS 与明文的约束。"""

from pathlib import Path

import pytest
from pydantic import ValidationError

from ello.config import ElloConfig, RemoteSettings


def test_defaults_listen_on_loopback_with_the_token_in_an_env_var(tmp_path: Path) -> None:
    settings = RemoteSettings(workspace=tmp_path)
    assert (settings.host, settings.port, settings.token_env) == ("127.0.0.1", 8765, "ELLO_REMOTE_TOKEN")
    assert not settings.tls


def test_plaintext_on_a_public_address_needs_an_explicit_opt_in(tmp_path: Path) -> None:
    with pytest.raises(ValidationError, match="tls_cert"):
        RemoteSettings(host="0.0.0.0", workspace=tmp_path)
    assert RemoteSettings(host="0.0.0.0", workspace=tmp_path, allow_plaintext=True).host == "0.0.0.0"
    assert RemoteSettings(host="::1", workspace=tmp_path).host == "::1"
    cert = RemoteSettings(host="0.0.0.0", workspace=tmp_path, tls_cert=tmp_path / "c", tls_key=tmp_path / "k")
    assert cert.tls


@pytest.mark.parametrize(
    "fields",
    [
        {"workspace": "relative/path"},
        {"tls_cert": "/c"},
        {"port": 70000},
        {"token": "inline"},
    ],
)
def test_invalid_remote_settings_are_rejected(tmp_path: Path, fields: dict[str, object]) -> None:
    with pytest.raises(ValidationError):
        RemoteSettings.model_validate({"workspace": str(tmp_path), **fields})


def test_remote_is_a_user_level_section(tmp_path: Path) -> None:
    config = ElloConfig.model_validate({"remote": {"workspace": str(tmp_path)}})
    assert config.remote is not None
    with pytest.raises(ValueError, match="not allowed in project config"):
        config.with_project(f'[remote]\nworkspace = "{tmp_path}"\n', origin="project")
