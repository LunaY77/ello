# 06 · 扁平工作项、会话原位决策卡与全局一叠浮层

## 1. 设计背景与边界

当多个 Bot 同时推进研发与运维任务时，如果仅靠自然语言聊天气泡跟踪进度，交付物、验收标准和待拍板问题很快就会淹没在几百行对话滚动条里；反过来，如果引入重型项目管理软件那样的多层嵌套父子任务树和复杂的双向阻塞依赖图，Agent 在执行中途很容易把精力浪费在维护任务树层级上，甚至因循环依赖或子项漏关导致顶层卡片死锁。

Ello 采用**「严格扁平工作项（Flat WorkItem）+ 对话流原位决策 + 全局唯一一叠（Deck）速批」**的轻量协同架构。核心边界包括：

- **严格扁平的 `work_items` 六态模型**：无父子嵌套层级、无工作项间阻塞依赖表，每张卡片代表一个独立可验收的交付或决策单元（`planned / in_progress / needs_you / waiting / done / cancelled`）；
- **专属共享产物仓与跨 Bot 授权**：`$ELLO_HOME/items/<item_id>/artifacts/` 文件沙箱、`work_item_links` 外部资源绑定与 `work_item_shares` 跨 Bot 读写共享；
- **5 类时间线记录与 `POST /v1/ask` 结构化提问**：单选一键提交 / `--multi` 多选确认、`--wait` 等待期间释放引擎并发槽、`cancel_on_timeout`、同工作项默认多提问并存排队（支持显式 `replace_inbox_item_id` 取代指定旧提问）、补充说明与正式回答合并单次唤醒（优先精准唤醒 `inbox_item.session_id`）、终态父工作项不可逆保护与 `pending_child_asks_count` 副字段，以及互斥终态呈现（`✓ 已答复` vs `已取代` / `已作废` / `已取消`）；
- **会话内 Scheme A 原位决策卡**：`InSessionDecisionCard`、`SessionTasksBar` 与 `ScrolledAwayDecisionPill` 协同工作，保持底部 TipTap Composer 100% 纯净，零 `> 20px` 大面积琥珀铺底；
- **全局唯一一叠浮层 `LiveDeckOverlay` 与 `/mission-control` 纯列表分诊台**：左栏详情加贴底 `DecisionInputBlock`，右栏按 `around_seq` 切片只读展示原话并支持 `1.6s` `.ello-source-hit` 高亮定位。

> **明确不做什么**：高危命令（`cmd`）的工具级运行时权限拦截细节详见 [`07-permissions-and-unified-approvals.md`](./07-permissions-and-unified-approvals.md)；跨 Bot 委派（`delegation_tasks`）与持久化事件等待（`event_waits`）详见 [`10-mailbox-delegation-and-waits.md`](./10-mailbox-delegation-and-waits.md)。

---

## 2. 端到端业务与技术主链路

### 2.1 `POST /v1/ask` 业务提问、并行排队、显式取代与精准唤醒主链路

当运行中的 Bot 遇到架构分叉或产品口径需要人类拍板时，调用 `ello ask`（底层 `POST /v1/ask`）或 Native 引擎内置 `ask_user` 工具：

```mermaid
sequenceDiagram
    autonumber
    participant Agent as "运行中 Bot (ello ask --wait)"
    participant Server as "ello-server (workitem & inbox)"
    participant DB as "SQLite (WriteTx + change_events)"
    participant SessionUI as "会话流 InSessionDecisionCard"
    participant DeckUI as "全局唯一 LiveDeckOverlay"

    Agent->>Server: POST /v1/ask (question, options[], recommended, multi_select, replace_inbox_item_id?, wait=true)
    Note over Agent,Server: 若 wait=true，Run 转入 waiting_for_user 并立即释放引擎并发槽
    Server->>DB: 单次 WriteTx: ① 默认多提问并存排队（仅显式指定 replace_inbox_item_id 时取代对应旧 ask）；② 绑定或自动新建 work_items
    Note over Server,DB: ③ 写 work_item_comments(kind="ask") + inbox_items(kind="choice", session_id) + work_item_links；已终态父项保持终态锁定
    Server-->>SessionUI: Global SSE 推送 work_item & inbox -> 原位挂载中性纸面 InSessionDecisionCard
    Server-->>DeckUI: 同步进入待决队列 (按 waiting_since 等最久排最前锁序)

    opt 用户先在卡片输入「只补充」背景说明 (plain=true)
        DeckUI->>Server: POST /v1/items/{item_id}/comments (kind="comment", plain=true)
        Server->>DB: 仅记录用户普通评论，保持 needs_you 状态不变且暂不唤醒会话
    end

    Note over SessionUI,DeckUI: 用户单选一键点击 (或按数字键 1-9 / 多选点确认) 提交决策
    SessionUI->>Server: POST /v1/inbox/{inbox_id}/resolve (selected_option_ids, note, attachments)
    Server->>DB: WriteTx CAS: inbox->resolved, ask->answered, 写 kind="answer"（无剩余 pending 卡时流转 in_progress）
    Server->>DB: collectPlainUserNotesSinceInTx 收集期间全部用户补充说明
    Server->>Agent: 唤醒内联 AskWaiter 或优先向 inbox_item.session_id（空时回退 work_item.session_id）注入合并唤醒消息
    Server-->>SessionUI: 原位变形 (.ello-enter-morph) 收敛为单行安静回执「✓ 已答复 · 问题 → 答案」
    Server-->>DeckUI: 展示「✓ 已答复」并自动聚焦主按钮「下一件：{标题}」
```

