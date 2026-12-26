# 工作项树、会话决策卡、全局一叠（Deck）与总控台规范

## 1. 业务背景与概念边界

长程研发与运维任务常跨越多个会话回合、上下游依赖与协作 Bot；途中遇到无法代替用户拍板的方案取舍、分支选择或参数确认时，系统将工作项显式挂起为 **待你处理（`needs_you`）**，并在拿到人类拍板结果后自动唤醒对应运行继续推进。

在领域划分与展示架构上，本模块遵循三项明确边界：
- **业务决策（`Needs you`）100% 归属真实工作项（`WorkItem`）**：所有业务提问无论来自已有工作项还是对话中临时发问，均落入真实工作项，由共享决策输入组件（`DecisionInputBlock`）支撑**两处同源作答入口**——在当前会话对话流内原位拍板（`InSessionDecisionCard` / `LiveDecisionCard`），或在全局唯一浮层 **「一叠（`LiveDeckOverlay` / `DeckDialog`）」** 中结合原话上下文跨 Bot 连续审阅。一次性高危命令或网页写操作授权归属对话流 `.security-surface` 内联安全审批（见 [07 三层权限体系与对话流内联审批规范](./07-permissions-and-inline-approvals.md)），不创建工作项，也不混入一叠队列。
- **最多 3 层结构化拆解 + 5 道完成门禁**：工作项支持 `depth = 1..3` 父子拆解、有向无环双向依赖（接口同时返回上游 `dependencies` 与下游 `dependents`）、跨 Bot 读写共享（`work_item_shares`），并通过 5 道完成门禁防止漏关子项或跳过验证。
- **全局总控台（`/mission-control` · `MissionControlPage`）专注居中宽列表分诊**：提供覆盖全 3 层待拍板项置顶、活态 Bot 快捷信号条与纯键盘高速分诊的居中宽列表，点击任意行直接唤起全局唯一 `LiveDeckOverlay`，不设右侧推挤抽屉。

**功能范围**：
- **当前覆盖**：6 态工作项状态机、3 层父子树与双向依赖解阻（含上游 `cancelled` 自动解阻）、跨 Bot 共享与撤销、5 道完成门禁与人类 `--force --reason` 强关/终态重开、会话内决策卡（`InSessionDecisionCard` / `LiveDecisionCard`、`ScrolledAwayDecisionPill` 滚离胶囊与顶部 `SessionTasksBar`）、全局唯一 `LiveDeckOverlay`（含原子附件提交、`around_seq` 原话锚点切片、长动态折起近 4 条、安全 Markdown 渲染与跨 Bot 锁序队列）、同步释槽与热/冷双模唤醒，以及 `MissionControlPage` 键盘分诊。
- **明确边界**：不支持多人会签审批流、不支持超时自动代选默认项、不在总控台提供复杂连线拓扑画布。

---

## 2. 界面布局与交互主链路

### 2.1 全局总控台（`/mission-control`）与全端统一入口

![全局总控台居中宽列表：中性底板与 1000px 分组纸面卡片，覆盖全 3 层 Needs you 置顶投影（含子项父级面包屑）、活态 Bot 信号条与树状 L 形导轨，点击任意行唤起全局唯一一叠浮层](./assets/p06-mission-control-triage.png)

