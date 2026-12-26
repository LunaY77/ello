# 实时流与 WebSocket 通信协议（Global/Session SSE + 3 路 WS）

本篇完整定义 Ello 控制面的实时传输协议栈：30 秒一次性流票据鉴权、Global Delta SSE 增量同步帧、Per-Session SSE 全部 20 种流式事件契约、3 条双向 WebSocket（`/v1/ws`、`/v1/terminals/:tid/ws`、`/v1/hosts/bridge` JSON-RPC 2.0）帧格式与关闭码，以及递归 JSON 安全的 `SecretRedactor` 实时脱敏管线。源码位于 `server/biz/handler/realtime/`、`server/biz/service/session/sse/`、`server/biz/service/auth/`、`server/biz/service/hostbridge/{hub,protocol}/` 与 `server/pkg/eventbus/`。关联阅读：[控制面架构](./control-plane.md) · [前端数据流与实时同步](../frontend/data-flow-and-realtime-sync.md) · [分屏工作台与真终端](../product/08-workbench-code-and-terminal.md) · [内置浏览器与人工接力](../product/09-builtin-browser-and-handoff.md)。

---

## 1. 30 秒短票据流鉴权与跨全通道 `4401` 在线踢线

浏览器原生 `EventSource` 与 `WebSocket` 建连 API 不支持自定义 `Authorization` 请求头；若将长期有效的 `api.token` 或配对设备 Token 拼入 URL Query，极易在日志、历史记录与抓包中泄露主凭据。Ello 提供**双轨握手鉴权 + 角色通道隔离 + 毫秒级吊销踢线**：

### 1.1 双轨鉴权与通道作用域绑定

1. **渲染层短票据通道（`POST /v1/auth/stream-ticket`）**：
   - 客户端先用 `Authorization: Bearer <token>` 换取带 `channel` 作用域（`events`、`session`、`terminal`、`host_bridge`）的短票据 `stk_<random>`；
   - **硬性不变量**：有效期严格 **`30 秒`**，进程内有界容量（满时 FIFO 淘汰最旧未消费票据），**建连握手时原子校验 `channel` 并立即销毁，单次有效绝不可重放**；
   - 随后携带 `?ticket=stk_...` 发起 SSE 或 WebSocket 建连。
2. **原生头直连通道（CLI / Electron 主进程 / `ello-node`）**：
   - 直接在 HTTP 升级或 SSE 请求头携带 `Authorization: Bearer <token>`，服务端以常量时间比对校验；
   - **防伪造身份铁律**：凡经过认证的 WebSocket 连接一律由服务端自增分配唯一 `connID`，并从已验签凭据提取真实 `DeviceID` 与 `Role`，**无条件忽略 URL Query 中任何不可信的 `?device_id=` 或 `?conn_id=` 参数**。

### 1.2 标准 WebSocket 关闭码与在线吊销联动

| WS 关闭码 | 常量语义 | 触发条件与客户端标准响应 |
| :---: | :--- | :--- |
| **`1000`** | `WSCloseNormal` | 正常会话结束（如终端子进程退出并下发完 `exit` 帧后优雅关闭） |
| **`1001`** | `WSCloseGoingAway` | 服务端进入 `DrainState` 正在优雅停机，或心跳 Ping 写失败；客户端应进入退避重连 |
| **`4401`** | `WSCloseDeviceRevoked` | **凭据无效/票据过期，或已配对设备被在线吊销**；客户端必须立即停止自动重连、清空本地缓存并返回配对连接页 |
| **`4403`** | `WSCloseForbidden` | **角色越权**（例如 `execution_node` 节点尝试附着交互式终端 `/v1/terminals/:tid/ws`，或非宿主凭据尝试接入 `/v1/hosts/bridge`） |
| **`4404`** | `WSCloseTerminalNotFound` | `/v1/terminals/:tid/ws` 请求的 `terminal_id` 不存在或已销毁 |

**跨通道同步踢线（`multiRevocationNotifier`）**：当管理员吊销某台设备（`WriteTx` 提交 `entity="device", action="deleted"`）时，提交后回调立即触发 `KickDevice(deviceID, 4401, "Device revoked")`，在**不持有各网关内部互斥锁跨 `Close()` 调用**的前提下，同步向 `/v1/ws`、`/v1/terminals/:tid/ws`、`/v1/hosts/bridge` 发送 `4401` 关闭帧，并一并切断该设备名下所有活跃 Global SSE 订阅流。

---

## 2. 通道一：Global Delta SSE（`GET /v1/events/stream`）

全局控制面变更流由 `DBPair.SetOnCommittedChange` 与 `realtime.GlobalEventBus` 直接驱动，向前端各工作台同步多实体增量状态及跨工作台自动铺场指令。

