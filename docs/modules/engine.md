# Engine 与会话服务

状态：已实现，以下三项除外，它们随各自的第一个使用者实现：会话钩子（记忆抽取、Channel、Trace）、待应答请求（`request_user_input`）、快照中的 `tool_mode` 与 `interactive`（Code Mode、非交互会话）。协议映射属于协议层，传输属于传输层，daemon 进程生命周期属于 daemon。

Engine 是 Server 进程内的会话运行时：管理已打开会话的注册表，为每个会话驱动“输入队列 → 运行 → 发布”的闭环。传输层、Channel、定时任务都只调用本文件的领域接口，不接触 Agent 或 Session 的内部。

## 职责与边界

`ello_server/engine/` 拥有：

- 会话注册表：create、open、get、list、close；同一会话只有一个 `ActiveSession`，跨会话不共用锁；
- `ActiveSession`：一个已打开会话的控制器，拥有持久化输入队列的接收、空闲即运行的驱动任务、中断、手动 compaction、参数切换、自动标题、用量汇总、revision、快照和订阅；
- Session 领域事件（Pydantic 模型）和快照模型：协议层直接用作 payload；
- 停止与 drain 的领域语义（进程信号、socket、退出码属于 daemon）。

不负责：

- 会话记录、create/resume、运行记录、resume 修补（[Session](session.md)，`ello_server/session/`）；
- ReAct Loop、SteerQueue 的交付边界、compaction 算法（[Agent 架构](../design/agent.md)）；
- 队列与投影的存储实现（[存储设计](storage.md)）；会话列表的分页与过滤（会话操作，查询投影，不经过 Engine）；
- JSON-RPC 方法、握手、错误映射（协议层）；连接、每连接发送缓冲、慢连接断开（[传输层](transport.md)）；
- 远端入口对定义 ref 与模型 ref 的限制（远端入口与协议层在入口校验）。

依赖方向：

```text
传输层 / Channel / 定时任务 / daemon
  -> engine：Engine、ActiveSession、SessionEvent、SessionSnapshot
       -> session：Session、SessionDeps、会话记录模型
       -> agent：事件、CompactionTrigger、UserInputRequest/UserInputResponse（经 Session）
       -> engine.ports.InputQueue  <- storage 的 SQLite 仓储实现它
protocol -> engine（事件与快照模型作为 payload）
```

`engine/` 不导入 `storage/`、`protocol/`、`transport/`、`config/`、`assembly/`；它消费的持久化能力只有自己定义的 `InputQueue` 端口（ADR-0014：端口由消费方定义）。

### Session 与 ActiveSession 的分工

| 对象 | 包 | 调用方 | 拥有 |
| --- | --- | --- | --- |
| `Session` | `session/` | SDK 嵌入、`ActiveSession`；过渡期的 `ello-server exec` | 会话记录、Agent、运行记录、会话级控制（steer/follow_up/cancel/compact/update）、关闭时收口任务与执行环境 |
| `ActiveSession` | `engine/` | Engine 的入口（传输层、Channel、定时任务） | 持久化输入、驱动任务、revision、订阅、快照、标题、用量 |

