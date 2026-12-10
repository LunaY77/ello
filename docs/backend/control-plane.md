# `ello` 服务端控制面（Control Plane）

- **源码入口**：`python/packages/ello/src/ello/core/runtime.py`、`core/lifespan.py`、`core/database.py`、`main.py`、`api/v1/__init__.py`、`api/internal/app.py`、`services/realtime/hub.py`
- **权威契约**：公开 HTTP/SSE/WS 接口定义以 `docs/openapi.json` 为唯一事实源；数据表与枚举以 `ello/models/` 和 `ello/migrations/` 为准
- **不可违反的边界**：写事务必须走 `Database` 的 `BEGIN IMMEDIATE` 并经 `change_events` 原子发布；停机必须走 `LifespanCoordinator` 5 步单宽限期排水，绝不留游离 `asyncio.Task`；对外接口绝不绕开 `docs/openapi.json` 手工加字段
- **相关文档**：[多 Bot 协作、Swarm 与工作流](./bots-swarm-and-workflows.md)、[权限引擎与统一收件箱](./permissions-and-inbox.md)、[外部渠道连接器](./connectors.md)、[配置、错误码与可观测性](../operations/config-errors-and-observability.md)
- **验证命令**：`cd python && uv run pytest tests/integration/test_control_plane_assembly.py -q`

---

## 1. 进程组装：`AppRuntime` 与有序启停

`ello` 控制面由单一组合根 **`AppRuntime`**（`ello/core/runtime.py`）托管全进程对象，通过 `build_runtime()` 构造，再由 `create_app()`（`ello/main.py`）和 `bind_runtime_state()` 挂载到 FastAPI 的 `app.state`。

`AppRuntime` 把所有进程级状态清晰拆成三组不可变容器：

- **`RuntimeResources`（长生命周期基础设施）**：`Database`（SQLite WAL）、`SecretRedactor`、`CredentialFilter`、`StreamTicketStore`（30 秒一次性 SSE/WS 短票据，最多 1024 张）、`RealtimeHub`、`Tracing` / `TracingExportHealth` / `LangfuseScoresClient` / `RunScoreAuditStore`、`ModelResolver` / `ModelClientPool`、`DagJsonlSessionStore` / `SessionJournal`、`IdempotencyKeyRepository`、`RunRepository`、`HeadlessBrowserPool`、`LocalInternalBridgeServer`（本机 Internal Agent Bridge）。
- **`RuntimeRegistries`（注册表与端口适配器）**：`RunTokenRegistry`、`HarnessRegistry`、`SkillProbeService`、`AdapterRegistry`、`PermissionEngine`、`HarnessRegistryRunner`、`GitServiceCheckpointAdapter`、`HostBridge`、`ExecutionHostRouter`、`AgentBrowserDriver`、`InternalBridgeDependencies`。
- **`RuntimeModules`（领域业务服务）**：`MemoryCoordinator`、`BotRegistry`、`BotGroupService`、`InboxService`、`RunScheduler`、`SessionManager`、`SwarmService`、`MailboxService`、`ConnectorManager`、`ConnectorOutbox`、`ChannelRouter`、`WorkflowEngine`、`WorkItemService`、`BrowserService`、`UsageService`、`AppSettingsService` 以及工作区套件（`GitService`、`PrService`、`FileService`、`SearchService`、`CodeCommentService`、`DirectoryBrowser`、`FsWatcher`、`PtyManager`、`PortScanner`）。

`ELLO_HOME` 目录布局集中在 `ello/assembly/paths.py`（默认 `~/.ello`）：`config.toml`、`ello.db`、`sessions/`、`logs/`、`traces/`、`run/bin`（bundled 工具）、`run/serve.lock`（实例锁）。

### 启动顺序（`AppRuntime.start()`）

状态机：`created -> starting -> ready`（失败回滚清理并置 `failed`）。启动过程幂等，严格按顺序执行：

1. **初始化数据库与迁移**：`database.init()` 打开 SQLite WAL 并运行 Alembic `upgrade head`。
2. **崩溃恢复**：`scheduler.recover_on_startup()` 扫描重启前未终态的 Run，标记 `interrupted` 或按策略恢复。
3. **对齐全局事件序号**：读取 `change_events` 最大 `seq` 灌入 `RealtimeHub.global_bus.seed_seq()`，保证重连游标单调递增不倒退。
4. **启动本机 Internal Bridge**：监听本机 `127.0.0.1` 随机端口或 UDS，供运行中 Agent CLI（`ello`）通过短时 `ELLO_RUN_TOKEN` 回呼控制面（不暴露 OpenAPI）。
5. **预订阅数据库变更桥**：先同步注册 `database.event_bus.open_subscription()`，再由 `RunTaskRegistry.spawn_background("db-change-bridge", ...)` 持续把已提交的 `change_events` 转发到 `RealtimeHub`。
6. **拉起后台服务**：启动 `WorkflowEngine` 轮询调度与已启用的 `ConnectorManager` 适配器（单个连接器启动失败记日志不阻断控制面整体启动）。

### 5 步单宽限期有序停机（`LifespanCoordinator`）

