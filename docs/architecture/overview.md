# 系统总览与宏观架构

本篇说明 Ello 的三二进制进程拓扑、本机服务发现协议、41 张表 SQLite WAL 控制库与 `.v4.jsonl` 轨迹日志的双存储分工、单一 `/v1/` 控制面四角色隔离模型，以及组合根启停与跨进程容错边界。核心实现位于 `server/cmd/`、`server/biz/`、`server/pkg/`、`cli/` 与 `client/packages/`。关联阅读：[工程规范与质量门禁](engineering.md) · [控制面架构](../backend/control-plane.md) · [Agent 执行循环](../kernel/agent-loop.md) · [启动托管、配对与多机节点](../features/01-startup-pairing-and-multihost.md)。

---

## 1. 工程问题与三二进制物理隔离

多 Agent 本地工作台在并发运行时会直接撞上四类系统级隐患：
1. **界面进程与后台任务同生共死**：如果将状态库与 Agent 运行时塞进桌面客户端进程，渲染层崩溃或窗口重载会直接掐断正在执行的编译、测试与长连接流；
2. **宿主机高权凭据向 Agent 子进程泄漏**：运行中的 Agent 需要调用平台能力（建工作树、发跨 Bot 邮件、更新工作项），但若拿到宿主机管理员令牌或篡改 `~/.claude`、`~/.codex` 全局配置，就会突破权限沙箱并污染用户本机环境；
3. **单机 SQLite 读写锁争用与大文本膨胀**：多路会话高频吐出数兆字节的工具输出与流式增量，全部写入关系表会迅速拖垮写事务延迟；
4. **崩溃重启误重放外部副作用**：守护进程断电或被强杀后，若在重启时自动重跑未闭合的 Shell 命令或外发消息，会导致重复改代码、重复发飞书通知或重复计费。

Ello 用 **「单一有状态控制面守护进程（`ello-server`） + 零服务端依赖命令行（`ello`） + 无状态远端节点（`ello-node`） + 薄图形客户端投影（Electron / Web / Android）」** 解决上述问题：

| 运行实体 | 模块与入口路径 | 状态与依赖边界 | 职责定位 |
| :--- | :--- | :--- | :--- |
| **`ello-server`** | `server/cmd/ello-server/`<br>`server/biz/` · `server/pkg/` | 唯一持有 `~/.ello/ello.db`（SQLite WAL）与 `sessions/*.v4.jsonl` 写权限的有状态内核 | 统一暴露 `/v1/*` 控制面、SSE/WS 实时流、四大执行引擎调度、三层权限引擎、Git Worktree 与外部连接器 |
| **`ello` CLI** | `cli/cmd/ello/`<br>（独立 `cli/go.mod`） | **零 `server/`、零 SQLite、零 Hertz、零模型 SDK 依赖**；仅依赖 `cobra`、`gojq` 与标准库 | 4 域 25 个一级入口 / 110 条可执行叶命令，冷启动 10–25ms，默认输出紧凑 JSON，同时服务宿主机终端与运行中 Agent 子进程 |
| **`ello-node`** | `server/cmd/ello-node/` | **零 SQLite、零 GORM、零 Hertz、零 `biz/dal`**（由 `archcheck` 传递闭包硬校验） | 部署在远端开发机或容器内的无状态执行代理，通过 `WS /v1/hosts/bridge`（JSON-RPC 2.0）承接跨机命令、PTY 与文件操作 |
| **Electron 40 / Web 客户端** | `client/packages/{app,desktop-contract,desktop-electron}/` | 渲染层零业务状态机、零后台重试循环、零明文 Token 落盘 | 托管发现或自启本机 `ello-server`（`--stage-electron` 仅打包 `ello-server` 与 `ello`，绝不打包 `ello-node`），消费 OpenAPI 与双通道 SSE 投影三层变焦工作台 |

---

## 2. 进程通信拓扑与本机服务发现

