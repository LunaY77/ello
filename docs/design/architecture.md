# 宏观架构

本文描述 Ello 常驻个人与多 Bot Agent 控制面的整体架构：三层形态、模块职责与依赖方向、组合根与分层边界、存储与事实归属、可靠性与故障恢复机制，以及核心端口与关键架构决策。

## 1. 设计目标

- **纯内核与常驻控制面分离**：`ello_agent` 只负责单会话单 Agent 的运行逻辑，只依赖窄端口，不感知物理路径、配置来源或网络接入，可作为纯 Python SDK 独立嵌入；多 Bot 调度、控制库索引、多渠道接入、权限治理与工作区能力全部收归 Ello 服务 `ello`。
- **单进程常驻、零外部中间件**：整个常驻服务运行在单个 `ello serve` 事件循环内，控制面使用本地 SQLite（WAL，29 张核心表，Alembic 迁移），会话正文使用追加式 DAG JSONL，不依赖 Redis、Kafka 或独立消息队列。
- **事实唯一且可对账**：控制面 `ello.db` 与会话正文 `DagJsonlSessionStore` 职责正交；崩溃恢复以已落盘的会话记录和数据库事务为事实依据，不凭易失内存状态推断交付状态。
- **不自动重放副作用**：崩溃留下的未配对工具调用、执行中断的审批操作和送达状态不明的渠道消息，均以显式失败或 `uncertain` 收口，避免重复产生外部副作用。
- **控制台与控制面解耦**：Web 与桌面端（`@ello/app` + `@ello/desktop-electron`）只经 `/v1/*` HTTP REST、Global Delta SSE（`/v1/events/stream`）、Per-Session SSE 与终端/浏览器 WebSocket 交互，不直读控制库或会话正文文件。

## 2. 系统三层形态与外围

```text
+-------------------------------------------------------------------+
| Web 与桌面控制台：client/packages/app + desktop-electron          |
|  - @ello/app（React 19 + Vite 8 + TanStack Query + Zustand）      |
|  - @ello/desktop-electron（Electron 桌面壳、本地 Token 与代理）    |
|  仅经 /v1/* REST API + Global/Session SSE + 终端/浏览器 WS 交互    |
+---------------------------------+---------------------------------+
                                  | HTTP / SSE / WS（Bearer Token）
+---------------------------------v---------------------------------+
| 单进程常驻控制面：ello serve（python/packages/ello）               |
|  - main.py + middleware/ + api/v1/（FastAPI + uvicorn，静态路由）  |
|  - api/deps.py 集中依赖注入 + api/errors.py 单一 HTTP 异常出口     |
|  - api/internal/（本机 Internal Agent Bridge + 单 Run 临时凭据）   |
|  - core/runtime.py（AppRuntime 组合根与有序 lifespan）             |
|  - models/（29 张 SQLAlchemy 2.0 ORM 表）+ migrations/（Alembic）  |
|  - schemas/（强类型 Pydantic HTTP Request/Response DTO）           |
|  - services/（按领域内聚 service + repository）：                  |
|      bots / sessions / runs / memory / inbox / permissions /       |
|      swarm / workflows / connectors / harness / workspace /        |
|      browser / host_bridge / realtime / usage                      |
|  - observability/ + tracing/（Loguru 结构化日志 + OTel / Langfuse）|
+---------------------------------+---------------------------------+
                                  | 端口注入（SessionDeps / AgentRuntime）
+---------------------------------v---------------------------------+
| 纯 Python 内核：ello-agent（python/packages/ello-agent）           |
|  Session -> Agent / ReActLoop -> Models（OpenAI Responses SDK）    |
|                               -> Tools / ToolScheduler -> Env      |
|                               -> ContextManager / Sources          |
|                               -> SteerQueue / TaskRegistry         |
|      |                                                             |
|      +-> DagJsonlSessionStore（JSONL v3 会话正文）                 |
+-------------------------------------------------------------------+

外围组件：
- integrations/magpie：通过写入 $ELLO_HOME/models.json 为服务切换配置来源
- deploy/：Docker（含本地 Langfuse Compose）、macOS launchd 与 Linux systemd 部署模板
```

