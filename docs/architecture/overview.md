# 系统总览与宏观架构

> **Agent 速查卡**
> - **运行形态**：前端控制台（`@ello/app` + Electron 40 桌面端壳 Desktop）+ 三个物理隔离的 Go 二进制（`ello-server` 控制面、`ello` 独立 CLI、`ello-node` 无状态执行节点）+ 领域无关内核工具箱（`server/pkg/agent/`）。
> - **双存储分工**：控制面 SQLite（`ello.db`，WAL 模式，`WriterDB(1)` / `ReaderDB(4)`，43 张表，`goose` 管理）存元数据、状态与增量变更事件；追加式 JSONL v4（`$ELLO_HOME/sessions/<session_id>.v4.jsonl`）保存会话正文与非破坏性回退历史。
> - **核心能力**：4 种执行引擎（Native / Claude / Codex / Agy）、17 个内置工具、多 Bot 与文件夹组织、工作项（`work_items`）、Swarm 协作、审批收件箱、受管浏览器与外部渠道连接器。
> - **关键约束**：依赖单向、`server/pkg/agent/` 零 `biz/` 依赖、`cli/` 零 `server/` 依赖、`ello-node` 零数据库/Hertz 依赖、崩溃恢复绝不自动重放外部副作用。
> - **关联文档**：[工程基础](engineering.md)、[控制面架构](../backend/control-plane.md)、[Agent 运行时工具箱](../kernel/agent-loop.md)、[前端架构](../frontend/client-architecture.md)。

本文描述 Ello 的整体系统架构：三二进制与前端全景、43 表控制库主干模型、模块职责与依赖边界、组合根装配与生命周期、双存储事实归属、可靠性与故障恢复，以及核心架构决策。

---

## 1. 设计目标

- **把领域无关的 Agent 运行时与控制面彻底分层**：`server/pkg/agent/` 只负责单次 Agent 运行的 ReAct 循环、多模型调用（OpenAI / Anthropic / Gemini）、工具调度、上下文压缩、MCP 与 Skill 能力，不依赖任何 `server/biz/**` 业务包；多 Bot 管理、会话队列、工作项、审批收件箱、工作区与外部渠道统一由 `server/biz/` 提供。
- **三个二进制各司其职，物理隔离零耦合**：
  - `ello-server` 承担控制面常驻守护进程和直连 SQLite 的本地运维命令；
  - `ello` 作为轻量独立 CLI（仅依赖 `cobra` 与 Go 标准库 `net/http`），为人工操作和外部 Agent 子进程提供 48 条无膨胀可执行子命令；
  - `ello-node` 作为无状态跨主机执行节点，零数据库与 Web 框架依赖，通过 HostBridge 协议就近执行远端主机上的终端、文件与进程操作。
- **单进程运行完整控制面，零外部中间件**：整个控制面跑在单个 `ello-server` Go 进程中，通过 `ncruces/go-sqlite3/gormlite`（`CGO_ENABLED=0`）显式分离 `WriterDB(1)` 与 `ReaderDB(4)` 管理本地 SQLite WAL 控制库，并用本地追加式 `.v4.jsonl` 文件保存会话正文，无需部署 Redis、Kafka 或独立消息队列。
- **宁可显式报失败，绝不自动重跑有副作用的操作**：崩溃时未拿到结果的工具调用、中断的审批请求、以及结果不明的外部渠道消息，恢复后统一标为失败或 `uncertain` 交由人工确认，杜绝重复发消息、重复改文件或重复扣费。
- **契约先于实现，全栈零漂移**：所有公开接口定义在顶层 `idl/public/*.proto`，一键生成 Go 强类型路由与 DTO、`docs/openapi.json`（154 条路径 / 201 个操作）、`cli/internal/api/` 客户端以及前端 `schema.d.ts`。

---

## 2. 系统全景与核心领域模型

### 2.1 Ello 整体系统架构图

