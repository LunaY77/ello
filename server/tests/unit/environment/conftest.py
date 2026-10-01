"""Environment 测试共用的执行环境。"""

from pathlib import Path

import pytest

from ello_server.environment import LocalEnvironment


@pytest.fixture
def env(tmp_path: Path) -> LocalEnvironment:
    """以 tmp_path 为执行目录的本机环境。"""
    return LocalEnvironment(tmp_path)
