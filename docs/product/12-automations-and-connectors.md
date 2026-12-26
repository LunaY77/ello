# 自动化规则、一次性条件等待与外部连接器规范

## 1. 业务背景与概念边界

除了用户在桌面端主动发起对话，研发团队还需要两类后台自动化与外部协同通道：一是按定时计划或系统事件自动运行的**常驻自动化（`Automation`）**与跟进异步事件（如 PR 远端检查结果）的**一次性条件等待（`OnceWait`）**；二是连接外部通讯与代码托管平台的**外部连接器（`Connector`）**与**可靠外发队列（`Outbox`）**。

在触发机制与信任边界上，各概念严格区分：
- **常驻自动化 vs 一次性条件等待**：常驻自动化（`automations`）按 `cron`、`interval`、`event` 或 `manual` 长期重复触发，每次创建独立 `automation` 会话并等该轮推理**真实完赛**后回写状态、耗时与外发摘要；一次性条件等待（`once_waits`，含 `ello automation watch-pr`）由运行中的 Bot 按需挂载，在目标事件到达或超时一刻原子消费（`armed -> fired | expired`），并**优先唤醒回原等待会话**延续上下文。
- **入站三级默认拒绝门卫 vs 可靠外发 `Outbox`**：外部平台（飞书、GitHub）入站消息必须依次通过 `白名单（Whitelist） -> Bot 授权（Bot ACL） -> 会话路由` 三道校验，且对非 Owner 外部触发事件强制附加 `EventTrustContext` 防提示词注入隔离头；所有对外回复与汇报统一写入持久化 `outbox_items`，经脱敏、分段、幂等去重与后台指数退避重试安全送达。

**功能范围**：
- **当前覆盖**：4 类自动化触发器、无壳 `precheck_cmd` AST 前置过滤、订阅制外部 CLI 真实认证探测与 `900s` 安全护栏、会话真实完赛状态与耗时回写、新建/编辑自动化外发接收人（`target_peer_id`）配置、GitHub 按 Bot 粒度凭据授权（`all` / `allowlist`）与五列调用审计日志表（`connector_audit_logs`）、GitHub Webhook 防注入 `EventTrustContext`、本地无公网模式下 `ello automation watch-pr` 按需 `ETag 304` 免配额轮询与原会话唤醒、自动化页同页置顶「等待中（一次）」区块查看与取消、仅限 **GitHub** 与 **飞书（Feishu）** 两类真实连接器的配置与 Bot 级授权（同步呈现于全局 `/connectors` 与单 Bot `BotConfigView → 连接器与技能`）、服务启动自动重连已启用连接器、飞书白名单入站 `@Bot`/默认 Bot 双向对话路由、以及基于后端 `outbox.go`（`Enqueue` / `DeliverItem` / `ProcessDueRetries`）的异步幂等外发、定时退避重试与 Global Delta SSE 状态推送。
- **明确边界**：不做拖拽式图形化节点编排画布，不开放无鉴权公网任意脚本执行 Webhook，外部连接器严格聚焦 GitHub 与飞书两类已完整打通的通道，且禁止 Agent 经 GitHub 连接器执行 `pr merge`、删库或直推受保护分支。

---

## 2. 界面布局与交互主链路

### 2.1 自动化列表、前置检查回执与同页「等待中（一次）」区块

![自动化管理页：展示顶部等待中（一次）监听清单、Cron 与事件触发自动化卡片及展开的运行历史抽屉](./assets/p12-automations-list-and-runs-drawer.png)

1. **同页上下分区布局（`AutomationsView`，`/automations`）**：
   - 从左侧栏导航进入 `/automations`：当存在由 `ello automation watch-pr` 或一次性事件挂载的等待项时，页面顶部自动浮出 **「等待中（一次）」** 区块，列出每条监听的名称、实时状态（等待中 / 已触发 / 失败 / 已结束）、关联工作项 ID、触发条件表达式、负责 Bot 纯名、截止时间及一键 **「取消等待」** 按钮。
   - 下方为全部常驻自动化卡片列表，每行展示名称、前置检查徽标、触发表达式、负责 Bot 纯名、外发渠道（含接收人/群组 ID）、最近一次真实完赛状态、历史记录钮、编辑/删除钮、立即运行钮与启停开关。
