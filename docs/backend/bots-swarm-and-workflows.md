# 多 Bot 协作、WorkItem、Swarm 与工作流

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/services/{bots,bot_folders,items,swarm,workflows}/` 与 `services/runs/scheduler.py`
> - **关键数据表 / API**：`bots`、`bot_folders`、`work_items`、`work_item_comments`、`work_item_links`、`item_dependencies`、`swarm_tasks`、`swarm_dispatches`、`bot_messages`、`workflows`、`workflow_runs`；公开契约见 `docs/openapi.json`
> - **不可违反的边界**：解散文件夹仅清空 `bots.folder_id`（`ON DELETE SET NULL`），绝不删 Bot；审批状态只存 `inbox_items`，绝不在 `work_items` 双轨复制；WorkItem 树深上限 `3` 且依赖严禁成环；个人订阅制外部 CLI 工作流违规报 **`422 WORKFLOW_CLI_COMPLIANCE_VIOLATION`**（区分 `AgyHarness` 的 `403 TOS_VIOLATION`）；4 Harness 底层协议与并发护栏见 [多 Harness 执行协议](./harness-protocols.md)
> - **核心验证命令**：`cd python && uv run pytest tests/unit/bot_folders/ tests/unit/services/swarm/ tests/unit/services/workflows/ tests/unit/services/test_be_wave2_items_files_git.py -q`

---

## 1. 协作机制选型与前后端术语对照

新同学或 Coding Agent 经常分不清“什么时候用文件夹分类、什么时候建 WorkItem、什么时候拉 Swarm、什么时候进 Inbox”。先看两张速查表再读细节：

### 多 Bot 协作选型表

| 场景 | 该用什么 | 为什么 |
| :--- | :--- | :--- |
| 在左侧栏把几十个 Bot 按业务线或职责分组收纳、批量标记已读 | **单层 Bot 文件夹（`bot_folders`）** | 纯组织分类视图，支持拖拽排序与安全解散撤销，绝不引入复杂多方路由 |
| 长期跟踪一个可交付目标、拆子任务、挂 PR/会话链接、给 Owner 看进度环 | **工作项（`work_items`）** | 跨 Bot 持久交付清单，支持 3 层树、DAG 依赖、乐观锁与进度环 |
| 一个协调者 Bot 需要并行把任务派发给多个子 Bot 执行、改派并汇总结果 | **Swarm + 邮箱（`swarm_*` / `bot_messages`）** | 具备 Fencing Token 防旧结果覆盖、无死锁 `waiting_for_peer` 唤醒与管道批量扇出 |
| 任何需要人类拍板、审批危险命令、处理登录/2FA 或失败告警的阻塞点 | **统一收件箱（`inbox_items`）** | 全局唯一审批真源，带 `args_hash` 防篡改与并发槽释放 |

### 前后端术语对照表

| 前端 UI 称呼 | 后端权威实体 / 状态 | 说明 |
| :--- | :--- | :--- |
| **Mission Control**（全局总控） | `GET /v1/items`（`work_items` 全览） | 跨 Bot 聚合视图，展示树形进度环与上游阻塞状态 |
| **Needs you**（待你决策） | `work_items.status = 'needs_you'` + `pending_inbox_ids` | 审批动作本身仍在 `inbox_items` 完成，`work_items` 只做只读投影 |
| **ItemDetailView** | `GET /v1/items/{item_id}`（`WorkItemDetailView`） | 聚合子项摘要、依赖列表、8 类资源链接与只读 `pending_inbox_ids` |
| **等待用户审批中** | `runs.status = 'waiting_for_user'` | Run 已主动释放并发槽，等待 `inbox_items` 决议 |
| **等待其他 Bot 回复中** | `runs.status = 'waiting_for_peer'` | Run 已主动释放并发槽，等待 `bot_messages` 对等回复 |

---

## 2. 多 Bot 与单层 Bot 文件夹分类（`bot_folders`）

**防什么事故**：如果解散文件夹时级联删掉旗下 Bot，会把整个 Bot 的记忆和历史会话一锅端；如果多个客户端同时拖拽重排文件夹而缺少紧凑位序重编号，排序位序会漂移错乱。

### 持久化、字段约束与排序口径

- **表结构与外键安全**：`bot_folders`（主键前缀 `bfld_<ULID>`，名称 `name` 长度 **`1..64`**，紧凑位序 `position >= 0`，乐观锁 `revision`）配合 `bots.(folder_id, folder_position)`；外键 `bots.folder_id -> bot_folders.id` 声明为 **`ON DELETE SET NULL`**。
- **解散零损隔离**：`DELETE /v1/bot-folders/{folder_id}` 只删除文件夹行并重置曾属该文件夹 Bot 的 `folder_id = NULL` / `folder_position = 0`，同时广播 `bot` 与 `bot_folder` 增量事件，**绝不删除任何 Bot**；前端支持一键撤销（重建文件夹并经 `bot_ids` 原子复原归属）。
- **排序与批量已读**：文件夹列表按 `(position ASC, created_at ASC, id ASC)` 排序，`POST /v1/bot-folders/reorder` 在单一 `BEGIN IMMEDIATE` 事务内紧凑重排；`POST /v1/bot-folders/{folder_id}/mark-read` 一次性将文件夹内未归档 Bot 的未读会话推进至 `latest_seq` 并广播 `session` 与 `bot_folder` 增量事件，同步刷新侧栏折叠态未读聚合标。

---

## 3. 跨 Bot 工作项（`work_items`）

**防什么事故**：如果把审批状态既存在 `inbox_items` 又复制一份在 `work_items`，一旦用户从收件箱或外部 IM 点了同意，两边状态就会分裂；如果不限制树深和依赖环，前端渲染嵌套树或调度器解析依赖时会直接死循环栈溢出。

### 核心规则与边界细节

- **字段长度与 8 类关联（`work_item_links`）**：`title` 长度 **`1..240`**，评论 `body` 长度 **`1..16000`**；`work_item_links.link_kind` 支持 8 种类型：`session`、`inbox_item`（强绑定外键 `inbox_item_id`）、`swarm_task`、`swarm_dispatch`、`github_pr`、`github_issue`、`browser_tab`、`url`。
- **零双轨审批态**：审批状态只存 `inbox_items` 一份真源。`WorkItemView` 实时只读投影 `pending_inbox_count` 和 `pending_inbox_ids`；所有决议一律走 `POST /v1/inbox/{item_id}/resolve`。
- **树深上限 3 与外键保护**：`MAX_ITEM_TREE_DEPTH = 3`（根 `1`、子 `2`、孙 `3`），超限报 `400 ITEM_TREE_DEPTH_EXCEEDED`，父子成环报 `409 ITEM_HIERARCHY_CYCLE`。删除工作项时，若存在未终态子项或被其他项阻塞依赖，受外键 `ON DELETE RESTRICT` 与服务层校验阻断返回 **`409`**（除非显式走受控强制参数）。
- **DAG 依赖环检测与 `blocked_by_item_ids`**：数据库层 `CHECK (item_id <> depends_on_item_id)`；写入依赖边前在 `BEGIN IMMEDIATE` 事务内有界遍历（单节点出边上限 `32`、遍历节点上限 `512`），成环报 `409 ITEM_DEPENDENCY_CYCLE`（附 `cycle_path`）。详情视图中的 **`blocked_by_item_ids`** 仅包含**尚未处于 `done` 状态**的上游依赖 ID。
- **进度环与游标方向差异**：`progress` 计算完成率时 **`cancelled` 子项不计入分母**（分母为 `total - cancelled`，分母为 `0` 时进度为 `0.0`）。全局列表 `GET /v1/items` 使用**降序**键集游标 `(updated_at DESC, id DESC)`，而工作项评论按时间线阅读使用**升序**游标 `(created_at ASC, id ASC)`。
- **乐观锁、幂等与实时事件**：`PATCH /v1/items/{item_id}` 强制携带 `expected_revision >= 1`（冲突报 `409 REVISION_CONFLICT`）；`POST /v1/items` 与 `POST /v1/items/{item_id}/comments` 支持 `Idempotency-Key`（同键异体报 `409 IDEMPOTENCY_CONFLICT`）。所有变更在 Global SSE 广播 **`work_item.updated`**，其 `scope` 至少包含 `{"bot_id": owner_bot_id, "item_id": id}`（可选 `project_id`、`session_id`）。内部接口 `/internal/v1/items/*` 经 `swarm/guard.py` 严控跨 Bot 作用域，越权报 `403 WORK_ITEM_SCOPE_FORBIDDEN`。

```bash
# 带 Idempotency-Key 创建工作项，并用 expected_revision 乐观锁更新
curl -sS -X POST "$ELLO_URL/v1/items" \
  -H "Authorization: Bearer $ELLO_TOKEN" \
  -H "Idempotency-Key: create-item-001" \
  -H "Content-Type: application/json" \
  -d '{"owner_bot_id":"bot_01...","title":"补齐实时流协议文档","done_means":"单测全绿且链接有效"}'

curl -sS -X PATCH "$ELLO_URL/v1/items/witem_01..." \
  -H "Authorization: Bearer $ELLO_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"expected_revision":1,"status":"in_progress"}'
```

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
        waiting_for_user --> running : "决议后重获槽"
        waiting_for_peer --> running : "收到回复后重获槽"
        running --> completed : "正常完成"
        running --> failed : "执行异常"
        running --> cancelled : "主动停止"
        running --> interrupted : "进程崩溃/重启"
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
        in_progress --> waiting : "外部等待(带 waiting_note)"
        needs_you --> in_progress : "Owner 回复"
        waiting --> in_progress : "外部条件满足"
        in_progress --> done : "满足 done_means"
        planned --> cancelled : "取消"
        in_progress --> cancelled : "取消"
        needs_you --> cancelled : "取消"
        waiting --> cancelled : "取消"
    }
```

---

## 4. Swarm 任务派发、Fencing Token 与邮箱唤醒

**真实竞态案例（为什么必须有 Fencing Token）**：协调者把“修 Bug #42”派发给 Bot A（`sdsp_1`），Bot A 因为网络卡顿 5 分钟没动静，协调者调用 `reassign` 把任务改派给 Bot B（`sdsp_2`）并很快合并了正确补丁；此时卡顿的 Bot A 突然醒了，把一份过时的旧结果提交给 `swarm/complete`。如果没有 Fencing Token，Bot A 就会把 Bot B 的新结果直接覆盖掉。

`SwarmService`（`services/swarm/service.py`）用数据库里 `swarm_tasks.active_dispatch_id` 根治这类竞态：每次改派都会生成新的 `sdsp_<ULID>` 并把旧派发标为 `stale`，任何汇报都必须经 `verify_dispatch_report_scope` 比对 `dispatch_id == active_dispatch_id`，不匹配立即抛 `StaleDispatchError`。

- **Unix 管道批量扇出（`cli/swarm_cli.py`）**：`ello swarm spawn` 除了单任务派发，还原生支持 `--stdin-lines`（配合 `--to` 和 `--title-template` 按行扇出）与 `--stdin-jsonl`（按行读取 JSONL 规格批量扇出），让协调者用标准 Shell 管道一键并行化几十个文件审计。
- **信箱唤醒与 `PeerWaiter` 热/冷路径（`services/swarm/wakeup.py`）**：
  - `bot_messages` 支持 6 类消息（`task`/`question`/`reply`/`broadcast`/`handoff`/`status`），落盘后经 `RunScheduler.submit_message(..., trigger_kind="mailbox_wake")` 注入目标会话并透传 W3C `traceparent`；
  - **热路径（在线挂起）**：发起 `ello mail ask` 时注册内存 `PeerWaiter`，将当前 Run 切为 `waiting_for_peer` **主动释放并发槽**（防止多 Bot 互等把全局 6 个并发槽占满死锁）；目标 Bot 执行 `ello mail reply` 时直接唤醒 Future 并重新竞争槽位；
  - **冷路径（重启恢复）**：若等待期间控制面重启，回复落盘后无活跃内存 waiter，则直接作为 `mailbox_wake` 异步投递回原会话重新拉起 Run 继续处理。

```mermaid
sequenceDiagram
    participant Coord as "协调者 Bot"
    participant Swarm as "SwarmService (active_dispatch_id)"
    participant BotA as "Bot A (sdsp_1)"
    participant BotB as "Bot B (sdsp_2)"

    Coord->>Swarm: "ello swarm spawn -> active_dispatch_id = sdsp_1"
    Swarm-->>BotA: "派发执行 (注入 ELLO_DISPATCH_ID=sdsp_1)"
    Note over BotA: Bot A 网络卡顿超时
    Coord->>Swarm: "ello swarm reassign -> sdsp_1 标 stale, active_dispatch_id = sdsp_2"
    Swarm-->>BotB: "接手执行 (注入 ELLO_DISPATCH_ID=sdsp_2)"
    BotB->>Swarm: "ello swarm complete (sdsp_2 == active)"
    Swarm-->>Coord: "校验通过 -> 落盘完成结果"
    BotA->>Swarm: "迟到回报 complete (sdsp_1 != active)"
    Swarm-->>BotA: "拒绝! StaleDispatchError (保护新结果不被覆盖)"
```

### Swarm 与 Bot 邮箱协作全景

```mermaid
flowchart LR
    Coord["协调者 Run"] --> Bridge["Internal Bridge /swarm & /mail"]
    Bridge --> Guard["swarm/guard 作用域 + Fencing 校验"]
    Guard --> Wake["RunScheduler (mailbox_wake)"]
    Wake --> W1["执行者 A (独立 Session/Worktree)"]
    Wake --> W2["执行者 B (独立 Session/Worktree)"]
    W1 -->|"mail ask 释放槽"| Waiter["PeerWaiter (waiting_for_peer)"]
    W2 -->|"mail reply"| Waiter
```

---

## 5. 工作流自动化引擎（`WorkflowEngine`）

`WorkflowEngine`（`services/workflows/service.py`）负责定时与事件驱动的后台任务：

- **4 类触发器与防重叠**：支持 `cron`（IANA 时区）、`interval`、`event`（订阅系统事件触发）、`manual`；防重叠策略支持 `skip`、`queue`、`parallel`；投递策略支持 `always`、`on_non_empty`、`on_alert`、`never`（可经 `OutboxDeliveryAdapter` 推送到外部 IM）。
- **零 Token 预检（`PrecheckRunner`）**：正式调用模型前先执行轻量 `precheck_cmd`（受 `precheck_timeout_s` 限制），条件未满足直接进入 `skipped_precheck`，零 Token 消耗。
- **免打扰与重启补跑**：配合 `config.toml` 的 `[quiet_hours]`（默认 `23:00`–`08:00`）抑制夜间主动推送，以及 `[timers] schedule_catchup_hours`（默认 `12h`）处理停机窗口内错过的定时触发。
- **个人订阅制 CLI 合规硬门禁（`services/workflows/compliance.py`）**：
  - 对 `agy`、`claude`、`codex` 三个外部 CLI，只要认证模式不是 `api_key` 或 `enterprise_adc`（包含 `unknown`，遵循 **fail-closed**），一律禁止 `overlap_policy = 'parallel'` 且最小触发间隔不得低于 **`900s`（15 分钟）**；
  - 违规直接抛出 `WorkflowComplianceError`，返回 **`HTTP 422 WORKFLOW_CLI_COMPLIANCE_VIOLATION`**（注意区分 `AgyHarness` 运行期命中厂商 ToS 告警时触发的 `HTTP 403 TOS_VIOLATION`）。

```mermaid
stateDiagram-v2
    direction LR
    state "WorkflowRunStatus (workflow_runs.status)" as WfSM {
        [*] --> queued
        queued --> prechecking : "配置了 precheck_cmd"
        queued --> running : "无预检直接执行"
        prechecking --> skipped_precheck : "预检返回无变化 (零 Token)"
        prechecking --> running : "预检通过 -> 调度 Bot 执行"
        prechecking --> failed : "预检命令异常/超时"
        running --> completed : "执行成功 -> 按 delivery_policy 投递"
        running --> failed : "执行失败 -> 视策略建 fail Inbox"
    }
```
