# Agent 架构

本文定义纯 Python 内核 `ello_agent` 的核心设计：公共接口、模型层、ReAct Loop、上下文管理、类型化工具与调度、`SteerQueue`、`TaskRegistry`，以及内核与外壳编排（委派、权限闸、定时器）的边界。

## 1. 设计目标

- **单会话单 Agent 的纯粹本体**：通过 `create_agent` 提供稳定的创建入口，一个 `Agent` 实例承载独立的上下文、工具集、输入队列与运行事件流，既供常驻外壳驱动，也可供 SDK 嵌入或评测直接调用。
- **直接的 ReAct Loop**：模型请求 → 解析工具调用 → 执行工具 → 回写上下文 → 继续请求，不为尚未存在的其他范式建立多余策略抽象。
- **无状态 Responses 协议与明确扩展点**：模型层直接对接官方 `openai` SDK 的无状态 Responses API（`store=False`）；Context（`MessageSource`）、Tool（`Tool[Args, Output]` 与 `ToolGate`）、Queue（`SteerQueue`）与 Environment 均为一等扩展点。
- **内核不耦合宿主关注点**：多 Agent 委派、权限审批、定时触发、渠道投递、配置读取与 Tracing 全部由外壳通过端口或旁路事件接入，不进入内核循环。

## 2. 分层总览

```text
┌────────────────────────────────────────────────────────────────────┐
│ 常驻外壳层（ello）                                                  │
│ Worker / Delegate / Approvals(ToolGate) / Timers / Channels / API  │
└──────────────────────────────────┬─────────────────────────────────┘
                                   │ SessionDeps / AgentRuntime / ToolGate
┌──────────────────────────────────▼─────────────────────────────────┐
│ Agent 内核层（ello_agent）                                          │
│ Session -> create_agent -> Agent                                   │
│   ├─ ReActLoop（轮次循环、被动压缩、重试、配对落盘）                │
│   ├─ ContextManager（append-only 历史、MessageSource、裁剪、压缩）  │
│   ├─ ToolRegistry + ToolScheduler（校验、规范化入闸、并发/串行调度）│
│   ├─ SteerQueue（steer / follow_up / task_completion 交付）        │
│   ├─ ResolvedModel（官方 openai SDK 无状态 Responses 流）           │
│   ├─ TaskRegistry（进程内共享的后台工具任务运行时）                 │
│   └─ AgentEvent（按 sequence 递增的运行事件流）                     │
└──────────────────────────────────┬─────────────────────────────────┘
                                   │ Environment / SessionStore / UserLibrary
┌──────────────────────────────────▼─────────────────────────────────┐
│ 外部端口实现（LocalEnvironment / JsonlSessionStore / DirectoryLibrary）│
└────────────────────────────────────────────────────────────────────┘
```

## 3. Agent 本体公共接口

### 3.1 创建入口

对外唯一创建入口为 `create_agent`（及便捷文件入口 `create_agent.from_file`）：

```text
create_agent(
    definition, runtime, *,
    environment=None, log=None, history=(), checkpoint=None,
    pruned_before=0, sources=(), sinks=(), model_settings=None,
    agent_id=None, session_id=None,
) -> Agent

create_agent.from_file(path, runtime, **session) -> Agent
```

`runtime` 是进程级共享依赖；其余关键字参数属于单个会话，由 [Session](../modules/session.md) 创建或恢复时注入：

| 参数 | 含义 | 主要调用方 |
| --- | --- | --- |
| `environment` | 执行环境端口 | `Session`（经 `EnvironmentFactory`）、测试 |
| `log` | `MessageLog` 端口 | `Session`（`SessionWriter`） |
| `history`、`checkpoint` | 恢复出的消息历史与最新 compaction checkpoint | `Session.resume` |
| `pruned_before: int` | 恢复出的[请求级工具输出裁剪](../modules/context-pruning.md)水位，缺省 `0` | `Session.resume` |
| `sources: Sequence[MessageSource]` | 会话级上下文来源，排在内置 source 之后 | `Session`（装配根的 `SourceFactory`，如 Skill 目录、记忆索引） |
| `sinks: Sequence[EventSink]` | 本 Agent 的事件 sink（同步按序调用，含手动压缩事件） | `Session`（`SessionObserver`，外壳转发给 Tracing 等） |
| `model_settings` | 会话级 Responses 生成参数覆盖（值为 `None` 表示删除该键） | `Session` |
| `agent_id: str \| None` | Agent 稳定标识，缺省随机生成；后台任务归属键 | `Session`（与会话 ID 对齐） |
| `session_id: str \| None` | 所属会话 ID，写入 `ToolContext.session_id` | `Session`（供外壳注入工具定位会话） |

