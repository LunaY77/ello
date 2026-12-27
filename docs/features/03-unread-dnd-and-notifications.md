# 03 · 未读计量、免打扰与原生通知路由

## 1. 设计背景与边界

在多 Bot 并发协作环境里，后台可能同时跑着代码测试、定时巡检、跨 Bot 委派与需要人类立即拍板的权限审批。如果通知与未读系统缺乏严密的分级口径，就会陷入两难：要么所有后台完成与旁问动态无差别弹窗，逼得用户直接关掉操作系统通知权限；要么用户开会期间打开免打扰（DND），结果把阻塞关键发布流的高危命令审批或 `needs_you` 业务提问也一并吞掉，导致任务空等数小时。

本方案负责定义全栈一致的注意力信号计算、免打扰过滤与桌面原生通知回跳机制，边界涵盖：

- **全端统一的「未静音未读会话」计量口径**：服务端 `hydrateBots`、侧栏徽标、文件夹批量已读与系统 Dock / 任务栏角标严格共用同一判定条件；
- **P0 / P1 / P2 三级通知模型与 P0 免打扰穿透**：区分必须人工介入的阻塞/故障（P0）、协作回复与运行完成（P1）及常规状态更新（P2），默认允许 P0 穿透免打扰；
- **手动长开 / 倒计时 / 跨午夜定时三种 DND 状态机**：支持「至明早 08:00」与跨午夜时间窗（如 `22:00 – 08:00`）纯函数实时求值；
- **含真实上下文摘要的 Electron 原生通知与精准点击路由**：剥离 `@` 显示前缀、追平会话尾部记录提取真实问题或错误详情，点击通知通过 `notification-click` 直跳目标会话或当场唤起全局唯一一叠浮层（`LiveDeckOverlay`）；
- **三层通知偏好存储划分**：明确 SQLite `sessions`、`bots.notify_prefs_json`、`app_settings` 与客户端 `store/prefs.ts` 各自管理的配置归属。

> **明确不做什么**：飞书、GitHub 等外部连接器的出站消息投递重试队列（`outbox_items`）不在桌面通知模块处理，详见 [`12-automations-watch-pr-and-connectors.md`](./12-automations-watch-pr-and-connectors.md)；会话内原位决策卡与全局一叠浮层的审批交互细节详见 [`06-work-items-decisions-and-deck.md`](./06-work-items-decisions-and-deck.md)。

---

## 2. 端到端业务与技术主链路

### 2.1 全端统一的「未静音未读会话」判定口径

为避免侧栏显示有未读、点进 Bot 概览却找不到未读会话的口径分裂，后端 `server/biz/service/bot/service.go`（`loadHydrationData`）与前端缓存派生严格执行同一布尔合取条件：

1. **单会话未读条件**：
   - `sessions.archived_at IS NULL`（未归档）
   - `sessions.ephemeral = 0`（排除尚未转正的 `/btw` 临时旁问，避免快速随手旁问污染主未读计数）
   - `sessions.muted = 0`（该会话未被单独静音）
   - `sessions.latest_seq > sessions.last_read_seq`（存在尚未被用户阅读的最新记录序号）
2. **Bot 级与全局角标聚合条件**：
   - 在单会话未读的基础上，额外要求所属 Bot 满足 `bots.archived_at IS NULL AND bots.muted = 0`。一旦某个高产后台 Bot 被设为 `muted = 1`，它的会话仍正常推进 `latest_seq`，但不再计入全局 Dock 角标，也不触发任何系统桌面横幅通知。
3. **已读水位推进**：
   - 用户进入 `/s/:sessionId` 且视口停留在会话底部时，前端调用 `PATCH /v1/sessions/{sid}` 携带 `{ mark_read_seq: latest_seq, expected_revision }` 推进 `last_read_seq`；
   - 用户也可在侧栏文件夹菜单调用 `POST /v1/bot-folders/{folder_id}/mark-read`，在单次 `WriteTx` 内将该文件夹下所有未读会话的 `last_read_seq` 追平至各自的 `latest_seq`。

### 2.2 Global SSE 事件监听、尾部摘要提取与点击回跳时序

