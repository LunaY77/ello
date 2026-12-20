# 未读计数、免打扰与原生桌面通知规范

## 1. 业务背景与概念边界

当多个专职 Bot 在后台并行执行长程任务时，系统必须明确区分「真正卡住流程等人类拍板的阻塞事项」与「随时可看的常规进度更新」，在侧栏、导航轨、Dock 角标与操作系统桌面通知之间给出完全一致的数字与静音表现，并在用户点击桌面通知时一步带达目标现场。

在注意力管理与存储边界上，本规范确立两项核心原则：
- **全端唯一度量口径（「未静音的未读会话数」）**：无论单轮 Agent 输出多少条工具调用或流式片段，服务端 SQL、左栏 Bot 行、文件夹折叠标、macOS Dock 角标与 `ello` CLI 统一按**未静音的未读会话个数**统计，彻底消除「会话个数」与「事件记录条数」混算。
- **简洁两级静音覆盖（废除僵尸列 `bots.notify_prefs_json`）**：全局通知策略（P0/P1 分级与免打扰）与单 Bot `muted`、单会话 `muted` 全部持久化于服务端跨端同步；移除无消费方的 `bots.notify_prefs_json` 字段与无后台调度的空壳 `proactive` 开关。

**功能范围**：
- **本次覆盖**：未静音/静音未读会话 SQL 与增量重算规则、自动已读与手动标未读、P0/P1/P2 三级视觉与通知优先级、手动/倒计时自动过期/跨午夜定时免打扰（DND）及 `allowP0Bypass` 穿透、Electron 原生桌面通知（发送方 Bot 标题 + 真实消息摘要 + 点击直达会话或 `ItemDetailView`）、macOS Dock 角标、窗口标题未读提示、系统托盘提醒态与 `ello` CLI 契约。
- **明确不做**：按 Bot 单独定制 `ask/done/fail` 子矩阵、文件夹级持久化静音继承表、独立移动端 APNs/FCM 远端推送网关。

---

## 2. 界面布局与交互主链路

### 2.1 三级注意力侧栏表现与底栏免打扰快捷弹层

![左侧栏三级注意力提示（Needs you 暖琥珀提示、未静音单色未读、静音 BellOff 图标）与右下角免打扰快捷弹层](./assets/p03-sidebar-attention-and-dnd-popover.png)

1. **三级注意力视觉层级（严禁滥用红点）**：
   - **P0（`Needs you` 待拍板工作项 / 待批工具权限 / 服务降级）**：唯一允许使用暖琥珀圆点与文字的提醒级（红色仅保留给运行报错与危险删除）；同时渲染在左缘 `AppRail` 的 `Tasks` 图标右上角、左栏 `BotRow` 头像角标与第二行 `N 项待你处理`、以及右栏 `主页` 页签角标，三处统一合并名下 `work_items(status = 'needs_you')` 与独立挂起审批项。
   - **P1（未静音未读会话）**：`SessionRow` 右侧显示单色微圆点，`BotRow` 与折叠 `BotFolderRow` 右侧显示高对比单色数字（超过 99 显示 `99+`）；处于免打扰生效期时视觉自动降为浅灰。
   - **P2（已静音 Bot 或会话的未读更新）**：显示低对比浅灰数字配 `BellOff` 静音图标，仅作静态留痕，永不触发系统弹窗或声音。
2. **已读自动推进与手动「标为未读」**：
   - 用户打开并停留在无活跃运行的会话上时，前端调用 `PATCH /v1/sessions/:sid` 将 `mark_read_seq` 推进至 `latest_seq`。
   - 在 `SessionRow` 或 `BotRow` 右键菜单点击「标为未读」时，将该会话置上手动未读标记（回退 `last_read_seq = latest_seq - 1`，空会话保留最小未读锚点，并在当前停留周期内抑制 `SessionView` 立即自动标回已读），方便稍后回看。
3. **底栏免打扰快速开关（上图右下）**：
   - `24px` 底栏最右端常驻铃铛/月亮指示钮；点击弹出快捷面板，支持一键切换立即免打扰、选择倒计时（`30 分钟` / `1 小时` / `至明早 08:00`）、开关「允许 P0 紧急事项穿透」以及跳往完整通知设置页。

### 2.2 全局通知与免打扰设置、原生桌面弹窗与 Dock 角标

![全局设置 → 通知与免打扰：系统权限探测、4 档通知预设、跨午夜定时免打扰与按 Bot 独立静音](./assets/p03-notifications-settings-dnd.png)

