"""装配根：按部署 profile 读取用户层配置并构造进程内共享的依赖。"""

from collections.abc import Sequence

from loguru import logger

from ello_server.agent import AgentDefinition, AgentRuntime, BuiltinCatalog, MessageSource, TaskRegistry, git_root
from ello_server.agent.skills import SkillCatalogSource
from ello_server.agent.tools import BUILTIN_TOOLS, ToolRegistry
from ello_server.config import ElloConfig
from ello_server.environment import Environment
from ello_server.models.resolver import CatalogResolver
from ello_server.observability import configure_logging
from ello_server.session import EnvironmentFactory, JsonlSessionStore, SessionDeps
from ello_server.storage import Database, ProjectedSessionStore, SqliteStateRepository, migrate

from .paths import Paths
from .profiles import Profile

PROJECT_CONFIG = ".ello/config.toml"


class Assembly:
    """一次 build 的结果：进程内共享的依赖。只由 build 构造。"""

    def __init__(
        self,
        profile: Profile,
        paths: Paths,
        config: ElloConfig,
        environment: EnvironmentFactory,
        database: Database,
    ) -> None:
        self.profile = profile
        self.paths = paths
        self.config = config
        self._database = database
        self.state = SqliteStateRepository(database)
        self.store = ProjectedSessionStore(JsonlSessionStore(paths.sessions), self.state)
        self._resolver = CatalogResolver(config.models, config.roles)
        self._tasks = TaskRegistry()
        self.tools = ToolRegistry(BUILTIN_TOOLS)
        """Agent 可用的全部工具；协议层据此为回放的历史计算通用展示。"""
        self._runtimes: dict[str, AgentRuntime] = {}
        self.deps = SessionDeps(
            store=self.store,
            environment=environment,
            definitions=BuiltinCatalog(),
            runtime=self.runtime_for,
            sources=self._sources,
        )

    async def close(self) -> None:
        """释放数据库连接；exec、daemon、claw server 退出前调用。"""
        await self._database.dispose()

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

    # 只有定义选择了 skill 工具时才装配 Skill catalog：模型拿不到工具时列表没有用处。
    def _sources(self, environment: Environment, definition: AgentDefinition) -> Sequence[MessageSource]:
        if "skill" in (definition.tools or ()):
            return (SkillCatalogSource(environment, self.paths.home),)
        return ()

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
            user_dir=self.paths.home,
        )
        # 两次并发未命中时保留先写入的那个。
        return self._runtimes.setdefault(key, runtime)


def build(profile: Profile, paths: Paths) -> Assembly:
    """进程级装配：启用库日志、读取用户层配置、配置日志 sink、构造共享资源。在事件循环外调用。

    Raises:
        ValueError: 用户配置不合法；消息以 `Invalid <配置文件路径>:` 开头。
        ValueError: 数据库由更新的 Ello 迁移过；消息以数据库路径开头。
        OSError: 日志目录、`run/bin` 或 `state/` 无法创建。
        sqlalchemy.exc.OperationalError: 数据库文件无法打开。
    """
    logger.enable("ello_server")
    config = ElloConfig.load(paths.config)
    configure_logging(profile.log_target(paths))
    database_path = paths.state / "ello.sqlite"
    migrate(database_path)
    return Assembly(profile, paths, config, profile.environment(config, paths), Database.open(database_path))