### 2.2 三大前端交互界面与纯净 Composer 协同

1. **会话对话流原位决策（Scheme A · `features/approvals/components/decision/`）**：
   - **底部 Composer 100% 纯净**：`SessionComposer` 内绝不塞入任何提问选项或审批按钮，用户在存在待决提问时依然可以随时在输入框打字插话或发新指令。
   - **`InSessionDecisionCard`（中性纸面原位卡）**：直接锚定在发起提问的那一轮对话节点下方。待决态（`pending`）顶部仅用一枚 `7px` 琥珀圆点加「等你处理」、关联任务微签（上限 `180px` 截断）、`tabular-nums` 等待时长与右上角「展开一叠」入口，主体内嵌共享 `DecisionInputBlock`，**严禁在高度 `> 20px` 区域铺设任何琥珀色背景**。
   - **四类互斥终态展示**：回答完成后（或收到 `409` 他端已答冲突时零报错平滑对齐）原位收敛为单行安静回执 `✓ 已答复 · <问题> → <答案>`（他端处理显示 `已由他端答复`）；而对于被新提问覆盖（`superseded`）、会话重置作废（`voided`/`ignored`）或主动撤回（`cancelled`）的历史提问，则折叠为独立的灰阶记录条（如 `2 条旧提问已被取代`），**绝不把未获回答的作废项误标为 `✓ 已答复`**。
   - **`SessionTasksBar` 与 `ScrolledAwayDecisionPill`**：当会话关联了工作项时，对话区顶部挂载紧凑 `SessionTasksBar`（0 任务时零渲染）；当待决 `InSessionDecisionCard` 随长对话滚出当前视口时，`IntersectionObserver` 自动在底部输入框上方浮现 `32px` 高的独立跳回胶囊 `ScrolledAwayDecisionPill`（跨会话缓存切换与上拉加载历史均保持精准观察），点击即平滑滚动回原位卡片并触发短暂高亮。
2. **全局唯一「一叠（`LiveDeckOverlay` + `DeckDialog.tsx`）」**：
   - 挂载于 `Root.tsx`（`--z-deck: 30`，圆角 `--radius-deck: 18px`），打开期间底层路由 URL 保持不变，并通过 `useNativeBrowserOcclusion` 自动冻结避让原生浏览器视口。
   - **左右双栏（`< 960px` 自动上下堆叠）**：
     - **左栏（宽屏 `484px`，`<= 1080px` 为 `416px`）**：展示扁平工作项标题、状态、验收标准 `done_means`、共享产物仓文件芯片、外部 PR/Issue 实时快照徽章（`WorkItemPrBadge`）、5 类时间线记录（历史已答复提问默认折叠为单行，点击就地展开）以及贴底固定的 `DecisionInputBlock`（单选预设一键即投或数字键 `1–9` 速选，`--multi` 多选勾选后点确认，支持附加自由文本说明与文件附件；回答完毕若队列仍有下一项，自动聚焦主按钮「下一件：`<标题>`」实现连贯速批）。
     - **右栏（`bg-paper-inset` `DeckReadonlyTranscript`）**：根据工作项或提问记录绑定的 `source`（`{ session_id, node_id, seq }`），调用 `GET /v1/sessions/{sid}/records?around_seq=<seq>` 拉取上下文原话只读切片；点击来源锚点即刻滚至对应原话气泡并播放 **`1.6s` `.ello-source-hit`** 柔和闪烁定位动画（减动效模式下退化为 `1.5px solid var(--ring)` 静态描边）。