1. **全页 `Settings → 通知与免打扰`（上图）**：
   - 顶部实时探测操作系统通知授权状态（macOS / Windows 原生权限探针；若系统层被拒绝或未授权，显示一键打开系统通知设置引导）。
   - 中部配置 4 档通知预设（全部 / 待办与完成 / 仅 P0 阻塞 / 自定义）、前台聚焦自动静默开关、macOS Dock 未读角标开关、立即/倒计时免打扰与**跨午夜定时免打扰**（支持 `23:00` 至次日 `08:00`，界面明确标注「次日」并校验起止时刻不相等）。
   - 底部列出全部活跃与暂停 Bot 的独立静音开关，与左栏右键「静音此 Bot」实时双向同步。
2. **Electron 原生桌面通知（真实正文 + 点击精准直达）**：
   - **通知标题**：固定采用 `<发送方 Bot 名称> · <事件语义>` 格式（如 `全栈主力工程师 · 待你处理`、`独立审查官 · 需要工具授权`、`主控架构师 · 回复完成`、`全栈主力工程师 · 运行失败`）。
   - **通知正文**：直接填入真实 `question` 提问标题、待审批命令原文、最新助手回复正文摘要（空白折叠后截取前 `180` 字符，按 UTF-16 代理对安全截断防乱码）或结构化失败原因，严禁输出无上下文的笼统占位句。
   - **点击精准路由**：点击系统通知横幅后，Electron 主进程立即拉起并聚焦主窗口（macOS 执行 `app.focus({ steal: true })`），若通知来自非当前激活主机书签则先自动切换主机，随后直达目标会话 `/s/:sessionId`，且在关联工作项（如 `Needs you`）时同步展开右侧栏打开对应的 **`ItemDetailView`**。
3. **macOS Dock 角标、窗口标题与系统托盘同步**：
   - 计数口径默认为 `P0 待处理总数 + 未静音未读会话总数`（可在设置切为「仅计 P0」或关闭）；
   - macOS Dock 图标通过 `app.dock.setBadge` 同步数字角标，主窗口标题同步为 `(N) Ello`（归零恢复 `Ello`），系统托盘使用真实矢量图标并在后台有未读/待处理时切换提醒态。

---

## 3. 状态流转与端到端调用时序

### 3.1 免打扰（DND）三源合成与自动过期状态机

```mermaid
stateDiagram-v2
    [*] --> normal_active: 默认非免打扰态

    normal_active --> dnd_manual: 手动开启永久免打扰
    normal_active --> dnd_countdown: 选择 30m / 1h / 至明早 8 点 (写入 UTC until_at 并注册精确到期定时器)
    normal_active --> dnd_scheduled: 当前本地时钟进入定时窗口 [start, end) (支持 start > end 跨午夜)

    dnd_countdown --> normal_active: 当前时间 >= until_at 定时器触发自动清除 (且不在定时窗口内)
    dnd_countdown --> dnd_scheduled: 倒计时到期但当前仍处于跨午夜定时窗口内
    dnd_scheduled --> normal_active: 本地时钟离开定时窗口 (且无手动/倒计时开启)
    dnd_manual --> normal_active: 用户手动关闭免打扰

    state "免打扰生效态 (P1/P2 系统通知全部静默; allow_p0_bypass=true 时仅放行 P0)" as dnd_effect
    dnd_manual --> dnd_effect: 合成判定 effectiveDnd = true
    dnd_countdown --> dnd_effect: 合成判定 effectiveDnd = true
    dnd_scheduled --> dnd_effect: 合成判定 effectiveDnd = true
```

### 3.2 原生桌面通知多级门控投递与点击直达时序

