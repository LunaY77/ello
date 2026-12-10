# 配置分层、错误码、日志与可观测性

- **源码入口**：`python/packages/ello/src/ello/core/settings.py`、`core/errors.py`、`core/logging.py`、`observability/loguru.py`、`observability/context.py`、`tracing/`（`context.py`、`harness.py`、`pricing.py`、`scores.py`、`exporters.py`）
- **权威契约**：错误响应信封与可观测 API 以 `docs/openapi.json` 为准；部署实操以 `deploy/docker/README.md`、`deploy/launchd/README.md`、`deploy/systemd/README.md` 为准
- **不可违反的边界**：所有配置模型启用 `frozen=True, extra="forbid"`，未知键和废弃键直接拒绝启动；日志必须走 `ello.core.logging.log` 且携带小写蛇形 `event_name`；所有 Trace 与评分载荷必须脱敏，Langfuse 密钥绝不写入配置文件
- **相关文档**：[服务端控制面](../backend/control-plane.md)、[多 Bot 协作、Swarm 与工作流](../backend/bots-swarm-and-workflows.md)、[权限引擎与统一收件箱](../backend/permissions-and-inbox.md)、[外部渠道连接器](../backend/connectors.md)
- **验证命令**：`cd python && uv run pytest tests/integration/test_control_plane_assembly.py -q`

---

## 1. 分层配置系统（`Settings` / `config.toml`）

控制面配置由 `ello/core/settings.py`（基于 `pydantic-settings` + `python-dotenv`）统一加载与强校验。

### 加载优先级（由高到低）

1. **进程环境变量**（前缀 `ELLO_`，嵌套分隔符 `__`，例如 `ELLO_LOGGING__LEVEL=DEBUG`、`ELLO_API__PORT=8765`）
2. **当前工作目录 `.env`**
3. **`$ELLO_HOME/.env`**（默认 `~/.ello/.env`）
4. **`$ELLO_HOME/config.toml`**（若权限对组/其他用户可读会打印 `chmod 600` 安全告警）
5. **代码内置默认值**

### 严格校验与安全约束

- **零宽容校验**：全部配置段落均为 `ConfigDict(frozen=True, extra="forbid")`，拼错键名或写入已废弃顶层键（`primary_model`、`auxiliary_model`、`channels`）会在启动时立即报错退出。
- **顶层配置段落一览**：`timezone`、`[api]`、`[connectors]`、`[permissions]`、`[execution]`、`[delegation]`、`[harness]`、`[worker]`、`[recovery]`、`[timers]`、`[quiet_hours]`、`[outbox]`、`[logging]`、`[models]`（支持 `source = "config"` 内联 `[models.profiles.<name>]` + `[models.roles]`，或 `source = "file"` 指向外部 `models.json`）、`[model_retry]`、`[context]`、`[memory]`、`[tracing]`、`[web_search]`。
- **部署与常驻运维**：容器化、macOS `launchd` 与 Linux `systemd` 的实际安装、环境变量与自启步骤不在此重复，请直接查阅对应部署手册：
  - Docker Compose：[deploy/docker/README.md](../../deploy/docker/README.md)
  - macOS launchd：[deploy/launchd/README.md](../../deploy/launchd/README.md)
  - Linux systemd：[deploy/systemd/README.md](../../deploy/systemd/README.md)

---

## 2. 统一领域错误码（全部 27 个 `DomainErrorCode`）

所有控制面异常继承自 `DomainError`（`ello/core/errors.py`），由 FastAPI 全局异常处理器统一序列化为标准错误信封：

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

### 完整错误码速查表（`ello/core/errors.py`）

| 错误码（`DomainErrorCode`） | 典型 HTTP | 可重试 | 含义与触发场景 |
| :--- | :---: | :---: | :--- |
| `INVALID_REQUEST` | `400` | 否 | 请求参数或业务语义非法（如空成员列表、非法游标、互斥参数） |
| `INVALID_URI` | `400` | 否 | 资源或文件路径 URI 格式非法 / 越界 |
| `ITEM_TREE_DEPTH_EXCEEDED` | `400` | 否 | WorkItem 父子嵌套深度超过 `MAX_ITEM_TREE_DEPTH = 3` |
| `VALIDATION_ERROR` | `422` | 否 | Pydantic 请求体字段类型、范围或多余键校验失败 |
| `MISSING_AUTH` | `401` | 否 | 请求缺少鉴权凭据 |
| `UNAUTHORIZED` | `401` | 否 | Bearer Token、一次性流票据或 `ELLO_RUN_TOKEN` 无效/已过期 |
| `FORBIDDEN` | `403` | 否 | 调用方无权执行目标操作 |
| `BOT_PROJECT_FORBIDDEN` | `403` | 否 | 目标 Bot 未获得对应 Project 的访问授权 |
| `WORK_ITEM_SCOPE_FORBIDDEN` | `403` | 否 | `/internal/v1/items/*` 跨 Bot 或跨 Swarm 越权读写/关闭 |
| `HARD_BLOCKED_L3` | `403` | 否 | 命中不可绕过的 L3 安全硬红线（含 `full_access` 模式） |
| `TOS_VIOLATION` | `403` | 否 | 违反个人订阅制 CLI 防封号红线（高频 `< 15m` 或 `parallel` 重叠） |
| `RESOURCE_NOT_FOUND` | `404` | 否 | 目标实体（Bot/Group/Session/WorkItem/Harness 等）不存在或已归档 |
| `CONFLICT` | `409` | 否 | 通用资源状态冲突 |
| `REVISION_CONFLICT` | `409` | 是 | 乐观锁 `expected_revision` 与服务端最新版本不一致 |
| `ETAG_CONFLICT` | `409` | 是 | 工作区文件写入时 ETag 乐观锁冲突 |
| `IDEMPOTENCY_CONFLICT` | `409` | 否 | 相同 `Idempotency-Key` 提交了不同请求载荷 |
| `RUN_ACTIVE` | `409` | 否 | 会话存在活跃运行，拒绝互斥操作（如删除/回退冲突） |
| `ITEM_DEPENDENCY_CYCLE` | `409` | 否 | WorkItem 依赖边将形成自环或有向环（`details.cycle_path`） |
| `ITEM_HIERARCHY_CYCLE` | `409` | 否 | WorkItem 修改 `parent_item_id` 将形成父子环 |
| `DIFF_STALE` | `409` | 是 | 代码评审批注或 Patch 锚定的 Git Diff 已过期 |
| `PAYLOAD_TOO_LARGE` | `413` | 否 | 请求体超过 `BodyLimitMiddleware` 字节上限 |
| `RATE_LIMITED` | `429` | 是 | 命中限流策略，按 `retry_after_ms` 退避重试 |
| `INTERNAL_ERROR` | `500` | 否 | 未捕获的服务端内部异常 |
| `SERVICE_UNAVAILABLE` | `503` | 是 | 控制面或关键依赖暂时不可用 |
| `MODEL_UNAVAILABLE` | `503` | 是 | 目标模型不可用或熔断（可附备选降级模型建议） |
| `DESKTOP_HOST_UNAVAILABLE` | `503` | 是 | 桌面宿主桥接未连接，无法执行本机浏览器/桌面动作 |
| `SERVER_DRAINING` | `503` | 是 | 服务端已进入有序停机排水阶段，拒绝新写请求 |