```mermaid
flowchart TB
    subgraph Client["表现层：Web 与桌面端壳（client/）"]
        App["@ello/app\n(React 19 + React Compiler 1.0 + Vite 8 + TanStack Query 5)"]
        Contract["@ello/desktop-contract\n(跨进程 IPC 类型与契约)"]
        Desktop["@ello/desktop-electron\n(Electron 40 / WebContentsView / Token 与 CDP 代理 / 内置 ello-server 与 ello)"]
        Desktop --- Contract
        App --- Contract
    end

    subgraph CLI["独立命令行：ello（cli/ · 零 server/ 依赖）"]
        ElloCLI["ello CLI\n(Cobra + stdlib net/http · 48 条子命令 · Loopback HTTP / UDS)"]
    end

    subgraph Server["控制面守护进程：ello-server（server/）"]
        PublicHertz["公开 Hertz 服务\n(standard.NewTransporter · /v1/* 154 路径 · Global/Session SSE · WS)"]
        InternalHertz["本机 Internal Agent Bridge\n(/internal/v1/* · 127.0.0.1:0 或 0600 UDS · 单 Run 凭据)"]
        AppRoot["server/biz/app 组合根\n(构造器 DI · 优雅停机 · 凭据管理)"]
        Services["11 个领域服务（server/biz/service/）\n(auth / automation / bot / connector / harness / hostbridge / orchestrate / permission / session / workspace / workspacert)"]
        Harnesses["4 种执行引擎（biz/service/harness）\n(Native / Claude / Codex / Agy)"]
        AgentPkg["领域无关 Agent 工具箱（server/pkg/agent/）\n(loop / provider / tool / builtin 17 工具 / compaction / mcp / skill)"]
        DAL[("SQLite WAL 双池（server/biz/dal）\nWriterDB(1) + ReaderDB(4) · 43 张表 · goose · Outbox")]
        JSONL[("会话正文存储（biz/dal/journal）\n$ELLO_HOME/sessions/<session_id>.v4.jsonl")]
        Obs["结构化日志 + SecretRedactor + OpenTelemetry / Langfuse v4"]

        PublicHertz --> AppRoot
        InternalHertz --> AppRoot
        AppRoot --> Services
        Services --> Harnesses
        Harnesses -->|"回调依赖注入"| AgentPkg
        Services --> DAL
        Services --> JSONL
        AppRoot --> Obs
    end

    subgraph Node["无状态执行节点：ello-node（server/cmd/ello-node）"]
        NodeAgent["ello-node\n(零 SQLite / 零 Hertz / 零 biz/dal · PTY / Proc / Watcher)"]
    end

    subgraph External["外围集成与部署"]
        Channels["外部渠道\n(飞书长连接 / GitHub)"]
        Magpie["integrations/magpie\n(模型清单切换)"]
        Deploy["deploy/\n(Docker / Langfuse v4 / launchd / systemd)"]
    end

    Client -->|"HTTP / SSE / WS (Bearer Token)"| PublicHertz
    ElloCLI -->|"管理命令 (/v1/*)"| PublicHertz
    ElloCLI -.->|"Agent 原语 (/internal/v1/*)"| InternalHertz
    Harnesses -.->|"外部子进程调用 ello"| ElloCLI
    NodeAgent <-->|"HostBridge WS 隧道"| PublicHertz
    Channels <-->|"ConnectorAdapter / Outbox"| Services
    Magpie -.->|"models.json"| AppRoot
```

### 2.2 核心领域关系图（控制库 43 张表主干）

```mermaid
erDiagram
    bot_folders ||--o{ bots : "分组管理"
    bots ||--o{ bot_projects : "绑定项目"
    projects ||--o{ bot_projects : "关联 Bot"
    projects ||--o{ worktrees : "包含工作树"
    bots ||--o{ sessions : "拥有会话"
    projects ||--o{ sessions : "所属项目"
    worktrees ||--o{ sessions : "工作目录"
    sessions ||--o{ session_nodes : "消息节点"
    sessions ||--o{ session_harness_threads : "引擎线程位点"
    sessions ||--o{ runs : "执行轮次"
    bots ||--o{ runs : "执行主体"
    sessions ||--o{ inbox_items : "产生审批/待办"
    runs ||--o{ inbox_items : "触发审批"

    bots ||--o{ work_items : "创建/负责"
    projects ||--o{ work_items : "归属项目"
    work_items ||--o{ work_item_comments : "评论记录"
    work_items ||--o{ work_item_links : "外部关联"
    work_items ||--o{ item_dependencies : "依赖关系"

    sessions ||--o{ swarm_tasks : "派发源会话"
    swarm_tasks ||--o{ swarm_dispatches : "派发实例"
    swarm_tasks ||--o{ worktree_leases : "工作树租约"
    swarm_tasks ||--o{ verification_receipts : "校验凭证"

    bots ||--o{ workflows : "归属工作流"
    workflows ||--o{ workflow_runs : "运行历史"
    connectors ||--o{ connector_routes : "渠道路由"
    connectors ||--o{ outbox_items : "外发队列"
    paired_devices ||--o{ pairing_sessions : "设备配对"
```