### 2.1 容量参数、心跳检测与慢消费者无死锁驱逐

- **环形缓冲与队列**：内存重放环默认保留最新 **`1024` 帧**（`defaultMaxReplay`），单订阅者缓冲通道 **`256` 帧**（`defaultSubscriberQueueSize`）；启动时从 SQLite `change_events` 最大 `seq` 播种初始游标 `SeedSeq`。
- **GUI 订阅者识别（`?client=gui`）**：桌面端/移动端 UI 建连 `GET /v1/events/stream?client=gui` 时，订阅条目会标记 `clientKind = "gui"` 并计入 `GlobalEventBus.ActiveGUISubscriberCount()`；无头 CLI 监听命令（如 `ello events watch`）绝不传 `client=gui`，不会被服务端误判为桌面端在线。
- **跨平台 15 秒写错断连检测**：每隔 **`15 秒`** 写出标准 SSE 注释帧 `: ping\n\n`；底层 socket 一旦返回写错误立即感知半开连接并回收订阅协程。同时提供 `POST /v1/events/cancel`（返回 `{"cancelled":true,"stream_id":"..."}`）供客户端切主机或卸载时主动断流。
- **非重入锁外驱逐不变量**：当某个慢客户端 `256` 帧缓冲满时，`PublishNamed` 先在 `b.mu` 锁内将其移出 `subscribers` 表，**释放 `b.mu` 后**再排空一格塞入 `resync_required(reason="slow_consumer")` 并调用 `sub.Close`，彻底杜绝 `Close -> removeSubscriber` 反向抢锁死锁。

### 2.2 线级 SSE 帧结构与断线补偿状态机

**1. 正常增量帧（带单调递增 `id: <seq>`）**：
`event` 按实体类型映射为 `entity.changed`（默认）、`device.created`、`device.updated`、`device.revoked`、`swarm.task_updated`、`swarm.dispatch_updated`、`bot.message_created`、`bot.message_consumed`、纯内存节流运行态摘要 `run.activity` 或跨工作台铺场联动事件：

```text
id: 1052
event: entity.changed
data: {"seq":1052,"event":"entity.changed","entity":"work_item","entity_id":"witem_01J...","op":"state_changed","revision":4,"payload":{"db_seq":1052,"status":"needs_you"},"scope":{"bot_id":"bot_01J...","session_id":"sess_01J..."},"at":"2026-12-20T09:30:00.120Z"}
```

**1.1 纯内存节流运行态摘要帧 `run.activity` 与 `RunActivityTracker` 生命周期（不落 SQLite `change_events` 表）**：
由 `RunScheduler` 内的 `RunActivityTracker`（`server/biz/service/session/scheduler/activity.go`）与 `GlobalEventBus.PublishRunActivity`（`server/biz/handler/realtime/global_bus.go`）协同驱动，让父会话底部实时委派胶囊、单 Bot 总览缩略卡片与工作项列表在不为每个子会话并发建连多条 Per-Session SSE 的前提下即时感知运行态与当前动作：

```text
id: 1053
event: run.activity
data: {"seq":1053,"event":"run.activity","entity":"run","entity_id":"run_01J...","op":"activity","payload":{"bot_id":"bot_01J...","session_id":"sess_01J...","parent_session_id":"sess_01H...","run_id":"run_01J...","status":"running","current_activity":"bash: go test -race ./..."},"scope":{"bot_id":"bot_01J...","parent_session_id":"sess_01H...","run_id":"run_01J...","session_id":"sess_01J..."},"at":"2026-12-20T09:30:01.250Z"}
```

- **线级契约与 `started_at` 投影规则**：
  - 信封固定 `event: "run.activity"`、`entity: "run"`、`entity_id: "<run_id>"`、`op: "activity"`、`revision: null`（不写 SQLite `change_events`）、`scope: {bot_id, session_id, run_id, parent_session_id?}` 与帧时间戳 `at`；
  - `payload`（`realtime.RunActivityPayload`）携带 6 个字段：`bot_id`、`session_id`、`parent_session_id`（可空）、`run_id`、`status`（`queued | running | waiting_for_user | waiting_for_peer | completed | failed | cancelled | interrupted`）与 `current_activity`（折叠空白后经 `SecretRedactor.RedactAndTruncate` 脱敏并截短至最多 **`140` 字符**）；
  - 前端 `ChangeSyncBridge` 收到 `run.activity` 后原地修补 `queryKeys.session(session_id)` 的 `active_run` 缓存（新 Run 将 `started_at` 置为 `delta.at`，同一 Run 延续原 `active_run.started_at ?? delta.at`；终态时清空 `active_run`），并同步更新父会话委派列表中的 `status` 与 `current_activity`；权威 `started_at` 与 `elapsed_seconds` 则由 `GET /v1/sessions/:sid/delegations`（`SessionDelegationView`）从 `runs` / `swarm_dispatches` 聚合水合。
