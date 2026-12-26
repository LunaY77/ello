# `ello-server` 控制面装配、中间件与路由架构

本篇阐述控制面守护进程 `ello-server` 的薄命令入口、构造器依赖注入（DI）组合根、无轮询 `DrainState` 优雅停机、单一 `/v1/*` 监听器的 Hertz 安全中间件链、`RoleAgentRun`（`ert_*`）物理回环约束与 `SlotReleaser` 并发槽让出协议、`pack.NewStrictBinder()` 反走私参数绑定及 10 个强类型路由域。源码位于 `server/cmd/ello-server/` 与 `server/biz/{app,router,handler,middleware,pack}/`。关联阅读：[系统总览与宏观架构](../architecture/overview.md) · [数据库 Schema 与双池](../backend/database-schema-and-migrations.md) · [实时流与 WebSocket 协议](./realtime-streaming-protocols.md) · [AX-First CLI 与技能分发架构](./cli-ax-and-skills-architecture.md)。

---

## 1. `cmd/ello-server` 薄入口与 `biz/app` 构造器 DI 组合根

为杜绝包级 `init()` 隐式副作用与全局可变 Handler 单例导致并发测试串扰或停机泄漏，控制面严格分离**命令行解析入口**与**进程对象图装配**：

- **`server/cmd/ello-server/`（薄 Cobra 入口）**：
  - `main.go` 保持极薄（由 `archcheck` 机械限制 `<= 120` 行），仅负责把编译期注入的版本号与标准输入输出流转交给同包的 `newCLI(version, stdout, stderr)`；
  - 仅暴露守护进程与离线直连 SQLite 的 5 组运维命令，不含日常业务交互命令（日常交互统一归零服务端依赖的 `ello` CLI）：

| `ello-server` 子命令 | 运行模式 | 核心职责与关键标志 |
| :--- | :--- | :--- |
| `ello-server serve` | 常驻控制面守护进程 | 启动单一统一控制面监听器（默认 `127.0.0.1:18421`，同时承接宿主机、客户端与本机回环 `RoleAgentRun` 请求）；支持 `--data-dir`（统一默认 `~/.ello`）、`--addr`、`--ready-file`、`--allow-public` / `--refuse-public` |
| `ello-server db migrate` | 离线直连 SQLite | 对目标库执行嵌入式 `goose` 迁移并强制运行 `PRAGMA foreign_key_check`，支持 `--json` |
| `ello-server devices list \| revoke` | 离线直连 SQLite（`--offline=true`） | 在守护进程未启动或紧急止血场景下直接读写 `paired_devices` 查看或吊销设备凭据 |
| `ello-server telemetry export` | 离线只读导出 | 按 `--since` / `--until` 时间窗将脱敏后的 Run、Token 用量、估算费用与评分导出为 `json \| jsonl \| csv` |
| `ello-server version` | 纯内存元数据 | 输出构建版本号（支持 `--json`） |

- **`server/biz/app/`（唯一组合根）**：
  - 通过 `app.New(ctx, opts)` 按确定性拓扑顺序实例化配置、密钥文件（`api.token`、`connector.key`、`server_identity.json`，全部经 `pkg/safefs` 校验祖先链无软链/Junction 并以 `0600` 保护）、`dal.DBPair`、11 个业务域 Service、10 个控制面 DI Handler 以及单一 `*server.Hertz` 控制面实例；
  - 跨业务域协作（如自动化触发会话调度、邮箱释放并发槽、设备吊销跨通道踢线）统一在 `server/biz/app/` 组合根内以窄接口桥接器显式接线，消除服务包之间的循环依赖。

---

## 2. 确定性启动序列与无轮询 `DrainState` 优雅停机

在多引擎子进程、活跃 PTY 终端、WebSocket 隧道与 SQLite WAL 写事务并存的单进程守护模型下，粗暴退出会留下孤儿进程组或半截写事务；而在停机阶段使用 `time.Ticker` 轮询等待连接排空又会拖慢重启速度并引入竞态。`App.Serve(ctx)` 与 `App.Shutdown(ctx)` 采用全事件驱动的确定性状态机：