> 全部 43 张 SQLite 表统一定义在嵌入式 SQL 建表脚本 `server/biz/dal/migrations/00001_init.sql` 中，由 `gorm/gen` 自动生成 `server/biz/dal/model/` 与 `server/biz/dal/query/` 强类型代码（详见 [控制面数据库 Schema 与 `goose` 管理](../backend/database-schema-and-migrations.md)）。

---

## 3. 模块职责与依赖边界

### 3.1 模块职责总表

| 模块 | 路径 | 核心职责 | 拥有状态 |
| --- | --- | --- | --- |
| 顶层契约 | `idl/{public,internal}/` | 11 份公开 Protobuf 与 4 份内部桥接 Protobuf，定义全部 HTTP 路径、请求/响应结构与枚举 | 接口契约定义 |
| 控制面装配 | `server/biz/app/` | 构造器 DI 装配、`ello-server` Cobra 命令、公开/内部 Hertz 实例、Token/身份管理与有序停机 | 进程级共享资源与生命周期 |
| 路由与协议绑定 | `server/biz/router/`、`biz/pack/`、`biz/middleware/`、`biz/handler/` | 11 域强类型 DI 路由、`StrictBinder` 严格解码、鉴权/网络边界/限流/幂等/OTel 中间件与 Realtime Hub | HTTP/SSE/WS 连接与鉴权上下文 |
| 领域服务层 | `server/biz/service/` | 11 个内聚业务域：`auth`、`automation`、`bot`、`connector`、`harness`、`hostbridge`、`orchestrate`、`permission`、`session`、`workspace`、`workspacert` | 领域业务规则与编排状态 |
| 数据访问层 | `server/biz/dal/` | `DBPair`（`WriterDB(1)` / `ReaderDB(4)`）、`WriteTx` 事务与 Outbox 广播、`goose` 嵌入式 Schema 与 JSONL v4 日志读写 | `ello.db` 持久化与 `.v4.jsonl` |
| Agent 工具箱 | `server/pkg/agent/` | 领域无关的 `loop`、`provider`、`tool`、`builtin`（17 工具）、`compaction`、`mcp`、`skill` 与内部安全护栏 | 单次运行内存状态 |
| 基础支撑包 | `server/pkg/` | `configs`、`constants`、`errno`（96 项错误码）、`eventbus`（含敏感信息脱敏）、`netguard`、`proc`、`pty`、`tracer`、`watcher` | 跨领域无业务基础设施 |
| 独立 CLI | `cli/` | 48 条用户与 Agent 可执行子命令、回环/UDS HTTP 客户端与 JSON/文本输出层 | 无持久化状态 |
| 无状态执行节点 | `server/cmd/ello-node/` | 跨主机设备配对、HostBridge WS 长连接、本地文件/进程/PTY/监听执行 | 本地节点配置文件 |
| Web 与桌面端 | `client/packages/{app,desktop-contract,desktop-electron}` | 多 Bot 工作台、流式对话、Mission Control、WebGL 终端、Diff 审查与 Electron 40 本机托管 | 本地 UI 偏好与视图状态 |

### 3.2 依赖方向与分层红线

- **控制面单向分层**：`server/biz/app` → `server/biz/router` → `server/biz/handler` → `server/biz/service` → `server/biz/dal` → `server/pkg`。
- **绝对模块隔离**（由 `.golangci.yml` `depguard` 与 `bash server/script/check_arch.sh` 自动阻断）：
  - `server/pkg/agent/**` 严禁 import `server/biz/**`；
  - `cli/go.mod` 严禁依赖 `github.com/LunaY77/ello/server`、Hertz、GORM 或 SQLite；
  - `server/cmd/ello-node/**` 严禁 import `server/biz/dal/**`、GORM、SQLite 或 Hertz；
  - `server/biz/handler/**` 严禁 import `server/biz/dal/**`，仅通过构造器注入的 Service 接口完成调用。
- **公开与内部完全隔离**：公开 Hertz 监听只挂载 10 个公开业务域 + `/healthz` + `/v1/events/cancel` + `/v1/ws`；`/internal/v1/*` 仅挂载在独立的本机 Internal Agent Bridge 监听器上，且 `docs/openapi.json` 严格保持 0 条 `/internal/` 路径。

---

## 4. 组合根装配与进程所有权

### 4.1 薄入口与 `server/biz/app` 组合根

`server/cmd/ello-server/main.go` 仅保留不足 25 行代码，直接把版本号和标准 I/O 交给 `app.NewCLI(...)` 执行。完整装配集中在 `server/biz/app/`：