全部会话级参数省略时，Agent 仅保留内存历史、无执行环境。`ello_agent` 顶层公共导出包括：`Agent`、`AgentResult`、`create_agent`、`final_result`、`AgentRuntime`、`EventSink`、`TaskRegistry`、`AgentDefaults`、`AgentDefinition`、`load_agent_definition`、`UserLibrary`、`DirectoryLibrary`、`Checkpoint`、`CompactionPolicy`、`CompactionTrigger`、`MessageLog`、`MessageSource`、`ContextBuildRequest`、`Contribution`、`Instructions`、`Message`、`QueueReceipt`、`UsageTotals`、`git_root`、`Tool`、`AnyTool`、`ToolContext`、`ToolDisplay`、`AgentEvent`、`UserInput`、`new_session_id`；`ello_agent.events` 与 `ello_agent.tools` 同为公开模块。

### 3.2 声明式 Agent 定义

`AgentDefinition` 是不可变的 Pydantic 模型（`frozen=True, extra="forbid"`），由 Markdown + YAML frontmatter经 `load_agent_definition(path)` 解析（正文即 `prompt`，frontmatter 中禁止再写 `prompt`）：

| 字段 | 类型与默认值 | 说明 |
| --- | --- | --- |
| `name` | `str`（必填） | Agent 标识名 |
| `harness` | `"native" \| "claude-code"`，默认 `"native"` | 运行所用的 Harness 类型 |
| `boundary` | `"workspace" \| "full"`，默认 `"workspace"` | 执行边界模式 |
| `grants` | `tuple[str, ...]`，默认 `()` | `workspace` 模式下额外授权的读写路径 |
| `delegable` | `bool`，默认 `True` | 是否允许被门面 Agent 委派 |
| `description` | `str`，默认 `""` | Agent 职责说明（供委派选择与控制台展示） |
| `prompt` | `str`，默认 `""` | Markdown 正文系统提示词 |
| `model` | `str \| None`，默认 `None` | 角色（`primary` / `auxiliary`）或模型名；`None` 由 `AgentDefaults` 补全 |
| `model_settings` | `dict[str, Any] \| None`，默认 `None` | 定义级生成参数覆盖（如 `reasoning_effort`） |
| `tools` | `tuple[str, ...] \| None`，默认 `None` | 工具白名单；`None` 由 `AgentDefaults` 补全 |
| `max_turns` | `int`，默认 `-1` | 单次运行最大模型请求轮数，`-1` 不限 |
| `max_runtime` | `float`，默认 `-1` | 单次运行最大秒数，`-1` 不限 |

在外壳中，`ello.agents.AgentCatalog` 启动时加载内置定义（`ello.md`、`coder.md`、`claude-coder.md`）与 `$ELLO_HOME/agents/*.md`，用户同名文件整份覆盖内置定义，不支持文件间继承。

### 3.3 AgentRuntime

`AgentRuntime` 封装进程级共享依赖，创建 Agent 时显式注入：

```text
model_resolver   # ModelResolver（或支持每次运行刷新快照的 RunModelResolver）
task_registry    # 进程内共享的 TaskRegistry
tools            # 除内置工具外可供选择的外壳工具（如 delegate、timer、send_message）
event_sinks      # 进程级 EventSink 列表
defaults         # AgentDefaults（缺省 model="primary", tools=()）
retry            # RetryPolicy
compaction       # CompactionPolicy（compaction 与工具输出裁剪参数）
library          # UserLibrary（用户级指令、skill、记忆与定义目录；None 时仅项目级）
tool_gate        # 可选 ToolGate（工具调用校验并规范化后的拦截钩子）
```

