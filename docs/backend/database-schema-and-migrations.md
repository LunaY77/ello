# 数据库结构（41 张表）、SQLite WAL 双池与迁移机制

本篇说明控制面 SQLite 数据库 `ello.db` 的纯 Go `ncruces/go-sqlite3/gormlite` 显式读写双池设计、单引号词法脱敏 Dialector、非重入 `WriteTx` 与 `change_events` 单调序 Outbox 原子广播、单文件规范迁移 `00001_init.sql` **全部 41 张表 × 11 个业务域完整清单**与核心 ER 图，以及 `goose/v3` 与 `gorm/gen` 工程规范。核心源码位于 `server/biz/dal/`、`server/biz/dal/migrations/00001_init.sql` 与 `server/cmd/gen/`。关联阅读：[系统总览](../architecture/overview.md) · [控制面架构](control-plane.md) · [实时流与 WebSocket 协议](realtime-streaming-protocols.md) · [轨迹日志与上下文压缩](../kernel/journal-and-compaction.md)。

---

## 1. 纯 Go SQLite WAL 显式读写双池与脱敏 Dialector

如果在单进程高并发 Go 服务里让所有读写协程共用同一个 SQLite `*sql.DB` 连接池，会立刻触发两类典型故障：
1. **读升级写死锁（`SQLITE_BUSY`）**：两个默认 `DEFERRED` 事务先并发拿到读快照，随后同时尝试执行 `UPDATE` 升级为写锁时，SQLite 为防死锁会无视 `busy_timeout` 直接使其中一方立刻报错失败；
2. **写事务阻塞只读查询或误用连接**：未加限制的多写连接会在 Go 连接池外剧烈争抢锁，而误在读路径执行写语句又缺乏数据库内核级防呆。

`server/biz/dal/init.go` 采用零 CGO 的 **`github.com/ncruces/go-sqlite3/gormlite`**（`CGO_ENABLED=0`），禁用隐式切库的 `dbresolver`，在物理层显式构造 `WriterDB` 与 `ReaderDB`（合称 `dal.DBPair`）：

| 物理池 | 连接池容量约束 | DSN 与 PRAGMA 参数 | 职责与内核级保证 |
| :--- | :---: | :--- | :--- |
| **`WriterDB`**<br>(`WriterQuery`) | **`MaxOpenConns = 1`**<br>`MaxIdleConns = 1`<br>（`configs.Validate()` 强校验 `!= 1` 拒绝启动） | `journal_mode(WAL)`、**`_txlock=immediate`**、`busy_timeout(5000)`、`synchronous(NORMAL)`、`foreign_keys(ON)`、`cache_size(-64000)`、`temp_store(MEMORY)` | 串行承接全进程唯一写通道；`_txlock=immediate` 使事务开启瞬间即执行 `BEGIN IMMEDIATE` 拿写锁，从根源消灭读升级死锁 |
| **`ReaderDB`**<br>(`ReaderQuery`) | 默认 **`MaxOpenConns = 4`**<br>（可配 `>= 1`） | **`query_only(ON)`**、`busy_timeout(5000)`、`foreign_keys(ON)`、`cache_size(-64000)`、`temp_store(MEMORY)` | 基于 WAL 多版本快照免锁并发读取，与正在提交的写事务互不阻塞；任何误发到 `ReaderDB` 的写 SQL 均被 SQLite 内核直接拦截拒绝 |

三项底层安全细节：
- **单引号 SQL 词法脱敏包装（`sqliteDialector`）**：GORM SQLite 默认在 `Explain()` 拼装慢查询日志时可能混用引号；`biz/dal` 自定义包装 `sqliteDialector` 强制用标准 SQL 单引号 `'...'` 包裹所有绑定字符串字面量，配合 `server/pkg/logger/gorm.go` 的 `scrubSQLStringLiterals` 词法扫描器，可在慢查询或错误 SQL 日志中**100% 擦除单引号参数值（`'[REDACTED]'`），同时完整保留双引号包裹的 `"table"."column"` 表名与列名**供排障分析。
- **URI 特殊字符转义**：`formatSQLiteURI` 对磁盘路径中的 `%`、`?`、`#` 严格做百分号编码，防止特殊目录名截断 DSN 参数导致 `foreign_keys(ON)` 或 `query_only(ON)` 静默失效。
- **并行单测内存库隔离**：传入 `:memory:` 时自动生成进程内递增的独立 `memdb` VFS 名称（如 `/memdb_1`），保证同一 `DBPair` 内部读写双池共享同一内存库，而并行跑的数百个单测之间零串扰。

---

