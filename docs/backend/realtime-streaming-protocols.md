# 实时流与 WebSocket 通信协议

本篇定义控制面的实时通信协议栈：30 秒单次流票据与 4 通道角色硬隔离、Global Delta SSE（14 种事件全表、1024 帧回放环与 `/v1/events/cancel`）、Per-Session SSE（20 种 `EventType` 常量全表、512 帧回放环与 4 种 `ResyncReason`）、终端 PTY WebSocket 二进制与控制帧、`HostBridge` JSON-RPC 2.0 双向方法与 8 项能力安全策略，以及语法树级 `SecretRedactor` 流式脱敏。源码位于 `server/biz/handler/realtime/`、`server/biz/service/session/sse/`、`server/biz/service/auth/`、`server/biz/service/hostbridge/{hub,protocol}/`、`server/pkg/eventbus/` 与 `cli/internal/transport/`。关联阅读：[控制面架构](control-plane.md) · [前端数据流与实时同步](../frontend/data-flow-and-realtime-sync.md) · [分屏工作台、代码与终端](../features/08-workbench-code-and-terminal.md) · [网页预览板与外部自动化技能](../features/09-web-preview-and-external-automation-skills.md)。

---

## 1. 30 秒单次流票据、4 通道角色硬隔离与 `4401` 踢线

浏览器标准 `EventSource` 与 `WebSocket` 构造函数不支持自定义 `Authorization` 请求头；若直接把长期有效的 `api.token` 或配对设备令牌拼在 URL Query 中，主凭据会暴露在连接地址与前端异常快照里。Ello 采用 **「短命单次流票据（Stream Ticket） + 原生 Bearer 头双轨握手 + 消费期活态设备复核」**：

### 1.1 四通道票据签发与角色隔离矩阵（`POST /v1/auth/stream-ticket`）

客户端先持 `Authorization: Bearer <token>` 申请指定 `channel` 的票据 `stk_<random>`，默认有效期 **`30 秒`**，进程内有界 FIFO 池管理，**建连握手核验 `channel` 匹配后立即原子销毁，单次消费绝不可重放**，且消费瞬间重新查库核对配对设备未被吊销并实时刷新其最新 Scope 与 `HostID`：

| 流票据通道 (`channel`) | 对应实时端点 | `local_admin` | `ui_client` | `execution_node` | `agent_run` (`ert_*`) |
| :--- | :--- | :---: | :---: | :---: | :---: |
| **`events`** | `GET /v1/events/stream` · `GET /v1/ws` | 允许 | 允许 | **拒绝 (`403`)** | **拒绝 (`403 auth.host_token_required`)** |
| **`session`** | `GET /v1/sessions/{sid}/stream` | 允许 | 允许 | **拒绝 (`403`)** | **拒绝 (`403 auth.host_token_required`)** |
| **`terminal`** | `GET /v1/terminals/:tid/ws` | 允许 | 允许 | **拒绝 (`403` / WS `4403`)** | **拒绝 (`403 auth.host_token_required`)** |
| **`host_bridge`** | `GET /v1/hosts/bridge` | 允许（本机桌面端） | **拒绝 (`403` / WS `4403`)** | 允许（远端 `ello-node`） | **拒绝 (`403 auth.host_token_required`)** |

> 独立 `ello` CLI、Electron 主进程代理与 `ello-node` 在非浏览器环境可直接携带 `Authorization: Bearer <token>` 请求头升级连接；服务端统一自增分配 `connID` 并从验签凭据提取真实 `DeviceID` 与 `Role`，无条件忽略 URL Query 中任何不可信的 `?device_id=` 参数。

### 1.2 WebSocket 关闭码规范与跨通道毫秒级吊销

