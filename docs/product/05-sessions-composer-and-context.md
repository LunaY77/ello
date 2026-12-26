# 会话生命周期、分屏工作台、旁问委派与上下文透视规范

## 1. 业务背景与概念边界

会话是人类与专职 Bot 交互的核心执行单元。工程实践中既需要稳定的常驻主对话（`Home`），也需要绑定工作树的话题会话（`Project`）、跨 Bot 委派会话（`Delegation`）、自动化会话（`Automation`），以及在主线运行期间随时发起的 `/btw` 旁问与多队友并行委派围观；同时需要把代码阅读、真 PTY 终端、内置浏览器与 6 层系统提示词透视收纳进每个会话独立的 1–4 格分屏工作台，并保证多模态输入、上下文压缩（`/compact`）与时光倒流（`Rewind`）在 Native、Claude Code、Codex 与 Antigravity 四引擎上一致生效。

在存储与跨引擎一致性上，本规范确立三项核心边界：
- **双存储协同与四引擎真实送达**：`ello.db` 维护会话元数据、DAG 节点索引与运行队列，`$ELLO_HOME/sessions/<sid>.v4.jsonl` 追加存储完整正文与分支检查点；多模态图片、行级代码批注（`code_comment_batch`）、网页圈选截图、`/btw` 合并结论与交接包全部进入模型真实输入载荷。
- **每会话独立二叉树分屏工作台 + 恒定 Portal 保活**：每个会话维护独立的 1–4 格分屏布局，所有工具与会话标签通过顶层恒定 `tabId` Portal 投射到对应格位，拖拽拆格、合格与调宽均不重建 PTY、代码滚动位点或浏览器会话。
- **时光倒流的作用域诚实边界**：`Rewind` 通过回拨会话 DAG 头指针与可选 Git 检查点还原「当前会话上下文 + 工作区磁盘文件」，**不回滚已派发给其他 Bot 的邮件/Swarm 任务或已落库的工作项**。

**功能范围**：
- **当前覆盖**：4 类正式会话、每会话 1–4 格二叉树分屏工作台（`SessionWorkbench` + `SplitWorkbenchCanvas`，含受保护主会话叶节点、代码/真 PTY 终端关闭确认与后台进程胶囊、内置浏览器与 Electron 冻结帧）、纯净多模态 `SessionComposer` 与诚实排队转向、运行中 `/btw` 旁问（`LiveSideQuestionPane` + `SideQuestionFoldRow` + 真实 `inb_*` 命令审批）、主会话实时委派过程感知（`LiveDelegationPill` + `LiveDelegationPopover` + Global SSE `run.activity` + 右侧分屏 `LiveDelegationPeekPane` 单流围观与直接纠偏）、会话顶部 `SessionTasksBar` / 滚离决策胶囊与原位 `InSessionDecisionCard`、`PromptContextTab` 6 层透视、`/compact`、跨 Bot `Handover` 以及四引擎一致的 `Rewind / Restore`。
- **明确边界**：不支持多 Bot 同房间群聊、不支持同一会话中途原地切换底层执行引擎（跨引擎统一走 `Handover`）、不回撤外部系统副作用。

---

## 2. 界面布局与交互主链路

### 2.1 每会话二叉树分屏工作台、纯净多模态输入器与实时过程感知

![项目话题会话实景：主对话内呈现自然分段汇报、展开的工具过程时间线与会话内决策卡，底部为纯净多模态输入器与悬停共存的委派活态胶囊和上下文 Token 占用环](./assets/p05-session-transcript-and-composer.png)

