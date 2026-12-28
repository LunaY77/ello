# 配置加载、错误码规范、全链路脱敏与可观测性

本篇定义 `ello-server` 的分层配置加载优先级与统一 `~/.ello` / `18421` 默认约定、`server/pkg/errno/` **35 项规范 `domain.reason` 错误码**与顶层扁平 RFC 9457（`application/problem+json`）错误信封、全 HTTP 响应头 `X-Request-ID` / `X-Trace-ID`、`SecretRedactor` 与 `SpanAttributeRedactor` 全链路凭据擦除机制，以及零默认开销的 OpenTelemetry / Langfuse v4 追踪与常驻部署方案。源码位于 `server/pkg/{configs,errno,eventbus,tracer}/`、`server/conf/`、`server/biz/{app,middleware}/` 与 `deploy/`。关联阅读：[系统总览](../architecture/overview.md) · [控制面架构](../backend/control-plane.md) · [启动连接与多机节点](../product/01-startup-connection-and-multihost.md) · [全局设置与用量](../product/13-settings-and-usage.md)。

---

## 1. 分层配置体系与全端统一默认约定

控制面配置由 `server/pkg/configs/` 与 `server/biz/app/` 统一解析，严格按 **`命令行标志（CLI Flags） > 进程环境变量（Env） > YAML 配置文件（--config / ELLO_CONFIG） > 内置安全默认值`** 四级优先级合并，并在打开数据库或绑定端口前执行 `Config.Validate()` 启动强校验。

### 1.1 全端统一路径与端口基准

为确保 Electron 桌面端自动托管、`ello-server` 独立守护进程与 `ello` CLI 零配置协同，三端统一收敛至同一组默认基准：
- **默认数据根目录**：**`~/.ello`**（保存 `ello.db`、`api.token`、`connector.key`、`server_identity.json`、`run/server.json`、`models.json`、`bots/`、`projects/`、`worktrees/`、`sessions/`、`skills/`、`traces/`）；
- **默认监听地址**：**`127.0.0.1:18421`**（单一控制面监听器；监听就绪后原子写入 `~/.ello/run/server.json`，多 Worktree 并行测试可传 `127.0.0.1:0` 动态分配空闲端口，`RoleAgentRun` 请求强制校验传输层回环或 UDS）。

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
| `--addr` | `ELLO_SERVER_ADDR` | 覆盖控制面监听地址（如 `127.0.0.1:18421` 或 `127.0.0.1:0`） |
| `--token` | `ELLO_API_TOKEN`（CLI 另兼容 `ELLO_TOKEN`） | 覆盖本机 `local_admin` Bearer Token |
| `--pairing-endpoint` | `ELLO_PAIRING_ENDPOINT` | 覆盖生成 `ello://pair?v=1...` 二维码/配对链接时内嵌的可达地址（如 Tailscale MagicDNS 地址） |
| `--allow-public` / `--refuse-public` | — | 控制启动期是否允许直接绑定公网 IP 监听地址（`--refuse-public` 默认 `true` 且优先级高于 `--allow-public`；绑定任何非回环监听地址时均会输出一次结构化启动安全告警） |
| `--ready-file` | — | 控制面监听进入可连接态后，以临时文件 rename 方式原子写入 `ReadyEvent` JSON |
| —（仅环境变量） | `OPENAI_API_KEY`、`ANTHROPIC_API_KEY`、`GEMINI_API_KEY`、`DEEPSEEK_API_KEY`、`LANGFUSE_PUBLIC_KEY`、`LANGFUSE_SECRET_KEY`、`LANGFUSE_BASE_URL` | 上游模型与追踪密钥**严禁写入 YAML 配置文件**；仅通过进程环境或加密凭据库按需读取 |

