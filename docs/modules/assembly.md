# 装配根

状态：已实现，单一装配形态。

内核 `ello_agent` 的 Session 和 Agent 只依赖端口，具体实现由外壳的装配根（composition root）显式注入。装配根是唯一读取 `ELLO_HOME`、用户目录和用户配置的位置。

## 职责与边界

装配根（`ello/assembly/`）拥有：

- `Paths`：由 `ELLO_HOME` 推出的目录布局；
- 用户层配置 `ElloConfig`（`build` 时读取一次）；
- 进程级共享资源：`TaskRegistry`、按模型档案共享的模型 client（`CatalogResolver`）、`JsonlSessionStore` 实例、`DefinitionCatalog`、`EnvironmentFactory`；
- `runtime_for(environment)`：合并项目层配置，得到该执行目录的 `AgentRuntime`，按生效配置缓存；
- 会话钩子：记忆服务与 trace 管线（`ello.hooks.SessionHook`）；
- 日志 sink 的配置（经 `observability.configure_logging`）；
- 提供给 Session 的 `SessionDeps`。

不负责：

- 进程入口、打开会话的注册与钩子的挂接（外壳的会话宿主，尚未建立）；
- 会话运行和运行记录（`ello_agent.session`）、Agent 逻辑；
- 配置文件的解析与校验规则（`config/`，见[配置](config.md)）。

依赖方向：

```text
assembly
  -> ello_agent.session（SessionDeps、JsonlSessionStore）
  -> ello_agent（AgentRuntime、BuiltinCatalog、DirectoryLibrary、TaskRegistry、git_root）
  -> ello_agent.models（CatalogResolver）
  -> ello_agent.environment（LocalEnvironment、link_bundled_tools）
  -> ello.config（ElloConfig）
  -> ello.memory（MemoryService）、ello.tracing（build_tracing）
  -> ello.observability（configure_logging）
```

`ello_agent` 不导入 `ello`；`session/`、`agent/`、`environment/`、`models/` 不读取环境变量、`Path.home()` 或全局路径。

## 两种接入方式

| 方式 | 入口 | 依赖由谁构造 |
| --- | --- | --- |
| SDK 嵌入 | 第三方代码 `import ello_agent.session` 等公共入口 | 调用方直接构造 `SessionDeps`（或只用 `create_agent`），不经过装配根，不读取 `~/.ello` |
| 外壳 | `build(Paths.from_env())` | 装配根 |