### 2.1 全系统进程拓扑图

```mermaid
flowchart TD
    subgraph ClientLayer["图形客户端表现层 (client/packages/)"]
        App["@ello/app · React 19.3 + Compiler 1.0 · 8 路由 / 14 Store / 二叉树分屏"]
        Contract["@ello/desktop-contract · 34 Invoke + 10 Event 强类型 IPC 契约"]
        Desktop["@ello/desktop-electron · Electron 40 主进程 / 托管自启 / 6-LRU 网页预览池 / CDP 租约"]
        Desktop --- Contract
        App --- Contract
    end

    subgraph Discovery["本机服务发现与凭据 ($ELLO_HOME 默认 ~/.ello)"]
        ServerJSON["run/server.json · {url, pid, started_at} · 0600 原子发布"]
        APIToken["api.token · 本机 local_admin 凭据 · 0600 / Windows SID DACL"]
    end

    subgraph CLILayer["独立 AX-First 命令行 (cli/go.mod)"]
        ElloCLI["ello CLI · 25 一级入口 / 110 叶命令 · 内嵌 openapi.json.gz & skills bundle"]
    end

    subgraph ControlPlane["有状态控制面守护进程 (ello-server)"]
        Hertz["单一 Hertz 监听器 · standard.NewTransporter · 默认 127.0.0.1:18421 · /v1/* 267 RPC + 5 运行时路由"]
        AppRoot["server/biz/app 组合根 · 显式构造函数 DI · DrainState · RunTokenStore"]
        Services["12 个领域服务包 (server/biz/service/) · auth / bot / session / harness / orchestrate / workspace 等"]
        Harnesses["4 大执行引擎适配 (biz/service/harness/) · native / claude / codex app-server / agy acp"]
        Kernel["领域无关 Agent 内核 (server/pkg/agent/) · loop / provider / tool / builtin 17 工具 / compaction / mcp / skill"]
        SQLite[("SQLite WAL 显式双池 (biz/dal/) · WriterDB=1 + ReaderDB=4 · 41 张表 · change_events Outbox")]
        Journal[("追加式轨迹日志 (biz/dal/journal/) · sessions/{sid}.v4.jsonl · ReadAt O(k)")]
        Obs["pkg/logger (Zap + 双 JSONL 轮转 + OTLP) · pkg/tracer (OTel / Langfuse) · SecretRedactor"]

        Hertz --> AppRoot
        AppRoot --> Services
        Services --> Harnesses
        Harnesses -->|"窄接口回调注入"| Kernel
        Services --> SQLite
        Services --> Journal
        AppRoot --> Obs
    end

    subgraph RemoteNode["无状态远程执行节点 (server/cmd/ello-node)"]
        NodeBin["ello-node · FS / Git / Proc / PTY 执行器"]
    end

    subgraph External["外部渠道与自动化生态"]
        Connectors["飞书长连接 / GitHub Webhook & ETag 轮询"]
        ExtSkills["外部独立技能进程 · ego-browser / cua-driver"]
    end

    ControlPlane -->|"监听就绪原子写入"| ServerJSON
    ControlPlane -->|"初始化或读取"| APIToken
    Desktop -->|"1. 读 server.json 验 PID 与 /healthz · 2. 未命中则拉起随包 ello-server"| ControlPlane
    Desktop <-->|"WS /v1/hosts/bridge (同屏网页预览 CDP 1.3)"| Hertz
    Desktop -->|"DesktopApiProxy 无 CORS Uint8Array 直传"| Hertz
    ElloCLI -->|"宿主机模式读 server.json + api.token"| Discovery
    ElloCLI -->|"HTTP / SSE / UDS (/v1/*)"| Hertz
    Harnesses -.->|"注入回环 ELLO_URL + 单次 ert_* ELLO_RUN_TOKEN"| ElloCLI
    Harnesses -.->|"按需调用外部自动化技能"| ExtSkills
    NodeBin <-->|"WS /v1/hosts/bridge (JSON-RPC 2.0)"| Hertz
    Connectors <-->|"Connector Service & Outbox"| Services
```

