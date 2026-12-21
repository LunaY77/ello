# 工作项树、待你处理（Needs you）与全局总控台规范

## 1. 业务背景与概念边界

长程研发与运维任务往往跨越多个会话回合、前置依赖与协作 Bot；途中遇到无法替用户决定的架构取舍、分支选择或环境参数确认时，需要将任务显式挂起为 **待你处理（`needs_you`）**，并在拿到人类拍板结果后自动恢复执行。

在领域划分与展示架构上，本模块遵循三项明确边界：
- **业务决策（`Needs you`）100% 归属真实工作项（`WorkItem`）**：彻底废除脱离工作项的独立问卷详情页（`InboxDecisionDetail`）；所有业务提问无论来自已有工作项还是聊天中的临时发问，均落入真实工作项，在对话流仅留永久锚定的单行跳转条，统一在 **`ItemDetailView`** 时间线内展示与作答。一次性敏感命令或网页写操作授权则归属对话流内联权限审批（详见 `07` 规范），不创建工作项。
- **最多 3 层结构化拆解 + 5 道完成门禁**：工作项支持 `depth = 1..3` 父子拆解、有向无环前置依赖与跨 Bot 读写共享，并通过 5 道完成门禁防止漏关子项或跳过验证。
- **全局总控台（`/mission-control`）专注跨 Bot 列表分诊**：提供覆盖全 3 层待拍板项置顶、多 Bot 过滤与纯键盘高速批处理的列表分诊台 + 右侧推挤 `ItemDetailView` 抽屉，不做复杂节点连线拓扑画布。

**功能范围**：
- **本次覆盖**：6 态工作项状态机与右栏 5 组列表（含「已规划」`planned` 分组）、3 层父子树、前置依赖解阻（含上游 `cancelled` 自动解阻）、跨 Bot `work_item_shares`（含共享撤销）、5 道完成门禁与人类 `--force --reason` 强关/终态重开、低干扰 `Needs you` 四态与运行中底部 `34px` 锚条、`ItemDetailView` 时间线提问卡、评论与回复框 `56×56px` 图片缩略图预览与唯一吸底 `Replying to` 回复栏、同步释槽与热/冷双模唤醒、以及全局总控台分诊规则。
- **明确不做**：独立 `InboxDecisionDetail` 页面、提问卡内部嵌套第二个文本输入框、多人会签审批流、超时自动代选默认项、总控台拓扑画布与截图墙。

---

## 2. 界面布局与交互主链路

### 2.1 全局总控台（`/mission-control`）与四处统一入口

![全局总控台跨 Bot 列表分诊与右侧推挤 ItemDetailView 抽屉：顶置覆盖全 3 层的 Needs you 待拍板项（含第 2 层子项父级面包屑），并在右侧抽屉原位呈现时间线提问卡、推荐胶囊徽标与底部唯一回复栏](./assets/p06-mission-control-triage.png)

1. **全局四处统一提醒与跳转入口**：
   - **左侧栏 `BotRow`**：名称下方展示暖琥珀色 `N 项待处理`（统计该 Bot 名下全部 `status = 'needs_you'` 工作项及挂起审批）。
   - **对话流低干扰四态单行提示与底部 `34px` 锚条（`NeedsYouInlinePrompt`）**：
     - 对话流原位严格按 4 种状态呈现：`pending` 为 `36–38px` 轻中性底整行可点按钮（左 `7px` 暖琥珀实心圆点 + 暖琥珀粗体 `Needs you` + 单行截断问题标题 + 右 `↗`，零大面积琥珀铺底）；`answered` 为 `32–34px` 安静中性单行 `✓ 已答复 · <标题> → <答案>`；`superseded` 折叠为无框单行 `▸ N 条旧提问已被取代`；`voided` 为无框极弱单行 `⊘ 已作废 · <标题>`（点击仍可查看详情）。
     - 仅在**会话运行中**（`running` / `waiting_for_peer` / `queued`）且存在未答提问时，Composer 顶部（`ComposerQueueBar` 上方）才停靠固定 **`34px`** 纯中性底（`bg-card`）底部锚条，一键直达 `ItemDetailView`；会话空闲完结后锚条撤除，提示留在回合尾部卡片，二者互斥。
   - **右侧栏 `主页` 页签（含「已规划」分组）**：页签亮待处理数字角标；工作项清单严格按 5 个状态分组依次展示——**`待你处理 (needs_you)` → `进行中 (in_progress)` → `等待中 (waiting)` → `已规划 (planned)` → `已结束 (closed)`**，点击任意行或对话流提示条直接展开 **`ItemDetailView`**。
   - **全局总控台 `/mission-control`（上图）**：由后端独立按 `status = 'needs_you'` 拉取全量待拍板项，**覆盖 `depth = 1..3` 全部层级且不受首页 50 条分页截断**（第 2、3 层子项附 `↳ <父项标题>` 面包屑浮出置顶）；筛选栏同时包含名下仍有活跃工作项的已暂停 Bot（标注「已暂停」）。
   - **统一落地与键盘分诊**：点击上述任意入口或系统桌面通知，均打开目标工作项的 **`ItemDetailView`**（绝不跳转旧式独立问卷页）；在总控台支持五重输入法/弹层键盘守卫下的 `j / k` 换行、`B` 键按 Bot 过滤、`Enter` 展开右侧可拖拽调宽（`300–680px`）的详情抽屉、`Esc` 单次干净关闭抽屉并将焦点归还当前列表行（`stopPropagation` 防重复触发）。