### 2.1 模块职责

| 模块 | 所在包 | 主要职责 | 拥有的状态 | 不负责的内容 |
| --- | --- | --- | --- | --- |
| `main` / `middleware` / `api` | `ello` | FastAPI 应用装配、请求上下文/W3C Trace/体大小限制中间件、集中 `deps.py` 依赖图、单一 `errors.py` 异常映射、静态 `/v1/*` 公开路由与 `/internal/v1/*` 本机桥接路由 | HTTP/SSE/WS 连接与鉴权边界 | 具体业务规则与数据库事务 |
| `core` / `assembly` | `ello` | `AppRuntime` 单一组合根、有序 `LifespanCoordinator`、Pydantic `Settings`、`Database`/`UnitOfWork`/`EventBus`、统一领域异常 `DomainError`、实例锁与进程监管 | 进程级共享资源、连接池与只读配置 | 路由参数绑定与领域细粒度状态机 |
| `models` / `migrations` / `schemas` | `ello` | 按领域拆分的 29 张 SQLAlchemy 2.0 ORM 表、统一 Alembic 迁移目录、独立于 ORM 的 HTTP DTO | 控制库表结构与契约 Schema | 运行时调度与副作用执行 |
| `services/bots` & `services/memory` | `ello` | 一等公民 Bot 注册表、权限与工作区绑定；分层记忆存储、检索、热重载与定期整理（Memory Tidy） | `bots`、`bot_projects`、`memory_tidy_runs` 与记忆文件 | 模型推理循环 |
| `services/sessions` & `services/runs` | `ello` | 会话生命周期、幂等入队、非破坏性 DAG Rewind/Restore、跨 Bot/Harness Handover；`RunScheduler` 并发调度、崩溃恢复与 `session_harness_threads` 增量同步 | `sessions`、`session_nodes`、`session_rewinds`、`runs`、`run_queue_items`、`session_harness_threads` | 单轮 ReAct 内部循环 |
| `services/harness` & `services/permissions` | `ello` | 统一封装 `NativeHarness`、`ClaudeHarness`、`CodexHarness`、`AgyHarness`、`SkillProbeService` 与 `CredentialFilter`；`PermissionEngine` 与受控 Shell AST 放行判定 | 外部子进程句柄、`.raw.jsonl`、权限策略 | 多会话排队与 UI 展示 |
| `services/inbox` & `services/swarm` | `ello` | 统一待办/审批/提问收件箱（`InboxService`）；多 Bot 协作任务图（`SwarmService`）、原子 Fencing 与 Bot 邮箱（`MailboxService`） | `inbox_items`、`swarm_tasks`、`swarm_dispatches`、`bot_messages` | 外部渠道传输协议 |
| `services/connectors` & `services/workflows` | `ello` | 外部渠道连接器（如飞书）、路由、白名单、ACL 与 `ConnectorOutbox` 投递；定时与事件触发工作流引擎 | `connectors`、`connector_routes`、`connector_whitelist`、`connector_bot_acl`、`outbox_items`、`workflows`、`workflow_runs` | 会话正文落盘 |
| `services/workspace`、`browser`、`host_bridge`、`realtime`、`usage` | `ello` | 项目/Worktree/Git 状态与 Diff、代码评审评论、文件检索、PTY 终端与端口探测；受管浏览器驱动与无头池；执行主机桥接；`RealtimeHub` 全局/会话实时扇出与脱敏；用量统计 | `projects`、`worktrees`、`code_comments`、`browser_profiles`、`browser_tabs`、`page_annotations`、`change_events` | Agent 推理决策 |
| `observability` / `tracing` | `ello` | Loguru 结构化日志与 `contextvars` 关联、审计日志；OpenTelemetry / Langfuse v4 OTLP 导出管线与 Scores 客户端 | 日志文件、Trace Span 与导出健康统计 | 主业务流程控制 |
| `Session` / `Agent Runtime` / `Models` / `Tools` | `ello_agent` | 单会话创建/恢复/崩溃修补、`create_agent`、ReAct Loop、ContextManager、ToolScheduler、无状态 Responses SDK 封装与 14 个内置工具 | 会话 JSONL 正文、单次运行上下文与受管进程 | 多 Bot 控制面、HTTP/SSE 与 SQLite |
| 控制台与桌面壳 | `client/packages/{app,desktop-electron}` | 连接门禁、多 Bot/项目工作台、会话流式视图、Rewind/Handover/审批、代码评审、终端/浏览器面板与 Electron 本机代理/Token 托管 | 本地偏好与界面视图状态 | 直接读写本地控制库或会话正文 |

