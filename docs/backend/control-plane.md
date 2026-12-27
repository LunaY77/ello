# 控制面装配、中间件链与单一 `/v1/` 路由架构

本篇详述守护进程 `ello-server` 的极薄入口、`server/biz/app/` 显式构造函数 DI 组合根、无轮询 `DrainState` 优雅停机、Hertz 中间件链精确执行序、`server/biz/pack/` 反走私严格参数绑定，以及 10 个生成式业务 Service（214 条路径 / 267 个操作 + 5 条运行时路由）与四角色 29 个具名 Scope（含 `"*"` 共 30 个）的权限隔离模型。核心代码位于 `server/cmd/ello-server/`、`server/biz/{app,router,handler,middleware,pack}/` 与 `idl/public/`。关联阅读：[系统总览](../architecture/overview.md) · [数据库结构与双池机制](database-schema-and-migrations.md) · [实时流与 WebSocket 协议](realtime-streaming-protocols.md) · [AX-First CLI 与技能分发架构](cli-ax-and-skills-architecture.md)。

---

## 1. `cmd/ello-server` 薄入口与 `biz/app` 显式构造函数 DI

包级 `init()` 隐式初始化与全局可变 Handler 单例会导致并行单测状态串扰、错误吞没以及停机资源释放顺序失控。`ello-server` 严格拆分为极薄命令入口与唯一对象装配根：

- **`server/cmd/ello-server/`（薄 Cobra 入口，`main.go <= 120` 行）**：
  - `main.go` 受到 `archcheck` 的 `max-main-lines` 规则硬卡 `<= 120` 行，仅传递构建版本号与标准流至 `cli.go`；
  - 仅在 `ello-server serve` 守护模式下调用 `initServeLogger` 挂载双文件轮转与 OTLP 导出；其余离线直连 SQLite 的短命令故意跳过守护进程日志文件句柄，防止与在线运行的 `ello-server` 争抢日志轮转锁：

| `ello-server` 子命令 | 运行形态 | 核心职责 |
| :--- | :--- | :--- |
| `ello-server serve` | 常驻控制面守护进程 | 启动单一 `/v1/` Hertz 监听器（默认 `127.0.0.1:18421`），支持 `--data-dir`、`--config`、`--db`、`--addr`、`--token`、`--pairing-endpoint`、`--ready-file`、`--allow-public` / `--refuse-public` |
| `ello-server db migrate` | 离线直连 SQLite | 对指定库运行内嵌 `goose/v3` 迁移（`00001_init.sql`）并执行 `PRAGMA foreign_key_check`，支持 `--json` |
| `ello-server devices list \| revoke` | 离线直连 SQLite | 在守护进程未运行或应急排障时直接读写 `paired_devices` 表查询或吊销配对设备 |
| `ello-server telemetry export` | 离线只读导出 | 按 `--since` / `--until` 窗口导出脱敏后的运行耗时、Token 用量、费用估算与评分（`json \| jsonl \| csv`） |
| `ello-server version` | 纯内存元数据 | 输出二进制构建版本（支持 `--json`） |

- **`server/biz/app/`（唯一显式构造函数 DI 组合根）**：
  - `app.New(ctx, opts)` 按拓扑依赖顺序显式构造：配置校验 → `safefs` 原子加载或生成 `0600` 密钥（`api.token`、`connector.key`、`server_identity.json`） → `dal.DBPair` 双连接池与 `goose/v3` 迁移 → `RunTokenStore` 与 `SecretRedactor` → 12 个业务域 Service → 10 个生成式 DI Handler → 单一 `*server.Hertz` 实例；
  - 跨业务域联动（如自动化触发会话调度、阻塞提问通过 `SlotReleaser` 临时让出并发槽、设备吊销跨通道 `4401` 踢线）全部在 `biz/app/` 以窄接口适配器拼接，彻底消除业务包环形导入。

---

## 2. 启动恢复与无轮询 `DrainState` 优雅停机