- **`RunActivityTracker` 与 `GlobalEventBus` 内存生命周期（四阶段有界零泄漏）**：
  1. **登记（`TrackRun`）**：`RunScheduler` 为新入队 Run 落库后调用 `TrackRun(runID, botID, sessionID, parentSessionID, status)`，写入受上限 **`1024`**（`maxTrackedActivityItems`）约束的内存索引表 `byRun` / `bySession`（满时驱逐非当前会话条目），同时供 `GET /v1/sessions/:sid/delegations` 零查库读取最新活动短语；
  2. **观测与无环锁转发（`ObserveEvent`）**：监听单会话 4 类事件——`tool.started`（提取标题/摘要/关键参数如命令、文件名）、`approval.requested`（切为 `waiting_for_user` 并生成脱敏等待提示）、`approval.resolved`（恢复 `running`）以及 `run.state`（含 `state="compacting"|"retrying"` 过程提示与四类终态）；更新内存记录后**先释放 `RunActivityTracker.mu` 再调用 `publisher.PublishRunActivity`**，保持与 `GlobalEventBus`、`RunScheduler` 的锁序严格无环；
  3. **每 Run 节流与状态穿透（`PublishRunActivity`）**：`GlobalEventBus` 维护容量上限 **`4096`**（`maxTrackedRunActivityStates`，满时淘汰最旧时间戳条目）的 `runActivityState` 节流表；同状态非终态下，文案未变化或距上次发送不足 **`1.5 秒`**（`defaultRunActivityMinInterval`）的更新会被丢弃；一旦发生**状态切换**或进入**终态**（`completed / failed / cancelled / interrupted`），立即绕过节流发射并从 `runActivityState` 删除该 `run_id`；
  4. **终态与异常兜底清理（`ClearRun`）**：除终态 `run.state` 在 `ObserveEvent` 内即时摘除外，`RunScheduler.finalizeActiveRun` 退出路径无条件调用 `ClearRun(runID, sessionID)` 并联动 `GlobalEventBus.ClearRunActivity(runID)`，确保正常完结、取消或异常中断的 Run 均不留内存残留。

```mermaid
sequenceDiagram
    autonumber
    participant Sched as RunScheduler
    participant Tracker as RunActivityTracker (上限 1024 项)
    participant GBus as GlobalEventBus (1.5s 节流 · 上限 4096 项)
    participant UI as 前端 ChangeSyncBridge

    Sched->>Tracker: TrackRun(runID, botID, sessionID, parentSessionID, queued)
    loop 单会话运行期 (tool.started / approval.* / run.state)
        Sched->>Tracker: ObserveEvent(StreamEvent)
        Tracker->>Tracker: SecretRedactor.RedactAndTruncate(140) 并释放 tracker.mu
        Tracker->>GBus: PublishRunActivity(RunActivityPayload)
        alt 状态切换 或 距上次发送达 1.5s 且文案变化
            GBus-->>UI: run.activity (op=activity, 仅内存不写 change_events)
            UI->>UI: 原地修补 session.active_run (含 started_at) 与父会话委派卡片
        else 同状态 1.5s 内重复或高频事件
            GBus->>GBus: 节流丢弃
        end
    end
    Sched->>Tracker: 终态 run.state + finalizeActiveRun 调 ClearRun(runID, sessionID)
    Tracker->>GBus: PublishRunActivity(terminal) + ClearRunActivity(runID)
    Note over Tracker,GBus: 删除 byRun / bySession 与 runActivityState 条目，零内存泄漏
```

**1.2 纯内存瞬态导航事件 `ui.navigate` 与 `POST /v1/workbench/focus`（不落 SQLite `change_events` 表）**：
由 `POST /v1/workbench/focus`（放行 `RoleLocalAdmin`、`RoleUIClient` 与 `RoleAgentRun`，绑定 `workbench:focus` Scope）触发，用于从宿主机终端或受限 Agent Run 安全引导桌面端定位至 `session | bot | work_item | diff | terminal | file | browser | url | mission_control | automations | settings`：

```text
id: 1054
event: ui.navigate
data: {"seq":1054,"event":"ui.navigate","entity":"workbench","entity_id":"nav_1","op":"navigate","payload":{"request_id":"nav_1","target_type":"work_item","target_id":"witem_01J...","bot_id":"bot_01J...","focus":false,"at":"2026-12-25T06:30:00.000Z"},"scope":{"bot_id":"bot_01J..."},"at":"2026-12-25T06:30:00.000Z"}
```

