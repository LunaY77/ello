# 装配根

内核 `ello_agent` 的 `Session` 与 `Agent` 仅依赖抽象端口，不读取环境变量、用户主目录或配置文件。Ello 服务的装配根（`ello/assembly/`）是进程内唯一读取 `$ELLO_HOME`、加载用户配置并构造进程级共享依赖的位置，由 `ello serve` 在进入事件循环之前同步调用。

## 职责与边界

装配根（`ello/assembly/`）拥有：

- `Paths`：根据 `$ELLO_HOME` 推导全部运行期路径（只描述布局，不负责建目录）；
- `build(paths)`：启用库日志、加载唯一用户配置 `config.toml`、配置 Loguru 双 sink、链接 bundled `rg`、初始化跨装配期的 `CredentialFilter` 并构造 `Assembly`；
- `Assembly`：持有进程级共享资源（`JsonlSessionStore`、`DirectoryLibrary`、`AgentRuntime`、`MemoryService`、`Tracing`、`AgentCatalog`、`CredentialFilter` 与 `SessionDeps`），以及 `Assembly.close()` 资源收尾；
- `SessionHook`（`ello/hooks.py`）：定义会话生命周期旁路观察者协议，供 `MemoryService` 与 `Tracing` 实现。

不负责：

- 常驻进程锁、SQLite 控制面数据库、事件循环与 HTTP 服务（见[服务与控制面](shell.md)）；
- 飞书渠道、定时器、审批流与分派调度（在 `Shell.__init__` 中基于 `Assembly` 组装）；
- 配置字段解析细节（见[配置](config.md)）。

依赖方向：

```text
serve.py ──> assembly.build(Paths.from_env()) ──> Shell(assembly)
assembly
  ──> ello.config（ElloConfig、ModelSource）
  ──> ello.boundary（CredentialFilter、process_env）
  ──> ello.agents（AgentCatalog）
  ──> ello.memory（MemoryService）、ello.tracing（build_tracing）、ello.hooks（SessionHook）
  ──> ello.observability（configure_logging）
  ──> ello_agent（AgentRuntime、DirectoryLibrary、TaskRegistry、SessionDeps、JsonlSessionStore、LocalEnvironment、link_bundled_tools）
```

`ello_agent` 严禁反向导入 `ello`；第三方代码也可绕过装配根直接构造 `SessionDeps` 以 SDK 方式嵌入内核（见 [Session](session.md)）。

## `$ELLO_HOME` 目录布局

`Paths` 定义基础路径，`Shell.__init__` 在启动时建齐运行所需子目录：

```text
$ELLO_HOME/                       # 缺省 ~/.ello，仅 Paths.from_env() 读取环境变量
├── config.toml                   # 唯一主配置文件（可选，权限建议 0600）
├── models.json                   # [models] source = "file" 时由外部工具维护的模型清单
├── ello.db                       # SQLite WAL 控制面数据库（附 ello.db-wal / ello.db-shm）
├── AGENTS.md                     # 用户级通用指令（仅由用户维护，Agent 只读）
├── ELLO.md                       # 用户级 Ello 补充指令（排在 AGENTS.md 之后）
├── agents/                       # 用户自定义 Agent 定义（*.md，同名整份覆盖内置定义）
├── skills/                       # 用户级 Skill 目录（<name>/SKILL.md）
├── memory/                       # 持久记忆 topic 文件、自动生成的 MEMORY.md 与状态文件
├── sessions/                     # 按 UTC 日期分层的 JSONL v3 会话记录（及外部 Harness 的 .raw.jsonl）
├── workspace/                    # 主助手与默认执行工作区
│   └── inbox/                    # 飞书与 App 接收的图片/文件附件落盘目录
├── logs/                         # Loguru JSON 日志：ello.log（10 MB 轮转、保留 5 份 .gz）
├── traces/                       # [tracing] exporter = "file" 时的 span JSONL 目录
└── run/
    ├── serve.lock                # 实例排他锁（flock + 持有者身份 JSON）
    ├── api.token                 # HTTP Bearer Token（0600 原子写入）
    └── bin/
        └── rg                    # 指向 bundled ripgrep 的符号链接，追加在子进程 PATH 末尾
```

## 公共契约

`ello.assembly` 导出 `Paths`、`Assembly`、`build`。

