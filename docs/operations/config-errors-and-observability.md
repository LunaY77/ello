# 配置加载、五位错误码、全链路脱敏与可观测性

本篇定义 `ello-server` 的分层配置加载优先级与统一 `~/.ello` / `18421` 默认约定、`server/pkg/errno/` 97 项五位结构化错误码信封、`SecretRedactor` 与 `SpanAttributeRedactor` 全链路凭据擦除机制，以及零默认开销的 OpenTelemetry / Langfuse v4 追踪与常驻部署方案。源码位于 `server/pkg/{configs,errno,eventbus,tracer}/`、`server/conf/`、`server/biz/{app,middleware}/`、`deploy/` 与 `integrations/magpie/`。关联阅读：[系统总览](../architecture/overview.md) · [控制面架构](../backend/control-plane.md) · [启动连接与多机节点](../product/01-startup-connection-and-multihost.md) · [全局设置与用量](../product/13-settings-and-usage.md)。

---

## 1. 分层配置体系与全端统一默认约定

控制面配置由 `server/pkg/configs/` 与 `server/biz/app/` 统一解析，严格按 **`命令行标志（CLI Flags） > 进程环境变量（Env） > YAML 配置文件（--config / ELLO_CONFIG） > 内置安全默认值`** 四级优先级合并，并在打开数据库或绑定端口前执行 `Config.Validate()` 启动强校验。

### 1.1 全端统一路径与端口基准

为确保 Electron 桌面端自动托管、`ello-server` 独立守护进程与 `ello` CLI 零配置协同，三端统一收敛至同一组默认基准：
- **默认数据根目录**：**`~/.ello`**（保存 `ello.db`、`api.token`、`connector.key`、`server_identity.json`、`run/server.json`、`models.json`、`bots/`、`projects/`、`worktrees/`、`sessions/`、`skills/`、`traces/`）；
- **默认公开监听地址**：**`127.0.0.1:18421`**（监听就绪后原子写入 `~/.ello/run/server.json`，多 Worktree 并行测试可传 `127.0.0.1:0` 动态分配空闲端口）；
- **默认内部桥接地址**：**`127.0.0.1:0`**（或 `unix://<path>`，`0600` 权限，严格限制本机回环）。

### 1.2 标准 YAML 配置结构与启动强校验不变量

```yaml
server:
  addr: "127.0.0.1:18421"          # 必填非空；未开 --allow-public 时严禁绑定公网网卡
  mode: "prod"                     # dev | prod | test
  sse_heartbeat_interval_ms: 15000 # 强校验 > 0：跨平台 Global/Session SSE ': ping' 写错断连探测间隔
  read_timeout_ms: 30000           # 常规 HTTP 请求读超时（毫秒）
  write_timeout_ms: 0              # 固定 0：不截断长周期 SSE 与流式响应写出
  max_body_bytes: 10485760         # 全局默认请求体上限 10 MiB（宿主产物路由独立覆写为 50 MiB）

database:
  path: "~/.ello/ello.db"          # 必填非空（传 --data-dir 时默认派生为 <data-dir>/ello.db）
  writer_max_open_conns: 1         # 强校验 == 1：SQLite WAL 写连接池物理单连接硬约束，改大直接拒绝启动
  reader_max_open_conns: 4         # 强校验 >= 1：SQLite WAL 免锁只读快照连接池容量
  busy_timeout_ms: 5000            # SQLite 锁等待超时（毫秒）
  slow_tx_warn_ms: 100             # WriteTx 超过该阈值输出 db_slow_transaction 结构化慢事务告警

telemetry:
  service_name: "ello-server"      # OpenTelemetry resource service.name
  otlp_endpoint: ""                # 留空默认启用 ExporterNone（零 SDK 协程与内存分配开销）
```

### 1.3 命令行标志与环境变量覆盖对照表

