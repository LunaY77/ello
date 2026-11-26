# 异常与错误处理

本文件描述 Ello 的错误分类、各层控制责任、异常边界与本机日志隔离规则。完整错误码清单见[错误码规范](error-codes.md)。

## 1. 错误分类与传播规则

| 类别 | 典型场景 | Agent 能否继续 | 对外映射 |
| --- | --- | --- | --- |
| 参数与配置错误 | 模型引用无法解析、输入格式非法、会话标题超长、HTTP 请求体非法 | 拒绝本次操作或请求 | `InvalidParameterError` / `InvalidInputError` / `ModelConfigError`（`A0004`） |
| 取消 | 用户取消运行、会话关闭、`NativeRun.cancel` | 立即结束运行，不视为系统故障 | `RunCancelled` / `RunCancelledError`（`B2003`） |
| 模型错误 | 408/409/429/5xx、断流、上下文超限、401/403 鉴权失败 | 由 `ReActLoop` 按 `RetryPolicy` 重试或经 `Compactor` 被动压缩一次；否则终止运行 | `C1001`–`C1004`、`B2006` |
| 工具错误 | 未知工具、参数 Pydantic 校验失败、业务 `ToolError`、工具超时 | 生成配对 `function_call_output`（`outcome="retry"` 或 `"failed"`）交还模型决定下一步 | `B2101` / `B2102`；连续无效调用耗尽以 `B2103` 终止运行 |
| Environment 错误 | 文件不存在、`roots` 越界 `PermissionError`、命令超时 | 内置工具在边界捕获并转为 `ToolError` | `B2101` / `B2102` |
| 后台任务与外部 Harness | 后台任务失败/取消、外部进程退出或超时 | 经任务完成通知或分派回执回传 | `B2201`、`B2202`、`B2004` |
| 会话与存储错误 | 会话不存在、损坏、加锁冲突、落盘失败 | 拒绝打开或终止任务 | `B2001`、`B2007`、`B2009`、`A0001` |
| 内部错误 | 未满足系统不变量、未预期的运行时异常 | 终止当前任务，异常链记入日志 | `InternalError`（`A0001`） |

`uncertain` 是外部投递（外发队列 `outbox`）或审批执行的运行状态而非内核错误类别：当进程中断导致外部副作用是否已送达无法确认时，恢复流程标记 `uncertain` 而不自动重放，由人工经接口裁决。

## 2. 分层控制责任

- **模型请求层（`ReActLoop._request_model` / `_send`）**：
  - 官方 `openai` SDK 客户端关闭自带重试（`max_retries=0`），所有瞬时重试统一由内核 `RetryPolicy` 驱动（见[模型请求重试](model-retry.md)）；
  - 上下文超限（`B2006`）不消耗普通重试预算，转为触发一次 `"reactive"` 本地压缩并重发；
  - 鉴权错误（401/403 → `C1002`）与其他确定性 4xx 不重试，直接终止运行。
- **工具执行边界（`ToolScheduler`）**：
  - 未知工具或 Pydantic 参数校验失败返回 `outcome="retry"` 的 `function_call_output` 并附修正提示；同一工具连续无效调用耗尽重试上限后，由 `RunState` 抛出 `ToolRetryExhaustedError`（`B2103`）结束运行；
  - 工具抛出的 `ToolError`（含 `ToolTimeoutError`、`Memory*Error`）捕获并转为 `outcome="failed"` 的 `function_call_output`（`metadata` 含 `code` 与 `message`）；
  - 未知非 `ToolError` 异常记录完整 traceback（`logger.exception`），将 `InternalError(exc)` 挂到 `ToolRound.fault`，仍为本轮全部调用补齐配对结果后向上抛出，确保历史不留悬空 `function_call`。
- **运行生命周期（`Agent` / `Session`）**：
  - 运行取消通过取消 producer task 实现，立即打断网络请求、退避等待或工具执行，产出 `RunCancelled` 并将 `run.ended` 记为 `cancelled`，不触发模型重试；
  - `max_runtime` 到期以 `RunTimeoutError`（`B2004`）结束，`max_turns` 耗尽以 `RunLimitError`（`B2005`）结束；
  - 运行前失败（输入非法、模型配置错误、会话繁忙）直接抛 `ElloError`，不写 `run.started`；运行中失败写入 `run.ended(status="failed", error_code=..., error_message=...)`。
- **服务 HTTP API（`ello/api.py` 等）**：
  - 所有路由异常经统一处理器映射为 `{"error": {"code": ..., "message": ..., "details": {}}}`；
  - 未捕获异常返回 HTTP 500 与 `A0001`（`"Internal error"`），不向客户端泄露 Python traceback 或原始第三方异常。

## 3. 异常结构（`ello_agent/errors/__init__.py`）

全部共享错误码与对外安全异常集中在 `ello_agent/errors/__init__.py`：

- `ErrorCode(StrEnum)`（`@unique`）定义稳定五位错误码；
- `ElloError(Exception)` 持有类属性 `code: ErrorCode`、`default_message: str` 与实例属性 `data: JsonValue`、`message`；
- `InternalError(cause)` 固定对外文案 `"Internal server error"`，通过 `__cause__` 保留根因供诊断日志输出；
- 领域子类按职责继承：`ToolError`（含 `ToolTimeoutError`、`MemoryNotFoundError`、`MemoryConflictError`、`MemoryInvalidError`、`MemoryLimitError`）、`ModelProviderError`（含 `ModelAuthError`、`ModelRateLimitedError`、`ModelTimeoutError`）、以及会话/运行/参数类异常。

核心原则：

- 跨层只在边界转换一次，保留 `__cause__` 异常链（含 `classify_model_error` 与 `Agent.compact`），仅在对外响应序列化边界剥离内部根因；
- 工具业务失败优先以 `function_call_output` 返回给模型，不直接中断运行；
- 未知异常不静默吞掉，也不在多个层重复重试；
- 用户取消不包装为普通失败，也不触发模型重试。

## 4. 诊断日志隔离

Ello 服务通过 `ello/observability/logging.py` 的 `configure_logging` 集中配置 Loguru（见 [可观测性](observability.md)）：

- 日志同时以结构化 JSON 输出到 `stdout` 与 `<ELLO_HOME>/logs/ello.log`（10 MB 轮转、保留 5 份 `.gz` 压缩归档、`enqueue=True`）；
- 所有 sink 均显式设置 `diagnose=False`，异常堆栈仅输出帧信息而不打印局部变量的值，防止 API Key 等凭据泄露到日志；
- 诊断日志与会话 JSONL 事实记录严格分离，不进入模型上下文。
