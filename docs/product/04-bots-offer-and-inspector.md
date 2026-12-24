# Bot 生命周期、原子提案卡与配置工作区规范

## 1. 业务背景与概念边界

在多专职 Agent 协作工作台中，每个 Bot 拥有独立的角色指令（`SOUL.md`）、双层长期记忆、默认执行引擎与模型、工作目录授权以及外部连接器访问策略。系统既要支持用户一屏零滚动快速创建或调整专职 Bot，又要支持运行中的 Agent 在对话中提议招募新成员，并确保暂停、重置主会话与删除退场时数据完整、外键安全、工作区资源干净释放。

在身份模型与安全边界上，本规范确立三项核心约束：
- **全栈统一单名制（零 `@` 前缀）**：每个 Bot 仅维护唯一可读名称 `bots.name`（`1..64` 字符，全库忽略大小写唯一），界面任何位置均以纯名展示，不拼接 `@` 前缀。
- **简洁二态生命周期**：Bot 生命周期严格为 **`活跃 (active) ↔ 已暂停 (paused) → 删除 (deleted)`**，暂停态统一由单一 `bots.paused` 控制，不再需要的 Bot 通过全表资产过户或单 Bot 安全清理彻底删除并立即释放名称。
- **人类确认建 Bot 与人设变更铁律**：无论 Agent 处于何种权限档位，均禁止静默创建常驻 Bot 或直接改写磁盘 `SOUL.md`；招募新成员必须经 `ello bot create --offer` 渲染内联提案卡（明示待授权连接器），调整自身人设必须经 `ello bot soul propose-edit` 渲染 Unified Diff 审批卡（`SoulEditProposalCard`，详见 [11 两层记忆与人设审批](./11-layered-memory-and-tidying.md)），均由人类点击批准后由控制面原子落盘。

**功能范围**：
- **当前覆盖**：统一单名制、一屏零滚动新建弹窗（`NewBotDialog`）、单一 `paused` 暂停态、重置主会话（真实终止运行进程组与回退挂起提问）、带全表资产过户或单 Bot 孤儿清理的安全删除（`ello bot delete` 仅限宿主机令牌可用）、服务端单事务原子 `Bot Offer`（明示连接器 + `list`/`status`/`cancel` 管理 + 空闲自动唤醒）、单 Bot 三页签总览（`/b/:botId` · `BotOverviewPage`）与满画布配置工作区（`BotConfigView` 6 分区）。
- **明确边界**：不支持 Agent 免确认自动建常驻 Bot、不支持跨远端主脑分布式 Offer 事务、不在 Bot 配置界面暴露布尔工具开关或未接入调度的虚假开关。

---

## 2. 界面布局与交互主链路

### 2.1 人工一屏新建（`NewBotDialog`）、暂停横幅与安全删除流

![人工一屏新建 Bot 弹窗：顶栏原地模板切换、56px 头像选择器、单名与职责输入、初始 SOUL.md 画布与三行零滚动键值属性表](./assets/p04-new-bot-dialog.png)

1. **一屏零滚动新建流程（`NewBotDialog`，上图）**：
   - 从侧栏 `Bots` 区 `+`、首页 0-Bot 就绪卡、`⌘K` 命令面板或提案卡「编辑…」唤起，主体定宽 `620 × 462px` 实现一屏零滚动；顶栏支持原地切换快速模板（空白 / 代码开发 / 每日简报 / 深度调研 / 质量巡检，自动生成不冲突默认名）。
   - **身份与指令区**：选择预设头像或上传图片、填写唯一纯名（`1..64` 字符，自动拦截重名与非法字符）与一句话职责 `role`、编写初始 `SOUL.md`（若正文已含一级标题则原样保留，不重复拼接双行 `# Name`）。
   - **三行自解释属性表**：依次配置执行引擎与默认模型（支持快速模式时显示 `fast` 开关）、推理深度与默认权限档位、以及关联工作目录与外部连接器授权。按下 `⌘↵`（Win/Linux `Ctrl+↵`）提交创建后，控制面立即初始化专属目录与 `Home` 主会话，普通新建直接导航进入 `/b/:botId`，来自提案卡「编辑…」则保持在原会话并同步更新卡片状态。
