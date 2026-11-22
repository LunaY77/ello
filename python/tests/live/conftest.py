"""live 测试共用的临时配置夹具。"""

from pathlib import Path

import pytest

from tests.live.support import PROFILE, WriteConfig


@pytest.fixture
def write_config(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> WriteConfig:
    """只在 pytest 临时目录创建网关配置，凭据由调用者注入。"""
    monkeypatch.setenv("ELLO_HOME", str(tmp_path / "home"))

    def write(home: Path, extra: str = "") -> None:
        home.mkdir(parents=True, exist_ok=True)
        config = home / "config.toml"
        config.write_text(f'''[models.roles]
primary="{PROFILE}"
[models.profiles."{PROFILE}"]
api_model="fastai-deepseek/deepseek-v4.1-flash"
base_url="http://127.0.0.1:3425/v1"
api_key_env="ELLO_LIVE_KEY"
context_window=1000000
{extra}
''')
        config.chmod(0o600)

    return write
