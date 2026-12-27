# 两层文件化记忆、`SOUL.md` 人设乐观锁与自动整理

本文档说明 Ello 两层文件化记忆体系（Bot 专属记忆与项目共享记忆）、`SOUL.md` 人设强乐观锁与提案审批、`AGENTS.md` / `CLAUDE.md` 托管引导文件，以及基于快照与候选审批的自动记忆整理（Memory Tidy）和 `/b/:botId?tab=memory` 双栏交互设计。关联提示词组装与审批机制见 [会话、输入框与上下文透视](./05-sessions-composer-and-context.md) 与 [权限与统一审批](./07-permissions-and-unified-approvals.md)。

---

## 1. 设计背景与边界

长周期工作的 Agent 离不开跨会话记忆与稳定人设，但行业常见的向量数据库黑盒检索或单文件无限追加方案在实际工程中存在三个突出问题：

1. **黑盒不可控与提示词膨胀**：把所有历史对话塞进隐式向量库会导致召回结果难以预期、过期错误结论反复污染新对话且人类极难手动修正；反之，若把所有笔记平铺进同一个 `MEMORY.md` 每次全量注入系统提示词，几周后就会撑爆上下文窗口。
2. **并发改写覆盖与人设自我篡改风险**：人类在设置界面微调 `SOUL.md` 或某篇记忆笔记的同时，后台运行中的 Agent 或定时整理任务也在写磁盘；若无乐观锁和文件沙箱，极易出现后写覆盖先写；更危险的是，若允许 Agent 在未获人类确认前直接静默改写自己的 `SOUL.md`，外部恶意提示词就可能诱导 Bot 永久篡改自身行为准则。
3. **自动整理写坏笔记无法回退**：后台自动归纳对话提炼记忆时，一旦模型误删了人类精心整理的手工参考文档或合并出错，若无备份快照将造成不可逆的知识丢失。

为此，Ello 设计了纯透明 Markdown 文件化、带强乐观锁与快照回滚的两层记忆与人设架构：

- **两层按需加载结构（Layer 1 索引 + Layer 2 主题笔记）**：
  - **Layer 1（`MEMORY.md`）**：由所有主题笔记元数据自动汇总生成的轻量目录索引（带 `16-hex` SHA-256 强 ETag），随系统提示词常驻注入，只告诉模型「有哪些主题、一句话简介是什么」，不塞入长篇正文；
  - **Layer 2（`memory/<topic>.md`）**：带结构化 YAML Frontmatter（4 类 `Type` × 2 类 `Maintenance`）的独立 Markdown 主题文件（带 `12-hex` SHA-256 乐观锁 `revision`），由模型按需通过工具或 `ello memory read/search` 读取。
- **双作用域隔离（Bot 专属域 + Project 共享域）**：Bot 个人偏好与经验存于 `$ELLO_HOME/bots/<bot_id>/memory/<topic>.md`（`ello://bots/<bot_id>/memory/<topic>`）；跨 Bot 共享的代码库规范与架构约定存于 `$ELLO_HOME/projects/<project_id>/memory/<topic>.md`（`ello://projects/<project_id>/memory/<topic>`），绝不污染用户业务 Git 仓库工作树。
- **`SOUL.md` 人设保护与托管引导文件分离**：人类通过 `16-hex` 强 ETag 直接编辑 `SOUL.md`；Agent 自身无权直写 `SOUL.md`，只能通过 `ello bot soul propose-edit` 提交统一 Diff 提案卡（`inbox_items(kind='soul_edit')`）经人类审批落盘；宿主自动生成的 `AGENTS.md` 与 `CLAUDE.md` 严格与 `SOUL.md`、`MEMORY.md` 物理隔离，永不覆盖用户文件。
- **快照护航的自动整理与候选确认**：记忆整理任务（`memory_tidy_runs`）执行前强制在 `snapshots/<tidy_run_id>/` 保存完整前态快照（默认保留最近 `14` 份），跳过 `maintenance: manual` 保护主题，高不确定性条目转为 `inbox_items(kind='memory_candidate')` 待人类确认，且支持按 `index_only` 或 `full` 粒度一键安全撤回（Undo）。
- **明确不做的事**：不引入外部独立向量数据库进程，不把记忆文件偷偷写进用户的业务代码 Git 仓库目录。