## 2. 非重入 `WriteTx` 与 `change_events` 单调序 Outbox

若业务代码先提交 SQLite 事务、释放锁后再异步向 SSE 总线发通知，两个并发事务极易出现“数据库里事务 101 先提交、SSE 流里事件 102 却先到达前端”的乱序覆盖，导致前端乐观锁 `revision` 倒退。

`DBPair.WriteTx` 通过外层互斥锁 `writePublishMu` 将 **「业务表变更 + `change_events` 同事务写入 + 提交后按 `seq` 同步广播」** 绑定为原子有序管线：

```mermaid
sequenceDiagram
    autonumber
    participant Svc as 业务域 Service
    participant Pair as dal.DBPair (writePublishMu)
    participant Writer as WriterDB (MaxOpenConns=1)
    participant Bus as realtime.GlobalEventBus

    Svc->>Pair: WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error))
    Pair->>Pair: writePublishMu.Lock() 锁定提交与发布全局顺序
    Pair->>Writer: BEGIN IMMEDIATE (绑定 ctx)
    Svc->>Writer: 仅使用入参 tx 读写业务表，返回 []OutboxEvent
    loop 遍历每个 OutboxEvent (created | updated | deleted | state_changed)
        Pair->>Writer: INSERT INTO change_events 分配单调自增 seq
    end
    Pair->>Writer: COMMIT
    opt 事务耗时 > slow_tx_warn_ms (默认 100ms)
        Pair->>Pair: 记录结构化告警日志 event_name="db_slow_transaction"
    end
    loop 按本次提交的 change_events.seq 严格升序
        Pair->>Bus: 持有 writePublishMu 同步调用 onCommittedChange(event)
        Note over Bus: 设备删除先跨全通道 4401 踢线，再脱敏推入 1024 帧内存环
    end
    Pair->>Pair: writePublishMu.Unlock()
```

**四条事务纪律**：
1. **严格非重入**：`WriterDB` 只有 1 条物理连接且外层持有不可重入的 `writePublishMu`，`WriteTx` 回调内部必须**仅通过入参 `tx *query.Query`** 操作数据库；回调内再次调用 `db.WriteTx` 会立即自锁直至 `ctx` 超时。
2. **提交后钩子禁反向写库**：`onCommittedChange` 在 `writePublishMu` 锁内同步执行以锁死 `seq` 广播顺序，只允许向内存环形缓冲投递事件，严禁反向开启写事务。
3. **`100ms` 纯内存 + SQL 边界**：严禁在 `WriteTx` 内发起网络请求、调用大模型、等待子进程退出或拷贝大文件；所有慢速 IO 必须在事务外完成。
4. **UTC 时间比较统一走 `dal.ParseISO`**：库内时间统一存毫秒级 UTC ISO-8601（`2006-01-02T15:04:05.000Z`），与不带毫秒的外部 RFC3339 字符串比大小时必须经 `dal.ParseISO` 转为 `time.Time`（ASCII 字典序中 `'Z' > '.'`，裸字符串比较会判反）。

---

## 3. 宏观核心 ER 图与全部 41 张表 × 11 个业务域真值清单

控制库由唯一规范迁移文件 **`server/biz/dal/migrations/00001_init.sql`** 定义（`CREATE TABLE` **41 张**，`DROP TABLE` **41 张**，完全对称）。全部业务实体主键采用 `server/pkg/constants/` 定义的 **32 种带前缀时间排序 Crockford Base32 大写 ULID**（如 `bot_`、`sess_`、`witem_`、`sdsp_`、`ewait_`）。各领域完整状态机请单向查阅对应的 `docs/features/01..13-*.md`。

### 3.1 控制库宏观核心实体关系图