单进程内同时托管活跃 SQLite WAL 写事务、多路 SSE/WebSocket 长连接、真 PTY 终端与外部 CLI 子进程树时，停机顺序一旦颠倒就会留下孤儿进程或锁死连接。`App.Serve` 与 `App.Shutdown` 采用全事件驱动的排空状态机（全链路零 `time.Ticker` 轮询）：

```mermaid
stateDiagram-v2
    [*] --> Initializing: app.New(ctx, opts)
    Initializing --> Recovering: 配置校验 + 0600 凭据就绪 + DBPair 41 表迁移 + 12 域 DI 装配
    Initializing --> InitFailed: 校验失败 / 外键异常 / 监听冲突 -> 逆序关闭已开句柄

    Recovering --> Listening: EnsureBundledSkills + RecoverOnStartup() 对齐遗留 Run 与队列
    Listening --> Serving: 本地 Dial 探活通过 -> safefs 原子写入 ~/.ello/run/server.json 与 --ready-file

    Serving --> Draining: 捕获 SIGINT / SIGTERM (启动 5s 有界停机预算)
    Draining --> ClosingStreams: 1. DrainState.SetDraining(true) 拒绝新写请求 (503 common.service_unavailable)
    ClosingStreams --> ReclaimingProcs: 2. 关闭 SSE 流 + wsShutdownTracker 原子拦新握手并单次发 1001 帧等待 WaitGroup
    ReclaimingProcs --> FlushingStorage: 3. 核对 PID 删 run/server.json + 停自动化/连接器/PTY + TreeGuard 回收子进程树 + 清空 RunTokenStore
    FlushingStorage --> Stopped: 4. 关闭 ReaderDB / WriterDB + 刷出 OTel Spans 与 Zap OTLP 日志批次
    Stopped --> [*]
```

四条停机并发不变量：
1. **写流量前置挡板（`DrainState`）**：进入停机的第一动作是原子置位 `Drain.SetDraining(true)`；所有写路由与带 `drain_guard: true` 的公开写端点立即拦截新请求并返回 `503 common.service_unavailable`，保证排空期间不再派生新子进程或新写事务。
2. **零轮询 WebSocket 排空（`wsShutdownTracker`）**：置位 `atomic.Bool` 同步拦截新升级握手（含鉴权中途连接，直接回 `1001 Going Away`），在内部互斥锁外单次广播 `1001` 关闭帧，随后直接等待 `sync.WaitGroup` 归零或 `5s` 停机 `ctx` 到期。
3. **PID 校验防误删发现文件**：`cleanupServerDiscoveryFile` 在 `os.OpenRoot` 内读取 `run/server.json`，仅当记录的 `pid == os.Getpid()` 时才执行删除，防止重启交接窗口误删新实例刚写下的发现文件。
4. **`sync.Once` 幂等兜底**：无论正常信号停机还是启动期中途报错回滚，`cleanupResources` 保证进程树（POSIX `PGID` / Windows Job Object）、UDS 套接字与数据库连接池严格释放一次。

---

## 3. Hertz 中间件链执行序、四角色鉴权与 29 个具名 Scope（含 `"*"` 共 30 个）

单一 `*server.Hertz` 引擎全平台固定使用 **`standard.NewTransporter`**（禁用 Windows 不兼容的 `netpoll`），开启 `WithStreamBody(true)`、`WithHandleMethodNotAllowed(true)` 与 `WithCustomBinder(pack.NewStrictBinder())`，并将 `NoRoute`（`404 common.not_found`）与 `NoMethod`（`405 common.method_not_allowed`）统一接入扁平 RFC 9457 JSON 输出。

### 3.1 请求穿过中间件链的精确顺序

从 TCP 进站到响应写回，每条 HTTP / SSE / WS 请求严格按以下顺序穿过全局中间件与 `middleware.BuildRouteMiddleware` 生成的路由级安全链：

