# Agent 执行循环与并发调度

> **Agent 速查卡**
> - **源码入口**：`python/packages/ello-agent/src/ello_agent/api/agent.py`、`loop/react.py`、`loop/state.py`、`events.py`、`queue/service.py`、`tools/scheduler.py`、`models/base.py`
> - **核心职责**：驱动单 Agent 的 ReAct 闭环（输入交付 → 上下文构建与压缩 → OpenAI Responses API 流式请求 → 工具并发/串行调度 → 事件流与结果落盘）。
> - **不可违反的边界**：同一 `Agent` 实例同一时刻只允许一个活动运行或手动压缩（并发调用抛 `RunBusyError`）；每次模型请求均以 `store=False` 无状态发出；无论工具成功、失败还是被取消，历史中绝不允许留下未配对的工具调用。
> - **相关文档**：[会话存储、上下文与记忆](./session-context-and-memory.md) · [执行环境、Skills 与模型重试](./runtime-and-extensions.md) · [15 个内置工具参考](./builtin-tools.md) · [错误码总表](../operations/config-errors-and-observability.md#23-ello_agent-内核五位错误码总表全部-38-个-errorcode)
> - **验证命令**：`cd python && uv run pytest tests/unit/agent/test_react.py tests/unit/agent/test_context_queue.py tests/unit/agent/test_tools.py -q`

---

## 1. 架构总览与装配边界

`Agent` 是 `ello-agent` 内核的对外执行入口，由 `AgentSpec`（角色规格）、`AgentRuntime`（进程级共享依赖）与 `AgentConfig`（会话级依赖）三层装配而成，**不读取任何全局状态**。

| 装配层 | 核心类型 | 生命周期 | 持有内容 |
| :--- | :--- | :--- | :--- |
| 角色规格 | `AgentSpec` / `AgentDefinition` | 静态配置 | `prompt`、`model`、`tools`、`max_turns`、`max_runtime`、`allowed_skills`、`model_settings`、`fast` |
| 进程运行时 | `AgentRuntime` | 进程级共享 | `model_resolver`、`client_pool`（`ModelClientPool`）、`task_registry`（`TaskRegistry`）、`tools`、`event_sinks`、`defaults`（`AgentDefaults`）、`retry`、`compaction`、`library`、`web_search`、`tool_gate`、`secret_resolver` |
| 会话装配 | `AgentConfig` | 单会话独占 | `environment`、`log`（`MessageLog`）、`history`、`checkpoint`、`pruned_before`、`sources`、`sinks`、`model_settings`、`agent_id`、`session_id` |

`Agent.stream()` 与 `Agent.run()` 共用同一条执行路径：`run()` 只是调用 `final_result(self.stream(...))` 消费完整事件流并返回 `AgentResult`（或在 `RunFailed` / `RunCancelled` 时抛出对应的 `ElloError`）。

---

## 2. 单轮 ReAct 执行与工具并发调度

单次运行由 `Agent._drive()` 启动，内部通过 `ReActLoop._turns()` 按轮次推进：

1. **首轮输入交付**：若传入 `user_input` 则追加为 `user` 消息；随后调用 `SteerQueue.drain_all()` 一次性交付队列中所有积压项（含 `steer`、`follow_up`、`task_completion`）。
2. **后续轮次插话交付**：从第 2 轮起，每轮请求模型前调用 `SteerQueue.drain_steer()`，只交付 `steer` 与后台任务完成通知 `task_completion`；`follow_up` 留待本次运行结束后作为下一次运行的首批。
3. **前置瘦身**：调用 `ContextManager.compactor.maybe_compact(state)`，超阈值时先尝试请求级工具输出裁剪，仍超限时自动摘要压缩。
4. **流式模型请求**：调用 `ReActLoop._request_model()`，通过 `ResolvedModel.stream()` 向 OpenAI Responses API 发出无状态请求；若上游返回上下文溢出（`ContextOverflowError`），自动执行一次被动压缩（`reactive`）后重发。
5. **工具调度与收口**：若模型返回工具调用，交由 `ToolScheduler.run()` 分批执行，执行完毕（含异常/取消）后统一将配对 `tool` 消息追加进历史并调用 `context.sync()` 落盘。
6. **结束判定**：当模型不再发起工具调用且 `queue.has_steer()` 为 `False` 时，本轮响应文本即为 `AgentResult.output`；若耗尽 `max_turns` 则抛 `RunLimitError`。

```mermaid
sequenceDiagram
    autonumber
    participant Caller as "调用方 / Session"
    participant Agent as "Agent & ReActLoop"
    participant Queue as "SteerQueue"
    participant Ctx as "ContextManager"
    participant Model as "Responses API (ModelClientPool)"
    participant Sched as "ToolScheduler"
    participant Gate as "ToolGate (可选审批)"

    Caller->>Agent: "stream(user_input)"
    Agent->>Agent: "检查 _exclusive_operation 与 max_runtime"
    Agent-->>Caller: "RunStarted"
    Agent->>Queue: "首轮 drain_all() / 后续轮 drain_steer()"
    Queue-->>Agent: "QueueItem 列表 -> 追加 user 消息"
    Agent->>Ctx: "compactor.maybe_compact() & build()"
    Ctx-->>Agent: "组装系统指令 + 历史视图"
    Agent->>Model: "responses.create(store=False, stream=True)"
    loop 流式增量
        Model-->>Agent: "OutputTextDelta / ReasoningDelta"
        Agent-->>Caller: "ModelStream(kind=text|reasoning)"
    end
    Model-->>Agent: "ResponseCompletedEvent(output, usage)"
    Agent->>Ctx: "追加 assistant 响应项"
    Agent-->>Caller: "ModelCompleted"

    alt 模型返回工具调用
        Agent->>Sched: "run(ToolRound(calls))"
        loop 按批次划分: 相邻只读并发 / 写操作串行
            Sched-->>Caller: "ToolCalled(call, display)"
            opt 配置了 runtime.tool_gate
                Sched->>Gate: "await gate(normalized_call, ctx)"
                Gate-->>Sched: "None(放行) 或 拦截/拒绝的 tool Message"
            end
            alt 只读且并发安全 (parallel=True)
                Sched->>Sched: "asyncio.TaskGroup 并发执行"
            else 写操作或非并发安全
                Sched->>Sched: "单条串行执行 / 提交后台 TaskRegistry"
            end
            Sched-->>Caller: "ToolFinished(result, summary)"
        end
        Agent->>Ctx: "追加全部配对 tool 消息 + sync() 落盘"
        Note over Agent,Queue: "进入下一轮，自动拾取期间写入的 steer 插话"
    else 无工具调用且队列无 steer
        Agent->>Ctx: "finally: context.sync()"
        Agent-->>Caller: "RunCompleted(AgentResult)"
    end
```

---

## 3. OpenAI Responses API 与共享连接池

`ello-agent` 直接对接 OpenAI Responses API（`ello_agent/models/base.py`），不经过任何第三方多模型封装层：

- **无状态请求**：每次调用 `ResolvedModel.stream()` 均传入 `store=False`，独立携带 `instructions`（合并全部 `system` 消息）、`input`（经 `project(messages)` 投影的完整历史视图）与 `tools`（JSON Schema 函数声明）。
- **推理与优先层参数**：当 `reasoning_effort` 非空时写入 `reasoning={"effort": effort}`；只要 `effort != "none"`，自动附带 `include=["reasoning.encrypted_content"]` 以保留加密推理链；`fast=True` 且未显式指定 `service_tier` 时默认设为 `"priority"`。
- **共享连接池 `ModelClientPool`**：进程级复用单个 `httpx.AsyncClient`（`trust_env=False, follow_redirects=False`），并按 `(base_url, api_key)` 缓存最多 32 个 `_ProfileClient`（LRU 淘汰，`max_retries=0`，重试完全交由内核 `RetryPolicy` 控制）。运行时结束时由 `AgentRuntime.aclose()` 幂等释放。
- **强类型流事件解析**：`parse_stream_event()` 基于 Pydantic `Discriminator` 将原始事件规范为 `ResponseInProgressEvent`、`OutputTextDeltaEvent`、`ReasoningDeltaEvent`、`ResponseCompletedEvent`、`ResponseIncompleteEvent`、`ResponseFailedEvent` 或 `OtherStreamEvent`。其中 `ResponseIncompleteEvent` 仅在 `reason == "max_output_tokens"` 时接受输出，其余原因均视为 `IncompleteResponseError` 触发重试。

---

## 4. `SteerQueue` 实时插话与幂等交付

`SteerQueue`（`ello_agent/queue/service.py`）负责在运行期间安全接收外部输入与后台任务完成通知：

| 队列类型（`QueueKind`） | 写入入口 | 交付边界 | `withdraw()` 是否撤回 |
| :--- | :--- | :--- | :--- |
| `steer` | `Agent.steer()` | 下一次模型请求前（当前阻塞工具会先完成） | 是 |
| `task_completion` | `ToolScheduler._task_finished()` | 同 `steer`，在下一次模型请求前交付 | 否（系统通知保留） |
| `follow_up` | `Agent.follow_up()` | 当前运行结束后，作为下一次运行的首批 | 是 |

关键不变量：
- **幂等去重**：传入相同 `idempotency_id` 且内容摘要（SHA-256）一致时直接返回原 `QueueReceipt`；若同一 `idempotency_id` 被用于不同内容或不同 `kind`，立即抛出 `ValueError` 拒绝覆盖。已接收记录采用有界 LRU（默认上限 `1024` 条，TTL `3600s`），撤回后的用户 `idempotency_id` 可再次使用。
- **关闭防泄漏**：`Agent.aclose()` 先调用 `queue.close()` 再取消该 Agent 拥有的全部后台任务，之后迟到的 `task_completion` 直接丢弃。

---

## 5. 工具批处理、`ToolGate` 与错误收口

`ToolScheduler`（`ello_agent/tools/scheduler.py`）是工具调用的唯一执行边界：

1. **分批策略（`_batches`）**：扫描单条 assistant 响应中的全部 `FunctionCallItem`，把连续满足 `tool.parallel == True`（即 `read_only=True`、`concurrent_safe=True`、`execution_mode="blocking"`）的调用合并为同一批次，用 `asyncio.TaskGroup` 并发执行；一旦遇到不满足条件的调用（写文件、改记忆、执行命令等），先结算前一批，再将该调用作为单元素批次串行执行。
2. **参数校验与重试计数**：未知工具或 Pydantic 参数校验失败不会中断运行，而是返回 `outcome="retry"` 的 `tool` 消息提示模型修正。`RunState.record_tool_round()` 按工具名统计连续 `retry` 次数，任一工具连续超过 `MAX_TOOL_RETRIES = 3` 次即抛出 `ToolRetryExhaustedError`（错误码 `B2103`）。
3. **`ToolGate` 审批回调**：若 `AgentRuntime.tool_gate` 已配置，调度器在参数校验通过后、真正执行前，将规范化后的调用字典与 `ToolContext` 传给 `await gate(normalized_call, ctx)`。返回 `None` 表示放行；返回 `Message` 则直接作为本次调用的 `tool` 结果（例如审批拒绝、权限拦截）。
4. **后台任务提交**：若 `await tool.start(args, ctx, task_id)` 返回了 `TaskExecutor`（如 `bash(run_in_background=True)`），调度器向 `TaskRegistry` 提交后台任务并立刻返回 `TaskAccepted(status="accepted", task_id=...)`；任务进入终态后由 `_task_finished` 将结果写入 `SteerQueue`。
5. **异常与取消兜底**：
   - `ToolError`（含 `ToolTimeoutError`）：转为 `outcome="failed"` 的 `tool` 消息交还模型，由模型决定下一步。
   - 未知异常：记录 `tool_round.fault = InternalError(exc)` 并先写入失败结果，待当前批次结束后向上抛出。
   - 取消或异常提前退出：`ReActLoop._run_tools()` 的 `finally` 块始终遍历 `tool_round.results()`，对尚未结算的调用补齐 `RunCancelledError` 的失败 `tool` 消息并落盘，彻底杜绝历史中出现悬空 `function_call`。

---

## 6. 事件流契约、取消与超时语义

一次运行通过 `RunState.emit()` 按严格递增的 `sequence`（从 1 起）同步分发给所有 `EventSink`（不得阻塞或抛异常）并写入 `stream()` 队列。

| 类别 | 事件类型 | 语义与关键字段 |
| :--- | :--- | :--- |
| 生命周期 | `RunStarted` | 运行启动，必然是首条事件 |
| 模型流 | `ModelStream` | 文本或推理增量：`kind`（`"text" \| "reasoning"`）、`text`、`item_index` |
| 模型流 | `ModelCompleted` | 单次可见模型请求的完整输出已写入历史 |
| 模型流 | `ModelRetrying` | 模型瞬时失败将重试：`attempt`、`delay`、`error`；消费者应丢弃本次已收到的流式增量 |
| 工具 | `ToolCalled` / `ToolFinished` | 工具开始与结束；附带 `ToolDisplay` 与一行 `summary` |
| 上下文 | `ContextPruned` | 请求级裁剪水位前移：`tokens_before`、`tokens_after`、`pruned` |
| 上下文 | `CompactionStarted` / `ContextCompacted` / `CompactionFailed` | 压缩开始、完成与失败；携带 `trigger`（`"auto" \| "reactive" \| "manual"`） |
| 终态（三选一） | `RunCompleted` / `RunFailed` / `RunCancelled` | 必然是最后一条事件；失败与取消携带 `aborted_usage`（流式中断前上游已报告的用量） |

取消与超时行为：
- **主动取消**：调用 `Agent.cancel()` 或提前关闭 `stream()` 异步迭代器都会取消后台 `_drive` 任务，未完成工具补齐取消结果，历史经 `context.sync()` 落盘，最后产出 `RunCancelled`。
- **运行超时**：`Agent._drive()` 使用 `asyncio.timeout(self._max_runtime)` 包裹整个运行（`UNLIMITED = -1` 表示不限时）；超时后包装为 `RunTimeoutError`（错误码 `B2004`）并通过 `RunFailed` 收口。
- **手动压缩互斥**：`Agent.compact(instructions)` 同样占用 `_exclusive_operation`，期间 `busy` 为 `True`，事件只发往会话级 `EventSink`（`run_id` 为空）。

### 最小 `stream()` 消费示例

```python
from ello_agent.events import (
    ModelRetrying,
    ModelStream,
    RunCancelled,
    RunCompleted,
    RunFailed,
    ToolCalled,
    ToolFinished,
)

buffer: list[str] = []
async for event in agent.stream("总结这个仓库的架构"):
    match event:
        case ModelStream(kind="text", text=delta):
            buffer.append(delta)
        case ModelRetrying():
            buffer.clear()  # 重试前丢弃本次半截流式增量
        case ToolCalled(display=disp):
            print(f"[tool] {disp.title}: {disp.summary}")
        case ToolFinished(summary=summary):
            print(f"[done] {summary}")
        case RunCompleted(result=res):
            print(res.output)
        case RunFailed(error=err):
            print(f"failed [{err.code.value}]: {err.message}")
        case RunCancelled():
            print("cancelled")
```

全部 38 个 `ello_agent` 五位错误码（`A0xxx` / `B2xxx` / `C1xxx`）见 [配置、错误码与可观测性](../operations/config-errors-and-observability.md#23-ello_agent-内核五位错误码总表全部-38-个-errorcode)。