- **GUI 在线快路径与回执等待**：
  - 当 `ActiveGUISubscriberCount() == 0` 时，服务端 0ms 立即返回 `{"ok":true,"request_id":"...","target_type":"...","focus":false,"delivered_to_gui":false,"ack_status":"no_gui_connected"}`，不阻塞也不拉起桌面端；
  - 当 `ActiveGUISubscriberCount() > 0` 时，服务端先在 `workbench.Service.ackWaiters` 预注册 `request_id`，再经 `GlobalEventBus.PublishNamed("ui.navigate", "workbench", requestID, "navigate", nil, payload, scope, 0)` 广播纯内存瞬态帧，并等待 `POST /v1/workbench/ack`（兼容 `navigated`、`layout_applied`、`ignored`、`failed`）；超过 `1500ms` 未收到回执时返回 `delivered_to_gui: true, ack_status: "pending"`。
- **防抢焦与范围隔离硬边界**：
  - `RoleAgentRun` 请求无论请求体传何值，服务端一律强锁 `focus = false`；
  - 仅本机回环/UDS 来源的 `RoleLocalAdmin` 允许 `focus = true`，其余（含 LAN/Tailscale `RoleUIClient`）一律强覆写为 `focus = false`；
  - 服务端校验目标实体存在性（不存在返回 `404`），并对 `RoleAgentRun` 叠加归属与可见性隔离：`session` 限本人或可观测子会话、`work_item` 强制通过工作项读权限校验、`file`/`diff` 严格限定在可见工作树或受管目录内（拦截 `..` 与符号链接逃逸）、`terminal` 限本人租约或工作树范围、`url`/`browser` 仅放行 `http://`/`https://` 或受限目录内 `.html` 文件（严禁 `javascript:`、`data:` 及越界 `file://`）。

**2. 游标失效重同步指令帧（严禁带 `id:` 行，防止污染客户端 `Last-Event-ID`）**：
当重连携带的 `Last-Event-ID` 命中 `invalid_cursor`、`cursor_ahead`、`cursor_evicted` 或运行期触发 `slow_consumer` 时下发：

```text
event: resync_required
data: {"event":"resync_required","reason":"cursor_evicted","requested_seq":120,"oldest_available_seq":512,"latest_seq":1535,"at":"2026-12-20T09:30:05.000Z"}
```

```mermaid
sequenceDiagram
    autonumber
    participant UI as 前端 ChangeSyncBridge
    participant Hertz as 公开 Hertz (/v1/auth, /v1/events)
    participant Bus as realtime.GlobalEventBus (1024 环)
    participant Reader as SQLite ReaderDB (change_events)

    UI->>Hertz: POST /v1/auth/stream-ticket (channel=events)
    Hertz-->>UI: 200 返回短票据 stk_... 与 expires_at
    UI->>Bus: GET /v1/events/stream?ticket=stk_... (携带 Last-Event-ID 1050)

    alt 1050 位于内存 1024 环形窗口内
        Bus-->>UI: 顺序重放 1051..latest_seq + 实时增量 + 每 15s 发送 ping 注释帧
    else cursor_evicted / cursor_ahead / invalid_cursor / slow_consumer
        Bus-->>UI: 下发 resync_required 事件帧 (不含 id 行)
        UI->>Hertz: GET /v1/events/changes?after=1050&limit=200
        Hertz->>Reader: 免锁 WAL 快照分页读取
        Reader-->>UI: 返回 items, latest_seq, has_more, resync_required
        alt 数据库仍保留完整区间 (resync_required == false)
            UI->>UI: 按 seq 幂等推进 TanStack Query 缓存
        else 早期变更已归档清理 (resync_required == true)
            UI->>Hertz: GET /v1/bootstrap 全量刷新基础状态
        end
    end
```

---

## 3. 通道二：Per-Session 多路复用 SSE（`GET /v1/sessions/:sid/stream`）

高频对话打字机流与全局通道物理隔离，由 `server/biz/service/session/sse/` 独立维护：

- **0ms 首包刷新握手**：`StreamSSE` 在完成 `Subscribe` 挂载订阅者后，**立即同步发出 `: connected\n\n` 注释帧**，确保客户端 `onOpen` 零延迟收到 HTTP `200` 响应头，且绝不漏掉建连瞬间并发产生的首条模型分片。
- **有界内存与空闲会话 LRU 淘汰**：单会话重放环容量 **`512` 帧**，单订阅者队列 **`256` 帧**，全局最多驻留 **`1024` 个会话通道**（超出上限时按 LRU 自动回收订阅数为 `0` 的空闲通道），每 `15s` 发送 `: ping\n\n`。
- **非 HTML 转义规范 JSON**：统一使用 `SetEscapeHTML(false)` 编码，保证代码片段中的 `<`、`>`、`&` 原样传输不被转义为 `\u003c`。