```mermaid
stateDiagram-v2
    [*] --> Initializing: app.New(ctx, opts)
    Initializing --> Recovering: YAML/Env 校验 + 0600 凭据就绪 + DBPair goose 迁移 + 11 域 DI 装配
    Initializing --> Failed: 配置非法 / 外键校验失败 / 端口监听拒绝 -> 逆序释放已建句柄

    Recovering --> StartingListeners: EnsureBundledSkills + RecoverOnStartup() 对齐遗留 Run 与队列
    StartingListeners --> Serving: 监听器 Dial 探活通过并原子发布 ~/.ello/run/server.json 与 --ready-file

    Serving --> Draining: 收到 SIGINT / SIGTERM 或监听异常退出 (5s 有界停机上下文)
    Draining --> ClosingRealtime: 1. DrainState.SetDraining(true) 拦截新写请求返回 503 common.service_unavailable
    ClosingRealtime --> ReclaimingSubsystems: 2. 取消全部 SSE 流，三路 WS 网关一次性发 1001 关闭帧并 WaitGroup 等待
    ReclaimingSubsystems --> PersistingFlush: 3. 核验 PID 清理 run/server.json，停自动化/连接器/租约/PTY/引擎并清空 RunTokenStore
    PersistingFlush --> Stopped: 4. 关闭 ReaderDB 与 WriterDB -> Flush OpenTelemetry Spans
    Stopped --> [*]
```

### 无轮询停机四项并发不变量（`server/biz/app/`）

1. **写流量前置挡板（`DrainState`）**：`Shutdown` 第一步原子置位 `Drain.SetDraining(true)`。控制面写路由中间件检测到排水态后立即返回 **`503 common.service_unavailable`**，确保后续连接排空与进程树回收期间不再产生新的数据库变更或子进程派生。
2. **零轮询 WebSocket 排空（`wsShutdownTracker`）**：通过 `atomic.Bool` 同步拦截所有新握手（含正处于认证中途的升级请求，直接回 `1001 Going Away`），调用 `Hub.CloseAllWS(1001)`、`PTYWSGateway.Shutdown` 与 `HostBridge.Close` 在锁外一次性广播关闭控制帧，并直接阻塞在 `sync.WaitGroup` 与停机 `ctx.Done()` 上，**全链路零 `time.Sleep` / 零轮询定时器**。
3. **防误删服务发现文件**：`cleanupServerDiscoveryFile` 在 `os.OpenRoot` 沙箱内读取 `~/.ello/run/server.json`（限长 `4096` 字节并拒绝软链/非常规文件），**仅当文件内记录的 `pid == os.Getpid()` 时才执行删除**，绝不误删新拉起的守护进程实例。
4. **`sync.Once` 幂等兜底**：`cleanupResources` 由 `shutdownOnce` 保护，无论是正常信号退出还是启动中途某个监听器绑定失败触发回滚，所有子进程组（POSIX `PGID` / Windows Job Object）、UDS 套接字文件与数据库连接池均保证且仅被释放一次。

---

## 3. Hertz 统一控制面中间件链与网络边界防护

控制面单一 `*server.Hertz` 实例在全平台统一强制绑定 **`standard.NewTransporter`**（禁用 Windows 不兼容的 `netpoll`）、开启 `server.WithStreamBody(true)` 与 `server.WithHandleMethodNotAllowed(true)`，并统一注册 `NoRoute`（HTTP `404`，`common.not_found`）与 `NoMethod`（HTTP `405`，`common.method_not_allowed`）全局扁平 RFC 9457（`application/problem+json`）错误处理器（彻底消灭 `text/plain` 裸错误体，同时保留 `OPTIONS` CORS 预检 `204`）。控制面请求从外向内依次穿过 6 层防线：

```mermaid
flowchart LR
    Req["入站 HTTP / SSE / WS 请求"] --> M1["1. RecoveryWithHook\n捕获 Panic + SecretRedactor 脱敏写日志 -> 500"]
    M1 --> M2["2. RequestID\n校验/签发 X-Request-ID (剥离控制字符防头注入)"]
    M2 --> M3["3. NewOTelTracing\n传播 W3C traceparent / tracestate 并统一写入 X-Trace-ID 响应头"]
    M3 --> M4["4. loopbackCORSMiddleware\n受控放行本地与桌面端跨域头"]
    M4 --> M5["5. BodyLimit\n全局默认 10 MiB (413) · 宿主产物路由覆写 50 MiB"]
    M5 --> M6["6. 路由级安全链\nAuth -> RequireRole -> RequireScope -> DrainCheck -> Idempotency"]
    M6 --> Handler["DI Handler (pack.StrictBinder)"]
```