### 2.2 依赖方向与分层红线

依赖严格单向流动：

- 跨包依赖：`client/packages/{app,desktop-electron}` →（HTTP/SSE/WS）→ `ello` →（Python 导入与端口注入）→ `ello_agent`。`ello_agent` 绝不导入 `ello`（由 `python/tests/unit/packaging/test_boundaries.py` 强制守护）。
- 服务端内部分层：`api/` → `services/<domain>/` → `models/` & `core/`；`schemas/` 仅承载 HTTP DTO；业务领域不反向依赖 `api/` 或 `middleware/`。

核心约束：

- **零路由工厂与集中依赖注入**：`api/v1/*.py` 只声明静态 `router = APIRouter(...)`，全部服务与鉴权依赖统一从 `api/deps.py` 派生（`Annotated[T, Depends(...)]`），测试通过 `app.dependency_overrides` 或测试 `AppRuntime` 注入。
- **单一 HTTP 异常出口**：领域与基础设施层统一抛出继承自 `ello.core.errors.DomainError` 的结构化异常（携带 `code` / `http_status` / `retryable` / `details`）或 `ello_agent.errors.ElloError`；`api/errors.py` 的 `register_exception_handlers(app)` 是唯一负责 HTTP 状态码与错误响应信封的出口。
- **严格隔离内核与环境**：`ello_agent` 不读取环境变量、`Path.home()` 或全局路径；`ELLO_HOME` 只在 `ello.assembly.paths.Paths.from_env` 读取一次。
- **单一模型重试层**：模型请求与重试由内核 `ello_agent.models` 与 `ReActLoop` 统一负责，底层 OpenAI SDK 内置重试关闭（`max_retries=0`）。

## 3. 组合根、SDK 嵌入与进程所有权

### 3.1 单一组合根 `AppRuntime` 与有序 `lifespan`

进程级长生命周期资源、注册表与领域模块全部集中托管在 `ello/core/runtime.py` 的 `AppRuntime` 中，由 `ello/assembly/build.py` 读取 `<ELLO_HOME>/config.toml` 初始化配置、日志、bundled `rg` 与 `CredentialFilter`，再由 `ello/main.py` 的 `create_app()` 与 `make_lifespan(runtime)` 挂载到 FastAPI 应用：

- 启动时按依赖顺序初始化控制库迁移、实时总线、调度器、连接器、浏览器池、文件监听、执行主机桥接与追踪导出器，并完成崩溃恢复；
- 停机时通过 `LifespanCoordinator` 按反向顺序优雅排空并关闭全部子系统，若发生多个清理异常则聚合为 `BaseExceptionGroup` 上报。

`Session` 通过 `SessionDeps` 接收五个端口：`SessionStore`、`EnvironmentFactory`、`DefinitionCatalog`、`RuntimeFactory` 与 `SourceFactory`（含 `SkillCatalogSource` 与 `MemoryIndexSource`）。

### 3.2 SDK 嵌入

