# 数据库 Schema（44 张控制表）、SQLite WAL 双池与 `goose` 迁移

本篇定义控制面 SQLite 数据库 `ello.db` 的纯 Go WAL 显式读写双池架构、`WriteTx` 不可重入事务与 `SetOnCommittedChange` 有序事件广播协议、全部 **44 张表**的分域职责与约束不变量，以及 `goose` 嵌入式迁移与 `gorm/gen` 代码生成规范。源码位于 `server/biz/dal/`、`server/biz/dal/migrations/` 与 `server/cmd/gen/`。关联阅读：[系统总览](../architecture/overview.md) · [控制面架构](./control-plane.md) · [实时流与 WS 协议](./realtime-streaming-protocols.md) · [JSONL v4 日志与压缩](../kernel/journal-and-compaction.md)。

---

## 1. 纯 Go SQLite WAL 显式读写双池（`dal.DBPair`）

在单进程高并发协程场景下，若多个读写操作共用同一个 `*sql.DB` 连接池：一方面两个读升级写事务同时争抢锁会立即触发无法通过 `busy_timeout` 自愈的 `SQLITE_BUSY` 升级死锁；另一方面慢查询或未隔离的写连接会互相阻塞。`server/biz/dal/` 基于零 CGo 的 **`ncruces/go-sqlite3/gormlite`**（`CGO_ENABLED=0`），在物理连接层显式拆分为 `WriterDB` 与 `ReaderDB`（严禁使用隐式切库的 `gorm.io/plugin/dbresolver`）：

| 物理连接池 | `MaxOpenConns` / `MaxIdleConns` | 核心连接 DSN 与 PRAGMA 参数 | 并发行为与职责 |
| :--- | :---: | :--- | :--- |
| **`WriterDB`** | **`1` / `1`**（严格单写连接） | `_pragma=journal_mode(WAL)`、`_txlock=immediate`、`_pragma=busy_timeout(5000)`、`_pragma=synchronous(NORMAL)`、`_pragma=foreign_keys(ON)`、`_pragma=cache_size(-64000)`、`_pragma=temp_store(MEMORY)` | 承接全进程所有写事务；`_txlock=immediate` 保证事务开启瞬间即拿写锁，彻底消灭读升级死锁 |
| **`ReaderDB`** | **`4` / `4`**（支持 YAML 调整 `>= 1`） | `_pragma=query_only(ON)`、`_pragma=busy_timeout(5000)`、`_pragma=foreign_keys(ON)`、`_pragma=cache_size(-64000)`、`_pragma=temp_store(MEMORY)` | 承接所有只读查询（`db.ReaderQuery.*`）；基于 WAL 多版本快照免锁并发读取，与活跃写事务互不阻塞；误走 `ReaderDB` 执行写 SQL 会被 SQLite 内核直接拦截报错 |

底层连接安全细节：
- **SQLite URI 保留字符编码**：`formatSQLiteURI` 对磁盘路径中的 `%`、`?`、`#` 严格执行百分号转义（`%25`、`%3F`、`%23`），防止特殊目录名截断 DSN 查询参数导致 `foreign_keys(ON)` 或 `query_only(ON)` 静默失效；
- **并行单测命名内存库隔离**：当路径传入 `:memory:` 时，自动分配进程内单调递增的独立 `memdb` VFS 名称（如 `/memdb_1`），使同一 `DBPair` 的 `WriterDB` 与 `ReaderDB` 共享同一内存库，而多个并行单测实例之间物理完全隔离；
- **开启 `TranslateError: true`**：统一把底层外键冲突与唯一索引冲突翻译为标准 GORM 错误供 `pkg/errno` 精确映射。

---

## 2. `WriteTx` 不可重入事务与 `SetOnCommittedChange` 有序广播

若业务服务在写完数据库后各自异步发 SSE 通知，高并发下极易发生“后提交的事务先推到前端”或“事务已回滚却发出了幽灵通知”的顺序错乱。`DBPair.WriteTx` 通过外层互斥锁 `writePublishMu` 将 **「业务落库 + `change_events` 同事务写入 + 提交后同步推送」** 绑定为严格有序流水线：

