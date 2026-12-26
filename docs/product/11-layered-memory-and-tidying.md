# 两层记忆体系、人设乐观锁与记忆整理规范

## 1. 业务背景与概念边界

长程协作中，Bot 需要跨会话保留架构约定、排障经验与用户纠偏习惯，同时必须保证记忆内容对人类完全透明、可版本化审阅、可防并发误覆盖且随时可一键撤回。Ello 采用基于纯 Markdown 文件加 YAML Frontmatter 的**两层持久化记忆体系（`Bot 记忆` + `项目共享记忆`）**，配合宿主级全局规则（`RULES.md`）与每个 Bot 独立的人设文件（`SOUL.md`），在磁盘可读性与控制面并发安全之间取得平衡。

在作用域与读写权限上，四类上下文文件边界严格固定：
- **全局工程规则（`$ELLO_HOME/RULES.md`）**：跨所有 Bot 通用的用户偏好与红线规范，随每次会话完整拼入系统提示词。
- **Bot 人设（`$ELLO_HOME/bots/<bot_id>/SOUL.md`）**：定义单个 Bot 的职责边界与行为准则，受 16 位 SHA-256 强 `ETag` 乐观锁与 `256 KiB` 大小上限保护；Bot 严禁绕过控制面直接写磁盘 `SOUL.md`，必须通过 `ello bot soul propose-edit` 发起 `kind="soul_edit"` Unified Diff 审批卡，经人类批准后由控制面原子落盘。
- **两层主题记忆（`Bot 记忆` + `项目共享记忆`）**：分别存放在 `$ELLO_HOME/bots/<bot_id>/memory/<topic>.md` 与 `$ELLO_HOME/projects/<project_id>/memory/<topic>.md`；每层根目录下的 **`MEMORY.md` 为系统按各 Topic Frontmatter 自动重建的只读索引文件**（随系统提示词注入目录摘要，正文由 Bot 按需检索读取，避免人工直写索引导致重建时被覆盖）。

**功能范围**：
- **当前覆盖**：`Bot 记忆` 与 `项目共享记忆` 目录沙箱与提示词分层组装、只读自动索引 `MEMORY.md`、单 Bot 概览页 `配置`（`/b/:botId?tab=about`）内嵌 `BotConfigView`（`BotConfigSoulSection` 全幅长文档工作区 + `BotConfigMemorySection` 双层记忆大画布，支持 `MEMORY.md 索引` 遗忘/6 秒撤销/一键整理、`主题笔记` 双栏预览编辑与 `maintenance: auto | manual` 保护锁、`项目记忆` 共享浏览）、CLI `list` / `search` / `read` / `write`（含 `--content-file` / `--stdin`） / `delete`、`SOUL.md` 与 `RULES.md` 强 ETag 乐观锁、`SOUL.md` Diff 审批提案卡（`SoulEditProposalCard` + `kind="soul_edit"`）、会话分屏 `PromptContextTab` 实时透视、手动触发会话扫描整理回执（`MemoryTidyReceipt`）、快照一键撤回（`undo`）以及候选记忆（`memory_candidate`）确认晋升。
- **明确边界**：仅支持 `bot` 与 `project` 两层记忆作用域（全局指令统一写入 `RULES.md`），不开放直接手改覆盖只读 `MEMORY.md` 索引的编辑入口，不提供黑盒向量数据库 RAG。

---

## 2. 界面布局与交互主链路

### 2.1 `BotConfigView` 人设与双层记忆库大画布

![BotConfigView 双层记忆库大画布：左侧无框分组子导航定位至人设与记忆，呈现 MEMORY.md 索引、主题笔记双栏编辑器与手动保护锁](./assets/p11-inspector-soul-and-memory-topics.png)

1. **一体化圆角纸面与 `192px` 分组子导航（`BotConfigView` / `LiveBotConfigView`）**：
   - 在单 Bot 概览页 `/b/:botId` 切换至 **`配置`（`?tab=about`）** 切页，进入一体化 `--paper` 大画布；左侧 `192px` 无框子导航（`< 840px` 自动退让为顶部紧凑横向分区条）分为 **`配置`**（通用与身份 / 引擎与模型 / 权限与工作区 / 连接器与技能）与 **`人设与记忆`**（`SOUL.md` 实时行数 / `记忆库` 事实与笔记统计）两组。