第三方可直接导入 `ello_agent` 及其子包（`session`、`environment`、`models`、`events`、`tools`），自行构造 `AgentRuntime` 与 `SessionDeps`，不经过服务端装配根，不触碰 `ELLO_HOME`。`ello_agent` 与 `ello` 在导入时默认执行 `logger.disable(...)`，避免向宿主进程输出非预期日志；仅需内存对话时可直接调用 `create_agent`。

### 3.3 进程所有权

同一 `ELLO_HOME` 同时只允许一个 `ello serve` 写入进程，由 `ello.core.lock.InstanceLock` 持有 `<ELLO_HOME>/run/serve.lock` 保证（锁生命周期覆盖启动恢复、监听与停机全过程）。单个会话的 JSONL 写入另由文件 `flock` 保护。

## 4. 日志与全链路可观测性

### 4.1 结构化日志契约

应用诊断日志由 `ello/core/logging.py` 与 `ello/observability/` 统一配置，不进入会话记录或模型历史：

- 业务代码通过统一封装输出结构化日志，并由 `observability/loguru.py` 通过 `contextvars` 自动关联 `trace_id`、`span_id`、`run_id`、`session_id`、`bot_id`；
- 传入日志文件路径 `<ELLO_HOME>/logs/ello.log` 时，同时向 `sys.stdout` 和该文件输出结构化 JSON（`serialize=True`）；文件 sink 开启 `enqueue=True`，按 `10 MB` 轮转，保留 `5` 份 `.gz` 压缩历史；
- 全部 sink 固定设置 `diagnose=False`：异常只记录调用栈，不输出局部变量值，防止凭据泄露。

### 4.2 Langfuse v4 OTLP 与单根 Trace 闭环

结构化 Trace 由 `ello/tracing/` 旁路接入，默认 `[tracing] exporter = "none"`（此时零 `opentelemetry.sdk` 导入）：

- 对齐 Langfuse v4 OTLP 协议（`x-langfuse-ingestion-version: 4`）与原生语义属性（`generation`/`agent`/`tool`、`completion_start_time`、`usage_details`/`cost_details`）；
- `middleware/trace_context.py` 的 `TraceContextMiddleware` 透传 W3C `traceparent`/`tracestate` 并回传 `x-trace-id`；
- `RunScheduler` 落库 `runs.trace_id`/`parent_span_id`，外部 Harness 透传 `TRACEPARENT`/`TRACESTATE` 与流式工具 Span，`swarm_dispatches`/`bot_messages` 透传跨 Bot W3C 上下文并打 `swarm:<swarm_id>` 标签；
- 内置轻量 `httpx` `LangfuseScoresClient`、公开端点 `GET /v1/observability/status` 与 `POST /v1/runs/{run_id}/score`，以及本地 `deploy/docker/compose.langfuse.yaml`（`make langfuse-up` / `langfuse-down`）。

## 5. 存储与事实归属

### 5.1 双存储职责边界

Ello 采用**控制面索引与会话正文分离**的双存储模型，职责清晰正交：

| 存储 | 物理位置与格式 | 保存内容 | 地位与职责 |
| --- | --- | --- | --- |
| 控制面 `Database` | `$ELLO_HOME/ello.db`（异步 SQLAlchemy 2.0 + `sqlite+aiosqlite` WAL，Alembic `migrations/versions/0001_initial.py`，29 张表） | `bots` / `bot_projects` / `memory_tidy_runs`；`sessions` / `session_nodes` / `session_rewinds` / `session_harness_threads` / `runs` / `run_queue_items`；`inbox_items`；`projects` / `worktrees` / `code_comments`；`connectors` / `connector_routes` / `connector_whitelist` / `connector_bot_acl` / `outbox_items`；`workflows` / `workflow_runs`；`swarm_tasks` / `swarm_dispatches` / `bot_messages`；`browser_profiles` / `browser_tabs` / `page_annotations`；`change_events` / `idempotency_keys` / `app_settings` | 多 Bot 调度、路由、排队、审批、协作、工作区索引、投递与增量事件流的事实源 |
| 会话正文 `DagJsonlSessionStore` | `$ELLO_HOME/sessions/YYYY/MM/DD/session-<ts>-<id>.jsonl`（追加式 JSONL v3）；外部 Harness 另附 `.raw.jsonl` | 会话头 `session.created`、消息 `item`（Responses 原始 item + 会话元数据）、`run.started`、`run.ended`、`compaction`、`prune`、`session.updated`；外部 Harness 原始输出流 | 对话正文、工具调用配对与崩溃对账的唯一事实源 |

