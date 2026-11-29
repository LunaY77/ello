# Session 与会话持久化

本文件描述持久化会话（`ello_agent/session/`）的记录格式、存储端口、create/resume 生命周期、会话级控制面与内核会话列表。围绕整个会话的列表与删除契约见[会话操作](session-ops.md)。

## 职责与边界

Session（`ello_agent/session/`）负责：

- 会话身份与头记录：`id`、`created_at`、`cwd`、`agent`、`model`、`harness`；
- create / resume：经注入端口取得存储、执行环境、定义和运行时，装配 Agent；
- 运行记录（`run.started` / `run.ended`）与会话参数更新（`session.updated`）；
- resume 修补：未配对工具调用与未结束运行的自动修补（`interruption_repairs`）；
- `SessionStore` 端口及其内置实现 `JsonlSessionStore` 与 `MemorySessionStore`。

Session 不负责：物理目录的默认位置（由调用方或装配根向 `JsonlSessionStore(root)` 注入）；执行环境的构造（`EnvironmentFactory`）；定义来源的解析（`DefinitionCatalog`）；配置读取与运行时构造（`RuntimeFactory`，由[装配根](assembly.md)提供）；服务控制面会话表、持久输入队列与自动标题。

`session/` 不导入 `LocalEnvironment`、`ello.config`、`ello.assembly`，不调用 `Path.home()`，也不读取环境变量。

```text
Session（ello_agent/session/）
  ├─ create / resume / stream / run / update / compact / cancel / close
  └─ 依赖 SessionDeps：
       store:        SessionStore         → SessionWriter（实现 MessageLog）
       environment:  EnvironmentFactory   → Environment
       definitions:  DefinitionCatalog    → AgentDefinition
       runtime:      RuntimeFactory       → AgentRuntime（按执行目录的生效配置）
       sources:      SourceFactory        → 会话级 MessageSource
                │  create_agent(definition, runtime, environment=, log=writer, history=, checkpoint=,
                │               pruned_before=, sources=, sinks=, model_settings=,
                │               agent_id=session_id, session_id=session_id)
                ▼
Agent（ello_agent/）                只依赖 MessageLog 端口
```

持久化与"追加进历史"严格同序，由 Agent 内部经 `MessageLog` 端口完成；事件流只服务于观察者。未通过 Session 使用 Agent（如测试或无状态嵌入）时可以不传 `log`，历史仅驻留内存。

## MessageLog 端口

定义在 `ello_agent/context/log.py`，由 `ello_agent` 导出，契约与存储介质无关：

```python
class MessageLog(Protocol):
    def append(self, message: Message) -> None: ...
    def append_compaction(self, checkpoint: Checkpoint) -> None: ...
    def append_prune(self, before: int) -> None: ...
    async def sync(self) -> None: ...
```

