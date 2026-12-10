# 实时流与 WebSocket 通信协议（SSE + WS）

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/services/realtime/`（`hub.py`、`global_bus.py`、`global_models.py`、`session_bus.py`、`session_models.py`、`ws.py`、`ws_protocol.py`、`ws_jsonrpc.py`、`redaction.py`）与 `api/auth.py`、`api/v1/{events,sessions,terminals_ws,browser_ws}.py`
> - **关键数据表 / API**：`change_events`；`POST /v1/auth/stream-ticket`、`GET /v1/events/stream`、`GET /v1/events/changes`、`GET /v1/sessions/{sid}/stream`、`WS /v1/terminals/{tid}/ws`、`WS /v1/hosts/bridge`
> - **不可违反的边界**：浏览器端 SSE/WS 严禁把长效 Bearer Token 暴露在 URL Query 中（必须先换 30s 一次性 `stream-ticket`）；所有 SSE 帧默认经 `SecretRedactor` 脱敏；浏览器相关事件强制使用 `browser_tab_id`（严禁 `browser_page_id`）；收到 `resync_required` 必须回退全量/增量补齐，不可硬跳游标
> - **核心验证命令**：`cd python && uv run pytest tests/unit/services/realtime/ -q`

---

## 1. 流鉴权机制：30s 一次性短票据与常时校验

**防什么事故**：浏览器的原生 `EventSource` 与 `WebSocket` API 不支持自定义 `Authorization: Bearer ...` 请求头。如果把主控 Bearer Token 直接塞进 `?token=...` URL 参数，代理日志、浏览器历史和监控抓包都会长期泄露主控密钥。

控制面提供双通道鉴权（`core/runtime.py` `StreamTicketStore` + `make_ws_token_verifier()`）：
1. **推荐通道（一次性短票据）**：客户端先用 `Authorization: Bearer <api_token>` 调用 `POST /v1/auth/stream-ticket`，服务端签发 `stk_<urlsafe_32B>`：
   - 有效期 **`30.0s`**（`DEFAULT_STREAM_TICKET_TTL_SEC`），进程内有界容量 **`1024`** 张（`DEFAULT_MAX_STREAM_TICKETS`，满时 FIFO 淘汰最旧）；
   - 建连时调用 `consume(ticket)` 原子校验并立即销毁，**单次消费不可重放**。
2. **兼容通道（常时 Bearer Token）**：CLI、桌面宿主或测试工具可直接传 `Authorization: Bearer <token>`，经 `hmac.compare_digest` 常量时间比对校验。
3. **WS 拒绝码**：握手校验失败直接以自定义关闭码 **`4401`（`WS_CLOSE_UNAUTHORIZED`）** 断开；停机排水期间以 `1001`（`WS_CLOSE_GOING_AWAY`）拒绝；超过连接上限以 `4429`（`WS_CLOSE_TOO_MANY_CONNECTIONS`）拒绝。

---

## 2. 通道一：Global Delta SSE（`GET /v1/events/stream`）

**防什么事故**：客户端网络抖动断线 2 分钟后重连，如果只靠内存推送，断线期间漏掉的群消息、审批状态变更和工作项更新会永远不同步；如果全靠前端轮询全量列表，多标签页一开就会把 SQLite 读爆。

- **权威数据源与 `seed_seq()` 对齐**：22 类数据库追踪实体（`_DB_TRACKED_GLOBAL_ENTITIES`）经 `UnitOfWork.track()` 写入 `change_events`，加上内存态实体（`fs`/`git`/`harness`/`host_bridge`/`memory`/`models`）共 **28 个** `KNOWN_GLOBAL_ENTITIES`。进程启动时从 SQLite 读最新 `seq` 灌入 `global_bus.seed_seq()`，保证重启前后单调序号连续。
- **内存重放与心跳**：默认内存环形重放窗口 **`1024`** 条（`global_replay_size`），单订阅者队列上限 **`256`** 条（`subscriber_queue_size`），心跳间隔 **`15.0s`**（`sse_heartbeat_interval`）。
- **4 种 `resync_required` 触发原因（`ResyncReason`）**：
  1. `cursor_evicted`：客户端带的 `Last-Event-ID` 已被裁出 1024 条内存重放窗口；
  2. `cursor_ahead`：客户端游标大于服务端当前最新 `seq`（例如服务端重建了新库）；
  3. `invalid_cursor`：`Last-Event-ID` 不是合法非负整数；
  4. `slow_consumer`：慢消费者导致 256 条订阅队列溢出丢帧。
- **兜底增量接口（`GET /v1/events/changes?after=<seq>&limit=200`）**：当 SSE 告知 `resync_required` 或非流式客户端离线恢复时，直接从 SQLite `change_events` 免锁快照分页补齐（`limit` `1..500`，默认 `200`）；若连数据库里最早留存的 `earliest_seq > after + 1`，响应中的 `resync_required=true` 提示前端重新拉取 `/v1/bootstrap` 全量快照。

```mermaid
sequenceDiagram
    participant Client as "前端客户端"
    participant API as "FastAPI (/v1/auth, /v1/events)"
    participant Hub as "RealtimeHub (GlobalEventBus)"
    participant DB as "SQLite (change_events)"

    Client->>API: "POST /v1/auth/stream-ticket (Bearer)"
    API-->>Client: "200 {ticket: 'stk_...', expires_at}"
    Client->>Hub: "GET /v1/events/stream?ticket=stk_... (Last-Event-ID: 1050)"

    alt 游标在 1024 条重放窗口内
        Hub-->>Client: "重放 1051..latest_seq 增量帧 + 持续推送 + 15s 心跳"
    else 游标超窗 / 慢消费 / 非法游标
        Hub-->>Client: "event: resync_required {reason: 'cursor_evicted'|'slow_consumer'|...}"
        Client->>API: "GET /v1/events/changes?after=1050&limit=200"
        API->>DB: "免锁快照读 change_events"
        API-->>Client: "{items, latest_seq, has_more, resync_required}"
        alt DB 仍保留该区间 (resync_required=false)
            Client->>Client: "按序应用增量并更新游标"
        else DB 已清理历史 (resync_required=true)
            Client->>API: "GET /v1/bootstrap 全量重建前端缓存"
        end
    end