关键不变量：

- 会话记录内的稳定主键是单调递增的 `seq`（从 0 开始）；每条记录写入后 `flush`，工具轮次和任务终态执行 `fsync`；流式输出增量只走内存 `RealtimeHub` 经 SSE 推送，绝不落盘。
- 控制面写事务提交时同步落库 `change_events` 并由 `RealtimeHub` 经 Global Delta SSE（`GET /v1/events/stream`）及增量查询（`GET /v1/events/changes`）驱动客户端缓存精确同步。
- 物理时间一律使用 UTC；`session-id` 编码创建时间，可直接定位 JSONL 物理路径。

### 5.2 `$ELLO_HOME` 目录布局

```text
$ELLO_HOME/                                      # 缺省 ~/.ello
├── config.toml                                  # 唯一用户配置文件
├── models.json                                  # [models] source = "file" 时的默认模型清单
├── ello.db                                      # 控制面 SQLite（WAL 模式，附 -wal/-shm）
├── AGENTS.md                                    # 用户级通用指令（可选）
├── ELLO.md                                      # 用户级 Ello 补充指令（可选）
├── skills/                                      # 用户级 Skill 目录
├── memory/                                      # Bot 与项目持久记忆文件
├── sessions/YYYY/MM/DD/
│   ├── session-YYYY-MM-DDThh-mm-ss-<id>.jsonl   # 会话正文（JSONL v3）
│   └── session-YYYY-MM-DDThh-mm-ss-<id>.raw.jsonl # 外部 Harness 原始流（按需生成）
├── workspace/
│   └── inbox/                                   # 收件附件存放目录
├── logs/
│   └── ello.log                                 # 结构化 JSON 日志（10 MB 轮转，保留 5 份 .gz）
├── traces/                                      # [tracing] exporter = "file" 的 span JSONL
├── runtime/
│   └── bridge.sock                              # 本机 Internal Agent Bridge Unix Socket（0600）
└── run/
    ├── serve.lock                               # 常驻进程的实例锁
    ├── api.token                                # HTTP/SSE API Bearer Token（0600 原子写入）
    └── bin/rg                                   # 链接的 bundled ripgrep，追加至命令 PATH 末尾
```

## 6. 可靠性与故障恢复

### 6.1 显式事务边界与并发防线

- `Database` / `UnitOfWork` 由各领域 Repository 与 Service 显式控制事务边界，严禁在打开的 SQLite 写事务内跨非 DB 慢 `await`。
- 写接口结合 `idempotency_keys` 幂等键与记录级 `revision` 乐观锁；`runs` 通过部分唯一索引保证同一会话至多存在一个活跃 Run（`running`、`waiting_for_user`、`waiting_for_peer`）。
- 遵循 Per-Harness 并发上限（`agy<=2` / `claude<=2` / `codex<=3` / `native<=8`）与启动错峰策略。

### 6.2 启动恢复与残余进程回收

`AppRuntime.start()` 在对外提供服务前执行 `RunScheduler.recover_on_startup()` 与外设恢复：

