# Agent 架构

状态：第一段 Agent 本体已按本文落地。公共接口、ReAct Loop、ContextManager、MessageSource.contribute、ToolScheduler、统一 TaskRegistry、中心化 Multi-Agent、声明式 Agent 定义、支撑系统边界、模型请求重试原则和首轮实现顺序已确认；实现顺序可按实际依赖动态调整。

## 1. 设计目标

Agent 架构不是把一次模型调用封装成一个循环，而是定义一个可以被 Server、Benchmark、Multi-Agent 编排和未来训练数据管线共同使用的 Agent 本体。

核心目标：

- 通过 `create_agent` 提供稳定的 Agent 创建入口；
- 用统一的 Agent 对象承载流式调用、非流式调用、工具注册、上下文配置和运行事件；
- 当前直接使用 ReAct Loop；不为尚未需要的其他范式建立抽象层；
- Context、Tool Call 和消息队列是本体层的一等扩展点；
- Multi-Agent 编排复用 Agent 本体能力，不复制一套子 Agent 循环；
- Agent 对底层本地文件系统、远端 sandbox 和进程环境无感；
- Tracing、Benchmark 和训练数据记录从 Agent 事件中获取事实，但不把 Langfuse 或评测逻辑耦合进 Agent 核心。

## 2. 分层总览

```text
                    ┌─────────────────────────────────────┐
                    │ Multi-Agent 编排层                   │
                    │ Coordinator / AgentSpawner / Tasks  │
                    └───────────────┬─────────────────────┘
                                    │ AgentHandle + SteerQueue
┌───────────────────────────────────▼──────────────────────────────────┐
│ Agent 本体层                                                           │
│ create_agent -> Agent                                                  │
│   ├─ ReActLoop（Agent 本体的运行循环）                                 │
│   ├─ ContextManager（上下文来源、组装、预算、压缩）                    │
│   ├─ ToolRegistry + ToolScheduler（定义、注册、校验、执行）             │
│   ├─ SteerQueue（steer / follow-up / agent message）                   │
│   ├─ ModelAdapter（Pydantic AI Model 与 Provider adapters）            │
│   └─ AgentEventStream（运行事件、结果和错误）                          │
└───────────────────────────────┬───────────────────────────────────────┘
                                │ Environment port
┌───────────────────────────────▼───────────────────────────────────────┐
│ Runtime Environment                                                    │
│ LocalFileSystem / LocalProcess / RemoteSandbox / E2B / Daytona adapter │
└────────────────────────────────────────────────────────────────────────┘

Server/Engine 运行时另外拥有统一的 `TaskRegistry`；ToolScheduler 和 AgentSpawner 都通过它提交后台任务。

支撑侧：Tracing、Trajectory Recording、Benchmark 均订阅 Agent 事件或调用公共接口。
```

Agent 本体不属于 Multi-Agent 编排层；编排层创建和驱动多个 Agent。Runtime Environment 也不属于 Tool 定义层；工具只声明需要的环境能力，由 Environment 实现提供。

## 3. Agent 本体公共接口

### 3.1 创建入口

对外只暴露一个创建入口：

```text
create_agent(definition, runtime, *, environment=None, log=None, history=(), checkpoint=None,
             sources=(), agent_id=None, session_id=None) -> Agent
create_agent.from_file(path, runtime, **session) -> Agent
```

`create_agent` 是唯一的核心装配入口。`runtime` 是可被多个 Agent 共享的 Engine 级依赖；其余关键字参数属于单个会话，由 [Session](../modules/session.md) 在创建或恢复时传入：

| 参数 | 含义 | 调用方 |
| --- | --- | --- |
| `environment` | 执行环境 | Session（经 `EnvironmentFactory`）、测试 |
| `log` | `MessageLog` 端口 | Session（`SessionWriter`） |
| `history`、`checkpoint` | 恢复出的历史和最新 compaction checkpoint | `Session.resume` |
| `sources: Sequence[MessageSource]` | 会话级上下文来源，排在内置 source 之后 | Session（装配根的 `SourceFactory`，A4 Memory、A5 Skill） |
| `agent_id: str \| None` | Agent 的稳定 ID，缺省随机生成；后台任务以它为所有者 | Session 传会话 ID，resume 前后不变（QA-2）；M1 为子 Agent 派生 |
| `session_id: str \| None` | 所属会话，写入 `ToolContext.session_id` | Session；A3、A4、A6 的工具 |

都不传时 Agent 只有内存历史、没有执行环境。文件解析由 `load_agent_definition(path)` 完成；`create_agent.from_file()` 只是便利入口，内部先加载定义再调用核心入口。Agent 创建后不再读取全局当前模型、全局当前工作目录或全局可变工具列表。