---

## 2. 端到端业务与技术主链路

### 2.1 `/b/:botId?tab=memory` 界面交互与提示词注入分层

在单 Bot 4 页签概览页（`LiveBotOverviewPage`：`chats | items | memory | about`，无右侧抽屉检查器）中，切换到 `memory` 页签即进入内嵌双栏 `LiveBotConfigView`：
- **左栏（目录与状态栏）**：顶部固定 `SOUL.md` 人设入口与 `MEMORY.md` 索引预览入口，下方按 `user / feedback / project / reference` 分类列出全部主题笔记、损坏文件诊断提示（`problems`）以及最近一次记忆整理记录（提供「立即整理」与「撤回上次整理」按钮）。
- **右栏（Markdown 编辑器与 Diff 审阅区）**：加载当前选中文档的正文、标签元数据与当前乐观锁版本号（`etag` 或 `revision`），保存时自动携带 `expected_etag` / `expected_revision`；同时在会话分屏打开 `PromptContextTab`（调 `GET /v1/sessions/:sid/prompt-preview`）时，可直观看到 `SOUL.md`、`RULES.md`、`MEMORY.md` 各层占用的精确 Token 数并一键跳回对应编辑目标。

### 2.2 `SOUL.md` 提案审批与记忆整理快照回滚主链路

```mermaid
sequenceDiagram
    participant Agent as "Agent Run (ello CLI)"
    participant Server as "ello-server (bot/memory & inbox)"
    participant FS as "$ELLO_HOME RootSandbox (os.OpenRoot)"
    participant DB as "SQLite WriteTx"
    participant UI as "人类 (/b/:botId?tab=memory & 审批卡)"

    Note over Agent,UI: 链路 A：Agent 提议修改 SOUL.md 人设（禁止直写磁盘）
    Agent->>Server: POST /v1/bots/soul/propose (proposed_content, reason, expected_revision)
    Server->>FS: 读取当前 SOUL.md 计算 base_sha256 并生成 unified_diff
    Server->>DB: 创建 inbox_items (kind="soul_edit", state="pending")
    Server-->>UI: Global SSE entity.changed + Session SSE approval.requested
    UI->>Server: POST /v1/inbox/:item_id/resolve (kind="soul_edit", decision="approve"|"reject", 可选 force=true)
    Server->>FS: keylock("bot:"+bot_id) 加锁 + 校验 ETag + 临时文件 fsync 原子替换 SOUL.md
    Server->>DB: 更新 bots.soul_revision + 结单 inbox_items + 唤醒挂起会话

    Note over Agent,UI: 链路 B：异步记忆整理 (Memory Tidy) 与一键安全撤回 (Undo)
    UI->>Server: POST /v1/bots/:bot_id/memory/tidy
    Server->>DB: 创建 memory_tidy_runs (status="running") -> 返回 202 Accepted
    Server->>FS: 扫描近期会话 + 将当前 MEMORY.md 与全部 topic 备份至 snapshots/{mtr_id}/ (限留 14 份)
    Server->>FS: 跳过 maintenance="manual" 主题，原子写入新增/更新主题并重建 MEMORY.md
    Server->>DB: 低把握推断条目发布为 inbox_items(kind="memory_candidate")，更新 status="completed"
    UI->>Server: POST /v1/bots/:bot_id/memory/tidy-runs/:run_id/undo (scope="full")
    Server->>FS: 比对 after_rev，跳过整理后被人工二次编辑过的主题，其余从快照原子恢复
    Server->>DB: 更新 memory_tidy_runs (status="undone", undone_at)
```

---

## 3. 核心状态机与并发控制

### 3.1 记忆整理运行态与人设/候选记忆审批状态机