- **同账号本机 `api.token` 信任边界与 Fail-Closed Agent 隔离**：
  - `ello-server` 启动时在 `$ELLO_HOME/api.token` 以仅当前操作系统账号可读权限（`0600`）生成本机 `local_admin` 凭据；本机同 OS 账号下的独立终端与桌面应用可自动读取该凭据访问回环控制面（即**同账号本机信任边界**）。
  - 凡处于 Agent Run 上下文（存在 `ELLO_RUN_TOKEN`、`ELLO_SESSION_ID`、`ELLO_BOT_ID`、`ELLO_RUN_ID`、`ELLO_RUN_AUTH_FILE` 或 ACP 会话凭据文件），`ello` CLI 严格执行 **Fail-Closed**：仅使用受限 `ert_*` 令牌访问本机回环/UDS `/v1/`，**严禁静默回退读取宿主机 `api.token`**，对 `ello token`、`ello devices` 等宿主专用命令直接本地阻断并返回 `auth.host_token_required`（退出码 `3`）。

### 1.4 `ello doctor [--ping]` 固定诊断 Schema

`ello doctor [--ping]` 统一合并配置检查、数据目录路径安全校验、`$ELLO_DATA_DIR/run/server.json` 活体 PID 发现、凭据信任边界核验与可选 `/healthz` 连通性探测，输出固定结构单行 JSON（全部检查通过返退出码 `0`，任一检查失败返 `1`）：

```json
{"ok":true,"mode":"host","data_dir":"/Users/me/.ello","base_url":"http://127.0.0.1:18421","local_endpoint":true,"discovery":{"found":true,"path":"/Users/me/.ello/run/server.json","url":"http://127.0.0.1:18421","pid":12345,"alive":true},"credentials":{"source":"local_api_token","present":true,"token_path":"/Users/me/.ello/api.token","boundary":"same_os_uid_local_trust"},"server":{"checked":true,"reachable":true,"version":"0.1.0"},"checks":[{"name":"data_dir","ok":true,"detail":"..."}]}
```

---

## 2. `pkg/errno` 35 项规范错误码、扁平 RFC 9457 信封与 7 档 CLI 退出码

控制面严禁向 HTTP 客户端裸抛 Go 原始 `error.Error()` 或内部 SQL 报错文本。所有业务与协议异常（含全局 `404` / `405` 路由错误与 Per-Session SSE `event: error`）统一收敛为 `server/pkg/errno/` 中唯一注册的 **35 项 `domain.reason` 规范码**（格式严格满足 `^[a-z]+\.[a-z0-9_]+$`，按 `common` 与 8 个领域 owner 分域归属校验，由 `archcheck` 强制校验 100% 同步覆盖前端双语词典），由 `middleware.WriteError` / `pack.Error` 以 **`Content-Type: application/problem+json; charset=utf-8`** 序列化为顶层扁平 RFC 9457 `ProblemDetail`：

```json
{
  "type": "urn:ello:error:common.revision_conflict",
  "title": "Revision Conflict",
  "status": 409,
  "detail": "File was modified on disk; reload the latest content before saving.",
  "instance": "/v1/bots/bot_01JEXAMPLE/soul",
  "code": "common.revision_conflict",
  "origin": "client",
  "retryable": true,
  "hint": "Fetch the latest resource snapshot and replay the update with the current revision.",
  "request_id": "req_01JEXAMPLE",
  "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
  "details": {
    "current_etag": "\"sha256:9f86d081884c7d659a2feaa0c55ad015...\""
  }
}
```

> **响应头与跨层透传契约**：
> - 所有 HTTP 响应（包括全部 `2xx` 成功响应，绝不改动既有 `2xx` JSON 响应体）统一携带 **`X-Request-ID`** 与 **`X-Trace-ID`** 响应头，便于客户端、CLI 与服务端追踪日志关联排障；
> - 返回限流或退避类错误（如 `429 common.rate_limited` / `common.upstream_rate_limited`）时同步写入标准 HTTP **`Retry-After`** 头与 `retry_after_seconds` 字段；
> - 领域无关内核 `server/pkg/agent` 产生的 `*agent.RuntimeError` 在 `biz/service/harness/` 边界统一映射为对应 `harness.*` / `common.*` 规范码；上游认证失败固定返回 `502`（`harness.auth_required` / `connector.auth_error`，`origin: "upstream"`），严禁返回 `401` 误触发控制面登出。