1. **全端统一提醒与「一叠」拉起入口**：
   - **推开式左侧栏（`AppSidebar`）**：顶部独立 `等你处理` 区按等待时长升序最多展示 4 条待拍板项（0 条时隐藏），点击直接打开 `LiveDeckOverlay`；同时在对应 Bot 头像角标与折叠分组标同步显示暖琥珀提示。
   - **首页画布（`AllBotsCanvas`）与 Bot 总览（`BotOverviewPage`）**：首页顶部 `AttentionShortcutStrip` 最多呈现前 6 条待办；`/b/:botId` 的 `任务` 页签按状态筛选展示该 Bot 归属与参与的工作项，点击均直通 `LiveDeckOverlay`。
   - **会话内原位入口（`SessionTasksBar` + `InSessionDecisionCard` + `ScrolledAwayDecisionPill`）**：会话顶部 `SessionTasksBar` 仅在当前会话关联工作项时按需出现（最多铺出 3 个未完成胶囊 + 「还有 N 个」+「已完成 N」弹出列表）；对话流原位渲染中性纸面 `InSessionDecisionCard`，右上角提供「展开一叠」按钮；当未答卡片滚出视野时，Composer 正上方悬浮 `32px` 独立胶囊 **`ScrolledAwayDecisionPill`**（「N 条待你决定 · 跳回提问」），与 `LiveDelegationPill` 单行并排共存，点击平滑滚回并短暂高亮目标卡片。
   - **全局总控台 `/mission-control`（`MissionControlPage`，上图）**：中性 `--floor`（`--bot-chroma: 0`）+ 居中 `max-w-[1000px]` 分组 `--paper` 宽列表，单层筛选栏（`150ms` 防抖搜索、范围切换、多选 Bot 筛选器，零冗余 `+ New Item`）+ 活态 Bot 快捷信号条（零空闲 Bot、零横向滚动）；严格按 **`等你处理 (needs_you)` → `进行中 (in_progress)` → `等待中 (waiting)` → `已规划 (planned)` → 折叠 `已完成 (done / cancelled)`** 分组，并把 `depth = 2..3` 的待拍板子项附 `↳ <父项标题>` 面包屑跨层置顶，使用 `1px` L 形树状导轨展示父子层级。
   - **纯键盘高速分诊**：总控台支持经输入法与前景浮层守卫保护的 `j / k`（或 `↓ / ↑`）换行、`B` 键开关 Bot 筛选、`/` 聚焦搜索、`Enter` 拉起 `LiveDeckOverlay`、`⌘⇧U`（Win/Linux `Ctrl+Shift+U`）急跳最久等待的待拍板工作项；一叠打开期间后台列表置 `inert` 防穿透，关闭后将 `selectedRowKey` 与键盘焦点精准归还至一叠最后停留的工作项对应行。

### 2.2 会话内决策卡与全局唯一 `LiveDeckOverlay`（一叠）

![全局唯一一叠（Deck）双栏审阅台：左栏展示工作项元信息、子项/依赖/Swarm 芯片、折叠长动态与吸底固定决策区（单选/多选/自由输入/附件/只补充），右栏呈现 around_seq 原话锚点只读切片](./assets/p06-bot-inspector-items-home.png)

1. **会话内决策卡（`InSessionDecisionCard` / `LiveDecisionCard`）**：
   - 渲染在对话流内（严禁拼入 `SessionComposer`），严格遵守零 `> 20px` 琥珀铺底规范：`pending` 态采用中性纸面卡 + `7px` 暖琥珀圆点 + 「等你处理」+ 可选任务微签（上限 `180px`）+ `tabular-nums` 等待时长 + 右上角「展开一叠」，主体嵌入共享 `DecisionInputBlock`。
   - 支持单选（含 `1–9` 快捷提交，当同会话存在任一待审批 `.security-surface` 命令卡时 Fail-Closed 自动禁用并隐藏键帽，且同会话多张待决卡仅最新可视卡持有快捷键）、多选、自由文本、附件上传（先上传至 `POST /v1/items/:id/attachments`，再随 `POST /v1/inbox/:id/resolve` 携带 `attachments[]` 与稳定 `Idempotency-Key` 原子提交），以及 **「只补充」模式**（提交 `POST /v1/items/:id/comments` 并设 `plain: true`，安静留痕、保持 `needs_you` 状态且绝不提前唤醒 Bot）。
   - 四种状态原地清晰区分：正式作答或遇到 HTTP `409` 他端已答时，原地收敛为单行安静回执 `已答复 / 已由他端答复 · <问题> → <答案> ↗`；被同单新提问覆盖时折叠为 `▸ N 条旧提问已被取代`；因工作项取消/强关/作废失效时呈极弱单行 `⊘ 已作废 / 已取消 · <问题>`。
