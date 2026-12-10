# 配置分层、错误码、日志与可观测性

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello/src/ello/core/settings.py`、`core/errors.py`、`core/logging.py`、`observability/`、`tracing/`、`api/v1/observability.py`；内核错误码位于 `python/packages/ello-agent/src/ello_agent/errors/__init__.py`
> - **权威契约**：错误响应信封与可观测 API 以 `docs/openapi.json` 为准；部署实操见 [Docker 部署](../../deploy/docker/README.md)、[macOS launchd](../../deploy/launchd/README.md)
> - **不可违反的边界**：所有配置模型启用 `frozen=True, extra="forbid"`，未知键和废弃键直接拒绝启动；日志必须走 `ello.core.logging.log` 且携带小写蛇形 `event_name`；所有 Trace 与评分载荷必须脱敏，Langfuse 密钥绝不写入配置文件。
> - **相关文档**：[本地快速上手与排障](../guides/getting-started-and-troubleshooting.md) · [全栈开发实战](../guides/fullstack-feature-walkthrough.md) · [服务端控制面](../backend/control-plane.md) · [权限引擎与统一收件箱](../backend/permissions-and-inbox.md)
> - **验证命令**：`cd python && uv run pytest tests/unit/config/ tests/unit/observability/ tests/unit/tracing/ -q`

---

## 1. 分层配置系统（`Settings` / `config.toml`）

控制面配置由 `ello/core/settings.py`（基于 `pydantic-settings` + `python-dotenv`）统一加载与强校验。所有配置段落均启用 `ConfigDict(frozen=True, extra="forbid")`，拼错字段或写入已废弃顶层键（`primary_model`、`auxiliary_model`、`channels`、`[connectors.feishu]`）会在启动时直接报错退出。

### 1.1 5 层加载优先级

```mermaid
flowchart TD
    L1["1. 进程环境变量 (OS Env)\n前缀 ELLO_，双下划线嵌套 __\n例: ELLO_API__PORT=18765 / ELLO_LOGGING__LEVEL=DEBUG"] --> M["Settings 强校验合并\n(frozen=True, extra='forbid')"]
    L2["2. 当前工作目录 .env\n仅加载已存在且匹配字段的变量"] --> M
    L3["3. $ELLO_HOME/.env\n默认 ~/.ello/.env (建议 chmod 600)"] --> M
    L4["4. $ELLO_HOME/config.toml\n组/其他用户可读时打印 chmod 600 警告"] --> M
    L5["5. 代码内置默认值\n各 Section Pydantic 模型默认字段"] --> M
    M --> OK["不可变 Settings 实例"]
```

环境变量覆盖规则：统一使用前缀 `ELLO_` 与嵌套分隔符 `__`（大小写不敏感）。例如 `ELLO_API__PORT=18765` 对应 `[api].port`，`ELLO_LOGGING__LEVEL=DEBUG` 对应 `[logging].level`，`ELLO_TRACING__EXPORTER=langfuse` 对应 `[tracing].exporter`。

### 1.2 完整 19 个配置节 `config.toml` 参考模板（真实默认值）

以下模板 100% 对照 `core/settings.py` 及其引用的全部子配置模型核实，可直接作为完整参考：

```toml
# 1) 顶层时区：IANA 时区名（如 "Asia/Shanghai"）；空字符串表示由 TZ 或系统决定
timezone = ""

# 2) [api] HTTP 控制面、鉴权与跨域白名单
[api]
host = "127.0.0.1"                    # 监听地址；容器内可设为 "0.0.0.0"
port = 8765                           # 监听端口（0..65535）
allow_remote = false                  # 是否允许非回环地址监听
token_env = "ELLO_API_TOKEN"          # Bearer Token 读取的环境变量名
cors_origins = [
  "tauri://localhost",
  "http://tauri.localhost",
  "http://127.0.0.1:5173",
  "http://localhost:5173",
]

# 3) [connectors] 外部平台连接器默认策略（具体连接器实例在 SQLite 中经 /v1/connectors 热管理）
[connectors]
auto_start = true                     # 启动时自动拉起已启用的连接器
default_chunk_chars = 4000            # 长回复默认分片字符数（> 0）
default_dedupe_window_minutes = 30    # 入站消息去重窗口（分钟，> 0）

