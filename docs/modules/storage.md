# 存储设计

状态：设计定稿（2026-10 重写）。本文件定义会话存储与输入队列两个端口、它们的三组实现（内存、本机文件、SQL）以及 profile 如何选用。会话记录的格式与 `Session` 的读写规则见 [Session](session.md)。

## 存储分工

| 类别 | 端口 | 实现 | 地位 |
| --- | --- | --- | --- |
| 会话事实：头记录、`Message`、运行边界、compaction checkpoint、会话参数更新 | `SessionStore`（`ello_agent.session`） | `MemorySessionStore`、`JsonlSessionStore`、`SqlSessionStore` | 会话历史的唯一权威来源 |
| 会话列表：摘要（标题、最近运行状态、累计用量、更新时间） | 同上（`get_session`、`list_sessions`、`subscribe`） | 同上 | 由会话记录派生，不是第二个事实源 |
| 已接收、尚未交付的输入 | `InputQueue`（`ello.runtime`） | `MemoryInputQueue`、`FileInputQueue`、`SqlInputQueue` | 只存在于队列中，交付后删除 |

每个 profile 只选一组实现，没有"文件为事实、数据库为投影"的双写，也没有启动时的投影重建（恢复扫描）。

- 本机 profile（TUI、`ello -p`、daemon）：`JsonlSessionStore(<home>/sessions)` 与 `FileInputQueue(<home>/state/queue)`，不导入 SQL 依赖。
- 嵌入与测试：`MemorySessionStore`、`MemoryInputQueue`，或直接用文件实现。
- 服务端部署：`ello.store.sql.sql_stores(path)`，需要 `ello[sql]` extra（sqlalchemy、aiosqlite、alembic）。

同一个存储同时只能有一个进程写入；本机由 daemon 的实例锁保证。

## SessionStore

端口在 `ello_agent/session/store.py`：

| 方法 | 契约 |
| --- | --- |
| `create(header)` | 写入头记录并持久化，返回独占的 writer；id 已存在时 `FileExistsError` |
| `open(id)` | 独占打开已有会话以继续追加，返回 writer 与全部记录；`SessionNotFoundError`、`SessionInvalidError`、`SessionLockedError` |
| `read(id)` | 只读全部记录，不独占、不修补 |
| `delete(id)` | 删除会话；有 writer 时 `SessionLockedError` |
| `ids()` | 全部会话 id |
| `get_session(id)` | 一个会话的 `SessionSummary` |
| `list_sessions(cwd=, agent=, cursor=, limit=)` | 按 `updated_at`、`id` 降序分页；记录不合法的会话不列出；`limit` 不在 1..200 或游标非法时 `ValueError` |
| `subscribe(listener)` | 摘要变化的监听器：writer `sync`、`close` 与 `delete` 之后以 `session_id` 同步调用；返回取消函数 |

writer（`SessionWriter`，即 Agent 的 `MessageLog`）的 `append`、`append_compaction`、`append_prune`、`write` 是同步的；`sync` 把此前接收的记录持久化，`close` 持久化后释放独占，可以重复调用。

### 摘要

`SessionSummary(id, cwd, agent, title, run_status, usage, updated_at)` 与它的折叠（`Fold`）在 `ello_agent/session/summary.py`，三个实现共用：