### 2.2 `ItemDetailView` 时间线提问卡与唯一吸底 `Replying to` 输入栏

![Bot 空间与右侧 ItemDetailView 联动：左栏提示待处理计数，对话流原位锚定单行 NeedsYouInlinePrompt，右侧检查器完整呈现工作项元信息、子项进度、时间线提问卡、推荐胶囊徽标、1..N 选项按钮与底部唯一「回复：」输入栏](./assets/p06-bot-inspector-items-home.png)

1. **时间线内嵌提问卡（卡内零输入框）**：
   - 工作项顶部状态下拉胶囊显示暖琥珀色 `● 待你处理`；时间线末尾渲染 `kind = 'ask'` 评论卡（`ItemDetailViewAskCard`），顶部展示 Bot 头像、名称与暖琥珀 `● 待你处理` 徽标，中间为背景说明（`body`）与附件列表，下方为加粗问题标题（`question`）及编号选项 `1..N`（推荐项带 **`推荐`** 胶囊徽标）与 `N+1 其他…` 按钮；开放式提问（`options = []`）时展示单枚虚线动作条「在下方输入答复或附上文件…」，点击直接聚焦底部输入框。
   - **全页仅保留最底部唯一的评论输入框**，彻底消除提问卡内部嵌套第二个文本输入框。
2. **吸底 `Replying to` 绑定与三种人类交互动作**：
   - 只要工作项存在未答提问（`active_ask != null`）且未手动收起提示条，底部评论框上方自动挂载 `● 回复：<问题标题> ×` 提示条：
     1. **一键点选作答**：单击预设选项（或在非编辑焦点的详情页内按数字键 `1`–`9`）立即防连点禁用并提交（直接传 `selected_option_id`，不重复拼接选项文案进 `body`）；`Shift + 点击`（或 `Alt + 点击`）预设项则将 `<选项标题> — ` 预填至底部输入框并聚焦，供补充附言后发出。
     2. **自由文本 / 带附件作答（`56×56px` 图片缩略图预览）**：点击 `其他…`（或按数字键 `N+1`）自动聚焦底部输入框；支持直接输入文字、粘贴/拖拽文件或点 `+` 经 `POST /v1/items/:item_id/attachments` 上传图片与文件（单文件上限 `20 MiB`）后回车提交。回复框待发附件条与已发出评论附件区与主对话保持一致视觉规格：图片（PNG / JPEG / GIF / WebP / AVIF）渲染 **`56×56px`（`size-14`）** 圆角缩略图，左下角带 `#1` / `#2` 编号微标、右上角带移除钮，点击弹出全局 `ImageLightboxModal`（自动避让 Electron 原生浏览器视口）；非图片文件渲染 `h-14` 齐平文件芯片，上传中展示 `size-14` 脉冲骨架块。
     3. **暂不拍板、先留普通补充评论**：点击提示条右侧 `×` 隐藏回复条（占位文案切为「发表普通评论（保留待你处理状态）…」），发出的评论携带 **`plain = true`** 仅追加至时间线，**保持 `needs_you` 状态与原提问 `open`，且绝不提前唤醒 Bot**，待最终正式作答时由后端一并收集期间普通评论转交 Bot；点击提问卡右下角「答复此提问」可随时重新挂回 `回复：` 提示条。
   - **弹层安全 `Esc` 守卫**：当工作项内下拉菜单或弹层处于打开态时，`Esc` 仅关闭当前弹层；若底部输入框已有草稿或待发附件，首次 `Esc` 仅失焦不丢草稿；否则干净返回列表或关闭抽屉。