- `append`、`append_compaction`、`append_prune` 按序接收一条记录，失败直接抛出，运行以 `InternalError` 结束；实现可以缓冲；
- `sync` 返回后，此前接收的全部记录已持久化；
- `ReActLoop` 在每个工具轮次的结果追加之后、以及运行结束时调用 `sync`，确保可能产生外部副作用的节点已落盘；
- `Checkpoint` 是 compaction 的领域对象，见 [Compaction](compaction.md#checkpoint)。

## 公共契约

`ello_agent.session` 导出：`Session`、`SessionObserver`、`SessionDeps`、`SessionStore`、`SessionWriter`、`JsonlSessionStore`、`MemorySessionStore`、`EnvironmentFactory`、`DefinitionCatalog`、`RuntimeFactory`、`SourceFactory`、`fixed_runtime`、`INTERRUPTED_TOOL_CALL`、`InterruptionRepairs`、`interruption_repairs`、会话摘要 `SessionSummary`、`SessionPage`、`SessionRunStatus`，以及记录模型 `SessionRecord`、`HeaderRecord`、`MessageRecord`、`RunStartedRecord`、`RunEndedRecord`、`CompactionRecord`、`PruneRecord`、`SessionUpdatedRecord`、`SessionHeader`、`RunStartedData`、`RunEndedData`、`PruneData`、`SessionParams`、`SessionModelSettings`、`SessionUpdatedData`。

### 依赖端口（`session/deps.py`）

```python
type EnvironmentFactory = Callable[[Path], Environment]
"""按执行目录构造 Environment。cwd 不存在时抛 FileNotFoundError，不是目录时抛 NotADirectoryError。"""

type RuntimeFactory = Callable[[Environment], Awaitable[AgentRuntime]]
"""返回该执行环境对应的 AgentRuntime（服务装配根按共享运行时返回，SDK 调用方可按需定制）。"""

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


def fixed_runtime(runtime: AgentRuntime) -> RuntimeFactory:
    """总是返回同一个 runtime 的 RuntimeFactory；用于 SDK 嵌入和测试。"""


@dataclass(frozen=True)
class SessionDeps:
    """创建和恢复会话所需的全部依赖；由装配根或 SDK 调用方构造。"""

    store: SessionStore
    environment: EnvironmentFactory
    definitions: DefinitionCatalog
    runtime: RuntimeFactory
    sources: SourceFactory = _no_sources
```

| 字段 | 消费方 |
| --- | --- |
| `store` | `Session.create` / `Session.resume`；[会话操作](session-ops.md)的列表与删除 |
| `environment` | `Session.create` / `Session.resume`；服务按执行边界构造 `LocalEnvironment`（`env`、`roots`） |
| `definitions` | `Session.create` / `Session.resume`；服务用 `ello.agents.AgentCatalog` 加载定义 |
| `runtime` | `Session.create` / `Session.resume`；装配根实现为 `Assembly.runtime_for`，SDK 与测试用 `fixed_runtime` |
| `sources` | `Session.create` / `Session.resume` 传给 `create_agent(sources=)`；Skill catalog 与记忆索引由装配根按定义工具注入 |

内存中构造的 `AgentDefinition`（测试、SDK）经自定义 `DefinitionCatalog` 提供：Session 只按 ref 加载定义，resume 因此能用同一个 ref 重新加载定义。

### SessionStore（`session/store.py`）

```python
type WriterData = RunStartedData | RunEndedData | SessionUpdatedData


class SessionWriter(MessageLog, Protocol):
    """一个已打开会话的追加端；实现 Agent 的 MessageLog。"""

    def write(self, data: WriterData) -> None:
        """按序接收一条运行记录或会话参数更新；失败直接抛出。"""

    async def close(self) -> None:
        """持久化此前接收的全部记录并释放会话；之后不能再写入。"""


class SessionStore(Protocol):
    """会话事实记录与会话列表的存储端口。seq 由实现按接收顺序分配，从 0 开始连续。"""

    async def create(self, header: SessionHeader) -> SessionWriter: ...
    async def open(self, session_id: str) -> tuple[SessionWriter, list[SessionRecord]]: ...
    async def read(self, session_id: str) -> list[SessionRecord]: ...
    async def delete(self, session_id: str) -> None: ...
    async def ids(self) -> list[str]: ...
    async def get_session(self, session_id: str) -> SessionSummary: ...
    async def list_sessions(
        self, *, cwd: str | None = None, agent: str | None = None, cursor: str | None = None, limit: int = 50
    ) -> SessionPage: ...
    def subscribe(self, listener: Callable[[str], None]) -> Callable[[], None]: ...
```

| 方法 | 契约与典型调用方 |
| --- | --- |
| `create(header)` | 写入头记录（seq 0）并持久化，独占该会话；已存在同 ID 会话时抛 `FileExistsError`。调用方：`Session.create` |
| `open(session_id)` | 独占打开已有会话以继续追加，丢弃写入中途留下的残行；抛 `SessionNotFoundError`、`SessionInvalidError`、`SessionLockedError`。调用方：`Session.resume` |
| `read(session_id)` | 只读全部有效记录：不加锁、不截断、不修补，忽略残行；抛 `SessionNotFoundError`、`SessionInvalidError` |
| `delete(session_id)` | 删除会话，调用方须先关闭 writer；被占用抛 `SessionLockedError`，不存在抛 `SessionNotFoundError`。调用方：`Session.create` 回滚、[会话操作](session-ops.md#delete) |
| `ids()` | 返回全部会话 ID（无序）；`JsonlSessionStore` 遍历 `root/*/*/*/session-*.jsonl`，忽略位置与 ID 计算结果不一致的文件，`root` 不存在时为空 |
| `get_session(id)` / `list_sessions(...)` / `subscribe(listener)` | 内核会话摘要查询、分页列表与变化订阅（见[会话列表](#会话列表)） |

### 会话 ID 与运行 ID

```python
def valid_id(value: str) -> bool:
    """会话与运行 ID 都是 32 位小写十六进制。"""

def new_session_id(at: datetime) -> str:
    """32 位小写十六进制的时间有序 ID：前 12 位是 `at` 的 Unix 毫秒，后 20 位随机。"""
```

`valid_id` 与 `new_session_id` 定义在 `session/store.py`：

- 会话 ID 与运行 ID 均要求 32 位小写十六进制（`[0-9a-f]{32}`）；
- 未显式注入 `session_id` 时，`Session.create` 使用与 `SessionHeader.created_at` 同一个时间戳 `at` 生成 `new_session_id(at)`，ID 按时间有序，且 `JsonlSessionStore` 可直接由 ID 前 12 位算出按 UTC 日期分层的文件路径，无需扫描目录；
- Ello 服务（如 `NativeHarness`）在 `Session.create(..., session_id=)` 和 `Session.stream(..., run_id=)` 中注入由控制面 `ello.db` 预先分配的 `session_id` 与 `run_id`，使控制库与内核 JSONL 共享同一对标识。

### Session（`session/session.py`）

```python
class SessionObserver(EventSink, Protocol):
    """同步接收本会话的每条记录与每个 Agent 事件；不得阻塞或抛出异常。"""

    def record(self, record: SessionRecord) -> None:
        """writer 接收一条记录并 flush 之后调用；`record.seq` 已分配。"""

    # emit(event: AgentEvent) 继承自 EventSink


class Session:
    id: str
    header: SessionHeader
    definition: AgentDefinition          # 本次打开加载并补全默认值的定义
    runtime: AgentRuntime
    params: SessionParams                 # 当前模型、model_settings、title

    @classmethod
    async def create(
        cls,
        deps: SessionDeps,
        *,
        cwd: Path,
        agent: str,
        model: str | None = None,
        session_id: str | None = None,
        observer: SessionObserver | None = None,
    ) -> Self: ...

    @classmethod
    async def resume(
        cls,
        deps: SessionDeps,
        session_id: str,
        *,
        agent: str | None = None,
        model: str | None = None,
        observer: SessionObserver | None = None,
    ) -> Self: ...

    @property
    def busy(self) -> bool: ...
    @property
    def environment(self) -> Environment: ...
    @property
    def context_window(self) -> int | None: ...
    async def context_tokens(self) -> int: ...

    def validate_input(self, user_input: UserInput) -> None: ...
    async def stream(self, user_input: UserInput | None, *, run_id: str | None = None) -> AsyncIterator[AgentEvent]: ...
    async def run(self, user_input: UserInput | None) -> AgentResult: ...
    async def steer(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt: ...
    async def follow_up(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt: ...
    async def wait_input(self) -> None: ...
    def withdraw_inputs(self) -> None: ...
    def append(self, message: Message) -> None: ...
    async def cancel(self) -> None: ...
    async def compact(self, instructions: str | None = None) -> ContextCompacted: ...
    async def update(
        self,
        *,
        model: str | None = None,
        model_settings: SessionModelSettings | None = None,
        title: str | None = None,
    ) -> SessionParams: ...
    async def close(self) -> None: ...
```

Session 不公开底层 `Agent` 属性：运行、排队、取消、压缩、切换参数和关闭全部经 Session 控制面进行，防止绕过运行记录。`UserInput = str | Sequence[ContentPart]`，可携带文本与内联图片块。

| 参数 | 含义 | 调用方 |
| --- | --- | --- |
| `create(agent=)` | 定义 ref，经 `deps.definitions.load` 加载并写入头记录，供 resume 重新加载 | 服务、SDK、测试 |
| `create(model=)` | 覆盖定义中的模型引用，写入头记录 | 服务、SDK、测试 |
| `create(session_id=)` | 外部注入会话 ID（须通过 `valid_id` 校验，否则抛 `ValueError`） | 服务（`NativeHarness`）、测试 |
| `create/resume(observer=)` | 同步接收每条记录与每个 Agent 事件的观察者 | 服务（`NativeHarness` 心跳与 Tracing） |
| `resume(agent=)` | 本次进程改用另一个定义 ref，不写入记录 | SDK、测试 |
| `resume(model=)` | 切换会话模型：追加全量 `session.updated`，后续 resume 继续使用 | SDK、测试 |
| `stream(run_id=)` | 外部注入运行 ID（须通过 `valid_id` 校验，否则抛 `ValueError`）；未传时生成 `uuid4().hex` | 服务（`NativeHarness`）、测试 |

## 行为规则

### create

1. 若传入 `session_id` 且未通过 `valid_id` 校验，直接抛 `ValueError`。
2. 依次构造 `environment = deps.environment(cwd)`、`definition = deps.definitions.load(agent)`、`runtime = await deps.runtime(environment)`。任一步失败直接抛出，不写存储。
3. 以 `definition.with_defaults(runtime.defaults)` 补全默认值；`model` 非空时覆盖 `definition.model`。
4. 取 `at = datetime.now(UTC)`，构造 `SessionHeader(id=session_id or new_session_id(at), created_at=at, cwd=str(environment.cwd), agent=agent, model=definition.model)`（`v=3`、`harness="native"`）。
5. 调用 `writer = await deps.store.create(header)`；若传入 `observer`，用 `_ObservedWriter(writer, observer, next_seq=1)` 包装（头记录不通知 observer）。
6. 调用 `create_agent(definition, runtime, environment=environment, log=log, sources=deps.sources(environment, definition), sinks=() if observer is None else (observer,), agent_id=header.id, session_id=header.id)`。失败或被取消时依次 `await writer.close()`、`await deps.store.delete(header.id)`，再传播原异常。

### resume

1. `writer, records = await deps.store.open(session_id)`；若传入 `observer`，用 `_ObservedWriter(writer, observer, next_seq=len(records))` 包装。
2. 取头记录 `header = records[0].data`，由 `session_params(records)` 推导当前可变参数 `params`，由 `interruption_repairs(records, at=datetime.now(UTC))` 计算崩溃修补。
3. 构造 `environment`（使用 `Path(header.cwd)`）、加载 `definition`（`agent or header.agent`）、获取 `runtime`，并以 `model or params.model` 确定本次模型。
4. 收集全部 `MessageRecord` 拼上 `repairs.messages` 作为 `history`，取最后一条 `CompactionRecord` 作为 `checkpoint`，取最后一条 `PruneRecord` 的 `before` 作为 `pruned_before`（没有时为 0），以 `params.model_settings` 构造 `model_settings` 覆盖，调用 `create_agent`。
5. Agent 装配成功后才写入修补与变更：依次写入 `repairs.messages`（`log.append`）、`repairs.runs`（`log.write`）；若 `model` 非空且不同于 `params.model`，更新 `params` 并写 `SessionUpdatedData`；最后 `await log.sync()`。这些写入都会通知 `observer`。
6. 第 2–5 步任一异常或取消都会在 `except BaseException` 中 `await writer.close()` 后传播；Agent 装配失败时不会写入修补记录（仅第 1 步 `open` 已截掉半截残行），执行目录已删除或定义失效的会话仍可通过 `store.read` 读取。

### 中断修补（`session/repairs.py`）

`interruption_repairs(records, at=)` 是无副作用的纯函数，供 `Session.resume` 使用：

- **未配对工具调用**：遍历历史消息，记录所有 `item["type"] == "function_call"` 的 `call_id`，遇到对应 `tool_call_id`（`function_call_output`）即消除；遍历结束后仍留在待配对集合中的调用，按原顺序生成失败的 tool 消息：`Message.tool(call_id, INTERRUPTED_TOOL_CALL, outcome="failed", run_id=call.meta.run_id)`，其中 `INTERRUPTED_TOOL_CALL = "Session interrupted; the tool call may or may not have run."`。工具不会重新执行。
- **未结束运行**：找出所有有 `run.started` 但没有对应 `run.ended` 的 `run_id`，生成 `RunEndedData(run_id=run_id, at=at, status="interrupted")`。

### 会话级控制

- **observer**：传入时 `Session` 将 writer 包成 `_ObservedWriter`。每次 `append`、`append_compaction`、`append_prune`、`write` 先交给内层 writer 落盘 flush，再按接收顺序递增 `seq` 构造对应 `SessionRecord` 同步回调 `observer.record(record)`；异常仅记日志不中断写入。同一个 observer 通过 `sinks=(observer,)` 接收 Agent 事件，记录与事件在同一协程内严格同序。
- **stream**：
  1. 校验 `run_id`（非空时须满足 `valid_id`，否则抛 `ValueError`）；
  2. 检查 `busy`（繁忙抛 `RunBusyError`）；
  3. `user_input` 非 None 时执行 `validate_input`，为 None 时要求 `queue.has_pending()`（否则抛 `ValueError`）；
  4. 以上检查、置 `self._running = True`、写入 `run.started` 到开始驱动 `self._agent.stream` 之间没有 `await`，不会产生"写了 `run.started` 才发现繁忙"的幽灵运行；
  5. 产出首个事件后立即执行一次 `await self._writer.sync()`，使 `run.started` 在模型第一次响应之前即落盘并触发摘要刷新；
  6. `finally` 中重置 `self._running = False`，根据终态事件写入 `run.ended`（`RunCompleted` 带 `usage`；`RunFailed` 带 `error_code`、`error_message`、`aborted_usage`；`RunCancelled` 带 `aborted_usage`；提前关闭迭代器或异常退出无终态事件时记为 `cancelled`），并 `await self._writer.sync()`。
- **run**：通过 `final_result(self.stream(user_input))` 消费同一条事件流并返回 `AgentResult`。
- **steer / follow_up / wait_input / withdraw_inputs**：转发到 Agent 的 `SteerQueue`。`steer` 与 `follow_up` 入队前校验输入（非法输入直接抛出不入队）；`follow_up` 不在空闲时直接写历史，而是在下一次 `stream` 的首次模型请求前批量交付；`withdraw_inputs` 移除队列中全部 `steer` 与 `follow_up`，保留后台任务完成通知。
- **append**：空闲时将一条 `user` 消息写入 `MessageLog` 并追加进历史，不开启运行；繁忙抛 `RunBusyError`，非 user 消息抛 `ValueError`。
- **cancel**：取消当前运行或手动压缩；空闲时为空操作。
- **compact**：空闲时手动压缩上下文；繁忙抛 `RunBusyError`。手动压缩的 `Compactor` 事件经 `sinks` 发出，`run_id` 为空字符串。
- **update**：将非 None 参数合并到当前 `SessionParams` 校验（`title` 违反 `1..80` 字符约束抛 `InvalidParameterError`）；与当前 `params` 相等时直接返回。若模型或 `model_settings` 变化且 resolver 非 `RunModelResolver`，先调用 `resolver.resolve(params.model)`（失败抛 `ModelConfigError`，不写记录、不改 Agent）；随后写入全量 `SessionUpdatedData` 并 `sync`，同步通知 Agent（`select_model` / `update`）并更新 `self.params`。运行中也可调用，从下一次模型请求起生效。
- **context_tokens / context_window**：分别委托给 `Agent.context_tokens()` 与 `Agent.context_window`。
- **close**：幂等。依次执行 `agent.aclose()`（取消后台任务）、`environment.aclose()`（回收后台进程）、`writer.close()`（fsync 并释放文件锁）。前两步失败仅记日志，`writer.close()` 始终在 `finally` 中执行，其异常向上抛出。

### 并发与取消

- **单写者独占**：同一会话同时只能有一个 writer，`JsonlSessionStore` 通过 `fcntl.flock(LOCK_EX | LOCK_NB)` 实现，跨进程与同进程均生效；冲突时抛 `SessionLockedError`（B2009）。`read` 不加锁，可与 writer 并发。
- **create / resume 取消**：在 `Session.create` / `Session.resume` 的任一 `await` 处被取消时，走 `except BaseException` 关闭 writer（`create` 还会删除已建会话）。
- **store 内部取消清理**：`JsonlSessionStore.create` 与 `open` 在工作线程中执行文件 IO，通过 `_finish_in_thread` 与 `_Handoff` 协调取消：
  - 第一次取消时在 `asyncio.shield` 下等待线程完成并关闭句柄（`create` 同时删除文件及空日期目录），再传播取消，调用方随即重试 `open` 可成功；
  - 清理等待期间再次被取消时立即传播，将句柄/文件标记为放弃，由工作线程或 executor 后台清理；清理失败时记诊断日志。

## 记录格式

会话 JSONL 采用**第 3 版格式（`FORMAT_VERSION = 3`）**。每行一条记录：`{"seq": n, "kind": ..., "data": ...}`，由 Pydantic 判别联合 `SessionRecord`（按 `kind` 判别）和 `TypeAdapter` 统一序列化（`exclude_none=True`）与校验。`seq` 从 0 开始连续递增，第 0 行固定为 `session.created`。

| kind | 记录模型 | data 字段 |
| --- | --- | --- |
| `session.created` | `HeaderRecord` | `v`（固定 `3`）、`id`、`created_at`、`cwd`、`agent`（定义 ref）、`model`（模型引用）、`harness`（`"native" \| "claude-code" \| "antigravity"`，默认 `"native"`） |
| `item` | `MessageRecord` | 一条 `Message`：`item`（原始 OpenAI Responses item dict）与 `meta`（`ItemMeta`） |
| `run.started` | `RunStartedRecord` | `run_id`、`at` |
| `run.ended` | `RunEndedRecord` | `run_id`、`at`、`status`（`completed` / `failed` / `cancelled` / `interrupted`）、`usage`（仅 `completed` 为 `UsageTotals`）、`error_code` 与 `error_message`（仅 `failed`）、`aborted_usage`（`cancelled` 或 `failed` 时流式中断前上游已报告的 `ResponseUsage`） |
| `compaction` | `CompactionRecord` | [Checkpoint](compaction.md#checkpoint) 全部字段：`summary`、`first_kept`、`read_files`、`modified_files`、`tokens_before`、`usage` |
| `prune` | `PruneRecord` | `before`（非负整数，历史索引水位） |
| `session.updated` | `SessionUpdatedRecord` | `model`、`model_settings`、`title`（写入时刻全量可变参数快照） |

### `item` 记录与加密推理项往返

`Message` 定义在 `ello_agent/messages.py`：

- `item: dict[str, Any]`：直接存放 OpenAI Responses API 的原始 item（例如 `{"type": "message", "role": "user", "content": [...]}`、`{"type": "function_call", ...}`、`{"type": "function_call_output", ...}`、`{"type": "reasoning", ...}`），包含模型返回的推理摘要与加密推理内容 `encrypted_content`；
- `meta: ItemMeta`：会话侧元数据，不发送给上游，包含 `at`、`run_id`、`input_id`、`response_id`、`model`、`usage`（`ResponseUsage`：`input_tokens`、`output_tokens`、`cached_tokens`、`reasoning_tokens`）、`outcome`（`"success" | "failed" | "retry"`）、`metadata`。

向模型发送请求前，由 `project(messages)` 投影为无状态输入数组：

- 跳过 `role == "system"` 消息（系统提示通过请求级 `instructions` 发送）；
- 对 `type == "reasoning"` 的推理项：仅当同一 `response_id` 存在后继输出项时保留，并只提取 `type`、`id`、`summary`、`encrypted_content` 四个字段随请求往返，舍弃没有后继输出的孤立推理项；
- 对其他 item：剥离服务端字段 `id` 与 `status`，其余原样发送。

### 会话参数模型

```python
class SessionModelSettings(_Model):
    """会话层对请求参数的覆盖；None 表示使用模型配置与定义的值。"""

    reasoning_effort: ReasoningEffort | None = None
    # ReasoningEffort = Literal["none", "minimal", "low", "medium", "high", "xhigh"]


class SessionParams(_Model):
    """会话当前生效的可变参数；与最后一条 session.updated 一致（没有时取头记录的模型）。"""

    model: str = Field(min_length=1)
    model_settings: SessionModelSettings = SessionModelSettings()
    title: str | None = Field(default=None, min_length=1, max_length=80)


class SessionUpdatedData(SessionParams):
    """会话参数更新：写入时刻的全部可变参数（全量快照），之后的 resume 取最后一条。"""
```

- `session_params(records)` 取最后一条 `SessionUpdatedRecord` 的全量快照；若不存在，则取头记录的 `model` 且其余字段为默认值；
- 请求参数合并顺序为：模型配置默认参数 → Agent 定义 `model_settings` → 会话层 `SessionModelSettings`（非 None 时覆盖 `reasoning_effort`）；
- `HeaderRecord` 校验 `v` 与 `harness` 必须显式存在于记录中（`model_fields_set`），且 `v == 3`；不支持的旧版本记录会报 `SessionInvalidError`（B2007）。

### 读取与残行截断规则

`JsonlSessionStore.open` 与 `read` 共用 `_parse(data)`：

1. 若最后一行缺少换行符 `\n`，或 `pydantic_core.from_json` 解析失败，视为崩溃写入中途留下的半截尾行：`open` 在持有排他锁后通过 `file.truncate(valid_bytes)` 截断，`read` 仅忽略不改文件；
2. 其他行 JSON 解码失败，或任意行 JSON 完整但 Pydantic 校验失败（包括未知 `kind`、不支持的 `v`、缺少 `v`/`harness`），抛 `SessionInvalidError`，不截断文件；
3. `record.seq != 行号`，或第 0 行不是 `session.created`、非第 0 行出现 `session.created`，抛 `SessionInvalidError`；
4. 过滤残行后若没有任何有效记录（缺少完整头记录），抛 `SessionNotFoundError`。

### 图片存储

用户输入与工具结果中的图片以 OpenAI Responses 内容块内联存储在 `item` 中：

```json
{"type": "input_image", "image_url": "data:image/png;base64,..."}
```

- `validate_user_input`（`ello_agent/images.py`）仅接受内联 base64 data URL，支持 `image/png`、`image/jpeg`、`image/gif`、`image/webp`，单张原始字节上限为 `MAX_IMAGE_BYTES = 3_932_160`（3.75 MB，base64 后约 5 MB）；
- 会话记录自包含，图片不拆为外部文件；当切换至不接受图片的模型时，请求视图通过 `omit_images` 将历史图片替换为占位文本 `[image omitted: the current model does not accept images]`，原始记录保持不变。

## JsonlSessionStore（本机实现）

```python
class JsonlSessionStore:
    """会话记录保存为 `root` 下按 UTC 日期分层的 JSONL 文件。"""

    def __init__(self, root: Path) -> None: ...
```

- **路径计算**：`<root>/YYYY/MM/DD/session-YYYY-MM-DDThh-mm-ss-<session-id>.jsonl`，时间由 `session_id[:12]` 的 48 位十六进制 Unix 毫秒时间戳按 UTC 计算（以 400 年公历周期处理超大时间戳），`create` / `open` / `read` / `delete` 均直接定位文件，不扫描目录。装配根默认注入 `<ELLO_HOME>/sessions`；
- **ID 边界校验**：`session_id` 须为 32 位小写十六进制；否则 `create` 抛 `ValueError`，`open`/`read`/`delete` 抛 `SessionNotFoundError`，杜绝路径穿越；
- **写入与持久化**：每条记录连同换行编码进入待写缓冲；`sync` 在线程中写入、flush 并执行 `os.fsync` 后通知订阅者；`close` 在线程中完成写入、`fsync` 后关闭文件释放锁并通知订阅者，且与 `sync` 通过 `asyncio.Lock` 串行化；
- **文件锁与创建**：`create` 以 `open("a+b")` 打开后加 `fcntl.flock(LOCK_EX | LOCK_NB)` 并校验 `st_nlink > 0` 与 `(st_dev, st_ino)` 一致性，若文件已有完整记录则抛 `FileExistsError`，否则 `truncate(0)` 后写入头记录并 `fsync`；`open` 以 `open("r+b")` 打开后加排他锁并校验 `st_nlink > 0` 与 `(st_dev, st_ino)` 一致性，再解析并截断半截尾行；`delete` 以 `open("rb")` 加排他锁并校验 inode 一致性，成功后 `unlink` 并自下而上删除变空的日期目录（不删除 `root`）；
- **线程卸载**：目录创建、打开、读取、截断、fsync 与删除均通过 `asyncio.to_thread` 或 `run_in_executor` 在线程中执行。

## 会话列表

控制面（常驻服务 / HTTP API / 渠道）的会话列表与任务状态索引由服务的 SQLite 控制库 `ello.db` 维护（参见[服务与控制面](shell.md)）；内核 `SessionStore` 仍保留独立的摘要查询、分页列表与删除能力，供 SDK 嵌入、独立脚本与测试直接使用。

`SessionStore` 的列表接口由 `session/summary.py` 支撑，`JsonlSessionStore` 与 `MemorySessionStore` 共用 `Fold` 与分页逻辑：

| 方法 | 契约 |
| --- | --- |
| `get_session(id)` | 返回单个会话的 `SessionSummary` |
| `list_sessions(cwd=, agent=, cursor=, limit=50)` | 按 `(updated_at 毫秒, id)` 降序分页；`cwd`、`agent` 精确匹配；记录不合法的会话跳过；`limit` 超出 `1..200` 或游标非法抛 `ValueError` |
| `subscribe(listener)` | 订阅摘要变化，返回取消函数；在 writer `sync`、`close` 与 `delete` 之后以 `session_id` 同步调用（监听器异常仅记日志） |

`SessionSummary(id, cwd, agent, title, run_status, usage, updated_at)` 的折叠来源：

| 字段 | 来源 |
| --- | --- |
| `cwd`、`agent` | 头记录 |
| `title` | 最后一条 `session.updated` 的 `title` |
| `run_status` | 最后一条运行记录：`run.started` 为 `running`，`run.ended` 为其 `status`；无运行记录时为 `None`。若最后状态为 `running` 但本进程未持有该会话 writer，则推导为 `interrupted` |
| `usage` | `MessageRecord` 按 `total_usage` 累加（带 `usage` 的项 `requests += 1`，`role == "tool"` 且 `outcome != "retry"` 时 `tool_calls += 1`）；`CompactionRecord` 加 `checkpoint.usage`；`RunEndedRecord` 带 `aborted_usage` 时加 `aborted_usage` 且 `requests += 1` |
| `updated_at` | 头记录的 `created_at` 与 `run.started`、`run.ended` 的 `at` 中的最晚值 |

游标格式为 `<updated_at 毫秒>:<id>` 的 urlsafe base64。`JsonlSessionStore` 对本进程已打开的会话直接读取 writer 维护的实时 `Fold`，对已关闭会话按 `(st_size, st_mtime_ns)` 做有界 LRU/TTL 进程内缓存，文件变化时重读折叠并在扫描后清理失效条目。

## SDK 嵌入

第三方应用只需导入 `ello_agent` 公共入口即可独立组装会话，不经过装配根，也不读写 `~/.ello`：

```python
import asyncio
import tempfile
from collections.abc import AsyncIterator
from pathlib import Path

from ello_agent import AgentDefinition, AgentRuntime
from ello_agent.environment import LocalEnvironment
from ello_agent.messages import JsonObject
from ello_agent.models import ScriptedCompletion, ScriptInfo, StaticResolver
from ello_agent.session import JsonlSessionStore, Session, SessionDeps, fixed_runtime


class Catalog:
    def load(self, ref: str) -> AgentDefinition:
        return AgentDefinition(name=ref, tools=())


async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
    yield "hello from ello"


async def main(root: Path) -> None:
    work = root / "work"
    work.mkdir(parents=True)
    runtime = AgentRuntime(model_resolver=StaticResolver(ScriptedCompletion(reply).resolved()))
    deps = SessionDeps(
        store=JsonlSessionStore(root / "sessions"),
        environment=LocalEnvironment,
        definitions=Catalog(),
        runtime=fixed_runtime(runtime),
    )
    async with await Session.create(deps, cwd=work, agent="ello") as session:
        result = await session.run("hello")
    records = await deps.store.read(session.id)
    print(result.output, [record.kind for record in records])
    # 输出: hello from ello ['session.created', 'run.started', 'item', 'item', 'run.ended']


asyncio.run(main(Path(tempfile.mkdtemp())))
```

`AgentRuntime.library` 缺省为 `None`，不读取用户级数据。如需使用随包附带的 `rg`（供 `grep`/`glob` 工具调用），可通过 `link_bundled_tools` 构造 `env` 传入 `LocalEnvironment`：

```python
import os
from functools import partial
from pathlib import Path

from ello_agent.environment import LocalEnvironment, link_bundled_tools

bin_dir = link_bundled_tools(Path("/var/lib/myapp/ello-bin"))
env = {**os.environ, "PATH": f"{os.environ['PATH']}{os.pathsep}{bin_dir}"}
deps = SessionDeps(
    store=JsonlSessionStore(root / "sessions"),
    environment=partial(LocalEnvironment, env=env),
    definitions=Catalog(),
    runtime=fixed_runtime(runtime),
)
```

## 文件布局

```text
ello_agent/session/
├── __init__.py        # 公共导出
├── deps.py            # SessionDeps、EnvironmentFactory、RuntimeFactory、SourceFactory、DefinitionCatalog、fixed_runtime
├── store.py           # SessionStore、SessionWriter、valid_id、new_session_id、Listeners
├── jsonl_store.py     # JsonlSessionStore、JsonlWriter：日期分层路径、flock 独占、残行截断、摘要缓存
├── memory_store.py    # MemorySessionStore、MemoryWriter
├── records.py         # v3 记录模型（7 种 kind）、SessionParams、SessionModelSettings、session_params、record_of
├── summary.py         # SessionSummary、SessionPage、Fold、分页与游标编解码
├── repairs.py         # INTERRUPTED_TOOL_CALL、InterruptionRepairs、interruption_repairs
└── session.py         # Session、SessionObserver、_ObservedWriter
```

## 不做

- 不引入文件锁之外的跨进程租约或锁文件：`flock` 随进程退出自动释放，无需崩溃后清理锁文件；
- 内核不持久化 `SteerQueue`（steer / follow_up）与后台任务：跨进程输入持久化由服务 `ello.db` 负责，后台任务随会话关闭取消。
