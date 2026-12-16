# 数据库 Schema（43 张业务表）、SQLite WAL 双池与 `goose` 管理

> **Agent 速查卡**
> - **源码入口**：`server/biz/dal/`（`init.go`、`tx.go`、`repo_*.go`、`journal/`、`migrations/00001_init.sql`、`model/`、`query/`）与 `server/cmd/gen/main.go`
> - **关键数据表 / 工具**：43 张 SQLite 表（`00001_init.sql`）、32 种带前缀 ULID 命名空间（`server/pkg/constants/constants.go`）；运行 `bash server/script/gen_dal.sh` 自动重新生成 `gorm/gen` 模型与查询代码
> - **不可违反的边界**：严禁引入 `gorm.io/plugin/dbresolver`，必须显式使用 `DBPair.WriterDB(1)` 与 `DBPair.ReaderDB(4)`；`WriteTx` 严格禁止重入（防止单写连接自锁），也禁止在写事务内做网络请求、子进程调用或大文件 IO（超过 `100ms` 触发慢事务告警）；所有 DAL 查询必传 `.WithContext(ctx)`
> - **核心验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./biz/dal/...`

---

## 1. 零 CGo SQLite WAL 显式双池（`DBPair`）

在单进程多协程环境下，SQLite 若共享默认连接池或混合读写，极易触发 `SQLITE_BUSY` 升级死锁；若在写事务中阻塞等待慢 IO，则会拖垮所有并发写入。`server/biz/dal/init.go` 使用纯 Go 的 `ncruces/go-sqlite3/gormlite`（`CGO_ENABLED=0`）显式拆分两个物理连接池：

| 连接池 | 最大连接数 | 核心 SQLite 参数 | 职责范围 |
| :--- | :--- | :--- | :--- |
| **`WriterDB`** | **`1`**（严格单写连接） | `_pragma=journal_mode(WAL)`、`_txlock=immediate`、`_pragma=busy_timeout(5000)`、`_pragma=synchronous(NORMAL)`、`_pragma=foreign_keys(ON)`、`_pragma=cache_size(-64000)`、`_pragma=temp_store(MEMORY)` | 所有写操作，统一通过 `DBPair.WriteTx` / `WriteTxWithEvents` 执行 |
| **`ReaderDB`** | **`4`**（可配置） | `_pragma=query_only(ON)`、`_pragma=busy_timeout(5000)`、`_pragma=foreign_keys(ON)`、`_pragma=cache_size(-64000)`、`_pragma=temp_store(MEMORY)` | 所有只读查询，免锁 WAL 快照读，不会被并发写阻塞 |

GORM 初始化固定开启 `TranslateError: true`，将底层唯一约束、外键约束等错误转换为标准 GORM 错误便于 `pkg/errno` 精确映射。

---

## 2. `WriteTx` 事务边界与 `SetOnCommittedChange` 单源 Outbox

```mermaid
sequenceDiagram
    participant Svc as "领域 Service"
    participant DBPair as "dal.DBPair (writePublishMu)"
    participant SQLite as "WriterDB (BEGIN IMMEDIATE)"
    participant Hub as "realtime.Hub (GlobalEventBus)"

    Svc->>DBPair: "WriteTx(ctx, fn)"
    DBPair->>DBPair: "加内部写发布锁 (保证提交与推送 seq 严格同序)"
    DBPair->>SQLite: "BEGIN IMMEDIATE"
    Svc->>SQLite: "执行业务 SQL 写入，返回 []OutboxEvent"
    DBPair->>SQLite: "同事务插入 change_events，拿到自增 seq"
    DBPair->>SQLite: "COMMIT"
    alt 提交成功且耗时尚在阈值内
        DBPair->>Hub: "同步回调 onCommittedChange(*model.ChangeEvent)"
    else 耗时 > slow_tx_warn_ms (默认 100ms)
        DBPair->>DBPair: "输出结构化慢事务告警并触发 OnSlowTx"
    end
    DBPair->>DBPair: "释放 writePublishMu"