```mermaid
sequenceDiagram
    autonumber
    participant Server as "ello-server (WriteTx + Global SSE)"
    participant Host as "NotificationHost & Notifier"
    participant Prefs as "store/prefs.ts (DND & Tiers)"
    participant Main as "Electron 主进程 (desktop-ipc)"
    participant Router as "openNotifyTarget & LiveDeckOverlay"

    Server-->>Host: Global SSE 推送 inbox.created / work_item(needs_you) / run(completed|failed)
    Host->>Host: 校验焦点抑制 (suppress_notifications_while_focused && isForeground)
    Host->>Prefs: 校验 #allowed(tier) 与 isDndActive(prefs, now)
    Note over Host,Prefs: 若处于 DND，仅 tier === "p0" 且 allowP0Bypass === true 放行
    Host->>Host: #remember(eventKey) 写入 500 条 FIFO 去重集 (联动抑制关联 work_item)

    Host->>Server: GET /v1/sessions/{sid} + GET /v1/sessions/{sid}/records?after_seq=...
    Server-->>Host: 返回实时 muted 状态与最新尾部 50 条记录
    Host->>Host: 二次校验 !bot.muted && !session.muted && !isForeground
    Host->>Host: cleanNotifyBotName 剥离 @，提取具体问题/待批命令/RFC 9457 错误/回复摘要 (<=120字)

    Host->>Main: IPC notificationShow(id, title, body)
    Main->>Main: 调用系统原生 Notification 弹出横幅

    Note over Main,Router: 用户点击系统通知横幅
    Main->>Main: windowManager.showAndFocusMainWindow()
    Main-->>Host: IPC 事件 notification-click({ id })
    Host->>Router: openNotifyTarget(target) -> 关闭遮挡弹窗
    opt 通知载荷携带 workItemId
        Router->>Router: overlays.openDeckItem(workItemId) 原地拉起全局一叠
    end
    Router->>Router: 精准导航至 /s/:sessionId (或 /b/:botId / /mission-control)
```

### 2.3 通知与角标组件分层

- **`NotificationHost.tsx`（无 UI 宿主组件）**：挂载于 `Root.tsx` 底部，绑定当前激活主机的 `ConnectionSession`，将 React Query 缓存查询、会话尾部记录拉取（`after_seq` 分页追尾，上限 6 页保留最新 50 条）与控制面 `suppress_notifications_while_focused` 配置注入 `Notifier`。
- **`Notifier`（`features/notifications/model/notifier.ts`）**：核心状态过滤与文案提取器。拒绝任何类似“您有一条新消息”的空洞模板文案：
  - **审批与提问卡（`extractInboxPreview`）**：提取 `payload.question`、待执行 Shell `command` 或目标 `file_path` / `url`，标题格式化为 `<Bot名> · 待审批` 或 `<Bot名> · 待你处理`；
  - **运行失败（`extractFailedRunPreview`）**：优先解析扁平 RFC 9457 `ProblemDetail.detail`，或通过 `lib/errors.ts` 将 35 项规范 `ErrorCode` 翻译为当前界面语言的错误说明，标题为 `<Bot名> · 运行失败`；
  - **运行完成与协作消息（`extractCompletedRunPreview` / `extractBotMessagePreview`）**：从尾部记录逆序提取最近一条助手 `output_text`、最后调用的工具名（如 `已执行工具 bash`），或跨 Bot 邮件的 `subject：body`，所有通知标题强制经 `cleanNotifyBotName` 剥离前导 `@`，正文截断上限 `BODY_LENGTH = 120` 字符。
- **系统角标与矢量托盘（`setUnreadBadge` + `tray-icon.ts`）**：
  - `Root.tsx` 实时汇总全站未静音未读会话数 `count` 与是否存在未决待办 `hasNeedsYou`，调用 `DesktopInvokeMap.setUnreadBadge`；
  - 主进程依次调用跨平台 `app.setBadgeCount(safeCount)`、macOS `app.dock.setBadge(badgeText)`（超 99 显示 `'99+'`，`count === 0 && hasNeedsYou` 时显示提醒圆点 `'•'`）并同步更新主窗口标题；
  - `desktop-electron/src/tray-icon.ts` 内置纯 TypeScript 无损 PNG 编码器与 4×4 超采样抗锯齿栅格化算法，零外部原生 C++ 依赖生成 `@1x`（`18×18`）与 `@2x`（`36×36`）双分辨率托盘图标（macOS 标记 `Template` 自动适配深浅菜单栏，Windows/Linux 输出浅色高对比图形）。

