"""全部测试共用的 fixture：启用库日志、以 bundled rg 构造的工具 PATH。"""

from collections.abc import Iterator

import pytest
from loguru import logger

from ello_agent.environment import link_bundled_tools


@pytest.fixture(autouse=True)
def _enable_library_logging() -> Iterator[None]:
    """库在 import 时禁用自己的日志（只有装配根启用）；测试中启用，以便捕获 warning。"""
    for name in ("ello_agent", "ello"):
        logger.enable(name)
    yield


@pytest.fixture(scope="session")
def tool_env(tmp_path_factory: pytest.TempPathFactory) -> dict[str, str]:
    """只含系统目录与 bundled rg 链接的 PATH：工具测试的结果不受开发者 shell 的 PATH 影响。"""
    bin_dir = link_bundled_tools(tmp_path_factory.mktemp("run") / "bin")
    return {"PATH": f"/usr/bin:/bin:{bin_dir}", "HOME": str(tmp_path_factory.mktemp("home"))}
