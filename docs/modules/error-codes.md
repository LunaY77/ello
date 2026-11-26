# 错误码规范

错误码是对调用方、日志与监控稳定的机器标识；错误文案可以独立调整，调用方应只根据 `code` 判断分支，不解析 `message` 文本。

## 格式与号段

错误码固定为五位字符串：`<来源码><四位数字编号>`。

| 来源码 | 含义 | 号段 |
| --- | --- | --- |
| `A` | 框架、认证与通用请求错误 | `A0xxx` |
| `B` | Ello 业务错误（会话、运行、工具、任务、记忆） | `B2xxx` |
| `C` | 外部系统错误（模型 Provider、远端环境与外部存储） | `C1xxx`–`C3xxx` |

错误码一经分配不因重构重新编号；标为"保留未用"的编号仍留在 `ErrorCode` 枚举中，不随意复用。

## 定义与使用位置

- **内核枚举与异常**：统一定义在 `ello_agent/errors/__init__.py`（`ErrorCode` `StrEnum` + `@unique`，以及 `ElloError` 及其子类）。运行开始前的失败直接抛出带 `code` 的 `ElloError`；运行开始后的失败记入 `run.ended` 的 `error_code` 与 `error_message`。
- **服务 HTTP API**：`ello/api.py`、`ello/proactive_api.py`、`ello/delegation_api.py`、`ello/memory_api.py` 通过 `Fault(status, code, detail)` 返回统一 JSON 错误体 `{"error": {"code": ..., "message": ..., "details": {}}}`。

## 完整编号表

### 通用错误：`A0xxx`

| 错误码 | 枚举名 | 状态 | 产生位置与含义 |
| --- | --- | --- | --- |
| `A0001` | `SYSTEM_ERROR` | 活跃 | `ElloError` / `InternalError` 默认码；HTTP 500 未捕获异常兜底；`NativeHarness` 异常兜底 |
| `A0002` | `PARAM_ERROR` | 保留未用 | 保留的通用参数校验错误 |
| `A0003` | `MISSING_PARAMETER` | 保留未用 | 保留的缺少必要参数错误 |
| `A0004` | `INVALID_PARAMETER` | 活跃 | `InvalidParameterError`、`InvalidInputError`、`ModelConfigError`；HTTP `Fault` 默认码（400/413 请求体非法、字段校验失败、体积超限） |
| `A0005` | `UNAUTHORIZED` | 活跃 | HTTP `Gate`（401）：缺少 `Authorization` 头 |
| `A0006` | `FORBIDDEN` | 活跃 | HTTP 403/409：子会话只读（`api.py`）、外发队列非 `uncertain` 状态不可裁决（`api.py`）、任务已结束不可取消或定时器状态冲突（`proactive_api.py`） |
| `A0007` | `NOT_FOUND` | 活跃 | HTTP 404：事件/图片/外发队列条目不存在（`api.py`）、审批/任务/定时器不存在（`proactive_api.py`）、会话无原始记录（`delegation_api.py`）、未知指令文件（`memory_api.py`）及 Starlette `HTTPException` 兜底 |
| `A0008` | `TOKEN_EXPIRED` | 保留未用 | 保留的 Token 过期错误 |
| `A0009` | `TOKEN_INVALID` | 活跃 | HTTP `Gate`（401）：携带了无效的 `Authorization` 头或 Bearer Token 不匹配 |
| `A0010` | `PROTOCOL_UNSUPPORTED` | 保留未用 | 保留的协议版本不受支持错误 |
| `A0011` | `METHOD_NOT_FOUND` | 保留未用 | 保留的方法不存在错误 |

### Ello 业务错误：`B2xxx`

#### 会话、运行与服务控制（`B20xx`）

