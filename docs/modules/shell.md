# 服务与控制面

Ello 服务（`ello`）是单进程常驻守护服务（`ello serve`），运行在单一 `asyncio` 事件循环中。它以 `$ELLO_HOME/ello.db`（SQLite WAL）为控制面，把飞书消息、App HTTP 请求、定时器到期、分派任务/回执与审批结果统一写入 `events` 表；由 `Worker` 调度原生 Harness 或外部 Harness（`claude-code`、`antigravity`）执行，并经 `outbox` / `outbox_parts` 分片与幂等投递，同时以 HTTP API、长轮询 `GET /v1/changes` 与 SSE 流式输出 `GET /v1/sessions/{sid}/stream` 向客户端同步状态。

## 职责与边界

- **进程入口与单实例保护**（`serve.py`、`lock.py`）：CLI 子命令 `ello serve` / `ello token`、`flock` 排他实例锁、Bearer Token 原子持久化、Uvicorn 宿主与优雅/宽限停机；
- **控制面数据库与变更流**（`db/`、`repositories/`）：异步 SQLAlchemy 2.0（`sqlite+aiosqlite`）WAL 连接池、Alembic 自动化迁移、`UnitOfWork` 嵌套 `SAVEPOINT`、9 张强类型 ORM 表与内存 `EventBus` 变更广播；
- **事件入站与调度**（`inbox.py`、`worker.py`、`attachments.py`、`title.py`、`timezone.py`）：会话创建与路由、事件 XML 渲染、主助手通道/分派通道调度、合并窗口、运行中 `steer`、按落盘 JSONL 记录对账、自动标题与时区解析；
- **外发队列投递与流式输出**（`outbox.py`、`streams.py`）：分片持久化、去重窗口与 `uncertain` 保护、免打扰时段顺延、内存实时响应与慢消费者快照追赶；
- **崩溃恢复**（`recovery.py`）：重启时按 JSONL 落盘记录对账未完成任务、自动续跑、未交付事件退回与残留外部进程组回收；
- **HTTP/SSE 控制面接口**（`api/`）：基于 FastAPI + `sse-starlette` 按资源拆分 `api/v1/{sessions,activity,approvals,delegations,memory,system}.py`，提供 Pydantic 请求/响应契约、`Depends` Bearer 鉴权与停机写门禁、`RequestID`/`AccessLog`/`BodyLimit` 中间件，并经 `make openapi` 导出 `docs/openapi.json`。

不负责：

- 单会话 ReAct 循环、模型请求与 JSONL v3 记录读写实现（属于内核 `ello_agent`，见 [Session](session.md)）；
- 分派 Agent 定义、执行边界与外部 Harness 细节（见[分派与 Harness](delegation.md)）；
- 权限门禁规则与审批状态机细节（见[权限门禁与审批流](permissions.md)）；
- 连接器抽象与飞书、QQ 协议细节（见 [Connector](connector.md)、[飞书连接器](connectors/feishu.md) 与 [QQ 连接器](connectors/qq.md)）；
- 定时器与主动性策略细节（见[主动性与定时器](schedule.md)）。

## CLI 入口、实例锁与监听安全

### CLI 入口（`cli/serve.py`）

`ello` 入口基于 `typer` 提供以下子命令：

- `ello serve`：解析 `$ELLO_HOME`（`Paths.from_env().home.resolve()`），创建 `run/` 目录，先获取实例锁再通过 FastAPI `lifespan` 启动 Uvicorn 与 `Supervisor` 运行常驻服务。任一启动错误或核心循环致命异常输出到 stderr 并以退出码 `1` 结束。
- `ello token`：读取 `$ELLO_HOME/run/api.token` 并去除首尾空白打印到标准输出，供用户复制到远端 App。
- `ello db migrate`：执行控制面数据库 Alembic `upgrade head` 迁移。
- `ello config check`：加载并校验 `$ELLO_HOME/config.toml` 与监听安全策略。
- `ello doctor`：检查 `ELLO_HOME`、配置、实例锁状态、Token 文件权限、数据库连接、模型解析与 `rg` 可用性。

