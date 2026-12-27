# 05 · 会话轨迹、多模态 Composer、上下文透视与时光回退

## 1. 设计背景与边界

单条工程对话往往持续数小时甚至跨天：期间既有用户粘贴报错截图、引用多文件代码行、在 Diff 审阅面板打上十几条行级批注一次性发给 Bot，也有运行中途发现方向偏离需要实时插话引导（Live Steer），还有长会话逼近上下文窗口上限需要无损压缩，甚至写坏代码后需要连同对话上下文与 Git 工作树一并回退到某一轮之前。

本方案覆盖 Ello 会话（Session）与单轮运行（Run）的完整全栈机制：

- **5 类 `session_kind` 生命周期**：`home`（主对话）、`project`（项目会话）、`btw`（轻量旁问分支与蒸馏回注）、`delegation`（独立委派会话）、`automation`（自动化执行会话）；
- **追加式 `.v4.jsonl` DAG 轨迹与 `session_nodes` O(k) 随机分页读取**；
- **100% 纯净的多模态 TipTap Composer 与行级 `code_comments` 展开注入**；
- **单会话单活 Run 局部唯一约束、`run_queue_items` 消息队列与 `LiveSteer` 实时插队**；
- **`PromptContextTab` 7 项上下文窗口分层透视、两阶段 `/compact`（裁剪 + 9 段结构化摘要）与 `session_rewinds` 四引擎非破坏性时光回退 / 反向恢复**。

> **明确不做什么**：`.v4.jsonl` 底层崩溃尾部对齐与 `pkg/agent/compaction` 算法源码级剖析详见 [`../kernel/journal-and-compaction.md`](../kernel/journal-and-compaction.md)；四大执行引擎（`native`/`claude`/`codex`/`agy`）的底层进程通信协议详见 [`../backend/harness-protocols.md`](../backend/harness-protocols.md)；会话内原位决策卡（`InSessionDecisionCard`）详见 [`06-work-items-decisions-and-deck.md`](./06-work-items-decisions-and-deck.md)。

---

## 2. 端到端业务与技术主链路

### 2.1 五类 `session_kind` 职责划分

| `session_kind` | 默认 `ephemeral` | 绑定上下文与核心生命周期行为 |
| :--- | :-: | :--- |
| **`home`** | `0` | 每个活跃 Bot 由 `uq_sessions_bot_home` 保证唯一的一条常驻主对话，承接日常指令与无特定会话指向的邮件唤醒；可通过 `POST /v1/bots/{bot_id}/home-session/reset` 归档轮换。 |
| **`project`** | `0` | 绑定具体 `project_id` 与 `worktree_id` 的主力开发会话，支持独立覆盖模型、思考深度、权限档位及跨 Bot 移交（`POST /v1/sessions/{sid}/handover`）。 |
| **`btw`** | `1` | 从父会话指定节点分叉（`ForkSession(mode="btw")`）出的轻量旁问会话，默认 `ephemeral=1` 不污染侧栏主会话列表与全局未读数；后续既可调 `POST .../promote` 转正为持久会话，也可调 `merge-preview` + `merge` 用辅助小模型蒸馏出结论单节点回注父会话（保持父会话已有前缀 KV Cache 不失效）。 |
| **`delegation`** | `0` | 协调者通过 `POST /v1/delegate/start` 为目标 Bot 创建或复用的独立子任务会话，会话级模型/引擎覆盖仅写在该子会话行，绝不污染目标 Bot 全局默认设置。 |
| **`automation`** | `0` | Cron / Interval / Event 自动化规则触发产生的执行会话，记录 `origin_automation_id` 供概览页按来源筛选与运行抽屉审计。 |

### 2.2 纯净多模态 Composer、行级批注注入与实时流合帧主链路

Ello 严守**「Composer 100% 纯净」**铁律：底部 TipTap 编辑器（`TipTap 3.35.1`）永远只用于人类输入与随时插话，严禁把命令审批框或单选/多选提问表单塞进输入框区域阻塞打字。