### 2.2 服务发现协议与托管自启不变量

`ello-server`、`ello` CLI 与 Electron 桌面主进程共享同一套目录与端口约定（交互细节见 [启动托管、配对与多机节点](../features/01-startup-pairing-and-multihost.md)）：

| 配置项 | 默认值 | 覆盖优先级 | 安全与并发约束 |
| :--- | :--- | :--- | :--- |
| **数据根目录** | **`~/.ello`** | `--data-dir` > `ELLO_DATA_DIR` > `ELLO_HOME` > `~/.ello` | 所有凭据与日志经 `server/pkg/safefs`（Go 1.25 `os.OpenRoot`）校验祖先链无符号链接与 Windows NTFS Junction |
| **监听地址** | **`127.0.0.1:18421`** | `--addr` > `ELLO_SERVER_ADDR` > YAML `server.addr` > `127.0.0.1:18421` | 支持 `127.0.0.1:0` 动态分配空闲端口供多 Worktree 并行联调；默认 `--refuse-public=true` 阻断裸绑公网网卡 |
| **服务发现文件** | **`~/.ello/run/server.json`** | 随数据目录自动派生 | 端口探活通过后经 `safefs.ReplaceFileAtomic` 以 `0600` 写入 `{"url","pid","started_at"}`；停机时核对 `pid == os.Getpid()` 后删除 |
| **本机管理员凭据** | **`~/.ello/api.token`** | `--token` > `ELLO_API_TOKEN` > `~/.ello/api.token` | 32 字节密码学随机串，Unix `0600` / Windows 当前用户 SID DACL；桌面主进程按文件六元组缓存并在主进程代签请求头，永不将明文暴露给渲染器 |

Electron 40 主进程（`ManagedElloServerSupervisor`）的托管启动顺序严格遵循两条防孤儿进程不变量：
1. **先复用后拉起**：启动时先校验 `$ELLO_HOME/run/server.json`（常规非软链文件、`<= 64 KiB`、PID 存活且 `GET <url>/healthz` 在 `1,500ms` 内返回 `200`）；命中即以 `external` 模式直连复用（天然支持开发者手工在非 `18421` 动态端口启动的实例），未命中才捕获 POSIX 登录 Shell `PATH` 拉起随包 `ello-server serve --ready-file <tmp>`（`15,000ms` 就绪预算）。
2. **`before-quit` 前置注册与停机时序包络**：主进程在调用 `ensureStarted()` **之前**即注册退出回收钩子，杜绝启动窗口期退出留下孤儿守护进程；退出时给予 `ello-server` **`6,500ms`** 回收窗口，严格大于服务端 Hertz `5,000ms` 优雅排空上限，确保 SQLite WAL Checkpoint 与 `run/server.json` 清理完整执行。

---

## 3. 双存储分工：41 张表 SQLite WAL 与 `.v4.jsonl` 轨迹日志

将高频追加的会话正文与强事务一致的控制元数据拆入两套物理存储，是 Ello 单机零外部中间件仍能保持高吞吐与低锁争用的核心设计：