| 关闭码 | 常量名 | 触发条件与客户端处置契约 |
| :---: | :--- | :--- |
| **`1000`** | `WSCloseNormal` | 正常完结关闭（如 PTY 子进程退出并发完 `exit` 控制帧后优雅收尾） |
| **`1001`** | `WSCloseGoingAway` | 服务端进入 `DrainState` 停机排空或底层心跳 Ping 写超时；客户端按指数退避重连 |
| **`4401`** | `WSCloseDeviceRevoked` | **票据/令牌无效，或已配对设备被管理员在线吊销**；客户端必须立即停止重连、清除该主机缓存凭据并退回配对连接页 |
| **`4403`** | `WSCloseForbidden` | **角色与通道越权**（如 `execution_node` 连终端 WS，或 `ui_client` 连 `/v1/hosts/bridge`） |
| **`4404`** | `WSCloseTerminalNotFound` | `/v1/terminals/:tid/ws` 目标 `terminal_id` 不存在或已回收 |

当 `WriteTx` 提交设备吊销事件时，`multiRevocationNotifier.KickDevice(deviceID, 4401, "Device revoked")` 在不跨 `Close()` 持有网关内部锁的前提下，同步向 `/v1/ws`、`/v1/terminals/:tid/ws`、`/v1/hosts/bridge` 发送 `4401` 帧并切断该设备名下全部活跃 SSE 流。

---

## 2. Global Delta SSE（`GET /v1/events/stream`）

全局增量事件流由 `DBPair.SetOnCommittedChange` 与内存瞬态广播共同驱动，支撑前端多实体缓存精准增量同步、运行态委派感知与跨端导航。

### 2.1 回放环、心跳探测、显式取消与慢消费者驱逐

- **环形缓冲与队列**：内存回放环容量 **`1024` 帧**（启动时从 SQLite `change_events` 最大 `seq` 播种游标），单订阅者队列 **`256` 帧**。
- **`?client=gui` 在线计数**：图形客户端连接时传 `?client=gui` 计入 `ActiveGUISubscriberCount()`（驱动 `/healthz` 的 `desktop_online` 字段）；无头 `ello events watch` 不传该参数，不会干扰桌面端在线判定。
- **`15s` 心跳与 `POST /v1/events/cancel`**：每 **`15 秒`** 写出 `: ping\n\n` 触发跨平台半开 socket 写错回收；同时提供 `POST /v1/events/cancel`（按 `?stream_id=` 精确断流），解决 Windows 下客户端主动断开流时连接延迟回收问题。
- **锁外无死锁驱逐**：慢订阅者 `256` 队列写满时，先在 `b.mu` 锁内将其移出订阅表，释放锁后再排空一格写入无 `id:` 行的 `resync_required(reason="slow_consumer")` 并关闭连接。

### 2.2 Global Delta SSE 全部 14 种事件真值表

