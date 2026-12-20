# Bot 生命周期、原子提案卡与右侧检查器规范

## 1. 业务背景与概念边界

在多专职 Agent 协作工作台中，每个 Bot 拥有独立的角色指令（`SOUL.md`）、长期记忆目录、默认引擎模型、项目工作区授权与外部连接器权限。系统既要让人类用户一屏零滚动拉起或调整专职 Bot，又要支持主控 Agent 在对话中提议招募新成员，并确保暂停、重置主会话与删除退场时不产生僵尸状态或外键崩溃。

在身份模型与安全边界上，本规范确立三项硬约束：
- **全栈统一单名制（零 `@` 前缀）**：每个 Bot 仅有一个可读名称 `bots.name`（支持中文与空格，全库忽略大小写唯一），取消 `display_name + @handle` 双套命名，界面任何位置均不拼接 `@` 前缀。
- **极简二态生命周期（合并 `paused`，取消 `archive`）**：移除 `bots.enabled` 双轨字段与无恢复入口的半成品归档态（`archived_at`），Bot 生命周期简化为 **`活跃 (active) ↔ 已暂停 (paused) → 删除 (deleted)`**。
- **人类确认建 Bot 与人设变更铁律**：无论 Agent 处于何种权限档位，均禁止静默直接创建常驻 Bot 或直接改写磁盘 `SOUL.md`；招募新成员必须通过 `ello bot create --offer` 渲染内联提案卡（明示待授予连接器），调整自身人设必须通过 `ello bot soul propose-edit` 渲染 Unified Diff 审批卡（`SoulEditProposalCard`，详见 [11 两层记忆与人设审批](./11-layered-memory-and-tidying.md)），均由人类点击批准后由控制面原子落盘。

**功能范围**：
- **本次覆盖**：统一单名制、人工一屏新建弹窗（`NewBotDialog`）、单一 `paused` 暂停语义、重置主会话（真实杀进程与 `needs_you` 工作项回退）、带全表资产转交或单 Bot 孤儿清理的彻底删除（`ello bot delete` 仅限宿主机令牌可用）、服务端单事务原子 `Bot Offer`（明示连接器 + `list`/`cancel` 管理 + 空闲自动唤醒且零邮箱噪声）、`SOUL.md` Diff 审批流入口、以及右侧固定四切页检查器（`主页 | 会话 | 记忆 | 设置`）。
- **明确不做**：Agent 免确认自动建常驻 Bot、跨远端主脑分布式 Offer 事务、右侧栏混放代码编辑器或终端面板。

---

## 2. 界面布局与交互主链路

### 2.1 人工一屏新建（`NewBotDialog`）、暂停横幅与安全删除流

![人工一屏新建 Bot 弹窗：预设模板、单名与职责输入、初始 SOUL.md 与三行零滚动属性网格](./assets/p04-new-bot-dialog.png)

1. **一屏新建流程（`NewBotDialog`，上图）**：
   - 从左栏 `+ → 新建 Bot`、首页就绪卡、`⌘K` 面板或提案卡「编辑…」唤起；顶部可选快速模板（空白 / 代码开发 / 每日简报 / 深度调研 / 质量巡检，自动生成不冲突默认名）与可选所属单层文件夹。
   - **身份与指令区**：选择预设矢量图标/配色或上传头像图片（经服务端静态资源落盘返回轻量 URI，严禁将数兆 Base64 塞入数据库字段）、填写唯一名称（`1..64` 字符，前后端统一上限）与一句话职责 `role`、编写初始 `SOUL.md`（若文本已含一级标题则原样写入，不重复拼接双行 `# Name`）。
   - **三行紧凑属性表**：第 1 行选执行引擎、默认模型与支持的快速模式；第 2 行选思考强度（`low | medium | high | xhigh | max`）与默认权限档位；第 3 行多选关联项目、开启内置工具集（`web / browser / terminal / computer_use` 四项对齐）与外部连接器。按下 `⌘↵` 创建后立即初始化专属目录与 `Home` 主会话并跳入该 Bot 空间。
