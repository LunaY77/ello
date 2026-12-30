# Ello Go 后端工程规范（`server/` & `idl/`）

本文件是 `server/` 与 `idl/` 模块的高密度工程契约。所有修改 Go 服务端、Protobuf 契约或无状态节点的工程师与 Agent 均须严格执行。关联规范与深度架构文档：
- 全仓总约与 CLI 规范：[根目录 `AGENTS.md`](../AGENTS.md) · [`cli/AGENTS.md`](../cli/AGENTS.md)
- 横向架构与内核文档：[系统总览](../docs/architecture/overview.md) · [工程规范与 26 条门禁](../docs/architecture/engineering.md) · [控制面架构](../docs/backend/control-plane.md) · [数据库与双池](../docs/backend/database-schema-and-migrations.md) · [实时流与 WS 协议](../docs/backend/realtime-streaming-protocols.md) · [多引擎执行协议](../docs/backend/harness-protocols.md) · [Agent 循环](../docs/kernel/agent-loop.md) · [内置工具与沙箱](../docs/kernel/builtin-tools.md) · [轨迹日志与压缩](../docs/kernel/journal-and-compaction.md) · [配置、34 错误码与日志](../docs/operations/config-errors-and-observability.md)
- 纵向特性技术方案：[`docs/features/01..13-*.md`](../docs/features/01-startup-pairing-and-multihost.md)（[04 Bot](../docs/features/04-bots-lifecycle-offer-and-overview.md) · [05 会话](../docs/features/05-sessions-composer-and-context.md) · [06 扁平工作项](../docs/features/06-work-items-decisions-and-deck.md) · [07 权限审批](../docs/features/07-permissions-and-unified-approvals.md) · [08 工作台](../docs/features/08-workbench-code-and-terminal.md) · [10 邮箱委派等待](../docs/features/10-mailbox-delegation-and-waits.md) · [12 自动化连接器](../docs/features/12-automations-watch-pr-and-connectors.md)）

---

## 1. 三二进制隔离与单向包依赖防线

- **交付链路顺序**：所有跨端能力严格按 **`idl/public/*.proto` → `ello-server` → `ello` CLI（紧凑 JSON）→ Electron/Android 薄 GUI 投影** 顺序落地，禁止在前端 React/Zustand 中夹带业务状态机或 GUI 专属孤岛接口。
- **三二进制职责与依赖红线**（由 `go.work` 串联 `./server` 与 `./cli`，禁用跨二进制 `exec` 转发与 UPX 压缩）：
  1. **`server/cmd/ello-server` → `ello-server`**：`main.go` 强制 **`<= 120` 行**（`max-main-lines`），仅暴露 `serve`、`db migrate`、`devices list|revoke`、`telemetry export`、`version`；全部显式构造函数 DI 装配、Hertz 生命周期、优雅排空停机、`~/.ello/run/server.json` 发布与 `api.token` 管理集中在 **`server/biz/app/`**（零 `init()` panic，零全局可变 Handler 单例）。
  2. **`cli/cmd/ello` → `ello`**：独立 `cli/go.mod`，**严禁依赖 `server/`、Hertz、GORM、SQLite 或任何 LLM SDK**（`cli-module-isolation`）。
  3. **`server/cmd/ello-node` → `ello-node`**：无状态远程执行节点，**传递依赖闭包严禁引入 `biz/dal`、`hostbridge/hub`、GORM、SQLite 或 Hertz**（`node-stateless-isolation`）。
- **严格单向分层**（`.golangci.yml` `depguard` + `server/cmd/archcheck` 联合守卫）：
  - 调用方向唯一：`biz/app` → `biz/router` → `biz/handler` → `biz/service` → `biz/dal` → `pkg/`；
  - **`server/pkg/agent/` 绝对领域无关**：`builtin`（17 工具）、`compaction`、`loop`、`mcp`、`provider`、`skill`、`tool` **严禁 import `server/biz/**`**，业务能力仅由 `biz/service/harness/` 通过窄接口回调注入；
  - **`biz/handler` 严禁 import `biz/dal`**：`biz/model/`（IDL 传输 DTO）与 `biz/dal/model/`（GORM 实体）严格分离，在 `service` 层显式转换，禁止新建 `biz/dal/adapters/` 二次包装层（`no-dal-adapters`）；
  - **高内聚子包与充实注释**：按业务子域拆分为清晰子包（每个子包约 3–5 个自然源文件，以 `800–1,000` 行作为职责内聚软参考，不设机械函数长度卡点，严禁拆出零注释 `*_helpers.go` 碎片）；通用能力优先复用成熟开源库并集中至 `server/pkg/`；每个业务包必须有包头注释（主文件顶部或大型包的 `doc.go`），所有导出符号与并发/安全/协议不变量必须注释完整，生产源码零待办占位符（`no-stubs`）与零内部跟踪编号（`no-internal-code-ids`）。

