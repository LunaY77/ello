# 跨 Bot 邮箱、实时委派感知与委派任务编排规范

## 1. 业务背景与概念边界

当多个专业化 Bot（如总控 `lead`、研发 `developer`、审查 `reviewer`）协同交付复杂工程需求时，既需要轻量灵活的点对点问答与交接，又需要带防覆盖保护、工作树互斥锁和客观测试门禁的主从并行编排。Ello 提供两套协同原语：**跨 Bot 邮箱（`ello mail`）** 与 **委派任务编排（`ello delegate`）**（辅以持久化条件等待 `ello wait`），并在界面层保持极度克制——不堆砌重型拓扑连线画布，统一通过主会话底部的实时委派感知三件套（`LiveDelegationPill` / `LiveDelegationPopover` / `DelegatedSessionPeekPane`）、无框对话流委派行（`DelegationStreamRow`）、左侧栏来源会话标记，以及居中宽列表总控台（`MissionControlPage`）配全局唯一一叠浮层（`LiveDeckOverlay` / `DeckDialog`）呈现完整协作脉络。

两套原语按控制粒度清晰分工：
- **跨 Bot 邮箱（`ello mail`）**：面向对等通信、一次性事实询问（`ask --wait`）、会话级工作移交（`handoff`）与静默进展记录（`status`），以消息投递和 `80ms` 合批唤醒为核心。
- **委派任务编排（`ello delegate`）**：面向总控拆解并行子任务（`start` / `followup` / `status` / `wait` / `done` / `cancel`）、独占工作树租约（`worktree_leases`）、超时改派防旧结果覆盖（`active_dispatch_id` Fencing）与可验证产物回报。

**功能范围**：
- **当前覆盖**：6 类邮箱消息与防回声循环机制（`status` 与 `--wake=false` 静默落库零幽灵委派会话、三阶段投递状态机 `pending -> queued -> consumed` 并在 `ello mail inbox` / `ello delegate status` 完整透出 `delivery_state`、`queued_at`、`queued_reason`、`queue_item_id` 与 `coordinator_wake`）、隔离委派会话路由与左侧栏 `← <sourceBot>` 展示、同会话 `80ms` 合批 `[mail:batch count=N]` 唤醒与前端多封拆条解包、对话流 `N updates` 统一活动流（`session.activity` `mail`/`swarm` 域）、后端聚合接口 `GET /v1/sessions/:sid/delegations` 与前端实时委派感知三件套（`LiveDelegationPill` 脉搏胶囊 + `LiveDelegationPopover` 协作者清单 + `DelegatedSessionPeekPane` 分屏实时围观与直接插话）、`ello mail ask --wait` 与 `ello delegate wait` 同步让槽等待原语（`ReleaseLLMSlot` / 同 turn 毫秒级唤醒）、`PrioritySwarmCritical` 关键唤醒高优调度与 `LiveSteer` 安全步边界实时转向（含 AGY 长驻 ACP 跨轮保活与空闲期响应式路由）、超过 `30s` 的 `wake_delivery_delayed` 结构化告警、Swarm 任务/派发双层状态机、服务重启孤儿 `running` 任务自动恢复与 `active_run_status` 对齐、`awaiting_verification` 独立评审态立即唤醒协调者与 `active_receipt_id`/`verification_policy` 透出、`ello delegate cancel` 真实终止运行/排队 Run、`VerificationPolicy` 工作区前置校验与 `expected_outputs` 产物门禁、统一前缀的 `worktree_leases` 互斥锁、DAG 下游就绪自动派发与 Coordinator 完工自动唤醒、结构化验收回执与独立复审、以及居中宽列表 `MissionControlPage`（2 层父子协作树 + `B`/`/`/`j`/`k`/`Enter`/`⌘⇧U` 键盘分诊）与全局唯一一叠 `LiveDeckOverlay` 内的关联会话/PR 跳转与验收时间线。
- **明确边界**：不提供独立的节点连线拓扑大画布或右侧推挤工作项抽屉，不做多 Bot 自由群聊室，禁止状态汇报自动唤醒对方造成客套死循环，禁止执行者绕过验收门禁或自行审核本人产出。