1. **保序多模态片段（`MessageSegmentInput`）与行级 `code_comments` 展开**：
   - 用户在 Composer 中可自由混排纯文本、`@bot` 提及、`@file` 文件/行区间芯片、`@chat` 历史会话节点引用、`/skill:<name>` 斜杠技能调用以及剪贴板粘贴图片（草稿与待发附件按会话键保存在 `store/composer-drafts.ts`）。
   - 用户在右侧分屏 `CodeBrowserPanel`（`@pierre/diffs`）框选代码行添加审阅意见时：若当前处于尚未建会话的草稿态，批注暂存于 `composer-drafts`；若会话已存在，落库 `code_comments (status='open')`。当点击发送（即使文本编辑框为空也可直接发送批注）时，系统将所有待发 `code_comments` 按文件路径、侧别（`file`/`new`/`old`）、`start_line..end_line` 与批注正文结构化展开注入本轮消息载荷，并将对应批注状态推进为 `sent`。
2. **入队、实时引导（Live Steer）与 60fps `rAF` 流式渲染时序**：

```mermaid
sequenceDiagram
    autonumber
    participant UI as "TipTap Composer & stream-buffer.ts"
    participant Server as "ello-server (SessionService & RunScheduler)"
    participant DB as "SQLite + {sid}.v4.jsonl"
    participant Harness as "执行引擎 (native / claude / codex / agy)"

    UI->>Server: POST /v1/sessions/{sid}/messages (Idempotency-Key, segments, parts, delivery_mode)
    Server->>Server: CompileMessagePayload 解析 @bot/@file/@chat/skills 并展开关联 code_comments
    alt 当前会话空闲 (无活跃 Run)
        Server->>DB: WriteTx 追加 user item 至 .v4.jsonl + session_nodes，创建 runs(status="running")
        Server-->>UI: 202 Accepted (disposition="started", run_id, node_id)
        Server->>Harness: 装配 Host System Prompt + 签发 6h 内存 ert_* Token 启动执行轮次
        loop 流式增量输出
            Harness-->>Server: 文本/思考/工具输出分片
            Server-->>UI: Per-Session SSE (text.delta / thinking.delta / tool.delta)
            UI->>UI: store/stream-buffer.ts 按 requestAnimationFrame 合帧 (<=60fps) 批量刷入 React
        end
        Harness-->>Server: 轮次结束 + Token 用量明细
        Server->>DB: 追加 assistant item + run.ended，更新 sessions(latest_seq, context_tokens, breakdown)
        Server-->>UI: Session SSE run.state(completed) + context.updated -> 对齐 /records
    else 当前会话已有活跃 Run
        alt delivery_mode="steer" (或 auto 且引擎支持实时引导)
            Server->>DB: 写入 run_queue_items(status="steering")
            Server->>Harness: 实时注入 LiveSteer 引导消息 -> 状态转 injected/consumed
            Server-->>UI: 202 Accepted (disposition="steered") + SSE queue.updated
        else delivery_mode="queue" (排队等待下一轮)
            Server->>DB: 写入 run_queue_items(status="queued", position++)
            Server-->>UI: 202 Accepted (disposition="queued", queue_item_id) + SSE queue.updated
        end
    end
```

### 2.3 上下文分层透视（`PromptContextTab`）、两阶段 `/compact` 与四引擎时光回退

- **`PromptContextTab` 真实提示词分层透视**：
  - 工作台右分屏可打开 `PromptContextTab`，调用 `GET /v1/sessions/{sid}/prompt-preview`。后端直接复用与真实 `RunScheduler` 完全一致的 `sessionprompt.Assembler` 与 `SecretRedactor`，返回 7 项上下文窗口构成（`system_prompt`、`system_tools`、`skills`、`memory_files`、`messages`、`autocompact_buffer`、`free_space`）及每一层组装文本的精确 Token 占用与强 ETag，对于 `RULES.md`、`SOUL.md`、`MEMORY.md` 等可编辑层支持一键跳转原位编辑。