```mermaid
flowchart LR
    In["入站请求"] --> M1["1. RequestID · 净化控制字符并回写 X-Request-ID"]
    M1 --> M2["2. NewOTelTracing · 提取或创建 W3C traceparent Span"]
    M2 --> M3["3. TraceID · 向全部 2xx-5xx 响应头写 X-Trace-ID (不改 2xx Body)"]
    M3 --> M4["4. RecoveryWithHook · 捕获 Panic 经 SecretRedactor 脱敏转 500"]
    M4 --> M5["5. loopbackCORS & 全局 BodyLimit (默认 10MiB / 兜底 25MiB · 产物 50MiB)"]
    M5 --> M6["6. Auth (+ DrainCheck / StreamChannel) · 三类凭据解析四角色"]
    M6 --> M7["7. RequireRole & RequireScope · 4 角色 + 29 具名 Scope 权限校验"]
    M7 --> M8["8. 共享 Idempotency & 路由级 BodyLimit (如 Webhook 1MiB)"]
    M8 --> H["9. DI Handler (pack.StrictBinder) -> 异常统一进 middleware.WriteError"]
```

### 3.2 三类凭据、四个规范角色与 29 个具名 Scope（含 `"*"` 共 30 个）

`compositeTokenVerifier` 将三类 Bearer 凭据（及 `30s` 单次流票据 `?ticket=stk_*`）统一解析为 **4 个规范角色**（宿主机与人类图形界面侧统一由 `local_admin` 与 `ui_client` 表达）：

| 凭据形态 | 规范角色常量（`Role`） | 存储与传输校验 | 授予的 Scope 范围 | 可调 RPC 数 |
| :--- | :--- | :--- | :--- | :---: |
| `~/.ello/api.token` | **`local_admin`** | Unix `0600` / Windows SID DACL，`safefs` 防软链/Junction，常量时间比对 | 通配全权 `"*"` | **256** / 267 |
| `ello_dev_<id>_<secret>` | **`ui_client`**<br>（兼容别名 `remote_mobile`） | SQLite `paired_devices` 存 `HMAC(ServerPepper, secret)`；防复活吊销缓存 + 毫秒级 `4401` 踢线 | 默认 `api:read`（隐含 13 项域读 Scope）+ `api:write`（隐含 12 项域写与协作 Scope，不含 `host:*`） | **255** / 267 |
| `ello_dev_<id>_<secret>` | **`execution_node`**<br>（兼容别名 `remote_node`） | 同上配对设备体系，按配对会话签发角色锁定 | `host:bridge`、`host:artifact_upload` | **3** / 267<br>（另连 `WS /v1/hosts/bridge`） |
| `ert_<base64url>`<br>（`ELLO_RUN_TOKEN`） | **`agent_run`** | 内存 `RunTokenStore` 按 Run 签发 SHA-256 摘要（TTL `6h`，退出即毁）；**强制校验 `c.RemoteAddr()` 为物理回环 `127.0.0.1`/`::1` 或 UDS**（无视 `X-Forwarded-For`） | `DefaultAgentRunScopes()` **25 项最小权限**（见下表），绑定不可变 `AgentScope` 并强校验 6 个 `X-Ello-*` 头不得越权伪造 | **100** / 267 |

**全量 29 个具名 Scope 体系（含全权通配 `"*"` 共 30 个常量）**：
- **聚合 Scope（2 项，另有全权通配 `"*"`）**：`api:read`（隐含 13 项域读 Scope）、`api:write`（隐含 12 项域写与协作 Scope），作为 `ui_client` 设备默认聚合授权，展开覆盖下方全部 25 项细粒度业务与协作 Scope（绝不含 `host:*`）；
- **`DefaultAgentRunScopes()` 25 项细粒度业务与协作 Scope**：
  - 身份与只读目录（5 项）：`auth:whoami`、`bots:read`、`bots:soul:read`、`projects:read`、`sessions:read`；
  - 业务读写与协作（20 项）：`items:read`、`items:write`、`memory:read`、`memory:write`、`automations:read`、`automations:write`、`worktrees:read`、`worktrees:write`、`workbench:read`、`workbench:write`、`workbench:focus`、`approvals:read`、`approvals:write`（同时覆盖 `SOUL.md` 变更提案与会话内 Bot 创建提案路由）、`browser:read`、`browser:write`、`github:read`、`github:write`、`collab:mail`、`collab:delegate`、`collab:wait`；