1. 加载 YAML 配置与环境变量覆盖（`options.go`），初始化 `SecretRedactor`、OpenTelemetry / Langfuse v4 Tracer 与 `gopool.SetPanicHandler`；
2. 打开 `dal.DBPair`（自动执行 `goose` 嵌入式建表/升级并校验 `PRAGMA foreign_key_check`）；
3. 依次构造全部 11 个领域服务与 `realtime.Hub`，向 `DBPair.SetOnCommittedChange` 注册全局变更事件广播回调；
4. 启动前执行崩溃恢复（回收遗留子进程组、对账未结束的 Run 与 JSONL 记录），再并行拉起公开 Hertz 监听器与本机 Internal Agent Bridge 监听器，并在就绪后原子写入 `--ready-file`（供 Electron 与自动化脚本探测实际绑定端口）；
5. 收到 `SIGTERM` / `SIGINT` 后进入 `DrainState`，拒绝新写入、通知 WS 连接有序关闭、终止运行中的外部子进程并按逆序释放资源。

### 4.2 进程与文件保护

- 本地管理凭据 `api.token` 与服务端身份 `server_identity.json` 按最小权限（POSIX `0600` / Windows ACL）原子写入数据目录；
- 单个 `ello.db` 由 `WriterDB` 单连接（`MaxOpenConns=1` + `_txlock=immediate`）串行化写事务，并发查询走 4 连接只读池 `ReaderDB`（`query_only=1`）；
- 子进程生命周期由 `server/pkg/proc` 配合跨平台进程组（POSIX `PGID` / Windows Job Object）与租约回收机制托管。

---

## 5. 双存储模型与数据目录布局

### 5.1 控制库与会话正文分工

| 存储 | 物理位置与格式 | 保存内容 | 职责定位 |
| --- | --- | --- | --- |
| **控制面数据库** | `ello.db`（`ncruces/go-sqlite3/gormlite` WAL 双池，43 张表） | Bot、Bot 文件夹、项目/Worktree、会话索引与节点、Run 与队列、工作项、收件箱、Swarm、工作流、连接器与 Outbox、浏览器标签、设备配对、`change_events` 与系统设置 | 多 Bot 调度、路由、排队、审批、协作、工作区索引与增量事件流的权威数据源 |
| **会话正文存储** | `$ELLO_HOME/sessions/<session_id>.v4.jsonl`（追加式 JSONL v4）；外部 Harness 另附 `.raw.jsonl` | 会话创建、消息与工具调用 item、运行起止、压缩、裁剪、Rewind/Restore 与系统通知记录 | 对话正文、非破坏性回退历史、工具调用配对与崩溃对账的唯一正文存储 |

关键不变量：
- `DBPair.WriteTx` 在同一 `BEGIN IMMEDIATE` 事务内落库业务行并追加 `change_events` 行，提交后在写发布锁保护下按 `change_events.seq` 严格单调有序推送给 `realtime.Hub`，驱动 Global Delta SSE（`GET /v1/events/stream`）与补偿接口（`GET /v1/events/changes`）。
- 会话正文按单调递增 `seq` 追加写入，流式增量经内存 `SSEBus` 实时推送，不落盘；所有持久化时间统一使用 UTC RFC3339 格式。

### 5.2 运行数据目录布局（`$ELLO_HOME` / `--data-dir`）

```text
$ELLO_HOME/                                    # 默认 ~/.ello
├── ello.db                                    # 控制面 SQLite（WAL 模式，附 -wal/-shm）
├── api.token                                  # 本机管理 Bearer Token（0600 原子写入）
├── server_identity.json                       # 控制面实例唯一身份与配对标识
├── models.json                                # 模型清单配置（可供 Magpie 插件热更新）
├── skills/                                    # 用户级 Skill 目录
├── bots/
│   └── <bot_id>/
│       ├── SOUL.md                            # Bot 角色与长期设定
│       ├── MEMORY.md                          # Bot 长期记忆索引
│       ├── memory/                            # Bot 记忆主题文件与后台整理产物
│       └── workspace/                         # Bot 私有工作区目录
├── projects/
│   └── <project_id>/
│       └── memory/                            # 项目级持久记忆文件
├── sessions/
│   ├── <session_id>.v4.jsonl                  # 会话正文（追加式 JSONL v4）
│   └── <session_id>.raw.jsonl                 # 外部 Harness 原始输出流（按需生成）
└── traces/                                    # 本地文件追踪导出目录（可选）
```

---

## 6. 可靠性、并发防线与故障恢复