2. **单一暂停态（`paused`）与重置主会话**：
   - 在左栏右键、右栏顶栏 `⋯` 或右栏设置页切换「暂停 Bot」：统一更新 `bots.paused`，立即挂起该 Bot 名下所有定时/事件工作流与工作项/邮箱自动唤醒，主对话顶部挂载单行暂停横幅（附一键「恢复」按钮），同时保留人类手动发消息对话能力。
   - 点击「开启全新主会话」：空闲态直接将旧 `Home` 归档并创建已初始化日志的新 `Home` 会话；若存在运行中回合或未决提问/审批，弹出二次确认框（零 `@` 前缀，默认聚焦「取消」），确认强停后真实终止运行子进程组、清空排队队列、归档附属 `btw` 线程，并将关联的 `needs_you` 工作项作废提问后退回 `in_progress`。
3. **删除确认弹窗（`DeleteBotDialog`）**：
   - 存在活跃运行（`running / waiting_for_user / waiting_for_peer`）时禁止直接删除并提示先停止任务。
   - **存在其他活跃 Bot 时**：展示该 Bot 实际拥有的 Worktree 数（严格按 `worktrees.owner_bot_id === bot.id` 统计），要求选择一个接管活跃 Bot，在单事务内把会话、工作项、Worktree、工作流、Swarm 派发与邮箱记录完整过户后删除该 Bot，同步销毁前端工作区标签、终端与原生浏览器视口并释放原名。
   - **仅剩最后一个 Bot 时**：开放「单 Bot 安全清理（`allow_orphan_archive`）」确认项，清理关联引用后删除或转为释放原名的孤儿墓碑，不出现按钮置灰死锁；磁盘 `$ELLO_HOME/bots/<bot_id>/` 目录默认保留备查。

### 2.2 对话流原子建 Bot 提案卡与右侧四切页检查器

![对话流内联 Bot 创建提案卡与右侧固定四切页检查器（主页 | 会话 | 记忆 | 设置）](./assets/p04-bot-offer-and-inspector.png)

1. **内联建 Bot 提案卡（`BotCreateOfferCard`，上图主区）**：
   - Agent 调用 `ello bot create --offer` 后，在当前对话流原位插入 `pending` 态提案卡：完整摊开头像、提议名称、职责、引擎/模型、思考强度、权限档位、绑定项目、四项工具开关、**显式列出的待授权外部连接器芯片（`connector_ids`，绝不隐藏静默授权）**及可展开预览的 `SOUL.md`。
   - **三种人类拍板动作**：
     - **一键「创建」**（无重名时）：调用服务端原子接口一次完成建 Bot + 绑项目 + 授连接器 + 写 `created` 终态，卡片原地收拢为单行回执并附「打开会话 ↗」（后续若该 Bot 被删则自然回退为中性「已删除」文字）；若发起会话此时已空闲，服务端自动唤醒发起方 Agent 继续后续编排。
     - **「编辑…」或重名冲突时的「重命名并创建…」**：携带提案全套预设打开 `NewBotDialog`（底部注明提议来源 Bot），重名时自动选中名称输入框，提交后原提案卡同步流转为 `created` 且不强行切走当前对话。
     - **「暂不创建」**：流转为 `dismissed` 并通知发起方，支持点击「撤销」恢复回 `pending`。
