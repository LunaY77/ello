# `ello-server` 控制面架构（Control Plane）

> **Agent 速查卡**
> - **源码入口**：`server/cmd/ello-server/`（`main.go`、`cli.go`、`telemetry.go`）、`server/biz/app/`（`inject.go`、`server.go`、`serve.go`、`domains.go`、`domains_extended.go`、`internal_bridge.go`、`shutdown.go`）、`server/biz/middleware/`、`server/biz/pack/pack.go`
> - **关键数据表 / API**：公开 HTTP/SSE 契约以 `docs/openapi.json`（**154 条路径 / 201 个操作 / 0 `/internal/` 路径**）为准；3 条 WebSocket 端点（`WS /v1/ws`、`WS /v1/terminals/:tid/ws`、`WS /v1/hosts/bridge`）及 `/v1/events/cancel` 挂载于公开 Hertz 实例，详见 [实时流与 WS 协议](./realtime-streaming-protocols.md)
> - **不可违反的边界**：全平台统一使用 Hertz `standard.NewTransporter`（Windows 禁用 `netpoll`）；公开监听绝不挂载 `/internal/v1/*`；所有写事务必须经 `dal.DBPair.WriteTx` 原子写入 `change_events` 并通过 `SetOnCommittedChange` 有序广播；停机时先置 `DrainState` 拒绝新写入（`503`），再原子关闭 WS、回收子进程并逆序释放资源
> - **专题索引**：[数据库与 Schema](./database-schema-and-migrations.md) · [实时流与 WS](./realtime-streaming-protocols.md) · [多 Bot、Swarm 与工作流](./bots-swarm-and-workflows.md) · [工作区与 PTY](./workspace-and-pty.md) · [多引擎执行协议](./harness-protocols.md) · [浏览器与宿主桥接](./browser-and-host-bridge.md) · [本机 Internal Agent Bridge](./internal-agent-bridge.md) · [权限与收件箱](./permissions-and-inbox.md) · [外部渠道连接器](./connectors.md)
> - **核心验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./biz/app/... ./tests/integration/...`

---

## 1. 薄入口与 `server/biz/app` 组合根装配

为避免数据库连接池、WebSocket 管理器、调度器与 HTTP 路由散落在全局 `init()` 中导致初始化失控或停机泄漏，`server/cmd/ello-server/main.go` 保持不足 30 行的薄入口，把版本信息和标准 I/O 直接交给 `app.NewCLI(...)`；整个进程对象的装配与生命周期全部集中在 **`server/biz/app/`**。

### 三层运行架构

| 架构层次 | 对应模块 | 核心职责 | 深入专题 |
| :--- | :--- | :--- | :--- |
| **入口与传输层** | 公开 Hertz 实例 + 本机 Internal Agent Bridge + `biz/middleware/` + `biz/pack/` | 承接前端与 `ello` CLI 的 `/v1/*`（154 条 OpenAPI 路径 + 3 条 WS + `/healthz` + `/v1/events/cancel`）以及外部 Agent 子进程的 36 条 `/internal/v1/*` 回呼；统一完成严格 JSON 绑定、鉴权、网络边界校验、请求体限制与幂等保护 | [实时流与 WS](./realtime-streaming-protocols.md)、[Internal Agent Bridge](./internal-agent-bridge.md) |
| **领域编排层** | `server/biz/router/*` + `server/biz/handler/*` + `server/biz/service/*` | 11 个强类型 DI 路由与 Handler（10 个公开域 + 1 个内部桥接域）配合 11 个领域服务：多 Bot 与文件夹、WorkItem、Swarm 与邮箱、Run 调度与 4 Harness 适配、权限 AST 引擎、收件箱、工作区 Git/文件/PTY、工作流与外部渠道 | [多 Bot 与工作流](./bots-swarm-and-workflows.md)、[多引擎执行协议](./harness-protocols.md)、[工作区与 PTY](./workspace-and-pty.md) |
| **基础设施层** | `server/biz/dal/` + `server/pkg/` | `DBPair`（`WriterDB(1)` + `ReaderDB(4)` SQLite WAL 双池）、`goose` 嵌入式 Schema、JSONL v4 会话日志、领域无关 `pkg/agent/`、`SecretRedactor`、`pkg/pty`、`pkg/watcher`、`pkg/proc` 与 OpenTelemetry / Langfuse v4 | [数据库与 Schema](./database-schema-and-migrations.md)、[配置与可观测性](../operations/config-errors-and-observability.md) |

### `ello-server` 子命令职责

`ello-server` 仅承载控制面守护进程与直连 SQLite 的本地运维命令（不含日常交互式 CLI 命令，日常交互统一由零依赖的独立 `ello` 二进制提供）：

- `ello-server serve`：启动公开 Hertz 监听（默认 `127.0.0.1:18421`，支持 `127.0.0.1:0` 动态端口与 `--ready-file` 就绪通知文件）及独立的本机 Internal Agent Bridge 监听；
- `ello-server db migrate`：直接对目标 SQLite 文件执行嵌入式 `goose` Schema 升级并校验 `PRAGMA foreign_key_check`；
- `ello-server devices list | revoke`：离线或本地直连数据库查看与吊销已配对设备；
- `ello-server telemetry export`：导出结构化可观测数据；
- `ello-server version`：打印编译期注入的版本号（支持全局 `--json` 输出）。

---

## 2. 启动流程与有序优雅停机

### 2.1 启动阶段与失败回滚

`app.New(...)` 与 `App.Serve(ctx)` 按确定顺序完成启动：
1. 读取 YAML 配置（`--config` / `ELLO_CONFIG`，默认回退内置开发配置）并应用 `--db`、`--data-dir`、`--addr` 等环境变量与命令行覆盖；
2. 注册全局 `gopool.SetPanicHandler`、初始化 `SecretRedactor` 与 OpenTelemetry 追踪导出器；
3. 加载或原子生成本地管理凭据 `api.token` 与实例身份 `server_identity.json`；
4. 打开 `dal.DBPair`，执行 `goose` 建表/升级及 `PRAGMA foreign_key_check`，校验外键完整；
5. 通过构造器注入依次组装 11 个领域服务与 `realtime.Hub`，向 `DBPair.SetOnCommittedChange` 注册全局 Outbox 事件广播回调并从 `change_events` 对齐最新 `seq`；
6. 启动前执行崩溃恢复（回收遗留子进程组租约、对账未结束的 Run 与 JSONL 会话日志），再同时拉起公开 Hertz 服务与本机 Internal Agent Bridge 服务，并在监听就绪后写入 `--ready-file`。

```mermaid
stateDiagram-v2
    [*] --> initializing
    initializing --> recovering : "配置加载 + DBPair 就绪 + 11 域构造器装配"
    recovering --> serving : "子进程租约回收 + Run/JSONL 对账 + 双监听就绪"
    initializing --> failed : "配置/建表/监听失败 -> 释放已建资源"
    serving --> draining : "收到 SIGTERM / SIGINT"
    draining --> stopped : "拒新写(503) -> 关 WS/SSE -> 停调度/PTY/连接器 -> 关 DBPair -> 刷 OTel"
    stopped --> [*]
```

### 2.2 无轮询优雅停机（`server/biz/app/shutdown.go`）

收到 `SIGTERM` / `SIGINT` 后，`App.Shutdown(ctx)` 按严格顺序执行清理：
1. **开启 `DrainState`**：写路径中间件立即拒绝新写请求（返回 `503 SERVICE_UNAVAILABLE`），避免停机期间继续产生脏状态；
2. **原子关闭全部 WebSocket 连接**：`wsShutdownTracker` 通过 `atomic.Bool` 拒绝新握手升级，调用 `Hub.CloseAllWS(1001, "Server shutting down")` 一次性下发关闭帧并直接等待 `sync.WaitGroup` / `ctx` 完成（零 `time.NewTicker` 轮询）；
3. **停止公开与内部 Hertz 服务器**：取消活跃 SSE 流，排空正在响应的请求；
4. **终止后台任务与外部子进程**：停止工作流调度器、外部渠道连接器、文件监听、HostBridge 通道与活跃 PTY/Harness 进程组（按进程组或 Windows Job Object 精准回收）；
5. **关闭数据库与刷盘遥测**：关闭 `ReaderDB` 与 `WriterDB`，最后 flush OpenTelemetry Span 导出器。

---

## 3. 中间件链路、严格绑定与 11 域 DI 路由

### 3.1 Hertz 公开中间件链（`server/biz/app/server.go`）

公开 Hertz 实例统一启用 `standard.NewTransporter`、`server.WithCustomBinder(pack.NewStrictBinder())` 与 `server.WithStreamBody(true)`，请求从外到内依次经过：

1. **`mw.RecoveryWithHook`**：捕获 Handler 异常，经 `SecretRedactor` 脱敏记录堆栈后向客户端返回安全 `500 INTERNAL_ERROR`；
2. **`mw.RequestID`**：透传或生成 `X-Request-ID`，自动剔除控制字符防止响应头注入；
3. **`mw.NewOTelTracing`**：解析与传播 W3C `traceparent` / `tracestate` 链路上下文；
4. **`mw.NetworkBoundary`**：基于 `pkg/netguard` 校验来源网络策略（默认仅回环，可按策略允许 Tailscale WhoIs 或公网访问）；
5. **`loopbackCORSMiddleware`**：处理本地开发跨域与 `Authorization` / `Idempotency-Key` / `Last-Event-ID` 等请求头放行；
6. **`mw.BodyLimit`**：执行全局默认请求体大小限制（默认 `10MB`，超限返回 `413 PAYLOAD_TOO_LARGE`），并为 `POST /v1/hosts/:host_id/artifacts` 挂载路由级大包覆写；
7. **路由级中间件（`RegisterProtected`）**：由生成路由按需挂载 `mw.Auth`（本地管理员 Token / 设备 Token / 一次性流票据）、`mw.RequireRole`、`DrainCheck` 与 `mw.Idempotency`。

### 3.2 `server/biz/pack/` 严格绑定

所有 Handler 统一通过 `pack.Bind(c, &req)`、`pack.BindPatch(c, &req)` 或 `pack.BindOptional(c, &req)` 绑定参数：
- 启用 `DisallowUnknownFields` 拒绝未声明字段，并校验 JSON 尾随字节；
- 禁止通过 JSON body 覆盖 path/query 参数；
- `pack.BindPatch` 返回 `pack.FieldSet`，让 PATCH 处理器能够精确区分“客户端未传字段”与“显式传 `null` 清空字段”；
- 所有绑定与校验错误统一归一为 `422 VALIDATION_ERROR`。

### 3.3 11 个强类型 DI 路由域（`server/biz/router/*`）

| 域分组 | 路由包 | 典型职责 |
| :--- | :--- | :--- |
| **认证与系统** | `auth` | `/v1/health`、`/v1/bootstrap`、设备配对与吊销、流票据签发、全局事件流与增量补偿、应用设置 |
| **Bot、收件箱与工作项** | `bot` | Bot CRUD 与项目授权、单层 `bot_folders`、记忆读写与整理、`inbox_items` 审批、`work_items` 树与依赖 |
| **会话与运行** | `session` | 会话创建/查询/归档、消息收发、排队与转向、压缩、Rewind/Restore、分叉/交接、用量统计与单会话 SSE |
| **执行引擎与技能** | `harness` | 4 种 Harness 状态与配额探测、多来源 Skill 扫描、可观测查询与评分 |
| **多 Bot 协作与工作流** | `orchestrate` | Swarm 任务派发/改派/评审/完成、Bot 邮箱消息、定时/事件工作流与一次性等待（`once_waits`） |
| **工作区与 Git** | `workspace` | 项目注册、Git Worktree 生命周期与休眠、Git 状态/Diff/Hunk 暂存/提交/PR 视图 |
| **工作区运行时** | `workspacert` | 路径沙箱文件读写（强 ETag）、ripgrep 检索、行级代码批注、PTY 终端管理、端口扫描与工作台控制 |
| **受管浏览器与自动化** | `automation` | 浏览器配置档、受管标签页、快照与操作批处理、页面批注与桌面自动化 |
| **宿主桥接** | `hostbridge` | 执行主机注册、状态查询、文件产物中转与 `WS /v1/hosts/bridge` 隧道 |
| **外部渠道** | `connector` | 连接器配置与启停、白名单与 Bot ACL、路由映射、Outbox 查询与飞书/GitHub 集成 |
| **本机内部桥接（独立监听）** | `agentbridge` | 36 条 `/internal/v1/*` 路由，仅绑定本机回环或 `0600` UDS，严禁暴露到公开端口与 OpenAPI |

---

## 4. 消息发送与实时同步主链路

```mermaid
sequenceDiagram
    participant Client as "前端 / ello CLI"
    participant Hertz as "公开 Hertz (/v1/*)"
    participant DB as "DBPair (WriterDB + Outbox)"
    participant Hub as "realtime.Hub & Session SSEBus"
    participant Sched as "Session Scheduler / Harness"

    Client->>Hertz: "POST /v1/auth/stream-ticket (Bearer)"
    Hertz-->>Client: "200 {ticket: 'stk_...' (30s 一次性)}"
    Client->>Hub: "GET /v1/events/stream?ticket=stk_... (Last-Event-ID)"
    Client->>Hub: "GET /v1/sessions/{sid}/stream"
    Client->>Hertz: "POST /v1/sessions/{sid}/messages (Idempotency-Key)"
    Hertz->>DB: "WriteTx (BEGIN IMMEDIATE) 落库并追加 change_events"
    DB-->>Hub: "SetOnCommittedChange 按 seq 严格有序推送"
    Hertz-->>Client: "202 Accepted (run_id / queue_id)"
    Hertz->>Sched: "调度目标 Harness 执行 Run"
    Sched-->>Hub: "Session SSE: run.state / text.delta / tool.* / approval.*"
    Hub-->>Client: "实时流式渲染（附 15s : ping 心跳）"
```

### 最小 `curl` 联调样例

```bash
export ELLO_URL="http://127.0.0.1:18421"
export ELLO_TOKEN="$(cat ~/.ello/api.token)"

# 1. 健康检查
curl -sS "$ELLO_URL/healthz"

# 2. 换取 30s 一次性流票据（避免主 Token 进入 SSE URL）
TICKET=$(curl -sS -X POST -H "Authorization: Bearer $ELLO_TOKEN" \
  "$ELLO_URL/v1/auth/stream-ticket" | jq -r '.ticket')

# 3. 订阅全局增量事件流（-N 禁用缓冲）
curl -sS -N "$ELLO_URL/v1/events/stream?ticket=$TICKET&after=0"
```