```

关键并发不变量（`server/biz/dal/tx.go`）：
1. **严格不可重入**：`WriterDB` 固定为 1 条连接且外层持有 `writePublishMu`。`WriteTx` 回调内必须只使用入参 `tx *query.Query` 执行 SQL，**绝不能在回调里再次调用 `WriteTx`、`WriteTxWithEvents` 或任何内部自开写事务的方法**。
2. **提交顺序与广播顺序严格一致**：`DBPair.SetOnCommittedChange(fn)` 注册的回调在 SQLite `COMMIT` 成功后、释放 `writePublishMu` 前同步执行，保证推送到 Global SSE 总线的 `change_events.seq` 绝对单调递增且不会出现乱序或已回滚的脏事件。回调函数同样禁止反向调用 `DBPair` 写方法。
3. **100ms 慢事务守卫**：默认 `slow_tx_warn_ms = 100`。写事务内只允许纯内存计算和 SQL 读写，严禁跨网络调用模型 API、等待子进程或同步读写大文件。

---

## 3. 43 张 SQLite 表分域总览（`00001_init.sql`）

全仓主键采用 32 种带稳定前缀的时间排序 ULID（定义于 `server/pkg/constants/constants.go`），天然按创建时间字典序递增且避免暴露内部自增序号；时间戳统一为 UTC ISO 8601（`...Z`）。

| 分域 | 表名（共 43 张） | 主键前缀 / 键形态 | 核心职责 |
| :--- | :--- | :--- | :--- |
| **Bot 与记忆 (4)** | `bot_folders`、`bots`、`bot_projects`、`memory_tidy_runs` | `bfld_`、`bot_`、`(bot_id, project_id)`、`mtr_` | 单层 Bot 文件夹（`ON DELETE SET NULL` 解散不删 Bot）、Bot 配置与默认引擎、项目授权、记忆整理任务 |
| **工作区与评审 (4)** | `projects`、`worktrees`、`retired_worktree_names`、`code_comments` | `proj_`、`wt_`、`(project_id, name)`、`cmt_` | 仓库注册、隔离 Git Worktree 状态与休眠、回收名称记录、行级代码批注 |
| **会话与运行 (6)** | `sessions`、`session_nodes`、`session_rewinds`、`session_harness_threads`、`runs`、`run_queue_items` | `sess_`、`nd_`、`rw_`、`(session_id, harness_id)`、`run_`、`rq_` | 会话元数据、DAG 节点索引、Rewind 审计、跨引擎原生线程位点、单活 Run 状态机、排队/转向队列 |
| **统一收件箱 (1)** | `inbox_items` | `inb_` | 人工审批、提问与失败告警的唯一状态源（含 `args_hash` 防篡改校验） |
| **工作项与依赖 (4)** | `work_items`、`work_item_comments`、`work_item_links`、`item_dependencies` | `witem_`、`wicmt_`、`wilnk_`、`(item_id, depends_on_item_id)` | 跨 Bot 工作项树（深度 ≤ 3）、评论、资源关联与 DAG 依赖边 |
| **Swarm 与邮箱 (7)** | `swarm_tasks`、`swarm_dispatches`、`worktree_leases`、`verification_receipts`、`swarm_telemetry_summaries`、`bot_messages`、`mailbox_deliveries` | `stask_`、`sdsp_`、`wt_id`、`vrc_`、`swarm_id`、`bmsg_`、`(message_id, recipient_bot_id)` | Swarm 任务与 `active_dispatch_id` Fencing、Worktree 租约、验收回执、汇总遥测、Bot 邮箱与投递记录 |
| **工作流与等待 (3)** | `workflows`、`workflow_runs`、`once_waits` | `wf_`、`wfr_`、`wait_` | 定时/事件工作流定义、执行历史与一次性事件/截止时间等待器 |
| **外部渠道 (5)** | `connectors`、`connector_whitelist`、`connector_bot_acl`、`connector_routes`、`outbox_items` | `conn_`、复合键、`obx_` | 连接器实例（仅存密钥引用）、联系人白名单、Bot 级 ACL、路由映射与可靠外发重试队列 |
| **浏览器与 GitHub (4)** | `browser_profiles`、`browser_tabs`、`page_annotations`、`github_object_snapshots` | `bprof_`、`btab_`、`pann_`、`ghs_` | 持久化浏览器配置档、受管标签页、页面批注与 GitHub PR/Issue 快照缓存 |
| **设备认证与系统 (5)** | `paired_devices`、`pairing_sessions`、`change_events`、`idempotency_keys`、`app_settings` | `dev_`、`pair_`、自增 `seq`、复合幂等键、`key` | 远端客户端与 `ello-node` 配对记录、全局增量变更日志、接口幂等缓存与持久化设置 |

### 核心表关系图

```mermaid
erDiagram
    bot_folders ||--o{ bots : "ON DELETE SET NULL"
    bots ||--o{ bot_projects : "授权项目"
    projects ||--o{ bot_projects : "关联 Bot"
    projects ||--o{ worktrees : "隔离目录"
    worktrees ||--o{ code_comments : "行级批注"
    bots ||--o{ sessions : "归属 Bot"
    worktrees ||--o{ sessions : "工作目录"
    sessions ||--o{ session_nodes : "DAG 节点"
    sessions ||--o{ session_harness_threads : "引擎线程位点"
    sessions ||--o{ runs : "单活部分唯一索引"
    sessions ||--o{ run_queue_items : "排队/转向"
    sessions ||--o{ inbox_items : "挂起审批"

    bots ||--o{ work_items : "负责人"
    work_items ||--o{ work_items : "父子层级(深<=3)"
    work_items ||--o{ work_item_comments : "评论"
    work_items ||--o{ work_item_links : "资源关联"
    work_items ||--o{ item_dependencies : "依赖 DAG"

    swarm_tasks ||--o{ swarm_dispatches : "Fencing 派发"
    swarm_tasks ||--o{ worktree_leases : "独占租约"
    swarm_tasks ||--o{ verification_receipts : "校验回执"
    bot_messages ||--o{ mailbox_deliveries : "投递追踪"

    workflows ||--o{ workflow_runs : "触发历史"
    connectors ||--o{ connector_routes : "会话路由"
    connectors ||--o{ outbox_items : "外发队列"
    browser_profiles ||--o{ browser_tabs : "受管标签页"
    browser_tabs ||--o{ page_annotations : "页面批注"
```

---

## 4. 关键数据库约束与防错设计

- **`runs` 单活部分唯一索引**：强制同一 `session_id` 在数据库层最多只能存在一条处于 `running` / `waiting_for_user` / `waiting_for_peer` 的活跃 Run，从根源消除同一会话双跑竞态。
- **`sessions` 单 Home 会话部分唯一索引**：保证每个 Bot 最多只有一个未归档的 `home` 会话。
- **`swarm_dispatches` 唯一约束与 Fencing**：配合 `swarm_tasks.active_dispatch_id`，确保过期派发无法覆盖最新结果。
- **`item_dependencies` 防自环约束**：数据库 `CHECK (item_id <> depends_on_item_id)` 配合 Service 层有界遍历环检测，彻底杜绝循环依赖。
- **`change_events.action` 约束**：`ck_change_events_action` 强制仅允许 `created`、`updated`、`deleted`、`state_changed` 四种规范动作。
- **安全外键级联策略**：`bots.folder_id` 与 `work_item_links.inbox_item_id` 使用 `ON DELETE SET NULL`（解散文件夹绝不误删 Bot）；`work_items.parent_item_id` 使用 `ON DELETE RESTRICT` 防止孤立子工作项。

---

## 5. `goose` 嵌入式 Schema 管理与 WAL 备份须知

- **嵌入式 SQL 版本管理**：全部 SQL 脚本经 `server/biz/dal/migrations/embed.go` 通过 `//go:embed *.sql` 编译进 `ello-server` 二进制。启动控制面或执行 `ello-server db migrate --db <path>` 时自动通过 `pressly/goose/v3` 升级并运行 `PRAGMA foreign_key_check`。
- **更新 Schema 的标准流程**：
  1. 在 `server/biz/dal/migrations/` 下新增递增编号的 SQL 文件（不改已发布的旧脚本）；
  2. 运行 `bash server/script/gen_dal.sh`（调用 `server/cmd/gen`）重新生成 `server/biz/dal/model/` 与 `server/biz/dal/query/`；
  3. 运行 `cd server && CGO_ENABLED=0 go test -count=1 ./biz/dal/...` 验证空库建表、外键完整与查询类型匹配。
- **WAL 在线备份避坑**：运行期热提交暂存在 `ello.db-wal` 与 `ello.db-shm` 中，**不要在服务运行时直接复制单个 `ello.db` 文件**。应先停服完整复制主库与伴生文件，或使用 SQLite 在线备份命令 `sqlite3 ello.db ".backup '/path/to/backup.db'"`。
