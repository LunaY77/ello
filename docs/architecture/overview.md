# 系统总览与宏观架构

> **Agent 速查卡**
> - **三层形态**：前端控制台（`@ello/app` + 桌面端壳 Desktop）→ Ello 服务端（`ello serve`）→ 纯 Python 内核（`ello-agent`）。
> - **双存储分工**：控制面 SQLite（`ello.db`，WAL 模式，36 张 ORM 表）存元数据、状态与索引；`DagJsonlSessionStore`（JSONL v4，`$ELLO_HOME/sessions/<session_id>.v4.jsonl`）只追加保存会话正文。
> - **核心能力**：4 种执行引擎（Native / Claude / Codex / Agy）、15 个内置工具、多 Bot 群聊（`bot_groups`）、工作项（`work_items`）、Swarm 协作与审批收件箱。
> - **关键约束**：依赖单向、`ello_agent` 绝不导入 `ello`、单进程零外部中间件、崩溃恢复绝不自动重放外部副作用。
> - **关联文档**：[工程基础](engineering.md)、[控制面架构](../backend/control-plane.md)、[Agent 内核](../kernel/agent-loop.md)、[前端架构](../frontend/client-architecture.md)。

本文描述 Ello 的整体系统架构：三层形态与外围组件、核心领域数据模型、模块职责与依赖边界、组合根与生命周期、双存储事实归属、可靠性与故障恢复，以及关键架构决策。

---

## 1. 设计目标

- **把单会话 Agent 内核和常驻服务端彻底拆开**：`ello_agent` 只管单个 Agent 在单个会话里怎么跑循环、调工具、管上下文，不碰本地目录、配置文件或网络协议，第三方可以把它当纯 Python SDK 直接嵌入；多 Bot 调度、群聊、工作项、多渠道收发、权限审批和工作区管理全部交给 **Ello 服务端（`ello serve`）**。
- **单进程跑完整套服务，不引入额外中间件**：整个服务端运行在单个 `ello serve` 事件循环里，状态与索引存在本地 SQLite（WAL 模式，36 张表，Alembic 迁移），聊天记录追加写在本地 `.v4.jsonl` 文件里，不需要装 Redis、Kafka 或独立消息队列。
- **数据库和聊天文件各管各的，不互相抄数据**：`ello.db` 只存 Bot、项目、会话元数据、运行状态、队列和审批记录；聊天正文、工具调用与回退节点只追加写进 `<session_id>.v4.jsonl`。服务重启或崩溃恢复时，以磁盘上已经落盘的记录和数据库事务为准，不凭内存状态瞎猜。
- **宁可显式报失败，绝不自动重跑有副作用的操作**：崩溃时还没拿到结果的工具调用、中断的审批请求、以及不知道对方收没收到的外部渠道消息，恢复后统一标成失败或 `uncertain` 交给人确认，避免重复发消息、重复改文件或重复扣费。
- **前端只走标准接口，不直接读本地库和会话文件**：Web 端与 **桌面端壳（Desktop）** 只通过 `/v1/*` HTTP REST、Global Delta SSE（`GET /v1/events/stream` + 兜底 `GET /v1/events/changes`）、单会话 SSE 与终端/浏览器 WebSocket 与服务端通信。

---

## 2. 系统三层全景与核心领域模型

### 2.1 Ello 三层系统全景图