- **两阶段上下文压缩（Prune + 9 段式 Compaction）**：
  - 当活跃分支 Token 逼近 `ContextWindow - MaxOutputReserve(32,000) - DefaultCompactBufferTokens(20,000)`，或用户手动执行 `/compact`（`POST /v1/sessions/{sid}/compact`）时：
    1. **第一阶段（工具输出裁剪 `prune`）**：保护最近 `40,000` tokens 对话不动，扫描更早的历史超长工具输出做裁剪（仅在累计可回收 `>= 20,000` tokens 时落盘 `kind="prune"` 记录），优先以零模型调用开销释放窗口并尽量保留前缀缓存；
    2. **第二阶段（9 段结构化摘要 `compaction`）**：保留尾部最近 `20,000` tokens 原始轮次（记下边界锚点 `first_kept_node_id`），将此前历史归纳为包含 `Goal`、`User Requirements`、`Progress`、`Key Decisions`、`Dead Ends`、`Last Verification State`、`Errors and Fixes`、`Next Steps`、`Critical Context` 的 9 段式 Checkpoint，追加 `kind="compaction"` 节点并广播 `context.updated`（自动压缩连续失败满 `3` 次自动熔断，防止死循环烧费）。
- **四引擎非破坏性时光回退（`Rewind`）与原子恢复（`Restore`）**：
  - 用户在任意历史用户消息气泡点击「回退至此处」调用 `POST /v1/sessions/{sid}/rewind`（传 `before_node_id` 与布尔开关 `revert_files`）：
    - **零字节覆写 `.v4.jsonl`**：不截断、不改写磁盘上已有的 JSONL 字节，仅追加一条 `kind="rewind.applied"` 控制记录，并在 SQLite `WriteTx` 内把 `seq >= targetNode.Seq` 的活跃节点批量置 `is_on_active_branch = 0`，将 `active_head_node_id` 拨回 `targetNode.ParentNodeID`；
    - **输入回填与现场清理**：被回退的那条用户原始文本、多模态片段与附件作为 `prefill_text` / `prefill_segments` / `prefill_attachments` 返回并自动填入 Composer 供修改重发；同步取消当前会话所有挂起排队项，并将被丢弃轮次关联的 `pending` 审批项统一流转为 `ignored`；
    - **可选 Git 工作树回退与四引擎上下文对齐**：当 `revert_files = true` 时，先保存回退前工作树快照引用 `preRewindGitRef`，再把代码目录恢复至目标节点的 `git_checkpoint_ref`；针对外部有状态引擎（`claude`、`codex`、`agy`），自动计算是否需要标记 `harness_ref_stale = 1` / `harness_context_reset_required = true`（例如 `codex` 回退到剩 0 条用户轮次时强制重置底层 `app-server` 线程），使下一轮发消息时无缝按新分支头重建外部引擎上下文；
    - **后悔药一键复原**：若误操作回退，调用 `POST /v1/sessions/{sid}/restore`（传 `rewind_id`）即可按 `session_rewinds` 记录的 `prev_head_node_id`、`prev_harness_ref` 与 `git_checkpoint_ref` 原子恢复原分支、引擎线程引用及磁盘代码变更。

---

## 3. 核心状态机与并发控制

### 3.1 单会话 Run 与消息排队/引导状态机

