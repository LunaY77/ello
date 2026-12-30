# 跨 Bot 邮箱、受管任务委派与持久化事件等待

本文档说明 Ello 多 Bot 协作引擎的三大核心机制：点对点邮箱（`Mail`）、通用受管任务委派（`Delegate`）与单事务提前结算的持久化事件等待（`event_waits`），以及前端委派态势胶囊与单流围观面板的实现。关联工作项与执行调度细节见 [工作项、会话决策与全局一叠](./06-work-items-decisions-and-deck.md)、[Bot 生命周期、提案卡与概览](./04-bots-lifecycle-offer-and-overview.md) 与 [数据库结构与迁移](../backend/database-schema-and-migrations.md)。

---

## 1. 设计背景与边界

当多个具有不同专长、权限与默认引擎的 Bot 协同交付复杂任务时，最容易陷入四类分布式编排故障：

1. **匿名临时执行体与长生命周期角色混淆**：若平台层创建大量无名字、无独立记忆的临时匿名 Worker，任务一旦中途报错或需要人类介入补信息，人类根本分不清当前在和谁对话，历史经验也无法沉淀。
2. **进度广播引发唤醒风暴与乒乓死循环**：如果子 Bot 每写一条进度状态都触发主控 Bot 开启新一轮 LLM Run，或者两个 Bot 礼貌互道「收到，谢谢」，会瞬间烧干 Token 配额并占满并发槽。
3. **重派或超时后的过期进程写污染**：主控将卡死的任务重新指派（`followup`）给新尝试后，若旧尝试延迟醒来继续提交完成报告或篡改代码库，会直接覆盖新进展；同样，取消委派时若底层子进程尚未真正退出就提前释放 Git Worktree 独占锁，会导致两个进程同时写坏同一个工作树。
4. **轮询忙等与「事件到达 + 超时闹钟」双唤醒竞态**：如果 Agent 在 Shell 里跑 `sleep` 轮询子任务状态，会白白霸占宝贵的活跃运行槽位；而采用异步定时器时，若完成事件与超时定时器在毫秒级窗口内先后触发，主控会话会被重复唤醒两次。

针对这四类工程问题，Ello 确立了清晰的多 Bot 协作边界：

- **一切皆命名 Bot（与引擎原生 Subagent 正交分层）**：平台控制面不存在匿名临时 Worker，所有邮件与委派目标全部是具有独立 `SOUL.md`、独立记忆与权限边界的命名 Bot（`--to <bot_name>`）；而在单个命名 Bot 的单次运行内部，各引擎（如 Claude Code、Codex、Antigravity 或 Native `spawn_subagent`）仍可自由使用其进程内临时原生 Subagent 做局部只读检索与并行分析，两层各司其职、互不替代。
- **点对点邮箱 `Mail`**：覆盖平等协作提问、移交与留痕；物理规定 `kind = "status"` 仅落库留痕、**永不唤醒收件方**，并在路由层原生识别纯 `NO_REPLY` 输出执行单回合静默结束。
- **通用受管委派 `Delegate`**：支持代码任务（自动绑定 `exclusive` 或 `shared_readonly` 工作树租约）与非代码任务（默认 `worktree_mode = "none"` 直接运行于目标 Bot 专属工作区），提供 `active_dispatch_id` 单写围栏、仅作用于子会话行的 `Harness/Model/Effort` 覆盖、4 种会话续跑策略以及诚实返回 `503 session.stop_unknown` 的强取消语义。
- **持久化事件等待 `event_waits`**：Agent 注册等待条件后立即结束当前回合并释放运行槽位；目标事件发生时由 `ResolveMatchingInTx` 在业务写事务内原子结算并作废超时截止时间，从事务层根除双唤醒。
- **明确不做的事**：不在 `delegation_tasks` 上维护跨任务硬阻塞 DAG 依赖链（无预设依赖列），也不向用户暴露难以调试的多方群聊广播黑盒，一切编排均由主控 Bot 通过确定性的点对点委派与事件等待驱动。

---

## 2. 端到端业务与技术主链路

### 2.1 受管委派、单事务提前结算与主控唤醒时序

