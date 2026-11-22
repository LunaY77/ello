"""live 测试共用的夹具：测试结束时删除复制进临时目录的配置。"""

from collections.abc import Iterator
from pathlib import Path

import pytest


@pytest.fixture(autouse=True)
def _remove_copied_config(tmp_path: Path) -> Iterator[None]:
    """测试结束后（无论成败）删除 tmp_path 下的 config.toml。

    它复制自本机配置，可能含 API key；pytest 会保留最近几次的临时目录。
    """
    yield
    for path in tmp_path.rglob("config.toml"):
        path.unlink(missing_ok=True)