```

---

## 3. 通道二：Per-Session SSE（`GET /v1/sessions/{sid}/stream`）

**防什么事故**：不同引擎（Native/Claude/Codex/Agy）原生输出格式五花八门，如果直接透传给前端，每个前端组件都要写 4 套解析器；而且单会话高频 Token 流如果混在全局 SSE 里，会把所有其他页面的状态同步全部堵死。

`SessionEventBus` 按 `session_id` 隔离高频流：每个会话独立保留 **`512`** 条环形重放缓冲（`session_replay_size`），全局最多同时追踪 **`1024`** 个会话（`max_tracked_sessions`），单订阅者队列上限 **`256`**（背压触发 `SessionResyncReason`: `cursor_evicted | cursor_ahead | invalid_cursor`）。

每条帧采用统一不可变信封 `SessionStreamEvent`：`{seq, event, session_id, harness, run_id, payload, at}`。

### 全部 14 种 `SessionEventType` 规范（`session_models.py`）

| 事件名（`event`） | 归类 | 典型 `payload` 语义与前端用途 |
| :--- | :--- | :--- |
| `run.state` | 运行态 | `run_id`、`status`（`queued`/`running`/`waiting_for_user`/`waiting_for_peer`/`completed`/`failed`/`cancelled`/`interrupted`） |
| `text.delta` | 内容流 | 模型正文增量文本片段（实时打字机渲染） |
| `thinking.delta` | 内容流 | 推理思考过程增量片段（折叠思考块） |
| `tool.started` | 工具调用 | `call_id`、`tool_name`、脱敏后的参数摘要 |
| `tool.delta` | 工具调用 | 长时间运行工具的流式输出增量（如命令输出） |
| `tool.finished` | 工具调用 | `call_id`、`outcome`、耗时与脱敏结果摘要 |
| `approval.requested` | 审批交互 | `inbox_item_id`、待审批工具与风险等级（在对话流内联渲染审批卡） |
| `approval.resolved` | 审批交互 | `inbox_item_id`、人类决议结果（实时收起/更新审批卡状态） |
| `context.updated` | 上下文 | Token 占用、7 行 `ContextBreakdown` 与压缩状态 |
| `queue.updated` | 队列操控 | `run_queue_items` 排队/转向/插队/取消变化 |
| `browser.agent_cursor` | 浏览器 | 强校验 `browser_tab_id`、`x`、`y`、`action`、`label`（驱动右侧虚拟光标） |
| `browser.handoff_required` | 浏览器 | 强校验 `browser_tab_id`、`reason`（`passkey`/`captcha`/`login`/`payment`/`permission`/`other`）、`origin`、`inbox_item_id` |
| `suggestion.generated` | 交互辅助 | 本轮结束后的后续操作建议列表 |
| `error` | 异常 | 脱敏后的结构化错误码与提示信息 |

---

## 4. 通道三：`WebSocketManager` 与 JSON-RPC 2.0 帧规范

`WebSocketManager`（`ws.py`、`ws_protocol.py`、`ws_jsonrpc.py`）统一托管所有双向长连接（`WS /v1/terminals/{tid}/ws` 与 `WS /v1/hosts/bridge`）：

- **核心限流与保活参数（`WebSocketConfig`）**：
  - `max_connections = 256`（全进程最大活跃 WS 连接数）
  - `ping_interval = 20.0s`、`pong_timeout = 10.0s`（后台保活心跳，超时主动断链防半开僵尸连接）
  - `idle_timeout = 60.0s`（空闲超时，以 `4408 WS_CLOSE_IDLE_TIMEOUT` 关闭）
  - `drain_timeout = 5.0s`（停机排水等待时长）
  - `max_pending_rpc = 256`（单连接最大在途 JSON-RPC 请求数，防内存无限堆积）
- **JSON-RPC 2.0 关联协议**：面向 `HostBridge` 等双向控制信道，标准请求帧 `{"jsonrpc": "2.0", "id": "<id>", "method": "...", "params": {...}}`，响应帧返回 `result` 或标准错误码（`-32700` Parse Error、`-32600` Invalid Request、`-32601` Method Not Found、`-32602` Invalid Params、`-32603` Internal Error），服务端侧由 `JsonRpcCallError` 统一转为 HTTP `502`。

---

## 5. `SecretRedactor` 实时脱敏管线

`RealtimeHub` 内置 `SecretRedactor`（`services/realtime/redaction.py`、`redaction_patterns.py`），在 `redact_sse=True`（默认开启）时，通道一与通道二所有外发 SSE 帧在编码阶段都会自动清洗：
- 匹配 `SecretRegistry` 中已登记的运行时动态密钥（如 `ELLO_API_TOKEN`、已解析的连接器密钥、Langfuse 凭据）；
- 匹配内置高危凭据正则（API Key、Bearer Token、私钥块等），确保任何工具输出或异常栈都不会把明文密钥推送给前端或日志。