关键安全细节：
- **启动监听边界与非回环告警**：默认 `--refuse-public=true`，未显式传入 `--allow-public` 时尝试直接绑定公网网卡 IP 会在启动期被 `ValidateListenAddress` 拦截退出；当监听器绑定超出 `127.0.0.1` / `::1` / Unix Socket 的非回环地址（如 `0.0.0.0:18421`、`[::]:18421` 或局域网/公网网卡）时，启动期会输出一条不泄 token 的结构化 `non_loopback_listen_warning` 安全告警，提示确认宿主机防火墙或 TLS/反向代理保护。受保护业务接口统一依赖 Bearer Token 鉴权，不阻断合法反代转发流量；`middleware.ExtractRealClientIP` 严格从真实 socket `c.RemoteAddr()` 提取对端 IP，持续支撑 `RoleAgentRun` 物理回环约束与本地焦点授权。
- **Fail-Closed 鉴权与共享幂等中间件（`middleware/route_auth.go`）**：全部 10 个路由域在 `idl/public/*.proto` 通过 `(ello.auth.route_auth)` 声明角色、Scope、幂等、流通道与写排空规则；若非 `public: true` 路由未注入 `Verifier`（`Verifier == nil`），中间件严格 fail-closed 返回 `503 common.service_unavailable`；全部路由组经 `RouteMiddlewareConfig.WithSharedIdempotency()` 共享同一 `Idempotency` 锁与存储实例，防止跨路由组内存分散。
- **同 OS 账号下本机 `api.token` 信任边界**：`~/.ello/api.token` 以 `0600` 权限落盘并经 `pkg/safefs` 校验路径祖先链无软链/Junction，代表当前操作系统登录用户的全权限本地控制面凭据（`RoleLocalAdmin`，Scope 为 `*`）。与用户处于同一 OS 账号下的本地 CLI 与客户端可读取该文件；而运行中的 Agent 子进程必须仅接收作用域收敛的单 Run 临时令牌 `ert_`（`RoleAgentRun`），且通过最小权限 Scope 与服务端归属守卫防止越权访问管理接口或他人资源。对于同一 OS 账号下具备任意本地文件读权限的不可信进程，防御隔离属于 OS 账号/容器级边界，而非应用内令牌边界。
- **四角色与 Scope 强制隔离（`RequireRole` + `RequireScope`）**：
  - `RoleLocalAdmin`（本机 `api.token`，`*`）与 `RoleUIClient`（配对客户端 `ello_dev_*`，默认 `api:read` + `api:write` 并隐式覆盖全部控制面读写与协作 Scope）拥有完整控制面访问能力；
  - `RoleExecutionNode`（远端执行节点，`host:bridge` + `host:artifact_upload`）仅允许接入 `WS /v1/hosts/bridge`、流票据与产物上传，访问控制面管理或终端路由一律返回 `403 auth.forbidden`（WS 关闭码 `4403`）；
  - `RoleAgentRun`（单 Run 内存签发的 `ert_` 令牌）强制要求物理回环（`127.0.0.1` / `::1`）或 UDS 连接（非回环直接 `403`），并经 `middleware.AssertAgentScopeHeadersMatch` 统一校验 6 个作用域请求头防伪造，仅放行最小权限集合内的 `/v1/*` 路由（详见第 5.2 节权限矩阵）。
- **写操作幂等缓存（`Idempotency`）**：对携带 `Idempotency-Key` 的写请求在 `idempotency_keys` 表按请求指纹校验并缓存响应；相同键但请求体哈希不一致时立即返回 `409 common.idempotency_conflict`。

---

## 4. `pack.NewStrictBinder()` 反走私绑定机制

Go 标准库 `encoding/json` 即使开启 `DisallowUnknownFields()`，其结构体字段名匹配依然是**大小写不敏感**的；同时常规 Web 框架默认允许 JSON Body 中的同名字段静默覆盖 URL Path（如 `:bot_id`）或 Header 参数，极易造成权限校验绕过（参数走私）。

`server/biz/pack/` 实现自定义 `StrictBinder` 并强制全仓 10 个 Handler 域统一通过 `pack.Bind`、`pack.BindPatch` 或 `pack.BindOptional` 解码：

