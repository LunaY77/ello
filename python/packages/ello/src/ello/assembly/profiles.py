"""部署 profile：部署形态之间真正不同的装配维度。新增 profile 只在这里加常量。"""

import os
from collections.abc import Callable
from dataclasses import dataclass
from functools import partial
from pathlib import Path
from typing import TextIO

from ello.config import ElloConfig
from ello.store import Stores, file_stores
from ello_agent.environment import LocalEnvironment, link_bundled_tools
from ello_agent.session import EnvironmentFactory

from .paths import Paths


@dataclass(frozen=True)
class Profile:
    """部署形态之间真正不同的装配维度：执行环境、会话存储与输入队列、日志去向。

    `stores` 在事件循环外调用（SQL 实现在这里同步迁移）；每个 profile 只选一种存储。
    """

    name: str
    default_agent: str
    environment: Callable[[ElloConfig, Paths], EnvironmentFactory]
    stores: Callable[[Paths], Stores]
    log_target: Callable[[Paths], Path | TextIO]


def _local_environment(config: ElloConfig, paths: Paths) -> EnvironmentFactory:
    """继承进程环境变量，PATH 末尾追加只含 bundled rg 的 `run/bin`：系统和项目的可执行文件优先。"""
    bin_dir = link_bundled_tools(paths.run / "bin")
    path = os.pathsep.join(filter(None, (os.environ.get("PATH"), str(bin_dir))))
    return partial(LocalEnvironment, env={**os.environ, "PATH": path})


def _local_stores(paths: Paths) -> Stores:
    return file_stores(paths.sessions, paths.state / "queue")


LOCAL = Profile(
    name="local",
    default_agent="ello",
    environment=_local_environment,
    stores=_local_stores,
    log_target=lambda paths: paths.logs / "ello.log",
)
"""本机 profile：执行目录由调用方给出；会话为 `<home>/sessions` 下的 JSONL，输入队列在 `<home>/state/queue`，
日志写入 `<home>/logs/ello.log`。不导入 SQL 依赖。"""

REMOTE = Profile(
    name="remote",
    default_agent="ello",
    environment=_local_environment,
    stores=_local_stores,
    log_target=lambda paths: paths.logs / "ello.log",
)
"""远端 profile（`ello-server serve --profile remote`）：与本机相同的执行环境、存储与日志；连接来自 TCP 上的
WebSocket，必须带 token，执行目录缺省为 `[remote].workspace`。"""
