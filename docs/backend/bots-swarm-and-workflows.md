# 多 Bot 协作、WorkItem、Swarm、4 Harness 与工作流

- **源码入口**：`python/packages/ello/src/ello/services/bots/`、`services/bot_groups/`、`services/items/`、`services/swarm/`、`services/harness/`、`services/workflows/`、`services/runs/scheduler.py`
- **权威契约**：公开接口与 DTO 定义以 `docs/openapi.json` 为准；枚举和表结构以 `ello/models/enums.py`、`bot.py`、`bot_group.py`、`work_item.py`、`swarm.py`、`workflow.py` 为准
- **不可违反的边界**：删群绝不删 Bot；审批状态统一以 `inbox_items` 为准，绝不在 `work_items` 里双轨复制；WorkItem 树深上限 3 且依赖必须无环；4 个 Harness 全部走纯 CLI + `SKILL.md`，个人订阅制 CLI 工作流严禁并行重叠或高频（`< 15` 分钟）调度
- **相关文档**：[服务端控制面](./control-plane.md)、[权限引擎与统一收件箱](./permissions-and-inbox.md)、[外部渠道连接器](./connectors.md)、[配置、错误码与可观测性](../operations/config-errors-and-observability.md)
- **验证命令**：`cd python && uv run pytest tests/integration/test_control_plane_assembly.py -q`

---

## 1. 多 Bot 与多 Bot 群聊（`bot_groups`）

每个 Bot 在 `bots` 表中拥有独立 `handle`、默认 Harness（`native`/`claude`/`codex`/`agy`）、权限模式（默认 `inherit`）、记忆目录与项目授权（`bot_projects`）。只有同时满足 `enabled == 1`、`paused == 0`、`archived_at IS NULL` 的 Bot 才视为**有效成员**。

### 群聊持久化与隔离边界

多 Bot 群聊由 3 张表构成：`bot_groups`（群主表，主键 `bgrp_<ULID>`）、`bot_group_members`（有序成员表，按 `position` 排序）、`bot_group_messages`（群消息表，主键 `bgmsg_<ULID>`，状态 `pending | streaming | completed | failed`）。

- **删除隔离**：`DELETE /v1/bot-groups/{group_id}` 仅级联清理 `bot_group_members` 和 `bot_group_messages`，**绝不删除或修改 `bots` 表中的 Bot 本体**。
- **实时广播**：`bot_group` 与 `bot_group_message` 经 `change_events` 持久化后在 Global SSE 广播 `bot_group.created/updated/deleted` 与 `bot_group.message.created/updated`。

### 回复路由与安全回退规则

群聊支持 3 种默认回复策略（`reply_policy`）：`bot`（指定单个 Bot）、`all`（群内全部有效 Bot）、`mentioned_only`（仅被 `@` 提及才回复）。

1. **有效策略自动回退**：当群策略为 `bot`，但目标 `bot_id` 被移出群、删除（外键 `ON DELETE SET NULL`）、暂停、禁用或归档时，自动回退到按 `position` 排序的首位有效成员；若群内没有任何有效成员，则自动回退为 `mentioned_only`。
2. **发送消息时的目标 Bot 解析优先级**（只取群内有效成员，去重保序）：
   - **第一优先级（显式提及）**：先按请求体 `mentioned_bot_ids` 顺序匹配，再扫描正文中的 `@<handle>`（大小写不敏感、词边界匹配）。只要命中至少 1 位有效成员，直接覆盖群默认 `reply_policy`。
   - **第二优先级（群默认策略）**：未命中任何 `@` 提及才回落到有效 `reply_policy`（`mentioned_only` 返回空列表静默不触发；`all` 返回全部有效成员；`bot` 返回单个目标 Bot）。
3. **受界并发与故障隔离**：多 Bot 回复通过信号量限制并发（默认上限 `4`），并全部托管在 `RunTaskRegistry` 中（停机时有序取消）。每个 Bot 独立执行、独立落盘回复消息；单个 Bot 失败时写一条脱敏的 `status = 'failed'` 消息，不阻塞同批其他 Bot 回复。

---

## 2. 跨 Bot 工作项（`work_items`）

工作项域由 4 张表组成：`work_items`（`witem_<ULID>`）、`work_item_comments`（`wicmt_<ULID>`）、`work_item_links`（`wilnk_<ULID>`，可挂接 `session`/`inbox_item`/`swarm_task`/`swarm_dispatch`/`github_pr`/`github_issue`/`browser_tab`/`url`）和 `item_dependencies`（DAG 依赖边表）。

### 核心不变式与硬约束

