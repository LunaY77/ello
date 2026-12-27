# 04 · Bot 生命周期、会话内建 Bot 提案与四页签概览

## 1. 设计背景与边界

在多智能体工程平台中，如果把执行任务的子智能体设计成用完即毁的“匿名后台临时工”，很快就会碰到三个棘手问题：第一，没有稳定身份就无法沉淀跨会话的职责人设（`SOUL.md`）与工程经验记忆（`MEMORY.md`）；第二，权限档位、可用技能、项目目录授权与外部连接器白名单无处挂载；第三，当一个协调者 Bot 在运行中发现需要新增一名专职角色（例如“移动端构建工程师”）时，若允许 `agent_run` 直接无审批创建高权限实体，会导致不可控的权限扩张。

Ello 确立了**「一切皆命名 Bot」**的架构定位：平台层不存在匿名 Worker（单次运行内部仍可自由使用引擎原生轻量 Subagent），每一个长期协作角色都是拥有独立名称、独立主对话（Home Chat）、独立磁盘目录与独立权限边界的一等公民。本方案覆盖：

- **统一单名制与命名约束**：大小写不敏感唯一 `name_key`、全站界面零 `@` 显示前缀、9 枚内置确定性头像与 OKLCH 底板微光映射；
- **完整生命周期与资产安全回收**：原子新建、暂停/恢复（`paused`）、通知静音（`muted`）、主对话轮换、软删归档（`mode="archive"`）与强制资产过户或孤儿归档的硬删除（`mode="hard"`）；
- **会话内原子建 Bot 提案（`POST /v1/bots/offer`）**：Agent 受控发起 `inbox_items(kind='bot_offer')` 提案卡，人类在对话流内可修改参数并单事务批复建 Bot；
- **`$ELLO_HOME/bots/<bot_id>/` 沙箱磁盘布局**；
- **单 Bot 四页签概览页 `LiveBotOverviewPage`（`/b/:botId`）**：`chats`（零 `/records` 静态缩略图）| `items`（扁平工作项）| `memory`（内嵌双栏人设与记忆）| `about`（内嵌单栏配置），无需任何额外侧边检查器栏。

> **明确不做什么**：两层 Markdown 记忆（`MEMORY.md` + `memory/<topic>.md`）的检索算法与记忆整理（Memory Tidy）快照回滚细节详见 [`11-layered-memory-soul-and-tidying.md`](./11-layered-memory-soul-and-tidying.md)；跨 Bot 邮件与任务委派详见 [`10-mailbox-delegation-and-waits.md`](./10-mailbox-delegation-and-waits.md)。

---

## 2. 端到端业务与技术主链路

### 2.1 统一单名制、头像归属与磁盘目录初始化