| 错误码 | 枚举名 | 状态 | 产生位置与含义 |
| --- | --- | --- | --- |
| `B2001` | `SESSION_NOT_FOUND` | 活跃 | `SessionNotFoundError`；HTTP 404 会话不存在（`api.py`、`delegation_api.py`） |
| `B2002` | `RUN_BUSY` | 活跃 | `RunBusyError`：会话已有活动运行或手动压缩 |
| `B2003` | `RUN_CANCELLED` | 活跃 | `RunCancelledError`：运行被用户或系统取消 |
| `B2004` | `RUN_TIMEOUT` | 活跃 | `RunTimeoutError`：运行超过 `max_runtime`（含 `ClaudeCodeHarness` 运行超时） |
| `B2005` | `RUN_LIMIT` | 活跃 | `RunLimitError`：运行耗尽 `max_turns` |
| `B2006` | `CONTEXT_OVERFLOW` | 活跃 | `ContextOverflowError`：上下文超出模型窗口且被动压缩后仍无法发出请求 |
| `B2007` | `SESSION_INVALID` | 活跃 | `SessionInvalidError`：会话记录缺少头记录、版本不受支持或中间记录损坏 |
| `B2008` | `COMPACTION_FAILED` | 活跃 | `CompactionError`：没有可压缩内容或模型未给出摘要文本 |
| `B2009` | `SESSION_LOCKED` | 活跃 | `SessionLockedError`：会话文件已被另一个写入者占用 |
| `B2010` | `IMAGE_INPUT_UNSUPPORTED` | 活跃 | `ImageInputUnsupportedError`：输入含图片而当前模型配置 `image_input = false` |
| `B2011` | `SERVER_DRAINING` | 活跃 | HTTP `Gate`（503）：服务处于停机排空阶段（`worker.stopping`），拒绝非 `GET`/`HEAD` 请求 |
| `B2012` | `SERVER_BUSY` | 保留未用 | 保留的服务繁忙错误 |
| `B2013` | `REQUEST_NOT_PENDING` | 活跃 | HTTP 409（`proactive_api.py`）：审批请求已处理（`AlreadyAnswered`） |

#### 工具（`B21xx`）

| 错误码 | 枚举名 | 状态 | 产生位置与含义 |
| --- | --- | --- | --- |
| `B2101` | `TOOL_EXECUTION_FAILED` | 活跃 | `ToolError`：工具业务失败，作为 `outcome="failed"` 的 `function_call_output` 返回给模型 |
| `B2102` | `TOOL_TIMEOUT` | 活跃 | `ToolTimeoutError`：单次工具执行超时，作为失败工具结果返回给模型 |
| `B2103` | `TOOL_RETRY_EXHAUSTED` | 活跃 | `ToolRetryExhaustedError`：同一工具连续无效调用超过重试上限，终止运行 |

#### 任务与外部 Harness（`B22xx`）

| 错误码 | 枚举名 | 状态 | 产生位置与含义 |
| --- | --- | --- | --- |
| `B2201` | `TASK_FAILED` | 活跃 | 后台任务执行失败；`ClaudeCodeHarness` 外部子进程非零退出、错误结果或启动/读取失败 |
| `B2202` | `TASK_CANCELLED` | 活跃 | 后台任务被取消 |
| `B2203` | `TASK_UNCERTAIN` | 保留未用 | 保留的后台任务结果不确定错误码 |

#### 记忆（`B23xx`）

| 错误码 | 枚举名 | 状态 | 产生位置与含义 |
| --- | --- | --- | --- |
| `B2301` | `MEMORY_NOT_FOUND` | 活跃 | `MemoryNotFoundError`；HTTP 404（`memory_api.py`） |
| `B2302` | `MEMORY_CONFLICT` | 活跃 | `MemoryConflictError`；HTTP 409 记忆或指令文件 `expected_revision` 冲突（`memory_api.py`） |
| `B2303` | `MEMORY_INVALID` | 活跃 | `MemoryInvalidError`；HTTP 400 记忆/指令文件非法、保留名、字段或参数非法（`memory_api.py`） |
| `B2304` | `MEMORY_LIMIT` | 活跃 | `MemoryLimitError`：达到 120 份 topic 上限；HTTP 400（`memory_api.py`） |
| `B2306` | *(HTTP 字符串码)* | 活跃 | `ello/memory_api.py` 在 `[memory].enabled = false` 时直接返回 `Fault(409, "B2306", "Memory is disabled")`（未定义在内核 `ErrorCode` 枚举中） |

### 外部系统错误：`C1xxx`–`C3xxx`

| 号段 | 领域 |
| --- | --- |
| `C1xxx` | 模型 Provider（当前活跃实现） |
| `C2xxx` | 远端执行环境 / Sandbox（预留） |
| `C3xxx` | 外部存储与其他外部服务（预留） |

当前 `ErrorCode` 定义的模型错误码：

| 错误码 | 枚举名 | 状态 | 产生位置与含义 |
| --- | --- | --- | --- |
| `C1001` | `MODEL_PROVIDER_ERROR` | 活跃 | `ModelProviderError`：模型 Provider 一般失败、5xx、连接断开或流未完成且重试预算耗尽 |
| `C1002` | `MODEL_AUTH_ERROR` | 活跃 | `ModelAuthError`：Provider 鉴权失败（HTTP 401/403），不重试 |
| `C1003` | `MODEL_RATE_LIMITED` | 活跃 | `ModelRateLimitedError`：Provider 返回 HTTP 429 且重试预算内未恢复 |
| `C1004` | `MODEL_TIMEOUT` | 活跃 | `ModelTimeoutError`：模型请求超时且重试预算内未恢复 |
