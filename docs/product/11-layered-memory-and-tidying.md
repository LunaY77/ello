# 两层记忆体系、全文检索治理、提示词前缀冻结与增量注入规范

## 1. 业务背景与概念边界

长程协作中，Bot 需要跨会话保留架构约定、排障经验与用户纠偏习惯，同时必须保证记忆内容对人类完全透明、可版本化审阅、抗提示词注入与凭据泄露、在高并发下不互相覆盖、可随时一键撤回，并在多轮执行中稳定复用上游 LLM 前缀 KV Cache。Ello 采用基于纯 Markdown 文件加 YAML Frontmatter 的**两层持久化记忆体系（`Bot 记忆` + `项目共享记忆`）**、**纯 Go SQLite FTS5 派生全文检索索引**、**四道防毒化与来源治理护栏**，以及**跨四引擎（Native / Claude / Codex / AGY）SystemPrompt 前缀冻结与随行增量注入（Ride-Along Context Delta）**，在磁盘透明性、安全隔离与运行成本之间取得平衡。

在作用域与读写权限上，四类上下文文件边界严格固定：
- **全局工程规则（`$ELLO_HOME/RULES.md`）**：跨所有 Bot 通用的用户偏好与红线规范，随会话首轮冻结拼入系统提示词，并在会话外变更时通过随行增量块推送。
- **Bot 人设（`$ELLO_HOME/bots/<bot_id>/SOUL.md`）**：定义单个 Bot 的职责边界与行为准则，受 16 位 SHA-256 强 `ETag` 乐观锁与 `256 KiB` 大小上限保护；Bot 严禁绕过控制面直接写磁盘 `SOUL.md`，必须通过 `ello bot soul propose-edit` 发起 `kind="soul_edit"` Unified Diff 审批卡，经人类批准后由控制面原子落盘。
- **两层主题记忆（`Bot 记忆` + `项目共享记忆`）**：
  - 唯一磁盘真源为纯 Markdown 主题文件：`$ELLO_HOME/bots/<bot_id>/memory/<topic>.md` 与 `$ELLO_HOME/projects/<project_id>/memory/<topic>.md`。
  - **归档隔离目录（`memory/archive/<topic>.md` + `memory/archive.md`）**：遗忘或被替代的主题迁入 `archive/`（标记 `status: archived | superseded` 与 `superseded_by`），并追加审计记录至 `archive.md`，确保已遗忘条目在重建或整理时绝不静默复活，同时支持一键 `restore` 恢复。
  - **零 LLM 月度工作日志（`bots/<bot_id>/memory/journal/YYYY-MM.md`）**：每当 WorkItem 进入终态（`done` 或 `cancelled`），服务端在提交后自动追加单行结项摘要并同步索引至 FTS5（不进入 `MEMORY.md`），零模型调用成本即可按月回溯历史产出。
  - **100% 只读派生 `MEMORY.md` 索引（200 行 / 16 KiB 硬上限）**：每层根目录下的 `MEMORY.md`（Bot 为 `bots/<bot_id>/MEMORY.md`，项目为 `projects/<project_id>/memory/MEMORY.md`）完全由同级活跃 `memory/*.md` 的 Frontmatter 按 `updated_at DESC, name ASC` 确定性派生；超出 **200 行或 16 KiB** 时自动截断并附带调用 `ello memory search` 的提示尾注，控制面不提供任何直接覆写 `MEMORY.md` 的写入路由。