`UserLibrary` 本机实现为 `DirectoryLibrary(root)`，读取 `<root>/AGENTS.md`、`ELLO.md`、`skills/`、`agents/`、`memory/`。项目级同类数据随执行目录变化，经 `Environment` 读取。

### 3.4 调用与会话控制接口

全部运行接口均为异步方法，`run` 直接消费 `stream` 并由 `final_result` 提取终态，不维护第二套执行路径：

```text
agent.stream(user_input: UserInput | None, *, run_id=None) -> AsyncIterator[AgentEvent]
agent.run(user_input: UserInput | None, *, run_id=None)    -> AgentResult
agent.validate_input(user_input: UserInput) -> None
agent.steer(content: UserInput, idempotency_id=None) -> QueueReceipt
agent.follow_up(content: UserInput, idempotency_id=None) -> QueueReceipt
agent.queue_state() -> QueueSnapshot
agent.wait_input() -> None
agent.withdraw_inputs() -> tuple[QueueItem, ...]
agent.append(message: Message) -> None
agent.update(resolved: ResolvedModel, model_settings=None) -> None
agent.select_model(ref: str, settings=None) -> None
agent.compact(instructions=None) -> ContextCompacted
agent.cancel() -> None
agent.aclose() -> None
agent.context_tokens() -> int
agent.context_window -> int | None
agent.busy -> bool
```

- 同一时刻只允许一个活动运行或手动压缩，否则抛出 `RunBusyError`（`B2002`）。
- `update()` 在运行中调用时暂存到 `_pending_model`，待本次运行或压缩结束后生效，保证单次运行内主请求、工具往返、图片投影与压缩使用一致的模型快照。
- 使用 `RunModelResolver` 时，每次运行或手动压缩开始时先异步调用 `for_run(ref)` 拉取最新模型快照。

## 4. 模型层（无状态 Responses API）

模型层集中在 `ello_agent/models/`，是内核中唯一导入 `openai` SDK 的位置。

### 4.1 官方 `openai` SDK 与无状态请求

默认流入口 `responses()` 使用 `openai.AsyncOpenAI` 的轻量子类 `_ProfileClient`：

- 关闭 SDK 自身重试（`max_retries=0`），所有重试由内核统一经 `RetryPolicy` 控制；
- HTTP 客户端采用 `DefaultAsyncHttpxClient(trust_env=False, follow_redirects=False)`，隔离宿主环境变量与重定向；
- 无 `api_key` 时显式移除 `Authorization` 请求头，支持无需鉴权的本地网关；
- 每次调用 `client.responses.create(**params, input=project(messages), store=False, stream=True)`，**始终设置 `store=False`**，不依赖任何服务端会话状态，跨运行与跨模型切换时历史完全自包含。

### 4.2 `ResolvedModel`、`ModelResolver` 与 `RunModelResolver`

- `ResolvedModel` 持有请求参数 `params`、`context_window`、`image_input`、流式调用函数 `completion`（默认为 `responses`，离线测试注入 `ScriptedCompletion`）与可选支持的推理档位集合 `efforts`。
- `ResolvedModel.with_params(*overrides)` 按序叠加定义级与会话级覆盖，仅放行生成参数白名单（`reasoning_effort`、`temperature`、`max_output_tokens`、`top_p`），拒绝在覆盖中篡改端点或凭据；若模型声明了 `efforts` 且请求档位不在支持范围内，则省略 `reasoning_effort` 并记告警日志。
- `ResolvedModel.stream(messages, tools)` 构造当次请求：将 `role == "system"` 的文本以空行拼接为 `instructions`；配置了 `reasoning_effort` 时写入 `reasoning={"effort": effort}`；只要 `effort != "none"` 就携带 `include=["reasoning.encrypted_content"]`，确保加密推理状态可随响应返回；工具定义按 Responses 函数格式传入 `tools`。
- `ModelResolver`（同步 `resolve(ref)`）与 `RunModelResolver`（异步 `for_run(ref)`）：
  - `CatalogResolver`：面向 `[models] source = "config"`，在静态命名档案与 `primary`/`auxiliary` 角色映射内解析并缓存结果；
  - `FileResolver`（外壳实现）：面向 `[models] source = "file"`，实现 `RunModelResolver`，每次运行开始时在工作线程读取 `$ELLO_HOME/models.json` 快照，支持外部工具（如 `magpie`）热切模型；
  - `StaticResolver`：固定返回单个 `ResolvedModel`，供 SDK 嵌入和离线测试使用。

