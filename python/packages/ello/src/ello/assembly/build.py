"""装配根：读取用户层配置并构造进程内共享的依赖。"""

import os
from collections.abc import Sequence
from functools import partial

from loguru import logger

from ello.agents import AgentCatalog
from ello.config import ElloConfig
from ello.hooks import SessionHook
from ello.memory import MemoryService
from ello.observability import configure_logging
from ello.tracing import build_tracing
from ello_agent import (
    AgentDefinition,
    AgentRuntime,
    DirectoryLibrary,
    MessageSource,
    TaskRegistry,
)
from ello_agent.environment import Environment, LocalEnvironment, link_bundled_tools
from ello_agent.memory import MemoryIndexSource
from ello_agent.models import ModelResolver
from ello_agent.session import EnvironmentFactory, JsonlSessionStore, SessionDeps
from ello_agent.skills import SkillCatalogSource

from .paths import Paths


class Assembly:
    """一次 build 的结果：进程内共享的依赖。只由 build 构造。"""

    def __init__(
        self, paths: Paths, config: ElloConfig, environment: EnvironmentFactory, resolver: ModelResolver | None = None
    ) -> None:
        self.paths = paths
        self.config = config
        self.sessions = JsonlSessionStore(paths.sessions)
        """会话记录：`<home>/sessions` 下的 JSONL。"""
        self.library = DirectoryLibrary(paths.home)
        """用户级指令、skill 与 Agent 定义：`<home>` 下的 `AGENTS.md`、`ELLO.md`、`skills/`、`agents/`。"""
        resolver = resolver or config.models.resolver(paths.home)
        if config.models.source == "config":
            resolver.resolve("primary")
        self._runtime = AgentRuntime(
            model_resolver=resolver,
            task_registry=TaskRegistry(),
            retry=config.model_retry,
            compaction=config.context,
            library=self.library,
        )
        self.tracing = build_tracing(config.tracing, traces_dir=paths.traces)
        """`[tracing]` 的 trace 管线；exporter 为 none 时为 None。"""
        self.memory: MemoryService | None = None
        """后台记忆抽取；`[memory] enabled = false` 时为 None。抽取 Agent 用用户层配置，不受项目层影响。"""
        if config.memory.enabled:
            self.memory = MemoryService(
                self.library.memory(),
                policy=config.memory,
                model=config.memory_model,
                runtime=self._runtime,
                sessions=self.sessions,
                environment=environment,
            )
        self.agents = AgentCatalog(paths.home / "agents")
        self.deps = SessionDeps(
            store=self.sessions,
            environment=environment,
            definitions=self.agents,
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

    # Skill catalog 与记忆索引只在定义选择了对应工具时装配：模型拿不到工具时列表没有用处。
    def _sources(self, environment: Environment, definition: AgentDefinition) -> Sequence[MessageSource]:
        tools = definition.tools or ()
        found: list[MessageSource] = []
        if "skill" in tools:
            found.append(SkillCatalogSource(environment, self.library))
        if self.memory is not None and "memory_read" in tools:
            found.append(
                MemoryIndexSource(
                    self.memory.store, environment, feedback_max_chars=self.config.memory.feedback_max_chars
                )
            )
        return found

    async def runtime_for(self, environment: Environment) -> AgentRuntime:
        """所有执行目录使用同一份用户配置。"""
        return self._runtime


def build(paths: Paths, *, resolver: ModelResolver | None = None) -> Assembly:
    """进程级装配：启用库日志、读取用户层配置、日志写入 `<home>/logs/ello.log`、构造共享资源。在事件循环外调用。

    命令只继承工作区允许的环境变量，PATH 末尾追加只含 bundled rg 的 `run/bin`：系统和项目的可执行文件优先。

    Raises:
        ValueError: 用户配置不合法；消息以 `Invalid <配置文件路径>:` 开头。
        OSError: 日志目录或 `run/bin` 无法创建。
    """
    logger.enable("ello_agent")
    logger.enable("ello")
    config = ElloConfig.load(paths.config)
    configure_logging(paths.logs / "ello.log", level=config.logging.level)
    bin_dir = link_bundled_tools(paths.run / "bin")
    path = os.pathsep.join(filter(None, (os.environ.get("PATH"), str(bin_dir))))
    env = workspace_env(config)
    env["PATH"] = path
    return Assembly(paths, config, partial(LocalEnvironment, env=env), resolver)


def workspace_env(config: ElloConfig) -> dict[str, str]:
    denied = {config.api.token_env, *(p.api_key_env for p in config.models.profiles.values())}
    if feishu := config.channels.feishu:
        denied.update((feishu.app_id_env, feishu.app_secret_env))
        denied.update(s[2:-1] for s in feishu.owner_open_ids if s.startswith("${"))
    return {
        k: os.environ[k]
        for k in ("PATH", "HOME", "LANG", "LC_ALL", "TZ", "TERM", "USER", "SHELL", "TMPDIR")
        if k in os.environ and k not in denied
    }