### 35 项规范错误码全表（`server/pkg/errno/catalog.go`）

| 域 | 错误码 `code` | HTTP | `origin` | `retryable` | CLI 退出码 | 语义与标准处置 |
| :--- | :--- | :---: | :---: | :---: | :---: | :--- |
| `common` | `common.invalid_request` | `400` | `client` | `false` | `2` | 请求 JSON 语法非法、缺少必需头或参数不可解析 |
| `common` | `common.validation_error` | `422` | `client` | `false` | `2` | 字段值校验失败、`StrictBinder` 检出未知字段或路由参数覆盖（明细见 `fields`） |
| `common` | `common.policy_blocked` | `403` | `client` | `false` | `3` | 命中不可绕过安全护栏（如受控模式 L3 敏感凭据/危险命令硬拦截） |
| `common` | `common.not_found` | `404` | `client` | `false` | `4` | 目标资源、记录、记忆条目或路由不存在（全局 `NoRoute`） |
| `common` | `common.method_not_allowed` | `405` | `client` | `false` | `2` | 当前路径不支持该 HTTP 方法（全局 `NoMethod`） |
| `common` | `common.conflict` | `409` | `client` | `false` | `5` | 业务前置条件或状态机冲突（如重名、结项门禁未过、旧 `dispatch_id` 失效、工作树脏、缺少 `--offer`/`--yes`） |
| `common` | `common.revision_conflict` | `409` | `client` | `true` | `5` | 乐观锁 `revision` / 文件 `ETag` / Diff 基线发生并发变更；刷新最新快照后重试 |
| `common` | `common.resource_busy` | `409` | `client` | `true` | `5` | 目标资源正忙（如会话存在活跃 Run、旁问运行中不可合并、工作树租约占用） |
| `common` | `common.idempotency_conflict` | `409` | `client` | `false` | `5` | 同一 `Idempotency-Key` 使用了不同请求载荷；需生成新的幂等键 |
| `common` | `common.payload_too_large` | `413` | `client` | `false` | `2` | 请求体、附件或文件超出允许大小上限 |
| `common` | `common.unsupported_media` | `415` | `client` | `false` | `2` | 不支持的 `Content-Type` 或媒体格式 |
| `common` | `common.rate_limited` | `429` | `client` | `true` | `6` | 控制面本地限流（如配对换发限频）；按 `Retry-After` 等待后重试 |
| `common` | `common.upstream_rate_limited` | `429` | `upstream` | `true` | `6` | 上游模型供应商或外部 API 限流/配额耗尽；按 `Retry-After` 退避或切换模型 |
| `common` | `common.internal_error` | `500` | `system` | `false` | `1` | 控制面未预期内部错误；记录 `trace_id` / `request_id` 排查，不自动盲目重放 |
| `common` | `common.upstream_error` | `502` | `upstream` | `true` | `6` | 上游服务或远端端点返回网关错误；检查网络并退避重试 |
| `common` | `common.service_unavailable` | `503` | `system` | `true` | `6` | 控制面暂时不可用或处于 `DrainState` 优雅停机排水态；短暂等待后重试 |
| `common` | `common.timeout` | `504` | `system` | `true` | `6` | 操作或请求在超时窗口内未完成；缩小查询范围或退避重试 |
| `auth` | `auth.unauthenticated` | `401` | `client` | `false` | `3` | 控制面认证凭据缺失、无效、过期或设备已吊销（触发前端清理令牌与重配对卡） |
| `auth` | `auth.pairing_invalid` | `401` | `client` | `false` | `3` | 一次性 `ello://pair` 配对码无效、已过期或已消费 |
| `auth` | `auth.forbidden` | `403` | `client` | `false` | `3` | 当前角色、Token Scope、回环约束或跨 Bot 授权策略拒绝该操作 |
| `auth` | `auth.host_token_required` | `403` | `client` | `false` | `3` | 宿主管理接口/命令拒绝 `RoleAgentRun`（`ert_*`）受限运行令牌调用 |
| `workspace` | `workspace.invalid_path` | `400` | `client` | `false` | `2` | 工作区路径语法非法、含符号链接/NTFS Junction 或文件类型不符 |
| `workspace` | `workspace.path_forbidden` | `403` | `client` | `false` | `3` | 目标路径越出已授权工作区或受管工作树沙箱边界 |
| `workspace` | `workspace.git_error` | `400` | `client` | `false` | `2` | 本地 Git 仓库前置条件、分支或提交引用错误 |
| `session` | `session.run_cancelled` | `409` | `client` | `false` | `1` | 会话运行或工具执行已被用户或协调者主动取消 |
| `session` | `session.stop_unknown` | `503` | `system` | `true` | `6` | 已发送停止信号但尚未确认子进程树完全退出；重试停止或核查进程后再复用租约 |
| `collab` | `collab.already_resolved` | `409` | `client` | `false` | `5` | 审批项或决策提问已被他端或此前操作处理，前端自动收敛为只读回执 |
| `browser` | `browser.driver_error` | `502` | `upstream` | `true` | `6` | 受管浏览器驱动（CDP / 无头池）或 DOM 动作执行失败；重新抓取快照后重试 |
| `connector` | `connector.auth_error` | `502` | `upstream` | `false` | `3` | 飞书/GitHub 外部连接器或 Git 远端拒绝所配凭据（不触发控制面 401 登出） |
| `harness` | `harness.auth_required` | `502` | `upstream` | `false` | `3` | 上游大模型或外部 CLI 引擎（Claude/Codex/AGY）需要登录或有效 API Key |
| `harness` | `harness.model_unavailable` | `503` | `upstream` | `true` | `6` | 所选模型暂时不可用或过载；退避重试或切换备用模型 |
| `harness` | `harness.policy_violation` | `403` | `upstream` | `false` | `3` | 请求触发上游供应商安全策略或 ToS 合规熔断，禁止自动重试 |
| `harness` | `harness.context_overflow` | `422` | `client` | `false` | `2` | 对话上下文超出所选模型窗口上限；执行 `/compact` 压缩历史或新开会话 |
| `harness` | `harness.execution_error` | `502` | `upstream` | `true` | `6` | 执行引擎子进程或上游模型执行失败；重试或按 `trace_id` 排障 |
| `host` | `host.unavailable` | `503` | `upstream` | `true` | `6` | 目标桌面宿主或远端 `ello-node` 执行节点离线或执行中途断连 |