### 4.3 无状态请求投影 `project()`

上游 Responses item 直接保存在 `Message.item` 中，发送下一次请求前经 `ello_agent.messages.project(messages)` 投影为 `input` 列表：

- 跳过 `role == "system"` 消息（系统指令已走 `instructions`）；
- 对非推理项剥离服务端生成的 `id` 与 `status` 字段；
- 对 `type == "reasoning"` 项，**仅当同一 `response_id` 存在后继输出项（如 `message` 或 `function_call`）时保留**，且只保留 `type`、`id`、`summary`、`encrypted_content` 四个字段；丢弃没有后继输出的悬空推理项，避免上游拒收。

### 4.4 统一重试策略 `RetryPolicy`

`ello_agent/models/retry.py` 统一处理模型错误识别（`is_model_error`）、上下文超限检测（`is_context_overflow`）、可重试判定（`is_retryable`：408/409/429/5xx、网络传输错误、超时与无终态的 `IncompleteResponseError`）和对外错误映射（`classify_model_error`）：

- 按失败前是否已收到流式事件分别计数（`request_max_retries` 缺省 3、`stream_max_retries` 缺省 3）；
- 优先遵守上游 `retry-after-ms` / `retry-after` 响应头，超出 `max_delay_ms`（缺省 30,000 ms）时立即失败不无限挂起；否则采用带随机抖动的指数退避；
- 重试前发布 `ModelRetrying`，指示下游消费者丢弃本次请求已收到的流式增量。详见[模型请求重试](../modules/model-retry.md)。

## 5. ReAct Loop 与运行事件

### 5.1 循环执行流

```text
agent.stream(user_input, run_id)
  -> 若存在 RunModelResolver：for_run(ref) 刷新本次运行模型快照并校验输入
  -> 若 user_input 非 None：context.append(Message.user(...))
  -> 首次交付队列全部项（steer + follow_up + task_completion）
  -> while state.next_turn():
       1. 第 2 轮起交付新增的 steer 与 task_completion
       2. compactor.maybe_compact(state)（超阈值先裁剪旧工具输出，仍超阈值则生成摘要 checkpoint）
       3. _request_model(state)：
            - 流式调用 model.stream(context.build(), tools)
            - 遇 ContextOverflowError 时执行一次被动压缩（reactive）后重发
            - 瞬时错误按 RetryPolicy 退避重试并发布 ModelRetrying
       4. 将 response 全部 output_items 逐条 append 进历史，发布 ModelCompleted
       5. 若存在 function_call：
            - ToolScheduler.run(ToolRound, emit) 执行工具
            - finally 中将 ToolRound.results() 逐条 append 并 context.sync() 落盘
          否则若队列无待交付 steer：
            - 返回 AgentResult
  -> finally：context.sync() 保证记录落盘
```

- 取消统一通过取消独立的 producer task（`asyncio.Task.cancel()`）实现，`Agent.cancel()` 与提前关闭异步迭代器走同一路径，运行以 `RunCancelled` 结束。
- `max_runtime` 由外层 `asyncio.timeout` 约束，超时以 `RunTimeoutError`（`B2004`）结束；达到 `max_turns` 以 `RunLimitError` 结束。
- 流式中断且尚未写出完整响应时，若上游已上报部分用量，作为 `aborted_usage` 随 `RunFailed` / `RunCancelled` 返回，避免漏记 token 消耗。

### 5.2 运行事件清单

`ello_agent.events.AgentEvent` 是判别联合，每条事件均带 `run_id` 与运行内单调递增的 `sequence`：

