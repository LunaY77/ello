# 配置加载、35 项错误码、Zap+OTLP 日志与可观测性

本篇完整定义 `ello-server` 的 YAML 与环境变量分层配置真值表、`server/pkg/errno/` **全部 35 个 `domain.reason` 错误码**与 14 字段扁平 RFC 9457 信封、`server/pkg/logger/` 基于 `go.uber.org/zap` 的双文件轮转 + OTLP 异步导出 + `[16]uintptr` 零分配 5xx 采栈架构、双层 `SecretRedactor` 脱敏、OpenTelemetry / Langfuse 追踪导出及常驻运维部署方案。核心源码位于 `server/pkg/{configs,errno,logger,eventbus,tracer}/`、`server/cmd/ello-server/logging.go`、`server/biz/middleware/` 与 `deploy/`。关联阅读：[系统总览](../architecture/overview.md) · [控制面架构](../backend/control-plane.md) · [AX-First CLI 架构](../backend/cli-ax-and-skills-architecture.md) · [设置、用量与供应商额度](../features/13-settings-usage-and-provider-quota.md)。

---

## 1. 分层配置加载与 YAML / 环境变量真值表

控制面配置由 `server/pkg/configs/` 与 `server/biz/app/` 解析，严格执行 **`命令行标志（CLI Flags） > 环境变量（Env） > YAML 配置文件（--config / ELLO_CONFIG） > 内置默认值`** 四级覆盖，并在绑定端口与打开数据库前运行 `Config.Validate()` 实施启动强校验。

> **唯一配置契约源提醒**：所有配置字段名与环境变量均以 `server/pkg/configs/configs.go` 为准（默认监听 `127.0.0.1:18421`、默认数据根 `~/.ello`）。**所有上游模型 API Key、Langfuse 密钥以及远端 OTLP 日志导出的端点与鉴权凭据仅从环境变量加载，绝不写入 YAML 配置文件模板。**

### 1.1 标准 YAML 配置结构与 `Validate()` 硬约束

```yaml
server:
  addr: "127.0.0.1:18421"          # 必填非空；默认 --refuse-public=true 拒绝直接绑定公网网卡
  mode: "dev"                      # dev | prod | test（DefaultConfig 与 conf/dev.yaml 默认 dev；conf/prod.yaml 为 prod）
  sse_heartbeat_interval_ms: 15000 # 强校验 > 0：Global/Session SSE ': ping' 半开连接探测周期
  read_timeout_ms: 30000           # HTTP 请求头/体读超时（毫秒；Hijack WS 与 SSE 写流不受此截断）
  write_timeout_ms: 0              # 固定 0：不截断长连接 SSE 响应写出
  max_body_bytes: 10485760         # 全局默认请求体上限 10 MiB（中间件缺省兜底 25 MiB，宿主产物路由 50 MiB）

database:
  path: "~/.ello/ello.db"          # 必填非空；传 --data-dir 时默认派生为 <data-dir>/ello.db
  writer_max_open_conns: 1         # 强校验 == 1：SQLite WAL 单写连接池铁律，非 1 直接拒绝启动
  reader_max_open_conns: 4         # 强校验 >= 1：SQLite WAL 只读快照并发连接池容量
  busy_timeout_ms: 5000            # SQLite 锁等待上限（毫秒）
  slow_tx_warn_ms: 100             # WriteTx 超时输出 event_name="db_slow_transaction" 慢事务告警

telemetry:
  service_name: "ello-server"      # OTel Resource service.name（同时供 Span 与 OTLP Log 复用）
  exporter: "none"                 # none | file | langfuse | both
  content_policy: "metadata"       # none | metadata | full
  otlp_endpoint: ""                # Trace OTLP 端点（留空且无 LANGFUSE_* 时走零开销 No-op）
  file_dir: ""                     # 本地 Trace JSONL 目录（默认 <data-dir>/traces）

log:
  level: "info"                    # 校验枚举：debug | info | warn | error | dpanic | panic | fatal
  dir: ""                          # 留空默认派生为 <data-dir>/logs
  console: true                    # 是否同时向 stderr 镜像输出（绝不写 stdout）
  console_format: "console"        # 校验枚举：console | json
  max_size_mb: 20                  # ello-server.jsonl 单文件轮转阈值（MiB，校验 >= 0）
  max_backups: 5                   # ello-server.jsonl 保留 gzip 备份份数
  error_max_size_mb: 10            # ello-error.jsonl 单文件轮转阈值（MiB）
  error_max_backups: 3             # ello-error.jsonl 保留 gzip 备份份数
  max_age_days: 0                  # 旧归档按天清理阈值（0 表示仅按份数清理）
```