`AgentDefinition` 是不可变的领域定义，字段为 `name`、`description`、`prompt`、`model`、`model_settings`、`tools`、`max_turns` 和 `max_runtime`。`model`、`tools` 为 `None` 时由 `AgentRuntime.defaults`（`AgentDefaults`，`model` 缺省 `primary`，`tools` 缺省为空）在创建时一次性补全；`max_turns` 按模型请求次数计数，`max_runtime` 以秒计，两者默认 `-1` 表示不限制。`model` 依次按角色（`primary`/`auxiliary`）、用户配置中的命名档案、`provider:model` 解析（[配置](../modules/config.md)）。Environment 配置和 Multi-Agent 委派设置在有真实调用方时再加入。定义只描述 Agent 能做什么以及如何提示模型，不包含活动队列、SQLite 连接、Client 或运行句柄。

### 3.2 调用方法命名

建议把“流式”和“非流式”区分为：

```text
agent.stream(input, *, run_id=None) -> AgentEventStream
agent.run(input, *, run_id=None)    -> AgentResult
```

`run_id` 缺省时由 Agent 生成；Session 需要在运行开始前写入运行记录，因此先生成 `run_id` 再传入。

`stream` 暴露增量事件，调用方可以观察文本、thinking、工具参数增量、工具调用、工具结果和最终状态。`run` 消费同一套事件并等待最终结果，不复制另一条执行逻辑。

事件是判别联合，每个事件都带 `run_id` 和运行内单调递增的 `sequence`：

```text
RunStarted
ModelStream(event: pydantic_ai ModelResponseStreamEvent)   # 原样透传，不做转换
ModelRetrying(attempt, delay, error)                       # 消费者丢弃本次请求已收到的增量
ToolCalled(part: ToolCallPart)
ToolFinished(part: ToolReturnPart | RetryPromptPart)
CompactionStarted(trigger)
ContextCompacted(trigger, tokens_before, tokens_after)
CompactionFailed(trigger, error, disabled)
RunCompleted(result: AgentResult(run_id, output, turns, usage: RunUsage))
RunFailed(error: ElloError)
RunCancelled
```

最后一个事件总是 `RunCompleted`、`RunFailed` 或 `RunCancelled` 之一。事件同时发布给 `AgentRuntime.event_sinks`（trace、轨迹采集）。

Python API 的方法全部为异步方法：

```text
async for event in agent.stream(input):  # 异步事件流
    ...
await agent.run(input)     # 异步非流式结果
```

`run` 消费同一套事件流并等待最终结果，避免维护另一条执行逻辑；不提供 `run_sync` 或其他阻塞桥接。`execute` 不作为 Agent 方法名，因为它容易与工具执行混淆；`complete` 也无法表达工具循环和多轮继续。

### 3.3 Agent 对象边界

Agent 对象拥有：

- 一份不可变的 Agent 定义和依赖装配；
- 当前对话上下文的逻辑访问入口；
- Tool Catalog 和当前可见工具快照；
- 一个可并发安全写入的 `SteerQueue`；
- 运行事件流和当前运行句柄；
- 取消、停止和继续控制。

Agent 对象不拥有：

- Server 全局会话列表；
- Client 连接或 UI 状态；
- SQLite/JSONL 具体实现；
- Environment 的全局当前目录；
- 子 Agent 的隐藏全局注册表。

### 3.4 声明式 Agent 定义

Markdown + YAML frontmatter 是面向用户的主 Agent 文件格式；TOML 只作为全局配置中的等价声明来源（尚未实现）。它适合“只换提示词”的简单 Agent，也能通过 frontmatter 声明模型、请求设置、工具白名单和预算。正文即提示词，frontmatter 中不允许再写 `prompt`；未知字段直接报错。

```markdown
---
name: reviewer
description: Review implementation changes
model: auxiliary
model_settings: {temperature: 0.2}
tools: [task_status, task_wait]
max_turns: 30
---
你负责审查实现并输出问题列表。
```

`model` 可以是角色（`primary`、`auxiliary`）、`config.toml` 中的档案名，或 `anthropic:claude-sonnet-4-5` 这类 `provider:model`。TOML 中的命名 Agent 条目和 Markdown 必须解析到同一个 `AgentDefinition`，不能形成两套运行语义。第一版不维护独立 JSON schema。

文件创建流程：

```text
load_agent_definition(path)
  -> 读取文件，拆分 frontmatter 与正文
  -> 校验字段，生成不可变 AgentDefinition

create_agent(definition, runtime)
  -> definition.with_defaults(runtime.defaults)
  -> runtime.model_resolver.resolve(definition.model)
  -> 按 definition.tools 从 runtime.tools 与内置工具中选择 ToolRegistry
  -> 装配 ContextManager、SteerQueue、ToolScheduler、ReActLoop
  -> 返回 Agent
```

定义文件的来源优先级为 `builtin < bundled < user < project < explicit file`。同名覆盖在加载阶段完成；定义文件之间不支持 `extends`、链式继承或隐式继承。缺省字段只从创建上下文的默认配置补全；显式文件只对当前创建调用生效，不自动注册到全局 Agent 列表。运行时不直接执行文件内容。

### 3.5 AgentRuntime

`AgentRuntime` 是创建 Agent 时显式装配的依赖，Agent 不从全局状态读取：