---

## 2. 单一 `/v1/` 控制面：4 角色、253 RPC 与 `biz/pack`

- **契约规模与生成幂等**：`idl/public/` 共 **11 个 `.proto`**（9 个业务 Service + `auth_options.proto` + `base.proto`），经 `make openapi`（`bash server/script/gen_idl.sh`）生成 `biz/{router,model}`、`docs/openapi.json`（**206 条路径 / 253 个操作 / 501 个 Schema / 0 条 `/internal/` / 100% `summary`**）、`cli/internal/schemadata/openapi.json.gz` 与 `cli/internal/api/client_gen.go`，连续执行两次必须零 `git diff`；另在 `biz/app/server.go` 挂载 **5 条运行时路由**（`GET /healthz`、`POST /v1/events/cancel`、`GET /v1/ws`、`GET /v1/hosts/bridge`、`GET /v1/terminals/:tid/ws`）。
- **声明式鉴权与中间件序**：每条公开 RPC 必须在 `.proto` 中通过 `option (ello.auth.route_auth)` 显式声明 `roles`/`scope`/`idempotent`/`stream_channel`/`max_body_bytes` 或 `public: true`（仅 `pairing/exchange` 与 `webhooks/github` 两条公开且均带 `drain_guard: true`）。请求固定穿过：`RequestID` → `NewOTelTracing` → `TraceID`（全 2xx–5xx 响应头写 `X-Trace-ID`）→ `RecoveryWithHook` → `BodyLimit` → `Auth` → `RequireRole` → `RequireScope` → 共享 `Idempotency` → Handler → `middleware.WriteError`。
- **三类凭据与四规范角色**：
  1. `local_admin`（本机 `~/.ello/api.token`，Scope `"*"`）；
  2. `ui_client`（配对客户端 `ello_dev_*`，别名 `remote_mobile`，默认 `api:read` + `api:write` 展开控制面业务与协作 Scope，不含 `host:*`）；
  3. `execution_node`（远程节点 `ello_dev_*`，别名 `remote_node`，`host:bridge` + `host:artifact_upload`，3 RPC + HostBridge WS）；
  4. `agent_run`（`RunTokenStore` 按次内存签发的 `ert_*`，TTL `6h`，Run 结束即毁，授予 `DefaultAgentRunScopes()` 最小权限）：**必须经 `middleware.ExtractRealClientIP` 从真实 `c.RemoteAddr()` 校验物理回环（`127.0.0.1`/`::1`）或 UDS**（无视 `X-Forwarded-For`），并统一调用 `middleware.AssertAgentScopeHeadersMatch` 校验 6 个 `X-Ello-*` 头；越权访问宿主管理路由时返回 **`403 auth.host_token_required`**；同步阻塞等待路由（`ask --wait`、`mail ask --wait`、`delegate wait`）必须经 `SlotReleaser` 临时让出引擎并发槽。
- **`biz/pack` 唯一严格绑定**：Hertz 必须挂载 `server.WithCustomBinder(pack.NewStrictBinder())`（全平台固定 `standard.NewTransporter`，15s SSE `: ping\n\n` 心跳，`adaptor.HertzHandler` + `gorilla/websocket`）；Handler 仅允许使用 `pack.Bind` / `BindPatch` / `BindOptional` / `Run*` 绑定生成 DTO（拦截路径/查询/头参数经 Body 走私、大小写变体与尾随字节，违例返 `422 common.validation_error`），`biz/handler/**` 严禁手写私有请求体 struct 或 `map[string]any`。

---

## 3. 43 表（含 2 张 FTS5 虚表）、显式双池与非重入 `WriteTx`