- **宿主桥接专属 Scope（2 项，绝不授予 `agent_run` 与默认 `api:write`）**：`host:bridge`、`host:artifact_upload`。
- **越权错误码精准区分与 Fail-Closed 守卫**：
  - 当 `agent_run` 访问仅限 `local_admin` / `ui_client` 的宿主管理接口（如查看设备、修改全局设置、直接写 `SOUL.md`、签发流票据）时，`RequireRole` 精确返回 **`403 auth.host_token_required`**；其他角色越权返回 **`403 auth.forbidden`**；
  - 未标记 `public: true` 且 `Roles` 为空的路由策略一律 Fail-Closed 返回 `403 auth.forbidden`；`Verifier == nil` 时 Fail-Closed 返回 `503 common.service_unavailable`；
  - 全路由表仅 **2 条 `public: true` 免 Bearer 鉴权路由**（均开启 `drain_guard: true`）：`POST /v1/pairing/exchange`（一次性配对码换发）与 `POST /v1/connectors/{cid}/webhooks/github`（HMAC 签名校验 + `1 MiB` 限体）。
- **共享幂等中间件（`WithSharedIdempotency`）与统一错误出口（`WriteError`）**：
  - 全量 267 个 RPC 中有 **128 个写操作**在 IDL 声明 `idempotent: true`；所有路由组共享同一个内存 `keyLocker` 与 `idempotency_keys` 存储，按 `(method, route, canonical_body_sha256)` 串行化并发重放，同键不同体立即返回 `409 common.idempotency_conflict`；
  - `middleware.WriteError` 是唯一合法的 HTTP 错误出口：统一序列化 14 字段扁平 RFC 9457 `ProblemDetail`、写 `Retry-After` 头、对 **4xx 显式置 OTel Span 为 `codes.Ok`**（避免客户端参数错误污染服务端可用性指标），并对 **5xx 或未知异常记录带延迟符号化 `[16]uintptr` 堆栈与脱敏诊断字段的 `ERROR` 日志**。

---

## 4. `biz/pack` 反走私严格绑定（`pack.NewStrictBinder()`）

Go 标准库 `encoding/json` 的结构体字段匹配默认不区分大小写，而常规 Web 框架绑定器往往允许 JSON Body 中的同名字段静默覆盖 URL Path（如 `/v1/bots/{bot_id}`）或 Header 参数，埋下越权参数走私漏洞。`server/biz/pack/` 由 `archcheck` 强制作为全部 10 个 DI Handler 域的唯一入参解码与响应出口：

| 入口函数 | 用途与返回特征 | 反走私硬约束 |
| :--- | :--- | :--- |
| `pack.Bind(c, &req)`<br>`pack.RunJSON` / `RunCreated` | `GET` / `POST` / `PUT` 标准绑定并执行 `[(api.vd)]` 声明式字段校验 | ① **禁覆盖路由参数**：凡带 `path`/`query`/`header` 标签（且无 `form` 标签）的字段一律禁出现在 JSON Body（大小写不敏感拦截）；<br>② **顶层键严格区分大小写**：逐键精确匹配 DTO `json` 标签，开启 `DisallowUnknownFields`；<br>③ **禁尾随垃圾字节**：首对象解码后再次 `Decode` 必须立即 `io.EOF`；<br>④ **禁松散零值转换**：`LooseZeroMode = false`，任何违例统一返回 `422 common.validation_error` |
| `pack.BindPatch(c, &req)`<br>`pack.RunJSONPatch` | `PATCH` 局部更新绑定，额外返回顶层键集合 `pack.FieldSet` | 在完整执行上述 4 项反走私校验基础上，供业务层通过 `fields.Has("k")` 与 `fields.IsNull("k")` 精确区分“未传该字段保持原值”与“显式传 `null` 清空字段” |
| `pack.BindOptional(c, &req)`<br>`pack.RunOptional` | 可选请求体动作接口（如空 Body 触发开关或带可选参数的取消接口） | 空请求体或字面量 `null` 时仅绑定校验 Path/Query/Header；非空时自动执行完整 `BindPatch` |