| 存储层 | 物理载体与访问模型 | 存储内容 | 核心不变量 |
| :--- | :--- | :--- | :--- |
| **SQLite 控制库** | `$ELLO_HOME/ello.db`<br>纯 Go `ncruces/go-sqlite3/gormlite`（`CGO_ENABLED=0`），单份规范迁移 **`00001_init.sql`**，精确 **41 张表**（11 个业务域，32 种前缀 ULID） | Bot 与文件夹、项目/Worktree、会话头指针与 `session_nodes` 偏移索引、单活 `runs` 与排队队列、扁平 `work_items`（6 态）与评论/链接/协办共享、统一审批 `inbox_items`、委派任务/派发/工作树租约、点对点 `bot_messages`、持久化 `event_waits`、自动化规则与运行记录、连接器/审计/Outbox、网页预览配置档/标签、GitHub 快照、设备配对、`change_events`、`idempotency_keys`、`app_settings` | 物理分离 `WriterDB`（`MaxOpenConns=1` + `_txlock=immediate`）与 `ReaderDB`（`MaxOpenConns=4` + `query_only=1`）；所有写操作经非重入 `WriteTx` 在同一事务内落盘业务行与 `change_events`，提交后在 `writePublishMu` 锁内按 `seq` 严格单调广播至 `GlobalEventBus`（详见 [数据库结构与双池机制](../backend/database-schema-and-migrations.md)） |
| **会话轨迹日志** | `$ELLO_HOME/sessions/<session_id>.v4.jsonl`<br>（`0600` 追加式单行紧凑 JSON；外部 CLI 原始帧按需另存 `.raw.jsonl`） | `v=4` 固定信封，覆盖 **10 种 `kind`**（`session.created`、`item`、`run.started`、`run.ended`、`compaction`、`prune`、`session.updated`、`system.notice`、`rewind.applied`、`rewind.restored`），单条上限 `32 MiB` | 先完成 `.v4.jsonl` 追加与 `fsync`，再提交 SQLite `session_nodes.(byte_offset, byte_length)`；读取走 `(*os.File).ReadAt` 实现 **O(k)** 免锁随机读取；已落盘行永不原地改写，`Rewind/Restore` 仅切换 DAG 活跃分支指针（详见 [轨迹日志与上下文压缩](../kernel/journal-and-compaction.md)） |

### `$ELLO_HOME`（默认 `~/.ello`）运行时目录结构

```text
~/.ello/
├── ello.db                          # SQLite WAL 控制库（运行期伴生 ello.db-wal / ello.db-shm，41 张表）
├── api.token                        # 本机 local_admin Bearer 凭据（0600 / Windows SID DACL）
├── connector.key                    # 连接器密钥库本地 AES-256-GCM 主密钥（0600）
├── server_identity.json             # 控制面实例 Ed25519 身份密钥对（0600）
├── models.json                      # 原生引擎模型清单（支持热重载与 Magpie 插件同步）
├── run/
│   ├── server.json                  # 活跃守护进程发现文件（{url, pid, started_at}，0600）
│   └── acp-sessions/                # 长驻 agy acp 进程按会话隔离的 0600 临时运行凭据文件
├── logs/
│   ├── ello-server.jsonl            # Zap + Lumberjack 全量结构化日志（默认 INFO+，20 MiB × 5 gzip）
│   └── ello-error.jsonl             # ERROR+ 独立错误日志（默认 10 MiB × 3 gzip，供 ello logs --errors 检索）
├── skills/
│   ├── ello/SKILL.md                # 启动期幂等物化的官方 CLI 极简存根（引导按需调用 ello skills get ello）
│   ├── ello-help/SKILL.md           # 启动期幂等物化的排障技能存根
│   └── <user-skill>/SKILL.md        # 用户个人级自定义技能
├── skill-backups/                   # ello skills install/update --force 覆盖前的原子时间戳备份
├── bots/<bot_id>/
│   ├── SOUL.md                      # Bot 人设与准则（16-hex SHA-256 soul_revision 乐观锁）
│   ├── MEMORY.md                    # 自动维护的第一层记忆索引
│   ├── AGENTS.md / CLAUDE.md        # SyncBotHomeGuidance 托管生成的平台协作指引（绝不覆盖 SOUL/MEMORY）
│   ├── memory/<topic>.md            # 第二层主题记忆文件（12-hex revision 乐观锁）
│   ├── snapshots/                   # 记忆整理回滚快照（默认保留 14 份）
│   ├── skills/                      # Bot 专属技能目录
│   └── workspace/                   # 免 Git 任务的 Bot 私有工作目录（映射 botws_<bot_id> 只读虚拟文件根）
├── items/<item_id>/
│   └── artifacts/                   # 扁平工作项共享产物目录（映射 item_<item_id> 只读虚拟文件根）
├── projects/<project_id>/
│   └── memory/<topic>.md            # 跨 Bot 共享的项目级主题记忆
├── worktrees/<project_slug>/<name>/ # 受管创建的隔离 Git Worktree（支持受控本地 .html 预览）
├── sessions/
│   ├── <session_id>.v4.jsonl        # 追加式 DAG 会话正文（os.OpenRoot 隔离，0600）
│   ├── <session_id>.raw.jsonl       # 外部 CLI 原始协议帧审计流（按需生成）
│   └── <session_id>/scratch/        # 会话临时草稿目录（映射 scratch_<sid> 只读虚拟文件根）
└── traces/                          # 本地按 UTC 日轮转的 OTel Span JSONL 文件（telemetry.exporter=file|both）
```