1. **每会话 1–4 格二叉树分屏工作台（`SessionWorkbench` + `SplitWorkbenchCanvas`）**：
   - **单会话极简态与主会话保护**：当会话仅打开主对话单格时，完全隐藏标签头获得纯净阅读空间；一旦从顶栏 `SessionTopBarActions` 或对话内引用打开代码（`CodeBrowserPanel` / `MarkdownRichPreview`）、真 PTY 终端（`TerminalTab`）、内置浏览器（`BrowserTab`）、`/btw` 旁问（`LiveSideQuestionPane`）、委派围观（`LiveDelegationPeekPane`）、提示词透视（`PromptContextTab`）或对照会话，画布平滑分裂为 2–4 格（拖拽标签至四边真实让位拆格、拖至中心合格，超出 4 格上限或 `< 320×200px` 最小尺寸时即时显示拒绝反馈）。受保护主会话叶节点永不渲染关闭钮，按下 `⌘W`（Win/Linux `Ctrl+W`）绝不误关主会话。
   - **恒定 Portal 保活与响应式退让**：每个 `tabId` 在画布顶层拥有唯一稳定 DOM 宿主节点并经 React Portal 投射至当前槽位，拖拽重组分屏或切换聚焦格零重建；分割线支持 `0ms` 贴手拖拽与双击 `220ms` 复位 `50/50`，格头双击或点按钮可单格最大化/还原；`960px`（`compact`）自动临时收拢至最多 2 格而不破坏底层 3–4 格原布局树，拉回 `1280px` 完整还原；`720px`（`narrow`）旁栏转为可收起浮层。
   - **活跃终端关闭确认与内置浏览器冻结帧**：点击终端标签 `×` 或按 `⌘W` 关闭含运行中前台进程、监听端口或租约的终端时，弹出 `PendingCloseTerminalDialog` 让用户选择 **「仅关闭视图（后台保活）」**（转入顶栏后台进程胶囊，可随时一键重新聚焦或停止）或 **「终止进程并关闭」**；内置 `BrowserTab` 在侧栏动画或浮层遮挡期间经 Electron `browserCaptureFreezeFrame` IPC 展示瞬时静态冻结帧，避免原生 `WebContentsView` 闪烁穿模。
2. **纯净多模态输入器（`SessionComposer`）与诚实队列条（`ComposerQueueBar`）**：
   - 支持粘贴/拖拽图片（`input_image`）、内联 `@` 提及（Bot 纯名 / 项目文件 / 历史会话）、`/` 命令与 `$` 技能原子块单键整删、回复引用、行级代码批注芯片（封装为 `parts` 内 `code_comment_batch`）与内置浏览器圈选截图草稿（`BrowserCommentsBar`）。
   - 底栏配置工作目录/分支切换器（`ComposerFooterBar`）、模型与推理深度选择器（`ModelPickerPopover`，仅当前模型支持时露出 `fast` 开关）、会话级权限覆盖触发器（`PermissionPopover`）与右下角双态精确整型 `ContextPopover` 进度环（`< 90%` 中性灰、`90%–94%` 暖琥珀、`>= 95%` 红）。
   - **诚实队列与打断发送**：会话运行期间按引擎真实能力 `supportsLiveSteer` 区分交互——支持运行中热注入时提供「插队 Steer | 排队 Queue」切换与 `⇧⌘↩` 立即热注入；不支持热注入的引擎诚实呈现只读「排队（下一轮发送）」，并通过 `⇧⌘↩` 调用 `POST /v1/sessions/:sid/queue/:qid/promote`（`interrupt: true`）中断当前轮次立即发出队首项；支持 `⌥↑`（Win/Linux `Alt+↑`）取回末条排队消息回填编辑。
   - **纯净边界**：会话内决策卡（`InSessionDecisionCard`）永远留在对话流内而不塞入 `SessionComposer` 外框；顶部 `SessionTasksBar` 仅在当前会话关联工作项时按需出现（最多铺出 3 个未完成胶囊 + 「还有 N 个」+「已完成 N」弹出清单）。