2. **全局唯一一叠浮层（`LiveDeckOverlay` / `DeckDialog`，挂载于 `Root.tsx`，上图）**：
   - **零改 URL + 严密模态无障碍与遮挡避让**：打开一叠时保持当前页面 URL 不变，自动调用 `useNativeBrowserOcclusion(open)` 避让 Electron 原生 `WebContentsView`；捕获阶段拦截 `⌘[` / `Alt+←`、鼠标返回侧键与浏览器 `popstate`，优先关闭一叠而不跳走原页面；内置严格 `Tab / Shift+Tab` 焦点陷阱与分级 `Esc` 退让（先关弹层/内联面板 → 再失焦含草稿输入框 → 最后关闭一叠并归还原触发焦点）。
   - **双栏布局（`<= 959px` 自动上下排布）**：
     - **左栏（任务详情 + 固定吸底决策区）**：上方可滚动区展示工作项标题、状态徽标、归属 Bot、子任务进度、双向依赖（`dependencies` + `dependents`，点击直接在一叠内切卡）、Swarm 子 Worker 芯片与关联 PR/文件芯片；**长动态时间线默认折起仅保留最新 4 条**（`DEFAULT_VISIBLE_ACTIVITY_COUNT = 4`），点击展开全量历史；右上角 `⋯` 菜单提供改状态、强制完成（必填原因）、强制取消、转交给其他 Bot 与删除操作；下方吸底固定区复用 `DecisionInputBlock`（原子附件提交、按 `item:<id>` 持久化未提交草稿、409 无缝收敛、断网重试保留草稿），对非 `needs_you` 工作项切换为「接着说」评论栏（支持上传附件与可选「唤醒 Bot」开关）。
     - **右栏（`DeckReadonlyTranscript` 原话锚点切片）**：通过 `GET /v1/sessions/:sid/records?around_seq=<seq>&before_limit=12&after_limit=12` 拉取提问触发时的前后原话上下文并高亮定位锚点消息；正文由零 HTML 拼接、线性 $O(N)$ 的安全纯 AST 解析器 **`DeckMarkdown`** 渲染（覆盖标题、段落、列表、引用、围栏代码块、紧凑 GFM 表格与加粗/行内代码，零 `dangerouslySetInnerHTML`）；支持顶/底双向「加载更早（`before_seq`）」「加载后续（`after_seq`）」翻页以及一键「回到原话 / 打开会话」。
   - **跨 Bot 锁序队列连续推进**：打开时锁定跨 Bot 待处理队列顺序（从总控台或单 Bot 任务页带筛选打开时尊重当前筛选范围），按剩余件数绘制叠影并显示 `queueIndex / queueTotal`；当前项作答或 409 收敛后自动聚焦底部主按钮 **「下一件：<标题>」**（按下回车即可一路顺滑处理完所有待办），全部处理完毕呈现温和完成态「都处理完了 / All caught up」。

---

## 3. 状态流转与端到端调用时序

### 3.1 工作项生命周期与 5 道完成门禁状态机

```mermaid
stateDiagram-v2
    [*] --> planned: 人类或 Bot 显式建单 (depth 1..3)
    [*] --> in_progress: 开始执行建单 / 未传 item_id 提问自动建单

    planned --> in_progress: 启动执行
    in_progress --> waiting: 等待外部事件或前置依赖 (写入 waiting_note)
    waiting --> in_progress: 上游依赖完结(done/cancelled) / 一次性等待触发 / 收到评论唤醒

    in_progress --> needs_you: 发起提问 (写入 kind=ask 评论, active_ask=open)
    waiting --> needs_you: 发起提问 (active_ask=open)
    needs_you --> needs_you: 「只补充」发普通评论 (plain=true, 不唤醒 Bot)
    needs_you --> needs_you: 同单发起新提问 (旧 open 提问自动置 superseded)

    needs_you --> in_progress: 正式作答 (ask=answered, 热/冷双模唤醒 Bot)
    needs_you --> in_progress: 强停重置主会话或改离 needs_you (ask=voided, 唤醒阻塞 AskWaiter)
    needs_you --> cancelled: 人类取消工作项 (ask=voided, 唤醒阻塞 AskWaiter)
    needs_you --> done: 人类传 force + force_reason 强关 (ask=voided, 唤醒阻塞 AskWaiter)

    in_progress --> done: 通过 5 道完成门禁 / 或人类显式传 force + force_reason 强关留痕
    planned --> cancelled: 取消任务
    in_progress --> cancelled: 取消任务
    waiting --> cancelled: 取消任务

    done --> in_progress: 人类手动重开 (清空 closed_at, 记录 status_change)
    cancelled --> in_progress: 人类手动重开 (自动重算对下游依赖的阻塞关系)
```

### 3.2 `Needs you` 同步释槽提问、原子附件作答与 `LiveDeckOverlay` 联动时序