**功能范围**：
- **当前覆盖**：唯一 Markdown 真源 + `archive/` 归档与恢复 + 零 LLM 月度 `journal/YYYY-MM.md`；100% 只读派生 200 行 / 16 KiB `MEMORY.md`；纯 Go `ncruces/go-sqlite3/ext/fts5` 中英+代码混合分词全文检索、渐进披露（`L0`/`L1`）与历史会话降权检索；四道防毒化护栏（落盘前凭据与注入扫描、服务端来源验真与污点降级、项目 `readonly` 写权限拦截、动态反逃逸围栏）；`KindMemoryCandidate` 原子事务审批与失败字节级回滚；无工具结构化 `TidyOp` 记忆整理（5 分钟租约、`memory_generation` 代际围栏、25% 单次淘汰上限、`code_refs` 漂移检测与 14 份快照 `undo`）；四引擎 SystemPrompt 前缀冻结、Ride-Along 增量注入（含单会话自写零回声）与近 48 小时活跃会话摘要；单 Bot `BotConfigView` 双层记忆大画布（含项目成员直编、归档/恢复）与会话分屏 `PromptContextTab` 实时透视；完整 10 条 `ello memory` CLI 子命令。
- **明确边界**：仅支持 `bot` 与 `project` 两层记忆作用域（全局指令统一写入 `RULES.md`）；不开放直接手写覆盖 `MEMORY.md` 索引的路由或 UI；不引入黑盒外部向量服务（SQLite 预留 `memory_embeddings` 派生表供后续可选扩展）。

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
     - **`MEMORY.md 索引`**：以只读派生视图呈现当前进入系统提示词的 `MEMORY.md` 活跃目录（受 200 行 / 16 KiB 硬帽约束）；行尾「归档遗忘」直接调用主题归档接口迁入 `memory/archive/` 并重算索引，同时弹出 `6 秒` 可撤销条调用 `restore` 无损恢复；顶栏提供 **「整理索引」** 手动触发结构化整理。
     - **`主题笔记`（`memory/*.md` + `memory/archive/*.md`）**：左侧 `244px` 文件清单支持切换显示已归档条目，展示 `slug`、分类标签（`user` / `feedback` / `project` / `reference`）、状态、来源（`owner` / `agent`）、更新时间与手动保护锁；右侧为全幅 Markdown `预览 | 编辑` 工作区，支持顶栏「+ 新建笔记」、切换 **`手动保护（manual）` / `自动维护（auto）`**、`⌘S` 携带 12 位 `expected_revision` 保存、归档/恢复与删除。
     - **`项目记忆`**：按当前 Bot 已授权项目浏览与维护共享主题记忆；拥有 `member` 写权限（或作为项目默认 Bot）时可就地新建、编辑、归档与删除项目记忆，仅有 `readonly` 权限时自动以只读态展示并拦截写操作。
4. **手动整理回执、快照一键撤回与候选记忆审批（`MemoryTidyReceipt` & `MemoryCandidateCard`）**：
   - 点击「整理索引」后，服务端先申请 5 分钟 SQLite 租约并写入完整目录快照，再执行无工具结构化 `TidyOp` 整理；完成后在主会话流呈现 `MemoryTidyReceipt` 回执卡（列出新增、更新、归档/删除的 Topic 摘要，以及因 `manual_maintenance`、`memory_generation_changed` 或 `retire_cap_exceeded` 跳过的条目），支持点击 **「撤回本次整理」** 一键还原。
   - 受污点降级或整理提议生成的 `memory_candidate` 卡片由 `MemoryCandidateCard` 渲染，明确展示来源标签、目标作用域（Bot / Project）与待写正文；人类可直接批准、就地修订后批准或忽略拒绝。

### 2.2 `SOUL.md` Diff 审批卡与「提示词与上下文（`PromptContextTab`）」同屏实时透视

![单会话分屏实时提示词透视：左分屏为活跃对话，右分屏展开 PromptContextTab 分层 Token 占用、只读 MEMORY.md 标识与就地编辑入口](./assets/p11-prompt-context-layers-preview.png)

1. **`SOUL.md` Diff 审批卡（`SoulEditProposalCard`）**：
   - 运行中的 Bot 需要修订自身人设时，先用 `ello bot soul show` 读取当前正文与 SHA-256 摘要，再通过 `ello bot soul propose-edit` 提交新全文与修改理由；控制面计算标准 Unified Diff 与 `+added / -removed` 行数，写入 `inbox_items (kind = 'soul_edit')` 并在当前会话插入 `system.notice (code = 'bot.soul_proposal')`。
   - 批准时控制面校验 `base_sha256` 一致后原子落盘 `SOUL.md` 并更新 `bots.soul_revision`（若期间被改写则返回 `409`）；审批完成后卡片平滑坍缩为 **`34px`** 单行记录并支持随时展开回看只读 Diff。