3. **运行中 `/btw` 旁问（`LiveSideQuestionPane` + `SideQuestionFoldRow`）**：
   - 在主会话运行或空闲时随时通过 `/btw <问题>` 或消息分叉在右分屏开启 `--paper-inset` 独立旁问面板（`POST /v1/sessions/:sid/fork`，`mode: 'btw'`），拥有独立 SSE 流（`GET /v1/sessions/:side_id/stream`）与底部轻输入条。
   - **真实 `inb_*` 命令审批**：旁问流收到 `approval.requested` 时严格消费后端携带的权威 `inbox_item_id`、`args_hash` 与 `revision` 并立即失效 `['inbox']` 缓存，在旁问内就地允许/拒绝；复开运行中旁问（`has_active_run = true`）时自动重新附着实时流并补拉挂起审批，绝不卡死在「回复中」。
   - **三种清晰去处与原会话折叠行**：顶栏单行提供 **「转成会话」**（`POST /v1/sessions/:side_id/promote`）、**「带回结论」**（`POST /v1/sessions/:sid/side-chats/:side_id/merge`，遇到运行中或 `409` / `SESSION_BUSY` 冲突时禁用并以自然语言提示原因）与关闭；原会话对话流内保留轻量 **`SideQuestionFoldRow`**（未带回时单行可点复开；已带回时展开为带细边框的结论摘要轻卡，支持折起与再打开）。
4. **主会话实时委派过程感知（`LiveDelegationPill` + `LiveDelegationPopover` + `LiveDelegationPeekPane`）**：
   - **底部活态脉搏胶囊（`LiveDelegationPill`）**：锚定于纯净 Composer 正上方 `8px`，与 `ScrolledAwayDecisionPill` 水平单行并排居中共存（宽度 `< 520px` 自动收短次要文案不折行）；无委派时彻底隐藏，全部完成后收敛为安静绿勾胶囊；支持点击或 **`⌥⇧D`（Win/Linux `Alt+Shift+D`）** 展开/收起。
   - **上弹协作者清单（`LiveDelegationPopover`）**：最大宽 `600px`、列表区 `max-h-[340px]` 内部纵滚，实时展示所有关联委派队友头像、纯名、任务标题、当前执行动词（由 Global SSE **`run.activity`** 纯内存节流流即时刷新）、耗时、分支与子 Worker 数；`needs_you` 行直显「处理 >」，其余行悬停/聚焦显示「分屏围观」与「↗ 打开完整会话」。
   - **右侧分屏单流围观与直接纠偏（`LiveDelegationPeekPane`）**：点击任意队友在右侧分屏打开实时围观面板，仅在当前标签激活可见时订阅**单条**子会话 SSE（`GET /v1/sessions/:child_sid/stream`），失活、切队友或关闭分屏立即断流，杜绝多路并发 SSE 泄漏；顶栏支持多队友快速切台，底部支持直接输入消息向运行中子会话发送 `steer` 纠偏或停止运行，并支持按权威 `InboxItem.kind`（`choice`、`cmd`、`browser_write`、`computer_foreground`、`soul_edit`、`browser_handoff`）携带 `expected_revision` / `expected_args_hash` / `Idempotency-Key` 就地裁决。
5. **长汇报自然分段、`N updates` 统一活动流、当轮变更与时光倒流**：
   - 流式 `liveDraft` 与落盘历史复用同一分段构建器（`segmentDraftItems`），长汇报正文与工具过程时间线按时间顺序交错呈现；多智能体邮件（`mail`）、Swarm 派发（`swarm`）、工作项状态迁移（`work_item`）与 `watch-pr` 盯单生命周期（`watch`）统一聚合为紧凑可展开的 `N updates` 活动流（`SessionActivityRow`）。
   - 顶栏会话 `⋯` 菜单支持切换三档过程细节显示（`显示全部 / 隐藏成功步骤 / 专注模式`），工具报错、运行失败卡、内联审批卡与 `SOUL.md` Diff 审批卡在任意档位下均强制展开；每轮结束生成可展开内联 Diff 的 `ChangedFilesCard`，交互式可视化运行于无同源权限沙箱 `ElloVisualCard`。悬停历史用户消息点击「时光倒流」打开 `RewindDialog`（支持可选还原工作区磁盘文件），倒流后原消息回填输入框并在顶部挂载 `RewindRestoreBanner` 支持一键恢复。