| 绑定入口 | 适用 HTTP 方法 | 核心校验与返回契约 |
| :--- | :--- | :--- |
| `pack.Bind(c, &req)` | `POST` / `PUT` / `GET` | 依次绑定 Path、Query、Header；若目标 DTO 含 JSON Body 字段，强制校验非空紧凑 JSON 对象并拒绝未知键、伪装路径键与尾随垃圾字节 |
| `pack.BindPatch(c, &req)` | `PATCH` | 完成 `Bind` 全部严格校验后，额外返回顶层键集合 `pack.FieldSet`，供 Handler 通过 `fields.Has("key")` 与 `fields.IsNull("key")` 精确区分 **“客户端未传该字段（保持原值）”** 与 **“客户端显式传 `null`（清空字段）”** |
| `pack.BindOptional(c, &req)` | 可选请求体动作端点 | 请求体为空或字面量 `null` 时仅绑定并校验 Path/Query/Header；请求体非空时自动升级执行完整 `BindPatch` |

四条反走私硬规则：
1. **禁止 Body 覆盖路由参数**：`inspectBodyFields` 反射扫描 DTO 标签，凡带 `path`、`query` 或 `header` 标签（且无 `form` 标签）的导出字段一律划入大小写不敏感的 `forbidden` 集合；只要 JSON Body 中出现同名（含任意大小写变体）键，立即拒为 **`422 common.validation_error`**。
2. **顶层键严格区分大小写**：在交给 `json.Decoder` 前，先核对顶层键是否 100% 精确命中 `allowed` 集合，彻底堵死利用大小写差异绕过字段过滤的行为。
3. **禁止多段拼接尾随 Token**：解码首个 JSON 对象后再次执行 `dec.Decode(&struct{}{})`，若未立即返回 `io.EOF`（例如夹带第二段 `{...}`），直接返回 `422 common.validation_error`。
4. **关闭松散零值转换**：固定 `LooseZeroMode = false`，防止空字符串静默转为数值 `0` 或布尔 `false`。

---

## 5. 10 个强类型生成式 DI 路由域全景

所有路由均由 `server/cmd/idlgen` 从 `idl/public/*.proto` 自动生成强类型接口与注册函数（零全局单例），并统一挂载于单一控制面 Hertz 监听器。控制面共暴露 **269 个 `/v1/*` 操作**（`docs/openapi.json` 严格保持 `0` 条 `/internal/` 路径且操作 `summary` 覆盖率 100%），具体业务状态机与前后端交互详见对应的 `docs/product/` 纵向规范：

