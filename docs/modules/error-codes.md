# 错误码规范

Ello 的错误码参考工作区现有的错误码规范。错误码是对调用方、日志和监控稳定的机器标识；错误文案可以独立调整。

## 格式

错误码固定为五位字符串：

```text
<来源码><四位数字编号>
```

| 来源码 | 含义 | 号段示例 |
| --- | --- | --- |
| `A` | 框架和通用错误 | `A0xxx` |
| `B` | Ello 自身的会话、运行和工具业务错误 | `B2xxx` |
| `C` | 模型 Provider、远端 Environment、存储服务等外部系统错误 | `C1xxx`、`C2xxx`、`C3xxx` |

错误码一旦对外使用，不因枚举排序、文案修改或代码重构而重新编号；废弃编号不立即复用。同一错误语义只能有一个错误码，同一错误码不能对应多个语义。

## 使用

调用方只根据 `code` 判断分支，不根据 `message` 文本判断。`message` 是可读文案，可以调整或国际化。

运行开始前的失败以异常交给调用方，异常带 `code`；运行开始后，错误码放在 `run.ended` 记录的 `error_code` 中（`status = "failed"`，见 [Session](session.md)）。两条路径使用同一套错误码。

标为"未使用"的编号目前没有代码产生，仍保留在 `ErrorCode` 中，不复用。

## 当前编号

### 通用错误：`A0xxx`

| 错误码 | 枚举名 | 含义 |
| --- | --- | --- |
| `A0001` | `SYSTEM_ERROR` | 未知内部错误或未满足系统不变量 |
| `A0002` | `PARAM_ERROR` | 参数校验失败 |
| `A0003` | `MISSING_PARAMETER` | 缺少必要参数 |
| `A0004` | `INVALID_PARAMETER` | 参数格式或取值错误 |
| `A0005` | `UNAUTHORIZED` | 未认证（未使用） |
| `A0006` | `FORBIDDEN` | 无权限（未使用） |
| `A0007` | `NOT_FOUND` | 通用资源不存在（未使用） |
| `A0008` | `TOKEN_EXPIRED` | Token 已过期（未使用） |
| `A0009` | `TOKEN_INVALID` | Token 无效（未使用） |
| `A0010` | `PROTOCOL_UNSUPPORTED` | 握手的协议版本不受支持（未使用） |
| `A0011` | `METHOD_NOT_FOUND` | 请求的方法不存在（未使用） |

配置错误和参数错误使用 `A0002`、`A0003` 或 `A0004`，不再另建 `CONFIG_ERROR` 这类重复码。模型引用无法解析、角色未配置或档案凭据缺失由 `ModelConfigError` 表示，使用 `A0004`。用户输入的格式错误（不支持的内容类型、图片格式或超过体积上限、空序列）由 `InvalidInputError` 表示，同样使用 `A0004`；输入格式合法但当前模型不接受图片是运行领域的能力错误，使用 `B2010`。

### Ello 业务错误：`B2xxx`