| 命令行标志 | 对应环境变量 | 生效范围与安全规则 |
| :--- | :--- | :--- |
| `--data-dir` | `ELLO_DATA_DIR`、`ELLO_HOME` | 运行时数据根目录（默认 `~/.ello`） |
| `--config` | `ELLO_CONFIG` | 指定 YAML 配置文件路径；显式传入但文件不存在时直接报错退出，不静默吞错 |
| `--db` | `ELLO_DB_PATH` | 显式覆盖 SQLite `ello.db` 文件路径（单测支持 `:memory:` 命名隔离内存库） |
| `--addr` | `ELLO_SERVER_ADDR` | 覆盖公开控制面监听地址（如 `127.0.0.1:18421` 或 `127.0.0.1:0`） |
| `--internal-addr` | `ELLO_INTERNAL_ADDR` | 覆盖本机 Internal Agent Bridge 地址（非回环地址启动即拒） |
| `--token` | `ELLO_API_TOKEN`（CLI 另兼容 `ELLO_TOKEN`） | 覆盖本机 `local_admin` Bearer Token |
| `--pairing-endpoint` | `ELLO_PAIRING_ENDPOINT` | 覆盖生成 `ello://pair?v=1...` 二维码/配对链接时内嵌的可达地址（如 Tailscale MagicDNS 地址） |
| `--allow-public` / `--refuse-public` | — | 控制启动期是否允许直接绑定公网 IP 监听地址（`--refuse-public` 默认 `true` 且优先级高于 `--allow-public`；绑定任何非回环监听地址时均会输出一次结构化启动安全告警） |
| `--ready-file` | — | 双监听均进入可连接态后，以临时文件 rename 方式原子写入 `ReadyEvent` JSON |
| —（仅环境变量） | `OPENAI_API_KEY`、`ANTHROPIC_API_KEY`、`GEMINI_API_KEY`、`DEEPSEEK_API_KEY`、`LANGFUSE_PUBLIC_KEY`、`LANGFUSE_SECRET_KEY`、`LANGFUSE_BASE_URL` | 上游模型与追踪密钥**严禁写入 YAML 配置文件**；仅通过进程环境或加密凭据库按需读取 |

- **同账号本机 `api.token` 信任边界与 Fail-Closed Agent 隔离**：
  - `ello-server` 启动时在 `$ELLO_HOME/api.token` 以仅当前操作系统账号可读权限（`0600`）生成本机 `local_admin` 凭据；本机同 OS 账号下的独立终端与桌面应用可自动读取该凭据访问回环控制面（即**同账号本机信任边界**）。
  - 凡处于 Agent Run 上下文（存在 `ELLO_RUN_TOKEN`、`ELLO_INTERNAL_URL`、`ELLO_SESSION_ID`、`ELLO_BOT_ID`、`ELLO_RUN_ID`、`ELLO_RUN_AUTH_FILE` 或 ACP 会话凭据文件），`ello` CLI 严格执行 **Fail-Closed**：仅使用受限 `ert_*` 令牌访问 `/v1/`，**严禁静默回退读取宿主机 `api.token`**，对 `ello token`、`ello devices` 等宿主专用命令直接本地阻断并返回 `HOST_TOKEN_REQUIRED`（退出码 `3`）。

### 1.4 `ello doctor [--ping]` 固定诊断 Schema

`ello doctor [--ping]` 统一合并配置检查、数据目录路径安全校验、`$ELLO_DATA_DIR/run/server.json` 活体 PID 发现、凭据信任边界核验与可选 `/healthz` 连通性探测，输出固定结构单行 JSON（全部检查通过返退出码 `0`，任一检查失败返 `1`）：

```json
{"ok":true,"mode":"host","data_dir":"/Users/me/.ello","base_url":"http://127.0.0.1:18421","local_endpoint":true,"discovery":{"found":true,"path":"/Users/me/.ello/run/server.json","url":"http://127.0.0.1:18421","pid":12345,"alive":true},"credentials":{"source":"local_api_token","present":true,"token_path":"/Users/me/.ello/api.token","boundary":"same_os_uid_local_trust"},"server":{"checked":true,"reachable":true,"version":"0.1.0"},"checks":[{"name":"data_dir","ok":true,"detail":"..."}]}
```

---

## 2. `pkg/errno` 五位结构化错误码与 CLI RFC 7807 信封 / 6 档语义退出码

