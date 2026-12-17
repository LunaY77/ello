# 实时流与 WebSocket 通信协议（SSE + WS）

> **Agent 速查卡**
> - **源码入口**：`server/biz/handler/realtime/`（`realtime.go`、`global_bus.go`、`sse_stream.go`、`pty_ws.go`、`pty_ws_stream.go`、`pty_frames.go`、`ws_shutdown.go`）、`server/biz/service/session/`（`sse_bus.go`、`sse_events.go`、`sse_subscription.go`）、`server/biz/service/auth/stream_ticket.go`、`server/pkg/eventbus/`
> - **关键数据表 / API**：`change_events`；`POST /v1/auth/stream-ticket`、`GET /v1/events/stream`、`POST /v1/events/cancel`、`GET /v1/events/changes`、`GET /v1/sessions/:sid/stream`、`WS /v1/ws`、`WS /v1/terminals/:tid/ws`、`WS /v1/hosts/bridge`
> - **不可违反的边界**：浏览器端 SSE/WS 严禁把长效 Bearer Token 暴露在 URL Query 中（必须先换 30 秒一次性 `stream-ticket`）；全平台 SSE 必须启用 **15 秒 `: ping\n\n` 心跳写错断连检测** + 显式 `/v1/events/cancel`；所有 WS 统一使用 `adaptor.HertzHandler` + `gorilla/websocket`；所有外发 SSE 帧必须经 `SecretRedactor` 脱敏
> - **核心验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./biz/handler/realtime/... ./biz/service/session/...`

---

## 1. 流鉴权机制：30 秒一次性短票据与角色范围

浏览器的原生 `EventSource` 与 `WebSocket` API 无法附加自定义 `Authorization: Bearer` 请求头。若直接把主控制面 Token 放进 URL 查询参数，代理日志、浏览器历史和抓包工具都会留存敏感凭据。

`server/biz/service/auth/stream_ticket.go` 与 `server/biz/middleware/auth.go` 提供双通道校验：
1. **浏览器推荐通道（一次性短票据）**：客户端先携带 `Authorization: Bearer <token>` 请求 `POST /v1/auth/stream-ticket`，服务端签发带作用域（如 `events` / `session` / `terminal`）的 `stk_*` 票据：
   - 有效期 **30 秒**，进程内有界容量，满时按 FIFO 淘汰最旧项；
   - 建连时原子消费并立即作废，**单次有效不可重放**。
2. **CLI / 桌面主进程 / 测试通道**：支持在请求头中直接传 `Authorization: Bearer <token>`（本机管理员 Token 或配对设备 Token），服务端以常量时间比对校验。
3. **标准 WS 关闭码（`server/pkg/constants/constants.go`）**：
   - `1001`：服务端进入 `DrainState` 正在优雅停机；
   - `4401`：鉴权失败或已配对设备被吊销（服务端主动踢出该设备所有活跃连接）；
   - `4403`：角色权限不足；
   - `4404`（`WSCloseTerminalNotFound`，定义于 `server/biz/handler/realtime/pty_ws.go`）：目标终端不存在。

---

## 2. 通道一：Global Delta SSE（`GET /v1/events/stream`）

全局增量通道由 `realtime.GlobalEventBus`（`server/biz/handler/realtime/global_bus.go`）与 `DBPair.SetOnCommittedChange` 直接串联，避免多标签页轮询数据库：

- **强有序数据源**：每当 `DBPair.WriteTx` 提交包含 `change_events` 的写事务，写发布锁内立即按 `seq` 单调递增把行推送到 `GlobalEventBus`；进程重启时自动从数据库读取最新 `seq` 播种总线游标。
- **内存窗口与 15 秒心跳**：默认内存环形重放缓冲保留最新事件，单订阅者通道有界防内存堆积；SSE 写入基于 Hertz 内置 `pkg/protocol/sse`，每隔 **15 秒**（`constants.DefaultSSEHeartbeatInterval`）发送 `: ping\n\n` 注释帧，一旦底层 TCP 写错立即感知客户端断连并回收订阅（跨 Windows / macOS / Linux 一致可靠）。
- **显式取消路由（`POST /v1/events/cancel`）**：支持客户端主动通知服务端立即终止指定 `stream_id`，避免半开连接在网关或本地代理后长时间驻留。
- **断线恢复与补偿查询（`GET /v1/events/changes?after=<seq>&limit=200`）**：
  - 当客户端携带的 `Last-Event-ID`（或 `after`）超出内存环形窗口、大于服务端最新 `seq`、格式非法，或慢消费者触发队列溢出时，流会下发 `event: resync_required`；
  - 客户端随后调用 `GET /v1/events/changes` 经 `ReaderDB` 免锁快照分页补齐缺失变更；若数据库也已清理早期记录（响应 `resync_required: true`），则回退拉取 `GET /v1/bootstrap` 全量重建缓存。

```mermaid
sequenceDiagram
    participant Client as "前端客户端"
    participant API as "Hertz (/v1/auth, /v1/events)"
    participant Hub as "realtime.Hub (GlobalEventBus)"
    participant DB as "SQLite (change_events)"

    Client->>API: "POST /v1/auth/stream-ticket (Bearer)"
    API-->>Client: "200 {ticket: 'stk_...', expires_at}"
    Client->>Hub: "GET /v1/events/stream?ticket=stk_... (Last-Event-ID: 1050)"

    alt 游标位于内存重放窗口内
        Hub-->>Client: "重放 1051..latest_seq + 实时增量 + 15s : ping 心跳"
    else cursor_evicted / cursor_ahead / invalid_cursor / slow_consumer
        Hub-->>Client: "event: resync_required {reason}"
        Client->>API: "GET /v1/events/changes?after=1050&limit=200"
        API->>DB: "ReaderDB 免锁快照分页查询"
        API-->>Client: "{items, latest_seq, has_more, resync_required}"
        alt resync_required = false
            Client->>Client: "按 seq 顺序合入前端缓存"
        else resync_required = true
            Client->>API: "GET /v1/bootstrap 全量重建前端状态"
        end
    end