3. **全局纯列表分诊台 `/mission-control`（`MissionControlPage.tsx`）**：
   - 居中 `max-w-[1000px]` 单栏清爽列表，按状态、归属 Bot、项目与关键词快速过滤全站扁平工作项。页面刻意不设“新建工单”弹窗按钮，点击任意行也绝不直接改写状态，而是统一将该行及当前筛选队列送入全局唯一 `LiveDeckOverlay` 审阅拍板。

---

## 3. 核心状态机与并发控制

### 3.1 扁平工作项六态流转与关闭门禁状态机

```mermaid
stateDiagram-v2
    [*] --> planned: "POST /v1/items (默认初始态)"
    [*] --> in_progress: "开始执行时直接创建"
    [*] --> needs_you: "POST /v1/ask 自动创建并绑定 choice 卡"

    planned --> in_progress: "Bot 开始投入执行"
    in_progress --> waiting: "绑定持久化 event_waits (等待邮件/委派/PR/定时器)"
    waiting --> in_progress: "等待事件达成或超时唤醒"

    planned --> needs_you: "发起 POST /v1/ask (强制校验存在待决 ask/inbox)"
    in_progress --> needs_you: "发起 POST /v1/ask"
    waiting --> needs_you: "发起 POST /v1/ask"

    needs_you --> in_progress: "最后一张待决卡被回答/驳回 (自动写 status_change)"
    needs_you --> needs_you: "同一工作项发起并行 ask (默认并存排队; 显式 replace_inbox_item_id 可取代指定旧卡)"

    in_progress --> done: "通过 2 道完工门禁校验 (或 force=true + force_reason)"
    waiting --> done: "通过 2 道完工门禁校验"
    planned --> cancelled: "取消任务 (置 closed_at)"
    in_progress --> cancelled: "取消任务 (自动作废挂起提问)"
    needs_you --> cancelled: "取消任务 (自动作废挂起提问)"

    done --> in_progress: "显式重新打开 (清空 closed_at)"
    cancelled --> in_progress: "显式重新打开"
```

### 3.2 四道状态完整性守卫与并发控制

1. **禁绝空壳 `needs_you` 与禁绝 `waiting` 掩埋待决项（`gates.go`）**：
   - `ensurePendingInboxForNeedsYouInTx`：任何试图通过 `PATCH /v1/items/{item_id}` 直接把工作项改成 `needs_you`、但名下既无 `open` 状态的 `ask` 评论也无关联 `pending` 状态 `inbox_items` 的请求，一律拒绝并返回 `422 common.validation_error`，强制调用方通过 `POST /v1/ask` 原子生成可交互决策卡，杜绝界面出现“显示等你处理、点进去却没有任何问题可答”的死胡同。
   - `assertLegalTransition`：处于 `needs_you` 的工作项在待决提问解决前，严禁被后台脚本静默改写为 `waiting`（返回 `409 common.conflict`），防止人类待拍板事项被后台状态刷新掩埋。
2. **同工作项并行提问默认并存排队与显式取代（`supersedeSpecificAskInTx`）**：
   - 当多个并行执行体或连续步骤在同一张已有工作项上发起 `POST /v1/ask` 时，服务端**默认允许多个 `pending` 状态的 `choice` `inbox_items` 并存排队进入全局一叠**，严禁静默吞掉先前提问；仅当调用方显式传入 `replace_inbox_item_id` 时，事务内才将指定待决提问置为 `superseded`（原因码 `superseded_by_new_ask`）并在响应中返回 `replaced_inbox_item_id`。
   - 当工作项已经进入不可逆终态（`done` / `cancelled`）后，二级或更深层（`depth >= 2`）子会话发起关联提问时，子提问正常生成绑定 `inbox_item.session_id` 的 `pending` 决策卡进入全局一叠，**严禁将已终态父工作项的主状态反向覆写回 `needs_you`**，而是通过整型副字段 `pending_child_asks_count` 诚实呈现名下挂起的子提问数量。回答落盘冷唤醒严格按 **`inbox_item.session_id` 优先 → 仅当为空时回退 `work_item.session_id`**，确保多级子委派精准恢复。
