# 会话生命周期、多模态输入、上下文透视与时光倒流规范

## 1. 业务背景与概念边界

会话是人类与专职 Bot 交互的核心执行单元。工程实践中既需要稳定的常驻主对话（`Home`），也需要隔离工作树的话题会话（`Project`）、跨 Bot 派发会话（`Delegation`）、自动化会话（`Workflow`）以及不打乱主线的右分屏临时探讨（`btw`）；同时必须确保粘贴截图、代码批注、旁路合并结论、跨 Bot 交接包、上下文压缩（`/compact`）与时光倒流（`Rewind`）在 Native、Claude Code、Codex 与 Antigravity 四个引擎上全部真实生效。

在存储与跨引擎一致性上，本规范确立两项核心边界：
- **双存储协同与四引擎真实送达**：`ello.db` 维护会话元数据、DAG 节点索引与运行队列，`$ELLO_HOME/sessions/<sid>.v4.jsonl` 追加存储完整正文与分支检查点；一切多模态图片、批注芯片、`btw` 合并结论与交接包均必须编译进模型真实输入载荷，严禁只写前端气泡或被引擎跳过的空通知。
- **时光倒流的作用域诚实边界**：`Rewind` 通过回拨会话 DAG 头指针与可选 Git 检查点还原「当前会话上下文 + 工作区磁盘文件」，**明确不回滚已派发给其他 Bot 的邮件/Swarm 任务或已落库的工作项**。

**功能范围**：
- **本次覆盖**：4 类正式会话与右分屏 `btw` 分叉/晋升/合并持久化、长汇报自然分段与 `N updates` 四域统一活动流（`session.activity`）、低干扰 `Needs you` 4 态单行提示与运行中底部 `34px` 锚条、跨 Bot 会话移交（`Handover`）真实注入、多模态图片/代码与网页批注/引用芯片传输（删除空表 `page_annotations` 与空壳 `ultracode`）、`run_queue_items` 诚实队列与 `⇧⌘↩` 打断发送、`ChangedFilesCard` 与隔离沙箱 `ElloVisualCard`、`PromptContextTab` 6 层透视、`/compact` 真实上下文压缩、以及四引擎一致的 `Rewind / Restore`。
- **明确不做**：多 Bot 同房间群聊、同一会话中途原地切换底层执行引擎（跨引擎统一走 `Handover`）、回撤外部系统副作用。

---

## 2. 界面布局与交互主链路

### 2.1 四类会话、多模态输入框、运行队列与对话流

![项目话题会话实景：展开的工具过程时间线、Markdown 结构化结论、底部多控件输入栏与上下文 Token 占用弹层](./assets/p05-session-transcript-and-composer.png)

1. **四类正式会话与右分屏 `btw` 旁路探讨**：
   - **`Home`（常驻主会话）**：每个 Bot 唯一置顶、不可删除或归档，仅支持轮换重置。
   - **`Project`（话题会话）**：关联指定项目与 `Worktree`，按标签页打开状态动态进出左侧栏。
   - **`Delegation`（跨 Bot 委派会话）**：顶栏展示 `ChildHeader` 溯源发起方会话，底部保留完整独立输入框，人类可直接插话追问、打断或排队。
   - **`Workflow`（自动化运行会话）**：记录定时或事件触发的执行全过程，失败时原位渲染错误卡与一键重试按钮。
   - **`btw` 旁路分叉（`ForkThreadTab`）**：从任意消息节点或 `/btw` 在右分屏开启（`ephemeral = 1`），未发首条消息前拥有独立草稿配置域（改模型/权限不污染主会话），刷新页面后从服务端 `side_chats` 无损恢复；顶部支持一键**「晋升为正式会话」**或**「合并结论回主线」**（可选摘要 / 末尾原文 / 自定义结论，合并卡片持久落盘并真实注入主线下一轮模型输入）。