### 3.1 单会话 `StreamEvent` 统一信封

```json
{
  "seq": 42,
  "event": "tool.started",
  "session_id": "sess_01JEXAMPLE0000000000000000",
  "harness": "native",
  "run_id": "run_01JEXAMPLE0000000000000001",
  "payload": {
    "call_id": "call_01",
    "tool_name": "edit",
    "summary": "server/biz/app/serve.go"
  },
  "at": "2026-12-20T09:31:12.004Z"
}
```

### 3.2 全部 20 种规范单会话事件契约真值表

| # | `event` 名称 | 所属类别 | `payload` 核心字段结构与校验不变量 |
| :-: | :--- | :--- | :--- |
| 1 | `run.state` | 运行状态 | `{"status": "queued\|running\|waiting_for_user\|waiting_for_peer\|completed\|failed\|cancelled\|interrupted"}` |
| 2 | `text.delta` | 模型输出流 | 模型可见回复增量分片（流式渲染草稿，不逐帧写库） |
| 3 | `thinking.delta` | 模型输出流 | 模型推理思考增量分片 |
| 4 | `tool.started` | 工具生命周期 | 工具调用启动通知，含 `call_id`、工具名、展示标题与脱敏参数摘要 |
| 5 | `tool.delta` | 工具生命周期 | 长耗时工具（如前台 Shell / 远端命令）运行期增量输出片段 |
| 6 | `tool.finished` | 工具生命周期 | 工具调用结算结果，含 `call_id`、`outcome`（`success\|retry\|failed`）、耗时与脱敏输出摘要 |
| 7 | `approval.requested` | 内联审批 | **仅在 `inbox_items` 真实落库提交 `inb_*` 记录之后**经 `ApprovalRequest.OnRequested` 发射（自动放行、会话内已记住规则、L3 策略硬拦截或持久化失败时的 fail-closed 分支均不发射任何审批事件）；载荷严格对应 `ApprovalRequestedEventPayload`（`{request_id, inbox_item_id?, tool_name, arguments, summary?, args_hash?, revision?, risk_level?}`），其中 `arguments` 归一为合法 JSON 对象并递归脱敏，`summary` 经 `SecretRedactor.RedactText` 脱敏 |
| 8 | `approval.resolved` | 内联审批 | 仅对实际发起过 `approval.requested` 的交互审批闭合时发射，携带 `{request_id, inbox_item_id?, approved, reason}` 驱动对话流审批卡实时闭合 |
| 9 | `context.updated` | 上下文透视 | `{tokens, prev_tokens?, window, context_tokens, context_window, breakdown?: {precision, system_prompt, system_tools, skills, memory_files, messages, autocompact_buffer, free_space}, kind?, trigger?, tokens_before?, tokens_after?, pruned?}` |
| 10 | `subagent.started` | 子代理协作 | 深度受限子代理启动通知（含 `subagent_id`、`role`） |
| 11 | `subagent.progress` | 子代理协作 | 子代理轮次与工具执行阶段进度 |
| 12 | `subagent.completed` | 子代理协作 | 子代理汇总结论、总轮次与 Token 消耗 |
| 13 | `queue.updated` | 排队与转向 | `{queue_item_id, status, delivery_mode, position}`，反映 `run_queue_items` 入队、插队转向或取消 |
| 14 | `browser.agent_cursor` | 受管浏览器 | **强校验必填精确小写 `browser_tab_id`**（严禁废弃别名 `browser_page_id`），携带目标元素/坐标驱动桌面同屏虚拟光标 |
| 15 | `browser.handoff_required` | 受管浏览器 | **强校验必填精确小写 `browser_tab_id` 与枚举 `reason`**（仅允许 `passkey \| captcha \| login \| payment \| permission \| other`），通知用户人工接管登录/验证码 |
| 16 | `workbench.command` | 工作台铺场 | 载荷结构为 `{command_id, action, bot_id, bot_name?, session_id?, tab_kind?, pane?, focus, terminal_id?, browser_tab_id?, lease_id?, url?, reuse_origin?, file_path?, view_mode?, line?, title?, summary?}`；服务端自动从 `caller.SessionID`（或租约元数据）透传 `session_id`，同步发布至单会话 SSE 与 Global SSE（`scope: {bot_id, session_id?}`），驱动每会话二叉树分屏工作台精准落位，前端完成后通过 `POST /v1/workbench/ack` 回执确认 |
| 17 | `suggestion.generated` | 交互辅助 | 单轮完成后推送的后续快捷追问建议 |
| 18 | `system.notice` | 系统时间线 | 时间线结构化通知（含 `session.activity` 统一活动流动词 `item_updated\|asked\|commented\|handed\|spawned\|watch_armed\|watch_over\|watch_cancelled`、`bot.create_offer`、`bot.create_offer.resolved`、引擎切换、旁路合并）；工作项活动行与唤醒节点落盘后经不递增 `revision` 的小事务回写原话锚点并广播 `work_item` `entity.changed` 增量刷新 |
| 19 | `error` | 异常上报 | 顶层扁平 RFC 9457 `ProblemDetail`（含 `code`、`detail`、`origin`、`retryable`、`hint`、`request_id`、`trace_id`、`details`） |
| 20 | `resync_required` | 断线重同步 | 无 `id:` 行：`{event: "resync_required", session_id, reason: "cursor_evicted\|cursor_ahead\|invalid_cursor", requested_seq, oldest_available_seq, latest_seq, at}` |

