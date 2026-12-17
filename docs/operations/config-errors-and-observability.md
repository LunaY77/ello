# 配置体系、错误码、可观测性与部署

> **Agent 速查卡**
> - **源码入口**：`server/pkg/configs/configs.go`、`server/conf/{dev,prod,test}.yaml`、`server/biz/app/options.go`、`server/pkg/errno/{errno,codes}.go`、`server/pkg/eventbus/{redactor,redaction_patterns,span_redactor}.go`、`server/pkg/tracer/{tracer,exporters,health,scores}.go`
> - **权威契约与部署模板**：HTTP 错误响应信封与可观测接口以 [`docs/openapi.json`](../openapi.json) 为准；托管模板见 [Docker](../../deploy/docker/README.md)、[macOS launchd](../../deploy/launchd/README.md)、[Linux systemd](../../deploy/systemd/README.md) 与 [Magpie 插件](../../integrations/magpie/README.md)
> - **不可违反的边界**：YAML 配置校验强制 `writer_max_open_conns == 1`、`sse_heartbeat_interval_ms > 0`；全部 96 项控制面错误经 `pkg/errno` 统一转为安全 JSON 信封，绝不向客户端泄露内部堆栈或密钥；所有日志、SSE 帧与 OTel Span 属性必须经 `SecretRedactor` 脱敏
> - **验证命令**：`cd server && CGO_ENABLED=0 go test -count=1 ./pkg/configs/... ./pkg/errno/... ./pkg/eventbus/... ./pkg/tracer/...`

---

## 1. 分层配置系统（YAML + 环境变量 + 命令行标志）

控制面配置由 `server/pkg/configs/configs.go` 与 `server/biz/app/options.go` 统一加载，按 **命令行标志 > 进程环境变量 > YAML 配置文件（`--config` / `ELLO_CONFIG`） > 内置安全默认值** 合并，并在启动前执行强校验。

### 1.1 `server/conf/prod.yaml` 完整参考

```yaml
server:
  addr: "127.0.0.1:18421"          # 监听地址（支持 127.0.0.1:0 动态端口）
  mode: "prod"                     # dev | prod | test
  sse_heartbeat_interval_ms: 15000 # 必填 > 0，跨平台 SSE : ping 心跳间隔
  read_timeout_ms: 30000           # HTTP 读超时（毫秒）
  write_timeout_ms: 0              # 0 表示不限制长流写出
  max_body_bytes: 10485760         # 全局默认请求体上限（10 MiB）

database:
  path: "./data/ello.db"           # SQLite 控制库路径
  writer_max_open_conns: 1         # 强约束：SQLite WAL 写池必须严格为 1
  reader_max_open_conns: 4         # 强约束：>= 1，只读并发快照池
  busy_timeout_ms: 5000            # SQLite 锁等待超时（毫秒）
  slow_tx_warn_ms: 100             # 写事务超过阈值触发慢事务告警

telemetry:
  service_name: "ello-server"      # OTel service.name
  otlp_endpoint: ""                # 留空默认不启用 OTLP 导出（零开销）
```

### 1.2 常用环境变量与命令行覆盖

| 命令行标志 | 对应环境变量 | 作用 |
| :--- | :--- | :--- |
| `--config` | `ELLO_CONFIG` | 指定 YAML 配置文件路径 |
| `--db` | `ELLO_DB_PATH` | 覆盖 SQLite 数据库文件路径 |
| `--data-dir` | `ELLO_DATA_DIR` / `ELLO_HOME` | 指定运行时数据目录（`api.token`、`server_identity.json`、`sessions/`、`bots/`） |
| `--addr` | `ELLO_SERVER_ADDR` | 覆盖公开 Hertz 监听地址 |
| `--internal-addr` | `ELLO_INTERNAL_ADDR` | 覆盖本机 Internal Agent Bridge 地址（仅回环或 `unix://`） |
| `--token` | `ELLO_API_TOKEN` | 覆盖本机管理员 Bearer Token |
| `--ready-file` | — | 启动就绪后原子写入实际监听端口与地址（供桌面端与 E2E 探测） |
| `--json` | — | 所有 `ello-server` / `ello` / `ello-node` 子命令输出机器可读 JSON |