2. **多模态输入框（`SessionComposer`）与运行中队列条（`ComposerQueueBar`）**：
   - 支持粘贴/拖拽图片（`input_image`）、`@` 引用（Bot 纯名 / 项目文件 / 历史会话）、`/` 技能与直达命令（`/compact`、`/btw`、`/terminal`、`/soul`）、消息回复引用、主区代码选区/行级批注芯片（封装为 `parts` 中的 `code_comment_batch`）以及内置浏览器圈选截图草稿。
   - 底栏放置工作树分支选择器、模型与思考强度选择器（仅在引擎模型真实支持时显示 `fast` 开关，彻底移除无后端语义的 `ultracode`）、会话级权限覆盖触发器与右下角 `ContextPopover` 占用环。
   - **诚实队列与打断发送（`ComposerQueueBar` + `⇧⌘↩`）**：当会话正在运行时，新消息按当前模式进入 **`queue`（排队等待本轮结束）** 或 **`steer`（即时转向注入当前轮）**；输入框上方浮出 `ComposerQueueBar`，并按引擎真实能力 `supportsLiveSteer` 诚实区分行为：
     - 支持运行中热注入时，队首操作区显示「立即发送（`⇧⌘↩`）」并将消息热注入当前运行；
     - 不支持运行中热注入的引擎诚实切换为 **「打断并立即发送（`⇧⌘↩`）」**（调用 `POST /v1/sessions/:sid/queue/:qid/promote` 并传 `interrupt: true`，中断当前运行轮次后立刻发出队首消息）；
     - 队列超过 1 条时，非队首项提供「置顶优先」按钮调整执行顺序，并支持 `⌥↑` 撤回末条排队消息回填原输入框重新编辑（完整保留引用与附件）。
3. **长汇报自然分段、`N updates` 统一活动流与低干扰 `Needs you` 锚条**：
   - **长汇报自然分段**：无论是正在流式输出的 `liveDraft` 还是已落盘的历史回合，均复用同一套分段构建器（`segmentDraftItems`），将实质 Markdown 汇报正文与穿插其中的工具过程时间线按时间顺序自然交错呈现，避免整轮长报告被压缩在最后才一次性跳出或与过程块错位。
   - **`N updates` 统一活动流（`SessionActivityRow`）**：多智能体邮件（`mail`）、Swarm 并行派发（`swarm`）、工作项状态迁移（`work_item`）与 GitHub `watch-pr` 盯单生命周期（`watch`）四大领域变更，统一由控制面写入 `system.notice`（`code = "session.activity"`），在对话流中聚合渲染为紧凑的 `N updates` 折叠活动流（尾部直显最新一条事件单行摘要，点击展开全量时间线并支持跳转对应工作项或委派会话）；同轮中用于触发这些操作的底层 `ello items/mail/swarm/github` Bash 工具调用自动并入折叠过程组，避免同一动作重复刷屏。
   - **低干扰 `Needs you` 4 态与运行中底部 `34px` 锚条**：对话流内的 `NeedsYouInlinePrompt` 严格区分为 4 种语义状态——`pending`（`36–38px` 中性轻底整行可点按钮，左 `7px` 暖琥珀实心圆点 + 暖琥珀粗体 `Needs you` + 单行截断标题 + 右 `↗`）、`answered`（`32–34px` 安静中性单行 `✓ 已答复 · <标题> → <答案>`）、`superseded`（无框单行折叠条 `▸ N 条旧提问已被取代`）与 `voided`（无框极弱单行 `⊘ 已作废 · <标题>`）。仅在**会话运行中**（`running` / `waiting_for_peer` / `queued`）且存在未答提问时，Composer 顶部（`ComposerQueueBar` 上方）才停靠固定高度 **`34px`** 的纯中性底（`bg-card` + `border-b`，零大面积琥珀铺底）底部锚条，一键跳至右栏 `ItemDetailView` 拍板；会话空闲完结后锚条自动撤除，提示直接留在回合尾部卡片，二者互斥不重复占位。
   - **三级折叠、当轮变更卡与时光倒流**：支持「完整过程 / 折叠成功工具 / 极简阅读」三级视图，**工具报错、运行失败卡、内联待审批卡与 `SOUL.md` Diff 审批卡在任何折叠档位下均强制展开可见**；单条消息渲染异常由局部错误边界隔离，不白屏整条会话。每轮运行结束写入当轮真实改动文件统计，渲染可展开内联 Diff 的 `ChangedFilesCard`；生成的交互式图表在无同源权限沙箱 `ElloVisualCard` 内渲染并提供「在右分屏打开 ↗」。悬停任意历史用户消息点击「时光倒流」，在 `RewindDialog` 中选择「仅回退对话」或「同时还原工作区磁盘文件」（弹窗明示外部引擎摘要续接机制及不撤销跨 Bot 任务/工作项边界）；确认后原消息回填输入框，会话顶部挂载 `RewindRestoreBanner` 支持一键撤销倒流。