```mermaid
sequenceDiagram
    participant Coord as "主控 Bot 会话 (Agent Run)"
    participant Server as "ello-server (orchestrate)"
    participant DB as "SQLite WriteTx"
    participant Worker as "执行 Bot 子会话"
    participant UI as "LiveDelegationPill / PeekPane"

    Coord->>Server: POST /v1/delegate/start (to="reviewer", worktree_mode="new_child", wait_timeout_seconds=1800)
    Server->>DB: 单次 WriteTx 原子校验/写入 worktree_leases + 创建子 sessions + delegation_tasks + dispatches + event_waits (409 冲突整事务回滚、零孤儿会话)
    Server-->>UI: Global SSE swarm.task_updated / swarm.dispatch_updated
    Server->>Worker: 入队并调度子会话 Run (注入 ELLO_RUN_TOKEN 与 dispatch_id)
    Server-->>Coord: 返回 task_id, dispatch_id, event_wait_id (主控立即结束本回合释放并发槽)

    Note over Worker,UI: 人类可在 PeekPane 围观流式输出，甚至直接向子会话发消息纠偏（不打扰主控）
    Worker->>Server: POST /v1/delegate/done (task_id, dispatch_id, status="completed", summary, artifacts)
    Server->>DB: 校验 active_dispatch_id == dispatch_id (不匹配返 409 common.conflict)
    Server->>DB: 同事务更新 task/dispatch="completed" + 释放 worktree_leases + 投递回执 bot_messages
    Server->>DB: 同事务调用 ResolveMatchingInTx 将 event_waits 置为 resolved_by_event (作废 1800s 闹钟)
    Server-->>UI: Global SSE swarm.task_updated + Session SSE 更新胶囊计数
    Server->>Coord: 调度器以 mailbox_wake 触发主控会话唯一一次唤醒回合
```

### 2.2 邮箱沟通、人类直接介入与前端态势呈现

1. **点对点提问与热路径短等（`ello mail ask --wait`）**：
   当 Bot A 仅需向 Bot B 咨询一个接口约定而无需正式派发长任务时，可调用 `POST /v1/mail/ask`。若传 `wait = true`（默认热等待窗口 `180s`，上限 `3600s`），请求在受控时间内挂起等待收件方 `ello mail reply <msg_id>` 直接内联返回答案；若不传 `--wait`，Bot A 立即结束回合，待 Bot B 回复时经 `event_waits(wait_kind='mail_reply')` 或邮箱唤醒机制自动恢复。当任一 Bot 收到仅需知晓的通知且无需继续接话时，只需回复字面量 `NO_REPLY`，路由层识别后立即静默终止投递，切断无意义的礼貌回帖循环。
2. **人类在子会话直接发言零额外打扰**：
   委派创建的子会话（`session_kind = 'delegation'`）是完整的一等公民会话。人类既可以在父会话右侧拆出 `LiveDelegationPeekPane` 只读围观子会话实时流，也可以直接点进子会话向执行 Bot 发送补充指令或批复内联审批卡。人类在子会话中的直接发言仅推进子会话自身的对话分支，**绝不向父级主控会话额外发送伪造的唤醒事件或垃圾通知**；主控仅在子任务真正进入 `blocked`、`completed` 或 `failed` 结算点时才按契约收到结构化汇总。
3. **前端实时委派胶囊与本地可见性水位线**：
   - 在父会话输入框（`SessionComposer`）上方 `8px` 处挂载 `LiveDelegationPill`（数据源为 `GET /v1/sessions/:sid/delegations`，支持快捷键 `Alt+Shift+D` 展开/收起及上下方向键切换），实时聚合所有子委派的运行态、耗时、分支名及阻塞中的待拍板问题（`pending_decision`）。
   - `src/store/delegation-visibility.ts` 按 `hostId -> sessionId` 在 `localStorage['ello.session.delegationVisibility']` 中维护最多 `120` 个父会话的可见性记录（LRU 淘汰）：支持单条终态收起（绑定当前完结指纹，若后续通过 `followup` 复用重跑则自动重新浮现）、新一轮对话翻篇水位线，以及全部子委派 `completed` 满 `24h` 后自动收起为空态。

---

## 3. 核心状态机与并发控制

### 3.1 任务委派、派发尝试与持久化等待三维状态机