模型与渠道密钥只通过环境变量注入（例如 `OPENAI_API_KEY`、`ANTHROPIC_API_KEY`、`GEMINI_API_KEY`、`ELLO_FEISHU_APP_SECRET`、`LANGFUSE_SECRET_KEY`），绝不写入 YAML 或提交进 Git。

---

## 2. 统一错误码体系（`server/pkg/errno/` · 共 96 项）

所有业务错误使用 `errno.ErrNo` 定义，由 `server/biz/middleware/middleware.go` 的 `WriteError`（以及 `pack.Error`）统一输出规范 JSON 信封，并在 `429 RATE_LIMITED` 时自动附带 `Retry-After` 响应头：

```json
{
  "error": {
    "code": "REVISION_CONFLICT",
    "message": "Resource was modified concurrently; refresh and retry.",
    "retryable": true,
    "details": {}
  }
}
```

### 核心错误码分组速查（全量 96 项定义于 `server/pkg/errno/codes.go`）

| 类别 | 代表错误码（`Key`） | 典型 HTTP | 可重试 | 典型场景 |
| :--- | :--- | :---: | :---: | :--- |
| **通用与请求校验** | `INVALID_REQUEST`、`VALIDATION_ERROR`、`PAYLOAD_TOO_LARGE`、`RATE_LIMITED`、`INTERNAL_ERROR`、`SERVICE_UNAVAILABLE` | `400` / `413` / `422` / `429` / `500` / `503` | 视类别 | `StrictBinder` 字段/类型校验失败、请求体超限、限流或服务排水 |
| **认证、配对与权限** | `UNAUTHORIZED`、`MISSING_AUTH`、`PAIRING_CODE_INVALID`、`FORBIDDEN`、`HARD_BLOCKED_L3`、`TOS_VIOLATION`、`WORK_ITEM_SCOPE_FORBIDDEN` | `401` / `403` | 否 | Token/票据无效、设备被吊销、命中 L3 安全硬红线、Agy ToS 熔断、跨作用域越权 |
| **并发冲突与乐观锁** | `CONFLICT`、`REVISION_CONFLICT`、`ETAG_CONFLICT`、`IDEMPOTENCY_CONFLICT`、`DIFF_STALE`、`RUN_ACTIVE`、`STALE_DISPATCH` | `409` | 除幂等与过期派发外可重试 | 并发修改版本过期、文件 ETag 冲突、Diff 过期、会话已有活跃 Run、Swarm 过期回写 |
| **资源与工作项约束** | `RESOURCE_NOT_FOUND`、`ITEM_TREE_DEPTH_EXCEEDED`、`ITEM_DEPENDENCY_CYCLE`、`ITEM_HIERARCHY_CYCLE` | `400` / `404` / `409` | 否 | 实体不存在、工作项嵌套超 3 层或存在依赖环 |
| **工作区、Git 与工作流** | `GIT_ERROR`、`WORKFLOW_CLI_COMPLIANCE_VIOLATION`、`WORKFLOW_INVALID_SCHEDULE` | `400` / `422` | 否 | Git 子进程失败、个人订阅制外部 CLI 高频/并行违规、Cron 非法 |
| **宿主桥接与浏览器** | `DESKTOP_HOST_UNAVAILABLE`、`BROWSER_HANDOFF_ACTIVE`、`BROWSER_EXPECTED_URL_MISMATCH`、`BROWSER_DRIVER_ERROR` | `409` / `502` / `503` | 视类别（`DESKTOP_HOST_UNAVAILABLE` / `BROWSER_DRIVER_ERROR` 可重试） | 无在线桌面宿主执行 `computer_*`、浏览器处于人工接力中、标签页 URL 不匹配或驱动执行失败（注：`browser.handoff_required` 为单会话 SSE 事件，而非 HTTP 错误码） |