### 2.2 `PromptContextTab` 6 层系统提示词与上下文实时透视

![双分屏实时提示词透视：左为活跃对话，中右分屏为 6 层宿主系统提示词组装详情与分类 Token 占比，右栏为记忆与 SOUL 管理](./assets/p05-prompt-context-tab.png)

1. **双入口联动打开右分屏标签**：
   - 点击输入框右下角 `ContextPopover` 内的「透视完整提示词」或右侧检查器 `记忆 → SOUL.md` 顶部的「预览提示词」，在当前 Bot 空间右分屏幂等打开/聚焦 `PromptContextTab`（尚未创建会话时自动走 Bot 级首轮预拼装预览）。
2. **6 层透明拆解与就地编辑同步**：
   - 顶栏展示实际注入通道标签（原生系统提示词通道，或 Antigravity 降级时的 `<ello_host_context>` 首轮包裹态）、总上下文占用进度条（区分系统提示词、工具定义与历史消息三段占比，并明确标注各层**静态估算 Token** 与最近一轮模型回报的**实测 Token**）及手动 `/compact` 按钮。
   - 下方按实际拼装顺序折叠展示 6 层宿主指令（全程经 `SecretRedactor` 自动脱敏）：**① 宿主环境 → ② 官方技能（`skills/ello`） → ③ 全局规则（`$ELLO_HOME/RULES.md`） → ④ `SOUL.md` 角色设定 → ⑤ `MEMORY.md` 记忆索引 → ⑥ 行为规范**（另附首轮一次性引导预览）；其中全局规则（`RULES.md`）与 `SOUL.md` 层支持就地编辑并按强 ETag 保存（保存后与右侧栏 `SoulCard` 实时双向刷新），而 **`MEMORY.md` 为系统自动维护的只读索引，在透视页内仅提供只读预览，不可直接手写保存覆盖**（单篇主题记忆前往右侧栏「记忆」页查看或编辑）。

---

## 3. 状态流转与端到端调用时序

### 3.1 会话运行、排队转向、压缩与非破坏性时光倒流状态机

```mermaid
stateDiagram-v2
    [*] --> idle: 新建 Home / Project / Delegation / btw 会话

    idle --> running: 发送消息 / 收到交接包 / 消费队首排队项 (记录 GitCheckpoint)
    running --> running: steer 模式消息在工具边界即时并入当前回合
    running --> running_queued: queue 模式发消息写入 run_queue_items (status=queued)
    running_queued --> running: 当前回合完成，自动弹出 position 最小项开启下一轮

    running --> waiting_for_user: 触发 L2 工具审批或同步 ello ask --wait
    running --> waiting_for_peer: 触发同步 ello mail ask --wait
    waiting_for_user --> running: 人类批准/作答，原位恢复运行
    waiting_for_peer --> running: 协作 Bot 回复或等待超时

    running --> idle: run.ended (落盘实测 usage 与 changed_files)
    running --> failed_idle: 运行异常或崩溃中断 (原位渲染失败卡，支持一键 resume)
    failed_idle --> running: 点击重试或发送新消息

    idle --> compacting: 执行 /compact 或点击压缩上下文
    compacting --> idle: 写入 compaction 摘要节点并同步外部引擎压缩态

    idle --> rewound_idle: POST /rewind (回拨 active_head_node_id, 可选还原 GitCheckpoint, 挂恢复横幅)
    rewound_idle --> idle: POST /restore 一键撤销倒流 / 或发送新消息开启新活跃分支
```

### 3.2 四引擎一致的时光倒流（`Rewind`）与外部线程续接时序