```mermaid
flowchart TB
    subgraph Client["表现层：Web 与桌面端壳（client/）"]
        App["@ello/app\n(React 19 + Vite 8 + TanStack Query + Zustand)"]
        Desktop["@ello/desktop-electron\n(桌面端壳 Desktop / WebContentsView / Token 与 CDP 代理)"]
        Desktop --- App
    end

    subgraph Server["控制面层：Ello 服务端（ello serve · python/packages/ello）"]
        API["FastAPI + uvicorn\n(/v1/* 134 路径 · Global/Session SSE · 终端/浏览器 WS)"]
        Bridge["本机 Internal Agent Bridge\n(/internal/v1/* · 默认 127.0.0.1 临时端口 / 可选 UDS · 单 Run 临时凭据)"]
        Runtime["AppRuntime 组合根 & LifespanCoordinator"]
        Services["领域服务层\n(bots / bot_groups / sessions / runs / items / inbox / swarm / workflows / connectors / workspace / browser / permissions / memory / realtime / usage)"]
        Harnesses["4 种执行引擎（Harness）\n(NativeHarness / ClaudeHarness / CodexHarness / AgyHarness)"]
        DB[("SQLite 控制库 ello.db\n(WAL 模式 · 36 张 ORM 表 · Alembic)")]
        Obs["Loguru 结构化日志 + 可选 Langfuse v4 OTLP"]

        API --> Runtime
        Bridge --> Runtime
        Runtime --> Services
        Services --> Harnesses
        Services --> DB
        Runtime --> Obs
    end

    subgraph Kernel["内核层：纯 Python Agent 内核（python/packages/ello-agent）"]
        Session["Session / SessionDeps"]
        Loop["ReActLoop / ContextManager / SteerQueue / TaskRegistry"]
        Models["OpenAI Responses SDK 封装\n(无状态 store=false · 内核统一重试)"]
        Tools["ToolScheduler / ToolGate\n(15 个内置工具)"]
        Env["Environment 端口 / LocalEnvironment"]
        JSONL[("DagJsonlSessionStore\n(JSONL v4 会话正文)")]

        Session --> Loop
        Loop --> Models
        Loop --> Tools
        Tools --> Env
        Session --> JSONL
    end

    subgraph External["外围集成与部署"]
        Magpie["integrations/magpie\n(写入 models.json 切换模型)"]
        Deploy["deploy/\n(Docker / Langfuse / launchd / systemd)"]
        Channels["外部渠道\n(飞书长连接等)"]
    end

    Client -->|"HTTP / SSE / WS (Bearer Token)"| API
    Harnesses -->|"Native 端口注入"| Session
    Harnesses -.->|"外部子进程回连"| Bridge
    Channels <-->|"ConnectorAdapter / Outbox"| Services
    Magpie -.->|"models.json"| Runtime
```

### 2.2 核心领域关系图（控制库 36 张表主干）

```mermaid
erDiagram
    bots ||--o{ bot_projects : "绑定项目"
    projects ||--o{ bot_projects : "关联 Bot"
    projects ||--o{ worktrees : "包含工作树"
    bots ||--o{ sessions : "拥有会话"
    projects ||--o{ sessions : "所属项目"
    worktrees ||--o{ sessions : "工作目录"
    sessions ||--o{ runs : "执行轮次"
    bots ||--o{ runs : "执行主体"
    sessions ||--o{ inbox_items : "产生待办/审批"
    runs ||--o{ inbox_items : "触发审批"
    bots ||--o{ inbox_items : "归属 Bot"

    bots ||--o{ bot_groups : "默认回复者"
    bot_groups ||--o{ bot_group_members : "成员"
    bots ||--o{ bot_group_members : "加入群聊"
    bot_groups ||--o{ bot_group_messages : "群消息"

    bots ||--o{ work_items : "创建/负责"
    projects ||--o{ work_items : "归属项目"
    worktrees ||--o{ work_items : "关联工作树"
    sessions ||--o{ work_items : "关联会话"
    work_items ||--o{ work_items : "父子层级"

    sessions ||--o{ swarm_tasks : "派发源会话"
    bots ||--o{ swarm_tasks : "派发/执行"
    swarm_tasks ||--o{ swarm_dispatches : "派发记录"
    swarm_tasks ||--o{ work_items : "映射工作项"

    bots ||--o{ workflows : "归属自动化"
    projects ||--o{ workflows : "作用域项目"
    workflows ||--o{ workflow_runs : "触发历史"
```

> 控制库全部 36 张表按领域分布在 `python/packages/ello/src/ello/models/` 下的 11 个表定义文件中：`bot.py`（3 表）、`bot_group.py`（3 表）、`browser.py`（3 表）、`connector.py`（5 表）、`inbox.py`（1 表）、`session.py`（6 表）、`swarm.py`（3 表）、`system.py`（3 表）、`work_item.py`（4 表）、`workflow.py`（2 表）、`workspace.py`（3 表）。

