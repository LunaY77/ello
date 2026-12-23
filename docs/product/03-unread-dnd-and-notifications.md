# 未读计数、免打扰与原生桌面通知规范

## 1. 业务背景与概念边界

当多个专职 Bot 在后台并行执行长程任务时，系统需要清晰区分「真正卡住流程等人类拍板的阻塞事项（P0）」与「随时可看的常规回复进展（P1）」，在推开式左侧栏、首页画布、macOS Dock 角标、窗口标题、系统托盘与操作系统桌面通知之间保持一致的数字与静音行为，并在点击桌面通知时一步带达目标现场。

在注意力管理与存储边界上，本规范确立两项核心原则：
- **全端唯一未读口径（「未静音的未读会话数」）**：无论单轮 Agent 产生多少条工具调用或流式文本片段，服务端统计、左侧栏未读微标、macOS Dock 角标与窗口标题统一按**未静音、未归档、非临时的未读会话个数**计算，避免单轮多步骤把数字刷爆。
- **简洁两级静音覆盖**：全局通知策略（总开关、3 档预设、P0/P1 分级开关与免打扰）与单 Bot `muted`、单会话 `muted` 清晰分层，单 Bot 静音持久化于控制面服务端并跨端实时同步。

**功能范围**：
- **当前覆盖**：未静音未读会话统计规则、自动标已读与手动标未读、P0/P1/P2 三级视觉与通知优先级、左侧栏底栏一键免打扰与设置页 3 档通知预设（`全部 / 仅紧急 / 自定义`）、手动/定时倒计时/跨午夜定时免打扰（DND）及 `allowP0Bypass` 穿透、Electron 原生桌面通知（发送方 Bot 纯名标题 + 真实消息尾部摘要 + 点击直达目标会话并打开 `LiveDeckOverlay`）、macOS Dock 角标、窗口标题与系统托盘同步。
- **明确边界**：不设文件夹级持久化静音继承表、不设独立移动端 APNs/FCM 远端推送网关。

---

## 2. 界面布局与交互主链路

### 2.1 侧栏三级注意力表现与底栏免打扰快速开关

![推开式左侧栏注意力提示与底栏免打扰入口：顶部等你处理区汇总最长等待的待拍板项，Bots 列表区分暖琥珀待处理点、蓝点运行态、红点失败态与单色未读数，底部提供一键免打扰开关](./assets/p03-sidebar-attention-and-dnd-popover.png)

1. **三级注意力视觉层级（严禁滥用红点与大面积琥珀铺底）**：
   - **P0（`Needs you` 待拍板工作项 / 待批工具授权 / 运行报错 / 服务降级）**：暖琥珀圆点（`bg-warning-dot`）与文字（`text-warning`）仅用于待拍板提醒，红色（`bg-destructive`）仅用于运行报错与危险删除；推开式左侧栏（`AppSidebar`）顶部渲染独立的 **`等你处理`** 区（0 条时整块隐藏；按等待时长升序最多列出 4 条，收起态显示暖琥珀计数胶囊，超出显示「还有 N 项」直达 `/mission-control`），同时在对应 Bot 头像右下角显示 `8px` 状态圆点（`needs_you` 琥珀 / `running` 蓝色呼吸 / `failed` 红色），折叠分组同步展示组内待处理总数。
   - **P1（未静音未读会话）**：Bot 行与展开的活跃会话子行右侧显示中性单色未读数微标（`bg-foreground/[0.09]`，`tabular-nums`）；免打扰生效时静默系统弹窗通知。
   - **P2（已静音 Bot 或已静音会话的新消息）**：仅静默留痕于对应会话与历史记录，不计入全局未静音未读角标，永不触发系统桌面通知。
2. **自动推进已读与手动「标为未读」**：
   - 当用户打开并停留在无活跃运行的会话上时，`SessionView` 自动调用 `PATCH /v1/sessions/:sid` 将 `mark_read_seq` 推进至 `latest_seq`。
   - 用户手动将某条会话标为未读时，后端回退 `last_read_seq` 并抑制当前停留周期内立即自动标回已读，方便稍后跟进。
3. **侧栏底栏一键免打扰（上图左下）**：
   - `AppSidebar` 展开态底部工具行常驻免打扰按钮（`Bell` / `BellOff`），一键开启或关闭立即免打扰，与 `Settings → 通知与免打扰`、Dock 角标 `effectiveHasNeedsYou` 状态实时双向联动。

### 2.2 全局通知与免打扰设置、原生桌面弹窗与 Dock 角标

![全局设置 → 通知与免打扰：系统通知权限探测、允许通知总开关、3 档分级通知预设、P0/P1 分级开关、跨午夜定时免打扰与按 Bot 独立静音列表](./assets/p03-notifications-settings-dnd.png)