`AppRuntime.close()` / `stop()` 把清理交给 `LifespanCoordinator`（`ello/core/lifespan.py`），全流程共享单一 `shutdown_grace_sec`（默认 `15.0s`）超时预算：

1. **`draining`**：进入排水状态，后续写请求/新任务注册直接拒绝并返回 `503 SERVER_DRAINING`。
2. **`cancelling_runs`**：并发优雅取消全部活跃 Run、PTY 进程组和后台任务；超过宽限期升级为 `force_kill`。
3. **`flushing_persistence`**：刷盘 JSONL 会话日志 Writer 并等待数据库后台通知队列清空。
4. **`closing_subsystems`**：按固定顺序关闭外部子系统：`ConnectorManager (10)` → `HostBridge (20)` → `FsWatcher (30)` → `HeadlessBrowserPool (40)` → `ModelClientPool (50)` → `Tracing (60)`。
5. **`closing_database`**：最后关闭 SQLite 连接池，确保没有任何残留协程访问已关闭数据库，且进程内零游离 `asyncio.Task`。

---

## 2. 数据持久层：SQLite WAL、36 张表与 Alembic 迁移

`Database`（`ello/core/database.py`）封装异步 SQLite WAL 引擎：

- **写路径**：通过 `asyncio.Lock` 串行进入真正的 `BEGIN IMMEDIATE` 写事务，默认 `busy_timeout = 5000ms`；超过 `100ms` 的写事务触发慢事务告警（严格测试模式下抛出 `SlowTransactionError`）。
- **读路径**：免锁快照读，不阻塞并发查询与 SSE 推送。
- **变更原子登记（`UnitOfWork`）**：任何写事务里调用 `uow.track(entity, action, entity_id, ...)`，提交前统一写入 `change_events` 表并获取自增 `seq`；事务提交成功后才向进程内 `EventBus` 广播，避免脏读或未提交事件泄漏。
- **全局主键约定**：全仓采用带稳定前缀的时间排序 ULID 字符串（如 `bot_`、`sess_`、`run_`、`witem_`、`bgrp_`、`inb_`、`conn_`、`obx_` 等），时间戳统一为毫秒级 UTC ISO 8601（`...Z`）。

### 36 张数据表分布（`ello/models/enums.py`）

Alembic 迁移位于 `python/packages/ello/src/ello/migrations/versions/`（`0001` 至 `0004`），预留 `kb_*`、`canvas_*` 前缀供后续扩展。当前正式表共 **36 张**：

| 分域 | 表清单 | 数量 |
| :--- | :--- | :---: |
| **Bot 与记忆** | `bots`、`bot_projects`、`memory_tidy_runs` | 3 |
| **多 Bot 群聊** | `bot_groups`、`bot_group_members`、`bot_group_messages` | 3 |
| **工作区与代码评审** | `projects`、`worktrees`、`code_comments` | 3 |
| **会话与运行调度** | `sessions`、`session_nodes`、`session_rewinds`、`session_harness_threads`、`runs`、`run_queue_items` | 6 |
| **统一收件箱** | `inbox_items` | 1 |
| **工作项与依赖** | `work_items`、`work_item_comments`、`work_item_links`、`item_dependencies` | 4 |
| **Swarm 与邮箱** | `swarm_tasks`、`swarm_dispatches`、`bot_messages` | 3 |
| **工作流自动化** | `workflows`、`workflow_runs` | 2 |
| **外部渠道与出站** | `connectors`、`connector_whitelist`、`connector_bot_acl`、`connector_routes`、`outbox_items` | 5 |
| **浏览器控制** | `browser_profiles`、`browser_tabs`、`page_annotations` | 3 |
| **系统基础设施** | `change_events`、`idempotency_keys`、`app_settings` | 3 |

---

## 3. 路由架构与中间件链路

### 中间件执行顺序（`ello/main.py`）

请求由外到内依次经过：`CORSMiddleware` → `RequestIDMiddleware`（`X-Request-ID`）→ `TraceContextMiddleware`（W3C `traceparent`/`tracestate`）→ `AccessLogMiddleware` → `BodyLimitMiddleware`（超限返回 `413 PAYLOAD_TOO_LARGE`）。响应头自动回传 `x-request-id`、`x-trace-id`、`traceparent`、`tracestate`。

### 23 个公开 `/v1` 路由域（`ello/api/v1/__init__.py`）

所有公开 HTTP/SSE/WS 接口的精确路径、请求体、响应体和状态码均以 **`docs/openapi.json`** 为唯一权威契约，本文不重复手抄字段：