1. **外部进程组核验回收**：对遗留活跃外部 Harness 进程按 PID 核验进程组身份与启动环境中的 `ELLO_RUN_ID=<run_id>`，确认身份匹配后再终止整个进程组，杜绝 PID 复用误杀。
2. **纳管全部未终态 Run**：同步纳管崩溃遗留的 `queued`、`running`、`waiting_for_user`、`waiting_for_peer` Run，按已落盘的会话记录对账，消除重启后的孤儿排队行。
3. **写回一致性校验**：`_persist_outcome` 与 `_update_session_after_run` 写回前校验当前 `run_id` 与会话 `revision` 一致性，阻断取消与并发异常竞争下的陈旧覆盖。
4. **未配对工具修补不重放**：原生会话在恢复时为未结束的 `run.started` 追加 `run.ended(status="interrupted")`，为未收到结果的 `function_call` 补齐 `outcome="failed"` 的 `function_call_output`，**绝不自动重放工具**。

### 6.3 宽限期停机

收到 `SIGTERM` 或 `SIGINT` 时：

1. 将控制面切换为 `draining` 状态，停止接受新外部触发并取消渠道接收器与定时触发；
2. 终止外部 Harness 进程组，并在 `shutdown_grace_seconds` 内等待活动任务自然收口；
3. 按 `LifespanCoordinator` 逆序关闭连接器、文件监听、无头浏览器池、HostBridge、模型客户端连接池、Tracing 导出器与 SQLite 连接。

### 6.4 外发队列与 `uncertain` 保护

`ConnectorOutbox` 将外发消息持久化到 `outbox_items` 后逐条投递：可重试失败按退避策略重试，超限转 `dead`；结果不明（`unknown`）或跨过幂等去重窗口时转入 `uncertain` 并停止自动重发，交由人工显式裁定。

### 6.5 错误边界

- 领域异常统一继承 `ello.core.errors.DomainError`；内核异常由 `ello_agent.errors.ElloError` 定义并遵循 `A`/`B`/`C` 五位错误码规范。
- 工具与环境业务失败转为 `outcome="failed"` 的工具结果交回模型决策；未捕获的内部异常在运行边界收敛为 `InternalError`（`A0001`），由 `api/errors.py` 统一渲染安全错误信封，绝不向客户端泄露内部堆栈。

## 7. 核心架构决策（冻结规范）

### 7.1 纯 `CLI + Skill` 与本机 Internal Agent Bridge

1. **零 MCP 桥接注入**：控制面与所有外部 Harness 均不挂载 MCP Server 路由、不向第三方 CLI 注入临时 MCP 配置。
2. **本机内部桥接与单 Run 最小凭据**：
   - `ello/api/internal/` 仅绑定 `127.0.0.1` 或 Unix Domain Socket（`$ELLO_HOME/runtime/bridge.sock`，`0600`），前缀 `/internal/v1/...`；
   - `RunTokenRegistry` 为每次 Run 签发 256-bit 随机临时凭据 `ELLO_RUN_TOKEN`（绑定 `run_id`/`session_id`/`bot_id`/`dispatch_id`，Run 终态即失效）；
   - 启动 Run 时仅注入 6 项最小环境变量：`ELLO_BRIDGE_URL`、`ELLO_RUN_TOKEN`、`ELLO_SESSION_ID`、`ELLO_BOT_ID`、`ELLO_RUN_ID`、`ELLO_DISPATCH_ID`（仅 Swarm 派发携带）；`CredentialFilter` 严禁放行 `ELLO_API_TOKEN` 与模型/连接器密钥。
3. **统一 Agent CLI、按需加载内置 Skill 与 Shell AST 自动放行**：
   - 提供 5 组宿主原语 CLI：`ello memory`、`ello ask`、`ello mail`、`ello swarm`、`ello browser`，全部支持 `--json`、Pydantic 严格校验与结构化错误（含 `error_code` 与 `usage_hint`）；
   - `ello/skills_builtin/` 内置极简 `SKILL.md`（`ello-memory` / `ello-inbox` / `ello-browser` / `ello-swarm`），由 `SkillProbeService` 按需发现加载；
   - `ello/services/permissions/shell_ast.py` 仅对指向当前宿主且无注入、管道、重定向、命令替换或串联拼接的受控 `ello memory|ask|mail|swarm` 原语自动放行，高危写操作统一走 `InboxService` 审批。