2. **`SOUL.md` 全幅长文档工作区（`BotConfigSoulSection`）**：
   - 顶栏 `44px` 极简工具条提供文档行数、保存状态点、**`预览 | 源码`** 切换与 **`保存 ⌘S`**（携带 16 位强 ETag 校验）。
   - 预览态采用 `70ch` 舒展排版并配右侧无框「本页目录」（宽屏自动展开、点击平滑滚动定位）；源码态配备与编辑区同步滚动的行号槽。
3. **`记忆库` 双层记忆大画布（`BotConfigMemorySection`）**：
   - 顶栏 `44px` 工具栏集成三视图切换标签、实时搜索框与上下文动作钮：
     - **`MEMORY.md 索引`**：以日期、单行事实与来源标注呈现只读事实索引清单；支持行尾一键「遗忘」并在底部弹出 `6 秒` 可撤销条，顶栏提供 **「整理索引」** 手动触发会话扫描整理。
     - **`主题笔记`（`memory/*.md`）**：左侧 `244px` 文件清单展示 `slug`、分类标签（`user` / `feedback` / `project` / `reference`）、行数、更新时间与手动保护锁；右侧为全幅 Markdown `预览 | 编辑` 工作区，支持顶栏「+ 新建笔记」、切换 **`手动保护（manual）` / `自动维护（auto）`**（开启手动保护后，记忆整理扫描无条件跳过该文件，绝不自动改写或删除）、`⌘S` 携带 12 位 `expected_revision` 保存以及删除。
     - **`项目记忆`**：按当前 Bot 已授权项目浏览共享的主题记忆文档。
4. **手动整理回执与快照一键撤回（`MemoryTidyReceipt`）**：
   - 点击「整理索引」后，服务端先对当前记忆目录落盘快照，再扫描该 Bot 近期未归档会话提炼变更，完成后在主会话流插入可展开的 `MemoryTidyReceipt` 回执卡（列出本次新增、更新、删除的 Topic 摘要，以及因 `maintenance_manual` 受保护跳过的条目）。
   - 若对整理结果不满意，点击回执卡右侧 **「撤回本次整理」** 即可从整理前快照一键恢复主题文件与 `MEMORY.md` 索引；低置信度候选记忆（`memory_candidate`）在确认晋升前暂存至 `inferred/`，批准后原子写入正式 `<topic>.md` 并重建索引。

### 2.2 `SOUL.md` Diff 审批卡与「提示词与上下文（`PromptContextTab`）」同屏实时透视

![单会话分屏实时提示词透视：左分屏为活跃对话，右分屏展开 PromptContextTab 分层 Token 占用、只读 MEMORY.md 标识与就地编辑入口](./assets/p11-prompt-context-layers-preview.png)

1. **`SOUL.md` Diff 审批卡（`SoulEditProposalCard`）**：
   - 运行中的 Bot 需要修订自身人设时，先用 `ello bot soul show` 读取当前正文与 SHA-256 摘要，再通过 `ello bot soul propose-edit` 提交新全文与修改理由；控制面计算标准 Unified Diff 与 `+added / -removed` 行数，写入 `inbox_items (kind = 'soul_edit')` 并在当前会话插入 `system.notice (code = 'bot.soul_proposal')`。
   - 对话流原位渲染 `SoulEditProposalCard`：顶部展示 Bot 纯名、修改理由与增删行统计；Diff 预览区自带行号（超过 `10` 行默认折叠，支持一键展开查看完整 Diff）；底部提供 **「批准并更新 SOUL.md」** 与 **「拒绝」**，点击后调用 `POST /v1/inbox/:inbox_id/resolve`（`{ kind: "soul_edit", decision: "allow" | "deny" }`）。
   - 批准时控制面校验 `base_sha256` 一致后原子落盘 `SOUL.md` 并更新 `bots.soul_revision`（若期间已被其他编辑改写则返回 `409` 并在卡片原位弹出刷新提示条）；审批完成后卡片以平滑过渡坍缩为 **`34px`** 单行记录（如 `已批准更新 <Bot> 的 SOUL.md (+N -M)` 或 `已拒绝更新 <Bot> 的 SOUL.md`），点击仍可随时展开回看历史只读 Diff。