2. **会话内分屏 `PromptContextTab` 实时透视**：
   - 在 `/s/:sessionId` 输入框底部点击上下文进度胶囊（`ContextPopover` →「查看完整上下文」），在 `SplitWorkbenchCanvas` 分屏打开或复用唯一的 `PromptContextTab` 标签。
   - 按真实注入顺序列出 7 层结构化上下文（宿主环境、官方技能、全局规则 `RULES.md`、`SOUL.md`、只读派生 `MEMORY.md` 索引含 Bot 级与已绑定项目级索引、行为规范及条件性首次引导）及精确 Token 数；`RULES.md` 与 `SOUL.md` 支持就地携带强 ETag 保存，而 **`MEMORY.md` 严格标为只读派生（`editable: false`）**，提供直达 `BotConfigMemorySection` 编辑源主题文件的跳转入口。

---

## 3. 状态流转与端到端调用时序

### 3.1 结构化记忆整理（`MemoryTidyRun`）与原子候选晋升状态机

```mermaid
stateDiagram-v2
    state "无工具结构化记忆整理 (memory_tidy_runs)" as TidySM {
        [*] --> running: PrepareTidy 抢占 5min SQLite 租约 + 写入 snapshots/tidy-{id}/ 快照
        running --> completed: 仅扫纯 Owner 对话 -> TidyPlanner 输出 merge/retire/demote/propose_candidate -> 校验代际围栏与 25% 上限 -> 更新主题、MEMORY.md 与 FTS5
        running --> failed: 规划失败或快照异常 (原记忆目录零改动并释放租约)
        completed --> undone: UndoTidyRun (index_only | full 从快照还原、重建 FTS5 并递增 memory_generation)
    }

    state "原子候选记忆审批 (inbox_items kind=memory_candidate)" as CandSM {
        [*] --> pending: 污点写降级 / manual 保护降级 / Tidy 提议 -> 落盘 memory/inferred/{topic}.md + 创建待审卡片
        pending --> approved: ResolveMemoryCandidate (确定性锁序 + 安全扫描 + 单次 WriteTx 写正式主题/source=owner/重建 MEMORY.md/更新 FTS5/删 inferred; 提交失败字节级回滚)
        pending --> denied: 忽略拒绝 (单次 WriteTx 清理 inferred/{topic}.md 并更新卡片状态)
    }
```

### 3.2 四引擎 SystemPrompt 前缀冻结与 Ride-Along 增量注入时序

```mermaid
sequenceDiagram
    participant User as 用户 / 外部事件
    participant Sched as RunScheduler (prompt_freeze.go)
    participant Asm as prompt.Assembler (delta.go)
    participant DB as SQLite (sessions)
    participant Harness as Native / Claude / Codex / AGY
    participant Mem as memory.Service (os.Root + FTS5)

    User->>Sched: 提交第 1 轮消息
    Sched->>Asm: Assemble(7 层，含 Bot + 绑定 Project MEMORY.md 与动态围栏)
    Sched->>DB: 冻结写入 frozen_prompt_text、frozen_prompt_meta_json、last_synced_context_meta_json
    Sched->>Harness: 发送冻结 SystemPrompt + 随行 48h 活跃会话摘要 (仅附于入站消息，不落 .v4.jsonl)

    Note over Mem: 外部会话或 UI 修改 RULES.md / SOUL.md / MEMORY.md / memory/*.md
    User->>Sched: 提交第 2 轮消息
    Sched->>Asm: CaptureContextSnapshot() 对比 last_synced_context_meta_json
    Asm-->>Sched: 生成 <=4000 字符动态围栏 ContextDeltaMarkdown
    Sched->>Harness: 原封不动复用 frozen_prompt_text (100% KV Cache 命中) + 随行注入 ContextDeltaMarkdown
    Sched->>DB: 推进 last_synced_context_meta_json

    Note over Harness,Mem: 第 3 轮本会话独享执行 ello memory write/patch/archive 或 Native memory_write
    Harness->>Mem: 经 WriteCaller 验权、安全扫描、原子写盘、重建 MEMORY.md 与 FTS5
    Harness-->>Sched: RunStatusCompleted
    Sched->>Asm: RefreshMemoryBaseline (仅更新记忆基线，保留其他字段)
    Sched->>DB: 刷新 last_synced_context_meta_json (第 4 轮零回声，ContextDeltaMarkdown 为空)
```

