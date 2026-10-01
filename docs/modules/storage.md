# 存储设计

状态：设计定稿。本文件定义结构化状态端口 `StateRepository`、它的本机 SQLite 实现、投影挂接、恢复扫描和迁移约定。会话事实端口 `SessionStore` 与记录格式见 [Session](session.md)，提交顺序的端口契约见 ADR-0024。

## 存储分工

| 类别 | 端口 | 本机实现 | 地位 |
| --- | --- | --- | --- |
| 会话事实：头记录、`ModelMessage`、运行边界、compaction checkpoint、会话参数更新 | `SessionStore` | JSONL（`session/`） | 会话历史的唯一权威来源 |
| 投影：会话列表元数据、最近运行状态、累计用量、输入交付标记 | `StateRepository` | SQLite（`storage/`） | 全部可由会话记录重建 |
| 权威结构化状态：尚未交付的输入、定时任务 | 同上（定时任务有自己的端口） | 同一个 SQLite 文件 | 只存在于数据库 |

数据库因此不是可以随意删除的缓存：删掉它会丢失已接收但未交付的输入。投影部分丢失时由[恢复扫描](#恢复扫描)按会话记录补齐。

SQLite 不保存模型消息、工具结果或输入正文的第二份副本：输入交付后，队列行只保留幂等键和交付位置（`delivered_seq`）。会话记录内的消息以 `(session_id, seq)` 定位，正文经 `SessionStore.read` 读取。

大值文件（`LargeValueStore`）不建：没有调用方，工具输出由截断控制。

## 职责与边界

`storage/`（`ello_server/storage/`）拥有：

- `StateRepository` 端口与它的领域模型；
- `SqliteStateRepository`：本机实现；
- `ProjectedSessionStore`：包装 `SessionStore`，在内层 `sync` 返回后提交投影（[Session](session.md#投影挂接点t2)），并提供 daemon 启动时的恢复扫描 `recover`；
- `Database`、`migrate` 与 `schema.py`：SQLite 连接、PRAGMA、事务、表定义和 Alembic 迁移；
- 其他工作包往同一个数据库加表的[迁移约定](#迁移约定)。

不负责：

- 会话记录的格式、读取规则、锁和 resume 修补（`session/`）；
- 队列输入何时交给 Agent、订阅、revision 和事件发布（Engine）；
- 会话列表和队列的协议形态（协议层）；
- 定时任务表：按迁移约定由定时任务模块加在 `storage/` 下；
- 记忆：topic 文件与调度状态都在 `<ELLO_HOME>/memory/` 下，不使用数据库（[Memory](memory.md#43-并发)）；
- 后台任务的持久化（见[不做](#不做)）。

依赖方向：

```text
assembly ──> storage ──> session（SessionStore、SessionWriter、记录模型、interruption_repairs）
                    ├──> engine（InputQueue、QueuedInput、InputKind：Engine 定义的队列端口）
                    ├──> agent（INPUT_ID_METADATA）
                    └──> errors（SessionNotFoundError、SessionLockedError、SessionInvalidError）
协议层、会话操作 ──> storage（StateRepository 与领域模型）
daemon、claw server ──> storage（ProjectedSessionStore.recover）
Engine ──> engine.InputQueue（由 SqliteStateRepository 实现，装配时注入）
定时任务的 SQLite 实现 ──> storage.Database（同一个数据库文件）
engine/、session/、agent/ 不导入 storage/
```

`StateRepository` 的参数与返回值只有本文件的领域模型、`session/` 的记录模型、Pydantic AI 类型和标准库类型，不出现 SQLAlchemy 类型。`Database` 暴露 SQLAlchemy `AsyncConnection`，只供 `storage/` 包内的 SQLite 实现和装配根使用（见[迁移约定](#迁移约定)）。

## 公共契约

`ello_server.storage` 导出：`StateRepository`、`SessionSummary`、`SessionPage`、`SqliteStateRepository`、`ProjectedSessionStore`、`Database`、`migrate`。

队列条目 `QueuedInput`、`InputKind` 与队列端口 `InputQueue` 由 [Engine](engine.md#输入队列与中断) 定义（ADR-0014：端口由消费方定义），`StateRepository` 继承 `InputQueue`，不另建一份队列模型。

### StateRepository（`storage/repository.py`）

```python
type ProjectedRunStatus = Literal["running"] | RunStatus   # RunStatus 来自 session.records


class SessionSummary(_Model):
    """会话列表中的一行；全部字段由会话记录派生。"""

    id: str
    cwd: str
    agent: str                              # 定义 ref
    title: str | None
    run_status: ProjectedRunStatus | None   # 最近一次运行的状态；None 表示从未运行
    usage: RunUsage                         # 会话累计用量（全部 ModelResponse 记录之和）
    updated_at: datetime                    # UTC


class SessionPage(_Model):
    """一页会话列表；`next_cursor` 为 None 表示没有下一页。"""

    items: list[SessionSummary]
    next_cursor: str | None


class StateRepository(InputQueue, Protocol):
    """结构化状态端口：会话投影，加上 Engine 的持久化输入队列（InputQueue）。"""

    async def apply(self, session_id: str, records: Sequence[SessionRecord], *, writer_open: bool) -> None:
        """把会话记录折叠进投影并标记交付，在同一事务里设置 writer_open（规则见“投影规则”）。

        records 以头记录开始时全量折叠；否则增量折叠，seq 不大于已投影位置的记录被跳过。

        Raises:
            SessionNotFoundError: 投影中没有该会话，且 records 不以头记录开始。
        """

    async def delete(self, session_id: str) -> None:
        """删除会话投影及其全部队列行；没有该会话时什么也不做。"""

    async def get_session(self, session_id: str) -> SessionSummary:
        """Raises: SessionNotFoundError"""

    async def list_sessions(
        self, *, cwd: str | None = None, agent: str | None = None, cursor: str | None = None, limit: int = 50
    ) -> SessionPage:
        """按 updated_at、id 降序分页列出会话；cwd、agent 为可选的精确匹配过滤，都为 None 时列出全部会话。

        Raises:
            ValueError: limit 不在 1..200 之间，或 cursor 不是本方法返回的值。
        """

    # 继承自 InputQueue（engine/ports.py），签名不变，本实现补充的语义见“队列”一节：
    # async def enqueue(self, session_id: str, item: QueuedInput) -> bool
    #     Raises: ValueError（同 id 不同内容）；SessionNotFoundError（投影中没有该会话）
    # async def pending(self, session_id: str) -> list[QueuedInput]
    # async def sessions_with_pending(self) -> list[str]

    # async def withdraw(self, session_id: str) -> list[QueuedInput]   （InputQueue，见“队列”）

    def subscribe(self, listener: Callable[[str], None]) -> Callable[[], None]:
        """登记投影提交监听器，返回取消函数；见“会话变化监听”。"""

    async def session_ids(self) -> set[str]:
        """投影中全部会话 id。只供恢复扫描使用。"""

    async def open_writers(self) -> list[str]:
        """投影中 writer_open 为真的会话 id：上一次打开后没有正常关闭。只供恢复扫描使用。"""
```

`_Model` 是 `frozen=True, extra="forbid"` 的 `BaseModel`。领域模型是 Pydantic 模型，协议层可以直接把 `SessionSummary`、`SessionPage` 用作协议 payload。

| 方法 | 调用方 |
| --- | --- |
| `apply` | `ProjectedSessionStore` 的 create/open/sync/close；`recover` |
| `delete` | `ProjectedSessionStore.delete`（`Engine.delete`、`Session.create` 与 `fork_session` 的失败回滚，[会话操作](session-ops.md)）；`recover` 清除没有会话记录的投影 |
| `get_session` | 协议 `session.fork` 返回新会话摘要；`session.changed` 通知的刷新（[协议 v1](../protocol/README.md#通知)） |
| `list_sessions` | 协议 `session.list`（[会话操作](session-ops.md#列表)）：TUI 的 resume picker（当前目录或全部会话）；App 会话列表 |
| `enqueue` | `ActiveSession.submit`（Transport、Channel、定时任务触发都经过它） |
| `pending` | `Engine.open` 载入待交付输入 |
| `sessions_with_pending` | `Engine.start` 打开有未交付输入的会话（architecture §11 场景 5） |
| `withdraw` | `ActiveSession.interrupt`（[Engine 的中断](engine.md#中断)） |
| `subscribe` | 协议层 `ProtocolServer`：广播 `session.changed` |
| `session_ids`、`open_writers` | `recover` |

Engine 不导入 `storage/`：它只看到 `InputQueue`，由 daemon 入口把同一个 `SqliteStateRepository` 传给 `Engine(deps, queue)`。`get_session`、`list_sessions` 的调用方是协议层和会话操作，它们查询投影，不经过 Engine。

| 字段 | 消费方 |
| --- | --- |
| `SessionSummary.id`、`updated_at` | 列表排序、分页游标、"最近活动时间" |
| `cwd` | 会话操作按执行目录过滤；列表显示项目 |
| `agent` | 会话操作按定义过滤（本机只列 coding 会话，App 列全部） |
| `title` | 列表与快照标题（Engine 自动标题、会话操作重命名） |
| `run_status` | 列表状态；未打开会话的快照状态 |
| `usage` | 列表用量摘要；未打开会话的累计用量 |
| `SessionPage.next_cursor` | 协议 `session.list` 分页 |

## 投影规则

`apply` 把一段会话记录折叠成 `sessions` 行（本节）并标记队列交付（[队列](#队列)），两者与 `projected_seq`、`writer_open` 在同一个写事务中提交。

| 字段 | 来源 |
| --- | --- |
| `cwd`、`agent` | 头记录（`session.created`）；头记录不可变，只在第一次投影时写入 |
| `title` | 最后一条 `session.updated` 的 `title`；没有这种记录时为 None |
| `run_status` | 最后一条运行记录：`run.started` 为 `"running"`，`run.ended` 为它的 `status`；没有运行记录时为 None |
| `usage` | 与 Engine 的会话累计相同的折叠（[Engine](engine.md#用量)）：每条 `ModelResponse` 记录 `incr(usage)` 且 `requests += 1`，每个 `ToolReturnPart` 使 `tool_calls += 1`，每条 `compaction` 记录加上 `checkpoint.usage`（摘要请求）；失败与取消的运行中已完成的请求同样计入 |
| `updated_at` | 头记录 `created_at`、`run.started.at`、`run.ended.at`、`session.updated.at` 中最晚的一个 |
| `projected_seq` | 已折叠的最后一条记录的 seq |

`compaction`、`prune` 不改变 `sessions` 行；`message` 参与交付标记与 `usage`。之后新增的记录 kind 默认不参与投影，需要投影时按[迁移约定](#迁移约定)加列并在这里加一行。

`title` 由 Engine 写入：每条 `session.updated` 是全部可变参数（`model`、`model_settings`、`title`）的全量快照（[Session](session.md#记录格式)），自动标题和会话操作的重命名都写这种记录。标题因此在会话记录中，投影可以重建。

`apply(session_id, records, writer_open=)` 的确定行为：

1. `records` 为空：只更新 `writer_open`。
2. `records[0]` 是头记录（seq 0，来自 `create` 或 `open`/恢复时的全部记录）：**全量折叠**。从头计算整行并覆盖已有行；如果已有行的 `projected_seq` 大于 `records[-1].seq`（投影超前于会话记录，例如会话文件被替换为较早的备份），记一条 warning，仍以会话记录为准覆盖。
3. 否则是**增量折叠**：投影中必须已有该行，否则抛 `SessionNotFoundError`；跳过 `seq <= projected_seq` 的记录，其余在已有行上继续折叠。`records[0].seq > projected_seq + 1`（中间缺记录）是不可能状态：writer 只在提交成功后清空缓冲（见[投影挂接](#投影挂接)），不为它写分支。
4. 交付标记只处理 `seq` 大于本次折叠前 `projected_seq` 的 `message` 记录（全量折叠且没有已有行或投影超前时，处理全部记录）。

全量折叠的代价是读一遍记录：它只发生在 `create`、`open`（resume）和恢复扫描中，三者本来就要读取或写入全部记录。

## 队列

队列行是权威状态，只存在于数据库：输入在交付之前没有其他副本（[存储分工](#存储分工)）。`QueuedInput` 的字段、幂等规则和交付流程见 [Engine](engine.md#交付语义)；本实现的确定行为：

- `enqueue`：`digest = sha256(item.model_dump_json())`。同一 `(session_id, item.id)` 不存在时插入一行并返回 True；已存在且 `digest` 相同返回 False，不修改；`digest` 不同抛 `ValueError`。已交付的行同样参与比较，所以重发一条已交付的输入仍返回 False。没有该会话的投影行时抛 `SessionNotFoundError`（外键失败转换而来）。
- `pending`：`delivered_seq IS NULL` 的行按 `id`（插入顺序）升序，`item` 列以 `QueuedInput.model_validate_json` 还原。
- `sessions_with_pending`：有未交付行的会话 id，按其最早一条未交付行的 `id` 升序。
- 交付标记：`apply` 遇到 `MessageRecord` 且 `data` 是 `ModelRequest`、`data.metadata` 含 `INPUT_ID_METADATA` 键（值为 id 列表，Engine 写入）时，对其中每个 id 执行 `UPDATE session_queue SET delivered_seq = :seq, item = NULL WHERE session_id = :sid AND input_id = :id AND delivered_seq IS NULL`。记录中出现、队列中没有的 id（exec 或 SDK 直接写入的输入不经过队列）被忽略。
- 交付后清空 `item`：正文已在会话记录中，SQLite 不保留第二份（可能含图片的）副本；`digest` 保留，供重发比较。
- `Engine.open` 在 `Session.resume` 之后调用 `pending`：`ProjectedSessionStore.open` 返回前已完成全量折叠，崩溃前已写入会话记录、尚未标记的交付此时已被标记，`pending` 不会返回它们，Engine 不再按会话记录去重（[Engine](engine.md#打开时恢复)）。

`INPUT_ID_METADATA = "input_ids"` 由 `ello_server.agent` 导出：ReActLoop 写入交付请求的 metadata，投影读取它，两边共用一个常量。

- `withdraw`：一个写事务内 `DELETE FROM session_queue WHERE session_id = :sid AND delivered_seq IS NULL RETURNING id, item`，按 `id` 升序还原为 `QueuedInput` 返回。被撤回的行不保留：同一 `input_id` 之后重新提交按新输入处理。

## 会话变化监听

`subscribe(listener)` 登记一个同步回调，`apply` 与 `delete` 的事务**提交之后**以受影响的 `session_id` 调用它（`apply` 中 `records` 为空、只改 `writer_open` 时不调用）。回调不得阻塞或抛出；抛出时记 error 日志并继续调用其余监听器。没有监听器时没有额外开销。

唯一的调用方是协议层：它在回调中排一次 `get_session` 刷新并广播 `session.changed`（[协议 v1](../protocol/README.md#通知)）。以提交为触发点，因此通知中的摘要与随后的 `list_sessions` 一致；exec 进程中的提交只调用 exec 进程自己的监听器（没有），daemon 不会收到通知。

## 表结构

表用 SQLAlchemy Core 的 `Table` 定义在 `storage/schema.py`，共用一个 `MetaData`（带约束命名规则，见[迁移约定](#迁移约定)）；仓储用 Core 语句读写，不使用 ORM 映射类。时间存为 UTC Unix 毫秒整数，仓储在边界转换为 `datetime`。

### sessions

| 列 | 类型 | 约束 | 消费方 |
| --- | --- | --- | --- |
| `id` | `String(32)` | 主键 | 全部查询；`session_queue` 外键 |
| `cwd` | `Text` | 非空 | `SessionSummary.cwd`；`list_sessions(cwd=)` |
| `agent` | `Text` | 非空 | `SessionSummary.agent`；`list_sessions(agent=)` |
| `title` | `Text` | 可空 | `SessionSummary.title` |
| `run_status` | `String(16)` | 可空 | `SessionSummary.run_status` |
| `usage` | `Text` | 非空 | `SessionSummary.usage`：`RunUsage` 经 `TypeAdapter(RunUsage)` 的 JSON |
| `updated_at` | `BigInteger` | 非空 | `SessionSummary.updated_at`；排序与游标 |
| `projected_seq` | `Integer` | 非空 | `apply` 的增量跳过与交付标记起点 |
| `writer_open` | `Boolean` | 非空，默认 false | `open_writers`（恢复扫描） |

索引：`ix_sessions_updated (updated_at DESC, id DESC)` 服务无过滤的列表；`ix_sessions_cwd_updated (cwd, updated_at DESC, id DESC)` 服务按执行目录过滤的 resume picker。按 `agent` 过滤走第一个索引再过滤：只有 App 用它，且 claw 部署只有一个定义。

### session_queue

| 列 | 类型 | 约束 | 消费方 |
| --- | --- | --- | --- |
| `id` | `Integer` | 主键，自增 | `pending`、`sessions_with_pending` 的接收顺序 |
| `session_id` | `String(32)` | 非空，外键 `sessions.id`，`ON DELETE CASCADE` | 全部队列查询；删除会话时级联 |
| `input_id` | `String(128)` | 非空 | 幂等键；交付标记 |
| `digest` | `String(64)` | 非空 | `enqueue` 区分重发与冲突 |
| `item` | `Text` | 可空；交付后为 NULL | `pending` 还原 `QueuedInput` |
| `delivered_seq` | `Integer` | 可空 | 未交付过滤；交付位置 |

约束与索引：唯一约束 `(session_id, input_id)`（名称由命名规则生成：`uq_session_queue_session_id_input_id`）；部分索引 `ix_session_queue_pending (session_id, id) WHERE delivered_seq IS NULL`（`sqlite_where`）。

### 不建的表

| 候选 | 不建的理由 |
| --- | --- |
| `session_message_refs` | 会话 ID 已能算出文件位置，`seq` 就是记录的稳定 ID；transcript 正文、export、fork 都整段 `store.read`，没有按 seq 随机读单条记录的调用方 |
| `session_runs` | 只有"最近一次运行状态"和"累计用量"两个消费方，折叠进 `sessions` 两列；运行历史在会话记录中 |
| `tasks` | `TaskRegistry` 是进程内运行时（ADR-0007）：后台进程随 Server 退出，没有可以跨重启恢复的任务；任务结果作为消息进入会话记录 |
| `session_large_values` | 没有 `LargeValueStore` 调用方（ADR-0002） |

需要它们的工作包按[迁移约定](#迁移约定)加表。

## 投影挂接

### ProjectedSessionStore（`storage/projected.py`）

```python
class ProjectedSessionStore:
    """实现 SessionStore：委托内层存储保存会话记录，在每次持久化之后提交投影。"""

    def __init__(self, inner: SessionStore, repository: StateRepository) -> None: ...

    # SessionStore 的 create / open / read / ids / delete，签名与异常同 session.md

    async def recover(self) -> None:
        """按会话记录补齐投影并修补崩溃留下的会话（见“恢复扫描”）。单个会话失败只记日志。"""
```

| 对象 | 调用方 |
| --- | --- |
| `ProjectedSessionStore(...)` | 装配根 `build`，放进 `SessionDeps.store` |
| `recover` | daemon、claw server 启动时，在 `Engine.start` 之前 |

writer（包内类 `_ProjectedWriter`）包装内层 writer，持有 `next_seq` 和一个记录缓冲：

| 操作 | 行为 |
| --- | --- |
| `append(message)` / `append_compaction` / `append_prune` / `write(data)` | 先调用内层同名方法；内层成功后按 `next_seq` 构造对应的记录模型（`MessageRecord(seq=…, data=…)` 等）放进缓冲，`next_seq += 1`。内层抛出时不入缓冲、不加计数，异常原样抛出 |
| `sync()` | `await inner.sync()`（内层失败原样抛出，缓冲保留）；随后 `await repository.apply(id, 缓冲, writer_open=True)`，成功后清空缓冲 |
| `close()` | `await inner.close()`；随后 `apply(id, 缓冲, writer_open=False)` 并清空缓冲 |

投影的提交顺序由此固定为：记录写入（flush）→ 内层 `sync` 返回（fsync，事实已持久）→ 投影事务提交 → `sync` 返回。Engine 向订阅者的发布不等 `sync`，在记录 flush 之后即发生（[Engine](engine.md#发布入口)）。投影事务从不包含文件 IO（ADR-0004）。

`sync` 允许并发调用（Engine 的标题写入可能与运行中的 `sync` 重叠）：`_ProjectedWriter` 以一个 `asyncio.Lock` 覆盖“内层 `sync` + `apply` + 清空缓冲”，每次返回时此前接收的全部记录已提交。

`apply` 失败（数据库被锁超过 `busy_timeout`、磁盘满）时 **记 error 日志，不抛出**：事实已经持久，投影可以由会话记录重建；运行不因投影失败而失败。缓冲保留，下一次 `sync`/`close` 连同新记录一起重试（`apply` 按 `projected_seq` 跳过已提交部分，重试是幂等的）。`close` 时仍失败，`writer_open` 留为真，下一次恢复扫描补齐。

`create`、`open`、`delete`：

1. `create(header)`：`writer = await inner.create(header)`，然后 `apply(id, [HeaderRecord(seq=0, data=header)], writer_open=True)`。`apply` 失败时 `await writer.close()`、`await inner.delete(id)` 后抛出：没有投影行的会话无法入队，也不会出现在列表中，不能让它存在。
2. `open(id)`：`writer, records = await inner.open(id)`，然后 `apply(id, records, writer_open=True)`（全量折叠：补齐崩溃前已持久、未提交的投影和交付标记）。`apply` 失败时关闭内层 writer 后抛出，理由同上。返回 `_ProjectedWriter(next_seq=len(records))` 和 `records`。
3. `delete(id)`：先 `await inner.delete(id)`，再 `await repository.delete(id)`。两步之间崩溃留下的孤立投影行由恢复扫描删除；反过来的顺序会让一个已删除的会话在崩溃后重新出现在列表中。内层抛 `SessionLockedError`（会话被另一个写入者占用，[Session](session.md#sessionstore)）时不动投影、原样抛出；抛 `SessionNotFoundError`（会话记录已不存在）时仍执行 `repository.delete(id)` 再抛出，使只剩投影行的会话能被用户直接删除，不必等下一次恢复扫描。
4. `read`、`ids`：直接委托内层。

create/open 在任一 `await` 处被取消时按上面的失败路径收口后抛出 `CancelledError`。

### SessionStore 的增补（`session/`）

本模块在 [Session](session.md#sessionstore) 的端口上增加两项，由 `session/` 实现：

```python
class SessionStore(Protocol):
    async def ids(self) -> list[str]:
        """全部会话 id，无序。只供恢复扫描使用。"""


@dataclass(frozen=True)
class InterruptionRepairs:
    """崩溃留下的未配对工具调用和未结束运行的修补。"""

    message: ModelRequest | None     # 未配对调用的失败结果（RUN_CANCELLED，INTERRUPTED_TOOL_CALL 文案）
    runs: list[RunEndedData]         # status="interrupted"


def interruption_repairs(records: Sequence[SessionRecord], *, at: datetime) -> InterruptionRepairs:
    """计算 resume 修补；纯函数，不写入。"""
```

- `JsonlSessionStore.ids`：在线程中遍历 `root/*/*/*/session-*.jsonl`，取文件名末尾的 32 位 id；只返回由 id 算出的位置与实际位置一致的文件，其他文件（例如旧版本留下的 uuid4 会话）被忽略。`root` 不存在时返回空列表。
- `interruption_repairs` 由 `session/session.py` 现有的 `_pair_interrupted_calls`、`_unfinished_runs` 合并而来；`Session.resume` 的第 4、5 步改为调用它，写入顺序不变（先 `append(message)`，再逐条 `write(run)`）。恢复扫描调用同一个函数，所以两条路径写出的修补完全相同。

| 对象 | 调用方 |
| --- | --- |
| `SessionStore.ids` | `ProjectedSessionStore.recover` |
| `interruption_repairs`、`InterruptionRepairs` | `Session.resume`；`ProjectedSessionStore.recover` |

## 恢复扫描

`recover` 由 daemon/claw 入口在 `Engine.start` 之前调用一次。会话记录是事实源：投影与会话记录不一致时，一律按会话记录改写投影，不反向修改会话记录（修补记录除外，它们与 resume 写入的相同）。

```text
recover():
  projected = await repository.session_ids()          # 先读投影
  stored    = set(await inner.ids())                  # 后读会话：两次读取之间新建的会话只会出现在 stored 中
  for id in projected - stored:  await repository.delete(id)          # 孤立投影：会话已删除
  candidates = (stored - projected) | (set(await repository.open_writers()) & stored)
  for id in sorted(candidates):  await _recover_one(id)

_recover_one(id):
  try:   writer, records = await self.open(id)        # 独占；全量折叠补齐投影与交付标记
  except SessionLockedError:   return                 # 有存活的写入者（exec 或另一个进程），由它自己提交
  except SessionInvalidError:  log.warning; return    # 会话记录损坏：不修改文件，投影保持原样
  except SessionNotFoundError: await repository.delete(id); return
  try:
      repairs = interruption_repairs(records, at=now)
      if repairs.message: writer.append(repairs.message)
      for run in repairs.runs: writer.write(run)
  finally:
      await writer.close()                            # fsync 后 apply(writer_open=False)
```

`_recover_one` 中的其他异常记 error 日志后继续下一个会话；`CancelledError` 照常传播，已处理的会话保持正确，其余留给下一次启动。

| 场景 | 恢复前 | 结果 |
| --- | --- | --- |
| `sync` 之后、投影提交之前崩溃 | 会话记录的 seq 超过 `projected_seq`，`writer_open` 为真 | `open` 的全量折叠补齐 `sessions` 行；其中带 `input_ids` 的交付请求把对应队列行标为已交付，重启后不会重复交付 |
| 运行没有终态 | 最后一条运行记录是 `run.started`，投影为 `running` | 追加 `run.ended(status="interrupted")`；投影变为 `interrupted` |
| 副作用无法确认 | 最后一条 `ModelResponse` 有未配对的工具调用 | 追加失败的 `ToolReturnPart`（`RUN_CANCELLED`，文案 `Session interrupted; the tool call may or may not have run.`）；工具不重新执行。模型和 Client 从这条结果得知副作用可能已发生；运行级状态仍为 `interrupted` |
| 队列有未交付输入 | `delivered_seq IS NULL` 的行 | 恢复不动这些行；`Engine.start` 经 `sessions_with_pending` 打开这些会话并交付（[Engine](engine.md#打开时恢复)） |
| 投影超前于会话记录 | `projected_seq` 大于最后一条记录的 seq | 只在 `writer_open` 为真时被发现：warning 后按会话记录覆盖；已交付的队列行不回退（正文已清空） |
| 有会话记录、无投影行 | 投影提交前崩溃于 `create`，或数据库是新建的 | 建行；第一次启动时为全部已有会话建投影，代价是读一遍这些会话 |
| 有投影行、无会话记录 | `delete` 两步之间崩溃 | 删除投影行（队列行级联删除） |
| 会话记录损坏 | 中间行不合法（[Session](session.md#读取规则)） | warning；文件和投影都不变，`open` 该会话仍抛 `SessionInvalidError` |
| 会话被占用 | 另一个进程持有该会话的锁 | 跳过；持有者在自己的 `sync`/`close` 中提交 |

没有 `writer_open` 的会话不被读取：正常关闭的会话，其投影在 `close` 中已与会话记录一致。启动代价因此与崩溃时打开着的会话数成正比，而不是与会话总数成正比。

被 `kill -9` 的 exec 会让它的会话保持 `writer_open` 与 `running`，直到下一次 daemon 启动的恢复扫描或对该会话的 resume；期间列表显示 `running`。这是可接受的过时：探测锁是否存活需要逐个尝试 `open`，不值得在列表路径上做。

## exec 写投影

exec 在进程内运行（ADR-0001 的例外），与 daemon 使用同一个装配：`build(LOCAL, …)` 构造 `Database`、`SqliteStateRepository` 和 `ProjectedSessionStore`，`deps.store` 就是投影存储。因此：

- exec 创建或恢复的会话立即出现在 daemon 的会话列表中：两个进程直接写同一个 SQLite 文件，跨进程互斥由 SQLite 的写锁保证（见[连接与 WAL](#连接与-wal)），会话级互斥由会话锁保证（同一会话同时只有一个写入者）。
- exec 不调用 `recover`：它是一次性进程，不应在启动时独占打开其他会话（会与 daemon 争锁），恢复由 daemon 负责。
- exec 不使用队列：它直接调用 `Session.stream`，交付请求不带 `input_ids`，投影只折叠 `sessions` 行。
- exec 恢复一个崩溃留下的会话时，`open` 的全量折叠和 resume 修补使投影恢复一致，不依赖 daemon。
- Ctrl-C：`Session.stream` 的收尾写 `run.ended(cancelled)` 并 sync，`Session.close` 使 `writer_open` 为假；exec 在退出前 `await assembly.close()`。

SDK 嵌入不经过装配根，没有投影：调用方可以自行 `migrate` 后组合 `ProjectedSessionStore(JsonlSessionStore(root), SqliteStateRepository(Database.open(path)))`，所有部件都是公共导出。

## 连接与 WAL

### Database（`storage/database.py`）

```python
class Database:
    """一个 SQLite 文件的连接：一个写连接、一组读连接。只由 open 构造。"""

    @classmethod
    def open(cls, path: Path) -> Self:
        """构造 async engine，不建立连接、不建表；先调用 migrate。"""

    def write(self) -> AbstractAsyncContextManager[AsyncConnection]:
        """写事务（BEGIN IMMEDIATE）；正常退出时提交，异常时回滚。进程内的写事务串行。"""

    def read(self) -> AbstractAsyncContextManager[AsyncConnection]:
        """读事务（BEGIN）；在 WAL 快照上读，不等待写事务。"""

    async def dispose(self) -> None:
        """关闭全部连接；最后一个连接关闭时 SQLite 把 WAL 合并回主文件。"""


def migrate(path: Path) -> None:
    """同步地把数据库升级到最新迁移；文件和父目录不存在时创建。

    Raises:
        ValueError: 数据库的迁移版本不在本程序已知范围内（由更新的 Ello 写入）；消息以数据库路径开头。
    """
```

| 对象 | 调用方 |
| --- | --- |
| `migrate` | 装配根 `build`；SDK 嵌入的调用方 |
| `Database.open` | 装配根 `build` |
| `write`、`read` | `SqliteStateRepository`；定时任务的 SQLite 实现 |
| `dispose` | `Assembly.close` |

两个 `AsyncEngine`，URL 都是 `sqlite+aiosqlite:///<path>`：

| | 写 engine | 读 engine |
| --- | --- | --- |
| 连接池 | `pool_size=1, max_overflow=0`：进程内的写事务在取连接时排队，不在 SQLite 层忙等 | SQLAlchemy 默认池 |
| 事务开始 | `begin` 事件中执行 `BEGIN IMMEDIATE`：开始即取得写锁，避免读锁升级为写锁时的 `SQLITE_BUSY` 死锁 | `BEGIN` |

每个新连接（`connect` 事件）设置 `dbapi_connection.isolation_level = None`（交给上面的 `begin` 事件控制事务），并执行：

| PRAGMA | 值 | 理由 |
| --- | --- | --- |
| `journal_mode` | `WAL` | 读不阻塞写、写不阻塞读；exec 与 daemon 可以同时打开 |
| `synchronous` | `FULL` | 队列行是权威状态：`NORMAL` 在断电时可能丢掉最后几次提交，即丢失已接收的输入。代价是每次提交一次 fsync，与 JSONL 的 sync 同频 |
| `foreign_keys` | `ON` | `session_queue` 及后续表的级联删除 |
| `busy_timeout` | `5000` | 另一个进程持有写锁时等待最多 5 秒，之后抛 `OperationalError` |

锁策略：

- 进程内：所有写事务经同一个写连接，按取连接的顺序串行；读事务各用自己的连接，不受影响。
- 跨进程（exec 与 daemon）：`BEGIN IMMEDIATE` 加 `busy_timeout`。超时只发生在另一进程持有写锁超过 5 秒时，正常写事务是毫秒级的。
- 事务内只有 SQL：`apply` 在内层 `sync` 返回之后才开始写事务，fsync JSONL 时不持有数据库锁（ADR-0019：数据库事务不覆盖文件写入）。两个会话同时 `sync`：各自的 JSONL fsync 并行，只有之后的投影提交串行，等待时间是另一次提交的耗时。
- `wal_autocheckpoint` 保持默认（1000 页）。

数据库目录中会出现 `ello.sqlite`、`ello.sqlite-wal`、`ello.sqlite-shm` 和 `migrate.lock`。

## 迁移约定

### 结构

```text
storage/
├── schema.py               # 唯一的 MetaData 与全部 Table 定义（当前结构）
└── migrations/
    ├── __init__.py
    ├── env.py              # 只支持在线模式：使用 migrate 传入的同步连接
    └── versions/
        ├── __init__.py
        └── 0001_initial.py # sessions、session_queue
```

没有 `alembic.ini`：`migrate` 以代码构造 `alembic.config.Config`，`script_location = "ello_server.storage:migrations"`，运行时不需要 Alembic CLI。`migrations/` 与 `versions/` 带 `__init__.py`，随 `setuptools.packages.find` 打包。

`migrate(path)`：

1. `path.parent.mkdir(parents=True, exist_ok=True)`；
2. 对 `path.parent / "migrate.lock"` 取 `fcntl.flock(LOCK_EX)`（阻塞），使同时启动的 exec 与 daemon 只有一个执行迁移；
3. 用同步 engine（`sqlite:///<path>`）连接，执行 `PRAGMA journal_mode=WAL`，在 `engine.begin()` 中把连接放进 `config.attributes["connection"]`，调用 `alembic.command.upgrade(config, "head")`；
4. 数据库的版本不在脚本目录中时，Alembic 抛 `CommandError`，转换为 `ValueError(f"{path}: database revision {rev} is newer than this Ello; upgrade Ello")`；exec 退出码 2。

已在最新版本时，`upgrade` 只读一次 `alembic_version`（实测约 1 ms），所以每个进程启动都调用它。

`env.py` 调用 `context.configure(connection=…, target_metadata=schema.metadata, render_as_batch=True)`：SQLite 不支持大多数 `ALTER`，Alembic 的 batch 模式以"建新表、复制、改名"实现。

### 新增表的规则

后续模块（定时任务等）往同一个数据库加表时：

1. **表定义**加在 `storage/schema.py`，共用 `metadata`。`metadata` 带命名规则 `{"ix": "ix_%(table_name)s_%(column_0_N_name)s", "uq": "uq_%(table_name)s_%(column_0_N_name)s", "fk": "fk_%(table_name)s_%(column_0_name)s_%(referred_table_name)s", "pk": "pk_%(table_name)s"}`，batch 模式重建表时约束名保持稳定。
2. **仓储实现**放在 `storage/` 下按职责命名的模块（例如 `storage/schedules.py`），实现消费方模块定义的端口（ADR-0014），通过 `Database.write()`/`read()` 访问；由装配根构造并注入。消费方模块不导入 `storage/`。
3. **迁移文件**为 `versions/NNNN_<描述>.py`，`revision = "NNNN"`、`down_revision` 指向上一个编号，历史保持一条直线。两个分支同时新增迁移时，后合入的一方在 rebase 时改为下一个编号并改 `down_revision`；测试断言只有一个 head。
4. 迁移脚本用字面的 `op.create_table(...)`、`op.batch_alter_table(...)` 描述当时的结构，**不导入 `schema.py`**：迁移是历史，`schema.py` 是现状，后续修改 `schema.py` 不能改变旧迁移的含义。
5. 只写 `upgrade`，不写 `downgrade`：本机数据库只向前升级；用旧版本 Ello 打开新数据库按上面的第 4 步报错。
6. 引用会话的表用外键 `sessions.id`、`ON DELETE CASCADE`：会话删除时一并清除，不需要给 `delete` 加钩子。
7. 投影表（可由会话记录重建）新增列时，迁移可以 `UPDATE sessions SET writer_open = 1`：下一次 daemon 启动的恢复扫描会对全部会话做全量折叠，填上新列，不需要在 SQL 中重算。权威表（队列、定时任务）的迁移必须保留数据。
8. 测试 `tests/unit/storage/test_migrations.py` 覆盖新迁移：空库升级到 head 后，`alembic.autogenerate.compare_metadata` 与 `schema.metadata` 无差异。

例：需要跨进程幂等抢占的模块可以建一张以 `(kind, key)` 为唯一约束的表，抢占用 `INSERT … ON CONFLICT DO NOTHING` 并检查影响行数（ya-claw 的做法）；列由消费方模块按自己的调用方确定，本文件不预建。

## 装配

[装配根](assembly.md)的改动：

```python
@dataclass(frozen=True)
class Paths:
    @property
    def state(self) -> Path: ...       # home / "state"；SQLite 文件为 state / "ello.sqlite"


class Assembly:
    store: ProjectedSessionStore   # 与 deps.store 是同一个对象；daemon 入口调用 store.recover()
    state: SqliteStateRepository   # daemon 入口传给 Engine(deps, state)；协议层、会话操作查询会话列表

    async def close(self) -> None:
        """释放数据库连接；exec、daemon、claw server 退出前调用。"""
```

`build` 的第 4 步增加：`migrate(paths.state / "ello.sqlite")`；`database = Database.open(...)`；`state = SqliteStateRepository(database)`；`store = ProjectedSessionStore(JsonlSessionStore(paths.sessions), state)`。定时任务的 SQLite 实现同样以这个 `database` 构造。`build` 仍是同步函数：`migrate` 是同步的，`Database.open` 不建立连接。

| 字段 | 消费方 |
| --- | --- |
| `Paths.state` | `build` |
| `Assembly.store` | daemon/claw 入口的 `recover` |
| `Assembly.state` | daemon/claw 入口构造 Engine；协议 `session.list`、`session.fork` 与 `session.changed` |
| `Assembly.close` | exec 的 `run_exec` 收尾；daemon、claw server 的停止流程 |

daemon 入口的顺序：`build` → `await assembly.store.recover()` → `engine = Engine(assembly.deps, assembly.state)` → `await engine.start()`；退出时 `await engine.stop()` → `await assembly.close()`。

## 错误

不新增错误码。

| 场景 | 行为 |
| --- | --- |
| 数据库版本比程序新 | `migrate` 抛 `ValueError`（消息以数据库路径开头）；exec 退出码 2 |
| `state/` 无法创建、数据库文件无法打开 | `build` 抛 `OSError` 或 `sqlalchemy.exc.OperationalError`；exec 退出码 2 |
| `apply` 在 `sync`/`close` 中失败 | 记 error 日志，不抛出（见[投影挂接](#投影挂接)） |
| `apply` 在 `create`/`open` 中失败 | 收口后原样抛出；对外边界包装为 `InternalError`（A0001） |
| `enqueue` 同 id 不同内容 | `ValueError`，`ActiveSession.submit` 转为 `InvalidParameterError`（A0004） |
| `enqueue` 没有该会话 | `SessionNotFoundError`（B2001） |
| `list_sessions` 的 limit 或 cursor 不合法 | `ValueError`，协议层映射为 A0004 |
| 其他 SQLAlchemy 异常 | 原样传播，对外边界包装为 `InternalError`（A0001）。`C3xxx` 留给外部存储服务的适配器，本机 SQLite 不使用 |

## 文件布局

```text
storage/
├── __init__.py            # 公共导出（见公共契约）
├── repository.py          # StateRepository、SessionSummary、SessionPage、ProjectedRunStatus
├── sqlite_repository.py   # SqliteStateRepository：apply 的折叠、队列、列表与游标
├── projected.py           # ProjectedSessionStore、_ProjectedWriter、recover
├── database.py            # Database、migrate
├── schema.py              # metadata、sessions、session_queue
└── migrations/            # env.py、versions/0001_initial.py
```

其他包的改动：

- `session/store.py`：`SessionStore.ids`；`session/jsonl_store.py`：`JsonlSessionStore.ids`。
- `session/repairs.py`（新增）：`InterruptionRepairs`、`interruption_repairs`，由 `session.py` 的 `_pair_interrupted_calls`、`_unfinished_runs` 移入；`session/__init__.py` 导出两者。
- `agent/`：导出 `INPUT_ID_METADATA`（定义在写入它的队列交付代码旁，Engine 实现交付时使用）。
- `assembly/build.py`：`Paths.state`、`Assembly.store`、`Assembly.state`、`Assembly.close`，`build` 第 4 步。
- `cli/main.py`：`run_exec` 结束时 `await assembly.close()`（`main` 把 `Assembly` 传进去，或在同一个 `asyncio.run` 内收尾）。
- `pyproject.toml`：`sqlalchemy[asyncio]`、`aiosqlite`、`alembic`，与现有依赖相同的 `>=` 下界写法，`uv.lock` 固定版本。

删除：无。

## 测试要点

`tests/unit/storage/`，用临时目录中的真实 SQLite 文件和真实 `JsonlSessionStore`，不 mock SQLAlchemy。

仓储（`test_repository.py`）：

- 正常：头记录建行；`run.started` 后 `run_status == "running"`，`run.ended` 后为其 status；两条 `ModelResponse` 的 usage 相加（其中一条属于 failed 运行同样计入）；`session.updated(title=)` 设置标题、`updated_at` 取最晚时间；`list_sessions` 按 `updated_at`、`id` 降序，`updated_at` 相同的两行用 id 决出顺序；跨页游标不重不漏；`cwd`、`agent` 过滤。
- 队列：`enqueue` 返回 True，同 id 同内容返回 False 且行数不变；`pending` 按接收顺序；含 `BinaryContent` 的 `QueuedInput` 往返相等；交付请求的 `input_ids` 使对应行离开 `pending`、`item` 为 NULL，之后同 id 重发仍返回 False；记录中不在队列的 id 被忽略；`delete` 级联删除队列行；`sessions_with_pending` 的顺序；`withdraw` 按接收顺序返回全部未交付行并删除它们，已交付行不变，之后 `pending` 为空、同 id 重新 `enqueue` 返回 True。
- 监听：`subscribe` 的回调在 `apply` 提交后以 `session_id` 调用（`writer_open` 单独变化时不调用），`delete` 后同样调用；事务失败时不调用；抛异常的监听器不影响其余监听器；取消函数调用后不再收到回调。
- 边界：同一段记录 `apply` 两次结果相同（幂等）；空 `records` 只改 `writer_open`；只有头记录的会话 `run_status is None`、usage 为零；全量折叠覆盖已有行；投影超前时 warning 后覆盖，已交付行不回退。
- 非法输入：`limit` 为 0 或 201、伪造的 cursor 抛 `ValueError`；同 id 不同内容抛 `ValueError`；对不存在的会话 `enqueue` 抛 `SessionNotFoundError`；没有行时增量 `apply` 抛 `SessionNotFoundError`。

挂接（`test_projected.py`）：

- 正常：`append` 之后、`sync` 之前投影不变，`sync` 之后可见；`close` 后 `writer_open` 为假；`Session.create` 失败回滚后投影行不存在。
- 下游失败：内层 `sync` 抛出时不调用 `apply`；`apply` 在 `sync` 中抛出时 `sync` 不抛、记 error，下一次 `sync` 提交两批记录；`apply` 在 `create` 中失败时会话文件被删除、锁已释放；在 `open` 中失败时锁已释放。`delete` 时内层抛 `SessionLockedError`，投影行仍在；会话文件已被手工删除时 `delete` 清除投影行并抛 `SessionNotFoundError`。
- 取消：`create` 在 `apply` 挂起时被取消，文件被删除、锁释放；`delete` 只完成第一步时，`recover` 删除孤立行。

恢复（`test_recovery.py`）：

- `sync` 之后、投影提交之前崩溃：子进程用"内层 sync 成功后 `apply` 前 `os._exit`"的故障注入运行一轮（带一条已交付输入），父进程用新的 `Database` 与 `ProjectedSessionStore` 调用 `recover`，投影与会话记录一致、该输入不在 `pending` 中。子进程退出才能释放 `flock`，所以必须是独立进程。
- 运行没有终态：会话记录以 `run.started` 结尾、`writer_open` 为真，`recover` 后追加一条 `run.ended(interrupted)`，投影为 `interrupted`；再次 `recover` 不再写入。
- 副作用无法确认：最后一条 `ModelResponse` 有未配对调用，`recover` 追加失败结果且工具函数调用次数为 0；之后 `Session.resume` 不再修补。
- 队列有未交付输入：两条未交付输入在 `recover` 后仍按顺序在 `pending` 中，`sessions_with_pending` 返回该会话。
- 不一致：有文件无行时建行；有行无文件时删行；投影超前时被覆盖。
- 损坏与占用：中间行损坏的会话 `recover` 后文件字节不变、投影不变；另一个进程占用的会话被跳过，其行不变。

迁移（`test_migrations.py`）：空库升级到 head；`compare_metadata` 无差异；只有一个 head；第二次 `migrate` 不报错；`alembic_version` 被改为未知版本时抛 `ValueError` 且消息含路径；两个进程同时 `migrate` 都成功。

并发（`test_database.py`）：两个会话 `asyncio.gather` 并发 `sync`，两者都提交且互不报错；另一个进程以 `BEGIN IMMEDIATE` 持有写锁 0.3 秒时，`apply` 等待后成功；写锁被持有期间 `read` 立即返回。

重新打开（architecture §11 场景 8）：创建两个会话并各运行一轮，`dispose` 后用新的 `Database` 打开同一文件，`list_sessions` 的内容、每个会话的 `run_status` 与 usage、未交付的队列行全部与关闭前相同；`store.read(id)` 能按 seq 读回每条记录。

其他：`JsonlSessionStore.ids` 返回已创建的 id，忽略位置与 id 不符的文件，`root` 不存在时返回空列表；`interruption_repairs` 的单元测试从 resume 测试中拆出；装配测试中 `build` 后数据库文件存在并处于 head，经 `run_exec` 运行一次后 `assembly.state.list_sessions()` 包含该会话。

live：模型请求路径不变，不新增 live 场景；现有 `make test-live` 的 exec 场景经过投影存储运行，必须继续通过。

## 不做

- `session_message_refs`、`session_runs`、`tasks`、`session_large_values`：没有调用方（见[不建的表](#不建的表)）。
- PostgreSQL 等其他介质：等出现真实部署需求时写新的端口实现。
- 数据库损坏时自动重建：队列行是权威状态，删除数据库会丢失已接收的输入；是否丢弃由用户决定。
- `downgrade` 迁移：本机数据库只向前升级，降级由第 4 步的版本检查拦住。
- 在列表路径上探测崩溃的 exec：需要逐个尝试打开会话，过时状态由下一次恢复扫描或 resume 修正。
- ORM 映射类：只有两张没有关系导航的表，Core 的 `Table` 和语句已经足够。
- 会话全文搜索与归档：没有调用方（第一版不做 archive，ADR-0002）。