2. **会话内分屏 `PromptContextTab` 实时透视**：
   - 在 `/s/:sessionId` 输入框底部点击上下文进度胶囊（`ContextPopover` →「查看完整上下文」），直接在当前会话的 `SplitWorkbenchCanvas` 分屏打开或复用唯一的 `PromptContextTab` 标签。
   - 顶部展示当前会话上下文总占用（单色四档灰阶比例条区分 `提示词`、`工具定义`、`对话历史` 与 `剩余窗口`）及一键 `/compact` 手动压缩按钮。
   - 下方按真实注入顺序列出宿主环境、官方技能、全局规则（`RULES.md`）、`SOUL.md`、只读记忆索引（`MEMORY.md`，含 Bot 级与已绑定项目级索引）及行为规范各层精确 Token 数；其中 `RULES.md` 与 `SOUL.md` 支持就地回拉权威 ETag 编辑保存（`⌘S`），而 **`MEMORY.md` 明确标为 `只读索引`**，点击「前往右栏编辑记忆 ↗」直接跳转至 `/b/:botId?tab=about` 的 `BotConfigView` 记忆库编辑主题源文件。

---

## 3. 状态流转与端到端调用时序

### 3.1 记忆整理运行（`MemoryTidyRun`）与候选记忆晋升状态机

```mermaid
stateDiagram-v2
    state "手动记忆整理 (memory_tidy_runs)" as TidySM {
        [*] --> running: 手动触发记忆整理 (先写入 snapshots/{ts}/ 目录快照)
        running --> completed: 扫描近期会话 -> 更新 auto 主题 & 重建只读 MEMORY.md -> 写入 diff_summary
        running --> failed: 模型调用失败或快照校验异常 (原记忆目录零改动)
        completed --> undone: 调用整理回滚接口 undo (从快照回滚并重算索引)
    }

    state "候选记忆确认 (inbox_items kind=memory_candidate)" as CandSM {
        [*] --> pending: 整理识别低置信度偏好 -> 暂存 inferred/{id}.md + 创建 inbox_item
        pending --> resolved: 点击「确认写入」 (原子落盘 memory/{topic}.md + 重建 MEMORY.md + 删 inferred)
        pending --> rejected: 点击「忽略」 (清理 inferred/{id}.md 草稿)
    }
```

### 3.2 Topic 乐观锁写入、只读索引重建与跨引擎读取时序

```mermaid
sequenceDiagram
    participant Caller as UI (BotConfigMemorySection) / Bot Run (ello memory)
    participant Server as ello-server (memory.Service)
    participant FS as os.Root Sandbox (memory/ & MEMORY.md)
    participant DB as SQLite + Outbox
    participant SSE as Global Delta SSE (/v1/events/stream)

    Caller->>Server: PUT /v1/bots/:bot_id/memory/:topic (或 POST /internal/v1/memory/write, scope="bot"|"project")
    Server->>Server: 校验 topic 正则 ^[a-z0-9][a-z0-9_-]{0,63}$ 且非保留词 / 非 Windows 保留设备名
    Server->>FS: os.OpenRoot 锁定对应 bot 或 project 记忆目录，读取旧文件计算 12-hex revision
    alt expected_revision 不匹配
        Server-->>Caller: 返回 409 CONFLICT (拒绝静默覆盖，返回最新 revision 与正文)
    else 新建或 revision 匹配
        Server->>FS: 原子写临时文件并 rename 替换 {topic}.md (含 YAML Frontmatter)
        Server->>FS: 扫描同目录全部 *.md Frontmatter，全量确定性重建只读 MEMORY.md 索引并重算 16-hex ETag
        Server->>DB: 提交变更事件 (entity="memory")
        DB-->>SSE: 广播 memory 增量事件
        SSE-->>Caller: 实时刷新 BotConfigView 记忆库与同屏 PromptContextTab 的 MEMORY.md 层预览
    end
```