1. **全页 `Settings → 通知与免打扰`（`NotificationsSection`，上图）**：
   - **总览与系统权限**：顶部通过 `useNotificationPermission` 探测系统通知权限状态（已授权显示绿签，未授权提供请求按钮，系统层拒绝时展示按平台的系统设置指引）及「允许通知」总开关。
   - **分级通知矩阵**：提供 **3 档预设**（`全部` / `仅紧急` / `自定义`）联动下方两枚独立开关——**`P0 · Needs you / 审批与报错`** 与 **`P1 · 常规完成与 @ 提及`**（手动拨动任一开关自动切为「自定义」）。
   - **免打扰（DND）与跨午夜定时**：支持立即开启免打扰并选择持续时长（`持续至手动关闭` / `1 小时后结束` / `2 小时后结束` / `至明早 08:00`）、开关 **`P0 Needs you 穿透`**（`allowP0Bypass`），以及**跨午夜定时免打扰**（支持 `start > end`，如 `23:00` 至 `次日 08:00`，实时校验格式与起止时间不可相等）。
   - **按 Bot 独立静音**：底部列出控制面全部 Bot 的独立静音开关（超过 5 个自动折叠并提供展开按钮），切换时调用 `POST /v1/bots/:bot_id/mute` 或 `/unmute` 执行乐观更新与失败自动回滚。
2. **Electron 原生桌面通知（真实尾部正文 + 点击一步直达）**：
   - **通知标题**：自动剥离任何前导 `@`，固定采用自然可读格式——待拍板为 `<Bot 纯名> · 待你处理`、命令授权为 `<Bot 纯名> · 待审批`、运行失败为 `<Bot 纯名> · 运行失败`、回合完成为 `<Bot 纯名> · <会话标题>`、跨 Bot 协作消息为 `<发送方> → <接收方>`。
   - **通知正文**：`NotificationHost` 与 `Notifier` 从真实 `InboxItem`、`WorkItem` 或沿 `has_more_after` 追到会话最末页的真实助手回复/错误记录中提取摘要（禁止返回空洞占位句），折叠多余空白后按 Unicode 字符安全截断至 **`120` 字符**（`BODY_LENGTH = 120`）。
   - **点击精准路由（`openNotifyTarget`）**：点击系统通知后，Electron 主进程立即拉起并聚焦主窗口，渲染层关闭挡路的模态弹窗；若通知关联 `workItemId`，直接打开全局唯一 **`LiveDeckOverlay`**（`openDeckItem(workItemId)`），并同步路由至目标会话 `/s/:sessionId`、目标 Bot `/b/:botId` 或 `/mission-control`（服务异常告警直达 `/settings/status`），绝不落回空白首页。
3. **macOS Dock 角标、窗口标题与系统托盘同步**：
   - `RootRoute` 实时计算未静音未读会话数 `count` 与是否含可穿透的待拍板状态 `hasNeedsYou = pendingNeedsYouCount > 0 && (!dndActive || dnd.allowP0Bypass)`，经 `window.elloDesktop.setUnreadBadge({ count, hasNeedsYou })` 同步至主进程：
     - **macOS Dock 角标（`formatUnreadBadgeText`）**：`count > 99` 显示 `99+`，`count > 0` 显示精确数字，`count === 0 && hasNeedsYou` 显示 `•`，均归零清空；
     - **主窗口标题与系统托盘提示（`formatUnreadWindowTitle`）**：同步更新为 `(99+) Ello` / `(N) Ello` / `(•) Ello` / `Ello`。

---

## 3. 状态流转与端到端调用时序

### 3.1 免打扰（DND）三源合成与自动过期状态机

```mermaid
stateDiagram-v2
    [*] --> normal_active: 默认非免打扰态

    normal_active --> dnd_manual: 手动开启永久免打扰
    normal_active --> dnd_countdown: 选择 1h / 2h / 至明早 08:00 (写入 UTC untilIso)
    normal_active --> dnd_scheduled: 当前本地时钟进入定时窗口 [start, end) (支持 start > end 跨午夜)

    dnd_countdown --> normal_active: 当前时间 >= untilIso 自动过期 (且不在定时窗口内)
    dnd_countdown --> dnd_scheduled: 倒计时到期但当前仍处于跨午夜定时窗口内
    dnd_scheduled --> normal_active: 本地时钟离开定时窗口 (且无手动/倒计时开启)
    dnd_manual --> normal_active: 用户手动关闭免打扰

    state "免打扰生效态 (P1 通知静默; allowP0Bypass=true 时放行 P0 穿透)" as dnd_effect
    dnd_manual --> dnd_effect: effectiveDnd = true
    dnd_countdown --> dnd_effect: effectiveDnd = true
    dnd_scheduled --> dnd_effect: effectiveDnd = true
```