### 1.2 环境变量与 CLI 标志分层优先级全表

| 配置域 | CLI 标志 | 环境变量（按从左到右优先级） | 默认回退值与安全规则 |
| :--- | :--- | :--- | :--- |
| **数据与配置路径** | `--data-dir` | `ELLO_DATA_DIR` > `ELLO_HOME` | `~/.ello`（前导 `~` 展开但保留 `..` 供 `safefs` Fail-Closed 拦截） |
| | `--config` | `ELLO_CONFIG` | `conf/dev.yaml`（显式指定但文件缺失时立即报错退出） |
| | `--db` | `ELLO_DB_PATH` | `<data-dir>/ello.db`（测试支持 `:memory:` 独立命名 VFS） |
| **控制面网络与凭据** | `--addr` | `ELLO_SERVER_ADDR` | YAML `server.addr` > `127.0.0.1:18421` |
| | `--token` | `ELLO_API_TOKEN`（CLI 兼容 `ELLO_TOKEN`） | `<data-dir>/api.token`（`0600` / Windows SID DACL） |
| | `--pairing-endpoint` | `ELLO_PAIRING_ENDPOINT` | 覆盖 `ello://pair` 配对链接中的可达地址 |
| | — | `ELLO_CONNECTOR_KEY` | 覆盖连接器凭据库 AES-256-GCM 主密钥（默认 `<data-dir>/connector.key`） |
| **Agent 子进程注入** | `--base-url` / `--run-token` | `ELLO_URL`、`ELLO_RUN_TOKEN`、`ELLO_CLI_PATH`、`ELLO_BUNDLED_CLI_PATH` | 检测到任一运行标记即启用 Fail-Closed 回环隔离，严禁回退读 `api.token` |
| **本地结构化日志** | — | `ELLO_LOG_LEVEL` > YAML `log.level` | `info` |
| | — | `ELLO_LOG_DIR` > YAML `log.dir` | `<data-dir>/logs` |
| | — | `ELLO_LOG_CONSOLE` > YAML `log.console` | `true`（仅写 `stderr`） |
| | — | `ELLO_LOG_CONSOLE_FORMAT` > YAML `log.console_format` | `console` |
| **OTLP 远端日志导出**<br>*(仅环境变量驱动)* | — | `ELLO_OTLP_LOGS_ENDPOINT` > `ELLO_LOG_OTLP_ENDPOINT` > `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` > 通用端点（`ELLO_OTLP_ENDPOINT` > `OTEL_EXPORTER_OTLP_ENDPOINT` > `ELLO_TELEMETRY_OTLP_ENDPOINT`，自动补 `/v1/logs`） | 留空时彻底关闭远端日志导出（零后台协程、零网络请求） |
| | — | `ELLO_OTLP_BEARER_TOKEN`、`ELLO_OTLP_HEADERS` > `OTEL_EXPORTER_OTLP_LOGS_HEADERS` > `OTEL_EXPORTER_OTLP_HEADERS` | 自动经 `netguard` 禁止非回环明文 `http://` 传凭据，并自动注册进 `SecretRedactor` |
| | — | `ELLO_OTLP_LOGS_LEVEL`、`ELLO_OTLP_LOGS_INSECURE` / `ELLO_OTLP_INSECURE`、`ELLO_OTLP_LOGS_GZIP` | 独立控制远端上报最低级别、回环/私网明文开关与 gzip 压缩 |
| **Trace 与模型密钥**<br>*(仅环境变量驱动)* | — | `LANGFUSE_BASE_URL` / `LANGFUSE_HOST`、`LANGFUSE_PUBLIC_KEY`、`LANGFUSE_SECRET_KEY`、`ELLO_TELEMETRY_EXPORTER`、`ELLO_TELEMETRY_CONTENT_POLICY`、`ELLO_TELEMETRY_FILE_DIR` | 对接 Langfuse OTLP 追踪或本地 `traces/` JSONL |
| | — | `OPENAI_API_KEY`、`OPENAI_BASE_URL`、`ANTHROPIC_API_KEY`、`GEMINI_API_KEY` / `GOOGLE_API_KEY`、`KIMI_API_KEY`、`GH_TOKEN` / `GITHUB_TOKEN` | 按需供 `native` 模型层与 GitHub 连接器消费 |

