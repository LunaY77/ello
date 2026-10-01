# 错误码规范

Ello 的错误码参考工作区现有的错误码规范。错误码是对 Client、日志和监控稳定的机器标识；错误文案和协议状态可以独立调整。

## 格式

错误码固定为五位字符串：

```text
<来源码><四位数字编号>
```

| 来源码 | 含义 | 号段示例 |
| --- | --- | --- |
| `A` | 框架、协议和通用错误 | `A0xxx` |
| `B` | Ello 自身的会话、运行和工具业务错误 | `B2xxx` |
| `C` | 模型 Provider、远端 Environment、存储服务等外部系统错误 | `C1xxx`、`C2xxx`、`C3xxx` |

错误码一旦进入协议契约，不因枚举排序、文案修改或代码重构而重新编号；废弃编号不立即复用。同一错误语义只能有一个错误码，同一错误码不能对应多个语义。

## 协议使用

Ello 的错误对象使用字符串 `code`，不使用数字 JSON-RPC 错误码承载业务语义：

```json
{
  "code": "C1003",
  "message": "Model provider rate limited",
  "data": {"request_id": "...", "retryable": false}
}
```

Client 只根据 `code` 和结构化 `data` 判断分支，不根据 `message` 文本判断。`message` 是可读文案，可以调整或国际化。

请求在 run 接受前失败时，错误码放在 JSON-RPC error 对象中；run 接受后，错误码放在 `run.ended` 记录的 `error_code` 中（`status = "failed"`，经 `session.event` 的 `record` 事件到达，见[协议 v1](../protocol/README.md#错误映射)）。两条路径使用同一套错误码，不重复定义协议层和运行层编号。

## 当前编号

### 通用错误：`A0xxx`

| 错误码 | 枚举名 | 含义 |
| --- | --- | --- |
| `A0001` | `SYSTEM_ERROR` | 未知内部错误或未满足系统不变量 |
| `A0002` | `PARAM_ERROR` | 参数校验失败 |
| `A0003` | `MISSING_PARAMETER` | 缺少必要参数 |
| `A0004` | `INVALID_PARAMETER` | 参数格式或取值错误 |
| `A0005` | `UNAUTHORIZED` | 未认证 |
| `A0006` | `FORBIDDEN` | 无权限 |
| `A0007` | `NOT_FOUND` | 通用资源不存在 |
| `A0008` | `TOKEN_EXPIRED` | Token 已过期 |
| `A0009` | `TOKEN_INVALID` | Token 无效 |
| `A0010` | `PROTOCOL_UNSUPPORTED` | 握手的协议版本不受支持；data 带 Server 的协议版本与 Server 版本（[协议 v1](../protocol/README.md#握手)） |
| `A0011` | `METHOD_NOT_FOUND` | JSON-RPC 方法不存在（[协议 v1](../protocol/README.md#错误映射)） |

配置错误和协议参数错误使用 `A0002`、`A0003` 或 `A0004`，不再另建 `CONFIG_ERROR`、`PROTOCOL_ERROR` 这类重复码。模型引用无法解析、角色未配置或档案凭据缺失由 `ModelConfigError` 表示，使用 `A0004`。用户输入的格式错误（不支持的内容类型、图片格式或超过体积上限、空序列）由 `InvalidInputError` 表示，同样使用 `A0004`；输入格式合法但当前模型不接受图片是运行领域的能力错误，使用 `B2010`。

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
| `B2009` | `SESSION_LOCKED` | 会话已被另一个写入者（exec 或 daemon）占用 |
| `B2010` | `IMAGE_INPUT_UNSUPPORTED` | 输入含图片，而当前模型档案声明不接受图片（`image_input = false`）；在运行开始或入队前拒绝 |
| `B2011` | `SERVER_DRAINING` | Server 正在 drain 或已停止，不接受新的会话、运行或手动压缩（[Engine](engine.md#停止与-drain)） |
| `B2012` | `SERVER_BUSY` | 有活动运行，停止请求未指定 drain 或 force；data 列出活动会话（[daemon](daemon.md#对协议与传输层的需求)） |
| `B2013` | `REQUEST_NOT_PENDING` | 待应答请求不存在或已被解决（已回答、已随运行取消、会话未打开）；`RequestNotPendingError`，随 [request_user_input](../tools/request_user_input.md#错误) 实现（[协议 v1](../protocol/README.md#sessionrespond)） |
| `B2101` | `TOOL_EXECUTION_FAILED` | 工具业务执行失败，作为 `ToolReturnPart` 返回 |
| `B2102` | `TOOL_TIMEOUT` | 工具执行超时，作为 `ToolReturnPart` 返回 |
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

回答与问题不对齐（`request_user_input` 的回答校验）不另建业务码，使用 `A0004`：它是请求参数的取值错误，Client 的处理（显示文案、保持面板）与其他 `A0004` 相同。

`B2xxx` 是 Ello 运行领域号段；新增领域先分配子号段，再增加具体编号。工具业务错误的模型可见结果仍由 Pydantic AI `ToolReturnPart` 承载，错误码是其中的结构化业务信息，不创建平行 Tool result DTO。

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

错误码集中定义在 `ello_server/errors/` 的 `ErrorCode`（`StrEnum`，`@unique` 防止重复）；默认文案属于对应异常类的 `default_message`，不与编号绑定。异常携带结构化错误码，不由业务代码手工拼接协议响应；Transport 和 Agent 边界统一转换。

本机 profile 的日志不建立统一脱敏层。Loguru 是本机诊断日志，默认由当前用户查看；日志可以保留排障所需的原始错误上下文。错误响应仍不得返回 Python traceback 或未控制的第三方异常对象。