```mermaid
sequenceDiagram
    participant Agent as Bot Run (ello ask / ask_user)
    participant Server as ello-server (WorkItem & Inbox)
    participant DB as SQLite WriteTx + Outbox
    participant SSE as Global Delta SSE (/v1/events/stream)
    participant UI as Electron UI (LiveDecisionCard / LiveDeckOverlay)

    Agent->>Server: POST /internal/v1/ask (item_id?, question, note?, options[], multi?, wait)
    Server->>DB: WriteTx：校验作用域 -> 定位或自动新建 WorkItem(needs_you) -> 旧 open 提问置 superseded -> 插入 Comment(kind=ask) & InboxItem(choice)
    DB-->>SSE: 推送 work_item 与 inbox 增量事件
    SSE-->>UI: 刷新侧栏等你处理区、会话内决策卡、总控台顶层浮出与一叠队列

    alt 同步挂起 (wait = true)
        Server->>Server: SlotReleaser 释放当前引擎并发槽，注册 AskWaiter 挂起等待
    else 异步提问 (wait = false)
        Server-->>Agent: 立即返回 work_item_id, comment_id, inbox_item_id
    end

    opt 在 LiveDeckOverlay 中查看原话上下文
        UI->>Server: GET /v1/sessions/:sid/records?around_seq=<seq>&before_limit=12&after_limit=12
        Server-->>UI: 返回锚点前后切片 -> DeckMarkdown 安全渲染并高亮原话
    end

    opt 附带图片或文件作答
        UI->>Server: POST /v1/items/:id/attachments (multipart file 或 JSON data_base64, <= 20 MiB)
        Server-->>UI: 返回沙箱附件 URI
    end

    UI->>Server: POST /v1/inbox/:inbox_id/resolve (kind="choice", selected_option_ids?, note?, attachments[], expected_revision, Idempotency-Key)
    Server->>DB: WriteTx：校验 state==pending 与附件沙箱合法性 -> 置 ask=answered & inbox=resolved -> 原子写入带附件 answer 评论 -> WorkItem 转回 in_progress
    DB-->>SSE: 推送 work_item 与 inbox 增量事件
    SSE-->>UI: 会话卡原地收敛单行回执；一叠自动聚焦「下一件」按钮

    alt AskWaiter 在线未超时 (热路径)
        Server->>Server: 重新获取引擎并发槽并唤醒 AskWaiter
        Server-->>Agent: 返回所选项、自由回复、附件与期间普通评论，原 Run 原地继续
    else 无在线 Waiter (异步提问或超时退出，冷路径)
        Server->>Agent: 经 CommentWakePort 向关联会话投递拍板结果并拉起新一轮 Run
    end
```

---

## 4. 核心领域模型与字段不变量

### 4.1 工作项树、双向依赖图、跨 Bot 共享与结构化提问评论模型

```mermaid
erDiagram
    WORK_ITEMS ||--o{ WORK_ITEMS : "parent_item_id 最多 3 层父子树"
    WORK_ITEMS ||--o{ ITEM_DEPENDENCIES : "前后置依赖 DAG (最多 32 条/单)"
    WORK_ITEMS ||--o{ WORK_ITEM_SHARES : "跨 Bot 只读/读写共享"
    WORK_ITEMS ||--o{ WORK_ITEM_COMMENTS : "1:N 时间线记录"
    WORK_ITEMS ||--o{ WORK_ITEM_LINKS : "1:N 关联会话/PR/分支/待办"
    WORK_ITEM_COMMENTS ||--o| INBOX_ITEMS : "1:1 对应 kind=ask 提问评论"

    WORK_ITEMS {
        string id PK "witem_* 前缀唯一标识"
        string parent_item_id FK "父项 ID (根项为 null)"
        int depth "1 | 2 | 3 (禁止创建第 4 层)"
        string owner_bot_id FK "当前负责 Bot ID"
        string session_id FK "关联会话 ID"
        string swarm_task_id FK "关联 Swarm 任务 ID"
        string title "工作项标题"
        string done_means "明确验收完成标准"
        string status "planned | in_progress | waiting | needs_you | done | cancelled"
        string priority "p0 | p1 | p2 | p3"
        json active_ask "当前唯一 open 提问的运行时投影 (无则为 null)"
        json verification_policy_json "可选自动化验收门禁策略 (畸形 JSON 失败关闭)"
        string latest_receipt_id "最新验收回执 ID"
        int revision "乐观锁版本号"
    }
    WORK_ITEM_COMMENTS {
        string id PK "wicmt_* 前缀唯一标识"
        string item_id FK
        string author_kind "user | bot | system"
        string author_bot_id FK "Bot 评论作者 ID (可空)"
        string kind "comment | ask | answer | status_change"
        string body "正文、背景说明或强关审计原因"
        json attachments_json "沙箱附件 URI 列表"
        json ask_json "AskPayload (comment_id, inbox_item_id, question, options[], recommended, state)"
        string reply_to_comment_id "关联提问评论 ID"
        string reply_to_question "提问标题快照"
        string created_at "创建时间"
    }
    WORK_ITEM_SHARES {
        string item_id PK "复合主键与外键"
        string bot_id FK "复合主键与外键"
        string access_level "read | write"
        string granted_by_bot_id FK
    }
    ITEM_DEPENDENCIES {
        string item_id PK "下游工作项 (复合主键)"
        string depends_on_item_id FK "上游前置工作项 (复合主键)"
    }
```