```mermaid
erDiagram
    bot_folders ||--o{ bots : "folder_id (SET NULL)"
    bots ||--o{ bot_projects : "bot_id (CASCADE)"
    projects ||--o{ bot_projects : "project_id (CASCADE)"
    projects ||--o{ worktrees : "project_id (CASCADE)"
    worktrees ||--o{ worktree_leases : "worktree_id (CASCADE)"
    worktrees ||--o{ code_comments : "worktree_id (CASCADE)"

    bots ||--o{ sessions : "bot_id (RESTRICT · 单活 home)"
    sessions ||--o{ session_nodes : "session_id (CASCADE · JSONL 偏移)"
    sessions ||--o{ session_rewinds : "session_id (CASCADE)"
    sessions ||--o{ session_harness_threads : "session_id (CASCADE)"
    sessions ||--o{ runs : "session_id (CASCADE · 单活局部唯一)"
    sessions ||--o{ run_queue_items : "session_id (CASCADE)"
    sessions ||--o{ inbox_items : "session_id (CASCADE)"

    bots ||--o{ work_items : "owner_bot_id (RESTRICT · 严格扁平)"
    work_items ||--o{ work_item_comments : "item_id (CASCADE)"
    work_items ||--o{ work_item_links : "item_id (CASCADE)"
    work_items ||--o{ work_item_shares : "item_id (CASCADE)"

    sessions ||--o{ delegation_tasks : "coordinator_session_id (CASCADE)"
    delegation_tasks ||--o{ delegation_dispatches : "task_id (CASCADE · active_dispatch_id 围栏)"
    bots ||--o{ bot_messages : "from_bot_id / to_bot_id (RESTRICT)"
    bot_messages ||--o{ mailbox_deliveries : "message_id (CASCADE)"
    bots ||--o{ event_waits : "target_bot_id (CASCADE)"

    bots ||--o{ automations : "bot_id (CASCADE)"
    automations ||--o{ automation_runs : "automation_id (CASCADE)"
    connectors ||--o{ connector_whitelist : "connector_id (CASCADE)"
    connectors ||--o{ connector_bot_acl : "connector_id (CASCADE)"
    connectors ||--o{ connector_routes : "connector_id (CASCADE)"
    connectors ||--o{ connector_audit_logs : "connector_id (SET NULL)"
    connectors ||--o{ outbox_items : "connector_id (CASCADE)"

    browser_profiles ||--o{ browser_tabs : "profile_id (CASCADE)"
    paired_devices ||--o{ pairing_sessions : "consumed_by_device_id (SET NULL)"
```

### 3.2 全部 41 张表分域完整清单（精确对齐 `00001_init.sql`）

#### 域 1：Bot 与文件夹域（2 张表 · 详见 [04 Bot 生命周期与概览](../features/04-bots-lifecycle-offer-and-overview.md)）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 1 | `bot_folders` | `id` (`bfld_`) | `name` (1..64), `position`, `revision` | 无 | `idx_bot_folders_position`；`length(trim(name)) BETWEEN 1 AND 64` |
| 2 | `bots` | `id` (`bot_`) | `name`, `name_key`, `role`, `avatar_ref`, `enabled`, `paused`, `muted`, `archived_at`, `default_harness_id`, `default_model`, `fallback_model`, `default_effort`, `default_fast`, `default_permission_mode`, `computer_target`, `who_can_ask`, `allowed_skills_json`, `mem_tidy_config_json`, `notify_prefs_json`, `soul_revision`, `folder_id`, `revision` | `folder_id -> bot_folders(id) SET NULL` | **局部唯一** `uq_bots_active_name_key (name_key) WHERE archived_at IS NULL`；`default_permission_mode`: `inherit\|ask\|accept_edits\|smart_auto\|full_access`；`who_can_ask`: `owner_only\|whitelist\|any_connector_peer` |

#### 域 2：工作区与 Git 工作树域（4 张表 · 详见 [08 分屏工作台、代码与终端](../features/08-workbench-code-and-terminal.md)）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 3 | `projects` | `id` (`proj_`) | `name`, `root_path`, `host_id` (`local`), `is_git_repo`, `nested_repos_json`, `default_branch`, `repo_remote`, `default_bot_id`, `archived_at`, `gh_account_json`, `revision` | `default_bot_id -> bots(id) SET NULL` | **局部唯一** `uq_projects_active_root_path (root_path) WHERE archived_at IS NULL` |
| 4 | `bot_projects` | `(bot_id, project_id)` | `bot_id`, `project_id`, `access_role`, `created_at` | `bot_id -> bots(id) CASCADE`；`project_id -> projects(id) CASCADE` | `idx_bot_projects_project`；`access_role`: `member\|readonly` |
| 5 | `worktrees` | `id` (`wt_`) | `project_id`, `repo_rel_path`, `path`, `branch`, `base_branch`, `is_primary`, `owner_bot_id`, `parent_worktree_id`, `display_name`, `kanban_status`, `sleep_state`, `notes_md`, `linked_refs_json`, `revision` | `project_id -> projects(id) CASCADE`；`owner_bot_id -> bots(id) SET NULL`；`parent_worktree_id -> worktrees(id) SET NULL` | `UNIQUE (project_id, path)`；**局部唯一** `uq_worktrees_primary_per_repo (project_id, repo_rel_path) WHERE is_primary = 1`；`kanban_status`: `todo\|in_progress\|in_review\|done`；`sleep_state`: `active\|sleeping` |
| 6 | `retired_worktree_names` | `(project_id, dir_basename)` | `project_id`, `dir_basename`, `retired_at` | `project_id -> projects(id) CASCADE` | 防止新建子工作树重用已回收的目录名引起路径残留混淆 |