| 事件 | 字段与语义 |
| --- | --- |
| `RunStarted` | 运行开始 |
| `ModelStream` | `kind: "text" \| "reasoning"`、`text: str`、`item_index: int`；回答正文或推理摘要的增量文本 |
| `ModelCompleted` | 本次可见模型请求的全部输出项已写入历史与记录 |
| `ModelRetrying` | `attempt`、`delay`、`error`；本次模型请求将重试，消费者须丢弃已收到的增量 |
| `ToolCalled` | `call: JsonObject`、`display: ToolDisplay`；单个工具调用开始执行 |
| `ToolFinished` | `result: Message`、`summary: str \| None`；工具调用已有结果（`success` / `failed` / `retry`） |
| `ContextPruned` | `tokens_before`、`tokens_after`、`pruned`；请求视图裁剪了较早的大工具结果 |
| `CompactionStarted` | `trigger: "auto" \| "reactive" \| "manual"`；开始压缩上下文 |
| `ContextCompacted` | `trigger`、`tokens_before`、`tokens_after`；压缩完成并写入新 checkpoint |
| `CompactionFailed` | `trigger`、`error`、`disabled`；压缩失败，`disabled=True` 表示停止后续自动压缩 |
| `RunCompleted` | `result: AgentResult(run_id, output, turns, usage: UsageTotals)`；运行成功终态 |
| `RunFailed` | `error: ElloError`、`aborted_usage: ResponseUsage \| None`；运行失败终态 |
| `RunCancelled` | `aborted_usage: ResponseUsage \| None`；运行取消终态 |

最后一个事件恒为 `RunCompleted`、`RunFailed` 或 `RunCancelled` 之一。

## 6. Context 管理与消息模型

### 6.1 `Message` 与 `ContextManager`

历史中的每条消息是 `ello_agent.messages.Message`：

- `item: JsonObject`：Responses 协议原生 item（`{"type": "message", ...}`、`{"type": "reasoning", ...}`、`{"type": "function_call", ...}`、`{"type": "function_call_output", ...}`）。
- `meta: ItemMeta`：会话侧元数据（`at`、`run_id`、`input_id`、`response_id`、`model`、`usage: ResponseUsage`、`outcome`、`metadata`），不发送给模型；同一响应产生多个 item 时，仅最后一项承载该次请求的 `usage`。

`ContextManager` 维护 append-only 历史，核心操作为 `append(message)`、`build()`、`checkpoint(cp)`、`prune(before)` 与 `sync()`：

- 追加消息时同步写入 `MessageLog`（若有）；历史不可就地修改或删除。
- `build()` 是纯派生视图：依次应用最新 `Checkpoint` 摘要（[Compaction](../modules/compaction.md)）、请求级工具输出裁剪水位 `pruned_before`（[请求级工具输出裁剪](../modules/context-pruning.md)）和不支持图片时的图片降级，不覆写原始历史。
- 压缩与裁剪均保证不破坏 `function_call` 与 `function_call_output` 的配对不变量。

### 6.2 `MessageSource` 与内置顺序

```python
type Contribution = str | Message

class MessageSource(Protocol):
    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]: ...
```

文本贡献按注册顺序合并为单条 `system` 消息（发送时变为 `instructions`），不进入对话历史；`Message` 贡献附于本次请求视图末尾。

`create_agent` 装配的 source 固定顺序为：

1. `SystemPromptSource`：定义正文提示词；
2. `ProjectInstructionsSource`（有 `Environment` 时）：先用户级 `UserLibrary.instructions()`，再从执行目录向上最近的 `.git` 根逐级向下至 `cwd`，同目录按 `AGENTS.md`、`ELLO.md` 顺序读取并去重空白与重复内容，按 `<project-instructions path="...">` 包裹，首次 `build()` 加载并缓存以保持 prompt cache 稳定；
3. `EnvironmentInfoSource`（有 `Environment` 时）：工作目录、平台（`uname -sr`）、UTC 日期、是否位于 git 仓库内，首次 `build()` 缓存；
4. 会话级 `sources`：由外壳 `SourceFactory` 注入，按需追加 `SkillCatalogSource`（选择了 `skill` 工具时）与 `MemoryIndexSource`（启用了记忆且选择了 `memory_read` 工具时）。

### 6.3 用户输入与图片校验

`UserInput = str | Sequence[ContentPart]`：纯文本字符串，或 Responses 内容块序列，只允许两种元素：

| 内容块 | 校验规则 |
| --- | --- |
| `{"type": "input_text", "text": str}` | 文本内容无额外限制 |
| `{"type": "input_image", "image_url": str}` | 必须为内联 base64 data URL，media type 为 `image/png`、`image/jpeg`、`image/gif`、`image/webp` 之一，解码后字节数不超过 `MAX_IMAGE_BYTES`（`3,932,160` 字节，即 3.75 MB） |