| 错误码 | 枚举名 | 含义 |
| --- | --- | --- |
| `B2001` | `SESSION_NOT_FOUND` | 会话不存在 |
| `B2002` | `RUN_BUSY` | 会话已有运行，不能重复启动 |
| `B2003` | `RUN_CANCELLED` | 运行被用户或系统取消 |
| `B2004` | `RUN_TIMEOUT` | 整个 AgentRun 超过定义中的运行期限 |
| `B2005` | `RUN_LIMIT` | AgentRun 耗尽允许的模型轮数 |
| `B2006` | `CONTEXT_OVERFLOW` | 上下文超出模型窗口，且 compaction 后仍无法发出请求 |
| `B2007` | `SESSION_INVALID` | 会话文件缺少头记录、版本不受支持或中间记录损坏 |
| `B2008` | `COMPACTION_FAILED` | Compaction 没有可压缩的内容，或模型没有给出摘要文本 |
| `B2009` | `SESSION_LOCKED` | 会话已被另一个写入者占用 |
| `B2010` | `IMAGE_INPUT_UNSUPPORTED` | 输入含图片，而当前模型档案声明不接受图片（`image_input = false`）；在运行开始前拒绝 |
| `B2011` | `SERVER_DRAINING` | 服务正在停止，不接受新的会话或运行（未使用） |
| `B2012` | `SERVER_BUSY` | 有活动运行，停止请求未指定 drain 或 force（未使用） |
| `B2013` | `REQUEST_NOT_PENDING` | 待应答请求不存在或已被解决（未使用） |
| `B2101` | `TOOL_EXECUTION_FAILED` | 工具业务执行失败，作为 tool 消息 返回 |
| `B2102` | `TOOL_TIMEOUT` | 工具执行超时，作为 tool 消息 返回 |
| `B2103` | `TOOL_RETRY_EXHAUSTED` | 同一工具连续超过 3 次无效调用（参数错误或未知工具），结束 AgentRun |
| `B2201` | `TASK_FAILED` | 后台任务执行失败 |
| `B2202` | `TASK_CANCELLED` | 后台任务被取消 |
| `B2203` | `TASK_UNCERTAIN` | 后台任务副作用结果无法确认 |
| `B2301` | `MEMORY_NOT_FOUND` | 记忆或快照不存在（[Memory](memory.md#33-错误码)） |
| `B2302` | `MEMORY_CONFLICT` | 记忆的 `expected_revision` 与当前不一致，或创建时目标已存在 |
| `B2303` | `MEMORY_INVALID` | 记忆文件存在但格式不合法 |
| `B2304` | `MEMORY_LIMIT` | 创建后超过记忆数量上限 |
| `B2305` | `MEMORY_BUSY` | 已有记忆整理或回退在进行 |
| `B2306` | `MEMORY_DISABLED` | 记忆已在配置中关闭，或没有用户目录 |
| `B2401` | `SCHEDULE_NOT_FOUND` | 定时任务不存在，或不属于调用方所在的会话（[定时任务](schedule.md#错误码)） |
| `B2402` | `SCHEDULE_LIMIT` | 该会话的定时任务数已达上限 |

`B2xxx` 是 Ello 运行领域号段；新增领域先分配子号段，再增加具体编号。工具业务错误的模型可见结果仍由 LiteLLM tool 消息 承载，错误码是其中的结构化业务信息，不创建平行 Tool result DTO。

### 外部系统错误：`C1xxx` 至 `C3xxx`

| 号段 | 领域 | 当前约定 |
| --- | --- | --- |
| `C1xxx` | Model Provider | Provider 返回、限流、超时和鉴权失败 |
| `C2xxx` | Environment 或远端 Sandbox | 远端执行环境连接和执行失败 |
| `C3xxx` | Storage 或其他外部服务 | 外部持久化、连接和服务失败 |

首批模型错误使用以下编号：

| 错误码 | 枚举名 | 含义 |
| --- | --- | --- |
| `C1001` | `MODEL_PROVIDER_ERROR` | Provider 普通失败 |
| `C1002` | `MODEL_AUTH_ERROR` | Provider 鉴权失败，不重试 |
| `C1003` | `MODEL_RATE_LIMITED` | Provider 返回 429 且重试预算内未恢复 |
| `C1004` | `MODEL_TIMEOUT` | 模型请求超时且重试预算内未恢复 |

网络瞬断、5xx 和流提前结束可映射为 `C1001`，是否重试由 `RetryPolicy` 的错误分类和预算决定。错误码表达最终失败原因，不表达某一次重试尝试。

## Python 约束

错误码集中定义在 `ello_agent/errors/` 的 `ErrorCode`（`StrEnum`，`@unique` 防止重复）；默认文案属于对应异常类的 `default_message`，不与编号绑定。异常携带结构化错误码，不由业务代码手工拼接；在 Agent 边界统一转换。

本机日志不建立统一脱敏层。Loguru 是本机诊断日志，默认由当前用户查看；日志可以保留排障所需的原始错误上下文。错误响应仍不得返回 Python traceback 或未控制的第三方异常对象。