```mermaid
stateDiagram-v2
    state "委派任务 (delegation_tasks · 6 态)" as TaskSM {
        [*] --> pending : 创建任务 (dispatch_run=false)
        [*] --> running : 创建并立即调度 (active_dispatch_id=d1)
        pending --> running : 调度启动或 followup
        running --> blocked : Worker 汇报 status=blocked 或挂起等拍板
        blocked --> running : 人类批复或主控 followup 续跑
        running --> completed : active_dispatch 提交 completed
        running --> failed : active_dispatch 提交 failed 或重启孤儿检测
        pending --> cancelled : delegate cancel
        running --> cancelled : delegate cancel (确认子进程终止后)
        blocked --> cancelled : delegate cancel
        completed --> running : delegate followup (开启 attempt N+1)
        failed --> running : delegate followup (开启 attempt N+1)
    }

    state "单次派发尝试 (delegation_dispatches · 5 态)" as DispSM {
        [*] --> disp_running : attempt N 启动
        disp_running --> disp_completed : 正常完结
        disp_running --> disp_failed : 执行失败
        disp_running --> disp_stale : 被新 followup 取代 (剥夺 active_dispatch_id)
        disp_running --> disp_cancelled : 强取消成功
    }

    state "持久化事件等待 (event_waits · 4 态)" as WaitSM {
        [*] --> active : POST /v1/waits 或 ArmInTx (若目标已完结则直入 resolved_by_event)
        active --> resolved_by_event : ResolveMatchingInTx 同事务命中 (作废 deadline_at)
        active --> timed_out : 定时器扫描 deadline_at 到期且仍为 active
        active --> wait_cancelled : POST /v1/waits/:id/cancel
    }
```

### 3.2 四大并发防护与强一致性不变量

1. **`active_dispatch_id` 原子单写围栏、单事务原子抢锁与终态锁定**：
   - `POST /v1/delegate/start` 将 `worktree_leases` 冲突检查与租约写入、专属子会话 `sessions` 创建以及 `delegation_tasks` / `delegation_dispatches` 落库严格纳入**同一次 SQLite `WriteTx`**；任何 `409` 工作树排他锁冲突均整事务原子回滚，确保 `sessions` 表与委派列表零孤儿会话残留。
   - `delegation_tasks.active_dispatch_id` 指向当前唯一合法的派发尝试（`delegation_dispatches.id`）。当主控发起重派或改派时，`WriteTx` 原子将旧尝试标记为 `stale` 并把 `active_dispatch_id` 切向新尝试 `attempt + 1`。此后旧尝试若延迟调用 `POST /v1/delegate/done` 上报进度或结果，服务端比对 `dispatch_id != task.active_dispatch_id`，立即拒绝写入并返回扁平 RFC 9457 HTTP `409`（`code: "common.conflict"`，`details` 携带 `task_id`、`dispatch_id`、`active_dispatch_id`）。嵌套委派同时受 `NestedWorkerMaxDepth = 4` 与单任务 `max_attempts <= 10`（默认 `3`）硬上限保护，阻断无限递归派单。
   - 当一级委派任务进入终态（`completed` / `failed` / `cancelled`）后，其 `SwarmTaskView` 与 `SessionDelegationView` 主状态被严格锁定，绝不因二级或更深层（`depth >= 2`）子会话挂起提问而反向覆写回 `needs_you`；子会话待拍板数量通过整型副字段 `pending_child_asks_count` 独立呈现。
2. **4 种 `followup` 会话续跑模式与会话级局部模型覆盖**：
   调用 `POST /v1/delegate/followup` 时，服务端按目标会话真实状态返回明确的 `session_reuse_mode`：
   - `live_reuse`：未传 `--fresh`、目标仍是同一只 Bot 且原会话正处于活跃可注入态，直接向原会话追加新指令；
   - `resumed`：未传 `--fresh`、目标仍是同一只 Bot 且原会话处于可恢复休眠态（原生引擎或未过期的外部 `harness_ref`），原位唤醒并完整保留此前上下文与引擎线程句柄；
   - `fresh_with_handoff`：仅当未传 `--fresh`、目标仍是同一只 Bot 且原会话未归档（`!in.Fresh && sameBot && sess.ArchivedAt == nil`），但底层外部引擎无法直接续跑原线程时触发，自动新建子会话并在首条上下文顶部注入前序交付摘要与产物句柄；
   - `fresh_blank`：当调用方显式传入 `--fresh`、改派给另一只 Bot（`!sameBot`）或原会话已归档（`sess.ArchivedAt != nil`）时触发，彻底丢弃旧上下文开启全新空白子会话（不注入前序交接摘要）。
   无论首次启动还是续跑，传入的 `--harness`、`--model`、`--thinking` 在经主人已配置模型池校验合法后，**仅写入该子 `sessions` 行的 `harness_id` / `model_override` / `effort_override` 列**，绝不修改目标 Bot 全局默认配置，避免污染该 Bot 并行处理的其他会话。