```text
model_resolver    # ModelResolver；测试使用 StaticResolver
task_registry     # Server/Engine 共享 TaskRegistry
tools             # 可供 AgentDefinition.tools 选择的工具目录；内置任务工具总是可选
event_sinks       # trace、轨迹等事件 sink
defaults          # AgentDefaults
retry             # RetryPolicy
compaction        # CompactionPolicy
user_dir          # 用户级目录：AGENTS.md（A2 的 ELLO.md、A4 的 memory、A5 的 skills 也在这里）；None 时不读取
```

`user_dir` 只表示用户级指令和资源所在目录，与会话存储无关：会话存储根只交给 `JsonlSessionStore(root)`。本机与 claw profile 都把它设为 `ELLO_HOME`（决策 Q13），SDK 调用方缺省为 None。按会话变化的上下文来源经 `create_agent(sources=)` 传入，`AgentRuntime` 不持有 source。

Agent 依赖的 Server 服务（A3 的用户输入网关、A6 的定时任务服务、A4 的记忆存储）通过工具的构造函数注入：装配根构造 `ScheduleTool(schedules)` 这类实例放进 `runtime.tools`，工具在 `call` 中用 `ctx.session_id` 调用自己持有的服务。Agent 核心和 `ToolContext` 不为这些服务增加字段（AGT-8）。

## 4. ReAct Loop

当前直接实现 ReAct Loop：模型请求 → 解析工具调用 → 执行工具 → 把结果加入上下文 → 再次请求模型，直到模型结束、取消或失败。循环代码属于 Agent 本体内部，不抽象成 `LoopStrategy`、策略注册表或范式插件。未来确实需要另一种范式时，再基于真实调用方设计新的边界。

ReAct Loop 通过显式依赖使用 ContextManager、模型（`ResolvedModel`）、ToolScheduler、SteerQueue 和 RetryPolicy；这些依赖可以替换，循环范式本身暂不替换。模型请求的错误分类、退避和取消规则见[模型请求重试设计](../modules/model-retry.md)。

```python
async def run(self, state: RunState) -> AgentResult:
    self._context.append(ModelRequest.user_text_prompt(state.user_input))
    while state.next_turn():                 # max_turns=-1 时恒为真
        self._deliver_steer()
        response = await self._request_model(state)
        self._context.append(response)
        if response.tool_calls:
            await self._run_tools(response.tool_calls, state)
        elif not self._queue.has_steer():
            return state.result(response)
    raise RunLimitError()
```

Loop 是普通协程，通过 `state.emit(event)` 发布事件；它不是 async generator，子步骤因此可以拆成普通方法。

### 4.1 一次运行的边界

一次 `agent.run` 或 `agent.stream` 创建一个 `RunState`（运行 ID、轮数、用量、工具连续失败计数、事件队列）。`stream()` 在独立的 producer task 中执行运行，并从 `asyncio.Queue` 取事件交给调用方；调用方提前关闭迭代器时，`stream()` 取消 producer task 并等待其收口。

- 取消只有一种机制：取消 producer task（`asyncio.Task.cancel()`）。`Agent.cancel()` 和关闭 stream 都走这条路径，运行以 `RunCancelled` 结束；
- `max_runtime` 是包在运行外面的 `asyncio.timeout`，到期以 `RunTimeoutError`（B2004）结束；
- 错误只在 producer 边界分类一次：`ElloError` 原样对外，未知异常转为 `InternalError` 并在日志保留根因；
- 运行结束后（无论成功、失败或取消）交付 follow_up，再关闭事件流。

同一个 Agent 可以有待处理的 steer/follow-up 输入，但同一时刻只允许一个活动运行；活动期间再次调用 `stream/run` 抛出 `RunBusyError`（B2002）。Loop 内部的上下文变更按序发生。

## 5. Context 管理

Context 由一个深模块 `ContextManager` 统一负责。它保存追加式对话历史，并在模型请求前生成上下文。当前调用方理解三个操作：

```text
context.append(message: ModelMessage)
await context.build() -> list[ModelMessage]
context.history -> tuple[ModelMessage, ...]
```

`ContextManager` 追加消息时同步写入 `MessageLog`（有时）；`checkpoint(cp)` 保存 compaction checkpoint，之后 `build` 使用摘要加近期原始消息。compaction 的触发、切点、摘要和失败处理见 [Compaction](../modules/compaction.md)；持久化见 [Session](../modules/session.md)。

Agent 内部直接使用 Pydantic AI 的 `ModelMessage`、`ModelRequest`、`ModelResponse` 和原生 parts，例如 `UserPromptPart`、`SystemPromptPart`、`ToolCallPart`、`ToolReturnPart`。Ello 不定义平行的 Message union、ToolCall DTO、ToolResult DTO 或 ModelEvent DTO。`ContextManager.append()` 接收 `ModelMessage`；`MessageSource.contribute()` 返回完整 `ModelMessage` 或 `ModelRequestPart`；ToolScheduler 直接接收 `ToolCallPart` 并生成 `ToolReturnPart` 或 `RetryPromptPart`。