#### 域 3：会话、DAG 节点与执行调度域（8 张表 · 详见 [05 会话、输入器与上下文](../features/05-sessions-composer-and-context.md)）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 7 | `sessions` | `id` (`sess_`) | `session_kind`, `bot_id`, `project_id`, `worktree_id`, `harness_id`, `harness_ref`, `harness_ref_stale`, `parent_session_id`, `forked_from_session_id`, `forked_at_node_id`, `active_head_node_id`, `latest_seq`, `last_read_seq`, `title`, `pinned`, `muted`, `archived_at`, `model_override`, `effort_override`, `fast_override`, `permission_mode_override`, `context_tokens`, `context_window`, `context_breakdown_json`, `last_message_preview`, `origin_bot_id`, `origin_automation_id`, `revision` | `bot_id -> bots(id) RESTRICT`；`project_id`/`worktree_id`/`parent_session_id`/`forked_from_session_id`/`origin_bot_id`/`origin_automation_id` 均为 `SET NULL` | **局部唯一** `uq_sessions_bot_home (bot_id) WHERE session_kind = 'home' AND archived_at IS NULL`；`session_kind`: `home\|project\|btw\|delegation\|automation` |
| 8 | `session_nodes` | `node_id` (`nd_`) | `session_id`, `parent_node_id`, `seq`, `kind`, `role`, `reply_to_node_id`, `run_id`, `input_id`, `git_checkpoint_ref`, `has_file_changes`, `byte_offset`, `byte_length`, `token_estimate`, `is_on_active_branch` | `session_id -> sessions(id) CASCADE`；`parent_node_id`/`reply_to_node_id`/`run_id` `SET NULL` | `UNIQUE (session_id, seq)`；`idx_nodes_session_active_seq`；支撑 `.v4.jsonl` `ReadAt` O(k) 随机读取 |
| 9 | `session_rewinds` | `rewind_id` (`rw_`) | `session_id`, `prev_head_node_id`, `new_head_node_id`, `prev_harness_ref`, `discarded_count`, `prefill_text`, `git_checkpoint_ref`, `restored_at` | `session_id -> sessions(id) CASCADE` | `idx_rewinds_session (session_id, created_at DESC)` |
| 10 | `session_harness_threads` | `(session_id, harness_id)` | `session_id`, `harness_id`, `native_ref`, `synced_up_to_node_id`, `updated_at` | `session_id -> sessions(id) CASCADE` | 记录各外部引擎原生线程 ID 与已同步节点锚点 |
| 11 | `runs` | `id` (`run_`) | `session_id`, `bot_id`, `harness_id`, `status`, `trigger_kind`, `priority`, `harness_pid`, `trace_id`, `parent_span_id`, `usage_json`, `cost_usd_est`, `cache_savings_usd_est`, `error_code`, `error_message`, `dispatch_id` | `session_id -> sessions(id) CASCADE`；`bot_id -> bots(id) RESTRICT`；`dispatch_id -> delegation_dispatches(id) SET NULL` | **局部唯一** `uq_runs_one_active_per_session (session_id) WHERE status IN ('running','waiting_for_user','waiting_for_peer')`；`status` 8 态；`trigger_kind` 8 态 |
| 12 | `run_queue_items` | `id` (`rq_`) | `session_id`, `delivery_mode`, `status`, `input_id`, `payload_json`, `position`, `trigger_kind`, `priority`, `dispatch_id`, `traceparent`, `tracestate` | `session_id -> sessions(id) CASCADE`；`dispatch_id -> delegation_dispatches(id) SET NULL` | `UNIQUE (input_id)`；`delivery_mode`: `auto\|steer\|queue`；`status`: `queued\|steering\|injected\|consumed\|cancelled` |
| 13 | `memory_tidy_runs` | `id` (`mtr_`) | `bot_id`, `session_id`, `status`, `snapshot_dir`, `sessions_scanned`, `changes_count`, `diff_summary_json`, `duration_ms`, `undone_at` | `bot_id -> bots(id) CASCADE`；`session_id -> sessions(id) SET NULL` | `idx_memory_tidy_bot`；`status`: `running\|completed\|failed\|undone`（详见 [11 两层记忆与整理](../features/11-layered-memory-soul-and-tidying.md)） |
| 14 | `code_comments` | `id` (`cmt_`) | `session_id`, `project_id`, `worktree_id`, `file_path`, `commit_sha`, `start_line`, `end_line`, `side`, `body`, `status`, `revision` | `session_id` / `project_id` / `worktree_id` 均为 `CASCADE` | `side`: `file\|new\|old`；`status`: `open\|sent\|resolved` |

