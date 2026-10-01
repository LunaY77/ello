"""Session 的依赖端口：存储、执行环境、定义来源和运行时都由调用方注入。"""

from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from pathlib import Path
from typing import Protocol

from ello_server.agent import AgentDefinition, AgentRuntime
from ello_server.environment import Environment

from .store import SessionStore

type EnvironmentFactory = Callable[[Path], Environment]
"""按执行目录构造 Environment。cwd 不存在时抛 FileNotFoundError，不是目录时抛 NotADirectoryError。"""

type RuntimeFactory = Callable[[Environment], Awaitable[AgentRuntime]]
"""返回该执行环境的 AgentRuntime（装配根按项目层配置区分并缓存）。"""


class DefinitionCatalog(Protocol):
    """把定义 ref 解析为 AgentDefinition。"""

    def load(self, ref: str) -> AgentDefinition:
        """ref 为内置定义名，或定义文件的绝对路径。

        Raises:
            FileNotFoundError: 没有该内置定义或文件不存在。
            ValueError: 定义文件的 frontmatter 或字段不合法（含 YAML 语法错误）。
        """
        ...


def fixed_runtime(runtime: AgentRuntime) -> RuntimeFactory:
    """总是返回同一个 runtime 的 RuntimeFactory；用于 SDK 嵌入和测试。"""

    async def factory(environment: Environment) -> AgentRuntime:
        return runtime

    return factory


@dataclass(frozen=True)
class SessionDeps:
    """创建和恢复会话所需的全部依赖；由装配根或 SDK 调用方构造。"""

    store: SessionStore
    environment: EnvironmentFactory
    definitions: DefinitionCatalog
    runtime: RuntimeFactory