| 字段 | 来源 |
| --- | --- |
| `cwd`、`agent` | 头记录 |
| `title` | 最后一条 `session.updated` |
| `run_status` | 最后一条运行记录：`run.started` 为 `running`，`run.ended` 为它的 `status`；没有运行时为 None |
| `usage` | 每条 assistant 消息 `add(usage, requests=1)`，每条 `outcome` 不是 retry 的 tool 消息 `tool_calls += 1`，每条 `compaction` 加 `checkpoint.usage`，每条带 `aborted_usage` 的 `run.ended` 加它（`requests += 1`）——与 [Engine 的用量](engine.md#用量)相同 |
| `updated_at` | 头记录的 `created_at` 与 `run.started`、`run.ended`、`session.updated` 的 `at` 中最晚的 |

**interrupted 在读取时推导**：最后一次运行有 `run.started` 而没有 `run.ended`、且本进程没有该会话的 writer 时，摘要的 `run_status` 为 `interrupted`。读取不写任何记录；修补记录仍由 `Session.resume` 写入（[Session](session.md)）。

游标是 `<updated_at 毫秒>:<id>` 的 urlsafe base64，三个实现格式相同。

### JsonlSessionStore（本机文件）

记录格式、文件位置、独占锁与取消语义见 [Session 的本机实现](session.md#jsonlsessionstore)。摘要是进程内缓存：

- 本进程打开的会话：writer 每写一条记录就折进该会话的 `Fold`，列表直接取它，不读文件；
- 其余会话：缓存键是文件的 `(长度, mtime_ns)`。列表时逐个 `stat`，键未变时取缓存，变了（进程启动后第一次、或文件被另一个实例修改）就在线程中重读该文件折叠。

代价是进程启动后的第一次列表要读一遍全部会话文件；之后只读变化过的文件。不写任何旁路索引文件。

### SqlSessionStore（`ello.store.sql`）

表：

| 表 | 列 | 说明 |
| --- | --- | --- |
| `session_records` | `session_id`、`seq`（联合主键）、`kind`、`data` | `data` 是整条记录的 JSON，与 JSONL 的一行相同 |
| `sessions` | `id`、`cwd`、`agent`、`title`、`run_status`、`usage`（JSON）、`updated_at`（毫秒） | 摘要；与对应记录在同一个事务中更新 |
| `session_queue` | `id`（自增，即接收顺序）、`session_id`、`input_id`（与 `session_id` 联合唯一）、`item` | 未交付的输入；不对 `sessions` 建外键，队列与会话可以在不同的库 |

writer 的写入是同步接口上的异步操作：每条记录排入一条有序的写任务链，一条记录一个事务（插入记录、upsert 摘要）；`sync`、`close` 等待链上全部写入完成（`shield`，调用方被取消时写入仍完成），写入失败在这里抛出，之后的记录不再写入（避免 seq 出现空洞）。因此 SQL 实现的记录在 sync 点之前不保证持久，而文件实现每条记录都 flush。独占只在本进程内（`SessionLockedError`）。本进程打开的会话，摘要取 writer 的折叠（库中的行可能还在写任务链上）。

## InputQueue

端口在 `ello/runtime/ports.py`，只保存未交付的输入：

| 方法 | 契约 |
| --- | --- |
| `enqueue(session_id, item)` | 持久化；同一 id 已在队列中且内容相同时返回 False，内容不同时 `ValueError` |
| `pending(session_id)` | 未交付的输入，按接收顺序 |
| `remove(session_id, ids)` | 移除已交付的输入；不在队列中的 id 忽略 |
| `withdraw(session_id)` | 移除并返回全部未交付的输入（`session.interrupt`） |
| `sessions_with_pending()` | 有未交付输入的会话（daemon 启动时打开它们） |
| `delete(session_id)` | 会话删除时清除它的队列 |

**交付**：ActiveSession 收到一条带 `input_id` 的 user 消息记录（Agent 已把这条输入写进会话）时，把它从队列移除；移除由一个后台任务串行执行，失败只记日志。打开会话时，`pending` 中已经出现在会话记录里的 id 只从队列移除、不再交付——这覆盖"写入记录之后、移除之前进程退出"的窗口。

**去重**：已交付输入的去重由会话记录负责：ActiveSession 记下记录中每个 `input_id` 的内容摘要，同 id 同内容的重发是幂等的空操作，同 id 不同内容是 `A0004`。

`FileInputQueue` 每个会话一个 `<root>/<session_id>.json`：未交付输入的列表，修改时写临时文件、fsync、原子替换，队列为空时删除文件。

## SQL 连接与迁移

`ello/store/sql/database.py` 的 `Database` 与 `migrate` 保持原有的连接与事务约定：

- 两个 `AsyncEngine`（`sqlite+aiosqlite:///<path>`）：写 engine `pool_size=1`、`begin` 时 `BEGIN IMMEDIATE`，进程内写事务串行；读 engine 在 WAL 快照上读。
- PRAGMA：`journal_mode=WAL`、`synchronous=FULL`（队列行是权威状态）、`foreign_keys=ON`、`busy_timeout=5000`。
- `migrate(path)` 同步执行：对同目录的 `migrate.lock` 取排他锁，以代码构造 Alembic 配置（`script_location = "ello.store.sql:migrations"`），升级到 head；库的版本比本程序新时 `ValueError`，消息以库路径开头。

迁移规则：

1. 表定义在 `ello/store/sql/schema.py`，共用一个带命名规则的 `metadata`。
2. 迁移文件 `versions/NNNN_<描述>.py`，历史一条直线；迁移脚本用字面的 `op.create_table(...)` 描述当时的结构，不导入 `schema.py`。
3. 测试断言空库升级到 head 后与 `schema.metadata` 无差异、只有一个 head、两个进程同时迁移不冲突。

2026-10 的重写从 `0001` 重新开始，库文件为 `state/sessions.sqlite`；旧的 `state/ello.sqlite`（投影库）不再读取，也不删除。

## 装配

`Profile.stores(paths) -> Stores(sessions, queue, close)`，在事件循环外调用（SQL 实现在这里同步迁移）。`Assembly` 持有它，`deps.store` 是 `stores.sessions`，Engine 使用 `stores.queue`，协议层的 `ServerContext.store` 提供会话列表与 `session.changed`；`Assembly.close` 调用 `stores.close`。

`tests/unit/packaging/test_boundaries.py` 断言 sqlalchemy、alembic、aiosqlite 只在 `ello/store/sql/` 中导入，本机 profile 装配后它们不在 `sys.modules` 中。

## 测试要点

- 契约（`tests/unit/storage/test_session_stores.py`、`test_queues.py`）：同一组测试以内存、文件、SQL 三种实现参数化运行——记录往返与 seq、独占、删除、摘要折叠、`running` 与读取时推导的 `interrupted`、排序与游标分页、过滤、非法参数、监听器（含抛异常的监听器与取消）；队列的去重、移除、撤回、按会话删除、图片往返。
- 文件实现：另一个实例写入后摘要缓存失效；不合法的文件不进列表；文件队列跨实例保留、清空后删除文件。
- SQL 实现：写入按序、sync 后可见；写入失败在 sync 与 close 抛出、链断后不再写入、会话仍被释放；迁移。
- Engine：交付后队列为空；写入记录之后、移除之前退出的输入重启后不再交付；已删除会话的队列在启动时清除；同 id 不同内容在交付之后仍被拒绝。

## 不做

- 投影与恢复扫描：摘要由记录派生，interrupted 在读取时推导。
- 多进程同时写同一个存储：本机由 daemon 实例锁排除；SQL 实现的跨进程独占等服务端部署有真实需求时再加。
- PostgreSQL 等其他介质：`SqlSessionStore` 目前只按 SQLite 测试（upsert 用 SQLite 方言）。
- 会话全文搜索与归档：没有调用方。