```mermaid
sequenceDiagram
    autonumber
    participant Svc as 领域 Service
    participant Pair as dal.DBPair (writePublishMu)
    participant Writer as WriterDB (MaxOpenConns=1)
    participant Hub as realtime.Hub (GlobalEventBus)

    Svc->>Pair: WriteTx(ctx, func(tx *query.Query) ([]OutboxEvent, error))
    Pair->>Pair: 获取 writePublishMu.Lock() (串行化提交与事件发布顺序)
    Pair->>Writer: BEGIN IMMEDIATE (带 ctx 超时绑定)
    Svc->>Writer: 通过入参 tx 执行业务表增删改，返回 []OutboxEvent
    loop 遍历每个 OutboxEvent
        Pair->>Writer: 校验 Entity/EntityID/Action 并插入 change_events 分配单调自增 seq
    end
    Pair->>Writer: COMMIT
    opt 事务总耗时超过 slow_tx_warn_ms (默认 100ms)
        Pair->>Pair: 打印结构化告警 event_name=db_slow_transaction
    end
    loop 按刚才提交的 change_events.seq 严格升序
        Pair->>Hub: 同步回调 onCommittedChange(row)
        Note over Hub: 若为 device deleted 则立即跨全通道 4401 踢线，随后脱敏推入 GlobalEventBus
    end
    Pair->>Pair: 释放 writePublishMu.Unlock()
```

### 四条事务并发硬红线

1. **`WriteTx` 绝对禁止嵌套重入**：因为 `WriterDB` 物理连接数固定为 `1` 且外层握有不可重入的 `sync.Mutex`（`writePublishMu`），`WriteTx` 回调内部必须**只使用回调入参 `tx *query.Query`** 读写数据；若在回调内再次调用 `db.WriteTx`、`db.WriteTxWithEvents` 或任何内部自开写事务的仓储方法，当前协程会立即自锁直到 `ctx` 超时。
2. **`onCommittedChange` 观察者禁止反向写库**：回调在持有 `writePublishMu` 期间同步运行以保证 `GlobalEventBus` 收到的 `seq` 100% 单调无乱序，因此观察者只允许做内存环形缓冲入队与非阻塞通知，严禁反向调用 `DBPair` 写方法。
3. **100ms 纯内存+SQL 事务纪律**：默认 `slow_tx_warn_ms = 100`。写事务开启期间严禁发起外部 HTTP/LLM 请求、等待子进程退出或执行大文件磁盘拷贝；一切重 IO 必须在进入 `WriteTx` 前或退出 `WriteTx` 后执行。
4. **时间戳比较强制经 `dal.ParseISO`**：全库时间戳统一采用 UTC 毫秒 ISO-8601（`2006-01-02T15:04:05.000Z`）；与外部传入的不带小数秒 RFC3339 字符串做过期比较时，必须调用 `dal.ParseISO` 解析为 `time.Time`（因为在 ASCII 字典序中 `'Z' > '.'`，直接按字符串比较会判反）。

---

## 3. 全库 44 张 SQLite 控制表分域总览

控制库共包含 **44 张业务与系统表**（定义于 `00001_init.sql` 与 `00002_work_item_shares.sql`，由 `00003_work_item_asks.sql` 为 `work_item_comments` 扩展结构化提问列与索引，由 `00004_drop_page_annotations.sql` 下线无路由的 `page_annotations` 空表，由 `00005_connector_audit_logs.sql` 新增第 44 张表 `connector_audit_logs` 且扩展 `inbox_items.kind` 支持 `soul_edit`，由 `00006` 迁移移除 `bots` 表冗余的工具配置 JSON 列，由 `00007_bot_message_queued_at.sql` 为 `bot_messages` 新增可空 `queued_at` 列以支持三阶段投递状态机，由 `00008_workflow_observability.sql` 为 `workflows` 新增 `last_run_at` 及为 `workflow_runs` 新增 `delivery_reason`、`output_summary` 以支持工作流运行可观测性，并由 `00009_desktop_v2_contracts.sql` 为 `work_items` / `work_item_comments` 扩展原话锚点列及为 `sessions` 新增 `last_message_preview` / `origin_bot_id` / `origin_workflow_id` 与组合索引），实体主键统一采用 `server/pkg/constants/` 定义的带业务前缀时间排序 ULID（如 `bot_<ULID>`、`sess_<ULID>`、`witem_<ULID>`、`caud_<ULID>`），天然支持按创建时间排序且不在 API 中暴露易遍历的自增整数。各领域完整业务状态机请查阅对应的 `docs/product/01..13-*.md`：