3. **强取消子进程确认与 `503 session.stop_unknown`**：
   执行 `POST /v1/delegate/cancel` 时，服务端**绝不在子进程生死未卜时提前落库 `cancelled` 或释放 `worktree_leases`**。服务层必须先调用 `RunCancelPort` 确认底层引擎进程树已退出，随后才在 `WriteTx` 中将任务置为 `cancelled` 并释放独占工作树锁；若操作系统进程回收超时或状态未知，接口诚实向上返回 **`503 session.stop_unknown`**（CLI 退出码 `6`，`retryable: true`），绝不吞掉异常伪装成 `200 OK`。服务重启恢复时，原处于 `running` 但底层进程已消失的任务统一标记为 `failed` 并附带 `OrphanTaskFailureSummary` 指引通过 `followup` 续跑。
4. **`ResolveMatchingInTx` 同事务提前结算与零双唤醒**：
   `event_waits` 表不设冗余的取消列，而是依靠局部索引 `idx_event_waits_active_match (state, wait_kind, match_ref_id) WHERE state = 'active'`。无论是注册时目标已完结（`checkAlreadySettledInTx` 直接落为 `resolved_by_event`），还是委派完结/邮件回复发生，业务 `WriteTx` 都会在同一 SQLite `BEGIN IMMEDIATE` 事务内执行条件更新 `WHERE id = ? AND state = 'active'` 流转为 `resolved_by_event`。后台超时巡检协程即使在同一毫秒触发，其 `WHERE state = 'active'` CAS 更新影响行数必为 `0`，从数据库事务层保证每个 `event_waits` 最多只唤醒目标会话一次。

---

## 4. 数据库结构与存储不变量

### 4.1 邮箱、委派与事件等待域 ER 图（对齐 `00001_init.sql`）

```mermaid
erDiagram
    sessions ||--o{ delegation_tasks : "coordinator_session_id CASCADE"
    delegation_tasks ||--o{ delegation_dispatches : "task_id CASCADE"
    delegation_dispatches ||--o| delegation_tasks : "active_dispatch_id DEFERRABLE"
    work_items ||--o{ delegation_tasks : "work_item_id SET NULL"
    worktrees ||--o{ worktree_leases : "worktree_id CASCADE"
    delegation_dispatches ||--o{ worktree_leases : "holder_dispatch_id SET NULL"
    bots ||--o{ bot_messages : "from_bot_id / to_bot_id RESTRICT"
    bot_messages ||--o{ mailbox_deliveries : "message_id CASCADE"
    sessions ||--o{ mailbox_deliveries : "session_id CASCADE"
    bots ||--o{ event_waits : "target_bot_id CASCADE"
    sessions ||--o{ event_waits : "target_session_id SET NULL"

    delegation_tasks {
        TEXT id PK "stask_*"
        TEXT swarm_id
        TEXT coordinator_session_id FK
        TEXT title
        TEXT spec_json
        TEXT status "pending|running|blocked|completed|failed|cancelled"
        TEXT active_dispatch_id FK
        TEXT assigned_bot_id FK
        TEXT assigned_session_id FK
        TEXT worktree_id FK
        TEXT result_json
        TEXT work_item_id FK
        INTEGER max_attempts "默认 3"
        INTEGER depth "默认 1, 上限 4"
        INTEGER revision
    }

    delegation_dispatches {
        TEXT id PK "sdsp_*"
        TEXT task_id FK
        TEXT run_id FK
        TEXT session_id FK
        TEXT bot_id FK
        INTEGER attempt "UNIQUE(task_id, attempt)"
        TEXT status "running|completed|failed|stale|cancelled"
        TEXT progress_note
        TEXT started_at
        TEXT ended_at
    }

    worktree_leases {
        TEXT worktree_id PK,FK
        TEXT holder_key PK
        TEXT holder_dispatch_id FK
        TEXT holder_session_id FK
        TEXT mode "exclusive | shared_readonly"
        TEXT acquired_at
        TEXT expires_at
    }

    bot_messages {
        TEXT id PK "bmsg_*"
        TEXT from_session_id FK
        TEXT from_bot_id FK
        TEXT to_session_id FK
        TEXT to_bot_id FK
        TEXT thread_id
        TEXT reply_to_msg_id FK
        TEXT kind "task|question|reply|broadcast|handoff|status"
        TEXT payload_json
        TEXT status "pending|delivered|consumed|expired"
        TEXT dispatch_id FK
        INTEGER hop_count
        INTEGER awaits_answer
    }

    mailbox_deliveries {
        TEXT session_id PK,FK
        TEXT message_id PK,FK
        TEXT operation_id
        TEXT delivered_at
    }

    event_waits {
        TEXT id PK "ewait_*"
        TEXT target_bot_id FK
        TEXT target_session_id FK
        TEXT work_item_id FK
        TEXT wait_kind "delegate_settled|mail_reply|timer|external_event"
        TEXT match_ref_id
        TEXT event_filter_json
        TEXT deadline_at
        TEXT prompt_note
        TEXT state "active|resolved_by_event|timed_out|cancelled"
        TEXT outcome_json
        TEXT resolved_at
    }
```