#### 域 4：统一审批收件箱域（1 张表 · 详见 [07 权限与统一审批](../features/07-permissions-and-unified-approvals.md)）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 15 | `inbox_items` | `id` (`inb_`) | `kind`, `state`, `bot_id`, `session_id`, `run_id`, `call_id`, `title`, `summary`, `payload_json`, `args_hash`, `resolution_json`, `decided_via`, `expires_at`, `revision` | `bot_id -> bots(id) CASCADE`；`session_id -> sessions(id) CASCADE`；`run_id -> runs(id) SET NULL` | **9 种 `kind`**：`cmd\|choice\|fail\|memory_candidate\|browser_handoff\|browser_write\|computer_foreground\|soul_edit\|bot_offer`；**8 种 `state`**：`pending` + 7 终态 |

#### 域 5：委派、扁平工作项、邮箱与事件等待域（10 张表 · 详见 [06 工作项](../features/06-work-items-decisions-and-deck.md) · [10 邮箱、委派与等待](../features/10-mailbox-delegation-and-waits.md)）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 16 | `delegation_tasks` | `id` (`stask_`) | `swarm_id`, `coordinator_session_id`, `title`, `spec_json`, `status`, `active_dispatch_id`, `assigned_bot_id`, `assigned_session_id`, `worktree_id`, `result_json`, `origin_bot_id`, `work_item_id`, `max_attempts` (`3`), `depth` (`1`), `revision` | `coordinator_session_id` `CASCADE`；`active_dispatch_id -> delegation_dispatches(id) SET NULL DEFERRABLE INITIALLY DEFERRED`；其余 `SET NULL` | `status` 6 态：`pending\|running\|blocked\|completed\|failed\|cancelled`；通过 `active_dispatch_id` 实施单写围栏（无跨任务阻塞依赖列） |
| 17 | `delegation_dispatches` | `id` (`sdsp_`) | `task_id`, `run_id`, `session_id`, `bot_id`, `attempt`, `status`, `traceparent`, `tracestate`, `progress_note` | `task_id -> delegation_tasks(id) CASCADE`；`session_id -> sessions(id) CASCADE`；`bot_id -> bots(id) RESTRICT`；`run_id` `SET NULL` | `UNIQUE (task_id, attempt)`；`status` 5 态：`running\|completed\|failed\|stale\|cancelled` |
| 18 | `work_items` | `id` (`witem_`) | `owner_bot_id`, `origin_bot_id`, `project_id`, `worktree_id`, `session_id`, `swarm_task_id`, `title`, `description`, `done_means`, `status`, `waiting_note`, `priority`, `source_session_id`, `source_node_id`, `revision` | `owner_bot_id -> bots(id) RESTRICT`；其余全部关联键 `SET NULL` | **严格扁平结构**（无父子层级列）；**6 态 `status`**：`planned\|in_progress\|needs_you\|waiting\|done\|cancelled`；`priority`: `p0..p3` |
| 19 | `work_item_comments` | `id` (`wicmt_`) | `item_id`, `author_kind`, `author_bot_id`, `body`, `attachments_json`, `kind`, `ask_json`, `progress_json`, `reply_to_comment_id`, `reply_to_question`, `source_session_id`, `source_node_id`, `source_run_id` | `item_id -> work_items(id) CASCADE`；其余 `SET NULL` | `author_kind`: `user\|bot\|system`；**5 种 `kind`**：`comment\|ask\|answer\|status_change\|progress` |
| 20 | `work_item_links` | `id` (`wilnk_`) | `item_id`, `link_kind`, `target_ref`, `inbox_item_id`, `label` | `item_id -> work_items(id) CASCADE`；`inbox_item_id -> inbox_items(id) SET NULL` | `uq_work_item_links_item_kind_target (item_id, link_kind, target_ref)`；**8 种 `link_kind`**：`session\|inbox_item\|swarm_task\|swarm_dispatch\|github_pr\|github_issue\|browser_tab\|url` |
| 21 | `work_item_shares` | `(item_id, bot_id)` | `item_id`, `bot_id`, `access_level`, `granted_by_bot_id` | `item_id` & `bot_id` `CASCADE`；`granted_by_bot_id` `SET NULL` | `access_level`: `read\|write` |
| 22 | `worktree_leases` | `(worktree_id, holder_key)` | `worktree_id`, `holder_key`, `holder_dispatch_id`, `holder_session_id`, `mode`, `acquired_at`, `expires_at` | `worktree_id -> worktrees(id) CASCADE`；其余 `SET NULL` | **局部唯一** `idx_worktree_leases_exclusive (worktree_id) WHERE mode = 'exclusive'`；`mode`: `exclusive\|shared_readonly` |
| 23 | `bot_messages` | `id` (`bmsg_`) | `from_session_id`, `from_bot_id`, `to_session_id`, `to_bot_id`, `thread_id`, `reply_to_msg_id`, `kind`, `payload_json`, `status`, `dispatch_id`, `traceparent`, `tracestate`, `queued_at`, `delivered_at`, `consumed_at`, `hop_count`, `awaits_answer` | `from_bot_id` / `to_bot_id` `RESTRICT`；其余 `SET NULL` | **6 种 `kind`**：`task\|question\|reply\|broadcast\|handoff\|status`；**4 态 `status`**：`pending\|delivered\|consumed\|expired` |
| 24 | `mailbox_deliveries` | `(session_id, message_id)` | `session_id`, `message_id`, `operation_id`, `delivered_at` | `session_id` & `message_id` `CASCADE` | 按目标会话投递幂等去重表 |
| 25 | `event_waits` | `id` (`ewait_`) | `target_bot_id`, `target_session_id`, `work_item_id`, `wait_kind`, `match_ref_id`, `event_filter_json`, `deadline_at`, `prompt_note`, `state`, `outcome_json`, `traceparent`, `tracestate` | `target_bot_id -> bots(id) CASCADE`；其余 `SET NULL` | **局部索引** `idx_event_waits_active_match (state, wait_kind, match_ref_id) WHERE state = 'active'`（无 `cancel_on` 列，由 `ResolveMatchingInTx` 同事务提前结算）；**4 种 `wait_kind`**：`delegate_settled\|mail_reply\|timer\|external_event`；**4 态 `state`**：`active\|resolved_by_event\|timed_out\|cancelled` |