---

## 3. 核心状态机与并发控制

### 3.1 P0 / P1 / P2 分级矩阵与免打扰穿透规则

| 等级 | 覆盖的系统实时事件 | 默认开启 | DND 激活时的行为 | 点击通知落地目标（`openNotifyTarget`） |
| :--- | :--- | :-: | :--- | :--- |
| **P0（紧急阻断与异常）** | ① `inbox` 新建待决卡（`cmd`、`choice`、`browser_write`、`computer_foreground`、`browser_handoff`、`soul_edit`、`bot_offer` 等）；<br>② 独立 `work_item` 进入 `needs_you`；<br>③ `run` 状态终结为 `failed`；<br>④ `/v1/health` 从 `ok` 跌入 `degraded`。 | 是 | `dnd.allowP0Bypass === true`（默认）时**直接穿透弹出**；关闭穿透开关时静默。 | 带 `workItemId` 时先打开 `LiveDeckOverlay`，同时路由至 `/s/:sessionId`（无会话跳 `/b/:botId` 或 `/mission-control`）；健康降级直达 `/settings/status`（映射至 `connections` 分区）。 |
| **P1（协作与结果）** | ① `run` 状态终结为 `completed`；<br>② `bot_message.created` 收到跨 Bot 协作消息。 | 是 | **一律静默拦截**（未读计数照常累加，不弹系统横幅）。 | 精准跳转至对应 `/s/:sessionId`（或归属 `/b/:botId`）。 |
| **P2（常规后台动态）** | 低优先级日常后台活动提示（由通知预设档位 `all` / `mentions` / `p0-only` / `custom` 联动控制）。 | 视预设 | **一律静默拦截**。 | 跳转最近活跃会话或 `/mission-control`。 |

### 3.2 免打扰（DND）三态求值与通知过滤状态机

```mermaid
stateDiagram-v2
    [*] --> NormalActive: "dnd.enabled = false 且未命中定时窗口"

    NormalActive --> ManualDND: "开启手动免打扰 (enabled=true, untilIso=null)"
    NormalActive --> CountdownDND: "开启倒计时 / 至明早 08:00 (enabled=true, untilIso=ISO)"
    NormalActive --> ScheduledDND: "命中定时窗口 isInDndSchedule(start, end, now)"

    ManualDND --> NormalActive: "用户手动关闭免打扰"
    CountdownDND --> NormalActive: "now >= Date.parse(untilIso) 自动自然过期"
    CountdownDND --> ScheduledDND: "倒计时到期但当前仍处定时窗口内"
    ScheduledDND --> NormalActive: "当前时刻驶出 [start, end) 窗口"

    state "事件到达时的通知放行判定 (#allowed)" as FilterGate {
        CheckMaster: "1. prefs.enabled && prefs.tiers[tier]"
        CheckFocus: "2. !(suppressWhenFocused && isForeground)"
        CheckDND: "3. isDndActive(prefs, now)?"
        CheckBypass: "4. tier === p0 && dnd.allowP0Bypass?"
        CheckMute: "5. !bot.muted && !session.muted"
        CheckMaster --> CheckFocus
        CheckFocus --> CheckDND
        CheckDND --> CheckMute: "否 (未处 DND)"
        CheckDND --> CheckBypass: "是 (处于 DND)"
        CheckBypass --> CheckMute: "是 (P0 穿透)"
        CheckBypass --> Suppressed: "否 (拦截静默)"
        CheckMute --> Dispatched: "通过，派发原生通知"
    }
```

### 3.3 时间窗口边界与并发竞态防线