# 4) [permissions] 原生工具权限门禁
[permissions]
ask_tools = []                        # 每次调用前都要求审批的工具名列表
deny_tools = []                       # 直接拒绝的工具名列表
ask_bash = [                          # 命中以下通配符的 bash 命令要求人工审批
  "git push*",
  "gh pr create*",
  "gh pr merge*",
  "gh issue comment*",
  "gh pr comment*",
  "gh release create*",
]

# 5) [execution] 本机命令执行边界与环境变量过滤
[execution]
grants = []                           # 额外授权访问的目录路径列表
env_allow = ["PATH", "HOME", "LANG", "LC_ALL", "TZ", "TERM", "USER", "SHELL", "TMPDIR"]
env = {}                              # 静态注入子进程的额外环境变量字典
env_deny = ["ELLO_API_TOKEN"]         # 强制禁止透传给子进程的环境变量名

# 6) [delegation] 子会话并发分派上限
[delegation]
max_parallel = 3                      # 最大并行子任务数（> 0）
result_max_chars = 8000               # 返回给父会话的结果截断字符数（> 0）

# 7) [harness] 外部 CLI Harness 配置（含 claude_code 与 antigravity）
[harness.claude_code]
bin = "claude"                        # Claude Code 可执行文件名或绝对路径
env_pass = []                         # 额外透传给 claude 子进程的环境变量名

[harness.antigravity]
bin = "agy"                           # Antigravity CLI 可执行文件名或绝对路径
mode = "auto"                         # "accept-edits" | "auto" | "plan"
dangerously_skip_permissions = true   # 是否跳过 CLI 内部交互确认
# model = "gemini-4-neon-medium"      # 可选：覆盖默认模型（默认 None）
# effort = "medium"                   # 可选："low" | "medium" | "high" | "xhigh" | "max"
timeout = -1                          # 超时秒数，-1 表示不限制
env_pass = []                         # 额外透传给 agy 子进程的环境变量名

# 8) [worker] Worker 调度合并窗口
[worker]
merge_window_seconds = 2.0            # 连续入站消息合并窗口（秒，>= 0）

# 9) [recovery] 崩溃恢复与关服宽限
[recovery]
max_resumes = 2                       # 崩溃后单个会话最多自动恢复次数（>= 0）
shutdown_grace_seconds = 10.0         # 停机排水等待宽限（秒，>= 0）

# 10) [timers] 定时器轮询与补跑策略
[timers]
poll_seconds = 30.0                   # 定时器轮询周期（秒，> 0）
schedule_catchup_hours = 12.0         # 离线补跑最大回溯窗口（小时，>= 0）
max_active = 50                       # 最大并发活跃定时器数（>= 1）

# 11) [quiet_hours] 免打扰时段
[quiet_hours]
enabled = true                        # 是否启用免打扰
start = "23:00"                       # 开始时间（HH:MM）
end = "08:00"                         # 结束时间（HH:MM）

# 12) [outbox] 出站队列重试与限流
[outbox]
backoff_seconds = [10, 60, 600, 3600] # 失败退避间隔序列（秒）
max_attempts = 5                      # 最大投递尝试次数（>= 1）
max_sends_per_run = 5                 # 单次运行最多外发条数（>= 1）

# 13) [logging] 日志级别（格式由环境变量 ELLO_LOG_FORMAT=dev|json 控制）
[logging]
level = "INFO"                        # "TRACE" | "DEBUG" | "INFO" | "SUCCESS" | "WARNING" | "ERROR" | "CRITICAL"

# 14) [models] 模型源与角色映射（source = "config" 或 "file" 二选一）
[models]
source = "config"                     # "config"（内联档案）或 "file"（读取 models.json）
# file = "~/.ello/models.json"        # 仅 source = "file" 时生效

[models.profiles."gpt-5.4"]
api_model = "gpt-5.4"
base_url = "https://api.openai.com/v1"
api_key_env = "OPENAI_API_KEY"        # 与 api_key 二选一，推荐用环境变量
http_headers = {}                     # 可选附加 HTTP 头
context_window = 200000               # 可选上下文窗口（> 0）
max_output_tokens = 16000             # 可选最大输出 token（> 0）
reasoning_effort = "medium"           # none | minimal | low | medium | high | xhigh | max | ultra
image_input = true                    # 是否支持图片输入

[models.roles]
primary = "gpt-5.4"                   # 主角色；source="config" 且定义了 profiles 时必填
# auxiliary = "gpt-5.4"               # 辅助角色（记忆抽取等），缺省回退 primary

