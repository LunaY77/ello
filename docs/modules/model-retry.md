# 模型请求重试

本文件描述内核与官方 `openai` Python SDK 配合完成的模型流式请求、错误分类与重试机制。相关源码位于 `ello_agent/models/base.py`、`ello_agent/models/retry.py` 与 `ello_agent/loop/react.py`。

## 1. 客户端与单层重试边界

模型请求通过官方 `openai` SDK（`AsyncOpenAI` 子类 `_ProfileClient`）直连 OpenAI Responses API（`client.responses.create(..., stream=True)`），并在客户端层彻底关闭 SDK 自带重试与环境变量代理干扰：

- **`_ProfileClient` 与 `ModelClientPool`**（`ello_agent/models/base.py`）：
  - `default_headers` 仅保留 `Accept: application/json` 与 `Content-Type: application/json`，不发送多余头；认证凭据仅由模型配置显式传入（未配置 `api_key` 时以 `Authorization: omit` 省略头）；
  - **`max_retries=0`**：关闭 `openai` SDK 自身重试，避免与内核重试预算叠加；
  - **`http_client=DefaultAsyncHttpxClient(trust_env=False, follow_redirects=False)`**：忽略环境变量代理配置并禁止自动重定向；`CatalogResolver` 通过 `ModelClientPool` 复用底层 HTTP 连接池，并在 `aclose()` 时统一释放；
  - 请求始终无状态发送（`store=False`），以 `tenacity.AsyncRetrying` 配合 `_stream_once()` 管理流生命周期与重试。

重试只在 `ReActLoop._send()` 这一层执行，属于单次模型请求，不重启整个运行，也不重放已经完成的工具调用：

```text
ReActLoop._request_model()
  -> _send(await context.build(), state, visible=True)
       -> model.stream(messages, tools)
       -> 逐事件处理：
            response.output_text.delta / response.reasoning_*_text.delta → emit ModelStream
            response.completed / response.incomplete(max_output_tokens)  → output_items() 返回完整项列表
            error / response.failed / 流提前结束                          → 抛 IncompleteResponseError
       -> 异常捕获：
            not is_model_error(exc) → 原样向上抛出（转为 InternalError）
            RetryPolicy.delay(exc, attempt, streamed)：
              None  → raise classify_model_error(exc)
              delay → 清空 _inflight，记录 warning，emit ModelRetrying(attempt, delay, error)，
                      asyncio.sleep(delay)，重发同一请求
  -> 若抛出 ContextOverflowError：
       触发一次 compactor.compact("reactive", state)，成功后重新 build 并再发一次 _send()
```

- 流式输出中途失败时，未完成的增量不会写入历史；内核发出 `ModelRetrying` 通知上层（例如 Ello 服务的 `NativeHarness` 发出 `ModelEvent("retry")`）丢弃当前实时响应并等待重发；
- 摘要请求（`ReActLoop._send_hidden`，`visible=False`）共用同一条 `_send` 重试路径，不向用户推送 `ModelStream`。

## 2. 错误判定与分类（`ello_agent/models/retry.py`）

所有判定均沿异常链（`__cause__` / `__context__`，带防环集合）检查：

### 模型错误识别（`is_model_error`）

命中以下任一条件视为模型层错误（而非 Ello 自身缺陷）：

- `openai.OpenAIError`、`httpx.HTTPError`、`TimeoutError`、`IncompleteResponseError`；
- 带有整数 `status_code` 属性的异常；
- 类型 MRO 包含 `APIConnectionError` 或 `APITimeoutError` 的异常。

### 可重试错误（`is_retryable`）

- 存在 HTTP 状态码时：仅 `408`、`409`、`429` 以及所有 `>= 500` 的服务端错误可重试；
- 不存在 HTTP 状态码时：`OpenAIError`（如流中途连接断开或响应无法解析）、`httpx.TransportError`、`TimeoutError`、`IncompleteResponseError`（流正常结束却未产出终态响应、无输出项、或 `response.failed`/`error`/`incomplete` 非 `max_output_tokens` 原因），以及 `APIConnectionError` / `APITimeoutError`。

### 不重试错误

- **鉴权失败**：HTTP `401`、`403`，直接映射为 `ModelAuthError`（`C1002`）；
- **上下文超限**：HTTP `400` 或 `413` 且响应体/异常文案匹配 `is_context_overflow`（见 [Compaction 上下文超限识别](compaction.md#失败处理与上下文超限识别)），直接映射为 `ContextOverflowError`（`B2006`），交由 `ReActLoop._request_model()` 转为一次被动压缩（`reactive`）后重发；
- **其他 4xx 客户端错误**：不重试；
- **取消与超时**：`asyncio.CancelledError`、运行 `max_runtime` 超时直接中断请求与退避等待，不进入重试；
- **非模型异常**：直接向上抛出，由 Agent 边界转为 `InternalError`（`A0001`）。

### 最终错误映射（`classify_model_error`）

| 条件 | 映射异常 | 错误码 |
| --- | --- | --- |
| `is_context_overflow(exc)` | `ContextOverflowError` | `B2006` |
| `status_code in {401, 403}` | `ModelAuthError` | `C1002` |
| `status_code == 429` | `ModelRateLimitedError` | `C1003` |
| `status_code == 408` 或异常链含 `TimeoutError`、`httpx.TimeoutException`、`openai.APITimeoutError` | `ModelTimeoutError` | `C1004` |
| 其他模型错误 | `ModelProviderError` | `C1001` |

对外仅返回上述异常的稳定错误码与安全默认文案；上游原始错误细节只写入服务端诊断日志。

## 3. 配置与退避策略（`RetryPolicy`）

配置位于 `<ELLO_HOME>/config.toml` 的 `[model_retry]` 段：

```toml
[model_retry]
request_max_retries = 3   # 收到首个流事件前失败的额外重试次数（>= 0）
stream_max_retries = 3    # 收到流事件后失败的额外重试次数（>= 0）
max_delay_ms = 30000      # 单次等待上限（毫秒，> 0）
```

- **两类独立预算**：`ReActLoop._send` 使用 `attempts: Counter[bool]` 按 `streamed`（失败前是否已收到除终态/错误外的流事件）分别计数；
- **`Retry-After` 优先**：依次检查响应头 `retry-after-ms`（毫秒）与 `retry-after`（秒数或 HTTP 日期），取非负秒数；若服务端建议等待超过 `max_delay_ms / 1000`，`delay()` 返回 `None` 直接放弃重试，避免请求长期挂起；
- **指数退避与抖动**：未提供 `Retry-After` 时：
  ```text
  delay = min(max_delay_ms / 1000, 0.5 * 2 ** (attempt - 1)) * random.uniform(0.5, 1.0)
  ```

## 4. 事件与用量记录

- **事件**：每次准备重试前发布 `ModelRetrying(attempt: int, delay: float, error: ElloError)`，其中 `error` 是已分类的安全错误；服务流式接口据此重置正在展示的实时响应；
- **用量**：每次流事件若携带 `response.usage` 会暂存到 `_inflight`，重试前会清空 `_inflight`；若请求最终失败或被取消，已上报的 `_inflight` 会随 `aborted_usage` 记入 `run.ended`，避免漏计已消耗 Token。重试日志仅写入 Loguru，不写入会话 JSONL。