---

## 2. 界面布局与交互主链路

### 2.1 实时委派感知、隔离委派会话与分屏围观

![主控会话实时委派感知与分屏围观：左分屏展示底部 LiveDelegationPill 委派脉搏胶囊与无框委派行，右分屏并排展开 DelegatedSessionPeekPane 实时观看队友进展](./assets/p10-mailbox-delegation-session.png)

1. **隔离委派会话与左栏动态浮出**：
   - 当 `lead` 向 `developer` 发送 `task`、`question`、`handoff` 或派发 Swarm 任务时，系统默认在 `developer` 名下复用或创建一条 `session_kind = 'delegation'` 的隔离委派会话（自动继承源项目的 `project_id` 与目标 `worktree_id`），绝不把子任务上下文混入 `developer` 与人类长期交流的 `Home` 主会话。
   - 委派会话处于活跃运行或已在工作台打开时，自动浮现在左侧栏 `LiveAppSidebar` 中 `developer` 下方，并在标题旁标注纯名来源 `← lead`（全链路零 `@` 前缀）。
2. **对话流无框 `DelegationStreamRow`、`N updates` 活动流与三阶段投递状态**：
   - 单封 `[mail:<kind>]`、`[swarm:task]`（均携带完整 `from`、`from_bot_id`、`from_session_id`）及 `80ms` 合批 `[mail:batch count=N]` 唤醒消息进入目标会话后，由 `event-input` 解析器拆解为干净的无外框流式行，隐藏底层机器头、`msg_id`、`---` 分隔符与原始 JSON；同时主发起会话中通过 `session.activity` 统一写入结构化 `mail` / `swarm` 事件并渲染为折叠式 `N updates` 活动流（附最新状态摘要与直跳链接）。
   - **三阶段投递状态机（`pending -> queued -> consumed`）**：当目标会话空闲且成功启动新 Run 或通过 `LiveSteer` 注入活跃 Run 时，服务端同步将消息置为 `status = 'consumed'`（落库 `delivered_at` 与 `consumed_at`）；若目标会话正忙于不可抢占步而排入 `run_queue_items`，服务端严禁提前标 `consumed`，仅记录 `bot_messages.queued_at` 并将 `mailbox_deliveries.operation_id` 绑定为 `queue_item_id`，直到底层调度器真正消费该队列项进入 Run 时才原子跃迁为 `consumed`（队列项被取消则清除占位与 `queued_at` 回到 `pending`；若目标 Agent 提前调用 `ello mail inbox --consume/--mark-consumed` 读取并消费了排队邮件，服务端同步取消对应的 `run_queue_item` 杜绝 turn 结束后重复唤醒）。
   - **交互分区**：点击发件人头像或名称直接跳转到发起该消息的源会话（`from_session_id`）；点击该行其余区域原地展开完整任务指令或多封合批来信明细。
3. **主控会话实时委派感知三件套（`LiveDelegationPill` → `LiveDelegationPopover` → `DelegatedSessionPeekPane`）**：
   - **底部脉搏胶囊（`LiveDelegationPill`）**：锚定于主会话输入框正上方 `8px`（与滚离视口的 `ScrolledAwayDecisionPill` 水平单行并排共存，宽度 `< 520px` 时自动精简次要文案）。展示当前会话下属活跃委派队友的叠放头像、运行中/等待确认/已完成计数；委派清单为空时完全隐藏不占空间，全部完成时收敛为安静绿勾胶囊；支持快捷键 **`Alt+Shift+D`**（macOS `Option+Shift+D`）一键展开/收起。
   - **上弹协作者清单（`LiveDelegationPopover`）**：最大宽 `600px`，列表区支持 `max-h-[340px]` 内部滚动与键盘 `↑`/`↓`/`Enter`/`Esc` 导航（展开时自动避让 Electron 原生浏览器），逐行展示队友头像、纯名、当前状态（运行中/等待确认/失败/已完成）、已耗时、子 Worker 数与待确认决策摘要，每行提供 **「分屏围观」** 与 **「打开完整会话 ↗」** 动作。
   - **右侧分屏实时围观面板（`LiveDelegationPeekPane` / `DelegatedSessionPeekPane`）**：点选某队友「分屏围观」后在当前会话的 `SplitWorkbenchCanvas` 右侧格并排打开，绝不离开主控对话；顶部展示队友头像、纯名、任务标题、多队友快速切台与「完整会话 ↗」，中区实时流式呈现委派指令、工具步骤、助手叙述、实时终端输出块、Diff 改动统计与待确认决策卡（中性底面 + `6px` 暖琥珀点），底部提供独立输入框可直接对被委派队友发消息、运行中插队或停止。

