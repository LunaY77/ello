# 工作项树、待你处理（Needs you）与全局总控台规范

## 1. 业务背景与概念边界

长程研发与运维任务往往跨越多个会话回合、前置依赖与协作 Bot；途中遇到无法替用户决定的架构取舍、分支选择或环境参数确认时，需要将任务显式挂起为 **待你处理（`needs_you`）**，并在拿到人类拍板结果后自动恢复执行。

在领域划分与展示架构上，本模块遵循三项明确边界：
- **业务决策（`Needs you`）100% 归属真实工作项（`WorkItem`）**：彻底废除脱离工作项的独立问卷详情页（`InboxDecisionDetail`）；所有业务提问无论来自已有工作项还是聊天中的临时发问，均落入真实工作项，在对话流仅留永久锚定的单行跳转条，统一在 **`ItemDetailView`** 时间线内展示与作答。一次性敏感命令或网页写操作授权则归属对话流内联权限审批（详见 `07` 规范），不创建工作项。
- **最多 3 层结构化拆解 + 5 道完成门禁**：工作项支持 `depth = 1..3` 父子拆解、有向无环前置依赖与跨 Bot 读写共享，并通过 5 道完成门禁防止漏关子项或跳过验证。
- **全局总控台（`/mission-control`）专注跨 Bot 列表分诊**：提供覆盖全 3 层待拍板项置顶、多 Bot 过滤与纯键盘高速批处理的列表分诊台 + 右侧推挤 `ItemDetailView` 抽屉，不做复杂节点连线拓扑画布。

**功能范围**：
- **本次覆盖**：6 态工作项状态机、3 层父子树、前置依赖解阻（含上游 `cancelled` 自动解阻）、跨 Bot `work_item_shares`、5 道完成门禁与人类 `--force --reason` 强关/终态重开、`Needs you` 四处入口联动、`ItemDetailView` 时间线提问卡与唯一吸底 `Replying to` 回复栏、同步释槽与热/冷双模唤醒、以及全局总控台分诊规则。
- **明确不做**：独立 `InboxDecisionDetail` 页面、提问卡内部嵌套第二个文本输入框、多人会签审批流、超时自动代选默认项、总控台拓扑画布与截图墙。

---

## 2. 界面布局与交互主链路

### 2.1 全局总控台（`/mission-control`）与右侧栏 `主页` 工作项视图

![全局总控台跨 Bot 列表分诊与右侧推挤详情抽屉：支持多 Bot 筛选、全层级工作项分组与 3 层子步骤进度追踪](./assets/p06-mission-control-triage.png)

![Bot 空间右侧检查器工作项详情视图：在对话旁同步检视父子步骤完成比、完成标准与沟通时间线](./assets/p06-bot-inspector-items-home.png)

1. **全局四处统一提醒与跳转入口**：
   - **左侧栏 `BotRow`**：名称下方展示暖琥珀色 `N 项待你处理`（统计该 Bot 名下全部 `status = 'needs_you'` 工作项及挂起审批）。
   - **对话流单行锚定入口（`NeedsYouInlinePrompt`）**：在产生提问的对话轮次原位渲染 `38px` 中性单行条（左 `7px` 暖琥珀圆点 + 粗体 `Needs you` + 单行问题标题 + 右 `↗`），不随滚动吸底，作答后原位保留为已答复态。
   - **右侧栏 `主页` 页签（图二）**：页签亮待处理角标，工作项在列表中置顶于「待你处理」分组。
   - **全局总控台 `/mission-control`（图一）**：由后端独立按 `status = 'needs_you'` 拉取全量待拍板项，**覆盖 `depth = 1..3` 全部层级且不受首页 50 条分页截断**（第 2、3 层子项附 `↳ <父项标题>` 面包屑浮出置顶）；筛选栏同时包含名下仍有活跃工作项的已暂停 Bot（标注「已暂停」）。
   - **统一落地与键盘分诊**：点击上述任意入口或系统桌面通知，均打开目标工作项的 **`ItemDetailView`**；在总控台支持五重输入法/弹层键盘守卫下的 `j / k` 换行、`B` 键按 Bot 过滤、`Enter` 展开右侧可拖拽调宽（`300–680px`）的详情抽屉、`Esc` 单次干净关闭抽屉并将焦点归还当前列表行（`stopPropagation` 防重复触发）。

