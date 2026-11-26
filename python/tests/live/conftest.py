"""live 测试共用的临时配置夹具。"""

import json
import os
from pathlib import Path

import pytest

from tests.live.support import PROFILE, WriteConfig

DEFAULT_BASE_URL = "http://127.0.0.1:3425/v1"
DEFAULT_MODEL = "fastai-deepseek/deepseek-v4.1-flash"


def _resolve_api_key_env() -> str:
    """按优先级解析供配置引用的 API key 环境变量名（不读取或写入明文值）。"""
    if os.environ.get("ELLO_LIVE_API_KEY"):
        return "ELLO_LIVE_API_KEY"
    if os.environ.get("ELLO_LIVE_KEY"):
        return "ELLO_LIVE_KEY"
    indirect = os.environ.get("ELLO_LIVE_API_KEY_ENV", "").strip()
    if indirect:
        return indirect
    return "ELLO_LIVE_API_KEY"


@pytest.fixture
def write_config(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> WriteConfig:
    """只在 pytest 临时目录创建网关/模型配置，凭据由调用者通过环境变量注入。"""
    monkeypatch.setenv("ELLO_HOME", str(tmp_path / "home"))
    base_url = os.environ.get("ELLO_LIVE_BASE_URL") or DEFAULT_BASE_URL
    api_model = os.environ.get("ELLO_LIVE_MODEL") or DEFAULT_MODEL
    api_key_env = _resolve_api_key_env()

    def write(home: Path, extra: str = "") -> None:
        home.mkdir(parents=True, exist_ok=True)
        config = home / "config.toml"
        config.write_text(f"""[models.roles]
primary={json.dumps(PROFILE)}
[models.profiles.{json.dumps(PROFILE)}]
api_model={json.dumps(api_model)}
base_url={json.dumps(base_url)}
api_key_env={json.dumps(api_key_env)}
context_window=1000000
{extra}
""")
        config.chmod(0o600)

    return write