### 实例锁（`lock.py`）

`InstanceLock` 保证同一 `$ELLO_HOME` 在同一时刻只有一个 `ello serve` 实例运行：

- `acquire(paths.instance_lock)` 以 `O_RDWR | O_CREAT`（权限 `0o600`）打开 `$ELLO_HOME/run/serve.lock` 并执行非阻塞排他锁 `fcntl.flock(fd, LOCK_EX | LOCK_NB)`。锁已被持有时读取文件内持有者身份并抛出 `InstanceLockedError`（消息包含持有者 PID）。
- 加锁成功后**就地** `ftruncate(fd, 0)` 并 `pwrite` 写入 `LockHolder(pid, instance_id, started_at)` JSON，不使用临时文件加 `rename`（避免更换 inode 导致后续进程锁到新 inode）。
- 退出时 `release()` 解锁并关闭文件描述符，**不删除锁文件**；即使进程遭遇 `SIGKILL` 或 `os._exit`，内核会自动释放 `flock`，不会留下阻塞重启的脏锁文件。

### Bearer Token 与监听检查（`serve.py`）

- **非回环保护**：若 `api.host` 不是 `"localhost"` 且不是回环 IP，必须显式配置 `[api] allow_remote = true`，否则拒绝启动。
- **Token 来源优先级**：`token_file(paths.run / "api.token", os.getenv(api.token_env))` 按顺序取值：`api.token_env` 环境变量 > 已有非符号链接 `run/api.token` > 新生成的 32 字节 `secrets.token_urlsafe(32)`。要求为可打印 ASCII 且不含空白；若内容变更或权限宽于 `0600`，经同目录临时文件 `fsync` + `os.replace` 原子写入 `run/api.token`。
- **防泄漏登记**：启动后立即将生效 Token 加入 `assembly.credentials.values`，防止通过任何环境变量泄漏给工具或分派子进程。

## 控制面数据库 `ello.db`

`Database`（`db/uow.py`）通过 `sqlite+aiosqlite` 异步引擎启用 `PRAGMA journal_mode=WAL`、`PRAGMA foreign_keys=ON`、`PRAGMA busy_timeout=5000`，所有时间字段一律以 UTC 毫秒 ISO 8601 字符串（`YYYY-MM-DDTHH:MM:SS.mmmZ`）存储。

### Schema 迁移（Alembic）

表结构由 `ello/db/models.py` 的 SQLAlchemy 2.0 ORM 模型定义，启动时通过 `Database.init()` 幂等执行 `alembic upgrade head`（`ello/db/migrations/`）完成建表与演进，无手写建表 SQL 或手工版本迁移脚本。

### 9 张表职责（`db/models.py`）