---

## 2. `server/pkg/errno` 35 个错误码、扁平 RFC 9457 与内部 3 轴诊断

### 2.1 14 字段扁平 RFC 9457 `ProblemDetail`、全响应 `X-Trace-ID` 与内部 `Diagnosis`

所有 HTTP 错误响应、Per-Session SSE `error` 事件帧与 `ello` CLI `stderr` 输出共享同一个 14 字段顶层扁平结构体 `errno.ProblemDetail`（响应头 `Content-Type: application/problem+json; charset=utf-8`）：

```json
{
  "type": "urn:ello:error:common.revision_conflict",
  "title": "Revision Conflict",
  "status": 409,
  "detail": "Resource was modified concurrently; reload the latest revision before retrying.",
  "instance": "/v1/items/witem_01JEXAMPLE",
  "code": "common.revision_conflict",
  "origin": "client",
  "retryable": true,
  "retry_after_seconds": 1,
  "hint": "Fetch the latest snapshot via GET and retry with updated expected_revision.",
  "request_id": "req_01JEXAMPLE",
  "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
  "fields": [{"path": "/expected_revision", "reason": "stale", "message": "expected 3, current is 4"}],
  "details": {"current_revision": "4"}
}
```

三条跨层错误与追踪铁律：
1. **全 HTTP 响应回写 `X-Trace-ID` 与 `X-Request-ID`**：`middleware.TraceID()` 在每一个 HTTP 响应（涵盖全部 `2xx`、`3xx`、`4xx`、`5xx`）头中写入 32 位小写十六进制 OTel `X-Trace-ID`（绝不侵入篡改 `2xx` JSON 响应体）；429 与带退避的 503 同时写入整数秒 `Retry-After` 响应头。
2. **内部 3 轴 `Diagnosis` 严格内外隔离**：每个 `*errno.Error` 在内部携带低基数三轴诊断元数据——**8 类 `Category`**（`validation`、`auth`、`policy`、`conflict`、`storage`、`runtime`、`upstream`、`internal`）× **10 个执行阶段**（`http_bind`、`auth_gate`、`policy_guard`、`service`、`dal_tx`、`git_fs`、`harness_exec`、`tool_call`、`connector_io`、`stream_bus`）× **`Reason` / `Op` / `Provider`**，外加原始 `cause` 链与 5xx 堆栈快照。这些内部字段**仅输出到服务端结构化日志与 OTel Span 属性，绝不序列化进公开 HTTP JSON**。
3. **4xx 免污染服务端 SLA 与上游鉴权 `502` 边界**：`WriteError` 对 `< 500` 的已知客户端错误显式调用 `span.SetStatus(codes.Ok, "")`，阻断框架钩子把客户端 4xx 标成服务端 Span Error；外部模型或连接器凭据失效统一返回 `502`（`harness.auth_required` / `connector.auth_error`，`origin: "upstream"`），绝不返回 `401` 误踢掉用户的控制面登录态。

### 2.2 全部 35 个 `domain.reason` 错误码完整真值表（`server/pkg/errno/catalog.go`）

> 统计校验：`common` 17 + `auth` 4 + `workspace` 3 + `session` 2 + `collab` 1 + `browser` 1 + `connector` 1 + `harness` 5 + `host` 1 = **精确 35 项**（由 `archcheck` `errno-client-sync` 强制与 `docs/openapi.json`、`cli` 及前端 `src/lib/errors.ts` 中英双语词典 100% 同步）。

