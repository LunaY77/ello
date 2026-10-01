# 异常与错误处理

状态：共享错误边界、工具错误映射、取消语义、字符串错误码、Loguru 选型和日志与会话数据分离已确认。

## 目标

Ello 的异常设计需要同时满足三件事：保留根因、让 ReAct/Session 知道是否继续、让 Client 收到稳定且不泄露内部细节的错误。异常不能只靠字符串，也不能让每个工具和 provider 自己定义一套外部错误协议。

## 初步分类

| 类别 | 例子 | Agent 是否可继续 | 对外映射 |
| --- | --- | --- | --- |
| 配置错误 | 未知字段、模型引用不存在、工具定义冲突 | 不启动或拒绝当前请求 | 稳定 config error |
| 请求错误 | JSON-RPC 参数非法、未知方法、重复 request ID | 当前请求失败 | protocol error |
| 取消 | 用户 interrupt、Session stop、AgentRun cancel | 结束当前运行，不视为系统故障 | cancelled |
| 模型错误 | 429、5xx、网络断开、上下文超限、鉴权失败 | 由 ReActLoop 按 RetryPolicy 重试或终止 | model error |
| 工具错误 | schema 校验、handler 失败、工具超时 | 生成 ToolReturnPart，模型可决定继续 | tool result error |
| Environment 错误 | 文件不存在、进程退出、远端 sandbox 断开 | 通常生成工具错误；不可恢复时结束任务 | environment error |
| 任务错误 | 后台任务失败、取消、不确定 | 通过 task result 回传，不自动重放副作用 | task error |
| 持久化错误 | JSONL fsync 失败、SQLite 事务失败、日志损坏 | 运行进入明确失败/不确定状态 | storage error |
| 内部错误 | 未满足不变量、未知异常 | 结束当前运行并记录根因 | internal error |

`uncertain` 是运行或后台任务的状态，不是错误类别：当进程中断时，若副作用可能已经发生而完成结果无法确认，就进入该状态，恢复流程不得自动重放。超时也不等同于取消或 `uncertain`；超时由发生它的层分类，执行结果不确定时再由恢复逻辑设置 `uncertain`。

## 控制责任

- `ReActLoop._request_model()` 按 `RetryPolicy` 处理模型请求超时、瞬时网络错误和重试预算；预算耗尽后返回 `C1001`、`C1003` 或 `C1004`，鉴权错误返回 `C1002` 并立即终止。
- `ToolScheduler` 负责 blocking 工具的执行超时；工具超时返回带 `B2102` 的失败 `ToolReturnPart`，由模型决定是否继续。参数无效或未知工具返回 `RetryPromptPart`，同一工具连续超过 3 次后以 `B2103` 结束运行。后台任务超时记录任务失败，若副作用结果无法确认则由恢复流程设置 `B2203` 对应的 `uncertain` 状态。
- `Agent` 负责用户取消和 `max_runtime`：取消只通过取消运行所在的 producer task 实现，发布 `RunCancelled`，不转换为普通失败，不触发模型重试；`max_runtime` 到期发布 `B2004`。`TaskRegistry` 记录后台任务的取消请求和最终 `cancelled` 状态。
- 持久化恢复流程负责判断 daemon 中断后的副作用是否可确认；不能确认时设置 `uncertain`，禁止自动重放工具。

## 设计原则

- 内部异常保留 `cause` 和结构化上下文，跨层只在边界转换一次；
- Tool handler 的业务失败优先转换为 Pydantic AI `ToolReturnPart`，不直接打断整个 Agent；
- `RetryPolicy` 负责 provider 错误分类和重试决策，ReAct Loop 执行重试并决定运行是否继续；
- 用户取消不可被包装成普通失败，也不可触发模型重试；
- 对外 JSON-RPC 错误使用稳定的五位字符串 `code`、可读 `message`、可选 `data` 和 request/run/task 关联 ID；不返回 Python traceback 或未控制的第三方异常对象；
- 日志和 Trace 保留 `cause`、provider 状态、attempt 和关联 ID；本机 Loguru 日志不建立统一脱敏层；
- 未知异常不能静默转换成成功结果，也不能在多个层重复重试；
- 错误终态必须能映射到 Session/AgentRun/TaskRegistry 的状态，不从错误文本猜测状态。

对外呈现先按运行阶段区分：请求校验或 Agent 创建失败发生在 run 被接受之前，使用 JSON-RPC error；run 接受之后的模型或内部失败以 `run.ended(status="failed")` 记录结束运行（`error_code`、`error_message`，见[协议 v1](../protocol/README.md#错误映射)）；Tool/Environment 业务失败作为 `ToolReturnPart` 交给模型。两条路径使用同一套字符串错误码，具体 event/result 字段由协议文档维护。

## 异常定义和边界

异常类型位于 Server 顶层 `ello_server/errors/`，因为 Transport、Storage、Model、Environment 和 Agent 都需要共享错误分类，但具体领域错误仍由产生它的模块定义：

```text
errors/
├── base.py        # ElloError、cause、context 和关联 ID
├── categories.py  # ConfigError、ProtocolError、ModelError、ToolError 等
└── mapping.py     # AgentEvent、ToolReturnPart、TaskResult、JSON-RPC error 映射
```

跨边界只转换一次。Tool/Environment 业务失败转换为 Pydantic AI `ToolReturnPart`；`RetryPolicy` 负责 provider 错误分类，重试只在 ReActLoop 这一层发生；未知异常转换为 `InternalError`，保留原始 cause，不向 Client 返回 traceback。

错误码使用规则和当前编号见[错误码规范](error-codes.md)。`error.code` 使用五位字符串：`A` 表示通用错误，`B` 表示 Ello 业务错误，`C` 表示外部系统错误。错误码不因文案或实现重构而复用。

## 本地日志

Server 使用 Loguru 作为应用日志库，输出目标由部署 profile 决定（[装配根](assembly.md)）。本机 profile 的日志集中在：

```text
~/.ello/logs/ello.log
```

设置 `ELLO_HOME` 时日志根目录同步迁移。Loguru 使用 `enqueue=True` 和结构化 JSON 输出，单文件达到 20 MB 时轮转，历史日志保留 7 天并压缩。开发前台可同时输出 stderr；产品 daemon 的文件日志是本机排障事实，TUI 不直接写 Server 日志。

日志记录与会话 JSONL 分离：日志保存运行诊断，不作为会话事实或 Agent 消息历史。由于日志只供本机用户排障，不设置统一脱敏层；每条日志尽量携带 `request_id`、`run_id`、`session_id`、`task_id`、`trace_id`、模块、事件名、状态、耗时和错误摘要。

Loguru 只由 `observability/logging.py` 配置；业务模块从统一入口取得 logger，不在各模块重复添加 sink。第三方标准库 logging 通过统一桥接进入 Loguru，避免多套日志格式。

## 待确认

- 超时、取消和不确定状态在 ToolScheduler、TaskRegistry、Session 三层的责任边界；
- Client 如何展示可恢复错误。
