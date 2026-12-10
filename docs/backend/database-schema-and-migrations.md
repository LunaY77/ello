# 数据库 Schema（36 表）、SQLite WAL 写锁与 Alembic 迁移

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/core/database.py`、`models/`（`base.py`、`enums.py` 及 11 个领域模型文件）、`migrations/`（`env.py`、`versions/0001..0004`）
> - **关键数据表 / API**：36 张正式表 + 28 种带前缀 ULID 主键；内部写事务统一经 `Database.write()`（`UnitOfWork`）并原子写入 `change_events`
> - **不可违反的边界**：严禁在 `Database.write()` 事务块内做网络请求、子进程调用或长时间 `await`（触发 100ms 慢事务守卫）；删群绝不删 Bot，删带子项的 WorkItem 受外键 `RESTRICT` 保护；任何表结构变更必须通过 Alembic 迁移脚本完成，严禁手改线上表结构
> - **核心验证命令**：`cd python && uv run pytest tests/unit/core/test_core_database.py tests/unit/core/test_uow_concurrency.py tests/unit/models/test_orm_models_and_migrations.py -q`

---

## 1. SQLite WAL 读写分离与慢事务守卫

**防什么事故**：SQLite 在默认日志模式下，一旦多个异步协程同时发起写事务，很容易报 `database is locked (SQLITE_BUSY)`；更隐蔽的线上事故是某个开发者在写事务里 `await` 了一个 HTTP 请求，把整个进程的 SQLite 写锁捏在手里几秒钟，导致所有并发请求雪崩超时。

`Database`（`ello/core/database.py`）通过四重机制消除这两类事故：
1. **写路径真 `BEGIN IMMEDIATE` + 进程内串行锁**：所有写操作统一进入 `async with db.write() as uow:`，先在 Python 层获取 `self._tx_lock`（`asyncio.Lock`）排队，再向 SQLite 显式发送 `BEGIN IMMEDIATE` 抢占写锁（配置 `busy_timeout = 5000ms` 兜底跨进程偶发竞争），彻底消灭升级死锁。
2. **读路径免锁快照读**：WAL 模式下读连接与写连接完全分离，所有查询走免锁快照读，不会被并发写阻塞，也不会阻塞 SSE 推送。
3. **100ms 慢事务守卫（`DEFAULT_SLOW_TX_THRESHOLD_MS = 100.0`）**：每次写事务提交后用单调时钟核算持锁耗时，超过 `100ms` 立即打印结构化慢事务告警并累加 `_slow_tx_count`；在严格测试模式（`strict_slow_tx=True`）下直接抛 **`SlowTransactionError`**。
   - **铁律**：写事务块内只允许纯内存计算和 SQL 读写，**严禁在 `with db.write()` 里 `await` 模型 API、子进程、磁盘大文件 IO 或等待外部回调**。
4. **嵌套保存点支持**：`UnitOfWork.fork()` / `merge()` 支持嵌套 `SAVEPOINT`，子事务回滚时不会把未提交的变更事件污染到外层事务。

### `UnitOfWork.track()` 与 `change_events` 原子发布

**防什么事故**：如果业务代码先往内存 EventBus 广播“消息已创建”，然后数据库提交失败回滚，前端就会看到一条刷新后凭空消失的幽灵数据；反之如果先提交再异步写日志，崩溃时又会丢增量事件。

`UnitOfWork` 把“业务表变更”和“增量变更日志”绑在同一个 SQLite 事务里：
- 业务仓储在修改表后调用 `uow.track(entity, action, entity_id, scope=..., revision=..., patch=...)`；
- 事务 `COMMIT` 前，`uow.flush_changes()` 把所有登记项批量插入 `change_events` 表并拿回单调自增 `seq`；
- **只有 SQLite `COMMIT` 真正成功后**，`Database` 才调用 `self.event_bus.publish(uow.pending_events)` 唤醒后台 `db-change-bridge` 推给 `RealtimeHub`。

---

## 2. 36 张正式表完整清单与 28 种 ULID 主键

全仓采用带稳定前缀的 26 位 Crockford Base32 时间排序 ULID（`generate_id(prefix)`，`ello/models/enums.py`），天然按创建时间字典序递增，既防暴露自增整数 ID 又利于键集分页。时间戳统一为毫秒级 UTC ISO 8601（`...Z`）。表前缀 `kb_*`、`canvas_*` 预留给后续版本。

### 36 张表分域总览

| 分域 | ORM 文件 | 表名 | 主键前缀 / 键形态 | 核心职责 |
| :--- | :--- | :--- | :--- | :--- |
| **Bot 与记忆 (3)** | `models/bot.py` | `bots` | `bot_` | Bot 身份、默认 Harness/模型、权限模式、`who_can_ask` |
| | | `bot_projects` | `(bot_id, project_id)` | Bot 与 Project 的访问授权（`member`/`readonly`） |
| | | `memory_tidy_runs` | `mtr_` | 记忆整理任务记录（`running`/`completed`/`failed`/`undone`） |
| **多 Bot 群聊 (3)** | `models/bot_group.py` | `bot_groups` | `bgrp_` | 群主表、`reply_policy`、静音/未读、乐观锁 `revision` |
| | | `bot_group_members` | `(group_id, bot_id)` | 有序群成员（`position` 升序） |
| | | `bot_group_messages` | `bgmsg_` | 群消息与路由策略快照（`pending`/`streaming`/`completed`/`failed`） |
| **工作区与评审 (3)** | `models/workspace.py` | `projects` | `proj_` | 逻辑代码仓库元数据 |
| | | `worktrees` | `wt_` | 隔离 Git Worktree、看板态与 `sleep_state` |
| | | `code_comments` | `cmt_` | 行级代码评审批注（`side`/`status`） |
| **会话与运行 (6)** | `models/session.py` | `sessions` | `sess_` | 会话元数据（`home`/`project`/`btw`/`delegation`/`workflow`） |
| | | `session_nodes` | `nd_` | DAG 对话树节点索引 |
| | | `session_rewinds` | `rw_` | 对话回退与检查点恢复审计记录 |
| | | `session_harness_threads` | `(session_id, harness_id)` | 多 Harness 原生线程句柄与 `last_synced_seq` |
| | | `runs` | `run_` | 单次执行记录、状态机、用量统计与 `trace_id` |
| | | `run_queue_items` | `rq_` | 运行中排队/转向消息（`auto`/`steer`/`queue`） |
| **统一收件箱 (1)** | `models/inbox.py` | `inbox_items` | `inb_` | 7 类人类介入待办唯一真源与 `args_hash` |
| **工作项与依赖 (4)** | `models/work_item.py` | `work_items` | `witem_` | 跨 Bot 工作项树（深度 `1..3`）、状态机与乐观锁 |
| | | `work_item_comments` | `wicmt_` | 工作项进展/决策评论 |
| | | `work_item_links` | `wilnk_` | 8 类资源关联（含强外键 `inbox_item_id`） |
| | | `item_dependencies` | `(item_id, depends_on_item_id)` | 工作项 DAG 依赖边（防自环与有向环） |
| **Swarm 与邮箱 (3)** | `models/swarm.py` | `swarm_tasks` | `stask_` | Swarm 任务及权威 Fencing `active_dispatch_id` |
| | | `swarm_dispatches` | `sdsp_` | 单次派发尝试（`running`/`completed`/`failed`/`stale`/`cancelled`） |
| | | `bot_messages` | `bmsg_` | 持久化 Bot 邮箱（6 类消息，线程前缀 `mthd_`） |
| **工作流自动化 (2)** | `models/workflow.py` | `workflows` | `wf_` | 定时/事件工作流定义、`precheck_cmd` 与重叠策略 |
| | | `workflow_runs` | `wfr_` | 工作流单次执行历史与投递状态 |
| **外部渠道 (5)** | `models/connector.py` | `connectors` | `conn_` | 连接器实例（仅存 `secret_ref`，严禁明文） |
| | | `connector_whitelist` | `(connector_id, peer_id)` | 入站联系人白名单 |
| | | `connector_bot_acl` | `(connector_id, peer_id, bot_id)` | 联系人对特定 Bot 的访问控制列表 |
| | | `connector_routes` | `(connector_id, peer_id, bot_id)` | 外部联系人到控制面会话的路由映射 |
| | | `outbox_items` | `obx_` | 可靠出站重试队列（分片、幂等键与退避时间） |
| **浏览器控制 (3)** | `models/browser.py` | `browser_profiles` | `bprof_` | 持久化浏览器配置档（`global`/`project`/`bot`） |
| | | `browser_tabs` | `btab_` | 标签页元数据与宿主归属 |
| | | `page_annotations` | `pann_` | 页面视觉批注（强制 `payload_json["anchor"]`） |
| **系统基础设施 (3)** | `models/system.py` | `change_events` | 自增 `seq` | 权威增量变更日志（支撑 Global SSE 与 `/events/changes`） |
| | | `idempotency_keys` | 复合幂等键 | `Idempotency-Key` 响应缓存与冲突校验 |
| | | `app_settings` | `key` | 运行期持久化应用配置键值 |

> 注：除上表 26 个实体主键前缀外，还有逻辑分组前缀 `swarm_`（Swarm 协作组 ID）与 `mthd_`（Bot 邮箱会话线索 ID），合计共 **28 种**标准 ULID 前缀（全部定义于 `ello/models/enums.py`）。

---

## 3. 核心表关系图（分域 `erDiagram`）

### 3.1 核心协作域（Bot、工作区、会话、工作项、Swarm 与收件箱）

```mermaid
erDiagram
    bots ||--o{ bot_projects : "授权项目"
    projects ||--o{ bot_projects : "被授权"
    projects ||--o{ worktrees : "隔离目录"
    bots ||--o{ sessions : "主执行 Bot"
    worktrees ||--o{ sessions : "工作目录"
    sessions ||--o{ runs : "单活运行"
    sessions ||--o{ session_nodes : "DAG 节点"
    sessions ||--o{ session_harness_threads : "跨引擎线程"
    sessions ||--o{ run_queue_items : "排队/转向"
    sessions ||--o{ inbox_items : "挂起审批"

    bots ||--o{ bot_group_members : "加入群聊"
    bot_groups ||--o{ bot_group_members : "有序成员"
    bot_groups ||--o{ bot_group_messages : "群消息"

    bots ||--o{ work_items : "owner_bot_id"
    work_items ||--o{ work_items : "parent_item_id(深<=3)"
    work_items ||--o{ work_item_comments : "进展评论"
    work_items ||--o{ work_item_links : "资源关联"
    inbox_items ||--o{ work_item_links : "只读审批投影"
    work_items ||--o{ item_dependencies : "DAG 依赖边"

    swarm_tasks ||--o{ swarm_dispatches : "Fencing 派发"
    swarm_tasks ||--o{ work_items : "可选关联"
    bots ||--o{ bot_messages : "收发邮箱"
```

### 3.2 外部渠道、工作流、浏览器与系统基础设施域

```mermaid
erDiagram
    connectors ||--o{ connector_whitelist : "联系人白名单"
    connectors ||--o{ connector_bot_acl : "Bot 级 ACL"
    connectors ||--o{ connector_routes : "会话路由"
    connectors ||--o{ outbox_items : "可靠出站重试"

    workflows ||--o{ workflow_runs : "执行历史"
    bots ||--o{ workflows : "执行 Bot"

    browser_profiles ||--o{ browser_tabs : "所属配置档"
    browser_tabs ||--o{ page_annotations : "页面批注"

    change_events {
        int seq PK
        text entity
        text action
        text entity_id
    }
    idempotency_keys {
        text key PK
        text request_hash
        text expires_at
    }
    app_settings {
        text key PK
        text value_json
    }
```

---

## 4. 关键约束、部分唯一索引与防错设计

- **`runs` 单活部分唯一索引（`models/session.py`）**：`sqlite_where=text("status IN ('running', 'waiting_for_user', 'waiting_for_peer')")` 强制同一个 `session_id` 在数据库层最多只能有 1 条活跃 Run，即使应用层出现并发竞态也不会在同一个会话里跑出两个打架的 Run。
- **`sessions` 单 Home 会话部分唯一索引**：`sqlite_where=text("session_kind = 'home' AND archived_at IS NULL")` 保证每个 Bot 最多只有一个未归档的 Home 会话。
- **`swarm_dispatches` 尝试序号唯一**：`UniqueConstraint("task_id", "attempt")` 配合 `swarm_tasks.active_dispatch_id` 防止陈旧派发回写覆盖。
- **`item_dependencies` 防自环约束**：`CHECK (item_id <> depends_on_item_id)` + 服务层 `BEGIN IMMEDIATE` 事务内有界环检测。
- **`idempotency_keys` 冲突判定**：相同 `Idempotency-Key` 携带完全一致请求哈希时重放缓存响应；载荷哈希不同直接返回 `409 IDEMPOTENCY_CONFLICT`。
- **审慎的外键级联策略**：
  - `work_items.parent_item_id` 与 `owner_bot_id` 使用 `ON DELETE RESTRICT`，防止误删父项或 Bot 导致子工作项悬空；
  - `bot_groups` 删除仅级联 `bot_group_members` 与 `bot_group_messages`，绝不触碰 `bots`；
  - `work_item_links.inbox_item_id` 与 `bot_groups.reply_policy_bot_id` 使用 `ON DELETE SET NULL`，删目标时优雅降级不破坏主记录。

---

## 5. Alembic 迁移规范与 WAL 在线备份避坑

- **迁移位置与自动升级**：迁移脚本位于 `python/packages/ello/src/ello/migrations/versions/`（`0001_initial.py` 至 `0004_be_wave3_bot_groups.py`）。`AppRuntime.start()` 在初始化数据库时自动在同步连接上执行 `run_alembic_upgrade()` 升至 `head`。
- **编写新迁移的 3 条铁律**：
  1. SQLite 不支持原生 `ALTER COLUMN`，改列/加约束必须使用 Alembic `batch_alter_table()`；
  2. 每次新增迁移后必须运行 `tests/unit/models/test_orm_models_and_migrations.py`，确保 ORM Metadata 与从空库 `upgrade head` 得到的 Schema 100% 一致；
  3. 严禁修改已合并的历史迁移文件。
- **WAL 在线备份坑点**：SQLite 开启 WAL 后，热数据暂存在 `ello.db-wal` 和 `ello.db-shm` 两个伴生文件中。**绝对不要在服务运行时直接 `cp ello.db` 做备份**（会丢掉未 checkpoint 的最新提交，甚至得到损坏库）。正确做法是使用 `sqlite3 ello.db ".backup '/path/to/backup.db'"` 或停服后再复制主库与 `-wal`/`-shm`。