2. **右侧固定四切页检查器（`WorkspacePanel`，上图右栏）**：
   - 顶栏与 `36px` 应用顶栏水平贯通，固定提供 4 枚切页（`0ms` 瞬切，无灰色冗余说明小字）：
     1. **`主页`**：展示头像（含 `Needs you` 暖琥珀点或 `running` 蓝点）、纯名、实时状态副标题、以及按状态分组的工作项清单与关联自动化。
     2. **`会话`**：提供搜索框、`+ 新建`、置顶 `Home` 主会话以及按 `parent_session_id / forked_from_session_id` 组织的 0–4 级封顶缩进子会话树（单击在主区打开，`⌘Click` 在右分屏并排打开）。
     3. **`记忆`**：顶部展示待确认的 `memory_candidate` 建议条；下方分 `SOUL.md`（支持阅读/编辑、`⌘S` 强 ETag 乐观锁保存、一键打开 `PromptContextTab` 完整提示词透视）与 `MEMORY.md`（展示只读自动索引正文、查看/新建/编辑单篇 `memory/<topic>.md`、手动触发会话扫描整理与一键快照撤回）。
     4. **`设置`**：面包屑支持 `Esc` / `⌘[` 逐级退回；每次开关或选项变更以最新 `revision` 串行即时保存（防连续快切触发 `409`）；支持修改头像、名称、**职责 `role`**、引擎/模型、默认权限、**多项目多选钻取页（不会因单选下拉误删其余已绑项目）**、四项工具开关（含 `computer_use`）与连接器授权；未接入后台调度的每晚自动整理与定时巡检开关不在现网界面露出。

---

## 3. 状态流转与端到端调用时序

### 3.1 Bot 生命周期与 `Bot Offer` 提案双状态机

```mermaid
stateDiagram-v2
    state "Bot 实体生命周期 (无 archive 半死态)" as BotLifecycle {
        [*] --> active: 人工 NewBotDialog 创建 / 批准 Bot Offer 原子创建
        active --> paused: POST /v1/bots/{id}/pause (停工作流与自动唤醒，挂横幅，可手聊)
        paused --> active: POST /v1/bots/{id}/resume
        active --> deleted: DELETE /v1/bots/{id} (无活跃 Run，完成全表资产过户或单 Bot 孤儿清理)
        paused --> deleted: DELETE /v1/bots/{id} (释放唯一 name_key 并清理工作区视口)
    }

    state "BotCreateOffer 提案状态机" as OfferLifecycle {
        [*] --> offer_pending: Agent 调用 POST /internal/v1/bots/offer (校验项目与连接器存在)
        offer_pending --> offer_created: 人类点击创建或改名创建 (服务端单事务建 Bot + 授连接器, 终态不可回退)
        offer_pending --> offer_dismissed: 人类点击暂不创建
        offer_dismissed --> offer_pending: 人类点击撤销拒绝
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
    Bridge->>Server: 校验名称合法性、解析并验证全部 project_ids 与 connector_ids 真实存在
    Server->>DB: 向当前会话 .v4.jsonl 追加 bot.create_offer 记录 (state=pending)
    DB-->>UI: Session/Global SSE 实时渲染内联 BotCreateOfferCard (显式展示待授权连接器)
    Bridge-->>Agent: 返回 offer_id 与 status="pending"

    UI->>Server: POST /v1/sessions/:sid/bot-offers/:offer_id (action="approve", override_proposal?)
    Server->>DB: 单次幂等 WriteTx：锁校验 offer=pending -> 插入 bots & home session -> 插入 bot_projects & connector_bot_acl -> 追加 bot.create_offer.resolved(created)（不向 bot_messages 自发冗余 status 邮件）
    DB-->>UI: SSE 推送新 Bot 上线 & 提案卡原地收拢为单行已创建回执

    alt 发起会话当前无活跃 Run (空闲态)
        Server->>Agent: 自动触发会话级 [System Receipt] 唤醒新一轮 Run，注入已创建 Bot ID 与名称继续推进
    else 发起会话仍在运行中
        Server->>DB: 保留 bot.create_offer.resolved 决议记录，供发起方经 ello bot offer status/list 读取
    end
```

---

## 4. 核心领域模型与字段关系

### 4.1 Bot、项目授权、连接器 ACL 与资产过户关联模型