3. **作答、取代与作废后的原地折叠**：
   - 正式作答落盘后，工作项自动转回 `in_progress`（若无其他未决挂起项），原提问卡原地折叠为单行 `已答复 <问题标题>`（被同单新提问覆盖的旧卡折叠为 `已被新提问取代 <问题标题>`，因工作项取消/强关/改状态而失效的卡折叠为 `提问已作废 <问题标题>`，点击均可展开回看），用户答复卡顶部附 `↳ <问题标题>` 引用锚点（点击滚回高亮原提问卡），吸底栏恢复普通评论态；多端并发抢答时返回 `409 INBOX_ALREADY_RESOLVED`（`40912`），前端弹出提示并自动刷新至最新状态。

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
    needs_you --> needs_you: 点掉 x 发普通评论 (plain=true, 不唤醒 Bot)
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

### 3.2 `Needs you` 同步释槽提问、并发幂等作答与热/冷双模唤醒时序

```mermaid
sequenceDiagram
    participant Agent as Bot Run (ello ask / ask_user)
    participant Server as ello-server (WorkItem & Inbox)
    participant DB as SQLite WriteTx + Outbox
    participant SSE as Global Delta SSE (/v1/events/stream)
    participant UI as Electron UI (Transcript & ItemDetailView)

    Agent->>Server: POST /internal/v1/ask (item_id?, question, note?, options[], wait)
    Server->>DB: WriteTx：校验作用域 -> 定位或自动新建 WorkItem(needs_you) -> 旧 open 提问置 superseded -> 插入 Comment(kind=ask) & InboxItem(choice)
    DB-->>SSE: 推送 work_item 与 inbox 增量事件
    SSE-->>UI: 刷新左栏计数、对话流单行锚点、总控台顶层浮出与 ItemDetailView 吸底栏

    alt 同步挂起 (wait = true)
        Server->>Server: SlotReleaser 释放当前引擎并发槽，注册 AskWaiter 挂起等待
    else 异步提问 (wait = false)
        Server-->>Agent: 立即返回 work_item_id, comment_id, inbox_item_id
    end

    opt 附带图片或文件作答
        UI->>Server: POST /v1/items/:id/attachments (multipart file 或 JSON data_base64, <= 20 MiB)
        Server-->>UI: 返回沙箱附件 URI (WorkItemAttachmentView)
    end

    UI->>Server: POST /v1/items/:id/comments (reply_to_ask_id, selected_option_id?, body?, attachments[], plain=false)
    Server->>DB: WriteTx：校验 ask.state == open (已处理返 409 INBOX_ALREADY_RESOLVED) -> 置 ask=answered & inbox=resolved -> 插入带引用 answer 评论 -> WorkItem 转回 in_progress
    DB-->>SSE: 推送 work_item 与 inbox 增量事件
    SSE-->>UI: 折叠原提问卡、上墙答复评论、收起 Replying to 提示条

    alt AskWaiter 在线未超时 (热路径)
        Server->>Server: 重新获取引擎并发槽并唤醒 AskWaiter
        Server-->>Agent: 返回所选项、自由回复与期间补充评论，原 Run 原地继续
    else 无在线 Waiter (异步提问或 --wait 已超时退出，冷路径)
        Server->>Agent: 经 CommentWakePort 向关联会话投递拍板结果并拉起新一轮 Run
    end
```

---

## 4. 核心领域模型与字段关系

### 4.1 工作项树、依赖图、跨 Bot 共享与结构化提问评论模型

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
        json active_ask "当前唯一 open 提问的 API 运行时投影 (无则为 null)"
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

1. **`needs_you` 与 `open` 提问双向一一对应不变量**：禁止任何接口或工具在无 `state = 'open'` 提问（或挂起关联收件箱项）时把工作项改成 `needs_you`；同一工作项任意时刻最多存在 1 条 `open` 提问，新提问写入（置旧问为 `superseded`）、工作项取消或人类强关 `done`（置为 `voided`）以及手动改离 `needs_you` 均必须在同一事务内终结旧 `open` 提问、更新关联收件箱状态并立即唤醒被阻塞的 `AskWaiter`。
2. **跨 Bot 严格作用域隔离不变量**：无论是外部引擎经 `/internal/v1/items*` 还是 Native 引擎内置 `item_*` 工具，均统一执行作用域鉴权——仅当前工作项 `owner_bot_id`、其第 1–2 层祖先根负责人或 `work_item_shares(access_level='write')` 协作者具备写权限；Swarm 协作者默认仅授予只读视图，严禁跨 Bot 越权篡改他人私有工作项。
3. **预设选项零篡改不变量**：当 Agent 发起无选项开放式提问（`options = []`）时，后端原样保存空数组供人类在吸底框自由输入或贴图回答，严禁后端私自塞入 `["Approve", "Deny"]`。
4. **同步等待零死锁占槽不变量**：`POST /internal/v1/ask` 携带 `wait = true` 阻塞期间，必须经 `SlotReleaser` 归还当前引擎并发槽，防止多个 Bot 同时等待人类拍板时耗尽全局并发上限导致其他会话饥饿。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Internal Agent Bridge（供四引擎运行期调用）

