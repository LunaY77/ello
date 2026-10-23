# 装配根与部署 profile

状态：T1 设计。`local` profile 在 T1 实现；`claw` profile 由 C2 在同一机制上添加。

Ello Server 是基座：Session 和 Agent 只依赖端口，具体实现由装配根（composition root）按部署 profile 选择并显式注入。装配根是唯一读取 `ELLO_HOME`、用户目录和用户配置的位置；进程入口（exec、daemon、claw server）各自调用 `build`，不共享一个巨型 `main`。

## 职责与边界

装配根（`ello/assembly/`）拥有：

- `Paths`：由 `ELLO_HOME` 推出的目录布局；
- 用户层配置 `ElloConfig`（进程启动时读取一次）；
- 进程级共享资源：`TaskRegistry`、按模型档案共享的模型 client（`CatalogResolver`）、`SessionStore` 实例、`DefinitionCatalog`、`EnvironmentFactory`；
- `runtime_for(environment)`：合并项目层配置，得到该执行目录的 `AgentRuntime`，按生效配置缓存；
- 日志 sink 的配置（经 `observability.configure_logging`）；
- 提供给 Session 的 `SessionDeps`。

不负责：

- 命令行参数、退出码、事件渲染（`cli/`）；进程入口分派（`app.py`）；
- 会话运行和运行记录（`session/`）、Agent 逻辑（`agent/`）、协议（`protocol/`）；
- 配置文件的解析与校验规则（`config/`，见[配置](config.md)）。

依赖方向：

```text
app.py / cli / daemon / claw server（C2）
  -> assembly
       -> session（SessionDeps、JsonlSessionStore）
       -> store（Stores、file_stores；profile 选用 SQL 时 store.sql 的 sql_stores）
       -> agent（AgentRuntime、BuiltinCatalog、git_root）
       -> config（ElloConfig、ProjectConfig）
       -> models.resolver（CatalogResolver）
       -> environment（LocalEnvironment、link_bundled_tools）
       -> observability（configure_logging）
```

`session/`、`agent/`、`environment/`、`models/` 不导入 `assembly/` 或 `config/`，不读取环境变量、`Path.home()` 或全局路径。

## 三种接入方式

| 方式 | 入口 | 依赖由谁构造 |
| --- | --- | --- |
| SDK 嵌入 | 第三方代码 `import ello_agent.session` 等公共入口 | 调用方直接构造 `SessionDeps`（或只用 `create_agent`），不经过装配根，不读取 `~/.ello` |
| 本机 profile | [daemon](daemon.md) | `build(LOCAL, Paths.from_env())` |
| claw profile | C2 的 claw server | `build(CLAW, Paths.from_env())`，`CLAW` 由 C2 在 `assembly/profiles.py` 中定义 |