---

## 4. 核心领域模型与字段关系

### 4.1 存储结构（Markdown 真源 + SQLite 迁移 00002 / 00003 派生索引与冻结列）

```mermaid
erDiagram
    BOTS ||--o{ MEMORY_TIDY_RUNS : "1:N 整理记录与快照"
    BOTS ||--o{ INBOX_ITEMS : "1:N kind=memory_candidate|soul_edit"
    BOTS ||--o{ MEMORY_INDEX_META : "1:N 派生文档元数据"
    BOTS ||--o{ SESSION_CHUNKS : "1:N Bot 隔离历史会话分块"
    MEMORY_INDEX_META ||--o{ MEMORY_CHUNKS : "1:N 代码块安全分块 -> memory_chunks_fts"
    MEMORY_CHUNKS ||--o| MEMORY_EMBEDDINGS : "0:1 预留向量表"
    BOTS ||--o{ SESSIONS : "1:N 含冻结前缀与同步基线列"

    BOTS {
        string id PK
        int memory_generation "单调递增并发代际围栏"
        string memory_tidy_lease_until "5 分钟租约过期时间"
        string memory_tidy_lease_owner "当前持有租约 tidy_run_id"
    }
    SESSIONS {
        string id PK
        string frozen_prompt_text "首轮冻结 SystemPrompt 原文"
        json frozen_prompt_meta_json "首轮冻结上下文快照"
        json last_synced_context_meta_json "最近一次已随行同步基线"
    }
    MEMORY_INDEX_META {
        string doc_key PK "bot|project:id:topic|journal:slug"
        string scope_kind "bot | project"
        string scope_id
        string topic
        string status "active | archived | superseded"
        string source_trust "owner | agent | untrusted:*"
        string content_sha256
        string l0_summary "零 LLM 摘要 <=256 runes"
        string l1_outline "零 LLM 大纲 <=24 标题 + 首段"
        json code_refs_json
    }
    MEMORY_CHUNKS {
        int id PK
        string doc_key FK
        string scope_kind
        string scope_id
        string status
        int chunk_index
        string heading
        string raw_text
        string search_tokens "中英+代码混合分词流"
    }
    SESSION_CHUNKS {
        int id PK
        string session_id
        string bot_id
        string session_kind
        int is_automation "1 时 BM25 按 0.35x 降权"
        int node_seq
        string role "user | assistant"
        string raw_text
        string search_tokens
    }
```

### 4.2 磁盘布局与 Frontmatter 契约

| 路径 / 字段 | 格式与约束 | 工程语义 |
| :--- | :--- | :--- |
| `bots/<bot_id>/memory/<topic>.md` | Markdown + YAML Frontmatter + `12-hex` revision | Bot 活跃主题真源；项目级位于 `projects/<project_id>/memory/<topic>.md` |
| `.../memory/archive/<topic>.md` + `archive.md` | 归档主题真源 + 追加式归档日志 | `status: archived \| superseded`（可选 `superseded_by`），重建与整理永不复活，支持 `restore` |
| `bots/<bot_id>/memory/journal/YYYY-MM.md` | 零 LLM 月度结项日志 | WorkItem 关单自动追加 `- YYYY-MM-DD \| status \| title (item:<short_id>)` 并入 FTS5，不入 `MEMORY.md` |
| `MEMORY.md`（Bot 顶层 / Project `memory/`） | 100% 只读派生索引（`16-hex` ETag） | 仅含活跃主题，按 `updated_at DESC, name ASC` 排序，硬帽 **200 行 / 16 KiB**，超限截断并附搜索提示 |
| `SOUL.md` / `RULES.md` | Markdown + `16-hex` ETag | 最大体积 **`256 KiB`**；更新必传 `expected_etag` |
| `topic` | `^[a-z0-9][a-z0-9_-]{0,63}$` | 硬拒 8 个保留词：`memory`、`soul`、`index`、`inferred`、`snapshots`、`archive`、`journal`、`rules` 及 Windows 保留设备名 |
| `type` / `maintenance` / `status` | `user\|feedback\|project\|reference` · `auto\|manual` · `active\|superseded\|archived` | `manual` 主题受防篡改保护（仅 Owner 可直接覆盖/归档/删除，整理无条件跳过） |
| `source` / `code_refs` | `owner \| agent \| untrusted:<origin>` · 仓库相对路径数组 | `source` 由服务端基于运行来源验真签发，严禁调用方通过正文/Frontmatter 伪造；`code_refs` 用于整理时检测路径漂移 |