### 2.1 `ello` CLI 扁平 RFC 9457 错误信封与 7 档语义退出码

`ello` CLI 在任何本地校验失败或控制面错误响应时，均向 `stderr` 输出单行顶层扁平 RFC 9457 自愈错误信封（绝不混入 `stdout`）：

```json
{"type":"urn:ello:error:auth.host_token_required","title":"Host Token Required","status":403,"detail":"ello devices list requires host control-plane credentials and cannot run inside an Agent Run.","code":"auth.host_token_required","origin":"client","retryable":false,"hint":"Run from a standalone host terminal outside an Agent Run.","request_id":"req_01JEXAMPLE","trace_id":"4bf92f3577b34da6a3ce929d0e0e4736","guidance":"Request denied for the active Agent Run scope. Inspect your allowed scopes with 'ello whoami'."}
```

服务端附带 `Retry-After` 头（如 `429 common.rate_limited`）时，信封同步包含 `retry_after_seconds`。全 CLI 统一固化 **7 档语义退出码（`0–6`）**：

| 退出码 | 语义类别 | 典型触发场景与规范码 |
| :-: | :--- | :--- |
| **`0`** | 成功 | 请求成功或 `--dry-run` 预演通过 |
| **`1`** | 非可重试运行/内部/子命令失败 | `500 common.internal_error`、`session.run_cancelled`、`ello doctor` 体检不通过、`ello terminal run --wait-exit` 托管子命令非零退出（`command_ok:false`）、`ello browser action\|batch` 动作失败 |
| **`2`** | 参数、契约与不可信输入校验失败 | `common.invalid_request`、`common.validation_error`、`common.method_not_allowed`、`common.payload_too_large`、`common.unsupported_media`、`workspace.invalid_path`、`workspace.git_error`、`harness.context_overflow`、未知命令/标志、路径穿越 `..`、控制字符、多项目歧义 |
| **`3`** | 鉴权、作用域与安全策略拒绝 | `auth.unauthenticated`、`auth.pairing_invalid`、`auth.forbidden`、`auth.host_token_required`、`common.policy_blocked`、`workspace.path_forbidden`、`connector.auth_error`、`harness.auth_required`、`harness.policy_violation`、Agent Run Fail-Closed 缺 `ELLO_RUN_TOKEN` |
| **`4`** | 资源或路由不存在 | `404 common.not_found`（含路由、工作项、会话、记忆条目、技能或 Schema 缺失） |
| **`5`** | 冲突或安全确认缺失 | `409 common.conflict`、`common.revision_conflict`、`common.resource_busy`、`common.idempotency_conflict`、`collab.already_resolved`、缺失显式安全标志（如 `--yes` / `--force` / `--offer`） |
| **`6`** | 可重试瞬态/限流/不可用/超时 | `429 common.rate_limited` / `common.upstream_rate_limited`、`502 common.upstream_error` / `browser.driver_error` / `harness.execution_error`、`503 common.service_unavailable` / `session.stop_unknown` / `harness.model_unavailable` / `host.unavailable`、`504 common.timeout`、本机连接拒绝或流意外断连 |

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
    Root["Hertz HTTP / Automation 入口 Span\n(hertz-contrib/obs-opentelemetry · W3C traceparent 透传)"] --> Run["harness.run\n(bot_id / session_id / run_id / harness_id / permission_mode)"]
    Run --> Turn1["provider.stream (Turn 1)\n(model / ttft_ms / input_tokens / cached_tokens / output_tokens)"]
    Run --> Tool["tool.execute (read / edit / bash / mcp__*)\n(tool_name / outcome / approval_wait_ms / duration_ms)"]
    Run --> Wait["slot.release_wait (ask --wait / mail ask --wait)\n(释放引擎并发槽等待人类拍板或同伴回复)"]
    Run --> Turn2["provider.stream (Turn 2)\n(续接推理与最终输出)"]