```mermaid
sequenceDiagram
    participant Server as ello-server (WriteTx + Outbox)
    participant Renderer as Renderer (ChangeSyncBridge & Notifier)
    participant Main as Electron Main (NotificationDeliveryService)
    participant OS as macOS / Windows 通知中心

    Server-->>Renderer: Global SSE 推送 work_item(needs_you) / inbox(pending) / run(completed|failed)
    Renderer->>Renderer: 刷新 Query 缓存、重算 Bot 未读会话数、同步 Dock 角标与窗口标题
    Renderer->>Main: IPC 请求派发通知 (hostId, notificationId, level=P0|P1, botId, botName, sessionId, workItemId?, title, body)

    Main->>Main: 1. 校验会话是否已读 (wasRead) -> 2. 更新托盘提醒态
    Main->>Main: 3. 校验总开关、等级开关、bot/session muted 与 effectiveDnd (P0 且 allowP0Bypass=true 可穿透)
    Main->>Main: 4. 校验前台焦点静默 (suppressWhenFocused && mainWindow.isFocused() && isActiveTarget)
    Main->>Main: 5. 校验 [hostId, targetKey] 突发冷却防抖窗口
    Main->>OS: 探测系统通知权限并调用 new Notification({ title, body }) (存入 activeNotificationsById 防 GC 回收)

    OS-->>Main: 用户点击系统桌面通知弹窗 (click 事件)
    Main->>Main: 释放 activeNotificationsById 句柄 + app.focus({ steal: true }) + safelyRevealWindow()
    Main-->>Renderer: IPC 发送 ui:openNotificationTarget({ hostId, botId, sessionId, workItemId })
    Renderer->>Renderer: 按需切换目标 HostProfile -> 路由跳转 /s/:sessionId -> 若含 workItemId 则展开右栏打开 ItemDetailView
```

---

## 4. 核心领域模型与字段关系

### 4.1 未读、静音与全局通知设置模型

```mermaid
erDiagram
    BOTS ||--o{ SESSIONS : "1:N 聚合计算未静音/静音未读会话数"
    BOTS ||--o{ WORK_ITEMS : "1:N 统计 status=needs_you 待拍板数"
    SESSIONS ||--o{ INBOX_ITEMS : "1:N 统计 pending 工具审批数"

    BOTS {
        string id PK
        string name "发送方 Bot 纯名 (用于通知标题)"
        bool muted "Bot 级静音开关 (拦 P1/P2，不吞 P0)"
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
        json value_json "全局配置 JSON (扩展 notification_prefs 与免打扰策略)"
        int revision "乐观锁版本号"
    }
```

### 4.2 通知投递判定矩阵

| 事件等级与触发源 | 常规态（未静音） | 单会话或单 Bot `muted = true` | 免打扰生效（`allow_p0_bypass = true`） | 免打扰生效（`allow_p0_bypass = false`） | 当前窗口聚焦且正处目标会话 |
| :--- | :---: | :---: | :---: | :---: | :---: |
| **P0**：`Needs you` 提问 / L2 工具审批 / 服务异常降级 | 琥珀提示 + 系统弹窗 | 琥珀提示 + 系统弹窗（防流程死锁） | **穿透**：琥珀提示 + 系统弹窗 | 仅保留应用内静态琥珀点，静默弹窗 | 仅渲染对话流/详情卡，**静默弹窗** |
| **P1**：回合回复完成 / 运行报错 `failed` | 单色未读数 + 系统弹窗 | 降级为 P2 浅灰 `BellOff`，**静默弹窗** | 侧栏浅灰数字，**静默弹窗** | 侧栏浅灰数字，**静默弹窗** | 自动推进 `last_read_seq`，**静默弹窗** |
| **P2**：已静音对象的新消息 / 后台静默同步 | 浅灰数字 + `BellOff`，**永不弹窗** | 浅灰数字 + `BellOff`，**永不弹窗** | 浅灰数字 + `BellOff`，**永不弹窗** | 浅灰数字 + `BellOff`，**永不弹窗** | 自动推进 `last_read_seq`，**永不弹窗** |

### 4.3 核心领域不变量

1. **未读位点闭区间与单位唯一不变量**：对任意会话恒有 `0 <= last_read_seq <= latest_seq`（后端拒绝负数或超界 `mark_read_seq` 写入并返回 `422`）；Bot 的 `unread_session_count` 严格等于其名下 `archived_at IS NULL AND ephemeral = 0 AND latest_seq > last_read_seq AND sessions.muted = 0`（且当 `bot.muted = 0` 时）的会话行数。
2. **单会话静音即时扣减不变量**：将某条未读会话置为 `muted = true` 后，所属 Bot 与文件夹的 `unread_session_count` 立即减 `1`、`muted_unread_session_count` 加 `1`，绝不允许因前后端取最大值把已静音会话重新顶回高对比未读数。
3. **通知句柄防垃圾回收不变量**：Electron 主进程创建的每一个活跃 `Notification` 实例必须在模块级 `activeNotificationsById` 注册表中强引用持有，直至触发 `click`、`close` 或 `failed` 事件后才注销监听器并释放，杜绝 V8 GC 提前回收导致点击通知无响应。
4. **断线重连零重复轰炸不变量**：SSE 断线重连通过 `/v1/events/changes?after=<seq>` 批量追赶历史增量时，仅刷新界面状态与未读角标，不得对重连前已产生或已读的历史事件补发桌面弹窗。

