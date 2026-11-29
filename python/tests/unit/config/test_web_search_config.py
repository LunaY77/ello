"""验证 `[web_search]` 配置子模型、TOML/Env 覆盖、.env 加载与边界校验。"""

from __future__ import annotations

import math
import os
from collections.abc import Iterator
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello.config import DeepSeekSearchConfig, GoogleSearchConfig, Settings, WebSearchConfig


@pytest.fixture(autouse=True)
def _isolate_env() -> Iterator[None]:
    """避免测试中 load_dotenv 写入的环境变量泄漏到后续用例。"""
    snapshot = dict(os.environ)
    try:
        yield
    finally:
        for key in set(os.environ) - set(snapshot):
            os.environ.pop(key, None)
        os.environ.update(snapshot)


def test_web_search_config_defaults_and_toml_loading(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    for key in list(os.environ):
        if key.startswith("ELLO_WEB_SEARCH"):
            monkeypatch.delenv(key, raising=False)

    defaults = Settings.load(tmp_path / "missing.toml", cwd_env=None).web_search
    assert defaults.enabled is True
    assert defaults.timeout_seconds == 25.0
    assert defaults.fallback_order == ("google", "deepseek")
    assert defaults.google == GoogleSearchConfig()
    assert defaults.deepseek == DeepSeekSearchConfig()

    cfg_path = tmp_path / "config.toml"
    cfg_path.write_text(
        """[web_search]
enabled = false
timeout_seconds = 12.5
fallback_order = ["deepseek", "google"]

[web_search.google]
model = "gemini-3-flash-preview"
api_key_env = "CUSTOM_GEMINI_KEY"
base_url = "https://gemini.example.invalid"

[web_search.deepseek]
model = "deepseek-chat"
api_key_env = "CUSTOM_DS_KEY"
base_url = "https://ds.example.invalid/v1"
""",
        encoding="utf-8",
    )
    loaded = Settings.load(cfg_path, cwd_env=None).web_search
    assert loaded.enabled is False
    assert loaded.timeout_seconds == 12.5
    assert loaded.fallback_order == ("deepseek", "google")
    assert loaded.google.model == "gemini-3-flash-preview"
    assert loaded.google.api_key_env == "CUSTOM_GEMINI_KEY"
    assert loaded.deepseek.base_url == "https://ds.example.invalid/v1"


def test_web_search_config_rejects_unknown_fields_and_invalid_timeout(tmp_path: Path) -> None:
    cfg_path = tmp_path / "config.toml"
    cfg_path.write_text("[web_search]\nunknown_key = 1\n", encoding="utf-8")
    with pytest.raises(ValueError, match="Extra inputs are not permitted"):
        Settings.load(cfg_path, cwd_env=None)

    cfg_path.write_text("[web_search.google]\nextra_field = true\n", encoding="utf-8")
    with pytest.raises(ValueError, match="Extra inputs are not permitted"):
        Settings.load(cfg_path, cwd_env=None)

    for bad in (0.0, -1.0, math.inf, math.nan):
        with pytest.raises(ValidationError):
            WebSearchConfig(timeout_seconds=bad)


def test_web_search_env_and_dotenv_loading_precedence(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    home = tmp_path / "home"
    home.mkdir()
    (home / "config.toml").write_text("[web_search]\ntimeout_seconds = 20.0\n", encoding="utf-8")
    (home / ".env").write_text(
        "GEMINI_API_KEY=from-home-dotenv\n"
        "DEEPSEEK_API_KEY=ds-from-home\n"
        "ELLO_API_TOKEN=tok-from-home\n"
        "ELLO_WEB_SEARCH__TIMEOUT_SECONDS=15.0\n",
        encoding="utf-8",
    )
    cwd_env = tmp_path / ".env"
    cwd_env.write_text("GEMINI_API_KEY=from-cwd-dotenv\n", encoding="utf-8")

    monkeypatch.delenv("GEMINI_API_KEY", raising=False)
    monkeypatch.delenv("DEEPSEEK_API_KEY", raising=False)
    monkeypatch.delenv("ELLO_API_TOKEN", raising=False)
    monkeypatch.delenv("ELLO_WEB_SEARCH__TIMEOUT_SECONDS", raising=False)

    cfg = Settings.load(home / "config.toml", cwd_env=cwd_env)
    assert cfg.web_search.timeout_seconds == 15.0
    assert os.environ["GEMINI_API_KEY"] == "from-cwd-dotenv"
    assert os.environ["DEEPSEEK_API_KEY"] == "ds-from-home"

    monkeypatch.setenv("GEMINI_API_KEY", "from-os-env")
    monkeypatch.setenv("ELLO_WEB_SEARCH__ENABLED", "false")
    cfg_os = Settings.load(home / "config.toml", cwd_env=cwd_env)
    assert cfg_os.web_search.enabled is False
    assert os.environ["GEMINI_API_KEY"] == "from-os-env"