### 2.2 全局总控台（`MissionControlPage`）与全局唯一一叠（`LiveDeckOverlay`）内的协作追踪

![全局总控台与全局唯一一叠浮层联动：居中宽列表呈现 2 层协作树与待拍板队列，一叠浮层集中展示关联委派会话、PR 跳转链接、机器验收回执与右侧决策区](./assets/p10-swarm-item-detail-links.png)

1. **居中宽列表总控台（`MissionControlPage`）**：
   - `/mission-control` 采用中性 `--floor` 与居中 `max-w-[1000px]` 分组 `--paper` 卡片列表（无右侧推挤抽屉），按 `等你处理 → 进行中 → 等待中 → 已规划 → 折叠已完成` 分组呈现覆盖全深度的工作项与 2 层父子协作树（`1px` L 形树状导轨）。
   - 支持全键盘高速分诊：`B` 按 Bot 筛选、`/` 聚焦搜索、`j` / `k` 上下移动焦点行、`Enter` 直开全局唯一一叠、`⌘⇧U` 从全站任意页面急跳最紧急的待拍板事项；关闭一叠后焦点精准回到最后停留的工作项行。
2. **全局唯一一叠浮层（`LiveDeckOverlay` / `DeckDialog`）**：
   - 跨 Bot 协作统一锚定在真实工作项（`WorkItem`）上。点击总控台列表行、左侧栏「等你处理」、单 Bot 概览页「任务」切页或对话内决策卡，均在不改变当前路由 URL 的前提下呼出全局唯一 `LiveDeckOverlay`：
     - 同一浮层内集中展示上下游子工作项进度（如 `1/2`）、关联的 Swarm 子任务派发状态、最新机器验收回执摘要（`exit_code` 与提交 `head_sha`）、`waiting_for_user` 审批阻塞提示、时间线活动与右侧固定决策区；
     - 点击关联链接区的 `session`、`swarm_task` 或 `swarm_dispatch` 条目直接跳转至对应 Worker 的委派会话；点击 `github_pr` 链接在浏览器打开对应拉取请求。

---

## 3. 状态流转与端到端调用时序

### 3.1 Swarm 任务与单调派发双层状态机

```mermaid
stateDiagram-v2
    [*] --> pending: spawn 含未完成上游依赖 (depends_on_task_ids)
    [*] --> ready: spawn 无前置依赖

    pending --> ready: 所有上游依赖任务进入 completed (自动推进并触发调度)
    ready --> running: 签发 active_dispatch_id + 获取 worktree_lease + 启动 Worker Run

    running --> blocked: Worker 显式回报受阻或挂起等待审批 (waiting_for_user=true)
    blocked --> running: 审批放行或执行 reassign 换发新 dispatch_id

    running --> running: 超时/换人调用 reassign (旧派发置 stale, 释放旧锁, attempt+1 唤醒新 Worker)
    running --> completed: 无 verification_policy 且校验 active_dispatch_id 通过后调 complete

    running --> awaiting_verification: 调用 submit 提交 <=4KB handoff 并跑通干净工作区校验命令
    awaiting_verification --> completed: 无需人工/第三方复审 (校验 exit_code=0) 或第三方 Bot review=approved
    awaiting_verification --> running: 校验失败或 review=changes_requested 且 failure_count < max_attempts (自动返工)
    awaiting_verification --> failed: 连续失败达到 max_attempts (派发置 circuit_broken, 释放租约)

    running --> failed: Worker 显式回报 failed (释放租约, 唤醒 Coordinator)
    pending --> cancelled: Coordinator 取消任务
    ready --> cancelled: Coordinator 取消任务
    running --> cancelled: Coordinator 取消任务 (严禁 Worker 自行取消)
```

