"""live 测试共用的临时配置夹具。"""

from pathlib import Path

import pytest

from ello.assembly import Paths
from tests.live.support import PROFILE, WriteConfig


@pytest.fixture
def write_config(request: pytest.FixtureRequest) -> WriteConfig:
    """复制本机配置到指定的临时 ELLO_HOME，并在测试结束时删除副本。"""

    def write(home: Path, extra: str = "") -> None:
        home.mkdir(parents=True, exist_ok=True)
        source = Paths.from_env().config.read_text()
        lines = [line for line in source.splitlines() if not line.startswith("primary_model")]
        config = home / "config.toml"
        with config.open("w") as target:
            request.addfinalizer(lambda: config.unlink(missing_ok=True))
            target.write(f'primary_model = "{PROFILE}"\n' + "\n".join(lines) + f"\n{extra}\n")
        config.chmod(0o600)

    return write