```mermaid
stateDiagram-v2
    state "单轮执行状态机 (runs.status)" as RunFSM {
        [*] --> queued: "并发槽满时入队等待"
        [*] --> running: "获得调度槽，签发 ert_* 启动引擎"
        queued --> running: "RunScheduler 分配执行槽"

        running --> waiting_for_user: "触发工具权限审批或 POST /v1/ask --wait (释放并发槽)"
        waiting_for_user --> running: "用户完成审批 / 回答 (approval_resume)"

        running --> waiting_for_peer: "调用 delegate wait / mail ask --wait (释放并发槽)"
        waiting_for_peer --> running: "对端回复或超时唤醒"

        running --> completed: "模型正常结束轮次"
        running --> failed: "引擎异常 / 上游报错 (落盘 error_code)"
        running --> cancelled: "POST /v1/sessions/:sid/stop 或 cancel"
        queued --> cancelled: "未启动前被取消"
        running --> interrupted: "进程重启检测到孤儿活跃 Run 或抢占打断"
    }

    state "会话输入队列项状态机 (run_queue_items.status)" as QueueFSM {
        [*] --> q_queued: "运行中发消息 (mode=queue)"
        [*] --> steering: "运行中实时插话 (mode=steer)"
        q_queued --> steering: "POST .../queue/:qid/promote 升级为实时引导"
        steering --> injected: "底层引擎确认接收实时插话"
        injected --> consumed: "合并记入当前轮轨迹"
        q_queued --> consumed: "上一轮结束，出队启动新 Run"
        q_queued --> q_cancelled: "DELETE .../queue/:qid 或触发 Rewind"
    }
```

### 3.2 核心并发守卫与进程重启恢复

1. **数据库级单会话单活 Run 硬约束**：
   - `runs` 表建有局部唯一索引 `uq_runs_one_active_per_session ON runs (session_id) WHERE status IN ('running', 'waiting_for_user', 'waiting_for_peer')`。哪怕多个外部连接器回调、定时任务与桌面点击在同一毫秒并发唤醒同一会话，SQLite `BEGIN IMMEDIATE` 写锁与该局部唯一索引也会确保任意时刻最多只有 **1 条活跃 Run**，其余输入安全落入 `run_queue_items` 按 `(session_id, status, position ASC)` 保序排队。
2. **输入幂等与去重（`Idempotency-Key` + `run_queue_items.input_id`）**：
   - `POST /v1/sessions/{sid}/messages` 启用幂等中间件，且 `run_queue_items.input_id` 拥有 `UNIQUE` 约束、`session_nodes` 建有局部索引 `idx_session_nodes_session_input`；弱网超时重试同一条发送请求只会返回 `replayed: true`，绝不重复扣费跑两轮模型。
3. **会话级互斥锁与 Rewind 忙态硬拦截**：
   - `ForkSession`、`CompactSession`、`RewindSession` 与 `RestoreSession` 入口统一先获取 `s.scheduler.LockSession(sessionID)`，并在 `AssertNoActiveRun` 中校验当前会话无在途活跃 Run（若正在运行需先 `stop`，否则返 `409 common.resource_busy`），彻底杜绝流式写 `.v4.jsonl` 与分支指针回拨并发交错。
4. **控制面崩溃/重启后的孤儿 Run 收敛**：
   - `ello-server` 启动恢复阶段扫描所有残留 `running` 状态的孤儿记录，统一原子标记为 `interrupted`（若配置 `continue_threads_after_restart = true` 则按策略安排安全续跑，也可由前端横幅点击触发 `POST /v1/sessions/{sid}/resume` 并在需要时切换 `fallback_model`）。

---

## 4. 数据库结构与存储不变量

### 4.1 精确对齐 `00001_init.sql` 的实体关系图