### 3.2 `ello mail ask --wait` 并发槽释放与 `80ms` 合批唤醒时序

```mermaid
sequenceDiagram
    participant Caller as Bot A Run (ello mail ask --wait)
    participant Server as ello-server (Mailbox & Scheduler)
    participant DB as SQLite (bot_messages & mailbox_deliveries)
    participant Peer as Bot B Delegation Session
    participant UI as Electron UI (DelegationStreamRow & LiveDelegationPill)

    Caller->>Server: POST /internal/v1/mail/ask (to="researcher", question, wait=true, timeout_seconds=180)
    Server->>Server: 环路检测 (若自问自答或 A->B->A 互等则直接降级返回 async pending)
    Server->>DB: 写入 bot_messages(kind="question", awaits_answer=1, hop_count+1 <= 6)
    Server->>Server: 80ms 合批窗口聚合同一目标会话待唤醒邮件 (单批 <= 20 条, 记入 mailbox_deliveries)
    Server->>Peer: 提交唤醒消息 ([mail:question] 或 [mail:batch count=N])

    Note over Caller,Server: 热等待期间释放引擎并发槽，彻底防止外部引擎槽位耗尽活锁
    Server->>Server: Run A 状态切为 waiting_for_peer，调用 ReleaseLLMSlot 归还 ConcurrencyGate 槽位

    Peer->>Server: 获得空闲引擎槽位启动 Run B -> 执行调查 -> POST /internal/v1/mail/reply (to_msg_id, body)
    Server->>DB: 校验收件人身份与原消息 awaits_answer=1 -> 写入 reply 消息并置原消息 consumed

    alt 热等待未超时 (<= 180s)
        Server->>Server: 调用 ReacquireLLMSlot 重获并发槽，Run A 恢复为 running
        Server-->>Caller: 立即返回 status="answered" 与 reply 正文
    else 等待超时 (> 180s)
        Server->>Server: ReacquireLLMSlot 重获并发槽，采集 Bot B 实时状态与脱敏待审批摘要
        Server-->>Caller: 返回 status="timeout", target_state, waiting_for_user, pending_approvals[]
        Note over Peer,Caller: 后续 Bot B 迟到执行 mail reply 时，自动走冷路径触发 Bot A 新一轮唤醒
    end

    Server-->>UI: Global/Session SSE 同步消息节点与委派状态，刷新 DelegationStreamRow 与 LiveDelegationPill
```

---

## 4. 核心领域模型与字段关系

### 4.1 实体关联结构