### 4.3 核心安全、检索与缓存不变量

1. **纯 Go SQLite FTS5 混合检索与渐进披露**：
   - 使用 `ncruces/go-sqlite3/ext/fts5`（`CGO_ENABLED=0`）与 `unicode61 tokenchars '_-=#'`；`TokenizeForIndex` 对中文连续汉字产出滑动 bigram + unigram、在中英脚本边界自动切分、将 `/` `.` 视作路径分隔符，并对复合代码标识（如 `CGO_ENABLED=0`、`#440`、`event_waits`、`SpanAttributeRedactor`）同时保留完整小写 token 与 `snake_case`/`kebab-case`/`CamelCase` 子词。
   - 代码块安全分块（800–1200 runes，绝不从围栏内部切断）；检索按 BM25 + 温和时效衰减排序，单条片段硬帽 `2,000` runes、整次检索总响应硬帽 `8,000` runes；`include_sessions=true` 仅检索当前 Bot 自身的非临时历史会话，并将 `automation` 会话权重乘以 `0.35` 防止巡检噪音淹没人工对话。
   - SQLite 索引表为纯派生层，任意时刻可通过 `POST .../memory/rebuild` 或 `ello memory rebuild` 从磁盘 Markdown 100% 确定性重建。
2. **四道防毒化与权限拦截**：
   - **落盘前扫描**：所有写/修补/候选提交路径统一经 `ValidateMemoryContentSafety`（静态 + 动态 `SecretRedactor` 凭据检测 + 中英文提示词注入覆写模式拦截），命中即返 `403 policy_blocked`。
   - **来源验真与污点降级**：`ResolveWriteProvenance` 核查 `runs.trigger_kind`、`sessions.session_kind` 与活跃分支 `session_nodes.source_kind`/`source_connector_id`；凡源自 `connector`/`webhook`/`external_event`/`mail`/`automation`/`delegation` 的受污运行，写入 `feedback` 规则或任意共享 `project` 记忆（以及非 Owner 写入 `maintenance: manual` 主题）一律降级为 `inferred/<topic>.md` + 待审 `memory_candidate` 卡片，删除/归档直接以 `policy_blocked` 拦截。
   - **项目 `readonly` 写拦截**：HTTP/CLI（`requireProjectWriteScope`）与 Native 内置工具（`botMemoryBridge` 注入 `WriteCaller{IsAgentRun: true, BotID, SessionID, RunID}`）均经 `CheckBotProjectWriteAccess` 强制校验 `bot_projects.access_role != 'readonly'`（仅 `member` 或 `projects.default_bot_id` 可写共享项目记忆），杜绝 Native 路径绕过。
   - **动态反逃逸围栏**：注入 `MEMORY.md` 与随行增量块前先经 `SanitizeFenceContent` 剥离控制字符与不可见 Unicode Cf 格式符（零宽空格/双向控制符/Tag 字符），再经 `FenceQuotedText` 动态计算 `max(3, maxConsecutive('>') + 1)` 层 `<<<...>>>` 围栏并附显式非指令提示。