---

## 4. 核心领域模型与字段关系

### 4.1 存储结构（SQLite 控制表 + 沙箱文件系统）

```mermaid
erDiagram
    BOTS ||--o{ MEMORY_TIDY_RUNS : "1:N 整理记录与快照"
    BOTS ||--o{ INBOX_ITEMS : "1:N kind=memory_candidate|soul_edit"
    BOTS ||--o{ BOT_MEMORY_FILES : "1:N bots/{bot_id}/memory/{topic}.md"
    PROJECTS ||--o{ PROJECT_MEMORY_FILES : "1:N projects/{project_id}/memory/{topic}.md"

    MEMORY_TIDY_RUNS {
        string id PK
        string bot_id FK
        string session_id FK
        string status "running | completed | failed | undone"
        string snapshot_dir "快照相对目录 (最多保留 14 份)"
        int sessions_scanned
        int changes_count
        json diff_summary_json "created[], updated[], deleted[], skipped[]"
        int duration_ms
        string created_at
        string undone_at
    }
    BOT_MEMORY_FILES {
        string topic PK "文件名 {topic}.md"
        string type "user | feedback | project | reference"
        string description "单行摘要 (同步至只读 MEMORY.md)"
        string maintenance "auto | manual"
        string revision "12-hex SHA-256 乐观锁"
        string body "Markdown 正文"
    }
    PROJECT_MEMORY_FILES {
        string topic PK "文件名 {topic}.md"
        string project_id FK
        string type "user | feedback | project | reference"
        string description
        string maintenance "auto | manual"
        string revision "12-hex SHA-256 乐观锁"
        string body
    }
```

### 4.2 主题 Frontmatter 字段与文件乐观锁契约

| 文件 / 字段 | 类型与格式 | 约束与工程语义 |
| :--- | :--- | :--- |
| `SOUL.md` / `RULES.md` | Markdown + `16-hex` `ETag` | 最大体积 **`256 KiB`**（超限直接返回 `413` / `422`，禁止静默截断）；更新必传 `expected_etag` |
| `MEMORY.md` | 系统生成只读 Markdown | 首行固定写入只读生成声明注释，按 `topic` 名称字典序输出 `- [<topic>](<topic>.md) — <description>`；任何 Topic 增删改与 `undo` 后自动全量确定性重建 |
| `topic` | `^[a-z0-9][a-z0-9_-]{0,63}$` | 仅允许小写字母、数字、连字符与下划线；硬拒 `memory`、`soul`、`index`、`inferred`、`snapshots` 5 个保留词 |
| `type` | `user \| feedback \| project \| reference` | 分别对应用户背景偏好、纠偏纪律反馈、项目架构上下文与外部资料索引 |
| `maintenance` | `auto \| manual` | `manual` 主题在记忆整理中严格只读跳过，回执统一记 `reason = "maintenance_manual"` |

### 4.3 核心领域不变量

1. **两层作用域严格隔离**：`scope` 仅合法支持 `bot` 与 `project`（跨所有 Bot 生效的通用工程规范统一存放在 `RULES.md`）。读写 `project` 记忆时，调用方 Bot 必须持有目标项目的有效 `bot_projects` 授权（`readonly` 授权仅允许 `read`/`search`，禁止 `write`/`delete`），且 Native 引擎内置 `memory_*` 工具与外部 CLI 统一绑定当前会话真实 `project_id`，绝不把项目记忆静默错写进 Bot 私有目录。
2. **`MEMORY.md` 只读单向派生**：`MEMORY.md` 始终是同级 `memory/*.md` Frontmatter 的纯函数投影，编辑入口统一落在 `BotConfigMemorySection` 单篇主题笔记卡片，从根源消除手写索引被下次 Topic 写入覆盖的数据丢失隐患。
3. **人工维护不可侵犯与可逆快照**：任何触发的 `Tidy` 流程不得修改或删除 `maintenance: manual` 的 Topic 文件；执行任何文件改动前必须先完成完整目录快照落盘（超出 `14` 份淘汰最旧已完结快照），确保 `undo` 能够无损还原。
4. **沙箱防穿越**：所有记忆文件操作均在 `os.OpenRoot` 打开的作用域根目录句柄内执行，拒绝符号链接、目录联接点（NTFS Junction）与一切路径穿越段。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Internal Agent Bridge & Native 工具（供运行期 Bot 调用）