---

## 4. 单一 `/v1/` 控制面、四角色 RBAC 与模块分层

### 4.1 单一 `/v1/` 契约与四角色权限模型

控制面不设第二个内部 HTTP 监听端口，全部能力收敛在单一 Hertz 监听器上：
- **公开 OpenAPI 契约**：由 `idl/public/` 下 **12 个 `.proto` 文件**（10 个业务 Service + `auth_options.proto` + `base.proto`）生成 `docs/openapi.json`（OpenAPI `3.0.3`），精确包含 **214 条路径 / 267 个操作 / 534 个 Schema**（**0 条 `/internal/` 路径**），外加 **5 条非 OpenAPI 运行时路由**（`GET /healthz`、`POST /v1/events/cancel`、`GET /v1/ws`、`GET /v1/hosts/bridge`、`GET /v1/terminals/:tid/ws`）。
- **三类 Bearer 凭据映射四个规范角色与 29 个具名 Scope（含全权 `"*"` 共 30 个）**：
  1. **`local_admin`**：持本机 `~/.ello/api.token`，拥有通配 Scope `"*"`，可调用 256 个受保护 RPC；
  2. **`ui_client`**（线协议兼容别名 `remote_mobile`）：持配对设备令牌 `ello_dev_*`，默认拥有 `api:read` + `api:write`（隐式展开 25 项控制面读写与协作 Scope，不含 `host:*`），可调用 255 个 RPC；
  3. **`execution_node`**（线协议兼容别名 `remote_node`）：持节点配对令牌 `ello_dev_*`，仅授 `host:bridge` + `host:artifact_upload`，仅可调用 3 个宿主桥接相关 RPC 与 `WS /v1/hosts/bridge`；
  4. **`agent_run`**：持 `RunTokenStore` 按次内存签发的 `ert_*` 令牌（默认 TTL `6h`，Run 结束立即吊销），**强制校验传输层 `c.RemoteAddr()` 为物理回环（`127.0.0.1` / `::1`）或 UDS**，授予 25 项最小权限 Scope，可调用 **100 个**业务与协作 RPC；误调宿主机管理接口时精确返回 **`403 auth.host_token_required`**。

### 4.2 全栈单向分层与前端薄投影边界