| # | 事件名 (`event:`) | 来源类别 | 带 `id: <seq>` | 触发时机与载荷契约 |
| :-: | :--- | :--- | :---: | :--- |
| 1 | `entity.changed` | Outbox 持久化 (8) | 是 | 默认通用实体变更（`bot`、`bot_folder`、`project`、`worktree`、`session`、`work_item`、`inbox`、`memory`、`memory_tidy`、`automation`、`connector`、`github_snapshot`、`settings` 等），含 `op`（`created\|updated\|deleted\|state_changed`）、`revision`、`payload`、`scope` |
| 2 | `device.created` | Outbox 持久化 | 是 | 新设备完成配对落库 |
| 3 | `device.updated` | Outbox 持久化 | 是 | 配对设备元数据或 Scope 更新 |
| 4 | `device.revoked` | Outbox 持久化 | 是 | 配对设备被吊销（同步伴随跨通道 `4401` 踢线） |
| 5 | `swarm.task_updated` | Outbox 持久化 | 是 | `delegation_tasks` 状态或结果变更 |
| 6 | `swarm.dispatch_updated` | Outbox 持久化 | 是 | `delegation_dispatches` 派发进度或状态变更 |
| 7 | `bot.message_created` | Outbox 持久化 | 是 | `bot_messages` 新跨 Bot 邮件入箱 |
| 8 | `bot.message_consumed` | Outbox 持久化 | 是 | `bot_messages` 邮件被目标会话消费处理 |
| 9 | `run.activity` | 纯内存瞬态 (5) | 是 | 由 `RunActivityTracker`（追踪上限 `1024`）驱动，携带 `{bot_id, session_id, parent_session_id?, run_id, status, current_activity(<=140字)}`；**同状态按每 Run `1.5s` 节流（节流表上限 `4096`），状态切换与四类终态立即穿透节流并清理内存条目**，免写库支撑父会话委派胶囊与总览卡片实时跳动 |
| 10 | `host_bridge.changed` | 纯内存瞬态 | 是 | 桌面端或远端 `ello-node` 注册上线、心跳续期或断线注销 |
| 11 | `browser.tab_updated` | 纯内存瞬态 | 是 | 网页预览板标签页 URL、标题或 `control_epoch` 控制权变更 |
| 12 | `workbench.command` | 纯内存瞬态 | 是 | 分屏工作台铺场指令（打开终端/文件/Diff/网页预览标签），前端落位后调 `POST /v1/workbench/ack` 回执 |
| 13 | `ui.navigate` | 纯内存瞬态 | 是 | 由 `POST /v1/workbench/focus` 触发的后台导航指令（`ActiveGUISubscriberCount()==0` 时 `0ms` 返回 `no_gui_connected`；`agent_run` 与非本机请求强锁 `focus=false` 防抢窗口焦点） |
| 14 | `resync_required` | 游标复位指令 (1) | **否（禁带 `id:`）** | 重连 `Last-Event-ID` 失效或慢消费满队时下发，携带 `reason`、`requested_seq`、`oldest_available_seq`、`latest_seq`；客户端收到后走 `GET /v1/events/changes?after=<seq>` 追平或调 `/v1/bootstrap` 全量重刷 |

---

## 3. Per-Session SSE（`GET /v1/sessions/{sid}/stream`）

单会话高频打字机流与全局事件总线物理隔离（`server/biz/service/session/sse/`），查询参数经 `assembly_test.go` 契约硬锁仅允许 **`last_event_id`** 与 **`ticket`**：

- **容量与握手参数**：单会话回放环 **`512` 帧**，全局最多驻留 **`1024` 个活跃会话环**（空闲无订阅者通道按 LRU 回收），单订阅者缓冲 **`256` 帧**；挂载订阅后 **0ms 立即刷出 `: connected\n\n`**，运行期每 **`15s`** 发送 `: ping\n\n`，JSON 编码开启 `SetEscapeHTML(false)` 保持代码符号原貌。
- **4 种 `ResyncReason` 枚举**：
  1. `cursor_evicted`：客户端携带的 `last_event_id` 已被挤出 `512` 帧回放环；
  2. `cursor_ahead`：客户端游标大于当前服务端会话最新 `seq`（常见于守护进程重启后新环重排）；
  3. `invalid_cursor`：`last_event_id` 非合法非负整数；
  4. `slow_consumer`：客户端消费过慢填满 `256` 帧队列被主动驱逐。

### Per-Session SSE 全部 20 种 `EventType` 常量真值表