### 3.2 原生桌面通知多级门控投递与点击直达时序

```mermaid
sequenceDiagram
    participant Server as ello-server (WriteTx + Outbox)
    participant Notifier as Renderer (NotificationHost & Notifier)
    participant Main as Electron Main (desktop-ipc & WindowManager)
    participant OS as macOS / Windows 通知中心

    Server-->>Notifier: Global SSE 推送 inbox(created) / work_item(needs_you) / run(completed|failed) / bot_message(created)
    Notifier->>Notifier: 1. 检查窗口前台焦点静默 (suppress_notifications_while_focused && isForeground)
    Notifier->>Notifier: 2. 校验总开关、P0/P1 等级、effectiveDnd 与 allowP0Bypass，并经 FIFO seen 集合去重 (上限 500)
    Notifier->>Server: 按需拉取最新 Session/Bot 静音态、Inbox/WorkItem 与会话尾部真实记录 (追至 has_more_after=false)
    Notifier->>Notifier: 校验 bot.muted 与 session.muted；提取纯名标题与 120 字符安全正文摘要
    Notifier->>Main: IPC notificationShow(id, title, body)
    Main->>OS: 触发原生系统通知并保活点击回调句柄

    OS-->>Main: 用户点击系统桌面通知横幅
    Main->>Main: showAndFocusMainWindow() 唤起并聚焦主窗口
    Main-->>Notifier: IPC eventNotificationClick({ id })
    Notifier->>Notifier: openNotifyTarget(): 关闭弹窗 -> 若含 workItemId 打开 LiveDeckOverlay -> 跳转 /s/:sid 或 /b/:bid 或 /mission-control
```

---

## 4. 核心领域模型与字段不变量

### 4.1 未读、静音与通知配置模型

```mermaid
erDiagram
    BOTS ||--o{ SESSIONS : "1:N 聚合计算未静音未读会话数"
    BOTS ||--o{ WORK_ITEMS : "1:N 统计 status=needs_you 待拍板数"
    SESSIONS ||--o{ INBOX_ITEMS : "1:N 统计 pending 工具审批数"

    BOTS {
        string id PK
        string name "发送方 Bot 纯名 (用于通知标题，零 @ 前缀)"
        bool muted "Bot 级静音开关 (持久化于控制面)"
        int revision "乐观锁版本号"
    }
    SESSIONS {
        string id PK
        string bot_id FK
        int latest_seq "当前会话最新记录序号 (>= 0)"
        int last_read_seq "已读位点 (0 <= last_read_seq <= latest_seq)"
        bool muted "单会话独立静音开关"
        bool ephemeral "旁路临时会话不计入侧栏未读"
        string archived_at "已归档会话不计入侧栏未读"
    }
    APP_SETTINGS {
        string key PK "单行主键 global"
        json value_json "全局配置 JSON (含 suppress_notifications_while_focused)"
        int revision "乐观锁版本号"
    }
```

### 4.2 通知投递判定矩阵

| 事件等级与触发源 | 常规态（未静音） | 单会话或单 Bot `muted = true` | 免打扰生效（`allowP0Bypass = true`） | 免打扰生效（`allowP0Bypass = false`） | 窗口聚焦且开启前台静默 |
| :--- | :---: | :---: | :---: | :---: | :---: |
| **P0**：`Needs you` 提问 / 工具审批 / 运行失败 / 服务降级 | 侧栏琥珀提示 + 系统弹窗 | 侧栏保留 `Needs you` 入口，静默系统弹窗 | **穿透**：保留角标与系统弹窗 | 仅保留应用内静态提示，静默弹窗与角标点 | 仅在界面内即时更新，**静默弹窗** |
| **P1**：回合回复完成 / 跨 Bot 协作消息 | 单色未读数 + 系统弹窗 | 静默留痕，**不弹窗、不计未读角标** | 保留会话未读，**静默弹窗** | 保留会话未读，**静默弹窗** | 自动推进当前会话已读，**静默弹窗** |
| **P2**：已静音对象更新 / 后台静默同步 | **永不弹窗** | **永不弹窗** | **永不弹窗** | **永不弹窗** | **永不弹窗** |

### 4.3 核心领域不变量