- **`POST /internal/v1/ask`** / **`GET /internal/v1/ask`** / **`POST /internal/v1/ask/:inbox_item_id/cancel`**：发起绑定工作项（传 `item_id` 覆盖 3 层祖先/Swarm 写权限校验，省略时自动建单；传 `--option` 时至少 2 个去重非空选项，支持 `--multi` 多选、同步 `--wait` 超时返回 `status="timeout"` 及可选 `--cancel-on-timeout` 超时自动撤回）的 `Needs you` 提问并可选同步挂起等待；列表查询支持 `state=pending|resolved|ignored|superseded|all`、`cursor`、`limit 1..200`；`cancel` 支持发起方 Bot 主动撤回未答提问。
- **`GET /internal/v1/items`** / **`POST /internal/v1/items`** / **`GET /internal/v1/items/:item_id`**（响应 `dependencies` 数组与 `blocked_by_item_ids`）/ **`PATCH /internal/v1/items/:item_id`**（`expected_revision` 可选自动获取重试，允许带未完成前置依赖推进至 `in_progress` 而仅在流转 `done` 时执行依赖完成门禁，禁止直设 `status = "needs_you"`，服务端强制清空 `force`/`force_reason`）/ **`DELETE /internal/v1/items/:item_id`**（仅允许删除本 Bot 自己创建的 `origin_bot_id == self` 工作项，人类或跨 Bot 工作项返 `403 WORK_ITEM_SCOPE_FORBIDDEN`）/ **`POST /internal/v1/items/:item_id/comments`** / **`POST /internal/v1/items/:item_id/links`** / **`GET /internal/v1/items/:item_id/attachments/:attachment_id`**（支持 `?encoding=base64` 与 RFC 9110 `Range`）/ **`POST /internal/v1/items/:item_id/share`** / **`DELETE /internal/v1/items/:item_id/share/:bot_id`**。

### 5.2 Public Control Plane（供桌面端 / Web / 终端人类调用）

- **工作项 CRUD、强关/重开、依赖与链接**：
  - `GET /v1/items`（支持 `status`、`owner_bot_id`、`origin_bot_id`、`project_id`、`parent_item_id`、`root_only`、`q`、`cursor`、`limit`；传 `status=needs_you` 且不设 `root_only=true` 时返回全 1–3 层待拍板工作项）/ `POST /v1/items` / `GET /v1/items/:item_id` / `DELETE /v1/items/:item_id?force=false`。
  - `PATCH /v1/items/:item_id`：支持更新元数据、常规状态流转、终态重开为 `in_progress`、以及人类专属 `{ expected_revision, status: "done", force: true, force_reason: "..." }`（取消、强关或改离 `needs_you` 时同事务将 `open` 提问置 `voided` 并唤醒阻塞 `AskWaiter`）。
  - `POST /v1/items/:item_id/dependencies` / `DELETE /v1/items/:item_id/dependencies/:depends_on_item_id`。
  - `POST /v1/items/:item_id/links` / `DELETE /v1/items/:item_id/links/:link_id`。