```mermaid
erDiagram
    BOT_FOLDERS ||--o{ BOTS : "可选单层归组"
    BOTS ||--o{ BOT_PROJECTS : "M:N 多项目工作区绑定"
    PROJECTS ||--o{ BOT_PROJECTS : "M:N 授权访问角色"
    BOTS ||--o{ CONNECTOR_BOT_ACL : "M:N 外部渠道收发授权"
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
        bool paused "唯一暂停开关 (取代旧 enabled)"
        bool muted "静音常规提醒开关"
        string default_harness_id "native | claude | codex | agy"
        string default_model "默认模型 ID"
        string default_effort "low | medium | high | xhigh | max"
        string default_permission_mode "inherit | ask | accept_edits | smart_auto | full_access"
        json tools_config_json "web, browser, terminal, computer_use"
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

| 关联表与外键列 | 转交其他 Bot 模式（`reassign_to_bot_id`） | 单 Bot 孤儿清理模式（`allow_orphan_archive`） |
| :--- | :--- | :--- |
| `sessions.bot_id` | 原活跃 `Home` 先置 `archived_at` 降为普通历史会话，再连同全部子会话改绑至接管 Bot | 级联删除该 Bot 名下会话索引与归档记录 |
| `work_items.owner_bot_id` & `inbox_items.bot_id` | 全部未结与历史工作项、收件箱记录原子过户给接管 Bot | 清理该 Bot 名下工作项与收件箱记录 |
| `worktrees.owner_bot_id` / `projects.default_bot_id` / `connectors.default_bot_id` | 归属权与默认路由目标无缝切换至接管 Bot | 置为 `NULL`（保留代码仓库与磁盘 Worktree 文件） |
| `workflows.bot_id` & `once_waits.owner_bot_id` | 迁移至接管 Bot 并自动置为停用态（待人类确认后再开） | 级联清理定时工作流与一次性等待器 |
| `swarm_dispatches.bot_id` & `bot_messages.{from_bot_id, to_bot_id}` | **同事务批量过户至接管 Bot**（消除 `ON DELETE RESTRICT` 外键 500 报错） | 同事务解除外键引用或归档清理，确保零外键约束报错 |

### 4.3 核心领域不变量

1. **名称全局唯一与零 `@` 不变量**：`ValidateBotName` 在服务端、CLI 与前端共享完全一致的 `1..64` 字符规则并拒绝含 `@` 的输入；Bot 一旦删除立即释放 `name_key`，立即可用同名重新创建。
2. **`Home` 主会话单活不变量**：通过部分唯一索引 `uq_sessions_bot_home (bot_id) WHERE session_kind = 'home' AND archived_at IS NULL` 保证任意存活 Bot 在任意时刻有且仅有 1 条活跃 `Home` 主会话。
3. **`Bot Offer` 终态单向与幂等不变量**：`ResolveBotOffer` 以 `(session_id, offer_id)` 为幂等键锁定提案状态；一旦进入 `created` 终态即永久锁定，任何并发双击或重放请求直接返回已创建的 `bot_id` 而绝不创建第二个重复 Bot，也不允许将 `created` 改回 `pending` 或 `dismissed`。
4. **强停重置主会话零残余进程不变量**：`ResetHomeSession(force_stop = true)` 必须先通过 `RunScheduler` 向活跃运行发送取消信号并回收外部进程组，确认进程退出后才轮换新 `Home` 会话并将关联 `needs_you` 工作项回退至 `in_progress`，严禁旧子进程继续向已归档主会话追加输出。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口

- **Bot 生命周期与状态控制**：
  - `GET /v1/bots` / `POST /v1/bots` / `GET /v1/bots/:bot_id` / `PATCH /v1/bots/:bot_id`（支持更新 `name`、`role`、`avatar_ref`、引擎模型、权限、工具集与文件夹，校验 `expected_revision`）。
  - `POST /v1/bots/:bot_id/pause` / `POST /v1/bots/:bot_id/resume`：切换单一 `paused` 状态。
  - `POST /v1/bots/:bot_id/home-session/reset`：携带可选 `Idempotency-Key` 头与 `{ force_stop?: boolean, expected_revision?: number }`，轮换全新 `Home` 主会话并返回 `{ session: SessionResponse, archived_session_id: string }`。
  - `DELETE /v1/bots/:bot_id`：查询参数 `mode=hard`、`reassign_to_bot_id=<bot_id>` 或 `allow_orphan_archive=true`、`expected_revision=<rev>`。
- **多项目绑定、`SOUL.md` 与原子批准 `Bot Offer`**：
  - `GET /v1/bots/:bot_id/projects` / `PUT /v1/bots/:bot_id/projects/:project_id` / `DELETE /v1/bots/:bot_id/projects/:project_id`：多项目多选增删授权。
  - `GET /v1/bots/:bot_id/soul` / `PUT /v1/bots/:bot_id/soul`：基于 `expected_etag` 读写 `$ELLO_HOME/bots/<bot_id>/SOUL.md`。
  - `POST /v1/sessions/:sid/bot-offers/:offer_id`：请求 `{ action: "approve" | "dismiss" | "reopen", override_proposal?: CreateBotRequest }`，服务端单事务完成原子创建、连接器授权、提案落盘与发起方空闲唤醒。

### 5.2 Internal Agent Bridge 接口

- **`POST /internal/v1/bots/offer`** / **`GET /internal/v1/bots/offers`** / **`GET /internal/v1/bots/offers/:offer_id`** / **`POST /internal/v1/bots/offers/:offer_id/cancel`**：发起提案卡、分页列出当前会话提案、按提案索引精确查询状态与已创建 Bot 元数据，或取消仍处于 `pending` 的提案。
- **`GET /internal/v1/bots/soul`** / **`POST /internal/v1/bots/soul/propose`**：读取当前 Bot 的 `SOUL.md` 正文与 SHA-256 摘要，或提交 Unified Diff 人设变更提案卡（`kind="soul_edit"`）等待人类批准后原子落盘。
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
  --tool web --tool browser --tool terminal \
  --connector conn_feishu_main \
  --soul '你是团队的专职安全巡检工程师...'

ello bot offer list [--status pending|created|dismissed|cancelled|all] [--limit 50] [--json|--text]
ello bot offer status <offer_id> [--json|--text]
ello bot offer cancel <offer_id> [--reason '已更新职责方案'] [--json|--text]

ello bot soul show [--json|--text]
ello bot soul propose-edit --content-file ./soul-next.md --reason '补充发布前校验步骤' [--wait] [--timeout 300] [--json|--text]

# 2. 人类用户在宿主机终端管理 Bot（ello bot delete 仅宿主机公开令牌可用；Agent 运行令牌调用必返 HOST_TOKEN_REQUIRED / 403）
ello bot list [--folder-id <id>] [--limit 50] [--json|--text]
ello bot delete <bot_id_or_name> --yes [--mode archive|hard] [--reassign-to <target_bot>] [--allow-orphan-archive] [--json|--text]
```