---

## 3. 模块职责与依赖边界

### 3.1 模块职责总表

| 模块 | 所在包 | 核心职责 | 拥有状态 |
| --- | --- | --- | --- |
| `main` / `middleware` / `api` | `ello` | FastAPI 应用装配、请求上下文/W3C Trace/请求体限制中间件、`deps.py` 集中依赖注入、`errors.py` 单一异常出口、`/v1/*` 公开路由与 `/internal/v1/*` 本机桥接 | HTTP/SSE/WS 连接与鉴权边界 |
| `core` / `assembly` | `ello` | `AppRuntime` 组合根、`LifespanCoordinator`、`Settings`、`Database`/`UnitOfWork`、`DomainError`、`InstanceLock` 与进程监管 | 进程级共享资源与只读配置 |
| `models` / `migrations` / `schemas` | `ello` | 36 张 SQLAlchemy 2.0 ORM 表、Alembic 迁移、独立于 ORM 的强类型 HTTP DTO | 控制库表结构与 OpenAPI 契约 |
| `services/bots`、`bot_groups`、`memory` | `ello` | Bot 注册表与工作区绑定；多 Bot 群聊（`bot_groups`）成员与路由；分层记忆存储、检索与定期整理 | `bots`、`bot_projects`、`bot_groups` 系列表与记忆文件 |
| `services/sessions`、`runs`、`items` | `ello` | 会话生命周期、DAG Rewind/Restore、跨 Bot/Harness 交接；`RunScheduler` 并发调度与崩溃恢复；工作项（`work_items`）树与评论/链接/依赖管理 | `sessions` 系列表、`runs`、`run_queue_items`、`work_items` 系列表 |
| `services/harness`、`permissions` | `ello` | 统一封装 `NativeHarness`、`ClaudeHarness`、`CodexHarness`、`AgyHarness`、`SkillProbeService` 与 `CredentialFilter`；`PermissionEngine` 与 Shell AST 安全放行 | 外部子进程句柄、`.raw.jsonl`、权限规则 |
| `services/inbox`、`swarm`、`workflows` | `ello` | 统一待办/审批/提问收件箱（`InboxService`）；多 Bot 协作任务图（`SwarmService`）与原子 Fencing、Bot 邮箱；定时与事件工作流引擎 | `inbox_items`、`swarm_tasks`、`swarm_dispatches`、`bot_messages`、`workflows`、`workflow_runs` |
| `services/connectors`、`workspace`、`browser`、`host_bridge`、`realtime`、`usage` | `ello` | 外部渠道连接器（飞书等）与 Outbox 投递；项目/Worktree/Git/代码评审/PTY 终端；内置浏览器驱动；执行主机桥接；`RealtimeHub` 全局与会话扇出；用量统计 | `connectors` 系列表、`projects`、`worktrees`、`code_comments`、`browser_*`、`change_events` |
| `observability` / `tracing` | `ello` | Loguru 结构化日志与 `contextvars` 关联、审计日志；OpenTelemetry / Langfuse v4 OTLP 导出管线与 Scores 客户端 | 日志文件、Trace Span 与导出统计 |
| `Session` / `ReActLoop` / `Models` / `Tools` | `ello_agent` | 单会话创建/恢复/崩溃修补、`create_agent`、ReAct 循环、上下文裁剪/压缩、无状态 Responses SDK 封装与 15 个内置工具 | 会话 JSONL 正文与单次运行上下文 |
| Web 与桌面端壳 | `client/packages/{app,desktop-electron}` | 多 Bot/群聊工作台、流式对话、任务分诊台（Mission Control）、审批、代码评审、终端/浏览器面板与 Electron 本机代理/Token 托管 | 本地偏好与界面视图状态 |

### 3.2 依赖方向与分层红线