2. **单一暂停态（`paused`）与重置主会话**：
   - 在 `/b/:botId` 配置页切换「暂停 Bot」后更新 `bots.paused`，立即挂起该 Bot 名下定时/事件工作流与自动唤醒；`/b/:botId` 顶部展示中性暂停横幅与「已暂停」徽标（附一键「恢复启用」按钮），同时保留人类手动打开会话对话的能力。
   - 触发重置主会话（`ResetHomeChatDialog`）：空闲态直接归档旧 `Home` 并轮换全新 `Home` 主会话；若存在活跃运行或未决提问，弹出默认聚焦「取消」的二次确认框，确认强停后真实终止进程组、清空排队队列、归档附属旁问线程，并将关联的 `needs_you` 工作项作废提问后退回 `in_progress`。
3. **安全删除流（`BotConfigGeneralSection` / `DeleteBotDialog`）**：
   - 存在活跃运行（`running / waiting_for_user / waiting_for_peer`）时阻止直接删除并提示先停止任务。
   - 存在其他活跃 Bot 时，在「通用与身份」底部原位展开二次确认区（默认聚焦「取消」防误删），选择接管 Bot 后在单事务内把会话、工作项、Worktree、工作流、Swarm 派发与邮箱记录完整过户再删除，同步释放原名并清理前端工作台缓存；仅剩最后一个 Bot 时支持 `allow_orphan_archive` 单 Bot 安全清理，磁盘 `$ELLO_HOME/bots/<bot_id>/` 目录默认保留备查。

### 2.2 对话流原子建 Bot 提案卡、三页签 Bot 总览与 `BotConfigView` 配置大画布

![Bot 概览与完整配置工作区：单 Bot 底色微光下的三页签总览（会话 | 任务 | 配置）、满画布 BotConfigView 6 分区配置与对话流内联 BotCreateOfferCard](./assets/p04-bot-offer-and-inspector.png)

1. **对话流内联建 Bot 提案卡（`BotCreateOfferCard`）**：
   - Agent 调用 `ello bot create --offer` 后，在当前对话流原位插入 `pending` 态提案卡：完整摊开头像、提议名称、职责、引擎/模型、推理深度、权限档位、绑定项目、**显式列出的待授权外部连接器芯片（`connector_ids`，绝不静默授权）**及可展开预览的 `SOUL.md`。
   - **三种人类拍板动作**：
     - **一键「创建」**（无重名时）：携带 `expected_revision` / `expected_args_hash` 调用服务端原子接口，在同一 SQLite `WriteTx` 内以 `WHERE id = ? AND state = 'pending' AND revision = ?` 抢占 `inbox_items` 并完成建 Bot + 绑项目 + 授连接器 + 落盘终态，卡片原地收拢为单行回执并附「打开会话 ↗」；若发起会话此时空闲，服务端自动唤醒发起方继续后续编排。
     - **「编辑…」或重名冲突时的「重命名并创建…」**：携带全套提案与 `offer_id` / `expected_revision` 打开 `NewBotDialog`（底部注明提议来源 Bot），重名时自动聚焦并全选名称输入框，提交时同样经 `POST /v1/sessions/:sid/bot-offers/:offer_id` 携带 `override_proposal` 走统一原子校验与创建路径（绝不绕过 Offer 校验直接调 `POST /v1/bots`）。
     - **「忽略」或 Agent 侧 `ello bot offer cancel`**：经 `WriteTx` CAS 落盘终态（`dismissed` / `rejected` / `cancelled`）并通过 `change_events` Global SSE 实时推送至前端，卡片即时切换为不可操作只读条；对任意已终态 Offer 再次发起创建或编辑创建一律返回 `HTTP 409 CONFLICT`。