```python
@dataclass(frozen=True)
class Paths:
    """$ELLO_HOME 目录布局；只描述位置，不创建目录。"""

    home: Path

    @classmethod
    def from_env(cls, environ: Mapping[str, str] = os.environ) -> Self:
        """读取 ELLO_HOME，缺省为 Path.home() / '.ello'。"""

    @property
    def config(self) -> Path: ...         # home / "config.toml"
    @property
    def sessions(self) -> Path: ...       # home / "sessions"
    @property
    def logs(self) -> Path: ...           # home / "logs"
    @property
    def traces(self) -> Path: ...         # home / "traces"
    @property
    def run(self) -> Path: ...            # home / "run"
    @property
    def instance_lock(self) -> Path: ...  # run / "serve.lock"
```

```python
class Assembly:
    """一次 build() 产出的进程级共享依赖。"""

    paths: Paths
    config: ElloConfig
    credentials: CredentialFilter         # 进程级已识别凭据名与值集合
    sessions: JsonlSessionStore           # 会话 JSONL v3 存储
    library: DirectoryLibrary             # 用户级 AGENTS.md / ELLO.md / skills/ / memory/
    agents: AgentCatalog                  # 内置与用户级 Agent 定义目录
    memory: MemoryService | None          # [memory] enabled = false 时为 None
    tracing: Tracing | None               # [tracing] exporter = "none" 时为 None
    deps: SessionDeps                     # 提供给内核 Session.create / Session.resume

    @property
    def hooks(self) -> tuple[SessionHook, ...]:
        """开启的会话钩子：(memory, tracing) 中的非空项。"""

    async def runtime_for(self, environment: Environment) -> AgentRuntime:
        """返回共享的单一 AgentRuntime（全目录复用同一份用户配置）。"""

    async def close(self) -> None:
        """导出剩余 trace span（若 tracing 启用）；进程退出前调用。"""


def build(paths: Paths, *, resolver: ModelResolver | None = None) -> Assembly:
    """进程级装配（同步，在事件循环外调用）。"""
```

`ello/hooks.py` 定义 `SessionHook` 协议：

```python
class SessionHook(Protocol):
    """会话生命周期旁路观察者；同步、不做 IO、不抛异常。"""

    def attach(self, session_id: str, definition: AgentDefinition) -> SessionObserver: ...
    def closed(self, session_id: str, *, deleted: bool) -> None: ...
```

## 装配顺序与行为规则

### 1. `build(paths)` 执行步骤

按顺序执行，任一步失败即抛出异常，不留下半装配对象：

1. **启用日志**：调用 `logger.enable("ello_agent")` 与 `logger.enable("ello")`（两包在 `__init__.py` 中默认禁用日志，避免 SDK 嵌入污染宿主）。
2. **加载用户配置**：`ElloConfig.load(paths.config)` 读取唯一配置 `config.toml`（文件不存在时使用默认值，权限过宽时记录警告）。
3. **配置日志输出**：`configure_logging(paths.logs / "ello.log", level=config.logging.level)` 替换全部 handler，同时向 stdout 和 `<home>/logs/ello.log` 输出 JSON 格式日志（`serialize=True, diagnose=False`，文件按 10 MB 轮转、保留 5 份 `.gz`）。`diagnose=False` 防止异常栈把局部变量中的凭据写入日志。
4. **链接 bundled `rg`**：调用 `link_bundled_tools(paths.run / "bin")`，仅创建指向依赖 `ripgrep-bin` 的 `rg` 符号链接，并追加在子进程 `PATH` 末尾。这样系统或项目自带工具优先，同时不会将服务虚拟环境的 `python`/`pytest` 暴露进工具子进程。若运行镜像未安装 `ripgrep-bin`，返回空目录且不报错。
5. **初始化 `CredentialFilter` 与默认环境工厂**：创建进程级 `CredentialFilter` 并先跑一遍 `process_env(paths.home, config, "workspace", known=credentials)` 完成首轮凭据名与凭据值登记（后续 `serve.py` 会把生效的 HTTP Bearer Token 加入 `credentials.values`）。环境工厂每次创建 `LocalEnvironment` 时均重新按 `workspace` 边界执行 `process_env` 并追加 `run/bin` 到 `PATH` 末尾。
6. **构造 `Assembly` 共享资源**：
   - `JsonlSessionStore(paths.sessions)` 与 `DirectoryLibrary(paths.home)`；
   - **配置来源选择**：调用 `config.models.resolver(paths.home)` 构造 `CatalogResolver`（`source = "config"`）或 `FileResolver`（`source = "file"`）。在 `source = "config"` 模式下立即调用 `resolver.resolve("primary")`，确保启动期暴露缺失的环境变量或无效配置；在 `source = "file"` 模式下不阻断启动，由运行期按次读快照；
   - 构造单一共享 `AgentRuntime`（聚合 `model_resolver`、共享 `TaskRegistry`、`config.model_retry`、`config.context`、`library`）；
   - 调用 `build_tracing(config.tracing, traces_dir=paths.traces)`（`langfuse` 模式下在此步读取 `secret_key_env`，缺失即抛 `ValueError`）；
   - 当 `config.memory.enabled` 为真时构造 `MemoryService`（抽取模型使用 `config.memory_model`，共享 `self._runtime`、`self.sessions` 与默认环境工厂）；
   - 构造 `AgentCatalog(paths.home / "agents")`，一次性加载并校验内置与用户级 Agent 定义；
   - 构造 `SessionDeps`，其中 `sources` 回调仅在 Agent 定义选择了对应工具时按需挂载上下文源：
     - 含 `skill` 工具时装配 `SkillCatalogSource(environment, self.library)`；
     - 记忆已启用且含 `memory_read` 工具时装配 `MemoryIndexSource(self.memory.store, environment, feedback_max_chars=config.memory.feedback_max_chars)`。