- **跨包单向依赖**：`client/packages/{app,desktop-electron}` →（HTTP/SSE/WS）→ `ello` →（Python 导入与端口注入）→ `ello_agent`。`ello_agent` 绝不导入 `ello`（由 `python/tests/unit/packaging/test_boundaries.py` 强制校验）。
- **服务端内部分层**：`api/` → `services/<domain>/` → `models/` & `core/`；`schemas/` 仅承载 HTTP DTO；领域服务不反向依赖 `api/` 或 `middleware/`。
- **静态路由与单一异常出口**：`api/v1/*.py` 仅声明静态 `router = APIRouter(...)`，依赖统一由 `api/deps.py` 注入；领域异常继承 `DomainError` 或 `ElloError`，由 `api/errors.py` 统一转换为安全 HTTP 响应。
- **严格隔离内核与环境**：`ello_agent` 不读环境变量、`Path.home()` 或全局路径；`ELLO_HOME` 仅在 `ello.assembly.paths.Paths.from_env` 读取一次。
- **单一模型重试层**：底层 `openai` SDK 内置重试关闭（`max_retries=0`），由内核 `ello_agent.models` 与 `ReActLoop` 统一负责重试与错误分类。

---

## 4. 组合根、SDK 嵌入与进程所有权

### 4.1 `AppRuntime` 与有序 `lifespan`

进程级共享资源、注册表与领域服务全部托管在 `ello/core/runtime.py` 的 `AppRuntime` 中：由 `ello/core/settings.py` 与 `ello/assembly/paths.py` 读取 `$ELLO_HOME/config.toml` 初始化配置、日志、bundled `rg` 与 `CredentialFilter`，再由 `ello/main.py` 挂载到 FastAPI 应用：

- 启动时按依赖顺序初始化控制库迁移、实时总线、调度器、连接器、浏览器池、文件监听、执行主机桥接与追踪导出器，并完成崩溃恢复；
- 停机时通过 `LifespanCoordinator` 按反向顺序优雅排空并关闭全部子系统。

### 4.2 SDK 嵌入与进程锁

- **SDK 嵌入**：调用方可只安装并导入 `ello_agent`，自行组装 `AgentRuntime` 与 `SessionDeps`，不触碰 `ELLO_HOME`。`ello_agent` 与 `ello` 导入时默认执行 `logger.disable(...)`，不向宿主进程输出意外日志。
- **进程所有权**：同一 `ELLO_HOME` 同时只允许一个 `ello serve` 写入进程，由 `ello.core.lock.InstanceLock` 持有 `$ELLO_HOME/run/serve.lock` 保证；单个会话的 JSONL 写入另由文件 `flock` 保护。

---

## 5. 双存储模型与 `$ELLO_HOME` 布局

### 5.1 控制库与会话正文分工

| 存储 | 物理位置与格式 | 保存内容 | 职责定位 |
| --- | --- | --- | --- |
| **控制面数据库** | `$ELLO_HOME/ello.db`（异步 SQLAlchemy 2.0 + `sqlite+aiosqlite` WAL，36 张表） | Bot、群聊、项目/Worktree、会话索引、Run 与队列、工作项（`work_items`）、收件箱（`inbox_items`）、Swarm、工作流、连接器与 Outbox、浏览器标签、变更事件（`change_events`）与系统设置 | 多 Bot 调度、路由、排队、审批、协作、工作区索引与增量事件流的事实源 |
| **会话正文存储** | `$ELLO_HOME/sessions/<session_id>.v4.jsonl`（扁平目录、追加式 JSONL v4）；外部 Harness 另附 `.raw.jsonl` | 全部 10 种记录 `kind`：`session.created`、`item`（Responses 原始 item + 元数据）、`run.started`、`run.ended`、`compaction`、`prune`、`session.updated`、`rewind.applied`、`rewind.restored`、`system.notice` | 对话正文、非破坏性回退历史、工具调用配对与崩溃对账的唯一事实源 |

关键不变量：
- 会话记录内以单调递增 `seq`（从 0 开始）为主键；写入后 `flush`，工具轮次与运行终态 `fsync`；流式增量仅走内存 `RealtimeHub` 经 SSE 推送，不落盘。
- 控制面写事务提交时同步落库 `change_events`，由 `RealtimeHub` 经 Global Delta SSE（`GET /v1/events/stream`）及兜底接口（`GET /v1/events/changes`）驱动前端精确刷新缓存。
- 物理时间统一使用 UTC；会话正文统一按扁平路径 `$ELLO_HOME/sessions/<session_id>.v4.jsonl` 存放，直接按 `session_id` 定位。