2. **单 Bot 三页签总览（`/b/:botId` · `LiveBotOverviewPage` / `BotOverviewPage`）**：
   - 承接外层 `[data-bot-floor]` 环境底色微光，顶部呈现 `60px` 大号头像、纯 Bot 名、职责与 **`会话 | 任务 | 配置`** 三切页（支持键盘左右方向键切换，`key={botId}` 彻底隔离跨 Bot 状态）：
     - **`会话`（`BotOverviewChatsTab`）**：上方展示主对话大卡与活跃会话缩略卡，下方提供检索框、来源筛选与按日期分组的安静会话列表（首屏 6 条，点击「更早的 N 个」按 20 条增量展开），支持新建、重命名、归档、删除及「放到旁边」并排打开。
     - **`任务`（`BotOverviewItemsTab`）**：展示该 Bot 归属与参与的工作项清单及状态筛选条，点击任意条目即打开全局唯一 `LiveDeckOverlay`。
     - **`配置`（`LiveBotConfigView` / `BotConfigView`）**：直接嵌入满画布 Bot 配置与人设/记忆工作区。
3. **`BotConfigView` 一体化圆角纸面配置工作区（6 分区）**：
   - 圆角 `--paper` 画布内嵌 `192px` 无框左子导航（容器宽度 `< 840px` 自动退让为顶部紧凑横向分区条），按 **`配置`（4 项）** 与 **`人设与记忆`（2 项）** 清晰分组，按 `botId` 独立串行队列即时保存并仅在落盘成功后展示「已保存」提示：
     1. **`通用与身份`（`BotConfigGeneralSection`）**：头像快捷预设与本地上传（校验 MIME 与体积上限）、纯名编辑、一句话职责、所属单层文件夹、单 `paused` 开关、`muted` 静音控制与底部原位二次确认删除。
     2. **`引擎与模型`（`BotConfigEngineSection`）**：可扩展品牌图标执行引擎选择弹层（`HarnessCommandPicker`）、可搜索分组模型目录弹层（`ModelCommandPicker`，支持 38+ 模型）、按当前模型能力自动对齐的推理深度分段条（`关闭 none | 低 low | 中 medium | 高 high | 极高 xhigh`）、仅当前模型支持时露出的 `快速模式 (default_fast)` 开关，以及可搜索/可清空的 `备用回退模型 (fallback_model)`。
     3. **`权限与工作区`（`BotConfigPermissionsSection`）**：**3 档精致结构化权限单选卡**（`每次询问 / ask`、`自动编辑 / accept_edits`、`完全放行 / full_access`——零灰色解释小字、零 `> 20px` 琥珀色块铺底、**零布尔工具开关**）、`运行主机`（`本机 Mac local | 云端沙箱 cloud`）、`谁能调用`（`仅自己 owner_only | 白名单 whitelist | 已授权连接器 any_connector_peer`），以及多工作目录授权清单（`BotProjectGrant[]`，支持添加/移除目录与逐项切换 `读写 member | 只读 readonly`）。
     4. **`连接器与技能`（`BotConfigConnectorsSection`）**：连接器授权区**严格仅呈现 `GitHub`（GitHub Policy 策略授权）与 `飞书 (Feishu)`（连接器 Bot ACL 授权）两类连接器**（未连接态诚实置灰禁用，顶部提供「全局连接器 ↗」直达 `/connectors`）；下方为 `装配技能`（支持 `全部 | 项目 | 个人 | 内置` 来源筛选 + 实时搜索 + 逐项开关）。
     5. **`SOUL.md`（`BotConfigSoulSection`）**：解除 `680px` 表单宽度限制的全幅长文档工作区，顶部 `44px` 工具栏显示行数与未保存状态点、`预览 | 源码` 切换与 `保存 ⌘S`；预览态采用 `70ch` 舒展排版并配右侧无框 `本页目录`（`>= 880px` 展示，点击平滑滚动定位）；源码态提供同步滚动行号槽与按 `botId` 串行强 ETag 乐观锁保存。
     6. **`记忆库`（`BotConfigMemorySection`）**：满画布双层记忆工作区，顶部 `44px` 工具栏切换 **`MEMORY.md 索引`**（只读事实条目 + 遗忘 + `6s` 底部撤销条 + `整理索引`）、**`主题笔记 (memory/*.md)`**（左侧 `244px` 笔记清单、手动保护锁 `locked` 切换、右侧全高 Markdown 预览/源码编辑与 `⌘S` 保存、`+ 新建笔记` 弹窗与删除）与 **`项目记忆`**（项目级共享只读记忆浏览）。

---

## 3. 状态流转与端到端调用时序

### 3.1 Bot 生命周期与 `Bot Offer` 提案双状态机