### 2.2 `ItemDetailView` 时间线提问卡与唯一吸底 `Replying to` 输入栏

> 注：以下为已锁定定稿的 `ItemDetailView` 时间线提问卡与吸底单输入框组件结构（待 `Needs you` 统一改造代码合入 `dev` 后补截该局部真机状态图）。

```text
┌─ ItemDetailView ──────────────────────────────────────────────────────────┐
│ ← 返回列表                              [● 待你处理 Needs you ▾]  [⋯]     │
│ #1RGM  统一桌面端服务发现、Ed25519 配对与多主机实时切换                     │
│ 负责人: 全栈主力工程师 · 项目: ello-core · 前置依赖: #TRN9 (已完成)        │
├───────────────────────────────────────────────────────────────────────────┤
│ 时间线 (Timeline)                                                          │
│                                                                           │
│  ┌─ 全栈主力工程师 · ● Needs you ──────────────────────────── 10:12 ───┐  │
│  │ 预发 23 项回归门禁与双平台实测已全绿，准备推送合并。                 │  │
│  │ [附件缩略图: smoke-report.png]                                       │  │
│  │                                                                      │  │
│  │ 本次发布合并到哪条目标分支？                                         │  │
│  │  ┌────────────────────────────────────────────────────────────────┐  │  │
│  │  │ 1  dev · 合入日常集成主线                              [推荐]  │  │  │
│  │  └────────────────────────────────────────────────────────────────┘  │  │
│  │  ┌────────────────────────────────────────────────────────────────┐  │  │
│  │  │ 2  release/v1.0 · 合入冻结候选发布分支                         │  │  │
│  │  └────────────────────────────────────────────────────────────────┘  │  │
│  │  ┌────────────────────────────────────────────────────────────────┐  │  │
│  │  │ 3  其他… (点击聚焦底部唯一输入框自由填写或附图)                │  │  │
│  │  └────────────────────────────────────────────────────────────────┘  │  │
│  └──────────────────────────────────────────────────────────────────────┘  │
├───────────────────────────────────────────────────────────────────────────┤
│  ● 回复：本次发布合并到哪条目标分支？                                [×]  │
│ ┌───────────────────────────────────────────────────────────────────────┐ │
│ │ [+ 附件]  回复或直接点选上方选项（Shift+点击选项可预填补充）…    [↑] │ │
│ └───────────────────────────────────────────────────────────────────────┘ │
└───────────────────────────────────────────────────────────────────────────┘
```

1. **时间线内嵌提问卡（卡内零输入框）**：
   - 工作项顶部状态胶囊显示暖琥珀色 `● 待你处理`；时间线末尾渲染 `kind = 'ask'` 评论卡，上方为支持 Markdown 与图片/文件附件的背景说明（`note`），下方为加粗问题标题（`question`）及编号选项 `1..N` 与 `N+1 其他…`（开放式提问不传预设选项时仅展示背景与加粗问题）。
   - **全页仅保留最底部唯一的评论输入框**，彻底移除提问卡内部嵌套的第二个小输入框。
2. **吸底 `Replying to` 绑定与三种人类交互动作**：
   - 只要 `item.active_ask != null`，底部评论框上方自动挂载 `● 回复：<问题标题> ×` 提示条：
     1. **一键点选作答**：单击预设选项（或未聚焦输入框时按数字键 `1`–`9`）立即防连点禁用并提交；`Shift + 点击` 预设项则将选项文案预填至底部输入框并聚焦，供补充附言后发出。
     2. **自由文本 / 带附件作答**：点击 `其他…`（或按数字键 `N+1`）自动聚焦底部输入框；直接打字、粘贴图片或点 `+` 上传附件后回车即正式作答。
     3. **暂不拍板、先留普通补充评论**：点击提示条右侧 `×` 临时解除答复绑定（占位文案切回「添加评论…」），发出的评论以 `plain = true` 仅追加至时间线，**保持 `needs_you` 状态与原提问激活，且绝不提前唤醒 Bot**，待最终正式作答时连同补充评论一并交给 Bot；点击上方提问卡可随时重新挂回 `回复：` 提示条。
