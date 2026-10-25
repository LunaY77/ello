"""Paths：一个 ELLO_HOME 下的目录布局。"""

import os
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path
from typing import Self


@dataclass(frozen=True)
class Paths:
    """一个 ELLO_HOME 下的目录布局；只描述位置，不创建目录。"""

    home: Path

    @classmethod
    def from_env(cls, environ: Mapping[str, str] = os.environ) -> Self:
        """`ELLO_HOME`，缺省为 `Path.home() / ".ello"`。进程内唯一读取 ELLO_HOME 和 HOME 的位置。"""
        return cls(Path(environ.get("ELLO_HOME") or Path.home() / ".ello"))

    @property
    def config(self) -> Path:
        """用户层配置文件。"""
        return self.home / "config.toml"

    @property
    def sessions(self) -> Path:
        """JsonlSessionStore 的根。"""
        return self.home / "sessions"

    @property
    def state(self) -> Path:
        """结构化状态目录：本机 profile 的输入队列在 `state/queue`；SQL 存储的库为 `state/sessions.sqlite`。"""
        return self.home / "state"

    @property
    def logs(self) -> Path:
        """诊断日志目录。"""
        return self.home / "logs"

    @property
    def trajectories(self) -> Path:
        """`[trajectory]` 开启时每次运行一个 `<session_id>/<run_id>.json`。"""
        return self.home / "trajectories"

    @property
    def traces(self) -> Path:
        """`[tracing] exporter = "file"` 的 span JSONL 目录。"""
        return self.home / "traces"

    @property
    def run(self) -> Path:
        """运行时目录；`run/bin` 是追加到命令 PATH 末尾的 bundled 工具目录。"""
        return self.home / "run"

    @property
    def daemon_socket(self) -> Path:
        """本机 daemon 的监听地址。"""
        return self.run / "daemon.sock"

    @property
    def daemon_lock(self) -> Path:
        """本机 daemon 的实例锁；内容是持有者的身份。"""
        return self.run / "daemon.lock"

    @property
    def daemon_stderr(self) -> Path:
        """daemon 进程的 stdout/stderr：装配前的错误和未捕获异常。"""
        return self.logs / "daemon.stderr.log"