```mermaid
stateDiagram-v2
    state "Bot 实体生命周期" as BotLifecycle {
        [*] --> active: 人工 NewBotDialog 创建 / 批准 Bot Offer 原子创建
        active --> paused: POST /v1/bots/:bot_id/pause (停工作流与自动唤醒，挂横幅，可手聊)
        paused --> active: POST /v1/bots/:bot_id/resume
        active --> deleted: DELETE /v1/bots/:bot_id (无活跃 Run，完成全表资产过户或孤儿归档清理)
        paused --> deleted: DELETE /v1/bots/:bot_id (释放唯一 name_key 并清理工作台缓存)
    }

    state "BotCreateOffer 提案状态机 (inbox_items kind='bot_offer')" as OfferLifecycle {
        [*] --> offer_pending: Agent 调用 POST /internal/v1/bots/offer (WriteTx 写入 inbox_items + Global SSE)
        offer_pending --> offer_created: 人类点击创建或编辑创建 (单 WriteTx CAS 抢占 + 建 Bot + 授连接器，终态不可逆)
        offer_pending --> offer_dismissed: 人类点击忽略或拒绝 (WriteTx CAS 落盘 rejected/dismissed，终态不可逆)
        offer_pending --> offer_cancelled: Agent 调用 offer cancel (WriteTx CAS 落盘 cancelled + Global SSE，再提交必返 409)
    }
```

### 3.2 服务端单事务原子批准 `Bot Offer` 与空闲自动唤醒时序

```mermaid
sequenceDiagram
    participant Agent as 发起方 Bot Run (ello bot create --offer)
    participant Bridge as Internal Bridge (/internal/v1/bots/offer)
    participant Server as ello-server (Bot & Session Service)
    participant DB as SQLite WriteTx + Journal + Outbox
    participant UI as Electron UI (BotCreateOfferCard)

    Agent->>Bridge: POST /internal/v1/bots/offer (name, role, initial_soul, default_harness_id, project_ids, connector_ids)
    Bridge->>Server: 校验名称合法性、验证全部 project_ids 与 connector_ids 真实存在
    Server->>DB: 单次 WriteTx 写入 inbox_items(id=offer_id, kind="bot_offer", state="pending", revision=1) + change_events Outbox，事务成功后追加 .v4.jsonl 摘要引用
    DB-->>UI: Global SSE 与 Session SSE 实时渲染内联 BotCreateOfferCard (显式展示待授权连接器)
    Bridge-->>Agent: 返回 offer_id、inbox_item_id 与 status="pending"

    UI->>Server: POST /v1/sessions/:sid/bot-offers/:offer_id (action="accept", expected_revision?, override_proposal?)
    Server->>DB: 单次 WriteTx CAS：WHERE id=? AND kind='bot_offer' AND state='pending' AND revision=? -> 同事务插入 bots & home session & bot_projects & connector_bot_acl -> 写入 inbox.updated Outbox；RowsAffected==0 直接返 409
    DB-->>UI: Global SSE 推送 inbox 与 bot 变更，提案卡原地收拢为单行已创建回执

    alt 发起会话当前无活跃 Run (空闲态)
        Server->>Agent: 自动触发会话级 [System Receipt] 唤醒新一轮 Run，注入已创建 Bot ID 与名称继续推进
    else 发起会话仍在运行中
        Server->>DB: 保留 bot.create_offer.resolved 决议记录，供发起方经 ello bot offer status/list 读取
    end
```

---

## 4. 核心领域模型与字段不变量

### 4.1 Bot、工作目录授权、连接器策略与资产过户关联模型