1. **跨午夜定时窗口与自然过期无锁判定（`store/prefs.ts`）**：
   - `isInDndSchedule(start, end, now)` 将 `HH:MM` 转为自午夜起的分钟数 `s` 与 `e`（`s === e` 或格式非法恒返回 `false`）：当 `s < e`（同日窗口，如 `12:00 – 14:00`）时判定 `current >= s && current < e`；当 `s > e`（跨午夜窗口，默认预设 `22:00 – 08:00`）时判定 `current >= s || current < e`。
   - 倒计时模式（如「暂停通知 1 小时」或 `untilTomorrowMorningIso`「至明早 08:00」）只写入截止时刻 `untilIso`。每次事件到达或界面渲染时，`isDndActive(prefs, now)` 直接用当前时钟比对 `now.getTime() < untilMs`，无需后台跑轮询定时器改写 Store，彻底避免休眠唤醒后的定时器漂移。
2. **双事件联动去重防连弹（`SEEN_LIMIT = 500`）**：
   - 当 Agent 调用 `POST /v1/ask` 发起业务提问时，同一个 SQLite `WriteTx` 会同时产出 `inbox`（`action="created"`）与 `work_item`（`status="needs_you"`）两条 Global SSE 事件。
   - `Notifier` 在处理 `inbox.created` 时不仅将 `inbox:<inbox_id>` 记入 500 容量 FIFO `#seen` 集合，还会从载荷提取关联 `item_id` 提前登记 `work_item_needs_you:<item_id>`；同时在 `work_item` 分支中若检测到载荷已带 `inbox_item_id` 也立即跳过，保证一次提问严格只弹出一张系统通知。
3. **异步拉取期间的前台焦点二次复核**：
   - 收到 SSE 事件时尚在后台，但在异步请求 `/v1/sessions/{sid}` 与 `/records` 的几十毫秒内用户可能恰好切回 Ello 窗口。`Notifier` 在网络请求返回后、调用 `sink.show` 前会二次执行 `this.#isInactive()` 与 `bot?.muted || session?.muted` 校验，绝不当着正在操作界面的用户面补弹滞后横幅。

---

## 4. 数据库结构与存储不变量

### 4.1 精确对齐 `00001_init.sql` 的实体关系图

```mermaid
erDiagram
    bots {
        TEXT id PK "bot_* 前缀 ULID"
        TEXT name "Bot 名称 (通知标题强制无 @)"
        INTEGER paused "0 | 1"
        INTEGER muted "0 | 1 (Bot 级全局静音)"
        TEXT notify_prefs_json "BotNotifyPrefs JSON ({ask, done, fail})"
        TEXT archived_at "归档时刻"
        INTEGER revision "乐观锁版本号"
    }

    sessions {
        TEXT id PK "sess_* 前缀 ULID"
        TEXT bot_id FK "REFERENCES bots(id) ON DELETE RESTRICT"
        TEXT session_kind "home | project | btw | delegation | automation"
        INTEGER ephemeral "0 | 1 (1 不计入未读)"
        INTEGER muted "0 | 1 (单会话静音)"
        INTEGER latest_seq "最新记录单调序号"
        INTEGER last_read_seq "已读水位单调序号"
        TEXT last_message_preview "最近消息预览"
        TEXT archived_at "归档时刻"
        INTEGER revision "乐观锁版本号"
    }

    app_settings {
        TEXT key PK "设置键名"
        TEXT value_json "含 suppress_notifications_while_focused 等"
        INTEGER revision "乐观锁版本号"
        TEXT updated_at "更新时刻"
    }

    inbox_items {
        TEXT id PK "inb_* / offer_* 前缀标识"
        TEXT kind "9 种审批/提问类型 (P0 源)"
        TEXT state "pending 为唯一待处理态"
        TEXT bot_id FK "REFERENCES bots(id) ON DELETE CASCADE"
        TEXT session_id FK "REFERENCES sessions(id) ON DELETE CASCADE"
    }

    bots ||--o{ sessions : "bot_id"
    bots ||--o{ inbox_items : "bot_id"
    sessions ||--o{ inbox_items : "session_id"
```

### 4.2 三层偏好归属与领域存储不变量