#### 域 6：外部连接器与可靠出站投递域（6 张表 · 详见 [12 自动化、watch-pr 与连接器](../features/12-automations-watch-pr-and-connectors.md)）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 26 | `connectors` | `id` (`conn_`) | `kind`, `name`, `mark`, `enabled`, `transport_mode`, `endpoint`, `app_id`, `secret_ref`, `config_json`, `default_bot_id`, `connection_state`, `last_error`, `revision` | `default_bot_id -> bots(id) SET NULL` | **局部唯一** `uq_connectors_singleton_github (kind) WHERE kind = 'github'`；`connection_state`: `connected\|connecting\|disconnected\|error` |
| 27 | `connector_whitelist` | `(connector_id, peer_id)` | `connector_id`, `peer_id`, `peer_kind` (`dm`), `display_name`, `note` | `connector_id -> connectors(id) CASCADE` | 入站对端白名单 |
| 28 | `connector_bot_acl` | `(connector_id, bot_id)` | `connector_id`, `bot_id` | `connector_id` & `bot_id` `CASCADE` | 控制哪些 Bot 可通过该连接器收发消息 |
| 29 | `connector_routes` | `(connector_id, peer_id, bot_id)` | `connector_id`, `peer_id`, `bot_id`, `active_session_id`, `updated_at` | `connector_id` / `bot_id` / `active_session_id` 均为 `CASCADE` | 外部会话到内部 `sessions` 的粘性路由表 |
| 30 | `connector_audit_logs` | `id` (`caud_`) | `connector_id`, `connector_kind`, `bot_id`, `bot_name`, `session_id`, `run_id`, `operation`, `target_ref`, `outcome`, `detail`, `created_at` | `connector_id -> connectors(id) SET NULL` | 4 条时间/Bot/类型结果复合索引；`outcome`: `allowed\|denied\|error` |
| 31 | `outbox_items` | `id` (`obx_`) | `connector_id`, `peer_id`, `session_id`, `run_id`, `kind`, `idem_key`, `payload_json`, `status`, `attempts`, `last_error`, `next_retry_at` | `connector_id -> connectors(id) CASCADE`；`session_id`/`run_id` `SET NULL` | `UNIQUE (idem_key)`；`kind`: `reply\|proactive\|inbox_prompt\|automation`；**6 态 `status`**：`pending\|sending\|sent\|uncertain\|dead\|cancelled` |