# 15) [model_retry] 模型请求双预算重试策略
[model_retry]
request_max_retries = 3               # 首帧前瞬时错误重试次数（>= 0）
stream_max_retries = 3                # 流中途断流重试次数（>= 0）
max_delay_ms = 30000                  # 单次退避等待上限（毫秒，> 0）

# 16) [context] 上下文裁剪与摘要压缩策略
[context]
compact_buffer_tokens = 20000         # 自动压缩安全缓冲（>= 0）
keep_recent_tokens = 20000            # 压缩后保留末尾原文预算（>= 0）
# max_context_tokens = -1             # 可选硬上限；None 或 -1 表示使用模型 context_window
prune_tool_output = true              # 压缩前是否先尝试请求级工具输出裁剪
prune_keep_recent_tokens = 40000      # 裁剪时保护的末尾原文预算（>= 0）
prune_min_tokens = 20000              # 预计节省达到该值才推进裁剪水位（>= 0）

# 17) [memory] 记忆索引与后台抽取整理策略
[memory]
enabled = true                        # 关闭后不注入索引、不后台抽取（工具仍可手动调）
model = ""                            # 空字符串时回退 [models.roles].auxiliary
feedback_max_chars = 8000             # <feedback> 自动展开字符上限（-1 表示不限制）
dream_cron = "0 4 * * *"              # 定时记忆整理 Cron（默认每天 04:00）
extract = true                        # 是否启用空闲后台记忆抽取
extract_idle_minutes = 10.0           # 会话空闲多久触发后台抽取（分钟，> 0）
extract_max_window_tokens = 40000     # 抽取窗口最大 token 数（>= 1000）
extract_max_turns = 8                 # 单次抽取最多执行轮次（>= 1）

# 18) [tracing] OpenTelemetry / Langfuse v4 追踪导出
[tracing]
exporter = "none"                     # "none" | "file" | "langfuse"
content = "metadata"                  # "metadata"（仅结构耗时）| "full"（含脱敏原文）
# [tracing.langfuse]                  # exporter = "langfuse" 时必填
# base_url = "http://127.0.0.1:3000"
# public_key = "pk-lf-ello-local-dev"
# secret_key_env = "LANGFUSE_SECRET_KEY"

# 19) [web_search] 原生联网搜索降级链
[web_search]
enabled = true
timeout_seconds = 25.0                # 单次检索总时间预算（秒，> 0）
fallback_order = ["google", "deepseek"]

[web_search.google]
model = "gemini-2.5-flash"
api_key_env = "GEMINI_API_KEY"
base_url = "https://generativelanguage.googleapis.com"

[web_search.deepseek]
model = "deepseek-flash"
api_key_env = "DEEPSEEK_API_KEY"
base_url = "https://api.deepseek.com"
```

---

## 2. 完整错误码体系（控制面 + 内核 + 领域扩展）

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

### 2.1 控制面标准错误码（全部 27 个 `DomainErrorCode`）

| 错误码（`DomainErrorCode`） | 典型 HTTP | 可重试 | 含义与触发场景 |
| :--- | :---: | :---: | :--- |
| `INVALID_REQUEST` | `400` | 否 | 请求参数或业务语义非法（如空成员列表、非法游标、互斥参数） |
| `INVALID_URI` | `400` | 否 | `ello://` 资源或文件路径 URI 格式非法 / 越界 |
| `ITEM_TREE_DEPTH_EXCEEDED` | `400` | 否 | WorkItem 父子嵌套深度超过 `MAX_ITEM_TREE_DEPTH = 3` |
| `VALIDATION_ERROR` | `422` | 否 | Pydantic 请求体字段类型、范围或多余键校验失败 |
| `MISSING_AUTH` | `401` | 否 | 请求缺少鉴权凭据 |
| `UNAUTHORIZED` | `401` | 否 | Bearer Token、一次性流票据或 `ELLO_RUN_TOKEN` 无效/已过期 |
| `FORBIDDEN` | `403` | 否 | 调用方无权执行目标操作 |
| `BOT_PROJECT_FORBIDDEN` | `403` | 否 | 目标 Bot 未获得对应 Project 的访问授权 |
| `WORK_ITEM_SCOPE_FORBIDDEN` | `403` | 否 | `/internal/v1/items/*` 跨 Bot 或跨 Swarm 越权读写/关闭 |
| `HARD_BLOCKED_L3` | `403` | 否 | 命中不可绕过的 L3 安全硬红线（含 `full_access` 模式） |
| `TOS_VIOLATION` | `403` | 否 | 运行期触发上游个人订阅制 CLI 服务条款熔断 |
| `RESOURCE_NOT_FOUND` | `404` | 否 | 目标实体（Bot/Group/Session/WorkItem/Harness 等）不存在或已归档 |
| `CONFLICT` | `409` | 否 | 通用资源状态冲突 |
| `REVISION_CONFLICT` | `409` | 是 | 乐观锁 `expected_revision` 与服务端最新版本不一致 |
| `ETAG_CONFLICT` | `409` | 是 | 工作区文件或 `SOUL.md` 写入时 ETag 乐观锁冲突 |
| `IDEMPOTENCY_CONFLICT` | `409` | 否 | 相同 `Idempotency-Key` 提交了不同请求载荷 |
| `RUN_ACTIVE` | `409` | **是** | 会话已有活跃 Run，拒绝并发冲突操作（等运行结束后可重试） |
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