### 4.2 核心存储约束与不变量

1. **延迟外键支持同事务双向绑定**：`delegation_tasks.active_dispatch_id` 声明为 `REFERENCES delegation_dispatches(id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED`，允许单个 `WriteTx` 在同一事务内先后插入 `delegation_tasks` 与首条 `delegation_dispatches` 并回填 `active_dispatch_id`，提交时由 SQLite 强制校验引用完整性。
2. **工作树独占写锁局部唯一索引**：`worktree_leases` 上的局部唯一索引 `idx_worktree_leases_exclusive ON worktree_leases (worktree_id) WHERE mode = 'exclusive'` 由数据库引擎保证同一工作树同一时刻最多被一个 `exclusive` 写任务持有（冲突立即返 `409 common.resource_busy`），而只读审查任务可并发持有多个 `shared_readonly` 租约。
3. **邮箱幂等投递去重与跳数护栏**：`mailbox_deliveries` 以 `(session_id, message_id)` 为复合主键，确保重试或崩溃恢复时同一封 `bot_messages` 绝不会向同一目标会话重复注入两次；`bot_messages.hop_count` 记录自动回复转发跳数，防止多 Bot 自动响应形成无限消息环路。
4. **`status` 消息零唤醒物理不变量**：凡 `bot_messages.kind = 'status'` 的消息仅持久化入库并可选同步至关联 `work_items` 时间线（`ello mail send` 甚至直接拒绝 `--kind status --new-session` 组合），调度器层面对其永远不创建 `run_queue_items` 或新 `runs`。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 `/v1/` HTTP 路由契约

| 路由端点 | 允许角色 | 所需 Scope | 说明 |
| :--- | :--- | :--- | :--- |
| `POST /v1/mail/send`<br>`POST /v1/mail/ask`<br>`POST /v1/mail/inbox`<br>`POST /v1/mail/reply` | `local_admin`, `ui_client`, `agent_run` | `collab:mail` | 点对点发信、可选热等待提问（`timeout_seconds <= 3600`）、收件箱读取（支持 `mark_consumed` 与 `include_queued`）及关联唤醒回复 |
| `POST /v1/delegate/start`<br>`POST /v1/delegate/followup`<br>`POST /v1/delegate/{status,wait,done,cancel}` | `local_admin`, `ui_client`, `agent_run` | `collab:delegate` | 单条或批量委派启动、4 模式续跑、状态查询、短轮询等待（`<= 3600s`）、带产物句柄（`artifacts`）结单与强取消 |
| `POST /v1/waits`<br>`GET /v1/waits`<br>`POST /v1/waits/{wait_id}/cancel` | `local_admin`, `ui_client`, `agent_run` | `collab:wait` | 注册、列举或取消持久化事件/定时器等待（`timeout_seconds` 上限 `604800s` = 7 天） |
| `GET /v1/sessions/{sid}/delegations` | `local_admin`, `ui_client`, `agent_run` | `sessions:read` | 聚合父会话派出的子委派实时列表（供 `LiveDelegationPill` 与 CLI 消费；`agent_run` 仅可查自身及后代子会话） |
| `GET /v1/swarms/{swarm_id}/{tasks,messages}` | `local_admin`, `ui_client` | `api:read` | 按编排分组 `swarm_id` 分页只读审计委派任务与关联邮箱消息 |

### 5.2 实时流事件与 `ello` CLI 命令契约

- **Global SSE 事件**：`swarm.task_updated`、`swarm.dispatch_updated`、`bot.message_created`、`bot.message_consumed` 以及 `event_wait` 的 `entity.changed`，驱动前端 `change-sync-bridge.ts` 增量刷新委派胶囊、工作项关联链接与未读状态。
- **`ello` CLI 协作子命令速查**：