```mermaid
erDiagram
    sessions {
        TEXT id PK "sess_* 前缀 ULID"
        TEXT session_kind "CHECK: home|project|btw|delegation|automation"
        TEXT bot_id FK "ON DELETE RESTRICT"
        TEXT project_id FK "ON DELETE SET NULL"
        TEXT worktree_id FK "ON DELETE SET NULL"
        TEXT harness_id "native | claude | codex | agy"
        TEXT harness_ref "外部引擎原生线程标识"
        INTEGER harness_ref_stale "0 | 1 (回退/切引擎后待重建)"
        TEXT parent_session_id FK "ON DELETE SET NULL"
        TEXT forked_from_session_id FK "ON DELETE SET NULL"
        TEXT forked_at_node_id "分叉锚点 node_id"
        INTEGER ephemeral "0 | 1"
        TEXT active_head_node_id "当前活跃分支头节点"
        INTEGER latest_seq "单调递增最新序号"
        INTEGER last_read_seq "已读水位"
        TEXT model_override "会话级模型覆盖"
        TEXT permission_mode_override "NULL|ask|accept_edits|smart_auto|full_access"
        INTEGER context_tokens "CHECK: >= 0"
        INTEGER context_window "CHECK: >= 0"
        TEXT context_breakdown_json "7 项窗口分解 JSON"
        INTEGER revision "乐观锁版本号"
    }

    session_nodes {
        TEXT node_id PK "nd_* 前缀 ULID"
        TEXT session_id FK "ON DELETE CASCADE"
        TEXT parent_node_id FK "ON DELETE SET NULL (构成 DAG)"
        INTEGER seq "UNIQUE(session_id, seq)"
        TEXT kind "10 种 v4 记录类型"
        TEXT role "user | assistant | system"
        TEXT run_id FK "ON DELETE SET NULL"
        TEXT input_id "幂等输入追踪键"
        TEXT git_checkpoint_ref "关联 Git 快照引用"
        INTEGER byte_offset "在 .v4.jsonl 中的起始字节偏移"
        INTEGER byte_length "单行 JSONL 字节长度"
        INTEGER token_estimate "离线 BPE 估算 Token 数"
        INTEGER is_on_active_branch "0 | 1 (回退后旧分支置 0)"
    }

    session_rewinds {
        TEXT rewind_id PK "rw_* 前缀 ULID"
        TEXT session_id FK "ON DELETE CASCADE"
        TEXT prev_head_node_id "回退前头节点"
        TEXT new_head_node_id "回退后头节点"
        TEXT prev_harness_ref "回退前外部引擎引用"
        INTEGER discarded_count "脱离活跃分支的节点数"
        TEXT prefill_text "回填输入框文本"
        TEXT git_checkpoint_ref "回退前工作树快照"
        TEXT restored_at "执行 Restore 恢复的时刻"
    }

    session_harness_threads {
        TEXT session_id PK,FK "ON DELETE CASCADE"
        TEXT harness_id PK "按引擎保存独立原生会话引用"
        TEXT native_ref "引擎线程 ID"
        TEXT synced_up_to_node_id "已同步到的节点水位"
    }

    runs {
        TEXT id PK "run_* 前缀 ULID"
        TEXT session_id FK "ON DELETE CASCADE (单活局部唯一索引)"
        TEXT bot_id FK "ON DELETE RESTRICT"
        TEXT harness_id "执行引擎"
        TEXT status "8 种运行状态"
        TEXT trigger_kind "8 种触发来源"
        TEXT trace_id "OTel TraceID"
        REAL cost_usd_est "估算美元成本"
    }

    run_queue_items {
        TEXT id PK "rq_* 前缀 ULID"
        TEXT session_id FK "ON DELETE CASCADE"
        TEXT delivery_mode "CHECK: auto | steer | queue"
        TEXT status "CHECK: queued|steering|injected|consumed|cancelled"
        TEXT input_id UK "全局唯一输入幂等键"
        INTEGER position "队列顺序号"
    }

    code_comments {
        TEXT id PK "cmt_* 前缀 ULID"
        TEXT session_id FK "ON DELETE CASCADE"
        TEXT project_id FK "ON DELETE CASCADE"
        TEXT worktree_id FK "ON DELETE CASCADE"
        TEXT file_path "相对工作树文件路径"
        INTEGER start_line "起始行"
        INTEGER end_line "结束行"
        TEXT side "CHECK: file | new | old"
        TEXT status "CHECK: open | sent | resolved"
    }

    sessions ||--o{ session_nodes : "session_id"
    sessions ||--o{ session_rewinds : "session_id"
    sessions ||--o{ session_harness_threads : "session_id"
    sessions ||--o{ runs : "session_id"
    sessions ||--o{ run_queue_items : "session_id"
    sessions ||--o{ code_comments : "session_id"
```