| 表名 | 职责与核心约束 |
| --- | --- |
| `sessions` | 会话索引。记录 `id`（32 位小写十六进制）、`agent`、`harness`（`native \| claude-code \| antigravity`）、父子关系（`parent_id` 与 `parent_call_id` 约束同空或同非空）、`timer_id`、`title`（上限 80 字）、`cwd`、`harness_ref`、`raw_format`、`created_at`、`updated_at` |
| `routes` | 渠道当前会话指针（主键 `channel`，用于 `feishu`、`qq` 路由与 `/new` 切换） |
| `events` | 统一入站队列。`source` 取 `feishu \| qq \| app \| timer \| delegation \| approval`，以 `UNIQUE (source, external_id)` 做入库幂等；状态 `pending -> claimed -> done \| failed`，记录 `run_id`、`attempts`、`error` |
| `runs` | 每次执行记录。`id`（`uuid4().hex`）、`status`（`running \| completed \| failed \| cancelled \| interrupted`）、续跑计数 `attempt` 与来源 `resumed_from`、外部进程 `harness_pid`、`attended`（是否有用户消息等待）、`error_code`/`error_message`、`usage` JSON |
| `timers` | 持久化单次提醒（`followup`）与周期日程（`schedule`）。记录 `name`、`prompt`、`session_id`、`cron`、`timezone`、`next_fire_at`、`status`（`active \| paused \| done \| cancelled`）、`created_by`（`agent \| system`）、`last_fired_at`、`last_event_id`、`skipped` |
| `outbox` | 外发队列主表。`idem_key` 唯一约束；`kind` 取 `reply \| message \| proactive \| notice \| approval`；`status` 取 `pending \| sent \| uncertain \| dead \| cancelled`；记录免打扰时段 `not_before`、重试计数与 `carried_to` |
| `outbox_parts` | 外发队列分片表（主键 `(outbox_id, part)`）。逐片记录 `text`、`status`（`pending \| sending \| sent \| uncertain \| failed`）、首次尝试时间 `sending_at`、渠道回执 `external_id` 与 `sent_at` |
| `approvals` | 权限门禁审批记录。以 `UNIQUE (session_id, call_id)` 防重复创建，`approvals_answer_mid` 局部唯一索引防飞书重投；保存规范化 `arguments`、`args_hash`、`read_version`、`summary`、`status`（`pending \| allowed \| denied \| executing \| executed \| failed \| uncertain`）、`decided_via`、`result` |
| `changes` | 变更流水表（`seq INTEGER PRIMARY KEY AUTOINCREMENT`）。`entity` 取 `session \| run \| timer \| outbox \| approval \| memory \| models`，支撑 `GET /v1/changes` 长轮询 |

> 控制面共 8 张业务表加 1 张变更流水表 `changes`。所有写操作均经 `repositories/` 在 `Database.uow()` 异步工作单元内执行，同一协程内嵌套调用自动使用 `begin_nested()` `SAVEPOINT`。

### 显式变更追踪与 `EventBus` 唤醒

`UnitOfWork` 在同一数据库事务提交前将各仓储登记的实体变更（`session`、`run`、`outbox`、`timer`、`approval`、`memory`、`models`）批量写入 `changes` 表，并在**事务提交成功后**向内存 `EventBus` 发布 `ChangeEvent`，轮换唤醒信号以驱动 `GET /v1/changes` 长轮询与订阅者（若外层或内层 `SAVEPOINT` 回滚，则对应变更记录与广播均被丢弃）。

## 事件入站、渲染与 `Worker` 调度

### 事件写入与渲染（`inbox.py`、`attachments.py`、`timezone.py`）

- `Inbox.write(source, external_id, kind, session_id, payload)` 使用 `INSERT ... ON CONFLICT(source, external_id) DO NOTHING RETURNING id` 幂等入库；插入成功时同事务 `db.notify("session", session_id)` 并置位 `self.wake` 唤醒 `Worker`。
- **附件落盘**（`attachments.py`）：`save_attachment()` 剔除文件名中的路径分隔符与控制字符，截断至 100 字符且 UTF-8 字节数不超过 220，以独占模式 `"xb"` 写入 `$ELLO_HOME/workspace/inbox/<YYYYMMDD-HHMMSS>-<文件名>`，冲突时自动追加 `-1`、`-2`。
- **时区解析**（`timezone.py`）：`owner_zone(configured, etc)` 依次尝试 `config.timezone`、`TZ` 环境变量、`/etc/localtime` 符号链接指向的 `TZPATH` 相对路径、`/etc/timezone` 文本、以及按文件内容字节匹配 `TZif`（优先 `zone.tab` 地名）；均失败时记录 warning 并回退 `UTC`。
- **事件 XML 渲染**（`inbox.render()`）：每条事件渲染为带本地时间的 `<event>` 包裹块，作为一条 `UserInput`（幂等标识 `event:<id>`）：