### 5.2 `$ELLO_HOME` 目录布局

```text
$ELLO_HOME/                                    # 默认 ~/.ello
├── config.toml                                # 唯一用户配置文件
├── models.json                                # [models] source = "file" 时的模型清单
├── ello.db                                    # 控制面 SQLite（WAL 模式，附 -wal/-shm）
├── AGENTS.md / ELLO.md                        # 用户级补充指令（可选）
├── skills/                                    # 用户级 Skill 目录
├── bots/
│   └── <bot_id>/
│       ├── SOUL.md                            # Bot 角色与长期设定
│       ├── MEMORY.md                          # Bot 长期记忆索引
│       ├── memory/                            # Bot 记忆主题文件
│       │   └── inferred/                      # 后台自动抽取的候选记忆
│       ├── snapshots/                         # 记忆与状态快照
│       └── workspace/                         # Bot 私有工作区目录
├── projects/
│   └── <project_id>/
│       └── memory/                            # 项目级持久记忆文件
├── sessions/
│   ├── <session_id>.v4.jsonl                  # 会话正文（扁平目录，追加式 JSONL v4）
│   └── <session_id>.raw.jsonl                 # 外部 Harness 原始输出流（按需生成）
├── browser/
│   └── ledger.json                            # 受管浏览器标签与状态账本
├── logs/ello.log                              # 结构化 JSON 日志（10 MB 轮转，保留 5 份 .gz）
├── traces/                                    # [tracing] exporter = "file" 时的 Span JSONL
└── run/
    ├── serve.lock                             # 常驻进程实例锁
    ├── api.token                              # HTTP/SSE API Bearer Token（0600 原子写入）
    └── bin/rg                                 # 链接的 bundled ripgrep
```

> 本机 Internal Agent Bridge 默认监听 `127.0.0.1` 临时回环端口（`http://127.0.0.1:<port>`）；仅在显式配置 UDS 路径时才会创建权限 `0600` 的 Unix Domain Socket 文件。

---

## 6. 可靠性、并发防线与故障恢复

1. **显式事务边界与并发保护**：由各领域 Repository 与 Service 显式控制 SQLite 事务，禁止在打开写事务期间跨非 DB 慢 `await`；写接口结合 `idempotency_keys` 幂等键与记录级 `revision` 乐观锁；`runs` 通过部分唯一索引保证同一会话至多存在一个活跃 Run；按引擎实施并发上限（`agy<=2` / `claude<=2` / `codex<=3` / `native<=8`）。
2. **启动恢复与残余进程回收**：`AppRuntime.start()` 在对外提供服务前执行 `RunScheduler.recover_on_startup()`：
   - 对遗留外部 Harness 子进程核验进程组身份与环境变量 `ELLO_RUN_ID=<run_id>`，确认匹配后再终止整个进程组，防止 PID 复用误杀；
   - 统一纳管崩溃遗留的 `queued`、`running`、`waiting_for_user`、`waiting_for_peer` Run，按已落盘会话记录对账；
   - 原生会话恢复时为未结束的 `run.started` 追加 `run.ended(status="interrupted")`，为未收到结果的 `function_call` 补齐 `outcome="failed"` 的 `function_call_output`，**绝不自动重放工具**。
3. **优雅停机**：收到 `SIGTERM` / `SIGINT` 后切换为 `draining`，停止新外部触发，终止外部 Harness 进程组，在 `shutdown_grace_seconds` 内等待活动任务收口，再按 `LifespanCoordinator` 逆序关闭全部子系统。
4. **外发队列 `uncertain` 保护**：`ConnectorOutbox` 将外发消息落库 `outbox_items` 后逐条投递；结果不明（`unknown`）或跨过幂等去重窗口时转入 `uncertain` 并停止自动重发，交由人工裁定。

---

## 7. 关键架构决策