```mermaid
stateDiagram-v2
    state "记忆整理任务 (memory_tidy_runs · 4 态)" as TidySM {
        [*] --> running : POST /v1/bots/:id/memory/tidy (202 Accepted)
        running --> completed : 快照落盘 + 主题增删改 + 重建 MEMORY.md
        running --> failed : 模型调用异常或沙箱 I/O 错误 (原文件保持不变)
        completed --> undone : POST .../tidy-runs/:run_id/undo (index_only | full)
    }

    state "人设与候选记忆审批 (inbox_items)" as ApprovalSM {
        [*] --> pending : soul_edit 提案 / memory_candidate 候选生成
        pending --> resolved : 人类批准 (soul_edit allow/approve 或 memory_candidate accept/edit_accept，outcome=approved) -> 原子落盘并重建索引
        pending --> rejected : 人类拒绝 -> 不改任何磁盘文件
        pending --> cancelled : Agent 主动调用 ello bot soul cancel
    }
```

### 3.2 分段互斥锁、双粒度哈希乐观锁与防误覆写回滚

1. **进程内按实体分段互斥锁（`pkg/keylock.Map`）**：
   每个 Bot（`"bot:" + botID`）与每个 Project（`"project:" + projectID`）在内存中拥有引用计数分段锁。无论是人类保存单个主题、Agent 调用 `ello memory write`、审批通过写入候选记忆，还是后台整理重建 `MEMORY.md` 索引，同一实体下的文件写与索引重建均严格串行化，空闲锁条目自动回收，彻底杜绝并发写导致 `MEMORY.md` 目录漏项或半截损坏。
2. **双粒度 SHA-256 乐观锁（`16-hex` ETag vs `12-hex` Revision）**：
   - `SOUL.md` 与 `MEMORY.md` 使用文件内容 SHA-256 前 16 位十六进制串作为强 `etag`（其中 `SOUL.md` 的 ETag 同步冗余记录于 SQLite `bots.soul_revision`）；`PUT /v1/bots/{bot_id}/soul` 与 `PUT /v1/bots/{bot_id}/memory-index` 必须提交匹配的 `expected_etag`，不匹配立即返 `409 common.revision_conflict`。
   - 每个 `memory/<topic>.md` 使用完整序列化文件字节的 SHA-256 前 12 位十六进制串作为 `revision`；更新或删除时传入 `expected_revision` 即可精确拦截并发写冲突。
3. **保护人工二次修改的智能撤回（Smart Undo）**：
   `memory_tidy_runs.diff_summary_json` 精确记录了本次整理每个变更主题的 `before_rev` 与 `after_rev`。当人类点击「撤回整理」（`scope = "full"`）时，回滚器逐个核对磁盘上各主题当前的实时 `revision`：只有当前版本仍等于整理刚结束时的 `after_rev`，才会回退到快照中的整理前正文（或删除本次整理新建的主题）；若人类在整理完成后又手动修改过某个主题（当前 `revision != after_rev`），回滚器会自动保留人类最新手改内容，并将其列入返回体 `skipped_modified_topics` 明确告知，绝不野蛮覆盖人工心血。

---

## 4. 数据库结构与存储不变量

### 4.1 记忆整理审计与审批关联 ER 图（对齐 `00001_init.sql`）

> 记忆正文与 `SOUL.md` 以纯 UTF-8 Markdown 文件形态存储在 `$ELLO_HOME` 沙箱目录中；SQLite 控制库仅存储 Bot 的 `soul_revision`、配置开关、整理审计记录 `memory_tidy_runs` 以及待审批卡片 `inbox_items`：

```mermaid
erDiagram
    bots ||--o{ memory_tidy_runs : "bot_id CASCADE"
    sessions ||--o{ memory_tidy_runs : "session_id SET NULL"
    bots ||--o{ inbox_items : "bot_id CASCADE"
    sessions ||--o{ inbox_items : "session_id CASCADE"

    bots {
        TEXT id PK "bot_*"
        TEXT name
        TEXT mem_tidy_config_json "整理开关与周期配置"
        TEXT soul_revision "16-hex SHA-256 ETag"
        INTEGER revision
    }

    memory_tidy_runs {
        TEXT id PK "mtr_*"
        TEXT bot_id FK
        TEXT session_id FK
        TEXT status "running | completed | failed | undone"
        TEXT snapshot_dir "相对沙箱快照目录"
        INTEGER sessions_scanned
        INTEGER changes_count
        TEXT diff_summary_json "adds / updates / deletes / skipped / memory_md_diff"
        INTEGER duration_ms
        TEXT created_at
        TEXT undone_at
    }

    inbox_items {
        TEXT id PK "inb_*"
        TEXT kind "soul_edit | memory_candidate | ..."
        TEXT state "pending | approved | rejected | cancelled | ..."
        TEXT bot_id FK
        TEXT session_id FK
        TEXT payload_json "含 unified_diff 或 confidence/topic_name"
        TEXT resolution_json
        INTEGER revision
    }
```

