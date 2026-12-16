# 多 Bot 协作、WorkItem、Swarm 与工作流

> **Agent 速查卡**
> - **源码入口**：`server/biz/service/bot/`（`bot_service.go`、`folder_service.go`、`work_item_service.go`、`work_item_collab.go`、`work_item_gates.go`）、`server/biz/service/orchestrate/`（`swarm_*.go`、`mail_*.go`、`workflow_*.go`、`cron.go`）、`server/biz/service/session/scheduler*.go`
> - **关键数据表 / API**：`bots`、`bot_folders`、`work_items`、`work_item_comments`、`work_item_links`、`item_dependencies`、`swarm_tasks`、`swarm_dispatches`、`worktree_leases`、`verification_receipts`、`bot_messages`、`mailbox_deliveries`、`workflows`、`workflow_runs`、`once_waits`；公开契约见 `docs/openapi.json`
> - **不可违反的边界**：解散文件夹仅清空 `bots.folder_id`（`ON DELETE SET NULL`），绝不删除 Bot；审批状态只存在 `inbox_items`，绝不在 `work_items` 双轨复制；WorkItem 树深上限 `3` 且依赖 DAG 严禁成环；个人订阅制外部 CLI 工作流违规返回 **`422 WORKFLOW_CLI_COMPLIANCE_VIOLATION`**（区分 `Agy` 的 `403 TOS_VIOLATION`）
> - **核心验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./biz/service/bot/... ./biz/service/orchestrate/...`

---

## 1. 协作机制选型与前后端术语对照

| 业务场景 | 选用机制 | 核心原因 |
| :--- | :--- | :--- |
| 在侧栏把多个 Bot 按职责分组收纳、排序与批量已读 | **单层 Bot 文件夹（`bot_folders`）** | 轻量分类视图，支持拖拽重排与安全解散，不增加消息路由复杂度 |
| 跨 Bot 长期追踪可交付目标、拆子任务、挂 PR/会话链接、看进度环 | **工作项（`work_items`）** | 持久化任务树（深度 ≤ 3）、DAG 依赖、乐观锁与评论协作 |
| 协调者并行把子任务派发给多个执行者、支持改派与防陈旧回写 | **Swarm + 邮箱（`swarm_*` / `bot_messages`）** | 具备 `active_dispatch_id` 原子 Fencing、Worktree 租约、验收回执与无死锁 `waiting_for_peer` |
| 任何需要人工决策、危险命令审批、登录接管或失败告警的阻塞点 | **统一收件箱（`inbox_items`）** | 全局唯一审批数据源，带 `args_hash` 防篡改并主动释放运行并发槽 |

### 前后端术语对照

| 前端 UI 称呼 | 后端权威实体 / 状态 | 说明 |
| :--- | :--- | :--- |
| **Mission Control** | `GET /v1/items`（`work_items` 全览） | 跨 Bot 聚合视图，展示树形进度环与上游阻塞状态 |
| **Needs you**（待你决策） | `work_items.status = 'needs_you'` + `pending_inbox_ids` | 审批动作在 `inbox_items` 完成，`work_items` 仅做只读投影 |
| **等待用户审批** | `runs.status = 'waiting_for_user'` | Run 主动释放引擎并发槽，等待 `inbox_items` 决议 |
| **等待同伴回复** | `runs.status = 'waiting_for_peer'` | Run 主动释放引擎并发槽，等待 `bot_messages` 对等回复 |

---

## 2. Bot 注册表与单层文件夹分类（`bot_folders`）

- **数据模型与外键保护**：`bot_folders`（主键前缀 `bfld_`、名称长度 `1..64`、紧凑位序 `position >= 0`、乐观锁 `revision`）关联 `bots.(folder_id, folder_position)`；外键声明为 **`ON DELETE SET NULL`**。
- **解散零损隔离**：`DELETE /v1/bot-folders/:folder_id` 仅删除文件夹记录并将名下 Bot 复位到未分组区（`folder_id = NULL`、`folder_position = 0`），**绝不删除任何 Bot 及其记忆和会话**；同时广播 `bot` 与 `bot_folder` 增量事件。
- **原子重排与批量已读**：`POST /v1/bot-folders/reorder` 在单次 `WriteTx` 内完成紧凑重编号；`POST /v1/bot-folders/:folder_id/mark-read` 一次性将文件夹下未归档 Bot 的未读会话游标推进至最新序号并刷新侧栏聚合未读数。

---

## 3. 跨 Bot 工作项（`work_items`）

`server/biz/service/bot/work_item_*.go` 实现跨 Bot 持久化工作项体系：

- **字段约束与资源关联**：标题长度 `1..240`，评论正文 `1..16000`；`work_item_links` 支持关联 `session`、`inbox_item`（强绑定外键 `inbox_item_id`）、`swarm_task`、`swarm_dispatch`、`github_pr`、`github_issue`、`browser_tab`、`url` 8 类资源。
- **零双轨审批态**：所有审批决策一律经 `POST /v1/inbox/:item_id/resolve` 完成，`WorkItemView` 仅实时计算并投影只读字段 `pending_inbox_count` 与 `pending_inbox_ids`。
- **树深上限与 DAG 无环保护**：`work_items` 父子层级上限为 **`3`**，超限返回 `400 ITEM_TREE_DEPTH_EXCEEDED`，成环返回 `409 ITEM_HIERARCHY_CYCLE`。`item_dependencies` 在 `WriteTx` 内执行有界环检测，成环返回 `409 ITEM_DEPENDENCY_CYCLE`；`blocked_by_item_ids` 仅列出尚未处于 `done` 状态的上游依赖。
- **进度计算与关闭门禁**：计算子项完成率时，`cancelled` 子项不计入分母；关闭工作项时检查是否仍存在未完成关联项或活跃派发（`work_item_gates.go`），避免误关进行中的交付任务。
- **乐观锁与作用域隔离**：`PATCH /v1/items/:item_id` 强制校验 `expected_revision`（冲突报 `409 REVISION_CONFLICT`）；内部桥接路径 `/internal/v1/items/*` 严格校验调用方 Bot 作用域，越权报 `403 WORK_ITEM_SCOPE_FORBIDDEN`。

### `RunStatus` 与 `WorkItemStatus` 状态机

```mermaid
stateDiagram-v2
    direction LR
    state "RunStatus (runs.status)" as RunSM {
        [*] --> queued
        queued --> running : "获得引擎并发槽"
        queued --> cancelled : "取消排队"
        running --> waiting_for_user : "Inbox 审批挂起(释放槽)"
        running --> waiting_for_peer : "Mailbox 对等等待(释放槽)"
        waiting_for_user --> running : "审批决议后恢复"
        waiting_for_peer --> running : "收到同伴回复后恢复"
        running --> completed : "正常完成"
        running --> failed : "执行失败"
        running --> cancelled : "主动取消"
        running --> interrupted : "进程重启中断"
    }
```

```mermaid
stateDiagram-v2
    direction LR
    state "WorkItemStatus (work_items.status)" as ItemSM {
        [*] --> planned
        planned --> in_progress : "开始执行"
        in_progress --> needs_you : "需人工决策"
        in_progress --> waiting : "等待外部条件"
        needs_you --> in_progress : "收到人工回复"
        waiting --> in_progress : "条件达成"
        in_progress --> done : "满足完成标准"
        planned --> cancelled : "取消"
        in_progress --> cancelled : "取消"
        needs_you --> cancelled : "取消"
        waiting --> cancelled : "取消"
    }
```

---

## 4. Swarm 任务派发、Fencing Token 与 Bot 邮箱

多个 Bot 并行协作时，如果旧派发超时后突然恢复并提交结果，可能覆盖改派后新执行者的正确产出。`server/biz/service/orchestrate/swarm_*.go` 通过数据库级 Fencing 与租约机制杜绝这类竞态：

1. **原子 Fencing（`swarm_fencing.go`）**：每个 `swarm_tasks` 维护唯一的 `active_dispatch_id`。执行 `reassign` 时生成新的 `sdsp_<ULID>` 并将旧派发标记为 `stale`；任何 `submit` / `review` / `complete` 回写都在 `WriteTx` 内校验 `dispatch_id == active_dispatch_id`，不匹配立即返回 `409 STALE_DISPATCH`。
2. **Worktree 独占租约与验收回执**：通过 `worktree_leases` 防止多个并发执行者同时改写同一 Worktree，通过 `verification_receipts` 记录审查/测试验证凭证，并通过 `swarm_telemetry_summaries` 汇总整组协作耗时与 Token 消耗。
3. **Bot 邮箱与无死锁唤醒（`mail_*.go`）**：
   - `bot_messages` 支持 `task`、`question`、`reply`、`broadcast`、`handoff`、`status` 六类消息，并经 `mailbox_deliveries` 追踪每个收件人的送达状态；
   - 发起 `ello mail ask --wait` 时，当前 Run 切入 `waiting_for_peer` 并**立即释放引擎并发槽**，避免多 Bot 互相等待占满全局并发槽导致死锁；收到 `ello mail reply` 时在线热路径直接唤醒，若期间控制面曾重启则由冷路径作为异步唤醒消息重新拉起会话继续执行。

```mermaid
sequenceDiagram
    participant Coord as "协调者 Bot"
    participant Swarm as "SwarmService (active_dispatch_id)"
    participant BotA as "执行者 A (sdsp_1)"
    participant BotB as "执行者 B (sdsp_2)"

    Coord->>Swarm: "ello swarm spawn -> active_dispatch_id = sdsp_1"
    Swarm-->>BotA: "派发任务 (ELLO_DISPATCH_ID=sdsp_1)"
    Note over BotA: 执行者 A 超时无响应
    Coord->>Swarm: "ello swarm reassign -> sdsp_1 标 stale, active = sdsp_2"
    Swarm-->>BotB: "改派接手 (ELLO_DISPATCH_ID=sdsp_2)"
    BotB->>Swarm: "ello swarm complete (sdsp_2 == active)"
    Swarm-->>Coord: "校验通过 -> 落库结果并通知协调者"
    BotA->>Swarm: "迟到提交 complete (sdsp_1 != active)"
    Swarm-->>BotA: "409 STALE_DISPATCH (保护新结果不被覆盖)"
```

---

## 5. 工作流自动化与一次性等待（`WorkflowEngine` + `once_waits`）

`server/biz/service/orchestrate/workflow_*.go` 与 `cron.go` 实现后台自动化调度：

- **4 类触发器与策略**：支持 `cron`（IANA 时区）、`interval`、`event`（响应系统或 GitHub/连接器事件，如 `POST /v1/workflows/events/:event_name`）、`manual`；防重叠支持 `skip` / `queue` / `parallel`；投递支持 `always` / `on_non_empty` / `on_alert` / `never`。
- **零 Token 预检（`workflow_precheck_exec.go`）**：正式调用模型前可执行轻量预检命令，条件不满足直接记为 `skipped_precheck`，不消耗模型 Token；预检命令本身受严格安全过滤，禁止未授权解释器或危险 Shell 绕过。
- **一次性事件/超时等待（`once_waits`）**：支持订阅特定事件（如 PR 合并或 CI 完成）并附加最晚截止时间，事件到达或到期后触发一次即自动完成，免去轮询脚本。
- **个人订阅制外部 CLI 合规门禁（`workflow_compliance.go`）**：
  - 对 `agy`、`claude`、`codex` 三个外部引擎，只要认证模式不是 `api_key` 或 `enterprise_adc`（包含未知状态，遵循默认拒绝），一律禁止 `overlap_policy = 'parallel'` 且最小触发间隔不低于 **900 秒（15 分钟）**；
  - 违规直接返回 **`422 WORKFLOW_CLI_COMPLIANCE_VIOLATION`**（区分运行期触发厂商条款保护的 `403 TOS_VIOLATION`）。

```mermaid
stateDiagram-v2
    direction LR
    state "WorkflowRunStatus (workflow_runs.status)" as WfSM {
        [*] --> queued
        queued --> prechecking : "配置了 precheck_cmd"
        queued --> running : "无预检直接执行"
        prechecking --> skipped_precheck : "预检无变化 (零 Token)"
        prechecking --> running : "预检通过 -> 调度 Bot 执行"
        prechecking --> failed : "预检异常或超时"
        running --> completed : "执行成功 -> 按策略投递"
        running --> failed : "执行失败 -> 按策略建 Inbox 告警"
    }
```