| # | `EventType` 常量值 | 类别 | `payload` 关键字段与协议不变量 |
| :-: | :--- | :--- | :--- |
| 1 | `run.state` | 运行生命周期 | `{status: "queued\|running\|waiting_for_user\|waiting_for_peer\|completed\|failed\|cancelled\|interrupted"}` |
| 2 | `text.delta` | 模型流式增量 | 模型可见正文分片（前端经 `stream-buffer.ts` `requestAnimationFrame` 合帧渲染） |
| 3 | `thinking.delta` | 模型流式增量 | 推理思考分片 |
| 4 | `tool.started` | 工具调用 | `{call_id, tool_name, title?, summary?}`（参数摘要已脱敏） |
| 5 | `tool.delta` | 工具调用 | 前台 Shell 或远端执行运行期增量输出片段 |
| 6 | `tool.finished` | 工具调用 | `{call_id, outcome: "success\|retry\|failed", duration_ms?, summary?}` |
| 7 | `approval.requested` | 内联审批 | **严格在 `inbox_items` 成功落库之后发射**，载荷 `{request_id, inbox_item_id, tool_name, arguments, summary, args_hash, revision, risk_level}` |
| 8 | `approval.resolved` | 内联审批 | `{request_id, inbox_item_id?, approved, reason}`，驱动对话流内联审批卡即时闭合 |
| 9 | `context.updated` | 上下文透视 | `{tokens, prev_tokens?, window, context_tokens, context_window, breakdown?, kind?, tokens_before?, tokens_after?, pruned?}` |
| 10 | `subagent.started` | 内部子代理 | `{subagent_id, role}`，深度 `<= 1` 研究子代理启动 |
| 11 | `subagent.progress` | 内部子代理 | 子代理当前轮次与工具动作进度 |
| 12 | `subagent.completed` | 内部子代理 | 子代理最终结论摘要、轮次与 Token 统计 |
| 13 | `queue.updated` | 队列与转向 | `{queue_item_id, status, delivery_mode, position}` |
| 14 | `browser.agent_cursor` | 网页预览板 | 必填精确 `browser_tab_id`（拒绝 `browser_page_id`），携带页面目标坐标驱动同屏光标 |
| 15 | `browser.handoff_required` | 网页预览板 | 必填 `browser_tab_id` 与 6 枚举 `reason`（`passkey\|captcha\|login\|payment\|permission\|other`），请求人工接力 |
| 16 | `workbench.command` | 工作台铺场 | 与 Global SSE 同构的分屏铺场命令，驱动当前会话 `SessionWorkbench` 打开对应窗格 |
| 17 | `suggestion.generated` | 追问建议 | 单轮结束后生成的快捷后续提问建议 |
| 18 | `system.notice` | 时间线系统通知 | 含建 Bot 提案、工作项活动锚点、引擎切换与旁问合并通知 |
| 19 | `error` | 运行错误 | 14 字段扁平 RFC 9457 `ProblemDetail`（含 `code`、`origin`、`retryable`、`hint`、`trace_id`） |
| 20 | `resync_required` | 断线重同步 | 无 `id:` 行，携带上述 4 种 `ResyncReason`，通知前端回拉 `GET /v1/sessions/{sid}/records` 对齐权威日志 |

> **CLI 纯标准库 `StreamSSE` 消费保障（`cli/internal/transport/sse.go`）**：不用 `64 KiB` 上限的 `bufio.Scanner`，采用 `bufio.Reader.ReadSlice('\n')` 搭配 `8 MiB` 单行上限与 `45s` 读空闲看门狗；`ello session send --stream` 严格遵循 **“先建连等到 `: connected` 注释帧、再发 `POST /messages` 并缓冲早到帧”** 的握手时序，确保零漏首帧。

---

## 4. 终端 PTY WebSocket 与 `HostBridge` JSON-RPC 2.0 协议

所有 WebSocket 路由统一通过 Hertz `adaptor.HertzHandler` 桥接至 `gorilla/websocket`（`64 KiB` 读写缓冲）。

### 4.1 终端 PTY WebSocket（`GET /v1/terminals/:tid/ws`）