### 7.2 Swarm 原生协作底座与原子 Fencing

- 控制库原生包含 `bot_messages`、`swarm_tasks` 与 `swarm_dispatches` 3 张协作表，支撑多 Bot 派发、状态回报与点对点/广播通信。
- **原子 Fencing**：Worker 上报进度、完成或改派写回 `swarm_tasks` 时，在同一写事务内校验 `dispatch_id == swarm_tasks.active_dispatch_id`，过期派发一律返回 `409 STALE_DISPATCH` 拒收。
- **热/冷双路径挂起唤醒**：Worker 执行 `ello mail ask --wait` 时切入 `waiting_for_peer` 并释放 LLM 并发槽；目标 Bot 回复后热路径原地重新获取并发槽恢复，冷路径（重启/超时）由 `RunScheduler` 按 `trigger_kind='mailbox_wake'` 结合线程记录自动拉起续跑。

### 7.3 双层 `session_harness_threads` 增量同步

- `session_harness_threads` 以 `(session_id, harness_id)` 为联合主键，记录各引擎的 `native_ref` 与 `synced_up_to_node_id`。
- 同一会话内切换 Harness（如 `Codex -> Claude -> Codex`）时，先持久化切出引擎进度，再复用目标引擎既有 `native_ref` 并仅投影 `synced_up_to_node_id` 之后的 DAG `session_nodes` 增量轮次（严格剥离厂商私有加密推理块）；目标引擎无历史线程时自动降级为完整交接摘要并登记新线程。跨会话 Handover 保持独立新会话语义。

## 8. 扩展点与默认实现

端口由消费方定义，适配器按职责实现端口；核心领域模块不暴露具体 provider SDK、SQLite 语句或渠道协议。

| 端口 | 定义 / 消费位置 | 默认实现 |
| --- | --- | --- |
| `SessionStore` / `SessionWriter` | `ello_agent.session` | `DagJsonlSessionStore`（生产）、`MemorySessionStore`（测试/嵌入） |
| `MessageLog` | `ello_agent.context` / `ReActLoop` | `SessionWriter` |
| `EnvironmentFactory` / `Environment` | `ello_agent.environment` / 工具与 Source | `LocalEnvironment`（支持 `roots` 边界与受控 `env`） |
| `DefinitionCatalog` | `ello_agent.session` | Bot / Agent 定义解析器 |
| `ModelResolver` / `RunModelResolver` | `ello_agent.models` / `Agent` | `CatalogResolver`（`config`）、`FileResolver`（`file`）、`StaticResolver`（测试/嵌入） |
| `MessageSource` | `ello_agent.context.ContextManager` | `SystemPromptSource`、`ProjectInstructionsSource`、`EnvironmentInfoSource`、`SkillCatalogSource`、`MemoryIndexSource` |
| `ToolGate` | `ello_agent.tools.ToolScheduler` | `ello.services.permissions.PermissionEngine` |
| `Harness` / `HarnessRun` | `ello.services.harness` / `RunScheduler` | `NativeHarness`、`ClaudeHarness`、`CodexHarness`、`AgyHarness` |
| `ConnectorAdapter` | `ello.services.connectors` / `ConnectorManager` & `ConnectorOutbox` | 飞书连接器适配器（`ello.services.connectors.adapters.feishu`） |
| `SessionObserver` / `SessionHook` | `ello_agent.session` / `ello.core.hooks` | `Tracing`（OpenTelemetry / Langfuse 导出）、`MemoryCoordinator` |
| `EventSink` | `ello_agent.runtime` / `Agent` | `SessionObserver` 扇出与 `RealtimeHub` 实时订阅 |
| `UserLibrary` | `ello_agent.library` / `AgentRuntime` | `DirectoryLibrary(ELLO_HOME)` |

各子系统详细设计见：[Agent 架构](./agent.md)、[工程基础](./engineering.md)、[前端 UI 设计](./app-ui.md)。