3. **两道完工关闭门禁（`enforceDoneClosingGatesInTx`）**：
   - 将工作项标记为 `done` 时，事务内强制检查：① 名下不存在任何未决 `ask` 或关联 `pending` `inbox_items`；② 若关联了委派任务（`swarm_task_id` 或 `work_item_links` 中的 `swarm_task`），不得存在未结束的委派，且不能所有关联委派均为 `cancelled`。未通过检查时返回 `409 common.conflict` 并列出具体阻塞项；若人类管理员确需强制结单，必须同时传入 `force: true` 与非空 `force_reason`（CLI `--force --reason '...'`），系统自动在时间线写入带强行结单原因的 `author_kind="system"` 审计记录。
4. **`--wait` 并发槽释放与 `cancel_on_timeout` 自清理**：
   - Agent 执行 `ello ask --wait --timeout 300`（默认 `300s`，允许 `1–3600s`）期间，`RunScheduler` 将当前 Run 置为 `waiting_for_user` 并临时归还全局与单 Bot 并发执行槽，不会卡死其他会话调度；若超时仍未获回答且设置了 `cancel_on_timeout: true`，服务端自动将该挂起提问作废关闭，避免产生过期悬空卡片。
5. **多端抢答乐观收敛**：
   - 回答接口在单次 `WriteTx` 内通过 `expected_revision` 与 `state = 'pending'` CAS 校验（已处理返 `409 collab.already_resolved`）；前端 `InSessionDecisionCard` 与 `DeckDialog` 捕获 `409` 后不弹刺眼错误框，而是重读最新已决答案并平滑切换为 `已由他端答复` 安静回执。

---

## 4. 数据库结构与存储不变量

### 4.1 精确对齐 `00001_init.sql` 的实体关系图

```mermaid
erDiagram
    work_items {
        TEXT id PK "witem_* 前缀 ULID (严格扁平, 无父子列)"
        TEXT owner_bot_id FK "ON DELETE RESTRICT"
        TEXT origin_bot_id FK "ON DELETE SET NULL"
        TEXT project_id FK "ON DELETE SET NULL"
        TEXT worktree_id FK "ON DELETE SET NULL"
        TEXT session_id FK "ON DELETE SET NULL"
        TEXT swarm_task_id FK "ON DELETE SET NULL"
        TEXT title "标题"
        TEXT description "背景描述"
        TEXT done_means "明确验收标准"
        TEXT status "CHECK: planned|in_progress|needs_you|waiting|done|cancelled"
        TEXT waiting_note "外部等待说明"
        TEXT priority "CHECK: p0 | p1 | p2 | p3"
        INTEGER revision "乐观锁版本号"
        TEXT closed_at "进入终态时刻"
        TEXT source_session_id FK "来源原话会话"
        TEXT source_node_id FK "来源原话节点"
    }

    work_item_comments {
        TEXT id PK "wicmt_* 前缀 ULID"
        TEXT item_id FK "ON DELETE CASCADE"
        TEXT author_kind "CHECK: user | bot | system"
        TEXT author_bot_id FK "ON DELETE SET NULL"
        TEXT kind "CHECK: comment|ask|answer|status_change|progress"
        TEXT body "Markdown 正文"
        TEXT attachments_json "附件文件名 JSON 数组"
        TEXT ask_json "结构化 AskPayload JSON"
        TEXT progress_json "里程碑 {percent, note} JSON"
        TEXT reply_to_comment_id FK "ON DELETE SET NULL"
        TEXT source_session_id FK "原话会话锚点"
        TEXT source_node_id FK "原话节点锚点"
    }

    work_item_links {
        TEXT id PK "wilnk_* 前缀 ULID"
        TEXT item_id FK "ON DELETE CASCADE"
        TEXT link_kind "8 种关联资源枚举"
        TEXT target_ref "目标 ID 或 URL"
        TEXT inbox_item_id FK "ON DELETE SET NULL"
        TEXT label "显示标签"
    }

    work_item_shares {
        TEXT item_id PK,FK "ON DELETE CASCADE"
        TEXT bot_id PK,FK "ON DELETE CASCADE"
        TEXT access_level "CHECK: read | write"
        TEXT granted_by_bot_id FK "ON DELETE SET NULL"
    }

    inbox_items {
        TEXT id PK "inb_* 前缀 ULID"
        TEXT kind "choice 等 9 种类型"
        TEXT state "pending 等 8 种状态"
    }

    work_items ||--o{ work_item_comments : "item_id (CASCADE)"
    work_items ||--o{ work_item_links : "item_id (CASCADE)"
    work_items ||--o{ work_item_shares : "item_id (CASCADE)"
    inbox_items ||--o{ work_item_links : "inbox_item_id (SET NULL)"
```