### 4.2 磁盘目录布局、Frontmatter 规范与存储不变量

```text
$ELLO_HOME/
├── bots/<bot_id>/
│   ├── SOUL.md                      # 人设与核心工作准则（16-hex 强 ETag，Agent 仅可提议不可直写）
│   ├── MEMORY.md                    # Layer 1 自动汇总索引（16-hex 强 ETag，随系统提示词注入）
│   ├── AGENTS.md                    # SyncBotHomeGuidance 自动托管生成的宿主引导文件
│   ├── CLAUDE.md                    # 自动托管引导（引用 @AGENTS.md）
│   ├── memory/
│   │   ├── <topic>.md               # Layer 2 主题笔记（12-hex revision + YAML Frontmatter）
│   │   └── inferred/                # 推断暂存目录
│   ├── snapshots/<mtr_id>/          # 记忆整理前态快照（最多保留最近 14 份，超出按时间自动轮转清理）
│   └── workspace/                   # Bot 专属默认工作区
└── projects/<project_id>/
    └── memory/<topic>.md            # 项目级多 Bot 共享主题笔记（ello://projects/<pid>/memory/<topic>）
```

每篇 `memory/<topic>.md` 采用标准 YAML Frontmatter 头部（序列化基于 `gopkg.in/yaml.v3`）：
- **`type`（4 种枚举）**：`user`（主人背景与习惯）、`feedback`（纠偏反馈与红线）、`project`（项目架构与上下文）、`reference`（外部系统与文档索引）。
- **`maintenance`（2 种枚举）**：`auto`（允许自动记忆整理合并更新，默认）与 `manual`（人工锁定保护，自动整理无条件跳过并记入 `skipped`）。

```markdown
---
description: Go 后端单测与 SQLite 双池并发规范
type: feedback
maintenance: manual
---

# Go 后端测试纪律

- 所有并发与定时器测试统一使用 `testing/synctest` 虚拟时钟，禁止固定 `time.Sleep`。
- 测试 HTTP 服务统一绑定动态端口 `127.0.0.1:0`。
```

`index.go` 在每次主题增删改后自动扫描 `memory/*.md` 的 Frontmatter，按确定性顺序重生成顶层 `MEMORY.md`（首行固定带 `<!-- Generated by Ello from the topic files; edit those instead. -->` 注释头，每条主题占一行摘要链接），使注入系统提示词的常驻索引体积始终可控。

核心领域存储不变量：

1. **严格 ASCII Slug 命名与保留字拦截**：Topic 文件名（不含 `.md`）强制匹配正则 `^[a-z0-9][a-z0-9_-]{0,63}$`，并显式禁止保留词 `memory`、`soul`、`index`、`inferred`、`snapshots` 以及所有 Windows 保留设备名；中文或带空格的可读标题统一写在 Frontmatter `description` 与 Markdown 正文内，从源头杜绝跨平台编码乱码与大小写文件系统冲突。
2. **托管引导与用户资产严格物理隔离**：Bot 创建或改名时，`SyncBotHomeGuidance` 仅重写 `$ELLO_HOME/bots/<bot_id>/AGENTS.md` 与 `CLAUDE.md`，**在任何代码路径下都绝不触碰或覆盖已存在的 `SOUL.md` 与 `MEMORY.md`**。
3. **`os.OpenRoot` 原子写替换**：所有记忆、快照与人设写入均在 `RootSandbox`（Go 1.25 `os.OpenRoot` + 全路径符号链接与 NTFS Junction 检查）内先写入同目录 `.tmp-tmp_*` 独占临时文件（`0600`），完成 `fsync` 后再调用 `root.Rename` 原子替换目标文件，即使宿主机掉电也绝不会产生零字节半截文件。
4. **损坏文件容错降级不崩列表**：若用户手动在磁盘上改坏了某个 `.md` 文件的 Frontmatter，`GET /v1/bots/{bot_id}/memory` 不会整页返回 `500`，而是正常返回其余健康主题，并将异常文件名、原因与当前哈希列入 `problems` 数组供前端高亮修复。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 `/v1/` HTTP 路由契约