| # | 路由与 Handler 域 | 挂载监听器 | 基础设施与核心接口范围 | 对应纵向业务规范 |
| :-: | :--- | :--- | :--- | :--- |
| 1 | `auth` | 统一控制面 (`/v1/*`) | `/v1/health`、`/v1/auth/whoami`（及别名 `/v1/whoami`）、`/v1/bootstrap`、Ed25519 设备配对与在线吊销、30s `stream-ticket` 签发、Global SSE（支持 `?client=gui`）与 `changes` 补偿、全局设置 | [01 启动连接与多机](../product/01-startup-connection-and-multihost.md) · [13 全局设置与用量](../product/13-settings-and-usage.md) |
| 2 | `bot` | 统一控制面 (`/v1/*`) | Bot 生命周期与目录投影、单层 `bot_folders`、`SOUL.md` 提案与撤回（`/v1/bots/soul/propose`、`/v1/bots/soul/proposals/:inbox_item_id/cancel`）、建 Bot 提案（`/v1/bots/offer*`）、工作项提问与撤回（`/v1/ask*`）、两层记忆与全文检索（`POST /v1/memory/search`）、`inbox_items` 统一原子决议、3 层 `work_items` 树、结构化进度评论（`kind="progress"`）、跨 Bot 共享（`POST/DELETE /v1/items/:item_id/share`）、共享产物（`/v1/items/:item_id/artifacts*`）与 Range 附件流 | [04 Bot 生命周期与检查器](../product/04-bots-offer-and-inspector.md) · [06 工作项与总控台](../product/06-work-items-needs-you-and-mission-control.md) · [11 两层记忆体系](../product/11-layered-memory-and-tidying.md) |
| 3 | `session` | 统一控制面 (`/v1/*`) | 四类会话与 `btw` 旁路（`SessionView` 携带 `worktree_path`、`pending_inbox_count`、`pending_ask_count`、`work_item_count`、`last_message_preview`、来源 `origin_bot_*`/`origin_automation_*` 及 `side_chats`；`GET /v1/sessions/:sid/delegations` 实时聚合子委派与 Swarm 任务；会话创建与 Run 初始化自动预创建 `chat-scratch` 目录）、多模态消息与队列转向、`PromptContextTab` 预览、`/compact` 压缩、`Rewind/Restore`、用量聚合与单会话 SSE | [05 四类会话与上下文](../product/05-sessions-composer-and-context.md) · [03 未读与桌面通知](../product/03-unread-dnd-and-notifications.md) |
| 4 | `harness` | 统一控制面 (`/v1/*`) | 四大执行引擎健康探测、AGY 登录与配额查询、五级 `SKILL.md` 扫描、OTel 可观测状态与运行评分 | [多引擎执行协议](./harness-protocols.md) · [13 全局设置与用量](../product/13-settings-and-usage.md) |
| 5 | `orchestrate` | 统一控制面 (`/v1/*`) | Swarm 任务与派发查询、跨 Bot 邮箱（`/v1/mail/{send,ask,inbox,reply}`）、子委派编排（`/v1/delegate/{start,followup,status,wait,done,cancel}`）、持久化事件等待（`/v1/waits`、`/v1/waits/:wait_id/cancel`，含跨 Bot `traceparent` 透传）以及 Cron/Interval/Event/Manual 自动化管理（含 `/v1/automations/:automation_id/{enable,disable,run,runs,runs/:run_id}` 与 `/v1/automations/constraints`） | [10 跨 Bot 邮箱与委派编排](../product/10-mailbox-and-delegation.md) · [12 自动化与连接器](../product/12-automations-and-connectors.md) |
| 6 | `workspace` | 统一控制面 (`/v1/*`) | 本地目录浏览、项目注册与克隆、纯 SQLite 活跃工作树总览（`GET /v1/worktrees/ps`）、Git Worktree 生命周期（创建/休眠/按 Bot 名称移交 `handover`/租约释放 `release`）、结构化 Git Diff / Hunk 暂存 / 提交 / PR 摘要 | [08 分屏工作台、代码与终端](../product/08-workbench-code-and-terminal.md) |
| 7 | `workspacert` | 统一控制面 (`/v1/*`) | `os.Root` 沙箱文件读写（强 ETag）、`rg` 代码搜索、行级 `code_comments`、真 PTY 终端管理、监听端口发现与完整 `/v1/workbench/*` 分屏工作台控制面（`list`、`terminals/{run,read,wait,kill}`、`browser/open`、`file/open`、`focus`、`stage`、`cleanup`、`ack`） | [08 分屏工作台、代码与终端](../product/08-workbench-code-and-terminal.md) |
| 8 | `automation` | 统一控制面 (`/v1/*`) | 受管浏览器配置档（自动初始化 `default`）、统一 `/v1/browser/{open,snapshot,action,batch,close,handoff-resume}` 与 `/v1/browser/tabs/*` 控制面、语义快照与批处理、`control_epoch` 人工接力 `takeover/resume` | [09 内置浏览器与人工接力](../product/09-builtin-browser-and-handoff.md) |
| 9 | `hostbridge` | 统一控制面 (`/v1/*`) | 在线执行宿主列表、最大 `50 MiB` 远端产物上传下载与 `WS /v1/hosts/bridge` JSON-RPC 2.0 双向隧道 | [实时流与 WS 协议](./realtime-streaming-protocols.md) · [01 启动连接与多机](../product/01-startup-connection-and-multihost.md) |
| 10 | `connector` | 统一控制面 (`/v1/*`) | 飞书与 GitHub 连接器配置启停、联系人白名单、Bot ACL、GitHub 诊断与 PR 监听（`/v1/github/{status,pr,watch-pr,watch-pr/:wait_id}`）、Webhook 接入、审计日志（`/v1/connectors/audit-logs`）与 `outbox_items` 重试队列 | [12 自动化与连接器](../product/12-automations-and-connectors.md) |

> 统一控制面监听器在 10 个生成路由域之外额外挂载 4 个基础端点：无鉴权存活探针 `GET /healthz`、SSE 显式断流端点 `POST /v1/events/cancel`，以及两路 WebSocket 升级端点 `GET /v1/ws` 与 `GET /v1/terminals/:tid/ws`。