```xml
<event kind="owner.message" channel="feishu" time="2026-11-25 10:30 +08:00 Wed" reply="expected">
...
</event>
```

  - `reply` 属性：仅 `owner.message` 为 `"expected"`，其余事件（`timer.due`、`delegation.task`、`delegation.done`、`approval.answered`）均为 `"not_expected"`；
  - `owner.message` 附带 `[file]` 路径行与飞书带入的主动消息 `[earlier message from you, ...]`；原生 Harness 将图片编码为 `image_part` 内容块，外部 Harness（`image_paths=True`）改为 `[image] <绝对路径>` 文本行；
  - `approval.answered` 联查 `approvals` 表填入状态与结果（`status == "failed"` 且无详情时补“执行失败。”）；
  - `timer.due`（`schedule` 类）附带 `[schedule] <name>` 与最近 3 条已发送主动消息 `[sent before, ...]`；
  - `delegation.done` 附带 `[delegation <call_id> <agent> <status>]` 及结果或错误信息。

### `Worker` 双通道调度、合并窗口与对账（`worker.py`、`title.py`）

`Worker.run()` 循环执行 `tick()`，统筹主助手通道与分派通道：

1. **运行中插话并入（`steer`）**：在 `tick()` 开头，对每个尚未结束的原生 Harness 任务（非停机态），调用 `claim(sid, rid)` 领取该会话新到达的 `pending` 事件，渲染后通过 `handle.steer(input)` 并入内核 `SteerQueue`，在下一轮模型请求前交付；若 `steer` 失败则跳过，留待收尾对账退回 `pending`。外部 Harness（`claude-code`、`antigravity`）不支持 `steer`，新事件保留至下一轮。
2. **双通道并发限制**：
   - **主助手通道**（`agent == 'ello'`，`parent_id IS NULL`）：全局同一时刻至多 1 个活跃任务；
   - **分派通道**（`agent != 'ello'`，`parent_id IS NOT NULL`）：活跃任务数上限为 `delegation.max_parallel`（默认 3），超出部分在 `events` 表排队等待。
3. **2 秒合并窗口**：空闲会话最早一条 `pending` 事件为 `owner.message` 时，等待 `merge_window_seconds - (now - created_at)`（默认 2 秒），满窗后一次 `claim(sid, rid)` 打包该会话全部 `pending` 事件启动单次任务。若这批事件中含 `owner.message`，将 `runs.attended` 置为 `1`。
4. **按落盘记录对账（`finish()`）**：任务结束时读取该会话的 JSONL 持久化记录集合 `seen = {r.data.input_id}`（不信赖内存队列）：
   - 凡 `event:<id>` 存在于 `seen`（或属于外部 Harness / 首轮即 `A0004` 模型配置错误等 `force=True` 路径）的已领取事件，随任务结局标为 `done` 或 `failed`；未出现在记录里的已领取事件自动退回 `pending` 并清空 `run_id`，交由下一轮调度；
   - 若记录文件损坏（`SessionInvalidError`），任务直接以 `B2007` 失败收尾；
   - 对已交付的 `delegation.task` 写回父会话 `delegation.done` 回执；
   - 对已交付的 `owner.message`，按来源渠道汇总最后一条 `reply_to`：任务成功且有非空 `final_text` 时写入外发队列 `kind="reply"`（`idem_key = run:<rid>:reply:<channel>`）；任务失败时写入 `kind="notice"` 错误提示（`idem_key = notice:<rid>:failed:<channel>`）。
5. **自动标题（`title.py`）**：会话 `title IS NULL` 且本次任务 `completed` 时，若存在首条 `owner.message`，在后台异步任务中调用 `auxiliary` 模型（`max_output_tokens=64`，超时 30 秒，不重试、不计入会话用量）基于首条消息前 1000 字生成 3–7 词标题，经 `normalize_title()` 规范化并截断至 80 字符后，执行 `UPDATE sessions SET title=? WHERE id=? AND title IS NULL`（避免覆盖用户手动改名）。

## 外发队列分片、去重窗口与流式输出

### `Outbox` 投递与 `uncertain` 保护（`outbox.py`）