1. **命名规范与零 `@` 界面法则**：
   - `ValidateBotName` 强制名称长度在 `1..64` Unicode 字符之间，入库前自动剥离任何前导 `@`，严禁包含 `@`、`/`、`\`、反引号、`[`、`]`、`<`、`>` 及控制字符，并折叠大小写生成 `name_key`。
   - 全站侧栏、顶栏面包屑、会话卡片、工作项列表与系统通知均直接展示纯净名称（如 `developer`，绝不拼接 `@developer`；仅在 Composer 输入 `@` 触发最长前缀提及补全与 `⌘K` 输入 `@` 筛选时使用 `@` 作为触发符）。
   - `BotAvatar` 严格只表达「当前实体归属于哪个 Bot」：未指定 `avatar_ref` 时按 `botId` 执行 32-bit FNV-1a 确定性哈希，映射至 9 枚 `192×192` 内置预设头像（`turtle`/`owl`/`fox`/`shiba`/`cat`/`panda`/`astronaut`/`robot`/`studio`）及对应校准 OKLCH 色相。
2. **`$ELLO_HOME/bots/<bot_id>/` 磁盘沙箱布局**：
   ```text
   $ELLO_HOME/bots/<bot_id>/
   ├── SOUL.md           # Bot 职责与行为准则（16-hex SHA-256 强 ETag 同步至 bots.soul_revision）
   ├── MEMORY.md         # 第一层记忆索引（16-hex SHA-256 强 ETag，每次运行自动注入提示词）
   ├── AGENTS.md         # SyncBotHomeGuidance 托管生成的平台协作与 CLI 指引（绝不覆盖 SOUL/MEMORY）
   ├── CLAUDE.md         # 同上，面向 Claude Code 引擎的托管引导入口
   ├── memory/           # 第二层主题记忆目录（<topic>.md，12-hex SHA-256 乐观锁）
   ├── snapshots/        # 记忆整理（Memory Tidy）前置备份快照（默认保留最近 14 份支持一键撤回）
   └── workspace/        # 无 Git 项目任务时的专属工作目录（映射为 botws_<bot_id> 只读虚拟根供前端预览）
   ```
   所有磁盘读写均通过 `server/pkg/safefs` 的 Go 1.25 `os.OpenRoot` 沙箱句柄执行，自动拦截符号链接逃逸与 Windows NTFS Directory Junction。`PrepareBotForTx` 先在磁盘准备好上述目录与初始文件，若随后的 SQLite `WriteTx` 提交失败，立即调用 `prep.Cleanup()` 递归清理新建目录，保证数据库与文件系统不留半成品。

### 2.2 会话内建 Bot 提案（`POST /v1/bots/offer`）与单事务批复主链路

运行中的 Agent（`agent_run` 角色）无权调用管理员专属的 `POST /v1/bots`（调用会收到 `403 auth.host_token_required`），只能调用 `POST /v1/bots/offer` 提交创建提案：

```mermaid
sequenceDiagram
    autonumber
    participant Agent as "运行中 Bot (agent_run)"
    participant Server as "ello-server (session & bot service)"
    participant DB as "SQLite (WriteTx + change_events)"
    participant Disk as "$ELLO_HOME/bots/ (os.OpenRoot)"
    participant UI as "会话内提案卡 & LiveBotOverviewPage"

    Agent->>Server: POST /v1/bots/offer (name, role, initial_soul, default_harness_id, project_ids...)
    Server->>Server: 校验命名合法性、重名冲突 (409) 及项目/连接器存在性，计算 args_hash
    Server->>DB: WriteTx 插入 inbox_items (id="offer_*", kind="bot_offer", state="pending") + Outbox
    Server->>Server: 向当前会话 .v4.jsonl 追加 system.notice (code="bot.create_offer") 并广播 Session SSE
    Server-->>UI: Global SSE inbox.created + Session SSE system.notice 渲染内联建 Bot 提案卡

    Note over UI: 工程师审阅提案，可原位微调名称/模型/权限档位后点击「批准创建」
    UI->>Server: POST /v1/sessions/{sid}/bot-offers/{offer_id} (action="accept", override_proposal)
    Server->>Disk: PrepareBotForTx 预建 bots/{new_bot_id}/ (SOUL.md, MEMORY.md, AGENTS.md, workspace/)
    Server->>DB: 单次 WriteTx CAS 抢占 inbox_items(state="pending" -> "approved")
    Note over Server,DB: 同一 WriteTx 内原子插入 bots + bot_projects + connector_bot_acl + sessions(kind="home")
    Server->>Server: 追加 system.notice (code="bot.create_offer.resolved")；若原会话空闲则自动唤醒通知结果
    Server-->>UI: Global SSE 推送 bot.created + session.created + inbox.state_changed，侧栏即刻出现新 Bot
