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
- `tool_called`：`part` 为 `ToolCallPart` 的原生 JSON；
- `tool_finished`：`part` 为 `ToolReturnPart` 或 `RetryPromptPart` 的原生 JSON。

Agent 运行事件到传输对象的映射由 `protocol.run_message()` 完成；Client 不维护第二套 Agent 消息语义。