- 空序列、未知内容块类型、非 base64 data URL（含外部 `http(s)` URL）或超限图片均在改变任何状态前抛出 `InvalidInputError`（`A0004`）。
- 输入含图片但当前模型 `image_input = False` 时抛出 `ImageInputUnsupportedError`（`B2010`）。
- 历史中已有的图片（含 `read` 工具返回的图片）在切换至不支持图片的模型时不报错，由 `build()` 经 `omit_images()` 降级为文本占位 `[image omitted: the current model does not accept images]`，原始历史保持不变。

## 7. Tool、ToolGate 与 ToolScheduler

### 7.1 类型化工具 `Tool[ArgsT, OutputT]`

工具继承 `Tool[ArgsT, OutputT]`（`OutputT` 默认 `str`），通过 Pydantic 声明输入与输出类型：

- `definition()` 将 `args_type.model_json_schema()` 投影为 Responses 函数工具定义：`{"type": "function", "name": ..., "description": ..., "parameters": ...}`；
- `to_content(output)` 生成模型可见的工具输出（文本，或含 `input_image` 的内容块列表，如 `read`）；
- `metadata(output)` 将结构化输出序列化进 `Message.meta.metadata`（`str` 输出不写 metadata），供界面渲染与 `display()` / `result_summary()` 回放重算；
- `read_only`、`concurrent_safe`、`execution_mode`（`"blocking" | "background"`）、`timeout` 声明执行特性；`start(args, ctx, task_id)` 允许按单次调用动态决定阻塞执行或提交后台任务（例如 `bash` 的 `run_in_background`）。

`ToolContext` 为工具提供只读的运行上下文：`agent_id`、`task_registry`、`file_state`（`FileReadState`，读写一致性保护）、`environment`、`session_id`、`library`、`shells`（`BackgroundShells`）以及 `call_id`（`ToolScheduler` 为每个工具调用注入对应的 `call_id`，Agent 级默认上下文中为 `None`）。

内核内置 14 个工具（`BUILTIN_TOOLS`）：`read`、`write`、`edit`、`glob`、`grep`、`bash`、`bash_output`、`skill`、`memory_read`、`memory_write`、`memory_delete`、`task_status`、`task_wait`、`task_cancel`（详见[工具总览](../tools/README.md)）。

### 7.2 `ToolScheduler` 与 `ToolGate`

`ToolScheduler.run(tool_round, emit)` 是唯一的工具执行边界：

1. **分批调度**：相邻且同时满足 `read_only`、`concurrent_safe` 与 `execution_mode == "blocking"` 的调用编入同一批，经 `asyncio.TaskGroup` 并发执行；其余调用按原序串行执行。
2. **查找与参数校验**：未知工具名或 `args_type.model_validate_json(...)` 校验失败时，返回 `outcome="retry"` 的工具消息提示模型修正；同一工具连续无效调用超限时以 `ToolRetryExhaustedError`（`B2103`）结束运行。
3. **参数规范化与 `ToolGate` 拦截**：参数通过 Pydantic 校验后，若装配了 `tool_gate`，`ToolScheduler` 先以 `args.model_dump_json(exclude_unset=True, by_alias=True)` 生成规范化参数 JSON 替换原始 `arguments`，再调用 `await gate(normalized_call, ctx)`：
   - 返回 `None`：放行，继续执行 `start()` / `call()`；
   - 返回 `Message`：直接将该消息作为本次调用结果，不执行工具本体（外壳 `Approvals.gate` 据此实现 `deny` 拒绝和 `ask` 审批提交，确保审批记录和界面展示的参数与校验后实际执行的参数完全一致）。
4. **执行与收口**：
   - `start()` 返回 `TaskExecutor` 时提交至 `TaskRegistry`，立即返回 `TaskAccepted(status="accepted", task_id=...)`；任务完成后经 `SteerQueue.task_completion` 投递通知；
   - `call()` 受 `Tool.timeout` 约束，超时转 `ToolTimeoutError`（`B2102`）；业务 `ToolError` 转为 `outcome="failed"` 的工具消息交还模型；未预期异常记录日志、设置 `tool_round.fault = InternalError` 并返回安全失败消息，本轮结束后中止运行；
   - 无论成功、失败或取消，`ToolRound.results()` 均返回与所有调用一一配对的 `function_call_output` 消息。