| 配置/状态项 | 权威持久化位置 | 为什么放在这一层（领域不变量） |
| :--- | :--- | :--- |
| **`latest_seq` / `last_read_seq` / `sessions.muted`** | SQLite `sessions` 表 | 已读进度与单会话静音属于会话生命周期事实，桌面端与 Web/远端设备连接同一控制面时必须看到完全一致的未读红点，更新时受 `expected_revision` 乐观锁保护。 |
| **`bots.muted` / `bots.notify_prefs_json`** | SQLite `bots` 表 | 某个高产巡检 Bot 是否静音以及 `{ ask, done, fail }` 三类细粒度开关跟随 Bot 身份走，跨客户端同步生效。 |
| **`suppress_notifications_while_focused` / `noise_reduction_mode`** | SQLite `app_settings` 表 | 控制面级全局通知抑制与提醒过滤档位，通过 `/v1/bootstrap` 首屏一次性下发，修改时经 `PATCH /v1/settings` 校验 `expected_revision`。 |
| **DND 免打扰与 P0/P1/P2 本地档位** | 客户端 `localStorage['ello.prefs']`（`store/prefs.ts`） | 免打扰（如“我在当前这台笔记本上投屏开会 1 小时”）与设备级通知总开关强绑定当前物理终端，放在客户端本地可避免锁死其他在线设备的告警接收。 |

---

## 5. 接口、实时流与 CLI 契约

### 5.1 核心 HTTP 路由

| 方法与路径 | 允许角色 | Scope / 幂等 | 功能说明 |
| :--- | :--- | :--- | :--- |
| `GET /v1/sessions?unread_only=true` | `local_admin`, `ui_client` | `api:read` | 按统一未读口径筛选存在未读消息的会话列表（可叠加 `bot_id`、`project_id` 过滤）。 |
| `PATCH /v1/sessions/{sid}` | `local_admin`, `ui_client` | `api:write`（幂等） | 传入 `mark_read_seq` 推进会话已读水位，或传入 `muted: true\|false` 切换单会话静音（需 `expected_revision`）。 |
| `POST /v1/bot-folders/{folder_id}/mark-read` | `local_admin`, `ui_client` | `api:write`（幂等） | 批量将该文件夹内所有 Bot 的未读会话标记已读，返回 `{ folder_id, marked_session_count }`。 |
| `POST /v1/bots/{bot_id}/mute` | `local_admin`, `ui_client` | `api:write`（幂等） | 将指定 Bot 设为 `muted = true`（后台任务继续执行，仅静默桌面通知与全局未读角标）。 |
| `POST /v1/bots/{bot_id}/unmute` | `local_admin`, `ui_client` | `api:write`（幂等） | 恢复指定 Bot 的桌面通知与未读角标统计。 |
| `PATCH /v1/bots/{bot_id}` | `local_admin`, `ui_client` | `api:write`（幂等） | 在 `expected_revision` 保护下更新 `notify_prefs: { ask, done, fail }`。 |
| `GET /v1/settings` / `PATCH /v1/settings` | `local_admin`, `ui_client` | `api:read` / `api:write` | 读取或乐观锁更新 `suppress_notifications_while_focused` 与 `noise_reduction_mode`。 |

### 5.2 实时流事件与桌面 IPC 契约

- **驱动通知与未读刷新的 Global SSE 事件（`GET /v1/events/stream`）**：
  - `entity.changed`：`entity="inbox"`（`action="created"` 触发 P0 审批/提问通知；终态变更扣减 `pending_inbox_count`）、`entity="work_item"`（`status="needs_you"` 触发 P0 待办通知）、`entity="run"`（`status="failed"` 触发 P0 失败告警；`status="completed"` 触发 P1 完成通知）、`entity="session"`（`latest_seq`、`last_read_seq` 或 `muted` 变化实时重算角标）、`entity="bot"`（`muted` 状态变更）；
  - `bot.message_created`：触发 P1 跨 Bot 协作消息通知。