3. **作答后原地折叠与恢复**：
   - 作答落盘后，工作项自动转回 `in_progress`，原提问卡原地折叠为单行 `已答复 <问题标题>`（点击可展开回看原选项，被新提问顶替的旧卡标为「已被新提问取代」），用户回答顶部附 `↳ <问题标题>` 引用锚点（点击滚回高亮原提问卡），吸底栏恢复普通评论态。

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
    needs_you --> in_progress: 强停重置主会话 (ask=voided, 写系统备注防孤儿单)
    needs_you --> cancelled: 人类取消工作项 (ask=voided, 解除阻塞 AskWaiter)

    in_progress --> done: 通过 5 道完成门禁 / 或人类显式传 force + reason 强关留痕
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

    UI->>Server: POST /v1/items/:id/comments (reply_to_ask_id, selected_option_id?, body?, attachments[], plain=false)
    Server->>DB: WriteTx：校验 ask.state == open (若已被他端处理则返 409) -> 置 ask=answered & inbox=resolved -> 插入带引用 answer 评论 -> WorkItem 转回 in_progress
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
        json active_ask "当前唯一 open 提问投影 (无则为 null)"
        json verification_policy_json "可选自动化验收门禁策略"
        string latest_receipt_id "最新验收回执 ID"
        int revision "乐观锁版本号"
    }
    WORK_ITEM_COMMENTS {
        string id PK "wicmt_* 前缀唯一标识"
        string item_id FK
        string author_kind "user | bot | system"
        string kind "comment | ask | answer | status_change"
        string body "正文、背景说明或强关审计原因"
        json attachments_json "沙箱附件 URI 列表"
        json ask_json "AskPayload (question, options[], recommended, state, inbox_item_id)"
        string reply_to_comment_id "关联提问评论 ID"
        string reply_to_question "提问标题快照"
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
| **Gate 5：验收回执达标** | 若配置了 `verification_policy_json`，`latest_receipt_id` 对应回执必须 `exit_code == 0` 且满足评审要求 | 未通过时统一返回 `409 WORK_ITEM_GATE_FAILED`（`details.failed_checks` 列出校验失败项） |
| **人类 `--force` 通道** | **仅限 Public API / 终端人类调用**传入 `force = true` 与非空 `force_reason`（Internal Agent Bridge 永久禁用 `force`） | 放行流转至 `done`，同事务写入不可删改的 `system` 强关原因评论 |

### 4.3 核心领域不变量

1. **`needs_you` 与 `open` 提问双向一一对应不变量**：禁止任何接口或工具在无 `state = 'open'` 提问时把工作项改成 `needs_you`；同一工作项任意时刻最多存在 1 条 `open` 提问，新提问写入、工作项取消或主会话强停重置均必须在同一事务内终结旧 `open` 提问并同步更新 `active_ask`。
2. **跨 Bot 严格作用域隔离不变量**：无论是外部引擎经 `/internal/v1/items*` 还是 Native 引擎内置 `item_*` 工具，均统一执行作用域鉴权——仅当前工作项 `owner_bot_id`、其第 1–2 层祖先根负责人或 `work_item_shares(access_level='write')` 协作者具备写权限；Swarm 协作者默认仅授予只读视图，严禁跨 Bot 越权篡改他人私有工作项。
3. **预设选项零篡改不变量**：当 Agent 发起无选项开放式提问（`options = []`）时，后端原样保存空数组供人类在吸底框自由输入或贴图回答，严禁后端私自塞入 `["Approve", "Deny"]`。
4. **同步等待零死锁占槽不变量**：`POST /internal/v1/ask` 携带 `wait = true` 阻塞期间，必须经 `SlotReleaser` 归还当前引擎并发槽，防止多个 Bot 同时等待人类拍板时耗尽全局并发上限导致其他会话饥饿。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Internal Agent Bridge（供四引擎运行期调用）

- **`POST /internal/v1/ask`** / **`GET /internal/v1/ask`**：发起绑定工作项（或自动建单）的 `Needs you` 提问并可选挂起等待，查询提问列表（支持 `state`、`cursor`、`limit 1..200`，每项必含 `work_item_id` 与 `comment_id`）。
- **`GET /internal/v1/items`** / **`POST /internal/v1/items`** / **`GET /internal/v1/items/:item_id`** / **`PATCH /internal/v1/items/:item_id`**（禁止传 `status="needs_you"` 或 `force=true`）/ **`POST /internal/v1/items/:item_id/comments`** / **`POST /internal/v1/items/:item_id/links`** / **`POST /internal/v1/items/:item_id/share`**。

### 5.2 Public Control Plane（供桌面端 / Web / 终端人类调用）

- **工作项 CRUD、强关/重开、依赖与共享**：
  - `GET /v1/items`（支持 `status`、`owner_bot_id`、`origin_bot_id`、`project_id`、`parent_item_id`、`root_only`、`q`、`cursor`、`limit`；当传 `status=needs_you` 且不设 `root_only=true` 时直接返回全 1–3 层待拍板工作项）/ `POST /v1/items` / `GET /v1/items/:item_id` / `DELETE /v1/items/:item_id?force=false`。
  - `PATCH /v1/items/:item_id`：支持更新元数据、常规状态流转、终态重开为 `in_progress`、以及人类专属 `{ status: "done", force: true, force_reason: "..." }`。
  - `POST /v1/items/:item_id/dependencies` / `DELETE /v1/items/:item_id/dependencies/:depends_on_item_id`。
  - `POST /v1/items/:item_id/share` / `DELETE /v1/items/:item_id/share/:bot_id`：授予或撤销跨 Bot `read | write` 共享。
- **时间线正式作答、普通评论与沙箱附件**：
  - `GET /v1/items/:item_id/comments` / `POST /v1/items/:item_id/comments`（携带 `reply_to_ask_id` 且 `plain != true` 执行正式拍板恢复；`plain = true` 仅记普通评论不唤醒；重复抢答返 `409 CONFLICT`；`POST /v1/inbox/:id/resolve` 对 `choice` 委托同一事务执行）。
  - `POST /v1/items/:item_id/attachments` / `GET /v1/items/:item_id/attachments/:filename`：经 `os.Root` 沙箱与 MIME/大小校验的评论图片及文件存取。

### 5.3 `ello` CLI 契约

```bash
# 1. 工作项全生命周期、前置依赖、跨 Bot 共享与人类强制完结
ello items list [--status needs_you|in_progress|all] [--owner <bot>] [--project <proj>] [--json|--text]
ello items show <item_id> [--json|--text]
ello items create --title '...' [--parent <item_id>] [--done-means '...'] [--priority p1] [--json|--text]
ello items update <item_id> [--status in_progress|waiting] [--waiting-note '...'] [--title '...']
ello items comment <item_id> --text '...' [--attachment ./spec.png]
ello items deps add <item_id> --depends-on <upstream_id>
ello items deps rm <item_id> --depends-on <upstream_id>
ello items share <item_id> --with <target_bot> --access <read|write>
ello items unshare <item_id> --with <target_bot>
ello items done <item_id> [--force --reason '线上紧急止血已人工核验通过']

# 2. 发起 Needs you 拍板提问与状态自查（Native 内置 ask_user 工具参数 1:1 对齐）
ello ask [--item <item_id>] --question '本次发布合并到哪条目标分支？' \
  --note '预发 23 项回归门禁已全绿。' \
  --option 'dev | 合入日常集成主线' \
  --option 'release/v1.0 | 合入冻结候选分支' \
  --recommended 1 --wait

ello ask list [--state pending|resolved|all] [--limit 1..200] [--cursor <cur>] [--json|--text]
```

---

## 6. 关键设计取舍

1. **废除 `InboxDecisionDetail` 与卡内第二输入框，统一为「时间线提问卡 + 唯一吸底输入栏」**：把业务提问放回工作项时间线能让用户在拍板前直接上下滚动核对历史进展与子步骤，全页仅留一个底部输入框则彻底消除双输入框抢焦点与附件上传割裂。
2. **点掉 `×` 发普通补充评论不提前唤醒 Bot**：用户在正式选定方案前常想先随手记一句限制条件或贴一张参考图；若普通评论立刻把未拿到决定的 Bot 唤醒，只会造成一次无意义的空跑追问，攒到正式拍板时一并唤醒最高效。
3. **上游 `cancelled` 自动解阻 + 仅向人类开放 `--force --reason` 强关**：需求裁剪取消某个前置子任务属于常态，自动解阻可避免下游任务链死锁；同时锁死 Agent 的 5 道完成门禁、仅允许人类带必填原因强关并写入系统审计时间线，兼顾自动化纪律与现场应急灵活性。