| 业务分域 | 表名清单（合计 44 张） | 主键前缀 / 复合键 | 核心存储职责与关键演进字段 | 关联纵向规范 |
| :--- | :--- | :--- | :--- | :--- |
| **1. Bot、分组与记忆整理 (4)** | `bot_folders`<br>`bots`<br>`bot_projects`<br>`memory_tidy_runs` | `bfld_`<br>`bot_`<br>`(bot_id, project_id)`<br>`mtr_` | 单层文件夹（解散 `ON DELETE SET NULL` 不删 Bot）、Bot 身份与唯一 `paused` 状态及引擎/权限配置、多项目 M:N 绑定、记忆整理任务快照与撤回记录 | [02 壳层与侧栏](../product/02-app-shell-sidebar-and-navigation.md)<br>[04 Bot 生命周期](../product/04-bots-offer-and-inspector.md)<br>[11 两层记忆](../product/11-layered-memory-and-tidying.md) |
| **2. 工作区与代码批注 (4)** | `projects`<br>`worktrees`<br>`retired_worktree_names`<br>`code_comments` | `proj_`<br>`wt_`<br>`(project_id, dir_basename)`<br>`cmt_` | 本地/克隆 Git 仓库注册、隔离 Git Worktree（看板状态、`active\|sleeping` 休眠态与 `owner_bot_id`）、已回收工作树目录名防撞表、行级代码批注（`open -> sent -> resolved`） | [08 分屏工作台、代码与终端](../product/08-bot-spaces-code-and-terminal.md) |
| **3. 会话、DAG 索引与运行调度 (6)** | `sessions`<br>`session_nodes`<br>`session_rewinds`<br>`session_harness_threads`<br>`runs`<br>`run_queue_items` | `sess_`<br>`nd_`<br>`rw_`<br>`(session_id, harness_id)`<br>`run_`<br>`rq_` | 四类会话与 `btw` 元数据（含 `active_head_node_id`、`latest_seq`、`last_read_seq`、`muted`、`last_message_preview`、`origin_bot_id`、`origin_workflow_id` 及组合索引 `idx_sessions_bot_origin`）、`.v4.jsonl` 字节偏移 `(byte_offset, byte_length)` 索引、时光倒流审计、跨引擎原生引用 `native_ref` 与 `synced_up_to_node_id` 节点锚点、单活 Run 状态与 Token/费用统计、排队与转向输入队列 | [03 未读与通知](../product/03-unread-dnd-and-notifications.md)<br>[05 四类会话与上下文](../product/05-sessions-composer-and-context.md) |
| **4. 审批与交互收件箱 (1)** | `inbox_items` | `inb_` | 工具风险审批（`cmd / browser_write / computer_foreground`，带 `args_hash` 防篡改）、工作项提问联动（`choice`，支持关联 `work_item_id`/`comment_id` 与无预设开放提问）、浏览器接力（`browser_handoff`）、记忆候选（`memory_candidate`）以及 `00005_connector_audit_logs.sql` 扩展的 `SOUL.md` 人设变更审批（`soul_edit`） | [07 三层权限与审批](../product/07-permissions-and-inline-approvals.md)<br>[11 两层记忆](../product/11-layered-memory-and-tidying.md) |
| **5. 工作项树、拍板与共享 (5)** | `work_items`<br>`work_item_comments`<br>`work_item_links`<br>`item_dependencies`<br>**`work_item_shares`** | `witem_`<br>`wicmt_`<br>`wilnk_`<br>`(item_id, depends_on_item_id)`<br>`(item_id, bot_id)` | 最多 3 层工作项树（含 `source_session_id`/`source_node_id` 原话锚点）、时间线评论与 `00003_work_item_asks.sql` 落地的结构化 `Needs you` 提问列（`kind`: `comment\|ask\|answer\|status_change`、`ask_json`、`reply_to_comment_id`、`reply_to_question`、原话锚点 `source_session_id`/`source_node_id`/`source_run_id` 与索引 `idx_work_item_comments_item_kind`）、会话/PR/Swarm 资源链接、DAG 前置依赖边、跨 Bot `read\|write` 协办共享授权 | [06 工作项、`Needs you` 与总控台](../product/06-work-items-needs-you-and-mission-control.md) |
| **6. Swarm 编排与跨 Bot 邮箱 (7)** | `swarm_tasks`<br>`swarm_dispatches`<br>`worktree_leases`<br>`verification_receipts`<br>`swarm_telemetry_summaries`<br>`bot_messages`<br>`mailbox_deliveries` | `stask_`<br>`sdsp_`<br>`(worktree_id, holder_key)`<br>`vrc_`<br>`swarm_id`<br>`bmsg_`<br>`(session_id, message_id)` | Swarm 任务 DAG 与 `active_dispatch_id` 围栏、Worker 派发尝试记录、独占/共享工作树租约、独立校验回执、Swarm 汇总统计、跨 Bot 邮件及按目标会话去重的邮件投递追踪 | [10 跨 Bot 邮箱与 Swarm](../product/10-mailbox-and-swarm-orchestration.md) |
| **7. 工作流与一次性等待 (3)** | `workflows`<br>`workflow_runs`<br>`once_waits` | `wf_`<br>`wfr_`<br>`wait_` | Cron / Interval / Event / Manual 自动化定义（含 `precheck_cmd`、重叠策略与 `last_run_at`）、真实完赛耗时、`delivery_reason` 与脱敏 `output_summary` 历史、一次性事件/截止时间等待器（如 `ello github watch-pr`，支持回到原会话唤醒） | [12 工作流与连接器](../product/12-workflows-and-connectors.md) |
| **8. 外部渠道、调用审计与可靠外发 (6)** | `connectors`<br>`connector_whitelist`<br>`connector_bot_acl`<br>`connector_routes`<br>**`connector_audit_logs`**<br>`outbox_items` | `conn_`<br>`(connector_id, peer_id)`<br>`(connector_id, bot_id)`<br>`(connector_id, peer_id, bot_id)`<br>`caud_`<br>`obx_` | 飞书/GitHub 连接器实例（密文存 `secret_ref`）、入站白名单、按 Bot 访问控制表、外部对端与目标 Bot 到 Ello 会话的三元复合键路由映射、`00005_connector_audit_logs.sql` 新增的连接器调用审计表（记录 `bot_id`/`bot_name`/`session_id`/`run_id`/`operation`/`target_ref`/`outcome` 及 4 条组合查询索引）、带退避重试与 `uncertain` 人工兜底的外发队列 | [12 工作流与连接器](../product/12-workflows-and-connectors.md) |
| **9. 浏览器与外部对象快照 (3)** | `browser_profiles`<br>`browser_tabs`<br>`github_object_snapshots` | `bprof_`<br>`btab_`<br>`ghs_` | 持久化 Cookie 配置档（默认自动初始化 `default`）、受管标签页与归属控制元数据、GitHub PR/Issue ETag 缓存快照 | [09 内置浏览器与接力](../product/09-builtin-browser-and-handoff.md)<br>[12 工作流与连接器](../product/12-workflows-and-connectors.md) |
| **10. 设备配对与系统控制 (5)** | `paired_devices`<br>`pairing_sessions`<br>`change_events`<br>`idempotency_keys`<br>`app_settings` | `dev_`<br>`pair_`<br>自增 `seq` (`INTEGER`)<br>`idem_key`<br>`key` | 已配对客户端与 `ello-node` 凭据哈希及角色、短期 Ed25519 配对会话、Global Delta SSE 单调递增变更事件流、HTTP 写接口幂等响应缓存（以复合作用域派生的 `idem_key` 为主键）、跨端同步全局设置与 DND 偏好 | [01 启动连接与多机](../product/01-startup-connection-and-multihost.md)<br>[13 全局设置与用量](../product/13-settings-and-usage.md) |