1. **未读位点闭区间与单位唯一不变量**：对任意会话恒有 `0 <= last_read_seq <= latest_seq`（非法 `mark_read_seq` 由控制面拒绝）；Bot 摘要中的 `unread_session_count` 与客户端 Dock 角标计数严格统计 `archived_at IS NULL AND ephemeral = 0 AND latest_seq > last_read_seq AND sessions.muted = 0` 且所属 Bot `muted = 0` 的会话行数。
2. **单会话静音即时扣减不变量**：将某条未读会话置为 `muted = true` 或将所属 Bot 置为 `muted = true` 后，全局未静音未读会话数立即扣减，不把已静音会话重新计入 Dock 角标或通知派发。
3. **长会话尾部摘要完整追踪不变量**：因服务端 `GET /v1/sessions/:sid/records` 按 `seq ASC` 升序分页，`NotificationHost` 必须在读取最新 `session.latest_seq` 后从尾部窗口起沿 `has_more_after` 追至最后一页，严禁仅拉首屏导致长会话通知永远展示第 1 轮旧内容。
4. **断线重连零重复轰炸不变量**：Global SSE 触发 `reset` 或通过 `/v1/events/changes` 追赶历史增量时，`Notifier` 直接忽略 `reset` 信号并借助容量 `500` 的 FIFO `#seen` 集合去重，防止重连后批量补发旧通知。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口

- **Bot 与会话已读/静音控制**：
  - `POST /v1/bots/:bot_id/mute` / `POST /v1/bots/:bot_id/unmute`：切换单 Bot 服务端静音开关（校验 `expected_revision`）。
  - `PATCH /v1/sessions/:sid`：支持 `{ mark_read_seq?: number, mark_unread?: boolean, muted?: boolean, expected_revision?: number }`，原子更新已读位点或单会话静音状态。
  - `POST /v1/bot-folders/:folder_id/mark-read`：将该文件夹内成员名下的未静音、非临时未读会话批量推进至已读。
- **控制面配置与未读聚合快照**：
  - `GET /v1/settings` / `PATCH /v1/settings`：读写 `suppress_notifications_while_focused` 等全局控制面设置。
  - `GET /v1/bootstrap` / `GET /v1/bots`：每个 Bot 返回 `runtime_summary`（含 `unread_session_count`、`active_run_count` 与待处理统计）。

### 5.2 实时同步与桌面 IPC 契约

- **Global Delta SSE（`GET /v1/events/stream`）**：
  - 推送 `inbox`（`created` / `state_changed`）、`work_item`（`created` / `updated` / `state_changed`）、`run`（`updated` / `state_changed`）、`bot_message`（`created`）、`session`（`updated`）与 `bot`（`updated`）增量事件。
- **Electron Preload IPC 桥（`window.elloDesktop`，对齐 `@ello/desktop-contract`）**：
  - `window.elloDesktop.setUnreadBadge({ count, hasNeedsYou, title? })`：同步更新 macOS Dock 角标（`99+` / 数字 / `•`）、跨平台 `setBadgeCount`、主窗口标题与系统托盘提示；
  - `window.elloDesktop.showNotification(id, title, body)` / `window.elloDesktop.onNotificationClick(listener)`：主进程投递原生系统通知，用户点击后自动唤起主窗口并回传点击事件给 `openNotifyTarget`。

### 5.3 `ello` CLI 契约

```bash
# 1. 查询当前全局未读会话（输出含 UNREAD 列）与运行期当前会话待处理计数
ello session list [--bot <id|name>] [--live] [--limit 50] [--json|--text]
ello session show [--json|--text]

# 2. 查询 P0 待你处理工作项（宿主机与运行期均可用）
ello items list --status needs_you [--limit 50] [--json|--text]

# 3. 查询当前调用方 Bot 与 Session 作用域下的挂起提问（仅限运行期 Internal Agent Bridge）
ello ask list --state pending [--limit 50] [--json|--text]
```

> 宿主机全局查询跨 Bot 全部挂起提问与命令审批走 Public Control Plane `GET /v1/inbox?state=pending`；单 Bot 静音（`POST /v1/bots/:bot_id/mute|unmute`）、单会话已读/静音（`PATCH /v1/sessions/:sid`）与免打扰本地定时策略通过 Public Control Plane API 及桌面端 `Settings → 通知与免打扰` 管理。

---

## 6. 关键设计取舍

1. **按「未静音未读会话数」而非「未读事件条数」计未读**：Agent 执行一轮任务常包含数十条工具调用与中间片段，累加事件条数会在几分钟内刷出 `99+`；以会话为粒度统计，用户一眼即可判断有几个话题产生了新进展。
2. **保持简洁两级静音模型（全局 3 档预设 + 单 Bot/单会话 `muted`）**：复杂的多维按 Bot 事件矩阵既增加配置心智负担，又容易与全局免打扰规则产生语义冲突；以全局 P0/P1 分级与跨午夜 DND 为主干，配合单 Bot/单会话静音开关，覆盖高频场景且心智模型最直白。
3. **点击通知统一路由至全局 `LiveDeckOverlay` 与对应会话**：无论用户停留在任何页面，点击携带 `workItemId` 的桌面通知都会直接聚焦窗口、在原位拉起「一叠」审阅工作项并同步切往关联会话，避免点击通知后落回空白页再层层翻找。