---

## 5. 跨端接口、SSE 事件与 CLI 契约

### 5.1 Public Control Plane 接口

- **Bot 与会话已读/静音控制**：
  - `POST /v1/bots/:bot_id/mute` / `POST /v1/bots/:bot_id/unmute`：切换单 Bot 静音开关。
  - `PATCH /v1/sessions/:sid`：支持 `{ mark_read_seq?: number, mark_unread?: boolean, muted?: boolean, expected_revision?: number }`，原子更新已读位点或单会话静音状态，并在返回值与 Outbox `patch` 中携带最新未读状态。
  - `POST /v1/bot-folders/:folder_id/mark-read`：将该文件夹内未置顶成员的未读会话批量推进至已读。
- **跨端通知与免打扰设置**：
  - `GET /v1/settings` / `PATCH /v1/settings`：读写 `suppress_notifications_while_focused` 与 `notification_prefs`（含 P0/P1 分级、手动/倒计时 `until_at`、跨午夜 `schedule`、`allow_p0_bypass` 与 `dock_badge_mode`）。
  - `GET /v1/bootstrap` / `GET /v1/bots`：每个 Bot 摘要同时返回 `unread_session_count`、`muted_unread_session_count`、`active_run_count` 与合并后的 `needs_you_count`。

### 5.2 实时同步与桌面 IPC 契约

- **Global Delta SSE（`GET /v1/events/stream`）**：
  - `session`（`updated`）、`run`（`state_changed`：驱动 `active_run_count` 与完成/失败通知）、`work_item`（`state_changed`：驱动 `needs_you` 提醒）、`inbox`（`created` / `state_changed`）、`bot`（`updated`）与 `settings`（`updated`）。
- **Electron Preload IPC 桥（`window.elloDesktop`，对齐 `@ello/desktop-contract`）**：
  - `window.elloDesktop.setUnreadBadge({ count, hasNeedsYou })`：同步更新 macOS Dock 角标、托盘提醒图标与窗口标题（紧急待拍板布尔字段严格为 `hasNeedsYou`）；
  - `window.elloDesktop.showNotification(id, title, body)` / `window.elloDesktop.onNotificationClick(listener)`：主进程投递原生通知并在用户点击时回传 `DesktopNotificationClickEvent`，配合系统通知权限探测与系统设置跳转引导直达目标会话或 `ItemDetailView`。

### 5.3 `ello` CLI 契约

```bash
# 1. 查看全局未读与待你处理汇总
ello unread summary [--json|--text]

# 2. 会话与 Bot 已读/未读及静音管理
ello session read <session_id>
ello session unread <session_id>
ello session mute <session_id>
ello session unmute <session_id>
ello bot mute <bot_id_or_name>
ello bot unmute <bot_id_or_name>

# 3. 命令行查询与控制免打扰（DND）
ello dnd status [--json|--text]
ello dnd on [--for 30m|1h|until-morning] [--allow-p0-bypass=true|false]
ello dnd off
ello dnd schedule --start 23:00 --end 08:00 [--enable|--disable]
```

---

## 6. 关键设计取舍

1. **按「未静音未读会话数」而非「未读消息/工具记录条数」计未读**：Agent 执行一轮任务常产生数十条工具调用与输出片段，若累加记录条数会在几分钟内刷出 `99+` 制造无意义的数字焦虑；以会话为粒度统计，用户一眼即可判断「有几个话题出了新进展」。
2. **废除 `bots.notify_prefs_json`，统一用「全局分级 + Bot/会话 `muted`」**：为每个 Bot 维护独立的 `ask/done/fail` 三维开关既增加配置负担，又极易与全局免打扰规则冲突；单开关 `muted` 配合「静音拦 P1/P2、不吞 P0 阻塞事项」一条直观规则即可覆盖全部日常场景。
3. **原生桌面通知统一收敛至 Electron 主进程管理生命周期与点击路由**：渲染进程直接调 Web `Notification` API 既无法控制 macOS 窗口抢焦（`app.focus({ steal: true })`）与权限探测，也容易在路由重渲染时丢失点击回调；由主进程统一门控、防抖、保活句柄并下发结构化跳转目标，彻底解决点通知跳回空白首页的顽疾。