2. **新建/编辑自动化与真实完赛记录（`NewAutomationDialog` & `AutomationRunsDrawer`）**：
   - 新建与编辑弹窗支持选择负责 Bot、绑定项目与工作树、4 类触发方式（切至 `event` 时提供后端真实支持的 9 类 `github.*` 事件与 `connector.message` 下拉选项）、IANA 时区、重入策略（`skip` / `queue` / `parallel`）、可选 `precheck_cmd` 前置过滤命令，以及外发策略（选择飞书外发连接器时同步配置 **`target_peer_id` 接收人/群组 ID**）。
   - 点击卡片历史图标展开 `AutomationRunsDrawer`：展示分页运行历史、前置检查退出码、真实执行耗时（`duration_ms`）、外发投递状态与失败原因，点击「查看会话 ↗」直接跳转至对应的自动化会话查看完整推理过程。

### 2.2 外部连接器管理：GitHub 授权策略审计与飞书双向接入

![外部连接器页面：展示 GitHub 连接器按 Bot 授权范围开关、五列调用审计记录表与默认回复 Bot 配置](./assets/p12-connectors-feishu-and-github.png)

1. **聚焦真实能力的双连接器面板（`ConnectorsView` & `BotConfigConnectorsSection`）**：
   - 全局 `/connectors` 页顶栏「添加连接器」严格提供 **GitHub（`github`）** 与 **飞书（`feishu`）** 两类连接器；`ello-server` 守护进程启动时自动拉起并重连所有 `enabled = 1` 的连接器。
   - 在每个 Bot 的 `BotConfigView → 连接器与技能` 中同步呈现该 Bot 对 GitHub 与飞书的授权开关（支持一键直达全局连接器页），并在下方提供按 `全部 | 项目 | 个人 | 内置` 筛选与搜索的技能装配清单。
2. **飞书长连接与三级安全门卫配置（`ConnectorCard`）**：
   - 凭证采用只写加密存储（界面仅回显 `(keyring)` 掩码），通过飞书官方 WebSocket 长连接双向收发，无需配置公网入站域名。
   - **白名单与 Bot 授权**：展开「连接配置」可添加私聊用户（`dm`）或飞书群聊（`group`）白名单条目，勾选允许被外部调用的 Bot（`connector_bot_acl`），并指定默认回复 Bot（`default_bot_id`；正在担任默认回复的 Bot 需先切换默认项才允许取消勾选授权）。
   - **双向对话体验**：白名单用户在飞书私聊或群内 `@Bot`（或引用该 Bot 历史回复）发消息时，自动路由并唤醒对应 Bot 的持久关联会话（未显式 `@` 则交给 `default_bot_id`），Bot 推理生成的回复自动经 `Outbox` 分段回发至原飞书会话。
3. **GitHub 连接器按 Bot 授权策略与五列调用审计表（`GitHubConnectorPanel`）**：
   - 支持 `gh_cli`、`pat` 与 `github_app` 三种认证模式，实时探测账号登录态、Token 权限 Scope（缺失 `repo`/`workflow` 时给出修复命令提示）、REST API `rate_limit` 剩余水位、SSH Alias 仓库映射、可选 Webhook 路径（`/v1/connectors/:cid/webhooks/github`）及当前活跃 `watch-pr` 监听数。
   - **分区 A：按 Bot 粒度授权范围（`Bot 授权范围`）**：通过 `全部 Bot`（`mode = "all"`）与 `指定 Bot`（`mode = "allowlist"`）分段器切换控制；切到「指定 Bot」遵循最小权限默认拒绝原则（初始白名单不自动全选，由用户显式勾选开启每个 Bot 开关，Bot 名称零 `@` 前缀、控件下方零灰色副文案）。当未授权 Bot 调用任意 `ello github` 内部桥接指令时，服务端拦截返回 **`403 GITHUB_BOT_FORBIDDEN`** 并立即落盘一条 `denied` 审计记录。
   - **分区 B：调用审计记录表（`调用审计记录`）**：顶部提供结果筛选胶囊（`全部 | 已放行 | 已拦截`）、按 Bot 下拉筛选与刷新按钮；下方以等宽对齐的 **五列表格** 展示持久化于 `connector_audit_logs` 的调用流水——**`时间`、`Bot`、`操作`、`目标`、`结果`**（每条展示 `allowed` 已放行、`denied` 已拦截或 `error` 错误状态）。

---

## 3. 状态流转与端到端调用时序

### 3.1 自动化真实完赛、一次性等待与 `Outbox` 投递三层状态机