领域无关工具箱 `server/pkg/agent/errors.go` 另维护独立错误类别（配置、认证、限流、超时、上下文溢出、工具失败、取消），在 `biz/service/harness` 边界统一映射为控制面 `errno.ErrNo`。

---

## 3. 结构化日志与全链路脱敏

- **标准 `log/slog` + 请求上下文**：Hertz 中间件为每条请求分配 `X-Request-ID` 并透传 W3C `traceparent` / `tracestate`，在日志中串联 `request_id`、`trace_id`、`session_id`、`run_id`、`bot_id`。
- **Panic 防护与脱敏**：
  - HTTP 入口经 `mw.RecoveryWithHook` 捕获异常；异步协程池在启动期注册 `gopool.SetPanicHandler`，任何协程异常都不会击穿整个守护进程；
  - 所有异常堆栈、日志文本、外发 SSE 帧与 OTel Span 属性均经 `server/pkg/eventbus/redactor.go`（`SecretRedactor` + `SpanRedactor`）实时脱敏，屏蔽动态注册密钥与高危凭据特征。

---

## 4. OpenTelemetry 追踪与 Langfuse v4 集成

`server/pkg/tracer/` 结合 `github.com/hertz-contrib/obs-opentelemetry/tracing` 提供低开销全链路追踪：

- **三种导出模式（`tracer.ExporterKind`）**：
  - `none`（默认）：零外部导出开销；
  - `file`：将脱敏后的 Span 写入本地 JSONL 文件（`$ELLO_HOME/traces/`）；
  - `langfuse`：通过 OTLP/HTTP 对接本地或远端 Langfuse v4（本地一键启停：`make langfuse-up` / `make langfuse-down`，仅暴露 `127.0.0.1:3000`），并支持 `scores.go` 异步上报运行评分（失败静默降级，绝不阻断业务）。
- **三种内容脱敏策略（`tracer.ContentPolicy`）**：`none`、`metadata`（默认，仅结构、状态、模型名与 Token/耗时）与 `full`（附脱敏后输入输出）。
- **导出健康检查**：通过 `GET /v1/observability/status` 实时查询导出器状态、`exported_spans`、`failed_exports`、`dropped_spans` 与 `last_error`，也可使用 `ello-server telemetry export` 离线导出追踪数据。

```mermaid
flowchart TD
    HTTP["Hertz HTTP Span (obs-opentelemetry)\nW3C traceparent 透传"] --> RUN["harness.run\nharness_id / session_id / run_id"]
    RUN --> LLM1["provider.stream (Turn 1)\nmodel / ttft_ms / token usage"]
    RUN --> TOOL1["tool.execute (read / grep / bash / mcp)\ntool_name / approval / duration_ms"]
    RUN --> MAIL["mailbox.wait / mailbox.resume\n(释放引擎并发槽)"]
    RUN --> LLM2["provider.stream (Turn 2)\n最终响应"]
    WF["workflow.run (定时 / 事件触发)"] -. "父级链路" .-> RUN
```

---

## 5. 部署模板与外围集成

- **Docker（`deploy/docker/`）**：提供容器镜像与本地 Langfuse v4 Compose 编排（`compose.langfuse.yaml`），见 [deploy/docker/README.md](../../deploy/docker/README.md)。
- **macOS `launchd` / Linux `systemd`**：见 [deploy/launchd/README.md](../../deploy/launchd/README.md) 与 [deploy/systemd/README.md](../../deploy/systemd/README.md)，托管 `ello-server serve` 或远端 `ello-node start` 常驻运行。
- **Magpie 模型切换插件（`integrations/magpie/`）**：纯 JavaScript ESM 模块（`make magpie-check` 执行 `node --test`），通过更新 `models.json` 与控制面联动切换模型清单，详见 [integrations/magpie/README.md](../../integrations/magpie/README.md)。