| CLI 命令 | 核心参数与典型用法 | 语义退出码 |
| :--- | :--- | :--- |
| `ello mail send` | `--to <bot> (--body '...' \| --body-file <p>) [--kind status\|question\|task\|handoff\|broadcast] [--item <wi_id>]` | `0` 成功；`2` 参数非法（如 `status` 配 `--new-session`）；`4` 目标 Bot 不存在 |
| `ello mail ask` | `--to <bot> --question '...' [--wait] [--timeout 180]`；不加 `--wait` 时引导立即结束回合等待唤醒 | `0` 成功（或拿到内联回复）；`6` 热等待超时 |
| `ello mail {inbox,reply}` | `inbox [--consume] [--include-queued]`；`reply <msg_id> --body '...'`（写 `NO_REPLY` 静默结单不唤醒对方） | `0` 成功；`4` 原消息不存在 |
| `ello delegate start` | `--to <bot> --title '...' [--instruction '...' \| --instruction-file <p>] [--worktree-mode none\|new_child\|existing_exclusive\|existing_shared_readonly] [--harness/--model/--thinking] [--wait-timeout 600]`；支持 `--stdin-jsonl` / `--stdin-lines` 批量扇出 | `0` 已派发；`2` 模型不在池内或超最大嵌套深度 `4`；`5` 工作树独占锁忙 |
| `ello delegate followup` | `<delegation_id> [--instruction '...'] [--to <new_bot>] [--fresh] [--wait-timeout 600]` | `0` 已续跑（返回 `session_reuse_mode`）；`4` 任务不存在 |
| `ello delegate {status,wait,done,cancel}` | `done <id> --status completed\|failed\|blocked [--summary '...']`；`cancel <id> [--reason '...']` | `0` 成功；`5` 过期派发冲突（`409 common.conflict`）或任务已终态；**`6` 取消未证实（`503 session.stop_unknown`）** |
| `ello wait {create,list,cancel}` | `create --kind delegate_settled\|mail_reply\|timer\|external_event [--ref <id>] [--timeout 600] [--note '...']` | `0` 成功；`2` 非 `timer` 漏传 `--ref` 或超 7 天上限 |

---

## 6. 关键工程取舍

1. **控制面「一切皆命名 Bot」+ 引擎内原生 Subagent 分层 vs 平台层自建匿名临时 Worker 池**
   - **取舍**：不在平台数据库中引入无身份的匿名临时 Worker 表，跨会话委派一律指向持久命名 Bot；单回合内的轻量并行检索则直接下放给各执行引擎自带的原生 Subagent。
   - **收益与代价**：创建新专业分工前需要先建立或通过 `bot_offer` 批准命名 Bot，但换来了极其清晰的权限审计、可持久复用的领域记忆，以及人类随时可点进任意子会话直接对话接管而不会迷失身份。
2. **默认 `worktree_mode="none"` + 按需工作树租约 vs 每次委派强制克隆/新建 Git Worktree**
   - **取舍**：未显式指定工作树模式时默认取 `none`（直接在目标 Bot 的 `$ELLO_HOME/bots/<bot_id>/workspace` 下运行），仅在并发改码或只读代码评审时按需声明 `new_child`、`existing_exclusive` 或 `existing_shared_readonly`。
   - **收益与代价**：调用方在派发代码修改任务时需显式指定工作树策略，但让调研、写作、运维诊断等非代码委派实现了零 Git I/O 开销，毫秒级即可拉起子会话。
3. **持久化 `event_waits` + `ResolveMatchingInTx` 结束回合释放槽位 vs 阻塞长连接 / Shell 循环轮询**
   - **取舍**：鼓励主控 Bot 在 `delegate start --wait-timeout` 或 `wait create` 后立刻结束当前运行回合，由 SQLite 事务在目标事件完成瞬间原子作废截止闹钟并重新唤醒主控。
   - **收益与代价**：主控跨越等待点会切分成两个独立的 `runs` 记录，但在长达数十分钟的子任务执行或人工审批期间，主控零内存驻留、零并发槽占用，且即使 `ello-server` 中途重启也不会丢失任何挂起中的等待契约。
4. **取消未证实诚实返回 `503 session.stop_unknown` vs 乐观改库返回 `200 OK`**
   - **取舍**：当操作系统子进程未能确认终止时，拒绝先改数据库状态或提前释放工作树租约，而是直接返回 `503` 可重试错误。
   - **收益与代价**：调用方偶尔需要处理 `503` 重试，但彻底杜绝了「界面显示已取消、新 Worker 拿到工作树开始写代码，结果半死不活的旧进程还在同一目录里乱改文件」的致命数据损坏风险。