- **`GET /internal/v1/memory`**：按 `scope: "bot" | "project"`、`cursor` 与 `limit (1..200)` 分页列举可用主题记忆清单。
- **`POST /internal/v1/memory/search`**：请求 `{ scope: "bot" | "project", query: string, limit?: int }`（`1..50`），返回匹配 Topic 摘要、相关度片段与 `revision`。
- **`POST /internal/v1/memory/read`**：请求 `{ scope: "bot" | "project", topic: string }`，返回完整 Frontmatter 元数据、正文与 `revision`。
- **`POST /internal/v1/memory/write`**：请求 `{ scope: "bot" | "project", topic: string, content: string, expected_revision?: string }`（省略 `expected_revision` 时自动读取当前修订号；支持 CLI `--content-file` / `--stdin` 免转义写入多行 Markdown），写入或更新 Topic 并自动重建对应 `MEMORY.md`。
- **`POST /internal/v1/memory/delete`**：请求 `{ scope: "bot" | "project", topic: string, expected_revision?: string }`，安全删除指定主题并重建 `MEMORY.md`。
- **`GET /internal/v1/bots/soul`** / **`POST /internal/v1/bots/soul/propose`**：读取当前 Bot 的 `SOUL.md` 正文与 SHA-256 摘要，或提交 `kind="soul_edit"` Unified Diff 审批提案（支持 `--wait` 释槽等待人类批准后原子写入）。
- Native 引擎内置工具 `memory_search`、`memory_read`、`memory_write` 参数与上述两层契约 1:1 对齐，并完整注入当前会话关联的 `project_id`。

### 5.2 Public Control Plane（供桌面端 / Web UI 调用）

- **全局规则与人设**：
  - `GET /v1/settings/global-rules`、`PUT /v1/settings/global-rules`（强 `expected_etag`）
  - `GET /v1/bots/:bot_id/soul`、`PUT /v1/bots/:bot_id/soul`（强 `expected_etag` + `256 KiB` 校验）
  - `GET /v1/sessions/:sid/prompt-preview`、`GET /v1/bots/:bot_id/prompt-preview`（返回包含 `RULES.md`、`SOUL.md`、Bot `MEMORY.md` 与关联 Project `MEMORY.md` 在内的分层结构与精确 Token 数）
- **Bot 记忆与项目共享记忆 CRUD**：
  - `GET /v1/bots/:bot_id/memory`、`GET /v1/bots/:bot_id/memory/:topic`、`PUT /v1/bots/:bot_id/memory/:topic`、`DELETE /v1/bots/:bot_id/memory/:topic?expected_revision=...`
  - `GET /v1/projects/:project_id/memory`、`GET /v1/projects/:project_id/memory/:topic`、`PUT /v1/projects/:project_id/memory/:topic`、`DELETE /v1/projects/:project_id/memory/:topic?expected_revision=...`
  - `GET /v1/bots/:bot_id/memory-index`（查询当前自动生成的 `MEMORY.md` 索引）与 `PUT /v1/bots/:bot_id/memory-index`（用于「遗忘 / 撤销遗忘」事实条目并携带强 `expected_etag`）