### 2.2 领域扩展错误码清单（各子服务细粒度错误码）

除上述 27 个基础 `DomainErrorCode` 外，Swarm、工作流、会话与浏览器服务会通过 `DomainError.error_code` 输出更精确的领域错误码：

| 扩展错误码 | 所属服务 | HTTP | 可重试 | 触发场景与处理建议 |
| :--- | :--- | :---: | :---: | :--- |
| `STALE_DISPATCH` | Swarm | `409` | 否 | Worker 携带过期 `dispatch_id` 写回任务（已被重派）；必须立即停止该任务，严禁覆盖 |
| `SWARM_SCOPE_FORBIDDEN` | Swarm | `403` | 否 | 跨 Swarm 越权访问或身份冒充 |
| `SWARM_TARGET_NOT_FOUND` | Swarm | `404` | 否 | 目标 Bot、会话、Swarm 任务或邮箱消息不存在 |
| `SWARM_INVALID_STATE` | Swarm | `409` | 否 | Swarm 任务或邮箱消息处于不允许当前转换的状态 |
| `BROWSER_HANDOFF_ACTIVE` | Browser | `409` | 是 | 浏览器标签页正处于人工接管中，自动化动作暂停等待交还 |
| `BROWSER_HANDOFF_REQUIRED` | Browser | `409` | 是 | 遇到登录/验证码等需要人工接管的页面状态 |
| `HOME_SESSION_BUSY` | Sessions | `409` | 是 | Bot 的 Home 会话当前繁忙，无法执行冲突操作 |
| `WORKFLOW_CLI_COMPLIANCE_VIOLATION` | Workflows | `422` | 否 | 个人订阅制外部 CLI 触发创建/更新期防封号校验（周期 `< 15m` 或 `parallel` 重叠），需切 `native` 或放宽周期 |
| `WORKFLOW_OVERLAP_SKIPPED` | Workflows | `409` | 是 | 工作流已有活跃执行且 `overlap_policy="skip"`，跳过本次重叠触发 |
| `WORKFLOW_INVALID_SCHEDULE` | Workflows | `422` | 否 | Cron 表达式、间隔秒数、事件模式或 IANA 时区非法 |
| `WORKFLOW_VALIDATION_ERROR` | Workflows | `422` | 否 | 工作流字段校验失败（如非法 precheck 命令或关联目标无效） |

### 2.3 `ello_agent` 内核五位错误码总表（全部 38 个 `ErrorCode`）

内核层（`ello_agent/errors/__init__.py`）采用五位分类码：`A` 通用协议、`B` Ello 业务（`B20xx` 会话/运行、`B21xx` 工具、`B22xx` 后台任务、`B23xx` 记忆）、`C` 外部模型上游。