控制面严禁向 HTTP 客户端裸抛 Go 原始 `error.Error()` 或内部 SQL 报错文本。所有业务与协议异常（含公开与内部双 Hertz 实例的全局 `404` / `405` 路由错误）统一收敛为 `server/pkg/errno/` 中的 **97 项强类型 `errno.ErrNo`**（每项绑定唯一 5 位数字编号、稳定字符串 `code`、标准 HTTP 状态码与布尔 `retryable` 属性），由 `middleware.WriteError` / `pack.Error` 序列化为统一信封：

```json
{
  "error": {
    "code": "ETAG_CONFLICT",
    "message": "File was modified on disk; reload the latest content before saving.",
    "retryable": true,
    "details": {
      "current_etag": "\"sha256:9f86d081884c7d659a2feaa0c55ad015...\""
    }
  }
}
```

> 当返回 `429 RATE_LIMITED` 时，响应中间件自动同步写入标准 HTTP `Retry-After` 头；领域无关内核 `server/pkg/agent` 产生的 `*agent.RuntimeError`（如认证失败、限流、上下文溢出、工具超时）在 `biz/service/harness/` 边界统一翻译为对应的 `errno.ErrNo`。

### 分域错误码契约速查表

| 编号段与分域 | 核心错误码 `code` 代表项 | HTTP 状态码 | `retryable` | 触发边界与前端/CLI 标准处理动作 |
| :--- | :--- | :---: | :---: | :--- |
| **`400xx / 413xx / 415xx / 422xx`<br>请求与契约校验** | `INVALID_REQUEST`、`INVALID_PROFILE_ID`、`SYMLINK_NOT_ALLOWED`、`PAYLOAD_TOO_LARGE`、`VISUAL_UNSUPPORTED_MEDIA`、`VALIDATION_ERROR` | `400` / `413` / `415` / `422` | `false` | `StrictBinder` 检出未知字段、Body 篡改路由参数、配置档 ID 非法、体积超限或路径命中软链/Junction；调用方应按提示修正参数 |
| **`401xx / 403xx`<br>认证、配对、沙箱与合规红线** | `UNAUTHORIZED`、`MISSING_AUTH`、`PAIRING_CODE_INVALID`、`FORBIDDEN`、`WORK_ITEM_SCOPE_FORBIDDEN`、`WORKBENCH_PATH_FORBIDDEN`、`PATH_ACCESS_DENIED`、`HARD_BLOCKED_L3`、`TOS_VIOLATION` | `401` / `403` | `false` | Token/流票据失效、配对码无效或已过期（统一返回 `40103 PAIRING_CODE_INVALID`）、跨 Bot 越权写工作项、工作台路径逃逸沙箱（`40312`）、L3 安全护栏拦截或 AGY ToS 熔断；**严禁自动盲目重试** |
| **`404xx / 405xx`<br>资源定位与方法校验** | `RESOURCE_NOT_FOUND`、`MEMORY_NOT_FOUND`、`SWARM_TARGET_NOT_FOUND`、`METHOD_NOT_ALLOWED`（`40501`） | `404` / `405` | `false` | 目标会话、节点、工作项、终端、记忆条目、工作流运行记录或路由不存在（全局 `NoRoute`），或使用了不被该路由允许的 HTTP 方法（全局 `NoMethod`） |
| **`409xx`（可重试）<br>并发乐观锁与活跃互斥** | `REVISION_CONFLICT`、`ETAG_CONFLICT`、`RUN_ACTIVE`、`MEMORY_CONFLICT`、`CONNECTOR_STATE_ERROR`、`WORKFLOW_OVERLAP_SKIPPED` | `409` | `true` | `revision` / 文件 `ETag` / 记忆文件发生并发修改或会话当前已有活跃 Run；刷新最新快照或等待当前 Run 结束后重试 |
| **`409xx`（不可直接重试）<br>状态机围栏、基线过期与幂等冲突** | `CONFLICT`、`IDEMPOTENCY_CONFLICT`、`DIFF_STALE`（`40925`）、`STALE_DISPATCH`、`WORKSPACE_CONFLICT`、`WORKTREE_DIRTY`、`BROWSER_HANDOFF_ACTIVE`、`BROWSER_EXPECTED_URL_MISMATCH` | `409` | `false` | 同一 `Idempotency-Key` 参数冲突、Diff 基线已陈旧需重新拉取最新工作区改动、`STALE_DISPATCH` 旧 Worker 已被改派或受管标签页正处于人工接力期；禁止用原载荷原样重放 |
| **`400xx / 409xx / 422xx`<br>工作项树、结项门禁与工作流规则** | `ITEM_TREE_DEPTH_EXCEEDED`、`ITEM_DEPENDENCY_CYCLE`、`ITEM_HIERARCHY_CYCLE`、`WORK_ITEM_GATE_FAILED`（`40916`）、`WORK_ITEM_ILLEGAL_TRANSITION`、`WORKFLOW_INVALID_SCHEDULE`、`WORKFLOW_CLI_COMPLIANCE_VIOLATION` | `400` / `409` / `422` | `false` | 工作项超过 3 层、存在依赖环、未通过结项门禁（`WORK_ITEM_GATE_FAILED`，人类可通过 `--force --reason` 审计强关）或定时频率违反订阅 CLI 保护策略 |
| **`429xx / 502xx / 503xx / 504xx`<br>限流、排水、宿主离线与瞬态驱动故障** | `RATE_LIMITED`、`HARNESS_QUOTA_EXCEEDED`、`BROWSER_DRIVER_ERROR`、`DELIVERY_FAILED`、`WORKBENCH_PROBE_FAILED`、`SERVICE_UNAVAILABLE`、`SERVER_DRAINING`（`50302`）、`MODEL_UNAVAILABLE`、`DESKTOP_HOST_UNAVAILABLE`、`SEARCH_TIMEOUT` | `429` / `502` / `503` / `504` | `true` | 命中限流/配额、`DrainState` 优雅停机拦截新写入（`503 SERVER_DRAINING`）、目标宿主离线或浏览器驱动瞬态异常；按 `Retry-After` 或指数退避重试 |
| **`500xx / 502xx`<br>非瞬态内部异常与外部子进程崩溃** | `INTERNAL_ERROR`（`50001`）、`HARNESS_PROCESS_ERROR`（`50203`） | `500` / `502` | `false` | 服务端未预期内部错误或外部 CLI 子进程异常非零退出；不自动盲目重放，保留脱敏诊断信息供用户或编排器决策 |