- **Go 后端单向依赖链**：`biz/app`（组合根）→ `biz/router`（10 个生成式 DI 路由包）→ `biz/handler`（薄绑定层，仅经 `biz/pack` 绑定 `biz/model` Proto DTO）→ `biz/service`（12 个业务域及子包）→ `biz/dal`（双池与 `gorm/gen`）→ `pkg/`（16 个通用基础包）。`server/pkg/agent/` 保持零业务依赖（`depguard` 硬拦截任何 `server/biz/**` 导入）。
- **前端与桌面端薄投影（`client/`）**：
  - `@ello/app` 注册 **8 条路由**：`/`（`LiveAllBotsCanvas` 所有 Bot 画布）、`/b/:botId`（**4 页签** `LiveBotOverviewPage`：`chats | items | memory | about`，内嵌 `LiveBotConfigView`）、`/s/:sessionId`（`SessionWorkbench` + `workbench-layout.ts` 单一二叉树分屏引擎，最多 4 窗格）、`/new`、`/mission-control`、`/automations`、`/connectors` 与 `/settings/:tab?`（**8 个活跃侧栏分区** + 5 个兼容路由别名）；状态由每主机独立 `QueryClient` 与 **14 个 Zustand Store**（`src/store/` 8 个全局 Store + 6 个局部 Store）管理。
  - `@ello/desktop-electron` 内置 `WebContentsViewPool`（6-LRU 后台保活、四边对齐取整 DIP 缩放、`250ms` JPEG85 遮挡冻结帧、`allowedLocalRoot` 本地 `.html` 双层 `webRequest` 围栏与 `ElectronDebuggerLease` CDP 1.3 引用计数租约），专注轻量同屏网页预览、人工接力（`control_epoch`）与受控页面交互；重型跨站点通用 Browser Use 与宿主机 GUI Computer Use 统一交由外部独立 `ego-browser` 与 `cua-driver` Skill 执行，不在控制面内核重复维护重型自动化驱动。

---

## 5. 组合根启动、崩溃恢复与优雅停机序列

`server/cmd/ello-server/`（`main.go <= 120` 行）初始化结构化日志 `pkg/logger` 后进入 `server/biz/app/`，按严格顺序完成启动恢复与有界排空停机（详见 [控制面架构](../backend/control-plane.md)）：

```mermaid
sequenceDiagram
    autonumber
    participant Main as cmd/ello-server
    participant Log as pkg/logger (Zap + OTLP)
    participant App as biz/app (组合根)
    participant DB as dal.DBPair (SQLite WAL 41 表)
    participant Sched as session/scheduler
    participant Hertz as 单一 /v1/ Hertz (:18421)

    Main->>Main: 解析 YAML + Env + CLI Flags 并执行 Config.Validate()
    Main->>Log: initServeLogger 挂载双 JSONL 轮转 + OTLP + slog/Hertz 适配 + SecretRegistry
    Main->>App: app.New(ctx, opts) 初始化 gopool PanicHandler 与 OTel Tracer
    App->>App: safefs 原子加载或签发 api.token / connector.key / server_identity.json
    App->>DB: 打开 WriterDB(1) + ReaderDB(4) (挂载 NewGormLogger) -> goose 00001_init.sql -> VerifyForeignKeys
    App->>App: 构造 12 域 Service + 10 域 DI Router + SetOnCommittedChange + EnsureBundledSkills
    App->>Sched: RecoverOnStartup() 未完结 Run 标 interrupted、恢复可重试委派与空闲队列 (零副作用重放)
    App->>Hertz: 启动 standard.NewTransporter 监听并完成本地 Dial 探活
    App->>App: 原子发布 ~/.ello/run/server.json 与 --ready-file
    Note over App,Hertz: 正常运行期（承接宿主机/桌面端/配对设备与本机回环 ert_* Agent Run 请求）
    Main->>App: 收到 SIGINT / SIGTERM -> 启动 5s 有界 Shutdown
    App->>App: 1. DrainState.SetDraining(true) 新写请求立即返回 503 common.service_unavailable
    App->>Hertz: 2. 取消全部 SSE 流，三路 WS 网关一次性广播 1001 Going Away 并 WaitGroup 等待
    App->>Sched: 3. 核验 PID 清理 run/server.json，停止自动化/连接器/Watcher，按 TreeGuard 回收子进程树并清空 RunTokenStore
    App->>DB: 4. 关闭 ReaderDB / WriterDB 并刷出 OTel Tracer Spans
    Main->>Log: 5. logger.Shutdown(3s) 刷出 OTLP 日志批次并关闭轮转文件句柄
```