- **零双轨审批态**：审批状态统一以 `inbox_items` 为准，不在 `work_items` 里重复存一份。`WorkItemView` 仅通过 `work_item_links.inbox_item_id` 或同 `session_id` 外键实时投影只读字段 `pending_inbox_count` 和 `pending_inbox_ids`；所有审批决议一律走 `POST /v1/inbox/{item_id}/resolve`。
- **最大树深 `MAX_ITEM_TREE_DEPTH = 3`**：根项深度 `1`、子项 `2`、孙项 `3`。创建或重挂 `parent_item_id` 时在 `BEGIN IMMEDIATE` 事务内校验父链深度 + 子树高度 `<= 3`，超限报 `400 ITEM_TREE_DEPTH_EXCEEDED`；父子成环报 `409 ITEM_HIERARCHY_CYCLE`。
- **DAG 依赖环检测**：数据库层约束 `CHECK (item_id <> depends_on_item_id)`；写入依赖边前在写事务内从 `depends_on_item_id` 出发做有界图遍历（单节点出边上限 `32`、遍历节点上限 `512`），一旦可达 `item_id` 立刻拒绝并返回 `409 ITEM_DEPENDENCY_CYCLE`（附 `cycle_path`）。
- **聚合进度环口径**：`progress` 统计子项各状态数量，但 **`cancelled` 子项不计入进度环分母**（完成率分母为 `total - cancelled`，分母为 `0` 时进度为 `0.0`）。
- **键集分页、乐观锁与跨 Bot 作用域**：列表严格走 `(updated_at DESC, id DESC)` Base64URL 键集游标（`limit` 1..200，默认 50）；`PATCH` 强制带 `expected_revision`（冲突报 `409 REVISION_CONFLICT`）；创建与评论支持 `Idempotency-Key`。内部接口 `/internal/v1/items/*` 复用 `RunTokenRegistry` + `swarm/guard.py`，Bot 只能操作自己是 `owner_bot_id`、`origin_bot_id` 或同 `swarm_id` 授权的工作项，越权报 `403 WORK_ITEM_SCOPE_FORBIDDEN`。

### `RunStatus` 与 `WorkItemStatus` 双状态机

```mermaid
stateDiagram-v2
    direction LR
    state "RunStatus (runs.status)" as RunSM {
        [*] --> queued
        queued --> running : "获得并发槽"
        queued --> cancelled : "取消排队"
        running --> waiting_for_user : "Inbox 审批挂起(释放槽)"
        running --> waiting_for_peer : "Mailbox 对等提问挂起(释放槽)"
        waiting_for_user --> running : "用户决议后重获槽"
        waiting_for_peer --> running : "收到对等回复后重获槽"
        running --> completed : "正常完成"
        running --> failed : "执行异常"
        running --> cancelled : "用户主动停止"
        running --> interrupted : "进程崩溃/重启恢复"
        waiting_for_user --> interrupted : "重启中断(可冷路径续跑)"
        waiting_for_peer --> interrupted : "重启中断"
    }
```

```mermaid
stateDiagram-v2
    direction LR
    state "WorkItemStatus (work_items.status)" as ItemSM {
        [*] --> planned
        planned --> in_progress : "开始执行"
        in_progress --> needs_you : "需 Owner 决策"
        in_progress --> waiting : "等待外部事件(带 waiting_note)"
        needs_you --> in_progress : "Owner 回复后继续"
        waiting --> in_progress : "外部条件满足"
        in_progress --> done : "满足 done_means"
        planned --> cancelled : "主动取消"
        in_progress --> cancelled : "主动取消"
        needs_you --> cancelled : "主动取消"
        waiting --> cancelled : "主动取消"
    }
```

---

## 3. Swarm 任务派发与 Bot 邮箱唤醒

Swarm 域由 `swarm_tasks`（`stask_`）、`swarm_dispatches`（`sdsp_`）和 `bot_messages`（`bmsg_`）三张表支撑，服务层分为 `SwarmService`（`services/swarm/service.py`）和 `MailboxService`（`services/swarm/mailbox.py`）。

- **原子 Fencing Token（防陈旧派发覆盖）**：每个 `swarm_task` 维护唯一的 `active_dispatch_id`。任务改派时会签发新的 `dispatch_id` 并把旧派发标为 `stale`；旧 Worker 再试图回报结果时被 `verify_dispatch_report_scope` 拦截并抛出 `StaleDispatchError`，彻底防止慢节点覆盖新结果。
- **严格作用域守卫（`swarm/guard.py`）**：运行中的 Bot 通过本机 Internal Bridge（`/internal/v1/swarm/*`、`/internal/v1/mail/*`）调用 Swarm/Mailbox，必须携带由 `RunTokenRegistry` 签发的 256-bit 单 Run 短令牌（Run 结束立即吊销），校验 `swarm_id`、`caller_bot_id` 与目标收件人。
- **信箱持久化投递与无死锁唤醒（`services/swarm/wakeup.py`）**：
  - `bot_messages` 支持 6 类消息：`task`、`question`、`reply`、`broadcast`、`handoff`、`status`，状态流转 `pending -> delivered -> consumed`（或 `expired`）。
  - 发送消息落盘后，通过 `RunScheduler.submit_message(..., trigger_kind="mailbox_wake")` 注入目标 Bot 会话（附带 W3C `traceparent` 透传链路）。
  - 若调用方发起同步对等提问（`ask`），会注册内存 `PeerWaiter` 并将自身 Run 切入 `waiting_for_peer` **主动释放并发槽**，避免多 Bot 互等时把并发池占满死锁；收到匹配 `reply_to_msg_id` 的回复后唤醒 Future 并重新申请并发槽继续执行。