### 3.1 迁移 `00005_connector_audit_logs.sql` 明细（`connector_audit_logs` 与 `soul_edit`）

`00005_connector_audit_logs.sql` 以 `NO TRANSACTION` 配合 `PRAGMA foreign_keys = OFF` + `BEGIN IMMEDIATE` 原子完成两项 Schema 演进：

1. **新增 `connector_audit_logs` 表（第 44 张表）**：
   - 核心字段：`id`（`TEXT PRIMARY KEY NOT NULL`，前缀 `caud_`）、`connector_id`（外键关联 `connectors(id) ON DELETE SET NULL`）、`connector_kind`（如 `github`）、`bot_id`、`bot_name`、`session_id`、`run_id`、`operation`（如 `github.status`、`github.pr_view`、`github.watch_pr`、`github.unwatch_pr`）、`target_ref`（如 `LunaY77/ello#363`）、`outcome`（`CHECK (outcome IN ('allowed', 'denied', 'error'))`）、`detail` 与 `created_at`。
   - 四条倒序分页索引：
     - `idx_connector_audit_logs_created (created_at DESC, id DESC)`：全局时间倒序翻页；
     - `idx_connector_audit_logs_bot_created (bot_id, created_at DESC, id DESC)`：按 Bot 筛选与 Agent 自身审计自查；
     - `idx_connector_audit_logs_kind_outcome (connector_kind, outcome, created_at DESC, id DESC)`：按连接器类型与放行/拦截状态筛选；
     - `idx_connector_audit_logs_connector (connector_id, created_at DESC, id DESC) WHERE connector_id IS NOT NULL`：按连接器实例定向检索。