- **记忆整理、撤回与候选确认**：
  - `POST /v1/bots/:bot_id/memory/tidy`：真实扫描该 Bot 近期新增会话节点，生成整理变更计划、写入快照并返回包含 `TidyDiffSummary`（每个变更项含 `topic`、`action`、`description` 与 `reason`）的 `MemoryTidyRunView`。
  - `GET /v1/bots/:bot_id/memory/tidy-runs`、`GET /v1/bots/:bot_id/memory/tidy-runs/:run_id`、`POST /v1/bots/:bot_id/memory/tidy-runs/:run_id/undo`（支持 `scope: "full" | "index_only"`）。
  - `POST /v1/inbox/:item_id/resolve`：对 `kind = "memory_candidate"` 执行 `approve`（可附编辑后的正文）时，在同一操作内完成正式 Topic 落盘、`MEMORY.md` 重建、`inferred/` 草稿清理与状态更新；对 `kind = "soul_edit"` 执行 `{ kind: "soul_edit", decision: "allow" | "deny" }` 时，校验 `base_sha256`（冲突返 `409`）并原子写入 `SOUL.md` 与刷新 `bots.soul_revision`。

### 5.3 实时同步事件

- **Global Delta SSE（`GET /v1/events/stream`）**：
  - `SOUL.md`、`RULES.md`、Topic 增删改、整理完结/撤回及候选记忆确认分别发射 `bot`、`settings`、`memory`（通过 `scope.bot_id` / `scope.project_id` 定位作用域）、`memory_tidy`、`inbox` 增量事件，驱动 `BotConfigView` 与会话内 `PromptContextTab` 零刷新同步。

### 5.4 `ello` CLI 契约

记忆全部 5 个子命令与 `bot soul show` 统一走 `/v1/` 控制面（严格仅接受 `bot` | `project` 作用域，默认输出单行紧凑确定性 JSON，脱离 Bot Run 时支持 `--bot` / `--project` 独立调用）：

```bash
# 1. 列举、检索、读取与删除两层主题记忆（仅支持 bot | project，默认 bot；传非法作用域直接返退出码 2）
ello memory list [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--limit 50] [--cursor <cur>] [--fields <cols>]
ello memory search '租约回收' [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--limit 10] [--fields <cols>]
ello memory read lease-reclaim-rules [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--fields <cols>]
ello memory delete obsolete-notes [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--expected-revision 9f3c1a2b4d8e] [--dry-run]

# 2. 写入或更新主题记忆（支持 --content、--content-file 或 --stdin 免转义写入多行 Markdown，自动重建只读 MEMORY.md）
ello memory write cli-contract --scope project [--project <name|id>] --content-file ./cli-contract.md [--expected-revision 9f3c1a2b4d8e] [--dry-run]
cat ./cli-contract.md | ello memory write cli-contract --scope project --stdin

# 3. 读取与提议修改 SOUL.md（bot soul show 支持 --bot <name|id> 脱离 Run 可用；严禁直写磁盘，必须走 Diff 审批卡）
ello bot soul show [--bot <name|id>] [--fields <cols>]
ello bot soul propose-edit --content-file ./proposed-soul.md --reason '补充 PR 校验清单' [--wait] [--timeout 300] [--dry-run]
```

---

## 6. 关键设计取舍

1. **「全局 `RULES.md` + `Bot 记忆` + `项目共享记忆`」三段职责正交**：跨所有 Bot 都生效的个人通用指令（如提交信息格式、汇报语言偏好）天然需要每次必读，放进 `RULES.md` 直接全量注入最稳妥；按角色积累的专长归 `Bot 记忆`、按代码库共享的架构背景归 `项目共享记忆`，层次清晰且易于按项目授权隔离。
2. **`MEMORY.md` 作为轻量目录索引 + `BotConfigView` 全幅双栏大画布**：将编辑长文档 `SOUL.md` 与主题笔记的空间解放为整页 `--paper` 大画布（带目录与行号槽），让 `MEMORY.md` 专职承担每次仅消耗数百 Token 的自动生成目录索引，兼顾长文档可读性与提示词上下文预算。
3. **纯 Markdown 文件透明存储 + 先快照后整理**：相比不可直读的数据库二进制字段，落盘为标准 `.md` 文件让开发者随时能在本地查看与备份；配合 `manual` 保护锁与 `14` 份本地目录快照回滚，确保记忆整理完全可控可撤回。
