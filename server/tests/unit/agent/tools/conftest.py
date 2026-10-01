"""内置工具测试共用的执行环境。"""

from pathlib import Path

import pytest

from ello_server.agent.tasks import TaskRegistry
from ello_server.agent.tools import FileReadState, ToolContext
from ello_server.environment import LocalEnvironment


@pytest.fixture
def ctx(tmp_path: Path, tool_env: dict[str, str]) -> ToolContext:
    """以 tmp_path 为执行目录、PATH 只含系统目录与 bundled rg 的工具上下文。"""
    return ToolContext("agent", TaskRegistry(), FileReadState(), LocalEnvironment(tmp_path, env=tool_env))