2. **重建 `inbox_items` 约束以支持 `soul_edit`**：
   - 将 `ck_inbox_items_kind` 扩展为 `('cmd', 'choice', 'fail', 'memory_candidate', 'browser_handoff', 'browser_write', 'computer_foreground', 'soul_edit')`，保留 `idx_inbox_state_created` 与 `idx_inbox_session_call` 索引。

### 3.2 迁移 `00006`、`00007`、`00008` 与 `00009` 明细

- **`00006`**：通过 `ALTER TABLE bots DROP COLUMN` 移除 `bots` 表中不再使用的工具配置 JSON 列（全库表数量保持 **44 张** 不变），所有 Bot 统一拥有完整内置工具集，由三层权限模式与项目/连接器授权控制边界；回滚块对称恢复该列默认值。
- **`00007_bot_message_queued_at.sql`**：通过 `ALTER TABLE bot_messages ADD COLUMN queued_at TEXT` 新增可空列记录邮箱唤醒消息进入 `run_queue_items` 排队的时间戳（全库表数量保持 **44 张** 不变），支撑 `pending -> queued -> consumed` 三阶段投递可见性与 `ello swarm status` 的 `coordinator_wake` 视图；回滚块通过 `ALTER TABLE bot_messages DROP COLUMN queued_at` 可逆撤销。
- **`00008_workflow_observability.sql`**：通过 `ALTER TABLE workflows ADD COLUMN last_run_at TEXT`、`ALTER TABLE workflow_runs ADD COLUMN delivery_reason TEXT` 与 `ALTER TABLE workflow_runs ADD COLUMN output_summary TEXT` 为工作流及运行记录补充最近完赛时间、确定性外发原因与脱敏摘要（全库表数量保持 **44 张** 不变）；回滚块通过对应 `DROP COLUMN` 可逆撤销。
- **`00009_desktop_v2_contracts.sql`**：全库表数量保持 **44 张** 不变，完成跨端工作项原话锚点与会话列表契约扩展：
  - `work_items` 新增可空列 `source_session_id TEXT`、`source_node_id TEXT`（存量旧数据不回填）；
  - `work_item_comments` 新增可空列 `source_session_id TEXT`、`source_node_id TEXT`、`source_run_id TEXT`；
  - `sessions` 新增 `last_message_preview TEXT NOT NULL DEFAULT ''`、`origin_bot_id TEXT`、`origin_workflow_id TEXT`，并建立组合索引 `idx_sessions_bot_origin (bot_id, origin_bot_id)` 与 `idx_workflow_runs_session_id (workflow_runs.session_id)`；
  - 迁移内对存量 `sessions` 执行一次性 SQL 回填 `origin_bot_id`（取自 `parent_session_id`/`forked_from_session_id` 父会话的 `bot_id`）与 `origin_workflow_id`（取自最早关联的 `workflow_runs.workflow_id`）；`-- +goose Down` 先删除索引再逐列 `DROP COLUMN` 可逆回滚。

---

## 4. 数据库层核心防错约束与级联设计

Ello 将高危并发不变量直接下沉为 SQLite 内核级部分唯一索引（Partial Unique Index）、`CHECK` 约束与显式外键策略，不依赖应用层“先查后插”的脆弱判断：

1. **单会话单活跃 Run 部分唯一索引（`uq_runs_one_active_per_session`）**：
   - `runs` 表在 `session_id` 上建立部分唯一索引 `WHERE status IN ('running', 'waiting_for_user', 'waiting_for_peer')`（不含排队态 `queued`，允许后续消息进入 `queued` 排队），从存储引擎层根除同一会话并发双跑竞态。