```mermaid
erDiagram
    WORK_ITEMS ||--o{ SWARM_TASKS : "1:N 关联编排任务"
    WORK_ITEMS ||--o{ WORK_ITEM_SHARES : "1:N 跨 Bot 读写共享"
    SWARM_TASKS ||--o{ SWARM_DISPATCHES : "1:N 单调递增派发尝试"
    SWARM_TASKS ||--o{ VERIFICATION_RECEIPTS : "1:N 机器校验与复审回执"
    SWARM_DISPATCHES ||--o{ WORKTREE_LEASES : "1:N 持有工作树租约"
    BOT_MESSAGES ||--o{ MAILBOX_DELIVERIES : "1:N 会话幂等投递记录"

    SWARM_TASKS {
        string id PK "stask_*"
        string swarm_id "swarm_*"
        string coordinator_session_id FK
        string title
        string status "pending | ready | running | awaiting_verification | blocked | completed | failed | cancelled"
        string active_dispatch_id "唯一合法提交令牌"
        string assigned_bot_id FK
        string assigned_session_id FK
        string worktree_id FK
        string work_item_id FK
        json depends_on_task_ids_json
        json verification_policy_json
        int failure_count
        int max_attempts "默认 3, 上限 10"
        int depth "嵌套上限 4"
    }
    SWARM_DISPATCHES {
        string id PK "sdsp_*"
        string task_id FK
        string run_id FK
        string session_id FK
        string bot_id FK
        int attempt "按任务单调递增 UK(task_id, attempt)"
        string status "running | completed | failed | stale | cancelled | circuit_broken"
    }
    VERIFICATION_RECEIPTS {
        string id PK "vrc_*"
        string task_id FK
        string dispatch_id FK
        string head_sha
        string command
        int exit_code
        string stdout_tail
        string reviewer_bot_id FK
        string review_verdict "approved | changes_requested"
        string verified_at
    }
    BOT_MESSAGES {
        string id PK "bmsg_*"
        string swarm_id
        string from_session_id FK
        string from_bot_id FK
        string to_session_id FK
        string to_bot_id FK
        string thread_id
        string reply_to_msg_id FK
        string kind "task | question | reply | broadcast | handoff | status"
        string status "pending | delivered | consumed | expired"
        string queued_at "可空，进入 run_queue_items 排队时间"
        int hop_count "连续跳数 <= 6"
        int awaits_answer "仅 task/question/handoff 为 1"
    }
```

### 4.2 六类邮箱消息唤醒与回复矩阵

| 消息类型 `kind` | 默认唤醒目标 | 允许 `mail reply` | 计入 `hop_count` | 典型工程用途 |
| :--- | :---: | :---: | :---: | :--- |
| `question` | 是 | **允许** | 是（上限 6） | 向其他 Bot 询问代码事实或契约细节（配合 `mail ask --wait`） |
| `task` | 是 | **允许** | 是（上限 6） | 轻量点对点委派单步调查或辅助操作 |
| `handoff` | 是 | **允许** | 是（上限 6） | 将阶段性成果与后续职责完整移交下一角色推进 |
| `reply` | 是 | **禁止** | 是（上限 6） | 对 `question` / `task` / `handoff` 的正式回信（防二次回复乒乓） |
| `broadcast` | 是（可 `--wake=false`） | **禁止** | 是（上限 6） | 向同协作组广播契约冻结或基线变更通知 |
| `status` | **永不唤醒（零幽灵子会话）** | **禁止** | 否 | 静默持久化阶段性进展备忘（`mail send` 默认类型，搭配 `--wake=false` 时不创建空委派子会话、零额外 Token 消耗） |

### 4.3 核心领域不变量