### 多 Bot 群聊路由与 Swarm 协作全景

```mermaid
flowchart LR
    User["用户消息 / Owner 指令"] --> GroupAPI["POST /v1/bot-groups/{id}/messages"]
    GroupAPI --> Router{"群聊路由解析"}
    Router -->|"命中 @handle 或 mentioned_bot_ids"| Mentioned["目标有效 Bot 列表"]
    Router -->|"无提及: 按 effective reply_policy"| Policy["bot(带安全回退) / all / mentioned_only"]
    Mentioned --> Sem["受界并发执行 (默认上限 4)"]
    Policy --> Sem
    Sem --> GroupMsg["独立持久化 bot_group_messages"]

    Coord["协调者 Bot Run (ELLO_RUN_TOKEN)"] --> Bridge["Internal Bridge /internal/v1/swarm & /mail"]
    Bridge --> Guard["swarm/guard 作用域 + Fencing 校验"]
    Guard --> SwarmDB["SQLite: swarm_tasks / dispatches / bot_messages"]
    SwarmDB --> Wake["RunScheduler (trigger=mailbox_wake)"]
    Wake --> WorkerA["执行者 Bot A (独立 Session/Worktree)"]
    Wake --> WorkerB["执行者 Bot B (独立 Session/Worktree)"]
    WorkerA -->|"ask 挂起释放槽"| Waiter["PeerWaiter (waiting_for_peer)"]
    WorkerB -->|"ello mail reply"| Waiter
```

---

## 4. 4 Harness 纯 CLI + Skill 原则与并发调度

控制面通过 `HarnessRegistry`（`ello/services/harness/registry.py`）统一管理 4 个执行引擎，规范顺序固定为 **`native`、`claude`、`codex`、`agy`**：

- **纯 CLI + `SKILL.md` 原则**：外部引擎（`claude`、`codex`、`agy`）一律通过官方受控子进程 CLI 驱动，**绝不读取或复用外部 CLI 的私有登录态/密钥库**；所有控制面能力（工作项、Swarm、邮箱、浏览器等）通过注入 `ELLO_RUN_TOKEN` + `ello` CLI + 标准 `SKILL.md` 暴露给模型，不绑死私有 SDK。
- **技能统一发现（`SkillProbeService`）**：异步扫描 5 类技能目录并按优先级合并同名技能：**`project > bot > personal > plugin > builtin`**；保留完整多行描述与 `/skill:<name>` 斜杠命令镜像，单个损坏的 `SKILL.md` 只进入 `problems[]` 不中断扫描。
- **零全局串行锁并发调度（`RunScheduler`）**：
  - 按 `session_id` 粒度加锁（`WeakValueDictionary[str, asyncio.Lock]`），不同会话完全并行；
  - 同一会话运行中收到新消息时，按 `delivery_mode`（`auto | steer | queue`）写入 `run_queue_items`，支持运行中转向（`steer`）、排队插队（`promote`）与取消；
  - 内置 `ConcurrencyGate` 与 `HarnessConcurrencyPolicy`，对各 Harness 分别施加并发配额与防封号护栏；在等待人工审批（`waiting_for_user`）或对等回复（`waiting_for_peer`）时主动释放槽位。

---

## 5. 工作流自动化引擎（`WorkflowEngine`）

`WorkflowEngine`（`ello/services/workflows/service.py`）驱动定时与事件型后台自动化（表 `workflows`、`workflow_runs`）：

- **4 类触发器**：`cron`、`interval`、`event`、`manual`；防重叠策略支持 `skip`、`queue`、`parallel`；结果投递策略支持 `always`、`on_non_empty`、`on_alert`、`never`（可经 `OutboxDeliveryAdapter` 推送到外部渠道）。
- **零 Token 预检（`PrecheckRunner`）**：正式调用 LLM 前可先跑轻量的 `precheck_cmd`（受 `precheck_timeout_s` 限制），无变化直接把该次运行标为 `skipped_precheck`，零 Token 消耗。
- **个人订阅制 CLI 防封号合规硬门禁（`services/workflows/compliance.py`）**：
  - 对 `agy`、`claude`、`codex` 三个外部 CLI，只要认证模式不是 `api_key` 或 `enterprise_adc`（包含 `unknown`，遵循 **fail-closed**），即视为个人订阅制 CLI；
  - **两条不可绕过红线**：① 禁止 `overlap_policy = 'parallel'`；② `interval` 周期或 `cron` 最小间隔不得低于 **`900s`（15 分钟）**。违规直接抛出 `WorkflowComplianceError`（HTTP `400/403` `TOS_VIOLATION`），提示改用 `native`（官方 API Key）或调大间隔并配合 `precheck_cmd`。