```mermaid
stateDiagram-v2
    state "自动化单次运行 (automation_runs)" as AutoRunSM {
        [*] --> queued: 定时到点 / 事件命中 / 手动触发 (通过 overlap_policy 校验)
        queued --> prechecking: 配置了 precheck_cmd (无 Shell 安全管道执行)
        queued --> running: 未配 precheck_cmd (投递会话并阻塞等待 Run 完赛)
        prechecking --> skipped_precheck: 退出码非 0 或标准输出为空 (零 Token 消耗结束)
        prechecking --> running: 退出码为 0 且输出非空 (输出注入 Prompt 并启动 Run)
        running --> completed: 会话 Run 真实 completed (回写 duration_ms + 按策略投递真实回复摘要)
        running --> failed: 会话 Run failed / cancelled / timeout (回写 error_message)
    }

    state "一次性条件等待 (once_waits)" as WaitSM {
        [*] --> armed: ello automation watch-pr 挂载 (同会话同 PR 幂等更新)
        armed --> fired: Webhook 或按需 ETag 304 轮询检测到目标变更 (CAS 消费并唤醒原 owner_session_id)
        armed --> expired: 到达 deadline_at 未命中事件 (CAS 消费并唤醒原会话提示超时)
        armed --> cancelled: 人类在自动化页或 Bot 调 ello automation unwatch 取消
    }

    state "可靠外发队列 (outbox_items)" as OutboxSM {
        [*] --> pending: outbox.Enqueue 幂等入队 (按 idem_key 去重)
        pending --> sending: outbox.DeliverItem 或 ProcessDueRetries 定时拾取
        sending --> sent: 外部平台确认送达 (回写 external_id 并广播 outbox_item SSE)
        sending --> pending: 可重试网络错误且 attempts < 3 (1s / 5s / 15s 退避)
        sending --> uncertain: 发送结果不明且超出退避/去重窗 (停止自动重发防刷屏并广播 outbox_item SSE)
        sending --> dead: 重试满 3 次或不可恢复凭据/权限错误 (持久化终态并广播 outbox_item SSE)
    }
```

### 3.2 本地 `watch-pr` 按需 `ETag 304` 轮询与飞书入站双向对话时序

```mermaid
sequenceDiagram
    participant Agent as Bot Session (owner_session_id)
    participant Server as ello-server (Automation, Connector & Outbox)
    participant GH as GitHub API / Webhook
    participant FS as Feishu WebSocket
    participant UI as Electron UI (Automations & Transcript)

    Note over Agent,GH: 链路 A：本地无公网 Webhook 下的 ello automation watch-pr 按需轮询与原会话唤醒
    Agent->>Server: POST /v1/github/watch-pr (subject="LunaY77/ello#321", timeout_seconds=7200, item_id)
    Server->>Server: 解析 Bot 名称或 ID -> 幂等写入 once_waits(state="armed", owner_session_id)
    Server-->>UI: Global SSE 更新 once_wait，自动化页顶部「等待中（一次）」区块实时可见

    loop 仅当存在 state="armed" 的 GitHub 监听时运行 (无监听零请求)
        Server->>GH: GET /repos/LunaY77/ello/pulls/321 (携带 If-None-Match ETag)
        alt 返回 304 Not Modified (不扣减 GitHub API 速率配额)
            GH-->>Server: 304 (维持退避间隔)
        else 返回 200 OK (CI 状态变更 / 新评审评论 / 已合并)
            GH-->>Server: 200 + 新 ETag + PR/Checks 快照
            Server->>Server: 更新 github_object_snapshots -> CAS 置 once_waits="fired"
            Server->>Agent: 携带 EventTrustContext 唤醒原 owner_session_id (保留原 project_id / worktree_id)
        end
    end

    Note over FS,UI: 链路 B：飞书白名单入站 -> @Bot/默认 Bot 路由 -> Outbox 回发与退避重试
    FS->>Server: OnP2MessageReceiveV1 (peer_id, peer_kind, text="@developer 查看构建状态")
    Server->>Server: 三级门卫：1. 查 connector_whitelist 2. 校验订阅合规与 connector_bot_acl 3. 解析 @developer 查 connector_routes
    Server->>Agent: 注入 EventTrustContext 投递至关联会话并等待 Run 推理完成
    Agent-->>Server: 产出助手回复正文
    Server->>Server: SecretRedactor 脱敏 + 按 4000 字分段写入 outbox_items(kind="reply", idem_key)
    Server->>FS: 发送飞书回复 (若遇闪断由 ProcessDueRetries 按 1s/5s/15s 自动重试)
```