- **纯 Go SQLite WAL 显式双池（`CGO_ENABLED=0`，禁用 `dbresolver`）**：
  - 基于 `gorm.io/gorm`（`TranslateError: true`）+ `gorm/gen` + `ncruces/go-sqlite3/gormlite` + `pressly/goose/v3`；
  - **`WriterDB`**：固定 `MaxOpenConns = 1` + `_txlock=immediate` + `busy_timeout = 5000ms` + `foreign_keys = ON`；
  - **`ReaderDB`**：默认 `MaxOpenConns = 4` + `query_only = 1`；
  - **单引号 `sqliteDialector`**：保持 `Explain()` 字符串参数严格使用单引号 `'...'`，确保 `pkg/logger` 的 SQL 词法扫描器擦除参数字面量且保留双引号表/列名。
- **43 张表 + 2 张 FTS5 虚表规范 Schema 与生成规程**：`server/biz/dal/migrations/`（`00001_init.sql`、`00002_memory_fts5_and_governance.sql`、`00003_session_prompt_freeze_and_delta.sql`）精确定义 **43 张表 + 2 张 FTS5 虚表（`memory_chunks_fts`、`session_chunks_fts`）**（含严格扁平 `work_items`、无 `cancel_on` 列的 `event_waits` 同事务 `ResolveMatchingInTx` 提前结算、以及 `delegation_tasks.active_dispatch_id` 单写围栏）。表结构调整后同步手工模型 `biz/dal/model/*.go` 并运行 `bash server/script/gen_dal.sh` 重生成 `biz/dal/query/*.gen.go`（严禁手改生成物）。
- **非重入 `WriteTx` 四条铁律**：① `WriteTx` 回调内**只能使用入参 `tx *query.Query`**，严禁嵌套调用 `db.WriteTx` 导致单连接自锁；② 业务变更与 `OutboxEvent` 同事务写入 `change_events`，提交后在 `writePublishMu` 锁内经 `SetOnCommittedChange` 单调广播（回调内禁反向写库）；③ 写事务内禁做网络/LLM/子进程/大文件慢 IO（`>100ms` 触发 `db_slow_transaction` 告警）；④ 时间戳比较统一经 `dal.ParseISO` 解析，所有查询必传 `.WithContext(ctx)`。

---

## 4. 34 码扁平 RFC 9457、`X-Trace-ID` 与 `server/pkg/logger` 日志规范

- **34 个 `domain.reason` 错误码与跨栈同步**：生产代码仅允许使用 `server/pkg/errno/catalog.go` 注册的 **34 个错误码**（`no-unregistered-errno` / `errno-owner-boundary` / `no-orphan-errno`），与 `docs/openapi.json` 及前端 `client/packages/app/src/lib/errors.ts` 中英双语词典经 `errno-client-sync` 强制 1:1 对齐；所有 HTTP 错误统一走 `pack.Error` / `middleware.WriteError`（`no-raw-http-error-write`）输出 14 字段扁平 RFC 9457 `ProblemDetail`（`application/problem+json`），全 2xx–5xx 响应必带 `X-Trace-ID`，内部 `Diagnosis`、原始 `cause` 与 5xx 堆栈严禁漏入 HTTP JSON。
- **`server/pkg/logger` 单行 `ctx` 日志与「95% 业务错误零手写日志」准则**：
  - `ello-server serve` 启动即挂载 `pkg/logger`（底层 `go.uber.org/zap` + `lumberjack.v2` 轮转 `$ELLO_HOME/logs/ello-server.jsonl` 20MiB×5 与 `ello-error.jsonl` 10MiB×3 + `stderr` 镜像 + 环境变量驱动的可选 `otelzap` OTLP 异步批推 + Hertz/GORM[`SlowThreshold=200ms`]/`slog` 适配 + 双层 `SecretRedactor`）。
  - 在请求或任务入口使用写时复制 `ctx = logger.With(ctx, "bot_id", botID, "session_id", sid)` 绑定上下文字段；确需打日志时使用单行 `logger.Info(ctx, "msg", "k", v)` / `logger.WarnErr(ctx, err, "msg")` / `logger.ErrorErr(ctx, err, "msg")`（自动附带活跃 OTel `trace_id` 与 `span_id`）。
  - **禁止 `log + return err` 重复刷屏**：**95% 的同步业务与协议错误在 `dal`/`service`/`handler` 层严禁手写 `logger.Error`！** 只需构造或包装 `pkg/errno` 错误（如 `errno.InternalError.WithCause(err).WithDiagnosis(...)` 或 `fmt.Errorf("...: %w", err)`）直接向上 `return`——`errno` 在 5xx 首次构造处已用定长 `[16]uintptr` **零堆分配**捕获第一现场栈帧，最终由最外层 `middleware.WriteError` 单点完成延迟符号化、脱敏与 `ello-error.jsonl` 落盘。仅在**守护进程启停阶段、无 HTTP 响应出口的后台异步协程（必须使用 `gopool.CtxGo`）、慢事务/限流降级告警**处主动记录结构化日志。