#### 域 7：自动化规则与运行记录域（2 张表 · 详见 [12 自动化、watch-pr 与连接器](../features/12-automations-watch-pr-and-connectors.md)）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 32 | `automations` | `id` (`auto_`) | `name`, `bot_id`, `project_id`, `worktree_id`, `trigger_kind`, `schedule_expr`, `timezone`, `overlap_policy`, `precheck_cmd`, `precheck_timeout_s`, `prompt`, `delivery_policy`, `target_connector_id`, `target_peer_id`, `enabled`, `next_fire_at`, `last_run_id`, `last_run_at`, `last_status`, `once`, `deadline_at`, `work_item_id`, `revision` | `bot_id -> bots(id) CASCADE`；其余外键 `SET NULL` | 局部索引 `idx_automations_next_fire (enabled, next_fire_at) WHERE enabled = 1`；`trigger_kind`: `cron\|interval\|event\|manual`；`overlap_policy`: `skip\|queue\|parallel`；`delivery_policy`: `always\|on_non_empty\|on_alert\|never` |
| 33 | `automation_runs` | `id` (`arun_`) | `automation_id`, `session_id`, `run_id`, `trigger_source`, `status`, `precheck_exit`, `precheck_output`, `delivery_status`, `delivery_reason`, `output_summary`, `duration_ms`, `error_code` | `automation_id -> automations(id) CASCADE`；`session_id`/`run_id` `SET NULL` | `trigger_source`: `schedule\|manual\|event`；`status`: `queued\|prechecking\|skipped_precheck\|running\|completed\|failed` |

#### 域 8：网页预览板域（2 张表 · 详见 [09 网页预览板与外部自动化技能](../features/09-web-preview-and-external-automation-skills.md)）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 34 | `browser_profiles` | `id` (`bprof_`) | `name`, `scope_kind`, `owner_id`, `partition_key`, `created_at` | 无 | `UNIQUE (partition_key)`；`scope_kind`: `global\|project\|bot` |
| 35 | `browser_tabs` | `id` (`btab_`) | `session_id`, `project_id`, `profile_id`, `url`, `title`, `host_kind`, `is_pinned`, `last_active_at` | `session_id -> sessions(id) CASCADE`；`profile_id -> browser_profiles(id) CASCADE`；`project_id` `SET NULL` | `idx_browser_tabs_session`；`host_kind`: `desktop\|headless` |

#### 域 9：GitHub 对象快照域（1 张表 · 详见 [12 自动化、watch-pr 与连接器](../features/12-automations-watch-pr-and-connectors.md)）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 36 | `github_object_snapshots` | `id` (`ghs_`) | `host`, `owner`, `repo`, `kind`, `number`, `title`, `url`, `state`, `mergeable`, `ci_status`, `ci_summary`, `unresolved_threads`, `head_sha`, `base_branch`, `etag`, `synced_at` | 无 | `UNIQUE (host, owner, repo, kind, number)`；`kind`: `pr\|issue`；`state`: `draft\|open\|merged\|closed`；`ci_status`: `passed\|failed\|pending\|neutral` |

#### 域 10：设备配对与鉴权域（2 张表 · 详见 [01 启动配对与多机](../features/01-startup-pairing-and-multihost.md)）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 37 | `paired_devices` | `id` (`dev_`) | `name`, `role`, `scopes_json`, `token_hash`, `token_prefix`, `platform`, `public_key`, `host_id`, `last_seen_at`, `revoked_at`, `last_ip` | 无 | `role`: `ui_client\|execution_node`；`platform`: `macos\|windows\|linux\|android\|web` |
| 38 | `pairing_sessions` | `id` (`pair_`) | `code_hash`, `role`, `label`, `scopes_json`, `transport_hint`, `expires_at`, `consumed_at`, `consumed_by_device_id` | `consumed_by_device_id -> paired_devices(id) SET NULL` | `UNIQUE (code_hash)`；`role`: `ui_client\|execution_node`；`transport_hint`: `direct\|relay` |

#### 域 11：系统基础设施域（3 张表）
| # | 表名 | 主键 / 前缀 | 核心字段 | 外键策略（`ON DELETE`） | 局部唯一 / 关键索引与 `CHECK` 枚举 |
| :-: | :--- | :--- | :--- | :--- | :--- |
| 39 | `change_events` | `seq` (`INTEGER AUTOINCREMENT`) | `entity`, `action`, `entity_id`, `scope_json`, `revision`, `patch_json`, `created_at` | 无 | `idx_change_events_created_at`；`action`: `created\|updated\|deleted\|state_changed` |
| 40 | `idempotency_keys` | `idem_key` | `method`, `route`, `request_hash`, `status_code`, `response_json`, `created_at`, `expires_at` | 无 | `idx_idempotency_keys_expires (expires_at)` |
| 41 | `app_settings` | `key` | `value_json`, `revision`, `updated_at` | 无 | 跨端同步全局偏好（免打扰、默认引擎、默认权限模式等） |