| 类别 | 挂载模块（`ello/api/v1/*.py`） | 职责摘要 |
| :--- | :--- | :--- |
| **引导与全局** | `bootstrap`、`usage`、`settings`、`events`、`observability` | 健康检查、`/v1/auth/stream-ticket`、首屏引导快照、用量统计、应用配置、全局 SSE/增量轮询、可观测与评分 |
| **Bot 与协作** | `bots`、`bot_groups`、`memory`、`items`、`swarm`、`workflows` | Bot CRUD、多 Bot 群聊、人格/记忆整理、WorkItem 树与依赖、Swarm 任务与邮箱、定时/事件工作流 |
| **会话与审批** | `sessions`、`inbox`、`harnesses`、`skills` | 会话收发/排队/压缩/回退/分叉/移交、单会话 SSE、7 类人工审批收件箱、4 Harness 探测、5 来源技能扫描 |
| **工作区与宿主** | `projects`、`worktrees`、`fs`、`workspace_files`、`comments`、`terminals`、`browser`、`connectors` | 项目与 Worktree、目录浏览、文件读写与搜索、行级代码批注、PTY 终端 WS、浏览器控制与 HostBridge WS、外部 IM 连接器 |

除公开 `/v1` 外，本机还运行独立的 **Internal Agent Bridge**（`ello/api/internal/app.py`，前缀 `/internal/v1`），仅接受持有有效 `ELLO_RUN_TOKEN` 的子进程回呼，挂载 `bridge_routes`、`browser_routes`、`swarm_routes`、`mail_routes`、`items_routes`。

---

## 4. 实时通信与双通道同步（`RealtimeHub`）

`RealtimeHub`（`ello/services/realtime/hub.py`）统一管理三类实时通道，所有 SSE 输出默认经过 `SecretRedactor` 脱敏：

1. **通道一：全局增量 SSE（`GET /v1/events/stream`）**
   - 推送 22 类数据库追踪实体的变更事件（`entity.changed`、`bot_group.*`、`bot_group.message.*`、`swarm.*`、`inbox.*` 等），每条帧带单调自增 `id: <seq>`。
   - 断线重连携带 `Last-Event-ID`（或 `?after=<seq>`）优先从内存环形缓冲（默认 1024 条）重放；若游标已被裁出窗口，客户端回退调用 **`GET /v1/events/changes?after=<seq>`** 从 SQLite `change_events` 补齐，若 `resync_required=true` 则重新拉取快照。
   - 默认每 `15s` 发送 SSE 心跳保持连接。
2. **通道二：单会话多 Harness SSE（`GET /v1/sessions/{sid}/stream`）**
   - 推送单个会话的高频流式输出（文本增量、思考过程、工具调用状态、审批请求卡片、运行状态迁移），按会话独立维护环形重放缓冲（默认 512 条，最多追踪 1024 个活跃会话）。
3. **通道三：双向 WebSocket（`WebSocketManager`）**
   - 支撑高交互长连接：PTY 终端流（`WS /v1/terminals/{tid}/ws`）与桌面宿主桥接（`WS /v1/hosts/bridge`）。
   - **流鉴权约定**：浏览器端 `EventSource` 与 `WebSocket` 不便自定义 `Authorization` 头，先调 `POST /v1/auth/stream-ticket` 换取 30 秒一次性短票据（`stk_...`），建连时消费即失效，也兼容常时 Bearer Token。

### 单聊/群聊消息发送与双通道实时同步时序

```mermaid
sequenceDiagram
    participant Client as "客户端 (Web / Desktop)"
    participant API as "FastAPI /v1 路由"
    participant DB as "SQLite WAL (UnitOfWork)"
    participant Hub as "RealtimeHub (Global + Session)"
    participant Sched as "RunScheduler / Harness"

    Note over Client,Hub: 建连前通过 POST /v1/auth/stream-ticket 获取一次性短票据
    Client->>Hub: "订阅 GET /v1/events/stream (Last-Event-ID)"
    Client->>Hub: "订阅 GET /v1/sessions/{sid}/stream (单聊活跃会话)"

    alt 单聊消息
        Client->>API: "POST /v1/sessions/{sid}/messages (Idempotency-Key)"
        API->>DB: "BEGIN IMMEDIATE 写消息/入队 + track(change_events)"
        DB-->>Hub: "db-change-bridge 转发 entity.changed (seq)"
        API-->>Client: "202 Accepted (run_id / queue_id)"
        Hub-->>Client: "Global SSE: 会话/运行摘要变更"
        API->>Sched: "调度 Harness 执行 Run"
        Sched-->>Hub: "Session SSE: 文本增量 / 工具调用 / 审批事件"
        Hub-->>Client: "实时流式渲染"
    else 群聊消息
        Client->>API: "POST /v1/bot-groups/{group_id}/messages"
        API->>DB: "写用户消息 + 解析目标 Bot + track(change_events)"
        DB-->>Hub: "Global SSE: bot_group.message.created"
        API-->>Client: "201 Created (dispatched_bot_ids)"
        API->>Sched: "受界并发(默认上限4)触发各目标 Bot 回复"
        Sched->>DB: "各 Bot 独立落盘回复 (completed / failed)"
        DB-->>Hub: "Global SSE: bot_group.message.created / updated"
        Hub-->>Client: "多端群聊实时同步"
    end

    Note over Client,API: 弱网/断线超出内存重放窗口时
    Client->>API: "GET /v1/events/changes?after=<last_seq>"
    API->>DB: "免锁快照读 change_events"
    API-->>Client: "返回增量列表 + resync_required 标记"
```