---

## 5. 跨平台安全清单、测试门禁与 L1/L2 真机规范

- **跨平台安全硬核查项**：
  1. **`pkg/safefs`（Go 1.25 `os.OpenRoot`）**：剥离并拒绝 Windows 扩展前缀（`\\?\`、`\\.\`、`\\?\UNC\`）、盘符相对路径（`C:foo`）、根相对路径（`\sub`）、NTFS 备用数据流（`::$DATA` / `:stream`）、段尾点号或空格（`api.token.`）及 Windows 保留设备名（`CON`/`PRN`/`AUX`/`NUL`/`COM1..9`/`LPT1..9`）；通过 `os.Lstat` + 重解析点属性同时拦截 POSIX 软链与 Windows NTFS Directory Junction。
  2. **`pkg/proc.TreeGuard`**：POSIX 独立进程组（`PGID`）与 Windows Win32 Job Object 整树回收；妥善处理重复附加句柄防误杀，且在强杀进程树前严禁持有管道写背压锁；Windows `bash` 工具严禁落入逃逸 Job Object 的 WSL 桩 `System32\bash.exe` / `WindowsApps\bash.exe`。
  3. **`pkg/envguard` & `pkg/netguard`**：子进程启动前剥离宿主机 `ELLO_API_TOKEN` 与全部 `*_API_KEY`/`*_SECRET`/`*_TOKEN`；`file://` URI 严格单次解码；出站 URL 拦截私网/元数据 SSRF 与非回环明文凭据传输；外部 CLI 提示词一律走 `stdin`，`argv` 动态参数强制 `--flag=value` 并拒绝前导 `-`。
- **本地验证、可选云端加速与 L1/L2/L3 真机铁律**：
  - 提交前必过：`make pre-pr` / `make openapi`（二次运行 0 diff）、`bash server/script/check_arch.sh`（26 条 `archcheck` + `skillgen --check` + `golangci-lint fmt --diff`）、双系统 `golangci-lint run ./...`（`GOOS=darwin`/`linux` 与 `GOOS=windows`）、双模块 `go test -race -count=1 ./...` 与 `CGO_ENABLED=0` `bash server/script/build.sh`。
  - 测试卫生：按业务域就近建 `*_test.go`，定时与超时统一用 Go 1.25 `testing/synctest`（**零固定 `time.Sleep`**），测试监听固定 `127.0.0.1:0`，临时主目录同时注入 `t.Setenv("HOME", tmp)` 与 `t.Setenv("USERPROFILE", tmp)`。若开发者个人环境配置了可选的 `go-test-cloud` 远端测试执行工具，可用于大批量包回归加速，但仓库内一切代码、配置与文档**严禁写入任何私有内网/Tailscale IP、私有域名或个人云项目名称**（远端权威双平台回归以 `.github/workflows/go-server.yml` 的 `ubuntu-latest` + `windows-latest` 为准）。
  - **强制真机 Live Test**：凡改动 HTTP、SSE、WebSocket、Harness、权限或运行时的 PR，**严禁仅凭 Mock 单测放行**——必须在隔离临时 `ELLO_HOME`（绝不写入宿主机 `~/.claude` / `~/.codex` / `~/.ello`）下编译真实 `ello-server` 与 `ello` 执行 **`L1`**（`go test -tags live_l1 ./tests/live/...` + `./scripts/run-smoke.sh`）；触及 Agent 循环、引擎协议、Prompt 或压缩时加跑 **`L2`**（`ELLO_LIVE_LLM=1` 真模型回声）；触及跨端桌面协议时加跑 **`L3`**（`./scripts/run-electron-smoke.sh`），并在交付记录中留存真实输出与精确 PID 清场证明。