> **领域局部扩展错误码说明**：除 `server/pkg/errno/codes.go` 集中注册的 97 项主表错误码外，个别领域子包定义了相同 `errno.ErrNo` 结构的协议专有错误码——例如会话崩溃恢复无挂起任务时的 `NO_RECOVERABLE_RUN`（`biz/service/session/scheduler`，HTTP `409`，`retryable: false`），以及远端执行中途节点断连时的 `HOST_DISCONNECTED`（`50305`，`biz/service/hostbridge/protocol`，HTTP `503`，`retryable: true`，保留已回传的脱敏流分片）。

### 2.1 `ello` CLI RFC 7807 错误信封与 6 档语义退出码

`ello` CLI 在任何本地校验失败或控制面错误响应时，均向 `stderr` 输出单行 RFC 7807 自愈错误信封（绝不混入 `stdout`）：

```json
{"ok":false,"error":{"type":"urn:ello:error:host_token_required","code":"HOST_TOKEN_REQUIRED","message":"ello devices list requires host control-plane credentials and cannot run inside an Agent Run.","hint":"Run from a standalone host terminal outside an Agent Run.","retryable":false,"guidance":"Request denied for the active Agent Run scope. Inspect your allowed scopes with 'ello whoami'."}}
```

服务端附带 `Retry-After` 头（如 `429 RATE_LIMITED`）时，信封同步包含 `error.retry_after_seconds`。全 CLI 统一固化 6 档语义退出码：