```

### 2.3 单 Bot 四页签概览页 `LiveBotOverviewPage`（`/b/:botId`）

进入 `/b/:botId` 时，`LiveBotOverviewPage` 外层以 `key={botId}` 挂载，确保切换不同 Bot 时瞬间清空局部筛选与弹窗状态，绝不产生跨 Bot 残影。页面顶部展示无 `@` 身份头与主操作按钮，主体由 **4 个一级页签**组成（已彻底取消任何右栏检查器面板）：

1. **`chats`（会话缩略图总览）**：
   - 上半区首张固定为主对话卡（`home` 规格：`292×150px` 纸面 + `30px` 底栏），其后排列活跃子会话卡（`active` 规格：`220×136px` 纸面 + `30px` 底栏），支持一键「放到旁边」在工作台右分屏并排打开。
   - **四态优先级排序**：严格按 `asking`（存在待决提问/审批）> `unread`（未静音且有新回复）> `running`（正在执行）> `quiet`（安静空闲）排列，同态内按 `updated_at DESC` 排序。
   - **零 `/records` 请求硬约束**：所有缩略图卡片只消费 `GET /v1/sessions` 返回的 `SessionView` 轻量投影字段（`title`、`last_message_preview`、`origin_bot_name`、`origin_automation_name`、`pending_inbox_count` 等），严禁在概览卡片内挂载完整对话流或逐卡拉取 `/v1/sessions/{sid}/records`。
   - **来源角标克制原则**：卡片顶部的来源标识（委派自其他 Bot 或由自动化触发）统一使用单色线条图标（委派 `CornerDownRight`、自动化 `CalendarClock`、常规对话 `MessageSquare`），绝不在当前 Bot 的会话卡上混画其他 Bot 的彩色头像。
2. **`items`（扁平工作项列表）**：
   - 按 `needs_you > in_progress > waiting > done` 四组状态展示归属或关联该 Bot 的扁平工作项，支持顶栏状态筛选；点击任意工作项不直接改写状态，而是将当前列表按等待时长锁序注入并唤起全局唯一 `LiveDeckOverlay`。
3. **`memory`（人设与记忆工作区）**：
   - 直接内嵌扁平双栏形态的 `LiveBotConfigView`：左栏切换 `SOUL.md`、`MEMORY.md` 只读/编辑索引与全部 `memory/<topic>.md` 主题条目，右栏提供带强 ETag 乐观锁的 Markdown 编辑器与手动「立即整理记忆」触发入口。访问 `?tab=about&section=memory` 或 `section=soul` 深链时会自动无痕重定向并规范化为 `?tab=memory`。
4. **`about`（运行配置与生命周期控制）**：
   - 直接内嵌单栏形态的 `LiveBotConfigView`：集中管理名称/角色/预设头像、默认引擎（`native`/`claude`/`codex`/`agy`）与主备模型、思考深度（`default_effort`）、默认权限档位（`default_permission_mode`）、谁可发起协作（`who_can_ask`）、项目目录授权（`bot_projects`）、外部连接器绑定，以及真实的 `paused`（暂停/恢复）、`muted`（通知静音）、主对话重置与归档/删除操作。

---

## 3. 核心状态机与并发控制

### 3.1 Bot 生命周期与 `bot_offer` 提案状态机

```mermaid
stateDiagram-v2
    state "Bot 实体生命周期 (bots 表)" as BotLifecycle {
        [*] --> Active: "POST /v1/bots 或批复 bot_offer"
        Active --> Paused: "POST /v1/bots/:id/pause (enabled=0, paused=1)"
        Paused --> Active: "POST /v1/bots/:id/resume (enabled=1, paused=0)"
        Active --> ActiveMuted: "POST /v1/bots/:id/mute (muted=1，不中断运行)"
        ActiveMuted --> Active: "POST /v1/bots/:id/unmute (muted=0)"

        Active --> Archived: "DELETE /v1/bots/:id?mode=archive (置 archived_at，停用自动化)"
        Paused --> Archived: "DELETE /v1/bots/:id?mode=archive"
        Archived --> Paused: "Unarchive 恢复 (校验活跃 name_key 无重名冲突)"

        Active --> HardDeleted: "DELETE ?mode=hard (无活跃 Run + 资产过户或孤儿归档)"
        Archived --> HardDeleted: "DELETE ?mode=hard (物理删除记录与 bots/{id}/ 目录)"
    }

    state "会话内建 Bot 提案状态机 (inbox_items kind=bot_offer)" as OfferFSM {
        [*] --> pending: "POST /v1/bots/offer"
        pending --> approved: "人类 accept/approve (同事务原子建 Bot)"
        pending --> rejected: "人类 reject/dismiss"
        pending --> cancelled: "提议方 Bot 主动撤回 POST /v1/bots/offers/:id/cancel"
    }