```mermaid
sequenceDiagram
    participant UI as Electron UI (RewindDialog)
    participant Server as ello-server (Session DAG & GitCheckpoint)
    participant DB as SQLite WriteTx + .v4.jsonl
    participant Harness as 四引擎适配器 (Native / Codex / Claude / AGY)

    UI->>Server: POST /v1/sessions/:sid/rewind (before_node_id, revert_files)
    Server->>Server: 校验无活跃 Run；若 revert_files=true 先校验并还原目标节点 GitCheckpoint
    Server->>DB: WriteTx：被回拨分支置 is_on_active_branch=0 + 回拨 active_head_node_id + 插入 session_rewinds + 作废区间内 pending inbox(发 Outbox 并唤醒 waiter) + 清空残留队列 + 重算 context_tokens

    alt Codex 引擎 (支持原生节点回退)
        Server->>Harness: 调用 Codex app-server thread/rollback RPC 精确裁剪远端线程上下文
    else Claude Code / Antigravity 引擎 (无原生任意节点回退 RPC)
        Server->>DB: 标记 sessions.harness_ref_stale = 1，预编译倒流点前活跃分支的结构化历史摘要
    else Native 自研引擎
        Note over Server,Harness: 下一轮直接按新 active_head_node_id 链精确回放 .v4.jsonl
    end

    Server-->>UI: 返回 rewind_id、prefill_text/segments/attachments 与恢复横幅元数据
    UI->>UI: 原消息与附件芯片回填输入框，顶部展示 RewindRestoreBanner

    Note over UI,Harness: 用户修改消息后重新发送下一轮 (Claude / AGY 路径)
    UI->>Server: POST /v1/sessions/:sid/messages
    Server->>Harness: 检测到 harness_ref_stale=1 -> 新建外部引擎线程并在首轮自动注入「倒流点前历史对话摘要」+ 本轮新消息
    Harness-->>DB: 绑定新 native_ref 并清除 harness_ref_stale，无缝衔接前文继续执行
```

---

## 4. 核心领域模型与字段关系

### 4.1 会话 DAG、引擎线程同步、运行队列与时光倒流模型

```mermaid
erDiagram
    SESSIONS ||--o{ SESSION_NODES : "1:N 消息与事件 DAG 节点"
    SESSIONS ||--o{ SESSION_REWINDS : "1:N 非破坏性倒流记录"
    SESSIONS ||--o{ SESSION_HARNESS_THREADS : "1:N 外部引擎原生线程位点"
    SESSIONS ||--o{ RUNS : "1:N 执行轮次"
    SESSIONS ||--o{ RUN_QUEUE_ITEMS : "1:N 运行期排队与转向输入"
    SESSIONS ||--o{ CODE_COMMENTS : "1:N 待发送行级代码批注"

    SESSIONS {
        string id PK "sess_* 前缀唯一标识"
        string session_kind "home | project | btw | delegation | workflow"
        string bot_id FK
        string project_id FK
        string worktree_id FK
        string harness_id "native | claude | codex | agy"
        string harness_ref "当前外部引擎线程 ID"
        bool harness_ref_stale "倒流/合并/压缩后需重建或注入增量"
        string parent_session_id FK "委派父会话 ID"
        string forked_from_session_id FK "btw 分叉源主会话 ID"
        bool ephemeral "1 表示未晋升的 btw 旁路会话"
        string active_head_node_id "当前活跃分支头节点 ID"
        int context_tokens "最新实测或压缩后上下文 Token"
        int context_window "当前模型上下文窗口上限"
    }
    SESSION_NODES {
        string node_id PK
        string session_id FK
        string parent_node_id "DAG 父节点 ID"
        int seq "单会话严格单调递增序号"
        string kind "item | compaction | system_notice | ..."
        string git_checkpoint_ref "当轮执行前 Git 快照引用"
        bool has_images "是否携带 input_image 多模态图片"
        bool is_on_active_branch "1=当前生效分支, 0=已被倒流折叠的历史分支"
    }
    SESSION_REWINDS {
        string rewind_id PK
        string session_id FK
        string prev_head_node_id "倒流前头节点 (用于一键 restore)"
        string new_head_node_id "倒流后头节点"
        string prev_harness_ref "倒流前外部线程引用"
        int discarded_count "折叠退出的节点数量"
        string restored_at "非空表示已撤销恢复"
    }
    RUN_QUEUE_ITEMS {
        string id PK
        string session_id FK
        string delivery_mode "auto | steer | queue"
        string status "queued | steering | injected | consumed | cancelled"
        string input_id UK "客户端幂等键"
        json payload_json "完整多模态 parts + segments + reply_to_node_id"
        int position "队列顺序号"
    }
```

### 4.2 四引擎多模态、压缩与时光倒流行为对齐矩阵