3. **前缀冻结与零污染随行增量**：
   - 跨 Native / Claude / Codex / AGY 四引擎在首轮组装 7 层 `PersistentText` 并冻结至 `sessions.frozen_prompt_text`（同时纳入 Bot `MEMORY.md` 与已绑定项目 `MEMORY.md`），后续轮次保持 SystemPrompt 逐字节不变（Native 叠加 `ephemeral` CacheControl 与 20 次确定性一致的工具 Schema）；外部文件变更（`RULES.md`、`SOUL.md`、`MEMORY.md`、`memory/*.md`）与近 48 小时同 Bot 活跃会话摘要（最多 8 条、单行 ≤120 字节、过滤当前/临时/归档会话）均作为瞬态 `ContextDeltaMarkdown` 附于入站用户消息前（总预算 ≤4,000 字符），绝不污染 `.v4.jsonl` 持久化气泡。
   - 单会话独享完成记忆写/修补/归档后通过 `RefreshMemoryBaseline` 推进 `last_synced_context_meta_json` 实现下轮零回声；外部引擎线程发生重建时经 `RefreshSystemPrompt` 重新冻结最新快照。
4. **沙箱防穿越**：所有文件读写均经 Go 1.25 `os.OpenRoot` 与 `pkg/safefs` 执行，拒绝符号链接、Windows NTFS Directory Junction、盘符相对路径、NTFS ADS、尾部点/空格与保留设备名。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 统一 `/v1/` 控制面路由与 Native 工具

- **全文检索**：
  - `POST /v1/memory/search`：请求 `{ scope: "bot" | "project", query, bot_id?, project_id?, limit? (1..50), include_archive?, include_sessions? }`，返回带 `status`、`source`、`l0_summary`、`l1_outline`、`kind`（`memory | journal | session`）与评分片段的渐进披露结果。
  - Native 内置工具 `memory_search` 直接透传调用 `memory.Service.SearchMemory(...)`，完整传递 `include_archive` 与 `include_sessions`；`memory_write` 与 `memory_delete` 经 `WriteCaller` 完整走项目 `readonly` 校验、凭据/注入拦截与污点降级。
- **全局规则、人设与只读索引**：
  - `GET/PUT /v1/settings/global-rules`（强 `expected_etag`）
  - `GET/PUT /v1/bots/:bot_id/soul`（强 `expected_etag` + `256 KiB`）、`POST /v1/bots/soul/propose`、`POST /v1/bots/soul/proposals/:inbox_item_id/cancel`
  - `GET /v1/bots/:bot_id/memory-index`（严格只读派生视图，不提供 `PUT` 写路由）
  - `GET /v1/sessions/:sid/prompt-preview`、`GET /v1/bots/:bot_id/prompt-preview`（返回分层结构、精确 Token 数、Bot + Project `MEMORY.md` 合成 ETag 且 `memory` 层恒为 `editable: false`）
- **Bot 记忆与项目共享记忆生命周期**：
  - Bot 级：`GET /v1/bots/:bot_id/memory`（支持 `include_archived`）、`GET/PUT/DELETE /v1/bots/:bot_id/memory/:topic`、`POST /v1/bots/:bot_id/memory/:topic/patch`、`POST /v1/bots/:bot_id/memory/:topic/archive`、`POST /v1/bots/:bot_id/memory/:topic/restore`、`POST /v1/bots/:bot_id/memory/rebuild`
  - Project 级：`GET /v1/projects/:project_id/memory`（支持 `include_archived`）、`GET/PUT/DELETE /v1/projects/:project_id/memory/:topic`、`POST /v1/projects/:project_id/memory/:topic/patch`、`POST /v1/projects/:project_id/memory/:topic/archive`、`POST /v1/projects/:project_id/memory/rebuild`
- **记忆整理、撤回与原子审批**：
  - `POST /v1/bots/:bot_id/memory/tidy`（返回 `202 Accepted`）、`GET /v1/bots/:bot_id/memory/tidy-runs`、`GET /v1/bots/:bot_id/memory/tidy-runs/:run_id`、`POST /v1/bots/:bot_id/memory/tidy-runs/:run_id/undo`（`scope: "index_only" | "full"`）
  - `POST /v1/inbox/:item_id/resolve`：支持 `kind = "memory_candidate"`（原子落盘正式主题、重建 `MEMORY.md`、更新 FTS5 与 `memory_generation`、清理 `inferred/` 并带磁盘回滚闭包）及 `kind = "soul_edit"`。