---

## 4. 核心领域模型与字段关系

### 4.1 实体关联结构

```mermaid
erDiagram
    BOTS ||--o{ AUTOMATIONS : "1:N 负责执行"
    AUTOMATIONS ||--o{ AUTOMATION_RUNS : "1:N 真实完赛历史"
    BOTS ||--o{ ONCE_WAITS : "1:N 一次性事件监听"
    SESSIONS ||--o{ ONCE_WAITS : "1:N 唤醒回归原会话"
    CONNECTORS ||--o{ CONNECTOR_WHITELIST : "1:N 入站白名单"
    CONNECTORS ||--o{ CONNECTOR_BOT_ACL : "1:N 授权可调用 Bot"
    CONNECTORS ||--o{ CONNECTOR_ROUTES : "1:N 外部会话路由绑定"
    CONNECTORS ||--o{ CONNECTOR_AUDIT_LOGS : "1:N 按 Bot 调用审计记录"
    CONNECTORS ||--o{ OUTBOX_ITEMS : "1:N 可靠外发队列"

    AUTOMATIONS {
        string id PK
        string name
        string bot_id FK
        string project_id FK
        string worktree_id FK
        string trigger_kind "cron | interval | event | manual"
        string schedule_expr "Cron / 秒数 / 事件名"
        string timezone "IANA 时区"
        string overlap_policy "skip | queue | parallel"
        string precheck_cmd "无 Shell AST 校验管道"
        string delivery_policy "always | on_non_empty | on_alert | never"
        string target_connector_id FK
        string target_peer_id "外发接收人或群组 ID"
        int enabled
        string last_status "idle | running | completed | failed | skipped_precheck"
        string last_run_at "最近一次完赛时间"
    }
    AUTOMATION_RUNS {
        string id PK
        string automation_id FK
        string trigger_source "schedule | manual | event"
        string status "queued | prechecking | running | completed | failed | skipped_precheck"
        string delivery_status "pending | sent | failed | skipped"
        string delivery_reason "no_target | policy_never | empty_output | not_alert | precheck_skipped | run_failed | delivery_error"
        string output_summary "脱敏并截断至 4000 UTF-8 字符"
        string ended_at
    }
    ONCE_WAITS {
        string id PK
        string owner_bot_id FK
        string owner_session_id FK "触发时优先唤醒此会话"
        string work_item_id FK
        string event_type "github.* | connector.message"
        json event_filter_json
        string deadline_at
        string state "armed | fired | expired | cancelled"
    }
    CONNECTORS {
        string id PK
        string kind "feishu | github"
        string name
        int enabled "启动自动重连 enabled=1"
        string transport_mode "websocket | polling | forward"
        string default_bot_id FK
        string connection_state "connected | connecting | disconnected | error"
    }
    OUTBOX_ITEMS {
        string id PK
        string connector_id FK
        string peer_id
        string session_id FK
        string kind "reply | proactive | inbox_prompt | automation"
        string idem_key UK "防重复发送幂等键"
        string status "pending | sending | sent | uncertain | dead | cancelled"
        int attempts "上限 3 次"
        string next_retry_at
    }
    CONNECTOR_AUDIT_LOGS {
        string id PK "caud_* 前缀唯一标识"
        string connector_id FK "可空, ON DELETE SET NULL"
        string connector_kind "github | feishu"
        string bot_id
        string bot_name
        string session_id
        string run_id
        string operation "github.status | github.pr_view | github.watch_pr | github.unwatch_pr"
        string target_ref "如 owner/repo#number"
        string outcome "allowed | denied | error"
        string detail
        string created_at
    }
```

### 4.2 支持的系统事件与防注入信任等级（`EventTrustContext`）

| 事件 / 字段 | 合法枚举值 | 安全与触发语义 |
| :--- | :--- | :--- |
| `github.*` 事件族 | `github.ci_passed`, `github.ci_failed`, `github.ci_finished`, `github.pr_conflicted`, `github.pr_merged`, `github.pr_closed`, `github.pr_review_submitted`, `github.pr_review_comment`, `github.issue_comment` | 同时由 HMAC 验签 Webhook 与本地按需 `ETag 304` 快照比对器统一产出 |
| `connector.message` | 飞书白名单放行入站消息 | 默认触发双向 Bot 对话路由，同时可供显式订阅该事件的自动化规则消费 |
| `actor_level` | `system \| owner \| member \| other` | 按触发者身份注入信任头；其中 `actor_level=other`（非白名单外部访客）强制注入禁止执行改码/派单/Shell 命令的不可信数据隔离指令 |