### 5.1 委派聚合、跨维筛选与 `choice` 附件决议契约

1. **实时委派聚合（`GET /v1/sessions/:sid/delegations`）**：
   - `session.Service.ListSessionDelegations` 联合查询目标会话的未归档子会话（`sessions.parent_session_id = :sid`）与关联 Swarm 任务（`swarm_tasks.coordinator_session_id = :sid`），按 Worker `session_id` 合并去重（同一会话同时存在活跃与终态任务时优先活跃任务），全程批量水合零 N+1 查询；
   - 返回 `SessionDelegationView` 列表，每项包含 `id`、`session_id`、`task_id?`、`bot_id`、`bot_name`、`bot_avatar_ref?`、`origin_bot_name?`、`title`、`status`（`running | needs_you | completed | failed`）、`current_activity?`（优先取自内存 `RunActivityTracker`，回退待拍板问题或派发进展摘要，脱敏截短至 `140` 字符）、`started_at`、`elapsed_seconds`、`branch?`、`sub_worker_count`（深度上限 `8` 的防环批量 BFS 统计活跃后代委派数）、`brief?`（脱敏截短至 `480` 字符）以及内联 `pending_decision?`（`{inbox_item_id, ask_id, question, options[], args_hash?, revision}`，同时覆盖直连 `inbox_items.session_id` 与经 `work_items`/`work_item_links` 关联的待拍板卡片）。
2. **会话与工作项定向筛选**：
   - `GET /v1/sessions` 支持 `parent_session_id`（按父会话筛选派生子会话）与 `origin_automation_id`（按触发自动化筛选会话），并可与 `bot_id`、`origin_bot_id`、`live=true|false`、`q` 组合查询；
   - `GET /v1/items` 支持 `session_id` 参数，SQL 条件按 `(session_id = ? OR source_session_id = ?)` 同时匹配显式绑定该会话与原话锚点源自该会话的工作项。
3. **工作项双向依赖与权威 Swarm 归属（`WorkItemDetailView`）**：
   - `GET /v1/items/:item_id` 在单次批量查询中水合双向依赖视图：`dependencies[]` 携带上游前置项的 `{item_id, depends_on_item_id, created_at, title, status}`，`dependents[]` 携带下游被阻塞项的 `{item_id, depends_on_item_id, created_at, title, status}`；
   - 同步返回由服务端确定性解析的 `swarm_id`（依次核查 `swarm_task_id`、反向 `swarm_tasks.work_item_id`、`work_item_links` 的 `swarm_task`/`swarm_dispatch` 链接及关联会话的 `assigned_session_id`），客户端无需通过正则猜测归属 Swarm。
4. **`POST /v1/inbox/:item_id/resolve`（`kind="choice"` 原子附件与 `safefs` 校验）**：
   - `kind="choice"` 决议支持可选 `attachments[]`（上限 `32` 条、单条 `<= 512` 字节，拒绝显式 `null` 与非字符串数组项，按序去重）；支持仅凭选项、仅凭自由文本 `note` 或仅凭 `attachments[]` 完成答复；
   - `inbox.ValidateAttachmentRefs` 仅允许标准工作项附件 URI（`/v1/items/<item_id>/attachments/<filename>`）或安全裸文件名（`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`），结合 `pkg/safefs` 严格拦截控制字符、`\ ? # :`、`..` 目录穿越、Windows 扩展/NT 前缀、驱动器相对路径、NTFS ADS、尾部点号/空格及 Windows 保留设备名；当关联到具体工作项时额外核对 `<item_id>` 与目标工作项一致，阻断跨工作项附件 URI 走私；
   - 经 `workitem.ResolveChoiceInbox` 在单次 `WriteTx` 内原子校验 `expected_revision` 与 `args_hash`、更新 `inbox_items` 与原提问评论状态、写入携带 `attachments_json` 的 `kind="answer"` 评论并提交 `change_events` Outbox，随后触发 `resumed_via="inline"`（唤醒阻塞 `ello ask --wait`）或 `resumed_via="durable_resume"`（携附件唤醒归属 Bot 会话）。

### 5.2 统一 `/v1/` `RoleAgentRun` 权限矩阵与纯 SQLite `GET /v1/worktrees/ps`