- **拆片入库**：`Outbox.put()` 在单事务内按 `idem_key` 幂等插入 `outbox`，调用目标渠道 `sender.split(text)` 将文本拆成多个有序分片写入 `outbox_parts`（`part = 0, 1, ...`）。对无人等待的 `proactive` / `notice` 消息，若当前处于 `[quiet_hours]`，自动将 `not_before` 与 `next_attempt_at` 顺延至免打扰时段结束。
- **逐片顺序投递与去重窗口**：`Outbox.tick()` 选取一条到期的 `pending` 记录及其首个非 `sent` 分片：
  1. 若该分片状态已为 `sending` 且 `now - sending_at > sender.dedupe_window`（飞书默认 30 分钟，`AppSender` 为 `None`），说明无法继续依赖渠道幂等键防重，立即将该分片与整行 `outbox` 标记为 `uncertain` 停止自动重试；
  2. 否则先提交事务将分片置为 `sending`（保留首次 `sending_at`），再带分片幂等键（第 0 片为 `idem_key`，后续为 `idem_key#<part>`）调用 `sender.send(delivery)`；
  3. 投递成功置分片 `sent` 并记录 `external_id`；全部分片 `sent` 后整行转 `sent`；
  4. 投递失败时区分 `DeliveryError("rejected", retryable)` 与 `DeliveryError("unknown")`：按 `backoff_seconds`（默认 10s / 60s / 600s / 3600s）递增 `attempts` 退避；若达到 `max_attempts`（默认 5）或不可重试拒绝，曾有不确定尝试的转终态 `uncertain`，确认未发出的转终态 `dead`；
  5. 用户核对 `uncertain` 后可通过 `POST /v1/outbox/{oid}/resolve` 选择 `mark_sent`（标已发并继续后续分片）或 `resend`（清零重试状态并立即重发）。

### 实时响应流（`streams.py`）

`Drafts` 仅在当前原生模型请求期间按 `(kind, item_index)` 在内存中聚合 `text` / `reasoning` 增量，不持久化：

- `NativeRun` 将内核 `ModelStream`、`ModelRetrying`、`ModelCompleted` 分别转成 `delta`、`discard`、`end` 推给 `Drafts.publish()`；`retry` 与 `end` 会清空当前实时响应。
- 每个 SSE 订阅者拥有容量 256 的 `asyncio.Queue`：新订阅者加入时若存在进行中的实时响应，立刻收到一帧 `full` 全量快照；慢消费者队列满时丢弃积压旧帧并直接塞入最新 `full` 快照（或终结事件），避免背压拖慢模型流。

## 启动、模型热监测、崩溃恢复与停机

### `Shell.start()` 启动顺序（`shell.py`）

1. 在工作线程执行 `_probe_models()` 按 `(st_mtime_ns, st_size)` 探测配置来源文件并解析视图，回到主事件循环通过 `_apply_models(..., notify=False)` 完成首次装载；
2. `timers.ensure_dream(...)` 同步系统 `dream` 日程（配置错误仅记日志，不阻断启动）；
3. 若记忆已启用，调用 `assembly.memory.start()` 补跑上次停机未完成的后台记忆抽取；
4. 执行 `recover(worker, max_resumes)` 与 `approvals.recover()` 完成崩溃恢复；
5. 启动常驻协程：
   - 核心循环 `self.loops`：`worker.run`（固定索引 `0`）、`outbox.run`、`_monitor`（每 5 秒探测配置来源文件变化，内容变化时在主事件循环写 `db.notify("models", source)`）、`approvals.run(self._execute_approval)`；
   - 外部接收器 `self.receivers`：已注册渠道的 `source.run(inbox)` 与 `timers.run`。

### 崩溃恢复（`recovery.py`）

重启时扫描全部 `runs.status = 'running'` 的记录并先清理 7 天前的 `changes` 流水：