---

## 4. 内核级局部唯一约束、外键级联策略与迁移规范

### 4.1 下沉至 SQLite 内核的五道防并发竞态防线

1. **单会话单活跃 Run 保证（`uq_runs_one_active_per_session`）**：仅对 `status IN ('running','waiting_for_user','waiting_for_peer')` 建立局部唯一索引，既允许后续新消息以 `queued` 状态入库排队，又在存储引擎层彻底杜绝同一会话并发跑起两个 Run。
2. **单 Bot 唯一未归档主会话（`uq_sessions_bot_home`）**：`WHERE session_kind = 'home' AND archived_at IS NULL` 保证每个 Bot 同时最多只有一条活跃主对话，归档旧主会话与建新主会话在同一个 `WriteTx` 内原子完成。
3. **软删实体名称与路径可复用（`uq_bots_active_name_key` / `uq_projects_active_root_path`）**：局部唯一索引限定 `WHERE archived_at IS NULL`，归档旧 Bot 或旧项目后无需物理抹除历史审计关联即可重新注册同名实体。
4. **独占工作树租约与委派单写围栏（`idx_worktree_leases_exclusive` & `active_dispatch_id`）**：`worktree_leases` 对 `WHERE mode = 'exclusive'` 建局部唯一索引阻断双写工作树；`delegation_tasks.active_dispatch_id` 采用 `DEFERRABLE INITIALLY DEFERRED` 外键指向当前唯一有效派发，被超时取代的旧会话回写时核对失败立即返回 `409`。
5. **事件等待同事务提前结算（`idx_event_waits_active_match`）**：当委派完结或邮件收到回复时，`ResolveMatchingInTx` 在业务提交的同一个 `WriteTx` 内按 `(state='active', wait_kind, match_ref_id)` 将等待单原子流转为 `resolved_by_event`，使 `deadline_at` 定时器到期扫描自然跳过，从根源消除“事件唤醒 + 超时唤醒”双触发。

### 4.2 `goose/v3` 迁移、`gorm/gen` 生成规程与在线备份

- **嵌入式迁移与 `gorm/gen` 同步**：`server/biz/dal/migrations/00001_init.sql` 通过 `//go:embed *.sql` 编入二进制。演进表结构时，同步更新 `00001_init.sql`（或递增双向迁移脚本）与手工维护的 `server/biz/dal/model/*.go`（注册进 `model.AllModels()`），随后运行 `bash server/script/gen_dal.sh`（调用 `server/cmd/gen` 生成 `server/biz/dal/query/` 下 41 个表级 `*.gen.go` 与 1 个 `gen.go`，共 42 个生成 `.go` 文件，严禁手改生成物），并用 `cd server && CGO_ENABLED=0 go test -race -count=1 ./biz/dal/...` 验证 `MigrateUp -> VerifyForeignKeys -> MigrateDown -> MigrateUp` 对称无损。
- **运行期 WAL 热备份铁律**：运行期间最新提交页可能尚未 Checkpoint 回主库文件，**严禁直接 `cp ello.db`**；在线备份必须执行 `sqlite3 ~/.ello/ello.db ".backup '/path/to/ello-backup.db'"`。

---

## 5. 关键工程取舍

1. **物理分离 `WriterDB(1)` + `ReaderDB(4)` 显式双池，对比单连接池或 `gorm/plugin/dbresolver`**：
   - **备选路线**：使用单一 `MaxOpenConns=8` 连接池，或借助 ORM 插件按 SQL 动词自动路由读写。
   - **当前取舍**：单连接池在 SQLite WAL 下必现读升级写 `SQLITE_BUSY` 死锁；而隐式读写路由插件在事务边界或 `RETURNING` 语句上常出现路由歧义。直接把 `db.ReaderQuery` 与 `db.WriteTx` 分成两个显式 Go API 入口，配合 `query_only=1` 与 `_txlock=immediate`，在编译期与内核期同时锁死读写边界。
2. **同事务写入 `change_events` 表 + `writePublishMu` 锁内广播，对比内存异步发布或轮询查表**：
   - **备选路线**：业务提交事务后直接往 Go Channel 异步扔一条事件，或起后台协程每 100ms 轮询数据库最新变更。
   - **当前取舍**：纯内存异步发送在进程崩溃或断线重连时无法通过 `GET /v1/events/changes?after=<seq>` 做游标追平，且高并发下提交顺序与入队顺序可能倒挂；定时轮询则会平白增加 `100ms` 界面延迟与空闲磁盘唤醒。在单写连接锁内一步完成落盘与内存环投递，兼顾了 0ms 实时推送与断线精确回放。