### 4.2 磁盘共享产物仓与领域存储不变量

1. **零层级、零依赖表扁平不变量**：`work_items` 表不设任何父子外键列，全库亦无工作项依赖关联表；复杂工程按独立交付物拆分为并列扁平工作项，跨 Bot 协作编排统一走 `delegation_tasks` 与 `event_waits`。
2. **专属共享产物仓与 `safefs` 隔离**：每个工作项在磁盘拥有受 `os.OpenRoot` 沙箱保护的产物目录 **`$ELLO_HOME/items/<item_id>/artifacts/`**（评论附件存放于兼容路径 `$ELLO_HOME/attachments/<item_id>/`，支持 HTTP `Range` `200/206/416` 分片流式读取）。任何具备该工作项读取权限（`owner_bot_id`、`origin_bot_id` 或 `work_item_shares` 被授权方）的 Bot 与工作台前端，均可通过虚拟根 `item_artifacts:<item_id>`（路由标识 `item_<item_id>`）安全读取与预览产物文件。
3. **关联去重唯一约束**：`work_item_links` 建立唯一索引 `uq_work_item_links_item_kind_target (item_id, link_kind, target_ref)`，8 种合法 `link_kind` 为 `session`、`inbox_item`、`swarm_task`、`swarm_dispatch`、`github_pr`、`github_issue`、`browser_tab`、`url`；当绑定 `github_pr` 或 `github_issue` 时，查询详情自动联表水合 `github_object_snapshots` 的最新 CI、可合并性与未决评审线程数。
4. **系统生命周期自动留痕**：工作项创建、状态跃迁、强行结单、提问关闭等关键动作均在同事务内向 `work_item_comments` 追加 `author_kind = 'system'`、`kind = 'status_change'` 的不可篡改时间线记录。

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 HTTP 路由

| 方法与路径 | 允许角色 | Scope / 幂等 | 功能说明 |
| :--- | :--- | :--- | :--- |
| `GET /v1/items` / `POST /v1/items` | `local_admin`, `ui_client`, `agent_run` | `items:read` / `items:write` | 游标分页查询工作项 / 创建扁平工作项（幂等）。 |
| `GET /v1/items/{item_id}` | `local_admin`, `ui_client`, `agent_run` | `items:read` | 获取完整 `WorkItemDetailView`（含 `comments`、`links`、`artifacts`、`active_ask`、`github_pr_snapshot`）。 |
| `PATCH /v1/items/{item_id}` / `DELETE /v1/items/{item_id}` | `local_admin`, `ui_client`, `agent_run` | `items:write`（幂等） | 乐观锁更新字段与状态（支持 `force` + `force_reason`） / 删除工作项。 |
| `GET /v1/items/{item_id}/comments`<br>`POST /v1/items/{item_id}/comments` | `local_admin`, `ui_client`, `agent_run` | `items:read` / `items:write` | 分页读取时间线 / 追加评论、里程碑进度（`kind="progress"`）或回答提问。 |
| `POST /v1/items/{item_id}/share`<br>`DELETE /v1/items/{item_id}/share/{bot_id}` | `local_admin`, `ui_client`, `agent_run` | `items:write`（幂等） | 授予或撤销其他命名 Bot 对该工作项的 `read` / `write` 共享访问权。 |
| `POST /v1/items/{item_id}/links`<br>`DELETE /v1/items/{item_id}/links/{link_id}` | `local_admin`, `ui_client`, `agent_run` | `items:write`（幂等） | 绑定或解绑外部 GitHub PR/Issue、会话、委派任务或网页标签引用。 |
| `GET /v1/items/{item_id}/artifacts`<br>`GET /v1/items/{item_id}/artifacts/metadata`<br>`POST /v1/items/{item_id}/artifacts` | `local_admin`, `ui_client`, `agent_run` | `items:read` / `items:write` | 列举、查询元数据或写入/注册 `items/<item_id>/artifacts/` 下的共享交付产物。 |
| `POST /v1/items/{item_id}/attachments`<br>`GET /v1/items/{item_id}/attachments/{filename}` | `local_admin`, `ui_client`, `agent_run` | `items:write` / `items:read` | 上传评论附件（上限 `50 MiB`）或带 HTTP `Range` 分片流式下载附件。 |
| `POST /v1/ask`<br>`GET /v1/ask`<br>`POST /v1/ask/{inbox_item_id}/cancel` | `agent_run` | `approvals:write` / `approvals:read` | 运行中 Agent 发起单选/多选业务提问（可选 `--wait` 与 `cancel_on_timeout`）、列举或主动撤回提问。 |

