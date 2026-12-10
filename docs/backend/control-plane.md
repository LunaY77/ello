# `ello` 服务端控制面（Control Plane）

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/core/runtime.py`、`core/lifespan.py`、`main.py`、`api/v1/__init__.py`、`assembly/paths.py`
> - **关键数据表 / API**：公开 HTTP/SSE（**134 条路径**）以 `docs/openapi.json` 为唯一事实源；WebSocket 路由（`WS /v1/terminals/{tid}/ws`、`WS /v1/hosts/bridge`）不进 OpenAPI，见 `api/v1/{terminals_ws,browser_ws}.py` 与 [实时流与 WS 协议](./realtime-streaming-protocols.md)；完整 36 表见 [数据库 Schema 与迁移](./database-schema-and-migrations.md)
> - **不可违反的边界**：生产停机宽限期默认 **`10s`**（`[recovery] shutdown_grace_seconds`，`LifespanCoordinator` 兜底 `15.0s`），必须严格走 5 步排水与 11 子系统反序关闭，零游离 `asyncio.Task`；写事务严禁绕过 `Database.write()` 与 `change_events`；绝不绕开 `docs/openapi.json` 私加公开 HTTP 字段
> - **专题索引**：[工作区与 PTY](./workspace-and-pty.md) · [多 Harness 协议](./harness-protocols.md) · [数据库与迁移](./database-schema-and-migrations.md) · [实时流与 WS](./realtime-streaming-protocols.md) · [浏览器与 HostBridge](./browser-and-host-bridge.md) · [Internal Agent Bridge](./internal-agent-bridge.md) · [多 Bot 与工作流](./bots-swarm-and-workflows.md) · [权限与收件箱](./permissions-and-inbox.md) · [外部渠道连接器](./connectors.md)
> - **核心验证命令**：`cd python && uv run pytest tests/unit/core/test_core_runtime.py tests/unit/core/test_lifespan_coordinator.py tests/integration/test_control_plane_assembly.py -q`

---

## 1. 进程组装：`AppRuntime` 三层职责与生命周期

**防什么事故**：如果把数据库连接池、WebSocket 管理器、子进程调度器和 HTTP 路由散落在全局变量里各自初始化，服务重启或启动一半报错时，必然出现“数据库关了但后台协程还在写库”、“子进程没杀干净变孤儿”的幽灵故障。

`ello` 用单一组合根 **`AppRuntime`**（`ello/core/runtime.py`）托管全进程对象，通过 `build_runtime()` 构造，再由 `create_app()`（`ello/main.py`）和 `bind_runtime_state()` 挂载到 FastAPI 的 `app.state`。整个控制面按三层职责清晰分层：

| 架构层次 | 对应容器 | 核心职责（人话版） | 深入专题 |
| :--- | :--- | :--- | :--- |
| **请求入口层** | FastAPI `/v1` + `LocalInternalBridgeServer` + `StreamTicketStore` | 承接前端 HTTP/SSE/WS 请求（134 条 OpenAPI 路径 + 2 条 WS）与本机 Agent 子进程内部回呼（19 条 `/internal/v1/*`），签发 30s 一次性流票据与 256-bit 单 Run 短令牌 | [实时流与 WS](./realtime-streaming-protocols.md)、[Internal Bridge](./internal-agent-bridge.md) |
| **运行编排层** | `RuntimeModules` + `RuntimeRegistries` | 管理多 Bot、群聊、WorkItem 树、Swarm/邮箱、Run 并发调度与 4 Harness 适配、权限 AST 引擎、统一收件箱、工作区 Git/文件/PTY、工作流与外部 IM 渠道 | [多 Bot 与工作流](./bots-swarm-and-workflows.md)、[多 Harness](./harness-protocols.md)、[工作区与 PTY](./workspace-and-pty.md) |
| **基础设施层** | `RuntimeResources` | 托管 SQLite WAL 引擎、JSONL v4 会话日志、RealtimeHub 三通道总线、模型连接池、无头浏览器池、脱敏器与 W3C/Langfuse 可观测管线 | [数据库与迁移](./database-schema-and-migrations.md)、[配置与可观测](../operations/config-errors-and-observability.md) |

`ELLO_HOME` 目录布局集中在 `ello/assembly/paths.py`（默认 `~/.ello`）：`config.toml`、`ello.db`、`sessions/`、`logs/`、`traces/`、`run/bin`（bundled 工具）、`run/serve.lock`（防双开实例锁）。

### 启动顺序与失败回滚（`BaseExceptionGroup`）

`AppRuntime.start()` 幂等执行 6 步：① 初始化 SQLite WAL 与 Alembic `upgrade head` → ② `scheduler.recover_on_startup()` 崩溃恢复 → ③ 从 `change_events` 对齐 `global_bus.seed_seq()` → ④ 启动本机 Internal Bridge → ⑤ 零窗口预订阅 `db-change-bridge` → ⑥ 拉起 `WorkflowEngine` 与已启用连接器（单连接器失败记告警不阻断整体启动）。

**启动失败原子回滚**：若任意步骤抛异常，状态置为 `failed` 并立即调用 `await self.stop()` 清理已分配资源；如果清理过程也抛错，把启动异常与清理异常合并为 Python 标准 **`BaseExceptionGroup`** 一并抛出，绝不吞掉根因异常。

```mermaid
stateDiagram-v2
    [*] --> created
    created --> starting : "AppRuntime.start()"
    starting --> ready : "6 步初始化与恢复全部成功"
    starting --> failed : "任一步失败 -> 自动 stop() 清理(聚合 BaseExceptionGroup)"
    failed --> starting : "允许修复后重试 start()"
    ready --> stopping : "AppRuntime.close() / stop()"
    stopping --> stopped : "LifespanCoordinator 5 步排水完成"
    stopped --> [*]
```

---

## 2. 5 步有序停机与 11 子系统反序关闭（`LifespanCoordinator`）

**防什么事故**：直接 `Ctrl+C` 或容器 `SIGTERM` 时，如果没有统一宽限期预算，某个卡死的子进程或长连接会拖住关服超过 30 秒被宿主机 `SIGKILL` 硬杀，导致 SQLite WAL 异常、JSONL 会话日志截断或子进程残留。

`AppRuntime` 从 `[recovery] shutdown_grace_seconds` 读取生产默认停机宽限期 **`10s`**（若独立实例化 `LifespanCoordinator` 未传参，则回退为 `DEFAULT_SHUTDOWN_GRACE_SEC = 15.0s`），全流程共享这单一预算按 5 步执行：

1. **`draining`（停止新入站）**：拒绝所有新写请求（返回 `503 SERVER_DRAINING`）并并发触发 **5 个入站停止钩子**：`workflow_engine`、`internal_bridge`、`inbox_waiters`、`mailbox_waiters`、`run_tokens`。
2. **`cancelling_runs`（取消活跃任务与 PTY）**：并发优雅取消 `RunTaskRegistry` 托管的全部活跃 Run、PTY 进程组与后台协程，超时立即升级 `force_kill`。
3. **`flushing_persistence`（持久化刷盘）**：刷盘 JSONL v4 Writer 并等待 `db_bg_tasks` 通知队列排空。
4. **`closing_subsystems`（按固定优先级反序关闭 11 个子系统）**：确保上游依赖先停、下游基础资源后关，避免“关了池子但上层还在发请求”。
5. **`closing_database`（最后关闭 SQLite 连接池）**：确认零游离 `asyncio.Task` 后关闭数据库。

```mermaid
flowchart LR
    S1["1. draining: 停 5 个入站钩子 (workflow / bridge / inbox / mailbox / tokens)"] --> S2["2. cancelling_runs: 优雅取消 Run/PTY/后台任务 (超时 force_kill)"]
    S2 --> S3["3. flushing_persistence: 刷盘 JSONL + 排空 db_bg_tasks"]
    S3 --> S4["4. closing_subsystems (11 子系统按序)"]
    S4 --> S5["5. closing_database: 最后关闭 SQLite WAL"]

    subgraph Subsystems["Step 4 固定关闭顺序 (order 从小到大)"]
        direction TB
        O10["10: connectors -> 20: host_bridge -> 21: realtime_hub"]
        O30["30: fs_watcher -> 31: pty_manager -> 40: headless_browser_pool"]
        O50["50: harness_registry -> 51: model_client_pool -> 52: model_resolver"]
        O60["60: langfuse_scores_client -> 61: tracing"]
        O10 --> O30 --> O50 --> O60
    end
    S4 -.-> Subsystems
```

---

## 3. 路由架构与中间件链路

### 中间件执行顺序（`ello/main.py`）

Starlette 中间件按注册逆序包裹，真实请求从外到内依次经过：
1. **`CORSMiddleware`**：按 `settings.api.cors_origins` 校验跨域，允许 `Authorization`、`Idempotency-Key`、`Last-Event-ID`、`X-Request-ID`、`traceparent`、`tracestate`，暴露 `x-request-id`、`x-trace-id`、`traceparent`、`tracestate`。
2. **`RequestIDMiddleware`**：生成或透传 `X-Request-ID` 并绑定日志关联上下文。
3. **`TraceContextMiddleware`**：解析/生成 W3C `traceparent`/`tracestate`。
4. **`AccessLogMiddleware`**：记录结构化访问日志与耗时。
5. **`BodyLimitMiddleware`**：校验请求体字节上限，超限直接拦截并返回 **`413 PAYLOAD_TOO_LARGE`**，防止恶意大包打爆内存。

### 23 个公开 `/v1` 路由域（`ello/api/v1/__init__.py`）

- **OpenAPI 覆盖边界**：`docs/openapi.json` 完整覆盖 **134 条** HTTP 与 SSE 公开路径，是唯一字段权威源；2 条双向 WebSocket 端点（`WS /v1/terminals/{tid}/ws`、`WS /v1/hosts/bridge`）不在 OpenAPI 规范内，具体帧协议见 [工作区与 PTY](./workspace-and-pty.md) 和 [实时流与 WS 协议](./realtime-streaming-protocols.md)。

| 类别 | 挂载模块（`ello/api/v1/*.py`） | 职责摘要 |
| :--- | :--- | :--- |
| **引导与全局 (5)** | `bootstrap`、`usage`、`settings`、`events`、`observability` | 健康检查、`/v1/auth/stream-ticket`、首屏快照、用量统计、应用配置、全局 SSE/增量轮询、可观测与评分 |
| **Bot 与协作 (6)** | `bots`、`bot_groups`、`memory`、`items`、`swarm`、`workflows` | Bot CRUD、多 Bot 群聊、人格/记忆整理、WorkItem 树与依赖、Swarm 任务与邮箱、定时/事件工作流 |
| **会话与审批 (4)** | `sessions`、`inbox`、`harnesses`、`skills` | 会话收发/排队/压缩/回退/分叉/移交、单会话 SSE、7 类人工审批收件箱、4 Harness 探测、5 来源技能扫描 |
| **工作区与宿主 (8)** | `projects`、`worktrees`、`fs`、`workspace_files`、`comments`、`terminals`、`browser`、`connectors` | 项目与 Worktree、目录浏览、强 ETag 文件读写与搜索、代码批注、PTY 终端 WS、浏览器与 HostBridge WS、外部 IM 连接器 |

---

## 4. 消息发送与双通道实时同步（含最小 `curl` 调试样例）

控制面通过 `RealtimeHub` 把“低频全局状态增量（Global SSE）”与“高频单会话流式输出（Session SSE）”彻底拆开，断线超出 1024 条内存窗口时回退 `GET /v1/events/changes`（完整协议与 14 种会话事件见 [实时流与 WS 协议](./realtime-streaming-protocols.md)）。

```mermaid
sequenceDiagram
    participant Client as "客户端 (Web / Desktop)"
    participant API as "FastAPI /v1 路由"
    participant DB as "SQLite WAL (UnitOfWork)"
    participant Hub as "RealtimeHub (Global + Session)"
    participant Sched as "RunScheduler / Harness"

    Client->>API: "POST /v1/auth/stream-ticket (Bearer)"
    API-->>Client: "200 {ticket: 'stk_...' (30s 一次性)}"
    Client->>Hub: "GET /v1/events/stream?ticket=stk_... (Last-Event-ID)"
    Client->>Hub: "GET /v1/sessions/{sid}/stream (单聊活跃会话)"

    alt 单聊消息
        Client->>API: "POST /v1/sessions/{sid}/messages (Idempotency-Key)"
        API->>DB: "BEGIN IMMEDIATE 写消息/入队 + track(change_events)"
        DB-->>Hub: "db-change-bridge 转发 entity.changed (seq)"
        API-->>Client: "202 Accepted (run_id / queue_id)"
        API->>Sched: "调度 Harness 执行 Run"
        Sched-->>Hub: "Session SSE: text.delta / tool.* / approval.*"
        Hub-->>Client: "实时流式渲染"
    else 群聊消息
        Client->>API: "POST /v1/bot-groups/{group_id}/messages"
        API->>DB: "写用户消息 + 解析目标 Bot + track(change_events)"
        DB-->>Hub: "Global SSE: bot_group.message.created"
        API-->>Client: "201 Created (effective_reply_policy, dispatched_bot_ids)"
        API->>Sched: "受界并发(默认上限4)触发各目标 Bot 独立回复"
        Sched->>DB: "独立落盘回复 (completed / failed)"
        DB-->>Hub: "Global SSE: bot_group.message.created / updated"
    end
```

### 最小 `curl` 联调样例（健康检查 → 换票 → 订阅全局 SSE）

```bash
export ELLO_URL="http://127.0.0.1:8765"
export ELLO_TOKEN="<your-api-token>"

# 1. 检查控制面就绪态与健康快照
curl -sS -H "Authorization: Bearer $ELLO_TOKEN" "$ELLO_URL/v1/health" | jq .

# 2. 换取 30s 一次性流票据（避免把主 Token 暴露在 SSE URL 中）
TICKET=$(curl -sS -X POST -H "Authorization: Bearer $ELLO_TOKEN" \
  "$ELLO_URL/v1/auth/stream-ticket" | jq -r '.ticket')

# 3. 订阅全局增量事件流（带 -N 禁用缓冲实时看帧）
curl -sS -N "$ELLO_URL/v1/events/stream?ticket=$TICKET&after=0"
```