| 类别 | 错误码 | 枚举名 | 说明 |
| :--- | :---: | :--- | :--- |
| **A 通用（11）** | `A0001` | `SYSTEM_ERROR` | 内部未预期异常（`InternalError`，隐藏细节） |
| | `A0002` | `PARAM_ERROR` | 通用参数错误 |
| | `A0003` | `MISSING_PARAMETER` | 缺少必填参数 |
| | `A0004` | `INVALID_PARAMETER` | 参数非法、用户输入非法或模型配置非法（`InvalidParameterError` / `InvalidInputError` / `ModelConfigError`） |
| | `A0005` | `UNAUTHORIZED` | 未认证 |
| | `A0006` | `FORBIDDEN` | 无权限 |
| | `A0007` | `NOT_FOUND` | 资源不存在 |
| | `A0008` | `TOKEN_EXPIRED` | Token 已过期 |
| | `A0009` | `TOKEN_INVALID` | Token 无效 |
| | `A0010` | `PROTOCOL_UNSUPPORTED` | 协议版本不支持 |
| | `A0011` | `METHOD_NOT_FOUND` | 方法不存在 |
| **B20 会话/运行（13）** | `B2001` | `SESSION_NOT_FOUND` | 会话不存在（`SessionNotFoundError`） |
| | `B2002` | `RUN_BUSY` | 同一 Agent 已有活动运行或手动压缩（`RunBusyError`） |
| | `B2003` | `RUN_CANCELLED` | 运行被调用方取消（`RunCancelledError`） |
| | `B2004` | `RUN_TIMEOUT` | 运行超过 `max_runtime`（`RunTimeoutError`） |
| | `B2005` | `RUN_LIMIT` | 运行耗尽 `max_turns`（`RunLimitError`） |
| | `B2006` | `CONTEXT_OVERFLOW` | 上下文超限且被动压缩后仍溢出（`ContextOverflowError`） |
| | `B2007` | `SESSION_INVALID` | 会话文件缺头、版本不支持或损坏（`SessionInvalidError`） |
| | `B2008` | `COMPACTION_FAILED` | 无可压缩内容或模型返回空摘要（`CompactionError`） |
| | `B2009` | `SESSION_LOCKED` | 会话已被其他写入者锁定（`SessionLockedError`） |
| | `B2010` | `IMAGE_INPUT_UNSUPPORTED` | 输入含图片但当前模型不支持（`ImageInputUnsupportedError`） |
| | `B2011` | `SERVER_DRAINING` | 服务端正在停机排水 |
| | `B2012` | `SERVER_BUSY` | 服务端繁忙 |
| | `B2013` | `REQUEST_NOT_PENDING` | 审批/等待请求已不在待处理态 |
| **B21 工具（3）** | `B2101` | `TOOL_EXECUTION_FAILED` | 工具业务失败（`ToolError`，作为失败结果交还模型） |
| | `B2102` | `TOOL_TIMEOUT` | 单次工具调用超时（`ToolTimeoutError`） |
| | `B2103` | `TOOL_RETRY_EXHAUSTED` | 某工具连续无效调用超过 3 次（`ToolRetryExhaustedError`） |
| **B22 后台任务（3）** | `B2201` | `TASK_FAILED` | 后台任务或外部 CLI 子进程执行失败 |
| | `B2202` | `TASK_CANCELLED` | 后台任务被取消 |
| | `B2203` | `TASK_UNCERTAIN` | 后台任务副作用结果无法确认 |
| **B23 记忆（4）** | `B2301` | `MEMORY_NOT_FOUND` | 记忆不存在或归属其他项目（`MemoryNotFoundError`） |
| | `B2302` | `MEMORY_CONFLICT` | `expected_revision` 冲突或自动整理命中 `manual`（`MemoryConflictError`） |
| | `B2303` | `MEMORY_INVALID` | 记忆文件格式非法（`MemoryInvalidError`） |
| | `B2304` | `MEMORY_LIMIT` | 超过 `MAX_TOPICS = 120` 上限（`MemoryLimitError`） |
| **C10 模型上游（4）** | `C1001` | `MODEL_PROVIDER_ERROR` | 上游模型请求失败（`ModelProviderError`） |
| | `C1002` | `MODEL_AUTH_ERROR` | 上游拒绝凭据 HTTP 401/403（`ModelAuthError`） |
| | `C1003` | `MODEL_RATE_LIMITED` | 上游限流 HTTP 429 且重试耗尽（`ModelRateLimitedError`） |
| | `C1004` | `MODEL_TIMEOUT` | 上游请求超时 HTTP 408/Timeout（`ModelTimeoutError`） |

---

## 3. 结构化关联日志（Loguru）

全仓统一使用 `ello/core/logging.py` 导出的 **`log`**（`StructuredLogger`），不直接操作底层 Loguru Sink：

- **强制事件名契约**：每条日志必须带小写蛇形 `event_name`（正则 `^[a-z][a-z0-9_]*$`），校验不通过直接抛 `ValueError`。
- **自动关联注入（`ello/observability/loguru.py`）**：启动时幂等安装 `install_loguru_trace_patcher()`，自动从 `LogCorrelationContext` 和活跃 OpenTelemetry Span 补齐 `trace_id`、`span_id`、`request_id`、`run_id`、`session_id`、`bot_id`。
- **标准库接管与脱敏**：接管 `uvicorn`、`sqlalchemy`、`httpx`、`openai`；所有 Sink 固定 `diagnose=False`，防止异常堆栈打印含 API Key 的局部变量。
- **文件轮转与双格式**：日志文件固定以 JSON 异步（`enqueue=True`）写入 `$ELLO_HOME/logs/ello.log`，**单文件上限 `10 MB`、保留 `5` 份 `.gz` 压缩历史**；标准输出通过 `ELLO_LOG_FORMAT` 切换（默认 `json`，设为 `dev` 时输出彩色可读格式）。