`ContextManager` 内部按固定顺序组合历史、Agent 定义、系统提示和注册的 `MessageSource` 结果，处理预算、裁剪和压缩。工具声明通过 Pydantic AI 的模型请求参数传入，不伪装成 Context message；Environment 只在需要时由 MessageSource 或 ToolScheduler 使用。Provider 协议转换由 Pydantic AI model/provider 层完成，Ello 的 ModelAdapter 负责装配 Pydantic AI 请求、选择 provider 配置和承接原生结果/事件。

Context 的对话历史只追加，不提供修改、删除或替换历史消息的接口；消息一旦追加即视为不可变，不做防御性复制。`build` 生成一次模型请求的派生视图，不回写或重排已有消息。未来的 `compact` 为已有历史生成压缩视图和 checkpoint，后续 `build` 使用 checkpoint 加近期消息；原始消息仍然保留并可追溯。

### 5.1 MessageSource 的合并和持久化语义

保留一个异步接口，source 可以贡献完整 Pydantic AI 消息，也可以贡献消息 part：

```python
class MessageSource(Protocol):
    async def contribute(self, request: ContextBuildRequest) -> Sequence[ModelMessage | ModelRequestPart]: ...
```

Memory、Skill、项目指令等 source 贡献 Pydantic AI `SystemPromptPart`。ContextManager 按注册顺序收集这些 parts，将文本合并成同一条 system prompt；它只用于当前请求，不进入 append-only 对话历史。

ToolScheduler 不是 `MessageSource`。工具结果属于对话事实：ReActLoop 在工具轮次结束时把 `ToolRound.to_request()` 显式 append 到历史。Source 只提供内容，不决定最终如何合并。

ContextManager 按 Pydantic AI 原生类型处理 contribution：SystemPromptPart 合并为位于历史之前的一条 system prompt；其他 part 包装为独立 ModelRequest，与完整 ModelMessage 一起按 source 顺序接在历史之后，只用于本次请求。Source 不声明 `get_order()`；注册顺序是 source 之间唯一的组合顺序，source 自身保证输出序列内部有序。

### 5.1.1 内置 source 与默认定义

Agent 创建时的 source 顺序为：定义提示词（`SystemPromptSource`）、项目指令、环境信息、`create_agent(sources=)`。项目指令和环境信息需要 Environment，没有 Environment 时不装配。`create_agent` 是同步的，两者在第一次 build 时读取一次并缓存，之后每次 build 返回相同内容，不在每轮请求中产生 IO，也保持 prompt cache 前缀稳定。

- `ProjectInstructionsSource`：按[项目指令](../../CONTEXT.md)的定义收集 `AgentRuntime.user_dir` 下的 `AGENTS.md`（Server 本机文件），以及从 git 根目录（执行目录不在 git 仓库内时只看执行目录）到执行目录沿途每一级的 `AGENTS.md`（经 Environment 读取；git 根目录是向上最近的含 `.git` 的目录），外层在前、内层在后；每个文件以 `<project-instructions path="...">` 包裹。不读取 `CLAUDE.md` 或其他文件名。
- `EnvironmentInfoSource`：执行目录、平台（经 Environment 执行 `uname -sr`）、当天日期（UTC）、执行目录是否位于 git 仓库内；不包含 git status。

定义 ref 由 `DefinitionCatalog` 解析（端口在 `session/`）；默认实现 `BuiltinCatalog`（`agent/definition/catalog.py`）接受内置定义名和定义文件的绝对路径。user、project 两级目录由 M1 加入；远端入口只接受名称 ref（T4/C1）。

`ello_server.agent` 是 Agent 的唯一公共入口，导出：`Agent`、`AgentResult`、`create_agent`、`final_result`、`AgentRuntime`、`EventSink`、`AgentDefaults`、`AgentDefinition`、`load_agent_definition`、`load_builtin_definition`、`BuiltinCatalog`、`Checkpoint`、`CompactionPolicy`、`MessageLog`、`MessageSource`、`ContextBuildRequest`、`Contribution`、`git_root`、`Tool`、`AnyTool`、`ToolContext`、`ToolDisplay`、`AgentEvent`。事件类型所在的 `ello_server.agent.events` 与 `ello_server.agent.tools` 是公开模块，调用方可以直接导入其中的事件类和 `failed_result`（AGT-3）。

内置 source 只有以上三个。Skill catalog（`SkillCatalogSource`，见 [Skill](../modules/skills.md)）和之后的 Memory 都依赖会话的 Environment，但不是 Agent 内置 source：它们由装配根在拿到会话 Environment 后构造，作为会话级 source 传给 `create_agent`，排在内置 source 之后（decision-log Q10，签名见 [装配根](../modules/assembly.md)）。`agent/api`、`agent/context`、`agent/loop` 不引用 `agent/skills/`。装配根只在定义选择了 `skill` 工具时装配 catalog；catalog 同样在第一次 build 时读取一次并缓存，位于合并后的系统指令中。

未指定定义时使用包内置的 `agent/definition/builtin/ello.md`：coding agent 提示词，选择 read、write、edit、glob、grep、bash 和 skill 七个[内置工具](../tools/README.md)，`model` 为 `primary`。

### 5.2 Pydantic AI 与 Provider 边界