## 8. SteerQueue 与 TaskRegistry

### 8.1 `SteerQueue`

`SteerQueue` 管理运行期间与空闲期间的异步输入交付，不直接修改上下文，仅由 `ReActLoop` 在轮次安全边界取出并追加：

- `steer`：当前轮次 blocking 工具全部完成后、下一次模型请求前交付；模型准备结束回复时若仍有待交付 `steer`，循环继续。
- `follow_up`：在当前运行结束后的下一轮运行首批交付。
- `task_completion`：后台任务完成通知，随 `steer` 边界交付。

每次交付的队列项各自生成一条 `Message.user(..., input_id=item.idempotency_id)`，落盘后供上层与启动恢复判断哪些外部事件已被模型消费。

### 8.2 `TaskRegistry`

`TaskRegistry` 是进程级共享的后台任务运行时（不持久化，随进程生命周期存在），提供 `submit`、`status`、`wait`、`cancel`、`cancel_owner` 等操作。内置工具 `task_status`、`task_wait`、`task_cancel` 仅可操作属于当前 `agent_id` 的任务；`Agent.aclose()` 关闭队列并取消归属该 Agent 的全部未结束任务。

## 9. 会话记录与多 Agent 编排边界

### 9.1 会话记录第 3 版

持久化由 `ello_agent.session` 负责，采用第 3 版追加式 JSONL 记录格式（`FORMAT_VERSION = 3`），包含 `session.created`、`item`、`run.started`、`run.ended`、`compaction`、`prune`、`session.updated` 七类记录；`Session.resume` 自动执行未结束运行与未配对工具调用的崩溃修补（不重放工具）。详见 [Session](../modules/session.md)。

### 9.2 内核与外壳编排的边界

- **多 Agent 委派属于外壳**：`ello_agent` 内核不维护多 Agent 拓扑或子 Agent 调度器。多 Agent 协作由外壳 `ello` 的 `Worker`、`Delegate` 与 `Harness` 层实现：门面 Agent `ello` 通过注入的 [`delegate`](../tools/delegate.md) 工具发起、续接或取消子任务；每个子任务拥有独立子会话，由原生 `NativeHarness`（复用同一 `ello_agent` 内核）或外部 `ClaudeCodeHarness` 驱动，完成后以 `delegation.done` 事件回执投递回父会话。详见[委派与 Harness](../modules/delegation.md)。
- **定时任务与主动发消息属于外壳**：[`timer`](../tools/timer.md) 与 [`send_message`](../tools/send_message.md) 均为外壳构造并注入门面 Agent 的工具；定时器到期以 `timer.due` 事件入箱触发目标会话，主动消息写入 `Outbox` 经渠道投递。详见[常驻外壳](../modules/shell.md)。
- **审批闸属于外壳**：原生工具权限规则由外壳 `Approvals.gate` 通过 `AgentRuntime.tool_gate` 注入，审批通过后的重执行由外壳在独立上下文中完成并以 `approval.answered` 事件回报会话。详见[权限与审批](../modules/permissions.md)。

## 10. 执行环境与观测支撑

- **Runtime Environment**：内核只依赖 `Environment` 端口（`cwd`、`files`、`commands`），默认实现 `LocalEnvironment` 支持通过 `roots` 限制工作区读写边界与按策略过滤环境变量，见 [Environment](../modules/environment.md)。
- **Tracing**：内核不依赖 OpenTelemetry；外壳 `ello.tracing` 通过 `SessionHook` / `SessionObserver` 订阅会话记录与 `AgentEvent` 生成 run / tool / compaction 等 span，支持导出到本地 `traces/` 或 Langfuse，见[可观测性](../modules/observability.md)。
- **评测与轨迹**：离线测试使用 `ello_agent.models.ScriptedCompletion` 搭配 `StaticResolver` 驱动完整 ReAct 闭环；真实模型回归测试与评测直接消费会话公共接口与第 3 版 JSONL 会话记录。