### 4.2 进入 `done` 的 5 道完成门禁（Done Gates）与解阻规则

| 门禁序号 | 校验规则 | 拦截错误码与人类强关处理 |
| :---: | :--- | :--- |
| **Gate 1：子项完结** | 名下所有第 2、3 层后代工作项均必须处于 `done` 或 `cancelled` | 未通过时统一返回 `409 WORK_ITEM_GATE_FAILED`（`40916`，明细见 `details.failed_checks`） |
| **Gate 2：前置依赖解阻** | `item_dependencies` 中全部上游前置项均处于 **`done` 或 `cancelled`**（上游取消自动解阻，不卡死下游） | 未通过时统一返回 `409 WORK_ITEM_GATE_FAILED`（`details.failed_checks` 列出未结依赖） |
| **Gate 3：无挂起交互** | 当前工作项不存在 `state = 'open'` 的未答提问，也不存在关联的 `pending` 工具审批 | 未通过时统一返回 `409 WORK_ITEM_GATE_FAILED`（`details.failed_checks` 列出挂起交互） |
| **Gate 4：Swarm 完赛** | 若关联了 `swarm_task_id`，对应 Swarm 任务组必须已全部完结且非全员取消 | 未通过时统一返回 `409 WORK_ITEM_GATE_FAILED`（`details.failed_checks` 列出未完赛任务） |
| **Gate 5：验收回执达标** | 若配置了 `verification_policy_json`，`latest_receipt_id` 对应回执必须 `exit_code == 0` 且满足独立评审要求（畸形策略 JSON 失败关闭） | 未通过时统一返回 `409 WORK_ITEM_GATE_FAILED`（`details.failed_checks` 列出校验失败项） |
| **人类 `--force` 通道** | **仅限 Public API / 终端人类调用**传入 `force = true` 与非空 `force_reason`（缺失 `force_reason` 同样返 `409 WORK_ITEM_GATE_FAILED`；Internal Agent Bridge 永久剥离 `force` 与 `force_reason`） | 放行流转至 `done`，同事务写入不可删改的 `system` 强关审计评论，将残留 `open` 提问置 `voided` 并唤醒阻塞 `AskWaiter` |

### 4.3 核心领域不变量

1. **`needs_you` 与 `open` 提问双向一一对应不变量**：禁止任何接口在无 `state = 'open'` 提问时把工作项改成 `needs_you`；同一工作项任意时刻最多 1 条 `open` 提问，新提问写入（置旧问为 `superseded`）、工作项取消或人类强关 `done`（置为 `voided`）及改离 `needs_you` 均在同一事务内终结旧提问、更新关联收件箱并唤醒阻塞 `AskWaiter`。
2. **原子附件提交与跨平台路径校验不变量**：`POST /v1/inbox/:id/resolve`（`kind = "choice"`）允许直接携带 `attachments[]` 一次落盘，服务端严格校验所有附件引用归属当前工作项沙箱且不含路径穿越、跨单 URI、查询串走私、Windows 保留设备名、尾部点空格与 NTFS ADS（`::$DATA`），`attachments: null` 一律拒绝。
3. **跨 Bot 严格作用域隔离不变量**：外部引擎经 `/internal/v1/items*` 与 Native 内置工具统一执行作用域鉴权——仅 `owner_bot_id`、其第 1–2 层祖先根负责人或 `work_item_shares(access_level='write')` 协作者具备写权限；Swarm 协作者默认仅授予只读视图。
4. **同步等待零死锁占槽与一叠纯净队列不变量**：`POST /internal/v1/ask` 携带 `wait = true` 挂起期间经 `SlotReleaser` 归还引擎并发槽；`LiveDeckOverlay` 队列严格只收纳工作项决策，绝不把 `cmd` / `browser_write` / `computer_foreground` 安全审批混入一叠批处理。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Internal Agent Bridge（供四引擎运行期调用）