| 路由端点 | 允许角色 | 所需 Scope | 说明 |
| :--- | :--- | :--- | :--- |
| `GET /v1/bots/{bot_id}/soul`<br>`PUT /v1/bots/{bot_id}/soul` | `GET`: 含 `agent_run`（仅限自身）<br>`PUT`: 仅 `local_admin`, `ui_client` | `bots:soul:read`<br>`api:write` | 读取或通过强 `expected_etag` 更新 `SOUL.md`（禁止 `agent_run` 直调 `PUT`） |
| `POST /v1/bots/soul/propose`<br>`POST /v1/bots/soul/proposals/{inbox_item_id}/cancel` | 仅 `agent_run` | `approvals:write` | Agent 提交 `SOUL.md` 统一 Diff 修改提案卡（支持 `wait` 与 `timeout_seconds`）或撤回挂起提案 |
| `GET\|PUT /v1/bots/{bot_id}/memory-index` | `local_admin`, `ui_client` | `api:read` / `api:write` | 读取或在 `expected_etag` 保护下手动校订 `MEMORY.md` 顶层索引 |
| `GET /v1/bots/{bot_id}/memory`<br>`GET\|PUT\|DELETE /v1/bots/{bot_id}/memory/{topic}` | `local_admin`, `ui_client`, `agent_run` | `memory:read` / `memory:write` | Bot 专属记忆主题分页列举、读取、创建/更新（支持结构化字段或原始 `content`）与删除；`agent_run` 仅限自身 Bot |
| `GET /v1/projects/{project_id}/memory`<br>`GET\|PUT\|DELETE /v1/projects/{project_id}/memory/{topic}` | `local_admin`, `ui_client`, `agent_run` | `memory:read` / `memory:write` | 项目共享记忆主题 CRUD；`agent_run` 须满足对该项目的三层可见性授权 |
| `POST /v1/memory/search` | `local_admin`, `ui_client`, `agent_run` | `memory:read` | 在 `bot` 或 `project` 作用域内全文检索记忆主题与匹配片段（`limit 1..50`） |
| `POST /v1/bots/{bot_id}/memory/tidy`<br>`GET /v1/bots/{bot_id}/memory/tidy-runs`<br>`GET /v1/bots/{bot_id}/memory/tidy-runs/{run_id}`<br>`POST /v1/bots/{bot_id}/memory/tidy-runs/{run_id}/undo` | `local_admin`, `ui_client` | `api:write` / `api:read` | 异步触发记忆整理（`202 Accepted`）、查询整理历史与 Diff 摘要、按 `index_only` 或 `full` 撤回整理 |
| `POST /v1/inbox/{item_id}/resolve` | `local_admin`, `ui_client` | `api:write` | 审批 `soul_edit`（`decision`/`action` 取 `allow` / `approve` / `deny` / `reject`，可选 `force: true`）与 `memory_candidate`（`action` 取 `accept` / `edit_accept` 配 `edited_body` / `reject`） |

### 5.2 实时流与 `ello` CLI 命令契约

- **实时流事件**：整理任务状态流转、人设更新与记忆主题变更均通过 SQLite `WriteTx` 写入 `change_events`，由 Global SSE 推送 `entity.changed`（`entity = "bot" | "memory" | "memory_tidy" | "inbox"`）；对话流内 `transcript-state.ts` 同步展示记忆整理进度与 Diff 摘要，无需手动刷新页面。
- **`ello` CLI 记忆与人设命令**：