### 4.3 核心领域不变量

1. **真实完赛回写与运行可观测性不变量**：`automationExecutorAdapter` 严禁“入队即标完成”；必须订阅或等待目标 `Run` 进入终态后，再原子回写 `automation_runs.status`、真实 `duration_ms`、`delivery_reason`（投递成功时为 `null`，跳过/失败时落盘确定性原因 `no_target | policy_never | empty_output | not_alert | precheck_skipped | run_failed | delivery_error`）、经 `SecretRedactor` 脱敏并按 UTF-8 rune 边界安全截断至最多 `4000` 字符的 `output_summary`，以及 `automations.last_status`、`last_run_id` 与 `last_run_at`（与 `ended_at` 严格一致）。列表接口 `GET /v1/automations/:automation_id/runs` 返回前 `200` 字符 `output_preview` 与 `delivery_reason`，单条详情接口 `GET /v1/automations/:automation_id/runs/:run_id` 严格校验 `run.AutomationID == automation_id` 并返回完整脱敏 `output_summary`。
2. **订阅制外部 CLI 真实认证模式与诚实 `900s` 安全护栏**：`harnessAuthModeAdapter` 对接 `harness.Registry` 的真实探针与本地配置鉴权状态，通过只读接口 `GET /v1/automations/constraints`（支持 `?harness_id=` / `?bot_id=`）实时查询各引擎 `auth_mode`、`subscription_guardrail_active`、`min_interval_seconds` 与合法枚举。当引擎识别为个人 OAuth 订阅或未探测/未知态（fail-closed）时启用 Ello 自动化安全护栏（最短周期 `900s` / 15m、禁止 `overlap_policy="parallel"`，报错明确归属 `Ello automation safety guardrail` 并给出 3 种解法，且创建 `*/15 * * * *` 后可立即通过 `ello automation run <id>` 实测同一执行链路）；明确识别为 `api_key` 或 `enterprise_adc` 时自动放行。
3. **422 合法枚举提示与定义层/运行层触发口径**：非法 `trigger_kind`、`overlap_policy`、`delivery_policy` 的 `422` 错误消息完整列出全部合法枚举；定义层 `trigger_kind`（`cron | interval | event | manual`）与运行层 `trigger_source`（`schedule | manual | event`）明确区分。
4. **三级门卫默认拒绝与默认 Bot 解绑保护**：`connector_whitelist` 为空时无条件丢弃一切入站消息；即使未设置 `default_bot_id`，显式 `@Bot` 路由也必须通过 `connector_bot_acl` 校验；当某 Bot 正被引用为连接器的 `default_bot_id` 时，拒绝直接删除其 `connector_bot_acl` 记录（返回 `409` 提示先更换默认回复 Bot）。
5. **GitHub 写操作红线**：内置 GitHub 桥接与 CLI 严格限定于状态查询、PR 快照读取与监听挂载，在控制面硬拦截自动合并 PR（`pr merge`）、删除仓库、强制推送受保护分支或篡改分支保护规则。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Internal Agent Bridge（供运行期 Bot 调用）

- **Bot 作用域自动化管理（9 条路由）**：
  - `GET /internal/v1/automations/constraints`：查询当前 Bot 默认引擎与全量引擎实时鉴权模式、`900s` 安全护栏状态与合法枚举（传入其他 Bot 的 `bot_id` 返回 `403 FORBIDDEN`）。
  - `GET /internal/v1/automations`、`POST /internal/v1/automations`：列表默认仅返回当前 `scope.BotID` 的自动化；创建时 `bot_id` 可选并自动绑定当前 `scope.BotID`，严禁跨 Bot 创建，且严格校验 `project_id`、`worktree_id`、`work_item_id` 与 `target_connector_id` 的 Bot 访问授权（无权一律返 `403 FORBIDDEN`），照常执行 `900s` 最小周期与禁 `parallel` 护栏。
  - `GET /internal/v1/automations/:automation_id`、`PATCH /internal/v1/automations/:automation_id`、`DELETE /internal/v1/automations/:automation_id`、`POST /internal/v1/automations/:automation_id/run`、`GET /internal/v1/automations/:automation_id/runs`、`GET /internal/v1/automations/:automation_id/runs/:run_id`：均先校验自动化存在（不存在返 `404 RESOURCE_NOT_FOUND`）且归属当前 `scope.BotID`（跨 Bot 一律返 `403 FORBIDDEN`）。