```

运维健康检查接口与离线导出：
- **在线探针**：`GET /v1/observability/status` 实时返回脱敏后的追踪器状态（当前 `exporter`、`content_policy`、已净化的 `langfuse_base_url`，以及 `ExportHealth` 累计的 `exported_spans / failed_exports / dropped_spans / last_error`）；
- **离线报表导出**：`ello-server telemetry export --format json|jsonl|csv --since 2026-12-01 --until 2026-12-20 --output report.jsonl` 直接以只读方式从 SQLite 导出指定窗口内的脱敏运行与成本明细。

### 4.3 常驻部署模板与动态模型清单

- **Docker 与本地 Langfuse v4（`deploy/docker/`）**：提供容器化运行镜像构建及仅绑定回环 `127.0.0.1:3000` 的 `compose.langfuse.yaml` 本地观测栈；
- **macOS `launchd` 与 Linux `systemd`（`deploy/launchd/`、`deploy/systemd/`）**：提供开机自启、崩溃自动拉起与标准日志轮转模板，适用于无人值守主控机（`ello-server serve`）或跨主机执行节点（`ello-node start`）；
- **动态模型清单热加载（`$ELLO_HOME/models.json`）**：控制面按标准 JSON 清单契约（`default`、`base_url`、`api_key`、`models`）监测常规文件变更并实时热加载外部 OpenAI 兼容网关模型目录。