| # | 归属域 | Go `errno.Spec` 标识符 | 稳定错误码 (`code`) | HTTP | `origin` | `retryable` | CLI 退出码 | 默认 `Category` |
| :-: | :--- | :--- | :--- | :-: | :---: | :---: | :-: | :--- |
| 1 | `common` (17) | `InvalidRequest` | `common.invalid_request` | 400 | `client` | `false` | 2 | `validation` |
| 2 | `common` | `ValidationError` | `common.validation_error` | 422 | `client` | `false` | 2 | `validation` |
| 3 | `common` | `PolicyBlocked` | `common.policy_blocked` | 403 | `client` | `false` | 3 | `policy` |
| 4 | `common` | `NotFound` | `common.not_found` | 404 | `client` | `false` | 4 | `validation` |
| 5 | `common` | `MethodNotAllowed` | `common.method_not_allowed` | 405 | `client` | `false` | 2 | `validation` |
| 6 | `common` | `Conflict` | `common.conflict` | 409 | `client` | `false` | 5 | `conflict` |
| 7 | `common` | `RevisionConflict` | `common.revision_conflict` | 409 | `client` | **`true`** | 5 | `conflict` |
| 8 | `common` | `ResourceBusy` | `common.resource_busy` | 409 | `client` | **`true`** | 5 | `conflict` |
| 9 | `common` | `IdempotencyConflict` | `common.idempotency_conflict` | 409 | `client` | `false` | 5 | `conflict` |
| 10 | `common` | `PayloadTooLarge` | `common.payload_too_large` | 413 | `client` | `false` | 2 | `validation` |
| 11 | `common` | `UnsupportedMedia` | `common.unsupported_media` | 415 | `client` | `false` | 2 | `validation` |
| 12 | `common` | `RateLimited` | `common.rate_limited` | 429 | `client` | **`true`** | 6 | `policy` |
| 13 | `common` | `UpstreamRateLimited` | `common.upstream_rate_limited` | 429 | `upstream` | **`true`** | 6 | `upstream` |
| 14 | `common` | `InternalError` | `common.internal_error` | 500 | `system` | `false` | 1 | `internal` |
| 15 | `common` | `UpstreamError` | `common.upstream_error` | 502 | `upstream` | **`true`** | 6 | `upstream` |
| 16 | `common` | `ServiceUnavailable` | `common.service_unavailable` | 503 | `system` | **`true`** | 6 | `runtime` |
| 17 | `common` | `Timeout` | `common.timeout` | 504 | `system` | **`true`** | 6 | `runtime` |
| 18 | `auth` (4) | `AuthUnauthenticated` | `auth.unauthenticated` | 401 | `client` | `false` | 3 | `auth` |
| 19 | `auth` | `AuthPairingInvalid` | `auth.pairing_invalid` | 401 | `client` | `false` | 3 | `auth` |
| 20 | `auth` | `AuthForbidden` | `auth.forbidden` | 403 | `client` | `false` | 3 | `auth` |
| 21 | `auth` | `AuthHostTokenRequired` | `auth.host_token_required` | 403 | `client` | `false` | 3 | `auth` |
| 22 | `workspace` (3) | `WorkspaceInvalidPath` | `workspace.invalid_path` | 400 | `client` | `false` | 2 | `validation` |
| 23 | `workspace` | `WorkspacePathForbidden` | `workspace.path_forbidden` | 403 | `client` | `false` | 3 | `policy` |
| 24 | `workspace` | `WorkspaceGitError` | `workspace.git_error` | 400 | `client` | `false` | 2 | `runtime` |
| 25 | `session` (2) | `SessionRunCancelled` | `session.run_cancelled` | 409 | `client` | `false` | 1 | `runtime` |
| 26 | `session` | `SessionStopUnknown` | `session.stop_unknown` | 503 | `system` | **`true`** | 6 | `runtime` |
| 27 | `collab` (1) | `CollabAlreadyResolved` | `collab.already_resolved` | 409 | `client` | `false` | 5 | `conflict` |
| 28 | `browser` (1) | `BrowserDriverError` | `browser.driver_error` | 502 | `upstream` | **`true`** | 6 | `upstream` |
| 29 | `connector` (1) | `ConnectorAuthError` | `connector.auth_error` | 502 | `upstream` | `false` | 3 | `upstream` |
| 30 | `harness` (5) | `HarnessAuthRequired` | `harness.auth_required` | 502 | `upstream` | `false` | 3 | `upstream` |
| 31 | `harness` | `HarnessModelUnavailable` | `harness.model_unavailable` | 503 | `upstream` | **`true`** | 6 | `upstream` |
| 32 | `harness` | `HarnessPolicyViolation` | `harness.policy_violation` | 403 | `upstream` | `false` | 3 | `policy` |
| 33 | `harness` | `HarnessContextOverflow` | `harness.context_overflow` | 422 | `client` | `false` | 2 | `validation` |
| 34 | `harness` | `HarnessExecutionError` | `harness.execution_error` | 502 | `upstream` | **`true`** | 6 | `upstream` |
| 35 | `host` (1) | `HostUnavailable` | `host.unavailable` | 503 | `upstream` | **`true`** | 6 | `upstream` |