---

## 3. 结构化关联日志（Loguru）

全仓统一使用 `ello/core/logging.py` 导出的 **`log`**（`StructuredLogger`），不直接操作底层 Loguru Sink：

- **强制事件名契约**：每条日志必须带小写蛇形 `event_name`（正则 `^[a-z][a-z0-9_]*$`），校验不通过直接抛 `ValueError`，方便日志检索与指标聚合。
- **自动关联注入（`ello/observability/loguru.py`）**：`build_runtime()` 启动时幂等安装 `install_loguru_trace_patcher()`。每条日志都会自动从 `LogCorrelationContext` 和活跃 OpenTelemetry Span 中补齐 `trace_id`、`span_id`、`request_id`、`run_id`、`session_id`、`bot_id` 等关联字段到 `record["extra"]`。
- **标准库日志接管**：自动拦截 `uvicorn`、`uvicorn.error`、`uvicorn.access`、`sqlalchemy`、`sqlalchemy.engine`、`httpx`、`openai` 写入统一格式（支持 `dev` 可读彩色格式与生产 `json` 结构化格式），日志文件默认落在 `$ELLO_HOME/logs/ello.log`。

---

## 4. 全链路追踪、成本估算与 Langfuse v4 Scores

追踪模块位于 `python/packages/ello/src/ello/tracing/`，通过 `[tracing]` 控制开关与脱敏策略：

- **导出器与内容策略**：
  - `exporter = "none" | "file" | "langfuse"`（默认 `none`；`file` 写入 `$ELLO_HOME/traces/` JSONL；`langfuse` 通过 OTLP/HTTP 推送，必须显式配置 `[tracing.langfuse]` 的 `base_url` 与 `public_key`，Secret 只从环境变量 `secret_key_env` 默认 `LANGFUSE_SECRET_KEY` 读取，严禁写进 `config.toml`）。
  - `content = "metadata" | "full"`（默认 `metadata`，仅导出结构、耗时、状态、模型名与 Token；`full` 才包含原文输入输出与工具参数结果，且全部经过 `SpanAttributeRedactor` 脱敏）。
- **W3C Trace 透传（`tracing/context.py`）**：HTTP 中间件 `TraceContextMiddleware` 解析/回传 `traceparent` 与 `tracestate`；Swarm 邮箱投递和子进程 CLI 执行时自动注入 W3C Trace 环境变量，把一次用户请求 → 调度 → 多 Harness 子进程 → 内部回呼串成完整调用树。
- **统一多 Harness Span（`tracing/harness.py`）**：为 `native`/`claude`/`codex`/`agy` 统一采集四类核心 Span——`harness.run`、`llm.request`、`harness.tool`、`workflow.run`，精确记录单调时钟 `duration_ms`、首 Token 延迟 `ttft_ms`，以及 `approval.requested/answered`、`mailbox.waiting/resumed`、`model.retry`、`prompt_cache.break` 等关键事件。
- **用量与 FinOps 成本估算（`tracing/pricing.py`）**：零 OTel SDK 依赖的纯核算模块。内置主流模型每百万 Token 单价表（`DEFAULT_MODEL_PRICING`，支持 `input`/`output`/`cache_read`/`cache_write`），计算 `cache_hit_ratio`、`cost_usd_est`、`cache_savings_usd_est`，并直接生成 Langfuse v4 规范的 `langfuse.observation.usage_details` 与 `langfuse.observation.cost_details`。
- **轻量 Langfuse v4 Scores 客户端（`tracing/scores.py`）**：直接复用 `httpx.AsyncClient` 调用 `POST /api/public/scores`（零 `langfuse` SDK 依赖），支持 `NUMERIC`、`BOOLEAN`、`CATEGORICAL` 评分自动类型推断，自动清洗 `base_url` 剥离内嵌凭据并生成安全 Trace 深链 `<base_url>/trace/{trace_id}`；上报失败时静默降级记录脱敏错误，绝不反向影响主业务运行。
