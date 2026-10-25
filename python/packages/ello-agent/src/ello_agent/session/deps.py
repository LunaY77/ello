"""Session 的依赖端口：存储、执行环境、定义来源和运行时都由调用方注入。"""

from collections.abc import Awaitable, Callable, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Protocol

from ello_agent import AgentDefinition, AgentRuntime, MessageSource
from ello_agent.environment import Environment

from .records import RunEndedData, SessionHeader
from .store import SessionStore

type EnvironmentFactory = Callable[[Path], Environment]
"""按执行目录构造 Environment。cwd 不存在时抛 FileNotFoundError，不是目录时抛 NotADirectoryError。"""

type RuntimeFactory = Callable[[Environment], Awaitable[AgentRuntime]]
"""返回该执行环境的 AgentRuntime（装配根按项目层配置区分并缓存）。"""

type SourceFactory = Callable[[Environment, AgentDefinition], Sequence[MessageSource]]
"""会话级 MessageSource，追加在内置 source 之后；definition 是补全默认值之后的定义。"""


class DefinitionCatalog(Protocol):
    """把定义 ref 解析为 AgentDefinition。"""

    def load(self, ref: str) -> AgentDefinition:
        """ref 为内置定义名，或定义文件的绝对路径。

        Raises:
            FileNotFoundError: 没有该内置定义或文件不存在。
            ValueError: 定义文件的 frontmatter 或字段不合法（含 YAML 语法错误）。
        """
        ...


class TrajectorySink(Protocol):
    """运行终态写入之前接收这次运行；由 Session await。不得抛出异常（CancelledError 除外）。"""

    async def run_ended(self, header: SessionHeader, definition: AgentDefinition, ended: RunEndedData) -> None:
        """`ended` 是即将写入的 run.ended；此前的全部记录已 flush，`store.read` 可见。"""
        ...


def fixed_runtime(runtime: AgentRuntime) -> RuntimeFactory:
    """总是返回同一个 runtime 的 RuntimeFactory；用于 SDK 嵌入和测试。"""

    async def factory(environment: Environment) -> AgentRuntime:
        return runtime

    return factory


def _no_sources(environment: Environment, definition: AgentDefinition) -> Sequence[MessageSource]:
    return ()


@dataclass(frozen=True)
class SessionDeps:
    """创建和恢复会话所需的全部依赖；由装配根或 SDK 调用方构造。"""

    store: SessionStore
    environment: EnvironmentFactory
    definitions: DefinitionCatalog
    runtime: RuntimeFactory
    sources: SourceFactory = _no_sources
    trajectories: TrajectorySink | None = None
    """None 时不采集 Trajectory。"""