```

### 3.2 并发竞态控制与安全删除门禁

1. **暂停态（`paused`）与静音态（`muted`）的正交隔离**：
   - `muted = 1` 仅影响客户端通知弹出与全局未读角标汇总，Bot 依然正常接收邮件、响应定时自动化与执行任务；
   - `paused = 1`（与 `enabled = 0` 在 `buildBotUpdatePlan` 中强制双向同步）则会立即调用 `invalidateBotSessions(botID)` 吊销持久引擎连接桥，阻断所有自动唤醒、邮箱派发与定时调度，直到显式恢复。
2. **局部唯一索引支持归档后同名重建**：
   - `bots` 表在 `name_key` 上建立局部唯一索引 `uq_bots_active_name_key ON bots (name_key) WHERE archived_at IS NULL`。当旧 `reviewer` Bot 被软删归档后，团队可以立即创建全新的 `reviewer` Bot 而不触发唯一约束报错；若此后尝试恢复已归档的旧实例，`Unarchive` 会在 `WriteTx` 内先检测重名冲突并返回 `409 common.conflict`。
3. **主对话轮换（`ResetBotHomeSession`）忙态保护**：
   - 每个活跃 Bot 由局部唯一索引 `uq_sessions_bot_home` 保证最多只有一条未归档的 `session_kind = 'home'` 主对话。调用 `POST /v1/bots/{bot_id}/home-session/reset` 时，若旧主对话仍有活跃 Run 或 `pending` 审批项且 `force_stop = false`，立刻拒绝并返回 `409 common.resource_busy`；当 `force_stop = true` 时，先强停在途进程、将挂起审批置为 `ignored` 并唤醒阻塞中的 `--wait` 调用方，随后在同一 `WriteTx` 内归档旧主对话并创建全新主对话。
4. **硬删除双前置铁律与提案 CAS 单次抢占**：
   - `DELETE /v1/bots/{bot_id}?mode=hard` 强制校验两道门槛：① 名下不存在 `running` / `waiting_for_user` / `waiting_for_peer` 的活跃 Run（否则返 `409 common.resource_busy`）；② 必须显式指定另一个活跃目标 `reassign_to_bot_id`（在单事务内把关联项目默认负责人、连接器、工作树所有权、会话、历史运行记录与自动化规则完整过户），或者显式传 `allow_orphan_archive=true`（将关联会话归档解绑），否则直接返 `422 common.validation_error`。事务提交后才物理移除 `$ELLO_HOME/bots/<bot_id>/`。
   - `ResolveBotOffer` 与 `CancelBotOffer` 均通过进程内 `(sessionID, offerID)` 细粒度互斥锁加 SQLite `WHERE id = ? AND state = 'pending' AND revision = ?` CAS 更新。若提案刚被 Agent 主动取消，人类随后点击「批准」会精确收到 `409 common.conflict`，绝不会创建出多余的幽灵 Bot。

---

## 4. 数据库结构与存储不变量

### 4.1 精确对齐 `00001_init.sql` 的实体关系图

```mermaid
erDiagram
    bots {
        TEXT id PK "bot_* 前缀不可变 ULID"
        TEXT name "显示名 (1..64 字符, 无前导 @)"
        TEXT name_key "大小写折叠唯一键"
        TEXT role "职责简介"
        TEXT icon "默认 code"
        TEXT color "默认 indigo"
        TEXT avatar_ref "预设头像名或自定义引用"
        INTEGER enabled "0 | 1 (与 paused 反向同步)"
        INTEGER paused "0 | 1"
        INTEGER muted "0 | 1"
        TEXT archived_at "NULL 表示活跃"
        TEXT default_harness_id "默认 native"
        TEXT default_model "默认主模型"
        TEXT fallback_model "降级备选模型"
        TEXT default_effort "默认 medium"
        INTEGER default_fast "0 | 1"
        TEXT default_permission_mode "CHECK: inherit|ask|accept_edits|smart_auto|full_access"
        TEXT computer_target "CHECK: local | cloud"
        TEXT who_can_ask "CHECK: owner_only | whitelist | any_connector_peer"
        TEXT allowed_skills_json "JSON 字符串数组"
        TEXT mem_tidy_config_json "自动记忆整理配置 JSON"
        TEXT notify_prefs_json "通知细分开关 JSON"
        TEXT soul_revision "SOUL.md 16-hex SHA-256 ETag"
        TEXT folder_id FK "ON DELETE SET NULL"
        INTEGER folder_position "CHECK: >= 0"
        INTEGER revision "乐观锁版本号"
    }

    bot_projects {
        TEXT bot_id PK,FK "REFERENCES bots(id) ON DELETE CASCADE"
        TEXT project_id PK,FK "REFERENCES projects(id) ON DELETE CASCADE"
        TEXT access_role "CHECK: member | readonly"
        TEXT created_at "授权时刻"
    }

    projects {
        TEXT id PK "proj_* 前缀 ULID"
        TEXT name "项目名"
        TEXT root_path "本地或远端根路径"
        TEXT default_bot_id FK "REFERENCES bots(id) ON DELETE SET NULL"
    }

    sessions {
        TEXT id PK "sess_* 前缀 ULID"
        TEXT session_kind "home 主对话受局部唯一约束"
        TEXT bot_id FK "REFERENCES bots(id) ON DELETE RESTRICT"
        TEXT archived_at "NULL 表示未归档"
    }

    bots ||--o{ bot_projects : "bot_id (CASCADE)"
    projects ||--o{ bot_projects : "project_id (CASCADE)"
    bots ||--o{ sessions : "bot_id (RESTRICT)"
    bots ||--o{ projects : "default_bot_id (SET NULL)"
```

### 4.2 核心存储不变量

1. **外键 `ON DELETE RESTRICT` 防误删保护**：`sessions.bot_id`、`runs.bot_id`、`work_items.owner_bot_id`、`delegation_dispatches.bot_id` 与 `bot_messages.from_bot_id/to_bot_id` 对 `bots(id)` 全部采用 `ON DELETE RESTRICT`。任何绕过资产过户/清理逻辑的裸 `DELETE FROM bots` 都会被 SQLite 外键引擎直接拦截回滚。
2. **活跃主对话 1:1 唯一性**：由 `uq_sessions_bot_home ON sessions (bot_id) WHERE session_kind = 'home' AND archived_at IS NULL` 保证每个未归档 Bot 恒有且仅有一条当前主对话。
3. **双乐观锁并行不变量**：结构化元数据列变更走整数 `bots.revision`（`expected_revision`）；磁盘 `SOUL.md` 正文变更走 16 位十六进制 SHA-256 摘要 `expected_etag` 并同步回写 `bots.soul_revision`，防止表单改名与编辑器改人设互相踩踏。
4. **托管指引与用户人设物理分离**：平台升级 Skills 或 CLI 约定后，`SyncBotHomeGuidance` 仅刷新 `bots/<bot_id>/AGENTS.md` 与 `CLAUDE.md`，严禁自动覆写用户精心调校的 `SOUL.md` 与 `MEMORY.md`。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 HTTP 路由

| 方法与路径 | 允许角色 | Scope / 幂等 | 功能说明 |
| :--- | :--- | :--- | :--- |
| `GET /v1/bots` | `local_admin`, `ui_client`, `agent_run` | `bots:read` | 分页列举 Bot 目录（`agent_run` 仅获只读目录投影，供跨 Bot 寻址）。 |
| `POST /v1/bots` | `local_admin`, `ui_client` | `api:write`（幂等） | 原子创建新 Bot、磁盘沙箱目录、项目授权与初始主对话。 |
| `GET /v1/bots/{bot_id}` | `local_admin`, `ui_client` | `api:read` | 获取完整 `BotDetailView`（含 `runtime_summary` 与 `memory_stats`）。 |
| `PATCH /v1/bots/{bot_id}` | `local_admin`, `ui_client` | `api:write`（幂等） | 携带 `expected_revision` 局部更新身份、模型、权限、目录授权或文件夹位置。 |
| `DELETE /v1/bots/{bot_id}` | `local_admin`, `ui_client` | `api:write`（幂等） | `mode=archive`（默认软归档）或 `mode=hard`（配合 `reassign_to_bot_id` 或 `allow_orphan_archive=true`）。 |
| `POST /v1/bots/{bot_id}/pause`<br>`POST /v1/bots/{bot_id}/resume` | `local_admin`, `ui_client` | `api:write`（幂等） | 暂停或恢复指定 Bot 的后台自动唤醒与调度。 |
| `POST /v1/bots/{bot_id}/mute`<br>`POST /v1/bots/{bot_id}/unmute` | `local_admin`, `ui_client` | `api:write`（幂等） | 切换指定 Bot 的桌面通知静音开关。 |
| `POST /v1/bots/{bot_id}/home-session/reset` | `local_admin`, `ui_client` | `api:write`（幂等） | 归档当前主对话并原子生成新主对话（支持 `force_stop`）。 |
| `GET /v1/bots/{bot_id}/projects`<br>`PUT` / `DELETE /v1/bots/{bot_id}/projects/{project_id}` | `local_admin`, `ui_client` | `api:read` / `api:write` | 查询、授予（`member`\|`readonly`）或撤销 Bot 对项目的访问授权。 |
| `POST /v1/bots/offer` | `agent_run` | `approvals:write`（幂等） | Agent 在当前会话内提交建 Bot 提案卡（返回 HTTP `201 Created` 与 `offer_id`）。 |
| `GET /v1/bots/offers`<br>`GET /v1/bots/offers/{offer_id}`<br>`POST /v1/bots/offers/{offer_id}/cancel` | `agent_run` | `approvals:read` / `approvals:write` | Agent 查询或主动撤回当前会话内由自己发起的建 Bot 提案。 |
| `POST /v1/sessions/{sid}/bot-offers/{offer_id}` | `local_admin`, `ui_client` | `api:write`（幂等） | 人类批准（支持 `override_proposal` 覆写参数并单事务建 Bot）或拒绝提案（亦可经统一 `POST /v1/inbox/{item_id}/resolve` 处理）。 |

### 5.2 实时流事件与 `ello bot` CLI 契约

- **Global Delta SSE**：广播 `entity.changed (entity="bot", action="created|updated|deleted|state_changed")` 与提案对应的 `entity="inbox"` 状态流转；
- **Per-Session SSE**：提案发起与批复时分别在原会话流广播 `system.notice`，`code` 为 `"bot.create_offer"` 与 `"bot.create_offer.resolved"`。
- **`ello bot` 可执行子命令（共 6 条）**：
  ```bash
  # 列举所有活跃 Bot（可被人类或运行中的 Agent 调用）
  ello bot list --fields id,name,role,default_harness_id

  # 宿主机管理员直接创建或归档删除 Bot（删除操作强制要求显式 --yes）
  ello bot create --name qa-runner --role '端到端回归测试工程师' --harness codex
  ello bot delete qa-runner --yes

  # 运行中 Agent 通过 --offer 发起 Bot 创建提案（调 POST /v1/bots/offer）
  ello bot create --offer --name qa-runner --role '端到端回归测试工程师' --harness codex

  # 读取当前人设，或由运行中 Agent 提交/撤回 SOUL.md 修改提案
  ello bot soul show --bot developer
  ello bot soul propose-edit --content-file ./proposed-soul.md --reason '补充测试门禁约定'
  ello bot soul cancel inb_01JXYZ...
  ```
  退出码：`0` 成功；`2` 名称含非法字符或硬删除未传过户策略；`3` 越权调用宿主机专属管理操作（如 `agent_run` 调用 `bot delete`，或非 `agent_run` 宿主机受限令牌调用不带 `--offer` 的 `bot create`）；`4` 目标 Bot 不存在；`5` `agent_run` 下调用 `bot create` 漏传 `--offer`（`reason: offer_required`）、同名活跃 Bot 已存在、提案已终结或 `expected_revision` 冲突。

---

## 6. 关键工程取舍

### 6.1 「一切皆命名 Bot」+ `bot_offer` 提案制 vs 允许 Agent 随意动态生成匿名 Worker
- **备选路线**：允许运行中的 Agent 随时在内存中无限制 `spawn` 具有独立工作树写权限的匿名 Worker，任务跑完就销毁身份。
- **当前取舍**：把单次推理内部的只读探索交给引擎轻量 Subagent，而凡是跨工作树写代码、发邮件、接管连接器的协作实体一律收敛为持久化命名 Bot；当现有团队缺少某类专职角色时，通过 `POST /v1/bots/offer` 走人类单次批复创建。这彻底堵住了失控提示词无限裂变高权限后台身份的安全漏洞，同时让每次跨角色协作都能持续沉淀长期记忆；代价是首次扩充新角色时需要用户点一次确认按钮。

### 6.2 单 Bot 概览页内嵌 4 页签（无右栏检查器）vs 常驻三栏/四栏带右侧属性检查器
- **备选路线**：保留传统三页签概览，同时在窗口右侧常驻一条 `320px` 宽的属性检查器侧栏用于改配置、看记忆和看任务。
- **当前取舍**：彻底移除右侧检查器栏，将概览页规整为 `chats | items | memory | about` 四个全宽主舞台页签，`memory` 采用宽敞的双栏 Markdown 编辑布局，`about` 采用清晰的居中单栏表单。这消除了“左边有侧栏、中间是列表、右边又塞一条窄检查器”的视觉挤压感，在 `1200px` 常规笔记本屏幕上给会话卡片网格和 `SOUL.md` 编辑器释放了充足呼吸空间；代价是在浏览会话列表时若想修改 Bot 默认模型，需切一次 `about` 页签。

### 6.3 概览页静态会话缩略图零 `/records` 请求 vs 挂载微型真实对话流组件
- **备选路线**：每张会话缩略图卡片挂载缩小版的 `Transcript` 组件，各自请求 `/v1/sessions/{sid}/records?limit=5` 渲染真实气泡与代码块。
- **当前取舍**：在服务端每次写入会话记录时预先脱敏计算 `sessions.last_message_preview` 并随 `SessionView` 列表一次性返回，前端 `SessionThumbnailItem` 严格零 `/records` 请求、纯文本微排版渲染。这样即便 All Bots 画布或高产 Bot 概览页同屏展示几十张会话卡，网络请求依然只有 1 次列表查询，首屏渲染毫无 N+1 瀑布流延迟；代价是缩略图卡片内不展示多轮历史完整富文本细节。