2. **单 Bot 唯一未归档 `Home` 会话部分唯一索引（`uq_sessions_bot_home`）**：
   - `sessions` 表通过 `ON sessions (bot_id) WHERE session_kind = 'home' AND archived_at IS NULL` 保证每个 `bot_id` 在同一时刻至多存在一条活跃 `session_kind = 'home'` 主会话；重置主会话在同一 `WriteTx` 内归档旧主会话并创建新主会话。
3. **Swarm 过期回写围栏（Fencing）**：
   - `swarm_tasks.active_dispatch_id` 指向当前唯一合法的 `swarm_dispatches.id`；超时改派新 Worker 后，旧 Worker 迟到的 `submit/complete` 在写事务内核对失败立即拒为 `409 STALE_DISPATCH`。
4. **DAG 防自环与层级约束**：
   - `item_dependencies` 强制 `CHECK (item_id <> depends_on_item_id)` 配合服务层有界图遍历阻断循环依赖；`work_items` 强制 `depth IN (1, 2, 3)`。
5. **规范变更动作枚举**：
   - `change_events` 强制 `ck_change_events_action CHECK (action IN ('created', 'updated', 'deleted', 'state_changed'))`。
6. **精确外键级联与安全删除**：
   - `bots.folder_id`、`work_item_shares.granted_by_bot_id`、`work_item_links.inbox_item_id` 使用 `ON DELETE SET NULL`（解散文件夹或撤销授权人绝不误删主体数据）；
   - `work_item_shares.item_id` / `bot_id`、`session_nodes.session_id` 使用 `ON DELETE CASCADE` 自动清理从属索引；
   - 删除参与过 Swarm 或邮箱通信的 Bot 时，服务层在单次 `WriteTx` 内统一完成 `work_items / worktrees / swarm_dispatches / bot_messages` 的资产转交或孤儿清理后再删除 `bots` 行，杜绝 `ON DELETE RESTRICT` 外键 `500` 报错。

---

## 5. `goose` 嵌入式迁移与 `gorm/gen` 演进规程

所有 SQL 迁移脚本位于 `server/biz/dal/migrations/`，通过 `embed.go`（`//go:embed *.sql`）直接编译进 `ello-server` 二进制，运行时无需挂载外部 SQL 目录。

### 5.1 新增或演进表结构的标准 4 步

1. **编写双向递增迁移脚本**：在 `server/biz/dal/migrations/` 下新建递增序号文件（如 `00010_<feature>.sql`），同时提供 `-- +goose Up` 与 `-- +goose Down` 语句块，**严禁篡改已合入主干的历史编号 `.sql` 文件**；
2. **同步手工模型并重新生成强类型查询器**：先在手工维护的 `server/biz/dal/model/*.go` 中新增或更新对应结构体并注册至 `model.AllModels()`，再运行 `bash server/script/gen_dal.sh`（调用 `server/cmd/gen` 读取 `model.AllModels()`，仅自动生成 `server/biz/dal/query/` 下的 `*.gen.go` 与 `gen.go`，不会自动生成 `biz/dal/model/*.go`），**严禁手改 `server/biz/dal/query/*.gen.go` 生成物**；
3. **验证迁移往返与外键完整性**：运行 `cd server && CGO_ENABLED=0 go test -race -count=1 ./biz/dal/...`，自动覆盖 `MigrateUp -> VerifyForeignKeys -> MigrateDown -> MigrateUp` 全周期测试；
4. **所有查询强制透传 `ctx`**：业务层调用生成查询器时一律书写 `tx.WorkItem.WithContext(ctx)...` 或 `db.ReaderQuery.Session.WithContext(ctx)...`，确保请求取消与超时能立即中断底层 SQLite 操作。

### 5.2 运行期 WAL 在线备份铁律

SQLite WAL 模式下，最新已提交事务的数据页可能仍驻留在伴生文件 `ello.db-wal` 与共享内存索引 `ello.db-shm` 中。**严禁在 `ello-server` 运行期间用 `cp` 直接拷贝单个 `ello.db` 文件**（会导致备份库损坏或丢失最近提交）；在线热备必须执行原子备份命令：

```bash
sqlite3 ~/.ello/ello.db ".backup '/path/to/ello-backup.db'"
```