公开控制面 `/v1/*` 面向 `local_admin`、`ui_client` 与回环受限的 `agent_run` 共享同一路由契约；针对 `RoleAgentRun` 在路由 Scope 与 Handler 归属层实施双重收敛：

| 领域 | 放行 `/v1/*` 路由 | 所需 Scope | `RoleAgentRun` 归属与隔离守卫 |
| :--- | :--- | :--- | :--- |
| 身份与健康 | `GET /v1/health`、`GET /v1/auth/whoami`、`GET /v1/whoami` | `auth:whoami`（`/v1/health` 仅需已认证） | 仅返回当前 Run/Bot/Session 上下文；拒绝 `POST /v1/auth/stream-ticket`、设备管理、配对、设置与全局 SSE/WS |
| Bot 目录、SOUL 与提案 | `GET /v1/bots`、`GET /v1/bots/:bot_id/soul`、`POST /v1/bots/soul/propose`、`POST /v1/bots/soul/proposals/:inbox_item_id/cancel`、`POST /v1/bots/offer`、`GET /v1/bots/offers`、`GET /v1/bots/offers/:offer_id`、`POST /v1/bots/offers/:offer_id/cancel` | `bots:read`、`bots:soul:read`、`bots:soul:propose`、`bots:offer` | `ListBots` 返回脱敏只读目录投影；`GetBotSoul` 与 SOUL 提案/撤回严格限定自身 `bot_id`（他人返回 `403`）；`PUT /v1/bots/:bot_id/soul` 仅限人工管理角色 |
| 提问拍板 | `POST /v1/ask`、`GET /v1/ask`、`POST /v1/ask/:inbox_item_id/cancel` | `ask:read`、`ask:write` | 锁定当前 `(bot_id, session_id)` 作用域，`--wait` 阻塞期间经 `SlotReleaser` 归还引擎并发槽防止多 Bot 并发槽活锁，取消仅限本人发起提问 |
| 受管浏览器 | `GET /v1/browser/profiles`、`GET /v1/browser/tabs`、`POST /v1/browser/{open,snapshot,action,batch,close,handoff-resume}` | `browser:read`、`browser:write` | 硬覆写 `HostControl=false`，仅返回可见 Profile 安全字段，禁止读写人类或他人 Bot 标签页，强制 8 处敏感文件上传拦截与禁止建删 Profile |
| 会话与委派 | `GET /v1/sessions/:sid`、`GET /v1/sessions/:sid/delegations` | `sessions:read` | `GetSession` 严格限制自身 `session_id`；`ListSessionDelegations` 允许自身及深度 `<= 8` 的后代委派会话（越权返回 `403`） |
| 记忆读写与检索 | `/v1/bots/:bot_id/memory[/:topic]`、`/v1/projects/:project_id/memory[/:topic]`、`POST /v1/memory/search` | `memory:read`、`memory:write` | Bot 记忆仅限自身 `bot_id`；Project 记忆校验三层项目可见性（跨 Bot / 未授权项目返回 `403`）；支持 `content` Markdown 简写 |
| 工作项与产物 | `/v1/items` CRUD、`/comments`（支持 `kind="progress"`）、`/share[/:bot_id]`、`/links`、`/dependencies`、`/attachments[/:filename]`、`/artifacts*` | `items:read`、`items:write` | 读写复用工作项归属/共享 ACL；禁止 `force` 强制覆写；删除仅限自身发起（`origin_bot_id`）的工作项；评论作者锁定为自身 Bot |
| 自动化 | `/v1/automations/constraints`、`/v1/automations[/:automation_id]` CRUD、`/enable`、`/disable`、`/run`、`/runs[/:run_id]` | `automations:read`、`automations:write` | 仅限自身 `bot_id` 所属自动化与已授权资源；禁止触发 `POST /v1/automations/events/:event_name` |
| 项目与工作树 | `GET /v1/projects`、`GET /v1/worktrees/ps`、`GET/POST /v1/projects/:pid/worktrees`、`POST /v1/worktrees/:wid/{handover,release}` | `projects:read`、`worktrees:read`、`worktrees:write` | 严格应用三层项目可见性；创建强制绑定自身 `owner_bot_id`（支持原子 `acquire_lease` 回滚）；`handover`/`release` 校验所有权或活跃租约 |
| 工作台 | `/v1/workbench/{list,terminals/run,terminals/read,terminals/wait,terminals/kill,browser/open,file/open,focus,stage,cleanup}` | `workbench:read`、`workbench:write`、`workbench:focus` | 强制锁定在当前 `(bot_id, session_id, worktree_id)` 作用域，跨作用域返回 `403 auth.forbidden`；`/v1/workbench/focus` 对 `RoleAgentRun` 无条件强制 `focus=false` 防抢焦点 |
| 跨 Bot 协作与等待 | `/v1/mail/{send,ask,inbox,reply}`、`/v1/delegate/{start,followup,status,wait,done,cancel}`、`/v1/waits`、`POST /v1/waits/:wait_id/cancel` | `collab:mail`、`collab:delegate`、`collab:wait` | 锁定发件人/协调者身份为当前 `AgentScope`，任何伪造 `from_bot_id` / `from_session_id` 请求立即返回 `403` |
| GitHub 与审计 | `GET /v1/github/{status,pr}`、`POST /v1/github/watch-pr`、`DELETE /v1/github/watch-pr/:wait_id`、`GET /v1/connectors/audit-logs` | `github:read`、`github:write` | 校验 Bot 级 GitHub 策略白名单并写入调用审计；`watch-pr` 仅允许操作自身 Bot；审计日志限定 `kind=github` 且为自身 `bot_id` |