```mermaid
sequenceDiagram
    autonumber
    participant UI as 前端 TerminalTab (xterm / ghostty-web)
    participant GW as PTYWSGateway (/v1/terminals/:tid/ws)
    participant PTY as workspacert/terminal (pkg/pty)

    UI->>GW: WS 升级 (?ticket=stk_... channel=terminal)
    Note over GW: 无效凭据关 4401 · execution_node 关 4403 · 未知终端关 4404
    GW->>PTY: 挂载客户端并快照环形历史缓冲
    GW-->>UI: [Binary Frame × N] 按 16 KiB 分块重放历史终端字节流
    GW-->>UI: [Text JSON] {"type":"replay_done","terminal_id":"...","cols":120,"rows":36,"status":"running"}
    GW-->>UI: [Text JSON] {"type":"process","active":true,"label":"..."}

    par 全双工交互 (30s WS Ping / 10s Pong 超时 · 单入站帧 <= 256 KiB)
        UI->>GW: [Binary 字节流] 或 [Text JSON: input | resize | signal | ping | pong]
        GW->>PTY: 写入 stdin / Resize(cols, rows) / SendSignal
    and 实时输出与 250ms 前台子进程探测
        PTY-->>GW: 实时输出字节 或 前台进程名变更
        GW-->>UI: [Binary Frame] 或 [Text JSON: process]
    end

    PTY-->>GW: 进程退出 (exitCode)
    GW-->>UI: [Text JSON] {"type":"exit","code":0}
    Note over GW,UI: 发送 1000 Close + 40ms 有界读排空防 Windows 回环 TCP RST 吞掉 exit 帧
```

- **客户端 → 服务端控制帧（`TextMessage`）**：`input`（`{type:"input", data}`，安全输入 `{` 开头文本）、`resize`（`{type:"resize", cols, rows}`，正整数）、`signal`（`{type:"signal", signal}`）、`ping`、`pong`（或直接发 `BinaryMessage` 原始按键字节）。
- **服务端 → 客户端控制帧（`TextMessage`）**：`replay_done`（`{type, terminal_id, cols, rows, status}`）、`process`（`{type, active, label?}`）、`exit`（`{type, code}`）、`pong`、`error`（`{type, code, message}`，报告坏控制帧但保持终端不断连）。

### 4.2 `HostBridge` 双向 JSON-RPC 2.0 隧道（`GET /v1/hosts/bridge`）

本机 Electron 40 桌面端（提供同屏 `WebContentsView` CDP 1.3 执行通道）与远端无状态 `ello-node` 共用同一条 JSON-RPC 2.0 隧道（默认心跳 **`15s`**、失活超时 **`45s`**、单次 RPC 超时 **`30s`**、单主控最多挂载 **`16` 台**宿主，通过单调递增 `lease_epoch` 丢弃旧连接迟到帧，并用 `"s:<str>"` / `"n:<int64>"` 隔离字符串与整型请求 `id`）：

| 呼叫方向 | JSON-RPC `method` | 消息类型 | 核心参数与协议契约 |
| :--- | :--- | :---: | :--- |
| **节点 → 控制面 (6)** | `host.register` | Request | 上报 `{host_id, capabilities[], node_kind: "desktop\|headless_node", os, arch, display_name, transport}`，服务端分配单调 `lease_epoch` |
| | `host.heartbeat` | Request | 上报 `{host_id, lease_epoch, active_tab_count?, active_jobs?}` 续期在线租约 |
| | `host.unregister` | Request | 节点停机前携带 `lease_epoch` 主动优雅下线 |
| | `host.exec.chunk` | Notify | 实时回传 `{call_id, lease_epoch, seq, stream: "stdout\|stderr\|progress", data}` |
| | `host.exec.finish` | Notify | 回传 `{call_id, lease_epoch, status, exit_code?, artifacts[]?, duration_ms}`；`<= 256 KiB` 小产物 Base64 + `SHA-256` 内联，`> 256 KiB`（上限 **`50 MiB`**）先经 `POST /v1/hosts/{host_id}/artifacts`（Scope `host:artifact_upload`）上传后回传 `artifact_id` |
| | `browser.event` | Notify | 桌面端上报网页预览板页面导航、人工接力或元素批注状态变更 |
| **控制面 → 节点 (2+)** | `host.exec.start` | Request | 下发 `{call_id, idempotency_key, capability, action, args, cwd?, env_overrides?, timeout_sec(<=3600)}`（按 `idempotency_key` 防重放；桌面同屏预览另支持 `browser.action` / `browser.snapshot`） |
| | `host.exec.cancel` | Request | 按 `call_id` 取消在途任务并触发节点 `proc.TreeGuard` 整树终止；节点中途掉线时控制面返回 `503 host.unavailable` |