| 退出码 | 语义类别 | 典型触发场景 |
| :-: | :--- | :--- |
| **`0`** | 成功 | 请求成功或 `--dry-run` 预演通过 |
| **`1`** | 运行时 / 服务端 / 子命令失败 | HTTP `5xx` / `429`、连接拒绝、`ello doctor` 体检不通过、`ello terminal run --wait-exit` 托管子命令非零退出（`command_ok:false`）、`ello browser action\|batch` 执行失败 |
| **`2`** | 参数与不可信输入校验失败 | 缺失必填参数、未知命令/标志（含已移除命令或标志）、路径穿越 `..`、ASCII 控制字符、资源 ID 夹带 `?`/`#`/`%` 双重编码、`memory --scope` 非法值、多项目歧义 |
| **`3`** | 鉴权与作用域拒绝 | HTTP `401`/`403`、`MISSING_AUTH`、Agent Run Fail-Closed 缺 `ELLO_RUN_TOKEN`、在 Agent Run 内调用 `ello token` / `ello devices` / `ello github policy` / `ello bot delete` 等宿主专用命令返回 `HOST_TOKEN_REQUIRED` |
| **`4`** | 资源或路由不存在 | HTTP `404`、`RESOURCE_NOT_FOUND`、`MEMORY_NOT_FOUND` |
| **`5`** | 乐观锁冲突或安全护栏拦截 | HTTP `409`（`REVISION_CONFLICT`、`ETAG_CONFLICT`、`WORK_ITEM_GATE_FAILED`）、缺失显式确认标志（如 `bot delete` 缺 `--yes`、Agent Run 中 `bot create` 缺 `--offer`） |

---

## 3. `SecretRedactor` 与 `SpanAttributeRedactor` 全链路脱敏

为确保任何运行时凭据在正常日志、SSE 广播、OpenTelemetry 追踪乃至意外 `panic` 堆栈中均达到**零明文落盘与零明文外发**，`server/pkg/eventbus/` 构建了两级共享脱敏引擎：

```mermaid
flowchart LR
    Sources["全进程五类输出源\n1. HTTP Panic Recovery\n2. gopool 异步协程 Panic\n3. log/slog 结构化日志\n4. Global & Session SSE 帧\n5. OTel Span 属性与工具输入输出"]

    subgraph Engine["server/pkg/eventbus 脱敏核心"]
        Dyn["动态运行时密钥注册表\n• 启动加载的 api.token / connector.key\n• RunTokenStore 每次签发的 ert_* 令牌\n• 连接器与模型运行时凭据"]
        Pat["静态高危特征正则集\n• Authorization: Bearer / Basic 头\n• sk-* / AIza* 等厂商 API Key\n• PEM 私钥块与 URL userinfo 密码"]
        KeyMask["结构化敏感键名掩码\n(SpanAttributeRedactor & JSON Key Sentinel)\ntoken / secret / password / api_key / cookie"]
    end

    Sinks["安全外部出口\n客户端响应 / 终端 stderr / ~/.ello/traces/*.jsonl / Langfuse v4"]

    Sources --> Engine
    Dyn --- Pat --- KeyMask
    Engine -->|"统一替换为 [REDACTED] 并保持合法 JSON 转义"| Sinks
```

关键脱敏不变量：
- **签发即登记**：`NewRunTokenStore` 通过 `WithRunTokenSecretRegistrar` 与主 `SecretRedactor` 绑定；单次 `ELLO_RUN_TOKEN` 在内存中生成并返回给调用方**之前**，其原文已写入动态脱敏字典，即使子进程把自己的环境变量打印到 `stdout`，流经 `BashTool`、Session SSE 与 JSONL v4 时也会被立即抹除。
- **零 SDK 耦合的 `SpanAttributeRedactor`**：专门针对 OpenTelemetry 属性设计（不反向依赖 OTel 重型 SDK 包），对敏感键名直接整值（含 `[]string` 切片元素）替换为掩码，对 JSON 字符串形式的 `ToolArguments` 与 `ToolResult` 先反序列化按字段深度清洗再重编码，防止结构化工具参数夹带明文密钥进入追踪系统。

---

## 4. OpenTelemetry 链路追踪、Langfuse v4 与常驻部署