### 2.2 `PromptContextTab` 6 层系统提示词与上下文实时透视

![双分屏实时提示词透视：左为活跃对话，右分屏为 6 层宿主系统提示词组装详情与分类 Token 占比](./assets/p05-prompt-context-tab.png)

1. **分屏原生打开**：
   - 点击输入框右下角 `ContextPopover` 中的「查看提示词与上下文」，在当前会话的二叉树分屏工作台右侧幂等打开/聚焦 `PromptContextTab`（尚未创建会话时自动走 Bot 级首轮预拼装预览）。
2. **6 层透明拆解与权威 ETag 就地编辑**：
   - 顶部展示注入通道模式（原生系统提示词通道，或 Antigravity 首轮包裹态）、单色四档灰阶上下文总览条（流式期沿用非零快照绝不归零）与手动 `/compact` 压缩按钮。
   - 下方按拼装顺序折叠展示 6 层宿主指令（全程经 `SecretRedactor` 脱敏）：**① 宿主环境 → ② 官方技能（`skills/ello`） → ③ 全局规则（`$ELLO_HOME/RULES.md`） → ④ `SOUL.md` 角色设定 → ⑤ `MEMORY.md` 记忆索引 → ⑥ 行为规范**；点击编辑 `RULES.md` 或 `SOUL.md` 前强制回拉权威接口与最新 ETag，支持 `⌘S` 保存与 `409` 乐观锁冲突处理；`MEMORY.md` 在透视页内保持只读，具体主题笔记统一在 `/b/:botId`「配置 → 记忆库」管理。

---

## 3. 状态流转与端到端调用时序

### 3.1 会话运行、排队转向、旁问委派、压缩与时光倒流状态机

```mermaid
stateDiagram-v2
    [*] --> idle: 新建 Home / Project / Delegation / Automation 会话

    idle --> running: 发送消息 / 收到交接包 / 消费队首排队项 (记录 GitCheckpoint)
    running --> running: steer 模式消息在工具边界即时并入当前回合 / 并行开启 /btw 旁问与委派围观
    running --> running_queued: queue 模式发消息写入 run_queue_items (status=queued)
    running_queued --> running: 当前回合完成，自动弹出 position 最小项开启下一轮

    running --> waiting_for_user: 触发内联工具审批或同步 ello ask --wait
    running --> waiting_for_peer: 触发同步 ello mail ask --wait
    waiting_for_user --> running: 人类批准/作答，原位恢复运行
    waiting_for_peer --> running: 协作 Bot 回复或等待超时

    running --> idle: run.ended (落盘实测 usage 与 changed_files)
    running --> failed_idle: 运行异常或中断 (原位渲染 RunErrorCard，支持一键 resume)
    failed_idle --> running: 点击重试或发送新消息

    idle --> compacting: 执行 /compact 或点击压缩上下文
    compacting --> idle: 写入 compaction 摘要节点并同步外部引擎压缩态

    idle --> rewound_idle: POST /rewind (回拨 active_head_node_id, 可选还原 GitCheckpoint, 挂恢复横幅)
    rewound_idle --> idle: POST /restore 一键撤销倒流 / 或发送新消息开启新活跃分支
```

### 3.2 主会话实时委派 `run.activity` 感知与单流分屏围观时序