- **`POST /internal/v1/ask`** / **`GET /internal/v1/ask`** / **`POST /internal/v1/ask/:inbox_item_id/cancel`**：发起绑定工作项的 `Needs you` 提问（传 `item_id` 校验 3 层祖先/Swarm 写权限，省略时自动建单；传 `--option` 时至少 2 个去重非空选项，支持 `--multi` 多选、`--wait` 超时返 `status="timeout"` 及 `--cancel-on-timeout`）；分页查询挂起/历史提问或主动撤回未答提问。
- **`GET /internal/v1/items`** / **`POST /internal/v1/items`** / **`GET /internal/v1/items/:item_id`**（返回 `dependencies`、`dependents` 与 `blocked_by_item_ids`）/ **`PATCH /internal/v1/items/:item_id`**（禁止直设 `status = "needs_you"`，服务端强制剥离 `force`/`force_reason`）/ **`DELETE /internal/v1/items/:item_id`**（仅允许删除本 Bot 自己创建的 `origin_bot_id == self` 工作项）/ **`POST /internal/v1/items/:item_id/comments`** / **`POST /internal/v1/items/:item_id/links`** / **`GET /internal/v1/items/:item_id/attachments/:attachment_id`**（支持 `?encoding=base64` 与 RFC 9110 `Range`）/ **`POST /internal/v1/items/:item_id/share`** / **`DELETE /internal/v1/items/:item_id/share/:bot_id`**。

### 5.2 Public Control Plane（供桌面端 / Web / 终端人类调用）

- **工作项 CRUD、强关/重开、双向依赖与链接**：
  - `GET /v1/items`（支持 `status`、`owner_bot_id`、`origin_bot_id`、`project_id`、`parent_item_id`、`root_only`、`q`、`cursor`、`limit`；传 `status=needs_you` 且不设 `root_only=true` 返回全 1–3 层待拍板工作项）/ `POST /v1/items` / `GET /v1/items/:item_id`（含 `children`、`dependencies`、`dependents`、`links`、`comments`、`source` 原话锚点与 `swarm_id`）/ `DELETE /v1/items/:item_id?force=false`。
  - `PATCH /v1/items/:item_id`：更新元数据、常规状态流转、终态重开为 `in_progress`，以及人类专属 `{ expected_revision, status: "done", force: true, force_reason: "..." }`。
  - `POST /v1/items/:item_id/dependencies` / `DELETE /v1/items/:item_id/dependencies/:depends_on_item_id`；`POST /v1/items/:item_id/links` / `DELETE /v1/items/:item_id/links/:link_id`。
- **原子决策裁决、普通补充评论与沙箱附件**：
  - `POST /v1/inbox/:item_id/resolve`（`kind = "choice"`）：携带 `Idempotency-Key`，支持 `{ kind: "choice", decision, selected_option_ids?, note?, attachments?, expected_revision?, decided_via? }`，单事务完成决策落盘、附件绑定与热/冷双模唤醒；重复抢答返 `409 INBOX_ALREADY_RESOLVED`（`40912`）。
  - `GET /v1/items/:item_id/comments` / `POST /v1/items/:item_id/comments`：支持 `{ author_kind, body, attachments[], reply_to_ask_id?, selected_option_id?, plain? }`；`plain = true` 仅记录普通评论，保持 `needs_you` 且不唤醒 Bot。
  - `POST /v1/items/:item_id/attachments`（支持 `multipart/form-data` 字段 `file` 或 JSON `{ filename, content_type, data_base64 }`，单文件上限 `20 MiB`）/ `GET /v1/items/:item_id/attachments/:filename`（`os.OpenRoot` 沙箱读取，支持 RFC 9110 `Range` 及 `?encoding=base64`，活跃脚本格式强制降级为 `application/octet-stream` + `Content-Disposition: attachment` + `X-Content-Type-Options: nosniff`）。

### 5.3 `ello` CLI 契约

工作项全部子命令统一经 `/v1/items*` 执行，默认输出单行紧凑确定性 JSON（空列表保留 `"items":[]` 与 `"has_more":false`，支持 `--fields` 投影、16 KiB 截断分页与 `--dry-run` 预演）：