```mermaid
erDiagram
    BOT_FOLDERS ||--o{ BOTS : "可选单层归组"
    BOTS ||--o{ BOT_PROJECTS : "M:N 多项目工作区绑定"
    PROJECTS ||--o{ BOT_PROJECTS : "M:N 读写或只读授权"
    BOTS ||--o{ CONNECTOR_BOT_ACL : "M:N 飞书连接器收发授权"
    CONNECTORS ||--o{ CONNECTOR_BOT_ACL : "M:N 渠道白名单"
    BOTS ||--o{ SESSIONS : "1:1 活跃 Home + 1:N 子会话"
    BOTS ||--o{ WORK_ITEMS : "1:N 负责工作项"
    BOTS ||--o{ SWARM_DISPATCHES : "1:N 派发执行记录"
    BOTS ||--o{ BOT_MESSAGES : "1:N 跨 Bot 邮件收发"

    BOTS {
        string id PK "bot_* 前缀 ULID"
        string name "唯一展示单名 (1..64 字符, 零 @)"
        string name_key UK "小写归一化唯一键"
        string role "一句话职责说明"
        string avatar_ref "preset:* 或托管静态文件 URI"
        bool paused "单一暂停开关"
        bool muted "静音常规提醒开关"
        string default_harness_id "native | claude | codex | agy"
        string default_model "默认模型 ID"
        string fallback_model "可选备用回退模型 ID"
        string default_effort "none | low | medium | high | xhigh | max"
        bool default_fast "快速模式开关"
        string default_permission_mode "inherit | ask | accept_edits | smart_auto | full_access"
        string computer_target "local | cloud"
        string who_can_ask "owner_only | whitelist | any_connector_peer"
        string soul_revision "SOUL.md 强 ETag 摘要"
        string folder_id FK "所属文件夹 ID"
        int revision "乐观锁版本号"
    }
    BOT_PROJECTS {
        string bot_id PK "复合主键与外键"
        string project_id FK "复合主键与外键"
        string access_role "member | readonly"
        string created_at "授权时间"
    }
    CONNECTOR_BOT_ACL {
        string connector_id PK "复合主键与外键"
        string bot_id FK "复合主键与外键"
    }
```

### 4.2 删除 Bot 时的全表资产过户与清理覆盖清单

| 关联表与外键列 | 转交其他 Bot 模式（`reassign_to_bot_id`） | 单 Bot 孤儿归档模式（`allow_orphan_archive`） |
| :--- | :--- | :--- |
| `sessions.bot_id` | 原活跃 `Home` 先置 `archived_at` 降为历史会话，再连同已归档 `Home` 及全部非 `Home` 子会话改绑至接管 Bot（`revision + 1`） | 若存在历史审计（`runs` / `work_items` / `swarm_dispatches` / `bot_messages` / 非空 `sessions`），保留全部历史会话并仅将活跃会话置 `archived_at`；无历史审计时物理删除空会话与 `bots` 行 |
| `runs.bot_id` / `work_items.owner_bot_id` / `inbox_items.bot_id` | 全部执行记录、工作项与收件箱条目同事务过户至接管 Bot | 存在历史审计时完整保留，原 `bots` 行转为 `deleted-<suffix>` 墓碑归档行（`archived_at = now`、`enabled = 0`、`paused = 1`、`orphan_archived = true`）并释放原 `name_key` |
| `worktrees.owner_bot_id` / `projects.default_bot_id` / `connectors.default_bot_id` | 归属权与默认路由目标无缝切换至接管 Bot（`revision + 1`） | 置为 `NULL`（保留代码仓库与磁盘 Worktree 文件），并删除 `bot_projects`、`connector_bot_acl` 与 `connector_routes` 关联行 |
| `workflows.bot_id` & `once_waits.owner_bot_id` | `workflows.bot_id` 过户至接管 Bot（`revision + 1`，不修改 `enabled`）；`once_waits` 不执行过户，随原 `bots` 行删除由外键 `ON DELETE CASCADE` 级联清理 | 物理删除 `workflows`；无历史审计且删除 `bots` 行时 `once_waits` 随外键 `ON DELETE CASCADE` 级联清理，存在历史审计时原 Bot 转为 `paused = 1` 墓碑归档行 |
| `swarm_dispatches.bot_id` & `bot_messages.{from_bot_id, to_bot_id}` | 同事务批量过户至接管 Bot，避免外键 `ON DELETE RESTRICT` 冲突 | 存在历史审计时完整保留记录并由 `deleted-<suffix>` 墓碑行承接外键引用，保证零外键报错 |

### 4.3 核心领域不变量