1. **残留外部进程回收**：对外部 Harness（`claude-code`、`antigravity`）任务，先调用 `stop_orphan()` 核验 `ELLO_RUN_ID` 与进程组身份后终止可能残留的子进程组（详见[分派与 Harness](delegation.md#残留进程组回收harnessprocesspy)）。
2. **已落盘结束对账**：读取会话 JSONL 记录，若已存在该 `run_id` 的非 `interrupted` `RunEndedRecord`（进程在写完 JSONL 后、更新数据库前崩溃），直接补调 `worker.finish()` 收尾，不续跑。
3. **打断与续跑决策**：将旧任务置 `interrupted`，逐条核对名下 `claimed` 事件的 `event:<id>` 是否已落盘：
   - **可安全续跑**（事件已落盘、未超 `recovery.max_resumes`，且若是外部 Harness 须已有 `harness_ref` 且无未落盘事件）：创建 `attempt + 1` 的新续跑任务（`resumed_from = old_rid`），改挂已交付事件并保留 `attended`，事务结束后以 `resume=True` 提示模型先核查可能已执行的工具调用再继续；
   - **未交付且安全**：递增 `events.attempts` 退回 `pending` 并清空 `run_id` 交后续正常调度（超出上限则置 `failed`）；
   - **不可续接 / 外部 `unsafe` / 记录损坏**：事件置 `failed`；分派任务向父会话发 `B2201` 失败回执，非分派任务向外发队列写 `notice` 告知用户上次任务被打断；
   - 事务末尾兜底扫描所有游离 `claimed` 事件（其 `run_id` 已非 `running`）按上限退回 `pending` 或置 `failed`。
4. **审批恢复**：`approvals.recover()` 将崩溃时处于 `executing` 的审批置为 `uncertain` 并回写 `approval.answered` 事件。

### 停机与宽限期设计（`cli/serve.py`、`core/supervisor.py`、`services/shell.py`）

收到 `SIGTERM`/`SIGINT`（或致命核心循环退出触发 `server.should_exit = True`）时，FastAPI `lifespan` 退出阶段调用 `shell.close()`，按以下隔离步骤收尾：

1. 调用 `shell.drain()`：取消 `Supervisor` 中的 `receiver` 分组（`timers` 与渠道入站源），置 `worker.stopping = True`（HTTP `Gate` 立即对所有非 `GET`/`HEAD` 返回 `503 B2011`）；
2. 调用 `await shell.worker.stop_external(timeout=recovery.shutdown_grace_seconds)`：先取消并等待全部外部 Harness 进程组退出，超时后按已知 `harness_pid` 强杀残留进程组；
3. 在 `recovery.shutdown_grace_seconds`（默认 10 秒）内等待 `worker` 任务自然结束当前原生任务；
4. 若宽限期满仍有原生任务未完成，记录告警并经 `supervisor.stop()` 取消剩余后台任务与自动标题任务；
5. 依次隔离执行 `memory.drain(5)` 持久化未完成抽取、`assembly.close()` 导出剩余 Trace、`db.close()` 关闭数据库连接池，最后由 CLI `finally` 释放 `InstanceLock`。

## HTTP API `/v1/*` 契约

### 公共规范

- **鉴权与停写门禁**（`api/deps.py`）：除 `OPTIONS` 预检外，每个请求必须携带 `Authorization: Bearer <token>`，使用 `hmac.compare_digest` 常量时间校验；无 `Authorization` 头返回 `401 A0005`，无效 Token 返回 `401 A0009`。停机态下所有非 `GET`/`HEAD` 请求返回 `503 B2011`。
- **中间件**（`api/middleware.py`）：`CORSMiddleware`（`api.cors_origins`）、`RequestIDMiddleware`（绑定 `request_id` 日志上下文并回传 `X-Request-ID`）、`AccessLogMiddleware`（记录方法、路径、状态码与耗时）、`BodyLimitMiddleware`（限制请求体最大 25 MB，超限返回 `413 A0004`）。
- **统一错误体**（`api/errors.py`）：`{"error": {"code": "<码>", "message": "<文案>", "details": {}}}`；参数校验失败返回 `400 A0004`，未捕获异常记录 `logger.exception` 并返回 `500 A0001`。
- **游标分页**（`api/pagination.py`）：列表接口（`/v1/sessions`、`/v1/runs`、`/v1/timers`、`/v1/outbox`、`/v1/approvals`、`/v1/dream/runs`）支持 `cursor`（严格 `validate=True` Base64 URL-safe 编码）与 `limit`（默认 50，上限 200），返回 `{items, next_cursor}`。
- **OpenAPI 3.1**：通过 `make openapi`（`python/scripts/export_openapi.py`）导出至 `docs/openapi.json`。

### 完整端点一览

#### 健康、模型与变化长轮询（`api/v1/system.py`、`api/v1/activity.py`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/health` | 返回 `status`（`ok \| degraded`）、`version`、`started_at`、`timezone`、`connectors`（`feishu`、`qq`）、`counts`（`running_runs`、`pending_events`、`outbox_pending`、`outbox_dead`、`outbox_uncertain`、`approvals_pending`）、`quiet_hours`（`active`、`until`）、`model_source`（`source`、`ok`、`error`、`primary`）。以下任一条件成立即 `degraded`：配置来源不可用、`outbox_dead > 0`、`outbox_uncertain > 0`、飞书或 QQ 已启用但未连接 |
| `GET /v1/models` | 返回当前模型目录视图 `{source, path, ok, error, primary, auxiliary, models}`，绝不包含 API Key |
| `GET /v1/changes` | 长轮询接口。参数 `after`（默认 0）、`wait`（0–25 秒，默认 25）。当 `after` 越界或早于已被清理的最旧 `seq` 时返回 `reset: true`；有新变更时最多取 500 条按 `(entity, entity_id)` 去重保留最新 `seq` 返回（`entity='run'` 附带 `session_id`；含 `entity='models'` 模型热变更通知）；超时无变化返回空数组 |

#### 会话、消息、记录与 SSE 流（`api/v1/sessions.py`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/sessions` | 会话列表。支持筛选 `parent`（默认 `"root"` 查根会话，传父会话 ID 查子会话）、`timer`、`agent`，按 `(updated_at DESC, id DESC)` 分页。每项包含 `timer_name`、`is_system_timer`、`is_feishu_current`、`running_run_id`、`last_run_status`、`child_count`、`running_child_count`（不暴露 `harness_ref`）。其中 `last_run_status` 通过 `COALESCE` 计算：若子会话无 `runs` 行但存在 `kind='delegation.task' AND status='done' AND run_id IS NULL` 的排队撤销事件，直接返回 `"cancelled"` |
| `POST /v1/sessions` | 新建主助手会话，可选 `title`（1–80 字符），返回 `201` 与会话视图 |
| `GET /v1/sessions/{sid}` | 获取单会话视图，不存在返回 `404 B2001` |
| `PATCH /v1/sessions/{sid}` | 修改会话标题（`title` 1–80 字符）；子会话只读返回 `403 A0006` |
| `POST /v1/sessions/{sid}/messages` | 向已有会话发消息（`client_id` 须为 UUID，至少含非空 `text`、`images` 或 `files` 之一）。子会话返回 `403 A0006`。按 `client_id` 细粒度加锁去重（不阻塞跨会话并发附件写盘），图片经 `sniff_image_type` 与 `MAX_IMAGE_BYTES` 校验后落盘 `workspace/inbox/`，返回 `202 {event_id, duplicate}` |
| `POST /v1/sessions/new-message` | 原子创建主助手会话并写入首条消息，返回 `202 {event_id, duplicate, session}` |
| `GET /v1/events/{eid}` | 查询 App 发送的 `owner.message` 事件状态 `{event_id, client_id, session_id, kind, status, run_id, error}`，不存在返回 `404 A0007` |
| `GET /v1/sessions/{sid}/records` | 分页读取 JSONL v3 记录（参数 `after`、`before`、`limit` 默认 200 上限 1000），返回 `{records, first_seq, last_seq, has_more_before, has_more_after}`。内联 `input_image` 替换为 `{type: "input_image", image_ref: "<seq>:<index>"}`；`meta.input_id` 为 `event:<id>` 时自动补查并附加 `meta.event` |
| `GET /v1/sessions/{sid}/images/{seq}/{index}` | 按 `image_ref` 解码并返回原始二进制图片与 `Content-Type` |
| `GET /v1/sessions/{sid}/stream` | 基于 `sse-starlette` 的 SSE 流式输出（`text/event-stream`，附 `X-Accel-Buffering: no` 与 `Cache-Control: no-cache`）。帧事件类型：`delta`、`full`、`discard`、`end`；每 15 秒发送保活心跳 |
| `GET /v1/sessions/{sid}/outbox` | 按 `id` 升序返回该会话的全部外发队列记录及 `parts` |
| `POST /v1/outbox/{oid}/resolve` | 核对 `uncertain` 外发队列行，请求体 `{"action": "mark_sent" \| "resend"}`；非 `uncertain` 返回 `409 A0006`，不存在返回 `404 A0007` |

#### 任务、定时器、审批与跨会话外发队列（`api/v1/activity.py`、`api/v1/approvals.py`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/runs` | 分页查询任务记录，支持 `status`、`session` 筛选，附带 `session_title`、`trigger_kinds`、`attended`、`usage` |
| `POST /v1/runs/{rid}/cancel` | 取消指定任务；已结束返回 `409 A0006`，不存在返回 `404 A0007` |
| `GET /v1/timers` | 分页查询定时器，支持多状态 `status`（逗号分隔或重复参数）与 `kind`（`followup \| schedule`）筛选，附带本地时间 `next_fire_local` |
| `PATCH /v1/timers/{tid}` | 暂停或恢复定时器（请求体 `{"status": "paused" \| "active"}`）；状态冲突返回 `409 A0006` |
| `DELETE /v1/timers/{tid}` | 取消定时器（行不删除，状态置 `cancelled`）；系统日程 `dream` 返回 `409 A0006` |
| `GET /v1/outbox` | 跨会话外发队列分页视图，支持 `kind`、`status` 筛选 |
| `GET /v1/approvals` | 审批分页列表，支持 `status` 或 `exclude_status`（如 `exclude_status=pending`）筛选，附带 `session_title` |
| `POST /v1/approvals/{aid}` | 批复待审批记录（请求体 `{"decision": "allow" \| "deny"}`）；已处理返回 `409 B2013`，不存在返回 `404 A0007` |

#### 分派与角色（`api/v1/delegations.py`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/agents` | 列出全部已加载 Agent 定义（含 `origin: "builtin" \| "user"`、`path`、`resolved_model`） |
| `GET /v1/sessions/{sid}/raw` | 按 `after` / `limit`（默认 200 上限 1000）分页读取外部 Harness 子会话的 `.raw.jsonl` 原始输出；无原始记录返回 `404 A0007` |
| `POST /v1/sessions/{sid}/cancel` | 取消会话当前任务（不清除排队事件），返回 `{cancelled: bool}` |

#### 记忆、用户指令与 Dream 摘要（`api/v1/memory.py`）

| 方法与路径 | 说明 |
| --- | --- |
| `GET /v1/memory` | 列出记忆 topic 与损坏文件 `problems`；记忆关闭时返回 `409 B2306` |
| `GET / PUT / DELETE /v1/memory/{name}` | 读、写、删单条记忆 topic；写与删均强制校验 `expected_revision` 乐观锁，冲突返回 `409 B2302`，非法字段或超限返回 `400 B2303` / `B2304`；删除成功返回 `204` |
| `GET /v1/instructions` | 读取 `$ELLO_HOME/AGENTS.md` 与 `ELLO.md` 文本及 `revision`（SHA-256 前 12 位）；使用 `O_RDONLY \| O_NOFOLLOW \| O_NONBLOCK` + `S_ISREG` 拒绝符号链接 |
| `PUT /v1/instructions/{name}` | 更新 `agents_md` 或 `ello_md`；在锁内校验 `expected_revision`（冲突返回 `409 B2302`），经临时文件 `fsync` + `os.replace` 原子写入并调用 `db.notify("memory", key)` |
| `GET /v1/dream/runs` | 服务端聚合返回 Dream 系统日程会话的运行摘要与记忆写入/删除列表（`writes`、`deletes`） |