---

## 5. 10 个生成式业务 Service（214 路径 / 267 操作）与 5 条运行时路由

`idl/public/` 下的 **12 个 `.proto` 文件**（10 个业务 Service + `auth_options.proto` + `base.proto`）经 `make openapi` 生成 `docs/openapi.json`（精确 **214 条路径 / 267 个操作 / 534 个 Schema**，`GET` 93、`POST` 128、`DELETE` 24、`PATCH` 13、`PUT` 9，`summary` 覆盖率 100%，`/internal/` 路径数为 **0**）。具体业务状态机详见各对应 `docs/features/` 文档：

| # | Proto 文件与 Service 名 | RPC 数 | 核心职责与关键边界设计 | 关联特性技术方案 |
| :-: | :--- | :-: | :--- | :--- |
| 1 | `auth.proto`<br>`AuthControlPlaneService` | **17** | `/v1/health`、`/v1/auth/whoami`（含别名 `/v1/whoami`）、`/v1/bootstrap`、Ed25519 配对换发与设备在线吊销、30s `POST /v1/auth/stream-ticket` 签发、Global SSE `events/stream` 与 `events/changes` 游标追平、`app_settings` 全局设置 | [01 启动配对与多机](../features/01-startup-pairing-and-multihost.md)<br>[13 设置、用量与额度](../features/13-settings-usage-and-provider-quota.md) |
| 2 | `bot.proto`<br>`BotService` | **64** | Bot CRUD、单层 `bot_folders`、`SOUL.md` 乐观锁读写与 `soul_edit` 审批提案、会话内 `bots/offer` 创建提案、扁平 `work_items`（6 态，零父子层级与硬阻塞依赖表）及评论/资源链接/跨 Bot `share`/共享产物 `artifacts`、`POST /v1/ask` 结构化提问（含 `cancel_on_timeout` 与 `--wait` 释槽）、两层记忆读写与检索、`inbox_items` 统一决议（含 `choice` 附件 `safefs` 校验） | [04 Bot 生命周期与概览](../features/04-bots-lifecycle-offer-and-overview.md)<br>[06 工作项、决策卡与一叠](../features/06-work-items-decisions-and-deck.md)<br>[07 权限与统一审批](../features/07-permissions-and-unified-approvals.md)<br>[11 两层记忆与整理](../features/11-layered-memory-soul-and-tidying.md) |
| 3 | `session.proto`<br>`SessionService` | **31** | 5 类会话（`home\|project\|btw\|delegation\|automation`）生命周期、多模态消息入队与实时转向、`GET /v1/sessions/{sid}/records` O(k) 分页与 `around_seq` 原话切片、`GET /v1/sessions/{sid}/delegations` 实时委派聚合、`PromptContextTab` 构成预览、`/compact` 压缩、`Rewind/Restore`、用量聚合与单会话 SSE | [03 未读、免打扰与通知](../features/03-unread-dnd-and-notifications.md)<br>[05 会话、输入器与上下文](../features/05-sessions-composer-and-context.md) |
| 4 | `harness.proto`<br>`HarnessService` | **12** | 四大引擎可用性与模型探测、AGY Google OAuth 登录与零计费配额查询、控制面 5 级 `SKILL.md` 列表、OTel 可观测状态探针 `/v1/observability/status` 与运行质量评分 | [多引擎执行协议](harness-protocols.md)<br>[13 设置、用量与额度](../features/13-settings-usage-and-provider-quota.md) |
| 5 | `orchestrate.proto`<br>`OrchestrateService` | **27** | 点对点 `mail/{send,ask,inbox,reply}`（4 条，`status` 永不唤醒、`NO_REPLY` 抑制）、通用 `delegate/{start,followup,status,wait,done,cancel}`（6 条，会话级模型覆盖、4 种续跑模式、强取消未证实返 `503 session.stop_unknown`）、持久化 `waits`（3 条，4 种 `wait_kind`）、只读 `/v1/swarms/{swarm_id}/{messages,tasks}` 查询（2 条），以及 `/v1/automations/*` 自动化规则 CRUD、启停、手动触发、`precheck_cmd` 门控、运行记录详情与创建约束查询（12 条） | [10 邮箱、委派与事件等待](../features/10-mailbox-delegation-and-waits.md)<br>[12 自动化、watch-pr 与连接器](../features/12-automations-watch-pr-and-connectors.md) |
| 6 | `automation.proto`<br>`AutomationService` | **20** | 全部 20 条均为 `/v1/browser/*` 路由：隔离浏览器 Profile 分区与标签页生命周期管理、语义快照（`snapshot`）与单步/批处理页面交互（`action`/`batch`）、人类接力接管与恢复（`handoff/{takeover,resume}`，`control_epoch` 乐观锁）及面向 CLI 的紧凑浏览器动作路由 | [09 网页预览板与外部自动化技能](../features/09-web-preview-and-external-automation-skills.md) |
| 7 | `workspace_git.proto`<br>`WorkspaceGitService` | **38** | 本地目录安全浏览、项目注册与克隆、**纯 SQLite 零磁盘扫描 `GET /v1/worktrees/ps`**、Git Worktree 创建/休眠/跨 Bot `handover`/租约 `release`、结构化 Diff / Hunk 暂存 / Commit / PR 摘要 | [08 分屏工作台、代码与终端](../features/08-workbench-code-and-terminal.md) |
| 8 | `workspace_runtime.proto`<br>`WorkspaceRuntimeService` | **31** | **4 类显式 File-Scope Root**（可读写 `worktree:<wid>`，以及只读虚拟根 `botws_<bot_id>`、`item_<item_id>`、`scratch_<sid>`）强 ETag 文件访问、`rg` 搜索、行级 `code_comments`、真 PTY 终端管理、端口扫描与 `/v1/workbench/*` 分屏铺场/防抢焦 `focus`/`ack` | [08 分屏工作台、代码与终端](../features/08-workbench-code-and-terminal.md) |
| 9 | `hostbridge.proto`<br>`HostBridgeService` | **2** | `GET /v1/hosts` 在线宿主查询与 `POST /v1/hosts/{host_id}/artifacts` 最大 `50 MiB` 产物直传 | [01 启动配对与多机](../features/01-startup-pairing-and-multihost.md) |
| 10 | `connector.proto`<br>`ConnectorService` | **25** | 飞书与单例 GitHub 连接器管理、白名单、Bot ACL、GitHub Webhook、`POST /v1/github/watch-pr`、`DELETE /v1/github/watch-pr/{wait_id}`、连接器调用审计 `audit-logs` 与 6 态 `outbox_items` | [12 自动化、watch-pr 与连接器](../features/12-automations-watch-pr-and-connectors.md) |