**8 项 `Capability` 枚举与双端安全策略**：
- 合法能力集合严格固定为 8 项：**`webview_browser`**、**`design_mode`**、**`macos_computer_use`**、**`windows_computer_use`**、**`linux_shell`**、**`docker_ops`**、**`local_git`**、**`local_fs`**。
- 控制面下发前与 `ello-node` 执行前实行**双重白名单策略校验**：`local_git` 严厉拦截 `-c`（如 `core.sshCommand` / `core.fsmonitor` 代码执行）、`--upload-pack`、`--receive-pack`、`--exec`、`--ext-diff` 等危险标志；`env_overrides` 严厉拦截 `LD_*`、`DYLD_*`、`GIT_*`、`DOCKER_*`、`PYTHON*`、`NODE_OPTIONS`、`BASH_ENV`、`ENV` 等劫持型环境变量注入。

---

## 5. 语法树级 `SecretRedactor` 流式脱敏与工程取舍

### 5.1 语法树级递归脱敏（防 JSON 破损）

如果在已序列化的整段 SSE JSON 字符串上直接跑正则替换，一旦密钥或周边文本含转义引号 `\"`，替换结果就会破坏 JSON 结构导致前端流解析器报错断流。`sse.RedactEventPayload` 与 `eventbus.SecretRedactor` 在 **Go 对象 / JSON 语法树层**递归清洗（最大深度 `32`，超深直接收敛为 `"[REDACTED]"`）：先匹配敏感键名整值掩码，再对普通字符串值同时运行动态运行时密钥字典（`api.token`、在途 `ert_*`、连接器与 OTLP 密钥）与静态特征正则（`sk-*`、`AIza*`、Bearer 头、PEM 私钥、URL 账密），最后调用规范 JSON 编码器重新输出 100% 合法紧凑 JSON。

### 5.2 关键工程取舍

1. **Global Delta SSE（1024 环）与 Per-Session SSE（512 环）双通道物理拆分，对比单条全量 WebSocket 多路复用**：
   - **备选路线**：前后端只建一条全局 WebSocket，把所有会话的打字机流和全局实体变更全部塞进同一条队列。
   - **当前取舍**：当后台 5 个子委派会话同时高速吐出代码流时，单连接很容易产生队头阻塞，拖慢主界面点击审批卡或工作项状态变更的响应，甚至因单订阅队列溢出把全局状态流一起踢断。拆成轻量的全局实体增量流（辅以 `1.5s` 节流的纯内存 `run.activity`）与按需打开的单会话打字机流后，即使用户不订阅任何子会话的详情流，主界面依然零拥塞掌握全局进展。
2. **Windows/跨平台 `15s` `: ping\n\n` + 显式 `POST /v1/events/cancel` + PTY `40ms` 读排空，对比依赖框架被动断连检测**：
   - **备选路线**：依赖 HTTP 框架的 `WithSenseClientDisconnection` 并在 PTY 退出后立刻 `conn.Close()`。
   - **当前取舍**：在 Windows 标准网络栈下，半开连接被动检测无效，且服务端发完 `exit` 帧立刻关 socket 会发出 TCP `RST` 直接抹掉回环缓冲区里尚未被前端读走的最后一帧 `exit` 消息。显式心跳写探活、主动 `/cancel` 路由与 `40ms` RFC 6455 关闭排空彻底消除了跨操作系统传输毛刺。