- **`GET /internal/v1/github/status`**：检查本机 `gh` 认证账号、Token Scope 与剩余 API 配额（先校验按 Bot 授权策略并记入 `connector_audit_logs`）。
- **`GET /internal/v1/github/pr`**：按 `ref`（兼容 `owner/repo#number` 简写与完整 PR URL）读取或条件刷新 `github_object_snapshots`（含 `state`、`mergeable`、`ci_status`、`unresolved_threads`、`head_sha`）。
- **`POST /internal/v1/github/watch-pr`**：挂载一次性 PR 监听（兼容 `owner/repo#number` 简写；`--bot` 同时兼容 Bot 名称与 `bot_id`；同一会话对同一 PR 重复调用时原地更新截止时间与提示词，不产生重复监听行）。
- **`DELETE /internal/v1/github/watch-pr/:wait_id`**：取消指定的 `armed` 监听。
- **`GET /internal/v1/github/audit`**：查询当前运行 Bot 自身的 GitHub 调用审计记录（按 `outcome`、`cursor`、`limit` 过滤）。

### 5.2 Public Control Plane（供桌面端 / Web UI 与统一 `/v1/` CLI 调用）

- **常驻自动化与一次性等待**：
  - `GET /v1/automations/constraints`（只读查询各引擎实时鉴权模式、`900s` 护栏激活态与合法枚举，支持 `?harness_id=` / `?bot_id=`）
  - `GET /v1/automations`（包含 `once=true` 的一次性等待项，前端据此拆出顶部「等待中（一次）」区块）、`POST /v1/automations`、`GET /v1/automations/:automation_id`、`PATCH /v1/automations/:automation_id`、`POST /v1/automations/:automation_id/enable`、`POST /v1/automations/:automation_id/disable`、`DELETE /v1/automations/:automation_id`（删除常驻自动化或手动取消 `once=true` 一次性等待；`once_waits` 表的 PR 监听挂载与取消由 `POST /v1/github/watch-pr` 与 `DELETE /v1/github/watch-pr/:wait_id` 承接）
  - `POST /v1/automations/:automation_id/run`、`GET /v1/automations/:automation_id/runs`（返回 `delivery_reason` 与 200 字 `output_preview`）、`GET /v1/automations/:automation_id/runs/:run_id`（严格校验归属并返回完整脱敏 `output_summary`）
- **外部连接器与可靠外发队列**：
  - `GET /v1/connectors`、`POST /v1/connectors`（仅接受 `kind: "feishu" | "github"`）、`PATCH /v1/connectors/:cid`、`DELETE /v1/connectors/:cid`
  - `POST /v1/connectors/:cid/{start,stop,reconnect,probe}`
  - `GET /v1/connectors/:cid/whitelist`、`POST /v1/connectors/:cid/whitelist`（支持 `peer_kind: "dm" | "group"`）、`DELETE /v1/connectors/:cid/whitelist/:peer_id`
  - `GET /v1/connectors/:cid/bot-acl`、`PUT /v1/connectors/:cid/bot-acl/:bot_id`、`DELETE /v1/connectors/:cid/bot-acl/:bot_id`
  - `GET /v1/connectors/:cid/github/status`、`POST /v1/connectors/:cid/webhooks/github`（HMAC-SHA256 验签 + `EventTrustContext` 透传）
  - `GET /v1/connectors/github/policy`、`PUT /v1/connectors/github/policy`（按 Bot 凭据授权策略：`mode: "all" | "allowlist"` + `allowed_bot_ids[]`，同时更新 `connector_bot_acl`）、`GET /v1/connectors/audit-logs`（按 `connector_kind`、`connector_id`、`bot_id`、`outcome`、`cursor`、`limit` 查询五列调用审计流水）
  - **可靠外发队列内部引擎（`server/biz/service/connector/core/outbox.go`，不暴露公开 `/v1/outbox*` HTTP 接口）**：由服务端内部 `Outbox.Enqueue`（幂等入队）、`DeliverItem`（分段发送与进度落盘）和 `ProcessDueRetries`（后台定时退避重试）统一驱动，并通过 Global Delta SSE（`outbox_item`）向外广播投递状态变化。