```mermaid
sequenceDiagram
    participant Child as 委派子会话 Run (Teammate)
    participant Server as ello-server (GlobalBus & SessionService)
    participant Bridge as Renderer (ChangeSyncBridge)
    participant Pill as LiveDelegationPill / Popover
    participant Peek as LiveDelegationPeekPane (右分屏)

    Child->>Server: 执行工具/切换阶段 (如 edit: delegations.go / waiting_for_user)
    Server-->>Bridge: Global SSE 推送纯内存节流事件 run.activity (session_id, parent_session_id, status, current_activity)
    Bridge->>Pill: 原地修补 sessionDelegations 缓存，实时刷新胶囊计数与上弹清单执行动词

    Note over Pill,Peek: 用户点击队友行打开右侧分屏围观
    Pill->>Peek: openSessionDelegationPeekTab(childSessionId) -> 标签进入激活态 (isActive=true)
    Peek->>Server: 仅按需建立 1 条 GET /v1/sessions/:child_sid/stream?ticket=<stk>
    Server-->>Peek: 实时流式推送子会话文本、工具步与审批项

    opt 人类在围观分屏直接发送纠偏或拍板
        Peek->>Server: POST /v1/sessions/:child_sid/messages (delivery_mode="steer") 或 POST /v1/inbox/:inb_id/resolve
        Server-->>Child: 热注入纠偏指令或解除阻塞继续执行
    end

    Note over Peek,Server: 切换其他队友、切出标签或关闭分屏
    Peek->>Server: 立即中止旧子会话 SSE，零后台多流泄漏
```

---

## 4. 核心领域模型与字段不变量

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
        string session_kind "home | project | btw | delegation | automation"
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
| **粘贴图片与截图批注** | 原生多模态 `ImagePart` 直传模型 SDK | 落盘受管会话附件目录并作为图片输入块传入 `turn/start` | 编码为标准流式 `image` content block 送入子进程 stdin | 通过 ACP 多模态资源附件块传递 |
| **`/btw` 合并与 `Handover` 交接包** | 写入持久节点并在历史加载器中显式纳入上下文 | 作为系统增量上下文块随下一轮输入显式注入 | 作为结构化 `<context_update>` 前置注入下一轮输入 | 作为结构化上下文块前置注入下一轮输入 |
| **手动压缩 `/compact`** | 生成 LLM 压缩摘要写入 `compaction` 节点，后续从检查点截断回放 | 调用原生 `thread/compact` 并同步压缩后 Token | 透传原生 `/compact` 或重建摘要锚点线程 | 重建线程并注入控制面生成的结构化压缩摘要 |
| **时光倒流 `Rewind`** | 回拨 `active_head_node_id`，下一轮仅回放活跃分支节点 | 发送原生 `thread/rollback` RPC 同步回退远端线程 | 置 `harness_ref_stale=1`，下一轮新线程自动注入倒流点前历史摘要 | 置 `harness_ref_stale=1`，下一轮新线程自动注入倒流点前历史摘要 |

### 4.3 核心领域不变量

1. **单会话单活运行不变量**：部分唯一索引 `uq_runs_one_active_per_session (session_id) WHERE status IN ('running', 'waiting_for_user', 'waiting_for_peer')` 强制保证同一会话任意时刻最多 1 个活跃运行，运行期新输入统一经 `run_queue_items` 有序排队或转向。
2. **分屏主会话保护与单流围观不变量**：`SplitWorkbenchCanvas` 的受保护主会话叶节点永不可关闭；`LiveDelegationPeekPane` 仅在标签激活可见时持有单条子会话 SSE，杜绝后台多路 SSE 泄漏；`LiveSideQuestionPane` 命令审批严格消费后端真实 `inb_*` ID 与 `args_hash`。
3. **追加式日志非破坏性回退不变量**：`Rewind` 与 `/compact` 绝不物理截断或覆写 `.v4.jsonl` 已有字节，仅追加新控制记录并更新 SQLite `session_nodes.is_on_active_branch` 与 `active_head_node_id`，确保可审计与单事务 `Restore` 还原。
4. **旁问并发合并安全不变量**：`MergeSideChat` 同时锁定主会话与 `btw` 子会话，当旁问仍在运行或主会话正忙时返回 `409` 拒绝合并，前端以自然语言温和提示而不暴露原始错误码。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口