### 3.3 CLI 纯标准库 `StreamSSE` 游标与断流消费规范

独立 `ello` CLI（`cli/internal/transport/sse.go`）基于 Go 标准库实现零第三方依赖的 SSE 消费器，支撑 `ello events watch`、`ello session stream` 与 `ello session send --stream`：

- **独立零超时客户端与有界行读取**：共享基础 `http.Transport`（保留 UDS dialer 与非环回明文 HTTP 拒绝策略）构造专用 `Timeout: 0` 流客户端；严禁使用 64 KiB 上限的 `bufio.Scanner`，统一采用 `bufio.Reader.ReadSlice('\n')` 搭配 `8 MiB` 单行硬上限，严格按 WHATWG SSE 规范兼容 `\r\n`/`\n` 并以 `\n` 拼接多行 `data:`。
- **45 秒读空闲看门狗与首帧握手**：每条事件帧与注释行（`:connected`、`: ping`）均刷新 `45 秒` 读空闲计时器；收到首条 `:connected` 注释帧时触发 `OnConnected` 回调。`ello session send --stream` 严格先连 `GET /v1/sessions/:sid/stream` 并等到 `:connected` 后再发送 `POST /v1/sessions/:sid/messages`，同时在拿到 `202 Accepted` 的 `run_id` 前暂存早到帧，保证零漏首帧。
- **游标保真与 `resync_required` / `slow_consumer` EOF 处理**：
  - 仅在事件帧携带非空 `id:` 时更新 `LastEventID`，无 `id:` 的 `resync_required` 帧绝不覆写已保存游标；
  - `ello events watch` 走 `GET /v1/events/stream`（传 `Last-Event-ID` / `?after=<seq>`，绝不传 `client=gui`），`ello session stream` 走 `GET /v1/sessions/:sid/stream`（传 `Last-Event-ID` / `?last_event_id=<id>`）；两者均为宿主专属命令，在 Agent Run 下本地 Fail-Closed 返回退出码 `3` + `auth.host_token_required`；
  - 收到 `resync_required` 时向 `stdout` 输出结构化提示并立即退出避免死循环；遇到 `slow_consumer` 导致的非预期 EOF 时通过扁平 RFC 9457 `stderr` 错误信封回传 `common.service_unavailable` 与最后 `last_event_id` 续读命令提示并以退出码 `6` 退出。

---

## 4. 通道三：3 条双向 WebSocket 完整帧协议

全部 WebSocket 端点统一通过 Hertz 官方 `adaptor.HertzHandler` 桥接至 **`github.com/gorilla/websocket`**（读写缓冲区各 `64 KiB`）。

### 4.1 设备在线与控制通道（`WS /v1/ws`）

- **鉴权作用域**：`channel = "events"`，要求 `RoleLocalAdmin` 或 `RoleUIClient`。
- **连接职责**：维护已配对桌面端/移动端的实时在线状态（登记于 `Hub.wsByDev[deviceID]`），支持 `>= 64 KiB` 双向文本/二进制保活回显；一旦设备被吊销，服务端立即主动下发 `4401` 关闭帧强制下线。

### 4.2 交互式真 PTY 终端通道（`WS /v1/terminals/:tid/ws`）

由 `realtime.PTYWSGateway` 驱动，支持人类终端页签按 `terminal_id` 真实附着到用户新建或 Agent `ello space terminal run / stage` 拉起的后端 PTY 进程，完整重放历史画面并实时接管交互：