### 5.3 实时同步事件

- **Global Delta SSE（`GET /v1/events/stream`）**：
  - 统一使用 `automation`、`automation_run`、`once_wait`、`connector`（完整携带 `allowed_bot_ids` 与 `whitelist_count`）、`outbox_item`（前后端统一实体名）推送变更，驱动列表状态与会话内投递异常提示实时更新。

### 5.4 `ello` CLI 契约

```bash
# 0. 自动化生命周期、实时护栏探测、运行可观测性与 PR 监听（13 条子命令，统一调用 /v1/*）
ello automation constraints [--harness-id native|claude|codex|agy] [--bot-id <bot_id>]
ello automation create --name 'Repo Check' [--bot-id <bot_id>] --trigger-kind cron --schedule-expr '*/15 * * * *' --prompt '检查构建与阻塞项'
ello automation list [--bot-id <bot_id>] [--enabled-only] [--trigger-kind cron|interval|event|manual]
ello automation show <automation_id>
ello automation update <automation_id> [--schedule-expr '*/30 * * * *'] [--delivery-policy always]
ello automation enable <automation_id>
ello automation disable <automation_id>
ello automation run <automation_id> [--override-prompt '...'] [--event-payload-json '{...}']
ello automation runs <automation_id> [--limit 50] [--cursor <cur>]
ello automation run-show <automation_id> <run_id>
ello automation delete <automation_id>

# 挂载一次性 PR 状态变更等待（本地无 Webhook 时自动走按需 ETag 304 免配额轮询，唤醒回原会话）
ello automation watch-pr owner/repo#42 \
  --for 2h \
  --item witem_01JFD... \
  --max-fix 2 \
  --prompt 'PR #42 状态已变更，请先通过 ello github pr-view 核查 CI 与评审结论。'

# 主动取消未触发的 PR 监听
ello automation unwatch wait_01JFD...

# 1. 检查 GitHub 认证、Scope 权限与 API 速率余量
ello github status [--require-workflow-scope]

# 2. 查看 PR 综合快照（状态、冲突性、CI 汇总、未解决评审线程数，默认启用 ETag 缓存）
ello github pr-view owner/repo#42 [--refresh]

# 3. 查询 GitHub 调用审计记录（Agent 运行期自动限定本 Bot；宿主机令牌支持 --bot 全局筛选）
ello github audit [--outcome allowed|denied|error] [--bot <id_or_name>] [--limit 50] [--cursor <cur>]

# 4. 查询与设置按 Bot 授权策略（仅宿主机公开令牌可用；Agent 运行令牌调用必返 HOST_TOKEN_REQUIRED / 403）
ello github policy show
ello github policy set --mode allowlist --allow-bot lead --allow-bot developer
ello github policy set --mode all
```

---

## 6. 关键设计取舍

1. **「无壳 `precheck_cmd` + 自然语言提示词」取代拖拽式流程图**：研发巡检场景里，90% 的定时触发并没有异常变化；先用零 Token 成本的受限命令（如 `git status --porcelain`）快速筛掉空跑，确有变更再唤醒 Bot 用大模型推理决策，既省额度又比维护脆弱的图形节点连线更直观可靠。
2. **本地按需 `ETag 304` 轮询兜底 `watch-pr`，且唤醒回到原等待会话**：绝大多数个人开发机运行在家庭或办公 NAT 内网，强制要求配置公网 Webhook 会让 `watch-pr` 无法开箱即用。仅在有 `armed` 监听时按 `If-None-Match` 轻量轮询（`304` 不扣 GitHub 配额、无监听零请求），并在触发时直接唤醒原 `owner_session_id`，让开发者零配置即可获得完整的异步盯单体验。
3. **对 `uncertain` 外发状态停止盲目重发，避免研发群刷屏**：IM 平台网络超时无法保证“未收到响应等于未发出”，盲目自动重试极易在群聊连续刷出多条长篇报告；`outbox.go` 仅对明确可重试错误通过 `ProcessDueRetries` 执行最多 3 次指数退避（`1s / 5s / 15s`），对超出退避或去重窗且结果不明的请求落盘为 `uncertain` 终止自动重发并经 Global Delta SSE（`outbox_item`）推送状态变更，彻底杜绝群聊刷屏事故。