- **纯 SQLite 工作树总览（`GET /v1/worktrees/ps`）**：
  - 仅通过 SQLite 联表批量查询 `worktrees`、`projects`、`worktree_leases`、`sessions`、`runs`、`bots` 并结合端口扫描器的内存缓存 `CachedPorts` 汇总结果，**全程零磁盘扫描、零 `git status` 子进程调用**；
  - 默认仅返回活跃工作树（满足任意一项：持有未过期租约、存在活跃运行会话、存在缓存监听端口或最近 7 天有活动），默认 `limit=20`（上限 `200`），支持 `?all=true` 返回全量及 `?project=<id|name>` 过滤；对 `RoleAgentRun` 自动复用三层项目可见性收敛。

### 5.3 单 Run 临时令牌（`ert_*`）、最小子进程环境注入与 `SlotReleaser` 释槽协议

每次启动 Agent Run 时，`app.MintRunSubprocessEnv` 向内存 `RunTokenStore` 申请一枚 `256-bit` 密码学随机令牌 `ert_<base64url>`（服务端仅存 `SHA-256` 摘要，默认最大寿命 `6h`，自动登记进 `SecretRedactor`），并在 Run 退出、取消或强杀时通过 `cleanupRunHandle` 的 `sync.Once` 立即吊销：

- **最小子进程环境表**：剥离宿主机 `ELLO_API_TOKEN` 及全部模型/连接器密钥，仅注入指向单一控制面的回环 `ELLO_URL`（通配地址 `0.0.0.0` 自动归一化为 `127.0.0.1`）、`ELLO_RUN_TOKEN`（`ert_*`）、`ELLO_CLI_COMMAND`（前置进 `PATH`）、`ELLO_RUN_ID`、`ELLO_SESSION_ID`、`ELLO_BOT_ID` 及按需的 `ELLO_PROJECT_ID` / `ELLO_DISPATCH_ID` / `ELLO_SWARM_ID` / W3C `TRACEPARENT`；长驻 `agy acp` 进程改经 `$ELLO_HOME/run/acp-sessions/<acpSessionId>.json`（`0600` 原子发布与即刻吊销删除）传递单轮凭据，本地沙箱亦支持 `ELLO_RUN_AUTH_FILE`（`<= 256 KiB`，`pathguard` 拒绝软链/UNC/穿越）。
- **`SlotReleaser` 并发槽让出协议**：当运行中的外部 CLI 子进程调用 `POST /v1/ask`（`wait=true`）、`POST /v1/bots/soul/propose`（`wait=true`）、`POST /v1/mail/ask`（`wait=true`）或 `POST /v1/delegate/wait`（`>= 5s`）同步挂起时，Handler 预先注册 Waiter 后调用 `SlotReleaser.ReleaseSlot` 临时归还引擎并发槽并将 Run 置为 `waiting_for_user` / `waiting_for_peer`，唤醒返回前调用 `ReacquireSlot` 重获槽位并切回 `running`，彻底消除多 Bot 并发槽活锁。