### 4.2 轨迹文件与索引不变量

1. **`.v4.jsonl` 追加只读与 `ReadAt` O(k) 随机定位不变量**：
   - 会话原始消息与工具大输出存放在 `$ELLO_HOME/sessions/<session_id>.v4.jsonl`（单行无嵌入换行紧凑 JSON，固定 `v = 4`，单条硬上限 `32 MiB`，共 10 种 `kind`：`session.created`、`item`、`run.started`、`run.ended`、`compaction`、`prune`、`session.updated`、`rewind.applied`、`rewind.restored`、`system.notice`）。
   - SQLite `session_nodes` 不重复存大文本，仅索引 `(session_id, is_on_active_branch, seq)` 及精确 `(byte_offset, byte_length)`。无论是正向 `after_seq`、反向翻历史 `before_seq`，还是一叠浮层跳转原话锚点时的居中切片 `around_seq`，服务端均先走 SQLite 复合索引查出目标 `k` 行偏移量，再调用 `(*os.File).ReadAt` 直接按字节偏移随机读取，哪怕会话累积了十万行记录也不会发生 O(N) 全文件扫描。
2. **会话临时沙箱目录**：每个会话拥有专属临时文件与内联 HTML 视觉产物目录 `$ELLO_HOME/sessions/<session_id>/scratch/`（公开文件路由映射为 `scratch_<session_id>` 只读虚拟根，`DELETE /v1/sessions/{sid}` 时随 `.v4.jsonl` 一并清理）。
3. **跨引擎切换水位记忆**：`session_harness_threads` 以 `(session_id, harness_id)` 为复合主键记录该会话在不同引擎下的原生线程引用与 `synced_up_to_node_id`，确保会话中途切换引擎或移交其他 Bot 时能精确识别哪些新增轮次需要补齐同步。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 HTTP 路由（`/v1/sessions*`）

