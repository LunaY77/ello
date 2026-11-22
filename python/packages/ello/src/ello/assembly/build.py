"""装配根：读取用户层配置并构造进程内共享的依赖。"""

import os
from collections.abc import Sequence
from functools import partial

from loguru import logger

from ello.config import ElloConfig
from ello.hooks import SessionHook
from ello.memory import MemoryService
from ello.observability import configure_logging
from ello.tracing import build_tracing
from ello_agent import (
    AgentDefinition,
    AgentRuntime,
    BuiltinCatalog,
    DirectoryLibrary,
    MessageSource,
    TaskRegistry,
    git_root,
)
from ello_agent.environment import Environment, LocalEnvironment, link_bundled_tools
from ello_agent.memory import MemoryIndexSource
from ello_agent.models import CatalogResolver
from ello_agent.session import EnvironmentFactory, JsonlSessionStore, SessionDeps
from ello_agent.skills import SkillCatalogSource

from .paths import Paths

PROJECT_CONFIG = ".ello/config.toml"


class Assembly:
    """一次 build 的结果：进程内共享的依赖。只由 build 构造。"""

    def __init__(self, paths: Paths, config: ElloConfig, environment: EnvironmentFactory) -> None:
        self.paths = paths
        self.config = config
        self.sessions = JsonlSessionStore(paths.sessions)
        """会话记录：`<home>/sessions` 下的 JSONL。"""
        self.library = DirectoryLibrary(paths.home)
        """用户级指令、skill 与 Agent 定义：`<home>` 下的 `AGENTS.md`、`ELLO.md`、`skills/`、`agents/`。"""
        self._resolver = CatalogResolver(config.models, config.roles)
        self._tasks = TaskRegistry()
        self._runtimes: dict[str, AgentRuntime] = {}
        self.tracing = build_tracing(config.tracing, traces_dir=paths.traces)
        """`[tracing]` 的 trace 管线；exporter 为 none 时为 None。"""
        self.memory: MemoryService | None = None
        """后台记忆抽取；`[memory] enabled = false` 时为 None。抽取 Agent 用用户层配置，不受项目层影响。"""
        if config.memory.enabled:
            self.memory = MemoryService(
                self.library.memory(),
                policy=config.memory,
                model=config.memory_model,
                runtime=AgentRuntime(
                    model_resolver=self._resolver,
                    task_registry=self._tasks,
                    retry=config.model_retry,
                    compaction=config.context,
                    library=self.library,
                ),
                sessions=self.sessions,
                environment=environment,
            )
        self.deps = SessionDeps(
            store=self.sessions,
            environment=environment,
            definitions=BuiltinCatalog(self.library),
            runtime=self.runtime_for,
            sources=self._sources,
        )

    @property
    def hooks(self) -> tuple[SessionHook, ...]:
        """打开会话时挂上的会话钩子：开启的记忆服务与 trace 管线，按此顺序。"""
        return tuple(hook for hook in (self.memory, self.tracing) if hook is not None)

    async def close(self) -> None:
        """导出剩余的 span；进程退出前调用。"""
        if self.tracing is not None:
            await self.tracing.aclose()

    async def config_for(self, environment: Environment) -> ElloConfig:
        """合并该执行目录的项目层，返回生效配置：项目根是执行目录向上最近的 git 根，没有时取执行目录。

        Raises:
            ValueError: 项目配置不合法；消息以项目配置文件路径开头。
        """
        path = (await git_root(environment) or environment.cwd) / PROJECT_CONFIG
        try:
            text = await environment.files.read(path)
        except FileNotFoundError:
            return self.config
        return self.config.with_project(text, origin=str(path))

    # Skill catalog 与记忆索引只在定义选择了对应工具时装配：模型拿不到工具时列表没有用处。
    def _sources(self, environment: Environment, definition: AgentDefinition) -> Sequence[MessageSource]:
        tools = definition.tools or ()
        found: list[MessageSource] = []
        if "skill" in tools:
            found.append(SkillCatalogSource(environment, self.library))
        if self.memory is not None and "memory_read" in tools:
            found.append(MemoryIndexSource(self.memory.store, environment))
        return found

    async def runtime_for(self, environment: Environment) -> AgentRuntime:
        """合并该执行目录的项目层配置，返回 AgentRuntime；生效配置相同则返回同一实例。

        所有 runtime 共用一个 TaskRegistry，同一模型档案的 client 只构造一次。

        Raises:
            ValueError: 项目配置不合法；消息以项目配置文件路径开头。
        """
        effective = await self.config_for(environment)
        key = effective.model_dump_json()
        if (runtime := self._runtimes.get(key)) is not None:
            return runtime
        runtime = AgentRuntime(
            model_resolver=self._resolver.with_roles(effective.roles),
            task_registry=self._tasks,
            retry=effective.model_retry,
            compaction=effective.context,
            library=self.library,
        )
        # 两次并发未命中时保留先写入的那个。
        return self._runtimes.setdefault(key, runtime)


def build(paths: Paths) -> Assembly:
    """进程级装配：启用库日志、读取用户层配置、日志写入 `<home>/logs/ello.log`、构造共享资源。在事件循环外调用。

    命令继承进程环境变量，PATH 末尾追加只含 bundled rg 的 `run/bin`：系统和项目的可执行文件优先。

    Raises:
        ValueError: 用户配置不合法；消息以 `Invalid <配置文件路径>:` 开头。
        OSError: 日志目录或 `run/bin` 无法创建。
    """
    logger.enable("ello_agent")
    logger.enable("ello")
    config = ElloConfig.load(paths.config)
    configure_logging(paths.logs / "ello.log")
    bin_dir = link_bundled_tools(paths.run / "bin")
    path = os.pathsep.join(filter(None, (os.environ.get("PATH"), str(bin_dir))))
    return Assembly(paths, config, partial(LocalEnvironment, env={**os.environ, "PATH": path}))