- **会话 CRUD、多模态消息、队列与委派查询**：
  - `GET /v1/sessions`（支持 `bot_id`、`origin_bot_id`、`parent_session_id`、`origin_automation_id`、`live`、`q`、`include_archived`、`limit`、`cursor`）/ `POST /v1/sessions` / `GET /v1/sessions/:sid` / `PATCH /v1/sessions/:sid` / `DELETE /v1/sessions/:sid`。
  - `GET /v1/sessions/:sid/delegations`：返回当前主会话关联的全部实时与近期委派子会话、Swarm 任务、当前执行动词、耗时、子 Worker 数与待决摘要。
  - `POST /v1/sessions/:sid/messages`：携带 `Idempotency-Key` 头与 `{ segments, parts, delivery_mode?: "auto" | "queue" | "steer", reply_to_node_id? }`（行级代码批注以 `parts` 内 `{ type: "code_comment_batch", comment_ids: string[] }` 提交），返回 `disposition`（`started` / `queued` / `steered`）。
  - `GET /v1/sessions/:sid/queue` / `PATCH /v1/sessions/:sid/queue/:qid` / `POST /v1/sessions/:sid/queue/:qid/promote`（可选 `{ interrupt?: boolean }`）/ `DELETE /v1/sessions/:sid/queue/:qid`。
  - `POST /v1/sessions/:sid/stop` / `POST /v1/sessions/:sid/cancel` / `POST /v1/sessions/:sid/resume`。
- **旁问合并、移交、提示词透视、压缩、分支与时光倒流**：
  - `POST /v1/sessions/:sid/fork`（创建 `btw` 或分支会话）、`POST /v1/sessions/:sid/promote`、`POST /v1/sessions/:sid/side-chats/:side_id/merge`。
  - `POST /v1/sessions/:sid/handover`：请求 `{ target_bot_id, instruction?, harness_policy?, handoff_strategy?, transfer_worktree?, auto_start_run?, expected_revision? }`。
  - `GET /v1/bots/:bot_id/prompt-preview` / `GET /v1/sessions/:sid/prompt-preview`：返回 6 层系统提示词、注入通道模式与分层 Token 分布。
  - `POST /v1/sessions/:sid/compact`、`GET /v1/sessions/:sid/branches`、`POST /v1/sessions/:sid/rewind`、`POST /v1/sessions/:sid/restore`。
  - `GET /v1/sessions/:sid/records`：支持 `after_seq`、`before_seq`、`limit` 以及 **`around_seq` + `before_limit` / `after_limit`**（供全局一叠右栏锚点切片使用，不可与 `after_seq`/`before_seq`/`cursor` 混用）。

### 5.2 Internal Agent Bridge 与实时 SSE 流

- **Internal Bridge**：`GET /internal/v1/whoami`、`GET /internal/v1/session`（供运行中 Agent 自省身份、工作树、运行态与待处理计数），以及 `/internal/v1/workbench/*`（工作台文件/终端/浏览器操作）。
- **Global Delta SSE（`GET /v1/events/stream`）**：
  - 除持久化实体的 Outbox 变更外，额外广播纯内存每 Run 节流的 **`run.activity`** 事件（`entity = "run"`、`op = "activity"`，不写 SQLite `change_events` 表），携带 `session_id`、`parent_session_id`、`run_id`、`status`、`current_activity` 实时驱动主会话 `LiveDelegationPill` 与 `LiveDelegationPopover`。