1. **名称全局唯一与零 `@` 不变量**：`ValidateBotName` 在服务端、CLI 与前端共享完全一致的 `1..64` 字符规则并拒绝含 `@` 的输入；Bot 删除后立即释放 `name_key`，可立即用同名新建。
2. **`Home` 主会话单活不变量**：部分唯一索引 `uq_sessions_bot_home (bot_id) WHERE session_kind = 'home' AND archived_at IS NULL` 保证任意存活 Bot 任意时刻有且仅有 1 条活跃 `Home` 主会话。
3. **`Bot Offer` 与 `SOUL Edit` 单一 SQLite `WriteTx` CAS 终态不变量**：`Bot Offer` 以 `inbox_items`（`id = offer_id`、`kind = "bot_offer"`）作为唯一真源，创建、接受（含编辑后创建）、拒绝与取消全部在 `WriteTx` 内通过状态与 `revision` CAS 竞争抢占；一旦进入任意终态（`approved` / `rejected` / `cancelled` / `expired` / `superseded`），任何重复提交或编辑创建均直接返回 `HTTP 409 CONFLICT` 且零副作用。`SOUL Edit` 同样在 `soulMu` + Bot 文件锁保护下单次 `WriteTx` 先校验 `pending`、`expected_revision` 与 `bots.soul_revision`，再落盘 `SOUL.md` 并提交事务（事务失败时逐字节回滚原文件内容），彻底消除先写磁盘后开事务的竞态窗口。
4. **按 `botId` 串行写入与连接器双路径防竞态不变量**：`useLiveBotConfig` 为每个 `botId` 维护物理隔离的 Revision 通道、`SOUL.md` ETag 通道与 `MEMORY.md` 索引通道，仅在命中 `REVISION_CONFLICT` 时安全重试（绝不重试 `BOT_NAME_CONFLICT`）；GitHub 策略从 `mode = "all"` 切换至 `mode = "allowlist"` 时通过游标分页拉全全部活跃 Bot，防止单页截断导致第 101 个以后 Bot 被静默撤销授权。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口

- **Bot 生命周期与状态控制**：
  - `GET /v1/bots` / `POST /v1/bots` / `GET /v1/bots/:bot_id` / `PATCH /v1/bots/:bot_id`（更新 `name`、`role`、`avatar_ref`、引擎/模型/回退模型、权限、`computer_target`、`who_can_ask`、`allowed_skills` 与文件夹，校验 `expected_revision`）。
  - `POST /v1/bots/:bot_id/pause` / `POST /v1/bots/:bot_id/resume`：切换单一 `paused` 状态。
  - `POST /v1/bots/:bot_id/home-session/reset`：携带可选 `Idempotency-Key` 头与 `{ force_stop?: boolean, expected_revision?: number }`，轮换全新 `Home` 主会话。
  - `DELETE /v1/bots/:bot_id`：查询参数 `mode=hard`、`reassign_to_bot_id=<bot_id>` 或 `allow_orphan_archive=true`、`expected_revision=<rev>`。
- **工作目录、连接器、`SOUL.md`、双层记忆与原子批准 `Bot Offer`**：
  - `GET /v1/bots/:bot_id/projects` / `PUT /v1/bots/:bot_id/projects/:project_id` / `DELETE /v1/bots/:bot_id/projects/:project_id`：多工作目录读写/只读授权管理。
  - GitHub 策略与飞书 ACL：`GET/PUT /v1/connectors/github/policy`、`GET/POST /v1/connectors/:cid/bot-acl`、`PUT/DELETE /v1/connectors/:cid/bot-acl/:bot_id`。
  - `GET /v1/bots/:bot_id/soul` / `PUT /v1/bots/:bot_id/soul`：基于强 `expected_etag` 读写 `$ELLO_HOME/bots/<bot_id>/SOUL.md`。
  - `GET/PUT /v1/bots/:bot_id/memory-index`、`GET /v1/bots/:bot_id/memory`、`GET/PUT/DELETE /v1/bots/:bot_id/memory/:topic`、`POST /v1/bots/:bot_id/memory/tidy`、`GET /v1/projects/:project_id/memory`：双层记忆与项目记忆读写。
  - `POST /v1/sessions/:sid/bot-offers/:offer_id`：请求 `{ action: "accept" | "approve" | "reject" | "dismiss", expected_revision?, expected_args_hash?, override_proposal? }`，服务端在同一 `WriteTx` 内以 `inbox_items` CAS 原子完成建 Bot、授连接器、落盘终态、发 Global SSE 与发起方空闲唤醒；已取消或已终态直接返回 `409 CONFLICT`。