**5 条非 OpenAPI 运行时路由**（在 `server/biz/app/server.go` 直接挂载，并由 `assembly_test.go` 与 `docs/openapi.json` 做双向集合相等断言）：
1. `GET /healthz`：免鉴权存活探针，返回 `{ok, version, desktop_online}`（`desktop_online` 实时取 `ActiveGUISubscriberCount() > 0`）；
2. `POST /v1/events/cancel`：需 `local_admin` / `ui_client` + `api:write`，显式切断指定 Global SSE 订阅流；
3. `GET /v1/ws`：设备在线保活与毫秒级 `4401` 吊销通知 WebSocket（通道 `events`）；
4. `GET /v1/hosts/bridge`：桌面端与 `ello-node` 双向 JSON-RPC 2.0 隧道 WebSocket（通道 `host_bridge`）；
5. `GET /v1/terminals/:tid/ws`：交互式真 PTY 终端二进制与控制帧 WebSocket（通道 `terminal`）。

> **`SlotReleaser` 防并发槽死锁协议**：当运行中的 Agent 子进程发起同步等待请求——如 `POST /v1/ask`（`wait=true`）、`POST /v1/mail/ask`（`wait=true`）或 `POST /v1/delegate/wait`（`>= 5s`）时，Handler 先登记内存唤醒通道，再调用 `SlotReleaser.ReleaseSlot` 临时释放当前占用的引擎并发槽并将 Run 状态置为 `waiting_for_user` / `waiting_for_peer`；待人类拍板或被委派 Bot 完工唤醒后调用 `ReacquireSlot` 重新拿槽恢复 `running`，确保父会话等待子会话时绝不发生并发槽互锁。