### 4.1 零默认开销的三模追踪架构（`server/pkg/tracer/`）

`tracer.Init` 根据配置自动选择导出器；**当未配置任何导出端点（默认 `ExporterNone`）时，完全不初始化 OTel SDK `TracerProvider` 与后台批处理协程**，`tracer.StartSpan` 直接走全局零分配 No-op 快路径，对生产单机运行保持零性能损耗：

| 导出模式（`ExporterKind`） | 激活条件 | 底层行为与排障用途 |
| :--- | :--- | :--- |
| **`none`**（默认） | `otlp_endpoint`、`LANGFUSE_*` 与 `FileDir` 均为空 | 零内存分配、零后台协程开销 |
| **`file`** | 配置本地追踪目录（`~/.ello/traces/`） | 将经过 `SpanAttributeRedactor` 清洗的 Span 实时写入本地 JSONL 文件，适合纯离线环境诊断长链路耗时 |
| **`langfuse`** | 配置 `telemetry.otlp_endpoint` 或 `LANGFUSE_BASE_URL` + `LANGFUSE_PUBLIC_KEY` + `LANGFUSE_SECRET_KEY` | 通过 OTLP/HTTP Batcher 对接 Langfuse v4（本地可通过 `make langfuse-up` 一键拉起 `127.0.0.1:3000` 容器），并由 `server/pkg/tracer/` 异步上报会话/运行质量评分（上报失败静默记录健康计数，绝不阻塞业务请求） |

三种内容记录策略（`tracer.ContentPolicy`）：
- `none`：仅记录 Span 拓扑、状态码与耗时；
- `metadata`（**默认推荐**）：记录引擎 ID、模型名、首字延迟（TTFT）、各类 Token 计数、工具名、审批耗时与重试次数，不含提示词正文；
- `full`：在 `metadata` 基础上附加经过 `SpanAttributeRedactor` 全量脱敏后的输入提示词、模型输出与工具参数/结果。

### 4.2 端到端 Span 层次与健康自检

```mermaid
flowchart TD
    Root["Hertz HTTP / Workflow 入口 Span\n(hertz-contrib/obs-opentelemetry · W3C traceparent 透传)"] --> Run["harness.run\n(bot_id / session_id / run_id / harness_id / permission_mode)"]
    Run --> Turn1["provider.stream (Turn 1)\n(model / ttft_ms / input_tokens / cached_tokens / output_tokens)"]
    Run --> Tool["tool.execute (read / edit / bash / mcp__*)\n(tool_name / outcome / approval_wait_ms / duration_ms)"]
    Run --> Wait["slot.release_wait (ask --wait / mail ask --wait)\n(释放引擎并发槽等待人类拍板或同伴回复)"]
    Run --> Turn2["provider.stream (Turn 2)\n(续接推理与最终输出)"]
```

运维健康检查接口与离线导出：
- **在线探针**：`GET /v1/observability/status` 实时返回脱敏后的追踪器状态（当前 `exporter`、`content_policy`、已净化的 `langfuse_base_url`，以及 `ExportHealth` 累计的 `exported_spans / failed_exports / dropped_spans / last_error`）；
- **离线报表导出**：`ello-server telemetry export --format json|jsonl|csv --since 2026-12-01 --until 2026-12-20 --output report.jsonl` 直接以只读方式从 SQLite 导出指定窗口内的脱敏运行与成本明细。

### 4.3 常驻部署模板与外围集成参考

- **Docker 与本地 Langfuse v4（`deploy/docker/`）**：提供容器化运行镜像构建及仅绑定回环 `127.0.0.1:3000` 的 `compose.langfuse.yaml` 本地观测栈；
- **macOS `launchd` 与 Linux `systemd`（`deploy/launchd/`、`deploy/systemd/`）**：提供开机自启、崩溃自动拉起与标准日志轮转模板，适用于无人值守主控机（`ello-server serve`）或跨主机执行节点（`ello-node start`）；
- **Magpie 模型清单联动（`integrations/magpie/`）**：轻量 ESM 集成模块，通过原子更新 `~/.ello/models.json` 与控制面实时同步外部模型路由清单。