| 方法与路径 | 允许角色 | Scope / 幂等 | 功能说明 |
| :--- | :--- | :--- | :--- |
| `GET /v1/sessions` / `POST /v1/sessions` | `local_admin`, `ui_client` | `api:read` / `api:write` | 多维游标分页查询会话列表 / 创建新会话（幂等）。 |
| `GET /v1/sessions/{sid}` | `local_admin`, `ui_client`, `agent_run` | `sessions:read` | 读取水合后的 `SessionView`（`agent_run` 仅允许读取自身所属会话）。 |
| `PATCH /v1/sessions/{sid}` / `DELETE /v1/sessions/{sid}` | `local_admin`, `ui_client` | `api:write`（幂等） | 乐观锁更新标题/置顶/静音/已读水位/会话级运行覆盖 / 停止运行并彻底删除会话。 |
| `GET /v1/sessions/{sid}/records` | `local_admin`, `ui_client` | `api:read` | 支持 `after_seq`、`before_seq` 与居中窗口 `around_seq`（配 `before_limit`/`after_limit`）读取 `.v4.jsonl` 记录。 |
| `POST /v1/sessions/{sid}/messages` | `local_admin`, `ui_client` | `api:write`（幂等） | 提交多模态用户输入与批注，返回 HTTP `202 Accepted`（`started`/`steered`/`queued`）。 |
| `GET /v1/sessions/{sid}/queue`<br>`PATCH` / `DELETE /v1/sessions/{sid}/queue/{qid}` | `local_admin`, `ui_client` | `api:read` / `api:write` | 查看排队消息、在出队前修改内容/模式或撤回排队项。 |
| `POST /v1/sessions/{sid}/queue/{qid}/promote` | `local_admin`, `ui_client` | `api:write`（幂等） | 提权插队（支持 `interrupt=true` 打断当前运行立即派发），返回真实 `promote_outcome`。 |
| `POST /v1/sessions/{sid}/stop`（别名 `POST /v1/sessions/{sid}/cancel`）<br>`POST /v1/sessions/{sid}/resume` | `local_admin`, `ui_client` | `api:write`（幂等） | 优雅终止当前活跃 Run / 从中断或失败处续跑（可选切换 `fallback_model`）。 |
| `POST /v1/sessions/{sid}/compact` | `local_admin`, `ui_client` | `api:write`（幂等） | 手动执行上下文压缩，返回 `tokens_before`、`tokens_after`、`saved_tokens` 与摘要预览。 |
| `POST /v1/sessions/{sid}/rewind`<br>`POST /v1/sessions/{sid}/restore` | `local_admin`, `ui_client` | `api:write`（幂等） | 非破坏性时光回退至指定节点之前（可选 `revert_files`） / 按 `rewind_id` 原子复原。 |
| `POST /v1/sessions/{sid}/fork`<br>`GET /v1/sessions/{sid}/branches` | `local_admin`, `ui_client` | `api:write` / `api:read` | 从头节点或任意历史节点分叉（含 `btw` 旁问） / 查询按分叉锚点分组的兄弟分支族谱。 |
| `POST /v1/sessions/{sid}/promote`<br>`POST /v1/sessions/{sid}/side-chats/{side_id}/merge-preview`<br>`POST /v1/sessions/{sid}/side-chats/{side_id}/merge` | `local_admin`, `ui_client` | `api:write`（幂等） | 将临时 `btw` 旁问转正为持久会话 / 蒸馏旁问结论预览并合并回父会话。 |
| `GET /v1/sessions/{sid}/prompt-preview` | `local_admin`, `ui_client` | `api:read` | 实时生成与运行态一致的脱敏 Host System Prompt 分层透视图（`PromptPreviewView`）。 |

### 5.2 Per-Session SSE 实时流（`GET /v1/sessions/{sid}/stream`）

- 仅接受 `ticket`（30s `session` 通道单次票据）与 `last_event_id` 两个 Query 参数（兼容 `Last-Event-ID` 请求头），单会话内存回放环容量 **`512` 帧**（全局最多追踪 `1,024` 个活跃会话），每 `15s` 发送 `: ping\n\n` 保活；游标被淘汰或慢消费者满队（`256`）时主动下发 `resync_required`（原因枚举：`cursor_evicted`、`cursor_ahead`、`invalid_cursor`、`slow_consumer`）。
- **全部 20 种规范 `EventType`**：`run.state`、`text.delta`、`thinking.delta`、`tool.started`、`tool.delta`、`tool.finished`、`approval.requested`、`approval.resolved`、`context.updated`、`subagent.started`、`subagent.progress`、`subagent.completed`、`queue.updated`、`browser.agent_cursor`、`browser.handoff_required`、`workbench.command`、`suggestion.generated`、`system.notice`、`error`、`resync_required`。

### 5.3 `ello session` CLI 契约（共 7 条可执行子命令）

```bash
# 查看当前会话详情（在 Agent 运行内可省略 session_id 自动读取当前会话）
ello session show
ello session list --bot developer --limit 20

# 创建新会话、发送消息、流式订阅输出与强停当前活跃运行
ello session new --bot developer --title '排查连接池慢查询'
ello session send sess_01JXYZ... --body '请先检查 WriterDB 慢事务告警阈值' --idempotency-key msg-001
ello session stream sess_01JXYZ...
ello session stop sess_01JXYZ...

# 查看当前会话派发出的全部子委派会话与待决状态
ello session delegations
```