### 2. `Shell` 中的运行期接管

`Shell.__init__` 在 `Assembly` 之上补齐常驻运行期装配（详见[服务与控制面](shell.md)）：

- **Tracing 接入 `NativeHarness`**：`Shell` 将 `assembly.tracing` 传入 `NativeHarness(tracing=assembly.tracing)`。每次原生会话 `start()` 打开或创建内核 `Session` 后，若 `tracing` 非空，立即调用 `tracing.attach(session_id, session.definition)` 绑定到会话观察者，转发全部 `record()` 与 `emit()`；执行退出时在 `NativeRun._drive()` 的内层 `finally` 中必调 `tracing.closed(session_id, deleted=False)`，确保异常或取消场景下 span 完整闭合。
- **记忆服务接入 `FacadeMemory`**：若 `assembly.memory` 非空，`Shell` 用 `FacadeMemory` 包装 `"native"`、`"claude-code"` 与 `"antigravity"` 三个 Harness：
  - 对主助手 `ello`：追加记忆写作规则提示；若会话关联系统日程 `dream` 则自动切换模型为 `auxiliary`；执行开始调 `memory.busy(sid)`，结束调 `memory.idle(sid)` 启动空闲抽取计时；
  - 对非主助手外部 Harness（`claude-code`、`antigravity`）：调用 `MemoryIndexSource.feedback()` 仅将 `<feedback>` 纠正正文拼入系统提示词（原生子会话已通过 `Assembly._sources` 按 `memory_read` 工具注入索引与 `feedback`）；
  - 同时将 `assembly.library.memory().on_change` 绑定到 `db.notify("memory", change.name)`，使记忆变更实时进入长轮询。

## 失败行为

| 场景 | 行为 |
| --- | --- |
| `config.toml` 语法错误、出现未知键或字段校验失败 | `build` 抛 `ValueError`（消息以配置文件路径开头），`ello serve` 退出码 1 |
| `source = "config"` 时 `primary` 角色未配置或密钥环境变量缺失 | `Assembly.__init__` 抛 `ModelConfigError`，拒绝启动 |
| `[tracing] exporter = "langfuse"` 时缺少 `secret_key_env` 对应环境变量 | `build_tracing` 抛 `ValueError`，拒绝启动 |
| 用户 `$ELLO_HOME/agents/*.md` 违反 Agent 校验约束 | `AgentCatalog` 抛 `ValueError`，拒绝启动 |
| `logs/` 或 `run/bin` 无法创建 | `build` 抛 `OSError`，拒绝启动 |

## 文件布局

```text
python/packages/ello/src/ello/
├── __init__.py            # __version__；logger.disable("ello")
├── assembly/
│   ├── __init__.py        # 导出 Paths、Assembly、build
│   ├── paths.py           # Paths 目录布局
│   └── build.py           # Assembly、build
├── hooks.py               # SessionHook 协议
├── memory/facade.py       # FacadeMemory 包装器与 DREAM_PROMPT
└── observability/
    └── logging.py         # configure_logging（stdout + 轮转 JSON 日志）
```