### `dev` 格式真实样例（stdout 开发调试）

```text
2026-12-10 22:15:03.412 | INFO     | ello.services.runs.gate:acquire:168 | {'event_name': 'run_slot_acquired', 'trace_id': '4bf92f3577b34da6a3ce929d0e0e4736', 'run_id': 'run_01jf...', 'bot_id': 'bot_01je...', 'harness_id': 'native'} - 并发槽获取成功
```

### `json` 格式真实样例（`$ELLO_HOME/logs/ello.log` 与生产 stdout）

```json
{"text": "...", "record": {"level": {"name": "INFO"}, "message": "并发槽获取成功", "time": {"repr": "2026-12-10 22:15:03.412000+08:00"}, "extra": {"event_name": "run_slot_acquired", "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736", "span_id": "00f067aa0ba902b7", "run_id": "run_01jf...", "session_id": "sess_01jf...", "bot_id": "bot_01je...", "harness_id": "native"}}}
```

---

## 4. 全链路追踪、成本估算与 Langfuse v4 Scores

追踪模块位于 `python/packages/ello/src/ello/tracing/`，通过 `[tracing]` 控制导出器与内容脱敏策略：

- **导出器**：`exporter = "none" | "file" | "langfuse"`（默认 `none`；`file` 写入 `$ELLO_HOME/traces/` JSONL；`langfuse` 走 OTLP/HTTP，Secret 只从 `secret_key_env` 默认 `LANGFUSE_SECRET_KEY` 读取，绝不写入 `config.toml`）。
- **内容策略**：`content = "metadata" | "full"`（默认 `metadata` 只上报结构、耗时、状态、模型名与 Token；`full` 额外上报经 `SpanAttributeRedactor` 脱敏后的原文与工具参数结果）。
- **W3C Trace 透传**：`TraceContextMiddleware` 解析/回传 `traceparent` 与 `tracestate`；Swarm 邮箱投递和子进程 CLI 自动注入 W3C 环境变量。
- **FinOps 成本与 Langfuse v4 Scores**：`tracing/pricing.py` 零 OTel 依赖计算 `cache_hit_ratio`、`cost_usd_est` 与 `cache_savings_usd_est`；`tracing/scores.py` 复用 `httpx.AsyncClient` 上报 `POST /api/public/scores` 并失败静默降级。

### 4.1 单次 Run 的 OTel Span 嵌套树

```mermaid
flowchart TD
    HTTP["HTTP Request Span (TraceContextMiddleware)\ntraceparent 透传"] --> RUN["harness.run\nharness_id / session_id / run_id / duration_ms"]
    RUN --> LLM1["llm.request (Turn 1)\nmodel / ttft_ms / usage_details / cost_details\nevents: model.retry, prompt_cache.break"]
    RUN --> TOOL1["harness.tool (read / grep / bash)\ntool_name / status / duration_ms\nevents: approval.requested, approval.answered"]
    RUN --> MAIL["mailbox.waiting / mailbox.resumed\n(Swarm 同步等待时释放并发槽)"]
    RUN --> LLM2["llm.request (Turn 2)\n最终回答生成"]
    WF["workflow.run (定时/事件工作流触发)"] -. "父级 Span" .-> RUN
```

### 4.2 `GET /v1/observability/status` 响应示例

调用 `GET /v1/observability/status` 可随时核验脱敏后的 Langfuse 配置、Trace 深链模板与本进程导出健康计数（未装 OTel SDK 时零开销返回）：

```json
{
  "exporter": "langfuse",
  "content_policy": "metadata",
  "langfuse_configured": true,
  "langfuse_base_url": "http://127.0.0.1:3000",
  "trace_url_template": "http://127.0.0.1:3000/trace/{trace_id}",
  "export_health": {
    "exported_spans": 42,
    "failed_exports": 0,
    "dropped_spans": 0,
    "last_error": null,
    "last_export_at": "2026-12-10T14:20:05.112Z",
    "last_error_at": null
  }
}
```