1. **显式写事务与并发护栏**：`DBPair.WriteTx` 严格禁止重入（防止 `WriterDB` 单连接自锁），超过 `slow_tx_warn_ms`（默认 `100ms`）自动输出慢事务告警；写接口结合 `idempotency_keys` 幂等键与记录级 `revision` 乐观锁，按引擎实施并发槽位限制（`agy<=2` / `claude<=2` / `codex<=3` / `native<=8`）。
2. **启动恢复与子进程回收**：控制面启动对外提供服务前自动扫描未完成 Run，核验遗留子进程身份与租约（`pkg/proc`）后精准回收整个进程组，防止 PID 复用误杀；为中断的 `run.started` 补写 `interrupted` 终态，为未完成工具调用补齐失败结果，**绝不自动重放外部副作用**。
3. **优雅停机**：进入 `DrainState` 后拒绝新写入（返回 `503`），向活跃 WS 广播关闭码并等待连接退出，停止调度器与连接器，最后关闭 `ReaderDB` 与 `WriterDB`。
4. **外发队列 `uncertain` 保护**：外部渠道消息先持久化到 `outbox_items` 再投递；结果不明或超时跨过幂等窗口时转入 `uncertain` 暂停自动重试，交由人工裁定。

---

## 7. 关键架构决策

1. **为什么使用 `ello` 独立 CLI + 本机 Internal Agent Bridge，而不是向外部 CLI 注入临时 MCP 配置**：给外部 Agent（Claude / Codex / Agy）改写本地 MCP 配置文件极易在多会话并发时互相污染，且难以按单次 Run 精确吊销权限。Ello 改为在控制面启动独立的本机 Internal Agent Bridge（默认 `127.0.0.1:0` 或 `0600` UDS），每次 Run 签发独立一次性 `ELLO_RUN_TOKEN`（Run 结束即吊销），仅注入最小环境变量集合；外部子进程直接运行无依赖的 `ello` 二进制配合内置 `SKILL.md` 和 Shell AST 安全规则调用记忆、提问、邮箱、工作项、Swarm 与浏览器能力。
2. **多 Bot 协作原子 Fencing**：多个 Bot 协作时，旧派发若在超时后延迟回写，可能覆盖新派发的有效结果。控制库通过 `swarm_tasks` 与 `swarm_dispatches` 追踪活跃派发，在写事务内校验 `dispatch_id == swarm_tasks.active_dispatch_id`，过期回写立即返回 `409 STALE_DISPATCH`；当 Bot 通过 `ello mail ask --wait` 等待同伴回复时先释放并发槽，回复到达后自动恢复执行。
3. **同一会话跨引擎增量同步**：`session_harness_threads` 按 `(session_id, harness_id)` 记录各引擎原生线程标识和已同步节点位点。用户在单会话内切换引擎再切回时，优先复用原线程并仅补发增量对话节点（自动剥离模型私有推理块）；目标引擎首次接入该会话时则生成结构化交接摘要并创建新线程。

---

## 8. 核心扩展点与默认实现

| 扩展点 / 端口 | 定义位置 | 默认实现 |
| --- | --- | --- |
| `provider.Provider` | `server/pkg/agent/provider` | `OpenAIProvider`（Chat & Responses）、`AnthropicProvider`、`GeminiProvider`、`ScriptedProvider`（测试） |
| `tool.Tool` / `tool.Gate` | `server/pkg/agent/tool` | `builtin.RegisterAll`（17 个内置工具）+ `biz/service/permission.Engine` |
| `mcp.Manager` / `skill.Loader` | `server/pkg/agent/{mcp,skill}` | 官方 `modelcontextprotocol/go-sdk`（stdio / HTTP）与 YAML Frontmatter Skill 加载器 |
| `harness.Adapter` | `server/biz/service/harness` | `NativeAdapter`、`ClaudeAdapter`、`CodexAdapter`、`AgyAdapter` |
| `connector.Adapter` | `server/biz/service/connector` | 飞书长连接适配器、GitHub 适配器 |
| `hostbridge.Transport` | `server/biz/service/hostbridge` | Electron 桌面宿主桥接、`ello-node` 远端无状态执行节点 |
| `watcher.Backend` | `server/pkg/watcher` | 跨平台 `fsnotify` + macOS 原生后端（含防抖与 Reparse Point 守卫） |
| `tracer.Exporter` | `server/pkg/tracer` | OpenTelemetry OTLP（兼容 Langfuse v4）、本地 JSONL 文件导出器 |

延伸阅读：[工程基础](engineering.md) · [Agent 循环与模型层](../kernel/agent-loop.md) · [控制面与服务架构](../backend/control-plane.md) · [前端与桌面端架构](../frontend/client-architecture.md) · [DESIGN.md](../../DESIGN.md)。