---

## 3. `server/pkg/logger` 结构化日志架构深潜

### 3.1 为什么在 `go.uber.org/zap` 上封装极薄 `ctx` `[]zap.Field` 层

直接使用裸 `*zap.Logger` 时，要在十几层调用栈中一路透传 `bot_id`、`session_id`、`run_id`、`request_id` 并自动绑定当前活跃的 OpenTelemetry `trace_id` / `span_id`，要么得把 `*zap.Logger` 塞进每个函数签名，要么每处打印都要手抄五六个重复字段；而直接使用标准库 `slog` 又缺少高性能多路 `zapcore.NewTee` 扇出与成熟的 `otelzap` 桥接。

`server/pkg/logger/` 直接构建在 `go.uber.org/zap` 之上，仅增加一层零反射负担的 **`context.Context` 写时复制（Copy-on-Write）`[]zap.Field` 传播层**：
- **`logger.With(ctx, "bot_id", botID, "run_id", runID)`**：通过 `mergeFieldsCOW` 创建容量严格裁剪（`buf[:len(buf):len(buf)]`）的全新 `[]zap.Field` 切片并按同名键“后写覆盖”去重；父协程从同一个 `ctx` 派生出多个并发子协程各自 `logger.With` 时，**绝对不会共享或踩踏底层数组**；
- **单行调用自动注入链路 ID**：业务代码只需单行 `logger.Info(ctx, "run started", "harness", h)` 或 `logger.WarnErr(ctx, err, "webhook retry")`，`collectCallFields` 自动从 `ctx` 提取活跃 OTel `trace_id`（32-hex）与 `span_id`（16-hex）、合并 `ctx` 字段并同步注入 `otelContextField(ctx)` 供远端 OTLP 日志与分布式 Trace 无缝关联。

### 3.2 多路 `zapcore.NewTee` 扇出、三大框架统一收编与 `[16]uintptr` 边界采栈

```mermaid
flowchart LR
    subgraph Producers["统一日志生产源"]
        Biz["业务代码 · logger.Info / WarnErr / ErrorErr (ctx COW []zap.Field)"]
        HertzLog["Hertz 框架 · NewHertzLogger (source='hertz')"]
        GormLog["GORM SQLite · NewGormLogger (source='sqlite' · SlowThreshold=200ms · 单引号词法擦除)"]
        SlogBridge["标准库 log/slog · NewSlogHandler (source='slog')"]
    end

    Redact["newRedactingCore · 字段键名 + 文本值双重脱敏 (零修改调用方切片/Map)"]

    subgraph Sinks["zapcore.NewTee 四路输出汇 (独立级别门控)"]
        FileAll["1. ello-server.jsonl · lumberjack.v2 (默认 INFO+ · 20MiB × 5 gzip · 0600)"]
        FileErr["2. ello-error.jsonl · lumberjack.v2 (固定 ERROR+ · 10MiB × 3 gzip · 0600)"]
        Stderr["3. Console stderr · console 或 json 编码 (绝不污染 stdout)"]
        OTLP["4. 可选 otelzap + BatchProcessor + otlploghttp (netguard 防护 · 5s 超时)"]
    end

    Biz & HertzLog & GormLog & SlogBridge --> Redact --> FileAll & FileErr & Stderr & OTLP
```