- **时间线正式作答、普通评论与沙箱附件**：
  - `GET /v1/items/:item_id/comments` / `POST /v1/items/:item_id/comments`（支持 `author_kind`、`body`、`attachments[]`、`reply_to_ask_id`、`selected_option_id`、`plain`；携带 `reply_to_ask_id` 且 `plain != true` 执行单事务正式拍板与热/冷唤醒；`plain = true` 仅记普通评论不改 `needs_you` 且不唤醒 Bot；重复抢答返 `409 INBOX_ALREADY_RESOLVED`；`POST /v1/inbox/:item_id/resolve` 对 `kind = "choice"` 委托同一事务执行）。
  - `POST /v1/items/:item_id/attachments`（支持 `multipart/form-data` 表单字段 `file` 或 JSON `{ filename, content_type, data_base64 }`，单文件上限 `20 MiB`，返回 `WorkItemAttachmentView` 与沙箱 `uri`）/ `GET /v1/items/:item_id/attachments/:filename`（`os.OpenRoot` 沙箱读取，支持 RFC 9110 `Range` 返回 `200 / 206 / 416` 及 `?encoding=base64`，对 `.svg`/`.html`/`.xml`/`.js` 等活跃格式降级为 `application/octet-stream` + `Content-Disposition: attachment` + `X-Content-Type-Options: nosniff` 防同源 XSS）。

### 5.3 `ello` CLI 契约

```bash
# 1. 工作项查询、建单、更新、评论、进度汇报、附件下载、共享撤销、安全删除与人类强关
ello items list [--status planned|in_progress|needs_you|waiting|done|cancelled] [--parent <item_id>] [--root-only] [--q '<keyword>'] [--cursor <cur>] [--limit 1..200] [--json|--text]
ello items show <item_id> [--json|--text]   # JSON 依赖字段精确键名为 dependencies 与 blocked_by_item_ids
ello items create --title '...' [--description '...'] [--done-means '...'] [--owner <bot>] [--parent <item_id>] [--project <proj>] [--worktree <wt>] [--swarm-task <tid>] [--priority p0|p1|p2|p3] [--status planned|in_progress|waiting] [--depends-on <upstream_id>]... [--json|--text]
ello items update <item_id> [--expected-revision <n>] [--status planned|in_progress|waiting|done|cancelled] [--owner <bot>] [--title '...'] [--description '...'] [--done-means '...'] [--waiting-note '...'] [--priority p0..p3] [--json|--text]
ello items comment <item_id> (--body '...' | --body-file <path>) [--attachment <uri>]... [--json|--text]
ello items progress <item_id> --percent <0-100> [--note '...'] [--json|--text]
ello items attachment get <item_id_or_url> [attachment_id] --out <file> [--json|--text]
ello items share <item_id> --with <bot_id_or_name> [--access read|write] [--json|--text]
ello items unshare <item_id> --with <bot_id_or_name> [--json|--text]
ello items delete <item_id> [--force] [--json|--text]   # Agent 仅可删 origin_bot_id == self，--force 仅限宿主机人类操作
ello items done <item_id> [--expected-revision <n>] [--force --reason '线上紧急止血已人工核验通过'] [--json|--text]

# 2. 发起、列表查询与取消 Needs you 拍板提问（传 --option 时至少 2 个去重非空选项；支持 --multi 多选；--wait 超时返回 status="timeout"，可选 --cancel-on-timeout 自动撤回；省略 --option 为开放式提问）
ello ask [--item <item_id>] --question '本次发版合并到哪条目标分支？' \
  --note '预发 23 项回归门禁与双平台实测已全绿，准备推送合并。' \
  --option 'dev | 合入日常集成主线' \
  --option 'release/v1.0 | 合入冻结候选发布分支' \
  --recommended 1 [--multi] [--wait] [--timeout 300] [--cancel-on-timeout] [--json|--text]

ello ask list [--state pending|resolved|ignored|superseded|all] [--cursor <cur>] [--limit 1..200] [--json|--text]
ello ask cancel <inbox_item_id> [--reason '阻塞已自动解除'] [--json|--text]
```

---

## 6. 关键设计取舍

1. **废除 `InboxDecisionDetail` 与卡内第二输入框，统一为「时间线提问卡 + 唯一吸底输入栏」**：把业务提问放回工作项时间线能让用户在拍板前直接上下滚动核对历史进展与子步骤，全页仅留一个底部输入框则彻底消除双输入框抢焦点与附件上传割裂。
2. **点掉 `×` 发普通补充评论不提前唤醒 Bot**：用户在正式选定方案前常想先随手记一句限制条件或贴一张参考图；若普通评论立刻把未拿到决定的 Bot 唤醒，只会造成一次无意义的空跑追问，攒到正式拍板时一并唤醒最高效。
3. **上游 `cancelled` 自动解阻 + 仅向人类开放 `--force --reason` 强关**：需求裁剪取消某个前置子任务属于常态，自动解阻可避免下游任务链死锁；同时锁死 Agent 的 5 道完成门禁、仅允许人类带必填原因强关并写入系统审计时间线，兼顾自动化纪律与现场应急灵活性。
