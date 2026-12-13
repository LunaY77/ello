"""内置工具测试共用的执行环境。"""

import os
import shutil
import sys
from pathlib import Path

import pytest

from ello_agent.environment import LocalEnvironment, link_bundled_tools
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import FileReadState, ToolContext


@pytest.fixture(scope="session")
def tool_env(tmp_path_factory: pytest.TempPathFactory) -> dict[str, str]:
    """只含系统目录与 bundled rg 的最小 PATH：兼顾 POSIX 与原生 Windows。"""
    bin_dir = link_bundled_tools(tmp_path_factory.mktemp("run") / "bin")
    home_dir = str(tmp_path_factory.mktemp("home"))
    if sys.platform != "win32":
        return {"PATH": f"/usr/bin:/bin:{bin_dir}", "HOME": home_dir}

    system_root = os.environ.get("SYSTEMROOT") or r"C:\Windows"
    path_parts: list[str] = [
        str(bin_dir),
        str(Path(system_root) / "System32"),
        system_root,
        str(Path(system_root) / "System32" / "WindowsPowerShell" / "v1.0"),
    ]
    pwsh = shutil.which("pwsh")
    if pwsh:
        path_parts.append(str(Path(pwsh).parent))
    env: dict[str, str] = {
        "PATH": os.pathsep.join(path_parts),
        "HOME": home_dir,
        "USERPROFILE": home_dir,
        "SystemRoot": system_root,
        "COMSPEC": os.environ.get("COMSPEC") or str(Path(system_root) / "System32" / "cmd.exe"),
        "PATHEXT": os.environ.get("PATHEXT") or ".COM;.EXE;.BAT;.CMD",
    }
    for key in ("TEMP", "TMP"):
        if val := os.environ.get(key):
            env[key] = val
    return env


@pytest.fixture
def ctx(tmp_path: Path, tool_env: dict[str, str]) -> ToolContext:
    """以 tmp_path 为执行目录、PATH 只含系统目录与 bundled rg 的工具上下文。"""
    return ToolContext("agent", TaskRegistry(), FileReadState(), LocalEnvironment(tmp_path, env=tool_env))