1. **单调派发令牌防覆盖（Dispatch Fencing）**：`swarm_tasks.active_dispatch_id` 是该任务当前唯一有效的写入凭证。任何 `submit`、`review`、`complete` 请求携带的 `dispatch_id` 若不等于当前 `active_dispatch_id` 或派发状态已非 `running`（例如已被 `reassign` 置为 `stale`），服务端必须立即拒绝，杜绝超时旧 Worker 醒来冲掉新 Worker 成果。
2. **工作树独占租约一致性**：`persistSpawnedTask` 事务内与 `WorktreeBridge.AcquireLease` 统一采用 `dispatch:<dispatch_id>` 作为 `holder_key`（会话级直持采用 `session:<session_id>`），部分唯一索引 `WHERE mode = 'exclusive'` 从数据库层保证同一工作树同一时刻最多只有 1 个独占写者；自动新建子工作树强制启用 `CreateBranch: true`，任务进入任意终态或发生 `reassign` 时原子释放旧租约。
3. **自动只读共享与反向关单保护**：`swarm spawn --work-item <id>` 对非该工作项负责人的目标 Worker 自动授予 `work_item_shares(access_level='read')`（若已有 `write` 权限则保留不降级）；当工作项名下仍存在未完成或未通过 `verification_policy` 的关联 Swarm 任务时，拒绝将该工作项流转为 `done`。
4. **干净环境校验、`expected_outputs` 与禁止自审**：带确定性校验/产物要求的 `--verification-policy` 在未绑定有效工作区时于 `Spawn` 阶段立即返回 `422`；验收命令不经 Shell 解释器直接执行（拒绝 `&&`/`|` 等 Shell 操作符），强制剥离宿主凭据环境变量，支持 `expected_outputs` 相对路径产物存在性与非空校验（严格防路径穿越），回执记录执行 `cwd` 与分离的 `stdout_tail`/`stderr_tail` 并限制 `failure_summary` 长度（`<= 1000` 字符）；未知 JSON 字段返回 `422` 并列出全部合法字段名；启用独立复审策略时，确定性门禁通过进入 `awaiting_verification` 立即向协调者发送含 `vrc_*`、上一轮 `changes_requested` 意见与复审指引的唤醒邮件，且 `reviewer_bot_id` 严禁等于该任务的执行者 `assigned_bot_id`（允许协调者或指定第三方 Bot 执行独立评审）。
5. **孤儿运行自动恢复与真实取消不变量**：服务重启（`RunScheduler.RecoverOnStartup` 之后）与状态检查时，若 `running` 任务既无活跃 Run 也无排队中 `run_queue_items`，自动标记为 `failed` 并附恢复指引；任务处于终态或 `awaiting_verification` 时清空 `active_run_status`（排队中准确返回 `"queued"`）；`ello delegate cancel` 仅限协调者/同协作组祖先协调者调用，经 `RunCancelPort` 真实终止运行中或排队中 Run 并原子置任务与派发为 `cancelled`。
6. **阻塞透视凭据脱敏**：`mail ask` 与 `swarm status` 返回的 `pending_approvals` 摘要（单目标上限 `20` 条、单条上限 `240` 字符）必须先经过 `SecretRedactor` 清洗并折叠多行空白，严禁跨 Bot 泄露命令行中的密钥或令牌原文。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Internal Agent Bridge（供运行期 Bot 调用）

- **跨 Bot 邮箱接口**：
  - `POST /internal/v1/mail/send`：发送 `status`（默认）/ `task` / `question` / `handoff` / `broadcast` 消息。
  - `POST /internal/v1/mail/ask`：发起提问；`wait=true` 时经 `ReleaseLLMSlot` 挂起等待（默认 `180s`），超时或异常返回 `target_state`、`waiting_for_user`、`pending_approvals`。
  - `POST /internal/v1/mail/inbox`：按 `swarm_id` 拉取收件箱（默认 `include_queued=true` 一并返回排在 `run_queue_items` 中的消息及其 `delivery_state` / `queued_at` / `queued_reason` / `queue_item_id`），支持 `consume=true` 批量标为已读并自动取消对应的重复排队唤醒项。
  - `POST /internal/v1/mail/reply`：仅允许原收件 Bot/会话对 `awaits_answer=1` 的消息回信（冷唤醒默认走 `PrioritySwarmCritical` 高优先级）。