Pydantic AI 是 Agent 内部消息、parts 和流事件的类型来源。初始 Provider 协议范围已确认：Anthropic Messages、OpenAI Responses、OpenAI Chat Completions，以及显式选择 Responses 或 Chat Completions endpoint 的 OpenAI-compatible。不同 Provider 的请求/响应转换由 Pydantic AI model/provider 实现负责；Ello 不维护平行 Message 或 ModelEvent 类型。

reasoning、图像、并行工具调用、结构化输出和缓存等能力采用 Pydantic AI Model/Profile 的默认值，用户可在具体模型配置中覆盖。默认值尽量减少用户配置；用户显式启用当前模型不支持的能力时，在配置校验或请求组装阶段明确报错，不静默忽略。

跨 Provider 切换时保留 Pydantic AI `ModelMessage` 历史及其 provider metadata。目标 Provider 不能表达的 provider-specific part 不伪造、不静默改写；Adapter 根据目标 Provider 的能力将其排除在请求之外，同时原始历史继续保存在 JSONL。跨语言 JSON-RPC 使用传输 envelope 承载 Pydantic AI 序列化后的 JSON，不创建第二套 Agent message union。

Python Server 是 Pydantic AI 消息序列化的事实来源。JSON-RPC schema 从 Python 类型生成 TypeScript 传输类型；Client 用于校验、路由和展示 payload，不维护另一套 Agent 消息语义。

### 5.3 调用关系和时机

```text
create_agent
  -> 创建 ContextManager
  -> 装配有序的 MessageSource

ReActLoop 收到用户输入
  -> context.append(ModelRequest(parts=[UserPromptPart(...)]))

每次模型请求前
  -> context.build()
     -> 读取 append-only 历史
     -> 调用 Memory/Skill/项目指令 MessageSources
     -> 合并 SystemPromptPart 为一条 system prompt
     -> 返回本次请求的消息列表

模型返回完整 assistant 响应
  -> context.append(ModelResponse(...))

模型产生 ToolCallPart
  -> ToolCallPart 保存在 ModelResponse 中并 append
  -> ToolScheduler.run(ToolRound, emit) 执行
  -> ReActLoop 在 finally 中 append ToolRound.to_request()（失败或取消时同样配对）

SteerQueue 交付新消息
  -> context.append(ModelRequest(parts=[UserPromptPart(...)]))
  -> 下一次 build 读取

每次模型请求前（见 Compaction）
  -> compactor.maybe_compact()
  -> 超过阈值时生成摘要并 context.checkpoint(cp)
  -> 后续 build 使用摘要和近期原始消息
```

`ContextManager` 由 ReActLoop 调用；sources 不直接修改 ContextManager，也不互相调用。MessageSource contributions 都是一次请求的派生内容；进入历史的消息只由 ReActLoop 显式追加。

重要不变量：压缩不能破坏 assistant tool call 与 tool result 的配对；不能丢失仍会影响恢复的运行状态；生成的 checkpoint 不能覆盖原始消息。

## 6. Tool Call 扩展点

### 6.1 Claude Code 可借鉴的结构

Claude Code 的 `Tool` 抽象把工具名称、别名、描述、输入 schema、执行函数、并发安全判定和显示/来源元数据放在同一个定义对象中；运行时再使用独立的 `ToolUseContext` 传入模型、权限、消息、状态和回调。它还把工具列表刷新、工具调用校验和串行/并行调度分开。

Ello 借鉴“定义优先、执行上下文独立、调用前 schema 校验”的原则，不直接复制 Claude Code 的巨大可变 `ToolUseContext`。Ello 的异构边界要求工具定义可以从 Python Server 导出为协议 schema，Client 只消费展示所需的安全元数据。

### 6.2 Ello 的工具对象

工具是类型化的类，参数和输出由 pydantic 模型声明，schema、校验和展示都从工具定义派生：

```python
class ReadArgs(BaseModel):
    file_path: str

class ReadOutput(BaseModel):
    path: str
    num_lines: int
    lines: list[str] = Field(exclude=True)   # 只给模型，不写 metadata

class ReadTool(Tool[ReadArgs, ReadOutput]):
    name = "read"
    description = "Read a file."
    args_type = ReadArgs
    output_type = ReadOutput      # 与泛型参数一致；默认 str
    read_only = True
    concurrent_safe = True
    execution_mode = "blocking"   # 或 "background"
    timeout = None                # 单次调用期限（秒）

    async def call(self, args: ReadArgs, ctx: ToolContext) -> ReadOutput: ...
    def to_content(self, output: ReadOutput) -> str: ...                 # 模型看到的文本
    def display(self, args: ReadArgs, cwd: Path | None) -> ToolDisplay: ...  # 调用的通用展示
    def result_summary(self, output: ReadOutput) -> str | None: ...      # 结果的一行摘要
```

