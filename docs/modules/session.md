# Session 与会话持久化

状态：已确认 Phase 2 的记录格式与 create/resume；T1 把存储、执行环境、定义来源和运行时改为注入的端口（本文件）。会话级控制面见[会话级控制](#会话级控制)；持久化队列、快照、订阅属于 [Engine](engine.md)，SQLite 投影属于[存储设计](storage.md)。

## 职责与边界

Session（`ello_server/session/`）拥有：

- 会话身份与头记录：id、执行目录、定义 ref、模型；
- create / resume：按端口取得存储、执行环境、定义和运行时，装配 Agent；
- 运行记录：`run.started` / `run.ended`；会话参数更新：`session.updated`；
- resume 修补：未配对的工具调用、未结束的运行；
- `SessionStore` 端口和它的本机实现 `JsonlSessionStore`（决策 Q5：端口与 JSONL 实现都在 `session/`）。

Session 不负责：物理路径和目录布局（`JsonlSessionStore` 的实现细节，根目录由装配根注入）；执行环境的构造（`EnvironmentFactory`）；定义来源的解析（`DefinitionCatalog`）；配置读取和运行时构造（`RuntimeFactory`，由[装配根](assembly.md)提供）；SQLite 投影（[存储设计](storage.md)）；持久化输入队列、订阅、自动标题（[Engine](engine.md)）。

`session/` 不导入 `LocalEnvironment`、`config/`、`assembly/`，不调用 `Path.home()`、不读取环境变量。

```text
Session（ello_server/session/）
  ├─ create / resume / stream / close
  └─ 依赖 SessionDeps：
       store:        SessionStore         → SessionWriter（实现 MessageLog）
       environment:  EnvironmentFactory   → Environment
       definitions:  DefinitionCatalog    → AgentDefinition
       runtime:      RuntimeFactory       → AgentRuntime（按执行目录的生效配置）
       sources:      SourceFactory        → 会话级 MessageSource
                │  create_agent(definition, runtime, environment=, log=writer, history=, checkpoint=,
                │               pruned_before=, sources=, agent_id=session_id, session_id=session_id)
                ▼
Agent（ello_server/agent/）                只依赖 MessageLog 端口
```

持久化与“追加进历史”严格同序，由 Agent 内部经 MessageLog 端口完成（ADR-0020）；事件流只服务观察者。没有 Session 的调用方（测试、嵌入式使用）不传 `log`，历史只保存在内存。

## MessageLog 端口

定义在 `agent/context/log.py`，由 `ello_server.agent` 导出；除 A2 新增的 `append_prune`（[请求级工具输出裁剪](context-pruning.md#持久化)）外签名不变，契约与介质无关：

```python
class MessageLog(Protocol):
    def append(self, message: ModelMessage) -> None: ...
    def append_compaction(self, checkpoint: Checkpoint) -> None: ...
    def append_prune(self, before: int) -> None: ...
    async def sync(self) -> None: ...
```

- `append`、`append_compaction`、`append_prune` 按序接收一条记录，失败直接抛出，运行以 `InternalError` 结束；实现可以缓冲；
- `sync` 返回后，此前接收的全部记录已持久化；
- ReActLoop 在每个工具轮次的结果追加之后、运行结束时调用 `sync`，因为这些时刻之后可能已经产生真实副作用；
- `Checkpoint` 是 compaction 的领域对象，见 [Compaction](compaction.md#checkpoint)。

## 公共契约

`ello_server.session` 导出：`Session`、`SessionObserver`、`fork_session`、`ExportFormat`、`EXPORT_MAX_BYTES`、`export_markdown`、`export_jsonl`（[会话操作](session-ops.md)）、`SessionDeps`、`SessionStore`、`SessionWriter`、`JsonlSessionStore`、`EnvironmentFactory`、`DefinitionCatalog`、`RuntimeFactory`、`SourceFactory`、`TrajectorySink`、`fixed_runtime`、`INTERRUPTED_TOOL_CALL`、`InterruptionRepairs`、`interruption_repairs`（[存储设计](storage.md#sessionstore-的增补session)），以及记录模型 `SessionRecord`、`HeaderRecord`、`MessageRecord`、`RunStartedRecord`、`RunEndedRecord`、`CompactionRecord`、`PruneRecord`、`SessionUpdatedRecord`、`SessionHeader`、`RunStartedData`、`RunEndedData`、`PruneData`、`SessionParams`、`SessionModelSettings`、`SessionUpdatedData`。不再导出 `SessionLog`。

### 端口（`session/deps.py`、`session/store.py`）

```python
type EnvironmentFactory = Callable[[Path], Environment]
"""按执行目录构造 Environment。cwd 不存在时抛 FileNotFoundError，不是目录时抛 NotADirectoryError。"""

type RuntimeFactory = Callable[[Environment], Awaitable[AgentRuntime]]
"""返回该执行环境的 AgentRuntime（装配根按项目层配置区分并缓存）。"""

type SourceFactory = Callable[[Environment, AgentDefinition], Sequence[MessageSource]]
"""会话级 MessageSource（Skill catalog、记忆索引），追加在内置 source 之后；definition 是补全默认值之后的定义。"""


class DefinitionCatalog(Protocol):
    """把定义 ref 解析为 AgentDefinition。"""

    def load(self, ref: str) -> AgentDefinition:
        """ref 为内置定义名，或定义文件的绝对路径。

        Raises:
            FileNotFoundError: 没有该内置定义或文件不存在。
            ValueError: 定义文件的 frontmatter 或字段不合法（含 YAML 语法错误）。
        """


def fixed_runtime(runtime: AgentRuntime) -> RuntimeFactory:
    """总是返回同一个 runtime 的 RuntimeFactory；用于 SDK 嵌入和测试。"""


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


class TrajectorySink(Protocol):
    """运行终态写入之前接收这次运行；由 Session await。不得抛出异常（CancelledError 除外）。"""

    async def run_ended(self, header: SessionHeader, definition: AgentDefinition, ended: RunEndedData) -> None: ...
```

| 字段 | 消费方 |
| --- | --- |
| `trajectories` | `Session.stream` 的收尾与 `Session.resume` 的中断修补，在写 `run.ended` 之前 await；装配根在 `[trajectory] enabled = true` 时设为 `TrajectoryRecorder`（[Trajectory](trajectory.md#采集时机)），None 时不采集 |
| `store` | `Session.create/resume`；Engine、[会话操作](session-ops.md)的 export 与 fork 用 `store.read` |
| `environment` | `Session.create/resume`；claw profile 以此限制 workspace 和环境变量（C2） |
| `definitions` | `Session.create/resume`；T3 `session.create` RPC；M1 扩展为 user/project 目录 |
| `runtime` | `Session.create/resume`；装配根实现为 `Assembly.runtime_for`，SDK 与测试用 `fixed_runtime` |
| `sources` | `Session.create/resume` 传给 `create_agent(sources=)`；Skill catalog 与记忆索引由装配根按定义选择的工具在这里构造 |

内存中构造的 `AgentDefinition`（测试、SDK）经一个自定义的 `DefinitionCatalog` 提供：Session 只按 ref 取定义，resume 因此总能用同一个 ref 重新取得定义。

`DefinitionCatalog` 的默认实现是 `ello_server.agent.BuiltinCatalog`（`agent/definition/catalog.py`）：以 `/` 开头的 ref 用 `load_agent_definition(Path(ref))`，否则 `load_builtin_definition(ref)`。远端入口只接受名称 ref（决策 Q11），由 T4/C1 在自己的入口校验，T1 不加开关。

### SessionStore

```python
class SessionWriter(MessageLog, Protocol):
    """一个已打开会话的追加端；实现 Agent 的 MessageLog。"""

    def write(self, data: RunStartedData | RunEndedData | SessionUpdatedData) -> None:
        """按序接收一条运行记录或会话参数更新；失败直接抛出。"""

    async def close(self) -> None:
        """持久化此前接收的全部记录并释放会话；之后不能再写入。"""


class SessionStore(Protocol):
    """会话事实记录的存储端口。seq 由实现按接收顺序分配，从 0 开始连续。"""

    async def create(self, header: SessionHeader) -> SessionWriter:
        """写入头记录（seq 0）并持久化，独占该会话。

        Raises:
            FileExistsError: 已存在该 id 的会话。
        """

    async def open(self, session_id: str) -> tuple[SessionWriter, list[SessionRecord]]:
        """独占打开已有会话以继续追加，返回全部有效记录；丢弃写入中途留下的尾行。

        Raises:
            SessionNotFoundError: 没有该会话（含 id 格式不合法）。
            SessionInvalidError: 缺少头记录、版本不受支持、seq 不连续或记录不合法。
            SessionLockedError: 会话已被其他写入者占用。
        """

    async def read(self, session_id: str) -> list[SessionRecord]:
        """只读取全部有效记录：不独占、不截断、不修补，忽略写入中途留下的尾行。

        Raises:
            SessionNotFoundError, SessionInvalidError
        """

    async def delete(self, session_id: str) -> None:
        """删除会话。调用方必须先关闭它的 writer。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionLockedError: 会话被另一个写入者占用；不删除。
        """
```

| 方法 | T1 调用方 | 之后的调用方 |
| --- | --- | --- |
| `create` | `Session.create` | Engine（经 Session）；[会话操作](session-ops.md#fork)的 `fork_session` |
| `open` | `Session.resume` | Engine（经 Session） |
| `read` | 测试（替代删除的 `Session.path`） | [会话操作](session-ops.md)的 fork 与 export、Engine 未加载会话的快照、恢复扫描（[存储设计](storage.md)） |
| `delete` | `Session.create` 失败回滚 | `Engine.delete`（[会话操作](session-ops.md#delete)）；`fork_session` 失败回滚 |
| `ids` | — | 投影的恢复扫描 |

```python
    async def ids(self) -> list[str]:
        """全部会话 id，无序。只供恢复扫描使用。"""
```

`JsonlSessionStore.ids` 在线程中遍历 `root/*/*/*/session-*.jsonl`，只返回由 id 算出的位置与实际位置一致的文件；`root` 不存在时返回空列表。不提供 `list()`：会话列表属于[存储设计](storage.md)的投影。

### 会话 ID

```python
def new_session_id(at: datetime) -> str:
    """32 位小写十六进制的时间有序 ID：前 12 位是 `at` 的 Unix 毫秒，后 20 位来自 `secrets.token_hex(10)`。"""
```

`new_session_id` 是 `session/store.py` 的包内函数，只由 `Session.create` 调用，不导出。Python 3.12/3.13 标准库没有 `uuid7`，按上面的布局直接拼接。Session 在 create 时以同一个 `at` 生成 `SessionHeader.created_at` 和 `id`。ID 编码创建时间，本机实现因此能直接由 ID 算出文件位置，resume 不需要扫描目录，T2 也不需要保存路径。ID 按创建时间排序。

### Session

```python
class Session:
    id: str
    header: SessionHeader

    @classmethod
    async def create(cls, deps: SessionDeps, *, cwd: Path, agent: str, model: str | None = None,
                     tool_mode: ToolMode = "native", interactive: bool = True,
                     observer: SessionObserver | None = None) -> Self: ...

    @classmethod
    async def resume(cls, deps: SessionDeps, session_id: str, *,
                     agent: str | None = None, model: str | None = None,
                     observer: SessionObserver | None = None) -> Self: ...

    async def stream(self, user_input: UserInput | None) -> AsyncIterator[AgentEvent]: ...
    async def run(self, user_input: UserInput) -> AgentResult: ...
    async def close(self) -> None: ...
    # 其余控制方法见“会话级控制”
```

删除 `Session.path`：会话不一定是本机文件，测试和会话导出改用 `store.read(id)`。删除公开的 `agent` 属性：调用方经[会话级控制](#会话级控制)操作会话，不能绕过运行记录。

`UserInput = str | Sequence[UserContent]`，从 `ello_server.agent` 导入，可携带图片（[Agent 架构 §5.4](../design/agent.md#54-用户输入与图片)）。

| 参数 | 含义 | 调用方 |
| --- | --- | --- |
| `create(agent=)` | 定义 ref，经 `deps.definitions.load` 加载并写入头记录，供 resume 重新加载 | exec（`--agent` 的绝对路径或 profile 的 `default_agent`）；T3 |
| `create(model=)` | 覆盖定义中的模型引用，写入头记录 | exec `--model` |
| `create(tool_mode=)` | 工具模式，写入头记录，会话内不再改变；resume 不接受这个参数 | `Engine.create`（协议 `session.create`）；SDK；live 测试 |
| `create(interactive=)` | 是否暴露需要用户应答的工具，写入头记录，会话内不再改变；resume 不接受这个参数 | `Engine.create`（协议 `session.create`，`ello -p` 传 False） |
| `resume(agent=)` | 本次进程改用另一个定义 ref，不写入记录 | exec `--resume --agent` |
| `resume(model=)` | 切换会话模型：追加 `session.updated(model=…)`，之后的 resume 继续使用 | exec `--resume --model` |

## 行为规则

### create

1. `environment = deps.environment(cwd)`；`definition = deps.definitions.load(agent)`；`runtime = await deps.runtime(environment)`。任一步失败直接抛出，不写存储。
2. `definition = definition.with_defaults(runtime.defaults)`，`model` 非空时覆盖 `definition.model`。
3. `at = datetime.now(UTC)`，`header = SessionHeader(id=new_session_id(at), created_at=at, cwd=str(environment.cwd), agent=agent, model=definition.model, tool_mode=tool_mode, interactive=interactive)`。
4. `writer = await deps.store.create(header)`。
5. `create_agent(definition, runtime, environment=environment, log=writer, sources=deps.sources(environment, definition), agent_id=header.id, session_id=header.id, tool_mode=header.tool_mode, interactive=header.interactive)`。失败或被取消时 `await writer.close()`、`await deps.store.delete(header.id)`，再抛出原异常。

### resume

1. `writer, records = await deps.store.open(session_id)`。
2. `params = session_params(records)`（见[会话参数](#会话参数)）；`agent` 参数非空时本次改用它，`model` 参数非空时优先于记录中的模型。
3. 构造 environment、definition、runtime、sources 和 Agent（`tool_mode`、`interactive` 取头记录），历史为全部 `message` 记录加上修补消息（第 4 步），checkpoint 为最后一条 `compaction`，`pruned_before` 为最后一条 `prune` 的 `before`（没有时为 0，见[请求级工具输出裁剪](context-pruning.md#持久化)）。
4. 修补：最后一条 `ModelResponse` 含工具调用而没有配对结果时，为每个未配对调用生成失败的 `ToolReturnPart`（`RUN_CANCELLED`，文案 `Session interrupted; the tool call may or may not have run.`），工具不重新执行；有 `run.started` 而没有对应 `run.ended` 时生成 `run.ended(status="interrupted")`。两者由纯函数 `interruption_repairs(records, at=)`（`session/repairs.py`）计算，投影的恢复扫描调用同一个函数。修补不区分工具：崩溃前挂起的 `request_user_input` 调用同样补为这条失败结果，请求随运行失效，不重新挂起（[request_user_input](../tools/request_user_input.md#进程停止与恢复)）。
5. Agent 装配成功后才写入：修补消息经 `writer.append`；对每个中断的运行，`deps.trajectories` 非 None 时先 `await deps.trajectories.run_ended(header, definition, ended)`，再经 `writer.write` 写入该 `run.ended`；`model` 参数与当前会话模型不同时写 `session.updated`（新模型，保留最后一条记录的 `model_settings` 与 `title`），然后 `await writer.sync()`。
6. 第 3 步失败或被取消时 `await writer.close()` 后抛出：会话记录不变（只有第 1 步丢弃的尾行已被截掉），执行目录被删除或定义失效的会话仍能 `store.read`。

### stream 与 close

- `stream` 先检查繁忙与输入（见[会话级控制](#会话级控制)），失败时直接抛出，不写 `run.started`；通过后生成 `run_id`，先写 `run.started`，再以该 `run_id` 调用 `agent.stream`；终态事件后（`finally` 中）先在 `deps.trajectories` 非 None 时 await `run_ended(header, definition, ended)`，再在内层 `finally` 中写 `run.ended` 并 sync：采集失败或被取消都不影响 `run.ended` 写入，订阅者看到 `run.ended` 时 Trajectory 文件已经落盘（[Trajectory](trajectory.md#采集时机)）。`run` 消费同一条流。
- `close` 见[会话级控制](#会话级控制)；以 `async with` 使用。

### 会话级控制

`Session` 是会话唯一的控制面：运行、排队、取消、压缩、切换参数和关闭都经过它，运行记录因此不会被绕过。[Engine](engine.md) 的 `ActiveSession` 在它之上加持久化队列和订阅；SDK 嵌入直接使用它。过渡期的 `ello-server exec` 也直接使用它，只做下表中替换 `session.agent` 的最小改动，不依赖本节的其他能力。

```python
class SessionObserver(EventSink, Protocol):
    """同步接收本会话的每条记录与每个 Agent 事件；不得阻塞或抛出异常。"""

    def record(self, record: SessionRecord) -> None:
        """writer 接收一条记录并 flush 之后调用；`record.seq` 已分配。"""

    # emit(event: AgentEvent) 继承自 EventSink


class Session:
    definition: AgentDefinition          # 本次打开加载并补全默认值的定义
    runtime: AgentRuntime
    params: SessionParams                 # 当前模型、model_settings、title

    @property
    def busy(self) -> bool: ...           # 有活动运行或手动压缩

    def validate_input(self, user_input: UserInput) -> None: ...
    async def steer(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt: ...
    async def follow_up(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt: ...
    async def wait_input(self) -> None: ...
    def withdraw_inputs(self) -> None: ...  # 从 SteerQueue 移除全部 steer 与 follow_up，保留任务完成通知
    def append(self, request: ModelRequest) -> None: ...   # 空闲时把一条请求追加进历史，不开始运行
    def shell_output(self, text: str, *, item_id: str, command: str, exit_code: int) -> None: ...  # 运行中排入一条 shell 输出
    def respond(self, request_id: str, response: UserInputResponse) -> None: ...  # 回答挂起的待应答请求
    @property
    def environment(self) -> Environment: ...
    async def cancel(self) -> None: ...
    async def compact(self, instructions: str | None = None) -> ContextCompacted: ...
    async def update(self, *, model: str | None = None, model_settings: SessionModelSettings | None = None,
                     title: str | None = None) -> SessionParams: ...
    async def context_tokens(self) -> int: ...
    @property
    def context_window(self) -> int | None: ...
```

| 成员 | 调用方 |
| --- | --- |
| `create/resume(observer=)` | `ActiveSession`（发布入口）；SDK 不传 |
| `definition` | 过渡期 exec 打印定义名（替代 `session.agent.definition.name`） |
| `runtime` | `ActiveSession` 的自动标题（解析 `auxiliary`） |
| `params` | `ActiveSession` 的快照与 `update` 的比较 |
| `busy` | `ActiveSession.compact` 的繁忙判断 |
| `validate_input` | `ActiveSession.submit`（持久化之前） |
| `stream(None)` | `ActiveSession` 的驱动任务 |
| `stream(input)`、`run` | SDK；过渡期 exec（行为不变） |
| `steer`、`follow_up` | `ActiveSession.submit`；SDK |
| `wait_input` | `ActiveSession` 的驱动任务 |
| `withdraw_inputs` | `ActiveSession.interrupt`（[Engine 的中断](engine.md#中断)） |
| `append`、`shell_output` | `ActiveSession.run_shell`（[Engine 的 shell 命令](engine.md#shell-命令)） |
| `environment` | `ActiveSession.run_shell` 运行命令；`close` |
| `respond` | `ActiveSession.respond`（[Engine 的待应答请求](engine.md#待应答请求)）；SDK 在 `stream()` 中看到 `UserInputRequested` 后调用 |
| `cancel` | `ActiveSession.interrupt` 与 `_cancel`；过渡期 exec 的 SIGINT（替代 `session.agent.cancel()`） |
| `compact` | `ActiveSession.compact` |
| `update` | `ActiveSession.update`；`resume(model=)` 走同一构造路径 |
| `context_tokens`、`context_window` | `ActiveSession` 的上下文占用 |
| `close` | `ActiveSession.close`；SDK 与过渡期 exec 的 `async with` |

行为规则：

- **observer**：传入时 Session 把 writer 包成私有的 `_ObservedWriter`：`append`、`append_compaction`、`append_prune`、`write` 先交给内层 writer（flush），再按接收顺序分配 `seq`（起点为 `open` 返回的记录数），构造对应的 `SessionRecord` 交给 `observer.record`。同一个 observer 经 `create_agent(sinks=(observer,))` 接收 Agent 事件，因此记录与事件在 producer task 内同序。头记录在 observer 挂上之前写入，不通知；resume 的修补记录在 Agent 装配之后写入，会通知。不传 observer 时不包装。
- **stream**：依次检查 `busy`（`RunBusyError`）、`user_input` 非 None 时 `validate_input`、`user_input` 为 None 时队列非空（否则 `ValueError`，属于调用方错误）；然后写 `run.started`、调用 `agent.stream`。检查与 Agent 登记运行之间没有 `await`，不会出现 `run.started` 之后才发现繁忙的幽灵运行。Agent 登记运行后、第一次模型请求前 `await writer.sync()`：投影随之提交，会话列表在模型第一次响应之前就显示 `running`（[会话操作](session-ops.md#列表)）；这次 sync 不在检查与登记之间，不影响上面的保证。`run.ended` 在终态事件后写入，`failed` 时同时写 `error_message`（`ElloError` 的安全文案）。
- **批量交付**：运行的第一次模型请求前，Agent 取出队列中全部待交付项（steer、follow_up、任务完成通知），与 `user_input`（非 None 时排在最前）合成**一条** `ModelRequest`，每项一个 `UserPromptPart`，`metadata = {"input_ids": [队列项的幂等 ID，按顺序]}`（任务完成通知的 ID 为 `task:<task_id>`；没有队列项时不设 metadata）。之后每次模型请求前同样合并 steer 与任务完成通知（[Agent 架构 §7](../design/agent.md#7-steerqueue-消息队列)）。
- **follow_up**：只入队，空闲时不再直接追加进历史；下一次 `stream` 把它作为首批交付。SDK 在 `run` 之后调用 `follow_up` 时需要再调用一次 `stream(None)`；`ActiveSession` 的驱动任务由 `wait_input` 唤醒后自动完成这一步。
- **wait_input**：`SteerQueue` 非空时返回，不取出队列项。
- **withdraw_inputs**：`agent.withdraw_inputs()`；同步，调用方在会话输入锁内调用，与 `InputQueue.withdraw` 保持一致。
- **append**：`busy` 时抛 `RunBusyError`；否则 `agent.append(request)`：经 `MessageLog` 写入记录（observer 随之收到 `record`）并追加进历史，不写 `run.started`。`request.parts` 必须全部是 `UserPromptPart`，否则 `ValueError`（调用方错误）。
- **environment**：create/resume 时经 `EnvironmentFactory` 构造的那一个实例。
- **cancel**：取消当前运行或手动压缩；空闲时什么也不做。
- **respond**：`agent.respond(request_id, response)`，同步；异常（`RequestNotPendingError`、`InvalidParameterError`）原样抛出。不写记录：回答的事实是随后的工具结果（[request_user_input](../tools/request_user_input.md#进程停止与恢复)）。
- **compact**：`busy` 时抛 `RunBusyError`。手动压缩的 Compactor 事件经 sinks 发出（`run_id` 为空字符串），不进入任何运行的事件流。
- **update**：参数全为 None 或与 `params` 相同时直接返回。否则 `runtime.model_resolver.resolve(model)`（失败抛 `ModelConfigError`，什么都不改）→ 构造新的 `SessionParams`（`title` 违反长度约束时抛 `InvalidParameterError`）→ `writer.write(SessionUpdatedData(...))` 并 `sync` → `agent.update(resolved, model_settings)` 替换下一次请求的模型、合并后的设置、上下文窗口和压缩阈值 → 更新 `params`。`resume(model=)` 用同一构造路径，保留最后一条记录中的 `model_settings` 与 `title`。
- **context_tokens / context_window**：`Compactor.used_tokens()`；`min(档案 context_window, max_context_tokens)`，档案未声明窗口时为 None。
- **close**：依次 `agent.aclose()`（取消并等待本 Agent 拥有的后台任务，之后的完成回调不再入队）、`environment.aclose()`（回收会话中启动的后台进程，见 [Environment](environment.md#关闭)；Session 保存它经 `EnvironmentFactory` 构造的 Environment，只用于关闭）、`writer.close()`；前两步的异常记日志后继续，`writer.close()` 的异常向上抛出。幂等。

**writer 的可见性与并发**：`append`/`write` 返回前已 flush，同进程的 `store.read` 随即可见（Engine 的 `records` 依赖这一点）。`sync` 允许并发调用：每次返回时此前接收的全部记录已持久化；`JsonlSessionStore` 的 fsync 天然满足，投影装饰器以内部锁串行化提交。

### 并发与取消

- 同一会话同时只有一个 writer：`JsonlSessionStore` 以文件锁保证，跨进程和同一进程内都成立。第二个 `open` 抛 `SessionLockedError`（B2009）。exec 与 L1 的 daemon 因此不会并发写同一会话（决策 Q4）；T3 的 Engine 对被 exec 占用的会话返回同一错误码。
- `read` 不加锁，可以与 writer 并发：只返回已完整写入的行。
- create/resume 在任一 `await` 处被取消时，按上面的失败路径关闭 writer；create 还删除已写入的头记录。
- 取消也可能落在 `store.create`/`store.open` 内部，这时由 store 保证不留下会话、不占用会话（`SessionStore` 的契约），分两层：取消一次时，先关闭已打开的句柄（`create` 还删除头记录），再传播取消，调用方随即重试 `open` 能成功；清理期间再次被取消（包括 `asyncio.run` 收尾时取消全部任务）时立即传播，清理在后台完成，在此之前对同一会话的 `open` 可能抛 `SessionLockedError`（B2009）。清理本身失败（例如删除文件时的 `OSError`）时会话可能留下，失败写入诊断日志（装配根启用日志后可见）。`JsonlSessionStore` 的做法：线程不能被中断，第一次取消时在 shield 下等线程跑完并丢弃结果；再次取消时标记放弃，由线程自己丢弃，或者把已交出的结果提交给 executor 丢弃。线程经 `run_in_executor` 运行，得到的是 Future 而不是 Task，Runner 收尾时不会取消它。

## 记录格式

每行一条记录：`{"seq": n, "kind": ..., "data": ...}`。`seq` 从 0 开始连续递增，是会话内记录的稳定 ID（决策 Q14），T2 的消息索引以 `(session_id, seq)` 为主键。记录模型是 Pydantic 判别联合（`kind` 判别），整行由 `TypeAdapter` 序列化和校验，不手拼 dict。格式版本 `v` 保持 1：新增 kind 属于兼容扩展。

| kind | data |
| --- | --- |
| `session.created` | `v`（格式版本，当前 1）、`id`、`created_at`、`cwd`、`agent`（定义 ref：内置定义名或定义文件的绝对路径）、`model`（模型引用）、`tool_mode`（`native` 或 `code`，缺省 `native`；旧记录没有该字段时取缺省值，见 [Code Mode](code-mode.md#工具模式)）、`interactive`（缺省 true，旧记录没有该字段时为 true，见[协议的交互会话](../protocol/README.md#交互会话)） |
| `message` | 一条 Pydantic AI `ModelMessage` |
| `run.started` | `run_id`、`at` |
| `run.ended` | `run_id`、`at`、`status`（`completed`、`failed`、`cancelled`、`interrupted`）、`usage`（仅 `completed`）、`error_code` 与 `error_message`（仅 `failed`） |
| `compaction` | [Checkpoint](compaction.md#checkpoint) 的全部字段：`summary`、`first_kept`、`read_files`、`modified_files`、`tokens_before`、`usage`（摘要请求的 `RunUsage`；旧记录缺省为零，兼容扩展） |
| `session.updated` | `at`、`model`、`model_settings`、`title`：写入时刻的全部可变参数 |
| `prune` | `before`：[请求级工具输出裁剪](context-pruning.md#持久化)的水位，历史索引 |

第 0 行总是 `session.created`，头记录不可变；格式版本、会话 ID、执行目录只出现在这一行。

```python
class SessionModelSettings(_Model):
    """会话层对请求设置的覆盖；字段名与 Pydantic AI ModelSettings 的键相同。"""

    thinking: ThinkingLevel | None = None


class SessionParams(_Model):
    """会话当前生效的可变参数。"""

    model: str = Field(min_length=1)
    model_settings: SessionModelSettings = SessionModelSettings()
    title: str | None = Field(default=None, min_length=1, max_length=80)


class SessionUpdatedData(SessionParams):
    """会话参数更新：写入时刻的全部可变参数。"""

    at: datetime
```

| 字段 | 写入方 | 读取方 |
| --- | --- | --- |
| `at` | 同上 | 投影 `updated_at` |
| `model` | `Session.update`（Engine 切换模型）；`Session.resume(model=)`（exec `--resume --model`） | `Session.resume`；投影到 `sessions` |
| `model_settings.thinking` | `Session.update`（Engine 切换 effort） | `Session.resume` 合并进请求设置；快照 |
| `title` | `Session.update`（Engine 自动标题、会话重命名） | 快照；投影 `sessions.title` |

为什么是 `ModelSettings` 的子集、为什么 effort 直接是 `thinking`，见 [Engine](engine.md#会话参数与切换)。旧记录缺 `model_settings`、`title` 时取默认值。

`RunEndedData` 增加 `error_message: str | None = None`：`failed` 时为 `ElloError` 的安全文案，供重连后的 Client 与 Channel 显示失败原因。另增加 `aborted_usage: RequestUsage | None = None`：`cancelled`、`failed` 时被中断的那次流式请求中 provider 已报告的用量，计入会话累计（[Engine 的用量](engine.md#用量)）。

`prune` 由 `SessionWriter.append_prune` 写入：Agent 的 `ContextManager.prune` 经 `MessageLog` 端口调用它，与 `message`、`compaction` 同序。读取方是 `Session.resume`，取最后一条的 `before` 作为 `pruned_before`。记录模型为 `PruneRecord`（`kind: Literal["prune"]`），`data` 为 `PruneData(before: int = Field(ge=0))`。旧会话中没有这种记录，读取时水位为 0。

### 会话参数

会话参数是配置优先级链的 session 层（见[配置](config.md#优先级)）：

- 模型、`model_settings`、标题：最后一条 `session.updated` 的全部字段（全量快照，不逐字段合并）；没有这种记录时取头记录的 `model`，其余为默认值。推导由 `session/records.py` 的包内纯函数 `session_params(records: Sequence[SessionRecord]) -> SessionParams` 完成（`records[0]` 必须是头记录），调用方是 `Session.resume`、[会话操作](session-ops.md)的 `fork_session`（新会话沿用原会话当前参数）与 `export_markdown`（文件头的当前模型）；
- 请求设置：`{**resolved.settings, **definition.model_settings, **params.model_settings.model_dump(exclude_none=True)}`，会话层覆盖档案和定义；
- 定义 ref：头记录的 `agent`；`resume(agent=)` 只影响本次进程。
- 工具模式：头记录的 `tool_mode`，不是可变参数，不出现在 `session.updated` 中（ello-dev ADR-0005）。
- 交互：头记录的 `interactive`，同样不可变。

运行中切换由 `Session.update` 追加同一种记录，Agent 从下一次模型请求起使用新参数（[Engine](engine.md#切换)）。

### 读取规则

`open` 与 `read` 共用同一个解析函数，只在尾行处理上不同：

1. 最后一行没有换行符，或不是可解码的 JSON（`pydantic_core.from_json` 失败）：视为写入中途留下的残行。`open` 截掉它，`read` 忽略它。
2. 其他任何一行 JSON 解码失败，或 JSON 完整但记录校验失败（包括新版本写入的未知 kind）：抛 `SessionInvalidError`，不截断、不修改文件。
3. `seq` 不等于行号，或第 0 行不是 `session.created`、其他行是 `session.created`：抛 `SessionInvalidError`。
4. 没有任何有效记录：抛 `SessionInvalidError`。

## JsonlSessionStore（本机实现）

```python
class JsonlSessionStore:
    """会话记录保存为 `root` 下按 UTC 日期分层的 JSONL 文件。"""

    def __init__(self, root: Path) -> None: ...
```

- 位置：`<root>/YYYY/MM/DD/session-YYYY-MM-DDThh-mm-ss-<session-id>.jsonl`，时间一律取自 ID 前 12 位的毫秒时间戳（UTC），`create` 与 `open` 因此算出同一路径。本机 profile 的 `root` 是 `<ELLO_HOME>/sessions`（[装配根](assembly.md)）。定位是纯计算，不扫描目录。
- ID 校验：`session_id` 必须是 32 位小写十六进制，否则 `open`/`read`/`delete` 抛 `SessionNotFoundError`、`create` 抛 `ValueError`。这是防路径穿越的边界。
- 写入：每条记录连同换行一次 `write` 后立即 `flush`（交给内核，进程崩溃不丢）；`sync` 在线程中执行 `os.fsync`（扛断电）。`close` 先 fsync 再关闭文件。
- 独占：`create` 以 `open("xb")` 创建，`open` 以 `open("r+b")` 打开，随后都对文件加 `fcntl.flock(LOCK_EX | LOCK_NB)`；加锁失败时关闭句柄并抛 `SessionLockedError`。锁随文件关闭或进程退出释放。截断尾行发生在取得锁之后。`open` 取得锁后 `os.fstat(fd).st_nlink == 0`（打开与加锁之间文件被删除）时关闭句柄并抛 `SessionNotFoundError`。
- `delete` 以 `open("rb")` 打开文件并加同样的非阻塞排他锁，失败时抛 `SessionLockedError`、不删除；成功后删除文件，再自下而上删除变空的日期目录，不删除 `root` 本身（[会话操作](session-ops.md#delete)）。
- 阻塞 IO（创建目录、打开、读取、截断、fsync、删除）都在 `asyncio.to_thread` 中执行；`append`/`write` 是同步的单次写入。

### 体积规则

1. 只存定稿消息：不存流式增量、工具事件或任何事件副本，每条 `ModelMessage` 只存一次；
2. envelope 最小：每行只有 `seq`、`kind`、`data`，不重复会话级元数据，不单独带 ID 和时间戳（`seq` 即 ID，`ModelMessage` 自带 timestamp）；
3. `message` 使用 `exclude_none=True` 序列化，可完整还原；不使用 `exclude_defaults`，它会丢掉 `kind`/`part_kind` 判别字段；
4. 体积上限由工具输出截断控制（[工具通用约定](../tools/README.md#输出)）；thinking 签名等 provider 元数据保留，继续对话需要它们；
5. 请求级裁剪只写一条 `prune` 水位记录，不写裁剪后的内容副本。

验收：同一任务的会话文件体积不超过 claude-code 的同类会话文件。

### 图片

图片以 Pydantic AI 原生 JSON 内联在 `message` 记录中：`BinaryContent` 为 `{"data": <base64>, "media_type", "kind": "binary", "identifier"}`（`_Model` 已配置 `ser_json_bytes="base64"`，与 `ModelMessagesTypeAdapter` 一致），`ImageUrl` 只存 URL。不外置为单独文件：

- 体积有上界：每张图片不超过 `MAX_IMAGE_BYTES`（3.75 MB，base64 约 5 MB），由输入校验和 `read` 保证；
- 会话记录自包含，resume、export、fork 只需 `store.read` 一个会话，不需要第二个事实源（storage.md 规定大值文件"只在需要独立生命周期时使用"，图片没有独立生命周期）；
- 同一张图片每条消息只存一次；`identifier`（内容哈希前缀）使重复读取同一图片可以被识别，但不做跨消息去重。

与 claude-code 的对比：它的 transcript 同样内联 base64，`image-cache/` 只供 UI 点开图片使用，不参与恢复。体积验收"不超过 claude-code 同类会话"对含图片的会话同样适用。

## 投影挂接点（T2）

T2 的 SQLite 投影不改 Session：它以装饰器包装 `SessionStore`，返回的 writer 包装内层 writer。

```text
Session / Agent ──append/write──> ProjectedWriter ──> JsonlWriter（flush）
ReActLoop / Session ──sync──> ProjectedWriter.sync:
                                 await inner.sync()          # 事实已持久
                                 await repository.apply(自上次 sync 以来收到的记录)
                              返回
```

- 投影的提交顺序由此固定：事实写入 → 持久化 → 投影提交（architecture §6.2）。投影可以并发 `sync`（标题写入与运行重叠），装饰器以内部锁串行化提交。
- 向订阅者的发布不等 `sync`：`SessionObserver` 在记录 flush 之后即收到它（[会话级控制](#会话级控制)），transcript 实时出现；断电丢失的尾部记录与已显示的临时输出同属可丢失内容，重连以快照为准（[Engine](engine.md#发布入口)）。
- 投影装饰器按接收顺序自行计数得到每条记录的 `seq`（`open` 返回的记录数是起点），不需要本端口返回值。
- 装饰器由装配根组合：`ProjectedSessionStore(JsonlSessionStore(paths.sessions), repository)`。T1 不写这个类。
- 端口不提供字节范围：投影以 `(session_id, seq)` 定位记录，恢复扫描按 seq 补齐（见[存储设计](storage.md#恢复扫描)）。

## SDK 嵌入

第三方只 import 公共入口即可组装会话，不经过装配根、不读取 `ELLO_HOME` 或 `~/.ello`。这段代码同时是 `tests/integration/test_sdk.py` 的主体（`HOME` 指向空的临时目录运行）：

```python
import asyncio
import tempfile
from collections.abc import AsyncIterator
from pathlib import Path

from pydantic_ai.messages import ModelMessage
from pydantic_ai.models.function import AgentInfo, FunctionModel

from ello_server.agent import AgentRuntime, BuiltinCatalog
from ello_server.environment import LocalEnvironment
from ello_server.models import StaticResolver
from ello_server.session import JsonlSessionStore, Session, SessionDeps, fixed_runtime


async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
    yield "hello from ello"


async def main(root: Path) -> None:
    work = root / "work"
    work.mkdir(parents=True)
    runtime = AgentRuntime(model_resolver=StaticResolver(FunctionModel(stream_function=reply)))
    deps = SessionDeps(
        store=JsonlSessionStore(root / "sessions"),
        environment=LocalEnvironment,
        definitions=BuiltinCatalog(),
        runtime=fixed_runtime(runtime),
    )
    async with await Session.create(deps, cwd=work, agent="ello") as session:
        result = await session.run("hello")
    records = await deps.store.read(session.id)
    print(result.output, [record.kind for record in records])


asyncio.run(main(Path(tempfile.mkdtemp())))
```

`AgentRuntime.user_dir` 缺省为 None，不读取任何用户级文件。

`LocalEnvironment` 不带 `env` 时继承宿主进程的环境变量，不修改 PATH，所以 grep、glob 工具要求 `rg` 已经在 PATH 上。如果要用 Server 依赖自带的 rg，可以像本机 profile 那样构造 env，替换上例中 `main` 里的 `deps`：

```python
import os
from functools import partial
from pathlib import Path

from ello_server.environment import LocalEnvironment, link_bundled_tools

tools_dir = Path("/var/lib/myapp/ello-bin")        # 宿主应用自己的目录
bin_dir = link_bundled_tools(tools_dir)            # 只含指向 bundled rg 的符号链接
env = {**os.environ, "PATH": f"{os.environ['PATH']}{os.pathsep}{bin_dir}"}
deps = SessionDeps(
    store=JsonlSessionStore(root / "sessions"),
    environment=partial(LocalEnvironment, env=env),
    definitions=BuiltinCatalog(),
    runtime=fixed_runtime(runtime),
)
```

## 文件布局

```text
session/
├── __init__.py        # 公共导出（见上）
├── deps.py            # SessionDeps、EnvironmentFactory、RuntimeFactory、SourceFactory、TrajectorySink、DefinitionCatalog
├── store.py           # SessionStore、SessionWriter、new_session_id
├── jsonl_store.py     # JsonlSessionStore：由 log.py 改写（路径、锁、读取规则、删除）
├── records.py         # 记录模型；新增 SessionUpdatedData/SessionUpdatedRecord、PruneData/PruneRecord；SessionParams、SessionModelSettings、RunEndedData.error_message（Engine）；session_params 推导函数
├── fork.py            # fork_session（会话操作）
├── export.py          # export_markdown、export_jsonl（会话操作）
├── repairs.py         # InterruptionRepairs、interruption_repairs（由 session.py 的修补函数移入）
└── session.py         # Session
agent/definition/catalog.py   # BuiltinCatalog
```

删除：`session/log.py`（并入 `jsonl_store.py`）；`session.py` 的 `_home`、`_session_path`、`_find_session`、`_load_definition`、`LocalEnvironment` 导入；`Session.path`。

## 测试要点

记录与读取（`tests/unit/session/test_jsonl_store.py`，直接测 `JsonlSessionStore`）：

- 正常：每种记录往返（含 `session.updated`、`prune`）、`exclude_none` 往返、含 `BinaryContent` 与 `ImageUrl` 的用户输入和含图片的 `ToolReturnPart` 往返后与原消息相等（`data` 字节一致）、seq 连续、头记录唯一；文件位于 `root/YYYY/MM/DD/` 且文件名含 ID；`new_session_id` 按时间排序且能还原日期。
- 边界：缺少换行的尾行、不可解码的尾行被 `open` 截掉、被 `read` 忽略且文件不变；只有头记录的会话。
- 非法输入：头记录后一行完整的未知 kind（QA-1）使 `open` 和 `read` 抛 `SessionInvalidError` 且文件行数不变；中间行损坏、缺少头记录、`v` 不受支持、seq 跳号；`../x`、大写或长度不对的 ID 在四个方法中的表现。
- 并发：同一会话第二次 `open` 抛 `SessionLockedError`（同进程两次打开即可观察）；`close` 后可以再次 `open`；`read` 在 writer 打开时可用。
- 关闭：会话中经后台 bash 启动的 `sleep 100` 在 `Session.close` 返回后不再存在；`aclose` 抛出时 writer 仍被关闭。
- 删除：`delete` 后 `read` 抛 `SessionNotFoundError`，空日期目录被清除；writer 打开时 `delete` 抛 `SessionLockedError` 且文件仍在；`delete` 与 `open` 并发时 `open` 得到 `SessionNotFoundError`。
- 枚举：`ids` 返回已创建的 id，忽略位置与 id 不符的文件，`root` 不存在时返回空列表。

Session（`tests/unit/session/test_session.py`，以 `SessionDeps` 装配，断言改用 `store.read`）：

- 正常：消息与工具结果顺序和内存历史一致；工具轮次和运行结束时调用 `sync`；resume 后继续对话；`resume(model=)` 写入 `session.updated`，下一次无参数 resume 仍使用该模型；compaction 后恢复视图一致；裁剪后 resume 的 `pruned_before` 与视图一致；图片输入写入会话记录并在 resume 后原样重建。
- 注入：`deps.environment` 收到 create 的 cwd 和 resume 时头记录的 cwd；`deps.sources` 收到补全默认值后的定义，返回的 source 贡献出现在模型请求中；工具在 `ctx.session_id` 中看到会话 ID；`ctx.agent_id` 在 resume 前后相同。
- 边界：resume 修补未配对工具调用且只补一次；未结束运行标为 interrupted；没有 `prune` 记录的会话水位为 0。
- 非法输入：`validate_input` 失败时 `stream` 抛出且不写 `run.started`。
- 下游失败：`definitions.load` 抛 `FileNotFoundError` 时 create 不写任何记录；`create_agent` 失败时头记录被删除；resume 时 `deps.environment` 抛 `FileNotFoundError`（cwd 已删除）时会话记录不变、锁已释放、`store.read` 仍可读；写入失败使运行失败。
- 取消：`deps.runtime` 挂起时取消 create，头记录被删除、锁释放。

会话级控制（`tests/unit/session/test_control.py`）：

- 正常：observer 收到的记录与 `store.read` 逐条相等（含 `seq`），模型流事件先于对应 `message` 记录；空闲时 `steer` 两条后 `stream(None)`，第一次请求是一条含两个 `UserPromptPart` 的 `ModelRequest`，`metadata["input_ids"]` 有序；`update(model_settings=SessionModelSettings(thinking="low"))` 后下一次请求设置含 `thinking == "low"`，resume 后保持；`resume(model=)` 保留已有 `title`；`run.started` 在第一次模型请求之前已被 sync（`FunctionModel` 阻塞时 `store.read` 与投影都可见）；`session_params` 对没有 `session.updated`、有多条 `session.updated` 的记录分别取头记录模型与最后一条。
- 边界：`follow_up` 在空闲时不进入历史，直到下一次 `stream(None)`；`update` 参数无变化时不写记录；旧会话的 `session.updated` 缺 `model_settings`、`title` 时读取为默认值。
- 非法输入：`stream(None)` 在队列为空时抛 `ValueError` 且不写 `run.started`；繁忙时 `stream`、`compact` 抛 `RunBusyError` 且不写 `run.started`（不再出现只有 `run.started` 与 `cancelled` 的幽灵运行）；`update(model="nope")` 抛 `ModelConfigError` 且没有新记录。
- 下游失败：`environment.aclose` 抛错时 `close` 仍释放锁（之后 `store.open` 成功）。
- 取消：运行中 `cancel` 后 `run.ended(status="cancelled")`；`close` 时后台任务被取消，其完成回调不写入记录。

SDK：上面的示例测试在 `HOME`、`ELLO_HOME` 指向空临时目录时通过，且运行后临时 `HOME` 下没有任何文件。

live（`make test-live`，行为不回归）：先 `exec` 修复测试，再 `--resume` 询问上一轮改了什么；强制 compaction 后仍完成任务；live 测试读取会话记录改用 `JsonlSessionStore(home / "sessions").read(id)`，读取用户配置改用 `Paths.from_env().config`。

## 不做

- `SessionStore.list()`：会话列表属于投影（[存储设计](storage.md)），没有投影的调用方目前不需要列表。
- 用 `SESSION_LOCKED` 以外的方式跨进程协调（例如锁文件、租约）：`flock` 随进程退出释放，崩溃后不需要清理。
- steer/follow_up 的持久化：由 [Engine](engine.md) 的 `InputQueue` 负责，`Session` 只持有内存中的 `SteerQueue`；SDK 嵌入不需要跨进程的输入队列。
- 后台任务的持久化：任务随会话关闭被取消，完成通知只在内存中。