| 能力维度 | Native（自研 `pkg/agent`） | Codex（`app-server`） | Claude Code | Antigravity（`agy acp`） |
| :--- | :--- | :--- | :--- | :--- |
| **粘贴图片与截图批注** | 原生多模态 `ImagePart` 直传 OpenAI / Anthropic / Gemini SDK | 落盘受管会话附件目录并作为原生图片输入块传入 `turn/start` | 编码为标准流式 `image` content block 送入子进程 stdin | 通过 ACP 多模态资源附件块传递 |
| **`btw` 合并与 `Handover` 交接包** | 写入持久节点并在历史加载器中显式纳入上下文 | 作为系统增量上下文块随下一轮输入显式注入 | 作为结构化 `<context_update>` 前置注入下一轮输入 | 作为结构化上下文块前置注入下一轮输入 |
| **手动压缩 `/compact`** | 生成 LLM 压缩摘要写入 `compaction` 节点，后续轮次从最新检查点截断回放 | 调用原生 `thread/compact` 并同步压缩后 Token | 透传原生 `/compact` 或重建摘要锚点线程 | 重建线程并注入控制面生成的结构化压缩摘要 |
| **时光倒流 `Rewind`** | 回拨 `active_head_node_id`，下一轮仅回放活跃分支节点 | 发送原生 `thread/rollback` RPC 同步回退远端线程 | 置 `harness_ref_stale=1`，下一轮新线程自动注入倒流点前历史摘要 | 置 `harness_ref_stale=1`，下一轮新线程自动注入倒流点前历史摘要 |

### 4.3 核心领域不变量

1. **单会话单活运行不变量**：由部分唯一索引 `uq_runs_one_active_per_session (session_id) WHERE status IN ('running', 'waiting_for_user', 'waiting_for_peer')` 强制保证同一会话任意时刻最多只有 1 个活跃运行，运行期间的新输入必须经 `run_queue_items` 有序排队或转向。
2. **多模态与批注零静默丢弃不变量**：前端提交的每一张 `input_image`、每一组 `code_comment_batch`（`comment_ids`）与引用片段，必须全部进入引擎模型的实际请求载荷；若目标模型明确不支持图片输入，必须在发送前或运行首帧显式返回不支持提示，严禁静默剥离图片仅发纯文本。
3. **追加式日志非破坏性回退不变量**：`Rewind` 与 `/compact` 绝不物理截断或覆写 `.v4.jsonl` 已有字节，仅追加新控制记录并更新 SQLite `session_nodes.is_on_active_branch` 与 `active_head_node_id`，确保崩溃对账可追溯且 `Restore` 可在单事务内无损还原原分支。
4. **旁路探讨并发合并安全不变量**：`MergeSideChat` 必须同时获取主会话与 `btw` 子会话锁，并在 `btw` 仍处于活跃运行时返回 `409 RUN_ACTIVE` 拒绝合并，防止半截流式输出污染主会话上下文。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口

- **会话创建、消息多模态入站与运行队列**：
  - `GET /v1/sessions` / `POST /v1/sessions` / `GET /v1/sessions/:sid` / `PATCH /v1/sessions/:sid` / `DELETE /v1/sessions/:sid`。
  - `POST /v1/sessions/:sid/messages`：携带 `Idempotency-Key` 头与 `{ segments, parts, delivery_mode?: "auto" | "queue" | "steer", reply_to_node_id? }`（行级代码批注通过 `parts` 数组内的 `{ type: "code_comment_batch", comment_ids: string[] }` 提交，无顶层 `code_comment_ids` 字段），返回 `disposition`（`started` / `queued` / `steered`）。
  - `GET /v1/sessions/:sid/queue` / `PATCH /v1/sessions/:sid/queue/:qid` / `POST /v1/sessions/:sid/queue/:qid/promote`（可选传 `{ interrupt?: boolean }`：非热注入引擎传 `interrupt: true` 打断当前运行轮次并立即启动队首项，未传则置顶或热注入）/ `DELETE /v1/sessions/:sid/queue/:qid`。
  - `POST /v1/sessions/:sid/stop` / `POST /v1/sessions/:sid/cancel` / `POST /v1/sessions/:sid/resume`。
- **分叉合并、跨 Bot 移交、提示词透视、压缩与时光倒流**：
  - `POST /v1/sessions/:sid/fork`（创建 `btw` 或分支会话）、`POST /v1/sessions/:sid/promote`（`btw` 晋升正式会话）、`POST /v1/sessions/:sid/side-chats/:side_id/merge`（合并结论回主会话）。
  - `POST /v1/sessions/:sid/handover`：请求 `{ target_bot_id, instruction?: string, harness_policy?: "keep_current" | "switch_on_next_turn" | "fork_new_session", handoff_strategy?: "latest_status" | "recent_turns" | "full_transcript", transfer_worktree?: boolean, auto_start_run?: boolean, expected_revision?: number }`，响应 `HandoverSessionView` 返回实际执行的 `mode`、目标 `session` 与 `handoff_summary`。
  - `GET /v1/bots/:bot_id/prompt-preview` / `GET /v1/sessions/:sid/prompt-preview`：返回 6 层系统提示词原文、注入通道模式与分层 Token 分布。
  - `POST /v1/sessions/:sid/compact`：触发真实上下文压缩并返回 `{ compacted, tokens_before, tokens_after, saved_tokens, checkpoint_node_id }`。
  - `POST /v1/sessions/:sid/rewind` / `POST /v1/sessions/:sid/restore` / `GET /v1/sessions/:sid/records`。