四项核心实现机制：
1. **双文件独立轮转与跨平台句柄释放（`pkg/logger/sink.go`）**：基于 `gopkg.in/natefinch/lumberjack.v2` 在 `$ELLO_HOME/logs/` 下同时维护全量日志 `ello-server.jsonl`（默认 `20 MiB × 5` gzip）与纯错误日志 `ello-error.jsonl`（仅收录 `ERROR+`，默认 `10 MiB × 3` gzip，使故障检索无需扫描数百兆常规流水）；每次新建与轮转均强制收敛为当前用户独享权限（Unix `0600` / Windows 用户 SID DACL），停机 `Shutdown(3s)` 显式关闭文件句柄释放 Windows 文件锁。
2. **异步 OTLP/HTTP 日志导出（`pkg/logger/otlp.go`）**：基于 `otelzap` + `sdk/log.BatchProcessor` + `otlploghttp`；未设置端点环境变量时零初始化；启用时经 `netguard` 校验目标 URL、设置 `5s` 单批导出超时并关闭 SDK 内部阻塞重试，远端观测后端宕机时绝不拖慢主服务。
3. **Hertz / GORM / `slog` 全收编**：`initServeLogger` 启动即接管 `hlog.SetLogger` 与 `slog.SetDefault`；`dal.Open` 为读写双池挂载 `NewGormLogger`（默认 `SlowThreshold = 200ms`、`IgnoreRecordNotFoundError = true`），结合 `sqliteDialector` 单引号包装与 `scrubSQLStringLiterals` 词法扫描，擦除慢 SQL 中的用户文本参数同时保留双引号表名与列名。
4. **`[16]uintptr` 零堆分配 5xx 采栈与边界单点落盘**：`errno.stackCapture` 与 `logger.StackTrace` 内联定长数组 `[16]uintptr`（`MaxStackDepth = 16`），在 `5xx` 错误首次构造处调用 `runtime.Callers` **零堆内存分配**记录栈指针；中间 `service` 与 `handler` 层只管用 `fmt.Errorf("...: %w", err)` 向上返回，仅在最外层 HTTP 出口 `middleware.WriteError`（或后台协程边界）延迟调用一次 `FormatStack()` 解析符号并写入 `ello-error.jsonl`，彻底根治一处报错在各层重复打印四五遍日志的噪音灾难。

### 3.3 离线日志检索 `ello logs` 与健康自检 `ello doctor`

- **`ello logs`（宿主专属，纯离线直读本地 `.jsonl` 与 `.gz` 归档）**：
  ```bash
  # 按 Trace ID 跨全量与轮转归档定位单次请求完整链路
  ello logs --trace-id 4bf92f3577b34da6a3ce929d0e0e4736
  # 仅扫描 ello-error.jsonl 查看最近 30 分钟的 ERROR+ 记录
  ello logs --errors --since 30m --tail 50
  ```
  完整支持 `--errors`、`--trace-id`（别名 `--trace`）、`--request`、`--run`、`--session`、`--level`、`--event`、`--since`（相对时长如 `15m` 或 RFC3339）、`--tail`（`1..1000`，默认 `50`）与 `--cursor`，拒绝软链并自动按 `16 KiB` 边界分页。
- **`ello doctor [--ping]`**：一站式离线核验数据目录沙箱、`run/server.json` 活体 PID、凭据信任边界、`log_health`（日志目录权限、总大小、OTLP 配置就绪度、最近 10 分钟错误与 Panic 计数）以及可选 `/healthz` 在线探活：
  ```json
  {"ok":true,"mode":"host","data_dir":"~/.ello","base_url":"http://127.0.0.1:18421","local_endpoint":true,"discovery":{"found":true,"path":"~/.ello/run/server.json","url":"http://127.0.0.1:18421","pid":12345,"alive":true},"credentials":{"source":"local_api_token","present":true,"boundary":"same_os_uid_local_trust"},"server":{"checked":true,"reachable":true,"version":"0.1.0"}}
  ```

---

## 4. 双层 `SecretRedactor`、OTel/Langfuse 追踪与运维部署

### 4.1 文本级 + 字段级双层 `SecretRedactor`