- **Swarm 编排接口**：
  - `POST /internal/v1/swarm/spawn`：支持单任务与批量任务数组（`items[]` <= 100），完整接收 `work_item_id`、`worktree_id`、`worktree_mode`（`new_child` / `existing_shared_readonly` / `existing_exclusive`）、`depends_on_task_ids`、`verification_policy`、`max_attempts` 与 `dispatch_run`。
  - `POST /internal/v1/swarm/status`：返回任务清单、统计计数及每个活跃任务的实时运行态、阻塞审批诊断与 `coordinator_wake`（`{message_id, state, queued_at, delivered_at}`，经 O(1) 批量查询水合；统一对外透出 `awaiting_verification` 独立状态、`active_receipt_id` 与水合后的 `verification_policy`；终态与 `awaiting_verification` 清空 `active_run_status`，排队中返回 `"queued"`）。
  - `POST /internal/v1/swarm/wait`：同步等待指定 Swarm 任务进入目标态（`until`: `actionable` / `awaiting_verification` / `terminal`，默认超时 `300s`、上限 `3600s`）。等待窗口 `>= 5s` 时复用 `ReleaseLLMSlot` 让出引擎并发槽防活锁，异常进入终态时即使 `--until awaiting_verification` 也立即返回 `matched_until: false` 防傻等；被内联唤醒的 Coordinator 直接将通知 `bot_message` 置为已消费并免除冗余二次冷唤醒。
  - `POST /internal/v1/swarm/reassign`：原子作废旧派发、迁移工作树租约并唤醒新执行者（支持恢复孤儿或熔断后的 `failed` 任务）。
  - `POST /internal/v1/swarm/submit`：校验 `<= 4 KiB` 结构化交接单并执行干净工作区校验命令与 `expected_outputs` 门禁生成 `vrc_*` 回执（记录 `cwd`、`stdout_tail`/`stderr_tail`；进入 `awaiting_verification` 立即唤醒协调者；无 `verification_policy` 时校验通过直接完结）。
  - `POST /internal/v1/swarm/review`：第三方审阅 Bot 提交 `approved` 或 `changes_requested`（触发自动返工或超限熔断）。
  - `POST /internal/v1/swarm/complete`：完结无校验门禁任务或上报 `blocked` / `failed`，终态自动投递完工通知并调用 `SubmitMessage` 唤醒空闲 Coordinator。
  - `POST /internal/v1/swarm/cancel`：协调者取消非终态任务，真实终止运行中或排队中的 Worker Run、释放工作树租约并原子置为 `cancelled`（Worker 或跨 Swarm 调用返 `403`，终态返 `409`）。

### 5.2 Public Control Plane（供桌面端 / Web UI 调用）

- **`GET /v1/sessions/:sid/delegations`**：
  - 由 `idl/public/session.proto` 定义（返回 `SessionDelegationsResponse` / `SessionDelegationView`），按目标 Worker 会话去重合并当前父会话名下的直属子委派会话与关联 Swarm 任务，单批次水合 Bot 信息、运行态、待确认审批摘要、子级委派计数与最近活动，直接驱动 `LiveDelegationPill`、`LiveDelegationPopover` 与 `DelegatedSessionPeekPane`。
- **`GET /v1/swarms/:swarm_id/tasks`** 与 **`GET /v1/swarms/:swarm_id/messages`**：
  - `idl/public/orchestrate.proto` 的 `SwarmTaskView` 完整声明 `waiting_for_user`、`target_state`、`pending_approvals`、`latest_receipt`、`active_dispatch_id`、`coordinator_wake` 等诊断字段，`BotMessageView` 声明 `queued_at`、`delivery_state`、`queued_reason`、`queue_item_id` 排队可见性字段，保障 `docs/openapi.json` 与前端 `schema.d.ts` 零漂移。
- **`GET /v1/items/:item_id`**：
  - 返回关联的 `links`（含 `swarm_task`、`swarm_dispatch`、`session`、`github_pr`）与最新验收回执摘要，供全局唯一一叠 `LiveDeckOverlay` 渲染状态与直跳对应 Worker 会话。

### 5.3 实时同步事件

- **Global Delta SSE（`GET /v1/events/stream`）**：
  - 任务派发、状态流转、回执生成与邮箱投递分别发射 `swarm_task`、`bot_message`、`session`、`work_item` 增量变更事件，实时刷新左侧栏传入委派会话行、`LiveDelegationPill`、`DelegationStreamRow`、`MissionControlPage` 与 `LiveDeckOverlay`。

### 5.4 `ello` CLI 契约

邮箱、委派与事件等待命令全部走统一 `/v1/` 控制面（`/v1/mail/*`、`/v1/delegate/*`、`/v1/waits*`），默认输出单行紧凑确定性 JSON，委派操作统一使用位置参数 `<delegation_id>`：