`call` 之外的成员都有默认值：输出为 `str` 时原样作为模型文本、不写 metadata；`display` 默认只显示工具名，`result_summary` 默认为空。ToolScheduler 用 `to_content(output)` 作为 `ToolReturnPart.content`，用输出的 JSON 作为 `ToolReturnPart.metadata`（Pydantic AI 原生字段，不发给模型）。`ToolCalled.display` 与 `ToolFinished.summary` 是派生数据，不落盘，由 `ToolRegistry.describe_call/describe_result` 从原生 parts 重算，回放历史时复用同一入口。取舍见 [ADR-0022](../adr/0022-typed-tool-output-and-display.md)。

`Tool.definition()` 把 `args_type.model_json_schema()` 投影为 Pydantic AI `ToolDefinition` 传给模型；`ToolContext` 提供 `agent_id`、`task_registry`、`file_state`、`environment`、`session_id`（无会话时为 None）和 `user_dir`（用户目录，[skill](../tools/skill.md) 工具用来读取用户级 skill）（见[工具通用约定](../tools/README.md#filereadstate)）。第一版不支持工具别名。模型产生的调用与返回使用 Pydantic AI `ToolCallPart`、`ToolReturnPart` 和 `RetryPromptPart`，不另定义 Ello 版本的消息 DTO。

### 6.3 ToolRegistry 与 ToolScheduler

`ToolRegistry` 在创建 Agent 时固定，负责名称冲突和按名称查找；`AgentDefinition.tools` 从 `AgentRuntime.tools` 和内置工具中选择子集，未知名称在创建时报错。Agent 生命周期内不提供动态更新；需要不同工具集合时创建新的 Agent 或 Sub-Agent。

`ToolScheduler.run(tool_round, emit)` 是唯一的执行边界。对每个 `ToolCallPart`：

- 未知工具或参数校验失败：生成 `RetryPromptPart` 交还模型修正；同一工具连续超过 3 次无效调用时，运行以 `ToolRetryExhaustedError`（B2103）结束；
- `call()` 返回输出：ToolScheduler 包装为与调用配对的 `ToolReturnPart`（`content` 为模型文本，`metadata` 为输出 JSON）；
- `call()` 抛出 `ToolError`：生成 `outcome="failed"` 的结果，携带错误码和安全文案，由模型决定下一步；超时为 `ToolTimeoutError`（B2102）；
- 未知异常：生成安全的失败结果，本轮结束后以 `InternalError` 结束运行，根因只进入日志。

`ToolRound.to_request()` 总是返回与调用一一配对的 `ModelRequest`，被取消的调用补齐为 `RUN_CANCELLED` 失败结果。

相邻的 `read_only` 且 `concurrent_safe` 的 blocking 调用在同一批中并发执行；其他调用按顺序串行。并发安全必须由工具显式声明。

原生工具模式和 Code Mode 共用 Tool、ToolRegistry、ToolScheduler 和 Environment。Code Mode 的 worker 只能通过受版本控制的工具调用协议进入 ToolScheduler，不能直接访问 Session、Storage 或 Client。

工具执行有两种明确模式：

- `blocking`：ReAct Loop 等待工具完成，再把包含 `ToolReturnPart` 的 Pydantic AI `ModelRequest` 追加到历史后请求模型；
- `background`：`call()` 本身就是后台任务体。ToolScheduler 提交给统一 TaskRegistry，立即返回 `{"status": "accepted", "task_id": ...}`（同时作为 content 和 metadata，即 `TaskAccepted`），Loop 可以继续；任务结束后完成通知以带 task_id 的队列项进入 SteerQueue，在下一次模型请求前转成 `ModelRequest`。

后台工具不隐式阻塞 Agent，也不要求每个长运行工具自行实现一套生命周期。需要等待结果时，使用统一的任务查询/等待工具；需要停止时，使用统一的任务取消入口。

## 7. SteerQueue 消息队列

### 7.1 本体层语义

参考 PI Agent 的 `steer()`、`followUp()` 和 queue mode，Ello 的 Agent 本体需要一个明确的 `SteerQueue`：

- `steer`：当前 ModelResponse 和该响应触发的 blocking ToolCall 全部结束后，在下一次模型请求前交付，允许改变当前任务方向；模型给出最终回答时若仍有待交付的 steer，Loop 继续请求模型；
- `follow_up`：当前完整 AgentRun 结束后交付，保持原任务先收口；Agent 空闲时立即进入历史；
- `agent_message`：来自父/子 Agent 或编排层的结构化队列 control envelope；ReAct Loop 消费后转成 Pydantic AI `ModelRequest` 追加到历史。

background Tool 在 accepted 后不阻塞 steer；最终结果通过带 task ID 的 completion control envelope 再次进入队列。同一批队列消息按入队顺序交付，批次内不允许 source 重新排序。队列项当前包含顺序、类别（steer/follow_up/task_completion）、正文、幂等 ID 和可选 task_id；来源、目标 Agent 等字段在 Multi-Agent 路由出现时再加入。队列不直接修改上下文；ReAct Loop 在定义的安全边界取出队列项，再调用 `ContextManager.append(message)`。

### 7.2 对外方法

建议 Agent 对外提供：

```text
agent.steer(message) -> QueueReceipt
agent.follow_up(message) -> QueueReceipt
agent.queue_state() -> QueueSnapshot
```

Server 会话输入、用户中断后的后续输入和 Multi-Agent 通信都使用这个端口。持久化由上层 Session/Storage 负责，Agent 本体只依赖队列接口，不知道 SQLite。

### 7.3 任务完成消息

后台任务完成不会修改之前的 Context 历史。任务运行时追加 `task.accepted`、`task.progress`、`task.completed` 或 `task.failed` 运行事件；完成事件通过带 task ID 的队列控制信封送到目标 Agent。ReAct Loop 在下一次安全边界将结果转换为 Pydantic AI `ModelRequest(parts=[UserPromptPart(...)])` 并 append。

## 8. Multi-Agent 编排层

### 8.1 中心化架构（第一优先级）

Coding Agent 的第一版采用中心化编排：Master Agent 通过一个受控的 delegation tool 创建和驱动 Sub-Agent。

```text
Coordinator / Master Agent
  └─ Delegation Tool
       └─ AgentSpawner -> Sub-Agent Agent
                              ├─ own ReActLoop
                              ├─ own ContextManager
                              ├─ own ToolRegistry
                              └─ own SteerQueue
```

Master 不直接调用 Sub-Agent 的内部循环。`AgentSpawner` 向统一任务运行时提交一个 `agent task`，返回 `TaskRef` 和 `AgentHandle`：`AgentHandle.send()` 将输入 control envelope 写入 Sub-Agent 的 SteerQueue；Sub-Agent 的 Pydantic AI stream events 通过订阅流返回给编排层；最终结果以带 task ID 的 control envelope 进入 Master 的 SteerQueue，ReAct Loop 再将结果文本转为 Pydantic AI `ModelRequest(parts=[UserPromptPart(...)])`；父取消会传播到子任务，子任务结束不会自动结束父 Agent；每个子 Agent 有独立的上下文、工具可见性、Environment 权限和生命周期记录。

### 8.2 去中心化架构（预留）

未来可以加入 Peer Agent、共享任务图或协商式 Agent 网络，但不改变 Agent 本体的 `SteerQueue`、EventStream 和 Tool 契约。去中心化层只替换 `AgentSpawner`/消息路由和拓扑管理，不把 peer discovery、选主和一致性塞进 Agent Loop。

### 8.3 统一任务运行时

长运行 Tool 和 Sub-Agent 委派共享一个任务生命周期，而不是分别维护 `ToolTaskRegistry` 和 `AgentTaskRegistry`：

```text
TaskRef
  task_id
  kind: tool | agent
  owner_agent_id
  # parent_task_id、completion_target 在 Multi-Agent 实现时加入

TaskRegistry
  submit(executor, owner_agent_id, kind, task_id, on_complete) -> TaskRef
  status(task_id) -> TaskStatus
  wait(task_id) -> TaskResult
  cancel(task_id) -> TaskStatus
  mark_uncertain(task_id)
  events(task_id) -> AsyncIterator[TaskEvent]
```

`TaskRegistry` 属于 Server/Engine 运行时，不属于单个 Agent。它只管理任务 ID、状态、取消信号、事件和结果交付；具体执行由 `ToolTaskExecutor` 或 `AgentTaskExecutor` 提供。`task_id` 因此是统一任务标识，`agent task` 只是其中一种任务类型，后台工具使用同一套状态和取消语义。模型流式请求和普通 blocking 工具仍属于当前 `AgentRun`，不额外创建后台任务。

内置三个任务工具：`task_status`、`task_wait`、`task_cancel`，只能操作当前 Agent 自己的任务；它们通过 ToolScheduler 访问 TaskRegistry，`task_wait` 使用异步等待，不阻塞 Server 事件循环。任务完成通知经 SteerQueue 在安全边界由 ReActLoop 显式 append 进入历史。

### 8.4 编排层核心组件

- `AgentCoordinator`：维护任务拓扑、父子关系和取消传播；
- `AgentSpawner`：根据 AgentDefinition 创建 Sub-Agent；
- `TaskRegistry`：所有后台 Tool/Agent 任务的 ID、状态、结果和事件订阅；
- `DelegationTool`：把 Master 的模型工具调用转换为异步任务提交；
- `AgentMessageRouter`：将父子输入/结果 control envelope 路由到对应 SteerQueue；
- `ResultAggregator`：把子任务结果转换为 Master 可消费的结构化消息。

这些组件属于 Agent 本体之上的层，不能反向改变 Agent 的 ReAct Loop 或 ToolScheduler 内部状态。

## 9. 未来保留：定时任务

定时任务暂不属于 Agent 第一版实现。未来可以由宏观架构中的 `ScheduleService` 在到期时向 Session 的 SteerQueue 投递普通输入，但它不属于 Agent 本体，也不能创建另一套 Agent 执行循环。当前 Agent、TaskRegistry、ContextManager 和 MessageSource 不依赖定时任务。

## 10. Runtime Environment

Agent 只依赖 Environment 端口（`cwd`、`files`、`commands`），不区分本地文件系统、远端 sandbox 或托管执行服务；端口、数据类型和 `LocalEnvironment` 见 [Environment](../modules/environment.md)。远端 Server、E2B、Daytona 等实现在出现真实需要时加入。工具只使用端口，不根据实现名称分支；Environment 实例绑定到会话，而不是进程全局当前目录。

## 11. 两侧支撑系统

### 11.1 Tracing 与 Langfuse

Agent 核心定义 `TraceSink`/`TraceContext` 端口，记录 Agent、run、model request、tool call、Environment operation、sub-agent task 的父子关系、耗时、状态、token 和错误。核心不直接依赖 Langfuse。

第一版推荐使用 OpenTelemetry 语义和 span context，提供 Langfuse exporter/adapter：

```text
Agent events -> TraceSink -> OpenTelemetry spans -> Langfuse adapter
```

Langfuse 适合保存 trace、generation、tool observation 和评估关联；是否把 prompt、凭据或执行目录内容发送到远端 Langfuse，由明确的 exporter 配置决定。Server 本机 Loguru 日志不建立统一脱敏层。文件调试 trace 可以作为本地 exporter，不要求开发环境启动 Langfuse。

### 11.2 Benchmark 评测

Benchmark 不放进 Agent Loop。它通过 Agent 公共接口或 Server 协议创建任务，负责 Task/Dataset 定义和版本、Environment fixture、Agent 配置和模型记录、轨迹采集、grader、结果汇总和回归比较。

Benchmark 消费稳定的 `AgentEvent`/`TrajectoryEvent`，不能读取 Agent 内部可变对象。评测结果通过 trace ID、run ID 和 task ID 关联，但不直接写入会话事实文件。

### 11.3 训练数据和 SFT/RL 适配

首版不把 SFT 或 RL 算法放入 Agent 框架，但从现在开始保留版本化的 `TrajectoryEvent`：

- observation：用户输入、ContextSnapshot 摘要、Environment 状态引用；
- action：模型请求、assistant 输出、ToolCall、子 Agent 委派；
- result：Pydantic AI `ToolReturnPart`、Environment 变化和模型响应；
- outcome：任务完成、失败、中断、grader reward 和人工反馈；
- metadata：模型、AgentDefinition、工具版本、Environment、代码版本和 trace ID。

SFT 可以从经过数据集策略处理的 observation/action 序列生成对话数据；RL 需要 action-observation-reward 边界、环境状态引用和可重复评测。`TrajectorySink` 独立于 Langfuse `TraceSink`：trace 为调试和观测，trajectory 为训练/评测事实，不能把二者混为一个有无限保留期的数据表。

## 12. 参考源码结论

- Claude Code 的工具定义包含名称、别名、schema、执行元数据和并发安全判定（Ello 第一版不采用别名）；工具执行上下文包含模型、消息、权限和状态，但体积很大。Ello 应保留定义/绑定/执行上下文的分层，避免复制一个全局可变上下文对象。
- Claude Code 的工具编排会把连续的并发安全读取调用批量执行，把有副作用调用串行执行；这可作为 ToolScheduler 的调度依据。
- PI 的 Agent 对象提供 `prompt`、`continue`、`steer`、`followUp`，把 Context 转换和工具声明放在模型请求边界，并区分 steering queue 与 follow-up queue；Ello 应复用这个语义，但把持久化和 Multi-Agent 消息接入统一队列端口。
- 现有 Ello TypeScript 实现已经有 Tool Catalog、Environment、Langfuse recorder、Benchmark 和 server transport，可以作为迁移事实参考；它们的类型和目录不直接成为 Python Server 的新接口。

## 13. 当前待确认

- TraceSink、TrajectorySink 与 Langfuse/Benchmark 的事件字段，以及远端 exporter 是否发送原始内容的配置规则；
- Agent 本体、编排层和支撑系统的专项实现细节。

## 14. 当前实现顺序

这是当前依赖图下的默认顺序，不是固定工期或不可调整的计划：

第一阶段（已完成）：Pydantic AI 消息/事件装配、AgentDefinition 与 Markdown 加载、ContextManager 与 MessageSource、类型化 Tool 与调度、SteerQueue、内存 TaskRegistry、命名模型档案与真实 provider、模型请求重试、ReAct Loop 闭环。

第二阶段：单进程内能真正完成 coding 任务的 Agent。

1. `config.toml` 配置；
2. Environment 端口与 `LocalEnvironment`；
3. 内置 read、write、edit、glob、grep、bash 工具；
4. 项目指令、环境信息 source 与内置 `ello` 定义；
5. `MessageLog` 端口、Session 与 JSONL 持久化、resume；
6. Compaction；
7. `ello-server exec` 与端到端验收。

第三阶段：Engine/Session 队列与快照、SQLite 投影、daemon、Transport、Client/TUI。之后：background Tool 的持久化恢复、Code Mode、中心化 Multi-Agent、Benchmark、Tracing 和打包。

核心端口从第一段代码开始存在，但第一段使用内存实现；真实 provider 已在第一段接入，持久化和跨进程边界在内存闭环稳定后接入。新增抽象需要真实替换实现或跨模块边界证明其必要性。