- **语义退出码**：`0` 成功；`1` 运行被取消（`session.run_cancelled`）；`2` 上下文窗口溢出（`422 harness.context_overflow`）或参数非法；`3` `agent_run` 越权读取非自身会话；`4` 会话或节点不存在；`5` 存在活跃 Run 导致 Rewind/Compact 资源忙（`409 common.resource_busy`）；`6` 引擎停止状态未确认（`503 session.stop_unknown`）或模型暂时不可用（`503 harness.model_unavailable`）。

---

## 6. 关键工程取舍

### 6.1 `.v4.jsonl` 磁盘轨迹 + SQLite `session_nodes` 偏移索引 vs 全量对话大字段塞入 SQLite
- **备选路线**：把每轮对话正文、思考链与几十 KB 的工具标准输出全部作为 `TEXT`/`BLOB` 列直接写入 SQLite `session_nodes` 表。
- **当前取舍**：SQLite 只存几十字节一行的 DAG 拓扑元数据与 `(byte_offset, byte_length)`，真正的富文本与工具输出顺序追加写入独立 `<session_id>.v4.jsonl` 文件。由于全系统写事务共享单连接 `WriterDB (MaxOpenConns=1)`，如果把动辄数 MB 的工具输出塞进 SQLite B-Tree，会导致 WAL 文件剧烈膨胀并拖慢其他并发会话的状态更新（触发 `> 100ms` 慢事务告警）；分离存储既保住了控制库微秒级事务吞吐，又通过 `ReadAt` 实现了精确到单节点的 O(k) 随机分页与 `around_seq` 切片读取。

### 6.2 非破坏性 DAG 分支标记回退（`is_on_active_branch=0`）vs 物理截断删除历史记录
- **备选路线**：执行 Rewind 时直接在磁盘 `ftruncate` 截断 `.v4.jsonl` 并执行 `DELETE FROM session_nodes WHERE seq >= ?`。
- **当前取舍**：采用纯追加的 `rewind.applied` 控制记录加 `is_on_active_branch = 0` 软分支切换，同时在 `session_rewinds` 中完整保存回退前的头节点、引擎线程引用与 `preRewindGitRef`。工程实践中用户在回退重发后经常发现“刚才被删掉的那版方案其实有一半代码是对的”，非破坏性回退让 `POST .../restore` 一键后悔复原成为完全确定的原子操作，也为离线轨迹复盘保留了完整现场。

### 6.3 两阶段压缩（先 `prune` 工具输出再 9 段摘要）vs 一触顶就直接全量摘要替换
- **备选路线**：只要 Token 接近上下文阈值，立刻把全部历史对话丢给大模型压缩成一段自由文本摘要。
- **当前取舍**：优先执行不调模型的阶段一工具输出裁剪（保留最近 `40,000` tokens），仅在仍不够用时才进入阶段二固定 9 段式结构化 Checkpoint（包含明确记录已尝试过的死胡同 `Dead Ends` 与最近一次验证状态 `Last Verification State`）。长工程会话中 70% 以上的上下文膨胀来自早期 `grep`/`read`/测试日志输出，先裁剪大工具输出能省下大量摘要推理耗时与费用；而固定 9 段模板则防止了自由摘要漏掉“某方案刚试过行不通”，避免模型在压缩后反复重蹈覆辙。

### 6.4 `/btw` 旁问独立分叉 + 单节点蒸馏回注 vs 直接在主会话里插聊闲杂问题
- **备选路线**：用户在主会话跑大任务中途想查一个 API 用法时，直接往主会话发问，问完再手动删消息或听之任之。
- **当前取舍**：通过 `/btw` 在当前节点旁路分叉出 `ephemeral = 1` 的独立旁问分屏（`LiveSideQuestionPane`），支持单独临时切轻量快模型快问快答；若得出有用结论，经 `merge-preview` 提炼成单条精炼结论节点追加到主会话尾部。这样既完全不污染主会话几万 Token 的前缀 KV Cache（不会因为中间插了几轮无关问答导致后续每轮推理缓存全失效），又把最终有价值的决策干净利落地带回了主线。