SDK 只需要 `Session`：一次输入、一次运行，不需要持久化队列或订阅。daemon 与 claw 通过 `Engine` 使用 `ActiveSession`，它内部持有一个 `Session`。`ello-server exec` 是过渡入口：它会被经 daemon 运行的 Client 端 `ello -p` 取代，届时非交互运行同样经过 Engine；本文件不为 exec 设计新行为，只保证过渡期间二者不冲突（会话锁）。`Session` 的改动见 [Session](session.md#会话级控制)。

### 装配

```python
engine = Engine(assembly.deps, repository, hooks=hooks)   # repository 是 SQLite 仓储，实现 InputQueue；hooks 见“会话钩子”
await engine.start()
...
await engine.drain(timeout=...)  或  await engine.stop()
```

daemon 与 claw server 在各自入口构造 Engine；`Assembly` 不持有 Engine（SDK 嵌入不需要它）。模型解析器、定义目录、配置都经 `SessionDeps` 与 `AgentRuntime` 共享，Engine 不再复制一份。

## Engine：会话注册表

`ello_server.engine` 导出 `Engine`、`ActiveSession`、`Subscription`、`CloseReason`、`InputQueue`、`QueuedInput`、`InputKind`、`SessionHook`、`SUBSCRIPTION_BUFFER`，快照模型 `SessionSnapshot`、`SessionStatus`、`SessionParams`、`SessionUsage`、`ContextUsage`、`PendingRequest`，以及[事件模型](#session-领域事件) `SessionEvent`、`SessionEventBody` 和其中的每个 body 类。

```python
class Engine:
    """一个 Server 进程内的活动会话注册表；同一会话 ID 至多一个 ActiveSession。"""

    def __init__(self, deps: SessionDeps, queue: InputQueue, *, hooks: Sequence[SessionHook] = ()) -> None: ...

    async def start(self) -> None:
        """打开 queue.sessions_with_pending() 中的全部会话并开始处理；单个会话打开失败只记日志。"""

    async def create(self, *, cwd: Path, agent: str, model: str | None = None,
                     tool_mode: ToolMode = "native", interactive: bool = True) -> ActiveSession:
        """Session.create 后注册并返回；参数与异常同 Session.create。

        Raises:
            ServerDrainingError: Engine 正在 drain 或已停止。
        """

    async def open(self, session_id: str) -> ActiveSession:
        """返回已注册的会话；未注册时 Session.resume、载入待交付输入后注册。

        Raises:
            SessionNotFoundError, SessionInvalidError, SessionLockedError: 同 Session.resume。
            ServerDrainingError: Engine 已停止（drain 期间允许打开以便观察）。
        """

    def get(self, session_id: str) -> ActiveSession | None:
        """已注册的会话；不触发打开。"""

    def list(self) -> list[ActiveSession]:
        """全部已注册的会话，按打开顺序。"""

    async def close(self, session_id: str) -> None:
        """关闭并注销一个会话（见[关闭](#关闭)）；未注册时什么也不做。"""

    async def delete(self, session_id: str) -> None:
        """删除会话的记录与投影；已打开的会话先关闭（见[删除](#删除)）。

        Raises:
            RunBusyError: 会话在本进程中有活动运行或手动压缩（B2002）；什么都不删。
            SessionLockedError: 会话被另一个写入者占用（B2009）；会话记录不删。
            SessionNotFoundError: 没有该会话（B2001）。
        """

    async def records(self, session_id: str, *, start: int = 0) -> list[SessionRecord]:
        """会话记录中 seq >= start 的部分；不打开会话、不加锁（deps.store.read）。

        Raises:
            SessionNotFoundError, SessionInvalidError
        """

    async def drain(self, timeout: float | None) -> bool: ...   # 见“停止与 drain”
    async def stop(self) -> None: ...
```

| 方法 | 调用方 |
| --- | --- |
| `start` | daemon、claw server 启动时 |
| `create` | 协议层 `session.create`；Channel 的 `/new`；Multi-Agent 之前没有其他调用方 |
| `open` | 协议层的 `session.subscribe`、`session.input`、`session.update`、`session.compact`、`shell.run`；Channel 入站消息；定时任务触发 |
| `get` | 协议层 `session.interrupt`（未打开时直接返回空列表）；定时任务判断目标会话是否正在运行（上一次仍在运行时跳过） |
| `list` | daemon 的 `server.shutdown` 判断是否有活动运行、`server.info` |
| `close` | `delete`；`drain`、`stop` |
| `delete` | 协议层 `session.delete`（TUI resume picker、App 会话列表；[会话操作](session-ops.md#delete)） |
| `records` | 协议层 `session.read`（transcript 正文）；协议层 `session.export`（[会话操作](session-ops.md#export)） |

### 行为规则

- **注册**：`_sessions: dict[str, ActiveSession]`、`_opening: dict[str, asyncio.Task[ActiveSession]]`。`open` 先查 `_sessions`，再查 `_opening`；都没有时创建打开任务并登记，打开完成后移入 `_sessions`。同一 ID 的并发 `open` 等待同一个任务，只 resume 一次；不同 ID 的打开互不等待。整个注册表没有跨 `await` 持有的锁。
- **打开失败**：打开任务抛出的异常原样交给所有等待方，`_opening` 条目移除，之后的 `open` 重新尝试。被其中一个等待方取消不影响其他等待方：等待方以 `asyncio.shield` 等待打开任务；所有等待方都取消时打开仍会完成并注册，会话保持空闲。
- **create** 不经过 `_opening`：新 ID 不会冲突。
- **跨进程互斥**：会话被另一个写入者（过渡期的 exec）占用时 `Session.resume` 抛 `SessionLockedError`（B2009），Engine 原样抛出。
- **跨会话并发**：每个 `ActiveSession` 有自己的驱动任务和状态；Engine 只在注册和注销时修改两个 dict，均为同步操作。一个会话的模型请求、工具执行、sync 都不阻塞其他会话。
- **记录读取** `records` 直接读 `SessionStore`，不经过 `ActiveSession`：已打开会话的 `append` 在返回前对 `read` 可见（[Session](session.md#会话级控制) 的可见性约束），因此与快照的 `seq` 组合使用时不丢记录。
- 注册表不做空闲淘汰：会话只在 `close`、`drain`、`stop` 时注销（见“不做”）。

## 输入队列与中断

### 接口

```python
type InputKind = Literal["steer", "follow_up"]


class QueuedInput(BaseModel):
    """一条已接收、尚未交付给模型的输入。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1, max_length=128)   # 幂等 ID
    kind: InputKind
    content: UserInput                               # str | Sequence[UserContent]，可含图片（agent.md §5.4）


class InputQueue(Protocol):
    """持久化输入队列端口；SQLite 的 StateRepository 实现它。"""

    async def enqueue(self, session_id: str, item: QueuedInput) -> bool:
        """持久化一条输入并分配会话内顺序；返回 False 表示该 id 已接收过（含已交付），不重复入队。

        Raises:
            ValueError: 同一 id 已用于 kind 或 content 不同的输入。
        """

    async def pending(self, session_id: str) -> list[QueuedInput]:
        """尚未交付的输入，按接收顺序。"""

    async def sessions_with_pending(self) -> list[str]:
        """有未交付输入的会话 ID。"""

    async def withdraw(self, session_id: str) -> list[QueuedInput]:
        """删除该会话全部未交付的输入并按接收顺序返回；已交付的行不变。"""


class ActiveSession:
    async def submit(self, content: UserInput, *, kind: InputKind = "steer", input_id: str | None = None) -> QueuedInput:
        """接收一条输入：先校验，再持久化，再交给 Agent 队列；返回即表示 accepted，不等待交付或运行。

        Raises:
            InvalidInputError: 输入格式非法（A0004，agent.md §5.4）；不持久化。
            ImageInputUnsupportedError: 含图片而当前模型不接受图片（B2010）；不持久化。
            InvalidParameterError: 同一 input_id 已用于不同的输入（A0004）。
            ServerDrainingError: Engine 已停止，或会话已关闭（见“停止与 drain”）。
        """

    async def interrupt(self, run_id: str | None = None) -> list[QueuedInput]:
        """撤回全部未交付的用户输入并取消当前在做的事；返回撤回的输入（按接收顺序）。

        run_id 给出且不是当前运行时什么也不做，返回空列表；为 None 时同样取消手动压缩与 shell 命令。
        空闲时只撤回（drain 期间留下的输入），不取消任何东西。
        """

    def snapshot(self) -> SessionSnapshot:
        """当前 revision 上的快照，不登记订阅；协议层 server.info 与 server.shutdown 使用。"""
```

| 对象 | 调用方 |
| --- | --- |
| `submit(kind="steer")` | 协议层 `session.input`（TUI、App 运行中回车的默认行为）；Channel 入站消息 |
| `submit(kind="follow_up")` | 协议层 `session.input`（TUI、App 显式“排在本轮之后”）；定时任务到期投递（`input_id = schedule_input_id(...)`，补跑因此天然去重；用 follow_up 是为了不改变正在进行的用户任务，见[定时任务](schedule.md)） |
| `interrupt` | 协议层 `session.interrupt`（TUI Ctrl+C/Esc、App 中断、`ello -p` 的 SIGINT；返回值放回发起方的输入框） |
| `snapshot` | 协议层 `server.info`、`server.shutdown(reject)` |
| `InputQueue` | ActiveSession；SQLite 仓储实现；`sessions_with_pending` 只由 `Engine.start` 调用；`withdraw` 只由 `interrupt` 调用 |
| `QueuedInput` | 快照与 `queue.changed` 事件（Client 的队列展示） |

`input_id` 缺省时生成 `uuid4().hex`；协议层要求 Client 总是提供（重发请求时去重）。不记录输入来源：目前没有消费方（见“不做”）。

### 交付语义

队列有两层：`InputQueue` 负责持久化和幂等，Agent 的 `SteerQueue` 负责在模型边界交付（agent.md §7）。一条输入的生命周期：

```text
submit
  -> session.validate_input(content)：失败直接抛出，不持久化（agent.md §5.4）
  -> [会话输入锁] InputQueue.enqueue（持久化，幂等）
       -> 新输入：session.steer / session.follow_up 放进 SteerQueue，加入 pending 列表，发布 queue.changed
       -> 重复 id：不入 SteerQueue，返回原输入
  -> 返回 accepted
驱动任务（每会话一个）：
  await session.wait_input()        # SteerQueue 非空
  [会话运行锁] async for _ in session.stream(): ...   # user_input=None：从队列开始一轮运行
ReActLoop（agent.md §7）：
  运行的第一次模型请求前：取出队列中全部待交付项（steer、follow_up、任务完成通知），合成一条 ModelRequest
  之后每次模型请求前：取出 steer 与任务完成通知，合成一条 ModelRequest
  每条交付请求的 metadata 为 {"input_ids": [按顺序的 id]}
observer 收到 message(ModelRequest) 记录（见“发布入口”） -> 按 metadata 从 pending 列表移除，发布 queue.changed
投影在该记录 sync 之后把对应队列行标为已交付（delivered_seq = 该记录的 seq）
```

- **批量**：同一批输入进入同一条 `ModelRequest`，每条输入一个 `UserPromptPart`，保持入队顺序（ello-dev ADR-0015）。`ModelRequest.metadata` 是 Pydantic AI 的原生字段，不发送给模型，随记录持久化；交付标记因此以会话记录为事实源。
- **空闲即运行**：steer、follow_up、后台任务完成通知三者进入同一个 `SteerQueue`；驱动任务只看“队列非空且空闲”。运行结束后队列仍非空（运行结束前一刻到达的 steer、follow_up、任务完成通知），立即开始下一轮。定时任务、Channel、后台任务完成因此共用这一条入口。
- **运行中的 steer**：在当前 blocking 工具全部结束后、下一次模型请求前交付；模型给出最终回答时若有 steer，Loop 继续请求模型（ADR-0011，行为不变）。
- **运行中的 follow_up**：留在队列，当前运行结束后作为下一轮的第一批。
- **顺序**：会话输入锁（`asyncio.Lock`，每会话一个）覆盖“持久化 + 放进 SteerQueue”，并发的两次 submit 在 InputQueue 与 SteerQueue 中顺序一致。
- **幂等**：以 `InputQueue` 为准，跨进程重启有效；同 id 同内容返回原输入且不再交付，同 id 不同内容抛 `InvalidParameterError`（A0004）。`SteerQueue` 自身的幂等检查不变。

### 中断

中断表达“停下”：未交付的用户输入不自动开始新一轮，而是撤回给发起中断的 Client 放回输入框（Claude Code、Codex 相同；TUI §2）。`interrupt(run_id)` 的步骤，前两步在会话输入锁内、没有 `await` 交错：

1. `run_id` 给出且不等于 `status.run_id`：返回 `[]`。
2. `withdrawn = await queue.withdraw(session_id)`；`session.withdraw_inputs()` 从 `SteerQueue` 移除全部 steer 与 follow_up（任务完成通知与 `shell_output` 保留，理由见“shell 命令”）；pending 列表清空，发布 `queue.changed([])`。
3. 有活动运行或手动压缩时 `session.cancel()`；`run_id` 为 None 时同时取消 `_shells` 中正在执行的 shell 命令：运行以 `RunCancelled` 结束，未完成的工具调用以 `RUN_CANCELLED` 配对，`run.ended(status="cancelled")` 写入记录（ADR-0011）；手动压缩的调用方得到 `RunCancelledError`（`CompactionFailed` 不发布）。
4. 置 `_hold = True`：驱动任务在运行结束后不因 `SteerQueue` 中残留的任务完成通知开始新一轮；下一次 `submit` 接收新输入时清除 `_hold`，残留的通知随那一轮的首批交付。
5. 返回 `withdrawn`。不等待终态。

撤回先于取消，因此运行结束的那一刻队列中已没有用户输入。撤回的输入从 `InputQueue` 删除：daemon 重启后不会再交付，同一 `input_id` 之后可以重新提交。已执行的副作用不重放。中断不影响其他会话，也不向进程发送信号。

`drain` 超时、`stop` 与 `close` 不调用 `interrupt`，而是调用私有的 `_cancel()`（只做第 3 步）：drain 期间接受的输入必须留在 `InputQueue` 中，重启后交付。

### 手动压缩

```python
class ActiveSession:
    async def compact(self, instructions: str | None = None) -> None:
        """空闲时手动压缩上下文；与驱动任务互斥。

        Raises:
            RunBusyError: 有活动运行（B2002）。
            CompactionError / ContextOverflowError / 模型错误: 压缩失败，同 Agent.compact。
            RunCancelledError: 被 interrupt 取消。
            ServerDrainingError: Engine 正在 drain 或已停止。
        """
```

调用方：协议层 `session.compact`（TUI `/compact`）。持有会话运行锁执行 `session.compact(instructions)`：驱动任务在锁释放后才开始下一轮，期间到达的输入照常入队。前后发布 `status.changed(compacting)` 与 `status.changed(idle)`；Compactor 的三个事件经 observer 以 `run_id = None` 发布。

### shell 命令

```python
SHELL_OUTPUT_BYTES = 30_000


class ShellResult(_Model):                # engine/models.py
    id: str                               # "shell:<uuid4 hex>"
    exit_code: int
    text: str                             # 交给模型的全文
    delivery: Literal["history", "queued"]


class ActiveSession:
    async def run_shell(self, command: str, *, timeout: float) -> ShellResult:
        """立即在会话的执行环境中运行一条用户命令，按会话状态交付输出。

        Raises:
            ToolTimeoutError: 超时（B2102）；进程组已终止，不交付。
            RunCancelledError: 被 interrupt(run_id=None) 取消（B2003）；不交付。
            ServerDrainingError: Engine 正在 drain 或已停止。
        """
```

调用方：协议层 `shell.run`（TUI `!shell`）。步骤：

1. drain 或已停止时抛 `ServerDrainingError`。`id = f"shell:{uuid4().hex}"`，把当前 task 登记进 `_shells`（`interrupt(run_id=None)` 取消它们），结束时移除。
2. 不取运行锁：`result = await session.environment.commands.run(command, envs={"PAGER": "cat", "GIT_PAGER": "cat"}, timeout=timeout, max_output_bytes=SHELL_OUTPUT_BYTES)`；`TimeoutError` 转为 `ToolTimeoutError`，取消转为 `RunCancelledError`。多条命令可以并发。
3. `text` 为：

```text
The user ran a shell command in the working directory (you did not run it):
$ <command>
<stdout>
[stderr]
<stderr>
[exit code: N]
```

   `[stderr]` 段只在 stderr 非空时出现，`[exit code: N]` 总是出现。`meta = {"command": command, "exit_code": result.exit_code}`。
4. 交付，在会话输入锁内判断：
   - 有活动运行：`session.shell_output(text, item_id=id, **meta)`，返回 `delivery="queued"`。Agent 在下一个交付边界把它合进 steer 的那一条 `ModelRequest`，或在运行收尾时追加（[Agent 架构 §7](../design/agent.md#7-steerqueue-消息队列)）；收尾追加与清除 `busy` 之间没有 `await`，因此判断时看到“运行中”的输出不会被漏掉。
   - 运行锁空闲：在同一同步段内取得运行锁，`session.append(ModelRequest(parts=[UserPromptPart(text)], metadata={"input_ids": [id], "shell": {id: meta}}))`，释放锁，返回 `delivery="history"`。不开始运行，模型在下一轮看到它（与 Claude Code 的 `!` 相同）；这条请求只含 `UserPromptPart`，可以作为 fork/rewind 的边界。
   - 否则（手动压缩中，或驱动任务已取得运行锁但运行尚未登记）：释放输入锁，等待下一次状态变化（`status` 改变或运行锁释放）后回到第 4 步。
5. 记录经 observer 以 `record` 事件发布。

**为什么不随中断撤回**：中断撤回的是还没交给模型、用户可以编辑后重发的草稿输入。shell 命令已经执行，输出描述的是工作区里已发生的变化；撤回会让模型不知道这些副作用，用户也无法“重发”它（重跑会重复副作用）。因此 `shell_output` 与后台任务完成通知一样留在队列中，在被取消的运行收尾时进入历史。

**与工具调用的配对**：`shell_output` 只在请求边界交付：当前 `ModelResponse` 触发的 blocking 工具调用全部结束、`ToolRound` 的配对结果已追加之后，与 steer、任务完成通知合成同一条 `ModelRequest`。Code Mode 的嵌套调用发生在 `run_code` 内部，同样不受影响。

### 待应答请求

需要用户应答的工具（目前只有 [request_user_input](../tools/request_user_input.md)）在运行中挂起一个请求。挂起与解决的事实由 Agent 的 `UserInputBroker` 掌握，经 `UserInputRequested`、`UserInputResolved` 事件到达 ActiveSession；ActiveSession 只从这两个事件派生快照的 `requests` 并发布会话事件，回答经 `Session` 交回 Agent。

```python
# engine/models.py
class PendingRequest(_Model):
    """一个等待用户回答的请求。"""

    id: str                               # = 发起它的 ToolCallPart.tool_call_id（Code Mode 中为嵌套调用的 ID）
    run_id: str
    created_at: AwareDatetime             # ActiveSession 收到 UserInputRequested 的时刻
    params: UserInputRequest              # 第二种请求出现时改为以 type 判别的联合


class ActiveSession:
    def respond(self, request_id: str, response: UserInputResponse) -> None:
        """回答一个挂起的请求；返回时 request.resolved 已发布。

        Raises:
            RequestNotPendingError: 没有该挂起请求（B2013）。
            InvalidParameterError: 回答与问题不对齐（A0004）；请求仍挂起。
        """
```

| 对象 | 调用方 |
| --- | --- |
| `respond` | 协议层 `session.respond`（TUI、App 的问题面板）；Channel 的按钮与文字回答（[Channel](channel.md#request_user_input-的投递与回收)） |
| `PendingRequest` | 快照 `requests` 与 `request.opened` 事件的元素 |
| `PendingRequest.created_at` | TUI 状态行的等待计时、App 面板的“等待了多久”：重连后从快照恢复，计时与断开前一致 |

行为规则：

- **派生**：observer 的 `emit` 收到 `UserInputRequested` 时以 `PendingRequest(id=event.request_id, run_id=event.run_id, created_at=datetime.now(UTC), params=event.request)` 加入 `_requests: dict[str, PendingRequest]`（保持插入顺序），发布 `request.opened`；收到 `UserInputResolved` 时移除并发布 `request.resolved(request_id, outcome)`。两者都在同一个同步回调中完成，快照与事件因此在同一个 revision 上一致（与 `partial` 相同）。
- **respond** 是同步方法：`self._session.respond(request_id, response)`（`Session.respond` → `Agent.respond` → `UserInputBroker.respond`）。不在 ActiveSession 中先查 `_requests`：broker 是唯一的裁决方，它在校验通过后同步发出 `UserInputResolved`，ActiveSession 随即移除请求并发布 `request.resolved`，`respond` 返回之前这一切已经完成。同步的理由：第一个有效回答生效依赖“检查、校验、解决”之间没有 `await`。
- **不检查会话状态**：会话已关闭或已停止时没有挂起请求，broker 自然抛 `RequestNotPendingError`；不需要 `closed` 分支。
- **不变量**：运行结束时 `_requests` 为空：取消经 `Task.cancel()` 到达 broker 的等待，broker 在取消路径上发出 `UserInputResolved(cancelled)`，先于 `run.ended` 记录。
- **中断**：`interrupt` 的第 3 步取消运行，请求随之以 `cancelled` 解决（[request_user_input 的取消](../tools/request_user_input.md#取消)），不需要额外步骤；`_cancel()`（drain 超时、`stop`、`close`）同样。
- **钩子**：`UserInputRequested`、`UserInputResolved` 与其他 Agent 事件一样，ActiveSession 处理完之后原样转发给会话钩子的观察者；Channel 据此投递与关闭问题卡片。
- **重新打开**：挂起状态不持久化；崩溃前挂起的请求随运行被 resume 修补为 `interrupted`，新的 ActiveSession 的 `requests` 为空。

### 打开时恢复

`Engine.open` 在 `Session.resume` 之后、注册之前：

1. `pending = await queue.pending(session_id)`：崩溃前已写入会话记录、投影尚未标记的交付，已在 resume 的全量折叠中标记，不会出现在这里（见“StateRepository 的需求”第 5 条）；
2. 按顺序 `session.steer` / `session.follow_up` 放进 SteerQueue，作为 pending 列表；
3. 注册后驱动任务开始工作：有待交付输入时立即开始一轮。

崩溃前正在运行的那一轮已被 resume 修补为 `interrupted`，它的输入已在记录中，不会重复交付；崩溃前已接收但未交付的输入在重新打开后交付（architecture §11 场景 5）。

## 快照、revision 与订阅

### 发布入口

ActiveSession 只从一个入口发布：`Session` 的 `SessionObserver`（见 [Session](session.md#会话级控制)）。两个回调都是同步的，在产生它们的那个 task 内被调用：

| 回调 | 何时调用 | 产生方 |
| --- | --- | --- |
| `record(record: SessionRecord)` | writer 接收一条记录并 flush 之后（`seq` 已分配） | `Session`（运行记录、`session.updated`）、Agent 经 `MessageLog`（`message`、`compaction`、`prune`） |
| `emit(event: AgentEvent)` | `RunState.emit` / 手动压缩发出事件时（`SessionObserver` 继承 `EventSink`） | Agent（经 `create_agent(sinks=)`） |

ActiveSession 处理完每次回调之后，把同一个参数按顺序转发给[会话钩子](#会话钩子)返回的观察者。

记录和事件因此在同一个 producer task 内按发生顺序进入 ActiveSession：模型流式增量先于该响应的 `message` 记录，`ToolCalled` 先于工具结果的 `message` 记录。驱动任务消费 `session.stream()` 只为等待终态，不从它发布，避免 `asyncio.Queue` 造成的记录与事件错位。

记录在 flush 之后、不等 `sync` 即发布：transcript 需要实时出现，进程崩溃时已 flush 的行仍在文件中；断电丢失的尾部记录与 Client 已显示的临时输出属于同一类可丢失内容（ello-dev ADR-0010），重连后以快照为准。投影（SQLite）仍在 `sync` 之后提交，只影响未打开会话的列表与摘要。

### Revision

- 每个 ActiveSession 有一个 `revision: int`，打开时为 0；每发布一个 `SessionEvent` 加 1，事件携带发布后的值。
- revision 不持久化，只在一个 ActiveSession 实例内单调。会话关闭时所有订阅以 `session_closed` 结束（见下），重新打开后 revision 从 0 开始，Client 必须重新订阅，因此不会把两个实例的 revision 混用。
- revision 的用途是让 Client 把快照与事件排序：收到快照后，丢弃 `revision <= snapshot.revision` 的事件（同一连接上旧订阅残留的通知）。
- 不支持 `last_revision` 续传：Server 不保留事件回放缓冲；重连一律取新快照（ello-dev ADR-0010，architecture §8.2）。正文按 `seq` 从会话记录补齐。

### 快照

```python
class SessionStatus(_Model):
    """会话当前在做什么。"""

    state: Literal["idle", "running", "compacting"]
    run_id: str | None = None          # state == "running" 时为当前运行


class SessionSnapshot(_Model):
    """一个已打开会话在某个 revision 上的完整可见状态；正文不在快照中。"""

    session_id: str
    revision: int = Field(ge=0)
    seq: int = Field(ge=0)              # 已发布的最后一条记录的 seq
    cwd: str
    agent: str                          # 定义 ref（头记录）
    tool_mode: ToolMode                 # 工具模式（头记录），见 Code Mode
    interactive: bool                   # 是否暴露需要用户应答的工具（头记录）
    params: SessionParams               # 见“会话参数与切换”
    status: SessionStatus
    partial: ModelResponse | None       # 正在流式生成、尚未成为记录的响应
    queue: list[QueuedInput]            # 待交付输入，按接收顺序
    requests: list[PendingRequest]      # 挂起中的待应答请求，按创建顺序（见“待应答请求”）
    usage: SessionUsage                 # 见“用量”
```

`_Model` 是 `engine/models.py` 的基类：`frozen=True, extra="forbid", ser_json_bytes="base64", val_json_bytes="base64"`，与 `session/records.py` 的 `_Model` 相同配置，图片字节在快照和事件中以 base64 往返。`ModelResponse`、`QueuedInput.content` 直接是 Pydantic AI 原生类型。

| 字段 | 消费方 |
| --- | --- |
| `session_id`、`cwd`、`agent` | TUI 与 App 的会话头部；协议层 `session.subscribe` 响应 |
| `tool_mode` | `ello -p` 的 `stream-json` 版本头；TUI 会话头部（[Code Mode](code-mode.md#工具模式)） |
| `interactive` | `ello -p` 的 `stream-json` 版本头；TUI 会话头部提示“非交互会话”（[协议的交互会话](../protocol/README.md#交互会话)） |
| `revision` | Client 丢弃快照之前的残留事件 |
| `seq` | Client 以 `Engine.records(id, start=0)` 取 `seq <= snapshot.seq` 的正文；之后的记录经事件到达 |
| `params` | footer 的模型与 effort、标题栏 |
| `status` | 运行指示器；daemon 的 `server.shutdown` 判断是否有活动运行 |
| `partial` | 运行中重连时恢复正在生成的文本、thinking 和工具参数 |
| `queue` | 待发送输入的列表（TUI 输入框上方、App 队列面板） |
| `requests` | 重连后重新打开 TUI 与 App 的问题面板；`ello -p --resume` 不读取它，只看之后的 `request.opened` |
| `usage` | footer 的 token、cache 与上下文占比 |

`partial` 由 ActiveSession 在发布 `model.stream` 时就地维护：`PartStartEvent` 设置 `parts[index]`，`PartDeltaEvent` 以 Pydantic AI 的 `delta.apply(part)` 更新；`model.retrying`、该响应的 `message` 记录、运行结束时清空。Client 在 `partial` 之上继续应用之后的增量，与从头收到增量的 Client 得到相同结果。

### 订阅

```python
class ActiveSession:
    def subscribe(self) -> tuple[SessionSnapshot, Subscription]:
        """在同一个 revision 上取快照并登记订阅：快照之后发布的每个事件都进入该订阅。"""


type CloseReason = Literal["unsubscribed", "overflow", "session_closed"]


class Subscription:
    """一个观察者的有界事件缓冲；以 `async for` 消费，关闭后迭代结束。"""

    closed: CloseReason | None

    def __aiter__(self) -> AsyncIterator[SessionEvent]: ...
    def close(self) -> None:
        """取消订阅；幂等。"""
```

| 对象 | 调用方 |
| --- | --- |
| `subscribe` | 协议层 `session.subscribe`（每个连接每个会话一个）。Channel 不订阅，它经会话钩子观察已绑定的会话（[Channel](channel.md#engine会话钩子)） |
| `Subscription` | 协议层的订阅转发 task 把它作为该会话的发送源：逐个取出事件，编码为通知写入连接（[协议的通知](../protocol/README.md#通知)） |
| `closed` | 协议层在迭代结束后据此决定：`overflow` 时通知 Client 重新订阅，`session_closed` 时通知会话已关闭 |

行为规则：

- **同一 revision**：`subscribe` 是同步方法，构造快照和把订阅加入 `_subscribers` 之间没有 `await`；发布也是同步的（observer 回调内完成状态更新和分发）。单线程事件循环因此保证快照之后的每个事件恰好进入该订阅一次，不丢也不重复（architecture §8.2）。
- **多个观察者**：每个订阅有自己的缓冲；发布对每个订阅只做 `append`，从不 `await`，一个慢观察者不阻塞 producer、其他观察者或其他会话（ello-dev ADR-0013）。
- **delta 合并**：缓冲尾部是一个尚未被取走的 `model.stream`，且新事件与它同 `run_id`、同 `index`、都是 `PartDeltaEvent` 且 delta 类型相同时，把两者合并为一个事件（`TextPartDelta` 拼接 `content_delta`；`ThinkingPartDelta` 在两者 `signature_delta` 都为 None 时拼接 `content_delta`；`ToolCallPartDelta` 在 `args_delta` 都是字符串且 `tool_call_id` 相同时拼接 `args_delta`），revision 取新事件的值。其他事件从不合并、从不重排。合并只发生在消费者落后时：跟得上的消费者看到每个原始增量。
- **有界**：缓冲最多 `SUBSCRIPTION_BUFFER = 1024` 个（合并后的）事件。超过时丢弃缓冲、`closed = "overflow"`、迭代结束；Client 重新订阅取新快照（architecture §7 慢 Client）。
- **补正文**：快照不含 transcript。Client 用 `Engine.records(id)` 读取 `seq <= snapshot.seq` 的记录，之后的记录经 `record` 事件到达；两者按 `seq` 去重。记录在发布前已 flush，`records` 读取时一定包含快照的 `seq`。
- **会话关闭**：所有订阅 `closed = "session_closed"`，缓冲中已有的事件仍可取完，然后迭代结束。
- 订阅不改变会话状态：没有订阅的会话照常运行（ello-dev ADR-0010：Client 断开不影响运行）。

## 会话参数与切换

### 模型

会话参数的事实源是会话记录：头记录给出定义 ref 与初始模型，每条 `session.updated` 是**全部可变参数的完整快照**，最后一条生效（[Session](session.md#会话参数)）。

```python
# session/records.py
class SessionModelSettings(_Model):
    """会话层对请求设置的覆盖；字段名与 Pydantic AI ModelSettings 的键相同。"""

    thinking: ThinkingLevel | None = None    # pydantic_ai.settings.ThinkingLevel：bool | "minimal" … "xhigh"


class SessionParams(_Model):
    """会话当前生效的可变参数；与最后一条 session.updated 一致（没有时取头记录）。"""

    model: str = Field(min_length=1)
    model_settings: SessionModelSettings = SessionModelSettings()
    title: str | None = Field(default=None, min_length=1, max_length=80)


class SessionUpdatedData(SessionParams):
    """会话参数更新：写入时刻的全部可变参数。"""

    at: datetime
```

`SessionParams` 定义在 `session/records.py`（`Session.params` 返回它），`ello_server.engine` 重新导出，快照直接使用。

- `SessionModelSettings` 是 `ModelSettings` 的一个子集，而不是 `ModelSettings` 本身：`ModelSettings.timeout` 含 `httpx.Timeout`，不能作为 Pydantic 字段；会话层只需要覆盖 `thinking`。合并时 `{**resolved.settings, **definition.model_settings, **session.model_settings.model_dump(exclude_none=True)}` 即得到 `ModelSettings`，不做字段映射。新增可覆盖的键需要真实调用方（例如 TUI 的温度控件）。
- “effort” 就是 `thinking`：档案的 `reasoning_effort` 由 `ModelProfile.settings()` 映射为 `thinking`（`max` 映射为 `xhigh`），会话层直接以 Pydantic AI 的 `ThinkingLevel` 覆盖它，不再定义第二套 effort 枚举。`None` 表示使用档案与定义的值。
- 全量快照：每条记录写全部字段，resume 只取最后一条，不做逐字段合并；旧记录缺 `model_settings`、`title` 时取默认值，是兼容扩展（格式版本仍为 1）。

| 字段 | 写入方 | 读取方 |
| --- | --- | --- |
| `model` | `ActiveSession.update(model=)`；`Session.resume(model=)`（过渡期的 exec `--resume --model`） | `Session.resume`；`SessionParams`；投影 |
| `model_settings.thinking` | `ActiveSession.update(model_settings=)`（TUI/App 的 effort 切换） | `Session.resume` 合并进请求设置；footer |
| `title` | 自动标题；会话重命名经 `ActiveSession.update(title=)` | 快照与列表标题；投影 `sessions.title` |

“定义快照”指会话打开时按头记录的 ref 加载一次 `AgentDefinition`，该 ActiveSession 存续期间不再重读；定义文件之后的修改只在会话重新打开时生效。会话内不切换定义（见“不做”）。

### 切换

```python
class ActiveSession:
    async def update(
        self,
        *,
        model: str | None = None,
        model_settings: SessionModelSettings | None = None,
        title: str | None = None,
    ) -> SessionParams:
        """修改会话参数：None 表示该项不变；`model_settings` 整体替换（传 SessionModelSettings() 即恢复默认）。

        Raises:
            ModelConfigError: model 无法解析（A0004）；不写记录、不改变 Agent。
            InvalidParameterError: title 为空或超过 80 个字符（A0004）。
            ServerDrainingError: Engine 已停止，或会话已关闭。
        """
```

| 参数 | 调用方 |
| --- | --- |
| `model` | 协议层 `session.update`（TUI `/model`、App 模型选择器） |
| `model_settings` | 协议层 `session.update`（TUI `/effort`、App effort 选择器） |
| `title` | 自动标题；会话重命名（协议层 `session.update`） |

步骤（不经过会话输入锁与运行锁，运行中也可以调用）：

1. 与当前 `SessionParams` 逐项比较，没有变化时直接返回，不写记录。
2. `params = await session.update(model=, model_settings=, title=)`（[Session](session.md#会话级控制)）：先 `runtime.model_resolver.resolve(model)`，失败即抛出且什么都不改；再写 `session.updated`（全量快照）并 `sync`；最后由 Agent 同步地替换下一次请求使用的模型、合并后的 `ModelSettings`、上下文窗口和压缩阈值。写入失败时 Agent 不变。
3. 记录经 observer 以 `record` 事件发布；模型或设置变化时 ActiveSession 重新计算 `context` 并发布 `usage.changed`。

**生效时机**：从**下一次模型请求**开始，包括运行中切换（ello-dev ADR-0020）。正在进行的请求及其重试继续使用发起时的模型；ReActLoop 在每次 `_send` 开始时读取当前模型与设置。不需要等待运行结束，也不打断运行。

**prompt cache**：Anthropic 的缓存键包含模型和 `thinking`；切换模型或 effort 后的第一次请求必然整段未命中，按原价计算输入。这是用户主动选择的代价，Server 不阻止、不提示确认；`usage.changed` 中的 `cache_read_tokens` 会如实反映。effort 不变时只切 title 不影响缓存（title 不进入请求）。

**compaction 所用的模型**：摘要请求使用**上一次主请求实际使用的模型与设置**，而不是切换后的模型（ADR-0021 的“与上一次主请求保持同一前缀”）。ReActLoop 在每次成功的可见请求后记下 `(model, settings)`；Compactor 的摘要请求用它，还没有任何请求时（刚打开或刚 resume）用当前模型。效果：

- 切到窗口更小的模型后，下一次请求前的 `maybe_compact` 以**新模型的阈值**判断、以**旧模型**生成摘要：整段历史命中旧模型的缓存，并且一定装得下（旧模型刚处理过它）；
- 压缩后的第一次请求才发给新模型。
- 刚 resume 就切到更小窗口、且历史超过新窗口时，摘要请求用新模型可能超限；此时按现有规则走被动压缩与丢弃重试（[Compaction](compaction.md)），仍失败则运行以 `ContextOverflowError`（B2006）结束，用户可以切回原模型。

**图片**：切到 `image_input = false` 的模型不拒绝；历史与已排队输入中的图片在视图中降级为占位文本（agent.md §5.4），之后的新图片输入以 B2010 拒绝。

## 自动标题

参考 claude-code `utils/sessionTitle.ts`（轻量模型、只看首条用户文本、截断 1000 字符、3–7 个词）与原版 `thread/title.ts`（规范化、80 字符上限、失败不影响会话）。

**触发**：observer 收到第一条含 `UserPromptPart` 的 `message` 记录，且 `params.title is None`、本 ActiveSession 尚未启动过标题任务时，启动一个后台 task（`_title_task`）。重新打开一个仍无标题的会话时，打开过程中从已有记录找到第一条用户输入，同样启动。标题任务与第一轮运行并行，不等运行结束：列表与标题栏在模型开始回答时就能显示。

**生成**：

```python
TITLE_PROMPT = (
    "Generate a concise, sentence-case title (3-7 words) for this coding session, "
    "in the same language as the user's message. Reply with the title only."
)
```

1. `text` = 该 `ModelRequest` 中全部 `UserPromptPart` 的文本部分（`str` 与 `TextContent`）以换行拼接，去掉首尾空白，截取前 1000 个字符；图片不发送。`text` 为空（纯图片输入）时不生成，标题保持 None，下一次打开会话时重试。
2. `resolved = session.runtime.model_resolver.resolve("auxiliary")`。
3. `pydantic_ai.direct.model_request(resolved.model, [ModelRequest(parts=[SystemPromptPart(TITLE_PROMPT), UserPromptPart(text)])], model_settings={**resolved.settings, "max_tokens": 64, "thinking": False})`，外层 `asyncio.timeout(30)`。不走 `RetryPolicy`、不发事件、不写会话记录、不计入会话用量。
4. 规范化：`strip()`，去掉首尾的 `"'` 和反引号，连续空白合并为一个空格，截取前 80 个字符。

**失败隔离**：第 2–4 步的任何异常（`ModelConfigError`：未配置 `auxiliary_model`；模型错误；超时；规范化后为空）只以 `logger.warning` 记录，然后使用**回退标题**：`text` 规范化后的前 80 个字符。标题任务的异常永远不传播到驱动任务、运行或订阅者；`CancelledError` 照常传播。

**写入**：`update(title=...)`，但只在此刻 `params.title` 仍为 None 时写入：用户在生成期间重命名的标题优先。写入经 `session.updated` 记录发布（`record` 事件），投影随之更新 `sessions.title`。写入本身失败（writer 已损坏）同样只记日志；同一 writer 的下一次运行写入会以 `InternalError` 暴露问题。

**并发**：标题的 `write` + `sync` 可能与运行中的 `sync` 交错。`SessionWriter.sync` 因此必须允许并发调用（[Session](session.md#会话级控制)）。

**取消**：`interrupt` 不取消标题任务；`close` 取消它。

标题只由 Engine 生成。过渡期的 exec 不经过 Engine，它创建的会话在被 daemon 打开时按上面的“重新打开”规则补生成；`ello -p` 经过 daemon，不需要单独处理。

## 用量

```python
class ContextUsage(_Model):
    """当前请求视图的大小；比例由 Client 计算。"""

    tokens: int = Field(ge=0)          # 与 Compactor 的计量相同：最近响应的 input+output，压缩或裁剪后为估算值
    window: int | None                 # Agent.context_window：min(档案 context_window, max_context_tokens)；未声明时为 None


class SessionUsage(_Model):
    total: RunUsage                    # pydantic_ai.usage.RunUsage：会话累计
    context: ContextUsage
```

| 字段 | 消费方 |
| --- | --- |
| `total.input_tokens`、`output_tokens` | footer 的累计 token；App 会话详情 |
| `total.cache_read_tokens`、`cache_write_tokens` | footer 的 cache 命中（Client 计算 `cache_read_tokens / input_tokens`；Pydantic AI 的 `input_tokens` 已包含 cache 读写，实测 Anthropic `input 10 + read 100 + write 5` 得到 `input_tokens = 115`） |
| `total.requests`、`tool_calls` | App 会话详情 |
| `context.tokens`、`window` | footer 的上下文占比（`tokens / window`，`window` 为 None 时只显示 token 数） |

**累计规则**：`total` 是会话记录的一个折叠，打开时从全部记录算出，之后随 `record` 事件增量更新：

- 每条 `ModelResponse` 记录：`total.incr(response.usage)`，`total.requests += 1`；
- 每条 `ModelRequest` 记录中的每个 `ToolReturnPart`：`total.tool_calls += 1`（与 `RunState.record_tool_round` 的计数一致，`RetryPromptPart` 不计）；
- 每条 `compaction` 记录：`total += checkpoint.usage`（摘要请求的 `RunUsage`，其中已含 `requests`；[Compaction](compaction.md#checkpoint)）；
- 每条带 `aborted_usage` 的 `run.ended` 记录：`total.incr(aborted_usage)`，`total.requests += 1`。

`RunEndedData.aborted_usage: RequestUsage | None = None`：运行以 `cancelled` 或 `failed` 结束时，正在流式生成、因此没有写出 `ModelResponse` 的那次请求，取 `StreamedResponse.usage()` 中 provider 已报告的部分（Anthropic 在流开始时报告输入 token；OpenAI 只在最后一块报告，被取消时通常为零，零用量不写）。ReActLoop 在取消或失败路径上把它交给 `RunCancelled`/`RunFailed`，Session 写入 `run.ended`。它不是一条消息，不进入历史；只有在流中断的那一次请求上出现，与 `ModelResponse` 不重复计数。

因此成功、失败、取消的运行中已完成与被中断的模型请求，以及自动、被动、手动压缩的摘要请求都计入，与 provider 实际计费一致；不依赖 `run.ended.usage`（只有 `completed` 才有）。投影的 `sessions.usage` 使用同一个折叠（[存储设计](storage.md#投影规则)），未打开会话的列表与已打开会话的 footer 数字一致。不计入的只有：失败的 compaction（不写 checkpoint）和标题请求。

**上下文占用**：

- `ModelResponse` 记录：`tokens = usage.input_tokens + usage.output_tokens`；
- `context.pruned`、`context.compacted` 事件：`tokens = tokens_after`；
- 打开时与模型切换后：`tokens = await session.context_tokens()`（`Compactor.used_tokens`），`window = session.context_window`。

工具结果追加后不重新估算：footer 在下一次响应时更新，避免每条记录都构建一次视图。

**发布**：上述任一项变化后，紧随触发它的事件发布一个 `usage.changed`。

## Session 领域事件

`engine/events.py`。每个事件是一个信封加一个以 `type` 判别的 body；协议层把 `SessionEvent` 原样作为会话通知的 payload，把 `SessionSnapshot` 作为订阅响应（方法名与通知名由协议层定义）。全部字段都是 Pydantic AI 原生类型、会话记录模型或本节模型，不定义平行的消息 DTO。

```python
class SessionEvent(_Model):
    session_id: str
    revision: int = Field(ge=1)
    body: SessionEventBody               # Annotated[Union[...], Field(discriminator="type")]
```

错误统一用 `ErrorInfo`：从 `protocol/models.py` 移到 `ello_server.errors`（Pydantic 模型，`code: ErrorCode`、`message: str`、`data: JsonValue = None`，加 `ErrorInfo.of(error: ElloError)`；见[协议的错误对象](../protocol/README.md#错误对象)），`protocol` 改为从 `errors` 导入。`engine/` 因此不导入 `protocol/`。协议层把 `SessionEvent` 作为 `session.event` 通知、`SessionSnapshot` 作为 `session.create`/`session.subscribe` 的结果（[协议 v1](../protocol/README.md)）。

### 持久事实

```python
class RecordAppended(_Model):
    type: Literal["record"] = "record"
    record: SessionRecord                # session.records 的判别联合，与 JSONL 中的一行相同（含 seq）
```

| record.kind | 消费方 |
| --- | --- |
| `message` | transcript：用户输入、助手响应（替换 `partial`）、工具结果；用量与队列移除 |
| `run.started`、`run.ended` | 运行边界；`run.ended.error_code` 与新增的 `error_message`（仅 `failed`）用于失败提示，重连后同样可见 |
| `compaction` | transcript 中的压缩分隔线；会话累计用量（`usage`） |
| `prune` | 无 Client 消费方：不发布（ActiveSession 只更新 `context`） |
| `session.updated` | 标题栏、footer 的模型与 effort |

头记录不经事件发布：它在 observer 存在之前写入，`cwd`、`agent` 在快照中。

`RunEndedData` 增加 `error_message: str | None = None`（`status == "failed"` 时为 `ElloError` 的安全文案），由 `Session` 从 `RunFailed.error` 写入；这是兼容扩展。

### 实时事件（不持久化，重连后由快照代替）

```python
class ModelStreamed(_Model):
    type: Literal["model.stream"] = "model.stream"
    run_id: str
    event: ModelResponseStreamEvent      # PartStart/PartDelta/PartEnd/FinalResult，原样透传


class ModelRetried(_Model):
    type: Literal["model.retrying"] = "model.retrying"
    run_id: str
    attempt: int = Field(ge=1)
    delay: float = Field(ge=0)
    error: ErrorInfo


class ToolCallStarted(_Model):
    type: Literal["tool.called"] = "tool.called"
    run_id: str
    part: ToolCallPart
    display: ToolDisplay
    parent: str | None = None            # Code Mode 嵌套调用的父调用 ID；顶层调用为 None


class ToolCallFinished(_Model):
    type: Literal["tool.finished"] = "tool.finished"
    run_id: str
    part: ToolReturnPart | RetryPromptPart
    summary: str | None
    parent: str | None = None


class ToolOutputPruned(_Model):
    type: Literal["context.pruned"] = "context.pruned"
    run_id: str
    tokens_before: int = Field(ge=0)
    tokens_after: int = Field(ge=0)
    pruned: int = Field(ge=1)


class CompactionBegan(_Model):
    type: Literal["compaction.started"] = "compaction.started"
    run_id: str | None                   # 手动压缩不属于运行，为 None
    trigger: CompactionTrigger


class CompactionSucceeded(_Model):
    type: Literal["context.compacted"] = "context.compacted"
    run_id: str | None
    trigger: CompactionTrigger
    tokens_before: int = Field(ge=0)
    tokens_after: int = Field(ge=0)


class CompactionErrored(_Model):
    type: Literal["compaction.failed"] = "compaction.failed"
    run_id: str | None
    trigger: CompactionTrigger
    error: ErrorInfo
    disabled: bool
```

### 状态事件

```python
class QueueChanged(_Model):
    type: Literal["queue.changed"] = "queue.changed"
    queue: list[QueuedInput]             # 变化后的全部待交付输入（全量，Client 直接替换）


class StatusChanged(_Model):
    type: Literal["status.changed"] = "status.changed"
    status: SessionStatus


class UsageChanged(_Model):
    type: Literal["usage.changed"] = "usage.changed"
    usage: SessionUsage


class RequestOpened(_Model):
    type: Literal["request.opened"] = "request.opened"
    request: PendingRequest


class RequestResolved(_Model):
    type: Literal["request.resolved"] = "request.resolved"
    request_id: str
    outcome: Literal["answered", "cancelled"]


type SessionEventBody = Annotated[
    RecordAppended | ModelStreamed | ModelRetried | ToolCallStarted | ToolCallFinished
    | ToolOutputPruned | CompactionBegan | CompactionSucceeded | CompactionErrored
    | QueueChanged | StatusChanged | UsageChanged | RequestOpened | RequestResolved,
    Field(discriminator="type"),
]
```

`RequestResolved` 不带回答：回答随之后的 `tool.finished` 与工具结果记录到达，Client 关闭面板只需要 `request_id`，区分“自己回答”与“他人回答”看本地是否有在途的 `session.respond`。

`CompactionTrigger` 从 `ello_server.agent` 导入，协议层复用同一个类型（不再在 `protocol/models.py` 重复定义）。

### 消费方与来源

| type | 来源 | 消费方 |
| --- | --- | --- |
| `record` | observer `record` | 见上表 |
| `model.stream` | `ModelStream` | TUI/App 流式渲染文本、thinking、工具参数；ActiveSession 的 `partial` |
| `model.retrying` | `ModelRetrying` | Client 丢弃本次请求已显示的增量，显示“重试中” |
| `tool.called` | `ToolCalled` | 工具卡片开始（按工具名渲染，未知工具用 `display`）；`parent` 非空时挂到父卡片下（[Code Mode](code-mode.md#事件)） |
| `tool.finished` | `ToolFinished` | 并行工具各自结束时更新卡片；工具结果的 `message` 记录在整轮结束后才到达 |
| `context.pruned` | `ContextPruned` | 一行提示；`usage.changed` 随后 |
| `compaction.started` / `context.compacted` / `compaction.failed` | Compactor 事件（含手动压缩） | 压缩进度、结果与警告 |
| `queue.changed` | `submit` 接收新输入；交付记录被发布 | 待发送输入列表 |
| `status.changed` | `run.started`/`run.ended` 记录之后；手动压缩开始与结束 | 运行指示器、Ctrl+C 是否可用 |
| `usage.changed` | 见“用量” | footer |
| `request.opened` | `UserInputRequested`（见“待应答请求”） | TUI、App 打开问题面板；`ello -p --resume` 据此中断运行并以 1 退出（[stream-json](../protocol/stream-json.md#一次运行)） |
| `request.resolved` | `UserInputResolved` | TUI、App 关闭面板（他人先回答、运行被中断） |

`RunStarted`、`RunCompleted`、`RunFailed`、`RunCancelled` 不单独发布：运行边界以 `run.started`/`run.ended` 记录为准，成功结果的文本就是最后一条 `ModelResponse` 记录，失败原因在 `run.ended` 中。

### 顺序

同一会话的事件按 revision 全序。一轮典型运行：`record(run.started)` → `status.changed(running)` → `record(message: 用户输入)` → `queue.changed` → `model.stream`… → `record(message: 响应)` → `usage.changed` → `tool.called`… `tool.finished`… → `record(message: 工具结果)` → … → `record(run.ended)` → `status.changed(idle)`。

提问的一轮：`tool.called(request_user_input)` → `request.opened` → … → `request.resolved(answered)` → `tool.finished` → `record(message: 工具结果)`；被中断时 `request.opened` → `request.resolved(cancelled)` → `record(message: 取消的配对结果)` → `record(run.ended)`，没有 `tool.finished`。

跨会话的事件之间没有顺序约定。

## 停止与 drain

```python
class Engine:
    async def drain(self, timeout: float | None) -> bool:
        """不再开始新的运行，等待活动运行与手动压缩自然结束，然后关闭全部会话。

        timeout 到期仍未结束的运行被中断（同 stop）。返回 True 表示全部自然结束。
        """

    async def stop(self) -> None:
        """中断全部活动运行，等它们写完终态，然后关闭全部会话。已停止时立即返回（serve 的异常收尾无条件调用它）。"""
```

| 方法 | 调用方 |
| --- | --- |
| `drain` | daemon 收到 `server.shutdown`、SIGTERM，以及升级前（architecture §7）；claw server 收到 SIGTERM |
| `stop` | daemon 第二次收到信号、`server.shutdown(force)`；测试 |

Engine 状态：`running` → `draining` → `stopped`，只前进。各操作在每个状态下的行为：

| 操作 | running | draining | stopped |
| --- | --- | --- | --- |
| `create` | 正常 | `ServerDrainingError` | `ServerDrainingError` |
| `open` | 正常 | 正常（以便观察和中断） | `ServerDrainingError` |
| `submit` | 正常 | 持久化并返回 accepted；运行中的会话按交付语义交付，空闲会话不开始新运行，输入在下次启动时由 `Engine.start` 交付 | `ServerDrainingError` |
| `interrupt` | 正常 | 正常 | 空操作 |
| `update` | 正常 | 正常（下一次请求可能就在当前运行中） | `ServerDrainingError` |
| `compact`（手动） | 正常 | `ServerDrainingError` | `ServerDrainingError` |
| `respond` | 正常 | 正常（等待回答的运行由回答推动结束） | 没有挂起请求，`RequestNotPendingError` |
| `subscribe` | 正常 | 正常 | 会话已关闭 |
| `delete` | 正常 | 正常 | 正常（会话已关闭，只删除记录与投影） |

`ServerDrainingError` 是新增错误码 `B2011 SERVER_DRAINING`（“Server 正在停止，不接受新的会话或运行”），与 `RUN_BUSY` 一样属于运行领域；文案 `The server is shutting down; try again after it restarts.`

**drain**：

1. 状态置为 `draining`。每个 ActiveSession 的驱动任务在开始下一轮前检查该状态：已置位时不再开始运行，队列保持不动（持久化的输入仍在 `InputQueue` 中）。
2. 等待全部会话 `status.state == "idle"`，最长 `timeout` 秒（None 不限）。运行中的会话可能因 steer 或任务完成通知继续请求模型，属于同一轮运行，仍在等待范围内。
3. 期限到时对仍未空闲的会话执行 `_cancel()`（不撤回输入）并等待它们的终态写入。
4. 并发关闭全部会话（`asyncio.gather(..., return_exceptions=True)`，单个失败只记日志），状态置为 `stopped`。

**stop**：状态直接置为 `stopped`，对全部会话 `_cancel()`、等待终态写入，然后关闭。等待终态不设期限：取消经 `Task.cancel()` 传播，工具调用以 `RUN_CANCELLED` 配对，`bash` 杀掉进程组，这些都是有界操作。

**终态**：经 stop 或 drain 超时中断的运行写 `run.ended(status="cancelled")`，与用户中断相同；`interrupted` 只由 resume 修补写入（进程未经 stop 退出），`uncertain` 属于后台任务（B2203），不是会话运行状态。

**未持久化的部分**：`SteerQueue` 中的后台任务完成通知只在内存中；关闭时它的任务被取消（见“关闭”），通知随之丢失。用户输入不会丢失：它们在 `InputQueue` 中。

进程信号、退出码、socket 关闭顺序属于 daemon 生命周期（daemon 的设计）；Engine 只提供上面两个方法。

## 关闭

`Engine.close(id)`、`drain`、`stop` 调用 `ActiveSession.close()`。顺序固定，每一步都在 `try/finally` 中，保证最后一步一定执行：

1. 标记 closed：之后的 `submit`、`update`、`compact` 抛 `SessionNotFoundError`（B2001；正常路径下调用方每次经 `Engine.open` 取得会话，只有持有过期引用的竞态会走到这里）。
2. 取消标题任务并等待它结束。
3. 当前有运行、手动压缩或 shell 命令时 `_cancel()`，等待驱动任务观察到终态；然后取消驱动任务并等待它结束。
4. 关闭全部订阅（`closed = "session_closed"`）。
5. `await session.close()`（[Session](session.md#会话级控制)）：
   1. `agent.aclose()`：`task_registry.cancel_owner(agent_id)` 取消本会话的全部后台任务并等待它们结束；之后到达的完成通知被丢弃，不再进入 `SteerQueue`，也不写入记录；
   2. `environment.aclose()`：终止该执行环境启动的全部进程组（[Environment](environment.md)）；
   3. `writer.close()`：fsync 并释放 `SessionStore` 的会话锁。
6. Engine 从 `_sessions` 注销，然后对每个钩子调用 `closed(id, deleted=False)`（[会话钩子](#会话钩子)）；`delete` 中的关闭不在这一步通知，由删除结果决定一次通知。

- 第 2–5.2 步的异常只记日志并继续；第 5.3 步的异常向上抛出（锁可能未释放，调用方需要知道）。
- **close 期间的 open**：Engine 在 close 开始时把会话从 `_sessions` 移到 `_closing: dict[str, asyncio.Task[None]]`；同一 ID 的 `open` 先等待该 task，再走正常打开流程。否则新的 `Session.resume` 会撞上本进程尚未释放的锁，得到 `SessionLockedError`。
- close 是幂等的：第二次调用等待第一次的 task。
- 取消 `close` 的调用方不中断关闭：Engine 以 `asyncio.shield` 等待关闭 task。

## 会话钩子

Server 服务需要观察会话但不属于发布路径时（[记忆抽取](memory.md#82-engine-的会话钩子)、[Channel 的出站镜像](channel.md#出站镜像)与 [Trace](observability.md#接入点)），以钩子接入 Engine，复用 `SessionObserver` 的两个回调，不另建观察接口：

```python
class SessionHook(Protocol):
    """Engine 中会话生命周期的旁路观察者；同步、不做 IO、不抛异常。"""

    def attach(self, session_id: str, definition: AgentDefinition) -> SessionObserver:
        """会话注册之后调用一次；返回的观察者接收之后的每条记录与每个 Agent 事件。

        definition 是该会话本次打开使用的定义（`Session.definition`）；Trace 用它命名 run span，记忆不使用。
        """

    def closed(self, session_id: str, *, deleted: bool) -> None:
        """会话注销之后调用；deleted 表示会话记录已被删除。"""
```

| 时机 | 调用 |
| --- | --- |
| `create`、`open` 注册 `ActiveSession` 时 | 每个钩子 `attach(id, session.definition)`，返回的观察者交给 `ActiveSession`；与注册在同一个同步段内完成，驱动任务开始第一轮之前已经挂上 |
| `ActiveSession` 的 `record`、`emit` 处理完之后 | 按钩子顺序转发给这些观察者（同一 producer task 内同步调用） |
| `close`（含 `drain`、`stop`）注销之后 | `closed(id, deleted=False)` |
| `delete` 中 `deps.store.delete` 成功之后 | `closed(id, deleted=True)`，会话原本未打开时也调用；每次删除只通知一次，删除前的关闭步骤不另行通知 |
| `delete` 中 `deps.store.delete` 失败、而会话已被关闭 | `closed(id, deleted=False)` |

- 注册之前写入的记录（resume 的修补记录）不转发。
- 观察者与 `closed` 抛出的异常由 Engine 捕获并 `logger.exception`，不影响发布、运行、其他钩子和 `close`、`delete` 的结果。
- 注册表不做空闲淘汰，因此 `closed(deleted=False)` 只在 `Engine.close`、`drain`、`stop` 时出现：本机即 daemon 停止时。需要"会话安静了一段时间"语义的钩子自己按 `record` 计时（[Memory §8.2](memory.md#82-engine-的会话钩子)），Engine 不提供空闲事件。
- 钩子由 daemon 与 claw server 的入口传入（`hooks=assembly.hooks`：开启的记忆服务与 Trace 管线依次排列；claw server 配置了 Channel 时再加上 `ChannelService`；都关闭时为空，见[装配根](assembly.md#公共契约)）；SDK 嵌入不传，不需要钩子的测试不传。
- 钩子观察者在 producer task（或工具子 task）内同步调用：Trace 的观察者依赖这一点，在回调中设置 OpenTelemetry 的当前 span。

## 删除

`Engine.delete(id)`：

1. `active = self._sessions.get(id)`；`active` 存在且 `status.state != "idle"`（运行中或手动压缩中）时抛 `RunBusyError`。不自动中断：运行中的工具可能正在产生副作用，用户先中断、看到结果再决定删除。
2. 已有 `_closing[id]` 时先等待它。
3. 创建删除 task 并登记为 `_closing[id]`：task 内先执行与 `close` 相同的关闭步骤（会话已注册时），再 `await deps.store.delete(id)`；结束后移除 `_closing[id]`。调用方以 `asyncio.shield` 等待它，取消调用方不中断删除。
4. task 的异常原样抛给调用方。钩子的 `closed` 按[会话钩子](#会话钩子)的规则调用。`SessionLockedError` 时本进程的会话已关闭但记录未删除，之后的 `open` 照常打开。

- **删除期间的 open**：同一 id 的 `open` 等待 `_closing[id]`，再走正常打开流程，`Session.resume` 得到 `SessionNotFoundError`。会话不会在关闭与删除之间被重新打开；与另一个进程的竞争由 `JsonlSessionStore` 的锁与 `open` 的删除检查处理（[Session](session.md#jsonlsessionstore本机实现)）。
- drain 与 stopped 状态下同样允许删除：删除不开始运行。
- 删除未打开的会话不经过 `Session`：直接 `deps.store.delete(id)`，投影由 `ProjectedSessionStore` 清除，队列行级联删除（[存储设计](storage.md#投影挂接)）。

## StateRepository 的需求

Engine 只经自己定义的 `InputQueue` 端口使用持久化队列；会话投影（列表、标题、用量）由 `ProjectedSessionStore` 从会话记录折叠得到，Engine 不直接写投影。SQLite 投影的表结构由[存储设计](storage.md)定义；以下是 Engine 对它的全部需求：

1. **实现 `InputQueue`**：签名以本文件为准（端口由消费方定义），`QueuedInput` 与 `InputKind` 定义在 `engine/ports.py`，`storage/` 导入它们。`withdraw` 在一个事务内删除并返回全部未交付行。
2. **`enqueue` 的返回值区分新旧**：返回 `True` 表示新接收；同 id 已存在（未交付或已交付）返回 `False`。Engine 只在 `True` 时放入 `SteerQueue`。
3. **冲突检测**：同 id 的 `QueuedInput` 不同（含已交付的输入）时抛 `ValueError`。已交付的输入不保留正文，实现以接收时整条输入的摘要比较（[存储设计](storage.md#队列)）。
4. **`content` 是 `UserInput`**：可含 `BinaryContent`，以与会话记录相同的 JSON（base64）保存；交付后可以清除正文，只保留 id、kind 与交付位置。
5. **交付标记从记录得出**：`ProjectedSessionStore` 提交一条 `ModelRequest` 记录时，把 `metadata[INPUT_ID_METADATA]` 中的 id 标为已交付（`delivered_seq` = 该记录的 `seq`）；Engine 不调用单独的“标记已交付”方法。`Session.resume` 返回前投影已完成全量折叠，因此此后的 `pending` 不返回已出现在会话记录中的输入。`INPUT_ID_METADATA = "input_ids"` 由 `ello_server.agent` 导出。
6. **`pending` 按接收顺序**，只返回未交付项；`sessions_with_pending` 返回至少有一条未交付输入的会话 id。
7. **会话删除**连带删除它的队列行（外键 `ON DELETE CASCADE`）；`ProjectedSessionStore.delete` 在会话记录已不存在时仍删除投影行，`Engine.delete` 因此能清掉只剩投影的会话。
8. **`sync` 可并发调用**：标题写入的 `sync` 可能与运行中的 `sync` 重叠；`ProjectedSessionStore` 的 writer 以内部锁串行化投影提交，每次 `sync` 返回时此前接收的全部记录已提交。
9. **投影字段的来源**：`sessions.title`、模型、`model_settings` 取最后一条 `session.updated`；会话累计用量按“用量”一节的折叠规则从 `ModelResponse` 记录求和（不是只累加 `completed` 运行）。

不需要：revision 或快照的持久化；事件表；订阅状态；单独的“当前运行”行（活动会话的状态在内存中，未打开会话的运行状态从记录投影）。

## 文件布局

```text
engine/
├── __init__.py        # 公共导出（见上）
├── engine.py          # Engine：注册表、_opening/_closing、start/drain/stop、delete
├── active.py          # ActiveSession：输入锁、运行锁、驱动任务、observer 实现、partial、usage 折叠
├── subscription.py    # Subscription、CloseReason、SUBSCRIPTION_BUFFER、delta 合并
├── title.py           # TITLE_PROMPT、generate_title(runtime, text) -> str、normalize_title
├── models.py          # _Model、SessionSnapshot、SessionStatus、SessionUsage、ContextUsage、PendingRequest
├── events.py          # SessionEvent、各 body、to_body(AgentEvent) -> SessionEventBody | None（UserInputRequested/Resolved 返回 None，由 active.py 派生 requests 后发布）
└── ports.py           # InputQueue、QueuedInput、InputKind、SessionHook
```

修改：

| 文件 | 改动 |
| --- | --- |
| `session/session.py` | 会话级控制面与 `SessionObserver`（[Session](session.md#会话级控制)）；删除公开的 `agent` 属性 |
| `session/records.py` | `SessionModelSettings`、`SessionParams`；`SessionUpdatedData` 改为全量快照；`RunEndedData.error_message`、`aborted_usage`；`compaction` 记录的 `usage` |
| `session/session.py`（续） | `withdraw_inputs()`、`append(request)`、`environment` 属性、`respond(request_id, response)`（[Session](session.md#会话级控制)） |
| `agent/loop/react.py`（续） | 取消与失败路径上把正在流式请求的 `usage()` 交给 `RunCancelled`/`RunFailed.aborted_usage` |
| `agent/api/agent.py` | `create_agent(sinks=)`、`stream(None)`、`wait_input`、`update`、`context_tokens`、`context_window`、`aclose`、`busy`；手动压缩的事件经 sinks 发出 |
| `agent/loop/react.py` | 批量交付与 `metadata["input_ids"]`；每次 `_send` 读取当前模型；记下上一次请求的 `(model, settings)` 供摘要请求 |
| `agent/queue/service.py` | `wait_nonempty()`；`follow_up` 不再在空闲时直接追加进历史 |
| `agent/tasks/registry.py` | `cancel_owner(agent_id)` |
| `agent/context/checkpoint.py`、`compaction.py` | `Checkpoint.usage`；Compactor 累计摘要响应的 usage（[Compaction](compaction.md#checkpoint)） |
| `errors/__init__.py` | `ErrorInfo`（自 `protocol/models.py` 移入，加 `data`）；`ServerDrainingError`、`SERVER_DRAINING = "B2011"` |
| `protocol/` | 按[协议 v1](../protocol/README.md) 重写 |
| `cli/main.py` | `session.agent.definition.name` 改为 `session.definition.name`，`session.agent.cancel()` 改为 `session.cancel()` |

删除：`Session.agent` 公开属性；`Agent.follow_up` 中空闲时调用 `deliver_follow_up` 的分支；`ReActLoop.deliver_follow_up`（follow_up 改由下一轮运行的首批交付）。

## 测试要点

`tests/unit/engine/`，以 `SessionDeps`（`FunctionModel`、`JsonlSessionStore(tmp_path)`）和内存版 `InputQueue` fake 装配；断言经公共接口：`subscribe` 的快照与事件、`Engine.records`、`InputQueue` fake 的状态。

- 正常：
  - 同一会话空闲时连续 `submit` 三条（一条含 `BinaryContent`），第一轮的第一次请求收到一条含三个 `UserPromptPart` 的 `ModelRequest`，`metadata["input_ids"]` 顺序与提交一致；
  - 运行中 `submit(kind="steer")` 在下一次请求前交付，`follow_up` 在本轮结束后作为下一轮首批；
  - 两个会话的 `FunctionModel` 各自阻塞在一个 `asyncio.Event` 上，两者同时处于 running；
  - `subscribe` 的快照之后的事件 revision 连续递增（无合并时）；两个订阅收到相同序列；
  - `update(model=)` 后下一次请求由新模型处理，运行中切换时当前请求仍由旧模型完成；`update(model_settings=SessionModelSettings(thinking="low"))` 后请求设置中 `thinking == "low"`，记录写入 `session.updated.model_settings`，重新打开后保持；
  - 切换到更小窗口后触发的自动压缩，摘要请求由**旧模型**收到；
  - 标题：auxiliary 模型返回 `"Fix login"`，`session.updated.title` 写入，`record` 事件发布；
  - 用量：两次响应（含 `cache_read_tokens`）后 `total` 为两者之和，`context.tokens` 等于最后一次响应的 input+output；手动压缩成功后 `total` 增加摘要响应的 usage，重新打开会话后 `total` 不变，并与投影的 `sessions.usage` 相等；
  - `drain` 等待运行自然结束后返回 True。
- 边界：
  - 快照与订阅之间插入事件：在 `subscribe` 前后各发布事件，快照的 `revision` 与第一个订阅事件相差 1，记录 `seq` 不丢不重；
  - 运行中订阅：快照 `partial` 加之后的增量等于完整响应文本；
  - 慢订阅：不消费时连续 2000 个文本增量合并为少量事件，拼接结果正确；超过 `SUBSCRIPTION_BUFFER` 个不可合并事件时 `closed == "overflow"`，另一个订阅不受影响；
  - 同 `input_id` 重复 `submit` 只交付一次，跨 Engine 重建（同一 `InputQueue` fake）后仍只交付一次；
  - 纯图片的首条输入不生成标题；用户在标题生成期间 `update(title=)`，生成结果不覆盖；
  - 同一 ID 并发 `open` 只 resume 一次；close 进行中的 `open` 等 close 结束后成功。
- 非法输入：同 `input_id` 不同内容抛 `InvalidParameterError`；非法图片抛 `InvalidInputError` 且 `InputQueue` 中没有该项；`update(model="nope")` 抛 `ModelConfigError` 且没有 `session.updated` 记录；`title=""` 抛 `InvalidParameterError`。
- 下游失败：
  - auxiliary 未配置、模型抛错、超时三种情况都写入回退标题，运行正常完成；
  - 单个会话在 `Engine.start` 中打开失败（cwd 已删除），其余会话照常交付；
  - `InputQueue.enqueue` 抛错时 `submit` 抛出，`SteerQueue` 中没有该项。
- 取消与恢复：
  - 运行中排队一条 steer 与一条 follow_up 后 `interrupt(run_id=当前)`：返回这两条（按接收顺序），`InputQueue` fake 中不再有它们，`queue.changed([])` 发布，`run.ended(status="cancelled")` 后会话保持空闲、没有新一轮；
  - `interrupt(run_id=上一轮)` 返回空列表且当前运行不受影响；
  - 中断时 `SteerQueue` 中残留一条任务完成通知：会话保持空闲；之后 `submit` 一条输入，新一轮的首批同时含该通知与新输入；
  - 运行被取消时流式请求已报告输入 token：`run.ended.aborted_usage` 非空，`total` 计入它，重新打开后投影的 `usage` 相同；
  - 空闲时 `run_shell("echo hi")` 返回 `delivery="history"` 并追加一条 `metadata.shell[id].exit_code == 0` 的 `ModelRequest`，没有 `run.started`；运行中调用返回 `delivery="queued"`，输出在下一次模型请求前、工具结果配对之后交付；运行先结束时在 `run.ended` 之前进入历史且没有新的模型请求；`interrupt(run_id=当前)` 不撤回它；手动压缩期间调用在压缩结束后进入历史；`run_shell("sleep 30", timeout=1)` 抛 `ToolTimeoutError` 且没有新记录；执行中 `interrupt()` 使其抛 `RunCancelledError`，`interrupt(run_id=当前)` 不影响它；
  - `create(interactive=False)`：快照 `interactive` 为 false，Agent 的工具列表中没有 `requires_user` 工具；
  - 待应答请求（`tests/unit/engine/test_requests.py`）：提问后 `requests` 一项、回答后为空且运行完成；两次 `respond` 第二次 `RequestNotPendingError`；非法回答 `InvalidParameterError` 后请求仍在；等待中 `interrupt` 得到 `request.resolved(cancelled)` 且 `requests` 为空；重新订阅的快照含请求；完整清单见 [request_user_input 的测试要点](../tools/request_user_input.md#测试要点)；
  - drain 超时中断的会话：drain 期间接受的输入仍在 `InputQueue` 中；
  - 故障恢复（`ProjectedSessionStore` + `SqliteStateRepository`）：两条输入已接收，其中一条已写入会话记录但投影未提交时进程退出；重新打开后只交付另一条；
  - `stop` 期间正在执行的 `bash` 进程组被终止，`run.ended(status="cancelled")`，writer 锁已释放（随后 `JsonlSessionStore.open` 成功）；
  - `close` 后后台任务被取消，它的完成回调不写入记录；
  - `drain` 期间 `create` 抛 `ServerDrainingError`，`submit` 返回 accepted 且输入仍在 `InputQueue` 中。
- 删除：
  - 空闲且已打开的会话 `delete` 后订阅以 `session_closed` 结束、`store.read` 抛 `SessionNotFoundError`、`InputQueue` fake 中该会话的行被清除；
  - 运行中 `delete` 抛 `RunBusyError`，会话仍在运行、记录完整；
  - 另一个写入者持有会话锁时 `delete` 抛 `SessionLockedError`，记录仍在，之后 `open` 成功；
  - `delete` 进行中对同一 id 的 `open` 等待后得到 `SessionNotFoundError`；
  - 取消 `delete` 的调用方后删除仍完成。
- 会话钩子（记录型 fake 钩子）：
  - `open` 一个有待交付输入的会话，钩子观察者收到第一轮的 `run.started`（attach 先于驱动任务）；观察者收到的记录与事件和订阅者同序、`seq` 一致；两个钩子按传入顺序收到；
  - 观察者的 `record` 或 `emit` 抛异常时订阅者的事件序列完整、运行结果不变，另一个钩子照常收到；
  - `close`、`drain`、`stop` 之后每个会话恰好一次 `closed(deleted=False)`；`delete` 已打开和未打开的会话都恰好一次 `closed(deleted=True)`；`delete` 遇到 `SessionLockedError` 时为一次 `closed(deleted=False)`；`closed` 抛异常不改变 `close`、`delete` 的结果；
  - `hooks=()` 时以上流程与没有钩子时相同。

`make test-live`（`tests/live/test_engine.py`，真实模型）：

- 两个会话并行各完成一个写文件任务；
- 运行中追加一条 steer（“同时把结果写入 B.txt”），模型据此改变行为；
- 切换模型后继续对话，回答引用切换前的上下文；
- 首条输入后生成非空标题（需要配置 `auxiliary_model`；未配置时断言回退标题）。

## 不做

- 空闲会话淘汰：当前会话数量小，淘汰需要处理订阅与后台任务的生命周期；出现内存压力时再加。
- 事件回放缓冲与 `last_revision` 续传：重连以快照为准（ello-dev ADR-0010），回放缓冲会让 Server 保存每个 delta。
- 会话内切换 Agent 定义：工具集与提示词改变会使历史中的工具调用失去对应工具；需要不同定义时新建会话。
- 记录输入来源（TUI、App、Channel、定时任务）：没有消费方；Channel 以 `input_id` 前缀识别自己发起的运行。
- `Assembly` 持有 Engine：SDK 嵌入不需要它；daemon 与 claw server 在自己的入口构造。