| CLI 命令 | 典型参数与用法 | 语义退出码 |
| :--- | :--- | :--- |
| `ello memory list` | `[--scope bot\|project] [--bot <name\|id>] [--project <name\|id>] [--limit 50] [--cursor <c>]` | `0` 成功；`2` 宿主机模式未传 `--bot`/`--project` |
| `ello memory search <query>` | `[--scope bot\|project] [--limit 10]`，返回匹配主题列表 `items` 与带分数的正文摘要 `hits` | `0` 成功；`3` 无目标项目可见性权限 |
| `ello memory read <topic>` | `[--scope bot\|project]`，返回 `uri`、`type`、`maintenance`、`revision` 与 `body` | `0` 成功；`4` 主题不存在 |
| `ello memory write <topic>` | `(--content '<md>' \| --content-file <p> \| --stdin) [--expected-revision '<rev>'] [--scope bot\|project]` | `0` 成功；`2` Topic 命名不合正则；`5` `revision` 乐观锁冲突 |
| `ello memory delete <topic>` | `[--expected-revision '<rev>'] [--scope bot\|project]` | `0` 成功；`4` 不存在；`5` 版本冲突 |
| `ello bot soul show` | `[--bot <name\|id>]` 读取当前 `SOUL.md` 正文与 `revision`/`etag` | `0` 成功；`3` `agent_run` 越权读其他 Bot |
| `ello bot soul propose-edit` | `(--content '...' \| --content-file <p>) [--reason '...'] [--expected-revision '<rev>'] [--wait] [--timeout 300]`（仅限 `agent_run`） | `0` 提案已提交（或 `--wait` 获批）；`3` 非 `agent_run` 调用；`5` 基准版本冲突 |
| `ello bot soul cancel <inbox_id>` | `[--reason '...']` 撤回当前 Bot 挂起中的 `SOUL.md` 修改提案 | `0` 成功；`4` 提案不存在；`5` 已结单不可撤回 |

---

## 6. 关键工程取舍

1. **Layer 1 自动索引 + Layer 2 纯 Markdown 文件按需读取 vs 本地向量数据库（Embedding RAG）**
   - **取舍**：不引入嵌入式向量库与 Embedding 模型服务，坚持采用 `$ELLO_HOME` 下的纯文本 Markdown 主题文件 + 自动维护的轻量 `MEMORY.md` 目录索引 + 确定性关键词全文检索。
   - **收益与代价**：放弃了跨同义词的模糊语义向量召回，但换来了零 Embedding API 依赖、100% 人类可读可手改、Git 式精确 Diff 审计，以及模型看着 `MEMORY.md` 目录主动按需深读对应主题的高确定性召回体验。
2. **项目共享记忆存放在 `$ELLO_HOME/projects/<pid>/memory/` vs 直接写入用户代码仓库 `.ello/` 目录**
   - **取舍**：多 Bot 共享的项目记忆统一托管在 `$ELLO_HOME/projects/<project_id>/memory/` 控制面沙箱下，不在用户的业务 Git 仓库根目录创建隐藏记忆文件夹。
   - **收益与代价**：项目记忆不会随 `git push` 自动分享给外部协作者（需放进仓库共享的硬规范应直接写进仓库的 `AGENTS.md`），但保证了无论 Bot 在多少个并行子 Worktree 之间切换或清理分支，项目共享记忆始终全局唯一、立即可见，且绝不会弄脏业务仓库的 `git status`。
3. **Agent 修改 `SOUL.md` 强制走 `soul_edit` Diff 提案卡 vs 允许 Agent 自主直写 `SOUL.md`**
   - **取舍**：在 RBAC 层硬性剥夺 `agent_run` 对 `PUT /v1/bots/{bot_id}/soul` 的调用权（仅保留 `bots:soul:read`），强制一切由 Agent 发起的人设变更走 `POST /v1/bots/soul/propose` 生成可视化统一 Diff 交由人类拍板。
   - **收益与代价**：用户让 Bot「记住以后都按这个新工作流办事」时多了一次点击批准动作，但彻底阻断了间接提示词注入（Indirect Prompt Injection）通过网页或 PR 评论悄悄植入长期后门指令的安全风险。
4. **整理前全量目录快照（14 份轮转）+ 版本比对撤回 vs 仅靠单次 LLM Prompt 保证不删错**
   - **取舍**：每次后台整理都在磁盘上拷贝一份完整前态快照并记录每个主题的前后 `revision`，回滚时逐个校验是否发生过人工后续编辑。
   - **收益与代价**：每个 Bot 额外占用百 KB 级的本地文本快照空间，但赋予了自动记忆整理「随时可后悔、且撤回绝不误伤最新手改笔记」的工程安全感。