---

## 6. 关键设计取舍

1. **合并 `enabled` 与 `paused` 并彻底取消 `archive` 归档态**：保留三套「停用 / 暂停 / 归档」状态会让侧栏、设置页与调度器各自判断不同布尔列，极易产生「归档后无处恢复且占死唯一名称」的死胡同；用单一 `paused` 承接一切「暂时停掉自动化、保留随时恢复与手聊」的需求，不再需要的 Bot 直接走带资产过户的干净删除，模型最简且无歧义。
2. **`Bot Offer` 由前端 3 步串行请求改为服务端单接口原子落盘 + 空闲唤醒**：前端串行调「建 Bot → 授连接器 → 改卡片状态」一旦中途断网就会留下已建好 Bot 但卡片仍显 `pending` 的半成品；收归服务端单事务幂等执行并在卡片上明示 `connector_ids`，既堵住静默权限放大漏洞，又让发起提议的主控 Bot 在用户点完「创建」后立即自动往下推进。
3. **右侧栏锁定轻量四切页检查器，常规配置即时保存、仅 `SOUL.md` 保留显式保存态**：把终端、代码与浏览器全部留给宽敞的主区多标签分屏，右栏只做高频状态检视与属性微调；开关与下拉通过版本号队列改完即生效，长文稿 `SOUL.md` 保留编辑/保存双态防误触改乱系统指令。