### 5.2 实时同步事件

- **Global Delta SSE（`GET /v1/events/stream`）**：`SOUL.md`、`RULES.md`、Topic 写/修补/归档/恢复/删除、整理完结/撤回及候选记忆审批分别发射 `bot`、`settings`、`memory`（含 `scope.bot_id` / `scope.project_id` 与 `status`）、`memory_tidy`、`inbox` 增量事件，驱动 `BotConfigView` 与 `PromptContextTab` 实时刷新。

### 5.3 `ello` CLI 契约

`ello memory` 全部 10 条子命令与 `ello bot soul` 统一走 `/v1/` 控制面，默认输出单行紧凑确定性 JSON，脱离 Bot Run 时支持 `--bot` / `--project` 独立调用：

```bash
# 1. 列举、全文检索与读取（支持 --include-archived / --include-archive / --include-sessions）
ello memory list [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--include-archived] [--limit 50] [--cursor <c>] [--fields <cols>]
ello memory search '租约回收' [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--include-archive] [--include-sessions] [--limit 10] [--fields <cols>]
ello memory read lease-reclaim-rules [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--fields <cols>]

# 2. 写入、精确单点修补、归档/替代与恢复（自动重建只读 MEMORY.md 与 SQLite FTS5）
ello memory write cli-contract --scope project [--project <name|id>] (--content '<md>' | --content-file ./cli-contract.md | --stdin) [--expected-revision <rev>] [--dry-run]
ello memory patch cli-contract [--scope bot|project] (--old-text '<old>' | --old-text-file <p>) (--new-text '<new>' | --new-text-file <p>) [--expected-revision <rev>] [--dry-run]
ello memory archive old-rule [--scope bot|project] [--superseded-by new-rule] [--reason '已由新规范替代'] [--expected-revision <rev>] [--dry-run]
ello memory restore old-rule [--bot <name|id>] [--expected-revision <rev>] [--dry-run]

# 3. 结构化整理、确定性索引重建与硬删除
ello memory tidy [--bot <name|id>] [--session <session_id>] [--dry-run]
ello memory rebuild [--scope bot|project] [--bot <name|id>] [--project <name|id>] [--dry-run]
ello memory delete obsolete-notes [--scope bot|project] [--expected-revision <rev>] [--dry-run]

# 4. 读取与提议修改 SOUL.md（严禁直写磁盘，必须走 Diff 审批卡）
ello bot soul show [--bot <name|id>] [--fields <cols>]
ello bot soul propose-edit --content-file ./proposed-soul.md --reason '补充 PR 校验清单' [--wait] [--timeout 300] [--dry-run]
```

---

## 6. 关键设计取舍

1. **Markdown 唯一真源 + 可重建纯 Go FTS5 派生层**：人类随时可直接检视、备份与审阅磁盘 `.md` 文件；SQLite FTS5（`CGO_ENABLED=0`）仅承担毫秒级中英+代码渐进披露检索，损坏或迁移后可一键从 Markdown 确定性重建，零 CGO 构建复杂度与零黑盒状态漂移。
2. **只读派生 `MEMORY.md` + 归档隔离防复活**：彻底取消手工覆写索引入口，由活跃主题文件单向派生 200 行 / 16 KiB 紧凑目录，并将淘汰条目迁入 `archive/`，兼顾首轮提示词预算与长程记忆卫生。
3. **前缀冻结与随行增量解耦 KV Cache 与鲜度**：将静态身份、规则、人设与首轮记忆目录冻结为不可变 SystemPrompt 前缀，把会话内外部变更与近 48 小时同行会话摘要放到受预算与动态围栏保护的随行块中，并利用单会话自写基线刷新消除回声，在不损失上下文鲜度的前提下锁定高缓存命中率。
4. **防御纵深而非单一提示词约束**：凭据/注入落盘前拦截、服务端数据库来源验真与污点降级、项目 `readonly` 权限校验、动态反逃逸围栏以及无工具结构化 `TidyOp` 共同组成硬工程边界，避免模型受外部不可信输入诱导污染持久化记忆。