```mermaid
sequenceDiagram
    autonumber
    participant TermUI as 前端 TerminalTab (xterm.js / ghostty-web)
    participant GW as PTYWSGateway (/v1/terminals/:tid/ws)
    participant PTY as workspacert/terminal & pkg/pty

    TermUI->>GW: WS 升级握手 (?ticket=stk_... channel=terminal 或 Bearer)
    Note over GW: 认证失败关 4401 · execution_node 角色关 4403 · 终端不存在关 4404
    GW->>PTY: AttachClient() + Subscribe() 获取环形历史快照
    loop 按 16 KiB 分块发送
        GW-->>TermUI: [Binary Frame] 历史终端字节流重放
    end
    GW-->>TermUI: [Text JSON] type=replay_done (terminal_id, cols=120, rows=36, status=running)
    GW-->>TermUI: [Text JSON] type=process (active=true, label=pnpm dev)

    par 双向全双工循环 (每 30s WS Ping / 10s Pong 超时 · 入站上限 256 KiB)
        TermUI->>GW: [Binary 或纯文本] 或 JSON 控制帧 (type=input | resize | signal | ping)
        GW->>PTY: Write / Resize(cols, rows) / SendSignal(SIGINT...)
    and 实时输出与 250ms 前台进程状态感知
        PTY-->>GW: stdout/stderr 流与前台子进程变化
        GW-->>TermUI: [Binary Frame] 实时输出 或 [Text JSON] type=process
    end

    PTY-->>GW: 进程退出 (ExitCode)
    GW-->>TermUI: [Text JSON] type=exit (code=0)
    Note over GW,TermUI: 发送 1000 Close 控制帧 + 40ms 有界排空对端帧防 Windows TCP RST 丢包
```

**终端 WebSocket 双向帧契约表**：

| 方向 | 帧类型 | JSON `type` / 格式 | 字段结构与语义 |
| :--- | :---: | :--- | :--- |
| **服务端 → 客户端** | `Binary` | 原始字节流 | 建连初期按 `16 KiB` 分片重放环形缓冲历史，随后实时推送 PTY 输出字节 |
| **服务端 → 客户端** | `Text (JSON)` | `replay_done` | `{"type":"replay_done","terminal_id":"term_...","cols":120,"rows":36,"status":"running"}`，通知前端历史重放完毕、对齐行列尺寸 |
| **服务端 → 客户端** | `Text (JSON)` | `process` | `{"type":"process","active":true,"label":"vite"}`（无活跃子进程时 `{"type":"process","active":false}`），建连首帧及运行期每 `250ms` 变化时推送 |
| **服务端 → 客户端** | `Text (JSON)` | `exit` | `{"type":"exit","code":0}`，PTY 进程退出码；发出后服务端执行 `40ms` RFC 6455 读排空握手再关 TCP，防止 Windows 回环 `RST` 抹掉刚发出的 `exit` 帧 |
| **服务端 → 客户端** | `Text (JSON)` | `pong` / `error` | `{"type":"pong"}` 响应应用层心跳；`{"type":"error","code":"INVALID_INPUT\|INVALID_RESIZE\|INVALID_SIGNAL\|INVALID_FRAME","message":"..."}` 报告控制帧格式错误且不断开终端连接 |
| **客户端 → 服务端** | `Binary` / `Text` | 原始字节或非 `{` 开头文本 | 直接写入 PTY `stdin`（单帧上限 `256 KiB`） |
| **客户端 → 服务端** | `Text (JSON)` | `input` | `{"type":"input","data":"ls -la\n"}`（专门用于安全输入以 `{` 开头的字面量文本，避免被当成控制帧） |
| **客户端 → 服务端** | `Text (JSON)` | `resize` | `{"type":"resize","cols":140,"rows":42}`（`cols`、`rows` 必须为正整数） |
| **客户端 → 服务端** | `Text (JSON)` | `signal` | `{"type":"signal","signal":"SIGINT"}`（大小写自动归一化，向终端进程投递信号） |
| **客户端 → 服务端** | `Text (JSON)` | `ping` / `pong` | 应用层保活探测与应答（叠加协议层 `30s` WebSocket Ping 控制帧 + `10s` Pong 超时） |

### 4.3 宿主桥接双向 JSON-RPC 2.0 隧道（`WS /v1/hosts/bridge`）

本机 Electron 40 桌面端（提供 `webview_browser` 同屏操控能力）与远端无状态执行节点 `ello-node`（提供跨主机文件/进程执行能力）共享同一套基于 **JSON-RPC 2.0**（`server/biz/service/hostbridge/protocol/`）的多路复用隧道：

- **传输参数与租约代次（`LeaseEpoch`）**：宿主每 **`15s`** 发送心跳，超过 **`45s`** 未续期判定失活，单次 RPC 默认超时 **`30s`**，单主控默认最多同时挂载 **`16` 台**宿主；每次 `host.register` 分配单调递增 `lease_epoch`，旧连接延迟到达的心跳、流分片或注销帧因 `lease_epoch` 过期自动忽略；JSON-RPC `id` 通过 `"s:<str>"` / `"n:<int64>"` 前缀隔离映射，彻底消除字符串 `"1"` 与整数 `1` 的响应串线。

