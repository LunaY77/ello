"""部署 profile：部署形态之间真正不同的装配维度。新增 profile 只在这里加常量。"""

import os
from collections.abc import Callable
from dataclasses import dataclass
from functools import partial
from pathlib import Path
from typing import TextIO

from ello_server.config import ElloConfig
from ello_server.environment import LocalEnvironment, link_bundled_tools
from ello_server.session import EnvironmentFactory

from .paths import Paths


@dataclass(frozen=True)
class Profile:
    """部署形态之间真正不同的装配维度。"""

    name: str
    default_agent: str
    environment: Callable[[ElloConfig, Paths], EnvironmentFactory]
    log_target: Callable[[Paths], Path | TextIO]


def _local_environment(config: ElloConfig, paths: Paths) -> EnvironmentFactory:
    """继承进程环境变量，PATH 末尾追加只含 bundled rg 的 `run/bin`：系统和项目的可执行文件优先。"""
    bin_dir = link_bundled_tools(paths.run / "bin")
    path = os.pathsep.join(filter(None, (os.environ.get("PATH"), str(bin_dir))))
    return partial(LocalEnvironment, env={**os.environ, "PATH": path})


LOCAL = Profile(
    name="local",
    default_agent="ello",
    environment=_local_environment,
    log_target=lambda paths: paths.logs / "ello.log",
)
"""本机 profile：执行目录由调用方给出，日志写入 `<home>/logs/ello.log`。"""