```bash
# 1. 工作项查询、建单、更新、评论、进度汇报、附件下载、共享撤销、安全删除与人类强关
ello items list [--status planned|in_progress|needs_you|waiting|done|cancelled] [--bot <id|name>] [--parent <item_id>] [--session <sid>] [--root-only] [--q '<keyword>'] [--cursor <cur>] [--limit 1..200] [--fields <cols>]
ello items show <item_id> [--fields <cols>]
ello items create --title '...' [--description '...'] [--done-means '...'] [--owner <bot>] [--parent <item_id>] [--project <proj>] [--worktree <wt>] [--delegation <did>] [--priority p0|p1|p2|p3] [--status planned|in_progress|waiting] [--depends-on <upstream_id>]... [--idempotency-key <key>] [--dry-run]
ello items update <item_id> [--expected-revision <n>] [--status planned|in_progress|waiting|done|cancelled] [--owner <bot>] [--title '...'] [--description '...'] [--done-means '...'] [--waiting-note '...'] [--priority p0..p3] [--dry-run]
ello items comment <item_id> (--body '...' | --body-file <path>) [--attachment <uri>]... [--idempotency-key <key>] [--dry-run]
ello items progress <item_id> --percent <0-100> [--note '...'] [--dry-run]
ello items attachment get <item_id_or_url> [attachment_id] --out <file>
ello items artifacts list <item_id> [--fields <cols>]
ello items artifacts register <item_id> --path '<rel_path>' [--file '<local_file>'] [--content-type '<mime>'] [--dry-run]
ello items artifacts info <item_id> --path '<rel_path>' [--fields <cols>]
ello items share <item_id> --with <bot_id_or_name> [--access read|write] [--idempotency-key <key>] [--dry-run]
ello items unshare <item_id> --with <bot_id_or_name> [--dry-run]
ello items delete <item_id> [--force] [--yes] [--dry-run]   # Agent 仅可删 origin_bot_id == self，--force 仅限宿主机操作
ello items done <item_id> [--expected-revision <n>] [--force --reason '线上紧急止血已人工核验通过'] [--dry-run]

# 2. 发起 Needs you 拍板提问（传 --option 时至少 2 个去重非空选项；支持 --multi 多选；省略 --option 为开放式提问）
ello ask [--item <item_id>] --question '本次发版合并到哪条目标分支？' \
  --note '预发回归门禁与双平台实测已全绿，准备推送合并。' \
  --option 'dev | 合入日常集成主线' \
  --option 'release/main | 合入冻结候选发布分支' \
  --recommended 1 [--multi] [--wait] [--timeout 300] [--cancel-on-timeout] [--dry-run]

# 3. 统一审批与决策卡查询及撤回（覆盖 choice_ask / bot_offer / soul_edit / tool_approval）
ello approvals list [--kind bot_offer|choice_ask|soul_edit|tool_approval] [--state pending|all] [--cursor <cur>] [--limit 1..200] [--fields <cols>]
ello approvals show <approval_id> [--fields <cols>]
ello approvals cancel <approval_id> [--reason '阻塞已自动解除'] [--dry-run]
```

---

## 6. 关键设计取舍

1. **「会话内原位决策卡 + 全局唯一 `LiveDeckOverlay`」双出口复用同一 `DecisionInputBlock`**：用户在对话里看到提问时，最自然的动作是直接点选拍板，无需跳转页面；而当需要同时对比背景、原话上下文或一次性清空跨 Bot 积压的多个待办时，打开不改 URL 的 `LiveDeckOverlay`（左栏固定决策 + 右栏 `around_seq` 原话切片 + 锁序连续推进）效率最高。
2. **「只补充（`plain: true`）」保留 `needs_you` 且绝不提前唤醒 Bot**：用户在正式拍板前常需先补充限制条件或贴一张参考截图；保持提问 `open` 且等正式作答时再一次性打包交付，能避免触发无意义的中间追问回合。
3. **原子附件提交 + `DeckMarkdown` 零 HTML 解析器 + 4 条长动态折叠**：在 `POST /v1/inbox/:id/resolve` 单请求中直接携带 `attachments[]` 杜绝双请求半成功状态；手写线性 $O(N)$ AST 渲染器既杜绝 ReDoS 与 XSS 风险又无丢行；长动态默认折起近 4 条，让吸底决策区永远处在视线黄金区。