- **Electron 桌面桥接通道（`@ello/desktop-contract`）**：
  - `DesktopInvokeMap['notificationShow']`：`(id: number, title: string, body: string) => { ok: true }`（强制校验 `senderFrame === mainFrame`）；
  - `DesktopEventMap['notification-click']`：`{ id: number }`，点击系统横幅时由主进程唤醒窗口并回调渲染器对应通知的 `openNotifyTarget` 闭包；
  - `DesktopInvokeMap['setUnreadBadge']`：`({ count, hasNeedsYou, title? }) => { ok, count, hasNeedsYou, badgeText, windowTitle }`。

### 5.3 `ello` CLI 查询与流式监听契约

```bash
# 查看所有存在待处理审批/提问的卡片
ello approvals list --state pending

# 筛选所有处于 needs_you 待拍板状态的工作项
ello items list --status needs_you --fields id,title,owner_bot_name,updated_at

# 在宿主机终端实时监听全局增量事件流（NDJSON 输出，host-only）
ello events watch --filter inbox --filter work_item --filter run
```

- **语义退出码**：`0` 正常返回或 `--once`/`--timeout` 正常结束；`2` 过滤参数非法；`3` `agent_run` 误调宿主机专属 `ello events watch`（返回 `403 auth.host_token_required`）；`5` `PATCH` 更新 `expected_revision` 版本冲突（`409 common.revision_conflict`）。

---

## 6. 关键工程取舍

### 6.1 `latest_seq > last_read_seq` 单调水位序号对比 vs 逐条消息已读状态表
- **备选路线**：额外建一张 `session_node_reads (session_id, node_id, read_at)` 关联表，逐条记录每条消息是否已读。
- **当前取舍**：由于每个会话的 `.v4.jsonl` 记录在 `session_nodes` 上拥有严格单调递增的 `(session_id, seq)` 唯一序号，`sessions` 表只需维护两个 64 位整数列 `latest_seq` 与 `last_read_seq`。这让全库跨数千条会话统计未读数与整夹一键已读（`UPDATE sessions SET last_read_seq = latest_seq`）全部退化为极轻量的单表索引扫描与常数级整数更新，零关联表膨胀；代价是不支持针对同一会话中间某一条历史消息单独标为“未读”。

### 6.2 客户端纯函数实时计算 DND 窗口 vs 服务端后台 Cron 翻转数据库免打扰标志
- **备选路线**：把 DND 开关与 `22:00 – 08:00` 定时计划存入服务端 SQLite，由后端定时任务在 `22:00` 和 `08:00` 写库翻转 `dnd_active` 字段并广播 SSE。
- **当前取舍**：DND 配置保存在终端本地 `store/prefs.ts`，由纯函数 `isDndActive(prefs, now)` 在事件到达与 UI 渲染时直接按当前系统本地时间计算 `untilIso` 与跨午夜分钟区间。这样既支持同一控制面下“办公桌台式机正常响铃、会议室笔记本临时免打扰 1 小时”的多终端独立体验，又彻底消除了笔记本合盖休眠期间错过定时器翻转导致的免打扰卡死 Bug；代价是 Web 浏览器与 Electron 桌面端若在同一台机器混用，各自拥有独立的本地 DND 开关。

### 6.3 通知触发时按 `after_seq` 追平尾部记录提取真摘要 vs 直接使用 SSE 轻量增量弹固定文案
- **备选路线**：为了省去通知触发前的一次 HTTP 读取，直接用 Global SSE `change_events.patch_json` 里的状态枚举弹出“Bot 已完成运行”或“您有新的待处理项”。
- **当前取舍**：保持 Global SSE `change_events` 载荷精简不塞大段对话正文，而在真正决定要弹桌面通知（已通过焦点抑制、DND 与去重校验，频次极低）的那一刻，由 `NotificationHost` 按 `latest_seq` 定位并用 `after_seq` 追平会话尾部记录，提取出真实助手结论、RFC 9457 错误原因或具体待批 Shell 命令。这样既避免了高频 Global SSE 广播大文本拖慢所有在线客户端，又让用户在锁屏或切去 IDE 写代码时扫一眼通知横幅就能看懂到底出了什么事、值不值得立刻切回来处理。