### 5.2 Internal Agent Bridge 与实时 SSE 流

- **Internal Bridge**：`GET /internal/v1/whoami`、`GET /internal/v1/session`（供运行中 Agent 自省当前 `bot_id`、`session_id`、`session_kind`、`worktree_id` 与权限档位）。
- **Per-Session SSE（`GET /v1/sessions/:sid/stream?ticket=<stk>`）**：实时推送 `run.state`、`text.delta`、`thinking.delta`、`tool.started`、`tool.delta`、`tool.finished`、`approval.requested`、`approval.resolved`、`context.updated`、`subagent.started / subagent.progress / subagent.completed`、`queue.updated`、`browser.agent_cursor / browser.handoff_required`、`workbench.command`、`suggestion.generated`、`system.notice`（含 `session.activity` 四域统一活动事件、`bot.soul_proposal`、`bot.create_offer.resolved` 与 `side_chat.merged` 等通知码）、`error` 与 `resync_required`（注：`run.started`、`run.ended` 与 `compaction` 为 `.v4.jsonl` 持久记录 `kind`，非 SSE 事件名）。

### 5.3 `ello` CLI 契约

```bash
# 1. 运行期 Agent 自省（Internal Bridge）
ello whoami [--json|--text]
ello session show [<session_id>] [--json|--text]

# 2. 终端用户会话管理、发送、队列控制、提示词透视、压缩与时光倒流（Public API）
ello session list [--bot <bot>] [--kind home|project|delegation|workflow] [--unread-only] [--json|--text]
ello session create --bot <bot> [--title '...'] [--project <proj>] [--worktree <wt>] [--json|--text]
ello session send <session_id> --text '...' [--image ./err.png] [--queue|--steer] [--json|--text]
ello session queue list <session_id> [--json|--text]
ello session queue promote <session_id> <queue_item_id>
ello session queue rm <session_id> <queue_item_id>
ello session stop <session_id>
ello session handover <session_id> --to <target_bot> [--harness-policy keep_current|switch_on_next_turn|fork_new_session] [--strategy latest_status|recent_turns|full_transcript] [--instruction '...']
ello session prompt-preview [<session_id>|--bot <bot>] [--json|--text]
ello session compact <session_id> [--instructions '...'] [--json|--text]
ello session history <session_id> [--limit 50] [--json|--text]
ello session rewind <session_id> --before <node_id> [--revert-files] [--json|--text]
ello session restore <session_id> --rewind <rewind_id>
```

---

## 6. 关键设计取舍

1. **禁止同一会话原地切换底层执行引擎，跨引擎统一走 `Handover`**：四大引擎的工具协议、推理块签名与原生线程存储互不兼容，强行在原会话半途换引擎极易引发工具配对断裂或隐式丢历史；显式执行 `Handover` 生成结构化交接包并开启目标 Bot/引擎新会话，上下文交接清晰可审计。
2. **网页圈选批注采用轻量内存草稿随消息截图直发，删除 `page_annotations` 空表**：网页 DOM 动态变化极快，把未发送的网页坐标持久化进 SQLite 既无跨天保留价值又增加了无用的双端同步负担；与消息草稿生命周期绑定并在发出瞬间固化为高分辨率标注截图送入多模态输入，实现最轻、模型识别最准。
3. **Claude / Antigravity 时光倒流后自动注入「倒流点前历史摘要」，而非清空全部前文**：这两个外部 CLI 协议不支持按任意中间节点回退原生线程，若简单丢弃 `harness_ref` 重开空白线程会导致用户在第 20 轮倒流回第 18 轮时瞬间失忆前 17 轮全部背景；由控制面从 `.v4.jsonl` 提取前 17 轮结构化摘要自动垫入新线程首轮，在诚实告知用户的前提下最大限度保留长对话连续性。
