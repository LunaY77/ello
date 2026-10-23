# 模型请求重试设计

状态：已实现（`ello_agent/models/retry.py` 与 `ReActLoop._request_model()`）。compact-and-retry 等待 compaction 设计。

## 1. 参考实现结论

### Claude Code

Claude Code 的 API 重试按错误类别判断：连接错误、408、409、429、5xx 属于候选重试；401 会先清理/刷新凭据后重试；OAuth token revoked 可以走凭据恢复；默认最大重试次数为 10，并支持 `Retry-After` 和统一限流 reset 时间。它还区分前台用户等待的请求和后台摘要/标题等辅助请求，避免后台请求在容量紧张时放大流量。Ello 不照搬其鉴权恢复和配额文本分类。

### Codex

Codex 的 Responses 流重试在一次 turn 内进行。错误对象提供 retry delay 和 `Retry-After`，调用方在延迟后重新发起同一请求；网络连接失败有独立的连接重试退避，从 5 秒开始并上限 60 秒。达到采样重试上限后才考虑从 WebSocket 切换 HTTPS。重试通知会进入会话事件，使用户知道当前请求没有静默挂起。

### PI

PI 将 408、409、429、5xx、overloaded、网络错误、超时、WebSocket 断开和流提前结束归为可重试错误；其实现还尝试识别 quota/billing 文本。Ello 不通过错误正文猜测下游配额是否耗尽，429 统一按有限预算重试，最终保留并返回 provider 错误。PI 的指数退避、最大延迟和可取消等待值得沿用。上下文超限另走一次 compaction-and-retry 恢复，不与普通网络重试混用。

## 2. 重试边界

重试属于一次模型请求，不重启整个 AgentRun，不重新执行已经完成的 ToolCall。重试循环位于 `ReActLoop._request_model()`，是否重试和等待多久由纯策略对象 `RetryPolicy` 决定：

```text
ReActLoop._request_model()
  -> context.build() 生成本次请求
  -> model.request_stream(...)，逐个 emit ModelStream
  -> 失败：is_model_error? 否 → 作为内部错误抛出
  -> RetryPolicy.delay(error, attempt, streamed)
       None  → classify_model_error(error) 作为运行终态
       delay → emit ModelRetrying，asyncio.sleep(delay)，重发同一请求
  -> 成功：只返回完整 assistant 消息，由 Loop append
```

模型流已经输出但没有收到完整响应时，丢弃未完成的增量并重发同一个请求；`ModelRetrying` 事件告诉消费者丢弃本次请求已展示的增量。历史中不会留下半条响应。未形成完整 ToolCall 前不执行工具；已经交给 ToolScheduler 的 ToolCall 不会因为后续模型请求失败而重放。

provider SDK 自带的重试全部关闭（client 以 `max_retries=0` 构造），重试只在这一层发生，避免次数叠加。

## 3. 错误分类

LiteLLM 把 provider 错误映射为继承 openai SDK 的异常并带 `status_code`；流中途抛出的异常不一定经过它的映射，`RetryPolicy` 因此沿异常链按 `status_code`、`response.headers` 和连接类异常名识别。LiteLLM 自身的重试关闭（`num_retries=0`），重试只由 `RetryPolicy` 负责一层。

### 可重试

- HTTP 408、409、429 和所有 5xx（包括 overloaded 的 529）；429 在预算内统一重试，不根据错误正文猜测 quota/billing 状态；
- 无状态码的 `OpenAIError`（流中途的连接失败或无法解析的响应）、`APIConnectionError`/`APITimeoutError`、httpx 传输错误和超时，以及 `IncompleteResponseError`（流正常结束却没有任何内容）；
- 流提前结束（`UnexpectedModelBehavior`）。

### 单独恢复

- 上下文超限：由 ContextManager 压缩后重试一次，不消耗普通重试预算。TODO：等待 compaction 设计后实现。

### 不重试

- 所有鉴权错误（401、403），最终映射为 `MODEL_AUTH_ERROR`；
- 普通 400、404 等确定性客户端/能力错误；
- 用户取消、`max_runtime` 超时和 Server 关闭；
- Ello 自身缺陷（非模型异常），直接作为 `InternalError` 结束运行；
- Tool 参数错误、Tool 失败和 Environment 业务错误，它们不属于模型请求。

最终错误映射：401/403 → `C1002`，429 → `C1003`，超时 → `C1004`，其他 → `C1001`；对外文案固定，provider 响应正文只进入服务端日志。

## 4. 配置和退避

配置位于 `config.toml` 的 `[model_retry]`：

```toml
[model_retry]
request_max_retries = 3   # 收到第一个流事件之前失败的额外重试次数
stream_max_retries = 3    # 收到流事件之后失败的额外重试次数
max_delay_ms = 30000      # 单次等待上限
```

两类预算分别计数。每次重试优先使用服务端的 `retry-after-ms` 或 `Retry-After`（秒数或 HTTP 日期）；没有服务端建议时使用指数退避并加入抖动：

```text
delay = min(max_delay, 0.5s * 2^(attempt - 1)) * random(0.5, 1.0)
```

服务端建议的等待超过 `max_delay_ms` 时不再重试，直接以对应错误结束运行，不让普通 AgentRun 长时间挂起。无人值守任务的长期重试属于未来 Task/Schedule 策略。

## 5. 取消、事件和持久化

退避使用 `asyncio.sleep`，运行取消或 `max_runtime` 到期会立即打断等待和 provider 请求，不进入下一次尝试。

每次重试前发布 `ModelRetrying(attempt, delay, error)`，`error` 是已分类的安全错误；最终失败以 `RunFailed` 结束运行。重试尝试和 provider 原始错误写入 Loguru 诊断日志，不写入会话消息历史。

## 6. 待确认

- 是否为无人值守 AgentRun 提供独立的长期重试策略；
- compact-and-retry 的触发条件和预算。