1. **为什么选 `CLI + Skill` 而不是 MCP 桥接**：如果给每个外部 CLI（Claude / Codex / Agy）临时注入 MCP Server 配置，既容易改乱用户的本地配置文件、在多进程并发时互相污染，也很难按单次 Run 精确吊销权限。因此 Ello 彻底不做 MCP 桥接，而是通过本机 Internal Agent Bridge（`ello/api/internal/`，默认监听 `127.0.0.1` 临时回环端口，也支持显式配置 `0600` UDS）为每次 Run 签发 256-bit 一次性临时凭据 `ELLO_RUN_TOKEN`（Run 结束即失效），只注入 6 项最小环境变量；Agent 通过 `ello memory`、`ello ask`、`ello mail`、`ello swarm`、`ello browser` 命令配合内置 `SKILL.md` 和 `shell_ast.py` 安全放行规则直接调用宿主能力。
2. **多 Bot 协作防过期回写（原子 Fencing）**：多个 Bot 协作时，旧任务如果卡住后又突然恢复上报，可能会把新派发的结果覆盖掉。控制库通过 `bot_messages`、`swarm_tasks`、`swarm_dispatches` 追踪派发关系，每次回写都在同一数据库事务里校验 `dispatch_id == swarm_tasks.active_dispatch_id`，过期派发直接返回 `409 STALE_DISPATCH`；当 Bot 调用 `ello mail ask --wait` 等待同伴回复时，会先释放模型并发槽，收到回复后再按热路径原地恢复或冷路径自动续跑。
3. **同一会话切换不同引擎时的增量同步**：`session_harness_threads` 以 `(session_id, harness_id)` 记录每个引擎的原生线程号和已同步节点位点。用户在同一个会话里从 Codex 切到 Claude 再切回 Codex 时，服务端不会把全部历史重新灌一遍，而是复用原引擎线程并只补发新产生的对话节点（自动剥离各家模型私有的加密推理块）；如果目标引擎之前没参与过该会话，则自动退化为结构化交接摘要并创建新线程。

---

## 8. 扩展点与默认实现

| 端口 | 定义 / 消费位置 | 默认实现 |
| --- | --- | --- |
| `SessionStore` / `SessionWriter` | `ello_agent.session` | `DagJsonlSessionStore`（生产）、`MemorySessionStore`（测试/嵌入） |
| `MessageLog` | `ello_agent.context` / `ReActLoop` | `SessionWriter` |
| `EnvironmentFactory` / `Environment` | `ello_agent.environment` | `LocalEnvironment`（支持 `roots` 边界与受控 `env`） |
| `DefinitionCatalog` | `ello_agent.session` | Bot / Agent 定义解析器 |
| `ModelResolver` / `RunModelResolver` | `ello_agent.models` / `Agent` | `CatalogResolver`、`FileModelResolver`、`StaticResolver` |
| `MessageSource` | `ello_agent.context.ContextManager` | `SystemPromptSource`、`ProjectInstructionsSource`、`EnvironmentInfoSource`、`SkillCatalogSource`、`MemoryIndexSource` |
| `ToolGate` | `ello_agent.tools.ToolScheduler` | `ello.services.permissions.PermissionEngine` |
| `Harness` / `HarnessRun` | `ello.services.harness` / `RunScheduler` | `NativeHarness`、`ClaudeHarness`、`CodexHarness`、`AgyHarness` |
| `ConnectorAdapter` | `ello.services.connectors` | 飞书连接器适配器（`ello.services.connectors.adapters.feishu`） |
| `SessionObserver` / `SessionHook` | `ello_agent.session` / `ello.core.hooks` | `Tracing`（OpenTelemetry / Langfuse v4）、`MemoryCoordinator` |
| `EventSink` | `ello_agent.runtime` / `Agent` | `SessionObserver` 扇出与 `RealtimeHub` |
| `UserLibrary` | `ello_agent.library` / `AgentRuntime` | `DirectoryLibrary(ELLO_HOME)` |

延伸阅读：[工程基础](engineering.md) · [Agent 循环与模型层](../kernel/agent-loop.md) · [控制面与服务架构](../backend/control-plane.md) · [前端与桌面端架构](../frontend/client-architecture.md) · [DESIGN.md](../../DESIGN.md)。