---

## 6. 关键工程取舍

1. **单一 `/v1/` 监听器 + 回环 `ert_*` 令牌 + 独立 `ello` CLI，对比向外部 CLI 注入临时 MCP 配置或维护双 HTTP 端口**：
   - **备选路线**：在启动 `claude` / `codex` 时动态改写用户 `~/.claude` 或 `~/.codex` 挂载平台 MCP Server，或额外监听一个无鉴权内部 HTTP 端口供子进程调用。
   - **当前取舍**：改写宿主机全局配置文件在并发会话异常退出时极易损坏用户个人配置，无鉴权内部端口则存在同机 SSRF 提权风险。Ello 统一复用单一 `/v1/` 端口，通过 Protobuf `(ello.auth.route_auth)` 声明式策略、传输层 `c.RemoteAddr()` 回环硬校验与按 Run 内存签发即毁的 `ert_*` 令牌隔离权限，并由零依赖 `ello` CLI 提供 `10–25ms` 冷启动命令与内嵌离线 `ello skills get` 手册。代价是每个公开给 Agent 的 RPC 都必须在 IDL 显式标注 `agent_run` 角色与归属校验，换来了宿主机零配置污染与编译期可验证的权限边界。
2. **SQLite WAL 显式双池（41 表）+ `.v4.jsonl` 偏移索引双存储，对比全量入库 SQLite 或引入外部 PostgreSQL/Redis**：
   - **备选路线**：把所有对话消息与工具大输出存入 SQLite `TEXT` 列，或强制用户本机安装 Docker 运行 PostgreSQL + Redis。
   - **当前取舍**：外部数据库破坏桌面应用开箱即用体验；而将数兆工具输出塞进 SQLite 会导致 B-Tree 页分裂并阻塞单写事务。将正文剥离到 `os.OpenRoot` 保护的 `.v4.jsonl`，SQLite `session_nodes` 仅存几十字节的 `(byte_offset, byte_length)`，使写事务恒定保持在毫秒级，同时用 `ReadAt` 获得 O(k) 分页与非破坏性 DAG `Rewind` 能力。代价是需要维护「先 `fsync` JSONL、再提交 SQLite 索引」的跨存储写入序不变量。
3. **独立常驻 `ello-server` + 薄客户端投影，对比将状态库与引擎管理直接写进 Electron 主进程**：
   - **备选路线**：直接在 Electron Node.js 主进程中用 `better-sqlite3` 管理会话与子进程。
   - **当前取舍**：独立 Go 守护进程让桌面 GUI、无头服务器 Docker 部署、宿主机 `ello` CLI 与移动端配对共享同一套状态内核；Electron 窗口刷新、升级或关闭时后台长耗时 Agent Run 与定时自动化仍可继续平稳执行，且完全免去 Electron 原生 C++ 模块跨平台编译负担。代价是桌面启动需多维护一套 `run/server.json` 发现与 `DesktopApiProxy` IPC 二进制桥接。
4. **扁平 `work_items` + 命名 Bot 委派单写围栏（`active_dispatch_id`），对比多层父子工作项树与硬阻塞依赖 DAG**：
   - **备选路线**：在数据库层维护多层工作项父子树、跨任务双向阻塞依赖表与平台级匿名临时 Worker。
   - **当前取舍**：深层树状工作项与硬阻塞 DAG 容易让 Agent 陷入繁琐的建单解锁仪式，一旦某个前置子项漏标状态就会卡死整条流水线。Ello 坚持「一切皆命名 Bot + 严格扁平 `work_items`（6 态）」，跨 Bot 并行协作通过 `delegation_tasks.active_dispatch_id` 单写围栏防止超时改派后的旧会话脏写覆盖，并用同一事务提前结算的 `event_waits` 处理异步唤醒，以极简数据模型支撑灵活的跨 Bot 协同。