```bash
# 1. 跨 Bot 同步提问（180s 热等待期间自动释放并发槽，超时返回对方阻塞诊断）
ello mail ask \
  --to researcher \
  --question 'worktree_leases 的独占索引约束在何处校验？' \
  --wait \
  --timeout 180

# 2. 发送交接邮件或静默状态备忘（status --wake=false 不建幽灵子会话；已注入会话邮件自动标 consumed）
ello mail send --to reviewer --kind handoff --body 'PR #42 本地校验已通过，请接手审查。' [--idempotency-key <key>] [--dry-run]
ello mail send --to lead --kind status --wake=false --body '本地单测已通过，准备提 PR。'
ello mail reply --to-msg bmsg_01JFD... --body '由部分唯一索引 idx_worktree_leases_exclusive 保证。' [--dry-run]
ello mail inbox [--include-queued] [--consume|--mark-consumed] [--limit 50] [--fields <cols>]

# 3. 发起委派任务（支持工作项绑定、隔离工作树模式、引擎/模型/思考深度覆盖、超时等待与批量 stdin 扇出）
ello delegate start \
  --to developer \
  --title '实现 StageReadyBanner 全局 SSE 广播' \
  --item witem_01JFD... \
  --instruction '完成实现并附 L1 验证结果' \
  --worktree-mode new_child \
  [--harness claude|codex|agy|native] [--model '<id>'] [--thinking low|medium|high] \
  [--wait-timeout 600] [--max-attempts 3] [--idempotency-key <key>] [--dry-run]

# 4. 按位置参数 <delegation_id> 巡检进展、追问续跑、同步让槽等待、回报完成与取消
ello delegate status [delegation_id] [--status pending|running|blocked|completed|failed|cancelled] [--limit 100] [--fields <cols>]
ello delegate followup <delegation_id> --instruction '补充边界单测' [--to <bot>] [--fresh] [--harness <id>] [--model <id>] [--thinking <lvl>] [--wait-timeout 600] [--dry-run]
ello delegate wait <delegation_id> [--until terminal|actionable] [--timeout 300]
ello delegate done <delegation_id> [--status completed|failed|blocked|running] [--summary '已完成交付'] [--artifact kind:ref:label]... [--dry-run]
ello delegate cancel <delegation_id> [--reason '需求变更取消当前任务'] [--dry-run]

# 5. 持久化条件/超时等待（SQLite 落盘，崩溃重启不丢失）
ello wait create --kind delegate_settled|mail_reply|timer|external_event [--ref <id>] [--item <wi_id>] [--timeout 600 | --deadline '<RFC3339>'] [--note '<note>'] [--dry-run]
ello wait list [--kind <k>] [--state active|resolved_by_event|timed_out|cancelled] [--limit 50] [--fields <cols>]
ello wait cancel <wait_id> [--dry-run]
```

---

## 6. 关键设计取舍

1. **不在桌面端另造独立 Swarm 拓扑大页面，轻量融入实时委派围观与 `LiveDeckOverlay`**：多智能体协作中人类真正关心的是“哪些队友正在干活、谁卡在什么审批上、点哪里能直接看现场并插话”。通过底部 `LiveDelegationPill` 一键展开清单并分屏打开 `DelegatedSessionPeekPane` 实时围观，再把跨 Bot 工作项进度、验收回执与会话/PR 跳转统一聚合进居中宽列表 `MissionControlPage` 与全局唯一一叠 `LiveDeckOverlay`，比维护一张占满屏幕的节点连线图更直观高效。
2. **`status` 默认静默不唤醒 + 禁止对 `reply` 再回复**：从通信协议层切断“收到→谢谢→不客气”的多智能体回声风暴，配合 `80ms` 同会话窗口合批唤醒与 `6` 跳硬上限，确保多路 Worker 同时回传结果时总控 Bot 只被干净唤醒一次。
3. **`mail ask --wait` 与 `swarm wait` 真实释放引擎并发槽 + 超时返回脱敏阻塞摘要**：外部 CLI 引擎（Claude / Codex / AGY）受订阅并发上限保护；等待期间释放并发槽可彻底避免“提问方占着槽等被问方、被问方拿不到槽无法启动”的死锁，而在超时回执中直接附上对方 `waiting_for_user` 详情则让总控能精准决策是否转请人类拍板。