---

## 6. 关键工程取舍

1. **单一 `/v1/` 控制面 + 回环 `ert_*` `agent_run` 声明式鉴权，对比维护独立内部监听端口的双服务架构**：
   - **备选路线**：对客户端暴露公开 `/v1/` HTTP 服务，同时在另一个端口或独立 `/internal/` 路由树上为本地 Agent 子进程单独写一套内部 Handler 与 DTO。
   - **当前取舍**：双监听端口与双套 DTO 会导致同一业务能力（如读写工作项、管理工作树、操作记忆）被迫维护两套路由、两套绑定校验与两套客户端代码，极易出现权限语义不一致或内部接口忘加校验。收敛至单一 `/v1/` 监听器后，人类 GUI、宿主机 `ello` CLI 与子进程 Agent 100% 共享同一份 `idl/public/*.proto` 与 `docs/openapi.json`；安全隔离通过在 Protobuf 上声明 `(ello.auth.route_auth)`、在传输层校验 `c.RemoteAddr()` 物理回环/UDS、签发单次 `ert_*` 最小 Scope 令牌并在 Service 层校验资源归属来实现，一举消除双套接口维护负担。
2. **自定义反射 `pack.StrictBinder` 拦截大小写混淆与路径参数覆盖，对比直接使用框架默认 JSON 绑定器**：
   - **备选路线**：直接调用常规 Web 框架内置的 `c.Bind(&req)`。
   - **当前取舍**：默认绑定器先绑 URL 路径参数再解码 JSON Body，攻击者或幻觉模型在 `PATCH /v1/bots/bot_A` 的请求体里塞入 `{"bot_id": "bot_B"}` 就可能覆盖路径变量造成越权写。在启动/首次绑定时按类型缓存一次结构体字段标签反射元数据，运行期以微秒级开销强制拦截未知键、大小写变体与路径/查询/请求头同名键，从协议入口根除了参数走私。
3. **`GET /v1/worktrees/ps` 纯 SQLite + 内存端口缓存聚合，对比每次请求遍历磁盘跑 `git status` 子进程**：
   - **备选路线**：查询活跃工作树列表时逐个目录拉起 `git` 子进程采集脏文件与分支状态。
   - **当前取舍**：当管理数十个项目工作树时，并发高频轮询 `worktrees/ps` 若触发几十次 `git status` 磁盘扫描，在 macOS 与 Windows 防病毒监控下会造成百毫秒至秒级卡顿。主列表接口坚持纯 SQLite 联表查询 `worktrees`、`worktree_leases`、`sessions`、`runs` 与内存缓存监听端口实现亚毫秒返回，将重型 Git 文件级 Diff 留给用户实际点开具体工作树审阅面板时按需调用。