SDK 嵌入的完整示例见 [Session](session.md#sdk-嵌入)。

## 公共契约

`ello.assembly` 导出 `Paths`、`Profile`、`LOCAL`、`Assembly`、`build`。

```python
# assembly/paths.py
@dataclass(frozen=True)
class Paths:
    """一个 ELLO_HOME 下的目录布局；只描述位置，不创建目录。"""

    home: Path

    @classmethod
    def from_env(cls, environ: Mapping[str, str] = os.environ) -> Self:
        """`ELLO_HOME`，缺省为 `Path.home() / ".ello"`。进程内唯一读取 ELLO_HOME 和 HOME 的位置。"""

    @property
    def config(self) -> Path: ...      # home / "config.toml"
    @property
    def sessions(self) -> Path: ...    # home / "sessions"，JsonlSessionStore 的根
    @property
    def logs(self) -> Path: ...        # home / "logs"
    @property
    def run(self) -> Path: ...         # home / "run"；bundled 工具目录 run/bin、daemon 的 socket 与锁
    @property
    def state(self) -> Path: ...       # home / "state"；本机的输入队列 state/queue，SQL 存储的库 state/sessions.sqlite
    @property
    def traces(self) -> Path: ...      # home / "traces"；[tracing] exporter = "file" 的 JSONL 目录
    @property
    def trajectories(self) -> Path: ...    # home / "trajectories"；TrajectoryRecorder 的根
    @property
    def daemon_socket(self) -> Path: ...   # run / "daemon.sock"
    @property
    def daemon_lock(self) -> Path: ...     # run / "daemon.lock"
    @property
    def daemon_stderr(self) -> Path: ...   # logs / "daemon.stderr.log"


# assembly/build.py
class Assembly:
    """一次 build 的结果：进程内共享的依赖。只由 build 构造。"""

    profile: Profile
    paths: Paths
    config: ElloConfig          # 用户层配置
    deps: SessionDeps           # 交给 Session.create / Session.resume
    schedules: ScheduleService  # 定时任务；扫描由进程入口 start(engine)，见 schedule.md
    tools: ToolRegistry         # 全部可用工具（BUILTIN_TOOLS、RunCodeTool() 与带服务依赖的工具，同会话操作导出用的 registry）；协议层回放与导出的 describe_*
    stores: Stores              # profile 选用的会话存储与输入队列；stores.sessions 即 deps.store（存储设计）
    library: DirectoryLibrary   # 用户级指令、skill 与 Agent 定义：ELLO_HOME 下的 AGENTS.md、ELLO.md、skills/、agents/
    memory: MemoryService | None    # [memory] enabled = false 时为 None（Memory §8.1）
    tracing: Tracing | None         # [tracing] exporter = "none" 时为 None（可观测性）

    @property
    def hooks(self) -> tuple[SessionHook, ...]:
        """Engine 的会话钩子：(memory, tracing) 中不为 None 的项，按此顺序。"""

    async def close(self) -> None:
        """释放数据库连接，再 flush 并关闭 trace 管线；daemon、claw server 退出前调用。"""

    async def config_for(self, environment: Environment | None) -> ElloConfig:
        """None 时为用户层；否则合并该执行目录的项目层，返回生效配置（runtime_for 第 1–3 步的前半段，不缓存）。

        Raises:
            ValueError: 项目配置不合法；消息以项目配置文件路径开头。
        """

    async def runtime_for(self, environment: Environment) -> AgentRuntime:
        """合并该执行目录的项目层配置，返回 AgentRuntime；生效配置相同则返回同一实例。

        Raises:
            ValueError: 项目配置不合法；消息以项目配置文件路径开头。
        """


def build(profile: Profile, paths: Paths) -> Assembly:
    """进程级装配：配置日志 sink、读取用户层配置、构造共享资源。在事件循环外调用。

    Raises:
        ValueError: 用户配置不合法；消息以配置文件路径开头。
    """
```

`ELLO_HOME/tui/` 属于 TUI（显示偏好与输入历史，见 [TUI §16.2](tui.md#162-本地文件)），Server 不读写，`Paths` 不为它建属性。

```python
# assembly/profiles.py
@dataclass(frozen=True)
class Profile:
    """部署形态之间真正不同的装配维度。"""

    name: str                                                    # "local"；C2 增加 "claw"
    default_agent: str                                           # 入口未指定定义时使用的 ref
    default_cwd: Path | None                                     # 协议 session.create/fs.search 未给 cwd 时的执行目录；本机为 None，claw 为 workspace
    environment: Callable[[ElloConfig, Paths], EnvironmentFactory]
    log_target: Callable[[Paths], Path | TextIO]


LOCAL = Profile(
    name="local",
    default_agent="ello",
    default_cwd=None,                        # 本机的执行目录总由 Client 给出
    environment=_local_environment,          # 继承进程环境变量，PATH 末尾追加 run/bin
    stores=_local_stores,                    # file_stores(paths.sessions, paths.state / "queue")
    log_target=lambda paths: paths.logs / "ello.log",
)
```

| 字段 | 消费方 |
| --- | --- |
| `Paths.home` | `DirectoryLibrary(paths.home)`：`AgentRuntime.library`、`BuiltinCatalog(library)`、`ServerContext.library`；`MemoryStore(paths.home / "memory")`（[Memory](memory.md#81-装配根)） |
| `Paths.config` | `build` 读取用户层配置；live 测试复制配置 |
| `Paths.sessions` | `JsonlSessionStore(root)` |
| `Paths.logs` | `LOCAL.log_target` |
| `Paths.run` | `LOCAL.environment` 建立 `run/bin/rg`（先经 `daemon.prepare_run_dir` 保证 0700） |
| `Paths.state` | `LOCAL.stores` 的输入队列目录 |
| `Assembly.stores` | daemon/claw 入口以 `stores.queue` 构造 Engine；协议层经 `deps.store` 查询会话列表与订阅 `session.changed`；`Assembly.close` 调用 `stores.close` |
| `Profile.stores` | `build` 构造 `Assembly.stores`（事件循环外；SQL 实现在这里迁移） |
| `Assembly.close` | daemon、claw server 的停止流程 |
| `Paths.traces` | `build_tracing(traces_dir=...)`（`exporter = "file"`） |
| `Paths.trajectories` | `TrajectoryRecorder(store, paths.trajectories, ...)`（[Trajectory](trajectory.md#构造与写入)） |
| `Assembly.tracing` | `Assembly.hooks`；`Assembly.close` 调用 `aclose`（[可观测性](observability.md#构造与装配)） |
| `Assembly.hooks` | daemon、claw server 入口 `Engine(..., hooks=assembly.hooks)`；Memory 的 live 测试 |
| `Paths.daemon_socket`、`daemon_lock`、`daemon_stderr` | [daemon 与 Launcher](daemon.md)：本机 serve 的监听地址与实例锁、启动器的就绪探测与失败报告 |
| `Profile.name` | 日志字段（握手不携带 profile：没有消费方，见[协议 v1](../protocol/README.md#握手)） |
| `Profile.default_cwd` | 协议 `session.create`、`fs.search`、`skill.list` 未给 `cwd` 时；`server.info.default_cwd` |
| `Assembly.tools` | 协议 `session.read` 的 `displays`/`summaries` 与 `session.export`（`ServerContext.tools`） |
| `Assembly.config_for` | 协议 `model.list`、`config.read`（`ServerContext.config_for`） |
| `Profile.default_agent` | `session.create` 未给 `agent` 时的定义 ref；C2 为 `"claw"` |
| `Profile.environment` | `build` 生成 `SessionDeps.environment` |
| `Profile.log_target` | `build` 调用 `configure_logging` |
| `Assembly.config` | `runtime_for` 的用户层；C2 的 `[environment] pass_env` |
| `Assembly.deps` | Engine 用它 create/resume 会话 |
| `Assembly.memory` | 协议的 `memory.*` 方法与通知；`deps.sources` 的记忆索引；daemon、claw server 入口以它作为 Engine 的钩子并在停止时 `drain`（[Memory §8.3](memory.md#83-进程入口)） |
| `Assembly.runtime_for` | `deps.runtime`；T3 的 Engine |
| `Assembly.schedules` | daemon 与 claw server 入口 `start(engine)`/`stop()`；协议层 `schedule.*`；runtime 的 `ScheduleTool`（见[定时任务](schedule.md#装配)） |

`Profile` 只列本机与 claw 实际不同的维度。C2 添加 `CLAW` 时可以给 `Profile` 增加字段（例如 WSS 与 Channel 的入口），改动只发生在 `assembly/`、新入口和内置定义 `claw.md`，不修改 `session/`、`agent/`。

## 行为规则

### build

按顺序执行，任一步失败即抛出，不留下半装配的对象：

1. `logger.enable("ello_agent")`、`logger.enable("ello")`。两个库在各自的 `__init__.py` 中 `logger.disable`，SDK 嵌入时不向宿主进程输出日志；只有装配根启用。
2. `config = ElloConfig.load(paths.config)`。文件不存在时为空配置；权限警告此时经 Loguru 默认的 stderr handler 输出，与现在 exec 的可见行为一致。
3. `configure_logging(profile.log_target(paths))`：替换全部 handler。本机为 `<home>/logs/ello.log`。
4. `tracing = build_tracing(config.tracing, traces_dir=paths.traces, profile=profile.name)`；None 表示 trace 关闭（[可观测性](observability.md#构造与装配)）。
5. 构造共享资源：`resolver = CatalogResolver(config.models, config.roles)`、一个 `TaskRegistry`、`library = DirectoryLibrary(paths.home)`、`BuiltinCatalog(library)`、`environment = profile.environment(config, paths)`，tracing 不为 None 时 `environment = tracing.environment(environment)`；存储为 `stores = profile.stores(paths)`（[存储设计](storage.md#装配)）。
6. `config.memory.enabled` 时构造 `MemoryService`（[Memory §8.1](memory.md#81-装配根)）。
7. `deps = SessionDeps(store=..., environment=..., definitions=..., runtime=self.runtime_for, sources=..., trajectories=...)`：`sources` 按定义选择的工具装配 Skill catalog 与记忆索引；`config.trajectory.enabled` 时 `trajectories = TrajectoryRecorder(store, paths.trajectories, profile=profile.name)`，否则 None（[Trajectory](trajectory.md)）。

`build_tracing` 只构造 provider 与 exporter，不发网络请求；Langfuse 的 secret 环境变量在这一步读取，缺失时 `build` 抛 `ValueError`，daemon 启动失败。`close` 先 `await stores.close()`，再 `await tracing.aclose()`（最多约 5 秒）。

`build` 是同步函数，由进程入口在 `asyncio.run` 之前调用；它读一个小文件，创建日志与 `run/bin` 目录；本机 profile 的存储不做 IO，目录在第一次写入时创建。选用 SQL 存储的 profile 在这里同步迁移（已是最新版本时约 1 ms）。

### runtime_for

1. `root = await git_root(environment) or environment.cwd`：执行目录向上最近的 git 根，没有时取执行目录（决策 Q2）。`git_root` 是项目指令已在使用的函数，由 `ello_agent` 导出。
2. 经 `environment.files.read(root / ".ello" / "config.toml")` 读取项目层文本；`FileNotFoundError` 表示没有项目层。项目配置属于执行目录，和项目 `AGENTS.md` 一样经 Environment 读取。
3. 有项目层时 `effective = config.with_project(text, origin=str(path))`，否则 `effective = config`。缓存键是 `effective.model_dump_json()`（决策 Q3：按生效配置缓存）；命中则返回已有 runtime，未命中时构造：

```python
AgentRuntime(
    model_resolver=resolver.with_roles(effective.roles),   # 与 build 的 resolver 共享模型 client
    task_registry=tasks,                                    # 所有 runtime 共用一个实例（ADR-0007）
    retry=effective.model_retry,
    compaction=effective.context,
    library=library,                                        # DirectoryLibrary(paths.home)；claw 同样是 ELLO_HOME
)
```

4. 每次 create/resume 都重新读取项目层文本，所以编辑项目配置只影响之后创建或恢复的会话，已打开的会话不变。
5. 并发调用无锁：两次同时未命中最多各构造一个 runtime，以 `dict.setdefault` 保留先写入的那个。缓存条目数等于见过的不同生效配置数，不做淘汰。

### local profile 的 Environment

`LOCAL.environment(config, paths)` 在 build 时执行一次：

1. `bin_dir = link_bundled_tools(paths.run / "bin")`：目录中只有指向 Server 依赖 `ripgrep-bin` 的 `rg` 符号链接（决策 Q8）。
2. `env = {**os.environ, "PATH": <原 PATH> + os.pathsep + str(bin_dir)}`：追加在 PATH 末尾，系统和项目的可执行文件优先；Server venv 的 `python`、`pytest` 不再出现在 PATH 上（ENV-2）。本机继承全部环境变量（决策 Q7）。
3. 返回 `partial(LocalEnvironment, env=env)`。

系统已安装 `rg` 时，grep、glob 工具和模型的 `bash rg` 都使用系统版本；没有时使用 bundled 版本。工具只使用 `--json`、`--files`、`--glob`、`--hidden`、`--no-require-git`、`--sortr` 等 ripgrep 11 起稳定的参数，版本差异不改变工具输出。

### 失败

| 场景 | 行为 |
| --- | --- |
| 用户配置 TOML 或字段非法 | `build` 抛 `ValueError`，消息以 `<home>/config.toml:` 开头；daemon 启动失败，退出码 1 |
| 项目配置非法或出现不允许的键 | `runtime_for` 抛 `ValueError`，消息以项目配置路径开头；会话不创建，已有会话不打开 |
| `logs/`、`run/bin` 或 `state/` 无法创建 | `build` 抛 `OSError`；daemon 启动失败，退出码 1 |
| 数据库版本比程序新 | `migrate` 抛 `ValueError`，消息以数据库路径开头；daemon 启动失败，退出码 1 |
| `ripgrep-bin` 未安装（例如镜像只装了系统 rg） | `link_bundled_tools` 返回空目录，不报错 |

## 文件布局

```text
ello/
├── __init__.py            # __version__；logger.disable("ello")
├── app.py                 # 只做入口分派：serve -> cli.serve；daemon -> daemon.main
├── assembly/
│   ├── __init__.py        # Paths、Profile、LOCAL、Assembly、build
│   ├── paths.py           # Paths（profiles.py 与 build.py 都依赖它，单独成文件以免循环导入）
│   ├── build.py           # Assembly、build
│   └── profiles.py        # Profile、LOCAL（C2 在这里加 CLAW）
└── cli/main.py            # main() 调用 build(LOCAL, Paths.from_env())；run_exec 只接收 SessionDeps
```

删除：`config.ello_home()`（改为 `Paths.from_env`）；`cli/main.py` 中的 `AgentRuntime`/`CatalogResolver`/`configure_logging` 装配代码和 `BUILTIN_AGENT` 常量（改为 `LOCAL.default_agent`）。

## 测试要点

- 正常：用只含一个明文 `api_key` 档案的用户配置 `build(LOCAL, Paths(tmp_path))`，`deps` 能 create 一个会话（只构造 client，不发请求），`store.read` 读回头记录；生效配置相同的两个执行目录（例如一个没有项目层、一个项目层为空文件）的 `runtime_for` 返回同一实例；不同项目层返回不同 runtime，但 `task_registry` 是同一个对象；两个 runtime 解析同一档案得到同一个 `ResolvedModel` 对象。
- 边界：没有用户配置文件；没有项目配置；执行目录不在 git 仓库内时读取 `<cwd>/.ello/config.toml`；git 子目录中读取 git 根的 `.ello/config.toml`；`Paths.from_env` 在 `ELLO_HOME` 缺省时使用 `HOME`（monkeypatch `HOME` 指向临时目录）。
- 非法输入：用户配置非法时 `ValueError` 的消息以文件路径开头；项目配置含 `[models.x]`、`api_key` 或未知键时被拒绝并指出键名和项目路径；项目层 `primary_model` 引用用户层不存在的档案时被拒绝。
- Environment：LOCAL 构造的 Environment 中 `command -v python` 不指向 `sysconfig.get_path("scripts")`；`command -v rg` 成功；`run/bin/rg` 是符号链接；重复 build 不报错。
- 日志：`import ello` 之后、`build` 之前，`ello` 内的 `logger.warning` 不输出到任何 handler；`build` 之后写入 `<home>/logs/ello.log`。`tests/conftest.py` 以 autouse fixture 启用 `ello_agent` 与 `ello`，现有捕获 warning 的测试（配置权限提示）不受库默认禁用影响。
- 下游失败与取消：`build` 不涉及；`runtime_for` 中 `environment.files.read` 抛 `PermissionError` 时原样传播。
- Trace 与 Trajectory：没有 `[tracing]`、`[trajectory]` 时 `assembly.tracing is None`、`assembly.hooks` 只含开启的记忆服务、`deps.trajectories is None`；`exporter = "file"` 时 `hooks` 为 `(memory, tracing)` 且解析出的模型是 `InstrumentedModel`；`[trajectory] enabled = true` 时 `deps.trajectories` 是 `TrajectoryRecorder`；`exporter = "langfuse"` 而 secret 环境变量缺失时 `build` 抛 `ValueError`；`close` 调用 `tracing.aclose` 一次。

## 实施顺序

T1 按以下 8 步实现，每步一个 commit，每步结束时 `make check` 全绿。步骤 2、3、7 之后额外运行 `make test-live`。

1. **记录和格式修正**（QA-1、QA-4、CLI-3）。`session/log.py` 的尾行规则改为[读取规则](session.md#读取规则)：只有缺少换行或 JSON 不可解码的尾行被截断，完整但校验失败的行抛 `SessionInvalidError`；`loader._parse` 把 `yaml.YAMLError` 转为 `ValueError(f"{origin}: invalid YAML frontmatter: <YAML 错误首行>")`（经共用的 `split_frontmatter`，见 [Skill §7](skills.md#7-共用的-frontmatter-拆分)）。完成条件：头记录后追加一行完整的未知 kind，`resume` 抛 `SessionInvalidError` 且文件行数不变；`exec --agent bad.md`（YAML 语法错误）退出码 2 且没有 traceback。
2. **`SessionStore` 与 `JsonlSessionStore`**（SES-1、SES-2、SES-5、SES-6、QA-6、SES-8）。新增 `store.py`、`jsonl_store.py`（吸收 `log.py`）、`new_session_id`、`SessionLockedError`（B2009）与 `SessionUpdatedData` 记录类型；`MessageLog` 的 docstring 改为介质无关；Session 改用 store（此步 `Session.create/resume` 暂时新增 `store=` 关键字参数，runtime 仍带 `home`）；删除 `Session.path`，测试与 live 测试改用 `store.read`。完成条件：`session/session.py` 中没有 `glob`、`"sessions"`、`_session_path`、`_find_session`；锁、删除、只读测试通过；三条 live 验收通过。
3. **`SessionDeps`、`EnvironmentFactory`、`DefinitionCatalog`**（SES-3、SES-4、SES-7 的写入方）。新增 `deps.py`、`agent/definition/catalog.py`；`Session.create/resume` 改为最终签名 `create(deps, *, cwd, agent, model=None)`、`resume(deps, session_id, *, agent=None, model=None)`；`resume(model=)` 写 `session.updated`；resume 在 Agent 装配成功之后才写修补记录。exec 暂时在 `cli/main.py` 中就地构造 deps。完成条件：`session/` 中没有 `LocalEnvironment`、`load_builtin_definition`、`load_agent_definition`；`resume --model` 在下一次无参数 resume 后仍生效；cwd 被删除的会话 resume 失败后仍能 `store.read`；live 通过。
4. **`AgentRuntime.home` 改为 `user_dir`**（AGT-1）。`ProjectInstructionsSource(environment, user_dir)`；删除 `Session` 对 runtime 目录的任何读取。完成条件：`grep -rn "\.home\b\|home=" src/ello/{agent,session}` 无结果。
5. **`create_agent` 的会话级参数**（AGT-8、QA-2、AGT-2）。`create_agent(..., sources=(), agent_id=None, session_id=None)`；`ToolContext` 新增 `session_id: str | None = None`（放在 `environment` 之后）；删除 `AgentRuntime.message_sources`（唯一的读取方是 `_sources()`，没有生产调用方）；Session 传 `agent_id=session_id=header.id` 与 `deps.sources(environment)`；补齐 `ello_agent` 的导出（[Agent 架构](../design/agent.md#511-内置-source-与默认定义)）。完成条件：一个测试工具在 `ctx.session_id` 中看到会话 ID；resume 前后 `agent.agent_id` 相同；`deps.sources` 的贡献出现在模型请求中；`session/` 与 `cli/` 不再导入 `ello_agent.events` 以外的 agent 内部模块。
6. **配置分层**（CFG-1、CFG-2、CFG-3、CFG-4、MOD-1）。`ElloConfig.load(path)` 必填、错误统一为带路径的 `ValueError`；`ElloConfig.roles`、`with_project`；`CatalogResolver(profiles, roles)` 与 `with_roles`；删除 `ello_home()`；`configure_logging(target)`；`models/`、`observability/` 不再导入 `config/`。完成条件：`python -c "import ello.observability, sys; assert 'ello.config' not in sys.modules and 'ello_agent' not in sys.modules"` 通过；项目层白名单测试通过。
7. **装配根与 local profile**（CLI-1、OBS-1、ENV-2）。新增 `assembly/`；`LocalEnvironment(cwd, *, env=None)` 与 `link_bundled_tools`，`LocalCommands` 不再修改 PATH；`ello/__init__.py` 中 `logger.disable`；`cli.main` 调用 `build(LOCAL, Paths.from_env())`，`run_exec(args, deps, *, default_agent, stdout, stderr)`；新增 `tests/integration/test_sdk.py`。完成条件：`grep -rn "LocalEnvironment\|sessions/\|\.glob(\|Path.home()" src/ello/{session,agent}` 无结果（ADR 与 docstring 以外）；`Path.home()` 与 `ELLO_HOME` 在 `src/` 中只出现在 `assembly/paths.py`；SDK 测试在 `HOME`、`ELLO_HOME` 指向空临时目录时通过；exec 中 `command -v pytest` 不再指向 Server venv（在不含 venv 的 PATH 下验证）；三条 live 验收通过。
8. **设计文档与剩余交叉链接**：本分支已完成设计文档修正；worker 只需按实现中的最终命名同步 docstring 与本文件，不改契约。完成条件：除本文件和 [Session](session.md)、[配置](config.md) 中列出的删除项外，`docs/` 与 `src/` 的 docstring 中不再出现 `runtime.home`、`SessionLog`、`message_id`、`ello_home()`。

ENV-2 按决策 Q8 在第 7 步随 `LOCAL.environment` 一起实现，不等待 A1。

## 不做

- 顶层 `ello` SDK 门面：按 D2，等第二个外部产品出现再验证形态；现在只保证各包公共入口完整。
- `claw` profile 本身：属于 C2；T1 只保证加它时不改 Session 和 Agent。
- 按 profile 划分的配置段（`[server]`、`[auth]`、`[environment]`）：出现调用方时加入。`[channels.*]` 与 `Profile.channels`、`Assembly.channel_bindings` 见 [Channel](channel.md#装配根)。
- runtime 缓存淘汰：条目只随不同项目配置增长，数量可忽略。
- 插件式 profile 注册表：profile 是 `assembly/profiles.py` 中的常量，入口显式选择，不需要按名称查找。