### 5.2 Internal Agent Bridge 接口

- **`POST /internal/v1/bots/offer`** / **`GET /internal/v1/bots/offers`** / **`GET /internal/v1/bots/offers/:offer_id`** / **`POST /internal/v1/bots/offers/:offer_id/cancel`**：在 `inbox_items` 创建建 Bot 提案卡、分页列出当前会话提案、按 ID 查询状态与创建结果，或原子取消 `pending` 提案并推送 Global SSE。
- **`GET /internal/v1/bots/soul`** / **`POST /internal/v1/bots/soul/propose`** / **`POST /internal/v1/bots/soul/proposals/:inbox_item_id/cancel`**：读取当前 Bot 的 `SOUL.md` 正文与版本号、携带可选 `expected_revision` 提交 Unified Diff 人设变更提案卡（`kind="soul_edit"`），或撤回取消 `pending` 人设提案。
- **`GET /internal/v1/bots`**：供运行中 Agent 查询团队内可用协作 Bot 清单及职责摘要。

### 5.3 `ello` CLI 契约

```bash
# 1. Agent 在运行中发起/管理建 Bot 提案与 SOUL.md 变更提案（缺少 --offer 返 OFFER_REQUIRED, exit 2）
ello bot create --offer \
  --name '安全巡检专员' \
  --role '每日扫描依赖漏洞与权限边界漂移' \
  --engine native \
  --effort high \
  --perm accept_edits \
  --project ello-core \
  --connector conn_feishu_main \
  --soul '你是团队的专职安全巡检工程师...'

ello bot offer list [--status pending|created|accepted|rejected|dismissed|cancelled|expired|superseded|all] [--limit 50] [--json|--text]
ello bot offer status <offer_id> [--json|--text]
ello bot offer cancel <offer_id> [--reason '已更新职责方案'] [--json|--text]

ello bot soul show [--json|--text]
ello bot soul propose-edit --content-file ./soul-next.md --reason '补充发布前校验步骤' [--expected-revision <etag_or_sha256>] [--wait] [--timeout 300] [--json|--text]
ello bot soul cancel <inbox_item_id> [--reason '改为新方案'] [--json|--text]

# 2. 人类用户在宿主机终端管理 Bot（ello bot delete 仅宿主机公开令牌可用；Agent 运行令牌调用必返 HOST_TOKEN_REQUIRED / 403）
ello bot list [--folder-id <id>] [--limit 50] [--json|--text]
ello bot delete <bot_id_or_name> --yes [--mode archive|hard] [--reassign-to <target_bot>] [--allow-orphan-archive] [--json|--text]
```

---

## 6. 关键设计取舍

1. **Bot 配置、人设与双层记忆整体进驻 `/b/:botId` 满画布工作区**：在窄侧边栏里编辑几百行 `SOUL.md`、浏览 38+ 模型列表或对比多篇主题记忆笔记体验局促；为单 Bot 提供独立满画布 `BotConfigView`（宽屏左导航 + 右独占画布，`SOUL.md` 与 `记忆库` 突破表单窄栏），让高频阅读与编辑彻底舒展。
2. **`BotConfigPermissionsSection` 坚持 3 档结构化权限卡 + 零布尔工具开关，连接器严格仅展示 GitHub 与飞书**：向用户堆砌零散的工具布尔开关和尚未打通的第三方连接器占位，只会制造配置错觉与安全盲区；用「每次询问 / 自动编辑 / 完全放行」三档核心策略配合工作目录读写角色与真实已打通的 GitHub Policy / 飞书 ACL，界面上的每一个开关都对应真实的后端强制执行。
3. **`Bot Offer` 由服务端单接口原子落盘 + 空闲自动唤醒**：前端分步调建 Bot、授连接器与改卡片状态容易在中途断网时留下半成品；下沉至服务端单事务幂等执行并在提案卡上显式摊开 `connector_ids`，既守住授权透明度，又让发起提议的 Bot 在人类点击创建后无缝继续执行。