`server/pkg/eventbus/` 与 `server/pkg/logger/redact.go` 在所有日志 Core、SSE 总线、Panic 恢复钩子与 OTel Span 出口前置执行双层清洗：
- **字段键名掩码**：命中 30 个精确敏感键名或 14 类敏感后缀（`_token`、`_secret`、`_password`、`_api_key`、`_cookie`、`_credential` 等）时直接将字段值替换为 `[REDACTED]`，同时**白名单豁免 `input_tokens`、`output_tokens`、`max_tokens`、`token_count` 等计量字段**，确保大模型 Token 成本统计不被误杀；
- **文本动态字典与特征擦除**：启动加载的 `api.token` / `connector.key`、环境变量中的 `ELLO_OTLP_BEARER_TOKEN` / `LANGFUSE_*` / OTLP 敏感请求头，以及 `RunTokenStore` 每次签发的 `ert_*` 令牌均实时写入 `InMemorySecretRegistry`，叠加 PEM 私钥、JWT、URL `userinfo` 账密与各厂商 `sk-*` / `AIza*` 正则替换。

### 4.2 OpenTelemetry 追踪导出与 Langfuse 接入（`server/pkg/tracer/`）

- **四档 `Exporter` 模式**：`none`（默认，不启动 OTel SDK 批处理协程，零运行时损耗）、`file`（按 UTC 日写入 `$ELLO_HOME/traces/traces-YYYY-MM-DD.jsonl`，权限 `0600`）、`langfuse`（OTLP HTTP 推送至 `/api/public/otel/v1/traces` 并附 `x-langfuse-ingestion-version: 4` 请求头，本地可通过 `make langfuse-up` 一键拉起 `127.0.0.1:3000` 调试栈）、`both`（本地文件与远端同时导出）。
- **三档 `ContentPolicy`**：`none`（仅拓扑与耗时）、`metadata`（默认推荐：记录模型名、TTFT、Token 细分、工具名与审批等待时长）、`full`（附加经 `SpanAttributeRedactor` 深度清洗的提示词与工具输入输出）。
- **健康查询与离线报表**：在线请求 `GET /v1/observability/status` 查看 `ExportHealth`（已导出/失败/丢弃 Span 计数）；离线运行 `ello-server telemetry export --format json|jsonl|csv` 导出成本与质量评分明细。

### 4.3 常驻运维部署方案（`deploy/`）

| 部署形态 | 模板目录 | 适用场景与核心安全配置 |
| :--- | :--- | :--- |
| **Linux Docker** | `deploy/docker/` | 无桌面 Linux 服务器常驻运行：Go 1.25 `CGO_ENABLED=0` 多阶段构建 `ello-server` + `ello`，以非 root `10001:10001` 运行，`/data` 命名卷持久化 41 表 SQLite 与 `logs/ello-server.jsonl`，宿主机仅绑定 `127.0.0.1:18421` 配合 SSH 隧道或 TLS 反向代理访问（详见 `deploy/docker/README.md`） |
| **macOS `launchd`** | `deploy/launchd/` | macOS 主控机或远程 Mac 构建节点用户态 `LaunchAgents` 开机自启与崩溃拉起 |
| **Linux `systemd`** | `deploy/systemd/` | 原生 Linux 主机常驻守护单元（配置最小权限用户、工作目录与优雅 `SIGTERM` 超时） |

---

## 5. 关键工程取舍

1. **OTLP 远端凭据与 API Key 强制仅走环境变量、拒绝写入 YAML，对比全量单文件 YAML 配置**：
   - **备选路线**：允许在 `config.yaml` 中直接填写 `otlp_bearer_token` 与各家模型 `api_key` 以便单文件拷走即用。
   - **当前取舍**：开发者在排障贴配置、提交部署模板或备份配置目录时，YAML 文件被误发到工单或提交进 Git 的概率极高。将 YAML 严格限制为端口、连接池与轮转大小等非敏感结构参数，把所有凭据锁死在环境变量或 `0600` 独立密钥文件中，从配置加载层堵住了静态泄密渠道。
2. **5xx 创建处 `[16]uintptr` 零分配采栈 + HTTP 边界单点打印，对比业务层随处 `logger.Error` 后再 `return err`**：
   - **备选路线**：在 DAL、Service、Handler 每一层捕获到错误时都打一行 `logger.Error` 再往上抛。
   - **当前取舍**：层层打日志会让同一次数据库超时在错误日志里炸出四条内容雷同的记录，且外层直接拿 `runtime.Stack` 只能看到中间件栈而丢了最初报错行。在 `errno` 内部用栈上定长 `[16]uintptr` 记下第一现场 PC 地址、统一交由边界出口单次符号化落盘，既保留了精确到最初代码行的调用栈，又让 95% 的业务代码保持纯粹的错误返回。