```

---

## 3. 通道二：Per-Session SSE（`GET /v1/sessions/:sid/stream`）

单会话流式输出（模型打字机增量、思考过程、工具输出、审批卡片与工作台指令）频率极高，因此与全局通道物理隔离，由 `server/biz/service/session/sse_bus.go` 独立维护：

- **容量参数**：单会话环形重放缓冲 **`512`** 条（`DefaultSessionReplayCapacity`），全局最多同时追踪 **`1024`** 个活跃会话（`DefaultMaxTrackedSessions`），单订阅者队列上限 **`256`** 条（`DefaultSubscriberQueueSize`），同样启用 15 秒 `: ping\n\n` 心跳。
- **游标错配原因（`ResyncReason`）**：`cursor_evicted`、`cursor_ahead`、`invalid_cursor`。

### 全部 20 种规范单会话事件（`server/biz/service/session/sse_events.go`）

| 事件名（`event`） | 分类 | 典型用途 |
| :--- | :--- | :--- |
| `run.state` | 运行生命周期 | 推送 `run_id` 与运行状态变迁（`queued` / `running` / `waiting_for_user` / `waiting_for_peer` / `completed` / `failed` / `cancelled` / `interrupted`） |
| `text.delta` | 内容流 | 模型正文增量文本片段（实时流式渲染） |
| `thinking.delta` | 内容流 | 模型推理思考过程增量片段 |
| `tool.started` | 工具调用 | 工具开始执行，携带 `call_id`、`tool_name` 与脱敏参数摘要 |
| `tool.delta` | 工具调用 | 长时间运行工具（如 Shell 命令）的流式输出增量 |
| `tool.finished` | 工具调用 | 工具结束状态、耗时与脱敏输出摘要 |
| `approval.requested` | 审批交互 | 挂起待审批的 `inbox_item_id`、目标动作与风险说明（内联审批卡） |
| `approval.resolved` | 审批交互 | 人类完成审批决议后实时更新对话流与审批卡状态 |
| `context.updated` | 上下文预算 | 当前 Token 占用、上下文分布与压缩状态刷新 |
| `subagent.started` | 子代理协作 | 子代理启动通知与元数据 |
| `subagent.progress` | 子代理协作 | 子代理阶段性执行进度 |
| `subagent.completed` | 子代理协作 | 子代理结束结果与摘要 |
| `queue.updated` | 队列与转向 | `run_queue_items` 排队、插队转向（`steer`）或取消变更 |
| `browser.agent_cursor` | 受管浏览器 | 携带 `browser_tab_id` 与坐标，驱动浏览器面板虚拟光标 |
| `browser.handoff_required` | 受管浏览器 | 携带 `browser_tab_id`、`reason`、`origin` 与 `inbox_item_id`，请求人工接管 |
| `workbench.command` | 工作台联动 | 由 `SessionEventBusBridge` 发出，通知前端切换文件、终端或浏览器面板 |
| `suggestion.generated` | 交互辅助 | 本轮对话结束后生成的后续建议操作 |
| `system.notice` | 系统提示 | 系统级运行提示（如引擎切换、上下文压缩摘要提示） |
| `error` | 异常上报 | 脱敏后的结构化错误码与用户可读文案 |
| `resync_required` | 断线重同步 | 提示客户端重新拉取会话消息与运行状态 |

---

## 4. 通道三：双向 WebSocket（`adaptor.HertzHandler` + `gorilla/websocket`）

所有双向长连接统一经 Hertz 内置 `pkg/common/adaptor.HertzHandler` 桥接到 `github.com/gorilla/websocket`（`64KB` 读写缓冲），绝不使用已废弃的 `hertz-contrib/websocket`：

1. **设备与事件通道（`GET /v1/ws`）**：支持绑定 `device_id`；当管理员通过 `ello-server devices revoke` 或 `/v1/devices/:id/revoke` 吊销设备时，`Hub.KickDevice(deviceID)` 立即以 `4401` 关闭该设备名下所有活跃 WebSocket 连接。
2. **PTY 终端通道（`GET /v1/terminals/:tid/ws`）**：由 `pty_ws.go` / `pty_frames.go` 处理，建连后重放环形历史缓冲（binary 帧），实时双向透传终端字节流与 JSON 控制帧（`resize` / `signal` / `input` / `exit` / `error`），详见 [工作区、Git 与 PTY 终端](./workspace-and-pty.md)。
3. **宿主桥接通道（`GET /v1/hosts/bridge`）**：承载 Electron 桌面端与远端无状态执行节点 `ello-node` 的双向 JSON-RPC 2.0 隧道，详见 [受管浏览器、宿主桥接与无状态节点](./browser-and-host-bridge.md)。

---

## 5. `SecretRedactor` 实时脱敏管线

`server/pkg/eventbus/redactor.go` 与 `redaction_patterns.go` 为所有外发 SSE 帧、日志与 OpenTelemetry Span 提供统一脱敏防线：
- **动态密钥登记表**：自动匹配已注册的运行时凭据（如 `ELLO_API_TOKEN`、单 Run `ELLO_RUN_TOKEN`、连接器密钥、模型 API Key、Langfuse 凭据）；
- **静态高危特征规则**：识别常见 Bearer Token、API Key 前缀（如 `sk-*`、`AIza*`）及 PEM 私钥块并替换为脱敏占位符，确保异常栈与工具输出不会将明文密钥泄露给前端或追踪后台。