SDK 嵌入的完整示例见 [Session](session.md#sdk-嵌入)。

## 公共契约

`ello.assembly` 导出 `Paths`、`Assembly`、`build`。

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
    def config(self) -> Path: ...         # home / "config.toml"
    @property
    def sessions(self) -> Path: ...       # home / "sessions"，JsonlSessionStore 的根
    @property
    def logs(self) -> Path: ...           # home / "logs"
    @property
    def traces(self) -> Path: ...         # home / "traces"；[tracing] exporter = "file" 的 JSONL 目录
    @property
    def run(self) -> Path: ...            # home / "run"；bundled 工具目录 run/bin
    @property
    def instance_lock(self) -> Path: ...  # run / "serve.lock"；常驻进程的实例锁（ello.lock）


# assembly/build.py
class Assembly:
    """一次 build 的结果：进程内共享的依赖。只由 build 构造。"""

    paths: Paths
    config: ElloConfig              # 用户层配置
    sessions: JsonlSessionStore     # 即 deps.store
    library: DirectoryLibrary       # 用户级指令、skill 与 Agent 定义：ELLO_HOME 下的 AGENTS.md、ELLO.md、skills/、agents/
    memory: MemoryService | None    # [memory] enabled = false 时为 None（Memory §8.1）
    tracing: Tracing | None         # [tracing] exporter = "none" 时为 None（可观测性）
    deps: SessionDeps               # 交给 Session.create / Session.resume

    @property
    def hooks(self) -> tuple[SessionHook, ...]:
        """打开会话时挂上的会话钩子：(memory, tracing) 中不为 None 的项，按此顺序。"""

    async def close(self) -> None:
        """导出剩余的 span；进程退出前调用。"""

    async def config_for(self, environment: Environment) -> ElloConfig:
        """合并该执行目录的项目层，返回生效配置（不缓存）。

        Raises:
            ValueError: 项目配置不合法；消息以项目配置文件路径开头。
        """

    async def runtime_for(self, environment: Environment) -> AgentRuntime:
        """合并该执行目录的项目层配置，返回 AgentRuntime；生效配置相同则返回同一实例。

        Raises:
            ValueError: 项目配置不合法；消息以项目配置文件路径开头。
        """


def build(paths: Paths) -> Assembly:
    """进程级装配：启用库日志、读取用户层配置、配置日志 sink、构造共享资源。在事件循环外调用。

    Raises:
        ValueError: 用户配置不合法；消息以配置文件路径开头。
        OSError: 日志目录或 `run/bin` 无法创建。
    """
```

| 字段 | 消费方 |
| --- | --- |
| `Paths.home` | `DirectoryLibrary(paths.home)`：`AgentRuntime.library`、`BuiltinCatalog(library)`；记忆目录（[Memory](memory.md#81-装配根)） |
| `Paths.config` | `build` 读取用户层配置；live 测试写入配置 |
| `Paths.sessions` | `JsonlSessionStore(root)` |
| `Paths.logs` | `build` 调用 `configure_logging(paths.logs / "ello.log")` |
| `Paths.run` | `build` 建立 `run/bin/rg` |
| `Paths.traces` | `build_tracing(traces_dir=...)`（`exporter = "file"`） |
| `Paths.instance_lock` | `ello.lock` 的实例锁；常驻进程启动时取得 |
| `Assembly.sessions` | `deps.store`；记忆服务读取会话记录 |
| `Assembly.tracing` | `Assembly.hooks`；`Assembly.close` 调用 `aclose`（[可观测性](observability.md#构造与装配)） |
| `Assembly.hooks` | 打开会话的一方对每个钩子 `attach`，关闭或删除后 `closed`；Memory 与可观测性的测试 |
| `Assembly.close` | 进程退出前 |
| `Assembly.config` | `runtime_for` 的用户层 |
| `Assembly.config_for` | `runtime_for`；需要读取生效配置的调用方 |
| `Assembly.deps` | `Session.create/resume` |
| `Assembly.memory` | `deps.sources` 的记忆索引；作为会话钩子；进程退出前 `drain`（[Memory §8.3](memory.md#83-进程入口)） |
| `Assembly.runtime_for` | `deps.runtime` |

## 行为规则

### build

按顺序执行，任一步失败即抛出，不留下半装配的对象：

1. `logger.enable("ello_agent")`、`logger.enable("ello")`。两个库在各自的 `__init__.py` 中 `logger.disable`，SDK 嵌入时不向宿主进程输出日志；只有装配根启用。
2. `config = ElloConfig.load(paths.config)`。文件不存在时为空配置；权限警告此时经 Loguru 默认的 stderr handler 输出。
3. `configure_logging(paths.logs / "ello.log")`：替换全部 handler。
4. 命令环境：`bin_dir = link_bundled_tools(paths.run / "bin")`，目录中只有指向依赖 `ripgrep-bin` 的 `rg` 符号链接；`env = {**os.environ, "PATH": <原 PATH> + os.pathsep + str(bin_dir)}`，追加在 PATH 末尾，系统和项目的可执行文件优先，外壳 venv 的 `python`、`pytest` 不出现在 PATH 上；环境工厂为 `partial(LocalEnvironment, env=env)`。
5. 构造共享资源：`JsonlSessionStore(paths.sessions)`、`DirectoryLibrary(paths.home)`、`CatalogResolver(config.models, config.roles)`、一个 `TaskRegistry`；`tracing = build_tracing(config.tracing, traces_dir=paths.traces)`，None 表示 trace 关闭（[可观测性](observability.md#构造与装配)）。
6. `config.memory.enabled` 时构造 `MemoryService`（[Memory §8.1](memory.md#81-装配根)）。
7. `deps = SessionDeps(store=..., environment=..., definitions=BuiltinCatalog(library), runtime=self.runtime_for, sources=...)`：`sources` 按定义选择的工具装配 Skill catalog（`skill`）与记忆索引（`memory_read`，且记忆开启）。

`build_tracing` 只构造 provider 与 exporter，不发网络请求；Langfuse 的 secret 环境变量在这一步读取，缺失时 `build` 抛 `ValueError`。`close` 调用 `await tracing.aclose()`（最多约 5 秒）。

`build` 是同步函数，在 `asyncio.run` 之前调用；它读一个小文件，创建日志与 `run/bin` 目录；会话存储不做 IO，目录在第一次写入时创建。

系统已安装 `rg` 时，grep、glob 工具和模型的 `bash rg` 都使用系统版本；没有时使用 bundled 版本。工具只使用 `--json`、`--files`、`--glob`、`--hidden`、`--no-require-git`、`--sortr` 等 ripgrep 11 起稳定的参数，版本差异不改变工具输出。

### runtime_for

1. `root = await git_root(environment) or environment.cwd`：执行目录向上最近的 git 根，没有时取执行目录。
2. 经 `environment.files.read(root / ".ello" / "config.toml")` 读取项目层文本；`FileNotFoundError` 表示没有项目层。项目配置属于执行目录，和项目 `AGENTS.md` 一样经 Environment 读取。
3. 有项目层时 `effective = config.with_project(text, origin=str(path))`，否则 `effective = config`。缓存键是 `effective.model_dump_json()`；命中则返回已有 runtime，未命中时构造：

```python
AgentRuntime(
    model_resolver=resolver.with_roles(effective.roles),   # 与 build 的 resolver 共享模型 client
    task_registry=tasks,                                    # 所有 runtime 共用一个实例
    retry=effective.model_retry,
    compaction=effective.context,
    library=library,                                        # DirectoryLibrary(paths.home)
)
```

4. 每次 create/resume 都重新读取项目层文本，所以编辑项目配置只影响之后创建或恢复的会话，已打开的会话不变。
5. 并发调用无锁：两次同时未命中最多各构造一个 runtime，以 `dict.setdefault` 保留先写入的那个。缓存条目数等于见过的不同生效配置数，不做淘汰。

### 失败

| 场景 | 行为 |
| --- | --- |
| 用户配置 TOML 或字段非法 | `build` 抛 `ValueError`，消息以 `Invalid <home>/config.toml:` 开头 |
| 项目配置非法或出现不允许的键 | `runtime_for` 抛 `ValueError`，消息以项目配置路径开头；会话不创建，已有会话不打开 |
| `logs/` 或 `run/bin` 无法创建 | `build` 抛 `OSError` |
| `ripgrep-bin` 未安装（例如镜像只装了系统 rg） | `link_bundled_tools` 返回空目录，不报错 |

## 文件布局

```text
ello/
├── __init__.py            # __version__；logger.disable("ello")
├── assembly/
│   ├── __init__.py        # Paths、Assembly、build
│   ├── paths.py           # Paths
│   └── build.py           # Assembly、build
├── hooks.py               # SessionHook
└── lock.py                # InstanceLock
```

## 测试要点

`tests/unit/assembly/test_build.py`：

- 正常：用只含一个明文 `api_key` 档案的用户配置 `build(Paths(tmp_path))`，`deps` 能 create 一个会话（只构造 client，不发请求），`store.read` 读回头记录；生效配置相同的两个执行目录的 `runtime_for` 返回同一实例；不同项目层返回不同 runtime，但 `task_registry` 是同一个对象，解析同一档案得到同一个 `ResolvedModel` 对象。
- 边界：没有用户配置文件；没有项目配置；git 子目录中读取 git 根的 `.ello/config.toml`；项目配置每次 create 都重新读取；`Paths.from_env` 在 `ELLO_HOME` 缺省时使用 `HOME`。
- 非法输入：用户配置非法时 `ValueError` 的消息以文件路径开头；项目配置含 `[models.x]`、`api_key`、`[memory]` 或未知键时被拒绝并指出键名和项目路径；项目配置非法时 create 不写记录、resume 保持记录不变。
- Environment：构造的 Environment 中 PATH 末尾只多出 `run/bin`，`command -v rg` 指向 `run/bin/rg` 符号链接，`python`、`pytest` 不指向外壳 venv；重复 build 不报错。
- 日志：`import ello` 之后、`build` 之前，`ello` 内的 `logger.warning` 不输出到任何 handler；`build` 之后写入 `<home>/logs/ello.log`。
- 下游失败：`runtime_for` 中 `environment.files.read` 抛 `PermissionError` 时原样传播；home 不可写时 `build` 抛 `OSError`。
- Source：Skill catalog 跟随 `skill` 工具，记忆索引跟随 `memory_read` 与 `[memory] enabled`。
- Trace：没有 `[tracing]` 时 `assembly.tracing is None`、`assembly.hooks` 只含开启的记忆服务（`tests/unit/tracing/`）。

## 不做

- 顶层 `ello` SDK 门面：等第二个外部产品出现再验证形态；现在只保证各包公共入口完整。
- 多种部署形态的 profile：只有一种装配形态；部署差异出现真实调用方时再加。
- runtime 缓存淘汰：条目只随不同项目配置增长，数量可忽略。