### 5.2 实时流事件与 `ello items` / `ello ask` CLI 契约

- **Global Delta SSE**：广播 `entity.changed (entity="work_item", action="created|updated|deleted|state_changed")` 与提问关联的 `entity="inbox"` 事件，`change-sync-bridge.ts` 据此增量刷新概览列表、会话内原位卡与已打开的一叠浮层。
- **`ello ask`（1 条直接命令）与 `ello items`（14 条叶命令）**：
  ```bash
  # Bot 创建可验收工作项并上报结构化里程碑进度
  ello items create --title '导出财务月报 CSV 接口' --done-means '单测与 L1 实测全绿' --priority p1
  ello items progress witem_01JXYZ... --percent 60 --note '已完成 SQL 聚合与游标分页'

  # Bot 在工作项上向人类发起单选或多选拍板提问并阻塞等待答复
  ello ask --item witem_01JXYZ... \
    --question '空账期导出应返回空表头还是 HTTP 204？' \
    --option '返回带 UTF-8 BOM 的仅表头 CSV' \
    --option '返回 HTTP 204 No Content' \
    --recommended '返回带 UTF-8 BOM 的仅表头 CSV' \
    --wait --timeout 600

  # 注册共享产物、授权协作者 Bot 读取并最终结单
  ello items artifacts register witem_01JXYZ... --path report-sample.csv --file ./out/sample.csv
  ello items share witem_01JXYZ... --with reviewer --access read
  ello items done witem_01JXYZ...
  ```
  退出码：`0` 成功；`2` 尝试无提问直接设 `needs_you` 或单选传了多个选项；`3` 无该工作项访问权限；`4` 工作项或产物不存在；`5` 存在未决提问/未完委派阻断结单、或 `expected_revision` / `collab.already_resolved` 冲突；`6` `--wait` 等待超时。

---

## 6. 关键工程取舍

### 6.1 严格扁平 `work_items` 模型 vs 多层父子任务树 + 双向硬依赖 DAG
- **备选路线**：在 `work_items` 上设计多层父子树（如 Epic → Story → Subtask）再配一张多对多 `work_item_dependencies` 阻塞表，要求所有子项和前置依赖全部 `done` 后父项才能关闭。
- **当前取舍**：保持 `work_items` 100% 扁平，只保留真正在运行期有意义的 2 道完工门禁（无悬空提问、无未结委派）。真实 Agent 协作表明，多层级任务树与静态依赖边极易在需求动态调整时沦为僵死枷锁，导致 Agent 反复调接口解绑依赖；扁平交付单配合按需动态创建的持久化 `event_waits`，既让人类在 `/mission-control` 和一叠浮层中一眼看清所有待办，又消除了层级维护噪音。

### 6.2 会话流原位中性决策卡（Scheme A）vs 塞入底部 Composer 抽屉
- **备选路线**：一旦收到 `POST /v1/ask`，就把底部 TipTap 输入框替换或顶起成一块大号琥珀色审批面板，不点完选项就不许正常发消息。
- **当前取舍**：决策卡作为对话流历史节点的一部分原位渲染在提问消息下方（滚出视口时以 `32px` 轻量胶囊提示跳回），底部 Composer 永远畅通无阻。工程师在回答“选方案 A 还是方案 B”之前，经常需要先在输入框里追问一句“方案 A 对现有迁移脚本有影响吗？”或直接发一条新指令改方向；原位卡片让“先聊两句再选”或“直接插话推翻重来”变得完全自然。

### 6.3 全局唯一 `LiveDeckOverlay` 搭配右栏 `around_seq` 原话切片 vs 独立工作项详情路由页
- **备选路线**：点击工作项时路由跳转到全屏 `/items/:itemId` 详情页，若想看当时为什么提这个问题，再点链接跳去 `/s/:sessionId` 翻聊天记录。
- **当前取舍**：将工作项审阅做成一个在任意页面均可原地唤起、URL 不变的双栏浮层 `LiveDeckOverlay`，右栏直接用 `around_seq` 按字节偏移精准切出提问前后的对话原话并高亮闪烁 `.ello-source-hit`。这让人类连续批复十几个跨 Bot 待办时，左手 `1–9` 选答案、回车点「下一件」，右手随时对照右侧真实上下文原话，全程零页面跳转迷航。
