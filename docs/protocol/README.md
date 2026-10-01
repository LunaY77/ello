# 协议设计

协议文档定义 Python Pydantic schema、JSON Schema 生成、JSON-RPC envelope、握手、通知、错误和跨语言 fixtures。错误对象的 `code` 使用五位字符串错误码，规则和编号见[错误码规范](../modules/error-codes.md)；不能使用数字 JSON-RPC 错误码替代业务错误码。

当前协议源和生成约束见：

- [宏观架构的通信边界](../design/architecture.md)
- [工程基础的 codegen](../design/engineering.md)

## 第一阶段消息

协议模型位于 `server/src/ello_server/protocol/`，生成的 schema 位于 `api/schema/v1/`。带默认值的判别字段（`kind`、`type`）在 schema 中同样必填。

| 消息 | 字段 |
| --- | --- |
| `handshake` | `protocol_version`、`server_version`、`daemon_id`、`capabilities`、`ello_home` |
| `agent.run.start` | `run_id`、`agent_name` |
| `agent.event` | `run_id`、`sequence`、`event` |
| `agent.run.result` | `run_id`、`output`、`turns`、`usage`（`requests`、`tool_calls`、`input_tokens`、`output_tokens`） |
| `agent.run.error` | `run_id`、`code`、`message`；取消使用 `B2003` |

`agent.event.event` 按 `type` 判别：

- `model_stream`：`event` 为 Pydantic AI `ModelResponseStreamEvent` 的原生 JSON（文本、thinking、工具参数增量等）；
- `model_retrying`：`attempt`、`delay`、`code`、`message`；Client 应丢弃本次请求已展示的增量；
- `tool_called`：`part` 为 `ToolCallPart` 的原生 JSON；`display` 为通用展示 `{title, summary}`；
- `tool_finished`：`part` 为 `ToolReturnPart` 或 `RetryPromptPart` 的原生 JSON；`summary` 为成功结果的一行摘要，失败、参数重试或无法识别时为 null。`read` 读取图片时 `part.content` 是 `[str, BinaryContent]`，`BinaryContent.data` 为 base64；
- `context_pruned`：`tokens_before`、`tokens_after`、`pruned`（[请求级工具输出裁剪](../modules/context-pruning.md#事件)）。

用户输入在 Agent 与 Session 层是 Pydantic AI 的 `str | Sequence[UserContent]`（[Agent 架构 §5.4](../design/agent.md#54-用户输入与图片)）；协议侧的输入 part 由协议 v1 定义并映射到这个类型。

协议 v1 的会话通知 payload 是 [Engine](../modules/engine.md#session-领域事件) 的 `SessionEvent`，订阅响应是 `SessionSnapshot`，直接使用这些 Pydantic 模型，不另定义 DTO；上表的 `agent.*` 消息由它们替换。

## 工具渲染

`ToolReturnPart.metadata` 是工具的类型化输出（文本输出的工具为 null）；后台工具被接受时固定为 `{status: "accepted", task_id}`；失败结果的 `content` 固定为 `{code, message}`，metadata 为 null。

内置工具的参数与输出 schema 生成到 `api/schema/v1/tools.schema.json`，`@ello/protocol` 导出 `BuiltinTools` 类型，按工具名索引 `input`（`ToolCallPart.args`）与 `output`（`ToolReturnPart.metadata`）。Client 只在工具名是内置工具、且 input/output 通过校验时做富渲染；其余情况（未知工具、校验失败、`outcome = "failed"`、`retry-prompt`）一律用 `display`、`summary` 和状态做通用渲染，永不报错。

Agent 运行事件到传输对象的映射由 `protocol.run_message()` 完成；Client 不维护第二套 Agent 消息语义。TUI 如何按工具名渲染见 [TUI §5](../modules/tui.md#5-工具卡片与-diff)；回放的历史需要提供与实时事件相同的 `display`、`summary`。

Code Mode（[Code Mode](../modules/code-mode.md)）：`tool_called`、`tool_finished` 带 `parent`，嵌套调用为父调用 `run_code` 的 `tool_call_id`，顶层调用为 null；`run_code` 的 input 为 `RunCodeArgs`、output 为 `RunCodeOutput`，同样生成进 `tools.schema.json`，嵌套调用的配对 part 在 output 的 `calls` 中。运行被取消时 `run_code` 的失败结果是 `{code, message}` 规则的唯一例外：metadata 为 `{calls: [...]}`（已派发的嵌套调用），不是 null。回放 `run_code` 时为每个嵌套调用提供与实时事件相同的 `display`、`summary`。

`schedule` 工具不在 `BUILTIN_TOOLS` 中，但它的参数与输出类型同样生成进 `tools.schema.json`。生成只需要工具类，不需要实例，App 因此可以按工具名渲染任务卡片。

## 模块方法

各模块的方法、通知和错误码在模块文档中定义，payload 直接使用模块的 Pydantic 模型：

- `schedule.list`、`schedule.create`、`schedule.update`、`schedule.delete`，通知 `schedule.changed`、`schedule.deleted`、`schedule.fired`：见[定时任务](../modules/schedule.md#协议方法与通知)。
- `memory.list`、`memory.read`、`memory.write`、`memory.delete`、`memory.dream`、`memory.dreams`、`memory.restore`，通知 `memory.changed`、`memory.dream_finished`；`server.info` 增加 `memory: bool`：见 [Memory](../modules/memory.md#72-协议需求)。