**`WS /v1/hosts/bridge` 核心 JSON-RPC 2.0 方法契约表**：

| 呼叫方向 | `method` 名称 | 类型 | 请求 `params` 核心字段 | 响应 `result` / 机制说明 |
| :--- | :--- | :---: | :--- | :--- |
| **宿主 → 服务端** | `host.register` | Request | `{host_id, capabilities[], cdp_ws_url?, lease?, node_kind: "desktop\|headless_node", os?, arch?, display_name?, transport: "direct\|relay"}` | `{host_id, connection_id, capabilities, status, connected_at, lease_epoch, node_kind, transport}`；能力枚举严格限定 8 项：`webview_browser`、`design_mode`、`macos_computer_use`、`windows_computer_use`、`linux_shell`、`docker_ops`、`local_git`、`local_fs` |
| **宿主 → 服务端** | `host.heartbeat` | Request | `{host_id, lease_epoch?, capabilities?, cdp_ws_url?, active_tab_count?, active_jobs?, at?}` | `{ok: true, host_id, lease_epoch, last_heartbeat_at}` |
| **宿主 → 服务端** | `host.unregister` | Request | `{host_id, lease_epoch?, reason?}` | `{ok: true, host_id, lease_epoch}`，主动优雅下线 |
| **服务端 ↔ 桌面宿主** | `browser.action` / `browser.snapshot` / `browser.event` | Request & Notify | 目标标签页动作、无障碍语义快照拉取及桌面端页面状态上报（`{event, payload}`） | 实现本机桌面在线时 `ello browser *` 优先同屏操控用户可见的 `BrowserTab`（离线自动回退服务端无头池） |
| **服务端 → 远端节点** | `host.exec.start` | Request | `{call_id, idempotency_key, capability, action, args: {argv?, command?, path?}, cwd?, env_overrides?, timeout_sec (<=3600), stream?, max_inline_bytes?}` | `{accepted: true, pid_group?, deduplicated}`，按 `idempotency_key` 防网络抖动重复拉起命令 |
| **远端节点 → 服务端** | `host.exec.chunk` | Notify | `{call_id, lease_epoch, seq (>=1), stream: "stdout\|stderr\|progress", data}` | 实时回传远端执行流式分片 |
| **远端节点 → 服务端** | `host.exec.finish` | Notify | `{call_id, lease_epoch, status: "ok\|error\|cancelled\|timeout", exit_code?, result?, artifacts[]?, duration_ms}` | **大小分流产物机制**：`<= 256 KiB` 小产物以 Base64 + `SHA-256` 内联；`> 256 KiB`（上限 **`50 MiB`**）大产物先走 `POST /v1/hosts/:host_id/artifacts` 上传，仅在通知帧中回传 `artifact_id` |
| **服务端 → 远端节点** | `host.exec.cancel` | Request | `{call_id, reason?}` | `{call_id, status: "cancelling\|ok\|cancelled\|not_found...", already_finished, exit_code?}`；若执行中途节点掉线，服务端保留已收到的脱敏分片并返回 `503 host.unavailable` |

> 标准 JSON-RPC 2.0 错误帧：未知方法返回 `-32601`、参数校验失败返回 `-32602`、非法帧返回 `-32600`、宿主内部执行异常返回 `-32603`。

---

## 5. 递归 JSON 安全的 `SecretRedactor` 实时脱敏管线

若直接对已序列化的整段 JSON 字符串做正则替换，当密钥本身或替换过程涉及引号与转义字符时，极易破坏 JSON 语法导致前端 SSE 解析崩溃。`sse.RedactEventPayload` 与 `eventbus.SecretRedactor` 采用**语法树级递归脱敏**：

1. **键名敏感探测与值双重擦除**：遍历 JSON 对象每一层（最大递归深度 `maxRedactJSONDepth = 32`，超深直接收敛为 `"[REDACTED]"`），先用单字符哨兵探测键名是否命中敏感字段（如 `token`、`api_key`、`secret`、`password`、`authorization`），命中则整值掩码；未命中则对字符串值运行动态运行时密钥表（主 `api.token`、在途 `ert_*` `ELLO_RUN_TOKEN`、连接器与模型密钥）与静态高危特征规则（`sk-*`、`AIza*`、Bearer 头、PEM 私钥块）擦除。
2. **规范重编码保证 100% 合法 JSON**：每一个脱敏后的字符串均通过 `MarshalCanonicalJSONBytes` 重新完成标准 JSON 转义编码，保证推出的每一帧 Global SSE 与 Session SSE 永远是语法合法的紧凑 JSON 对象。