- **Per-Session SSE（`GET /v1/sessions/:sid/stream?ticket=<stk>`）**：
  - 实时推送 `run.state`、`text.delta`、`thinking.delta`、`tool.started`、`tool.delta`、`tool.finished`、`approval.requested`、`approval.resolved`、`context.updated`、`subagent.started / subagent.progress / subagent.completed`、`queue.updated`、`browser.agent_cursor / browser.handoff_required`、`workbench.command`、`suggestion.generated`、`system.notice`（含 `session.activity` 四域活动事件、`bot.soul_proposal`、`bot.create_offer.resolved` 与 `side_chat.merged`）、`error` 与 `resync_required`。

### 5.3 `ello` CLI 契约

`ello` CLI 默认输出单行紧凑确定性 JSON（支持 `--fields` 投影与 16 KiB 自动截断分页），所有会话接口统一走 `/v1/` 控制面：

```bash
# 1. 身份自省与会话查询（统一 /v1/，Agent Run 与宿主机均可调用）
ello whoami [--fields <cols>]
ello session show [session_id] [--fields <cols>]
ello session delegations [session_id] [--fields <cols>]

# 2. 宿主机独立会话生命周期（无 GUI 完整可用，Agent Run 内调用返回 exit 3 HOST_TOKEN_REQUIRED）
ello session list [--bot <id|name>] [--from <bot>] [--parent-session <sid>] [--automation <automation_id>] [--live|--live=false] [--q '<keyword>'] [--include-archived] [--limit 50] [--cursor <cur>] [--fields <cols>]
ello session new --bot <name|id> [--title '<title>'] [--worktree <wid>] [--dry-run]
ello session send <session_id> (--body '<msg>' | --body-file <path>) [--behavior auto|steer|queue|interrupt] [--idempotency-key <key>] [--dry-run]
ello session stop <session_id> [--dry-run]

# 3. 关联受管终端与铺场（统一 /v1/workbench/*，完整契约见 08 篇）
ello terminal run --command '<shell>' [--wait-exit | --ready-port <port> | --ready-http '<url>' | --ready-regex '<re>'] [--timeout 30] [--dry-run]
ello terminal read <terminal_id> [--lines 80] [--cursor <offset>] [--fields <cols>]
ello terminal wait <terminal_id> [--for exit|port|http|regex] [--wait-exit | --ready-port <port> | --ready-http '<url>' | --ready-regex '<re>'] [--timeout 30]
ello terminal kill <terminal_id> [--dry-run]
ello terminal list [--all] [--fields <cols>]
```

> 队列调序、跨 Bot 移交、提示词透视、上下文压缩与时光倒流通过 Public Control Plane `/v1/sessions/:sid/*` HTTP 接口与桌面会话界面直接执行。

---

## 6. 关键设计取舍

1. **每会话独立 1–4 格二叉树分屏 + 恒定 Portal 保活，而非固定两栏或跨会话共用杂乱标签栏**：每个任务的上下文天然绑定自己的代码文件、终端与预览页面；按会话隔离分屏布局并用恒定 `tabId` Portal 保活组件，既避免切会话时满屏残留无关标签，又保证拖拽拆格时 PTY 与浏览器不断连。
2. **委派过程感知采用「Global SSE `run.activity` 纯内存节流 + 按需单流围观」，而非给每个子会话常开 SSE**：主控会话可能同时派发 5–10 路子任务，若前端给每路子会话都建立长连 SSE 会造成大量无效连接与渲染开销；通过纯内存节流的 `run.activity` 驱动底部胶囊与上弹清单，仅在用户主动点开某一路进入 `LiveDelegationPeekPane` 时按需建立单条子流，兼顾实时性与极低开销。
3. **禁止同一会话原地切换底层执行引擎，跨引擎统一走 `Handover`**：四大引擎的工具协议、推理块签名与原生线程存储互不兼容，显式 `Handover` 生成结构化交接包并开启目标新会话能保证上下文清晰可审计；Claude / Antigravity 在 `Rewind` 后自动提取倒流点前活跃分支摘要垫入新线程首轮，最大限度保留长对话连续性。
